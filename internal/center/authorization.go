package center

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"io"
	"net"
	"net/http"

	"strconv"
	"time"

	p "workbuddymesh/internal/protocol"
)

// Worker certificates are self-signed and pinned during out-of-band enrollment.
// Verify the certificate, role, IP and node ID on every new connection, with
// neither ambient proxies nor redirects. Do not reuse a previous node's socket.
func (s *server) call(ctx context.Context, n node, path string, body any) (*http.Response, error) {
	method := http.MethodGet
	if body != nil {
		method = http.MethodPost
	}
	return s.callMethod(ctx, n, method, path, body)
}
func (s *server) callMethod(ctx context.Context, n node, method, path string, body any) (*http.Response, error) {
	if !s.allowed(n.IP) || n.Pin == "" || !nodeID.MatchString(n.ID) {
		return nil, denied()
	}
	tc := &tls.Config{Certificates: []tls.Certificate{s.pair}, MinVersion: tls.VersionTLS13, InsecureSkipVerify: true, VerifyConnection: func(cs tls.ConnectionState) error {
		if len(cs.PeerCertificates) != 1 {
			return denied()
		}
		leaf := cs.PeerCertificates[0]
		if !validCert(leaf, x509.ExtKeyUsageServerAuth) || leaf.Subject.CommonName != n.ID || len(leaf.IPAddresses) != 1 || leaf.VerifyHostname(n.IP) != nil || fingerprint(leaf.Raw) != n.Pin {
			return denied()
		}
		return nil
	}}
	tr := &http.Transport{TLSClientConfig: tc, TLSHandshakeTimeout: 5 * time.Second, DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: 32 << 10, DialContext: (&net.Dialer{Timeout: 5 * time.Second}).DialContext}
	client := &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	var buf io.Reader
	if body != nil {
		var data bytes.Buffer
		enc := json.NewEncoder(&data)
		enc.SetEscapeHTML(false)
		err := enc.Encode(body)
		if err != nil {
			return nil, err
		}

		buf = &data
	}
	req, err := http.NewRequestWithContext(ctx, method, "https://"+net.JoinHostPort(n.IP, strconv.Itoa(s.workerPort()))+"/internal/v1/"+path, buf)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if in, ok := body.(p.ExecutionRequest); ok && path == "executions" && in.Options != nil {
		req.Header.Set("X-Mesh-Renew-Execution", "1")
		req.Header.Set("X-Mesh-Options", jsonText(in.Options))
		if in.ClientIP != "" {
			req.Header.Set("X-Mesh-Client-IP", in.ClientIP)
		}
	}
	return client.Do(req)
}
func (s *server) startAuth(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Ref string `json:"accountRef"`
	}
	if r.ContentLength != 0 && !decode(w, r, &body) {
		return
	}
	n, err := s.getNode(r.PathValue("id"))
	if err != nil {
		report(w, err)
		return
	}
	if n.State != "online" {
		report(w, conflict("请先确认节点指纹并等待在线"))
		return
	}
	req := p.AuthorizationRequest{NodeID: n.ID, AuthorizationID: "auth_" + token(), AccountRef: body.Ref}
	if !s.manage(w, r, "authorization.start", n.ID, func(tx *sql.Tx) error {
		if err := tx.QueryRow(`SELECT r.epoch FROM runtime r JOIN nodes n ON n.id=r.node WHERE r.node=? AND n.pin=? AND n.enabled=1`, n.ID, n.Pin).Scan(&req.Epoch); err != nil {
			return conflict("节点尚未建立授权会话，请核查或升级 Worker")
		}
		if body.Ref == "" {
			if err := checkAccountLimit(tx, n.ID, true, time.Now()); err != nil {
				return err
			}
		}
		if body.Ref != "" {
			if err := tx.QueryRow(`SELECT owner FROM accounts WHERE node=? AND ref=? AND enabled=1 AND blocked!='restricted'`, n.ID, body.Ref).Scan(&req.OwnerEpoch); err != nil {
				return conflict("账号不属于该节点或已受限")
			}
		}
		_, err := tx.Exec(`INSERT INTO auth_tasks(id,admin_hash,node,epoch,target,owner,expires) VALUES(?,?,?,?,?,?,?)`, req.AuthorizationID, hashText(current(r).id), n.ID, req.Epoch, body.Ref, req.OwnerEpoch, min(time.Now().Add(10*time.Minute).UnixMilli(), current(r).expires.UnixMilli()))
		return err
	}) {
		return
	}
	s.authResult(w, r, n, req.AuthorizationID, "authorizations", req, 202)
}
func (s *server) readAuth(w http.ResponseWriter, r *http.Request) {
	var id, terminal, acquired string
	var expires int64
	task := r.PathValue("id")
	if err := s.db.QueryRow(`SELECT node,expires,terminal,acquired FROM auth_tasks WHERE id=? AND admin_hash=?`, task, hashText(current(r).id)).Scan(&id, &expires, &terminal, &acquired); err != nil {
		report(w, err)
		return
	}
	if terminal != "" || expires <= time.Now().UnixMilli() {
		v := p.AuthorizationProgress{AuthorizationID: task, NodeID: id, Status: terminal, ExpiresAt: utc(expires)}
		if terminal == "" {
			v.Status = "failed"
			v.ErrorCode = "scanInactive"
		}
		if terminal == "authorized" {
			v.AccountRef = acquired
		}
		respond(w, 200, v)
		return
	}
	n, err := s.getNode(id)
	if err != nil {
		report(w, err)
		return
	}
	if n.State != "online" {
		report(w, conflict("授权节点暂时不在线"))
		return
	}
	s.authResult(w, r, n, task, "authorizations/"+task, nil, 200)
}
func (s *server) authResult(w http.ResponseWriter, r *http.Request, n node, task, path string, body any, status int) {
	// A failed initial QR response cannot be used by the client. Release its reservation.
	delivered := false
	if body != nil {
		defer func() {
			if !delivered {
				_, _ = s.db.Exec(`UPDATE auth_tasks SET terminal='denied' WHERE id=? AND terminal='' AND acquired=''`, task)
			}
		}()
	}
	ctx, cancel := context.WithTimeout(r.Context(), 16*time.Second)
	defer cancel()
	resp, err := s.call(ctx, n, path, body)
	if err != nil {
		fail(w, 502, "worker_unreachable", "授权节点连接失败，请核对节点版本、隧道和证书")
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode == 404 {
		fail(w, 404, "not_found", "授权已失效，或需更新此节点的 Worker")
		return
	}
	if resp.StatusCode == 409 {
		report(w, conflict("授权冲突或节点正在更新，请稍后再试"))
		return
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		fail(w, 502, "authorization_failed", "暂时不能获取登录二维码，请查看节点状态")
		return
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 16385))
	var out p.AuthorizationProgress
	if err != nil || len(b) > 16384 || p.Decode(b, &out) != nil || out.NodeID != n.ID || out.AuthorizationID != task {
		fail(w, 502, "invalid_progress", "节点返回的授权信息不匹配")
		return
	}
	terminal := ""
	if out.Status != "pending" {
		terminal = out.Status
	}
	// Renew a live reservation on progress, never past the admin session or after cancellation.
	now := time.Now()
	until := min(out.ExpiresAt.UnixMilli(), now.Add(10*time.Minute).UnixMilli(), current(r).expires.UnixMilli())
	res, err := s.db.ExecContext(r.Context(), `UPDATE auth_tasks SET terminal=?,expires=? WHERE id=? AND admin_hash=? AND expires>? AND (terminal='' OR terminal=?) AND (?!='authorized' OR acquired=?)`, terminal, until, task, hashText(current(r).id), now.UnixMilli(), terminal, terminal, out.AccountRef)
	if err != nil {
		report(w, err)
		return
	}
	if num, _ := res.RowsAffected(); num != 1 {
		report(w, conflict("授权未确认或已过期"))
		return
	}
	respond(w, status, out)
	delivered = true
}

// Commit the cancellation before contacting the worker. A lost DELETE on the
// tunnel must never allow the abandoned QR task to acquire an account.
func (s *server) cancelAuth(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var nodeID string
	admin := hashText(current(r).id)
	if !s.manage(w, r, "authorization.cancel", "", func(tx *sql.Tx) error {
		var acquired, terminal string
		if err := tx.QueryRow(`SELECT node,acquired,terminal FROM auth_tasks WHERE id=? AND admin_hash=?`, id, admin).Scan(&nodeID, &acquired, &terminal); err != nil {
			return err
		}
		if acquired != "" {
			return conflict("授权已被节点确认，请刷新账号列表")
		}
		if terminal != "" {
			nodeID = ""
			return nil
		}
		_, err := tx.Exec(`UPDATE auth_tasks SET terminal='denied' WHERE id=? AND admin_hash=?`, id, admin)
		return err
	}) {
		return
	}
	if n, err := s.getNode(nodeID); nodeID != "" && err == nil && n.State == "online" {
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		if res, err := s.callMethod(ctx, n, http.MethodDelete, "authorizations/"+id, nil); err == nil {
			res.Body.Close()
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

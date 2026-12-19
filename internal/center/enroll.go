package center

import (
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"golang.org/x/crypto/ssh"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"workbuddymesh/internal/terminal"
)

//go:embed ddns.sh
var ddnsWatch string

//go:embed bootstrap.sh
var bootstrap string
var occupied = errors.New("occupied")

func (s *server) nodeKey(n node) string {
	if n.Managed {
		return filepath.Join(s.cfg.DataDir, "ssh-managed", n.ID)
	}
	return filepath.Join(s.cfg.SSHDir, n.ID)
}

// Ask the privileged helper for its operator-configured boundary. Settings can only narrow it.
func (s *server) enrollmentPool(st RuntimeSettings) (netip.Prefix, error) {
	conn, err := net.DialTimeout("unix", s.cfg.WGSocket, 2*time.Second)
	if err != nil {
		return netip.Prefix{}, conflict("WireGuard helper 不可用")
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(3 * time.Second))
	var answer struct{ Center string }
	if json.NewEncoder(conn).Encode(map[string]string{"action": "scope"}) != nil || json.NewDecoder(conn).Decode(&answer) != nil || answer.Center == "" {
		return netip.Prefix{}, conflict("请更新 WireGuard helper 并检查地址池配置")
	}
	pool, err := netip.ParsePrefix(answer.Center)
	ov, e := buildRuntimeOverride(st)
	if err != nil || e != nil || !pool.Addr().Is4() || pool.Addr() != ov.centerIP || pool.Bits() < 16 || pool.Bits() > 29 {
		return netip.Prefix{}, conflict("中控地址与 helper 的 MESH_WG_CENTER_CIDR 不一致")
	}
	for addr := range enrollmentAddresses(pool) {
		for _, allowed := range ov.workers {
			if allowed.Contains(addr) {
				return pool, nil
			}
		}
	}
	return netip.Prefix{}, conflict("节点网段与 helper 可分配地址池没有交集（保留前六个地址及广播地址）")
}
func enrollmentAddresses(pool netip.Prefix) func(func(netip.Addr) bool) {
	return func(yield func(netip.Addr) bool) {
		ip := pool.Masked().Addr()
		for i := 0; i < 6; i++ {
			ip = ip.Next()
		}
		for ; pool.Contains(ip.Next()); ip = ip.Next() {
			if ip != pool.Addr() && !yield(ip) {
				return
			}
		}
	}
}
func (s *server) peer(action, ip, key string) (string, error) {
	conn, err := net.DialTimeout("unix", s.cfg.WGSocket, 2*time.Second)
	if err != nil {
		return "", err
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(22 * time.Second))
	if err = json.NewEncoder(conn).Encode(map[string]string{"action": action, "ip": ip, "key": key}); err != nil {
		return "", err
	}
	var res struct{ PublicKey, Error string }
	if err = json.NewDecoder(conn).Decode(&res); err != nil {
		return "", err
	}
	if res.Error == "occupied" {
		return "", occupied
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(res.PublicKey)
	if err != nil || len(raw) != 32 || res.Error != "" || strings.ContainsAny(res.PublicKey, "\r\n") {
		return "", errors.New("peer rejected")
	}
	return res.PublicKey, nil
}
func (s *server) detach(tx *sql.Tx, id string) (func(), func(), error) {
	var ip, key string
	err := tx.QueryRow(`SELECT ip,pub FROM managed_peers WHERE node=?`, id).Scan(&ip, &key)
	if err == sql.ErrNoRows {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	if _, err = tx.Exec(`DELETE FROM managed_peers WHERE node=?`, id); err != nil {
		return nil, nil, err
	}
	if _, err = s.peer("remove", ip, key); err != nil {
		return nil, nil, err
	}
	return func() { s.peer("add", ip, key) }, func() { os.Remove(s.nodeKey(node{ID: id, Managed: true})) }, nil
}
func (s *server) enroll(w http.ResponseWriter, r *http.Request, id, name string) {
	host, port, err := net.SplitHostPort(s.cfg.WGEndpoint)
	p, _ := strconv.Atoi(port)
	st := s.effectiveSettings()

	if s.cfg.WGSocket == "" || err != nil || !regexp.MustCompile(`^[a-zA-Z0-9.-]+$`).MatchString(host) || p < 1 || p > 65535 || strconv.Itoa(p) != port {
		fail(w, 409, "wg_disabled", "请配置中控 WG Endpoint、helper 和内部地址")
		return
	}
	rel, detail := s.resolveRelease("")
	if rel == nil {
		fail(w, 409, "release", detail)
		return
	}
	priv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		report(w, err)
		return
	}
	raw := priv.Bytes()
	raw[0] &= 248
	raw[31] = (raw[31] & 127) | 64
	defer clear(raw)
	b64 := base64.StdEncoding.EncodeToString
	pub := b64(priv.PublicKey().Bytes())
	_, sk, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		report(w, err)
		return
	}
	defer clear(sk)
	signer, err := ssh.NewSignerFromKey(sk)
	if err != nil {
		report(w, err)
		return
	}
	block, err := ssh.MarshalPrivateKey(sk, id)
	if err != nil {
		report(w, err)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.validLocked(current(r)) {
		expired(w)
		return
	}
	if s.effectiveSettings().Version != st.Version {
		report(w, conflict("设置已变化，请重试"))
		return
	}
	pool, err := s.enrollmentPool(st)
	if err != nil {
		report(w, err)
		return
	}
	center := pool.Addr().String()
	var ip, own string
	for addr := range enrollmentAddresses(pool) {
		candidate := addr.String()
		if !s.allowed(candidate) {
			continue
		}
		var used bool
		if err = s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM nodes WHERE ip=?)`, candidate).Scan(&used); err != nil {
			report(w, err)
			return
		}
		if used {
			continue
		}
		own, err = s.peer("preview", candidate, pub)
		if err == occupied {
			continue
		}
		if err != nil {
			fail(w, 503, "wg_helper", "无法预演，请检查 helper 权限与 wg0")
			return
		}
		ip = candidate
		break
	}
	if ip == "" {
		fail(w, 409, "no_ip", "没有可分配的地址，请检查允许网段")
		return
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		report(w, err)
		return
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`INSERT INTO nodes(id,name,ip) VALUES(?,?,?)`, id, name, ip); err != nil {
		fail(w, 409, "duplicate", "节点 ID 或地址重复")
		return
	}
	if _, err = tx.Exec(`INSERT INTO managed_peers VALUES(?,?,?)`, id, ip, pub); err != nil {
		report(w, err)
		return
	}
	if err = record(tx, "node.enroll", id, "success"); err != nil {
		report(w, err)
		return
	}
	path := s.nodeKey(node{ID: id, Managed: true})
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		report(w, err)
		return
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		report(w, err)
		return
	}
	ok := false
	defer func() {
		if !ok {
			os.Remove(path)
		}
	}()
	err = pem.Encode(file, block)
	cerr := file.Close()
	if err != nil || cerr != nil {
		fail(w, 500, "key", "无法保存节点密钥")
		return
	}
	actual, err := s.peer("add", ip, pub)
	if err != nil || actual != own {
		if err == nil {
			s.peer("remove", ip, pub)
		}
		fail(w, 503, "peer", "添加 peer 失败，请核对 helper 日志")
		return
	}
	if err = tx.Commit(); err != nil {
		s.peer("remove", ip, pub)
		report(w, err)
		return
	}
	ok = true
	conf := fmt.Sprintf("[Interface]\nAddress = %s/32\nPrivateKey = %s\n\n[Peer]\nPublicKey = %s\nEndpoint = %s\nAllowedIPs = %s/32", ip, b64(raw), own, s.cfg.WGEndpoint, center)
	cfg, _ := json.Marshal(map[string]string{"nodeId": id, "listen": fmt.Sprintf("%s:%d", ip, st.WorkerPort), "centerUrl": st.InternalURL, "centerCertificateSha256": s.pin, "stateDir": "/var/lib/mesh-worker"})
	watch := ""
	if net.ParseIP(host) == nil {
		watch = strings.NewReplacer("{{center}}", center, "{{host}}", host, "{{port}}", port, "{{peer}}", own, "{{nodekey}}", pub).Replace(ddnsWatch)
	}
	script := strings.NewReplacer("{{ddns}}", watch, "{{id}}", id, "{{nodekey}}", pub, "{{center}}", center, "{{conf}}", conf, "{{ssh}}", strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey()))), "{{install}}", buildVerifiedCommand(rel, b64(cfg), false, "", false)).Replace(bootstrap)
	n, err := s.getNode(id)
	if err != nil {
		report(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	respond(w, 201, struct {
		node
		Bootstrap string `json:"bootstrap"`
		Conf      string `json:"wgConfig"`
	}{n, script, conf})
}

// Trust on first use only on the verified managed /32, after SSH public-key auth succeeds.
func (s *server) pairHost(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		Password string `json:"password"`
	}
	if !decode(w, r, &req) || !s.verify(w, req.Password, "node.pair", id, current(r)) {
		return
	}
	n, err := s.getNode(id)
	if err != nil || !n.Managed || !s.allowed(n.IP) || n.Pin != "" || n.SSH.HostKey != "" {
		fail(w, 409, "pair", "只允许首次绑定自动接入的节点")
		return
	}
	var key string
	if err = s.db.QueryRow(`SELECT pub FROM managed_peers WHERE node=? AND ip=?`, id, n.IP).Scan(&key); err != nil {
		report(w, err)
		return
	}
	if _, err = s.peer("verify", n.IP, key); err != nil {
		fail(w, 409, "peer", "无法验证当前 peer")
		return
	}
	pin, hostKey, err := terminal.Pair(r.Context(), net.JoinHostPort(n.IP, "22"), s.nodeKey(n))
	if err != nil || !digest.MatchString(pin) || pin == s.pin {
		fail(w, 409, "ssh", "请检查隧道、宿主机 root 公钥登录、22 端口和 Worker 安装状态")
		return
	}
	s.change(w, r, "node.pair", id, `UPDATE nodes SET pin=?,ssh_user='root',ssh_port=22,ssh_key=?,ssh_enabled=1 WHERE id=? AND pin IS NULL AND ssh_key='' AND EXISTS(SELECT 1 FROM managed_peers WHERE node=? AND pub=?)`, pin, hostKey, id, id, key)
}

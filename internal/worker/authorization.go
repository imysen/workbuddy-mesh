package worker

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"time"

	p "workbuddymesh/internal/protocol"
)

func reply(w http.ResponseWriter, status int, obj any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(obj)
}
func reject(w http.ResponseWriter, f failure, phase string) {
	reply(w, f.status, p.WorkerError{ErrorCode: f.code, Phase: phase, Message: "请求未能完成，请按错误分类检查节点状态", RetryAfterSeconds: f.wait})
}
func bad(w http.ResponseWriter, status int, code string) {
	reject(w, failure{code, status, 0}, "before_send")
}
func readJSON(w http.ResponseWriter, r *http.Request, limit int64, dst any) bool {
	typ, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	var body io.Reader = r.Body
	if limit > 0 {
		body = http.MaxBytesReader(w, r.Body, limit)
	}
	b, err := io.ReadAll(body)
	var large *http.MaxBytesError
	if errors.As(err, &large) {
		bad(w, 413, "requestTooLarge")
		return false
	}
	if typ != "application/json" || err != nil || p.Decode(b, dst) != nil {
		bad(w, 400, "invalidRequest")
		return false
	}
	return true
}
func (e *engine) routes(mux *http.ServeMux) {
	mux.HandleFunc("POST /internal/v1/accounts/balance", e.balance)
	mux.HandleFunc("POST /internal/v1/accounts/profile", e.syncProfile)
	mux.HandleFunc("POST /internal/v1/accounts/checkin", e.checkin)
	mux.HandleFunc("POST /internal/v1/accounts/purge", e.purgeAccount)
	mux.HandleFunc("POST /internal/v1/models/refresh", e.refreshModels)
	mux.HandleFunc("POST /internal/v1/authorizations", e.authorize)
	mux.HandleFunc("GET /internal/v1/authorizations/{id}", e.progress)
	mux.HandleFunc("DELETE /internal/v1/authorizations/{id}", e.cancelAuthorization)
	mux.HandleFunc("POST /internal/v1/executions", e.execute)
	mux.HandleFunc("GET /internal/v1/executions/{id}", e.lookup)
}
func (t *authorization) finish(status, code, ref string) {
	t.Pending = nil
	t.Tag = ""
	t.Opaque = nil
	t.Progress.Status = status
	t.Progress.ErrorCode = code
	t.Progress.AccountRef = ref
	t.Progress.VerificationURI = ""

}

// Only an abandoned task expires locally. The provider decides QR validity.
const scanIdleTimeout = 10 * time.Minute

func (e *engine) expireLocked(t *authorization) bool {
	if t.Progress.Status == "pending" && !t.Progress.ExpiresAt.After(time.Now()) {
		t.finish("failed", "scanInactive", "")
		return true
	}
	return false
}
func (e *engine) authorize(w http.ResponseWriter, r *http.Request) {
	var in p.AuthorizationRequest
	if !readJSON(w, r, 16<<10, &in) {
		return
	}
	if in.NodeID != e.svc.cfg.NodeID {
		bad(w, 403, "wrongNode")
		return
	}
	e.mu.Lock()
	if t := e.state.Tasks[in.AuthorizationID]; t != nil {
		same := t.Request == in
		if e.expireLocked(t) {
			_ = e.saveLocked()
		}
		out := t.Progress
		e.mu.Unlock()
		if !same || out.Status == "pending" && out.VerificationURI == "" {
			bad(w, 409, "authorizationConflict")
			return
		}
		reply(w, 200, out)
		return
	}
	if !e.activeLocked() || in.Epoch != e.state.Epoch {
		e.mu.Unlock()
		bad(w, 409, "staleOwner")
		return
	}
	if in.AccountRef != "" {
		a := e.state.Accounts[in.AccountRef]
		if a == nil || a.Owner != in.OwnerEpoch || a.State == "restricted" {
			e.mu.Unlock()
			bad(w, 409, "staleOwner")
			return
		}
	}
	if len(e.state.Tasks) >= 256 {
		e.mu.Unlock()
		bad(w, 429, "busy")
		return
	}
	if e.adapter == nil {
		e.mu.Unlock()
		bad(w, 503, "providerUnavailable")
		return
	}
	progress := p.AuthorizationProgress{AuthorizationID: in.AuthorizationID, NodeID: in.NodeID, Status: "pending", ExpiresAt: time.Now().UTC().Add(scanIdleTimeout)}
	t := &authorization{Request: in, Progress: progress}
	e.state.Tasks[in.AuthorizationID] = t
	{
		t.starting = true
		e.mu.Unlock()
		ctx, cancel := context.WithTimeout(r.Context(), 7*time.Second)
		defer cancel()
		uri, opaque, f := e.adapter.Begin(ctx, in)
		e.mu.Lock()
		t.starting = false
		if t.Progress.Status != "pending" { /* cancelled while waiting for upstream */
		} else if f.code != "" || len(opaque) == 0 || !e.activeLocked() || in.Epoch != e.state.Epoch {
			t.finish("failed", "authorizationFailed", "")
		} else {
			t.Opaque = opaque
			t.Progress.VerificationURI = uri
			if t.Progress.Validate() != nil {
				t.finish("failed", "invalidAuthorization", "")
			}
		}
	}
	progress = t.Progress
	err := e.saveLocked()
	e.mu.Unlock()
	if err != nil {
		bad(w, 503, "storage")
		return
	}
	reply(w, 201, progress)
}
func (e *engine) progress(w http.ResponseWriter, r *http.Request) {
	e.mu.Lock()
	t := e.state.Tasks[r.PathValue("id")]
	if t == nil {
		e.mu.Unlock()
		bad(w, 404, "notFound")
		return
	}
	if t.starting {
		e.mu.Unlock()
		bad(w, 409, "authorizationInProgress")
		return
	}
	if e.expireLocked(t) {
		_ = e.saveLocked()
	} else if t.Progress.Status == "pending" && time.Until(t.Progress.ExpiresAt) <= scanIdleTimeout-time.Minute {
		// Only a progress request from Center renews the task. Batch vault writes.
		t.Progress.ExpiresAt = time.Now().UTC().Add(scanIdleTimeout)
		if e.saveLocked() != nil {
			e.mu.Unlock()
			bad(w, 503, "storage")
			return
		}
	}
	progress := t.Progress
	e.mu.Unlock()
	reply(w, 200, progress)
}

func (e *engine) stage(id string, c credential) error {
	tag, err := e.identityTag(c)
	if err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	t := e.state.Tasks[id]
	if t == nil || t.starting || t.Progress.Status != "pending" || e.expireLocked(t) || t.Pending != nil || !e.activeLocked() || t.Request.Epoch != e.state.Epoch || len(t.Opaque) == 0 {
		return errors.New("授权任务已过期、失效或不属于此节点")
	}
	if t.Request.AccountRef != "" {
		old := e.state.Accounts[t.Request.AccountRef]
		if old == nil || old.Tag != tag || old.Owner != t.Request.OwnerEpoch || old.State == "restricted" {
			t.finish("denied", "identityMismatch", "")
			_ = e.saveLocked()
			return errors.New("重新授权的身份与原账号不匹配")
		}
	}
	t.Pending = &c
	t.Tag = tag
	t.Opaque = nil
	if e.saveLocked() != nil {
		return errors.New("本地存储不可用")
	}
	signal(e.updates)
	return nil
}

func (e *engine) cancelAuthorization(w http.ResponseWriter, r *http.Request) {
	e.mu.Lock()
	defer e.mu.Unlock()
	t := e.state.Tasks[r.PathValue("id")]
	if t == nil {
		bad(w, 404, "notFound")
		return
	}
	if t.Progress.Status == "authorized" {
		bad(w, 409, "authorizationConflict")
		return
	}
	if t.Progress.Status == "pending" {
		t.finish("denied", "cancelled", "")
		if e.saveLocked() != nil {
			bad(w, 503, "storage")
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

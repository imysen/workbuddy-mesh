package worker

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	p "workbuddymesh/internal/protocol"
)

// Keep only the chosen display value. Optional malformed profile fields must
// never turn an otherwise valid grant into a login failure.
type wbAccount struct {
	UID                                  string
	Nickname, PhoneNumber, Phone, Mobile json.RawMessage
	LoginType, LoginMethod               json.RawMessage
}

func (a wbAccount) displayName() string {
	get := func(raw json.RawMessage) string {
		var s string
		if json.Unmarshal(raw, &s) != nil {
			return ""
		}
		return strings.TrimSpace(s)
	}
	phone := ""
	for _, raw := range []json.RawMessage{a.PhoneNumber, a.Mobile, a.Phone} {
		s := get(raw)
		if s == "" {
			s = string(raw)
		}
		if len(s) >= 5 && len(s) <= 32 && strings.Trim(s, "0123456789+*- ()") == "" && strings.ContainsAny(s, "0123456789") {
			phone = s
			break
		}
	}
	method := get(a.LoginType)
	if method == "" {
		method = get(a.LoginMethod)
	}
	switch strings.ToLower(method) {
	case "phone", "mobile", "sms", "phonenumber":
		if phone != "" {
			return phone
		}
	}
	if nick := get(a.Nickname); nick != "" && nick != a.UID && p.ValidNickname(nick) {
		return nick
	}
	return phone
}

// Like WorkBuddy2API's manual profile sync, never refresh credentials or
// change account health just because the web profile is unavailable.
func (w *workBuddy) Profile(ctx context.Context, c credential) string {
	res, f := w.request(ctx, http.MethodGet, workOrigin+"/console/account", credential{AccessToken: c.AccessToken}, nil)
	if f.code != "" {
		return ""
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return ""
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, (64<<10)+1))
	var env struct {
		wbAccount
		Code *int
		Data *wbAccount
	}
	if err != nil || len(raw) > 64<<10 || json.Unmarshal(raw, &env) != nil || env.Code != nil && *env.Code != 0 {
		return ""
	}
	user := env.wbAccount
	if env.Data != nil {
		user = *env.Data
	}
	if user.UID == "" || user.UID != c.Subject {
		return ""
	}
	return user.displayName()
}

func (e *engine) syncProfile(w http.ResponseWriter, r *http.Request) {
	var in p.CatalogRequest
	if !readJSON(w, r, 4096, &in) {
		return
	}
	if !e.manualMu.TryLock() {
		bad(w, 409, "busy")
		return
	}
	defer e.manualMu.Unlock()
	if f := e.updateProfile(r.Context(), in); f.code != "" {
		reject(w, f, "before_send")
		return
	}
	if !e.publishSnapshot(r.Context()) {
		bad(w, 503, "snapshot")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (e *engine) updateProfile(ctx context.Context, in p.CatalogRequest) failure {
	e.mu.Lock()
	a := e.state.Accounts[in.AccountRef]
	now := time.Now()
	if a == nil || !e.reportNames || e.adapter == nil || !e.activeLocked() || !a.leased(now) ||
		a.Owner != in.OwnerEpoch || e.state.Epoch != in.Epoch || a.State != "ready" || now.Before(a.RetryAt) ||
		a.maintenance != maintenanceIdle || a.Secret.ExpiresAt == nil || !a.Secret.ExpiresAt.After(now.Add(45*time.Second)) {
		e.mu.Unlock()
		return failure{"notReady", 409, 0}
	}
	if now.Sub(a.profileChecked) < 30*time.Second {
		e.mu.Unlock()
		return failure{"profileCooldown", 429, 30}
	}
	a.profileChecked, a.maintenance = now, maintenanceShared
	secret, deadline := a.Secret, a.lease.Add(-leaseMargin)
	e.mu.Unlock()

	call, cancel := context.WithDeadline(ctx, minTime(deadline, now.Add(5*time.Second)))
	defer cancel()
	name := e.adapter.Profile(call, secret)
	e.mu.Lock()
	defer e.mu.Unlock()
	a.maintenance = maintenanceIdle
	if e.state.Accounts[in.AccountRef] != a || a.Owner != in.OwnerEpoch || in.Epoch != e.state.Epoch || !e.activeLocked() || !a.leased(time.Now()) {
		return failure{"staleOwner", 409, 0}
	}
	if call.Err() != nil || name == "" || !p.ValidNickname(name) {
		return failure{"profileUnavailable", 502, 0}
	}
	if a.Secret.Nickname != name {
		a.Secret.Nickname = name
		if e.saveLocked() != nil {
			return failure{"storage", 503, 0}
		}
	}
	return failure{}
}

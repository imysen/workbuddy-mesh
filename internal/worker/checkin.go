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

// Domestic daily-checkin has an empty request and may return no data at all.
// A lost acknowledgement must be followed by a read, not a second POST to claim.
func (w *workBuddy) Checkin(ctx context.Context, c credential, verify bool) (p.CheckinResult, failure) {
	if verify {
		var st struct {
			Active  *bool `json:"active"`
			Checked *bool `json:"today_checked_in"`
		}
		f := w.read(ctx, "POST", workOrigin+"/v2/billing/meter/checkin-activity-status", c, []byte("{}"), &st)
		result := p.CheckinResult{State: "unknown", RetryAfter: f.wait}
		switch {
		case f.code != "":
			return result, f
		case st.Checked != nil && *st.Checked:
			result.State = "already"
		case st.Active != nil && !*st.Active:
			result.State = "inactive"
		case st.Active != nil && st.Checked != nil:
			result.State = "unsigned"
		}
		return result, f
	}
	res, f := w.request(ctx, "POST", workOrigin+"/v2/billing/meter/daily-checkin", c, []byte("{}"))
	if f.code != "" {
		return p.CheckinResult{State: "unknown"}, f
	}
	defer res.Body.Close()
	var env struct {
		Code         *int
		Msg, Message string
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, 65537))
	if err != nil || len(data) > 65536 || json.Unmarshal(data, &env) != nil || env.Code == nil {
		f = retryDelay(res, classifyResponse(res, -1, ""))
		return p.CheckinResult{State: "unknown", RetryAfter: f.wait}, f
	}
	if env.Msg == "" {
		env.Msg = env.Message
	}
	code := *env.Code
	if code == 0 && res.StatusCode == 200 {
		return p.CheckinResult{State: "success"}, failure{}
	}
	f = retryDelay(res, classifyResponse(res, code, env.Msg))
	result := p.CheckinResult{State: "failed", RetryAfter: f.wait}
	msg := strings.ToLower(env.Msg)
	contains := func(values ...string) bool {
		for _, v := range values {
			if strings.Contains(msg, v) {
				return true
			}
		}
		return false
	}
	switch {
	case f.code != "upstreamError":
		// Authorization, gateway and rate-limit responses take precedence.
		return result, f
	case contains("不支持", "not supported", "unsupported"):
		result.State = "unsupported"
	case contains("未开启", "已结束", "not started"):
		result.State = "inactive"
	case contains("失败", "fail", "不足", "稍后重试", "try again"):
		if code == 10001 && contains("稍后重试", "try again") || code == 10000 && res.StatusCode >= 500 {
			result.State = "temporary"
		}
	case (code == 10001 || code == 14001) && contains("已签到", "已经签到", "already checked in", "already signed in", "already checkin"):
		result.State = "already"
	case code == 10001 && strings.TrimSpace(msg) == "":
		result.State = "unknown"
	case res.StatusCode >= 500 && code == 10000:
		result.State = "temporary"
	}
	return result, failure{}
}

func (e *engine) checkin(w http.ResponseWriter, r *http.Request) {
	var req p.CheckinRequest
	if !readJSON(w, r, 4096, &req) {
		return
	}
	result, f := e.runCheckin(r.Context(), req)
	if f.code != "" {
		reject(w, f, "before_send")
		return
	}
	reply(w, 200, result)
}

func (e *engine) runCheckin(ctx context.Context, req p.CheckinRequest) (p.CheckinResult, failure) {
	in := req.Target
	e.mu.Lock()
	a := e.state.Accounts[in.AccountRef]
	now := time.Now()
	if e.adapter == nil || !e.activeLocked() || a == nil || a.Owner != in.OwnerEpoch || e.state.Epoch != in.Epoch ||
		!a.leased(now) || p.CheckinDay(now) != req.Day || a.maintenance != maintenanceIdle ||
		(a.State != "ready" && a.State != "exhausted") || a.State != "exhausted" && now.Before(a.RetryAt) ||
		a.Secret.ExpiresAt == nil || !a.Secret.ExpiresAt.After(now.Add(45*time.Second)) ||
		a.Secret.RefreshToken == "" || a.Secret.AccessToken == "" {
		e.mu.Unlock()
		return p.CheckinResult{}, failure{"notReady", 409, 0}
	}
	if a.CheckedDay == req.Day {
		e.mu.Unlock()
		return p.CheckinResult{State: "already"}, failure{}
	}
	verify := req.Verify || a.UncertainDay == req.Day
	if !verify {
		a.UncertainDay = req.Day
		if e.saveLocked() != nil {
			e.mu.Unlock()
			return p.CheckinResult{}, failure{"storage", 503, 0}
		}
	}
	initialState := a.State
	a.maintenance = maintenanceShared
	secret, deadline := a.Secret, a.lease.Add(-leaseMargin)
	e.mu.Unlock()

	call, cancel := context.WithDeadline(ctx, minTime(deadline, now.Add(8*time.Second)))
	defer cancel()
	result, f := e.adapter.Checkin(call, secret, verify)
	e.mu.Lock()
	defer e.mu.Unlock()
	a.maintenance = maintenanceIdle
	if e.state.Accounts[in.AccountRef] != a || a.Owner != in.OwnerEpoch || e.state.Epoch != in.Epoch ||
		!e.activeLocked() || !a.leased(time.Now()) {
		return p.CheckinResult{State: "unknown"}, failure{}
	}
	switch {
	case terminalAuth(f.code) || f.code == "authorizationRequired":
		if a.acceptMaintenance(initialState, f) {
			a.failAt(f, "quota")
		}
		result.State = "auth"
		if f.code == "accountRestricted" {
			result.State = "restricted"
		}
	case f.status == 429:
		result.State = "limited"
	case f.code == "permissionDenied" || f.code == "gatewayAuth":
		result.State = "denied"
	}
	if result.Done() {
		a.CheckedDay = req.Day
		// Let the normal lease-checked balance reader reconcile the actual grant.
		a.NeedsBalance = true
		if a.State == "exhausted" {
			a.RetryAt = time.Time{}
		}
		a.checked = time.Time{}
	}
	if result.State != "unknown" && (!verify || result.Done() || result.State == "unsigned") {
		a.UncertainDay = ""
	}
	if e.saveLocked() != nil {
		return p.CheckinResult{State: "unknown"}, failure{}
	}
	signal(e.updates)
	return result, failure{}
}

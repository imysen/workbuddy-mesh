package worker

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
	p "workbuddymesh/internal/protocol"
)

func TestDailyCheckinResults(t *testing.T) {
	for _, tc := range []struct {
		status     int
		body, want string
	}{
		{200, `{"code":0}`, "success"},
		{400, `{"code":10001,"msg":"今日已签到"}`, "already"},
		{400, `{"code":14001,"message":"今天已经签到"}`, "already"},
		{400, `{"code":10001,"msg":"签到失败，已签到天数不足 7 天"}`, "failed"},
		{500, `{"code":10001,"msg":"签到失败，请稍后重试"}`, "temporary"},
		{400, `{"code":10001,"msg":"企业账号不支持该操作"}`, "unsupported"},
		{400, `{"code":10001}`, "unknown"},
		{200, `<html>`, "unknown"},
		{401, `{"code":10001,"msg":"今日已签到"}`, "auth"},
		{403, `{"code":11140,"msg":"request illegal"}`, "restricted"},
		{429, `{"code":10001,"msg":"稍后重试"}`, "limited"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			e, _, _ := workerFixture(t)
			a := e.state.Accounts["A"]
			exp := time.Now().Add(time.Hour)
			a.Secret.ExpiresAt = &exp
			calls := 0
			e.adapter = &workBuddy{client: &http.Client{Transport: lookupFunc(func(r *http.Request) (*http.Response, error) {
				calls++
				b, _ := io.ReadAll(r.Body)
				if r.URL.String() != workOrigin+"/v2/billing/meter/daily-checkin" || r.Method != "POST" || string(b) != "{}" || r.Header.Get("Authorization") == "" || r.Header.Get("X-User-Id") != "A" || r.Header.Get("X-Refresh-Token") != "" {
					t.Fatal("unexpected billing request")
				}
				return &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
			})}}
			req := p.CheckinRequest{Day: p.CheckinDay(time.Now()), Target: p.CatalogRequest{AccountRef: "A", OwnerEpoch: 1, Epoch: 1}}
			got, f := e.runCheckin(t.Context(), req)
			if f.code != "" || got.State != tc.want || !a.NeedsBalance && got.Done() || got.Done() != (a.CheckedDay == req.Day) {
				t.Fatal(got, f)
			}
			if got.Done() {
				again, _ := e.runCheckin(t.Context(), req)
				if !again.Done() || calls != 1 {
					t.Fatal("duplicate write")
				}
			}
			if tc.want == "auth" && a.State != "auth_pending" || tc.want == "restricted" && a.State != "restricted" {
				t.Fatal(a.State)
			}
		})
	}
}

func TestCheckinRecoveryAndOwnerFence(t *testing.T) {
	e, _, pair := workerFixture(t)
	a := e.state.Accounts["A"]
	exp := time.Now().Add(time.Hour)
	a.Secret.ExpiresAt = &exp
	a.State = "exhausted"
	a.RetryAt = exp
	writes, reads := 0, 0
	adapter := &workBuddy{client: &http.Client{Transport: lookupFunc(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/daily-checkin") {
			writes++
			return nil, errors.New("simulated lost response")
		}
		if !strings.HasSuffix(r.URL.Path, "/checkin-activity-status") {
			t.Fatal("unexpected endpoint")
		}
		reads++
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"code":0,"data":{"active":true,"today_checked_in":true}}`))}, nil
	})}}
	e.adapter = adapter
	req := p.CheckinRequest{Day: p.CheckinDay(time.Now()), Target: p.CatalogRequest{AccountRef: "A", OwnerEpoch: 2, Epoch: 1}}
	if _, f := e.runCheckin(t.Context(), req); f.status != 409 {
		t.Fatal("accepted wrong owner")
	}
	req.Target.OwnerEpoch = 1
	if got, _ := e.runCheckin(t.Context(), req); got.State != "unknown" {
		t.Fatal(got)
	}
	e.close()
	restored, err := newEngine(e.svc, pair)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.close()
	restored.session, restored.enabled, restored.adapter = true, true, adapter
	restored.state.Accounts["A"].lease = time.Now().Add(time.Minute)
	got, f := restored.runCheckin(t.Context(), req)
	if f.code != "" || !got.Done() || reads != 1 || writes != 1 || !restored.state.Accounts["A"].RetryAt.IsZero() {
		t.Fatal(got, f, reads, writes)
	}
}

func TestLimitDetailsNegotiation(t *testing.T) {
	e, _, _ := workerFixture(t)
	a := e.state.Accounts["A"]
	now := time.Now()
	a.finishChat("m", "failed", &failure{"modelUnavailable", 400, 0}, nil, now)
	a.finishChat("m", "failed", &failure{"modelLimited", 429, 60}, nil, now.Add(time.Second))
	if e.snapshot().Accounts[0].LimitInfo != nil {
		t.Fatal("unnegotiated detail")
	}
	e.reportLimits = true
	snap := e.snapshot()
	info := snap.Accounts[0].LimitInfo["m"]
	if snap.Validate() != nil || info.Reason != "modelUnavailable" || !info.StartedAt.Equal(now) || snap.Accounts[0].Limited["m"].Sub(info.StartedAt) != 6*time.Hour {
		t.Fatal("shorter limit overwrote active cooldown", info)
	}
	delete(snap.Accounts[0].Limited, "m")
	if snap.Validate() == nil {
		t.Fatal("orphan detail")
	}
}

package worker

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestBoundedReviewAndErasure(t *testing.T) {
	e, _, _ := workerFixture(t)
	a := e.state.Accounts["A"]
	x := new(catalogFixture)
	e.adapter = &workBuddy{client: &http.Client{Transport: x}}
	a.failAt(failure{"authorizationRequired", 403, 0}, "quota")
	e.maintain(t.Context(), "A")
	if a.State != "auth_pending" || x.billing.Load() != 0 {
		t.Fatal("immediate retry")
	}
	a.RetryAt = time.Time{}
	e.maintain(t.Context(), "A")
	if a.State != "ready" || x.billing.Load() != 1 {
		t.Fatal(a.State)
	}
	x.complete = true
	a.failAt(failure{"authorizationRequired", 403, 0}, "models")
	a.RetryAt = time.Time{}
	e.maintain(t.Context(), "A")
	if a.State != "ready" || x.billing.Load() != 1 {
		t.Fatal("model review queried billing or failed", a.State)
	}
	e.reportReview = true
	previous := a.Observed
	a.fail(failure{"authorizationRequired", 403, 0})
	a.RetryAt = time.Time{}
	e.maintain(t.Context(), "A")
	e.maintain(t.Context(), "A")
	if a.State != "auth_review" || x.billing.Load() != 2 {
		t.Fatal("quota does not attest chat permission", a.State)
	}
	if !a.held() || a.Observed == previous || a.ReviewResult != "quota_ok" {
		t.Fatal("billing not recorded or restored chat access")
	}
	for _, modern := range []bool{true, false} {
		e.reportReview = modern
		found := false
		for _, acct := range e.snapshot().Accounts {
			if acct.AccountRef == "A" {
				found = true
				if (acct.ReviewResult == "quota_ok") != modern || acct.Validate() != nil {
					t.Fatal("snapshot negotiation", modern)
				}
			}
		}
		if !found {
			t.Fatal("missing review snapshot")
		}
	}
	purge := func(want int) {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/internal/v1/accounts/purge", strings.NewReader(`{"accountRef":"A","ownerEpoch":1,"epoch":1}`))
		req.Header.Set("Content-Type", "application/json")
		e.purgeAccount(rec, req)
		if rec.Code != want {
			t.Fatal(rec.Code)
		}
	}
	a.inFlight = 1
	purge(409)
	a.inFlight = 0
	a.Owner = 2
	purge(409)
	a.Owner = 1
	purge(204)
	purge(204)
	if e.state.Accounts["A"] != nil || e.state.Accounts["B"] == nil {
		t.Fatal("purge scope")
	}
}
func TestPartialModelReviewStops(t *testing.T) {
	e, _, _ := workerFixture(t)
	a := e.state.Accounts["A"]
	x := new(catalogFixture)
	e.adapter = &workBuddy{client: &http.Client{Transport: x}}
	a.failAt(failure{"authorizationRequired", 403, 0}, "models")
	a.RetryAt = time.Time{}
	e.maintain(t.Context(), "A")
	e.maintain(t.Context(), "A")
	if a.State != "auth_review" || x.config.Load() != 1 || x.personal.Load() != 1 || x.billing.Load() != 0 {
		t.Fatal("partial model review should stop", a.State)
	}
}
func TestRefreshEvidence(t *testing.T) {
	for _, tc := range []struct {
		status, code int
		want         string
	}{{403, 12153, "sessionDead"}, {401, 0, "renewRejected"}, {502, 0, "refreshUnknown"}} {
		w := &workBuddy{client: &http.Client{Transport: wbReply{tc.status, tc.code}}}
		_, f := w.Refresh(t.Context(), credential{RefreshToken: "fixture"})
		if f.code != tc.want {
			t.Fatal(f)
		}
	}
	resp := &http.Response{StatusCode: 401, Header: make(http.Header)}
	resp.Header.Set("Content-Type", "text/html")
	if classifyResponse(resp, 0, "").code != "gatewayAuth" {
		t.Fatal("gateway")
	}
	resp.Header.Set("WWW-Authenticate", `Bearer error="invalid_token", error_description="token revoked"`)
	if classifyResponse(resp, 0, "").code != "credentialRevoked" {
		t.Fatal("revoked")
	}
	resp.StatusCode = 200
	if classifyResponse(resp, 11140, "request illegal").code != "accountRestricted" || classifyResponse(resp, 11140, "model rate limit").code != "modelLimited" {
		t.Fatal("ambiguous code")
	}
}

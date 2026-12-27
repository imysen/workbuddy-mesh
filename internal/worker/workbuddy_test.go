package worker

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	p "workbuddymesh/internal/protocol"
)

type wbReply struct{ status, code int }

func (b wbReply) RoundTrip(*http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: b.status, Header: http.Header{"Content-Type": {"application/json; charset=utf-8"}}, Body: io.NopCloser(strings.NewReader(fmt.Sprintf(`{"code":%d}`, b.code)))}, nil
}
func TestWBEnvelopeError(t *testing.T) {
	in := p.ExecutionRequest{Operation: p.ChatCompletions, Payload: []byte(`{"model":"demo","messages":[{"role":"user","content":"hello"}]}`)}
	for _, tc := range []struct {
		status, code int
		want         string
	}{{200, 12153, "sessionDead"}, {200, 11212, "authorizationExpired"}, {200, 12005, "accountRestricted"}, {403, 12005, "accountRestricted"}, {429, 0, "modelLimited"}, {402, 0, "quotaExhausted"}, {200, 11217, "upstreamError"}} {
		w := &workBuddy{client: &http.Client{Transport: wbReply{tc.status, tc.code}}}
		if r, f := w.Execute(context.Background(), credential{}, in); r != nil || f.code != tc.want {
			t.Errorf("%d/%d classified as %s", tc.status, tc.code, f.code)
		}
	}
	for _, code := range []int{11217, 12151} {
		w := &workBuddy{client: &http.Client{Transport: wbReply{200, code}}}
		if c, f := w.Poll(context.Background(), []byte("local")); c != nil || f.code != "" {
			t.Errorf("waiting for scan: %v", f)
		}
		if _, f := w.Models(context.Background(), credential{}); f.code == "waitingForScan" {
			t.Fatal("catalog treated as pending QR login")
		}
	}
}

type catalogFixture struct {
	config, personal, billing atomic.Int32
	deny, complete, emptyCLI  bool
}

func (x *catalogFixture) RoundTrip(req *http.Request) (*http.Response, error) {
	var data string
	switch req.URL.Path {
	case "/v3/config":
		x.config.Add(1)
		data = `{"models":[{"id":"m"},{"id":"disabled","disabled":true},{"id":"image","tags":["text-to-image"]}]}`
	case "/console/enterprises/personal/models":
		x.personal.Add(1)
		if x.emptyCLI {
			data = `{"models":[],"agents":[]}`
			break
		}
		if x.complete {
			data = `{"models":[{"id":"cli-model"}],"agents":[{"name":"cli","models":["cli-model"]}]}`
			break
		}
		if x.deny {
			return wbReply{200, 12005}.RoundTrip(req)
		}
		return wbReply{500, 1}.RoundTrip(req)
	case "/v2/billing/meter/get-user-resource":
		x.billing.Add(1)
		data = `{"Response":{"Data":{"Accounts":[{"CapacityRemain":42}],"TotalCount":1}}}`
	default:
		return nil, fmt.Errorf("unexpected request %s", req.URL.Path)
	}
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"code":0,"data":` + data + `}`))}, nil
}
func TestCatalogSeparatedFromBilling(t *testing.T) {
	e, _, _ := workerFixture(t)
	x := new(catalogFixture)
	e.adapter = &workBuddy{client: &http.Client{Transport: x}}
	a := e.state.Accounts["A"]
	expires := time.Now().Add(time.Hour)
	a.Secret.ExpiresAt = &expires
	e.maintain(t.Context(), "A")
	if x.billing.Load() != 0 {
		t.Fatal("fresh idle account polled")
	}
	old := time.Now().Add(-12 * time.Hour)
	a.Observed = &old
	e.maintain(t.Context(), "A")
	if x.config.Load() != 0 || x.personal.Load() != 0 || x.billing.Load() != 1 || a.State != "ready" {
		t.Fatal("balance polling performed directory lookup or failed")
	}
	observed := a.Observed
	req := p.CatalogRequest{Epoch: 1, AccountRef: "A", OwnerEpoch: 1}
	out, f := e.queryModels(t.Context(), req)
	if f.code != "" || !out.Partial || !slices.Equal(out.Models, []string{"m"}) || x.billing.Load() != 1 || observed != a.Observed {
		t.Fatal("partial catalog should not affect billing", out, f)
	}
	req.OwnerEpoch = 2
	if _, f = e.queryModels(t.Context(), req); f.code == "" || x.config.Load() != 1 {
		t.Fatal("stale ownership sent request")
	}
	req.OwnerEpoch = 1
	x.complete = true
	if _, f = e.queryModels(t.Context(), req); f.code != "" || !slices.Contains(a.Models, "cli-model") {
		t.Fatal("complete catalog", f)
	}
	x.complete = false
	if next, fail := e.queryModels(t.Context(), req); fail.code != "" || !next.Partial || !slices.Contains(a.Models, "cli-model") {
		t.Fatal("partial overwrote capabilities", fail)
	}
	x.emptyCLI = true
	if next, fail := e.queryModels(t.Context(), req); fail.code != "" || next.Partial || slices.Contains(a.Models, "cli-model") {
		t.Fatal("successful empty personal list failed to remove model", fail)
	}
	x.emptyCLI = false
	x.deny = true
	if _, f = e.queryModels(t.Context(), req); f.code != "accountRestricted" || a.State != "restricted" {
		t.Fatal("account restriction hidden by partial success")
	}
}

func TestCatalogEffortOverridesReachChat(t *testing.T) {
	var reads atomic.Int32
	var got string
	client := &http.Client{Transport: lookupFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/v2/chat/completions" {
			var body struct {
				Effort string `json:"reasoning_effort"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			got = body.Effort
			// Only the outbound body matters here, no stream is needed.
			return wbReply{503, 1}.RoundTrip(r)
		}
		var data string
		if reads.Add(1) > 2 {
			data = `{"models":[{"id":"deepseek-test","reasoning":false}]}`
		} else if r.URL.Path == "/v3/config" {
			data = `{"models":[{"id":"cn:deepseek-test","reasoning":{"supportedEfforts":["low","medium"],"defaultEffort":"low","effort":"high"}}]}`
		} else {
			data = `{"models":[{"id":"deepseek-test","reasoning":{"supportedEfforts":["high"]}},{"id":"deepseek-second","reasoning":{"effort":"minimal"}}],"agents":[{"name":"cli","models":["deepseek-test","deepseek-second"]}]}`
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"code":0,"data":` + data + `}`))}, nil
	})}
	w := &workBuddy{client: client}
	chat := func(adapter *workBuddy, model, effort, want string) {
		t.Helper()
		in := testOrder("catalog")
		body := map[string]any{"model": model, "messages": []map[string]string{{"role": "user", "content": "test"}}}
		if effort != "" {
			body["reasoning_effort"] = effort
		}
		in.Payload, _ = json.Marshal(body)
		got = ""
		adapter.Execute(t.Context(), credential{}, in)
		if got != want {
			t.Errorf("%s: requested %q, got %q, want %q", model, effort, got, want)
		}
	}
	if _, f := w.Models(t.Context(), credential{}); f.code != "" {
		t.Fatal(f)
	}
	chat(w, "deepseek-test", "high", "medium")
	chat(w, "deepseek-test", "", "low")
	chat(w, "deepseek-second", "", "minimal")
	chat(&workBuddy{client: client}, "deepseek-test", "high", "high")
	if _, f := w.Models(t.Context(), credential{}); f.code != "" {
		t.Fatal(f)
	}
	chat(w, "deepseek-test", "high", "medium")
	if reads.Load() != 4 {
		t.Fatal("unexpected catalog lookup during chat")
	}
}

func TestScanExpiryAndAbandonment(t *testing.T) {
	e, _, _ := workerFixture(t)
	task := &authorization{Request: p.AuthorizationRequest{Epoch: 1}, Opaque: []byte("local"), Progress: p.AuthorizationProgress{Status: "pending", ExpiresAt: time.Now().Add(time.Second * 30), VerificationURI: "https://www.workbuddy.cn/login?state=local"}}
	e.state.Tasks["scan"] = task
	r := httptest.NewRequest("GET", "/internal/v1/authorizations/scan", nil)
	r.SetPathValue("id", "scan")
	e.progress(httptest.NewRecorder(), r)
	if time.Until(task.Progress.ExpiresAt) < 9*time.Minute {
		t.Fatal("active scan was not renewed")
	}
	e.adapter = &workBuddy{client: &http.Client{Transport: wbReply{410, 1}}}
	e.poll(t.Context(), "scan")
	if task.Progress.Status != "expired" || task.Progress.VerificationURI != "" || len(task.Opaque) > 0 {
		t.Fatal("upstream expiry must clear QR before local deadline")
	}
	task.Progress.Status = "pending"
	task.Progress.ExpiresAt = time.Now().Add(-time.Second)
	e.progress(httptest.NewRecorder(), r)
	if task.Progress.Status != "failed" || task.Progress.ErrorCode != "scanInactive" {
		t.Fatal("abandoned task revived or misreported as upstream expiry")
	}
	for code, want := range map[int]string{12005: "licenseSeatLimit", 11212: "licenseExpired", 11216: "trialExpired"} {
		w := &workBuddy{client: &http.Client{Transport: wbReply{200, code}}}
		if _, f := w.Poll(t.Context(), []byte("local")); f.code != want {
			t.Errorf("%d: got %s", code, f.code)
		}
	}
	if !scanExpired("二维码已失效") || !scanExpired("state expired") || scanExpired("Token expired") {
		t.Fatal("wrong QR expiry classification")
	}
}

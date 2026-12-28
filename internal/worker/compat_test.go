package worker

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	p "workbuddymesh/internal/protocol"
)

func TestChatErrorScopes(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		status            int
		body, code, state string
		want              int
		limited           bool
	}{
		{413, `{"code":11140,"msg":"request illegal"}`, "upstreamRequestTooLarge", "ready", 413, false},
		{400, `{"code":11101}`, "badParams", "ready", 400, false},
		{404, `{"code":"11102"}`, "modelMissing", "ready", 400, false},
		{400, `{"error":{"code":11158}}`, "modelUnavailable", "ready", 400, true},
		{200, `{"code":429,"error":{"code":"6021"}}`, "upstreamBusy", "ready", 503, false},
		{400, `{"error":{"code":"11115"}}`, "promptTooLong", "ready", 400, false},
		{400, `{"code":11129}`, "badParams", "ready", 400, false},
		{400, `{"code":11152}`, "badParams", "ready", 400, false},
		{400, `{"code":11135}`, "invalidImage", "ready", 400, false},
		{400, `{"code":11148}`, "toolMismatch", "ready", 400, false},
		{400, `{"code":11151}`, "emptyContent", "ready", 400, false},
		{200, `{"code":0,"data":{"code":11134}}`, "upstreamBusy", "ready", 503, false},
		{429, `{"code":"6004"}`, "modelLimited", "ready", 429, true},
		{429, `{"code":6021}`, "upstreamBusy", "ready", 503, false},
		{429, `{"code":6020}`, "upstreamBusy", "ready", 503, false},
		{429, `{"code":14018}`, "quotaExhausted", "exhausted", 429, false},
		{429, `{"code":14003}`, "modelBusy", "ready", 503, true},
		{429, `{"code":11140,"msg":"request illegal","displayMsg":"access denied"}`, "accountRestricted", "restricted", 403, false},
		{401, `{"code":11101}`, "authorizationRequired", "auth_pending", 403, false},
		{429, `{}`, "modelLimited", "ready", 429, true},
	} {
		r := &http.Response{StatusCode: tc.status, Header: http.Header{"Retry-After": {"90"}}}
		f := chatRetry(r, p.DecodeChatError([]byte(tc.body)), nil)
		a := localAccount{State: "ready"}
		a.finishChat("m", "failed", &f, &p.ExecutionOptions{SoftSeconds: 600, BackoffSeconds: 1200, EmptySeconds: 600}, now)
		if f.code != tc.code || f.status != tc.want || a.State != tc.state || a.Failures != 0 || a.Limited["m"].After(now) != tc.limited || a.Limited["other"].After(now) {
			t.Errorf("%s: got %+v, state %s, limits %v", tc.body, f, a.State, a.Limited)
		}
		if tc.code == "modelLimited" && a.Limited["m"].Before(now.Add(90*time.Second)) {
			t.Error("lost Retry-After", tc.code)
		}
		if tc.code == "modelBusy" && a.Limits["m"] != 0 {
			t.Error("busy raised rate limit backoff")
		}
	}
}
func TestRegularPackageReportedBalance(t *testing.T) {
	n := int64(20)
	pkg := (creditBatch{CapacitySize: 100, CapacityUsed: 100, CapacityRemain: &n}).batch(0)
	if pkg.RemainingCredits == nil || *pkg.RemainingCredits != "20" || knownEmpty([]p.Package{pkg}, time.Now()) {
		t.Fatal("valid package marked empty")
	}
}
func TestCacheKeyAtProvider(t *testing.T) {
	var got string
	w := workBuddy{client: &http.Client{Transport: lookupFunc(func(r *http.Request) (*http.Response, error) {
		var m map[string]any
		if err := json.NewDecoder(r.Body).Decode(&m); err != nil {
			t.Fatal(err)
		}
		got, _ = m["prompt_cache_key"].(string)
		return wbReply{503, 1}.RoundTrip(r)
	})}}
	send := func(subject, extra string) string {
		in := testOrder("cache")
		in.Payload = []byte(`{"model":"m","messages":[{"role":"user","content":"hello"}],` + extra + "}")
		got = ""
		w.Execute(t.Context(), credential{Subject: subject}, in)
		if got == "" {
			t.Fatal("missing cache key")
		}
		return got
	}
	k := send("userA", `"conversation_id":"a"`)
	if k != send("userA", `"conversationId":"a"`) || k == send("userB", `"conversation_id":"a"`) || k == send("userA", `"conversation_id":"b"`) || send("userA", `"prompt_cache_key":"original"`) != "original" {
		t.Fatal("cache scope or explicit key")
	}
}

func TestChatFailureEnvelopeAndFirstEvent(t *testing.T) {
	reset := time.Now().In(cnZone).Add(3 * time.Minute).Format(wallTime)
	for _, tc := range []struct {
		media, body, code string
		status, wait      int
	}{
		{"application/json", `{"code":6004,"msg":"将在 ` + reset + ` UTC+8 重置"}`, "modelLimited", 429, 180},
		{"text/event-stream", ": ping\n\ndata: " + `{"error":{"code":11115,"message":"private-echo"}}` + "\n\n", "promptTooLong", 400, 0},
		{"text/event-stream", "data: " + `{"code":"6004"}` + "\n\n", "modelLimited", 429, 37},
		{"text/event-stream", "data: " + `{"error":{"code":6021}}` + "\n\n", "upstreamBusy", 503, 37},
	} {
		e, _, _ := workerFixture(t)
		e.adapter = &workBuddy{client: &http.Client{Transport: lookupFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {tc.media}, "Retry-After": {"37"}}, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
		})}}
		in := testOrder("event")
		payload, _ := json.Marshal(in)
		req := httptest.NewRequest("POST", "/internal/v1/executions", strings.NewReader(string(payload)))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		e.svc.handler().ServeHTTP(rec, req)
		var out p.WorkerError
		if rec.Code != tc.status || p.Decode(rec.Body.Bytes(), &out) != nil || out.ErrorCode != tc.code || out.RetryAfterSeconds > tc.wait || out.RetryAfterSeconds < tc.wait-2 || strings.Contains(rec.Body.String(), "private-echo") {
			t.Error(rec.Code, rec.Body.String())
		}
		if a := e.state.Accounts["A"]; a.State != "ready" || a.Failures > 0 || len(a.Limited) > 0 && tc.code != "modelLimited" {
			t.Fatal(tc.code, a.State)
		}
	}
}

func TestUpstreamPayloadTooLarge(t *testing.T) {
	e, _, _ := workerFixture(t)
	calls := 0
	e.adapter = &workBuddy{client: &http.Client{Transport: lookupFunc(func(*http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: 413, Header: http.Header{"Content-Type": {"text/html"}, "Retry-After": {"60"}}, Body: io.NopCloser(strings.NewReader("<html>private-echo</html>"))}, nil
	})}}
	in := testOrder("provider413")
	in.Operation = p.Responses
	in.Payload = []byte(`{"model":"m","input":"private-input"}`)
	payload, _ := json.Marshal(in)
	req := httptest.NewRequest("POST", "/internal/v1/executions", strings.NewReader(string(payload)))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	e.svc.handler().ServeHTTP(rec, req)
	var out p.WorkerError
	if rec.Code != 413 || p.Decode(rec.Body.Bytes(), &out) != nil || out.ErrorCode != "upstreamRequestTooLarge" || out.RetryAfterSeconds != 0 || out.Phase != "sent" || strings.Contains(rec.Body.String(), "private-") {
		t.Fatal(rec.Code, rec.Body.String())
	}
	if a := e.state.Accounts["A"]; calls != 1 || a.State != "ready" || a.Failures != 0 || !a.RetryAt.IsZero() || len(a.Limited) != 0 {
		t.Fatal("request size rejection caused retry or account cooldown", calls, a.State)
	}
	var raw []byte
	var receipt p.ExecutionReceipt
	if err := e.db.QueryRow("SELECT receipt FROM executions WHERE id=?", in.ExecutionID).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	if p.Decode(raw, &receipt) != nil || receipt.Outcome != "failed" || receipt.ErrorCode == nil || *receipt.ErrorCode != out.ErrorCode || receipt.RetryAfterSeconds != 0 || strings.Contains(string(raw), "private-") {
		t.Fatal("invalid or unsanitized receipt")
	}
}

func TestModelCooldownReasons(t *testing.T) {
	opts := &p.ExecutionOptions{SoftSeconds: 600}
	now := time.Now()
	a := localAccount{State: "ready"}
	for i, tc := range []struct{ status, code, want int }{
		{429, 14003, 10}, {429, 6004, 37}, {429, 11102, 37}, {400, 11102, 0},
		{400, 11158, 21600}, {400, 11158, 43200}, {404, 11158, 86400}, {400, 11158, 86400},
	} {
		r := &http.Response{StatusCode: tc.status, Header: http.Header{"Retry-After": {"37"}}}
		f := chatRetry(r, &p.ChatError{Code: tc.code}, opts)
		a.finishChat("m", "failed", &f, opts, now)
		if f.wait != tc.want || a.Limited["m"].After(now) != (tc.want > 0) || a.State != "ready" || a.Failures != 0 || !a.Limited["other"].IsZero() {
			t.Fatal(i, f, a.Limited)
		}
		now = now.Add(time.Duration(tc.want+1) * time.Second)
	}
	a.finishChat("m", "succeeded", &failure{}, opts, now)
	f := failure{"modelUnavailable", 400, 0}
	a.finishChat("m", "failed", &f, opts, now)
	if f.wait != 21600 {
		t.Fatal("did not clear permission backoff", f)
	}
}

func TestMidStreamErrorReceipt(t *testing.T) {
	for _, tc := range []struct {
		tail, code, outcome string
		wait                int
	}{
		{`{"code":0,"data":{"code":"6004","msg":"private-echo"}}`, "modelLimited", "failed", 37},
		{`{"error":{"code":6021,"message":"private-echo"}}`, "upstreamBusy", "failed", 37},
		{`{"error":{"message":"private-echo"}}`, "upstreamError", "unknown", 37},
		{"", "incompleteResponse", "unknown", 0},
	} {
		e, _, _ := workerFixture(t)
		body := "data: " + `{"choices":[{"index":0,"delta":{"content":"first"}}]}` + "\n\n"
		if tc.tail != "" {
			body += "data: " + tc.tail + "\n\n"
		}
		e.adapter = &workBuddy{client: &http.Client{Transport: lookupFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}, "Retry-After": {"37"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
		})}}
		in := testOrder("stream")
		in.Operation = p.Responses
		in.Payload = json.RawMessage(`{"model":"m","input":"hello","stream":true}`)
		payload, _ := json.Marshal(in)
		req := httptest.NewRequest("POST", "/internal/v1/executions", strings.NewReader(string(payload)))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		func() {
			defer func() {
				if r := recover(); r != http.ErrAbortHandler {
					t.Fatalf("expected aborted stream, got %v", r)
				}
			}()
			e.svc.handler().ServeHTTP(rec, req)
		}()
		var raw []byte
		var receipt p.ExecutionReceipt
		if err := e.db.QueryRow("SELECT receipt FROM executions WHERE id='stream'").Scan(&raw); err != nil {
			t.Fatal(err)
		}
		if p.Decode(raw, &receipt) != nil || receipt.Outcome != tc.outcome || receipt.ErrorCode == nil || *receipt.ErrorCode != tc.code || receipt.RetryAfterSeconds != tc.wait || receipt.Phase != "streaming" {
			t.Fatal(tc.code, string(raw))
		}
		if strings.Contains(string(raw)+rec.Body.String(), "private-echo") || !strings.Contains(rec.Body.String(), "first") || strings.Contains(rec.Body.String(), "response.completed") {
			t.Fatal("unexpected stream output")
		}
	}
}

package worker

import (
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	p "workbuddymesh/internal/protocol"
)

func TestCooldownIsolation(t *testing.T) {
	now := time.Now()
	o := &p.ExecutionOptions{SoftSeconds: 600, BackoffSeconds: 900, Failures: 2, BreakSeconds: 300, BreakMaxSeconds: 450}
	a := localAccount{State: "ready"}
	for _, want := range []int{600, 600, 600} {
		f := failure{"modelLimited", 429, 0}
		a.finishChat("m", "failed", &f, o, now)
		if f.wait != want || a.State != "ready" || a.Limited["m2"].After(now) {
			t.Fatal("model cooldown scope", f)
		}
	}
	f := failure{"upstreamQueued", 429, 1200}
	a.finishChat("m", "failed", &f, o, now)
	if !a.RetryAt.Equal(now.Add(1200 * time.Second)) {
		t.Fatal("Retry-After shortened")
	}
	a = localAccount{State: "ready"}
	for _, want := range []int{0, 300, 450} {
		f := failure{"networkError", 502, 0}
		a.finishChat("m", "unknown", &f, o, now)
		if f.wait != want {
			t.Fatal("breaker", f)
		}
	}
	a.fail(failure{"authorizationRequired", 403, 0})
	a.finishChat("m", "failed", &f, o, now)
	a.finishChat("m", "succeeded", &failure{}, o, now)
	if a.State != "auth_pending" {
		t.Fatal("late request cleared review")
	}
	a.finishChat("m", "failed", &failure{"credentialRevoked", 403, 0}, o, now)
	if !a.held() {
		t.Fatal("revocation lost")
	}
	if got := quotaRetry(time.Date(2026, 12, 31, 17, 0, 0, 0, time.UTC), 0); got.Day() != 2 || got.Hour() != 4 || got.Month() != 1 {
		t.Fatal(got)
	}
}
func TestWorkerExecutionOptions(t *testing.T) {
	e, f, _ := workerFixture(t)
	a := e.state.Accounts["A"]
	a.inFlight = 1
	e.total = 1
	o := p.ExecutionOptions{Concurrency: 2, SoftSeconds: 60, BackoffSeconds: 120, Failures: 2, BreakSeconds: 30, BreakMaxSeconds: 120, FirstSeconds: 120}
	for i, want := range []int{429, 200, 400} {
		in := testOrder([]string{"legacy", "enabled", "invalid"}[i])
		data, _ := json.Marshal(in)
		req := httptest.NewRequest("POST", "/internal/v1/executions", strings.NewReader(string(data)))
		req.Header.Set("Content-Type", "application/json")
		if i > 0 {
			if i == 2 {
				o.ClientName = "bad\r\nX-Bad: yes"
			}
			opts, _ := json.Marshal(o)
			req.Header.Set("X-Mesh-Options", string(opts))
		}
		w := httptest.NewRecorder()
		e.svc.handler().ServeHTTP(w, req)
		if w.Code != want {
			t.Fatal(i, w.Code, w.Body.String())
		}
	}
	if f.runs.Load() != 1 || a.inFlight != 1 {
		t.Fatal("concurrency accounting")
	}
}

type chatFixture struct{ t *testing.T }

func (x chatFixture) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Header.Get("Content-Encoding") != "gzip" || r.Header.Get("X-Product") != "Mesh" || r.Header.Get("X-Forwarded-For") != "" {
		x.t.Fatal("bad outbound headers")
	}
	z, err := gzip.NewReader(r.Body)
	if err != nil {
		x.t.Fatal(err)
	}
	b, err := io.ReadAll(z)
	if err != nil || !json.Valid(b) || len(b) < 65536 {
		x.t.Fatal("bad payload")
	}
	body := ": ping\n\ndata: {\"choices\":[{\"delta\":{\"reasoning_content\":\"example\"},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":7,\"completion_tokens\":1,\"prompt_tokens_details\":{\"cached_tokens\":5}}}\n\ndata: [DONE]\n\n"
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
}
func TestChatOptionsAndCache(t *testing.T) {
	wb := &workBuddy{client: &http.Client{Transport: chatFixture{t}}}
	for _, op := range []string{p.ChatCompletions, p.Responses} {
		for _, stream := range []bool{true, false} {
			in := testOrder("chat")
			in.Operation = op
			in.Options = &p.ExecutionOptions{FirstSeconds: 30, Gzip: true, ClientName: "Mesh", Fallback: true}
			text := strings.Repeat("x", 66000)
			body := map[string]any{"stream": stream, "model": "m", "input": text}
			if op == p.ChatCompletions {
				delete(body, "input")
				body["messages"] = []any{map[string]string{"role": "user", "content": text}}
			}
			in.Payload, _ = json.Marshal(body)
			res, f := wb.Execute(t.Context(), credential{}, in)
			if f.code != "" {
				t.Fatal(f)
			}
			data, err := io.ReadAll(res.Body)
			res.Body.Close()
			if err != nil || !strings.Contains(string(data), `"content":"example"`) && !strings.Contains(string(data), `"text":"example"`) {
				t.Fatal(err, string(data))
			}
			var u *p.Usage
			if stream {
				u, err = p.RelaySSE(op, strings.NewReader(string(data)), func([]byte) error { return nil })
			} else {
				u, err = p.ParseResponse(op, data)
			}
			if err != nil || u == nil || u.CachedTokens == nil || *u.CachedTokens != 5 {
				t.Fatal("lost cached tokens", err, string(data))
			}
		}
	}
}

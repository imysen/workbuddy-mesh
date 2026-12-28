package worker

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	p "workbuddymesh/internal/protocol"
)

func TestLargeExecutionReachesProviderIntact(t *testing.T) {
	e, _, _ := workerFixture(t)
	text := strings.Repeat("x", 5<<20) + "end-of-input"
	calls := 0
	e.adapter = &workBuddy{client: &http.Client{Transport: lookupFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		var chat struct{ Messages []struct{ Content string } }
		if err := json.NewDecoder(r.Body).Decode(&chat); err != nil || len(chat.Messages) != 1 || chat.Messages[0].Content != text {
			t.Fatal("provider received an invalid or truncated message", err)
		}
		stream := "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(stream))}, nil
	})}}
	in := testOrder("large")
	in.Operation = p.Responses
	in.Payload = []byte(`{"model":"m","input":"` + text + `"}`)
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	// Cross the former 24 MiB + 16 KiB RPC ceiling without having to
	// transcode a 25 MiB message at every stage of the adapter.
	body := io.MultiReader(strings.NewReader(strings.Repeat(" ", 20<<20)), bytes.NewReader(raw))
	req := httptest.NewRequest("POST", "/internal/v1/executions", body)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	e.svc.handler().ServeHTTP(rec, req)
	if rec.Code != 200 || calls != 1 || !strings.Contains(rec.Body.String(), `"text":"ok"`) {
		t.Fatalf("status %d, provider calls %d", rec.Code, calls)
	}
}

func TestManagementRPCStillRejectsOversizeBodies(t *testing.T) {
	e, _, _ := workerFixture(t)
	h := e.svc.handler()
	for _, path := range []string{"accounts/balance", "accounts/profile", "accounts/purge", "models/refresh", "authorizations"} {
		req := httptest.NewRequest("POST", "/internal/v1/"+path, strings.NewReader(strings.Repeat(" ", 16<<10)+"{}"))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		var out p.WorkerError
		if rec.Code != 413 || p.Decode(rec.Body.Bytes(), &out) != nil || out.ErrorCode != "requestTooLarge" || out.Phase != "before_send" {
			t.Errorf("%s: status %d, error %s", path, rec.Code, out.ErrorCode)
		}
	}
}

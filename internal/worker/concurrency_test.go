package worker

import (
	"bytes"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	p "workbuddymesh/internal/protocol"
)

func TestWorkerConcurrencyLimits(t *testing.T) {
	e, provider, _ := workerFixture(t)
	account := e.state.Accounts["A"]
	opt := p.ExecutionOptions{SoftSeconds: 60, BackoffSeconds: 120, Failures: 2, BreakSeconds: 30, BreakMaxSeconds: 120, FirstSeconds: 120}
	for i, c := range []struct{ limit, busy, total, want int }{
		{3, 1, 8, 200}, {64, 63, 70, 200}, {64, 64, 70, 429}, {0, 65, 72, 200}, {0, 1, math.MaxInt, 429}, {65, 0, 0, 400},
	} {
		account.inFlight, e.total = c.busy, c.total
		opt.Concurrency = c.limit
		opts, _ := json.Marshal(opt)
		body, _ := json.Marshal(testOrder("concurrency" + strconv.Itoa(i)))
		r := httptest.NewRequest("POST", "/internal/v1/executions", bytes.NewReader(body))
		r.Header.Set("X-Mesh-Options", string(opts))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		e.svc.handler().ServeHTTP(w, r)
		if w.Code != c.want || account.inFlight != c.busy || e.total != c.total {
			t.Fatalf("case %+v: status=%d busy=%d total=%d", c, w.Code, account.inFlight, e.total)
		}
	}
	if provider.runs.Load() != 3 {
		t.Fatal("unexpected provider calls", provider.runs.Load())
	}
}

func TestSnapshotCapacityNegotiation(t *testing.T) {
	e, _, _ := workerFixture(t)
	e.svc.cfg.CenterURL = "https://mesh.test"
	for _, c := range []struct {
		header string
		want   int
	}{{"64", 64}, {"0", p.UnboundedCapacity}, {"", 1}, {"65", 1}} {
		e.svc.client = &http.Client{Transport: lookupFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 204, Header: http.Header{"X-Mesh-Concurrency": {c.header}}, Body: http.NoBody}, nil
		})}
		if _, err := e.post(t.Context(), "snapshots", e.snapshot(), nil); err != nil {
			t.Fatal(err)
		}
		snap := e.snapshot()
		if snap.Capacity != p.UnboundedCapacity || len(snap.Accounts) != 2 || snap.Accounts[0].Capacity != c.want {
			t.Fatalf("header %q: capacity=%d", c.header, snap.Capacity)
		}
	}
}

package worker

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	p "workbuddymesh/internal/protocol"
)

type fakeProvider struct {
	officialAdapter
	runs             atomic.Int32
	refreshes        atomic.Int32
	started, release chan struct{}
	refreshError     failure
}

func (f *fakeProvider) Execute(_ context.Context, c credential, _ p.ExecutionRequest) (*http.Response, failure) {
	f.runs.Add(1)
	if c.Subject != "A" {
		return nil, failure{"wrongCredential", 500, 0}
	}
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"choices":[{"message":{"content":"ok"},"finish_reason":"stop"}]}`))}, failure{}
}
func (f *fakeProvider) Refresh(ctx context.Context, c credential) (credential, failure) {
	if f.refreshes.Add(1) == 1 {
		close(f.started)
	}
	select {
	case <-ctx.Done():
		return credential{}, failure{"networkError", 502, 0}
	case <-f.release:
	}
	next := time.Now().UTC().Add(time.Hour)
	c.RefreshToken = "rotated-local-test"
	c.ExpiresAt = &next
	return c, f.refreshError
}
func (f *fakeProvider) Models(context.Context, credential) (p.CatalogResult, failure) {
	return p.CatalogResult{Models: []string{"m"}}, failure{}
}
func (f *fakeProvider) Quota(ctx context.Context, c credential) ([]p.Package, *time.Time, failure) {
	now := time.Now().UTC()
	left := "7"
	return []p.Package{{PackageRef: "batch", RemainingCredits: &left}}, &now, failure{}
}
func workerFixture(t *testing.T) (*engine, *fakeProvider, tls.Certificate) {
	t.Helper()
	cfg, pair := makeIdentity(t, "west")
	svc := &service{cfg: cfg}
	e, err := newEngine(svc, pair)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(e.close)
	svc.engine = e
	f := &fakeProvider{started: make(chan struct{}), release: make(chan struct{})}
	e.adapter = f
	e.enabled = true
	e.session = true
	e.state.Epoch = 1
	e.state.PendingBoot = ""
	e.identityKey = make([]byte, 32)
	for _, id := range []string{"A", "B"} {
		packs, ob, _ := f.Quota(t.Context(), credential{})
		e.state.Accounts[id] = &localAccount{Ref: id, Owner: 1, State: "ready", Models: []string{"m"}, Packages: packs, Observed: ob, lease: time.Now().Add(time.Minute), Secret: credential{Subject: id, AccessToken: "local-only-access-" + id, RefreshToken: "local-only-refresh-" + id}}
	}
	if err := e.saveLocked(); err != nil {
		t.Fatal(err)
	}
	return e, f, pair
}
func testOrder(id string) p.ExecutionRequest {
	return p.ExecutionRequest{NodeID: "west", Epoch: 1, OwnerEpoch: 1, AccountRef: "A", ExecutionID: id, RequestID: "req_" + id, Deadline: time.Now().UTC().Add(time.Minute), Operation: p.ChatCompletions, Payload: json.RawMessage(`{"model":"m","messages":[{"role":"user","content":"private-input"}]}`)}
}
func TestWorkerNeverSubstitutesOrReplays(t *testing.T) {
	e, f, _ := workerFixture(t)
	h := e.svc.handler()
	send := func(in p.ExecutionRequest, want int) {
		t.Helper()
		b, err := json.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest("POST", "/internal/v1/executions", bytes.NewReader(b))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("got %d want %d: %s", w.Code, want, w.Body.String())
		}
	}
	a := e.state.Accounts["A"]
	a.State = "disabled"
	send(testOrder("disabled"), 503)
	a.State = "ready"
	a.lease = time.Now().Add(-time.Second)
	send(testOrder("old"), 409)
	if f.runs.Load() != 0 {
		t.Fatal("worker used another account")
	}
	a.lease = time.Now().Add(time.Minute)
	in := testOrder("only_once")
	send(in, 200)
	send(in, 409)
	in.RequestID = "changed"
	send(in, 409)
	if f.runs.Load() != 1 {
		t.Fatal("duplicate was sent")
	}
	var raw []byte
	if err := e.db.QueryRow(`SELECT data FROM vault`).Scan(&raw); err != nil || bytes.Contains(raw, []byte("local-only-")) {
		t.Fatal("unencrypted local credential", err)
	}
	if err := e.db.QueryRow(`SELECT receipt FROM executions WHERE id='only_once'`).Scan(&raw); err != nil || bytes.Contains(raw, []byte("private-input")) || bytes.Contains(raw, []byte("local-only-")) {
		t.Fatal("receipt content leak", err)
	}
}
func TestWorkerSingleRefreshAndUncertainRotation(t *testing.T) {
	for _, bad := range []bool{false, true} {
		e, f, _ := workerFixture(t)
		a := e.state.Accounts["A"]
		end := time.Now().UTC().Add(time.Second)
		a.Secret.ExpiresAt = &end
		if bad {
			f.refreshError = failure{"networkError", 502, 0}
		}
		var wg sync.WaitGroup
		wg.Go(func() { e.maintain(t.Context(), "A") })
		select {
		case <-f.started:
		case <-time.After(5 * time.Second):
			t.Fatal("refresh never started")
		}
		for range 10 {
			e.maintain(t.Context(), "A")
		}
		close(f.release)
		wg.Wait()
		e.maintain(t.Context(), "A")
		if f.refreshes.Load() != 1 {
			t.Fatal("credential was rotated more than once")
		}
		if bad && a.State != "refresh_unknown" || !bad && (a.State != "ready" || a.Secret.RefreshToken != "rotated-local-test") {
			t.Fatalf("bad refresh status %s", a.State)
		}
	}
}
func TestWorkerRecoveryAfterInterruptedSend(t *testing.T) {
	e, _, pair := workerFixture(t)
	e.state.Accounts["A"].RefreshStarted = true
	if err := e.saveLocked(); err != nil {
		t.Fatal(err)
	}
	for _, phase := range []string{"before_send", "sent", "streaming"} {
		in := testOrder(phase)
		v := p.ExecutionProgress{NodeID: in.NodeID, Epoch: 1, OwnerEpoch: 1, AccountRef: "A", ExecutionID: in.ExecutionID, RequestID: in.RequestID, Phase: "before_send"}
		if f := e.register(in, v); f.code != "" {
			t.Fatal(f.code)
		}
		if phase != "before_send" {
			v.Phase = phase
			if err := e.mark(v, "A"); err != nil {
				t.Fatal(err)
			}
		}
	}
	e.close()
	next, err := newEngine(e.svc, pair)
	if err != nil {
		t.Fatal(err)
	}
	defer next.close()
	if next.state.Accounts["A"].State != "refresh_unknown" || next.state.Accounts["A"].leased(time.Now()) {
		t.Fatal("crash reused old lease/refresh")
	}
	for phase, want := range map[string]string{"before_send": "rejected", "sent": "unknown", "streaming": "unknown"} {
		var raw []byte
		var rec p.ExecutionReceipt
		if err := next.db.QueryRow(`SELECT receipt FROM executions WHERE id=? AND acknowledged=0`, phase).Scan(&raw); err != nil || p.Decode(raw, &rec) != nil || rec.Outcome != want {
			t.Fatalf("bad recovery %s: %v", phase, err)
		}
	}
}

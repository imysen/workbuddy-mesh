package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	p "workbuddymesh/internal/protocol"
)

// Hold the provider response until a second request has actually finished.
type pausedMaintenance struct{ *fakeProvider }

func (f pausedMaintenance) pause(ctx context.Context) {
	close(f.started)
	select {
	case <-f.release:
	case <-ctx.Done():
	}
}

func (f pausedMaintenance) Quota(ctx context.Context, c credential) ([]p.Package, *time.Time, failure) {
	f.pause(ctx)
	return f.fakeProvider.Quota(ctx, c)
}

func (f pausedMaintenance) Models(ctx context.Context, c credential) (p.CatalogResult, failure) {
	f.pause(ctx)
	return f.fakeProvider.Models(ctx, c)
}

func (f pausedMaintenance) Profile(ctx context.Context, _ credential) string {
	f.pause(ctx)
	return "example"
}

func (f pausedMaintenance) Checkin(ctx context.Context, _ credential, _ bool) (p.CheckinResult, failure) {
	f.pause(ctx)
	return p.CheckinResult{State: "success"}, failure{}
}

func dispatchDuringMaintenance(e *engine) *httptest.ResponseRecorder {
	body, _ := json.Marshal(testOrder("during_maintenance"))
	req := httptest.NewRequest("POST", "/internal/v1/executions", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	e.svc.handler().ServeHTTP(w, req)
	return w
}

func TestChatDuringMaintenance(t *testing.T) {
	for _, op := range []string{"quota", "models", "profile", "checkin", "rotation"} {
		t.Run(op, func(t *testing.T) {
			e, f, _ := workerFixture(t)
			a := e.state.Accounts["A"]
			exp := time.Now().Add(time.Hour)
			e.reportNames = true
			e.adapter = pausedMaintenance{f}
			if op == "rotation" {
				exp = time.Now().Add(30 * time.Second)
				e.adapter = f
			}
			a.Secret.ExpiresAt = &exp
			a.NeedsBalance = op == "quota"
			in := p.CatalogRequest{AccountRef: "A", Epoch: 1, OwnerEpoch: 1}
			done := make(chan failure, 1)
			go func() {
				var err failure
				switch op {
				case "models":
					_, err = e.queryModels(t.Context(), in)
				case "profile":
					err = e.updateProfile(t.Context(), in)
				case "checkin":
					_, err = e.runCheckin(t.Context(), p.CheckinRequest{Target: in, Day: p.CheckinDay(time.Now())})
				default:
					e.maintain(t.Context(), "A")
				}
				done <- err
			}()
			select {
			case <-f.started:
			case err := <-done:
				t.Fatal("maintenance skipped", err)
			case <-time.After(5 * time.Second):
				close(f.release)
				<-done
				t.Fatal("maintenance stalled")
			}
			snap := e.snapshot()
			w := dispatchDuringMaintenance(e)
			close(f.release)
			if err := <-done; err.code != "" {
				t.Fatal(err)
			}
			if op == "rotation" {
				var reason p.WorkerError
				if w.Code != 503 || json.Unmarshal(w.Body.Bytes(), &reason) != nil || reason.ErrorCode != "credentialBusy" || reason.Phase != "before_send" || f.runs.Load() != 0 {
					t.Fatalf("rotation: %d %s", w.Code, w.Body)
				}
				return
			}
			if w.Code != 200 || f.runs.Load() != 1 {
				t.Fatalf("chat: %d %s", w.Code, w.Body)
			}
			for _, acct := range snap.Accounts {
				if acct.AccountRef == "A" && acct.State != "ready" {
					t.Fatal("maintenance blocked scheduling", acct.State)
				}
			}
			if !a.NeedsBalance {
				t.Fatal("overlapping chat lost its pending balance update")
			}
			e.adapter = f
			e.maintain(t.Context(), "A")
			if a.NeedsBalance {
				t.Fatal("uncontested balance update did not clear pending debit")
			}
		})
	}
}

type quotaHook struct {
	*fakeProvider
	beforeReturn func()
}

func (f quotaHook) Quota(ctx context.Context, c credential) ([]p.Package, *time.Time, failure) {
	packs, at, err := f.fakeProvider.Quota(ctx, c)
	f.beforeReturn()
	return packs, at, err
}

func TestLateQuotaPreservesChatFailure(t *testing.T) {
	for _, tc := range []struct{ code, state string }{
		{"credentialRevoked", "revoked"}, {"authorizationRequired", "auth_pending"},
		{"quotaExhausted", "exhausted"}, {"modelLimited", "ready"},
	} {
		t.Run(tc.code, func(t *testing.T) {
			e, f, _ := workerFixture(t)
			a := e.state.Accounts["A"]
			a.NeedsBalance = true
			e.adapter = quotaHook{f, func() {
				e.mu.Lock()
				defer e.mu.Unlock()
				a.finishChat("m", "failed", &failure{tc.code, 429, 60}, nil, time.Now())
			}}
			e.maintain(t.Context(), "A")
			if a.State != tc.state || tc.code == "modelLimited" && !a.Limited["m"].After(time.Now()) ||
				tc.code == "authorizationRequired" && a.CheckScope != "chat" {
				t.Fatalf("late balance overwrote %s: state=%s scope=%s", tc.code, a.State, a.CheckScope)
			}
		})
	}
}

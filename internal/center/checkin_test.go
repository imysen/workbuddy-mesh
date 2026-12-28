package center

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	p "workbuddymesh/internal/protocol"
)

func checkinAccount(t *testing.T, s *server) string {
	t.Helper()
	now := time.Now()
	a, err := acquireTest(s, grantFor("west"), now)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := acquireTest(s, grantFor("west"), now); err != nil || again != a {
		t.Fatal("ownership retry", err)
	}
	info := p.Account{AccountRef: a.AccountRef, OwnerEpoch: 1, State: "exhausted", Capacity: 1, Models: []string{"m"}}
	runSQL(t, s, "UPDATE accounts SET present=1,info=? WHERE ref=?", jsonText(info), a.AccountRef)
	return a.AccountRef
}

func TestCheckinQueueOneOwner(t *testing.T) {
	s := fixture(t)
	ref := checkinAccount(t, s)
	var calls atomic.Int32
	send := func(_ context.Context, a accountView, in p.CheckinRequest) p.CheckinResult {
		if in.Target.AccountRef != ref || in.Target.OwnerEpoch != 1 || a.NodeID != "west" || in.Verify {
			t.Error("incorrect checkin target")
		}
		calls.Add(1)
		return p.CheckinResult{State: "success"}
	}
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			if err := s.processCheckins(t.Context(), time.Now(), true, send); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	logs, err := readCheckins(s.db, "")
	if err != nil || len(logs) != 1 || calls.Load() != 1 || logs[0].Source != "login" || logs[0].State != "success" {
		t.Fatal(logs, calls.Load(), err)
	}
	if p.CheckinDay(time.Date(2026, 1, 1, 16, 0, 0, 0, time.UTC)) != "2026-01-02" {
		t.Fatal("wrong day")
	}
	list := []accountView{{Account: p.Account{AccountRef: ref}}}
	if err := todayCheckins(s.db, list, time.Now().Add(24*time.Hour)); err != nil || list[0].Checkin != nil {
		t.Fatal("stale daily state", err)
	}
}

func TestCheckinPlanAndManual(t *testing.T) {
	s := fixture(t)
	b, _ := testConsole(t, s)
	b.call("PUT", "/settings/checkin", `{"enabled":true,"login":true,"hours":[9,9]}`, 400, nil)
	b.call("PUT", "/settings/checkin", `{"enabled":false,"login":false,"hours":[9,21]}`, 200, nil)
	ref := checkinAccount(t, s)
	send := func(_ context.Context, _ accountView, _ p.CheckinRequest) p.CheckinResult {
		t.Fatal("unexpected checkin")
		return p.CheckinResult{}
	}
	if err := s.processCheckins(t.Context(), time.Now(), true, send); err != nil {
		t.Fatal(err)
	}
	payload := jsonText(map[string]any{"accountRefs": []string{ref, ref}})
	var result struct{ Queued int }
	b.call("POST", "/checkins", payload, 202, &result)
	if result.Queued != 1 {
		t.Fatal(result)
	}
	b.call("POST", "/checkins", payload, 202, &result)
	if result.Queued != 0 {
		t.Fatal("duplicate queued")
	}
	runSQL(t, s, "UPDATE accounts SET enabled=0")
	if err := s.processCheckins(t.Context(), time.Now(), false, send); err != nil {
		t.Fatal(err)
	}
	var history struct{ Logs []checkinEntry }
	b.call("GET", "/checkins", "", 200, &history)
	if len(history.Logs) != 1 || history.Logs[0].State != "skipped" {
		t.Fatal(history)
	}
}

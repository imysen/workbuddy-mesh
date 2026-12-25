package center

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"
	p "workbuddymesh/internal/protocol"
)

func TestCreditFlowObservations(t *testing.T) {
	s := fixture(t)
	now := time.Now().UTC().Add(-time.Minute)
	observed := func(v string, offset time.Duration) p.Account {
		at := now.Add(offset)
		return p.Account{OwnerEpoch: 1, QuotaObservedAt: &at, Packages: []p.Package{quotaBatch("pkg", v, nil)}}
	}
	first := observed("900", -time.Second)
	next := observed("901.000000000000000001", 0)
	unknown := observed("0", -time.Second)
	unknown.Packages[0].RemainingCredits = nil
	other := first
	other.OwnerEpoch = 2
	tx, err := s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	for _, pair := range [][2]p.Account{{p.Account{}, first}, {first, next}, {next, next}, {unknown, next}, {other, next}, {next, observed("100", time.Second)}} {
		if err := recordCreditChange(tx, jsonText(pair[0]), pair[1]); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	for _, state := range []string{"confirmed", "pending", "no_charge", "disputed"} {
		runSQL(t, s, `INSERT INTO executions(id,request,key_id,node,epoch,account,owner,model,created,deadline,state,settlement,credits,conflict,sticky_hash,sticky_ttl) VALUES(?,?,'client','west',1,'a',1,'m',?,?,'finished',?,'1.25',?,'',0)`, state, state, now.UnixMilli(), now.UnixMilli(), map[string]string{"confirmed": "confirmed", "pending": "pending", "disputed": "confirmed", "no_charge": "no_charge"}[state], state == "disputed")
	}
	for mode, count := range map[string]int{"24h": 24, "7d": 7} {
		w := httptest.NewRecorder()
		s.trend(w, httptest.NewRequest("GET", "/?range="+mode, nil))
		var result struct{ Flow creditFlow }
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		total := result.Flow.Total
		if len(result.Flow.Points) != count || total.Income == nil || *total.Income != "1.000000000000000001" || total.Expense != "1.25" || total.Net == nil || *total.Net != "-0.249999999999999999" {
			t.Fatal(w.Body.String())
		}
		if result.Flow.Points[0].Net != nil {
			t.Fatal("missing income observation was presented as a zero")
		}
	}
}

func TestCreditFlowMidnight(t *testing.T) {
	now := time.Date(2026, 12, 22, 16, 0, 0, 0, time.UTC)
	flow := newFlow(now, true)
	if !flow.Points[6].At.Equal(now) || !flow.Points[0].At.Equal(now.AddDate(0, 0, -6)) {
		t.Fatal("expected seven calendar days in China")
	}
}

package center

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	p "workbuddymesh/internal/protocol"
)

func TestPolicyMappingAndLegacyEdit(t *testing.T) {
	s := fixture(t)
	b := browser{t: t, h: s.web(), origin: s.cfg.Origin}
	var ss session
	b.call("GET", "/session", "", 200, &ss)
	pass := token()
	if err := InitAdmin(s.cfg.DataDir, []byte(pass)); err != nil {
		t.Fatal(err)
	}
	b.csrf = ss.CSRF
	b.call("POST", "/session", jsonText(map[string]string{"password": pass}), 200, &ss)
	b.csrf = ss.CSRF
	var pol policy
	b.call("GET", "/policy", "", 200, &pol)
	pol.Advanced.Aliases = map[string]string{"x": "y", "y": "x"}
	b.call("PUT", "/policy", jsonText(pol), 400, nil)
	pol.Advanced.Aliases = map[string]string{"friendly": "m", "blocked": "secret", "*": "m"}
	pol.Advanced.Prices["m"] = price{rate{1, 2, 3}, rate{1, 2, 3}}
	body := jsonText(pol)
	b.call("PUT", "/policy", body, 200, &pol)
	b.call("PUT", "/policy", body, 409, nil)
	b.call("PUT", "/policy", `{"version":2,"strategy":"least_busy","stickySeconds":10,"snapshotTtlSeconds":60,"quotaTtlSeconds":600}`, 200, nil)
	pol, err := readPolicy(s.db)
	if err != nil || pol.Advanced.Aliases["friendly"] != "m" || pol.Advanced.Prices["m"].Peak.Output != 3 {
		t.Fatal("legacy update lost options", err)
	}
	key := "mesh-" + token()
	runSQL(t, s, `UPDATE api_keys SET hash=? WHERE id='client'`, hashText(key))
	call := func(name string, want int) {
		t.Helper()
		r := httptest.NewRequest("POST", "/v1/responses", strings.NewReader(`{"model":"`+name+`","input":"test"}`))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+key)
		w := httptest.NewRecorder()
		b.h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatal(name, w.Code, w.Body.String())
		}
	}
	// No available worker: an authorized request reaches reservation, never the network.
	call("friendly", 503)
	call("unknown", 503)
	call("blocked", 403)
	runSQL(t, s, `UPDATE request_policy SET data='{"version":2,"mode":"passthrough","blockedModels":["m"]}'`)
	call("friendly", 403)
	call("unknown", 403)
}
func TestDispatchPriceAndFloor(t *testing.T) {
	s := fixture(t)
	o := defaultOptions()
	now := time.Date(2026, 9, 7, 2, 0, 0, 0, time.UTC)
	r, ok := o.rateAt("deepseek-v4-flash", now)
	if !ok || r.Miss != 2 || peakAt(now.Add(2*time.Hour)) || peakAt(time.Date(2026, 10, 1, 2, 0, 0, 0, time.UTC)) {
		t.Fatal("peak calendar")
	}
	if _, ok = o.rateAt("unknown", now); ok {
		t.Fatal("invented price")
	}
	in, out, hit := int64(1000000), int64(0), int64(500000)
	u := &p.Usage{InputTokens: &in, OutputTokens: &out, CachedTokens: &hit}
	if cost := r.estimate(u); cost == nil || *cost != 1.02 {
		t.Fatal("cache accounting")
	}
	u.CachedTokens = nil
	if *r.estimate(u) != 2 {
		t.Fatal("missing cache count")
	}
	var rows []accountView
	for _, ref := range []string{"a", "b"} {
		a := accountView{Account: p.Account{AccountRef: ref}, Availability: "ready", models: []string{"m"}}
		a.balance.SetInt64(9)
		rows = append(rows, a)
	}
	rows[1].balance.SetInt64(10)
	o.Floor = 10
	if err := rankCandidates(s.db, rows, "m", o, now); err != nil {
		t.Fatal(err)
	}
	if a, _ := choose(rows, "m", "a", "earliest_expiry"); a.Account.AccountRef != "b" {
		t.Fatal("floor ignored")
	}
	rows[1].Availability = "disabled"
	if a, _ := choose(rows, "m", "", "earliest_expiry"); a == nil || a.Account.AccountRef != "a" {
		t.Fatal("floor should be soft")
	}
}

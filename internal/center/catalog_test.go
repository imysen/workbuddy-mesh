package center

import (
	"context"
	"slices"
	"testing"
	"time"
	p "workbuddymesh/internal/protocol"
)

func TestCatalogPriorityAndFallback(t *testing.T) {
	s := fixture(t)
	now := time.Now().UTC()
	for idx, id := range []string{"a", "b", "c", "d", "off"} {
		expiry := now.Add(time.Duration(idx+1) * time.Hour)
		acct := p.Account{AccountRef: id, OwnerEpoch: 1, State: "ready", Capacity: 1, Models: []string{"m"}, QuotaObservedAt: &now, Packages: []p.Package{quotaBatch("p", "1", nil)}, CredentialExpiresAt: &expiry}
		runSQL(t, s, `INSERT INTO accounts(ref,node,tag,owner,epoch,lease,enabled,present,generated,info) VALUES(?,'west',?,1,1,?,?,1,?,?)`, id, id, now.Add(time.Minute).UnixMilli(), id != "off", now.UnixMilli(), jsonText(acct))
	}
	var attempts []string
	success, stop := "d", false
	probe := func(_ context.Context, a accountView) (p.CatalogResult, bool) {
		id := a.Account.AccountRef
		attempts = append(attempts, id)
		if id == success {
			return p.CatalogResult{Models: []string{"sample"}}, false
		}
		return p.CatalogResult{}, stop
	}
	query := func(force bool) catalogView {
		v, err := s.catalog(t.Context(), force, probe)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	if v := query(false); v.Source != "upstream" || !slices.Equal(attempts, []string{"d"}) {
		t.Fatal(v, attempts)
	}
	if !query(false).Cached {
		t.Fatal("ordinary request missed cache")
	}
	original := s.catalogCache.UpdatedAt
	partial, err := s.catalog(t.Context(), true, func(context.Context, accountView) (p.CatalogResult, bool) {
		return p.CatalogResult{Partial: true, Models: []string{"only-one"}}, false
	})
	if err != nil || partial.Attempts != 1 || partial.Source != "stale" || !partial.Partial || !slices.Equal(partial.Models, []string{"sample"}) || !partial.UpdatedAt.Equal(*original) {
		t.Fatal(partial, err)
	}
	s.lastManual = time.Time{}
	attempts = nil
	success = ""
	if v := query(true); v.Source != "stale" || v.Models[0] != "sample" || !slices.Equal(attempts, []string{"d"}) {
		t.Fatal(v, attempts)
	}
	if !query(true).Cached || len(attempts) != 1 {
		t.Fatal("duplicate manual refresh")
	}
	s.lastManual = time.Time{}
	stop = true
	if v := query(true); !v.Stopped || v.Attempts != 1 {
		t.Fatal(v)
	}
	s.lastManual = time.Time{}
	if !query(true).Cached {
		t.Fatal("restriction cooldown ignored")
	}
	s.catalogAttempt = time.Time{}
	s.catalogCache = catalogView{}
	if v := query(false); v.Source != "snapshot" || !slices.Equal(v.Models, []string{"m"}) {
		t.Fatal(v)
	}
}

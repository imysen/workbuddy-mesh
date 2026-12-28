package center

import (
	"fmt"
	"net/http/httptest"
	"testing"
	"time"

	p "workbuddymesh/internal/protocol"
)

func TestConcurrencyRollingUpgrade(t *testing.T) {
	s := fixture(t)
	now := time.Now().UTC()
	policy := defaultOptions()
	policy.Concurrency = 65
	if policy.validate() == nil {
		t.Fatal("accepted a setting outside the Manager range")
	}
	setLimit := func(n int) {
		t.Helper()
		policy.Concurrency = n
		if err := policy.validate(); err != nil {
			t.Fatal(err)
		}
		runSQL(t, s, "UPDATE policy_options SET data=?", jsonText(policy))
	}
	setLimit(64)
	acct := p.Account{AccountRef: "a", OwnerEpoch: 1, State: "ready", Models: []string{"m"}, Capacity: 8, QuotaObservedAt: &now, Packages: []p.Package{quotaBatch("pkg", "1", nil)}}
	runSQL(t, s, `INSERT INTO accounts(ref,node,tag,owner,epoch,lease,present,generated,info) VALUES('a','west','a',1,1,?,1,?,?)`, now.Add(time.Minute).UnixMilli(), now.UnixMilli(), jsonText(acct))
	runSQL(t, s, "UPDATE runtime SET capacity=8 WHERE node='west'")
	var idx int
	reserve := func(want int) {
		t.Helper()
		idx++
		in := p.ExecutionRequest{ExecutionID: fmt.Sprintf("e%d", idx), RequestID: fmt.Sprintf("r%d", idx)}
		_, err := s.reserve(httptest.NewRequest("POST", "/", nil), "client", "m", &in)
		if want < 0 {
			if pr, ok := err.(*problem); !ok || pr.status != 429 {
				t.Fatalf("reservation %d: expected busy, got %v", idx, err)
			}
		} else if err != nil || in.Options == nil || in.Options.Concurrency != want {
			t.Fatalf("reservation %d: wanted limit %d, got %+v %v", idx, want, in.Options, err)
		}
	}
	// Older Workers reject any value above 32 and still enforce their node cap.
	for range 8 {
		reserve(32)
	}
	reserve(-1)
	// The same account can use the configured limit without a new policy save.
	runSQL(t, s, "UPDATE runtime SET capacity=? WHERE node='west'", p.UnboundedCapacity)
	for range 56 {
		reserve(64)
	}
	reserve(-1)
	setLimit(0)
	reserve(0)
	pol, err := readPolicy(s.db)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := s.inventory(s.db, pol, time.Now(), "west")
	if err != nil || len(rows) != 1 || rows[0].busy != 65 || rows[0].Availability != "ready" || rows[0].Account.Capacity != 0 {
		t.Fatalf("unlimited account status: %+v %v", rows, err)
	}
	setLimit(3)
	reserve(-1)
}

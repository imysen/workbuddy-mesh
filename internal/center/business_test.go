package center

import (
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"database/sql"
	"fmt"
	"net"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"
	p "workbuddymesh/internal/protocol"
)

func fixture(t *testing.T) *server {
	t.Helper()
	dir := t.TempDir()
	db, err := openDB(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	cfg := Config{DataDir: dir, Origin: "https://mesh.test", Workers: []netip.Prefix{netip.MustParsePrefix("10.77.61.0/24")}}
	s := newServer(cfg, db, "pin")
	for idx, id := range []string{"west", "east"} {
		runSQL(t, s, `INSERT INTO nodes(id,name,ip,pin,seen) VALUES(?,?,?,?,?)`, id, id, fmt.Sprintf("10.77.61.%d", idx+2), fingerprint([]byte(id)), time.Now().Unix())
		runSQL(t, s, `INSERT INTO runtime(node,epoch,state,models,capacity) VALUES(?,1,'ready','["m"]',1)`, id)
		runSQL(t, s, `INSERT INTO auth_tasks(id,admin_hash,node,epoch,target,owner,expires) VALUES(?,?,?,1,'',0,?)`, id, "test", id, time.Now().Add(time.Minute).UnixMilli())
	}
	runSQL(t, s, `INSERT INTO api_keys(id,name,prefix,models,hash) VALUES('client','test','test','["m"]','only-a-test')`)
	return s
}
func runSQL(t *testing.T, s *server, q string, args ...any) {
	t.Helper()
	if _, err := s.db.Exec(q, args...); err != nil {
		t.Fatal(err)
	}
}
func acquireTest(s *server, in p.OwnershipRequest, now time.Time) (out p.OwnershipResponse, err error) {
	err = s.write(httptest.NewRequest("POST", "/", nil), func(tx *sql.Tx) error { var e error; out, e = claim(tx, in, now); return e })
	return
}
func grantFor(id string) p.OwnershipRequest {
	return p.OwnershipRequest{NodeID: id, Epoch: 1, IdentityTag: strings.Repeat("a", 64), AuthorizationID: id}
}
func TestOneOwnerAndLeaseFence(t *testing.T) {
	s := fixture(t)
	now := time.Now().UTC()
	won := make(chan p.OwnershipResponse, 2)
	var wg sync.WaitGroup
	for _, id := range []string{"west", "east"} {
		wg.Go(func() {
			if got, err := acquireTest(s, grantFor(id), now); err == nil {
				won <- got
			}
		})
	}
	wg.Wait()
	if len(won) != 1 {
		t.Fatalf("owners=%d", len(won))
	}
	a := <-won
	again, err := acquireTest(s, grantFor(a.NodeID), now.Add(time.Second))
	if err != nil || again != a {
		t.Fatal("claim not idempotent", err)
	}
	runSQL(t, s, `UPDATE runtime SET epoch=2 WHERE node=?`, a.NodeID)
	renew := grantFor(a.NodeID)
	renew.AuthorizationID = ""
	renew.AccountRef = a.AccountRef
	renew.OwnerEpoch = 1
	if _, err := acquireTest(s, renew, now); err == nil {
		t.Fatal("old epoch accepted")
	}
	renew.Epoch = 2
	if _, err := acquireTest(s, renew, now); err == nil {
		t.Fatal("overlapping leases")
	}
	if _, err := acquireTest(s, renew, now.Add(61*time.Second)); err != nil {
		t.Fatal(err)
	}
}
func quotaBatch(ref, amount string, expiry *time.Time) p.Package {
	return p.Package{PackageRef: ref, RemainingCredits: &amount, ExpiresAt: expiry}
}
func TestExpiringBatchRanking(t *testing.T) {
	now := time.Date(2026, 12, 27, 22, 0, 0, 0, beijingTime)
	soon, later, past := now.Add(time.Hour), now.Add(2*time.Hour), now.Add(-time.Minute)
	makeRow := func(id string, batches ...p.Package) accountView {
		a := accountView{models: []string{"m"}, Account: p.Account{AccountRef: id, QuotaObservedAt: &now, Packages: batches}}
		a.Availability = a.quota(now, policy{QuotaTTL: 90})
		return a
	}
	rows := []accountView{makeRow("a", quotaBatch("x", "20", &soon), quotaBatch("y", "980", &later)), makeRow("b", quotaBatch("x", "30", &soon)), makeRow("c", quotaBatch("x", "999", &past)), makeRow("d", p.Package{PackageRef: "none"})}
	if rows[2].Availability != "exhausted" || rows[3].Availability != "unknown_quota" {
		t.Fatal("bad quota classification")
	}
	assert := func(want, sticky, strategy string) {
		t.Helper()
		v, _ := choose(rows, "m", sticky, strategy)
		if v == nil || v.Account.AccountRef != want {
			t.Fatalf("expected %s", want)
		}
	}
	assert("b", "", "earliest_expiry")
	assert("a", "a", "earliest_expiry")
	// Midnight belongs to the next day. Earlier times on the same day
	// must be aggregated even if batches arrive in reverse order.
	early := now.Add(30 * time.Minute)
	rows[0] = makeRow("a", quotaBatch("y", "17", &soon), quotaBatch("x", "3", &early))
	if rows[0].expiring.RatString() != "20" || !rows[0].NextExpiry.Equal(early) {
		t.Fatal("partial day balance")
	}
	assert("b", "", "earliest_expiry")
	rows[0] = makeRow("a", quotaBatch("x", "20", &soon), quotaBatch("y", "10.000000000000000001", &early))
	assert("a", "", "earliest_expiry")
	rows[0].busy = 1
	assert("b", "", "least_busy")
	rows[0].Availability = "offline"
	assert("b", "a", "earliest_expiry")
}
func TestSnapshotsAtomicReservationAndReceiptQuarantine(t *testing.T) {
	s := fixture(t)
	now := time.Now().UTC()
	a, err := acquireTest(s, grantFor("west"), now)
	if err != nil {
		t.Fatal(err)
	}
	observed := now.Add(-time.Second)
	info := p.Account{AccountRef: a.AccountRef, OwnerEpoch: 1, State: "ready", Capacity: 1, Models: []string{"m"}, QuotaObservedAt: &observed, Packages: []p.Package{quotaBatch("pkg", "1", nil)}}
	snap := p.Snapshot{NodeID: "west", Epoch: 1, Sequence: 2, GeneratedAt: now, State: "ready", Capacity: 1, Models: info.Models, Accounts: []p.Account{info}}
	post := func(want int) {
		t.Helper()
		r := httptest.NewRequest("POST", "/internal/v1/snapshots", strings.NewReader(jsonText(snap)))
		r.Header.Set("Content-Type", "application/json")
		r.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{{Subject: pkix.Name{CommonName: "west"}, IPAddresses: []net.IP{net.ParseIP("10.77.61.2")}, NotAfter: now.Add(time.Hour), Raw: []byte("west")}}}
		w := httptest.NewRecorder()
		s.snapshot(w, r)
		if w.Code != want {
			t.Fatalf("snapshot %d want %d %s", w.Code, want, w.Body.String())
		}
	}
	post(204)
	post(204)
	snap.Sequence = 1
	post(409)
	snap.Sequence = 3
	older := observed.Add(-time.Minute)
	snap.Accounts[0].QuotaObservedAt = &older
	post(409)
	var wg sync.WaitGroup
	winners := make(chan p.ExecutionRequest, 12)
	for i := range 12 {
		wg.Go(func() {
			r := httptest.NewRequest("POST", "/", nil)
			r.Header.Set("X-Session-ID", "shared")
			in := p.ExecutionRequest{RequestID: fmt.Sprintf("req%d", i), ExecutionID: fmt.Sprintf("exec%d", i)}
			_, err := s.reserve(r, "client", "m", &in)
			if err == nil {
				winners <- in
			} else if pr, ok := err.(*problem); !ok || pr.status != 429 {
				t.Errorf("unexpected error %v", err)
			}
		})
	}
	wg.Wait()
	if len(winners) != 1 {
		t.Fatalf("reserved %d slots instead of one", len(winners))
	}
	in := <-winners
	rec := p.ExecutionReceipt{NodeID: in.NodeID, AccountRef: in.AccountRef, ActualAccountRef: &in.AccountRef, OwnerEpoch: in.OwnerEpoch, Epoch: in.Epoch, ExecutionID: in.ExecutionID, RequestID: in.RequestID, Phase: "finished", Outcome: "succeeded", FinishedAt: now}
	apply := func(want bool) {
		t.Helper()
		err := s.write(httptest.NewRequest("POST", "/", nil), func(tx *sql.Tx) error {
			got, err := applyReceipt(tx, rec)
			if got != want {
				t.Errorf("quarantine %v want %v", got, want)
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	apply(false)
	apply(false)
	var settled string
	var released int64
	if err := s.db.QueryRow(`SELECT settlement,released FROM executions`).Scan(&settled, &released); err != nil || settled != "pending" || released == 0 {
		t.Fatal("unknown cost or release", err)
	}
	wrong := "acct_wrong"
	rec.ActualAccountRef = &wrong
	apply(true)
	var enabled bool
	var after int64
	if err := s.db.QueryRow(`SELECT n.enabled,e.released FROM nodes n JOIN executions e ON e.node=n.id WHERE e.conflict=1`).Scan(&enabled, &after); err != nil || enabled || after != released {
		t.Fatal("mismatched receipt not isolated", err)
	}
}

func TestQRClaimRequiresLiveInitiator(t *testing.T) {
	s := fixture(t)
	start := func() session {
		ss := s.newSessionLocked(httptest.NewRecorder(), true, false)
		runSQL(t, s, `UPDATE auth_tasks SET admin_hash=? WHERE id='west'`, hashText(ss.id))
		return ss
	}
	post := func(want int) string {
		t.Helper()
		r := httptest.NewRequest("POST", "/internal/v1/ownership", strings.NewReader(jsonText(grantFor("west"))))
		r.Header.Set("Content-Type", "application/json")
		r.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{{Subject: pkix.Name{CommonName: "west"}, IPAddresses: []net.IP{net.ParseIP("10.77.61.2")}, NotAfter: time.Now().Add(time.Hour), Raw: []byte("west")}}}
		w := httptest.NewRecorder()
		s.acquire(w, r)
		if w.Code != want {
			t.Fatalf("claim: got %d want %d", w.Code, want)
		}
		return w.Body.String()
	}
	ss := start()
	s.revokeLocked(ss.id, "")
	s.newSessionLocked(httptest.NewRecorder(), true, false) // another tab cannot revive it
	post(409)
	ss = start()
	ss.expires = time.Now().Add(-time.Second)
	s.sessions[ss.id] = ss
	post(409)
	ss = start()
	saved := post(200)
	s.revokeLocked(ss.id, "")
	if post(200) != saved {
		t.Fatal("a lost reply was not recovered idempotently")
	}
}

func TestOldReceiptCannotBlockReauthorizedAccount(t *testing.T) {
	s := fixture(t)
	now := time.Now()
	a, err := acquireTest(s, grantFor("west"), now)
	if err != nil {
		t.Fatal(err)
	}
	runSQL(t, s, `UPDATE accounts SET owner=2 WHERE ref=?`, a.AccountRef)
	runSQL(t, s, `INSERT INTO executions(id,request,key_id,node,epoch,account,owner,model,created,deadline,state,sticky_hash,sticky_ttl) VALUES('old','req','client','west',1,?,1,'m',1,2,'running','',0)`, a.AccountRef)
	code := "credentialRevoked"
	rec := p.ExecutionReceipt{ExecutionID: "old", RequestID: "req", AccountRef: a.AccountRef, ActualAccountRef: &a.AccountRef, NodeID: "west", Epoch: 1, OwnerEpoch: 1, Phase: "sent", Outcome: "failed", ErrorCode: &code, FinishedAt: now}
	if err = s.write(httptest.NewRequest("POST", "/", nil), func(tx *sql.Tx) error { _, err := applyReceipt(tx, rec); return err }); err != nil {
		t.Fatal(err)
	}
	var blocked string
	if err = s.db.QueryRow(`SELECT blocked FROM accounts WHERE ref=?`, a.AccountRef).Scan(&blocked); err != nil || blocked != "" {
		t.Fatal(blocked, err)
	}
}

func TestClockSkewStopsLeasesUntilResync(t *testing.T) {
	s := fixture(t)
	runSQL(t, s, `INSERT INTO boots VALUES('west','boot',1)`)
	for _, delta := range []time.Duration{time.Minute, -time.Minute, 0} {
		in := p.NodeSessionRequest{NodeID: "west", BootID: "boot", ExpectedEpoch: 0}
		req := httptest.NewRequest("POST", "/internal/v1/node-sessions", strings.NewReader(jsonText(in)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Mesh-Time", time.Now().Add(delta).UTC().Format(time.RFC3339Nano))
		req.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{{Subject: pkix.Name{CommonName: "west"}, IPAddresses: []net.IP{net.ParseIP("10.77.61.2")}, NotAfter: time.Now().Add(time.Hour), Raw: []byte("west")}}}
		rec := httptest.NewRecorder()
		s.openBoot(rec, req)
		var resp p.NodeSessionResponse
		if rec.Code != 200 || p.Decode(rec.Body.Bytes(), &resp) != nil || resp.IsEnabled != (delta == 0) {
			t.Fatalf("session offset %v: %s", delta, rec.Body.String())
		}
		n, err := s.getNode("west")
		if err != nil || (n.State == "clock_skew") != (delta != 0) {
			t.Fatal(err, n.State)
		}
		if _, err = acquireTest(s, grantFor("west"), time.Now()); (err == nil) != (delta == 0) {
			t.Fatal(delta, err)
		}
	}
}

package center

import (
	"net/netip"
	"slices"
	"testing"
	"time"
)

func TestDisabledLeaseAndLostNodeRecovery(t *testing.T) {
	s := fixture(t)
	pass := token()
	if err := InitAdmin(s.cfg.DataDir, []byte(pass)); err != nil {
		t.Fatal(err)
	}
	b := browser{t: t, h: s.web(), origin: s.cfg.Origin}
	var ss session
	b.call("GET", "/session", "", 200, &ss)
	b.csrf = ss.CSRF
	b.call("POST", "/session", jsonText(map[string]string{"password": pass}), 200, &ss)
	b.csrf = ss.CSRF
	now := time.Now()
	acct, err := acquireTest(s, grantFor("west"), now)
	if err != nil {
		t.Fatal(err)
	}
	b.call("PATCH", "/accounts/"+acct.AccountRef, `{"isEnabled":false}`, 204, nil)
	renew := grantFor("west")
	renew.AuthorizationID = ""
	renew.OwnerEpoch = 1
	renew.AccountRef = acct.AccountRef
	if _, err = acquireTest(s, renew, now); err == nil {
		t.Fatal("disabled account renewed")
	}
	b.call("PATCH", "/nodes/west", `{"isEnabled":false}`, 200, nil)
	path := "/nodes/west/retire"
	req := map[string]string{"confirm": "west", "certificateSha256": fingerprint([]byte("west")), "password": pass}
	b.call("POST", path, jsonText(req), 409, nil)
	runSQL(t, s, `UPDATE accounts SET lease=0`)
	req["confirm"] = "east"
	b.call("POST", path, jsonText(req), 400, nil)
	req["confirm"] = "west"
	req["password"] = "wrong"
	b.call("POST", path, jsonText(req), 403, nil)
	req["password"] = pass
	runSQL(t, s, `INSERT INTO executions(id,request,key_id,node,epoch,account,owner,model,created,deadline,state,sticky_hash,sticky_ttl) VALUES('exec','req','client','west',1,?,1,'m',1,2,'running','',0)`, acct.AccountRef)
	b.call("POST", path, jsonText(req), 409, nil)
	runSQL(t, s, `UPDATE executions SET released=3`)
	b.call("POST", path, jsonText(req), 204, nil)
	if _, err = acquireTest(s, grantFor("east"), now); err != nil {
		t.Fatal("stale binding", err)
	}
	b.call("POST", "/nodes", `{"nodeId":"new","name":"Replacement","wireGuardIp":"10.77.61.2"}`, 201, nil)
}
func TestRetentionProtectsUnresolvedRecords(t *testing.T) {
	s := fixture(t)
	runSQL(t, s, `INSERT INTO audit(time,action,node,result) VALUES(1,'old','west','success'),(?,'current','west','success')`, time.Now().Unix())
	for _, id := range []string{"ok", "manual", "conflict", "pending", "active"} {
		runSQL(t, s, `INSERT INTO executions(id,request,key_id,node,epoch,account,owner,model,created,deadline,state,sticky_hash,sticky_ttl,released,settlement,evidence,conflict,credits,input_tokens,output_tokens) VALUES(?1,?1,'client','west',1,'a',1,'m',1,?2,'finished','',0,CASE WHEN ?1!='active' THEN 3 END,CASE WHEN ?1='pending' THEN 'pending' ELSE 'confirmed' END, CASE WHEN ?1='manual' THEN 'proof' END,?1='conflict','0.25',3,4)`, id, time.Now().Add(time.Hour).UnixMilli())
	}
	if err := s.maintain(); err != nil {
		t.Fatal(err)
	}
	var n int
	for q, want := range map[string]int{`SELECT requests FROM archived_usage WHERE bucket='0.25'`: 1, `SELECT count(*) FROM audit`: 1, `SELECT count(*) FROM executions`: 4, `SELECT count(*) FROM executions WHERE id='ok'`: 0} {
		if err := s.db.QueryRow(q).Scan(&n); err != nil || n != want {
			t.Fatal(q, n, err)
		}
	}
}
func TestCustomPool(t *testing.T) {
	got := slices.Collect(enrollmentAddresses(netip.MustParsePrefix("192.168.77.7/28")))
	if len(got) != 8 || got[0].String() != "192.168.77.6" || got[1].String() != "192.168.77.8" || got[7].String() != "192.168.77.14" {
		t.Fatal(got)
	}
}

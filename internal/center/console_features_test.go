package center

import (
	"context"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pquerna/otp/totp"
	"workbuddymesh/internal/terminal"
)

func testConsole(t *testing.T, s *server) (*browser, string) {
	t.Helper()
	b := &browser{t: t, h: s.web(), origin: s.cfg.Origin}
	var ss session
	pass := token()
	if err := InitAdmin(s.cfg.DataDir, []byte(pass)); err != nil {
		t.Fatal(err)
	}
	b.call("GET", "/session", "", 200, &ss)
	b.csrf = ss.CSRF
	b.call("POST", "/session", jsonText(map[string]string{"password": pass}), 200, &ss)
	b.csrf = ss.CSRF
	return b, pass
}
func TestTotpBindingReplayAndRecovery(t *testing.T) {
	s := fixture(t)
	b, pass := testConsole(t, s)
	const path = "/settings/totp"
	body := jsonText(map[string]string{"password": pass})
	var out struct{ URI string }
	b.call("POST", path, `{"password":"invalid"}`, 403, nil)
	b.call("POST", path, body, 200, &out)
	for range 4 {
		b.call("PUT", path, `{"code":"bad"}`, 400, nil)
	}
	b.call("PUT", path, `{"code":"bad"}`, 409, nil)
	b.call("POST", path, body, 200, &out)
	uri, err := url.Parse(out.URI)
	if err != nil || uri.Scheme != "otpauth" {
		t.Fatal("missing authenticator uri")
	}
	seed := uri.Query().Get("secret")
	code := func(offset int) string {
		v, e := totp.GenerateCode(seed, time.Now().Add(time.Duration(offset)*30*time.Second))
		if e != nil {
			t.Fatal(e)
		}
		return v
	}
	b.call("PUT", path, `{"code":"bad"}`, 400, nil)
	b.call("PUT", path, jsonText(map[string]string{"code": code(0)}), 204, nil)
	var raw []byte
	if err := s.db.QueryRow(`SELECT secret FROM admin_totp`).Scan(&raw); err != nil || strings.Contains(string(raw), seed) {
		t.Fatal("unencrypted seed or not saved")
	}
	s = newServer(s.cfg, s.db, s.pin)
	b = &browser{t: t, h: s.web(), origin: s.cfg.Origin}
	var ss session
	b.call("GET", "/session", "", 200, &ss)
	b.csrf = ss.CSRF
	if !ss.TOTP {
		t.Fatal("lost authenticator after restart")
	}
	proof := jsonText(map[string]string{"password": code(1)})
	b.call("POST", "/session", proof, 200, &ss)
	b.csrf = ss.CSRF
	b.call("POST", "/nodes/west/terminal", proof, 403, nil)
	b.call("DELETE", path, jsonText(map[string]string{"password": code(1)}), 403, nil)
	b.call("DELETE", path, body, 204, nil)
	b.call("DELETE", "/session", "", 204, nil)
	b.call("GET", "/session", "", 200, &ss)
	b.csrf = ss.CSRF
	b.call("POST", "/session", proof, 401, nil)
	b.call("POST", "/session", body, 200, nil)
}
func TestPairExistingTunnel(t *testing.T) {
	s := fixture(t)
	s.cfg.SSHDir = t.TempDir()
	b, _ := testConsole(t, s)
	const path = "/nodes/box/pair"
	runSQL(t, s, `INSERT INTO nodes(id,name,ip) VALUES('box','box','10.77.61.10')`)
	b.call("POST", path, `{}`, 409, nil)
	key := filepath.Join(s.cfg.SSHDir, "box")
	if err := os.WriteFile(key, []byte("mock"), 0600); err != nil {
		t.Fatal(err)
	}
	runSQL(t, s, `UPDATE nodes SET ssh_enabled=1,ssh_key='trusted' WHERE id='box'`)
	pin := fingerprint([]byte("test box"))
	s.sshExec = func(_ context.Context, target terminal.Target, cmd string) (string, error) {
		if target.Address != "10.77.61.10:22" || target.KeyPath != key || target.HostKeySHA256 != "trusted" || !strings.Contains(cmd, "/var/lib/mesh-worker/certificate.sha256") {
			t.Fatal("wrong SSH target")
		}
		return pin + "\n", nil
	}
	var n node
	b.call("POST", path, `{}`, 200, &n)
	if n.Pin != pin {
		t.Fatal("missing pin")
	}
	b.call("POST", path, `{}`, 409, nil)
}

func TestLimitReservationAndClaim(t *testing.T) {
	s := fixture(t)
	now := time.Now()
	runSQL(t, s, `UPDATE policy_options SET data='{"limitAction":"block","accountLimit":1}'`)
	test := func(want bool) {
		tx, err := s.db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		if (checkAccountLimit(tx, "west", true, now) == nil) != want {
			t.Fatal("incorrect slot reservation")
		}
	}
	test(false)
	runSQL(t, s, `UPDATE auth_tasks SET expires=? WHERE node='west'`, now.UnixMilli())
	test(true)
	runSQL(t, s, `UPDATE auth_tasks SET expires=? WHERE node='west'`, now.Add(time.Minute).UnixMilli())
	if _, err := acquireTest(s, grantFor("west"), now); err != nil {
		t.Fatal(err)
	}
	runSQL(t, s, `UPDATE accounts SET enabled=0`)
	test(false)
	runSQL(t, s, `INSERT INTO auth_tasks(id,admin_hash,node,epoch,target,owner,expires) VALUES('other','test','west',1,'',0,?)`, now.Add(time.Minute).UnixMilli())
	other := grantFor("west")
	other.IdentityTag = strings.Repeat("b", 64)
	other.AuthorizationID = "other"
	if _, err := acquireTest(s, other, now); err == nil {
		t.Fatal("claim exceeded cap")
	}
	runSQL(t, s, `UPDATE policy_options SET data='{"limitAction":"warn","accountLimit":1}'`)
	test(true)
	if _, err := acquireTest(s, other, now); err != nil {
		t.Fatal(err)
	}
}
func TestUsageAcrossPages(t *testing.T) {
	s := fixture(t)
	b, _ := testConsole(t, s)
	now := time.Now().In(beijingTime)
	runSQL(t, s, `WITH RECURSIVE seq(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM seq WHERE n<203)
 INSERT INTO executions(id,request,key_id,node,epoch,account,owner,model,created,deadline,state,sticky_hash,sticky_ttl,settlement,credits,receipt,input_tokens,output_tokens,conflict)
 SELECT n,n,'client','west',1,'a',1,'cn:m',?,0,'finished','',0,'confirmed','0.5','{"outcome":"succeeded","usage":{"cachedTokens":1}}',2,1,n=1 FROM seq`, now.UnixMilli())
	runSQL(t, s, `INSERT INTO execution_prices SELECT id,1,2,3 FROM executions`)
	var result struct {
		Period  usageCount
		Models  usageRows
		Buckets usageRows
	}
	b.call("GET", "/usage", "", 200, &result)
	if result.Period.Requests != 203 || result.Period.Credits != 101 || result.Period.Input != 404 || result.Period.Priced != 202 || result.Period.Pending != 1 || result.Models["m"] == nil || result.Buckets[now.Format("15:00")] == nil || result.Period.Cost < .001211 || result.Period.Cost > .001213 {
		t.Fatalf("wrong aggregate %+v", result.Period)
	}
	b.call("GET", "/usage?start=2020-02-31&end=no", "", 400, nil)
}

func TestPendingInstallAcrossRestartAndBinding(t *testing.T) {
	s := fixture(t)
	runSQL(t, s, `INSERT INTO nodes(id,name,ip) VALUES('box','box','10.77.61.10')`)
	runSQL(t, s, `INSERT INTO managed_peers VALUES('box','10.77.61.10','pub')`)
	const path = "/nodes/box/enrollment"
	b, pass := testConsole(t, s)
	b.call("POST", path, `{}`, 204, nil)
	tx, err := s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := s.saveEnrollment(tx, "box", "10.77.61.10", "pub", "original"); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	restarted := newServer(s.cfg, s.db, s.pin)
	b = &browser{t: t, h: restarted.web(), origin: s.cfg.Origin}
	var ss session
	b.call("GET", "/session", "", 200, &ss)
	b.csrf = ss.CSRF
	b.call("POST", "/session", jsonText(map[string]string{"password": pass}), 200, &ss)
	b.csrf = ss.CSRF
	var view struct{ EnrollCommand string }
	b.call("POST", path, `{}`, 200, &view)
	if view.EnrollCommand != "original" {
		t.Fatal("pending command lost after restart")
	}
	runSQL(t, s, `UPDATE managed_peers SET pub='other' WHERE node='box'`)
	b.call("POST", path, `{}`, 409, nil)
	runSQL(t, s, `UPDATE nodes SET pin='confirmed' WHERE id='box'`)
	b.call("POST", path, `{}`, 409, nil)
	var n int
	if err := s.db.QueryRow(`SELECT count(*) FROM pending_install`).Scan(&n); err != nil || n != 0 {
		t.Fatal("bound node retained installation material")
	}
}

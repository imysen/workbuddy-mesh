package center

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
)

type sshTestSite struct {
	*server
	password, hostPin string
	first, second     session
}

func sshTestSetup(t *testing.T) *sshTestSite {
	t.Helper()
	cfg := Config{DataDir: t.TempDir(), SSHDir: t.TempDir(), Origin: "https://mesh.test", Workers: []netip.Prefix{netip.MustParsePrefix("10.44.55.0/24")}}
	db, err := openDB(cfg.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	s := &sshTestSite{server: newServer(cfg, db, ""), password: token(), hostPin: "SHA256:" + base64.RawStdEncoding.EncodeToString(make([]byte, 32))}
	hash, err := bcrypt.GenerateFromPassword([]byte(s.password), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO admin(id,hash) VALUES(1,?)`, hash); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO nodes(id,name,ip) VALUES ('alpha','Alpha','10.44.55.2'), ('beta','Beta','10.44.55.3')`); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"alpha", "beta"} {
		// 仅模拟专用密钥已挂载；测试止于 consume，不执行 SSH 握手。
		if err := os.WriteFile(filepath.Join(cfg.SSHDir, id), []byte("test-placeholder"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	s.first = s.newSessionLocked(httptest.NewRecorder(), true, false)
	s.second = s.newSessionLocked(httptest.NewRecorder(), true, false)
	return s
}

func (s *sshTestSite) sshTestHTTP(t *testing.T, ss session, method, path string, data any, status int) []byte {
	t.Helper()
	body, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(method, "/api/v1/"+path, bytes.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", s.cfg.Origin)
	r.Header.Set("X-CSRF-Token", ss.CSRF)
	c := s.cookie(false)
	c.Value = ss.id
	r.AddCookie(c)
	w := httptest.NewRecorder()
	s.web().ServeHTTP(w, r)
	if w.Code != status {
		t.Fatalf("%s %s: got %d, want %d", method, path, w.Code, status)
	}
	if bytes.Contains(w.Body.Bytes(), []byte(s.password)) {
		t.Fatal("administrator password present in response")
	}
	return w.Body.Bytes()
}

func (s *sshTestSite) sshTestConfigure(t *testing.T, id string, enabled bool, password, pin string, status int) {
	t.Helper()
	data := map[string]any{"user": "operator", "port": 2222, "hostKeySha256": pin, "enabled": enabled, "password": password}
	s.sshTestHTTP(t, s.first, "PUT", "nodes/"+id+"/ssh", data, status)
}

func (s *sshTestSite) sshTestTicket(t *testing.T, ss session, id string) string {
	t.Helper()
	data := s.sshTestHTTP(t, ss, "POST", "nodes/"+id+"/terminal", map[string]string{"password": s.password}, 200)
	var out struct {
		Ticket string `json:"ticket"`
	}
	if json.Unmarshal(data, &out) != nil || out.Ticket == "" {
		t.Fatal("missing ticket")
	}
	return out.Ticket
}

func (s *sshTestSite) sshTestConsume(t *testing.T, ss session, id, key string, want int) context.Context {
	t.Helper()
	w := httptest.NewRecorder()
	n, ctx, release, ok := s.consume(w, ss, id, key)
	if ok {
		t.Cleanup(release)
	}
	if ok != (want == 200) || w.Code != want {
		t.Fatalf("consume %s: accepted=%v status=%d, want %d", id, ok, w.Code, want)
	}
	if ok && (n.ID != id || !n.SSH.Enabled || ctx.Err() != nil) {
		t.Fatal("ticket yielded an invalid target or an inactive context")
	}
	return ctx
}

func TestSSHConfigureAndReauthenticate(t *testing.T) {
	s := sshTestSetup(t)
	s.sshTestConfigure(t, "alpha", true, s.password, "SHA256:invalid", 400)
	s.sshTestConfigure(t, "alpha", true, "incorrect", s.hostPin, 403)
	s.sshTestHTTP(t, s.first, "POST", "nodes/alpha/terminal", map[string]string{"password": s.password}, 409)
	s.sshTestConfigure(t, "alpha", true, s.password, s.hostPin, 200)
	n, err := s.getNode("alpha")
	if err != nil || !n.SSH.Enabled || n.SSH.Port != 2222 || n.SSH.User != "operator" || n.SSH.HostKey != s.hostPin || !n.SSH.KeyAvailable {
		t.Fatal("SSH settings were not persisted")
	}
	s.sshTestHTTP(t, s.first, "POST", "nodes/alpha/terminal", map[string]string{"password": "incorrect"}, 403)
	anonymous := s.newSessionLocked(httptest.NewRecorder(), false, false)
	s.sshTestHTTP(t, anonymous, "POST", "nodes/alpha/terminal", map[string]string{"password": s.password}, 401)
	if len(s.tickets) != 0 {
		t.Fatal("failed authentication still issued a ticket")
	}
	key := s.sshTestTicket(t, s.first, "alpha")
	if err := os.Remove(filepath.Join(s.cfg.SSHDir, "alpha")); err != nil {
		t.Fatal(err)
	}
	s.sshTestConsume(t, s.first, "alpha", key, 409)
	s.sshTestHTTP(t, s.first, "POST", "nodes/alpha/terminal", map[string]string{"password": s.password}, 409)
}

func TestSSHTicketBindingAndExpiry(t *testing.T) {
	s := sshTestSetup(t)
	for _, id := range []string{"alpha", "beta"} {
		s.sshTestConfigure(t, id, true, s.password, s.hostPin, 200)
	}
	key := s.sshTestTicket(t, s.first, "alpha")
	s.sshTestConsume(t, s.second, "alpha", key, 403)
	s.sshTestConsume(t, s.first, "beta", key, 403)
	ctx := s.sshTestConsume(t, s.first, "alpha", key, 200)
	if d, ok := ctx.Deadline(); !ok || d.After(s.first.expires) {
		t.Fatal("terminal outlives administrator session")
	}
	s.sshTestConsume(t, s.first, "alpha", key, 403)
	expired := s.sshTestTicket(t, s.first, "alpha")
	entry := s.tickets[expired]
	if ttl := time.Until(entry.expires); ttl <= 0 || ttl > 30*time.Second {
		t.Fatal("unexpected ticket lifetime")
	}
	entry.expires = time.Now().Add(-time.Second)
	s.tickets[expired] = entry
	s.sshTestConsume(t, s.first, "alpha", expired, 403)
}
func TestSSHRevocationAndScheduling(t *testing.T) {
	s := sshTestSetup(t)
	for _, id := range []string{"alpha", "beta"} {
		s.sshTestConfigure(t, id, true, s.password, s.hostPin, 200)
	}
	open := func(ss session, id string) context.Context {
		t.Helper()
		return s.sshTestConsume(t, ss, id, s.sshTestTicket(t, ss, id), 200)
	}
	alpha := open(s.first, "alpha")
	s.sshTestHTTP(t, s.first, "PATCH", "nodes/alpha", map[string]bool{"isEnabled": false}, 200)
	paused, err := s.getNode("alpha")
	if err != nil || paused.Enabled || paused.State != "disabled" || alpha.Err() != nil {
		t.Fatal("pausing scheduling must preserve active maintenance access")
	}
	otherAlpha := open(s.second, "alpha")
	oldAlphaTicket := s.sshTestTicket(t, s.second, "alpha")
	beta := open(s.first, "beta")
	otherBeta := open(s.second, "beta")
	oldBetaTicket := s.sshTestTicket(t, s.first, "beta")
	s.sshTestConfigure(t, "alpha", false, "incorrect", s.hostPin, 403)
	if alpha.Err() != nil || otherAlpha.Err() != nil {
		t.Fatal("rejected settings change revoked a terminal")
	}
	s.sshTestConfigure(t, "alpha", false, s.password, s.hostPin, 200)
	if !errors.Is(alpha.Err(), context.Canceled) || !errors.Is(otherAlpha.Err(), context.Canceled) || beta.Err() != nil || otherBeta.Err() != nil {
		t.Fatal("SSH disable must revoke all sessions of only that node")
	}
	s.sshTestConsume(t, s.second, "alpha", oldAlphaTicket, 403)
	s.sshTestHTTP(t, s.first, "POST", "nodes/alpha/terminal", map[string]string{"password": s.password}, 409)
	s.sshTestHTTP(t, s.first, "DELETE", "session", nil, 204)
	if !errors.Is(beta.Err(), context.Canceled) || otherBeta.Err() != nil {
		t.Fatal("logout must revoke only the signing-out administrator session")
	}
	s.sshTestConsume(t, s.first, "beta", oldBetaTicket, 403)
	if _, ok := s.tickets[oldBetaTicket]; ok {
		t.Fatal("logout retained an unused ticket")
	}
	s.sshTestHTTP(t, s.first, "POST", "nodes/beta/terminal", map[string]string{"password": s.password}, 401)
	s.sshTestTicket(t, s.second, "beta")
}

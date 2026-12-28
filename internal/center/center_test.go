package center

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"workbuddymesh/internal/identity"
)

type browser struct {
	t            *testing.T
	h            http.Handler
	origin, csrf string
	cookie       *http.Cookie
}

func (b *browser) call(method, path, content string, status int, out any) *httptest.ResponseRecorder {
	b.t.Helper()
	r := httptest.NewRequest(method, b.origin+"/api/v1"+path, strings.NewReader(content))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", b.origin)
	r.Header.Set("X-CSRF-Token", b.csrf)
	if b.cookie != nil {
		r.AddCookie(b.cookie)
	}
	w := httptest.NewRecorder()
	b.h.ServeHTTP(w, r)
	if w.Code != status || w.Header().Get("Cache-Control") != "no-store" {
		b.t.Fatalf("%s %s: got %d want %d", method, path, w.Code, status)
	}
	if out != nil {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			b.t.Fatal(err)
		}
	}
	if cookies := w.Result().Cookies(); len(cookies) > 0 {
		b.cookie = cookies[0]
	}
	return w
}
func TestRegistrationThroughHeartbeat(t *testing.T) {
	cfg := Config{DataDir: t.TempDir(), Origin: "https://mesh.test", InternalURL: "https://10.77.61.1:18781", CenterIP: netip.MustParseAddr("10.77.61.1"), Workers: []netip.Prefix{netip.MustParsePrefix("10.77.61.0/24")}, WorkerPort: 18782, SSHDir: t.TempDir(), ReleaseManifest: filepath.Join(t.TempDir(), "release.json")}
	db, err := openDB(cfg.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	pair, err := centerIdentity(cfg)
	if err != nil {
		t.Fatal(err)
	}
	s := newServer(cfg, db, fingerprint(pair.Certificate[0]))
	b := browser{t: t, h: s.web(), origin: cfg.Origin}
	var ss session
	b.call("GET", "/nodes", "", 401, nil)
	b.call("GET", "/session", "", 200, &ss)
	old := b.cookie
	if ss.Auth || !old.Secure || !old.HttpOnly || old.SameSite != http.SameSiteStrictMode {
		t.Fatal("unsafe initial session")
	}
	pass := token()
	body := `{"password":"` + pass + `"}`
	b.call("POST", "/session", body, 403, nil)
	b.csrf = ss.CSRF
	b.call("POST", "/session", body, 503, nil)
	if err = InitAdmin(cfg.DataDir, []byte(pass)); err != nil {
		t.Fatal(err)
	}
	b.origin = "https://other.test"
	b.call("POST", "/session", body, 403, nil)
	b.origin = cfg.Origin
	b.call("POST", "/session", body, 200, &ss)
	if !ss.Auth || ss.CSRF == b.csrf || old.Value == b.cookie.Value {
		t.Fatal("login must rotate the session")
	}
	saved := b.cookie
	b.cookie = old
	b.call("GET", "/nodes", "", 401, nil)
	b.cookie = saved
	b.csrf = ss.CSRF
	var n node
	reg := `{"nodeId":"edge-1","name":"测试节点","remark":" 测试机房 ","wireGuardIp":"10.77.61.4"}`
	for _, ip := range []string{"127.0.0.1", "10.77.61.1", "10.1.1.2", "example.org", "1.1.1.1"} {
		b.call("POST", "/nodes", strings.Replace(reg, "10.77.61.4", ip, 1), 400, nil)
	}
	b.call("POST", "/nodes", reg, 201, &n)
	if n.State != "pending" || n.SSH.Enabled {
		t.Fatal("trusted by default")
	}
	b.call("POST", "/nodes", strings.Replace(reg, "edge-1", "edge-2", 1), 409, nil)
	const path = "/nodes/edge-1"
	b.call("DELETE", path, "", 409, nil)
	var setup installInfo
	b.call("GET", path+"/install", "", 200, &setup)
	if setup.Ready || setup.Command != "" || !strings.Contains(setup.Config, s.pin) || strings.Contains(setup.Config, pass) {
		t.Fatal("invalid unconfigured release")
	}
	s.cfg.ReleaseURL = "https://bucket.example.org/v1"
	hash := strings.Repeat("f", 64)
	data, _ := json.Marshal(map[string]string{"version": "v1", "script": hash, "amd64": hash, "arm64": hash})
	if err = os.WriteFile(cfg.ReleaseManifest, data, 0600); err != nil {
		t.Fatal(err)
	}
	b.call("GET", path+"/install", "", 200, &setup)
	if !setup.Ready || !strings.Contains(setup.Command, "sha256sum -c") || !strings.Contains(setup.Command, "--config-b64") {
		t.Fatal("invalid install command")
	}
	s.cfg.ReleaseURL += "'$(invalid)"
	b.call("GET", path+"/install", "", 200, &setup)
	if setup.Ready || setup.Command != "" {
		t.Fatal("untrusted release URL accepted")
	}
	testHeartbeats(t, s, pair, &b, path)
	var history []entry
	res := b.call("GET", "/audit", "", 200, &history)
	if len(history) < 5 || strings.Contains(res.Body.String(), pass) {
		t.Fatal("invalid audit log")
	}
	b.call("DELETE", "/session", "", 204, nil)
	b.cookie = saved
	b.call("GET", "/nodes", "", 401, nil)
}
func testHeartbeats(t *testing.T, s *server, pair tls.Certificate, b *browser, path string) {
	certPath := filepath.Join(t.TempDir(), "worker.pem")
	if err := identity.Create("edge-1", netip.MustParseAddr("10.77.61.4"), certPath); err != nil {
		t.Fatal(err)
	}
	worker, err := tls.LoadX509KeyPair(certPath, certPath)
	if err != nil {
		t.Fatal(err)
	}
	service := httptest.NewUnstartedServer(s.internal())
	service.TLS = s.tlsConfig(pair)
	service.StartTLS()
	defer service.Close()
	ca := x509.NewCertPool()
	ca.AddCert(pair.Leaf)
	client := http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{Certificates: []tls.Certificate{worker}, RootCAs: ca, ServerName: s.cfg.CenterIP.String()}}, Timeout: 4 * time.Second}
	defer client.CloseIdleConnections()
	beat := func(id string, want int, protocols ...string) {
		t.Helper()
		body := fmt.Sprintf(`{"nodeId":%q,"arch":"amd64","version":"v1","uptimeSeconds":15}`, id)
		req, err := http.NewRequest("POST", service.URL+"/internal/v1/heartbeats", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		if len(protocols) > 0 {
			req.Header.Set("X-Mesh-Large-Requests", "1")
			req.Header.Set("X-Mesh-Machine", base64.RawURLEncoding.EncodeToString([]byte(`{"os":"Armbian","cpus":4,"memoryMiB":512,"mode":"binary","egress":{"ip":"203.0.113.8","location":"中国 北京","isp":"电信","checkedAt":"2025-01-02T00:00:00Z"}}`)))
		}
		for _, p := range protocols {
			req.Header.Add("X-Mesh-Protocol", p)
		}
		res, err := client.Do(req)
		if err != nil && want == 0 {
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != want {
			t.Fatalf("heartbeat: got %d want %d", res.StatusCode, want)
		}
		if want == 204 {
			var large bool
			if err := s.db.QueryRow("SELECT large_requests FROM nodes WHERE id=?", id).Scan(&large); err != nil || large != (len(protocols) > 0) {
				t.Fatalf("stale large request capability: %v %v", large, err)
			}
		}
	}
	beat("edge-1", 0)
	b.call("POST", path+"/confirm", `{"certificateSha256":"`+fingerprint(worker.Certificate[0])+`"}`, 200, nil)
	b.call("POST", path+"/confirm", `{"certificateSha256":"`+strings.Repeat("b", 64)+`"}`, 409, nil)
	beat("edge-2", 403)
	beat("edge-1", 400, "0")
	beat("edge-1", 400, "1", "2")
	beat("edge-1", 204, "2")
	if n, err := s.getNode("edge-1"); err != nil || n.State != "protocol_incompatible" || n.Protocol != 2 {
		t.Fatalf("unexpected incompatible node: %+v %v", n, err)
	}
	beat("edge-1", 204)
	now := time.Now()
	sample := func(at time.Time) {
		t.Helper()
		if err := s.sampleNodes(t.Context(), at); err != nil {
			t.Fatal(err)
		}
	}
	sample(now.Add(-25 * time.Hour))
	sample(now.Add(-2 * time.Hour))
	sample(now.Add(-2 * time.Hour))
	if _, err := s.db.Exec(`UPDATE nodes SET seen=?`, now.Unix()-100); err != nil {
		t.Fatal(err)
	}
	sample(now)
	beat("edge-1", 204)
	var list []node
	b.call("GET", "/nodes", "", 200, &list)
	if len(list) != 1 || list[0].State != "online" || list[0].Uptime != 15 || list[0].Seen == nil {
		t.Fatal("heartbeat not visible in admin")
	}
	if m := list[0].Machine; m == nil || m.OS != "Armbian" || m.MemoryMiB != 512 || m.Egress == nil || m.Egress.IP != "203.0.113.8" || m.Egress.ISP != "电信" {
		t.Fatal("machine report missing")
	}
	if sla := list[0].SLA; sla == nil || sla.Samples != 2 || sla.Online != 1 || sla.Hourly[0] != nil || sla.Hourly[23] == nil || *sla.Hourly[23] != 0 {
		t.Fatalf("wrong coverage: %+v", sla)
	}
	for _, body := range []string{`{}`, `{"name":"  "}`, `{"name":"a\nb"}`, `{"name":"` + strings.Repeat("名", 81) + `"}`, `{"name":"新名称","isEnabled":false}`} {
		b.call("PUT", path+"/name", body, 400, nil)
	}
	b.call("PUT", "/nodes/nonexistent/name", `{"name":"新名称"}`, 404, nil)
	var renamed node
	b.call("PUT", path+"/name", `{"name":"  边缘节点 01  "}`, 200, &renamed)
	if renamed.Remark != "测试机房" || renamed.Name != "边缘节点 01" || renamed.ID != list[0].ID || renamed.Pin != list[0].Pin || renamed.IP != list[0].IP || renamed.State != "online" || !renamed.Enabled {
		t.Fatal("rename changed node identity or availability")
	}
	var renames int
	if err := s.db.QueryRow(`SELECT count(*) FROM audit WHERE action='node.rename' AND node='edge-1' AND result='success'`).Scan(&renames); err != nil || renames != 1 {
		t.Fatalf("expected one successful rename, got %d: %v", renames, err)
	}
	for _, body := range []string{`{}`, `{"remark":null}`, `{"remark":"x\u0000"}`, `{"remark":"` + strings.Repeat("备", 257) + `"}`, `{"remark":"x","name":"y"}`} {
		b.call("PUT", path+"/remark", body, 400, nil)
	}
	b.call("PUT", path+"/remark", `{"remark":" 新机房\n二层 "}`, 200, nil)
	b.call("PATCH", path, `{"isEnabled":false}`, 200, nil)
	b.call("POST", path+"/check", `{}`, 409, nil)
	sample(now.Add(time.Minute))
	beat("edge-1", 204)
	b.call("GET", "/nodes", "", 200, &list)
	if list[0].Remark != "新机房\n二层" || list[0].Name != "边缘节点 01" || list[0].State != "disabled" || list[0].SLA.Samples != 2 {
		t.Fatal("heartbeat overwrote disabled state")
	}
	var cleared node
	b.call("PUT", path+"/remark", `{"remark":" "}`, 200, &cleared)
	if cleared.Remark != "" || cleared.Pin != renamed.Pin || cleared.Enabled {
		t.Fatal("clearing remark changed node binding or state")
	}
	b.call("DELETE", path, "", 204, nil)
	var count int
	if err := s.db.QueryRow(`SELECT (SELECT count(*) FROM node_samples)+(SELECT count(*) FROM node_machine)`).Scan(&count); err != nil || count != 0 {
		t.Fatal("deleted node metrics retained")
	}
	beat("edge-1", 403)
	client.CloseIdleConnections()
	beat("edge-1", 0)
}

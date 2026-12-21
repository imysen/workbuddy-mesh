package center

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConsoleAssetSwitch(t *testing.T) {
	dir := t.TempDir()
	cfg := Config{Origin: "https://mesh.test", LANOrigin: "http://192.168.2.1:8082", LANClients: netip.MustParsePrefix("192.168.2.0/24"), WebDir: dir, CDN: "https://env.example/web"}
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte(`<script src="./assets/app.js"></script>`), 0600); err != nil {
		t.Fatal(err)
	}
	pass := token()
	if err := InitAdmin(dir, []byte(pass)); err != nil {
		t.Fatal(err)
	}
	db, err := openDB(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := newServer(cfg, db, "")
	b := browser{t: t, h: s.web(), origin: cfg.Origin}
	lan := s.console(true)
	check := func(h http.Handler, path, base string) {
		t.Helper()
		w := httptest.NewRecorder()
		req := httptest.NewRequest("GET", path, nil)
		req.RemoteAddr = "192.168.2.5:12345"
		h.ServeHTTP(w, req)
		csp := w.Header().Get("Content-Security-Policy")
		if w.Code != 200 || !strings.Contains(w.Body.String(), `src="`+base+`/assets/app.js"`) || strings.Contains(csp, "env.example") != (base == cfg.CDN) || strings.Contains(csp, "static.example") != (base == "https://static.example/web") {
			t.Fatal("asset HTML or CSP mismatch", path, base)
		}
	}
	check(b.h, "/", cfg.CDN)
	var ss session
	b.call("GET", "/session", "", 200, &ss)
	b.csrf = ss.CSRF
	b.call("POST", "/session", jsonText(map[string]string{"password": pass}), 200, &ss)
	b.csrf = ss.CSRF
	save := func(version int, mode, url, password string, status int) {
		t.Helper()
		b.call("PUT", "/settings/cdn", jsonText(map[string]any{"version": version, "mode": mode, "baseUrl": url, "password": password}), status, nil)
	}
	for _, bad := range []string{"http://static.example", "https://user@static.example", "https://static.example/?secret=1", "https://static.example/assets/", "https://static.example:65536", "https://static.example/../web"} {
		save(0, "custom", bad, pass, 400)
	}
	save(0, "local", "", "wrong", 403)
	check(b.h, "/", cfg.CDN)
	save(0, "custom", "https://static.example/web/", pass, 200)
	save(0, "local", "", pass, 409)
	check(b.h, "/", "https://static.example/web")
	check(b.h, "/?local=1", ".")
	check(lan, cfg.LANOrigin+"/", ".")
	check(newServer(cfg, db, "").web(), "/", "https://static.example/web")
	var result struct {
		Assets assetSettings `json:"assets"`
	}
	b.call("GET", "/settings", "", 200, &result)
	if result.Assets.Mode != "custom" || result.Assets.Version != 1 {
		t.Fatal("missing asset configuration")
	}
	save(1, "local", "", pass, 200)
	check(newServer(cfg, db, "").web(), "/", ".")
	save(2, "inherit", "", pass, 200)
	check(b.h, "/", cfg.CDN)
}

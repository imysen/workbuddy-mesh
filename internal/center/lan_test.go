package center

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLANConsoleBoundary(t *testing.T) {
	t.Setenv("MESH_PUBLIC_ORIGIN", "https://gateway.test")
	t.Setenv("MESH_LAN_ORIGIN", "")
	t.Setenv("MESH_LAN_CIDR", "")
	cfg, err := FromEnv()
	if err != nil || cfg.LANListen != "" {
		t.Fatal("default listener", err)
	}
	for _, v := range []string{"http://example.org:8082", "http://203.0.113.2:8082", "http://192.168.2.3:8082/", "http://192.168.2.3:0"} {
		t.Setenv("MESH_LAN_ORIGIN", v)
		if _, err := FromEnv(); err == nil {
			t.Fatal(v)
		}
	}
	t.Setenv("MESH_LAN_ORIGIN", "http://192.168.2.3:18783")
	for _, v := range []string{"0.0.0.0/0", "192.168.0.0/13", "192.168.9.0/24"} {
		t.Setenv("MESH_LAN_CIDR", v)
		if _, err := FromEnv(); err == nil {
			t.Fatal(v)
		}
	}
	t.Setenv("MESH_LAN_CIDR", "")
	cfg, err = FromEnv()
	if err != nil {
		t.Fatal(err)
	}
	cfg.DataDir = t.TempDir()
	cfg.WebDir = t.TempDir()
	cfg.CDN = "https://cdn.test"
	if err := os.WriteFile(filepath.Join(cfg.WebDir, "index.html"), []byte(`<script src="./assets/app.js"></script>`), 0600); err != nil {
		t.Fatal(err)
	}
	db, err := openDB(cfg.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	pw := token()
	t.Setenv("MESH_ADMIN_PASSWORD", pw)
	if err := bootstrapAdmin(db); err != nil {
		t.Fatal(err)
	}
	s := newServer(cfg, db, "")
	direct := s.console(true)
	for _, c := range []struct {
		ip, origin, path string
		code             int
	}{
		{"192.168.2.5", cfg.LANOrigin, "/", 200}, {"192.168.2.5", cfg.LANOrigin, "/v1/models", 404},
		{"192.168.2.5", cfg.Origin, "/", 404}, {"192.168.3.1", cfg.LANOrigin, "/", 404}, {"203.0.113.5", cfg.LANOrigin, "/api/v1/session", 404},
	} {
		r := httptest.NewRequest("GET", c.origin+c.path, nil)
		r.RemoteAddr = c.ip + ":1234"
		r.Header.Set("X-Forwarded-For", "192.168.2.5")
		w := httptest.NewRecorder()
		direct.ServeHTTP(w, r)
		if w.Code != c.code {
			t.Fatal(c, w.Code)
		}
		if c.code == 200 && (strings.Contains(w.Body.String(), "cdn.test") || !strings.Contains(w.Header().Get("Content-Security-Policy"), "ws://192.168.2.3:18783")) {
			t.Fatal("LAN requires local assets and matching websocket")
		}
	}
	lan := browser{t: t, origin: cfg.LANOrigin, h: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.RemoteAddr = "192.168.2.5:5143"
		direct.ServeHTTP(w, r)
	})}
	gateway := browser{t: t, origin: cfg.Origin, h: s.web()}
	for _, b := range []*browser{&lan, &gateway} {
		var ss session
		b.call("GET", "/session", "", 200, &ss)
		b.call("POST", "/session", `{}`, 403, nil)
		b.csrf = ss.CSRF
		b.call("POST", "/session", `{"password":"`+pw+`"}`, 200, &ss)
		b.csrf = ss.CSRF
		if !ss.Auth || !b.cookie.HttpOnly || b.cookie.Secure != (b == &gateway) {
			t.Fatal("cookie scope")
		}
		b.call("GET", "/nodes", "", 200, nil)
	}
	if lan.cookie.Name == gateway.cookie.Name {
		t.Fatal("cookie names overlap")
	}
	for _, b := range []*browser{&lan, &gateway} {
		other := gateway
		if b == &gateway {
			other = lan
		}
		copy := *b.cookie
		copy.Value = other.cookie.Value
		cross := *b
		cross.cookie = &copy
		cross.call("GET", "/nodes", "", 401, nil)
		for _, m := range []string{"POST", "GET"} {
			r := httptest.NewRequest(m, b.origin+"/api/v1/session", nil)
			r.AddCookie(b.cookie)
			r.Header.Set("Origin", other.origin)
			r.Header.Set("X-CSRF-Token", b.csrf)
			w := httptest.NewRecorder()
			b.h.ServeHTTP(w, r)
			if w.Code != 403 {
				t.Fatal("cross-origin accepted")
			}
		}
	}
	lan.call("DELETE", "/session", "", 204, nil)
	gateway.call("GET", "/nodes", "", 200, nil)
}

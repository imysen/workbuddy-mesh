package center

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestComposeBootstrap(t *testing.T) {
	cfg := Config{DataDir: t.TempDir(), Origin: "https://gateway.test"}
	db, err := openDB(cfg.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	t.Setenv("MESH_ADMIN_PASSWORD", "short")
	if bootstrapAdmin(db) == nil {
		t.Fatal("accepted short initial password")
	}
	password := token()
	for _, value := range []string{password, token()} {
		t.Setenv("MESH_ADMIN_PASSWORD", value)
		if err := bootstrapAdmin(db); err != nil {
			t.Fatal(err)
		}
		if os.Getenv("MESH_ADMIN_PASSWORD") != "" {
			t.Fatal("bootstrap secret retained")
		}
	}
	b := browser{t: t, h: newServer(cfg, db, "").web(), origin: cfg.Origin}
	var ss session
	b.call("GET", "/session", "", 200, &ss)
	b.csrf = ss.CSRF
	b.call("POST", "/session", `{"password":"`+password+`"}`, 200, &ss)
	if !ss.Auth {
		t.Fatal("bootstrap did not persist first password")
	}
}

func TestLANAPISeparation(t *testing.T) {
	cfg := Config{Origin: "https://gateway.test", DataDir: t.TempDir(), WebDir: t.TempDir(), APIListen: ":8081", APIBaseURL: "http://192.168.1.2:18780/v1"}
	if err := os.WriteFile(filepath.Join(cfg.WebDir, "index.html"), []byte("<head></head>"), 0600); err != nil {
		t.Fatal(err)
	}
	db, err := openDB(cfg.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := newServer(cfg, db, "")
	lan, web := s.lanAPI(), s.web()
	for _, c := range []struct {
		admin    bool
		path, ip string
		code     int
	}{{false, "/", "10.0.0.1", 404}, {false, "/api/v1/session", "10.0.0.1", 404}, {false, "/v1/models", "10.0.0.1", 401}, {false, "/v1/models", "203.0.113.2", 404}, {true, "/v1/models", "10.0.0.1", 404}, {true, "/", "10.0.0.1", 200}} {
		h := lan
		if c.admin {
			h = web
		}
		r := httptest.NewRequest("GET", c.path, nil)
		r.RemoteAddr = c.ip + ":1234"
		r.Header.Set("X-Forwarded-For", "192.168.1.1")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != c.code || (c.code == 200 && !strings.Contains(w.Body.String(), cfg.APIBaseURL)) {
			t.Errorf("%+v: %d", c, w.Code)
		}
	}
}

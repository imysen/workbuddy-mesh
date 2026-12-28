package worker

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func makeIdentity(t *testing.T, id string) (Config, tls.Certificate) {
	t.Helper()
	cfg := Config{NodeID: id, Listen: "10.77.61.4:18782", StateDir: t.TempDir()}
	pair, err := nodeIdentity(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return cfg, pair
}

func TestIdentityIsStableAndBound(t *testing.T) {
	t.Parallel()
	cfg, pair := makeIdentity(t, "worker-a")
	again, err := nodeIdentity(cfg)
	if err != nil || !bytes.Equal(again.Leaf.Raw, pair.Leaf.Raw) {
		t.Fatalf("identity changed: %v", err)
	}
	pub, err := os.ReadFile(filepath.Join(cfg.StateDir, "certificate.sha256"))
	if err != nil || strings.TrimSpace(string(pub)) != fingerprint(pair.Leaf.Raw) {
		t.Fatalf("invalid public digest file: %v", err)
	}
	if err := pair.Leaf.VerifyHostname("10.77.61.4"); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		stat, err := os.Stat(filepath.Join(cfg.StateDir, "identity.pem"))
		if err != nil {
			t.Fatal(err)
		}
		if stat.Mode().Perm()&0077 != 0 {
			t.Fatal("identity readable by other users")
		}
	}
	cfg.NodeID = "different"
	if _, err := nodeIdentity(cfg); err == nil {
		t.Fatal("old identity reused for another node")
	}
	cfg.NodeID = "worker-a"
	cfg.Listen = "10.77.61.5:18782"
	if _, err := nodeIdentity(cfg); err == nil {
		t.Fatal("old identity reused for another IP")
	}
	if err := validLeaf(pair.Leaf, x509.ExtKeyUsageClientAuth, pair.Leaf.NotAfter); err == nil {
		t.Fatal("expired leaf accepted")
	}
	if err := validLeaf(pair.Leaf, x509.ExtKeyUsageCodeSigning, time.Now()); err == nil {
		t.Fatal("wrong role accepted")
	}
}

func TestHeartbeatAndHealthRequirePinBothWays(t *testing.T) {
	t.Parallel()
	workerCfg, node := makeIdentity(t, "node-a")
	_, center := makeIdentity(t, "center")
	_, stranger := makeIdentity(t, "stranger")
	nodePin, centerPin := fingerprint(node.Leaf.Raw), fingerprint(center.Leaf.Raw)
	workerCfg.CenterCertificateSHA256 = centerPin
	centerServer := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/internal/v1/heartbeats" {
			t.Errorf("unexpected target %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("X-Mesh-Machine") == "" {
			t.Error("missing machine metadata")
		}
		if r.Header.Get("X-Mesh-Large-Requests") != "1" {
			t.Error("missing large request capability")
		}
		var msg health
		if err := json.NewDecoder(r.Body).Decode(&msg); err != nil || msg.NodeID != "node-a" || msg.Version != "v1.2.3" || msg.Arch != workerArch || msg.UptimeSeconds < 0 {
			t.Errorf("bad heartbeat %+v %v", msg, err)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	centerServer.TLS = pinnedTLS(center, nodePin, x509.ExtKeyUsageClientAuth)
	centerServer.StartTLS()
	defer centerServer.Close()
	workerCfg.CenterURL = centerServer.URL
	svc := newService(workerCfg, "v1.2.3", node)
	if err := svc.heartbeat(t.Context()); err != nil {
		t.Fatal(err)
	}
	wrong := workerCfg
	wrong.CenterCertificateSHA256 = fingerprint(stranger.Leaf.Raw)
	if err := newService(wrong, "v1.2.3", node).heartbeat(t.Context()); err == nil {
		t.Fatal("untrusted center received heartbeat")
	}
	if err := newService(workerCfg, "v1.2.3", stranger).heartbeat(t.Context()); err == nil {
		t.Fatal("untrusted worker passed mTLS")
	}
	nodeServer := httptest.NewUnstartedServer(svc.handler())
	nodeServer.TLS = pinnedTLS(node, centerPin, x509.ExtKeyUsageClientAuth)
	nodeServer.StartTLS()
	defer nodeServer.Close()
	for _, pair := range []tls.Certificate{center, stranger, {}} {
		cfg := pinnedTLS(pair, nodePin, x509.ExtKeyUsageServerAuth)
		if pair.Leaf == nil {
			cfg.Certificates = nil
		}
		c := http.Client{Transport: &http.Transport{TLSClientConfig: cfg, DisableKeepAlives: true}, Timeout: 3 * time.Second}
		resp, err := c.Get(nodeServer.URL + "/internal/v1/health")
		if err != nil {
			if pair.Leaf == center.Leaf {
				t.Fatal(err)
			}
			continue
		}
		var h health
		decodeErr := json.NewDecoder(resp.Body).Decode(&h)
		if err := resp.Body.Close(); err != nil {
			t.Fatal(err)
		}
		if pair.Leaf != center.Leaf || resp.StatusCode != 200 || decodeErr != nil || h.NodeID != "node-a" || h.Version != "v1.2.3" {
			t.Fatalf("bad health response %+v", h)
		}
	}
}

func TestRejectUnsafeConfig(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "worker.json")
	good := Config{NodeID: "test", Listen: "10.0.0.2:1234", CenterURL: "https://10.0.0.1:18781", CenterCertificateSHA256: strings.Repeat("a", 64), StateDir: dir}
	for name, mutate := range map[string]func(*Config){
		"ok":            func(*Config) {},
		"wildcard":      func(c *Config) { c.Listen = "0.0.0.0:111" },
		"public":        func(c *Config) { c.Listen = "8.8.8.8:18782" },
		"public center": func(c *Config) { c.CenterURL = "https://8.8.8.8:443" },
		"invalid pin":   func(c *Config) { c.CenterCertificateSHA256 = "aa" },
		"credentials":   func(c *Config) { c.CenterURL = "https://user@10.0.0.1:8080" },
		"query":         func(c *Config) { c.CenterURL += "?target=other" },
		"http":          func(c *Config) { c.CenterURL = "http://10.0.0.1:8080" },
		"path":          func(c *Config) { c.CenterURL += "/foo" },
	} {
		t.Run(name, func(t *testing.T) {
			cfg := good
			mutate(&cfg)
			raw, err := json.Marshal(cfg)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, raw, 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := LoadConfig(path); (err == nil) != (name == "ok") {
				t.Fatalf("validation: %v", err)
			}
		})
	}
}

func TestRunBindsBeforeIdentityAndReadiness(t *testing.T) {
	// 保留一个确实属于本机的私网端口，模拟端口被占用，避免向外部地址发起请求。
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	var reserved net.Listener
	for _, addr := range addrs {
		ip, ok := addr.(*net.IPNet)
		if !ok || !ip.IP.IsPrivate() || ip.IP.To4() == nil {
			continue
		}
		reserved, err = net.Listen("tcp4", net.JoinHostPort(ip.IP.String(), "0"))
		if err == nil {
			break
		}
	}
	if reserved == nil {
		t.Skip("no local private IPv4 address")
	}
	defer reserved.Close()
	dir := filepath.Join(t.TempDir(), "state")
	cfg := Config{NodeID: "test-worker", Listen: reserved.Addr().String(), StateDir: dir}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := Run(ctx, cfg, "test"); err == nil {
		t.Fatal("worker started with an occupied address")
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("failed bind touched persistent identity: %v", err)
	}
	if runtime.GOOS != "linux" {
		return
	}
	if err := reserved.Close(); err != nil {
		t.Fatal(err)
	}
	address := filepath.Join(t.TempDir(), "notify")
	notify, err := net.ListenPacket("unixgram", address)
	if err != nil {
		t.Fatal(err)
	}
	defer notify.Close()
	t.Setenv("NOTIFY_SOCKET", address)
	done := make(chan error, 1)
	go func() { done <- Run(ctx, cfg, "test") }()
	if err := notify.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 128)
	n, _, err := notify.ReadFrom(buf)
	if err != nil || string(buf[:n]) != "READY=1" {
		t.Fatalf("missing readiness notification: %v", err)
	}
	if pin, err := os.ReadFile(filepath.Join(dir, "certificate.sha256")); err != nil || len(bytes.TrimSpace(pin)) != 64 {
		t.Fatalf("readiness before identity publication: %v", err)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestNormalizeInstallationConfig(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	expected := Config{NodeID: "node-a", Listen: "10.0.0.2:1234", CenterURL: "https://10.0.0.1:18781", CenterCertificateSHA256: strings.Repeat("a", 64), StateDir: dir}
	other := expected
	other.CenterURL += "/"
	other.Listen = "10.0.0.2:01234"
	other.CenterCertificateSHA256 = strings.ToUpper(other.CenterCertificateSHA256)
	other.StateDir += string(filepath.Separator) + "."
	raw, err := json.MarshalIndent(other, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "worker.json")
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	normalized, err := LoadConfig(path)
	if err != nil || normalized != expected {
		t.Fatalf("equivalent deployment configuration rejected: %v", err)
	}
}

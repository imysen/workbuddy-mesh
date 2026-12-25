package center

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"workbuddymesh/internal/terminal"
)

func TestDynamicSettingsSyncAndRemoteUpgrade(t *testing.T) {
	cfg := Config{
		DataDir:         t.TempDir(),
		Origin:          "https://mesh.test",
		InternalURL:     "https://10.77.61.1:18781",
		CenterIP:        netip.MustParseAddr("10.77.61.1"),
		Workers:         []netip.Prefix{netip.MustParsePrefix("10.77.61.0/24")},
		WorkerPort:      18782,
		SSHDir:          t.TempDir(),
		ReleaseManifest: filepath.Join(t.TempDir(), "missing.json"),
	}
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
	s.allowLocalSync = true

	b := browser{t: t, h: s.web(), origin: cfg.Origin}
	var ss session
	b.call("GET", "/session", "", 200, &ss)
	pass := token()
	if err := InitAdmin(cfg.DataDir, []byte(pass)); err != nil {
		t.Fatal(err)
	}
	b.csrf = ss.CSRF
	b.call("POST", "/session", `{"password":"`+pass+`"}`, 200, &ss)
	b.csrf = ss.CSRF

	// 1. Initial GET /settings falls back to env defaults.
	var initial struct {
		Settings       RuntimeSettings      `json:"settings"`
		ActiveRelease  *ReleaseManifest     `json:"activeRelease"`
		WorkerVersions []workerVersionGroup `json:"workerVersions"`
	}
	b.call("GET", "/settings", "", 200, &initial)
	if initial.Settings.Version != 0 || initial.Settings.InternalURL != cfg.InternalURL || initial.ActiveRelease != nil {
		t.Fatalf("unexpected initial settings: %+v", initial)
	}

	// 2. Host a mock CNB latest.json server.
	shaA := strings.Repeat("a", 64)
	shaB := strings.Repeat("b", 64)
	shaC := strings.Repeat("c", 64)
	imgDigest := strings.Repeat("d", 64)
	servedVersion := "v0.3.0"
	var custom *ReleaseManifest
	manifestSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if custom != nil {
			_ = json.NewEncoder(w).Encode(custom)
			return
		}
		_ = json.NewEncoder(w).Encode(ReleaseManifest{
			Version:      servedVersion,
			PublishedAt:  "2026-12-16T08:00:00Z",
			ScriptURL:    "https://cnb.cool/demo/mesh-release/-/releases/download/" + servedVersion + "/install.sh",
			ScriptSHA256: shaA,
			Docker: &DockerRelease{
				WorkerImage: "docker.cnb.cool/demo/mesh-release/worker:" + servedVersion + "@sha256:" + imgDigest,
				CenterImage: "docker.cnb.cool/demo/mesh-release/center:" + servedVersion + "@sha256:" + imgDigest,
			},
			Binary: &BinaryRelease{
				AMD64URL:    "https://cnb.cool/demo/mesh-release/-/releases/download/" + servedVersion + "/mesh-worker-linux-amd64.tar.gz",
				AMD64SHA256: shaB,
				ARM64URL:    "https://cnb.cool/demo/mesh-release/-/releases/download/" + servedVersion + "/mesh-worker-linux-arm64.tar.gz",
				ARM64SHA256: shaC,
				ARMv7URL:    "https://cnb.cool/demo/mesh-release/-/releases/download/" + servedVersion + "/mesh-worker-linux-armv7.tar.gz",
				ARMv7SHA256: strings.Repeat("e", 64),
			},
		})
	}))
	defer manifestSrv.Close()

	// 3. Reject invalid CIDR or public IP on PUT /settings, then save valid dynamic settings.
	b.call("PUT", "/settings", `{"version":0,"internalUrl":"https://10.77.61.1:18781","workerCidrs":["1.1.1.0/24"],"workerPort":18782,"manifestUrl":"","releaseUrl":"","registryPrefix":""}`, 400, nil)

	var updated RuntimeSettings
	b.call("PUT", "/settings", `{
		"version": 0,
		"internalUrl": "https://10.77.61.1:18781",
		"workerCidrs": ["10.77.61.0/24", "10.77.62.0/24"],
		"workerPort": 18782,
		"manifestUrl": "https://cnb.cool/demo/mesh-release/-/git/raw/main/latest.json",
		"releaseUrl": "",
		"registryPrefix": "registry.cn-hangzhou.aliyuncs.com/my-ns"
	}`, 200, &updated)
	if updated.Version != 1 || len(updated.WorkerCIDRs) != 2 {
		t.Fatalf("unexpected updated settings: %+v", updated)
	}
	// Stale version fails with 409.
	b.call("PUT", "/settings", `{"version":0,"internalUrl":"https://10.77.61.1:18781","workerCidrs":["10.77.61.0/24"],"workerPort":18782,"manifestUrl":"","releaseUrl":"","registryPrefix":""}`, 409, nil)

	// Newly added CIDR 10.77.62.0/24 is hot-loaded immediately without restarting Center!
	var n node
	b.call("POST", "/nodes", `{"nodeId":"cnb-node","name":"CNB测试节点","wireGuardIp":"10.77.62.9"}`, 201, &n)

	// 4. Sync release manifest (preview first, then apply v0.3.0, then v0.3.1).
	var syncRes struct {
		Manifest ReleaseManifest `json:"manifest"`
		Applied  bool            `json:"applied"`
	}
	b.call("POST", "/releases/sync", `{"manifestUrl":"`+manifestSrv.URL+`/latest.json","preview":true}`, 200, &syncRes)
	if syncRes.Applied || syncRes.Manifest.Version != "v0.3.0" {
		t.Fatalf("unexpected preview result: %+v", syncRes)
	}
	b.call("POST", "/releases/sync", `{"manifestUrl":"`+manifestSrv.URL+`/latest.json"}`, 200, &syncRes)
	if !syncRes.Applied || syncRes.Manifest.Version != "v0.3.0" {
		t.Fatalf("unexpected sync result: %+v", syncRes)
	}

	// Verify GET /nodes/cnb-node/install uses synced manifest + registryPrefix rewrite + --image + --manifest-url.
	var setup installInfo
	b.call("GET", "/nodes/cnb-node/install", "", 200, &setup)
	wantImage := "registry.cn-hangzhou.aliyuncs.com/my-ns/worker:v0.3.0@sha256:" + imgDigest
	if !setup.Ready || setup.Version != "v0.3.0" || setup.WorkerImage != wantImage {
		t.Fatalf("unexpected installInfo: %+v", setup)
	}
	if !strings.Contains(setup.Command, "--image '"+wantImage+"'") || !strings.Contains(setup.Command, "--manifest-url 'https://cnb.cool/demo/mesh-release/-/git/raw/main/latest.json'") {
		t.Fatalf("missing CNB flags in install command: %s", setup.Command)
	}
	for _, cmd := range []string{setup.Command, setup.UpgradeCommand} {
		if !strings.Contains(cmd, "--armv7-sha '"+strings.Repeat("e", 64)+"'") || !strings.Contains(cmd, "--armv7-url 'https://cnb.cool/demo/mesh-release/-/releases/download/v0.3.0/mesh-worker-linux-armv7.tar.gz'") {
			t.Fatal("missing ARMv7 archive URL or checksum")
		}
	}
	if !strings.Contains(setup.UpgradeCommand, "--upgrade") || strings.Contains(setup.UpgradeCommand, "--config-b64") {
		t.Fatalf("invalid upgradeCommand: %s", setup.UpgradeCommand)
	}

	// Sync replaces the target, and stale clients cannot select the prior version.
	servedVersion = "v0.3.1"
	b.call("POST", "/releases/sync", `{"manifestUrl":"`+manifestSrv.URL+`/latest.json"}`, 200, &syncRes)
	if syncRes.Manifest.Version != "v0.3.1" {
		t.Fatalf("expected v0.3.1, got %s", syncRes.Manifest.Version)
	}
	b.call("POST", "/releases/activate", `{"version":"v0.3.0"}`, 404, nil)
	if rel, _ := s.resolveRelease("v0.3.0"); rel != nil {
		t.Fatal("stale target was accepted")
	}
	servedVersion = "v0.3.0"
	b.call("POST", "/releases/sync", `{"manifestUrl":"`+manifestSrv.URL+`/latest.json"}`, 409, nil)

	// 5. Configure SSH and verify remote upgrade drains, executes verified command, and restores enabled state.
	if err := os.WriteFile(filepath.Join(cfg.SSHDir, "cnb-node"), []byte("dummy-key"), 0600); err != nil {
		t.Fatal(err)
	}
	hostPin := "SHA256:" + strings.Repeat("A", 43)
	b.call("PUT", "/nodes/cnb-node/ssh", `{"user":"root","port":22,"hostKeySha256":"`+hostPin+`","enabled":true,"password":"`+pass+`"}`, 200, nil)

	var seenCmd string
	var wasDisabledDuringExec bool
	s.sshExec = func(_ context.Context, target terminal.Target, command string) (string, error) {
		seenCmd = command
		cur, err := s.getNode("cnb-node")
		if err != nil {
			t.Fatal(err)
		}
		wasDisabledDuringExec = !cur.Enabled
		return "mesh-worker upgraded ok\n", nil
	}

	var upRes struct {
		OK              bool   `json:"ok"`
		Version         string `json:"version"`
		RestoredEnabled bool   `json:"restoredEnabled"`
		Output          string `json:"output"`
	}
	b.call("POST", "/nodes/cnb-node/upgrade", `{"password":"`+pass+`","mode":"docker"}`, 200, &upRes)
	if !upRes.OK || upRes.Version != "v0.3.1" || !upRes.RestoredEnabled || !wasDisabledDuringExec {
		t.Fatalf("unexpected upgrade result: %+v drained=%v", upRes, wasDisabledDuringExec)
	}
	if !strings.Contains(seenCmd, "sha256sum -c") || !strings.Contains(seenCmd, "--upgrade") || !strings.Contains(seenCmd, "--mode 'docker'") || !strings.Contains(seenCmd, "sudo -n sh") {
		t.Fatalf("unexpected remote ssh command: %s", seenCmd)
	}
	cur, _ := s.getNode("cnb-node")
	if !cur.Enabled {
		t.Fatal("node should be re-enabled after successful upgrade")
	}

	// Center-only updates replace the manifest even if the Worker is unchanged.
	custom = &ReleaseManifest{SchemaVersion: 2, Version: "v1.0.0", WorkerVersion: "v1.0.0", WorkerProtocol: 1, SupportedProtocols: []int{1}, MinimumWorkerVersion: minimumWorkerVersion, WorkerRelease: "c1.0.0-w1.0.0", ScriptURL: "https://cdn.example/install.sh", ScriptSHA256: shaA, Docker: &DockerRelease{WorkerImage: wantImage}}
	for _, c := range []string{"v1.0.0", "v1.0.1"} {
		custom.CenterVersion = c
		custom.Release = pairID(c, custom.Version)
		b.call("POST", "/releases/sync", `{"manifestUrl":"`+manifestSrv.URL+`/latest.json"}`, 200, nil)
	}
	var count int
	if err := db.QueryRow(`SELECT count(*) FROM releases`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("expected one release, got %d: %v", count, err)
	}
	res := b.call("GET", "/settings", "", 200, &initial)
	if strings.Contains(res.Body.String(), `"releases":`) || initial.ActiveRelease == nil || initial.ActiveRelease.Release != custom.Release || len(initial.WorkerVersions) != 0 {
		t.Fatal("unexpected release or unbound Worker in settings")
	}
	custom.ScriptSHA256 = shaB
	b.call("POST", "/releases/sync", `{"manifestUrl":"`+manifestSrv.URL+`/latest.json"}`, 409, nil)
	custom.ScriptSHA256 = shaA
	custom.WorkerProtocol = 2
	custom.SupportedProtocols = []int{2}
	b.call("POST", "/releases/sync", `{"manifestUrl":"`+manifestSrv.URL+`/latest.json"}`, 409, nil)
	custom.WorkerVersion = "v1.1.0"
	b.call("POST", "/releases/sync", `{"manifestUrl":"`+manifestSrv.URL+`/latest.json"}`, 400, nil)
	seenCmd = ""
	for _, v := range []string{"v1.0.0", "v1.2.0"} {
		if _, err := db.Exec(`UPDATE nodes SET version=? WHERE id='cnb-node'`, v); err != nil {
			t.Fatal(err)
		}
		var result struct {
			Skipped bool
			Version string
		}
		b.call("POST", "/nodes/cnb-node/upgrade", `{"password":"`+pass+`","version":"c1.0.1-w1.0.0"}`, 200, &result)
		if !result.Skipped || result.Version != v || seenCmd != "" {
			t.Fatalf("unexpected downgrade/reinstall: %+v", result)
		}
	}
	// Failure keeps node disabled and returns 502.
	s.sshExec = func(_ context.Context, _ terminal.Target, _ string) (string, error) {
		return "pull error", errors.New("exit status 1")
	}
	b.call("POST", "/nodes/cnb-node/upgrade", `{"password":"`+pass+`","force":true}`, 502, &upRes)
	if upRes.OK || upRes.RestoredEnabled {
		t.Fatalf("expected failure response: %+v", upRes)
	}
	cur, _ = s.getNode("cnb-node")
	if cur.Enabled {
		t.Fatal("node must remain disabled after failed upgrade")
	}
}

func TestReleaseMigrationAndReportedVersions(t *testing.T) {
	dir := t.TempDir()
	db, err := openDB(dir)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`INSERT INTO releases VALUES ('v1.0.0',0,'','{}',1),('v1.2.0',1,'','{"version":"v1.2.0"}',2),('v1.3.0',0,'','{}',3);
    INSERT INTO nodes(id,name,ip,pin,version) VALUES ('a','a','10.0.0.1','p1','v1.0.0'),('b','b','10.0.0.2','p2','v1.2.0'),('c','c','10.0.0.3','p3','v1.2.0'),('d','d','10.0.0.4',NULL,'');`)
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	db, err = openDB(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := &server{db: db}
	var count int
	if err = db.QueryRow(`SELECT count(*) FROM releases`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("release migration: %d, %v", count, err)
	}
	m, err := s.loadStoredRelease()
	if err != nil || m == nil || m.Version != "v1.2.0" {
		t.Fatal("active target changed during migration")
	}
	groups, err := s.workerVersions(m)
	if err != nil || len(groups) != 2 || groups[0].State != "available" || groups[1].State != "current" || groups[1].Count != 2 {
		t.Fatalf("reported versions: %+v %v", groups, err)
	}
}

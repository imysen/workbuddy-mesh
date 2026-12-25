package center

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestLogReportingAndLimits(t *testing.T) {
	db, err := openDB(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := newServer(Config{}, db, "")
	now := time.Now().UTC().Truncate(time.Minute)
	ms := now.UnixMilli()
	if _, err = db.Exec(`INSERT INTO api_keys VALUES('k','Demo','wb_x','sensitivehash','[]',0)`); err != nil {
		t.Fatal(err)
	}
	for i, id := range []string{"old", "inside", "end"} {
		at := ms + int64(i-1)*60000
		rec := jsonText(map[string]any{"actualAccountRef": "used", "finishedAt": time.Now().UTC().Add(time.Duration(i-1) * 2 * time.Minute), "errorCode": "upstreamQueued", "retryAfterSeconds": 60})
		_, err = db.Exec(`INSERT INTO executions(id,request,key_id,node,epoch,account,owner,model,created,deadline,state,settlement,credits,receipt,sticky_hash,sticky_ttl) VALUES(?,?,'k','west',1,'assigned',1,'cn:model',?,?,'finished','confirmed','1.23',?,'',0)`, id, id, at, at+5000, rec)
		if err != nil {
			t.Fatal(err)
		}
	}
	q := url.Values{"from": {now.Format(time.RFC3339)}, "to": {now.Add(time.Minute).Format(time.RFC3339)}, "model": {"cn:model"}, "nodeId": {"west"}, "accountRef": {"used"}, "keyId": {"k"}}
	w := httptest.NewRecorder()
	s.executions(w, httptest.NewRequest("GET", "/?"+q.Encode(), nil))
	body := w.Body.String()
	var logs struct{ Items []execution }
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &logs) != nil || len(logs.Items) != 1 || logs.Items[0].ID != "inside" || logs.Items[0].KeyName != "Demo" || strings.Contains(body, "sensitivehash") {
		t.Fatalf("unexpected log response: %s", body)
	}
	// The punctuation belongs to the model name, including its literal wildcard characters.
	const special = "cn:O'Reilly_%?"
	if _, err = db.Exec(`UPDATE executions SET model=? WHERE id='inside'`, special); err != nil {
		t.Fatal(err)
	}
	q.Del("from")
	q.Del("to")
	q.Set("model", strings.TrimPrefix(special, "cn:"))
	q.Set("settlement", "confirmed")
	w = httptest.NewRecorder()
	s.executions(w, httptest.NewRequest("GET", "/?"+q.Encode(), nil))
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &logs) != nil || len(logs.Items) != 1 || logs.Items[0].Model != special {
		t.Fatalf("model filter lost literal value: %s", w.Body)
	}
	q.Set("from", now.Format(time.RFC3339))
	q.Set("to", q.Get("from"))
	w = httptest.NewRecorder()
	s.executions(w, httptest.NewRequest("GET", "/?"+q.Encode(), nil))
	if w.Code < 400 {
		t.Error("accepted empty time window")
	}
	w = httptest.NewRecorder()
	s.trend(w, httptest.NewRequest("GET", "/", nil))
	var chart struct {
		Points []any
		Limits []any
	}
	if json.Unmarshal(w.Body.Bytes(), &chart) != nil || len(chart.Points) != 24 || len(chart.Limits) != 1 {
		t.Fatal("incorrect trend or active limits", w.Code)
	}
}
func TestReleaseCompatibilityAndCDN(t *testing.T) {
	old := Version
	defer func() { Version = old }()
	Version = "v1.9.1"
	for _, tc := range []struct {
		v    string
		p    int
		want string
	}{
		{minimumWorkerVersion, 1, ""}, {"v1.10.0", 1, ""}, {"v0.2.1", 1, "version_low"}, {"dev", 1, "version_invalid"}, {"v1.10.0", 99, "protocol_incompatible"},
	} {
		if got := workerIssue(tc.v, tc.p); got != tc.want {
			t.Errorf("%+v: %s", tc, got)
		}
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte(`<script src="./assets/index-deadbeef.js"></script><link href="./assets/favicon-32x32.png">`), 0600); err != nil {
		t.Fatal(err)
	}
	db, err := openDB(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := newServer(Config{WebDir: dir, CDN: "https://static.example/mesh", Workers: []netip.Prefix{netip.MustParsePrefix("10.77.61.0/24")}}, db, "")
	h := s.web()
	for _, path := range []string{"/", "/?local=1"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if strings.Contains(w.Body.String(), "https://static.example/mesh/assets/") != (path == "/") || !strings.Contains(w.Body.String(), `"./assets/favicon`) || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("CDN rewrite", w.Body.String())
		}
	}
	if _, err = db.Exec(`INSERT INTO nodes(id,name,ip,version,pin,seen) VALUES('w','test','10.77.61.8','v1.10.0','p',?)`, time.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"online", "protocol_incompatible", "disabled"} {
		n, err := s.getNode("w")
		if err != nil || n.State != want {
			t.Fatalf("got %v want %s err %v", n.State, want, err)
		}
		if want == "online" {
			db.Exec(`UPDATE nodes SET protocol=99`)
		} else {
			db.Exec(`UPDATE nodes SET enabled=0`)
		}
	}
}
func TestManagedEnrollmentLifecycle(t *testing.T) {
	dir := t.TempDir()
	sock := filepath.Join(dir, "wg.sock")
	listener, err := net.Listen("unix", sock)
	if err != nil {
		t.Skipf("unix socket unavailable: %v", err)
	}
	defer listener.Close()
	actions := make(chan string, 20)
	rejectAdd := make(chan bool, 1)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			var req map[string]string
			json.NewDecoder(conn).Decode(&req)
			actions <- req["action"]
			if req["action"] == "add" {
				select {
				case <-rejectAdd:
					json.NewEncoder(conn).Encode(map[string]string{"error": "rejected"})
					conn.Close()
					continue
				default:
				}
			}
			if req["action"] == "verify" {
				// Stop before dialing SSH; the pairing handler must respect a failed peer check.
				json.NewEncoder(conn).Encode(map[string]string{"error": "mismatch"})
				conn.Close()
				continue
			}
			if req["action"] == "scope" {
				json.NewEncoder(conn).Encode(map[string]string{"center": "10.77.61.1/24"})
				conn.Close()
				continue
			}
			json.NewEncoder(conn).Encode(map[string]string{"publicKey": base64.StdEncoding.EncodeToString([]byte(strings.Repeat("A", 32)))})
			conn.Close()
		}
	}()
	cfg := Config{DataDir: dir, Origin: "https://mesh.test", InternalURL: "https://10.77.61.1:18781", Workers: []netip.Prefix{netip.MustParsePrefix("10.77.61.0/24")}, WorkerPort: 18782, WGSocket: sock, WGEndpoint: "edge.example:45182"}
	db, err := openDB(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := newServer(cfg, db, strings.Repeat("b", 64))
	pass := token()
	if err = InitAdmin(dir, []byte(pass)); err != nil {
		t.Fatal(err)
	}
	m := ReleaseManifest{Version: "v1.0.0", ScriptURL: "https://cdn.example/install.sh", ScriptSHA256: strings.Repeat("a", 64), Docker: &DockerRelease{WorkerImage: "docker.cnb.cool/foo/bar@sha256:" + strings.Repeat("a", 64)}}
	if _, err = db.Exec(`INSERT INTO releases VALUES(?,1,'',?,0)`, m.Version, jsonText(m)); err != nil {
		t.Fatal(err)
	}
	b := browser{t: t, h: s.web(), origin: cfg.Origin}
	var ss session
	b.call("GET", "/session", "", 200, &ss)
	b.csrf = ss.CSRF
	b.call("POST", "/session", `{"password":"`+pass+`"}`, 200, &ss)
	b.csrf = ss.CSRF
	type enrollment struct{ Bootstrap, WGConfig, WireGuardIP, EnrollCommand, InstallerURL string }
	var out enrollment
	b.call("POST", "/nodes", `{"auto":true,"nodeId":"test","name":"test"}`, 201, &out)
	if out.WireGuardIP != "10.77.61.6" || strings.Contains(out.WGConfig, "PersistentKeepalive") || !strings.Contains(out.WGConfig, "Endpoint = edge.example:45182") || !strings.Contains(out.Bootstrap, "mesh-wg-ddns.timer") || !strings.Contains(out.Bootstrap, "host='edge.example'") || !strings.Contains(out.Bootstrap, `from="10.77.61.1"`) || strings.Contains(out.Bootstrap, "{{") {
		t.Fatal("invalid enrollment payload")
	}
	if out.InstallerURL != m.ScriptURL || !strings.Contains(out.EnrollCommand, out.Bootstrap) || !strings.Contains(out.Bootstrap, m.ScriptURL) || !strings.Contains(out.Bootstrap, out.WGConfig) || !strings.Contains(out.Bootstrap, m.ScriptSHA256) || !strings.Contains(out.Bootstrap, `"nodeId":"test"`) || strings.Contains(out.EnrollCommand, "gzip -d") || strings.Contains(out.EnrollCommand, "base64 -d") {
		t.Fatal("expected a readable bootstrap with inline WireGuard and Worker configuration")
	}
	check := exec.Command("sh", "-n")
	check.Stdin = strings.NewReader(out.EnrollCommand)
	if check.Err == nil && check.Run() != nil {
		t.Fatal("generated enrollment shell syntax is invalid")
	}
	list := b.call("GET", "/nodes", "", 200, nil).Body.String()
	if strings.Contains(list, "PrivateKey") || strings.Contains(list, "enrollCommand") {
		t.Fatal("node list leaked private configuration")
	}
	post := `{"replaceWireGuard":true}`
	stale := b
	b.call("DELETE", "/session", "", 204, nil)
	b.call("GET", "/session", "", 200, &ss)
	b.csrf = ss.CSRF
	b.call("POST", "/session", `{"password":"`+pass+`"}`, 200, &ss)
	b.csrf = ss.CSRF
	badCSRF := b
	badCSRF.csrf = stale.csrf
	for path, body := range map[string]string{"/nodes/test/enrollment": `{}`, "/nodes/test/pair": `{}`, "/nodes/test/reissue": post} {
		stale.call("POST", path, body, 401, nil)
		badCSRF.call("POST", path, body, 403, nil)
	}
	readOriginal := func(expected string) {
		t.Helper()
		var saved enrollment
		b.call("POST", "/nodes/test/enrollment", `{}`, 200, &saved)
		if saved.EnrollCommand != expected || saved.WGConfig != "" || saved.Bootstrap != "" {
			t.Fatal("unexpected restored install command")
		}
	}
	readOriginal(out.EnrollCommand)
	var sealed []byte
	if err := db.QueryRow(`SELECT sealed FROM pending_install WHERE node='test'`).Scan(&sealed); err != nil || strings.Contains(string(sealed), "PrivateKey") {
		t.Fatal("expected encrypted pending command")
	}
	runSQL(t, s, `UPDATE pending_install SET sealed=X'01' WHERE node='test'`)
	b.call("POST", "/nodes/test/enrollment", `{}`, 409, nil)
	runSQL(t, s, `UPDATE pending_install SET sealed=? WHERE node='test'`, sealed)
	b.call("POST", "/nodes/test/reissue", `{}`, 400, nil)
	var failed struct{ ErrorCode string }
	b.call("POST", "/nodes/test/pair", `{}`, 409, &failed)
	if failed.ErrorCode != "peer" {
		t.Fatal("expected a peer check after re-login")
	}
	peerKey := func() string {
		var pk string
		if err := db.QueryRow(`SELECT pub FROM managed_peers WHERE node='test'`).Scan(&pk); err != nil {
			t.Fatal(err)
		}
		return pk
	}
	old := peerKey()
	rejectAdd <- true
	b.call("POST", "/nodes/test/reissue", post, 409, nil)
	if peerKey() != old {
		t.Fatal("failed replacement changed peer")
	}
	readOriginal(out.EnrollCommand)
	var next enrollment
	b.call("POST", "/nodes/test/reissue", post, 200, &next)
	if next.WireGuardIP != out.WireGuardIP || next.WGConfig == out.WGConfig || next.EnrollCommand == "" || peerKey() == old {
		t.Fatal("incorrect pending peer rotation")
	}
	readOriginal(next.EnrollCommand)
	b.call("PATCH", "/nodes/test", `{"isEnabled":false}`, 200, nil)
	b.call("POST", "/nodes/test/enrollment", `{}`, 409, nil)
	b.call("POST", "/nodes/test/reissue", post, 409, nil)
	b.call("DELETE", "/nodes/test", "", 204, nil)
	var remaining int
	if err := db.QueryRow(`SELECT count(*) FROM pending_install`).Scan(&remaining); err != nil || remaining != 0 {
		t.Fatal("deleted node retained enrollment")
	}
	for _, want := range []string{"scope", "preview", "add", "verify", "scope", "remove", "add", "add", "scope", "remove", "add", "scope", "remove"} {
		select {
		case a := <-actions:
			if a != want {
				t.Fatal(a)
			}
		default:
			t.Fatal("missing helper call")
		}
	}
	if _, err = os.Stat(filepath.Join(dir, "ssh-managed", "test")); !os.IsNotExist(err) {
		t.Fatal("managed key retained")
	}
}

func TestEnrollmentShell(t *testing.T) {
	shell, err := exec.LookPath("sh")
	if err != nil && runtime.GOOS == "windows" {
		shell = `C:\Program Files\Git\bin\sh.exe`
		_, err = os.Stat(shell)
	}
	if err != nil {
		t.Skip("sh unavailable")
	}
	script := `#!/bin/sh
cat <<'NESTED'
MESH_ENROLL
'$HOME' $(echo literal)
NESTED
if read answer; then exit 1; fi
printf 'choice:%s' "$1"`
	cmd := strings.Replace(enrollmentCommand(script, "1"), "</dev/tty", "<choice", 1)
	for _, uid := range []string{"0", "1000"} {
		prefix := `id(){ echo ` + uid + `; }; sudo(){ "$@"; }; echo 2 >choice; `
		dir := t.TempDir()
		run := exec.Command(shell, "-c", prefix+cmd)
		run.Dir = dir
		got, err := run.Output()
		if err != nil || string(got) != "MESH_ENROLL\n'$HOME' $(echo literal)\nchoice:docker" {
			t.Fatalf("installer tty failed: %v %s", err, got)
		}
	}
	for _, bad := range []string{strings.Replace(cmd, "if read answer; then exit 1; fi", "echo ran >marker", 1), cmd[:strings.Index(cmd, "read answer")]} {
		run := exec.Command(shell, "-c", `id(){ echo 0; }; echo 2 >choice; `+bad)
		run.Dir = t.TempDir()
		if got, err := run.Output(); err == nil || len(got) != 0 {
			t.Fatal("incomplete or changed input reached the installer")
		}
	}
}

func TestReadableInstaller(t *testing.T) {
	shell, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("sh unavailable")
	}
	const config = `{"nodeId":"test","example":"don't expand $HOME"}`
	const cert = "-----BEGIN CERTIFICATE-----\nexample\n-----END CERTIFICATE-----\n"
	const installer = `while [ $# -gt 0 ]; do
  case "$1" in --config-b64|--center-cert) printf '%s' "$2" | base64 -d >>result;; esac
  shift 2
done
`
	rel := &resolvedRelease{scriptURL: "https://example.test/install.sh", centerCert: cert, centerURL: "https://example.test", manifest: ReleaseManifest{ScriptSHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(installer))), Binary: &BinaryRelease{AMD64URL: "https://cnb.cool/test/mesh/mesh-worker-linux-amd64.tar.gz"}}}
	cmd := buildVerifiedCommand(rel, config, false, "", false)
	for _, source := range []string{"primary", "fallback", "invalid"} {
		t.Run(source, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "fixture"), []byte(installer), 0600); err != nil {
				t.Fatal(err)
			}
			prefix := `id(){ echo 0; }
curl(){
  case "` + source + `:$*" in
    primary:*|fallback:*cnb.cool*) src=fixture;;
    *) src=bad;;
  esac
  while [ "$1" != -o ]; do shift; done
  cat "$src" >"$2"
}
echo 'echo invalid >result' >bad
`
			run := exec.Command(shell, "-c", prefix+cmd)
			run.Dir = dir
			err := run.Run()
			got, readErr := os.ReadFile(filepath.Join(dir, "result"))
			if source == "invalid" {
				if err == nil || !os.IsNotExist(readErr) {
					t.Fatal("executed an unverified installer")
				}
			} else if err != nil || string(got) != config+cert {
				t.Fatalf("installer input mismatch: %v", err)
			}
		})
	}
}

func TestEnrollmentTools(t *testing.T) {
	shell, err := exec.LookPath("sh")
	if err != nil && runtime.GOOS == "windows" {
		shell = `C:\Program Files\Git\bin\sh.exe`
		_, err = os.Stat(shell)
	}
	if err != nil {
		t.Skip("sh unavailable")
	}
	_, rest, ok := strings.Cut(bootstrap, "ensure_tools()")
	fn, _, end := strings.Cut(rest, "\nensure_tools\n")
	if !ok || !end {
		t.Fatal("missing dependency check")
	}
	for _, tc := range []struct {
		name, manager, present, calls, failure string
	}{
		{"opencloudos", "dnf", "ip curl", "install -y wireguard-tools\n", ""},
		{"partial", "yum", "wg-quick", "install -y wireguard-tools iproute curl\n", ""},
		{"armbian-minimal", "apt-get", "", "update\ninstall -y --no-install-recommends wireguard-tools iproute2 curl ca-certificates util-linux tar gzip jq\n", ""},
		{"armbian-ready", "apt-get", "wg wg-quick ip curl flock tar gzip python3", "", ""},
		{"debian", "apt-get", "wg wg-quick", "update\ninstall -y iproute2 curl\n", ""},
		{"apt-lock", "apt-get", "wg wg-quick", "update\nupdate\ninstall -y iproute2 curl\ninstall -y iproute2 curl\n", ""},
		{"apt-error", "apt-get", "wg wg-quick", "update\n", "更新软件源失败"},
		{"ready", "", "wg wg-quick ip curl", "", ""},
		{"unsupported", "", "ip curl", "", "未找到"},
		{"repo-error", "dnf", "ip curl", "install -y wireguard-tools\n", "安装 wireguard-tools 失败"},
		{"incomplete", "dnf", "wg ip curl", "install -y wireguard-tools\n", "仍找不到 wg-quick"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			for _, tool := range strings.Fields(tc.present) {
				if err := os.WriteFile(filepath.Join(dir, tool), []byte("#!/bin/sh\nexit 0\n"), 0755); err != nil {
					t.Fatal(err)
				}
			}
			if tc.manager != "" {
				mock := `#!/bin/sh
printf '%s\n' "$*" >>calls
if [ "$scenario" = apt-lock ] && [ ! -f "$1.locked" ]; then
  : >"$1.locked"
  echo 'E: Could not get lock /var/lib/apt/lists/lock' >&2
  exit 100
fi
if [ "$scenario" = apt-error ]; then echo 'E: repository error' >&2; exit 100; fi
[ "$1" = install ] || exit 0
case "$scenario" in repo-error) exit 1;; incomplete) exit 0;; esac
if [ "$scenario" = armbian-minimal ]; then printf 'test' >bundle; fi
for tool in wg wg-quick ip curl flock tar gzip jq; do printf '#!/bin/sh\nexit 0\n' >"$tool"; done
"$chmod" +x wg wg-quick ip curl flock tar gzip jq
`
				if err := os.WriteFile(filepath.Join(dir, tc.manager), []byte(mock), 0755); err != nil {
					t.Fatal(err)
				}
			}
			cmd := exec.Command(shell, "-c", `set -eu
umask 077
fail(){ echo "$1" >&2; exit 1; }
export chmod="$(command -v chmod)" scenario="$1"
PATH="$PWD"
armbian=0
ca_bundle=bundle
case "$scenario" in armbian-*) armbian=1;; esac
if [ "$scenario" = armbian-ready ]; then printf 'test' >bundle; fi
sleep(){ [ "$1" = 5 ]; }
ensure_tools()`+fn+`
ensure_tools
ensure_tools
read choice
[ "$choice" = 2 ]
[ "$(umask)" = 0077 ]`, "sh", tc.name)
			cmd.Dir = dir
			cmd.Stdin = strings.NewReader("2\n")
			out, err := cmd.CombinedOutput()
			calls, _ := os.ReadFile(filepath.Join(dir, "calls"))
			if (err != nil) != (tc.failure != "") || !strings.Contains(string(out), tc.failure) || string(calls) != tc.calls {
				t.Fatalf("err=%v output=%s calls=%q", err, out, calls)
			}
		})
	}
}

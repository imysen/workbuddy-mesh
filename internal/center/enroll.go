package center

import (
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"golang.org/x/crypto/ssh"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"workbuddymesh/internal/terminal"
)

//go:embed ddns.sh
var ddnsWatch string

//go:embed bootstrap.sh
var bootstrap string
var occupied = errors.New("occupied")

func (s *server) nodeKey(n node) string {
	if n.Managed {
		return filepath.Join(s.cfg.DataDir, "ssh-managed", n.ID)
	}
	return filepath.Join(s.cfg.SSHDir, n.ID)
}

// Ask the privileged helper for its operator-configured boundary. Settings can only narrow it.
func (s *server) enrollmentPool(st RuntimeSettings) (netip.Prefix, error) {
	conn, err := net.DialTimeout("unix", s.cfg.WGSocket, 2*time.Second)
	if err != nil {
		return netip.Prefix{}, conflict("WireGuard helper 不可用")
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(3 * time.Second))
	var answer struct{ Center string }
	if json.NewEncoder(conn).Encode(map[string]string{"action": "scope"}) != nil || json.NewDecoder(conn).Decode(&answer) != nil || answer.Center == "" {
		return netip.Prefix{}, conflict("请更新 WireGuard helper 并检查地址池配置")
	}
	pool, err := netip.ParsePrefix(answer.Center)
	ov, e := buildRuntimeOverride(st)
	if err != nil || e != nil || !pool.Addr().Is4() || pool.Addr() != ov.centerIP || pool.Bits() < 16 || pool.Bits() > 29 {
		return netip.Prefix{}, conflict("中控地址与 helper 的 MESH_WG_CENTER_CIDR 不一致")
	}
	for addr := range enrollmentAddresses(pool) {
		for _, allowed := range ov.workers {
			if allowed.Contains(addr) {
				return pool, nil
			}
		}
	}
	return netip.Prefix{}, conflict("节点网段与 helper 可分配地址池没有交集（保留前六个地址及广播地址）")
}
func enrollmentAddresses(pool netip.Prefix) func(func(netip.Addr) bool) {
	return func(yield func(netip.Addr) bool) {
		ip := pool.Masked().Addr()
		for i := 0; i < 6; i++ {
			ip = ip.Next()
		}
		for ; pool.Contains(ip.Next()); ip = ip.Next() {
			if ip != pool.Addr() && !yield(ip) {
				return
			}
		}
	}
}
func (s *server) peer(action, ip, key string) (string, error) {
	conn, err := net.DialTimeout("unix", s.cfg.WGSocket, 2*time.Second)
	if err != nil {
		return "", err
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(22 * time.Second))
	if err = json.NewEncoder(conn).Encode(map[string]string{"action": action, "ip": ip, "key": key}); err != nil {
		return "", err
	}
	var res struct{ PublicKey, Error string }
	if err = json.NewDecoder(conn).Decode(&res); err != nil {
		return "", err
	}
	if res.Error == "occupied" {
		return "", occupied
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(res.PublicKey)
	if err != nil || len(raw) != 32 || res.Error != "" || strings.ContainsAny(res.PublicKey, "\r\n") {
		return "", errors.New("peer rejected")
	}
	return res.PublicKey, nil
}
func (s *server) detach(tx *sql.Tx, id string) (func(), func(), error) {
	var ip, key string
	err := tx.QueryRow(`SELECT ip,pub FROM managed_peers WHERE node=?`, id).Scan(&ip, &key)
	if err == sql.ErrNoRows {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	if _, err = tx.Exec(`DELETE FROM managed_peers WHERE node=?`, id); err != nil {
		return nil, nil, err
	}
	if _, err = s.peer("remove", ip, key); err != nil {
		return nil, nil, err
	}
	return func() { s.peer("add", ip, key) }, func() { os.Remove(s.nodeKey(node{ID: id, Managed: true})) }, nil
}
func (s *server) enroll(w http.ResponseWriter, r *http.Request, id, name string) {
	s.issueEnrollment(w, r, id, name, false)
}

func (s *server) reissueEnrollment(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		Replace bool `json:"replaceWireGuard"`
	}
	if !nodeID.MatchString(id) {
		fail(w, 400, "invalid_id", "节点标识无效")
		return
	}
	if !decode(w, r, &req) {
		return
	}
	if !req.Replace {
		fail(w, 400, "confirm_replace", "请确认作废旧 wg0 配置后再重新生成")
		return
	}
	s.issueEnrollment(w, r, id, "", true)
}

func (s *server) issueEnrollment(w http.ResponseWriter, r *http.Request, id, name string, reissue bool) {
	host, port, err := net.SplitHostPort(s.cfg.WGEndpoint)
	p, _ := strconv.Atoi(port)
	st := s.effectiveSettings()

	if s.cfg.WGSocket == "" || err != nil || !regexp.MustCompile(`^[a-zA-Z0-9.-]+$`).MatchString(host) || p < 1 || p > 65535 || strconv.Itoa(p) != port {
		fail(w, 409, "wg_disabled", "请配置中控 WG Endpoint、helper 和内部地址")
		return
	}
	rel, detail := s.resolveRelease("")
	if rel == nil {
		fail(w, 409, "release", detail)
		return
	}
	priv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		report(w, err)
		return
	}
	raw := priv.Bytes()
	raw[0] &= 248
	raw[31] = (raw[31] & 127) | 64
	defer clear(raw)
	b64 := base64.StdEncoding.EncodeToString
	pub := b64(priv.PublicKey().Bytes())
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.validLocked(current(r)) {
		expired(w)
		return
	}
	if s.effectiveSettings().Version != st.Version {
		report(w, conflict("设置已变化，请重试"))
		return
	}
	pool, err := s.enrollmentPool(st)
	if err != nil {
		report(w, err)
		return
	}
	center := pool.Addr().String()
	if reissue {
		n, err := s.getNode(id)
		if err != nil || !n.Managed || !n.Enabled || n.Pin != "" || n.SSH.HostKey != "" || n.Seen != nil || !s.allowed(n.IP) || !pool.Contains(netip.MustParseAddr(n.IP)) {
			fail(w, 409, "reissue", "仅允许尚未安装且未绑定的受管节点重新生成命令")
			return
		}
		key, err := os.ReadFile(s.nodeKey(n))
		if err != nil {
			fail(w, 409, "key", "受管 SSH 密钥不可用")
			return
		}
		defer clear(key)
		signer, err := ssh.ParsePrivateKey(key)
		if err != nil {
			fail(w, 409, "key", "受管 SSH 密钥不可用")
			return
		}
		var payload enrollmentData
		err = s.rotatePendingPeer(r, n, pub, func(tx *sql.Tx, own string) error {
			payload = s.buildEnrollment(n.ID, n.IP, rel, st, center, host, port, own, pub, raw, signer)
			return s.saveEnrollment(tx, n.ID, n.IP, pub, payload.Command)
		})
		if err != nil {
			report(w, err)
			return
		}
		sendEnrollment(w, n, 200, payload)
		return
	}
	_, sk, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		report(w, err)
		return
	}
	defer clear(sk)
	signer, err := ssh.NewSignerFromKey(sk)
	if err != nil {
		report(w, err)
		return
	}
	block, err := ssh.MarshalPrivateKey(sk, id)
	if err != nil {
		report(w, err)
		return
	}
	var ip, own string
	for addr := range enrollmentAddresses(pool) {
		candidate := addr.String()
		if !s.allowed(candidate) {
			continue
		}
		var used bool
		if err = s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM nodes WHERE ip=?)`, candidate).Scan(&used); err != nil {
			report(w, err)
			return
		}
		if used {
			continue
		}
		own, err = s.peer("preview", candidate, pub)
		if err == occupied {
			continue
		}
		if err != nil {
			fail(w, 503, "wg_helper", "无法预演，请检查 helper 权限与 wg0")
			return
		}
		ip = candidate
		break
	}
	if ip == "" {
		fail(w, 409, "no_ip", "没有可分配的地址，请检查允许网段")
		return
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		report(w, err)
		return
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`INSERT INTO nodes(id,name,ip) VALUES(?,?,?)`, id, name, ip); err != nil {
		fail(w, 409, "duplicate", "节点 ID 或地址重复")
		return
	}
	if _, err = tx.Exec(`INSERT INTO managed_peers VALUES(?,?,?)`, id, ip, pub); err != nil {
		report(w, err)
		return
	}
	payload := s.buildEnrollment(id, ip, rel, st, center, host, port, own, pub, raw, signer)
	if err = s.saveEnrollment(tx, id, ip, pub, payload.Command); err != nil {
		report(w, err)
		return
	}
	if err = record(tx, "node.enroll", id, "success"); err != nil {
		report(w, err)
		return
	}
	path := s.nodeKey(node{ID: id, Managed: true})
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		report(w, err)
		return
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		report(w, err)
		return
	}
	ok := false
	defer func() {
		if !ok {
			os.Remove(path)
		}
	}()
	err = pem.Encode(file, block)
	cerr := file.Close()
	if err != nil || cerr != nil {
		fail(w, 500, "key", "无法保存节点密钥")
		return
	}
	actual, err := s.peer("add", ip, pub)
	if err != nil || actual != own {
		if err == nil {
			s.peer("remove", ip, pub)
		}
		fail(w, 503, "peer", "添加 peer 失败，请核对 helper 日志")
		return
	}
	if err = tx.Commit(); err != nil {
		s.peer("remove", ip, pub)
		report(w, err)
		return
	}
	ok = true
	n, err := s.getNode(id)
	if err != nil {
		report(w, err)
		return
	}
	sendEnrollment(w, n, 201, payload)
}

// Caller holds s.mu. The helper checks exact ownership and never replaces a manual peer.
func (s *server) rotatePendingPeer(r *http.Request, n node, pub string, save func(*sql.Tx, string) error) error {
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var old string
	if err = tx.QueryRow(`SELECT pub FROM managed_peers WHERE node=? AND ip=?`, n.ID, n.IP).Scan(&old); err != nil {
		return err
	}
	if _, err = tx.Exec(`UPDATE managed_peers SET pub=? WHERE node=?`, pub, n.ID); err != nil {
		return err
	}
	if err = record(tx, "node.reissue", n.ID, "success"); err != nil {
		return err
	}
	own, err := s.peer("remove", n.IP, old)
	if err != nil {
		return conflict("无法移除原受管 peer，请检查 helper 和 wg0")
	}
	actual, addErr := s.peer("add", n.IP, pub)
	if addErr == nil && actual == own {
		if err = save(tx, own); err == nil && tx.Commit() == nil {
			return nil
		}
	}
	if addErr == nil {
		if _, e := s.peer("remove", n.IP, pub); e != nil {
			return conflict("新 peer 回滚失败，请核对宿主机 wg0")
		}
	}
	if _, e := s.peer("add", n.IP, old); e != nil {
		return conflict("原 peer 恢复失败，请核对宿主机 wg0")
	}
	return conflict("命令生成失败，已恢复原 peer")
}

// The quoted here-document keeps the raw script out of sudo's arguments and
// prevents the outer shell from expanding nested heredocs or substitutions.
func enrollmentCommand(script, defaultChoice string) string {
	if !strings.HasSuffix(script, "\n") {
		script += "\n"
	}
	end := "MESH_ENROLL"
	for strings.Contains("\n"+script, "\n"+end+"\n") {
		end += "_"
	}
	return fmt.Sprintf(` (
  set -eu
  # Read the choice in the foreground, before sudo redirects its stdin.
  while :; do
    printf '请选择 Worker 部署方式：1) 二进制 + systemd  2) Docker Compose  q) 取消 [%%s]：' '%s' >&2
    IFS= read -r answer </dev/tty || { echo '请在交互终端中运行安装命令。' >&2; exit 1; }
    case "${answer:-%s}" in
      1|binary|systemd) mode=systemd; break ;;
      2|docker) mode=docker; break ;;
      q|Q) exit 0 ;;
      *) echo '请输入 1 或 2。' >&2 ;;
    esac
  done
  if [ "$(id -u)" = 0 ]; then set -- sh; else set -- sudo sh; fi
  "$@" -c '
    set -eu
    umask 077
    d=$(mktemp -d)
    cleanup() { rm -f "$d/enroll.sh"; rmdir "$d"; }
    trap cleanup EXIT
    cat >"$d/enroll.sh"
    echo "%x  $d/enroll.sh" | sha256sum -c - >/dev/null
    sh "$d/enroll.sh" "$1" </dev/null
  ' mesh-enroll "$mode" <<'%s'
%s%s
)`, defaultChoice, defaultChoice, sha256.Sum256([]byte(script)), end, script, end)
}

func (s *server) buildEnrollment(id, ip string, rel *resolvedRelease, st RuntimeSettings, center, host, port, own, pub string, raw []byte, signer ssh.Signer) enrollmentData {
	b64 := base64.StdEncoding.EncodeToString
	conf := fmt.Sprintf("[Interface]\nAddress = %s/32\nPrivateKey = %s\n\n[Peer]\nPublicKey = %s\nEndpoint = %s\nAllowedIPs = %s/32", ip, b64(raw), own, s.cfg.WGEndpoint, center)
	cfg, _ := json.Marshal(map[string]string{"nodeId": id, "listen": fmt.Sprintf("%s:%d", ip, st.WorkerPort), "centerUrl": st.InternalURL, "centerCertificateSha256": s.pin, "stateDir": "/var/lib/mesh-worker"})
	watch := ""
	if net.ParseIP(host) == nil {
		watch = strings.NewReplacer("{{center}}", center, "{{host}}", host, "{{port}}", port, "{{peer}}", own, "{{nodekey}}", pub).Replace(ddnsWatch)
	}
	choice := "1"
	if rel.manifest.Binary == nil || rel.manifest.Binary.AMD64SHA256 == "" {
		choice = "2"
	}
	script := strings.NewReplacer("{{ddns}}", watch, "{{id}}", id, "{{nodekey}}", pub, "{{center}}", center, "{{conf}}", conf, "{{ssh}}", strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey()))), "{{install}}", buildVerifiedCommand(rel, string(cfg), false, "enroll", false)).Replace(bootstrap)
	return enrollmentData{enrollmentCommand(script, choice), rel.scriptURL, script, conf}
}

type enrollmentData struct {
	Command   string `json:"enrollCommand"`
	Source    string `json:"installerUrl"`
	Bootstrap string `json:"bootstrap"`
	Conf      string `json:"wgConfig"`
}

func sendEnrollment(w http.ResponseWriter, n node, status int, data enrollmentData) {
	w.Header().Set("Cache-Control", "no-store")
	respond(w, status, struct {
		node
		enrollmentData
	}{n, data})
}

// The command embeds the original wg0, SSH public key and pinned installer. Do
// not rebuild it with a newer release or change the peer just to display it.
func enrollmentContext(id, ip, pub string) []byte {
	return []byte(id + "\x00" + ip + "\x00" + pub)
}

const enrollmentKey = "pending-install.key"

func (s *server) saveEnrollment(tx *sql.Tx, id, ip, pub, command string) error {
	box, err := s.localCipher(enrollmentKey, true)
	if err != nil {
		return err
	}
	sealed := box.Seal(nil, nil, []byte(command), enrollmentContext(id, ip, pub))
	_, err = tx.Exec(`INSERT INTO pending_install(node,sealed) VALUES(?,?) ON CONFLICT(node) DO UPDATE SET sealed=excluded.sealed`, id, sealed)
	return err
}

func (s *server) readEnrollment(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !nodeID.MatchString(id) {
		fail(w, 400, "invalid_id", "节点标识无效")
		return
	}
	if !decode(w, r, &struct{}{}) {
		return
	}
	var command []byte
	ok := s.manage(w, r, "node.install.read", id, func(tx *sql.Tx) error {
		var ip, pub string
		var sealed []byte
		err := tx.QueryRow(`SELECT n.ip,p.pub,i.sealed FROM nodes n
            JOIN managed_peers p ON p.node=n.id AND p.ip=n.ip
            LEFT JOIN pending_install i ON i.node=n.id
            WHERE n.id=? AND n.enabled=1 AND n.pin IS NULL AND n.seen IS NULL`, id).Scan(&ip, &pub, &sealed)
		if err == sql.ErrNoRows || err == nil && !s.allowed(ip) {
			return conflict("仅可读取已启用、待接入的受管节点安装命令")
		}
		if err != nil || sealed == nil {
			return err
		}
		box, err := s.localCipher(enrollmentKey, false)
		if err == nil {
			command, err = box.Open(nil, nil, sealed, enrollmentContext(id, ip, pub))
		}
		if err != nil {
			return conflict("原安装命令解密失败，请检查中控数据卷及备份。原隧道未作废。")
		}
		return nil
	})
	defer clear(command)
	if !ok {
		return
	}
	if command == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	respond(w, 200, map[string]string{"enrollCommand": string(command)})
}

// Trust on first use only on the verified managed /32, after SSH public-key auth succeeds.
func (s *server) pairHost(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !nodeID.MatchString(id) {
		fail(w, 400, "invalid_id", "节点标识无效")
		return
	}
	if !decode(w, r, &struct{}{}) {
		return
	}
	n, err := s.getNode(id)
	if err == nil && !n.Managed && n.Enabled && n.Pin == "" && s.allowed(n.IP) {
		if !n.SSH.Enabled || !n.SSH.KeyAvailable || n.SSH.HostKey == "" {
			fail(w, 409, "ssh", "请先在节点的 SSH 设置中配置可信主机指纹与专用密钥")
			return
		}
		target := terminal.Target{Address: net.JoinHostPort(n.IP, strconv.Itoa(n.SSH.Port)), User: n.SSH.User, HostKeySHA256: n.SSH.HostKey, KeyPath: s.nodeKey(n)}
		run := s.sshExec
		if run == nil {
			run = terminal.Exec
		}
		ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
		defer cancel()
		raw, err := run(ctx, target, "head -c 65 /var/lib/mesh-worker/certificate.sha256")
		pin := strings.TrimSpace(raw)
		if err != nil || !digest.MatchString(pin) || pin == s.pin {
			fail(w, 409, "ssh", "无法通过已验证的 SSH 读取 Worker 证书，请检查安装状态和文件权限")
			return
		}
		s.change(w, r, "node.pair", id, `UPDATE nodes SET pin=? WHERE id=? AND enabled=1 AND ip=? AND pin IS NULL AND ssh_enabled=1 AND ssh_user=? AND ssh_port=? AND ssh_key=? AND NOT EXISTS(SELECT 1 FROM managed_peers WHERE node=?)`, pin, id, n.IP, n.SSH.User, n.SSH.Port, n.SSH.HostKey, id)
		return
	}
	if err != nil || !n.Managed || !n.Enabled || !s.allowed(n.IP) || n.Pin != "" || n.SSH.HostKey != "" {
		fail(w, 409, "pair", "只允许首次绑定已启用的自动接入节点")
		return
	}
	var key string
	if err = s.db.QueryRow(`SELECT pub FROM managed_peers WHERE node=? AND ip=?`, id, n.IP).Scan(&key); err != nil {
		report(w, err)
		return
	}
	if _, err = s.peer("verify", n.IP, key); err != nil {
		fail(w, 409, "peer", "中控无法核对该节点的 WireGuard 配置，请检查 wg0 和 helper")
		return
	}
	pin, hostKey, err := terminal.Pair(r.Context(), net.JoinHostPort(n.IP, "22"), s.nodeKey(n))
	if err != nil || !digest.MatchString(pin) || pin == s.pin {
		fail(w, 409, "ssh", "请检查隧道、宿主机 root 公钥登录、22 端口和 Worker 安装状态")
		return
	}
	s.change(w, r, "node.pair", id, `UPDATE nodes SET pin=?,ssh_user='root',ssh_port=22,ssh_key=?,ssh_enabled=1 WHERE id=? AND enabled=1 AND pin IS NULL AND ssh_key='' AND EXISTS(SELECT 1 FROM managed_peers WHERE node=? AND pub=?)`, pin, hostKey, id, id, key)
}

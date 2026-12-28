package center

import (
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"workbuddymesh/internal/identity"
)

func fingerprint(der []byte) string { d := sha256.Sum256(der); return hex.EncodeToString(d[:]) }
func validCert(c *x509.Certificate, role x509.ExtKeyUsage) bool {
	now := time.Now()
	return !now.Before(c.NotBefore) && now.Before(c.NotAfter) && !c.IsCA && c.PublicKeyAlgorithm == x509.Ed25519 && c.KeyUsage&x509.KeyUsageDigitalSignature != 0 && slices.Contains(c.ExtKeyUsage, role) && len(c.UnhandledCriticalExtensions) == 0
}
func centerIdentity(cfg Config) (tls.Certificate, error) {
	path := filepath.Join(cfg.DataDir, "identity.pem")
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		if err = identity.Create("mesh-center", cfg.CenterIP, path); err != nil {
			return tls.Certificate{}, err
		}
	}
	pair, err := tls.LoadX509KeyPair(path, path)
	if err != nil {
		return pair, err
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return pair, err
	}
	if leaf.Subject.CommonName != "mesh-center" || leaf.VerifyHostname(cfg.CenterIP.String()) != nil || !validCert(leaf, x509.ExtKeyUsageServerAuth) || !validCert(leaf, x509.ExtKeyUsageClientAuth) {
		return pair, errors.New("中控证书已失效或与内部地址不匹配，保留原身份，请核对配置")
	}
	pair.Leaf = leaf
	return pair, nil
}
func (s *server) trusted(cs tls.ConnectionState) error {
	denied := errors.New("节点证书未登记或身份不匹配")
	if len(cs.PeerCertificates) != 1 {
		return denied
	}
	leaf := cs.PeerCertificates[0]
	if !validCert(leaf, x509.ExtKeyUsageClientAuth) || len(leaf.IPAddresses) != 1 || !nodeID.MatchString(leaf.Subject.CommonName) {
		return denied
	}
	ip := leaf.IPAddresses[0].String()
	if !s.allowed(ip) {
		return denied
	}
	var present int
	if err := s.db.QueryRow(`SELECT 1 FROM nodes WHERE id=? AND ip=? AND pin=?`, leaf.Subject.CommonName, ip, fingerprint(leaf.Raw)).Scan(&present); err != nil {
		return denied
	}
	return nil
}
func (s *server) tlsConfig(pair tls.Certificate) *tls.Config {
	return &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{pair}, ClientAuth: tls.RequireAnyClientCert, VerifyConnection: s.trusted, SessionTicketsDisabled: true}
}

var tag = regexp.MustCompile(`^[A-Za-z0-9_.+-]{1,64}$`)

func (s *server) heartbeat(w http.ResponseWriter, r *http.Request) {
	var h struct {
		ID      string `json:"nodeId"`
		Version string `json:"version"`
		Arch    string `json:"arch"`
		Uptime  *int64 `json:"uptimeSeconds"`
	}
	if r.TLS == nil || len(r.TLS.PeerCertificates) != 1 {
		w.WriteHeader(403)
		return
	}
	if !decode(w, r, &h) {
		return
	}
	leaf := r.TLS.PeerCertificates[0]
	if !validCert(leaf, x509.ExtKeyUsageClientAuth) || h.ID != leaf.Subject.CommonName || len(leaf.IPAddresses) != 1 || !s.allowed(leaf.IPAddresses[0].String()) {
		w.WriteHeader(403)
		return
	}
	if !tag.MatchString(h.Version) || !tag.MatchString(h.Arch) || h.Uptime == nil || *h.Uptime < 0 {
		w.WriteHeader(400)
		return
	}
	proto := 1 // Legacy Workers speak protocol 1 and omit this header.
	if values := r.Header.Values("X-Mesh-Protocol"); len(values) > 0 {
		v, err := strconv.ParseUint(values[0], 10, 16)
		if len(values) != 1 || err != nil || v == 0 {
			fail(w, 400, "invalid_protocol", "通信协议无效")
			return
		}
		proto = int(v)
	}
	// 在写入时重验当前绑定，避免复用旧 TLS 连接时误更新重建后的节点。
	largeRequests := r.Header.Get("X-Mesh-Large-Requests") == "1"
	res, err := s.db.ExecContext(r.Context(), `UPDATE nodes SET version=?,protocol=?,arch=?,uptime=?,seen=?,large_requests=? WHERE id=? AND ip=? AND pin=?`, h.Version, proto, h.Arch, *h.Uptime, time.Now().Unix(), largeRequests, h.ID, leaf.IPAddresses[0].String(), fingerprint(leaf.Raw))
	if err != nil {
		dbError(w, err)
		return
	}
	if n, _ := res.RowsAffected(); n != 1 {
		w.WriteHeader(403)
		return
	}
	if raw := r.Header.Get("X-Mesh-Machine"); raw != "" {
		if m := readMachine(raw); m != nil {
			// Store only known machine fields, never arbitrary header data.
			clean, _ := json.Marshal(m)
			raw = base64.RawURLEncoding.EncodeToString(clean)
			// Bind even this optional report to the same identity if the node was replaced.
			_, err = s.db.ExecContext(r.Context(), `INSERT INTO node_machine(node,info) SELECT id,? FROM nodes WHERE id=? AND pin=? ON CONFLICT(node) DO UPDATE SET info=excluded.info WHERE info!=excluded.info`, raw, h.ID, fingerprint(leaf.Raw))
			if err != nil {
				dbError(w, err)
				return
			}
		}
	}
	w.WriteHeader(204)
}
func (s *server) internal() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /internal/v1/release", func(w http.ResponseWriter, r *http.Request) {
		if r.TLS == nil || s.trusted(*r.TLS) != nil {
			fail(w, 403, "denied", "未绑定节点")
			return
		}
		rel, detail := s.resolveRelease("")
		if rel == nil {
			fail(w, 409, "release", detail)
			return
		}
		m := rel.manifest
		m.ScriptURL = rel.scriptURL
		if m.Docker != nil {
			m.Docker.WorkerImage = rel.workerImage
		}
		if b := m.Binary; b != nil {
			if b.AMD64URL == "" && rel.baseURL != "" {
				b.AMD64URL = rel.baseURL + "/mesh-worker-linux-amd64.tar.gz"
				b.ARM64URL = rel.baseURL + "/mesh-worker-linux-arm64.tar.gz"
				if b.ARMv7SHA256 != "" && b.ARMv7URL == "" {
					b.ARMv7URL = rel.baseURL + "/mesh-worker-linux-armv7.tar.gz"
				}
			}
			if strings.HasPrefix(b.AMD64URL, "https://cnb.cool/") && strings.HasSuffix(b.AMD64URL, "/mesh-worker-linux-amd64.tar.gz") {
				m.ScriptURL = strings.TrimSuffix(b.AMD64URL, "/mesh-worker-linux-amd64.tar.gz") + "/install.sh"
			}
		}
		w.Header().Set("Cache-Control", "no-store")
		respond(w, 200, m)
	})
	mux.HandleFunc("POST /internal/v1/heartbeats", s.heartbeat)
	mux.HandleFunc("POST /internal/v1/node-sessions", s.openBoot)
	mux.HandleFunc("POST /internal/v1/ownership", s.acquire)
	mux.HandleFunc("POST /internal/v1/identity-key", s.identityKey)
	mux.HandleFunc("POST /internal/v1/snapshots", s.snapshot)
	mux.HandleFunc("POST /internal/v1/receipts", s.receipt)
	return mux
}

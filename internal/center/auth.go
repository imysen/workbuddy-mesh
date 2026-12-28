package center

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
)

type session struct {
	passkey       *passkeyChallenge
	Passkey       bool `json:"passkeyEnabled,omitempty"`
	setupSecret   string
	setupFailures int
	setupExpiry   time.Time
	TOTP          bool `json:"totpEnabled,omitempty"`
	lan           bool
	Auth          bool   `json:"isAuthenticated"`
	CSRF          string `json:"csrfToken"`
	id            string
	expires       time.Time
}
type ticket struct {
	sid, node string
	expires   time.Time
}
type active struct {
	sid, node string
	cancel    context.CancelFunc
}
type server struct {
	checkinWake    chan struct{}
	modelRefresh   sync.Mutex
	catalogCache   catalogView
	catalogAttempt time.Time
	lastManual     time.Time
	cfg            Config
	db             *sql.DB
	pin            string
	pair           tls.Certificate
	cfgMu          sync.RWMutex
	override       *runtimeOverride
	assets         assetSettings
	httpClient     *http.Client
	allowLocalSync bool
	sshExec        sshExecFunc
	mu             sync.Mutex // 会话、节点管理变更与终端撤销共用一把锁，网络流量与口令校验不占用它。
	sessions       map[string]session
	tickets        map[string]ticket
	terminals      map[string]active
	upgrading      map[string]bool
	terminalWG     sync.WaitGroup
	closing        bool
	checkMu        sync.Mutex
	failures       []time.Time
}

func newServer(c Config, db *sql.DB, pin string) *server {
	s := &server{cfg: c, db: db, pin: pin, sessions: map[string]session{}, tickets: map[string]ticket{}, terminals: map[string]active{}, upgrading: map[string]bool{}}
	s.loadRuntimeSettings()
	s.checkinWake = make(chan struct{}, 1)
	s.loadAssetSettings()
	return s
}
func respond(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
func fail(w http.ResponseWriter, status int, code, msg string) {
	respond(w, status, map[string]string{"errorCode": code, "message": msg})
}
func dbError(w http.ResponseWriter, err error) {
	if errors.Is(err, sql.ErrNoRows) {
		fail(w, 404, "not_found", "节点不存在")
		return
	}
	log.Printf("数据库操作失败: %T", err)
	fail(w, 500, "storage", "数据库操作失败")
}
func decode(w http.ResponseWriter, r *http.Request, body any) bool {
	return decodeLimited(w, r, body, 16<<10)
}
func decodeLimited(w http.ResponseWriter, r *http.Request, body any, limit int64) bool {
	typ, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	d.DisallowUnknownFields()
	if typ == "application/json" {
		err := d.Decode(body)
		if err == nil {
			err = d.Decode(new(any))
			if err == io.EOF {
				return true
			}
		}
		var large *http.MaxBytesError
		if errors.As(err, &large) {
			fail(w, 413, "admin_body_too_large", "管理请求的 JSON 总大小超过 "+strconv.FormatInt(limit/1024, 10)+" KiB")
			return false
		}
	}
	fail(w, 400, "invalid_body", "请检查请求格式和字段")
	return false
}
func token() string {
	var b [32]byte
	rand.Read(b[:])
	return base64.RawURLEncoding.EncodeToString(b[:])
}
func (s *server) cookie(lan bool) *http.Cookie {
	if lan {
		return &http.Cookie{Name: "meshLANAdmin", Path: "/api/v1/", SameSite: http.SameSiteStrictMode, HttpOnly: true}
	}
	c := &http.Cookie{Name: "__Host-meshAdmin", Path: "/", SameSite: http.SameSiteStrictMode, HttpOnly: true, Secure: true}
	if strings.HasPrefix(s.cfg.Origin, "http://") {
		c.Name = "meshLocalAdmin"
		c.Secure = false
	}
	return c
}
func (s *server) revokeLocked(sid, id string) {
	for k, t := range s.tickets {
		if (sid != "" && t.sid == sid) || (id != "" && t.node == id) {
			delete(s.tickets, k)
		}
	}
	for _, t := range s.terminals {
		if (sid != "" && t.sid == sid) || (id != "" && t.node == id) {
			t.cancel()
		}
	}
	if sid != "" {
		delete(s.sessions, sid)
	}
}
func (s *server) pruneLocked() {
	now := time.Now()
	for id, ss := range s.sessions {
		if !ss.expires.After(now) {
			s.revokeLocked(id, "")
		}
	}
	for k, t := range s.tickets {
		if !t.expires.After(now) {
			delete(s.tickets, k)
		}
	}
}
func (s *server) newSessionLocked(w http.ResponseWriter, auth, lan bool) session {
	ttl := 10 * time.Minute
	if auth {
		ttl = 8 * time.Hour
	}
	ss := session{lan: lan, Auth: auth, CSRF: token(), id: token(), expires: time.Now().Add(ttl)}
	s.sessions[ss.id] = ss
	c := s.cookie(ss.lan)
	c.Value = ss.id
	c.MaxAge = int(ttl.Seconds())
	http.SetCookie(w, c)
	return ss
}
func (s *server) validLocked(ss session) bool {
	return !s.closing && ss.expires.After(time.Now()) && s.sessions[ss.id].CSRF == ss.CSRF && ss.id != ""
}
func (s *server) verify(w http.ResponseWriter, password, action, id string, ss session) bool {
	if !s.checkMu.TryLock() {
		fail(w, 429, "busy", "正在校验其他请求，请稍后再试")
		return false
	}
	defer s.checkMu.Unlock()
	now := time.Now()
	for len(s.failures) > 0 && now.Sub(s.failures[0]) >= time.Minute {
		s.failures = s.failures[1:]
	}
	if len(s.failures) >= 6 {
		w.Header().Set("Retry-After", "60")
		fail(w, 429, "rate_limit", "验证失败次数过多，请稍后再试")
		return false
	}
	var hash []byte
	err := s.db.QueryRow(`SELECT hash FROM admin WHERE id=1`).Scan(&hash)
	if errors.Is(err, sql.ErrNoRows) {
		fail(w, 503, "not_initialized", "请配置 MESH_ADMIN_PASSWORD 并重启，或在中控终端执行 mesh-center admin init")
		return false
	}
	if err != nil {
		dbError(w, err)
		return false
	}
	useCode := len(password) == 6 && action != "totp.setup" && action != "totp.disable" && action != "passkey.setup" && action != "passkey.disable"
	valid := false
	if useCode {
		valid, err = s.consumeCode(password, now)
		if err != nil {
			dbError(w, err)
			return false
		}
	} else {
		valid = len(password) <= 72 && bcrypt.CompareHashAndPassword(hash, []byte(password)) == nil
	}
	if !valid {
		s.failures = append(s.failures, now)
		s.audit(action, id, "failure")
		code := 401
		if ss.Auth {
			code = 403
		}
		if useCode {
			fail(w, code, "invalid_totp", "动态码无效或已使用，请等待下一组动态码")
		} else {
			fail(w, code, "invalid_password", "管理员密码不正确")
		}
		return false
	}
	return true
}
func (s *server) account(w http.ResponseWriter, r *http.Request, ss session) {
	switch r.Method {
	case http.MethodGet:
		if err := s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM admin_totp), EXISTS(SELECT 1 FROM admin_passkey WHERE origin=?)`, s.consoleOrigin(ss.lan)).Scan(&ss.TOTP, &ss.Passkey); err != nil {
			dbError(w, err)
			return
		}
		respond(w, 200, ss)
	case http.MethodPost:
		var req struct {
			Password string `json:"password"`
		}
		if !decode(w, r, &req) || !s.verify(w, req.Password, "login", "", ss) {
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if !s.validLocked(ss) {
			expired(w)
			return
		}
		s.revokeLocked(ss.id, "")
		s.audit("login", "", "success")
		respond(w, 200, s.newSessionLocked(w, true, ss.lan))
	case http.MethodDelete:
		s.mu.Lock()
		s.revokeLocked(ss.id, "")
		s.mu.Unlock()
		c := s.cookie(ss.lan)
		c.MaxAge = -1
		http.SetCookie(w, c)
		s.audit("logout", "", "success")
		w.WriteHeader(204)
	default:
		fail(w, 405, "method", "不支持的操作")
	}
}
func expired(w http.ResponseWriter) { fail(w, 401, "unauthorized", "请重新登录") }
func (s *server) consoleOrigin(lan bool) string {
	if lan {
		return s.cfg.LANOrigin
	}
	return s.cfg.Origin
}
func (s *server) guard(next http.Handler, lan bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		isSession := r.URL.Path == "/api/v1/session"
		write := r.Method != "GET" && r.Method != "HEAD"
		if origins := r.Header.Values("Origin"); (write || len(origins) > 0) && (len(origins) != 1 || origins[0] != s.consoleOrigin(lan)) {
			fail(w, 403, "origin", "请求来源不匹配")
			return
		}
		var sid string
		if c, e := r.Cookie(s.cookie(lan).Name); e == nil {
			sid = c.Value
		}
		s.mu.Lock()
		s.pruneLocked()
		ss, ok := s.sessions[sid]
		ok = ok && ss.lan == lan
		if !ok && isSession && r.Method == "GET" && len(s.sessions) < 4096 {
			ss = s.newSessionLocked(w, false, lan)
			ok = true
		}
		s.mu.Unlock()
		passkeyLogin := r.URL.Path == "/api/v1/session/passkey" && (r.Method == "POST" || r.Method == "PUT")
		if !ok || (!ss.Auth && !passkeyLogin && !(isSession && (r.Method == "GET" || r.Method == "POST"))) {
			expired(w)
			return
		}
		if write && r.Header.Get("X-CSRF-Token") != ss.CSRF {
			fail(w, 403, "csrf", "会话校验失败，请刷新页面")
			return
		}
		if passkeyLogin {
			if ss.Auth {
				report(w, conflict("当前会话已登录"))
				return
			}
			s.passkey(w, r, ss, false)
			return
		}
		if isSession {
			s.account(w, r, ss)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), sessionKey{}, ss)))
	}
}

type sessionKey struct{}

func current(r *http.Request) session { return r.Context().Value(sessionKey{}).(session) }

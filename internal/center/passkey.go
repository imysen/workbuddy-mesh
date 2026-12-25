package center

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
)

// A single administrator can bind one discoverable credential. Never derive the
// relying party from a Host or forwarding header supplied by the client.
type passkeyUser struct {
	handle      []byte
	credentials []webauthn.Credential
}

func (u passkeyUser) WebAuthnID() []byte                         { return u.handle }
func (passkeyUser) WebAuthnName() string                         { return "admin" }
func (passkeyUser) WebAuthnDisplayName() string                  { return "Mesh 管理员" }
func (u passkeyUser) WebAuthnCredentials() []webauthn.Credential { return u.credentials }

type passkeyChallenge struct {
	setup bool
	data  webauthn.SessionData
}

func passkeyRP(origin string) *webauthn.WebAuthn {
	u, err := url.Parse(origin)
	if err != nil || u.Hostname() == "" || net.ParseIP(u.Hostname()) != nil || (u.Scheme != "https" && !(u.Scheme == "http" && u.Hostname() == "localhost")) {
		return nil
	}
	rp, err := webauthn.New(&webauthn.Config{RPID: u.Hostname(), RPDisplayName: "WorkBuddy Mesh", RPOrigins: []string{origin}})
	if err != nil {
		return nil
	}
	return rp
}

func (s *server) passkey(w http.ResponseWriter, r *http.Request, ss session, setup bool) {
	origin := s.consoleOrigin(ss.lan)
	rp := passkeyRP(origin)
	if setup && r.Method == "GET" {
		var bound string
		err := s.db.QueryRow(`SELECT origin FROM admin_passkey WHERE id=1`).Scan(&bound)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			dbError(w, err)
			return
		}
		respond(w, 200, map[string]bool{"enabled": bound != "", "available": rp != nil && (bound == "" || bound == origin)})
		return
	}
	if setup && r.Method == "DELETE" {
		var req struct {
			Password string `json:"password"`
		}
		if !decode(w, r, &req) || !s.verify(w, req.Password, "passkey.disable", "", ss) {
			return
		}
		s.savePasskey(w, r, ss, nil, nil, nil)
		return
	}
	if r.Method != "POST" && r.Method != "PUT" {
		fail(w, 405, "method", "不支持的操作")
		return
	}
	if rp == nil {
		report(w, conflict("请通过 HTTPS 域名或 localhost 使用通行密钥"))
		return
	}
	var user passkeyUser
	var previous []byte
	if setup {
		var exists bool
		if err := s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM admin_passkey)`).Scan(&exists); err != nil {
			dbError(w, err)
			return
		}
		if exists {
			report(w, conflict("已绑定，请先解除原通行密钥"))
			return
		}
	} else {
		err := s.db.QueryRow(`SELECT handle, credential FROM admin_passkey WHERE id=1 AND origin=?`, origin).Scan(&user.handle, &previous)
		if errors.Is(err, sql.ErrNoRows) {
			report(w, conflict("此入口未绑定通行密钥"))
			return
		}
		if err != nil {
			dbError(w, err)
			return
		}
		var cred webauthn.Credential
		if err = json.Unmarshal(previous, &cred); err != nil {
			dbError(w, err)
			return
		}
		user.credentials = []webauthn.Credential{cred}
	}
	if r.Method == "POST" {
		var req struct {
			Password string `json:"password"`
		}
		if !decode(w, r, &req) {
			return
		}
		var options any
		var data *webauthn.SessionData
		var err error
		if setup {
			if !s.verify(w, req.Password, "passkey.setup", "", ss) {
				return
			}
			user.handle = []byte(token())
			options, data, err = rp.BeginRegistration(user, webauthn.WithAuthenticatorSelection(protocol.AuthenticatorSelection{UserVerification: protocol.VerificationRequired}), webauthn.WithResidentKeyRequirement(protocol.ResidentKeyRequirementRequired))
		} else {
			options, data, err = rp.BeginLogin(user, webauthn.WithUserVerification(protocol.VerificationRequired))
		}
		if err != nil {
			fail(w, 500, "passkey_options", "无法发起通行密钥验证")
			return
		}
		data.Expires = time.Now().Add(2 * time.Minute)
		s.mu.Lock()
		if !s.validLocked(ss) {
			s.mu.Unlock()
			expired(w)
			return
		}
		ss = s.sessions[ss.id]
		ss.passkey = &passkeyChallenge{setup, *data}
		s.sessions[ss.id] = ss
		s.mu.Unlock()
		respond(w, 200, options)
		return
	}
	var req struct {
		Credential json.RawMessage `json:"credential"`
	}
	if !decodeLimited(w, r, &req, 64<<10) {
		return
	}
	// Consume the challenge before validation, even if the assertion is invalid.
	s.mu.Lock()
	if !s.validLocked(ss) {
		s.mu.Unlock()
		expired(w)
		return
	}
	ss = s.sessions[ss.id]
	pending := ss.passkey
	ss.passkey = nil
	s.sessions[ss.id] = ss
	s.mu.Unlock()
	if pending == nil || pending.setup != setup || !pending.data.Expires.After(time.Now()) {
		report(w, conflict("通行密钥验证已失效，请重试"))
		return
	}
	var cred *webauthn.Credential
	if setup {
		user.handle = pending.data.UserID
		if parsed, err := protocol.ParseCredentialCreationResponseBytes(req.Credential); err == nil {
			cred, err = rp.CreateCredential(user, pending.data, parsed)
			if err != nil {
				cred = nil
			}
		}
	} else if bytes.Equal(user.handle, pending.data.UserID) {
		if parsed, err := protocol.ParseCredentialRequestResponseBytes(req.Credential); err == nil {
			cred, err = rp.ValidateLogin(user, pending.data, parsed)
			if err != nil {
				cred = nil
			}
		}
	}
	if cred == nil || cred.Authenticator.CloneWarning || !cred.Flags.UserVerified {
		action := "passkey.login"
		if setup {
			action = "passkey.setup"
		}
		s.audit(action, "", "failure")
		fail(w, 403, "invalid_passkey", "通行密钥验证未通过，请重试或切换验证方式")
		return
	}
	raw, err := json.Marshal(cred)
	if err != nil {
		dbError(w, err)
		return
	}
	s.savePasskey(w, r, ss, user.handle, raw, previous)
}

func (s *server) savePasskey(w http.ResponseWriter, r *http.Request, ss session, handle, raw, previous []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.validLocked(ss) {
		expired(w)
		return
	}
	err := s.write(r, func(tx *sql.Tx) error {
		var res sql.Result
		var err error
		var action string
		switch {
		case !ss.Auth:
			action = "passkey.login"
			res, err = tx.Exec(`UPDATE admin_passkey SET credential=? WHERE id=1 AND origin=? AND handle=? AND credential=?`, raw, s.consoleOrigin(ss.lan), handle, previous)
		case raw == nil:
			action = "passkey.disable"
			res, err = tx.Exec(`DELETE FROM admin_passkey WHERE id=1`)
		default:
			action = "passkey.enable"
			res, err = tx.Exec(`INSERT OR IGNORE INTO admin_passkey VALUES(1,?,?,?)`, s.consoleOrigin(ss.lan), handle, raw)
		}
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return conflict("通行密钥已变更，请重试")
		}
		return record(tx, action, "", "success")
	})
	if err != nil {
		report(w, err)
		return
	}
	if !ss.Auth {
		s.revokeLocked(ss.id, "")
		respond(w, 200, s.newSessionLocked(w, true, ss.lan))
		return
	}
	for id, other := range s.sessions {
		if id != ss.id && other.Auth {
			s.revokeLocked(id, "")
			continue
		}
		other.passkey = nil
		s.sessions[id] = other
	}
	w.WriteHeader(204)
}

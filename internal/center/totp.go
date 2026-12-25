package center

import (
	"database/sql"
	"errors"
	"net/http"
	"time"

	"github.com/pquerna/otp"
	"github.com/pquerna/otp/totp"
)

func codeStep(code, secret string, now time.Time) int64 {
	for _, offset := range []int64{0, -1, 1} {
		step := now.Unix()/30 + offset
		ok, err := totp.ValidateCustom(code, secret, time.Unix(step*30, 0), totp.ValidateOpts{Period: 30, Digits: otp.DigitsSix, Algorithm: otp.AlgorithmSHA1})
		if err == nil && ok {
			return step
		}
	}
	return -1
}
func (s *server) consumeCode(code string, now time.Time) (bool, error) {
	var sealed []byte
	err := s.db.QueryRow(`SELECT secret FROM admin_totp WHERE id=1`).Scan(&sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	box, err := s.localCipher("admin-totp.key", false)
	if err != nil {
		return false, err
	}
	seed, err := box.Open(nil, nil, sealed, nil)
	if err != nil {
		return false, err
	}
	step := codeStep(code, string(seed), now)
	if step < 0 {
		return false, nil
	}
	res, err := s.db.Exec(`UPDATE admin_totp SET last_step=? WHERE id=1 AND secret=? AND last_step<?`, step, sealed, step)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}
func (s *server) totpSettings(w http.ResponseWriter, r *http.Request) {
	ss := current(r)
	if r.Method == "GET" {
		var enabled bool
		if err := s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM admin_totp)`).Scan(&enabled); err != nil {
			dbError(w, err)
			return
		}
		respond(w, 200, map[string]bool{"enabled": enabled})
		return
	}
	var req struct {
		Password string `json:"password"`
		Code     string `json:"code"`
	}
	if !decode(w, r, &req) {
		return
	}
	switch r.Method {
	case "POST", "DELETE":
		action := "totp.setup"
		if r.Method == "DELETE" {
			action = "totp.disable"
		}
		if !s.verify(w, req.Password, action, "", ss) {
			return
		}
	case "PUT":
	default:
		fail(w, 405, "method", "不支持的操作")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.validLocked(ss) {
		expired(w)
		return
	}
	ss = s.sessions[ss.id]
	if r.Method == "POST" {
		var enabled bool
		if err := s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM admin_totp)`).Scan(&enabled); err != nil {
			dbError(w, err)
			return
		}
		if enabled {
			report(w, conflict("已绑定，请先解除原验证器"))
			return
		}
		key, err := totp.Generate(totp.GenerateOpts{Issuer: "WorkBuddy Mesh", AccountName: "admin"})
		if err != nil {
			dbError(w, err)
			return
		}
		ss.setupSecret = key.Secret()
		ss.setupFailures = 0
		ss.setupExpiry = time.Now().Add(5 * time.Minute)
		s.sessions[ss.id] = ss
		respond(w, 200, map[string]string{"uri": key.URL()})
		return
	}
	action := "totp.disable"
	var sealed []byte
	var step int64
	if r.Method == "PUT" {
		if ss.setupSecret == "" || !ss.setupExpiry.After(time.Now()) {
			report(w, conflict("绑定已过期，请重新获取二维码"))
			return
		}
		step = codeStep(req.Code, ss.setupSecret, time.Now())
		if step < 0 {
			ss.setupFailures++
			if ss.setupFailures >= 5 {
				ss.setupSecret = ""
			}
			s.sessions[ss.id] = ss
			if ss.setupSecret == "" {
				report(w, conflict("动态码错误次数过多，请取消并重新获取二维码"))
				return
			}
			fail(w, 400, "invalid_totp", "动态码不正确，请核对验证器时间")
			return
		}
		box, err := s.localCipher("admin-totp.key", true)
		if err != nil {
			dbError(w, err)
			return
		}
		sealed = box.Seal(nil, nil, []byte(ss.setupSecret), nil)
		action = "totp.enable"
	}
	err := s.write(r, func(tx *sql.Tx) error {
		var res sql.Result
		var err error
		if sealed == nil {
			res, err = tx.Exec(`DELETE FROM admin_totp WHERE id=1`)
		} else {
			res, err = tx.Exec(`INSERT OR IGNORE INTO admin_totp VALUES(1,?,?)`, sealed, step)
		}
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return conflict("绑定状态已变化，请刷新页面")
		}
		return record(tx, action, "", "success")
	})
	if err != nil {
		report(w, err)
		return
	}
	ss.setupSecret = ""
	s.sessions[ss.id] = ss
	for id, other := range s.sessions {
		if id != ss.id && other.Auth {
			s.revokeLocked(id, "")
		}
	}
	w.WriteHeader(204)
}

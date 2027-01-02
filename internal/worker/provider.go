package worker

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"time"
)

// credential 仅在节点内部传递，并用本机密钥加密落盘。Subject 须为国内版上游返回的不可变主体标识。
type credential struct {
	Subject      string
	Nickname     string `json:",omitempty"`
	AccessToken  string
	RefreshToken string
	ExpiresAt    *time.Time
	Opaque       []byte // 官方适配器的其他私有信息
}

func (e *engine) identityTag(c credential) (string, error) {
	if c.Subject == "" {
		return "", errors.New("上游没有返回确定的账号身份")
	}
	e.mu.Lock()
	key := e.identityKey
	e.mu.Unlock()
	if len(key) != 32 {
		return "", errors.New("未配置集群身份去重密钥")
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte("mesh/cn/principal/v1\x00" + c.Subject))
	return hex.EncodeToString(mac.Sum(nil)), nil
}

type failure struct {
	code   string
	status int
	wait   int
}

func terminalAuth(code string) bool {
	switch code {
	case "accountRestricted", "authorizationExpired", "sessionDead", "credentialRevoked", "renewRejected":
		return true
	}
	return false
}
func (a *localAccount) held() bool {
	switch a.State {
	case "session_dead", "restricted", "expired", "refresh_unknown", "revoked", "renew_rejected", "auth_review":
		return true
	}
	return false
}
func (a *localAccount) fail(f failure) { a.failAt(f, "chat") }

// Preserve newer chat failures, including the scope of a pending auth review.
func (a *localAccount) acceptMaintenance(initialState string, f failure) bool {
	return a.State == initialState || terminalAuth(f.code) ||
		(f.code == "authorizationRequired" && !a.held() && a.State != "auth_pending")
}

func (a *localAccount) failAt(f failure, scope string) {
	if a.held() {
		return
	}
	switch f.code {
	case "credentialRevoked":
		a.State = "revoked"
	case "renewRejected":
		a.State = "renew_rejected"
	case "gatewayAuth":
		a.State = "gateway_error"
		a.RetryAt = time.Now().Add(15 * time.Minute)
	case "upstreamError":
		a.State = "upstream_error"
		a.RetryAt = time.Now().Add(time.Minute)
	case "authorizationRequired":
		a.State = "auth_pending"
		a.CheckScope = scope
		a.ReviewResult = ""
		a.RetryAt = time.Now().Add(15 * time.Minute)
	case "sessionDead":
		a.State = "session_dead"
	case "networkError", "firstFrameTimeout":
		a.State = "network_error"
		a.RetryAt = time.Now().Add(30 * time.Second)
	case "accountRestricted":
		a.State = "restricted"
	case "refreshUnknown":
		a.State = "refresh_unknown"
	case "authorizationExpired":
		a.State = "expired"
	case "quotaExhausted":
		a.State = "exhausted"
		a.Packages = nil
		a.Observed = nil
		a.RetryAt = time.Now().Add(time.Minute)
	case "upstreamQueued":
		a.State = "queued"
		a.RetryAt = time.Now().Add(time.Duration(f.wait) * time.Second)
	default:
		a.State = "unavailable"
		a.RetryAt = time.Now().Add(30 * time.Second)
	}
}

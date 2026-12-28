package protocol

import (
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	idPattern       = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)
	nodePattern     = regexp.MustCompile(`^[a-z][a-z0-9-]{0,39}$`)
	tagPattern      = regexp.MustCompile(`^[a-zA-Z0-9_.+-]{1,64}$`)
	identityPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)
	creditsPattern  = regexp.MustCompile(`^(0|[1-9][0-9]{0,30})(\.[0-9]{1,18})?$`)
)

func ValidID(id string) bool          { return idPattern.MatchString(id) }
func ValidCredits(amount string) bool { return creditsPattern.MatchString(amount) }
func valid(ok bool) error {
	if !ok {
		return ErrInvalid
	}
	return nil
}
func member(v string, allowed ...string) bool { return slices.Contains(allowed, v) }
func optionalOwner(ref string, owner int64) bool {
	return ref == "" && owner == 0 || ValidID(ref) && owner > 0
}
func validPhase(v string) bool { return member(v, "before_send", "sent", "streaming", "finished") }

func (h WorkerHealth) Validate() error {
	return valid(nodePattern.MatchString(h.NodeID) && tagPattern.MatchString(h.Version) && tagPattern.MatchString(h.Arch) && h.UptimeSeconds >= 0)
}
func (r NodeSessionRequest) Validate() error {
	return valid(ValidID(r.NodeID) && ValidID(r.BootID) && r.ExpectedEpoch >= 0)
}
func (r NodeSessionResponse) Validate() error { return valid(ValidID(r.NodeID) && r.Epoch > 0) }
func (r OwnershipRequest) Validate() error {
	return valid(ValidID(r.NodeID) && r.Epoch > 0 && identityPattern.MatchString(r.IdentityTag) && optionalOwner(r.AccountRef, r.OwnerEpoch) &&
		(ValidID(r.AuthorizationID) || r.AuthorizationID == "" && r.AccountRef != ""))
}
func (r OwnershipResponse) Validate() error {
	return valid(ValidID(r.NodeID) && r.Epoch > 0 && ValidID(r.AccountRef) && r.OwnerEpoch > 0 && !r.LeaseUntil.IsZero())
}
func (s Snapshot) Validate() error {
	if !ValidID(s.NodeID) || s.Epoch < 1 || s.Sequence < 1 || s.GeneratedAt.IsZero() || !member(s.State, "ready", "degraded", "draining") || !ValidModels(s.Models) || s.Capacity < 0 || s.InFlight < 0 || s.Accounts == nil {
		return ErrInvalid
	}
	refs := make(map[string]bool, len(s.Accounts))
	for _, a := range s.Accounts {
		if refs[a.AccountRef] || a.Validate() != nil || a.QuotaObservedAt != nil && a.QuotaObservedAt.After(s.GeneratedAt) {
			return ErrInvalid
		}
		refs[a.AccountRef] = true
	}
	return nil
}
func (r CatalogRequest) Validate() error {
	return valid(ValidID(r.AccountRef) && r.OwnerEpoch > 0 && r.Epoch > 0)
}
func (r CatalogResult) Validate() error { return valid(len(r.Models) > 0 && ValidModels(r.Models)) }
func ValidNickname(s string) bool {
	return utf8.ValidString(s) && utf8.RuneCountInString(s) <= 64 && strings.TrimSpace(s) == s &&
		strings.IndexFunc(s, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) }) < 0
}

func (a Account) Validate() error {
	if a.ReviewResult != "" && (a.State != "auth_review" || !member(a.ReviewResult, "quota_ok", "denied", "inconclusive") || (a.ReviewResult == "quota_ok" && a.QuotaObservedAt == nil)) {
		return ErrInvalid
	}
	if !ValidNickname(a.Nickname) {
		return ErrInvalid
	}
	if !ValidID(a.AccountRef) || a.OwnerEpoch < 1 || !member(a.State, "ready", "busy", "queued", "session_dead", "auth_pending", "auth_review", "revoked", "renew_rejected", "gateway_error", "upstream_error", "network_error", "expired", "refresh_unknown", "exhausted", "restricted", "disabled", "unavailable") || !ValidModels(a.Models) || a.Capacity < 0 || a.InFlight < 0 {
		return ErrInvalid
	}
	for model, until := range a.Limited {
		if !ValidModel(model) || until.IsZero() {
			return ErrInvalid
		}
	}
	for model, info := range a.LimitInfo {
		if info.StartedAt.IsZero() || !info.StartedAt.Before(a.Limited[model]) || !member(info.Reason, "modelLimited", "modelBusy", "modelUnavailable") {
			return ErrInvalid
		}
	}
	if (a.QuotaObservedAt == nil) != (a.Packages == nil) || a.QuotaObservedAt != nil && a.QuotaObservedAt.IsZero() {
		return ErrInvalid
	}
	refs := make(map[string]bool, len(a.Packages))
	for _, p := range a.Packages {
		if refs[p.PackageRef] || p.Validate() != nil {
			return ErrInvalid
		}
		refs[p.PackageRef] = true
	}
	return nil
}
func (p Package) Validate() error {
	return valid(ValidID(p.PackageRef) && (p.RemainingCredits == nil || ValidCredits(*p.RemainingCredits)) && (p.ExpiresAt == nil || !p.ExpiresAt.IsZero()))
}
func (r AuthorizationRequest) Validate() error {
	return valid(ValidID(r.NodeID) && ValidID(r.AuthorizationID) && r.Epoch > 0 && optionalOwner(r.AccountRef, r.OwnerEpoch))
}

// LoginState validates the exact domestic QR destination before any UI sees it.
func LoginState(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 2200 || u.Scheme != "https" || u.User != nil || !member(u.Host, "www.workbuddy.cn", "copilot.tencent.com") || u.EscapedPath() != "/login" || u.Fragment != "" {
		return ""
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil || len(q["state"]) != 1 {
		return ""
	}
	for key := range q {
		switch strings.ToLower(key) {
		case "access_token", "refresh_token", "accesstoken", "refreshtoken", "token", "password":
			return ""
		}
	}
	return q.Get("state")
}
func (p AuthorizationProgress) Validate() error {
	if !ValidID(p.AuthorizationID) || !ValidID(p.NodeID) || p.ExpiresAt.IsZero() || p.ErrorCode != "" && !tagPattern.MatchString(p.ErrorCode) {
		return ErrInvalid
	}
	if p.Status == "pending" {
		return valid(LoginState(p.VerificationURI) != "" && p.AccountRef == "")
	}
	if p.VerificationURI != "" {
		return ErrInvalid
	}
	if p.Status == "authorized" {
		return valid(ValidID(p.AccountRef))
	}
	return valid(member(p.Status, "denied", "expired", "failed") && p.AccountRef == "")
}

func binding(execution, request, node, ref string, epoch, owner int64) bool {
	return ValidID(execution) && ValidID(request) && ValidID(node) && ValidID(ref) && epoch > 0 && owner > 0
}
func (r ExecutionRequest) Validate() error {
	if !binding(r.ExecutionID, r.RequestID, r.NodeID, r.AccountRef, r.Epoch, r.OwnerEpoch) || r.Deadline.IsZero() {
		return ErrInvalid
	}
	_, err := ValidateRequest(r.Operation, r.Payload)
	return err
}
func (r ExecutionProgress) Validate() error {
	return valid(binding(r.ExecutionID, r.RequestID, r.NodeID, r.AccountRef, r.Epoch, r.OwnerEpoch) && validPhase(r.Phase) && r.Phase != "finished")
}

// Validate 只校验回执本身。实际账号不一致必须交给中控隔离，不能擅自替换或丢弃证据。
func (r ExecutionReceipt) Validate() error {
	if !binding(r.ExecutionID, r.RequestID, r.NodeID, r.AccountRef, r.Epoch, r.OwnerEpoch) || r.FinishedAt.IsZero() || !validPhase(r.Phase) || r.RetryAfterSeconds < 0 {
		return ErrInvalid
	}
	if r.ActualAccountRef != nil && !ValidID(*r.ActualAccountRef) || r.ErrorCode != nil && !tagPattern.MatchString(*r.ErrorCode) || r.Usage != nil && r.Usage.Validate() != nil {
		return ErrInvalid
	}
	if r.Phase == "before_send" && (r.ActualAccountRef != nil || r.Usage != nil) {
		return ErrInvalid
	}
	switch r.Outcome {
	case "succeeded":
		return valid(r.ActualAccountRef != nil && r.Phase == "finished" && r.ErrorCode == nil)
	case "rejected":
		return valid(r.Phase == "before_send" && r.ErrorCode != nil)
	case "failed", "cancelled", "unknown":
		return nil
	default:
		return ErrInvalid
	}
}
func (u Usage) Validate() error {
	return valid((u.CachedTokens == nil || *u.CachedTokens >= 0 && (u.InputTokens == nil || *u.CachedTokens <= *u.InputTokens)) && (u.InputTokens == nil || *u.InputTokens >= 0) && (u.OutputTokens == nil || *u.OutputTokens >= 0) && (u.Credits == nil || ValidCredits(*u.Credits)))
}
func (w WorkerError) Validate() error {
	return valid(tagPattern.MatchString(w.ErrorCode) && validPhase(w.Phase) && utf8.RuneCountInString(w.Message) <= 256 && w.RetryAfterSeconds >= 0)
}
func (p Policy) Validate() error {
	return valid(p.Version > 0 && member(p.Strategy, "earliest_expiry", "least_busy") && p.StickySeconds >= 0 && p.SnapshotTTLSeconds > 0 && p.QuotaTTLSeconds > 0)
}

// Package protocol 定义中控和 Worker 的共用传输格式，及推理请求、响应的边界校验。
package protocol

import (
	"encoding/json"
	"time"
)

const (
	ChatCompletions = "chat.completions"
	Responses       = "responses"
)

type NodeSessionRequest struct {
	NodeID        string `json:"nodeId"`
	BootID        string `json:"bootId"`
	ExpectedEpoch int64  `json:"expectedEpoch"`
}

type NodeSessionResponse struct {
	NodeID    string `json:"nodeId"`
	Epoch     int64  `json:"epoch"`
	IsEnabled bool   `json:"isEnabled"`
}

type OwnershipRequest struct {
	NodeID          string `json:"nodeId"`
	Epoch           int64  `json:"epoch"`
	IdentityTag     string `json:"identityTag"`
	AuthorizationID string `json:"authorizationId,omitempty"`
	AccountRef      string `json:"accountRef,omitempty"`
	OwnerEpoch      int64  `json:"ownerEpoch,omitempty"`
}

type OwnershipResponse struct {
	NodeID     string    `json:"nodeId"`
	Epoch      int64     `json:"epoch"`
	AccountRef string    `json:"accountRef"`
	OwnerEpoch int64     `json:"ownerEpoch"`
	LeaseUntil time.Time `json:"leaseUntil"`
}

type Snapshot struct {
	NodeID      string    `json:"nodeId"`
	Epoch       int64     `json:"epoch"`
	Sequence    int64     `json:"sequence"`
	GeneratedAt time.Time `json:"generatedAt"`
	State       string    `json:"state"`
	Models      []string  `json:"models"`
	Capacity    int       `json:"capacity"`
	InFlight    int       `json:"inFlight"`
	Accounts    []Account `json:"accounts"`
}

type CatalogRequest struct {
	Epoch      int64  `json:"epoch"`
	AccountRef string `json:"accountRef"`
	OwnerEpoch int64  `json:"ownerEpoch"`
}
type CatalogResult struct {
	Models  []string `json:"models"`
	Partial bool     `json:"partial"`
}

type LimitInfo struct {
	StartedAt time.Time `json:"startedAt"`
	Reason    string    `json:"reason"`
}

type Account struct {
	Nickname            string               `json:"nickname,omitempty"`
	ReviewResult        string               `json:"reviewResult,omitempty"`
	ReviewAt            *time.Time           `json:"reviewAt,omitempty"`
	Limited             map[string]time.Time `json:"modelLimits,omitempty"`
	LimitInfo           map[string]LimitInfo `json:"modelLimitInfo,omitempty"`
	CredentialExpiresAt *time.Time           `json:"credentialExpiresAt,omitempty"`
	AccountRef          string               `json:"accountRef"`
	OwnerEpoch          int64                `json:"ownerEpoch"`
	State               string               `json:"state"`
	Models              []string             `json:"models"`
	Capacity            int                  `json:"capacity"`
	InFlight            int                  `json:"inFlight"`
	QuotaObservedAt     *time.Time           `json:"quotaObservedAt"`
	Packages            []Package            `json:"packages"`
}

type Package struct {
	PackageRef       string     `json:"packageRef"`
	RemainingCredits *string    `json:"remainingCredits"`
	ExpiresAt        *time.Time `json:"expiresAt"`
}

type AuthorizationRequest struct {
	AuthorizationID string `json:"authorizationId"`
	NodeID          string `json:"nodeId"`
	Epoch           int64  `json:"epoch"`
	AccountRef      string `json:"accountRef,omitempty"`
	OwnerEpoch      int64  `json:"ownerEpoch,omitempty"`
}

type AuthorizationProgress struct {
	AuthorizationID string    `json:"authorizationId"`
	NodeID          string    `json:"nodeId"`
	Status          string    `json:"status"`
	ExpiresAt       time.Time `json:"expiresAt"`
	VerificationURI string    `json:"verificationUri,omitempty"`
	AccountRef      string    `json:"accountRef,omitempty"`
	ErrorCode       string    `json:"errorCode,omitempty"`
}

type ExecutionRequest struct {
	Options     *ExecutionOptions `json:"-"`
	ClientIP    string            `json:"-"`
	ExecutionID string            `json:"executionId"`
	RequestID   string            `json:"requestId"`
	NodeID      string            `json:"nodeId"`
	Epoch       int64             `json:"epoch"`
	AccountRef  string            `json:"accountRef"`
	OwnerEpoch  int64             `json:"ownerEpoch"`
	Deadline    time.Time         `json:"deadline"`
	Operation   string            `json:"operation"`
	Payload     json.RawMessage   `json:"payload"`
}

type ExecutionProgress struct {
	ExecutionID string `json:"executionId"`
	RequestID   string `json:"requestId"`
	NodeID      string `json:"nodeId"`
	Epoch       int64  `json:"epoch"`
	AccountRef  string `json:"accountRef"`
	OwnerEpoch  int64  `json:"ownerEpoch"`
	Phase       string `json:"phase"`
}

type ExecutionReceipt struct {
	ExecutionID       string    `json:"executionId"`
	RequestID         string    `json:"requestId"`
	NodeID            string    `json:"nodeId"`
	Epoch             int64     `json:"epoch"`
	AccountRef        string    `json:"accountRef"`
	ActualAccountRef  *string   `json:"actualAccountRef"`
	OwnerEpoch        int64     `json:"ownerEpoch"`
	Outcome           string    `json:"outcome"`
	Phase             string    `json:"phase"`
	Usage             *Usage    `json:"usage"`
	FinishedAt        time.Time `json:"finishedAt"`
	ErrorCode         *string   `json:"errorCode"`
	RetryAfterSeconds int       `json:"retryAfterSeconds,omitempty"`
}

type Usage struct {
	CachedTokens *int64  `json:"cachedTokens,omitempty"`
	InputTokens  *int64  `json:"inputTokens"`
	OutputTokens *int64  `json:"outputTokens"`
	Credits      *string `json:"credits"`
}

type WorkerError struct {
	ErrorCode         string `json:"errorCode"`
	Phase             string `json:"phase"`
	Message           string `json:"message"`
	RetryAfterSeconds int    `json:"retryAfterSeconds,omitempty"`
}

// Request 是审核通过后用于路由的元数据。发送给 Worker 的仍是经验证的原始 JSON。
type Request struct {
	Model  string `json:"model"`
	Stream bool   `json:"stream"`
}

type Policy struct {
	Version            int64  `json:"version"`
	Strategy           string `json:"strategy"`
	StickySeconds      int    `json:"stickySeconds"`
	SnapshotTTLSeconds int    `json:"snapshotTtlSeconds"`
	QuotaTTLSeconds    int    `json:"quotaTtlSeconds"`
}

type WorkerHealth struct {
	NodeID        string `json:"nodeId"`
	Version       string `json:"version"`
	Arch          string `json:"arch"`
	UptimeSeconds int64  `json:"uptimeSeconds"`
}

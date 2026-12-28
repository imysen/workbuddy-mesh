package worker

import (
	"context"
	"net/http"
	"time"
	"workbuddymesh/internal/protocol"
)

// 国内 WorkBuddy 扫码兼容适配器。实现放在 workbuddy.go，由 init() 设置 official。
// Begin 在中控创建扫码授权时调用；opaque 在本机加密保存，绝不返回中控。
// Poll 返回未完成(nil, failure{})或已获授权的 credential（Subject 为稳定的上游主体）。
// 未请求完成的 Poll 不应轮换令牌。Refresh 由 Worker 在有效租约内串行调用。
// Execute 返回已转换为客户端协议的 JSON/SSE Response；调用方关闭 body，非 200 不直接向客户端透传。
type officialAdapter interface {
	Begin(context.Context, protocol.AuthorizationRequest) (uri string, opaque []byte, err failure)
	Poll(context.Context, []byte) (*credential, failure)
	Profile(context.Context, credential) string
	Checkin(context.Context, credential, bool) (protocol.CheckinResult, failure)
	Models(context.Context, credential) (protocol.CatalogResult, failure)
	Quota(context.Context, credential) ([]protocol.Package, *time.Time, failure)
	Refresh(context.Context, credential) (credential, failure)
	Execute(context.Context, credential, protocol.ExecutionRequest) (*http.Response, failure)
}

var official officialAdapter

# Worker 扫码适配

唯一入口为中控发起扫码。`internal/worker/adapter.go` 的 `officialAdapter` 接口由 `workbuddy.go` 在 `init()` 中对 `official` 赋值。Worker 快照、租约、持久化、单次执行和回执由此包统一负责；未注册适配器时拒绝发起授权，绝不退回模拟数据。

- `Begin(ctx, protocol.AuthorizationRequest)` 返回可展示的 HTTPS 扫码链接、仅节点可读的暂态 `opaque []byte` 和 `failure`。上游私有凭据不得出现在展示字段内。
- `Poll(ctx, opaque)` 返回 `nil, failure{}` 表示等待扫码；二维码过期由上游明确返回。`expiresAt` 仅用于回收不再查询的任务，持续查询会续期，不用于页面倒计时。成功返回 `*credential{Subject, AccessToken, RefreshToken, ExpiresAt *time.Time, Opaque []byte}`。`Subject` 必须来自上游稳定主体标识。
- `Profile` 仅由手动同步触发。扫码和手动同步都只保留选中的 `Nickname` 显示值（可能是手机号），不参与身份比对。中控在节点会话中声明支持后才随快照发送。
- `Models` 合并当前账号两路国内模型，`Quota` 独立返回积分批次、真实观测时间和 `failure`；金额或时间未知保持空值。`Refresh` 返回相同主体的新凭据，保留显示名称。
- `Execute` 仅针对指定账号发一次请求，返回 `*http.Response`（客户端协议 JSON/SSE，由 Worker 关闭）或分类失败 `failure{code string, status int, wait int}`；成功为 `failure{}`。遇到限制或令牌不可用返回 `accountRestricted`、`authorizationExpired`；另区分 `quotaExhausted`、`upstreamQueued`、`networkError`。
- Worker 仅在本次私网 mTLS 会话生效后向中控领取集群身份去重密钥。密钥只留在进程内存；上游凭据及临时授权信息通过节点本机身份派生的密钥加密保存。

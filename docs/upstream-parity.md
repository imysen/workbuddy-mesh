# 国内版移植核对 · 2026-12-27

核对对象：Mesh `ad74d7b` 加本地修改，参照 [Manager v2.12.3 和 WorkBuddy2API Panel v1.28.18](../UPSTREAMS.md) 的固定提交。范围是国内扫码、账号池、控制台与对应 Worker 数据链路；未核对其他版本、国际版或发行包中另行打包的执行层。表中的功能对照不代表两个项目逐行相同。

## 这次确认并修复

| 现象 | 源码证据与处理 | 验收方式 |
| --- | --- | --- |
| 扫码后只有 `acct_…` | Manager `server/services/tencent.py` 与 2API `internal/panel/login.go` 都读 `nickname`。原 Mesh 只读 UID，随后中控随机生成引用，页面没有上游名称可用。现在 Worker 选取一个显示值，经节点会话能力确认后随快照上报，续期保留。 | 同一名字的账号仍用各自引用；查看健康快照、表格、节点、总览、用量和请求日志。 |
| 旧账号缺名称、改名需要重扫 | 参考 2API `internal/upstream/profile.go` 的手动资料查询。Mesh 在账号详情单独同步，拒绝 UID 缺失或不一致的结果。每个账号间隔至少 30 秒，不关联日常额度维护。 | 只同步一个账号，核对管理员备注、其他账号、额度、授权状态不变；失败后仍显示原名。 |
| 成功后还需点完成 | Manager `web/components/common/accounts/AddAccountDialog.tsx` 成功通知后延迟关闭。按本次要求，Mesh 确认成功即关窗、通知并刷新；重新授权也校验原账号。 | 旧码迟到、拒绝、过期、错号都不能关闭当前窗口。 |
| 登录失败提示含混 | 2API `internal/loginsite/loginsite.go` 把 12005、11212、11216 分别归为席位已满、许可过期、试用结束。Mesh 补了扫码轮询的席位提示和重授身份提示。 | 11217、12151 继续等待。聊天请求的分类不随登录阶段修改。 |
| 账号页两种到期时间容易混淆 | “7 天内积分到期”按有临期积分的账号计数；健康卡的剩余时间来自访问凭证。 | 同一账号可同时有 28 天凭证和当天到期的积分。 |

**显示规则。** 两个参照版本都主要使用上游昵称，不保证返回微信资料或完整手机号。Mesh 对明确的手机登录优先采用上游手机号；其余优先昵称，缺失时才取可用电话。只保留一个展示值，不单独上报绑定手机，不还原掩码。上游未给可用值时依次显示管理员备注、内部引用。账本仍按引用存储和聚合，当前名字在展示时关联；移除账号后，历史记录可能仅剩引用。

## 其他差异

| 模块 | 核对结果 | 判断 |
| --- | --- | --- |
| 桌面底栏 / 窄屏 | 对照 Manager `floating-dock.tsx` 与 Mesh `ManagementBar.tsx`，桌面放大范围、尺寸与弹簧参数相同；窄屏改为左侧抽屉。 | 根据既定需求保留；未做逐像素比对。 |
| 账号池 | 有健康快照、状态过滤、搜索、余额与到期排序、按日分组、重授和备注。没有 Manager 的拖拽排序、重登队列、单账号冷却和权重面板。 | 未移植。若补重登队列，应逐个在原节点重授；显示顺序与调度顺序应分离。 |
| 账号资料与余额 | Manager 有强制刷新积分，2API 手动刷新可同步多账号昵称；Mesh 的刷新快照只读取中控。 | 本次仅增加单账号名称同步，不新增定时或全量上游请求。 |
| 模型 | Manager `server/services/modelcatalog.py` 还展示上下文、推理档位、图像能力等。Mesh 以模型 ID 为主，有复制、关联账号和签发密钥，没有能力详情、逐账号探测和交互测试台。 | 能力展示未移植；“一次只选一个账号合并两路目录”是明确要求，不能改回多账号轮询。 |
| 用量与日志 | 对照 Manager `web/app/(main)/stats/page.tsx`，Mesh 有日期范围、趋势、费用、模型、密钥、节点、账号 × 模型和账号每日明细；按 Mesh 回执和派单时价目统计。日志支持分钟、模型、密钥、账号、节点等过滤。 | 数据来源和组件有差异；未移植会话正文追踪。 |
| 按钮和菜单 | Manager 的 tasks、red-packets、playground 有独立路由。Mesh 的 `web/src/lib/pages.tsx` 和管理 API 未注册对应完整功能。 | 缺项，不是加载完成后仅被 CSS 隐藏。没有引入自动签到、红包或补偿领取。 |
| 登录范围、接入与运维 | 国内扫码、单一授权归属、分离中控和节点；SSH 连宿主机，Worker 无需提权。节点 IP 查询由 Mesh 自行实现。 | 明确需求，不复制其他登录入口或集中保管授权文件。 |
| 设置 | 上游配置、模型映射与估价已接入；独立关于页、定时更新窗口、管理用户分级、CORS 面板等未移植。 | 见[逐项设置核对](manager-settings.md)。仅要求对比的项目未默认开启。 |

## 回归检查

- Go 测试：登录、续期、名称校验、手动同步、跨账号拒绝、旧中控兼容、IP 地址族回退和既有调度测试。
- 前端：`pnpm --dir web test`、`pnpm --dir web build`，核对自动关闭、过期、迟到回包、备注和名称检索。
- 隔离的 Linux 双节点模拟：`scripts/mesh-integration.py` 使用本地模拟上游、临时证书与数据库。验证名称传递、仅访问指定账号、重启后保留及既有回执链路。未使用生产账号和真实手机扫码。

## 执行层 12 项回归 · 中控 1.2.5 / Worker 1.2.4 之后（本地，待发布）

对照 [固定版本及变更来源](../UPSTREAMS.md)。下表沿用核查编号。运行 `go test ./...`，或按表中测试名用 `go test ./internal/... -run 测试名` 单独复验。样例使用合成请求、模拟响应及临时数据库，不消耗真实账号积分。

| # | 修复与保留的边界 | 代表测试 |
| --- | --- | --- |
| 1 | 先读 `usage.credit`，兼容 `credits`，保留十进制精度。缺失不算零，旧账不推算。 | `TestCreditFromChatToLedger`、`TestDebitPrecisionAndSplitUsage` |
| 2 | 按函数及命名空间过滤 `allowed_tools`，必选但无匹配时不放宽。 | `TestAllowedToolsIdentity`、`TestAllowedAndDeferredTools` |
| 3 | 请求参数、上下文、图片与工具定义错误返回 400，不累计账号失败。 | `TestChatErrorScopes`、`TestChatFailureEnvelopeAndFirstEvent` |
| 4 | 聊天 429 按账号和模型暂停，依次采用重置时间、Retry-After、配置基数。渠道队列不罚账号；14018 归积分耗尽，14003 仅停该模型 10 秒。11102 模型缺失不写冷却，11158 权限不足按 6/12/24 小时避让。 | `TestModelCooldownReasons`、`TestMidStreamErrorReceipt` |
| 5 | 支持结构化输出、客户端工具搜索、自定义工具及图文。按 Manager 将并行工具返回的图片放在整组结果后；不在工具之间插入用户消息。 | `TestZCodeToolImages`、`TestMixedToolImageFormats`、`TestClientToolRoundTrip` |
| 6 | 正常达到长度上限返回 `response.incomplete`，流缺终止事件仍算中断。 | `TestResponsesTerminalParity` |
| 7 | 中控裁剪历史后由 Worker 按 2API 修复配对、重排、清理孤儿结果及空文本。 | `TestPromptRulesThroughWorkerConversion`、`TestRepairToolHistoryAndEmptyText` |
| 8 | 普通积分包取上游剩余额度，周期包单独计算；调度按北京时间最早到期日合计。 | `TestRegularPackageReportedBalance`、`TestExpiringBatchRanking` |
| 9 | 一路目录失败不覆盖已有完整列表，页面保留原时间并注明来源；明确返回空列表和接口异常分开处理。 | `TestCatalogSeparatedFromBilling`、`TestCatalogPriorityAndFallback` |
| 10 | 优先保留显式缓存键，缺省按账号和会话生成；缓存命中字段优先取正数。 | `TestCacheKeyAtProvider`、`TestUsageAliasPriority` |
| 11 | Responses 保留推理摘要；关闭正文兜底时，仅推理且没有调用的正常结束明确返回失败。 | `TestResponsesTerminalParity` |
| 12 | 普通聊天 401 先暂停，15 分钟后只复核一次余额，分别展示余额正常、再次拒绝或无法确认。余额正常不证明聊天授权有效，不重放请求。 | `TestBoundedReviewAndErasure` |

升级时先暂停派单、排空在途请求，更新 Worker 与中控再恢复。未验证真实模型的视觉能力；兼容图片输入不代表实现托管图片生成。

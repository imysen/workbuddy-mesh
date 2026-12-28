# 两个上游的更新与发版

WorkBuddy Mesh 国内版是独立项目。按提交区分已审阅来源与选取的功能。以后收到任一上游的新版本、提交或 Release 链接时，从这里确定比较范围。无需在 NAS 或边缘设备安装原项目来检查差异。

## 参照起点

当前行为见[国内版移植核对表](docs/upstream-parity.md)。下方历史记录保留当时的取舍；现行模型查询每轮最多使用一个账号，失败回退缓存或快照，不轮询其他账号。

| 来源 | 已查阅的参照版本 | 首要关注点 | Mesh 实际采纳记录 |
|---|---|---|---|
| [jin66god/workbuddy2api-panel](https://github.com/jin66god/workbuddy2api-panel/tree/6cff1be3c31349cb48741dd038d81655e84f8a7c) | v1.28.18，`6cff1be3c31349cb48741dd038d81655e84f8a7c` | 国内版单账号授权、模型、积分分包、流式响应和错误分类 | 单账号国内扫码、个人额度及流式兼容适配；见下表 |
| [ithtelab/workbuddy-manager](https://github.com/ithtelab/workbuddy-manager/tree/3f47e8d2bf54ab2efcf91f85d7d8175d2c88412a) | v2.12.3，`3f47e8d2bf54ab2efcf91f85d7d8175d2c88412a` | 管理界面、用量口径、日志、权限及发布包中自带的执行层差异 | 直接移植 Web 组件与样式，适配 Mesh 管理接口；未引入其后端和内嵌执行层 |

Manager 的 [部署说明](https://github.com/ithtelab/workbuddy-manager/blob/v2.12.3/deploy/README.md) 明确区分管理仓库和发行包里的 `upstream/`。管理仓库 SHA 不能代表发行包中执行层文件的内容。首次实际取材时另记对应资产名、SHA-256 和所选文件的路径/摘要；后续对比两个版本的发行资产。只拿到日志或缺失包时标为“待核实”，不宣称已核验源码或已同步。

## 管理站移植范围

- 中控管理站以 `ithtelab/workbuddy-manager` v2.12.3 为界面参照，包括页面布局、悬浮底栏、命令搜索、主题、字体、统计卡和表格。仅竖屏或窄屏的导航交互参照 `jin66god/workbuddy2api-panel` v1.28.18 的左侧抽屉。共用组件和样式在 `web/src/components/`、`web/src/styles/`，两套导航共用 `web/src/lib/pages.tsx`。
- 页面改为 `web/src/views/` 与 `web/src/components/` 下的 React + TypeScript 组件，使用 Vite、Hash 导航与 `web/src/api/center.ts` 接入 Mesh 中控接口，涵盖总览（默认首页）、账号池、节点管理（含 SSH 终端）、用量、模型列表、密钥管理、请求日志、操作审计与调度配置。仅保留国内扫码；不移植上游更新检查条、更新公告弹窗、会话正文查看。前端构建不进入 Worker 包。
- 国内版每日签到属于移植范围。按 Manager 核对管理入口、定时任务和扫码后的行为，按 2API 核对节点执行和结果判定；积分查询不能当作签到。其他任务逐项记录实现状态，缺项不等于需求排除。

## 每次收到更新后怎么处理

1. **确定比较区间。** 锁定目标标签背后的提交和对应发行资产，逐个上游与上次已审阅版本比较，跨版本时包含中间修复。首次实施还要检查参照版本本身。上次待处理项单列，不因比较起点前移而遗失。
2. **看发布说明，也看实际改动。** 检查相关源文件、配置默认值、测试和依赖。Manager 同时检查管理端与随包的 `upstream/`；同一修复在两个分支出现时按行为核对，避免重复移植。只选一个 Worker 执行内核。
3. **按国内版的实际用途判断。** 已用功能的正确性修复、协议适配及安全修复优先采用；缺少前提的功能列为待评估。国际版专属逻辑、旧面板壳、共享凭据目录、节点自行换号均跳过。涉及通用代码的修复，即使版本标题提到国际版，也检查国内路径是否受影响。
4. **最小范围实现。** 执行层移植到 `internal/worker/` 及 `internal/protocol/`，保留源文件、许可、版权和修改说明。UI 在 `web/` 按需求实现；全局策略和数据口径归 `internal/center/`。上游实现与 Mesh 接口冲突时保留需求，按本项目职责重新实现。
5. **让结果可复核。** 先用本地样例复现原问题，再验证修复、单账号执行、错误分类及敏感数据边界。只打受影响的包，记录新旧组合和回退方法。代码合入、发布包生成、生产升级分别标记，彼此不能替代。

## v1.2.5 后的兼容修复（待发布）

- 2API v1.28.18：复用工具配对、空文本、工具参数与缓存键处理。Worker 识别单数 credit 和旧版 credits；余额按普通包、周期包分别处理，中控按北京时间最早到期日汇总。聊天参数错误不暂停账号，模型、渠道和余额错误分开记。已发请求不自动重放。
- Manager v2.12.3：按声明筛选允许的工具，映射自定义工具与客户端工具搜索；工具结果的图片在整组结果后合并为一条用户消息。图片能力取决于实际模型。未提供托管搜索或绘图执行器。
- 两端要一起更新：旧中控会拒绝含图片的请求和正常截断事件，旧 Worker 也不理解新请求。先暂停派单并排空在途请求，再更新 Worker 和中控，验证后恢复。复核结果单独协商，新 Worker 不向旧中控发送新快照属性。
- 用 `go test ./...` 验收。中控测试覆盖合成 ZCode 请求和流式/非流式入账；协议测试覆盖工具往返、图片、正常截断与断流；Worker 测试覆盖错误作用范围、部分目录与一次性复核。余额复核成功不等于聊天权限恢复。

## 历史版本判例（用于说明判断方法）

| 上游变化 | 本项目如何处理 | 可能需要发布的包 |
|---|---|---|
| [WorkBuddy2API v1.28.2：国内积分接口调整](https://github.com/jin66god/workbuddy2api-panel/blob/v1.28.18/CHANGELOG.md) | 核对国内额度查询。对话成功而额度查询失败时，保留“余额待更新”，不能把一次授权错误当成积分为零。 | 原有快照能表达时，只发 Worker |
| [WorkBuddy2API v1.28.1：响应头之后断流](https://github.com/jin66god/workbuddy2api-panel/blob/v1.28.18/CHANGELOG.md) | 区分上游截断和用户取消；已发 200 不等于成功。确认 Center 不把未知结果计作成功、续绑会话或重放。 | Center 已正确处理现有回执时，只发 Worker |
| [Manager v2.12.1：账号排序记忆、图表比例、国际模型目录](https://github.com/ithtelab/workbuddy-manager/blob/v2.12.3/CHANGELOG.md) | 浏览器本地保存排序；有同口径收支数据时图表使用同一刻度；国际模型目录修复跳过。 | NAS 包，Worker 不动 |
| 后续如新增某类可核实的用量字段 | 先让 Center 识别新字段并支持缺省值，旧节点显示未知。Worker 获得兼容能力确认后才发送新增字段。 | 先 NAS，后按节点逐台更新 |

## 独立升级规则

- **分开编号**：`mesh-center` 记录镜像版本与摘要，`mesh-worker` 记录独立版本、CPU 架构与二进制包 SHA-256；静态 Web 随 Center 发版。当前节点报告版本和架构，适配来源按本表追踪，未单独上报适配修订号。
- **兼容优先**：`/internal/v1` 是现有协议主版本。管理接口与私网对象按契约校验，没有自动降级协商。只上报心跳的旧节点不会产生可调度账号；新字段先更新接收端。静态界面单独变更无需重启节点。
- **需要两侧同时变更时**：先测试新版 Center 配旧 Worker，再测试新版 Worker 配新版 Center。先更新中控，再让一台节点停止接收新请求、等在途结束并持久化待传回执，更新后检查状态和回执，再逐台继续。回退前检查数据库及凭据格式兼容，不能用旧令牌覆盖已轮换的授权。旧节点退回后再考虑回退中控。

## 每次更新留下的记录

一条变更一行。分别保留上次审阅位置、实际采纳项与未决项；同一版本可以部分采纳。未通过验证不能更新“已采纳”记录。

| 上游 / 比较区间 / 资产摘要 | 变化与国内版影响 | 决定及原因 | Mesh 文件 / 提交 | 验证证据 | 受影响的包、版本和回退条件 |
|---|---|---|---|---|---|
| Manager v2.12.3 `server/routers/responses.py`；2API v1.28.18 `internal/server/responses.go` | Codex 渠道的 Responses 请求在派单前被拒绝 | 按 Manager 保留缓存键、映射同名工具和历史调用；按 2API 兼容多种工具组结构、跳过托管声明与推理历史 | `internal/protocol/{request,convert,responses_tools}.go` | 合成 7 个函数、16 个组、搜索和绘图声明；验证流式、非流式及第二轮回填，未调用真实模型 | 未发布。先升级 Worker 再升级中控，回退时反序。 |
| 2API v1.28.18 `internal/upstream/{payload,thinking,client}.go`；Manager v2.12.3 `workbuddy-manager-v2.12.3.tar.gz`（SHA-256 `f485c9cc2895dbb445793cc0f9ece85f71dadf67cd743458d3c1c5559680bd27`），`server/routers/{gateway,responses}.py`、`upstream/internal/upstream/payload.go`（SHA-256 `8ca0aea29dd6cb77e3a92fbf52ab3f1feb7dd5d55b7cf3c0e2f5c62a315bad8f`） | Codex 经 CLIProxyAPI 转为 Chat 后，工具、用量及推理字段被 Mesh 拒绝 | 兼容工具选择、并行调用、流式用量、推理档位、历史助手消息及输出上限别名，保留内部控制字段隔离 | `internal/protocol/{request,convert,chat_options}.go`、`internal/worker/workbuddy.go` | 合成 Chat 与 Responses、模拟目录和 Worker 出站测试；未对真实账号推理 | 未发布。旧 Worker 仍会拒绝新字段，先升级 Worker 再升级中控，回退时反序。 |
| WorkBuddy2API Panel v1.28.18 · 摘要见 [来源说明](THIRD_PARTY_NOTICES.md) | 国内登录、模型、额度、错误和流式字段 | 按单账号协议重新实现；不引入旧调度器及其他登录入口 | `internal/worker/workbuddy.go`、`internal/protocol/` | Linux 双节点模拟、Go 测试；真实账号未验 | v0.2.0 两端；回退须保留最新身份与数据库 |
| Manager v2.12.3 · 管理界面 | 账号检索、排序记忆、分组和用量口径 | 移植管理站组件、布局、字体和主题，使用 Mesh API | `web/src/` | pnpm 构建、组件测试与 Edge 本地验收 | v0.2.1 中控；与 v0.2.0 接口兼容 |
| Manager v2.12.3 · `server/services/modelcatalog.py` 与 `tencent.py` | 国内目录按有效期选取，最多依次尝试三个账号，双源合并 | 采纳查询策略，另加明确限制停止和手动去重；不共享账号权限 | `internal/center/catalog.go`、`internal/worker/models.go`、`internal/worker/workbuddy.go` | Go 测试与双节点模拟：首个成功时两次目录请求、零次积分请求 | v0.3.0-rc.3 先中控后节点；旧节点保留独立快照 |

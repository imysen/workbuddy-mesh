# WorkBuddy Mesh · 第三方来源

国内版适配的协议与控制台界面参照为 [jin66god/workbuddy2api-panel v1.28.18](https://github.com/jin66god/workbuddy2api-panel/tree/6cff1be3c31349cb48741dd038d81655e84f8a7c)。源码归档 SHA-256：`18f41a241e98045af5a3b6effb1f2c4f8820ae2be99dbcc8d4d6fc26cfd9f3e8`。原始版权与 MIT 许可全文见源码 `third_party/workbuddy2api-panel/LICENSE`，发布包中为 `LICENSE-workbuddy2api-panel`。

- 执行层：参考 `internal/loginsite/`、`internal/panel/login.go` 和 `internal/upstream/` 中的国内扫码状态、账号确认、令牌刷新、模型与个人积分字段、业务错误及流式响应格式。Mesh 的 `internal/worker/workbuddy.go`、`internal/protocol/` 为单账号兼容实现；未捆绑上游可执行文件、账号池或调度器。
- 执行层移植：`internal/protocol/{tool_pairing,empty_text_part,upstream_payload}.go` 与 `internal/worker/cache_key.go` 源于上述 2API 的 `internal/upstream/{tool_pairing,empty_text_part,payload,cache_key}.go`（MIT），适配 Mesh 消息类型和数字精度。Responses 工具选择、调用转换与工具结果图片分组参照下述 Manager 的 `server/routers/responses.py`。
- 中控管理站：桌面布局、主题、共用组件、悬浮导航移植自 [WorkBuddy Manager v2.12.3](https://github.com/ithtelab/workbuddy-manager/tree/3f47e8d2bf54ab2efcf91f85d7d8175d2c88412a)，Copyright (c) 2026 WorkBuddy Manager contributors。其 UI 部分源于 linux-do/cdk，Copyright (c) 2025 linux.do。两者均为 MIT，完整声明见 `web/public/assets/licenses/WorkBuddy-Manager.txt`。窄屏抽屉与部分响应式规则参考上述 WorkBuddy2API Panel。Worker 不含前端资源。
- Inter 与 Noto Sans SC 字体分别保留 SIL Open Font License，见 `web/public/assets/licenses/` 下的 `Inter-OFL.txt` 和 `NotoSansSC-OFL.txt`。Web 发行包内的许可目录为 `assets/licenses/`。
- Mesh 自身采用 MIT，见源码 `LICENSE` 和发行包中的 `LICENSE-Mesh`。第三方组件仍受各自许可证约束。

`LICENSE-Go` 为 Go 许可。`licenses/go/` 收录相应 Linux 目标实际使用的外部 Go 模块许可；中控的 `licenses/web/` 收录生产依赖树的声明。各组件以其原始许可为准。版本追踪与升级方法见源码 `UPSTREAMS.md`。

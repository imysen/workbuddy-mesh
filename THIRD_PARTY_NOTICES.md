# WorkBuddy Mesh · 第三方来源

国内版适配的协议与控制台界面参照为 [jin66god/workbuddy2api-panel v1.28.18](https://github.com/jin66god/workbuddy2api-panel/tree/6cff1be3c31349cb48741dd038d81655e84f8a7c)。源码归档 SHA-256：`18f41a241e98045af5a3b6effb1f2c4f8820ae2be99dbcc8d4d6fc26cfd9f3e8`。原始版权与 MIT 许可全文见源码 `third_party/workbuddy2api-panel/LICENSE`，发布包中为 `LICENSE-workbuddy2api-panel`。

- 执行层：参考 `internal/loginsite/`、`internal/panel/login.go` 和 `internal/upstream/` 中的国内扫码状态、账号确认、令牌刷新、模型与个人积分字段、业务错误及流式响应格式。Mesh 的 `internal/worker/workbuddy.go`、`internal/protocol/` 为单账号兼容实现；未捆绑上游可执行文件、账号池或调度器。
- 中控管理站：移植 `internal/panel/index.html` 与 `internal/panel/mobile.css` 的冷石墨明暗主题、左侧导航壳层、统计观测条、表格健康色条、筛选栏与弹层设计语言，使用 React + Vite 接入 Mesh 中控接口（不含上游更新提醒条、公告弹窗及会话正文查看）。Worker 不含前端资源。

`LICENSE-Go` 为 Go 许可。`licenses/go/` 收录相应 Linux 目标实际使用的外部 Go 模块许可；中控的 `licenses/web/` 收录生产依赖树的声明。各组件以其原始许可为准。版本追踪与升级方法见源码 `UPSTREAMS.md`。

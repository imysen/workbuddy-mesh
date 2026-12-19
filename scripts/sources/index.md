# WorkBuddy Mesh · {{version}} 源码

| 项目 | 可编辑目录及说明 | 可分发的源码包 |
|---|---|---|
| NAS 中控，Go 服务与 React 管理站 | [中控 README](mesh-center-{{version}}/README.md) | [中控 ZIP](mesh-center-{{version}}.zip) |
| 边缘节点，Go Worker 与 systemd / Docker 双模式安装器 | [节点 README](mesh-worker-{{version}}/README.md) | [节点 ZIP](mesh-worker-{{version}}.zip) |

两个目录可以单独拷走。每个 ZIP 内只有同名目录。解压后在各自根目录运行 `python scripts/package.py --version {{version}}`。依赖与测试见各自 README。源码不含依赖缓存、运行数据、账号或预编译程序。

需要同时发版时先生成 Worker 的 `bucket/` 和 `release.json`，再按中控说明指定这份清单。不要把源码 ZIP 当成安装包上传。两份源码中的 `internal/identity/`、`internal/protocol/`、契约样例与 OpenAPI 文档来自同一版本。变更通信协议时要同步维护，并在两个项目分别测试。

在此目录用 `sha256sum -c SHA256SUMS` 校验两个 ZIP；Windows PowerShell 可用 `Get-FileHash *.zip -Algorithm SHA256` 对照 [SHA256SUMS](SHA256SUMS)。

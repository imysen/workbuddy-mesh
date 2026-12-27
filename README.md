# WorkBuddy Mesh 国内版

将国内版 WorkBuddy 的账号授权、请求调度和用量统计放在同一个自托管控制台中。中控运行在 NAS 或 Linux 服务器上，Worker 在各自节点上维护授权并处理请求。只需部署这两个组件。

[部署指南](deploy/README.md) · [CNB 下载与版本清单](https://cnb.cool/imysen/workbuddy-mesh/-/releases) · [运维说明](docs/mesh-operations.md) · [接口兼容性](docs/compatibility.md) · [反馈问题](https://github.com/imysen/workbuddy-mesh/issues) · [MIT 许可证](LICENSE)

![本地演示环境中的节点与账号健康、可调度积分和模型限流](docs/overview.jpg)

*截图来自本地模拟环境。*

| 组件 | 运行方式 | 职责 |
| --- | --- | --- |
| 中控 + Web | Linux amd64，Docker Compose | 统一登录、节点管理、账号池、模型目录、API 密钥、调度与审计 |
| Worker | Linux amd64 / arm64 / armv7，systemd 或 Docker Compose | 国内扫码授权、凭据本地保存、请求执行、心跳与用量上报 |

[CNB 主仓库](https://cnb.cool/imysen/workbuddy-mesh) 负责构建、二进制发布和容器镜像。[GitHub](https://github.com/imysen/workbuddy-mesh) 同步源码、正式标签和版本说明，接受 Issue 与 PR。中控与 Worker 分别编号，部署前请以 [latest.json](latest.json) 的兼容组合和镜像摘要为准。

管理站按 WorkBuddy Manager v2.12.3 的桌面布局、主题和共用组件设计。桌面使用底部悬浮导航，竖屏或宽度不超过 960px 时使用左侧抽屉。按 Ctrl / Cmd + K 可切换页面。国内版账号仅通过扫码授权。详见[上游说明](UPSTREAMS.md)。

## 第一次使用

1. 按部署手册启动中控并初始化管理员。进入「节点管理 → 添加节点」，填写节点名与 WireGuard IPv4。在节点终端执行生成的命令并选择部署方式，首次按回车默认使用二进制，升级按回车沿用已有方式。在中控点击「验证宿主机并绑定」，由中控通过 SSH 读取 Worker 证书指纹。
2. 节点在线后，到「账号池 → 添加账号」，选择归属节点，点击「获取登录二维码」，用手机扫码确认。**国内 WorkBuddy 账号只支持扫码**。确认成功后窗口自动关闭。重新授权必须用原节点、原账号。已有账号可在「详情 → 同步名称」单独更新上游显示名，不覆盖管理员备注。详见[移植核对表](docs/upstream-parity.md)。
3. 等模型和积分同步完成；节点在线并不代表账号能接单。客户端从「密钥管理」签发限制模型范围的 Mesh 密钥。这个密钥用于请求 NAS 的 `/v1` 接口；管理员密码只保护控制台。
4. 需要维护节点时，单独配置 SSH 主机指纹、已有登录账号和中控挂载的专属私钥。浏览器终端支持已获授权的 root；Worker 使用 systemd 动态用户或容器内的非特权用户运行。

节点卡片支持填写和搜索备注（最多 256 个字符，留空保存可清除）。备注仅保存在中控，审计不记录正文。

Worker 启动后在后台直连 `https://myip.ipip.net/json` 查询公网 IP、属地和运营商。先用 IPv4，未得到有效公网 IPv4 才用 IPv6，每种地址最多等待 5 秒。成功后每 30 分钟刷新，均失败时保留进程中上一次结果，5 分钟后重试。外部查询不携带节点标识、账号或凭据。结果随设备心跳发给中控，无需绑定账号。节点离线或检测结果超过一小时会标为「上次检测」。地址仅代表访问 IPIP.net 时使用的出口；此顺序不改变推理或登录流量的路由。

## 请求链路

```mermaid
flowchart LR
  Admin[管理浏览器] -->|管理会话| Center[NAS 中控]
  Client[模型客户端] -->|Mesh 密钥| Center
  Center --- DB[(SQLite)]
  Center -->|指定账号、归属代次、执行 ID| Worker[归属节点]
  Worker -->|一次调用| WB[国内 WorkBuddy]
  WB -->|SSE| Worker
  Worker -->|响应、快照和回执| Center
  Center -->|JSON 或 SSE| Client
```

Center 独立决定目标账号，默认优先使用最早到期的可用批次，同一到期时间优先临期余额较多者。可切为空闲优先或设定会话保持时间。Worker 核对指定账号、身份、租约、模型和空闲名额；任何条件失效都不会在节点内另选账号。中控保存账号引用、上游显示名（可能为手机号）、备注、额度快照、执行元数据与审计。令牌由归属节点加密保存和刷新。

## 本地开发（Windows PowerShell）

使用 `go.mod` 指定的 Go 工具链、Node.js 24、pnpm 10 与 Python 3.10+。首次在交互终端运行时设置本机管理员密码。开发数据在 `data/dev/`，与生产数据隔离。

```powershell
pnpm --dir web install --frozen-lockfile
pnpm --dir web build
.\scripts\dev.ps1
```

访问 [本地控制台](http://127.0.0.1:5173/)。Vite 代理 `/api/v1`、终端 WebSocket 及 `/v1` 到回环地址 `127.0.0.1:18780`。脚本只把节点端口绑定在回环地址，开发实例不用于接入真实远端。Go 不在 PATH 时可传 `-Go '完整路径\go.exe'`；`-BackendOnly` 只启动后端，`-NoBuild` 使用已编译文件。再次启动前先关闭上次脚本启动的对应进程。

## 构建与分发

维护者通过 [CNB 发布流程](docs/cnb-release.md) 生成正式产物。以下为本地离线打包示例，示例版本不代表线上最新版。

```powershell
go vet ./...
go test -race ./...
pnpm --dir web test
python scripts/package.py --version v0.2.2
python scripts/verify-release.py dist/v0.2.2
```

版本目录存在时不会覆盖。新构建使用新版本号。仅发节点时给打包命令加 `--workers-only`，输出在 `dist/<版本>-workers/`。可通过 `MESH_GO` 指向自己的 Go 可执行文件。

| 产物（`dist/v0.2.2/`） | 去向 |
|---|---|
| `mesh-center-linux-amd64.tar.gz` 和 `CENTER.SHA256` | 交给中控主机；解压后用包内 Compose 离线构建并启动中控镜像。归档不是 `docker load` 镜像。 |
| `bucket/` | 仅将其中五个文件上传到 HTTPS 存储桶的同一版本目录。包括安装脚本、amd64、arm64 和 armv7 节点归档、校验和。 |
| `release.json` | 可信本地清单，初次已包含在中控包中。只更新 Worker 时同步给 NAS。 |

v0.2.2 在 Worker 发布包内加入 Docker 部署文件；两种模式共用同一个架构对应的程序和配对流程。Docker 模式要求节点已安装 Docker Engine 和 Compose v2，构建时无需拉取基础镜像。具体检查范围见[兼容性说明](docs/compatibility.md)。真实 WorkBuddy 手机确认、真实模型和扣费需要在接入授权节点后核实。没有内置演示账号或生产凭据。

## 导出两份独立源码

在完整工程根目录执行 `python -B scripts/package-sources.py`，生成 `dist/sources-v0.2.2/` 下的中控、节点源码目录和同名 ZIP、中文索引与 `SHA256SUMS`。已有目录不会覆盖；重新导出可用 `--out` 指定新目录。脚本需要本地 Go 模块缓存，默认读取当前版本 `dist/v0.2.2/release.json`，也可通过 `--manifest` 指定可信的 Worker 发布清单。源码包内的构建、测试和部署请从各自的 `README.md` 开始。

## 贡献与许可

请先阅读[贡献指南](CONTRIBUTING.md)。安全问题请走[私密反馈](SECURITY.md)，不要在公开 Issue 中粘贴安装命令或账号凭据。

Mesh 采用 [MIT](LICENSE) 许可。感谢 [WorkBuddy Manager](https://github.com/ithtelab/workbuddy-manager) 和 [WorkBuddy2API Panel](https://github.com/jin66god/workbuddy2api-panel)。移植范围、版权及字体许可见[第三方声明](THIRD_PARTY_NOTICES.md)与[上游追踪](UPSTREAMS.md)。本项目为独立社区项目。

# WorkBuddy Mesh 国内版

> 中控 v1.0.1 / Worker v1.0.0：可选[局域网独立登录](deploy/README.md#局域网独立登录)，可与一门同时启用。支持通过 Compose 首次初始化管理员密码、接入一门及独立内网推理端口。中控与 Worker 独立发版，兼容性按最低 Worker 版本和协议判断。国内模型目录按需查询、DDNS 换址恢复、自动节点接入、激活版本、总览、日志和公共 CDN 见 [运维说明](docs/mesh-operations.md)。首次上线请使用 [CNB 发布指南](docs/cnb-release.md) 与可选的 [S3 模板](docs/cnb-secret.example.yml)。下文离线打包的四文件桶目录不适用于 CNB。


NAS 上运行一个调度中心和独立构建的 React 管理站。边缘节点只运行 Worker。用同一条安装命令，选 `1` 安装二进制 + systemd，选 `2` 部署 Docker Compose 容器。两个发行包可以分别更新，不需要部署一门、WorkBuddy Manager 或旧面板。

[部署与升级](deploy/README.md) · [日常操作与恢复](docs/operations.md) · [接口与兼容范围](docs/compatibility.md) · [验收记录](TASK_PLAN.md) · [上游跟踪](UPSTREAMS.md) · [第三方来源](THIRD_PARTY_NOTICES.md)

管理站采用 WorkBuddy2API Panel（v1.28.18）的冷石墨明暗界面设计（左侧固定导航 + 顶栏观测区 + 表格健康色条 + 移动端抽屉与卡片适配），使用 React + Vite 打包。顶栏支持明暗主题切换、一键刷新与快速扫码添加账号；不含上游更新检查条、公告弹窗及会话正文查看。账号按归属节点筛选展示，国内扫码仅连接选中的在线节点。详见[上游说明](UPSTREAMS.md)。

## 第一次使用

1. 按部署手册启动中控并初始化管理员。进入「节点管理 → 添加节点」，填写节点名与 WireGuard IPv4。在节点终端执行生成的命令并选择部署方式，首次按回车默认使用二进制，升级按回车沿用已有方式。将终端显示的证书指纹贴回中控。
2. 节点在线后，到「账号管理 → 添加账号」，选择归属节点，点击「获取登录二维码」，用手机扫码确认。**国内 WorkBuddy 账号只支持扫码**。重新授权必须用原节点、原账号。备注可在授权完成后的账号详情里单独填写。
3. 等模型和积分同步完成；节点在线并不代表账号能接单。客户端从「密钥管理」签发限制模型范围的 Mesh 密钥。这个密钥用于请求 NAS 的 `/v1` 接口；管理员密码只保护控制台。
4. 需要维护节点时，单独配置 SSH 主机指纹、已有登录账号和中控挂载的专属私钥。浏览器终端支持已获授权的 root；Worker 使用 systemd 动态用户或容器内的非特权用户运行。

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

Center 独立决定目标账号，默认优先使用最早到期的可用批次，同一到期时间优先临期余额较多者。可切为空闲优先或设定会话保持时间。Worker 核对指定账号、身份、租约、模型和空闲名额；任何条件失效都不会在节点内另选账号。中控只保存脱敏引用、备注、额度快照、执行元数据与审计。令牌由归属节点加密保存和刷新。

## 本地开发（Windows PowerShell）

使用 `go.mod` 指定的 Go 工具链、Node.js 24、pnpm 10 与 Python 3.10+。首次在交互终端运行时设置本机管理员密码。开发数据在 `data/dev/`，与生产数据隔离。

```powershell
pnpm --dir web install --frozen-lockfile
pnpm --dir web build
.\scripts\dev.ps1
```

访问 [本地控制台](http://127.0.0.1:5173/)。Vite 代理 `/api/v1`、终端 WebSocket 及 `/v1` 到回环地址 `127.0.0.1:18780`。脚本只把节点端口绑定在回环地址，开发实例不用于接入真实远端。Go 不在 PATH 时可传 `-Go '完整路径\go.exe'`；`-BackendOnly` 只启动后端，`-NoBuild` 使用已编译文件。再次启动前先关闭上次脚本启动的对应进程。

## 构建与分发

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
| `mesh-center-linux-amd64.tar.gz` 和 `CENTER.SHA256` | 交给 J4125；解压后用包内 Compose 离线构建并启动中控镜像。归档不是 `docker load` 镜像。 |
| `bucket/` | 仅将其中四个文件上传到 HTTPS 存储桶的同一版本目录。包括安装脚本、amd64 和 arm64 节点归档、校验和。 |
| `release.json` | 可信本地清单，初次已包含在中控包中。只更新 Worker 时同步给 NAS。 |

v0.2.2 在 Worker 发布包内加入 Docker 部署文件；两种模式共用同一个架构对应的程序和配对流程。Docker 模式要求节点已安装 Docker Engine 和 Compose v2，构建时无需拉取基础镜像。具体检查范围见[验收记录](TASK_PLAN.md)。真实 WorkBuddy 手机确认、真实模型和扣费需要在接入授权节点后核实。没有内置演示账号或生产凭据。

## 导出两份独立源码

在完整工程根目录执行 `python -B scripts/package-sources.py`，生成 `dist/sources-v0.2.2/` 下的中控、节点源码目录和同名 ZIP、中文索引与 `SHA256SUMS`。已有目录不会覆盖；重新导出可用 `--out` 指定新目录。脚本需要本地 Go 模块缓存，默认读取当前版本 `dist/v0.2.2/release.json`，也可通过 `--manifest` 指定可信的 Worker 发布清单。源码包内的构建、测试和部署请从各自的 `README.md` 开始。

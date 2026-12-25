# WorkBuddy Mesh · 边缘 Worker 源码 · {{version}}

这是独立的 Go 节点项目。只执行中控指定的账号，负责国内扫码授权、凭据刷新、额度与模型同步、推理和回执。无需编译中控或管理站。同一份 Linux 归档支持二进制 + systemd 和 Docker Compose。两种方式都只运行 Worker，无需 Node.js 或 Go。二进制方式无需 Docker；容器方式需要本机已有 Docker Engine、Compose v2 和本地构建器。

| 想改什么 | 入口 |
|---|---|
| 进程与配置 | `cmd/worker/main.go`、`internal/worker/config.go` |
| 国内扫码与上游调用 | `internal/worker/authorization.go`、`internal/worker/workbuddy.go`、[适配说明](internal/worker/README.md) |
| 连接、执行与本地状态 | `internal/worker/link.go`、`execution.go`、`state.go` |
| 两端协议与身份 | `internal/protocol/`、`internal/identity/`、根目录的 OpenAPI 文件 |
| Docker 部署和健康检查 | `deploy/worker-docker.sh`、`deploy/Dockerfile.worker`、`deploy/worker.dockerignore`、`deploy/compose.worker.yml`、`internal/worker/readiness.go` |
| 安装与服务 | `deploy/install.sh`、`deploy/mesh-worker.service`、`deploy/*.example.json` |

## 测试与构建

在本目录使用 `go.mod` 指定的 Go 和 Python 3.10+。Go 不在 PATH 时，将 `MESH_GO` 设为 Go 可执行文件的完整路径，手动运行 Go 命令时也用该路径。

```sh
go test ./...
go vet ./...
python scripts/package.py --version {{version}}
python scripts/verify-release.py dist/{{version}}-workers
```

会同时生成 Linux amd64、arm64 和 armv7 发行包。已有版本目录不会被覆盖。只需当前平台的开发程序可用 `go build -o mesh-worker ./cmd/worker`，正式发布请使用打包脚本，不要启用 `meshdev`。

## 交付与安装

中控已启用 WireGuard 自动接入时，先激活满足中控最低版本和协议要求的 Worker 版本，在「节点管理」选择新宿主机，复制一条安装命令并在目标机的交互终端执行。命令已含 wg0 私钥，勿写入历史或日志；节点自动拉取并校验 CNB 安装脚本。选定安装方式后，回到中控验证宿主机并绑定。不启用固定 WireGuard 保活；域名端点由宿主机定时检查收包计数，持续无回包时才重解析 DDNS。SSH 连接宿主机，Worker 不需要宿主机 root 权限。新版安装后 `sudo mesh-worker-ctl upgrade` 按中控激活版本升级。

以下是使用自建制品目录和手工配对的方式：

1. 仅将 `dist/{{version}}-workers/bucket/` 中的五个文件放在存储桶同一 HTTPS 版本目录。`release.json` 留在可信机器上，提供给中控。中控可以打包时用 `--manifest` 传入，也可部署时指定 `MESH_RELEASE_FILE` 和对应的 `MESH_RELEASE_URL`。
2. 先建立 WireGuard 连接。在中控「节点管理」添加节点，在目标机执行生成的命令，选 `1`（二进制 + systemd）或 `2`（Docker Compose），再抄回节点证书指纹确认配对。首次回车默认 `1`，升级回车沿用原模式。无存储桶时参照[手工安装步骤](deploy/README.md)。配置示例中的证书是占位符，实际使用从中控下载的 `worker.json`。
3. 在中控「账号管理」选择在线节点扫码。每台节点保管自己的身份与状态，不复制到其他主机。升级前先停用该节点，等在途请求完成，再执行新版本安装命令。

[安装与回退](deploy/README.md) · [日常操作](docs/operations.md) · [接口范围](docs/compatibility.md) · [上游记录](UPSTREAMS.md) · [第三方来源](THIRD_PARTY_NOTICES.md)

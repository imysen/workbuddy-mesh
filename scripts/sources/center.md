# WorkBuddy Mesh · NAS 中控源码 · {{version}}

这是完整的中控项目，包含 Go 服务、React 管理站与本地测试。只构建中控时不需要 Worker 源码。管理站参考 WorkBuddy Manager 与 workbuddy2api，包含独立总览、国内版扫码、节点管理、SSH 和 Mesh 调度接口。自动接入、版本限制及公共 CDN 配置见[运维说明](docs/mesh-operations.md)。

| 想改什么 | 入口 |
|---|---|
| 页面、菜单、主题与管理 API | `web/src/views/`、`web/src/components/`、`web/src/lib/`、`web/src/api/` |
| 管理员、节点、调度和推理 | `cmd/center/`、`internal/center/` |
| SSH 终端 | `internal/terminal/`、`internal/center/ssh.go`、`web/src/components/Terminal.tsx` |
| 两端协议与身份 | `internal/protocol/`、`internal/identity/`、根目录的 OpenAPI 文件 |
| 镜像和编排 | `deploy/Dockerfile.center`、`deploy/compose.center.yml` |

## 本地开发

在此目录内运行，使用 `go.mod` 指定的 Go、Node.js 24、pnpm 10.33.0。首次启动在终端设置本地管理员密码。开发数据放在 `data/dev/`。

```powershell
pnpm --dir web install --frozen-lockfile
pnpm --dir web build
.\scripts\dev.ps1
```

访问 [本地控制台](http://127.0.0.1:5173/)。开发后端端口为 18780 和 18781，只在本机监听。Go 不在 PATH 时给开发脚本传 `-Go` 和完整路径。若后端已在运行，只需 `pnpm --dir web dev` 启动前端。

## 测试与构建 NAS 包

再准备 Python 3.10+。打包会执行 pnpm 安装和构建，也可以跳过开发步骤直接打包。Go 不在 PATH 时，把 `MESH_GO` 设为 Go 可执行文件的完整路径。

```sh
go test ./...
go vet ./...
pnpm --dir web install --frozen-lockfile
pnpm --dir web test
python scripts/package.py --version {{version}}
python scripts/verify-release.py dist/{{version}} --center-only
```

`dist/{{version}}/` 下的 `mesh-center-linux-amd64.tar.gz` 和 `CENTER.SHA256` 交给 NAS。先解压再用里面的 Compose 构建镜像。不要直接用源码模板启动。已有版本目录不会被覆盖。

`deploy/release.json` 是配套的节点发布清单，仅含版本号和三个摘要。纯前端更新可沿用。**若自己打包了 Worker**，在打包中控时指定该次构建的本地清单。以下是两份源码放在同一父目录时的示例，使用一个新的中控版本号：

```sh
python scripts/package.py --version {{version}}-local --manifest ../mesh-worker-{{version}}/dist/{{version}}-workers/release.json
python scripts/verify-release.py dist/{{version}}-local --worker-release ../mesh-worker-{{version}}/dist/{{version}}-workers
```

第二条命令在 Linux amd64 可追加 `--linux-smoke`，需支持 `unshare -Urn` 和 `iproute2`。只更新 Worker 时可直接在 NAS 挂载新清单，不需要重编中控。

[部署与升级](deploy/README.md) · [日常操作](docs/operations.md) · [接口范围](docs/compatibility.md) · [上游记录](UPSTREAMS.md) · [第三方来源](THIRD_PARTY_NOTICES.md)

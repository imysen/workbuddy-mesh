# WorkBuddy Mesh · 单个公开仓库发版

CNB 在一个公开代码仓内保留源码、Release、版本清单和 Docker 制品。又拍云上传凭证由独立 CNB 密钥仓管理。NAS 只读版本清单，不负责上传。

## 从网页发版

在 CNB 仓库 **代码 → main → 发布新版本** 打开表单，仅 `owner` 可使用此按钮。确认后生成公开制品、同步 CDN 和清单，不会部署到 NAS 或节点。

| 场景 | 发布范围 | 发布类型 | 版本号 |
|---|---|---|---|
| 日常测试 | 自动检测变更 | 测试版 RC | 留空，只有变化的组件递增 |
| 中控单独转正 | 仅中控 | 正式版 Stable | 留空，Worker 保留原版本 |
| 两端 RC 同时转正 | 全部发布 | 正式版 Stable | 留空，例如两端 `v0.3.0-rc.5` 变为 `v0.3.0` |
| 指定下一版 | 自动检测变更 | 与填写的版本一致 | 例如中控 `v0.4.0-rc.1`，Worker 留空 |

- 自动检测没有变化且未指定新版时，流水线成功结束，不创建 Tag、不上传。仅中控、仅 Worker 和全部发布会强制更新所选组件，已是正式版的组件再次发正式版将递增补丁号。不能漏发有实际变更的组件。
- `RELEASE_CHANNEL`：网页默认 `rc`，从正式版开始下一补丁的 `-rc.1`，已有 RC 则编号加一。`stable` 将预发布版转正。两端任一仍属预发布时，组合 Release 仍标为预发布。仅已构建的正式组件推进镜像 `latest`。
- `RELEASE_NOTES`：可选的公开 Markdown 正文，最多 10000 字符。不要粘贴令牌、账号或生产日志。组合标签推送继续按标签发版。
- 普通推送使用 Go 和 pnpm 缓存；仅机器人单次回写已校验清单及安装脚本时跳过重复检查，无法识别时照常检查。又拍云遇到临时错误最多尝试 3 次，不重试权限拒绝或创建 Release 的请求。

## 一、建立仓库

1. 建立公开仓 `your-org/workbuddy-mesh`，主分支 `main`。解压单仓源码包，在含 `.cnb.yml` 的根目录提交源码，不导入整份本地工作目录。确保发布用户可更新 main、发布 Release 和两个公开镜像，保护版本标签的创建权限。
2. 本地 Git 使用 HTTPS 仓库地址。凭据对话框中用户名为 `cnb`，密码为本人的 CNB 访问令牌（推送代码需 `repo-code:rw`）。交给 Git Credential Manager 记忆即可。不要将令牌写入远程地址、脚本或流水线配置。
3. 可信发布事件中流水线使用平台注入的 `CNB_REPO_SLUG_LOWERCASE` 和 `CNB_TOKEN`，自动确定当前仓库并以临时令牌发布。无需设置 `RELEASE_REPO`、`RELEASE_TOKEN`。普通 main push 只检查。

## 二、又拍云和 CDN

只有 `upload-upyun` 任务通过 `imports` 读取密钥仓的 `mesh-upyun.yml`。在 CNB 密钥仓网页填写 `UPYUN_BUCKET`、`UPYUN_OPERATOR` 和 `UPYUN_SIGNING_KEY`（又拍云 REST 约定的操作员密码 MD5 小写十六进制，等同于上传凭据，禁止公开）。用 `allow_slugs` 限定本仓、`allow_events` 限定发布事件，`allow_branches` 限定发布来源。禁止向其他仓库、PR 或常规 push 开放。不要在手动构建表单中填写凭据。

流水线公开参数为 `MESH_STORAGE=upyun`、`BUCKET_PUBLIC_URL=https://<CDN 域名>/mesh` 和 `PUBLISH_WEB_ASSETS=1`。操作员需要读取和写入对象的权限。仅上传哈希资源和安装脚本，遇到同名不同内容时中止。发布前从 CDN 匿名回读校验，静态文件必须允许跨域 GET 并返回正确 MIME。CDN 缓存期限还需在服务商侧核对。

如需关闭桶，请移除发布流水线的上述三个变量及整个又拍云上传阶段。改用 S3 时在此基础上按 [桶变量模板](cnb-secret.example.yml) 将 S3 变量通过密钥仓注入预检和 CNB 发布阶段。

- `S3_ENDPOINT` 只填 S3 服务 API 地址，不含桶名；`S3_BUCKET` 独立填写。`S3_PREFIX` 默认 `mesh`。`S3_ADDRESSING_STYLE` 默认 `auto`，可强制 `virtual`（桶名在主机名）或 `path`（桶名在路径）。`AWS_DEFAULT_REGION` 按桶所在区域填写。流水线对入口脚本和前端使用同一临时 AWS CLI 配置，不修改机器默认配置。
- `AWS_ACCESS_KEY_ID`、`AWS_SECRET_ACCESS_KEY` 仅用于上传；短期凭证还需要 `AWS_SESSION_TOKEN`。`BUCKET_PUBLIC_URL` 填能匿名下载 `install.sh` 的 HTTPS 父目录，和 S3 的寻址风格无关。`PUBLISH_WEB_ASSETS=1` 额外上传静态资源，默认关闭。

| 位置 | 产物 |
|---|---|
| `docker.cnb.cool/<组织>/workbuddy-mesh/` | center（linux/amd64）和 worker（linux/amd64、linux/arm64），清单保存镜像摘要。 |
| CNB 公开 Release | `install.sh`、`mesh-worker-linux-amd64.tar.gz`、`mesh-worker-linux-arm64.tar.gz`、`SHA256SUMS`、`latest.json` 和兼容旧格式的 `release.json`。 |
| 公开源码仓 main | `latest.json`（中控的版本源）和 `install.sh`。 |
| 存储桶（可选） | 又拍云使用 `mesh/install/<SHA-256>/install.sh`，保留旧脚本供历史清单使用；S3 仍用 `mesh/install.sh` 不缓存；`PUBLISH_WEB_ASSETS=1` 时另有 `mesh/web/assets/` 下的哈希资源，缓存一年 immutable。没有清单、二进制、镜像、HTML、固定图标、API、密钥或含私钥的一次性入网脚本。 |

上传地址与下载地址要指向同一前缀。例如 `s3://example/mesh/install.sh` 对应 `https://cdn.example.org/mesh/install.sh`。允许匿名 HTTPS 读取对应对象，静态资源 CORS 放行管理站来源 GET/HEAD；关闭 CDN 对文件内容的自动改写，固定路径脚本不得强缓存。首次发布后确认浏览器跨域能加载，再在 **NAS** 设置 `MESH_ASSET_CDN=https://cdn.example.org/mesh/web`（不带 `/assets`）。中控镜像内仍有前端，可用 `/?local=1` 回退。NAS 还需 `MESH_PUBLIC_ORIGIN`、`MESH_CENTER_IMAGE`，见 [预构建部署](../deploy/compose.center.cnb.yml) 和 [运维说明](mesh-operations.md)。

## 三、两个组件如何对应

- `RELEASE_MODE` 默认为 `auto`。流水线按 Linux 目标解析实际 Go 依赖、嵌入文件、工具链、部署文件和前端构建结果。首次两端默认 `v0.3.0-rc.4`。未指定渠道时，后续稳定版递增补丁，预发布版递增末尾编号。无变化自动跳过。`center`、`worker`、`all` 可强制构建指定组件；不可跳过实际有变化的另一端。
- 手动指定 `CENTER_VERSION`、`WORKER_VERSION`（如 `v1.0.0`），或以 `VERSION` 传完整组合标签。完整标签优先。网页转正可直接选择正式版。改变打包配方或编译选项时强制重建对应组件。
- `latest.json` schema 2 中，`release` 是历史组合主键，`centerVersion` 和 `workerVersion` 是组件版本。兼容字段 `version` 恒等于 `workerVersion`。`workerRelease` 指向实际提供二进制文件的同仓标签。只发中控时不会再次附带 Worker 压缩包；原始 Release 及镜像摘要必须保留。只发 Worker 时复用中控镜像。安装器属于 Worker 构建输入。桶内前端仅在首次启用、公共地址或构建产物变化时同步，保留旧资源。
- 中控运行策略取自 `internal/center/compat.go`：当前最低 Worker 为 `v0.2.2`，协议集合为 `[1]`。新 Worker 通过 `X-Mesh-Protocol` 上报，旧心跳未带该头按 1 处理。`minimumWorkerVersion`、`supportedProtocols` 和 `workerProtocol` 记录发布时的搭配；激活清单不覆盖运行中的策略。旧版单版本清单仍按协议 1 读取。首次从旧版迁移先升级中控，再同步新清单。早于本次改造的中控仍有原来的版本上限。
- 例：`c1.0.0-w1.0.0` → `c1.0.1-w1.0.0` → `c1.0.1-w1.0.1`。前两组共享一个 Worker；回退到第二组并不会使协议兼容的 `v1.0.1` 节点失效。

## 四、首次操作顺序

1. 完成公开仓 main 首次推送。检查 Go vet/test、流水线自测、pnpm 冻结安装、前端测试和构建。普通提交不发布。
2. 推荐在最新 main 提交上手动触发 `web_trigger`，默认自动选版本。也可以推送组合标签，例如 `c0.3.0-rc.4-w0.3.0-rc.4`。两种方式均要求最新 main；不再使用单一 `v*` 标签。RC 会更新清单，不会自动激活到 NAS。
3. 先发布镜像和附件、上传可选桶文件，再匿名下载比对，最后提交 `latest.json` 和 `install.sh` 到 main。失败时旧清单不前移，已上传部分可能保留，排障后使用新版本。发布成功后本地下一次推送前先同步远端 main。
4. 在 NAS 拉取带摘要的中控镜像，检查 `latest.json` 与两个架构的下载、镜像匿名拉取和 CDN 跨域加载，再同步并激活，优先在一台测试节点验证安装和升级。

平台参考：[密钥文件引用](https://docs.cnb.cool/zh/build/file-reference.md)、[构建变量](https://docs.cnb.cool/zh/build/build-in-env.md)、[制品权限](https://docs.cnb.cool/zh/artifact/intro.md)、[Release API](https://api.cnb.cool/swagger.json)。

## 五、中控动态配置与版本同步（无需再手动拷 `release.json`）

1. **热更新网络与发布配置**：`GET/PUT /api/v1/settings`（存 SQLite，保存即生效，`.env` 仅作首次启动默认值）
   - `internalUrl`：WireGuard 中控回连地址（如 `https://10.77.61.1:18781`）
   - `workerCidrs`：允许接入的 WireGuard 网段列表（如 `["10.77.61.0/24"]`）
   - `workerPort`：Worker 监听端口（默认 `18782`）
   - `manifestUrl`：固定 `latest.json` 直链：
     - 纯 CNB：`https://cnb.cool/<组织>/workbuddy-mesh/-/git/raw/main/latest.json`
     - 新版本由 `MESH_RELEASE_REPO` 或 CNB 构建时的目标仓推导，桶不提供版本清单。
   - `registryPrefix`（可选）：镜像仓库前缀覆盖（如切换 `docker.cnb.cool/...` 或阿里云 ACR 时直接改此处，仍严格保留 `@sha256` 不可变摘要）
2. **拉取并激活最新版本**：`POST /api/v1/releases/sync`
   - 传 `{"preview": true}` 先预览摘要，传 `{}` 拉取并设为当前生效版本；历史版本保存在中控 SQLite，可通过 `POST /api/v1/releases/activate` 传组合标签切回兼容的历史版本。
3. **中控后台远程一键更新节点**：`POST /api/v1/nodes/{id}/upgrade`
   - 复验管理员密码 → 同版或高于推荐版的兼容节点跳过（明确重装或回退传 `force: true`）→ 自动排空节点（等在途请求结束）→ 经已有 WireGuard SSH 私钥 + 主机指纹校验通道执行带 SHA-256 校验的无损升级 → 成功后自动恢复节点启用（失败保持停用且脚本自动回滚）。
4. **节点本地快捷更新命令**：
   - 使用新版中控命令安装后写入 `/usr/local/bin/mesh-worker-ctl` 与受信中控证书及地址，升级走内网双向 TLS，只读取中控激活版本：
     ```sh
     sudo mesh-worker-ctl status
     sudo mesh-worker-ctl logs 100
     sudo mesh-worker-ctl upgrade
     # 已确认需要强制重装或回退时才使用 upgrade --force
     ```

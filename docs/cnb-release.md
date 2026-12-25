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

## 二、私有配置与资源保留

只在受发布锁保护的同步和维护步骤通过 `imports` 引用 CNB 密钥仓。`mesh-assets.yml` 保存 `MESH_STORAGE`、`BUCKET_PUBLIC_URL`（HTTPS 加速基址，以 `/mesh` 结尾）、`PUBLISH_WEB_ASSETS`（开启为 `1`）及 `CDN_KEEP_RELEASES`（默认 `10`，1–100）。`mesh-upyun.yml` 单独保存 `UPYUN_BUCKET`、`UPYUN_OPERATOR` 和 `UPYUN_SIGNING_KEY`（操作员密码的 MD5 小写十六进制，视同密码）。限制 `allow_slugs` 为当前仓库、`allow_events` 为 `web_trigger` 和 `tag_push`、`allow_branches` 为 `main` 和组合标签。不得向普通推送或 PR 注入，保护主分支和标签。不要把生产值填进表单、提交记录或调试日志。

公开清单统一用同仓 Release 的 `install.sh`，无 `assetBase`。上传任务不输出地址、对象名或服务端原始异常；上传或回读失败会阻止推进清单。中控通过「调度配置 → 前端静态资源」或编排 `MESH_ASSET_CDN` 单独启用，启用直连时浏览器仍能看到地址。

- 只发布 Worker 时不触碰前端。中控发布时逐个比较源站对象，内容相同直接复用，内容冲突停止发布。匿名回读验证文件内容、MIME 和跨域响应。
- 发布成功才按最近使用顺序保留 10 套不同的哈希资源集合。重复发布、回滚不重复计数。初始化使用已核对的 RC.5 资源表。源站 `mesh/_meta/web-history-v1.json` 只含文件名、摘要和待清理记录，禁止通过 CDN 对外提供该目录。不要在同一前缀并行使用其他写入工具。
- 先写入并回读索引，再删除已淘汰、其余版本都不再引用且源站摘要一致的文件。不扫描桶，不处理未知文件、失败发布的孤立文件或安装脚本。操作员需要相应对象的读写权限；没有删除权限时 `pending` 会保留，下次中控发布重试。维护失败不撤销已完成的发布。使用更老中控时可关闭 CDN 或用 `/?local=1`。
- 若禁用桶，去掉同步和维护两步。改用可选 S3 后端时，替换这两步的密钥引用，预装 AWS CLI，使用 [模板](cnb-secret.example.yml)。S3 只同步，不启用上述清理策略。

- `S3_ENDPOINT` 只填 S3 服务 API 地址，不含桶名；`S3_BUCKET` 独立填写。`S3_PREFIX` 默认 `mesh`。`S3_ADDRESSING_STYLE` 默认 `auto`，可强制 `virtual`（桶名在主机名）或 `path`（桶名在路径）。`AWS_DEFAULT_REGION` 按桶所在区域填写。流水线对入口脚本和前端使用同一临时 AWS CLI 配置，不修改机器默认配置。
- `AWS_ACCESS_KEY_ID`、`AWS_SECRET_ACCESS_KEY` 仅用于上传；短期凭证还需要 `AWS_SESSION_TOKEN`。`BUCKET_PUBLIC_URL` 填能匿名下载 `install.sh` 的 HTTPS 父目录，和 S3 的寻址风格无关。`PUBLISH_WEB_ASSETS=1` 额外上传静态资源，默认关闭。

| 位置 | 产物 |
|---|---|
| `docker.cnb.cool/<组织>/workbuddy-mesh/` | center（linux/amd64）和 worker（linux/amd64、linux/arm64、linux/arm/v7），清单保存镜像摘要。 |
| CNB 公开 Release | `install.sh`、`mesh-worker-linux-amd64.tar.gz`、`mesh-worker-linux-arm64.tar.gz`、`mesh-worker-linux-armv7.tar.gz`、`SHA256SUMS`、`latest.json` 和兼容旧格式的 `release.json`。 |
| 公开源码仓 main | `latest.json`（中控的版本源）和 `install.sh`。 |
| 存储桶（可选） | 又拍云使用 `mesh/install/<SHA-256>/install.sh`，保留旧脚本供历史清单使用；S3 仍用 `mesh/install.sh` 不缓存；`PUBLISH_WEB_ASSETS=1` 时另有 `mesh/web/assets/` 下的哈希资源，缓存一年 immutable。另有维护索引，不含发布清单、二进制、镜像、HTML、固定图标、API、密钥或含私钥的一次性入网脚本。 |

上传地址与下载地址要指向同一前缀。例如 `s3://example/mesh/install.sh` 对应 `https://cdn.example.org/mesh/install.sh`。允许匿名 HTTPS 读取对应对象，静态资源 CORS 放行管理站来源 GET/HEAD；关闭 CDN 对文件内容的自动改写，固定路径脚本不得强缓存。首次发布后确认浏览器跨域能加载，再在 **NAS** 设置 `MESH_ASSET_CDN=https://cdn.example.org/mesh/web`（不带 `/assets`）。中控镜像内仍有前端，可用 `/?local=1` 回退。NAS 还需 `MESH_PUBLIC_ORIGIN`、`MESH_CENTER_IMAGE`，见 [预构建部署](../deploy/compose.center.cnb.yml) 和 [运维说明](mesh-operations.md)。

### ESA 建议规则（只针对专用 Host 上的 `/mesh/`）

1. 阻止公网访问 `/mesh/_meta/`，关闭目录浏览；只让授权的源站 REST 请求访问维护记录。不要让泛匹配的一年缓存规则覆盖这个目录。
2. 只为 GET/HEAD 的 `/mesh/web/assets/` 哈希文件以及 `/mesh/install/<64位十六进制摘要>/install.sh` 启用长期缓存。正常 200 响应边缘和浏览器均可缓存 31536000 秒。优先遵循正确的源站头，保留 `immutable`；不自动改写 JS、CSS 或脚本，公开静态资源使用 `Access-Control-Allow-Origin: *` 且不带凭证。
3. `install.sh` 固定路径、HTML、清单、API 及其余 Mesh 请求绕过缓存。禁止缓存跳转，不添加 4xx/5xx 状态码缓存规则。迁移时清除原有错误或重定向缓存；日常发版不需要全站刷新。
4. 桶保留数量不控制边缘或浏览器副本。若需提前撤回，按 URL 刷新 ESA 并发布新哈希；无法远程清除用户浏览器已有的副本。

## 三、两个组件如何对应

- `RELEASE_MODE` 默认为 `auto`。流水线按 Linux 目标解析实际 Go 依赖、嵌入文件、工具链、部署文件和前端构建结果。首次两端默认 `v0.3.0-rc.4`。未指定渠道时，后续稳定版递增补丁，预发布版递增末尾编号。无变化自动跳过。`center`、`worker`、`all` 可强制构建指定组件；不可跳过实际有变化的另一端。
- 手动指定 `CENTER_VERSION`、`WORKER_VERSION`（如 `v1.0.0`），或以 `VERSION` 传完整组合标签。完整标签优先。网页转正可直接选择正式版。改变打包配方或编译选项时强制重建对应组件。
- `latest.json` schema 2 中，`release` 是历史组合主键，`centerVersion` 和 `workerVersion` 是组件版本。兼容字段 `version` 恒等于 `workerVersion`。`workerRelease` 指向实际提供二进制文件的同仓标签。只发中控时不会再次附带 Worker 压缩包；原始 Release 及镜像摘要必须保留。只发 Worker 时复用中控镜像。安装器属于 Worker 构建输入。前端跟随中控发版，重复内容复用。
- 中控运行策略取自 `internal/center/compat.go`：当前最低 Worker 为 `v0.2.2`，协议集合为 `[1]`。新 Worker 通过 `X-Mesh-Protocol` 上报，旧心跳未带该头按 1 处理。`minimumWorkerVersion`、`supportedProtocols` 和 `workerProtocol` 记录发布时的搭配；激活清单不覆盖运行中的策略。旧版单版本清单仍按协议 1 读取。首次从旧版迁移先升级中控，再同步新清单。早于本次改造的中控仍有原来的版本上限。
- 例：`c1.0.0-w1.0.0` → `c1.0.1-w1.0.0` → `c1.0.1-w1.0.1`。前两组共享一个 Worker；回退到第二组并不会使协议兼容的 `v1.0.1` 节点失效。

## 四、首次操作顺序

1. 完成公开仓 main 首次推送。检查 Go vet/test、流水线自测、pnpm 冻结安装、前端测试和构建。普通提交不发布。
2. 推荐在最新 main 提交上手动触发 `web_trigger`，默认自动选版本。也可以推送组合标签，例如 `c0.3.0-rc.4-w0.3.0-rc.4`。两种方式均要求最新 main；不再使用单一 `v*` 标签。RC 会更新清单，不会自动激活到 NAS。
3. 先发布镜像和附件、上传可选桶文件，再匿名下载比对，最后提交 `latest.json` 和 `install.sh` 到 main。失败时旧清单不前移，已上传部分可能保留，排障后使用新版本。发布成功后本地下一次推送前先同步远端 main。
4. 在 NAS 拉取带摘要的中控镜像，检查 `latest.json` 与三个架构的下载、镜像匿名拉取和 CDN 跨域加载，再点击「检查更新」同步清单，优先在一台测试节点验证安装和升级。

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
2. **检查更新并同步最新兼容清单**：`POST /api/v1/releases/sync`
   - 「系统更新 → 检查更新」拉取最新清单并在校验通过后替换本地清单。只保存一份；从旧版迁移时保留原生效清单。检查失败或版本不兼容时保留原清单。仅预览可传 `{"preview": true}`。历史版本留在 CNB Release，需回退时手动部署对应版本。
3. **中控后台远程一键更新节点**：`POST /api/v1/nodes/{id}/upgrade`
   - 复验管理员密码 → 同版或高于推荐版的兼容节点跳过（明确重装或回退传 `force: true`）→ 自动排空节点（等在途请求结束）→ 经已有 WireGuard SSH 私钥 + 主机指纹校验通道执行带 SHA-256 校验的无损升级 → 成功后自动恢复节点启用（失败保持停用且脚本自动回滚）。
4. **节点本地快捷更新命令**：
   - 使用新版中控命令安装后写入 `/usr/local/bin/mesh-worker-ctl` 与受信中控证书及地址，升级走内网双向 TLS，只读取中控同步的推荐版本：
     ```sh
     sudo mesh-worker-ctl status
     sudo mesh-worker-ctl logs 100
     sudo mesh-worker-ctl upgrade
     # 已确认需要强制重装或回退时才使用 upgrade --force
     ```

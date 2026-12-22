# WorkBuddy Mesh · v1.1.1 运维说明

默认仍可手工登记已有 WireGuard 节点。自动接入仅针对新机器，不迁移已有节点，也不接管现有 wg0。先升级中控，再装 Worker；直接用开发版运行时版本为 dev，正式环境请使用发布脚本注入的版本。

## 中控宿主机：启用自动接入

要求 Linux、systemd、Python 3.8+、iproute2、wireguard-tools。中控 wg0 地址为 10.77.61.1，保留现有监听端口和 `/30`，helper 从 10.77.61.6–254 分配独立 `/32` 路由，跳过占用的 peer、路由及登记地址。wg0.conf 需由 wg-quick 持久化，不支持 SaveConfig=true。先在隔离环境运行 `unshare -Urn python3 -B scripts/test-wg-helper.py`。上线前备份 wg0.conf 和中控数据目录（含身份、受管 SSH 密钥与 SQLite）；备份按私钥管理。

在中控宿主机 deploy 目录，以管理员身份安装：

```sh
getent group mesh-wg >/dev/null || groupadd --system mesh-wg
install -Dm755 mesh-wg-helper.py /usr/local/libexec/mesh-wg-helper.py
install -m644 mesh-wg-helper.socket mesh-wg-helper.service /etc/systemd/system/
systemctl daemon-reload
systemctl enable --now mesh-wg-helper.socket
getent group mesh-wg
```

`.env` 中设置 `MESH_WG_GID`（上面输出的第三列）、`MESH_WG_ENDPOINT`（DDNS 主机名:UDP 端口，例如 `vpn.example.org:45182`）、`MESH_RELEASE_REPO`（同一公开仓，可使用构建时内置的默认值）。在原中控 Compose 后叠加 `-f compose.center.wg.yml`，例如 `docker compose -f compose.center.cnb.yml -f compose.center.wg.yml config --quiet` 预检后采用相同参数启动。两套编排都需要可读的系统 CA 文件，非 Debian 系可指定 `MESH_CA_FILE`。已有数据库设置优先于环境变量，需检查允许网段和清单地址。若重建 socket，需要重建中控容器以重新绑定。宿主机 helper 服务环境的 `MESH_WG_CENTER_CIDR` 设为中控隧道地址及前缀（默认 `10.77.61.1/24`，私网 IPv4 /16 至 /29）。与中控内网地址保持一致，地址池取该范围和后台允许网段的交集，排除前六个地址、中控地址和广播地址。调整网段前先处理将被排除的受管节点。中控容器不获取 NET_ADMIN，只有宿主机 helper 管理 wg0；故障查看 `journalctl -u mesh-wg-helper`。失败回滚时保留 `wg0.conf.bak-mesh-*`，出现持久化与运行态不一致时先人工比对，不覆盖原配置。

## 接入和回收

1. 调度配置 → 同步并激活 CNB 版本。唯一新清单源是公开仓 main 的 `latest.json`，推荐版本按组合标签记录。实际运行的中控仅检查 Worker 不低于最低版本且协议受支持。切换组合不改变兼容策略，也不会主动重装或降级。
2. 节点管理 → 添加节点 → 新宿主机 → 生成安装命令 → 复制安装命令。命令内含 wg0 配置及私钥、受限 SSH 公钥和 Worker 配置。无需传文件。不要保存到共享剪贴板、终端历史或日志。中控不保存 WireGuard 私钥；关闭后，未安装的待接入节点可在「安装」中勾选确认作废旧配置后重新生成，无需再次输入管理员密码，沿用原地址和 SSH 身份，立即作废旧 WireGuard 配置。已安装但未绑定的节点直接验证绑定，不要重新生成。仅受管节点在中控数据卷 ssh-managed 中生成独立 SSH 私钥，手工节点继续用原只读 SSH 密钥目录。
3. 在新宿主机的交互终端中以 root 或有 sudo 权限的用户一次粘贴整段 Shell 原文（含首尾括号）。脚本通过 SHA-256 完整性检查后自动配置隧道和 SSH，从激活的 CNB 发布清单指定的地址拉取并校验 install.sh。Worker 配置和中控公开证书以原文显示，执行时才按 v1 安装器的参数格式转换。需要 systemd、已配置的 sshd 和支持 WireGuard 的内核。缺少 `wg`、`wg-quick`、`ip` 或 `curl` 时，自动通过 apt-get（Debian/Ubuntu）或 dnf/yum（OpenCloudOS 等）从已启用的软件源安装对应软件包。已有依赖直接跳过。若软件源不可用，修复后重跑原命令即可，不必重新登记。脚本只允许新的或内容相同的 wg0，默认关闭 WireGuard 固定保活；域名端点由引导脚本安装宿主机 DDNS 检查定时器。选择二进制或 Docker Compose v2。禁止 root 公钥登录时会停止，不更改 sshd 或 sudoers。已接入的普通 SSH 用户能否 sudo 取决于宿主机已有授权，非交互升级需 `sudo -n`。
4. 安装完成后，点击“验证宿主机并绑定”。重新登录后从节点列表打开「安装」即可继续绑定，无需输入密码、安装命令或证书指纹。绑定和重新生成均要求有效的管理员会话、来源和 CSRF 校验。仅自动节点首次允许经已核对的 WG peer 和独立密钥登录 root:22，读取公开证书指纹并固定双指纹。此后 SSH 终端和远程升级均验证主机指纹。Worker 本身无宿主机 root 权限。安装失败可重跑同一脚本。
5. 新版安装命令落地可信中控证书和地址，`sudo mesh-worker-ctl upgrade` 使用本机 Worker 身份通过双向 TLS 取中控激活清单，需 Python 3 或 jq。中控不可达则停止；旧安装先从中控执行一次新版升级。固定入口脚本地址更新时若与目标版本 SHA 不符，使用同一 CNB Release 下的不可变脚本并再次校验。
6. 在节点列表点击「删除」，已启用的节点先停用。清理账号归属并排空请求，核对名称、节点 ID 和地址后点击「确认删除」。若已安装 Worker，按提示在节点本机删除本节点的授权行、先停用 `mesh-wg-ddns.timer` 并停止对应 service（若已安装），再停止专用 wg0。保留状态目录，按需另行清理。删除节点会移除中控侧的受管 peer 和受管 SSH 密钥；已有手工 peer 不受影响。若回收失败，先核对配置和 helper 日志。

## DDNS 换址恢复（RC.2 起）

- 域名指向中控的公网入口。节点已有应用心跳（正常间隔 15 秒，失败退避至最多 60 秒）和租约流量；不额外发 WireGuard 空包，也不定时 ping。固定 IP 不安装定时器。仅下载 wg0.conf 不会安装定时器，需要使用完整引导脚本。
- `mesh-wg-ddns.timer` 每约 30 秒只读本机 wg0 指定 peer 的接收计数。自最后观测到收包增长起至少 60 秒无新增接收字节，才通过系统 getent 重解析域名。现有地址仍在结果里、解析失败或节点身份不符时不改动。地址变化时仅更新该 peer 的运行时 Endpoint；磁盘保留域名，不重启 wg0。新的业务流量触发建联，最终以中控收到心跳为准。完全空闲也可能触发 DNS 查询，不等于一定断线。实际恢复受 DNS 缓存、采样周期和心跳重试影响。
- 在宿主机用 `systemctl status mesh-wg-ddns.timer`、`journalctl -u mesh-wg-ddns.service`、`wg show wg0 endpoints` 与 `wg show wg0 latest-handshakes` 检查。首次启动 wg0 仍需要 DNS 可用。手工节点与旧安装不会自动迁移，单独升级 Worker 也不会安装此宿主机定时器。

## 调度配置 → 模型与提示词

中控按请求读取已保存的配置，再将校验后的载荷派给 Worker。默认透传、不裁剪、不移除消息名，黑名单为空。配置对全部客户端密钥生效，无需重启。管理审计只保存操作及结果，不记录提示词内容。

- **系统提示词**：透传保留原文；追加将新 system 消息放在开头连续的 system / developer 之后；替换移除原 system 并在开头放入中控提示词。两种接口都保留 developer。可手填或从本地导入 UTF-8 文本（16 KiB 以内），不读取服务器路径。保存时文本保存在中控数据库，使用时会发送给上游，请勿填写密钥。
- **身份首句**：只在透传、追加模式下可选，仅改第一条 system 的首段中以 `You are ` 开头的第一句，不改其他角色或登录身份。
- **历史裁剪**：0 表示不限轮数，1–1000 表示保留最近 N 轮（含当前轮），每个 user 开启一轮。保留 system 和 developer。若裁剪使工具输出失去对应调用，返回 400 `invalid_context`，请增加轮数或关闭裁剪。
- **出站消息脱敏**：可移除 Chat 中非工具消息的 `name`，不改正文、工具名、参数或调用 ID。Worker 独立构造出站请求头。
- **模型黑名单**：国内版按 ID 匹配，不区分大小写，`cn:` 与裸名等价，最多 256 项。目录、总览和密钥签发同步过滤；已有密钥调用被禁模型返回 403 `model_blocked`。解除后仍受原密钥和账号授权约束。
- **会话粘性路由**：在调度策略中打开或关闭，保持时间为 0 时关闭。客户端需传 `X-Session-ID`，同一密钥和模型才会复用。

## 前端公共 CDN

在 **调度配置 → 前端静态资源** 选择加载方式，输入中控管理员密码保存。重新打开管理页即可生效，不用重启中控或更新 Worker。仅保存浏览器可访问的公开地址，上传凭据留在 CI。浏览器可见实际加速域名。

- **跟随编排**（默认）：读取启动时的 `MESH_ASSET_CDN`，未配置就使用本地资源。
- **仅本地**：即使编排指定了 CDN 也从中控加载。
- **自定义 CDN**：填写已同步当前版本资源的 HTTPS 基址，例如 `https://static.example.org/mesh/web`。中控自动追加 `/assets/文件名`。保存时仅校验格式，不探测远端资源。

内网管理端口始终加载本地资源。一门入口加载失败时，从内网管理页切换为「仅本地」，或在 Mesh 管理页的 URL 中加 `?local=1`（放在 `#` 前）临时恢复。

- CNB 发版的域名和存储设置只放密钥仓，保留最近 10 套不同的前端资源，见 [发布指南](cnb-release.md)。以下是可选 S3 独立上传示例。
- 在密钥仓配置 `S3_ENDPOINT`、`S3_BUCKET`、`S3_PREFIX=mesh` 和上传凭证。`BUCKET_PUBLIC_URL=https://static.example.org/mesh` 指向固定 install.sh 的父目录；不使用桶时去掉整组桶配置，安装脚本直接用 CNB。参见 [CNB 密钥模板](cnb-secret.example.yml)。`PUBLISH_WEB_ASSETS=1` 额外发布到 `mesh/web/assets/`。无凭证时可仅预演：

```sh
pnpm --dir web build
python3 scripts/publish-assets.py --endpoint https://storage.example.org --destination s3://example/mesh/web/assets
```

- 独立上传时追加 `--upload`。只允许带构建哈希的 JS、CSS、字体与图片；不改 ACL，不删除旧分包。将该目录设为公开只读，允许管理站来源跨域 GET/HEAD，正确返回 JS/CSS MIME 类型。先确认文件可读，再配置中控 `MESH_ASSET_CDN=https://static.example.org/mesh/web`，不要加 `/assets`。只信任专用域名，写权限等同发布控制台代码权限。
- HTML、会话、图标、API、WebSocket 继续走源站。静态资源一年 immutable。

## 数据口径

总览采样保留八天。小时与六小时桶分别对应 24 小时和 7 天。余额是可核实且可调度范围内的余额，消耗按请求时间统计有凭证的积分，排除归属冲突。限流依据具体请求回执和冷却到期时间，不能断言某模型在所有账号都被限制。查询的截至分钟包含该分钟，API 按 RFC3339 起点包含、终点不包含。首次接入前不补造余额历史。模型刷新只处理启用、租约有效、就绪且不在忙碌或冷却的账号，不强行刷新登录令牌。

## 国内模型目录（RC.3）

启用自动接入时先更新宿主机 WireGuard helper，确认支持只读 scope 查询；再升级中控，最后逐台升级 Worker。旧 Worker 缺少凭证到期时间，仍可用原有快照调度，但不会成为新版目录查询候选。新 Worker 不应连接旧版严格校验快照的中控。

- 模型页共用中控内存目录；正常读取缓存 5 分钟，单路降级、失败或受限缓存 60 秒。手动刷新可绕过普通缓存，30 秒内重复点击复用结果，明确受限不提前再试。中控每 30 分钟按需检查一次。没有任何页面访问时不会每 5 分钟查询。上游失败保留最近一次有效结果，冷启动无缓存时展示在线账号快照。
- 候选按访问凭证剩余时间从长到短排序，跳过即将过期（45 秒以内）、忙碌、失联和不可调度账号。每轮最多选 1 个，出错沿用缓存或快照，不改查其他账号。每个 Worker 只对指定账号并行访问 /v3/config 和 /console/enterprises/personal/models，补充 CLI 目录并剔除非对话模型。返回明确账号限制时立即停止。模型页显示目录来源、更新时间和降级情况。
- 目录查询不查积分。就绪且空闲的账号自上次成功观测起满 12 小时再维护余额；调用后合并更新。超过 10 分钟的余额只作参考，没有可用候选时按需核实一个候选并重做调度校验；首次登录、重新授权或访问凭证轮换仍会独立核实该账号模型。目录用于展示，/v1/models 和实际调度继续依据密钥和各账号的有效快照。这里只支持国内 WorkBuddy 扫码，没有新增其他登录入口。

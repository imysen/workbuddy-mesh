# WorkBuddy Mesh 国内版 · 部署与恢复

本版提供独立管理站、调度、扫码授权、积分与用量、推理 API、SSH 终端和节点安装器。中控与节点各装自己的一份。**仅把 `bucket/` 内的文件放到存储桶**，其他内容留在可信机器上。中控和 Worker 使用独立数据目录，所有登录凭据只在归属节点保存。

## 1. 准备发布文件

如果已经有 `dist/v0.2.2/`，直接使用下表产物。重新构建要求 Python 3.10+、go.mod 指定的 Go 工具链、Node.js 和 pnpm。项目根目录运行 `python scripts/package.py --version v0.2.2`；若 Go 不在 PATH，可将 `MESH_GO` 设为 go 可执行文件绝对路径。每次使用新版本号，打包器不会覆盖旧版本。

| 交给谁 | 文件 | 说明 |
|---|---|---|
| 存储桶 | `bucket/` 下 `install.sh`、`mesh-worker-linux-amd64.tar.gz`、`mesh-worker-linux-arm64.tar.gz`、`mesh-worker-linux-armv7.tar.gz`、`SHA256SUMS` | 放在同一 HTTPS 版本目录，如 `https://files.example.com/mesh/v0.2.2`；不要改文件名、换行、归档内容或自动解压 |
| J4125 | `mesh-center-linux-amd64.tar.gz`、`CENTER.SHA256` | 包内已有 Web 和中控二进制、Dockerfile、编排及 `release.json`，NAS 无须安装编译工具 |
| 独立更新节点时交给 NAS | `release.json` | 可信的脚本与三份归档摘要。只使用本地构建产物，不从存储桶下载后直接信任 |

节点需可直接通过 HTTPS GET 读取发布文件，不依赖浏览器登录。尚未配置存储桶也能手工安装。中控不会代为上传、探测存储桶或修改节点网络。

## 2. NAS 中控，只装一次

先让宿主机 WireGuard 正常工作。例子中 J4125 为 `10.77.61.1`，北京为 `.2`，宁波为 `.4`。编排将管理站映射至 `127.0.0.1:18780`，内部 TLS 映射至 `10.77.61.1:18781`，Worker 在本机隧道 IP 的 `18782` 监听。服务端口不用做公网映射。修改中控隧道 IP 时同时调整编排的 `ports` 与 `MESH_INTERNAL_URL`，首次部署前确定该值。

把中控包、校验文件放在 NAS 上的新版本目录，进入该目录：

```sh
sha256sum -c CENTER.SHA256
tar xzf mesh-center-linux-amd64.tar.gz
cd center
sudo install -d -m 0700 -o 10001 -g 10001 /etc/workbuddy-mesh/ssh-keys
```

在解压得到的 `center/` 里新建 `.env`。将以下域名替换成自己的实际地址，管理地址只写 HTTPS 来源，不带路径或末尾斜线。没有桶时将 `MESH_RELEASE_URL` 留空。默认只允许北京、宁波；如果已为 Mesh 单独分配整个 WireGuard 网段，也可以将允许范围改为 `10.77.61.0/24`，之后在此范围内添加节点无需重启中控。

```dotenv
MESH_PUBLIC_ORIGIN=https://mesh.example.com
MESH_RELEASE_URL=https://files.example.com/mesh/v0.2.2
MESH_WORKER_CIDRS=10.77.61.2/32,10.77.61.4/32
MESH_SSH_DIR=/etc/workbuddy-mesh/ssh-keys
```

在该目录运行以下命令。使用 Docker Compose v2 和 BuildKit；源码目录的 `deploy/compose.center.yml` 只是模板，缺少发布包内的二进制、静态站与清单。

```sh
docker compose -f compose.center.yml config --quiet
docker compose -f compose.center.yml build center
docker compose -f compose.center.yml up -d --no-build --pull never
# 仅在未设置 MESH_ADMIN_PASSWORD 且尚未初始化时执行：
docker compose -f compose.center.yml exec center /app/mesh-center admin init
```

首次启动可在私有编排的 `environment` 里直接设置 `MESH_ADMIN_PASSWORD`（12–72 字节），跳过 `admin init`。已存在管理员时不会覆盖密码。不要把包含密码的编排提交到仓库。未配置时仍可使用交互终端隐藏输入两次。镜像为 `scratch`，直接执行中控命令，没有容器内 shell。未初始化时禁止登录；重复 `init` 不覆盖管理员。管理站只使用自己的管理员账号。镜像内进程使用 UID/GID `10001:10001`，`center_data` 卷保存数据库和中控私有身份。

**接入一门、推理只走内网**：需要带 Mesh 适配的一门和支持独立监听的中控。中控加入一门所在的外部 Docker 网络，设置网络别名 `mesh-center`，保留 `MESH_WEB_LISTEN=:8080`，移除管理口的主机映射。`MESH_PUBLIC_ORIGIN` 填一门的 HTTPS 来源，不含入口路径。一门设置中启用 WorkBuddy Mesh，管理地址填 `http://mesh-center:8080`，服务密码填首次初始化的管理员密码。此模式不需要下面的独立站点配置。

在中控 `environment` 同时设置 `MESH_API_LISTEN=:8081` 和 `MESH_API_BASE_URL=http://192.168.1.10:18780/v1`，并用 `192.168.1.10:18780:8081/tcp` 映射推理端口（示例 IP 换成 NAS 的 LAN 地址）。保留 WireGuard 端口映射。独立推理口只接受来自私网或回环地址的客户端，仍需 Mesh API Key；不提供管理站，管理口也不再提供 `/v1`。无独立监听配置时沿用同端口模式。

**独立站点模式**：将独立管理域名通过 HTTPS 反向代理到 `http://127.0.0.1:18780`。保持根路径和原始 Origin，允许 WebSocket，不缓存管理 API，不记录 Cookie 和 `Sec-WebSocket-Protocol`。例如宿主机 Nginx 的 HTTPS 站点内：

```nginx
location ^~ /v1/ {
    proxy_pass http://127.0.0.1:18780;
    proxy_http_version 1.1;
    proxy_set_header Host $host;
    proxy_set_header Connection "";
    client_max_body_size 4m;
    proxy_cache off;
    proxy_buffering off;
    proxy_next_upstream off;
    proxy_read_timeout 315s;
    proxy_send_timeout 315s;
}
location / {
    proxy_pass http://127.0.0.1:18780;
    proxy_http_version 1.1;
    proxy_set_header Host $host;
    proxy_set_header Upgrade $http_upgrade;
    proxy_set_header Connection "upgrade";
    proxy_cache off;
    proxy_read_timeout 960s;
    proxy_buffering off;
}
```

如果反代运行在其他容器中，使用专用 Docker 网络访问 `center:8080`，不要转发 `8443`。页面禁止跨站嵌入。后台提供独立 HTTPS 来源以隔离管理员会话与终端。

## 3. 快捷添加节点

ARMv7 使用 32 位小端 Linux（`GOARCH=arm GOARM=7`，需要 VFPv3），Docker 目标为 `linux/arm/v7`。不支持 ARMv6。旧双架构版本仍可供原节点使用；ARMv7 请先激活含 `armv7Sha256` 的新版本。自动接入先在前台选择部署方式，再进入 sudo；选择 Docker 时需预装 Docker Engine 和 Compose v2。APT 锁冲突每 5 秒重试，每个步骤最多等待 120 秒。

**Armbian 节点**（Debian / Ubuntu，含 Minimal）：完成系统首次启动，确认 systemd、OpenSSH 和宿主机网络管理权限后，在中控复制自动接入命令即可。小内存板推荐选 `1`。自动接入会按需补齐 CA、`flock`、解压工具，以及缺少 Python 3 时升级所需的 `jq`。使用 `--no-install-recommends`，不主动更换板卡内核。安装包优先暂存到可写的 `/var/tmp`，避免占用 `/tmp` 内存盘。

| `uname -m` | `dpkg --print-architecture` | Worker / Docker 平台 |
|---|---|---|
| `aarch64` / `arm64` | `arm64` | `arm64` / `linux/arm64` |
| `aarch64` / `arm64` | `armhf` | `armv7` / `linux/arm/v7` |
| `armv7l` / `armv8l` | `armhf` | `armv7` / `linux/arm/v7` |

不支持 `armel`。二进制和 Docker 模式均在宿主机上建立隧道。自动接入在写入节点配置前按以下顺序预检：

1. 已有可查询的 `wg0` 时保留原接口，后续仍须通过配置和身份核对。否则优先创建并删除一个临时内核 WireGuard 接口。
2. 缺少内核支持时，检查 `/dev/net/tun`，必要时尝试 `modprobe tun`。优先复用 `wireguard-go`，缺失时通过系统已有的 apt、dnf 或 yum 软件源按需安装。软件源不提供对应架构的包时，需手动安装或改用支持 WireGuard 的内核。
3. 通过 `wg-quick` 启动无密钥、无地址、无对端的临时接口，用 `wg show` 验证并清理。通过后仍由 `wg-quick@wg0` 管理正式隧道和开机启动。预检只验证本机能力，不代表已与中控握手。

若系统缺少网络管理权限、接口冲突，或内核模块已加载但无法创建接口，脚本会停止并报告原因。Linux 的 `wg-quick` 在 `/sys/module/wireguard` 存在时不会自动回退。

若用户态预检卡在 `wg setconf`，启动探测会在 15 秒后超时。用 `wg --version` 核对 `wireguard-tools`，优先更新发行版工具包并确认 `wireguard-go` 能在本系统运行。隔离测试中 Ubuntu 20.04 的 1.0.20200513 出现过该问题，1.0.20210914 通过；这不是对所有发行版的最低版本要求。

以下为已手工配置 WireGuard 的接入流程：

1. 在 Linux amd64、arm64 或 armv7 节点上先连好宿主机 WireGuard，确保节点拥有登记的隧道 IP、能连接中控，系统时钟准确。准备 `ca-certificates`、`sh`、`curl`、`tar`、`gzip`、`flock`、`sed` 及常用命令 `stat`、`sha256sum`、`base64`、`install`。脚本不修改 WireGuard 或 sshd。
2. 在中控「节点管理 → 添加节点」录入名称、唯一的隧道 IPv4 和节点标识。标识自动生成，可改成 `beijing` 或 `ningbo`，也用作专属 SSH 密钥文件名。登记后状态为「待接入」。
3. 点「复制命令」，在节点的 root 或可使用 sudo 的交互终端执行。命令先核对 `install.sh` 的 SHA-256，脚本显示以下菜单，选择后自动下载和校验对应架构的归档。

```text
请选择 Worker 部署方式：
  1) 二进制 + systemd
  2) Docker Compose
输入 1 或 2，回车使用默认值 [1]，q 退出：
```

| 选择 | 目标机要求 | 安装结果 |
|---|---|---|
| `1`（首次默认） | systemd，不需要 Docker | `/usr/local/bin/mesh-worker`，由 `mesh-worker.service` 自启，使用动态用户 |
| `2` | 已启动的本机 Linux Docker Engine、Compose v2、可用的本地构建器及 `/var/run/docker.sock` | 仅创建 `mesh-worker` 容器；编排放在 `/etc/mesh-worker/compose.worker.yml`，采用 `unless-stopped` |

升级按回车沿用现有方式；`q` 取消。没有可用终端时也沿用已有方式，首次默认 systemd。自动化可以直接给 `sh install.sh` 的参数列表加 `--mode docker` 或 `--mode systemd`，例如下方离线命令。脚本不会自动安装 Docker；选错模式或缺少依赖时会停止，不会切换到另一种方式。两种模式均只安装 Worker。

启动成功后，把终端打印的 **64 位十六进制 Worker 证书指纹**贴回该节点的「安装」窗口并确认。可用 `sudo cat /var/lib/mesh-worker/certificate.sha256` 重新查看。首次配对必须核对指纹。正常心跳 15 秒一次，超过 50 秒未上报显示离线，确认后首次重试可能需要等一分钟。容器 `healthy` 只表示本机监听、身份和数据库已就绪；以中控的「在线」为配对成功依据。

### 添加 WorkBuddy 账号

在「账号管理 → 添加账号」选择已就绪的节点，获取二维码并用手机确认。登录成功后核对账号状态、模型和额度；点击账号可填写备注，右侧操作区可启停或重新扫码。管理员密码、客户端 Mesh 密钥、Worker 私钥与上游扫码授权是不同用途，不能混用。使用已有账号切换时先让老服务停止维护该账号，见[运维手册](../docs/operations.md)。

出现「可用」后，在「密钥管理」勾选允许的模型并签发密钥，立即保存仅显示一次的明文。模型客户端使用 `https://mesh.example.com/v1`。代理须允许流式响应，不能为非幂等请求自动切换上游或自动重发。管理接口和推理接口均不应接入整页缓存。

### 不使用存储桶时

将同次构建的 `bucket/` 五个文件（含来源可信的 `SHA256SUMS`）和从对应节点页面下载的 `worker.json` 放在同一私有目录。用有 sudo 权限的账号在该目录执行；已是 root 时去掉 `sudo`。`--archive .` 让安装器从当前目录自动选择对应架构的包，也可传入单个归档文件路径。沿用同一套菜单、摘要校验和回退逻辑。

```sh
(
  set -eu
  sha256sum -c SHA256SUMS
  sudo sh install.sh --archive . \
    --amd64-sha "$(awk '$2=="mesh-worker-linux-amd64.tar.gz" {print $1}' SHA256SUMS)" \
    --arm64-sha "$(awk '$2=="mesh-worker-linux-arm64.tar.gz" {print $1}' SHA256SUMS)" \
    --armv7-sha "$(awk '$2=="mesh-worker-linux-armv7.tar.gz" {print $1}' SHA256SUMS)" \
    --config-b64 "$(base64 < worker.json | tr -d '\n')"
)
```

非交互部署可把 `sudo sh install.sh --archive` 改成 `sudo sh install.sh --mode docker --archive` 或 `sudo sh install.sh --mode systemd --archive`。额外加 `--check` 只检查归档、程序和传入的配置，不要求 root、不写系统目录，也不检查实际引擎、监听或配对状态。

### 查看和管理 Worker

Docker 模式在节点上用校验过的二进制和许可文件从 `scratch` 构建镜像，不访问镜像仓库。镜像标记由版本号及归档摘要前 16 位组成。容器使用宿主机网络，只监听配置中的 WireGuard IP 和端口，不另开管理端口。配置 `/etc/mesh-worker/worker.json` 和系统 CA 证书只读挂载，身份与数据库保存在宿主机 `/var/lib/mesh-worker/`（属主 `10001:10001`，权限 `0700`）。不要把数据打进镜像，也不要将 Docker 套接字挂给 Worker。

```sh
sudo docker compose -f /etc/mesh-worker/compose.worker.yml ps
sudo docker logs --tail 50 mesh-worker
sudo docker exec mesh-worker /app/mesh-worker --check-ready
```

就绪检查成功时退出码为 0。按需用 `sudo docker stop -t 20 mesh-worker` 停止，`sudo docker start mesh-worker` 启动。二进制模式用 `sudo systemctl status mesh-worker` 和 `sudo journalctl -u mesh-worker -n 50 --no-pager` 查看服务和日志。

### 升级与更换部署方式

同模式升级时保留原容器镜像、编排或 systemd 单元，以便启动失败时恢复。新包校验、配置核对和 Docker 构建都在替换前完成。启动失败时脚本会尝试恢复上次部署及运行状态，不回滚数据库和令牌。若提示 `Rollback incomplete`，保留提示的目录并检查原服务。Docker 只能回退到同样支持 Docker 的版本，不要直接执行旧的纯 systemd 脚本。

安装器拒绝直接覆盖另一种模式。确需更换时，先在中控停用并排空节点，停止原服务并关闭旧自启，按[运维手册](../docs/operations.md)备份配置、身份及完整的最新数据库。维护窗口内将旧服务的安装文件和编排移出原路径，确保没有同名容器或残留启动项。保留原配置，按目标模式还原同一节点状态：Docker 使用上述真实目录和属主；systemd 使用其 `StateDirectory` 和动态用户的私有目录，不能把旧符号链接当成数据。先核对权限和状态，再用目标方式安装。切换前后指纹必须一致，确认心跳、账号快照及未结回执后再启用。不能同时运行两份 Worker 或删除身份后强行重建。

## 4. 在后台使用 SSH，包括 root

SSH 与 Worker 是两条独立通道：浏览器通过 HTTPS/WSS 访问中控，中控再直连指定 WireGuard IP 的 sshd。即使还没装 Worker，也可通过已授权的 SSH 终端进行安装。停用节点保留运维能力。整个 WireGuard 隧道断开时 SSH 也不可用，需使用机器原有的控制台恢复隧道。

- 每个节点用单独的 SSH 密钥对。将公钥按你已有的运维流程授权给节点账号；中控只能使用已获准登录的账号，支持 `root` 或普通用户。节点现有 SSH 策略不允许 root 时，用已获授权的普通用户和 sudo 即可。安装器不会开启 root 登录、改密码或写入 `authorized_keys`。
- 将对应的**专用私钥**保存到 NAS 的 `MESH_SSH_DIR/<节点标识>`（示例 `/etc/workbuddy-mesh/ssh-keys/ningbo`），无扩展名、不用软链接。容器以 `10001:10001` 运行，需能遍历目录并只读访问该文件。使用不带口令的专用密钥文件，权限 `0600`，属主 `10001:10001`。不接受粘贴到网页的私钥，也不存节点密码。密钥不要放在构建目录、Web 静态目录或存储桶。
- 通过节点可信控制台执行 `ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub -E sha256`，核对 `SHA256:...` 这一段。这里是 **sshd 的主机指纹**，与前面的 Worker 证书指纹不同。优先协商 Ed25519；如果主机禁用了该算法，应核对其实际协商的主机密钥。指纹有变更时先独立核实。
- 在节点列表的「SSH」列点设置，勾选允许连接，填用户名、端口、主机指纹并复验**中控管理员密码**。密钥就绪后点「终端」，复验后即可交互。开关默认关闭。票据绑定当前管理员会话和节点，30 秒内只能用一次，终端无输入 15 分钟自动断开。单节点最多 2 个同时连接，整个中控最多 8 个。
- 关闭 SSH、更新 SSH 设置或解绑都会撤销该节点的全部终端和未使用票据；注销只断开当前会话。若需撤销访问，先关 SSH，再撤下专用密钥。后台只审计操作、时间、节点与结果，不记录键盘输入或终端输出。服务器自身仍按原有策略记录系统日志和 shell 历史。

## 5. 更新和回退

- **仅更新 Worker**：`python scripts/package.py --workers-only --version v0.2.2`。将 `dist/v0.2.2-workers/bucket/` 的五个文件一起上传到新版本目录（完整构建则用 `dist/v0.2.2/bucket/`），不要单独替换 `install.sh`。把同次构建的 `release.json` 放到 NAS 固定的版本目录，在 `.env` 同时修改 `MESH_RELEASE_FILE`（宿主机清单绝对路径）和 `MESH_RELEASE_URL`。执行 `docker compose -f compose.center.yml up -d --no-build --pull never --force-recreate`，重新登录即可生成新版命令。该步骤会断开中控中已有的终端，不会自动升级任何节点。
- **逐台更新**：先在后台停用目标节点，等在途请求结束、回执送达，再执行新安装命令；检查版本、心跳和 SSH 后再启用。脚本保留已有配置、节点身份和状态，配置冲突会终止。旧服务替换后若新进程无法启动会尝试恢复；若恢复出错，按脚本提示的备份位置检查。要主动降级，切回旧发布地址和配套本地清单，执行同一部署方式支持的旧版本命令。不要覆盖同一个桶路径的文件。
- **更换中控版本**：先保留旧目录和旧镜像。停止中控并备份整个 `center_data` 卷、`.env` 和单独的 SSH 密钥目录。到新版本解压目录，复制并核对 `.env`，按第 2 节显式构建、启动；不要重复初始化。回退时使用上一版本的编排、镜像、配套清单和兼容的数据卷备份。不要执行删除数据卷的命令。
- **重新配对**：普通解绑要求节点停用、无绑定且已排空。身份丢失或证书到期无法恢复时，使用[废弃节点流程](../docs/operations.md)，再以新身份接入并扫码。废弃不会擦掉离线主机。
- **自动接入升级顺序**：先更新宿主机 helper（需支持 `scope`，检查 `MESH_WG_CENTER_CIDR`），再更新中控和各 Worker。参见[网段配置](../docs/mesh-operations.md)。

## 6. 本地检查

在源码根目录运行 `go test -race ./...`、`go vet ./...`、`pnpm --dir web test`、`pnpm --dir web build`。`python scripts/verify-release.py dist/v0.2.2` 核对归档和校验清单；Linux amd64 普通用户可追加 `--linux-smoke` 运行安装器预检和下述隔离启动检查。Linux amd64 可在 `bucket/` 下运行以下检查，不安装、不重启服务：

```sh
sha256sum -c SHA256SUMS
sh install.sh --check --archive mesh-worker-linux-amd64.tar.gz \
  --amd64-sha "$(awk '$2=="mesh-worker-linux-amd64.tar.gz" {print $1}' SHA256SUMS)"
```

若需在 Linux amd64 验证两个真实进程，解压中控包和该架构的 Worker 包，用普通用户在源码根目录执行：

```sh
unshare -Urn python3 scripts/smoke-linux.py /path/to/center/mesh-center /path/to/mesh-worker /path/to/center/web
```

该检查要求 iproute2 和非特权用户 / 网络命名空间。它只在隔离网络内配置回环地址，使用临时密码、证书和数据，完成网页静态资源、管理员登录、登记、配对、心跳和正常退出检查，不依赖真实 WireGuard、账号或外部 SSH 服务。


### 局域网独立登录

中控 v1.0.1 起可在一门之外启用内网管理。默认关闭。将下列项合并进 `services.center`，保留原来的端口和 `MESH_PUBLIC_ORIGIN`，替换示例 IP 和网段。无需升级 Worker。

```yaml
ports:
  - "192.168.1.20:18783:8082/tcp"
environment:
  MESH_LAN_ORIGIN: "http://192.168.1.20:18783"
  MESH_LAN_CIDR: "192.168.1.0/24"
```

用浏览器直接打开 `MESH_LAN_ORIGIN`，使用现有 Mesh 管理员密码。该地址限私网 IPv4 加显式非 80 端口，不带末尾斜杠。容器监听 `MESH_LAN_LISTEN`（默认 `:8082`），仅允许指定网段的 TCP 对端，默认是管理地址所在的 `/24`。必须保留真实源 IP；不信任转发头。此端口使用明文 HTTP，仅绑定可信局域网地址，勿做公网端口映射。该入口仅提供管理页面与管理接口，静态资源从本地加载，登录会话和一门隔离。移除 `MESH_LAN_ORIGIN` 及对应端口映射即可关闭。

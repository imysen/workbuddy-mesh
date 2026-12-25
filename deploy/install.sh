#!/bin/sh
# Run locally as root on the Linux node. --check never changes system files.
set -eu
umask 077
export LC_ALL=C

fail() { printf '%s\n' "mesh-worker: $*" >&2; exit 1; }
usage() {
    printf '%s\n' \
        'sh install.sh --base-url https://host/version --amd64-sha HEX --arm64-sha HEX [--armv7-sha HEX] --config-b64 BASE64 [--image REF] [--manifest-url URL] [--mode systemd|docker] [--upgrade] [--check]' \
        'sh install.sh --image docker.cnb.cool/org/repo/worker:v0.3.0@sha256:HEX --config-b64 BASE64 [--manifest-url URL] [--mode docker] [--upgrade]' \
        'sh install.sh --archive FILE_OR_DIR --amd64-sha HEX --arm64-sha HEX [--armv7-sha HEX] [--config-b64 BASE64] [--mode systemd|docker] [--check]'
}

base_url= amd64_sha= arm64_sha= armv7_sha= amd64_url= arm64_url= armv7_url= config_b64= archive=
remote_image= manifest_url= center_cert= center_url=
check=0
upgrade=0
mode=

while [ "$#" -gt 0 ]; do
    case "$1" in
        --check) check=1; shift; continue ;;
        --upgrade) upgrade=1; shift; continue ;;
        --help|-h) usage; exit 0 ;;
    esac
    [ "$#" -ge 2 ] || fail "missing value for $1"
    case "$1" in
        --mode)
            case "$2" in
                systemd|binary) mode=systemd ;;
                docker) mode=docker ;;
                *) fail '--mode must be systemd or docker' ;;
            esac ;;
        --base-url) base_url=${2%/} ;;
        --amd64-sha) amd64_sha=$2 ;;
        --arm64-sha) arm64_sha=$2 ;;
        --armv7-sha) armv7_sha=$2 ;;
        --amd64-url) amd64_url=$2 ;;
        --arm64-url) arm64_url=$2 ;;
        --armv7-url) armv7_url=$2 ;;
        --image) remote_image=$2 ;;
        --center-cert) center_cert=$2 ;;
        --center-url) center_url=$2 ;;
        --manifest-url) manifest_url=$2 ;;
        --config-b64) [ -n "$2" ] || fail 'empty config base64'; config_b64=$2 ;;
        --archive) archive=$2 ;;
        *) fail "unknown option: $1" ;;
    esac
    shift 2
done

[ "$(uname -s)" = Linux ] || fail 'only Linux is supported'
# Armbian can boot a 64-bit kernel with an armhf root filesystem.
machine=$(uname -m)
case "$machine" in
    x86_64|amd64) arch=amd64 ;;
    aarch64|arm64|armv7l|armv7|armv8l|armhf)
        abi=
        if command -v dpkg >/dev/null; then
            abi=$(dpkg --print-architecture) || fail '无法识别 ARM 用户空间架构，请检查 dpkg。'
        fi
        case "$abi" in
            armel) fail '不支持 armel，请使用 ARMv7 armhf 或 ARM64 系统。' ;;
            armhf) arch=armv7 ;;
            *) case "$machine" in aarch64|arm64) arch=arm64 ;; *) arch=armv7 ;; esac ;;
        esac ;;
    *) fail "unsupported architecture: $machine (expected amd64, arm64 or armv7)" ;;
esac
case "$arch" in
    amd64) platform=linux/amd64; expected=$amd64_sha; arch_url=$amd64_url ;;
    arm64) platform=linux/arm64; expected=$arm64_sha; arch_url=$arm64_url ;;
    armv7) platform=linux/arm/v7; expected=$armv7_sha; arch_url=$armv7_url ;;
esac
if [ -d "$archive" ]; then archive=${archive%/}/mesh-worker-linux-$arch.tar.gz; fi

check_https_url() {
    case "$1" in
        https://?*) ;;
        *) fail "HTTPS URL is required: $1" ;;
    esac
    case "$1" in *'@'*|*'?'*|*'#'*|*' '*|*"'"*|*'"'*) fail "unexpected characters in URL: $1" ;; esac
}

if [ -n "$remote_image" ]; then
    case "$remote_image" in
        *@sha256:*)
            img_digest=${remote_image##*@sha256:}
            [ "${#img_digest}" -eq 64 ] || fail 'invalid image sha256 digest'
            case "$img_digest" in *[!0-9a-f]*) fail 'invalid image sha256 digest' ;; esac
            case "$remote_image" in *' '*|*"'"*|*'"'*|*';'*|*'$'*|*'`'*) fail 'invalid characters in --image' ;; esac
            ;;
        *) fail '--image must include an immutable @sha256:<64-hex> digest' ;;
    esac
fi
if [ -n "$center_cert$center_url" ]; then
    check_https_url "$center_url"
    [ -n "$center_cert" ] && printf '%s' "$center_cert" | base64 -d | grep -q '^-----BEGIN CERTIFICATE-----' || fail 'invalid Center certificate'
fi
if [ -n "$manifest_url" ]; then
    check_https_url "$manifest_url"
fi
if [ "$check" = 0 ]; then
    [ "$(id -u)" = 0 ] || fail 'run locally as root or use --check'
fi

binary=/usr/local/bin/mesh-worker
ctl=/usr/local/bin/mesh-worker-ctl
unit=/etc/systemd/system/mesh-worker.service
config=/etc/mesh-worker/worker.json
release_env=/etc/mesh-worker/release.env
fingerprint=/var/lib/mesh-worker/certificate.sha256
name=mesh-worker.service
compose=/etc/mesh-worker/compose.worker.yml
state=/var/lib/mesh-worker
container=mesh-worker

installed_mode() {
    if [ -e "$compose" ] || [ -L "$compose" ]; then printf docker
    elif [ -e "$unit" ] || [ -e "$binary" ] || [ -L "$state" ]; then printf systemd
    elif [ -d "$state" ] && [ "$(stat -c %u:%g "$state")" = 10001:10001 ]; then printf docker
    fi
}

choose_mode() {
    default=$(installed_mode)
    if [ -z "$default" ]; then
        if [ -n "$remote_image" ] && [ -z "$expected" ]; then default=docker
        else default=systemd
        fi
    fi
    while :; do
        printf '\n%s\n' '请选择 Worker 部署方式：' >&2
        printf '%s\n' '  1) 二进制 + systemd' '  2) Docker Compose' >&2
        case "$default" in systemd) choice=1 ;; docker) choice=2 ;; esac
        printf '输入 1 或 2，回车使用默认值 [%s]，q 退出：' "$choice" >&2
        IFS= read -r answer || fail '未收到选择，已取消。非交互部署可用 --mode systemd 或 --mode docker。'
        case "${answer:-$choice}" in
            1|binary|systemd) mode=systemd; return ;;
            2|docker) mode=docker; return ;;
            q|Q) exit 0 ;;
            *) printf '%s\n' '请输入 1 或 2。' >&2 ;;
        esac
    done
}

if [ "$check" = 0 ] && [ -z "$mode" ]; then
    if [ "$upgrade" = 1 ]; then
        mode=$(installed_mode)
        [ -n "$mode" ] || fail '未检测到已安装的 Worker，请先完成首次安装。'
    elif [ -t 0 ]; then choose_mode
    elif [ -t 2 ] && ( : </dev/tty ) 2>/dev/null; then choose_mode </dev/tty
    else
        mode=$(installed_mode)
        if [ -z "$mode" ]; then
            if [ -n "$remote_image" ] && [ -z "$expected" ]; then mode=docker; else mode=systemd; fi
        fi
    fi
fi
mode=${mode:-systemd}
# No installer step after the menu needs a terminal (including Docker CLI).
exec </dev/null
printf 'Worker: %s / %s\n' "$arch" "$mode" >&2

use_remote_image=0
if [ "$mode" = docker ] && [ -n "$remote_image" ] && [ -z "$archive" ]; then
    use_remote_image=1
fi

if [ "$use_remote_image" = 0 ]; then
    [ "${#expected}" -eq 64 ] || fail "missing or invalid SHA256 for $arch"
    case "$expected" in *[!0-9a-fA-F]*) fail 'invalid SHA256' ;; esac
    if [ -z "$archive" ]; then
        if [ -n "$arch_url" ]; then
            check_https_url "$arch_url"
        else
            [ -n "$base_url" ] || fail 'an HTTPS --base-url or arch URL is required'
            check_https_url "$base_url"
            arch_url="$base_url/mesh-worker-linux-$arch.tar.gz"
        fi
    elif [ -n "$base_url" ]; then
        fail 'choose --archive or --base-url, not both'
    fi
fi

# On small Armbian boards /tmp is often a RAM disk. Keep archives on disk.
stage_root=/tmp
if { [ -f /etc/armbian-release ] || [ -f /etc/armbian-image-release ]; } && [ -d /var/tmp ] && [ -w /var/tmp ]; then
    stage_root=/var/tmp
fi
stage=$(mktemp -d "$stage_root/mesh-worker.XXXXXXXX")
changed=0
docker_changed=0
created_config=0
was_active=0
was_enabled=0

restore() {
    if [ -f "$1" ]; then
        cp -p "$1" "$2.new.$$" && mv -f "$2.new.$$" "$2"
    else
        rm -f "$2"
    fi
}
rollback_error() {
    rollback_failed=1
    printf 'mesh-worker: %s\n' "$*" >&2
}
finish() {
    result=$?
    trap - EXIT HUP INT TERM
    rollback_failed=0
    if [ "$docker_changed" = 1 ]; then
        set +e
        rollback_docker
    elif [ "$changed" = 1 ]; then
        printf '%s\n' 'Installation failed; restoring previous files and service state.' >&2
        set +e
        systemctl stop "$name" >/dev/null 2>&1 || rollback_error 'Could not stop replacement service.'
        if [ "$was_enabled" = 0 ]; then
            systemctl disable "$name" >/dev/null 2>&1 || rollback_error 'Could not disable replacement service.'
        fi
        files_ready=1
        if ! restore "$stage/previous-worker" "$binary"; then
            files_ready=0
            rollback_error 'Could not restore binary.'
        fi
        if ! restore "$stage/previous-unit" "$unit"; then
            files_ready=0
            rollback_error 'Could not restore unit.'
        fi
        if [ "$created_config" = 1 ]; then
            rm -f "$config" || rollback_error 'Could not remove newly installed configuration.'
        fi
        rm -f "$binary.new.$$" "$unit.new.$$" "$config.new.$$" || rollback_error 'Could not remove staged files.'
        if ! systemctl daemon-reload; then
            files_ready=0
            rollback_error 'Could not reload restored systemd units.'
        fi
        if [ "$files_ready" = 1 ]; then
            if [ "$was_enabled" = 1 ]; then
                systemctl enable "$name" || rollback_error 'Could not re-enable previous service.'
            fi
            if [ "$was_active" = 1 ]; then
                if ! systemctl start "$name" || ! systemctl is-active --quiet "$name"; then
                    rollback_error 'Could not restart previous service.'
                fi
            fi
        fi
    fi
    if [ "$rollback_failed" = 1 ]; then
        printf 'Rollback incomplete. Previous files and staging directory retained at: %s\n' "$stage" >&2
        exit 1
    fi
    rm -rf "$stage"
    exit "$result"
}
trap finish EXIT
trap 'exit 1' HUP INT TERM

# Embedded Docker Compose template used when pulling a pre-built multi-arch registry image directly.
write_registry_compose_template() {
    cat > "$stage/compose.worker.yml" <<'EOF'
name: mesh-worker
services:
  worker:
    image: workbuddy-mesh-worker:local
    container_name: mesh-worker
    labels:
      io.workbuddymesh.managed: worker-v1
    pull_policy: missing
    network_mode: host
    user: "10001:10001"
    restart: unless-stopped
    stop_grace_period: 20s
    read_only: true
    cap_drop: [ALL]
    security_opt: ["no-new-privileges=true"]
    tmpfs:
      - /tmp:rw,nosuid,nodev,noexec,size=16m,uid=10001,gid=10001,mode=0700
    volumes:
      - type: bind
        source: /etc/mesh-worker/worker.json
        target: /etc/mesh-worker/worker.json
        read_only: true
        bind:
          create_host_path: false
      - type: bind
        source: /var/lib/mesh-worker
        target: /var/lib/mesh-worker
        bind:
          create_host_path: false
      - type: bind
        source: /etc/ssl/certs/ca-certificates.crt
        target: /etc/ssl/certs/ca-certificates.crt
        read_only: true
        bind:
          create_host_path: false
    logging:
      driver: json-file
      options:
        max-size: "10m"
        max-file: "3"
EOF
}

write_registry_docker_helper() {
    cat > "$stage/worker-docker.sh" <<'EOF'
#!/bin/sh
mesh_compose() {
    docker compose --env-file "$stage/empty.env" --project-name mesh-worker -f "$compose" "$@"
}
worker_container() {
    found_container=$(docker container ls --all --filter 'name=^/mesh-worker$' --format '{{.ID}}')
}
managed_worker() {
    marker=$(docker inspect --type container --format '{{index .Config.Labels "io.workbuddymesh.managed"}}:{{index .Config.Labels "com.docker.compose.project"}}:{{index .Config.Labels "com.docker.compose.service"}}' "$1") || return 1
    [ "$marker" = 'worker-v1:mesh-worker:worker' ]
}
wait_docker() {
    attempts=0
    while [ "$attempts" -lt 40 ]; do
        status=$(docker inspect --type container --format '{{.State.Status}}:{{.State.Health.Status}}:{{.RestartCount}}' "$container") || return 1
        case "$status" in
            running:healthy:0) return 0 ;;
            running:starting:0|created:starting:0) ;;
            *) printf 'mesh-worker: %s\n' "$status" >&2; return 1 ;;
        esac
        attempts=$((attempts + 1))
        sleep 1
    done
    return 1
}
prepare_docker() {
    created_state=0
    command -v docker >/dev/null || fail '未安装 Docker，请先安装 Docker Engine 和 Compose v2，或选择二进制。'
    unset DOCKER_CONTEXT DOCKER_TLS_VERIFY DOCKER_CERT_PATH COMPOSE_FILE COMPOSE_PROJECT_NAME COMPOSE_PROFILES COMPOSE_ENV_FILES BUILDX_BUILDER BUILDKIT_HOST
    export DOCKER_HOST=unix:///var/run/docker.sock
    cd /
    : > "$stage/empty.env"
    docker compose version >/dev/null || fail '需要 Docker Compose v2（docker compose）。'
    [ "$(docker info --format '{{.OSType}}')" = linux ] || fail '请确认本机 Docker Engine 正在运行。'
    if command -v systemctl >/dev/null && systemctl is-active --quiet "$name" 2>/dev/null; then
        fail 'systemd Worker 正在运行，已取消以避免双实例。'
    fi
    [ ! -L "$state" ] && [ ! -L "$compose" ] && [ ! -L "$config" ] || fail 'Docker 路径不能是符号链接，请检查已有安装。'
    worker_container || fail '无法查询本机容器。'
    prior=$found_container
    if [ -n "$prior" ]; then
        [ -f "$compose" ] && managed_worker "$prior" || fail '同名容器不属于本安装器，已保留。'
        previous_running=$(docker inspect -f '{{.State.Running}}' "$prior") || fail '无法核对已有容器的状态。'
        if [ "$previous_running" = true ]; then was_active=1; fi
    fi
    if [ -e "$compose" ]; then
        [ -f "$compose" ] && [ -f "$config" ] && [ -f "$state/identity.pem" ] && [ -f "$state/worker.db" ] || fail '已有部署缺少配置、身份或数据库，请先恢复备份。'
        cp -p "$compose" "$stage/previous-compose"
        mesh_compose config --quiet
        if [ -n "$prior" ]; then
            old_image=$(mesh_compose config --images) || fail '无法核对旧镜像。'
            previous_id=$(docker inspect -f '{{.Image}}' "$prior") || fail '无法读取原容器镜像。'
            [ "$(docker image inspect --format '{{.Id}}' "$old_image")" = "$previous_id" ] || fail '原镜像未保留或标签已改变，无法安全回退。'
        fi
    fi
    ca=
    for path in /etc/ssl/certs/ca-certificates.crt /etc/pki/tls/certs/ca-bundle.crt /etc/ssl/ca-bundle.pem /etc/ssl/cert.pem; do
        if [ -s "$path" ]; then ca=$path; break; fi
    done
    [ -n "$ca" ] || fail '未找到系统 CA 证书，请先安装 ca-certificates。'
    if [ -e "$state" ]; then
        [ -d "$state" ] && [ "$(stat -c %u:%g "$state")" = 10001:10001 ] || fail '节点目录不属于容器用户 10001:10001，已保留原目录。'
    fi
    image="$remote_image"
    echo "正在拉取 Worker 镜像（$arch）…" >&2
    docker pull --platform "$platform" "$image" || fail '拉取镜像失败，原服务未动。'
    sed -e "/^    image: workbuddy-mesh-worker:local$/i\\    platform: $platform" \
        -e "s|image: workbuddy-mesh-worker:local|image: $image|" \
        -e "s|source: /etc/ssl/certs/ca-certificates.crt|source: $ca|" \
        "$stage/compose.worker.yml" > "$stage/next-compose.yml"
    docker compose --env-file "$stage/empty.env" --project-name mesh-worker -f "$stage/next-compose.yml" config --quiet
}
start_docker() {
    if [ ! -d "$state" ]; then
        mkdir -m 0700 "$state"
        created_state=1
        chown 10001:10001 "$state"
    fi
    install -m 0644 "$stage/next-compose.yml" "$compose.new.$$"
    mv -f "$compose.new.$$" "$compose"
    mesh_compose up --detach --force-recreate --no-build --pull never worker
    wait_docker || fail '容器启动失败，请检查 WireGuard 地址和 docker logs mesh-worker。'
}
rollback_docker() {
    printf '%s\n' '正在恢复上次 Docker 部署。' >&2
    worker_container || { rollback_error 'Could not inspect replacement container.'; return; }
    current=$found_container
    if [ -n "$current" ] && [ "$current" != "$prior" ]; then
        if ! managed_worker "$current" || [ "$(docker inspect -f '{{.Config.Image}}' "$current")" != "$image" ]; then
            rollback_error 'Unexpected replacement container, refusing to remove it.'
            return
        fi
        docker logs --tail 8 "$current" >&2 || :
        docker stop --time 20 "$current" >/dev/null && docker rm "$current" >/dev/null || { rollback_error 'Could not remove replacement container.'; return; }
    fi
    rm -f "$compose.new.$$" "$config.new.$$"
    restore "$stage/previous-compose" "$compose" || { rollback_error 'Could not restore Compose file.'; return; }
    if [ "$created_config" = 1 ] && [ ! -f "$state/identity.pem" ]; then rm -f "$config"; fi
    if [ "$created_state" = 1 ]; then rmdir "$state" 2>/dev/null || :; fi
    if [ "$was_active" = 1 ]; then
        mesh_compose up -d --no-build --pull never worker && wait_docker || rollback_error 'Could not restart previous container.'
    elif [ -n "$prior" ] && [ "$current" != "$prior" ]; then
        mesh_compose create --no-build --pull never worker || rollback_error 'Could not restore stopped container.'
    fi
}
EOF
}

write_ctl_helper() {
    cat > "$stage/mesh-worker-ctl" <<'EOF'
#!/bin/sh
# WorkBuddy Mesh Worker local helper: status / logs / upgrade
set -eu
export LC_ALL=C

fail() { printf '%s\n' "mesh-worker-ctl: $*" >&2; exit 1; }
config=/etc/mesh-worker/worker.json
compose=/etc/mesh-worker/compose.worker.yml
release_env=/etc/mesh-worker/release.env
unit=/etc/systemd/system/mesh-worker.service
binary=/usr/local/bin/mesh-worker
fingerprint=/var/lib/mesh-worker/certificate.sha256

detect_mode() {
    if [ -f "$compose" ]; then printf docker
    elif [ -f "$unit" ] || [ -x "$binary" ]; then printf systemd
    else printf unknown
    fi
}

cmd=${1:-status}
shift || true

case "$cmd" in
    status)
        m=$(detect_mode)
        printf 'Mode: %s\n' "$m"
        if [ -s "$fingerprint" ]; then printf 'Fingerprint: %s\n' "$(cat "$fingerprint")"; fi
        if [ -f "$release_env" ]; then cat "$release_env"; fi
        if [ "$m" = docker ]; then
            docker compose -f "$compose" ps
            docker exec mesh-worker /app/mesh-worker --version 2>/dev/null || true
        elif [ "$m" = systemd ]; then
            systemctl status mesh-worker.service --no-pager || true
            "$binary" --version 2>/dev/null || true
        else
            fail 'Worker is not installed.'
        fi
        ;;
    logs)
        lines=${1:-50}
        m=$(detect_mode)
        if [ "$m" = docker ]; then
            docker logs --tail "$lines" mesh-worker
        elif [ "$m" = systemd ]; then
            journalctl -u mesh-worker.service -n "$lines" --no-pager
        else
            fail 'Worker is not installed.'
        fi
        ;;
    upgrade)
        [ "$(id -u)" = 0 ] || fail 'please run as root (sudo mesh-worker-ctl upgrade)'
        force=0
        if [ "${1:-}" = --force ]; then force=1; shift; fi
        target_mode=
        if [ "$#" -eq 2 ] && [ "$1" = --mode ]; then target_mode=$2; shift 2; fi
        [ "$#" = 0 ] || fail 'use upgrade [--force] [--mode docker|systemd]; activate versions from Center'
        cert=/etc/mesh-worker/center.crt
        identity=/var/lib/mesh-worker/identity.pem
        [ -s "$cert" ] && [ -s /etc/mesh-worker/center.url ] || fail 'reinstall once with the Center command to enable pinned upgrades'
        url=$(cat /etc/mesh-worker/center.url)
        tmp=$(mktemp -d /tmp/mesh-ctl.XXXXXXXX)
        trap 'rm -rf "$tmp"' EXIT
        curl --disable --fail --silent --show-error --proto '=https' --noproxy '*' \
            --connect-timeout 8 --max-time 20 --cacert "$cert" --cert "$identity" --key "$identity" \
            "$url/internal/v1/release" -o "$tmp/latest.json"
        if command -v python3 >/dev/null 2>&1; then
            python3 - "$tmp/latest.json" > "$tmp/parsed.env" <<'PY'
import json, shlex, sys
d = json.load(open(sys.argv[1], encoding='utf-8'))
def emit(k, v):
    if v:
        print(f"{k}={shlex.quote(str(v))}")
emit("VER", d.get("version", ""))
emit("SCRIPT_URL", d.get("scriptUrl", ""))
emit("SCRIPT_SHA", d.get("scriptSha256") or d.get("script", ""))
dk = d.get("docker") or {}
emit("WORKER_IMAGE", dk.get("workerImage", ""))
bn = d.get("binary") or {}
emit("AMD64_URL", bn.get("amd64Url", ""))
emit("AMD64_SHA", bn.get("amd64Sha256") or d.get("amd64", ""))
emit("ARM64_URL", bn.get("arm64Url", ""))
emit("ARMV7_URL", bn.get("armv7Url", ""))
emit("ARM64_SHA", bn.get("arm64Sha256") or d.get("arm64", ""))
emit("ARMV7_SHA", bn.get("armv7Sha256") or d.get("armv7", ""))
PY
        elif command -v jq >/dev/null 2>&1; then
            jq -r '
                "VER=" + ((.version // "") | @sh),
                "SCRIPT_URL=" + ((.scriptUrl // "") | @sh),
                "SCRIPT_SHA=" + ((.scriptSha256 // .script // "") | @sh),
                "WORKER_IMAGE=" + ((.docker.workerImage // "") | @sh),
                "AMD64_URL=" + ((.binary.amd64Url // "") | @sh),
                "AMD64_SHA=" + ((.binary.amd64Sha256 // .amd64 // "") | @sh),
                "ARM64_URL=" + ((.binary.arm64Url // "") | @sh),
                "ARMV7_URL=" + ((.binary.armv7Url // "") | @sh),
                "ARM64_SHA=" + ((.binary.arm64Sha256 // .arm64 // "") | @sh),
                "ARMV7_SHA=" + ((.binary.armv7Sha256 // .armv7 // "") | @sh)
            ' "$tmp/latest.json" > "$tmp/parsed.env"
        else
            fail 'python3 or jq is required to parse latest.json'
        fi
        # shellcheck disable=SC1091
        . "$tmp/parsed.env"
        [ -n "${SCRIPT_URL:-}" ] || fail 'latest.json missing scriptUrl'
        [ -n "${SCRIPT_SHA:-}" ] || fail 'latest.json missing scriptSha256'
        if [ "$force" = 0 ] && [ -n "${VER:-}" ]; then
            current_mode=$(detect_mode)
            case "$current_mode" in
                systemd) current=$("$binary" --version 2>/dev/null || true) ;;
                docker) current=$(docker exec mesh-worker /app/mesh-worker --version 2>/dev/null || true) ;;
                *) current= ;;
            esac
            if [ "$current" = "$VER" ]; then
                printf 'Worker %s already installed. Use upgrade --force to reinstall.\n' "$VER"
                exit 0
            fi
            # Compare stable and alpha/beta/rc versions with the same ordering as CNB.
            if [ -n "$current" ] && ! awk -v current="$current" -v target="$VER" '
                function parse(v, parts, count) {
                    if (v !~ /^v[0-9]+[.][0-9]+[.][0-9]+(-(alpha|beta|rc)[.][0-9]+)?$/) exit 1
                    count=split(substr(v,2),parts,/[.-]/)
                    parts[4]=(count==3 ? 4 : parts[4]=="rc" ? 3 : parts[4]=="beta" ? 2 : 1)
                }
                BEGIN {
                    parse(current,a); parse(target,b)
                    for(i=1;i<=5;i++) if(a[i]+0!=b[i]+0) exit (a[i]+0>b[i]+0)
                }'; then
                fail 'Refusing an implicit downgrade. Use upgrade --force to roll back.'
            fi
        fi
        printf 'Upgrading mesh-worker to %s ...\n' "${VER:-unknown}"
        curl --fail --silent --show-error --proto '=https' --proto-redir '=https' --location \
            --max-redirs 3 --connect-timeout 15 --max-time 90 "$SCRIPT_URL" -o "$tmp/install.sh"
        printf '%s  %s\n' "$SCRIPT_SHA" "$tmp/install.sh" | sha256sum -c -
        set -- "$tmp/install.sh" --upgrade
        [ -n "$target_mode" ] && set -- "$@" --mode "$target_mode"
        [ -n "${WORKER_IMAGE:-}" ] && set -- "$@" --image "$WORKER_IMAGE"
        [ -n "${AMD64_URL:-}" ] && set -- "$@" --amd64-url "$AMD64_URL"
        [ -n "${AMD64_SHA:-}" ] && set -- "$@" --amd64-sha "$AMD64_SHA"
        [ -n "${ARM64_URL:-}" ] && set -- "$@" --arm64-url "$ARM64_URL"
        [ -n "${ARMV7_URL:-}" ] && set -- "$@" --armv7-url "$ARMV7_URL"
        [ -n "${ARM64_SHA:-}" ] && set -- "$@" --arm64-sha "$ARM64_SHA"
        [ -n "${ARMV7_SHA:-}" ] && set -- "$@" --armv7-sha "$ARMV7_SHA"
        sh "$@"
        ;;
    *)
        printf '%s\n' 'Usage: mesh-worker-ctl {status|logs [N]|upgrade [--force] [--mode docker|systemd]}' >&2
        exit 1
        ;;
esac
EOF
}

if [ "$use_remote_image" = 0 ]; then
    if [ -z "$archive" ]; then
        archive=$stage/package.tar.gz
        echo "正在下载 $arch Worker 安装包…" >&2
        curl --fail --silent --show-error --proto '=https' --proto-redir '=https' --location \
            --max-redirs 3 --connect-timeout 15 --max-time 180 --output "$archive" \
            "$arch_url"
    else
        [ -f "$archive" ] || fail 'package not found'
        cp -- "$archive" "$stage/package.tar.gz"
        archive=$stage/package.tar.gz
    fi
    [ -f "$archive" ] || fail 'package not found'
    actual=$(sha256sum < "$archive")
    [ "${actual%% *}" = "$(printf '%s' "$expected" | tr 'A-F' 'a-f')" ] || fail 'SHA256 mismatch'
    # Never unpack directory trees or permissions from a remote archive.
    case "$mode" in
        docker) items='mesh-worker Dockerfile.worker worker.dockerignore compose.worker.yml worker-docker.sh' ;;
        systemd) items='mesh-worker mesh-worker.service' ;;
    esac
    for item in $items; do
        tar -xzOf "$archive" -- "$item" > "$stage/$item"
        [ -s "$stage/$item" ] || fail "missing or empty $item"
    done
    chmod 0700 "$stage/mesh-worker"
else
    write_registry_compose_template
    write_registry_docker_helper
fi

config_source=
if [ -n "$config_b64" ]; then
    config_source=$stage/worker.json
    printf '%s' "$config_b64" | base64 -d > "$config_source" || fail 'invalid config base64'
    # The registry image validates this bind mount as uid 10001 inside a private staging directory.
    chmod 0644 "$config_source"
fi

if [ "$check" = 0 ]; then
    exec 9>/run/mesh-worker-install.lock
    flock -n 9 || fail 'another installation is in progress'
    installed=$(installed_mode)
    if [ -n "$installed" ] && [ "$installed" != "$mode" ]; then
        fail "已有 $installed 安装。为保护节点身份，不能直接切换到 $mode。请先停用并按迁移说明处理。"
    fi
    if [ -f "$state/worker.db" ] && [ ! -s "$state/identity.pem" ]; then
        fail '节点已存在数据库但身份文件丢失，请先恢复备份，不能自动生成新证书。'
    fi
    if [ "$mode" = systemd ]; then
        command -v systemctl >/dev/null || fail '需要 systemd，请检查环境或选择 Docker。'
    elif [ -e "$unit" ] || [ -e "$binary" ]; then
        fail '发现 systemd 的服务文件或程序，已取消 Docker 安装。'
    fi
    if [ -L "$config" ] || [ -L /etc/mesh-worker ]; then fail 'unexpected configuration symlink'; fi
    if [ -f "$config" ]; then
        if [ -n "$config_source" ] && [ "$use_remote_image" = 1 ]; then
            cmp -s "$config" "$config_source" || fail '已有配置与引导不一致，请核对节点身份后再安装'
        fi
        if [ -n "$config_source" ] && [ "$use_remote_image" = 0 ]; then
            "$stage/mesh-worker" --check-config --config "$config" --compare-config "$config_source" >/dev/null ||
                fail "configuration mismatch or invalid configuration; leaving $config and service unchanged"
        fi
        config_source=$config
        printf 'Keeping existing %s\n' "$config"
    elif [ -e "$config" ] || [ -L "$config" ]; then
        fail "invalid configuration path: $config"
    elif [ -z "$config_source" ]; then
        fail '--config-b64 required for first install'
    fi
fi

if [ "$use_remote_image" = 0 ]; then
    if [ -n "$config_source" ]; then
        checked=$("$stage/mesh-worker" --check-config --config "$config_source") || fail 'invalid worker configuration'
        case "$checked" in *' stateDir=/var/lib/mesh-worker') ;; *) fail 'installer requires stateDir=/var/lib/mesh-worker' ;; esac
    fi
    version=$("$stage/mesh-worker" --version)
    printf 'Verified mesh-worker %s (%s, %s)\n' "$version" "$arch" "$mode"
    if [ "$mode" = docker ]; then sh -n "$stage/worker-docker.sh" || fail 'invalid Docker helper'; fi
    if [ "$check" = 1 ]; then exit 0; fi
else
    if [ "$check" = 1 ]; then
        sh -n "$stage/worker-docker.sh" || fail 'invalid Docker helper'
        printf 'Verified registry image reference %s (%s, docker, %s)\n' "$remote_image" "$arch" "$platform"
        exit 0
    fi
fi

# Keep the persistent identity outside of the installation transaction.
if [ "$mode" = docker ]; then
    # shellcheck disable=SC1091
    . "$stage/worker-docker.sh"
    prepare_docker
    if [ "$use_remote_image" = 1 ]; then
        checked=$(docker run --rm --platform "$platform" --network=none -v "$config_source:/tmp/worker.json:ro" "$remote_image" --check-config --config /tmp/worker.json) || fail 'invalid worker configuration'
        case "$checked" in *' stateDir=/var/lib/mesh-worker') ;; *) fail 'installer requires stateDir=/var/lib/mesh-worker' ;; esac
        version=$(docker run --rm --platform "$platform" --network=none "$remote_image" --version)
        printf 'Verified mesh-worker %s (%s, docker-registry)\n' "$version" "$arch"
    fi
else
    if systemctl is-active --quiet "$name"; then was_active=1; fi
    if systemctl is-enabled --quiet "$name"; then was_enabled=1; fi
    if [ -f "$binary" ]; then cp -p "$binary" "$stage/previous-worker"; fi
    if [ -f "$unit" ]; then cp -p "$unit" "$stage/previous-unit"; fi
    if [ ! -d /usr/local/bin ]; then install -d -m 0755 /usr/local/bin; fi
fi

if [ ! -d /etc/mesh-worker ]; then install -d -m 0755 /etc/mesh-worker; fi
if [ ! -d /usr/local/bin ]; then install -d -m 0755 /usr/local/bin; fi
if [ "$mode" = docker ]; then docker_changed=1; else changed=1; fi
if [ "$config_source" != "$config" ]; then
    install -m 0644 "$config_source" "$config.new.$$"
    ln "$config.new.$$" "$config"
    created_config=1
    rm -f "$config.new.$$"
fi

if [ "$mode" = docker ]; then
    start_docker
else
    install -m 0755 "$stage/mesh-worker" "$binary.new.$$"
    install -m 0644 "$stage/mesh-worker.service" "$unit.new.$$"
    mv -f "$binary.new.$$" "$binary"
    mv -f "$unit.new.$$" "$unit"
    systemctl daemon-reload
    systemctl enable "$name"
    systemctl restart "$name"
    systemctl is-active --quiet "$name" || fail 'worker not active; check WireGuard and journalctl -u mesh-worker'
fi

[ -s "$fingerprint" ] || fail 'missing node fingerprint'
pin=$(cat "$fingerprint")
case "$pin" in *[!0-9a-f]*) fail 'invalid node fingerprint' ;; esac
[ "${#pin}" -eq 64 ] || fail 'invalid node fingerprint'

# Install local management shortcut and persist manifest URL (no secrets).
if [ -n "$center_cert" ]; then
    printf '%s' "$center_cert" | base64 -d > /etc/mesh-worker/center.crt.new
    printf '%s\n' "$center_url" > /etc/mesh-worker/center.url.new
    mv /etc/mesh-worker/center.crt.new /etc/mesh-worker/center.crt
    mv /etc/mesh-worker/center.url.new /etc/mesh-worker/center.url
fi
write_ctl_helper
install -m 0755 "$stage/mesh-worker-ctl" "$ctl.new.$$"
mv -f "$ctl.new.$$" "$ctl"
if [ -n "$manifest_url" ]; then
    printf 'MANIFEST_URL=%s\n' "$manifest_url" > "$release_env.new.$$"
    chmod 0644 "$release_env.new.$$"
    mv -f "$release_env.new.$$" "$release_env"
fi

changed=0
docker_changed=0
printf 'mesh-worker started. Confirm this node certificate SHA-256 in Center:\n%s\n' "$pin"

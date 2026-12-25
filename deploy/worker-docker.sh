#!/bin/sh
# Sourced from the SHA-256 verified release by install.sh. No systemd dependency.
# Use the local Linux engine only: the private address and data paths are local.
# dash propagates the original EXIT status through shell functions wrapped in
# $(...) or (...). Keep rollback commands in this shell and capture docker directly.
mesh_compose() {
    docker compose --env-file "$stage/empty.env" --project-name mesh-worker -f "$compose" "$@"
}

# Confirm ownership before touching an existing container, including on rollback.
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
    case "$version" in *[!a-zA-Z0-9._+-]*|'') fail 'invalid image version' ;; esac
    tag=$(printf '%s' "$version" | tr '+' '-')
    image="workbuddy-mesh-worker:$tag-$(printf '%.16s' "${actual%% *}")"
    sed -e "/^    image: workbuddy-mesh-worker:local$/i\\    platform: $platform" \
        -e "s|image: workbuddy-mesh-worker:local|image: $image|" \
        -e "s|source: /etc/ssl/certs/ca-certificates.crt|source: $ca|" \
        "$stage/compose.worker.yml" > "$stage/next-compose.yml"
    docker compose --env-file "$stage/empty.env" --project-name mesh-worker -f "$stage/next-compose.yml" config --quiet
    # Only the verified binary and notices enter the build context. No node data.
    ctx=$stage/image
    mkdir "$ctx"
    install -m 0555 "$stage/mesh-worker" "$ctx/mesh-worker"
    install -m 0644 "$stage/Dockerfile.worker" "$ctx/Dockerfile.worker"
    install -m 0644 "$stage/worker.dockerignore" "$ctx/.dockerignore"
    tar -tzf "$archive" > "$stage/members"
    while IFS= read -r member; do
        case "$member" in
            LICENSE-Mesh|LICENSE-Go|LICENSE-workbuddy2api-panel|THIRD_PARTY_NOTICES.md|licenses/go/*) ;;
            *) continue ;;
        esac
        case "$member" in *..*|*[!a-zA-Z0-9_./@+-]*) fail 'invalid license path' ;; esac
        mkdir -p "$ctx/$(dirname "$member")"
        tar -xzOf "$archive" -- "$member" > "$ctx/$member"
    done < "$stage/members"
    chmod -R a+rX "$ctx"
    docker build --platform "$platform" --pull=false --network=none --tag "$image" --file "$ctx/Dockerfile.worker" "$ctx" || fail '镜像构建失败，原服务未动。'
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
    # Only remove a directory made by this attempt, and only if still empty.
    # A failed first launch must not lock an uninitialized node into Docker.
    if [ "$created_state" = 1 ]; then rmdir "$state" 2>/dev/null || :; fi
    if [ "$was_active" = 1 ]; then
        mesh_compose up -d --no-build --pull never worker && wait_docker || rollback_error 'Could not restart previous container.'
    elif [ -n "$prior" ] && [ "$current" != "$prior" ]; then
        mesh_compose create --no-build --pull never worker || rollback_error 'Could not restore stopped container.'
    fi
}

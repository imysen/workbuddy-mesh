#!/bin/sh
set -eu
umask 077
fail(){ echo "$1" >&2; exit 1; }
[ "$(id -u)" = 0 ] || fail '请在节点宿主机以 root 运行，或使用已获授权的 sudo。'
[ "$(uname -s)" = Linux ] && [ -d /run/systemd/system ] || fail '仅支持使用 systemd 的 Linux 宿主机'
mesh_mode=${1:-systemd}
case "$mesh_mode" in systemd|docker) ;; *) fail '部署方式必须为 systemd 或 docker' ;; esac
if [ "$mesh_mode" = docker ]; then
  docker compose version >/dev/null 2>&1 || fail '请先安装 Docker Engine 和 Compose v2，或重跑并选择 1。'
fi
PATH="$PATH:/usr/sbin:/sbin"
command -v sshd >/dev/null || fail '请先安装并配置 OpenSSH server'
policy=$(sshd -T -C user=root,host={{center}},addr={{center}}) || fail 'sshd 配置检查失败'
printf '%s\n' "$policy" | grep -Eq '^permitrootlogin (yes|without-password|prohibit-password)$' || fail 'sshd 不允许 root 公钥登录，请管理员核对策略后重试'
printf '%s\n' "$policy" | grep -qx 'pubkeyauthentication yes' || fail 'sshd 未开启公钥登录'
armbian=0
if [ -f /etc/armbian-release ] || [ -f /etc/armbian-image-release ]; then
  armbian=1
  case "$(uname -m)" in
    aarch64|arm64|armv7l|armv7|armv8l|armhf)
      case "$(dpkg --print-architecture)" in
        armhf|arm64) ;;
        *) fail 'Armbian 需要 armhf 或 arm64 用户空间，请检查 dpkg --print-architecture。' ;;
      esac ;;
    x86_64|amd64) ;;
    *) fail '当前 Armbian 架构不受支持，需要 ARMv7、ARM64 或 amd64。' ;;
  esac
fi
ca_bundle=/etc/ssl/certs/ca-certificates.crt
ensure_tools() (
  userspace=${1:-0}
  set --
  if command -v apt-get >/dev/null; then pm=apt-get; ip_pkg=iproute2
  elif command -v dnf >/dev/null; then pm=dnf; ip_pkg=iproute
  elif command -v yum >/dev/null; then pm=yum; ip_pkg=iproute
  else pm=; ip_pkg=iproute
  fi
  command -v wg >/dev/null && command -v wg-quick >/dev/null || set -- "$@" wireguard-tools
  command -v ip >/dev/null || set -- "$@" "$ip_pkg"
  command -v curl >/dev/null || set -- "$@" curl
  tools='wg wg-quick ip curl'
  if [ "$userspace" = 1 ]; then
    command -v wireguard-go >/dev/null || set -- "$@" wireguard-go
    command -v timeout >/dev/null || set -- "$@" coreutils
    tools="$tools wireguard-go timeout"
  fi
  if [ "$armbian" = 1 ]; then
    [ -s "$ca_bundle" ] || set -- "$@" ca-certificates
    command -v flock >/dev/null || set -- "$@" util-linux
    command -v tar >/dev/null || set -- "$@" tar
    command -v gzip >/dev/null || set -- "$@" gzip
    tools="$tools flock tar gzip"
    if ! command -v python3 >/dev/null; then
      command -v jq >/dev/null || set -- "$@" jq
      tools="$tools jq"
    fi
  fi
  [ "$#" -gt 0 ] || exit 0
  [ -n "$pm" ] || fail "缺少依赖：$*。未找到 apt-get、dnf 或 yum，请手动安装后重跑原命令。"
  packages=$*
  echo "使用 $pm 安装缺失依赖：$packages"
  umask 022
  run_pm() {
    if [ "$pm" != apt-get ]; then "$pm" "$@" </dev/null; return; fi
    # apt update uses a separate lists lock, not covered by DPkg::Lock::Timeout.
    attempts=0
    while :; do
      if output=$(LC_ALL=C apt-get "$@" </dev/null 2>&1); then
        printf '%s\n' "$output"
        return 0
      fi
      case "$output" in
        *'Could not get lock '*|*'Unable to acquire the dpkg frontend lock'*|*'Unable to lock directory '*) ;;
        *) printf '%s\n' "$output" >&2; return 1 ;;
      esac
      [ "$attempts" -lt 24 ] || fail 'APT 锁等待超时（120 秒），请等待其他包管理任务结束后重试。'
      attempts=$((attempts + 1))
      echo "APT 被占用，5 秒后重试（$attempts/24）…" >&2
      sleep 5
    done
  }
  if [ "$pm" = apt-get ]; then
    export DEBIAN_FRONTEND=noninteractive
    run_pm update || fail '更新软件源失败，请检查网络和软件源后重跑原命令。'
  fi
  # Avoid pulling unrelated kernel/DKMS recommendations on board-specific images.
  if [ "$armbian" = 1 ] && [ "$pm" = apt-get ]; then set -- --no-install-recommends "$@"; fi
  if ! run_pm install -y "$@"; then
    if [ "$packages" = wireguard-go ]; then fail '安装 wireguard-go 失败，请检查网络和软件源是否提供当前架构的软件包，或手动安装 wireguard-go 后重试。'; fi
    fail "安装 $packages 失败，请检查网络和已启用的软件源后重跑原命令。"
  fi
  if [ "$armbian" = 1 ] && [ ! -s "$ca_bundle" ]; then fail '安装后仍缺少系统 CA 证书，请检查 ca-certificates。'; fi
  for tool in $tools; do
    command -v "$tool" >/dev/null || fail "安装后仍找不到 $tool，请检查安装结果和 PATH 后重跑原命令。"
  done
)
ensure_tools
# Test the same userspace fallback that wg-quick@wg0 will use at boot.
check_wireguard() (
  wg show wg0 public-key >/dev/null 2>&1 && exit 0
  if ip link show dev wg0 >/dev/null 2>&1; then fail '已有非 WireGuard 接口 wg0，拒绝接管。'; fi
  probe=meshwg$$
  if ip link show dev "$probe" >/dev/null 2>&1 || [ -e "/var/run/wireguard/$probe.sock" ]; then
    fail "临时接口 $probe 已被占用，请重试。"
  fi
  if reason=$(LC_ALL=C ip link add dev "$probe" type wireguard 2>&1); then
    trap 'ip link del dev "$probe"; exit 1' HUP INT TERM
    ip link del dev "$probe" || fail "无法删除临时接口 $probe，已停止接入。"
    trap - HUP INT TERM
    exit 0
  fi
  # Linux wg-quick does not fall back if the kernel module is already present.
  case "$reason" in
    *'Operation not permitted'*|*'Permission denied'*|*'File exists'*) fail "创建 WireGuard 接口失败，请检查宿主机网络管理权限或接口冲突：$reason" ;;
  esac
  [ ! -e /sys/module/wireguard ] || fail "WireGuard 内核模块已加载但无法创建接口，请检查宿主机内核和权限：$reason"
  if [ ! -c /dev/net/tun ] && command -v modprobe >/dev/null; then modprobe tun 2>/dev/null || :; fi
  [ -c /dev/net/tun ] && [ -r /dev/net/tun ] && [ -w /dev/net/tun ] ||
    fail '内核 WireGuard 不可用且无法访问 /dev/net/tun，请启用 TUN、检查宿主机权限或更换内核。未写入节点配置。'
  echo '原生 WireGuard 不可用，正在检查 wireguard-go 用户态隧道…'
  ensure_tools 1
  unset WG_QUICK_USERSPACE_IMPLEMENTATION WG_PROCESS_FOREGROUND
  scratch=$(mktemp -d /run/mesh-wg.XXXXXX)
  test_cfg="$scratch/$probe.conf"
  cleanup_probe() {
    trap - EXIT HUP INT TERM
    if ip link show dev "$probe" >/dev/null 2>&1; then
      timeout -k 2 5 wg-quick down "$test_cfg" >/dev/null 2>&1 || ip link del dev "$probe" >/dev/null 2>&1 || :
    fi
    rm -f "$test_cfg"
    rmdir "$scratch"
    if ip link show dev "$probe" >/dev/null 2>&1; then fail "无法清理临时隧道 $probe，已停止接入。"; fi
  }
  trap cleanup_probe EXIT
  trap 'exit 1' HUP INT TERM
  # No private key, addresses, routes, DNS or peers in this temporary config.
  printf '%s\n' '[Interface]' >"$test_cfg"
  timeout -k 2 15 wg-quick up "$test_cfg" && timeout -k 2 5 wg show "$probe" public-key >/dev/null 2>&1 ||
    fail 'wireguard-go 隧道验证失败，请检查 TUN 权限、wireguard-go 与系统的兼容性及 wg-quick 版本。未写入节点配置。'
  cleanup_probe
  echo 'wireguard-go 用户态隧道验证通过。'
)
check_wireguard
install -d -m 700 /etc/wireguard /root/.ssh
cfg=/etc/wireguard/wg0.conf
keys=/root/.ssh/authorized_keys
[ ! -L "$cfg" ] && [ ! -L "$keys" ] || fail '配置路径不能为符号链接'
tmp=$(mktemp /etc/wireguard/.mesh.XXXXXX)
trap 'rm -f "$tmp"' EXIT
cat >"$tmp" <<'WGCONF'
{{conf}}
WGCONF
if [ -e "$cfg" ]; then cmp -s "$tmp" "$cfg" || fail '检测到其他 wg0 配置，已停止，请改用手工接入';else
  ! ip link show wg0 >/dev/null 2>&1 || fail '已有 wg0，拒绝接管'
  ln "$tmp" "$cfg"
fi
systemctl enable --now wg-quick@wg0
wg show wg0 public-key | grep -Fxq '{{nodekey}}' || fail '实际 wg0 身份与配置不一致'
{{ddns}}
touch "$keys"; chmod 600 "$keys"
line='from="{{center}}",no-agent-forwarding,no-port-forwarding,no-X11-forwarding,no-user-rc {{ssh}} mesh-{{id}}'
grep -Fxq "$line" "$keys" || printf '\n%s\n' "$line" >>"$keys"
{{install}}
echo '安装完成，请在中控点击验证宿主机并绑定。'

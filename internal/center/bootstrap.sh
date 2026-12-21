#!/bin/sh
set -eu
umask 077
fail(){ echo "$1" >&2; exit 1; }
[ "$(id -u)" = 0 ] || fail '请在节点宿主机以 root 运行，或使用已获授权的 sudo。'
[ "$(uname -s)" = Linux ] && [ -d /run/systemd/system ] || fail '仅支持使用 systemd 的 Linux 宿主机'
PATH="$PATH:/usr/sbin:/sbin"
command -v sshd >/dev/null || fail '请先安装并配置 OpenSSH server'
policy=$(sshd -T -C user=root,host={{center}},addr={{center}}) || fail 'sshd 配置检查失败'
printf '%s\n' "$policy" | grep -Eq '^permitrootlogin (yes|without-password|prohibit-password)$' || fail 'sshd 不允许 root 公钥登录，请管理员核对策略后重试'
printf '%s\n' "$policy" | grep -qx 'pubkeyauthentication yes' || fail 'sshd 未开启公钥登录'
ensure_tools() (
  set --
  if command -v apt-get >/dev/null; then pm=apt-get; ip_pkg=iproute2
  elif command -v dnf >/dev/null; then pm=dnf; ip_pkg=iproute
  elif command -v yum >/dev/null; then pm=yum; ip_pkg=iproute
  else pm=; ip_pkg=iproute
  fi
  command -v wg >/dev/null && command -v wg-quick >/dev/null || set -- "$@" wireguard-tools
  command -v ip >/dev/null || set -- "$@" "$ip_pkg"
  command -v curl >/dev/null || set -- "$@" curl
  [ "$#" -gt 0 ] || exit 0
  [ -n "$pm" ] || fail "缺少依赖：$*。未找到 apt-get、dnf 或 yum，请手动安装后重跑原命令。"
  echo "使用 $pm 安装缺失依赖：$*"
  umask 022
  if [ "$pm" = apt-get ]; then
    export DEBIAN_FRONTEND=noninteractive
    apt-get update </dev/null || fail '更新软件源失败，请检查网络和软件源后重跑原命令。'
  fi
  "$pm" install -y "$@" </dev/null || fail "安装 $* 失败，请检查网络和已启用的软件源后重跑原命令。"
  for tool in wg wg-quick ip curl; do
    command -v "$tool" >/dev/null || fail "安装后仍找不到 $tool，请检查安装结果和 PATH 后重跑原命令。"
  done
)
ensure_tools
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

#!/bin/sh
set -eu
umask 077
fail(){ echo "$1" >&2; exit 1; }
[ "$(id -u)" = 0 ] || fail '请在节点宿主机以 root 运行，或使用已获授权的 sudo。'
[ "$(uname -s)" = Linux ] && [ -d /run/systemd/system ] || fail '仅支持使用 systemd 的 Linux 宿主机'
command -v curl >/dev/null && command -v sshd >/dev/null || fail '请先安装 curl、OpenSSH server'
policy=$(sshd -T -C user=root,host={{center}},addr={{center}}) || fail 'sshd 配置检查失败'
printf '%s\n' "$policy" | grep -Eq '^permitrootlogin (yes|without-password|prohibit-password)$' || fail 'sshd 不允许 root 公钥登录，请管理员核对策略后重试'
printf '%s\n' "$policy" | grep -qx 'pubkeyauthentication yes' || fail 'sshd 未开启公钥登录'
if ! command -v wg-quick >/dev/null; then
  command -v apt-get >/dev/null || fail '请先安装 wireguard-tools'
  apt-get update && apt-get install -y wireguard-tools || fail '安装 wireguard-tools 失败'
fi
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

# This fragment is included only for a hostname endpoint. No private keys here.
command -v getent >/dev/null || fail 'DDNS 检查需要 getent'
install -d -m 755 /usr/local/libexec
cat >"$tmp".watch <<'MESH_WATCH'
#!/bin/sh
set -eu
host='{{host}}'
port='{{port}}'
peer='{{peer}}'
node='{{nodekey}}'
state=/run/mesh-wg-ddns/last-rx
# Observe authenticated traffic locally, without generating test packets.
owned() {
  [ "$(wg show wg0 public-key)" = "$node" ] &&
  wg show wg0 allowed-ips | awk -v key="$peer" '$1==key && $2=="{{center}}/32" && NF==2 {ok=1} END{exit !ok}'
}
rx_bytes() { wg show wg0 transfer | awk -v key="$peer" '$1==key {print $2}'; }
endpoint() { wg show wg0 endpoints | awk -v key="$peer" '$1==key {print $2}'; }
owned || { echo 'Mesh DDNS: wg0 身份或中控 AllowedIPs 不匹配，未更改端点' >&2; exit 1; }
rx=$(rx_bytes)
[ -n "$rx" ] || exit 0
now=$(cut -d. -f1 /proc/uptime)
last='' ; since=0
if [ -s "$state" ]; then read -r last since <"$state" || last=''; fi
if [ "$last" != "$rx" ] || [ "$since" -gt "$now" ]; then
  printf '%s %s\n' "$rx" "$now" >"$state"
  exit 0
fi
[ $((now-since)) -ge 60 ] || exit 0
old=$(endpoint)
[ -n "$old" ] || exit 0
# Keep an endpoint that is still present in a multi-address DNS answer.
answers=$(getent ahosts "$host") || exit 0
next=$(printf '%s\n' "$answers" | awk -v old="$old" -v port="$port" '
  $2=="STREAM" && $1 ~ /^[0-9a-fA-F:.]+$/ {
    addr = (index($1, ":") ? "[" $1 "]" : $1) ":" port
    if (addr==old) found=1
    if (!first) first=addr
  } END {if (!found && first) print first}')
[ -n "$next" ] || exit 0
# A DNS lookup can be slow. Recheck peer identity, roaming and traffic.
owned && [ "$(rx_bytes)" = "$rx" ] && [ "$(endpoint)" = "$old" ] || exit 0
wg set wg0 peer "$peer" endpoint "$next"
echo 'Updated Mesh endpoint after receive silence; waiting for authenticated traffic.'
MESH_WATCH
install -m 700 "$tmp".watch /usr/local/libexec/mesh-wg-ddns
rm -f "$tmp".watch
cat >/etc/systemd/system/mesh-wg-ddns.service <<'MESH_SERVICE'
[Unit]
Description=Re-resolve Mesh DDNS after receive silence
After=wg-quick@wg0.service network-online.target
ConditionPathExists=/sys/class/net/wg0
[Service]
Type=oneshot
ExecStart=/usr/local/libexec/mesh-wg-ddns
RuntimeDirectory=mesh-wg-ddns
RuntimeDirectoryMode=0700
RuntimeDirectoryPreserve=yes
TimeoutStartSec=15s
NoNewPrivileges=yes
CapabilityBoundingSet=CAP_NET_ADMIN
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes
UMask=0077
MESH_SERVICE
cat >/etc/systemd/system/mesh-wg-ddns.timer <<'MESH_TIMER'
[Unit]
Description=Check local Mesh WireGuard receive counters
[Timer]
OnActiveSec=10s
OnUnitActiveSec=30s
AccuracySec=2s
[Install]
WantedBy=timers.target
MESH_TIMER
systemctl daemon-reload
systemctl enable --now mesh-wg-ddns.timer

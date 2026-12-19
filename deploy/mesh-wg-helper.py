#!/usr/bin/env python3
"""Socket-activated, single-purpose wg0 manager. Never accept commands or paths."""
import base64, datetime, fcntl, ipaddress, json, os, pathlib, re, socket, subprocess, tempfile

WG = pathlib.Path('/etc/wireguard/wg0.conf')
# Only a host administrator can change the allocation boundary, never the socket client.
CENTER = ipaddress.IPv4Interface(os.environ.get('MESH_WG_CENTER_CIDR','10.77.61.1/24'))
POOL = CENTER.network
if not 16 <= POOL.prefixlen <= 29 or not any(POOL.subnet_of(ipaddress.ip_network(c)) for c in ('10.0.0.0/8','172.16.0.0/12','192.168.0.0/16')) or CENTER.ip in (POOL.network_address,POOL.broadcast_address):
    raise ValueError('invalid WireGuard center network')

def run(*args):
    return subprocess.run(args, capture_output=True, check=True, timeout=4, text=True).stdout.strip()

def valid_key(value):
    raw = base64.b64decode(value, validate=True)
    if len(raw) != 32 or not any(raw) or base64.b64encode(raw).decode() != value:
        raise ValueError('key')

def plan(data, req, live, own):
    action, ip, key = req['action'], req['ip'], req['key']
    addr = ipaddress.IPv4Address(ip)
    if str(addr)!=ip or addr not in POOL or addr in (CENTER.ip,POOL.broadcast_address) or int(addr)-int(POOL.network_address)<6 or action not in ('add','remove','preview','verify') or set(req)!={'action','ip','key'}:
        raise ValueError('scope')
    valid_key(key); valid_key(own)
    if key==own or re.search(r'(?im)^\s*SaveConfig\s*=\s*true',data) or not re.search(r'(?im)^\s*\[Interface\]',data):
        raise ValueError('interface')
    block = f'\n# mesh-managed {ip}\n[Peer]\nPublicKey = {key}\nAllowedIPs = {ip}/32\n# mesh-end {ip}\n'
    managed = block in data
    other = data.replace(block,'',1)
    if managed and action not in ('remove','verify'): raise ValueError('used')
    if not managed and action in ('remove','verify'): raise ValueError('manual')
    def overlaps(text):
        return any(addr in ipaddress.ip_network(x,strict=False) for x in re.split(r'[,\s]+',text.strip()) if x and x!='(none)')
    for line in other.splitlines():
        name,_,value=line.split('#')[0].partition('=')
        if (name.strip().lower()=='publickey' and value.strip()==key) or (name.strip().lower()=='allowedips' and overlaps(value)):
            raise ValueError('used')
    found=False
    for line in live.splitlines():
        pub, ranges=line.split(None,1)
        if managed and pub==key and ranges.strip()==ip+'/32': found=True
        elif pub==key or overlaps(ranges):raise ValueError('used')
    if managed and not found:raise ValueError('drift')
    return other if managed else data+block

def atomic(text):
    with tempfile.NamedTemporaryFile(dir=WG.parent,delete=False) as f:
        f.write(text.encode()); f.flush(); os.fsync(f.fileno())
    os.replace(f.name,WG)

def apply(req):
    with open(WG.parent/'.mesh-wg.lock','a') as lock:
        fcntl.flock(lock,fcntl.LOCK_EX)
        if WG.is_symlink() or not WG.is_file():raise ValueError('config')
        prev=WG.read_bytes().decode(); own=run('wg','show','wg0','public-key')
        new=plan(prev,req,run('wg','show','wg0','allowed-ips'),own)
        action,ip,key=req['action'],req['ip'],req['key'];cidr=ip+'/32'
        route=run('ip','-4','route','show','exact',cidr)
        if (action in ('add','preview') and route) or (action in ('remove','verify') and not re.match(re.escape(ip)+r'(/32)? dev wg0( |$)',route)):
            raise ValueError('route')
        if action in ('preview','verify'):return own
        stamp=datetime.datetime.now(datetime.timezone.utc).strftime('%Y%m%dT%H%M%S%f')
        with WG.with_name('wg0.conf.bak-mesh-'+stamp).open('xb') as backup:
            backup.write(prev.encode());backup.flush();os.fsync(backup.fileno())
        def peer(add):run('wg','set','wg0','peer',key,*(['allowed-ips',cidr] if add else ['remove']))
        def routing(add):run('ip','-4','route','add' if add else 'del',cidr,'dev','wg0')
        adding=action=='add'; changed=False
        if prev!=WG.read_bytes().decode():raise ValueError('drift')
        atomic(new)
        try:
            peer(adding);changed=True;routing(adding)
        except Exception:
            atomic(prev)
            if changed:peer(not adding)
            raise
        print('mesh-wg',action,ip,stamp,flush=True)
        return own

if __name__=='__main__':
    os.umask(0o077)
    if os.environ.get('LISTEN_PID')!=str(os.getpid()) or os.environ.get('LISTEN_FDS')!='1':raise SystemExit('requires systemd socket')
    sock=socket.socket(fileno=3)
    while True:
        conn,_=sock.accept()
        with conn:
            conn.settimeout(3)
            try:
                req=json.loads(conn.makefile('rb').readline(512))
                res={'center':str(CENTER)} if req=={'action':'scope'} else {'publicKey':apply(req)}
            except Exception as exc:
                print('mesh-wg rejected',type(exc).__name__,flush=True)
                res={'error':'occupied' if isinstance(exc,ValueError) and str(exc) in ('used','route') else 'rejected'}
            try:conn.sendall(json.dumps(res).encode()+b'\n')
            except OSError:pass

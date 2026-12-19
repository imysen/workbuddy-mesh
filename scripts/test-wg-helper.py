"""Run with unshare -Urn python3 -B scripts/test-wg-helper.py, never on a live interface."""
import importlib.util,os,pathlib,tempfile,subprocess,base64
if {p.name for p in pathlib.Path('/sys/class/net').iterdir()} != {'lo'} and len(subprocess.check_output(['ip','-o','link','show']).splitlines())!=1:raise SystemExit('run inside a disposable network namespace')
spec=importlib.util.spec_from_file_location('helper',pathlib.Path(__file__).resolve().parents[1]/'deploy/mesh-wg-helper.py')
h=importlib.util.module_from_spec(spec);spec.loader.exec_module(h)
os.umask(0o077)
with tempfile.TemporaryDirectory() as d:
    root=pathlib.Path(d);h.WG=root/'wg0.conf';key=root/'private';key.write_text(h.run('wg','genkey'))
    h.run('ip','link','add','wg0','type','wireguard');h.run('ip','addr','add','10.77.61.1/30','dev','wg0');h.run('ip','link','set','wg0','up');h.run('wg','set','wg0','private-key',str(key))
    peer=lambda:subprocess.check_output(['wg','pubkey'],input=h.run('wg','genkey').encode()).decode().strip()
    manual=peer();pub=peer();original=f'[Interface]\n# preserve this comment\nPrivateKey = {key.read_text()}\n[Peer]\nPublicKey = {manual}\nAllowedIPs = 10.77.61.9/32\n'
    h.WG.write_text(original);h.run('wg','set','wg0','peer',manual,'allowed-ips','10.77.61.9/32')
    req={'action':'preview','ip':'10.77.61.6','key':pub}
    for extra in [{'ip':'10.77.61.2'},{'ip':'10.77.61.6/24'},{'ip':'10.77.62.6'},{'ip':'10.77.61.9'},{'key':'invalid'},{'key':manual},{'action':'remove'},{'action':'replace'}]:
        try:h.apply({**req,**extra})
        except ValueError:continue
        raise AssertionError('unsafe input accepted')
    h.apply(req);assert h.WG.read_text()==original
    req['action']='add';h.apply(req);h.apply({**req,'action':'verify'});assert pub in h.run('wg','show','wg0','peers')
    h.apply({**req,'action':'remove'});assert h.WG.read_text()==original and h.run('wg','show','wg0','peers')==manual
    run=h.run
    def fail(*args):
        if args[:4]==('ip','-4','route','add'):raise RuntimeError('injected failure')
        return run(*args)
    h.run=fail
    try:h.apply(req)
    except RuntimeError:pass
    else:raise AssertionError('missing rollback')
    assert h.WG.read_text()==original and h.run('wg','show','wg0','peers')==manual and len(list(root.glob('*.bak-mesh-*')))==3
    print('PASS kernel wg0: validation, preview, add, verify, remove, rollback, backups, manual peer preserved')

    # Reuse the isolated interface as the node; a second kernel peer plays the center.
    import socket, time
    run('ip','link','set','lo','up')
    run('ip','link','add','hub','type','wireguard')
    run('ip','link','set','hub','up')
    hub_key=root/'hub';hub_key.write_text(run('wg','genkey'))
    run('wg','set','hub','private-key',str(hub_key),'listen-port','45182')
    hub=run('wg','show','hub','public-key');node=run('wg','show','wg0','public-key')
    run('wg','set','hub','peer',node,'allowed-ips','10.77.61.6/32')
    run('ip','addr','del','10.77.61.1/30','dev','wg0')
    run('ip','addr','add','10.77.61.6/32','dev','wg0')
    run('ip','route','add','10.77.61.1/32','dev','wg0')
    run('wg','set','wg0','peer',hub,'allowed-ips','10.77.61.1/32','endpoint','192.0.2.1:45182')
    fragment=(pathlib.Path(__file__).resolve().parents[1]/'internal/center/ddns.sh').read_text()
    subprocess.run(['sh','-n'],text=True,input=fragment,check=True)
    script=fragment.split("<<'MESH_WATCH'\n")[1].split('\nMESH_WATCH')[0]
    state=root/'last-rx'; seen=root/'lookups'
    clock=root/'uptime';clock.write_text('120.00 0.00\n')
    script=script.replace('/proc/uptime',str(clock))
    for token,value in [('{{center}}','10.77.61.1'),('{{host}}','vpn.example.org'),('{{port}}','45182'),('{{nodekey}}',node),('{{peer}}',hub),('/run/mesh-wg-ddns/last-rx',str(state))]:
        script=script.replace(token,value)
    def check(answer=''):
        resolver='getent() { echo dns >> '+str(seen)+'; '+(answer or 'return 1')+'; }\n'
        subprocess.run(['sh'],input=resolver+script,text=True,check=True)
        return dict(line.split() for line in run('wg','show','wg0','endpoints').splitlines())[hub]
    old='192.0.2.1:45182'; new='127.0.0.1:45182'
    assert check()==old and check()==old and not seen.exists()
    assert state.exists()
    clock.write_text('180.00 0.00\n')
    assert check()==old and seen.exists()   # DNS failure
    assert check('echo 127.0.0.1 STREAM; echo 192.0.2.1 STREAM')==old
    assert check('echo 127.0.0.1 STREAM')==new
    seen.unlink()
    with socket.socket(socket.AF_INET,socket.SOCK_DGRAM) as client:
        client.sendto(b'heartbeat',('10.77.61.1',18781))
        for _ in range(60):
            if any(l.split()[0]==hub and int(l.split()[1])>0 for l in run('wg','show','wg0','transfer').splitlines()):break
            time.sleep(.05)
        else:raise AssertionError('no authenticated packet after endpoint update')
    assert check()==new and not seen.exists()
    assert all(l.split()[1]=='off' for l in run('wg','show','wg0','persistent-keepalive').splitlines())
    run('wg','set','wg0','peer',hub,'remove')
    result=subprocess.run(['sh'],input=script,text=True,capture_output=True)
    assert result.returncode!=0 and 'AllowedIPs' in result.stderr
    assert run('wg','show','wg0','peers')==manual
    print('PASS DDNS: healthy silence window, resolver failure, multiple A records, endpoint migration, authenticated handshake, no keepalive, removed peer')

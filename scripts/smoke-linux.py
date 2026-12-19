#!/usr/bin/env python3
"""Run: unshare -Urn python3 scripts/smoke-linux.py CENTER WORKER WEB_DIST

Run as an ordinary Linux user. No Docker, host network changes or upstream access.
Requires Python 3.8+, iproute2 and support for unprivileged user/network namespaces.
"""
import argparse
from contextlib import contextmanager
import fcntl
import json
import os
from pathlib import Path
import pty
import re
import secrets
import select
import shutil
import signal
import socket
import subprocess
import tempfile
import termios
import time
from urllib.error import URLError
from urllib.request import build_opener, HTTPCookieProcessor, ProxyHandler, Request


WEB = '127.0.0.1:18780'
ORIGIN = 'http://' + WEB
CENTER = '10.77.61.1'
WORKER = '10.77.61.2'
LINK = CENTER + ':18781'
NODE = 'smoke-worker'
NODES = '/api/v1/nodes'
SESSION = '/api/v1/session'


def require(condition, message):
    if not condition:
        raise RuntimeError(message)


def setup_network():
    # A new user namespace alone is insufficient: check ownership of the network
    # namespace too. /proc/1/ns/net may be inaccessible to an unprivileged user.
    mapping = Path('/proc/self/uid_map').read_text().split()
    hint = 'Run as a non-root user with unshare -Urn; refusing to change this network.'
    require(os.getuid() == 0 and len(mapping) == 3 and mapping[0] == '0'
            and int(mapping[1]) > 0 and mapping[2] == '1', hint)
    net = os.open('/proc/self/ns/net', os.O_RDONLY)
    try:
        owner = fcntl.ioctl(net, 0xb701)  # NS_GET_USERNS, linux/nsfs.h
        try:
            require(os.path.samestat(os.fstat(owner), os.stat('/proc/self/ns/user')), hint)
        finally:
            os.close(owner)
    finally:
        os.close(net)
    require(socket.if_nameindex() == [(1, 'lo')], hint)
    lo, = json.loads(subprocess.check_output(['ip', '-j', 'addr', 'show', 'lo'], timeout=5))
    require('UP' not in lo['flags'] and not lo.get('addr_info'), hint)
    subprocess.run(['ip', 'link', 'set', 'lo', 'up'], timeout=5, check=True)
    for ip in (CENTER, WORKER):
        subprocess.run(['ip', 'addr', 'add', ip + '/32', 'dev', 'lo'], timeout=5, check=True)


@contextmanager
def running(command, env, root, **streams):
    proc = subprocess.Popen(command, cwd=root, env=env, stderr=subprocess.DEVNULL, **streams)
    try:
        yield proc
    finally:
        if proc.poll() is None:
            proc.terminate()
            try:
                proc.wait(timeout=12)
            except subprocess.TimeoutExpired:
                proc.kill()
                proc.wait()
                raise RuntimeError(f'{command[0].name} failed to stop gracefully')


def initialize(center, env, root, password):
    # Use the actual interactive admin init flow. Neither argv nor logs contain
    # the random password. The two prompts are emitted without trailing newlines.
    master, slave = pty.openpty()
    try:
        attrs = termios.tcgetattr(slave)
        attrs[3] &= ~termios.ECHO
        termios.tcsetattr(slave, termios.TCSANOW, attrs)
        with running([center, 'admin', 'init'], env, root, stdin=slave,
                     stdout=subprocess.PIPE) as proc:
            with proc.stdout as prompts:
                for _ in range(2):
                    data = b''
                    while not data.endswith(b': '):
                        ready, _, _ = select.select([prompts], [], [], 10)
                        require(ready and len(data) < 512, 'admin password prompt timed out')
                        chunk = os.read(prompts.fileno(), 512)
                        require(chunk, 'admin init ended before password confirmation')
                        data += chunk
                    os.write(master, password.encode() + b'\n')
                require(proc.wait(timeout=20) == 0, 'admin init failed')
    finally:
        os.close(master)
        os.close(slave)


def until(proc, check, message, timeout=15):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        require(proc.poll() is None, f'{proc.args[0].name} exited early: {proc.returncode}')
        try:
            result = check()
            if result:
                return result
        except URLError as exc:
            if not isinstance(exc.reason, ConnectionRefusedError):
                raise
        time.sleep(0.2)
    raise RuntimeError(message)


class Admin:
    def __init__(self):
        self.client = build_opener(ProxyHandler({}), HTTPCookieProcessor())
        self.csrf = ''

    def request(self, path, method='GET', body=None, status=200):
        headers = {'Origin': ORIGIN, 'Content-Type': 'application/json'}
        if method != 'GET':
            headers['X-CSRF-Token'] = self.csrf
        raw = None if body is None else json.dumps(body).encode()
        req = Request(ORIGIN + path, data=raw, method=method, headers=headers)
        with self.client.open(req, timeout=4) as response:
            require(response.status == status and response.url == req.full_url,
                    f'unexpected response to {method} {path}')
            data = response.read()
        if path.startswith('/api/') and data:
            return json.loads(data)
        return data

    def login(self, password):
        anon = self.request(SESSION)
        require(not anon['isAuthenticated'], 'expected a fresh anonymous session')
        self.csrf = anon['csrfToken']
        auth = self.request(SESSION, 'POST', {'password': password})
        require(auth['isAuthenticated'] and auth['csrfToken'] != self.csrf,
                'admin login or CSRF rotation failed')
        self.csrf = auth['csrfToken']


def enroll(admin, worker, root, env):
    info = admin.request(NODES, 'POST', {
        'nodeId': NODE, 'name': 'Smoke Worker', 'wireGuardIp': WORKER,
    }, 201)
    require(info['state'] == 'pending', 'node was not pending after registration')
    path = NODES + '/' + NODE
    config = json.loads(admin.request(path + '/install')['config'])
    require(config['nodeId'] == NODE and config['listen'] == WORKER + ':18782'
            and config['centerUrl'] == 'https://' + LINK
            and re.fullmatch('[0-9a-f]{64}', config['centerCertificateSha256']),
            'unexpected worker configuration')
    state = root / 'state'
    config['stateDir'] = str(state)
    file = root / 'worker.json'
    file.write_text(json.dumps(config))
    print('OK: node registered, worker configuration downloaded', flush=True)
    with running([worker, '-config', file], env, root) as proc:
        fingerprint = state / 'certificate.sha256'
        pin = until(proc, lambda: fingerprint.is_file() and fingerprint.read_text().strip(),
                    'worker did not publish a certificate fingerprint')
        require(re.fullmatch('[0-9a-f]{64}', pin), 'invalid worker fingerprint')
        pending, = admin.request(NODES)
        require(pending['state'] == 'pending' and pending['lastSeenAt'] is None,
                'worker was marked trusted before confirmation')
        confirmed = admin.request(path + '/confirm', 'POST', {'certificateSha256': pin})
        require(confirmed['certificateSha256'] == pin, 'worker fingerprint confirmation failed')
        print('OK: worker fingerprint confirmed; waiting for mTLS heartbeat', flush=True)

        def online():
            node, = admin.request(NODES)
            return node if node['state'] == 'online' else None

        node = until(proc, online, 'worker did not become online', timeout=55)
        require(node['nodeId'] == NODE and node['wireGuardIp'] == WORKER
                and node['certificateSha256'] == pin and node['lastSeenAt']
                and node['arch'] == 'amd64' and node['version'], 'invalid online metadata')
        print(f"OK: {NODE} online, {node['arch']} {node['version']}", flush=True)
    require(proc.returncode == 0, 'worker shutdown failed')


def smoke(args, root):
    center, worker, web = root / 'mesh-center', root / 'mesh-worker', root / 'web'
    for source, dest in ((args.center, center), (args.worker, worker)):
        shutil.copyfile(source, dest)
        dest.chmod(0o700)
    shutil.copytree(args.web, web)
    # Do not inherit deployment settings, credentials, proxy variables or NOTIFY_SOCKET.
    env = {
        'MESH_DATA_DIR': str(root / 'data'), 'MESH_WEB_DIR': str(web),
        'MESH_SSH_DIR': str(root / 'no-ssh'), 'MESH_PUBLIC_ORIGIN': ORIGIN,
        'MESH_WEB_LISTEN': WEB, 'MESH_INTERNAL_LISTEN': LINK,
        'MESH_INTERNAL_URL': 'https://' + LINK, 'MESH_WORKER_CIDRS': WORKER + '/32',
        'MESH_WORKER_PORT': '18782', 'HOME': str(root), 'TMPDIR': str(root),
    }
    password = secrets.token_urlsafe(24)
    initialize(center, env, root, password)
    with running([center], env, root) as proc:
        api = Admin()
        index = until(proc, lambda: api.request('/'), 'center web did not start')
        require(index == (web / 'index.html').read_bytes(), 'wrong web index')
        js = re.search(rb'src="(?:\.)?/(assets/[a-zA-Z0-9_.-]+\.js)"', index)
        require(js, 'missing built JavaScript entry point')
        asset = js.group(1).decode()
        require(api.request('/' + asset) == (web / asset).read_bytes(), 'wrong web asset')
        for ref in re.findall(rb'(?:src|href)="(?:\.)?/([^"?#]+)"', index):
            static = ref.decode()
            require(api.request('/' + static) == (web / static).read_bytes(), 'unserved HTML dependency: ' + static)
        api.login(password)
        print('OK: center initialized, web assets served and administrator authenticated', flush=True)
        enroll(api, worker, root, env)
        api.request(SESSION, 'DELETE', status=204)
    require(proc.returncode == 0, 'center shutdown failed')


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    for name in ('center', 'worker', 'web'):
        parser.add_argument(name, type=Path)
    args = parser.parse_args()
    setup_network()
    os.umask(0o077)
    with tempfile.TemporaryDirectory(prefix='mesh-smoke-', dir='/tmp') as tmp:
        smoke(args, Path(tmp))
    print('PASS: logout, graceful process shutdown and temporary data cleanup')


def interrupted(signum, frame):
    raise SystemExit(128 + signum)


if __name__ == '__main__':
    signal.signal(signal.SIGTERM, interrupted)
    main()

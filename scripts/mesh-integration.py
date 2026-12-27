#!/usr/bin/env python3
"""unshare -Urn python3 scripts/mesh-integration.py CENTER MESHDEV_WORKER WEB_DIST"""
import importlib.util
import json
import os
import secrets
import shutil
import subprocess
import sys
import tempfile
import threading
import time
from contextlib import ExitStack
from http.client import IncompleteRead
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from urllib.error import HTTPError
from urllib.parse import parse_qs, urlsplit
from urllib.request import Request, ProxyHandler, build_opener

spec = importlib.util.spec_from_file_location('smoke', Path(__file__).with_name('smoke-linux.py'))
s = importlib.util.module_from_spec(spec)
spec.loader.exec_module(s)
require = s.require
nodes = {'west': '10.77.61.2', 'east': '10.77.61.4'}
subjects = {}
calls = []
queries = []
api = '/api/v1'


class Fixture(BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def send(self, raw, typ='application/json', status=200):
        self.send_response(status)
        self.send_header('Content-Type', typ)
        self.send_header('Content-Length', str(len(raw)))
        self.end_headers()
        self.wfile.write(raw)

    def do_GET(self):
        url = urlsplit(self.path)
        path = url.path
        state = parse_qs(url.query).get('state', [''])[0]
        who = self.headers.get('X-User-Id')
        body = json.loads(self.rfile.read(int(self.headers.get('Content-Length', 0))) or '{}')
        code, data = 0, {}
        if path == '/v2/plugin/auth/state':
            nonce = secrets.token_hex(10)
            data = {'state': nonce, 'authUrl': 'https://www.workbuddy.cn/login?state=' + nonce}
        elif path == '/v2/plugin/auth/token':
            if state not in subjects:
                code = 11217
            else:
                data = {'accessToken': 'access-' + subjects[state], 'refreshToken': 'private-' + subjects[state], 'expiresIn': 3600}
        elif path == '/v2/plugin/login/account':
            data = {'uid': subjects[state]}
            if subjects[state] == 'beta':
                data['nickname'] = '示例昵称'
        elif path == '/console/account' and self.headers.get('Authorization') == 'Bearer access-alpha':
            queries.append(('alpha', 'profile'))
            data = {'uid': 'alpha', 'nickname': '同步名称'}
        elif not who or self.headers.get('Authorization') != 'Bearer access-' + who:
            return self.send(b'{}', status=401)
        elif path == '/console/enterprises/personal/models':
            queries.append((who,'personal'))
            data = {'models':[{'id':'local-model'},{'id':'personal-only'},{'id':'not-cli'}],
                    'agents':[{'name':'cli','models':['local-model','personal-only']}]}
        elif path == '/v3/config':
            queries.append((who,'config'))
            data = {'models': [{'id': 'local-model'}, {'id': 'hidden', 'hidden': True}]}
        elif path == '/v2/billing/meter/get-user-resource':
            queries.append((who,'billing'))
            expiry = int(time.time()*1000) + (3600000 if who == 'alpha' else 7200000)
            items = [{'CapacitySize': 1000, 'CapacityRemain': 40 if who == 'alpha' else 900, 'DeductionEndTime': expiry}]
            data = {'Response': {'Data': {'Accounts': items, 'TotalCount': len(items)}}}
        elif path == '/v2/chat/completions':
            calls.append(who)
            if body.get('stream') is not True:
                return self.send(b'{}', status=400)
            mode = body['messages'][-1]['content']
            first = 'data: {"choices":[{"index":0,"delta":{"role":"assistant","content":"ok"}}]}\n\n'
            if mode != 'cut':
                usage = {'prompt_tokens': 4, 'completion_tokens': 1}
                if mode != 'unknown-cost':
                    usage['credits'] = '0.125'
                first += 'data: ' + json.dumps({'choices': [{'index': 0, 'delta': {}, 'finish_reason': 'stop'}], 'usage': usage}) + '\n\ndata: [DONE]\n\n'
            return self.send(first.encode(), 'text/event-stream')
        else:
            return self.send(b'{}', status=404)
        self.send(json.dumps({'code': code, 'data': data}).encode())

    do_POST = do_GET


def invoke(secret, endpoint, body=None, unique=None, status=200):
    headers = {'Authorization': 'Bearer ' + secret, 'Content-Type': 'application/json'}
    if unique:
        headers['Idempotency-Key'] = unique
    query = Request(s.ORIGIN + '/v1/' + endpoint, json.dumps(body).encode() if body else None, headers=headers)
    try:
        response = build_opener(ProxyHandler({})).open(query, timeout=15)
    except HTTPError as exc:
        response = exc
    with response:
        require(response.status == status, f'{endpoint}: expected {status}, got {response.status}')
        try:
            raw = response.read()
        except IncompleteRead as exc:
            if not body or not body.get('stream') or body.get('input') != 'cut':
                raise
            raw = exc.partial
        return response.headers['X-Request-ID'], raw if body and body.get('stream') else json.loads(raw)


def run(root):
    center, worker, web = root / 'mesh-center', root / 'mesh-worker', root / 'web'
    for src, dest in zip(sys.argv[1:3], (center, worker)):
        shutil.copyfile(src, dest)
        dest.chmod(0o700)
    shutil.copytree(sys.argv[3], web)
    env = {'MESH_DATA_DIR': str(root / 'data'), 'MESH_WEB_DIR': str(web),
           'MESH_SSH_DIR': str(root / 'no-ssh'), 'MESH_PUBLIC_ORIGIN': s.ORIGIN,
           'MESH_WEB_LISTEN': s.WEB, 'MESH_INTERNAL_LISTEN': s.LINK,
           'MESH_INTERNAL_URL': 'https://' + s.LINK, 'MESH_WORKER_PORT': '18782',
           'MESH_WORKER_CIDRS': ','.join(ip + '/32' for ip in nodes.values()),
           'HOME': str(root), 'TMPDIR': str(root)}
    password = secrets.token_urlsafe(24)
    s.initialize(center, env, root, password)
    with ExitStack() as stack:
        start = lambda command: stack.enter_context(s.running(command, env, root))
        proc = start([center])
        admin = s.Admin()
        req = admin.request
        s.until(proc, lambda: req('/'), 'center not ready')
        admin.login(password)
        processes = {}
        for name, ip in nodes.items():
            base = s.NODES + '/' + name
            req(s.NODES, 'POST', {'nodeId': name, 'name': name, 'wireGuardIp': ip}, 201)
            cfg = json.loads(req(base + '/install')['config'])
            state = root / name
            cfg['stateDir'] = str(state)
            file = root / (name + '.json')
            file.write_text(json.dumps(cfg))
            child = processes[name] = start([worker, '-config', file])
            finger = state / 'certificate.sha256'
            pin = s.until(child, lambda: finger.is_file() and finger.read_text().strip(), 'missing worker identity')
            req(base + '/confirm', 'POST', {'certificateSha256': pin})
        wait = lambda check, text, timeout=45: s.until(proc, check, text, timeout=timeout)
        wait(lambda: req(api + '/overview')['onlineNodes'] == 2, 'both workers must send a trusted heartbeat', 70)
        print('PASS two independent workers, pinned mTLS, heartbeat', flush=True)

        def login(node, user, want='authorized', ref=None):
            auth = req(s.NODES + '/' + node + '/authorizations', 'POST', {'accountRef': ref} if ref else {}, 202)
            require(auth['status'] == 'pending', 'authorization did not start')
            state = parse_qs(urlsplit(auth['verificationUri']).query)['state'][0]
            path = api + '/authorizations/' + auth['authorizationId']
            if want == 'cancel':
                req(path, 'DELETE', status=204)
                want = 'denied'
            subjects[state] = user
            def end():
                x = req(path)
                return x if x['status'] != 'pending' else None
            result = wait(end, 'authorization did not end')
            require('verificationUri' not in result and result['status'] == want, 'unexpected QR task result: ' + result['status'])
            return result.get('accountRef')
        login('west', 'cancelled', 'cancel')
        a = login('west', 'alpha')
        login('east', 'alpha', 'denied')
        b = login('east', 'beta')
        login('west', 'beta', 'denied', a)
        def ready(n):
            wait(lambda: req(api + '/overview')['readyAccounts'] == n, 'unexpected account readiness')
        ready(2)
        queries.clear()
        result = req(api+'/models/refresh','POST',{})
        require(result['attempts']==1 and result['models']==['local-model','personal-only'] and not result['partial'], 'catalog merge failed')
        require(req(api+'/models/refresh','POST',{})['cached'] and req(api+'/models/catalog')['cached'], 'repeated model requests missed the cache')
        require(sorted(queries)==[('beta','config'),('beta','personal')], 'unexpected candidate, billing or duplicate model requests: '+str(queries))
        print('PASS manual upstream catalog sync over pinned mTLS',flush=True)
        req(api+'/accounts/'+a+'/label','PUT',{'label':'local alias'},204)
        def account(ref):
            return next(x for x in req(api+'/accounts') if x['account']['accountRef'] == ref)
        wait(lambda: account(b)['account'].get('nickname') == '示例昵称', 'missing nickname after login')
        require('nickname' not in account(a)['account'], 'unexpected name for older account')
        queries.clear()
        req(api+'/accounts/'+a+'/profile','POST',{},204)
        require(account(a)['account'].get('nickname') == '同步名称' and account(a)['label'] == 'local alias', 'name sync overwrote alias or did not reach center')
        require(queries == [('alpha', 'profile')], 'profile sync queried other accounts or billing')
        print('PASS QR name and single-account profile sync with separate alias', flush=True)
        overview = req(api + '/overview')
        require(a != b and overview['knownCredits'] == '940' and overview['models'] == ['local-model','personal-only'], 'account/quota/model mismatch')
        print('PASS cancelled QR, exclusive ownership, rejected mismatched reauthorization, balances', flush=True)
        key = req(api + '/keys', 'POST', {'name':'integration', 'models':['local-model']}, 201)
        secret = key['secret']
        require(secret not in json.dumps(req(api + '/keys')), 'secret in listing')
        require(invoke(secret,'models')[1]['data'][0]['id'] == 'local-model', 'model listing failed')
        def ledger(rid):
            def finished():
                rows = req(api + '/executions?requestId=' + rid)['items']
                return rows[0] if rows and rows[0]['receipt'] is not None else None
            return wait(finished, 'missing receipt')
        chat = lambda msg: {'model':'local-model','messages':[{'role':'user','content':msg}]}
        marker = 'prompt-' + secrets.token_hex(18)
        web.rename(root / 'web-offline')
        try:
            rid, answer = invoke(secret, 'chat/completions', chat(marker), 'once')
            original_id = rid
        finally:
            (root / 'web-offline').rename(web)
        require(answer['choices'][0]['message']['content'] == 'ok' and calls == ['alpha'], 'expiry ranking failed')
        row = ledger(rid)
        require(row['settlement']=='confirmed' and row['accountRef']==a and row['receipt']['actualAccountRef']==a, 'receipt did not match')
        require(invoke(secret,'chat/completions',chat(marker),'once',409)[0] == rid and len(calls)==1, 'duplicate forwarded')
        req(api+'/accounts/'+a,'PATCH',{'isEnabled':False},204)
        rid, stream = invoke(secret,'responses',{'model':'local-model','input':'second','stream':True})
        require(b'response.completed' in stream and b'response.output_text.delta' in stream and calls[-1]=='beta', 'Responses stream')
        require(ledger(rid)['accountRef']==b, 'disabled account dispatched')
        rid, result = invoke(secret,'responses',{'model':'local-model','input':'unknown-cost'})
        row = ledger(rid)
        require(result['status']=='completed' and row['settlement']=='pending', 'unknown credits became zero')
        bill = api+'/executions/'+row['executionId']+'/settlement'
        req(bill,'PUT',{'credits':'0.5','evidenceRef':'local_bill'},204)
        req(bill,'PUT',{'credits':'0.5','evidenceRef':'local_bill'},204)
        require(req(api+'/overview')['confirmedCredits']=='0.75', 'bad total or doubled supplement')
        rid, stream = invoke(secret,'chat/completions',dict(chat('stream'),stream=True))
        require(b'[DONE]' in stream and ledger(rid)['receipt']['outcome']=='succeeded', 'chat stream not finished')
        print('PASS expiry ranking, disabled account, Chat and Responses JSON/SSE, idempotency, exact billing',flush=True)
        count = len(calls)
        rid, _ = invoke(secret,'chat/completions',chat('cut'),status=502)
        row = ledger(rid)
        require(row['state']=='unknown' and row['settlement']=='pending' and len(calls)==count+1, 'truncated response retried or settled')
        req(api+'/accounts/'+a,'PATCH',{'isEnabled':True},204)
        previous = processes['west']
        previous.terminate()
        require(previous.wait(timeout=15)==0,'unclean worker stop')
        start([worker,'-config',root/'west.json'])
        wait(lambda: any(x['nodeId']=='west' and x['availability']!='ready' for x in req(api+'/accounts')), 'old worker epoch was not invalidated')
        wait(lambda: any(x['nodeId']=='west' and x['availability']=='ready' for x in req(api+'/accounts')), 'restart failed to renew lease',100)
        require(len(calls)==count+1,'request replay after restart')
        proc.terminate()
        require(proc.wait(timeout=20)==0,'unclean center stop')
        for path in (root / 'data').rglob('*'):
            if path.is_file():
                saved = path.read_bytes()
                for value in (marker, secret, 'private-alpha', 'access-beta', *subjects.keys()):
                    require(value.encode() not in saved, 'plaintext credential, login state or prompt in Center data')
        web.rename(root / 'web-offline')
        proc = start([center])
        admin = s.Admin()
        req = admin.request
        wait(lambda: req(s.SESSION), 'center could not start without static site')
        admin.login(password)
        require(invoke(secret, 'models')[1]['object']=='list', 'model API requires static files')
        (root / 'web-offline').rename(web)
        require(req('/')==(web/'index.html').read_bytes(), 'restored Web unavailable')
        require(invoke(secret,'chat/completions',chat(marker),'once',409)[0] == original_id and len(calls)==count+1, 'idempotency did not survive restart')
        require(any(x['label']=='local alias' and x['account']['accountRef']==a for x in req(api+'/accounts')), 'alias lost after restart')
        require(account(a)['account'].get('nickname') == '同步名称', 'name lost after restart')
        require(ledger(original_id)['settlement']=='confirmed', 'confirmed ledger lost after restart')
        wait(lambda: req(api+'/overview')['readyAccounts'] > 0, 'no ready accounts after restart', 70)
        rid,partial = invoke(secret,'responses',{'model':'local-model','input':'cut','stream':True})
        require(b'response.output_text.delta' in partial and b'response.completed' not in partial and ledger(rid)['state']=='unknown', 'incomplete stream marked complete')
        require(len(calls)==count+2, 'truncated stream was replayed')
        print('PASS missing static files, protected Center data, durable idempotency, truncated SSE after first frame', flush=True)
        req(api+'/accounts/'+a,'PATCH',{'isEnabled':False},204)
        owned=next(x for x in req(api+'/accounts') if x['account']['accountRef']==a)
        req(api+'/accounts/'+a,'DELETE',{'password':password,'ownerEpoch':owned['account']['ownerEpoch']},204)
        require([x['account']['accountRef'] for x in req(api+'/accounts')]==[b], 'wrong account removed')
        require(ledger(original_id)['settlement']=='confirmed','erasure removed historical bill')
        print('PASS signed-in account removal over mTLS with sibling account and ledger intact',flush=True)
        req(api+'/keys/'+key['key']['keyId'],'DELETE',status=204)
        invoke(secret,'models',status=401)
        req(s.SESSION,'DELETE',status=204)
        print('PASS interruption, worker restart and lease recovery without replay, key revocation',flush=True)


if __name__ == '__main__':
    require(len(sys.argv)==4, __doc__)
    s.setup_network()
    subprocess.run(['ip','addr','add',nodes['east']+'/32','dev','lo'],check=True,timeout=5)
    os.umask(0o077)
    with ThreadingHTTPServer(('127.0.0.1',18444),Fixture) as server:
        threading.Thread(target=server.serve_forever, daemon=True).start()
        try:
            with tempfile.TemporaryDirectory(prefix='mesh-integration-',dir='/tmp') as tmp:
                run(Path(tmp))
        finally:
            server.shutdown()

"""Build the public GitHub history from CNB, without rewriting either remote."""
import argparse
import base64
import json
import os
from pathlib import Path
import re
import subprocess
import tempfile
import time
import urllib.request

REPO = 'imysen/workbuddy-mesh'
SOURCE = f'https://cnb.cool/{REPO}.git'
TARGET = f'https://github.com/{REPO}.git'
ROOT = 'd55dd2e4ccd0bc5b672ba70b8106990c1efdc188'
# Four old blobs contained a site-specific distribution URL. Never send them to GitHub.
OLD = {'1f589302c08dbaf6fdeea44efc1dbfb652912a50', '388ca4b0857e2a45f67bfcce8ee0d684f54d5578',
       'f3aa322cbe5ed17c3a438303a00b39dfcf4a64f8', '493e59017fe454b95b9a35c57f2e02f0e8efed95'}
STABLE = re.compile(r'c(\d+\.\d+\.\d+)-w(\d+\.\d+\.\d+)')


def git(*args, data=None, env=None):
    return subprocess.run(['git', *args], input=data, stdout=subprocess.PIPE,
                          env=env, check=True, timeout=100).stdout


def store(kind, data):
    return git('hash-object', '-w', '-t', kind, '--stdin', data=data).strip()


def safe_tree(tree):
    entries = git('ls-tree', '-z', tree)
    for digest in OLD:
        marker = b'blob ' + digest.encode() + b'\t'
        if marker not in entries:
            continue
        old = git('cat-file', 'blob', digest)
        clean, n = re.subn(rb'https://[\w.-]+/mesh(?=[/"\s])', b'https://cdn.example.invalid/mesh', old)
        if not n:
            raise ValueError('Unrecognized legacy URL')
        entries = entries.replace(marker, b'blob ' + store('blob', clean) + b'\t')
    return git('mktree', '-z', data=entries).strip()


def history(commit_email):
    rows = git('rev-list', '--topo-order', '--reverse', '--parents', 'refs/cnb/main').splitlines()
    if not rows or rows[0] != ROOT.encode():
        raise ValueError('Unexpected CNB history root')
    # The pinned root identifies the maintainer without matching display names.
    source_email = git('show', '-s', '--format=%ae', ROOT).rstrip(b'\n')
    old_address = b' <' + source_email + b'> '
    new_address = b' <' + commit_email.encode('ascii') + b'> '
    public, releases = {}, {}
    for row in rows:
        src, *parents = row.split()
        raw = git('cat-file', 'commit', src)
        header, message = raw.split(b'\n\n', 1)
        tree = header.splitlines()[0].split()[1]
        # Rebuild only public commit objects. Original signatures cannot attest to new parent IDs.
        fields = [line for line in header.splitlines() if line.startswith((b'author ', b'committer ', b'encoding '))]
        # Use the original CNB fields below to authenticate release commits.
        mapped = [line.replace(old_address, new_address, 1) if line.startswith((b'author ', b'committer '))
                  else line for line in fields]
        lines = [b'tree ' + safe_tree(tree)] + [b'parent ' + public[p] for p in parents] + mapped
        public[src] = store('commit', b'\n'.join(lines) + b'\n\n' + message)
        subject = message.split(b'\n', 1)[0].decode('utf8', 'replace')
        tag = subject.removeprefix('release: ')
        match = STABLE.fullmatch(tag)
        if not subject.startswith('release: ') or not match or len(parents) != 1:
            continue
        # v1.0.4 was finalized manually; only the exact audited commit is grandfathered.
        bot = b'committer cnb-release-bot <release-bot@cnb.cool> '
        if src != b'f14b1ce27d184b5c2fc8c901f7a14f593b9f8ef9' and not any(x.startswith(bot) for x in fields):
            continue
        manifest = json.loads(git('show', src.decode() + ':latest.json'))
        if (manifest['release'], manifest['centerVersion'], manifest['workerVersion']) != (tag, 'v'+match[1], 'v'+match[2]):
            raise ValueError('Release metadata mismatch: ' + tag)
        original = git('rev-parse', 'refs/cnb/tags/' + tag + '^{commit}').strip()
        if original != parents[0]:
            raise ValueError('CNB tag does not match verified release: ' + tag)
        releases[tag] = public[original].decode()
    head = public[src].decode()
    if git('rev-parse', head+'^{tree}') != git('rev-parse', 'refs/cnb/main^{tree}'):
        raise ValueError('Current tree cannot be mirrored verbatim')
    objects = git('rev-list', '--objects', '--no-object-names', head).decode().splitlines()
    if OLD.intersection(objects):
        raise ValueError('Legacy settings reachable from public history')
    return head, releases


def reconcile(target, head, tags, env):
    remote = {r: h for h, r in (line.split() for line in git('ls-remote', '--refs', target,
              'refs/heads/main', 'refs/tags/c*-w*', env=env).decode().splitlines())}
    refs = {'refs/heads/main': head, **{'refs/tags/'+k: v for k,v in tags.items()}}
    changes = []
    for ref, sha in refs.items():
        if remote.get(ref) == sha:
            continue
        if ref in remote:
            if ref.startswith('refs/tags/'):
                raise ValueError('Refusing to move ' + ref)
            if subprocess.run(['git', 'merge-base', '--is-ancestor', remote[ref], sha], stderr=subprocess.DEVNULL).returncode:
                raise ValueError('GitHub main diverged; review manually')
        changes.append(sha + ':' + ref)
    if changes:
        git('push', '--atomic', '--no-follow-tags', target, *changes, env=env)
    print('GitHub main:', head, 'stable tags:', len(tags), 'updated refs:', len(changes))


def release_notices(tags, token):
    def api(path, payload=None):
        req = urllib.request.Request('https://api.github.com/repos/'+REPO+'/releases'+path,
            headers={'Authorization': 'Bearer '+token, 'Accept':'application/vnd.github+json',
                     'Content-Type':'application/json'}, data=json.dumps(payload).encode() if payload else None)
        with urllib.request.urlopen(req, timeout=25) as r:
            return json.load(r)
    existing = set()
    for page in range(1, 101):
        items = api(f'?per_page=100&page={page}')
        existing.update(x['tag_name'] for x in items)
        if len(items) < 100:
            break
    previous = None
    for tag, sha in tags.items():
        if tag not in existing:
            center, worker = STABLE.fullmatch(tag).groups()
            span = previous+'..'+sha if previous else sha
            notes = git('log','--no-merges','--format=%s',span).decode().splitlines()
            notes = [n for n in notes if not n.startswith(('release: ', 'chore: 发布'))][:16]
            if not previous:
                notes = ['首次正式发布：独立中控、国内扫码授权与轻量 Worker。']
            body = f'中控与 Web **v{center}** · Worker **v{worker}**\n\n'
            body += ''.join('- '+n+'\n' for n in notes)
            body += f'\n[CNB 正式发布与下载](https://cnb.cool/{REPO}/-/releases/tag/{tag}) · [部署说明](https://github.com/{REPO}/blob/main/deploy/README.md)\n\n镜像、安装脚本、二进制和校验清单由 CNB 发布。'
            api('', {'tag_name':tag,'target_commitish':sha,'name':f'WorkBuddy Mesh · Center v{center} / Worker v{worker}',
                     'body':body, 'make_latest':'true' if tag==next(reversed(tags)) else 'false'})
            print('Created GitHub release notice:',tag)
        previous = sha


def mirror(source, target, token=None, *, commit_email):
    if not re.fullmatch(r'[a-zA-Z0-9._%+-]+@[a-zA-Z0-9.-]+\.[a-zA-Z]{2,}', commit_email):
        raise ValueError('Missing or invalid MIRROR_COMMIT_EMAIL')
    with tempfile.TemporaryDirectory() as tmp:
        previous = os.getcwd()
        try:
            os.chdir(tmp)
            git('init','-q','--bare')
            git('fetch','--quiet','--no-tags',source,'refs/heads/main:refs/cnb/main',
                'refs/tags/c*:refs/cnb/tags/c*')
            head, tags = history(commit_email)
            env = os.environ.copy()
            if token:
                auth = base64.b64encode(('x-access-token:'+token).encode()).decode()
                env.update(GIT_CONFIG_COUNT='1',GIT_CONFIG_KEY_0='http.https://github.com/.extraHeader',
                           GIT_CONFIG_VALUE_0='Authorization: Basic '+auth)
            reconcile(target,head,tags,env)
            if token:
                release_notices(tags,token)
        finally:
            os.chdir(previous)


if __name__ == '__main__':
    parser = argparse.ArgumentParser()
    parser.add_argument('--preview',type=Path,help='Write an isolated local bare repository for inspection')
    args = parser.parse_args()
    email = os.environ.pop('MIRROR_COMMIT_EMAIL', '')
    if args.preview:
        target = args.preview.resolve()
        target.mkdir()
        git('init','-q','--bare','-b','main',str(target))
        mirror(str(Path.cwd()), str(target), commit_email=email)
    else:
        if os.environ.get('GITHUB_REPOSITORY') != REPO or os.environ.get('GITHUB_REF') != 'refs/heads/main':
            raise SystemExit('Run in the official main workflow or use --preview')
        token = os.environ.pop('GH_TOKEN')
        for attempt in range(4):
            try:
                mirror(SOURCE,TARGET,token,commit_email=email)
                break
            except (subprocess.SubprocessError, OSError):
                if attempt == 3:
                    raise
                time.sleep(5 * 2**attempt)

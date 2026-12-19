#!/usr/bin/env python3
"""CNB release helper: stage binaries/contexts, build latest.json manifest, verify, and publish."""
import argparse
import base64
import shlex
import sys
import datetime
import gzip
import hashlib
import io
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import tarfile
import tempfile
import urllib.error
import urllib.request

ROOT = Path(__file__).resolve().parents[1]
GO = os.environ.get('MESH_GO', 'go')

VERSION_RE = re.compile(r'v(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)(?:-(?:rc|beta|alpha)\.(?:0|[1-9][0-9]*))?')
REPO_RE = re.compile(r'[a-z0-9][a-z0-9_.-]*(?:/[a-z0-9][a-z0-9_.-]*)+')
SHA256_RE = re.compile(r'^[0-9a-f]{64}$')
HTTPS_URL_RE = re.compile(r'^https://[A-Za-z0-9.-]+(:[0-9]{1,5})?(/[A-Za-z0-9._~+-]+)*$')
OCI_DIGEST_RE = re.compile(r'^[a-z0-9.-]+(:[0-9]{1,5})?(/[a-z0-9._-]+)+(:[a-zA-Z0-9._-]+)?@sha256:[0-9a-f]{64}$')


def bucket_config():
    env = os.environ
    style = env.get('S3_ADDRESSING_STYLE', 'auto')
    if style not in ('auto', 'virtual', 'path'):
        raise SystemExit('S3_ADDRESSING_STYLE must be auto, virtual or path')
    enabled = env.get('PUBLISH_WEB_ASSETS', '0')
    if enabled not in ('0', '1'):
        raise SystemExit('PUBLISH_WEB_ASSETS must be 0 or 1')
    required = ('S3_ENDPOINT', 'S3_BUCKET', 'BUCKET_PUBLIC_URL', 'AWS_ACCESS_KEY_ID', 'AWS_SECRET_ACCESS_KEY')
    if not any(env.get(k) for k in required) and enabled == '0':
        return None
    missing = [k for k in required if not env.get(k, '').strip()]
    if missing:
        raise SystemExit('Incomplete bucket config: ' + ', '.join(missing))
    public = env['BUCKET_PUBLIC_URL'].rstrip('/')
    endpoint = env['S3_ENDPOINT'].rstrip('/')
    for url in (public, endpoint):
        if not HTTPS_URL_RE.fullmatch(url) or '..' in url:
            raise SystemExit('Invalid HTTPS bucket URL')
    bucket = env['S3_BUCKET']
    prefix = env.get('S3_PREFIX', 'mesh').strip('/')
    if not re.fullmatch(r'[a-z0-9][a-z0-9.-]+', bucket) or not re.fullmatch(r'[A-Za-z0-9_-]+(?:/[A-Za-z0-9_-]+)*', prefix):
        raise SystemExit('Invalid S3_BUCKET or S3_PREFIX')
    return endpoint, f's3://{bucket}/{prefix}', public, enabled == '1'


def order(version):
    if not VERSION_RE.fullmatch(version) or len(version) > 61:
        raise SystemExit('Invalid component version: ' + version)
    parts, _, pre = version[1:].partition('-')
    name, _, number = pre.partition('.')
    return (*map(int, parts.split('.')), ('alpha', 'beta', 'rc', '').index(name), int(number or 0))


def bump(version):
    major, minor, patch, kind, number = order(version)
    if kind < 3:
        return version.rsplit('.', 1)[0] + '.' + str(number + 1)
    return f'v{major}.{minor}.{patch+1}'


def pair(center, worker):
    return f'c{center[1:]}-w{worker[1:]}'


def parse_pair(tag):
    c, _, w = tag.partition('-w')
    if not c.startswith('c') or not w:
        raise SystemExit('Expected cX.Y.Z-wX.Y.Z')
    versions = ('v'+c[1:], 'v'+w)
    for v in versions:
        order(v)
    return versions


def compatibility():
    center = (ROOT/'internal/center/compat.go').read_text(encoding='utf8')
    worker = (ROOT/'internal/worker/service.go').read_text(encoding='utf8')
    minimum = re.search(r'const minimumWorkerVersion = "([^"]+)"', center)[1]
    protocols = json.loads('[' + re.search(r'var supportedProtocols = \[\]int\{([^}]+)\}', center)[1] + ']')
    protocol = int(re.search(r'const workerProtocol = (\d+)', worker)[1])
    return dict(minimumWorkerVersion=minimum, supportedProtocols=protocols, workerProtocol=protocol)


def fingerprint(items):
    return hashlib.sha256(json.dumps(sorted(items), separators=(',', ':')).encode()).hexdigest()


def inputs():
    # Inspect exactly the Linux build graphs. Tests, ignored files and unrelated
    # dependencies must not cause spurious Worker releases.
    dist = ROOT/'web/dist'
    if not (dist/'index.html').is_file():
        raise SystemExit('Build web/dist before planning a release')
    hashes = {'web': fingerprint([(x.relative_to(dist).as_posix(), sha256_file(x)) for x in dist.rglob('*') if x.is_file()]),
              'installer': hashlib.sha256(lf_bytes(ROOT/'deploy/install.sh')).hexdigest()}
    tool = subprocess.check_output([GO, 'env', 'GOVERSION'], cwd=ROOT, env=linux_env('amd64'), text=True).strip()
    for role in ('center','worker'):
        files = {'THIRD_PARTY_NOTICES.md','third_party/workbuddy2api-panel/LICENSE'}
        meta = {('go', tool), ('recipe', '1')}  # Bump for changes to packaging or compiler flags.
        if role == 'center':
            files.update(['deploy/Dockerfile.center','web/pnpm-lock.yaml','web/package.json'])
            meta.add(('web',hashes['web']))
        else:
            files.update('deploy/'+name for name in ('Dockerfile.worker','mesh-worker.service','worker.dockerignore','compose.worker.yml','worker-docker.sh','install.sh'))
        for arch in (['amd64'] if role=='center' else ['amd64','arm64']):
            raw = subprocess.check_output([GO,'list','-mod=readonly','-deps','-json=Dir,Module,GoFiles,EmbedFiles,SFiles,SysoFiles','./cmd/'+role],
                                          cwd=ROOT,env=linux_env(arch),text=True,encoding='utf8')
            decoder = json.JSONDecoder()
            for match in re.finditer(r'(?m)^\{',raw):
                pkg, _ = decoder.raw_decode(raw,match.start())
                mod = pkg.get('Module')
                if not mod:
                    continue
                if not mod.get('Main'):
                    dep = mod.get('Replace',mod)
                    if not dep.get('Version'):
                        raise SystemExit('Local module replacements are not allowed in releases')
                    meta.add((dep['Path'],dep['Version']+'@'+dep.get('Sum','')))
                    continue
                for group in ('GoFiles','EmbedFiles','SFiles','SysoFiles'):
                    for name in pkg.get(group,[]):
                        files.add((Path(pkg['Dir'])/name).relative_to(ROOT).as_posix())
        hashes[role] = fingerprint(list(meta)+[(name,sha256_file(ROOT/name)) for name in files])
    return hashes


def make_plan(previous, hashes, requested='', mode='auto', overrides=None):
    if mode not in ('auto','center','worker','all'):
        raise SystemExit('Invalid RELEASE_MODE')
    before = previous.get('inputs', {})
    explicit = dict(zip(('center','worker'),parse_pair(requested))) if requested else (overrides or {})
    versions, build = {}, {}
    for role in ('center','worker'):
        old = previous.get(role+'Version',previous.get('version',''))
        changed = before.get(role)!=hashes[role]
        if changed and mode not in ('auto','all',role):
            raise SystemExit('Cannot omit changed component: '+role)
        rebuild = changed or mode in ('all',role)
        target = explicit.get(role) or (bump(old) if old and rebuild else old or 'v0.3.0-rc.4')
        order(target)
        if old and target!=old and mode not in ('auto','all',role):
            raise SystemExit('Version changed for excluded component: '+role)
        if old and (rebuild or target!=old) and order(target)<=order(old):
            raise SystemExit('Expected newer '+role+' version')
        versions[role+'Version'] = target
        build[role] = target!=old
    if not any(build.values()):
        raise SystemExit('No component changes; use RELEASE_MODE to force a new version')
    key = pair(versions['centerVersion'],versions['workerVersion'])
    plan = dict(schemaVersion=2, release=key, **versions, **compatibility(), inputs=hashes,
                workerRelease=key if build['worker'] else previous['workerRelease'])
    if plan['workerProtocol'] not in plan['supportedProtocols'] or order(plan['workerVersion']) < order(plan['minimumWorkerVersion']):
        raise SystemExit('Incompatible release pair')
    return dict(manifest=plan, build=build, previous=previous)


def release_context():
    env = os.environ
    event = env.get('CNB_EVENT')
    if event == 'tag_push':
        requested = env.get('CNB_BRANCH','')
        parse_pair(requested)
    elif event == 'web_trigger' and env.get('CNB_BRANCH') == 'main':
        requested = env.get('VERSION','')
        if requested:
            parse_pair(requested)
    else:
        raise SystemExit('Release requires a combination tag or manual main build')
    repo = env.get('CNB_REPO_SLUG_LOWERCASE', '')
    if not REPO_RE.fullmatch(repo) or repo.endswith('.git'):
        raise SystemExit('Invalid CNB_REPO_SLUG_LOWERCASE')
    if not env.get('CNB_TOKEN', '').strip():
        raise SystemExit('Missing built-in CNB_TOKEN')
    return repo, requested


def check_remote(repo, version):
    # Annotated tags have both a tag-object and a peeled commit ref.
    tag = 'refs/tags/' + version
    raw = subprocess.check_output(['git', 'ls-remote', f'https://cnb.cool/{repo}.git',
                                   'refs/heads/main', tag, tag + '^{}'], text=True,
                                  env={**os.environ, 'GIT_TERMINAL_PROMPT': '0'}, timeout=45)
    refs = {name: sha for sha, name in (line.split() for line in raw.splitlines())}
    if 'refs/heads/main' not in refs:
        raise SystemExit('Public main branch missing')
    commit = subprocess.check_output(['git', 'rev-parse', 'HEAD'], text=True, cwd=ROOT).strip()
    if refs['refs/heads/main'] != commit:
        raise SystemExit('Publish only from current main; sync latest.json first')
    if os.environ['CNB_EVENT'] == 'tag_push':
        if refs.get(tag + '^{}', refs.get(tag)) != commit:
            raise SystemExit('Source tag no longer points to this build')
    elif tag in refs or refs['refs/heads/main'] != commit:
        raise SystemExit('Manual release requires current main and a new version')
    try:
        cnb_api('GET', f'/{repo}/-/releases/tags/{version}', os.environ['CNB_TOKEN'])
    except urllib.error.HTTPError as exc:
        if exc.code != 404:
            raise
    else:
        raise SystemExit('Release already exists; use a new version')


def cmd_preflight(args):
    repo, requested = release_context()
    bucket = bucket_config()
    previous_path = ROOT/'latest.json'
    previous = json.loads(previous_path.read_bytes()) if previous_path.is_file() else {}
    if previous and previous.get('schemaVersion')==2:
        validate_pair(previous,repo)
        if previous.get('inputs',{}).get('installer')!=previous['scriptSha256']:
            raise SystemExit('Incorrect installer fingerprint')
    plan = make_plan(previous, inputs(), requested, os.getenv('RELEASE_MODE','auto'),
                     {role:os.getenv(role.upper()+'_VERSION') for role in ('center','worker')})
    m = plan['manifest']
    version = m['release']
    if args.remote:
        check_remote(repo, version)
    if args.env_file:
        plan_file = Path(args.env_file).with_suffix('.plan.json')
        m['assetBase'] = bucket[2] if bucket and bucket[3] else ''
        plan_file.write_text(json.dumps(plan),encoding='utf8')
        values = {'TARGET_REPO': repo, 'VERSION': version, 'BUCKET_PUBLIC_URL': bucket[2] if bucket else '',
                  'RELEASE_PLAN':str(plan_file), 'CENTER_VERSION':m['centerVersion'],'WORKER_VERSION':m['workerVersion']}
        for role, changed in plan['build'].items():
            values['BUILD_'+role.upper()] = '1' if changed else '0'
            if not changed:
                values[role.upper()+'_IMAGE'] = previous['docker'][role+'Image']
        Path(args.env_file).write_text(''.join(f'export {k}={shlex.quote(v)}\n' for k,v in values.items()), encoding='utf-8', newline='\n')
    print(f'Validated {version} -> {repo}; bucket: {bucket[1] if bucket else "off"}; web: {bool(bucket and bucket[3])}')


def publish_bucket(pub, previous=None):
    previous = previous or {}
    config = bucket_config()
    if not config:
        return
    endpoint, dest, public, web = config
    with tempfile.TemporaryDirectory() as tmp:
        # Both the asset uploader and install.sh use the same isolated CLI profile.
        profile = Path(tmp) / 'config'
        style = os.getenv('S3_ADDRESSING_STYLE', 'auto')
        profile.write_text(f'[default]\ns3 =\n    addressing_style = {style}\n', encoding='utf-8')
        upload_env = {**os.environ, 'AWS_CONFIG_FILE': str(profile), 'AWS_PROFILE': 'default'}
        upload_env.pop('CNB_TOKEN', None)
        current = json.loads((pub/'latest.json').read_bytes()) if (pub/'latest.json').exists() else {}
        if web and (previous.get('assetBase')!=public or previous.get('inputs',{}).get('web')!=current.get('inputs',{}).get('web')):
            subprocess.run([sys.executable, str(ROOT / 'scripts/publish-assets.py'), '--endpoint', endpoint,
                            '--destination', dest + '/web/assets', '--public-base', public + '/web/assets', '--upload'],
                           check=True, env=upload_env)
        script = pub / 'install.sh'
        if previous.get('scriptUrl')==public+'/install.sh' and previous.get('scriptSha256')==current.get('scriptSha256'):
            return
        subprocess.run(['aws', '--endpoint-url', endpoint, 's3', 'cp', str(script), dest + '/install.sh',
                        '--content-type', 'text/plain; charset=utf-8', '--cache-control', 'no-cache, no-store, must-revalidate'],
                       check=True, env=upload_env)
    verify_public(public + '/install.sh', script)


def verify_public(url, path):
    with urllib.request.urlopen(url, timeout=60) as response:
        if not response.url.startswith('https://') or response.read(path.stat().st_size + 1) != path.read_bytes():
            raise SystemExit('Unexpected public download: ' + path.name)


def linux_env(arch):
    return {**os.environ, 'GOOS': 'linux', 'GOARCH': arch, 'CGO_ENABLED': '0', 'GOFLAGS': '', 'GOWORK': 'off'}


def lf_bytes(path):
    return path.read_text(encoding='utf-8-sig').replace('\r\n', '\n').encode('utf-8')


def sha256_file(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()


def build_go(role, arch, output, version):
    flags = '-s -w'
    if role == 'worker':
        flags += ' -X main.version=' + version
    else:
        flags += ' -X workbuddymesh/internal/center.Version=' + version
        repo = os.getenv('TARGET_REPO', '')
        if repo:
            if not re.fullmatch(r'[A-Za-z0-9_.-]+(?:/[A-Za-z0-9_.-]+)+', repo): raise SystemExit('Invalid release repository')
            flags += ' -X workbuddymesh/internal/center.DefaultRepo=' + repo
    subprocess.run(
        [GO, 'build', '-tags=', '-mod=readonly', '-buildvcs=false', '-trimpath', '-ldflags', flags, '-o', str(output), './cmd/' + role],
        check=True,
        cwd=ROOT,
        env=linux_env(arch),
    )


def license_items(role, arch):
    env = linux_env(arch)
    goroot = subprocess.check_output([GO, 'env', 'GOROOT'], cwd=ROOT, text=True, env=env).strip()
    yield ('LICENSE-Go', (Path(goroot) / 'LICENSE').read_bytes(), 0o644)
    yield ('LICENSE-workbuddy2api-panel', (ROOT / 'third_party/workbuddy2api-panel/LICENSE').read_bytes(), 0o644)
    yield ('THIRD_PARTY_NOTICES.md', (ROOT / 'THIRD_PARTY_NOTICES.md').read_bytes(), 0o644)
    fmt = '{{if .Module}}{{if not .Module.Main}}{{.Module.Path}}@{{.Module.Version}}|{{.Module.Dir}}{{end}}{{end}}'
    mods = subprocess.check_output([GO, 'list', '-mod=readonly', '-deps', '-f', fmt, './cmd/' + role], cwd=ROOT, text=True, env=env)
    for row in sorted(set(mods.splitlines())):
        if not row:
            continue
        module, path = row.split('|', 1)
        for f in sorted(Path(path).iterdir()):
            if f.is_file() and re.match(r'^(licen[sc]e|copying|notice|ofl)([.-]|$)', f.name, re.I):
                yield (f'licenses/go/{module}/{f.name}', f.read_bytes(), 0o644)


def make_tar_gz(dest, items):
    with dest.open('wb') as raw, gzip.GzipFile(fileobj=raw, filename='', mode='wb', mtime=0) as gz:
        with tarfile.open(mode='w', fileobj=gz) as tar:
            for name, data, mode in items:
                info = tarfile.TarInfo(name)
                info.mode = mode
                info.size = len(data)
                tar.addfile(info, io.BytesIO(data))


def load_plan(version):
    if not os.getenv('RELEASE_PLAN'):
        order(version)
        return dict(build={'center':True,'worker':True},previous={},manifest={'centerVersion':version,'workerVersion':version})
    plan = json.loads(Path(os.environ['RELEASE_PLAN']).read_bytes())
    if plan['manifest']['release'] != version:
        raise SystemExit('Release plan mismatch')
    return plan


def cmd_stage(args):
    plan = load_plan(args.version)
    m = plan['manifest']
    out = Path(args.out).resolve()
    out.mkdir(parents=True,exist_ok=False)
    bucket = out/'bucket'
    bucket.mkdir()
    (bucket/'install.sh').write_bytes(lf_bytes(ROOT/'deploy/install.sh'))
    if plan['build']['worker']:
        stage_worker(out,bucket,m['workerVersion'])
    if plan['build']['center']:
        stage_center(out,m['centerVersion'],legacy_manifest(plan,bucket))
    print(f'Staged {args.version}: {plan["build"]}')


def legacy_manifest(plan,bucket):
    hashes = {'version':plan['manifest']['workerVersion'], 'script':sha256_file(bucket/'install.sh')}
    for arch in ('amd64','arm64'):
        hashes[arch] = (sha256_file(bucket/f'mesh-worker-linux-{arch}.tar.gz') if plan['build']['worker']
                        else plan['previous']['binary'][arch+'Sha256'])
    return hashes


def stage_worker(out,bucket,version):
    worker_ctx = out / 'docker' / 'worker'
    worker_ctx.mkdir(parents=True)

    for arch in ('amd64', 'arm64'):
        bin_path = worker_ctx / f'mesh-worker-{arch}'
        build_go('worker', arch, bin_path, version)
        items = [
            ('mesh-worker', bin_path.read_bytes(), 0o755),
            ('mesh-worker.service', lf_bytes(ROOT / 'deploy/mesh-worker.service'), 0o644),
            ('Dockerfile.worker', lf_bytes(ROOT / 'deploy/Dockerfile.worker'), 0o644),
            ('worker.dockerignore', lf_bytes(ROOT / 'deploy/worker.dockerignore'), 0o644),
            ('compose.worker.yml', lf_bytes(ROOT / 'deploy/compose.worker.yml'), 0o644),
            ('worker-docker.sh', lf_bytes(ROOT / 'deploy/worker-docker.sh'), 0o644),
            *license_items('worker', arch),
        ]
        make_tar_gz(bucket / f'mesh-worker-linux-{arch}.tar.gz', items)
        if arch == 'amd64':
            for rel, data, _ in license_items('worker', arch):
                p = worker_ctx / rel
                p.parent.mkdir(parents=True, exist_ok=True)
                p.write_bytes(data)

    (worker_ctx / 'Dockerfile').write_text(
        'FROM scratch\n'
        'ARG TARGETARCH\n'
        'COPY --chmod=0555 mesh-worker-${TARGETARCH} /app/mesh-worker\n'
        'COPY LICENSE-* THIRD_PARTY_NOTICES.md /app/\n'
        'COPY licenses/ /app/licenses/\n'
        'USER 10001:10001\n'
        'ENV MESH_CONTAINER=1 SSL_CERT_FILE=/etc/ssl/certs/ca-certificates.crt\n'
        'ENTRYPOINT ["/app/mesh-worker"]\n'
        'HEALTHCHECK --interval=10s --timeout=3s --start-period=5s --retries=3 CMD ["/app/mesh-worker", "--check-ready"]\n',
        encoding='utf-8',
        newline='\n',
    )


def stage_center(out,version,legacy):
    center_ctx = out / 'docker' / 'center'
    center_ctx.mkdir(parents=True)
    build_go('center', 'amd64', center_ctx / 'mesh-center', version)
    from package import web_notices
    for rel, data, _ in [*license_items('center', 'amd64'), *web_notices(shutil.which('pnpm'))]:
        p = center_ctx / rel
        p.parent.mkdir(parents=True, exist_ok=True)
        p.write_bytes(data)
    web_dist = ROOT / 'web' / 'dist'
    if not (web_dist / 'index.html').is_file():
        raise SystemExit('web/dist/index.html missing; run pnpm --dir web build first')
    shutil.copytree(web_dist, center_ctx / 'web')
    (center_ctx / 'empty').mkdir()
    (center_ctx / 'empty' / '.keep').touch()
    (center_ctx / 'release.json').write_text(json.dumps(legacy, indent=2) + '\n', encoding='utf-8', newline='\n')
    (center_ctx / 'Dockerfile').write_bytes(lf_bytes(ROOT / 'deploy/Dockerfile.center'))
    print(f'Staged CNB build artifacts for {version} at {out}')


def cmd_manifest(args):
    version = args.version
    stage = Path(args.stage).resolve()
    bucket = stage / 'bucket'
    out = Path(args.out).resolve()
    out.mkdir(parents=True, exist_ok=True)

    script_base = args.script_base.rstrip('/')
    if not HTTPS_URL_RE.fullmatch(script_base):
        raise SystemExit(f'Invalid --script-base: {script_base}')

    plan = load_plan(version)
    m = plan['manifest']
    legacy = legacy_manifest(plan,bucket)
    names = ['install.sh']
    if plan['build']['worker']:
        names += ['mesh-worker-linux-amd64.tar.gz','mesh-worker-linux-arm64.tar.gz']
        binary = {arch+'Url':f'{script_base}/mesh-worker-linux-{arch}.tar.gz' for arch in ('amd64','arm64')}
        binary.update({arch+'Sha256':legacy[arch] for arch in ('amd64','arm64')})
    else:
        binary = plan['previous']['binary']
    for name in names:
        shutil.copyfile(bucket/name,out/name)
    manifest = {
        **(m if 'release' in m else {}), 'version': m['workerVersion'],
        'publishedAt': datetime.datetime.now(datetime.timezone.utc).strftime('%Y-%m-%dT%H:%M:%SZ'),
        'scriptUrl': (os.getenv('BUCKET_PUBLIC_URL') or script_base).rstrip('/') + '/install.sh',
        'scriptSha256': legacy['script'], 'binary':binary,
        'docker': {k:v for k,v in [('workerImage',args.worker_image.strip()),('centerImage',args.center_image.strip())] if v},
    }
    (out / 'latest.json').write_text(json.dumps(manifest, indent=2) + '\n', encoding='utf-8', newline='\n')
    (out / 'release.json').write_text(json.dumps(legacy, indent=2) + '\n', encoding='utf-8', newline='\n')

    sums = ''.join(
        f'{sha256_file(out / name)}  {name}\n'
        for name in sorted(names)
    )
    (out / 'SHA256SUMS').write_text(sums, encoding='utf-8', newline='\n')
    print(f'Wrote release manifests to {out}')


def validate_pair(data, repo):
    c,w = parse_pair(data['release'])
    origin_c,origin_w = parse_pair(data['workerRelease'])
    if (c,w)!=(data['centerVersion'],data['workerVersion']) or w!=data['version'] or origin_w!=w or order(origin_c)>order(c):
        raise SystemExit('Mismatched component versions')
    if data['workerProtocol'] not in data['supportedProtocols'] or order(w)<order(data['minimumWorkerVersion']):
        raise SystemExit('Incompatible Worker')
    for role,v in [('center',c),('worker',w)]:
        image = data['docker'][role+'Image']
        if not OCI_DIGEST_RE.fullmatch(image) or not image.startswith(f'docker.cnb.cool/{repo}/{role}:{v}@'):
            raise SystemExit('Unexpected image origin or version: '+role)
    for arch in ('amd64','arm64'):
        url = f"https://cnb.cool/{repo}/-/releases/download/{data['workerRelease']}/mesh-worker-linux-{arch}.tar.gz"
        if data['binary'][arch+'Url']!=url or not SHA256_RE.fullmatch(data['binary'][arch+'Sha256']):
            raise SystemExit('Invalid Worker archive origin or checksum')


def cmd_verify(args):
    data = json.loads(Path(args.manifest).read_text(encoding='utf-8'))
    if data.get('schemaVersion')==2:
        validate_pair(data,os.environ['TARGET_REPO'])
    if not VERSION_RE.fullmatch(str(data.get('version', ''))):
        raise SystemExit('Invalid version in manifest')
    if not HTTPS_URL_RE.fullmatch(str(data.get('scriptUrl', ''))):
        raise SystemExit('Invalid scriptUrl in manifest')
    if not SHA256_RE.fullmatch(str(data.get('scriptSha256', ''))):
        raise SystemExit('Invalid scriptSha256 in manifest')
    dk = data.get('docker') or {}
    if dk.get('workerImage') and not OCI_DIGEST_RE.fullmatch(dk['workerImage']):
        raise SystemExit('Invalid docker.workerImage in manifest')
    if dk.get('centerImage') and not OCI_DIGEST_RE.fullmatch(dk['centerImage']):
        raise SystemExit('Invalid docker.centerImage in manifest')
    bn = data.get('binary') or {}
    if bn:
        for k in ('amd64Url', 'arm64Url'):
            if not HTTPS_URL_RE.fullmatch(str(bn.get(k, ''))):
                raise SystemExit(f'Invalid binary.{k} in manifest')
        for k in ('amd64Sha256', 'arm64Sha256'):
            if not SHA256_RE.fullmatch(str(bn.get(k, ''))):
                raise SystemExit(f'Invalid binary.{k} in manifest')
    if args.check_files:
        folder = Path(args.manifest).resolve().parent
        expected = {'install.sh': data['scriptSha256']}
        for arch in ('amd64', 'arm64'):
            if data.get('workerRelease')==data.get('release'):
                expected[f'mesh-worker-linux-{arch}.tar.gz'] = bn[arch + 'Sha256']
        lines = ''.join(f'{expected[name]}  {name}\n' for name in sorted(expected))
        if (folder / 'SHA256SUMS').read_text(encoding='utf8') != lines:
            raise SystemExit('Incorrect SHA256SUMS')
        for name, digest in expected.items():
            if sha256_file(folder / name) != digest:
                raise SystemExit('Checksum mismatch: ' + name)
        if not all(dk.get(role + 'Image') for role in ('center', 'worker')):
            raise SystemExit('Both image digests required')
    print(f"PASS: verified latest.json for {data['version']}")


def cnb_api(method, path, token, body=None):
    url = 'https://api.cnb.cool' + path
    raw = None if body is None else json.dumps(body).encode('utf-8')
    headers = {
        'Authorization': f'Bearer {token}',
        'Accept': 'application/vnd.cnb.api+json',
    }
    if raw is not None:
        headers['Content-Type'] = 'application/json'
    req = urllib.request.Request(url, data=raw, method=method, headers=headers)
    with urllib.request.urlopen(req, timeout=30) as resp:
        data = resp.read()
        return json.loads(data.decode('utf-8')) if data else {}


def cmd_publish_cnb(args):
    repo = args.repo.strip('/')
    version = args.version
    token = os.environ['CNB_TOKEN']
    pub = Path(args.publish_dir).resolve()
    target, requested = release_context()
    plan = load_plan(version)
    if repo!=target or (requested and version!=requested):
        raise SystemExit('Invalid release target')
    manifest = json.loads((pub / 'latest.json').read_bytes())
    base = f'https://cnb.cool/{repo}/-/releases/download/{version}'
    config = bucket_config()
    if manifest.get('release',manifest['version']) != version or manifest['scriptUrl'] != (config[2] if config else base) + '/install.sh':
        raise SystemExit('Release settings changed after build')
    # Keep credentials out of command arguments, exceptions and the cloned .git/config.
    auth = base64.b64encode(('cnb:' + token).encode()).decode()
    git_env = {**os.environ, 'GIT_TERMINAL_PROMPT': '0', 'GIT_CONFIG_COUNT': '1',
               'GIT_CONFIG_KEY_0': 'http.https://cnb.cool/.extraHeader', 'GIT_CONFIG_VALUE_0': 'Authorization: Basic ' + auth}
    with tempfile.TemporaryDirectory() as tmp:
        clone_dir = Path(tmp) / 'release-repo'
        remote = f'https://cnb.cool/{repo}.git'
        subprocess.run(['git', 'clone', '--branch', 'main', '--depth=1', remote, str(clone_dir)], env=git_env, check=True)
        if 'release' in manifest:
            validate_pair(manifest,repo)
            source = subprocess.check_output(['git','rev-parse','HEAD'],cwd=ROOT,text=True).strip()
            if source!=subprocess.check_output(['git','rev-parse','HEAD'],cwd=clone_dir,text=True).strip():
                raise SystemExit('main advanced during release, retry on the current commit')
            if not plan['build']['worker']:
                for arch in ('amd64','arm64'):
                    with urllib.request.urlopen(manifest['binary'][arch+'Url'],timeout=90) as response:
                        if not response.url.startswith('https://') or hashlib.file_digest(response,'sha256').hexdigest()!=manifest['binary'][arch+'Sha256']:
                            raise SystemExit('Reused Worker archive verification failed')
        # Advance main only after every release asset is available.
        shutil.copyfile(pub / 'latest.json', clone_dir / 'latest.json')
        shutil.copyfile(pub / 'install.sh', clone_dir / 'install.sh')
        subprocess.run(['git', 'config', 'user.name', 'cnb-release-bot'], cwd=clone_dir, check=True)
        subprocess.run(['git', 'config', 'user.email', 'release-bot@cnb.cool'], cwd=clone_dir, check=True)
        subprocess.run(['git', 'add', 'latest.json', 'install.sh'], cwd=clone_dir, check=True)
        diff = subprocess.run(['git', 'diff', '--cached', '--quiet'], cwd=clone_dir)
        if diff.returncode != 0:
            subprocess.run(['git', 'commit', '-m', f'release: {version}'], cwd=clone_dir, check=True)

        # A pushed tag already identifies the source. For a manual release the
        # Releases API creates it at the build commit, never the manifest commit.
        commit = subprocess.check_output(['git', 'rev-parse', 'HEAD'], text=True, cwd=ROOT).strip()
        rel = cnb_api('POST', f'/{repo}/-/releases', token, {
            'tag_name': version, 'target_commitish': commit, 'name': f'WorkBuddy Mesh {version}',
            'body': f'Automated CNB release for {version}.',
            'draft': False, 'prerelease': any('-' in v for v in (manifest.get('centerVersion',''), manifest['version'])),
        })
        release_id = rel['id']

        for filename in ('install.sh', 'mesh-worker-linux-amd64.tar.gz', 'mesh-worker-linux-arm64.tar.gz', 'SHA256SUMS', 'latest.json', 'release.json'):
            if filename.endswith('.tar.gz') and not plan['build']['worker']:
                continue
            fpath = pub / filename
            size = fpath.stat().st_size
            upload_meta = cnb_api(
                'POST',
                f'/{repo}/-/releases/{release_id}/asset-upload-url',
                token,
                {'asset_name': filename, 'size': size, 'overwrite': False},
            )
            put_req = urllib.request.Request(
                upload_meta['upload_url'],
                data=fpath.read_bytes(),
                method='PUT',
                headers={'Content-Type': 'application/octet-stream'},
            )
            with urllib.request.urlopen(put_req, timeout=120):
                pass
            verify_url = upload_meta.get('verify_url')
            if not verify_url or not verify_url.startswith('https://api.cnb.cool/'):
                raise SystemExit('Invalid CNB confirmation endpoint')
            vreq = urllib.request.Request(
                verify_url,
                method='POST',
                headers={'Authorization': f'Bearer {token}', 'Accept': 'application/vnd.cnb.api+json'},
            )
            with urllib.request.urlopen(vreq, timeout=30):
                pass
            verify_public(base + '/' + filename, fpath)
            print(f'Uploaded {filename} to CNB Release {version}')

        publish_bucket(pub,plan['previous'])
        subprocess.run(['git', 'push', 'origin', 'HEAD:main'], cwd=clone_dir, env=git_env, check=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    sub = parser.add_subparsers(dest='cmd', required=True)

    pre = sub.add_parser('preflight')
    pre.add_argument('--remote', action='store_true')
    pre.add_argument('--env-file')
    pre.set_defaults(func=cmd_preflight)

    p_stage = sub.add_parser('stage')
    p_stage.add_argument('--version', required=True)
    p_stage.add_argument('--out', required=True)
    p_stage.set_defaults(func=cmd_stage)

    p_man = sub.add_parser('manifest')
    p_man.add_argument('--version', required=True)
    p_man.add_argument('--stage', required=True)
    p_man.add_argument('--script-base', required=True)
    p_man.add_argument('--worker-image', default='')
    p_man.add_argument('--center-image', default='')
    p_man.add_argument('--out', required=True)
    p_man.set_defaults(func=cmd_manifest)

    p_ver = sub.add_parser('verify')
    p_ver.add_argument('--manifest', required=True)
    p_ver.add_argument('--check-files', action='store_true')
    p_ver.set_defaults(func=cmd_verify)

    p_pub = sub.add_parser('publish-cnb')
    p_pub.add_argument('--repo', required=True)
    p_pub.add_argument('--version', required=True)
    p_pub.add_argument('--publish-dir', required=True)
    p_pub.set_defaults(func=cmd_publish_cnb)

    args = parser.parse_args()
    args.func(args)


if __name__ == '__main__':
    main()

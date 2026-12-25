#!/usr/bin/env python3
"""Build a versioned, upload-only worker folder and an independent local Center Docker context."""
import argparse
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
import time

ROOT = Path(__file__).resolve().parents[1]
GO = os.environ.get('MESH_GO', 'go')
LEGACY_ARCHES = ('amd64', 'arm64')
WORKER_ARCHES = (*LEGACY_ARCHES, 'armv7')


def linux_env(arch):
    target = {'GOARCH': 'arm', 'GOARM': '7'} if arch == 'armv7' else {'GOARCH': arch}
    return {**os.environ, 'GOOS': 'linux', **target, 'CGO_ENABLED': '0', 'GOFLAGS': '', 'GOWORK': 'off'}


def license_files(directory, key, fallback=None):
    found = False
    for file in sorted(directory.iterdir()):
        if file.is_file() and re.match(r'^(licen[sc]e|copying|notice|ofl)([.-]|$)', file.name, re.I):
            found = True
            yield ('licenses/' + key + '/' + file.name, file.read_bytes(), 0o644)
    if not found and fallback is not None:
        yield from license_files(fallback, key)
    elif not found:
        raise SystemExit('Missing license text: ' + key)


def notices(role, arch):
    env = linux_env(arch)
    goroot = subprocess.check_output([GO, 'env', 'GOROOT'], cwd=ROOT, text=True, env=env).strip()
    yield ('LICENSE-Mesh', (ROOT / 'LICENSE').read_bytes(), 0o644)
    yield ('LICENSE-Go', (Path(goroot) / 'LICENSE').read_bytes(), 0o644)
    yield ('LICENSE-workbuddy2api-panel', (ROOT / 'third_party/workbuddy2api-panel/LICENSE').read_bytes(), 0o644)
    yield ('THIRD_PARTY_NOTICES.md', (ROOT / 'THIRD_PARTY_NOTICES.md').read_bytes(), 0o644)
    fmt = '{{if .Module}}{{if not .Module.Main}}{{.Module.Path}}@{{.Module.Version}}|{{.Module.Dir}}{{end}}{{end}}'
    mods = subprocess.check_output([GO, 'list', '-mod=readonly', '-deps', '-f', fmt, './cmd/' + role], cwd=ROOT, text=True, env=env)
    for row in sorted(set(mods.splitlines())):
        if row:
            module, path = row.split('|', 1)
            yield from license_files(Path(path), 'go/' + module)


def web_notices(pnpm):
    raw = subprocess.check_output([pnpm, 'licenses', 'list', '--prod', '--json'], cwd=ROOT / 'web')
    groups = json.loads(raw)
    seen = set()
    for group in groups.values():
        for entry in group:
            for path in entry['paths']:
                folder = Path(path)
                pkg = json.loads((folder / 'package.json').read_bytes())
                key = 'web/' + pkg['name'] + '@' + pkg['version']
                if key not in seen:
                    if key == 'web/victory-vendor@36.9.2':
                        # This release carries vendor licenses only, not Victory's own MIT file.
                        yield from license_files(ROOT / 'third_party/victory-vendor-36.9.2', key)
                        for vendor in sorted((folder / 'lib-vendor').iterdir()):
                            if vendor.is_dir():
                                yield from license_files(vendor, key + '/' + vendor.name)
                    else:
                        # Several Radix primitives omit the monorepo MIT text from their tarballs.
                        fallback = None
                        if (pkg['name'].startswith('@radix-ui/') and pkg.get('license') == 'MIT'
                                and isinstance(pkg.get('repository'), dict)
                                and pkg['repository'].get('url') == 'git+https://github.com/radix-ui/primitives.git'):
                            select = ROOT / 'web/node_modules/@radix-ui/react-select'
                            source = json.loads((select / 'package.json').read_bytes())
                            if source.get('license') == 'MIT' and source['repository']['url'] == pkg['repository']['url']:
                                fallback = select
                        yield from license_files(folder, key, fallback)
                    seen.add(key)


def build(role, arch, output, version):
    flags = '-s -w'
    if role == 'worker':
        flags += ' -X main.version=' + version
    else:
        flags += ' -X workbuddymesh/internal/center.Version=' + version
    subprocess.run([GO, 'build', '-tags=', '-mod=readonly', '-buildvcs=false', '-trimpath', '-ldflags', flags,
                    '-o', str(output), './cmd/' + role], check=True, cwd=ROOT,
                   env=linux_env(arch))


def lf(name):
    return (ROOT / 'deploy' / name).read_text(encoding='utf-8-sig').encode()


def digest(file):
    return hashlib.sha256(file.read_bytes()).hexdigest()


def archive(file, items):
    with file.open('wb') as stream, gzip.GzipFile(fileobj=stream, filename='', mode='wb', mtime=0) as gz:
        with tarfile.open(mode='w', fileobj=gz) as tar:
            for name, data, mode in items:
                info = tarfile.TarInfo(name)
                info.mode, info.size = mode, len(data)
                tar.addfile(info, io.BytesIO(data))


def package_workers(out, version):
    bucket = out / 'bucket'
    bucket.mkdir()
    script = bucket / 'install.sh'
    script.write_bytes(lf('install.sh'))
    manifest = {'version': version, 'script': digest(script)}
    with tempfile.TemporaryDirectory() as tmp:
        binary = Path(tmp) / 'mesh-worker'
        for arch in WORKER_ARCHES:
            build('worker', arch, binary, version)
            file = bucket / f'mesh-worker-linux-{arch}.tar.gz'
            archive(file, [('mesh-worker', binary.read_bytes(), 0o755),
                           ('mesh-worker.service', lf('mesh-worker.service'), 0o644),
                           *((name, lf(name), 0o644) for name in ('Dockerfile.worker', 'worker.dockerignore',
                                                                   'compose.worker.yml', 'worker-docker.sh')),
                           *notices('worker', arch)])
            manifest[arch] = digest(file)
    sums = ''.join(f'{digest(file)}  {file.name}\n' for file in sorted(bucket.iterdir()))
    (bucket / 'SHA256SUMS').write_bytes(sums.encode())
    (out / 'release.json').write_bytes((json.dumps(manifest, indent=2) + '\n').encode())


def package_center(out, version):
    pnpm = shutil.which('pnpm')
    if not pnpm:
        raise SystemExit('pnpm is required for the Center Web build')
    subprocess.run([pnpm, 'install', '--frozen-lockfile'], cwd=ROOT / 'web', check=True)
    subprocess.run([pnpm, 'build'], cwd=ROOT / 'web', check=True)
    ctx = out / 'center'
    ctx.mkdir()
    build('center', 'amd64', ctx / 'mesh-center', version)
    for name, data, _ in [*notices('center', 'amd64'), *web_notices(pnpm)]:
        dest = ctx / name
        dest.parent.mkdir(parents=True, exist_ok=True)
        dest.write_bytes(data)
    shutil.copytree(ROOT / 'web' / 'dist', ctx / 'web')
    shutil.copyfile(out / 'release.json', ctx / 'release.json')
    for source, name in [('Dockerfile.center', 'Dockerfile'), ('compose.center.yml', 'compose.center.yml'),
                         ('center.dockerignore', '.dockerignore')]:
        (ctx / name).write_bytes(lf(source))
    for item in ('compose.center.wg.yml','mesh-wg-helper.py','mesh-wg-helper.socket','mesh-wg-helper.service'):
        (ctx / item).write_bytes(lf(item))
    compose = ctx / 'compose.center.yml'
    compose.write_bytes(compose.read_bytes().replace(b'workbuddy-mesh-center:local', ('workbuddy-mesh-center:' + version.replace('+','-')).encode()))
    (ctx / 'empty').mkdir()
    (ctx / 'empty' / '.keep').touch()
    # Transfer hidden Docker context files too, even from graphical file managers.
    package = out / 'mesh-center-linux-amd64.tar.gz'
    archive(package, ((f'center/{f.relative_to(ctx).as_posix()}', f.read_bytes(),
                       0o755 if f.name == 'mesh-center' else 0o644)
                      for f in sorted(ctx.rglob('*')) if f.is_file()))
    (out / 'CENTER.SHA256').write_bytes(f'{digest(package)}  {package.name}\n'.encode())


def read_manifest(path):
    # Center can ship independently using a trusted, locally built Worker manifest.
    try:
        raw = path.read_bytes()
        data = json.loads(raw)
    except (OSError, ValueError) as exc:
        raise SystemExit(f'Cannot read Worker release manifest {path}: {exc}') from exc
    if (not isinstance(data, dict) or set(data) not in ({'version', 'script', *LEGACY_ARCHES}, {'version', 'script', *WORKER_ARCHES})
            or not re.fullmatch(r'v[0-9][a-zA-Z0-9.+_-]{0,60}', str(data['version']))
            or not all(isinstance(data[k], str) and re.fullmatch('[0-9a-f]{64}', data[k])
                       for k in data if k != 'version')):
        raise SystemExit(f'Invalid Worker release manifest: {path}')
    return raw


def main():
    has_center = (ROOT / 'cmd/center/main.go').is_file()
    has_worker = (ROOT / 'cmd/worker/main.go').is_file()
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--version', default='v0.2.2')
    mode = parser.add_mutually_exclusive_group()
    if has_worker:
        mode.add_argument('--workers-only', action='store_true', help='build only the Worker archives')
    if has_center:
        mode.add_argument('--manifest', type=Path, help='build Center only, using this trusted Worker release.json')
    opts = parser.parse_args()
    if not (has_center or has_worker):
        parser.error('no Center or Worker source found')
    workers_only = not has_center or getattr(opts, 'workers_only', False)
    manifest = getattr(opts, 'manifest', None)
    if not has_worker and manifest is None:
        manifest = ROOT / 'deploy/release.json'
    manifest_data = read_manifest(manifest) if manifest is not None else None
    if not re.fullmatch(r'v[0-9][a-zA-Z0-9.+_-]{0,60}', opts.version):
        parser.error('invalid version')
    dist = ROOT / 'dist'
    dist.mkdir(exist_ok=True)
    out = dist / (opts.version + ('-workers' if workers_only else ''))
    if out.exists():
        parser.error(f'{out} exists; choose a new release version')
    with tempfile.TemporaryDirectory(dir=dist) as stage:
        tmp = Path(stage) / 'release'
        tmp.mkdir()
        if manifest_data is None:
            package_workers(tmp, opts.version)
        else:
            (tmp / 'release.json').write_bytes(manifest_data)
        if not workers_only:
            package_center(tmp, opts.version)
        # Windows can briefly hold newly written binaries open. Keep the
        # completed tree private until the whole release can be renamed.
        for attempt in range(7):
            if out.exists():
                parser.error(f'{out} exists; choose a new release version')
            try:
                tmp.rename(out)
                break
            except PermissionError as exc:
                if os.name != 'nt' or exc.winerror not in (5, 32) or attempt == 6:
                    raise
                time.sleep(0.2 * (2 ** attempt))
    print(f'Release: {out}')
    if (out / 'bucket').is_dir():
        print(f'Upload only: {out / "bucket"}')


if __name__ == '__main__':
    main()

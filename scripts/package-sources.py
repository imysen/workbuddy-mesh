#!/usr/bin/env python3
"""Export independent, buildable Center and Worker source directories and ZIPs."""
import argparse
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import tempfile
import zipfile

from package import ROOT, GO, digest, read_manifest

# Never export a recursive copy of the working tree or a live installation.
COMMON = (
    '.gitignore', 'go.mod', 'go.sum', 'cmd/{role}/*.go', 'internal/{role}/*.go',
    'internal/identity/*.go', 'internal/protocol/*.go', 'testdata/contracts/receipt.json',
    'center.openapi.yaml', 'worker.openapi.yaml', 'inference.openapi.yaml',
    'docs/operations.md', 'LICENSE', 'THIRD_PARTY_NOTICES.md', 'UPSTREAMS.md',
    'third_party/workbuddy2api-panel/LICENSE', 'scripts/package.py',
    'scripts/verify-release.py', 'scripts/smoke-linux.py',
)
CENTER = (
    'internal/center/bootstrap.sh', 'internal/center/ddns.sh', 'deploy/mesh-wg-helper.*', 'deploy/compose.center.wg.yml', 'deploy/compose.center.cnb.yml', 'scripts/publish-assets.py', 'scripts/test-wg-helper.py', 'docs/mesh-operations.md', 'internal/terminal/*.go', 'deploy/Dockerfile.center', 'deploy/center.dockerignore',
    'deploy/compose.center.yml', 'scripts/dev.ps1', 'scripts/mesh-integration.py',
    'web/.gitignore', 'web/package.json', 'web/pnpm-lock.yaml', 'web/index.html',
    'web/tsconfig.json', 'web/vite.config.ts', 'web/public/assets/favicon-32x32.png', 'web/public/assets/licenses/*.txt', 'web/src/styles/fonts/*.woff2',
    'web/src/**/*.ts', 'web/src/**/*.tsx', 'web/src/**/*.css',
)
WORKER = (
    'deploy/Dockerfile.worker', 'deploy/worker.dockerignore', 'deploy/compose.worker.yml', 'deploy/worker-docker.sh',
    'internal/worker/README.md', 'deploy/install.sh', 'deploy/mesh-worker.service',
    'deploy/worker.beijing.example.json', 'deploy/worker.ningbo.example.json',
)


def write(path, text):
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(text.strip() + '\n', encoding='utf-8', newline='\n')


def text(name):
    return (ROOT / name).read_text(encoding='utf-8-sig')


def documents(out, role, version):
    write(out / 'README.md', text(f'scripts/sources/{role}.md').replace('{{version}}', version))
    write(out / 'AGENTS.md', text('AGENTS.md').split('<!-- task-decomposer:')[0])
    manual = text('deploy/README.md')
    common = manual[manual.index('## 3. '):manual.index('## 4. ')]
    upgrade = manual[manual.index('## 5. '):manual.index('## 6. ')]
    upgrade = upgrade.replace('`python scripts/package.py --workers-only', '在 Worker 源码目录运行 `python scripts/package.py')
    if role == 'center':
        body = manual[manual.index('## 2. '):manual.index('## 5. ')]
        body = '## 1. 准备文件\n\n按[中控构建说明](../README.md)生成中控归档和校验文件。节点包与存储桶目录由 Worker 项目单独生成。\n\n' + body
    else:
        body = common.replace('## 3. 快捷添加节点', '## 快捷添加节点')
        body = '先按[构建说明](../README.md)生成 `bucket/` 和 `release.json`，中控须已部署。\n\n' + body
        upgrade = upgrade.replace('## 5. ', '## ')
        upgrade = '\n'.join(line for line in upgrade.splitlines() if not line.startswith('- **更换中控版本'))
    write(out / 'deploy/README.md', '# WorkBuddy Mesh · 部署与恢复\n\n' + body + upgrade)
    compat = text('docs/compatibility.md').split('## 如何重现隔离联调')[0]
    if role == 'center':
        compat += '''## 可选：两端隔离联调

两份源码解压到同一父目录，在 Linux amd64 的中控源码目录内以普通用户执行。需支持 `unshare -Urn`、`iproute2`，且已构建管理站。仅在隔离测试环境使用 `meshdev`，不连接真实账号。

```sh
mkdir -p data/dev
CGO_ENABLED=0 go build -o data/dev/test-center-linux ./cmd/center
(cd ../mesh-worker-{{version}} && CGO_ENABLED=0 go build -tags meshdev -o ../mesh-center-{{version}}/data/dev/test-worker-linux ./cmd/worker)
unshare -Urn python3 -B scripts/mesh-integration.py data/dev/test-center-linux data/dev/test-worker-linux web/dist
```
'''
    write(out / 'docs/compatibility.md', compat.replace('{{version}}', version))


def copy_sources(out, role, manifest, version):
    out.mkdir()
    for pattern in COMMON + (CENTER if role == 'center' else WORKER):
        matches = sorted(ROOT.glob(pattern.format(role=role)))
        if not matches:
            raise SystemExit('Missing: ' + pattern)
        for src in matches:
            rel = src.relative_to(ROOT)
            if not src.is_file() or src.resolve() != src or any(part in {'node_modules', 'dist', 'data', '.git', 'ssh-keys', '__pycache__'} for part in rel.parts):
                raise SystemExit(f'Unsafe source: {rel}')
            dst = out / rel
            dst.parent.mkdir(parents=True, exist_ok=True)
            shutil.copyfile(src, dst)
    if role == 'center':
        (out / 'deploy/release.json').write_bytes(manifest)
    documents(out, role, version)
    subprocess.run([GO, 'mod', 'tidy'], cwd=out, check=True,
                   env={**os.environ, 'GOFLAGS': '', 'GOWORK': 'off', 'GOPROXY': 'off'})


def make_zip(folder):
    target = folder.parent / (folder.name + '.zip')
    members = {f.relative_to(folder.parent).as_posix(): f for f in sorted(folder.rglob('*')) if f.is_file()}
    with zipfile.ZipFile(target, 'x') as z:
        for name, path in members.items():
            info = zipfile.ZipInfo(name, date_time=(1980, 1, 1, 0, 0, 0))
            info.create_system = 3
            info.external_attr = (0o100755 if path.suffix in ('.py', '.sh') else 0o100644) << 16
            z.writestr(info, path.read_bytes(), compress_type=zipfile.ZIP_DEFLATED, compresslevel=9)
    with zipfile.ZipFile(target) as z:
        if z.namelist() != list(members) or any(z.read(n) != f.read_bytes() for n, f in members.items()):
            raise SystemExit('ZIP verification failed: ' + target.name)
    print(f'{target.name}: {len(members)} files, {target.stat().st_size:,} bytes')
    return f'{digest(target)}  {target.name}'


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--out', type=Path, help='new output directory (never overwrites an existing export)')
    parser.add_argument('--manifest', type=Path, help='trusted local Worker release.json')
    args = parser.parse_args()
    version = 'v' + json.loads((ROOT / 'web/package.json').read_bytes())['version']
    if not re.fullmatch(r'v[0-9][a-zA-Z0-9.+_-]{0,60}', version):
        parser.error('invalid source version')
    manifest = read_manifest(args.manifest or ROOT / 'dist' / version / 'release.json')
    target = (args.out or ROOT / 'dist' / ('sources-' + version)).resolve()
    if target.exists():
        parser.error(f'{target} already exists; select a new --out directory')
    target.parent.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(dir=target.parent) as temp:
        stage = Path(temp) / 'export'
        stage.mkdir()
        sums = []
        for role in ('center', 'worker'):
            folder = stage / f'mesh-{role}-{version}'
            copy_sources(folder, role, manifest, version)
            sums.append(make_zip(folder))
        write(stage / 'SHA256SUMS', '\n'.join(sums))
        write(stage / 'README.md', text('scripts/sources/index.md').replace('{{version}}', version))
        stage.rename(target)
    print('Source export:', target)


if __name__ == '__main__':
    main()

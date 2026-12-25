#!/usr/bin/env python3
"""Verify a local release, optionally run the actual Linux installer preflight and isolated startup."""
import argparse
import hashlib
import json
import platform
import subprocess
import sys
import tarfile
import tempfile
from pathlib import Path, PurePosixPath
from package import LEGACY_ARCHES, WORKER_ARCHES


def require(ok, message):
    if not ok:
        raise SystemExit(message)


def sha(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()


def files(path):
    result = {}
    with tarfile.open(path, 'r:gz') as archive:
        for info in archive:
            name = info.name
            require(info.isfile() and not PurePosixPath(name).is_absolute() and '..' not in name.split('/') and '\\' not in name and name not in result, 'unexpected archive member: ' + name)
            require(not name.endswith(('.key','.pem','.db','.env','worker.json','.map')), 'unexpected private file: ' + name)
            if name.endswith(('/mesh-center','mesh-worker')):
                require(info.mode == 0o755, 'incorrect binary mode')
            result[name] = archive.extractfile(info).read()
    return result


def elf(data, arch):
    machine = int.from_bytes(data[18:20], 'little')
    elf_class, expected = {'amd64': (2, 62), 'arm64': (2, 183), 'armv7': (1, 40)}[arch]
    require(data[:6] == b'\x7fELF' + bytes([elf_class, 1]) and machine == expected, 'incorrect ELF architecture')
    for forbidden in (b'127.0.0.1:18444',b'loopbackTransport',b'-----BEGIN OPENSSH PRIVATE KEY-----\n'):
        require(forbidden not in data, 'dev stub or embedded credential in binary')


def verify_workers(bucket, manifest):
    script=bucket/'install.sh'
    require(sha(script)==manifest['script'] and b'\r' not in script.read_bytes(), 'bad install.sh')
    expected = {'install.sh': manifest['script']}
    arches = WORKER_ARCHES if 'armv7' in manifest else LEGACY_ARCHES
    for arch in arches:
        name=f'mesh-worker-linux-{arch}.tar.gz'
        expected[name]=manifest[arch]
        require(sha(bucket/name)==manifest[arch], 'bad ' + name)
        bundle=files(bucket/name)
        fixed={'mesh-worker','mesh-worker.service','LICENSE-Mesh','LICENSE-Go','LICENSE-workbuddy2api-panel','THIRD_PARTY_NOTICES.md'}
        if b'worker-docker.sh' in script.read_bytes():
            fixed.update({'Dockerfile.worker','worker.dockerignore','compose.worker.yml','worker-docker.sh'})
            require(all(bundle.get(n, b'').strip() and b'\r' not in bundle[n] for n in fixed if n.endswith(('.worker','.dockerignore','.sh','.yml'))), 'missing or invalid Docker assets')
            require(b'--check-ready' in bundle['Dockerfile.worker'] and b'MESH_CONTAINER=1' in bundle['Dockerfile.worker'], 'missing Docker readiness check')
        require(fixed <= bundle.keys() and all(n in fixed or n.startswith('licenses/go/') for n in bundle), 'unexpected worker files')
        elf(bundle['mesh-worker'],arch)
        if arch=='amd64':
            binary=bundle['mesh-worker']
    require(set(x.name for x in bucket.iterdir()) == set(expected)|{'SHA256SUMS'}, 'unexpected upload item')
    sums=''.join(f'{v}  {k}\n' for k,v in sorted(expected.items()))
    require((bucket/'SHA256SUMS').read_bytes()==sums.encode(), 'checksum list mismatch')
    print(f'PASS: upload directory, {len(arches)} Worker architectures, checksums and production-only binaries',flush=True)
    return binary


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('release',type=Path)
    parser.add_argument('--linux-smoke',action='store_true')
    mode=parser.add_mutually_exclusive_group()
    mode.add_argument('--center-only',action='store_true',help='check only the NAS archive and Docker context')
    mode.add_argument('--worker-release',type=Path,help='verify against a separately built Worker release directory')
    args=parser.parse_args()
    root=args.release.resolve()
    ctx=root/'center'
    manifest=json.loads((root/'release.json').read_bytes())
    worker_root = args.worker_release.resolve() if args.worker_release else root
    bucket = worker_root / 'bucket'
    if args.worker_release:
        require(ctx.is_dir(), 'Center release directory required')
        require(json.loads((worker_root/'release.json').read_bytes()) == manifest, 'Worker manifest differs from Center')
    if args.center_only:
        require(ctx.is_dir() and not args.linux_smoke, 'Center release required; smoke also needs a Worker release')
    else:
        binary=verify_workers(bucket, manifest)
    if ctx.is_dir():
        archive=root/'mesh-center-linux-amd64.tar.gz'
        require((root/'CENTER.SHA256').read_bytes()==f'{sha(archive)}  {archive.name}\n'.encode(), 'bad center digest')
        tree=files(archive)
        require(json.loads(tree['center/release.json'])==manifest, 'bad embedded manifest')
        elf(tree['center/mesh-center'],'amd64')
        require({'center/Dockerfile','center/.dockerignore','center/compose.center.yml','center/web/index.html','center/empty/.keep','center/LICENSE-Mesh','center/LICENSE-Go','center/LICENSE-workbuddy2api-panel'} <= tree.keys(), 'incomplete Docker context')
        require(any(k.startswith('center/licenses/web/') for k in tree), 'missing web licenses')
        require(all((root/k).read_bytes()==v for k,v in tree.items()), 'context differs from release')
        print('PASS: NAS release, manifest, static site, Docker context and licenses',flush=True)
    if args.linux_smoke:
        require(ctx.is_dir() and sys.platform=='linux' and platform.machine()=='x86_64', 'Linux amd64 with complete release required')
        with tempfile.TemporaryDirectory() as tmp:
            worker=Path(tmp)/'mesh-worker'
            worker.write_bytes(binary)
            worker.chmod(0o700)
            require(subprocess.check_output([str(worker),'--version'],text=True).strip()==manifest['version'], 'incorrect worker version')
            subprocess.run(['sh','-n',bucket/'install.sh'],check=True,timeout=10)
            preflight=['sh',bucket/'install.sh','--check','--archive',bucket/'mesh-worker-linux-amd64.tar.gz','--amd64-sha',manifest['amd64']]
            subprocess.run(preflight,check=True,timeout=30)
            if b'worker-docker.sh' in (bucket/'install.sh').read_bytes():
                subprocess.run(preflight+['--mode','docker'],check=True,timeout=30)
            subprocess.run(['unshare','-Urn',sys.executable,'-B',Path(__file__).with_name('smoke-linux.py'),ctx/'mesh-center',worker,ctx/'web'],check=True,timeout=120)


if __name__=='__main__':
    main()

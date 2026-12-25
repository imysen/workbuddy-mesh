"""Exercise the CNB release boundary without credentials, a network or a Docker daemon."""
import argparse
import json
import importlib.util
import os
import subprocess
import sys
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

spec = importlib.util.spec_from_file_location('release', Path(__file__).with_name('cnb-release.py'))
release = importlib.util.module_from_spec(spec)
spec.loader.exec_module(release)

REPO = 'sample/mesh'
COMMIT = '1' * 40
COMPONENT = 'v0.3.0-rc.4'
VERSION = release.pair(COMPONENT, COMPONENT)
HASHES = dict(center='a',worker='b',web='c',installer='d')
CNB = dict(CNB_EVENT='tag_push', CNB_BRANCH=VERSION, CNB_REPO_SLUG_LOWERCASE=REPO,
           CNB_TOKEN='test-placeholder')
BUCKET = dict(S3_ENDPOINT='https://s3.example.org', S3_BUCKET='example',
              AWS_ACCESS_KEY_ID='test-id', AWS_SECRET_ACCESS_KEY='test-secret',
              BUCKET_PUBLIC_URL='https://cdn.example.org/mesh', PUBLISH_WEB_ASSETS='1')


@unittest.skipUnless(sys.platform.startswith('linux'), 'Linux Worker installer')
class InstallerTest(unittest.TestCase):
    def test_platform(self):
        installer = release.ROOT / 'deploy/install.sh'
        image = 'example.invalid/worker@sha256:' + 'a' * 64
        for machine, abi, expected in [
            ('aarch64', 'arm64', 'arm64, docker, linux/arm64'),
            ('aarch64', 'armhf', 'armv7, docker, linux/arm/v7'),
            ('armv7l', 'armhf', 'armv7, docker, linux/arm/v7'),
            ('armv8l', 'armhf', 'armv7, docker, linux/arm/v7'),
            ('x86_64', 'amd64', 'amd64, docker, linux/amd64'),
            ('armv6l', 'armhf', None), ('armv7l', 'armel', None),
        ]:
            with self.subTest(machine=machine, abi=abi), tempfile.TemporaryDirectory() as directory:
                for name, body in [('uname', 'case "$1" in -m) echo "$MACHINE";; *) echo Linux;; esac'),
                                   ('dpkg', 'test "$1" = --print-architecture && echo "$ABI"')]:
                    tool = Path(directory) / name
                    tool.write_text('#!/bin/sh\n' + body + '\n')
                    tool.chmod(0o755)
                env = dict(os.environ, PATH=directory + ':' + os.environ['PATH'], MACHINE=machine, ABI=abi)
                proc = subprocess.run(['sh', installer, '--check', '--mode', 'docker', '--image', image],
                                      env=env, capture_output=True, text=True, timeout=10)
                if expected:
                    self.assertEqual(proc.returncode, 0, proc.stderr)
                    self.assertIn(expected, proc.stdout)
                else:
                    self.assertNotEqual(proc.returncode, 0)
                    self.assertIn('armel' if abi == 'armel' else machine, proc.stderr)

    def test_wireguard_preflight(self):
        bootstrap = (release.ROOT / 'internal/center/bootstrap.sh').read_text(encoding='utf-8')
        probe = bootstrap[bootstrap.index('ensure_tools()'):bootstrap.index('install -d -m 700')]
        # Keep every kernel, package and interface operation inside a private fixture.
        probe = (probe.replace('/sys/module/wireguard', './module').replace('/dev/net/tun', './tun')
                 .replace('/var/run/wireguard/', './').replace('/run/mesh-wg.', './mesh-wg.'))
        harness = r"""set -eu
export scenario
armbian=1
ca_bundle=bundle
fail(){ echo "$1" >&2; exit 1; }
ip(){
    [ "$1" = link ] && [ "$3" = dev ] || exit 2
    if [ "$2" = show ]; then
        if [ "$4" = wg0 ]; then [ "$scenario" = conflict ]; else [ -e interface ]; fi
        return
    fi
    case "$4" in meshwg[0-9]*) ;; *) exit 2;; esac
    echo "$2" >>events
    if [ "$2" = del ]; then rm -f interface; return; fi
    case "$scenario" in
        native) : >interface ;;
        denied) echo 'RTNETLINK answers: Operation not permitted' >&2; return 1 ;;
        *) return 1 ;;
    esac
}
"""
        wg = r"""#!/bin/sh
[ "$1" = show ] && [ "$3" = public-key ] || exit 2
if [ "$2" = wg0 ]; then [ "$scenario" = existing ]; exit $?; fi
echo verify >>events
[ -e interface ] && [ "$scenario" != broken ]
"""
        quick = r"""#!/bin/sh
set -eu
[ "$(cat "$2")" = '[Interface]' ] || exit 2
case "$2" in ./mesh-wg.*/meshwg*.conf) ;; *) exit 2;; esac
command -v wireguard-go >/dev/null || exit 2
echo "$1" >>events
if [ "$1" = up ]; then
    : >interface
    [ "$scenario" != up_failure ]
else
    rm -f interface
fi
"""
        apt = r"""#!/bin/sh
set -eu
echo "$*" >>events
[ "$1" = install ] || exit 0
[ "$scenario" != no_package ] || exit 100
ln -s /bin/true wireguard-go
"""
        install = 'update install -y --no-install-recommends wireguard-go'
        cases = [
            ('existing', '', ''), ('native', 'add del', ''),
            ('conflict', '', '拒绝接管'), ('denied', 'add', '权限'),
            ('module', 'add', '内核模块'), ('no_tun', 'add', 'TUN'),
            ('preinstalled', 'add up verify down', ''),
            ('install', 'add ' + install + ' up verify down', ''),
            ('no_package', 'add ' + install, '安装 wireguard-go 失败'),
            ('broken', 'add up verify down', '隧道验证失败'),
            ('up_failure', 'add up down', '隧道验证失败'),
        ]
        for scenario, expected, error in cases:
            with self.subTest(scenario=scenario), tempfile.TemporaryDirectory() as directory:
                root = Path(directory)
                (root / 'bundle').write_text('test')
                (root / 'events').touch()
                if scenario != 'no_tun':
                    (root / 'tun').symlink_to('/dev/null')
                if scenario == 'module':
                    (root / 'module').touch()
                if scenario not in ('install', 'no_package'):
                    (root / 'wireguard-go').symlink_to('/bin/true')
                for tool in ('mktemp', 'cat', 'rm', 'rmdir', 'ln', 'timeout'):
                    (root / tool).symlink_to('/usr/bin/' + tool if Path('/usr/bin/' + tool).exists() else '/bin/' + tool)
                for tool in ('curl', 'flock', 'tar', 'gzip', 'python3'):
                    (root / tool).symlink_to('/bin/true')
                for name, body in [('wg', wg), ('wg-quick', quick), ('apt-get', apt)]:
                    (root / name).write_text(body)
                    (root / name).chmod(0o755)
                proc = subprocess.run(['/bin/sh', '-c', harness + probe], cwd=directory,
                                      env={'scenario':scenario, 'PATH':directory}, capture_output=True,
                                      text=True, encoding='utf-8', timeout=10)
                self.assertEqual(proc.returncode, int(bool(error)), proc.stderr)
                self.assertIn(error, proc.stderr)
                self.assertEqual(' '.join((root / 'events').read_text().split()), expected, proc.stderr)
                self.assertFalse((root / 'interface').exists())
                self.assertEqual(list(root.glob('mesh-wg.*')), [])


class ReleaseTest(unittest.TestCase):
    def test_isolated_asset_commands(self):
        # Match the exact interpreter flags used by the two private CI steps.
        env = {k: os.environ[k] for k in ('SYSTEMROOT', 'PATH') if k in os.environ}
        for command, code, message in [('sync-assets', 1, 'Asset synchronization failed'),
                                       ('retain-assets', 0, 'asset maintenance incomplete')]:
            with self.subTest(command=command):
                proc = subprocess.run([sys.executable, '-I', '-B', release.__file__, command,
                                       '--publish-dir', '.'], env=env, capture_output=True, text=True)
                self.assertEqual(proc.returncode, code)
                self.assertIn(message, proc.stdout + proc.stderr)

    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.env = self.root / 'release.env'
        for name,value in [('inputs',lambda:HASHES), ('ROOT',self.root)]:
            stub=patch.object(release,name,value)
            stub.start()
            self.addCleanup(stub.stop)
        policy=patch.object(release,'compatibility',return_value=dict(minimumWorkerVersion='v0.3.0-rc.1',supportedProtocols=[1],workerProtocol=1))
        policy.start()
        self.addCleanup(policy.stop)
        self.opts = argparse.Namespace(remote=False, env_file=self.env)

    def test_upyun_isolation(self):
        cfg = dict(MESH_STORAGE='upyun', BUCKET_PUBLIC_URL='https://cdn.example.org/mesh', PUBLISH_WEB_ASSETS='1')
        with patch.dict(os.environ, {**CNB, **cfg}, clear=True):
            release.cmd_preflight(self.opts)
            plan = self.env.with_suffix('.plan.json')
            os.environ['RELEASE_PLAN'] = str(plan)
            manifest = json.loads(plan.read_bytes())['manifest']
            script = self.root/'install.sh'
            script.write_bytes(b'installer')
            digest = release.sha256_file(script)
            manifest.update(scriptUrl=f'https://cnb.cool/{REPO}/-/releases/download/{VERSION}/install.sh', scriptSha256=digest)
            pub = self.root/'publish'
            pub.mkdir()
            script.rename(pub/'install.sh')
            dist = self.root/'web/dist/assets'
            dist.mkdir(parents=True)
            for name in ('index-aBCDE_12.js','key.pem','raw.js','index-abcdefgh.html','app-11223344.js.map'):
                (dist/name).write_bytes(b'chunk')
            manifest['inputs']['web'] = release.web_fingerprint(dist.parent)
            (pub/'latest.json').write_text(json.dumps(manifest))
            args = argparse.Namespace(publish_dir=pub, cmd='sync-assets')
            with self.assertRaises(SystemExit):
                release.cmd_upyun(args)
            secret = dict(UPYUN_OPERATOR='demo',UPYUN_BUCKET='example',UPYUN_SIGNING_KEY='a'*32)
            self.assertNotIn(secret['UPYUN_SIGNING_KEY'], self.env.read_text()+plan.read_text())
            os.environ.update(secret)
            with patch.object(release, 'upyun_request', side_effect=[(404,b''),(201,b''),(200,b'installer')]) as api, patch.object(release,'check_cdn') as read:
                release.cmd_upyun(args)
                self.assertEqual([call.args[:2] for call in api.call_args_list], [
                    ('GET','/example/mesh/web/assets/index-aBCDE_12.js'),
                    ('PUT','/example/mesh/web/assets/index-aBCDE_12.js'),('GET',f'/example/mesh/install/{digest}/install.sh')])
                self.assertEqual(read.call_count, 2)
                self.assertFalse(set(secret) & set(os.environ))
            os.environ.update(secret)
            with patch.object(release,'upyun_request', return_value=(200,b'unrelated')) as api, self.assertRaises(SystemExit):
                release.cmd_upyun(args)
            self.assertEqual(api.call_count, 1)
            (self.root/'latest.json').write_text(json.dumps(manifest))
            os.environ.update(secret)
            with patch.object(release,'upyun_request',return_value=(200,b'installer')) as api, patch.object(release,'check_cdn'):
                release.cmd_assets(args)
                self.assertEqual(api.call_count,1)
                self.assertTrue(api.call_args.args[1].endswith('/install.sh'))

    def test_retention_reuse_rollback_and_retries(self):
        shared = 'vendor-12345678.js'
        def version(i):
            return {shared: 'a'*64, f'index-{i:08}.js': release.hashlib.sha256(str(i).encode()).hexdigest()}
        index = '_meta/web-history-v1.json'
        state = dict(schema=1, versions=[version(i) for i in range(10,0,-1)], pending={})
        objects = {index:json.dumps(state).encode(), 'web/assets/index-00000001.js':b'1',
                   'web/assets/index-00000002.js':b'changed', 'web/assets/other-12345678.js':b'unknown'}
        deletes = []
        def request(method, rel, body=None, mime=None):
            if method == 'GET':
                return (200,objects[rel]) if rel in objects else (404,b'')
            if method == 'PUT':
                self.assertEqual((rel,mime),(index,'application/json'))
                objects[rel] = body
                return 200,b''
            self.assertEqual(method,'DELETE')
            self.assertIn(rel.split('/')[-1],json.loads(objects[index])['pending'])
            deletes.append(rel)
            if len(deletes) == 1:
                return 403,b''
            del objects[rel]
            return 200,b''
        release.retain_assets(request,version(10),10)
        self.assertEqual(deletes,[])
        release.retain_assets(request,version(11),10)
        self.assertEqual(len(json.loads(objects[index])['versions']),10)
        release.retain_assets(request,version(1),10)  # rollback rescues a queued asset
        self.assertEqual(len(deletes),1)
        self.assertEqual(list(json.loads(objects[index])['pending']),['index-00000002.js'])
        release.retain_assets(request,version(12),10)
        self.assertEqual(len(deletes),1)
        objects['web/assets/index-00000002.js']=b'2'
        release.retain_assets(request,version(12),10)
        self.assertEqual(deletes,['web/assets/index-00000001.js','web/assets/index-00000002.js'])
        self.assertEqual(json.loads(objects[index])['pending'],{})
        self.assertIn('web/assets/other-12345678.js',objects)

    def test_inventory_integrity_and_paths(self):
        current = {'index-abcdefgh.js':'a'*64}
        for bad in ['../evil-12345678.js','install.sh','index.html','a.js.map','key.pem','web/assets/index-abcdefgh.js']:
            with self.assertRaises(ValueError):
                release.retention_plan(dict(schema=1,versions=[],pending={bad:'b'*64}),current,10)
        with self.assertRaises(ValueError):
            release.retention_plan(dict(schema=1,versions=[],pending={'index-abcdefgh.js':'b'*64}),current,10)
        old = dict(schema=1,versions=[{'old-12345678.js':'a'*64}],pending={})
        with patch.object(release,'upyun_request',side_effect=[(200,json.dumps(old).encode()),(200,b''),(200,b'corrupt')]) as req:
            with self.assertRaises(ValueError):
                release.retain_assets(req,current,1)
            self.assertEqual([c.args[0] for c in req.call_args_list],['GET','PUT','GET'])

    @patch.dict(os.environ, BUCKET, clear=True)
    def test_no_storage_details_in_ci_errors(self):
        args = argparse.Namespace(publish_dir=self.root,cmd='sync-assets')
        with patch.object(release,'publish_bucket',side_effect=RuntimeError(str(BUCKET))), self.assertRaises(SystemExit) as err:
            release.cmd_assets(args)
        for name in ('S3_ENDPOINT','BUCKET_PUBLIC_URL','AWS_SECRET_ACCESS_KEY'):
            self.assertNotIn(BUCKET[name],str(err.exception))

    def test_independent_versions(self):
        first = release.make_plan({},HASHES)['manifest']
        self.assertEqual(first['release'],VERSION)
        center = release.make_plan(first,dict(HASHES,center='new'))
        self.assertEqual(center['build'],dict(center=True,worker=False))
        self.assertEqual(center['manifest']['workerRelease'],VERSION)
        self.assertEqual(center['manifest']['release'],'c0.3.0-rc.5-w0.3.0-rc.4')
        worker = release.make_plan(first,dict(HASHES,worker='new'))
        self.assertEqual(worker['build'],dict(center=False,worker=True))
        self.assertEqual(worker['manifest']['release'],'c0.3.0-rc.4-w0.3.0-rc.5')
        self.assertEqual(release.bump('v2.5.9'),'v2.5.10')
        self.assertIsNone(release.make_plan(first,HASHES))
        with self.assertRaises(SystemExit):
            release.make_plan(first,dict(HASHES,worker='new'),mode='center')
        with self.assertRaises(SystemExit):
            release.make_plan(first,dict(HASHES,center='new'),VERSION)

    def test_channel_and_scope(self):
        first = release.make_plan({}, HASHES)['manifest']
        upgraded = release.make_plan(first, HASHES, mode='center', channel='stable')
        self.assertEqual(upgraded['manifest']['release'], 'c0.3.0-w0.3.0-rc.4')
        self.assertEqual(upgraded['manifest']['workerRelease'], VERSION)
        stable = release.make_plan(first, HASHES, mode='all', channel='stable')['manifest']
        self.assertEqual(stable['release'], 'c0.3.0-w0.3.0')
        for channel, version in [('rc', 'v0.3.1-rc.1'), ('stable', 'v0.3.1')]:
            plan = release.make_plan(stable, dict(HASHES, worker='changed'), channel=channel)
            self.assertEqual(plan['manifest']['workerVersion'], version)
            self.assertFalse(plan['build']['center'])
        self.assertIsNone(release.make_plan(first, HASHES, channel='rc'))
        for channel, target in [('stable', 'v1.0.0-rc.2'), ('rc', 'v1.0.0'), ('unknown', '')]:
            with self.assertRaises(SystemExit):
                release.make_plan(first, HASHES, mode='all', channel=channel, overrides={'center':target})
        with self.assertRaises(SystemExit):
            release.make_plan(first, HASHES, requested=VERSION)

    @patch.dict(os.environ, {**CNB, 'CNB_EVENT':'web_trigger', 'CNB_BRANCH':'main',
                             'RELEASE_NOTES':'First line\n* Markdown `$x`', 'RELEASE_CHANNEL':'rc'}, clear=True)
    def test_manual_notes_and_skip(self):
        release.cmd_preflight(self.opts)
        plan = json.loads(self.env.with_suffix('.plan.json').read_bytes())
        self.assertEqual(plan['notes'], os.environ['RELEASE_NOTES'])
        self.assertNotIn('Markdown', self.env.read_text())
        self.assertNotIn('notes', plan['manifest'])
        (self.root/'latest.json').write_text(json.dumps({'version':COMPONENT,'inputs':HASHES}))
        self.opts.remote = True
        with patch.object(release, 'check_remote') as remote, self.assertRaises(SystemExit) as stop:
            release.cmd_preflight(self.opts)
        self.assertEqual(stop.exception.code, 78)
        remote.assert_not_called()

    @patch.object(release.time, 'sleep')
    def test_storage_retry(self, sleep):
        with patch.object(release, 'upyun_once', side_effect=[TimeoutError(), (503,b''), (200,b'ok')]):
            self.assertEqual(release.upyun_request('GET','/sample','demo',b''), (200,b'ok'))
        self.assertEqual(sleep.call_count, 2)
        with patch.object(release, 'upyun_once', return_value=(403,b'')) as req:
            self.assertEqual(release.upyun_request('GET','/sample','demo',b''), (403,b''))
            req.assert_called_once()

    def test_config_modes(self):
        for settings in ({}, BUCKET, {**BUCKET, 'PUBLISH_WEB_ASSETS': '0'}):
            with patch.dict(os.environ, {**CNB, **settings, 'VERSION': 'v9.9.9'}, clear=True):
                release.cmd_preflight(self.opts)
                text = self.env.read_text()
                self.assertIn(VERSION, text)
                self.assertNotIn('test-', text)
                self.assertNotIn('https://cdn.example.org/mesh', text + self.env.with_suffix('.plan.json').read_text())
        for override in ({'CNB_REPO_SLUG_LOWERCASE': ''}, {'CNB_TOKEN': ''}, {'S3_ADDRESSING_STYLE': 'bad'}, {'CNB_BRANCH': 'v1;echo'},
                         {'S3_BUCKET': 'example'}, {'PUBLISH_WEB_ASSETS': '1'}, {**BUCKET, 'S3_PREFIX': '../bad'}):
            with patch.dict(os.environ, {**CNB, **override}, clear=True), self.assertRaises(SystemExit):
                release.bucket_config()
                release.cmd_preflight(self.opts)

    @patch.dict(os.environ, CNB, clear=True)
    def test_single_repo_uses_source_tag(self):
        missing = release.urllib.error.HTTPError('https://api.cnb.cool/test', 404, 'missing', {}, None)
        self.opts.remote = True
        main = COMMIT + '\trefs/heads/main\n'
        tag = 'refs/tags/' + VERSION
        for line in (COMMIT + '\t' + tag, '2' * 40 + '\t' + tag + '\n' + COMMIT + '\t' + tag + '^{}'):
            with patch.object(release.subprocess, 'check_output', side_effect=[main + line, COMMIT]), \
                    patch.object(release, 'cnb_api', side_effect=missing):
                release.cmd_preflight(self.opts)
        with patch.object(release.subprocess, 'check_output', side_effect=[main + line, COMMIT]), \
                patch.object(release, 'cnb_api', return_value={'id': 'existing'}), self.assertRaises(SystemExit):
            release.cmd_preflight(self.opts)
        os.environ.update(CNB_EVENT='web_trigger', CNB_BRANCH='main', VERSION=VERSION)
        with patch.object(release.subprocess, 'check_output', side_effect=[main, COMMIT]), \
                patch.object(release, 'cnb_api', side_effect=missing):
            release.cmd_preflight(self.opts)
        with patch.object(release.subprocess, 'check_output', side_effect=[main + line, COMMIT]), self.assertRaises(SystemExit):
            release.cmd_preflight(self.opts)

    @patch.dict(os.environ, {**CNB, **BUCKET}, clear=True)
    def test_s3_profile_applies_to_both_uploads(self):
        def capture(cmd, **kw):
            env = kw['env']
            self.assertNotIn('CNB_TOKEN', env)
            profiles.append(Path(env['AWS_CONFIG_FILE']).read_text())
        for mode in ('path', 'virtual', 'auto'):
            os.environ['S3_ADDRESSING_STYLE'] = mode
            profiles = []
            with patch.object(release.subprocess, 'run', capture), patch.object(release, 'verify_public'):
                release.publish_bucket(self.root)
            self.assertEqual(len(profiles), 2)
            self.assertEqual(profiles[0], profiles[1])
            self.assertIn('addressing_style = ' + mode, profiles[0])

    @patch.object(release.subprocess, 'check_output', return_value=COMMIT)
    @patch.dict(os.environ, {**CNB, **BUCKET}, clear=True)
    def test_download_failure_does_not_advance_main(self, _rev_parse):
        pub = self.root / 'publish'
        bucket = self.root / 'bucket'
        bucket.mkdir()
        for name in ('install.sh', 'mesh-worker-linux-amd64.tar.gz', 'mesh-worker-linux-arm64.tar.gz', 'mesh-worker-linux-armv7.tar.gz'):
            (bucket / name).write_bytes(name.encode())
        base = f'https://cnb.cool/{REPO}/-/releases/download/{VERSION}'
        release.cmd_preflight(self.opts)
        os.environ.update(RELEASE_PLAN=str(self.env.with_suffix('.plan.json')),TARGET_REPO=REPO)
        image = f'docker.cnb.cool/{REPO}/worker:{COMPONENT}@sha256:' + 'a' * 64
        opts = argparse.Namespace(stage=self.root, version=VERSION, script_base=base, out=pub,
                                  worker_image=image, center_image=image.replace('/worker:', '/center:'),
                                  manifest=pub/'latest.json', check_files=True, repo=REPO, publish_dir=pub)
        release.cmd_manifest(opts)
        release.cmd_verify(opts)
        def git_and_aws(cmd, **kwargs):
            if cmd[:2] == ['git','clone']:
                Path(cmd[-1]).mkdir()
            self.assertNotIn(CNB['CNB_TOKEN'], ' '.join(cmd))
            calls.append(cmd)
            return argparse.Namespace(returncode=1)
        def check(url, path):
            if url == failure:
                raise SystemExit('Public object unavailable')
        meta = dict(id='mock', upload_url='https://storage.example.org/test', verify_url='https://api.cnb.cool/test')
        self.assertNotIn('assetBase', opts.manifest.read_text())
        self.assertNotIn(BUCKET['BUCKET_PUBLIC_URL'], opts.manifest.read_text())
        self.assertEqual(json.loads(opts.manifest.read_bytes())['scriptUrl'], base + '/install.sh')
        for failure in (base + '/install.sh', None):
            calls = []
            with patch.object(release.subprocess, 'run', git_and_aws), patch.object(release, 'cnb_api', return_value=meta) as api, \
                    patch.object(release.urllib.request, 'urlopen'), patch.object(release, 'verify_public', check):
                if failure:
                    with self.assertRaises(SystemExit):
                        release.cmd_publish_cnb(opts)
                    self.assertFalse(any('HEAD:main' in c for c in calls))
                else:
                    release.cmd_publish_cnb(opts)
                    self.assertFalse(any(c[:2] == ['git','tag'] for c in calls))
                    self.assertEqual(api.call_args_list[0].args[-1]['target_commitish'], COMMIT)
                    self.assertIn('HEAD:main', calls[-1])
                    self.assertTrue(all(c[0] == 'git' for c in calls))
        first = json.loads(opts.manifest.read_bytes())
        self.assertEqual(first['binary']['armv7Url'], base + '/mesh-worker-linux-armv7.tar.gz')
        old = dict(first, binary=first['binary'].copy())
        old['binary'].pop('armv7Sha256')
        with self.assertRaises(SystemExit):
            release.validate_pair(old, REPO)
        old['binary'].pop('armv7Url')
        release.validate_pair(old, REPO)
        plan = release.make_plan(first,dict(HASHES,center='new'))
        Path(os.environ['RELEASE_PLAN']).write_text(json.dumps(plan))
        second = self.root/'center-only'
        new = argparse.Namespace(**vars(opts))
        new.version=plan['manifest']['release']
        new.center_image=opts.center_image.replace(COMPONENT,'v0.3.0-rc.5')
        new.out=second
        new.manifest=second/'latest.json'
        new.script_base=base.replace(VERSION,new.version)
        release.cmd_manifest(new)
        release.cmd_verify(new)
        result=json.loads(new.manifest.read_bytes())
        self.assertFalse(list(second.glob('*.tar.gz')))
        self.assertEqual(first['binary'],result['binary'])
        self.assertEqual(first['docker']['workerImage'],result['docker']['workerImage'])
        with patch.object(release.subprocess,'run') as upload:
            release.publish_bucket(second,first)
            upload.assert_not_called()
        (pub / 'install.sh').write_bytes(b'changed')
        with self.assertRaises(SystemExit):
            release.cmd_verify(opts)


if __name__ == '__main__':
    unittest.main()

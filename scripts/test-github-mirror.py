"""Exercise the public history boundary with local Git repositories, offline."""
import json
import os
from functools import partial
from pathlib import Path
import importlib.util
from unittest.mock import patch
import tempfile
import unittest

spec = importlib.util.spec_from_file_location('public_mirror', Path(__file__).with_name('github-mirror.py'))
module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)
mirror, git = partial(module.mirror, commit_email='public@example.invalid'), module.git
TAG = 'c1.0.0-w1.0.0'


class MirrorTest(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.addCleanup(os.chdir, os.getcwd())
        os.chdir(temp.name)
        self.source = str(Path('source').resolve())
        self.target = str(Path('target.git').resolve())
        git('init', '-q', '-b', 'main', self.source)
        git('init', '-q', '-b', 'main', '--bare', self.target)
        os.chdir(self.source)
        git('config', 'user.name', 'Test')
        git('config', 'user.email', 'test@example.invalid')
        git('config', 'commit.gpgSign', 'false')
        git('config', 'core.autocrlf', 'false')
        self.commit('.cnb.yml', 'url: https://legacy.example.invalid/mesh\n', 'old site')
        self.old = git('rev-parse', 'HEAD:.cnb.yml').decode().strip()
        settings = patch.multiple(module, ROOT=git('rev-parse','HEAD').decode().strip(), OLD={self.old})
        settings.start()
        self.addCleanup(settings.stop)
        self.commit('.cnb.yml', 'url: example\n', 'clean source')
        git('tag', TAG)

    @staticmethod
    def commit(name, value, message):
        Path(name).write_text(value, encoding='utf8', newline='\n')
        git('add', name)
        git('commit', '-qm', message)

    def remote(self, *args):
        return git('--git-dir', self.target, *args)

    def test_map_only_root_address_in_each_role(self):
        # Same name, different address. Preserve both directions of attribution.
        git('config', 'user.email', 'other@example.invalid')
        git('commit', '--allow-empty', '-qm', 'other committer', '--author=Test <test@example.invalid>')
        git('config', 'user.email', 'test@example.invalid')
        git('commit', '--allow-empty', '-qm', 'other author', '--author=Test <other@example.invalid>')
        mirror(self.source, self.target)
        self.assertEqual(self.remote('log', '--format=%ae %ce', 'main').splitlines(), [
            b'other@example.invalid public@example.invalid',
            b'public@example.invalid other@example.invalid',
            b'public@example.invalid public@example.invalid',
            b'public@example.invalid public@example.invalid',
        ])
        self.assertEqual(git('log', '-1', '--format=%ce').strip(), b'test@example.invalid')

    def test_missing_or_malformed_mapping_never_publishes(self):
        for address in ('', 'bad', 'user@example.invalid\ncommitter bad'):
            with self.assertRaisesRegex(ValueError, 'MIRROR_COMMIT_EMAIL'):
                module.mirror(self.source, self.target, commit_email=address)
        self.assertEqual(self.remote('for-each-ref'), b'')

    def test_only_completed_releases_and_public_history(self):
        mirror(self.source, self.target)
        self.assertEqual(self.remote('tag'), b'')
        self.assertNotIn(b'legacy.example.invalid', self.remote('log', '-p', 'main'))
        self.assertEqual(self.remote('rev-parse', 'main^{tree}'), git('rev-parse', 'main^{tree}'))
        old_head = self.remote('rev-parse', 'main')
        git('config', 'user.name', 'cnb-release-bot')
        git('config', 'user.email', 'release-bot@cnb.cool')
        self.commit('latest.json', json.dumps(dict(release=TAG,centerVersion='v1.0.0',workerVersion='v1.0.0')), 'release: '+TAG)
        mirror(self.source, self.target)
        self.assertEqual(self.remote('rev-parse', TAG), old_head)
        self.assertEqual(self.remote('log', '-1', '--format=%ae %ce', 'main').strip(),
                         b'release-bot@cnb.cool release-bot@cnb.cool')
        self.assertEqual(self.remote('rev-parse', 'main^{tree}'), git('rev-parse', 'main^{tree}'))
        refs = self.remote('show-ref')
        mirror(self.source, self.target)
        self.assertEqual(self.remote('show-ref'), refs)
        self.remote('update-ref', 'refs/tags/'+TAG, 'main')
        self.commit('README.md', 'update', 'new main')
        with self.assertRaisesRegex(ValueError, 'Refusing to move'):
            mirror(self.source, self.target)
        self.assertNotEqual(self.remote('rev-parse', 'main^{tree}'), git('rev-parse', 'main^{tree}'))

    def test_divergence_preserves_github(self):
        mirror(self.source, self.target)
        git('clone', '-q', self.target, '../other')
        git('-C', '../other', '-c', 'user.name=Other', '-c', 'user.email=other@example.invalid',
            '-c', 'commit.gpgSign=false', 'commit', '--allow-empty', '-qm', 'independent')
        git('-C', '../other', 'push', '-q', 'origin', 'main')
        refs = self.remote('show-ref')
        with self.assertRaisesRegex(ValueError, 'diverged'):
            mirror(self.source, self.target)
        self.assertEqual(self.remote('show-ref'), refs)


if __name__ == '__main__':
    unittest.main()

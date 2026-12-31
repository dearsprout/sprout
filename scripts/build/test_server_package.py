import hashlib
import importlib.util
import io
import json
from pathlib import Path
import sys
import tempfile
import unittest
from unittest.mock import patch

spec = importlib.util.spec_from_file_location('package', Path(__file__).with_name('server-package.py'))
package = importlib.util.module_from_spec(spec)
spec.loader.exec_module(package)


class PackageTests(unittest.TestCase):
    def test_without_reader_skips_rust_and_overlay(self):
        with tempfile.TemporaryDirectory() as tmp:
            args = ['package', '--version', '1.0.0', '--output', tmp, '--without-document-reader', '--release-url', '']

            def compile_go(*cmd, env=None):
                if cmd[0] == 'python3':
                    return
                self.assertEqual(cmd[:2], ('go', 'build'))
                self.assertNotIn('-overlay', cmd)
                if env['GOOS'] == 'linux':
                    self.assertEqual(env['CGO_ENABLED'], '0')
                Path(cmd[cmd.index('-o') + 1]).write_bytes(b'compiled')

            with patch.object(sys, 'argv', args), patch.object(package, 'run', compile_go), \
                    patch.object(package, 'output', side_effect=['darwin arm64', 'revision']) as output:
                package.main()
                self.assertEqual([c.args[0] for c in output.call_args_list], ['go', 'git'])
            manifest = json.loads((Path(tmp) / '1.0.0/manifest.json').read_text())
            self.assertEqual(set(manifest['platforms']), set(package.TRIPLES))
            for name in ('LICENSE', 'THIRD_PARTY_NOTICES.md'):
                self.assertEqual((Path(tmp) / '1.0.0' / name).read_bytes(), (package.ROOT / name).read_bytes())
            self.assertFalse((Path(tmp) / 'install.sh').exists())
            self.assertFalse((Path(tmp) / 'llms-install.md').exists())

    def test_install_files_share_release_url(self):
        base = 'https://example.org/account/project/releases/latest/download'
        with tempfile.TemporaryDirectory() as tmp:
            args = ['package', '--version', '1.0.0', '--output', tmp, '--without-document-reader',
                    '--release-url', base + '/']
            with patch.object(sys, 'argv', args), patch.object(package, 'run'), \
                    patch.object(package, 'output', side_effect=['darwin arm64', 'revision']), \
                    patch.object(package, 'build', return_value={}):
                package.main()
            script = Path(tmp) / 'install.sh'
            self.assertIn(f"default_url='{base}'", script.read_text())
            self.assertEqual(script.stat().st_mode & 0o777, 0o755)
            guide = (Path(tmp) / 'llms-install.md').read_text()
            self.assertNotIn('<发布地址>', guide)
            self.assertNotIn('占位符', guide)
            self.assertIn(f'{base}/install.sh | sh', guide)
            self.assertIn(f'--release-url {base}', guide)
            self.assertIn('核对发布地址（须 HTTPS）和网络连通性', guide)
            self.assertIn('<发布地址>', (package.ROOT / 'llms-install.md').read_text())

    def test_defaults_to_the_public_repository(self):
        with tempfile.TemporaryDirectory() as tmp:
            with patch.object(sys, 'argv', ['package', '--version', '1.0.0', '--output', tmp, '--without-document-reader']), \
                    patch.object(package, 'run'), patch.object(package, 'output', side_effect=['darwin arm64', 'revision']), \
                    patch.object(package, 'build', return_value={}) as build:
                package.main()
            base = 'https://github.com/dearsprout/sprout/releases'
            self.assertIn(f'release.ReleaseURL={base}/latest/download', build.call_args.args[3])
            self.assertIn(f"default_url='{base}/latest/download'", (Path(tmp) / 'install.sh').read_text())
            manifest = json.loads((Path(tmp) / '1.0.0/manifest.json').read_text())
            self.assertEqual(manifest['authDefault'], 'auto')
            self.assertEqual(manifest['releaseNotesUrl'], f'{base}/tag/v1.0.0')

    def test_default_requires_rust_before_publishing(self):
        for tool in ('cargo', 'rustc'):
            with self.subTest(tool=tool), tempfile.TemporaryDirectory() as tmp:
                def probe(*cmd):
                    if cmd[0] == tool:
                        raise FileNotFoundError(tool)
                    return 'darwin arm64'

                with patch.object(sys, 'argv', ['package', '--version', '1.0.0', '--output', tmp]), \
                        patch.object(package, 'output', probe), patch.object(sys, 'stderr', io.StringIO()) as stderr, \
                        self.assertRaises(SystemExit):
                    package.main()
                for hint in (tool, 'rustup.rs', '--without-document-reader'):
                    self.assertIn(hint, stderr.getvalue())
                self.assertFalse(list(Path(tmp).iterdir()))

    def test_each_target_embeds_its_own_reader(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            reader = root / 'native'
            reader.mkdir()
            declared = (package.READER / 'payload.go').read_text()
            for target in ('darwin-arm64', 'linux-amd64'):
                binary = root / f'sprout-{target}'
                payload = root / 'decoder'
                payload.write_bytes(target.encode())

                def compile_go(*cmd, env):
                    self.assertEqual(env['GOOS'] + '-' + env['GOARCH'], target)
                    overlay = json.loads(cmd[cmd.index('-overlay') + 1].read_text())
                    source = Path(overlay['Replace'][str(reader / 'payload.go')])
                    digest = hashlib.sha256(payload.read_bytes()).hexdigest()
                    self.assertIn(digest, source.read_text())
                    self.assertEqual(source.read_text().split()[:2], declared.split()[:2])
                    self.assertEqual(env['PWD'], str(package.ROOT))
                    self.assertEqual((source.parent / 'reader').read_bytes(), payload.read_bytes())
                    binary.write_bytes(b'compiled ' + digest.encode() if embedded else b'compiled')

                embedded = True
                with patch.object(package, 'READER', reader), patch.object(package, 'run', compile_go), \
                        patch.object(package, 'output', return_value=str(payload)) as cargo:
                    entry = package.build(target, 'darwin-arm64', binary.parent, '')
                    embedded = False
                    with self.assertRaises(SystemExit):
                        package.build(target, 'darwin-arm64', binary.parent, '')
                    embedded = True
                    package.build(target, 'darwin-arm64', binary.parent, '')
                    self.assertEqual(cargo.call_args.args[2:], () if target == 'darwin-arm64'
                                     else ('x86_64-unknown-linux-musl',))
                self.assertFalse(list(reader.iterdir()))
                self.assertEqual(entry, dict(file=binary.name, size=binary.stat().st_size,
                                             sha256=hashlib.sha256(binary.read_bytes()).hexdigest()))


if __name__ == '__main__':
    unittest.main()

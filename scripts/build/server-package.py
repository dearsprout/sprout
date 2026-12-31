#!/usr/bin/env python3
"""Build one self-contained executable per target and a shared release manifest."""
import argparse
import datetime
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import tempfile
from urllib.parse import urlsplit

ROOT = Path(__file__).resolve().parents[2]
READER = ROOT / 'internal/adapters/document/read'
REPOSITORY = 'https://github.com/dearsprout/sprout'
TRIPLES = {'darwin-arm64': 'aarch64-apple-darwin', 'linux-amd64': 'x86_64-unknown-linux-musl'}


def run(*args, **kwargs):
    return subprocess.run(args, cwd=ROOT, check=True, **kwargs)


def output(*args):
    return run(*args, stdout=subprocess.PIPE, text=True).stdout.strip()


def build(target, host, destination, flags, *, without_document_reader=False):
    os_name, arch = target.split('-')
    env = dict(os.environ, GOOS=os_name, GOARCH=arch)
    cargo_args = []
    if target != host:
        cargo_args.append(TRIPLES[target])
        if os_name == 'linux':
            env['CGO_ENABLED'] = '0'
    binary = destination / f'sprout-{target}'
    cmd = ['go', 'build', '-trimpath', '-ldflags', flags, '-o', binary]
    if without_document_reader:
        run(*cmd, './cmd/sprout', env=env)
    else:
        reader = Path(output('sh', 'scripts/build-document-reader', *cargo_args))
        if not reader.is_file() or not reader.stat().st_size:
            raise SystemExit(f'{target} 文档读取程序缺失或为空，已停止打包')
        build_with_reader(cmd, env, reader)
    checksum = hashlib.sha256(binary.read_bytes()).hexdigest()
    return dict(file=binary.name, size=binary.stat().st_size, sha256=checksum)


def build_with_reader(cmd, env, reader):
    # Use a unique embed source for each build. No native file can leak
    # into a later development build or a concurrent build for another OS.
    with tempfile.TemporaryDirectory(prefix='.embed-', dir=READER) as directory:
        stage = Path(directory)
        data = stage / 'reader'
        shutil.copyfile(reader, data)
        digest = hashlib.sha256(data.read_bytes()).hexdigest()
        source = stage / 'payload.go'
        source.write_text(f'''package read

import _ "embed"

//go:embed {stage.name}/reader
var payload string
const payloadSHA256 = "{digest}"
''')
        overlay = stage / 'overlay.json'
        overlay.write_text(json.dumps({'Replace': {str(READER / 'payload.go'): str(source)}}))
        # The overlay matches real paths. Go trusts PWD, which may name a symlink such as /tmp on macOS.
        run(*cmd, '-overlay', overlay, './cmd/sprout', env=dict(env, PWD=str(ROOT)))
        if digest.encode() not in cmd[cmd.index('-o') + 1].read_bytes():
            raise SystemExit('文档读取程序未写入安装包，已停止打包')


def version_constant(file, key):
    return int(re.search(r'^const ' + key + r' = (\d+)$', (ROOT / file).read_text(), re.M)[1])


def valid_url(value):
    if not value:
        return True
    u = urlsplit(value)
    return (u.hostname and not u.username and not u.password and not u.query and not u.fragment
            and re.fullmatch(r'[a-zA-Z0-9:/._~%+\[\]-]+', value)
            and (u.scheme == 'https' or u.scheme == 'http' and u.hostname in ('localhost', '127.0.0.1', '::1')))


def write_install_files(directory, release_url):
    script = (ROOT / 'install.sh').read_text().replace("default_url=''", f"default_url='{release_url}'")
    guide = (ROOT / 'llms-install.md').read_text()
    guide = re.sub(r'^> `<发布地址>`[^\n]*\n\n', '', guide, count=1, flags=re.M)
    guide = guide.replace('，不能残留 `<发布地址>` 占位符', '').replace('<发布地址>', release_url)
    with tempfile.TemporaryDirectory(dir=directory) as temp:
        for name, contents, mode in [('install.sh', script, 0o755), ('llms-install.md', guide, 0o644)]:
            path = Path(temp) / name
            path.write_text(contents)
            path.chmod(mode)
            path.replace(directory / name)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--version', required=True)
    parser.add_argument('--output', type=Path, default=ROOT / 'dist')
    parser.add_argument('--target', action='append', help='GOOS-GOARCH, repeat for multiple platforms')
    parser.add_argument('--without-document-reader', action='store_true',
                        help='仅使用 Go 构建，不内置 PDF、办公文档和电子书读取程序')
    parser.add_argument('--release-url', default=REPOSITORY + '/releases/latest/download',
                        help='HTTPS base for the published installation script and binaries, empty for none')
    parser.add_argument('--notes-url', help='default: the release page of this version')
    args = parser.parse_args()
    if args.notes_url is None:
        args.notes_url = f'{REPOSITORY}/releases/tag/v{args.version}'
    if not valid_url(args.release_url) or not valid_url(args.notes_url):
        parser.error('expected an HTTPS URL or loopback URL')
    args.release_url = args.release_url.rstrip('/')
    number = r'(?:0|[1-9][0-9]*)'
    label = rf'(?:{number}|[0-9]*[a-zA-Z-][0-9a-zA-Z-]*)'
    semver = rf'{number}\.{number}\.{number}(?:-{label}(?:\.{label})*)?(?:\+[0-9a-zA-Z-]+(?:\.[0-9a-zA-Z-]+)*)?'
    if len(args.version) > 100 or not re.fullmatch(semver, args.version):
        parser.error('expected a semantic version such as 0.1.0')
    host = '-'.join(output('go', 'env', 'GOHOSTOS', 'GOHOSTARCH').split())
    targets = args.target or list(TRIPLES)
    if len(set(targets)) != len(targets) or any(t not in TRIPLES for t in targets):
        parser.error('unsupported or duplicate target')
    destination = args.output.resolve() / args.version
    if destination.exists():
        parser.error('release already exists')
    if not args.without_document_reader:
        for tool in ('cargo', 'rustc'):
            try:
                output(tool, '--version')
            except (OSError, subprocess.CalledProcessError):
                parser.error(f'无法运行 {tool}。请通过 https://rustup.rs 安装 Rust 1.88 或更高版本，'
                             '或使用 --without-document-reader 构建不含文档读取程序的版本。')
    destination.parent.mkdir(parents=True, exist_ok=True)
    run('python3', 'scripts/check-architecture.py')
    revision = output('git', 'rev-parse', 'HEAD')
    built_at = datetime.datetime.now(datetime.timezone.utc).isoformat()
    flags = ' '.join('-X github.com/dearsprout/sprout/internal/bootstrap/release.' + key + '=' + value
                     for key, value in [('BuildVersion', args.version), ('BuildCommit', revision), ('BuildTime', built_at),
                                        ('ReleaseURL', args.release_url)])
    with tempfile.TemporaryDirectory(prefix='.sprout-release-', dir=destination.parent) as temp:
        platforms = {target: build(target, host, Path(temp), flags,
                                   without_document_reader=args.without_document_reader) for target in targets}
        manifest = dict(version=args.version,
                        schema=version_constant("internal/adapters/sqlite/common/store.go", "SchemaVersion"),
                        configVersion=version_constant("internal/config/config_file.go", "Version"),
                        authDefault="auto", releaseNotesUrl=args.notes_url, platforms=platforms)
        (Path(temp) / "manifest.json").write_text(json.dumps(manifest, indent=2) + "\n")
        for name in ('LICENSE', 'THIRD_PARTY_NOTICES.md'):
            shutil.copyfile(ROOT / name, Path(temp) / name)
        os.rename(temp, destination)
    if args.release_url:
        write_install_files(destination.parent, args.release_url)
    print(destination)


if __name__ == '__main__':
    main()

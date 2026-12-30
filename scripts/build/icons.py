"""Maintain Sprout's PNG catalogue and generate its offline WebP illustrations."""
import argparse
from pathlib import Path
import re
import subprocess
import tempfile
import zipfile

ROOT = Path(__file__).resolve().parents[2]
ARCHIVE = ROOT / 'internal/features/icons/icons'
ILLUSTRATIONS = ARCHIVE.with_name('illustrations')
CATALOG = ROOT / 'extensions/skills/sprout-app-building/references/app-icons.tsv'


def check_names(names):
    if not names or len(set(names)) != len(names):
        raise ValueError('empty icon set or duplicate names')
    for name in names:
        if not re.fullmatch(r'[a-z0-9]+(?:_[a-z0-9]+)*\.png', name):
            raise ValueError(f'invalid icon filename: {name!r}')


def check_catalog(names):
    check_names(names)
    expected = [line.split('\t')[2] for line in CATALOG.read_text().splitlines()
                if line and not line.startswith('#')]
    if sorted(expected) != names:
        raise ValueError(f'catalogue mismatch: {sorted(set(expected) ^ set(names))}')


def write_archive(archive, entries):
    with tempfile.TemporaryDirectory(dir=archive.parent) as tmp:
        result = Path(tmp) / archive.name
        with zipfile.ZipFile(result, 'w', compression=zipfile.ZIP_STORED) as z:
            for name, data in entries:
                if not 0 < len(data) < 512 * 1024:
                    raise ValueError(f'invalid icon: {name}')
                entry = zipfile.ZipInfo(name, (1980, 1, 1, 0, 0, 0))
                entry.create_system = 3
                entry.external_attr = 0o100644 << 16
                entry.compress_type = zipfile.ZIP_STORED
                z.writestr(entry, data)
        result.replace(archive)


def pack(folder, archive):
    names = sorted(p.name for p in folder.iterdir())
    check_catalog(names)
    for name in names:
        source = folder / name
        if source.is_symlink() or not source.is_file() or not 0 < source.stat().st_size < 512 * 1024:
            raise ValueError(f'invalid icon: {name}')
    write_archive(archive, ((name, (folder / name).read_bytes()) for name in names))


def webp(archive, output, encoder):
    if archive.resolve() == output.resolve():
        raise ValueError('cannot overwrite the source PNG archive')
    with zipfile.ZipFile(archive) as z:
        names = sorted(z.namelist())
        check_catalog(names)

        def convert(name):
            entry = z.getinfo(name)
            if entry.compress_type != zipfile.ZIP_STORED or not 0 < entry.file_size < 512 * 1024:
                raise ValueError(f'invalid icon: {name}')
            return subprocess.run(
                [encoder, '-quiet', '-q', '82', '-resize', '192', '192', '-o', '-', '--', '-'],
                input=z.read(entry), stdout=subprocess.PIPE, check=True).stdout

        write_archive(output, ((Path(name).stem + '.webp', convert(name)) for name in names))


def unpack(folder, archive):
    with zipfile.ZipFile(archive) as z:
        check_names(z.namelist())
        for entry in z.infolist():
            if entry.compress_type != zipfile.ZIP_STORED or not 0 < entry.file_size < 512 * 1024:
                raise ValueError(f'invalid icon: {entry.filename}')
        folder.mkdir(parents=True, exist_ok=True)
        if any(folder.iterdir()):
            raise ValueError(f'output directory must be empty: {folder}')
        for entry in z.infolist():
            data = z.read(entry)
            with (folder / entry.filename).open('xb') as out:
                out.write(data)


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('operation', choices=['pack', 'unpack', 'webp'])
    parser.add_argument('directory', type=Path, nargs='?')
    parser.add_argument('--archive', type=Path, default=ARCHIVE)
    parser.add_argument('--output', type=Path, default=ILLUSTRATIONS)
    parser.add_argument('--encoder', default='cwebp')
    args = parser.parse_args()
    if args.operation == 'webp':
        if args.directory:
            parser.error('webp reads the PNG archive directly')
        webp(args.archive, args.output, args.encoder)
    else:
        if not args.directory:
            parser.error('pack and unpack require a directory')
        (pack if args.operation == 'pack' else unpack)(args.directory, args.archive)

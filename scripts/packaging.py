"""Explicit release contents and portable, identity-free archive metadata."""
from pathlib import Path
import gzip
import shutil
import stat
import tarfile
import zipfile

ARCHIVE_TIME = (2000, 1, 1, 0, 0, 0)
ARCHIVE_EPOCH = 946684800
SOURCE_FILES = tuple('''
.gitignore
README.md
THIRD_PARTY_NOTICES.md
DISTRIBUTING.md
go.mod
go.sum
package.json
main.go
main_test.go
process_unix.go
process_windows.go
web/app.js
web/icon.svg
web/index.html
web/motion.js
web/scan.js
web/style.css
scripts/build.py
scripts/packaging.py
scripts/make_icon.swift
licenses/Go-LICENSE.txt
licenses/media-key-MIT.txt
licenses/diskfs-MIT.txt
licenses/uuid-BSD.txt
licenses/xsys-BSD.txt
tests/browser.mjs
tests/motion.mjs
tests/picker.mjs
tests/polish.mjs
tests/test_packaging.py
'''.split())
DOCUMENTS = ('README.md', 'THIRD_PARTY_NOTICES.md', 'DISTRIBUTING.md',
             'licenses/Go-LICENSE.txt', 'licenses/media-key-MIT.txt',
             'licenses/diskfs-MIT.txt', 'licenses/uuid-BSD.txt', 'licenses/xsys-BSD.txt')


def source_files(root):
    root = Path(root).resolve()
    for name in SOURCE_FILES:
        file = root / name
        if not file.is_file() or file.is_symlink() or not file.resolve().is_relative_to(root):
            raise ValueError('Missing or unsafe release source: ' + name)
        yield file, name


def copy_source(root, target):
    for file, name in source_files(root):
        dest = Path(target) / name
        dest.parent.mkdir(parents=True, exist_ok=True)
        shutil.copyfile(file, dest)
        dest.chmod(0o644)


def copy_docs(root, target):
    for name in DOCUMENTS:
        dest = Path(target) / name
        dest.parent.mkdir(parents=True, exist_ok=True)
        shutil.copyfile(Path(root) / name, dest)
        dest.chmod(0o644)


def archive_files(folder):
    folder = Path(folder)
    for file in sorted(folder.rglob('*')):
        if file.is_symlink():
            raise ValueError('Symlinks are not permitted in release archives')
        if file.is_file():
            if any(part.startswith('.') or part == '__MACOSX' for part in file.relative_to(folder).parts):
                raise ValueError('Hidden or metadata file in release staging')
            yield file, file.relative_to(folder.parent).as_posix()


def write_zip(entries, destination):
    with zipfile.ZipFile(destination, 'w', compression=zipfile.ZIP_DEFLATED, compresslevel=9) as archive:
        for file, name in entries:
            item = zipfile.ZipInfo(name, date_time=ARCHIVE_TIME)
            item.create_system = 3
            mode = 0o755 if file.stat().st_mode & 0o111 else 0o644
            item.external_attr = (stat.S_IFREG | mode) << 16
            item.compress_type = zipfile.ZIP_DEFLATED
            item.extra = b''
            item.comment = b''
            archive.writestr(item, file.read_bytes(), compresslevel=9)


def zip_folder(folder, destination):
    write_zip(archive_files(folder), destination)


def zip_source(root, destination):
    write_zip(((file, 'eufyler/' + name) for file, name in source_files(root)), destination)


def tar_folder(folder, destination):
    # Construct headers explicitly: tarfile.add would include local UID, GID,
    # user/group names, fractional mtimes, and potentially extended metadata.
    with open(destination, 'wb') as output:
        with gzip.GzipFile(filename='', mode='wb', fileobj=output, mtime=ARCHIVE_EPOCH) as compressed:
            with tarfile.open(fileobj=compressed, mode='w', format=tarfile.USTAR_FORMAT) as archive:
                for file, name in archive_files(folder):
                    item = tarfile.TarInfo(name)
                    item.size = file.stat().st_size
                    item.mode = 0o755 if file.stat().st_mode & 0o111 else 0o644
                    item.mtime = ARCHIVE_EPOCH
                    item.uid = item.gid = 0
                    item.uname = item.gname = ''
                    with file.open('rb') as source:
                        archive.addfile(item, source)

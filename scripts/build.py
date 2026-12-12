#!/usr/bin/env python3
"""Build from an explicit source manifest and publish sanitized release archives."""
from pathlib import Path
import hashlib
import json
import os
import plistlib
import shutil
import struct
import subprocess
import sys
import tempfile
from packaging import copy_source, copy_docs, zip_folder, zip_source, tar_folder

ROOT = Path(__file__).resolve().parent.parent
DIST = ROOT / 'dist'
GO = os.environ.get('EUFYLER_GO') or shutil.which('go') or str(ROOT / '.build/go/bin/go')
VERSION = json.loads((ROOT / 'package.json').read_text())['version']


def main():
    DIST.mkdir(exist_ok=True)
    with tempfile.TemporaryDirectory(prefix='eufyler-release-') as temporary:
        work = Path(temporary)
        source = work / 'source'
        copy_source(ROOT, source)
        env = dict(os.environ, GOCACHE=str(ROOT / '.build/cache'), CGO_ENABLED='0', GOPATH=str(ROOT / '.build/gopath'),
                   GOTOOLCHAIN='local', GOENV='off', GOFLAGS='', GOWORK='off')

        def run(args, **kwargs):
            subprocess.run(args, cwd=source, check=True, **kwargs)

        def build(target, arch, name):
            output = work / (target + '-' + arch) / name
            output.parent.mkdir(exist_ok=True)
            flags = '-s -w -buildid='
            if target == 'windows':
                flags += ' -H=windowsgui'
            run([GO, 'build', '-trimpath', '-buildvcs=false', '-ldflags=' + flags,
                 '-o', str(output), '.'], env=dict(env, GOOS=target, GOARCH=arch))
            return output

        if sys.platform == 'darwin':
            arm = build('darwin', 'arm64', 'eufyler')
            intel = build('darwin', 'amd64', 'eufyler')
            folder = work / 'Eufyler-macOS'
            contents = folder / 'Eufyler.app/Contents'
            mac = contents / 'MacOS'
            resources = contents / 'Resources'
            mac.mkdir(parents=True)
            resources.mkdir()
            run(['lipo', '-create', str(arm), str(intel), '-output', str(mac / 'eufyler')])
            (mac / 'eufyler').chmod(0o755)
            info = {'CFBundleIdentifier': 'org.eufyler.localviewer', 'CFBundleName': 'Eufyler',
                    'CFBundleDisplayName': 'Eufyler', 'CFBundleExecutable': 'eufyler',
                    'CFBundlePackageType': 'APPL', 'CFBundleVersion': VERSION,
                    'CFBundleShortVersionString': VERSION, 'CFBundleIconFile': 'Eufyler.icns',
                    'LSUIElement': True, 'NSHighResolutionCapable': True, 'LSMinimumSystemVersion': '13.0'}
            (contents / 'Info.plist').write_bytes(plistlib.dumps(info))
            iconset = work / 'Eufyler.iconset'
            run(['swift', '-module-cache-path', str(work / 'swift-cache'),
                 str(source / 'scripts/make_icon.swift'), str(iconset)])
            entries = [('icp4', 'icon_16x16.png'), ('ic11', 'icon_16x16@2x.png'),
                       ('icp5', 'icon_32x32.png'), ('ic12', 'icon_32x32@2x.png'),
                       ('icp6', 'icon_32x32@2x.png'), ('ic07', 'icon_128x128.png'),
                       ('ic13', 'icon_128x128@2x.png'), ('ic08', 'icon_256x256.png'),
                       ('ic14', 'icon_256x256@2x.png'), ('ic09', 'icon_512x512.png'),
                       ('ic10', 'icon_512x512@2x.png')]
            parts = []
            for kind, name in entries:
                data = (iconset / name).read_bytes()
                parts.append(kind.encode() + struct.pack('>I', len(data) + 8) + data)
            data = b''.join(parts)
            (resources / 'Eufyler.icns').write_bytes(b'icns' + struct.pack('>I', len(data) + 8) + data)
            run(['codesign', '--force', '--deep', '--sign', '-', str(folder / 'Eufyler.app')])
            for name in ['eufyler', 'Run Eufyler.command']:
                launcher = folder / name
                launcher.write_text('#!/bin/sh\neufyler_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)\nexec "$eufyler_dir/Eufyler.app/Contents/MacOS/eufyler" "$@"\n')
                launcher.chmod(0o755)
            copy_docs(source, folder)
            zip_folder(folder, DIST / 'Eufyler-macOS-universal.zip')
            # Publish fresh inodes; overwriting a previously executed signed file
            # can leave a stale executable signature in the macOS kernel cache.
            staging = DIST / '.Eufyler-new.app'
            backup = ROOT / '.build/previous-Eufyler.app'
            if staging.exists():
                shutil.rmtree(staging)
            shutil.copytree(folder / 'Eufyler.app', staging, copy_function=shutil.copyfile)
            (staging / 'Contents/MacOS/eufyler').chmod(0o755)
            if backup.exists():
                shutil.rmtree(backup)
            if (DIST / 'Eufyler.app').exists():
                (DIST / 'Eufyler.app').rename(backup)
            staging.rename(DIST / 'Eufyler.app')
            print('Built Mac app', flush=True)

        for target, arch, label in [('windows', 'amd64', 'Windows-x64'),
                                    ('windows', 'arm64', 'Windows-arm64'),
                                    ('linux', 'amd64', 'Linux-x64'),
                                    ('linux', 'arm64', 'Linux-arm64')]:
            name = 'Eufyler.exe' if target == 'windows' else 'eufyler'
            binary = build(target, arch, name)
            folder = work / ('Eufyler-' + label)
            folder.mkdir()
            shutil.copyfile(binary, folder / name)
            (folder / name).chmod(0o755)
            copy_docs(source, folder)
            if target == 'windows':
                zip_folder(folder, DIST / ('Eufyler-' + label + '.zip'))
            else:
                tar_folder(folder, DIST / ('Eufyler-' + label + '.tar.gz'))
            print('Built', label, flush=True)
        zip_source(source, DIST / 'Eufyler-source.zip')
    with (DIST / 'SHA256SUMS.txt').open('w') as checksums:
        for file in sorted(DIST.iterdir()):
            if file.suffix in ['.zip', '.gz']:
                with file.open('rb') as data:
                    digest = hashlib.file_digest(data, 'sha256').hexdigest()
                checksums.write(digest + '  ' + file.name + '\n')
    print('Release archives:', DIST, flush=True)


if __name__ == '__main__':
    main()

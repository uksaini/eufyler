import importlib.util
from pathlib import Path
import struct
import tarfile
import tempfile
import unittest
import zipfile

spec = importlib.util.spec_from_file_location('release_packaging', Path(__file__).resolve().parents[1] / 'scripts/packaging.py')
packaging = importlib.util.module_from_spec(spec)
spec.loader.exec_module(packaging)


class PackagingPrivacyTests(unittest.TestCase):
    def test_archive_headers_and_permissions(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            folder = root / 'Application'
            folder.mkdir()
            executable = folder / 'app'
            executable.write_bytes(b'synthetic executable')
            executable.chmod(0o755)
            (folder / 'README.md').write_text('Synthetic documentation')
            tar_path, zip_path = root / 'app.tar.gz', root / 'app.zip'
            packaging.tar_folder(folder, tar_path)
            packaging.zip_folder(folder, zip_path)
            header = tar_path.read_bytes()[:10]
            self.assertEqual(header[3], 0)  # No gzip filename, comment or extra fields.
            self.assertEqual(struct.unpack('<I', header[4:8])[0], packaging.ARCHIVE_EPOCH)
            with tarfile.open(tar_path) as archive:
                for member in archive.getmembers():
                    self.assertEqual((member.uid, member.gid, member.uname, member.gname), (0, 0, '', ''))
                    self.assertEqual(member.mtime, packaging.ARCHIVE_EPOCH)
                    self.assertEqual(member.pax_headers, {})
                self.assertEqual(archive.getmember('Application/app').mode, 0o755)
            with zipfile.ZipFile(zip_path) as archive:
                self.assertEqual(archive.comment, b'')
                for member in archive.infolist():
                    self.assertEqual(member.date_time, packaging.ARCHIVE_TIME)
                    self.assertEqual((member.extra, member.comment), (b'', b''))
                self.assertEqual((archive.getinfo('Application/app').external_attr >> 16) & 0o777, 0o755)

    def test_source_manifest_excludes_unlisted_private_files(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary) / 'source'
            for name in packaging.SOURCE_FILES:
                file = root / name
                file.parent.mkdir(parents=True, exist_ok=True)
                file.write_text('synthetic public source')
            for name in ['.DS_Store', '.env', '.build/recording.mp4', 'web/private-note.txt', 'tests/private-key.json']:
                file = root / name
                file.parent.mkdir(parents=True, exist_ok=True)
                file.write_text('PRIVATE_SENTINEL')
            output = Path(temporary) / 'source.zip'
            packaging.zip_source(root, output)
            staged = Path(temporary) / 'staged'
            packaging.copy_source(root, staged)
            self.assertEqual({str(p.relative_to(staged)) for p in staged.rglob('*') if p.is_file()}, set(packaging.SOURCE_FILES))
            with zipfile.ZipFile(output) as archive:
                self.assertEqual(set(archive.namelist()), {'eufyler/' + name for name in packaging.SOURCE_FILES})
                self.assertTrue(all(b'PRIVATE_SENTINEL' not in archive.read(name) for name in archive.namelist()))

    def test_release_rejects_symlinks_and_hidden_runtime_files(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            folder = root / 'app'
            folder.mkdir()
            (folder / '.DS_Store').write_bytes(b'private metadata')
            with self.assertRaises(ValueError):
                packaging.zip_folder(folder, root / 'hidden.zip')
            (folder / '.DS_Store').unlink()
            (root / 'private').write_text('PRIVATE_SENTINEL')
            (folder / 'linked').symlink_to(root / 'private')
            with self.assertRaises(ValueError):
                packaging.zip_folder(folder, root / 'linked.zip')


if __name__ == '__main__':
    unittest.main()

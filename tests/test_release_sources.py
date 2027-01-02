import dataclasses
import json
from pathlib import Path
import stat
import struct
import subprocess
import sys
import tempfile
import unittest

from scripts import appliance, de25_sources_archive, release_sources
from tests.test_appliance import provenance


def fake_ext4():
    data = bytearray(4096)
    struct.pack_into('<I', data, 1028, 4)
    struct.pack_into('<H', data, 1080, 0xef53)
    struct.pack_into('<I', data, 1120, 0x40)
    return bytes(data)


class ReleaseSourcesTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.rootfs = self.root / 'rootfs.img'
        self.rootfs.write_bytes(fake_ext4())
        self.kernel = self.root / 'kernel.img'
        self.kernel.write_bytes(b'kernel fixture')

    def _release(self, board):
        p = dataclasses.replace(provenance(self.rootfs, self.kernel), image_passes=1)
        out = self.root / board / p.rootfs_sha256 / 'manifest-1pass'
        return appliance.export_release(out, self.rootfs, self.kernel, version='0.2.0',
                                        provenance=p, board=board), p

    def _de10_archive(self, path, *, source_url='https://github.com/fes-system/fes'):
        tree = self.root / 'de10-tree'
        for rel, body in (
            ('SOURCE.md', f'# DE10 source\n{source_url}\n'),
            ('legal-info/manifest.csv', '"PACKAGE","VERSION","LICENSE"\n"busybox","1.33.1","GPL-2.0"\n'),
            ('fes-window/fes_window.c', '/* module */\n'),
        ):
            target = tree / rel
            target.parent.mkdir(parents=True, exist_ok=True)
            target.write_text(body)
        import tarfile
        with tarfile.open(path, 'w', format=tarfile.PAX_FORMAT) as archive:
            for item in sorted(tree.rglob('*')):
                if item.is_file():
                    info = tarfile.TarInfo(f'fes-linux-sources/{item.relative_to(tree).as_posix()}')
                    info.size, info.mtime, info.mode = item.stat().st_size, 1751459412, 0o644
                    info.uid = info.gid = 0
                    info.uname = info.gname = ''
                    with item.open('rb') as stream:
                        archive.addfile(info, stream)

    def _de25_archive(self, path, rootfs_sha):
        tree = self.root / 'de25-tree'
        for rel, body in (
            ('SOURCE.md', f'# Source code\nroot file system SHA-256 `{rootfs_sha}`\nhttps://github.com/fes-system/fes\n'),
            ('buildroot/legal-info/manifest.csv', '"PACKAGE","VERSION","LICENSE"\n"glibc","2.32","LGPL-2.1"\n"linux-headers","5.10","GPL-2.0"\n'),
            ('buildroot/legal-info/host-manifest.csv', '"PACKAGE","VERSION","LICENSE"\n"gcc-final","9","GPL-3.0"\n"binutils","2.35","GPL-3.0"\n'),
            ('buildroot/config', ''),
            ('buildroot/buildroot-2021.02.4.tar.gz', 'br'),
            ('linux/config', 'CONFIG_ARM64=y\n'),
            ('linux/linux-socfpga-123456789012.tar.gz', 'linux'),
            ('u-boot/u-boot-socfpga-123456789012.tar.gz', 'uboot'),
            ('trusted-firmware/arm-trusted-firmware-123456789012.tar.gz', 'tfa'),
            ('bundled/emutos-src-1.4.tar.gz', 'emutos'),
            ('fes/fes-123456789012.tar.gz', 'fes'),
        ):
            target = tree / rel
            target.parent.mkdir(parents=True, exist_ok=True)
            target.write_text(body)
        de25_sources_archive.pack(tree, path, 1751459412)

    def test_stage_and_check_published_for_de10_and_de25(self):
        for board in ('de10-nano', 'de25-nano'):
            with self.subTest(board=board):
                rel, p = self._release(board)
                archive = rel.directory.parent / (
                    appliance.SOURCES_NAME if board == 'de10-nano' else appliance.DE25_SOURCES_NAME)
                if board == 'de10-nano':
                    self._de10_archive(archive)
                else:
                    self._de25_archive(archive, p.rootfs_sha256)
                stage_dir = self.root / ('stage-' + board)
                meta = release_sources.stage_assets(
                    rel.directory, board=board, tag='os-v0.2.0', output=stage_dir)
                expected_name = f'linux-sources-{board}-{p.rootfs_sha256}.tar'
                self.assertEqual(meta['asset_name'], expected_name)
                self.assertEqual(
                    meta['url'],
                    f'https://github.com/fes-system/fes/releases/download/os-v0.2.0/{expected_name}')
                self.assertTrue(meta['sealed_bundle_preserved'])
                appliance.require_sealed_bundle(rel.directory, ('rootfs.img', 'release.json', 'evidence.json'))
                for file_name in (expected_name, expected_name + '.sha256', expected_name + '.json'):
                    self.assertEqual(stat.S_IMODE((stage_dir / file_name).stat().st_mode), 0o444)
                sha_url = f'https://github.com/fes-system/fes/releases/download/os-v0.2.0/{expected_name}.sha256'
                release_doc = {
                    'draft': False,
                    'tag_name': 'os-v0.2.0',
                    'assets': [
                        {
                            'name': expected_name,
                            'size': meta['size'],
                            'digest': f"sha256:{meta['sha256']}",
                            'browser_download_url': meta['url'],
                        },
                        {
                            'name': expected_name + '.sha256',
                            'size': (stage_dir / (expected_name + '.sha256')).stat().st_size,
                            'browser_download_url': sha_url,
                        },
                    ],
                }
                checked = release_sources.check_published_release(release_doc, meta)
                self.assertTrue(checked['verified'])
                self.assertTrue(checked['digest_checked'])

                release_json = self.root / f'release-{board}.json'
                release_json.write_text(json.dumps(release_doc))
                proc = subprocess.run(
                    [sys.executable, str(release_sources.ROOT / 'scripts/release_sources.py'),
                     'check-published', '--metadata', str(stage_dir / (expected_name + '.json')),
                     '--release-json', str(release_json)],
                    check=True, capture_output=True, text=True)
                self.assertTrue(json.loads(proc.stdout)['verified'])

    def test_refuses_archive_inside_sealed_bundle_and_bad_urls(self):
        rel, p = self._release('de10-nano')
        archive = self.root / 'linux-sources-retired.tar'
        self._de10_archive(archive, source_url='https://github.com/DeanoC/fes')
        with self.assertRaisesRegex(ValueError, 'DeanoC/fes'):
            release_sources.verify_release(rel.directory, board='de10-nano', archive=archive)
        with self.assertRaisesRegex(ValueError, 'not inside it'):
            release_sources.verify_release(rel.directory, board='de10-nano',
                                           archive=rel.directory / 'rootfs.img')
        with self.assertRaisesRegex(ValueError, 'fes-system/fes'):
            release_sources.public_asset_url('os-v0.2.0', f'linux-sources-de10-nano-{p.rootfs_sha256}.tar',
                                             repo='DeanoC/fes')

    def test_check_published_rejects_draft_size_digest_url_and_missing_sidecar(self):
        rel, p = self._release('de10-nano')
        archive = rel.directory.parent / appliance.SOURCES_NAME
        self._de10_archive(archive)
        meta = release_sources.stage_assets(
            rel.directory, board='de10-nano', tag='os-v0.2.0', output=self.root / 'stage-bad')
        good_doc = {
            'draft': False,
            'tag_name': 'os-v0.2.0',
            'assets': [
                {
                    'name': meta['asset_name'],
                    'size': meta['size'],
                    'digest': f"sha256:{meta['sha256']}",
                    'browser_download_url': meta['url'],
                },
                {
                    'name': meta['sha256_asset_name'],
                    'size': 10,
                    'browser_download_url': meta['url'] + '.sha256',
                },
            ],
        }
        mutations = [
            ('draft', {**good_doc, 'draft': True}, 'not draft'),
            ('tag', {**good_doc, 'tag_name': 'other'}, 'does not match'),
            ('missing-asset', {**good_doc, 'assets': []}, 'lacks asset'),
            ('size', {**good_doc, 'assets': [{**good_doc['assets'][0], 'size': 1}, good_doc['assets'][1]]}, 'size'),
            ('digest', {**good_doc, 'assets': [{**good_doc['assets'][0], 'digest': 'sha256:' + '0' * 64}, good_doc['assets'][1]]}, 'digest'),
            ('url', {**good_doc, 'assets': [{**good_doc['assets'][0], 'browser_download_url': 'https://github.com/DeanoC/fes/releases/download/os-v0.2.0/' + meta['asset_name']}, good_doc['assets'][1]]}, 'URL'),
            ('missing-sidecar', {**good_doc, 'assets': [good_doc['assets'][0]]}, 'sidecar'),
        ]
        for label, doc, pattern in mutations:
            with self.subTest(case=label):
                with self.assertRaisesRegex(ValueError, pattern):
                    release_sources.check_published_release(doc, meta)


if __name__ == '__main__':
    unittest.main()

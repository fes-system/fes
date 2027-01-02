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

    def _release(self, board, *, image_receipt_sha256='d' * 64):
        p = dataclasses.replace(
            provenance(self.rootfs, self.kernel),
            image_passes=1,
            image_receipt_sha256=image_receipt_sha256,
        )
        out = self.root / board / p.rootfs_sha256 / 'manifest-1pass'
        return appliance.export_release(out, self.rootfs, self.kernel, version='0.2.0',
                                        provenance=p, board=board), p

    def _de10_image_output(self, name, archive, rootfs_sha):
        image_out = self.root / name
        image_out.mkdir(parents=True, exist_ok=True)
        sources_sha = release_sources.digest(archive)
        repro = image_out / 'reproducibility.txt'
        repro.write_text(
            f'image_passes=1\nrun_1_sha256={rootfs_sha}\nsources_sha256={sources_sha}\n')
        receipt = {
            'inputs': {},
            'fes_revision': 'a' * 40,
            'files': {
                'linux.img': rootfs_sha,
                'linux-sources.tar': sources_sha,
                'reproducibility.txt': release_sources.digest(repro),
            },
        }
        receipt_path = image_out / 'image.json'
        receipt_path.write_text(json.dumps(receipt, indent=2, sort_keys=True) + '\n')
        return image_out, release_sources.digest(receipt_path)

    def _de10_archive(self, path, *, source_url='https://github.com/fes-system/fes', tag='de10-tree'):
        tree = self.root / tag
        path.parent.mkdir(parents=True, exist_ok=True)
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
        path.parent.mkdir(parents=True, exist_ok=True)
        manifest_hdr = '"PACKAGE","VERSION","LICENSE","LICENSE FILES","SOURCE ARCHIVE","SOURCE SITE","DEPENDENCIES WITH LICENSES"\n'
        for rel, body in (
            ('SOURCE.md', f'# Source code\nroot file system SHA-256 `{rootfs_sha}`\nhttps://github.com/fes-system/fes\n'),
            ('buildroot/legal-info/manifest.csv',
             manifest_hdr
             + '"glibc","2.32","LGPL-2.1","COPYING.LIB","glibc-2.32.tar.xz","https://example.invalid",""\n'
             + '"linux-headers","5.10","GPL-2.0","COPYING","linux-5.10.tar.xz","https://example.invalid",""\n'),
            ('buildroot/legal-info/host-manifest.csv',
             manifest_hdr
             + '"gcc-final","9","GPL-3.0","not saved","gcc-9.tar.xz","https://example.invalid",""\n'
             + '"binutils","2.35","GPL-3.0","COPYING3","binutils-2.35.tar.xz","https://example.invalid",""\n'),
            ('buildroot/legal-info/sources/glibc-2.32/glibc-2.32.tar.xz', 'glibc'),
            ('buildroot/legal-info/licenses/glibc-2.32/COPYING.LIB', 'lgpl'),
            ('buildroot/legal-info/sources/linux-headers-5.10/linux-5.10.tar.xz', 'linux-headers'),
            ('buildroot/legal-info/licenses/linux-headers-5.10/COPYING', 'gpl'),
            ('buildroot/legal-info/host-sources/gcc-final-9/gcc-9.tar.xz', 'gcc'),
            ('buildroot/legal-info/host-sources/binutils-2.35/binutils-2.35.tar.xz', 'binutils'),
            ('buildroot/legal-info/host-licenses/binutils-2.35/COPYING3', 'gpl3'),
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
                rootfs_sha = release_sources.digest(self.rootfs)
                image_out = None
                if board == 'de10-nano':
                    archive = self.root / 'de10-nano' / rootfs_sha / appliance.SOURCES_NAME
                    self._de10_archive(archive)
                    image_out, receipt_sha = self._de10_image_output('de10-image-out', archive, rootfs_sha)
                    rel, p = self._release(board, image_receipt_sha256=receipt_sha)
                else:
                    rel, p = self._release(board)
                    archive = rel.directory.parent / appliance.DE25_SOURCES_NAME
                    self._de25_archive(archive, p.rootfs_sha256)
                stage_dir = self.root / ('stage-' + board)
                meta = release_sources.stage_assets(
                    rel.directory, board=board, tag='os-v0.2.0', output=stage_dir,
                    image_output=image_out)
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
        rootfs_sha = release_sources.digest(self.rootfs)
        archive = self.root / 'linux-sources-retired.tar'
        self._de10_archive(archive, source_url='https://github.com/DeanoC/fes')
        image_out, receipt_sha = self._de10_image_output('de10-bad-url-out', archive, rootfs_sha)
        rel, p = self._release('de10-nano', image_receipt_sha256=receipt_sha)
        with self.assertRaisesRegex(ValueError, 'DeanoC/fes'):
            release_sources.verify_release(
                rel.directory, board='de10-nano', archive=archive, image_output=image_out)
        with self.assertRaisesRegex(ValueError, 'not inside it'):
            release_sources.verify_release(
                rel.directory, board='de10-nano', archive=rel.directory / 'rootfs.img',
                image_output=image_out)
        with self.assertRaisesRegex(ValueError, 'not be inside the sealed release'):
            release_sources.stage_assets(
                rel.directory, board='de10-nano', tag='os-v0.2.0',
                output=rel.directory / 'assets', archive=archive, image_output=image_out)
        with self.assertRaisesRegex(ValueError, 'not be inside the sealed release'):
            release_sources.stage_assets(
                rel.directory, board='de10-nano', tag='os-v0.2.0',
                output=rel.directory, archive=archive, image_output=image_out)
        with self.assertRaisesRegex(ValueError, 'fes-system/fes'):
            release_sources.public_asset_url('os-v0.2.0', f'linux-sources-de10-nano-{p.rootfs_sha256}.tar',
                                             repo='DeanoC/fes')

    def test_de10_verification_binds_archive_to_image_evidence(self):
        rootfs_sha = release_sources.digest(self.rootfs)
        good_archive = self.root / 'de10-bind-good.tar'
        self._de10_archive(good_archive, tag='de10-bind-good')
        image_out, receipt_sha = self._de10_image_output('de10-bind-out', good_archive, rootfs_sha)
        rel, _ = self._release('de10-nano', image_receipt_sha256=receipt_sha)
        with self.assertRaisesRegex(ValueError, 'requires --image-output'):
            release_sources.verify_release(rel.directory, board='de10-nano', archive=good_archive)
        other_archive = self.root / 'de10-bind-other.tar'
        self._de10_archive(other_archive, source_url='https://github.com/fes-system/fes#other',
                           tag='de10-bind-other')
        with self.assertRaisesRegex(ValueError, 'SHA-256 differs'):
            release_sources.verify_release(
                rel.directory, board='de10-nano', archive=other_archive, image_output=image_out)
        other_out, _ = self._de10_image_output('de10-other-out', other_archive, '0' * 64)
        with self.assertRaisesRegex(ValueError, 'image_receipt_sha256'):
            release_sources.verify_release(
                rel.directory, board='de10-nano', archive=other_archive, image_output=other_out)

    def test_check_published_rejects_draft_size_digest_url_and_missing_sidecar(self):
        rootfs_sha = release_sources.digest(self.rootfs)
        archive = self.root / 'de10-nano' / rootfs_sha / appliance.SOURCES_NAME
        self._de10_archive(archive)
        image_out, receipt_sha = self._de10_image_output('de10-pub-out', archive, rootfs_sha)
        rel, p = self._release('de10-nano', image_receipt_sha256=receipt_sha)
        meta = release_sources.stage_assets(
            rel.directory, board='de10-nano', tag='os-v0.2.0', output=self.root / 'stage-bad',
            image_output=image_out)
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

import json
import os
from pathlib import Path
import subprocess
import tarfile
import tempfile
import unittest
from unittest import mock

from scripts import de25_sources_archive as sources

IMAGE, KERNEL, KIT, FLASH = 'a' * 40, 'b' * 40, 'c' * 40, 'd' * 40
MANIFEST = '"PACKAGE","VERSION","LICENSE","LICENSE FILES","SOURCE ARCHIVE","SOURCE SITE","DEPENDENCIES WITH LICENSES"\n'


class SourcesArchiveTest(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name)

    def factory(self, repository=sources.FES):
        factory = self.root / 'factory'
        core = factory / 'artifacts/core-packages/menu'
        core.mkdir(parents=True)
        (factory / 'kernel').mkdir()
        (factory / 'factory.json').write_text(json.dumps({'fes_revision': IMAGE}))
        (factory / 'base-inputs.json').write_text('{}')
        (factory / 'kernel/kernel-build.json').write_text(json.dumps({'fes_revision': KERNEL}))
        (factory / 'artifacts/artifacts.json').write_text(json.dumps({'provenance': {'fogcast': KIT, 'runtime': KIT}}))
        (core / 'manifest.toml').write_text(f'[build]\nrepository = "{repository}"\nrevision = "{IMAGE}"\n')
        return factory

    def test_names_every_commit_the_image_was_built_from(self):
        self.assertEqual(sources.fes_revisions(self.factory()), {
            IMAGE: ['image', 'Menu core'], KERNEL: ['Linux kernel'], KIT: ['kit software', 'runtime']})

    def test_names_the_commit_of_the_boot_flash_contents(self):
        factory = self.factory()
        (factory / 'base-inputs.json').write_text(json.dumps({'flash_setup': {}}))
        with self.assertRaises(FileNotFoundError):
            sources.fes_revisions(factory)
        (factory / 'flash-setup').mkdir()
        bundle = factory / 'flash-setup/bundle.json'
        bundle.write_text(json.dumps({'format': 2, 'design_fes_revision': FLASH}))
        self.assertEqual(sources.fes_revisions(factory)[FLASH], ['boot flash contents'])
        bundle.write_text(json.dumps({'format': 2, 'design_fes_revision': KERNEL}))
        self.assertEqual(sources.fes_revisions(factory)[KERNEL], ['Linux kernel', 'boot flash contents'])
        bundle.write_text(json.dumps({'format': 1}))
        for inputs in ({'flash_setup': {}}, {}):
            (factory / 'base-inputs.json').write_text(json.dumps(inputs))
            with self.subTest(inputs), self.assertRaisesRegex(ValueError, 'no source commit recorded for boot flash'):
                sources.fes_revisions(factory)

    def test_refuses_a_menu_core_from_another_repository(self):
        with self.assertRaisesRegex(ValueError, 'Menu core was not built from'):
            sources.fes_revisions(self.factory('https://example.org/fork'))

    def test_the_compiler_is_built_from_source(self):
        lane = sources.ROOT / 'image/de25-nano'
        managed = ('BR2_aarch64=y\nBR2_TOOLCHAIN_EXTERNAL=y\nBR2_TOOLCHAIN_EXTERNAL_GCC_9=y\n'
                   '# BR2_TOOLCHAIN_EXTERNAL_INET_RPC is not set\nBR2_PACKAGE_ZLIB=y\n')
        lines = sources.internal_toolchain(managed, (lane / 'rootfs/defconfig').read_text()).splitlines()
        self.assertFalse([line for line in lines if 'EXTERNAL' in line])
        for line in ('BR2_aarch64=y', 'BR2_PACKAGE_ZLIB=y', 'BR2_TOOLCHAIN_BUILDROOT_GLIBC=y', 'BR2_GCC_VERSION_9_X=y'):
            self.assertIn(line, lines)
        with self.assertRaisesRegex(ValueError, 'no longer selects'):
            sources.internal_toolchain(managed, 'BR2_aarch64=y\n')

    def _write_pkg(self, legal_info, kind, name, version, *, license_files=(), archive=None,
                   with_source=True, with_license=True):
        src_dir = 'sources' if kind == 'target' else 'host-sources'
        lic_dir = 'licenses' if kind == 'target' else 'host-licenses'
        pkg_dir = f'{name}-{version}' if version else name
        if with_source and archive and archive.lower() != 'not saved':
            target = legal_info / src_dir / pkg_dir / archive
            target.parent.mkdir(parents=True, exist_ok=True)
            target.write_text('src')
        if with_license:
            for lic in license_files:
                if lic.endswith('/'):
                    target = legal_info / lic_dir / pkg_dir / lic / 'lgpl-2.1.txt'
                else:
                    target = legal_info / lic_dir / pkg_dir / lic
                target.parent.mkdir(parents=True, exist_ok=True)
                target.write_text('lic')
        lic_col = ' '.join(item.rstrip('/') for item in license_files) if license_files else 'not saved'
        src_col = archive if archive is not None else 'not saved'
        return f'"{name}","{version}","GPL-2.0","{lic_col}","{src_col}","https://example.invalid",""\n'

    def legal_info(self, *names, missing_source=(), missing_license=()):
        legal = self.root / 'legal-info'
        if legal.exists():
            import shutil
            shutil.rmtree(legal)
        legal.mkdir(parents=True)
        rows = [MANIFEST]
        for name in names:
            rows.append(self._write_pkg(
                legal, 'target', name, '1.0',
                license_files=('COPYING',),
                archive=None if name in missing_source else f'{name}-1.0.tar.gz',
                with_license=name not in missing_license,
            ))
        (legal / 'manifest.csv').write_text(''.join(rows))
        host_rows = [
            MANIFEST,
            self._write_pkg(legal, 'host', 'gcc-final', '9', license_files=(), archive='gcc-9.tar.xz'),
            self._write_pkg(legal, 'host', 'binutils', '2.35', license_files=('COPYING3',), archive='binutils-2.35.tar.gz'),
        ]
        (legal / 'host-manifest.csv').write_text(''.join(host_rows))
        return legal

    def test_every_selected_package_is_listed(self):
        configuration = 'BR2_PACKAGE_DROPBEAR=y\nBR2_PACKAGE_BLUEZ5_UTILS=y\nBR2_PACKAGE_DROPBEAR_WTMP=y\n'
        sources.check_packages(self.legal_info('dropbear', 'bluez5_utils', 'glibc', 'linux-headers'), configuration)
        with self.assertRaisesRegex(ValueError, 'BLUEZ5_UTILS, GLIBC'):
            sources.check_packages(self.legal_info('dropbear', 'linux-headers'), configuration)
        with self.assertRaisesRegex(ValueError, 'GLIBC'):
            sources.check_packages(
                self.legal_info('dropbear', 'bluez5_utils', 'glibc', 'linux-headers', missing_source=('glibc',)),
                configuration)
        with self.assertRaisesRegex(ValueError, 'license file missing for dropbear'):
            sources.check_packages(
                self.legal_info('dropbear', 'bluez5_utils', 'glibc', 'linux-headers', missing_license=('dropbear',)),
                configuration)

    def test_replaces_a_dangling_recipe_link_with_the_real_patch(self):
        recipes, legal_info = self.root / 'package', self.root / 'legal-info'
        for path in (recipes / 'python-setuptools', recipes / 'python3-setuptools', legal_info / 'python3-setuptools-44'):
            path.mkdir(parents=True)
        (recipes / 'python-setuptools/0001-fix.patch').write_text('patch')
        copied = legal_info / 'python3-setuptools-44/0001-fix.patch'
        for link in (recipes / 'python3-setuptools/0001-fix.patch', copied):
            link.symlink_to('../python-setuptools/0001-fix.patch')
        sources.resolve_links(legal_info, recipes)
        self.assertFalse(copied.is_symlink())
        self.assertEqual(copied.read_text(), 'patch')
        (legal_info / 'other.patch').symlink_to('../nowhere.patch')
        with self.assertRaisesRegex(ValueError, 'cannot find the file behind other.patch'):
            sources.resolve_links(legal_info, recipes)

    def test_snapshot_bytes_depend_only_on_the_commit(self):
        repository = self.root / 'work'
        identity = {'GIT_AUTHOR_NAME': 'x', 'GIT_AUTHOR_EMAIL': 'x', 'GIT_COMMITTER_NAME': 'x', 'GIT_COMMITTER_EMAIL': 'x'}
        subprocess.run(['git', 'init', '-q', repository], check=True)
        (repository / 'main.c').write_text('int main;\n')
        subprocess.run(['git', '-C', repository, 'add', '.'], check=True)
        with mock.patch.dict(os.environ, identity):
            subprocess.run(['git', '-C', repository, '-c', 'commit.gpgsign=false', 'commit', '-qm', 'x'], check=True)
        revision = subprocess.check_output(['git', '-C', repository, 'rev-parse', 'HEAD'], text=True).strip()
        outputs = [self.root / name for name in ('one.tar.gz', 'two.tar.gz')]
        for output in outputs:
            sources.snapshot(sources.KERNEL, revision, None, output, local=repository)
        self.assertEqual(outputs[0].read_bytes(), outputs[1].read_bytes())
        with tarfile.open(outputs[0]) as archive:
            self.assertIn(f'linux-socfpga-{revision[:12]}/main.c', archive.getnames())

    def test_packs_regular_files_only_and_leaves_no_partial_file(self):
        tree, output = self.root / 'tree', self.root / 'sources.tar'
        (tree / 'linux').mkdir(parents=True)
        (tree / 'SOURCE.md').write_text('x')
        (tree / 'linux/config').write_text('y')
        sources.pack(tree, output, 7)
        with tarfile.open(output) as archive:
            self.assertEqual([(m.name, m.mtime, m.uid, m.uname) for m in archive],
                             [('fes-de25-sources/SOURCE.md', 7, 0, ''), ('fes-de25-sources/linux/config', 7, 0, '')])
        output.unlink()
        (tree / 'link').symlink_to('/etc/passwd')
        with self.assertRaisesRegex(ValueError, 'not a regular file'):
            sources.pack(tree, output, 7)
        self.assertEqual([p.name for p in self.root.iterdir()], ['tree'])

    def _valid_tree(self, rootfs_sha, source_url=sources.FES):
        tree = self.root / 'valid-tree'
        legal = tree / 'buildroot/legal-info'
        target_rows = [
            MANIFEST,
            self._write_pkg(legal, 'target', 'glibc', '2.32',
                            license_files=('COPYING.LIB', 'LICENSES/'), archive='glibc-2.32.tar.xz'),
            self._write_pkg(legal, 'target', 'linux-headers', '5.10',
                            license_files=('COPYING',), archive='linux-5.10.tar.xz'),
            self._write_pkg(legal, 'target', 'dropbear', '2020.81',
                            license_files=('LICENSE',), archive='dropbear-2020.81.tar.bz2'),
        ]
        host_rows = [
            MANIFEST,
            self._write_pkg(legal, 'host', 'gcc-final', '9',
                            license_files=(), archive='gcc-9.tar.xz'),
            self._write_pkg(legal, 'host', 'binutils', '2.35',
                            license_files=('COPYING3', 'COPYING.LIB'), archive='binutils-2.35.tar.xz'),
        ]
        for rel, body in (
            ('SOURCE.md', f'# Source code\nroot file system SHA-256 `{rootfs_sha}`\n{source_url}\n'),
            ('buildroot/legal-info/manifest.csv', ''.join(target_rows)),
            ('buildroot/legal-info/host-manifest.csv', ''.join(host_rows)),
            ('buildroot/config', 'BR2_PACKAGE_DROPBEAR=y\n'),
            ('buildroot/buildroot-2021.02.4.tar.gz', 'br'),
            ('linux/config', 'CONFIG_ARM64=y\n'),
            ('linux/linux-socfpga-123456789012.tar.gz', 'linux'),
            ('u-boot/u-boot-socfpga-123456789012.tar.gz', 'uboot'),
            ('trusted-firmware/arm-trusted-firmware-123456789012.tar.gz', 'tfa'),
            ('bundled/emutos-src-1.4.tar.gz', 'emutos'),
            ('fes/fes-123456789012.tar.gz', 'fes'),
        ):
            path = tree / rel
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_text(body)
        return tree

    def test_verify_accepts_complete_archive_and_refuses_tampering(self):
        rootfs_sha = '1' * 64
        tree = self._valid_tree(rootfs_sha)
        archive = self.root / sources.SOURCES_NAME
        sources.pack(tree, archive, 1751459412)
        result = sources.verify(archive, expected_rootfs_sha256=rootfs_sha,
                                expected_sha256=sources.digest(archive))
        self.assertTrue(result['packages_verified'])
        self.assertEqual(result['rootfs_sha256'], rootfs_sha)
        with self.assertRaisesRegex(ValueError, 'not ' + '2' * 64):
            sources.verify(archive, expected_rootfs_sha256='2' * 64)
        with self.assertRaisesRegex(ValueError, 'SHA-256 differs'):
            sources.verify(archive, expected_sha256='0' * 64)
        glibc_src = tree / 'buildroot/legal-info/sources/glibc-2.32/glibc-2.32.tar.xz'
        glibc_src.unlink()
        missing_src = self.root / 'missing-glibc-src.tar'
        sources.pack(tree, missing_src, 1751459412)
        with self.assertRaisesRegex(ValueError, 'source archive missing for glibc'):
            sources.verify(missing_src)
        glibc_src.write_text('src')
        dropbear_lic = tree / 'buildroot/legal-info/licenses/dropbear-2020.81/LICENSE'
        dropbear_lic.unlink()
        missing_lic = self.root / 'missing-dropbear-lic.tar'
        sources.pack(tree, missing_lic, 1751459412)
        with self.assertRaisesRegex(ValueError, 'license file missing for dropbear'):
            sources.verify(missing_lic)
        dropbear_lic.write_text('lic')
        (tree / 'u-boot/u-boot-socfpga-123456789012.tar.gz').unlink()
        missing = self.root / 'missing-uboot.tar'
        sources.pack(tree, missing, 1751459412)
        with self.assertRaisesRegex(ValueError, 'U-Boot source tarball'):
            sources.verify(missing)
        (tree / 'u-boot/u-boot-socfpga-123456789012.tar.gz').write_text('uboot')
        (tree / 'SOURCE.md').write_text(
            f'# Source code\nroot file system SHA-256 `{rootfs_sha}`\nhttps://github.com/DeanoC/fes\n')
        retired = self.root / 'retired-url.tar'
        sources.pack(tree, retired, 1751459412)
        with self.assertRaisesRegex(ValueError, 'DeanoC/fes'):
            sources.verify(retired)

    def test_verify_cli_reports_json_for_valid_archive(self):
        rootfs_sha = '3' * 64
        archive = self.root / sources.SOURCES_NAME
        sources.pack(self._valid_tree(rootfs_sha), archive, 1751459412)
        proc = subprocess.run(
            ['python3', str(sources.ROOT / 'scripts/de25_sources_archive.py'),
             '--verify', str(archive), '--rootfs-sha256', rootfs_sha],
            check=True, capture_output=True, text=True)
        payload = json.loads(proc.stdout)
        self.assertEqual(payload['rootfs_sha256'], rootfs_sha)
        self.assertEqual(payload['sha256'], sources.digest(archive))


if __name__ == '__main__':
    unittest.main()

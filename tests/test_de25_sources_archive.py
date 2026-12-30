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
MANIFEST = '"PACKAGE","VERSION","LICENSE"\n'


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

    def legal_info(self, *names):
        (self.root / 'manifest.csv').write_text(MANIFEST + ''.join(f'"{name}","1.0","GPL-2.0"\n' for name in names))
        (self.root / 'host-manifest.csv').write_text(
            MANIFEST + '"gcc-final","9","GPL-3.0"\n"binutils","2.35","GPL-3.0"\n')

    def test_every_selected_package_is_listed(self):
        configuration = 'BR2_PACKAGE_DROPBEAR=y\nBR2_PACKAGE_BLUEZ5_UTILS=y\nBR2_PACKAGE_DROPBEAR_WTMP=y\n'
        self.legal_info('dropbear', 'bluez5_utils', 'glibc', 'linux-headers')
        sources.check_packages(self.root, configuration)
        self.legal_info('dropbear', 'linux-headers')
        with self.assertRaisesRegex(ValueError, 'BLUEZ5_UTILS, GLIBC'):
            sources.check_packages(self.root, configuration)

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


if __name__ == '__main__':
    unittest.main()

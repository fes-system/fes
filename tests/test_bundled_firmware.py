import hashlib
import importlib.util
from io import BytesIO
import json
from pathlib import Path
import sys
import tarfile
import tempfile
import unittest
from unittest.mock import patch
from zipfile import ZipFile

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT / 'scripts'))


def load(path, name):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


fw = load(ROOT / 'scripts/bundled_firmware.py', 'bundled_firmware')


def sha(data):
    return hashlib.sha256(data).hexdigest()


def tar_gz(members):
    out = BytesIO()
    with tarfile.open(fileobj=out, mode='w:gz') as archive:
        for name, data in members.items():
            info = tarfile.TarInfo(name)
            info.size = len(data)
            archive.addfile(info, BytesIO(data))
    return out.getvalue()


def zip_bytes(members):
    out = BytesIO()
    with ZipFile(out, 'w') as archive:
        for name, data in members.items():
            archive.writestr(name, data)
    return out.getvalue()


class BundledFirmwareTests(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.root = Path(self.tmp.name)
        rom0, rom1 = b'\x00' * 16, b'\x01' * 16
        self.tar = tar_gz({'roms/a.rom': rom0, 'roms/b.rom': rom1})
        self.zip = zip_bytes({'os/os.img': b'\x02' * 32, 'os/license.txt': b'GPL text'})
        self.archives = {
            'roms': {'url': 'https://example.invalid/roms.orig.tar.gz', 'sha256': sha(self.tar)},
            'os': {'url': 'https://example.invalid/os.zip', 'sha256': sha(self.zip)},
        }
        self.firmware = (
            dict(kind='firmware', id='pair', name='Pair', version='1', core_id='fes.pair', rom_id='pair-firmware',
                 file='pair.rom', archive='roms', members=('roms/a.rom', 'roms/b.rom'), size=32,
                 sha256=sha(rom0 + rom1), licence='LicenseRef-Test', licence_name='Test permission',
                 notice='Test notice.'),
            dict(kind='firmware', id='os', name='OS', version='2', core_id='fes.os', rom_id='os-firmware', file='os.img',
                 archive='os', members=('os/os.img',), size=32, sha256=sha(b'\x02' * 32),
                 licence='GPL-2.0-only', licence_name='GNU General Public License v2',
                 licence_member='os/license.txt', notice='Free.',
                 sources=({'url': 'https://example.invalid/os-src.tar.gz', 'sha256': 'f' * 64},)),
        )
        self.blobs = {self.archives['roms']['url']: self.tar, self.archives['os']['url']: self.zip}

    def test_default_cache_is_shared_recipe_cache_firmware_subdir(self):
        shared = Path(self.root) / 'out' / 'cache'
        with patch.object(fw, 'shared_cache_root', return_value=shared):
            self.assertEqual(fw.default_cache_dir(), shared / 'firmware')

    def fetcher(self, url, digest, cache):
        data = self.blobs[url]
        if sha(data) != digest:
            raise ValueError('digest')
        return data

    def test_stage_concatenates_members_and_writes_manifests(self):
        out = self.root / 'firmware'
        staged = fw.stage(out, self.root / 'cache', self.firmware, self.archives, self.fetcher)
        self.assertEqual([m['id'] for m in staged], ['pair', 'os'])
        self.assertEqual((out / 'pair/pair.rom').read_bytes(), b'\x00' * 16 + b'\x01' * 16)
        manifest = json.loads((out / 'os/manifest.json').read_text())
        self.assertEqual(manifest['format'], 2)
        self.assertEqual(manifest['kind'], 'firmware')
        self.assertEqual(manifest['rom_id'], 'os-firmware')
        self.assertEqual(manifest['licence_file'], 'LICENSE.txt')
        self.assertEqual(manifest['origins'], [self.archives['os']])
        self.assertEqual([s['sha256'] for s in manifest['sources']], ['f' * 64])
        self.assertEqual((out / 'os/LICENSE.txt').read_bytes(), b'GPL text')
        self.assertNotIn('licence_file', json.loads((out / 'pair/manifest.json').read_text()))
        for path in out.rglob('*'):
            if path.is_file():
                self.assertEqual(path.stat().st_mode & 0o777, 0o444)

    def disk_setup(self, image):
        kernel = zip_bytes({'BIN/KERNEL.SYS': b'KERNEL-BYTES', 'DOC/COPYING': b'GPL v2'})
        shell = zip_bytes({'BIN/COMMAND.COM': b'SHELL-BYTES'})
        archives = dict(self.archives, kernel={'url': 'https://example.invalid/kernel.zip', 'sha256': sha(kernel)},
                        shell={'url': 'https://example.invalid/freecom.zip', 'sha256': sha(shell)})
        self.blobs.update({archives['kernel']['url']: kernel, archives['shell']['url']: shell})
        (self.root / 'tree').mkdir(exist_ok=True)
        (self.root / 'tree/disk.img').write_bytes(image)
        disk = dict(kind='disk', id='boot', name='Boot disk', version='1', core_id='fes.pc',
                    file='boot.img', size=len(image), sha256=sha(image), tree_file='disk.img',
                    contains=(('kernel', 'BIN/KERNEL.SYS'), ('shell', 'BIN/COMMAND.COM')),
                    licence='GPL-2.0-only', licence_name='GPL v2', licence_archive='kernel',
                    licence_member='DOC/COPYING', notice='Free.', origin_archives=('kernel', 'shell'))
        return disk, archives

    def test_disk_object_is_the_tree_image_with_its_packages_as_origin_and_source(self):
        image = b'\0' * 7 + b'KERNEL-BYTES' + b'\0' * 3 + b'SHELL-BYTES' + b'\0' * 9
        disk, archives = self.disk_setup(image)
        out = self.root / 'objects'
        staged = fw.stage(out, self.root / 'cache', (disk,), archives, self.fetcher, self.root / 'tree')
        manifest = staged[0]
        self.assertEqual(manifest['kind'], 'disk')
        self.assertNotIn('rom_id', manifest)
        self.assertEqual(manifest['origins'], [archives['kernel'], archives['shell']])
        self.assertEqual(manifest['sources'], manifest['origins'])
        self.assertEqual((out / 'boot/boot.img').read_bytes(), image)
        self.assertEqual((out / 'boot/LICENSE.txt').read_bytes(), b'GPL v2')
        written = fw.fetch_sources(self.root / 'sources', self.root / 'cache', (disk,), self.fetcher, archives)
        self.assertEqual([Path(p).name for p in written], ['kernel.zip', 'freecom.zip'])

    def test_disk_image_without_a_package_binary_is_refused(self):
        # COMMAND.COM differs: the image was not made from the named package.
        image = b'\0' * 7 + b'KERNEL-BYTES' + b'\0' * 3 + b'SHELL-BYTEZ' + b'\0' * 9
        disk, archives = self.disk_setup(image)
        with self.assertRaisesRegex(ValueError, 'boot image does not hold BIN/COMMAND.COM from shell'):
            fw.stage(self.root / 'objects', self.root / 'cache', (disk,), archives, self.fetcher, self.root / 'tree')
        self.assertFalse((self.root / 'objects/boot').exists())

    def test_image_digest_mismatch_stages_nothing_for_it(self):
        bad = (dict(self.firmware[0], sha256='0' * 64),)
        with self.assertRaisesRegex(ValueError, 'pair image does not match'):
            fw.stage(self.root / 'firmware', self.root / 'cache', bad, self.archives, self.fetcher)
        self.assertFalse((self.root / 'firmware/pair').exists())

    def test_refuses_non_empty_output(self):
        out = self.root / 'firmware'
        out.mkdir()
        (out / 'old').write_text('x')
        with self.assertRaisesRegex(ValueError, 'not empty'):
            fw.stage(out, self.root / 'cache', self.firmware, self.archives, self.fetcher)

    def test_fetch_uses_cache_only_when_digest_matches(self):
        cache = self.root / 'cache'
        cache.mkdir()
        (cache / 'roms.orig.tar.gz').write_bytes(self.tar)
        self.assertEqual(fw.fetch(self.archives['roms']['url'], self.archives['roms']['sha256'], cache), self.tar)
        (cache / 'roms.orig.tar.gz').write_bytes(b'tampered')
        # A bad cache entry is refetched, and a bad download is refused.
        with patch.object(fw.urllib.request, 'urlopen') as urlopen:
            urlopen.return_value.__enter__.return_value.read.return_value = self.tar
            self.assertEqual(fw.fetch(self.archives['roms']['url'], self.archives['roms']['sha256'], cache), self.tar)
            self.assertEqual((cache / 'roms.orig.tar.gz').read_bytes(), self.tar)
            (cache / 'roms.orig.tar.gz').write_bytes(b'tampered')
            urlopen.return_value.__enter__.return_value.read.return_value = b'also tampered'
            with self.assertRaisesRegex(ValueError, 'does not match'):
                fw.fetch(self.archives['roms']['url'], self.archives['roms']['sha256'], cache)
        self.assertEqual((cache / 'roms.orig.tar.gz').read_bytes(), b'tampered')

    def test_fetch_sources_copies_only_free_software_sources(self):
        self.blobs['https://example.invalid/os-src.tar.gz'] = b'source'
        firmware = (self.firmware[0], dict(self.firmware[1], sources=({'url': 'https://example.invalid/os-src.tar.gz', 'sha256': sha(b'source')},)))
        written = fw.fetch_sources(self.root / 'sources', self.root / 'cache', firmware, self.fetcher, self.archives)
        self.assertEqual([Path(p).name for p in written], ['os-src.tar.gz'])

    def test_v1_firmware_set_is_the_agreed_one(self):
        # Spectrum 48K, 128K/+2 and +2A/+3, and EmuTOS for the ST (Deano,
        # 1 November 2026). ZX81 family, Pentagon and C64 stay user-supplied.
        firmware = [e for e in fw.FIRMWARE if e['kind'] == 'firmware' and not e.get('open_rom')]
        self.assertEqual(sorted(e['core_id'] for e in firmware),
                         ['fes.atari-st', 'fes.spectrum'])
        sizes = {e['core_id']: e['size'] for e in firmware}
        self.assertEqual(sizes, {'fes.spectrum': 163840, 'fes.atari-st': 196608})
        for entry in firmware:
            self.assertTrue(entry['notice'])
            self.assertIn(entry['archive'], fw.ARCHIVES)
            if entry['core_id'] != 'fes.atari-st':
                self.assertIn(fw.AMSTRAD_PERMISSION, entry['notice'])
        emutos = next(e for e in fw.FIRMWARE if e['core_id'] == 'fes.atari-st')
        self.assertEqual(emutos['licence'], 'GPL-2.0-only')
        self.assertTrue(emutos['sources'][0]['url'].endswith('emutos-src-1.4.tar.gz'))
        # The US image starts the ST at 60 Hz, where protected European games hang.
        self.assertEqual(emutos['file'], 'etos192uk.img')

    def test_the_freedos_disk_is_the_pcxt_package_floppy(self):
        # The one bundled disk: the pinned PC/XT FreeDOS floppy (Deano, 21
        # November 2026), the same bytes hardware-dos.json and the lock name.
        disks = [e for e in fw.FIRMWARE if e['kind'] == 'disk']
        self.assertEqual([e['id'] for e in disks], ['freedos-xt-360'])
        disk = disks[0]
        meta = json.loads((ROOT / 'sources/misteross/cores/fes-pcxt/firmware/hardware-dos.json').read_text())['floppy']
        lock = json.loads((ROOT / 'sources/misteross/cores/fes-pcxt/sim/freedos.lock').read_text())
        self.assertEqual((disk['sha256'], disk['size']), (meta['sha256'], meta['size']))
        self.assertEqual(disk['tree_file'], 'sources/misteross/cores/fes-pcxt/' + meta['file'])
        self.assertEqual(sha((ROOT / disk['tree_file']).read_bytes()), disk['sha256'])
        self.assertEqual(disk['core_id'], 'fes.pcxt-dos')
        # The packages pin the same binaries the image was assembled from.
        self.assertEqual(dict(disk['contains']), {'freedos-kernel': 'BIN/KERNL86N.SYS', 'freedos-freecom': 'BIN/COMMAND.COM'})
        self.assertIn('BIN/KERNL86N.SYS', lock['packages']['kernel']['files'])
        self.assertIn('BIN/COMMAND.COM', lock['packages']['freecom']['files'])

    def test_soundfont_object_uses_licence_path_and_archive_source(self):
        sf_bytes = b'RIFF\x10\x00\x00\x00sfbk' + b'\x00' * 12
        sf_tar = tar_gz({'sf/Test.sf2': sf_bytes})
        archives = dict(self.archives, sf={'url': 'https://example.invalid/sf.orig.tar.gz', 'sha256': sha(sf_tar)})
        self.blobs[archives['sf']['url']] = sf_tar
        (self.root / 'tree').mkdir(exist_ok=True)
        (self.root / 'tree/GPL-2.0.txt').write_bytes(b'GPL-2.0 text')
        sf = dict(kind='soundfont', id='test-sf', name='Test SoundFont', version='1', core_id='fes.pc386',
                  file='Test.sf2', archive='sf', members=('sf/Test.sf2',), size=len(sf_bytes),
                  sha256=sha(sf_bytes), licence='GPL-2.0-only', licence_name='GNU General Public License v2',
                  licence_path='GPL-2.0.txt', notice='Free.')
        out = self.root / 'sf-objects'
        staged = fw.stage(out, self.root / 'cache', (sf,), archives, self.fetcher, self.root / 'tree')
        manifest = staged[0]
        self.assertEqual(manifest['kind'], 'soundfont')
        self.assertNotIn('rom_id', manifest)
        self.assertEqual(manifest['licence_file'], 'LICENSE.txt')
        self.assertEqual(manifest['origins'], [archives['sf']])
        self.assertEqual(manifest['sources'], manifest['origins'])
        self.assertEqual((out / 'test-sf/Test.sf2').read_bytes(), sf_bytes)
        self.assertEqual((out / 'test-sf/LICENSE.txt').read_bytes(), b'GPL-2.0 text')

    def test_timgm6mb_soundfont_is_pinned(self):
        soundfonts = [e for e in fw.FIRMWARE if e['kind'] == 'soundfont']
        self.assertEqual([e['id'] for e in soundfonts], ['timgm6mb'])
        sf = soundfonts[0]
        self.assertEqual(sf['core_id'], 'fes.pc386')
        self.assertEqual(sf['file'], 'TimGM6mb.sf2')
        self.assertEqual(sf['licence'], 'GPL-2.0-only')
        self.assertEqual(sf['size'], 5969788)
        self.assertEqual(sf['sha256'], 'c5378b62028c920cb11e4803327983fee2f2cdff5dc89c708e39da417e51c854')
        self.assertIn(sf['archive'], fw.ARCHIVES)
        self.assertTrue((ROOT / sf['licence_path']).is_file())


FAMILY_CORE = """\
version = 1
family = "demo"
cores = ["fes.demo"]
"""
FAMILY_FIRMWARE = """\
[[firmware]]
id = "fes-open-demo"
name = "FES Open Demo ROMs"
version = "open ROM"
core_id = "fes.demo"
rom_id = "machine-rom"
file = "demo-openrom.bin"
size = 12288
builder = "scripts/build_demo_openrom.py"
sources = [
    "cores/fes-demo/openrom",
    "cores/fes-demo/openrom-b",
    "cores/fes-demo/openrom/font.txt",
    "scripts/build_demo_openrom.py",
    "scripts/z80asm.py",
]
licence = "GPL-2.0-or-later"
licence_name = "GNU General Public License v2 or later"
licence_files = ["../FogCast/licenses/spdx/GPL-2.0.txt"]
notice = "Free."
"""


class CatalogOpenROMTests(unittest.TestCase):
    """--catalog stages FES's open ROMs from a commit of the tree."""

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.root = Path(self.tmp.name) / 'tree'
        files = {
            'sources/misteross/cores/fes-demo/openrom/openrom.asm': b'main',
            'sources/misteross/cores/fes-demo/openrom/sysvars.inc': b'vars',
            'sources/misteross/cores/fes-demo/openrom/font.txt': b'font',
            'sources/misteross/cores/fes-demo/openrom-b/openrom.asm': b'second main',
            'sources/misteross/cores/fes-demo/openrom-b/README.md': b'not a source',
            'sources/misteross/scripts/build_demo_openrom.py': b'build',
            'sources/misteross/scripts/z80asm.py': b'asm',
            'sources/FogCast/licenses/spdx/GPL-2.0.txt': b'GPL-2.0 text',
            'config/core-recipes.toml':
                b'version = 1\nfamilies = ["sources/misteross/cores/fes-demo/fes/core.toml"]\n',
            'sources/misteross/cores/fes-demo/fes/core.toml': FAMILY_CORE.encode(),
            'sources/misteross/cores/fes-demo/fes/firmware.toml': FAMILY_FIRMWARE.encode(),
        }
        for name, data in files.items():
            (self.root / name).parent.mkdir(parents=True, exist_ok=True)
            (self.root / name).write_bytes(data)
        git = ['git', '-C', str(self.root), '-c', 'user.name=t', '-c', 'user.email=t@example.invalid']
        fw.subprocess.run(git[:3] + ['init', '-q'], check=True)
        fw.subprocess.run(git + ['add', '.'], check=True)
        fw.subprocess.run(git + ['commit', '-q', '-m', 'tree'], check=True)
        self.commit = fw.subprocess.run(git[:3] + ['rev-parse', 'HEAD'], check=True,
                                        capture_output=True, text=True).stdout.strip()
        self.built = []

    def assemble(self, builder, root):
        self.built.append(builder)
        return bytes([0x81]) * 8192 + bytes([0x80]) * 4096

    def stage(self, out='out'):
        with patch.object(fw, 'assemble_family_rom', self.assemble):
            return fw.stage_catalog(Path(self.tmp.name) / out, root=self.root, commit='HEAD',
                                    firmware=fw.family_firmware(self.root))

    def test_stages_each_open_rom_with_its_commit_sources(self):
        staged = {m['id']: m for m in self.stage()}
        self.assertEqual((list(staged), self.built), (['fes-open-demo'],
                          ['sources/misteross/scripts/build_demo_openrom.py']))
        demo = staged['fes-open-demo']
        self.assertEqual(demo['format'], 2)
        self.assertEqual((demo['core_id'], demo['rom_id']), ('fes.demo', 'machine-rom'))
        self.assertEqual(demo['size'], 12288)
        self.assertEqual(demo['sha256'], sha(self.assemble('', self.root)))
        self.assertEqual(demo['licence'], 'GPL-2.0-or-later')
        raw = f'https://raw.githubusercontent.com/fes-system/fes/{self.commit}/'
        self.assertEqual([s['url'] for s in demo['sources']], [
            raw + 'sources/misteross/cores/fes-demo/openrom/openrom.asm',
            raw + 'sources/misteross/cores/fes-demo/openrom/sysvars.inc',
            raw + 'sources/misteross/cores/fes-demo/openrom-b/openrom.asm',
            raw + 'sources/misteross/cores/fes-demo/openrom/font.txt',
            raw + 'sources/misteross/scripts/build_demo_openrom.py',
            raw + 'sources/misteross/scripts/z80asm.py',
        ])
        self.assertEqual(demo['sources'][0]['sha256'], sha(b'main'))
        self.assertEqual(demo['origins'], demo['sources'][:1])

        directory = Path(self.tmp.name) / 'out' / 'fes-open-demo'
        self.assertEqual(sorted(p.name for p in directory.iterdir()),
                         ['LICENSE.txt', 'demo-openrom.bin', 'manifest.json'])
        self.assertEqual((directory / 'LICENSE.txt').read_bytes(), b'GPL-2.0 text')
        self.assertEqual(json.loads((directory / 'manifest.json').read_text()), demo)
        self.assertEqual(demo['licence_file'], 'LICENSE.txt')

    def test_rejects_an_unknown_rom_model(self):
        with self.assertRaisesRegex(ValueError, 'unknown open ROM'):
            fw.assemble_open_rom('bad-model', ROOT)

    def test_refuses_a_tree_that_differs_from_the_commit(self):
        (self.root / 'sources/misteross/scripts/z80asm.py').write_bytes(b'changed')
        with self.assertRaisesRegex(ValueError, 'differs from'):
            self.stage()

    def test_refuses_an_unknown_commit(self):
        with patch.object(fw, 'assemble_family_rom', self.assemble), \
                self.assertRaises(fw.subprocess.CalledProcessError):
            fw.stage_catalog(Path(self.tmp.name) / 'out', root=self.root, commit='no-such-ref')

    def test_a_wrong_size_image_is_refused(self):
        with patch.object(fw, 'assemble_family_rom', lambda builder, root: b'short'), \
                self.assertRaisesRegex(ValueError, 'built 5 bytes'):
            fw.stage_catalog(Path(self.tmp.name) / 'out', root=self.root, commit='HEAD',
                             firmware=fw.family_firmware(self.root))

    def test_sources_of_an_assembled_tree_are_the_familys_and_fes_own(self):
        # The assembled commit is on no server, so no URL may name it.
        record = dict(repository='https://github.com/fes-system/fes-demo', commit='a' * 40, fes_ref='f' * 40,
                      files=['cores/fes-demo/openrom/openrom.asm', 'scripts/build_demo_openrom.py'])
        path = self.root / 'native-core-assembly.json'
        path.write_text(json.dumps(record))
        urls = [s['url'] for s in self.stage()[0]['sources']]
        raw = 'https://raw.githubusercontent.com/fes-system/'
        self.assertIn(raw + 'fes-demo/' + 'a' * 40 + '/cores/fes-demo/openrom/openrom.asm', urls)
        self.assertIn(raw + 'fes-demo/' + 'a' * 40 + '/scripts/build_demo_openrom.py', urls)
        self.assertIn(raw + 'fes/' + 'f' * 40 + '/sources/misteross/scripts/z80asm.py', urls)
        self.assertFalse([url for url in urls if self.commit in url])
        path.write_text(json.dumps(dict(record, repository='/local/fes-demo')))
        with self.assertRaisesRegex(ValueError, 'not on GitHub'):
            self.stage('other')

    def test_the_familys_builder_writes_the_image(self):
        (self.root / 'sources/misteross/scripts/build_demo_openrom.py').write_text(
            'import sys\nfrom pathlib import Path\nassert sys.argv[1] == "--image"\n'
            'assert Path("cores/fes-demo").is_dir()\nPath(sys.argv[2]).write_bytes(b"rom")\n')
        entry, = fw.family_firmware(self.root)
        self.assertEqual(fw.assemble_family_rom(entry['builder'], self.root), b'rom')

    def test_family_disk_stages_with_its_sources_and_without_rom_id(self):
        listing = self.root / 'sources/misteross/cores/fes-demo/notebook.bas'
        listing.write_text('10 PRINT 42\n')
        builder = self.root / 'sources/misteross/scripts/build_demo_disk.py'
        builder.write_text('import sys\nfrom pathlib import Path\n'
                           'assert sys.argv[1] == "--image"\n'
                           'Path(sys.argv[2]).write_bytes(b"d" * 174848)\n')
        declaration = self.root / 'sources/misteross/cores/fes-demo/fes/firmware.toml'
        declaration.write_text(FAMILY_FIRMWARE + """\n[[disk]]
id = "demo-notes"
name = "Demo Notes"
version = "1.0"
core_id = "fes.demo"
file = "NOTES.d64"
size = 174848
builder = "scripts/build_demo_disk.py"
sources = ["cores/fes-demo/notebook.bas", "scripts/build_demo_disk.py"]
licence = "GPL-2.0-or-later"
licence_name = "GPL v2 or later"
licence_files = ["../FogCast/licenses/spdx/GPL-2.0.txt"]
notice = "An original notebook disk."
""")
        git = ['git', '-C', str(self.root), '-c', 'user.name=t', '-c', 'user.email=t@example.invalid']
        fw.subprocess.run(git + ['add', '.'], check=True)
        fw.subprocess.run(git + ['commit', '-q', '-m', 'notebook'], check=True)
        # An assembled tree is not published: its source URLs must name the
        # family commit instead of the synthetic assembly commit.
        record = dict(repository='https://github.com/fes-system/fes-demo.git', commit='a' * 40, fes_ref='f' * 40,
                      files=['cores/fes-demo/notebook.bas', 'scripts/build_demo_disk.py'])
        (self.root / 'native-core-assembly.json').write_text(json.dumps(record))
        rom, disk = fw.family_firmware(self.root)
        self.assertEqual((rom['kind'], disk['kind']), ('firmware', 'disk'))
        out = Path(self.tmp.name) / 'disk-out'
        manifest, = fw.stage_catalog(out, root=self.root, commit='HEAD', firmware=[disk])
        self.assertEqual((manifest['kind'], manifest['core_id'], manifest['size']), ('disk', 'fes.demo', 174848))
        self.assertNotIn('rom_id', manifest)
        self.assertEqual((out / 'demo-notes' / 'NOTES.d64').read_bytes(), b'd' * 174848)
        self.assertEqual(json.loads((out / 'demo-notes' / 'manifest.json').read_text()), manifest)
        self.assertEqual(len(manifest['sources']), 2)
        raw = 'https://raw.githubusercontent.com/fes-system/fes-demo/' + 'a' * 40 + '/'
        self.assertEqual([item['url'] for item in manifest['sources']],
                         [raw + 'cores/fes-demo/notebook.bas', raw + 'scripts/build_demo_disk.py'])
        self.assertEqual(manifest['origins'], manifest['sources'][:1])
        self.assertEqual((out / 'demo-notes' / 'LICENSE.txt').read_bytes(), b'GPL-2.0 text')
        for bad in (dict(disk, rom_id='machine-rom'), dict(disk, kind='other')):
            with self.subTest(bad=bad), self.assertRaisesRegex(ValueError, 'firmware ROM or a disk'):
                fw.stage_catalog(Path(self.tmp.name) / ('bad-' + str(len(list(Path(self.tmp.name).glob('bad-*'))))),
                                 root=self.root, commit='HEAD', firmware=[bad])

    def test_family_disk_declaration_rejects_rom_id_and_unknown_core(self):
        disk = FAMILY_FIRMWARE.replace('[[firmware]]', '[[disk]]').replace('rom_id = "machine-rom"\n', '')
        entry, = fw.read_family_firmware(disk, 'firmware.toml', ['fes.demo'])
        self.assertEqual(entry['kind'], 'disk')
        with self.assertRaisesRegex(ValueError, 'exactly'):
            fw.read_family_firmware(disk + 'rom_id = "machine-rom"\n', 'firmware.toml', ['fes.demo'])
        with self.assertRaisesRegex(ValueError, 'not one of the family'):
            fw.read_family_firmware(disk.replace('core_id = "fes.demo"', 'core_id = "fes.other"'),
                                    'firmware.toml', ['fes.demo'])

    def test_refuses_a_bad_family_declaration(self):
        for old, new, problem in (
                ('core_id = "fes.demo"', 'core_id = "fes.c64"', "not one of the family's cores"),
                ('rom_id = "machine-rom"\n', '', 'exactly'),
                ('size = 12288', 'size = "12288"', 'size is a number'),
                ('"scripts/z80asm.py"', '3', 'lists of paths'),
                ('id = "fes-open-demo"', 'id = "../other"', 'plain names'),
                ('../FogCast/', '../../../', 'outside the tree'),
                ('[[firmware]]', '[[other]]', 'tables only')):
            with self.subTest(new=new):
                self.assertIn(old, FAMILY_FIRMWARE)
                with self.assertRaisesRegex(ValueError, problem):
                    fw.read_family_firmware(FAMILY_FIRMWARE.replace(old, new, 1), 'firmware.toml', ['fes.demo'])


if __name__ == '__main__':
    unittest.main()

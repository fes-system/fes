# SPDX-License-Identifier: MIT
"""pc386 machine M1-M5: firmware/audio imports, boot reports, directed
device, audio, OPL2, presenter and port 2 benches, and the M5 system bench's
report and producer inputs. No network access; the oracle boot and VGA
replay are separate suites."""
import hashlib
import io
import json
import os
import re
import shutil
import subprocess
import tempfile
import unittest
import zipfile
from pathlib import Path
from unittest import mock

from scripts import build_pc386_firmware as firmware
from scripts import build_pc386_freedos_image as freedos
from scripts import pc386_quartus as producer
from scripts import sim_fes_pc386 as sim
from scripts import synth_fes_pc386 as synthesis

VERILATOR = shutil.which(os.environ.get('VERILATOR', 'verilator'))


def speedsys_bios_vendor(rom: bytes):
    """SpeedSys 4.78's BIOS-vendor scan (#1557), from its code at 1348h-13A0h.

    With DS = F000h it reads a dword at SI and steps SI on by one, up to FFFAh
    times, looking for '198' or '199'. The byte four on from the match must be
    ',', '-' or a space; then an A-Z within the next 12 bytes starts the vendor
    name, up to 30 bytes and ending at a full stop. Returns the name, '' when a
    year matched but no name followed (DS is restored), or None when no year
    matched: that path leaves DS at F000h and SpeedSys's speed test never
    finishes."""
    si = 0
    for _ in range(0xfffa):
        found = rom[si:si + 3]
        si += 4
        if found in (b'198', b'199') and rom[si:si + 1] in (b',', b'-', b' '):
            for _ in range(12):
                if 0x41 <= rom[si] <= 0x5a:
                    name = rom[si:si + 30]
                    end = name.find(b'.')
                    return name[:end if end >= 0 else 30].decode('ascii')
                si += 1
            return ''
        si -= 3
    return None


class FirmwareTest(unittest.TestCase):
    def test_bios_identification_line_names_the_vendor_for_speedsys(self):
        source = (firmware.FIRMWARE / 'rombios/rombios.c').read_text()
        line = re.search(r'#define BIOS_AT_IDENTITY_STRING "([^"]*)"', source).group(1)
        self.assertIn('.ascii BIOS_AT_IDENTITY_STRING', source)
        self.assertEqual(speedsys_bios_vendor(bytes(16) + line.encode('ascii') + bytes(64)), 'FES pc386 BIOS')
        # The upstream copyright line alone has no 198x/199x year.
        self.assertIsNone(speedsys_bios_vendor(b'(c) 2001-2026  The Bochs Project' + bytes(64)))
        image = firmware.BUILD / 'pc386-bios.bin'
        if image.exists() and hashlib.sha256(image.read_bytes()).hexdigest() == \
                firmware.read_lock()['images']['bios']['sha256']:
            self.assertEqual(speedsys_bios_vendor(image.read_bytes() + bytes(64)), 'FES pc386 BIOS')

    def test_vendored_sources_match_their_manifests(self):
        for name in ('rombios', 'vgabios'):
            firmware.verify_sources(name)

    def test_changed_files_record_upstream_hashes_and_dated_changes(self):
        for name in ('rombios', 'vgabios'):
            manifest = json.loads((firmware.FIRMWARE / name / 'source.json').read_text())
            self.assertEqual(manifest['license'], 'LGPL-2.1-or-later')
            changed = [item for item in manifest['files'] if 'upstream_sha256' in item]
            self.assertEqual(bool(changed), bool(manifest['local_changes']), name)
            for change in manifest['local_changes']:
                self.assertRegex(change, r'^\d{4}-\d{2}-\d{2} ')
            for item in changed:
                text = (firmware.FIRMWARE / name / item['path']).read_text(errors='replace')
                self.assertIn('FES 20', text, f'{name}/{item["path"]} marks no local change')

    def test_a_changed_source_is_refused(self):
        with tempfile.TemporaryDirectory() as directory:
            tree = Path(directory) / 'vgabios'
            shutil.copytree(firmware.FIRMWARE / 'vgabios', tree)
            with (tree / 'vgabios.h').open('a') as stream:
                stream.write('\n')
            with mock.patch.object(firmware, 'FIRMWARE', Path(directory)):
                with self.assertRaisesRegex(firmware.FirmwareError, 'does not match'):
                    firmware.verify_sources('vgabios')

    def test_lock_pins_dev86_and_both_images(self):
        lock = firmware.read_lock()
        self.assertEqual(lock['dev86']['revision'], firmware.DEV86_REVISION)
        for name, spec in firmware.IMAGES.items():
            self.assertEqual(lock['images'][name]['bytes'], spec['bytes'])
            self.assertRegex(lock['images'][name]['sha256'], r'^[0-9a-f]{64}$')
        self.assertEqual(lock['dev86']['mirror'], firmware.DEV86_MIRROR)

    def test_ata_writes_wait_for_not_bsy_before_reading_status(self):
        text = (firmware.FIRMWARE / 'rombios/rombios.c').read_text()
        fn_start = text.index('Bit16u ata_cmd_data_io(ioflag,')
        tail_start = text.index('write_word_DS(&EbdaData->ata.trsfsectors,current);', fn_start)
        fn_end = text.index('// Enable interrupts', tail_start)
        tail = text[tail_start:fn_end]
        wait = 'await_ide(NOT_BSY, iobase1, IDE_TIMEOUT);'
        stat = 'status = inb(iobase1 + ATA_CB_STAT);'
        prefix = tail[:tail.index(stat)]
        self.assertIn('\n    ' + wait + '\n', prefix)
        self.assertNotIn('if(ioflag == 0)', prefix)
        self.assertNotIn('if (ioflag == 0)', prefix)

    @staticmethod
    def _dev86_source(root, name, content):
        """A one-commit repository and a mirror archive of it; return (commit, mirror)."""
        work = root / name
        (work / 'dev86.git').mkdir(parents=True)
        git = ['git', '-C', str(work / 'dev86.git'), '-c', 'user.name=t', '-c', 'user.email=t@example.invalid']
        subprocess.run([*git, 'init', '-q'], check=True)
        (work / 'dev86.git/Makefile').write_text(content)
        subprocess.run([*git, 'add', 'Makefile'], check=True)
        subprocess.run([*git, 'commit', '-q', '-m', name], check=True)
        commit = subprocess.check_output([*git, 'rev-parse', 'HEAD'], text=True).strip()
        archive = root / f'{name}.tar.gz'
        subprocess.run(['tar', '-C', str(work), '-czf', str(archive), 'dev86.git'], check=True)
        return commit, {'url': archive.as_uri(),
                        'sha256': hashlib.sha256(archive.read_bytes()).hexdigest()}

    def test_dev86_fetch_falls_back_to_the_pinned_mirror(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            commit, mirror = self._dev86_source(root, 'pinned', 'all:\n')
            unreachable = (root / 'absent').as_uri()

            tree = root / 'build/dev86'
            firmware.fetch_dev86(tree, commit, unreachable, mirror)
            self.assertEqual(firmware._git(tree, 'rev-parse', 'HEAD'), commit)
            self.assertEqual((tree / 'Makefile').read_text(), 'all:\n')
            self.assertEqual([path.name for path in tree.parent.iterdir()], ['dev86'])

            # The repository is used when it answers; the mirror is not consulted.
            tree = root / 'direct/dev86'
            firmware.fetch_dev86(tree, commit, (root / 'pinned/dev86.git').as_uri(),
                                 {'url': unreachable, 'sha256': '0' * 64})
            self.assertEqual(firmware._git(tree, 'rev-parse', 'HEAD'), commit)

    def test_dev86_mirror_fallback_extracts_without_tar_filter(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            commit, mirror = self._dev86_source(root, 'pinned', 'all:\n')
            unreachable = (root / 'absent').as_uri()
            extract_calls = []
            extractall = firmware.tarfile.TarFile.extractall

            def record_extractall(archive, *args, **kwargs):
                extract_calls.append(kwargs)
                return extractall(archive, *args, **kwargs)

            tree = root / 'build/dev86'
            with mock.patch.object(firmware.tarfile, 'data_filter', None, create=True), \
                    mock.patch.object(firmware.tarfile.TarFile, 'extractall', new=record_extractall):
                firmware.fetch_dev86(tree, commit, unreachable, mirror)

            self.assertEqual(firmware._git(tree, 'rev-parse', 'HEAD'), commit)
            self.assertTrue(extract_calls)
            self.assertTrue(all('filter' not in kwargs for kwargs in extract_calls))

    def test_dev86_mirror_fallback_rejects_traversal_member(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            archive_path = root / 'unsafe.tar.gz'
            payload = b'outside'
            with firmware.tarfile.open(archive_path, 'w:gz') as archive:
                member = firmware.tarfile.TarInfo('dev86.git/../../escape')
                member.size = len(payload)
                archive.addfile(member, io.BytesIO(payload))
            archive_bytes = archive_path.read_bytes()
            mirror = {'url': archive_path.as_uri(),
                      'sha256': hashlib.sha256(archive_bytes).hexdigest()}
            destination = root / 'unpacked'

            with mock.patch.object(firmware.tarfile, 'data_filter', None, create=True):
                with self.assertRaisesRegex(firmware.FirmwareError, 'unsafe archive member path'):
                    firmware._unpack_mirror(mirror, destination)

            self.assertFalse((root / 'escape').exists())

    def test_dev86_fetch_refuses_a_source_without_the_pinned_commit(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            commit, mirror = self._dev86_source(root, 'pinned', 'all:\n')
            _other, wrong = self._dev86_source(root, 'other', 'all: changed\n')
            unreachable = (root / 'absent').as_uri()
            cases = {
                # A mirror at another commit, and a repository at another commit.
                'wrong mirror': (unreachable, wrong, 'no source supplied'),
                'wrong repository': ((root / 'other/dev86.git').as_uri(), wrong, 'no source supplied'),
                # The right repository in an archive whose digest is not the pinned one.
                'wrong digest': (unreachable, dict(mirror, sha256='0' * 64), 'not the pinned'),
                'no mirror': (unreachable, {'url': unreachable, 'sha256': '0' * 64},
                              'no source supplied'),
            }
            stalled = subprocess.TimeoutExpired(['git'], firmware.DEV86_FETCH_SECONDS)
            with mock.patch.object(firmware.subprocess, 'run', side_effect=stalled):
                with self.assertRaisesRegex(firmware.FirmwareError, 'timed out'):
                    firmware.fetch_dev86(root / 'stalled/dev86', commit, unreachable, mirror)
            self.assertEqual(list((root / 'stalled').iterdir()), [])
            for name, (repository, archive, message) in cases.items():
                with self.subTest(name):
                    tree = root / name / 'dev86'
                    with self.assertRaisesRegex(firmware.FirmwareError, message):
                        firmware.fetch_dev86(tree, commit, repository, archive)
                    self.assertEqual(list(tree.parent.iterdir()), [])


class FreedosImageTest(unittest.TestCase):
    @staticmethod
    def games_entry(entry: int) -> list[str]:
        """The FDCONFIG.SYS lines the kernel runs for one boot-menu entry."""
        lines = []
        for line in freedos.PROFILES['games']['fdconfig'].split('\r\n'):
            match = re.match(r'(\d+)\?(.*)', line)
            if match and str(entry) not in match.group(1):
                continue
            lines.append(match.group(2) if match else line)
        return [line for line in lines if line and not line.startswith(('MENU ', 'MENUDEFAULT'))]

    def test_games_menu_takes_the_ultima_vii_setup_without_a_key(self):
        # Kit and simulation runs press nothing at boot: entry 1 after 3 seconds.
        self.assertIn('MENUDEFAULT=1,3\r\n', freedos.PROFILES['games']['fdconfig'])

    def test_games_default_keeps_the_kernel_out_of_the_hma(self):
        # The kernel in the HMA holds an XMS A20 lock (05h), so Ultima VII's
        # Voodoo global disable (04h) fails (#1409, #1526): entry 1 keeps it low
        # and moves its data, files, buffers and the shell to upper memory.
        default = self.games_entry(1)
        self.assertIn('DOS=UMB', default)
        self.assertNotIn('DOS=HIGH,UMB', default)
        self.assertIn('DOSDATA=UMB', default)
        self.assertTrue(any(line.startswith('SHELLHIGH=') for line in default))
        self.assertIn('BUFFERSHIGH=16', default)
        self.assertEqual(self.games_entry(2).count('DOS=HIGH,UMB'), 1)

    def test_games_ems_driver_is_on_entry_3_only(self):
        # Ultima VII refuses to run while an expanded memory manager is
        # resident, so the EMS board's driver is on entry 3, entry 1's setup
        # plus FESEMS.SYS (docs/pc386-machine-design.md, "EMS board").
        driver = 'DEVICEHIGH=C:\\FDOS\\BIN\\FESEMS.SYS'
        self.assertNotIn(driver, self.games_entry(1))
        self.assertNotIn(driver, self.games_entry(2))
        self.assertEqual([line for line in self.games_entry(3) if line != driver], self.games_entry(1))
        self.assertIn(driver, self.games_entry(3))
        self.assertEqual(freedos.PROFILES['games']['bin']['FESEMS.SYS'], freedos.FESEMS)

    def test_games_upper_memory_stops_below_the_ems_frame(self):
        # The board's frame is E0000h-EFFFFh: UMBM must not hand it to DOS.
        umbm = [line for line in self.games_entry(1) if 'UMBM.EXE' in line]
        self.assertEqual(umbm, ['DEVICE=C:\\FDOS\\BIN\\UMBM.EXE /I=C800-DFFF'])

    def test_games_files_meet_strike_commander(self):
        # Strike Commander asks for FILES=25 (#1525).
        for entry in (1, 2, 3, 4):
            files = [int(line.split('=')[1]) for line in self.games_entry(entry)
                     if line.startswith(('FILES=', 'FILESHIGH='))]
            self.assertEqual(len(files), 1, entry)
            self.assertGreaterEqual(files[0], 25, entry)

    def test_games_share_is_on_the_windows_entry_only(self):
        # WIN386's DOSMGR runs on FreeDOS only with SHARE loaded (#1725, #1729);
        # entry 4 is entry 2 plus SHARE, and the games' entries go without it.
        share = 'INSTALLHIGH=C:\\FDOS\\BIN\\SHARE.COM'
        for entry in (1, 2, 3):
            self.assertFalse(any('SHARE' in line for line in self.games_entry(entry)), entry)
        self.assertEqual([line for line in self.games_entry(4) if line != share], self.games_entry(2))
        self.assertIn(share, self.games_entry(4))
        self.assertEqual(freedos.PROFILES['games']['bin']['SHARE.COM'], ('share', 'build-output/share.com'))

    def test_lock_pins_each_package_at_the_release_tag(self):
        lock = freedos.lock()
        self.assertEqual(lock['tag'], 'FreeDOS-v1.4')
        self.assertEqual(set(lock['packages']),
                         {'kernel', 'freecom', 'fdisk', 'himemx', 'jemm', 'ctmouse', 'mem', 'share'})
        self.assertEqual(set(lock['packages']), {name for spec in freedos.PROFILES.values() for name in spec['packages']})
        for name, spec in lock['packages'].items():
            if 'build' in spec:
                continue
            self.assertRegex(spec['commit'], r'^[0-9a-f]{40}$')
            if name == 'jemm':
                # Jemm has no LICENSE file: its Readme's section 9 makes UMBM public domain.
                self.assertIn('UMBM public domain', spec['license'])
                self.assertIn('DOC/JEMM/Readme.txt', spec['files'])
                continue
            self.assertIn('GPL', spec['license'])
            self.assertIn('LICENSE', spec['files'])

    def test_lock_builds_the_kernel_and_share_from_the_release_source(self):
        # Kernel 2046's 386 FAT12/FAT16 build answers WIN386's INT 2Fh 1605h
        # and 1607h/0015h callouts; FreeDOS 1.4's 2043 does not (#1725). It is
        # built from the release's source with fes#1777's patch, and SHARE
        # from the same archive's share tree, which answers 2F/10A6h.
        packages = freedos.lock()['packages']
        toolchains = freedos.lock()['toolchains']
        for name in ('kernel', 'share'):
            with self.subTest(name=name):
                spec = packages[name]
                self.assertEqual(spec['release'], 'https://github.com/FDOS/kernel/releases/tag/ke2046')
                self.assertEqual(set(spec['archives']), {'ke2046s.zip'})
                pin = spec['archives']['ke2046s.zip']
                self.assertEqual(pin['url'], 'https://github.com/FDOS/kernel/releases/download/ke2046/ke2046s.zip')
                self.assertRegex(pin['sha256'], r'^[0-9a-f]{64}$')
                self.assertIn('GPL', spec['license'])
                self.assertIn(spec['license_file'], spec['files'])
                self.assertTrue(spec['source_tree'].startswith('ke2046s.zip/SOURCE/ke2046'))
                for path in spec['files']:
                    self.assertIn(path.partition('/')[0], spec['archives'])
                build = spec['build']
                self.assertIn(build['toolchain'], toolchains)
                self.assertRegex(build['sha256'], r'^[0-9a-f]{64}$')
                texts = [(freedos.ROOT / patch).read_text() for patch in build['patches']]
                # Each patch says why it is carried, and the file it patches is pinned.
                for text in texts:
                    self.assertTrue(text.startswith('fes#'))
                    for target in re.findall(r'^\+\+\+ b/(\S+)', text, re.MULTILINE):
                        self.assertIn(f"{spec['source_tree']}/{target}", spec['files'])
                if texts:
                    self.assertTrue(any(spec['upstream_issue'] in text for text in texts))
                self.assertRegex(spec['upstream_issue'], r'^https://github\.com/FDOS/(kernel|share)/issues/\d+$')
        kernel_patches = [(freedos.ROOT / patch).read_text() for patch in packages['kernel']['build']['patches']]
        self.assertIn('kernel/int2f.asm', kernel_patches[0])
        self.assertIn(packages['kernel']['upstream_issue'], kernel_patches[0])
        # Open Watcom ignores SOURCE_DATE_EPOCH: __DATE__ would make each day's kernel.sys different.
        self.assertTrue(any('-#define KVS' in text and '__DATE__' not in text.split('+#define KVS')[1].splitlines()[0]
                            for text in kernel_patches))
        self.assertIn('boot_asm', packages['kernel'])
        self.assertIn('XUPX=', packages['kernel']['build']['command'])
        self.assertIn('UPXARGS=true', packages['share']['build']['command'])

    def test_lock_pins_each_toolchain_archive(self):
        for name, spec in freedos.lock()['toolchains'].items():
            with self.subTest(name=name):
                self.assertTrue(spec['version'])
                self.assertTrue(spec['license'])
                for archive in spec['archives']:
                    self.assertRegex(archive['sha256'], r'^[0-9a-f]{64}$')
                    # Upstream first, then the byte-identical mirror (fes#1777), named by SHA-256.
                    upstream, mirror = archive['urls']
                    self.assertTrue(upstream.startswith('https://'))
                    self.assertTrue(upstream.endswith(archive['name']))
                    self.assertTrue(mirror.startswith(
                        'https://github.com/DeanoC/fes-pc386-toolchains/releases/download/'))
                    self.assertTrue(mirror.rsplit('/', 1)[1].startswith(archive['sha256'] + '-'))

    def test_toolchain_fetch_falls_back_to_the_mirror(self):
        with tempfile.TemporaryDirectory() as directory:
            build = Path(directory)
            data = b'toolchain'
            archive = {'name': 't.tar.xz', 'sha256': freedos.hashlib.sha256(data).hexdigest(),
                       'urls': ['https://upstream.invalid/t.tar.xz', 'https://mirror.invalid/t.tar.xz']}
            good = mock.MagicMock()
            good.__enter__.return_value.read.return_value = data
            with mock.patch.object(freedos, 'BUILD', build), \
                    mock.patch.object(freedos.urllib.request, 'urlopen',
                                      side_effect=[OSError('unreachable'), good]) as urlopen:
                stored = freedos.fetch('t', archive, download=True)
                self.assertEqual(stored.read_bytes(), data)
                self.assertEqual([call.args[0] for call in urlopen.call_args_list], archive['urls'])
            bad = mock.MagicMock()
            bad.__enter__.return_value.read.return_value = b'other'
            with mock.patch.object(freedos, 'BUILD', build / 'fresh'), \
                    mock.patch.object(freedos.urllib.request, 'urlopen', return_value=bad):
                with self.assertRaises(freedos.ImageError):
                    freedos.fetch('t', archive, download=True)
                self.assertFalse(list((build / 'fresh' / 'archives').glob('*')))

    def test_build_package_keeps_only_the_pinned_output(self):
        with tempfile.TemporaryDirectory() as directory:
            tree = Path(directory) / 'tree'
            (tree / 'src.zip/SRC').mkdir(parents=True)
            (tree / 'src.zip/SRC/input.txt').write_text('made')
            spec = {'source_tree': 'src.zip/SRC',
                    'build': {'toolchain': 'none', 'patches': [], 'command': ['sh', '-c', 'cp input.txt out.bin'],
                              'output': 'out.bin', 'sha256': freedos.hashlib.sha256(b'made').hexdigest()}}
            with mock.patch.object(freedos, 'toolchain_environment', return_value={}), \
                    mock.patch.object(freedos.test386, 'nasm', return_value=Path('/usr/bin/nasm')), \
                    mock.patch.object(freedos, 'lock', return_value={'toolchains': {'none': {'version': 'none'}}}):
                freedos.build_package('test', spec, tree, download=False, jobs=1)
                self.assertEqual(freedos.built(tree, spec).read_bytes(), b'made')
                self.assertFalse((tree / 'build-tree').exists())
                other = Path(directory) / 'other'
                (other / 'src.zip/SRC').mkdir(parents=True)
                (other / 'src.zip/SRC/input.txt').write_text('drifted')
                with self.assertRaises(freedos.ImageError):
                    freedos.build_package('test', spec, other, download=False, jobs=1)
                self.assertFalse(freedos.built(other, spec).exists())

    def test_release_package_unpacks_only_the_locked_members(self):
        with tempfile.TemporaryDirectory() as directory:
            build = Path(directory)
            stored = build / 'source.zip'
            with zipfile.ZipFile(stored, 'w') as archive:
                archive.writestr('bin/kernel.sys', b'kernel')
                archive.writestr('bin/other.sys', b'other')
            digest = freedos.hashlib.sha256(stored.read_bytes()).hexdigest()
            (build / 'archives').mkdir()
            stored.rename(build / 'archives' / f'{digest}.zip')
            spec = {'license': 'GPL', 'archives': {'k.zip': {'url': 'https://example.invalid/k.zip', 'sha256': digest}},
                    'files': {'k.zip/bin/kernel.sys': freedos.hashlib.sha256(b'kernel').hexdigest()}}
            with mock.patch.object(freedos, 'BUILD', build):
                tree = freedos.package('kernel', spec, download=False)
                self.assertEqual((tree / 'k.zip/bin/kernel.sys').read_bytes(), b'kernel')
                self.assertFalse((tree / 'k.zip/bin/other.sys').exists())
                spec['files']['k.zip/bin/kernel.sys'] = '0' * 64
                with self.assertRaises(freedos.ImageError):
                    freedos.package('kernel', spec, download=False)

    def test_release_package_never_caches_an_archive_that_misses_the_lock(self):
        with tempfile.TemporaryDirectory() as directory:
            build = Path(directory)
            digest = freedos.hashlib.sha256(b'good').hexdigest()
            spec = {'license': 'GPL', 'archives': {'k.zip': {'url': 'https://example.invalid/k.zip', 'sha256': digest}},
                    'files': {}}
            stored = build / 'archives' / f'{digest}.zip'
            response = mock.MagicMock()
            response.__enter__.return_value.read.return_value = b'bad'
            with mock.patch.object(freedos, 'BUILD', build), \
                    mock.patch.object(freedos.urllib.request, 'urlopen', return_value=response):
                with self.assertRaises(freedos.ImageError):
                    freedos.package('kernel', spec, download=True)
                self.assertFalse(stored.exists())
                stored.write_bytes(b'bad')
                with self.assertRaises(freedos.ImageError):
                    freedos.package('kernel', spec, download=False)
                self.assertFalse(stored.exists())

    def test_profile_binary_files_are_pinned_in_the_lock(self):
        lock = freedos.lock()['packages']
        for profile, spec in freedos.PROFILES.items():
            for filename, source in spec['bin'].items():
                with self.subTest(profile=profile, filename=filename):
                    if isinstance(source, Path):
                        self.assertIn(filename, (source.stem.upper() + '.COM', source.stem.upper() + '.SYS'))
                        self.assertTrue(source.is_file())
                        continue
                    package_name, package_path = source
                    self.assertIn(package_name, spec['packages'])
                    if 'build' in lock[package_name]:
                        self.assertEqual(package_path,
                                         'build-output/' + Path(lock[package_name]['build']['output']).name)
                        continue
                    self.assertIn(package_path, lock[package_name]['files'])

    def test_games_autoexec_sets_the_mouse_default_handler_after_cutemouse(self):
        # Ultima VII keeps a swapped-out event handler only if it is not 0:0 (fes#1485).
        lines = freedos.PROFILES['games']['autoexec'].split('\r\n')
        self.assertEqual(lines.index('MOUSEDEF'), lines.index('LH CTMOUSE') + 1)
        self.assertEqual(freedos.PROFILES['games']['bin']['MOUSEDEF.COM'], freedos.MOUSEDEF)

    def test_volume_has_dos_format_fat16_clusters(self):
        # 2 KiB, as DOS FORMAT picks from 16 to 128 MiB; still FAT16 at this size.
        self.assertEqual(freedos.CLUSTER_SECTORS * 512, 2048)
        clusters = freedos.PARTITION_SECTORS // freedos.CLUSTER_SECTORS
        self.assertGreater(clusters, 4084)
        self.assertLess(clusters, 65525)

    def test_geometry_and_partition_addresses(self):
        self.assertEqual(freedos.TOTAL_SECTORS, 65 * 16 * 63)
        self.assertEqual(freedos.chs(freedos.PARTITION_START), bytes((1, 1, 0)))
        # The last sector: cylinder 64, head 15, sector 63.
        self.assertEqual(freedos.chs(freedos.TOTAL_SECTORS - 1), bytes((15, 63, 64)))

    def test_cached_image_is_used_only_when_its_inputs_match(self):
        with tempfile.TemporaryDirectory() as directory:
            image = Path(directory) / 'freedos.img'
            image.write_bytes(b'disk')
            record = {'sha256': freedos.hashlib.sha256(b'disk').hexdigest(), 'inputs': freedos.inputs_key()}
            image.with_suffix('.json').write_text(json.dumps(record))
            with mock.patch.dict(freedos.PROFILES['boot'], {'image': image}), \
                    mock.patch.object(freedos, 'build', return_value='rebuilt') as build:
                self.assertEqual(freedos.image(), image)
                image.with_suffix('.json').write_text(json.dumps({**record, 'inputs': 'old'}))
                self.assertEqual(freedos.image(), 'rebuilt')
                image.with_suffix('.json').write_text(json.dumps(record))
                image.write_bytes(b'changed')
                self.assertEqual(freedos.image(), 'rebuilt')
                image.with_suffix('.json').write_text('{')
                self.assertEqual(freedos.image(), 'rebuilt')
                self.assertEqual(build.call_count, 3)

    def test_games_image_identity_tracks_its_local_com_program(self):
        with tempfile.TemporaryDirectory(dir=freedos.ROOT) as directory:
            root = Path(directory)
            source = root / 'fesenv.asm'
            source.write_bytes(b'first version')
            image = root / 'freedos-games.img'
            image.write_bytes(b'disk')
            bin_files = {**freedos.PROFILES['games']['bin'], 'FESENV.COM': source}
            with mock.patch.dict(freedos.PROFILES['games'], {'image': image, 'bin': bin_files}):
                boot_inputs = freedos.inputs_key('boot')
                record = {'sha256': hashlib.sha256(b'disk').hexdigest(),
                          'inputs': freedos.inputs_key('games')}
                image.with_suffix('.json').write_text(json.dumps(record))
                self.assertTrue(freedos.image_is_current('games'))
                source.write_bytes(b'changed version')
                self.assertNotEqual(record['inputs'], freedos.inputs_key('games'))
                self.assertFalse(freedos.image_is_current('games'))
                self.assertEqual(boot_inputs, freedos.inputs_key('boot'))

    def test_profiles_use_separate_work_directories(self):
        self.assertEqual(freedos.work_directory('boot'), freedos.BUILD / 'work-boot')
        self.assertEqual(freedos.work_directory('games'), freedos.BUILD / 'work-games')
        self.assertNotEqual(freedos.work_directory('boot'), freedos.work_directory('games'))

    def test_mbr_code_is_read_from_the_fdisk_array(self):
        with tempfile.TemporaryDirectory() as directory:
            source = Path(directory) / 'bootnorm.c'
            values = [0xfa] + [0] * 509 + [85, 170]
            source.write_text('const unsigned char bootnormal_code[512] = {\n' +
                              ',\n'.join(str(v) for v in values) + '\n};\n')
            self.assertEqual(freedos.mbr_code(source), bytes([0xfa] + [0] * 445))
            source.write_text('const unsigned char bootnormal_code[512] = {1, 2};')
            with self.assertRaises(freedos.ImageError):
                freedos.mbr_code(source)


class AudioImportTest(unittest.TestCase):
    def test_vendored_files_match_their_manifests(self):
        for name, license_name in (('opl2_fpga', 'LGPL-3.0-or-later'),
                                   ('nuked-opl3', 'LGPL-2.1-or-later')):
            tree = sim.CORE / 'vendor' / name
            manifest = json.loads((tree / 'source.json').read_text())
            self.assertEqual(manifest['license'], license_name)
            self.assertRegex(manifest['commit'], r'^[0-9a-f]{40}$')
            listed = {item['path'] for item in manifest['files']}
            self.assertEqual(listed, {path.name for path in tree.iterdir()} - {'source.json', 'README.md', '.gitignore'},
                             name)
            for item in manifest['files']:
                digest = hashlib.sha256((tree / item['path']).read_bytes()).hexdigest()
                self.assertEqual(digest, item['sha256'], f'{name}/{item["path"]}')

    def test_every_changed_import_file_says_why(self):
        manifest = json.loads((sim.OPL2_VENDOR / 'source.json').read_text())
        changed = {item['path'] for item in manifest['files'] if 'upstream_sha256' in item}
        described = {change.split(':')[0] for change in manifest['local_changes']}
        self.assertEqual(changed, described)

    def test_every_import_file_is_built(self):
        built = {path.name for path in sim.OPL2_RTL if path.parent == sim.OPL2_VENDOR}
        self.assertEqual(built, {path.name for path in sim.OPL2_VENDOR.glob('*.sv')})

    def test_tone(self):
        square = [8000 if (n // 24) % 2 else -8000 for n in range(4800)]
        section = sim.tone(square)
        self.assertAlmostEqual(section['hz'], 1000.0, delta=1)
        self.assertEqual(section['peak'], 8000)
        self.assertEqual(sim.tone([0] * 100)['hz'], 0.0)

BOOT_OUTPUT = """POST 00 11397
DEBUG 402 BIOS BUILD DATE: 10/26/26
PROMPT 240000013
IO isa8 1 74 71477
IO isa8 2 146 249
IO isa16 2 38 144384
IO vga-out 2 7 2697
IO vga-in 1 6 120
IO vga-in 1 31 4
INTA 146 52
SNAP text 720 400 frames/text.ppm
PRESENT text frames/text-720p.ppm 0
VGA scanout_underflows 0
SCREEN 24 |C:\\>dir                                                                         |
MARK 1200 speaker
OPL2 samples=144000 exact=144000 nonzero=5000 writes=120
AUDIO samples=139200
SB resets=1 commands=12 dma=6000 irqs=6
END prompt steps=69772120 cycles=290000013 seconds=2.900
"""

RTL_BOOT_OUTPUT = """PROMPT 100
RTL retired=42 oracle_steps=0 protected_steps=0 parked_clocks=0 tf_retired=0 vga_loads=0 replays=0 port0_reads=0 port0_writes=0 smc_stores=0 smc_addresses=0 smc_executed=0
END prompt steps=42 cycles=100 seconds=0.001
"""


class StoreFailuresTest(unittest.TestCase):
    def test_store_checks_fail_on_stale_code_and_wrong_pages(self):
        report = sim.parse_boot(RTL_BOOT_OUTPUT)
        self.assertEqual(sim.store_failures(report), [])
        text = RTL_BOOT_OUTPUT.replace('smc_executed=0', 'smc_executed=0 store_page_mismatches=2')
        text = 'SMC page 5 f000:00000fb8 00000ff8 000f0ff8\n' + text
        failures = sim.store_failures(sim.parse_boot(text))
        self.assertEqual(len(failures), 1)
        self.assertTrue(failures[0].startswith('2 RTL store bytes reported a physical page'))
        self.assertIn("'address': '000f0ff8'", failures[0])
        failures = sim.store_failures(sim.parse_boot(RTL_BOOT_OUTPUT.replace('smc_executed=0', 'smc_executed=1')))
        self.assertEqual(len(failures), 1)
        self.assertTrue(failures[0].startswith('the RTL ran 1 instructions'))


class A20TestTest(unittest.TestCase):
    def test_suite_checks_are_the_programs_names(self):
        source = (sim.CORE / 'sim/a20_test.asm').read_text()
        names = {line.split("'")[1].rstrip('$') for line in source.splitlines() if line.startswith('name_')}
        suite = {name for checks in sim.A20_CHECKS.values() for name in checks}
        # Mode X, for MS-DOS on a kit, adds its own.
        self.assertEqual(names - suite, {'dos-start', 'dos-locks-0', 'dos-release'})
        self.assertLessEqual(suite, names)

    @staticmethod
    def suite(oracle_steps, restored=None, seen=None):
        def run_machine(testbench, name, arguments, images):
            profile = name.rsplit('/', 1)[1]
            if seen is not None:
                seen[profile] = arguments
            shutdown = sim.A20_LAUNCH_SHUTDOWN if restored is None else restored.get(profile, sim.A20_LAUNCH_SHUTDOWN)
            return {'debug': [{'port': '0e9', 'text': f'A20 {check} ok'} for check in sim.A20_CHECKS[profile]],
                    'failures': [], 'cpu_resets': int(profile == 'boot'),
                    'screen': ['Fast A20 method used'], 'cmos_shutdown': shutdown,
                    'rtl': {'counters': {'retired': 1000, 'oracle_steps': oracle_steps.get(profile, 0),
                                         'protected_steps': 0}, 'stops': [], 'gaps': []}}
        args = mock.Mock(cpu='rtl', download=False, jobs=1, limit_seconds=10)
        with mock.patch.object(sim.firmware, 'images', return_value={}), \
                mock.patch.object(sim, 'machine_testbench'), \
                mock.patch.object(sim, 'fixture_with', return_value=Path('a20.img')), \
                mock.patch.object(sim.freedos, 'image'), mock.patch.object(sim, 'run_machine', run_machine), \
                mock.patch('builtins.print'):
            return sim.run_a20(args, [])['failures']

    def test_rtl_runs_fail_on_oracle_steps(self):
        self.assertEqual(self.suite({}), [])
        failures = self.suite({'games': 12})
        self.assertEqual(len(failures), 1)
        self.assertTrue(failures[0].startswith('games: RTL oracle_steps=12'))

    def test_every_launch_restores_the_dos4gw_shutdown_status(self):
        # #2353: a record saved at a Stop under DOS/4GW holds CMOS 0Fh = 09h.
        self.assertEqual(sim.A20_LAUNCH_SHUTDOWN, 0x09)
        seen = {}
        self.assertEqual(self.suite({}, seen=seen), [])
        for profile, arguments in seen.items():
            at = arguments.index('--cmos-shutdown')
            self.assertEqual(int(arguments[at + 1], 0), 0x09, profile)
        failures = self.suite({}, restored={'boot': None})
        self.assertEqual(failures, ['boot: the launch did not restore CMOS 0Fh = 09h'])

    def test_the_restored_shutdown_status_is_read_from_machine_tb(self):
        self.assertEqual(sim.parse_boot('CMOS-SHUTDOWN 09\n')['cmos_shutdown'], 0x09)
        self.assertIsNone(sim.parse_boot('')['cmos_shutdown'])

    def test_himemx_method_is_read_from_its_banner(self):
        self.assertEqual(sim.HIMEMX_METHOD.search('Fast A20 method used').group(1), 'Fast')
        self.assertEqual(sim.HIMEMX_METHOD.search('Always on A20 method used').group(1), 'Always on')
        self.assertIsNone(sim.HIMEMX_METHOD.search('Interface : XMS 3.00 80386 4G'))


class EmsTestTest(unittest.TestCase):
    def test_suite_checks_are_the_programs_names(self):
        source = (sim.CORE / 'sim/ems_test.asm').read_text()
        names = [line.split("'")[1] for line in source.splitlines() if line.startswith('n_')]
        self.assertEqual(names, list(sim.EMS_CHECKS))

    def run_suite(self, lines, ems=None, cpu='oracle'):
        captured = {}

        def run_machine(testbench, name, arguments, images):
            captured['arguments'] = arguments
            return {'debug': [{'port': '0e9', 'text': line} for line in lines], 'failures': [],
                    'ems': ems if ems is not None else {'pages': 128, 'reads': 10, 'writes': 10},
                    'rtl': {'counters': {'retired': 1000, 'oracle_steps': 0, 'protected_steps': 0},
                            'stops': [], 'gaps': []}}
        args = mock.Mock(cpu=cpu, download=False, jobs=1, limit_seconds=12)
        with mock.patch.object(sim.firmware, 'images', return_value={}), \
                mock.patch.object(sim, 'machine_testbench'), mock.patch.object(sim, 'fixture_with'), \
                mock.patch.object(sim.freedos, 'image'), mock.patch.object(sim, 'run_machine', run_machine), \
                mock.patch('builtins.print'):
            return sim.run_ems(args, [])['failures'], captured['arguments']

    def test_a_clean_run_passes_on_entry_3(self):
        lines = [f'EMS {name} ok' for name in sim.EMS_CHECKS[:-3]] + ['FESEMS: function 5500'] + \
                [f'EMS {name} ok' for name in sim.EMS_CHECKS[-3:]]
        failures, arguments = self.run_suite(lines)
        self.assertEqual(failures, [])
        self.assertIn(f'{sim.BOOT_MENU_KEY_SECONDS}:3', arguments)

    def test_failures_idle_boards_and_other_unsupported_functions_fail(self):
        lines = [f'EMS {name} ok' for name in sim.EMS_CHECKS] + ['FESEMS: function 5500']
        lines[3] = 'EMS allocate FAIL step 01'
        self.assertIn('EMS allocate FAIL step 01', self.run_suite(lines)[0])
        good = [f'EMS {name} ok' for name in sim.EMS_CHECKS] + ['FESEMS: function 5500']
        self.assertTrue(self.run_suite(good + ['FESEMS: function 5600'])[0])
        self.assertTrue(self.run_suite(good, ems={'pages': 128, 'reads': 0, 'writes': 10})[0])


class C2xxTestTest(unittest.TestCase):
    def test_suite_checks_and_keys_are_the_programs(self):
        source = (sim.CORE / 'sim/c2xx_test.asm').read_text()
        names = [line.split("'")[1].rstrip('$') for line in source.splitlines() if line.startswith('name_')]
        self.assertEqual(names, list(sim.C2XX_CHECKS))
        self.assertIn(f"typed_keys:    db '{sim.C2XX_KEYS}'", source)
        self.assertTrue(sim.C2XX_KEYS.endswith('q'))

    def test_typing_runs_before_any_flush_and_fixed_checks_follow_q(self):
        source = (sim.CORE / 'sim/c2xx_test.asm').read_text()
        program = source[source.index('start:'):source.index('done:')]
        pre_typing, rest = program.split('typing:', 1)
        typing, fixed_checks = rest.split('stale_key:', 1)
        self.assertNotIn('call flush_keys', pre_typing)
        self.assertIn('call wait_typing_tail', typing)
        self.assertLess(typing.index('call wait_typing_tail'), typing.index('jmp stale_key'))
        self.assertIn('name_stale_key', fixed_checks)

    @staticmethod
    def suite(lines, cpu='oracle', oracle_steps=0):
        commands = []
        def run_machine(testbench, name, arguments, images):
            commands.append(arguments)
            return {'debug': [{'port': '0e9', 'text': line} for line in lines], 'failures': [],
                    'rtl': {'counters': {'retired': 1000, 'oracle_steps': oracle_steps, 'protected_steps': 0},
                            'stops': [], 'gaps': []}}
        args = mock.Mock(cpu=cpu, download=False, jobs=1, limit_seconds=10)
        with mock.patch.object(sim.firmware, 'images', return_value={}), \
                mock.patch.object(sim, 'machine_testbench'), mock.patch.object(sim, 'fixture_with'), \
                mock.patch.object(sim, 'run_machine', run_machine), mock.patch('builtins.print'):
            return sim.run_c2xx(args, [])['failures'], commands[0]

    def test_keys_are_typed_after_the_command_with_8_ms_holds(self):
        _, command = self.suite([])
        self.assertEqual(command[command.index('--type') + 1], 'c2test|' + sim.C2XX_KEYS)
        self.assertEqual(command[command.index('--key-gap') + 1], '0.008')

    def test_every_check_must_print_ok(self):
        passing = [f'C2 {name} ok' for name in sim.C2XX_CHECKS]
        self.assertEqual(self.suite(passing)[0], [])
        self.assertEqual(self.suite(passing[:2] + ['C2 stale-aux FAIL'] + passing[3:])[0],
                         ['C2 stale-aux FAIL'])

    def test_a_reset_that_never_returns_fails(self):
        failures, _ = self.suite([])
        self.assertEqual(len(failures), 1)
        self.assertIn('C2TEST.COM ran []', failures[0])

    def test_rtl_runs_fail_on_oracle_steps(self):
        passing = [f'C2 {name} ok' for name in sim.C2XX_CHECKS]
        self.assertEqual(self.suite(passing, 'rtl')[0], [])
        failures, _ = self.suite(passing, 'rtl', oracle_steps=2)
        self.assertEqual(len(failures), 1)
        self.assertTrue(failures[0].startswith('RTL oracle_steps=2'))

class WaitTestTest(unittest.TestCase):
    def test_default_limit_keeps_the_wait_suite_at_eight_seconds(self):
        self.assertEqual(sim.default_limit_seconds('wait'), 8)
        self.assertEqual(sim.default_limit_seconds('c2xx'), 10)

    def test_suite_checks_are_the_programs_names(self):
        source = (sim.CORE / 'sim/wait_test.asm').read_text()
        names = [line.split("'")[1].rstrip('$') for line in source.splitlines() if line.startswith('name_')]
        self.assertEqual(names, list(sim.WAIT_CHECKS))

    @staticmethod
    def suite(lines, cpu='oracle', oracle_steps=0):
        def run_machine(testbench, name, arguments, images):
            return {'debug': [{'port': '0e9', 'text': line} for line in lines], 'failures': [],
                    'rtl': {'counters': {'retired': 1000, 'oracle_steps': oracle_steps, 'protected_steps': 0},
                            'stops': [], 'gaps': []}}
        args = mock.Mock(cpu=cpu, download=False, jobs=1, limit_seconds=8)
        with mock.patch.object(sim.firmware, 'images', return_value={}), \
                mock.patch.object(sim, 'machine_testbench'), mock.patch.object(sim, 'fixture_with'), \
                mock.patch.object(sim, 'run_machine', run_machine), mock.patch('builtins.print'):
            return sim.run_wait(args, [])['failures']

    def test_every_check_must_print_ok(self):
        passing = [f'WAIT {name} 1us ok' for name in sim.WAIT_CHECKS]
        self.assertEqual(self.suite(passing), [])
        self.assertEqual(self.suite(passing[:2] + ['WAIT 100us 900us FAIL'] + passing[3:]),
                         ['WAIT 100us 900us FAIL'])

    def test_a_wait_that_never_returns_fails(self):
        failures = self.suite(['WAIT zero 4us ok'])
        self.assertEqual(len(failures), 1)
        self.assertIn("WAITTEST.COM ran ['zero']", failures[0])

    def test_rtl_runs_fail_on_oracle_steps(self):
        passing = [f'WAIT {name} 1us ok' for name in sim.WAIT_CHECKS]
        self.assertEqual(self.suite(passing, 'rtl'), [])
        failures = self.suite(passing, 'rtl', oracle_steps=3)
        self.assertEqual(len(failures), 1)
        self.assertTrue(failures[0].startswith('RTL oracle_steps=3'))


class ScrollTestTest(unittest.TestCase):
    def test_suite_checks_are_the_programs_names(self):
        source = (sim.CORE / 'sim/scroll_test.asm').read_text()
        names = [line.split("'")[1].rstrip('$') for line in source.splitlines() if line.startswith('name_')]
        self.assertEqual(names, list(sim.SCROLL_CHECKS))

    @staticmethod
    def suite(lines, cpu='oracle', oracle_steps=0):
        def run_machine(testbench, name, arguments, images):
            return {'debug': [{'port': '0e9', 'text': line} for line in lines], 'failures': [],
                    'rtl': {'counters': {'retired': 1000, 'oracle_steps': oracle_steps, 'protected_steps': 0},
                            'stops': [], 'gaps': []}}
        args = mock.Mock(cpu=cpu, download=False, jobs=1, limit_seconds=8)
        with mock.patch.object(sim.firmware, 'images', return_value={}), \
                mock.patch.object(sim.firmware, 'write_rom_hex', return_value=Path(__file__)), \
                mock.patch.object(sim, 'machine_testbench'), mock.patch.object(sim, 'fixture_with'), \
                mock.patch.object(sim, 'run_machine', run_machine), mock.patch('builtins.print'):
            return sim.run_scroll(args, [])['failures']

    def test_the_suite_confirms_the_pinned_rom_hex(self):
        # #1984 S1: CI's pc386 smoke tier runs this suite, so every runner
        # writes the ROM hex through the recipe's pin check and prints it.
        images = {'bios': Path('bios.bin'), 'vgabios': Path('vgabios.bin')}
        args = mock.Mock(cpu='oracle', download=True, jobs=1, limit_seconds=8)
        run = {'debug': [], 'failures': []}
        with mock.patch.object(sim.firmware, 'images', return_value=images), \
                mock.patch.object(sim.firmware, 'write_rom_hex', return_value=Path(__file__)) as write, \
                mock.patch.object(sim, 'machine_testbench'), mock.patch.object(sim, 'fixture_with'), \
                mock.patch.object(sim, 'run_machine', return_value=run), mock.patch('builtins.print') as printed:
            sim.run_scroll(args, [])
        write.assert_called_once_with(images)
        digest = hashlib.sha256(Path(__file__).read_bytes()).hexdigest()
        self.assertIn(mock.call(f'ROM hex {Path(__file__).name} {digest} matches firmware.lock', flush=True),
                      printed.call_args_list)

    PASSING = ['SCR modeset 27/27 ok', 'SCR mode13 2/2 ok', 'SCR mode12 2/2 ok', 'SCR mode04 2/2 ok', 'SCR DONE ok']

    def test_every_check_must_print_ok(self):
        self.assertEqual(self.suite(self.PASSING), [])
        self.assertEqual(self.suite(['SCR modeset 24/27 FAIL'] + self.PASSING[1:4] + ['SCR DONE FAIL']),
                         ['SCR modeset 24/27 FAIL', 'SCR DONE FAIL'])
        self.assertEqual(self.suite(self.PASSING[:1] + ['SCR mode13 1/2 FAIL'] + self.PASSING[2:4] + ['SCR DONE FAIL']),
                         ['SCR mode13 1/2 FAIL', 'SCR DONE FAIL'])

    def test_a_scroll_that_never_returns_fails(self):
        failures = self.suite([])
        self.assertEqual(failures, ["SCROLLT.COM ran [], expected ['modeset', 'mode13', 'mode12', 'mode04', 'DONE']"])

    def test_rtl_runs_fail_on_oracle_steps(self):
        self.assertEqual(self.suite(self.PASSING, 'rtl'), [])
        failures = self.suite(self.PASSING, 'rtl', oracle_steps=3)
        self.assertEqual(len(failures), 1)
        self.assertTrue(failures[0].startswith('RTL oracle_steps=3'))


class SpeakerTestTest(unittest.TestCase):
    def test_suite_checks_are_the_programs_names(self):
        source = (sim.CORE / 'sim/speaker_test.asm').read_text()
        names = [line.split("'")[1].rstrip('$') for line in source.splitlines() if line.startswith('name_')]
        self.assertEqual(names, list(sim.SPEAKER_CHECKS))

    @staticmethod
    def suite(lines, cpu='oracle', oracle_steps=0):
        def run_machine(testbench, name, arguments, images):
            return {'debug': [{'port': '0e9', 'text': line} for line in lines], 'failures': [],
                    'rtl': {'counters': {'retired': 1000, 'oracle_steps': oracle_steps, 'protected_steps': 0},
                            'stops': [], 'gaps': []}}
        args = mock.Mock(cpu=cpu, download=False, jobs=1, limit_seconds=8)
        with mock.patch.object(sim.firmware, 'images', return_value={}), \
                mock.patch.object(sim, 'machine_testbench'), mock.patch.object(sim, 'fixture_with'), \
                mock.patch.object(sim, 'run_machine', run_machine), mock.patch('builtins.print'):
            return sim.run_speaker(args, [])['failures']

    PASSING = ['SPK post 36h ok', 'SPK rise 64/64 ok', 'SPK carrier 19886Hz ok', 'SPK DONE ok']

    def test_every_check_must_print_ok(self):
        self.assertEqual(self.suite(self.PASSING), [])
        self.assertEqual(self.suite(['SPK post 20h FAIL', 'SPK rise 0/64 FAIL', 'SPK carrier 0Hz FAIL',
                                     'SPK DONE FAIL']),
                         ['SPK post 20h FAIL', 'SPK rise 0/64 FAIL', 'SPK carrier 0Hz FAIL', 'SPK DONE FAIL'])

    def test_a_run_that_stops_early_fails(self):
        failures = self.suite(self.PASSING[:1])
        self.assertEqual(len(failures), 1)
        self.assertIn("SPKTEST.COM ran ['post']", failures[0])

    def test_rtl_runs_fail_on_oracle_steps(self):
        self.assertEqual(self.suite(self.PASSING, 'rtl'), [])
        failures = self.suite(self.PASSING, 'rtl', oracle_steps=3)
        self.assertEqual(len(failures), 1)
        self.assertTrue(failures[0].startswith('RTL oracle_steps=3'))


class X87TestTest(unittest.TestCase):
    def test_suite_checks_are_the_programs_names(self):
        source = (sim.CORE / 'sim/x87_test.asm').read_text()
        names = [line.split("'")[1].rstrip('$') for line in source.splitlines() if line.startswith('name_')]
        self.assertEqual(names, list(sim.X87_CHECKS))

    @staticmethod
    def suite(lines):
        def run_machine(testbench, name, arguments, images):
            assert arguments[arguments.index('--cpu') + 1] == 'oracle'
            assert arguments[arguments.index('--x87') + 1] == '1'
            return {'debug': [{'port': '0e9', 'text': line} for line in lines], 'failures': []}
        args = mock.Mock(cpu='oracle', download=False, jobs=1, limit_seconds=8)
        with mock.patch.object(sim.firmware, 'images', return_value={}), \
                mock.patch.object(sim, 'machine_testbench'), mock.patch.object(sim, 'fixture_with'), \
                mock.patch.object(sim, 'run_machine', run_machine), mock.patch('builtins.print'):
            return sim.run_x87(args, [])['failures']

    PASSING = ['X87 equip 0002h ok', 'X87 bios 1 calls ok', 'X87 bios-sw 0084h ok', 'X87 raw 1 calls ok', 'X87 raw-ip 0150h ok',
               'X87 raw-sw 0084h ok', 'X87 held 01A0h ok', 'X87 f1-cw 037Eh ok', 'X87 f1-sw 8081h ok', 'X87 DONE ok']

    def test_every_check_must_print_ok(self):
        self.assertEqual(self.suite(self.PASSING), [])
        failing = self.PASSING[:6] + ['X87 held 0000h FAIL'] + self.PASSING[7:9] + ['X87 DONE FAIL']
        self.assertEqual(self.suite(failing), ['X87 held 0000h FAIL', 'X87 DONE FAIL'])

    def test_a_run_that_stops_early_fails(self):
        failures = self.suite(self.PASSING[:2])
        self.assertEqual(len(failures), 1)
        self.assertIn("X87TEST.COM ran ['equip', 'bios']", failures[0])


class BootReportTest(unittest.TestCase):
    def test_games_mem_requires_serpent_isle_and_frontier_memory(self):
        old_mem = ['Largest executable program size       573K (586,416 bytes)']
        low_kernel_before = ['Largest executable program size       575K (588,544 bytes)']
        enough_mem = ['Largest executable program size       580K (594,256 bytes)']
        self.assertEqual(len(sim.games_memory_failures([])), 1)
        self.assertEqual(len(sim.games_memory_failures(old_mem)), 2)
        self.assertEqual(len(sim.games_memory_failures(low_kernel_before)), 1)
        self.assertEqual(sim.games_memory_failures(enough_mem), [])

    def test_boot_suite_output_names_cover_image_cpu_and_preset(self):
        cases = (
            ('boot', 'oracle', 0, 0, 0, 'boot'),
            ('games', 'oracle', 0, 0, 0, 'boot-games'),
            ('boot', 'rtl', 0, 0, 0, 'boot-rtl'),
            ('games', 'rtl', 0, 0, 0, 'boot-games-rtl'),
            ('boot', 'rtl', 1, 0, 0, 'boot-rtl-preset1'),
            ('games', 'rtl', 3, 0, 0, 'boot-games-rtl-preset3'),
            ('boot', 'rtl', 1, 60, 0, 'boot-rtl-preset1-frequency60'),
            ('boot', 'rtl', 1, 0, 1, 'boot-rtl-preset1-turbo'),
            ('boot', 'rtl', 1, 60, 1, 'boot-rtl-preset1-frequency60-turbo'),
        )
        for image, cpu, preset, frequency, turbo, expected in cases:
            with self.subTest(image=image, cpu=cpu, preset=preset, frequency=frequency, turbo=turbo):
                args = mock.Mock(image=image, cpu=cpu, preset=preset, frequency=frequency, turbo=turbo)
                self.assertEqual(sim.boot_suite(args), expected)

    def test_governor_report_suffix_distinguishes_frequency_and_turbo(self):
        cases = (
            (1, 0, 0, '-preset1'),
            (1, 60, 0, '-preset1-frequency60'),
            (1, 0, 1, '-preset1-turbo'),
            (1, 60, 1, '-preset1-frequency60-turbo'),
        )
        for preset, frequency, turbo, expected in cases:
            with self.subTest(preset=preset, frequency=frequency, turbo=turbo):
                args = mock.Mock(preset=preset, frequency=frequency, turbo=turbo)
                self.assertEqual(sim.suffix(args), expected)

    def test_non_boot_suites_reject_a_games_image(self):
        for suite in ('sound', 'game', 'vga', 'system', 'all'):
            with self.subTest(suite=suite), \
                    mock.patch.object(sim.sys, 'argv', ['sim_fes_pc386.py', '--suite', suite, '--image', 'games']), \
                    mock.patch('sys.stderr', new_callable=io.StringIO) as stderr:
                with self.assertRaises(SystemExit) as error:
                    sim.main()
                self.assertEqual(error.exception.code, 2)
                self.assertIn('--image is supported by the boot suite only', stderr.getvalue())

    def test_parse(self):
        report = sim.parse_boot(BOOT_OUTPUT)
        self.assertEqual(report['post'], [{'code': '00', 'cycle': 11397}])
        self.assertEqual(report['debug'], [{'port': '402', 'text': 'BIOS BUILD DATE: 10/26/26'}])
        self.assertEqual(report['io']['isa8 1'], {'74': 71477})
        self.assertEqual(report['inta'], {'146': 52})
        self.assertEqual(report['prompt_cycle'], 240000013)
        self.assertTrue(report['screen'][0].startswith('C:\\>dir'))
        self.assertEqual(report['end']['reason'], 'prompt')
        self.assertEqual(report['end']['seconds'], 2.9)
        self.assertEqual(report['snaps']['text'], {'width': 720, 'height': 400, 'file': 'frames/text.ppm'})
        self.assertEqual(report['present']['text'], {'file': 'frames/text-720p.ppm', 'mismatches': 0})
        self.assertEqual(report['vga'], {'scanout_underflows': 0})
        self.assertEqual(report['marks'], {'speaker': 1200})
        self.assertEqual(report['opl2'], {'samples': 144000, 'exact': 144000, 'nonzero': 5000, 'writes': 120})
        self.assertEqual(report['audio_samples'], 139200)
        self.assertEqual(report['sb'], {'resets': 1, 'commands': 12, 'dma': 6000, 'irqs': 6})

    def test_timing_classes(self):
        self.assertEqual(sim.timing_failures(sim.parse_boot(BOOT_OUTPUT)), [])
        slow = sim.parse_boot(BOOT_OUTPUT.replace('IO isa8 1 74 71477', 'IO isa8 1 74 71476\nIO isa8 1 75 1'))
        self.assertEqual(len(sim.timing_failures(slow)), 1)
        inta = sim.parse_boot(BOOT_OUTPUT.replace('INTA 146 52', 'INTA 140 52'))
        self.assertEqual(len(sim.timing_failures(inta)), 1)
        unknown = sim.parse_boot(BOOT_OUTPUT + 'IO isa16 1 99 1\n')
        self.assertEqual(len(sim.timing_failures(unknown)), 1)
        # A VGA write posts at a fixed time; a read takes at least its minimum
        # and at most the bound.
        posted = sim.parse_boot(BOOT_OUTPUT.replace('IO vga-out 2 7 2697', 'IO vga-out 2 8 2697'))
        self.assertEqual(len(sim.timing_failures(posted)), 1)
        early = sim.parse_boot(BOOT_OUTPUT.replace('IO vga-in 1 6 120', 'IO vga-in 1 5 120'))
        self.assertEqual(len(sim.timing_failures(early)), 1)
        late = sim.parse_boot(BOOT_OUTPUT + f'IO vga-in 1 {sim.VGA_READ_BOUND + 1} 1\n')
        self.assertEqual(len(sim.timing_failures(late)), 1)

    def test_rtl_boot_requires_the_rtl_to_reach_the_prompt_without_stops(self):
        passed = sim.parse_boot(RTL_BOOT_OUTPUT)
        self.assertEqual(sim.rtl_boot_failures(passed, 'rtl'), [])
        # The oracle boot keeps its existing acceptance rules.
        self.assertEqual(sim.rtl_boot_failures(passed, 'oracle'), [])

        cases = (
            (RTL_BOOT_OUTPUT.replace('retired=42', 'retired=0'), 'no instructions', None),
            (RTL_BOOT_OUTPUT.replace('oracle_steps=0', 'oracle_steps=1'), 'oracle_steps=1', None),
            (RTL_BOOT_OUTPUT.replace('protected_steps=0', 'protected_steps=1'), 'protected_steps=1', None),
            ('STOP stall 50 f000:00000000 00 00\n'
             'GAP stall 00 1 1 0 f000:00000000 50\n' + RTL_BOOT_OUTPUT, 'stall 00', 'unimplemented'),
            ('STOP unimplemented 50 f000:00000000 27 27\n'
             'GAP unimplemented 27 1 1 0 f000:00000000 50\n' + RTL_BOOT_OUTPUT,
             'unimplemented 27', 'stall 00'),
            (RTL_BOOT_OUTPUT.replace('PROMPT 100\n', '').replace('END prompt', 'END limit'), 'prompt', None),
            ('PROMPT 100\nEND prompt steps=42 cycles=100 seconds=0.001\n', 'counters', None),
        )
        for output, expected, wrong_classification in cases:
            with self.subTest(expected=expected):
                failures = sim.rtl_boot_failures(sim.parse_boot(output), 'rtl')
                self.assertTrue(any(expected in failure for failure in failures), failures)
                if wrong_classification:
                    self.assertFalse(any(wrong_classification in failure for failure in failures), failures)


@unittest.skipUnless(shutil.which(os.environ.get('CXX', 'c++')), 'requires a C++ compiler')
class DosPromptTest(unittest.TestCase):
    def test_game_prompt_recognition(self):
        with tempfile.TemporaryDirectory(prefix='pc386-dos-prompt-') as directory:
            binary = Path(directory) / 'dos-prompt-test'
            source = sim.CORE / 'sim/dos_prompt_tb.cpp'
            compiler = shutil.which(os.environ.get('CXX', 'c++'))
            result = subprocess.run([compiler, '-std=c++17', '-Wall', '-Wextra', '-Werror', str(source), '-o', str(binary)],
                                    capture_output=True, text=True)
            self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
            result = subprocess.run([str(binary)], capture_output=True, text=True)
            self.assertEqual(result.returncode, 0, result.stdout + result.stderr)


@unittest.skipUnless(shutil.which(os.environ.get('CXX', 'c++')), 'requires a C++ compiler')
class SmcStaleTrackerTest(unittest.TestCase):
    def test_fetch_timing_and_multiple_writer_attribution(self):
        with tempfile.TemporaryDirectory(prefix='pc386-smc-stale-') as directory:
            binary = Path(directory) / 'smc-stale-test'
            source = sim.COMMON / 'sim/i386/smc_stale_tb.cpp'
            compiler = shutil.which(os.environ.get('CXX', 'c++'))
            result = subprocess.run([compiler, '-std=c++17', '-Wall', '-Wextra', '-Werror', str(source), '-o', str(binary)],
                                    capture_output=True, text=True)
            self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
            result = subprocess.run([str(binary)], capture_output=True, text=True)
            self.assertEqual(result.returncode, 0, result.stdout + result.stderr)


@unittest.skipUnless(shutil.which(os.environ.get('CXX', 'c++')), 'requires a C++ compiler')
class DdrModelTest(unittest.TestCase):
    def test_refusals_and_holds(self):
        """Port 0's refused command holds all sixteen byte-enable lanes; a held
        port finishes a write burst with byte enables clear, hides read data
        and drops a refused command (#1372)."""
        with tempfile.TemporaryDirectory(prefix='pc386-ddr-model-') as directory:
            binary = Path(directory) / 'pc386-ddr-model-test'
            source = sim.COMMON / 'sim/i386/pc386_ddr_model_tb.cpp'
            compiler = shutil.which(os.environ.get('CXX', 'c++'))
            result = subprocess.run([compiler, '-std=c++17', '-Wall', '-Wextra', '-Werror', str(source), '-o', str(binary)],
                                    capture_output=True, text=True)
            self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
            result = subprocess.run([str(binary)], capture_output=True, text=True)
            self.assertEqual(result.returncode, 0, result.stdout + result.stderr)


@unittest.skipUnless(VERILATOR, 'requires Verilator')
class DeviceBenchTest(unittest.TestCase):
    def test_directed_device_checks(self):
        class Args:
            verilator = VERILATOR
            jobs = min(os.cpu_count() or 2, 16)
        # A private build directory: make sim-fes-pc386 may build the same
        # bench in build/ at the same time.
        with tempfile.TemporaryDirectory() as directory, mock.patch.object(sim, 'OUTPUT', Path(directory)):
            report = sim.run_devices(Args())
        self.assertEqual(report['failures'], [], '\n'.join(report['checks']))
        self.assertGreater(len(report['checks']), 50)

    def test_opl2_against_nuked_opl3(self):
        class Args:
            verilator = VERILATOR
            jobs = min(os.cpu_count() or 2, 16)
        with tempfile.TemporaryDirectory() as directory, mock.patch.object(sim, 'OUTPUT', Path(directory)), \
                mock.patch.object(sim, 'OPL2_SEEDS', (7,)), mock.patch.object(sim, 'OPL2_SAMPLES', 4000):
            report = sim.run_opl2(Args())
        self.assertEqual(report['failures'], [], '\n'.join(report['checks']))
        random = report['runs'][0]
        self.assertEqual(random['exact'], random['samples'])
        self.assertGreater(random['nonzero'], 3000)


@unittest.skipUnless(VERILATOR, 'requires Verilator')
class PresenterBenchTest(unittest.TestCase):
    """The presenter and the plane on port 2 against their models (minutes)."""
    class Args:
        verilator = VERILATOR
        jobs = min(os.cpu_count() or 2, 16)

    def bench(self, name, top, rtl, testbench):
        with tempfile.TemporaryDirectory() as directory, mock.patch.object(sim, 'OUTPUT', Path(directory)):
            report = sim.run_bench(self.Args(), name, top, rtl, testbench)
        self.assertEqual(report['failures'], [], '\n'.join(report['checks']))
        return report

    def test_presenter_matches_its_model(self):
        report = self.bench('presenter', 'pc386_presenter', sim.PRESENTER_RTL, sim.CORE / 'sim/presenter_tb.cpp')
        self.assertEqual(len(report['checks']), 10)

    def test_plane_reads_through_port_2(self):
        report = self.bench('plane', 'plane_top', sim.PLANE_RTL, sim.CORE / 'sim/plane_tb.cpp')
        self.assertEqual(len(report['checks']), 14)

    def test_ems_board_matches_its_reference(self):
        report = self.bench('ems', 'pc386_ems', sim.EMS_RTL, sim.CORE / 'sim/ems_tb.cpp')
        self.assertEqual(len(report['checks']), 14)


class Port2SynthesisHarnessTest(unittest.TestCase):
    def test_pair_forwards_the_auxiliary_burst_count(self):
        self.assertIn('input wire [7:0] aux_burstcount', synthesis.PAIR)
        self.assertIn('.aux_burstcount(aux_burstcount)', synthesis.PAIR)

    def test_pair_ties_off_the_ems_board(self):
        self.assertIn(".ems_read(1'b0), .ems_write(1'b0)", synthesis.PAIR)

    def test_pair_measures_the_floppy_client(self):
        self.assertIn('input wire [7:0] fdc_burstcount', synthesis.PAIR)
        self.assertIn('.fdc_readdatavalid(fdc_readdatavalid)', synthesis.PAIR)


class FdcReplayTest(unittest.TestCase):
    CASES = set(re.findall(r'list\.push_back\(\{"(\w+)"', (sim.CORE / 'sim/fdc_replay_tb.cpp').read_text()))

    def test_every_listed_divergence_is_a_replay_case(self):
        listed = sim.fdc_divergent_cases()
        self.assertTrue(listed)
        self.assertEqual(set(listed) - self.CASES, set())

    def test_every_divergence_names_its_deciding_case(self):
        entries = sim.tomllib.loads(sim.FDC_DIVERGENCES.read_text())['divergence']
        self.assertEqual(len({entry['id'] for entry in entries}), len(entries))
        for entry in entries:
            for field in ('title', 'reference', 'rtl', 'deciding', 'follow'):
                self.assertTrue(entry.get(field), f'{entry["id"]} has no {field}')
            self.assertIn(entry['follow'], ('rtl', 'both'))
            if 'checked' in entry:
                self.assertIn(entry['checked'], self.CASES)

    def test_parse_fails_on_checks_and_cases_the_replay_lacks(self):
        output = ('CASE read_track MATCH\nCASE fm_read DIFFER LISTED\n'
                  'CHECK FAIL timing: the first byte waits for spin-up\nSUMMARY matched=1 differed=1\n')
        report = sim.parse_fdc(output, ['fm_read', 'no_such_case'])
        self.assertEqual(report['cases'], {'read_track': 'MATCH', 'fm_read': 'DIFFER'})
        self.assertEqual(report['failures'], [
            'FAIL timing: the first byte waits for spin-up',
            'fdc_divergences.toml lists no_such_case, which the replay has no case for'])

    def test_a_replay_that_runs_nothing_fails(self):
        self.assertEqual(sim.parse_fdc('SUMMARY matched=0\n', [])['failures'], ['the floppy replay ran no case'])

    def test_fdc_is_in_every_rtl_list_the_seal_uses(self):
        fdc = sim.CORE / 'rtl/pc386_fdc.sv'
        self.assertIn(fdc, sim.AT_RTL)
        self.assertIn(fdc, sim.SYSTEM_RTL)
        self.assertIn('cores/fes-pc386/rtl/pc386_fdc.sv', producer.MACHINE_SOURCES)

    def test_the_floppy_verify_bench_uses_the_headers_window(self):
        # floppy_verify_tb.cpp hard-codes the window base and the floppy
        # offsets; they must stay the generated headers' values.
        generated = sim.COMMON / 'generated'
        application = (generated / 'fes_application.vh').read_text()
        computer = (generated / 'fes_computer.vh').read_text()
        bench = (sim.CORE / 'sim/floppy_verify_tb.cpp').read_text()
        self.assertIn("`define FES_APPLICATION_HPS_DDR_WINDOW_BASE 32'h30000000", application)
        self.assertIn("`define FES_COMPUTER_PC_FLOPPY_WINDOW_OFFSET 32'h01800000", computer)
        self.assertIn("`define FES_COMPUTER_PC_FLOPPY_WINDOW_STRIDE 32'h00400000", computer)
        for constant in ('WINDOW_BASE = 0x30000000u', 'FLOPPY_OFFSET = 0x01800000u', 'FLOPPY_STRIDE = 0x00400000u'):
            self.assertIn(constant, bench)

    def test_the_floppy_endpoint_and_its_crc_pass_are_in_the_seal(self):
        # F3: the drives' endpoint below pc386_system, the CRC pass in the machine.
        verify = sim.CORE / 'rtl/pc386_floppy_verify.sv'
        self.assertIn(verify, sim.MACHINE_RTL)
        self.assertIn(sim.CORE / 'rtl/pc386_floppy_media.sv', sim.SYSTEM_RTL)
        for name in ('pc386_floppy_verify', 'pc386_floppy_media'):
            self.assertIn(f'cores/fes-pc386/rtl/{name}.sv', producer.MACHINE_SOURCES)

    @unittest.skipUnless(VERILATOR, 'Verilator is required for the read cache bench')
    def test_read_cache_1way_and_2way_lru(self):
        rtl = sim.CORE / 'rtl/pc386_read_cache.sv'
        bench = sim.CORE / 'sim/read_cache_tb.cpp'
        for index_bits, ways, max_burst, bank, ram_mib in (
            (4, 1, 2, 0, 16), (4, 2, 2, 0, 16), (4, 2, 255, 0, 16), (4, 2, 2, 1, 16),
            (4, 2, 2, 1, 32), (12, 2, 2, 1, 32),
        ):
            with self.subTest(index_bits=index_bits, ways=ways, max_burst=max_burst, bank=bank, ram_mib=ram_mib):
                with tempfile.TemporaryDirectory() as work:
                    subprocess.run([
                        VERILATOR, '--cc', '--exe', '--build', '-O2', '-Wno-fatal',
                        '--top-module', 'pc386_read_cache', '--Mdir', work,
                        f'-GINDEX_BITS={index_bits}', f'-GWAYS={ways}', f'-GMAX_BURST={max_burst}',
                        f"-GBANK_HIGH_INDEX=1'b{bank}", f'-GRAM_MIB={ram_mib}',
                        '-CFLAGS', f'-DREAD_CACHE_INDEX_BITS={index_bits} -DREAD_CACHE_WAYS={ways} '
                                   f'-DREAD_CACHE_MAX_BURST={max_burst} -DREAD_CACHE_RAM_MIB={ram_mib}',
                        str(rtl), str(bench),
                    ], check=True, capture_output=True, text=True)
                    result = subprocess.run([str(Path(work) / 'Vpc386_read_cache')], capture_output=True,
                                            text=True, env={**os.environ, 'SEED': '1'})
                    self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
                    self.assertIn('PASS', result.stdout)


SYSTEM_OUTPUT = """WRITE-TEST 444436
IDENTITY 17734 12627 1 0 4 1 1 12297 26437 291 52617 1158 61715 2469 13863 3702 79
RESTORE 9000
CLOCK 9400
CRC-REJECTED 600000 flags=8
DISK 1200000 sectors=65520 verify_cycles=590000
FLOPPY 1200050 unit=2 sectors=2400 verify_cycles=21000
RELEASE 1200100
POST 00 1265600
DEBUG BIOS BUILD DATE: 10/26/26
COUNTER cpu_resets=1 200000000
PROMPT 300000000
SCREEN 0 |C:\\>                                                                             |
STATUS running=1 halted=1 stopped=0 a20m=0 intr=0 post=00 cpu_resets=1 retired=50000000 cs=0070 vector=00 eip=00001234 frames_shown=600 scanout_underflows=0 capture_drops=0 present_underflows=0 plane_underflows=0 samples=480000 dma_cycles=0 opl2_samples=0
SAVE dirty=1 chunks=0 epoch=3 changed_bytes=12 changed_chunks=0
CHECK PASS Saved clears the dirty map and flag
RECORD 0 0 0 0 576 5 1 0
CHECK PASS the record keeps the restored settings
CHECK PASS CMOS 00h-0Dh retain seconds, minutes, hours, weekday, day and the 2026-10 clock mode
ROUNDTRIP 0 0 0 0 576 5 1 0
CHECK PASS the record's settings and CMOS RAM make the round trip through the RTC
CHECK PASS the running clock keeps valid seconds, minutes, hours, weekday and date after restore
HOLD 302000000 owed=0,0,12
CHECK PASS holds cut a port 2 write burst in 4 of 256 trials, and port 2 took write beats after each release
END prompt cycles=303000000 seconds=4.932
"""


class SystemTest(unittest.TestCase):
    def test_parse(self):
        report = sim.parse_system(SYSTEM_OUTPUT)
        self.assertEqual(len(report['identity']), 17)
        self.assertEqual(report['identity'][16], 0x4f)
        self.assertEqual(report['restore_cycle'], 9000)
        self.assertEqual(report['clock_cycle'], 9400)
        self.assertEqual(report['crc_rejected'], {'cycle': 600000, 'flags': 8})
        self.assertEqual(report['disk'], {'cycle': 1200000, 'sectors': 65520, 'verify_cycles': 590000})
        self.assertEqual(report['floppy'], {'cycle': 1200050, 'unit': 2, 'sectors': 2400, 'verify_cycles': 21000})
        self.assertEqual(report['release_cycle'], 1200100)
        self.assertEqual(report['post'], [{'code': '00', 'cycle': 1265600}])
        self.assertEqual(report['debug'], ['BIOS BUILD DATE: 10/26/26'])
        self.assertEqual(report['counters'], [{'name': 'cpu_resets', 'value': 1, 'cycle': 200000000}])
        self.assertEqual(report['prompt_cycle'], 300000000)
        self.assertTrue(report['screen'][0].startswith('C:\\>'))
        self.assertEqual(report['status']['cs'], 0x70)
        self.assertEqual(report['status']['eip'], 0x1234)
        self.assertEqual(report['status']['retired'], 50000000)
        self.assertEqual(report['save'], {'dirty': 1, 'epoch': 3, 'changed_bytes': 12, 'chunks': [0],
                                          'changed_chunks': [0]})
        self.assertEqual(report['write_test'], 444436)
        self.assertEqual(report['record'][:8], [0, 0, 0, 0, 576, 5, 1, 0])
        self.assertEqual(len(report['record_checks']), 6)
        self.assertEqual(report['holds'], [{'cycle': 302000000, 'owed': [0, 0, 12]}])
        self.assertEqual(report['end'], {'reason': 'prompt', 'cycles': 303000000, 'seconds': 4.932})
        self.assertEqual(sim.system_failures(report), [])

    def test_failures(self):
        cases = (
            (SYSTEM_OUTPUT.replace('END prompt', 'END stalled'), 'did not reach the prompt'),
            (SYSTEM_OUTPUT.replace('stopped=0', 'stopped=1').replace('vector=00', 'vector=08'), 'vector 08'),
            (SYSTEM_OUTPUT.replace('present_underflows=0', 'present_underflows=3'), 'present_underflows=3'),
            (SYSTEM_OUTPUT.replace('DEBUG BIOS', 'DEBUG PANIC: BIOS'), 'panic'),
            (SYSTEM_OUTPUT.replace('retired=50000000', 'retired=0'), 'retired nothing'),
            (SYSTEM_OUTPUT.replace('CRC-REJECTED 600000 flags=8\n', ''), 'wrong CRC'),
            (SYSTEM_OUTPUT.replace('WRITE-TEST 444436', 'WRITE-TEST absent'), 'disk write'),
            (SYSTEM_OUTPUT.replace('FLOPPY 1200050 unit=2 sectors=2400 verify_cycles=21000\n', ''), 'launch floppy'),
            (SYSTEM_OUTPUT.replace('CHECK PASS the record keeps', 'CHECK FAIL the record keeps'),
             'record check failed: the record keeps'),
            (SYSTEM_OUTPUT.replace('ROUNDTRIP 0 0 0 0 576 5 1 0\n', ''), 'did not save'),
            (SYSTEM_OUTPUT.replace('CHECK PASS holds cut', 'CHECK FAIL holds cut'), 'record check failed: holds cut'),
            (SYSTEM_OUTPUT.replace('END prompt', 'MAILBOX no acknowledgement for opcode 17\nEND mailbox'),
             'mailbox: no acknowledgement'),
            ('END limit cycles=1 seconds=0.000\n', 'no status words'),
        )
        for output, expected in cases:
            with self.subTest(expected=expected):
                failures = sim.system_failures(sim.parse_system(output))
                self.assertTrue(any(expected in failure for failure in failures), failures)

    def test_producer_builds_what_the_bench_simulates(self):
        self.assertEqual({sim.ROOT / path for path in producer.MACHINE_SOURCES}, set(sim.SYSTEM_RTL))
        for path in producer.PINNED_INPUTS:
            self.assertTrue((sim.ROOT / path).is_file(), path)


class RunMachineBootDeviceTest(unittest.TestCase):
    """HDD-only suites boot C: first; floppy and explicit boot-device runs stay unchanged (#749)."""

    def capture_command(self, arguments):
        with tempfile.TemporaryDirectory() as work:
            output = Path(work)
            images = {'bios': output / 'bios.bin', 'vgabios': output / 'vgabios.bin'}
            completed = mock.Mock(returncode=0, stdout='', stderr='')
            with mock.patch.object(sim, 'OUTPUT', output), \
                    mock.patch.object(sim.subprocess, 'run', return_value=completed) as run, \
                    mock.patch.object(sim, 'parse_boot', return_value={
                        'end': None, 'mouse': None, 'panic': [], 'opl2': None,
                        'opl2_mismatch': None, 'vga': {}, 'debug': [],
                    }), \
                    mock.patch.object(sim, 'timing_failures', return_value=[]), \
                    mock.patch.object(sim, 'store_failures', return_value=[]):
                sim.run_machine(output / 'machine_tb', 'suite', arguments, images)
        return run.call_args.args[0]

    def test_hdd_only_defaults_to_boot_device_0(self):
        command = self.capture_command(['--disk', 'dos.img'])
        self.assertEqual(command[-2:], ['--boot-device', '0'])

    def test_floppy_run_does_not_override_boot_device(self):
        command = self.capture_command(['--disk', 'dos.img', '--floppy', 'A:a.img'])
        self.assertNotIn('--boot-device', command)

    def test_explicit_boot_device_is_preserved(self):
        command = self.capture_command(['--disk', 'dos.img', '--boot-device', '2'])
        self.assertEqual(command.count('--boot-device'), 1)
        self.assertEqual(command[command.index('--boot-device') + 1], '2')


if __name__ == '__main__':
    unittest.main()


class MachineCpuIdentityTest(unittest.TestCase):
    """machine_testbench's CPU: the 386 at level 3, the 486SX (I486 = 1) beside the level-4 oracle."""

    def cpu_parameters(self, level):
        args = mock.Mock(verilator='verilator', jobs=1, cpu_level=level, cpu_core='i386', threads=1)
        with mock.patch.object(sim, 'verilate', return_value=Path('obj/Vfes_i386_cpu__ALL.a')) as verilate, \
                mock.patch.object(sim, 'write_cpu_profile_layout'), \
                mock.patch.object(sim, 'verilate_with_audio', return_value=Path('machine_tb')):
            sim.machine_testbench(args, [])
        (call,) = [c for c in verilate.call_args_list if c.args[2] == 'fes_i386_cpu']
        return call.args[7] if len(call.args) > 7 else call.kwargs.get('parameters')

    def test_level_3_builds_the_386(self):
        self.assertIsNone(self.cpu_parameters(3))

    def test_level_4_builds_the_486sx(self):
        self.assertEqual(self.cpu_parameters(4), {'I486': "1'b1"})

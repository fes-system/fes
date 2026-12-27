#!/usr/bin/env python3
import hashlib
import importlib.util
import json
import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import unittest
from unittest.mock import patch

spec = importlib.util.spec_from_file_location('software', Path(__file__).parents[1] / 'kit-software.py')
software = importlib.util.module_from_spec(spec)
spec.loader.exec_module(software)



SPDX_FILES = {'index.toml': b'version = 1\n[texts]\n"MIT" = "MIT.txt"\n', 'MIT.txt': b'MIT License\n'}


def write_notice(fogcast, payload=None, text=b'Third-party notice\n'):
    """Stage the committed FogCast notice and licence texts and, for updates, the payload copies."""
    source = Path(fogcast) / software.NOTICE_SOURCE
    source.parent.mkdir(parents=True, exist_ok=True)
    source.write_bytes(text)
    for root in [Path(fogcast) / software.SPDX_SOURCE] + ([Path(payload) / software.SPDX_PATH] if payload else []):
        root.mkdir(parents=True, exist_ok=True)
        for name, data in SPDX_FILES.items():
            (root / name).write_bytes(data)
    if payload is not None:
        shipped = Path(payload) / software.NOTICE_PATH
        shipped.parent.mkdir(parents=True, exist_ok=True)
        shipped.write_bytes(text)

class SoftwareABI(unittest.TestCase):
    def test_target_symlinks(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            (root / 'lib').mkdir()
            (root / 'lib/real').write_bytes(b'library')
            (root / 'lib/alias').symlink_to('/lib/real')
            self.assertEqual(software.resolve(root, '/lib/alias'), root / 'lib/real')
            (root / 'lib/escape').symlink_to('../../outside')
            with self.assertRaises(ValueError):
                software.resolve(root, '/lib/escape')
            (root / 'lib/loop').symlink_to('loop')
            with self.assertRaises(ValueError):
                software.resolve(root, '/lib/loop')

    def test_elf_architecture_search_paths_and_versioned_symbols(self):
        outputs = {'-h': 'Class: ELF32\nMachine: ARM\nData: little endian\nFlags: Version5 EABI',
                   '-d': ' (NEEDED) [libc.so.6]\n (SONAME) [libtest.so.1]',
                   '-l': '[Requesting program interpreter: /lib/ld-linux-armhf.so.3]',
                   '--dyn-syms': ' 1: 00000000 0 FUNC GLOBAL DEFAULT UND memcpy@GLIBC_2.4 (2)\n'
                                 ' 2: 00000001 0 FUNC GLOBAL DEFAULT 12 supplied@@ABI_1\n'
                                 ' 3: 00000000 0 NOTYPE WEAK DEFAULT UND optional'}
        with patch.object(software, 'run', side_effect=lambda _, flag, *args: outputs[flag]):
            value = software.elf(Path('binary'))
            self.assertEqual(value['required'], ['memcpy@GLIBC_2.4'])
            self.assertEqual(value['defined'], ['supplied', 'supplied@ABI_1'])
            self.assertEqual(value['needed'], ['libc.so.6'])
            outputs['-d'] += '\n (RUNPATH) []\n (RPATH) []'
            self.assertEqual(software.elf(Path('binary')), value)
            outputs['-d'] += '\n (RUNPATH) [/build/libraries]'
            with self.assertRaises(ValueError):
                software.elf(Path('binary'))
            outputs['-d'] = ''
            outputs['-h'] = 'Class: ELF64\nMachine: X86-64'
            with self.assertRaises(ValueError):
                software.elf(Path('binary'))

    def test_update_rejects_changed_base_before_pack(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            (root / 'etc/fes').mkdir(parents=True)
            (root / 'etc/fes/software-base.json').write_text(
                '{"board":"de25-nano","architecture":"aarch64","base_contract":"old"}')
            payload = root / 'payload'
            (payload / 'bin').mkdir(parents=True)
            for name in software.BINARIES:
                (payload / 'bin' / name).write_bytes(b'new executable')
            output = root / 'update.tar'
            output.write_bytes(b'previous archive')
            with patch.object(software, 'run', return_value='{}') as run, \
                 patch.object(software, 'base_contract', return_value={'base_contract': 'changed'}) as contract:
                with self.assertRaisesRegex(ValueError, 'differs from recorded'):
                    software.pack_update(root, payload, output, 'new', root, 'a' * 40)
                self.assertEqual(output.read_bytes(), b'previous archive')
                self.assertEqual(run.call_count, 1)  # verify only; no pack
                self.assertEqual(contract.call_args.args[-1], 'de25-nano')

    def test_menu_requirements_come_from_the_sealed_menu_package(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            menu(root, [('fes.video.fixed-720p60', 1, 0, True), ('fes.video.menu-display', 1, 2, False)])
            self.assertEqual(software.menu_requirements(root),
                             {'menu.fes.video.fixed-720p60': '1.0', 'menu.fes.video.menu-display': '1.2'})
            for bad in ([], [('fes.video.menu-display', 1, 0, True), ('fes.video.menu-display', 1, 0, True)],
                        [('', 1, 0, True)], [('fes.video.menu-display', -1, 0, True)],
                        [('fes.video.menu display', 1, 0, True)]):
                with self.subTest(bad=bad):
                    menu(root, bad)
                    with self.assertRaises(ValueError):
                        software.menu_requirements(root)
            menu(root, [('fes.video.menu-display', 1, 0, True)])
            selected = root / 'usr/share/mister-runtime/core-packages' / ('d' * 64) / 'manifest.toml'
            original = selected.read_text()
            for wrong in ('target = "de10_nano"', 'target = []'):
                selected.write_text(original.replace('[target]\nplatform = "de10_nano"', wrong))
                with self.assertRaisesRegex(ValueError, 'target differs'):
                    software.menu_requirements(root)
            (root / software.MENU_SELECTION).write_text("package_id = '../escape'\n")
            with self.assertRaisesRegex(ValueError, 'invalid menu package selection'):
                software.menu_requirements(root)

    def test_runtime_menu_interfaces_read_from_string_dump(self):
        dump = ("\nString dump of section '.fes_menu_interfaces':\n"
                '  [     0]  fes.video.fixed-720p60=1.0\n  [    1b]  fes.video.menu-display=1.3\n\n')
        with patch.object(software, 'run', return_value=dump) as run:
            self.assertEqual(software.runtime_menu_interfaces(Path('runtime')),
                             {'menu.fes.video.fixed-720p60': '1.0', 'menu.fes.video.menu-display': '1.3'})
            run.assert_called_once_with('readelf', '--string-dump=.fes_menu_interfaces', 'runtime')
        for bad in ('', '  [     0]  fes.video.menu-display\n', '  [     0]  fes.video.menu-display=1\n',
                    '  [     0]  =1.0\n', '  [     0]  a=1.0\n  [     4]  a=1.0\n'):
            with self.subTest(dump=bad), patch.object(software, 'run', return_value=bad):
                with self.assertRaises(ValueError):
                    software.runtime_menu_interfaces(Path('runtime'))

    @unittest.skipUnless(shutil.which('cc') and shutil.which('readelf'), 'needs a host C compiler and readelf')
    def test_runtime_menu_interfaces_from_a_stripped_elf_section(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            (root / 'runtime.c').write_text(
                'const char records[] __attribute__((section(".fes_menu_interfaces"), used)) =\n'
                '    "fes.video.fixed-720p60=1.0\\0fes.video.menu-display=1.0\\0";\n'
                'int main(void) { return 0; }\n')
            subprocess.run(['cc', '-O2', str(root / 'runtime.c'), '-o', str(root / 'runtime')], check=True)
            if shutil.which('strip'):
                subprocess.run(['strip', '--strip-unneeded', str(root / 'runtime')], check=True)
            self.assertEqual(software.runtime_menu_interfaces(root / 'runtime'),
                             {'menu.fes.video.fixed-720p60': '1.0', 'menu.fes.video.menu-display': '1.0'})
            (root / 'plain.c').write_text('int main(void) { return 0; }\n')
            subprocess.run(['cc', str(root / 'plain.c'), '-o', str(root / 'plain')], check=True)
            with self.assertRaisesRegex(ValueError, 'declares no menu interfaces'):
                software.runtime_menu_interfaces(root / 'plain')

    def test_unmet_requires_same_major_and_no_older_minor(self):
        provides = {'menu.a': '1.2', 'menu.b': '2.0', 'menu.c': '1.10'}
        self.assertEqual(software.unmet(provides, {'menu.a': '1.0', 'menu.b': '2.0', 'menu.c': '1.9'}), [])
        self.assertEqual(software.unmet(provides, {'menu.a': '1.3', 'menu.b': '1.0', 'menu.d': '1.0'}),
                         ['menu.a 1.3', 'menu.b 1.0', 'menu.d 1.0'])

    def test_de25_scanout_requires_exact_minor(self):
        key = 'menu.fes.fabric.de25-scanout'
        self.assertEqual(software.unmet({key: '1.3'}, {key: '1.3'}), [])
        for have, need in [('1.3', '1.2'), ('1.2', '1.3'), ('1.4', '1.3')]:
            self.assertEqual(software.unmet({key: have}, {key: need}), [key + ' ' + need])
        # Other MENU contracts retain their existing additive minor semantics.
        self.assertEqual(software.unmet({'menu.fes.video.menu-display': '1.3'},
                                       {'menu.fes.video.menu-display': '1.2'}), [])

    def test_de25_scanout_cohort_changes_only_de25_base_identity(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            (root / 'etc').mkdir()
            for board, architecture in [('de10-nano', 'arm-linux-gnueabihf'),
                                        ('de25-nano', 'aarch64-linux-gnu')]:
                (root / 'etc/fes-board').write_text(board + '\n')
                architecture = software.TARGET_ABIS[board][3]
                old = {'format': 2, 'architecture': architecture, 'libraries': [],
                       'launcher_supervisor': 'local-host-v1'}
                digest = lambda fields: 'fes-kit-base-v2-' + hashlib.sha256(
                    json.dumps(fields, sort_keys=True, separators=(',', ':')).encode()).hexdigest()
                actual = software.base_contract(root, [], board)['base_contract']
                if board == 'de10-nano':
                    self.assertEqual(actual, digest(old))
                else:
                    self.assertNotEqual(actual, digest(old))
                    self.assertEqual(actual, digest({**old, 'de25_scanout': '1.3'}))

    def test_de25_new_runtime_cannot_pack_against_old_base_identity(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            (root / 'etc/fes').mkdir(parents=True)
            (root / 'etc/fes-board').write_text('de25-nano\n')
            old = {'format': 2, 'architecture': software.TARGET_ABIS['de25-nano'][3],
                   'libraries': [], 'launcher_supervisor': 'local-host-v1'}
            recorded = software.base_contract(root, [], 'de25-nano')
            recorded['base_contract'] = 'fes-kit-base-v2-' + hashlib.sha256(
                json.dumps(old, sort_keys=True, separators=(',', ':')).encode()).hexdigest()
            recorded['requires'] = {'menu.fes.fabric.de25-scanout': '1.2'}
            (root / 'etc/fes/software-base.json').write_text(json.dumps(recorded))
            payload = root / 'payload'
            (payload / 'bin').mkdir(parents=True)
            for name in software.BINARIES:
                (payload / 'bin' / name).write_bytes(b'ELF inspection boundary fixture')
            info = {'needed': [], 'soname': [], 'interpreter': [], 'defined': [], 'required': []}
            with patch.object(software, 'run'), patch.object(software, 'elf', return_value=info), \
                    patch.object(software, 'runtime_menu_interfaces') as interfaces:
                with self.assertRaisesRegex(ValueError, 'retained base ELF contract differs'):
                    software.pack_update(root, payload, root / 'new.tar', 'new', root, 'b' * 40)
                interfaces.assert_not_called()
            self.assertEqual(json.loads((root / 'etc/fes/software-base.json').read_text()), recorded)
            self.assertFalse((root / 'new.tar').exists())

    def test_image_build_refuses_a_factory_runtime_that_rejects_its_menu(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            (root / 'usr/sbin').mkdir(parents=True)
            for name in software.BINARIES:
                (root / 'usr/sbin' / name).write_bytes(b'executable')
            menu(root, [('fes.video.menu-display', 1, 0, True), ('fes.video.menu-blitter', 1, 0, True)])
            contract = {'board': 'de10-nano', 'architecture': 'armv7', 'base_contract': 'base',
                        'interfaces': dict(software.INTERFACES)}
            dump = '  [     0]  fes.video.menu-display=1.0\n'
            with patch.object(software, 'base_contract', return_value=contract), \
                 patch.object(software, 'run', return_value=dump):
                with self.assertRaisesRegex(ValueError, 'menu.fes.video.menu-blitter 1.0'):
                    software.assemble(root, root, 'a' * 40, root)
            self.assertFalse((root / 'etc/fes/software-base.json').exists())
            self.assertFalse((root / 'usr/share/fes/software').exists())

    def test_factory_driver_choice_fails_before_inspecting_or_writing_target(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            for board, driver in [('de10-nano', None), ('de25-nano', root), ('unknown', None)]:
                with self.subTest(board=board), patch.object(software, 'base_contract') as inspect:
                    with self.assertRaises(ValueError):
                        software.assemble(root, root, 'a' * 40, driver, board)
                    inspect.assert_not_called()
                    self.assertEqual(list(root.iterdir()), [])

    def test_update_lists_runtime_menu_interfaces_and_covers_base_menu(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            (root / 'etc/fes').mkdir(parents=True)
            contract = {'board': 'de10-nano', 'architecture': 'armv7', 'base_contract': 'base',
                        'interfaces': dict(software.INTERFACES)}
            (root / 'etc/fes/software-base.json').write_text(
                json.dumps({**contract, 'requires': {'menu.fes.video.menu-display': '1.0', 'kit-host': '1.0', 'kit-launcher-host': '1.0'}}))
            payload = root / 'payload'
            (payload / 'bin').mkdir(parents=True)
            for name in software.BINARIES:
                (payload / 'bin' / name).write_bytes(b'new executable')
            (root / 'bin').mkdir()
            (root / 'bin/kit-software.revision').write_text('b' * 40 + '\n')
            write_notice(root, payload)
            packed = []

            def run(*args, dump='  [     0]  fes.video.menu-display=1.1\n  [    1b]  fes.video.menu-blitter=1.0\n'):
                if args[0] == 'readelf':
                    return dump
                if args[1] == 'pack':
                    packed.append(json.loads(Path(args[args.index('--manifest') + 1]).read_text()))
                return '{}'
            with patch.object(software, 'run', side_effect=run), \
                 patch.object(software, 'base_contract', return_value=contract):
                software.pack_update(root, payload, root / 'update.tar', 'new', root, 'a' * 40)
            self.assertEqual(packed[0]['interfaces'], {**software.INTERFACES, 'menu.fes.video.menu-display': '1.1',
                                                       'menu.fes.video.menu-blitter': '1.0', 'kit-host': '1.0',
                                                       'kit-launcher-host': '1.0'})
            self.assertNotIn('requires', packed[0])
            self.assertEqual(packed[0]['provenance'], {'fogcast': 'b' * 40, 'runtime': 'a' * 40})
            committed = root / 'bin/kit-software.committed'
            committed.write_text('2026-12-27T06:57:10Z\n')
            with patch.object(software, 'run', side_effect=run), \
                 patch.object(software, 'base_contract', return_value=contract):
                software.pack_update(root, payload, root / 'dated.tar', 'new', root, 'a' * 40)
                self.assertEqual(packed.pop()['provenance']['fogcast_committed'], '2026-12-27T06:57:10Z')
                committed.write_text('yesterday\n')
                with self.assertRaisesRegex(ValueError, 'commit time'):
                    software.pack_update(root, payload, root / 'undated.tar', 'new', root, 'a' * 40)
            committed.unlink()
            with patch.object(software, 'run', side_effect=lambda *args: run(*args, dump='  [     0]  fes.video.fixed-720p60=1.0\n')), \
                 patch.object(software, 'base_contract', return_value=contract):
                with self.assertRaisesRegex(ValueError, 'menu.fes.video.menu-display 1.0'):
                    software.pack_update(root, payload, root / 'refused.tar', 'new', root, 'a' * 40)
            self.assertEqual(len(packed), 1)
            with patch.object(software, 'ADVERTISES', {'kit-host': '1.0'}), \
                 patch.object(software, 'run', side_effect=run), \
                 patch.object(software, 'base_contract', return_value=contract):
                with self.assertRaisesRegex(ValueError, 'kit-launcher-host 1.0'):
                    software.pack_update(root, payload, root / 'legacy.tar', 'old', root, 'a' * 40)
            self.assertEqual(len(packed), 1)

    def test_update_refuses_a_missing_or_stale_licence_notice(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            (root / 'etc/fes').mkdir(parents=True)
            (root / 'etc/fes-board').write_text('de10-nano\n')
            contract = software.base_contract(root, [], 'de10-nano')
            (root / 'etc/fes/software-base.json').write_text(json.dumps(contract))
            payload = root / 'payload'
            (payload / 'bin').mkdir(parents=True)
            for binary in software.BINARIES:
                (payload / 'bin' / binary).write_bytes(b'ELF fixture')
            (root / 'bin').mkdir()
            (root / 'bin/kit-software.revision').write_text('b' * 40 + '\n')
            report = {'needed': [], 'soname': [], 'interpreter': [], 'defined': [], 'required': []}
            with patch.object(software, 'run', return_value='{}') as run, \
                 patch.object(software, 'runtime_menu_interfaces', return_value={}), \
                 patch.object(software, 'elf', return_value=report):
                with self.assertRaisesRegex(ValueError, 'licence notice'):
                    software.pack_update(root, payload, root / 'new.tar', 'new', root, 'b' * 40)
                write_notice(root, payload)
                (root / software.NOTICE_SOURCE).write_bytes(b'Newer notice\n')
                with self.assertRaisesRegex(ValueError, 'current kit software licence notice'):
                    software.pack_update(root, payload, root / 'new.tar', 'new', root, 'b' * 40)
                write_notice(root, payload)
                (payload / software.SPDX_PATH / 'MIT.txt').write_bytes(b'Older text\n')
                with self.assertRaisesRegex(ValueError, 'current licence texts'):
                    software.pack_update(root, payload, root / 'new.tar', 'new', root, 'b' * 40)
                self.assertFalse([c for c in run.call_args_list if 'pack' in c.args])

    def test_update_validates_the_capture_helper_against_each_exact_base_architecture(self):
        for board in software.TARGET_ABIS:
            with self.subTest(board=board), tempfile.TemporaryDirectory() as directory:
                root = Path(directory)
                (root / 'etc/fes').mkdir(parents=True)
                (root / 'etc/fes-board').write_text(board + '\n')
                contract = software.base_contract(root, [], board)
                (root / 'etc/fes/software-base.json').write_text(json.dumps(contract))
                payload = root / 'payload'
                (payload / 'bin').mkdir(parents=True)
                reader = payload / 'bin/pc386-native-capture-reader'
                for binary in (*software.BINARIES, reader.name):
                    (payload / 'bin' / binary).write_bytes(b'ELF fixture')
                (root / 'bin').mkdir()
                (root / 'bin/kit-software.revision').write_text('b' * 40 + '\n')
                write_notice(root, payload)
                report = {'needed': [], 'soname': [], 'interpreter': [], 'defined': [], 'required': []}
                with patch.object(software, 'run', return_value='{}'), \
                     patch.object(software, 'runtime_menu_interfaces', return_value={}), \
                     patch.object(software, 'elf', return_value=report) as elf:
                    software.pack_update(root, payload, root / 'new.tar', 'new', root, 'b' * 40)
                    elf.assert_any_call(reader, board)

    def test_dependency_closure_and_contract_identity(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            (root / 'lib').mkdir()
            lib = root / 'lib/libc.so.6'
            lib.write_bytes(b'\x7fELFbase code one')
            binary = root / 'program'
            binary.write_bytes(b'program')
            script = root / 'lib/liblink.so'
            script.write_bytes(b'/* GNU ld script\n link-only input */\nGROUP ( libc.so.6 )\n')
            (root / 'lib/libexample.so.1-gdb.py').write_text('# debugger helper\n')
            table = {
                lib: {'needed': [], 'soname': ['libc.so.6'], 'interpreter': [],
                      'defined': ['memcpy@GLIBC_2.4'], 'required': []},
                binary: {'needed': ['libc.so.6'], 'soname': [], 'interpreter': [],
                         'defined': [], 'required': ['memcpy@GLIBC_2.4']},
            }
            with patch.object(software, 'elf', side_effect=lambda p, board: table[p]):
                first = software.base_contract(root, [binary])
                self.assertEqual(first['board'], 'de10-nano')
                self.assertEqual(first['architecture'], 'armv7')
                self.assertTrue(first['base_contract'].startswith('fes-kit-base-v2-'))
                # The former library-only v1 contract must not identify a
                # bundle whose launcher needs different supervisor arguments.
                legacy = {'format': 1, 'architecture': 'armv7-linux-gnueabihf',
                          'libraries': [{'name': 'libc.so.6', 'soname': ['libc.so.6'],
                                         'symbols': ['memcpy@GLIBC_2.4']}]}
                import hashlib
                old_digest = hashlib.sha256(json.dumps(legacy, sort_keys=True, separators=(',', ':')).encode()).hexdigest()
                self.assertNotEqual(first['base_contract'], 'fes-kit-base-v1-' + old_digest)
                table[binary]['needed'] = ['liblink.so']
                with self.assertRaisesRegex(ValueError, 'unresolved system library liblink.so'):
                    software.base_contract(root, [binary])
                table[binary]['needed'] = ['libc.so.6']
                lib.write_bytes(b'\x7fELFnew implementation, same ABI')
                binary.write_bytes(b'another application')
                self.assertEqual(first, software.base_contract(root, [binary]))
                table[lib]['defined'].append('new_symbol@ABI_2')
                self.assertNotEqual(first['base_contract'], software.base_contract(root, [binary])['base_contract'])
                table[binary]['required'].append('missing@ABI_3')
                with self.assertRaises(ValueError):
                    software.base_contract(root, [binary])
                table[binary]['needed'] = ['missing.so.1']
                with self.assertRaises(ValueError):
                    software.base_contract(root, [binary])

    def test_aarch64_elf_checks_architecture_and_search_paths(self):
        outputs = {'-h': 'Class: ELF64\nMachine: AArch64\nData: little endian\nFlags: 0x0',
                   '-d': '', '-l': '', '--dyn-syms': ''}
        with patch.object(software, 'run', side_effect=lambda _, flag, *args: outputs[flag]):
            self.assertEqual(software.elf(Path('binary'), 'de25-nano')['needed'], [])
            with self.assertRaisesRegex(ValueError, 'not ARM ELF32'):
                software.elf(Path('binary'), 'de10-nano')
            outputs['-h'] = 'Class: ELF32\nMachine: ARM\nData: little endian\nFlags: Version5 EABI'
            with self.assertRaisesRegex(ValueError, 'not AArch64 ELF64'):
                software.elf(Path('binary'), 'de25-nano')
            outputs['-h'] = 'Class: ELF64\nMachine: AArch64\nData: big endian'
            with self.assertRaisesRegex(ValueError, 'unsupported AArch64 ABI'):
                software.elf(Path('binary'), 'de25-nano')
            outputs['-h'] = 'Class: ELF64\nMachine: AArch64\nData: little endian'
            outputs['-d'] = '(RUNPATH) [/host/libs]'
            with self.assertRaisesRegex(ValueError, 'embedded dynamic search path'):
                software.elf(Path('binary'), 'de25-nano')

    def test_de25_base_requires_exact_board_identity_before_elf_access(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            with patch.object(software, 'elf') as inspect:
                for board in ['unknown', 'de25-nano']:
                    with self.assertRaises(ValueError):
                        software.base_contract(root, [], board)
                (root / 'etc').mkdir()
                (root / 'etc/fes-board').write_text('de10-nano\n')
                with self.assertRaisesRegex(ValueError, 'exact FES board identity'):
                    software.base_contract(root, [], 'de25-nano')
                inspect.assert_not_called()

    @unittest.skipUnless(shutil.which('go') and shutil.which('readelf'), 'requires Go and readelf')
    def test_actual_aarch64_executable_and_board_specific_base_contract(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            (root / 'etc').mkdir()
            (root / 'etc/fes-board').write_text('de25-nano\n')
            source = root / 'main.go'
            source.write_text('package main\nfunc main() {}\n')
            binary = root / 'program'
            env = dict(os.environ, GOOS='linux', GOARCH='arm64', CGO_ENABLED='0',
                       GOWORK='off', GOFLAGS='')
            env.pop('GOARM', None)
            subprocess.run(['go', 'build', '-buildvcs=false', '-trimpath', '-o', str(binary), str(source)],
                           env=env, check=True, timeout=120)
            contract = software.base_contract(root, [binary], 'de25-nano')
            self.assertEqual(contract['board'], 'de25-nano')
            self.assertEqual(contract['architecture'], 'aarch64')
            self.assertTrue(contract['base_contract'].startswith('fes-kit-base-v2-'))
            # Exercise the real packer on an actual AArch64 factory payload.
            # ELF section extraction has its own actual stripped-ELF test.
            (root / 'usr/sbin').mkdir(parents=True)
            for name in software.BINARIES:
                shutil.copyfile(binary, root / 'usr/sbin' / name)
            fogcast = root / 'fogcast'
            (fogcast / 'bin').mkdir(parents=True)
            (fogcast / 'bin/kit-software.revision').write_text('a' * 40 + '\n')
            write_notice(fogcast)
            module = Path(__file__).resolve().parents[3] / 'sources/FogCast'
            build_env = dict(os.environ, CGO_ENABLED='0', GOWORK='off', GOFLAGS='')
            for key in ('GOOS', 'GOARCH', 'GOARM', 'GOARM64'):
                build_env.pop(key, None)
            subprocess.run(['go', 'build', '-buildvcs=false', '-o',
                            str(fogcast / 'bin/fes-kit-bundle-linux-amd64'), './cmd/fes-kit-bundle'],
                           cwd=module, env=build_env, check=True, timeout=120)
            menu(root, [('fes.video.fixed-720p60', 1, 0, True),
                        ('fes.video.menu-display', 1, 0, True), ('fes.fabric.de25-scanout', 1, 3, True)])
            with patch.object(software, 'base_contract') as inspect:
                with self.assertRaisesRegex(ValueError, 'target differs'):
                    software.assemble(root, fogcast, 'b' * 40, board='de25-nano')
                inspect.assert_not_called()
            self.assertFalse((root / 'usr/share/fes/software').exists())
            menu(root, [('fes.video.fixed-720p60', 1, 0, True),
                        ('fes.video.menu-display', 1, 0, True), ('fes.fabric.de25-scanout', 1, 3, True)],
                 board='de25-nano')
            provides = {'menu.fes.video.fixed-720p60': '1.0', 'menu.fes.video.menu-display': '1.0',
                        'menu.fes.fabric.de25-scanout': '1.3'}
            with patch.object(software, 'runtime_menu_interfaces', return_value=provides):
                software.assemble(root, fogcast, 'b' * 40, board='de25-nano')
            bundle = root / 'usr/share/fes/software'
            manifest = json.loads((bundle / 'manifest.json').read_text())
            self.assertEqual(manifest['board'], 'de25-nano')
            self.assertEqual(manifest['architecture'], 'aarch64')
            self.assertEqual({row['path'] for row in manifest['files']},
                             {'bin/' + name for name in software.BINARIES} | {software.NOTICE_PATH}
                             | {software.SPDX_PATH + '/' + name for name in SPDX_FILES})
            self.assertEqual((bundle / software.NOTICE_PATH).read_bytes(), b'Third-party notice\n')
            self.assertFalse((bundle / 'share/fes-window').exists())
            for name in software.BINARIES:
                self.assertEqual(os.readlink(root / 'usr/sbin' / name),
                                 '/run/fogcast/software/current/bin/' + name)
            subprocess.run([str(fogcast / 'bin/fes-kit-bundle-linux-amd64'), 'verify-directory',
                            '--root', str(bundle), '--base', str(root / 'etc/fes/software-base.json')],
                           check=True, capture_output=True, timeout=30)
            arm_root = root / 'arm'
            arm_root.mkdir()
            arm = software.base_contract(arm_root, [])
            self.assertNotEqual(contract['base_contract'], arm['base_contract'])
            with self.assertRaisesRegex(ValueError, 'not ARM ELF32'):
                software.elf(binary, 'de10-nano')
            with self.assertRaisesRegex(ValueError, 'exact FES board identity'):
                software.base_contract(root, [binary], 'de10-nano')
            # Every base library is checked, even when this executable is static.
            (root / 'lib').mkdir()
            lib = root / 'lib/libwrong.so.1'
            lib.write_bytes(b'\x7fELFfixture wrong-architecture library')
            original = software.run
            def inspect(*args):
                if args[1] == '-h' and args[-1] == str(lib):
                    return 'Class: ELF32\nMachine: ARM\nData: little endian\nFlags: Version5 EABI'
                return original(*args)
            with patch.object(software, 'run', side_effect=inspect):
                with self.assertRaisesRegex(ValueError, 'not AArch64 ELF64'):
                    software.base_contract(root, [binary], 'de25-nano')


def menu(root, interfaces, board='de10-nano'):
    """Write a sealed menu selection and its package manifest under root."""
    package = 'd' * 64
    selection = root / software.MENU_SELECTION
    selection.parent.mkdir(parents=True, exist_ok=True)
    selection.write_text(f"format = 2\nkind = 'core-package'\ncore_id = 'fes.menu'\npackage_id = '{package}'\n")
    manifest = root / 'usr/share/mister-runtime/core-packages' / package / 'manifest.toml'
    manifest.parent.mkdir(parents=True, exist_ok=True)
    lines = ['format = 2'] + ([] if interfaces else ['interfaces = []'])
    lines += ['', '[target]', f'platform = "{board.replace("-", "_")}"']
    for name, major, minor, required in interfaces:
        lines += ['', '[[interfaces]]', f'id = "{name}"', f'major = {major}', f'minor = {minor}',
                  f'required = {str(required).lower()}']
    manifest.write_text('\n'.join(lines) + '\n')


if __name__ == '__main__':
    unittest.main()

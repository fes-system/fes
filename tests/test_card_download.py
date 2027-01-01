import gzip
import hashlib
import json
from pathlib import Path
import shutil
import struct
import subprocess
import tarfile
import tempfile
import unittest

from scripts import card_download as download

ROOT = Path(__file__).resolve().parents[1]
REVISION = 'a' * 40
FAT_START, FAT_SECTORS = 2048, 16384
IMAGE_SECTORS = FAT_START + FAT_SECTORS + 2048


def record(value):
    return json.dumps(value, separators=(',', ':'), sort_keys=True).encode() + b'\n'


def fesos_start_files(payload=b'menu' * 64):
    """A small but valid start set, with a real package archive."""
    manifest = f'''format = 2
interfaces = []

[core]
id = "fes.test-menu"
name = "Test menu"
description = "Test menu."
version = "0.1.0"

[target]
platform = "de25_nano"
device = "A5EB013BB23BE4SCS"
programming_profile = "de25-embedded-hps-first-menu-prototype-v1"

[payload]
file = "core.rbf"
size = {len(payload)}
sha256 = "{hashlib.sha256(payload).hexdigest()}"

[abi]
id = "fes.test-menu"
major = 1
minor = 0

[build]
id = "{'ab' * 16}"
repository = "https://github.com/fes-system/fes.git"
revision = "{'cd' * 20}"
recipe_sha256 = "{'ef' * 32}"
toolchain = "test"
'''.encode()
    archive = b''
    for name, data in (('manifest.toml', manifest), ('core.rbf', payload)):
        info = tarfile.TarInfo(name)
        info.size, info.mode = len(data), 0o644
        archive += info.tobuf(format=tarfile.USTAR_FORMAT) + data + bytes(-len(data) % 512)
    identity = hashlib.sha256(b'FES-CORE-PACKAGE-2\n' + struct.pack('<Q', len(manifest)) + manifest
                              + struct.pack('<Q', len(payload)) + payload).hexdigest()
    ids = {'package_id': identity, 'build_id': 'ab' * 16}
    maps = {name: dict.fromkeys(fields, 1) for name, fields in download.FESOS_MENU_MAPS.items()}
    maps['platform'].update(platform='de25_nano', device='A5EB013BB23BE4SCS', abi='fes.test-menu', abi_major=1,
                            abi_minor=0, programming_profile='de25-embedded-hps-first-menu-prototype-v1')
    for name in ('control', 'memory', 'access'):
        maps[name].update(ids)
    maps['access'].update(control_map_sha256=hashlib.sha256(record(maps['control'])).hexdigest(),
                          reader_memory_sha256=hashlib.sha256(record(maps['memory'])).hexdigest())
    metadata = record({'format': 1, 'scope': 'nano-selected-menu-program-v1', **ids, **maps})
    choice = {'path': 'FES/MENU.FCP', 'package_id': identity, 'metadata_path': 'FES/MENU.JSN',
              'metadata_sha256': hashlib.sha256(metadata).hexdigest()}
    return {'FES/CORESEL.JSN': record({'format': 1, 'scope': 'nano-program-selection-v1', 'programs': []}),
            'FES/UI.JSON': record({'format': 1, 'scope': 'nano-tenfoot-catalog-v1', 'entries': []}),
            'FES/MENUSEL.JSN': record({'format': 1, 'scope': 'nano-program-selection-v1', 'programs': [choice]}),
            'FES/MENU.FCP': archive + bytes(1024), 'FES/MENU.JSN': metadata}


def compiled_menu():
    """What a FesOS build records for the menu hardware of fesos_start_files."""
    menu = json.loads(fesos_start_files(b'paired' * 64)['FES/MENU.JSN'])
    return {**menu, 'platform': {'platform': menu['platform']}}


@unittest.skipUnless(all(shutil.which(n) for n in ('mformat', 'mmd', 'mcopy', 'mdel', 'mdir')), 'mtools required')
class CardDownloadTest(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name)
        self.image = self.root / 'card.img'
        self.output = self.root / 'out'
        self.write_image([(0x0B, FAT_START, FAT_SECTORS), (0x83, FAT_START + FAT_SECTORS, 1024)])
        self.fat = f'{self.image}@@{FAT_START * 512}'
        subprocess.run(['mformat', '-i', self.fat, '-T', str(FAT_SECTORS), '-h', '16', '-s', '32', '::'], check=True)
        for directory in ('fogcast', 'fogcast/ssh', 'FES', 'linux'):
            subprocess.run(['mmd', '-i', self.fat, '::/' + directory], check=True)
        self.put('linux/u-boot.txt', b'v=loglevel=4\n')

    def write_image(self, entries):
        mbr = bytearray(512)
        for index, (kind, start, count) in enumerate(entries):
            mbr[446 + index * 16 + 4] = kind
            struct.pack_into('<II', mbr, 446 + index * 16 + 8, start, count)
        mbr[510:] = b'\x55\xaa'
        with self.image.open('r+b' if self.image.exists() else 'w+b') as stream:
            stream.write(mbr)
            stream.truncate(IMAGE_SECTORS * 512)

    def put(self, path, content):
        source = self.root / 'source'
        source.write_bytes(content)
        subprocess.run(['mcopy', '-o', '-i', self.fat, source, '::/' + path], check=True)

    def pack(self, board='de25-nano', version='0.3.0'):
        return download.pack(self.image, board, version, REVISION, self.output, level=1)

    def refused(self, message, **arguments):
        with self.assertRaisesRegex(ValueError, message):
            self.pack(**arguments)
        self.assertFalse(self.output.exists())

    def test_packs_the_exact_image_with_its_checksums(self):
        release = self.pack()
        name = 'fes-de25-nano-0.3.0.img.gz'
        self.assertEqual({p.name for p in self.output.iterdir()}, {name, name + '.sha256', 'release.json', 'README.txt'})
        packed = (self.output / name).read_bytes()
        self.assertEqual(gzip.decompress(packed), self.image.read_bytes())
        self.assertEqual(json.loads((self.output / 'release.json').read_text()), release)
        self.assertEqual(release['download']['sha256'], hashlib.sha256(packed).hexdigest())
        self.assertEqual(release['image'], {'size': IMAGE_SECTORS * 512, 'sha256': download.digest(self.image)})
        self.assertEqual((self.output / (name + '.sha256')).read_text(),
                         f"{release['download']['sha256']}  {name}\n")
        self.assertEqual(release['boot_volume_sha256'],
                         {'linux/u-boot.txt': hashlib.sha256(b'v=loglevel=4\n').hexdigest()})
        readme = (self.output / 'README.txt').read_text()
        self.assertIn(name, readme)
        self.assertNotIn('{', readme)
        # The README must keep naming what the flash setup really shows.
        page = (ROOT / 'platform/internal/flashsetup/page.go').read_text()
        for words in ('Set up this board', 'Done and checked', 'HPS_LED'):
            self.assertIn(words, page)
            self.assertIn(words, readme)
        # A board that can't read its card shows no page, only a light that doesn't blink.
        for words in ('has not blinked at all five minutes', 'another SD card'):
            self.assertIn(words, readme)
        setup = (ROOT / 'platform/cmd/fes-flash-setup/main_linux.go').read_text()
        for name in ('fes-setup.local', 'FLASH-SETUP.TXT'):
            self.assertIn(name, setup)
            self.assertIn(name, readme)
        with self.assertRaisesRegex(ValueError, 'already exists'):
            self.pack()

    def test_refuses_files_that_belong_to_one_card(self):
        for path in ('fogcast/agent.toml', 'fogcast/launcher.json', 'fogcast/target-id',
                     'fogcast/dev-mode.json', 'fogcast/ssh/dropbear_ed25519_host_key',
                     'FES/AGENT.JSN', 'FES/AGENT.TOK', 'FES/BOOTSEED.BIN',
                     'FES/SSH.JSON', 'FES/SSH_HOST.KEY', 'FES/NET.JSON',
                     'FES/TRIAL.CFG', 'FES/UPLOAD.BAK', 'FES/UPLOAD.NEW',
                     'FES/FSCK.REQ', 'FES/FSCK.LOG', 'FES/PREFS.JSON'):
            with self.subTest(path):
                self.put(path, b'x')
                self.refused('belongs to one card')
                subprocess.run(['mdel', '-i', self.fat, '::/' + path], check=True)
        self.pack()

    def test_refuses_a_stored_ethernet_address(self):
        self.put('linux/u-boot.txt', b'v=loglevel=4\nethaddr=02:46:43:00:00:01\n')
        self.refused('Ethernet address')

    def test_refuses_a_credential_left_in_free_space(self):
        for content in (b'listen_address = "0.0.0.0:8182"\ntoken = "' + b'k' * 32 + b'"\n',
                        b'{"token":"' + b'k' * 32 + b'"}',
                        b"token = '" + b'k' * 32 + b"'\n",
                        b'listen_address = "0.0.0.0:8182"\ntoken = "test-token"\n',
                        b"token = 'x'\nlisten_address = '0.0.0.0:8182'\n"):
            with self.subTest(content[:12]):
                self.put('note.txt', content)
                subprocess.run(['mdel', '-i', self.fat, '::/note.txt'], check=True)
                self.refused('contains a')

    def test_ignores_code_that_only_mentions_tokens(self):
        self.put('note.txt', b'listen_address = %q\ntoken = %q\nunrecognized token: "%s"\n')
        self.put('other.txt', b'token = "short"\n' + bytes(8192) + b'listen_address = "0.0.0.0:8182"\n')
        self.pack()

    def test_refuses_another_board_or_a_used_card(self):
        self.refused('not a new de10-nano card', board='de10-nano')
        self.write_image([(0x0B, FAT_START, FAT_SECTORS), (0x83, FAT_START + FAT_SECTORS, 1024),
                          (0x83, FAT_START + FAT_SECTORS + 1024, 1024)])
        self.refused('no data partition')

    def test_refuses_a_malformed_version(self):
        self.refused('malformed', version='../0.3.0')

    def test_refuses_incomplete_or_invalid_dualboot_card(self):
        self.put('FES/BOOT.CFG', b'default=fesos\n')
        self.refused('incomplete dual-boot card')
        self.put('u-boot.itb', b'selector')
        self.put('FES/LINUX.ITB', b'linux')
        self.put('FES/UPLOAD.BIN', b'fesos')
        self.put('FES/BOOT.CFG', b'default=fesos\nnext=\n')
        self.refused('missing format=1')
        self.put('FES/BOOT.CFG', b'format=1\ndefault=fesos\nnext=\n' + b'# ' + b'x' * 256 + b'\n')
        self.refused('exceeds 256 bytes')
        self.put('FES/BOOT.CFG', b'format=1\ndefault=fesos\n#\xc3\xa9\n')
        self.refused('non-ASCII or control byte')
        self.put('FES/BOOT.CFG', b'format=1\ndefault=fesos\n\x0b\n')
        self.refused('non-ASCII or control byte')
        self.put('FES/BOOT.CFG', b'format=1\ndefault=fesos\nnext=\nnext=\n')
        self.refused('repeats next=')
        self.put('FES/BOOT.CFG', b'format=2\ndefault=fesos\nnext=\n')
        self.refused('invalid format=')
        self.put('FES/BOOT.CFG', b'format=1\ndefault=fesos\nnext=linux\n')
        self.refused('next= override')
        self.put('FES/BOOT.CFG', b'format=1\ndefault=dos\nnext=\n')
        self.refused('invalid default=')
        self.put('FES/BOOT.CFG', b'format=1\ndefault=fesos\nunknown=1\n')
        self.refused('unknown key')
        self.put('FES/BOOT.CFG', b'format=1\ndefault=fesos\nnext=\n')
        self.refused('FesOS cannot start from this card: missing fes/coresel.jsn, fes/ui.json, fes/menusel.jsn')
        for path, content in fesos_start_files().items():
            self.put(path, content)
        release = self.pack()
        self.assertEqual(release['dualboot'], {'default_os': 'fesos'})

    def test_refuses_a_card_on_which_fesos_would_stop_before_its_menu(self):
        for path, content in (('u-boot.itb', b'selector'), ('FES/LINUX.ITB', b'linux'), ('FES/UPLOAD.BIN', b'fesos'),
                              ('FES/BOOT.CFG', b'format=1\ndefault=linux\nnext=\n')):
            self.put(path, content)
        good = fesos_start_files()
        for path, content in good.items():
            self.put(path, content)
        for path in good:
            with self.subTest('missing ' + path):
                subprocess.run(['mdel', '-i', self.fat, '::/' + path], check=True)
                self.refused('FesOS cannot start from this card')
                self.put(path, good[path])
        menu = json.loads(good['FES/MENUSEL.JSN'])
        choice = menu['programs'][0]
        metadata = json.loads(good['FES/MENU.JSN'])
        for message, path, content in (
                ('not a valid FesOS start file', 'FES/UI.JSON', b'{'),
                ('not a valid FesOS start file', 'FES/CORESEL.JSN', good['FES/UI.JSON']),
                ('not a valid FesOS start file', 'FES/CORESEL.JSN', good['FES/CORESEL.JSN'] + b' ' * 8192),
                ('does not match', 'FES/UI.JSON',
                 record({'format': 1, 'scope': 'nano-tenfoot-catalog-v1', 'entries': [{'program': 0}]})),
                ('exactly one menu', 'FES/MENUSEL.JSN', record({**menu, 'programs': []})),
                ('exactly one menu', 'FES/MENUSEL.JSN', record({**menu, 'programs': [choice, choice]})),
                ('names a missing file', 'FES/MENUSEL.JSN',
                 record({**menu, 'programs': [{**choice, 'path': 'FES/OTHER.FCP'}]})),
                ('differs from the digest', 'FES/MENU.JSN', good['FES/MENU.JSN'] + b' '),
                ('not a valid package', 'FES/MENU.FCP', good['FES/MENU.FCP'][:-1]),
                ('is not the package', 'FES/MENU.FCP', fesos_start_files(b'else' * 64)['FES/MENU.FCP'])):
            with self.subTest(message, path=path):
                self.put(path, content)
                self.refused(message)
                self.put(path, good[path])
        for reason, content in (
                ('another scope', record({**metadata, 'scope': 'another'})),
                ('no maps', record({key: metadata[key] for key in ('format', 'scope', 'package_id')})),
                ('another build', record({**metadata, 'build_id': '12' * 16})),
                ('another platform', record({**metadata, 'platform': {**metadata['platform'], 'device': 'other'}})),
                ('incomplete map', record({**metadata, 'platform': {'format': 1}})),
                ('access bound to another map', record({**metadata, 'control': {**metadata['control'], 'span': 2}})),
                ('not canonical', json.dumps(metadata).encode())):
            with self.subTest(reason):
                self.put('FES/MENU.JSN', content)
                self.put('FES/MENUSEL.JSN', record({**menu, 'programs': [
                    {**choice, 'metadata_sha256': hashlib.sha256(content).hexdigest()}]}))
                self.refused('does not describe')
        for path, content in good.items():
            self.put(path, content)
        self.pack()

    def test_validates_dualboot_option_combinations(self):
        with self.assertRaisesRegex(ValueError, 'only supported for de25-nano'):
            download.pack(
                self.image, 'de10-nano', '0.3.0', REVISION, self.output,
                selector_uboot_build=self.root / 'sel', fesos_uboot_build=self.root / 'fes',
            )
        with self.assertRaisesRegex(ValueError, 'requires both'):
            download.pack(
                self.image, 'de25-nano', '0.3.0', REVISION, self.output,
                selector_uboot_build=self.root / 'sel',
            )
        with self.assertRaisesRegex(ValueError, 'require --selector-uboot-build'):
            download.pack(
                self.image, 'de25-nano', '0.3.0', REVISION, self.output,
                default_os='fesos',
            )
        with self.assertRaisesRegex(ValueError, 'mutually exclusive'):
            download.pack(
                self.image, 'de25-nano', '0.3.0', REVISION, self.output,
                selector_uboot_build=self.root / 'sel', fesos_uboot_build=self.root / 'fes',
                boot_splash=self.root / 's.rbf', no_boot_splash=True,
            )
        with self.assertRaisesRegex(ValueError, 'pass --fesos-staging'):
            download.pack(
                self.image, 'de25-nano', '0.3.0', REVISION, self.output,
                selector_uboot_build=self.root / 'sel', fesos_uboot_build=self.root / 'fes',
            )

    def test_assembles_and_packs_fesos_first_dualboot_de25_card(self):
        for tool in ('dtc', 'mkfs.fat', 'fsck.fat', 'mcopy', 'mmd', 'mdir'):
            if not shutil.which(tool):
                self.skipTest(f'required tool absent: {tool}')
        dtc = shutil.which('dtc')

        def dt_bytes(hex_str):
            return '[' + ' '.join(hex_str[i:i + 2] for i in range(0, len(hex_str), 2)) + ']'

        def compile_its(name, body):
            dts = self.root / f'{name}.dts'
            dtb = self.root / f'{name}.itb'
            dts.write_text('/dts-v1/;\n' + body)
            subprocess.run([dtc, '-q', '-I', 'dts', '-O', 'dtb', '-o', str(dtb), str(dts)], check=True)
            return dtb.read_bytes()

        linux_fit = compile_its('linux', """
/ {
    images { atf { data = /incbin/("/dev/null"); }; uboot { data = /incbin/("/dev/null"); }; fdt-0 { data = /incbin/("/dev/null"); }; };
    configurations { default = "board-0"; board-0 { firmware = "atf"; loadables = "uboot"; fdt = "fdt-0"; }; };
};
""")
        selector_fit = compile_its('selector', """
/ {
    images { atf { data = /incbin/("/dev/null"); }; uboot { data = /incbin/("/dev/null"); }; fdt-0 { data = /incbin/("/dev/null"); }; };
    configurations { default = "board-0"; board-0 { firmware = "atf"; loadables = "uboot"; fdt = "fdt-0"; fes,dualboot-selector = <1>; }; };
};
""")
        chain_hex, atf_hex, entry_hex = '33' * 32, '11' * 32, '22' * 32
        fesos_fit = compile_its('fesos', f"""
/ {{
    images {{ atf {{ data = /incbin/("/dev/null"); }}; uboot {{ data = /incbin/("/dev/null"); }}; fdt-0 {{ data = /incbin/("/dev/null"); }}; fes-entry {{ data = /incbin/("/dev/null"); }}; }};
    configurations {{
        default = "board-0";
        board-0 {{
            firmware = "atf";
            loadables = "uboot", "fes-entry";
            fdt = "fdt-0";
            fes,cold-chain = {dt_bytes(chain_hex)};
            fes,atf-sha256 = {dt_bytes(atf_hex)};
            fes,atf-size = <0x1000>;
            fes,entry-sha256 = {dt_bytes(entry_hex)};
            fes,entry-size = <0x2000>;
            fes,firmware-ocram = <0x1>;
        }};
    }};
}};
""")
        sel_dir = self.root / 'selector-build'
        sel_dir.mkdir()
        (sel_dir / 'u-boot.itb').write_bytes(selector_fit)
        (sel_dir / 'result.json').write_text(json.dumps({
            'dualboot_selector': {'scope': 'fes-dualboot-selector-v1', 'trampoline_sha256': 'aa' * 32, 'trampoline_size': 1024},
            'fit_sha256': hashlib.sha256(selector_fit).hexdigest(),
            'fit_size': len(selector_fit),
        }))
        fes_dir = self.root / 'fesos-build'
        fes_dir.mkdir()
        (fes_dir / 'u-boot.itb').write_bytes(fesos_fit)
        (fes_dir / 'result.json').write_text(json.dumps({
            'native_handoff': {'startup': {'mode': 'autoboot'},
                               'cold_boot_profile': {'hps_menu_program': compiled_menu()}},
            'bl31_sha256': atf_hex,
            'fit_sha256': hashlib.sha256(fesos_fit).hexdigest(),
            'fit_size': len(fesos_fit),
        }))

        # Build a clean FAT32 DE25 Linux SD card image (no per-card files).
        linux_sd = self.root / 'linux-sd.img'
        p1_start, p1_sectors, p2_start, p2_sectors = 2048, 65536, 70000, 2048
        with linux_sd.open('wb') as stream:
            stream.truncate((p2_start + p2_sectors) * 512)
            mbr = bytearray(512)
            struct.pack_into('<B3sB3sII', mbr, 446, 0x80, b'\x00\x00\x00', 0x0B, b'\x00\x00\x00', p1_start, p1_sectors)
            struct.pack_into('<B3sB3sII', mbr, 462, 0x00, b'\x00\x00\x00', 0x83, b'\x00\x00\x00', p2_start, p2_sectors)
            mbr[510:512] = b'\x55\xaa'
            stream.seek(0)
            stream.write(mbr)
        part = self.root / 'p1.img'
        with part.open('wb') as stream:
            stream.truncate(p1_sectors * 512)
        subprocess.run(['mkfs.fat', '-F', '32', '-n', 'FESDATA', str(part)], check=True, stdout=subprocess.PIPE, stderr=subprocess.PIPE)
        subprocess.run(['mmd', '-i', str(part), '::/linux'], check=True)
        for rel, data in (('u-boot.itb', linux_fit), ('linux/u-boot.txt', b'v=loglevel=4\n')):
            src = self.root / 'fat-src'
            src.write_bytes(data)
            subprocess.run(['mcopy', '-i', str(part), str(src), '::/' + rel], check=True)
        with linux_sd.open('r+b') as stream:
            stream.seek(p1_start * 512)
            stream.write(part.read_bytes())

        staging = self.root / 'staging'
        for path, content in fesos_start_files().items():
            (staging / path).parent.mkdir(parents=True, exist_ok=True)
            (staging / path).write_bytes(content)

        # Default dual-boot card boots FesOS first.
        out_fesos = self.root / 'out-fesos'
        rel = download.pack(
            linux_sd, 'de25-nano', '0.3.0', REVISION, out_fesos, level=1,
            selector_uboot_build=sel_dir, fesos_uboot_build=fes_dir, fesos_staging=staging, no_boot_splash=True,
        )
        self.assertEqual(rel['dualboot'], {
            'default_os': 'fesos',
            'selector_uboot_fit_sha256': hashlib.sha256(selector_fit).hexdigest(),
            'fesos_uboot_fit_sha256': hashlib.sha256(fesos_fit).hexdigest(),
        })
        boot_keys = {k.lower() for k in rel['boot_volume_sha256']}
        self.assertTrue({'u-boot.itb', 'fes/linux.itb', 'fes/upload.bin', 'fes/boot.cfg',
                         *(path.lower() for path in fesos_start_files())}.issubset(boot_keys))
        packed_img = self.root / 'fesos-unpacked.img'
        packed_img.write_bytes(gzip.decompress((out_fesos / rel['download']['file']).read_bytes()))
        cfg = download.mtools('mcopy', '-i', f'{packed_img}@@{p1_start * 512}', '::/FES/BOOT.CFG', '-')
        self.assertEqual(cfg, b'format=1\ndefault=fesos\nnext=\n')

        # A menu made for other hardware than this FesOS build stops FesOS too.
        result = json.loads((fes_dir / 'result.json').read_text())
        for message, change in (('does not fit this FesOS build', lambda menu: menu['memory'].update(rows=2)),
                                ('does not record its compiled menu', lambda menu: menu.pop('access'))):
            other = json.loads(json.dumps(result))
            change(other['native_handoff']['cold_boot_profile']['hps_menu_program'])
            (fes_dir / 'result.json').write_text(json.dumps(other))
            with self.assertRaisesRegex(ValueError, message):
                download.pack(
                    linux_sd, 'de25-nano', '0.3.0', REVISION, self.root / 'out-other', level=1,
                    selector_uboot_build=sel_dir, fesos_uboot_build=fes_dir, fesos_staging=staging, no_boot_splash=True,
                )
        (fes_dir / 'result.json').write_text(json.dumps(result))

        # Explicit --default-os linux override is honored.
        out_linux = self.root / 'out-linux'
        rel_linux = download.pack(
            linux_sd, 'de25-nano', '0.3.0', REVISION, out_linux, level=1,
            selector_uboot_build=sel_dir, fesos_uboot_build=fes_dir, fesos_staging=staging,
            default_os='linux', no_boot_splash=True,
        )
        self.assertEqual(rel_linux['dualboot']['default_os'], 'linux')

        # Dirty input Linux card is refused before dual-boot assembly runs.
        dirty = self.root / 'dirty-linux.img'
        shutil.copyfile(linux_sd, dirty)
        subprocess.run(['mmd', '-i', f'{dirty}@@{p1_start * 512}', '::/fogcast'], check=True)
        src = self.root / 'fat-src'
        src.write_bytes(b'target_id = "de25"\n')
        subprocess.run(['mcopy', '-i', f'{dirty}@@{p1_start * 512}', str(src), '::/fogcast/agent.toml'], check=True)
        with self.assertRaisesRegex(ValueError, 'belongs to one card'):
            download.pack(
                dirty, 'de25-nano', '0.3.0', REVISION, self.root / 'out-dirty', level=1,
                selector_uboot_build=sel_dir, fesos_uboot_build=fes_dir, fesos_staging=staging, no_boot_splash=True,
            )
        self.assertFalse((self.root / 'out-dirty').exists())


if __name__ == '__main__':
    unittest.main()

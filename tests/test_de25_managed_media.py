"""DE25 layout/construction fixtures; no qualified factory or native boot proof."""
from dataclasses import replace
import copy
import hashlib
import json
import os
from pathlib import Path
import shutil
import struct
import subprocess
import sys
import tempfile
import unittest
from unittest import mock

from scripts import appliance, appliance_inside, appliance_media, appliance_media_inside
from scripts import media_container
from tests.test_appliance import aarch64_elf
from tests import test_de25_boot_contract as boot_fixtures

ROOT = Path(__file__).resolve().parents[1]
MEDIA = appliance_media_inside.de25_media()
INSIDE = os.environ.get('FES_DE25_MEDIA_TEST_INSIDE') == '1'


class LayoutTests(unittest.TestCase):
    def test_explicit_de25_layout_keeps_partition_numbers_and_reserves_rollback_capacity(self):
        vendor = MEDIA.boot.load_lock()
        original = copy.deepcopy(vendor)
        layout = MEDIA.appliance_layout(vendor)
        self.assertEqual(layout['partition_1'], {'type': 0x0b, 'start_sector': 2048, 'sectors': 4194304})
        self.assertEqual(layout['partition_2'], {'type': 0x83, 'start_sector': 4196352, 'sectors': 65536})
        self.assertEqual(layout['total_sectors'], 4261888)
        self.assertEqual(layout['fat_filesystem_sectors'], 4194288)
        self.assertEqual(MEDIA.FAT_BYTES - MEDIA.FAT_FS_BYTES, 8192)
        self.assertEqual(vendor, original)
        MEDIA.check_capacity(256 << 20, 64 << 20)
        with self.assertRaisesRegex(ValueError, 'rollback capacity'):
            MEDIA.check_capacity(512 << 20, 64 << 20)

    def test_foreign_or_changed_vendor_geometry_is_refused(self):
        vendor = MEDIA.boot.load_lock()
        for key, value in [('board', 'de10_nano'), ('sector_size', 4096),
                           ('root_device', '/dev/mmcblk0p1'), ('console', 'other')]:
            with self.subTest(key=key), self.assertRaises(ValueError):
                MEDIA.appliance_layout(dict(vendor, **{key: value}))
        changed = copy.deepcopy(vendor);changed['partitions'][1]['type'] = 0xa2
        with self.assertRaises(ValueError):
            MEDIA.appliance_layout(changed)

    def test_bad_capacity_and_foreign_metadata_do_not_start_construction(self):
        for size in (False, 0, -1, '256M'):
            with self.assertRaises(ValueError):
                MEDIA.check_capacity(size, 1)
        with mock.patch.object(appliance_media, 'compare_card') as compare:
            with self.assertRaisesRegex(ValueError, 'selected board'):
                appliance_media.reconstruct(Path('/unused'), None, {'board': 'de10-nano'},
                                             None, board='de25-nano')
            compare.assert_not_called()

    def test_de10_inputs_cannot_be_interpreted_as_de25(self):
        with self.assertRaises(TypeError):
            MEDIA.Inputs(factory=Path('/factory'), bootstrap=Path('/bootstrap'), manifest=Path('/manifest'),
                         idle=Path('/idle'), kernel=Path('/kernel'), uboot=Path('/de10-boot'))


@unittest.skipIf(INSIDE, 'host container driver')
class ContainerTests(unittest.TestCase):
    def test_real_fat_ext4_construction_and_refusals(self):
        if not shutil.which('docker') or subprocess.run(['docker', 'info'], capture_output=True).returncode:
            self.skipTest('Docker unavailable')
        image = media_container.ensure_media_tools(ROOT, 'docker')
        subprocess.run(['docker', 'run', '--rm', '--pull=never', '--network=none', '--cap-drop=ALL',
                        '--security-opt=no-new-privileges', '-e', 'FES_DE25_MEDIA_TEST_INSIDE=1',
                        '-v', str(ROOT) + ':/work:ro', '--entrypoint', 'python3', image,
                        '-m', 'unittest', 'tests.test_de25_managed_media.RealCardTests', '-v'], check=True)


@unittest.skipUnless(INSIDE, 'executed in pinned media container')
class RealCardTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.temporary = tempfile.TemporaryDirectory(prefix='de25-media-fixture-')
        cls.root = root = Path(cls.temporary.name)
        cls.vendor = vendor = MEDIA.boot.load_lock()
        cls.boot = boot = root / 'vendor';boot.mkdir()
        # Synthetic but structurally valid FIT, DTB and boot-script fixtures.
        # The real decoder, FAT parser and all payload-hash checks still run.
        boot_fixtures.BootSelectionTests().inspect_fixture(boot)
        (boot / 'Image').write_bytes(b'fixture Linux Image')
        factory = boot / 'factory-boot';factory.mkdir()
        for row in vendor['factory_boot']:
            path = factory / row['name'];path.write_bytes(('fixture ' + row['name']).encode())
            row.update(size=path.stat().st_size, sha256=MEDIA.boot.digest(path))
        for row in vendor['boot_files']:
            path = boot / row['name'];row.update(size=path.stat().st_size, sha256=MEDIA.boot.digest(path))
        prefix = boot / 'vendor-boot-prefix.bin'
        mbr = bytearray(512);mbr[510:] = b'\x55\xaa';mbr[440:444] = b'FES2'
        for offset, part in zip((446, 462), vendor['partitions']):
            mbr[offset+4] = part['type']
            struct.pack_into('<II', mbr, offset+8, part['start_sector'], part['sectors'])
        vendor['mbr_sha256'] = hashlib.sha256(mbr).hexdigest()
        with prefix.open('wb') as stream:
            stream.write(mbr);stream.truncate(vendor['prefix_size'])
        MEDIA.media.run('mkfs.fat', '--invariant', '-F', '32', '-S', '512', '-s', '1',
                        '--offset=2048', prefix, str(vendor['partitions'][0]['sectors'] // 2))
        device = str(prefix) + '@@1048576'
        for row in vendor['boot_files']:
            MEDIA.media.run('mcopy', '-i', device, boot / row['name'], '::/' + row['name'])
        vendor['prefix_sha256'] = MEDIA.boot.digest(prefix)
        MEDIA.boot._verify_prepared_boot(boot, vendor)
        cls.kernel = kernel = root / 'kernel';kernel.mkdir()
        (kernel / 'Image').write_bytes(b'fixture selected owner Image')
        shutil.copyfile(boot / 'socfpga_agilex5_de25_nano.dtb', kernel / 'de25-owner.dtb')
        cls.kernel_record = {'files': {'Image': {'size': (kernel/'Image').stat().st_size,
                                               'sha256': MEDIA.boot.digest(kernel/'Image')}}}
        cls.static_kernel_record = {
            **cls.kernel_record,
            'static_expansion_enabled': True,
            'static_expansion_contract': MEDIA.owner.kernel.STATIC_CONTRACT,
            'hdmi_pr_shell_contract': MEDIA.owner.kernel.PERSISTENT_SHELL_CONTRACT,
        }
        cls.pr_bundle = pr_bundle = root / 'pr-bl31-bundle'; pr_bundle.mkdir()
        stock_fit_bytes = (boot / 'u-boot.itb').read_bytes()
        # Generate a structurally valid FIT carrying the same uboot/fdt-0 + updated atf.
        patched_fit_data = boot_fixtures.fdt(boot_fixtures.node(children=[
            boot_fixtures.node('images', children=[
                boot_fixtures.image('atf', b'patched trusted firmware'),
                boot_fixtures.image('uboot', b'mmcroot=/dev/mmcblk0p2\0'),
                boot_fixtures.image('fdt-0', (boot / 'socfpga_agilex5_de25_nano.dtb').read_bytes()),
            ]),
            boot_fixtures.node('configurations', [('default', b'board-good\0')], [
                boot_fixtures.node('board-good', [
                    ('firmware', b'atf\0'), ('loadables', b'uboot\0'), ('fdt', b'fdt-0\0'),
                ]),
            ]),
        ]))
        (pr_bundle / 'u-boot.itb').write_bytes(patched_fit_data)
        (pr_bundle / 'stock-u-boot.itb').write_bytes(stock_fit_bytes)
        (pr_bundle / 'bl31.bin').write_bytes(b'patched trusted firmware')
        (pr_bundle / 'agilex5-pr-skip-isolation.patch').write_bytes(b'patch')
        (pr_bundle / 'diagnostic.json').write_text('{"format":1}\n')
        cls.pr_record = {
            'classification': 'de25-pr-isolation-fix',
            'files': {
                'u-boot.itb': {'size': len(patched_fit_data), 'sha256': hashlib.sha256(patched_fit_data).hexdigest()},
                'stock-u-boot.itb': {'size': len(stock_fit_bytes), 'sha256': hashlib.sha256(stock_fit_bytes).hexdigest()},
                'bl31.bin': {'size': len(b'patched trusted firmware'),
                             'sha256': hashlib.sha256(b'patched trusted firmware').hexdigest()},
                'agilex5-pr-skip-isolation.patch': {'size': 5, 'sha256': hashlib.sha256(b'patch').hexdigest()},
            },
        }
        cls.idle = root / 'idle.rbf';cls.idle.write_bytes(b'fixture idle; not FPGA configuration')
        tree = root / 'tree'
        for name in ('.fes-bootstrap', 'etc/fes', 'sbin', 'usr/share/mister-runtime',
                     'usr/share/fes-flash-setup'):
            (tree / name).mkdir(parents=True, exist_ok=True)
        (tree / 'etc/fes-board').write_bytes(b'de25-nano\n')
        (tree / 'etc/fes/software-base.json').write_text('{"board":"de25-nano","architecture":"aarch64"}\n')
        (tree / 'sbin/init').write_bytes(aarch64_elf());(tree / 'sbin/init').chmod(0o755)
        shutil.copyfile(cls.idle, tree / 'usr/share/mister-runtime/idle.rbf')
        (tree / 'usr/share/fes-flash-setup/manifest.json').write_text('{}\n')
        cls.factory = root / 'factory.img'
        with cls.factory.open('wb') as stream:stream.truncate(8 << 20)
        MEDIA.media.run('mke2fs', '-q', '-F', '-t', 'ext4', '-d', tree, cls.factory)
        manifest = {'format':1, 'board':'de25-nano', 'boot_abi':'fes-bootstrap-v1', 'version':'construction-fixture',
                    'kernel_sha256':MEDIA.boot.digest(kernel/'Image'), 'image_sha256':MEDIA.boot.digest(cls.factory),
                    'image_size':cls.factory.stat().st_size, 'fes_revision':'a'*40, 'fogcast_revision':'b'*40,
                    'runtime_revision':'c'*40}
        cls.manifest = root / 'release.json';cls.manifest.write_bytes(appliance.canonical(manifest))
        cls.bootstrap = root / 'bootstrap.img'
        appliance_inside.assemble(cls.bootstrap, tree/'sbin/init', cls.manifest, board='de25-nano')
        cls.agent = root / 'agent.toml';cls.agent.write_text('token="fixture-agent-token"\n');cls.agent.chmod(0o600)
        cls.inputs = MEDIA.Inputs(cls.factory, cls.bootstrap, cls.manifest, cls.idle, cls.kernel, cls.boot, cls.agent)

    @classmethod
    def tearDownClass(cls):
        cls.temporary.cleanup()

    def setUp(self):
        # Only owner-kernel attestation is a stand-in. These tests do not build
        # an actual kernel, qualify firmware, execute CPUs or admit a factory.
        self.patch = mock.patch.object(MEDIA.owner, 'selected_kernel', return_value=self.kernel_record)
        self.patch.start();self.addCleanup(self.patch.stop)

    def test_two_independent_disks_match_and_keep_bootstrap_in_partition_two(self):
        with tempfile.TemporaryDirectory(dir=self.root) as temporary:
            root = Path(temporary)
            first = MEDIA.assemble(root/'first.img', self.inputs, self.vendor)
            second = MEDIA.assemble(root/'second.img', self.inputs, self.vendor)
            self.assertEqual(first, second)
            self.assertEqual(first['image_size'], 2182086656)
            self.assertEqual(first['boot_contract']['root_device'], '/dev/mmcblk0p2')
            self.assertIn('/fogcast/agent.toml', first['paths'])
            self.assertNotIn('/linux/linux.img', first['paths'])
            self.assertEqual((root/'first.img').stat().st_mode & 0o777, 0o600)

    def test_a_card_with_the_flash_setup_tells_a_new_user_where_to_start(self):
        manifest = json.loads(self.manifest.read_text())
        with tempfile.TemporaryDirectory(dir=self.root) as temporary:
            image, text = Path(temporary) / 'card.img', Path(temporary) / 'text'
            MEDIA.assemble(image, self.inputs, self.vendor)
            MEDIA.media.run('mcopy', '-i', str(image) + '@@1048576', '::/START-HERE.txt', text)
            self.assertIn('http://fes-setup.local/', text.read_text())
        # Any filesystem without the setup: the text would send the user to a page that never comes.
        without = MEDIA.owned_files(replace(self.inputs, factory=self.bootstrap), manifest)
        self.assertNotIn('/START-HERE.txt', without)

    def test_foreign_board_and_changed_bootstrap_binding_leave_no_output(self):
        for field, value in [('board', 'de10-nano'), ('version', 'changed-binding')]:
            with self.subTest(field=field), tempfile.TemporaryDirectory(dir=self.root) as temporary:
                root = Path(temporary);manifest = json.loads(self.manifest.read_text());manifest[field] = value
                selected = root / 'release.json';selected.write_bytes(appliance.canonical(manifest))
                with self.assertRaises(ValueError):
                    MEDIA.assemble(root/'bad.img', replace(self.inputs, manifest=selected), self.vendor)
                self.assertFalse((root/'bad.img').exists())

    def test_extra_fat_file_and_changed_partition_two_are_refused(self):
        with tempfile.TemporaryDirectory(dir=self.root) as temporary:
            root = Path(temporary);image = root / 'card.img'
            MEDIA.assemble(image, self.inputs, self.vendor)
            layout = MEDIA.appliance_layout(self.vendor)
            offset = layout['partition_2']['start_sector'] * 512
            with image.open('r+b') as stream:
                stream.seek(offset);byte = stream.read(1);stream.seek(offset);stream.write(bytes([byte[0] ^ 1]))
            with self.assertRaisesRegex(ValueError, 'partition-2'):
                MEDIA.verify(image, self.inputs, self.vendor)
            with image.open('r+b') as stream:
                stream.seek(offset);stream.write(byte)
                stream.seek(1048576 + MEDIA.FAT_FS_BYTES);stream.write(b'\x01')
            with self.assertRaisesRegex(ValueError, 'track padding'):
                MEDIA.verify(image, self.inputs, self.vendor)
            with image.open('r+b') as stream:
                stream.seek(1048576 + MEDIA.FAT_FS_BYTES);stream.write(b'\x00')
            extra = root / 'extra';extra.write_bytes(b'extra')
            MEDIA.media.run('mcopy', '-i', str(image)+'@@1048576', extra, '::/unexpected')
            with self.assertRaisesRegex(ValueError, 'owned paths'):
                MEDIA.verify(image, self.inputs, self.vendor)

    def test_pr_bl31_bundle_disk_assembly_verification_and_static_guard(self):
        with tempfile.TemporaryDirectory(dir=self.root) as temporary:
            root = Path(temporary)
            pr_inputs = replace(self.inputs, pr_bl31_bundle=self.pr_bundle)
            with mock.patch.object(MEDIA.owner.pr_fix, 'verify', return_value=self.pr_record):
                with self.assertRaisesRegex(ValueError, '--static-expansion'):
                    MEDIA.assemble(root / 'nonstatic.img', pr_inputs, self.vendor)
                self.assertFalse((root / 'nonstatic.img').exists())
                with mock.patch.object(MEDIA.owner, 'selected_kernel', return_value=self.static_kernel_record):
                    first = MEDIA.assemble(root / 'pr-first.img', pr_inputs, self.vendor)
                    second = MEDIA.assemble(root / 'pr-second.img', pr_inputs, self.vendor)
                    self.assertEqual(first, second)
                    self.assertEqual(first['uboot_itb_sha256'], self.pr_record['files']['u-boot.itb']['sha256'])
                    self.assertEqual(first['pr_bl31_fix'], MEDIA.owner.pr_bl31_summary(self.pr_record, self.pr_bundle))
                    extracted = root / 'extracted-u-boot.itb'
                    MEDIA.media.run('mcopy', '-i', str(root / 'pr-first.img') + '@@1048576', '::/u-boot.itb', extracted)
                    self.assertEqual(MEDIA.boot.digest(extracted), self.pr_record['files']['u-boot.itb']['sha256'])
                    # Re-inserting stock u-boot.itb onto FAT must fail verify against the PR bundle.
                    MEDIA.media.run('mcopy', '-o', '-i', str(root / 'pr-first.img') + '@@1048576',
                                    self.boot / 'u-boot.itb', '::/u-boot.itb')
                    with self.assertRaisesRegex(ValueError, 'FAT payload differs: /u-boot.itb'):
                        MEDIA.verify(root / 'pr-first.img', pr_inputs, self.vendor)

    def test_boot_splash_disk_assembly_verification_and_tamper_guards(self):
        with tempfile.TemporaryDirectory(dir=self.root) as temporary:
            root = Path(temporary)
            splash = root / 'splash.rbf'
            splash.write_bytes(b'fixture de25 hps-first splash core rbf')
            splash_inputs = replace(self.inputs, boot_splash=splash)
            first = MEDIA.assemble(root / 'splash-first.img', splash_inputs, self.vendor)
            second = MEDIA.assemble(root / 'splash-second.img', splash_inputs, self.vendor)
            self.assertEqual(first, second)
            self.assertEqual(first['boot_splash_sha256'], MEDIA.boot.digest(splash))
            self.assertEqual(first['boot_script_sha256'],
                             hashlib.sha256(MEDIA.boot_script.build_fit()).hexdigest())
            self.assertTrue(first['boot_contract']['boot_script']['boot_splash']['enabled'])
            self.assertIn('/splash.rbf', first['paths'])

            device = str(root / 'splash-first.img') + '@@1048576'
            extracted_splash = root / 'extracted-splash.rbf'
            extracted_script = root / 'extracted-boot.scr.uimg'
            MEDIA.media.run('mcopy', '-i', device, '::/splash.rbf', extracted_splash)
            MEDIA.media.run('mcopy', '-i', device, '::/boot.scr.uimg', extracted_script)
            self.assertEqual(extracted_splash.read_bytes(), splash.read_bytes())
            self.assertEqual(extracted_script.read_bytes(), MEDIA.boot_script.build_fit())

            # Tampering /splash.rbf on FAT must fail verify().
            tampered_splash = root / 'tampered.rbf'
            tampered_splash.write_bytes(b'tampered splash payload')
            MEDIA.media.run('mcopy', '-o', '-i', device, tampered_splash, '::/splash.rbf')
            with self.assertRaisesRegex(ValueError, 'FAT payload differs: /splash.rbf'):
                MEDIA.verify(root / 'splash-first.img', splash_inputs, self.vendor)

            # Restoring splash.rbf and reverting boot.scr.uimg to stock must fail verify().
            MEDIA.media.run('mcopy', '-o', '-i', device, splash, '::/splash.rbf')
            MEDIA.media.run('mcopy', '-o', '-i', device, self.boot / 'boot.scr.uimg', '::/boot.scr.uimg')
            with self.assertRaisesRegex(ValueError, 'FAT payload differs: /boot.scr.uimg'):
                MEDIA.verify(root / 'splash-first.img', splash_inputs, self.vendor)

    def test_existing_file_is_preserved_and_no_payload_can_select_another_board(self):
        with tempfile.TemporaryDirectory(dir=self.root) as temporary:
            root = Path(temporary);image = root / 'card.img';image.write_bytes(b'preserve')
            with self.assertRaisesRegex(ValueError, 'already exists'):
                MEDIA.assemble(image, self.inputs, self.vendor)
            self.assertEqual(image.read_bytes(), b'preserve')
            with self.assertRaisesRegex(ValueError, 'selected board'):
                appliance_media.reconstruct(root, self.inputs, {'board':'de10-nano'}, None, board='de25-nano')


if __name__ == '__main__':
    unittest.main()

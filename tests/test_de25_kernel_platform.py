import difflib
import hashlib
import json
import os
from pathlib import Path
import platform as host_platform
import shutil
import subprocess
import tempfile
import unittest
from unittest import mock

from scripts import de25_kernel_platform as platform


def sha(data):
    return hashlib.sha256(data.encode()).hexdigest()


@unittest.skipUnless(shutil.which('cc') and host_platform.system() == 'Linux', 'Linux C compiler required')
class UserspaceOwnerCheckTests(unittest.TestCase):
    def test_native_cli_refuses_before_opening_a_device(self):
        with tempfile.TemporaryDirectory() as temp:
            binary = Path(temp) / 'owner_unconfigured'
            source = platform.ROOT / platform.PROFILE / 'owner_unconfigured.c'
            subprocess.run(['cc', '-std=c11', '-O2', '-Wall', '-Wextra', '-Werror',
                            '-o', str(binary), str(source)], check=True, capture_output=True)
            cases = [([], 'usage:'), (['--boot-id', 'bad'], 'invalid expected boot UUID')]
            if host_platform.machine() != 'aarch64' or os.uname().release != platform.RELEASE:
                cases.append((['--boot-id', '00000000-0000-4000-8000-000000000001'],
                              'requires the AArch64 owner-candidate board kernel'))
            for args, message in cases:
                with self.subTest(args=args):
                    result = subprocess.run([str(binary), *args], capture_output=True, text=True, timeout=5)
                    self.assertEqual(result.returncode, 1)
                    self.assertIn(message, result.stderr)
                    self.assertNotIn('USERSPACE_PASS', result.stdout)


class KernelPlatformTests(unittest.TestCase):
    def fixture(self, root):
        kernel, profile = root / 'kernel', root / 'profile'
        kernel.mkdir()
        profile.mkdir()
        before, after = 'first\nold\nlast\n', 'first\nprotected\nlast\n'
        (kernel / 'supplier.c').write_text(before)
        patch = ''.join(difflib.unified_diff(before.splitlines(True), after.splitlines(True),
                                           fromfile='a/supplier.c', tofile='b/supplier.c'))
        (profile / 'permanent-suppliers.patch').write_text(patch)
        record = {'format': 1, 'kernel_revision': platform.dep.selected_lock()['revision'],
                  'patch_sha256': sha(patch), 'unchanged_supplier_sources': {},
                  'files': {'supplier.c': {'before_sha256': sha(before), 'after_sha256': sha(after)}}}
        (profile / 'source.json').write_text(json.dumps(record))
        return kernel, profile, record, before, after

    def test_patch_authenticates_entire_input_and_exact_result(self):
        with tempfile.TemporaryDirectory() as temp:
            kernel, profile, _, _, after = self.fixture(Path(temp))
            platform.apply_profile(kernel, profile)
            self.assertEqual((kernel / 'supplier.c').read_text(), after)
            with self.assertRaisesRegex(ValueError, 'supplier input differs'):
                platform.apply_profile(kernel, profile)

    def test_changed_source_or_patch_refuses_before_mutation(self):
        for change in ('source', 'patch'):
            with self.subTest(change=change), tempfile.TemporaryDirectory() as temp:
                kernel, profile, _, before, _ = self.fixture(Path(temp))
                if change == 'source':
                    before += 'unrelated edit\n'
                    (kernel / 'supplier.c').write_text(before)
                else:
                    (profile / 'permanent-suppliers.patch').write_text('corrupt\n')
                with self.assertRaises(ValueError):
                    platform.apply_profile(kernel, profile)
                self.assertEqual((kernel / 'supplier.c').read_text(), before)

    def test_bad_result_hash_is_never_reported_as_success(self):
        with tempfile.TemporaryDirectory() as temp:
            kernel, profile, record, _, after = self.fixture(Path(temp))
            record['files']['supplier.c']['after_sha256'] = '0' * 64
            (profile / 'source.json').write_text(json.dumps(record))
            with self.assertRaisesRegex(ValueError, 'supplier result differs'):
                platform.apply_profile(kernel, profile)
            # This is a private failed output, not a transaction on shared source.
            self.assertEqual((kernel / 'supplier.c').read_text(), after)

    def test_new_supplier_file_requires_absence_before_any_patch(self):
        for collision in (None, 'file', 'symlink'):
            with self.subTest(collision=collision), tempfile.TemporaryDirectory() as temp:
                kernel, profile, record, before, _ = self.fixture(Path(temp))
                patch = profile / 'permanent-suppliers.patch'
                patch.write_text(patch.read_text() + ''.join(difflib.unified_diff(
                    [], ['new header\n'], fromfile='/dev/null', tofile='b/new.h')))
                record['patch_sha256'] = sha(patch.read_text())
                record['files']['new.h'] = {'before_sha256': None,
                                             'after_sha256': sha('new header\n')}
                (profile / 'source.json').write_text(json.dumps(record))
                if collision == 'file':
                    (kernel / 'new.h').write_text('foreign file\n')
                elif collision == 'symlink':
                    (kernel / 'new.h').symlink_to(kernel / 'missing')
                if collision:
                    with self.assertRaisesRegex(ValueError, 'supplier input differs: new.h'):
                        platform.apply_profile(kernel, profile)
                    self.assertEqual((kernel / 'supplier.c').read_text(), before)
                else:
                    platform.apply_profile(kernel, profile)
                    self.assertEqual((kernel / 'new.h').read_text(), 'new header\n')

    def test_containment_is_explicit_and_bound_to_actual_configuration(self):
        text = ''.join('CONFIG_'+n+'=y\n' for n in platform.ENABLED)
        text += 'CONFIG_LOCALVERSION="-fes-de25-owner"\n'
        enabled = text + 'CONFIG_FES_DE25_SDM_CONTAINMENT=y\n'
        platform.verify_config(text)
        platform.verify_config(enabled, sdm_containment=True)
        for data, mode in ((enabled, False), (text, True),
                           (enabled.replace('CONTAINMENT=y', 'CONTAINMENT=m'), True),
                           (enabled+'CONFIG_FES_DE25_SDM_CONTAINMENT=y\n', True)):
            with self.subTest(mode=mode), self.assertRaisesRegex(ValueError, 'SDM containment'):
                platform.verify_config(data, sdm_containment=mode)
        self.assertFalse(platform.containment_mode({}))
        self.assertTrue(platform.containment_mode({'sdm_containment_enabled': True}))
        for value in (1, 'true', None):
            with self.subTest(value=value), self.assertRaises(ValueError):
                platform.containment_mode({'sdm_containment_enabled': value})

    def test_containment_refuses_every_other_service_client_including_modules(self):
        ordinary = ''.join('CONFIG_'+n+'=y\n' for n in platform.ENABLED)
        ordinary += 'CONFIG_LOCALVERSION="-fes-de25-owner"\n'
        enabled = ordinary + 'CONFIG_FES_DE25_SDM_CONTAINMENT=y\n'
        for name in platform.CONTAINMENT_EXCLUDED:
            for value in ('y', 'm'):
                with self.subTest(name=name, value=value):
                    # Ordinary builds retain the stock choices.
                    platform.verify_config(ordinary+'CONFIG_'+name+'='+value+'\n')
                    with self.assertRaisesRegex(ValueError, 'exclusive FPGA service: '+name):
                        platform.verify_config(enabled+'CONFIG_'+name+'='+value+'\n',
                                               sdm_containment=True)
        platform.verify_config(enabled+''.join('# CONFIG_'+n+' is not set\n'
                                              for n in platform.CONTAINMENT_EXCLUDED),
                               sdm_containment=True)

    def test_modular_owner_or_test_hooks_cannot_pass_config_verification(self):
        text = ''.join('CONFIG_' + n + '=y\n' for n in platform.ENABLED)
        text += ''.join('# CONFIG_' + n + ' is not set\n' for n in platform.DISABLED)
        text += 'CONFIG_LOCALVERSION="-fes-de25-owner"\n'
        platform.verify_config(text)
        platform.verify_config(text.replace('# CONFIG_FES_DE25_DMA_KUNIT_TEST is not set\n', ''))
        for changed in (text.replace('CONFIG_FES_DE25_DMA=y', 'CONFIG_FES_DE25_DMA=m'),
                        text.replace('CONFIG_OF=y', 'CONFIG_OF=m'),
                        text.replace('CONFIG_DYNAMIC_DEBUG=y\n', ''),
                        text.replace('# CONFIG_FES_DE25_DMA_KUNIT_TEST is not set',
                                     'CONFIG_FES_DE25_DMA_KUNIT_TEST=y')):
            with self.assertRaises(ValueError):
                platform.verify_config(changed)

    def test_usb_bluetooth_and_input_require_builtins_in_the_owner_image(self):
        text = ''.join('CONFIG_' + n + '=y\n' for n in platform.ENABLED)
        text += 'CONFIG_LOCALVERSION="-fes-de25-owner"\n'
        platform.verify_config(text)
        for name in ('RFKILL', 'BT', 'BT_HCIBTUSB', 'BT_RTL', 'BT_HIDP', 'UHID', 'INPUT_UINPUT'):
            with self.subTest(setting=name), self.assertRaisesRegex(ValueError, name):
                platform.verify_config(text.replace('CONFIG_'+name+'=y\n', 'CONFIG_'+name+'=m\n'))

    def test_new_builds_require_pads_drives_and_fuse_but_kept_kernels_stay_valid(self):
        kept = ''.join('CONFIG_' + n + '=y\n' for n in platform.ENABLED)
        kept += 'CONFIG_LOCALVERSION="-fes-de25-owner"\n'
        kept += 'CONFIG_LEDS_CLASS_MULTICOLOR=m\n# CONFIG_HID_PLAYSTATION is not set\nCONFIG_FUSE_FS=m\n'
        kept += '# CONFIG_EXFAT_FS is not set\n# CONFIG_INPUT_JOYSTICK is not set\n# CONFIG_HID_NINTENDO is not set\n'
        platform.verify_config(kept)
        with self.assertRaisesRegex(ValueError, 'LEDS_CLASS_MULTICOLOR'):
            platform.verify_new_build_settings(kept)
        built = ''.join('CONFIG_' + n + '=y\n' for n in platform.NEW_BUILD_ONLY)
        platform.verify_new_build_settings(built)
        for name in ('EXFAT_FS', 'USB_UAS', 'NLS_UTF8', 'JOYSTICK_XPAD', 'JOYSTICK_XPAD_LEDS', 'HID_NINTENDO', 'HID_SONY'):
            self.assertIn(name, platform.NEW_BUILD_ONLY)
        self.assertEqual(len(platform.NEW_BUILD_ONLY), len(set(platform.NEW_BUILD_ONLY)))
        self.assertFalse(set(platform.NEW_BUILD_ONLY) & {*platform.ENABLED, *platform.DISABLED,
                                                         *platform.CONTAINMENT_EXCLUDED})
        for name in platform.NEW_BUILD_ONLY:
            with self.subTest(setting=name), self.assertRaisesRegex(ValueError, 'missing: ' + name + '$'):
                platform.verify_new_build_settings(built.replace('CONFIG_'+name+'=y\n', '# CONFIG_'+name+' is not set\n'))
        for name in platform.NEW_BUILD_ONLY:
            with self.subTest(setting=name), self.assertRaisesRegex(ValueError, name):
                platform.verify_new_build_settings(built.replace('CONFIG_'+name+'=y\n', 'CONFIG_'+name+'=m\n'))

    def test_static_kernel_mode_is_explicit_builtin_and_receipt_bound(self):
        text = ''.join('CONFIG_'+n+'=y\n' for n in platform.ENABLED)
        text += 'CONFIG_LOCALVERSION="-fes-de25-owner"\n'
        platform.verify_config(text)
        enabled = text + 'CONFIG_FES_DE25_STATIC_EXPANSION=y\n'
        platform.verify_config(enabled, True)
        for data, mode in ((enabled, False), (text, True),
                           (enabled.replace('EXPANSION=y', 'EXPANSION=m'), True),
                           (enabled+'CONFIG_FES_DE25_STATIC_EXPANSION=y\n', True)):
            with self.subTest(mode=mode), self.assertRaisesRegex(ValueError, 'static-expansion'):
                platform.verify_config(data, mode)
        self.assertFalse(platform.static_expansion_mode({}))
        self.assertTrue(platform.static_expansion_mode({
            'static_expansion_enabled': True,
            'static_expansion_contract': platform.STATIC_CONTRACT,
            'hdmi_pr_shell_contract': platform.PERSISTENT_SHELL_CONTRACT}))
        for record in ({'static_expansion_enabled': True},
                       {'static_expansion_enabled': True, 'static_expansion_contract': platform.STATIC_CONTRACT},
                       {'static_expansion_enabled': True, 'static_expansion_contract': platform.STATIC_CONTRACT, 'hdmi_pr_shell_contract': 'wrong'},
                       {'static_expansion_enabled': 1},
                       {'static_expansion_enabled': 'true'},
                       {'static_expansion_enabled': False, 'static_expansion_contract': platform.STATIC_CONTRACT},
                       {'static_expansion_enabled': False, 'hdmi_pr_shell_contract': platform.PERSISTENT_SHELL_CONTRACT}):
            with self.subTest(record=record), self.assertRaisesRegex(ValueError, 'static-expansion'):
                platform.static_expansion_mode(record)

    def test_main_defaults_static_expansion_on_and_propagates_override_inside(self):
        cases = (
            ([], True, '--static-expansion'),
            (['--static-expansion'], True, '--static-expansion'),
            (['--no-static-expansion'], False, '--no-static-expansion'),
        )
        for extra, expected_enabled, expected_flag in cases:
            with self.subTest(extra=extra), tempfile.TemporaryDirectory() as temp:
                root = Path(temp)
                cache = root / 'cache.git'
                image = root / 'image'
                image.mkdir()
                (image / 'vendor-boot').mkdir()
                (image / 'aarch64-sdk.tar.gz').write_bytes(b'sdk')
                (image / 'vendor-boot/Image').write_bytes(b'vendor')
                (root / 'scripts').mkdir()
                (root / 'scripts/de25_kernel_platform.py').write_bytes(b'# fixture\n')
                output = root / 'out'
                lock = {
                    'revision': 'b' * 40,
                    'sdk_sha256': hashlib.sha256(b'sdk').hexdigest(),
                    'vendor_image_sha256': hashlib.sha256(b'vendor').hexdigest(),
                    'vendor_config_sha256': hashlib.sha256(b'cfg').hexdigest(),
                }
                lane = mock.Mock()
                lane.snapshot.return_value = ('c' * 40, root)
                with mock.patch.object(platform.dep, 'selected_lock', return_value=lock), \
                        mock.patch.object(platform.dep, 'fetch_kernel', return_value=cache), \
                        mock.patch.object(platform.dep, 'image_builder', return_value=lane), \
                        mock.patch.object(platform.dep, 'config_from_image', return_value=b'cfg'), \
                        mock.patch.object(platform.dep, 'extract_kernel'), \
                        mock.patch.object(platform.dep, 'locked_builder', return_value='sha256:builder'), \
                        mock.patch.object(platform.sources, 'source_digests', return_value={}), \
                        mock.patch.object(platform.shutil, 'disk_usage', return_value=mock.Mock(free=50 << 30)), \
                        mock.patch.object(platform, 'run_container') as run_container:
                    rc = platform.main(['--cache', str(cache), '--image-output', str(image),
                                        '--output', str(output), *extra])
                self.assertEqual(rc, 0)
                inputs = json.loads((output / 'inputs.json').read_text())
                self.assertIs(inputs['static_expansion_enabled'], expected_enabled)
                command = run_container.call_args.args[0]
                self.assertIn(expected_flag, command)
                opposite = '--no-static-expansion' if expected_flag == '--static-expansion' else '--static-expansion'
                self.assertNotIn(opposite, command)


class OwnerFragmentTests(unittest.TestCase):
    GENERATED = platform.ROOT / 'image/kernel/de25-dma/generated'

    def test_owner_has_both_blocks_and_a_pool_inside_the_firewall_region(self):
        fragment = platform.owner_fragment(self.GENERATED)
        self.assertIn('reg = <0 0x20010200 0 0x100>, <0 0x20010400 0 0x40>;', fragment)
        self.assertIn('memory-region = <&fes_de25_window_pool>;', fragment)
        self.assertIn('compatible = "fes,de25-window-pool";', fragment)
        self.assertNotIn('shared-dma-pool', fragment)
        self.assertNotIn('reusable', fragment)
        self.assertNotIn('no-map', fragment)
        self.assertNotIn('dma-coherent', fragment)
        first, end = platform.WINDOW_POOL_RANGE
        self.assertIn('alloc-ranges = <0 0x%x 0 0x%x>;' % (first, end - first), fragment)
        # Inside region 0 of the F2SDRAM firewall, above the service buffer.
        self.assertGreaterEqual(first, 0x82000000)
        self.assertLessEqual(end, 0xc0000000)
        self.assertEqual(platform.WINDOW_POOL_BYTES, 0x10000000)

    def test_missing_window_constant_refuses(self):
        with tempfile.TemporaryDirectory() as temp:
            for name in ('fes_de25_scanout.h', 'fes_de25_hps_window.h'):
                shutil.copy(self.GENERATED / name, Path(temp) / name)
            header = Path(temp) / 'fes_de25_hps_window.h'
            header.write_text(header.read_text().replace('FES_DE25_HPS_WINDOW_CONTROL_SPAN', 'X'))
            with self.assertRaisesRegex(ValueError, 'CONTROL_SPAN'):
                platform.owner_fragment(temp)

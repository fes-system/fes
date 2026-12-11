"""Tests for the locked DE25 Agilex 5 BL31 PR isolation FIT bundle."""
import json
from pathlib import Path
import tempfile
import unittest
from unittest import mock

from scripts import de25_pr_bl31_fix as pr_fix
from scripts import de25_sdm_diagnostic as sdm_diag
from tests.test_de25_sdm_diagnostic import fixture as base_fixture


def fixture():
    stock, firmware, elf, lock = base_fixture()
    lock['classification'] = 'de25-pr-isolation-fix'
    patched = sdm_diag.patch_fit(stock, firmware, lock)
    lock['patched_fit_sha256'] = pr_fix.sha(patched)
    return stock, firmware, elf, lock


class SourceAndLockTests(unittest.TestCase):
    def test_committed_profile_and_lock_authenticate(self):
        lock = pr_fix.load_lock()
        self.assertEqual(lock['terasic_revision'], '580dcb5c4e10aa7daff2bf69d493c076a6d3e665')
        self.assertFalse(lock['production_admission'])

    def test_apply_source_patch_guards_partial_config_and_rejects_mismatch(self):
        prefix = b'// header\n'
        suffix = b'\n// footer\n'
        source_before = prefix + pr_fix._OLD_BLOCK + suffix
        expected_after = prefix + pr_fix._NEW_BLOCK + suffix
        lock = {
            'source_before_sha256': pr_fix.sha(source_before),
            'source_after_sha256': pr_fix.sha(expected_after),
        }
        self.assertEqual(pr_fix.apply_source_patch(source_before, lock), expected_after)

        with self.assertRaisesRegex(ValueError, 'locked Terasic revision'):
            pr_fix.apply_source_patch(source_before + b' ', lock)

        no_block = b'// no isolation block here\n'
        bad_lock = {'source_before_sha256': pr_fix.sha(no_block), 'source_after_sha256': lock['source_after_sha256']}
        with self.assertRaisesRegex(ValueError, 'one Agilex 5 SDM isolation block'):
            pr_fix.apply_source_patch(no_block, bad_lock)


class BundleTests(unittest.TestCase):
    def setup_fixture(self, root):
        stock, firmware, elf, lock = fixture()
        profile = root / 'profile'
        profile.mkdir()
        patch = (pr_fix.PROFILE / 'agilex5-pr-skip-isolation.patch').read_bytes()
        lock['patch_sha256'] = pr_fix.sha(patch)
        (profile / 'agilex5-pr-skip-isolation.patch').write_bytes(patch)
        (profile / 'firmware.lock.json').write_text(json.dumps(lock) + '\n')
        paths = []
        for name, data in [('vendor.itb', stock), ('bl31.bin', firmware), ('bl31.elf', elf)]:
            path = root / name
            path.write_bytes(data)
            paths.append(path)
        return profile, paths, lock

    def test_prepare_verify_rollback_and_two_pass_reconstruction(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            profile, paths, lock = self.setup_fixture(root)
            with mock.patch.object(pr_fix, 'PROFILE', profile):
                first = pr_fix.prepare(*paths, root / 'first')
                self.assertEqual(pr_fix.verify(root / 'first'), first)
                second = pr_fix.prepare(*paths, root / 'second')
                self.assertEqual(first, second)
                for name in pr_fix.FILES:
                    self.assertEqual((root / 'first' / name).read_bytes(),
                                     (root / 'second' / name).read_bytes())
                self.assertFalse(first['production_admission'])
                self.assertTrue(first['uboot_and_fdt_payloads_unchanged'])
                self.assertEqual(first['files']['u-boot.itb']['sha256'], lock['patched_fit_sha256'])
                self.assertEqual((root / 'first/stock-u-boot.itb').read_bytes(), paths[0].read_bytes())

    def test_patched_fit_digest_mismatch_refuses(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            profile, paths, lock = self.setup_fixture(root)
            lock['patched_fit_sha256'] = '0' * 64
            (profile / 'firmware.lock.json').write_text(json.dumps(lock) + '\n')
            with mock.patch.object(pr_fix, 'PROFILE', profile), self.assertRaisesRegex(ValueError, 'patched FIT'):
                pr_fix.prepare(*paths, root / 'output')
            self.assertFalse((root / 'output').exists())

    def test_tampered_extra_symlink_and_oversized_refuse(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            profile, paths, _ = self.setup_fixture(root)
            with mock.patch.object(pr_fix, 'PROFILE', profile):
                output = root / 'output'
                pr_fix.prepare(*paths, output)
                tampered = root / 'tampered'
                tampered.mkdir()
                for name in pr_fix.FILES:
                    (tampered / name).write_bytes((output / name).read_bytes())
                (tampered / 'u-boot.itb').write_bytes((output / 'u-boot.itb').read_bytes() + b'x')
                with self.assertRaises(ValueError):
                    pr_fix.verify(tampered)

                (output / 'unexpected').touch()
                with self.assertRaisesRegex(ValueError, 'file set'):
                    pr_fix.verify(output)
                (output / 'unexpected').unlink()
                (output / 'bl31.bin').unlink()
                (output / 'bl31.bin').symlink_to(paths[1])
                with self.assertRaises(ValueError):
                    pr_fix.verify(output)

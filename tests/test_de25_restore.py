import importlib.util
import hashlib
import tempfile
import unittest
from pathlib import Path


ROOT = Path(__file__).resolve().parents[1]
SPEC = importlib.util.spec_from_file_location('de25_restore', ROOT / 'scripts/de25_restore.py')
restore = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(restore)


class De25RestoreTests(unittest.TestCase):
    def setUp(self):
        self.baseline = {
            'schema': 1, 'kit_id': 'de25-j8g', 'serial': 'TRWU8J8G',
            'target_id': 'target-id', 'image_sha256': 'image-id', 'kit_sw': 'bundle-id',
            'boot_id': 'boot-id', 'baseline_state_sha256': 'native-hash',
        }
        self.state = {
            'kit': 'de25-j8g', 'serial': 'TRWU8J8G', 'target_id': 'target-id', 'boot_id': 'boot-id',
            'agent_health': {'ready': True}, 'agent_status': {'state': 'idle'}, 'lease': {'state': 'free'},
            'host_health': {'target': {
                'artifacts': {'image_sha256': 'image-id'},
                'software': {'active_bundle': 'bundle-id'},
            }},
            'native_readonly': 'stable', 'native_sha256': 'native-hash',
        }

    def test_matching_baseline_and_idle_free_restore_pass(self):
        result = restore.verify(self.baseline, self.state, self.state.copy())
        self.assertTrue(result['passed'], result['checks'])
        self.assertFalse(result['boot_id_changed'])
        self.assertEqual(result['boot_ids'], {'baseline': 'boot-id', 'before': 'boot-id', 'after': 'boot-id'})

    def test_wrong_serial_image_bundle_or_busy_runtime_fails(self):
        changed = self.state.copy()
        changed['serial'] = 'TRWU8CBL'
        changed['agent_status'] = {'state': 'running'}
        changed['host_health'] = {'target': {
            'artifacts': {'image_sha256': 'wrong-image'},
            'software': {'active_bundle': 'wrong-bundle'},
        }}
        result = restore.verify(self.baseline, self.state, changed)
        self.assertFalse(result['passed'])
        self.assertFalse(result['checks']['after_serial'])
        self.assertFalse(result['checks']['after_image'])
        self.assertFalse(result['checks']['after_bundle'])
        self.assertFalse(result['checks']['after_runtime_idle'])

    def test_native_state_must_match_prestate_and_baseline(self):
        before = self.state.copy()
        before['native_sha256'] = 'unexpected'
        result = restore.verify(self.baseline, before, self.state)
        self.assertFalse(result['passed'])
        self.assertFalse(result['checks']['native_state_matches_baseline'])
        self.assertFalse(result['checks']['native_state_hash_unchanged'])

    def test_missing_baseline_identity_is_rejected(self):
        with self.assertRaises(ValueError):
            restore.verify({'schema': 1}, self.state, self.state)

    def test_recorded_serial_reboot_allows_only_new_boot_identity(self):
        before, after, receipt = self.reboot_states('boot-id')
        result = restore.verify(self.baseline, before, after, receipt)
        self.assertTrue(result['passed'], result['checks'])
        self.assertTrue(result['checks']['serial_recovery_receipt'])
        self.assertTrue(result['checks']['native_state_unchanged'])
        self.assertTrue(result['boot_id_changed'])

    def card_receipt_baseline(self, directory, base_image='image-id', digest=None):
        receipt = Path(directory) / 'verdict.json'
        receipt.write_text('{"verdict": "CARD_READY", "base_image": "%s"}' % base_image)
        baseline = dict(self.baseline)
        baseline['image_identity'] = {
            'kind': 'card-receipt', 'receipt': str(receipt),
            'receipt_sha256': digest or hashlib.sha256(receipt.read_bytes()).hexdigest(),
        }
        return baseline

    def direct_root_state(self):
        state = self.state.copy()
        state['host_health'] = {'target': {'artifacts': {}, 'software': {'active_bundle': 'bundle-id'}}}
        return state

    def test_direct_root_card_without_receipt_fails_the_image_check(self):
        state = self.direct_root_state()
        result = restore.verify(self.baseline, state, state)
        self.assertFalse(result['passed'])
        self.assertFalse(result['checks']['before_image'])
        self.assertNotIn('image_card_receipt', result['checks'])

    def test_direct_root_card_passes_with_its_card_build_receipt(self):
        with tempfile.TemporaryDirectory() as directory:
            baseline = self.card_receipt_baseline(directory)
            state = self.direct_root_state()
            result = restore.verify(baseline, state, state)
        self.assertTrue(result['passed'], result['checks'])
        self.assertTrue(result['checks']['image_card_receipt'])

    def test_card_receipt_must_match_its_digest_and_name_the_record_image(self):
        state = self.direct_root_state()
        with tempfile.TemporaryDirectory() as directory:
            for baseline in (self.card_receipt_baseline(directory, digest='0' * 64),
                             self.card_receipt_baseline(directory, base_image='other-image')):
                result = restore.verify(baseline, state, state)
                self.assertFalse(result['passed'])
                self.assertFalse(result['checks']['image_card_receipt'])
                self.assertFalse(result['checks']['after_image'])
            baseline = self.card_receipt_baseline(directory)
            Path(baseline['image_identity']['receipt']).unlink()
            self.assertFalse(restore.verify(baseline, state, state)['passed'])

    def test_card_receipt_never_excuses_a_different_reported_image(self):
        changed = self.state.copy()
        changed['host_health'] = {'target': {
            'artifacts': {'image_sha256': 'wrong-image'}, 'software': {'active_bundle': 'bundle-id'},
        }}
        with tempfile.TemporaryDirectory() as directory:
            baseline = self.card_receipt_baseline(directory)
            result = restore.verify(baseline, changed, changed)
        self.assertFalse(result['passed'])
        self.assertTrue(result['checks']['image_card_receipt'])
        self.assertFalse(result['checks']['before_image'])

    def test_malformed_image_identity_is_rejected(self):
        baseline = dict(self.baseline)
        baseline['image_identity'] = {'kind': 'trust-me'}
        with self.assertRaises(ValueError):
            restore.verify(baseline, self.state, self.state)

    @staticmethod
    def set_native(state, text):
        state['native_readonly'] = text
        state['native_sha256'] = hashlib.sha256(text.encode()).hexdigest()

    def reboot_states(self, before_id):
        before = self.state.copy()
        before['boot_id'] = before_id
        self.set_native(before, f'boot_id={before_id}\n\nkernel=6.1\nroot=ro\n')
        after = self.state.copy()
        after['boot_id'] = 'new-boot-id'
        self.set_native(after, 'boot_id=new-boot-id\n\nkernel=6.1\nroot=ro\n')
        baseline_native = 'boot_id=boot-id\n\nkernel=6.1\nroot=ro\n'
        self.baseline['baseline_state_sha256'] = hashlib.sha256(baseline_native.encode()).hexdigest()
        receipt = {
            'schema': 1, 'serial': 'TRWU8J8G',
            'device': '/dev/serial/by-id/usb-TERASIC_DE25-Nano_TRWU8J8G-if02-port0',
            'command': 'serial-sysrq-break-b', 'linux_boot_seen': True,
            'before_boot_id': before_id, 'after_boot_id': 'new-boot-id',
            'target_id': 'target-id',
        }
        return before, after, receipt

    def test_serial_reboot_after_stale_baseline_boot_is_verified(self):
        before, after, receipt = self.reboot_states('already-rebooted')
        result = restore.verify(self.baseline, before, after, receipt)
        self.assertTrue(result['passed'], result['checks'])
        plain = restore.verify(self.baseline, before, before)
        self.assertTrue(plain['passed'], plain['checks'])
        self.assertTrue(plain['boot_id_changed'])

    def test_recovery_does_not_hide_existing_or_new_native_drift(self):
        before, after, receipt = self.reboot_states('already-rebooted')
        self.set_native(before, before['native_readonly'].replace('root=ro', 'root=rw'))
        self.set_native(after, after['native_readonly'].replace('root=ro', 'root=rw'))
        result = restore.verify(self.baseline, before, after, receipt)
        self.assertFalse(result['passed'])
        self.assertFalse(result['checks']['native_state_matches_baseline'])
        self.assertTrue(result['checks']['native_state_unchanged'])
        before, after, receipt = self.reboot_states('already-rebooted')
        self.set_native(after, after['native_readonly'].replace('root=ro', 'root=rw'))
        self.assertFalse(restore.verify(self.baseline, before, after, receipt)['passed'])

    def test_recovery_receipt_must_bind_before_after_and_board(self):
        before, after, receipt = self.reboot_states('already-rebooted')
        for field, wrong in (
            ('schema', 2), ('serial', 'other'), ('device', '/dev/ttyUSB0'),
            ('command', 'other'), ('linux_boot_seen', False),
            ('before_boot_id', 'boot-id'), ('after_boot_id', 'wrong'),
            ('target_id', 'other'),
        ):
            with self.subTest(field=field):
                invalid = {**receipt, field: wrong}
                result = restore.verify(self.baseline, before, after, invalid)
                self.assertFalse(result['passed'])
                self.assertFalse(result['checks']['serial_recovery_receipt'])
        self.assertFalse(restore.verify(self.baseline, before, after, {})['passed'])

    def test_recovery_requires_one_matching_boot_field_and_correct_snapshot_hash(self):
        for bad in (
            'root=ro\n',
            'boot_id=wrong\nroot=ro\n',
            'boot_id=already-rebooted\nboot_id=already-rebooted\nroot=ro\n',
            'boot_id=already-rebooted extra\nroot=ro\n',
        ):
            with self.subTest(native=bad):
                before, after, receipt = self.reboot_states('already-rebooted')
                self.set_native(before, bad)
                self.assertFalse(restore.verify(self.baseline, before, after, receipt)['passed'])
        before, after, receipt = self.reboot_states('already-rebooted')
        before['native_sha256'] = 'forged'
        self.assertFalse(restore.verify(self.baseline, before, after, receipt)['passed'])
        before, after, receipt = self.reboot_states('already-rebooted')
        after['native_sha256'] = 'forged'
        self.assertFalse(restore.verify(self.baseline, before, after, receipt)['passed'])

    def test_serial_reboot_without_boot_observation_fails(self):
        receipt = {
            'schema': 1, 'serial': 'TRWU8J8G',
            'device': '/dev/serial/by-id/usb-TERASIC_DE25-Nano_TRWU8J8G-if02-port0',
            'command': 'serial-sysrq-break-b', 'linux_boot_seen': False,
            'before_boot_id': 'boot-id', 'after_boot_id': 'new-boot-id',
            'target_id': 'target-id',
        }
        after = self.state.copy()
        after['boot_id'] = 'new-boot-id'
        result = restore.verify(self.baseline, self.state, after, receipt)
        self.assertFalse(result['passed'])
        self.assertFalse(result['checks']['serial_recovery_receipt'])


    def gate_receipt(self, receipt):
        return {
            'schema': 1, 'serial': 'TRWU8J8G', 'command': 'de25-image-gate',
            'before_boot_id': receipt['before_boot_id'], 'after_boot_id': receipt['after_boot_id'],
            'target_id': 'target-id', 'final_image_sha256': 'image-id',
        }

    def test_image_gate_receipt_allows_only_new_boot_on_baseline_image(self):
        before, after, receipt = self.reboot_states('boot-id')
        gate = self.gate_receipt(receipt)
        result = restore.verify(self.baseline, before, after, gate)
        self.assertTrue(result['passed'], result['checks'])
        self.assertTrue(result['checks']['image_gate_receipt'])
        self.assertNotIn('serial_recovery_receipt', result['checks'])
        self.assertTrue(result['boot_id_changed'])
        for field, wrong in (
            ('schema', 2), ('serial', 'TRWU8CBL'), ('target_id', 'other'),
            ('before_boot_id', 'boot-x'), ('after_boot_id', 'wrong'),
            ('final_image_sha256', 'other-image'),
        ):
            with self.subTest(field=field):
                result = restore.verify(self.baseline, before, after, {**gate, field: wrong})
                self.assertFalse(result['passed'])
                self.assertFalse(result['checks']['image_gate_receipt'])

    def test_image_gate_receipt_does_not_hide_wrong_image_or_native_drift(self):
        before, after, receipt = self.reboot_states('boot-id')
        gate = self.gate_receipt(receipt)
        wrong = {**after, 'host_health': {'target': {
            'artifacts': {'image_sha256': 'trial-image'},
            'software': {'active_bundle': 'bundle-id'},
        }}}
        self.assertFalse(restore.verify(self.baseline, before, wrong, gate)['passed'])
        self.set_native(after, after['native_readonly'].replace('root=ro', 'root=rw'))
        self.assertFalse(restore.verify(self.baseline, before, after, gate)['passed'])

    def native_body(self, boot):
        return (f'boot_id={boot}\nkernel=6.1\nmac=02:69:84:5a:00:43\nmounts\n'
                '/dev/mmcblk0p2 / ext4 ro 0 0\n/dev/mmcblk0p1 /media/fat vfat rw 0 0\n')

    def substantive_pair(self, before_boot='boot-id', after_boot='new-boot-id', after_text=None):
        before = self.state.copy()
        before['boot_id'] = before_boot
        self.set_native(before, self.native_body(before_boot))
        after = self.state.copy()
        after['boot_id'] = after_boot
        self.set_native(after, after_text if after_text is not None else self.native_body(after_boot))
        self.baseline['baseline_state_sha256'] = hashlib.sha256(self.native_body('boot-id').encode()).hexdigest()
        return before, after

    def test_reboot_during_a_normal_run_passes_and_records_the_boot_change(self):
        before, after = self.substantive_pair()
        result = restore.verify(self.baseline, before, after)
        self.assertTrue(result['passed'], result['checks'])
        self.assertTrue(result['boot_id_changed'])
        self.assertEqual(result['boot_ids'], {
            'baseline': 'boot-id', 'before': 'boot-id', 'after': 'new-boot-id',
        })
        for name in ('before_boot_id', 'after_boot_id', 'native_state_matches_baseline',
                     'native_state_unchanged', 'native_state_hash_unchanged',
                     'after_kit', 'after_serial', 'after_target_id', 'after_image', 'after_bundle',
                     'after_ready', 'after_runtime_idle', 'after_lease_free'):
            self.assertTrue(result['checks'][name], name)
        self.assertNotEqual(before['native_sha256'], after['native_sha256'])

    def test_reboot_already_present_before_the_run_passes(self):
        before, after = self.substantive_pair('already-rebooted', 'already-rebooted')
        result = restore.verify(self.baseline, before, after)
        self.assertTrue(result['passed'], result['checks'])
        self.assertTrue(result['boot_id_changed'])
        self.assertEqual(result['boot_ids']['before'], 'already-rebooted')
        again, later = self.substantive_pair('already-rebooted', 'second-boot')
        result = restore.verify(self.baseline, again, later)
        self.assertTrue(result['passed'], result['checks'])
        self.assertTrue(result['boot_id_changed'])

    def test_reboot_does_not_hide_real_drift(self):
        before, after = self.substantive_pair()
        cases = {
            'image': lambda state: state.update(host_health={'target': {
                'artifacts': {'image_sha256': 'wrong-image'},
                'software': {'active_bundle': 'bundle-id'},
            }}),
            'kit_sw': lambda state: state.update(host_health={'target': {
                'artifacts': {'image_sha256': 'image-id'},
                'software': {'active_bundle': 'wrong-bundle'},
            }}),
            'kernel': lambda state: self.set_native(
                state, state['native_readonly'].replace('kernel=6.1', 'kernel=6.2')),
            'mac': lambda state: self.set_native(
                state, state['native_readonly'].replace('02:69:84:5a:00:43', '02:00:00:00:00:01')),
            'mounts': lambda state: self.set_native(
                state, state['native_readonly'] + '/dev/sda1 /mnt vfat rw 0 0\n'),
            'runtime': lambda state: state.update(agent_status={'state': 'running'}),
            'lease': lambda state: state.update(lease={'state': 'held'}),
            'native_readonly': lambda state: self.set_native(
                state, state['native_readonly'].replace('ext4 ro', 'ext4 rw')),
            'kit': lambda state: state.update(kit='de25-cbl'),
            'serial': lambda state: state.update(serial='TRWU8CBL'),
            'target': lambda state: state.update(target_id='other-target'),
            'ready': lambda state: state.update(agent_health={'ready': False}),
        }
        expected = {
            'image': 'after_image', 'kit_sw': 'after_bundle', 'kernel': 'native_state_unchanged',
            'mac': 'native_state_unchanged', 'mounts': 'native_state_unchanged',
            'runtime': 'after_runtime_idle', 'lease': 'after_lease_free',
            'native_readonly': 'native_state_unchanged', 'kit': 'after_kit',
            'serial': 'after_serial', 'target': 'after_target_id', 'ready': 'after_ready',
        }
        for name, mutate in cases.items():
            with self.subTest(name=name):
                drifted = after.copy()
                mutate(drifted)
                result = restore.verify(self.baseline, before, drifted)
                self.assertFalse(result['passed'])
                self.assertFalse(result['checks'][expected[name]])
                self.assertTrue(result['boot_id_changed'])

    def test_forged_native_hash_or_boot_line_still_fails(self):
        before, after = self.substantive_pair()
        forged = after.copy()
        forged['native_readonly'] = forged['native_readonly'].replace('kernel=6.1', 'kernel=9.9')
        forged['native_sha256'] = self.baseline['baseline_state_sha256']
        result = restore.verify(self.baseline, before, forged)
        self.assertFalse(result['passed'])
        self.assertFalse(result['checks']['native_state_hash_unchanged'])
        disagreed = after.copy()
        self.set_native(disagreed, self.native_body('boot-id'))
        disagreed['boot_id'] = 'new-boot-id'
        result = restore.verify(self.baseline, before, disagreed)
        self.assertFalse(result['passed'])
        self.assertFalse(result['checks']['after_boot_id'])
        self.assertFalse(result['checks']['native_state_unchanged'])

    def test_explicit_receipt_stays_strict_when_the_reboot_would_otherwise_pass(self):
        before, after, receipt = self.reboot_states('boot-id')
        self.assertTrue(restore.verify(self.baseline, before, after)['passed'])
        bad = {**receipt, 'after_boot_id': 'wrong'}
        result = restore.verify(self.baseline, before, after, bad)
        self.assertFalse(result['passed'])
        self.assertFalse(result['checks']['serial_recovery_receipt'])
        self.assertFalse(result['checks']['after_boot_id'])
        self.assertFalse(result['checks']['before_boot_id'])


if __name__ == '__main__':
    unittest.main()

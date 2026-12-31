import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / 'scripts'))
import de25_dreamcast_framebuffer as fb
sys.path.pop(0)


class DiagnosticChecks(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        root = Path(temp.name)
        self.args = SimpleNamespace(phase='before', out=root, snapshot=root / 'snapshot',
                                    reader=root / 'reader', package='a' * 64)
        self.args.reader.write_bytes(b'reader')
        self.image = b'P6\n1280 720\n255\n' + bytes([1, 2, 3]) * (1280 * 720)
        self.caption = "FES SETUP 1 CONTROLS 2 NETWORK"
        self.package = 'a' * 64
        self.build = [1, 2, 3, 4]
        self.selectors = []
        self.select('TRWU8J8G')
        mocked = patch.object(fb.subprocess, 'run', side_effect=self.call)
        mocked.start()
        self.addCleanup(mocked.stop)

    def select(self, serial):
        self.serial = serial
        kit = fb.KITS[serial][0]
        self.baseline = dict(schema=1, serial=serial, kit_id=kit, target_id='target', image_sha256='image',
                             kit_sw='bundle', boot_id='boot', baseline_state_sha256='native-hash')
        state = dict(kit=kit, serial=serial, target_id='target', boot_id='boot',
                     agent_health={'ready': True}, agent_status={'state': 'idle'}, lease={'state': 'free'},
                     host_health={'target': {'artifacts': {'image_sha256': 'image'},
                                             'software': {'active_bundle': 'bundle'}}},
                     native_readonly='stable', native_sha256='native-hash')
        self.args.snapshot.write_text(json.dumps(state))

    def call(self, cmd, **kwargs):
        if cmd[0] == 'tesseract':
            return subprocess.CompletedProcess(cmd, 0, self.caption, '')
        self.assertEqual(cmd[0], fb.KSSH)
        self.selectors.append(cmd[1])
        self.assertIn(fb.KITS[self.serial][2], cmd[-1])
        self.assertEqual(kwargs['input'], b'reader')
        source = 'dreamcast' if self.args.phase == 'guest' else 'menu'
        meta = dict(source=source, package=self.package, build=self.build)
        return subprocess.CompletedProcess(cmd, 0, self.image, json.dumps(meta).encode())

    def check(self, phase):
        self.args.phase = phase
        return json.loads(fb.run(self.args, self.serial, self.baseline).read_text())

    def test_empty_games_tab_is_home_before_and_after_play(self):
        self.caption = ('Hold kit\nGet More\nSYSTEMS\nSettings\n'
                        'Play something and it appears here.\nSearch\nNo games here yet.\n'
                        'All\nFavourites\nRecent\nComputers\nConsoles\nHandhelds\nArcade')
        for phase in ('before', 'restore'):
            self.assertEqual(self.check(phase)['capture']['screen'], 'home')
        for missing in ('Play something and it appears here.', 'No games here yet', 'SYSTEMS', 'Favourites'):
            with self.subTest(missing=missing):
                self.assertEqual(fb.menu_label(self.caption.replace(missing, '')), 'absent')
        self.assertEqual(fb.menu_label(self.caption + '\nRoom failed: Home'), 'room_failed')

    def test_empty_games_tab_without_period_is_home_before_and_after_play(self):
        # OCR can drop the trailing period on "No games here yet.".
        self.caption = ('Hold kit\nGet More\nSYSTEMS\nSettings\n'
                        'Play something and it appears here.\nSearch\nNo games here yet\n'
                        'All\nFavourites\nRecent\nComputers\nConsoles\nHandhelds\nArcade')
        for phase in ('before', 'restore'):
            self.assertEqual(self.check(phase)['capture']['screen'], 'home')
        self.assertEqual(fb.menu_label(self.caption + '\nRoom failed: Home'), 'room_failed')

    def test_empty_games_tab_setup_banner_is_home_before_and_after_play(self):
        self.caption = ('Hold kit\nGet More\nSYSTEMS\nSettings\n'
                        'Finish setup to tell FES where your games are.\nSearch\nNo games here yet\n'
                        'All\nFavourites\nRecent\nComputers\nConsoles\nHandhelds\nArcade')
        for phase in ('before', 'restore'):
            self.assertEqual(self.check(phase)['capture']['screen'], 'home')
        for missing in ('Finish setup to tell FES where your games are', 'No games here yet', 'SYSTEMS', 'Favourites'):
            with self.subTest(missing=missing):
                self.assertEqual(fb.menu_label(self.caption.replace(missing, '')), 'absent')
        self.assertEqual(fb.menu_label(self.caption + '\nRoom failed: Home'), 'room_failed')

    def test_systems_tab_is_home_before_and_after_play(self):
        self.caption = ('Hold kit\nGet More\nFES\nGAMES\nSettings\n2\nPC COMPATIBLE\nComputers\n'
                        'Consoles\n0\nHandhelds\n0\nArcade\n0\nNo games\nUtilities\n0\n'
                        'Y Info\nB Back\nA Open\nLB/RB Tab')
        for phase in ('before', 'restore'):
            self.assertEqual(self.check(phase)['capture']['screen'], 'home')
        for missing in ('Get More', 'FES', 'Utilities', 'A Open', 'LB/RB Tab'):
            with self.subTest(missing=missing):
                self.assertEqual(fb.menu_label(self.caption.replace(missing, '')), 'absent')
        self.assertEqual(fb.menu_label(self.caption + '\nRoom failed: Home'), 'room_failed')

    def test_interleaved_diagnostics_use_independent_claims_and_live_reads(self):
        for phase in ('before', 'restore'):
            for serial in fb.KITS:
                self.select(serial)
                receipt = self.check(phase)
                self.assertEqual(receipt['capture']['serial'], serial)
                self.assertTrue(receipt['native']['passed'])
        self.assertEqual(self.selectors, ['D25', 'CBL', 'D25', 'CBL'])

    def test_a_joined_kit_is_read_from_its_restore_record(self):
        record = self.args.out / 'record.json'
        record.write_text(json.dumps(dict(serial='NET254461', kit_id='de25-461', mac='02:63:08:25:44:61')))
        reply = subprocess.CompletedProcess([], 0, self.image, json.dumps(
            dict(source='menu', package=self.package, build=self.build)).encode())
        with patch.dict(os.environ, DE25_RESTORE_BASELINE=str(record)), \
                patch.object(fb.subprocess, 'run', return_value=reply) as run:
            fb.read_frame('NET254461', b'reader', 'menu', self.args.out / 'joined')
            self.assertEqual(run.call_args.args[0][1], '461')
            self.assertIn('02:63:08:25:44:61', run.call_args.args[0][-1])
            with self.assertRaisesRegex(ValueError, 'wrong restore baseline'):
                fb.read_frame('NET254462', b'reader', 'menu', self.args.out / 'other')
            record.write_text(json.dumps(dict(serial='NET254461', kit_id='de25-461', mac='$(reboot)')))
            with self.assertRaisesRegex(ValueError, 'invalid MAC'):
                fb.read_frame('NET254461', b'reader', 'menu', self.args.out / 'bad')
            self.assertEqual(run.call_count, 1)

    def test_reject_wrong_kit_and_failed_lease_check_before_read(self):
        other = dict(self.baseline, serial='TRWU8CBL')
        with self.assertRaises(ValueError):
            fb.run(self.args, self.serial, other)
        self.check('before')
        state = json.loads(self.args.snapshot.read_text())
        state['lease']['state'] = 'active'
        self.args.snapshot.write_text(json.dumps(state))
        with self.assertRaisesRegex(ValueError, 'native'):
            self.check('restore')
        self.assertEqual(self.selectors, ['D25'])

    def test_stale_frame_error_overlay_and_changed_menu_are_rejected(self):
        self.check('before')
        self.build[0] += 1
        with self.assertRaisesRegex(ValueError, 'build'):
            self.check('restore')
        self.build[0] -= 1
        self.caption = 'FES\nHome\nRoom\nfailed'
        with self.assertRaisesRegex(ValueError, 'room error'):
            self.check('restore')
        self.caption = 'FES\nHome'
        with self.assertRaisesRegex(ValueError, 'screen'):
            self.check('restore')
        self.image = self.image[:-1]
        with self.assertRaisesRegex(ValueError, 'size'):
            self.check('restore')
        self.assertEqual(list(self.args.out.glob('*/restore-*/verified.json')), [])

    def test_guest_requires_expected_package_and_complete_ppm(self):
        self.image = b'P6\n1 1\n255\n\xff\x00\x00'
        self.assertEqual(self.check('guest')['capture']['width'], 1)
        self.package = 'b' * 64
        with self.assertRaisesRegex(ValueError, 'package'):
            self.check('guest')
        self.image = self.image[:-1]
        with self.assertRaisesRegex(ValueError, 'size'):
            self.check('guest')

    def test_setup_needs_the_header_and_two_step_tabs(self):
        header = 'FES SETUP 1 CONTROLS 2 NETWORK 3 UPDATE 4 START 5 READY'
        self.assertEqual(fb.menu_screen(header + '\nPICK UP A CONTROLLER'), 'setup')
        self.assertEqual(fb.menu_screen('SETUP\n1 CONTROLS\n2 NETWORK'), 'setup')
        self.assertIsNone(fb.menu_screen('SETUP\n1 CONTROLS'))
        self.assertIsNone(fb.menu_screen('1 CONTROLS 2 NETWORK'))
        self.assertEqual(fb.menu_screen('FES | Library\nHome'), 'home')
        self.assertIsNone(fb.menu_screen('Continue\nSettings\nHome'))
        with self.assertRaises(ValueError):
            fb.menu_screen(header + '\nscript exceeded deadline')

    def test_first_run_setup_normal_menu_and_room_failed(self):
        setup = 'FES SETUP 1 CONTROLS 2 NETWORK 3 UPDATE'
        self.assertEqual(fb.menu_screen(setup), 'setup')
        self.assertEqual(fb.menu_label(setup), 'setup')
        self.assertEqual(fb.menu_screen('Home\n\n= FES'), 'home')
        self.assertEqual(fb.menu_screen('FES | Library\nB home GUIDE settings'), 'home')
        self.assertEqual(fb.menu_label('Room failed: Controllers'), 'room_failed')
        self.assertEqual(fb.menu_label('Home\n= FES\nRoom\nfailed: Home'), 'room_failed')
        with self.assertRaisesRegex(ValueError, 'room error'):
            fb.menu_screen('Room failed: Controllers\n' + setup)
        self.assertEqual(fb.menu_label(''), 'absent')

    def test_unready_allocation_is_not_retried(self):
        calls = []

        def fake(cmd, **kwargs):
            calls.append(cmd[0])
            if cmd[0] == fb.KSSH:
                err = b'DE25 MENU cannot share an unready allocation\n'
                return subprocess.CompletedProcess(cmd, 1, b'', err)
            raise AssertionError(cmd)

        with patch.object(fb.subprocess, 'run', side_effect=fake), \
                self.assertRaisesRegex(ValueError, 'unready allocation'):
            fb.capture_menu(self.serial, b'reader', self.args.out)
        self.assertEqual(calls, [fb.KSSH])

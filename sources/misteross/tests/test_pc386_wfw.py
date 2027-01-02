# SPDX-License-Identifier: MIT
"""pc386 Windows corpus checks (scripts/pc386_wfw.py, sim_fes_pc386.py's wfw
suite and pc386_wfw_kit_acceptance.py's goal logic) on synthetic frames:
no Windows bytes or pictures."""
import tempfile
import unittest
from pathlib import Path
from unittest import mock

from scripts import build_pc386_game_drive as drives
from scripts import pc386_wfw as wfw
from scripts import pc386_wfw_de25 as de25
from scripts import pc386_wfw_kit_acceptance as kit
from scripts import sim_fes_pc386 as sim

GREY, WHITE, NAVY, BLACK = (195, 199, 203), (255, 255, 255), (0, 0, 170), (0, 0, 0)


class Canvas:
    def __init__(self, width=640, height=480, fill=GREY):
        self.width, self.height = width, height
        self.pixels = bytearray(bytes(fill) * (width * height))

    def box(self, x0, y0, x1, y1, colour):
        for y in range(y0, y1 + 1):
            self.pixels[(y * self.width + x0) * 3:(y * self.width + x1 + 1) * 3] = bytes(colour) * (x1 - x0 + 1)

    def caption(self, x0, y0, x1, y1, text_from, text_to):
        """A title bar with white caption 'letters' and the grey system-menu box left of it."""
        self.box(x0 - 20, y0, x0 - 1, y1, GREY)
        self.box(x0, y0, x1, y1, NAVY)
        for x in range(text_from, text_to, 9):
            self.box(x, y0 + 4, x + 5, y1 - 4, WHITE)

    def frame(self):
        return wfw.Frame(self.width, self.height, bytes(self.pixels))

    def ppm(self):
        return f'P6\n{self.width} {self.height}\n255\n'.encode() + bytes(self.pixels)


def program_manager(maximized=False, grey=GREY, navy=NAVY):
    canvas = Canvas(fill=grey)
    left, right = (0, 639) if maximized else (69, 578)
    bottom = 479 if maximized else 383
    canvas.box(left, 48 if not maximized else 0, right, bottom, grey)
    top = 0 if maximized else 52
    canvas.box(left + 2, top, left + 21, top + 17, grey)
    canvas.box(left + 22, top, right - 41, top + 17, navy)
    for x in range(left + 180, left + 300, 9):
        canvas.box(x, top + 4, x + 5, top + 13, WHITE)
    canvas.box(left + 1, top + 18, right - 1, top + 36, WHITE)  # menu bar
    for x in range(left + 20, left + 200, 50):
        canvas.box(x, top + 23, x + 25, top + 31, BLACK)  # menu titles
    canvas.box(left + 4, top + 38, right - 92, top + 238, WHITE)  # the Main group window
    canvas.box(left + 6, top + 42, left + 25, top + 59, grey)
    canvas.box(left + 26, top + 42, right - 133, top + 59, navy)
    for x in range(left + 180, left + 220, 9):
        canvas.box(x, top + 46, x + 5, top + 55, WHITE)
    return canvas


class DetectorTest(unittest.TestCase):
    def test_program_manager_with_its_group_window_is_found(self):
        found = wfw.program_manager(program_manager().frame())
        self.assertTrue(found['found'], found['reason'])
        self.assertFalse(found['maximized'])
        self.assertEqual((found['caption']['y0'], found['caption']['y1']), (52, 69))

    def test_a_maximized_program_manager_is_found(self):
        found = wfw.program_manager(program_manager(maximized=True).frame())
        self.assertTrue(found['found'], found['reason'])
        self.assertTrue(found['maximized'])

    def test_a_dialog_alone_is_not_program_manager(self):
        canvas = Canvas()
        canvas.box(160, 170, 470, 300, GREY)
        canvas.caption(181, 177, 460, 194, 260, 360)
        found = wfw.program_manager(canvas.frame())
        self.assertFalse(found['found'])
        self.assertIn('300 pixels', found['reason'])

    def test_a_window_without_a_group_window_is_not_program_manager(self):
        canvas = Canvas()
        canvas.caption(53, 27, 593, 43, 250, 380)
        canvas.box(53, 44, 593, 400, WHITE)
        self.assertFalse(wfw.program_manager(canvas.frame())['found'])

    def test_the_logo_screen_is_not_program_manager(self):
        canvas = Canvas(fill=BLACK)
        canvas.box(136, 24, 490, 448, (85, 170, 170))
        for y in range(60, 200, 30):
            canvas.box(200, y, 400, y + 20, (0, 0, 255))
        found = wfw.program_manager(canvas.frame())
        self.assertFalse(found['found'])
        self.assertFalse(wfw.text_screen(canvas.frame())['found'])

    def test_a_text_screen(self):
        canvas = Canvas(fill=BLACK)
        for row in range(5):
            canvas.box(0, row * 16, 200, row * 16 + 10, (170, 170, 170))
        self.assertTrue(wfw.text_screen(canvas.frame())['found'])
        self.assertFalse(wfw.text_screen(program_manager().frame())['found'])

    def test_a_kit_grab_is_cut_from_its_borders(self):
        source = program_manager()
        grab = Canvas(1920, 1080, BLACK)
        for y in range(1080):
            row = bytearray()
            for x in range(1440):
                at = ((y * 480 // 1080) * 640 + x * 640 // 1440) * 3
                row += source.pixels[at:at + 3]
            grab.pixels[(y * 1920 + 240) * 3:(y * 1920 + 1680) * 3] = row
        picture = wfw.picture(grab.frame())
        self.assertEqual((picture.width, picture.height), (640, 480))
        self.assertTrue(wfw.program_manager(grab.frame())['found'])

    def test_ppm_parsing_refuses_a_frame_still_being_written(self):
        data = program_manager().ppm()
        self.assertEqual(wfw.parse_ppm(data).width, 640)
        with self.assertRaises(wfw.FrameError):
            wfw.parse_ppm(data[:-100])

    def test_ms2109_profile_detects_kit_d25_colors_and_rejects_logo(self):
        d25_pm = program_manager(grey=(228, 236, 236), navy=(0, 0, 230)).frame()
        d25_max = program_manager(maximized=True, grey=(228, 236, 236), navy=(0, 0, 230)).frame()
        self.assertFalse(wfw.program_manager(d25_pm)['found'])
        self.assertTrue(wfw.program_manager(d25_pm, profile='ms2109')['found'])
        self.assertTrue(wfw.program_manager(d25_max, profile='ms2109')['maximized'])

        logo = Canvas(fill=BLACK)
        logo.box(136, 24, 490, 448, (85, 170, 170))
        for y in range(60, 200, 30):
            logo.box(200, y, 400, y + 20, (0, 0, 255))
        self.assertFalse(wfw.program_manager(logo.frame(), profile='ms2109')['found'])

        dos = Canvas(fill=BLACK)
        for row in range(5):
            dos.box(0, row * 16, 200, row * 16 + 10, (170, 170, 170))
        self.assertTrue(wfw.text_screen(dos.frame(), profile='ms2109')['found'])

        with self.assertRaises(ValueError):
            wfw.program_manager(d25_pm, profile='unknown')


class SuiteTest(unittest.TestCase):
    def test_the_watch_stops_after_two_program_manager_frames_in_a_row(self):
        with tempfile.TemporaryDirectory() as directory:
            frames, stop = Path(directory) / 'frames', Path(directory) / 'stop'
            frames.mkdir()
            logo = Canvas(fill=BLACK).ppm()
            manager = program_manager().ppm()
            (frames / 't0003.50.ppm').write_bytes(manager)
            (frames / 't0003.75.ppm').write_bytes(logo)
            (frames / 't0004.00.ppm').write_bytes(manager)
            (frames / 't0004.25.ppm').write_bytes(manager[:-10])  # being written
            watch = sim.ProgramManagerWatch(frames, stop)
            watch()
            self.assertFalse(stop.exists())
            self.assertIsNone(watch.found)
            (frames / 't0004.25.ppm').write_bytes(manager)
            watch()
            self.assertTrue(stop.exists())
            self.assertEqual(watch.found['frame'], 't0004.00.ppm')
            self.assertEqual([result['program_manager'] for result in watch.results], [True, False, True, True])

    def test_the_suite_skips_without_the_drive(self):
        with tempfile.TemporaryDirectory() as directory, mock.patch.object(drives, 'STORE', Path(directory)), \
                mock.patch.dict('os.environ', {'FES_PC386_DRIVES': directory}):
            reason = sim.wfw_drive(mock.Mock(drive=None))
        self.assertIsInstance(reason, str)
        self.assertIn('no WfW drive', reason)

    def test_a_present_drive_that_fails_its_checks_fails(self):
        with tempfile.TemporaryDirectory() as directory:
            store = Path(directory)
            (store / 'by-name').mkdir()
            image = store / ('0' * 64 + '.img')
            image.write_bytes(b'x' * 512)
            image.with_suffix('.json').write_text('{"sha256": "%s"}' % ('1' * 64))
            (store / 'by-name/wfw-msdos.img').symlink_to(image)
            with mock.patch.object(drives, 'STORE', store), \
                    mock.patch.dict('os.environ', {'FES_PC386_DRIVES': str(store)}), self.assertRaises(sim.SimError):
                sim.wfw_drive(mock.Mock(drive=None))
            with mock.patch.object(drives, 'STORE', store), \
                    mock.patch.dict('os.environ', {'FES_PC386_DRIVES': str(store)}), self.assertRaises(sim.SimError):
                sim.wfw_drive(mock.Mock(drive='nothing'))

    def report(self, end='stop-file', found=True, counters=None):
        return {'failures': [], 'end': {'reason': end, 'seconds': 5.0}, 'game_launch': {'seconds': 3.3},
                'rtl': {'stops': [], 'gaps': [], 'counters': counters or {'retired': 100, 'oracle_steps': 0,
                                                                          'protected_steps': 0}},
                'wfw': {'program_manager': {'frame': 't0005.00.ppm', 'seconds': 5.0} if found else None,
                        'frames': [{'frame': 't0005.00.ppm'}], 'launch_seconds': 3.3}}

    def test_program_manager_on_the_rtl_alone_passes(self):
        self.assertEqual(sim.wfw_failures(self.report(), 'rtl'), [])

    def test_a_run_without_program_manager_fails(self):
        failures = sim.wfw_failures(self.report(end='limit', found=False), 'rtl')
        self.assertTrue(any('did not appear' in failure for failure in failures))

    def test_oracle_steps_after_the_handover_fail(self):
        report = self.report(counters={'retired': 100, 'oracle_steps': 7, 'protected_steps': 7})
        self.assertTrue(any('oracle_steps=7' in failure for failure in sim.wfw_failures(report, 'rtl')))
        self.assertEqual(sim.wfw_failures(report, 'oracle'), [])


class CompanionRelaunchTest(unittest.TestCase):
    def test_reads_both_files_after_dos_scroll_with_the_exact_nonce(self):
        canvas = Canvas(960, 540, BLACK)
        nonce = "0O1I2Z5S8B6G"
        dos = "FESWFW DOS "
        note = "FESWFW NOTE "
        font = de25.vga_glyphs()
        for row, output in ((21, dos + nonce), (24, note + nonce)):
            for col, char in enumerate(output):
                bits = font[char]
                for dot in range(128):
                    if bits & 1 << (127 - dot):
                        x = int(120 + (col + (dot % 8 + 0.5) / 8) * 9) - 1
                        y = int((row + (dot // 8 + 0.5) / 16) * 21.6)
                        # Mimic a dim stroke in one glyph, while the rest
                        # of both lines keeps its normal contrast.
                        level = 90 if row == 24 and col == len(note) + 2 else 170
                        canvas.box(x, y, x, y, (level, level, level))
        frame = canvas.frame()
        self.assertTrue(de25.vga_line_visible(frame, dos, nonce))
        self.assertTrue(de25.vga_line_visible(frame, note, nonce))
        self.assertFalse(de25.vga_line_visible(frame, dos, "OO1I2Z5S8B6G"))
        self.assertFalse(de25.vga_line_visible(frame, note, nonce[:-1]))
        self.assertFalse(de25.vga_line_visible(frame, "FESWFW BAD ", nonce))


    def test_waits_for_dos_prompt_instead_of_a_black_boot_frame(self):
        def frame_with(line):
            canvas = Canvas(960, 540, BLACK)
            font = de25.vga_glyphs()
            for col, char in enumerate(line):
                for dot in range(128):
                    if font[char] & 1 << (127 - dot):
                        x = int(120 + (col + (dot % 8 + 0.5) / 8) * 9)
                        y = int((7 + (dot // 8 + 0.5) / 16) * 21.6)
                        canvas.box(x, y, x, y, (170, 170, 170))
            return canvas.frame()

        self.assertFalse(de25.dos_prompt_visible(frame_with("")))
        self.assertFalse(de25.dos_prompt_visible(frame_with("C:\\>C:\\DOS")))
        self.assertTrue(de25.dos_prompt_visible(frame_with("C:\\>")))
        self.assertTrue(de25.dos_prompt_visible(frame_with("C:\\>_")))


class KitGoalTest(unittest.TestCase):
    def test_the_nonce_lines_are_plain_dos_text(self):
        nonce = kit.make_nonce()
        self.assertRegex(nonce, r'^[A-Z0-9]{12}$')
        self.assertNotEqual(nonce, kit.make_nonce())

    def test_a_file_reads_back_only_with_its_nonce(self):
        self.assertTrue(kit.holds_nonce(b'FESWFW NOTE ABCDEF123456\r\n', 'ABCDEF123456'))
        self.assertFalse(kit.holds_nonce(b'FESWFW NOTE ABCDEF123450\r\n', 'ABCDEF123456'))
        self.assertFalse(kit.holds_nonce(None, 'ABCDEF123456'))

    def test_a_double_click_on_the_title_bar_must_maximize(self):
        before = wfw.program_manager(program_manager().frame())
        after = wfw.program_manager(program_manager(maximized=True).frame())
        self.assertTrue(kit.maximized_by_click(before, after))
        self.assertFalse(kit.maximized_by_click(before, before))
        self.assertTrue(kit.mouse_goal_passed(before, after, on_caption=True))
        self.assertFalse(kit.mouse_goal_passed(before, after, on_caption=False))

    def test_a_stop_that_needs_recovery_preserves_data_and_keeps_the_lease(self):
        tree = '/media/fat/fogcast/disk-images/' + '0' * 64 + '.img'
        with tempfile.TemporaryDirectory() as directory:
            run = kit.Run.__new__(kit.Run)
            run.args = mock.Mock(status_file=Path(directory) / 'status', kit='A', owner='Claude')
            run.out = Path(directory)
            run.record, run.game, run.remote, run.recovery_required = {'sha256': '0' * 64}, 'g', None, False
            run.result = {'goals': {}, 'events': []}
            answers = {'/v1/status': {'state': 'idle'}, '/v1/kit/lease': {'state': 'free'},
                       '/v1/health': {'boot_id': 'b'}, '/v1/stop': {'recovery': 'reboot_required'}}
            run.client = mock.Mock(request=lambda path, **_: answers[path])
            listings = iter([[], [tree], [tree]])
            run.kit_paths = lambda: next(listings)
            run.ssh = mock.Mock()
            session = mock.Mock(needs_stop=False)

            def boot():
                session.needs_stop = True
                raise kit.AcceptanceError('Windows hung')
            run.boot_dos = boot
            with mock.patch.object(kit, 'check_claim', return_value='claim'), \
                    mock.patch.object(kit.kitlib, 'Session', return_value=session), \
                    mock.patch('sys.stdout'):
                self.assertEqual(run.main(), 1)
            session.close.assert_not_called()
            session.done.set.assert_called_once()
            run.ssh.assert_not_called()
            self.assertTrue(run.result['after']['recovery_required'])
            self.assertEqual(run.result['after']['left'], [tree])
            self.assertFalse(run.result['pass'])

    def test_a_stop_timeout_preserves_data_and_keeps_the_lease(self):
        tree = '/media/fat/fogcast/disk-images/' + '0' * 64 + '.img'
        with tempfile.TemporaryDirectory() as directory:
            run = kit.Run.__new__(kit.Run)
            run.args = mock.Mock(status_file=Path(directory) / 'status', kit='A', owner='Claude')
            run.out = Path(directory)
            run.record, run.game, run.remote, run.recovery_required = {'sha256': '0' * 64}, 'g', None, False
            run.result = {'goals': {}, 'events': []}

            def request(path, **_):
                if path == '/v1/stop':
                    raise TimeoutError('stop timed out')
                return {'/v1/status': {'state': 'idle'}, '/v1/kit/lease': {'state': 'free'},
                        '/v1/health': {'boot_id': 'b'}}[path]

            request_mock = mock.Mock(side_effect=request)
            run.client = mock.Mock(request=request_mock)
            listings = iter([[], [tree], [tree]])
            run.kit_paths = lambda: next(listings)
            run.ssh = mock.Mock()
            session = mock.Mock(needs_stop=False)

            def boot():
                session.needs_stop = True
                raise kit.AcceptanceError('Windows hung')

            run.boot_dos = boot
            with mock.patch.object(kit, 'check_claim', return_value='claim'), \
                    mock.patch.object(kit.kitlib, 'Session', return_value=session), \
                    mock.patch('sys.stdout'):
                self.assertEqual(run.main(), 1)
            stop_call = next(call for call in request_mock.call_args_list if call.args[0] == '/v1/stop')
            self.assertEqual(stop_call.kwargs['timeout'], 180)
            session.close.assert_not_called()
            session.done.set.assert_called_once()
            run.ssh.assert_not_called()
            self.assertTrue(run.result['after']['recovery_required'])
            self.assertEqual(run.result['after']['left'], [tree])

    def test_a_failed_lease_release_still_cleans_up(self):
        tree = '/media/fat/fogcast/disk-images/' + '0' * 64 + '.img'
        with tempfile.TemporaryDirectory() as directory:
            run = kit.Run.__new__(kit.Run)
            run.args = mock.Mock(status_file=Path(directory) / 'status', kit='A', owner='Claude')
            run.out = Path(directory)
            run.record, run.game, run.remote, run.recovery_required = {'sha256': '0' * 64}, 'g', None, False
            run.result = {'goals': {}, 'events': []}
            answers = {'/v1/status': {'state': 'idle'}, '/v1/kit/lease': {'state': 'free'},
                       '/v1/health': {'boot_id': 'b'}}
            run.client = mock.Mock(request=lambda path, **_: answers[path])
            listings = iter([[], [tree], []])
            run.kit_paths = lambda: next(listings)
            run.ssh = mock.Mock()
            session = mock.Mock(needs_stop=False)
            session.close.side_effect = kit.kitlib.KitError('release failed')
            run.boot_dos = mock.Mock(side_effect=ValueError('malformed hello'))  # not an AcceptanceError
            with mock.patch.object(kit, 'check_claim', return_value='claim'), \
                    mock.patch.object(kit.kitlib, 'Session', return_value=session), \
                    mock.patch('sys.stdout'):
                self.assertEqual(run.main(), 1)
            run.ssh.assert_called_once_with(f"rm -r -- '{tree}'")
            self.assertEqual(run.result['after']['left'], [])

    def test_the_title_bar_target_is_inside_the_caption(self):
        found = wfw.program_manager(program_manager().frame())
        x, y = kit.caption_target(found)
        self.assertTrue(found['caption']['x0'] < x < found['caption']['x1'])
        self.assertTrue(found['caption']['y0'] <= y <= found['caption']['y1'])

    def test_d25_kit_defaults_and_status_claim(self):
        self.assertEqual(kit.kitlib.KITS['D25']['target'], 'de25')
        self.assertEqual(kit.kitlib.KITS['D25']['video'], '/dev/v4l/by-id/fes-ms2109-hil')
        self.assertEqual(kit.kitlib.KITS['D25']['capture_profile'], 'ms2109')
        with tempfile.TemporaryDirectory() as directory:
            status = Path(directory) / 'de25-TRWU8J8G-STATUS.md'
            status.write_text('## KIT D25 FREE\n## KIT D25 IN USE (de25-j8g) — owner Claude-pc386, PR 2405\n')
            self.assertIn('Claude-pc386', kit.check_claim(status, 'D25', 'Claude-pc386'))
            status.write_text('## KIT D25 IN USE (de25-j8g) — owner: Claude, PR 2405\n')
            self.assertIn('Claude', kit.check_claim(status, 'D25', 'Claude'))
            with self.assertRaises(kit.AcceptanceError):
                kit.check_claim(status, 'D25', 'other-owner')
            status.write_text('## KIT D25 IN USE (de25-j8g) — owner Claude-pc386\n## KIT D25 FREE\n')
            with self.assertRaises(kit.AcceptanceError):
                kit.check_claim(status, 'D25', 'Claude-pc386')


class DiskAccessDisplayTest(unittest.TestCase):
    def test_reads_active_disk_access_separately_from_file_access(self):
        from scripts.pc386_wfw_de25 import active_disk_mode

        self.assertEqual(active_disk_mode("disk access: using bios\nfile access: 32-bit"), "BIOS")
        self.assertEqual(active_disk_mode("disk access:\nusing 32-bit access\nfile access: 16-bit"), "32-bit")
        self.assertEqual(active_disk_mode("disk access:\nfile access: 32-bit"), "unknown")


if __name__ == '__main__':
    unittest.main()

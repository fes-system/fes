"""Synthetic TimeQuest parser regressions, with no external fixture or tool."""

import hashlib
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

from boards.de25nano.dreamcast import audio_signoff as audio
from scripts.fes_build_common import BuildError


def timing_row(*columns):
    return '; ' + ' ; '.join(map(str, columns)) + ' ;\n'


class PinDetail(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name)
        self.corner = 'Slow fix4 100C Model'
        self.clocks = {audio.MCLK: (80, (0, 40)), audio.BOUT: (320, (80, 240))}
        self.paths = {}
        for flop, pin in audio.PADS:
            for kind in ('setup', 'hold', 'recovery', 'removal'):
                is_data = kind in ('setup', 'hold')
                destination = pin if is_data else f'{audio.BASE}|{flop}'
                source = f'{audio.BASE}|{flop if is_data else "lock_sync"}'
                clock = audio.BOUT if is_data else audio.MCLK
                launch_clock = audio.MCLK + (' (INVERTED)' if is_data else '')
                latch_clock = clock + ('' if is_data else ' (INVERTED)')
                role = 'hdmi' if is_data else 'local_reset'
                key = self.corner, role, kind, source, destination, audio.MCLK, clock
                self.paths[key] = 4.125
                text = ''.join(timing_row(name, value) for name, value in {
                    'From Node': source, 'To Node': destination, 'Launch Clock': launch_clock,
                    'Latch Clock': latch_clock, 'SDC Exception': 'No SDC Exception on Path',
                    'Worst-Case Operating Conditions': self.corner, 'Slack': '4.125',
                }.items())
                text += timing_row(40 if is_data else 0, 'launch edge time')
                text += timing_row(80 if is_data else 40, 'latch edge time')
                if is_data:
                    text += timing_row(90, '-2.000' if kind == 'setup' else '2.000', 'F',
                                       'oExt', 0, 'PIN_' + audio.PINS[pin], 'I/O pad', pin)
                (self.root / f'1-{flop}-{kind}.rpt').write_text(text)

    def verify(self):
        audio.check_pin_detail(self.root, self.clocks, {'1': self.corner}, self.paths)

    def change(self, name, old, new):
        path = self.root / name
        path.write_text(path.read_text().replace(old, new))

    def test_exact_native_detail(self):
        self.verify()

    def test_wrong_setup_delay(self):
        self.change('1-pin_i2s-setup.rpt', '-2.000', '0.000')
        with self.assertRaisesRegex(BuildError, 'wrong native receiver output delay'):
            self.verify()

    def test_wrong_hold_delay_sign(self):
        self.change('1-pin_lrclk-hold.rpt', '2.000', '-2.000')
        with self.assertRaisesRegex(BuildError, 'wrong native receiver output delay'):
            self.verify()

    def test_wrong_recipient_on_delay_row(self):
        self.change('1-pin_lrclk-hold.rpt', 'I/O pad ; HDMI_LRCLK', 'I/O pad ; HDMI_I2S')
        with self.assertRaisesRegex(BuildError, 'wrong native receiver output delay'):
            self.verify()

    def test_wrong_physical_receiver_pin(self):
        self.change('1-pin_lrclk-hold.rpt', 'PIN_BR6', 'PIN_CB2')
        with self.assertRaisesRegex(BuildError, 'wrong native receiver output delay'):
            self.verify()

    def test_mismatched_positive_slack_for_setup_and_reset(self):
        for name in ('1-pin_i2s-setup.rpt', '1-pin_lrclk-recovery.rpt'):
            with self.subTest(name=name):
                self.change(name, 'Slack ; 4.125', 'Slack ; 4.250')
                with self.assertRaisesRegex(BuildError, 'pin/reset slack mismatch'):
                    self.verify()
                self.change(name, 'Slack ; 4.250', 'Slack ; 4.125')


class PrivateQueryCopies(unittest.TestCase):
    def test_each_invocation_starts_from_original_qdb_bytes(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            directory = root / 'selected'
            database = Path('combined/hps/project/qdb/fit')
            (directory / database.parent).mkdir(parents=True)
            (directory / database).write_bytes(b'fitted data')
            (root / 'build-inputs.json').write_text('{}')
            tool = root / 'quartus_sta'
            tool.write_bytes(b'fake STA entrypoint')
            invoked = []

            def bindings(selected):
                return hashlib.sha256((selected / database).read_bytes()).hexdigest()

            expected = bindings(directory)

            def open_qdb(command, **_):
                project = Path(command[-2])
                self.assertEqual(bindings(project.parents[2]), expected)
                invoked.append(project)
                fitted = project / 'qdb/fit'
                self.assertEqual(fitted.stat().st_ino, (directory / database).stat().st_ino)
                self.assertEqual(fitted.stat().st_mode & 0o222, 0)
                with self.assertRaises(PermissionError):
                    fitted.write_bytes(b'query state')

            with patch.object(audio, 'original_inputs', return_value={}), \
                    patch.object(audio.subprocess, 'run', side_effect=open_qdb), \
                    patch.object(audio, 'observations'), patch.object(audio, 'report_inventory', return_value={}):
                audio.collect(directory, root / 'review', tool, expected, bindings)
            self.assertEqual(len(set(invoked)), 2)
            self.assertEqual(bindings(directory), expected)
            self.assertTrue(all(not path.exists() for path in invoked))

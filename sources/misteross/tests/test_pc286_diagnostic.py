# SPDX-License-Identifier: MIT
"""PC286 TimeQuest policy, including per-clock slack and TNS rows."""
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest

from tests.quartus_timing_fixture import FAILING_REPORTS, ILLEGAL_ROW, SLACK_ROW, TNS_ROW, UNCONSTRAINED_ROW

SCRIPT = Path(__file__).resolve().parents[1] / 'scripts/pc286_diagnostic.py'
CLOCKS = (('system_clock', '100.0'), ('video_clock|pll', '74.27'), ('sound_clock|pll', '12.29'))


def report():
    generated, slack, tns = [], [], []
    for pll, mhz in CLOCKS:
        clock = f'{pll}|general[0].gpll~PLL_OUTPUT_COUNTER|divclk'
        generated.append(f'; {clock} ; Generated ; {1000/float(mhz):.3f} ; {mhz} MHz ;')
        slack.append(f';  {clock} ; 1.559 ; 0.094 ; N/A ; N/A ; 1.122 ;')
        tns.append(f';  {clock} ; 0.000 ; 0.000 ; N/A ; N/A ; 0.000 ;')
    return '\n'.join([*generated, SLACK_ROW, *slack, TNS_ROW, *tns, ILLEGAL_ROW, UNCONSTRAINED_ROW])


class Timing(unittest.TestCase):
    def check(self, text, error=None):
        with tempfile.TemporaryDirectory() as work:
            sta = Path(work) / 'top.sta.rpt'
            sta.write_text(text)
            result = subprocess.run([sys.executable, '-B', SCRIPT, '--check-timing', sta],
                                    capture_output=True, text=True, timeout=20)
        if error is None:
            self.assertEqual(result.returncode, 0, result.stderr)
            self.assertIn('Setup 1.559 ns', result.stdout)
            self.assertIn('Minimum Pulse Width 1.122 ns', result.stdout)
        else:
            self.assertEqual(result.returncode, 2, result.stderr)
            self.assertRegex(result.stderr.strip(), error)

    def test_slack_and_tns_are_separate(self):
        self.check(report())
        for line in report().splitlines():
            if '|divclk' not in line:
                continue
            with self.subTest(line=line):
                self.check(report().replace(line, ''), 'output clock|setup/hold')
                self.check(report().replace(line, line + '\n' + line), 'output clock|setup/hold')

    def test_all_plls_and_both_analyses_are_required(self):
        for _, mhz in CLOCKS:
            with self.subTest(mhz=mhz):
                self.check(report().replace(f'{mhz} MHz', '50.0 MHz'), 'frequency')
        for field in ('1.559 ; 0.094', '0.000 ; 0.000'):
            for value in ('N/A ; 1.0', '1.0 ; N/A', '-0.000 ; 1.0', '1.0 ; -0.001'):
                with self.subTest(field=field, value=value):
                    self.check(report().replace(f'divclk ; {field}', f'divclk ; {value}', 1), 'setup/hold')

    def test_shared_timequest_failures(self):
        for name, bad, error in FAILING_REPORTS:
            with self.subTest(case=name):
                self.check(bad, error)


class ProtectedSystem(unittest.TestCase):
    def test_isolated_rom_and_controller(self):
        with tempfile.TemporaryDirectory() as work:
            root = Path(work)
            (root / 'vgabios.bin').write_bytes(bytes(range(16)) * 2048)
            (root / 'bios.bin').write_bytes(b'\x11' * 65536)
            files = root / 'system.f'
            subprocess.run([sys.executable, '-B', SCRIPT, '--protected-system',
                            '--firmware', root, '--file-list', files], check=True, timeout=20)
            rtl = files.read_text().splitlines()
            self.assertEqual(rtl.count('cores/fes-pc386/rtl/pc386_fdc.sv'), 1)
            rom = (root / 'build/firmware/pc286/pc286-rom.hex').read_text().splitlines()
            self.assertEqual(len(rom), 6144)
            self.assertEqual(rom[2047], bytes(reversed(range(16))).hex())
            self.assertEqual(rom[2048], '11' * 16)

    def test_reject_protected_production_elaboration(self):
        with tempfile.TemporaryDirectory() as work:
            result = subprocess.run([sys.executable, '-B', SCRIPT, '--protected-system',
                                     '--firmware', work, '--project', Path(work) / 'project'],
                                    capture_output=True, text=True, timeout=20)
            self.assertEqual(result.returncode, 2)
            self.assertIn('simulation only', result.stderr)

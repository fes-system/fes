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

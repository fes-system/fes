import hashlib
import json
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

from scripts import seal_de25_gpj1 as seal


def sha(raw):
    return hashlib.sha256(raw).hexdigest()


def native_fixture(project):
    out = project / 'output_files'
    out.mkdir()
    timing = []
    for i, clock in enumerate((seal.signoff.CPU, seal.signoff.BUS, 'HDMI_TX_CLK', seal.audio_signoff.BOUT, 'DRAM_CLK',
                               'pll_inst|iopll_0_outclk0', 'fes_video_inst|video_clock|iopll_0_outclk0', 'adv7513_config')):
        for check in ('Setup', 'Hold', 'Recovery', 'Removal') if i >= 5 else ('Setup', 'Hold'):
            timing.append(f"Type  : {check} '{clock}'\nSlack : 0.001\nTNS : 0\nCorner: Fast Model\n")
    timing.append("Type: Minimum Pulse Width 'cpu'\nSlack: 0.001\nTNS: 0\nCorner: Fast Model\n")
    timing.append("Type: Fast Model Max Skew 'set_max_skew'\nSlack: 0.001\n")
    timing.extend(["Type: Net Delay 'set_net_delay'\nSlack: 0.001\n"] * (174 - len(timing)))
    summary = out / 'golden_top.sta.summary'
    summary.write_text(''.join(timing))
    summary_rows, detail = [], []
    for i in range(85):
        n = 'TMC-' + str(20000 + i)
        failures = int(i == 11) * 2
        summary_rows.append(f'; {n} - fixture; High ; {failures} ; 0 ;\n')
        outcome = 'FAIL' if failures else 'PASS'
        detail.append(f'Status: {outcome}\nSeverity: High\nNumber of violations: {failures}\n; {n} - fixture ;\n')
    drc = out / 'golden_top.tq.drc.signoff.rpt'
    drc.write_text('Design Assistant (Signoff) Results - 1 of 85 Rules Failed\n' + ''.join(summary_rows + detail))
    return summary, drc


class FrozenGPJ1(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.tmp = Path(tmp.name).resolve()

    def test_exact_input_and_no_traversal_or_links(self):
        p = self.tmp / 'part'
        data = b'qualified bytes'
        p.write_bytes(data)
        seal.check_pin(self.tmp, p.name, sha(data))
        with self.assertRaisesRegex(ValueError, 'changed reviewed input'):
            seal.check_pin(self.tmp, p.name, sha(b'other bytes'))
        with self.assertRaisesRegex(ValueError, 'invalid reviewed relative path'):
            seal.check_pin(self.tmp, '../part', sha(data))
        (self.tmp / 'alias').symlink_to(p)
        with self.assertRaisesRegex(ValueError, 'unlinked regular input'):
            seal.check_pin(self.tmp, 'alias', sha(data))

    def test_database_needs_exact_members_and_bytes(self):
        p = self.tmp / 'qdb'
        p.mkdir()
        (p / 'db').write_bytes(b'one fit')
        bound = [1, sha(json.dumps({'db': sha(b'one fit')}, separators=(',', ':')).encode())]
        seal.check_database(p, bound)
        for name in ('db', 'another'):
            native = p / name
            with self.subTest(name=name):
                native.write_bytes(b'different fit')
                with self.assertRaisesRegex(ValueError, 'changed fitted database inventory'):
                    seal.check_database(p, bound)
                native.unlink()
                (p / 'db').write_bytes(b'one fit')
        (p / 'linked').symlink_to(p / 'db')
        with self.assertRaisesRegex(ValueError, 'linked fitted database member'):
            seal.check_database(p, bound)

    def test_native_numeric_and_inventory_are_complete(self):
        summary, drc = native_fixture(self.tmp)
        _, findings = seal.timing(self.tmp)
        self.assertEqual(findings, {'TMC-20011': 2})
        text = summary.read_text()
        for replace, error in (
            (('Slack : 0.001', 'Slack : -0.001'), 'nonpassing numeric timing'),
            (('Slack : 0.001', 'Slack : NaN'), 'nonpassing numeric timing'),
            (("Hold 'HDMI_TX_CLK'", "Hold 'another_clock'"), 'missing required clock checks'),
            (('Net Delay', 'Other Delay'), 'unparsed timing check'),
        ):
            with self.subTest(replace=replace):
                summary.write_text(text.replace(*replace, 1))
                with self.assertRaisesRegex(ValueError, error):
                    seal.timing(self.tmp)
        summary.write_text(text)
        text = drc.read_text()
        drc.write_text(text.replace('High ; 2 ; 0 ;', 'High ; 2 ; 1 ;'))
        with self.assertRaisesRegex(ValueError, 'waived Design Assistant'):
            seal.timing(self.tmp)
        drc.write_text(text.replace('Number of violations: 2', 'Number of violations: 3'))
        with self.assertRaisesRegex(ValueError, 'differs from rule details'):
            seal.timing(self.tmp)

    def test_no_export_or_staging_after_failed_review(self):
        with patch.object(seal, 'validate', side_effect=ValueError('bad fit')), patch.object(seal, 'export_package') as export:
            with self.assertRaisesRegex(ValueError, 'bad fit'):
                seal.package(self.tmp, self.tmp, self.tmp, self.tmp / 'packages')
        export.assert_not_called()
        self.assertEqual(list(self.tmp.iterdir()), [])


if __name__ == '__main__':
    unittest.main()

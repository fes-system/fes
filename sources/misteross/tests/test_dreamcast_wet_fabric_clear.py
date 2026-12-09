"""The two related-clock reset paths require a complete fitted pin witness."""
from pathlib import Path
from tempfile import TemporaryDirectory
import unittest

from boards.de25nano.dreamcast import signoff as s
from scripts.fes_build_common import BuildError


def write_rows(root, name, rows):
    (root / name).write_text(''.join('\t'.join(row) + '\n' for row in rows))


def reports(root, *, wet):
    emif = {s.ARCH + 'lock_sync_inst|' + name for name in ('din_s1', 'dreg[0]', 'dreg[1]')}
    endpoints = {role: {((prefix if isinstance(prefix, str) else prefix[0]) + '|test')} for role,
                 (_, prefix, _) in s.RELEASES.items()}
    endpoints['fabric'] = emif | (s.WAVE_CLEAR_CLOCKS.keys() if wet else set())
    loads = [(role, s.RELEASES[role][0], target) for role, targets in endpoints.items() for target in targets]
    loads.extend(('jtag_controller', s.RELEASES['jtag_controller'][0], node) for node in s.JTAG_SYNC_INPUTS)
    paths = []
    for model in s.video_outputs.MODELS:
        for role, targets in endpoints.items():
            source, _, launch = s.RELEASES[role]
            for target in targets:
                for kind in ('recovery', 'removal'):
                    paths.append((model, role, kind, source, target, '1.234', launch,
                                  s.WAVE_CLEAR_CLOCKS.get(target, launch)))
        paths.extend((model, 'bank_b', kind, s.BANK_SOURCE, s.BANK_TARGET, '2.345', s.BUS, s.BUS)
                     for kind in ('setup', 'hold'))
    witnesses = []
    if wet:
        for target, latch in s.WAVE_CLEAR_CLOCKS.items():
            pin = target + '|clrn'
            for src in (s.FABRIC_RELEASE, s.WAVE_RELEASE):
                witnesses.append(('fanin', target, pin, src, '', '', '', '', ''))
            witnesses.extend(('path', target, pin, s.FABRIC_RELEASE, model, kind, s.BUS, latch, '1.234')
                             for model in s.video_outputs.MODELS for kind in ('recovery', 'removal'))
    write_rows(root, 'loads.tsv', loads)
    write_rows(root, 'paths.tsv', paths)
    write_rows(root, 'divider.tsv', [(s.DIVIDE_LOAD, s.SAMPLER + 'test')])
    write_rows(root, 'gdrom-release-copy.tsv', [])
    write_rows(root, s.WAVE_CLEAR_REPORT, witnesses)


class WetFabricClearTest(unittest.TestCase):
    def test_requires_exact_witness_with_old_reset_rules_intact(self):
        with TemporaryDirectory() as work:
            root = Path(work)
            reports(root, wet=False)
            self.assertEqual(s.review_reports(root), s.review_reports(root, wet=True))
            reports(root, wet=True)
            loads, _ = s.review_reports(root, wet=True)
            self.assertTrue(s.WAVE_CLEAR_CLOCKS.keys() <= loads['fabric'])
            with self.assertRaisesRegex(BuildError, 'unexpected reset timing path'):
                s.review_reports(root)

            proof = root / s.WAVE_CLEAR_REPORT
            data = proof.read_text()
            for original, wrong in (
                ('|clrn', '|sclr'), (s.WAVE_RELEASE, s.FABRIC_RELEASE), (s.REF, s.BUS),
                ('1.234', '-0.001'), ('1.234', '1.235'),
                ('\npath\t', '\nunknown\t'),
            ):
                self.assertIn(original, data)
                proof.write_text(data.replace(original, wrong, 1))
                with self.subTest(wrong=wrong), self.assertRaises(BuildError):
                    s.review_reports(root, wet=True)
            proof.write_text('')
            with self.assertRaisesRegex(BuildError, 'unexpected reset timing path'):
                s.review_reports(root, wet=True)

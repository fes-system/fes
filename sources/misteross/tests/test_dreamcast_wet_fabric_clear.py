"""The two related-clock reset paths require a complete fitted pin witness."""
from pathlib import Path
from tempfile import TemporaryDirectory
import unittest

from boards.de25nano.dreamcast import signoff as s
from scripts.fes_build_common import BuildError


def write_rows(root, name, rows):
    (root / name).write_text(''.join('\t'.join(row) + '\n' for row in rows))


def reports(root, *, wet, hps_only=False):
    emif = {s.ARCH + 'lock_sync_inst|' + name for name in ('din_s1', 'dreg[0]', 'dreg[1]')}
    endpoints = {role: {((prefix if isinstance(prefix, str) else prefix[0]) + '|test')} for role,
                 (_, prefix, _) in s.RELEASES.items()}
    endpoints['fabric'] = emif | (s.WAVE_CLEAR_CLOCKS.keys() if wet else set())
    loads = [(role, s.RELEASES[role][0], target) for role, targets in endpoints.items() for target in targets]
    loads.extend(('jtag_controller', s.RELEASES['jtag_controller'][0], node) for node in s.JTAG_SYNC_INPUTS)
    if hps_only:
        endpoints = {k: v for k, v in endpoints.items() if k in s.HPS_RELEASES}
        loads = [row for row in loads if row[0] in s.HPS_RELEASES]
        gdrom = s.GDROM_LOCAL_RELEASE | {s.GDROM_CDC + name + '|test' for name in ('cmd_fifo', 'rsp_fifo')}
        endpoints['fabric'].update(gdrom)
        loads.extend(('fabric', s.FABRIC_RELEASE, target) for target in gdrom | {s.GDROM_REMOTE_SAMPLE})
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
    def test_hps_only_keeps_each_remaining_reset_and_all_four_corners(self):
        with TemporaryDirectory() as work:
            root = Path(work)
            reports(root, wet=True, hps_only=True)
            loads, _ = s.review_reports(root, gdrom=True, wet=True, hps_only=True)
            self.assertEqual(loads.keys(), s.HPS_RELEASES.keys() | {'divider'})
            with self.assertRaises(BuildError):
                s.review_reports(root, gdrom=True, wet=True)
            paths = s.report_rows(root, 'paths.tsv', 8)
            write_rows(root, 'paths.tsv', paths[1:])
            with self.assertRaises(BuildError):
                s.review_reports(root, gdrom=True, wet=True, hps_only=True)
            reports(root, wet=True)
            with self.assertRaisesRegex(BuildError, 'reset load'):
                s.review_reports(root, gdrom=True, wet=True, hps_only=True)

    def test_wave_cdc_and_reset_copy_must_describe_the_same_receivers(self):
        copy = s.wet_reset.F_COPY
        s.verify_wave_clear_join({}, {})
        native = {'fabric_clear_replica': {'sites': {copy: 'FF_X1_Y2_N3'},
                                          'q_loads': {copy: {'sdram': 3}}}}
        cdc = {'fabric_clear_copy_used': copy,
               'fabric_live_d_sources': dict.fromkeys(('request', 'result', 'bulk'), copy)}
        s.verify_wave_clear_join(native, cdc)
        for reset, wave in (({}, cdc), (native, {}),
                            (native, {**cdc, 'fabric_live_d_sources': {'request': copy}})):
            with self.subTest(wave=wave), self.assertRaisesRegex(BuildError, 'replica|reset-copy census'):
                s.verify_wave_clear_join(reset, wave)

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

    def test_replica_needs_matching_sidecar_and_all_eight_common_paths(self):
        with TemporaryDirectory() as work:
            root = Path(work)
            reports(root, wet=True)
            copy = s.wet_reset.F_COPY
            paths = root / 'paths.tsv'
            loads = root / 'loads.tsv'
            ordinary_paths = paths.read_text()
            ordinary_loads = loads.read_text()
            source = s.RELEASES['fabric'][0]
            rows = [(model, 'fabric', kind, source, copy, svalue, s.BUS, s.BUS)
                    for model in sorted(s.video_outputs.MODELS)
                    for kind, svalue in (('recovery', '1.283'), ('removal', '0.148'))]
            sidecar = {f'{model}/{kind}': slack for model, _, kind, _, _, slack, _, _ in rows}
            loads.write_text(ordinary_loads + '\t'.join(('fabric', source, copy)) + '\n')

            def common(records):
                paths.write_text(ordinary_paths + ''.join('\t'.join(row) + '\n' for row in records))

            common(rows)
            admitted, _ = s.review_reports(root, wet=True, fabric_clear_copy_timing=sidecar)
            self.assertIn(copy, admitted['fabric'])
            with self.assertRaises(BuildError):
                s.review_reports(root, wet=True)
            incomplete = dict(list(sidecar.items())[:-1])
            with self.assertRaisesRegex(BuildError, 'incomplete authenticated fabric clear replica timing'):
                s.review_reports(root, wet=True, fabric_clear_copy_timing=incomplete)
            bad = dict(sidecar)
            bad[next(iter(bad))] = '1.284'
            with self.assertRaisesRegex(BuildError, 'exact-pin and full fabric clear timing disagree'):
                s.review_reports(root, wet=True, fabric_clear_copy_timing=bad)
            for records in (rows[:-1], [], rows + [rows[-1]],
                            [(*rows[0][:-1], s.REF), *rows[1:]]):
                common(records)
                with self.assertRaises(BuildError):
                    s.review_reports(root, wet=True, fabric_clear_copy_timing=sidecar)
            common(rows)
            loads.write_text(ordinary_loads)
            with self.assertRaisesRegex(BuildError, 'unexpected reset timing path'):
                s.review_reports(root, wet=True, fabric_clear_copy_timing=sidecar)

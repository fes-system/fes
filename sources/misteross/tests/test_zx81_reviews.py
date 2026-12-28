"""The ZX81's audio and scanout reviews: its own files against scanout's checks (ADR 0013).

This file moves with the family. What the checks do for every core is tested in
test_de25_audio_reference.py and test_de25_min_scanout_findings.py.
"""
import copy
import hashlib
import json
from pathlib import Path
import tempfile
import unittest

from boards.de25nano.scanout import audio_reference as audio, min_scanout_findings
from tests import test_de25_audio_reference, test_de25_min_scanout_findings as scanout

ROOT = Path(__file__).resolve().parents[1]
SDC = 'boards/de25nano/zx81/hps/standard-min-clocks.sdc'
SOURCES, STAGED_NAMES, REVIEW = audio.stock_audio_review('fes.zx81')
SOURCE_INPUTS = {**SOURCES, REVIEW: hashlib.sha256((ROOT / REVIEW).read_bytes()).hexdigest()}


class Zx81AudioReviewTests(test_de25_audio_reference.AudioReviewFixture):
    def setUp(self):
        super().setUp()
        self.record = {'parameters': {'core_id': 'fes.zx81',
            'programming_profile': 'de25-linux-computer-v1', 'standard_core': True,
            'expansion_socket': False, 'minimal_scanout': True, 'internal_ram_kib': 16,
            'audio_clock_reference_policy': audio.MINIMAL_POLICY}, 'source_inputs': dict(SOURCE_INPUTS)}
        for name, expected in SOURCES.items():
            source = ROOT / name
            self.assertEqual(hashlib.sha256(source.read_bytes()).hexdigest(), expected)
            if not name.endswith(('/min_build.py', '_hw.tcl')):
                staged = STAGED_NAMES.get(name, source.name)
                (self.local / staged).write_bytes(source.read_bytes())
        # Synthetic wiring exercises policy only; it is never compiler evidence.
        self.top = '''wire [15:0] standard_audio_sample;
        wire standard_exec_reset;
        fes_de25_audio fes_audio_inst (
          .CLOCK1_50(CLOCK1_50), .source_clk(system_clk_100_internal),
          .reset_n(top_reset_n), .hold(standard_exec_reset || scanout_clock_fault),
          .left_sample(standard_audio_sample), .right_sample(standard_audio_sample), .locked(),
          .HDMI_MCLK(HDMI_MCLK), .HDMI_SCLK(HDMI_SCLK),
          .HDMI_LRCLK(HDMI_LRCLK), .HDMI_I2S(HDMI_I2S) );
        qsys_top soc_inst (.fes_scanout_audio_sample(standard_audio_sample),
          .fes_scanout_audio_reset(standard_exec_reset));'''
        (self.project / 'golden_top.v').write_text(self.top)
        self.write_record()

    def test_minimal_sources_match_tree(self):
        for name, expected in sorted(SOURCES.items()):
            actual = hashlib.sha256((ROOT / name).read_bytes()).hexdigest()
            with self.subTest(source=name):
                self.assertEqual(expected, actual, 'minimal whitelist differs from file bytes')

    def test_minimal_zx81_family_audio_eligibility(self):
        minimal_top = '''wire [15:0] standard_audio_sample;
        wire standard_exec_reset;
        fes_de25_audio fes_audio_inst (
          .CLOCK1_50(CLOCK1_50), .source_clk(system_clk_100_internal),
          .reset_n(top_reset_n), .hold(standard_exec_reset || scanout_clock_fault),
          .left_sample(standard_audio_sample), .right_sample(standard_audio_sample), .locked(),
          .HDMI_MCLK(HDMI_MCLK), .HDMI_SCLK(HDMI_SCLK),
          .HDMI_LRCLK(HDMI_LRCLK), .HDMI_I2S(HDMI_I2S) );
        qsys_top soc_inst (.fes_scanout_audio_sample(standard_audio_sample),
          .fes_scanout_audio_reset(standard_exec_reset));'''
        with tempfile.TemporaryDirectory(prefix='de25-min-audio-ref-') as tmp:
            root = Path(tmp)
            fit = root / 'signoff'
            project = fit / 'combined/hps/project'
            local = project / 'fes_mailbox'
            local.mkdir(parents=True)

            def reset_files():
                for name, expected in SOURCES.items():
                    source = ROOT / name
                    self.assertEqual(hashlib.sha256(source.read_bytes()).hexdigest(), expected)
                    if not name.endswith(('/min_build.py', '_hw.tcl')):
                        staged = STAGED_NAMES.get(name, source.name)
                        (local / staged).write_bytes(source.read_bytes())
                (project / 'golden_top.v').write_text(minimal_top)

            def write_rec(**overrides):
                params = {
                    'core_id': 'fes.zx81',
                    'programming_profile': 'de25-linux-computer-v1',
                    'standard_core': True,
                    'expansion_socket': False,
                    'minimal_scanout': True,
                    'internal_ram_kib': 16,
                    'audio_clock_reference_policy': audio.MINIMAL_POLICY,
                }
                params.update(overrides)
                rec = {'parameters': params, 'source_inputs': dict(SOURCE_INPUTS)}
                (root / 'build-inputs.json').write_text(json.dumps(rec))
                return rec

            reset_files()
            write_rec()
            self.assertEqual(audio.policy(fit), audio.MINIMAL_POLICY)
            compiled = audio.eligible(fit)
            self.assertIn('golden_top.v', compiled)
            self.assertIn('fes_mailbox/standard-clocks.sdc', compiled)

            write_rec(minimal_scanout=False)
            with self.assertRaises(audio.BuildError):
                audio.eligible(fit)
            write_rec(internal_ram_kib=1)
            with self.assertRaises(audio.BuildError):
                audio.eligible(fit)
            write_rec(audio_clock_reference_policy='de25-standard-stock-audio-clocks-v1')
            with self.assertRaises(audio.BuildError):
                audio.eligible(fit)

            rec = write_rec()
            rec['source_inputs']['boards/de25nano/zx81/hps/min_build.py'] = '0' * 64
            (root / 'build-inputs.json').write_text(json.dumps(rec))
            with self.assertRaises(audio.BuildError):
                audio.eligible(fit)

            reset_files()
            for before, after in (
                ('.fes_scanout_audio_reset(standard_exec_reset)', '.fes_scanout_audio_reset(other_reset)'),
                ('left_sample(standard_audio_sample)', 'left_sample(other_sample)'),
                ('.fes_scanout_audio_reset(standard_exec_reset)',
                 ".fes_scanout_audio_reset(standard_exec_reset), .fes_scanout_expansion_expansion_running(1'b1)"),
            ):
                (project / 'golden_top.v').write_text(minimal_top.replace(before, after))
                with self.subTest(mutation=before), self.assertRaises(audio.BuildError):
                    audio.eligible(fit)

    def test_only_reviewed_standard_stock_ram_is_eligible(self):
        self.assertIn('golden_top.v', audio.eligible(self.fit))
        for key, value in (('core_id', 'fes.menu'), ('standard_core', 1),
                ('expansion_socket', True), ('internal_ram_kib', 1), ('internal_ram_kib', 2),
                ('internal_ram_kib', True), ('model', None), ('model', 'ts1000'),
                ('programming_profile', 'de25-hps-first-v1'),
                ('audio_clock_reference_policy', 'other')):
            original = copy.deepcopy(self.record)
            self.record['parameters'][key] = value
            self.write_record()
            with self.subTest(key=key), self.assertRaises(audio.BuildError):
                audio.eligible(self.fit)
            self.record = original
            self.write_record()

    def test_retired_one_model_packages_are_not_eligible(self):
        self.assertEqual(audio.fitted.STANDARD_RAM_KIB, {'fes.zx81': 16})
        for core, model, ram in (('fes.zx81', 'zx81', 1), ('fes.zx80', 'zx80', 1),
                                 ('fes.ts1000', 'ts1000', 2), ('fes.ts1500', 'ts1500', 16)):
            self.record['parameters'].update(core_id=core, model=model, internal_ram_kib=ram)
            self.write_record()
            with self.subTest(core=core), self.assertRaises(audio.BuildError):
                audio.eligible(self.fit)

    def test_source_and_compiled_serializer_changes_require_review(self):
        for name in SOURCE_INPUTS:
            original = self.record['source_inputs'][name]
            self.record['source_inputs'][name] = '0' * 64
            self.write_record()
            with self.subTest(source=name), self.assertRaises(audio.BuildError):
                audio.eligible(self.fit)
            self.record['source_inputs'][name] = original
        self.write_record()
        path = self.local / 'fes_audio_i2s.v'
        path.write_bytes(path.read_bytes() + b'// changed serializer')
        with self.assertRaises(audio.BuildError):
            audio.eligible(self.fit)

    def test_wrapper_cannot_change_clock_reset_pcm_or_expansion(self):
        for before, after in (('system_clk_100_internal', 'other_clk'),
                ('top_reset_n', 'other_reset'), ('|| scanout_clock_fault', ''),
                ('left_sample(standard_audio_sample)', 'left_sample(another_sample)'),
                ('.fes_scanout_audio_reset(standard_exec_reset)', '.fes_scanout_audio_reset(other_reset)'),
                ('.fes_scanout_audio_reset(standard_exec_reset)',
                 ".fes_scanout_audio_reset(standard_exec_reset), .fes_scanout_expansion_expansion_running(1'b1)")):
            (self.project / 'golden_top.v').write_text(self.top.replace(before, after))
            with self.subTest(connection=before), self.assertRaises(audio.BuildError):
                audio.eligible(self.fit)

    def test_receipt_binding_inventory_budgets_and_receiver_cannot_drift(self):
        self.check_receipt(audio.MINIMAL_POLICY)


class Zx81ScanoutReviewTests(scanout.MinimalScanoutFixture):
    def setUp(self):
        super().setUp()
        std_sdc = ROOT / SDC
        (self.mailbox / 'standard-clocks.sdc').write_bytes(std_sdc.read_bytes())
        self.write_record(extra_inputs={SDC: scanout._sha(std_sdc)})
        record = json.loads((self.root.parent / 'build-inputs.json').read_text())
        record['recipe'] = 'boards/de25nano/producers/build_zx81_package.py'
        record['parameters'].update(core_id='fes.zx81', standard_core=True)
        (self.root.parent / 'build-inputs.json').write_text(json.dumps(record))

    def test_standard_core_minimal_scanout_binds_standard_sdc_and_display_memory_hierarchy(self):
        drc = 'Status:' + '\nStatus:'.join(scanout._format_cdc_sections(min_scanout_findings.STANDARD_BASE))
        entries = min_scanout_findings.findings(self.root, drc)
        self.assertEqual([e['id'] for e in entries], ['CDC-50001', 'CDC-50008', 'CDC-50102'])
        self.assertIn('standard-clocks.sdc', entries[0]['compiled_files_sha256'])
        self.assertTrue(all(
            c['source_nodes'].startswith(min_scanout_findings.STANDARD_BASE)
            for e in entries for c in e['crossings']
        ))
        (self.mailbox / 'standard-clocks.sdc').write_bytes((ROOT / SDC).read_bytes() + b'\n')
        with self.assertRaisesRegex(audio.BuildError, 'differs from reviewed source'):
            min_scanout_findings.findings(self.root, drc)

    def test_standard_core_allows_cdc_50001_passing_with_zero_violations(self):
        _, cdc_50008, cdc_50102 = scanout._format_cdc_sections(min_scanout_findings.STANDARD_BASE)
        cdc_50001_pass = (
            '\t\tPASS\nSeverity:\t\tHigh\nNumber of violations: \t0\n'
            '; CDC-50001 - 1-Bit Asynchronous Transfer Not Synchronized ;\n'
        )
        summary = '; CDC-50001 - 1-Bit Asynchronous Transfer Not Synchronized ; High ; 0 ; 0 ; synchronizer ;\n'
        drc = summary + 'Status:' + '\nStatus:'.join((cdc_50001_pass, cdc_50008, cdc_50102))
        entries = min_scanout_findings.findings(self.root, drc)
        self.assertEqual([e['id'] for e in entries], ['CDC-50008', 'CDC-50102'])
        self.assertEqual([e['violations'] for e in entries], [2, 4])

        # Tampering with summary count or removing CDC-50001 detail must fail.
        for bad in (
            drc.replace('High ; 0 ; 0 ;', 'High ; 1 ; 0 ;'),
            drc.replace('High ; 0 ; 0 ;', 'High ; 0 ; 1 ;'),
            'Status:' + '\nStatus:'.join((cdc_50008, cdc_50102)),
        ):
            with self.assertRaises(audio.BuildError):
                min_scanout_findings.findings(self.root, bad)

    def test_admits_the_crop_crossing_under_cdc_50002(self):
        entries = min_scanout_findings.findings(
            self.root, self._single_path_crop_drc(min_scanout_findings.STANDARD_BASE))
        self.assertEqual([e['id'] for e in entries], ['CDC-50001', 'CDC-50002', 'CDC-50008', 'CDC-50102'])

    def test_admits_single_row_cdc_50001_subset(self):
        self.check_single_row_subsets(min_scanout_findings.STANDARD_BASE)


if __name__ == '__main__':
    unittest.main()

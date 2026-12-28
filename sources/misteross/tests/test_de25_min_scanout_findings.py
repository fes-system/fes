"""Unit tests for source-bound minimal scanout CDC signoff review."""
import gzip
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import tempfile
import unittest
from unittest import mock

from boards.de25nano.producers import build_menu_package as producer
from boards.de25nano.scanout import min_scanout_findings
from scripts.verilator_waivers import lint_config


def _sha(path):
    return hashlib.sha256(Path(path).read_bytes()).hexdigest()


def _format_cdc_sections(prefix=min_scanout_findings.BASE):
    rows_50001, rows_50008, rows_50102 = min_scanout_findings._expected_rows(prefix)
    status_rows = '\n'.join('; ' + ' ; '.join(row) + ' ;' for row in rows_50001)
    gray_rows = '\n'.join('; ' + ' ; '.join(row) + ' ;' for row in rows_50008)
    held_rows = '\n'.join('; ' + ' ; '.join(row) + ' ;' for row in rows_50102)
    cdc_50001 = (
        '\t\tFAIL\nSeverity:\t\tHigh\nNumber of violations:\t2\n'
        '; CDC-50001 - 1-Bit Asynchronous Transfer Not Synchronized ;\n'
        '; ' + ' ; '.join(min_scanout_findings.CDC_50001_HEADER) + ' ;\n'
        + status_rows + '\n'
    )
    cdc_50008 = (
        '\t\tFAIL\nSeverity:\t\tLow\nNumber of violations:\t2\n'
        '; CDC-50008 - CDC Bus Constructed with Multi-bit Synchronizer Chains ;\n'
        '; ' + ' ; '.join(min_scanout_findings.CDC_50008_HEADER) + ' ;\n'
        + gray_rows + '\n'
    )
    cdc_50102 = (
        '\t\tFAIL\nSeverity:\t\tLow\nNumber of violations:\t4\n'
        '; CDC-50102 - Synchronizer after CDC Topology with Control Signal ;\n'
        '; ' + ' ; '.join(min_scanout_findings.CDC_50102_HEADER) + ' ;\n'
        + held_rows + '\n'
    )
    return cdc_50001, cdc_50008, cdc_50102


def _replace_section(report, rule_id, new_section):
    sections = re.split(r'(?m)^Status:', report)
    replaced = False
    for idx, sec in enumerate(sections[1:], start=1):
        if f'; {rule_id} - ' in sec:
            sections[idx] = new_section
            replaced = True
            break
    if not replaced:
        raise AssertionError('missing section ' + rule_id)
    return 'Status:'.join(sections)


class MinimalScanoutFindingsTests(unittest.TestCase):
    def setUp(self):
        self.temporary = tempfile.TemporaryDirectory(prefix='de25-min-cdc-test-')
        self.addCleanup(self.temporary.cleanup)
        self.root = Path(self.temporary.name) / 'fit'
        self.reports = self.root / 'combined/hps/project/output_files'
        self.mailbox = self.root / 'combined/hps/project/fes_mailbox'
        self.reports.mkdir(parents=True)
        self.mailbox.mkdir(parents=True)
        self.fixture = json.loads(gzip.decompress((Path(__file__).parent /
            'fixtures/de25_menu_timing.json.gz').read_bytes()))
        self.scanout_dir = Path(__file__).resolve().parents[1] / 'boards/de25nano/scanout'
        self.rtl_src = self.scanout_dir / 'fes_de25_min_scanout.v'
        self.sdc_src = self.scanout_dir / 'clocks_min.sdc'
        (self.mailbox / 'fes_de25_min_scanout.v').write_bytes(self.rtl_src.read_bytes())
        (self.mailbox / 'clocks.sdc').write_bytes(self.sdc_src.read_bytes())
        self.write_record()
        (self.reports / 'golden_top.sta.summary').write_text(self.fixture['golden_top.sta.summary'])

    def write_record(self, *, minimal_scanout=True, policy=min_scanout_findings.POLICY, extra_inputs=None):
        source_inputs = {
            'boards/de25nano/scanout/fes_de25_min_scanout.v': _sha(self.rtl_src),
            'boards/de25nano/scanout/clocks_min.sdc': _sha(self.sdc_src),
        }
        if extra_inputs:
            source_inputs.update(extra_inputs)
        params = {'core_id': 'fes.menu'}
        if minimal_scanout is not None:
            params['minimal_scanout'] = minimal_scanout
        if policy is not None:
            params['minimal_scanout_cdc_review_policy'] = policy
        record = {'format': 2, 'recipe': producer.RECIPE, 'parameters': params, 'source_inputs': source_inputs}
        (self.root.parent / 'build-inputs.json').write_text(json.dumps(record))

    def minimal_signoff_report(self):
        raw = self.fixture['golden_top.tq.drc.signoff.rpt']
        clean = re.sub(r'4 of (85|88) Rules Failed', r'0 of \1 Rules Failed', raw)
        clean = re.sub(r'(?m)^(; [A-Z]+-\d+ - [^;]+; (?:Critical|High|Medium|Low|Info)\s*;)\s*\d+\s*;', r'\1 0 ;', clean)
        clean = re.sub(r'(?m)^Status:\s*FAIL', 'Status:\t\tPASS', clean)
        clean = re.sub(r'(?m)^Number of violations:\s*\d+', 'Number of violations:\t0', clean)
        for name, count in (('TMC-20011', 2), ('TMC-20012', 30)):
            sec = next(s for s in re.split(r'(?m)^Status:', raw)[1:] if '; ' + name + ' - ' in s)
            clean = _replace_section(clean, name, sec)
            clean = re.sub(r'(?m)^(; ' + name + r' - [^;]+; High\s*;)\s*\d+\s*;', rf'\g<1> {count} ;', clean)
        rdc = (
            '\t\tFAIL\nSeverity:\t\tMedium\nNumber of violations:\t1\n'
            '; RDC-50003 - Multiple Asynchronous Reset Synchronizers in the Same Clock Domain ;\n'
            '; Reset Clock Domain ; Number of Reset Chains ; Reset Chain Register Heads ; Reset Sources ; Waived ;\n'
            '; fes_video_inst|video_clock|iopll_0_outclk0 ; 2 ; fes_video_inst|output_release[0] '
            'soc_inst|rst_controller_001|alt_rst_sync_uq1|altera_reset_synchronizer_int_chain[1] ; '
            'fes_video_inst|scanout_release fes_video_inst|config_reset|sync_regs[1] fes_video_inst|visible_allow ; ;\n'
        )
        clean = _replace_section(clean, 'RDC-50003', rdc)
        clean = re.sub(r'(?m)^(; RDC-50003 - [^;]+; Medium\s*;)\s*\d+\s*;', r'\g<1> 1 ;', clean)
        cdc_50001, cdc_50008, cdc_50102 = _format_cdc_sections()
        clean = _replace_section(clean, 'CDC-50001', cdc_50001)
        clean = _replace_section(clean, 'CDC-50008', cdc_50008)
        clean = _replace_section(clean, 'CDC-50102', cdc_50102)
        clean = re.sub(r'(?m)^(; CDC-50001 - [^;]+; High\s*;)\s*\d+\s*;', r'\g<1> 2 ;', clean)
        clean = re.sub(r'(?m)^(; CDC-50008 - [^;]+; Low\s*;)\s*\d+\s*;', r'\g<1> 2 ;', clean)
        clean = re.sub(r'(?m)^(; CDC-50102 - [^;]+; Low\s*;)\s*\d+\s*;', r'\g<1> 4 ;', clean)
        return clean.replace('0 of 85 Rules Failed', '6 of 85 Rules Failed')

    def test_admits_minimal_cdc_rows_and_full_menu_signoff(self):
        drc = 'Status:' + '\nStatus:'.join(_format_cdc_sections())
        entries = min_scanout_findings.findings(self.root, drc)
        self.assertEqual([e['id'] for e in entries], ['CDC-50001', 'CDC-50008', 'CDC-50102'])
        self.assertEqual([e['violations'] for e in entries], [2, 2, 4])
        self.assertTrue(all(e['basis'] == min_scanout_findings.POLICY for e in entries))

        (self.reports / 'golden_top.tq.drc.signoff.rpt').write_text(self.minimal_signoff_report())
        proof = {
            'vendor_hdmi_reference': {'policy': producer.async_inputs.vendor_reference.POLICY,
                                      'independent_pcb_timing_qualified': False},
            'output_reset_review': {'finding': {'id': 'RDC-50003', 'violations': 1}},
        }
        with mock.patch.object(producer.async_inputs, 'verify', return_value=proof):
            evidence = producer.timing_evidence(self.root, async_review='unit-wiring')
        self.assertTrue(evidence['package_timing_admission'])
        self.assertEqual(evidence['failed_rules'], 6)
        self.assertEqual(evidence['unreviewed_failed_rules'], 0)
        self.assertEqual({r['id'] for r in evidence['reviewed_findings']},
                         {'TMC-20011', 'TMC-20012', 'RDC-50003', 'CDC-50001', 'CDC-50008', 'CDC-50102'})

    def test_rejects_unknown_policy_or_missing_minimal_flag(self):
        self.write_record(policy='wrong-policy')
        with self.assertRaisesRegex(producer.BuildError, 'unknown policy'):
            min_scanout_findings.selected(self.root)
        self.write_record(minimal_scanout=False)
        with self.assertRaisesRegex(producer.BuildError, 'minimal_scanout=True'):
            min_scanout_findings.selected(self.root)
        self.write_record(minimal_scanout=None)
        with self.assertRaisesRegex(producer.BuildError, 'minimal_scanout=True'):
            min_scanout_findings.selected(self.root)
        self.write_record(policy=None)
        self.assertFalse(min_scanout_findings.selected(self.root))

    def test_rejects_mutated_missing_extra_or_waived_cdc_rows(self):
        cdc_50001, cdc_50008, cdc_50102 = _format_cdc_sections()
        base = 'Status:' + cdc_50001 + '\nStatus:' + cdc_50008 + '\nStatus:' + cdc_50102
        mutations = (
            base.replace('frame_started_ok_pix', 'frame_started_other_pix'),
            base.replace('|frame_underflow_cap', '|other_underflow_cap'),
            base.replace('; Reason ; Waived ;\n',
                         '; Reason ; Waived ;\n; extra ; row ; a ; b ; Asynchronous transfer ; ;\n'),
            base.replace('Asynchronous transfer ;  ;', 'Asynchronous transfer ; Yes ;'),
            base.replace('wr_gray_sys[*]', 'wr_gray_other[*]'),
            base.replace('arm_crop_sys', 'other_crop_sys'),
            base.replace('|fault_lane_cap[*]', '|other_cap[*]'),
            base.replace('Transfer Width ; Waived ;\n',
                         'Transfer Width ; Waived ;\n; extra ; row ; a ; b ; 2 ; CE-Type CDC Bus ; 1 ; ;\n'),
            base.replace('; CE-Type CDC Bus ; 1 ;  ;', '; CE-Type CDC Bus ; 1 ; Yes ;'),
            base.replace('; pll_inst|iopll_0_outclk0 ; 2 ;  ;', '; pll_inst|iopll_0_outclk0 ; 3 ;  ;'),
            'Status:' + cdc_50001 + '\nStatus:' + cdc_50008,
            'Status:' + cdc_50008 + '\nStatus:' + cdc_50102,
        )
        for changed in mutations:
            self.assertNotEqual(changed, base)
            with self.subTest(changed=changed[:80]), self.assertRaises(producer.BuildError):
                min_scanout_findings.findings(self.root, changed)

    def _single_path_crop_drc(self, prefix=min_scanout_findings.BASE):
        cdc_50001, cdc_50008, _ = _format_cdc_sections(prefix)
        _, _, rows_50102 = min_scanout_findings._expected_rows(prefix)
        crop = min_scanout_findings._crop_single_path_row(prefix)
        summary = (
            '; CDC-50002 - 1-Bit Asynchronous Transfer with Insufficient Constraints ; High ; 1 ; 0 ; synchronizer ;\n'
            '; CDC-50102 - Synchronizer after CDC Topology with Control Signal ; Low ; 3 ; 0 ; synchronizer ;\n'
        )
        cdc_50002 = (
            '\t\tFAIL\nSeverity:\t\tHigh\nNumber of violations:\t1\n'
            '; CDC-50002 - 1-Bit Asynchronous Transfer with Insufficient Constraints ;\n'
            '; ' + ' ; '.join(min_scanout_findings.CDC_50002_HEADER) + ' ;\n'
            '; ' + ' ; '.join(crop) + ' ;\n'
        )
        cdc_50102 = (
            '\t\tFAIL\nSeverity:\t\tLow\nNumber of violations:\t3\n'
            '; CDC-50102 - Synchronizer after CDC Topology with Control Signal ;\n'
            '; ' + ' ; '.join(min_scanout_findings.CDC_50102_HEADER) + ' ;\n'
            + '\n'.join('; ' + ' ; '.join(row) + ' ;' for row in rows_50102[1:]) + '\n'
        )
        return summary + 'Status:' + '\nStatus:'.join((cdc_50001, cdc_50002, cdc_50008, cdc_50102))

    def _ds_profile(self):
        from boards.de25nano.scanout import nds_bank, vendor_reference
        path = self.root.parent / 'build-inputs.json'
        record = json.loads(path.read_bytes())
        record.update(recipe=vendor_reference.NDS_RECIPE)
        record['parameters'].update(
            core_id='fes.nds', model='nds', programming_profile='de25-linux-computer-v1',
            standard_core=True, minimal_scanout=True, expansion_socket=False,
            hps_initialization='HPS FIRST', hdmi_output_policy=vendor_reference.POLICY,
            machine_clock_hz=100000000, system_clock_hz=100000000, audio_clock_requested_hz=12288000,
            audio_clock_reference_policy=vendor_reference.NDS_AUDIO_POLICY)
        record['source_inputs']['boards/de25nano/dreamcast/audio.py'] = _sha(
            self.scanout_dir.parent / 'dreamcast/audio.py')
        staged = {}
        for name in ('nds_bus.sv', 'nds_audio_mixer.sv'):
            source = self.mailbox / name
            source.write_text('direct ' + name)
            record['source_inputs']['cores/fes-nds/rtl/' + name] = _sha(source)
            staged['fes_mailbox/' + name] = _sha(source)
        (self.mailbox.parent.parent / 'inputs.json').write_text(json.dumps(
            {'standard_zx81': {'staged_source_sha256': staged}}))
        path.write_text(json.dumps(record))
        bank = dict(policy=nds_bank.POLICY, calibration_row=nds_bank.CDC_ROW,
                    coverage={'pcm': {'bits': [*range(6, 16), *range(22, 32)]}})
        stereo = dict(policy=vendor_reference.NDS_AUDIO_POLICY)
        return dict(bank=bank, stereo=stereo)

    def test_ds_combines_exact_bank_pcm_and_scanout_crossings(self):
        from boards.de25nano.scanout import audio_reference
        m = min_scanout_findings
        args = self._ds_profile()
        sdc = self.mailbox / 'nds-clocks.sdc'
        sdc.write_text('set fes_de25_min_scanout_base {' + m.STANDARD_BASE[:-1] + '}\n'
                       'source [file join [file dirname [info script]] clocks.sdc]\n')
        report = self._single_path_crop_drc(m.STANDARD_BASE)
        direct_pcm = (*m.NDS_PCM, '20', '')
        for header, extra in ((m.CDC_50002_HEADER, m.NDS_CAL), (m.CDC_50102_HEADER, direct_pcm)):
            anchor = '; ' + ' ; '.join(header) + ' ;\n'
            i = report.rindex(anchor) + len(anchor)
            report = report[:i] + '; ' + ' ; '.join(extra) + ' ;\n' + report[i:]
        report = report.replace('High ; 1 ;', 'High ; 2 ;').replace('Low ; 3 ;', 'Low ; 4 ;')
        report = report.replace('violations:\t1\n; CDC-50002', 'violations:\t2\n; CDC-50002')
        report = report.replace('violations:\t3\n; CDC-50102', 'violations:\t4\n; CDC-50102')
        direct = {name: _sha(self.mailbox / name) for name in ('nds_bus.sv', 'nds_audio_mixer.sv')}
        with (mock.patch.object(audio_reference, 'NDS_SDC', _sha(sdc)),
              mock.patch.object(m, 'NDS_DIRECT_DAC', direct)):
            result = m.findings(self.root, report, **args)
            self.assertEqual({r['id']: r['violations'] for r in result},
                             {'CDC-50001': 2, 'CDC-50002': 2, 'CDC-50008': 2, 'CDC-50102': 4})
            self.assertEqual(result[-1]['crossings'][-1]['transfer_width'], 20)
            wide = report.replace('CE-Type CDC Bus ; 20 ;', 'CE-Type CDC Bus ; 32 ;')
            with self.assertRaises(producer.BuildError):
                m.findings(self.root, wide, **args)
            lanes = args['bank']['coverage']['pcm']
            original_bits = lanes['bits']
            # Timing and DRC can agree on the wrong width. Only the
            # reviewed direct pair may omit the two six-bit groups.
            bus = self.mailbox / 'nds_bus.sv'
            old = bus.read_bytes()
            bus.write_text('selectable attenuation')
            with self.assertRaises(producer.BuildError):
                m.findings(self.root, report, **args)
            bus.write_bytes(old)
            lanes['bits'] = list(range(32))
            with self.assertRaises(producer.BuildError):
                m.findings(self.root, wide, **args)
            with mock.patch.object(m, 'NDS_DIRECT_DAC', {**direct, bus.name: 'other'}):
                result = m.findings(self.root, wide, **args)
                self.assertEqual(result[-1]['crossings'][-1]['transfer_width'], 32)
                with self.assertRaises(producer.BuildError):
                    m.findings(self.root, report, **args)
                lanes['bits'] = original_bits
                with self.assertRaises(producer.BuildError):
                    m.findings(self.root, report, **args)
                for invalid in ([], [0] * 32, list(range(31)), list(range(20)), [False, *range(1, 32)]):
                    lanes['bits'] = invalid
                    with self.subTest(bits=invalid), self.assertRaises(producer.BuildError):
                        m.findings(self.root, wide, **args)
            lanes['bits'] = original_bits
            for key in args:
                for evidence in (None, {}, dict(policy='other')):
                    with self.subTest(key=key, evidence=evidence), self.assertRaises(producer.BuildError):
                        m.findings(self.root, report, **dict(args, **{key: evidence}))
            for extra in (m.NDS_CAL, direct_pcm):
                original = '; ' + ' ; '.join(extra) + ' ;\n'
                for invalid in ('', original * 2, *(original.replace(c, 'other') for c in extra[:-1]),
                                original.replace(' ;  ;', ' ; Yes ;')):
                    with self.subTest(invalid=invalid), self.assertRaises(producer.BuildError):
                        m.findings(self.root, report.replace(original, invalid), **args)
            sdc.write_text(sdc.read_text() + '# altered\n')
            with self.assertRaises(producer.BuildError):
                m.findings(self.root, report, **args)

    def test_admits_crop_crossing_under_cdc_50002_when_fit_leaves_one_path(self):
        drc = self._single_path_crop_drc()
        entries = min_scanout_findings.findings(self.root, drc)
        self.assertEqual([e['id'] for e in entries], ['CDC-50001', 'CDC-50002', 'CDC-50008', 'CDC-50102'])
        self.assertEqual([e['violations'] for e in entries], [2, 1, 2, 3])
        single = entries[1]['crossings']
        self.assertEqual([c['source_nodes'] for c in single], [min_scanout_findings.BASE + 'arm_crop_sys'])
        self.assertEqual(single[0]['qualifier'], min_scanout_findings.ARM_CROP_SINGLE_PATH_QUALIFIER)
        self.assertNotIn('chain_length', single[0])
        self.assertNotIn(min_scanout_findings.BASE + 'arm_crop_sys',
                         [c['source_nodes'] for c in entries[3]['crossings']])

        self.write_record(extra_inputs={})
        record = json.loads((self.root.parent / 'build-inputs.json').read_text())
        record['parameters']['standard_core'] = True
        std_sdc = self.scanout_dir.parent / 'zx81/hps/standard-min-clocks.sdc'
        record['source_inputs']['boards/de25nano/zx81/hps/standard-min-clocks.sdc'] = _sha(std_sdc)
        (self.root.parent / 'build-inputs.json').write_text(json.dumps(record))
        (self.mailbox / 'standard-clocks.sdc').write_bytes(std_sdc.read_bytes())
        entries = min_scanout_findings.findings(
            self.root, self._single_path_crop_drc(min_scanout_findings.STANDARD_BASE))
        self.assertEqual([e['id'] for e in entries], ['CDC-50001', 'CDC-50002', 'CDC-50008', 'CDC-50102'])

    def test_crop_crossing_is_carried_by_exactly_one_rule(self):
        base = self._single_path_crop_drc()
        crop = '; ' + ' ; '.join(min_scanout_findings._crop_single_path_row(min_scanout_findings.BASE)) + ' ;\n'
        _, _, rows_50102 = min_scanout_findings._expected_rows(min_scanout_findings.BASE)
        held_crop = '; ' + ' ; '.join(rows_50102[0]) + ' ;\n'
        mutations = (
            # Crop in both rules.
            base.replace('Transfer Width ; Waived ;\n', 'Transfer Width ; Waived ;\n' + held_crop),
            # CDC-50002 reports violations but not the crop crossing.
            base.replace(crop, '; other_sys ; other_pix ; a ; b ; Asynchronous transfer ;  ;\n'),
            # An extra CDC-50002 row besides the crop crossing.
            base.replace(crop, crop + '; other_sys ; other_pix ; a ; b ; Asynchronous transfer ;  ;\n'),
            # Waived, mis-clocked or re-reasoned crop rows.
            base.replace(crop, crop.replace(' ;  ;\n', ' ; Yes ;\n')),
            base.replace(crop, crop.replace('Asynchronous transfer', 'Other reason')),
            base.replace(crop, crop.replace('pll_inst|iopll_0_outclk0', 'other_clock')),
            # CDC-50002 summary lists violations but no detail table.
            'Status:'.join(sec for sec in base.split('Status:') if crop not in sec),
        )
        for changed in mutations:
            self.assertNotEqual(changed, base)
            with self.subTest(changed=changed[:120]), self.assertRaises(producer.BuildError):
                min_scanout_findings.findings(self.root, changed)

        # A CDC-50002 summary at zero keeps all four rows in CDC-50102.
        cdc_50001, cdc_50008, cdc_50102 = _format_cdc_sections()
        zero = ('; CDC-50002 - 1-Bit Asynchronous Transfer with Insufficient Constraints ; High ; 0 ; 0 ; ;\n'
                + 'Status:' + '\nStatus:'.join((cdc_50001, cdc_50008, cdc_50102)))
        entries = min_scanout_findings.findings(self.root, zero)
        self.assertEqual([e['id'] for e in entries], ['CDC-50001', 'CDC-50008', 'CDC-50102'])
        self.assertEqual(entries[2]['violations'], 4)

    def test_rejects_modified_or_symlinked_compiled_sources(self):
        drc = 'Status:' + '\nStatus:'.join(_format_cdc_sections())
        for name in ('fes_de25_min_scanout.v', 'clocks.sdc'):
            target = self.mailbox / name
            original = target.read_bytes()
            try:
                target.write_bytes(original + b'\n')
                with self.assertRaisesRegex(producer.BuildError, 'differs from reviewed source'):
                    min_scanout_findings.findings(self.root, drc)
                target.unlink()
                os.symlink(self.rtl_src if name.endswith('.v') else self.sdc_src, target)
                with self.assertRaisesRegex(producer.BuildError, 'missing or symlinked'):
                    min_scanout_findings.findings(self.root, drc)
            finally:
                if target.is_symlink() or target.exists():
                    target.unlink()
                target.write_bytes(original)

        self.write_record(extra_inputs={'boards/de25nano/scanout/clocks_min.sdc': '0' * 64})
        with self.assertRaisesRegex(producer.BuildError, 'build-inputs.json source_inputs'):
            min_scanout_findings.findings(self.root, drc)

    def test_pr_revision_cannot_inherit_minimal_scanout_review(self):
        static_fixture = json.loads(gzip.decompress((Path(__file__).parent /
            'fixtures/de25_static_timing.json.gz').read_bytes()))
        raw = static_fixture['golden_top.tq.drc.signoff.rpt']
        drc = re.sub(r'\d+ of (85|88) Rules Failed', r'3 of \1 Rules Failed', raw)
        drc = re.sub(r'(?m)^(; [A-Z]+-\d+ - [^;]+; (?:Critical|High|Medium|Low|Info)\s*;)\s*\d+\s*;', r'\1 0 ;', drc)
        drc = re.sub(r'(?m)^Status:\s*FAIL', 'Status:\t\tPASS', drc)
        drc = re.sub(r'(?m)^Number of violations:\s*\d+', 'Number of violations:\t0', drc)
        cdc_50001, cdc_50008, cdc_50102 = _format_cdc_sections()
        drc = _replace_section(drc, 'CDC-50001', cdc_50001)
        drc = _replace_section(drc, 'CDC-50008', cdc_50008)
        drc = _replace_section(drc, 'CDC-50102', cdc_50102)
        drc = re.sub(r'(?m)^(; CDC-50001 - [^;]+; High\s*;)\s*\d+\s*;', r'\g<1> 2 ;', drc)
        drc = re.sub(r'(?m)^(; CDC-50008 - [^;]+; Low\s*;)\s*\d+\s*;', r'\g<1> 2 ;', drc)
        drc = re.sub(r'(?m)^(; CDC-50102 - [^;]+; Low\s*;)\s*\d+\s*;', r'\g<1> 4 ;', drc)
        (self.reports / 'base.tq.drc.signoff.rpt').write_text(drc)
        (self.reports / 'base.sta.summary').write_text(static_fixture['golden_top.sta.summary'])
        evidence = producer.timing_evidence(self.root, revision='base')
        self.assertEqual(evidence['reviewed_findings'], [])
        self.assertFalse(evidence['package_timing_admission'])

    def test_standard_core_minimal_scanout_binds_standard_sdc_and_display_memory_hierarchy(self):
        std_sdc = Path(__file__).resolve().parents[1] / 'boards/de25nano/zx81/hps/standard-min-clocks.sdc'
        (self.mailbox / 'standard-clocks.sdc').write_bytes(std_sdc.read_bytes())
        record = {
            'format': 2,
            'recipe': 'boards/de25nano/producers/build_zx81_package.py',
            'parameters': {
                'core_id': 'fes.zx81',
                'standard_core': True,
                'minimal_scanout': True,
                'minimal_scanout_cdc_review_policy': min_scanout_findings.POLICY,
            },
            'source_inputs': {
                'boards/de25nano/scanout/fes_de25_min_scanout.v': _sha(self.rtl_src),
                'boards/de25nano/scanout/clocks_min.sdc': _sha(self.sdc_src),
                'boards/de25nano/zx81/hps/standard-min-clocks.sdc': _sha(std_sdc),
            },
        }
        (self.root.parent / 'build-inputs.json').write_text(json.dumps(record))
        drc = 'Status:' + '\nStatus:'.join(_format_cdc_sections(min_scanout_findings.STANDARD_BASE))
        entries = min_scanout_findings.findings(self.root, drc)
        self.assertEqual([e['id'] for e in entries], ['CDC-50001', 'CDC-50008', 'CDC-50102'])
        self.assertIn('standard-clocks.sdc', entries[0]['compiled_files_sha256'])
        self.assertTrue(all(
            c['source_nodes'].startswith(min_scanout_findings.STANDARD_BASE)
            for e in entries for c in e['crossings']
        ))
        (self.mailbox / 'standard-clocks.sdc').write_bytes(std_sdc.read_bytes() + b'\n')
        with self.assertRaisesRegex(producer.BuildError, 'differs from reviewed source'):
            min_scanout_findings.findings(self.root, drc)

    def test_standard_core_allows_cdc_50001_passing_with_zero_violations(self):
        std_sdc = Path(__file__).resolve().parents[1] / 'boards/de25nano/zx81/hps/standard-min-clocks.sdc'
        (self.mailbox / 'standard-clocks.sdc').write_bytes(std_sdc.read_bytes())
        record = {
            'format': 2,
            'recipe': 'boards/de25nano/producers/build_zx81_package.py',
            'parameters': {
                'core_id': 'fes.zx81',
                'standard_core': True,
                'minimal_scanout': True,
                'minimal_scanout_cdc_review_policy': min_scanout_findings.POLICY,
            },
            'source_inputs': {
                'boards/de25nano/scanout/fes_de25_min_scanout.v': _sha(self.rtl_src),
                'boards/de25nano/scanout/clocks_min.sdc': _sha(self.sdc_src),
                'boards/de25nano/zx81/hps/standard-min-clocks.sdc': _sha(std_sdc),
            },
        }
        (self.root.parent / 'build-inputs.json').write_text(json.dumps(record))
        _, cdc_50008, cdc_50102 = _format_cdc_sections(min_scanout_findings.STANDARD_BASE)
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
            with self.assertRaises(producer.BuildError):
                min_scanout_findings.findings(self.root, bad)

    def test_non_standard_core_allows_cdc_50001_passing_with_zero_violations_and_fails_closed(self):
        cdc_50001, cdc_50008, cdc_50102 = _format_cdc_sections()
        cdc_50001_pass = (
            '\t\tPASS\nSeverity:\t\tHigh\nNumber of violations: \t0\n'
            '; CDC-50001 - 1-Bit Asynchronous Transfer Not Synchronized ;\n'
        )
        summary = '; CDC-50001 - 1-Bit Asynchronous Transfer Not Synchronized ; High ; 0 ; 0 ; synchronizer ;\n'
        drc = summary + 'Status:' + '\nStatus:'.join((cdc_50001_pass, cdc_50008, cdc_50102))
        entries = min_scanout_findings.findings(self.root, drc)
        self.assertEqual([e['id'] for e in entries], ['CDC-50008', 'CDC-50102'])
        self.assertEqual([e['violations'] for e in entries], [2, 4])
        self.assertTrue(all(e['basis'] == min_scanout_findings.POLICY for e in entries))

        # Full menu timing_evidence admits a clean zero-violation CDC-50001 pass.
        full_drc = self.minimal_signoff_report()
        full_drc = _replace_section(full_drc, 'CDC-50001', cdc_50001_pass)
        full_drc = re.sub(r'(?m)^(; CDC-50001 - [^;]+; High\s*;)\s*\d+\s*;', r'\g<1> 0 ;', full_drc)
        full_drc = full_drc.replace('6 of 85 Rules Failed', '5 of 85 Rules Failed')
        (self.reports / 'golden_top.tq.drc.signoff.rpt').write_text(full_drc)
        proof = {
            'vendor_hdmi_reference': {'policy': producer.async_inputs.vendor_reference.POLICY,
                                      'independent_pcb_timing_qualified': False},
            'output_reset_review': {'finding': {'id': 'RDC-50003', 'violations': 1}},
        }
        with mock.patch.object(producer.async_inputs, 'verify', return_value=proof):
            evidence = producer.timing_evidence(self.root, async_review='unit-wiring')
        self.assertTrue(evidence['package_timing_admission'])
        self.assertEqual(evidence['failed_rules'], 5)
        self.assertEqual(evidence['unreviewed_failed_rules'], 0)
        self.assertEqual({r['id'] for r in evidence['reviewed_findings']},
                         {'TMC-20011', 'TMC-20012', 'RDC-50003', 'CDC-50008', 'CDC-50102'})

        # Fail closed on missing section, non-PASS status, non-zero violations,
        # waived summary, detail rows present, duplicate sections, or summary tampering.
        bad_cases = (
            'Status:' + '\nStatus:'.join((cdc_50008, cdc_50102)),
            drc.replace('\t\tPASS\n', '\t\tFAIL\n'),
            drc.replace('Number of violations: \t0\n', 'Number of violations: \t1\n'),
            drc.replace('High ; 0 ; 0 ;', 'High ; 1 ; 0 ;'),
            drc.replace('High ; 0 ; 0 ;', 'High ; 0 ; 1 ;'),
            drc.replace(
                '; CDC-50001 - 1-Bit Asynchronous Transfer Not Synchronized ;\n',
                '; CDC-50001 - 1-Bit Asynchronous Transfer Not Synchronized ;\n; '
                + ' ; '.join(min_scanout_findings.CDC_50001_HEADER) + ' ;\n',
            ),
            drc.replace(
                '; CDC-50001 - 1-Bit Asynchronous Transfer Not Synchronized ;\n',
                '; CDC-50001 - 1-Bit Asynchronous Transfer Not Synchronized ;\n'
                '; extra ; row ; a ; b ; Asynchronous transfer ; ;\n',
            ),
            drc + '\nStatus:' + cdc_50001_pass,
            'Status:' + '\nStatus:'.join((
                cdc_50001,
                '\t\tPASS\nSeverity:\t\tLow\nNumber of violations: \t0\n'
                '; CDC-50008 - CDC Bus Constructed with Multi-bit Synchronizer Chains ;\n',
                cdc_50102,
            )),
            'Status:' + '\nStatus:'.join((
                cdc_50001,
                cdc_50008,
                '\t\tPASS\nSeverity:\t\tLow\nNumber of violations: \t0\n'
                '; CDC-50102 - Synchronizer after CDC Topology with Control Signal ;\n',
            )),
        )
        for bad in bad_cases:
            with self.subTest(bad=bad[:120]), self.assertRaises(producer.BuildError):
                min_scanout_findings.findings(self.root, bad)

    def test_admits_single_row_cdc_50001_subset_for_menu_and_standard_core(self):
        std_sdc = Path(__file__).resolve().parents[1] / 'boards/de25nano/zx81/hps/standard-min-clocks.sdc'
        proof = {
            'vendor_hdmi_reference': {'policy': producer.async_inputs.vendor_reference.POLICY,
                                      'independent_pcb_timing_qualified': False},
            'output_reset_review': {'finding': {'id': 'RDC-50003', 'violations': 1}},
        }
        for standard_core in (False, True):
            prefix = min_scanout_findings.STANDARD_BASE if standard_core else min_scanout_findings.BASE
            rows_50001, _, _ = min_scanout_findings._expected_rows(prefix)
            _, cdc_50008, cdc_50102 = _format_cdc_sections(prefix)
            if standard_core:
                (self.mailbox / 'standard-clocks.sdc').write_bytes(std_sdc.read_bytes())
                record = {
                    'format': 2,
                    'recipe': 'boards/de25nano/producers/build_zx81_package.py',
                    'parameters': {
                        'core_id': 'fes.zx81',
                        'standard_core': True,
                        'minimal_scanout': True,
                        'minimal_scanout_cdc_review_policy': min_scanout_findings.POLICY,
                    },
                    'source_inputs': {
                        'boards/de25nano/scanout/fes_de25_min_scanout.v': _sha(self.rtl_src),
                        'boards/de25nano/scanout/clocks_min.sdc': _sha(self.sdc_src),
                        'boards/de25nano/zx81/hps/standard-min-clocks.sdc': _sha(std_sdc),
                    },
                }
                (self.root.parent / 'build-inputs.json').write_text(json.dumps(record))
            else:
                self.write_record()

            for single_row in rows_50001:
                section = (
                    '\t\tFAIL\nSeverity:\t\tHigh\nNumber of violations:\t1\n'
                    '; CDC-50001 - 1-Bit Asynchronous Transfer Not Synchronized ;\n'
                    '; ' + ' ; '.join(min_scanout_findings.CDC_50001_HEADER) + ' ;\n'
                    '; ' + ' ; '.join(single_row) + ' ;\n'
                )
                drc = 'Status:' + '\nStatus:'.join((section, cdc_50008, cdc_50102))
                entries = min_scanout_findings.findings(self.root, drc)
                self.assertEqual([e['id'] for e in entries], ['CDC-50001', 'CDC-50008', 'CDC-50102'])
                self.assertEqual(entries[0]['violations'], 1)
                self.assertEqual([c['source_nodes'] for c in entries[0]['crossings']], [single_row[0]])
                if not standard_core:
                    full_drc = _replace_section(self.minimal_signoff_report(), 'CDC-50001', section)
                    full_drc = re.sub(r'(?m)^(; CDC-50001 - [^;]+; High\s*;)\s*\d+\s*;', r'\g<1> 1 ;', full_drc)
                    (self.reports / 'golden_top.tq.drc.signoff.rpt').write_text(full_drc)
                    with mock.patch.object(producer.async_inputs, 'verify', return_value=proof):
                        evidence = producer.timing_evidence(self.root, async_review='unit-wiring')
                    self.assertTrue(evidence['package_timing_admission'])
                    self.assertEqual(evidence['unreviewed_failed_rules'], 0)
                    [c50001] = [r for r in evidence['reviewed_findings'] if r['id'] == 'CDC-50001']
                    self.assertEqual(c50001['violations'], 1)

            # Fail closed on empty FAIL table, duplicate rows, unknown row, or waived row.
            dup_row = rows_50001[1]
            unknown_row = (prefix + 'frame_complete_ok_pix', prefix + 'frame_complete_ok_cap',
                           min_scanout_findings.PIXEL_CLOCK, min_scanout_findings.SYS_CLOCK,
                           'Asynchronous transfer', '')
            waived_row = (*rows_50001[0][:-1], 'Yes')
            for bad_rows in (
                (),
                (dup_row, dup_row),
                (rows_50001[0], unknown_row),
                (waived_row,),
            ):
                body = ''.join('; ' + ' ; '.join(row) + ' ;\n' for row in bad_rows)
                bad_sec = (
                    f'\t\tFAIL\nSeverity:\t\tHigh\nNumber of violations:\t{len(bad_rows)}\n'
                    '; CDC-50001 - 1-Bit Asynchronous Transfer Not Synchronized ;\n'
                    '; ' + ' ; '.join(min_scanout_findings.CDC_50001_HEADER) + ' ;\n'
                    + body
                )
                bad_drc = 'Status:' + '\nStatus:'.join((bad_sec, cdc_50008, cdc_50102))
                with self.subTest(standard_core=standard_core, bad_rows=bad_rows), self.assertRaises(
                        producer.BuildError):
                    min_scanout_findings.findings(self.root, bad_drc)

    def test_sdc_files_keep_exact_24_reg_frame_end_meta_and_optional_ack_guard(self):
        scanout = Path(__file__).resolve().parents[1] / 'boards/de25nano/scanout'
        rtl = (scanout / 'fes_de25_min_scanout.v').read_text()
        self.assertNotIn('noprune', rtl)
        self.assertIn('g_complete_frame_ack', rtl)
        self.assertIn('g_no_complete_frame_ack', rtl)
        self.assertIn('parameter integer FIFO_ADDR_BITS = 12', rtl)
        self.assertIn("parameter [8:0] MAX_OUTSTANDING_BEATS = 9'd511", rtl)
        self.assertIn("fifo_used_cap = (|fifo_used_ext[FIFO_ADDR_BITS+12:12]) ? 12'hfff : fifo_used_ext[11:0];", rtl)
        hw_tcl = (scanout / 'fes_de25_min_scanout_hw.tcl').read_text()
        self.assertIn('add_parameter FIFO_ADDR_BITS INTEGER 12', hw_tcl)
        for name in ('clocks_min.sdc', 'clocks_min_dreamcast.sdc'):
            text = (scanout / name).read_text()
            with self.subTest(sdc=name):
                self.assertNotIn('minimum', text)
                self.assertIn('[_min_scanout_logical_regs $min_base [list $src] 13 ', text)
                self.assertIn('[get_collection_size $dst_regs] != 13 || [get_collection_size $dst_pins] != 13', text)
                self.assertNotIn('[_min_scanout_logical_regs $min_base [list $src] 12 ', text)
                self.assertNotIn('[_min_scanout_logical_regs $min_base [list $src] 10 ', text)
                self.assertIn('{frame_underflow_cap fault_h_cap[*] fault_v_cap[*] fault_lane_cap[*]} 24', text)
                self.assertNotIn('{frame_complete_ok_cap frame_underflow_cap fault_h_cap[*] fault_v_cap[*] fault_lane_cap[*]}', text)
                self.assertIn('g_complete_frame_ack|frame_complete_ok_pix', text)
                self.assertIn('g_complete_frame_ack|frame_complete_ok_cap', text)

    @unittest.skipUnless(shutil.which('verilator'), 'Verilator is required to lint fes_de25_min_scanout')
    def test_fes_de25_min_scanout_lints_clean_for_both_ack_modes(self):
        misteross = Path(__file__).resolve().parents[1]
        scanout = misteross / 'boards/de25nano/scanout'
        for params in (
            ("-GCOMPLETE_FRAME_ACK=1'b0", "-GCROP_RESET_SYNC=1'b0"),
            ("-GCOMPLETE_FRAME_ACK=1'b1", "-GCROP_RESET_SYNC=1'b0"),
            ("-GCOMPLETE_FRAME_ACK=1'b1", "-GCROP_RESET_SYNC=1'b1"),
        ):
            with self.subTest(params=params):
                result = subprocess.run(
                    ['verilator', *lint_config(), '--lint-only', '--top-module', 'fes_de25_min_scanout',
                     '-Wall', '-Wno-UNUSEDSIGNAL', '-Wno-DECLFILENAME', '-Wno-SYNCASYNCNET',
                     '-I' + str(scanout), *params, str(scanout / 'fes_de25_min_scanout.v')],
                    cwd=misteross, capture_output=True, text=True,
                )
                self.assertEqual(result.returncode, 0, result.stderr[-2000:])


if __name__ == '__main__':
    unittest.main()

"""Canonical DE25 build identity and complete compiler-report admission."""
import copy
import gzip
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import tempfile
import tomllib
import unittest
from types import SimpleNamespace
from unittest.mock import patch
from unittest import mock

from boards.de25nano.producers import build_menu_package as producer
from boards.de25nano.package.core_package import PackageError, encode_manifest
from boards.de25nano.package.export_core_package import build_identity, verify_record_source_at_revision


class DE25MenuPackageTests(unittest.TestCase):
    def setUp(self):
        self.temporary = tempfile.TemporaryDirectory(prefix='de25-menu-package-test-')
        self.addCleanup(self.temporary.cleanup)
        self.root = Path(self.temporary.name) / 'fit'
        self.reports = self.root / 'combined/hps/project/output_files'
        self.reports.mkdir(parents=True)
        self.fixture = json.loads(gzip.decompress((Path(__file__).parent /
            'fixtures/de25_menu_timing.json.gz').read_bytes()))
        self.write_reports()

    def write_reports(self, signoff=None, summary=None):
        for name, value in [('golden_top.tq.drc.signoff.rpt', signoff), ('golden_top.sta.summary', summary)]:
            (self.reports / name).write_text(self.fixture[name] if value is None else value)

    def passing_signoff(self):
        text = re.sub(r'4 of (85|88) Rules Failed', r'0 of \1 Rules Failed',
                      self.fixture['golden_top.tq.drc.signoff.rpt'])
        text = re.sub(r'(?m)^(; [A-Z]+-\d+ - [^;]+; (?:Critical|High|Medium|Low|Info)\s*;)\s*\d+\s*;', r'\1 0 ;', text)
        text = re.sub(r'(?m)^Status:\s*FAIL', 'Status:\t\tPASS', text)
        return re.sub(r'(?m)^Number of violations:\s*\d+', 'Number of violations:\t0', text)

    def test_ds_compile_only_retains_raw_rules_and_cannot_admit_without_fitted_reviews(self):
        from boards.de25nano.scanout import vendor_reference
        identifications = (dict(parameters=dict(core_id='fes.nds'), recipe=producer.RECIPE),
                           dict(parameters={}, recipe=vendor_reference.NDS_RECIPE),
                           dict(parameters=dict(audio_clock_reference_policy=vendor_reference.NDS_AUDIO_POLICY),
                                recipe=producer.RECIPE))
        for record in identifications:
            with self.subTest(record=record):
                (self.root.parent / 'build-inputs.json').write_text(json.dumps(record))
                self.write_reports()
                evidence = producer.timing_evidence(self.root)
                self.assertEqual(evidence['unreviewed_failed_rules'], 4)
                self.assertEqual(evidence['reviewed_findings'], [])
                self.assertFalse(evidence['package_timing_admission'])
                self.write_reports(signoff=self.passing_signoff())
                evidence = producer.timing_evidence(self.root)
                self.assertEqual(evidence['unreviewed_failed_rules'], 0)
                self.assertFalse(evidence['package_timing_admission'])
                with patch.object(producer.async_inputs, 'verify', return_value={}):
                    with self.assertRaisesRegex(producer.BuildError, 'requires all clock'):
                        producer.timing_evidence(self.root, async_review=self.root)

    def test_actual_compiler_report_preserves_all_four_failed_rule_families(self):
        evidence = producer.timing_evidence(self.root)
        self.assertEqual(evidence['signoff_rules'], 85)
        self.assertEqual(evidence['failed_rules'], 4)
        self.assertEqual(len(evidence['timing_checks']), 74)
        self.assertTrue(evidence['all_reported_timing_pass'])
        self.assertFalse(evidence['package_timing_admission'])
        self.assertEqual({r['id'] for r in evidence['rules'] if r['violations']},
                         {'TMC-20012', 'TMC-20011', 'RDC-50003', 'RES-50101'})

    def test_zero_findings_require_both_summary_and_rule_details(self):
        self.write_reports(signoff=self.passing_signoff())
        self.assertTrue(producer.timing_evidence(self.root)['package_timing_admission'])
        hidden_failure = self.passing_signoff().replace('Status:\t\tPASS', 'Status:\t\tFAIL', 1)
        self.write_reports(signoff=hidden_failure)
        with self.assertRaisesRegex(producer.BuildError, 'differs from rule details'):
            producer.timing_evidence(self.root)

    def test_pr_revision_reports_are_independent_and_refuse_inherited_reviews(self):
        self.fixture = json.loads(gzip.decompress((Path(__file__).parent /
            'fixtures/de25_static_timing.json.gz').read_bytes()))
        for revision in ('base', 'persona_a', 'persona_b'):
            (self.reports / (revision + '.tq.drc.signoff.rpt')).write_text(self.passing_signoff())
            (self.reports / (revision + '.sta.summary')).write_text(self.fixture['golden_top.sta.summary'])
            evidence = producer.timing_evidence(self.root, revision=revision)
            self.assertTrue(evidence['package_timing_admission'])
            self.assertEqual(set(evidence['reports_sha256']),
                {revision + '.sta.summary', revision + '.tq.drc.signoff.rpt'})
            for kwargs in ({'async_review': 'foreign'}, {'audio_review': 'foreign'}):
                with self.assertRaisesRegex(producer.BuildError, 'cannot inherit'):
                    producer.timing_evidence(self.root, revision=revision, **kwargs)
        # A failing revision must not read another revision's passing reports.
        (self.reports / 'persona_b.tq.drc.signoff.rpt').write_text(
            self.fixture['golden_top.tq.drc.signoff.rpt'])
        self.assertFalse(producer.timing_evidence(self.root, revision='persona_b')['package_timing_admission'])
        self.assertTrue(producer.timing_evidence(self.root, revision='base')['package_timing_admission'])
        with self.assertRaisesRegex(producer.BuildError, 'unknown DE25 timing revision'):
            producer.timing_evidence(self.root, revision='../base')
        missing = self.passing_signoff().replace('BBD-60000', 'BBD-69999')
        (self.reports / 'base.tq.drc.signoff.rpt').write_text(missing)
        with self.assertRaisesRegex(producer.BuildError, 'missing PR partition-boundary'):
            producer.timing_evidence(self.root, revision='base')

    def test_waived_findings_cannot_admit_a_package(self):
        text = self.passing_signoff()
        text = re.sub(r'(?m)^(; TMC-20012 - [^;]+; High\s*;\s*0\s*;)\s*0\s*;', r'\1 1 ;', text)
        self.write_reports(signoff=text)
        self.assertFalse(producer.timing_evidence(self.root)['package_timing_admission'])

    def test_missing_duplicate_or_inconsistent_signoff_inventory_is_rejected(self):
        text = self.fixture['golden_top.tq.drc.signoff.rpt']
        mutations = [text.replace('4 of 85', '3 of 85'), text.replace('4 of 85', '4 of 84'),
                     re.sub(r'(?m)^; CDC-50001 - [^\n]+\n', '', text),
                     text.replace('CDC-50001 - ', 'CDC-50002 - ')]
        for changed in mutations:
            with self.subTest(change=changed[:40]):
                self.write_reports(signoff=changed)
                with self.assertRaises(producer.BuildError):
                    producer.timing_evidence(self.root)

    def test_every_timing_type_and_clock_must_parse_with_finite_nonnegative_slack(self):
        text = self.fixture['golden_top.sta.summary']
        for changed in (text.replace('Slack : 3.119', 'Slack : -0.001'),
                        text.replace('Slack : 3.119', 'Slack : NaN'),
                        text.replace('Slack : 3.119', 'Slack : Infinity')):
            self.write_reports(summary=changed)
            self.assertFalse(producer.timing_evidence(self.root)['package_timing_admission'])
        for changed in (text.replace("Setup 'pll_inst|iopll_0_outclk0'", "Setup 'unexpected'"),
                        text.replace('Slack : 3.119', 'Slack : missing'),
                        text + text[:text.index("Type  : Setup 'fes_video_inst")]):
            with self.subTest(change=changed[:40]):
                self.write_reports(summary=changed)
                with self.assertRaises(producer.BuildError):
                    producer.timing_evidence(self.root)

    def test_setup_data_delay_is_checked_when_present_without_replacing_required_families(self):
        # This family is emitted by the real BRAM ZX81 fit, while the MENU
        # fixture has none. It grants no exception to a failing timing row.
        row = ("Type  : Setup Data Delay 'fes_video_inst|video_clock|iopll_0_outclk0'\n"
               "Slack : 5.944\nTNS   : 0.000\nCorner: Slow fix4 0C Model\n\n")
        summary = self.fixture['golden_top.sta.summary']
        self.write_reports(signoff=self.passing_signoff(), summary=summary + row)
        result = producer.timing_evidence(self.root)
        self.assertTrue(result['package_timing_admission'])
        self.assertEqual(result['timing_checks'][-1]['type'], 'Setup Data Delay')
        for before, after in (('5.944', '-0.001'), ('5.944', 'NaN'),
                              ('5.944', 'Infinity'), ('0.000', '-0.001')):
            with self.subTest(mutation=after):
                self.write_reports(signoff=self.passing_signoff(), summary=summary + row.replace(before, after))
                self.assertFalse(producer.timing_evidence(self.root)['package_timing_admission'])
        for changed in (summary + row + row, summary + row.replace('TNS   : 0.000\n', ''),
                        summary + row.replace('Setup Data Delay', 'Unknown Data Delay'),
                        summary.replace("Setup 'pll_inst|iopll_0_outclk0'", "Setup Data Delay 'pll_inst|iopll_0_outclk0'")):
            with self.subTest(summary=changed[-100:]):
                self.write_reports(summary=changed)
                with self.assertRaises(producer.BuildError):
                    producer.timing_evidence(self.root)

    def async_reports(self, directory):
        fixture = json.loads(gzip.decompress((Path(__file__).parent /
            'fixtures/de25_async_inputs.json.gz').read_bytes()))
        directory.mkdir(parents=True, exist_ok=True)
        for name, text in fixture.items():
            (directory / name).write_text(text)
        return fixture

    def prepare_async_fit(self):
        revision, captured, identities, execution = self.prepare_repository()
        record = producer.create_build_record(self.root, 'https://github.com/fes-system/fes', revision,
                                               identities, execution, captured)
        # These retained reports predate the numerical video-output profile.
        # Keep that historical fixture explicit; production records select it.
        fields = json.loads(record)
        fields['parameters'].pop('edid')
        fields['parameters'].pop('mode_1080p', None)
        fields['parameters']['pixel_clock_hz'] = 74250000
        fields['parameters'].pop('hdmi_video_timing_policy')
        fields['parameters'].pop('hdmi_output_reset_review_policy')
        fields['parameters'].pop('minimal_scanout_cdc_review_policy')
        record = producer.encode_build_record(producer.with_identities(fields))
        (self.root.parent / 'build-inputs.json').write_bytes(record)
        hps = self.root / 'combined/hps'
        (hps / 'inputs.json').write_text(json.dumps({'fes_revision': revision,
            'scanout': {'build_id': build_identity(record)}}))
        (hps / 'generation.json').write_text('{}')
        (hps / 'linux-boot.core.rbf').write_bytes(b'fitted RBF fixture')
        (hps / 'project/golden_top.qsf').write_text('fitted project fixture')
        database = hps / 'project/qdb/final.cdb'
        database.parent.mkdir()
        database.write_bytes(b'fitted database fixture')
        return hps

    def collect_async_fixture(self):
        def report(command, **kwargs):
            self.assertEqual(kwargs['timeout'], 240)
            self.assertTrue(kwargs['check'])
            self.assertNotEqual(Path(command[-2]), self.root / 'combined/hps/project')
            self.assertTrue((Path(command[-2]) / 'qdb/final.cdb').is_file())
            self.async_reports(Path(command[-1]))
        with mock.patch.object(producer.async_inputs.subprocess, 'run', side_effect=report):
            return producer.async_inputs.collect(self.root, Path('/usr/bin/python3'))

    def test_actual_fitted_input_reports_require_the_reviewed_topology_timing_and_mtbf(self):
        directory = self.root.parent / 'reports'
        self.async_reports(directory)
        proof = producer.async_inputs.review_reports(directory)
        self.assertEqual(set(proof), {'HDMI_I2C_SDA', 'HDMI_TX_INT'})
        self.assertEqual(proof['HDMI_I2C_SDA']['timing']['hold']['slack_ns'], '0.138')
        self.assertEqual(proof['HDMI_TX_INT']['modeled_worst_case_mtbf_years'], 'Greater than 1 Billion')
        mutations = [
            ('inventory.tsv', 'HDMI_I2C_SDA\tinput-fanout\tfes_video_inst|hdmi_sda_sync[0]',
             'HDMI_I2C_SDA\tinput-fanout\tfes_video_inst|hdmi_sda_sync[0],unreviewed_consumer'),
            ('inventory.tsv', 'HDMI_TX_INT\tstage0-fanout\tfes_video_inst|hdmi_int_sync[1]',
             'HDMI_TX_INT\tstage0-fanout\tunreviewed_consumer'),
            ('inventory.tsv', 'fes_video_inst|hdmi_config|nacked', 'other_ack'),
            ('inventory.tsv', 'fes_video_inst|hdmi_config|done', 'other_state'),
            ('inventory.tsv', 'FF_X114_Y20_N19', 'FF_X115_Y20_N19'),
            ('hdmi_sda_sync-setup.rpt', '; 19.496 ', '; -0.001 '),
            ('hdmi_sda_sync-hold.rpt', '; 0.138 ', '; NaN '),
            ('hdmi_int_sync-setup.rpt', 'No SDC Exception on Path', 'False Path'),
            ('hdmi_int_sync-hold.rpt', 'Snapshot:\n    final', 'Snapshot:\n    synthesized'),
            ('metastability.rpt', '; Yes ', '; No '),
            ('metastability.rpt', 'Greater than 1 Billion', '1000000'),
            ('metastability.rpt', '; 6.25 ', '; 0.01 '),
            ('metastability.rpt', '; 50.0 ', '; 25.0 '),
            ('metastability.rpt', 'The MTBF calculation used a default data toggle rate', 'Manual toggle rate'),
        ]
        for name, before, after in mutations:
            with self.subTest(report=name, mutation=after):
                original = self.async_reports(directory)[name]
                self.assertIn(before, original)
                (directory / name).write_text(original.replace(before, after))
                with self.assertRaises(producer.BuildError):
                    producer.async_inputs.review_reports(directory)

    def test_review_preserves_raw_failures_and_blocks_other_rules_and_waivers(self):
        self.prepare_async_fit()
        review = self.collect_async_fixture()
        original = producer.timing_evidence(self.root, async_review=review)
        self.assertEqual(original['failed_rules'], 4)
        self.assertEqual(original['unreviewed_failed_rules'], 3)
        self.assertEqual(original['reviewed_findings'], [{'id': 'TMC-20011', 'violations': 2,
            'ports': ['HDMI_I2C_SDA', 'HDMI_TX_INT']}])
        self.assertFalse(original['package_timing_admission'])
        # A synthetic zero-other-finding report tests the admission decision;
        # it is never used as compiler or package evidence.
        raw = self.fixture['golden_top.tq.drc.signoff.rpt']
        raw_input = next(s for s in re.split(r'(?m)^Status:', raw)[1:] if '; TMC-20011 - ' in s)
        sections = re.split(r'(?m)^Status:', self.passing_signoff())
        text = 'Status:'.join(raw_input if i and '; TMC-20011 - ' in s else s for i, s in enumerate(sections))
        text = text.replace('0 of 85 Rules Failed', '1 of 85 Rules Failed')
        text = re.sub(r'(?m)^(; TMC-20011 - [^;]+; High\s*;)\s*0\s*;', r'\1 2 ;', text)
        self.write_reports(signoff=text)
        # Regenerate the test review because the raw signoff binding changed.
        shutil.rmtree(review)
        review = self.collect_async_fixture()
        self.assertTrue(producer.timing_evidence(self.root, async_review=review)['package_timing_admission'])
        self.assertFalse(producer.timing_evidence(self.root)['package_timing_admission'])
        for changed in (text.replace('; HDMI_TX_INT ', '; OTHER_INPUT '),
                        text.replace('No input delay was set on the input port.', 'Different finding.'),
                        re.sub(r'(?m)^(; TMC-20012 - [^;]+; High\s*;\s*0\s*;)\s*0\s*;', r'\1 1 ;', text)):
            self.write_reports(signoff=changed)
            shutil.rmtree(review)
            review = self.collect_async_fixture()
            try:
                evidence = producer.timing_evidence(self.root, async_review=review)
            except producer.BuildError:
                continue
            self.assertFalse(evidence['package_timing_admission'])

    def test_edid_reader_registers_are_required_in_its_builds_and_refused_elsewhere(self):
        directory = self.root.parent / 'reports'
        plain = self.async_reports(directory)['inventory.tsv']
        review = producer.async_inputs.review_reports
        inventory = directory / 'inventory.tsv'
        reader = 'fes_video_inst|g_edid.reader|'
        with self.assertRaises(producer.BuildError):
            review(directory, edid=True)
        fitted = plain.replace('HDMI_I2C_SDA\tstage1-fanout\t', f'HDMI_I2C_SDA\tstage1-fanout\t{reader}sda_sample,')
        fitted = fitted.replace('HDMI_TX_INT\tstage1-fanout\t', f'HDMI_TX_INT\tstage1-fanout\t{reader}busy,{reader}irq_n_seen,')
        inventory.write_text(fitted)
        self.assertIn(reader + 'sda_sample', review(directory, edid=True)['HDMI_I2C_SDA']['consumers'])
        with self.assertRaises(producer.BuildError):
            review(directory)
        for before, after, port, expected in (
                ('|busy', '|busy,' + reader + 'busy~DUPLICATE', 'HDMI_TX_INT', reader + 'busy~DUPLICATE'),
                ('|irq_n_seen', '|irq_n_seen,' + reader + 'irq_n_seen~DUPLICATE', 'HDMI_TX_INT',
                 reader + 'irq_n_seen~DUPLICATE'),
                ('|sda_sample', '|sda_sample,' + reader + 'sda_sample~DUPLICATE', 'HDMI_I2C_SDA',
                 reader + 'sda_sample~DUPLICATE'),
                ('irq_n_seen', 'irq_n_seen~DUPLICATE', 'HDMI_TX_INT', reader + 'irq_n_seen~DUPLICATE')):
            with self.subTest(edid_duplicate=after):
                self.assertIn(before, fitted)
                inventory.write_text(fitted.replace(before, after))
                self.assertIn(expected, review(directory, edid=True)[port]['consumers'])
                with self.assertRaises(producer.BuildError):
                    review(directory)
        for before, after in (('sda_sample', 'received[0]'), ('sda_sample', 'busy'), ('irq_n_seen', 'state[0]'),
                              ('|busy', '|busy,' + reader + 'busy~DUPLICATE_OTHER'),
                              ('|irq_n_seen', '|irq_n_seen,' + reader + 'irq_n_seen~DUPLICATE~DUPLICATE'),
                              ('|busy', '|busy,' + reader + 'state[0]~DUPLICATE'),
                              ('|sda_sample', '|sda_sample,' + reader + 'busy~DUPLICATE'),
                              (reader + 'busy,', ''),
                              ('hdmi_config|nacked', 'hdmi_config|sda')):
            with self.subTest(mutation=after):
                self.assertIn(before, fitted)
                inventory.write_text(fitted.replace(before, after))
                with self.assertRaises(producer.BuildError):
                    review(directory, edid=True)

    def test_register_copies_of_the_reviewed_consumers_are_accepted(self):
        directory = self.root.parent / 'reports'
        inventory = self.async_reports(directory)['inventory.tsv']
        for name, port in (('nacked', 'HDMI_I2C_SDA'), ('done', 'HDMI_TX_INT')):
            node = 'fes_video_inst|hdmi_config|' + name
            (directory / 'inventory.tsv').write_text(inventory.replace(node, f'{node},{node}~DUPLICATE'))
            proof = producer.async_inputs.review_reports(directory)
            self.assertEqual(proof[port]['consumers'], [node, node + '~DUPLICATE'])
            for bad in ('fes_video_inst|hdmi_config|other~DUPLICATE', node + '~DUPLICATE_OTHER'):
                (directory / 'inventory.tsv').write_text(inventory.replace(node, f'{node},{bad}'))
                with self.assertRaises(producer.BuildError):
                    producer.async_inputs.review_reports(directory)

    def test_source_artifact_database_and_report_substitution_invalidate_review(self):
        hps = self.prepare_async_fit()
        review = self.collect_async_fixture()
        self.assertEqual(producer.async_inputs.verify(self.root, review)['policy'], producer.async_inputs.POLICY)
        for path in (hps / 'linux-boot.core.rbf', hps / 'project/qdb/final.cdb', hps / 'generation.json',
                     self.root.parent / 'build-inputs.json', review / 'reports/inventory.tsv'):
            with self.subTest(path=path):
                original = path.read_bytes()
                try:
                    path.write_bytes(original + b'\n')
                    with self.assertRaises(ValueError):
                        producer.async_inputs.verify(self.root, review)
                finally:
                    path.write_bytes(original)

    def test_vendor_output_review_preserves_reset_failures_and_raw_io_findings(self):
        proof = {'vendor_hdmi_reference': {'policy': producer.async_inputs.vendor_reference.POLICY,
                                         'independent_pcb_timing_qualified': False}}
        with mock.patch.object(producer.async_inputs, 'verify', return_value=proof):
            evidence = producer.timing_evidence(self.root, async_review='unit-wiring-control')
        self.assertEqual(evidence['failed_rules'], 4)
        self.assertEqual(evidence['unreviewed_failed_rules'], 2)
        self.assertEqual({r['id'] for r in evidence['reviewed_findings']}, {'TMC-20011', 'TMC-20012'})
        self.assertFalse(evidence['package_timing_admission'])
        self.assertEqual(next(r for r in evidence['rules'] if r['id'] == 'TMC-20012')['violations'], 30)
        # Only the two I/O findings remain in this synthetic admission control.
        raw = self.fixture['golden_top.tq.drc.signoff.rpt']
        io = {name: next(s for s in re.split(r'(?m)^Status:', raw)[1:] if '; ' + name + ' - ' in s)
              for name in ('TMC-20011', 'TMC-20012')}
        sections = re.split(r'(?m)^Status:', self.passing_signoff())
        for index, section in enumerate(sections):
            for name, replacement in io.items():
                if index and '; ' + name + ' - ' in section:
                    sections[index] = replacement
        text = 'Status:'.join(sections).replace('0 of 85 Rules Failed', '2 of 85 Rules Failed')
        for name, count in (('TMC-20011', 2), ('TMC-20012', 30)):
            text = re.sub(r'(?m)^(; ' + name + r' - [^;]+; High\s*;)\s*0\s*;',
                          lambda m: m[1] + f' {count} ;', text)
        self.write_reports(signoff=text)
        with mock.patch.object(producer.async_inputs, 'verify', return_value=proof):
            self.assertTrue(producer.timing_evidence(self.root, async_review='unit-wiring-control')['package_timing_admission'])
        self.assertFalse(producer.timing_evidence(self.root)['package_timing_admission'])

    def test_vendor_output_review_cannot_cover_an_extra_changed_or_waived_port(self):
        raw = self.fixture['golden_top.tq.drc.signoff.rpt']
        reference = producer.async_inputs.vendor_reference
        self.assertEqual(set(reference.output_findings(raw)), reference.OUTPUTS)
        for text in (raw.replace('; HDMI_TX_D[0] ', '; OTHER_OUTPUT '),
                     raw.replace('; LED[7] ', '; LED[6] '),
                     raw.replace('; HDMI_TX_D[1] ', '; HDMI_TX_D[0] '),
                     re.sub(r'(?m)^(; HDMI_TX_DE\s*;[^;]+;)\s*;', r'\1 Yes ;', raw, count=1),
                     raw.replace('No output delay was set on the output port.', 'Different finding.')):
            self.assertNotEqual(text, raw)
            with self.assertRaises(producer.BuildError):
                reference.output_findings(text)

    def test_audio_review_adds_only_two_outputs_and_cannot_bypass_numerical_timing(self):
        from boards.de25nano.scanout import audio_reference as audio
        raw = self.fixture['golden_top.tq.drc.signoff.rpt']
        io = {name: next(s for s in re.split(r'(?m)^Status:', raw)[1:] if '; ' + name + ' - ' in s)
              for name in ('TMC-20011', 'TMC-20012')}
        io['TMC-20012'] = re.sub(r'Number of violations:\s*30', 'Number of violations: 32', io['TMC-20012'])
        io['TMC-20012'] += ''.join('; ' + port + ' ; No output delay was set on the output port. ; ;\n'
                                  for port in sorted(audio.PORTS))
        sections = re.split(r'(?m)^Status:', self.passing_signoff())
        for index, section in enumerate(sections):
            for name, replacement in io.items():
                if index and '; ' + name + ' - ' in section:
                    sections[index] = replacement
        text = 'Status:'.join(sections).replace('0 of 85 Rules Failed', '2 of 85 Rules Failed')
        for name, count in (('TMC-20011', 2), ('TMC-20012', 32)):
            text = re.sub(r'(?m)^(; ' + name + r' - [^;]+; High\s*;)\s*0\s*;',
                          lambda match: match[1] + f' {count} ;', text)
        self.write_reports(signoff=text)
        # These mocks isolate the admission decision. Actual fit/source/tool
        # verification is exercised separately and remains required in builds.
        with mock.patch.object(producer.async_inputs, 'verify', return_value={'vendor_hdmi_reference': {}}), \
                mock.patch.object(audio, 'verify', return_value={'policy': audio.MINIMAL_POLICY}):
            with self.assertRaises(producer.BuildError):
                producer.timing_evidence(self.root, async_review='unit-input')
            with self.assertRaises(producer.BuildError):
                producer.timing_evidence(self.root, audio_review='unit-audio')
            evidence = producer.timing_evidence(self.root, async_review='unit-input', audio_review='unit-audio')
            self.assertTrue(evidence['package_timing_admission'])
            self.assertEqual(evidence['failed_rules'], 2)
            self.assertEqual(evidence['unreviewed_failed_rules'], 0)
            self.assertEqual(evidence['reviewed_findings'][-1]['violations'], 32)
            summary = re.sub(r'(?m)^(Slack\s*:\s*)\S+', r'\g<1>-0.001',
                             self.fixture['golden_top.sta.summary'], count=1)
            self.write_reports(signoff=text, summary=summary)
            self.assertFalse(producer.timing_evidence(self.root, async_review='unit-input',
                audio_review='unit-audio')['package_timing_admission'])

    def test_missing_renamed_or_silent_record_cannot_hide_dreamcast_audio(self):
        from boards.de25nano.dreamcast import audio, audio_signoff, signoff
        raw = self.passing_signoff()
        base = self.fixture['golden_top.sta.summary']
        def timing(clock):
            return ''.join(f"\nType  : {kind} '{clock}'\nSlack : 0.125\nTNS   : 0.000\nCorner: Test Model\n"
                           for kind in ('Setup', 'Hold'))
        record = self.root.parent / 'build-inputs.json'
        qsf = self.reports.parent / 'golden_top.qsf'
        cdc = self.reports.parent / 'dreamcast' / audio.CDC_CONSTRAINTS
        cdc.parent.mkdir()
        audio_assignment = f'set_global_assignment -name SDC_FILE dreamcast/{audio.CDC_CONSTRAINTS}\n'
        states = ('absent', 'renamed', 'silent')
        for state in states:
            record.unlink(missing_ok=True)
            if state == 'renamed':
                record.with_suffix('.renamed').write_text('{}')
            elif state == 'silent':
                record.write_text(json.dumps({'recipe': signoff.RECIPE, 'parameters': {'core_id': 'fes.dreamcast'}}))
            for marker in ('both', 'staged QSF only', 'staged file only', 'fitted clock only'):
                with self.subTest(state=state, marker=marker):
                    qsf.unlink(missing_ok=True)
                    cdc.unlink(missing_ok=True)
                    if marker in ('both', 'staged QSF only'):
                        qsf.write_text(audio_assignment)
                    if marker == 'staged file only':
                        cdc.write_text('audio constraints')
                    extra = timing(audio_signoff.BOUT) if marker in ('both', 'fitted clock only') else ''
                    self.write_reports(signoff=raw, summary=base + extra)
                    with self.assertRaisesRegex(producer.BuildError, 'canonical audio build record'):
                        producer.timing_evidence(self.root)
        qsf.unlink(missing_ok=True)
        cdc.unlink(missing_ok=True)
        # Stock/reference audio clocks and generic HDMI pins are not the
        # Dreamcast source/hierarchy witnesses.
        qsf.write_text('set_instance_assignment -name IO_STANDARD "3.3-V LVCMOS" -to HDMI_SCLK\n')
        for clock in ('fes_audio_inst|audio_clock|iopll_0_outclk0', 'hdmi_audio_bclk_output'):
            self.write_reports(signoff=raw, summary=base + timing(clock))
            self.assertTrue(producer.timing_evidence(self.root)['package_timing_admission'])

    def test_dreamcast_dry_audio_needs_exact_native_proof_and_only_sclk(self):
        from boards.de25nano.dreamcast import audio, audio_signoff, signoff
        raw = self.passing_signoff()
        selected = {'core_id': 'fes.dreamcast', 'programming_profile': 'de25-linux-dreamcast-v1',
                    'hps_initialization': 'HPS FIRST', 'firmware_transport': 'de25-hps-boot-v1',
                    'gdrom_transport': 'de25-hps-readonly-v1', 'dreamcast_video': 'bank-b-rgb565-rgb888-xrgb8888-720p-v3',
                    'dreamcast_aica': 'fabric-arm-boot-board-sdram-v1', 'dreamcast_audio': audio.POLICY}
        record = self.root.parent / 'build-inputs.json'
        record.write_text(json.dumps({'recipe': signoff.RECIPE, 'parameters': selected}))
        clocks = ''.join(f"\nType  : {kind} '{clock}'\nSlack : 0.125\nTNS   : 0.000\nCorner: Slow test Model\n"
                         for kind in ('Setup', 'Hold') for clock in ('HDMI_TX_CLK', audio_signoff.BOUT))
        summary = self.fixture['golden_top.sta.summary'] + clocks
        self.write_reports(signoff=raw, summary=summary)
        self.assertFalse(producer.timing_evidence(self.root)['package_timing_admission'])
        with self.assertRaisesRegex(producer.BuildError, 'native fitted audio sidecar'):
            producer.timing_evidence(self.root, async_review='review', audio_review='stock-audio')
        with self.assertRaisesRegex(producer.BuildError, 'native fitted audio sidecar'):
            producer.timing_evidence(self.root, revision='base')

        names = ('LED[7]', 'HDMI_I2C_SCL', 'HDMI_I2C_SDA', 'HDMI_SCLK')
        details = {'TMC-20012': (4, '; Port ; Reason ; Waived ;\n' + ''.join(
            f'; {name} ; No output delay was set on the output port. ; ;\n' for name in names)),
                   'RDC-50003': (3, '')}
        sections = re.split(r'(?m)^Status:', raw)
        for i, section in enumerate(sections[1:], 1):
            for name, (count, body) in details.items():
                if f'; {name} - ' in section:
                    header = re.search(rf'(?m)^; {name} - [^;]+;', section)[0]
                    severity = 'High' if name == 'TMC-20012' else 'Medium'
                    sections[i] = f' FAIL\nSeverity: {severity}\nNumber of violations: {count}\n{header}\n{body}\n'
        drc = 'Status:'.join(sections).replace('0 of 85 Rules Failed', '2 of 85 Rules Failed')
        for name, (count, _) in details.items():
            drc = re.sub(rf'(?m)^(; {name} - [^;]+; (?:High|Medium)\s*;)\s*0\s*;',
                         lambda match: match[1] + f' {count} ;', drc)
        self.write_reports(signoff=drc, summary=summary)
        dreamcast = {'reset_rows': ['existing reset proof'], 'findings': [], 'policy': signoff.POLICY,
                     'aica_audio_timing': {'policy': audio_signoff.POLICY}}
        shared = {'vendor_hdmi_reference': {'transmitter_audio': {'policy': audio.POLICY}},
                  'video_output_timing': {}, 'output_reset_review': {'finding': {}}}
        with mock.patch.object(signoff, 'verify', return_value=dreamcast), \
                mock.patch.object(producer.async_inputs, 'verify', return_value=shared):
            evidence = producer.timing_evidence(self.root, async_review='review')
            self.assertTrue(evidence['package_timing_admission'])
            findings = {f['id']: f for f in evidence['reviewed_findings']}
            self.assertEqual(findings['TMC-20012']['ports'], sorted(names))
            self.assertEqual(findings['RDC-50003']['violations'], 3)
            for replacement in ('HDMI_MCLK', 'HDMI_I2S', 'HDMI_LRCLK', 'LED[7]'):
                self.write_reports(signoff=drc.replace('HDMI_SCLK', replacement), summary=summary)
                with self.assertRaisesRegex(producer.BuildError, 'vendor-reference output findings'):
                    producer.timing_evidence(self.root, async_review='review')
            self.write_reports(signoff=drc.replace('HDMI_SCLK ; No output delay was set on the output port. ; ;',
                                                   'HDMI_SCLK ; No output delay was set on the output port. ; yes ;'), summary=summary)
            with self.assertRaises(producer.BuildError):
                producer.timing_evidence(self.root, async_review='review')
            for broken in (
                ' ; HDMI_I2S ; No output delay was set on the output port. ; extra ; extra ; ;\n',
                '; HDMI_I2S ; No output delay was set on the output port. ;\n',
                '; HDMI_I2S ; No output delay was set on the output port. ; extra\n',
                '; Port ; Reason ; Waived ;\n',
            ):
                self.write_reports(signoff=drc.replace(details['TMC-20012'][1], details['TMC-20012'][1] + broken),
                                   summary=summary)
                with self.assertRaisesRegex(producer.BuildError, 'malformed Dreamcast output finding'):
                    producer.timing_evidence(self.root, async_review='review')
            self.write_reports(signoff=drc, summary=summary.replace('Slack : 0.125', 'Slack : -0.125'))
            self.assertFalse(producer.timing_evidence(self.root, async_review='review')['package_timing_admission'])
            self.write_reports(signoff=drc, summary=summary.replace(f"'{audio_signoff.BOUT}'", "'other_clock'"))
            with self.assertRaisesRegex(producer.BuildError, 'numerical Dreamcast HDMI audio-clock'):
                producer.timing_evidence(self.root, async_review='review')
            self.write_reports(signoff=drc, summary=summary)
            vendor = shared.pop('vendor_hdmi_reference')
            with self.assertRaisesRegex(producer.BuildError, 'stereo transmitter reviews'):
                producer.timing_evidence(self.root, async_review='review')
            shared['vendor_hdmi_reference'] = vendor
            dreamcast.pop('aica_audio_timing')
            with self.assertRaisesRegex(producer.BuildError, 'native fitted audio sidecar'):
                producer.timing_evidence(self.root, async_review='review')
        selected['dreamcast_aica_wet_dsp'] = 'experimental-g2-wet-v1'
        record.write_text(json.dumps({'recipe': signoff.RECIPE, 'parameters': selected}))
        with self.assertRaisesRegex(producer.BuildError, 'wet DSP cannot be packaged'):
            producer.timing_evidence(self.root)

    def prepare_repository(self):
        paths = {producer.RECIPE: b'# actual recipe\n', producer.ABI: b'actual ABI',
                 'boards/de25nano/producers/__init__.py': b'',
                 'boards/de25nano/build.py': b'# selected DE25 Quartus helper\n',
                 'boards/de25nano/quartus.lock': b'[quartus]\nversion = "26.3.0"\n',
                 'boards/de25nano/package/core_package.py': b'# package helper fixture\n',
                 'boards/de25nano/package/export_core_package.py': b'# export helper fixture\n',
                 'cores/fes-menu/rtl/reader.v': b'module reader; endmodule',
                 'cores/fes-splash/rtl/splash.v': b'module splash; endmodule'}
        for root in (*producer.SOURCE_ROOTS, *producer.REVIEW_INPUTS):
            path = Path(root)
            name = root if path.suffix else f'{root}/fixture.v'
            paths.setdefault(name, b'# source closure fixture\n')
        paths.update({name: b'# fitted review fixture\n' for name in producer.REVIEW_INPUTS})
        for name, data in paths.items():
            path = self.root / name
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_bytes(data)
        subprocess.run(['git', 'init', '-q', str(self.root)], check=True)
        subprocess.run(['git', 'add', *paths], cwd=self.root, check=True)
        subprocess.run(['git', '-c', 'user.name=Build Test', '-c', 'user.email=build@example.invalid',
                        'commit', '-qm', 'build inputs'], cwd=self.root, check=True)
        revision = subprocess.check_output(['git', 'rev-parse', 'HEAD'], cwd=self.root, text=True).strip()
        captured = {'sources/misteross/' + name: data for name, data in paths.items() if not name.startswith('scripts/')}
        identities = {name: name + ' test identity' for name in ('quartus', 'qsys', 'pfg', 'ipgenerate')}
        return revision, captured, identities, {'toolchain': 'quartus', 'test_execution': True}

    def test_canonical_record_verifies_immutable_source_and_binds_tool_execution_bytes(self):
        revision, captured, identities, execution = self.prepare_repository()
        def record(ids=identities, run=execution, selected=revision):
            return producer.create_build_record(self.root, 'https://github.com/fes-system/fes', selected, ids, run, captured)
        original = record()
        self.assertEqual(json.loads(original)['parameters']['reset_release_timing'],
                         producer.TIMED_RESET_RELEASE)
        self.assertEqual(json.loads(original)['parameters']['fabric_initiator_policy'],
                         producer.MANAGED_FABRIC)
        params = json.loads(original)['parameters']
        self.assertNotIn('fifo_reset_sharing', params)
        self.assertTrue(params['minimal_scanout'])
        self.assertTrue(params['mode_1080p'])
        self.assertEqual(params['pixel_clock_hz'], 148500000)
        self.assertEqual(params['minimal_scanout_cdc_review_policy'],
                         producer.min_scanout_findings.POLICY)
        self.assertEqual(params['menu_scanout_reset'],
                         producer.async_inputs.output_reset.SPLIT_RELEASE)
        self.assertEqual(verify_record_source_at_revision(self.root, original)['source_inputs'], json.loads(original)['source_inputs'])
        self.assertEqual(build_identity(original), build_identity(record(selected='b' * 40)))
        changed = dict(identities, quartus='different actual compiler')
        for other in (record(ids=changed), record(run=dict(execution, test_execution=False))):
            self.assertEqual(build_identity(original), build_identity(other))
            self.assertNotEqual(json.loads(original)['identities']['toolchain'], json.loads(other)['identities']['toolchain'])
        captured['sources/misteross/' + producer.ABI] = b'changed ABI'
        with self.assertRaisesRegex(producer.BuildError, 'differs from canonical closure'):
            record()

    def test_shared_producer_api_keeps_native_record_and_explicit_tool_identity(self):
        revision, captured, identities, execution = self.prepare_repository()
        expected = producer.create_build_record(self.root, 'https://github.com/fes-system/fes',
            revision, identities, execution, captured)
        capture_calls = []

        def fake_capture(selected, *, minimal_scanout=True, edid=False, mode_1080p=False):
            capture_calls.append((minimal_scanout, edid, mode_1080p))
            return captured if selected == revision else None

        builder = SimpleNamespace(capture=fake_capture)
        paths = {name: self.root / name for name in identities}
        with patch.object(producer, 'scanout', return_value=builder), \
                patch.object(producer, 'authenticate_tools', return_value=(paths, identities)) as authenticate, \
                patch.dict(os.environ, {'QUARTUS_ROOTDIR': '/explicit-pro'}):
            actual = producer.create_build_record(self.root, 'https://github.com/fes-system/fes', revision,
                identities, execution=execution, identity_version=2)
            self.assertEqual(actual, expected)
            self.assertEqual(capture_calls, [(True, True, True)])
            tools = producer._authenticate_tools(self.root, cache_root=self.root / 'unrelated-oss-cache')
            authenticate.assert_called_once_with(builder, '/explicit-pro')
            self.assertEqual({name: tool.path for name, tool in tools.items()}, paths)
            self.assertEqual({name: tool.identity for name, tool in tools.items()}, identities)
        for version in (1, True, 2.0):
            with self.subTest(identity_version=version), self.assertRaises(producer.BuildError):
                producer.create_build_record(self.root, 'https://github.com/fes-system/fes', revision,
                    identities, execution=execution, captured=captured, identity_version=version)

    def test_shared_clean_source_check_cannot_change_pinned_inputs(self):
        with patch.object(producer, 'require_clean_source', return_value=('source', 'a' * 40)) as check:
            producer._require_clean_source(self.root, identity_version=2)
            check.assert_called_once_with(self.root, identity_version=2,
                pinned_inputs=(producer.RECIPE, producer.ABI))
            check.reset_mock()
            with self.assertRaises(producer.BuildError):
                producer._require_clean_source(self.root, pinned_inputs=('other',))
            check.assert_not_called()

    def test_shared_cli_refuses_missing_archive_before_tool_or_output_work(self):
        output = self.root / 'not-created'
        with patch.dict(os.environ, {}, clear=True), patch.object(producer, 'authenticate_tools') as authenticate, \
                patch('sys.stderr'), self.assertRaises(SystemExit) as stopped:
            producer.main(['--root', str(self.root), '--identity-version', '2',
                           '--cache-root', str(self.root / 'cache'), '--package-output', str(output)])
        self.assertEqual(stopped.exception.code, 1)
        authenticate.assert_not_called()
        self.assertFalse(output.exists())

    def test_manifest_selects_only_the_real_de25_menu_contract(self):
        revision, captured, identities, execution = self.prepare_repository()
        record = producer.create_build_record(self.root, 'https://github.com/fes-system/fes', revision, identities, execution, captured)
        payload = self.root / 'core.rbf'
        payload.write_bytes(b'candidate payload')
        fields = tomllib.loads(producer.manifest(record, payload).decode())
        self.assertEqual(fields['target']['programming_profile'], 'de25-linux-menu-v1')
        self.assertEqual(fields['build']['id'], build_identity(record))
        self.assertEqual({(r['id'], r['major'], r['minor']) for r in fields['interfaces']},
            {('fes.video.fixed-720p60', 1, 0), ('fes.video.menu-display', 1, 0), ('fes.fabric.de25-scanout', 1, 3)})
        for platform, device in (('de10_nano', producer.DEVICE), ('de25_nano', '5CSEBA6U23I7'),
                                 ('de25_nano', 'A5EB013BB23BE4SR1'), ('other_board', producer.DEVICE)):
            changed = copy.deepcopy(fields)
            changed['target'].update(platform=platform, device=device)
            with self.subTest(platform=platform, device=device), self.assertRaises(PackageError):
                encode_manifest(changed)
        # Format 3 on DE25 is only an uploaded-firmware machine: a complete ROM
        # requirement still needs fes.fabric.firmware-upload, which MENU lacks.
        rom = {'id': 'machine-rom', 'role': 'firmware', 'source_size': 16384, 'file': 'rom-map.json',
               'size': 1, 'sha256': '0' * 64}
        for version, extra, message in ((3, {'rom': {}}, 'rom is missing'),
                                        (3, {'rom': rom}, 'requires fes.fabric.firmware-upload'),
                                        (4, {'roms': [], 'rom_map': {}}, 'DE25 packages require format 2')):
            changed = copy.deepcopy(fields)
            changed.update(format=version, **extra)
            with self.subTest(format=version, rom=extra.get('rom')), self.assertRaisesRegex(PackageError, message):
                encode_manifest(changed)

    def test_mode_1080p_requires_numerical_ddr_pixel_clock_timing(self):
        (self.root.parent / 'build-inputs.json').write_text(json.dumps({
            'recipe': producer.RECIPE,
            'parameters': {'core_id': 'fes.menu', 'mode_1080p': True},
        }))
        self.write_reports(signoff=self.passing_signoff())
        with self.assertRaisesRegex(producer.BuildError, '1080p DDR pixel clock timing'):
            producer.timing_evidence(self.root)
        outclk1 = 'fes_video_inst|video_clock|iopll_0_outclk1'
        extra = ''.join(
            f"\nType  : {kind} '{outclk1}'\nSlack : 1.250\nTNS   : 0.000\nCorner: Slow fix4 0C Model\n"
            for kind in ('Setup', 'Hold')
        )
        self.write_reports(signoff=self.passing_signoff(),
                           summary=self.fixture['golden_top.sta.summary'] + extra)
        self.assertTrue(producer.timing_evidence(self.root)['package_timing_admission'])

    def test_controlled_environment_excludes_ambient_values_and_restores_on_failure(self):
        before = copy.copy(os.environ)
        with self.assertRaisesRegex(RuntimeError, 'test failure'):
            with producer.controlled_environment({'PATH': '/usr/bin', 'LANG': 'C'}):
                self.assertEqual(dict(os.environ), {'PATH': '/usr/bin', 'LANG': 'C'})
                raise RuntimeError('test failure')
        self.assertEqual(dict(os.environ), before)


if __name__ == '__main__':
    unittest.main()

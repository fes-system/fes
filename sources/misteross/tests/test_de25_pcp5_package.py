"""The DE25 fes.pcp5 producer: its reviewed signoff table, policy selection and registration.

The DRC text below is synthetic, in the signoff report's table format; it
exercises the matching rules and never stands in for a fitted report.
"""
import json
from pathlib import Path
import re
import tempfile
import unittest
from unittest.mock import patch

from boards.de25nano.pc386 import retimed_tension
from boards.de25nano.producers import build_menu_package as common
from boards.de25nano.producers import build_pcp5_package as pcp5
from boards.de25nano.scanout import audio_reference, machine_findings as mf

ROOT = Path(__file__).resolve().parents[1]
TABLE = mf.bases('fes.pcp5')
PC386 = mf.bases('fes.pc386')
E = 'soc_inst|subsys_periph|fes_scanout|fes_scanout|'
S = E + 'system|'
TENSION = ['Register Name', 'Register Location', 'Number of Endpoints', 'Endpoint Centroid',
           'Average Distance of Endpoints to Centroid', 'Total Distance of Endpoints to Centroid (Tension)',
           'Waived']
PIPELINE = ['Bus Name', 'Recommended Pipelining Stage Adjustment', 'Minimum Average Slack of One Bit Across Bus',
            'Bus Width', 'Waived']
RETIMED = 'add_158~11_BLOCK_INPUT_MUX_PASSTHROUGH_X77_Y21_N0_I42_dff'


def count(value):
    return f'{value:,}'


def report(rules, *, severity='Low', grouped=True):
    """rules: {rule: (header, rows)}; counts of 1,000 or more are grouped as Quartus prints them."""
    text = (lambda n: count(n)) if grouped else str
    summary = ''.join(f'; {rule} - Title ; {severity} ; {text(len(rows))} ; 0 ; tags ;\n'
                      for rule, (_, rows) in rules.items())
    detail = ''
    for rule, (header, rows) in rules.items():
        detail += (f'Status:\t\tFAIL\tSeverity:\t{severity}\tNumber of violations: \t{text(len(rows))}\n'
                   f'+---\n; {rule} - Title ;\n+---\n; ' + ' ; '.join(header) + ' ;\n+---\n' +
                   ''.join('; ' + ' ; '.join(row) + ' ;\n' for row in rows))
    return summary + detail


def tension(name, location='(72, 31)'):
    return [name, location, '11513', '(53, 25)', '28', '332650', '']


class Pcp5SignoffTableTests(unittest.TestCase):
    def rows(self):
        return [tension(S + 'cpu|engine|fast|mem_addr[0]~23_BLOCK_INPUT_MUX_PASSTHROUGH_X72_Y31_N0_I7_dff'),
                tension(S + 'cpu|memory|pending_cpu~DUPLICATE'),
                tension(S + 'machine_at_pic_mask[3]'),
                tension(E + 'window|p0_local_reset'),
                tension(E + 'reset_hold|local_hold[1].held_reg'),
                tension(S + 'cpu_reset'),
                tension(S + RETIMED, '(77, 21)')]

    def test_bases_extend_pc386_and_bind_the_p5_hierarchy(self):
        # The P5 keeps pc386's bases in order and appends its own: the display reply RAM
        # (mailbox packages) and the P5 advisories. The no-presenter table drops pc386's
        # presenter bases and nothing else, and every package selects it (#201).
        self.assertTrue(TABLE.MAILBOXES)
        self.assertEqual(TABLE.BASES[:len(PC386.BASES)], PC386.BASES)
        self.assertEqual(TABLE.BASES[len(PC386.BASES):],
                         (TABLE.MAILBOX_REPLY_RAM, TABLE.P5_HIERARCHY_TENSION, TABLE.X87_ADDER_PIPELINE))
        # The minimal scanout's frame-status flags are reviewed in pc386's table (#504),
        # which this one extends, so a fit that reports one finds exactly one basis.
        self.assertEqual({b['name'] for b in TABLE.BASES if b['rule'] == 'CDC-50001'} &
                         {'min-scanout-frame-started-ok', 'min-scanout-frame-underflow'},
                         {'min-scanout-frame-started-ok', 'min-scanout-frame-underflow'})
        self.assertIs(TABLE.select_bases({'parameters': {'presenter_removed': True}}), TABLE.BASES)
        self.assertIs(TABLE.select_bases({'parameters': {}}), TABLE.BASES)
        self.assertEqual(TABLE.toggle_assignment({'parameters': {'presenter_removed': True}}), ())
        self.assertEqual(TABLE.toggle_assignment({'parameters': {}}), ())
        self.assertEqual(TABLE.SOURCES, PC386.SOURCES)
        self.assertEqual(TABLE.TOGGLE_ASSIGNMENT, PC386.TOGGLE_ASSIGNMENT)
        [entry] = mf.review(report({'TMC-20602': (TENSION, self.rows())}), '', TABLE.BASES)
        groups = {group['name']: group['rows'] for group in entry['groups']}
        self.assertEqual(groups, {'cpu-control-tension': 1, 'retimed-machine-control-tension': 1,
                                  'pcp5-hierarchy-tension': 5})
        # pc386's table alone does not admit the P5's rows.
        with self.assertRaisesRegex(mf.BuildError, 'matches 0 bases'):
            mf.review(report({'TMC-20602': (TENSION, self.rows())}), '', PC386.BASES)

    def test_hierarchy_advisory_never_shares_a_row_with_pc386_tension(self):
        for name in ('cpu_reset', 'cpu_biu_reset~_Duplicate_2', 'reset', '_123_', RETIMED,
                     'machine_at_decoder_state[1]~DUPLICATE_Duplicate'):
            with self.subTest(name=name):
                self.assertIsNone(re.fullmatch(TABLE.P5_HIERARCHY_TENSION['match'][0], S + name))
        for name in (S + 'cpu|engine|scalar|cr0[31]~DUPLICATE', S + 'machine_at_pic_mask[3]',
                     E + 'window|port0|reset_pipe[1]', E + 'window|port0|skid'):
            with self.subTest(name=name):
                self.assertIsNotNone(re.fullmatch(TABLE.P5_HIERARCHY_TENSION['match'][0], name))
        # Outside the machine and the board shell's window and reset hold, a row stays a finding.
        for name in (E + 'presenter|x', 'soc_inst|subsys_hps|foo', S + 'cpu|a b'):
            with self.subTest(name=name), self.assertRaisesRegex(mf.BuildError, 'matches 0 bases'):
                mf.review(report({'TMC-20602': (TENSION, [tension(name)])}), '', TABLE.BASES)

    def test_x87_adder_pipeline_advisory_is_bound_to_the_fast_adder(self):
        good = [S + 'cpu|engine|fast|floats|arithmetic|fast|s1.meta.value', '-1', '15.457', '80', '']
        [entry] = mf.review(report({'FLP-40006': (PIPELINE, [good])}), '', TABLE.BASES)
        self.assertEqual([(g['name'], g['rows']) for g in entry['groups']], [('pcp5-x87-adder-pipeline', 1)])
        for bus in (S + 'cpu|engine|fast|floats|slow|s1.meta.value', S + 'audio|pipe', E + 'window|p0'):
            with self.subTest(bus=bus), self.assertRaisesRegex(mf.BuildError, 'matches 0 bases'):
                mf.review(report({'FLP-40006': (PIPELINE, [[bus, '-1', '15.0', '80', '']])}), '', TABLE.BASES)

    def test_grouped_counts_are_reviewed(self):
        rows = [tension(S + f'cpu|memory|tag_{index}') for index in range(1203)] + [tension(S + RETIMED, '(77, 21)')]
        drc = report({'TMC-20602': (TENSION, rows)})
        self.assertIn('; TMC-20602 - Title ; Low ; 1,204 ;', drc)
        [entry] = mf.review(drc, '', TABLE.BASES)
        self.assertEqual(entry['violations'], 1204)
        subjects = retimed_tension.fit_targets(drc, TABLE.CPU_CONTROL_TENSION, TABLE.RETIMED_CONTROL_TENSION,
                                               TABLE.BIU_RESET_FIT_PROOF, among=TABLE.TENSION_BASES)
        self.assertEqual(subjects, (S + RETIMED,))
        # pc386's selection still requires every row to be one of its two bases.
        with self.assertRaisesRegex(mf.BuildError, 'matches 0 bases'):
            retimed_tension.fit_targets(drc, TABLE.CPU_CONTROL_TENSION, TABLE.RETIMED_CONTROL_TENSION,
                                        TABLE.BIU_RESET_FIT_PROOF)

    def test_retimed_subset_requires_the_table_bases(self):
        drc = report({'TMC-20602': (TENSION, self.rows())})
        with self.assertRaisesRegex(mf.BuildError, 'differ from the table'):
            retimed_tension.fit_targets(drc, TABLE.CPU_CONTROL_TENSION, TABLE.RETIMED_CONTROL_TENSION,
                                        TABLE.BIU_RESET_FIT_PROOF, among=(TABLE.P5_HIERARCHY_TENSION,))


class Pcp5PolicyTests(unittest.TestCase):
    def selected(self, core, policy=mf.POLICY):
        with tempfile.TemporaryDirectory() as work:
            directory = Path(work) / 'signoff'
            directory.mkdir()
            (Path(work) / 'build-inputs.json').write_text(json.dumps(
                {'parameters': {'core_id': core, 'signoff_findings_review_policy': policy}}))
            return mf.selected(directory)

    def test_policy_selects_a_table_per_core(self):
        self.assertTrue(self.selected('fes.pc386'))
        self.assertTrue(self.selected('fes.pcp5'))
        self.assertTrue(self.selected('fes.pcxt-dos'))
        with self.assertRaisesRegex(mf.BuildError, 'another core'):
            self.selected('fes.zx81')
        self.assertEqual(mf.table_path('fes.pcp5'), TABLE.TABLE)
        self.assertEqual(mf.table_path('fes.pc386'), PC386.TABLE)
        self.assertTrue(mf.reviewed('fes.pcxt-dos'))
        with self.assertRaisesRegex(mf.BuildError, 'no reviewed basis table'):
            mf.bases('fes.zx81')

    def test_sources_bind_the_pcp5_table(self):
        inputs = {**TABLE.SOURCES, TABLE.TABLE: common.sha(ROOT / TABLE.TABLE)}
        bound = mf.sources({'source_inputs': inputs}, TABLE)
        self.assertEqual(bound[TABLE.TABLE], inputs[TABLE.TABLE])
        with self.assertRaisesRegex(mf.BuildError, 'basis table'):
            mf.sources({'source_inputs': {**inputs, TABLE.TABLE: '0' * 64}}, TABLE)


class Pcp5GateParsingTests(unittest.TestCase):
    def test_signoff_inventory_accepts_grouped_counts(self):
        drc = report({'TMC-20602': (TENSION, [tension(S + f'cpu|r{index}') for index in range(1500)])})
        rows = re.findall(r'^; ([A-Z]+-\d+) - [^;]+; (Critical|High|Medium|Low|Info)\s*;\s*' + common.COUNT
                          + r'\s*;\s*' + common.COUNT + r'\s*;', drc, re.M)
        self.assertEqual(rows, [('TMC-20602', 'Low', '1,500', '0')])
        detail = re.search(r'Number of violations:\s*' + common.COUNT + r'(?![\d,])', drc)
        self.assertEqual(detail[1], '1,500')
        self.assertIsNone(re.fullmatch(common.COUNT, '1,50'))
        self.assertIsNone(re.fullmatch(common.COUNT, ',500'))


class Pcp5ProducerTests(unittest.TestCase):
    def test_every_fit_gets_its_build_id(self):
        # The P5 diagnostics fit through fit_shell.py, not compile_board().
        source = (ROOT / 'boards/de25nano/pcp5/fit_shell.py').read_text()
        self.assertIn('pc.board.compile_project(pc, directory, hps, tool)', source)
        self.assertNotIn('hps.compile_project(', source)

    def test_one_model_named_by_its_core_and_its_seal_seed(self):
        self.assertEqual(pcp5.MODELS, ())
        self.assertEqual(tuple(pcp5.MACHINE.descriptions), ('pcp5',))
        self.assertEqual(pcp5.MACHINE.core_id, 'fes.pcp5')
        self.assertEqual(pcp5.MACHINE.abi_minor, 1)
        self.assertEqual(pcp5.SEED, 11)
        self.assertIn(('fes.media.pc-floppy', 1, 0), pcp5.MACHINE.interfaces)
        self.assertIn(('fes.fabric.de25-ata-paged', 1, 0), pcp5.MACHINE.interfaces)
        self.assertIn(('fes.capture.pc386-native', 1, 0, False), pcp5.MACHINE.interfaces)

    def test_spec_captures_every_p5_input_at_the_package_clock(self):
        spec = pcp5.MACHINE.spec(ROOT)
        rtl = sorted('sources/misteross/cores/fes-pcp5/rtl/' + path.name
                     for path in (ROOT / 'cores/fes-pcp5/rtl').iterdir() if path.suffix in ('.sv', '.svh'))
        self.assertTrue(set(rtl) <= spec.SOURCES)
        for name in ('boards/de25nano/pcp5/build.py', 'boards/de25nano/pcp5/signoff_bases.py',
                     'boards/de25nano/pcp5/lean.py', 'boards/de25nano/pcp5/fit_boot.py',
                     'cores/fes-pcp5/at_machine.py', 'boards/de25nano/pc386/signoff_bases.py',
                     'boards/de25nano/pc386/retimed_tension.py'):
            with self.subTest(name=name):
                self.assertIn('sources/misteross/' + name, spec.SOURCES)
        clock = spec.model_clock('pcp5')
        self.assertEqual(clock['hz'], 76422764)
        self.assertEqual(clock['c0'], 41)
        self.assertEqual(clock['pll_ip'], 'sources/misteross/boards/de25nano/pcp5/machine_pll_c41.ip')
        self.assertIn(clock['pll_ip'], spec.SOURCES)
        self.assertEqual(spec.board.clocks(spec, 'pcp5')[0], 76422764)
        # The package clock is above the bring-up RTL's and needs the high-clock RTL.
        self.assertEqual(spec.MODELS, {'pcp5': 'PCP5_HIGH_CLOCK'})
        self.assertIs(spec.clocks.MODEL_CLOCKS['pcp5'], spec.clocks.PRIVATE_PROFILES[spec.PROFILE])
        # A high-clock package carries the display reply in a hard-RAM mailbox, and seals its inputs.
        self.assertTrue(spec.MAILBOXES)
        self.assertNotIn('sources/misteross/boards/de25nano/pcp5/pcp5_status_snapshot.sv', spec.SOURCES)
        for name in ('video_mailboxes.py', 'pcp5_cdc_ram.sv'):
            with self.subTest(name=name):
                self.assertIn('sources/misteross/boards/de25nano/pcp5/' + name, spec.SOURCES)
        self.assertIn('sources/misteross/cores/fes-common/rtl/fes_display_cdc.v', spec.SOURCES)
        with self.assertRaises(ValueError):
            spec.model_clock('486dx')
        # The model's PLL pins, as the audio reference reads them.
        params = {'core_id': 'fes.pcp5', 'model': 'pcp5'}
        self.assertEqual(audio_reference.machine_pll(params),
                         ('boards/de25nano/pcp5/machine_pll_c41.ip', spec.clocks.C41['pll_ip_sha256']))

    def test_spec_offers_the_hooks_the_shared_producer_calls(self):
        spec = pcp5.MACHINE.spec(ROOT)
        # build_menu_package.authenticate_tools(spec, ...) and machine/board.py read these from the spec.
        locator = spec.load(spec.HERE.parent / 'build.py', 'de25_pcp5_tool_locator_test')
        self.assertTrue(hasattr(locator, 'de25_quartus_tools'))
        for name in ('NAME', 'DIRECTORY', 'CORE_ID', 'COMPONENT', 'SDC', 'ASSIGNMENTS', 'MODELS', 'SOURCES',
                     'component_files', 'project_files', 'model_clock', 'record_parameters',
                     'authenticate_front_end', 'board'):
            with self.subTest(name=name):
                self.assertTrue(hasattr(spec, name))
        self.assertEqual(spec.DIRECTORY, pcp5.MACHINE.directory)
        self.assertEqual(spec.CORE_ID, pcp5.MACHINE.core_id)
        self.assertTrue(spec.board.per_model_clocks(spec))
        self.assertTrue(spec.board.has_window(spec))

    def test_record_selects_the_reviewed_policy(self):
        spec = pcp5.MACHINE.spec(ROOT)
        self.assertEqual(spec.ASSIGNMENTS, (('AUTO_CLOCK_ENABLE_RECOGNITION', 'OFF', 'system|cpu_q16'),))
        parameters = spec.record_parameters(ROOT, 'pcp5')
        self.assertEqual(parameters['signoff_findings_review_policy'], mf.POLICY)
        self.assertEqual(parameters['clock_profile'], 'c41')
        self.assertEqual(parameters['pll_ip_sha256'], spec.clocks.C41['pll_ip_sha256'])
        self.assertEqual(parameters['firmware_profile'], 'fes-at')
        self.assertEqual(json.loads(parameters['firmware']),
                         json.loads(spec.pc.firmware_parameters(ROOT, fes_bios=True)['firmware']))
        self.assertTrue(spec.pc.fes_bios_sources() <= spec.SOURCES)
        self.assertEqual(parameters['cpu'], 'pcp5_at_cpu')
        self.assertTrue(parameters['x87_present'])
        self.assertTrue(parameters['presenter_removed'])
        self.assertNotIn('loaded_rearm_cycles', parameters)
        capture = json.loads(parameters['native_capture'])
        self.assertEqual(capture['NATIVE_CAPTURE'], 1)
        clock = spec.model_clock('pcp5')['clock']
        self.assertEqual(clock * capture['CAPTURE_AUDIO_N'] / capture['CAPTURE_AUDIO_D'], 48000)

    def test_record_keeps_reduced_bases_and_no_toggle_assignment(self):
        removed = {'parameters': {'core_id': 'fes.pcp5', 'presenter_removed': True}}
        plain = {'parameters': {'core_id': 'fes.pcp5'}}
        self.assertEqual(TABLE.toggle_assignment(removed), ())
        self.assertEqual(TABLE.toggle_assignment(plain), ())
        selected = TABLE.select_bases(removed)
        self.assertIs(selected, TABLE.BASES)
        names = {entry['name'] for entry in selected}
        self.assertIn('pcp5-hierarchy-tension', names)
        self.assertIn('pcp5-x87-adder-pipeline', names)
        self.assertIs(TABLE.select_bases(plain), TABLE.BASES)

    def test_board_prepare_calls_machine_component_files_without_native_kwarg(self):
        spec = pcp5.MACHINE.spec(ROOT)
        delegate = spec.board.delegate
        repo_root = delegate.ROOT
        paths = {
            delegate.BOARD + "display/build.py",
            *(delegate.BOARD + "shared-rtl/" + name for name in delegate.SHELL_FILES),
            delegate.COMMON + "rtl/fes_display_cdc.v",
            delegate.COMMON + "rtl/fes_build_id_rom.v",
            *(delegate.COMMON + "generated/" + name
              for name in ("fes_computer.vh", "fes_application.vh", "fes_display_plane.vh")),
            delegate.BOARD + "shared-rtl/generated/fes_firmware_upload.vh",
            delegate.BOARD + "shared-rtl/generated/fes_de25_computer.vh",
            *(delegate.BOARD + "scanout/" + name
              for name in ("fes_de25_min_session_display.v", "fes_de25_min_scanout.v", "generated/fes_de25_scanout.vh")),
            spec.MAILBOX_SOURCE,
        }
        sources = {path: (repo_root / path).read_bytes() for path in paths}
        standard_v = (ROOT / "boards/de25nano/pc386/fes_de25_pc386_standard.v").read_bytes()
        observed = {}

        with tempfile.TemporaryDirectory() as temp:
            output = Path(temp)

            def fake_prepare(prepared_spec, archive, out, revision=None, model=None, **_):
                files, derived, _ = delegate.component_files(prepared_spec, sources, model=model)
                observed["files"] = files
                observed["derived"] = derived
                hps = out / "combined/hps"
                cdc = "fes_display_cdc.v"
                staged = hps / "project/fes_mailbox" / cdc
                staged.parent.mkdir(parents=True, exist_ok=True)
                staged.write_bytes(files[cdc])
                record = {delegate.RECORD: {
                    "staged_source_sha256": {"fes_mailbox/" + cdc: derived[cdc]["sha256"]},
                    "derivations": {cdc: derived[cdc]},
                }}
                for path in (hps / "inputs.json", out / "snapshot.json"):
                    path.write_text(json.dumps(record))
                return output, None, None, None

            with patch.object(spec, "component_files", return_value=({"fes_de25_pc386_standard.v": standard_v}, {})), \
                    patch.object(spec.board.registered, "prepare", side_effect=fake_prepare):
                result = spec.board.prepare(spec, output / "vendor.tgz", output, model="pcp5")

        self.assertEqual(result[0], output)
        cdc_info = observed["derived"]["fes_display_cdc.v"]
        self.assertNotEqual(cdc_info["sha256"], cdc_info["upstream_sha256"])
        # Both readers of the build ID take it from a memory written after the fit.
        self.assertIn("fes_build_id_rom.v", observed["files"])
        scanout = observed["files"]["fes_de25_min_scanout.v"].decode()
        self.assertNotIn("BUILD_ID[", scanout)
        self.assertEqual(scanout.count("fes_build_id_rom #"), 1)
        self.assertEqual(standard_v.decode().count("fes_build_id_rom #"), 1)
        self.assertNotIn("BUILD_ID", standard_v.decode())


if __name__ == '__main__':
    unittest.main()

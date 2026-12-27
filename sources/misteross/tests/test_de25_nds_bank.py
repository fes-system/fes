"""Offline checks for the DS Bank B query. Synthetic observations are not fit evidence."""
import json
from pathlib import Path
import shutil
import subprocess
import tempfile
import unittest
from unittest import mock

from boards.de25nano.scanout import async_inputs, nds_bank as bank, video_outputs
from scripts.fes_build_common import BuildError


def drc(reset=bank.FITTED_RESETS[0]):
    summary, sections = [], []
    for rule, severity, rows in [
        ('CDC-50002', 'High', [bank.CDC_ROW, ['crop', 'armed', 'a', 'b', 'CDC', '']]),
        ('TMC-20021', 'Medium', [bank.IP_ROW]),
        ('LNT-30010', 'Low', [reset]),
    ]:
        columns = bank.HEADERS[rule]
        summary.append(f'; {rule} - rule ; {severity} ; {len(rows)} ; 0 ; tags ;\n')
        sections.append(f'Status:\tFAIL\n; {rule} - rule ;\n')
        sections.extend('; ' + ' ; '.join(row) + ' ;\n' for row in [columns, *rows])
    return ''.join(summary + sections)


def calibration(model):
    return f"""Snapshot:
    final
; From Node ; {bank.LEVEL} ;
; To Node ; {bank.META} ;
; Launch Clock ; {bank.REF} ;
; Latch Clock ; {bank.BUS} ;
; SDC Exception ; nds-clocks.sdc:32: set_data_delay -from [get_registers {{{bank.LEVEL}}}] -to [get_registers {{{bank.META}}}] 10.000 ;
; Max Delay Exception (Datapath Only) ; 10.000 ;
; Worst-Case Operating Conditions ; {model} ;
; Slack ; 4.886 ;
"""


def fixture(directory):
    edges, paths = [], []

    def path(role, source, target, clock, latch=None, reset=False):
        for kind in (('recovery', 'removal') if reset else ('setup', 'hold')):
            for model in sorted(video_outputs.MODELS):
                paths.append([model, role, kind, source, target, '0.023', clock, latch or clock])

    def link(source, target, clock):
        edges.append(['out', source, target])
        path('link', source, target, clock)

    def release(stem, target, latch=None, reset=True):
        tail = stem + '[1]'
        edges.append(['out', tail, target])
        if target not in bank.REMOTE:
            path('release', tail, target, bank.BUS if stem == bank.PORT else bank.REF, latch, reset)

    for stem, drivers in bank.ROOTS.items():
        link(stem + '[0]', stem + '[1]', bank.BUS if stem == bank.PORT else bank.REF)
        for driver in drivers:
            for index in (0, 1):
                edges.append(['clear', f'{stem}[{index}]', driver])
    release(bank.CAL, bank.LEVEL)
    release(bank.CAL, bank.CAL_IP + 'local_register')
    release(bank.CONFIG, bank.VIDEO + 'monitor_ready_source')
    release(bank.CONFIG, bank.VIDEO + 'hdmi_config|foo', 'adv7513_config')
    for target in bank.REMOTE:
        release(bank.CONFIG, target)
    for target in bank.PORT_PIPELINE:
        release(bank.PORT, target, reset=False)
        edges.append(['in', target, bank.PORT + '[1]'])
    release(bank.PORT, bank.SESSION + 'loader|rom_bytes[29]', reset=False)
    release(bank.PORT, bank.SESSION + 'loader|w_pending', reset=False)
    for i in range(126):
        release(bank.PORT, bank.SESSION + f'loader|guest|test_data[{i}]', reset=False)
    for target in bank.LOCK_CLEAR:
        release(bank.PORT, target)
    release(bank.PORT, bank.ARCH + 'controller_reset', reset=False)
    for node in ('reduce_nor_3~0_R4', 'reduce_nor_3~0_R12', 'i27~0_R12', 'i27~0_BLOCK_INPUT_MUX_PASSTHROUGH'):
        release(bank.PORT, 'soc_inst|subsys_periph|mm_interconnect_1|router|' +
                node + '_X76_Y40_N0_I13_dff', reset=False)
    release(bank.PORT, 'fes_audio_inst|audio|held_sample[30]', reset=False)
    release(bank.PORT, 'soc_inst|subsys_periph|pb_cpu_0|altera_avalon_mm_bridge_inst|cmd_read', reset=False)
    link(bank.QUALIFIED + '[0]', bank.QUALIFIED + '[1]', video_outputs.CLOCK)
    link(bank.META, bank.SECOND, bank.BUS)
    link(bank.SECOND, bank.READY, bank.BUS)
    controller = bank.ARCH + 'controller'
    edges.extend([['out', bank.LEVEL, bank.META], ['in', bank.META, bank.LEVEL],
                  ['in', bank.SECOND, bank.META], ['in', bank.READY, bank.SECOND],
                  ['in', bank.READY, controller]])
    path('controller', controller, bank.READY, bank.BUS)
    path('hard_ip', bank.HARD_FROM, bank.HARD_TO, bank.BUS)
    for i, model in enumerate(sorted(video_outputs.MODELS)):
        (directory / f'calibration-{i}.rpt').write_text(calibration(model))
    for name, items in [('topology.tsv', edges), ('paths.tsv', paths)]:
        (directory / name).write_text(''.join('\t'.join(row) + '\n' for row in items))


class BankTests(unittest.TestCase):
    def setUp(self):
        self.base = Path(self.enterContext(tempfile.TemporaryDirectory()))
        self.fit = self.base / 'fit'
        self.out = self.base / 'nds-bank'
        self.reports = self.base / 'fixture'
        self.reports.mkdir()
        self.drc = self.fit / bank.PROJECT / 'output_files/golden_top.tq.drc.signoff.rpt'
        self.drc.parent.mkdir(parents=True)
        self.drc.write_text(drc())
        self.synth = self.drc.with_name('golden_top.drc.synthesized.rpt')
        self.synth.write_text(drc(bank.SYNTH_RESET))
        fixture(self.reports)

    @unittest.skipUnless(shutil.which('tclsh'), 'requires Tcl')
    def test_sdc_globals_do_not_alias_query_state(self):
        # The production SDC leaves a global "pins" array in the interpreter.
        # Exercise the actual query with empty path collections. Report
        # completeness and timing are checked separately against the fixtures.
        script = self.base / 'check.tcl'
        script.write_text("""
lassign $argv query project
set quartus(args) [list $project $project]
foreach name {load_package project_open create_timing_netlist update_timing_netlist
              set_operating_conditions delete_timing_netlist project_close} {
    proc $name args {}
}
proc read_sdc {} {uplevel 1 {set pins(board) keep; set clear_pins(board) keep}}
proc get_collection_size c {llength $c}
proc foreach_in_collection {var items body} {uplevel 1 [list foreach $var $items $body]}
proc get_registers {flag node} {list $node}
proc get_pins args {return clear}
proc get_fanouts args {}
proc get_fanins {node args} {if {$node eq "clear"} {return source}}
proc get_node_info {flag node} {return $node}
proc get_available_operating_conditions {} {return {a b c d}}
proc get_operating_conditions_info {flag corner} {return $corner}
proc get_timing_paths args {}
proc report_timing args {return 1}
source $query
if {$pins(board) ne "keep" || $clear_pins(board) ne "keep"} {error "board pins changed"}
""")
        subprocess.run(['tclsh', script, bank.HERE / 'nds_bank.tcl', self.base],
                       check=True, timeout=10)
        rows = (self.base / 'topology.tsv').read_text().splitlines()
        self.assertEqual(len(set(rows)), 6)
        self.assertTrue(all(row.startswith('clear\t') for row in rows))

    def test_audio_calibration_and_phy_timing_cannot_be_omitted(self):
        master = 'fes_audio_pll|iopll_0_outclk0'
        phy = bank.BANK + '_0_phy_clk_0'
        channels = ('bit', 'word')
        actual = {(kind, clock) for clock in (master, bank.REF)
                  for kind in ('Setup', 'Hold', 'Recovery', 'Removal')}
        actual.update(('Setup Data Delay', clock) for clock in (master, bank.BUS, video_outputs.CLOCK))
        actual.update(('Minimum Pulse Width', clock)
                      for clock in (bank.REF, bank.BUS, video_outputs.CLOCK, master, phy))
        actual.update(('Minimum Pulse Width', f'de25_i2s_{channel}_clock{suffix}')
                      for channel in channels for suffix in ('', '_output'))
        actual.update({('Setup', 'de25_i2s_bit_clock_output'), ('Hold', phy)})
        bank.require_timing(actual)
        for missing in actual:
            with self.subTest(missing=missing), self.assertRaisesRegex(BuildError, 'missing numerical'):
                bank.require_timing(actual - {missing})

    def test_scanner_row_stays_outside_the_bank_review(self):
        result = bank.review(self.fit, self.reports)
        self.assertEqual(result['calibration_row'], bank.CDC_ROW)
        self.assertEqual([x['id'] for x in result['findings']], ['TMC-20021', 'LNT-30010'])
        self.assertEqual(set(result['coverage']['data_delay_slack_ns']), video_outputs.MODELS)
        for old, new in [('; Medium ; 1 ; 0', '; Medium ; 1 ; 1'),
                         ('334 (from IP)', '335 (from IP)'), (bank.META, bank.SECOND)]:
            self.drc.write_text(drc().replace(old, new))
            with self.assertRaises(BuildError):
                bank.review(self.fit, self.reports)

    def test_bind_each_fitted_count_to_the_same_synthesized_port(self):
        for count, enables in (('126', '6'), ('132', '4'), ('135', '6')):
            self.drc.write_text(drc().replace('; 0 ; 126 ; 6 ;', f'; 0 ; {count} ; {enables} ;'))
            result = bank.review(self.fit, self.reports)
            self.assertEqual(result['synthesized_reset'][4:7], ['0', '98', '4'])
            self.assertEqual(result['findings'][-1]['row'][4:7], ['0', count, enables])
        # The smaller release inventory still covers 126 but cannot cover 135.
        for name in ('topology.tsv', 'paths.tsv'):
            path = self.reports / name
            path.write_text(''.join(line for line in path.read_text().splitlines(True)
                                    if not any(f'test_data[{i}]' in line for i in range(122, 126))))
        with self.assertRaisesRegex(BuildError, 'reset or enable'):
            bank.review(self.fit, self.reports)
        self.drc.write_text(drc())
        bank.review(self.fit, self.reports)

    def test_check_the_synthesized_row_even_when_the_final_row_matches(self):
        original = self.synth.read_text()
        for old, new in [('; 0 ; 98 ; 4 ;', '; 0 ; 99 ; 4 ;'),
                         ('; 0 ; 98 ; 4 ;', '; 0 ; 126 ; 6 ;'),
                         ('; 0 ; 98 ; 4 ;', '; 1 ; 98 ; 4 ;'),
                         ('rom_bytes[29]', 'rom_bytes[28]'),
                         ('; Low ; 1 ; 0 ;', '; Low ; 1 ; 1 ;')]:
            with self.subTest(new=new), self.assertRaisesRegex(BuildError, 'LNT-30010'):
                self.synth.write_text(original.replace(old, new))
                bank.review(self.fit, self.reports)
        self.synth.unlink()
        with self.assertRaisesRegex(BuildError, 'synthesis DRC'):
            bank.review(self.fit, self.reports)

    def test_require_the_synchronous_reset_and_enable_row(self):
        for old, new in [
                ('; -- ;', '; ' + bank.READY + '|CLRN ;'),
                ('; 0 ; 126 ; 6 ;', '; 3 ; 120 ; 6 ;'),
                ('; 0 ; 126 ; 6 ;', '; 0 ; 127 ; 6 ;'),
                ('; 0 ; 126 ; 6 ;', '; 0 ; 126 ; 4 ;'),
                ('; 0 ; 126 ; 6 ;', '; 0 ; 131 ; 4 ;'),
                ('; 0 ; 126 ; 6 ;', '; 0 ; 132 ; 6 ;'),
                ('; 0 ; 126 ; 6 ;', '; 0 ; 133 ; 4 ;'),
                ('; 0 ; 126 ; 6 ;', '; 0 ; 134 ; 6 ;'),
                ('; 0 ; 126 ; 6 ;', '; 0 ; 136 ; 6 ;'),
                ('; 0 ; 126 ; 6 ;', '; 0 ; 135 ; 7 ;'),
                ('; 0 ; 126 ; 6 ;', '; 0 ; 126 ; 7 ;'),
                ('w_pending|ENA', 'other|ENA'),
                ('; Low ; 1 ; 0 ;', '; Low ; 1 ; 1 ;')]:
            with self.subTest(old=old, new=new):
                self.assertIn(old, drc())
                self.drc.write_text(drc().replace(old, new))
                with self.assertRaisesRegex(BuildError, 'LNT-30010'):
                    bank.review(self.fit, self.reports)

    def test_require_timed_representatives_and_correct_release_types(self):
        report = self.reports / 'paths.tsv'
        original = report.read_text()
        for node in ('i27~0_R12', 'reduce_nor_3~0_R12', 'lock_sync_inst|din_s1', bank.READY, 'loader|rom_bytes[29]'):
            with self.subTest(node=node):
                # All corners are present, but the check type is wrong.
                opposite = {'recovery': 'setup', 'removal': 'hold', 'setup': 'recovery', 'hold': 'removal'}
                lines = [line.split('\t') for line in original.splitlines()]
                for row in lines:
                    if row[1] == 'release' and node in row[4]:
                        row[2] = opposite[row[2]]
                report.write_text(''.join('\t'.join(row) + '\n' for row in lines))
                with self.assertRaisesRegex(BuildError, 'port reset type'):
                    bank.review_reports(self.reports, bank.FITTED_RESETS[0])
        # Even a complete timing inventory cannot omit the named enable.
        for path in (report, self.reports / 'topology.tsv'):
            text = original if path == report else path.read_text()
            path.write_text(text.replace('loader|w_pending', 'loader|other'))
        with self.assertRaisesRegex(BuildError, 'reset or enable'):
            bank.review_reports(self.reports, bank.FITTED_RESETS[0])

    def test_reject_unsafe_or_incomplete_fitted_paths(self):
        for name, old, new in [
            ('topology.tsv', 'held_sample', 'unrelated_audio'),
            ('topology.tsv', 'cmd_read', 'unrelated_master'),
            ('topology.tsv', 'router|i27~0_R12', 'router|i28~0_R12'),
            ('topology.tsv', 'router|reduce_nor_3~0_R4', 'router|reduce_nor_3~0_R5'),
            ('topology.tsv', 'router|reduce_nor_3~0_R12', 'router|reduce_nor_3~0_R11'),
            ('topology.tsv', bank.SDM, 'warm_reset'),
            ('topology.tsv', bank.CAL_IP, bank.VIDEO),
            ('topology.tsv', bank.VIDEO + 'monitor_ready_source', bank.READER + 'other'),
            ('topology.tsv', 'out\t' + bank.META, 'in\t' + bank.META),
            ('topology.tsv', bank.ARCH + 'controller', 'untimed_ready'),
            ('paths.tsv', '0.023', '-0.001'), ('paths.tsv', '0.023', 'NaN'),
            ('paths.tsv', 'adv7513_config', bank.BUS),
            ('paths.tsv', bank.HARD_FROM, bank.META),
            ('calibration-0.rpt', '10.000', '15.000'),
            ('calibration-0.rpt', 'final', 'synthesis'),
            ('calibration-0.rpt', '4.886', '-0.001'),
        ]:
            with self.subTest(name=name, old=old):
                report = self.reports / name
                original = report.read_text()
                self.assertIn(old, original)
                report.write_text(original.replace(old, new, 1))
                with self.assertRaises(BuildError):
                    bank.review_reports(self.reports, bank.FITTED_RESETS[0])
                report.write_text(original)

    def test_require_every_corner_and_reject_duplicate_paths(self):
        report = self.reports / 'paths.tsv'
        lines = report.read_text().splitlines(True)
        for family in ('hard_ip', 'release', 'link', 'controller'):
            target = next(line for line in lines if family in line)
            for changed in ([row for row in lines if row != target], lines + [target]):
                report.write_text(''.join(changed))
                with self.assertRaises(BuildError):
                    bank.review_reports(self.reports, bank.FITTED_RESETS[0])

    def test_source_has_no_unreviewed_consumers(self):
        with (self.reports / 'topology.tsv').open('a') as f:
            f.write(f'out\t{bank.META}\t{bank.SESSION}data\n')
        with self.assertRaises(BuildError):
            bank.review_reports(self.reports, bank.FITTED_RESETS[0])

    def test_replay_authenticates_the_query_and_reports(self):
        def query(command, **kwargs):
            shutil.copytree(self.reports, command[4], dirs_exist_ok=True)

        with (mock.patch.object(async_inputs, 'bindings', return_value={'qdb': 'fit'}),
              mock.patch.object(bank, 'compiled_source', return_value={'reset': 'reviewed'}),
              mock.patch.object(bank.subprocess, 'run', side_effect=query)):
            copied = self.base / 'project-inputs' / bank.PROJECT
            target = copied / 'output_files' / self.synth.name
            target.parent.mkdir(parents=True)
            target.write_text(self.synth.read_text() + 'changed')
            with self.assertRaisesRegex(BuildError, 'query copy'):
                bank.collect(self.fit, copied, self.out, '/bin/false')
            shutil.copyfile(self.synth, target)
            bank.collect(self.fit, copied, self.out, '/bin/false')
            self.synth.write_text(self.synth.read_text() + 'changed')
            with self.assertRaisesRegex(BuildError, 'changed result'):
                bank.verify(self.fit, self.out)
            shutil.copyfile(target, self.synth)
            self.assertEqual(bank.verify(self.fit, self.out)['policy'], bank.POLICY)
            path = self.out / 'receipt.json'
            original = path.read_text()
            receipt = json.loads(original)
            receipt['command'][2] = '/other/nds_bank.tcl'
            path.write_text(json.dumps(receipt))
            with self.assertRaises(BuildError):
                bank.verify(self.fit, self.out)
            path.write_text(original)
            (self.out / 'reports/paths.tsv').write_text('')
            with self.assertRaises(BuildError):
                bank.verify(self.fit, self.out)

    def test_source_pins_include_staged_files_and_generated_emif_sdc(self):
        project = self.fit / bank.PROJECT
        top = project / 'golden_top.v'
        top.write_text("""fes_de25_top_reset nds_cal_reset (
           .clk(CLOCK0_50), .ninit_done(ninit_done), .pll_locked(1'b1), .reset_n(cal_reset_n)
        );
        nds_emif fpga_ddr (
           .clock50(CLOCK0_50), .cal_reset_n(cal_reset_n), .ninit_done(ninit_done),
           .ddram_clk(fpga_ddr_clk), .axi_reset(fpga_ddr_axi_reset));
        qsys_top soc_inst (.fes_scanout_fpga_ddr_clk(fpga_ddr_clk),
           .fes_scanout_fpga_ddr_axi_reset(fpga_ddr_axi_reset));""")
        assignments, staged, memory, pins = [], {}, {}, {}
        for name in bank.PINNED:
            path = project / name
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_text(name)
            pins[name] = async_inputs.sha(path)
            if name == bank.IP_PATH:
                continue
            if name.startswith('fes_fpga_ddr/'):
                memory[name] = pins[name]
            else:
                staged[name] = pins[name]
            if name != 'fes_mailbox/clocks.sdc':
                kind = {'.sv': 'SYSTEMVERILOG_FILE', '.v': 'VERILOG_FILE', '.sdc': 'SDC_FILE'}[path.suffix]
                assignments.append(f'set_global_assignment -name {kind} {name}')
        (project / 'golden_top.qsf').write_text('\n'.join(assignments))
        inputs = {'scanout': {'compiled_top_sha256': async_inputs.sha(top)},
                  'standard_zx81': {'core': 'fes.nds', 'staged_source_sha256': staged,
                                    'standard_sdc_sha256': staged['fes_mailbox/nds-clocks.sdc'],
                                    'fpga_ddr': {'clock_hz': 100000000, 'source_sha256': memory}}}
        (project.parent / 'inputs.json').write_text(json.dumps(inputs))
        with (mock.patch.object(bank, 'PINNED', pins),
              mock.patch.object(bank.bridge_reset, 'selected', return_value=bank.bridge_reset.NDS_POLICY)):
            self.assertIn(bank.IP_PATH, bank.compiled_source(self.fit))
            (project / bank.IP_PATH).write_text('changed')
            with self.assertRaises(BuildError):
                bank.compiled_source(self.fit)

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


def drc():
    summary, sections = [], []
    for rule, severity, rows in [
        ('CDC-50002', 'High', [bank.CDC_ROW, ['crop', 'armed', 'a', 'b', 'CDC', '']]),
        ('TMC-20021', 'Medium', [bank.IP_ROW]),
    ]:
        columns = bank.HEADERS[rule]
        summary.append(f'; {rule} - rule ; {severity} ; {len(rows)} ; 0 ; tags ;\n')
        sections.append(f'Status:\tFAIL\n; {rule} - rule ;\n')
        sections.extend('; ' + ' ; '.join(row) + ' ;\n' for row in [columns, *rows])
    summary.append('; LNT-30010 - rule ; Low ; 0 ; 0 ; tags ;\n')
    sections.append('Status:\tPASS\nSeverity:\tLow\nNumber of violations: 0\n; LNT-30010 - rule ;\n')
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


def pcm_reports(directory, bits):
    for i, model in enumerate(sorted(video_outputs.MODELS)):
        for kind, field, delay, sdc in [
            ('setup', 'Max Delay Exception', '10.000', '47: set_max_delay'),
            ('hold', 'Min Delay Exception', '0.000', '48: set_min_delay'),
            ('data', 'Max Delay Exception (Datapath Only)', '10.000', '45: set_data_delay'),
        ]:
            text = 'Snapshot:\n    final\n'
            for bit in bits:
                text += f"""; Path Summary ;
; From Node ; fes_audio_inst|audio|held_sample[{bit}] ;
; To Node ; fes_audio_inst|audio|pcm[{bit}] ;
; Launch Clock ; {bank.BUS} ;
; Latch Clock ; fes_audio_pll|iopll_0_outclk0 ;
; Worst-Case Operating Conditions ; {model} ;
; SDC Exception ; nds-clocks.sdc:{sdc} -from [get_registers {{fes_audio_inst|audio|held_sample[*]}}] -to [get_registers {{fes_audio_inst|audio|pcm[*]}}] {delay} ;
; {field} ; {delay} ;
; Slack ; 0.002 (MET) ;
; Statistics ;
"""
            (directory / f'pcm-{i}-{kind}.rpt').write_text(text)


def fixture(directory, retimed=False, size_loads=None):
    (directory / "mode-copies.tsv").write_text("")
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
    for i in range(30):
        for suffix in (size_loads or {}).get(i, ('',)):
            release(bank.PORT, bank.SESSION + f'loader|rom_bytes[{i}]' + suffix, reset=False)
    for i in range(64):
        release(bank.PORT, bank.SESSION + f'clocks[{i}]', reset=False)
    for flag in ('aw_pending', 'w_pending', 'abandoned', 'bad_read', 'guest|backing|discard'):
        release(bank.PORT, bank.SESSION + 'loader|' + flag, reset=False)
    release(bank.PORT, bank.PORT + '[1]~BLOCK_INPUT_MUX_PASSTHROUGH_X83_Y12_N0_I65_dff', reset=False)
    for target in bank.LOCK_CLEAR:
        release(bank.PORT, target)
    release(bank.PORT, bank.ARCH + 'controller_reset', reset=False)
    for node in ('reduce_nor_3~0_R4', 'reduce_nor_3~0_R6', 'reduce_nor_3~0_R12', 'i27~0_R12', 'i27~0_BLOCK_INPUT_MUX_PASSTHROUGH'):
        release(bank.PORT, 'soc_inst|subsys_periph|mm_interconnect_1|router|' +
                node + '_X76_Y40_N0_I13_dff', reset=False)
    for bit in range(32):
        release(bank.PORT, f'fes_audio_inst|audio|held_sample[{bit}]', reset=False)
    pcm_reports(directory, range(32))
    bridge = 'soc_inst|subsys_periph|pb_cpu_0|altera_avalon_mm_bridge_inst|'
    for name in ('cmd_read', 'wr_reg_waitrequest'):
        release(bank.PORT, bridge + name, reset=False)
    if retimed:
        release(bank.PORT, bridge + 'wait_rise~R12_X84_Y39_N0_I0_dff', reset=False)
    for i in range(32):
        if not retimed or i not in (0, 2, 3, 5, 9, 10, 18, 22):
            release(bank.PORT, bridge + f'wr_reg_writedata[{i}]', reset=False)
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
        self.synth.write_text(drc())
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
              set_operating_conditions delete_timing_netlist project_close read_atom_netlist get_atom_nodes} {
    proc $name args {}
}
proc read_sdc {} {uplevel 1 {set pins(board) keep; set clear_pins(board) keep}}
proc get_collection_size c {llength $c}
proc foreach_in_collection {var items body} {uplevel 1 [list foreach $var $items $body]}
proc get_registers {flag node} {
    if {[string first {fes_audio_inst|audio|} $node] == 0} {return [lrepeat 32 $node]}
    return [list $node]
}
proc get_pins args {return clear}
proc get_fanouts args {}
proc get_fanins {node args} {if {$node eq "clear"} {return source}}
proc get_node_info {flag node} {return $node}
proc get_available_operating_conditions {} {return {a b c d}}
proc get_operating_conditions_info {flag corner} {return $corner}
proc get_timing_paths args {}
proc report_timing args {
    if {[lsearch -exact $args 33] >= 0} {return 32}
    return 1
}
source $query
if {$pins(board) ne "keep" || $clear_pins(board) ne "keep"} {error "board pins changed"}
""")
        subprocess.run(['tclsh', script, bank.HERE / 'nds_bank.tcl', self.base],
                       check=True, timeout=10)
        rows = (self.base / 'topology.tsv').read_text().splitlines()
        self.assertEqual(len(set(rows)), 6)
        self.assertTrue(all(row.startswith('clear\t') for row in rows))

    def test_stereo_requires_complete_direct_or_attenuated_lanes(self):
        models = sorted(video_outputs.MODELS)
        direct = [*range(6, 16), *range(22, 32)]
        for bits in (direct, list(range(32)), direct[:-1], direct[1:] + [5], list(range(31))):
            pcm_reports(self.reports, bits)
            held = {f'fes_audio_inst|audio|held_sample[{i}]' for i in bits}
            with self.subTest(bits=bits):
                if bits in (direct, list(range(32))):
                    result = bank.pcm_timing(self.reports, held, models)
                    self.assertEqual(result['bits'], bits)
                    self.assertEqual(result['path_count'], 12 * len(bits))
                    self.assertEqual(result['worst_slack_ns']['hold'], '0.002')
                else:
                    with self.assertRaisesRegex(BuildError, 'stereo register inventory'):
                        bank.pcm_timing(self.reports, held, models)
        pcm_reports(self.reports, direct)
        with self.assertRaisesRegex(BuildError, 'stereo paths'):
            bank.review_reports(self.reports)

    def test_stereo_rejects_bad_path_and_effective_exceptions(self):
        for kind in ('setup', 'hold', 'data'):
            report = self.reports / f'pcm-2-{kind}.rpt'
            original = report.read_text()
            for old, new in [
                ('final', 'synthesis'), ('0.002', '-0.001'), ('0.002', 'NaN'),
                ('pcm[21]', 'pcm[20]'), ('held_sample[1]', 'held_sample[11]'),
                ('audio_pll', 'other_pll'), ('Launch Clock', 'Latch Clock'),
                ('nds-clocks.sdc', 'other.sdc'), ('[get_registers', '[get_pins'),
                ('Delay Exception', 'Delay Limit'), ('Statistics', 'Other'),
                ('; Slack ;', '; Slack ; 0.001 ;\n; Slack ;'),
                ('; Slack ;', '; Min Delay Exception ; 0.000 ;\n; Slack ;'),
                (sorted(video_outputs.MODELS)[2], sorted(video_outputs.MODELS)[1]),
            ]:
                with self.subTest(kind=kind, old=old), self.assertRaises(BuildError):
                    report.write_text(original.replace(old, new, 1))
                    bank.review_reports(self.reports)
            report.write_text(original)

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

    def test_numbered_mode_copy_requires_its_fitted_clock_and_data(self):
        node = bank.MODE_LATCH + '~DUPLICATE_Duplicate_11'
        drc = ('; TMC-20602 - Endpoint tension ; Low ; 1 ; 0 ; tags ;\n'
               'Status: Failed\n; TMC-20602 - Endpoint tension ;\n'
               f'; Register Name ; Waived ;\n; {node} ; ;\n')
        path = self.reports / 'mode-copies.tsv'
        valid = f'{node}\tD\t{bank.MODE_LATCH}~DUPLICATE.comb\n{node}\tCLK\tpll_inst|iopll_0|tennm_ph2_iopll\n'
        path.write_text(valid)
        self.assertEqual(bank.mode_copies(drc, self.reports), [node])
        for pins in ('', valid.replace('~DUPLICATE.comb', '~.comb'), valid.replace('pll_inst', 'wrong_pll'),
                     valid + valid.splitlines(True)[0], valid + f'{node}\tSCLR\tunexpected\n'):
            path.write_text(pins)
            with self.subTest(pins=pins), self.assertRaises(BuildError):
                bank.mode_copies(drc, self.reports)

    def test_scanner_row_stays_outside_the_bank_review(self):
        result = bank.review(self.fit, self.reports)
        self.assertEqual(result['calibration_row'], bank.CDC_ROW)
        self.assertEqual([x['id'] for x in result['findings']], ['TMC-20021'])
        self.assertEqual(set(result['coverage']['data_delay_slack_ns']), video_outputs.MODELS)
        for old, new in [('; Medium ; 1 ; 0', '; Medium ; 1 ; 1'),
                         ('334 (from IP)', '335 (from IP)'), (bank.META, bank.SECOND)]:
            self.drc.write_text(drc().replace(old, new))
            with self.assertRaises(BuildError):
                bank.review(self.fit, self.reports)

    def test_clean_release_is_mandatory_at_both_stages(self):
        for report in (self.synth, self.drc):
            for old, new in [
                    ('; Low ; 0 ; 0 ;', '; Low ; 1 ; 0 ;'),
                    ('; Low ; 0 ; 0 ;', '; Low ; 0 ; 1 ;'),
                    ('; Low ; 0 ; 0 ;', '; High ; 0 ; 0 ;'),
                    ('; LNT-30010 - rule ; Low', '; LNT-30011 - rule ; Low'),
                    ('Status:\tPASS', 'Status:\tFAIL'),
                    ('Number of violations: 0', 'Number of violations: 1'),
                    ('0\n; LNT-30010 - rule ;', '0\n; LNT-30011 - rule ;'),
                    ('0\n; LNT-30010 - rule ;', '0\n; LNT-30010 - rule ;\n; extra ;'),
            ]:
                with self.subTest(stage=report.name, change=new):
                    self.assertIn(old, drc())
                    report.write_text(drc().replace(old, new))
                    with self.assertRaisesRegex(BuildError, 'LNT-30010'):
                        bank.review(self.fit, self.reports)
                    report.write_text(drc())
        self.synth.unlink()
        with self.assertRaisesRegex(BuildError, 'synthesis DRC'):
            bank.review(self.fit, self.reports)

    def test_check_port_consumers_even_when_topology_and_paths_agree(self):
        files = [self.reports / name for name in ('topology.tsv', 'paths.tsv')]
        originals = {p: p.read_text() for p in files}
        for node in ('bad_read', 'aw_pending', 'abandoned', 'guest|backing|discard', 'clocks[2]',
                     'rom_bytes[0]', 'rom_bytes[29]'):
            for path, text in originals.items():
                self.assertIn(node, text)
                path.write_text(text.replace(node, 'unrelated'))
            with self.subTest(node=node), self.assertRaisesRegex(BuildError, 'missing'):
                bank.review_reports(self.reports)

    def test_retimed_write_flags_need_the_clocked_reset_load(self):
        files = [self.reports / name for name in ('topology.tsv', 'paths.tsv')]
        originals = {p: p.read_text() for p in files}

        def write(address, data):
            for path, text in originals.items():
                text = text.replace('loader|aw_pending', 'loader|aw_pending' + address)
                path.write_text(text.replace('loader|w_pending', 'loader|w_pending' + data))

        clear = '~SCLR_dff'
        copies = '~DUPLICATESCLR_dff'
        for address, data in (('', clear), (copies, clear), ('', copies)):
            write(address, data)
            bank.review_reports(self.reports)
        invalid = ('~.comb', '~ENA_dff', '~SCLR_dff~DUPLICATE', '~DUPLICATE',
                   '~DUPLICATE.comb', '~DUPLICATEENA_dff', copies + '~DUPLICATE')
        for address, data in [(clear, '')] + [(s, clear) for s in invalid] + [(copies, s) for s in invalid]:
            write(address, data)
            with self.subTest(address=address, data=data), self.assertRaisesRegex(BuildError, 'synchronous reset consumer'):
                bank.review_reports(self.reports)

    def test_port_size_bit_has_both_halves_or_one_complete_load(self):
        for index, prefix in ((8, '~DUPLICATE'), (16, '~DUPLICATE'), (13, '~'), (14, '~'), (26, '~')):
            fixture(self.reports, size_loads={index: (prefix + 'SCLR_dff', prefix + 'ENA_dff')})
            with self.subTest(index=index):
                bank.review_reports(self.reports)
        # Multiple timed physical copies may accompany a complete data load.
        fixture(self.reports, size_loads={4: ('~.comb', '~DUPLICATE', '~C4_X85_Y10_N0_I0_dff')})
        bank.review_reports(self.reports)

    def test_port_size_bit_rejects_mixed_incomplete_and_extra_controls(self):
        for index, prefix in ((8, '~DUPLICATE'), (16, '~DUPLICATE'), (13, '~'), (14, '~'), (26, '~')):
            clear, enable = prefix + 'SCLR_dff', prefix + 'ENA_dff'
            other = '~' if prefix == '~DUPLICATE' else '~DUPLICATE'
            for loads in ((clear,), (enable,), (clear, enable + '~DUPLICATE'),
                          (clear, other + 'ENA_dff'), (other + 'SCLR_dff', enable),
                          ('', enable), ('~.comb', clear), (clear, enable, '~other'),
                          (other + 'SCLR_dff', other + 'ENA_dff')):
                fixture(self.reports, size_loads={index: loads})
                with self.subTest(index=index, loads=loads), self.assertRaisesRegex(BuildError, 'missing timed'):
                    bank.review_reports(self.reports)
        for index in (12, 15, 25, 29):
            fixture(self.reports, size_loads={index: ('~SCLR_dff', '~ENA_dff')})
            with self.subTest(index=index), self.assertRaisesRegex(BuildError, 'missing timed'):
                bank.review_reports(self.reports)

    def test_each_split_control_requires_all_corners_and_the_port_clock(self):
        pair = ('~SCLR_dff', '~ENA_dff')
        fixture(self.reports, size_loads={13: pair, 14: pair, 16: ('~DUPLICATESCLR_dff', '~DUPLICATEENA_dff')})
        bank.review_reports(self.reports)
        paths = self.reports / 'paths.tsv'
        text = paths.read_text()
        for bit in (13, 14):
            for suffix in pair:
                target = f'loader|rom_bytes[{bit}]' + suffix
                row = next(line for line in text.splitlines(True) if target in line and '\thold\t' in line)
                for replacement in ('', row.replace(bank.BUS, bank.REF), row.replace('0.023', '-0.001')):
                    self.assertNotEqual(row, replacement)
                    paths.write_text(text.replace(row, replacement, 1))
                    with self.subTest(target=target, replacement=replacement), self.assertRaises(BuildError):
                        bank.review_reports(self.reports)

    def test_single_c4_routes_all_three_address_decoders(self):
        prefix = 'soc_inst|subsys_periph|mm_interconnect_1|router|reduce_nor_3~0_'
        c4 = prefix + 'C4_X67_Y42_N0_I11_dff'
        files = {self.reports / name: (self.reports / name).read_text().splitlines(True)
                 for name in ('topology.tsv', 'paths.tsv')}

        def write(*targets):
            for path, lines in files.items():
                with path.open('w') as stream:
                    for line in lines:
                        if prefix not in line:
                            stream.write(line)
                        elif prefix + 'R6' in line:
                            for node in targets:
                                stream.write(line.replace(prefix + 'R6_X76_Y40_N0_I13_dff', node))

        write(c4)
        bank.review_reports(self.reports)
        report = self.reports / 'paths.tsv'
        text = report.read_text()
        hold = next(line for line in text.splitlines(True) if c4 in line and '\thold\t' in line)
        for replacement in ('', hold.replace(bank.BUS, bank.REF, 1), hold.replace('0.023', '-0.001')):
            report.write_text(text.replace(hold, replacement, 1))
            with self.subTest(replacement=replacement), self.assertRaises(BuildError):
                bank.review_reports(self.reports)
        for routes in ((c4.replace('Y42', 'Y43'),), (c4.replace('I11', 'I12'),),
                       (c4, bank.ROUTER_R6), (c4, bank.ROUTER_C4, bank.ROUTER_R6),
                       (c4, *bank.ROUTER_SPLIT), (bank.ROUTER_C4,)):
            write(*routes)
            with self.subTest(routes=routes), self.assertRaises(BuildError):
                bank.review_reports(self.reports)

    def test_retimed_discard_and_router_require_the_complete_fitted_loads(self):
        discard = 'guest|backing|discard'
        endpoints = (discard + '~DUPLICATE', discard + '~C4_X89_Y11_N0_I10_dff',
                     discard + '~C4_X87_Y7_N0_I48_dff')
        router = 'reduce_nor_3~0_'
        c4 = router + 'C4_X66_Y40_N0_I17_dff'
        r6 = router + 'R6_X69_Y45_N0_I7_dff'
        files = {}
        for name in ('topology.tsv', 'paths.tsv'):
            path = self.reports / name
            fitted = []
            for line in path.read_text().splitlines(True):
                if discard in line:
                    fitted.extend(line.replace(discard, node) for node in endpoints)
                elif router + 'R6' in line:
                    fitted.extend(line.replace(router + 'R6_X76_Y40_N0_I13_dff', node) for node in (c4, r6))
                else:
                    fitted.append(line)
            files[path] = ''.join(fitted)
            path.write_text(files[path])
        bank.review_reports(self.reports)
        for node in (*endpoints, c4, r6):
            with self.subTest(node=node):
                invalid = (node.replace('N0', 'N1'),) if node in (c4, r6) else (discard, discard + '~.comb')
                for other in invalid:
                    for path, text in files.items():
                        path.write_text(text.replace(node, other))
                    with self.assertRaises(BuildError):
                        bank.review_reports(self.reports)
                for path, text in files.items():
                    path.write_text(text)
                report = self.reports / 'paths.tsv'
                line = next(r for r in files[report].splitlines(True) if node + '\t' in r and '\thold\t' in r)
                for changed in ('', line.replace(bank.BUS, bank.REF, 1), line.replace('0.023', '-0.001')):
                    report.write_text(files[report].replace(line, changed))
                    with self.assertRaises(BuildError):
                        bank.review_reports(self.reports)

    def test_retimed_router_block_requires_the_matching_r4(self):
        router = 'reduce_nor_3~0_'
        block = router + 'BLOCK_INPUT_MUX_PASSTHROUGH_X83_Y43_N0_I52_dff'
        r4 = router + 'R4_X73_Y44_N0_I10_dff'
        files = {}
        for name in ('topology.tsv', 'paths.tsv'):
            path = self.reports / name
            fitted = []
            for line in path.read_text().splitlines(True):
                if router not in line:
                    fitted.append(line)
                elif router + 'R4_' in line:
                    fitted.extend(line.replace(router + 'R4_X76_Y40_N0_I13_dff', node)
                                  for node in (block, r4))
            files[path] = ''.join(fitted)
            path.write_text(files[path])
        bank.review_reports(self.reports)
        for node in (block, r4):
            with self.subTest(node=node):
                for replacement in ('', node.replace('N0', 'N1'), node + '~DUPLICATE', 'mixed'):
                    for path, text in files.items():
                        lines = text.splitlines(True)
                        if replacement == 'mixed':
                            text += ''.join(line.replace(node, router + 'R6_X69_Y45_N0_I7_dff')
                                            for line in lines if node in line)
                        elif replacement:
                            text = text.replace(node, replacement)
                        else:
                            text = ''.join(line for line in lines if node not in line)
                        path.write_text(text)
                    with self.assertRaises(BuildError):
                        bank.review_reports(self.reports)
                for path, text in files.items():
                    path.write_text(text)
                report = self.reports / 'paths.tsv'
                line = next(r for r in files[report].splitlines(True) if node + '\t' in r and '\thold\t' in r)
                for changed in ('', line.replace(bank.BUS, bank.REF, 1), line.replace('0.023', '-0.001')):
                    report.write_text(files[report].replace(line, changed))
                    with self.assertRaises(BuildError):
                        bank.review_reports(self.reports)

    def test_retimed_discard_requires_both_routes_and_block_input(self):
        discard = 'guest|backing|discard'
        copies = ('~DUPLICATE', '~C4_X91_Y14_N0_I2_dff', '~R4_X88_Y14_N0_I10_dff',
                  '~BLOCK_INPUT_MUX_PASSTHROUGH_X91_Y14_N0_I0_dff')
        files = {self.reports / name: (self.reports / name).read_text().splitlines(True)
                 for name in ('topology.tsv', 'paths.tsv')}

        def write(suffixes):
            for path, lines in files.items():
                path.write_text(''.join(line.replace(discard, discard + suffix)
                                        for line in lines for suffix in (suffixes if discard in line else ('',))))

        write(copies)
        bank.review_reports(self.reports)
        report = self.reports / 'paths.tsv'
        complete = report.read_text()
        for suffix in copies:
            with self.subTest(suffix=suffix):
                remaining = tuple(name for name in copies if name != suffix)
                for extra in ((), ('',), (suffix + '_q',), ('~C4_X89_Y11_N0_I10_dff',)):
                    write(remaining + extra)
                    with self.assertRaises(BuildError):
                        bank.review_reports(self.reports)
                write(copies)
                line = next(r for r in complete.splitlines(True) if discard + suffix + '\t' in r and '\thold\t' in r)
                for changed in ('', line.replace(bank.BUS, bank.REF, 1), line.replace('0.023', '-0.001')):
                    report.write_text(complete.replace(line, changed))
                    with self.assertRaises(BuildError):
                        bank.review_reports(self.reports)
        for extra in ('', '~.comb'):
            write(copies + (extra,))
            with self.assertRaises(BuildError):
                bank.review_reports(self.reports)

    def test_avalon_wait_rise_requires_the_reviewed_split(self):
        fixture(self.reports, retimed=True)
        bank.review_reports(self.reports)
        files = {self.reports / name: (self.reports / name).read_text()
                 for name in ('topology.tsv', 'paths.tsv')}
        node = 'wait_rise~R12_X84_Y39_N0_I0_dff'
        # Even if the two inventories agree, require the exact site and
        # register split. Neither a lookalike nor a missing FF is sufficient.
        for old, new in [(node, 'wait_rise'), (node, node.replace('R12', 'R6')),
                         (node, node.replace('X84', 'X85')), (node, node + '~DUPLICATE'),
                         (node, 'cmd_waitrequest'), ('wr_reg_waitrequest', 'cmd_waitrequest'),
                         ('wr_reg_writedata[1]', 'wr_reg_writedata[2]')]:
            for path, text in files.items():
                path.write_text(text.replace(old, new))
            with self.subTest(old=old, new=new), self.assertRaises(BuildError):
                bank.review_reports(self.reports)
        for path, text in files.items():
            path.write_text(text)
        report = self.reports / 'paths.tsv'
        line = next(r for r in files[report].splitlines(True) if node in r and '\tsetup\t' in r)
        for changed in ('', line * 2, line.replace('setup', 'recovery'),
                        line.replace(bank.BUS, bank.REF, 1), line.replace('0.023', '-0.001')):
            report.write_text(files[report].replace(line, changed))
            with self.subTest(line=changed), self.assertRaises(BuildError):
                bank.review_reports(self.reports)

    def test_avalon_enable_fanout_requires_the_whole_reviewed_mapping(self):
        path = self.reports / 'topology.tsv'
        data = bank.PORT_BRIDGE + 'wr_reg_writedata'
        rows = [line for line in path.read_text().splitlines()
                if not line.startswith(f'out\t{bank.PORT}[1]\t{data}')]
        def source(bit):
            return f'{data}[{bit}]~ENA_dff'
        rows.append(f'out\t{bank.PORT}[1]\t{data}[29]')
        for bit, (lanes, copies) in bank.PORT_ENABLE_GROUPS.items():
            rows.append(f'out\t{bank.PORT}[1]\t{source(bit)}')
            for n in bank.enable_consumers(bit, lanes, copies):
                rows.append(f'enable\t{source(bit)}\t{n}')
        original = '\n'.join(rows) + '\n'
        path.write_text(original)
        bank.topology(self.reports)
        for old, new in (('[29]', '[28]'), ('[6]~ENA_dff', '[7]~ENA_dff'),
                         ('cmd_writedata[23]~DUPLICATE', 'cmd_writedata[24]~DUPLICATE'),
                         ('X73_Y48', 'X74_Y48')):
            path.write_text(original.replace(old, new))
            with self.subTest(old=old), self.assertRaises(BuildError):
                bank.topology(self.reports)

    def test_split_enable_mapping_keeps_twenty_direct_reset_loads(self):
        path = self.reports / 'topology.tsv'
        data = bank.PORT_BRIDGE + 'wr_reg_writedata'
        rows = [line for line in path.read_text().splitlines()
                if not line.startswith(f'out\t{bank.PORT}[1]\t{data}')]
        direct = (0, 1, 2, 3, 4, 6, 9, 10, 12, 13, 14, 15, 17, 20, 21, 23, 24, 25, 28, 30)
        rows.extend(f'out\t{bank.PORT}[1]\t{data}[{bit}]' for bit in direct)
        for bit, (lanes, copies) in bank.PORT_SPLIT_ENABLE_GROUPS.items():
            src = f'{data}[{bit}]~ENA_dff'
            rows.append(f'out\t{bank.PORT}[1]\t{src}')
            rows.extend(f'enable\t{src}\t{n}' for n in bank.enable_consumers(bit, lanes, copies))
        original = '\n'.join(rows) + '\n'
        path.write_text(original)
        bank.topology(self.reports)
        for old, new in (('wr_reg_writedata[21]\n', 'wr_reg_writedata[22]\n'),
                         ('cmd_writedata[29]~DUPLICATE', 'cmd_writedata[30]~DUPLICATE'),
                         ('wr_reg_writedata[31]~.comb', 'wr_reg_writedata[30]~.comb')):
            path.write_text(original.replace(old, new))
            with self.subTest(old=old), self.assertRaises(BuildError):
                bank.topology(self.reports)

    def test_require_timed_representatives_and_correct_release_types(self):
        report = self.reports / 'paths.tsv'
        original = report.read_text()
        for node in ('sync_regs[1]~BLOCK_INPUT', 'i27~0_R12', 'reduce_nor_3~0_R6', 'reduce_nor_3~0_R12', 'lock_sync_inst|din_s1', bank.READY, 'loader|rom_bytes[29]'):
            with self.subTest(node=node):
                # All corners are present, but the check type is wrong.
                opposite = {'recovery': 'setup', 'removal': 'hold', 'setup': 'recovery', 'hold': 'removal'}
                lines = [line.split('\t') for line in original.splitlines()]
                for row in lines:
                    if row[1] == 'release' and node in row[4]:
                        row[2] = opposite[row[2]]
                report.write_text(''.join('\t'.join(row) + '\n' for row in lines))
                with self.assertRaisesRegex(BuildError, 'port reset type'):
                    bank.review_reports(self.reports)
        # Even a complete timing inventory cannot omit the write-data flag.
        for path in (report, self.reports / 'topology.tsv'):
            text = original if path == report else path.read_text()
            path.write_text(text.replace('loader|w_pending', 'loader|other'))
        with self.assertRaisesRegex(BuildError, 'synchronous reset consumer'):
            bank.review_reports(self.reports)

    def test_reject_unsafe_or_incomplete_fitted_paths(self):
        for name, old, new in [
            ('topology.tsv', 'held_sample', 'unrelated_audio'),
            ('topology.tsv', 'cmd_read', 'unrelated_master'),
            ('topology.tsv', 'router|i27~0_R12', 'router|i28~0_R12'),
            ('topology.tsv', 'router|reduce_nor_3~0_R4', 'router|reduce_nor_3~0_R5'),
            ('topology.tsv', 'router|reduce_nor_3~0_R12', 'router|reduce_nor_3~0_R11'),
            ('topology.tsv', 'sync_regs[1]~BLOCK_INPUT', 'sync_regs[0]~BLOCK_INPUT'),
            ('topology.tsv', 'sync_regs[1]~BLOCK_INPUT', 'sync_regs[1]~DUPLICATE_BLOCK_INPUT'),
            ('topology.tsv', 'X83_Y12_N0_I65_dff', 'X83_Y12_N0_I65_dff~DUPLICATE'),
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
                    bank.review_reports(self.reports)
                report.write_text(original)

    def test_require_every_corner_and_reject_duplicate_paths(self):
        report = self.reports / 'paths.tsv'
        lines = report.read_text().splitlines(True)
        for family in ('hard_ip', 'release', 'link', 'controller'):
            target = next(line for line in lines if family in line)
            for changed in ([row for row in lines if row != target], lines + [target]):
                report.write_text(''.join(changed))
                with self.assertRaises(BuildError):
                    bank.review_reports(self.reports)

    def test_source_has_no_unreviewed_consumers(self):
        with (self.reports / 'topology.tsv').open('a') as f:
            f.write(f'out\t{bank.META}\t{bank.SESSION}data\n')
        with self.assertRaises(BuildError):
            bank.review_reports(self.reports)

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

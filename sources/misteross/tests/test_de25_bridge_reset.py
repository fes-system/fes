"""The reviewed window-bridge FIFO reset synchronizers (RDC-50003).

Synthetic reports in the STA query's and the signoff report's formats; they
exercise the rules and never stand in for a fit.
"""
import json
from pathlib import Path
import tempfile
import unittest

from boards.de25nano.scanout import bridge_reset as br, output_reset, video_outputs
from scripts.fes_build_common import BuildError


def rdc(rows):
    head = ['Reset Clock Domain', 'Number of Reset Chains', 'Reset Chain Register Heads', 'Reset Sources', 'Waived']
    body = ''.join('; ' + ' ; '.join(r) + ' ;\n' for r in [head] + rows)
    return (f'; RDC-50003 - Multiple ; Medium ; {len(rows)} ; 0 ; tags ;\n'
            f'Status:\t\tFAIL\tSeverity:\tMedium\tNumber of violations: \t{len(rows)}\n'
            '+---\n; RDC-50003 - Multiple Asynchronous Reset Synchronizers ;\n+---\n' + body)


def row(expected, **change):
    clock, count, heads, sources = expected
    r = [clock, count, '   '.join(sorted(heads)), '   '.join(sorted(sources)), '']
    for index, value in change.items():
        r[int(index[1:])] = value
    return r


VIDEO = [output_reset.CLOCK, '2', '   '.join(sorted(output_reset.HEADS)), '   '.join(sorted(output_reset.SOURCES)), '']


class BridgeResetTests(unittest.TestCase):
    def test_the_output_reset_row_stays_reviewed_and_the_bridge_rows_are_set_aside_exactly(self):
        rows = [row(br.ROWS[0]), row(br.ROWS[1]), VIDEO]
        with self.assertRaises(BuildError):
            output_reset.findings(rdc(rows))  # without the bridge policy, three rows are refused
        self.assertEqual(output_reset.findings(rdc(rows), bridge=br.POLICY)['violations'], 1)
        changed = row(br.ROWS[0], c2='fes_top_reset_inst|sync_regs[0]   some|other|chain[3]')
        with self.assertRaises(BuildError):
            output_reset.findings(rdc([changed, row(br.ROWS[1]), VIDEO]), bridge=br.POLICY)
        for sources in (br.ROWS[0][3] - {br.HPS_RESET_SOURCE}, br.ROWS[0][3] | {'some|other|reset'}):
            with self.subTest(sources=sorted(sources)), self.assertRaises(BuildError):
                changed = row(br.ROWS[0], c3='   '.join(sorted(sources)))
                output_reset.findings(rdc([changed, row(br.ROWS[1]), VIDEO]), bridge=br.POLICY)
        with self.assertRaises(Exception):  # a waived bridge row is not this basis
            output_reset.findings(rdc([row(br.ROWS[0], c4='Yes'), row(br.ROWS[1]), VIDEO]), bridge=br.POLICY)
        with self.assertRaises(Exception):  # a fourth domain is reviewed by nobody
            output_reset.findings(rdc(rows + [['other_clock', '2', 'a[0]   b[0]', 'c', '']]), bridge=br.POLICY)

    def reports(self, directory, *, drop=None, slack='0.259', outside=False, source=None,
                machine_clock=None, mixed_machine_clock=False):
        directory = Path(directory)
        chains, loads, paths = [], [], []
        idx = 0
        for inst, base_clock in br.INSTANCES.items():
            clock = (machine_clock or br.MACHINE) if base_clock == br.MACHINE else base_clock
            if mixed_machine_clock and base_clock == br.MACHINE:
                clock = br.MACHINE if idx == 0 else br.MACHINE_REFCLK
                idx += 1
            fifo = inst.rsplit('|', 1)[0]
            for stage in br.STAGES:
                for s in sorted(br.SOURCE_RESETS if source is None else {source}):
                    chains.append('\t'.join((inst, inst + '|' + stage, s)))
            targets = [fifo + f'|wr_ptr[{i}]' for i in range(3)]
            if outside:
                targets.append('soc_inst|subsys_periph|fes_scanout|fes_scanout|window|elsewhere')
            loads += ['\t'.join((inst, t)) for t in targets]
            for model in sorted(video_outputs.MODELS):
                for kind in ('recovery', 'removal'):
                    for t in targets:
                        if (model, kind, t) != drop:
                            paths.append('\t'.join((model, kind, inst, t, slack, clock, clock)))
        for name, lines in (('chains.tsv', chains), ('loads.tsv', loads), ('paths.tsv', paths)):
            (directory / name).write_text('\n'.join(lines) + '\n')
        return directory

    def test_every_load_needs_recovery_and_removal_at_every_corner_inside_its_own_fifo(self):
        with tempfile.TemporaryDirectory() as t:
            result = br.review_reports(self.reports(t))
            self.assertEqual(result['path_count'], 4 * 3 * 4 * 2)
            self.assertEqual(result['source_resets'], sorted(br.SOURCE_RESETS))
        first = next(iter(br.INSTANCES)).rsplit('|', 1)[0] + '|wr_ptr[0]'
        for kwargs, message in ((dict(drop=('Fast fix4 0C Model', 'removal', first)), 'lacks recovery or removal'),
                                (dict(slack='-0.010'), 'nonpassing'),
                                (dict(outside=True), 'outside its own FIFO'),
                                (dict(source='some|other|reset'), 'source resets changed')):
            with self.subTest(**{k: str(v) for k, v in kwargs.items()}), tempfile.TemporaryDirectory() as t:
                with self.assertRaisesRegex(BuildError, message):
                    br.review_reports(self.reports(t, **kwargs))

    def test_accepts_machine_refclk_in_rdc_and_paths_while_requiring_consistency(self):
        rows = [row(br.ROWS[0]), row(br.ROWS[1], c0=br.MACHINE_REFCLK), VIDEO]
        self.assertEqual(output_reset.findings(rdc(rows), bridge=br.POLICY)['violations'], 1)
        bad_rows = [row(br.ROWS[0]), row(br.ROWS[1], c0='other|machine_clock'), VIDEO]
        with self.assertRaises(BuildError):
            output_reset.findings(rdc(bad_rows), bridge=br.POLICY)
        with tempfile.TemporaryDirectory() as t:
            result = br.review_reports(self.reports(t, machine_clock=br.MACHINE_REFCLK))
            self.assertEqual(result['path_count'], 4 * 3 * 4 * 2)
            mclocks = {info['clock'] for inst, info in result['instances'].items() if br.INSTANCES[inst] == br.MACHINE}
            self.assertEqual(mclocks, {br.MACHINE_REFCLK})
        for kwargs in (dict(machine_clock='other|machine_clock'), dict(mixed_machine_clock=True)):
            with tempfile.TemporaryDirectory() as t, self.assertRaisesRegex(BuildError, 'changed/duplicate reset timing path'):
                br.review_reports(self.reports(t, **kwargs))

    def test_ds_profile_is_exclusive_to_the_single_clock_capture_window(self):
        parameters = dict(core_id='fes.nds', model='nds', guest_memory='fpga-lpddr4-b',
                          window_purpose='raw-video-and-pcm', window_bridge_clock_hz=100000000,
                          machine_clock_hz=100000000, window_contract='fes.fabric.de25-hps-window 1.0',
                          loader_interface='fes.fabric.de25-nds-loader 1.0',
                          f2sdram_master_profile='scanout+window', f2sdram_data_width=128,
                          window_bridge_reset_review_policy=br.NDS_POLICY)
        with tempfile.TemporaryDirectory() as t:
            def select(profile):
                (Path(t) / 'build-inputs.json').write_text(json.dumps({'parameters': profile}))
                return br.selected(Path(t) / 'board')
            self.assertEqual(select(parameters), br.NDS_POLICY)
            for key in parameters:
                with self.subTest(field=key), self.assertRaises(BuildError):
                    select({k: v for k, v in parameters.items() if k != key})
            with self.assertRaises(BuildError):
                select(dict(parameters, core_id='fes.pc386'))
            with self.assertRaises(BuildError):
                select(dict(parameters, window_bridge_reset_review_policy=br.POLICY, guest_memory='hps-window'))

    def test_ds_reference_port_and_fifo_reset_domains_are_exact(self):
        peripheral, reference = map(row, br.NDS_ROWS)
        rows = [reference, VIDEO, peripheral]
        result = output_reset.findings(rdc(rows), bridge=br.NDS_POLICY)
        self.assertEqual(result['clock'], output_reset.CLOCK)
        for i in range(len(rows)):
            for column, value in enumerate(('unknown', '5', 'unknown', 'unknown', 'Yes')):
                changed = [list(r) for r in rows]
                changed[i][column] = value
                with self.subTest(row=i, column=column), self.assertRaises(BuildError):
                    output_reset.findings(rdc(changed), bridge=br.NDS_POLICY)
        for changed in (rows + [reference], rows[:2], [VIDEO, peripheral],
                        [*map(row, br.ROWS), VIDEO], [VIDEO, reference, row(br.ROWS[0])]):
            with self.assertRaises(BuildError):
                output_reset.findings(rdc(changed), bridge=br.NDS_POLICY)
        with self.assertRaises(BuildError):
            output_reset.findings(rdc(rows), bridge=br.POLICY)

    def test_ds_fifos_need_single_clock_single_reset_and_every_corner(self):
        expected = dict(machine_clock=br.PERIPHERAL, source=next(iter(br.NDS_RESETS)))
        with tempfile.TemporaryDirectory() as t:
            paths = self.reports(t, **expected)
            result = br.review_reports(paths, br.NDS_POLICY)
            self.assertEqual(result['path_count'], 4 * 3 * 4 * 2)
            self.assertEqual(result['source_resets'], sorted(br.NDS_RESETS))
            self.assertEqual({i['clock'] for i in result['instances'].values()}, {br.PERIPHERAL})
            with self.assertRaises(BuildError):
                br.review_reports(paths)
            file = Path(t) / 'paths.tsv'
            lines = file.read_text().splitlines(keepends=True)
            file.write_text(''.join(lines[1:]))
            with self.assertRaisesRegex(BuildError, 'lacks recovery or removal'):
                br.review_reports(paths, br.NDS_POLICY)
        for changes in (dict(machine_clock=br.MACHINE), dict(machine_clock=br.MACHINE_REFCLK),
                        dict(source=None), dict(source='elsewhere'), dict(slack='-0.001'), dict(outside=True)):
            with self.subTest(changes=changes), tempfile.TemporaryDirectory() as t, self.assertRaises(BuildError):
                br.review_reports(self.reports(t, **dict(expected, **changes)), br.NDS_POLICY)

    def test_the_basis_cites_where_the_synchronizers_are_fixed(self):
        doc = br.__doc__
        self.assertIn('lines 238-255', doc)
        self.assertIn('outside the', doc)
        self.assertEqual(len(br.INSTANCES), 4)
        self.assertEqual({c for c in br.INSTANCES.values()}, {br.MACHINE, br.PERIPHERAL})


if __name__ == '__main__':
    unittest.main()

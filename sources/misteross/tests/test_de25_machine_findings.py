"""The DE25 signoff findings gate: per-rule coverage and the shared row checks.

The DRC text below is synthetic, in the signoff report's table format; it
exercises the matching rules and never stands in for a fitted report. Each
machine's own table is tested beside that machine, with these helpers.
"""
import hashlib
from pathlib import Path
import unittest

from boards.de25nano.producers import build_menu_package as common
from boards.de25nano.scanout import machine_findings as mf
from scripts import core_family

S = 'soc_inst|subsys_periph|fes_scanout|fes_scanout|system|'
MACHINE, PIXEL = mf.MACHINE, mf.PIXEL
ROOT = Path(__file__).resolve().parents[1]


def report(rules, *, severity='High'):
    """rules: {rule: (header, rows)}; the summary counts each rule's rows."""
    summary = ''.join(f'; {rule} - Title ; {severity} ; {len(rows)} ; 0 ; tags ;\n'
                      for rule, (_, rows) in rules.items())
    detail = ''
    for rule, (header, rows) in rules.items():
        detail += (f'Status:\t\tFAIL\tSeverity:\t{severity}\tNumber of violations: \t{len(rows)}\n'
                   f'+---\n; {rule} - Title ;\n+---\n; ' + ' ; '.join(header) + ' ;\n+---\n' +
                   ''.join('; ' + ' ; '.join(row) + ' ;\n' for row in rows))
    return summary + detail


CDC = ['From', 'To', 'From Clock', 'To Clock', 'Reason', 'Waived']


def cdc(source, sink, launch=MACHINE, latch=PIXEL):
    return [S + source, S + sink, launch, latch, 'Asynchronous transfer', '']


class PerRuleCoverageTests(unittest.TestCase):
    def test_several_entries_for_one_rule_cannot_hide_another_rule(self):
        rows = [('CDC-50001', 'High', '90', '0'), ('CDC-50002', 'High', '3', '0'), ('PAS-00001', 'Low', '0', '0')]
        # The old count (failed - entries) would read 2 - 2 = 0 here.
        two_for_one = [{'id': 'CDC-50001'}, {'id': 'CDC-50001'}]
        with self.assertRaisesRegex(common.BuildError, 'one distinct failed rule'):
            common.unreviewed_rules(two_for_one, rows)
        self.assertEqual(common.unreviewed_rules([{'id': 'CDC-50001'}], rows), 1)
        self.assertEqual(common.unreviewed_rules([{'id': 'CDC-50001'}, {'id': 'CDC-50002'}], rows), 0)
        with self.assertRaisesRegex(common.BuildError, 'one distinct failed rule'):
            common.unreviewed_rules([{'id': 'PAS-00001'}], rows)  # a rule that passed


def check_min_scanout_frame_status(test, core, sdc_name):
    """A min-scanout board's table reviews 0 or 1 rows of each frame-status flag (#548)."""
    prefix = 'soc_inst|subsys_periph|fes_scanout|fes_scanout|display|memory|'
    sys_clock = 'pll_inst|iopll_0_outclk0'
    underflow = [prefix + 'frame_underflow_pix', prefix + 'frame_underflow_cap',
                 PIXEL, sys_clock, 'Asynchronous transfer', '']
    started = [prefix + 'frame_started_ok_pix', prefix + 'frame_started_ok_cap',
               PIXEL, sys_clock, 'Asynchronous transfer', '']
    shell = mf.table_module(mf.PORT_SHELL_TABLE, 'signoff_shell_frame_status_all')
    rejected = {
        'frame_complete_ok, not part of this review': [
            prefix + 'frame_complete_ok_pix', prefix + 'frame_complete_ok_cap',
            PIXEL, sys_clock, 'Asynchronous transfer', ''],
        'the underflow flag without the display|memory hierarchy': [
            prefix.replace('display|memory|', '') + 'frame_underflow_pix',
            prefix.replace('display|memory|', '') + 'frame_underflow_cap',
            PIXEL, sys_clock, 'Asynchronous transfer', ''],
        'clocks reversed': [
            prefix + 'frame_underflow_pix', prefix + 'frame_underflow_cap',
            sys_clock, PIXEL, 'Asynchronous transfer', ''],
        'a fitter duplicate, outside the named registers': [
            prefix + 'frame_underflow_pix~DUPLICATE', prefix + 'frame_underflow_cap',
            PIXEL, sys_clock, 'Asynchronous transfer', ''],
    }
    table = mf.bases(core)
    by_name = {basis['name']: basis for basis in table.BASES}
    for name in ('min-scanout-frame-started-ok', 'min-scanout-frame-underflow'):
        basis = by_name[name]
        test.assertEqual(
            (basis['rule'], basis['count'], basis['minimum'], basis['sdc']),
            ('CDC-50001', 1, 0, table.MIN_SCANOUT_SDC),
            (core, name),
        )
        test.assertEqual(basis['qualifier'], shell.MIN_SCANOUT_FRAME_STATUS, (core, name))
    sdc = (ROOT / 'boards/de25nano' / sdc_name).read_text()
    for rows in ([underflow], [started], [underflow, started]):
        [entry] = mf.review(report({'CDC-50001': (CDC, rows)}), sdc, table.BASES)
        groups = {group['name']: group['rows'] for group in entry['groups']}
        test.assertEqual(groups['min-scanout-frame-underflow'], int(underflow in rows), core)
        test.assertEqual(groups['min-scanout-frame-started-ok'], int(started in rows), core)
        if 'window-base' in groups:
            test.assertEqual(groups['window-base'], 0, core)
    # Zero-violation PASS produces no CDC-50001 entry.
    test.assertEqual(mf.review(report({}), sdc, table.BASES), [])
    for label, row in rejected.items():
        with test.subTest(core=core, label=label), test.assertRaisesRegex(mf.BuildError, 'matches 0 bases'):
            mf.review(report({'CDC-50001': (CDC, [underflow, started, row])}), sdc, table.BASES)
    with test.subTest(core=core, label='duplicate underflow row'), test.assertRaisesRegex(
            mf.BuildError, 'min-scanout-frame-underflow covers 2 rows'):
        mf.review(report({'CDC-50001': (CDC, [underflow, underflow])}), sdc, table.BASES)


class MachineFindingsTests(unittest.TestCase):
    def test_a_min_scanout_board_admits_the_scanout_frame_underflow_row(self):
        """An fes_de25_min_scanout board reviews frame-status flags for 0 or 1 rows each.

        Quartus Pro 26.3 reports either, both, or neither of frame_started_ok and
        frame_underflow in CDC-50001 depending on fit/seed (#548, matching pc386 #504
        and mister_shell). clocks_min.sdc bounds both unconditionally.
        """
        check_min_scanout_frame_status(self, 'fes.ramtest', 'ramtest/managed/ramtest-clocks.sdc')

    def test_all_signoff_tables_pin_current_sources(self):
        families = [table['signoff_bases'] for table in core_family.de25_cores(ROOT.parents[1]).values()
                    if table['signoff_bases']]
        for table_path in dict.fromkeys((*mf.TABLES.values(), *families, mf.PORT_SHELL_TABLE)):
            module = mf.table_module(table_path, 'signoff_pin_check_' + Path(table_path).parent.name)
            for rel, expected in module.SOURCES.items():
                self.assertEqual(hashlib.sha256((ROOT / rel).read_bytes()).hexdigest(), expected,
                                 f'{table_path}: {rel}')


if __name__ == '__main__':
    unittest.main()

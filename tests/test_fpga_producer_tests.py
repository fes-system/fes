"""Per-core misteross producer suites follow the planner's selection."""
import json
import tempfile
import unittest
from pathlib import Path

from scripts import fpga_producer_tests as runner
from scripts.affected import CORES, plan, producer_tests

ZX81 = 'sources/misteross/cores/fes-zx81/rtl/fes_zx81_top.v'
COLECO = 'sources/misteross/cores/fes-coleco/rtl/coleco_top.v'
SHARED = 'sources/misteross/cores/fes-common/rtl/fes_audio_i2s.v'


class PlannerTests(unittest.TestCase):
    def test_core_owned_changes_select_their_consumers(self):
        self.assertEqual(producer_tests([ZX81]), {'families': ['zx81'], 'modules': []})
        # Coleco's directory is also compiled by SG-1000 and SMS.
        self.assertEqual(producer_tests([COLECO])['families'], ['coleco', 'sg1000', 'sms'])
        self.assertEqual(plan([ZX81])['producer_tests'], {'families': ['zx81'], 'modules': []})

    def test_edited_test_modules_run_themselves(self):
        selection = producer_tests([ZX81, 'sources/misteross/tests/test_pcxt_bios.py'])
        self.assertEqual(selection, {'families': ['zx81'], 'modules': ['test_pcxt_bios']})

    def test_shared_unknown_and_nightly_inputs_run_everything(self):
        for paths in ([SHARED], [ZX81, SHARED], ['sources/misteross/scripts/core_package.py'],
                      ['sources/misteross/tests/producer_fixture.py'], ['config/core-recipes.toml'],
                      ['<new-branch>']):
            with self.subTest(paths=paths):
                self.assertEqual(plan(paths)['producer_tests'], 'all')

    def test_no_fpga_lane_plans_no_producer_suites(self):
        self.assertIsNone(plan(['sources/FogCast/internal/httpapi/server.go'])['producer_tests'])
        self.assertEqual(producer_tests(['docs/development.md']), {'families': [], 'modules': []})


class RunnerTests(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name)
        (self.root / 'tests').mkdir()
        (self.root / 'scripts').mkdir()
        (self.root / 'scripts' / 'build_thing.py').write_text("CORE = 'cores/fes-c64/rtl'\n")
        files = {
            'test_zx81_openrom': '',
            'test_pll_dsp': '',
            'test_menu_reads_zx81': "BOARD = ROOT / 'boards/de25nano/zx81'\n",
            'test_apple2_imports_c64': 'from scripts import build_thing\n',
            'test_machines_by_path': "BOARD = 'boards/de25nano/pcxt'\n",
            'test_kf8259_priority': '',
        }
        for name, text in files.items():
            (self.root / 'tests' / (name + '.py')).write_text(text)

    def chosen(self, selection):
        return sorted(runner.plan(selection, self.root)[0])

    def test_shared_and_selected_family_suites_run(self):
        shared = ['test_machines_by_path', 'test_pll_dsp']
        self.assertEqual(self.chosen({'families': ['zx81'], 'modules': []}),
                         sorted(shared + ['test_menu_reads_zx81', 'test_zx81_openrom']))
        self.assertEqual(self.chosen({'families': ['c64'], 'modules': []}),
                         sorted(['test_apple2_imports_c64'] + shared))
        self.assertEqual(self.chosen({'families': ['pc386'], 'modules': []}),
                         sorted(['test_kf8259_priority'] + shared))
        self.assertEqual(self.chosen({'families': [], 'modules': ['test_zx81_openrom']}),
                         sorted(shared + ['test_zx81_openrom']))
        self.assertEqual(len(self.chosen('all')), 6)

    def test_suites_not_named_for_a_core_stay_shared(self):
        # Markers in an unnamed multi-machine suite never make it core-specific.
        self.assertEqual(runner.module_families(self.root / 'tests' / 'test_machines_by_path.py'), set())
        for module in ('test_build_de25_machine_package', 'test_de25nano_machines'):
            with self.subTest(module=module):
                self.assertEqual(runner.module_families(runner.MISTEROSS / 'tests' / (module + '.py')), set())

    def test_selection_is_validated(self):
        self.assertEqual(runner.parse_selection('"all"'), 'all')
        for text in ('"some"', '{}', '{"families": ["nope"], "modules": []}', '[]'):
            with self.subTest(text=text), self.assertRaises((ValueError, TypeError)):
                runner.parse_selection(text)

    def test_every_family_token_names_a_known_core(self):
        named = {family for families in runner.NAME_TOKENS.values() for family in families}
        markers = {family for families in runner.DIRECTORY_MARKERS.values() for family in families}
        self.assertLessEqual(named | markers, set(CORES))

    def test_real_suite_partitions_with_shared_suites_kept(self):
        everything, none = runner.plan('all')
        self.assertEqual(none, [])
        chosen, omitted = runner.plan({'families': ['zx81'], 'modules': []})
        self.assertEqual(sorted(chosen + omitted), everything)
        self.assertIn('test_zx81_openrom', chosen)
        self.assertIn('test_pc386_seal_evidence', omitted)
        self.assertIn('test_pll_dsp', chosen)


if __name__ == '__main__':
    unittest.main()

from pathlib import Path
import sys
import unittest

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT))
sys.path.insert(0, str(ROOT / 'scripts'))

from scripts.ci_simulations import TARGETS
from scripts.nightly_simulations import PAGE_SIZE, family_results, fetch_jobs
from unittest import mock
import io
import json
import nightly_qualification as nightly
import recipes


def jobs(conclusion='success', **overrides):
    rows = [dict(name=f'regression / fpga-simulation ({family}, {target})', conclusion=conclusion)
            for family, targets in TARGETS.items() for target in targets]
    for row in rows:
        row['conclusion'] = overrides.get(row['name'], row['conclusion'])
    return rows


class FamilyResultsTest(unittest.TestCase):
    def test_every_family_passes_only_when_all_its_targets_pass(self):
        self.assertEqual(set(family_results(jobs()).values()), {'success'})
        failed = f'regression / fpga-simulation (pc386, {TARGETS["pc386"][1]})'
        results = family_results(jobs(**{failed: 'failure'}))
        self.assertEqual(results['pc386'], 'failure')
        self.assertEqual({k for k, v in results.items() if v != 'success'}, {'pc386'})

    def test_missing_target_or_rerun_failure_fails_closed(self):
        rows = [row for row in jobs() if '(zx81,' not in row['name']]
        self.assertEqual(family_results(rows)['zx81'], 'failure')
        rows = jobs() + [dict(name='regression / fpga-simulation (menu, sim-fes-menu)', conclusion='failure')]
        self.assertEqual(family_results(rows)['menu'], 'failure')
        self.assertEqual(family_results([])['pong'], 'failure')


class CellFamiliesTest(unittest.TestCase):
    def test_fetch_jobs_pages_until_a_short_page(self):
        pages = [[{'name': str(n)} for n in range(PAGE_SIZE)], [{'name': 'last'}]]
        urls = []

        def urlopen(request, timeout):
            urls.append(request.full_url)
            return io.BytesIO(json.dumps({'jobs': pages[len(urls) - 1]}).encode())

        with mock.patch('urllib.request.urlopen', urlopen):
            result = fetch_jobs('https://api', 'o/r', '7', '3', 't')
        self.assertEqual(len(result), PAGE_SIZE + 1)
        self.assertEqual(urls, [f'https://api/repos/o/r/actions/runs/7/attempts/3/jobs?per_page={PAGE_SIZE}&page={n}'
                                for n in (1, 2)])

    def test_every_registered_cell_names_known_families(self):
        for board in recipes.BOARDS:
            for core, recipe in recipes.load_recipes(board=board).items():
                with self.subTest(board=board, core=core):
                    self.assertTrue(core in nightly.SIMULATION_FAMILIES or
                                    (board, core) in nightly.BOARD_SIMULATION_FAMILIES)
                    families = nightly.simulation_families(recipe, TARGETS)
                    self.assertTrue(families)
                    self.assertLessEqual(set(families), set(TARGETS))

    def test_unlisted_core_needs_every_family(self):
        recipe = recipes.recipe_for('fes.menu')
        unknown = type('Recipe', (), dict(board=recipe.board, core_id='fes.unknown'))()
        self.assertEqual(set(nightly.simulation_families(unknown, TARGETS)), set(TARGETS))


if __name__ == '__main__':
    unittest.main()

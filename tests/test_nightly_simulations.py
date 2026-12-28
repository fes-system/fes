from pathlib import Path
import sys
import unittest

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT))
sys.path.insert(0, str(ROOT / 'scripts'))

from scripts.ci_simulations import TARGETS
from scripts.long_simulations import LONG_SIMULATIONS, LongSimulation
from scripts.nightly_simulations import (PAGE_SIZES, RETRY_DELAYS, family_results, fetch_jobs, fetch_long_runs,
                                         long_results, merge_runs)
from unittest import mock
import io
import json
import urllib.error
import nightly_qualification as nightly
import recipes


def jobs(conclusion='success', **overrides):
    rows = [dict(name=f'regression / fpga-simulation ({family}, {target})', conclusion=conclusion)
            for family, targets in TARGETS.items() for target in targets]
    for row in rows:
        row['conclusion'] = overrides.get(row['name'], row['conclusion'])
    return rows


class LongResultsTest(unittest.TestCase):
    """The newest main run that simulated these inputs decides."""

    def results(self, *runs, changed=()):
        table = {str(n): run for n, run in enumerate(runs)}
        def jobs_of(run):
            return [dict(name=f'long-simulation ({name}, {target})', conclusion=conclusion)
                    for name, conclusion in table[run['head_sha']].items() for target in LONG_SIMULATIONS[name].targets]
        return long_results([dict(head_sha=sha) for sha in table], jobs_of,
                            lambda name, sha: (name, sha) not in changed)

    def test_the_newest_run_decides(self):
        self.assertEqual(self.results({'pcxt-com': 'success'}, {'pcxt-com': 'failure'}), {'pcxt-com': 'success'})
        self.assertEqual(self.results({'pcxt-com': 'failure'}, {'pcxt-com': 'success'}), {'pcxt-com': 'failure'})
        # A run that planned other simulations says nothing about this one.
        self.assertEqual(self.results({}, {'pcxt-com': 'success'}), {'pcxt-com': 'success'})

    def test_other_inputs_missing_and_unfinished_runs_do_not_pass(self):
        self.assertEqual(self.results(), dict.fromkeys(LONG_SIMULATIONS, 'failure'))
        self.assertEqual(self.results({'pcxt-com': 'success'}, changed={('pcxt-com', '0')}), {'pcxt-com': 'failure'})
        self.assertEqual(self.results(dict.fromkeys(LONG_SIMULATIONS)), dict.fromkeys(LONG_SIMULATIONS, 'failure'))

    def test_every_target_of_a_simulation_must_pass(self):
        table = {'pair': LongSimulation(('sim-a', 'sim-b'), ())}
        rows = [dict(name='long-simulation (pair, sim-a)', conclusion='success')]
        with mock.patch.dict(LONG_SIMULATIONS, table, clear=True):
            self.assertEqual(long_results([dict(head_sha='0')], lambda run: rows, lambda *_: True)['pair'], 'failure')
            rows.append(dict(name='long-simulation (pair, sim-b)', conclusion='success'))
            self.assertEqual(long_results([dict(head_sha='0')], lambda run: rows, lambda *_: True)['pair'], 'success')

    def test_a_long_simulation_holds_back_only_its_own_cores(self):
        for name, cores in (('pcxt-com', {'fes.pcxt-dos'}),):
            receipt = dict(families=dict(family_results(jobs()), **dict.fromkeys(LONG_SIMULATIONS, 'success')))
            receipt['families'][name] = 'failure'
            self.assertEqual({core for board in recipes.BOARDS
                              for core, recipe in recipes.load_recipes(board=board).items()
                              if nightly.simulation_blocker(receipt, recipe)}, cores)

    def test_runs_are_read_page_by_page_until_a_short_one(self):
        pages = [[dict(id=n) for n in range(50)], [dict(id=50)]]
        with mock.patch('urllib.request.urlopen', side_effect=lambda *a, **k: io.BytesIO(
                json.dumps(dict(workflow_runs=pages.pop(0))).encode())):
            self.assertEqual([run['id'] for run in fetch_long_runs('https://api.example', 't')], list(range(51)))


class FamilyResultsTest(unittest.TestCase):
    def test_every_family_passes_only_when_all_its_targets_pass(self):
        self.assertEqual(set(family_results(jobs()).values()), {'success'})
        failed = f'regression / fpga-simulation (pc386, {TARGETS["pc386"][1]})'
        results = family_results(jobs(**{failed: 'failure'}))
        self.assertEqual(results['pc386'], 'failure')
        self.assertEqual({k for k, v in results.items() if v != 'success'}, {'pc386'})

    def test_github_keeps_every_job_name_whole(self):
        # GitHub cuts a job name after 100 characters; a cut name matches no target, so it reads as a failure.
        for family, targets in TARGETS.items():
            for target in targets:
                self.assertLessEqual(len(f'regression / fpga-simulation ({family}, {target})'), 100, target)

    def test_a_failed_reference_computer_proof_holds_back_no_core(self):
        proof = 'regression / fpga-simulation (de25-combined, sim-fes-de25-combined-full)'
        receipt = dict(families=dict(family_results(jobs(**{proof: 'failure'})),
                                     **dict.fromkeys(LONG_SIMULATIONS, 'success')))
        held = {(board, core) for board in recipes.BOARDS
                for core, recipe in recipes.load_recipes(board=board).items()
                if nightly.simulation_blocker(receipt, recipe)}
        self.assertEqual(held, set())

    def test_distribution_reads_fpga_simulations_from_fes_nightly_only(self):
        # The distribution's own run plans native sims; fes's nightly ran the fes ones.
        native = [dict(family='demo', repo='https://github.com/fes-system/fes-demo', commit='c' * 40,
                       simulation='demo', target='sim-fes-demo')]
        own = [dict(name='native-simulation (demo, sim-fes-demo)', conclusion='success'),
               dict(name=f'fpga-simulation (pc386, {TARGETS["pc386"][0]})', conclusion='failure')]
        merged = merge_runs(own, jobs() + [dict(name='native-simulation (demo, sim-fes-demo)', conclusion='failure')])
        results = family_results(merged, native)
        self.assertEqual(set(results.values()), {'success'})
        self.assertEqual(family_results(merge_runs(own, []), native)['pc386'], 'failure')

    def test_pinned_family_simulations_are_reported_from_their_planned_jobs(self):
        native = [dict(family='demo', repo='https://github.com/fes-system/fes-demo', commit='c' * 40,
                       simulation='demo', target=target) for target in ('sim-fes-demo', 'sim-fes-demo-2')]
        name = 'native-simulation (demo, {})'
        rows = jobs() + [dict(name=name.format(t), conclusion='success') for t in ('sim-fes-demo', 'sim-fes-demo-2')]
        self.assertEqual(family_results(rows, native)['demo'], 'success')
        self.assertEqual(family_results(rows[:-1], native)['demo'], 'failure')  # missing target fails closed
        rows.append(dict(name=name.format('sim-fes-demo'), conclusion='failure'))
        self.assertEqual(family_results(rows, native)['demo'], 'failure')
        self.assertNotIn('demo', family_results(rows))
        with self.assertRaisesRegex(ValueError, 'also declared by fes'):
            family_results(rows, [dict(native[0], simulation='pong')])

    def test_missing_target_or_rerun_failure_fails_closed(self):
        rows = [row for row in jobs() if '(pong,' not in row['name']]
        self.assertEqual(family_results(rows)['pong'], 'failure')
        rows = jobs() + [dict(name='regression / fpga-simulation (menu, sim-fes-menu)', conclusion='failure')]
        self.assertEqual(family_results(rows)['menu'], 'failure')
        self.assertEqual(family_results([])['pong'], 'failure')


class CellFamiliesTest(unittest.TestCase):
    def test_fetch_jobs_pages_until_a_short_page(self):
        size = PAGE_SIZES[0]
        pages = [[{'name': str(n)} for n in range(size)], [{'name': 'last'}]]
        urls = []

        def urlopen(request, timeout):
            urls.append(request.full_url)
            return io.BytesIO(json.dumps({'jobs': pages[len(urls) - 1]}).encode())

        with mock.patch('urllib.request.urlopen', urlopen):
            result = fetch_jobs('https://api', 'o/r', '7', '3', 't')
        self.assertEqual(len(result), size + 1)
        self.assertEqual(urls, [f'https://api/repos/o/r/actions/runs/7/attempts/3/jobs?per_page={size}&page={n}'
                                for n in (1, 2)])

    def test_server_error_steps_down_the_page_size_at_the_same_offset(self):
        # 120 jobs; the first full page is read, then the larger sizes 502.
        all_jobs = [{'name': str(n)} for n in range(2 * PAGE_SIZES[0] + 20)]
        urls, sleeps = [], []

        def urlopen(request, timeout):
            urls.append(request.full_url)
            query = dict(part.split('=') for part in request.full_url.split('?')[1].split('&'))
            size, page = int(query['per_page']), int(query['page'])
            if page > 1 and size > PAGE_SIZES[-1]:
                raise urllib.error.HTTPError(request.full_url, 502, 'Bad Gateway', {}, None)
            return io.BytesIO(json.dumps({'jobs': all_jobs[(page - 1) * size:page * size]}).encode())

        with mock.patch('urllib.request.urlopen', urlopen):
            result = fetch_jobs('https://api', 'o/r', '7', '2', 't', sleep=sleeps.append)
        self.assertEqual(result, all_jobs)
        self.assertEqual(sleeps, [])
        small = PAGE_SIZES[-1]
        self.assertIn(f'per_page={small}&page={PAGE_SIZES[0] // small + 1}', urls[3])

    def test_fetch_jobs_retries_server_errors_and_dropped_connections(self):
        failures = [urllib.error.HTTPError('u', 502, 'Bad Gateway', {}, None) for _ in PAGE_SIZES]
        failures += [urllib.error.URLError('reset'), TimeoutError()]
        calls, sleeps = [], []

        def urlopen(request, timeout):
            calls.append(request.full_url)
            if failures:
                raise failures.pop(0)
            return io.BytesIO(json.dumps({'jobs': [{'name': 'only'}]}).encode())

        with mock.patch('urllib.request.urlopen', urlopen):
            result = fetch_jobs('https://api', 'o/r', '7', '1', 't', sleep=sleeps.append)
        self.assertEqual(result, [{'name': 'only'}])
        self.assertEqual(len(calls), len(PAGE_SIZES) + 3)
        self.assertEqual(sleeps, list(RETRY_DELAYS[:3]))

    def test_fetch_jobs_gives_up_after_the_last_retry_and_never_retries_client_errors(self):
        def always(code):
            def urlopen(request, timeout):
                raise urllib.error.HTTPError('u', code, 'error', {}, None)
            return urlopen

        sleeps = []
        with mock.patch('urllib.request.urlopen', always(502)), self.assertRaises(urllib.error.HTTPError):
            fetch_jobs('https://api', 'o/r', '7', '1', 't', sleep=sleeps.append)
        self.assertEqual(sleeps, list(RETRY_DELAYS))
        sleeps.clear()
        with mock.patch('urllib.request.urlopen', always(404)), self.assertRaises(urllib.error.HTTPError):
            fetch_jobs('https://api', 'o/r', '7', '1', 't', sleep=sleeps.append)
        self.assertEqual(sleeps, [])

    def test_each_page_size_divides_the_one_before_it(self):
        for larger, smaller in zip(PAGE_SIZES, PAGE_SIZES[1:]):
            self.assertEqual(larger % smaller, 0)

    def test_every_registered_cell_names_known_families(self):
        for board in recipes.BOARDS:
            for core, recipe in recipes.load_recipes(board=board).items():
                with self.subTest(board=board, core=core):
                    if recipe.producer_module == nightly.PORT_PRODUCER:
                        self.assertEqual(nightly.simulation_families(recipe, TARGETS), ())
                        continue
                    self.assertTrue(core in nightly.SIMULATION_FAMILIES or
                                    (board, core) in nightly.BOARD_SIMULATION_FAMILIES)
                    families = nightly.simulation_families(recipe, TARGETS)
                    self.assertTrue(families)
                    self.assertLessEqual(set(families), {*TARGETS, *LONG_SIMULATIONS})

    def test_unlisted_core_needs_every_family(self):
        recipe = recipes.recipe_for('fes.menu')
        unknown = type('Recipe', (), dict(board=recipe.board, core_id='fes.unknown'))()
        self.assertEqual(set(nightly.simulation_families(unknown, TARGETS)), set(TARGETS))


if __name__ == '__main__':
    unittest.main()

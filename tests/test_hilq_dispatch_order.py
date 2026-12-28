"""DE10 jobs start while a DE25 job only waits for a kit."""
import json
import os
from pathlib import Path
import sys
import tempfile
import types
import unittest
from unittest import mock

sys.path.insert(0, str(Path(__file__).resolve().parent))
from test_hilq_joined_kits import load_hilq  # noqa: E402

STAMP = '20261228-200856'
WAITING = f'hilq-run-POOL-1587-1a4bbb08-{STAMP}.service'


class DispatchOrderTests(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.home = Path(self.tmp.name)
        self.hilq, _ = load_hilq(self.tmp.name)

    def run_dir(self, name, claimed=False):
        path = self.home / 'runs' / name
        path.mkdir(parents=True)
        if claimed:
            (path / 'pool-watch-started').touch()
        return path

    def test_idle_queue_offers_the_de25_pool_first(self):
        self.assertEqual(self.hilq.dispatch_order([]), ('D25', 'A', 'B'))

    def test_waiting_de25_job_leaves_the_de10_kits(self):
        run = self.run_dir(f'1587-1a4bbb08-POOL-{STAMP}')
        self.assertEqual(self.hilq.dispatch_order([WAITING]), ('A', 'B'))
        (run / 'pool-watch-started').touch()
        self.assertEqual(self.hilq.dispatch_order([WAITING]), ())

    def test_job_waiting_for_one_named_de25_kit_counts_too(self):
        self.run_dir(f'7-0123abcd-CBL-{STAMP}')
        self.assertEqual(self.hilq.dispatch_order([f'hilq-run-CBL-7-0123abcd-{STAMP}.service']), ('A', 'B'))

    def test_a_run_on_any_kit_blocks_the_next_one(self):
        self.run_dir(f'1587-1a4bbb08-POOL-{STAMP}')
        for kit in 'AB':
            # A DE10 run never gets the pool's marker.
            self.run_dir(f'1588-289c622f-{kit}-{STAMP}')
            unit = f'hilq-run-{kit}-1588-289c622f-{STAMP}.service'
            self.assertEqual(self.hilq.dispatch_order([unit]), ())
            self.assertEqual(self.hilq.dispatch_order([WAITING, unit]), ())

    def test_unknown_unit_or_missing_run_folder_blocks(self):
        self.assertEqual(self.hilq.dispatch_order([WAITING]), ())
        self.assertEqual(self.hilq.dispatch_order(['hilq-run-org-abc.service']), ())


class TickTests(unittest.TestCase):
    """A whole tick: 1587 waits for a DE25 kit, 1592 is the next DE25 job and 1588 needs a DE10."""

    def tick(self, claimed):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        home = Path(tmp.name)
        hilq, _ = load_hilq(tmp.name)
        for name in ('tmp', 'lander-poller'):
            (home / name).mkdir()
        (home / 'current.json').write_text(json.dumps({'built_image_release': '/q/wt/x'}))
        run = home / f'runs/1587-1a4bbb08-POOL-{STAMP}'
        run.mkdir(parents=True)
        if claimed:
            (run / 'pool-watch-started').touch()
        heads = {1587: '1a4bbb08' + '0' * 32, 1588: '289c622f' + '0' * 32, 1592: '0123abcd' + '0' * 32}
        entries = {str(n): {'head': head, 'kind': 'kit-sw', 'build': 'ready', 'run': 'queued', 'history': []}
                   for n, head in heads.items()}
        entries['1587'].update(run='running', kit='POOL', unit=WAITING, run_dir=str(run))
        (home / 'queue.json').write_text(json.dumps(entries))
        prs = [{'number': n, 'title': 't', 'headRefOid': head, 'isDraft': False, 'files': [], 'labels': []}
               for n, head in heads.items()]
        targets = iter(['D25', None, 'D25'])
        started = []
        hilq.org_hilq.tick = mock.Mock()
        patches = {
            'sh': lambda *a, **k: types.SimpleNamespace(stdout=json.dumps(prs), stderr='', returncode=0),
            'classify': lambda pr: ('kit-sw', ''), 'pc386_pr': lambda *a: False, 'de25_producer': lambda *a: None,
            'de25_kit_target': lambda *a: next(targets), 'observe_baseline': lambda: None,
            'active_units': lambda prefix: [WAITING] if prefix == 'hilq-run-' else [],
            'unit_active': lambda unit: True, 'dispatch_seals': lambda st: None,
            'baseline_hold_scope': lambda *a: set(), 'kit_free': lambda kit: (True, ''),
            'start_unit': lambda unit, *args: started.append(unit) or True,
        }
        with mock.patch.multiple(hilq, **patches), mock.patch.object(sys, 'argv', ['hilq.py', 'tick']), \
                mock.patch.dict(os.environ, {'HOME': tmp.name}), mock.patch('builtins.print'):
            hilq.main()
        return started, json.loads((home / 'queue.json').read_text())

    def test_de10_job_starts_next_to_the_waiting_one(self):
        started, queue = self.tick(claimed=False)
        self.assertEqual(len(started), 1)
        self.assertRegex(started[0], r'^hilq-run-A-1588-289c622f-')
        self.assertEqual({n: e['run'] for n, e in queue.items()},
                         {'1587': 'running', '1588': 'running', '1592': 'queued'})

    def test_nothing_starts_once_the_de25_job_has_its_kit(self):
        started, queue = self.tick(claimed=True)
        self.assertEqual(started, [])
        self.assertEqual(queue['1588']['run'], 'queued')


if __name__ == '__main__':
    unittest.main()

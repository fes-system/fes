"""Exercise the Powerboat poller with a private Git repo and fake promoter."""
import contextlib
import fcntl
import importlib.util
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import types
import unittest
from unittest.mock import patch


SCRIPT = Path(__file__).resolve().parents[1] / 'scripts/hil/baseline-auto.py'


def command(*args):
    return subprocess.run(list(map(str, args)), check=True, capture_output=True, text=True).stdout.strip()


class BaselinePollTests(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.root = Path(self.tmp.name)
        self.repo = self.root / 'repo'
        self.repo.mkdir()
        command('git', 'init', '-q', '-b', 'main', self.repo)
        command('git', '-C', self.repo, 'config', 'user.name', 'Test')
        command('git', '-C', self.repo, 'config', 'user.email', 'test@example.invalid')
        self.initial = self.commit('README.md')
        self.current = self.root / 'current.json'
        self.current.write_text(json.dumps({'host_commit': self.initial}))
        self.state = self.root / 'baseline-auto.json'
        self.lock = self.root / 'baseline-promote.lock'
        self.events = []
        self.calls = []
        self.exit_code = 0
        self.busy_reason = None

        # Provide the same API as the deployed baseline module; no host files,
        # services, credentials or hardware are accessed by these tests.
        baseline = types.ModuleType('baseline')
        baseline.REPO = self.repo
        baseline.CUR = self.current
        baseline.Q = self.root
        baseline.OPERATION_LOCK = None
        baseline.hstate = lambda rel='': self.root / rel
        baseline.read = lambda path: json.loads(Path(path).read_text())
        def atomic(path, value):
            target = Path(path)
            target.write_text(json.dumps(value))
        baseline.atomic = atomic
        baseline.now = lambda: 'fixture-time'
        baseline.log = lambda event, **fields: self.events.append((event, fields))
        baseline.git = lambda *args: command('git', '-C', self.repo, *args)
        @contextlib.contextmanager
        def operation_lock():
            with self.lock.open('a') as handle:
                fcntl.flock(handle, fcntl.LOCK_EX | fcntl.LOCK_NB)
                yield handle.fileno()
        baseline.operation_lock = operation_lock
        def run(args, *, check=True, **kwargs):
            args = list(map(str, args))
            if args[:5] == ['git', '-C', str(self.repo), 'fetch', 'origin']:
                return subprocess.CompletedProcess(args, 0, '', '')
            if args[0] == str(self.root / 'post-merge-promote.sh'):
                # The caller must pass the still-held operation lock onward.
                fd = kwargs['pass_fds'][0]
                self.assertEqual(self.lock.stat().st_ino, os.fstat(fd).st_ino)
                with self.lock.open('a') as other:
                    with self.assertRaises(BlockingIOError):
                        fcntl.flock(other, fcntl.LOCK_EX | fcntl.LOCK_NB)
                self.calls.append(args)
                if self.exit_code == 0:
                    self.current.write_text(json.dumps({'host_commit': args[1]}))
                return subprocess.CompletedProcess(args, self.exit_code, '', '')
            return subprocess.run(args, check=check, capture_output=True, text=True)
        baseline.run = run
        policy = types.ModuleType('hil_paths')
        policy.promotion_paths = lambda paths: [p for p in paths if p.startswith('platform/')]
        spec = importlib.util.spec_from_file_location('fes_baseline_auto', SCRIPT)
        self.auto = importlib.util.module_from_spec(spec)
        with patch.dict(sys.modules, {'baseline': baseline, 'hil_paths': policy}):
            spec.loader.exec_module(self.auto)
        self.auto.busy = lambda: self.busy_reason
        self.baseline = baseline

    def commit(self, path):
        target = self.repo / path
        target.parent.mkdir(parents=True, exist_ok=True)
        target.write_text((target.read_text() if target.exists() else '') + 'change\n')
        command('git', '-C', self.repo, 'add', path)
        command('git', '-C', self.repo, 'commit', '-qm', 'Fixture change')
        head = command('git', '-C', self.repo, 'rev-parse', 'HEAD')
        command('git', '-C', self.repo, 'update-ref', 'refs/remotes/origin/main', head)
        return head

    def poll(self):
        return self.auto.main()

    def saved(self):
        return json.loads(self.state.read_text())

    def assert_since(self, call, baseline):
        self.assertEqual(call[call.index('--since') + 1], baseline)

    def test_failed_candidate_then_docs_uses_published_baseline_and_no_same_head_retry(self):
        failed = self.commit('platform/agent.go')
        self.exit_code = 1
        self.assertEqual(self.poll(), 1)
        self.assertEqual(self.saved()['candidates'][failed]['status'], 'FAIL')
        self.assertNotEqual(self.saved().get('last_checked_sha'), failed)
        self.exit_code = 0
        self.assertEqual(self.poll(), 0)
        self.assertEqual(len(self.calls), 1)
        new = self.commit('docs/readme.md')
        self.assertEqual(self.poll(), 0)
        self.assertEqual(len(self.calls), 2)
        self.assert_since(self.calls[-1], self.initial)
        self.assertEqual(self.saved()['candidates'][new]['status'], 'PASS')
        self.assertEqual(json.loads(self.current.read_text())['host_commit'], new)
        self.assertEqual(self.saved()['candidates'][failed]['status'], 'FAIL')

    def test_legacy_poisoned_cursor_equal_head_does_not_skip(self):
        self.commit('platform/agent.go')
        head = self.commit('docs/readme.md')
        self.state.write_text(json.dumps({'last_checked_sha': head, 'last_result': 'SKIP', 'candidates': {}}))
        self.assertEqual(self.poll(), 0)
        self.assertEqual(len(self.calls), 1)
        self.assert_since(self.calls[0], self.initial)
        self.assertEqual(self.saved()['last_checked_sha'], head)

    def test_interrupted_candidate_is_latched_and_new_head_rechecks_full_range(self):
        head = self.commit('platform/agent.go')
        self.state.write_text(json.dumps({'last_checked_sha': head, 'last_result': 'RUNNING',
                                          'candidates': {head: {'status': 'RUNNING'}}}))
        self.assertEqual(self.poll(), 0)
        self.assertEqual(self.saved()['candidates'][head]['status'], 'FAIL')
        self.assertEqual(self.saved()['last_result'], 'FAIL')
        self.assertEqual(len(self.calls), 0)
        new = self.commit('docs/readme.md')
        self.assertEqual(self.poll(), 0)
        self.assert_since(self.calls[0], self.initial)
        self.assertEqual(json.loads(self.current.read_text())['host_commit'], new)

    def test_multiple_failures_and_later_excluded_commit_keep_full_range(self):
        self.exit_code = 1
        first = self.commit('platform/a.go')
        self.assertEqual(self.poll(), 1)
        second = self.commit('platform/b.go')
        self.assertEqual(self.poll(), 1)
        third = self.commit('docs/readme.md')
        self.exit_code = 0
        self.assertEqual(self.poll(), 0)
        self.assertEqual([self.saved()['candidates'][h]['status'] for h in (first, second, third)],
                         ['FAIL', 'FAIL', 'PASS'])
        for call in self.calls:
            self.assert_since(call, self.initial)

    def test_no_relevant_changes_skip_without_deployment(self):
        head = self.commit('docs/readme.md')
        self.assertEqual(self.poll(), 0)
        self.assertEqual(self.saved()['last_checked_sha'], head)
        self.assertEqual(self.saved()['last_result'], 'SKIP')
        self.assertEqual(self.calls, [])
        self.assertEqual(json.loads(self.current.read_text())['host_commit'], self.initial)
        self.assertEqual(self.poll(), 0)
        self.assertEqual(self.calls, [])

    def test_reverted_baseline_does_not_trust_same_head_cursor(self):
        head = self.commit('platform/agent.go')
        self.assertEqual(self.poll(), 0)
        self.current.write_text(json.dumps({'host_commit': self.initial}))
        self.assertEqual(self.saved()['last_checked_sha'], head)
        self.assertEqual(self.poll(), 0)
        self.assertEqual(len(self.calls), 2)
        self.assert_since(self.calls[-1], self.initial)

    def test_main_moved_defers_without_latching_or_advancing_cursor(self):
        head = self.commit('platform/agent.go')
        self.exit_code = 75
        self.assertEqual(self.poll(), 0)
        self.assertNotIn(head, self.saved()['candidates'])
        self.assertNotEqual(self.saved().get('last_checked_sha'), head)
        self.exit_code = 0
        self.assertEqual(self.poll(), 0)
        self.assert_since(self.calls[-1], self.initial)

    def test_busy_or_held_operation_lock_does_not_consume_candidate(self):
        self.commit('platform/agent.go')
        self.busy_reason = 'kit busy'
        self.assertEqual(self.poll(), 0)
        self.assertFalse(self.state.exists())
        self.busy_reason = None
        with self.baseline.operation_lock():
            self.assertEqual(self.poll(), 0)
        self.assertFalse(self.state.exists())
        self.assertEqual(self.poll(), 0)
        self.assertEqual(len(self.calls), 1)

    def test_divergent_current_baseline_fails_closed(self):
        self.commit('platform/agent.go')
        command('git', '-C', self.repo, 'checkout', '-qb', 'other', self.initial)
        divergent = self.commit('platform/other.go')
        command('git', '-C', self.repo, 'checkout', '-q', 'main')
        command('git', '-C', self.repo, 'update-ref', 'refs/remotes/origin/main',
                command('git', '-C', self.repo, 'rev-parse', 'HEAD'))
        self.current.write_text(json.dumps({'host_commit': divergent}))
        self.assertEqual(self.poll(), 1)
        self.assertFalse(self.state.exists())
        self.assertEqual(self.calls, [])


if __name__ == '__main__':
    unittest.main()

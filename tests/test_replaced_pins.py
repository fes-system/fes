"""Which pin PRs a newer one closes (scripts/replaced_pins.py)."""
import contextlib
import io
import json
import unittest
from types import SimpleNamespace
from unittest import mock

from scripts import replaced_pins

REPO = 'fes-system/fes'
HISTORY = ['a' * 12, 'b' * 12, 'c' * 12, 'd' * 12]  # a fork's commits, oldest first
A, B, C, D = HISTORY


def pull(number, branch, *, labels=(), base='main', repo=REPO):
    return {'number': number, 'title': f'ports: {branch}', 'base': {'ref': base},
            'head': {'ref': branch, 'repo': {'full_name': repo} if repo else None},
            'labels': [{'name': name} for name in labels]}


def pin(number, commit, fork='NES_MiSTer', **options):
    return pull(number, f'port-pin/{fork}-{commit}', **options)


def follows(fork, commit, other):
    return commit in HISTORY and other in HISTORY and HISTORY.index(commit) < HISTORY.index(other)


class ReplacedPinTests(unittest.TestCase):
    def closed(self, new, *pulls, authors=lambda number: ['fes-port-pin']):
        newest, old = replaced_pins.replaced(new, [new, *pulls], authors, follows)
        return newest['number'], [p['number'] for p in old]

    def test_the_older_pins_of_the_same_fork_are_replaced(self):
        self.assertEqual(self.closed(pin(20, C), pin(11, A), pin(12, B)), (20, [11, 12]))

    def test_the_forks_history_decides_and_not_the_number(self):
        self.assertEqual(self.closed(pin(20, B), pin(19, C)), (19, [20]))
        self.assertEqual(self.closed(pin(20, B), pin(19, D), pin(18, A), pin(17, C)), (19, [20, 18, 17]))

    def test_a_commit_outside_the_history_replaces_nothing(self):
        self.assertEqual(self.closed(pin(20, 'e' * 12), pin(11, A)), (20, []))
        self.assertEqual(self.closed(pin(20, A), pin(11, A)), (20, []))

    def test_other_forks_and_other_branches_stay(self):
        self.assertEqual(self.closed(pin(20, C), pin(11, A, 'SNES_MiSTer'), pin(12, 'old'), pull(13, 'port-pin/NES_MiSTer'),
                                     pull(14, f'claude/port-pin/NES_MiSTer-{A}')), (20, []))

    def test_a_pin_that_someone_works_with_stays(self):
        self.assertEqual(self.closed(pin(20, C), pin(11, A, labels=['lane:lander'])), (20, []))
        self.assertEqual(self.closed(pin(20, C), pin(11, A, labels=['lane:deano'])), (20, []))
        self.assertEqual(self.closed(pin(20, C), pin(11, A), authors=lambda number: ['fes-port-pin', 'Claude']), (20, []))
        self.assertEqual(self.closed(pin(20, C), pin(11, A), authors=lambda number: []), (20, []))

    def test_a_pin_from_another_repository_or_for_another_base_stays(self):
        self.assertEqual(self.closed(pin(20, C), pin(11, A, repo='someone/fes'), pin(12, A, repo=None),
                                     pin(13, A, base='release')), (20, []))

    def test_a_pull_request_that_is_no_pin_replaces_nothing(self):
        self.assertEqual(self.closed(pull(20, 'claude/other'), pin(11, A)), (20, []))

    def run_main(self, *options):
        new, old = pin(20, B), pin(11, A)
        fork = 'repos/fes-system/NES_MiSTer/compare'
        answers = {f'repos/{REPO}/pulls/20': new,
                   f'repos/{REPO}/pulls?state=open&per_page=100&page=1': [new, old],
                   f'repos/{REPO}/pulls/11/commits?per_page=100&page=1': [{'commit': {'author': {'name': 'fes-port-pin'}}}],
                   f'{fork}/{A}...{B}': {'status': 'ahead'}, f'{fork}/{B}...{A}': {'status': 'behind'},
                   f'{fork}/{B}...{B}': {'status': 'identical'}}
        calls = []

        def run(command, **_):
            self.assertEqual(command[:2], ['gh', 'api'])
            if len(command) == 3:
                return SimpleNamespace(stdout=json.dumps(answers[command[2]]))
            calls.append(command[2:])
            return SimpleNamespace(stdout='{}')

        out = io.StringIO()
        with mock.patch.object(replaced_pins.subprocess, 'run', run), contextlib.redirect_stdout(out):
            replaced_pins.main(['--repo', REPO, '--number', '20', *options])
        return calls, out.getvalue()

    def test_the_replaced_pin_gets_a_comment_and_is_closed(self):
        calls, out = self.run_main()
        self.assertEqual(calls, [
            [f'repos/{REPO}/issues/11/comments', '-f',
             'body=Closed: #20 pins a newer commit of the same fork. Reopen this one if its commit is still wanted.'],
            [f'repos/{REPO}/pulls/11', '-X', 'PATCH', '-f', 'state=closed']])
        self.assertIn('#11', out)

    def test_a_dry_run_changes_nothing(self):
        calls, out = self.run_main('--dry-run')
        self.assertEqual(calls, [])
        self.assertIn('replaced by #20', out)


if __name__ == '__main__':
    unittest.main()

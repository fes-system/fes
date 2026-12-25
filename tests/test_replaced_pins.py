"""Which pin PRs a newer one closes (scripts/replaced_pins.py)."""
import contextlib
import io
import json
import unittest
from types import SimpleNamespace
from unittest import mock

from scripts import replaced_pins

REPO = 'fes-system/fes'


def pull(number, branch, *, labels=(), base='main', repo=REPO):
    return {'number': number, 'title': f'ports: {branch}', 'base': {'ref': base},
            'head': {'ref': branch, 'repo': {'full_name': repo} if repo else None},
            'labels': [{'name': name} for name in labels]}


def pin(number, fork, commit='0123456789ab', **options):
    return pull(number, f'port-pin/{fork}-{commit}', **options)


class ReplacedPinTests(unittest.TestCase):
    NEW = pin(20, 'NES_MiSTer', 'aaaaaaaaaaaa')

    def closed(self, *pulls, new=NEW, authors=lambda number: ['fes-port-pin']):
        return [p['number'] for p in replaced_pins.replaced(new, [new, *pulls], authors)]

    def test_the_older_pins_of_the_same_fork_are_replaced(self):
        self.assertEqual(self.closed(pin(11, 'NES_MiSTer'), pin(12, 'NES_MiSTer', 'bbbbbbbbbbbb')), [11, 12])

    def test_other_forks_and_other_branches_stay(self):
        self.assertEqual(self.closed(pin(11, 'SNES_MiSTer'), pin(12, 'NES_MiSTer-old'), pull(13, 'port-pin/NES_MiSTer'),
                                     pull(14, 'claude/port-pin/NES_MiSTer-0123456789ab')), [])

    def test_a_newer_pin_stays(self):
        self.assertEqual(self.closed(pin(21, 'NES_MiSTer')), [])

    def test_a_pin_that_someone_works_with_stays(self):
        self.assertEqual(self.closed(pin(11, 'NES_MiSTer', labels=['lane:lander'])), [])
        self.assertEqual(self.closed(pin(11, 'NES_MiSTer', labels=['lane:deano'])), [])
        self.assertEqual(self.closed(pin(11, 'NES_MiSTer'), authors=lambda number: ['fes-port-pin', 'Claude']), [])
        self.assertEqual(self.closed(pin(11, 'NES_MiSTer'), authors=lambda number: []), [])

    def test_a_pin_from_another_repository_or_for_another_base_stays(self):
        self.assertEqual(self.closed(pin(11, 'NES_MiSTer', repo='someone/fes'), pin(12, 'NES_MiSTer', repo=None),
                                     pin(13, 'NES_MiSTer', base='release')), [])

    def test_a_pull_request_that_is_no_pin_replaces_nothing(self):
        self.assertEqual(self.closed(pin(11, 'NES_MiSTer'), new=pull(20, 'claude/other')), [])

    def run_main(self, *options):
        old = pin(11, 'NES_MiSTer')
        answers = {f'repos/{REPO}/pulls/20': self.NEW,
                   f'repos/{REPO}/pulls?state=open&per_page=100&page=1': [self.NEW, old],
                   f'repos/{REPO}/pulls/11/commits?per_page=100&page=1': [{'commit': {'author': {'name': 'fes-port-pin'}}}]}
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

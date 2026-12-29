"""A push reruns narrowly only when the merged pull request is proven tested."""
import subprocess
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

import tests  # noqa: F401  (drops an inherited GIT_DIR, also under `discover -p`)
from scripts import push_tested_head as tested


def git(root, *args):
    return subprocess.check_output(['git', '-C', str(root), *args], text=True).strip()


class PushTestedHeadTests(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.origin = Path(temporary.name) / 'origin'
        self.root = Path(temporary.name) / 'clone'
        self.origin.mkdir()
        git(self.origin, 'init', '-q', '-b', 'main')
        git(self.origin, 'config', 'user.email', 'ci@example.invalid')
        git(self.origin, 'config', 'user.name', 'CI')
        self.commit('a.txt', 'base\n')
        self.fork = git(self.origin, 'rev-parse', 'HEAD')
        git(self.origin, 'checkout', '-q', '-b', 'feature')
        self.head = self.commit('b.txt', 'feature\n')
        git(self.origin, 'update-ref', 'refs/pull/7/head', self.head)
        git(self.origin, 'checkout', '-q', 'main')
        self.before = self.commit('c.txt', 'main moved\n')
        git(self.origin, 'merge', '-q', '--squash', 'feature')
        git(self.origin, 'commit', '-q', '-m', 'Feature (#7)')
        self.sha = git(self.origin, 'rev-parse', 'HEAD')
        subprocess.run(['git', 'clone', '-q', str(self.origin), str(self.root)], check=True)
        self.pull = {'number': 7, 'merge_commit_sha': self.sha, 'merged_at': '2026-12-10T00:00:00Z',
                     'base': {'ref': 'main'}, 'head': {'sha': self.head}}
        self.runs = {'check_runs': [{'conclusion': 'success', 'head_sha': self.head,
                                     'app': {'slug': 'github-actions'}}]}

    def commit(self, name, text):
        (self.origin / name).write_text(text)
        git(self.origin, 'add', name)
        git(self.origin, 'commit', '-q', '-m', name)
        return git(self.origin, 'rev-parse', 'HEAD')

    def find(self, pulls=None, runs=None, sha=None, before=None):
        def gh(url):
            return (pulls if pulls is not None else [self.pull]) if url.endswith('/pulls') else \
                (runs if runs is not None else self.runs)
        with patch.object(tested, 'gh', side_effect=gh):
            return tested.tested_head(str(self.root), 'o/r', sha or self.sha,
                                      before or self.before, 'main')

    def test_tested_head_merged_exactly_is_returned(self):
        self.assertEqual(self.find(), self.head)

    def test_every_unproven_step_refuses(self):
        cases = {
            'no pull': dict(pulls=[]),
            'unmerged': dict(pulls=[{**self.pull, 'merged_at': None}]),
            'other base': dict(pulls=[{**self.pull, 'base': {'ref': 'dev'}}]),
            'two pulls': dict(pulls=[self.pull, {**self.pull, 'number': 8}]),
            'failed CI': dict(runs={'check_runs': [{**self.runs['check_runs'][0], 'conclusion': 'failure'}]}),
            'other app': dict(runs={'check_runs': [{**self.runs['check_runs'][0], 'app': {'slug': 'x'}}]}),
            'no CI': dict(runs={'check_runs': []}),
            'new branch': dict(before='0' * 40),
        }
        for name, kwargs in cases.items():
            with self.subTest(name), self.assertRaises(LookupError):
                self.find(**kwargs)

    def test_moved_pull_ref_or_different_tree_refuses(self):
        git(self.origin, 'update-ref', 'refs/pull/7/head', self.fork)
        with self.assertRaises(LookupError):
            self.find()
        git(self.origin, 'update-ref', 'refs/pull/7/head', self.head)
        # Merging the head into a different main is not the pushed tree.
        with self.assertRaises(LookupError):
            self.find(before=self.fork)

    def test_cli_prints_nothing_when_unproven(self):
        with patch.object(tested, 'gh', side_effect=subprocess.CalledProcessError(1, 'gh')), \
                patch('builtins.print') as output:
            self.assertEqual(tested.main(['--root', str(self.root), '--repository', 'o/r', '--sha', self.sha,
                                          '--before', self.before, '--branch', 'main']), 0)
        self.assertNotIn(((self.head,),), output.call_args_list)
        self.assertTrue(all(call.kwargs.get('file') is not None for call in output.call_args_list))


if __name__ == '__main__':
    unittest.main()

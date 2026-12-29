"""A test run with GIT_DIR set must not write to the repository it names."""
import os
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

import tests  # noqa: F401  (drops an inherited GIT_DIR, also under `discover -p`)

ROOT = Path(__file__).resolve().parents[1]
MISTEROSS = ROOT / 'sources/misteross'


class GitEnvironmentTests(unittest.TestCase):
    def test_fixtures_leave_the_named_repository_alone(self):
        runs = {
            'named module': (ROOT, 'tests.test_push_tested_head'),
            'discovered module': (ROOT, 'discover', '-s', 'tests', '-p', 'test_push_tested_head.py'),
            'named misteross module': (MISTEROSS, 'tests.test_source_provenance'),
        }
        for name, (cwd, *arguments) in runs.items():
            with self.subTest(name), tempfile.TemporaryDirectory() as temporary:
                bystander = Path(temporary)
                subprocess.run(['git', 'init', '-q', str(bystander)], check=True)
                config = bystander / '.git/config'
                before = config.read_bytes()
                environment = dict(os.environ, GIT_DIR=str(bystander / '.git'), GIT_WORK_TREE=str(bystander))
                run = subprocess.run([sys.executable, '-m', 'unittest', *arguments], cwd=cwd, env=environment,
                                     capture_output=True, text=True)
                self.assertEqual(config.read_bytes(), before)
                self.assertEqual(run.returncode, 0, run.stderr[-2000:])


if __name__ == '__main__':
    unittest.main()

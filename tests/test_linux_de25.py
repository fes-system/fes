#!/usr/bin/env python3
"""Unit tests and ARM64 cross-build check for platform/linux/de25."""
import os
from pathlib import Path
import subprocess
import unittest

ROOT = Path(__file__).resolve().parents[1]
MODULE = ROOT / 'platform/linux/de25'


class LinuxDE25ModuleTests(unittest.TestCase):
    def test_go_test_race(self):
        env = dict(os.environ, GOWORK='off')
        result = subprocess.run(
            ['go', 'test', '-race', '-count=1', './...'],
            cwd=MODULE, env=env, capture_output=True, text=True,
        )
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)

    def test_cross_build_arm64(self):
        env = dict(os.environ, GOWORK='off', GOOS='linux', GOARCH='arm64', CGO_ENABLED='0')
        result = subprocess.run(
            ['go', 'build', './...'],
            cwd=MODULE, env=env, capture_output=True, text=True,
        )
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)


if __name__ == '__main__':
    unittest.main()

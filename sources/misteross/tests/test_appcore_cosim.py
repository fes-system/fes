# SPDX-License-Identifier: GPL-3.0-or-later
"""Unit test wrapper for the DE25 app-core Tier A Verilator co-simulation."""

from pathlib import Path
import shutil
import subprocess
import sys
import unittest

ROOT = Path(__file__).resolve().parents[1]
SCRIPT = ROOT / "boards/de25nano/sim/appcore_cosim/run_cosim.py"


@unittest.skipUnless(
    shutil.which("verilator") and (shutil.which("gcc") or shutil.which("cc")),
    "Verilator and a C compiler are required for appcore co-sim",
)
class AppCoreCosimTests(unittest.TestCase):
    def test_appcore_tier_a_cosim(self) -> None:
        result = subprocess.run(
            [sys.executable, str(SCRIPT)],
            capture_output=True,
            text=True,
        )
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertIn("APPCORE_COSIM PASS", result.stdout)


if __name__ == "__main__":
    unittest.main()

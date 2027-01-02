"""End-to-end Verilator co-sim for the hybrid Dreamcast SH-4 AppCore + Holly RTL."""
import os
from pathlib import Path
import shutil
import subprocess
import sys
import unittest

MISTEROSS = Path(__file__).resolve().parents[1]
SH4_DIR = MISTEROSS / "cores/fes-common/rtl/sh4"
VERILATOR_JOBS = MISTEROSS / "scripts/verilator_jobs.py"


class HybridDreamcastHollyCosimTests(unittest.TestCase):
    def test_hybrid_sh4_holly_cosim(self):
        if shutil.which("verilator") is None:
            self.skipTest("verilator not installed on this host")
        if shutil.which("gcc") is None:
            self.skipTest("gcc not installed on this host")
        # Run through the Verilator queue lease on listed build hosts.
        cmd = [
            sys.executable,
            str(VERILATOR_JOBS),
            "run",
            "--stay",
            "--label",
            "dc-hybrid-holly-cosim",
            "--cap-minutes",
            "15",
            "--",
            "make",
            "-C",
            str(SH4_DIR),
            "hybrid-holly-cosim",
        ]
        env = os.environ.copy()
        res = subprocess.run(cmd, env=env, capture_output=True, text=True)
        if res.returncode != 0:
            self.fail(
                f"hybrid-holly-cosim failed (rc={res.returncode}):\n"
                f"STDOUT:\n{res.stdout[-4000:]}\nSTDERR:\n{res.stderr[-4000:]}"
            )
        self.assertIn("ALL 4/4 HYBRID DREAMCAST SH-4 HOLLY CO-SIM TESTS PASSED", res.stdout)


if __name__ == "__main__":
    unittest.main()

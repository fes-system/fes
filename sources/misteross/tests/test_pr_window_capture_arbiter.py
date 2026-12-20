"""Unit simulation test for fes_pr_window_capture_arbiter.v."""
from __future__ import annotations

from pathlib import Path
import shutil
import subprocess
import tempfile
import unittest

TESTS = Path(__file__).resolve().parent
MISTEROSS = TESTS.parent
SHELL_DIR = MISTEROSS / "boards/de25nano/hdmi_pr_shell"


class PrWindowCaptureArbiterTests(unittest.TestCase):
    def test_verilator_lint_and_simulation(self):
        if shutil.which("verilator") is None:
            self.skipTest("verilator unavailable")
        rtl = SHELL_DIR / "fes_pr_window_capture_arbiter.v"
        tb = TESTS / "sim_pr_window_capture_arbiter_tb.cpp"

        lint = subprocess.run(
            ["verilator", "--lint-only", "-Wall", "-Wno-DECLFILENAME", str(rtl)],
            capture_output=True, text=True, check=False,
        )
        self.assertEqual(lint.returncode, 0, msg=lint.stdout + lint.stderr)

        with tempfile.TemporaryDirectory(prefix="fes-pr-arbiter-sim-") as td:
            work = Path(td)
            build = subprocess.run(
                [
                    "verilator", "--cc", "--exe", "--build", "-j", "2", "-O2",
                    "-Wall", "-Wno-DECLFILENAME",
                    "--top-module", "fes_pr_window_capture_arbiter",
                    "--Mdir", str(work),
                    str(rtl), str(tb),
                ],
                cwd=work, capture_output=True, text=True, check=False,
            )
            self.assertEqual(build.returncode, 0, msg=build.stdout + build.stderr)
            run = subprocess.run(
                [str(work / "Vfes_pr_window_capture_arbiter")],
                cwd=work, capture_output=True, text=True, check=False,
            )
            self.assertEqual(run.returncode, 0, msg=run.stdout + run.stderr)
            self.assertIn("PASS fes_pr_window_capture_arbiter:", run.stdout)

    def test_verilator_simulation_a_priority(self):
        if shutil.which("verilator") is None:
            self.skipTest("verilator unavailable")
        rtl = SHELL_DIR / "fes_pr_window_capture_arbiter.v"
        tb = TESTS / "sim_pr_window_capture_arbiter_tb.cpp"

        lint = subprocess.run(
            ["verilator", "--lint-only", "-Wall", "-Wno-DECLFILENAME", "-GA_PRIORITY=1'b1", str(rtl)],
            capture_output=True, text=True, check=False,
        )
        self.assertEqual(lint.returncode, 0, msg=lint.stdout + lint.stderr)

        with tempfile.TemporaryDirectory(prefix="fes-pr-arbiter-prio-sim-") as td:
            work = Path(td)
            build = subprocess.run(
                [
                    "verilator", "--cc", "--exe", "--build", "-j", "2", "-O2",
                    "-Wall", "-Wno-DECLFILENAME", "-GA_PRIORITY=1'b1",
                    "-CFLAGS", "-DTEST_A_PRIORITY",
                    "--top-module", "fes_pr_window_capture_arbiter",
                    "--Mdir", str(work),
                    str(rtl), str(tb),
                ],
                cwd=work, capture_output=True, text=True, check=False,
            )
            self.assertEqual(build.returncode, 0, msg=build.stdout + build.stderr)
            run = subprocess.run(
                [str(work / "Vfes_pr_window_capture_arbiter")],
                cwd=work, capture_output=True, text=True, check=False,
            )
            self.assertEqual(run.returncode, 0, msg=run.stdout + run.stderr)
            self.assertIn("PASS fes_pr_window_capture_arbiter:", run.stdout)


if __name__ == "__main__":
    unittest.main()

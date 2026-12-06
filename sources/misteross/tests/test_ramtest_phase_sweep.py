"""The Quartus check build's read-sample sweep (#2451 slice 3) patches only
its own copies of top.v and ram_pll.v, and only the 100 MHz entries."""

import os
import subprocess
import sys
import unittest

from scripts import build_fes_ramtest_quartus as quartus

TOP = (quartus.ROOT / quartus.TOP_V).read_text(encoding="utf-8")
PLL = (quartus.ROOT / quartus.PLL_V).read_text(encoding="utf-8")


def changed(before: str, after: str) -> list[tuple[str, str]]:
    return [(a, b) for a, b in zip(before.splitlines(), after.splitlines()) if a != b]


class PhaseSweepPatchTest(unittest.TestCase):
    def test_the_rule_value_reproduces_the_sources(self):
        self.assertEqual(quartus.sweep_sources(TOP, PLL, 14167), (TOP, PLL))

    def test_a_sweep_point_changes_only_the_100_mhz_sample_and_phase(self):
        top, pll = quartus.sweep_sources(TOP, PLL, 13750)
        self.assertEqual(len(TOP.splitlines()), len(top.splitlines()))
        self.assertEqual(changed(TOP, top), [(
            "        RAM_RATE_MHZ == 50 ? 19167 : RAM_RATE_MHZ == 100 ? 14167 :",
            "        RAM_RATE_MHZ == 50 ? 19167 : RAM_RATE_MHZ == 100 ? 13750 :")])
        self.assertEqual(changed(PLL, pll), [
            ('`define RAM_PLL_CAPTURE "9167 ps"', '`define RAM_PLL_CAPTURE "8750 ps"'),
            ("`define RAM_PLL_CAPTURE_PS 9167", "`define RAM_PLL_CAPTURE_PS 8750")])

    def test_the_phase_is_the_sample_after_launch_modulo_a_clock(self):
        self.assertEqual(quartus.capture_phase_ps(14167), 9167)
        self.assertEqual(quartus.capture_phase_ps(9167), 4167)
        self.assertEqual(quartus.capture_phase_ps(15833), 833)

    def test_missing_or_repeated_anchors_are_refused(self):
        cases = {
            "no sample table": (TOP.replace("RAM_READ_SAMPLE_PS =", "RAM_SAMPLE ="), PLL),
            "no 100 MHz sample": (TOP.replace("RAM_RATE_MHZ == 100 ? 14167 :", "RAM_RATE_MHZ == 99 ? 14167 :"), PLL),
            "no 100 MHz block": (TOP, PLL.replace("`elsif RAM_MHZ_100\n", "`elsif RAM_MHZ_99\n")),
            "repeated phase": (TOP, PLL.replace("`define RAM_PLL_CAPTURE_PS 9167\n",
                                                "`define RAM_PLL_CAPTURE_PS 9167\n`define RAM_PLL_CAPTURE_PS 9167\n")),
            "phase disagrees": (TOP, PLL.replace('"9167 ps"', '"9000 ps"')),
        }
        for name, (top, pll) in cases.items():
            with self.subTest(name), self.assertRaises(quartus.BuildError):
                quartus.sweep_sources(top, pll, 13750)

    def test_the_option_is_100_mhz_only_and_bounded(self):
        for env in ({"RAMTEST_MHZ": "50", "RAMTEST_READ_SAMPLE_PS": "13750"},
                    {"RAMTEST_READ_SAMPLE_PS": "x"}, {"RAMTEST_READ_SAMPLE_PS": "40000"}):
            with self.subTest(env=env):
                result = subprocess.run(
                    [sys.executable, "-c", "import scripts.build_fes_ramtest_quartus"],
                    cwd=quartus.ROOT, env={**os.environ, **env}, capture_output=True, text=True)
                self.assertNotEqual(result.returncode, 0)
                self.assertIn("RAMTEST_READ_SAMPLE_PS", result.stderr)

    def test_the_timing_check_expects_the_sweep_points_own_phase(self):
        # The capture-phase check must read the patched phase, not the
        # source's 9167 ps, or every point but k = 0 fails it.
        code = ("import scripts.build_fes_ramtest_quartus as q; "
                "print(q.sweep_capture_ps())")
        clean = {k: v for k, v in os.environ.items() if not k.startswith("RAMTEST_")}
        for env, expected in (({}, "None"), ({"RAMTEST_READ_SAMPLE_PS": "13750"}, "8750"),
                              ({"RAMTEST_READ_SAMPLE_PS": "15000"}, "0")):
            with self.subTest(env=env):
                result = subprocess.run([sys.executable, "-c", code], cwd=quartus.ROOT,
                                        env={**clean, **env}, capture_output=True, text=True, check=True)
                self.assertEqual(result.stdout.strip(), expected)
        _, pll = quartus.sweep_sources(TOP, PLL, 13750)
        self.assertIn("`define RAM_PLL_CAPTURE_PS 8750\n", pll)

    def test_a_sweep_point_has_its_own_identity_and_directory(self):
        code = ("import scripts.build_fes_ramtest_quartus as q; "
                "print(q.BUILD_ID, q.OUTPUT_RELATIVE)")
        outputs = []
        for env in ({}, {"RAMTEST_READ_SAMPLE_PS": "14167"}, {"RAMTEST_READ_SAMPLE_PS": "13750"}):
            clean = {k: v for k, v in os.environ.items() if not k.startswith("RAMTEST_")}
            result = subprocess.run([sys.executable, "-c", code], cwd=quartus.ROOT,
                                    env={**clean, **env}, capture_output=True, text=True, check=True)
            outputs.append(result.stdout.split())
        self.assertEqual(outputs[0][1], "build/fes-ramtest-quartus-100")
        self.assertEqual(outputs[1][1], "build/fes-ramtest-quartus-100-s14167")
        self.assertEqual(len({build_id for build_id, _ in outputs}), 3)


if __name__ == "__main__":
    unittest.main()

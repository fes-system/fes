"""Unit tests for the Agilex 5 IOPLL cascade and DPS rational calculator."""
from pathlib import Path
import importlib.util
import unittest

HERE = Path(__file__).resolve().parent
SPEC = importlib.util.spec_from_file_location("pll_calc", HERE / "pll_calc.py")
CALC = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(CALC)


class PllCalcTests(unittest.TestCase):
    def test_clktest_dps_exact_fraction_for_12_288_mhz(self):
        # PLL1: 50 MHz * 102 / 5 = 1020 MHz VCO; C3 = 83 -> 12,289,156.63 Hz (+94.13 ppm).
        # At ctrl_hz = 51 MHz (C0 = 20), r_step = 8 * 83 * (1020e6/83 - 12288000) = 768,000 Hz -> 32/2125.
        dps = CALC.dps_params(12_288_000, 1_020_000_000, 83, 51_000_000)
        self.assertEqual(dps["updn"], 0)
        self.assertEqual(dps["step_num"], 32)
        self.assertEqual(dps["step_den"], 2125)
        self.assertAlmostEqual(dps["achieved_hz"], 12_288_000.0, places=6)
        self.assertAlmostEqual(dps["err_ppm"], 0.0, places=9)

    def test_dps_fixed_ctrl_clock_phase_rate_example(self):
        # 1000 MHz / 80 = 12.5 MHz; target 12.45 MHz -> r_step = 8 * 80 * 50,000 = 32 MHz -> 16/25 of 50 MHz.
        dps = CALC.dps_params(12_450_000, 1_000_000_000, 80, 50_000_000)
        self.assertEqual(dps["updn"], 0)
        self.assertEqual(dps["step_num"], 16)
        self.assertEqual(dps["step_den"], 25)
        self.assertAlmostEqual(dps["step_rate_hz"], 32_000_000.0, places=6)
        self.assertAlmostEqual(dps["achieved_hz"], 12_450_000.0, places=6)
        self.assertAlmostEqual(dps["err_ppm"], 0.0, places=9)

    def test_cascade_reaches_sub_tenth_ppm_on_retro_clocks(self):
        for target in (12_288_000.0, 32_084_988.0, 28_375_160.0):
            with self.subTest(target=target):
                casc = CALC.best_cascade(target, 50_000_000.0)
                self.assertLess(abs(casc["err_ppm"]), 0.07)

    def test_dps_supports_positive_pull_direction(self):
        # 1925 MHz / 60 = 32,083,333.33 Hz < 32,084,988 Hz -> updn == 1 (advance).
        dps = CALC.dps_params(32_084_988, 1_925_000_000, 60, 50_000_000)
        self.assertEqual(dps["updn"], 1)
        self.assertLess(abs(dps["err_ppm"]), 0.01)


if __name__ == "__main__":
    unittest.main()

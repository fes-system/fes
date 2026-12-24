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

    def test_every_chained_core_comes_within_76_ppm_with_one_iopll(self):
        # The cores the MiSTer shell once gave two IOPLLs in a row, in every setting.
        mhz = 1e6
        for name, targets, worst in (
                ("Game Boy", (67.108864, 33.554432), 33.5),
                ("NES and SNES, NTSC", (85.909088, 42.954544, 21.477272), 0.0),
                ("NES and SNES, PAL", (85.12548, 42.56274, 21.28137), 75.6),
                ("Mega Drive, NTSC", (53.693175, 107.38635), 0.1),
                ("Mega Drive, PAL", (53.203424, 106.406848), 32.0),
                ("N64 video, NTSC", (48.681818,), 49.1),
                ("N64 video, PAL", (49.65653,), 27.3),
                ("N64 video, MPAL", (48.628322,), 17.9),
                ("Pac-Man", (48.648, 24.324), 13.3),
                ("Time Pilot", (49.152,), 11.0),
                ("SVI-328", (42.954545,), 0.0)):
            with self.subTest(core=name):
                plan = CALC.choose_mister_pll_plan([target * mhz for target in targets], 200.0)
                self.assertEqual(plan["mode"], "single")
                self.assertAlmostEqual(plan["single"]["max_err_ppm"], worst, places=1)

    def test_the_search_covers_the_data_sheets_range_and_stops_there(self):
        # Speed grade -4S: a VCO of 600 to 3,200 MHz, a phase detector of at least 10 MHz.
        for target in (12_288_000.0, 49_152_000.0, 67_108_864.0, 85_125_480.0, 3_200_000_000.0):
            with self.subTest(target=target):
                sol = CALC.best_single_multi((target,))
                self.assertLessEqual(600e6, sol["vco_hz"])
                self.assertLessEqual(sol["vco_hz"], 3200e6)
                self.assertGreaterEqual(sol["pfd_hz"], 10e6)
        self.assertEqual(CALC.best_single_multi((3_200_000_000.0,))["vco_hz"], 3200e6)
        self.assertEqual(CALC.best_single_multi((3_300_000_000.0,))["vco_hz"], 3200e6)

    def test_hvio_cdiv_exact_12_288_mhz_fraction(self):
        params = CALC.hvio_cdiv_params(12_288_000, 1_020_000_000, 83, 20)
        self.assertEqual(params["slot_cycles"], 21)
        self.assertTrue(params["vco_aligned"])
        self.assertEqual(params["mod_num"], 84)
        self.assertEqual(params["mod_den"], 10625)
        self.assertAlmostEqual(params["achieved_hz"], 12_288_000.0, places=6)
        self.assertAlmostEqual(params["err_ppm"], 0.0, places=9)

    def test_choose_mister_pll_plan_keeps_single_when_within_tolerance(self):
        # Integer-exact 50 MHz -> 25 MHz / 12.5 MHz stays in single mode.
        plan = CALC.choose_mister_pll_plan((25_000_000.0, 12_500_000.0), 200.0)
        self.assertEqual(plan["mode"], "single")
        self.assertAlmostEqual(plan["single"]["max_err_ppm"], 0.0, places=9)

    def test_choose_mister_pll_plan_modulates_only_a_single_output_past_the_limit(self):
        self.assertEqual(CALC.choose_mister_pll_plan((49_152_000.0,), 10.0)["mode"], "hvio-cdiv")
        # Two outputs keep their ratio on one IOPLL; the caller judges the error.
        plan = CALC.choose_mister_pll_plan((48_648_000.0, 24_324_000.0), 10.0)
        self.assertEqual(plan["mode"], "single")
        self.assertGreater(plan["single"]["max_err_ppm"], 10.0)
        for mode, targets, words in (("cascade", (49_152_000.0,), "unknown PLL mode"),
                                     ("hvio-cdiv", (48_648_000.0, 24_324_000.0), "single output")):
            with self.subTest(mode=mode), self.assertRaisesRegex(ValueError, words):
                CALC.choose_mister_pll_plan(targets, 200.0, mode=mode)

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

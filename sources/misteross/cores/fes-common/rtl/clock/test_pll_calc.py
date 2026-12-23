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

    def test_multi_output_cascade_beats_single_on_nes_clocks(self):
        ntsc = (85_909_088.0, 42_954_544.0, 21_477_272.0)
        pal = (85_125_484.0, 42_562_742.0, 21_281_371.0)
        for targets in (ntsc, pal):
            with self.subTest(targets=targets):
                single = CALC.best_single_multi(targets)
                self.assertGreater(single["max_err_ppm"], 50.0)
                plan = CALC.choose_mister_pll_plan(targets)
                self.assertEqual(plan["mode"], "cascade")
                self.assertLess(plan["cascade"]["max_err_ppm"], 1.0)
                self.assertLessEqual(plan["cascade"]["vco1_hz"], CALC.VCO_MAX_SG4_HZ)
                self.assertLessEqual(plan["cascade"]["vco2_hz"], CALC.VCO_MAX_SG4_HZ)

    def test_retune_cascade_brings_nes_ntsc_and_pal_close_with_one_first_stage(self):
        ntsc = (85_909_088.0, 42_954_544.0, 21_477_272.0)
        pal = (85_125_480.0, 42_562_740.0, 21_281_370.0)
        # One integer IOPLL from 50 MHz misses PAL by hundreds of ppm.
        self.assertGreater(CALC.best_single_multi(pal)["max_err_ppm"], 300.0)
        plan = CALC.best_retune_cascade((ntsc, pal))
        stage1 = plan["stage1"]
        self.assertLess(plan["max_err_ppm"], 10.0)
        self.assertEqual(len(plan["stages"]), 2)
        self.assertLessEqual(stage1["mid_hz"], 100_000_000.0)
        self.assertLessEqual(stage1["vco1_hz"], CALC.VCO_MAX_SG4_HZ)
        for targets, stage in zip((ntsc, pal), plan["stages"]):
            self.assertAlmostEqual(stage["pfd_hz"], stage1["mid_hz"] / stage["n"])
            self.assertLessEqual(stage["vco_hz"], CALC.VCO_MAX_SG4_HZ)
            for target, c in zip(targets, stage["c_divs"]):
                self.assertLess(abs(stage["vco_hz"] / c - target) / target * 1e6, 10.0)

    def test_retune_cascade_can_hold_every_set_to_the_same_counters(self):
        # Mega Drive's clocks: free counters pick C 10 and 11 for the fast output.
        ntsc, pal = (53_693_175.0, 107_386_350.0), (53_203_424.0, 106_406_848.0)
        free = CALC.best_retune_cascade((ntsc, pal), mid_divider=2)
        self.assertNotEqual(*(stage["c_divs"] for stage in free["stages"]))
        plan = CALC.best_retune_cascade((ntsc, pal), mid_divider=2, common_c=True)
        self.assertEqual(*(stage["c_divs"] for stage in plan["stages"]))
        self.assertLess(plan["max_err_ppm"], 50.0)
        for stage in plan["stages"]:
            self.assertLessEqual(stage["vco_hz"], CALC.VCO_MAX_SG4_HZ)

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
        plan = CALC.choose_mister_pll_plan((25_000_000.0, 12_500_000.0))
        self.assertEqual(plan["mode"], "single")
        self.assertAlmostEqual(plan["single"]["max_err_ppm"], 0.0, places=9)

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

# SPDX-License-Identifier: GPL-2.0-or-later
"""The DE25 SDRAM timing in RTL matches the cited part table (#2451 S3).

fes_sdram_de25's defaults are parts.toml's de25-board entry, the fitted
IS42VM16320G-6. The RTL cannot read parts.toml, so this keeps the copies
equal, and checks each managed RAM tester model's machine clock against the
part's minimum period at its CAS latency, the PHY's rounded-down period, and
the tester's read window against the part's.
"""
import importlib.util
import re
import shutil
import subprocess
import unittest
from pathlib import Path
from unittest import mock

from scripts.sim_fes_sdram import cas_for, load_parts

ROOT = Path(__file__).resolve().parents[1]
PHY = ROOT / "cores/fes-common/rtl/sdram/fes_sdram_de25.v"
AVALON = ROOT / "cores/fes-common/rtl/sdram/fes_sdram_de25_avalon.v"
TESTER = ROOT / "boards/de25nano/ramtest/managed/fes_de25_ramtest_standard.v"
_spec = importlib.util.spec_from_file_location("test_fes_sdram_de25_ramtest",
                                               ROOT / "boards/de25nano/ramtest_managed/build.py")
RAMTEST = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(RAMTEST)
TIMES = {"T_RCD_PS": "t_rcd_ps", "T_RP_PS": "t_rp_ps", "T_RAS_PS": "t_ras_ps",
         "T_RC_PS": "t_rc_ps", "T_RRD_PS": "t_rrd_ps", "T_WR_PS": "t_wr_ps",
         "T_RFC_PS": "t_rfc_ps", "T_MRD_PS": "t_mrd_ps", "T_MRD_CK": "t_mrd_ck",
         "T_REFI_PS": "refi_ps", "T_INIT_PS": "t_init_ps"}


class FesSdramDe25Test(unittest.TestCase):
    def setUp(self):
        self.parts, self.boards = load_parts()

    def test_phy_defaults_are_the_boards_part(self):
        text = PHY.read_text()
        part = self.parts["de25-board"]
        for name, key in TIMES.items():
            with self.subTest(name=name):
                found = re.search(rf"parameter integer {name} = (\d+),", text)
                self.assertIsNotNone(found)
                self.assertEqual(int(found.group(1)), part[key])

    def test_phy_matches_the_board_and_part_wiring(self):
        text = PHY.read_text()
        board = self.boards["de25-board"]
        part = self.parts["de25-board"]
        self.assertIn(f".CS_COUNT({board['cs_count']}), .CS_BROADCAST({board['cs_broadcast']})", text)
        self.assertIn(f".DQM_ON_ADDR({board['dqm_on_addr']})", text)
        self.assertIn(f".INIT_CKE_LOW({part['init_cke_low']})", text)
        emrs = part["emrs"]
        self.assertIn(f".EMRS(1), .EMRS_BA(2'b{emrs['ba']:02b}), .EMRS_VALUE(13'd{emrs['value']})", text)

    def test_every_tester_model_is_inside_the_part(self):
        """Each RAM tester model's rate admits its CAS latency, its machine clock is the controller's
        period, and its power-up wait meets the part's."""
        part = self.parts["de25-board"]
        for model in RAMTEST.MODELS:
            with self.subTest(model=model):
                entry = RAMTEST.CLOCKS.MODEL_CLOCKS[model]
                timing = RAMTEST.sdram_timing(model)
                self.assertEqual(timing["clk_ps"], 10**12 // entry["hz"])
                self.assertGreaterEqual(timing["clk_ps"], part["tck_min_ps"][str(timing["cas"])])
                self.assertGreaterEqual(timing["powerup_cycles"] * timing["clk_ps"], part["t_init_ps"])
                header = RAMTEST.sdram_header(model).decode()
                for name in ("clk_ps", "cas", "capture_ps", "powerup_cycles"):
                    self.assertIn(f"`define FES_RAMTEST_SDRAM_{name.upper()} {timing[name]}\n", header)
                constraints = RAMTEST.sdram_constraints(model).decode()
                if "sweep" in entry:
                    # A sweep model measures its read window: only its read inputs are exempt,
                    # its handoff into the machine clock is held to half a clock.
                    sweep = entry["sweep"]
                    self.assertIn(f"`define FES_RAMTEST_SWEEP_PHASE_STEPS {sweep['phase_steps']}\n", header)
                    # One step a VCO period: the capture counter's C, coprime with the stepper's move.
                    self.assertTrue(2 <= sweep["phase_steps"] <= 32)
                    # The DQ pins still carry the chip's read window (no missing input
                    # delay), cut into the capture registers alone.
                    self.assertIn(f"-max {RAMTEST.READ_WINDOW_PS[timing['cas']][0] / 1000:.3f} $sdram_data", constraints)
                    self.assertIn(f"-min {RAMTEST.READ_WINDOW_PS[timing['cas']][1] / 1000:.3f} $sdram_data", constraints)
                    self.assertNotIn("set_multicycle_path", constraints)
                    self.assertEqual(constraints.count("set_false_path -from $sdram_data"), 1)
                    self.assertIn(f"set_max_delay -from $sdram_capture -to $sdram_handoff "
                                  f"{timing['clk_ps'] / 2000:.3f}\n", constraints)
                    self.assertEqual(RAMTEST.model_clock(model)["pll_parameters"]["gui_en_hvio_reconf"], "true")
                    continue
                self.assertIn(f"`define FES_RAMTEST_SDRAM_READ_SAMPLE_PS {timing['read_sample_ps']}\n", header)
                self.assertNotIn("FES_RAMTEST_SDRAM_SWEEP", header)
                self.assertIn(f"-max {RAMTEST.READ_WINDOW_PS[timing['cas']][0] / 1000:.3f} $sdram_data", constraints)
                self.assertIn(f"-setup -end {timing['setup_multicycle']} ", constraints)
        self.assertEqual({int(cl): (part["t_ac_ps"][cl], part["t_oh_ps"]) for cl in part["t_ac_ps"]},
                         RAMTEST.READ_WINDOW_PS)
        tester = TESTER.read_text()
        self.assertIn(".CLK_PS(SDRAM_CLK_PS), .CAS(SDRAM_CAS)", tester)
        self.assertIn(".READ_SAMPLE_PS(SDRAM_READ_SAMPLE_PS), .CAPTURE_PS(SDRAM_CAPTURE_PS)", tester)
        # R52, the shipped tester, keeps its power-up wait.
        self.assertEqual(RAMTEST.sdram_timing("sdram")["powerup_cycles"], 10500)

    def test_a_capture_phase_that_is_not_the_samples_is_refused(self):
        entry = dict(RAMTEST.CLOCKS.MODEL_CLOCKS["sdram100c2"])
        for change in ({"capture_ps": entry["capture_ps"] + 1}, {"read_sample_ps": entry["read_sample_ps"] + 1}):
            with self.subTest(change=change), mock.patch.dict(RAMTEST.CLOCKS.MODEL_CLOCKS,
                                                              {"sdram100c2": dict(entry, **change)}):
                with self.assertRaises(ValueError):
                    RAMTEST.sdram_timing("sdram100c2")

    @unittest.skipUnless(shutil.which("verilator"), "verilator is not installed")
    def test_phy_refuses_an_inconsistent_capture(self):
        """The PHY's elaboration guards: a capture phase that is not the sample's, a hop longer than
        half a clock, and a sample before the READ's own word. A consistent pair elaborates."""
        cases = (({"READ_SAMPLE_PS": 17500, "CAPTURE_PS": 2500, "CAS": 2, "CLK_PS": 10000}, None),
                 ({"READ_SAMPLE_PS": 17500, "CAPTURE_PS": 2600, "CAS": 2, "CLK_PS": 10000},
                  "fes_sdram_de25_capture_phase_mismatch"),
                 ({"READ_SAMPLE_PS": 17500, "CAPTURE_PS": 2500, "CAS": 2, "CLK_PS": 10000, "HOP_PS": 6000},
                  "fes_sdram_de25_hop_too_long"),
                 ({"READ_SAMPLE_PS": -25000, "CAPTURE_PS": 0, "CAS": 3, "CLK_PS": 10000},
                  "fes_sdram_de25_capture_before_read"))
        for params, guard in cases:
            with self.subTest(params=params):
                result = subprocess.run(["verilator", "--lint-only", "-Wno-fatal", "--top-module", "fes_sdram_de25",
                                         *(f"-G{k}={v}" for k, v in params.items()),
                                         str(PHY.parent / "fes_sdram.v"), str(PHY)],
                                        capture_output=True, text=True)
                text = result.stdout + result.stderr
                self.assertEqual(result.returncode == 0, guard is None, text)
                if guard:
                    self.assertIn(f"module: '{guard}'", text)

    def test_wrapper_passes_the_power_up_wait_in_clocks(self):
        self.assertIn(".T_INIT_PS(POWERUP_CYCLES * CLK_PS)", AVALON.read_text())


if __name__ == "__main__":
    unittest.main()

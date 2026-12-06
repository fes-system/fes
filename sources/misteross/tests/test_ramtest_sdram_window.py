"""fes.ramtest's nextpnr read-hold gate (#2451 slice 4)."""

import json
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

from scripts import build_fes_ramtest
from scripts import fes_build_common as board
from scripts import ramtest_sdram_window as window


def design(dq=16, forwarder_high="0", forwarder_loc="PIN_AD20"):
    cells = {f"dq{i}": {"type": "MISTRAL_SDRIO", "attributes": {}, "parameters": {}} for i in range(dq)}
    cells["clock_out"] = {"type": "MISTRAL_DDROUT", "attributes": {"LOC": forwarder_loc},
                          "parameters": {"DDR_HIGH": forwarder_high}}
    return {"modules": {"top": {"cells": cells}}}


def read_row(i, hold=0.4, checked=True):
    return {"launch_event": f"negedge {window.MEMORY}", "event": f"posedge {window.CAPTURE}",
            "cell": f"dq{i}", "hold_checked": checked, "hold_slack_ns": hold,
            "setup_checked": True, "setup_slack_ns": -0.7}


def report(rows):
    return {"detailed_net_timings": [{"net": f"SDRAM_DQ[{i}]", "endpoints": [row]}
                                     for i, row in enumerate(rows)]}


class ReadHoldGateTest(unittest.TestCase):
    def test_profile_goes_on_the_forwarder_and_every_dq_pad_only(self):
        source = design()
        source["modules"]["top"]["cells"]["other"] = {"type": "MISTRAL_SDROUT", "attributes": {}}
        out = window.profiled_design(source)
        cells = out["modules"]["top"]["cells"]
        for name in [f"dq{i}" for i in range(16)] + ["clock_out"]:
            self.assertEqual(cells[name]["attributes"]["NEXTPNR_GPIO_TIMING_PROFILE"], window.PROFILE)
            self.assertEqual(cells[name]["attributes"]["BOARD_MODEL_FAR_C"], window.LOAD)
        self.assertNotIn("NEXTPNR_GPIO_TIMING_PROFILE", cells["other"]["attributes"])
        self.assertEqual(source["modules"]["top"]["cells"]["dq0"]["attributes"], {})

    def test_the_addon_is_declared_at_zero_load(self):
        self.assertEqual(window.LOAD, "0P")

    def test_a_design_that_is_not_the_tester_is_refused(self):
        for bad in (design(dq=15), design(forwarder_high="1"), design(forwarder_loc="PIN_W15"), {}):
            with self.subTest(bad=bad), self.assertRaises(window.WindowError):
                window.profiled_design(bad)

    def test_the_read_window_uses_the_declared_flights_on_both_legs(self):
        low, high = window.read_delays((3.084, 6.79))
        self.assertEqual(low, -4.216)
        self.assertEqual(high, 4.19)

    def test_near_zero_negative_hold_minimum_keeps_full_clock_precision(self):
        timing = {"detailed_net_timings": [{"net": "SDRAM_CLK", "endpoints": [
            {"port": "PAD$timing$write$rise$external", "source": {"event": f"negedge {window.MEMORY}"},
             "delay": [3.0846, 6.7899]}]}]}
        c_pad = window.clock_at_pad(timing)
        self.assertEqual(c_pad, (3.0846, 6.7899))

        low, high = window.read_delays(c_pad)
        self.assertEqual(low, -4.216)
        self.assertLessEqual(low, -4.2154)
        self.assertEqual(high, 4.19)
        self.assertIn("-min -4.216", window.read_sdc((low, high)))

    def test_sixteen_checked_non_negative_holds_and_the_same_bitstream_pass(self):
        rows = window.read_rows(report([read_row(i, hold=0.4 + i / 100) for i in range(16)]))
        result = window.verdict(rows, True)
        self.assertEqual(result["result"], "pass")
        self.assertEqual(result["worst_hold_ns"], 0.4)
        self.assertEqual(result["worst_setup_ns_not_gated"], -0.7)

    def test_each_failure_mode_fails(self):
        cases = {
            "negative hold": ([read_row(i, hold=-0.01 if i == 3 else 0.4) for i in range(16)], True),
            "unchecked hold": ([read_row(i, checked=i != 5) for i in range(16)], True),
            "missing read": ([read_row(i) for i in range(15)], True),
            "changed bitstream": ([read_row(i) for i in range(16)], False),
            "NaN hold": ([read_row(i, hold=float("nan") if i == 2 else 0.4) for i in range(16)], True),
            "infinite hold": ([read_row(i, hold=float("inf") if i == 2 else 0.4) for i in range(16)], True),
            "boolean hold": ([read_row(i, hold=True if i == 2 else 0.4) for i in range(16)], True),
        }
        for name, (rows, same) in cases.items():
            with self.subTest(name):
                result = window.verdict(window.read_rows(report(rows)), same)
                self.assertEqual(result["result"], "fail")
                self.assertTrue(result["reasons"])

    def test_setup_is_reported_but_not_gated(self):
        rows = [read_row(i) for i in range(16)]
        self.assertEqual(window.verdict(window.read_rows(report(rows)), True)["result"], "pass")

    def test_the_forwarded_clock_is_read_from_its_rise_endpoint(self):
        good = {"detailed_net_timings": [{"net": "SDRAM_CLK", "endpoints": [
            {"port": "PAD$timing$write$rise$external", "source": {"event": f"negedge {window.MEMORY}"},
             "delay": [3.0844, 6.7899]}]}]}
        self.assertEqual(window.clock_at_pad(good), (3.0844, 6.7899))
        bad = {"detailed_net_timings": [{"net": "SDRAM_CLK", "endpoints": [
            {"port": "PAD$timing$write$rise$external", "source": {"event": f"posedge {window.MEMORY}"},
             "delay": [1, 2]}]}]}
        with self.assertRaises(window.WindowError):
            window.clock_at_pad(bad)

    def test_the_producer_fails_the_build_when_the_gate_fails(self):
        failing = {"result": "fail", "reasons": ["read hold slack -0.256 ns is negative"]}
        with tempfile.TemporaryDirectory() as directory, \
                patch.object(window, "run_gate", return_value=failing), \
                patch.object(board, "_read_json", return_value={}):
            with self.assertRaisesRegex(board.BuildError, "read hold gate failed: read hold slack -0.256"):
                build_fes_ramtest.sdram_read_hold_evidence(Path("nextpnr"), Path(directory), Path(directory),
                                                           output_relative=Path("build/x"), env={})

    def test_the_quartus_window_shares_these_numbers(self):
        from scripts import ramtest_board_timing
        self.assertIs(ramtest_board_timing.DECLARED_FLIGHT_NS, window.DECLARED_FLIGHT_NS)
        self.assertEqual((ramtest_board_timing.T_AC_NS, ramtest_board_timing.T_OH_NS,
                          ramtest_board_timing.T_IS_NS, ramtest_board_timing.T_IH_NS),
                         (window.T_AC_NS, window.T_OH_NS, window.T_IS_NS, window.T_IH_NS))


if __name__ == "__main__":
    unittest.main()

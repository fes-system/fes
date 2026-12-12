# SPDX-License-Identifier: MIT
"""Structural checks for scheduling a single 286 transition."""

from copy import deepcopy
import unittest
from scripts.pc286_pipeline import STAGES, schedule, verify_transition


def circuit(levels):
    # A feedback chain with a reconvergent short path. Bit 90 appears
    # only in a pin list, guarding the allocation of new signal IDs.
    cells = {"q": {"type": "$_DFF_P_", "port_directions": {},
                   "connections": {"C": [2], "D": [3 + levels], "Q": [3]}}}
    for i in range(levels):
        cells[str(i)] = {"type": "$lut", "parameters": {"LUT": "0010"},
                         "connections": {"A": [3 + i, 90], "Y": [4 + i]}}
    return {"ports": {"clk": {"direction": "input", "bits": [2]},
                      "out": {"direction": "output", "bits": [3]}},
            "cells": cells, "netnames": {}}


class Schedule(unittest.TestCase):
    def test_unroll_checks_the_actual_commit_edge_and_logic(self):
        source = circuit(28)
        staged = deepcopy(source)
        schedule(staged)
        verify_transition(source, staged)
        for fault in ("late", "enable", "input", "table"):
            bad = deepcopy(staged)
            cells = bad["cells"]
            state = cells["q"]["connections"]
            if fault == "late":
                # One more register would expose an arbitrary initial
                # value on a path that already uses all six cuts.
                cells["late"] = {"type": "$_DFF_P_",
                                 "connections": {"C": [2], "D": state["D"], "Q": [200]}}
                state["D"] = [200]
            elif fault == "enable":
                state["E"] = [90]
            elif fault == "input":
                cells["8"]["connections"]["A"].reverse()
            else:
                cells["8"]["parameters"]["LUT"] = "0100"
            with self.subTest(fault=fault), self.assertRaises(ValueError):
                verify_transition(source, bad)

    def test_longest_path_is_bounded_and_only_state_is_enabled(self):
        for levels in (1, 7, 27, 28, 29):
            with self.subTest(levels=levels):
                mod = circuit(levels)
                cells = mod["cells"]
                if levels > 7:
                    cells[str(levels - 1)]["connections"]["A"].append(4)
                schedule(mod)
                commit = mod["ports"]["commit"]["bits"]
                self.assertEqual(commit, [91])
                self.assertEqual(cells["q"]["type"], "$_DFFE_PP_")
                self.assertEqual(cells["q"]["connections"]["E"], commit)
                cuts = {}
                for cell in cells.values():
                    if cell["type"] == "$_DFF_P_":
                        pins = cell["connections"]
                        self.assertEqual(pins["C"], [2])
                        cuts[pins["Q"][0]] = pins["D"][0]
                chain = [cells[str(i)]["connections"]["A"][0] for i in range(levels)]
                self.assertLess(sum(bit in cuts for bit in chain), STAGES)
                for i in range(levels):
                    pins = cells[str(i)]["connections"]
                    self.assertEqual([cuts.get(bit, bit) for bit in pins["A"]][:2], [3 + i, 90])
                if levels > 7:
                    self.assertEqual(cuts[cells[str(levels - 1)]["connections"]["A"][-1]], 4)

    def test_bad_clock_hidden_state_and_delayed_output_are_rejected(self):
        for fault in ("clock", "type", "output"):
            mod = circuit(28)
            if fault == "clock":
                mod["cells"]["q"]["connections"]["C"] = [91]
            elif fault == "type":
                mod["cells"]["q"]["type"] = "$_DFFE_PP_"
            else:
                mod["ports"]["out"]["bits"] = [31]
            with self.subTest(fault=fault), self.assertRaises(ValueError):
                schedule(mod)

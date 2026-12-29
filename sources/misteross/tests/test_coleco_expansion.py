"""Only the dedicated buffer of a known boundary flip-flop passes a frozen socket."""

import json
import unittest

from scripts import coleco_expansion


def route_through_fixture(name="anchor", *, ff_bel="MISTRAL_FF.24.4.56",
                          buffer_bel="MISTRAL_COMB.24.4.54", pin="F0"):
    return {"cells": {
        name: {"type": "MISTRAL_FF", "attributes": {"NEXTPNR_BEL": ff_bel},
               "connections": {"CLK": [2107], "DATAIN": [10002], "Q": [10003]}},
        name + "$ROUTETHRU": {
            "type": "MISTRAL_BUF", "parameters": {},
            "attributes": {"NEXTPNR_BEL": buffer_bel, "FES_PINMAP_V1": json.dumps({
                "count": 2, "pins": {"A": [0, pin], "Q": [0, "COMBOUT"]}}).encode().hex()},
            "connections": {"A": [10001], "Q": [10002]},
            "port_directions": {"A": "input", "Q": "output"}},
        "ground": {"type": "MISTRAL_CONST", "connections": {"Q": [10001]}},
    }, "netnames": {
        "system_clock.clocks[0]": {"bits": [2107], "attributes": {
            "ROUTING": "frozen clock route"}},
        "ground": {"bits": [10001], "attributes": {"ROUTING": "frozen shared constant"}},
        name + "$ROUTETHRU$conn$Q": {"bits": [10002], "attributes": {
            "ROUTING": "WIRE.24.4.FFIN[36];WIRE.24.4.COMBOUT[18].WIRE.24.4.FFIN[36];1;"
                       "WIRE.24.4.COMBOUT[18];;1"}},
    }}


class BoundaryRouteThroughTest(unittest.TestCase):
    def test_matching_comb_halves_and_mlab_buffers(self):
        for ff_bel, buffer_bel, pin in (
                ("MISTRAL_FF.24.4.56", "MISTRAL_COMB.24.4.54", "F0"),
                ("MISTRAL_FF.24.4.58", "MISTRAL_COMB.24.4.55", "F1"),
                ("MISTRAL_FF.28.23.56", "MISTRAL_MCOMB.28.23.54", "F0")):
            with self.subTest(ff_bel=ff_bel):
                top = route_through_fixture(ff_bel=ff_bel, buffer_bel=buffer_bel, pin=pin)
                self.assertEqual(coleco_expansion.boundary_route_through_cells(
                    top, {"anchor": ff_bel}), {"anchor$ROUTETHRU"})

    def test_compiler_pin_selects_the_exact_legacy_or_remapped_input(self):
        cases = (
            (coleco_expansion.NEXTPNR_PRE_ROUTETHRU_REMAP,
             "MISTRAL_FF.24.4.56", "C", coleco_expansion.NEXTPNR_ROUTETHRU_REMAP),
            (coleco_expansion.NEXTPNR_PRE_ROUTETHRU_REMAP,
             "MISTRAL_FF.24.4.58", "D", coleco_expansion.NEXTPNR_ROUTETHRU_REMAP),
            (coleco_expansion.NEXTPNR_ROUTETHRU_REMAP,
             "MISTRAL_FF.24.4.56", "F0", coleco_expansion.NEXTPNR_PRE_ROUTETHRU_REMAP),
            (coleco_expansion.NEXTPNR_ROUTETHRU_REMAP,
             "MISTRAL_FF.24.4.58", "F1", coleco_expansion.NEXTPNR_PRE_ROUTETHRU_REMAP),
            (coleco_expansion.NEXTPNR_CARRY_PINS,
             "MISTRAL_FF.24.4.56", "F0", coleco_expansion.NEXTPNR_PRE_ROUTETHRU_REMAP),
            (coleco_expansion.NEXTPNR_CARRY_PINS,
             "MISTRAL_FF.24.4.58", "F1", coleco_expansion.NEXTPNR_PRE_ROUTETHRU_REMAP),
            (coleco_expansion.NEXTPNR_MAIN_BEC82E36,
             "MISTRAL_FF.24.4.56", "F0", coleco_expansion.NEXTPNR_PRE_ROUTETHRU_REMAP),
            (coleco_expansion.NEXTPNR_MAIN_BEC82E36,
             "MISTRAL_FF.24.4.58", "F1", coleco_expansion.NEXTPNR_PRE_ROUTETHRU_REMAP),
        )
        for commit, ff_bel, input_pin, wrong_commit in cases:
            with self.subTest(commit=commit, ff_bel=ff_bel):
                half = 0 if ff_bel.endswith(".56") else 1
                buffer_bel = "MISTRAL_COMB.24.4." + ("54" if half == 0 else "55")
                top = route_through_fixture(ff_bel=ff_bel, buffer_bel=buffer_bel,
                                            pin=input_pin)
                self.assertEqual(coleco_expansion.boundary_route_through_cells(
                    top, {"anchor": ff_bel}, nextpnr_commit=commit), {"anchor$ROUTETHRU"})
                with self.assertRaisesRegex(ValueError, "pin map changed"):
                    coleco_expansion.boundary_route_through_cells(
                        top, {"anchor": ff_bel}, nextpnr_commit=wrong_commit)

    def test_older_snapshot_without_buffer_is_accepted(self):
        top = route_through_fixture()
        del top["cells"]["anchor$ROUTETHRU"]
        top["cells"]["anchor"]["connections"]["DATAIN"] = ["0"]
        bels = {"anchor": "MISTRAL_FF.24.4.56"}
        self.assertEqual(coleco_expansion.boundary_route_through_cells(top, bels), set())
        for q in ([10003], [], None):
            if q is None:
                del top["cells"]["anchor"]["connections"]["Q"]
            else:
                top["cells"]["anchor"]["connections"]["Q"] = q
            self.assertIsNone(coleco_expansion.validate_clock_anchors(top, bels))

    def test_route_through_rejects_malformed_cell_and_connections(self):
        mutations = (
            (("type",), "MISTRAL_ALUT1"),
            (("parameters",), {"LUT": "10"}),
            (("attributes", "NEXTPNR_BEL"), "MISTRAL_COMB.25.4.54"),
            (("attributes", "NEXTPNR_BEL"), "MISTRAL_COMB.24.5.54"),
            (("attributes", "NEXTPNR_BEL"), "MISTRAL_COMB.24.4.55"),
            (("port_directions", "A"), "output"),
            (("connections", "A"), []),
            (("connections", "A"), [True]),
            (("connections", "A"), [10001, 10004]),
            (("connections", "A"), [10002]),
            (("connections", "Q"), [10004]),
            (("connections", "Q"), 10002),
            (("connections", "extra"), [10004]),
            (("attributes", "FES_PINMAP_V1"), "not hex"),
        )
        for path, value in mutations:
            with self.subTest(path=path, value=value):
                top = route_through_fixture()
                target = top["cells"]["anchor$ROUTETHRU"]
                for key in path[:-1]:
                    target = target[key]
                target[path[-1]] = value
                with self.assertRaises(ValueError):
                    coleco_expansion.boundary_route_through_cells(
                        top, {"anchor": "MISTRAL_FF.24.4.56"})

    def test_route_through_rejects_changed_pin_map(self):
        for mapping in (
                {"count": 2, "pins": {"A": [0, "C"], "Q": [0, "COMBOUT"]}},
                {"count": 2, "pins": {"A": [0, "D"], "Q": [0, "COMBOUT"]}},
                {"count": 2, "pins": {"A": [False, "F0"], "Q": [0, "COMBOUT"]}},
                {"count": 2, "pins": {"A": [0, "F0"], "Q": [0, "Q"]}},
                {"count": 3, "pins": {"A": [0, "F0"], "Q": [0, "COMBOUT"]}},
                {"count": 2, "pins": {"A": [0, "F0"], "Q": [0, "COMBOUT"]}, "extra": 1}):
            with self.subTest(mapping=mapping):
                top = route_through_fixture()
                top["cells"]["anchor$ROUTETHRU"]["attributes"]["FES_PINMAP_V1"] = \
                    json.dumps(mapping).encode().hex()
                with self.assertRaisesRegex(ValueError, "pin map"):
                    coleco_expansion.boundary_route_through_cells(
                        top, {"anchor": "MISTRAL_FF.24.4.56"})

    def test_shared_buffer_output_cannot_be_admitted(self):
        for endpoint in ("sink", "driver", "top-input", "top-output"):
            with self.subTest(endpoint=endpoint):
                top = route_through_fixture()
                if endpoint.startswith("top-"):
                    top["ports"] = {"shared": {"direction": endpoint.removeprefix("top-"),
                                                "bits": [10002]}}
                else:
                    top["cells"]["shared"] = {"connections": {
                        "D" if endpoint == "sink" else "Q": [10002]}}
                with self.assertRaisesRegex(ValueError, "not dedicated"):
                    coleco_expansion.boundary_route_through_cells(
                        top, {"anchor": "MISTRAL_FF.24.4.56"})

    def test_clock_anchor_rejects_live_output(self):
        for endpoint in ("cell", "top"):
            with self.subTest(endpoint=endpoint):
                top = route_through_fixture()
                if endpoint == "cell":
                    top["cells"]["consumer"] = {"connections": {"D": [10003]}}
                else:
                    top["ports"] = {"output": {"direction": "output", "bits": [10003]}}
                before = json.loads(json.dumps(top))
                with self.assertRaisesRegex(ValueError, "anchor output"):
                    coleco_expansion.validate_clock_anchors(top, {"anchor": "MISTRAL_FF.24.4.56"})
                self.assertEqual(top, before)

    def test_anchor_validation_retains_pair_and_all_net_records(self):
        top = route_through_fixture()
        top["netnames"]["another_stub_alias"] = {"bits": [10002]}
        top["netnames"]["packed_alias"] = {"bits": [10004, 10002]}
        before = json.loads(json.dumps(top))
        self.assertIsNone(coleco_expansion.validate_clock_anchors(
            top, {"anchor": "MISTRAL_FF.24.4.56"}))
        self.assertEqual(top, before)


if __name__ == "__main__":
    unittest.main()

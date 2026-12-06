"""The OSS RAM Tester must seal only with every SDRAM register in its pad."""

import copy
import json
from pathlib import Path
import unittest

from scripts import build_fes_ramtest as producer


# Minimized SDRAM ports and pad cells from a nextpnr pack of the RAM Tester's
# synthesis with cores/fes-ramtest/constraints.qsf and sdram-pads.qsf; other cells, attributes
# and routing metadata are omitted.
FIXTURE = Path(__file__).parent / "fixtures" / "ramtest-sdram-pads.json"
OUTPUTS = ({f"SDRAM_A[{i}]" for i in range(13)} | {f"SDRAM_BA[{i}]" for i in range(2)} |
           {"SDRAM_CKE", "SDRAM_nCS", "SDRAM_nRAS", "SDRAM_nCAS", "SDRAM_nWE", "SDRAM_DQML", "SDRAM_DQMH"})
DQ = {f"SDRAM_DQ[{i}]" for i in range(16)}


class SDRAMPadRegistersTest(unittest.TestCase):
    def setUp(self):
        self.design = json.loads(FIXTURE.read_text())
        self.top = self.design["modules"]["top"]

    def check(self):
        return producer.sdram_pad_register_evidence(self.design)

    def dq_cell(self):
        return next(c for c in self.top["cells"].values() if c["type"] == "MISTRAL_SDRIO")

    def test_every_sdram_pin_has_its_registers_packed(self):
        evidence = self.check()
        self.assertEqual((evidence["count"], evidence["outputs"], evidence["dq"]), (38, 22, 16))
        self.assertEqual(set(evidence["pads"]), OUTPUTS | DQ)

    def test_each_missing_or_unregistered_pad_fails_even_with_an_extra_cell(self):
        original = copy.deepcopy(self.design)
        for name, cell in original["modules"]["top"]["cells"].items():
            with self.subTest(cell=name):
                self.design = copy.deepcopy(original)
                cells = self.design["modules"]["top"]["cells"]
                registered = cell["type"]
                cells[name]["type"] = "MISTRAL_IO" if registered == "MISTRAL_SDRIO" else "MISTRAL_OB"
                # A count alone must not let an unrelated register stand in
                # for the missing one at the target pad.
                cells["unrelated"] = {"type": registered, "port_directions": {"PAD": "output"},
                                      "connections": {"PAD": [900000]}}
                with self.assertRaises(producer.board.BuildError):
                    self.check()

    def test_each_dq_register_must_be_packed(self):
        for register in ("IOREG_IN", "IOREG_OUT", "IOREG_OE"):
            for value in ("0" * 32, None, "", "2"):
                with self.subTest(register=register, value=value):
                    self.setUp()
                    parameters = self.dq_cell()["parameters"]
                    if value is None:
                        del parameters[register]
                    else:
                        parameters[register] = value
                    with self.assertRaisesRegex(producer.board.BuildError, register):
                        self.check()

    def test_capture_clock_must_be_one_clock_apart_from_the_memory_clock(self):
        cell = self.dq_cell()
        cell["connections"]["CLKIN"] = list(cell["connections"]["CLK"])
        with self.assertRaisesRegex(producer.board.BuildError, "capture clock"):
            self.check()
        self.setUp()
        self.dq_cell()["connections"]["CLKIN"] = [987654]
        with self.assertRaisesRegex(producer.board.BuildError, "capture clock"):
            self.check()
        self.setUp()
        self.dq_cell()["connections"]["CLK"] = [987654]
        with self.assertRaisesRegex(producer.board.BuildError, "share one clock"):
            self.check()

    def test_duplicate_driver_and_aliased_pads_fail(self):
        cells = self.top["cells"]
        name = next(iter(cells))
        cells["duplicate"] = copy.deepcopy(cells[name])
        with self.assertRaisesRegex(producer.board.BuildError, "one routed pad driver"):
            self.check()
        del cells["duplicate"]
        self.top["ports"]["SDRAM_A"]["bits"][1] = self.top["ports"]["SDRAM_A"]["bits"][0]
        with self.assertRaisesRegex(producer.board.BuildError, "pads share net"):
            self.check()

    def test_wrong_pad_missing_clock_and_invalid_ports_fail(self):
        original = copy.deepcopy(self.design)
        for corruption in ("wrong_pad", "missing_clock", "missing_oe", "missing_port", "constant",
                           "wrong_direction", "dq_as_output"):
            with self.subTest(corruption=corruption):
                self.design = copy.deepcopy(original)
                top = self.design["modules"]["top"]
                cell = top["cells"]["SDRAM_nWE_MISTRAL_OB_PAD"]
                dq = next(c for c in top["cells"].values() if c["type"] == "MISTRAL_SDRIO")
                if corruption == "wrong_pad":
                    cell["connections"]["PAD"] = [999999]
                elif corruption == "missing_clock":
                    cell["connections"]["CLK"] = []
                elif corruption == "missing_oe":
                    dq["connections"]["OE"] = []
                elif corruption == "missing_port":
                    del top["ports"]["SDRAM_DQMH"]
                elif corruption == "constant":
                    top["ports"]["SDRAM_nWE"]["bits"] = ["0"]
                elif corruption == "wrong_direction":
                    cell["port_directions"]["PAD"] = "inout"
                else:
                    top["ports"]["SDRAM_DQ"]["direction"] = "output"
                with self.assertRaises(producer.board.BuildError):
                    self.check()

    def test_the_pad_overlay_follows_the_shared_pin_file(self):
        # PC/XT reads constraints.qsf too, so the tester's pad registers live
        # in its own overlay, which must come last to override DQML/DQMH.
        root = producer.ROOT
        shared = (root / producer.QSF).read_text()
        pads = (root / producer.PAD_QSF).read_text()
        self.assertNotIn("FAST_INPUT_REGISTER ON -to SDRAM_DQ", shared)
        self.assertIn("FAST_OUTPUT_REGISTER OFF -to SDRAM_DQML", shared)
        combined = producer.project_qsf(root)
        self.assertTrue(combined.startswith(shared) and combined.endswith(pads))
        self.assertIn(producer.PAD_QSF, producer.inputs_for())

    def test_malformed_design_fails_closed(self):
        for value in ({}, {"modules": None}, {"modules": {"top": {}}}):
            with self.subTest(value=value), self.assertRaises(producer.board.BuildError):
                producer.sdram_pad_register_evidence(value)


if __name__ == "__main__":
    unittest.main()

"""The pc386 board's generated response FIFO storage derivation."""
from pathlib import Path
import importlib.util
import json
import sys
import tempfile
import types
import unittest

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT))
SPEC = importlib.util.spec_from_file_location("de25_pc386_response_fifo", ROOT / "boards/de25nano/pc386/build.py")
pc386 = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(pc386)

AXI = """module top ();
\tsome_agent #(
\t\t.USE_MEMORY_BLOCKS           (0)
\t) another_agent (
\t\t.clk (clk)
\t);
\tqsys_top_axi_slave_ni #(
\t\t.ST_DATA_W                   (294),
\t\t.WRITE_ACCEPTANCE_CAPABILITY (16),
\t\t.READ_ACCEPTANCE_CAPABILITY  (16),
\t\t.USE_MEMORY_BLOCKS           (0),
\t\t.SYNC_RESET                  (1)
\t) subsys_hps_f2sdram_adapter_axi4_sub_agent (
\t\t.aclk (clk)
\t);
endmodule
"""
AVALON = """module periph ();
\tsc_fifo #(
\t\t.SYMBOLS_PER_BEAT    (1),
\t\t.BITS_PER_SYMBOL     (274),
\t\t.FIFO_DEPTH          (193),
\t\t.USE_PACKETS         (1),
\t\t.EMPTY_LATENCY       (1),
\t\t.USE_MEMORY_BLOCKS   (0),
\t\t.USE_STORE_FORWARD   (0),
\t\t.MEM_TYPE            ("M20K"),
\t\t.SYNC_RESET          (1)
\t) fes_mem_cdc_s0_agent_rsp_fifo (
\t\t.clk (clk)
\t);
endmodule
"""
NAMES = ("qsys_top/altera_mm_interconnect_1920/synth/qsys_top_altera_mm_interconnect_1920_a.v",
         "peripheral_subsys/peripheral_subsys/altera_mm_interconnect_1920/synth/peripheral_subsys_altera_mm_interconnect_1920_b.v")
SIM_FIFO_NAME = (
    "qsys_top/altera_merlin_axi_slave_ni_19135/synth/"
    "qsys_top_altera_merlin_axi_slave_ni_19135_4abusly.sv")
SIM_FIFO = """module qsys_top_altera_merlin_axi_slave_ni_19135_4abusly #(
    parameter EMPTY_LATENCY = 1
) ();
generate
   if (ENABLE_OOO == 0) begin
    //altera_avalon_sc_fifo #(
    qsys_top_altera_merlin_axi_slave_ni_altera_avalon_sc_fifo_19135_sn7i57q #(
        .SYMBOLS_PER_BEAT    (1),
        .BITS_PER_SYMBOL     (ST_DATA_W + 1),
        .FIFO_DEPTH          (WRITE_ACCEPTANCE_CAPABILITY),
        .CHANNEL_WIDTH       (0),
        .ERROR_WIDTH         (0),
        .USE_PACKETS         (0),
        .USE_FILL_LEVEL      (0),
        .EMPTY_LATENCY       (EMPTY_LATENCY),
        .USE_MEMORY_BLOCKS   (USE_MEMORY_BLOCKS),
        .USE_STORE_FORWARD   (0),
        .USE_ALMOST_FULL_IF  (0),
        .USE_ALMOST_EMPTY_IF (0),
        .MEM_TYPE            ("AUTO"),
        .SYNC_RESET          (SYNC_RESET)
    ) write_rsp_fifo (
        .clk               (aclk),
        .reset             (areset),
        .in_data            (write_rsp_fifo_indata),
        .in_valid           (write_rsp_fifo_invalid),
        .in_ready           (write_rsp_fifo_inready),
        .out_data           (write_rsp_fifo_outdata),
        .out_valid          (write_rsp_fifo_outvalid),
        .out_ready          (write_rsp_fifo_outready)
    );
   end
endgenerate
endmodule
"""


class ResponseFifoStorage(unittest.TestCase):
    def project(self, axi=AXI, avalon=AVALON):
        directory = Path(self.enterContext(tempfile.TemporaryDirectory()))
        for name, text in zip(NAMES, (axi, avalon)):
            path = directory / "project" / name
            path.parent.mkdir(parents=True)
            path.write_text(text)
        fifo = directory / "project" / SIM_FIFO_NAME
        fifo.parent.mkdir(parents=True, exist_ok=True)
        fifo.write_text(SIM_FIFO)
        return directory

    def test_only_the_named_instances_switch_changes(self):
        for (_, instance, expected), text in zip(pc386.RESPONSE_FIFO_SITES, (AXI, AVALON)):
            changed = pc386.response_fifo_memory(text, instance, expected)
            before, after = text.splitlines(), changed.splitlines()
            differing = [(a, b) for a, b in zip(before, after) if a != b]
            self.assertEqual(len(before), len(after))
            self.assertEqual(len(differing), 1)
            self.assertEqual(differing[0][0].replace("(0)", "(1)"), differing[0][1])
            self.assertIn("USE_MEMORY_BLOCKS", differing[0][0])
        # The other agent in the same file keeps register storage.
        self.assertIn(".USE_MEMORY_BLOCKS           (0)\n\t) another_agent", pc386.response_fifo_memory(
            AXI, pc386.RESPONSE_FIFO_SITES[0][1], pc386.RESPONSE_FIFO_SITES[0][2]))

    def test_a_different_shape_is_refused(self):
        _, instance, expected = pc386.RESPONSE_FIFO_SITES[1]
        for old, new in ((".SYMBOLS_PER_BEAT    (1)", ".SYMBOLS_PER_BEAT    (2)"),
                         (".FIFO_DEPTH          (193)", ".FIFO_DEPTH          (65)"),
                         (".EMPTY_LATENCY       (1)", ".EMPTY_LATENCY       (0)"),
                         (".USE_MEMORY_BLOCKS   (0)", ".USE_MEMORY_BLOCKS   (1)"),
                         ("fes_mem_cdc_s0_agent_rsp_fifo", "fes_mem_cdc_s0_agent_rdata_fifo")):
            with self.subTest(old=old), self.assertRaises(ValueError):
                pc386.response_fifo_memory(AVALON.replace(old, new), instance, expected)
        with self.assertRaises(ValueError):
            pc386.response_fifo_memory(AVALON + AVALON, instance, expected)

    def test_generated_f2sdram_fifo_shape_matches_the_simulation_model(self):
        directory = self.project()
        self.assertEqual(pc386.verify_response_fifo_sim_shape(directory / "project"),
                         pc386.RESPONSE_FIFO_SIM_SHAPES["f2sdram_write"])
        for old, new in ((".BITS_PER_SYMBOL     (ST_DATA_W + 1)", ".BITS_PER_SYMBOL     (ST_DATA_W + 2)"),
                         (".FIFO_DEPTH          (WRITE_ACCEPTANCE_CAPABILITY)", ".FIFO_DEPTH          (8)"),
                         (".USE_PACKETS         (0)", ".USE_PACKETS         (1)"),
                         (".EMPTY_LATENCY       (EMPTY_LATENCY)", ".EMPTY_LATENCY       (0)")):
            directory = self.project()
            fifo = directory / "project" / SIM_FIFO_NAME
            fifo.write_text(SIM_FIFO.replace(old, new))
            with self.subTest(old=old), self.assertRaisesRegex(ValueError, "shape differs"):
                pc386.verify_response_fifo_sim_shape(directory / "project")

    def test_simulation_benches_use_the_guarded_fifo_shapes(self):
        simulation_path = ROOT / "boards/de25nano/machine/response_fifo_sim.py"
        spec = importlib.util.spec_from_file_location("de25_response_fifo_sim_test", simulation_path)
        simulation = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(simulation)
        self.assertEqual(simulation.MODELED_SHAPES, pc386.RESPONSE_FIFO_SIM_SHAPES)
        pair, model = simulation.rendered_benchmarks()
        for shape in pc386.RESPONSE_FIFO_SIM_SHAPES.values():
            total_width = int(shape["SYMBOLS_PER_BEAT"]) * int(shape["BITS_PER_SYMBOL"])
            for bench in (pair, model):
                self.assertIn(f".B({shape['BITS_PER_SYMBOL']})", bench)
                self.assertIn(f".S({shape['SYMBOLS_PER_BEAT']})", bench)
                self.assertIn(f".D({shape['FIFO_DEPTH']})", bench)
                self.assertIn(f".PK({shape['USE_PACKETS']})", bench)
                self.assertIn(f".L({shape['EMPTY_LATENCY']})", bench)
                self.assertIn(f".W({total_width})", bench)
        results = ["RESULT pair writes 1000000 reads 1000000 full 100000 errors 0"]
        for shape in pc386.RESPONSE_FIFO_SIM_SHAPES.values():
            width = int(shape["SYMBOLS_PER_BEAT"]) * int(shape["BITS_PER_SYMBOL"])
            for mode in (0, 1):
                results.append(
                    f"RESULT model W {width} B {shape['BITS_PER_SYMBOL']} S {shape['SYMBOLS_PER_BEAT']} "
                    f"D {shape['FIFO_DEPTH']} C {shape['CHANNEL_WIDTH']} E {shape['ERROR_WIDTH']} "
                    f"PK {shape['USE_PACKETS']} F {shape['USE_FILL_LEVEL']} L {shape['EMPTY_LATENCY']} "
                    f"SF {shape['USE_STORE_FORWARD']} R {shape['SYNC_RESET']} M {mode} "
                    f"writes 1000000 reads 1000000 held {shape['FIFO_DEPTH']} latency1 1 other 0 errors 0")
        simulation.check(results)
        wrong_shape = results.copy()
        wrong_shape[1] = wrong_shape[1].replace("W 295", "W 294", 1)
        with self.assertRaisesRegex(ValueError, "generated model shapes"):
            simulation.check(wrong_shape)

    def test_apply_retains_the_generated_files_and_verify_reproduces_them(self):
        directory = self.project()
        receipt = pc386.apply_response_fifo_storage(directory)
        self.assertEqual(receipt["policy"], pc386.RESPONSE_FIFO_STORAGE)
        self.assertEqual(sorted(receipt["files"]), sorted(NAMES))
        for name, text in zip(NAMES, (AXI, AVALON)):
            self.assertEqual((directory / "response-fifo-originals" / name).read_text(), text)
            self.assertEqual((directory / "project" / name).read_text().count("(1)\n"), text.count("(1)\n"))
            self.assertNotEqual((directory / "project" / name).read_text(), text)
        self.assertEqual(pc386.verify_response_fifo_storage(directory), receipt)
        self.assertEqual(json.loads((directory / "response-fifo-storage.json").read_text()), receipt)
        with self.assertRaises(FileExistsError):
            pc386.apply_response_fifo_storage(directory)

    def test_registered_generation_applies_and_records_the_pc386_receipt(self):
        output = Path(self.enterContext(tempfile.TemporaryDirectory()))
        directory = output / "combined/hps"
        (directory / "generation.json").parent.mkdir(parents=True)
        (directory / "generation.json").write_text(json.dumps({"machine": {"generated": True}}))
        for name, text in zip(NAMES, (AXI, AVALON)):
            path = directory / "project" / name
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_text(text)
        fifo = directory / "project" / SIM_FIFO_NAME
        fifo.parent.mkdir(parents=True, exist_ok=True)
        fifo.write_text(SIM_FIFO)
        registered = pc386.RegisteredBoard(types.SimpleNamespace(generate=lambda *args: None))
        registered.generate(None, output, None, None, None, None, None, None)
        receipt = pc386.verify_response_fifo_storage(directory)
        self.assertEqual(json.loads((directory / "generation.json").read_text())[
            pc386.RESPONSE_FIFO_RECEIPT], receipt)
        self.assertEqual(registered.verify_response_fifo_storage(output), receipt)

    def test_verify_refuses_a_changed_project_original_or_receipt(self):
        for target in ("project", "response-fifo-originals"):
            directory = self.project()
            pc386.apply_response_fifo_storage(directory)
            path = directory / target / NAMES[1]
            path.write_text(path.read_text().replace(".clk (clk)", ".clk (other)"))
            with self.subTest(target=target), self.assertRaises(ValueError):
                pc386.verify_response_fifo_storage(directory)
        directory = self.project()
        pc386.apply_response_fifo_storage(directory)
        path = directory / "response-fifo-storage.json"
        path.write_text(path.read_text().replace(pc386.RESPONSE_FIFO_STORAGE, "other"))
        with self.assertRaises(ValueError):
            pc386.verify_response_fifo_storage(directory)
        directory = self.project()
        pc386.apply_response_fifo_storage(directory)
        (directory / "response-fifo-originals/extra.v").write_text("")
        with self.assertRaises(ValueError):
            pc386.verify_response_fifo_storage(directory)

    def test_selection_is_the_specs(self):
        build_source = (ROOT / "boards/de25nano/pc386/build.py").read_text()
        self.assertIn(f'RESPONSE_FIFO_STORAGE = "{pc386.RESPONSE_FIFO_STORAGE}"\n', build_source)
        shared_board = (ROOT / "boards/de25nano/machine/board.py").read_text()
        self.assertNotIn("RESPONSE_FIFO_STORAGE", shared_board)
        self.assertNotIn("response_fifo_memory", shared_board)
        for other in ("pcxt", "atari-st", "spectrum"):
            self.assertNotIn("RESPONSE_FIFO_STORAGE", (ROOT / "boards/de25nano" / other / "build.py").read_text())


if __name__ == "__main__":
    unittest.main()

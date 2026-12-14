"""fes.mister-shell's port reader and board spec, on a small upstream-shaped tree."""
from pathlib import Path
import importlib.util
import sys
import tempfile
import unittest

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[4]


def load():
    spec = importlib.util.spec_from_file_location("de25_mister_shell_build_test", HERE / "build.py")
    module = importlib.util.module_from_spec(spec)
    sys.modules[spec.name] = module
    spec.loader.exec_module(module)
    return module


build = load()

PLL_WRAPPER = """module pll (
\tinput  wire  refclk,
\tinput  wire  rst,
\toutput wire  outclk_0,
\toutput wire  outclk_1,
\toutput wire  locked
);
endmodule
"""
PLL_SETTINGS = """altera_pll #(
\t\t.fractional_vco_multiplier("false"),
\t\t.reference_clock_frequency("50.0 MHz"),
\t\t.number_of_clocks(2),
\t\t.output_clock_frequency0("21.477272 MHz"),
\t\t.phase_shift0("0 ps"),
\t\t.duty_cycle0(50),
\t\t.output_clock_frequency1("42.954545 MHz"),
\t\t.phase_shift1("5820 ps"),
\t\t.duty_cycle1(50)
\t) altera_pll_i ();
"""

# Template_MiSTer's tie-offs of the memories 1.0 holds idle.
TIE_OFFS = ("assign {SDRAM_DQ, SDRAM_A, SDRAM_BA, SDRAM_CLK, SDRAM_CKE, SDRAM_DQML, SDRAM_DQMH, "
            "SDRAM_nWE, SDRAM_nCAS, SDRAM_nRAS, SDRAM_nCS} = 'Z;\n"
            "assign {DDRAM_CLK, DDRAM_BURSTCNT, DDRAM_ADDR, DDRAM_DIN, DDRAM_BE, DDRAM_RD, DDRAM_WE} = '0;\n")


def tree(directory, *, sdc="derive_pll_clocks\nderive_clock_uncertainty\n"):
    root = Path(directory)
    files = {
        "files.qip": "set_global_assignment -name SYSTEMVERILOG_FILE rtl/core.sv\n"
                     "set_global_assignment -name QIP_FILE rtl/more.qip\n"
                     "set_global_assignment -name SDC_FILE Core.sdc\n"
                     "set_global_assignment -name SYSTEMVERILOG_FILE Core.sv\n",
        "rtl/more.qip": "set_global_assignment -name VERILOG_FILE [file join $::quartus(qip_path) cpu.v]\n",
        "rtl/core.sv": "module core; endmodule\n",
        "rtl/cpu.v": "`include \"cpu.vh\"\nmodule cpu; endmodule\n",
        "rtl/cpu.vh": "`define CPU 1\n",
        "rtl/rom.mif": "DEPTH = 1;\n",
        "rtl/unused.txt": "notes\n",
        "Core.sv": "module emu;\n" + TIE_OFFS + "pll pll\n(\n\t.refclk(CLK_50M)\n);\nendmodule\n",
        "Core.sdc": sdc,
        "rtl/pll.v": PLL_WRAPPER,
        "rtl/pll/pll_0002.v": PLL_SETTINGS,
        "sys/sys_top.v": "module sys_top; endmodule\n",
        "releases/Core.rbf": "binary",
    }
    for name, text in files.items():
        path = root / name
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(text)
    return root


def shell_sources():
    return {build.SHELL + name: (ROOT / build.SHELL / name).read_bytes()
            for name in build.LOCAL_FILES if (ROOT / build.SHELL / name).is_file()}


class PortSpecTest(unittest.TestCase):
    def test_stages_listed_hdl_includes_and_data_without_sys_or_pll(self):
        with tempfile.TemporaryDirectory() as directory:
            spec = build.port_spec(tree(directory), "mister.core")
        self.assertEqual({name: kind for name, (kind, _) in spec.port_files.items()}, {
            "Core.sv": "SYSTEM_VERILOG", "rtl/core.sv": "SYSTEM_VERILOG", "rtl/cpu.v": "VERILOG",
            "rtl/cpu.vh": "VERILOG_INCLUDE", "rtl/rom.mif": "OTHER"})
        self.assertIn("port-pll/rtl/pll/pll_0002.v", spec.EXTERNAL_SHA256)
        self.assertEqual(spec.MACHINE_HZ, 50000000)
        self.assertFalse(spec.BOARD_SDRAM)

    def test_pll_request_is_the_cores_altera_pll_as_a_cascaded_iopll(self):
        with tempfile.TemporaryDirectory() as directory:
            spec = build.port_spec(tree(directory), "mister.core")
        self.assertEqual(spec.pll_request["gui_use_coreclk"], "true")
        self.assertEqual(spec.pll_request["gui_number_of_clocks"], "2")
        self.assertEqual(spec.pll_request["gui_output_clock_frequency0"], "21.477272")
        self.assertEqual(spec.pll_request["gui_phase_shift1"], "5820.0")
        self.assertEqual(spec.pll_request["gui_use_locked"], "true")

    def test_refuses_a_port_sdc_that_needs_review(self):
        with tempfile.TemporaryDirectory() as directory:
            root = tree(directory, sdc="set_false_path -to {emu|foo}\n")
            with self.assertRaisesRegex(build.PortSpecError, "need review"):
                build.port_spec(root, "mister.core")

    def test_names_the_generated_core_pll_in_place_of_pll(self):
        with tempfile.TemporaryDirectory() as directory:
            spec = build.port_spec(tree(directory), "mister.core")
        self.assertIn(b"fes_mister_core_pll pll\n(", spec.port_files["Core.sv"][1])
        self.assertEqual(spec.IP_FILES, ("fes_mister_core_pll.ip",))

    def test_refuses_a_port_without_exactly_one_pll_instance(self):
        with tempfile.TemporaryDirectory() as directory:
            root = tree(directory)
            (root / "rtl/core.sv").write_text("module core;\npll second (.refclk());\nendmodule\n")
            with self.assertRaisesRegex(build.PortSpecError, "exactly one instance"):
                build.port_spec(root, "mister.core")

    def test_check_port_lists_every_problem(self):
        with tempfile.TemporaryDirectory() as directory:
            root = tree(directory)
            self.assertEqual(build.check_port(root), [])
            (root / "rtl/core.sv").write_text("module core;\npll second (.refclk());\nendmodule\n")
            (root / "Core.sdc").write_text("set_false_path -from *\n")
            problems = build.check_port(root)
        self.assertEqual(len(problems), 2, problems)
        self.assertTrue(any("exactly one instance" in problem for problem in problems))
        self.assertTrue(any("timing constraints" in problem for problem in problems))

    def test_refuses_a_core_that_uses_sdram_or_ddram(self):
        with tempfile.TemporaryDirectory() as directory:
            root = tree(directory)
            core = root / "Core.sv"
            core.write_text(core.read_text().replace("SDRAM_CLK, ", "").replace(
                "endmodule", "assign SDRAM_CLK = clk; // assign SDRAM_CLK = 0;\nendmodule"))
            problems = build.check_port(root)
            self.assertEqual(len(problems), 1, problems)
            self.assertIn("Core.sv: the core uses SDRAM (SDRAM_CLK not tied off)", problems[0])
            core.write_text("module emu;\npll pll (.refclk(CLK_50M));\nddram ddram (.*);\nendmodule\n")
            problems = build.check_port(root)
        self.assertEqual([p.split(" (")[0] for p in problems],
                         ["Core.sv: the core uses SDRAM", "Core.sv: the core uses DDRAM"])

    def test_a_tie_off_inside_ifdef_does_not_count(self):
        with tempfile.TemporaryDirectory() as directory:
            root = tree(directory)
            core = root / "Core.sv"
            core.write_text(core.read_text().replace(
                TIE_OFFS, "`ifdef UNUSED_MEMORY\n" + TIE_OFFS + "`else\nsdram sdram (.*);\n`endif\n"))
            problems = build.check_port(root)
        self.assertEqual([p.split(" (")[0] for p in problems],
                         ["Core.sv: the core uses SDRAM", "Core.sv: the core uses DDRAM"])

    def test_check_action_reports_problems_and_builds_nothing(self):
        import subprocess
        with tempfile.TemporaryDirectory() as directory:
            root = tree(directory)
            command = [sys.executable, str(HERE / "build.py"), "check", "--port", str(root)]
            accepted = subprocess.run(command, capture_output=True, text=True)
            (root / "Core.sdc").write_text("set_false_path -from *\n")
            refused = subprocess.run(command, capture_output=True, text=True)
        self.assertEqual(accepted.returncode, 0, accepted.stderr)
        self.assertIn("fes.mister-shell 1.0 accepts", accepted.stdout)
        self.assertEqual(refused.returncode, 1)
        self.assertIn("Core.sdc:1: a port's own timing constraints", refused.stderr)

    def test_refuses_a_core_id_outside_mister(self):
        with tempfile.TemporaryDirectory() as directory:
            with self.assertRaises(build.PortSpecError):
                build.port_spec(tree(directory), "fes.core")

    def test_component_lists_every_staged_file_once(self):
        with tempfile.TemporaryDirectory() as directory:
            spec = build.port_spec(tree(directory), "mister.core")
        files, derived = build.component_files(spec, shell_sources())
        tcl = files["fes_de25_mister_shell_hw.tcl"].decode()
        self.assertNotIn(build.PORT_FILES_MARKER, tcl)
        for name in ("port/Core.sv", "port/rtl/cpu.vh", "port/sys/hps_io.sv", "port/sys/emu_ports.vh",
                     "port/build_id.v"):
            self.assertIn(name, files)
            self.assertEqual(tcl.count("add_fileset_file " + name + " "), 1)
        self.assertIn("add_fileset_file port/sys/hps_io.sv SYSTEM_VERILOG", tcl)
        self.assertNotIn("sys_top", tcl)
        self.assertEqual(derived["fes_de25_mister_shell_hw.tcl"]["port_files"], 8)


if __name__ == "__main__":
    unittest.main()

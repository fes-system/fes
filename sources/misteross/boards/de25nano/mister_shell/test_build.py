"""fes.mister-shell's port reader and board spec, on a small upstream-shaped tree."""
from pathlib import Path
import importlib.util
import sys
import tempfile
import unittest
from unittest import mock

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[4]


def load(name="build"):
    spec = importlib.util.spec_from_file_location("de25_mister_shell_" + name + "_test", HERE / f"{name}.py")
    module = importlib.util.module_from_spec(spec)
    sys.modules[spec.name] = module
    spec.loader.exec_module(module)
    return module


build = load()
sys.path.insert(0, str(HERE.parents[2]))
signoff_bases = load("signoff_bases")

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

# Template_MiSTer's tie-offs of SDRAM (offered since 1.1) and DDRAM (held idle).
TIE_OFFS = ("assign {SDRAM_DQ, SDRAM_A, SDRAM_BA, SDRAM_CLK, SDRAM_CKE, SDRAM_DQML, SDRAM_DQMH, "
            "SDRAM_nWE, SDRAM_nCAS, SDRAM_nRAS, SDRAM_nCS} = 'Z;\n"
            "assign {DDRAM_CLK, DDRAM_BURSTCNT, DDRAM_ADDR, DDRAM_DIN, DDRAM_BE, DDRAM_RD, DDRAM_WE} = '0;\n")
# Upstream's SDRAM clock cell, as NES_MiSTer's rtl/sdram.sv has it.
SDRAM_CLOCK_CELL = """altddio_out
#(
\t.extend_oe_disable("OFF"),
\t.intended_device_family("Cyclone V"),
\t.invert_output("OFF"),
\t.lpm_hint("UNUSED"),
\t.lpm_type("altddio_out"),
\t.oe_reg("UNREGISTERED"),
\t.power_up_high("OFF"),
\t.width(1)
)
sdramclk_ddr
(
\t.datain_h(1'b0),
\t.datain_l(1'b1),
\t.outclock(clk),
\t.dataout(SDRAM_CLK),
\t.aclr(1'b0),
\t.aset(1'b0),
\t.oe(1'b1),
\t.outclocken(1'b1),
\t.sclr(1'b0),
\t.sset(1'b0)
);
"""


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
    sources = {path: (ROOT / path).read_bytes() for path in build.SOURCES if (ROOT / path).is_file()}
    return sources


class Repository:
    """build.REPOSITORY swapped for a temporary one holding reviewed port files."""

    def __init__(self, files):
        self.files = files

    def __enter__(self):
        self.directory = tempfile.TemporaryDirectory()
        root = Path(self.directory.name)
        for name, data in self.files.items():
            path = root / name
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_bytes(data.encode() if isinstance(data, str) else data)
        self.saved, build.REPOSITORY = build.REPOSITORY, root
        return root

    def __exit__(self, *exc):
        build.REPOSITORY = self.saved
        self.directory.cleanup()


SDRAM_TABLE = "version = 1\ncas_latency = 2\nread_clock = 3\ncontroller_clock = 0\n"


def sdram_port(directory):
    """tree() with SDRAM driven through upstream's clock cell."""
    root = tree(directory)
    core = root / "Core.sv"
    core.write_text(core.read_text().replace(TIE_OFFS.splitlines(True)[0], ""))
    (root / "rtl/core.sv").write_text("module core;\n" + SDRAM_CLOCK_CELL + "endmodule\n")
    return root


def nes_shaped_port(directory):
    """A port shaped like NES_MiSTer: three outputs from a fractional-K PLL that pll_cfg retunes."""
    root = tree(directory)
    (root / "Core.sv").write_text(
        "module emu;\n" + TIE_OFFS +
        "wire [63:0] reconfig_to_pll, reconfig_from_pll;\n"
        "pll pll (\n\t.refclk(CLK_50M),\n\t.reconfig_to_pll(reconfig_to_pll),\n"
        "\t.reconfig_from_pll(reconfig_from_pll)\n);\n"
        "pll_cfg #(.ENABLE_WAITREQUEST(1)) pll_cfg (\n\t.mgmt_clk(CLK_50M)\n);\nendmodule\n"
    )
    (root / "rtl/pll.v").write_text(
        "module pll (\n\tinput wire refclk,\n\tinput wire rst,\n"
        "\toutput wire outclk_0,\n\toutput wire outclk_1,\n\toutput wire outclk_2,\n"
        "\toutput wire locked,\n"
        "\tinput wire [63:0] reconfig_to_pll,\n\toutput wire [63:0] reconfig_from_pll\n);\nendmodule\n"
    )
    (root / "rtl/pll/pll_0002.v").write_text(
        'altera_pll #(.fractional_vco_multiplier("true"), .k_fractional_division(2537933971), '
        '.reference_clock_frequency("50.0 MHz"), .number_of_clocks(3), '
        '.output_clock_frequency0("85.909088 MHz"), .phase_shift0("0 ps"), .duty_cycle0(50), '
        '.output_clock_frequency1("42.954544 MHz"), .phase_shift1("0 ps"), .duty_cycle1(50), '
        '.output_clock_frequency2("21.477272 MHz"), .phase_shift2("0 ps"), .duty_cycle2(50)) '
        'altera_pll_i ();\n'
    )
    (root / "rtl/pll_cfg.v").write_text("module pll_cfg; endmodule\n")
    (root / "rtl/pll_cfg").mkdir(parents=True, exist_ok=True)
    (root / "rtl/pll_cfg/pll_cfg_0002.v").write_text("altera_pll_reconfig u(); \n")
    return root


def nes_profiles(root):
    import json
    (root / "fes").mkdir(parents=True, exist_ok=True)
    (root / "fes/pll_reconfig_profiles.json").write_text(json.dumps([
        {"k": 2537933971, "targets_hz": [85909088.0, 42954544.0, 21477272.0]},
        {"k": 2201376898, "targets_hz": [53203424.0, 26601712.0, 13300856.0]},
    ]))


class PortSpecTest(unittest.TestCase):
    def test_stages_listed_hdl_includes_and_data_without_sys_or_pll(self):
        with tempfile.TemporaryDirectory() as directory:
            spec = build.port_spec(tree(directory), "mister.core")
        self.assertEqual({name: kind for name, (kind, _) in spec.port_files.items()}, {
            "Core.sv": "SYSTEM_VERILOG", "rtl/core.sv": "SYSTEM_VERILOG", "rtl/cpu.v": "VERILOG",
            "rtl/cpu.vh": "VERILOG_INCLUDE", "rtl/rom.mif": "OTHER"})
        self.assertIn("port-pll/rtl/pll/pll_0002.v", spec.EXTERNAL_SHA256)
        self.assertEqual(spec.MACHINE_HZ, 50000000)
        self.assertTrue(spec.BOARD_SDRAM)
        self.assertEqual(spec.SDRAM_PADS, "bidir")
        self.assertEqual(spec.GUEST_MEMORY, "core-block-ram")
        self.assertEqual(spec.project_files({}), {"rtl/rom.mif": b"DEPTH = 1;\n"})

    def test_pll_request_is_the_cores_altera_pll_as_a_cascaded_iopll(self):
        with tempfile.TemporaryDirectory() as directory:
            spec = build.port_spec(tree(directory), "mister.core", pll_mode="single")
        self.assertEqual(spec.pll_mode, "single")
        self.assertEqual(spec.pll_request["gui_use_coreclk"], "true")
        self.assertEqual(spec.pll_request["gui_number_of_clocks"], "2")
        self.assertEqual(spec.pll_request["gui_output_clock_frequency0"], "21.477272")
        self.assertEqual(spec.pll_request["gui_phase_shift1"], "5820.0")
        self.assertEqual(spec.pll_request["gui_use_locked"], "true")

    def test_appends_a_ports_reviewed_constraints_to_the_shells(self):
        with tempfile.TemporaryDirectory() as directory, tempfile.TemporaryDirectory() as repository:
            reviewed = b'set_false_path -to [get_registers "${base}|emu|core|sync[0]"]\n'
            (Path(repository) / build.PORT_SDC).mkdir(parents=True)
            (Path(repository) / build.PORT_SDC / "mister.core.sdc").write_bytes(reviewed)
            saved, build.REPOSITORY = build.REPOSITORY, Path(repository)
            try:
                spec = build.port_spec(tree(directory), "mister.core")
                other = build.port_spec(tree(Path(directory) / "other"), "mister.other")
            finally:
                build.REPOSITORY = saved
        sources = shell_sources()
        shell = sources[build.SDC]
        combined = spec.sdc_bytes(sources)
        self.assertTrue(combined.startswith(shell))
        self.assertTrue(combined.endswith(b"(config/port-sdc/mister.core.sdc).\n" + reviewed))
        self.assertEqual(other.sdc_bytes(sources), shell)
        self.assertEqual(build.record_parameters(spec)["port_sdc_sha256"], build.sha(reviewed))
        self.assertNotIn("port_sdc_sha256", build.record_parameters(other))

    def test_sdram_probe_constraints_cut_synchronisers_and_time_the_read(self):
        # #433's probe captures SDRAM_DQ on negedge into dq_in. That path stays
        # timed. The port SDC only false-paths the retune synchronisers, and
        # the producer appends it by core id (board.py writes sdc_bytes).
        import subprocess
        spec = build.port_spec(HERE / "sim/sdram_probe", "mister.sdram-probe")
        reviewed = spec.PORT_SDC
        self.assertIsNotNone(reviewed)
        text = reviewed.decode()
        self.assertEqual([line.strip() for line in text.splitlines() if line.strip().startswith("set_")],
                         ["set_false_path -to $first"])
        for banned in ("DRAM_DQ", "dq_in", "probe|status", "set_false_path -from", "set_multicycle_path",
                       "set_clock_groups"):
            self.assertNotIn(banned, text)
        names = ("passed_sync[0]", "retuned_sync[0]", "gate_sync[0]", "locked_50[0]", "good_50[0]", "bad_50[0]",
                 "vlk_sync[0]", "vcb_sync[0]", "vs0_sync[0]", "vs1_sync[0]", "vs2_sync[0]", "vgd_sync[0]",
                 "vbd_sync[0]")
        for name in names:
            self.assertIn(name, text)
        sources = shell_sources()
        combined = spec.sdc_bytes(sources)
        marker = b"# mister.sdram-probe's reviewed constraints (config/port-sdc/mister.sdram-probe.sdc).\n"
        self.assertTrue(combined.startswith(sources[build.SDC]))
        self.assertTrue(combined.endswith(marker + reviewed))
        self.assertEqual(build.record_parameters(spec)["port_sdc_sha256"], build.sha(reviewed))
        harness = r"""
set base {soc_inst|subsys_periph|fes_scanout|fes_scanout}
set ::cuts {}
set ::width 1
proc get_registers {args} {return [lindex $args end]}
proc get_collection_size {collection} {return $::width}
proc set_false_path {args} {lappend ::cuts $args}
"""
        sdc_path = build.REPOSITORY / build.PORT_SDC / "mister.sdram-probe.sdc"
        script = harness + "source {" + str(sdc_path) + "}\nforeach cut $::cuts {puts $cut}\n"

        def run_tcl(body):
            # tclsh reading stdin reports an error and carries on.
            with tempfile.TemporaryDirectory() as directory:
                path = Path(directory) / "check.tcl"
                path.write_text(body)
                return subprocess.run(["tclsh", str(path)], text=True, capture_output=True, timeout=10)

        ran = run_tcl(script)
        self.assertEqual(ran.returncode, 0, ran.stderr)
        prefix = "-to soc_inst|subsys_periph|fes_scanout|fes_scanout|emu|"
        shown = [line.replace("{", "").replace("}", "") for line in ran.stdout.splitlines() if "-to " in line]
        self.assertEqual(shown, [prefix + name for name in names])
        refused = run_tcl(script.replace("set ::width 1", "set ::width 2"))
        self.assertNotEqual(refused.returncode, 0)
        self.assertIn("synchroniser passed_sync[0] changed", refused.stderr)

    def test_refuses_a_linked_reviewed_sdc(self):
        with tempfile.TemporaryDirectory() as repository:
            (Path(repository) / build.PORT_SDC).mkdir(parents=True)
            (Path(repository) / build.PORT_SDC / "mister.core.sdc").symlink_to("/dev/null")
            saved, build.REPOSITORY = build.REPOSITORY, Path(repository)
            try:
                with self.assertRaisesRegex(build.PortSpecError, "is a link"):
                    build.port_sdc("mister.core")
            finally:
                build.REPOSITORY = saved

    def test_refuses_a_port_sdc_that_needs_review(self):
        with tempfile.TemporaryDirectory() as directory:
            root = tree(directory, sdc="set_false_path -to {emu|foo}\n")
            with self.assertRaisesRegex(build.PortSpecError, "need review"):
                build.port_spec(root, "mister.core")

    def test_names_the_generated_core_pll_in_place_of_pll(self):
        with tempfile.TemporaryDirectory() as directory:
            spec = build.port_spec(tree(directory), "mister.core", pll_mode="single")
        self.assertIn(b"fes_mister_core_pll pll\n(", spec.port_files["Core.sv"][1])
        self.assertEqual(spec.IP_FILES, ("fes_mister_core_pll.ip",))

    def test_auto_selects_cascade_for_fractional_clocks_and_stages_cascade_ctrl(self):
        with tempfile.TemporaryDirectory() as directory:
            spec = build.port_spec(tree(directory), "mister.core")
        self.assertEqual(spec.pll_mode, "cascade")
        self.assertEqual(spec.IP_FILES, ("fes_mister_core_pll_s1.ip", "fes_mister_core_pll_s2.ip"))
        self.assertEqual(spec.pll_requests["fes_mister_core_pll_s1"]["gui_enable_upstream_out_clk"], "true")
        self.assertEqual(spec.pll_requests["fes_mister_core_pll_s2"]["gui_enable_permit_cal"], "true")
        files, derived = build.component_files(spec, shell_sources())
        tcl = files["fes_de25_mister_shell_hw.tcl"].decode()
        self.assertIn("port/sys/fes_clock_cascade_ctrl.v", files)
        self.assertIn("port/sys/fes_mister_core_pll.v", files)
        self.assertIn("fes_clock_cascade_ctrl", files["port/sys/fes_mister_core_pll.v"].decode())
        self.assertEqual(tcl.count("add_fileset_file port/sys/fes_clock_cascade_ctrl.v VERILOG"), 1)
        self.assertEqual(tcl.count("add_fileset_file port/sys/fes_mister_core_pll.v VERILOG"), 1)
        self.assertEqual(derived["fes_de25_mister_shell_hw.tcl"]["port_files"], 11 + len(build.SYS_HELPERS))

    def test_single_output_fractional_audio_can_use_hvio_cdiv_modulation(self):
        with tempfile.TemporaryDirectory() as directory:
            root = tree(directory)
            (root / "rtl/pll.v").write_text(
                "module pll (input wire refclk, input wire rst, output wire outclk_0, output wire locked);\nendmodule\n"
            )
            (root / "rtl/pll/pll_0002.v").write_text(
                'altera_pll #(.fractional_vco_multiplier("true"), .reference_clock_frequency("50.0 MHz"), '
                '.number_of_clocks(1), .output_clock_frequency0("12.288000 MHz"), '
                '.phase_shift0("0 ps"), .duty_cycle0(50)) altera_pll_i ();\n'
            )
            spec = build.port_spec(root, "mister.core", pll_mode="hvio-cdiv")
        self.assertEqual(spec.pll_mode, "hvio-cdiv")
        self.assertEqual(spec.IP_FILES, ("fes_mister_core_pll_hvio.ip",))
        self.assertEqual(spec.pll_requests["fes_mister_core_pll_hvio"]["gui_en_hvio_reconf"], "true")
        files, _ = build.component_files(spec, shell_sources())
        self.assertIn("port/sys/fes_hvio_cdiv_mod.v", files)
        self.assertIn("port/sys/fes_dps_hvio_avl.v", files)
        wrapper = files["port/sys/fes_mister_core_pll.v"].decode()
        self.assertIn("fes_hvio_cdiv_mod", wrapper)
        self.assertIn("fes_dps_hvio_avl", wrapper)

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

    def test_refuses_a_core_that_uses_ddram(self):
        with tempfile.TemporaryDirectory() as directory:
            root = tree(directory)
            core = root / "Core.sv"
            core.write_text(core.read_text().replace("DDRAM_CLK, ", "").replace(
                "endmodule", "assign DDRAM_CLK = clk; // assign DDRAM_CLK = 0;\nendmodule"))
            problems = build.check_port(root)
        self.assertEqual(len(problems), 1, problems)
        self.assertIn("Core.sv: the core uses DDRAM (DDRAM_CLK not tied off)", problems[0])

    def test_accepts_sdram_through_upstreams_clock_cell(self):
        with tempfile.TemporaryDirectory() as directory, \
                Repository({build.PORT_SDRAM + "/mister.core.toml": SDRAM_TABLE}):
            root = sdram_port(directory)
            self.assertEqual(build.check_port(root), [])
            spec = build.port_spec(root, "mister.core")
        # The cell is the port's own source, unchanged; the shell brings the module.
        self.assertIn(b"sdramclk_ddr", spec.port_files["rtl/core.sv"][1])
        self.assertEqual(spec.GUEST_MEMORY, "board-sdram")

    def test_refuses_sdram_without_the_clock_cell(self):
        with tempfile.TemporaryDirectory() as directory:
            root = tree(directory)
            core = root / "Core.sv"
            core.write_text(core.read_text().replace("SDRAM_CLK, ", "").replace(
                "endmodule", "assign SDRAM_CLK = clk;\nendmodule"))
            problems = build.check_port(root)
        self.assertEqual(len(problems), 1, problems)
        self.assertIn("forwards SDRAM_CLK without upstream's altddio_out", problems[0])

    def test_refuses_any_other_clock_cell_form(self):
        for before, after, named in (("datain_h(1'b0)", "datain_h(1'b1)", "datain_h"),
                                     (".width(1)", ".width(2)", "width"),
                                     (".oe(1'b1)", ".oe(enable)", "oe"),
                                     ("\t.outclock(clk),\n", "", "outclock")):
            with tempfile.TemporaryDirectory() as directory:
                root = tree(directory)
                (root / "rtl/core.sv").write_text(
                    "module core;\n" + SDRAM_CLOCK_CELL.replace(before, after) + "endmodule\n")
                problems = build.check_port(root)
            self.assertEqual(len(problems), 1, problems)
            self.assertIn("only as the inverted clock", problems[0])
            self.assertTrue(problems[0].endswith(named + " differ"), problems[0])
        with tempfile.TemporaryDirectory() as directory:
            root = tree(directory)
            (root / "rtl/core.sv").write_text("module core;\n" + SDRAM_CLOCK_CELL +
                                             SDRAM_CLOCK_CELL.replace("sdramclk_ddr", "second") + "endmodule\n")
            problems = build.check_port(root)
        self.assertEqual(len(problems), 1, problems)
        self.assertIn("forwards one SDRAM clock", problems[0])

    def test_a_tie_off_inside_ifdef_does_not_count(self):
        with tempfile.TemporaryDirectory() as directory:
            root = tree(directory)
            core = root / "Core.sv"
            core.write_text(core.read_text().replace(
                TIE_OFFS, "`ifdef UNUSED_MEMORY\n" + TIE_OFFS + "`else\nddram ddram (.*);\n`endif\n"))
            problems = build.check_port(root)
        self.assertEqual([p.split(" (")[0] for p in problems],
                         ["Core.sv: the core uses DDRAM",
                          "the core drives SDRAM_* but forwards SDRAM_CLK without upstream's altddio_out; "
                          "fes.mister-shell 1.1 times the pins against that cell"])

    def test_check_action_reports_problems_and_builds_nothing(self):
        import subprocess
        with tempfile.TemporaryDirectory() as directory:
            root = tree(directory)
            command = [sys.executable, str(HERE / "build.py"), "check", "--port", str(root)]
            accepted = subprocess.run(command, capture_output=True, text=True)
            (root / "Core.sdc").write_text("set_false_path -from *\n")
            refused = subprocess.run(command, capture_output=True, text=True)
        self.assertEqual(accepted.returncode, 0, accepted.stderr)
        self.assertIn("fes.mister-shell 1.3 accepts", accepted.stdout)
        self.assertEqual(refused.returncode, 1)
        self.assertIn("Core.sdc:1: a port's own timing constraints", refused.stderr)

    def test_plan_action_prints_each_settings_clocks_and_builds_nothing(self):
        import subprocess
        with tempfile.TemporaryDirectory() as directory:
            root = nes_shaped_port(directory)
            command = [sys.executable, str(HERE / "build.py"), "plan", "--port", str(root)]
            missing = subprocess.run(command, capture_output=True, text=True)
            nes_profiles(root)
            planned = subprocess.run(command, capture_output=True, text=True)
            simple = subprocess.run([sys.executable, str(HERE / "build.py"), "plan", "--port", str(tree(directory + "/plain"))],
                                    capture_output=True, text=True)
        self.assertEqual(missing.returncode, 1)
        self.assertIn("fes/pll_reconfig_profiles.json", missing.stderr)
        self.assertEqual(planned.returncode, 0, planned.stderr)
        lines = planned.stdout.splitlines()
        self.assertEqual(lines[0], "pll mode: hvio-reconfig")
        self.assertIn("fixed first IOPLL", lines[1])
        for label in ("setting 0", "K=2537933971", "K=2201376898"):
            self.assertEqual(sum(line.startswith(f"  {label} outclk_") for line in lines), 3, planned.stdout)
        self.assertIn("  setting 0 outclk_0: 85.909088 MHz -> ", planned.stdout)
        worst = float(lines[-1].removeprefix("worst error: ").removesuffix(" ppm"))
        self.assertLess(worst, 50.0)
        self.assertEqual(simple.returncode, 0, simple.stderr)
        self.assertTrue(simple.stdout.startswith("pll mode: cascade\n"), simple.stdout)

    def test_board_top_gives_the_core_dq_as_one_inout(self):
        with tempfile.TemporaryDirectory() as directory:
            spec = build.port_spec(tree(directory), "mister.core")
        top = build.board.top_after(spec)
        self.assertIn(".fes_scanout_sdram_dq(DRAM_DQ),", top)
        self.assertIn(".fes_scanout_sdram_clk(DRAM_CLK),", top)
        self.assertIn("assign {DRAM_UDQM, DRAM_LDQM} = fes_dram_dqm;", top)
        for split in ("fes_dram_dq_o", "fes_dram_dq_oe", "sdram_dq_i", "16'bz"):
            self.assertNotIn(split, top)
        # The core makes its own clocks: the machine PLL gives the conduit none.
        self.assertNotIn("machine_sdram_", top)

    def test_the_sdram_bench_fixture_is_a_port_the_shell_accepts(self):
        # sim.py --sdram builds it as the shell's core; it must stay one.
        self.assertEqual(build.check_port(HERE / "sim/sdram_probe"), [])

    def test_refuses_a_core_id_outside_mister(self):
        with tempfile.TemporaryDirectory() as directory:
            with self.assertRaises(build.PortSpecError):
                build.port_spec(tree(directory), "fes.core")

    def test_component_lists_every_staged_file_once(self):
        with tempfile.TemporaryDirectory() as directory:
            spec = build.port_spec(tree(directory), "mister.core", pll_mode="single")
        files, derived = build.component_files(spec, shell_sources())
        tcl = files["fes_de25_mister_shell_hw.tcl"].decode()
        self.assertNotIn(build.PORT_FILES_MARKER, tcl)
        for name in ("port/Core.sv", "port/rtl/cpu.vh", "port/sys/hps_io.sv", "port/sys/emu_ports.vh",
                     "port/sys/altddio_out.v", "port/build_id.v"):
            self.assertIn(name, files)
            self.assertEqual(tcl.count("add_fileset_file " + name + " "), 1)
        self.assertIn("add_fileset_file port/sys/hps_io.sv SYSTEM_VERILOG", tcl)
        self.assertNotIn("sys_top", tcl)
        self.assertIn("add_fileset_file port/sys/altddio_out.v VERILOG", tcl)
        self.assertEqual(derived["fes_de25_mister_shell_hw.tcl"]["port_files"], 9 + len(build.SYS_HELPERS))

    def test_nes_shaped_reconfig_port_auto_selects_hvio_reconfig_and_stages_cfg(self):
        with tempfile.TemporaryDirectory() as directory:
            root = nes_shaped_port(directory)
            # Missing fes/pll_reconfig_profiles.json on a fractional-K reconfig port must fail closed
            missing_problems = build.check_port(root)
            self.assertTrue(any("fes/pll_reconfig_profiles.json" in p for p in missing_problems), missing_problems)
            with self.assertRaisesRegex(build.PortSpecError, "fes/pll_reconfig_profiles.json"):
                build.port_spec(root, "mister.nes-shaped")
            # Supplying fes/pll_reconfig_profiles.json in the port tree feeds normal _port_spec/check_port paths
            nes_profiles(root)
            self.assertEqual(build.check_port(root), [])
            spec = build.port_spec(root, "mister.nes-shaped")
        self.assertEqual(spec.pll_mode, "hvio-reconfig")
        self.assertTrue(spec.pll.has_reconfig)
        self.assertEqual(spec.pll.fractional_k, 2537933971)
        # One HVIO IOPLL from 50 MHz misses these clocks by more than 50 ppm, so a
        # fixed first IOPLL makes its reference and every setting comes close.
        reconfig = spec.pll_plan["hvio_reconfig"]
        self.assertIsNotNone(reconfig["stage1"])
        self.assertLess(reconfig["base"]["err_ppm"], 50.0)
        self.assertTrue(all(p["err_ppm"] < 50.0 for p in reconfig["profiles"]))
        self.assertEqual(spec.IP_FILES, ("fes_mister_core_pll_s1.ip", "fes_mister_core_pll_hvio.ip"))
        self.assertEqual(reconfig["stage1"]["c_mid"] % 2, 0)
        self.assertEqual(spec.pll_requests["fes_mister_core_pll_s1"]["gui_divide_factor_c0"],
                         str(reconfig["stage1"]["c_mid"] // 2))
        self.assertNotIn("gui_enable_upstream_out_clk", spec.pll_requests["fes_mister_core_pll_s1"])
        self.assertEqual(spec.pll_requests["fes_mister_core_pll_hvio"]["gui_reference_clock_frequency"],
                         f"{reconfig['stage1']['mid_hz'] / 1e6:.6f}")
        self.assertNotIn("gui_enable_permit_cal", spec.pll_requests["fes_mister_core_pll_hvio"])
        self.assertEqual(spec.pll_requests["fes_mister_core_pll_s1"]["gui_operation_mode"], "normal")
        self.assertEqual(spec.pll_requests["fes_mister_core_pll_hvio"]["gui_operation_mode"], "direct")
        self.assertEqual(spec.pll_requests["fes_mister_core_pll_hvio"]["gui_en_hvio_reconf"], "true")
        self.assertEqual(spec.pll_requests["fes_mister_core_pll_hvio"]["gui_number_of_clocks"], "3")
        self.assertIn(b"fes_mister_core_pll_cfg #(.ENABLE_WAITREQUEST(1)) pll_cfg (", spec.port_files["Core.sv"][1])
        self.assertNotIn("rtl/pll_cfg.v", spec.port_files)
        self.assertIn("port-pll/rtl/pll_cfg.v", spec.EXTERNAL_SHA256)
        self.assertIn("port-pll/fes/pll_reconfig_profiles.json", spec.EXTERNAL_SHA256)
        self.assertIn("port-pll/reconfig-profiles.json", spec.EXTERNAL_SHA256)
        files, derived = build.component_files(spec, shell_sources())
        tcl = files["fes_de25_mister_shell_hw.tcl"].decode()
        self.assertIn("port/sys/fes_pll_reconfig_hvio.v", files)
        self.assertIn("port/sys/fes_clock_cascade_ctrl.v", files)
        self.assertIn("port/sys/fes_mister_core_pll.v", files)
        self.assertIn("port/sys/fes_mister_core_pll_cfg.v", files)
        self.assertEqual(tcl.count("add_fileset_file port/sys/fes_mister_core_pll_cfg.v VERILOG"), 1)
        pll_v = files["port/sys/fes_mister_core_pll.v"].decode()
        cfg_v = files["port/sys/fes_mister_core_pll_cfg.v"].decode()
        self.assertIn(".core_avl_address(reconfig_to_pll[11:3])", pll_v)
        self.assertIn("wire cfg_init_done = reconfig_to_pll[20];", pll_v)
        self.assertIn("always @(posedge s1_clk) mid_div <= ~mid_div;", pll_v)
        self.assertIn(".refclk(mid_div), .rst(hvio_rst), .locked(hvio_locked)", pll_v)
        self.assertIn(".pll2_locked(1'b1)", pll_v)
        self.assertIn("assign locked = s1_ready & cfg_init_done & hvio_locked;", pll_v)
        self.assertIn("assign reconfig_from_pll = {54'd0, s1_ready, hvio_locked, avl_rdata};", pll_v)
        self.assertIn(".RECAL_ON_INIT(1'b1)", cfg_v)
        self.assertIn(".ref_ready(reconfig_from_pll[9])", cfg_v)
        self.assertIn(".init_done(cfg_init_done)", cfg_v)
        self.assertIn("assign reconfig_to_pll = {43'd0, cfg_init_done, avl_wdata, avl_addr, avl_wr, avl_rd, mgmt_clk};", cfg_v)
        self.assertIn(".NUM_PROFILES(2)", cfg_v)
        self.assertIn("32'd2537933971", cfg_v)
        self.assertIn("32'd2201376898", cfg_v)
        self.assertEqual(derived["fes_de25_mister_shell_hw.tcl"]["port_files"], 13 + len(build.SYS_HELPERS))
        # A retune setting the PLLs cannot bring within the limit is refused.
        with mock.patch.object(build, "RETUNE_LIMIT_PPM", 1e-9):
            with self.assertRaisesRegex(build.PortSpecError, "refuses more than"):
                build.pll_plan(spec.pll, reconfig_profiles=[
                    {"k": 2537933971, "targets_hz": [85909088.0, 42954544.0, 21477272.0]},
                    {"k": 2201376898, "targets_hz": [53203424.0, 26601712.0, 13300856.0]},
                ])

    def test_integer_reconfig_port_needs_no_k_profiles_and_cli_accepts_reconfig_profiles(self):
        import json, subprocess
        with tempfile.TemporaryDirectory() as directory:
            root = tree(directory)
            (root / "Core.sv").write_text(
                "module emu;\n" + TIE_OFFS +
                "wire [63:0] reconfig_to_pll, reconfig_from_pll;\n"
                "pll pll (.refclk(CLK_50M), .reconfig_to_pll(reconfig_to_pll), .reconfig_from_pll(reconfig_from_pll));\n"
                "pll_cfg pll_cfg (.mgmt_clk(CLK_50M));\nendmodule\n"
            )
            (root / "rtl/pll.v").write_text(
                "module pll (input wire refclk, input wire rst, output wire outclk_0, "
                "output wire outclk_1, output wire locked, "
                "input wire [63:0] reconfig_to_pll, output wire [63:0] reconfig_from_pll);\nendmodule\n"
            )
            (root / "rtl/pll_cfg.v").write_text("module pll_cfg; endmodule\n")
            (root / "rtl/pll_cfg").mkdir(parents=True, exist_ok=True)
            (root / "rtl/pll_cfg/pll_cfg_0002.v").write_text("altera_pll_reconfig u();\n")
            # Integer-only dynamic reconfig works with 0 K profiles
            self.assertEqual(build.check_port(root), [])
            spec = build.port_spec(root, "mister.core")
            self.assertEqual(spec.pll_mode, "hvio-reconfig")
            # Fractional PLL with CLI --reconfig-profiles flag succeeds cleanly
            (root / "rtl/pll/pll_0002.v").write_text(
                PLL_SETTINGS.replace('.fractional_vco_multiplier("false")', '.fractional_vco_multiplier("true")')
            )
            prof_file = Path(directory) / "profiles.json"
            prof_file.write_text(json.dumps([{"k": 12345, "targets_hz": [21477272.0, 42954545.0]}]))
            res = subprocess.run(
                [sys.executable, str(HERE / "build.py"), "check", "--port", str(root),
                 "--reconfig-profiles", str(prof_file)],
                capture_output=True, text=True,
            )
            self.assertEqual(res.returncode, 0, res.stderr)

    def test_refuses_mismatched_reconfig_ports_and_pll_cfg(self):
        with tempfile.TemporaryDirectory() as directory:
            root = tree(directory)
            # Stray pll_cfg without reconfig_* on module pll
            (root / "Core.sv").write_text(
                "module emu;\n" + TIE_OFFS +
                "pll pll (.refclk(CLK_50M));\npll_cfg u_cfg (.mgmt_clk(CLK_50M));\nendmodule\n"
            )
            problems = build.check_port(root)
            self.assertTrue(any("without reconfig_to_pll/reconfig_from_pll" in p for p in problems), problems)

            # reconfig_to_pll/from_pll without pll_cfg instance
            (root / "Core.sv").write_text("module emu;\n" + TIE_OFFS + "pll pll (.refclk(CLK_50M));\nendmodule\n")
            (root / "rtl/pll.v").write_text(
                "module pll (input wire refclk, input wire rst, output wire outclk_0, "
                "output wire outclk_1, output wire locked, "
                "input wire [63:0] reconfig_to_pll, output wire [63:0] reconfig_from_pll);\nendmodule\n"
            )
            problems = build.check_port(root)
            self.assertTrue(any("needs one pll_cfg instance" in p for p in problems), problems)

            # One-sided reconfig_to_pll without reconfig_from_pll
            (root / "rtl/pll.v").write_text(
                "module pll (input wire refclk, input wire rst, output wire outclk_0, "
                "output wire outclk_1, output wire locked, "
                "input wire [63:0] reconfig_to_pll);\nendmodule\n"
            )
            problems = build.check_port(root)
            self.assertTrue(any("requires both reconfig_to_pll and reconfig_from_pll" in p for p in problems), problems)

    def test_uses_minimal_scanout_and_clk_sys_avalon_bindings(self):
        self.assertIs(build.MINIMAL_SCANOUT, True)
        self.assertIs(build.WINDOW, True)
        with tempfile.TemporaryDirectory() as directory:
            spec = build.port_spec(tree(directory), "mister.core")
        self.assertIs(spec.MINIMAL_SCANOUT, True)
        self.assertIs(spec.WINDOW, True)
        files, _ = build.component_files(spec, shell_sources())
        tcl = files["fes_de25_mister_shell_hw.tcl"].decode()
        self.assertIn("fes_de25_min_scanout.v", tcl)
        self.assertIn("fes_de25_min_session_display.v", tcl)
        self.assertIn("fes_mister_capture.v", tcl)
        self.assertIn("fes_de25_raw_capture_dyn.v", tcl)
        self.assertIn("fes_de25_hps_window_capture.v", tcl)
        self.assertIn("fes_de25_hps_window_control.v", tcl)
        self.assertIn("pixel_clk pixel_clk pixel_reset pixel_reset_n", tcl)
        self.assertIn("avs scanout_ clk_sys reset 7 128", tcl)
        self.assertIn("window window_ clk_sys system_reset 6 64", tcl)
        self.assertIn("set_interface_property avm associatedClock clk_sys", tcl)
        self.assertIn("foreach {name width} {win 128}", tcl)
        self.assertIn("set_interface_property $name associatedClock machine_clk", tcl)
        self.assertIn("add_interface_port reset scanout_reset_n reset_n Input 1", tcl)
        self.assertNotIn("fes_mister_scaler.v", tcl)
        self.assertNotIn("fes_de25_session_display.v", tcl)
        self.assertNotIn("fes_menu_video.v", tcl)


class PortInterfacesTest(unittest.TestCase):
    def test_a_port_that_names_file_types_requires_the_file_pair(self):
        shell = [item[:3] for item in build.port_interfaces()]
        self.assertEqual(
            shell,
            [
                *((name, 1, 0) for name in build.SHELL_INTERFACES),
                ("fes.fabric.de25-scanout", 1, 3),
                ("fes.fabric.de25-hps-window", 1, 0),
                ("fes.memory.hps-ddr", 1, 0),
                ("fes.capture.de25-native", 1, 0),
            ],
        )
        self.assertEqual(build.port_interfaces({"media_profile": {"extensions": []}}), build.port_interfaces())
        files = build.port_interfaces({"media_profile": {"extensions": [".nes", ".fds"]}})
        self.assertEqual(files[:-2], build.port_interfaces())
        self.assertEqual(files[-2:], (("fes.media.blob", 1, 0), ("fes.media.blob-stream", 1, 0)))


class SdramReadTest(unittest.TestCase):
    """The read constraints the shell writes from a port's reviewed SDRAM table."""

    def test_multicycle_from_cas_latency_and_capture_edge(self):
        def table(latency, read):
            return {"version": 1, "cas_latency": latency, "read_clock": read, "controller_clock": 0}
        # Upstream SNES and NES at CAS 2 take the word 3 clocks after READ's
        # edge; the NES fork at CAS 3 takes it 4 after; the probe on the falling
        # edge 2.5 after. All three are 1.5 or 1 clocks after the data's edge.
        self.assertEqual(build.sdram_read_multicycle(table(2, 3), "t"), (2, 0, False))
        self.assertEqual(build.sdram_read_multicycle(table(3, 4), "t"), (2, 0, False))
        self.assertEqual(build.sdram_read_multicycle(table(2, 2.5), "t"), (1, 0, True))
        self.assertEqual(build.sdram_read_multicycle(table(2, 4), "t"), (3, 0, False))
        for latency, read in ((2, 1), (2, 1.5), (3, 2)):
            with self.assertRaisesRegex(build.PortSpecError, "before CAS latency"):
                build.sdram_read_multicycle(table(latency, read), "t")

    def test_sdram_port_without_a_table_is_refused(self):
        with tempfile.TemporaryDirectory() as directory, Repository({}):
            with self.assertRaisesRegex(build.PortSpecError,
                                        "drives SDRAM_\\* and has no reviewed config/port-sdram/mister.core.toml"):
                build.port_spec(sdram_port(directory), "mister.core")

    def test_a_table_for_a_core_without_sdram_is_refused(self):
        with tempfile.TemporaryDirectory() as directory, \
                Repository({build.PORT_SDRAM + "/mister.core.toml": SDRAM_TABLE}):
            with self.assertRaisesRegex(build.PortSpecError, "ties SDRAM_\\* off"):
                build.port_spec(tree(directory), "mister.core")

    def test_malformed_tables_are_refused(self):
        for text, message in (
                ("version = 1\ncas_latency = 2\nread_clock = 3\n", "exactly the keys"),
                (SDRAM_TABLE + "extra = 1\n", "exactly the keys"),
                (SDRAM_TABLE.replace("version = 1", "version = 2"), "version 1"),
                (SDRAM_TABLE.replace("cas_latency = 2", "cas_latency = 1"), "cas_latency is one of 2, 3"),
                (SDRAM_TABLE.replace("cas_latency = 2", "cas_latency = true"), "cas_latency is a whole"),
                (SDRAM_TABLE.replace("read_clock = 3", "read_clock = 3.25"), "whole or half"),
                (SDRAM_TABLE.replace("read_clock = 3", "read_clock = \"3\""), "whole or half"),
                (SDRAM_TABLE.replace("read_clock = 3", "read_clock = 1"), "before CAS latency"),
                (SDRAM_TABLE.replace("controller_clock = 0", "controller_clock = -1"), "PLL output index"),
                ("version = ", "port-sdram/mister.core.toml: ")):
            with self.subTest(text=text), Repository({build.PORT_SDRAM + "/mister.core.toml": text}):
                with self.assertRaisesRegex(build.PortSpecError, message):
                    build.port_sdram("mister.core")
        with tempfile.TemporaryDirectory() as directory:
            (Path(directory) / build.PORT_SDRAM).mkdir(parents=True)
            (Path(directory) / build.PORT_SDRAM / "mister.core.toml").symlink_to("/dev/null")
            saved, build.REPOSITORY = build.REPOSITORY, Path(directory)
            try:
                with self.assertRaisesRegex(build.PortSpecError, "is a link"):
                    build.port_sdram("mister.core")
            finally:
                build.REPOSITORY = saved

    def test_controller_clock_must_exist_and_suit_the_cas_latency(self):
        pll = build.port.CorePll(50.0, (build.port.PllOutput(0, 107.386, 0, 50),
                                        build.port.PllOutput(1, 85.909, 0, 50)), (), False, None, False)
        table = {"version": 1, "cas_latency": 2, "read_clock": 3, "controller_clock": 0}
        problems = build.sdram_controller_problems(pll, table, (), "t")
        self.assertEqual(len(problems), 1)
        self.assertIn("outclk_0 runs at 107.386000 MHz in setting 0; CAS latency 2 allows 100.000 MHz", problems[0])
        self.assertEqual(build.sdram_controller_problems(pll, dict(table, cas_latency=3), (), "t"), [])
        self.assertEqual(build.sdram_controller_problems(pll, dict(table, controller_clock=1), (), "t"), [])
        retuned = [{"k": 1, "targets_hz": [50e6, 101e6]}]
        self.assertIn("K=1", build.sdram_controller_problems(pll, dict(table, controller_clock=1), retuned, "t")[0])
        self.assertIn("no output 2", build.sdram_controller_problems(pll, dict(table, controller_clock=2), (), "t")[0])

    def test_a_reviewed_port_sdc_may_not_time_the_sdram_pins(self):
        for line in ("set_multicycle_path -from [get_clocks DRAM_CLK] -to $c -setup -end 2\n",
                     "set_input_delay -clock x 1 [get_ports {DRAM_DQ[*]}]\n"):
            with self.subTest(line=line), Repository({build.PORT_SDC + "/mister.core.sdc": line}):
                with self.assertRaisesRegex(build.PortSpecError, "names the SDRAM pins"):
                    build.port_sdc("mister.core")
        with Repository({build.PORT_SDC + "/mister.core.sdc": "# about DRAM_CLK\nset_false_path -to $x\n"}):
            self.assertIsNotNone(build.port_sdc("mister.core"))

    def test_read_constraints_follow_the_shells_and_precede_the_ports(self):
        reviewed = 'set_false_path -to [get_registers "${base}|emu|core|sync[0]"]\n'
        with tempfile.TemporaryDirectory() as directory, \
                Repository({build.PORT_SDRAM + "/mister.core.toml": SDRAM_TABLE,
                            build.PORT_SDC + "/mister.core.sdc": reviewed}):
            spec = build.port_spec(sdram_port(directory), "mister.core")
        sources = shell_sources()
        combined = spec.sdc_bytes(sources).decode()
        shell = sources[build.SDC].decode()
        self.assertTrue(combined.startswith(shell))
        read = combined[len(shell):combined.index("# mister.core's reviewed constraints")]
        self.assertIn("set_input_delay -clock DRAM_CLK -max 8.000 $sdram_data", read)
        self.assertIn("set_input_delay -clock DRAM_CLK -min 2.100 $sdram_data", read)
        self.assertIn("set_multicycle_path -setup -end 2 -from $sdram_data -rise_to $sdram_controller", read)
        self.assertIn("set_multicycle_path -hold -end 0 -from $sdram_data -rise_to $sdram_controller", read)
        self.assertTrue(combined.endswith(reviewed))
        self.assertNotIn("set_input_delay", shell)
        self.assertEqual(build.record_parameters(spec)["port_sdram_sha256"], build.sha(SDRAM_TABLE.encode()))

    def test_read_constraints_run_against_the_shells_sdram_block(self):
        import shutil
        import subprocess
        if shutil.which("tclsh") is None:
            self.skipTest("tclsh not installed")
        table = {"version": 1, "cas_latency": 3, "read_clock": 4, "controller_clock": 0}
        harness = r"""
set sdram_reference {ref}
set sdram_data {dq}
set ::calls {}
set ::reference 1
set ::master 1
proc get_collection_size {c} {
    if {$c eq "ref"} {return $::reference}
    if {$c eq "ctl"} {return $::master}
    return 1
}
proc get_clocks {name} {if {$name eq "DRAM_CLK"} {return dram} {return ctl}}
proc get_clock_info {args} {return outclk0}
proc set_input_delay {args} {lappend ::calls [concat set_input_delay $args]}
proc set_multicycle_path {args} {lappend ::calls [concat set_multicycle_path $args]}
"""
        def run(prefix):
            with tempfile.TemporaryDirectory() as directory:
                path = Path(directory) / "read.tcl"
                path.write_text(harness + prefix + build.sdram_read_sdc("mister.nes", table).decode()
                                + "foreach call $::calls {puts $call}\n")
                return subprocess.run(["tclsh", str(path)], text=True, capture_output=True, timeout=10)
        ran = run("")
        self.assertEqual(ran.returncode, 0, ran.stderr)
        self.assertEqual(ran.stdout.splitlines(), [
            "set_input_delay -clock DRAM_CLK -max 6.000 dq",
            "set_input_delay -clock DRAM_CLK -min 2.100 dq",
            "set_multicycle_path -setup -end 2 -from dq -rise_to ctl",
            "set_multicycle_path -hold -end 0 -from dq -rise_to ctl"])
        refused = run("set ::reference 0\n")
        self.assertNotEqual(refused.returncode, 0)
        self.assertIn("declares an SDRAM read but forwards no SDRAM clock", refused.stderr)
        refused = run("set ::master 0\n")
        self.assertNotEqual(refused.returncode, 0)
        self.assertIn("SDRAM controller clock not found", refused.stderr)

    def test_check_reviewed_reports_what_port_spec_would_refuse(self):
        with tempfile.TemporaryDirectory() as directory, Repository({}):
            root = sdram_port(directory)
            self.assertEqual(len(build.check_reviewed(root, "mister.core")), 1)
            self.assertIn("has no reviewed", build.check_reviewed(root, "mister.core")[0])
        with tempfile.TemporaryDirectory() as directory, \
                Repository({build.PORT_SDRAM + "/mister.core.toml": SDRAM_TABLE,
                            build.PORT_SDC + "/mister.core.sdc": "set_x DRAM_DQ\n"}):
            root = sdram_port(directory)
            problems = build.check_reviewed(root, "mister.core")
        self.assertEqual(len(problems), 1, problems)
        self.assertIn("names the SDRAM pins", problems[0])
        with tempfile.TemporaryDirectory() as directory, \
                Repository({build.PORT_SDRAM + "/mister.core.toml": SDRAM_TABLE}):
            self.assertEqual(build.check_reviewed(sdram_port(directory), "mister.core"), [])
            self.assertIn("ties SDRAM_* off", build.check_reviewed(tree(directory + "/b"), "mister.core")[0])

    def test_reviewed_tables_build_with_their_ports(self):
        # The repository's own tables: NES (CAS 3, word 4 clocks after READ)
        # and the probe (CAS 2, falling edge 2.5 clocks after).
        nes = build.port_sdram("mister.nes")[1]
        self.assertEqual(build.sdram_read_multicycle(nes, "t"), (2, 0, False))
        probe = build.port_spec(HERE / "sim/sdram_probe", "mister.sdram-probe")
        self.assertEqual(build.sdram_read_multicycle(probe.PORT_SDRAM[1], "t"), (1, 0, True))
        self.assertIn(b"-fall_to $sdram_controller", probe.sdc_bytes(shell_sources()))


if __name__ == "__main__":
    unittest.main()

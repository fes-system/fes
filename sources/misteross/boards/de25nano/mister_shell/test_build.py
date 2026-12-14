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

# NES_MiSTer's PLL (rtl/pll/pll_0002.v): fractional, N bypassed, M 8, C 5/10/20,
# with the reconfiguration ports sys/pll_cfg drives.
NTSC_K, PAL_K = 2537933971, 2201376898
RETUNED_WRAPPER = """module pll (
\tinput  wire        refclk,
\tinput  wire        rst,
\toutput wire        outclk_0,
\toutput wire        outclk_1,
\toutput wire        outclk_2,
\toutput wire        locked,
\tinput  wire [63:0] reconfig_to_pll,
\toutput wire [63:0] reconfig_from_pll
);
endmodule
"""
RETUNED_SETTINGS = """altera_pll #(
\t\t.fractional_vco_multiplier("true"),
\t\t.reference_clock_frequency("50.0 MHz"),
\t\t.pll_fractional_cout(32),
\t\t.number_of_clocks(3),
\t\t.output_clock_frequency0("85.909088 MHz"),
\t\t.phase_shift0("0 ps"),
\t\t.duty_cycle0(50),
\t\t.output_clock_frequency1("42.954544 MHz"),
\t\t.phase_shift1("0 ps"),
\t\t.duty_cycle1(50),
\t\t.output_clock_frequency2("21.477272 MHz"),
\t\t.phase_shift2("0 ps"),
\t\t.duty_cycle2(50),
\t\t.m_cnt_hi_div(4),
\t\t.m_cnt_lo_div(4),
\t\t.n_cnt_hi_div(256),
\t\t.n_cnt_lo_div(256),
\t\t.m_cnt_bypass_en("false"),
\t\t.n_cnt_bypass_en("true"),
\t\t.c_cnt_hi_div0(3),
\t\t.c_cnt_lo_div0(2),
\t\t.c_cnt_bypass_en0("false"),
\t\t.c_cnt_hi_div1(5),
\t\t.c_cnt_lo_div1(5),
\t\t.c_cnt_bypass_en1("false"),
\t\t.c_cnt_hi_div2(10),
\t\t.c_cnt_lo_div2(10),
\t\t.c_cnt_bypass_en2("false"),
\t\t.pll_fractional_division("2537933971")
\t) altera_pll_i ();
"""
PAL_SETTINGS = 'version = 1\n\n[[setting]]\nname = "pal"\nk = 2201376898\n'


def retuned(root, settings=PAL_SETTINGS):
    """Give the tree NES's retuned PLL and, unless None, its fes/pll.toml."""
    (root / "rtl/pll.v").write_text(RETUNED_WRAPPER)
    (root / "rtl/pll/pll_0002.v").write_text(RETUNED_SETTINGS)
    if settings is not None:
        (root / "fes").mkdir(exist_ok=True)
        (root / "fes/pll.toml").write_text(settings)
    return root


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
        self.assertTrue(spec.BOARD_SDRAM)
        self.assertEqual(spec.SDRAM_PADS, "bidir")
        self.assertEqual(spec.GUEST_MEMORY, "core-block-ram")

    def test_pll_request_is_the_cores_altera_pll_as_a_cascaded_iopll(self):
        with tempfile.TemporaryDirectory() as directory:
            spec = build.port_spec(tree(directory), "mister.core")
        self.assertEqual(spec.pll_request["gui_use_coreclk"], "true")
        self.assertEqual(spec.pll_request["gui_number_of_clocks"], "2")
        self.assertEqual(spec.pll_request["gui_output_clock_frequency0"], "21.477272")
        self.assertEqual(spec.pll_request["gui_phase_shift1"], "5820.0")
        self.assertEqual(spec.pll_request["gui_use_locked"], "true")

    def test_a_retuned_pll_builds_one_iopll_and_its_retune_controller(self):
        with tempfile.TemporaryDirectory() as directory:
            root = retuned(tree(directory))
            self.assertEqual(build.check_port(root), [])
            spec = build.port_spec(root, "mister.core")
            project = spec.project_files({})
        self.assertEqual([(setting.name, setting.k) for setting in spec.pll_settings],
                         [("start", NTSC_K), ("pal", PAL_K)])
        # One N and loop band for both: only M and the C counters are retuned.
        self.assertEqual((spec.pll_counters.n, spec.pll_counters.m), (3, (134, 143)))
        self.assertEqual(spec.pll_request["gui_en_hvio_reconf"], "true")
        self.assertEqual(spec.pll_request["gui_en_adv_params"], "true")
        self.assertEqual(spec.pll_request["gui_divide_factor_n"], "3")
        self.assertEqual(spec.pll_request["gui_multiply_factor"], "134")
        self.assertEqual(spec.pll_request["gui_divide_factor_c0"], "26")
        self.assertEqual(spec.pll_request["gui_use_locked"], "true")
        self.assertNotIn("gui_output_clock_frequency0", spec.pll_request)
        self.assertEqual(spec.IP_FILES, ("fes_mister_core_pll_iopll.ip",))
        self.assertIn("port-pll/fes/pll.toml", spec.EXTERNAL_SHA256)
        self.assertEqual(project[build.PLL_SETTINGS_TCL].decode().splitlines()[-1],
                         "set fes_core_pll_settings {{134 {26 52 104}} {143 {28 56 112}}}")
        self.assertTrue(hasattr(spec, "time_settings"))
        files, _ = build.component_files(spec, shell_sources())
        wrapper = files["port/sys/fes_mister_core_pll.v"].decode()
        self.assertIn(f"K_TABLE({{64'd0, 32'd{PAL_K}, 32'd{NTSC_K}}})", wrapper)
        self.assertIn("M_TABLE({18'd0, 9'd143, 9'd134})", wrapper)
        self.assertIn("C_TABLE({126'd0, 9'd0, 9'd0, 9'd0, 9'd0, 9'd112, 9'd56, 9'd28, "
                      "9'd0, 9'd0, 9'd0, 9'd0, 9'd104, 9'd52, 9'd26})", wrapper)
        self.assertIn("fes_mister_core_pll_iopll iopll (.refclk(refclk)", wrapper)
        self.assertIn("port/sys/pll_cfg.v", files)
        self.assertIn("port/sys/fes_mister_pll_retune.v", files)
        self.assertIn("fes_mister_setting_timing.tcl", files)

    def test_setting_timing_fails_on_any_check_it_cannot_read(self):
        text = "FES-TIMING setup clk 1.5\nFES-TIMING hold clk 0.1\nFES-TIMING-CORNERS 1\nFES-TIMING-DONE\n"
        pulse = "; 2.345 ; clk ; x\n; 1.2 ; y ; z\n"
        self.assertEqual([check["slack"] for check in build.setting_timing(text, [pulse])], [1.2, 1.5, 0.1])
        with self.assertRaises(ValueError):
            build.setting_timing(text.replace("FES-TIMING-DONE\n", ""), [pulse])
        with self.assertRaises(ValueError):
            build.setting_timing(text.replace("FES-TIMING hold clk 0.1\n", ""), [pulse])
        with self.assertRaises(ValueError):
            build.setting_timing(text, ["nothing\n"])

    def test_refuses_settings_one_iopll_cannot_retune_between(self):
        # A second setting at 300 MHz beside 1 MHz: no one N and charge-pump
        # band reaches both through C, so the port is refused.
        out = lambda mhz: (build.port.PllOutput(0, mhz, 0.0, 50),)
        settings = (build.port.PllSetting("start", 0, out(1.0)), build.port.PllSetting("fast", 1, out(300.0)))
        with self.assertRaisesRegex(build.port.PortError, "one N and one charge-pump band"):
            build.port.pll_counters(settings)

    def test_a_pll_without_reconfig_ports_keeps_one_iopll_and_no_controller(self):
        with tempfile.TemporaryDirectory() as directory:
            spec = build.port_spec(tree(directory), "mister.core")
            files, _ = build.component_files(spec, shell_sources())
        self.assertEqual(len(spec.pll_settings), 1)
        self.assertNotIn("port/sys/pll_cfg.v", files)
        self.assertNotIn("port/sys/fes_mister_core_pll.v", files)

    def test_refuses_retuning_without_its_listed_settings(self):
        bad = {
            None: "must list each K",
            "version = 1\n": "version 1 and",
            'version = 1\n[[setting]]\nname = "pal"\nk = 2537933971\n': "repeats a name or a K",
            'version = 1\n[[setting]]\nname = "pal"\nk = 4294967296\n': "32-bit",
            'version = 1\n[[setting]]\nname = "Pal"\nk = 1\n': "each setting is",
            "version = 1\n" + "".join(f'[[setting]]\nname = "s{index}"\nk = {index}\n' for index in range(4)):
                "one to 3 settings",
        }
        for settings, message in bad.items():
            with self.subTest(message), tempfile.TemporaryDirectory() as directory:
                problems = build.check_port(retuned(tree(directory), settings))
                self.assertTrue(any(message in problem for problem in problems), problems)

    def test_refuses_settings_for_a_pll_it_does_not_retune(self):
        with tempfile.TemporaryDirectory() as directory:
            root = tree(directory)
            (root / "fes").mkdir()
            (root / "fes/pll.toml").write_text(PAL_SETTINGS)
            self.assertTrue(any("no reconfig ports" in problem for problem in build.check_port(root)))

    def test_refuses_retuning_an_integer_pll_or_counters_that_disagree(self):
        with tempfile.TemporaryDirectory() as directory:
            root = retuned(tree(directory))
            (root / "rtl/pll/pll_0002.v").write_text(RETUNED_SETTINGS.replace('multiplier("true")',
                                                                              'multiplier("false")'))
            self.assertTrue(any("not a fractional PLL" in problem for problem in build.check_port(root)))
            (root / "rtl/pll/pll_0002.v").write_text(RETUNED_SETTINGS.replace("c_cnt_lo_div0(2)", "c_cnt_lo_div0(3)"))
            self.assertTrue(any("its counters give" in problem for problem in build.check_port(root)))

    def test_refuses_half_the_reconfig_ports(self):
        with tempfile.TemporaryDirectory() as directory:
            root = retuned(tree(directory))
            (root / "rtl/pll.v").write_text(RETUNED_WRAPPER.replace(
                ",\n\toutput wire [63:0] reconfig_from_pll", ""))
            self.assertTrue(any("one of reconfig_to_pll" in problem for problem in build.check_port(root)))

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
        combined = spec.sdc(sources)
        self.assertTrue(combined.startswith(shell))
        self.assertTrue(combined.endswith(b"(config/port-sdc/mister.core.sdc).\n" + reviewed))
        self.assertEqual(other.sdc(sources), shell)
        self.assertEqual(build.record_parameters(spec)["port_sdc_sha256"], build.sha(reviewed))
        self.assertNotIn("port_sdc_sha256", build.record_parameters(other))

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
        with tempfile.TemporaryDirectory() as directory:
            root = tree(directory)
            core = root / "Core.sv"
            core.write_text(core.read_text().replace(TIE_OFFS.splitlines(True)[0], ""))
            (root / "rtl/core.sv").write_text("module core;\n" + SDRAM_CLOCK_CELL + "endmodule\n")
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
                          "fes.mister-shell 1.2 times the pins against that cell"])

    def test_check_action_reports_problems_and_builds_nothing(self):
        import subprocess
        with tempfile.TemporaryDirectory() as directory:
            root = tree(directory)
            command = [sys.executable, str(HERE / "build.py"), "check", "--port", str(root)]
            accepted = subprocess.run(command, capture_output=True, text=True)
            (root / "Core.sdc").write_text("set_false_path -from *\n")
            refused = subprocess.run(command, capture_output=True, text=True)
        self.assertEqual(accepted.returncode, 0, accepted.stderr)
        self.assertIn("fes.mister-shell 1.2 accepts", accepted.stdout)
        self.assertEqual(refused.returncode, 1)
        self.assertIn("Core.sdc:1: a port's own timing constraints", refused.stderr)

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
        # Its synchronisers' cuts are reviewed constraints of its own.
        spec = build.port_spec(HERE / "sim/sdram_probe", "mister.sdram-probe")
        self.assertIn(b"set_false_path -to $first", spec.sdc(shell_sources()))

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
                     "port/sys/altddio_out.v", "port/build_id.v"):
            self.assertIn(name, files)
            self.assertEqual(tcl.count("add_fileset_file " + name + " "), 1)
        self.assertIn("add_fileset_file port/sys/hps_io.sv SYSTEM_VERILOG", tcl)
        self.assertNotIn("sys_top", tcl)
        self.assertIn("add_fileset_file port/sys/altddio_out.v VERILOG", tcl)
        self.assertEqual(derived["fes_de25_mister_shell_hw.tcl"]["port_files"], 9)


if __name__ == "__main__":
    unittest.main()

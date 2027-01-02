"""fes.mister-shell's port reader and board spec, on a small upstream-shaped tree."""
from pathlib import Path
import hashlib
import importlib.util
import re
import sys
import tempfile
import types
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
\t\t.phase_shift1("0 ps"),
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


def with_tables(root, files):
    """A port tree with reviewed files (fes/port.sdc, fes/sdram.toml) written into it."""
    root = Path(root)
    for name, data in files.items():
        path = root / name
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_bytes(data.encode() if isinstance(data, str) else data)
    return root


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


def late_nets(text):
    """Names a port connection uses above their declaration in the same module.

    Quartus Pro keeps the implicit net of the first use and drops the later
    declaration with any value it assigns (Warning 16746), which can leave the
    net undriven. Verilator accepts the order, so the sims pass.
    """
    text = re.sub(r"/\*.*?\*/", lambda c: "\n" * c[0].count("\n"), text, flags=re.S)
    text = re.sub(r"//[^\n]*", "", text)
    late = set()
    for module in re.findall(r"^module\b.*?^endmodule\b", text, re.S | re.M):
        declared = {}
        for net in re.finditer(r"^\s*(?:\(\*.*?\*\)\s*)*(?:wire|reg)\b(?:\s+signed)?\s*(?:\[[^\]]*\])?([^;]*);",
                               module, re.M):
            names = re.sub(r"\{[^}]*\}|\[[^\]]*\]", "", net[1])
            for name in re.findall(r"(?:^|,)\s*(\w+)", names):
                declared.setdefault(name, net.start())
        for port in re.finditer(r"\.\w+\s*\(([^()]*)\)", module):
            late |= {name for name in re.findall(r"\b[A-Za-z_]\w*", port[1])
                     if declared.get(name, -1) > port.start()}
    return sorted(late)


def set_phase(root, phase_ps):
    """Give the fixture core's second clock a phase."""
    path = root / "rtl/pll/pll_0002.v"
    text = path.read_text()
    assert text.count('.phase_shift1("0 ps")') == 1
    path.write_text(text.replace('.phase_shift1("0 ps")', f'.phase_shift1("{phase_ps} ps")'))


class ShellNetsTest(unittest.TestCase):
    def test_nets_are_declared_before_a_port_connection_uses_them(self):
        for path in sorted(HERE.glob("*.v")):
            with self.subTest(path.name):
                self.assertEqual(late_nets(path.read_text()), [])

    def test_a_late_declaration_is_found(self):
        used = "    sub sub (.a(level), .b(~ready));\n"
        nets = "    wire [3:0] level = 4'd0;\n    wire spare, ready;\n"
        self.assertEqual(late_nets("module top;\n" + used + nets + "endmodule\n"), ["level", "ready"])
        self.assertEqual(late_nets("module top;\n" + nets + used + "endmodule\n"), [])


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
        self.assertTrue(build.board.stereo_audio(spec))
        self.assertEqual(spec.SDRAM_PADS, "bidir")
        self.assertEqual(spec.GUEST_MEMORY, "core-block-ram")
        self.assertEqual(spec.project_files({}), {"rtl/rom.mif": b"DEPTH = 1;\n"})

    def test_pll_request_is_the_cores_altera_pll_as_one_iopll(self):
        with tempfile.TemporaryDirectory() as directory:
            root = tree(directory)
            set_phase(root, 5820)
            spec = build.port_spec(root, "mister.core", pll_mode="single")
        self.assertEqual(spec.clocks[0].mode, "single")
        self.assertEqual(spec.clocks[0].request["gui_use_coreclk"], "true")
        self.assertEqual(spec.clocks[0].request["gui_number_of_clocks"], "2")
        # The plan's own dividers: given a rate alone, Quartus picks others.
        request, solution = spec.clocks[0].request, spec.clocks[0].plan["single"]
        self.assertEqual(request["gui_en_adv_params"], "true")
        self.assertEqual((request["gui_divide_factor_n"], request["gui_multiply_factor"]),
                         (str(solution["n"]), str(solution["m"])))
        self.assertEqual([request[f"gui_divide_factor_c{index}"] for index in (0, 1)],
                         [str(divider) for divider in solution["c_divs"]])
        self.assertFalse([key for key in request if key.startswith("gui_output_clock_frequency")])
        self.assertEqual(spec.clocks[0].request["gui_phase_shift1"], "5820.0")
        self.assertEqual(spec.clocks[0].request["gui_use_locked"], "true")

    def test_a_phase_is_refused_on_a_pll_that_is_retuned(self):
        refusal = "pll's outclk_1 asks for a phase of -4365 ps, which the DE25 drops when the core retunes this PLL"
        with tempfile.TemporaryDirectory() as directory:
            root = nes_shaped_port(directory)
            nes_profiles(root)
            self.assertEqual(build.check_reviewed(root, "mister.nes-shaped"), [])
            set_phase(root, -4365)
            with self.assertRaisesRegex(build.PortSpecError, refusal):
                build.port_spec(root, "mister.nes-shaped")
            self.assertRegex("; ".join(build.check_reviewed(root, "mister.nes-shaped")), refusal)
        # One that is not keeps its phases.
        with tempfile.TemporaryDirectory() as directory:
            root = tree(directory)
            set_phase(root, -4365)
            self.assertEqual(build.port_spec(root, "mister.core").clocks[0].mode, "single")
            self.assertEqual(build.check_reviewed(root, "mister.core"), [])

    def test_a_generated_plls_frequency_is_compared_as_a_number(self):
        def ip(parameters):
            rows = "".join(f'<i:parameter parameterId="{key}"><i:value>{value}</i:value></i:parameter>'
                           for key, value in parameters.items())
            return (f'<c xmlns:i="{build.IPXACT["i"]}" xmlns:a="{build.IPXACT["a"]}"><a:altera_module_parameters>'
                    f"<i:parameters>{rows}</i:parameters></a:altera_module_parameters><i:busInterfaces>"
                    "<i:busInterface><i:name>outclk0</i:name><i:parameters>"
                    '<i:parameter parameterId="clockRate"><i:value>42954545</i:value></i:parameter>'
                    "</i:parameters></i:busInterface></i:busInterfaces></c>").encode()

        request = {"gui_reference_clock_frequency": "75.000000", "gui_use_locked": "true"}
        output = types.SimpleNamespace(index=0, frequency_mhz=42.954545)
        clock = types.SimpleNamespace(mode="single", module="core_pll", requests={"core_pll": request},
                                      pll=types.SimpleNamespace(outputs=[output]), plan={})

        def generate(**written):
            with tempfile.TemporaryDirectory() as directory, \
                    mock.patch.object(build, "ip_deploy", return_value="ip-deploy"), \
                    mock.patch.object(build.subprocess, "run") as run:
                project = Path(directory)
                run.side_effect = lambda *_, **__: (project / "core_pll.ip").write_bytes(ip({**request, **written}))
                return build._generate_core_pll(clock, project, "quartus_sh")

        # Quartus writes a whole number of MHz back as 75.0.
        self.assertEqual(generate(gui_reference_clock_frequency="75.0")["outputs"][0]["achieved_hz"], 42954545)
        for changed in ({"gui_reference_clock_frequency": "75.000001"}, {"gui_reference_clock_frequency": ""},
                        {"gui_use_locked": "false"}):
            with self.assertRaisesRegex(ValueError, "differs from its request"):
                generate(**changed)

    def test_appends_a_ports_reviewed_constraints_to_the_shells(self):
        with tempfile.TemporaryDirectory() as directory:
            reviewed = b'set_false_path -to [get_registers "${base}|emu|core|sync[0]"]\n'
            spec = build.port_spec(with_tables(tree(directory), {build.PORT_SDC: reviewed}), "mister.core")
            other = build.port_spec(tree(Path(directory) / "other"), "mister.other")
        sources = shell_sources()
        shell = sources[build.SDC]
        combined = spec.sdc_bytes(sources)
        self.assertTrue(combined.startswith(shell))
        self.assertTrue(combined.endswith(b"(its fes/port.sdc).\n" + reviewed))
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
        marker = b"# mister.sdram-probe's reviewed constraints (its fes/port.sdc).\n"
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
        sdc_path = HERE / "sim/sdram_probe" / build.PORT_SDC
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
        with tempfile.TemporaryDirectory() as directory:
            (Path(directory) / build.PORT_SDC).parent.mkdir(parents=True)
            (Path(directory) / build.PORT_SDC).symlink_to("/dev/null")
            with self.assertRaisesRegex(build.PortSpecError, "is a link"):
                build.port_sdc(directory)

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

    def test_a_fractional_clock_gets_one_plain_iopll_within_the_limit(self):
        with tempfile.TemporaryDirectory() as directory:
            # Game Boy's clocks: a VCO of 3,020 MHz brings them closest.
            path = tree(directory) / "rtl/pll/pll_0002.v"
            path.write_text(path.read_text().replace("21.477272", "33.554432").replace("42.954545", "67.108864"))
            spec = build.port_spec(directory, "mister.core")
            clock, = spec.clocks
            self.assertEqual(clock.mode, "single")
            self.assertAlmostEqual(clock.plan["single"]["max_err_ppm"], 33.48, 2)
            self.assertAlmostEqual(clock.plan["single"]["vco_hz"], 3020e6)
            self.assertEqual(spec.IP_FILES, ("fes_mister_core_pll.ip",))
            # From the board's own clock, never from another IOPLL.
            self.assertEqual(clock.request["gui_reference_clock_frequency"], "50.0")
            files, _ = build.component_files(spec, shell_sources())
            for name in ("fes_clock_cascade_ctrl.v", "fes_pll_reconfig_hvio.v", "fes_mister_core_pll.v"):
                self.assertNotIn("port/sys/" + name, files)
            # Further off than the limit it is refused, unless the caller names the plan.
            with mock.patch.object(build, "PLL_LIMIT_PPM", 33.0):
                message = "one IOPLL is 33.5 ppm off the core's clocks; the shell refuses more than 33 ppm"
                self.assertEqual(build.check_reviewed(directory, "mister.core"), [message])
                with self.assertRaisesRegex(build.PortSpecError, message):
                    build.port_spec(directory, "mister.core")
                self.assertEqual(build.port_spec(directory, "mister.core", pll_mode="single").clocks[0].mode, "single")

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
        self.assertEqual(spec.clocks[0].mode, "hvio-cdiv")
        self.assertEqual(spec.IP_FILES, ("fes_mister_core_pll_hvio.ip",))
        self.assertEqual(spec.clocks[0].requests["fes_mister_core_pll_hvio"]["gui_en_hvio_reconf"], "true")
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

    def test_compiles_vhdl_to_the_standard_the_cores_project_names(self):
        with tempfile.TemporaryDirectory() as directory:
            root = tree(directory)
            self.assertEqual(build.port_spec(root, "mister.core").LANGUAGE_ASSIGNMENTS, ())
            (root / "Core.qsf").write_text("set_global_assignment -name TOP_LEVEL_ENTITY sys_top\n"
                                           "set_global_assignment -name VHDL_INPUT_VERSION VHDL_2008\n")
            spec = build.port_spec(root, "mister.core")
            self.assertEqual(spec.LANGUAGE_ASSIGNMENTS, (("VHDL_INPUT_VERSION", "VHDL_2008"),))
            self.assertIn("port-project/VHDL_INPUT_VERSION", spec.EXTERNAL_SHA256)
            for spelling in ('"VHDL_2008"', "{VHDL_2008}"):
                (root / "Core.qsf").write_text(f"set_global_assignment -name VHDL_INPUT_VERSION {spelling}\n")
                quoted = build.port_spec(root, "mister.core")
                self.assertEqual(quoted.LANGUAGE_ASSIGNMENTS, (("VHDL_INPUT_VERSION", "VHDL_2008"),))
                self.assertEqual(quoted.EXTERNAL_SHA256, spec.EXTERNAL_SHA256)
            (root / "Core.qsf").write_text("set_global_assignment -name VHDL_INPUT_VERSION VHDL_2019\n")
            problems = build.check_port(root)
            self.assertEqual(len(problems), 1, problems)
            self.assertIn("VHDL_INPUT_VERSION VHDL_2019", problems[0])
            (root / "Core.qsf").write_text("set_global_assignment -name VHDL_INPUT_VERSION VHDL_1993\n"
                                           "set_global_assignment -name VHDL_INPUT_VERSION VHDL_2008\n")
            self.assertIn("more than one", build.check_port(root)[0])

    def test_gives_framebuffer_ports_to_a_core_with_screen_rotate(self):
        macro = 'set_global_assignment -name VERILOG_MACRO "MISTER_FB=1"\n'
        with tempfile.TemporaryDirectory() as directory:
            root = tree(directory)
            core = root / "Core.sv"
            plain, rotating = core.read_text(), core.read_text().replace("endmodule", "screen_rotate screen_rotate (.*);\nendmodule")
            for text, project, macros in ((plain, macro, {"port": None}), (rotating, "#" + macro, {"port": None}),
                                          (rotating, macro, {"port": "MISTER_FB"})):
                core.write_text(text)
                (root / "Core.qsf").write_text(project)
                spec = build.port_spec(root, "mister.core")
                self.assertEqual(spec.MODELS, macros)
                self.assertEqual("port-project/VERILOG_MACRO" in spec.EXTERNAL_SHA256, macros["port"] is not None)
            files, _ = build.component_files(spec, shell_sources())
        self.assertIn(b"module screen_rotate", files["port/sys/arcade_video.v"])

    def test_the_audio_filter_takes_its_negative_coefficients_through_integers(self):
        """Quartus Pro rounds a negative real that it turns into a vector, and simulation does not show it."""
        source = (build.HERE / "sys/iir_filter.v").read_text()
        for coefficient in ("y0", "y1", "y2"):
            self.assertIn(f"localparam integer pcoeff_{coefficient} = coeff_{coefficient} * 2097152.0;", source)

    def test_passes_through_port_verilog_macros_and_records_identity(self):
        with tempfile.TemporaryDirectory() as directory:
            root = tree(directory)
            (root / "Core.qsf").write_text(
                'set_global_assignment -name VERILOG_MACRO "MISTER_K503=1"\n'
                'set_global_assignment -name VERILOG_MACRO ARCADE_SYS\n'
                '#set_global_assignment -name VERILOG_MACRO "IGNORED_COMMENT=1"\n'
            )
            spec = build.port_spec(root, "mister.core")
            self.assertEqual(spec.VERILOG_MACROS, ("ARCADE_SYS", "MISTER_K503=1"))
            self.assertIn("port-project/VERILOG_MACRO", spec.EXTERNAL_SHA256)
            for project in (
                'set_global_assignment -name VERILOG_MACRO {ARCADE_SYS}\n'
                'set_global_assignment -name VERILOG_MACRO MISTER_K503=1\n',
                'set_global_assignment -name VERILOG_MACRO MISTER_K503=1\n'
                'set_global_assignment -name VERILOG_MACRO "ARCADE_SYS"\n',
            ):
                (root / "Core.qsf").write_text(project)
                other = build.port_spec(root, "mister.core")
                self.assertEqual(other.VERILOG_MACROS, spec.VERILOG_MACROS)
                self.assertEqual(other.EXTERNAL_SHA256["port-project/VERILOG_MACRO"],
                                 spec.EXTERNAL_SHA256["port-project/VERILOG_MACRO"])
            # Combining with screen_rotate + MISTER_FB keeps both in identity.
            core = root / "Core.sv"
            core.write_text(core.read_text().replace("endmodule", "screen_rotate screen_rotate (.*);\nendmodule"))
            (root / "Core.qsf").write_text(
                'set_global_assignment -name VERILOG_MACRO "MISTER_FB=1"\n'
                'set_global_assignment -name VERILOG_MACRO "MISTER_K503=1"\n'
            )
            rotating = build.port_spec(root, "mister.core")
            self.assertEqual(rotating.MODELS, {"port": "MISTER_FB"})
            self.assertEqual(rotating.VERILOG_MACROS, ("MISTER_K503=1",))
            expected = hashlib.sha256(b"MISTER_FB=1\nMISTER_K503=1").hexdigest()
            self.assertEqual(rotating.EXTERNAL_SHA256["port-project/VERILOG_MACRO"], expected)
            # Standalone MISTER_FB=1 without extra port macros preserves the exact legacy digest.
            (root / "Core.qsf").write_text('set_global_assignment -name VERILOG_MACRO "MISTER_FB=1"\n')
            fb_only = build.port_spec(root, "mister.core")
            self.assertEqual(fb_only.VERILOG_MACROS, ())
            self.assertEqual(fb_only.EXTERNAL_SHA256["port-project/VERILOG_MACRO"],
                             hashlib.sha256(b"MISTER_FB=1").hexdigest())

    def test_ignores_upstream_sys_only_verilog_macros(self):
        sys_only = (
            "MISTER_DEBUG_NOHDMI=1",
            "MISTER_DISABLE_ADAPTIVE=1",
            "MISTER_DISABLE_ALSA=1",
            "MISTER_DISABLE_HQ2X=1",
            "MISTER_DISABLE_YC=1",
            "MISTER_DOWNSCALE_NN=1",
            "MISTER_ENABLE_YC=1",
            "MISTER_SMALL_VBUF=1",
            "QUARTUS=1",
        )
        with tempfile.TemporaryDirectory() as directory:
            root = tree(directory)
            (root / "Core.qsf").write_text(
                "".join(f'set_global_assignment -name VERILOG_MACRO "{m}"\n' for m in sys_only)
            )
            self.assertEqual(build.check_port(root), [])
            spec = build.port_spec(root, "mister.core")
            self.assertEqual(spec.VERILOG_MACROS, ())
            self.assertNotIn("port-project/VERILOG_MACRO", spec.EXTERNAL_SHA256)

    def test_refuses_unsupported_conflicting_or_malformed_verilog_macros(self):
        cases = (
            ('set_global_assignment -name VERILOG_MACRO "MISTER_FB_PALETTE=1"\n', "does not support MISTER_FB_PALETTE"),
            ('set_global_assignment -name VERILOG_MACRO "MISTER_DUAL_SDRAM=1"\n', "does not support MISTER_DUAL_SDRAM"),
            ('set_global_assignment -name VERILOG_MACRO "MISTER_FB=0"\n', "only MISTER_FB or MISTER_FB=1"),
            ('set_global_assignment -name VERILOG_MACRO "QUARTUS=0"\n', "defines QUARTUS=1"),
            ('set_global_assignment -name VERILOG_MACRO "MISTER_K503=1"\n'
             'set_global_assignment -name VERILOG_MACRO "MISTER_K503=2"\n', "conflicting values"),
            ('set_global_assignment -name VERILOG_MACRO FOO\n'
             'set_global_assignment -name VERILOG_MACRO FOO=1\n', "conflicting values"),
            ('set_global_assignment -name VERILOG_MACRO "[expr 1]"\n', "unsupported VERILOG_MACRO assignment"),
            ('set_global_assignment -name VERILOG_MACRO "$var"\n', "unsupported VERILOG_MACRO assignment"),
            ('set_global_assignment -name VERILOG_MACRO "FOO=1 2"\n', "unsupported VERILOG_MACRO assignment"),
            ('set_global_assignment -name VERILOG_MACRO "MISTER_FB=1\n', "unsupported VERILOG_MACRO assignment"),
            ('set_global_assignment -name VERILOG_MACRO\n', "unsupported VERILOG_MACRO assignment"),
        )
        with tempfile.TemporaryDirectory() as directory:
            root = tree(directory)
            for project, expected in cases:
                with self.subTest(project=project.strip()):
                    (root / "Core.qsf").write_text(project)
                    problems = build.check_port(root)
                    self.assertEqual(len(problems), 1, problems)
                    self.assertIn(expected, problems[0])

    def test_board_verilog_macro_assignments_emits_and_validates(self):
        board = build.load(build.HERE.parent / "machine/board.py", "de25_machine_board_macro_test")
        plain_spec = types.SimpleNamespace(MODELS={"port": None})
        self.assertEqual(board.verilog_macro_assignments(plain_spec, "port"),
                         "set_global_assignment -name VERILOG_MACRO QUARTUS=1\n")
        port_spec = types.SimpleNamespace(MODELS={"port": "MISTER_FB"}, VERILOG_MACROS=("ARCADE_SYS", "MISTER_K503=1"))
        self.assertEqual(
            board.verilog_macro_assignments(port_spec, "port"),
            "set_global_assignment -name VERILOG_MACRO QUARTUS=1\n"
            "set_global_assignment -name VERILOG_MACRO MISTER_FB=1\n"
            'set_global_assignment -name VERILOG_MACRO "ARCADE_SYS"\n'
            'set_global_assignment -name VERILOG_MACRO "MISTER_K503=1"\n',
        )
        for bad in (("QUARTUS=1",), ("MISTER_FB=1",), ("BAD MACRO=1",), ("$FOO",)):
            with self.subTest(bad=bad):
                with self.assertRaises(ValueError):
                    board.verilog_macro_assignments(
                        types.SimpleNamespace(MODELS={"port": "MISTER_FB"}, VERILOG_MACROS=bad), "port")

    def test_refuses_a_core_that_lists_emus_ports_itself(self):
        with tempfile.TemporaryDirectory() as directory:
            root = tree(directory)
            core = root / "Core.sv"
            text = core.read_text()
            core.write_text(text.replace("module emu;", "module emu\n(\n\t`include \"sys/emu_ports.vh\"\n);"))
            self.assertEqual(build.check_port(root), [])
            core.write_text(text.replace("module emu;", "module emu\n(\n\tinput CLK_50M,\n\tinout  [48:0] HPS_BUS\n);"))
            problems = build.check_port(root)
        self.assertEqual(len(problems), 1, problems)
        self.assertIn("sys/emu_ports.vh", problems[0])

    def test_refuses_an_initial_value_inside_an_always_block(self):
        with tempfile.TemporaryDirectory() as directory:
            root = tree(directory)
            core = root / "Core.sv"
            text = core.read_text()
            core.write_text(text.replace("endmodule", "always @(posedge clk) begin\n\treg [7:0] mod = 0;\n"
                                                      "\tmod <= mod + 1'd1;\nend\nendmodule"))
            problems = build.check_port(root)
        self.assertEqual(len(problems), 1, problems)
        self.assertIn("Core.sv:", problems[0])
        self.assertIn("at module level", problems[0])

    def test_finds_each_initialised_block_variable(self):
        def lines(*source):
            return build.block_initialisers("\n".join(source))
        self.assertEqual(lines("always @(posedge clk) begin : save", " reg a, b = 0;", " reg [1:0] c;",
                               " static reg d = 0;", " int e = 5;", "end"), [2, 4, 5])
        self.assertEqual(lines("always_ff @(posedge clk) begin", " reg [24:1] last[3] = '{'1,'1,'1};",
                               " if(x) begin", "  reg y = 1;", " end", " reg z = 0;", "end"), [2, 4, 6])
        # Later branches of an always block that has no begin of its own.
        self.assertEqual(lines("always @(posedge clk) if(en) q <= d;", "else begin reg x = 0; end", "reg y = 0;"), [2])
        self.assertEqual(lines("always @(posedge clk) if(en) begin q <= d; end", "else if(b) q <= 0;",
                               "else begin reg x = 0; end", "initial begin reg y = 0; end"), [3])
        self.assertEqual(lines("always @(posedge clk) if(en) q <= d;", "`ifdef X", "else begin reg x = 0; end", "`endif"), [3])
        self.assertEqual(lines("always @(posedge clk) if(en) begin : on", " q <= d;", "end :", " on", "else begin reg x = 0; end"), [5])
        self.assertEqual(lines("always @(posedge clk) case(a)", "0: q <= d;", "1: begin reg x = 0; end",
                               "default: begin reg y = 0; end", "endcase", "initial begin reg z = 0; end"), [3, 4])
        # Module level, initial blocks, functions, for headers, automatic and
        # plain assignments are fine, and comments and strings are not code.
        self.assertEqual(lines("reg a = 0;", "initial begin", " integer i = 0;", "end",
                               "always @(posedge clk) a <= 1;", "reg b = 0;",
                               "function f(input x); reg c = 0; begin f = x; end endfunction",
                               "always @(posedge clk) begin", " reg d;", " automatic int e = 0;",
                               " // reg g = 0;", " /* reg h = 0;", " */", ' $display("begin reg k = 0;");',
                               " for(int i=0; i<4; i++) d = a;", " case(a) 0: d = 1; endcase", "end",
                               "reg j = 0;"), [])

    def test_accepts_a_core_that_uses_ddram(self):
        # 1.4 connects DDRAM_* to the HPS window: a core may drive them.
        with tempfile.TemporaryDirectory() as directory:
            root = tree(directory)
            core = root / "Core.sv"
            core.write_text(core.read_text().replace("DDRAM_CLK, ", "").replace(
                "endmodule", "assign DDRAM_CLK = clk;\nendmodule"))
            self.assertEqual(build.check_port(root), [])

    def test_accepts_sdram_through_upstreams_clock_cell(self):
        with tempfile.TemporaryDirectory() as directory:
            root = with_tables(sdram_port(directory), {build.PORT_SDRAM: SDRAM_TABLE})
            self.assertEqual(build.check_port(root), [])
            spec = build.port_spec(root, "mister.core")
        # The cell is the port's own source, unchanged; the shell brings the module.
        self.assertIn(b"sdramclk_ddr", spec.port_files["rtl/core.sv"][1])
        self.assertEqual(spec.GUEST_MEMORY, "board-sdram")

    def test_sdram_chips_sets_the_component_parameter(self):
        # 1.7: a table's chips (1 when absent) becomes the component's
        # SDRAM_CHIPS, which drives DRAM_CS_n[1] from the core's nCS with 2.
        for extra, chips in (("", 1), ("chips = 1\n", 1), ("chips = 2\n", 2)):
            with self.subTest(chips=chips), tempfile.TemporaryDirectory() as directory:
                spec = build.port_spec(with_tables(sdram_port(directory), {build.PORT_SDRAM: SDRAM_TABLE + extra}),
                                       "mister.core")
                files, _ = build.component_files(spec, shell_sources())
                tcl = files["fes_de25_mister_shell_hw.tcl"].decode()
                self.assertEqual(build.sdram_chips(spec.PORT_SDRAM), chips)
                self.assertEqual(tcl.count("add_parameter SDRAM_CHIPS INTEGER"), 1)
                self.assertIn(f"add_parameter SDRAM_CHIPS INTEGER {chips}\n", tcl)
        with tempfile.TemporaryDirectory() as directory:
            spec = build.port_spec(tree(directory), "mister.core")
            files, _ = build.component_files(spec, shell_sources())
            self.assertIn("add_parameter SDRAM_CHIPS INTEGER 1\n", files["fes_de25_mister_shell_hw.tcl"].decode())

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
                         ["the core drives SDRAM_* but forwards SDRAM_CLK without upstream's altddio_out; "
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
        self.assertIn("fes.mister-shell 1.12 accepts", accepted.stdout)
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
        self.assertEqual(lines[1], "  one retunable HVIO IOPLL from CLK_50M")
        for label in ("setting 0", "K=2537933971", "K=2201376898"):
            self.assertEqual(sum(line.startswith(f"  {label} outclk_") for line in lines), 3, planned.stdout)
        self.assertIn("  setting 0 outclk_0: 85.909088 MHz -> ", planned.stdout)
        worst = float(lines[-1].removeprefix("pll worst error: ").removesuffix(" ppm"))
        self.assertLess(worst, build.PLL_LIMIT_PPM)
        self.assertEqual(simple.returncode, 0, simple.stderr)
        self.assertTrue(simple.stdout.startswith("pll mode: single\n"), simple.stdout)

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

    def test_a_settings_file_may_still_say_that_no_first_iopll_feeds_its_pll(self):
        import json
        with tempfile.TemporaryDirectory() as directory:
            root = nes_shaped_port(directory)
            nes_profiles(root)
            settings = root / build.RECONFIG_PROFILES_FILE
            entries = json.loads(settings.read_text())
            plan = build.port_spec(root, "mister.nes-shaped").clocks[0].plan
            settings.write_text(json.dumps({"first_stage": False, "profiles": entries}))
            self.assertEqual(build.port_spec(root, "mister.nes-shaped").clocks[0].plan, plan)
            for keys, message in (({"first_stage": True}, "no IOPLL feeds a core's PLL"),
                                  ({"first_stage": "no"}, "no IOPLL feeds a core's PLL"),
                                  ({"first_stages": False}, "unknown keys")):
                with self.subTest(keys=keys):
                    settings.write_text(json.dumps({**keys, "profiles": entries}))
                    self.assertTrue(any(message in p for p in build.check_port(root)))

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
        self.assertEqual(spec.clocks[0].mode, "hvio-reconfig")
        self.assertTrue(spec.clocks[0].pll.has_reconfig)
        self.assertEqual(spec.clocks[0].pll.fractional_k, 2537933971)
        # One HVIO IOPLL on the board's 50 MHz makes every setting, with counters of its own for each.
        reconfig = spec.clocks[0].plan["hvio_reconfig"]
        self.assertEqual([round(p["err_ppm"], 1) for p in (reconfig["base"], *reconfig["profiles"])], [0.0, 0.0, 32.0])
        self.assertTrue(all(p["err_ppm"] < build.PLL_LIMIT_PPM for p in reconfig["profiles"]))
        self.assertNotEqual(reconfig["profiles"][1]["c_divs"], reconfig["base"]["c_divs"])
        self.assertTrue(all(p["c_mask"] == 0b111 for p in reconfig["profiles"]))
        self.assertEqual(spec.IP_FILES, ("fes_mister_core_pll_hvio.ip",))
        self.assertEqual(spec.clocks[0].requests["fes_mister_core_pll_hvio"]["gui_reference_clock_frequency"], "50.0")
        self.assertNotIn("gui_enable_permit_cal", spec.clocks[0].requests["fes_mister_core_pll_hvio"])
        self.assertEqual(spec.clocks[0].requests["fes_mister_core_pll_hvio"]["gui_operation_mode"], "direct")
        self.assertEqual(spec.clocks[0].requests["fes_mister_core_pll_hvio"]["gui_en_hvio_reconf"], "true")
        self.assertEqual(spec.clocks[0].requests["fes_mister_core_pll_hvio"]["gui_number_of_clocks"], "3")
        self.assertIn(b"fes_mister_core_pll_cfg #(.ENABLE_WAITREQUEST(1)) pll_cfg (", spec.port_files["Core.sv"][1])
        self.assertNotIn("rtl/pll_cfg.v", spec.port_files)
        self.assertIn("port-pll/rtl/pll_cfg.v", spec.EXTERNAL_SHA256)
        self.assertIn("port-pll/fes/pll_reconfig_profiles.json", spec.EXTERNAL_SHA256)
        self.assertIn("port-pll/reconfig-profiles.json", spec.EXTERNAL_SHA256)
        files, derived = build.component_files(spec, shell_sources())
        tcl = files["fes_de25_mister_shell_hw.tcl"].decode()
        self.assertIn("port/sys/fes_pll_reconfig_hvio.v", files)
        self.assertNotIn("port/sys/fes_clock_cascade_ctrl.v", files)
        self.assertIn("port/sys/fes_mister_core_pll.v", files)
        self.assertIn("port/sys/fes_mister_core_pll_cfg.v", files)
        self.assertEqual(tcl.count("add_fileset_file port/sys/fes_mister_core_pll_cfg.v VERILOG"), 1)
        pll_v = files["port/sys/fes_mister_core_pll.v"].decode()
        cfg_v = files["port/sys/fes_mister_core_pll_cfg.v"].decode()
        self.assertIn(".core_avl_address(reconfig_to_pll[11:3])", pll_v)
        self.assertIn(".refclk(refclk), .rst(rst), .locked(hvio_locked)", pll_v)
        self.assertIn("always @(posedge outclk_0 or negedge hvio_locked)", pll_v)
        self.assertIn("locked_sync <= {locked_sync[0], 1'b1};", pll_v)
        self.assertIn("assign locked = locked_sync[1];", pll_v)
        self.assertIn("assign reconfig_from_pll = {55'd0, hvio_locked, avl_rdata};", pll_v)
        self.assertIn("assign reconfig_to_pll = {44'd0, avl_wdata, avl_addr, avl_wr, avl_rd, mgmt_clk};", cfg_v)
        self.assertIn(".NUM_PROFILES(2)", cfg_v)
        self.assertIn("32'd2537933971", cfg_v)
        self.assertIn("32'd2201376898", cfg_v)
        self.assertEqual(derived["fes_de25_mister_shell_hw.tcl"]["port_files"], 12 + len(build.SYS_HELPERS))
        # A retune setting the PLL cannot bring within the limit is refused.
        with mock.patch.object(build, "PLL_LIMIT_PPM", 1e-9):
            with self.assertRaisesRegex(build.PortSpecError, "refuses more than"):
                build.pll_plan(spec.clocks[0].pll, reconfig_profiles=[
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
            self.assertEqual(spec.clocks[0].mode, "hvio-reconfig")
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


def psx_shaped_port(directory):
    """A port shaped like PSX_MiSTer: its DDRAM in the FPGA's own memory, three fixed
    clocks from `pll`, which its table lets be 433 ppm off, and a video clock from
    `pll2` that pll_cfg retunes between NTSC and PAL."""
    import json
    root = tree(directory)
    (root / "Core.sv").write_text(
        "module emu;\n" + TIE_OFFS.replace("{DDRAM_CLK, ", "{") + DRIVES_DDRAM +
        "wire [63:0] reconfig_to_pll, reconfig_from_pll;\n"
        "pll pll\n(\n\t.refclk(CLK_50M)\n);\n"
        "pll2 pll2\n(\n\t.refclk(CLK_50M),\n\t.reconfig_to_pll(reconfig_to_pll),\n"
        "\t.reconfig_from_pll(reconfig_from_pll)\n);\n"
        "pll_cfg pll_cfg\n(\n\t.mgmt_clk(CLK_50M)\n);\nendmodule\n"
    )
    (root / "rtl/pll.v").write_text(
        "module pll (\n\tinput wire refclk,\n\tinput wire rst,\n"
        "\toutput wire outclk_0,\n\toutput wire outclk_1,\n\toutput wire outclk_2,\n"
        "\toutput wire locked\n);\nendmodule\n"
    )
    (root / "rtl/pll/pll_0002.v").write_text(
        'altera_pll #(.fractional_vco_multiplier("true"), .reference_clock_frequency("50.0 MHz"), '
        '.number_of_clocks(3), '
        '.output_clock_frequency0("33.868799 MHz"), .phase_shift0("0 ps"), .duty_cycle0(50), '
        '.output_clock_frequency1("67.737598 MHz"), .phase_shift1("0 ps"), .duty_cycle1(50), '
        '.output_clock_frequency2("101.606398 MHz"), .phase_shift2("0 ps"), .duty_cycle2(50)) '
        'altera_pll_i ();\n'
    )
    (root / "rtl/pll2.v").write_text(
        "module pll2 (\n\tinput wire refclk,\n\tinput wire rst,\n\toutput wire outclk_0,\n"
        "\tinput wire [63:0] reconfig_to_pll,\n\toutput wire [63:0] reconfig_from_pll\n);\nendmodule\n"
    )
    (root / "rtl/pll2").mkdir(parents=True, exist_ok=True)
    (root / "rtl/pll2/pll2_0002.v").write_text(
        'altera_pll #(.fractional_vco_multiplier("true"), .reference_clock_frequency("50.0 MHz"), '
        '.number_of_clocks(1), .output_clock_frequency0("53.693175 MHz"), .phase_shift0("0 ps"), '
        '.duty_cycle0(50)) altera_pll_i ();\n'
    )
    (root / "rtl/pll_cfg.v").write_text("module pll_cfg; endmodule\n")
    (root / "rtl/pll_cfg").mkdir(parents=True, exist_ok=True)
    (root / "rtl/pll_cfg/pll_cfg_0002.v").write_text("altera_pll_reconfig u();\n")
    (root / "fes").mkdir(parents=True, exist_ok=True)
    (root / "fes/pll_reconfig_profiles.json").write_text(json.dumps([
        {"k": 2537930535, "targets_hz": [53693175.0]},
        {"k": 2201376898, "targets_hz": [53203425.0]},
    ]))
    (root / "fes/ddram.toml").write_text(
        'version = 1\nmemory = "fpga"\nclock = 1\n')
    return root


class SecondPllTest(unittest.TestCase):
    def test_psx_shaped_port_builds_a_fixed_pll_and_a_retuned_pll2(self):
        with tempfile.TemporaryDirectory() as directory:
            root = psx_shaped_port(directory)
            self.assertEqual(build.check_port(root), [])
            spec = build.port_spec(root, "mister.psx-shaped")
            plan = build.pll_report(root)
        pll, pll2 = spec.clocks
        self.assertEqual((pll.name, pll.module, pll.mode), ("pll", "fes_mister_core_pll", "single"))
        self.assertEqual((pll2.name, pll2.module, pll2.mode), ("pll2", "fes_mister_core_pll2", "hvio-reconfig"))
        self.assertEqual(spec.IP_FILES, ("fes_mister_core_pll.ip", "fes_mister_core_pll2_hvio.ip"))
        self.assertTrue(all(p["err_ppm"] < build.PLL_LIMIT_PPM for p in pll2.plan["hvio_reconfig"]["profiles"]))
        core = spec.port_files["Core.sv"][1]
        self.assertIn(b"fes_mister_core_pll pll\n(", core)
        self.assertIn(b"fes_mister_core_pll2 pll2\n(", core)
        self.assertIn(b"fes_mister_core_pll_cfg pll_cfg\n(", core)
        for name in ("rtl/pll2.v", "rtl/pll2/pll2_0002.v"):
            self.assertNotIn(name, spec.port_files)
            self.assertIn("port-pll/" + name, spec.EXTERNAL_SHA256)
        self.assertIn("port-pll2/request.json", spec.EXTERNAL_SHA256)
        parameters = build.record_parameters(spec)
        self.assertEqual((parameters["core_pll_mode"], parameters["core_pll2_mode"]), ("single", "hvio-reconfig"))
        files, _ = build.component_files(spec, {path: (ROOT / path).read_bytes() for path in spec.SOURCES
                                                if (ROOT / path).is_file()})
        pll2_v = files["port/sys/fes_mister_core_pll2.v"].decode()
        self.assertNotIn("port/sys/fes_mister_core_pll.v", files)
        self.assertIn("module fes_mister_core_pll2 (", pll2_v)
        self.assertIn("fes_mister_core_pll2_hvio u_hvio (", pll2_v)
        self.assertIn(".NUM_PROFILES(2)", files["port/sys/fes_mister_core_pll_cfg.v"].decode())
        self.assertIn("port/sys/fes_pll_reconfig_hvio.v", files)
        self.assertEqual(plan[0], "pll mode: single")
        self.assertIn("pll2 mode: hvio-reconfig", plan)
        # The shell's signoff names both modules' IOPLL outputs as the core's clocks.
        for clock in ("soc_inst|subsys_periph|fes_scanout|fes_scanout|emu|pll|fes_mister_core_pll_outclk2",
                      "soc_inst|subsys_periph|fes_scanout|fes_scanout|emu|pll2|u_hvio|"
                      "fes_mister_core_pll2_hvio_outclk0"):
            self.assertRegex(clock, "^" + signoff_bases.CORE + "$")

    def test_one_pll_module_at_most_is_retuned(self):
        with tempfile.TemporaryDirectory() as directory:
            root = psx_shaped_port(directory)
            (root / "rtl/pll.v").write_text(
                "module pll (input wire refclk, input wire rst, output wire outclk_0, output wire outclk_1, "
                "output wire outclk_2, output wire locked, "
                "input wire [63:0] reconfig_to_pll, output wire [63:0] reconfig_from_pll);\nendmodule\n"
            )
            self.assertTrue(any("retunes one PLL" in p for p in build.check_port(root)), build.check_port(root))

    def test_a_pll2_module_needs_its_one_instance(self):
        with tempfile.TemporaryDirectory() as directory:
            root = psx_shaped_port(directory)
            core = root / "Core.sv"
            core.write_text(core.read_text().replace("pll2 pll2\n(", "pll2 pll2a\n(", 1)
                            .replace("endmodule\n", "pll2 pll2b (.refclk(CLK_50M));\nendmodule\n"))
            problems = build.check_port(root)
        self.assertTrue(any("exactly one instance of module pll2; found 2" in p for p in problems), problems)


DRIVES_DDRAM = "assign DDRAM_CLK = clk_sys;\n"


class FpgaDdrTest(unittest.TestCase):
    """fes/ddram.toml: the core's DDRAM_* on the board's FPGA-only LPDDR4."""
    TABLE = 'version = 1\nmemory = "fpga"\nclock = 1\n'

    def port(self, directory, table=None, *, drives=True):
        root = tree(directory)
        if drives:
            text = (root / "Core.sv").read_text()
            (root / "Core.sv").write_text(text.replace("{DDRAM_CLK, ", "{").replace("pll pll", DRIVES_DDRAM + "pll pll"))
        if table is not None:
            (root / "fes").mkdir()
            (root / "fes/ddram.toml").write_text(table)
        return root

    def sources(self, spec):
        return {path: (ROOT / path).read_bytes() for path in spec.SOURCES if (ROOT / path).is_file()}

    def test_a_port_without_the_table_has_none_of_it(self):
        with tempfile.TemporaryDirectory() as directory:
            root = self.port(directory)
            spec = build.port_spec(root, "mister.core", pll_mode="single")
            self.assertEqual(build.check_reviewed(root, "mister.core"), [])
        self.assertIs(spec.board, build.board)
        self.assertEqual(spec.SOURCES, build.SOURCES)
        self.assertFalse(build.SOURCES & build.fpga_ddr.SOURCES)
        self.assertNotIn("port_ddram_sha256", build.record_parameters(spec))
        sources = self.sources(spec)
        files, _ = build.component_files(spec, sources)
        self.assertEqual(files["fes_de25_mister_shell.v"], sources[build.SHELL + "fes_de25_mister_shell.v"])
        self.assertEqual(files["fes_mister_ddram.v"], sources[build.SHELL + "fes_mister_ddram.v"])
        self.assertEqual(spec.sdc_bytes(sources), sources[build.SDC])
        for name, data in files.items():
            self.assertNotIn(b"lpddr", data.lower() + name.encode(), name)
            self.assertNotIn(b"fpga_ddr", data, name)

    def test_the_table_swaps_the_shells_ddram_path(self):
        with tempfile.TemporaryDirectory() as directory:
            root = self.port(directory, self.TABLE)
            spec = build.port_spec(root, "mister.core", pll_mode="single")
            self.assertEqual(build.check_reviewed(root, "mister.core"), [])
        self.assertEqual(spec.SOURCES, build.SOURCES | build.fpga_ddr.SOURCES)
        self.assertEqual(spec.FPGA_DDR_HZ, 42954545)
        self.assertFalse(spec.FPGA_DDR_REFERENCE)
        self.assertEqual(build.record_parameters(spec)["port_ddram_sha256"], build.sha(self.TABLE.encode()))
        sources = self.sources(spec)
        files, derived = build.component_files(spec, sources)
        self.assertNotIn("fes_mister_ddram.v", files)
        self.assertIn("fes_mister_lpddr.v", files)
        shell = files["fes_de25_mister_shell.v"].decode()
        self.assertIn("fes_mister_lpddr ddram (", shell)
        self.assertNotIn("ddram_flushing)", shell)
        tcl = files["fes_de25_mister_shell_hw.tcl"].decode()
        self.assertNotIn("fes_mister_ddram.v", tcl)
        self.assertEqual(tcl.count("add_interface_port fpga_ddr "), len(build.fpga_ddr.CONDUIT))
        for name in ("fes_de25_mister_shell.v", "fes_de25_mister_shell_hw.tcl"):
            self.assertEqual(derived[name]["derived_sha256"], build.sha(files[name]))
        sdc = spec.sdc_bytes(sources)
        self.assertTrue(sdc.startswith(sources[build.SDC]))
        self.assertIn(b"lpddr_calibrated", sdc)

    def test_the_board_top_and_script_carry_the_conduit(self):
        ddr = build.fpga_ddr
        script = ("set_interface_property fes_scanout_audio EXPORT_OF fes_scanout.audio\n"
                  "set_interface_property fes_scanout_audio EXPORT_OF subsys_periph.fes_scanout_audio\n")
        result = ddr.board_script(script)
        self.assertIn("EXPORT_OF fes_scanout.fpga_ddr\n", result)
        self.assertIn("EXPORT_OF subsys_periph.fes_scanout_fpga_ddr\n", result)
        top = "//`define ENABLE_LPDDR4B\nmodule golden_top;\nqsys_top soc_inst (\n.a(b));\nendmodule\n"
        result = ddr.board_top(top)
        self.assertTrue(result.startswith("`define ENABLE_LPDDR4B\n"))
        board = (HERE / ddr.BOARD_RTL).read_text()
        for name, _, _ in ddr.CONDUIT:
            self.assertIn(f".fes_scanout_fpga_ddr_{name}(fpga_ddr_{name})", result)
            self.assertRegex(board, r"\b" + ("ddram_clk" if name == "clk" else name) + r"\b[,\n]")
        for pin in ddr.PINS:
            self.assertIn(f".LPDDR4B_{pin}(LPDDR4B_{pin})", result)
        for broken in (top.replace("//`define", "`define"), top + "endmodule\n"):
            with self.assertRaisesRegex(ValueError, "anchor changed"):
                ddr.board_top(broken)

    def test_the_calibration_reader_adds_no_reset_and_no_idle_registers(self):
        ddr = build.fpga_ddr
        board = (HERE / ddr.BOARD_RTL).read_text()
        # One reset synchronizer, the controller's own: the reader runs on the machine's reset.
        self.assertEqual(board.count("fes_de25_top_reset "), 1)
        self.assertIn(".clk(clock50), .reset_n(cal_reset_n), .calibrated(calibrated)", board)
        self.assertIn(".emif_lpddr4b_s0_axi4lite_reset_n_reset_n(cal_reset_n)", board)
        self.assertNotIn("axil_driver_calibration", board)
        shell = ddr.shell_rtl((HERE / "fes_de25_mister_shell.v").read_bytes()).decode()
        self.assertIn("assign fpga_ddr_cal_reset_n = machine_reset_n;", shell)
        # The write channels the reader never uses are constants, not registers.
        for port in ("awvalid(1'b0)", "wvalid(1'b0)", "bready(1'b0)", "araddr(CALIBRATION_STATUS)"):
            self.assertIn(".emif_lpddr4b_s0_axi4lite_" + port, board)
        reader = (HERE / ddr.CALIBRATION_RTL).read_text()
        self.assertEqual(re.findall(r"output reg\s+(\w+)", reader), ["calibrated", "arvalid", "rready"])
        self.assertIn(build.SHELL + ddr.CALIBRATION_RTL, ddr.SOURCES)

    def test_the_controllers_own_constraint_is_reviewed_for_such_a_port_alone(self):
        bases = [b for b in signoff_bases.BASES if b["name"].startswith("fpga-ddr")]
        self.assertEqual([(b["rule"], b["count"], b["minimum"]) for b in bases], [("TMC-20021", 1, 0)])
        row = ["-to [get_registers {fpga_ddr|memory|emif_lpddr4b|emif_qsys_emif_ddr4a_0*arch_0*hmc_core_reg}]",
               "Min delay for this path exists but no max delay was set.",
               "EMIF_Qsys_emif_ddr4a_0_emif_io96b_lpddr4_510_57dosrq.sdc:334 (from IP)"]
        def hits(cells):
            return [b["name"] for b in signoff_bases.BASES if b["rule"] == "TMC-20021" and
                    all(re.fullmatch(pattern, cells[column]) for column, pattern in b["match"].items())]
        self.assertEqual(hits(row), ["fpga-ddr-controller-min-delay-no-max"])
        self.assertEqual(hits([row[0], row[1], row[2].replace(":334", ":335")]), [])
        self.assertEqual(hits([row[0].replace("hmc_core_reg", "hmc_fa_reg"), row[1], row[2]]), [])

    def test_the_controllers_reset_constraints_reach_the_boards_check(self):
        ddr = build.fpga_ddr
        calls = []

        class Scanout:
            marker = 7

            def repair_generated_reset_timing(self, directory, *, extra_reset_sdcs=()):
                calls.append(("repair", extra_reset_sdcs))

            def verify_generated_reset_timing(self, directory, *, extra_reset_sdcs=()):
                calls.append(("verify", extra_reset_sdcs))

        with tempfile.TemporaryDirectory() as directory:
            directory = Path(directory)
            name = ddr.DIRECTORY + "/ip/EMIF_Qsys/controller/altera_reset_controller_1925/synth/altera_reset_controller.sdc"
            for path in (name, "qsys_top/altera_reset_controller.sdc"):
                (directory / "project" / path).parent.mkdir(parents=True)
                (directory / "project" / path).write_text("")
            timing = ddr.ResetTiming(Scanout())
            timing.repair_generated_reset_timing(directory)
            timing.verify_generated_reset_timing(directory)
            self.assertEqual(calls, [("repair", (name,)), ("verify", (name,))])
            self.assertEqual(timing.marker, 7)
            stray = directory / "project" / ddr.DIRECTORY / "other/altera_reset_controller.sdc"
            stray.parent.mkdir()
            stray.write_text("")
            with self.assertRaisesRegex(ValueError, "one reviewed file"):
                timing.verify_generated_reset_timing(directory)
            stray.unlink()
            (directory / "project" / name).unlink()
            with self.assertRaisesRegex(ValueError, "one reviewed file"):
                timing.repair_generated_reset_timing(directory)

    def test_refuses_a_table_that_does_not_fit(self):
        for table, drives, message in (
                (self.TABLE, False, "ties DDRAM_\\* off"),
                (self.TABLE.replace("clock = 1", "clock = 5"), True, "has no output 5"),
                (self.TABLE.replace("clock = 1", "clock = true"), True, "whole number"),
                (self.TABLE.replace("version = 1", "version = 2"), True, "version 1"),
                (self.TABLE.replace("fpga", "hps"), True, "HPS DDR window"),
                (self.TABLE + "extra = 1\n", True, "has the keys"),
                ("version", True, "fes/ddram.toml")):
            with self.subTest(table=table, drives=drives), tempfile.TemporaryDirectory() as directory:
                root = self.port(directory, table, drives=drives)
                with self.assertRaisesRegex(build.PortSpecError, message):
                    build.port_spec(root, "mister.core", pll_mode="single")
                self.assertRegex("; ".join(build.check_reviewed(root, "mister.core")), message)

    def test_refuses_a_pll_too_far_off_from_either_reference(self):
        # Two clocks, 3 to 5: 308.53 ppm off from the 50 MHz and from the memory's reference alike.
        message = "one IOPLL is 308.5 ppm off the core's clocks; the shell refuses more than 200 ppm"
        with tempfile.TemporaryDirectory() as directory:
            root = self.port(directory, self.TABLE)
            path = root / "rtl/pll/pll_0002.v"
            path.write_text(path.read_text().replace("21.477272", "40.012345").replace("42.954545", "66.687242"))
            self.assertEqual(build.check_port(root), [])
            self.assertRegex("; ".join(build.check_reviewed(root, "mister.core")), message)
            with self.assertRaisesRegex(build.PortSpecError, message):
                build.port_spec(root, "mister.core")

    def test_the_pll_takes_the_memorys_reference_when_that_comes_closer(self):
        # PSX's clocks: 432 ppm off from the 50 MHz, 91 from the memory's 166.67 MHz.
        ddr = build.fpga_ddr
        with tempfile.TemporaryDirectory() as directory:
            root = psx_shaped_port(directory)
            table = root / ddr.TABLE
            table.write_text(self.TABLE)
            self.assertEqual(build.check_reviewed(root, "mister.psx-shaped"), [])
            spec = build.port_spec(root, "mister.psx-shaped")
            report = build.pll_report(root)
            # The pin comes with the memory: without that, one IOPLL is too far off.
            table.unlink()
            with self.assertRaisesRegex(build.PortSpecError, "one IOPLL is 432.0 ppm off"):
                build.pll_report(root)
        pll, pll2 = spec.clocks
        self.assertEqual((pll.on_memory_reference, pll2.on_memory_reference), (True, False))
        self.assertAlmostEqual(pll.plan["single"]["max_err_ppm"], 91.0, 1)
        self.assertEqual(pll.request["gui_reference_clock_frequency"], "166.666667")
        self.assertIn("  one IOPLL from the FPGA memory's 166.67 MHz reference: N=14 M=239 VCO 2845.238 MHz", report)
        core = spec.port_files["Core.sv"][1].decode()
        self.assertRegex(core, r"fes_mister_core_pll pll\n\([^;]*\.refclk\(FES_FPGA_DDR_REFCLK\)")
        self.assertRegex(core, r"fes_mister_core_pll2 pll2\n\([^;]*\.refclk\(CLK_50M\)")
        files, _ = build.component_files(spec, self.sources(spec))
        self.assertIn(b"input         CLK_50M,\r\ninput         FES_FPGA_DDR_REFCLK,\r\n", files[ddr.EMU_PORTS])
        shell = files["fes_de25_mister_shell.v"].decode()
        self.assertIn("    input wire fpga_ddr_refclk\n);", shell)
        self.assertIn(".CLK_50M(machine_clk), .FES_FPGA_DDR_REFCLK(fpga_ddr_refclk),", shell)
        self.assertIn(b"add_interface_port fpga_ddr fpga_ddr_refclk refclk Input 1\n",
                      files["fes_de25_mister_shell_hw.tcl"])
        top = "//`define ENABLE_LPDDR4B\nmodule golden_top;\nqsys_top soc_inst (\n.a(b));\nendmodule\n"
        pin = ".fes_scanout_fpga_ddr_refclk(LPDDR4B_REFCLK_p),"
        self.assertIn(pin, ddr.board_top(top, spec.FPGA_DDR_REFERENCE))
        self.assertNotIn(pin, ddr.board_top(top))

    def test_a_pll_on_the_memorys_reference_must_be_in_emu(self):
        with tempfile.TemporaryDirectory() as directory:
            root = psx_shaped_port(directory)
            core = root / "Core.sv"
            core.write_text(core.read_text().replace(".refclk(CLK_50M)", ".refclk(clk_in)", 1))
            message = r"its instance must be in emu, with \.refclk\(CLK_50M\)"
            self.assertRegex("; ".join(build.check_reviewed(root, "mister.psx-shaped")), message)
            with self.assertRaisesRegex(build.PortSpecError, message):
                build.port_spec(root, "mister.psx-shaped")

    def test_refuses_a_retuned_ddram_clock(self):
        with tempfile.TemporaryDirectory() as directory:
            root = nes_shaped_port(directory)
            problems = build.fpga_ddr.problems((b"", {"version": 1, "memory": "fpga", "clock": 0}), True,
                                               build.port.core_pll(root))
        self.assertRegex(problems[0], "retunes the PLL")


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

    def test_a_port_takes_a_keyboard_only_when_its_metadata_lists_it(self):
        shell = {"id": "fes.mister-shell", "major": 1, "minor": 2}
        keyboard = {"id": "fes.keyboard.hid", "major": 1, "minor": 0}
        self.assertEqual(build.port_interfaces({"interfaces": [shell]}), build.port_interfaces())
        self.assertEqual(build.port_interfaces({"interfaces": [shell, keyboard]}),
                         (*build.port_interfaces(), ("fes.keyboard.hid", 1, 0)))
        with self.assertRaisesRegex(build.PortSpecError, "fes.keyboard.hid 1.0 only"):
            build.port_interfaces({"interfaces": [shell, {**keyboard, "minor": 1}]})

    def test_an_arcade_port_leaves_its_rotation_to_the_mra_only_when_its_metadata_says_so(self):
        rotation = {"id": "fes.arcade.rotation", "major": 1, "minor": 0}
        self.assertEqual(build.port_interfaces({"interfaces": [rotation]}),
                         (*build.port_interfaces(), ("fes.arcade.rotation", 1, 0)))
        with self.assertRaisesRegex(build.PortSpecError, "fes.arcade.rotation 1.0 only"):
            build.port_interfaces({"interfaces": [{**rotation, "major": 2}]})

    def test_a_port_takes_a_pad_with_sticks_only_when_its_metadata_says_so(self):
        analog = {"id": "fes.gamepad.analog", "major": 1, "minor": 0}
        self.assertEqual(build.port_interfaces({"interfaces": [analog]}),
                         (*build.port_interfaces(), ("fes.gamepad.analog", 1, 0)))
        with self.assertRaisesRegex(build.PortSpecError, "fes.gamepad.analog 1.0 only"):
            build.port_interfaces({"interfaces": [{**analog, "minor": 1}]})

    def test_a_declared_keyboard_must_be_connected(self):
        def problems(connection, interfaces='{ id = "fes.keyboard.hid", major = 1, minor = 0 }'):
            with tempfile.TemporaryDirectory() as directory:
                root = tree(directory)
                (root / "fes").mkdir()
                (root / "fes/port.toml").write_text(f"interfaces = [{interfaces}]\n")
                top = root / "Core.sv"
                top.write_text(top.read_text().replace("endmodule\n", f"hps_io hps_io ({connection});\nendmodule\n"))
                return [p for p in build.check_port(root) if "keyboard" in p]

        self.assertEqual(problems(".ps2_key(ps2_key)"), [])
        self.assertEqual(problems(".ps2_kbd_clk_out ( kbd_clk )"), [])
        self.assertEqual(problems(".joystick_0(joy)", ""), [])
        for connection in (".joystick_0(joy)", ".ps2_key()", "/* .ps2_key(ps2_key) */"):
            self.assertEqual(len(problems(connection)), 1, connection)
        self.assertIn("1.0 only", problems(".ps2_key(k)", '{ id = "fes.keyboard.hid", major = 2, minor = 0 }')[0])


class PortMachineTest(unittest.TestCase):
    def test_a_port_machine_programs_with_the_shell_profile(self):
        machine = build._machine()
        self.assertEqual(machine.programming_profile, build.PROGRAMMING_PROFILE)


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
        with tempfile.TemporaryDirectory() as directory:
            with self.assertRaisesRegex(build.PortSpecError,
                                        "drives SDRAM_\\* and has no reviewed fes/sdram.toml"):
                build.port_spec(sdram_port(directory), "mister.core")

    def test_a_table_for_a_core_without_sdram_is_refused(self):
        with tempfile.TemporaryDirectory() as directory:
            with self.assertRaisesRegex(build.PortSpecError, "ties SDRAM_\\* off"):
                build.port_spec(with_tables(tree(directory), {build.PORT_SDRAM: SDRAM_TABLE}), "mister.core")

    def test_malformed_tables_are_refused(self):
        for text, message in (
                ("version = 1\ncas_latency = 2\nread_clock = 3\n", "may have capture_clock, chips"),
                (SDRAM_TABLE + "extra = 1\n", "may have capture_clock, chips"),
                (SDRAM_TABLE + "capture_clock = 0\n", "capture_clock is a core PLL output index other than"),
                (SDRAM_TABLE + "capture_clock = -1\n", "capture_clock is a core PLL output index other than"),
                (SDRAM_TABLE + "capture_clock = 1.5\n", "capture_clock is a whole"),
                (SDRAM_TABLE + "capture_clock = 1\nforwarded_clock = 2\n",
                 "capture_clock or forwarded_clock, not both"),
                (SDRAM_TABLE + "chips = 3\n", "chips is 1 or 2"),
                (SDRAM_TABLE + "chips = true\n", "chips is a whole"),
                (SDRAM_TABLE.replace("version = 1", "version = 2"), "version 1"),
                (SDRAM_TABLE.replace("cas_latency = 2", "cas_latency = 1"), "cas_latency is one of 2, 3"),
                (SDRAM_TABLE.replace("cas_latency = 2", "cas_latency = true"), "cas_latency is a whole"),
                (SDRAM_TABLE.replace("read_clock = 3", "read_clock = 3.25"), "whole or half"),
                (SDRAM_TABLE.replace("read_clock = 3", "read_clock = \"3\""), "whole or half"),
                (SDRAM_TABLE.replace("read_clock = 3", "read_clock = 1"), "before CAS latency"),
                (SDRAM_TABLE.replace("controller_clock = 0", "controller_clock = -1"), "PLL output index"),
                (SDRAM_TABLE + "forwarded_clock = -1\n", "other than controller_clock's"),
                (SDRAM_TABLE + "forwarded_clock = 0\n", "other than controller_clock's"),
                (SDRAM_TABLE + "forwarded_clock = true\n", "forwarded_clock is a whole"),
                ("version = ", "fes/sdram.toml: ")):
            with self.subTest(text=text), tempfile.TemporaryDirectory() as directory:
                with self.assertRaisesRegex(build.PortSpecError, message):
                    build.port_sdram(with_tables(directory, {build.PORT_SDRAM: text}))
        with tempfile.TemporaryDirectory() as directory:
            (Path(directory) / build.PORT_SDRAM).parent.mkdir(parents=True)
            (Path(directory) / build.PORT_SDRAM).symlink_to("/dev/null")
            with self.assertRaisesRegex(build.PortSpecError, "is a link"):
                build.port_sdram(directory)

    def test_sdram_timing_is_the_boards_part(self):
        """The shell's chip figures are parts.toml's de25-board entry, the fitted IS42VM16320G-6."""
        from scripts.sim_fes_sdram import load_parts
        part = load_parts()[0]["de25-board"]
        self.assertEqual({cl: {"tck_ns": part["tck_min_ps"][str(cl)] / 1000, "tac_ns": part["t_ac_ps"][str(cl)] / 1000}
                          for cl in (2, 3)}, build.SDRAM_CAS)
        self.assertEqual(part["t_oh_ps"] / 1000, build.SDRAM_TOH_NS)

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

    def test_a_forwarded_clock_is_a_phase_of_the_controller_clock(self):
        def pll(rate=62.5, phase=3556, duty=50):
            return build.port.CorePll(50.0, (build.port.PllOutput(0, 62.5, 0, 50),
                                             build.port.PllOutput(1, rate, phase, duty)), (), False, None, False)
        table = {"version": 1, "cas_latency": 2, "read_clock": 3, "controller_clock": 0, "forwarded_clock": 1}
        self.assertEqual(build.sdram_controller_problems(pll(), table, (), "t"), [])
        # The pin's clock is the output inverted: half of 16 ns after its phase.
        self.assertEqual(build.sdram_pin_phase_ps(pll(), table), 11556)
        self.assertEqual(build.sdram_pin_phase_ps(pll(), dict(table, forwarded_clock=0)), 8000)
        for clocks, changed, profiles, message in (
                (pll(), {"forwarded_clock": 2}, (), "no output 2"),
                (pll(rate=93.75), {}, (), "not outclk_0's rate"),
                (pll(duty=25), {}, (), "at half duty"),
                (pll(phase=8000), {}, (), "rises with outclk_0"),
                (pll(), {"read_clock": 2.5}, (), "on a rising edge"),
                (pll(), {}, [{"k": 1, "targets_hz": [62.5e6, 62.5e6]}], "not retuned")):
            with self.subTest(message=message):
                problems = build.sdram_controller_problems(clocks, dict(table, **changed), profiles, "t")
                self.assertEqual(len(problems), 1)
                self.assertIn(message, problems[0])

    def test_a_reviewed_port_sdc_may_not_time_the_sdram_pins(self):
        for line in ("set_multicycle_path -from [get_clocks DRAM_CLK] -to $c -setup -end 2\n",
                     "set_input_delay -clock x 1 [get_ports {DRAM_DQ[*]}]\n"):
            with self.subTest(line=line), tempfile.TemporaryDirectory() as directory:
                with self.assertRaisesRegex(build.PortSpecError, "names the SDRAM pins"):
                    build.port_sdc(with_tables(directory, {build.PORT_SDC: line}))
        with tempfile.TemporaryDirectory() as directory:
            self.assertIsNotNone(build.port_sdc(with_tables(
                directory, {build.PORT_SDC: "# about DRAM_CLK\nset_false_path -to $x\n"})))

    def test_read_constraints_follow_the_shells_and_precede_the_ports(self):
        reviewed = 'set_false_path -to [get_registers "${base}|emu|core|sync[0]"]\n'
        with tempfile.TemporaryDirectory() as directory:
            root = with_tables(sdram_port(directory), {build.PORT_SDRAM: SDRAM_TABLE, build.PORT_SDC: reviewed})
            spec = build.port_spec(root, "mister.core")
        sources = shell_sources()
        combined = spec.sdc_bytes(sources).decode()
        shell = sources[build.SDC].decode()
        self.assertTrue(combined.startswith(shell))
        read = combined[len(shell):combined.index("# mister.core's reviewed constraints")]
        self.assertIn("set_input_delay -clock DRAM_CLK -max 9.500 $sdram_data", read)
        self.assertIn("set_input_delay -clock DRAM_CLK -min 2.500 $sdram_data", read)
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
            "set_input_delay -clock DRAM_CLK -max 7.000 dq",
            "set_input_delay -clock DRAM_CLK -min 2.500 dq",
            "set_multicycle_path -setup -end 2 -from dq -rise_to ctl",
            "set_multicycle_path -hold -end 0 -from dq -rise_to ctl"])
        refused = run("set ::reference 0\n")
        self.assertNotEqual(refused.returncode, 0)
        self.assertIn("declares an SDRAM read but forwards no SDRAM clock", refused.stderr)
        refused = run("set ::master 0\n")
        self.assertNotEqual(refused.returncode, 0)
        self.assertIn("SDRAM controller clock not found", refused.stderr)

    def test_a_forwarded_clocks_read_names_the_controllers_own_clock(self):
        import shutil
        import subprocess
        if shutil.which("tclsh") is None:
            self.skipTest("tclsh not installed")
        table = {"version": 1, "cas_latency": 2, "read_clock": 3, "controller_clock": 1, "forwarded_clock": 3}
        harness = r"""
set base top
set sdram_reference ref
set sdram_data dq
set ::master top|emu|pll|u_iopll_outclk3
set ::clocks {top|emu|pll|u_iopll_outclk1 top|emu|pll|u_iopll_outclk3 top|emu|pll2|u_iopll_outclk1 other_outclk1}
proc get_collection_size {c} {return [llength $c]}
proc get_clocks {args} {
    set pattern [lindex $args end]
    if {$pattern eq "DRAM_CLK"} {return DRAM_CLK}
    return [lsearch -all -inline $::clocks $pattern]
}
proc get_clock_info {what clock} {if {$what eq "-master_clock"} {return $::master} {return $clock}}
proc set_input_delay {args} {}
proc set_multicycle_path {args} {puts $args}
"""
        def run(prefix):
            with tempfile.TemporaryDirectory() as directory:
                path = Path(directory) / "read.tcl"
                path.write_text(harness + prefix + build.sdram_read_sdc("mister.n64", table).decode())
                return subprocess.run(["tclsh", str(path)], text=True, capture_output=True, timeout=10)
        ran = run("")
        self.assertEqual(ran.returncode, 0, ran.stderr)
        self.assertEqual(ran.stdout.splitlines(), [
            f"-{check} -end {clocks} -from dq -rise_to top|emu|pll|u_iopll_outclk1"
            for check, clocks in (("setup", 2), ("hold", 0))])
        for prefix, message in (("set ::clocks {}\n", "SDRAM controller clock not found"),
                                ("set ::master top|emu|pll|u_iopll_outclk1\n", "forwards its controller clock")):
            with self.subTest(message=message):
                refused = run(prefix)
                self.assertNotEqual(refused.returncode, 0)
                self.assertIn(message, refused.stderr)

    def test_check_reviewed_reports_what_port_spec_would_refuse(self):
        with tempfile.TemporaryDirectory() as directory:
            root = sdram_port(directory)
            self.assertEqual(len(build.check_reviewed(root, "mister.core")), 1)
            self.assertIn("has no reviewed", build.check_reviewed(root, "mister.core")[0])
        with tempfile.TemporaryDirectory() as directory:
            root = with_tables(sdram_port(directory), {build.PORT_SDRAM: SDRAM_TABLE, build.PORT_SDC: "set_x DRAM_DQ\n"})
            problems = build.check_reviewed(root, "mister.core")
        self.assertEqual(len(problems), 1, problems)
        self.assertIn("names the SDRAM pins", problems[0])
        with tempfile.TemporaryDirectory() as directory:
            root = with_tables(sdram_port(directory), {build.PORT_SDRAM: SDRAM_TABLE})
            self.assertEqual(build.check_reviewed(root, "mister.core"), [])
            self.assertIn("ties SDRAM_* off", build.check_reviewed(
                with_tables(tree(directory + "/b"), {build.PORT_SDRAM: SDRAM_TABLE}), "mister.core")[0])

    def test_reviewed_tables_build_with_their_ports(self):
        # A port's table (here NES's shape: CAS 3, word 4 clocks after READ;
        # port tables are in the fork's fes/ folder, ADR 0015) and fes's own
        # probe (CAS 2, falling edge 2.5 clocks after).
        nes_shape = "version = 1\ncas_latency = 3\nread_clock = 4\ncontroller_clock = 0\n"
        with tempfile.TemporaryDirectory() as directory:
            table = build.port_sdram(with_tables(directory, {build.PORT_SDRAM: nes_shape}))[1]
        self.assertEqual(build.sdram_read_multicycle(table, "t"), (2, 0, False))
        probe = build.port_spec(HERE / "sim/sdram_probe", "mister.sdram-probe")
        self.assertEqual(build.sdram_read_multicycle(probe.PORT_SDRAM[1], "t"), (1, 0, True))
        self.assertIn(b"-fall_to $sdram_controller", probe.sdc_bytes(shell_sources()))

    def test_core_pll_wrappers_synchronise_locked_across_all_modes(self):
        import shutil
        import subprocess
        sources = shell_sources()
        with tempfile.TemporaryDirectory() as directory:
            root = tree(directory)
            (root / "rtl/pll_cfg.v").write_text("module pll_cfg; endmodule\n")
            (root / "rtl/pll_cfg").mkdir(parents=True, exist_ok=True)
            (root / "rtl/pll_cfg/pll_cfg_0002.v").write_text("altera_pll_reconfig u();\n")
            (root / "rtl/pll.v").write_text(
                "module pll (input wire refclk, input wire rst, output wire outclk_0, "
                "output wire outclk_1, output wire locked, "
                "input wire [63:0] reconfig_to_pll, output wire [63:0] reconfig_from_pll);\nendmodule\n"
            )
            (root / "Core.sv").write_text(
                "module emu;\n" + TIE_OFFS +
                "wire [63:0] reconfig_to_pll, reconfig_from_pll;\n"
                "pll pll (.refclk(CLK_50M), .reconfig_to_pll(reconfig_to_pll), .reconfig_from_pll(reconfig_from_pll));\n"
                "pll_cfg pll_cfg (.mgmt_clk(CLK_50M));\nendmodule\n"
            )
            (root / "rtl/pll/pll_0002.v").write_text(
                'altera_pll #(.fractional_vco_multiplier("false"), .reference_clock_frequency("50.0 MHz"), '
                '.number_of_clocks(2), .output_clock_frequency0("50.000000 MHz"), '
                '.phase_shift0("0 ps"), .duty_cycle0(50), .output_clock_frequency1("25.000000 MHz"), '
                '.phase_shift1("0 ps"), .duty_cycle1(50)) altera_pll_i ();\n'
            )
            integer_reconf = build.port_spec(root, "mister.core")
        with tempfile.TemporaryDirectory() as directory:
            tree(directory)
            (Path(directory) / "rtl/pll.v").write_text(
                "module pll (input wire refclk, input wire rst, output wire outclk_0, output wire locked);\nendmodule\n"
            )
            (Path(directory) / "rtl/pll/pll_0002.v").write_text(
                'altera_pll #(.fractional_vco_multiplier("true"), .reference_clock_frequency("50.0 MHz"), '
                '.number_of_clocks(1), .output_clock_frequency0("12.288000 MHz"), '
                '.phase_shift0("0 ps"), .duty_cycle0(50)) altera_pll_i ();\n'
            )
            cdiv = build.port_spec(Path(directory), "mister.core", pll_mode="hvio-cdiv")
        with tempfile.TemporaryDirectory() as directory:
            nes_root = nes_shaped_port(directory)
            nes_profiles(nes_root)
            fractional_reconf = build.port_spec(nes_root, "mister.nes-shaped")

        has_verilator = shutil.which("verilator") is not None
        # The power-up value of locked_sync is required and asserted below.
        # Use the same feature probe as shell simulation for Verilator versions
        # that diagnose procedural updates of registers with initial values.
        init_flags = []
        if has_verilator and "PROCASSINIT" in load("sim").optional_waivers():
            init_flags.append("-Wno-PROCASSINIT")
        stubs = (
            "module fes_mister_core_pll_hvio(\n"
            "  input wire refclk, input wire rst, output wire locked,\n"
            "  input wire [8:0] core_avl_address, input wire core_avl_clk, input wire core_avl_read,\n"
            "  output wire [7:0] core_avl_readdata, input wire core_avl_write, input wire [7:0] core_avl_writedata,\n"
            "  output wire outclk_0, output wire outclk_1, output wire outclk_2\n"
            ");\n"
            "  /* verilator lint_off UNUSEDSIGNAL */ wire _u = ^{refclk, rst, core_avl_address, core_avl_clk, core_avl_read, core_avl_write, core_avl_writedata}; /* verilator lint_on UNUSEDSIGNAL */\n"
            "  assign outclk_0 = refclk; assign outclk_1 = refclk; assign outclk_2 = refclk;\n"
            "  assign locked = !rst; assign core_avl_readdata = 8'd0;\nendmodule\n"
        )

        for mode, spec, expected_snippet in (
            ("hvio-cdiv", cdiv, "locked_sync <= {locked_sync[0], init_done};"),
            ("hvio-reconfig", fractional_reconf, "locked_sync <= {locked_sync[0], 1'b1};"),
            ("hvio-reconfig-integer", integer_reconf, "locked_sync <= {locked_sync[0], 1'b1};"),
        ):
            with self.subTest(mode=mode):
                files, _ = build.component_files(spec, sources)
                pll_v = files["port/sys/fes_mister_core_pll.v"].decode()
                self.assertIn("(* async_reg = \"true\"", pll_v)
                self.assertIn("reg [1:0] locked_sync = 2'b00;", pll_v)
                self.assertIn("assign locked = locked_sync[1];", pll_v)
                self.assertIn(expected_snippet, pll_v)
                if mode.startswith("hvio-reconfig"):
                    self.assertNotIn("hvio_locked)\n    assign locked", pll_v)
                    self.assertIn("hvio_locked, avl_rdata};", pll_v)
                if has_verilator:
                    with tempfile.TemporaryDirectory() as d:
                        d_path = Path(d)
                        wrapper = d_path / "fes_mister_core_pll.v"
                        wrapper.write_text(pll_v)
                        stub_path = d_path / "stubs.v"
                        stub_path.write_text(stubs)
                        rtl_args = [str(wrapper), str(stub_path)]
                        for key, text in files.items():
                            if key.startswith("port/sys/fes_") and key != "port/sys/fes_mister_core_pll.v":
                                p = d_path / Path(key).name
                                p.write_bytes(text)
                                rtl_args.append(str(p))
                        lint = subprocess.run(
                            ["verilator", "--lint-only", "-Wall", "-Wno-DECLFILENAME", "-Wno-SYNCASYNCNET",
                             "-Wno-PINCONNECTEMPTY", "-Wno-PINMISSING", "-Wno-UNUSEDSIGNAL",
                             *init_flags, "--top-module", "fes_mister_core_pll", *rtl_args],
                            capture_output=True, text=True,
                        )
                        self.assertEqual(lint.returncode, 0, lint.stderr)

    def test_shell_sdc_audio_and_locked_sync_across_all_pll_modes(self):
        import shutil
        import subprocess
        if shutil.which("tclsh") is None:
            self.skipTest("tclsh not installed")
        base = "soc_inst|subsys_periph|fes_scanout|fes_scanout"
        sdc_text = (HERE / "mister-shell-clocks.sdc").read_text()

        def run_sdc(mode_regs, mode_pins, clocks=None):
            reg_map = {
                f"{base}|core_reset_source": ["core_reset_source"],
                f"{base}|exec_reset_source": ["exec_reset_source"],
                f"{base}|gp_crossing|request_toggle": ["r0"],
                f"{base}|gp_crossing|request_seen": ["r1"],
                f"{base}|gp_crossing|reply_toggle": ["r2"],
                f"{base}|gp_crossing|reply_seen": ["r3"],
                f"{base}|video_ready_source": ["r4"],
                f"{base}|capture|pic_valid_r": ["r5"],
                f"{base}|capture|reset_source": ["r6"],
                f"{base}|capture|wr_toggle": ["r7"],
                f"{base}|capture|rd_ack": ["r8"],
                f"{base}|display|memory|hdmi_vsync_toggle": ["r9"],
                f"{base}|display|memory|hdmi_line16_toggle": ["r10"],
                f"{base}|window_control|drained_source": ["r11"],
                f"{base}|window_control|held_source": ["r12"],
                f"{base}|window_control|fault_request": ["r13"],
                f"{base}|window_control|fault_ack": ["r14"],
                f"{base}|window_control|granted": ["r15"],
                f"{base}|window_control|clear_toggle": ["r16"],
                f"{base}|audio_toggle": ["audio_toggle"],
                f"{base}|audio_seen": ["audio_seen"],
                f"{base}|aspect|core_toggle": ["ast"],
                f"{base}|aspect|seen": ["ass"],
                f"{base}|aspect|core_shape[*]": ["asc" + str(i) for i in range(28)],
                f"{base}|aspect|shape_q[*]": ["asq" + str(i) for i in range(28)],
                f"{base}|audio_cap_toggle": ["audio_cap_toggle"],
                f"{base}|audio_cap_seen": ["audio_cap_seen"],
                f"{base}|file_burst|commit_a": ["fca"],
                f"{base}|file_burst|commit_b": ["fcb"],
                f"{base}|file_burst|done_a": ["fda"],
                f"{base}|file_burst|done_b": ["fdb"],
                f"{base}|file_burst|count_a[*]": ["fna" + str(i) for i in range(11)],
                f"{base}|file_burst|count_b[*]": ["fnb" + str(i) for i in range(11)],
                f"{base}|file_burst|held_a[*]": ["fha" + str(i) for i in range(11)],
                f"{base}|file_burst|held_b[*]": ["fhb" + str(i) for i in range(11)],
                f"{base}|emu|*|video_calc|vid_htime[*]": ["w0"],
                f"{base}|emu|*|video_calc|dout[*]": ["d0"],
                f"{base}|gp_crossing|request_payload[*]": ["p" + str(i) for i in range(32)],
                f"{base}|gp_crossing|core_gpo[*]": ["c" + str(i) for i in range(32)],
                f"{base}|gp_crossing|reply_payload[*]": ["q" + str(i) for i in range(32)],
                f"{base}|gp_crossing|gpi[*]": ["g" + str(i) for i in range(32)],
                f"{base}|capture|desc_eof": ["ce0"],
                f"{base}|capture|desc_field": ["desc_f"],
                f"{base}|capture|desc_interlaced": ["desc_i"],
                f"{base}|capture|desc_y[*]": ["desc_y" + str(i) for i in range(10)],
                f"{base}|capture|desc_w[*]": ["desc_w" + str(i) for i in range(10)],
                f"{base}|capture|desc_h[*]": ["desc_h" + str(i) for i in range(10)],
                f"{base}|capture|desc_beats[*]": ["desc_beats" + str(i) for i in range(7)],
                f"{base}|capture|desc_bank": ["desc_bank"],
                f"{base}|capture|rd_eof": ["re0"],
                f"{base}|capture|rd_field": ["rd_f"],
                f"{base}|capture|rd_interlaced": ["rd_i"],
                f"{base}|capture|rd_y[*]": ["rd_y" + str(i) for i in range(10)],
                f"{base}|capture|rd_w[*]": ["rd_w" + str(i) for i in range(10)],
                f"{base}|capture|rd_h[*]": ["rd_h" + str(i) for i in range(10)],
                f"{base}|capture|rd_beats[*]": ["rd_beats" + str(i) for i in range(7)],
                f"{base}|capture|rd_bank": ["rd_bank"],
                f"{base}|capture|pic_w_r[*]": ["pw" + str(i) for i in range(20)],
                f"{base}|transport|picture_q[*]": ["pq" + str(i) for i in range(20)],
                f"{base}|core_signed": [f"{base}|core_signed"],
                f"{base}|core_left[*]": [f"{base}|core_left[{i}]" for i in range(16)],
                f"{base}|core_right[*]": [f"{base}|core_right[{i}]" for i in range(16)],
                f"{base}|core_mix[*]": [f"{base}|core_mix[{i}]" for i in range(2)],
                f"{base}|signed_q": [f"{base}|signed_q"],
                f"{base}|left_q[*]": [f"{base}|left_q[{i}]" for i in range(16)],
                f"{base}|right_q[*]": [f"{base}|right_q[{i}]" for i in range(16)],
                f"{base}|mix_q[*]": [f"{base}|mix_q[{i}]" for i in range(2)],
                f"{base}|audio_cap_hold_l[*]": [f"{base}|audio_cap_hold_l[{i}]" for i in range(16)],
                f"{base}|audio_cap_hold_r[*]": [f"{base}|audio_cap_hold_r[{i}]" for i in range(16)],
                f"{base}|audio_cap_sys_l[*]": [f"{base}|audio_cap_sys_l[{i}]" for i in range(16)],
                f"{base}|audio_cap_sys_r[*]": [f"{base}|audio_cap_sys_r[{i}]" for i in range(16)],
                f"{base}|window_control|base_lo[*]": ["wb" + str(i) for i in range(20)],
                f"{base}|window_control|base_machine[*]": ["wm" + str(i) for i in range(20)],
                f"{base}|window_control|fault_launch[*]": ["wf" + str(i) for i in range(5)],
                f"{base}|window_control|machine_fault[*]": ["wfq" + str(i) for i in range(5)],
                "fes_audio_inst|audio|held_sample[*]": ["hs"],
                "fes_audio_inst|audio|pcm[*]": ["pc"],
                "fes_audio_inst|audio|request": ["ar"],
                "fes_audio_inst|audio|acknowledge": ["aa"],
                "fes_video_inst|fault": ["vf"],
                "fes_audio_inst|mute": ["am"],
                "fes_audio_inst|audio|lock_meta": ["lm"],
                "fes_audio_inst|audio|lock_sync": ["ls"],
                "fes_audio_inst|audio|serializer|phase[1]": ["ph1"],
                "fes_audio_inst|audio|serializer|phase[7]": ["ph7"],
                "fes_audio_inst|audio|serializer|sdata": ["sd"],
                "fes_machine_pll|machine_pll|tennm_ph2_iopll~pll_ctrl_reg": ["ml"],
                **mode_regs,
            }
            pin_map = {
                f"{base}|core_reset_sync[0]|d": ["cr0d"],
                f"{base}|gp_crossing|request_sync[0]|d": ["gr0d"],
                f"{base}|gp_crossing|request_echo[0]|d": ["ge0d"],
                f"{base}|gp_crossing|reply_sync[0]|d": ["gp0d"],
                f"{base}|gp_crossing|reply_echo[0]|d": ["gpe0d"],
                f"{base}|transport|video_ready_sync[0]|d": ["vr0d"],
                f"{base}|transport|picture_valid_sync[0]|d": ["pv0d"],
                f"{base}|capture|vid_reset_sync[0]|d": ["cvr0d"],
                f"{base}|capture|rd_toggle_sync[0]|d": ["crt0d"],
                f"{base}|capture|wr_ack_sync[0]|d": ["cwa0d"],
                f"{base}|display|execution_sync[0]|d": ["de0d"],
                f"{base}|hdmi_vsync_sync[0]|d": ["hv0d"],
                f"{base}|hdmi_line16_sync[0]|d": ["hl0d"],
                f"{base}|window_control|drained_sync[0]|d": ["wd0d"],
                f"{base}|window_control|held_sync[0]|d": ["wh0d"],
                f"{base}|window_control|fault_request_sync[0]|d": ["wfr0d"],
                f"{base}|window_control|fault_ack_sync[0]|d": ["wfa0d"],
                f"{base}|window_control|granted_sync[0]|d": ["wg0d"],
                f"{base}|window_control|clear_sync[0]|d": ["wc0d"],
                f"{base}|audio_toggle_sync[0]|d": ["at0d"],
                f"{base}|audio_cap_toggle_sync[0]|d": ["act0d"],
                f"{base}|audio_cap_ack_sync[0]|d": ["aca0d"],
                f"{base}|file_burst|commit_a_sync[0]|d": ["fca0d"],
                f"{base}|file_burst|commit_b_sync[0]|d": ["fcb0d"],
                f"{base}|file_burst|done_a_sync[0]|d": ["fda0d"],
                f"{base}|file_burst|done_b_sync[0]|d": ["fdb0d"],
                f"{base}|audio_ack_sync[0]|d": ["aa0d"],
                f"{base}|aspect|toggle_sync[0]|d": ["ast0d"],
                f"{base}|aspect|ack_sync[0]|d": ["asa0d"],
                f"{base}|link|out_vs_sync[0]|d": ["ov0d"],
                f"{base}|link|core_vs_sync[0]|d": ["cv0d"],
                f"{base}|emu|*|video_calc|vs_sync|d": ["vcs"],
                f"{base}|emu|*|video_calc|hs_sync|d": ["hcs"],
                f"{base}|emu|*|video_calc|de_sync|d": ["dcs"],
                f"{base}|emu|*|video_calc|vs_hdmi_sync|d": ["vhcs"],
                "fes_audio_inst|audio|request_meta|d": ["rmd"],
                "fes_audio_inst|audio|ack_meta|d": ["amd"],
                "fes_audio_inst|fault_sync[0]|d": ["fsd"],
                "fes_audio_inst|audio|hold_meta|d": ["hmd"],
                "fes_audio_inst|audio|lock_meta|aclr": ["lmclr"],
                "fes_audio_inst|audio|lock_sync|aclr": ["lsclr"],
                "fes_audio_inst|audio|serializer|phase[1]|clk": ["p1c"],
                "fes_audio_inst|audio|serializer|phase[1]|q": ["p1q"],
                "fes_audio_inst|audio|serializer|phase[7]|clk": ["p7c"],
                "fes_audio_inst|audio|serializer|phase[7]|q": ["p7q"],
                **mode_pins,
            }
            with tempfile.TemporaryDirectory() as d:
                d_path = Path(d)
                (d_path / "clocks.sdc").write_text("# stub clocks.sdc\n")
                (d_path / "mister-shell-clocks.sdc").write_text(sdc_text)
                lines = ["array set ::_REGS_LUT {", *(
                    "  {" + k + "} {" + " ".join("{" + x + "}" for x in v) + "}" for k, v in reg_map.items()
                ), "}", "array set ::_PINS_LUT {", *(
                    "  {" + k + "} {" + " ".join("{" + x + "}" for x in v) + "}" for k, v in pin_map.items()
                ), "}", "array set ::_CLOCKS_LUT {", *(
                    "  {" + k + "} {" + " ".join("{" + x + "}" for x in v) + "}" for k, v in (clocks or {}).items()
                ), "}"]
                tcl = "\n".join(lines) + r"""
proc 0 {} {return {[0]}}
proc * {} {return {[*]}}
proc _resolve {arrName args} {
    upvar #0 $arrName lut
    set out {}
    set pats [lindex $args end]
    foreach p $pats {
        if {[info exists lut($p)]} {
            foreach item $lut($p) {lappend out $item}
        }
    }
    return $out
}
proc get_registers {args} {return [_resolve ::_REGS_LUT {*}$args]}
proc get_keepers {args} {return [_resolve ::_REGS_LUT {*}$args]}
proc get_pins {args} {return [_resolve ::_PINS_LUT {*}$args]}
proc get_ports {args} {return [lindex $args end]}
proc get_fanouts {col} {return {}}
proc foreach_in_collection {var col body} {upvar 1 $var item; foreach item $col {uplevel 1 $body}}
proc get_object_info {args} {return [lindex $args end]}
proc get_node_info {args} {return ""}
proc get_collection_size {col} {return [llength $col]}
proc set_false_path {args} {lappend ::CALLS [list set_false_path $args]}
proc set_net_delay {args} {lappend ::CALLS [list set_net_delay $args]}
proc set_data_delay {args} {lappend ::CALLS [list set_data_delay $args]}
proc set_max_skew {args} {lappend ::CALLS [list set_max_skew $args]}
proc set_max_delay {args} {lappend ::CALLS [list set_max_delay $args]}
proc set_min_delay {args} {lappend ::CALLS [list set_min_delay $args]}
proc set_multicycle_path {args} {lappend ::CALLS [list set_multicycle_path $args]}
proc set_clock_groups {args} {lappend ::CALLS [list set_clock_groups $args]}
proc get_clocks {args} {return [_resolve ::_CLOCKS_LUT {*}$args]}
proc create_generated_clock {args} {}
proc set_output_delay {args} {}
set ::CALLS {}
source [file join [file dirname [info script]] mister-shell-clocks.sdc]
foreach c $::CALLS {puts $c}
"""
                script = d_path / "run.tcl"
                script.write_text(tcl)
                res = subprocess.run(["tclsh", str(script)], text=True, capture_output=True, timeout=10)
                self.assertEqual(res.returncode, 0, res.stderr)
                return res.stdout.splitlines()

        # Verify every PLL mode executes cleanly and emits exact locked_sync / audio_sample constraints.
        single_out = run_sdc({}, {})
        self.assertTrue(any("audio_toggle_sync0|d" in l or "at0d" in l for l in single_out))
        self.assertTrue(any("aa0d" in l for l in single_out))
        audio_mc = [l for l in single_out if "set_multicycle_path" in l and f"{base}|signed_q" in l]
        self.assertEqual(len(audio_mc), 1, single_out)
        self.assertFalse(any("set_min_delay" in l and f"{base}|signed_q" in l for l in single_out))
        # The PCM handshake holds a sample 40 ns past its last read: early by 10 ns at most.
        self.assertEqual([l for l in single_out if "set_min_delay" in l and "hs" in l.split()],
                         ["set_min_delay {-10.000 -from hs -to pc}"])
        self.assertFalse(any("locked_sync" in l for l in single_out))
        # One PLL module: CLK_VIDEO is clk_sys, so the core vsync path is timed.
        self.assertFalse(any("cv0d" in l for l in single_out))
        self.assertFalse(any("cv0d" in l for l in run_sdc({}, {}, {f"{base}|emu|pll|*": ["c1x"]})))
        self.assertEqual([l for l in run_sdc({}, {}, {f"{base}|emu|pll|*": ["c1x"], f"{base}|emu|pll2|*": ["cvid"]})
                          if "cv0d" in l], ["set_false_path {-to cv0d}"])
        # One PLL module: no clock groups. Two: pll and pll2 asynchronous, whole.
        self.assertFalse(any("set_clock_groups" in l for l in run_sdc({}, {}, {
            f"{base}|emu|pll|*": ["c1x", "c2x"]})))
        groups = [l for l in run_sdc({}, {}, {
            f"{base}|emu|pll|*": ["c1x", "c2x"], f"{base}|emu|pll2|*": ["cvid"]}) if "set_clock_groups" in l]
        self.assertEqual(groups, ["set_clock_groups {-asynchronous -group {c1x c2x} -group cvid}"])

        # A wrapper's locked_sync[0] is cut from that wrapper's own
        # u_avl|init_done, which only divider modulation has.
        pll, pll2 = f"{base}|emu|pll", f"{base}|emu|pll2"
        locked_d = f"{base}|emu|*|locked_sync[0]|d"
        hvio = {f"{base}|emu|*u_hvio|fes_mister_core_pll*_hvio|tennm_ph2_iopll~pll_ctrl_reg": ["hl"]}
        retuned = {**hvio, f"{base}|emu|*u_reconfig|lock_sync[0]": ["rl"]}
        modulated = {**hvio, f"{base}|emu|*u_avl|lock_sync[0]": ["al"]}
        for mode, regs, pins, expect, locks in (
            ("hvio-cdiv", {**modulated, f"{pll}|u_avl|init_done": ["avl_init_reg"]},
             {f"{base}|emu|*|dps_rst_sync[*]|aclr": ["dr"], locked_d: [f"{pll}|locked_sync[0]|d"]},
             [("avl_init_reg", pll)], ["al"]),
            ("hvio-reconfig", retuned, {locked_d: [f"{pll}|locked_sync[0]|d"]}, [], ["rl"]),
            # Two PLL modules, each cut from its own ready register if it has one.
            ("cdiv-and-reconfig", {**modulated, **retuned, f"{pll}|u_avl|init_done": ["avl_init_reg"]},
             {f"{base}|emu|*|dps_rst_sync[*]|aclr": ["dr"],
              locked_d: [f"{pll}|locked_sync[0]|d", f"{pll2}|locked_sync[0]|d"]},
             [("avl_init_reg", pll)], ["al", "rl"]),
        ):
            with self.subTest(mode=mode):
                pins = {f"{base}|emu|*|locked_sync[*]|aclr": ["ls_aclr0", "ls_aclr1"], **pins}
                out = run_sdc(regs, pins)
                self.assertTrue(any("set_false_path" in l and "ls_aclr0" in l for l in out))
                d_cuts = [l for l in out if "set_false_path" in l and "locked_sync" in l and "aclr" not in l]
                self.assertEqual(len(d_cuts), len(expect), out)
                for (launch, wrapper), cut in zip(expect, d_cuts):
                    self.assertIn(f"-from {launch} -to ", cut)
                    self.assertIn(f"{wrapper}|locked_sync", cut)
                self.assertEqual([l for l in out if "-from hl " in l],
                                 [f"set_false_path {{-from hl -to {lock}}}" for lock in locks])
        # An HVIO IOPLL's lock that no synchroniser takes stops the build.
        with self.assertRaisesRegex(AssertionError, "HVIO lock synchroniser changed"):
            run_sdc(hvio, {})
        bad = {f"{base}|emu|*|locked_sync[*]|aclr": ["ls_aclr0"], locked_d: [f"{pll}|locked_sync[0]~DUP|d"]}
        with self.assertRaises(AssertionError):
            run_sdc({}, bad)

    def test_signoff_bases_cover_audio_sample_crossings_and_hold_multicycle(self):
        from boards.de25nano.scanout import machine_findings as mf
        sdc_text = (HERE / "mister-shell-clocks.sdc").read_text()
        prefix = "soc_inst|subsys_periph|fes_scanout|fes_scanout|"
        core_clk = prefix + "emu|pll|u_hvio|fes_mister_core_pll_hvio_outclk0"
        machine_clk = "fes_machine_pll|machine_pll_refclk"
        cdc = (
            "Status: Failed\n"
            "; CDC-50001 - 1-Bit Asynchronous Transfer Not Synchronized ; High ; 1 ; 0 ; synchronizer ;\n"
            "; CDC-50001 - 1-Bit Asynchronous Transfer Not Synchronized ;\n"
            "; From ; To ; From Clock ; To Clock ; Synchronizer Chain Length ; Waived ;\n"
            f"; {prefix}core_signed {prefix}core_left[0] ; {prefix}signed_q {prefix}left_q[0] ; {core_clk} ; {machine_clk} ; 1 ; ;\n"
        )
        tmc19 = (
            "Status: Failed\n"
            "; TMC-20019 - Hold Multicycle Exceptions Found Without Setup Multicycle ; Medium ; 1 ; 0 ; timing ;\n"
            "; TMC-20019 - Hold Multicycle Exceptions Found Without Setup Multicycle ;\n"
            "; Exception ; Message ; Waived ;\n"
            f"; -from [get_registers {{{prefix}core_signed {prefix}core_left[*] {prefix}core_right[*] {prefix}core_mix[*]}}] -to [get_registers {{{prefix}signed_q {prefix}left_q[*] {prefix}right_q[*] {prefix}mix_q[*]}}] ; "
            "Hold multicycle for this path exists but no setup multicycle was set. ; ;\n"
        )
        tmc21 = (
            "Status: Failed\n"
            "; TMC-20021 - Max Delay Exceptions Found Without Min Delay ; Medium ; 1 ; 0 ; timing ;\n"
            "; TMC-20021 - Max Delay Exceptions Found Without Min Delay ;\n"
            "; Exception ; Message ; Waived ;\n"
            f"; -from [get_registers {{{prefix}core_signed {prefix}core_left[*] {prefix}core_right[*] {prefix}core_mix[*]}}] -to [get_registers {{{prefix}signed_q {prefix}left_q[*] {prefix}right_q[*] {prefix}mix_q[*]}}] ; "
            "Max delay for this path exists but no min delay was set. ; ;\n"
        )
        audio_bases = [b for b in signoff_bases.BASES if b["name"].startswith("audio-sample")]
        entries = mf.review(cdc + tmc19 + tmc21, sdc_text, audio_bases, mf.PORT_POLICY)
        by_rule = {e["id"]: {g["name"]: g["rows"] for g in e["groups"] if g["rows"]} for e in entries}
        self.assertEqual(by_rule, {
            "CDC-50001": {"audio-sample": 1},
            "TMC-20019": {"audio-sample-hold-multicycle": 1},
            "TMC-20021": {"audio-sample-max-delay-no-min": 1},
        })
        # A core on the FPGA memory's reference has the first two findings and no third.
        capture = (
            "Status: Failed\n"
            "; TMC-20021 - Max Delay Exceptions Found Without Min Delay ; Medium ; 1 ; 0 ; timing ;\n"
            "; TMC-20021 - Max Delay Exceptions Found Without Min Delay ;\n"
            "; Exception ; Message ; Waived ;\n"
            f"; -from [get_registers {{{prefix}capture|desc_eof {prefix}capture|desc_bank {prefix}capture|desc_y[*]}}] -to [get_registers {{{prefix}capture|rd_eof}}] ; "
            "Max delay for this path exists but no min delay was set. ; ;\n"
        )
        descriptor = next(b for b in signoff_bases.BASES if b["name"] == "capture-desc")
        for flag in ("field", "interlaced"):
            for index, side in enumerate(("desc", "rd")):
                endpoint = f"capture|{side}_{flag}"
                self.assertIn(endpoint, sdc_text)
                self.assertRegex(prefix + endpoint, descriptor["match"][index])
        with_capture = audio_bases + [b for b in signoff_bases.BASES if b["name"] == "capture-desc-max-delay-no-min"]
        entries = mf.review(cdc + tmc19 + capture, sdc_text, with_capture, mf.PORT_POLICY)
        by_rule = {e["id"]: {g["name"]: g["rows"] for g in e["groups"] if g["rows"]} for e in entries}
        self.assertEqual(by_rule["TMC-20021"], {"capture-desc-max-delay-no-min": 1})
        self.assertEqual(by_rule["TMC-20019"], {"audio-sample-hold-multicycle": 1})

    def test_an_audio_cap_finding_is_refused(self):
        from boards.de25nano.scanout import machine_findings as mf
        sdc_text = (HERE / "mister-shell-clocks.sdc").read_text()
        prefix = "soc_inst|subsys_periph|fes_scanout|fes_scanout|"
        machine_clk = "fes_machine_pll|machine_pll_refclk"
        sys_clk = "pll_inst|iopll_0_outclk0"
        rows = "".join(
            f"; {prefix}audio_cap_hold_l[{i}] ; {prefix}audio_cap_sys_l[{i}] ; {machine_clk} ; {sys_clk} ; 1 ; ;\n"
            f"; {prefix}audio_cap_hold_r[{i}] ; {prefix}audio_cap_sys_r[{i}] ; {machine_clk} ; {sys_clk} ; 1 ; ;\n"
            for i in range(16)
        )
        cdc = (
            "Status: Failed\n"
            "; CDC-50001 - 1-Bit Asynchronous Transfer Not Synchronized ; High ; 32 ; 0 ; synchronizer ;\n"
            "; CDC-50001 - 1-Bit Asynchronous Transfer Not Synchronized ;\n"
            "; From ; To ; From Clock ; To Clock ; Synchronizer Chain Length ; Waived ;\n"
            + rows
        )
        # Quartus reports no finding on this crossing, so none is reviewed: a
        # fit that does report one is refused.
        with self.assertRaises(mf.BuildError):
            mf.review(cdc, sdc_text, signoff_bases.BASES, mf.PORT_POLICY)
        self.assertFalse([b for b in signoff_bases.BASES if "audio_cap" in str(b["match"])])
        self.assertIn("audio_cap_toggle {audio_cap_toggle} {audio_cap_toggle_sync[0]}", sdc_text)
        self.assertIn("audio_cap_ack {audio_cap_seen} {audio_cap_ack_sync[0]}", sdc_text)
        self.assertIn("audio_cap_sample {audio_cap_hold_l[*] audio_cap_hold_r[*]} {audio_cap_sys_l[*] audio_cap_sys_r[*]} 32 32", sdc_text)
        self.assertIn("fes_audio_capture_fifo.v", (HERE / "fes_de25_mister_shell_hw.tcl").read_text())


    def test_shell_storage_review_binds_the_compiled_sources(self):
        for path in ("boards/de25nano/mister_shell/fes_mister_window.v",
                     "boards/de25nano/mister_shell/fes_mister_ddram.v",
                     "cores/fes-common/rtl/fes_hps_ddr_guard.v"):
            source = "sources/misteross/" + path
            self.assertIn(source, build.SOURCES)
            self.assertEqual(hashlib.sha256((ROOT / source).read_bytes()).hexdigest(), signoff_bases.SOURCES[path])

    def test_signoff_bases_cover_the_picture_shape(self):
        from boards.de25nano.scanout import machine_findings as mf
        sdc_text = (HERE / "mister-shell-clocks.sdc").read_text()
        prefix = "soc_inst|subsys_periph|fes_scanout|fes_scanout|"
        # CLK_VIDEO is a pll clock (NES) or a pll2 clock (PSX).
        for core_clk in ("emu|pll|u_hvio|fes_mister_core_pll_hvio_outclk0",
                         "emu|pll2|u_hvio|fes_mister_core_pll2_hvio_outclk0"):
            with self.subTest(core_clk=core_clk):
                cdc = (
                    "Status: Failed\n"
                    "; CDC-50001 - 1-Bit Asynchronous Transfer Not Synchronized ; High ; 1 ; 0 ; synchronizer ;\n"
                    "; CDC-50001 - 1-Bit Asynchronous Transfer Not Synchronized ;\n"
                    "; From ; To ; From Clock ; To Clock ; Synchronizer Chain Length ; Waived ;\n"
                    f"; {prefix}aspect|core_shape[3] ; {prefix}aspect|shape_q[3] ; {prefix}{core_clk} ; "
                    "pll_inst|iopll_0_outclk0 ; 1 ; ;\n"
                )
                bases = [b for b in signoff_bases.BASES if b["name"] == "aspect"]
                entries = mf.review(cdc, sdc_text, bases, mf.PORT_POLICY)
                self.assertEqual([{g["name"]: g["rows"] for g in e["groups"] if g["rows"]} for e in entries],
                                 [{"aspect": 1}])

    def test_signoff_bases_cover_the_video_measurement_words(self):
        from boards.de25nano.scanout import machine_findings as mf
        sdc_text = (HERE / "mister-shell-clocks.sdc").read_text()
        prefix = "soc_inst|subsys_periph|fes_scanout|fes_scanout|"
        calc = prefix + "emu|hps_io|video_calc|"
        shell_clk = "pll_inst|iopll_0_outclk0"
        core_clk = prefix + "emu|pll|fes_mister_core_pll_outclk0"
        video_clk = prefix + "emu|pll2|u_hvio|fes_mister_core_pll2_hvio_outclk0"

        def row(bit, words, clocks, sink="dout"):
            sources = " ".join(f"{calc}{word}[{bit}]" for word in words.split())
            return f"; {sources} ; {calc}{sink}[{bit}] ; {clocks} ; {core_clk} ; 1 ; ;\n"

        def review(rows):
            cdc = (
                "Status: Failed\n"
                f"; CDC-50001 - 1-Bit Asynchronous Transfer Not Synchronized ; High ; {len(rows)} ; 0 ; synchronizer ;\n"
                "; CDC-50001 - 1-Bit Asynchronous Transfer Not Synchronized ;\n"
                "; From ; To ; From Clock ; To Clock ; Synchronizer Chain Length ; Waived ;\n" + "".join(rows)
            )
            bases = [b for b in signoff_bases.BASES if b["name"] == "video-calc-words"]
            (entry,) = mf.review(cdc, sdc_text, bases, mf.PORT_POLICY)
            return {group["name"]: group["rows"] for group in entry["groups"]}

        # With two PLLs a dout bit takes the shell clock's words and the video clock's, and Quartus names a few of them.
        shell = [row(bit, "vid_htime vid_pix vid_vtime_hdmi", shell_clk) for bit in range(16)]
        video = row(8, "vid_int vid_hcnt vid_vcnt", video_clk)
        both = row(9, "vid_vtime vid_ccnt vid_fclks", f"{shell_clk} {video_clk}")
        for rows in (shell, shell[:8] + [video, both] + shell[10:]):
            self.assertEqual(review(rows), {"video-calc-words": 16})
        for refused in (shell + [video], shell[:15], shell[:15] + [row(15, "hcnt", video_clk)],
                        shell[:15] + [row(15, "vid_htime", shell_clk, sink="other")]):
            with self.assertRaises(mf.BuildError):
                review(refused)

    def test_ninjakun_generated_system_clock_keeps_exact_shell_crossing_gate(self):
        from boards.de25nano.scanout import machine_findings as mf
        sdc = (HERE / "mister-shell-clocks.sdc").read_text() + "\n" + "\n".join(signoff_bases.NINJA_CLOCK_SDC)
        prefix = "soc_inst|subsys_periph|fes_scanout|fes_scanout|"
        calc = prefix + "emu|hps_io|video_calc|"
        rows = [f"; {calc}vid_pix[{i}] ; {calc}dout[{i}] ; pll_inst|iopll_0_outclk0 ; ninja_clk24 ; 1 ; ;\n"
                for i in range(16)]
        def review(core, data, constraints):
            report = ("Status: Failed\n"
                      f"; CDC-50001 - 1-Bit Asynchronous Transfer Not Synchronized ; High ; {len(data)} ; 0 ; synchronizer ;\n"
                      "; CDC-50001 - 1-Bit Asynchronous Transfer Not Synchronized ;\n"
                      "; From ; To ; From Clock ; To Clock ; Synchronizer Chain Length ; Waived ;\n" + "".join(data))
            selected = signoff_bases.select_bases({'parameters': {'core_id': core}})
            bases = [b for b in selected if b['name'] == 'video-calc-words']
            return mf.review(report, constraints, bases, mf.PORT_POLICY)
        self.assertEqual(review('mister.ninjakun', rows, sdc)[0]['violations'], 16)
        for core, data, constraints in (
                ('mister.other', rows, sdc),
                ('mister.ninjakun', rows[:-1], sdc),
                ('mister.ninjakun', rows, sdc.replace(signoff_bases.NINJA_CLOCK_SDC[1], '')),
                ('mister.ninjakun', [r.replace('ninja_clk24', 'ninja_other') for r in rows], sdc),
                ('mister.ninjakun', [r.replace('video_calc|dout', 'video_calc|other') for r in rows], sdc)):
            with self.assertRaises(mf.BuildError):
                review(core, data, constraints)

    def test_video_calc_inside_jtframe_keeps_the_same_crossings(self):
        from boards.de25nano.scanout import machine_findings as mf
        sdc = (HERE / "mister-shell-clocks.sdc").read_text()
        bases = [b for b in signoff_bases.BASES if b["name"].startswith("video-calc-")]
        prefix = "soc_inst|subsys_periph|fes_scanout|fes_scanout|"
        core = prefix + "emu|pll|fes_mister_core_pll_outclk0"
        sys_clk = "pll_inst|iopll_0_outclk0"
        pixel = "fes_video_inst|video_clock|iopll_0_outclk0"
        calc = prefix + "emu|u_frame|u_hps_io|video_calc|"
        rows = [f"; {prefix}emu|u_frame|{sig} ; {calc}{sig}_sync ; {core} ; {sys_clk} ; 1 ; ;\n"
                for sig in ("vs", "hs", "de")]
        rows.append(f"; {prefix}display|memory|video_vs ; {calc}vs_hdmi_sync ; {pixel} ; {sys_clk} ; 1 ; ;\n")
        rows.extend(f"; {calc}vid_pix[{i}] ; {calc}dout[{i}] ; {sys_clk} ; {core} ; 1 ; ;\n" for i in range(16))

        def review(data, constraints=sdc):
            report = (
                "Status: Failed\n"
                f"; CDC-50001 - 1-Bit Asynchronous Transfer Not Synchronized ; High ; {len(data)} ; 0 ; synchronizer ;\n"
                "; CDC-50001 - 1-Bit Asynchronous Transfer Not Synchronized ;\n"
                "; From ; To ; From Clock ; To Clock ; Synchronizer Chain Length ; Waived ;\n" + "".join(data)
            )
            (entry,) = mf.review(report, constraints, bases, mf.PORT_POLICY)
            return {group["name"]: group["rows"] for group in entry["groups"]}

        self.assertEqual(review(rows), {"video-calc-core-raster": 3, "video-calc-output-vsync": 1,
                                        "video-calc-words": 16})
        for path in ("u_other|u_hps_io", "u_frame|hps_io", "wrapper|u_frame|u_hps_io"):
            with self.subTest(path=path), self.assertRaises(mf.BuildError):
                review([line.replace("u_frame|u_hps_io", path) for line in rows])
        for invalid in (rows[1:], rows + [rows[3]], rows[:-1], [rows[0].replace(core, pixel)] + rows[1:]):
            with self.assertRaises(mf.BuildError):
                review(invalid)
        with self.assertRaises(mf.BuildError):
            review(rows, sdc.replace("set_false_path -to $calc_head", ""))

    def test_signoff_bases_cover_file_count_crossing_and_hold_multicycle(self):
        from boards.de25nano.scanout import machine_findings as mf
        sdc_text = (HERE / "mister-shell-clocks.sdc").read_text()
        prefix = "soc_inst|subsys_periph|fes_scanout|fes_scanout|"
        core_clk = prefix + "emu|pll|u_hvio|fes_mister_core_pll_hvio_outclk1"
        # The rows as a Neo Geo fit reported them (20 Dec 2026).
        cdc = (
            "Status: Failed\n"
            "; CDC-50006 - CDC Bus Constructed with Unsynchronized Registers ; High ; 2 ; 0 ; synchronizer, cdc-bus ;\n"
            "; CDC-50006 - CDC Bus Constructed with Unsynchronized Registers ;\n"
            "; Source Nodes ; Synchronization Nodes ; From Clock ; To Clock ; Synchronizer Chain Length ; Waived ;\n"
            f"; {prefix}file_burst|count_a[*] ; {prefix}file_burst|held_a[*] ; pll_inst|iopll_0_outclk0 ; {core_clk} ; 1 ; ;\n"
            f"; {prefix}file_burst|count_b[*] ; {prefix}file_burst|held_b[*] ; pll_inst|iopll_0_outclk0 ; {core_clk} ; 1 ; ;\n"
        )
        tmc19 = (
            "Status: Failed\n"
            "; TMC-20019 - Partial Multicycle Assignment ; High ; 1 ; 0 ; sdc ;\n"
            "; TMC-20019 - Partial Multicycle Assignment ;\n"
            "; Assignment ; Reason ; Location ; Waived ;\n"
            f"; -from [get_registers {{{{{prefix}file_burst|count_a[*]}} {{{prefix}file_burst|count_b[*]}}}}] "
            f"-to [get_registers {{{{{prefix}file_burst|held_a[*]}} {{{prefix}file_burst|held_b[*]}}}}] ; "
            "Hold multicycle for this path exists but no setup multicycle was set. ; machine-clocks.sdc:156 ; ;\n"
        )
        bases = [b for b in signoff_bases.BASES if b["name"].startswith("file-count")]
        entries = mf.review(cdc + tmc19, sdc_text, bases, mf.PORT_POLICY)
        by_rule = {e["id"]: {g["name"]: g["rows"] for g in e["groups"] if g["rows"]} for e in entries}
        self.assertEqual(by_rule, {
            "CDC-50006": {"file-count-a": 1, "file-count-b": 1},
            "TMC-20019": {"file-count-hold-multicycle": 1},
        })

    def test_signoff_bases_cover_gp_request_ce_transfer(self):
        from boards.de25nano.scanout import machine_findings as mf
        sdc_text = (HERE / "mister-shell-clocks.sdc").read_text()
        prefix = "soc_inst|subsys_periph|fes_scanout|fes_scanout|"
        core_clk = prefix + "emu|pll|fes_mister_core_pll_outclk0"

        def report(rows):
            return (
                "Status: Failed\n"
                f"; CDC-50003 - CE-Type CDC Transfer with Insufficient Constraints ; High ; {len(rows)} ; 0 ; cdc ;\n"
                "; CDC-50003 - CE-Type CDC Transfer with Insufficient Constraints ;\n"
                "; From ; To ; From Clock ; To Clock ; Control Signal ; Transfer Width ; Max Skew ; Net Delay ; "
                "Data Delay ; Waived ;\n" + "".join(rows))

        # The row as a GBA fit reported it (19 Dec 2026).
        row = (f"; {prefix}gp_crossing|request_payload[*] ; {prefix}gp_crossing|core_gpo[*] ; "
               f"pll_inst|iopll_0_outclk0 ; {core_clk} ; {prefix}gp_crossing|request_seen ; 21 ; "
               "Unconstrained ; Unconstrained ; Unconstrained ; ;\n")
        bases = [b for b in signoff_bases.BASES if b["rule"] == "CDC-50003"]
        [entry] = mf.review(report([row]), sdc_text, bases, mf.PORT_POLICY)
        self.assertEqual([(g["name"], g["rows"]) for g in entry["groups"]], [("gp-request", 1)])
        self.assertEqual(mf.review(report([]), sdc_text, bases, mf.PORT_POLICY), [])
        with self.assertRaises(Exception):
            mf.review(report([row, row]), sdc_text, bases, mf.PORT_POLICY)
        # The reverse direction is the reply word's, not this basis's.
        reverse = row.replace("pll_inst|iopll_0_outclk0 ; " + core_clk, core_clk + " ; pll_inst|iopll_0_outclk0")
        with self.assertRaises(Exception):
            mf.review(report([reverse]), sdc_text, bases, mf.PORT_POLICY)


CAPTURE = HERE / "sim/sdram_capture"


def capture_port(directory, edits=(), table=None):
    """A copy of the shell's capture fixture, with (file, before, after) edits and another table."""
    import shutil
    root = Path(directory) / "port"
    shutil.copytree(CAPTURE, root)
    for name, before, after in edits:
        path = root / name
        text = path.read_text()
        assert before in text, (name, before)
        path.write_text(text.replace(before, after))
    if table is not None:
        (root / build.PORT_SDRAM).write_text(table)
    return root


def capture_pll(mhz, phase_ps, **changes):
    outputs = [build.port.PllOutput(0, mhz, 0, 50), build.port.PllOutput(1, mhz, phase_ps, 50)]
    return build.port.CorePll(50.0, tuple(outputs), (), changes.get("retuned", False), None, False)


def capture_table(read, latency=3, **more):
    return {"version": 1, "cas_latency": latency, "read_clock": read, "controller_clock": 0, "capture_clock": 1,
            **more}


def capture_settings(*rates):
    """The retune profiles of a capture_pll, one per rate."""
    return [{"k": k, "targets_hz": [hz, hz]} for k, hz in enumerate(rates)]


# Mega Drive's controller: 107.386 MHz (NTSC, the fit's setting) and 106.407 MHz (PAL).
NTSC, PAL = 107386350.0, 106406848.0


class SdramCaptureTest(unittest.TestCase):
    """A read through the shell's capture (sys/fes_sdram_capture.v): a table's capture_clock."""

    def test_edges_follow_the_table_and_the_plls_phase(self):
        # The three arrangements whose timing was fitted in the RAM tester
        # (docs/de25-sdram.md): the sample point after the launching DRAM_CLK
        # edge, its setup multicycle, and the hand-off.
        for mhz, phase, read, sample, setup, handoff, cycles, falling in (
                (126.0, 6349, 5, 10317, 2, 9524, 2, False),
                (112.0, 6429, 5, 10893, 2, 11428, 2, False),
                (100.0, 6667, 5, 11667, 2, 13333, 2, False),
                # The same samples handed on half a clock earlier, on the falling edge.
                (126.0, 6349, 4.5, 10317, 2, 5556, 1, True),
                (100.0, 6667, 4.5, 11667, 2, 8333, 1, True),
                # A capture clock before DRAM_CLK's edge in the controller's clock.
                (100.0, 2000, 4, 7000, 1, 8000, 1, False)):
            with self.subTest(mhz=mhz, phase=phase, read=read):
                timing, = build.sdram_capture_timings(capture_pll(mhz, phase), capture_table(read), "t")
                self.assertEqual((round(timing.sample_ps), timing.setup, round(timing.handoff_ps),
                                  timing.handoff_setup, timing.falling), (sample, setup, handoff, cycles, falling))
                # The capture edge is a whole number of its clocks after the first one past the launch.
                first = (timing.phase_ps - timing.period_ps / 2) % timing.period_ps
                self.assertAlmostEqual((timing.sample_ps - first) / timing.period_ps, timing.setup - 1, places=6)
                self.assertGreaterEqual(timing.handoff_ps, timing.period_ps / 2)
                self.assertLess(timing.handoff_ps, timing.period_ps * 3 / 2)

    def test_refuses_a_capture_the_pll_cannot_clock(self):
        def problems(pll, table, profiles=()):
            return build.sdram_controller_problems(pll, table, profiles, "t")
        pll = capture_pll(126.0, 6349)
        self.assertEqual(problems(pll, capture_table(5)), [])
        self.assertIn("hands the word on before CAS latency 3 returns it", problems(pll, capture_table(3))[0])
        self.assertIn("no output 2", problems(pll, capture_table(5, capture_clock=2))[0])
        other = build.port.CorePll(50.0, (build.port.PllOutput(0, 126.0, 0, 50),
                                          build.port.PllOutput(1, 63.0, 6349, 50)), (), False, None, False)
        self.assertIn("outclk_1 is not outclk_0's rate", problems(other, capture_table(5))[0])
        # An edge on top of the one it is timed against: DRAM_CLK's (half a
        # clock) and the hand-off register's (0, or half a clock when falling).
        period = 1e6 / 126.0
        self.assertIn("of DRAM_CLK's rising edge", problems(capture_pll(126.0, period / 2 + 50), capture_table(5))[0])
        self.assertIn("the hand-off register's rising edge", problems(capture_pll(126.0, 100), capture_table(5))[0])
        self.assertIn("the hand-off register's falling edge",
                      problems(capture_pll(126.0, period / 2 - 100), capture_table(4.5))[0])
        # The chips' own limit still applies.
        self.assertIn("CAS latency 3 allows", problems(capture_pll(170.0, 4000), capture_table(5))[0])

    def test_each_setting_of_a_retuned_pll_has_its_own_capture_edge(self):
        pll, table = capture_pll(107.38635, 6000, retuned=True), capture_table(4.5)
        profiles = capture_settings(NTSC, PAL)
        self.assertEqual(build.sdram_controller_problems(pll, table, profiles, "t"), [])
        plan = build.pll_plan(pll, reconfig_profiles=profiles, capture=1)
        base, settings = plan["hvio_reconfig"]["base"], plan["hvio_reconfig"]["profiles"]
        # The nearest VCO period to 6 ns: 5.926 ns in NTSC and 5.783 ns in PAL.
        self.assertEqual([(setting["n"], setting["m"], setting["c_divs"], setting["capture_high"])
                          for setting in (base, *settings)],
                         [(4, 189, [22, 22], 14), (4, 189, [22, 22], 14), (3, 83, [13, 13], 8)])
        # The bridge writes each setting's high time into the output's C counter, and half duty into the other's.
        self.assertEqual([setting["c_mask"] for setting in settings], [0b11, 0b11])
        self.assertEqual([setting["c_bits"][:2] for setting in settings],
                         [[build._cv_cnt_bits(22), 14 << 8 | 8], [build._cv_cnt_bits(13), 8 << 8 | 5]])
        timings = build.sdram_capture_timings(pll, table, "t", plan)
        self.assertEqual([(round(timing.period_ps), round(timing.sample_ps), round(timing.handoff_ps))
                          for timing in timings], [(9312, 10582, 8042)] * 2 + [(9398, 10482, 8313)])
        self.assertEqual({(timing.setup, timing.handoff_setup) for timing in timings}, {(2, 1)})
        # The fit times NTSC. PAL samples the pins 0.100 ns earlier, and the next word leaves the
        # capture 1.084 ns after the hand-off edge instead of 1.270.
        self.assertEqual([round(loss, 3) for loss in build.retune_losses(timings)], [0.100, 0.0, 0.0, 0.186])
        # A hand-off more than a clock after the capture edge loses hold as the clocks stretch.
        late = build.sdram_capture_timings(pll, capture_table(5), "t", plan)
        self.assertEqual({timing.handoff_setup for timing in late}, {2})
        self.assertEqual([round(loss, 3) for loss in build.retune_losses(late)], [0.100, 0.0, 0.0, 0.228])
        # A PLL that is not retuned has one setting and loses nothing.
        fixed = build.sdram_capture_timings(capture_pll(107.38635, 6000), table, "t")
        self.assertEqual(build.retune_losses(fixed), (0.0, 0.0, 0.0, 0.0))

        def refusal(profiles, pll=pll, table=table):
            return build.sdram_controller_problems(pll, table, profiles, "t")[0]
        self.assertIn("needs its settings in fes/pll_reconfig_profiles.json", refusal(()))
        self.assertIn("K=1 is faster than the PLL's own setting", refusal(capture_settings(NTSC, 108.0e6)))
        # Asked for 4.9 ns, NTSC has an edge after DRAM_CLK's and 90 MHz one before it.
        self.assertIn("K=1 takes the word on another edge than the PLL's own setting",
                      refusal(capture_settings(NTSC, 90.0e6), pll=capture_pll(107.38635, 4900, retuned=True)))
        # The controller's own output cannot have a phase either.
        late = build.port.CorePll(50.0, (build.port.PllOutput(0, 107.38635, 1000, 50), pll.outputs[1]), (), True,
                                  None, False)
        self.assertIn("outclk_0 has a phase, which the outputs of a retuned PLL do not keep", refusal(profiles, pll=late))

    def test_a_retuned_plls_capture_clock_is_its_outputs_high_time(self):
        profiles = capture_settings(NTSC, PAL)
        for asked in (5500, 6000, 6000 - 1e12 / NTSC, 1, 9300):
            with self.subTest(asked=asked):
                pll, table = capture_pll(107.38635, asked, retuned=True), capture_table(4.5)
                (clock,) = build.core_clocks({"pll": pll}, reconfig_profiles=profiles, sdram=(b"", table))
                base = clock.plan["hvio_reconfig"]["base"]
                vco_ps, divider = 1e12 / base["vco_hz"], base["c_divs"][1]
                high = base["capture_high"]
                # The nearest whole VCO period to the phase asked for, both levels at least one.
                self.assertIn(high, range(1, divider))
                if high not in (1, divider - 1):
                    self.assertLessEqual(abs(high * vco_ps - asked % (divider * vco_ps)), vco_ps / 2 + 1)
                # The IOPLL gives the output that high time and no phase; the others stay as the port has them.
                request = clock.requests["fes_mister_core_pll_hvio"]
                self.assertEqual(request["gui_phase_shift1"], "0.0")
                self.assertAlmostEqual(float(request["gui_duty_cycle1"]) * divider / 100, high, places=5)
                self.assertEqual((request["gui_phase_shift0"], request["gui_duty_cycle0"]), ("0", "50.0"))
                # The wrapper inverts it, so the core's clock rises where that output falls.
                wrapper = build.render_core_pll_wrapper(pll, clock.plan).decode()
                self.assertIn(".outclk_0(outclk_0), .outclk_1(capture_n)", wrapper)
                self.assertIn("assign outclk_1 = ~capture_n;", wrapper)
                self.assertEqual(late_nets(wrapper), [])
        pll = capture_pll(107.38635, 6000, retuned=True)
        (clock,) = build.core_clocks({"pll": pll}, reconfig_profiles=profiles, sdram=(b"", capture_table(4.5)))
        self.assertIn("  outclk_1 is the SDRAM capture clock, 6000 ps asked for: "
                      "setting 0 5926 ps, 14 of its 22 VCO periods; K=0 5926 ps, 14 of its 22 VCO periods; "
                      "K=1 5783 ps, 8 of its 13 VCO periods", build._clock_report(clock, profiles))
        # Without a capture clock in the port's table the phase would be lost: refused.
        with self.assertRaisesRegex(build.PortSpecError, "outclk_1 asks for a phase of 6000 ps"):
            build.core_clocks({"pll": pll}, reconfig_profiles=profiles)
        plain = capture_pll(107.38635, 0, retuned=True)
        (clock,) = build.core_clocks({"pll": plain}, reconfig_profiles=profiles)
        self.assertNotIn("capture", build.render_core_pll_wrapper(plain, clock.plan).decode())

    def test_a_capture_leaves_a_retuned_pll2_as_its_settings_say(self):
        with tempfile.TemporaryDirectory() as directory:
            root = psx_shaped_port(directory)
            (root / build.PORT_SDRAM).write_text(SDRAM_TABLE + "capture_clock = 1\n")
            pll, pll2 = build.core_clocks(build.port.core_plls(root), ddram=build.port_ddram(root),
                                          sdram=build.port_sdram(root),
                                          reconfig_profiles=build.load_reconfig_profiles(root))
        self.assertIsNone(pll2.plan["hvio_reconfig"]["capture"])
        self.assertNotIn("capture_high", pll2.plan["hvio_reconfig"]["base"])
        self.assertEqual(pll2.requests["fes_mister_core_pll2_hvio"]["gui_duty_cycle0"], "50.0")
        self.assertNotIn("capture", build.render_core_pll_wrapper(pll2.pll, pll2.plan, pll2.module).decode())

    def test_the_capture_fixture_is_a_port_the_shell_builds(self):
        self.assertEqual(build.check_port(CAPTURE), [])
        self.assertEqual(build.check_reviewed(CAPTURE, "mister.sdram-capture"), [])
        spec = build.port_spec(CAPTURE, "mister.sdram-capture")
        self.assertEqual(spec.clocks[0].mode, "single")
        sources = shell_sources()
        files, _ = build.component_files(spec, sources)
        # SDRAM_CLK leaves through the pin's own DDIO cell, and the capture is staged.
        self.assertEqual(files["port/sys/altddio_out.v"], sources[build.SHELL + "sys/altddio_out_cell.v"])
        self.assertIn(b"tennm_ph2_ddio_out", files["port/sys/altddio_out.v"])
        self.assertEqual(files["port/sys/fes_sdram_capture.v"], sources[build.SHELL + "sys/fes_sdram_capture.v"])
        tcl = files["fes_de25_mister_shell_hw.tcl"].decode()
        self.assertEqual(tcl.count("add_fileset_file port/sys/fes_sdram_capture.v VERILOG"), 1)
        read = spec.sdc_bytes(sources)[len(sources[build.SDC]):].decode()
        read = read[:read.index("# mister.sdram-capture's reviewed constraints")]
        for line in ("set_output_delay -clock DRAM_CLK -max 1.500 $sdram_outputs",
                     "set_input_delay -clock DRAM_CLK -max 7.000 $sdram_data",
                     "set_input_delay -clock DRAM_CLK -min 2.500 $sdram_data",
                     'set sdram_capture_clock [get_clocks -nowarn "${base}|emu|pll|*_outclk1"]',
                     "set_multicycle_path -setup -end 2 -from $sdram_data -rise_to $sdram_capture_clock",
                     "set_multicycle_path -hold -end 0 -from $sdram_data -rise_to $sdram_capture_clock",
                     "set_multicycle_path -setup -end 2 -from $sdram_capture -rise_to $sdram_controller",
                     "set_multicycle_path -hold -end 0 -from $sdram_capture -rise_to $sdram_controller",
                     "sample 12.381 ns after that DRAM_CLK edge", "9.841 ns after the capture edge"):
            self.assertIn(line, read)
        # Nothing on the read is cut or bounded by hand.
        for banned in ("set_false_path", "set_max_delay", "set_min_delay", "set_clock_groups", "$sdram_data -rise_to "
                       "$sdram_controller"):
            self.assertNotIn(banned, read)
        # The outputs' setup alone moves, to the fitted grade's figure; their hold is the shell's.
        self.assertEqual(read.count("set_output_delay"), 1)
        self.assertIn(b"set_output_delay -clock DRAM_CLK -max 2.000 $sdram_outputs", sources[build.SDC])
        self.assertIn(b"set_output_delay -clock DRAM_CLK -min -1.000 $sdram_outputs", sources[build.SDC])
        self.assertNotIn("DRAM_DQ", spec.PORT_SDC.decode())

    def test_a_port_without_a_capture_keeps_the_fabric_clock_cell(self):
        spec = build.port_spec(HERE / "sim/sdram_probe", "mister.sdram-probe")
        sources = shell_sources()
        files, _ = build.component_files(spec, sources)
        self.assertEqual(files["port/sys/altddio_out.v"], sources[build.SHELL + "sys/altddio_out.v"])
        self.assertNotIn("port/sys/fes_sdram_capture.v", files)
        self.assertNotIn(b"fes_sdram_dq_capture", spec.sdc_bytes(sources))
        self.assertNotIn(b"set_output_delay", spec.sdc_bytes(sources)[len(sources[build.SDC]):])

    def test_a_falling_hand_off_keeps_the_default_analysis(self):
        table = capture_table(4.5)
        text = build.sdram_read_sdc("mister.core", table, capture_pll(100.0, 5500)).decode()
        self.assertIn('fes_sdram_dq_fall\\[*\\]*"]', text)
        self.assertIn("the controller's falling edge 4.5 clocks after", text)
        self.assertIn("the default analysis from the capture clock to the controller's", text)
        self.assertEqual(text.count("set_multicycle_path"), 2)
        self.assertNotIn("$sdram_capture -", text)

    def test_the_core_and_the_table_must_agree_on_the_capture(self):
        instance = "fes_sdram_capture capture\n\t("
        for edits, table, message in (
                # The table names a capture the core does not have, and the other way round.
                ((("rtl/scan.sv", "fes_sdram_capture capture", "own_capture capture"),), None,
                 "reads through one fes_sdram_capture; found none"),
                ((), "version = 1\ncas_latency = 3\nread_clock = 5\ncontroller_clock = 0\n",
                 "names no capture_clock"),
                # The hand-off edge: the instance's FALLING against read_clock.
                ((("rtl/scan.sv", instance, "fes_sdram_capture #(.FALLING(1)) capture\n\t("),), None,
                 "FALLING is 1, but fes/sdram.toml's read_clock 5 is a rising-edge hand-off"),
                ((), (CAPTURE / build.PORT_SDRAM).read_text().replace("read_clock = 5", "read_clock = 5.5"),
                 "FALLING is 0, but fes/sdram.toml's read_clock 5.5 is a falling-edge hand-off"),
                # A form the shell does not read.
                ((("rtl/scan.sv", instance, "fes_sdram_capture #(.FALLING(EDGE)) capture\n\t("),), None,
                 "FALLING written as 0 or 1"),
                ((("rtl/scan.sv", "\t\t.capture_clock(clk_capture),\n", ""),), None, "its four ports")):
            with self.subTest(message=message), tempfile.TemporaryDirectory() as directory:
                root = capture_port(directory, edits, table)
                with self.assertRaisesRegex(build.PortSpecError, message):
                    build.port_spec(root, "mister.core")
                self.assertTrue(any(re.search(message, problem)
                                    for problem in build.check_reviewed(root, "mister.core")))
        with tempfile.TemporaryDirectory() as directory:
            second = "wire [15:0] again;\nfes_sdram_capture again_capture (.capture_clock(clk_capture), " \
                     ".clock(clk), .SDRAM_DQ(SDRAM_DQ), .data(again));\n\tfunction automatic [31:0] advance"
            root = capture_port(directory, (("rtl/scan.sv", "\tfunction automatic [31:0] advance", second),))
            with self.assertRaisesRegex(build.PortSpecError, "found .*capture; .*again_capture"):
                build.port_spec(root, "mister.core")

    def test_capture_constraints_run_against_the_shells_sdram_block(self):
        import shutil
        import subprocess
        if shutil.which("tclsh") is None:
            self.skipTest("tclsh not installed")
        fixed = build.sdram_read_sdc("mister.fast", capture_table(5), capture_pll(126.0, 6349)).decode()
        pll, table = capture_pll(107.38635, 6000, retuned=True), capture_table(4.5)
        plan = build.pll_plan(pll, reconfig_profiles=capture_settings(NTSC, PAL), capture=1)
        retuned = build.sdram_read_sdc("mister.fast", table, pll, plan).decode()
        fall = build.retuned_capture_ps(plan["hvio_reconfig"]["base"]) / 1000
        harness = r"""
set base {top}
set sdram_reference {ref}
set sdram_data {dq}
set sdram_outputs {outs}
set ::calls {}
set ::size(ref) 1
set ::size(ctl) 1
set ::size(cap_clock) 1
set ::size(cap) 16
set ::word {}
for {set bit 0} {$bit < 16} {incr bit} {lappend ::word "top|emu|sdram|capture|EDGE.fes_sdram_dq_EDGE\[$bit\]"}
set ::loads(dq) {top|emu|sdram|capture|fes_sdram_dq_capture[0] top|emu|sdram|capture|fes_sdram_dq_capture[15]}
set ::loads(cap) {top|emu|sdram|capture|EDGE.fes_sdram_dq_EDGE[3]}
proc get_collection_size {c} {return $::size($c)}
proc get_clocks {args} {
    set name [lindex $args end]
    if {$name eq "DRAM_CLK"} {return dram}
    if {$name eq "top|emu|pll|*_outclk1"} {return cap_clock}
    if {$name eq "outclk0"} {return ctl}
    error "unexpected clock $name"
}
proc get_clock_info {args} {return [expr {[lindex $args 0] eq "-waveform" ? $::wave : "outclk0"}]}
proc get_registers {args} {
    set name [lindex $args end]
    if {$name eq {top|emu|*fes_sdram_dq_capture[*]}} {return cap}
    if {$name eq {top|emu|*fes_sdram_dq_EDGE[*]*}} {return $::word}
    error "unexpected registers $name"
}
proc get_fanouts {c} {return $::loads($c)}
proc foreach_in_collection {var col body} {upvar 1 $var item; foreach item $col {uplevel 1 $body}}
proc get_node_info {args} {return [lindex $args end]}
proc set_input_delay {args} {lappend ::calls [concat set_input_delay $args]}
proc set_output_delay {args} {lappend ::calls [concat set_output_delay $args]}
proc set_multicycle_path {args} {lappend ::calls [concat set_multicycle_path $args]}
proc set_clock_uncertainty {args} {lappend ::calls [concat set_clock_uncertainty $args]}
"""
        def run(prefix, sdc=fixed, edge="rise"):
            with tempfile.TemporaryDirectory() as directory:
                path = Path(directory) / "read.tcl"
                path.write_text(harness.replace("EDGE", edge) + prefix + sdc + "foreach call $::calls {puts $call}\n")
                return subprocess.run(["tclsh", str(path)], text=True, capture_output=True, timeout=10)
        def word(place, name):
            return f"lset ::word {place} {{top|emu|sdram|capture|rise.fes_sdram_dq_rise{name}}}\n"
        ran = run("")
        self.assertEqual(ran.returncode, 0, ran.stderr)
        # A copied bit, beside its copy or under the copy's name only: the same constraints.
        copied = word(3, "[3]~DUPLICATE") + word(7, "[7]~_Duplicate_1") + \
            "lappend ::word {top|emu|sdram|capture|rise.fes_sdram_dq_rise[9]~DUPLICATE}\n" \
            "lappend ::loads(cap) {top|emu|sdram|capture|rise.fes_sdram_dq_rise[9]~DUPLICATE}\n"
        self.assertEqual(run(copied).stdout, ran.stdout)
        self.assertEqual(build.FITTER_COPY, signoff_bases.COPY)
        self.assertEqual(ran.stdout.splitlines(), [
            "set_output_delay -clock DRAM_CLK -max 1.500 outs",
            "set_input_delay -clock DRAM_CLK -max 7.000 dq",
            "set_input_delay -clock DRAM_CLK -min 2.500 dq",
            "set_multicycle_path -setup -end 2 -from dq -rise_to cap_clock",
            "set_multicycle_path -hold -end 0 -from dq -rise_to cap_clock",
            "set_multicycle_path -setup -end 2 -from cap -rise_to ctl",
            "set_multicycle_path -hold -end 0 -from cap -rise_to ctl"])
        for prefix, message in (
                ("set ::size(ref) 0\n", "declares an SDRAM read but forwards no SDRAM clock"),
                ("set ::size(ctl) 0\n", "SDRAM controller clock not found"),
                ("set ::size(cap_clock) 2\n", "SDRAM capture clock not found"),
                ("set ::size(cap) 15\n", "SDRAM capture registers changed: 15 of 16 in the pins, 16 of 16 bits handed on"),
                ("set ::word {}\n", "SDRAM capture registers changed: 16 of 16 in the pins, 0 of 16 bits handed on"),
                # A copy of one bit does not stand in for another bit.
                (word(15, "[14]~DUPLICATE"), "16 of 16 in the pins, 15 of 16 bits handed on"),
                (word(3, "[3]~retimed"), "a name the shell does not know: .*fes_sdram_dq_rise\\[3\\]~retimed"),
                ("lappend ::loads(dq) {top|emu|sdram|dq_reg[0]}\n",
                 "reads DRAM_DQ outside the shell's capture: top|emu|sdram|dq_reg\\[0\\]"),
                ("lappend ::loads(cap) {top|emu|sdram|early[0]}\n",
                 "reads the SDRAM capture registers outside the shell's hand-off: top|emu|sdram|early\\[0\\]")):
            with self.subTest(message=message):
                refused = run(prefix)
                self.assertNotEqual(refused.returncode, 0)
                self.assertRegex(refused.stderr, message)
        # A retuned PLL's capture clock is taken on its output's fall. The analysis has
        # that a little off the counter's (a duty cycle in whole percents), which every
        # check of both steps gives up, beside what it loses in the PLL's worst setting.
        ran = run(f"set ::wave {{0.000 {fall - 0.027:.3f}}}\n", retuned, "fall")
        self.assertEqual(ran.returncode, 0, ran.stderr)
        calls = ran.stdout.splitlines()
        self.assertEqual(calls[3:5], ["set_multicycle_path -setup -end 2 -from dq -fall_to cap_clock",
                                      "set_multicycle_path -hold -end 0 -from dq -fall_to cap_clock"])
        self.assertEqual([call.rsplit(" ", 1)[0] for call in calls[5:]], [
            "set_clock_uncertainty -add -setup -from dram -to cap_clock",
            "set_clock_uncertainty -add -setup -from cap_clock -to ctl",
            "set_clock_uncertainty -add -hold -from dram -to cap_clock",
            "set_clock_uncertainty -add -hold -from cap_clock -to ctl"])
        for call, lost in zip(calls[5:], (0.100, 0.0, 0.0, 0.186)):
            self.assertAlmostEqual(float(call.rsplit(" ", 1)[1]), 0.027 + lost, places=6)
        refused = run("set ::wave {0.000 4.656}\n", retuned, "fall")
        self.assertNotEqual(refused.returncode, 0)
        self.assertRegex(refused.stderr, "SDRAM capture clock falls 1.\\d+ ns off its C counter's edge")
        self.assertNotIn("set_clock_uncertainty", fixed)


if __name__ == "__main__":
    unittest.main()

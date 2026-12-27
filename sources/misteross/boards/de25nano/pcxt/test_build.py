"""Derivation contracts for the DE25 PC/XT component (no simulator or Quartus)."""
from pathlib import Path
import importlib.util
import re
import sys
import tempfile
from types import SimpleNamespace
import unittest
from unittest import mock

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[2]


def load(path, name):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


derive = load(HERE / "derive.py", "de25_pcxt_derive")


class Derivations(unittest.TestCase):
    def test_control_rom_matches_the_de10_builds(self):
        sys.path.insert(0, str(ROOT / "scripts"))
        import sim_fes_pcxt
        import tempfile
        with tempfile.TemporaryDirectory() as directory:
            sim_fes_pcxt.cpu_roms(Path(directory))
            files = derive.control_rom((ROOT / "cores/fes-pcxt/vendor/mcl86/mcl86_ucode.mem").read_bytes())
            self.assertEqual(set(files), {p.name for p in Path(directory).iterdir()} - {"mcl86_ucode.mem"})
            for name, data in files.items():
                self.assertEqual(data, (Path(directory) / name).read_bytes(), name)
        with self.assertRaises(ValueError):
            derive.control_rom(b"00000000\n")

    def test_strip_unused_video_drops_de10_direct_scanout_once(self):
        source = (ROOT / "cores/fes-pcxt/rtl/pcxt_system.sv").read_bytes()
        result, record = derive.strip_unused_video(source)
        self.assertIn(b"assign video_request = 32'd0;", result)
        self.assertIn(b"assign video_response = 28'd0;", result)
        self.assertNotIn(b"pcxt_video_output", result)
        self.assertEqual(record["source_sha256"], derive.sha(source))
        with self.assertRaises(ValueError):
            derive.strip_unused_video(result)

    def test_component_lists_every_staged_file(self):
        build = load(HERE / "build.py", "de25_pcxt_build")
        files, derived, _ = build.board.component_files(build, build.board.capture(build))
        named = {"fes_de25_pcxt_standard.v"}
        for group in re.findall(r"foreach file \{([^}]*)\}", files["fes_de25_pcxt_standard_hw.tcl"].decode()):
            named |= set(group.split())
        staged = {Path(name).name for name in files} - {"fes_de25_pcxt_standard_hw.tcl"}
        self.assertEqual(named, staged)
        for name, data in files.items():
            if name.endswith((".v", ".sv")):
                self.assertNotIn(b'"M10K"', data, name)
                self.assertNotIn(b"altddio", data, name)
                self.assertNotIn(b"altsyncram", data, name)
                self.assertNotIn(b"cyclonev_", data, name)
        self.assertEqual(set(derived), {"pcxt_system_de25.sv", "sdram_addon_port_de25.v",
                                        "fes_de25_computer_transport.v"})
        # The DE10 machine sources are staged unchanged.
        for name in build.MACHINE_FILES:
            self.assertEqual(files[Path(name).name], (ROOT / "cores/fes-pcxt" / name).read_bytes(), name)

    def test_signoff_bases_match_pcxt_sdc_and_sources(self):
        import hashlib
        sys.path.insert(0, str(ROOT))
        from boards.de25nano.pcxt import signoff_bases as table
        for rel, expected in table.SOURCES.items():
            self.assertEqual(hashlib.sha256((ROOT / rel).read_bytes()).hexdigest(), expected, rel)
        sdc = (HERE / "pcxt-clocks.sdc").read_text()
        for line in (*table.WINDOW_BASE_SDC, *table.WINDOW_FAULT_SDC, *table.MIN_SCANOUT_SDC):
            self.assertIn(line, sdc)

    def test_clock_spec_is_the_de10_machine(self):
        build = load(HERE / "build.py", "de25_pcxt_build")
        machine_hz, pll_ip, parameters, sdram = build.board.clocks(build)
        self.assertEqual(machine_hz, 100000000)
        self.assertEqual(dict(sdram), {"clk_forward": 2, "clk_handoff": 3, "clk_capture": 4})
        display = load(HERE.parent / "display/build.py", "de25_pcxt_display")
        ip = (ROOT.parents[1] / pll_ip).read_bytes()
        self.assertEqual(build.board.machine_pll(build, display, ip)["gui_output_clock_frequency0"], "100.0")
        top = build.board.top_after(build)
        for line in (".outclk_2(machine_sdram_clk_forward), .outclk_3(machine_sdram_clk_handoff), "
                     ".outclk_4(machine_sdram_clk_capture),",
                     ".fes_scanout_sdram_clk_capture(machine_sdram_clk_capture),"):
            self.assertIn(line, top)
        # The shared PLL's machines keep the board top exactly.
        shared = SimpleNamespace(NAME="shared-pll")
        self.assertIs(build.board.top_after(shared), build.board.TOP_AFTER)
        self.assertEqual(build.board.clocks(shared)[0], 52222222)

    def test_only_the_shared_sdram_controllers_forwarded_clock_changes(self):
        sdram = load(HERE.parent / "machine/sdram.py", "de25_machine_sdram")
        source = (ROOT / "cores/fes-ramtest/rtl/sdram_addon_port.v").read_bytes()
        result, record = sdram.retarget_sdram(source)
        self.assertNotIn(b"altddio", result)
        begin = source.index(sdram.CLOCK_BEGIN)
        self.assertEqual(result[:begin], source[:begin])
        self.assertTrue(result[begin:].startswith(sdram.CLOCK_AFTER))
        self.assertTrue(source.endswith(result[begin + len(sdram.CLOCK_AFTER):]))
        self.assertEqual(record["source_sha256"], sdram.sha(source))
        for changed in (source.replace(b".outclock(clk_pin)", b".outclock(clk)"),
                        source.replace(b'"Cyclone V"', b'"Cyclone 10"'),
                        source + sdram.CLOCK_BEGIN,
                        source.replace(sdram.CLOCK_END, b"    );\n")):
            with self.assertRaises(ValueError):
                sdram.retarget_sdram(changed)

    def test_machine_reset_max_fanout_is_emitted_once_at_the_component_instance(self):
        build = load(HERE / "build.py", "de25_pcxt_build")
        combined = load(HERE.parent / "combined/test_build.py", "de25_pcxt_combined_fixture")
        fixture = combined.CombinedBuildTests()
        fixture.setUp()
        self.addCleanup(fixture.doCleanups)

        sources = build.board.capture(build)
        sources.update(fixture.sources)
        original_selected_scanout = build.board.selected_scanout

        def selected_scanout(source):
            scanout = original_selected_scanout(source)
            original_load = scanout.load

            def load(path, name):
                module = original_load(path, name)
                if name == "scanout_retained_linux_dma":
                    module.configure = mock.Mock(return_value=("# fixture port configuration\n",
                                                                {"master_ownership": "scanout+window"}, {}))
                    module.retire_managed_jtag_constraints = mock.Mock(return_value={})
                return module

            scanout.load = load
            original_prepare = scanout.prepare

            def prepare(*args, **kwargs):
                result = original_prepare(*args, **kwargs)
                qsf_path = result[0] / "combined/hps/project/golden_top.qsf"
                v_path = result[0] / "combined/hps/project/golden_top.v"
                # The shared fixture omits machine clock, SDRAM pins, and top_reset_n port wiring.
                qsf_path.write_text(qsf_path.read_text() +
                    "set_location_assignment PIN_V16 -to CLOCK1_50\n"
                    "set_location_assignment PIN_A1 -to DRAM_CLK\n"
                    "set_location_assignment PIN_A2 -to DRAM_DQ[15]\n")
                v_path.write_text(v_path.read_text().replace(
                    ".reset_reset_n                             (top_reset_n)",
                    ".reset_reset_n                             (top_reset_n),\n.fes_fixture_sentinel(1'b0)"))
                return result

            scanout.prepare = prepare
            return scanout

        with tempfile.TemporaryDirectory() as directory:
            with mock.patch.object(build.board, "capture", return_value=sources), \
                    mock.patch.object(build.board, "selected_scanout", side_effect=selected_scanout):
                output, *_ = build.board.prepare(build, fixture.archive, Path(directory) / "prepared")
            qsf = (output / "combined/hps/project/golden_top.qsf").read_text()

        self.assertEqual(re.findall(r"(?m)^.*\bMAX_FANOUT\b.*$", qsf), [
            'set_instance_assignment -name MAX_FANOUT 256 -to '
            '"soc_inst|subsys_periph|fes_scanout|fes_scanout|core|system|machine_reset"'])

    def test_dq_capture_is_timed_at_the_edge_the_handoff_consumes(self):
        build = load(HERE / "build.py", "de25_pcxt_build")
        # Only setup moves to the consumed edge. The hold multicycle stays 0,
        # the default, stated for Design Assistant (TMC-20019); 1 would move
        # the hold check 10 ns earlier, to a capture edge nothing reads.
        sdc = (HERE / "pcxt-clocks.sdc").read_text()
        multicycles = [line.strip() for line in sdc.splitlines()
                       if "set_multicycle_path" in line and not line.lstrip().startswith("#")]
        self.assertEqual(multicycles, [
            "set_multicycle_path -setup -end 2 -from [get_clocks DRAM_CLK] -to $sdram_capture",
            "set_multicycle_path -hold -end 0 -from [get_clocks DRAM_CLK] -to $sdram_capture"])
        period = 10000
        phase = {role: float(build.PLL_PARAMETERS["gui_phase_shift%d" % output])
                 for role, output in build.SDRAM_CLOCKS}
        # Picoseconds from the machine edge whose pad registers launch a READ.
        # The chips' clock is the inverted forward clock; CAS 3 sends the
        # word on their second edge after the command. sdram_cas3_capture's
        # handoff takes the capture register on the first handoff edge after
        # the fourth machine edge.
        launch = 2 * period + (phase["clk_forward"] + period / 2) % period
        handoff = 4 * period + phase["clk_handoff"]
        consumed = launch + ((phase["clk_capture"] - launch) % period or period) + period
        self.assertLess(consumed, handoff)
        self.assertGreater(consumed + period, handoff)
        self.assertEqual(consumed - launch, 15250)
        # Setup and hold at that edge move one for one with the phase. The
        # cef5ef7e9 compile captured at +4.0 ns (17.75 ns after the launch):
        # setup 2.869 ns there and hold 8.028 ns at the nearest edge, 10 ns
        # earlier (docs/validation/2026-11-22-de25-pcxt-compile).
        shift = (consumed - launch - 17750) / 1000
        self.assertGreater(2.869 + shift, 0)
        self.assertGreater(8.028 - 10 - shift, 0)
        # The standard-shell bench runs the same phases.
        bench = (HERE / "standard_tb.cpp").read_text()
        for name, role in (("kForwardPs", "clk_forward"), ("kHandoffPs", "clk_handoff"),
                           ("kCapturePs", "clk_capture")):
            self.assertIn("constexpr uint64_t %s = %d;" % (name, phase[role]), bench)


if __name__ == "__main__":
    unittest.main()

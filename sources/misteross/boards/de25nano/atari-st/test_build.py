"""Derivation contracts for the DE25 Atari ST component (no simulator or Quartus)."""
from pathlib import Path
import hashlib
import importlib.util
import sys
import unittest

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[2]
SDRAM = ROOT / "cores/fes-ramtest/rtl/sdram_addon_port.v"

spec = importlib.util.spec_from_file_location("de25_atari_st_derive", HERE / "derive.py")
derive = importlib.util.module_from_spec(spec)
spec.loader.exec_module(derive)


class Derivations(unittest.TestCase):
    def test_only_the_forwarded_clock_cell_changes(self):
        source = SDRAM.read_bytes()
        result, record = derive.retarget_sdram(source)
        self.assertNotIn(b"altddio", result)
        self.assertNotIn(b"Cyclone", result)
        self.assertEqual(result.count(derive.CLOCK_AFTER), 1)
        kept = source.splitlines()
        derived = result.splitlines()
        added = [line for line in derived if line not in set(kept)]
        self.assertEqual(added, [derive.CLOCK_AFTER.rstrip(b"\n")])
        # Everything before and after the cell is byte-identical.
        begin = source.index(derive.CLOCK_BEGIN)
        self.assertEqual(result[:begin], source[:begin])
        self.assertTrue(source.endswith(result[begin + len(derive.CLOCK_AFTER):]))
        self.assertEqual(record["source_sha256"], derive.sha(source))

    def test_a_changed_controller_is_refused(self):
        source = SDRAM.read_bytes()
        for changed in (source.replace(b".outclock(clk_pin)", b".outclock(clk)"),
                        source.replace(b'"Cyclone V"', b'"Cyclone 10"'),
                        source + derive.CLOCK_BEGIN,
                        source.replace(derive.CLOCK_END, b"    );\n")):
            with self.assertRaises(ValueError):
                derive.retarget_sdram(changed)

    def test_native_low_stream_keeps_only_the_clk_sys_raster_stream(self):
        source = (ROOT / "cores/fes-atari-st/rtl/st_native_low_video.sv").read_bytes()
        result, record = derive.retarget_native_low_stream(source)
        self.assertIn(b'"MLAB"', result)
        self.assertNotIn(b'"M10K"', result)
        self.assertEqual(len(record["removed_sha256"]), 2)
        for name in (b"FRAME_CHUNKS", b"chunk_read", b"group_read", b"frame_chunks", b"st_native_border"):
            self.assertNotIn(name, result)
        for port in (b"stream_we", b"stream_x", b"stream_y", b"stream_rgb", b"stream_pal", b"stream_frame_done"):
            self.assertIn(port, result)
        with self.assertRaises(ValueError):
            derive.retarget_native_low_stream(result)
        with self.assertRaises(ValueError):
            derive.retarget_native_low_stream(source.replace(derive.CACHE_BEFORE, b"changed"))

    def test_signoff_bases_match_atari_st_sdc_and_sources(self):
        sys.path.insert(0, str(ROOT))
        signoff_spec = importlib.util.spec_from_file_location("de25_atari_st_signoff", HERE / "signoff_bases.py")
        table = importlib.util.module_from_spec(signoff_spec)
        signoff_spec.loader.exec_module(table)
        for rel, expected in table.SOURCES.items():
            self.assertEqual(hashlib.sha256((ROOT / rel).read_bytes()).hexdigest(), expected, rel)
        sdc = (HERE / "atari-st-clocks.sdc").read_text()
        for line in (*table.WINDOW_BASE_SDC, *table.WINDOW_FAULT_SDC, *table.MIN_SCANOUT_SDC):
            self.assertIn(line, sdc)

    def test_each_reset_group_has_a_register_of_its_own(self):
        cpu = (ROOT / "cores/fes-common/rtl/m68000/m68000.sv").read_bytes()
        result, record = derive.retarget_cpu(cpu)
        self.assertEqual(len(record["changes"]), len(derive.CPU_RESET_EDITS))
        # The copy loads exactly what the RESET output register loads.
        with self.assertRaises(ValueError):
            derive.retarget_cpu(cpu.replace(b"6'd1) reset_out", b"6'd2) reset_out", 1))
        for name in derive.CPU_RESET_COPIES:
            self.assertEqual(result.count(name.encode() + b" <= 1'b1;"), 1, name)
            self.assertEqual(result.count(b"if (cnt == 6'd1) " + name.encode() + b" <= 1'b0;"), 1, name)
            self.assertEqual(result.count(name.encode() + b" <= "), 3, name)
        rtl = ROOT / "cores/fes-atari-st/rtl"
        system, _ = derive.retarget_system((rtl / "st_system.sv").read_bytes())
        self.assertEqual(system.count(b".reset(exp_reset)"), 0)
        self.assertEqual(system.count(derive.GROUP_PINS), 1)
        self.assertEqual(system.count(b".cpu_reset(cpu_reset)"), 1)
        machine, _ = derive.retarget_machine((rtl / "st_machine.sv").read_bytes())
        self.assertEqual(machine.count(b".reset(cpu_reset)"), 1)
        # A ROM read launches with a RAM read's timing and completes as one (#2437).
        self.assertEqual(machine.count(b"assign rom_req = "), 1)
        self.assertIn(b"assign rom_req = !reset && (early_rom_read || (state == WAITING && target == ROM));",
                      machine)
        self.assertLess(machine.index(b"wire early_rom_read"), machine.index(b"assign rom_req"))
        self.assertIn(b"(target == ROM && rom_ready)) &&", machine)
        with self.assertRaises(ValueError):
            derive.retarget_machine((rtl / "st_machine.sv").read_bytes().replace(
                b"assign rom_req = state == WAITING", b"assign rom_req = state == COMPLETE"))
        io, record = derive.retarget_io((rtl / "st_io.sv").read_bytes())
        self.assertEqual(len(record["changes"]), len(derive.IO_RESET_EDITS))
        self.assertEqual(io.count(b".reset(input_reset)"), 3)
        self.assertEqual(io.count(b".reset(sound_reset)"), 1)
        self.assertEqual(io.count(b"!video_reset"), 3)
        core = (ROOT / "boards/de25nano/shared-rtl/fes_atari_st_core.v").read_text()
        for name in ("", "_cpu", "_io", "_input", "_sound", "_raster"):
            self.assertEqual(core.count("machine_reset" + name + " <= machine_reset_next;"), 1, name)
        for group, copy in (("io", "reset_out"), ("input", "reset_out_input"), ("sound", "reset_out_sound"),
                            ("raster", "reset_out_raster")):
            self.assertIn("machine_reset_%s || system.machine.cpu.cpu.%s;" % (group, copy), core)
        self.assertEqual(core.count("always @(posedge clk_sys or posedge cold_reset) begin"), 1)
        for name in ("system_cold_reset", "video_cold_reset", "memory_cold_reset", "media_cold_reset"):
            self.assertEqual(core.count(f"(* preserve, dont_merge *) reg {name}_n = 1'b0;"), 1, name)
            self.assertEqual(core.count(f"{name}_n <= 1'b0;"), 1, name)
            self.assertEqual(core.count(f"{name}_n <= 1'b1;"), 1, name)
            self.assertEqual(core.count(f"wire {name} = !{name}_n;"), 1, name)
        self.assertEqual(core.count(".cold_reset(cold_reset)"), 0)
        self.assertEqual(core.count(".reset_sys(cold_reset)"), 0)
        self.assertEqual(core.count(".cold_reset(system_cold_reset)"), 1)
        self.assertEqual(core.count(".reset_sys(video_cold_reset)"), 1)
        self.assertEqual(core.count(".cold_reset(memory_cold_reset)"), 1)
        self.assertEqual(core.count(".cold_reset(media_cold_reset)"), 3)

    def test_memory_gains_only_the_rom_region(self):
        source = (ROOT / "cores/fes-atari-st/rtl/st_memory.sv").read_bytes()
        result, _ = derive.retarget_memory(source)
        self.assertEqual(result.replace(derive.MEMORY_PORT_AFTER, derive.MEMORY_PORT_BEFORE)
                         .replace(derive.MEMORY_MAP_AFTER, derive.MEMORY_MAP_BEFORE), source)
        with self.assertRaises(ValueError):
            derive.retarget_memory(result)
        with self.assertRaises(ValueError):
            derive.retarget_memory(source.replace(b"40000-a67ff", b"40000-b67ff"))

    def test_component_lists_every_staged_file(self):
        import re
        spec = importlib.util.spec_from_file_location("de25_atari_st_build", HERE / "build.py")
        build = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(build)
        files, derived, _ = build.board.component_files(build, build.board.capture(build))
        named = {"fes_de25_atari_st_standard.v"}
        for group in re.findall(r"foreach file \{([^}]*)\}", files["fes_de25_atari_st_standard_hw.tcl"].decode()):
            named |= set(group.split())
        staged = {Path(name).name for name in files} - {"fes_de25_atari_st_standard_hw.tcl"}
        self.assertEqual(named, staged)
        for name, data in files.items():
            if name.endswith((".v", ".sv")):
                self.assertNotIn(b'"M10K"', data, name)
                self.assertNotIn(b"altddio", data, name)

    def test_transport_slice_matches_the_spectrum_lane(self):
        other = importlib.util.spec_from_file_location("de25_spectrum_derive", HERE.parent / "spectrum/derive.py")
        spectrum = importlib.util.module_from_spec(other)
        other.loader.exec_module(spectrum)
        source = (HERE.parent / "zx81-hps/fes_de25_computer.v").read_bytes()
        self.assertEqual(derive.transport(source)[0], spectrum.transport(source)[0])


if __name__ == "__main__":
    unittest.main()

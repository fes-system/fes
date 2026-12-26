"""Contracts for the DE25 CD-i component (no simulator or Quartus)."""
from pathlib import Path
import importlib.util
import re
import unittest

HERE = Path(__file__).resolve().parent
BOARD = HERE.parent
REPO = BOARD.parents[3]


def load(path, name):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


build = load(HERE / "build.py", "de25_cdi_build_test")


def sources():
    return {path: (REPO / path).read_bytes() for path in build.SOURCES |
            {build.BOARD + "zx81-hps/fes_de25_computer.v"}}


class Component(unittest.TestCase):
    def test_every_file_the_component_names_is_staged(self):
        files, _ = build.component_files(sources())
        staged = set(files) | {name for name in build.board.SHELL_FILES} | {
            "fes_display_cdc.v", "fes_de25_min_session_display.v", "fes_de25_min_scanout.v"}
        tcl = (HERE / "fes_de25_cdi_standard_hw.tcl").read_text()
        named = set()
        for block in re.findall(r"foreach file \{([^}]*)\}", tcl):
            named |= set(block.split())
        named = {name for name in named if not name.endswith(".vh")}
        self.assertEqual(named - staged, set())
        for name in build.MACHINE_FILES + build.CPU_FILES + build.SDRAM_FILES:
            self.assertIn(name, named)

    def test_the_pll_ip_asks_for_the_spec_clocks(self):
        ip = (HERE / "machine_pll.ip").read_text()
        for key, value in build.PLL_PARAMETERS.items():
            found = re.findall(r"<ipxact:name>" + key + r"</ipxact:name>\s*(?:<ipxact:displayName>[^<]*"
                               r"</ipxact:displayName>\s*)?<ipxact:value>([^<]*)</ipxact:value>", ip)
            self.assertEqual(found, [value], key)

    def test_the_capture_phase_is_the_read_sample_s(self):
        core = (BOARD / "shared-rtl/fes_cdi_core.sv").read_text()
        clk = int(re.search(r"SDRAM_CLK_PS = (\d+)", core).group(1))
        cas = int(re.search(r"SDRAM_CAS = (\d+)", core).group(1))
        sample = int(re.search(r"SDRAM_READ_SAMPLE_PS = (\d+)", core).group(1))
        capture = int(re.search(r"SDRAM_CAPTURE_PS = (\d+)", core).group(1))
        self.assertEqual(((2 * cas - 1) * clk // 2 + sample) % clk, capture)
        self.assertEqual(build.PLL_PARAMETERS["gui_phase_shift3"], f"{capture}.0")
        # The controller's period is the 90 MHz clock's, to the ps, and the machine's a third of it.
        self.assertEqual(float(build.PLL_PARAMETERS["gui_output_clock_frequency2"]), 90.0)
        self.assertEqual(clk, int(1e12 / 90e6))
        self.assertEqual(build.MACHINE_HZ * 3, 90000000)

    def test_the_capture_stride_is_the_cpu_hdmi_readers_fvc1_row(self):
        # The kit reads FVC1 rows at its own pitch (800 BGRX pixels), not at
        # the 768 the picture fills; a capture at its width shears on HDMI.
        header = (HERE.parents[3] / "libmister-runtime/src/linux/cpu_hdmi.hpp").read_text()
        reader = int(re.search(r"kCaptureStrideWords = (\d+);", header).group(1))
        top = (HERE / "fes_de25_cdi_standard.v").read_text()
        self.assertIn(f".STRIDE_WORDS(16'd{reader * 4 // 16})", top)
        self.assertIn(".FORMAT_MAGIC(32'h31435646)", top)
        self.assertGreaterEqual(reader, 768)


class BoardTop(unittest.TestCase):
    def test_stereo_gives_the_right_channel_its_own_wire(self):
        top = build.board.top_after(build)
        self.assertIn(".left_sample(standard_audio_left), .right_sample(standard_audio_right),", top)
        self.assertIn(".fes_scanout_audio_left(standard_audio_left), .fes_scanout_audio_right(standard_audio_right),", top)
        self.assertIn(".outclk_2(machine_sdram_mem_clk), .outclk_3(machine_sdram_cap_clk),", top)

    def test_a_machine_without_stereo_keeps_its_top(self):
        st = load(BOARD / "atari-st/build.py", "de25_cdi_test_st")
        self.assertEqual(build.board.top_after(st), build.board.TOP_AFTER)
        pcxt = load(BOARD / "pcxt/build.py", "de25_cdi_test_pcxt")
        self.assertIn(".right_sample(standard_audio_sample),", build.board.top_after(pcxt))
        self.assertNotIn("standard_audio_right", build.board.top_after(pcxt))


if __name__ == "__main__":
    unittest.main()

"""DE25 clock-synthesis test core's source, IP, font and project boundaries."""
from pathlib import Path
import importlib.util
import re
import unittest

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[4]


def load(name, path):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


class ClktestBuildTests(unittest.TestCase):
    def test_component_and_pll_ip_contracts(self):
        spec = load('de25_clktest_spec', HERE / 'build.py')
        sources = spec.capture()
        files, derived, display = spec.component_files(sources)
        tcl = files['fes_de25_clktest_standard_hw.tcl']
        tcl_tokens = set(tcl.decode().replace('{', ' ').replace('}', ' ').split())
        for name in ('fes_de25_clktest_standard.v', 'fes_de25_clktest_video.v',
                     'fes_clock_measure.v', 'fes_de25_computer_transport.v',
                     'fes_de25_min_scanout.v', 'fes_de25_min_session_display.v',
                     'ram_font.v'):
            self.assertIn(name, files)
            self.assertIn(name, tcl_tokens)
        for legacy in ('fes_de25_scanout.v', 'fes_de25_session_display.v',
                       'fes_menu_video.v', 'fes_menu_reader_de25.v', 'fes_display_plane.v',
                       'fes_video_720p.v'):
            self.assertNotIn(legacy, files)
            self.assertNotIn(legacy, tcl_tokens)
        self.assertIn('fes_de25_clktest_standard_hw.tcl', files)
        self.assertEqual(spec.TELEMETRY_OFFSET, 0x10400)
        self.assertIn(b'telemetry telemetry_ clk_sys system_reset 6 64', tcl)
        self.assertIn('fes_de25_computer_transport.v', derived)
        self.assertNotIn('fes_menu_reader_de25.v', derived)
        plls = spec.verify_pll_ips(
            display,
            sources[spec.BOARD + 'clktest/clktest_pll1.ip'],
            sources[spec.BOARD + 'clktest/clktest_pll_casc1.ip'],
            sources[spec.BOARD + 'clktest/clktest_pll2.ip'],
        )
        self.assertEqual(plls['pll1']['gui_en_hvio_reconf'], 'true')
        self.assertEqual(plls['pll_casc1']['gui_enable_upstream_out_clk'], 'true')
        self.assertEqual(plls['pll2']['gui_enable_permit_cal'], 'true')

    def test_video_text_uses_only_ram_font_glyphs(self):
        font_src = (ROOT / 'sources/misteross/cores/fes-ramtest/rtl/ram_font.v').read_text()
        glyphs = set(re.findall(r'"(.)":\s*bitmap\s*=', font_src)) | {' '}
        video_src = (HERE / 'fes_de25_clktest_video.v').read_text()
        for literal in re.findall(r'line\s*=[^;]*', video_src):
            for string in re.findall(r'"([^"]*)"', literal):
                self.assertTrue(set(string) <= glyphs, f'unsupported glyph in {string!r}')

    def test_sdc_avoids_clock_groups(self):
        sdc = (HERE / 'clktest-clocks.sdc').read_text()
        self.assertNotIn('set_clock_groups', sdc)
        self.assertIn('fes_clktest_pll|pll1|clktest_pll1|tennm_ph2_iopll~pll_ctrl_reg', sdc)
        self.assertIn('fes_clktest_pll|pll_casc1|clktest_pll_casc1|tennm_ph2_iopll~pll_ctrl_reg', sdc)
        self.assertIn('fes_clktest_pll|pll2|clktest_pll2|tennm_ph2_iopll~pll_ctrl_reg', sdc)


if __name__ == '__main__':
    unittest.main()

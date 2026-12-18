from hashlib import sha256
from pathlib import Path
from tempfile import TemporaryDirectory
import shutil
import subprocess
import unittest
from unittest.mock import patch

from boards.de25nano.dreamcast import build, holly_city, holly_gouraud, holly_reciprocal


class HollyCityTest(unittest.TestCase):
    def test_exact_sampler_and_authored_inputs(self):
        rtl = build.RTL / "holly"
        stock = (rtl / build.HOLLY_SAMPLER_RTL).read_bytes()
        prior = holly_gouraud.derive(holly_reciprocal.derive(stock))
        self.assertEqual(sha256(holly_city.derive_sampler(prior)).hexdigest(), holly_city.SAMPLER_SHA256)
        with TemporaryDirectory() as work:
            directory = Path(work)
            holly_city.stage_assets(directory, rtl)
            files = {str(p.relative_to(directory)) for p in directory.rglob("*") if p.is_file()}
            self.assertEqual(files, {*holly_city.RTL, *holly_city.IP_INPUTS, holly_city.VIEWPORT})
            bad = (holly_city.HERE / holly_city.SAMPLER_PATCH).read_bytes() + b"\n"
            (directory / holly_city.SAMPLER_PATCH).write_bytes(bad)
            with patch.object(holly_city, "HERE", directory):
                with self.assertRaisesRegex(ValueError, "City sampler patch"):
                    holly_city.derive_sampler(prior)

    @staticmethod
    def stage_city_sampler(directory):
        rtl = build.RTL / "holly"
        stock = (rtl / build.HOLLY_SAMPLER_RTL).read_bytes()
        prior = holly_gouraud.derive(holly_reciprocal.derive(stock))
        sampler = directory / build.HOLLY_SAMPLER_RTL
        sampler.write_bytes(holly_city.derive_sampler(prior))
        for rom in (build.HOLLY_RECIPROCAL_ROM, build.HOLLY_GOURAUD_ROM):
            shutil.copyfile(rtl / rom, directory / rom)
        return rtl, sampler

    @unittest.skipUnless(shutil.which("verilator") and shutil.which("c++"), "Verilator and C++ required")
    def test_city_bilinear_reuse(self):
        # Exercise the actual staged sampler. The stock stream test has
        # a different divider, shade interface and VQ-only tap reuse.
        with TemporaryDirectory() as work:
            directory = Path(work)
            rtl, sampler = self.stage_city_sampler(directory)
            top = "fes_holly_texture_stream_tb"
            sources = [sampler, rtl / "fes_holly_texture_cache.sv", rtl / "fes_holly_gouraud_shared.sv",
                       rtl / "fes_holly_quad_lod.sv", rtl / "fes_holly_plod_qfifo.sv",
                       rtl / "narrow_vote_pipe.sv", rtl / (top + ".sv")]
            result = subprocess.run(
                ["verilator", "-j", "2", "--binary", "--assert", "--timing", "--timescale", "1ns/1ps",
                 "+define+FES_TEST_CITY_SAMPLER", "--top-module", top, *sources],
                cwd=directory, capture_output=True, text=True, timeout=180)
            self.assertEqual(result.returncode, 0, result.stderr)
            for seed in range(1, 5):
                with self.subTest(seed=seed):
                    result = subprocess.run(
                        [directory / "obj_dir" / ("V" + top), "+verilator+seed+" + str(seed)],
                        cwd=directory, capture_output=True, text=True, timeout=60)
                    self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
                    self.assertIn("Bilinear reuse batch 490 hits=46/48", result.stdout)
                    self.assertIn("PASS ordered point/bilinear", result.stdout)

    @unittest.skipUnless(shutil.which("verilator") and shutil.which("c++"), "Verilator and C++ required")
    def test_city_isp_reset_drains_quarter_reads(self):
        # The frame uses the City sampler's caption and shared-shading ports.
        # Exercise the actual derived module when abandoning a queued row.
        with TemporaryDirectory() as work:
            directory = Path(work)
            rtl, sampler = self.stage_city_sampler(directory)
            top = "fes_holly_isp_reset_tb"
            result = subprocess.run(
                ["verilator", "-j", "2", "--binary", "--assert", "--timing", "--timescale", "1ns/1ps",
                 "+define+FES_DE25_HOLLY_GOURAUD_RECIPROCAL=1", "--top-module", top,
                 "-I" + str(rtl), sampler, rtl / "fes_holly_gouraud_shared.sv",
                 rtl / "fes_holly_quad_lod.sv", rtl / "fes_holly_coords.sv",
                 build.RTL / "sh4/fes_dreamcast_pvr_display.sv",
                 rtl / (top + ".sv")],
                cwd=directory, capture_output=True, text=True, timeout=180)
            self.assertEqual(result.returncode, 0, result.stderr)
            result = subprocess.run(
                [directory / "obj_dir" / ("V" + top)], cwd=directory, capture_output=True, text=True, timeout=60)
            self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
            self.assertIn("ISP abort drains scene, texture and framebuffer requests", result.stdout)

    def test_wet_row_beat_wrapper(self):
        with TemporaryDirectory() as work:
            directory = Path(work)
            build.prepare_system(directory, build.GDROM_RTC, board_loader=True, board_gdrom=True,
                                 menu_controller=True, hps_boot=True, native_aica=True, aica_sdram=True,
                                 aica_audio=True, aica_wet_dsp=True, aica_wave_service=True)
            wrapper = (directory / holly_city.SYSTEM_RTL).read_bytes()
            roots = set(holly_city.SOUL_REGION_SERVICE_SOURCES).union(holly_city.COMPILED_SOURCES.values())
            sources = {name: sha256((build.MISTEROSS / name).read_bytes()).hexdigest() for name in roots}
            self.assertEqual(holly_city.soul_combat_sources(sources), holly_city.SOUL_REGION_SERVICE_SOURCES)
            expected = holly_city.board_source_hashes(sources)[holly_city.SYSTEM_RTL]
            self.assertEqual(sha256(wrapper).hexdigest(), expected)
            for port in (b"framebuffer_read", b"framebuffer_read_beat", b"framebuffer_row_beat"):
                self.assertEqual(wrapper.count(b"." + port + b"(" + port + b")"), 2)

    def test_city_selectors_survive_managed_qsf_merge(self):
        macros = [holly_city.DEPTH_MACRO, holly_city.GATHER_MACRO]
        qsf = "\n".join(macros)
        self.assertEqual(holly_city.city_assignments(qsf, "", selected=True), macros)
        self.assertEqual(holly_city.city_assignments("", "", selected=False), [])
        for macro in macros:
            for local, shell, selected in ((macro, "", False), ("", macro, False),
                                           (qsf.replace(macro, ""), "", True), (qsf, macro, True),
                                           (qsf + "\n" + macro, "", True),
                                           (qsf.replace(macro, macro[:-1] + "0"), "", True)):
                with self.assertRaisesRegex(ValueError, "City Escape selector"):
                    holly_city.city_assignments(local, shell, selected=selected)

    def test_ta_reset_preservation_is_one_exact_assignment_pair(self):
        qsf = "\n".join(holly_city.TA_RESET_ASSIGNMENTS)
        holly_city.verify_reset_assignments(qsf, selected=True)
        holly_city.verify_reset_assignments("", selected=False)
        for changed in ("", qsf + "\n" + qsf, qsf.replace("PRESERVE_REGISTER", "PRESERVE_GENERIC")):
            with self.assertRaisesRegex(ValueError, "TA RESET"):
                holly_city.verify_reset_assignments(changed, selected=True)


if __name__ == "__main__":
    unittest.main()

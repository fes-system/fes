from hashlib import sha256
from pathlib import Path
from tempfile import TemporaryDirectory
import shutil
import subprocess
import unittest
from unittest.mock import patch

from boards.de25nano.dreamcast import build, cpu_capture, holly_city, holly_gouraud, holly_reciprocal


class HollyCityTest(unittest.TestCase):
    def test_exact_sampler_and_authored_inputs(self):
        rtl = build.RTL / "holly"
        stock = (rtl / build.HOLLY_SAMPLER_RTL).read_bytes()
        prior = holly_gouraud.derive(holly_reciprocal.derive(stock))
        delta = (holly_city.HERE / holly_city.SAMPLER_PATCH).read_bytes()
        self.assertEqual(sha256(delta).hexdigest(), holly_city.BURST_SAMPLER_PATCH_SHA256)
        self.assertEqual(sha256(holly_city.derive_sampler(prior)).hexdigest(), holly_city.BURST_SAMPLER_SHA256)
        with TemporaryDirectory() as work:
            directory = Path(work)
            holly_city.stage_assets(directory, rtl)
            files = {str(p.relative_to(directory)) for p in directory.rglob("*") if p.is_file()}
            self.assertEqual(files, {*holly_city.RTL, *holly_city.IP_INPUTS, holly_city.VIEWPORT})
            (directory / holly_city.SAMPLER_PATCH).write_bytes(delta + b"\n")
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
                       rtl / holly_city.BURST_FOOTPRINTS, rtl / "narrow_vote_pipe.sv", rtl / (top + ".sv")]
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

    @staticmethod
    def burst_sources():
        roots = set(holly_city.BURST_CPU_HDMI_SOURCES).union(holly_city.ROOTS)
        return {name: sha256((build.MISTEROSS / name).read_bytes()).hexdigest() for name in roots}

    def test_burst_record_requires_the_complete_source_set_and_ta_reset(self):
        sources = self.burst_sources()
        self.assertIs(holly_city.soul_combat_sources(sources), holly_city.BURST_CPU_HDMI_SOURCES)
        record = holly_city.record_fields(sources, preserve_ta_reset=True)
        self.assertEqual(record[holly_city.BURST_KEY], holly_city.BURST_POLICY)
        self.assertEqual(record["holly_city_sampler_sha256"], holly_city.BURST_SAMPLER_SHA256)
        with self.assertRaisesRegex(ValueError, "TA reset"):
            holly_city.record_fields(sources)
        for path in holly_city.BURST_CPU_HDMI_SOURCES:
            with self.subTest(omitted=path):
                incomplete = sources.copy()
                del incomplete[path]
                with self.assertRaisesRegex(ValueError, "burst renderer source set|City Escape source record"):
                    holly_city.record_fields(incomplete, preserve_ta_reset=True)
        ta = holly_city.HOLLY + "fes_holly_ta.sv"
        for variant in holly_city.BURST_SOURCE_VARIANTS:
            selected = sources | variant
            self.assertIs(holly_city.soul_combat_sources(selected), variant)
            current = variant is holly_city.BURST_CPU_HDMI_SOURCES
            sampler = holly_city.BURST_SAMPLER_SHA256 if current else holly_city.PREVIOUS_BURST_SAMPLER_SHA256
            wrapper = holly_city.BURST_SYSTEM_SHA256 if current else holly_city.PREVIOUS_BURST_SYSTEM_SHA256
            self.assertEqual(holly_city.record_fields(selected, preserve_ta_reset=True),
                             record | {"holly_city_sampler_sha256": sampler})
            board = holly_city.board_source_hashes(selected, hps_only_loader=True)
            fitted = holly_city.fitted_source_hashes(selected)
            self.assertEqual(board[holly_city.SYSTEM_RTL], wrapper)
            self.assertEqual(board[holly_city.SAMPLER_RTL], sampler)
            self.assertEqual(fitted["dreamcast/" + holly_city.SAMPLER_RTL], sampler)
            for name in ("fes_holly_ta.sv", "fes_holly_region.sv", "fes_holly_bin.sv",
                         "fes_holly_frame.sv", "fes_holly_opaque.sv", "fes_holly_tile.sv"):
                path = holly_city.HOLLY + name
                self.assertEqual(board[name], variant[path])
                self.assertEqual(fitted["dreamcast/" + name], variant[path])
                for other in holly_city.BURST_SOURCE_VARIANTS:
                    mixed = selected | {path: other[path]}
                    if not any(all(mixed[k] == v for k, v in candidate.items())
                               for candidate in holly_city.BURST_SOURCE_VARIANTS):
                        self.assertIsNone(holly_city.soul_combat_sources(mixed))
                        with self.assertRaisesRegex(ValueError, "burst renderer source set"):
                            holly_city.record_fields(mixed, preserve_ta_reset=True)
        tampered = sources | {ta: "0" * 64}
        self.assertIsNone(holly_city.soul_combat_sources(tampered))
        with self.assertRaisesRegex(ValueError, "burst renderer source set"):
            holly_city.record_fields(tampered, preserve_ta_reset=True)

    def test_secondary_blend_sources_must_travel_together(self):
        sources = self.burst_sources()
        ta = holly_city.HOLLY + "fes_holly_ta.sv"
        before = holly_city.BURST_YUV_CPU_HDMI_SOURCES
        tennis = holly_city.BURST_TENNIS_CPU_HDMI_SOURCES
        blends = holly_city.BURST_BLENDS_CPU_HDMI_SOURCES
        self.assertNotEqual(before[ta], tennis[ta])
        self.assertEqual(tennis, before | {ta: tennis[ta]})
        direct = holly_city.BURST_DIRECT_PITCH_CPU_HDMI_SOURCES
        self.assertNotEqual(blends[ta], direct[ta])
        self.assertEqual(direct, blends | {ta: direct[ta]})
        ranged = holly_city.BURST_DIRECT_RANGE_CPU_HDMI_SOURCES
        self.assertEqual(direct[ta], ranged[ta])
        strips = holly_city.BURST_STRIP_LENGTH_CPU_HDMI_SOURCES
        self.assertNotEqual(ranged[ta], strips[ta])
        self.assertEqual(strips, ranged | {ta: strips[ta]})
        self.assertIsNone(holly_city.soul_combat_sources(sources | {ta: ranged[ta]}))
        changed = {path for path in tennis if tennis[path] != blends[path]}
        self.assertEqual(changed, {holly_city.HOLLY + f"fes_holly_{component}.sv"
                                   for component in ("frame", "opaque", "region", "ta", "tile")})
        for previous in (before, tennis, blends, direct):
            self.assertIs(holly_city.soul_combat_sources(sources | previous), previous)
            for path in changed:
                if previous[path] == sources[path]:
                    continue
                with self.subTest(path=path, digest=previous[path]):
                    mixed = sources | {path: previous[path]}
                    self.assertIsNone(holly_city.soul_combat_sources(mixed))
                    with self.assertRaisesRegex(ValueError, "burst renderer source set"):
                        holly_city.record_fields(mixed, preserve_ta_reset=True)
                    with self.assertRaisesRegex(ValueError, "burst renderer source set"):
                        holly_city.burst_sampler(mixed)

    def test_tile_sort_requires_matching_ta_and_region(self):
        sources = self.burst_sources()
        ta = holly_city.HOLLY + "fes_holly_ta.sv"
        region = holly_city.HOLLY + "fes_holly_region.sv"
        strips = holly_city.BURST_STRIP_LENGTH_CPU_HDMI_SOURCES
        sorted_tiles = holly_city.BURST_TILE_SORT_CPU_HDMI_SOURCES
        # The active TA adds a staging handshake after the sort revision.
        self.assertEqual(sorted_tiles, strips | {
            ta: "fa78574c3816b9c1a47754028917565c91272ecc93b314148143305d297de6a5",
            region: sorted_tiles[region],
        })
        self.assertNotEqual(sources[ta], sorted_tiles[ta])
        self.assertIsNone(holly_city.soul_combat_sources(sources | {ta: sorted_tiles[ta]}))
        self.assertIs(holly_city.soul_combat_sources(sources | sorted_tiles), sorted_tiles)
        for path in (ta, region):
            with self.subTest(path=path):
                self.assertNotEqual(sorted_tiles[path], strips[path])
                mixed = sources | sorted_tiles | {path: strips[path]}
                self.assertIsNone(holly_city.soul_combat_sources(mixed))
                with self.assertRaisesRegex(ValueError, "burst renderer source set"):
                    holly_city.burst_sampler(mixed)
        self.assertNotEqual(sources[region], sorted_tiles[region])
        self.assertIsNone(holly_city.soul_combat_sources(sources | {region: sorted_tiles[region]}))

    def test_projected_range_sources_select_all_three_stages_together(self):
        paths = {holly_city.HOLLY + f"fes_holly_{stage}.sv"
                 for stage in ("frame", "region", "triangle")}
        sources = self.burst_sources()
        for prior, projected in (
            (holly_city.BURST_BLENDS_CPU_HDMI_SOURCES,
             holly_city.BURST_PROJECTED_RANGE_CPU_HDMI_SOURCES),
            (holly_city.BURST_DIRECT_PITCH_CPU_HDMI_SOURCES,
             holly_city.BURST_DIRECT_RANGE_CPU_HDMI_SOURCES),
        ):
            self.assertEqual({key for key in prior if prior[key] != projected[key]}, paths)
            self.assertIs(holly_city.soul_combat_sources(sources | projected), projected)
            for path in paths:
                with self.subTest(path=path):
                    mixed = sources | projected | {path: prior[path]}
                    self.assertIsNone(holly_city.soul_combat_sources(mixed))
                    self.assertIsNone(holly_city.soul_combat_sources(
                        sources | {path: projected[path]}))

    def test_vote_pipe_matches_renderer_generation(self):
        sources = self.burst_sources()
        pipe = holly_city.HOLLY + "narrow_vote_pipe.sv"
        current = sources[pipe]
        for index, prior in enumerate(holly_city.PREVIOUS_BURST_SOURCE_VARIANTS):
            with self.subTest(profile=index):
                self.assertNotEqual(prior[pipe], current)
                before = sources | prior
                self.assertIs(holly_city.soul_combat_sources(before), prior)
                for mixed in (before | {pipe: current}, sources | {pipe: prior[pipe]}):
                    self.assertIsNone(holly_city.soul_combat_sources(mixed))
                    with self.assertRaisesRegex(ValueError, "burst renderer source set"):
                        holly_city.burst_sampler(mixed)

    def test_buffered_renderer_requires_interleaved_texture_writes(self):
        sources = self.burst_sources()
        writer = holly_city.HOLLY + "fes_holly_framebuffer.sv"
        self.assertEqual(holly_city.BURST_RTL[writer], sources[writer])
        # F29 without texture writes, then the merged writer before the VRAM wrap fix.
        for prior in ("18da945450ef55d0e843f9b6906f8d029b6def552b3ebe7fed5b9c68ddd49106",
                      "0b66fbf28dbd7631b4eb4044e9e0aef9cb7147d4adf7aee2f1af86b1f32731ee"):
            with self.subTest(digest=prior):
                self.assertNotEqual(prior, sources[writer])
                mixed = sources | {writer: prior}
                self.assertIsNone(holly_city.soul_combat_sources(mixed))
                with self.assertRaisesRegex(ValueError, "burst renderer source set"):
                    holly_city.record_fields(mixed, preserve_ta_reset=True)
                with self.assertRaisesRegex(ValueError, "burst renderer source set"):
                    holly_city.burst_sampler(mixed)

    def test_buffered_exporter_requires_both_short_fields_and_packed_storage(self):
        sources = self.burst_sources()
        path = holly_city.BOARD + "fes_dreamcast_frame_export.sv"
        self.assertIs(holly_city.soul_combat_sources(sources), holly_city.BURST_CPU_HDMI_SOURCES)
        # Reject the prior buffered exporter and both of its parents.
        for digest in ("6209d960cb9369f30a81bdc2063a8b4b37e254319792421fff4613725ed29497",
                       "6f5b994709523cb52014811d1887abc99f9390ad7b90b527e0ad4bd5318f3f36",
                       "b6c256305e75d3ca8b76b49676dc2f780961660e8b7c47ed397e8b0d7aead30f"):
            with self.subTest(digest=digest):
                mixed = sources | {path: digest}
                self.assertIsNone(holly_city.soul_combat_sources(mixed))
                with self.assertRaisesRegex(ValueError, "burst renderer source set"):
                    holly_city.record_fields(mixed, preserve_ta_reset=True)

    def test_buffered_machine_rejects_cross_generation_inputs(self):
        sources = self.burst_sources()
        previous = sources | holly_city.BURST_TENNIS_CPU_HDMI_SOURCES
        for path in holly_city.BURST_TENNIS_CPU_HDMI_SOURCES:
            if sources[path] == previous[path]:
                continue
            for selection, other in ((sources, previous), (previous, sources)):
                with self.subTest(path=path, current=selection is sources):
                    mixed = selection | {path: other[path]}
                    self.assertIsNone(holly_city.soul_combat_sources(mixed))
                    with self.assertRaisesRegex(ValueError, "burst renderer source set"):
                        holly_city.record_fields(mixed, preserve_ta_reset=True)
                    with self.assertRaisesRegex(ValueError, "burst renderer source set"):
                        holly_city.burst_sampler(mixed)

    def test_burst_clamp_sources_must_match_as_a_set(self):
        sources = self.burst_sources()
        prior = holly_city.BURST_PRIOR_CPU_HDMI_SOURCES
        names = ("fes_holly_frame.sv", "fes_holly_opaque.sv", "fes_holly_region.sv")
        previous = sources | prior
        self.assertIs(holly_city.soul_combat_sources(previous), prior)
        self.assertEqual(holly_city.record_fields(previous, preserve_ta_reset=True),
                         holly_city.record_fields(sources, preserve_ta_reset=True) |
                         {"holly_city_sampler_sha256": holly_city.PREVIOUS_BURST_SAMPLER_SHA256})
        for selection in (sources, previous):
            board = holly_city.board_source_hashes(selection, hps_only_loader=True)
            fitted = holly_city.fitted_source_hashes(selection)
            for name in names:
                path = holly_city.HOLLY + name
                self.assertEqual(board[name], selection[path])
                self.assertEqual(fitted["dreamcast/" + name], selection[path])
                other = previous if selection is sources else sources
                mixed = selection | {path: other[path]}
                with self.assertRaisesRegex(ValueError, "burst renderer source set"):
                    holly_city.record_fields(mixed, preserve_ta_reset=True)

    @staticmethod
    def _wet_system(directory):
        build.prepare_system(directory, build.GDROM_RTC, board_loader=True, board_gdrom=True,
                             menu_controller=True, hps_boot=True, native_aica=True, aica_sdram=True,
                             aica_audio=True, aica_wet_dsp=True, aica_wave_service=True,
                             jtag_loader=False, marvel_trace=True, write_gather=True, local_wram=True)
        return (directory / holly_city.SYSTEM_RTL).read_text()

    @unittest.skipUnless(shutil.which("verilator") and shutil.which("c++"), "Verilator and C++ required")
    def test_area7_read_on_the_playable_bus(self):
        with TemporaryDirectory() as work:
            directory = Path(work)
            wrapper = self._wet_system(directory)
            # Exercise the generated decode and return mux with the board's unused port tied low.
            start = wrapper.index("    wire select_ram =")
            end = wrapper.index("\n", wrapper.index("    assign core_ext_mem_rdata =", start))
            tb = directory / "read_tb.sv"
            tb.write_text("""
module read_tb;
    bit clk, reset, core_ext_mem_valid;
    bit [31:0] ext_mem_addr;
    bit [3:0] ext_mem_wstrb;
    // Same scalar area decode checked at the SH-4 boundary.
    wire [3:0] core_ext_mem_map = {ext_mem_addr[28:8] == 21'h005f70,
                                ext_mem_addr[28:17] == 12'h010,
                                ext_mem_addr[28:21] == 0,
                                ext_mem_addr[28:26] == 3'b011};
    wire ext_mem_ready = 0, ext_mem_rvalid = 0;
    wire [31:0] ext_mem_rdata = '1;
    wire ext_mem_valid, core_ext_mem_ready, core_ext_mem_rvalid, core_ext_mem_r_last;
    wire [31:0] core_ext_mem_rdata;
""" + wrapper[start:end] + """
    assign system_ready = 0;
    assign system_rvalid = 0;
    assign gd_pio_ready = 0;
    assign gd_pio_rvalid = 0;

    task automatic tick;
        #1; clk = 1; #1; clk = 0; #1;
    endtask
    task automatic read_zero(input logic [31:0] addr);
        ext_mem_addr = addr;
        core_ext_mem_valid = 1;
        #1;
        assert (core_ext_mem_ready && !ext_mem_valid) else $fatal(1, "unanswered %h", addr);
        tick();
        assert (core_ext_mem_rvalid && core_ext_mem_r_last && core_ext_mem_rdata == 0);
    endtask
    initial begin
        reset = 1;
        tick();
        reset = 0;
        assert (!core_ext_mem_rvalid);
        // Confidential Mission reads a flags word at +4, then the type at +0.
        read_zero(32'h3f800004);
        read_zero(32'h3f800000);
        read_zero(32'h3c000000);
        read_zero(32'h3ffffffc);
        core_ext_mem_valid = 0;
        tick();
        assert (!core_ext_mem_rvalid);
        core_ext_mem_valid = 1;
        ext_mem_addr = 32'h3f800004;
        ext_mem_wstrb = 4'hf;
        tick();
        assert (!core_ext_mem_ready && ext_mem_valid && !core_ext_mem_rvalid);
        ext_mem_wstrb = 0;
        ext_mem_addr = 32'h3bfffffc;
        tick();
        assert (!core_ext_mem_ready && ext_mem_valid && !core_ext_mem_rvalid);
        ext_mem_addr = 32'hff800004;
        tick();
        assert (!core_ext_mem_ready && ext_mem_valid && !core_ext_mem_rvalid);
        read_zero(32'h7c000000);
        read_zero(32'h10000000);
        reset = 1;
        tick();
        assert (!core_ext_mem_rvalid);
        $finish;
    end
endmodule
""")
            subprocess.run(["verilator", "-j", "2", "--binary", "--assert", "--timing", "--top-module",
                            "read_tb", tb.name], cwd=directory, check=True, stdout=subprocess.DEVNULL)
            subprocess.run([directory / "obj_dir/Vread_tb"], cwd=directory, check=True)

    def test_wet_row_beat_wrapper(self):
        with TemporaryDirectory() as work:
            directory = Path(work)
            original = self._wet_system(directory)
            expected = holly_city.board_source_hashes(self.burst_sources(), hps_only_loader=True)
            self.assertIn(".trace_gather_b()", original)
            self.assertEqual(sha256(original.encode()).hexdigest(), expected[holly_city.SYSTEM_RTL])
            wrapper = cpu_capture.system_with_running(original, cpu_capture.replace_once)
            self.assertEqual(cpu_capture.original_system(wrapper, cpu_capture.replace_once), original)
            self.assertEqual(sha256(wrapper.encode()).hexdigest(),
                             "4268d088d75a772976867300da4c9a50adf890be615a4fc423ab7eb28ac03b96")
            for port in ("framebuffer_read", "framebuffer_read_beat", "framebuffer_row_beat"):
                self.assertEqual(wrapper.count(f".{port}({port})"), 2)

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

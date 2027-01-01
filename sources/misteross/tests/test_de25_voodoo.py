"""Check SST-1 synthesis inputs without a Quartus installation."""
import hashlib
import json
from pathlib import Path
import re
import subprocess
import tempfile
import tomllib
import unittest
from unittest import mock

from boards.de25nano.producers import build_machine_package as common, build_voodoo_package as producer
from boards.de25nano.scanout import audio_reference, machine_findings
from boards.de25nano.voodoo import build, compare, fit, run, signoff_bases


class ReplayFitTests(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory(prefix="fes-sst1-fit-")
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name)
        (self.root / "OWNER").write_text("owner: FES / test_de25_voodoo\n"
                                         "purpose: test ROMs\nwhen: test finishes\n")
        self.rom = self.root / "input.hex"

    def test_short_and_full_rom(self):
        for words, capacity in ((1, 2), (23, 32), (7511, 8192), (8192, 8192)):
            with self.subTest(words=words):
                out = self.root / str(words)
                data = b"00012000000000\n" * (words - 1) + b"00012800000001\n"
                self.rom.write_bytes(data)
                top = fit.prepare(out, self.rom)
                self.assertEqual(top, fit.ROM_TOP)
                qsf = (out / f"{top}.qsf").read_text().splitlines()
                self.assertIn(f"set_parameter -name WORDS {words}", qsf)
                self.assertEqual((out / "replay.hex").read_bytes(), data)
                padded = data + b"00000000000000\n" * (capacity - words)
                self.assertEqual((out / "replay_init.hex").read_bytes(), padded)
                hashes = (out / "rtl.sha256").read_text().splitlines()
                for name in ("replay.hex", "replay_init.hex"):
                    digest = hashlib.sha256((out / name).read_bytes()).hexdigest()
                    self.assertIn(f"{digest}  {name}", hashes)

    def test_invalid_rom_never_creates_a_project(self):
        out = self.root / "project"
        for data in (b"", b"00000200000000\n", b"0000001234\n", b"00012000000000\n" * 8193):
            self.rom.write_bytes(data)
            with self.assertRaisesRegex(ValueError, "aligned 56-bit"):
                fit.prepare(out, self.rom)
            self.assertFalse(out.exists())

    def test_raw_cartridge_addresses_data_and_admission(self):
        self.rom.write_bytes(b"80000c01234567\n00012800000001\n")
        packed = bytes.fromhex("0c008000 67452301 28010000 01000000")
        self.assertEqual(run.cartridge(self.rom), packed)
        with mock.patch.object(run.subprocess, "run", side_effect=subprocess.CalledProcessError(1, "board")):
            with self.assertRaises(subprocess.CalledProcessError):
                run.check_cartridge("board", self.rom, "image")
        self.assertFalse(self.rom.with_suffix(".sst").exists())
        with mock.patch.object(run.subprocess, "run") as call:
            run.check_cartridge("board", self.rom, "image")
            self.assertTrue(call.call_args.kwargs["check"])
        self.assertEqual(self.rom.with_suffix(".sst").read_bytes(), packed)
        self.rom.write_bytes(b"00000000000000\n" * 8192)
        self.assertEqual(len(run.cartridge(self.rom)), 65536)

    def test_native_rgb565_comparison(self):
        ppm = self.root / "frame.ppm"
        image = b"\xf8\xfc\x00" * (640 * 480)
        ppm.write_bytes(compare.HEADER + image)
        # Both zero extension and bit replication preserve the original 565.
        match = compare.compare(ppm, b"\xff\xff\x00" * (640 * 480))
        self.assertEqual(match["mismatches"], 0)
        changed = bytearray(image)
        changed[3 * (80 * 640 + 23) + 2] = 8
        mismatch = compare.compare(ppm, changed)
        self.assertEqual(mismatch["mismatches"], 1)
        self.assertEqual(mismatch["first"], {"x": 23, "y": 80, "expected": "ffe0", "actual": "ffe1"})
        with self.assertRaises(ValueError):
            compare.compare(ppm, image[:-3])
        with self.assertRaises(ValueError):
            compare.unpack_png(ppm)

    def test_full_component_and_native_axi_conduit(self):
        selected = build.board.capture(build)
        files, _, _ = build.board.component_files(build, selected)
        wrapper, ports = build.memory_port(selected[build.memory.SHELL + build.memory.BOARD_RTL],
                                           build.memory.CONDUIT)
        self.assertIn(b".clk(ddram_clk), .reset_n(port_reset_n)", wrapper)
        self.assertIn(b"axi4lite_reset_n_reset_n(port_reset_n)", wrapper)
        self.assertNotIn(b"ninit_done", wrapper)
        self.assertNotIn(b"fes_de25_top_reset", wrapper)
        self.assertNotIn(b"cal_reset_n", wrapper)
        self.assertIn(b".reset_reset_n(port_reset_n)", wrapper)
        self.assertIn(b".fabric100_clk(ddram_clk)", wrapper)
        self.assertIn(b".control50_clk(ddram_clk)", wrapper)
        self.assertLess(wrapper.index(b"wire [1:0] cal_rresp;"), wrapper.index(b".rdata_calibrated("))
        self.assertIn(b"cal_rdata[0] && cal_rresp == 2'b00", wrapper)
        tcl = files[build.COMPONENT + "_hw.tcl"].decode()
        self.assertIn("feed feed_ clk_sys system_reset 5 32", tcl)
        self.assertEqual(build.FEED_OFFSET, 0x10340)
        self.assertEqual(build.record_parameters(None)["feed_words"], 2048)
        for name in build.CARD:
            self.assertIn(name, files)
            self.assertEqual(tcl.count(name), 1)
        for path in build.IA32:
            name = Path(path).name
            self.assertIn(name, files)
            self.assertEqual(tcl.split().count(name), 1)
        for name in ("bresp", "rresp", "rlast"):
            self.assertIn(("_" + name + "(" + name + ")").encode(), wrapper)
            self.assertIn((name, "Input", 1 if name == "rlast" else 2), ports)
        self.assertEqual(len(ports), len(build.memory.CONDUIT) + 3)
        self.assertIn(("port_reset_n", "Output", 1), ports)
        self.assertIn(("cal_reset_n", "Output", 1), build.memory.CONDUIT)
        top = "//`define ENABLE_LPDDR4B\nqsys_top soc_inst (\n);\nendmodule\n"
        machine = build.memory.board_top(top, ports=ports, shared_clock=build.FPGA_DDR_SHARED_CLOCK)
        self.assertNotIn(".clock50(", machine)
        self.assertNotIn(".ninit_done(", machine)
        self.assertIn(".ddram_clk(fpga_ddr_clk)", machine)
        self.assertIn(".clock50(CLOCK1_50)", build.memory.board_top(top))

    def test_triangle_rom_matches_the_offline_scene(self):
        with mock.patch.object(run, "replay_rom"), mock.patch.object(run, "verify"), \
                mock.patch.object(run, "expect_rejection"):
            run.offline_rom(None, self.root)
        capture = (self.root / "triangle.bin").read_bytes()[64:]
        words = [int.from_bytes(capture[n+12:n+16], "little") << 32 |
                 int.from_bytes(capture[n+16:n+20], "little") for n in range(0, len(capture), 24)]
        source = (run.HERE / "fes_sst1_cartridge.sv").read_text()
        actual = re.findall(r"5'd(\d+): triangle = 56'h([0-9a-f]{6}_[0-9a-f]{8});", source)
        self.assertEqual([(int(i), int(w, 16)) for i, w in actual], list(enumerate(words)))

    def test_placement_review_is_limited_to_the_named_registers(self):
        prefix = "soc_inst|subsys_periph|fes_scanout|fes_scanout|guest|"
        sdc = (build.HERE / "voodoo-clocks.sdc").read_text()

        def review(nodes, raster=()):
            paths = [prefix + node for node in nodes]
            paths.extend(prefix.removesuffix("guest|") + "replay|card|card|raster|" + node
                         for node in raster)
            report = (f"; TMC-20602 - Endpoint tension ; Low ; {len(paths)} ;\n"
                      "Status: Failed\n; TMC-20602 - Endpoint tension ;\n"
                      "; Register Name ; Waived ;\n" +
                      "".join(f"; {path} ; ;\n" for path in paths))
            return machine_findings.review(report, sdc, signoff_bases.BASES)

        sync = "link|active_sync[1]"
        cpu = ["processor|fetch|insn.op[1]~DUPLICATE", "processor|gpr[4][20]~ENA_dff",
               "header[5][4]~BLOCK_INPUT_MUX_PASSTHROUGH_X55_Y33_N0_I0_dff",
               "processor|i7022~1_BLOCK_INPUT_MUX_PASSTHROUGH_X55_Y33_N0_I7_dff"]
        self.assertEqual(review([sync] + cpu)[0]["violations"], 5)
        placed = "_BLOCK_INPUT_MUX_PASSTHROUGH_X61_Y30_N0_I27_dff"
        signals = ["processor|i5779~xsyn_295" + placed,
                   "processor|reg_mask[31]~1" + placed,
                   "processor|fpu|rounding|res.slot[2]",
                   "processor|fpu|normal|slot[2]~DUPLICATE",
                   "processor|fpu|normal|active[3]~DUPLICATE_C4_X35_Y31_N0_I3_dff",
                   "processor|fpu|normal|slot[0]~DUPLICATE_Duplicate"]
        self.assertEqual(review([sync] + signals)[0]["violations"], 1 + len(signals))
        self.assertEqual(review([sync])[0]["violations"], 1)
        self.assertEqual(review([sync, "stage.START"])[0]["violations"], 2)
        with self.assertRaises(machine_findings.BuildError):
            review([sync, "stage.START", "stage.START"])
        passthrough = "processor|i1570~BLOCK_INPUT_MUX_PASSTHROUGH_X61_Y31_N0_I31_dff"
        self.assertEqual(review([sync, passthrough])[0]["violations"], 2)
        with self.assertRaises(machine_findings.BuildError):
            review([sync, passthrough, passthrough])
        placed_mask = "processor|reg_mask[31]~0_BLOCK_INPUT_MUX_PASSTHROUGH_X54_Y32_N0_I21_dff"
        alternate = "processor|i1570~BLOCK_INPUT_MUX_PASSTHROUGH_X54_Y32_N0_I16_dff"
        retimed = ["processor|fetch|valid~RTM", "processor|fetch|insn.op[2]~RTM"]
        retimed.extend("processor|fetch|insn.op[4]~RTM" + suffix
                       for suffix in ("_1", "_2", "_3", "_6", "DUPLICATE"))
        slow = ["processor|fpu|arithmetic|slow|" + node for node in ("out_valid", "busy~DUPLICATE")]
        self.assertEqual(review([sync, alternate, placed_mask] + retimed + slow,
                                ["state.IDLE"])[0]["violations"], 13)
        for extras in ([alternate, passthrough], [placed_mask] * 8, retimed + retimed[:1], slow * 2):
            with self.subTest(extras=extras), self.assertRaises(machine_findings.BuildError):
                review([sync] + extras)
        fitted = [
            "processor|gpr[1][29]~RTM_35DUPLICATEENA_dff",
            "processor|gpr[1][21]~RTM_92_R6_X46_Y35_N0_I6_dff",
            "processor|reg_mask[31]~0_BLOCK_INPUT_MUX_PASSTHROUGH_X55_Y31_N0_I13_dff",
            "processor|fetch|insn.op[2]~RTMDUPLICATE",
            "processor|fetch|insn.op[4]~RTM_4",
            "processor|fetch|insn.dst_mem~DUPLICATE_Duplicate_2",
            "processor|fpu|top[1]~RTM_1DUPLICATE_Duplicate_49",
            "processor|fpu|normal|slot[2]~_Duplicate",
            "processor|fpu|rounding|valid[2]",
            "processor|fpu|short_head~0_BLOCK_INPUT_MUX_PASSTHROUGH_X38_Y36_N0_I38_dff",
            "processor|fpu|Mux_0~2xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X38_Y36_N0_I74_dff",
        ]
        self.assertEqual(review([sync] + fitted)[0]["violations"], 1 + len(fitted))
        for node, limit in zip(fitted, (14, 14, 7, 7, 7, 1, 6, 2, 1, 5, 5), strict=True):
            with self.subTest(node=node), self.assertRaises(machine_findings.BuildError):
                review([sync] + [node] * (limit + 1))
        for node in (fitted[0].replace("[29]", "[28]"), fitted[1].replace("gpr[1]", "gpr[2]"),
                     fitted[5].replace("dst_mem", "src_mem"), fitted[6].replace("top[1]", "top[0]"),
                     fitted[7].replace("slot[2]", "slot[3]"), fitted[8].replace("valid[2]", "valid[1]"),
                     fitted[9].replace("I38", "I37"), fitted[10].replace("Mux_0", "Mux_2")):
            with self.subTest(node=node), self.assertRaises(machine_findings.BuildError):
                review([sync, node])
        # The parallel probe placement reported one duplicate of raster
        # IDLE instead of the original and a mux on the final run stage.
        mux = "link|active_sync[1]~BLOCK_INPUT_MUX_PASSTHROUGH_X73_Y30_N0_I12_dff"
        probe = [
            ("stage.START~" + placed[1:], 24),
            ("header[13][17]", 50),
            ("header[15][23]~" + placed[1:], 75),
            ("link|done", 1),
            ("processor|checked[31]~DUPLICATE_Duplicate_66", 108),
            ("processor|probed[31]~_Duplicate_10", 78),
            ("processor|state.WRITE~DUPLICATE", 3),
            ("processor|address[0]~211xsyn" + placed, 28),
            ("processor|Decoder_4~2" + placed, 33),
            ("processor|i1571~BLOCK_INPUT_MUX_PASSTHROUGH_X49_Y31_N0_I79_dff", 2),
            ("processor|reg_mask[31]~0_BLOCK_INPUT_MUX_PASSTHROUGH_X49_Y31_N0_I77_dff", 4),
            ("processor|fetch|insn.base[2]~DUPLICATE", 9),
            ("processor|fetch|select[3]~4" + placed, 3),
            ("processor|fetch|g_way[3].slots[0].tag_rtl_rtl_0|auto_generated|altera_syncram_impl1|"
             "address_reg_b[0]~" + placed[1:], 6),
            ("processor|cache|current[18]", 12),
            ("processor|cache|strobe[38]~DUPLICATEENA_dff", 11),
            ("processor|cache|bypass_way[1]", 6),
            ("processor|cache|reduce_nor_3~8xsyn" + placed, 19),
            (mux, 1),
        ]
        self.assertEqual(review([sync] + [node for node, _ in probe],
                                ["state.IDLE~DUPLICATE"])[0]["violations"], 2 + len(probe))
        for node, limit in probe:
            with self.subTest(node=node), self.assertRaises(machine_findings.BuildError):
                review([sync] + [node] * (limit + 1))
        # Alternate bank and cache placement. The input muxes on the run
        # signal belong to the second stage, never to the first flop.
        muxes = [sync + "~BLOCK_INPUT_MUX_PASSTHROUGH_" + location + "_dff"
                 for location in ("X63_Y28_N0_I4", "X61_Y33_N0_I72")]
        tag = "fetch|g_way[2].slots[0].tag_rtl_rtl_0|auto_generated|altera_syncram_impl1|"
        alternate_probe = [
            ("checking~_Duplicate_1", 108),
            ("checked_size[1]~DUPLICATE", 108),
            ("changed[5]~DUPLICATE" + placed, 78),
            ("expected_sp[10]~_Duplicate", 78),
            ("previewed~_Duplicate", 78),
            ("state.WRITE", 3),
            ("proposed[0]~65" + placed, 28),
            ("reduce_or_10~2xsyn" + placed, 28),
            ("reg_number[2]~4_BLOCK_INPUT_MUX_PASSTHROUGH_X52_Y32_N0_I47_dff", 2),
            ("fetch|insn.use_index~DUPLICATEENA_dff", 9),
            ("fetch|preview.base[0]~2" + placed, 4),
            ("fetch|select[2]~2" + placed, 6),
            (tag + "mux4|rtl~31" + placed, 8),
            (tag.replace("way[2]", "way[3]") + "address_reg_b[0]~DUPLICATE" + placed, 6),
            ("cache|current[10]~" + placed[1:], 2),
            ("cache|offset[1]~DUPLICATE", 11),
            ("cache|state.LOOK", 6),
            ("cache|state.IDLE~DUPLICATE" + placed, 2),
            ("cache|i1701770~5xsyn" + placed, 8),
            ("cache|shift_left_1~3" + placed, 19),
        ]
        paths = [sync, "header[13][24]"] + muxes + ["processor|" + n for n, _ in alternate_probe]
        self.assertEqual(review(paths)[0]["violations"], len(paths))
        for node, limit in alternate_probe:
            with self.subTest(node=node), self.assertRaises(machine_findings.BuildError):
                review([sync] + ["processor|" + node] * (limit + 1))
        with self.assertRaises(machine_findings.BuildError):
            review([sync] + muxes + muxes[:1])
        # The next fit moved the set lookup and line increment muxes.
        # Keep each group bounded independently of the other cache logic.
        lookup_mux = sync + "~BLOCK_INPUT_MUX_PASSTHROUGH_X78_Y31_N0_I28_dff"
        fourth = "processor|" + tag.replace("way[2]", "way[3]")
        lookup = [
            (lookup_mux, 3),
            ("header[15][1]~DUPLICATE", 2),
            ("header[15][24]", 2),
            ("header[13][14]", 50),
            ("header[14][24]", 50),
            ("processor|checking~DUPLICATE", 108),
            ("processor|bar_read~DUPLICATE", 1),
            ("processor|address[0]~135" + placed, 7),
            ("processor|proposed[0]~25xsyn" + placed, 9),
            ("processor|reg_number[2]~4_BLOCK_INPUT_MUX_PASSTHROUGH_X58_Y31_N0_I76_dff", 7),
            ("processor|reg_mask[31]~0_BLOCK_INPUT_MUX_PASSTHROUGH_X55_Y30_N0_I36_dff", 7),
            ("processor|fetch|insn.use_base", 9),
            ("processor|fetch|preview.repeat_string~1" + placed, 1),
            (fourth + "ram_block2a124~" + placed[1:], 6),
            ("processor|cache|current[19]~DUPLICATEENA_dff", 6),
            ("processor|cache|current[6]~" + placed[1:], 6),
            ("processor|cache|second~DUPLICATE" + placed, 4),
            ("processor|cache|strobe[16]~ENA_dff", 4),
            ("processor|cache|state.LOOK~DUPLICATE" + placed, 7),
            ("processor|cache|i1702480~2_R6_X84_Y31_N0_I15_dff", 10),
            ("processor|cache|reduce_nor_3~7" + placed, 10),
            ("processor|cache|add_2~76" + placed, 7),
        ]
        self.assertEqual(review([sync] + [n for n, _ in lookup])[0]["violations"], 1 + len(lookup))
        for node, limit in lookup:
            with self.subTest(node=node), self.assertRaises(machine_findings.BuildError):
                review([sync] + [node] * (limit + 1))
        for node in (lookup_mux.replace("[1]", "[0]"), lookup_mux.replace("I28", "I29"),
                     "header[15][0]~DUPLICATE", "header[15][25]", "processor|bar_done~DUPLICATE",
                     "processor|address[0]~136" + placed, "processor|proposed[0]~24xsyn" + placed,
                     fourth + "ram_block2a125~" + placed[1:], "processor|fetch|preview.repeat_string~2" + placed,
                     "processor|reg_number[2]~4_BLOCK_INPUT_MUX_PASSTHROUGH_X58_Y31_N0_I75_dff",
                     "processor|cache|current[20]~DUPLICATEENA_dff", "processor|cache|strobe[15]~ENA_dff",
                     "processor|cache|state.RETRY~DUPLICATE" + placed, "processor|cache|i1702480~1" + placed,
                     "processor|cache|reduce_nor_3~9" + placed, "processor|cache|add_2~77" + placed):
            with self.subTest(node=node), self.assertRaises(machine_findings.BuildError):
                review([sync, node])
        for node in ("checking~_Duplicate_2", "checked_size[2]~DUPLICATE", "state.WRITING",
                     "expected_sp[32]~_Duplicate", "changed[7]~DUPLICATE" + placed,
                     "fetch|preview.base[3]~2" + placed, tag + "mux4|rtl~32" + placed,
                     tag.replace("way[2]", "way[1]") + "mux4|rtl~31" + placed,
                     "cache|current[20]~" + placed[1:], "cache|i1701770~4xsyn" + placed,
                     "cache|state.REFILL~DUPLICATE" + placed, "cache|shift_left_1~4" + placed):
            with self.subTest(node=node), self.assertRaises(machine_findings.BuildError):
                review([sync, "processor|" + node])
        for node in (mux.replace("[1]", "[0]"), mux.replace("I12", "I13"), "link|done~DUPLICATE",
                     muxes[0].replace("[1]", "[0]"), muxes[1].replace("I72", "I73"),
                     "header[15][25]~" + placed[1:], "processor|checked[32]", "processor|changed[8]",
                     "processor|cache|current[9]", "processor|cache|bypass_way[2]",
                     "processor|cache|strobe[31]~ENA_dff", "processor|cache|reduce_nor_2~0" + placed,
                     "processor|fetch|select[2]~4" + placed, "processor|fetch|insn.base[3]",
                     "processor|state.WRITE~DUPLICATEENA_dff", "processor|address[1]~211xsyn" + placed):
            with self.subTest(node=node), self.assertRaises(machine_findings.BuildError):
                review([sync, node])
        for raster in (["state.IDLE"] * 2, ["state.IDLE", "state.IDLE~DUPLICATE"],
                       ["state.IDLE~DUPLICATE"] * 2, ["state.WRITE"]):
            with self.subTest(raster=raster), self.assertRaises(machine_findings.BuildError):
                review([sync], raster)
        for extra in ("fifo|wgray[0]", "link|active_sync[0]", "processor|fpu|left[0]",
                      passthrough.replace("1570", "1571"), passthrough.replace("I31", "I21"),
                      "processor|fetch|insn.op[4]~RTM_5", "processor|fetch|insn.op[1]~RTM",
                      "processor|fetch|valid~RTM_1", placed_mask.replace("X54", "X55"),
                      "processor|fpu|arithmetic|slow|busy", "processor|fpu|arithmetic|slow|out_ready",
                      "stage.CHECK", "stage.START|other", "stage.START~DUPLICATE",
                      "processor|fetch|insn.op[6]", "header[13][4]", "processor|i7022~1",
                      "processor|fpu|normal|slot[3]", "processor|fpu|normal|active[2]",
                      "processor|fpu|rounding|res.slot[3]", "processor|fpu|normal|slot[1]|other",
                      "processor|reg_mask[32]~1" + placed, "processor|i5779~xsyn_295",
                      "processor|state.ISSUE~DUPLICATE|other", "processor|gpr[8][0]"):
            with self.subTest(extra=extra), self.assertRaises(machine_findings.BuildError):
                review([sync, extra])
        with self.assertRaises(machine_findings.BuildError):
            review(cpu)
        for key in ("boards/de25nano/voodoo/fes_sst1_raster.sv",
                    "cores/fes-common/rtl/i386/fes_x87_core.sv",
                    "cores/fes-common/rtl/i386/fes_x87_slow.sv"):
            self.assertEqual(signoff_bases.SOURCES[key],
                             hashlib.sha256((common.ROOT / key).read_bytes()).hexdigest())
        for name in ("fes_ia32.sv", "fes_ia32_fetch.sv", "fes_ia32_host.sv", "fes_ia32_cache.sv",
                     "fes_ia32_float.sv", "fes_ia32_real53.sv", "fes_ia32_fifo.sv"):
            key = "boards/de25nano/voodoo/ia32/" + name
            self.assertEqual(signoff_bases.SOURCES[key],
                             hashlib.sha256((build.HERE / "ia32" / name).read_bytes()).hexdigest())

    def test_posting_queue_and_clock_crossing(self):
        key = "boards/de25nano/voodoo/fes_de25_voodoo.sv"
        self.assertEqual(signoff_bases.SOURCES[key],
                         hashlib.sha256((build.HERE / "fes_de25_voodoo.sv").read_bytes()).hexdigest())
        self.assertIn("fes_ia32_ring.sv", {Path(path).name for path in build.IA32})
        fifo = (build.HERE / "ia32/fes_ia32_fifo.sv").read_text()
        self.assertIn("localparam integer BITS = 10;", fifo)
        sdc = (build.HERE / "voodoo-clocks.sdc").read_text()
        for collection in ("launches", "captures", "heads"):
            self.assertIn("[get_collection_size $" + collection + "] != 11", sdc)

    def test_machine_record_and_optional_media_contract(self):
        tools = {name: "fixture" for name in producer.MACHINE.tool_set(build)}
        record = producer.create_build_record(common.ROOT, common.SOURCE_REPOSITORY, "a" * 40, tools,
                                              {"toolchain": "quartus", "fixture": True},
                                              build.board.capture(build), model="default")
        params = json.loads(record)["parameters"]
        self.assertEqual(params["render_memory"], "fpga-lpddr4-b")
        self.assertEqual(params["window_purpose"], "raw-video-sst1-dma-and-ia32")
        self.assertEqual(params["application_hz"], 125000000)
        self.assertEqual(params["guest_memory_offset"], 96 << 20)
        self.assertEqual(params["guest_memory_bytes"], 32 << 20)
        self.assertEqual(params["posting_fifo_words"], 1024)
        self.assertEqual(params["posting_ring_offset"], params["guest_memory_offset"] + params["guest_memory_bytes"])
        self.assertEqual(params["posting_ring_bytes"], 2 << 20)
        self.assertEqual(params["posting_ring_swaps"], 8)
        self.assertEqual(params["f2sdram_data_width"], 128)
        self.assertEqual(params["machine_clock_hz"], 62666667)
        self.assertEqual(params["machine_clock_hz"], build.FPGA_DDR_HZ)
        self.assertEqual(build.board.clocks(build)[:2], (62666667, build.PLL_IP))
        self.assertEqual(build.PLL_IP, build.BOARD+"voodoo/machine_pll.ip")
        self.assertEqual(audio_reference.machine_pll(params),
                         (build.PLL_IP.removeprefix("sources/misteross/"),
                          hashlib.sha256((build.HERE / "machine_pll.ip").read_bytes()).hexdigest()))
        self.assertEqual(params["pixel_clock_hz"], 74250000)
        payload = self.root / "core.rbf"
        payload.write_bytes(b"test only")
        manifest = tomllib.loads(producer.manifest(record, payload).decode())
        self.assertEqual(manifest["format"], 6)
        self.assertEqual(manifest["abi"], {"id": "fes.core", "major": 2, "minor": 0})
        self.assertEqual(manifest["target"]["programming_profile"], "de25-core-v2")
        slots = manifest["media"]["slots"]
        self.assertEqual(len(slots), 1)
        slot = slots[0]
        self.assertEqual((slot["transport"], slot["target_index"], slot["min_bytes"], slot["max_bytes"]),
                         ("rom-load", 0, 8, 65536))
        self.assertFalse(slot["required"] or slot["hot_swap"] or slot["writable"])
        apis = {i["id"]: i["required"] for i in manifest["interfaces"]}
        self.assertFalse(apis["fes.capture.de25-native"])
        self.assertTrue(apis["fes.memory.hps-ddr"] and apis["fes.fabric.de25-hps-window"])

    def test_missing_or_truncated_initialization_rejects_the_fit(self):
        read = "Info (25395): readmemh: reading from file 'replay_init.hex'\n"
        for message in ("", read + "Warning (113028): uninitialized addresses",
                        read + "Critical Warning (127004): truncated initial content"):
            (self.root / "syn.log").write_text(message)
            with self.assertRaisesRegex(ValueError, "ROM initialization"):
                fit.check_reports(self.root, fit.ROM_TOP)

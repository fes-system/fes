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
from boards.de25nano.voodoo import build, compare, fit, guest_clocks, run, signoff_bases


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

        def review(nodes, raster=(), constraints=sdc, waived="", card=()):
            paths = [prefix + node for node in nodes]
            paths.extend(prefix.removesuffix("guest|") + "replay|card|card|raster|" + node
                         for node in raster)
            paths.extend(prefix.removesuffix("guest|") + "replay|card|" + node for node in card)
            report = (f"; TMC-20602 - Endpoint tension ; Low ; {len(paths)} ;\n"
                      "Status: Failed\n; TMC-20602 - Endpoint tension ;\n"
                      "; Register Name ; Waived ;\n" +
                      "".join(f"; {path} ; {waived} ;\n" for path in paths))
            return machine_findings.review(report, constraints, signoff_bases.BASES)

        sync = "link|active_sync[1]"
        cpu = ["processor|fetch|insn.op[1]~DUPLICATE", "processor|gpr[4][20]~ENA_dff",
               "header[5][4]~BLOCK_INPUT_MUX_PASSTHROUGH_X55_Y33_N0_I0_dff",
               "processor|i7022~1_BLOCK_INPUT_MUX_PASSTHROUGH_X55_Y33_N0_I7_dff"]
        self.assertEqual(review([sync] + cpu)[0]["violations"], 5)
        placed = "_BLOCK_INPUT_MUX_PASSTHROUGH_X61_Y30_N0_I27_dff"
        self.assertEqual(review([sync], card=["mem_fault", "mem_fault~DUPLICATE"])[0]["violations"], 3)
        for card in (["mem_fault"] * 2, ["mem_fault~DUPLICATE_1"], ["card|mem_fault"]):
            with self.assertRaises(machine_findings.BuildError):
                review([sync], card=card)
        paired = ["processor|fetch|verifying", "processor|flags[0]", "processor|cache|bypass_type[4]",
                  "processor|fetch|slot_valid~RTM_BLOCK_INPUT_MUX_PASSTHROUGH_X57_Y42_N0_I49_dff",
                  "link|done~DUPLICATE_R6_X66_Y29_N0_I12_dff"]
        self.assertEqual(review([sync] + paired)[0]["violations"], 1 + len(paired))
        for node in ("processor|fetch|verifying~DUPLICATE", "processor|cache|bypass_type[8]",
                     paired[3].replace("I49_", "I48_"), paired[4].replace("done", "answer_sync[0]")):
            with self.assertRaises(machine_findings.BuildError):
                review([sync, node])
        for node in paired:
            with self.assertRaises(machine_findings.BuildError):
                review([sync, node, node])
        overlap = [node for group, _, nodes in signoff_bases.PAIRED_PLACEMENT
                   if group.startswith("overlap-") for node in nodes]
        self.assertEqual(len(overlap), 47)
        self.assertEqual(review([sync] + overlap)[0]["violations"], 48)
        for extra in (overlap[0], overlap[0].replace("I61_", "I62_"),
                      "processor|add_6~47hyper_reg", "processor|fetch|pair_taken~ENA_dff"):
            with self.assertRaises(machine_findings.BuildError):
                review([sync] + overlap + [extra])
        forwarded = [node for group, _, nodes in signoff_bases.PAIRED_PLACEMENT
                     if group.startswith("hit-forward-") for node in nodes]
        self.assertEqual(len(forwarded), 110)
        self.assertEqual(review([sync] + forwarded)[0]["violations"], 111)
        wire = "link|active_sync[1]~_wirecell_R6_X52_Y31_N0_I12_dff"
        self.assertIn(wire, forwarded)
        for extra in (wire, wire.replace("[1]", "[0]"), wire.replace("I12", "I13"),
                      "processor|flags[0]~RTM_111"):
            with self.assertRaises(machine_findings.BuildError):
                review([sync] + forwarded + [extra])
        status = [node for group, _, nodes in signoff_bases.PAIRED_PLACEMENT
                  if group.startswith("sync-") for node in nodes]
        self.assertEqual(len(status), 51)
        self.assertEqual(review([sync] + status)[0]["violations"], 52)
        for extra in (status[0], "processor|flags[0]~RTM_14"):
            with self.assertRaises(machine_findings.BuildError):
                review([sync] + status + [extra])
        operands = [node for group, _, nodes in signoff_bases.PAIRED_PLACEMENT
                    if group.startswith("operand-") for node in nodes]
        self.assertEqual(len(operands), 53)
        self.assertEqual(review([sync] + operands)[0]["violations"], 54)
        for extra in (operands[0], "processor|flags[0]~RTM_5_Duplicate_38"):
            with self.assertRaises(machine_findings.BuildError):
                review([sync] + operands + [extra])
        checked = ["header[13][0]~RTM_28_Duplicate_237", "header[14][0]~RTM_55",
                   "processor|fetch|insn.src_mem~RTM", "processor|fetch|insn.index[0]~_Duplicate_9",
                   "processor|fpu|i3431~xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X41_Y43_N0_I7_dff"]
        self.assertEqual(review([sync] + checked)[0]["violations"], 1 + len(checked))
        for node in ("header[13][0]~RTM_51", "header[14][1]~RTM_55",
                     "processor|fetch|insn.index[0]~_Duplicate_10", checked[-1].replace("I7_", "I8_")):
            with self.assertRaises(machine_findings.BuildError):
                review([sync, node])
        for node in checked:
            with self.assertRaises(machine_findings.BuildError):
                review([sync, node, node])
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
        placed_mask = "processor|reg_mask[31]~0_BLOCK_INPUT_MUX_PASSTHROUGH_X54_Y32_N0_I21_dff"
        alternate = "processor|i1570~BLOCK_INPUT_MUX_PASSTHROUGH_X54_Y32_N0_I16_dff"
        retimed = ["processor|fetch|valid~RTM", "processor|fetch|insn.op[2]~RTM"]
        retimed.extend("processor|fetch|insn.op[4]~RTM" + suffix
                       for suffix in ("_1", "_2", "_3", "_6", "DUPLICATE"))
        slow = ["processor|fpu|arithmetic|slow|" + node for node in ("out_valid", "busy~DUPLICATE")]
        self.assertEqual(review([sync, alternate, placed_mask] + retimed + slow,
                                ["state.IDLE"])[0]["violations"], 13)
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
        for node in (fitted[0].replace("[29]", "[32]"), fitted[1].replace("gpr[1]", "gpr[8]"),
                     fitted[5].replace("dst_mem", "src_mem"), fitted[6].replace("top[1]", "top[3]"),
                     fitted[7].replace("slot[2]", "slot[3]"), fitted[8].replace("valid[2]", "valid[1]"),
                     fitted[9].replace("I38", "I-1"), fitted[10].replace("Mux_0", "Mux_3")):
            with self.subTest(node=node), self.assertRaises(machine_findings.BuildError):
                review([sync, node])
        # The parallel probe placement reported one duplicate of raster
        # IDLE instead of the original and a mux on the final run stage.
        mux = "link|active_sync[1]~BLOCK_INPUT_MUX_PASSTHROUGH_X73_Y30_N0_I12_dff"
        probe = [
            "stage.START~" + placed[1:],
            "header[13][17]",
            "header[15][23]~" + placed[1:],
            "link|done",
            "processor|checked[31]~DUPLICATE_Duplicate_66",
            "processor|probed[31]~_Duplicate_10",
            "processor|state.WRITE~DUPLICATE",
            "processor|address[0]~211xsyn" + placed,
            "processor|Decoder_4~2" + placed,
            "processor|i1571~BLOCK_INPUT_MUX_PASSTHROUGH_X49_Y31_N0_I79_dff",
            "processor|reg_mask[31]~0_BLOCK_INPUT_MUX_PASSTHROUGH_X49_Y31_N0_I77_dff",
            "processor|fetch|insn.base[2]~DUPLICATE",
            "processor|fetch|select[3]~4" + placed,
            "processor|fetch|g_way[3].slots[0].tag_rtl_rtl_0|auto_generated|altera_syncram_impl1|"
             "address_reg_b[0]~" + placed[1:],
            "processor|cache|current[18]",
            "processor|cache|strobe[38]~DUPLICATEENA_dff",
            "processor|cache|bypass_way[1]",
            "processor|cache|reduce_nor_3~8xsyn" + placed,
            mux,
        ]
        self.assertEqual(review([sync] + probe,
                                ["state.IDLE~DUPLICATE"])[0]["violations"], 2 + len(probe))
        # Alternate bank and cache placement. The input muxes on the run
        # signal belong to the second stage, never to the first flop.
        muxes = [sync + "~BLOCK_INPUT_MUX_PASSTHROUGH_" + location + "_dff"
                 for location in ("X63_Y28_N0_I4", "X61_Y33_N0_I72")]
        tag = "fetch|g_way[2].slots[0].tag_rtl_rtl_0|auto_generated|altera_syncram_impl1|"
        alternate_probe = [
            "checking~_Duplicate_1",
            "checked_size[1]~DUPLICATE",
            "changed[5]~DUPLICATE" + placed,
            "expected_sp[10]~_Duplicate",
            "previewed~_Duplicate",
            "state.WRITE",
            "proposed[0]~65" + placed,
            "reduce_or_10~2xsyn" + placed,
            "reg_number[2]~4_BLOCK_INPUT_MUX_PASSTHROUGH_X52_Y32_N0_I47_dff",
            "fetch|insn.use_index~DUPLICATEENA_dff",
            "fetch|preview.base[0]~2" + placed,
            "fetch|select[2]~2" + placed,
            tag + "mux4|rtl~31" + placed,
            tag.replace("way[2]", "way[3]") + "address_reg_b[0]~DUPLICATE" + placed,
            "cache|current[10]~" + placed[1:],
            "cache|offset[1]~DUPLICATE",
            "cache|state.LOOK",
            "cache|state.IDLE~DUPLICATE" + placed,
            "cache|i1701770~5xsyn" + placed,
            "cache|shift_left_1~3" + placed,
        ]
        paths = [sync, "header[13][24]"] + muxes + ["processor|" + n for n in alternate_probe]
        self.assertEqual(review(paths)[0]["violations"], len(paths))
        redirect = ["valid~DUPLICATESCLR_dff", "redirect~" + placed[1:], "i3947607~1" + placed]
        paths = [sync] + ["processor|fetch|" + n for n in redirect]
        counts = {g["name"]: g["rows"] for g in review(paths)[0]["groups"]}
        self.assertEqual(counts["guest-fetch-redirect"], 3)
        for node in ("redirect", "valid~DUPLICATEACLR_dff", "i3947607~2" + placed,
                     "i3947608~1" + placed, "redirect~" + placed[1:] + "|other",
                     "redirect~C1_X60_Y39_N0_I71_dff", "preview_valid~DUPLICATESCLR_dff"):
            with self.subTest(node=node), self.assertRaises(machine_findings.BuildError):
                review([sync, "processor|fetch|" + node])
        lookup_mux = sync + "~BLOCK_INPUT_MUX_PASSTHROUGH_X78_Y31_N0_I28_dff"
        fourth = "processor|" + tag.replace("way[2]", "way[3]")
        lookup = [
            lookup_mux,
            "header[15][1]~DUPLICATE",
            "header[15][24]",
            "header[13][14]",
            "header[14][24]",
            "processor|checking~DUPLICATE",
            "processor|read_status~DUPLICATE",
            "processor|address[0]~135" + placed,
            "processor|proposed[0]~25xsyn" + placed,
            "processor|reg_number[2]~4_BLOCK_INPUT_MUX_PASSTHROUGH_X58_Y31_N0_I76_dff",
            "processor|reg_mask[31]~0_BLOCK_INPUT_MUX_PASSTHROUGH_X55_Y30_N0_I36_dff",
            "processor|fetch|insn.use_base",
            "processor|fetch|preview.repeat_string~1" + placed,
            fourth + "ram_block2a124~" + placed[1:],
            "processor|cache|current[19]~DUPLICATEENA_dff",
            "processor|cache|current[6]~" + placed[1:],
            "processor|cache|second~DUPLICATE" + placed,
            "processor|cache|strobe[16]~ENA_dff",
            "processor|cache|state.LOOK~DUPLICATE" + placed,
            "processor|cache|i1702480~2_R6_X84_Y31_N0_I15_dff",
            "processor|cache|reduce_nor_3~7" + placed,
            "processor|cache|add_2~76" + placed,
        ]
        self.assertEqual(review([sync] + lookup)[0]["violations"], 1 + len(lookup))
        for node in (lookup_mux.replace("[1]", "[0]"), lookup_mux.replace("I28", "X29"),
                     "header[15][0]~DUPLICATE_1", "header[15][25]", "processor|bar_done~DUPLICATE",
                     "processor|address[32]~136" + placed, "processor|proposed[1]~24xsyn" + placed,
                     fourth.replace("way[3]", "way[4]") + "ram_block2a125~" + placed[1:], "processor|fetch|preview.repeat_string[1]~2" + placed,
                     "processor|reg_number[2]~5_BLOCK_INPUT_MUX_PASSTHROUGH_X58_Y31_N0_I75_dff",
                     "processor|cache|current[20]~DUPLICATEENA_dff", "processor|cache|strobe[15]~ENA_dff",
                     "processor|cache|state.RETRY~DUPLICATE" + placed, "processor|cache|i1702480~" + placed,
                     "processor|cache|reduce_nor_2~9" + placed, "processor|cache|add_1~77" + placed):
            with self.subTest(node=node), self.assertRaises(machine_findings.BuildError):
                review([sync, node])
        for node in ("checking~_Duplicate_extra", "checked_size[2]~DUPLICATE", "state.WRITING",
                     "expected_sp[32]~_Duplicate", "changed[8]~DUPLICATE" + placed,
                     "fetch|preview.base[3]~2" + placed, tag + "mux5|rtl~32" + placed,
                     tag.replace("way[2]", "way[4]") + "mux4|rtl~31" + placed,
                     "cache|current[20]~" + placed[1:], "cache|i1701770~4xsyn_0" + placed,
                     "cache|state.REFILL~DUPLICATE" + placed, "cache|shift_left_2~4" + placed):
            with self.subTest(node=node), self.assertRaises(machine_findings.BuildError):
                review([sync, "processor|" + node])
        for node in (mux.replace("[1]", "[0]"), mux.replace("I12", "I"), "link|done~DUPLICATE_1",
                     muxes[0].replace("[1]", "[0]"), muxes[1].replace("I72", "I73|other"),
                     "header[15][25]~" + placed[1:], "processor|checked[32]", "processor|changed[8]",
                     "processor|cache|current[29]", "processor|cache|bypass_way[2]",
                     "processor|cache|strobe[31]~ENA_dff", "processor|cache|reduce_nor_2~0" + placed,
                     "processor|fetch|select[4]~4" + placed, "processor|fetch|insn.base[3]",
                     "processor|state.WRITE~DUPLICATEENA_dff", "processor|address[1]~211xsyn" + placed):
            with self.subTest(node=node), self.assertRaises(machine_findings.BuildError):
                review([sync, node])
        # Cache and address control replicas in the fourth placement
        # of the same CPU RTL. Clock enables may have been packed.
        memory = ["cache|current[19]~ENA_dff", "cache|second~DUPLICATE",
                  "checking~DUPLICATE_Duplicate_1", "checked_write~DUPLICATE",
                  "cache|strobe[16]~DUPLICATEENA_dff", "cache|strobe[33]",
                  "cache|i1702591~4" + placed, "fetch|insn.use_index~DUPLICATE",
                  "reduce_or_10~4_C4_X66_Y35_N0_I6_dff", "changed[5]~DUPLICATE",
                  "cache|offset[2]~DUPLICATE"]
        paths = [sync] + ["processor|" + n for n in memory]
        self.assertEqual(review(paths)[0]["violations"], len(paths))
        # Both the status request itself and a copy can be reported.
        request = "processor|read_status"
        byte24 = "processor|cache|strobe[24]~DUPLICATEENA_dff"
        counts = {g["name"]: g["rows"] for g in
                  review([sync, request, request + "~DUPLICATE", byte24])[0]["groups"]}
        for name in ("guest-bar-request", "guest-bar-status", "guest-cache-byte-24"):
            self.assertEqual(counts[name], 1)
        adder = "processor|add_6~16hyper_reg"
        counts = {g["name"]: g["rows"] for g in
                  review([sync, adder, "processor|add_6~16" + placed])[0]["groups"]}
        self.assertEqual(counts["guest-adder-copy"], 1)
        self.assertEqual(counts["guest-datapath"], 1)
        for node in ("processor|add_6~17hyper_reg", "processor|add_5~16hyper_reg",
                     "processor|cache|add_6~16hyper_reg", adder + "~DUPLICATE"):
            with self.subTest(node=node), self.assertRaises(machine_findings.BuildError):
                review([sync, node])
        device = "processor|device~0" + placed
        counts = {g["name"]: g["rows"] for g in
                  review([sync, device, "processor|checked_size[1]"])[0]["groups"]}
        self.assertEqual(counts["guest-device-select"], 1)
        self.assertEqual(counts["guest-access-check"], 1)
        for node in ("processor|device~1" + placed, "processor|bad_device~0" + placed,
                     "processor|cache|device~0" + placed, "processor|device~0_C1_X69_Y38_N0_I1_dff"):
            with self.subTest(node=node), self.assertRaises(machine_findings.BuildError):
                review([sync, node])
        service = ["state.SERVICE~" + placed[1:], "cache_start~2" + placed,
                   "cd|state.FLAGS~DUPLICATE" + placed, "cd|state.COMPLETE~DUPLICATE" + placed,
                   "cache|state.IDLE~" + placed[1:], "cache_start~2xsyn" + placed,
                   "fetch|preview.src_mem~0" + placed]
        arithmetic = ["fpu|left[76]", "fpu|right[79]~DUPLICATE", "fpu|left[56]~_Duplicate0",
                      "fpu|right[29]~_Duplicate0DUPLICATE_C4_X32_Y38_N0_I28_dff",
                      "fpu|right[57]~_Duplicate0_C4_X38_Y41_N0_I8_dff",
                      "fpu|names[7][2]", "fpu|names[0][0]", "fpu|normal|divider|busy", "cache|store"]
        timer = ["header[15][4]~_Duplicate", "header[15][16]~DUPLICATE_Duplicate_104",
                 "header[15][24]~_Duplicate_53"]
        counts = {g["name"]: g["rows"] for g in
                  review([sync] + timer + ["processor|" + n for n in service + arithmetic])[0]["groups"]}
        self.assertEqual(counts["guest-service-request"], 4)
        self.assertEqual(counts["guest-cache-admission"], 2)
        self.assertEqual(counts["guest-preview-source"], 1)
        self.assertEqual(counts["guest-x87-operands"], 5)
        self.assertEqual(counts["guest-stack-map"], 2)
        self.assertEqual(counts["guest-tick-address"], 3)
        for key, leaf in (("writeback", "cache|store"), ("divide-busy", "fpu|normal|divider|busy")):
            self.assertEqual(counts["guest-" + key], 1)
            with self.assertRaises(machine_findings.BuildError):
                review([sync] + ["processor|" + leaf] * 2)
        for node in ("state.SERVICE", "cd|state.FINISH~DUPLICATE" + placed, "cache_start~3" + placed,
                     "cache|state.IDLE", "cache_start~2xsyn", "fetch|preview.src_mem~1" + placed,
                     "cache|store~DUPLICATE_1", "link|store", "fpu|normal|divider|complete",
                     "fpu|left[80]", "fpu|left[56]~_Duplicate0_C4", "fpu|right[03]", "fpu|wrong[79]",
                     "fpu|left[10]~_Duplicate0", "fpu|left[64]~_Duplicate0", "fpu|right[63]",
                     "fpu|names[8][0]", "fpu|names[6][3]", "fpu|names[0][0]~DUPLICATE.comb"):
            with self.subTest(node=node), self.assertRaises(machine_findings.BuildError):
                review([sync, "processor|" + node])
        for node in ("header[15][25]~_Duplicate_53", "header[16][16]~DUPLICATE_Duplicate_104"):
            with self.subTest(node=node), self.assertRaises(machine_findings.BuildError):
                review([sync, node])
        compact = [
            "cache|state~9" + placed, "result[0]~16_C4_X48_Y36_N0_I2_dff",
            "loaded[9]~R6_X45_Y36_N0_I9_dff", "over_end~5" + placed, "reduce_or_11~2" + placed,
            "fetch|i3456037~1" + placed, "fetch|redirect~xsyn" + placed,
            tag + "mux4|rtl~9" + placed, "fetch|i467~" + placed[1:],
            "fetch|selected.op[0]~7xsyn_26" + placed, "fetch|Mux_52~0" + placed,
            "fetch|selected.data[8]~19" + placed, "fetch|insn.literal[7]~DUPLICATESCLR_dff",
            "fetch|insn.literal[4]", "fpu|top[2]~DUPLICATE" + placed, "fpu|top[0]~_Duplicate_3",
            "fpu|names[1][0]~_Duplicate_5", "fpu|names[2][2]~DUPLICATE",
            "fpu|names[0][0]~DUPLICATE" + placed, "fpu|left[0]~" + placed[1:],
            "fpu|left[10]", "fpu|right[10]~DUPLICATEENA_dff",
            "fpu|left[76]~R12_X33_Y32_N0_I2_dff", "fpu|left[52]~_Duplicate0" + placed,
            "fpu|right[47]~_Duplicate0DUPLICATE_R6_X29_Y38_N0_I1_dff",
            "fpu|Mux_2~0xsyn" + placed, "fpu|operation[0]", "fpu|precision_mode[0]",
            "fpu|round_mode[1]~DUPLICATE", "fpu|first[10]~105" + placed,
            "fpu|normal|i54~1" + placed, "fpu|i2420~" + placed[1:],
            "fpu|rounding|valid[2]~_Duplicate_9", "fpu|req_valid", "fpu|arithmetic|slow|busy",
        ]
        counts = {g["name"]: g["rows"] for g in
                  review([sync] + ["processor|" + n for n in compact])[0]["groups"]}
        self.assertEqual(counts["guest-bank-operand"], 1)
        self.assertEqual(counts["guest-bank-literal"], 2)
        for key in ("stack-map", "x87-low", "x87-operands", "x87-input", "x87-issue"):
            self.assertEqual(counts["guest-" + key], 3)
        for leaf in compact[-2:]:
            with self.assertRaises(machine_findings.BuildError):
                review([sync] + ["processor|" + leaf] * 2)
        for leaf in ("fetch|i3456038~1" + placed, "fetch|i468~" + placed[1:],
                     "fetch|selected.op[1]~3" + placed, "fetch|insn.literal[12]",
                     "fetch|insn.literal[7]~DUPLICATEACLR_dff",
                     "fpu|left[11]", "fpu|right[10]~_Duplicate0" + placed,
                     "fpu|operation[2]", "fpu|round_mode[2]~ENA_dff",
                     "fpu|normal|i55~2" + placed, "fpu|top[3]~DUPLICATE" + placed,
                     "fpu|top[2]~_" + placed[1:], "fpu|rounding|valid[1]~_Duplicate_8"):
            with self.subTest(leaf=leaf), self.assertRaises(machine_findings.BuildError):
                review([sync, "processor|" + leaf])
        retimed = [
            "checked[15]~RTM_Duplicate", "checked[10]~RTM_19DUPLICATE",
            "checked[1]~RTM_7_Duplicate_88", "checking~RTM", "add_5~1hyper_reg",
            "over_end~1" + placed, "gpr[1][27]~RTM_232" + placed,
            "i1636~" + placed[1:], "result[0]~10" + placed,
            "fpu|left[0]", "fpu|right[6]", "fpu|right[3]~RTM", "fpu|left[67]~RTMENA_dff",
            "fpu|right[35]~_Duplicate0RTM", "fpu|control[10]~DUPLICATE" + placed,
            "fpu|round_mode[1]~ENA_dff", "fpu|top[2]", "fpu|top[1]~RTM_3",
            "fpu|top[1]~RTMUX" + placed, "fpu|names[1][1]~RTMUX" + placed,
            "fpu|names[3][0]~DUPLICATE", "fpu|i3431~2xsyn" + placed,
            "fpu|first[64]~10xsyn" + placed, "fpu|source[0]~206" + placed,
            "fpu|i2500~69" + placed, "fpu|i2582~78" + placed,
        ]
        paths = [sync, "header[13][19]~RTMUX" + placed, "header[15][24]~RTM"]
        counts = {g["name"]: g["rows"] for g in
                  review(paths + ["processor|" + n for n in retimed])[0]["groups"]}
        self.assertEqual(sum(counts.values()), len(paths) + len(retimed))
        self.assertEqual(counts["guest-retimed-access"], 4)
        self.assertEqual(counts["guest-retimed-limits"], 2)
        self.assertEqual(counts["guest-x87-selection"], 4)
        self.assertEqual(counts["guest-x87-retimed"], 3)
        with self.assertRaises(machine_findings.BuildError):
            review(paths + ["processor|add_5~1hyper_reg"] * 2)
        for node in ("header[15][25]~RTM", "header[13][18]~RTMUX" + placed,
                     "fifo|checked[1]~RTM", "link|checking~RTM"):
            with self.subTest(node=node), self.assertRaises(machine_findings.BuildError):
                review([sync, node])
        for node in ("checked[32]~RTM", "checking~RTMENA_dff", "gpr[8][27]~RTM",
                     "i1637~" + placed[1:], "add_5~2hyper_reg", "fpu|left[0]~RTM_ACLR_dff",
                     "fpu|left[10]~_Duplicate0RTM", "fpu|right[64]~_Duplicate0RTM",
                     "fpu|control[12]~" + placed[1:], "fpu|top[3]", "fpu|names[8][0]~DUPLICATE",
                     "fpu|i2500~79" + placed, "fpu|source[1]~206" + placed):
            with self.subTest(node=node), self.assertRaises(machine_findings.BuildError):
                review([sync, "processor|" + node])
        # 0d45d4e3e replicated the x87 scoreboard, tick word comparisons,
        # bypass and immediate. Keep the low mantissa and _Duplicate0
        # paths distinct. Only placed copies of the busy muxes qualify.
        scoreboard = [
            "cache|bypass~RTM_4", "result[0]~16" + placed,
            "LessThan_1~1" + placed, "bad_memory~11" + placed, "bad_memory~17" + placed,
            "read_status~DUPLICATE" + placed, "changed[0]~SCLR_dff",
            "reg_number[2]~3" + placed, "reduce_or_11~4" + placed,
            "reduce_nor_24~" + placed[1:], "Mux_379~0" + placed,
            "fetch|insn.literal[5]~_Duplicate_14", "fetch|insn.literal[4]~RTM_4_Duplicate",
            "fetch|insn.literal[6]~RTMUX_R6_X43_Y46_N0_I3_dff", "fetch|insn.op[2]~RTM_1DUPLICATE",
            "fpu|top[0]~RTM_2_Duplicate_33", "fpu|top[2]~RTMUX" + placed,
            "fpu|names[5][0]~RTMDUPLICATE_Duplicate", "fpu|left[70]~RTM" + placed,
            "fpu|right[10]~" + placed[1:], "fpu|right[35]~_Duplicate0RTM" + placed,
            "fpu|pending[7]", "fpu|pending[4]~DUPLICATE_Duplicate_14", "fpu|comparing~_Duplicate",
            "fpu|reduce_or_52~0" + placed, "fpu|normal|i4~2" + placed, "fpu|reduce_or_12~3" + placed,
            "fpu|normal|divider|busy~" + placed[1:], "fpu|arithmetic|slow_reserved~DUPLICATE",
            "fpu|arithmetic|slow|busy~R6_X25_Y45_N0_I8_dff",
            "fpu|arithmetic|slow|out_valid~DUPLICATE_R6_X25_Y45_N0_I16_dff",
        ]
        paths = [sync, "header[15][6]~RTM", "header[15][16]~RTM_Duplicate"]
        counts = {g["name"]: g["rows"] for g in
                  review(paths + ["processor|" + n for n in scoreboard])[0]["groups"]}
        self.assertEqual(sum(counts.values()), len(paths) + len(scoreboard))
        self.assertEqual(counts["guest-protection"], 3)
        self.assertEqual(counts["guest-timer-check"], 2)
        self.assertEqual(counts["guest-x87-dependencies"], 4)
        self.assertEqual(counts["guest-x87-reservation"], 4)
        # b78843490 retimed two pending bits on the 8 ns clock. No other
        # slot or second copy of either control was reviewed.
        pending = ["processor|fpu|pending[0]~RTM", "processor|fpu|pending[4]~RTM"]
        self.assertEqual(review([sync] + pending)[0]["violations"], 3)
        for node in pending:
            with self.subTest(node=node), self.assertRaises(machine_findings.BuildError):
                review([sync] + pending + [node])
        for node in ("cache|bypass_way[2]~RTM", "bad_memory~13" + placed, "LessThan_2~1" + placed,
                     "Mux_379~1" + placed, "reduce_nor_25~" + placed[1:], "changed[8]~SCLR_dff",
                     "fetch|insn.literal[12]~RTM_2", "fetch|insn.op[6]~RTM_1DUPLICATE",
                     "fpu|pending[8]~_Duplicate", "fpu|pending[1]~RTM", "fpu|pending[5]~RTM",
                     "fpu|pending[0]~RTM_1", "fpu|names[7][3]~RTM_Duplicate",
                     "fpu|arithmetic|slow|out_valid~DUPLICATE_1", "fpu|normal|divider|busy~DUPLICATE_1",
                     "fpu|left[63]~RTM" + placed, "fpu|normal|i4~4" + placed):
            with self.subTest(node=node), self.assertRaises(machine_findings.BuildError):
                review([sync, "processor|" + node])
        retired = ["gpr[1][%d]~RTM" % bit for bit in range(16, 29)]
        retired += ["gpr[1][26]~RTMENA_dff", "gpr[1][22]~RTMDUPLICATE",
                    "gpr[1][25]~RTM_84DUPLICATE" + placed, "fetch|selected.data[9]~20" + placed,
                    "fpu|top[1]~RTMDUPLICATE_Duplicate", "fpu|rounding|valid[2]~DUPLICATE_Duplicate_10",
                    "fpu|right[34]~_Duplicate0RTMDUPLICATE", "fpu|normal|i54~0" + placed,
                    "fpu|normal|i5~0" + placed, "fpu|reduce_or_13~1" + placed,
                    "fpu|operation[0]~DUPLICATE", "fpu|operation[1]~DUPLICATE",
                    "reduce_or_11~3" + placed, "reduce_or_11~13xsyn_R6_X66_Y36_N0_I6_dff",
                    "reduce_or_11~10_R6_X61_Y36_N0_I5_dff", "reduce_or_11~12_R4_X61_Y36_N0_I15_dff"]
        once = ["cache|store~DUPLICATE", "fpu|normal|divider|busy~DUPLICATE"]
        counts = {g["name"]: g["rows"] for g in
                  review([sync] + ["processor|" + n for n in retired + once])[0]["groups"]}
        self.assertEqual(counts["guest-retimed-gpr"], 16)
        self.assertEqual(counts["guest-memory-limit"], 4)
        self.assertEqual(counts["guest-writeback-copy"], 1)
        self.assertEqual(counts["guest-divide-busy-copy"], 1)
        for node in once:
            with self.subTest(node=node), self.assertRaises(machine_findings.BuildError):
                review([sync] + ["processor|" + node] * 2)
        for node in ("gpr[1][01]~RTM", "gpr[1][32]~RTM", "gpr[3][16]~RTM_X", "fetch|selected.data[24]~20" + placed,
                     "fpu|operation[2]~DUPLICATE", "fpu|rounding|valid[1]~DUPLICATE_Duplicate_10",
                     "fpu|right[10]~_Duplicate0RTMDUPLICATE", "fpu|i54~2" + placed,
                     "reduce_or_11~13xsyn_R4_X66_Y36_N0_I6", "reduce_or_11~14" + placed):
            with self.subTest(node=node), self.assertRaises(machine_findings.BuildError):
                review([sync, "processor|" + node])
        lookup = ["checked_write~_Duplicate", "checking~RTM_Duplicate",
                  "fetch|reload~" + placed[1:], "fetch|i3456037~0" + placed, "fetch|pop~0xsyn" + placed,
                  "fetch|pop~0" + placed, "fetch|selected.index[0]~2" + placed,
                  "fpu|operation[1]~DUPLICATE" + placed,
                  "fetch|hit~1" + placed, "fetch|valid~SCLR_dff", "fetch|selected.op[0]~2xsyn" + placed,
                  "gpr[1][6]~RTM_428ENA_dff", "reduce_or_11~10" + placed, "reduce_or_11~12xsyn_15" + placed,
                  "loaded[0]", "loaded[1]~DUPLICATE" + placed, "fpu|Mux_2~2xsyn" + placed,
                  "fpu|Mux_8~8xsyn_C4_X39_Y34_N0_I23_dff", "fpu|normal|i4~3" + placed,
                  "fpu|normal|i23~0" + placed, "fpu|left[8]~C4_X33_Y41_N0_I37_dff",
                  "fpu|round_mode[1]~" + placed[1:], "fpu|arithmetic|slow_reserved",
                  "fpu|used[1]~DUPLICATE_R6_X38_Y32_N0_I16_dff", "fpu|used[7]~" + placed[1:],
                  "fpu|invalid~5" + placed, "fpu|i2271~1" + placed]
        counts = {g["name"]: g["rows"] for g in
                  review([sync] + ["processor|" + n for n in lookup])[0]["groups"]}
        self.assertEqual(counts["guest-stack-occupied"], 4)
        self.assertEqual(counts["guest-bank-lookup"], 5)
        self.assertEqual(counts["guest-bank-match"], 1)
        self.assertEqual(counts["guest-x87-issue"], 2)
        self.assertEqual(counts["guest-return-data"], 2)
        self.assertEqual(counts["guest-stack-mux"], 2)
        for node in ("loaded[32]", "fetch|i3456037~2" + placed, "fetch|hit~1", "fetch|hit~2" + placed,
                     "fetch|pop~0", "fetch|pop~1" + placed, "fetch|selected.index[0]~6" + placed,
                     "fpu|operation[1]~DUPLICATE_BLOCK_INPUT_MUX_PASSTHROUGH_X40_Y43_N0_I38_comb",
                     "fpu|operation[2]~DUPLICATE" + placed, "fpu|normal|operation[1]~DUPLICATE" + placed,
                     "gpr[2][6]~RTM_428ENA_comb", "fpu|used[8]~" + placed[1:], "fpu|invalid~6" + placed,
                     "fpu|normal|i24~1" + placed, "fpu|arithmetic|slow_reserved~_Duplicate",
                     "fpu|round_mode[2]~" + placed[1:], "fpu|i2272~1" + placed, "fpu|normal|used[0]"):
            with self.subTest(node=node), self.assertRaises(machine_findings.BuildError):
                review([sync, "processor|" + node])
        # 666e25c93 retimed the same width, opcode, TOP and cache
        # preview registers. The narrow mux belongs to the normal lane.
        narrow = ["checked_size[1]~RTM_3", "fetch|insn.op[3]~RTMDUPLICATE",
                  "fetch|insn.op[0]~RTM", "cache|previewed~RTM_1", "fpu|top[1]~RTM_2DUPLICATE",
                  "fetch|selected.data[7]~4" + placed, "fetch|selected.data[8]~6" + placed,
                  "fpu|normal|narrow~0" + placed, "fpu|normal|i4~5xsyn" + placed,
                  "fpu|normal|i5~4xsyn_8" + placed, "fpu|reduce_or_12~5xsyn" + placed,
                  "fpu|normal|i54~0_R6_X34_Y43_N0_I16_dff", "fpu|rounding|valid[2]~DUPLICATE"]
        counts = {g["name"]: g["rows"] for g in
                  review([sync] + ["processor|" + n for n in narrow])[0]["groups"]}
        self.assertEqual(sum(counts.values()), len(narrow) + 1)
        self.assertEqual(counts["guest-x87-eligibility"], 4)
        self.assertEqual(counts["guest-retimed-dispatch"], 2)
        self.assertEqual(counts["guest-bank-operand"], 2)
        for node in ("checked_size[2]~RTM", "fetch|insn.op[6]~RTM", "fpu|top[3]~RTM_2DUPLICATE",
                     "fetch|selected.data[24]~4" + placed, "cache|previewed~RTMUX",
                     "fpu|normal|narrow~2" + placed, "fpu|narrow~0" + placed,
                     "fpu|normal|i5~4xsyn_8", "fpu|rounding|valid[1]~DUPLICATE"):
            with self.subTest(node=node), self.assertRaises(machine_findings.BuildError):
                review([sync, "processor|" + node])
        # b7c537f66 put all 25 upper text limit bits on fitted muxes
        # and reported a second, unplaced copy of slow out_valid.
        upper = [f"header[14][{bit}]~RTMUX" + placed for bit in range(25)]
        upper += ["header[15][23]~RTMUX" + placed, "header[15][17]~RTMUX" + placed]
        result_copy = "processor|fpu|arithmetic|slow|out_valid~DUPLICATE"
        selected = [
            "cache_start~2xsyn_4" + placed, "add_6~111hyper_reg",
            "fpu|i3474~3xsyn" + placed, "fpu|top[2]~RTM_4DUPLICATE",
            "fpu|left[3]~RTM", "fpu|right[7]~RTM", "fpu|left[15]~_Duplicate0RTMENA_dff",
            "fpu|right[3]~RTM_C4_X25_Y37_N0_I12_dff", "fpu|left[70]~RTM_C4_X30_Y33_N0_I20_dff",
            "fpu|i2500~22_R4_X34_Y42_N0_I19_dff", "fpu|i2582~65xsyn" + placed,
            "fetch|selected.index[0]~0" + placed, "fetch|i458~1" + placed,
            "fetch|selected.data[11]~1" + placed, "fetch|insn.literal[7]~SCLR_dff",
        ]
        paths = [sync, result_copy] + upper + ["processor|" + n for n in selected]
        counts = {g["name"]: g["rows"] for g in review(paths)[0]["groups"]}
        self.assertEqual(sum(counts.values()), len(paths))
        self.assertEqual(counts["guest-retimed-limits"], 27)
        self.assertEqual(counts["guest-bank-match"], 2)
        self.assertEqual(counts["guest-x87-retimed"], 5)
        with self.assertRaises(machine_findings.BuildError):
            review(paths + [result_copy])
        for node in ("header[14][25]~RTMUX" + placed, "header[16][17]~RTMUX" + placed,
                     "header[14][20]~RTMUX", "link|cache_start~2xsyn_4" + placed):
            with self.subTest(node=node), self.assertRaises(machine_findings.BuildError):
                review([sync, node])
        for node in ("fetch|selected.index[3]~0" + placed, "fetch|i458~1", "add_6~112hyper_reg",
                     "fetch|insn.literal[12]~SCLR_dff", "fetch|selected.data[24]~21" + placed,
                     "fpu|i2582~79xsyn" + placed, "fpu|i2501~22_R4_X34_Y42_N0_I19_dff",
                     "fpu|left[10]~_Duplicate0RTMENA_dff", "fpu|left[80]~RTM_C4_X30_Y33_N0_I20_dff"):
            with self.subTest(node=node), self.assertRaises(machine_findings.BuildError):
                review([sync, "processor|" + node])
        # 36a47996d reports separate enable and clear replicas on two
        # retimed literals and two L1 probe muxes at (66, 28).
        local = ["fetch|insn.op[3]~RTM", "fpu|invalid~5_C4_X43_Y37_N0_I6_dff",
                 "fpu|names[4][1]~DUPLICATE", "fpu|names[7][0]~DUPLICATE", "fpu|names[0][0]~DUPLICATE",
                 "fpu|reduce_or_13~5xsyn_8" + placed, "fpu|reduce_or_12~1" + placed,
                 "cache|i1702318~" + placed[1:], "cache|i1702324~" + placed[1:]]
        local += [f"fetch|insn.literal[{bit}]~RTM{suffix}{port}_dff"
                  for bit, suffix in ((8, "_1"), (9, "DUPLICATE")) for port in ("ENA", "SCLR")]
        counts = {g["name"]: g["rows"] for g in
                  review([sync] + ["processor|" + n for n in local])[0]["groups"]}
        self.assertEqual(sum(counts.values()), len(local) + 1)
        self.assertEqual(counts["guest-retimed-literal"], 4)
        self.assertEqual(counts["guest-cache-probe"], 2)
        self.assertEqual(counts["guest-stack-map"], 3)
        for node in ("fetch|insn.literal[12]~RTMENA_dff", "fetch|insn.literal[8]~RTMACLR_dff",
                     "fpu|names[4][3]~DUPLICATE", "fpu|names[8][0]~DUPLICATE",
                     "fpu|reduce_or_13~5xsyn_8", "fpu|invalid~6_C4_X43_Y37_N0_I6_dff",
                     "cache|i1702319~" + placed[1:], "fetch|i1702318~" + placed[1:]):
            with self.subTest(node=node), self.assertRaises(machine_findings.BuildError):
                review([sync, "processor|" + node])
        probes = ["preview_stack~0" + placed, "fetch|preview_address[0]~41" + placed,
                  "predicted_sp[29]~20" + placed, "changed[5]~DUPLICATESCLR_dff",
                  "i5701~" + placed[1:], "retire~0xsyn" + placed, "cache|strobe[20]~ENA_dff"]
        counts = {g["name"]: g["rows"] for g in
                  review([sync] + ["processor|" + n for n in probes])[0]["groups"]}
        self.assertEqual(counts["guest-probe-input"], 3)
        self.assertEqual(counts["guest-probe-retire"], 3)
        self.assertEqual(counts["guest-cache-store"], 1)
        for node in ("preview_stack~0_C1_X72_Y35_N0_I64_dff", "fetch|preview_address[32]~41" + placed,
                     "predicted_sp[32]~20" + placed, "changed[8]~DUPLICATESCLR_dff",
                     "i5702~" + placed[1:], "fetch|retire~0xsyn" + placed, "cache|strobe[21]~ENA_dff"):
            with self.subTest(node=node), self.assertRaises(machine_findings.BuildError):
                review([sync, "processor|" + node])
        # eee753b33. The fitted register clock for all ten is 125 MHz.
        memory = ["fetch|insn.dst_mem~_Duplicate_19", "fetch|insn.dst_mem~_Duplicate_5",
                  "fetch|insn.src_mem~_Duplicate_7", "fetch|insn.src_mem~DUPLICATE_Duplicate",
                  "fetch|insn.src_mem~DUPLICATE_Duplicate_14", "fetch|preview_address[0]~47xsyn" + placed,
                  "fetch|preview_address[0]~49xsyn" + placed, "fpu|control[11]~RTM",
                  "fpu|normal|i54~1_R6_X31_Y43_N0_I4_dff", "fpu|req_valid~DUPLICATE"]
        rows = [sync] + ["processor|" + node for node in memory]
        counts = {g["name"]: g["rows"] for g in review(rows)[0]["groups"]}
        self.assertEqual(counts["guest-memory-dispatch"], 5)
        self.assertEqual(counts["guest-probe-address"], 2)
        self.assertEqual(sum(counts.values()), len(rows))
        for node in ("fetch|insn.width~_Duplicate_5", "fetch|insn.dst_mem~DUPLICATE_Duplicate_14",
                     "fetch|preview_address[1]~47xsyn" + placed, "fpu|control[12]~RTM",
                     "fpu|normal|i54~2_R6_X31_Y43_N0_I4_comb", "fpu|req_valid~ENA_dff"):
            with self.subTest(node=node), self.assertRaises(machine_findings.BuildError):
                review([sync, "processor|" + node])
        with self.assertRaises(machine_findings.BuildError):
            review(rows + [rows[-1]])
        # 9243c8b6f. These six registers are in the 125 MHz domain.
        bank = tag.replace("way[2]", "way[3]") + "mux4|rtl~"
        indexed = [bank + n + placed for n in ("24", "25", "27")] + [
            "fpu|left[36]~_Duplicate0RTM_R6_X31_Y40_N0_I7_dff",
            "fetch|preview_address[0]~45xsyn_C4_X61_Y34_N0_I5_dff",
            "fpu|i2271~1xsyn_C4_X44_Y35_N0_I8_dff"]
        rows = [sync] + ["processor|" + node for node in indexed]
        counts = {g["name"]: g["rows"] for g in review(rows)[0]["groups"]}
        self.assertEqual(counts["guest-bank-tag"], 3)
        self.assertEqual(sum(counts.values()), len(rows))
        for node in (bank + "32", indexed[3].replace("[36]", "[80]"),
                     indexed[4].replace("[0]", "[1]"), indexed[5].replace("~1", "~2")):
            with self.subTest(node=node), self.assertRaises(machine_findings.BuildError):
                review([sync, "processor|" + node])
        # d0ce6f60d. Fitted 125 MHz copies of the address and dispatch registers.
        address = ["cache|current[19]~RTM_4DUPLICATE", "cache|current[0]~RTM_4" + placed,
                   "cache|strobe[2]~RTM_7ENA_dff", "cache|reduce_nor_3~7xsyn_11" + placed,
                   "over_end~3" + placed, "add_5~46hyper_reg", "fetch|insn.op[3]~RTM_3DUPLICATE",
                   "fetch|insn.op[5]~RTM_4" + placed, "fpu|source[0]~47" + placed,
                   "fpu|first[77]~30xsyn" + placed, "fetch|selected.index[0]~3" + placed,
                   "fetch|selected.index[0]~5" + placed, "fetch|insn.index[0]~DUPLICATE",
                   "fetch|insn.disp[12]", "fetch|selected.data[10]~21" + placed,
                   "fetch|pc[31]~0_C8_X47_Y36_N0_I3_dff"]
        rows = [sync] + ["processor|" + node for node in address]
        counts = {g["name"]: g["rows"] for g in review(rows)[0]["groups"]}
        self.assertEqual(counts["guest-cache-line-retiming"], 3)
        self.assertEqual(counts["guest-address-fields"], 2)
        self.assertEqual(counts["guest-retimed-dispatch"], 2)
        self.assertEqual(sum(counts.values()), len(rows))
        for node in ("cache|current[20]~RTM_4DUPLICATE", "cache|strobe[40]~RTM_7ENA_dff",
                     "cache|reduce_nor_3~9xsyn_11" + placed, "fetch|insn.disp[32]",
                     "fetch|insn.index[3]", "add_5~47hyper_reg", "fpu|first[79]~30xsyn" + placed,
                     "fetch|pc[31]~0_C8_X47_Y36_N0_I3_comb"):
            with self.subTest(node=node), self.assertRaises(machine_findings.BuildError):
                review([sync, "processor|" + node])
        # 639e15a27. Match the packed operand, not just its low literal.
        # The renamed muxes must still belong to the same processor fields.
        paired = ["proposed[0]~17xsyn_75" + placed, "fetch|preview.src_mem~0xsyn_2" + placed,
                  "fetch|i3456297~1" + placed, "i6569~174xsyn_C4_X47_Y36_N0_I10_dffIRTM",
                  "fpu|source[0]~38" + placed, "fpu|first[74]~24xsyn" + placed,
                  "fpu|reduce_or_15~0" + placed, "fpu|right[9]~RTM_3", "fpu|left[3]~RTM_1DUPLICATE",
                  "fetch|Mux_31~18" + placed, "fetch|address[0]~5" + placed, "fetch|hit~1xsyn" + placed,
                  "fetch|insn.disp[25]~RTMSCLR_dff", "fetch|insn.disp[2]~RTM_1ENA_dff",
                  "fetch|insn.disp[17]~RTMRTMUXMERGE" + placed, "fetch|insn.base[0]~RTMUX" + placed,
                  "changed[4]~RTMUXMERGE" + placed, "changed[7]~RTMUX" + placed, "stable_index~5" + placed,
                  "gpr[4][13]~RTMUX" + placed, bank + "40" + placed, "fetch|selected.format[1]~3xsyn" + placed]
        paired += [f"fetch|selected.data[{n}]~{n * 2}" + placed for n in range(24)]
        paired += [f"gpr[{n}][7]~RTM" for n in range(8)]
        rows = [sync] + ["processor|" + node for node in paired]
        counts = {g["name"]: g["rows"] for g in review(rows)[0]["groups"]}
        self.assertEqual(counts["guest-bank-operand"], 25)
        self.assertEqual(counts["guest-retimed-gpr"], 9)
        self.assertEqual(counts["guest-probe-dependencies"], 3)
        self.assertEqual(counts["guest-address-fields"], 4)
        self.assertEqual(sum(counts.values()), len(rows))
        for node in ("fetch|selected.format[2]~1xsyn" + placed, "fetch|insn.disp[32]~RTMENA_dff",
                     "fetch|insn.base[3]~RTMUX" + placed, "changed[8]~RTMUX" + placed, "changed[6]~RTMUX",
                     "fetch|Mux_31~18", "fetch|address[0]~5" + placed + "IRTM", "stable_index~5",
                     "gpr[4][32]~RTMUX" + placed, "gpr[8][0]~RTM", "fetch|hit~1xsyn_2" + placed,
                     "fpu|right[11]~RTM_3", "fpu|first[79]~24xsyn" + placed):
            with self.subTest(node=node), self.assertRaises(machine_findings.BuildError):
                review([sync, "processor|" + node])
        # 14d3709c7 fitted the CPU-clocked acknowledgement and clear copies.
        cells = ["state.SERVICE~DUPLICATE" + placed, "cd|state.FLAGS~" + placed[1:],
                 "result[0]~13" + placed, "reg_mask[15]~1" + placed, "reduce_nor_17~0xsyn" + placed,
                 "fpu|right[35]~_Duplicate0RTMDUPLICATEENA_dff", "fpu|normal|i54~0_C4_X39_Y40_N0_I17_dff",
                 "fpu|normal|i23~1_C4_X37_Y40_N0_I35_dff", "cache|i1702320~" + placed[1:],
                 "fetch|preview_address[0]~49_C4_X63_Y30_N0_I27_dff", "fetch|insn.disp[0]~DUPLICATESCLR_dff",
                 "fetch|insn.disp[31]~SCLR_dff", "fpu|top[1]~RTM_8DUPLICATE" + placed, "cache|offset[4]~RTM"]
        rows = [sync, "link|done", "link|done~DUPLICATE"] + ["processor|" + node for node in cells]
        counts = {g["name"]: g["rows"] for g in review(rows)[0]["groups"]}
        self.assertEqual(counts["guest-address-fields"], 2)
        self.assertEqual(counts["guest-service-request"], 2)
        self.assertEqual(counts["guest-acknowledged-copy"], 1)
        self.assertEqual(sum(counts.values()), len(rows))
        for node in ("link|answer_sync[1]~DUPLICATE", "processor|cd|state.WAIT~" + placed[1:],
                     "processor|reg_mask[14]~1" + placed, "processor|fetch|insn.disp[32]~SCLR_dff",
                     "processor|fpu|right[64]~_Duplicate0RTMDUPLICATEENA_dff", "processor|cache|offset[5]~RTM"):
            with self.subTest(node=node), self.assertRaises(machine_findings.BuildError):
                review([sync, node])
        # Two separate TimeQuest queries of c6a75685b found these at 125 MHz.
        cells = ["fpu|operation[1]~R6_X39_Y40_N0_I3_dff", "fpu|operation[0]~" + placed[1:],
                 "fpu|normal|i54~2" + placed, "fpu|normal|i54~2_R4_X32_Y41_N0_I12_dff",
                 "fpu|Mux_8~1xsyn" + placed, "fpu|Mux_8~5xsyn" + placed,
                 "fpu|control[11]~C4_X44_Y36_N0_I2_dff", "fpu|control[10]~C4_X44_Y32_N0_I6_dff",
                 "loaded[15]~DUPLICATE_Duplicate_168", "cache|i1703151~xsyn_C4_X69_Y27_N0_I33_dff"]
        rows = [sync] + ["processor|" + node for node in cells]
        counts = {g["name"]: g["rows"] for g in review(rows)[0]["groups"]}
        for group in ("x87-issue", "x87-input", "stack-mux", "x87-control"):
            self.assertEqual(counts["guest-" + group], 2)
        self.assertEqual(sum(counts.values()), len(rows))
        for node in ("fpu|operation[2]~R6_X39_Y40_N0_I3_dff", "fpu|Mux_9~5xsyn" + placed,
                     "fpu|control[7]~C4_X44_Y32_N0_I6_dff", "loaded[32]~DUPLICATE_Duplicate_168",
                     "cache|i1703151~xsyn_C4_X69_Y27_N0_I33_comb"):
            with self.subTest(node=node), self.assertRaises(machine_findings.BuildError):
                review([sync, "processor|" + node])
        # 120040eed used different placement primitives for Mux_2~6,
        # TOP on bit 2 and a numbered retiming of the right operand.
        copies = ["fpu|Mux_2~6" + placed, "fpu|Mux_2~6_C4_X43_Y39_N0_I15_dff",
                  "fpu|right[40]~_Duplicate0RTM_1", "fpu|normal|i23~1" + placed,
                  "fpu|operation[1]~RTM", "fpu|reduce_or_52~0_C4_X44_Y38_N0_I9_dff"]
        copies += [f"fpu|top[{bit}]~RTM_6DUPLICATE_Duplicate" for bit in range(3)]
        counts = {g["name"]: g["rows"] for g in review([sync] + ["processor|" + x for x in copies])[0]["groups"]}
        self.assertEqual(counts["guest-stack-selection"], 3)
        self.assertEqual(counts["guest-stack-mux"], 2)
        self.assertEqual(sum(counts.values()), len(copies) + 1)
        for node in ("fpu|Mux_2~6", "fpu|Mux_2~6_C4_X43_Y39_N0_I15_comb",
                     "fpu|right[40]~_Duplicate0RTM_x", "fpu|operation[2]~RTM",
                     "fpu|normal|reduce_or_52~0_C4_X44_Y38_N0_I9_dff", "fpu|control[12]~RTM_1",
                     "fpu|names[8][0]~RTM", "fpu|pending[8]~RTM", "fpu|used[8]~RTM"):
            with self.subTest(node=node), self.assertRaises(machine_findings.BuildError):
                review([sync, "processor|" + node])
        mux_path = "processor|i6569~96xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X49_Y33_N0_I60_dffIRTM"
        paths = [mux_path + "_" + str(replica) for replica in range(321, 327)]
        counts = {g["name"]: g["rows"] for g in
                  review([sync, "processor|probed[13]~RTM"] + paths)[0]["groups"]}
        self.assertEqual(counts["guest-datapath"], 6)
        self.assertEqual(counts["guest-operand-probe"], 1)
        for node in (mux_path + "_", mux_path + "_3x", mux_path.replace("_dff", "_comb") + "_321",
                     "processor|probed[32]~RTM", "processor|probed[13]~RTM|other", "probed[13]~RTM"):
            with self.subTest(node=node), self.assertRaises(machine_findings.BuildError):
                review([sync, node])
        # fd0024098 includes low significand inputs to the same x87 mux.
        magnitude = [f"processor|fpu|i{mux}~{bit}" + ("xsyn" if bit % 2 else "") + placed
                     for mux in (2500, 2582) for bit in range(79)]
        counts = {g["name"]: g["rows"] for g in review([sync] + magnitude)[0]["groups"]}
        self.assertEqual(counts["guest-x87-selection"], 158)
        for node in ("fpu|i2500~79" + placed, "fpu|i2582~00" + placed, "fpu|first[79]~2xsyn" + placed,
                     "fpu|normal|i2500~2" + placed, "fpu|source[1]~10_C4_X42_Y42_N0_I1_dff"):
            with self.subTest(node=node), self.assertRaises(machine_findings.BuildError):
                review([sync, "processor|" + node])
        stack = ["processor|fpu|" + mux + placed for mux in
                 ("i3462~2xsyn", "i3468~0", "i3471~xsyn", "i3477~4", "names[7][2]~RTMUX_1")]
        registers = ["processor|gpr[1][0]~_Duplicate_852", "processor|gpr[4][0]~_Duplicate_863"]
        counts = {g["name"]: g["rows"] for g in review([sync] + stack + registers)[0]["groups"]}
        self.assertEqual(counts["guest-stack-index"], 4)
        self.assertEqual(counts["guest-stack-map"], 1)
        self.assertEqual(counts["guest-gpr"], 2)
        for node in ("fpu|i3477~5" + placed, "fpu|i3462~2xsyn", "fpu|i3471~xsyn_bad" + placed,
                     "fpu|names[7][3]~RTMUX_1" + placed, "fpu|names[7][2]~RTMUX_1",
                     "gpr[8][0]~_Duplicate_852", "gpr[1][32]~_Duplicate_852", "gpr[4][0]~_Duplicate_86q"):
            with self.subTest(node=node), self.assertRaises(machine_findings.BuildError):
                review([sync, "processor|" + node])
        muxes = ["processor|" + x + placed for x in ("over_end~2", "bad_memory~16", "fpu|normal|i5~4")]
        counts = {g["name"]: g["rows"] for g in review([sync] + muxes)[0]["groups"]}
        for group in ("memory-limit", "protection", "x87-eligibility"):
            self.assertEqual(counts["guest-" + group], 1)
        for node in ("over_end~2", "over_end~6" + placed, "bad_memory~16" + placed + "|unrelated",
                     "bad_memory~18" + placed, "fpu|i5~4" + placed, "fpu|normal|i5~4"):
            with self.subTest(node=node), self.assertRaises(machine_findings.BuildError):
                review([sync, "processor|" + node])
        # Retimed L1 valid input plus the dispatch and rounding controls
        # on the timed posting ring fit. Match roles independently of location.
        valid = "cache|i1703040~15" + placed + "IRTM"
        fetch_check = "fetch|i3456296~0xsyn_C4_X59_Y28_N0_I25_dff"
        rounded = "fpu|rounding|valid[2]~"
        inputs = [valid, valid + "_28", "state.LOAD~RTM", "fetch|insn.dst_mem~RTM",
                  fetch_check, rounded + placed[1:], rounded + "R6_X33_Y44_N0_I2_dff"]
        counts = {g["name"]: g["rows"]
                  for g in review([sync] + ["processor|" + node for node in inputs])[0]["groups"]}
        for group, number in (("cache-valid-input", 2), ("memory-state", 1), ("memory-dispatch", 1),
                              ("fetch-check", 1), ("x87-forward", 2)):
            self.assertEqual(counts["guest-" + group], number)
        for node in (valid.replace("~15", "~16"), valid + "_1_extra", valid.replace("cache|", "fetch|"),
                     "state.STORE~RTM", "fetch|insn.op~RTM", fetch_check.replace("~0xsyn", "~1xsyn"),
                     fetch_check.replace("fetch|", "fpu|"), rounded.replace("[2]", "[3]") + placed[1:],
                     rounded + "R6_X33_Y44_N0_I2"):
            with self.subTest(node=node), self.assertRaises(machine_findings.BuildError):
                review([sync, "processor|" + node])
        # The expanded literal is wider than the 24-bit packed field.
        enables = [f"processor|fetch|insn.literal[{bit}]~{copy}ENA_dff"
                   for bit in range(32) for copy in ("", "DUPLICATE")]
        checks = ["processor|over_end~4" + placed, "processor|read_status~" + placed[1:]]
        counts = {g["name"]: g["rows"] for g in review([sync] + checks + enables)[0]["groups"]}
        self.assertEqual(counts["guest-memory-limit"], 1)
        self.assertEqual(counts["guest-status-select"], 1)
        self.assertEqual(counts["guest-bank-literal"], 64)
        for node in ("fetch|insn.literal[32]~ENA_dff", "fetch|insn.literal[23]~ACLR_dff",
                     "fetch|selected.data[23]~ENA_dff", "read_status~_Duplicate" + placed,
                     "read_status~BLOCK_INPUT_MUX_PASSTHROUGH", "over_end~0" + placed):
            with self.subTest(node=node), self.assertRaises(machine_findings.BuildError):
                review([sync, "processor|" + node])
        # Distinct physical copies can move independently on each fit.
        # The review still accounts for every single row by function.
        copies = [sync + "~BLOCK_INPUT_MUX_PASSTHROUGH_X78_Y31_N0_I%d_dff" % n for n in range(16)]
        gpr = ["processor|reg_mask[31]~0" + placed.replace("_I27", "_I%d" % n) for n in range(24)]
        access = ["processor|checked[%d]~DUPLICATE_Duplicate_%d" % (n % 32, n) for n in range(128)]
        counts = {g["name"]: g["rows"] for g in review([sync] + copies + gpr + access)[0]["groups"]}
        self.assertEqual(counts["guest-run-distribution"], 1)
        self.assertEqual(counts["guest-run-fanout"], len(copies))
        self.assertEqual(counts["guest-write-port"], len(gpr))
        self.assertEqual(counts["guest-access-check"], len(access))
        self.assertEqual(sum(counts.values()), 1 + len(copies + gpr + access))
        for node in [sync, "stage.START", "link|done", request, byte24, adder, device, "processor|read_status~DUPLICATE",
                     "processor|fetch|insn.dst_mem~DUPLICATE_Duplicate_2",
                     "processor|fpu|rounding|valid[2]", *slow]:
            with self.subTest(node=node), self.assertRaises(machine_findings.BuildError):
                review([sync, node, node])
        for line in signoff_bases.RUN_SDC:
            with self.subTest(line=line), self.assertRaises(machine_findings.BuildError):
                review([sync] + copies, constraints=sdc.replace(line, ""))
        for bad in ([sync] + copies, [sync, "processor|checked[4]"], [sync, "header[15][0]"]):
            with self.subTest(bad=bad), self.assertRaises(machine_findings.BuildError):
                review(bad, waived="Yes")
        for extra in ("link|return_sync[1]~" + placed[1:], "link|answer_sync[1]~" + placed[1:],
                      "link|tag_sync[1]~" + placed[1:], "fifo|wgray[0]~" + placed[1:],
                      "link|active_sync[1]~DUPLICATE", "link|active_sync[1]~R6_X3_Y3_N0_I4_dff",
                      "processor|cache|tag[0]~" + placed[1:], "processor|cache|offset[5]",
                      "processor|checked_write~RTM", "processor|reduce_or_11~14" + placed,
                      "processor|cache|strobe[40]~ENA_dff", "processor|cache|state.RETRY",
                      "processor|bar_read", "processor|read_status~ENA_dff", "link|read_status", "processor|cache|strobe[24]",
                      "processor|cache|strobe[23]~DUPLICATEENA_dff",
                      "processor|cache|current[20]", "processor|fetch|preview.base[3]~2" + placed,
                      "processor|fetch|select[4]~3" + placed, "processor|fetch|insn.width[2]",
                      "processor|other|i2000~2" + placed, "processor|other|gpr[0][31]",
                      "processor|changed[8]~" + placed[1:], "processor|checked[32]~DUPLICATE",
                      "processor|left[32]~1" + placed, "processor|reg_number[3]~4" + placed,
                      "header[12][0]", "header[16][12]", "header[14][25]", "header[5][32]"):
            with self.subTest(extra=extra), self.assertRaises(machine_findings.BuildError):
                review([sync, extra])
        idle = ["state.IDLE", "state.IDLE~DUPLICATE"]
        counts = {g["name"]: g["rows"] for g in review([sync], idle)[0]["groups"]}
        self.assertEqual(counts["replay-raster-idle"], 1)
        self.assertEqual(counts["replay-raster-idle-copy"], 1)
        for raster in ([idle[0]] * 2, [idle[1]] * 2, idle + [idle[1]], idle + [idle[0]],
                       ["state.IDLE~DUPLICATE_1"], ["state.WRITE"]):
            with self.subTest(raster=raster), self.assertRaises(machine_findings.BuildError):
                review([sync], raster)
        for extra in ("fifo|wgray[0]", "link|active_sync[0]", "processor|fpu|left[0]~_Duplicate0",
                      passthrough.replace("1570", "1572"), passthrough.replace("I31", "Z21"),
                      "processor|fetch|insn.op[4]~RTM_X", "processor|fetch|insn.op[1]~RTM_BAD",
                      "processor|fetch|valid~RTM_1", placed_mask.replace("X54", "Y55"),
                      "processor|fpu|arithmetic|slow|busy~ENA_dff", "processor|fpu|arithmetic|slow|out_ready",
                      "stage.CHECK", "stage.START|other", "stage.START~DUPLICATE",
                      "processor|fetch|insn.op[6]", "header[13][25]", "processor|i7022~1",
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
        for name in build.IA32:
            key = name.removeprefix("sources/misteross/")
            self.assertEqual(signoff_bases.SOURCES[key],
                             hashlib.sha256((common.ROOT / key).read_bytes()).hexdigest())

    def test_fitted_guest_register_clocks(self):
        cpu, card = guest_clocks.CPU, guest_clocks.CARD
        prefix = guest_clocks.GUEST
        ram = "fifo|ram_rtl_0|auto_generated|altera_syncram_impl1|ram_block2a0|"
        def line(name, clock=cpu):
            return prefix + name + "\t1\t" + clock

        target = "processor|fetch|insn.disp[0]~DUPLICATESCLR_dff"
        inventory = [line("stage.START"), line("processor|checking"), line(ram + "a"), line(ram + "b", card)]
        inventory.extend(line(node, clock) for clock, nodes in guest_clocks.DOMAINS.items() for node in nodes)
        rows = [[prefix + target], [prefix + "link|done"], ["other|raster"]]
        lines = inventory + [line(target)]
        self.assertEqual(guest_clocks.verify(lines, rows)["guest_placement_rows"], 2)
        for broken in (inventory, lines + [line(target)], inventory + [line(target + "2")],
                       inventory + [line(target, card)], inventory + [line(target, cpu + "0")],
                       inventory + [line(target).replace("\t1\t", "\t2\t")], lines[1:],
                       lines + [line("link|done~DUPLICATE", card)], lines + [line("fifo|rgray[2]")],
                       lines + [line("link|received[0]")], lines + [line("link|received_swaps[0]")],
                       lines + [line("other|valid")], lines + [line("other", card)]):
            with self.assertRaises(machine_findings.BuildError):
                guest_clocks.verify(broken, rows)
        for broken in ([], rows + rows, [[prefix + "link|active"]]):
            with self.assertRaises(machine_findings.BuildError):
                guest_clocks.verify(lines, broken)

    def test_reviewed_processor_is_on_one_clock(self):
        interface = {"fes_ia32_fifo.sv", "fes_ia32_link.sv", "fes_ia32_host.sv", "fes_ia32_ring.sv"}
        processor = [common.ROOT / p.removeprefix("sources/misteross/") for p in build.IA32
                     if Path(p).name not in interface]
        self.assertEqual(len(processor), 16)
        edges = []
        for file in processor:
            source = re.sub(r"//[^\n]*|/\*.*?\*/", "", file.read_text(), flags=re.DOTALL)
            edges.extend(re.findall(r"\b(?:pos|neg)edge\s+\w+", source))
            for connection in re.findall(r"\.clk\s*\(([^)]*)\)", source):
                self.assertEqual(connection.strip(), "clk", file)
        self.assertEqual(edges, ["posedge clk"] * 40)
        host = (build.HERE / "ia32/fes_ia32_host.sv").read_text()
        self.assertRegex(host, r"fes_ia32 processor \(\s*\.clk\(cpu_clk\),")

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

    def test_scanout_uses_three_single_bit_handshakes(self):
        sdc = (build.HERE / "voodoo-clocks.sdc").read_text()
        for label, source, sync in (("first", "first_row", "first_sync"),
                                    ("request", "request", "request_sync"),
                                    ("complete", "ack", "ack_sync")):
            path = "replay|display|"
            self.assertIn(f"row_{label} {{{path}{source}}} 1\n"
                          f"        {{{path}{sync}[0]}} {{{path}{sync}[1]}}", sdc)
        self.assertNotIn("request_y", sdc)
        self.assertNotIn("held-scanline-request", {b["name"] for b in signoff_bases.BASES})

    def test_machine_record_and_optional_media_contract(self):
        tools = {name: "fixture" for name in producer.MACHINE.tool_set(build)}
        record = producer.create_build_record(common.ROOT, common.SOURCE_REPOSITORY, "a" * 40, tools,
                                              {"toolchain": "quartus", "fixture": True},
                                              build.board.capture(build), model="default")
        params = json.loads(record)["parameters"]
        for suffix in ("py", "tcl"):
            source = "boards/de25nano/voodoo/guest_clocks." + suffix
            self.assertEqual(json.loads(record)["source_inputs"][source],
                             hashlib.sha256((common.ROOT / source).read_bytes()).hexdigest())
        self.assertEqual(params["render_memory"], "fpga-lpddr4-b")
        self.assertEqual(params["window_purpose"], "raw-video-sst1-dma-and-ia32")
        self.assertEqual(params["application_hz"], 125000000)
        self.assertEqual(params["guest_memory_offset"], 96 << 20)
        self.assertEqual(params["guest_memory_bytes"], 32 << 20)
        self.assertEqual(params["posting_fifo_words"], 1024)
        self.assertEqual(params["posting_ring_offset"], params["guest_memory_offset"] + params["guest_memory_bytes"])
        self.assertEqual(params["posting_ring_bytes"], 2 << 20)
        self.assertEqual(params["posting_ring_swaps"], 2)
        self.assertEqual(params["posting_ring_start_draws"], 9)
        self.assertEqual(params["posting_ring_spill_cycles"], 1_171_874)
        self.assertEqual(params["posting_ring_spill_draws"], 8)
        self.assertEqual(params["operand_probe_terms"], 2)
        self.assertEqual(params["card_read_credits"], 4)
        self.assertEqual(params["depth_cache_bytes"], 16 << 10)
        stride = params["frame_width"] // 16
        self.assertEqual(params["depth_lookahead_rows"], params["depth_cache_bytes"] // (32 * stride) - 1)
        self.assertEqual(params["span_queue_entries"], 16)
        self.assertEqual(params["span_queue_usable"], params["span_queue_entries"] - 1)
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

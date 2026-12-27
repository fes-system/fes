"""The Atari ST's DE25 HDMI+PR shell persona, which the shell finds through fes/core.toml."""
import json
from pathlib import Path
import shutil
import subprocess
import tempfile
import unittest

from boards.de25nano.producers import build_hdmi_pr_shell_package, hdmi_pr_shell_personas
from scripts.verilator_waivers import lint_config

ROOT = Path(__file__).resolve().parents[1]


class AtariStHdmiPersonaTest(unittest.TestCase):
    producer = build_hdmi_pr_shell_package

    def test_persona_is_registered_from_the_family(self):
        self.assertEqual(self.producer.selected_personas("atari_st,idle"), ("idle", "atari_st"))
        persona = self.producer.PERSONAS["atari_st"]
        self.assertEqual((persona["hardware_id"], persona["revision"]), (0xC0030009, "persona_atari_st_b2"))

    def test_build_record_captures_the_persona_closure(self):
        identities = {name: "Version 26.3.0 Build 114 10/14/2026 SC Pro Edition sha256:" + "b" * 64
                      for name in ("quartus", "qsys", "ipgenerate", "pfg")}
        revision = subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=ROOT, text=True).strip()
        record = self.producer.create_build_record(ROOT, "https://github.com/fes-system/fes.git", revision, identities,
                                                   {"version": 2, "toolchain": "quartus"}, personas=("idle", "atari_st"))
        closure = set(json.loads(record)["source_inputs"])
        for path in (
                "boards/de25nano/atari-st/derive.py",
                "boards/de25nano/atari-st/fes_st_med_high_capture.v",
                "boards/de25nano/atari-st/fes_st_rom_sdram.v",
                "boards/de25nano/atari-st/hdmi_pr_persona/atari_st_pr_window_memory.v",
                "boards/de25nano/atari-st/hdmi_pr_persona/persona_atari_st.py",
                "boards/de25nano/atari-st/hdmi_pr_persona/persona_atari_st_wrapper.v",
                "cores/fes-atari-st/rtl/st_floppy.sv",
                "cores/fes-atari-st/rtl/st_io.sv",
                "cores/fes-atari-st/rtl/st_machine.sv",
                "cores/fes-atari-st/rtl/st_native_low_video.sv",
                "cores/fes-atari-st/rtl/st_system.sv",
        ):
            self.assertIn(path, closure)

    def test_staged_window_guard_resets_with_the_slot(self):
        module = hdmi_pr_shell_personas.persona_module("atari_st")
        self.assertIn("boards/de25nano/pc386/derive.py", module.source_roots())
        with tempfile.TemporaryDirectory() as temp:
            work = Path(temp)
            qsf = module.stage_sources(work, work / "out")
            self.assertIn("set_global_assignment -name VERILOG_MACRO FES_HPS_DDR_GUARD_RESET=1", qsf)
            guards = list(work.rglob("fes_hps_ddr_guard.v"))
            self.assertEqual(len(guards), 1, guards)
            self.assertIn("input  wire                reset, hold,", guards[0].read_text(encoding="utf-8"))

    def test_persona_rtl_passes_verilator_lint(self):
        if shutil.which("verilator") is None:
            self.skipTest("verilator unavailable")
        explore = self.producer._load_explore(ROOT)
        with tempfile.TemporaryDirectory() as temp:
            stage_root = Path(temp)
            explore.stage_atari_st_sources(stage_root, stage_root / 'out')
            st_dir = stage_root / 'fes_atari_st'
            res = subprocess.run(
                [
                    'verilator', *lint_config(), '--lint-only', '-Wall', '-Wno-DECLFILENAME',
                    '-Wno-PINCONNECTEMPTY', '-Wno-UNUSEDSIGNAL', '-Wno-UNUSEDPARAM',
                    '-Wno-WIDTHTRUNC', '-Wno-WIDTHEXPAND', '-Wno-BLKSEQ',
                    '-Wno-BLKANDNBLK', '-Wno-MULTIDRIVEN', '-Wno-ALWCOMBORDER',
                    '-Wno-VARHIDDEN', '-Wno-UNOPTFLAT', '-Wno-GENUNNAMED', '-Wno-INITIALDLY', '-Wno-SYNCASYNCNET',
                    f'-I{st_dir}',
                    '-DQUARTUS=1',
                    '-DFES_HPS_DDR_GUARD_RESET=1',
                    '--top-module', 'hdmi_pr_realcore_slot_atari_st',
                    *(str(st_dir / name) for name in (
                        'm68000_pkg.sv', 'm68000_ucode.sv', 'm68000_decode.sv', 'm68000_alu.sv',
                        'm68000_muldiv.sv', 'm68000_bus.sv', 'm68000.sv', 'st_cpu.sv',
                        'st_mfp.sv', 'st_acia.sv', 'st_ikbd.sv', 'zonx_ay.v',
                        'st_ym_mix_rom.sv', 'st_ym_mixer.sv', 'st_ym_filter.sv', 'st_ym2149.sv',
                        'st_floppy_writer.sv', 'st_floppy.sv', 'st_media_writer.sv', 'st_media_port.sv',
                        'st_io.sv', 'st_machine.sv', 'st_system.sv',
                        'st_native_low_video.sv', 'fes_st_med_high_capture.v',
                        'fes_de25_raw_capture_dyn.v', 'fes_hps_ddr_guard.v',
                        'fes_de25_hps_window_capture.v',
                        'fes_pr_computer_mailbox.v', 'fes_pr_firmware_upload.v',
                        'fes_st_rom_sdram.v', 'atari_st_pr_window_memory.v',
                        'fes_pr_window_capture_arbiter.v',
                        'persona_atari_st_wrapper.v',
                    )),
                ],
                cwd=st_dir,
                capture_output=True, text=True, check=False,
            )
            self.assertEqual(res.returncode, 0, msg=res.stdout + res.stderr)

    def test_firmware_ddr_video_and_floppy_sim(self):
        if shutil.which('verilator') is None:
            self.skipTest('verilator unavailable')
        explore = self.producer._load_explore(ROOT)

        def build_atari_st_colorbar_rom() -> bytes:
            rom = bytearray(196608)
            pos = 0

            def put_w(val: int) -> None:
                nonlocal pos
                rom[pos:pos + 2] = (val & 0xFFFF).to_bytes(2, 'big')
                pos += 2

            def put_l(val: int) -> None:
                nonlocal pos
                rom[pos:pos + 4] = (val & 0xFFFFFFFF).to_bytes(4, 'big')
                pos += 4

            # Vector 0 = SP ($07FFF0), Vector 1 = PC ($FC0100)
            put_l(0x0007FFF0)
            put_l(0x00FC0100)
            for _ in range(2, 64):
                put_l(0x00FC00FE)
            pos = 0xFE
            put_w(0x60FE)  # safety loop at $FC00FE

            pos = 0x100
            # MMU 512 KiB flat mode ($FF8001=4), Low res ($FF8260=0), 50Hz PAL ($FF820A=2), base $010000
            for op, val, addr in (
                (0x13FC, 0x0004, 0x00FF8001),
                (0x13FC, 0x0000, 0x00FF8260),
                (0x13FC, 0x0002, 0x00FF820A),
                (0x13FC, 0x0001, 0x00FF8201),
                (0x13FC, 0x0000, 0x00FF8203),
            ):
                put_w(op)
                put_w(val)
                put_l(addr)

            # 16 distinct bright ST RGB333 palette entries at $FF8240..$FF825E
            palette = (
                0x113, 0x700, 0x070, 0x007, 0x770, 0x077, 0x707, 0x777,
                0x730, 0x370, 0x073, 0x037, 0x307, 0x703, 0x555, 0x257,
            )
            for idx, color in enumerate(palette):
                put_w(0x33FC)
                put_w(color)
                put_l(0x00FF8240 + idx * 2)

            # Paint 200 scanlines x 20 bitplane groups at $010000 (15 non-border bars)
            put_w(0x41F9)  # LEA $00010000.L, A0
            put_l(0x00010000)
            put_w(0x3E3C)  # MOVE.W #199, D7
            put_w(199)
            row_loop = pos
            for g in range(20):
                c = 1 + (g % 15)
                p0 = 0xFFFF if (c & 1) else 0x0000
                p1 = 0xFFFF if (c & 2) else 0x0000
                p2 = 0xFFFF if (c & 4) else 0x0000
                p3 = 0xFFFF if (c & 8) else 0x0000
                put_w(0x20FC)  # MOVE.L #((p0<<16)|p1), (A0)+
                put_w(p0)
                put_w(p1)
                put_w(0x20FC)  # MOVE.L #((p2<<16)|p3), (A0)+
                put_w(p2)
                put_w(p3)
            put_w(0x51CF)  # DBRA D7, row_loop
            disp = row_loop - pos
            put_w(disp & 0xFFFF)

            # Write completion sentinel $C0DE to RAM $0400 and spin
            put_w(0x33FC)
            put_w(0xC0DE)
            put_l(0x00000400)
            put_w(0x60FE)
            return bytes(rom)

        st_tb = r'''
#include "Vhdmi_pr_realcore_slot_atari_st.h"
#include "Vhdmi_pr_realcore_slot_atari_st___024root.h"
#include "verilated.h"
#include <algorithm>
#include <array>
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <deque>
#include <fstream>
#include <iterator>
#include <set>
#include <vector>

[[noreturn]] static void fail(const char* msg, uint64_t tick) {
    std::fprintf(stderr, "FAIL[atari_st] tick=%llu: %s\n", static_cast<unsigned long long>(tick), msg);
    std::exit(1);
}

static uint32_t crc32(const std::vector<uint8_t>& bytes) {
    uint32_t c = 0xffffffffu;
    for (uint8_t b : bytes) {
        c ^= b;
        for (int i = 0; i < 8; ++i) c = (c & 1u) ? (c >> 1) ^ 0xedb88320u : (c >> 1);
    }
    return c ^ 0xffffffffu;
}

static std::vector<uint8_t> read_bin(const char* path) {
    std::ifstream in(path, std::ios::binary);
    return {std::istreambuf_iterator<char>(in), {}};
}

int main(int argc, char** argv) {
    Verilated::commandArgs(argc, argv);
    if (argc != 2) return 2;
    const auto firmware = read_bin(argv[1]);
    if (firmware.size() != 196608) fail("missing 192 KiB diagnostic Atari ST firmware", 0);

    auto* top = new Vhdmi_pr_realcore_slot_atari_st;
    auto& root = *top->rootp;
    top->clk = 0;
    top->reset = 1;
    top->pr_req = 0;
    top->pr_address = 0;
    top->gpo = 0;
    top->win_grant_valid = 0;
    top->win_waitrequest = 0;
    top->win_readdata = {};
    top->win_readdatavalid = 0;
    top->win_writeresponsevalid = 0;
    top->eval();

    // 16 MiB simulated HPS DDR backing for 512 KiB ST RAM + 820 KiB floppy + 192 KiB ROM + capture ring.
    std::vector<uint8_t> ddr(0x1000000u, 0u);
    struct PendingResp {
        int delay;
        bool write;
        std::array<uint32_t, 4> data;
    };
    std::deque<PendingResp> ddr_queue;
    uint32_t wburst_rem = 0, wburst_addr = 0, cap_writes = 0;
    uint64_t next_sys = 0, next_pix = 0, tick = 0;

    auto read_beat = [&](uint32_t byte_addr) -> std::array<uint32_t, 4> {
        std::array<uint32_t, 4> beat{};
        for (int w = 0; w < 4; ++w) {
            uint32_t v = 0;
            for (int b = 0; b < 4; ++b) {
                v |= static_cast<uint32_t>(ddr[byte_addr + w * 4 + b]) << (b * 8);
            }
            beat[w] = v;
        }
        return beat;
    };
    auto write_beat = [&](uint32_t byte_addr, const VlWide<4>& wdata, uint16_t be) {
        for (int w = 0; w < 4; ++w) {
            const uint32_t v = wdata[w];
            for (int b = 0; b < 4; ++b) {
                if ((be >> (w * 4 + b)) & 1u) {
                    ddr[byte_addr + w * 4 + b] = static_cast<uint8_t>((v >> (b * 8)) & 0xffu);
                }
            }
        }
    };

    auto step_tick = [&]() {
        next_sys += 5000;
        if (!top->clk) {
            // Falling clk edge: prepare next rising clk inputs for DDR window model.
            top->win_readdatavalid = 0;
            top->win_writeresponsevalid = 0;
            if (top->win_read && top->win_write) fail("simultaneous win_read and win_write", tick);
            if ((top->win_read || top->win_write) && !top->win_grant_valid)
                fail("issued DDR transaction before win_grant_valid", tick);
            // Deterministic intermittent waitrequest backpressure.
            top->win_waitrequest = ((tick / 3) % 5 == 0) ? 1 : 0;
            if ((top->win_read || top->win_write) && !top->win_waitrequest) {
                const uint32_t bc = top->win_burstcount ? top->win_burstcount : 1u;
                const uint32_t addr = (top->win_write && wburst_rem > 0) ? wburst_addr : top->win_address;
                if (addr + 16u > ddr.size() || (addr & 0xfu) != 0)
                    fail("invalid DDR address/alignment", tick);
                if (top->win_write) {
                    write_beat(addr, top->win_writedata, top->win_byteenable);
                    if (addr >= 0x00a00000u) ++cap_writes;
                    if (wburst_rem == 0) wburst_rem = bc - 1u; else --wburst_rem;
                    wburst_addr = addr + 16u;
                    if (wburst_rem == 0) ddr_queue.push_back({2, true, {}});
                } else {
                    if (bc != 1u || wburst_rem != 0) fail("invalid read burst", tick);
                    ddr_queue.push_back({3, false, read_beat(addr)});
                }
            }
            if (!ddr_queue.empty()) {
                auto& front = ddr_queue.front();
                if (front.delay > 0) {
                    --front.delay;
                } else {
                    if (front.write) {
                        top->win_writeresponsevalid = 1;
                    } else {
                        top->win_readdatavalid = 1;
                        for (int w = 0; w < 4; ++w) top->win_readdata[w] = front.data[w];
                    }
                    ddr_queue.pop_front();
                }
            }
        }
        top->clk = !top->clk;
        top->eval();
        ++tick;
    };
    auto run_sys_cycles = [&](uint64_t cycles) {
        int prev = top->clk;
        for (uint64_t i = 0; i < cycles;) {
            step_tick();
            if (top->clk && !prev) ++i;
            prev = top->clk;
        }
    };

    // Simulate dirty Agilex 5 PR flip-flop state + stale GPO toggle before slot reset.
    root.hdmi_pr_realcore_slot_atari_st__DOT__firmware__DOT__state = 2u;
    root.hdmi_pr_realcore_slot_atari_st__DOT__firmware__DOT__armed = 1u;
    root.hdmi_pr_realcore_slot_atari_st__DOT__firmware__DOT__begin_next = 3u;
    root.hdmi_pr_realcore_slot_atari_st__DOT__firmware__DOT__received = 0x12345u;
    root.hdmi_pr_realcore_slot_atari_st__DOT__firmware__DOT__acknowledged = 1u;
    root.hdmi_pr_realcore_slot_atari_st__DOT__firmware__DOT__forwarded = 1u;
    root.hdmi_pr_realcore_slot_atari_st__DOT__gp_mailbox__DOT__unit0_state = 3u;
    root.hdmi_pr_realcore_slot_atari_st__DOT__gp_mailbox__DOT__begin_next = 2u;
    root.hdmi_pr_realcore_slot_atari_st__DOT__gp_mailbox__DOT__active = 1u;
    root.hdmi_pr_realcore_slot_atari_st__DOT__gp_mailbox__DOT__acknowledged_toggle = 1u;
    root.hdmi_pr_realcore_slot_atari_st__DOT__gp_mailbox__DOT__response_error = 1u;
    root.hdmi_pr_realcore_slot_atari_st__DOT__gp_mailbox__DOT__response_data = 0x1234u;
    top->gpo = 0x82000000u;
    run_sys_cycles(24);
    top->gpo = 0;
    top->reset = 0;
    run_sys_cycles(16);

    // 1. Check PR slot register ID 0xc0030009 while win_grant_valid == 0.
    top->pr_address = 0;
    top->pr_req = 1;
    bool got_id = false;
    for (int i = 0; i < 16; ++i) {
        run_sys_cycles(1);
        if (top->pr_rsp_valid) {
            if (top->pr_rsp_data != 0xc0030009u) fail("PR ID mismatch", tick);
            got_id = true;
            break;
        }
    }
    top->pr_req = 0;
    if (!got_id) fail("PR ID response missing", tick);

    // Grant the HPS DDR window now.
    top->win_grant_valid = 1;
    run_sys_cycles(8);

    // 2. GP exchange helper.
    bool toggle = false;
    auto gp = [&](uint32_t op, uint32_t idx, uint32_t arg, bool expect_err = false, uint32_t err_code = 0) -> uint16_t {
        toggle = !toggle;
        top->gpo = (toggle ? 0x80000000u : 0u) | (op << 24) | (idx << 16) | (arg & 0xffffu);
        for (int i = 0; i < 8192; ++i) {
            run_sys_cycles(1);
            const uint32_t w = top->gpi;
            if ((w >> 24) == 0xf5 && (((w >> 23) & 1u) == static_cast<uint32_t>(toggle))) {
                const bool is_err = (w & 0x400000u) != 0;
                if (expect_err) {
                    if (!is_err || (w & 0xffffu) != err_code) fail("expected GP error missing or mismatched", tick);
                    return static_cast<uint16_t>(w);
                }
                if (is_err) {
                    std::fprintf(stderr, "GP op=%u idx=%u err=%u\n", op, idx, w & 0xffffu);
                    fail("GP command rejected", tick);
                }
                return static_cast<uint16_t>(w);
            }
        }
        fail("GP exchange timed out", tick);
    };

    if (gp(1, 0, 0) != 0x4546) fail("identity magic mismatch", tick);
    if (gp(1, 4, 0) != 4) fail("ABI tag mismatch", tick);
    if (gp(1, 7, 0) != 0x378fu) fail("capabilities mismatch (expected 0x378f)", tick);
    if (gp(1, 8, 0) != 0x0000u || gp(1, 14, 0) != 0x03c0u || gp(1, 15, 0) != 0x0900u)
        fail("build_id words mismatch", tick);

    // 3. Execution release refused before firmware upload.
    gp(2, 0, 1, true, 4);

    // 4. Upload 192 KiB firmware + commit + release.
    if (gp(29, 0, 0) != 0u || gp(29, 1, 0) != 3u) fail("firmware bytes mismatch", tick);
    if (gp(29, 2, 0) != 0u) fail("firmware initial state not empty", tick);
    if (gp(29, 3, 0) != 0u || gp(29, 4, 0) != 0u) fail("firmware received not reset", tick);
    const uint32_t fw_crc = crc32(firmware);
    gp(30, 0, firmware.size() & 0xffffu);
    gp(30, 1, firmware.size() >> 16);
    gp(30, 2, fw_crc & 0xffffu);
    gp(30, 3, fw_crc >> 16);
    for (size_t i = 0; i < firmware.size(); i += 2) {
        const uint16_t word = static_cast<uint16_t>(firmware[i]) |
            (static_cast<uint16_t>(firmware[i + 1]) << 8);
        gp(31, static_cast<uint32_t>((i / 2) & 0xffu), word);
    }
    gp(32, 0, 0);
    if (gp(29, 2, 0) != 2u) fail("firmware state not ready after commit", tick);

    // Check ROM landed big-endian in DDR window at 0x180000..0x1AFFFF.
    for (size_t i = 0; i < firmware.size(); i += 2) {
        const uint8_t lo = ddr[0x180000u + i];
        const uint8_t hi = ddr[0x180000u + i + 1];
        if (hi != firmware[i] || lo != firmware[i + 1]) fail("DDR ROM word mismatch", tick);
    }

    // 5. Release CPU execution and wait for $0400 == $C0DE + full Low-Res 16-color frame.
    gp(2, 0, 1);
    auto ddr_word = [&](uint32_t st_byte_addr) -> uint16_t {
        return static_cast<uint16_t>((ddr[st_byte_addr + 1] << 8) | ddr[st_byte_addr]);
    };
    auto read_pr = [&](uint8_t addr) -> uint32_t {
        top->pr_address = addr;
        top->pr_req = 1;
        uint32_t val = 0xffffffffu;
        for (int i = 0; i < 16; ++i) {
            run_sys_cycles(1);
            if (top->pr_rsp_valid) { val = top->pr_rsp_data; break; }
        }
        top->pr_req = 0;
        run_sys_cycles(2);
        return val;
    };
    bool cpu_done = false;
    auto has_fv56 = [&]() -> bool {
        for (uint32_t slot = 0; slot < 3u; ++slot) {
            const uint32_t tr = 0x00a00000u + slot * 0x00200000u + 0x00200000u - 64u + 44u;
            const uint32_t magic = uint32_t(ddr[tr]) | (uint32_t(ddr[tr + 1]) << 8) |
                                   (uint32_t(ddr[tr + 2]) << 16) | (uint32_t(ddr[tr + 3]) << 24);
            if (magic == 0x36355646u) return true;
        }
        return false;
    };
    for (uint64_t step_n = 0; step_n < 12000000ull; step_n += 50000ull) {
        run_sys_cycles(50000ull);
        if (ddr_word(0x400u) == 0xc0deu) {
            cpu_done = true;
            if (has_fv56() && cap_writes > 0) break;
        }
    }
    if (!cpu_done) {
        std::fprintf(stderr,
            "diag incomplete: pr_addr1=0x%08x pr_flags2=0x%08x cap3=0x%08x ram400=0x%04x vram0=0x%04x cap_w=%u\n",
            read_pr(1), read_pr(2), read_pr(3),
            static_cast<unsigned>(ddr_word(0x400u)),
            static_cast<unsigned>(ddr_word(0x10000u)),
            cap_writes);
        fail("68000 diagnostic did not complete ($0400 != $C0DE)", tick);
    }
    if (!has_fv56() || cap_writes == 0)
        fail("Atari ST raw FV56 capture missing", tick);

    // 6. Upload a 360 KiB .st floppy image while running via GP media opcodes.
    std::vector<uint8_t> disk(368640u);
    for (size_t i = 0; i < disk.size(); ++i) disk[i] = static_cast<uint8_t>(i * 7 + (i >> 9));
    const uint32_t disk_crc = crc32(disk);
    if (gp(5, 5, 0) != 1u) fail("floppy does not start empty", tick);
    gp(6, 0, disk.size() & 0xffffu);
    gp(6, 1, disk.size() >> 16);
    gp(6, 2, disk_crc & 0xffffu);
    gp(6, 3, disk_crc >> 16);
    for (size_t offset = 0; offset < disk.size(); offset += 512u) {
        gp(7, 0, offset & 0xffffu);
        gp(7, 1, offset >> 16);
        gp(7, 2, 512u);
        for (size_t i = 0; i < 512u; i += 2) {
            gp(8, static_cast<uint32_t>(i / 2), disk[offset + i] | (disk[offset + i + 1] << 8));
        }
    }
    gp(9, 0, 0);
    if (gp(5, 5, 0) != 3u) fail("floppy state did not reach ready", tick);
    for (size_t i = 0; i < disk.size(); i += 2) {
        const uint8_t lo = ddr[0x080000u + i];
        const uint8_t hi = ddr[0x080000u + i + 1];
        if (hi != disk[i] || lo != disk[i + 1]) fail("DDR floppy word mismatch", tick);
    }
    if (ddr_word(0x400u) != 0xc0deu) fail("floppy upload disturbed ST RAM", tick);

    // 7. Relative mouse + hold/release preserve uploaded firmware.
    gp(11, 1, 0x0305u);
    gp(2, 0, 0);
    if (gp(29, 2, 0) != 2u) fail("hold dropped Atari ST firmware", tick);
    gp(2, 0, 1);

    std::printf("PASS atari_st_pr_slot cap_writes=%u FV56=1\n", cap_writes);
    delete top;
    return 0;
}
'''
        with tempfile.TemporaryDirectory() as temp:
            work = Path(temp)
            explore.stage_atari_st_sources(work, work / 'out')
            st_dir = work / 'fes_atari_st'
            fw_path = work / 'atari_st_diag.rom'
            fw_path.write_bytes(build_atari_st_colorbar_rom())
            # Verilator drops the wrapper's copy of this register, so seed its driver.
            observe = work / 'observe.vlt'
            observe.write_text('`verilator_config\n'
                               'public_flat_rw -module "fes_computer_mailbox_core_resettable" -var "unit0_state"\n')
            tb_path = work / 'atari_st_tb.cpp'
            tb_path.write_text(st_tb, encoding='utf-8')
            subprocess.run(
                [
                    'verilator', *lint_config(), str(observe), '--cc', '--exe', '--build', '-O2', '-Wall', '-Wno-DECLFILENAME',
                    '-Wno-PINCONNECTEMPTY', '-Wno-UNUSEDSIGNAL', '-Wno-UNUSEDPARAM',
                    '-Wno-WIDTHTRUNC', '-Wno-WIDTHEXPAND', '-Wno-BLKSEQ',
                    '-Wno-BLKANDNBLK', '-Wno-MULTIDRIVEN', '-Wno-ALWCOMBORDER',
                    '-Wno-VARHIDDEN', '-Wno-UNOPTFLAT', '-Wno-GENUNNAMED', '-Wno-INITIALDLY', '-Wno-SYNCASYNCNET',
                    '--x-initial', 'unique', '--x-assign', 'unique',
                    f'-I{st_dir}',
                    '-DQUARTUS=1',
                    '-DFES_HPS_DDR_GUARD_RESET=1',
                    '--top-module', 'hdmi_pr_realcore_slot_atari_st',
                    '--Mdir', str(work / 'obj-atari-st'),
                    *(str(st_dir / name) for name in (
                        'm68000_pkg.sv', 'm68000_ucode.sv', 'm68000_decode.sv', 'm68000_alu.sv',
                        'm68000_muldiv.sv', 'm68000_bus.sv', 'm68000.sv', 'st_cpu.sv',
                        'st_mfp.sv', 'st_acia.sv', 'st_ikbd.sv', 'zonx_ay.v',
                        'st_ym_mix_rom.sv', 'st_ym_mixer.sv', 'st_ym_filter.sv', 'st_ym2149.sv',
                        'st_floppy_writer.sv', 'st_floppy.sv', 'st_media_writer.sv', 'st_media_port.sv',
                        'st_io.sv', 'st_machine.sv', 'st_system.sv',
                        'st_native_low_video.sv', 'fes_st_med_high_capture.v',
                        'fes_de25_raw_capture_dyn.v', 'fes_hps_ddr_guard.v',
                        'fes_de25_hps_window_capture.v',
                        'fes_pr_computer_mailbox.v', 'fes_pr_firmware_upload.v',
                        'fes_st_rom_sdram.v', 'atari_st_pr_window_memory.v',
                        'fes_pr_window_capture_arbiter.v',
                        'persona_atari_st_wrapper.v',
                    )),
                    str(tb_path),
                ],
                cwd=st_dir,
                check=True, capture_output=True, text=True,
            )
            res = subprocess.run(
                [str(work / 'obj-atari-st' / 'Vhdmi_pr_realcore_slot_atari_st'), str(fw_path)],
                cwd=st_dir,
                capture_output=True, text=True, check=False,
            )
            self.assertEqual(res.returncode, 0, msg=res.stdout + res.stderr)
            self.assertIn('PASS atari_st_pr_slot', res.stdout)


if __name__ == "__main__":
    unittest.main()

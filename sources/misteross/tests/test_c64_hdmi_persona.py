"""The C64's DE25 HDMI+PR shell persona, which the shell finds through fes/core.toml."""
import json
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import unittest

from boards.de25nano.producers import build_hdmi_pr_shell_package, hdmi_pr_shell_personas
from scripts.verilator_waivers import lint_config

ROOT = Path(__file__).resolve().parents[1]


def mailbox_reset_config(work):
    # Seed the registers that actually drive the slot, even when Verilator
    # eliminates the corresponding top-level wires.
    config = work / 'mailbox-reset.vlt'
    config.write_text(
        '`verilator_config\n'
        'public_flat_rw -module "fes_computer_mailbox_core_resettable" -var "exec_reset"\n'
        'public_flat_rw -module "fes_computer_mailbox_core_resettable" -var "unit0_state"\n',
        encoding='utf-8',
    )
    return str(config)


class C64HdmiPersonaTest(unittest.TestCase):
    producer = build_hdmi_pr_shell_package

    def test_persona_is_registered_from_the_family(self):
        self.assertEqual(self.producer.selected_personas("c64,idle"), ("idle", "c64"))
        persona = self.producer.PERSONAS["c64"]
        self.assertEqual((persona["hardware_id"], persona["revision"]), (0xC0030007, "persona_c64_b2"))

    def test_build_record_captures_the_persona_closure(self):
        identities = {name: "Version 26.3.0 Build 114 10/14/2026 SC Pro Edition sha256:" + "b" * 64
                      for name in ("quartus", "qsys", "ipgenerate", "pfg")}
        revision = subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=ROOT, text=True).strip()
        record = self.producer.create_build_record(ROOT, "https://github.com/fes-system/fes.git", revision, identities,
                                                   {"version": 2, "toolchain": "quartus"}, personas=("idle", "c64"))
        closure = set(json.loads(record)["source_inputs"])
        for path in (
                "boards/de25nano/c64/hdmi_pr_persona/c64_pr_disk_store.v",
                "boards/de25nano/c64/hdmi_pr_persona/persona_c64_wrapper.v",
                "boards/de25nano/c64/derive.py",
                "boards/de25nano/c64/fes_c64_firmware_rom.v",
                "cores/fes-c64/rtl/c64_machine.sv",
                "cores/fes-c64/rtl/c64_vic.v",
                "cores/fes-c64/rtl/c64_d64_medium.sv",
                "cores/fes-common/rtl/cpu6502/cpu6502.v",
        ):
            self.assertIn(path, closure)

    def test_staged_window_guard_resets_with_the_slot(self):
        module = hdmi_pr_shell_personas.persona_module("c64")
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
            explore.stage_c64_sources(stage_root, stage_root / 'out')
            c64_dir = stage_root / 'fes_c64'
            res = subprocess.run(
                [
                    'verilator', *lint_config(), '--lint-only', '-Wall', '-Wno-DECLFILENAME',
                    '-Wno-PINCONNECTEMPTY', '-Wno-UNUSEDSIGNAL', '-Wno-UNUSEDPARAM',
                    '-Wno-WIDTHTRUNC', '-Wno-WIDTHEXPAND', '-Wno-BLKSEQ',
                    '-Wno-CASEINCOMPLETE', '-Wno-CASEX', '-Wno-CASEOVERLAP', '-Wno-SYNCASYNCNET',
                    f'-I{c64_dir}',
                    '-DQUARTUS=1',
                    '-DFES_HPS_DDR_GUARD_RESET=1',
                    '--top-module', 'hdmi_pr_realcore_slot_c64',
                    *(str(c64_dir / name) for name in (
                        'cpu6502.v', 'cpu6502_alu.v',
                        'c64_vic_graphics_pixels.sv', 'c64_vic_sprite_pixels.sv',
                        'c64_vic_collisions.sv', 'c64_vic_fetch.sv', 'c64_vic_sprite_fetch.sv',
                        'c64_vic.v',
                        'c64_sid_envelope.sv', 'c64_sid_oscillator.sv', 'c64_sid_wave_tables.sv',
                        'c64_sid_svf.sv', 'c64_sid.v',
                        'c64_cia.v', 'c64_via.v', 'c64_drive1541.sv', 'c64_gcr_read.v',
                        'c64_d64_medium.sv', 'c64_keyboard.v', 'c64_ram.v', 'c64_color_ram.v',
                        'fes_pr_computer_mailbox.v', 'fes_pr_firmware_upload.v', 'fes_c64_firmware_rom.v',
                        'c64_machine.sv', 'c64_pr_disk_store.v',
                        'fes_de25_raw_capture.v', 'fes_hps_ddr_guard.v',
                        'fes_de25_hps_window_capture.v',
                        'persona_c64_wrapper.v',
                    )),
                ],
                capture_output=True, text=True, check=False,
            )
            self.assertEqual(res.returncode, 0, msg=res.stdout + res.stderr)

    def test_firmware_video_and_disk_sim(self):
        if shutil.which('verilator') is None:
            self.skipTest('verilator unavailable')
        explore = self.producer._load_explore(ROOT)
        c64_tb = r'''
#include "Vhdmi_pr_realcore_slot_c64.h"
#include "Vhdmi_pr_realcore_slot_c64___024root.h"
#include "verilated.h"
#include <algorithm>
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <fstream>
#include <iterator>
#include <vector>

[[noreturn]] static void fail(const char* msg, uint64_t tick) {
    std::fprintf(stderr, "FAIL[c64] tick=%llu: %s\n", static_cast<unsigned long long>(tick), msg);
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
    if (firmware.size() != 36864) fail("missing 36 KiB diagnostic C64 firmware", 0);

    std::vector<uint8_t> disk(174848u, 0u);
    disk[91554u] = 'F';
    disk[91555u] = 'E';

    auto* top = new Vhdmi_pr_realcore_slot_c64;
    auto& root = *top->rootp;
    top->clk = 0;
    top->reset = 1;
    top->pr_req = 0;
    top->pr_address = 0;
    top->gpo = 0;
    top->win_grant_valid = 0;
    top->win_waitrequest = 0;
    top->win_readdata = {};
    top->win_grant_valid = 1;
    top->win_waitrequest = 0;
    top->win_readdatavalid = 0;
    top->win_writeresponsevalid = 0;
    top->eval();

    uint64_t next_sys = 0, next_pix = 0, tick = 0;
    uint32_t cap_writes = 0;
    uint32_t wburst_rem = 0, wburst_addr = 0;
    bool cap_magic_seen = false;
    std::vector<uint8_t> ddr(16u * 1024u * 1024u, 0u);
    auto step_tick = [&]() {
        next_sys += 5000;
        if (!top->clk) {
            top->win_writeresponsevalid = 0;
            if (top->win_write) {
                const uint32_t bc = top->win_burstcount ? top->win_burstcount : 1u;
                const uint32_t addr = (wburst_rem == 0) ? (top->win_address & ~0xfu) : wburst_addr;
                if (addr + 16u > ddr.size()) fail("capture write out of 16 MiB range", tick);
                ++cap_writes;
                for (int w = 0; w < 4; ++w) {
                    const uint32_t val = top->win_writedata[w];
                    for (int b = 0; b < 4; ++b) {
                        if ((top->win_byteenable >> (w * 4 + b)) & 1u)
                            ddr[addr + w * 4 + b] = static_cast<uint8_t>((val >> (b * 8)) & 0xffu);
                    }
                }
                if (wburst_rem == 0) wburst_rem = bc - 1u; else --wburst_rem;
                wburst_addr = addr + 16u;
                if (wburst_rem == 0) top->win_writeresponsevalid = 1;
                for (uint32_t slot = 0; slot < 3u; ++slot) {
                    const uint32_t tr = 0x00a00000u + slot * 0x00200000u + 0x00200000u - 64u + 44u;
                    const uint32_t magic = uint32_t(ddr[tr]) | (uint32_t(ddr[tr + 1]) << 8) |
                                           (uint32_t(ddr[tr + 2]) << 16) | (uint32_t(ddr[tr + 3]) << 24);
                    if (magic == 0x31495646u) cap_magic_seen = true;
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

    // Simulate dirty Agilex 5 PR flip-flop power-up state + stale GP toggle before slot reset.
    root.hdmi_pr_realcore_slot_c64__DOT__firmware__DOT__state = 2u;
    root.hdmi_pr_realcore_slot_c64__DOT__firmware__DOT__armed = 1u;
    root.hdmi_pr_realcore_slot_c64__DOT__firmware__DOT__begin_next = 3u;
    root.hdmi_pr_realcore_slot_c64__DOT__firmware__DOT__received = 0x40d00004u;
    root.hdmi_pr_realcore_slot_c64__DOT__firmware__DOT__acknowledged = 1u;
    root.hdmi_pr_realcore_slot_c64__DOT__firmware__DOT__forwarded = 1u;
    root.hdmi_pr_realcore_slot_c64__DOT__gp_mailbox__DOT__exec_reset = 0u;
    root.hdmi_pr_realcore_slot_c64__DOT__gp_mailbox__DOT__unit0_state = 3u;
    root.hdmi_pr_realcore_slot_c64__DOT__gp_mailbox__DOT__begin_next = 2u;
    root.hdmi_pr_realcore_slot_c64__DOT__gp_mailbox__DOT__active = 1u;
    root.hdmi_pr_realcore_slot_c64__DOT__gp_mailbox__DOT__media_frozen = 1u;
    root.hdmi_pr_realcore_slot_c64__DOT__gp_mailbox__DOT__acknowledged_toggle = 1u;
    root.hdmi_pr_realcore_slot_c64__DOT__gp_mailbox__DOT__response_error = 1u;
    root.hdmi_pr_realcore_slot_c64__DOT__gp_mailbox__DOT__response_data = 0x40d0u;
    top->gpo = 0x82000000u;
    run_sys_cycles(24);
    top->gpo = 0;
    top->reset = 0;
    run_sys_cycles(16);

    // 1. Check PR slot register ID 0xc0030007.
    top->pr_address = 0;
    top->pr_req = 1;
    bool got_id = false;
    for (int i = 0; i < 16; ++i) {
        run_sys_cycles(1);
        if (top->pr_rsp_valid) {
            if (top->pr_rsp_data != 0xc0030007u) fail("PR ID mismatch", tick);
            got_id = true;
            break;
        }
    }
    top->pr_req = 0;
    if (!got_id) fail("PR ID response missing", tick);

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
    if (gp(1, 7, 0) != 0x304fu) fail("capabilities mismatch (expected 0x304f)", tick);
    if (gp(1, 8, 0) != 0x0000u || gp(1, 14, 0) != 0x03c0u || gp(1, 15, 0) != 0x0700u)
        fail("build_id words mismatch", tick);

    // 3. Execution release refused before firmware upload.
    gp(2, 0, 1, true, 4);

    // 4. Firmware upload (36 KiB) + commit + release.
    if (gp(29, 0, 0) != 36864u) fail("firmware bytes low mismatch", tick);
    if (gp(29, 1, 0) != 0u) fail("firmware bytes high mismatch", tick);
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
    gp(2, 0, 1);

    // 5. Upload 174,848-byte D64 disk into BRAM unit 0 (using unaligned 7 + tail chunks).
    const uint32_t disk_crc = crc32(disk);
    gp(6, 0, disk.size() & 0xffffu);
    gp(6, 1, disk.size() >> 16);
    gp(6, 2, disk_crc & 0xffffu);
    gp(6, 3, disk_crc >> 16);
    for (size_t offset = 0, len = 7; offset < disk.size();
         offset += len, len = std::min<size_t>(512, disk.size() - offset)) {
        gp(7, 0, offset & 0xffffu);
        gp(7, 1, offset >> 16);
        gp(7, 2, len);
        for (size_t i = 0; i < len; i += 2) {
            const uint16_t lo = disk[offset + i];
            const uint16_t hi = (i + 1 < len) ? disk[offset + i + 1] : 0u;
            gp(8, static_cast<uint32_t>(i / 2), lo | (hi << 8));
        }
    }
    gp(9, 0, 0);
    if (gp(5, 5, 0) != 3u) fail("C64 disk state did not reach ready", tick);

    // 6. Wait for GCR track build from c64_pr_disk_store + FVI1 raw capture writes.
    bool medium_ready = false;
    for (uint64_t step_n = 0; step_n < 10000000ull; step_n += 10000ull) {
        run_sys_cycles(10000ull);
        if (root.hdmi_pr_realcore_slot_c64__DOT__machine__DOT__disk_medium__DOT__valid &&
            root.hdmi_pr_realcore_slot_c64__DOT__machine__DOT__disk_medium__DOT__id1 == 'F' &&
            root.hdmi_pr_realcore_slot_c64__DOT__machine__DOT__disk_medium__DOT__id2 == 'E') {
            medium_ready = true;
        }
        if (medium_ready && cap_magic_seen && cap_writes > 0) {
            break;
        }
    }
    if (!medium_ready || !cap_magic_seen || cap_writes == 0)
        fail("C64 PR capture checks incomplete", tick);

    std::printf("PASS c64_pr_slot cap_writes=%u FVI1=1 disk_medium=1\n", cap_writes);
    delete top;
    return 0;
}
'''
        with tempfile.TemporaryDirectory() as temp:
            work = Path(temp)
            explore.stage_c64_sources(work, work / 'out')
            c64_dir = work / 'fes_c64'
            diag_dir = work / 'diag'
            subprocess.run(
                [sys.executable, str(ROOT / 'cores/fes-c64/diagnostic/firmware.py'),
                 '--without-cartridges', '--output-dir', str(diag_dir)],
                check=True,
            )
            tb_path = work / 'c64_tb.cpp'
            tb_path.write_text(c64_tb, encoding='utf-8')
            subprocess.run(
                [
                    'verilator', *lint_config(), mailbox_reset_config(work), '--cc', '--exe', '--build', '-O2', '-Wall', '-Wno-DECLFILENAME',
                    '-Wno-PINCONNECTEMPTY', '-Wno-UNUSEDSIGNAL', '-Wno-UNUSEDPARAM',
                    '-Wno-WIDTHTRUNC', '-Wno-WIDTHEXPAND', '-Wno-BLKSEQ',
                    '-Wno-CASEINCOMPLETE', '-Wno-CASEX', '-Wno-CASEOVERLAP', '-Wno-SYNCASYNCNET',
                    f'-I{c64_dir}',
                    '-DFES_HPS_DDR_GUARD_RESET=1',
                    '--top-module', 'hdmi_pr_realcore_slot_c64',
                    '--Mdir', str(work / 'obj-c64'),
                    *(str(c64_dir / name) for name in (
                        'cpu6502.v', 'cpu6502_alu.v',
                        'c64_vic_graphics_pixels.sv', 'c64_vic_sprite_pixels.sv',
                        'c64_vic_collisions.sv', 'c64_vic_fetch.sv', 'c64_vic_sprite_fetch.sv',
                        'c64_vic.v',
                        'c64_sid_envelope.sv', 'c64_sid_oscillator.sv', 'c64_sid_wave_tables.sv',
                        'c64_sid_svf.sv', 'c64_sid.v',
                        'c64_cia.v', 'c64_via.v', 'c64_drive1541.sv', 'c64_gcr_read.v',
                        'c64_d64_medium.sv', 'c64_keyboard.v', 'c64_ram.v', 'c64_color_ram.v',
                        'fes_pr_computer_mailbox.v', 'fes_pr_firmware_upload.v', 'fes_c64_firmware_rom.v',
                        'c64_machine.sv', 'c64_pr_disk_store.v',
                        'fes_de25_raw_capture.v', 'fes_hps_ddr_guard.v',
                        'fes_de25_hps_window_capture.v',
                        'persona_c64_wrapper.v',
                    )),
                    str(tb_path),
                ],
                check=True, capture_output=True, text=True,
            )
            res = subprocess.run(
                [str(work / 'obj-c64' / 'Vhdmi_pr_realcore_slot_c64'),
                 str(diag_dir / 'firmware.bin')],
                capture_output=True, text=True, check=False,
            )
            self.assertEqual(res.returncode, 0, msg=res.stdout + res.stderr)
            self.assertIn('PASS c64_pr_slot', res.stdout)


if __name__ == "__main__":
    unittest.main()

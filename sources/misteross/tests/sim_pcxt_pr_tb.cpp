// SPDX-License-Identifier: GPL-2.0-or-later
// Verilator testbench for Stage B2 PC/XT PR persona (hdmi_pr_realcore_slot_pcxt).
// Models the 128-bit win_* HPS DDR window with multi-cycle read/write latency
// and waitrequest backpressure, uploads a 72 KiB x86 BIOS+font image via GP,
// releases the 8088, verifies DDR instruction fetch + RAM write + CGA 80x25 text
// video output, and confirms clean PR reset recovery.
#include "Vhdmi_pr_realcore_slot_pcxt.h"
#include "Vhdmi_pr_realcore_slot_pcxt___024root.h"
#include "verilated.h"
#include <array>
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <deque>
#include <vector>

[[noreturn]] static void fail(const char* msg, uint64_t cycle)
{
    std::fprintf(stderr, "FAIL[pcxt-pr] cycle=%llu: %s\n",
                 static_cast<unsigned long long>(cycle), msg);
    std::exit(1);
}

static uint32_t crc32(const std::vector<uint8_t>& bytes)
{
    uint32_t c = 0xffffffffu;
    for (uint8_t b : bytes) {
        c ^= b;
        for (int i = 0; i < 8; ++i)
            c = (c & 1u) ? (c >> 1) ^ 0xedb88320u : (c >> 1);
    }
    return c ^ 0xffffffffu;
}

static std::vector<uint8_t> build_firmware()
{
    // 64 KiB ROM + 4 KiB CGA font + 4 KiB MDA font = 73,728 bytes.
    std::vector<uint8_t> fw(73728, 0x00);

    // 0xFFFF0 (ROM offset 0xFFF0): JMP FAR F000:0000
    const uint8_t reset_vec[] = {0xea, 0x00, 0x00, 0x00, 0xf0};
    for (size_t i = 0; i < sizeof(reset_vec); ++i) fw[0xfff0u + i] = reset_vec[i];

    // 0xF0000 (ROM offset 0x0000): write 0x5A, 0xA5 to [0500h..0501h], program
    // CGA 80x25 CRTC registers + mode=09h + color=0Fh, write 'H' (0F) and 'I' (0E)
    // to B800:0000..0003, and spin.
    std::vector<uint8_t> code = {
        0x31, 0xc0,                   // xor ax, ax
        0x8e, 0xd8,                   // mov ds, ax
        0xc6, 0x06, 0x00, 0x05, 0x5a, // mov byte [0500h], 5Ah
        0xc6, 0x06, 0x01, 0x05, 0xa5, // mov byte [0501h], A5h
        0xba, 0xd4, 0x03,             // mov dx, 03D4h
    };
    const uint8_t crtc[][2] = {
        {0, 113}, {1, 80}, {2, 90}, {3, 10}, {4, 31},
        {5, 6},   {6, 25}, {7, 28}, {8, 0},  {9, 7},
    };
    for (const auto& r : crtc) {
        code.push_back(0xb0); code.push_back(r[0]); // mov al, idx
        code.push_back(0xee);                       // out dx, al
        code.push_back(0x42);                       // inc dx (03D5h)
        code.push_back(0xb0); code.push_back(r[1]); // mov al, val
        code.push_back(0xee);                       // out dx, al
        code.push_back(0x4a);                       // dec dx (03D4h)
    }
    const uint8_t post[] = {
        0xba, 0xd8, 0x03,                         // mov dx, 03D8h
        0xb0, 0x09,                               // mov al, 09h (80x25 text + video on)
        0xee,                                     // out dx, al
        0x42,                                     // inc dx (03D9h)
        0xb0, 0x0f,                               // mov al, 0Fh (border)
        0xee,                                     // out dx, al
        0xb8, 0x00, 0xb8,                         // mov ax, B800h
        0x8e, 0xc0,                               // mov es, ax
        0x26, 0xc7, 0x06, 0x00, 0x00, 0x48, 0x0f, // mov word es:[0000h], 0F48h ('H')
        0x26, 0xc7, 0x06, 0x02, 0x00, 0x49, 0x0e, // mov word es:[0002h], 0E49h ('I')
        0xeb, 0xfe,                               // jmp $
    };
    code.insert(code.end(), std::begin(post), std::end(post));
    for (size_t i = 0; i < code.size(); ++i) fw[i] = code[i];

    // Solid glyphs for 'H' (0x48) and 'I' (0x49) in the 4 KiB CGA font (0x10000).
    for (uint32_t ch : {0x48u, 0x49u}) {
        for (uint32_t row = 0; row < 16; ++row) {
            fw[0x10000u + ch * 16u + row] = 0xffu;
        }
    }
    return fw;
}

int main(int argc, char** argv)
{
    Verilated::commandArgs(argc, argv);
    const auto firmware = build_firmware();

    auto* top = new Vhdmi_pr_realcore_slot_pcxt;
    top->clk = 0;
    top->reset = 1;
    top->pixel_clk = 0;
    top->pixel_reset_n = 0;
    top->pr_req = 0;
    top->pr_address = 0;
    top->gpo = 0;
    top->win_grant_valid = 0;
    top->win_waitrequest = 1;
    top->win_readdata = {};
    top->win_readdatavalid = 0;
    top->win_writeresponsevalid = 0;
    top->eval();

    // 2 MiB HPS DDR window backing store (bytes 0..0x1FFFFF).
    std::vector<uint8_t> ddr(2u * 1024u * 1024u, 0);
    // Pre-seed BIOS warm-boot word 0040:0072 with nonzero to verify clear.
    ddr[0x00472] = 0x34u;
    ddr[0x00473] = 0x12u;

    struct Pending {
        bool is_write;
        uint32_t addr;
        uint32_t countdown;
        std::array<uint8_t, 16> wdata;
        uint16_t be;
    };
    std::deque<Pending> inflight;
    uint64_t next_sys = 0, next_pix = 0, sys_cycle = 0;
    bool prev_sys = false, prev_pix = false;
    bool video_active_seen = false, prev_de = false, prev_vs = false;
    uint64_t active_px = 0, lit_px = 0, completed_frames = 0, lit_in_done_frame = 0, lit_ever = 0;
    uint64_t ddr_reads = 0, ddr_writes = 0;

    auto step_tick = [&]() {
        if (next_sys <= next_pix) {
            next_sys += 5000;
            top->clk = !top->clk;
        } else {
            next_pix += 6734;
            top->pixel_clk = !top->pixel_clk;
        }
        top->eval();

        if (top->clk && !prev_sys) {
            ++sys_cycle;
            // Drive Avalon-MM slave responses and deterministic occasional waitrequest.
            top->win_readdatavalid = 0;
            top->win_writeresponsevalid = 0;
            top->win_readdata = {};

            if (!inflight.empty()) {
                if (inflight.front().countdown > 0) {
                    --inflight.front().countdown;
                } else {
                    const Pending p = inflight.front();
                    inflight.pop_front();
                    if (p.is_write) {
                        for (uint32_t i = 0; i < 16; ++i) {
                            if ((p.be >> i) & 1u) ddr[p.addr + i] = p.wdata[i];
                        }
                        top->win_writeresponsevalid = 1;
                    } else {
                        for (int w = 0; w < 4; ++w) {
                            uint32_t word = 0;
                            for (int b = 0; b < 4; ++b)
                                word |= static_cast<uint32_t>(ddr[p.addr + static_cast<uint32_t>(w * 4 + b)]) << (b * 8);
                            top->win_readdata[w] = word;
                        }
                        top->win_readdatavalid = 1;
                    }
                }
            }

            const bool stall = ((sys_cycle % 7u) == 3u) || !inflight.empty();
            top->win_waitrequest = stall ? 1 : 0;
            if (!stall && (top->win_read || top->win_write)) {
                if (top->win_read && top->win_write) fail("simultaneous win_read and win_write", sys_cycle);
                if (top->win_burstcount != 1u) fail("unexpected win_burstcount != 1", sys_cycle);
                const uint32_t addr = (top->win_address & ~0xfu);
                if (addr + 16u > ddr.size()) fail("win_address out of 2 MiB bench range", sys_cycle);
                Pending p{};
                p.is_write = top->win_write != 0;
                p.addr = addr;
                p.countdown = p.is_write ? 1u : 2u;
                p.be = static_cast<uint16_t>(top->win_byteenable & 0xffffu);
                if (p.is_write) {
                    ++ddr_writes;
                    for (int w = 0; w < 4; ++w) {
                        const uint32_t word = top->win_writedata[w];
                        for (int b = 0; b < 4; ++b)
                            p.wdata[static_cast<size_t>(w * 4 + b)] = static_cast<uint8_t>((word >> (b * 8)) & 0xffu);
                    }
                } else {
                    ++ddr_reads;
                }
                inflight.push_back(p);
            }
        }

        if (top->pixel_clk && !prev_pix) {
            if (top->video_active) video_active_seen = true;
            const uint32_t v = top->machine_video;
            const bool de = (v >> 24) & 1u;
            const bool vs = (v >> 26) & 1u;
            const uint32_t rgb = v & 0xffffffu;
            if (de) {
                ++active_px;
                if (rgb != 0u) { ++lit_px; ++lit_ever; }
            }
            if (vs && !prev_vs) {
                if (active_px == 1280u * 720u) {
                    ++completed_frames;
                    if (lit_px > lit_in_done_frame) lit_in_done_frame = lit_px;
                }
                active_px = 0;
                lit_px = 0;
            }
            prev_de = de;
            prev_vs = vs;
            (void)prev_de;
        }
        prev_sys = top->clk;
        prev_pix = top->pixel_clk;
    };

    auto run_sys = [&](uint64_t n) {
        const uint64_t target = sys_cycle + n;
        while (sys_cycle < target) step_tick();
    };

    auto read_pr = [&](uint8_t addr) -> uint32_t {
        top->pr_address = addr;
        top->pr_req = 1;
        run_sys(1);
        top->pr_req = 0;
        for (int i = 0; i < 16; ++i) {
            if (top->pr_rsp_valid) {
                const uint32_t val = top->pr_rsp_data;
                run_sys(1);
                return val;
            }
            run_sys(1);
        }
        fail("PR register read timed out", sys_cycle);
    };

    bool toggle = false;
    auto gp = [&](uint32_t op, uint32_t idx, uint32_t arg, bool expect_err = false, uint32_t err_code = 0) -> uint16_t {
        toggle = !toggle;
        top->gpo = (toggle ? 0x80000000u : 0u) | (op << 24) | (idx << 16) | (arg & 0xffffu);
        for (int i = 0; i < 8192; ++i) {
            run_sys(1);
            const uint32_t w = top->gpi;
            if ((w >> 24) == 0xf5 && (((w >> 23) & 1u) == static_cast<uint32_t>(toggle))) {
                const bool is_err = (w & 0x400000u) != 0;
                if (expect_err) {
                    if (!is_err || (w & 0xffffu) != err_code)
                        fail("expected GP error missing or mismatched", sys_cycle);
                    return static_cast<uint16_t>(w);
                }
                if (is_err) {
                    std::fprintf(stderr, "GP rejected op=%u idx=%u err=%u\n", op, idx, w & 0xffffu);
                    fail("unexpected GP error", sys_cycle);
                }
                return static_cast<uint16_t>(w);
            }
        }
        fail("GP exchange timed out", sys_cycle);
    };

    run_sys(24);
    top->reset = 0;
    top->pixel_reset_n = 1;
    run_sys(16);

    // 1. PR ID + initial idle state.
    if (read_pr(0) != 0xc0030008u) fail("PR ID mismatch (expected 0xc0030008)", sys_cycle);
    const uint32_t st0 = read_pr(1);
    if (!((st0 >> 9) & 1u)) fail("window_idle should be 1 before grant", sys_cycle);

    // 2. Assert win_grant_valid -> 0040:0072 must be cleared to 0000 and initialized asserted.
    top->win_grant_valid = 1;
    bool init_ok = false;
    for (int i = 0; i < 200; ++i) {
        run_sys(1);
        if ((read_pr(1) >> 8) & 1u) {
            init_ok = true;
            break;
        }
    }
    if (!init_ok) fail("memory initialized never asserted after win_grant_valid", sys_cycle);
    run_sys(8);
    if (ddr[0x00472] != 0u || ddr[0x00473] != 0u) fail("0040:0072 warm flag not cleared", sys_cycle);

    // 3. Probe GP identity and verify EXECUTION_RELEASE fails before firmware upload.
    if (gp(1, 0, 0) != 0x4546u) fail("identity magic mismatch", sys_cycle);
    gp(2, 0, 1, true, 4);

    // 4. Upload 73,728-byte firmware (64 KiB ROM + 4 KiB CGA + 4 KiB MDA font) + commit.
    if (gp(29, 0, 0) != (firmware.size() & 0xffffu) || gp(29, 1, 0) != (firmware.size() >> 16))
        fail("firmware upload size mismatch", sys_cycle);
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
    if (gp(29, 2, 0) != 2u) fail("firmware state not ready after commit", sys_cycle);
    for (int i = 0; i < 4096; ++i) {
        if ((read_pr(1) >> 7) & 1u) break;
        run_sys(1);
    }
    if (!((read_pr(1) >> 7) & 1u)) fail("firmware_loaded never asserted", sys_cycle);

    // Verify ROM bytes landed at DDR 0x0F0000..0x0FFFFF.
    for (size_t i = 0; i < 65536; ++i) {
        if (ddr[0x0f0000u + i] != firmware[i]) fail("DDR ROM byte mismatch", sys_cycle);
    }

    // 5. Release 8088 execution -> wait for RAM markers at [0500h..0501h] and lit CGA 720p frame.
    gp(2, 0, 1);
    bool ram_ok = false;
    for (uint64_t i = 0; i < 7000000ull; ++i) {
        run_sys(1);
        if (ddr[0x00500] == 0x5au && ddr[0x00501] == 0xa5u) ram_ok = true;
        if (ram_ok && video_active_seen && completed_frames >= 2 && lit_in_done_frame > 0) break;
    }
    if (!ram_ok) fail("8088 did not write 5A/A5 to DDR 0000:0500", sys_cycle);
    if (!video_active_seen) fail("video_active never asserted", sys_cycle);
    if (completed_frames < 2) fail("fewer than 2 complete 1280x720 frames observed", sys_cycle);
    if (lit_in_done_frame == 0) {
        auto* r = top->rootp;
        std::fprintf(stderr,
            "diag: frames=%llu st1=%08x capturing=%d bad=%d front_valid=%d sent=%d recv=%d hold_src=%d lit_ever=%llu\n",
            static_cast<unsigned long long>(completed_frames), read_pr(1),
            int(r->hdmi_pr_realcore_slot_pcxt__DOT__video__DOT__capturing),
            int(r->hdmi_pr_realcore_slot_pcxt__DOT__video__DOT__bad),
            int(r->hdmi_pr_realcore_slot_pcxt__DOT__video__DOT__front_valid),
            int(r->hdmi_pr_realcore_slot_pcxt__DOT__video__DOT__sent),
            int(r->hdmi_pr_realcore_slot_pcxt__DOT__video__DOT__received),
            int(r->hdmi_pr_realcore_slot_pcxt__DOT__video_hold_src),
            static_cast<unsigned long long>(lit_ever));
        fail("no lit CGA pixels observed in completed frame", sys_cycle);
    }

    // 6. Assert PR reset mid-run and confirm window_idle returns cleanly to 1.
    top->reset = 1;
    top->win_grant_valid = 0;
    bool idle_ok = false;
    for (int i = 0; i < 64; ++i) {
        run_sys(1);
        if (top->win_read == 0 && top->win_write == 0 && ((top->rootp->hdmi_pr_realcore_slot_pcxt__DOT__memory__DOT__state) == 0)) {
            idle_ok = true;
            break;
        }
    }
    if (!idle_ok || !inflight.empty()) {
        // Allow inflight response to drain cleanly within 16 clocks.
        for (int i = 0; i < 32; ++i) run_sys(1);
    }
    if (top->win_read || top->win_write || !inflight.empty())
        fail("Avalon-MM transactions did not drain cleanly on PR reset", sys_cycle);

    std::printf("PASS[pcxt-pr]: DDR r=%llu w=%llu, RAM [0500]=%02x %02x, frames=%llu lit_px=%llu\n",
                static_cast<unsigned long long>(ddr_reads),
                static_cast<unsigned long long>(ddr_writes),
                ddr[0x00500], ddr[0x00501],
                static_cast<unsigned long long>(completed_frames),
                static_cast<unsigned long long>(lit_in_done_frame));
    delete top;
    return 0;
}

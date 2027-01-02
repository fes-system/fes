// SPDX-License-Identifier: GPL-2.0-or-later
// Standalone Verilator unit bench for fes_holly_vram_window.sv.
#include "Vfes_holly_vram_window.h"
#include "verilated.h"

#include <cassert>
#include <cstdint>
#include <cstdio>
#include <cstring>
#include <vector>

namespace {

constexpr uint32_t kGrantBase = 0x80000000u;
constexpr uint32_t kVramBytes = 8u * 1024u * 1024u;

struct Rig {
    Vfes_holly_vram_window dut;
    std::vector<uint8_t> mem;
    uint32_t row_beats[4][4]{};
    bool rd_pending = false;
    int  rd_delay = 0;
    uint32_t rd_addr = 0;
    int  wr_resp_queue = 0;
    int  wr_resp_delay = 0;
    int  wait_stall = 0;
    uint64_t ticks = 0;
    int  retire_pulses = 0;

    Rig() : mem(kVramBytes, 0) {
        dut.clk = 0;
        dut.reset = 1;
        dut.grant_valid = 0;
        dut.grant_base = kGrantBase;
        dut.core_hold = 1;
        dut.pvr_mem_valid = 0;
        dut.pvr_mem_write = 0;
        dut.framebuffer_write = 0;
        dut.pvr_mem_address = 0;
        dut.pvr_mem_mask = 0;
        dut.pvr_mem_wdata = 0;
        for (int w = 0; w < 4; ++w) dut.framebuffer_row_beat[w] = 0;
        dut.framebuffer_last_lane = 0;
        dut.win_waitrequest = 0;
        for (int w = 0; w < 4; ++w) dut.win_readdata[w] = 0;
        dut.win_readdatavalid = 0;
        dut.win_writeresponsevalid = 0;
        for (int i = 0; i < 4; ++i) tick();
        dut.reset = 0;
        dut.grant_valid = 1;
        dut.core_hold = 0;
        for (int i = 0; i < 2; ++i) tick();
    }

    void tick() {
        dut.win_readdatavalid = 0;
        dut.win_writeresponsevalid = 0;
        dut.win_waitrequest = (wait_stall > 0) ? 1 : 0;
        if (wait_stall > 0) --wait_stall;
        if (wr_resp_queue > 0) {
            if (wr_resp_delay == 0) {
                dut.win_writeresponsevalid = 1;
                --wr_resp_queue;
                wr_resp_delay = 1;
            } else {
                --wr_resp_delay;
            }
        }

        if (rd_pending) {
            if (rd_delay == 0) {
                uint32_t off = (rd_addr - kGrantBase) & (kVramBytes - 16u);
                for (int w = 0; w < 4; ++w) {
                    uint32_t val = 0;
                    std::memcpy(&val, &mem[off + w * 4], 4);
                    dut.win_readdata[w] = val;
                }
                dut.win_readdatavalid = 1;
                rd_pending = false;
            } else {
                --rd_delay;
            }
        }
        dut.eval();

        // Check Holly invariants.
        if (dut.pvr_row_inflight) {
            assert(dut.framebuffer_write == 1);
            assert(dut.framebuffer_read == 0);
            assert(dut.pvr_mem_ready == 0);
        }
        if (dut.pvr_row_retire) {
            assert(dut.pvr_row_inflight == 1);
            ++retire_pulses;
        }
        if (dut.framebuffer_write && dut.pvr_mem_valid) {
            assert(dut.pvr_mem_ready == 0);
        }

        // Capture Avalon-MM commands on posedge clk.
        const bool do_wr = dut.win_write && !dut.win_waitrequest;
        const bool do_rd = dut.win_read && !dut.win_waitrequest;
        const uint32_t addr = dut.win_address;
        const uint16_t be = static_cast<uint16_t>(dut.win_byteenable);
        uint32_t wdata[4];
        for (int w = 0; w < 4; ++w) wdata[w] = dut.win_writedata[w];

        // Model 1-cycle registered framebuffer_row_beat from fes_holly_framebuffer.
        const bool fb_rd = dut.framebuffer_read != 0;
        const uint8_t fb_beat = dut.framebuffer_read_beat & 3u;

        dut.clk = 1;
        dut.eval();
        dut.clk = 0;
        dut.eval();
        ++ticks;

        if (do_wr) {
            assert(addr >= kGrantBase && addr < kGrantBase + kVramBytes);
            assert((addr & 15u) == 0u);
            uint32_t off = addr - kGrantBase;
            for (int b = 0; b < 16; ++b) {
                if (be & (1u << b)) {
                    mem[off + b] = static_cast<uint8_t>((wdata[b / 4] >> ((b % 4) * 8)) & 0xFFu);
                }
            }
            if (wr_resp_queue == 0) wr_resp_delay = 2;
            ++wr_resp_queue;
        }
        if (do_rd) {
            assert(addr >= kGrantBase && addr < kGrantBase + kVramBytes);
            assert((addr & 15u) == 0u);
            rd_pending = true;
            rd_delay = 1;
            rd_addr = addr;
        }
        if (fb_rd) {
            for (int w = 0; w < 4; ++w) dut.framebuffer_row_beat[w] = row_beats[fb_beat][w];
        }
    }

    void pvr_write(uint32_t addr, uint32_t val, uint8_t mask) {
        dut.pvr_mem_valid = 1;
        dut.pvr_mem_write = 1;
        dut.framebuffer_write = 0;
        dut.pvr_mem_address = addr;
        dut.pvr_mem_mask = mask;
        dut.pvr_mem_wdata = val;
        for (int i = 0; i < 64; ++i) {
            tick();
            if (dut.pvr_mem_ready) {
                dut.pvr_mem_valid = 0;
                dut.pvr_mem_write = 0;
                tick();
                return;
            }
        }
        assert(false && "pvr_write timeout");
    }

    uint32_t pvr_read(uint32_t addr) {
        dut.pvr_mem_valid = 1;
        dut.pvr_mem_write = 0;
        dut.framebuffer_write = 0;
        dut.pvr_mem_address = addr;
        dut.pvr_mem_mask = 0xFu;
        for (int i = 0; i < 64; ++i) {
            tick();
            if (dut.pvr_mem_ready) {
                uint32_t val = dut.pvr_mem_rdata;
                dut.pvr_mem_valid = 0;
                tick();
                return val;
            }
        }
        assert(false && "pvr_read timeout");
        return 0;
    }
};

} // namespace

int main(int argc, char **argv) {
    Verilated::commandArgs(argc, argv);
    Rig rig;

    // 1. Writes across all 4 lanes with partial byte masks + waitrequest stalls (linear 0x05xxxxxx).
    rig.wait_stall = 2;
    rig.pvr_write(0x05000100u, 0x11223344u, 0xFu);
    rig.pvr_write(0x05000104u, 0xAABBCCDDu, 0x3u); // low 2 bytes only
    rig.pvr_write(0x05000108u, 0x55667788u, 0xCu); // high 2 bytes only
    rig.pvr_write(0x0500010Cu, 0xDEADBEEFu, 0x1u); // byte 0 only

    // 2. Read miss + 3 consecutive cache hits on the same 16-byte line.
    uint32_t hits0 = rig.dut.cache_hits;
    uint32_t rd0 = rig.dut.rd_count;
    assert(rig.pvr_read(0x05000100u) == 0x11223344u);
    assert(rig.pvr_read(0x05000104u) == 0x0000CCDDu);
    assert(rig.pvr_read(0x05000108u) == 0x55660000u);
    assert(rig.pvr_read(0x0500010Cu) == 0x000000EFu);
    assert(rig.dut.rd_count == rd0 + 1u);
    assert(rig.dut.cache_hits == hits0 + 3u);

    // 3. Write invalidation of cached line.
    rig.pvr_write(0x05000104u, 0xCAFEBABEu, 0xFu);
    assert(rig.pvr_read(0x05000104u) == 0xCAFEBABEu);
    assert(rig.dut.rd_count == rd0 + 2u);

    // 4. 8 MiB address wrap.
    rig.pvr_write(0x05800100u, 0x01020304u, 0xFu);
    assert(rig.pvr_read(0x05000100u) == 0x01020304u);

    // 5. 256-bit interleaved texture line read (0x04xxxxxx <-> linear 0x05xxxxxx banks).
    for (uint32_t i = 0; i < 4u; ++i) {
        // Bank 0 (even words 0,2,4,6) at linear 0x001000 + i*4.
        rig.pvr_write(0x05001000u + i * 4u, 0x70000000u + (i * 2u) * 0x1111u, 0xFu);
        // Bank 1 (odd words 1,3,5,7) at linear 0x401000 + i*4.
        rig.pvr_write(0x05401000u + i * 4u, 0x70000000u + (i * 2u + 1u) * 0x1111u, 0xFu);
    }
    uint32_t tval = rig.pvr_read(0x0400200Cu); // bank 6'h08 << 23 | 0x200C (word 3 = bank 1 word 1)
    assert(tval == (0x70000000u + 3u * 0x1111u));
    for (uint32_t w = 0; w < 8u; ++w) {
        assert(rig.dut.texture_line[w] == (0x70000000u + w * 0x1111u));
    }
    // Check linear <-> interleaved equivalence (0x05000004 <-> 0x04000008, 0x05400000 <-> 0x04000004).
    rig.pvr_write(0x05000004u, 0x12345678u, 0xFu);
    rig.pvr_write(0x05400000u, 0x9ABCDEF0u, 0xFu);
    assert(rig.pvr_read(0x04000008u) == 0x12345678u);
    assert(rig.pvr_read(0x04000004u) == 0x9ABCDEF0u);

    // Wait for delayed write responses to finish and confirm drained transitions 0 -> 1.
    while (rig.wr_resp_queue > 0) {
        rig.tick();
    }
    for (int i = 0; i < 4; ++i) rig.tick();
    assert(rig.dut.drained == 1);

    // Confirm a pending scalar write holds drained == 0 until win_writeresponsevalid arrives.
    rig.pvr_write(0x05000200u, 0xCAFE0001u, 0xFu);
    assert(rig.dut.drained == 0);
    while (rig.wr_resp_queue > 0) rig.tick();
    for (int i = 0; i < 4; ++i) rig.tick();
    assert(rig.dut.drained == 1);

    // 6. Framebuffer tile-row write spanning 2 beats (unaligned start, trimmed edge bytes).
    for (int b = 0; b < 4; ++b) {
        for (int w = 0; w < 4; ++w) {
            rig.row_beats[b][w] = 0xB0000000u | (static_cast<uint32_t>(b) << 20) | (static_cast<uint32_t>(w) << 8) | 0x5Au;
        }
    }
    // Start at offset 0x0020000E (beat 0 lane 7), end at lane 10 (beat 1 lane 2).
    // trim = 2'b11 -> drop first byte of offset 0x0020000E and last byte of lane 10 (0x00200015).
    rig.retire_pulses = 0;
    std::memset(&rig.mem[0x00200000u], 0xEE, 0x40);
    rig.dut.pvr_mem_valid = 1;
    rig.dut.pvr_mem_write = 1;
    rig.dut.framebuffer_write = 1;
    rig.dut.pvr_mem_address = 0x0520000Eu;
    rig.dut.pvr_mem_mask = 0x3u;
    rig.dut.framebuffer_last_lane = 10u;
    bool retired = false;
    for (int i = 0; i < 64 && !retired; ++i) {
        rig.tick();
        if (rig.dut.pvr_row_retire) retired = true;
    }
    rig.tick(); // clock the retire edge before dropping framebuffer_write
    rig.dut.pvr_mem_valid = 0;
    rig.dut.framebuffer_write = 0;
    rig.dut.pvr_mem_write = 0;
    rig.tick();
    assert(retired && rig.retire_pulses == 1 && rig.dut.row_count == 1);
    assert(rig.mem[0x0020000Du] == 0xEEu); // untouched before start
    assert(rig.mem[0x0020000Eu] == 0xEEu); // trimmed first byte
    assert(rig.mem[0x0020000Fu] == 0xB0u); // upper byte of beat 0 word 3 (0xB000035A)
    assert(rig.mem[0x00200010u] == 0x5Au); // beat 1 word 0 byte 0
    assert(rig.mem[0x00200014u] == 0x5Au); // beat 1 lane 10 byte 0
    assert(rig.mem[0x00200015u] == 0xEEu); // trimmed last byte
    assert(rig.mem[0x00200016u] == 0xEEu); // untouched after end

    // 7. core_hold / !grant_valid drain safety.
    while (rig.wr_resp_queue > 0) rig.tick();
    for (int i = 0; i < 4; ++i) rig.tick();
    rig.dut.core_hold = 1;
    rig.dut.pvr_mem_valid = 1;
    rig.dut.pvr_mem_write = 0;
    rig.dut.pvr_mem_address = 0x0A000100u;
    rig.tick();
    assert(rig.dut.pvr_mem_ready == 0 && rig.dut.drained == 1);
    rig.dut.core_hold = 0;
    rig.dut.grant_valid = 0;
    rig.tick();
    assert(rig.dut.pvr_mem_ready == 0 && rig.dut.drained == 1);

    std::printf("HOLLY_VRAM_WINDOW_TB PASS (ticks=%llu rd=%u wr=%u rows=%u cache_hits=%u)\n",
                (unsigned long long)rig.ticks, rig.dut.rd_count, rig.dut.wr_count,
                rig.dut.row_count, rig.dut.cache_hits);
    return 0;
}

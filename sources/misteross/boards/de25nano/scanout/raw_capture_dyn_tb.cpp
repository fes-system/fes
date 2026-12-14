// SPDX-License-Identifier: GPL-2.0-or-later
// Standalone Verilator harness for fes_de25_raw_capture_dyn + fes_de25_hps_window_capture.
// Tests dynamic mode switches across slots 0..2 (CGA 640x200, MDA 720x350 Green P39,
// Hercules 720x348 Amber P3), dynamic palettes anchored to active_meta, 4 KiB
// burst splitting, waitrequest backpressure, and RAST beacon writes.
#include "Vraw_capture_dyn_top.h"
#include "verilated.h"

#include <cstdint>
#include <cstring>
#include <deque>
#include <iostream>
#include <sstream>
#include <stdexcept>
#include <string>
#include <vector>

namespace {

constexpr std::uint32_t kGrantBase = 0x28000000u;
constexpr std::uint32_t kCaptureOffset = 0x00A00000u;
constexpr std::uint32_t kSlotBytes = 0x00200000u;
constexpr std::uint32_t kStrideBytes = 800u;
constexpr std::uint32_t kPaletteOffset = 0x001FF800u;
constexpr std::uint32_t kTrailerOffset = 0x001FFFC0u;
constexpr std::uint32_t kFvi1Magic = 0x31495646u;
constexpr std::uint32_t kRastMagic = 0x52415354u;

void require(bool cond, const std::string& msg) {
    if (!cond) throw std::runtime_error(msg);
}

void equal(std::uint64_t actual, std::uint64_t expected, const std::string& msg) {
    if (actual == expected) return;
    std::ostringstream ss;
    ss << msg << ": got 0x" << std::hex << actual << ", expected 0x" << expected;
    throw std::runtime_error(ss.str());
}

std::uint32_t pcxt_palette(unsigned idx, unsigned meta) {
    const unsigned mode = (meta >> 2) & 0x3u;
    const unsigned tint = meta & 0x3u;
    if (mode == 0u) {
        const std::uint32_t r = ((idx & 4u) ? 0xAAu : 0u) + ((idx & 8u) ? 0x55u : 0u);
        std::uint32_t g = ((idx & 2u) ? 0xAAu : 0u) + ((idx & 8u) ? 0x55u : 0u);
        if (idx == 6u) g = 0x55u;
        const std::uint32_t b = ((idx & 1u) ? 0xAAu : 0u) + ((idx & 8u) ? 0x55u : 0u);
        return (r << 16) | (g << 8) | b;
    }
    if (idx == 0u) return 0u;
    const bool hi = (idx & 8u) != 0;
    if (tint == 1u) return hi ? 0x0055FF55u : 0x0000AA00u;
    if (tint == 2u) return hi ? 0x00FFBB33u : 0x00CC7700u;
    return hi ? 0x00FFFFFFu : 0x00AAAAAAu;
}

struct TestHarness {
    Vraw_capture_dyn_top dut{};
    std::vector<std::uint8_t> ddr;
    bool in_burst = false;
    std::uint32_t burst_addr = 0;
    unsigned burst_rem = 0;
    std::deque<unsigned> pending_wr_resp_countdown;
    unsigned total_bursts = 0;
    unsigned cycles = 0;

    TestHarness() : ddr(8u * 1024u * 1024u, 0xAAu) {
        dut.reset_n = 0;
        dut.hold = 1;
        dut.grant_valid = 0;
        dut.grant_base = kGrantBase;
        dut.fault_clear = 0;
        dut.line_we = 0;
        dut.line_y = 0;
        dut.line_beat = 0;
        for (int i = 0; i < 4; ++i) dut.line_data[i] = 0;
        dut.frame_done = 0;
        dut.frame_width = 0;
        dut.frame_height = 0;
        dut.frame_beats = 0;
        dut.frame_meta = 0;
        dut.beacon_valid = 0;
        dut.beacon_word = 0;
        dut.clocks = 0;
        dut.win_waitrequest = 0;
        dut.win_writeresponsevalid = 0;
    }

    std::uint32_t read32(unsigned slot, std::uint32_t slot_off) const {
        const std::size_t off = kCaptureOffset + slot * kSlotBytes + slot_off;
        require(off + 4 <= kCaptureOffset + ddr.size(), "read32 out of bounds");
        std::uint32_t val = 0;
        std::memcpy(&val, &ddr[off - kCaptureOffset], 4);
        return val;
    }

    std::uint8_t read8(unsigned slot, std::uint32_t slot_off) const {
        const std::size_t off = kCaptureOffset + slot * kSlotBytes + slot_off;
        require(off < kCaptureOffset + ddr.size(), "read8 out of bounds");
        return ddr[off - kCaptureOffset];
    }

    void update_palette() {
        const unsigned base = dut.pal_beat * 4u;
        const unsigned meta = dut.active_meta;
        for (int i = 0; i < 4; ++i) {
            dut.pal_data[i] = pcxt_palette((base + i) & 0xFu, meta);
        }
    }

    void step(bool waitrequest = false) {
        dut.win_waitrequest = waitrequest ? 1 : 0;
        update_palette();
        dut.clk = 0;
        dut.eval();
        update_palette();

        if (dut.win_write && !waitrequest) {
            require(dut.win_read == 0, "capture bridge must never assert win_read");
            const std::uint32_t addr = dut.win_address;
            require(addr >= kGrantBase + kCaptureOffset &&
                    addr < kGrantBase + kCaptureOffset + ddr.size(),
                    "win_address outside capture DDR region");
            const std::uint32_t rel = addr - kGrantBase - kCaptureOffset;
            if (!in_burst) {
                require(dut.win_burstcount >= 1 && dut.win_burstcount <= 128, "invalid burstcount");
                const std::uint32_t page_end = (addr & ~0xFFFu) + 0x1000u;
                require(addr + dut.win_burstcount * 16u <= page_end,
                        "write burst crossed a 4 KiB boundary");
                in_burst = true;
                burst_addr = rel;
                burst_rem = dut.win_burstcount;
                total_bursts++;
            } else {
                burst_addr += 16u;
            }
            const std::uint16_t be = dut.win_byteenable;
            for (int b = 0; b < 16; ++b) {
                if ((be >> b) & 1u) {
                    const std::uint32_t w = dut.win_writedata[b / 4];
                    ddr[burst_addr + b] = static_cast<std::uint8_t>((w >> ((b % 4) * 8)) & 0xFFu);
                }
            }
            if (--burst_rem == 0) {
                in_burst = false;
                pending_wr_resp_countdown.push_back(2u);
            }
        }

        if (!pending_wr_resp_countdown.empty() && pending_wr_resp_countdown.front() == 0) {
            dut.win_writeresponsevalid = 1;
            pending_wr_resp_countdown.pop_front();
        } else {
            dut.win_writeresponsevalid = 0;
        }
        for (auto& c : pending_wr_resp_countdown) {
            if (c > 0) --c;
        }

        dut.clk = 1;
        dut.eval();
        dut.clocks = dut.clocks + 1;
        cycles++;
    }

    void drive_line(unsigned y, unsigned width, unsigned beats, unsigned meta, std::uint8_t seed,
                    bool stall_ddr = false) {
        dut.frame_width = width;
        dut.frame_height = (meta >> 2) == 0 ? 200u : ((meta >> 2) == 2 ? 348u : 350u);
        dut.frame_beats = beats;
        dut.frame_meta = meta;
        for (unsigned beat = 0; beat < beats; ++beat) {
            dut.line_we = 1;
            dut.line_y = y;
            dut.line_beat = beat;
            for (int w = 0; w < 4; ++w) {
                std::uint32_t word = 0;
                for (int b = 0; b < 4; ++b) {
                    const unsigned px = beat * 16 + w * 4 + b;
                    const std::uint8_t idx = static_cast<std::uint8_t>((seed + y + px) & 0xFu);
                    word |= static_cast<std::uint32_t>(idx) << (b * 8);
                }
                dut.line_data[w] = word;
            }
            step(stall_ddr);
        }
        dut.line_we = 0;
        for (int c = 0; c < 64; ++c) {
            step(stall_ddr || ((c % 7) == 0));
        }
    }

    void send_frame(unsigned width, unsigned height, unsigned beats, unsigned meta, std::uint8_t seed,
                    bool inject_beacon = false) {
        dut.frame_width = width;
        dut.frame_height = height;
        dut.frame_beats = beats;
        dut.frame_meta = meta;
        for (unsigned y = 0; y < height; ++y) {
            if (inject_beacon && y == height / 2u) {
                dut.beacon_valid = 1;
                dut.beacon_word = (9u << 10) | 160u;
                step();
                dut.beacon_valid = 0;
            }
            drive_line(y, width, beats, meta, seed);
        }
        dut.frame_done = 1;
        step();
        dut.frame_done = 0;
        for (int c = 0; c < 140; ++c) step();
    }
};

} // namespace

int main(int argc, char** argv) {
    Verilated::commandArgs(argc, argv);
    TestHarness tb;

    for (int i = 0; i < 6; ++i) tb.step();
    tb.dut.reset_n = 1;
    tb.dut.grant_valid = 1;
    tb.dut.hold = 0;
    for (int i = 0; i < 60; ++i) tb.step();

    // Frame 1 (slot 0, seq=1): CGA 640x200 (40 beats/line), meta=0, with RAST beacon.
    tb.send_frame(640u, 200u, 40u, 0x0u, 3u, true);
    require(tb.dut.window_idle == 1, "window should settle idle after CGA frame");
    equal(tb.read32(0, kTrailerOffset + 0), 1u, "CGA seq");
    equal(tb.read32(0, kTrailerOffset + 4), (200u << 16) | 640u, "CGA dims");
    equal(tb.read32(0, kTrailerOffset + 16), kFvi1Magic, "CGA trailer[4]");
    equal(tb.read32(0, kTrailerOffset + 24), 1u, "CGA progress token");
    equal(tb.read32(0, kTrailerOffset + 28), (1u << 31) | (1u << 30) | (200u << 20) | (640u << 10) | 200u, "CGA progress hi");
    equal(tb.read32(0, kTrailerOffset + 32), (9u << 10) | 160u, "slot 0 RAST beacon word");
    equal(tb.read32(0, kTrailerOffset + 36), kRastMagic, "slot 0 RAST magic");
    equal(tb.read32(0, kTrailerOffset + 40), 1u, "CGA fmt token");
    equal(tb.read32(0, kTrailerOffset + 44), kFvi1Magic, "CGA fmt magic");
    equal(tb.read32(0, kPaletteOffset + 6u * 4u), 0x00AA5500u, "CGA brown index 6");
    equal(tb.read32(0, kPaletteOffset + 15u * 4u), 0x00FFFFFFu, "CGA bright white");
    equal(tb.read8(0, 199u * kStrideBytes + 639u), (3u + 199u + 639u) & 0xFu, "CGA bottom-right pixel");

    // Frame 2 (slot 1, seq=2): MDA 720x350 (45 beats/line), meta=(1<<2)|1 (Green P39).
    tb.send_frame(720u, 350u, 45u, (1u << 2) | 1u, 5u);
    require(tb.dut.window_idle == 1, "window should settle idle after MDA frame");
    equal(tb.read32(1, kTrailerOffset + 0), 2u, "MDA seq");
    equal(tb.read32(1, kTrailerOffset + 4), (350u << 16) | 720u, "MDA dims");
    equal(tb.read32(1, kTrailerOffset + 44), kFvi1Magic, "MDA fmt magic");
    equal(tb.read32(1, kPaletteOffset + 7u * 4u), 0x0000AA00u, "MDA Green P39 normal");
    equal(tb.read32(1, kPaletteOffset + 15u * 4u), 0x0055FF55u, "MDA Green P39 bright");
    equal(tb.read8(1, 349u * kStrideBytes + 719u), (5u + 349u + 719u) & 0xFu, "MDA bottom-right pixel");

    // Frame 3 (slot 2, seq=3): Hercules 720x348 (45 beats/line), meta=(2<<2)|2 (Amber P3).
    tb.send_frame(720u, 348u, 45u, (2u << 2) | 2u, 9u);
    require(tb.dut.window_idle == 1, "window should settle idle after Hercules frame");
    equal(tb.read32(2, kTrailerOffset + 0), 3u, "Hercules seq");
    equal(tb.read32(2, kTrailerOffset + 4), (348u << 16) | 720u, "Hercules dims");
    equal(tb.read32(2, kTrailerOffset + 44), kFvi1Magic, "Hercules fmt magic");
    equal(tb.read32(2, kPaletteOffset + 7u * 4u), 0x00CC7700u, "Hercules Amber P3 normal");
    equal(tb.read32(2, kPaletteOffset + 15u * 4u), 0x00FFBB33u, "Hercules Amber P3 bright");
    equal(tb.read8(2, 347u * kStrideBytes + 719u), (9u + 347u + 719u) & 0xFu, "Hercules bottom-right pixel");
    equal(tb.read32(0, kTrailerOffset + 36), kRastMagic, "slot 0 RAST beacon preserved");

    // Frame 4 (slot 0, seq=4): CGA 640x200 aborted mid-frame by sustained DDR
    // backpressure so bank_in_use fires after SOF + stripe progress have been published.
    tb.dut.frame_width = 640u;
    tb.dut.frame_height = 200u;
    tb.dut.frame_beats = 40u;
    tb.dut.frame_meta = 0x0u;
    for (unsigned y = 0; y < 24u; ++y) {
        tb.drive_line(y, 640u, 40u, 0x0u, 11u, y >= 18u);
    }
    tb.dut.frame_done = 1;
    tb.step();
    tb.dut.frame_done = 0;
    for (int c = 0; c < 200; ++c) tb.step();
    require(tb.dut.window_idle == 1, "window should settle idle after aborted CGA frame");
    equal(tb.read32(0, kTrailerOffset + 0), 0u, "aborted slot 0 seq cleared");
    equal(tb.read32(0, kTrailerOffset + 24), 0u, "aborted slot 0 progress token invalidated");
    equal(tb.read32(0, kTrailerOffset + 28), 0u, "aborted slot 0 progress hi invalidated");
    equal(tb.read32(0, kTrailerOffset + 40), 0u, "aborted slot 0 fmt token invalidated");
    equal(tb.read32(0, kTrailerOffset + 44), 0u, "aborted slot 0 fmt magic invalidated");
    equal(tb.read32(0, kTrailerOffset + 36), kRastMagic, "slot 0 RAST beacon preserved across abort");

    // Frame 5 (slot 1, seq=5): same-mode retry must receive a fresh slot and progress token.
    tb.send_frame(640u, 200u, 40u, 0x0u, 13u);
    require(tb.dut.window_idle == 1, "window should settle idle after CGA retry");
    equal(tb.read32(1, kTrailerOffset + 0), 5u, "retry CGA seq advances past aborted seq 4");
    equal(tb.read32(1, kTrailerOffset + 4), (200u << 16) | 640u, "retry CGA dims");
    equal(tb.read32(1, kTrailerOffset + 24), 5u, "retry CGA progress token");
    equal(tb.read32(1, kTrailerOffset + 40), 5u, "retry CGA fmt token");
    equal(tb.read8(1, 199u * kStrideBytes + 639u), (13u + 199u + 639u) & 0xFu, "retry CGA pixel");

    std::cout << "raw-capture-dyn PASS: " << tb.total_bursts << " bursts across 5 mode-switched/abort-retry frames in "
              << tb.cycles << " cycles\n";
    return 0;
}

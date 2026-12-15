// SPDX-License-Identifier: GPL-2.0-or-later
// Standalone Verilator harness for fes_de25_raw_capture + fes_de25_hps_window_capture.
// Tests two full 320x240 FVI1 frames, palette/trailer/progress/RAST beacon writes,
// 4 KiB burst boundary splitting, ungranted write fault + fault_clear, and
// synchronous hold -> window_idle drain.
#include "Vraw_capture_top.h"
#include "verilated.h"

#include <array>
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

struct TestHarness {
    Vraw_capture_top dut{};
    // Model 3 capture slots x 2 MiB + base grant window backing store (8 MiB starting at +0x00A00000).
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
        for (int i = 0; i < 4; ++i) {
            const unsigned idx = (base + i) & 0xFu;
            // BGRX8888: 0x00RRGGBB where R = idx[1]?lvl:0, G = idx[2]?lvl:0, B = idx[0]?lvl:0.
            const std::uint32_t lvl = (idx & 8u) ? 0xFFu : 0xCDu;
            const std::uint32_t r = (idx & 2u) ? lvl : 0u;
            const std::uint32_t g = (idx & 4u) ? lvl : 0u;
            const std::uint32_t b = (idx & 1u) ? lvl : 0u;
            dut.pal_data[i] = (r << 16) | (g << 8) | b;
        }
    }

    void step(bool waitrequest = false) {
        dut.win_waitrequest = waitrequest ? 1 : 0;
        update_palette();
        dut.clk = 0;
        dut.eval();
        update_palette();

        // Check combinational win_write before posedge.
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

        // Drive write response from countdown queue.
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

    void drive_line(unsigned y, std::uint8_t seed) {
        for (unsigned beat = 0; beat < 20; ++beat) {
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
            step();
        }
        dut.line_we = 0;
        // Simulate real scanline cadence headroom (~120 cycles between lines, occasional backpressure).
        for (int c = 0; c < 60; ++c) {
            step((c % 7) == 0);
        }
    }

    void send_frame(std::uint8_t seed) {
        for (unsigned y = 0; y < 240; ++y) {
            drive_line(y, seed);
        }
        dut.frame_done = 1;
        step();
        dut.frame_done = 0;
        for (int c = 0; c < 120; ++c) step();
    }
};

} // namespace

int main(int argc, char** argv) {
    Verilated::commandArgs(argc, argv);
    TestHarness tb;

    // 1. Reset sequence.
    for (int i = 0; i < 6; ++i) tb.step();
    tb.dut.reset_n = 1;
    tb.dut.grant_valid = 1;
    tb.dut.hold = 0;
    for (int i = 0; i < 60; ++i) tb.step();

    // Verify all 3 slot trailers initialized cleanly to seq=0.
    for (unsigned s = 0; s < 3; ++s) {
        equal(tb.read32(s, kTrailerOffset + 0), 0u, "init trailer seq");
        equal(tb.read32(s, kTrailerOffset + 44), 0u, "init trailer+5 fmt");
    }

    // 2. Frame 1 (slot 0, seq=1) with an asynchronous raster beacon injected mid-frame.
    for (unsigned y = 0; y < 120; ++y) tb.drive_line(y, 3u);
    tb.dut.beacon_valid = 1;
    tb.dut.beacon_word = (42u << 10) | 128u;
    tb.step();
    tb.dut.beacon_valid = 0;
    for (unsigned y = 120; y < 240; ++y) tb.drive_line(y, 3u);
    tb.dut.frame_done = 1;
    tb.step();
    tb.dut.frame_done = 0;
    for (int i = 0; i < 150; ++i) tb.step();
    require(tb.dut.window_idle == 1, "window should become idle after frame 1 commit");

    // Check slot 0 trailer, format, progress, beacon, palette, and pixel bytes.
    equal(tb.read32(0, kTrailerOffset + 0), 1u, "frame 1 seq");
    equal(tb.read32(0, kTrailerOffset + 4), (240u << 16) | 320u, "frame 1 dims");
    equal(tb.read32(0, kTrailerOffset + 16), kFvi1Magic, "frame 1 trailer[4] FVI1");
    equal(tb.read32(0, kTrailerOffset + 24), 1u, "frame 1 progress token");
    equal(tb.read32(0, kTrailerOffset + 28), (1u << 31) | (1u << 30) | (240u << 20) | (320u << 10) | 240u, "frame 1 progress hi");
    equal(tb.read32(0, kTrailerOffset + 32), (42u << 10) | 128u, "slot 0 RAST beacon word");
    equal(tb.read32(0, kTrailerOffset + 36), kRastMagic, "slot 0 RAST magic");
    equal(tb.read32(0, kTrailerOffset + 40), 1u, "frame 1 format token");
    equal(tb.read32(0, kTrailerOffset + 44), kFvi1Magic, "frame 1 format magic");
    equal(tb.read32(0, kPaletteOffset + 0), 0x00000000u, "palette[0] black");
    equal(tb.read32(0, kPaletteOffset + 15 * 4), 0x00FFFFFFu, "palette[15] bright white");
    for (unsigned y : {0u, 17u, 239u}) {
        for (unsigned x : {0u, 159u, 319u}) {
            equal(tb.read8(0, y * kStrideBytes + x), (3u + y + x) & 0xFu, "frame 1 pixel");
        }
    }

    // 3. Frame 2 (slot 1, seq=2) + verify slot 0 beacon stays intact.
    tb.send_frame(7u);
    require(tb.dut.window_idle == 1, "window should become idle after frame 2 commit");
    equal(tb.read32(1, kTrailerOffset + 0), 2u, "frame 2 seq");
    equal(tb.read32(1, kTrailerOffset + 44), kFvi1Magic, "frame 2 format magic");
    equal(tb.read8(1, 200u * kStrideBytes + 300u), (7u + 200u + 300u) & 0xFu, "frame 2 pixel");
    equal(tb.read32(0, kTrailerOffset + 36), kRastMagic, "slot 0 RAST beacon preserved across slot 1 frame");

    // 4. Synchronous hold -> drain check.
    tb.dut.hold = 1;
    for (int i = 0; i < 20; ++i) tb.step();
    require(tb.dut.window_idle == 1, "window_idle must hold when drained");
    tb.dut.hold = 0;
    for (int i = 0; i < 10; ++i) tb.step();

    // 5. Ungranted write fault + fault_clear test on capture boundary.
    tb.dut.grant_valid = 0;
    tb.dut.beacon_valid = 1;
    tb.dut.beacon_word = 0x1234u;
    tb.step();
    tb.dut.beacon_valid = 0;
    for (int i = 0; i < 16; ++i) tb.step();
    equal(tb.dut.fault_port, 1u, "fault_port must flag port 0");
    equal(tb.dut.fault_no_grant, 1u, "fault_no_grant must assert when ungranted");
    equal(tb.dut.fault_outside, 0u, "fault_outside must stay 0");
    tb.dut.grant_valid = 1;
    tb.dut.fault_clear = 1;
    tb.step();
    tb.dut.fault_clear = 0;
    for (int i = 0; i < 8; ++i) tb.step();
    equal(tb.dut.fault_port, 0u, "fault_port cleared");
    equal(tb.dut.fault_no_grant, 0u, "fault_no_grant cleared");

    // 6. Ping-pong line-buffer bank-in-use overwrite hazard under DDR backpressure:
    // Test 4's hold pulse asserted p0_reset (resetting slot=0, seq=1, and clearing trailers).
    // Drain into idle, poison slot 0 line 0 tail byte, drive line 0 into ST_LINE_BURST
    // (active_buf == 0, freeing line_q_valid[0]), stall win_waitrequest while line 1 fills
    // line_q_valid[1] (bank 1) and line 2 (bank 0) arrives. Line 2 must NOT overwrite bank 0
    // while DDR still reads line 0; the pressured frame must drop cleanly without corrupting
    // committed DDR or advancing seq, and the following unpressured frame must commit cleanly.
    for (int i = 0; i < 40 && !tb.dut.window_idle; ++i) tb.step(false);
    require(tb.dut.window_idle == 1, "window should settle idle before bank-in-use test");
    tb.ddr[0u * kStrideBytes + 319u] = 0xAAu;

    auto drive_line_beats = [&](unsigned y, std::uint8_t seed, bool waitrequest) {
        for (unsigned beat = 0; beat < 20; ++beat) {
            tb.dut.line_we = 1;
            tb.dut.line_y = y;
            tb.dut.line_beat = beat;
            for (int w = 0; w < 4; ++w) {
                std::uint32_t word = 0;
                for (int b = 0; b < 4; ++b) {
                    const unsigned px = beat * 16 + w * 4 + b;
                    const std::uint8_t idx = static_cast<std::uint8_t>((seed + y + px) & 0xFu);
                    word |= static_cast<std::uint32_t>(idx) << (b * 8);
                }
                tb.dut.line_data[w] = word;
            }
            tb.step(waitrequest);
        }
        tb.dut.line_we = 0;
    };

    drive_line_beats(0u, 11u, false);
    // Advance until line 0's DDR burst to slot 0 starts (after SOF + 64-beat palette burst),
    // leaving active_buf==0 and line_q_valid[0] free when waitrequest stalls DDR.
    for (int i = 0;
         i < 160 && !(tb.dut.win_write && tb.dut.win_address == kGrantBase + kCaptureOffset &&
                      tb.dut.win_burstcount == 20u);
         ++i) {
        tb.step(false);
    }
    require(tb.dut.win_write && tb.dut.win_address == kGrantBase + kCaptureOffset &&
                tb.dut.win_burstcount == 20u,
            "expected line 0 DDR burst in flight before bank-in-use stall");
    // Stall DDR across line 1 (queued into bank 1) and line 2 (bank 0 hazard).
    drive_line_beats(1u, 11u, true);
    for (int i = 0; i < 8; ++i) tb.step(true);
    drive_line_beats(2u, 11u, true);
    // Finish remaining scanlines under normal cadence while DDR drains lines 0 and 1.
    for (unsigned y = 3u; y < 240u; ++y) {
        tb.drive_line(y, 11u);
    }
    tb.dut.frame_done = 1;
    tb.step();
    tb.dut.frame_done = 0;
    for (int i = 0; i < 150; ++i) tb.step();
    require(tb.dut.window_idle == 1, "window should return idle after dropped hazard frame");
    // Line 0 tail pixel must keep seed 11 + y=0 (never overwritten by y=2).
    equal(tb.read8(0, 0u * kStrideBytes + 319u), (11u + 0u + 319u) & 0xFu,
          "line 0 bank 0 tail preserved under backpressure");
    // Aborted frame already touched slot 0 via SOF, so its trailer/progress/format
    // headers must all be invalidated to 0 before advancing slot -> 1 and seq -> 2.
    equal(tb.read32(0, kTrailerOffset + 0), 0u, "dropped hazard frame must keep slot 0 seq 0");
    equal(tb.read32(0, kTrailerOffset + 16), 0u, "dropped hazard frame must clear slot 0 trailer[4] magic");
    equal(tb.read32(0, kTrailerOffset + 24), 0u, "dropped hazard frame must clear slot 0 progress token");
    equal(tb.read32(0, kTrailerOffset + 28), 0u, "dropped hazard frame must clear slot 0 progress hi");
    equal(tb.read32(0, kTrailerOffset + 40), 0u, "dropped hazard frame must clear slot 0 format token");
    equal(tb.read32(0, kTrailerOffset + 44), 0u, "dropped hazard frame must clear slot 0 format magic");

    // Next unpressured frame commits cleanly to slot 1 with seq=2 while slot 0 stays invalid.
    tb.send_frame(13u);
    require(tb.dut.window_idle == 1, "window should become idle after recovery frame");
    equal(tb.read32(0, kTrailerOffset + 44), 0u, "slot 0 remains invalidated after slot 1 recovery");
    equal(tb.read32(1, kTrailerOffset + 0), 2u, "recovery frame seq");
    equal(tb.read32(1, kTrailerOffset + 44), kFvi1Magic, "recovery frame format magic");
    equal(tb.read8(1, 123u * kStrideBytes + 201u), (13u + 123u + 201u) & 0xFu, "recovery frame pixel");

    // 7. Unstarted SOF cancellation while beacon DDR write is stalled must discard
    // queued lines without corrupting a previously committed slot after ring wrap.
    tb.send_frame(17u); // slot 2, seq=3
    tb.send_frame(21u); // slot 0, seq=4 (next active slot wraps to slot 1 holding seq=2)
    require(tb.dut.window_idle == 1, "window should become idle after wrap frames");
    equal(tb.read32(0, kTrailerOffset + 0), 4u, "wrapped slot 0 seq");

    // Fill the 2-entry registered fes_hps_ddr_guard (present=1, skid=1) on slot-0 RAST
    // beacon writes, then stall a 3rd beacon directly in ST_WRITE_ONE so ST_SOF_WRITE
    // cannot begin until after line 2 cancels sof_pending.
    for (int b = 0; b < 3; ++b) {
        tb.dut.beacon_valid = 1;
        tb.dut.beacon_word = 0x5678u + b;
        tb.step(true);
        tb.dut.beacon_valid = 0;
        tb.step(true);
        tb.step(true);
    }
    require(tb.dut.win_write && tb.dut.win_address == kGrantBase + kCaptureOffset + kTrailerOffset + 32u,
            "expected stalled beacon write before unstarted SOF hazard");
    drive_line_beats(0u, 99u, true);
    drive_line_beats(1u, 99u, true);
    drive_line_beats(2u, 99u, true);
    // Release waitrequest so stalled beacons + ST_IDLE drain without touching slot 1.
    for (int i = 0; i < 40; ++i) tb.step(false);
    for (unsigned y = 3u; y < 240u; ++y) tb.drive_line(y, 99u);
    tb.dut.frame_done = 1;
    tb.step(false);
    tb.dut.frame_done = 0;
    for (int i = 0; i < 60; ++i) tb.step(false);
    require(tb.dut.window_idle == 1, "window should return idle after unstarted-SOF abort");
    equal(tb.read32(1, kTrailerOffset + 0), 2u, "slot 1 seq must stay intact after unstarted-SOF abort");
    equal(tb.read32(1, kTrailerOffset + 44), kFvi1Magic, "slot 1 format magic must stay intact");
    equal(tb.read8(1, 0u * kStrideBytes + 5u), (13u + 0u + 5u) & 0xFu, "slot 1 line 0 must not be overwritten");
    equal(tb.read8(1, 1u * kStrideBytes + 7u), (13u + 1u + 7u) & 0xFu, "slot 1 line 1 must not be overwritten");

    // Next frame commits cleanly to slot 1 with seq=6 (aborted frame retired seq=5).
    tb.send_frame(29u);
    require(tb.dut.window_idle == 1, "window should become idle after post-abort frame");
    equal(tb.read32(1, kTrailerOffset + 0), 6u, "post-abort recovery frame seq");
    equal(tb.read32(1, kTrailerOffset + 44), kFvi1Magic, "post-abort recovery frame format magic");
    equal(tb.read8(1, 1u * kStrideBytes + 7u), (29u + 1u + 7u) & 0xFu, "post-abort recovery frame pixel");

    // 8. Valid EOF queued lines must still drain and commit even when the next
    // frame's frame_start is rejected for arriving while eof_pending is still set.
    for (unsigned x = 0; x < 320u; ++x) {
        tb.ddr[2u * kSlotBytes + 239u * kStrideBytes + x] = 0xAAu;
    }
    for (unsigned y = 0; y < 238u; ++y) {
        tb.drive_line(y, 33u);
    }
    drive_line_beats(238u, 33u, false);
    const std::uint32_t line238_addr = kGrantBase + kCaptureOffset + 2u * kSlotBytes + 238u * kStrideBytes;
    for (int i = 0; i < 60 && !(tb.dut.win_write && tb.dut.win_address == line238_addr); ++i) {
        tb.step(false);
    }
    require(tb.dut.win_write && tb.dut.win_address == line238_addr,
            "expected slot 2 line 238 DDR burst in flight before stalled line 239 EOF");
    drive_line_beats(239u, 33u, true);
    tb.dut.frame_done = 1;
    tb.step(true);
    tb.dut.frame_done = 0;
    // Next frame arrives while line 239 of the ending frame is still queued under eof_pending.
    drive_line_beats(0u, 77u, true);
    tb.dut.frame_done = 1;
    tb.step(true);
    tb.dut.frame_done = 0;
    for (int i = 0; i < 160; ++i) tb.step(false);
    require(tb.dut.window_idle == 1, "window should return idle after overlapped EOF drain");
    equal(tb.read32(2, kTrailerOffset + 0), 7u, "slot 2 valid EOF frame seq");
    equal(tb.read32(2, kTrailerOffset + 44), kFvi1Magic, "slot 2 valid EOF format magic");
    equal(tb.read32(2, kTrailerOffset + 28), (1u << 31) | (1u << 30) | (240u << 20) | (320u << 10) | 240u,
          "slot 2 valid EOF final progress hi");
    for (unsigned x : {0u, 159u, 319u}) {
        equal(tb.read8(2, 239u * kStrideBytes + x), (33u + 239u + x) & 0xFu,
              "slot 2 queued line 239 pixel must drain before commit");
        equal(tb.read8(2, 0u * kStrideBytes + x), (33u + 0u + x) & 0xFu,
              "slot 2 line 0 must keep ending frame pixel");
    }

    // Subsequent frame commits cleanly to slot 0 with seq=8 (no seq skipped while eof_busy ignored next frame).
    tb.send_frame(41u);
    require(tb.dut.window_idle == 1, "window should become idle after post-EOF overlap frame");
    equal(tb.read32(0, kTrailerOffset + 0), 8u, "post-overlap recovery frame seq");
    equal(tb.read32(0, kTrailerOffset + 44), kFvi1Magic, "post-overlap recovery frame format magic");
    equal(tb.read8(0, 239u * kStrideBytes + 319u), (41u + 239u + 319u) & 0xFu, "post-overlap frame pixel");

    std::cout << "raw-capture PASS: " << tb.total_bursts << " bursts across 8 committed frames in "
              << tb.cycles << " cycles\n";
    return 0;
}

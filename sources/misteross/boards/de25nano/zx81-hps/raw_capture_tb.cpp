// SPDX-License-Identifier: GPL-2.0-or-later
// Focused bench for fes_zx81_raw_capture: PAL 328x270 beats, NTSC 254->270
// white padding with >= 512-cycle row spacing, and FAST-mode empty vblank skip.
#include "Vfes_zx81_raw_capture.h"
#include "verilated.h"

#include <cstdlib>
#include <iostream>
#include <string>
#include <vector>

namespace {

[[noreturn]] void fail(const std::string& message) {
    std::cerr << "fes_zx81_raw_capture: " << message << '\n';
    std::exit(EXIT_FAILURE);
}

void require(bool condition, const std::string& message) {
    if (!condition) fail(message);
}

struct CaptureBench {
    Vfes_zx81_raw_capture dut;
    struct Beat {
        unsigned y;
        unsigned beat;
        uint64_t lo;
        uint64_t hi;
    };
    std::vector<Beat> beats;
    unsigned done_count = 0;

    CaptureBench() {
        dut.clk_sys = 0;
        dut.reset = 1;
        dut.hold = 0;
        dut.ce_6m5 = 0;
        dut.zx_pixel = 0;
        dut.hblank = 1;
        dut.vblank = 1;
        dut.pal_beat = 0;
        dut.eval();
        step_sys(4);
        dut.reset = 0;
    }

    void tick_one(bool ce) {
        dut.ce_6m5 = ce ? 1 : 0;
        dut.clk_sys = 1;
        dut.eval();
        if (dut.line_we) {
            beats.push_back({
                dut.line_y,
                dut.line_beat,
                (uint64_t(dut.line_data[1]) << 32) | dut.line_data[0],
                (uint64_t(dut.line_data[3]) << 32) | dut.line_data[2],
            });
        }
        if (dut.frame_done) ++done_count;
        dut.clk_sys = 0;
        dut.eval();
    }

    void step_sys(unsigned cycles) {
        for (unsigned i = 0; i < cycles; ++i) tick_one(false);
    }

    void step_6m5(unsigned pixels, bool pixel_val = false) {
        for (unsigned i = 0; i < pixels; ++i) {
            dut.zx_pixel = pixel_val ? 1 : 0;
            tick_one(true);
            step_sys(14);
        }
    }

    void emit_line(unsigned line_index) {
        dut.hblank = 0;
        for (unsigned x = 0; x < 328; ++x) {
            // Put black ink at x == 16 and x == 327 to check beat byte packing.
            bool ink = (line_index == 0 && (x == 16 || x == 327)) || (line_index == 10 && x == 5);
            dut.zx_pixel = ink ? 1 : 0;
            tick_one(true);
            step_sys(14);
        }
        dut.hblank = 1;
        step_6m5(40);
    }
};

}  // namespace

int main(int argc, char** argv) {
    Verilated::commandArgs(argc, argv);
    CaptureBench b;

    require(b.dut.frame_width == 328 && b.dut.frame_height == 270 && b.dut.frame_beats == 21,
            "fixed 328x270 FVI1 geometry mismatch");
    b.dut.pal_beat = 0;
    b.dut.eval();
    require(b.dut.pal_data[0] == 0x00FFFFFFu && b.dut.pal_data[1] == 0x00000000u &&
            b.dut.pal_data[2] == 0u && b.dut.pal_data[3] == 0u,
            "palette beat 0 mismatch");
    b.dut.pal_beat = 1;
    b.dut.eval();
    require(b.dut.pal_data[0] == 0u && b.dut.pal_data[1] == 0u, "palette beat 1 non-zero");

    // 1. Prime initial vblank edge.
    b.step_6m5(10);

    // 2. FAST mode: leave vblank briefly with no active lines, then re-enter vblank.
    b.dut.vblank = 0;
    b.step_6m5(10);
    b.dut.vblank = 1;
    b.step_6m5(20);
    require(b.beats.empty() && b.done_count == 0, "FAST-mode empty vblank emitted bogus frame");

    // 3. Full PAL 270-line frame.
    b.dut.vblank = 0;
    b.step_6m5(4);
    for (unsigned y = 0; y < 270; ++y) b.emit_line(y);
    b.dut.vblank = 1;
    b.step_6m5(16);
    require(b.done_count == 1, "PAL 270-line frame did not assert frame_done once");
    require(b.beats.size() == 270u * 21u, "PAL beat count mismatch");
    require(b.beats[1].y == 0 && b.beats[1].beat == 1 && (b.beats[1].lo & 0xffu) == 1u,
            "PAL line 0 beat 1 ink packing mismatch");
    require(b.beats[20].y == 0 && b.beats[20].beat == 20 &&
            (b.beats[20].lo >> 56) == 1u && b.beats[20].hi == 0u,
            "PAL tail beat 20 padding/pixel mismatch");

    // 4. Short NTSC 254-line frame -> ST_PAD adds rows 254..269 with 0 (white) pixels.
    b.beats.clear();
    b.done_count = 0;
    b.dut.vblank = 0;
    b.step_6m5(4);
    for (unsigned y = 0; y < 254; ++y) b.emit_line(y);
    b.dut.vblank = 1;
    // Sample vblank=1 on ce_6m5, then wait for 16 padded rows (~533 clk_sys/row).
    b.step_6m5(2);
    b.step_sys(12000);
    require(b.done_count == 1, "NTSC padded frame did not complete before next frame");
    require(b.beats.size() == 270u * 21u, "NTSC padded beat count mismatch");
    for (size_t i = 254u * 21u; i < b.beats.size(); ++i) {
        require(b.beats[i].y == i / 21u && b.beats[i].beat == i % 21u &&
                b.beats[i].lo == 0u && b.beats[i].hi == 0u,
                "NTSC padding beat non-white");
    }

    std::cout << "fes_zx81_raw_capture: ok (PAL 270, NTSC 254->270 pad, FAST skip)\n";
    return 0;
}

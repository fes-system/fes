// SPDX-License-Identifier: GPL-2.0-or-later
#include "Vfes_de25_splash_board.h"
#include "Vfes_de25_splash_board___024root.h"
#include "verilated.h"
#include <cstdint>
#include <cstdio>
#include <cstdlib>

static void check(bool ok, const char* message) {
    if (!ok) {
        std::fprintf(stderr, "FAIL: %s\n", message);
        std::exit(1);
    }
}

int main(int argc, char** argv) {
    Verilated::commandArgs(argc, argv);
    Vfes_de25_splash_board dut;
    dut.ninit_done = 1;
    dut.top_reset_n = 0;
    dut.HDMI_TX_INT = 1;

    auto set_clocks = [&](int level) {
        dut.CLOCK0_50 = level;
        dut.rootp->fes_de25_splash_board__DOT__video_clock__DOT__outclk_0 = level;
        dut.eval();
        check(dut.HDMI_TX_CLK == (level ? 0 : 1), "HDMI_TX_CLK must be inverted pixel_clk");
    };

    auto tick = [&]() {
        set_clocks(0);
        set_clocks(1);
    };

    auto expect_blank = [&]() {
        check(!dut.HDMI_TX_DE && !dut.HDMI_TX_HS && !dut.HDMI_TX_VS && dut.HDMI_TX_D == 0,
              "HDMI video outputs must stay blank during configuration/unlock/reset");
    };

    dut.eval();
    for (int i = 0; i < 6; ++i) {
        tick();
        expect_blank();
    }

    dut.ninit_done = 0;
    for (int i = 0; i < 4; ++i) {
        tick();
        expect_blank();
    }

    dut.top_reset_n = 1;
    for (int i = 0; i < 4; ++i) {
        tick();
        expect_blank();
    }

    dut.rootp->fes_de25_splash_board__DOT__video_clock__DOT__locked = 1;
    dut.eval();
    expect_blank();
    tick();
    expect_blank(); // 2-FF config_reset + 2-FF output_release cannot release in 1 edge.
    tick();
    expect_blank();
    tick();
    expect_blank();

    bool last_vs = false;
    bool saw_letters = false;
    bool saw_ring = false;
    bool moving = false;
    unsigned frames = 0;
    unsigned frame_active = 0;
    unsigned frame_hs = 0;
    unsigned frame_vs = 0;
    uint64_t last_frame_cycle = 0;
    uint64_t frame_hash = 0;
    uint64_t prev_hash = 0;

    const uint64_t total_cycles = uint64_t(1650) * 750 * 4;
    for (uint64_t cycle = 0; cycle < total_cycles; ++cycle) {
        tick();
        check(!(dut.HDMI_MCLK || dut.HDMI_SCLK || dut.HDMI_LRCLK || dut.HDMI_I2S),
              "audio outputs must remain silent");
        if (dut.HDMI_TX_VS && !last_vs) {
            if (frames > 0) {
                check(cycle - last_frame_cycle == uint64_t(1650) * 750, "720p frame period");
                check(frame_active == 1280U * 720U &&
                      frame_hs == 40U * 750U &&
                      frame_vs == 5U * 1650U,
                      "720p active and sync pulse dimensions");
                if (frames > 1 && frame_hash != prev_hash) {
                    moving = true;
                }
            }
            prev_hash = frame_hash;
            frame_hash = 0;
            frame_active = 0;
            frame_hs = 0;
            frame_vs = 0;
            last_frame_cycle = cycle;
            ++frames;
        }
        last_vs = dut.HDMI_TX_VS;
        frame_active += dut.HDMI_TX_DE;
        frame_hs += dut.HDMI_TX_HS;
        frame_vs += dut.HDMI_TX_VS;
        frame_hash = frame_hash * 33ULL + dut.HDMI_TX_D;
        if (!dut.HDMI_TX_DE) {
            check(dut.HDMI_TX_D == 0, "blanking pixels must be black");
        }
        if (dut.HDMI_TX_D == 0xecf4f8) {
            saw_letters = true;
        }
        if (dut.HDMI_TX_D == 0x40bad2) {
            saw_ring = true;
        }
    }

    check(frames >= 3 && saw_letters && saw_ring && moving,
          "expected FES splash letters, ring, and frame-to-frame motion");

    // Dropping top_reset_n must blank asynchronously without waiting for a pixel edge.
    dut.top_reset_n = 0;
    dut.eval();
    check(!dut.HDMI_TX_DE && dut.HDMI_TX_D == 0, "top_reset_n loss must blank DE and RGB immediately");
    tick();
    expect_blank();

    std::printf("PASS DE25 splash board sim: %u frames, 720p60 timing, inverted clock, FES motion, reset blanking\n",
                frames);
    return 0;
}

// SPDX-License-Identifier: GPL-2.0-or-later
#include "Vfes_menu_endpoint.h"
#include "Vfes_menu_endpoint___024root.h"
#include <verilated.h>
#include <cstdio>
#include <cstdlib>
#include <cstdint>
#include <utility>
#include <vector>

static void check(bool ok, const char* m) {
    if (!ok) {
        std::fprintf(stderr, "FAIL %s\n", m);
        std::exit(1);
    }
}

int main(int argc, char** argv) {
    Verilated::commandArgs(argc, argv);
    Vfes_menu_endpoint t;
    bool toggle = false;
    t.clk = 0;
    t.gpo = 0;
    t.reset_hold = 1;
    t.build_id[3] = 0x00112233;
    t.build_id[2] = 0x44556677;
    t.build_id[1] = 0x8899aabb;
    t.build_id[0] = 0xccddeeff;

    uint64_t cycle = 0;
    auto tick = [&]() {
        t.clk = 0;
        t.eval();
        t.clk = 1;
        t.eval();
        ++cycle;
    };
    auto command = [&](unsigned op, unsigned index, unsigned arg) -> unsigned {
        toggle = !toggle;
        t.gpo = (op << 24) | (index << 16) | (arg & 0xffffu) | (unsigned(toggle) << 31);
        for (unsigned i = 0; i < 20000 && bool(t.gpi & 0x800000) != toggle; ++i) tick();
        check(bool(t.gpi & 0x800000) == toggle, "ACK timeout");
        unsigned result = t.gpi & 0x40ffff;
        for (unsigned i = 0; i < 4; ++i) tick();
        return result;
    };

    for (unsigned i = 0; i < 16; ++i) tick();
    t.reset_hold = 0;
    for (unsigned i = 0; i < 16; ++i) tick();

    // Capabilities include fes.audio.pcm-s16-stereo-48k (bit 4 = 16).
    check(command(1, 7, 0) == (1794u | 16u), "capabilities include audio bit 4");
    check(t.audio_hold == 1 && t.audio_left == 0 && t.audio_right == 0, "silent while disabled");

    // INFO works before enable; errors match contract.
    check(command(23, 0, 0) == 0x4d41u, "INFO returns magic while disabled");
    check(command(23, 6, 0) == 0x400002u, "bad index -> INVALID_INDEX");
    check(command(23, 0, 1) == 0x400003u, "INFO nonzero arg -> INVALID_ARGUMENT");
    check(command(23, 1, 1) == 0x400003u, "CLEAR nonzero arg -> INVALID_ARGUMENT");
    check(command(23, 5, 1) == 0x400003u, "COMMIT nonzero arg -> INVALID_ARGUMENT");
    check(command(23, 1, 0) == 0x400004u, "CLEAR disabled -> INVALID_STATE");
    check(command(23, 2, 0x1234) == 0x400004u, "PUSH_MONO disabled -> INVALID_STATE");
    check(command(23, 3, 0x1234) == 0x400004u, "LEFT disabled -> INVALID_STATE");
    check(command(23, 4, 0x5678) == 0x400004u, "PUSH_RIGHT disabled -> INVALID_STATE");
    check(command(23, 5, 0) == 0x400004u, "COMMIT disabled -> INVALID_STATE");

    // Configure, release, enable menu.
    check(command(19, 0, 1) == 0, "configure");
    check(command(2, 0, 1) == 0, "release");
    check(command(20, 0, 1) == 0, "enable");
    check(t.audio_hold == 1, "silent when FIFO empty");

    // Push 8 samples (4 mono, 4 stereo) and verify output stays silent until COMMIT.
    const std::vector<std::pair<uint16_t, uint16_t>> expected = {
        {0x1111, 0x1111}, {0x2222, 0x2222}, {0x3333, 0x3333}, {0x4444, 0x4444},
        {0x1234, 0x5678}, {0xaaaa, 0x5555}, {0x7fff, 0x8000}, {0x0102, 0xfefe},
    };
    check(command(23, 1, 0) == 0, "clear before batch");
    for (size_t i = 0; i < 4; ++i) {
        check(command(23, 2, expected[i].first) == 0, "push mono");
        check(t.audio_hold == 1 && t.audio_left == 0 && t.audio_right == 0, "buffered before COMMIT");
    }
    for (size_t i = 4; i < expected.size(); ++i) {
        check(command(23, 3, expected[i].first) == 0, "stage left");
        check(command(23, 4, expected[i].second) == 0, "push right");
        // Wait >1 sample period to confirm slow stereo pushes never underrun before COMMIT.
        for (unsigned w = 0; w < 2000; ++w) tick();
        check(t.audio_hold == 1 && t.audio_left == 0 && t.audio_right == 0, "no drain during slow stereo upload");
    }
    check(command(23, 5, 0) == 0, "commit starts drain");
    check(t.audio_hold == 0, "audio_hold deasserts after COMMIT");

    std::vector<std::pair<uint16_t, uint16_t>> observed;
    std::vector<uint64_t> transition_cycles;
    uint16_t prev_l = 0, prev_r = 0;
    uint64_t start_cycle = cycle;
    while (cycle - start_cycle < 30000) {
        tick();
        if (t.audio_left != prev_l || t.audio_right != prev_r) {
            if (t.audio_left != 0 || t.audio_right != 0) {
                observed.emplace_back(t.audio_left, t.audio_right);
                transition_cycles.push_back(cycle);
            }
            prev_l = t.audio_left;
            prev_r = t.audio_right;
        }
        if (observed.size() == expected.size() && t.audio_hold == 1) break;
    }
    check(observed.size() == expected.size(), "observed all 8 pushed frames");
    for (size_t i = 0; i < expected.size(); ++i) {
        check(observed[i] == expected[i], "sample order and L/R values match");
    }
    // Check exact 48 kHz cadence across samples 1..7 (sample 0 is already emitted during command()'s post-ACK ticks).
    for (size_t i = 2; i < transition_cycles.size(); ++i) {
        uint64_t dt = transition_cycles[i] - transition_cycles[i - 1];
        check(dt == 1546 || dt == 1547, "per-sample interval is 1546 or 1547 cycles @ 74.25 MHz");
    }
    uint64_t span = transition_cycles.back() - transition_cycles[1];
    check(span >= 9280 && span <= 9283, "48 kHz sample cadence matches 8/12375 @ 74.25 MHz");
    check(t.audio_hold == 1 && t.audio_left == 0 && t.audio_right == 0, "3-frame drain returns to hold and 0/0");

    // Verify CLEAR drops queued samples immediately even after COMMIT.
    check(command(23, 2, 0x7777) == 0, "push before clear");
    check(command(23, 2, 0x6666) == 0, "push 2 before clear");
    check(command(23, 5, 0) == 0, "commit before clear");
    check(command(23, 1, 0) == 0, "clear drops queued samples");
    for (unsigned i = 0; i < 4000; ++i) {
        tick();
        check(t.audio_left == 0 && t.audio_right == 0 && t.audio_hold == 1, "cleared FIFO stays silent");
    }

    // Verify quiesce silences queued samples and rejects subsequent pushes.
    check(command(23, 2, 0x5555) == 0, "push before quiesce");
    check(command(23, 5, 0) == 0, "commit before quiesce");
    check(t.audio_hold == 0, "active before quiesce");
    check(command(20, 0, 0) == 0, "quiesce");
    check(t.audio_hold == 1 && t.audio_left == 0 && t.audio_right == 0, "quiesce mutes immediately");
    check(command(23, 0, 0) == 0x4d41u, "INFO still works after quiesce");
    check(command(23, 2, 0x1111) == 0x400004u, "PUSH_MONO rejected after quiesce");

    std::puts("PASS menu audio GP endpoint/FIFO/COMMIT/48kHz cadence/drain/clear/quiesce");
    return 0;
}

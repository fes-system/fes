// SPDX-License-Identifier: GPL-2.0-or-later
#include "Vfes_menu_audio_fifo.h"
#include "verilated.h"
#include <cassert>
#include <cstdint>
#include <cstdio>
#include <vector>

static void tick(Vfes_menu_audio_fifo &dut) {
    dut.clk = 0;
    dut.eval();
    dut.clk = 1;
    dut.eval();
}

static uint32_t pack_sample(uint32_t idx) {
    uint16_t left = static_cast<uint16_t>(0x1000u + (idx * 7u));
    uint16_t right = static_cast<uint16_t>(0x8000u - (idx * 13u));
    return (static_cast<uint32_t>(left) << 16) | right;
}

int main(int argc, char **argv) {
    Verilated::commandArgs(argc, argv);
    Vfes_menu_audio_fifo dut;

    dut.clk = 0;
    dut.rst = 1;
    dut.clear = 0;
    dut.ext_pop = 0;
    dut.push_valid = 0;
    dut.push_data = 0;
    for (int i = 0; i < 4; ++i) tick(dut);
    dut.rst = 0;
    tick(dut);

    // 1. Reset / idle state.
    assert(dut.empty == 1);
    assert(dut.full == 0);
    assert(dut.active == 0);
    assert(dut.level == 0);
    assert(dut.left_sample == 0);
    assert(dut.right_sample == 0);

    // 2. Burst push 2048 distinct stereo samples + 16 overflow pushes.
    constexpr uint32_t kDepth = 2048;
    std::vector<uint32_t> expected;
    expected.reserve(kDepth);
    for (uint32_t i = 0; i < kDepth + 16; ++i) {
        uint32_t word = pack_sample(i);
        dut.push_valid = 1;
        dut.push_data = word;
        if (i < kDepth) {
            expected.push_back(word);
        }
        tick(dut);
    }
    dut.push_valid = 0;
    dut.push_data = 0;
    dut.eval();
    assert(dut.full == 1);
    assert(dut.empty == 0);
    assert(dut.active == 1);
    assert(dut.level == kDepth);

    // 3. Drain all 2048 samples and check bit-exact stereo order and 48 kHz pacing.
    uint64_t cycles = 0;
    uint32_t prev_word = 0;
    uint32_t seen = 0;
    uint64_t first_cycle = 0;
    uint64_t last_cycle = 0;
    constexpr uint64_t kMaxCycles = 5000000ULL;
    while (cycles < kMaxCycles) {
        tick(dut);
        ++cycles;
        uint32_t cur = (static_cast<uint32_t>(dut.left_sample) << 16) | dut.right_sample;
        if (cur != prev_word) {
            if (seen < kDepth) {
                if (cur != expected[seen]) {
                    std::fprintf(stderr, "sample[%u] got 0x%08x want 0x%08x at cycle %llu\n",
                                 seen, cur, expected[seen], static_cast<unsigned long long>(cycles));
                    return 1;
                }
                if (seen == 0) first_cycle = cycles;
                last_cycle = cycles;
                ++seen;
            } else {
                // Output returns cleanly to zero 1 sample frame after the final sample,
                // while active stays high during the 3-frame pipeline drain before dropping.
                assert(cur == 0);
                assert(dut.empty == 1);
                assert(dut.active == 1);
                assert(dut.level == 0);
                uint64_t zero_cycles = cycles - last_cycle;
                assert(zero_cycles > 2080ULL && zero_cycles < 2086ULL);
                prev_word = cur;
                break;
            }
            prev_word = cur;
        }
    }
    assert(seen == kDepth);
    // Wait for the remaining 2 drain frames so active drops cleanly at ~3 sample periods.
    while (dut.active && cycles < kMaxCycles) {
        tick(dut);
        ++cycles;
        assert(dut.left_sample == 0 && dut.right_sample == 0);
    }
    uint64_t drain_cycles = cycles - last_cycle;
    assert(drain_cycles > 3ULL * 2080ULL && drain_cycles < 3ULL * 2086ULL);
    assert(dut.empty == 1);
    assert(dut.active == 0);
    assert(dut.left_sample == 0 && dut.right_sample == 0);
    // Average cadence for 2047 intervals must be exact 6250 / 3 = 2083.333 cycles @ 100 MHz (48 kHz).
    double avg_cycles = static_cast<double>(last_cycle - first_cycle) / static_cast<double>(kDepth - 1);
    assert(avg_cycles > 2082.5 && avg_cycles < 2084.2);

    // 4. Mid-playback clear immediately silences and empties FIFO.
    dut.push_valid = 1;
    for (uint32_t i = 0; i < 100; ++i) {
        dut.push_data = pack_sample(i + 5000u);
        tick(dut);
    }
    dut.push_valid = 0;
    assert(dut.level == 100);
    for (uint32_t c = 0; c < 12000; ++c) tick(dut);
    assert(dut.active == 1);
    assert(dut.level < 100 && dut.level > 0);
    dut.clear = 1;
    tick(dut);
    dut.clear = 0;
    dut.eval();
    assert(dut.level == 0);
    assert(dut.empty == 1);
    assert(dut.full == 0);
    assert(dut.active == 0);
    assert(dut.left_sample == 0);
    assert(dut.right_sample == 0);

    std::printf("PASS fes_menu_audio_fifo: %u stereo samples avg=%.3f cycles/sample (48 kHz @ 100 MHz), 3-frame drain, overflow drop & clear verified\n",
                seen, avg_cycles);
    return 0;
}

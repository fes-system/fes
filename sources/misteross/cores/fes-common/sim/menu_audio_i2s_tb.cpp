// SPDX-License-Identifier: GPL-2.0-or-later
// End-to-end dual-clock I2S verification of fes_menu_audio_fifo + LRCLK-paced
// ext_pop + fes_audio_output + fes_audio_i2s at exact DE25 PLL frequencies:
//   source_clk = 100.000000 MHz
//   audio_clk  =  12.288136 MHz (mister_shell/machine_pll.ip outclk_1)
#include "Vmenu_audio_i2s_top.h"
#include "verilated.h"
#include <cstdint>
#include <cstdlib>
#include <iostream>
#include <utility>
#include <vector>

static void check(bool ok, const char *msg) {
    if (!ok) {
        std::cerr << "FAIL menu_audio_i2s_top: " << msg << '\n';
        std::exit(1);
    }
}

struct DualClockSim {
    Vmenu_audio_i2s_top dut;
    static constexpr double kSrcHalfNs = 5.0;                     // 100.000000 MHz
    static constexpr double kAudHalfNs = 1e9 / (2.0 * 12288136.0); // 12.288136 MHz
    double next_src = kSrcHalfNs;
    double next_aud = kAudHalfNs;

    bool old_sclk = false;
    bool old_lrclk = false;
    bool framed = false;
    unsigned slot_bit = 0;
    uint16_t cur_left = 0;
    uint16_t cur_right = 0;
    std::vector<std::pair<uint16_t, uint16_t>> frames;

    DualClockSim() {
        dut.source_clk = 0;
        dut.audio_clk = 0;
        dut.rst = 1;
        dut.clear = 0;
        dut.locked = 0;
        dut.pr_frozen = 1;
        dut.push_valid = 0;
        dut.push_data = 0;
        dut.eval();
        old_sclk = dut.sclk;
        old_lrclk = dut.lrclk;
    }

    void decode_audio_edge() {
        bool sclk = dut.sclk;
        bool lrclk = dut.lrclk;
        if (!old_sclk && sclk) {
            if (lrclk != old_lrclk) {
                if (!lrclk) {
                    if (framed) {
                        frames.emplace_back(cur_left, cur_right);
                    }
                    framed = true;
                    cur_left = 0;
                    cur_right = 0;
                }
                old_lrclk = lrclk;
                slot_bit = 0;
            } else {
                ++slot_bit;
            }
            if (framed && slot_bit >= 1 && slot_bit <= 16) {
                uint16_t &dst = lrclk ? cur_right : cur_left;
                dst = static_cast<uint16_t>((dst << 1) | (dut.sdata & 1));
            }
        }
        old_sclk = sclk;
    }

    // Advance simulation until the next rising edge of source_clk.
    void step_src_cycle() {
        while (true) {
            if (next_aud < next_src) {
                bool rising = (dut.audio_clk == 0);
                dut.audio_clk = rising ? 1 : 0;
                dut.eval();
                if (rising) {
                    decode_audio_edge();
                }
                next_aud += kAudHalfNs;
            } else {
                bool rising = (dut.source_clk == 0);
                dut.source_clk = rising ? 1 : 0;
                dut.eval();
                next_src += kSrcHalfNs;
                if (rising) {
                    return;
                }
            }
        }
    }

    void push_word(uint32_t word) {
        dut.push_valid = 1;
        dut.push_data = word;
        step_src_cycle();
        dut.push_valid = 0;
        dut.push_data = 0;
    }
};

static std::pair<uint16_t, uint16_t> make_sample(uint32_t idx) {
    uint16_t left = static_cast<uint16_t>(0x1100u + (idx * 7u));
    uint16_t right = static_cast<uint16_t>(0x8f00u - (idx * 13u));
    return {left, right};
}

int main(int argc, char **argv) {
    Verilated::commandArgs(argc, argv);
    DualClockSim sim;

    // Release reset and PLL lock, let synchronizers settle for a few frames.
    for (int i = 0; i < 8; ++i) sim.step_src_cycle();
    sim.dut.rst = 0;
    sim.dut.locked = 1;
    for (int i = 0; i < 20000; ++i) sim.step_src_cycle();
    check(sim.dut.empty == 1 && sim.dut.active == 0, "FIFO must start idle");
    sim.frames.clear();

    // Test 1: Single-sample sound under pr_frozen=1 must emit exactly once, then silence + active==0.
    sim.push_word(0x12345678u);
    for (int i = 0; i < 40000; ++i) sim.step_src_cycle();
    check(sim.dut.empty == 1, "single sample FIFO must empty");
    check(sim.dut.active == 0, "single sample FIFO must deactivate after drain");

    std::vector<std::pair<uint16_t, uint16_t>> nonzero;
    for (const auto &f : sim.frames) {
        if (f.first != 0 || f.second != 0) nonzero.push_back(f);
    }
    check(nonzero.size() == 1, "1-sample sound must be emitted exactly once (not clipped or repeated)");
    check(nonzero[0].first == 0x1234 && nonzero[0].second == 0x5678, "1-sample stereo payload mismatch");

    // Verify trailing frames are pure silence.
    check(sim.frames.size() >= 10, "expected >= 10 frames after 1-sample test");
    for (size_t i = sim.frames.size() - 5; i < sim.frames.size(); ++i) {
        check(sim.frames[i].first == 0 && sim.frames[i].second == 0, "trailing frame must be silent");
    }

    // Test 2: Full 2048-sample burst under pr_frozen=1 at exact 12.288136 MHz PLL rate.
    // Must emit all 2048 distinct stereo samples in order with 0 repeats and 0 skips.
    constexpr uint32_t kDepth = 2048;
    sim.frames.clear();
    std::vector<std::pair<uint16_t, uint16_t>> expected;
    expected.reserve(kDepth);
    for (uint32_t i = 0; i < kDepth; ++i) {
        auto s = make_sample(i);
        expected.push_back(s);
        sim.push_word((static_cast<uint32_t>(s.first) << 16) | s.second);
    }

    constexpr uint64_t kMaxWaitCycles = 4600000ULL; // ~46 ms (> 2048 / 48 kHz = 42.67 ms)
    for (uint64_t c = 0; c < kMaxWaitCycles; ++c) {
        sim.step_src_cycle();
        if (sim.dut.empty && !sim.dut.active && c > 4200000ULL) {
            break;
        }
    }
    check(sim.dut.empty == 1 && sim.dut.active == 0, "2048-sample burst must drain and deactivate");
    // Allow a few extra frames to flush the final serialized sample + trailing zeros.
    for (int i = 0; i < 20000; ++i) sim.step_src_cycle();

    // Locate first nonzero frame and verify exact sequence of all 2048 samples followed by zeros.
    size_t start = 0;
    while (start < sim.frames.size() && sim.frames[start].first == 0 && sim.frames[start].second == 0) {
        ++start;
    }
    check(start + kDepth + 2 <= sim.frames.size(), "not enough decoded frames for 2048-sample burst");
    for (uint32_t i = 0; i < kDepth; ++i) {
        if (sim.frames[start + i] != expected[i]) {
            std::cerr << "FAIL menu_audio_i2s_top: sample[" << i << "] got ("
                      << std::hex << sim.frames[start + i].first << "," << sim.frames[start + i].second
                      << ") want (" << expected[i].first << "," << expected[i].second << ")" << std::dec << '\n';
            return 1;
        }
    }
    for (size_t i = start + kDepth; i < sim.frames.size(); ++i) {
        check(sim.frames[i].first == 0 && sim.frames[i].second == 0, "post-burst frame must be silent");
    }

    std::cout << "PASS menu_audio_i2s_top: 1-sample + " << kDepth
              << " stereo samples bit-exact over dual-clock I2S (100.000 MHz / 12.288136 MHz), 0 repeats, 0 skips, clean silence & hold drain\n";
    return 0;
}

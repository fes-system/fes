// SPDX-License-Identifier: GPL-3.0-or-later
#include "Vfes_aica_boot_wet.h"

#include <array>
#include <cassert>
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <fstream>
#include <vector>

class Bench {
    Vfes_aica_boot_wet dut_;
    std::vector<uint32_t> wave_ = std::vector<uint32_t>(2 * 1024 * 1024 / 4);
    uint64_t cycle_ = 0;
    uint64_t previous_pcm_ = 0;
    bool started_pcm_ = false;
    unsigned frames_ = 0, max_period_ = 0, min_period_ = 100000;
    unsigned wave_reads_ = 0, wave_writes_ = 0;
    unsigned wait_ = 0;
    bool busy_ = false, write_ = false;
    uint32_t word_ = 0, mask_ = 0, data_ = 0;

public:
    Bench() {
        dut_.reset = 1;
        dut_.g2_valid = dut_.g2_pio = dut_.g2_write = dut_.wave_ready = 0;
        dut_.g2_address = dut_.g2_mask = dut_.g2_wdata = dut_.wave_rdata = 0;
        step();
        dut_.reset = 0;
    }

    void step() {
        dut_.clk = 0;
        dut_.wave_ready = 0;
        dut_.eval();
        if (dut_.wave_valid) {
            if (!busy_) {
                busy_ = true;
                write_ = dut_.wave_write;
                word_ = dut_.wave_word;
                mask_ = dut_.wave_mask;
                data_ = dut_.wave_wdata;
                wait_ = cycle_ % 13;
            }
            assert(write_ == bool(dut_.wave_write) && word_ == dut_.wave_word);
            assert(mask_ == dut_.wave_mask && data_ == dut_.wave_wdata);
            if (wait_ == 0) {
                auto& word = wave_[word_];
                if (write_)
                    for (unsigned i = 0; i < 4; ++i)
                        if (mask_ & (1u << i))
                            word = (word & ~(0xffu << (8 * i))) | (data_ & (0xffu << (8 * i)));
                if (write_) ++wave_writes_;
                else ++wave_reads_;
                dut_.wave_ready = 1;
                dut_.wave_rdata = word;
                busy_ = false;
            } else {
                --wait_;
            }
        } else {
            assert(!busy_);
        }
        dut_.clk = 1;
        dut_.eval();
        ++cycle_;
        assert(!dut_.pcm_overrun && !dut_.wet_fault && !dut_.wet_overrun);
        if (dut_.pcm_valid) {
            const int16_t l = dut_.pcm_left, r = dut_.pcm_right, ef = dut_.wet_ef0;
            if (l || r) started_pcm_ = true;
            if (started_pcm_) {
                const int direct = (frames_ & 1) ? -2048 : 1024;
                // Q12 COEF0=4095. Hardware truncates toward -infinity.
                const int q = (direct * 4095 - (direct < 0 ? 4095 : 0)) / 4096;
                if (l != direct + q || r != direct || ef != q) {
                    std::fprintf(stderr, "PCM frame %u at %llu got %d,%d EF=%d expected %d,%d EF=%d\n",
                       frames_, static_cast<unsigned long long>(cycle_), l, r, ef, direct + q, direct, q);
                    std::abort();
                }
                if (previous_pcm_) {
                    auto period = unsigned(cycle_ - previous_pcm_);
                    if (period > max_period_) max_period_ = period;
                    if (period < min_period_) min_period_ = period;
                    assert(period > 1950 && period < 2550);
                }
                previous_pcm_ = cycle_;
                ++frames_;
            }
        }
        if (dut_.arm_fault) {
            std::fprintf(stderr, "ARM fault pc=%08x op=%08x at cycle %llu\n",
                         dut_.arm_pc, dut_.arm_fault_op, static_cast<unsigned long long>(cycle_));
            std::abort();
        }
    }

    uint32_t g2(unsigned addr, bool write = false, uint32_t data = 0, unsigned mask = 15, bool pio = true) {
        dut_.g2_address = addr;
        dut_.g2_valid = 1;
        dut_.g2_pio = pio;
        dut_.g2_write = write;
        dut_.g2_wdata = data;
        dut_.g2_mask = mask;
        const auto limit = cycle_ + 10000;
        do {
            step();
            assert(dut_.g2_selected && cycle_ < limit);
        } while (!dut_.g2_ready);
        const uint32_t value = dut_.g2_rdata;
        step();
        dut_.g2_valid = 0;
        return value;
    }

    void advance(unsigned n) { while (n--) step(); }
    uint32_t pc() const { return dut_.arm_pc; }
    uint64_t cycle() const { return cycle_; }
    unsigned frames() const { return frames_; }
    void report() const {
        std::printf("PASS live ARM wet PCM/EF %u frames, min/max gaps %u/%u clocks, variable-ready wave reads=%u writes=%u\n",
                    frames_, min_period_, max_period_, wave_reads_, wave_writes_);
    }
};

int main(int argc, char** argv) {
    assert(argc == 2);
    constexpr unsigned wave = 0x00800000;
    Bench b;
    // The host uploads code and releases the ARM. The ARM programs the audio.
    b.g2(0x00702c00, true, 0x0301);
    std::ifstream input(argv[1], std::ios::binary);
    assert(input);
    unsigned size = 0;
    for (std::array<uint8_t, 4> bytes; input.read(reinterpret_cast<char*>(bytes.data()), 4); size += 4) {
        uint32_t word = 0;
        for (unsigned i = 0; i < bytes.size(); ++i)
            word |= uint32_t(bytes[i]) << (8 * i);
        b.g2(wave + size, true, word, 15, false);
    }
    assert(input.eof() && input.gcount() == 0 && size > 0 && size < 0x1000);
    assert(b.pc() == 0);
    b.g2(0x00702c00, true, 0x0300);
    unsigned stores=0;
    const auto cutoff=b.cycle()+400000;
    while (b.frames() < 128 && b.cycle() < cutoff) {
        b.advance(83);
        for (unsigned n = 0; n < 4; ++n) { // concurrent G2 bus traffic, not sound data
            b.g2(wave + 0x4000 + 4*n, true, 0xc0ffee00u + stores);
            ++stores;
        }
    }
    assert(b.frames() >= 128);
    constexpr std::array<uint32_t, 12> expected{
        0x41524341, 0xa534, 0xa5, 9, 0x0f1f, 0x7ff8, 0xb000, 0x1002,
        1023, 0xf800, 1024, 0xf800
    };
    for (unsigned n = 0; n < expected.size(); ++n) {
        const auto actual=b.g2(wave + 0x1000 + 4*n);
        if (actual != expected[n]) {
            std::fprintf(stderr,"ARM mailbox %u got %08x expected %08x ARM PC %08x\n",
                         n, actual, expected[n], b.pc());
            std::abort();
        }
    }
    assert(b.g2(wave + 0x2000) == 0xf8000400);
    const auto polls = b.g2(wave + 0x1030);
    assert(polls >= 128 && b.g2(wave + 0x1034) == 0xa534);
    b.report();
    std::printf("PASS ARM byte/halfword and live MIXS write/readback, signed EFREG/MIXS phases, %u ARM poll loops, %u concurrent G2 stores\n",
                polls, stores);
}

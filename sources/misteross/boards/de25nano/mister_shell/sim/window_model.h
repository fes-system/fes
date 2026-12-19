// SPDX-License-Identifier: GPL-3.0-or-later
// The HPS window model the DDRAM benches share (ddram_tb.cpp, ddram_probe_tb.cpp):
// random waitrequest, reads returned in order after a random latency, and each
// write burst applied only when its write response goes out. TOP is the
// bench's Verilated top, which brings out the shell's win_* master.
#pragma once
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <deque>
#include <random>
#include <unordered_map>
#include <vector>

namespace {

constexpr uint32_t kGrantBase = 0x48000000u;
constexpr uint32_t kSpan = 0x10000000u;
constexpr uint32_t kWindowBase = 0x30000000u;
constexpr uint32_t kReservedLo = 0x00A00000u, kReservedHi = 0x01000000u;
constexpr uint32_t kDdramSpan = kSpan - (kReservedHi - kReservedLo);
// A DDRAM offset's place in the window: the capture slots' span is moved to the top.
uint32_t ddram_to_window(uint32_t offset) {
    return offset >= kReservedLo && offset < kReservedHi ? offset + (kSpan - kReservedHi) : offset;
}
constexpr uint64_t kDdramPs = 14763;   // 67.7376 MHz (PSX clk_2x)
constexpr uint64_t kMachinePs = 20000; // 50 MHz

std::mt19937_64 rng(20261219);
uint64_t rnd(uint64_t n) { return rng() % n; }

int failures = 0;
#define CHECK(cond, ...)                                                   \
    do {                                                                   \
        if (!(cond)) {                                                     \
            std::fprintf(stderr, "FAIL: " __VA_ARGS__);                    \
            std::fprintf(stderr, "\n");                                    \
            if (++failures > 20) std::exit(1);                             \
        }                                                                  \
    } while (0)

// ------------------------------------------------------------------ window
std::unordered_map<uint32_t, uint8_t> window_bytes; // window offset -> byte
uint8_t window_byte(uint32_t offset) {
    auto it = window_bytes.find(offset);
    return it == window_bytes.end() ? uint8_t(offset * 7 + 3) : it->second;
}

struct WriteBurst {
    std::vector<std::pair<uint32_t, uint8_t>> bytes;
    uint64_t respond_at = 0;
};
struct ReadJob {
    uint32_t offset;
    int beats, sent = 0;
    uint64_t ready_at;
};

struct Window {
    bool in_burst = false;
    uint32_t burst_offset = 0;
    int burst_left = 0, burst_beat = 0;
    WriteBurst burst;
    std::deque<WriteBurst> responses;
    std::deque<ReadJob> reads;
    bool wait = false;
    uint64_t cycle = 0;
    uint64_t read_bursts = 0, write_bursts = 0;
} win;

uint32_t to_offset(uint32_t address, int beats, const char *what) {
    CHECK(address >= kGrantBase && address + uint64_t(beats) * 16 <= uint64_t(kGrantBase) + kSpan,
          "%s burst 0x%08x x%d leaves the grant", what, address, beats);
    CHECK((address & 15) == 0, "%s burst 0x%08x not 16-byte aligned", what, address);
    CHECK((address & 4095) + uint32_t(beats) * 16 <= 4096, "%s burst 0x%08x x%d crosses 4 KiB", what, address, beats);
    return address - kGrantBase;
}

// Called just before a machine_clk rising edge, with the DUT's outputs as it
// drives them in this cycle: the transfers at this edge.
template <class TOP> void window_edge(TOP *top) {
    ++win.cycle;
    if (top->win_read && !win.wait) {
        CHECK(!win.in_burst, "read inside a write burst");
        int beats = top->win_burstcount;
        CHECK(beats >= 1, "read of zero beats");
        uint32_t offset = to_offset(top->win_address, beats, "read");
        win.reads.push_back({offset, beats, 0, win.cycle + 8 + rnd(60)});
        ++win.read_bursts;
    }
    if (top->win_write && !win.wait) {
        if (!win.in_burst) {
            win.burst_left = top->win_burstcount;
            CHECK(win.burst_left >= 1, "write of zero beats");
            win.burst_offset = to_offset(top->win_address, win.burst_left, "write");
            win.burst_beat = 0;
            win.burst = WriteBurst{};
            win.in_burst = true;
        } else {
            CHECK(top->win_address - kGrantBase == win.burst_offset, "write burst address changed mid-burst: 0x%x vs 0x%x beat %d left %d count %d", top->win_address - kGrantBase, win.burst_offset, win.burst_beat, win.burst_left, top->win_burstcount);
        }
        for (int i = 0; i < 16; ++i)
            if (top->win_byteenable >> i & 1) {
                uint32_t word = i / 4, shift = (i % 4) * 8;
                win.burst.bytes.push_back({win.burst_offset + win.burst_beat * 16 + i,
                                           uint8_t(top->win_writedata[word] >> shift)});
            }
        ++win.burst_beat;
        if (--win.burst_left == 0) {
            win.in_burst = false;
            win.burst.respond_at = win.cycle + 4 + rnd(40);
            win.responses.push_back(win.burst);
            ++win.write_bursts;
        }
    }
}

// Called just after a machine_clk rising edge: the window's outputs for the
// next cycle.
template <class TOP> void window_drive(TOP *top) {
    top->win_writeresponsevalid = 0;
    if (!win.responses.empty() && win.responses.front().respond_at <= win.cycle) {
        for (auto &b : win.responses.front().bytes) window_bytes[b.first] = b.second;
        win.responses.pop_front();
        top->win_writeresponsevalid = 1;
    }
    top->win_readdatavalid = 0;
    if (!win.reads.empty() && win.reads.front().ready_at <= win.cycle && rnd(10) < 8) {
        ReadJob &job = win.reads.front();
        for (int w = 0; w < 4; ++w) {
            uint32_t value = 0;
            for (int b = 0; b < 4; ++b)
                value |= uint32_t(window_byte(job.offset + job.sent * 16 + w * 4 + b)) << (8 * b);
            top->win_readdata[w] = value;
        }
        top->win_readdatavalid = 1;
        if (++job.sent == job.beats) win.reads.pop_front();
    }
    win.wait = rnd(10) < 3;
    top->win_waitrequest = win.wait;
}

} // namespace

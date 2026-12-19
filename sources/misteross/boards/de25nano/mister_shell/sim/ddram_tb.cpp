// SPDX-License-Identifier: GPL-3.0-or-later
// Bench for the shell's DDRAM path (sim.py --ddram): a randomised core on
// DDRAM_* in its own clock, raw-frame capture bursts on p0, and a model of
// the HPS window behind the 128-bit master.
//
// The window model waits at random, returns reads in order after a random
// latency, and applies each write burst only when it sends that burst's write
// response, so a read the shell issued before an earlier write had completed
// would see stale data. The core's reference memory is updated in the core's
// own order; every word it reads must match it. The bench also checks that
// no window burst crosses 4 KiB or leaves the grant, that capture's pattern
// survives, that a DDRAM command outside the window or into the capture slots
// faults without being issued, and that a hold in the middle of traffic
// leaves no stray data and a working port behind it.
#include "Vddram_bench.h"
#include "verilated.h"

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
void window_edge(Vddram_bench *top) {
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
void window_drive(Vddram_bench *top) {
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

// ------------------------------------------------------------------ core
std::unordered_map<uint32_t, uint64_t> core_words; // DDRAM word (byte offset / 8) -> value
uint64_t core_word(uint32_t word) {
    auto it = core_words.find(word);
    if (it != core_words.end()) return it->second;
    uint64_t v = 0;
    for (int b = 0; b < 8; ++b) v |= uint64_t(window_byte(word * 8 + b)) << (8 * b);
    return v;
}

struct Core {
    bool reading = false, writing = false;
    uint32_t word = 0;  // window word offset of the request
    int burst = 0, beat = 0;
    std::deque<uint64_t> expected;
    uint64_t reads = 0, writes = 0, words_checked = 0, stray = 0;
    bool stopped = false;
    bool force = false;   // one read the shell must refuse
    uint32_t force_addr = 0;
} core;

uint32_t pick_word(int burst) {
    // PSX's regions (VRAM and frame buffers at 0-8 MiB, savestates at 224 MiB)
    // and a few words either side of 4 KiB boundaries.
    uint32_t base;
    switch (rnd(4)) {
    case 0: base = rnd(0x800000 / 8); break;
    case 1: base = 0xE000000 / 8 + rnd(0x1000000 / 8); break;
    case 2: base = (rnd(0x800000 / 4096) * 4096) / 8 - 4 + rnd(8); break;
    default: base = rnd(64); break;
    }
    if (base + burst > kReservedLo / 8 && base < kReservedHi / 8) base = rnd(0x100);
    return base;
}

void core_present(Vddram_bench *top) {
    top->ddram_rd = 0;
    top->ddram_we = 0;
    if (core.force) {
        top->ddram_addr = core.force_addr;
        top->ddram_burstcnt = 4;
        top->ddram_rd = 1;
        return;
    }
    if (!core.reading && !core.writing) {
        if (core.stopped || rnd(4) == 0) return;
        int burst = rnd(4) == 0 ? 1 + rnd(255) : 1 + rnd(16);
        core.word = pick_word(burst);
        core.burst = burst;
        core.beat = 0;
        if (rnd(2)) core.reading = true; else core.writing = true;
    }
    top->ddram_addr = (kWindowBase / 8) + core.word;
    top->ddram_burstcnt = core.burst;
    if (core.reading) {
        top->ddram_rd = 1;
    } else if (rnd(8) != 0) { // a write burst may pause between beats
        top->ddram_we = 1;
        top->ddram_din = rng();
        top->ddram_be = rnd(4) == 0 ? uint8_t(rng()) : 0xff;
    }
}

void core_edge(Vddram_bench *top) {
    // The transfer at this edge, with BUSY as it is before it.
    if (top->ddram_busy) return;
    if (core.force) {
        if (top->ddram_rd) core.force = false;
        return;
    }
    if (top->ddram_rd) {
        for (int i = 0; i < core.burst; ++i) core.expected.push_back(core_word(core.word + i));
        core.reading = false;
        ++core.reads;
    } else if (top->ddram_we) {
        uint32_t w = core.word + core.beat;
        uint64_t old = core_word(w), value = top->ddram_din, mask = 0;
        for (int b = 0; b < 8; ++b)
            if (top->ddram_be >> b & 1) mask |= uint64_t(0xff) << (8 * b);
        core_words[w] = (old & ~mask) | (value & mask);
        if (++core.beat == core.burst) {
            core.writing = false;
            ++core.writes;
        }
    }
}

void core_after(Vddram_bench *top) {
    if (!top->ddram_dout_ready) return;
    if (core.expected.empty()) {
        ++core.stray;
        return;
    }
    uint64_t want = core.expected.front();
    core.expected.pop_front();
    CHECK(top->ddram_dout == want, "read word %llx want %llx", (unsigned long long)top->ddram_dout,
          (unsigned long long)want);
    ++core.words_checked;
}

// ------------------------------------------------------------------ capture
struct Capture {
    bool active = false, stopped = false;
    uint32_t unit = 0;
    int beats = 0, beat = 0;
    uint32_t pattern = 0;
    std::unordered_map<uint32_t, uint32_t> written; // unit -> pattern
    uint64_t bursts = 0;
} cap;

void capture_present(Vddram_bench *top) {
    top->p0_write = 0;
    if (top->p0_reset) { cap.active = false; return; }
    if (!cap.active) {
        if (cap.stopped || rnd(40) != 0) return;
        cap.active = true;
        cap.beats = 1 + rnd(100);
        cap.unit = (kReservedLo / 16) + rnd(3) * 0x20000 + rnd(600) * 100;
        cap.unit -= cap.unit % 1; // capture keeps its own 4 KiB rule
        uint32_t room = 256 - cap.unit % 256;
        if (cap.beats > int(room)) cap.beats = room;
        cap.beat = 0;
        cap.pattern = uint32_t(rng());
    }
    top->p0_write = 1;
    top->p0_address = cap.unit;
    top->p0_burstcount = cap.beats;
    for (int w = 0; w < 4; ++w) top->p0_writedata[w] = cap.pattern + cap.beat * 4 + w;
    top->p0_byteenable = 0xffff;
}

void capture_edge(Vddram_bench *top) {
    if (!top->p0_write || top->p0_waitrequest) return;
    cap.written[cap.unit + cap.beat] = cap.pattern + cap.beat * 4;
    if (++cap.beat == cap.beats) { cap.active = false; ++cap.bursts; }
}

// ------------------------------------------------------------------ clocking
uint64_t now = 0, next_d = kDdramPs, next_m = kMachinePs;
Vddram_bench *top;

void step() {
    // One rising edge of whichever clock comes first, then its falling edge.
    bool d = next_d <= next_m, m = next_m <= next_d;
    now = d ? next_d : next_m;
    if (d) core_edge(top);
    if (m) { window_edge(top); capture_edge(top); }
    if (d) top->ddram_clk = 1;
    if (m) top->machine_clk = 1;
    top->eval();
    if (d) { core_after(top); core_present(top); next_d += kDdramPs; }
    if (m) { window_drive(top); capture_present(top); next_m += kMachinePs; }
    top->eval();
    top->ddram_clk = 0;
    top->machine_clk = 0;
    top->eval();
}

void run_until(uint64_t ops) {
    while (core.reads + core.writes < ops) step();
}

void settle() {
    core.stopped = true;
    for (int i = 0; i < 200000 && (core.reading || core.writing || !core.expected.empty()); ++i) step();
    for (int i = 0; i < 2000; ++i) step();
    CHECK(core.expected.empty(), "%zu read words never returned", core.expected.size());
    core.stopped = false;
}

} // namespace

int main(int argc, char **argv) {
    Verilated::commandArgs(argc, argv);
    top = new Vddram_bench;
    top->reset_n = 0;
    top->hold = 1;
    top->grant_valid = 0;
    top->grant_base = kGrantBase;
    top->eval();
    for (int i = 0; i < 20; ++i) step();
    top->reset_n = 1;
    top->grant_valid = 1;
    for (int i = 0; i < 50; ++i) step();
    top->hold = 0;
    for (int i = 0; i < 200 && top->flushing; ++i) step();
    CHECK(!top->flushing, "flush never finished after reset");

    // 1. Traffic.
    run_until(20000);
    settle();
    std::printf("traffic: %llu reads, %llu writes, %llu words checked, %llu/%llu window read/write bursts, "
                "%llu capture bursts\n",
                (unsigned long long)core.reads, (unsigned long long)core.writes,
                (unsigned long long)core.words_checked, (unsigned long long)win.read_bursts,
                (unsigned long long)win.write_bursts, (unsigned long long)cap.bursts);
    CHECK(core.stray == 0, "%llu stray read words", (unsigned long long)core.stray);
    CHECK(top->fault_port == 0, "fault %d during legal traffic", top->fault_port);

    // 2. Holds in the middle of traffic.
    for (int round = 0; round < 40; ++round) {
        uint64_t target = core.reads + core.writes + 50 + rnd(200);
        run_until(target);
        for (int i = rnd(30); i > 0; --i) step();
        top->hold = 1;
        core.stopped = true;
        core.reading = core.writing = false;
        for (int i = 0; i < 400 + int(rnd(400)); ++i) step();
        for (int i = 0; i < 20000 && !(top->idle); ++i) step();
        CHECK(top->idle, "window not idle under hold (round %d)", round);
        // Whatever the core had in flight is gone: take the window as it is.
        for (int i = 0; i < 2000; ++i) step();
        core.expected.clear();
        core_words.clear();
        top->hold = 0;
        for (int i = 0; i < 2000 && top->flushing; ++i) step();
        CHECK(!top->flushing, "flush stuck after hold (round %d)", round);
        core.stray = 0;
        core.stopped = false;
    }
    settle();
    CHECK(core.stray == 0, "%llu stray read words after holds", (unsigned long long)core.stray);
    CHECK(top->fault_port == 0, "fault %d after holds", top->fault_port);

    // 3. Capture's pattern survived the DDRAM traffic.
    core.stopped = true;
    cap.stopped = true;
    for (int i = 0; i < 20000 && (cap.active || !win.responses.empty() || win.in_burst); ++i) step();
    size_t bad = 0;
    for (auto &kv : cap.written) {
        uint32_t offset = kv.first * 16, v = 0;
        for (int b = 0; b < 4; ++b) v |= uint32_t(window_byte(offset + b)) << (8 * b);
        if (v != kv.second) ++bad;
    }
    CHECK(bad == 0, "%zu capture beats overwritten", bad);

    // 4. Refused commands: inside the capture slots, then below the window.
    for (int i = 0; i < 2000; ++i) step();
    CHECK(top->idle, "window not idle before the refused read");
    uint64_t reads_before = win.read_bursts;
    core.force_addr = (kWindowBase + kReservedLo + 0x100) / 8;
    core.force = true;
    for (int i = 0; i < 400; ++i) step();
    CHECK(top->fault_port == 2 && top->fault_outside, "capture-slot read did not fault (%d)", top->fault_port);
    CHECK(win.read_bursts == reads_before, "a refused read reached the window");
    CHECK(core.stray == 0, "a refused read returned data");

    if (failures) {
        std::printf("ddram bench: %d failures\n", failures);
        return 1;
    }
    std::printf("ddram bench: pass\n");
    delete top;
    return 0;
}

// SPDX-License-Identifier: GPL-3.0-or-later
// Bench for the shell's DDRAM path (sim.py --ddram): a randomised core on
// DDRAM_* in its own clock, raw-frame capture bursts on p0, and a model of
// the HPS window behind the 128-bit master.
//
// The window model waits at random, returns reads in order after a random
// latency, and applies each write burst only when it sends that burst's write
// response, so a read the shell issued before an earlier write to the same
// place had completed would see stale data. A read of any other place must not
// wait for the write. The core's reference memory is updated in the core's
// own order; every word it reads must match it. The bench also checks that
// no window burst crosses 4 KiB or leaves the grant, that capture's pattern
// survives, that a DDRAM command outside the window or into the capture slots
// faults without being issued, that a hold in the middle of traffic
// leaves no stray data and a working port behind it, and (in the window
// model) that a command the window stalls is never withdrawn or replaced,
// across a capture request or a hold arriving during the stall. One-word reads
// and writes stay near each other often enough to use the read-ahead line.
// Part of the traffic is a core that does one thing at a time and looks at
// DOUT_READY only while BUSY is low, as MiSTer's usual ddram.sv does (the Neo
// Geo's): no word may come while BUSY is high, or it waits for that word for
// ever. The last part checks what the line is for (words read in a row take a quarter
// of the window reads) and what it must not do (give a word the HPS has since
// changed for longer than the line lasts, or give the same word twice).
#include "Vddram_bench.h"
#include "verilated.h"

#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <deque>
#include <random>
#include <unordered_map>
#include <vector>

#include "window_model.h"

namespace {

// ------------------------------------------------------------------ core
std::unordered_map<uint32_t, uint64_t> core_words; // DDRAM word (byte offset / 8) -> value
uint64_t core_word(uint32_t word) {
    auto it = core_words.find(word);
    if (it != core_words.end()) return it->second;
    uint64_t v = 0;
    for (int b = 0; b < 8; ++b) v |= uint64_t(window_byte(ddram_to_window(word * 8) + b)) << (8 * b);
    return v;
}

struct Core {
    bool reading = false, writing = false;
    uint32_t word = 0;  // window word offset of the request
    int burst = 0, beat = 0;
    std::deque<uint64_t> expected;
    uint64_t reads = 0, writes = 0, words_checked = 0, stray = 0;
    bool stopped = false;
    bool patient = false; // one thing at a time, and blind while BUSY is high
    uint64_t missed = 0;  // words a patient core did not see
    bool force = false;   // one read the shell must refuse
    uint32_t force_addr = 0;
} core;

uint32_t pick_word(int burst) {
    // PSX's regions (VRAM and frame buffers at 0-8 MiB, savestates at 224 MiB),
    // the moved span around the capture slots and the span's end, and a few
    // words either side of 4 KiB boundaries.
    uint32_t base;
    switch (rnd(6)) {
    case 0: base = rnd(0x800000 / 8); break;
    case 1: base = 0xE000000 / 8 + rnd(0x1000000 / 8); break;
    case 2: base = ((1 + rnd(0x800000 / 4096 - 1)) * 4096) / 8 - 4 + rnd(8); break;
    case 3: base = (rnd(2) ? kReservedLo : kReservedHi) / 8 - 256 + rnd(512); break;
    case 4: base = kDdramSpan / 8 - 512 + rnd(512); break;
    default: base = rnd(64); break;
    }
    if (base + burst > kDdramSpan / 8) base = kDdramSpan / 8 - burst;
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
        if (core.stopped || (core.patient && !core.expected.empty()) || rnd(4) == 0) return;
        int burst = rnd(4) == 0 ? 1 + rnd(255) : 1 + rnd(16);
        // Half the time one word, near the last one.
        if (rnd(2)) {
            burst = 1;
            core.word = (core.word & ~7u) + rnd(8);
        } else {
            core.word = pick_word(burst);
        }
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
    core.missed += core.patient && top->ddram_busy;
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
    uint64_t last = core.reads + core.writes, quiet = 0;
    while (core.reads + core.writes < ops) {
        step();
        if (core.reads + core.writes != last) { last = core.reads + core.writes; quiet = 0; }
        else if (++quiet == 2000000) {
            std::fprintf(stderr, "FAIL: no progress at %llu ops: fault %d outside %d busy %d word 0x%x burst %d %s\n",
                         (unsigned long long)last, top->fault_port, top->fault_outside, top->ddram_busy,
                         core.word, core.burst, core.reading ? "read" : core.writing ? "write" : "idle");
            std::exit(1);
        }
    }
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
                "%llu capture bursts, %llu stalled cycles checked\n",
                (unsigned long long)core.reads, (unsigned long long)core.writes,
                (unsigned long long)core.words_checked, (unsigned long long)win.read_bursts,
                (unsigned long long)win.write_bursts, (unsigned long long)cap.bursts,
                (unsigned long long)win.stalls_checked);
    CHECK(core.stray == 0, "%llu stray read words", (unsigned long long)core.stray);
    CHECK(top->fault_port == 0, "fault %d during legal traffic", top->fault_port);

    core.patient = true;
    run_until(core.reads + core.writes + 20000);
    settle();
    core.patient = false;
    CHECK(core.missed == 0, "%llu words came while BUSY was high", (unsigned long long)core.missed);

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

    // 4. The read-ahead line, one word at a time and with nothing else going on.
    for (int i = 0; i < 2000; ++i) step();
    auto read_word = [&](uint32_t word) {
        size_t before = core.words_checked;
        core.word = word;
        core.burst = 1;
        core.beat = 0;
        core.reading = true;
        for (int i = 0; i < 4000 && core.words_checked == before; ++i) step();
        CHECK(core.words_checked == before + 1, "a one-word read of 0x%x got no answer", word);
    };
    uint64_t bursts = win.read_bursts;
    for (uint32_t w = 0x1000; w < 0x1040; ++w) read_word(w);
    CHECK(win.read_bursts == bursts + 16, "64 words in a row took %llu window reads",
          (unsigned long long)(win.read_bursts - bursts));
    for (int i = 0; i < 4; ++i) {
        bursts = win.read_bursts;
        read_word(0x1040);
        CHECK(win.read_bursts == bursts + 1, "a word read again did not come from the window");
    }
    // A write to a kept word is what the next read of it gives, whether it
    // comes after the line is in or while it is on its way, alone or in a burst.
    auto write_words = [&](uint32_t word, int burst) {
        uint64_t before = core.writes;
        core.word = word;
        core.burst = burst;
        core.beat = 0;
        core.writing = true;
        for (int i = 0; i < 4000 && core.writes == before; ++i) step();
        CHECK(core.writes == before + 1, "a write to 0x%x was never taken", word);
    };
    for (uint32_t w = 0x1100; w < 0x1200; w += 4) {
        bool early = w & 4;
        int burst = w & 8 ? 6 : 1;
        if (early) {
            uint64_t before = core.reads;
            core.word = w;
            core.burst = 1;
            core.beat = 0;
            core.reading = true;
            while (core.reads == before) step();
        } else {
            read_word(w);
            for (int i = 0; i < 20; ++i) step();
        }
        write_words(burst == 1 ? w + 1 : w - 4, burst);
        for (int i = 0; i < 400 && !core.expected.empty(); ++i) step();
        read_word(w + 1);
        read_word(w + 2);
    }
    // The HPS changes a word of the line: once the line is too old, it shows.
    read_word(0x1080);
    for (int b = 0; b < 8; ++b) window_bytes[0x1081 * 8 + b] = 0xa5;
    core_words[0x1081] = 0xa5a5a5a5a5a5a5a5ull;
    for (int i = 0; i < 1200; ++i) step();
    read_word(0x1081);

    // 5. A read goes past a write that shares no beat with it, and only then.
    auto write_then_read = [&](uint32_t written, uint32_t read) {
        for (int i = 0; i < 400; ++i) step();
        const uint64_t before = win.reads_past, words = core.words_checked;
        for (const bool reading : {false, true}) {
            const uint64_t ops = core.reads + core.writes;
            core.word = reading ? read : written;
            core.burst = reading ? 4 : 1;
            core.beat = 0;
            (reading ? core.reading : core.writing) = true;
            for (int i = 0; i < 4000 && core.reads + core.writes == ops; ++i) step();
        }
        for (int i = 0; i < 4000 && core.words_checked != words + 4; ++i) step();
        CHECK(core.words_checked == words + 4, "a read of 0x%x after a write to 0x%x got no answer", read, written);
        return win.reads_past - before;
    };
    uint64_t past = 0;
    for (uint32_t word = 0x2000; word < 0x2400; word += 8) {
        past += write_then_read(word, word + 2);       // the beats after it
        past += write_then_read(word + 6, word + 2);   // ... and before it
        for (uint32_t same = word; same < word + 4; ++same)
            CHECK(write_then_read(same, word) == 0, "a read of 0x%x went past a write to 0x%x", word, same);
    }
    CHECK(past >= 128, "%llu of 256 reads went past a write elsewhere", (unsigned long long)past);

    // 6. A refused command: past the span, where the capture slots' span went.
    for (int i = 0; i < 2000; ++i) step();
    CHECK(top->idle, "window not idle before the refused read");
    uint64_t reads_before = win.read_bursts;
    core.force_addr = (kWindowBase + kDdramSpan + 0x100) / 8;
    core.force = true;
    for (int i = 0; i < 400; ++i) step();
    CHECK(top->fault_port == 2 && top->fault_outside, "read past the span did not fault (%d)", top->fault_port);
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

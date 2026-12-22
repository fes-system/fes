// SPDX-License-Identifier: GPL-3.0-or-later
// fes_mister_lpddr between a randomised core and an AXI4 memory that uses all
// the freedom AXI gives it: a write lands at any time between its data and its
// answer, a read samples memory at any time between its command and its data,
// and neither waits for the other. Every word the core reads must be the last
// one it wrote before that read. Commands must hold still until taken, stay
// inside 4 KiB, and carry exactly their beats; a flush must leave nothing owed.
#include "Vfes_mister_lpddr.h"
#include "verilated.h"
#include <algorithm>
#include <array>
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <deque>
#include <map>
#include <random>
#include <set>
#include <vector>

namespace {
using Beat = std::array<std::uint8_t, 32>;
std::mt19937_64 rng(0x4e3634);
bool chance(int percent) { return static_cast<int>(rng() % 100) < percent; }
unsigned below(unsigned n) { return static_cast<unsigned>(rng() % n); }
std::uint64_t now = 0;

[[noreturn]] void fail(const char* what) {
    std::fprintf(stderr, "lpddr_tb: %s at clock %llu\n", what, static_cast<unsigned long long>(now));
    std::exit(1);
}
void check(bool ok, const char* what) { if (!ok) fail(what); }

struct Burst {
    std::uint32_t beat = 0;
    unsigned beats = 0, got = 0;
    std::uint64_t land = 0, answer = 0;
    bool timed = false, landed = false;
    std::vector<std::pair<Beat, std::uint32_t>> data;
};
struct ReadBeat { std::uint32_t beat; std::uint64_t sample, ready; bool sampled = false; Beat data{}; };

struct Word { std::uint64_t value = 0; std::uint8_t unknown = 0; };

struct Profile { int request, write, awready, wready, arready, rvalid; unsigned delay, burst; bool flushes; };

struct Bench {
    Vfes_mister_lpddr dut;
    std::map<std::uint32_t, Beat> memory;
    std::map<std::uint32_t, Word> reference;   // by 64-bit word address in the bank
    std::deque<Burst> writes;
    std::deque<ReadBeat> reads;
    std::deque<Word> expected;
    std::vector<std::uint32_t> partial;        // words of a write burst still being sent
    bool requesting = false, writing = false;
    std::uint32_t address = 0;
    unsigned count = 0, sent = 0;
    std::uint64_t data = 0;
    std::uint8_t enables = 0;
    std::uint64_t words_read = 0, words_written = 0, flush_count = 0;
    std::uint64_t read_taken = 0, latency_sum = 0, latency_count = 0;
    bool first_word = false;
    bool flushing = false;
    std::uint64_t last_land = 0;
    // What the last clock presented and was not taken.
    bool aw_held = false, w_held = false, ar_held = false;
    std::uint32_t aw_address = 0, ar_address = 0;
    unsigned aw_length = 0, ar_length = 0;
    std::array<std::uint32_t, 8> w_data{};
    std::uint32_t w_strobe = 0;

    static std::uint8_t byte_of(const std::uint32_t* words, unsigned i) { return static_cast<std::uint8_t>(words[i / 4] >> (8 * (i % 4))); }

    void land(Burst& burst) {
        for (unsigned i = 0; i < burst.beats; ++i) {
            Beat& to = memory[burst.beat + i];
            for (unsigned b = 0; b < 32; ++b)
                if (burst.data[i].second >> b & 1) to[b] = burst.data[i].first[b];
        }
        burst.landed = true;
    }

    void new_request(const Profile& p) {
        // A few places, all near 4 KiB boundaries, so bursts meet and cross them.
        static const std::uint32_t bases[] = {0x06000000, 0x06000200, 0x06000400, 0x07fffc00, 0x00000064};
        address = bases[below(5)] + below(700) - 100;
        count = chance(50) ? 1 : 1 + below(p.burst);
        // No burst runs past the end of the bank.
        if (address + count > 0x08000000) count = 0x08000000 - address;
        writing = chance(p.write);
        sent = 0;
        requesting = true;
        data = rng();
        enables = chance(70) ? 0xff : static_cast<std::uint8_t>(rng());
    }

    void clock(const Profile& p, bool memory_ready = true) {
        // The core's side, set up before the edge.
        if (flushing) {
            requesting = false;
        } else if (!requesting && chance(p.request)) {
            new_request(p);
        }
        const bool offer = requesting && (sent == 0 || chance(80));
        dut.ddram_we = offer && writing;
        dut.ddram_rd = offer && !writing;
        dut.ddram_addr = address | 0x18000000u * (sent == 0 && chance(50));
        dut.ddram_burstcnt = count;
        dut.ddram_din = data;
        dut.ddram_be = enables;
        dut.flush = flushing;
        dut.calibrated = dut.controller_ready = memory_ready;

        // The memory's side.
        for (auto& burst : writes)
            if (burst.timed && !burst.landed && burst.land <= now) land(burst);
        for (auto& read : reads)
            if (!read.sampled && read.sample <= now) { read.data = memory[read.beat]; read.sampled = true; }
        dut.axi_awready = chance(p.awready);
        dut.axi_wready = chance(p.wready);
        dut.axi_arready = chance(p.arready) && reads.size() < 300;
        dut.axi_bvalid = !writes.empty() && writes.front().landed && writes.front().answer <= now;
        // RVALID must hold once raised: ready times never move, so it does.
        dut.axi_rvalid = !reads.empty() && reads.front().sampled && reads.front().ready <= now;
        for (unsigned w = 0; w < 8; ++w) {
            std::uint32_t value = static_cast<std::uint32_t>(rng());
            if (dut.axi_rvalid) {
                value = 0;
                for (unsigned b = 0; b < 4; ++b) value |= std::uint32_t(reads.front().data[w * 4 + b]) << (8 * b);
            }
            dut.axi_rdata[w] = value;
        }
        dut.ddram_clk = 0;
        dut.machine_clk = now / 3 & 1;   // the shell's slower clock
        dut.eval();

        // AXI rules.
        if (aw_held) check(dut.axi_awvalid && dut.axi_awaddr == aw_address && dut.axi_awlen == aw_length, "AW moved");
        if (ar_held) check(dut.axi_arvalid && dut.axi_araddr == ar_address && dut.axi_arlen == ar_length, "AR moved");
        if (w_held) {
            check(dut.axi_wvalid && dut.axi_wstrb == w_strobe, "W moved");
            for (unsigned w = 0; w < 8; ++w) check(dut.axi_wdata[w] == w_data[w], "W data moved");
        }
        aw_held = dut.axi_awvalid && !dut.axi_awready; aw_address = dut.axi_awaddr; aw_length = dut.axi_awlen;
        ar_held = dut.axi_arvalid && !dut.axi_arready; ar_address = dut.axi_araddr; ar_length = dut.axi_arlen;
        w_held = dut.axi_wvalid && !dut.axi_wready; w_strobe = dut.axi_wstrb;
        for (unsigned w = 0; w < 8; ++w) w_data[w] = dut.axi_wdata[w];

        if (dut.axi_awvalid && dut.axi_awready) {
            check((dut.axi_awaddr & 31) == 0, "AW is not beat aligned");
            check((dut.axi_awaddr & 4095) + 32u * (dut.axi_awlen + 1u) <= 4096, "AW crosses 4 KiB");
            Burst burst;
            burst.beat = dut.axi_awaddr >> 5;
            burst.beats = dut.axi_awlen + 1u;
            writes.push_back(burst);
        }
        if (dut.axi_wvalid && dut.axi_wready) {
            Burst* open = nullptr;
            for (auto& burst : writes) if (burst.got < burst.beats) { open = &burst; break; }
            check(open != nullptr, "write data before its command");
            Beat beat{};
            for (unsigned b = 0; b < 32; ++b) beat[b] = byte_of(&dut.axi_wdata[0], b);
            open->data.emplace_back(beat, dut.axi_wstrb);
            ++open->got;
            check((open->got == open->beats) == static_cast<bool>(dut.axi_wlast), "WLAST is wrong");
            if (dut.axi_wlast) {
                open->timed = true;
                // Writes of one ID land in the order they were sent.
                open->land = last_land = std::max(last_land, now + 1 + below(p.delay));
                open->answer = open->land + 1 + below(p.delay);
            }
        }
        if (dut.axi_bvalid && dut.axi_bready) writes.pop_front();
        if (dut.axi_rvalid && dut.axi_rready) reads.pop_front();
        if (dut.axi_arvalid && dut.axi_arready) {
            check((dut.axi_araddr & 31) == 0, "AR is not beat aligned");
            check((dut.axi_araddr & 4095) + 32u * (dut.axi_arlen + 1u) <= 4096, "AR crosses 4 KiB");
            for (unsigned i = 0; i <= dut.axi_arlen; ++i) {
                ReadBeat read;
                read.beat = (dut.axi_araddr >> 5) + i;
                read.sample = now + 1 + below(p.delay);
                read.ready = read.sample + (chance(p.rvalid) ? 0 : below(p.delay));
                reads.push_back(read);
            }
        }

        // The core's transfers.
        if (!dut.ddram_busy && dut.ddram_we) {
            const std::uint32_t word = (address + sent) & 0x07ffffff;
            Word& held = reference[word];
            for (unsigned b = 0; b < 8; ++b)
                if (enables >> b & 1) {
                    held.value = (held.value & ~(0xffull << (8 * b))) | (data & (0xffull << (8 * b)));
                    held.unknown &= static_cast<std::uint8_t>(~(1u << b));
                }
            partial.push_back(word);
            ++words_written;
            if (++sent == count) { requesting = false; partial.clear(); }
            data = rng();
            enables = chance(70) ? 0xff : static_cast<std::uint8_t>(rng());
        } else if (!dut.ddram_busy && dut.ddram_rd) {
            for (unsigned i = 0; i < count; ++i) expected.push_back(reference[(address + i) & 0x07ffffff]);
            if (expected.size() == count) { read_taken = now; first_word = true; }
            requesting = false;
        }

        dut.ddram_clk = 1;
        dut.eval();
        if (dut.ddram_dout_ready) {
            check(!expected.empty(), "a word nobody asked for");
            const Word want = expected.front();
            expected.pop_front();
            for (unsigned b = 0; b < 8; ++b)
                if (!(want.unknown >> b & 1) &&
                    static_cast<std::uint8_t>(dut.ddram_dout >> (8 * b)) != static_cast<std::uint8_t>(want.value >> (8 * b)))
                    fail("the core read a word it did not write last");
            if (first_word) { latency_sum += now - read_taken; ++latency_count; first_word = false; }
            ++words_read;
        }
        ++now;
    }

    void flush_now(const Profile& p) {
        // The core stops in the middle of whatever it was sending.
        flushing = true;
        ++flush_count;
        requesting = false;
        const unsigned hold = 1 + below(40);
        unsigned waited = 0;
        while (!dut.drained) { clock(p); check(++waited < 20000, "the flush never ended"); }
        check(writes.empty() && reads.empty(), "flushed with a burst still owed");
        for (std::uint32_t word : partial) reference[word].unknown = 0xff;  // written or dropped, not both known
        partial.clear();
        expected.clear();
        first_word = false;
        for (unsigned i = 0; i < hold; ++i) { clock(p); check(dut.ddram_busy, "accepting under flush"); }
        flushing = false;
        while (dut.drained) clock({0, 0, 100, 100, 100, 100, 1, 1, false});
    }

    void drain() {
        const Profile quiet{0, 0, 100, 100, 100, 100, 4, 1, false};
        // Quiet long enough for a queued burst to have shown itself.
        unsigned idle = 0;
        for (unsigned waited = 0; idle < 300; ++waited) {
            clock(quiet);
            idle = requesting || !expected.empty() || !writes.empty() || !reads.empty() ? 0 : idle + 1;
            check(waited < 50000, "the port never finished");
        }
    }
};
}  // namespace

int main(int argc, char** argv) {
    Verilated::commandArgs(argc, argv);
    Bench bench;
    // No memory: the port refuses everything, and a flush still ends.
    for (int i = 0; i < 200; ++i) {
        bench.clock({100, 50, 100, 100, 100, 100, 4, 8, false}, false);
        check(bench.dut.ddram_busy, "accepting without memory");
    }
    bench.requesting = false;
    bench.flushing = true;
    for (int i = 0; i < 20; ++i) bench.clock({0, 0, 100, 100, 100, 100, 1, 1, false}, false);
    check(bench.dut.drained, "a flush without memory never ended");
    bench.flushing = false;
    for (int i = 0; i < 20; ++i) bench.clock({0, 0, 100, 100, 100, 100, 1, 1, false});

    // Memory's data is whatever it holds before the core writes it.
    auto unknown = [&] { for (auto base : {0x06000000u, 0x06000200u, 0x06000400u, 0x07fffc00u, 0x00000064u})
        for (std::uint32_t i = 0; i < 1024; ++i) bench.reference[(base + i - 100) & 0x07ffffff].unknown = 0xff; };
    unknown();
    const Profile profiles[] = {
        {100, 50, 100, 100, 100, 100, 1, 8, false},
        {100, 50, 100, 100, 100, 100, 30, 8, false},
        {90, 60, 40, 40, 40, 50, 60, 255, false},
        {100, 90, 20, 90, 90, 90, 100, 40, false},
        {100, 90, 90, 15, 90, 90, 20, 255, false},
        {100, 20, 90, 90, 20, 30, 40, 255, false},
        {60, 50, 70, 70, 70, 70, 40, 4, true},
        {100, 70, 30, 30, 70, 50, 50, 255, true},
    };
    for (const Profile& p : profiles)
        for (int i = 0; i < 400000; ++i) {
            bench.clock(p);
            if (p.flushes && below(700) == 0) bench.flush_now(p);
        }
    bench.drain();

    // The clocks the port itself adds to a lone read: sampled one clock after
    // the command and ready in that same clock.
    bench.latency_sum = bench.latency_count = 0;
    const Profile alone{0, 0, 100, 100, 100, 100, 1, 1, false};
    for (int i = 0; i < 200; ++i) {
        bench.new_request(alone);
        bench.writing = false;
        bench.drain();
    }
    std::printf("lpddr_tb: %llu words written, %llu read, %llu flushes; a lone read of a memory that answers in 1 clock takes %.2f clocks\n",
                static_cast<unsigned long long>(bench.words_written), static_cast<unsigned long long>(bench.words_read),
                static_cast<unsigned long long>(bench.flush_count), double(bench.latency_sum) / double(bench.latency_count));
    return 0;
}

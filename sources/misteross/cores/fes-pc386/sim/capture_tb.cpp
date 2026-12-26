// SPDX-License-Identifier: MIT
// Observe actual Avalon transactions for FIFO overflow, torn reads and odd-width frames.
#include "Vvga_capture_top.h"
#include "verilated.h"

#include <array>
#include <cstdint>
#include <cstdio>
#include <set>
#include <stdexcept>
#include <vector>

namespace {
constexpr unsigned base = 0x06140000, slot_words = 0x40000, trailer = slot_words - 8;
constexpr uint64_t initial_clock = 0x147000000ull;

void require(bool ok, const char *message) {
    if (!ok) throw std::runtime_error(message);
}

struct Slot {
    std::vector<uint64_t> payload = std::vector<uint64_t>(400 * 4, ~0ull);
    uint32_t token = 0xdeadbeef, crc = 0;
    uint64_t stamp = 0;
    bool have_stamp = false, have_crc = false;
};

class Bench {
public:
    Vvga_capture_top top;
    unsigned cycles = 0, clears = 0, commits = 0, last_token = 0;
    std::array<Slot, 3> slots;
    std::set<uint64_t> frame_starts;

    void step() {
        top.clk = 0;
        top.system_clocks = initial_clock + cycles;
        top.colour = cycles & 0x3ffff;
        top.eval();
        if (!top.reset && top.cap_write && !top.cap_waitrequest) write();
        top.clk = 1;
        top.eval();
        if (top.frame_start) frame_starts.insert(top.system_clocks);
        top.clk = 0;
        top.eval();
        ++cycles;
    }

    template <typename Condition>
    void run_until(Condition condition, unsigned limit, const char *message) {
        const auto deadline = cycles + limit;
        while (!condition() && cycles < deadline) step();
        require(condition(), message);
    }

private:
    unsigned burst_index = 0;

    void write() {
        const unsigned address = top.cap_address - base;
        require(address < 3 * slot_words, "capture wrote outside the three slots");
        auto &slot = slots.at(address / slot_words);
        const unsigned offset = address % slot_words;
        const uint64_t data = top.cap_writedata;
        if (offset < trailer) {
            require(slot.token == 0, "pixel overwrite without invalidation");
            slot.payload.at(offset + burst_index) = data;
            if (++burst_index == top.cap_burstcount) burst_index = 0;
            return;
        }
        require(burst_index == 0 && top.cap_burstcount == 1, "trailer cut into a pixel burst");
        if (offset == trailer && data == 0) {
            slot.token = 0;
            slot.have_stamp = slot.have_crc = false;
            ++clears;
        } else if (offset == trailer + 1) {
            require(slot.token == 0 && frame_starts.count(data), "timestamp differs from source SOF");
            slot.stamp = data;
            slot.have_stamp = true;
        } else if (offset == trailer + 2) {
            require(slot.token == 0 && slot.have_stamp && uint32_t(data) == 0x31435646, "invalid signature");
            slot.crc = data >> 32;
            slot.have_crc = true;
        } else {
            require(offset == trailer && slot.token == 0 && slot.have_crc, "out-of-order publication");
            const unsigned width = (data >> 32) & 0xffff, height = data >> 48;
            require(width == 729 && height == 3, "unexpected capture geometry");
            // Independent byte-at-a-time reference, skipping padding at the end of each odd row.
            uint32_t crc = ~0u;
            bool lit = false;
            for (unsigned y = 0; y < height; ++y) for (unsigned x = 0; x < width; ++x) {
                const uint32_t pixel = slot.payload.at(400 * y + x / 2) >> (32 * (x % 2));
                lit |= pixel != 0;
                for (unsigned byte = 0; byte < 4; ++byte) {
                    crc ^= (pixel >> (8 * byte)) & 0xff;
                    for (unsigned bit = 0; bit < 8; ++bit)
                        crc = (crc >> 1) ^ ((crc & 1) ? 0xedb88320u : 0);
                }
            }
            require(lit && ~crc == slot.crc, "published CRC differs from active pixel bytes");
            slot.token = uint32_t(data);
            require(slot.token > last_token, "reused publication token");
            last_token = slot.token;
            ++commits;
        }
    }
};
}  // namespace

int main(int argc, char **argv) {
    Verilated::commandArgs(argc, argv);
    try {
        Bench bench;
        bench.top.reset = 1;
        bench.top.short_frame = 0;
        bench.top.extend_display = 0;
        bench.top.cap_waitrequest = 0;
        for (unsigned i = 0; i < 8; ++i) bench.step();
        bench.top.reset = 0;
        bench.run_until([&]{ return bench.clears >= 4; }, 100000, "startup did not clear all tokens and select a slot");
        for (const auto &slot : bench.slots) require(!slot.token, "stale slot survived initialization");

        bench.top.cap_waitrequest = 1;
        bench.run_until([&]{ return bench.top.capture_drops > 0; }, 100000, "capture drop not forced");
        const unsigned damaged = bench.top.frame_count;
        bench.top.cap_waitrequest = 0;
        bench.run_until([&]{ return bench.top.frame_count != damaged; }, 100000, "damaged frame did not drain");
        require(bench.commits == 0 && bench.top.frame_sequence == 0, "damaged frame published");

        bench.run_until([&]{ return bench.commits == 1; }, 100000, "capture did not recover");
        const auto slot = bench.top.frame_buffer;
        const auto token = bench.slots.at(slot).token;
        bench.run_until([&]{ return bench.slots.at(slot).token != token; }, 200000, "slow reader never saw slot reuse");
        require(bench.slots.at(slot).token == 0, "slow reader cannot detect active rewrite");
        bench.run_until([&]{ return bench.commits >= 4; }, 200000, "publication stopped");

        // A hold and release can occur in the same configured FPGA lifetime.
        // Its outstanding software reader must never confuse two generations.
        bench.top.reset = 1;
        for (unsigned i = 0; i < 8; ++i) bench.step();
        const unsigned before = bench.commits;
        bench.top.reset = 0;
        bench.run_until([&]{ return bench.commits > before; }, 100000, "capture failed after hold");
        // #955: the BIOS can raise vertical display end during blanking.
        // Line 3 is already blank, but line 4 becomes visible again before SOF.
        // The published surface must stay immutable until the next capture.
        bench.top.extend_display = 1;
        const unsigned starts = bench.frame_starts.size();
        bench.run_until([&]{ return bench.frame_starts.size() > starts; }, 100000, "missing next SOF");
        bench.top.extend_display = 0;
        bench.run_until([&]{ return bench.commits >= before + 3; }, 150000, "capture stuck after mode change");
        // Mode 12h -> 13h writes vertical total before display end.
        // Wrap while still visible, with exactly 320 beats per 640-dot row.
        // All bursts are out by SOF, but the last descriptor is still due.
        const unsigned sequence = bench.top.frame_sequence;
        bench.run_until([&]{ return bench.top.frame_start; }, 100000, "missing graphics SOF");
        bench.top.short_frame = 1;
        bench.step();
        bench.run_until([&]{ return bench.top.frame_start; }, 100000, "missing early wrap");
        bench.top.short_frame = 0;
        bench.run_until([&]{ return bench.commits >= before + 5; }, 200000, "capture stuck after early wrap");
        require(bench.top.frame_sequence == sequence + 2, "truncated frame published");
        std::printf("PASS capture drop recovery, frame ownership, CRC and timestamps: %u completed frames\n", bench.commits);
    } catch (const std::exception &error) {
        std::printf("FAIL %s\n", error.what());
        return 1;
    }
    return 0;
}

// SPDX-License-Identifier: GPL-3.0-or-later
// Drive the real CPU, checkpoint reader, clock crossing and posted FIFO.
// An independent clock model checks both sides of each executing CPU edge.
#include "Vtb_timer.h"
#include "verilated.h"

#include <algorithm>
#include <array>
#include <cstdint>
#include <cstdio>
#include <cstring>
#include <deque>
#include <stdexcept>
#include <vector>

static void check(bool ok, const char* message) {
    if (!ok) throw std::runtime_error(message);
}

static void test_timer(bool fast) {
    constexpr uint32_t entry = 0x100000, address = 0x30004, start = 0xfffffffc;
    std::vector<uint8_t> code;
    auto byte = [&](uint8_t v) { code.push_back(v); };
    auto word = [&](uint32_t x) {
        for (int j = 0; j < 4; ++j) byte(x >> (8 * j));
    };
    auto sample = [&]() {
        byte(0xa1); word(address);      // mov eax, [timer]
        byte(0xa3); word(0xd0000104);   // mov [BAR + 104h], eax
    };
    auto status = [&]() {
        byte(0xa1); word(0xd0000000);
        byte(0xa3); word(0xd000010c);
    };
    auto swap = [&]() { byte(0xa3); word(0xd0000128); };
    auto loop = [&]() { byte(0x49); byte(0x75); }; // dec ecx, jnz rel8
    auto delay = [&]() { byte(0xb9); word(1080000); loop(); byte(0xfd); };

    // The crossing FIFO can accept 1,024 words and prefetch one. Block
    // the first swap across two wall-clock ticks, then release the FIFO.
    sample(); status();
    byte(0xbf); word(0xd0000108);
    byte(0xb9); word(1023);
    byte(0x89); byte(7); loop(); byte(0xfb);
    swap(); status(); sample();
    delay(); status(); sample(); swap();
    delay(); sample(); swap();
    sample(); swap(); sample();
    delay(); sample(); swap();
    byte(0x0f); byte(0x0b); // UD2, unreachable after the final swap
    std::array<uint32_t,32> header{};
    header[0] = 0x32335846;
    header[1] = header[13] = entry;
    header[2] = 0x202;
    header[3] = 0x30;
    header[8] = 0x180000;
    header[12] = 0x37f;
    header[14] = entry + code.size();
    header[15] = address;
    header[16] = start;
    header[17] = 5;
    header[18] = fast;
    code.resize(256);

    Vtb_timer d;
    unsigned submitted = 0, delivered = 0, stall = 0, markers = 0, service = 0;
    uint64_t clocks = 0;
    unsigned phase = 29, reports = 0, queued_at_swap = 0;
    std::vector<uint32_t> samples;
    std::vector<unsigned> costs;
    std::deque<uint64_t> posts;
    d.cpu_clk = d.clk = d.run = d.ready = d.cpu_ack = 0;
    d.reset = 1;
    d.eval();
    auto expect = [&]() -> uint32_t {
        return start + (fast ? 2 * (submitted + 1) : uint32_t(clocks * 60 / 125000000));
    };
    auto check_time = [&]() {
        check(d.ticks == expect(), "guest timer");
        check(d.elapsed == clocks && d.number == submitted, "guest counters");
    };
    for (unsigned cycles = 0; cycles < 14000000 && delivered < 5; ++cycles) {
        d.reset = cycles < 64;
        d.run = cycles > 127;
        // The card runs at 188/3 MHz while the CPU runs at 125 MHz.
        phase += 188;
        if (phase >= 375) {
            phase -= 375;
            // Pause delivery again after accepting the first swap.
            // A status read must finish even if its own result post
            // cannot be sent yet. No snapshot word consumes a credit.
            d.ready = clocks >= 4350000 && cycles % 7 != 0 &&
                      !(submitted == 1 && clocks < 4351800);
            d.cpu_ack = d.cpu_request && cycles % 5 != 0;
            if (d.cpu_ack) {
                check(!d.cpu_store, "unexpected store");
                if (d.cpu_line < 0x100000) {
                    check(d.cpu_line >= 0xffffc, "header bounds");
                    std::copy_n(header.data() + (d.cpu_line - 0xffffc)*8, 8, &d.cpu_reply[0]);
                } else {
                    unsigned offset = 32 * (d.cpu_line - 0x100000);
                    check(offset >= entry && offset+32 <= entry+code.size(), "instruction bounds");
                    std::memcpy(&d.cpu_reply[0], code.data() + (offset-entry), 32);
                }
            }
            d.eval();
            if (d.ready && d.valid) {
                if (d.word >> 56) {
                    check(!((d.word >> 55) & 1), "marker trap");
                    check(((d.word >> 52) & 7) == costs.at(delivered), "service class");
                    ++markers;
                } else {
                    check(!posts.empty() && posts.front() == d.word, "FIFO order");
                    posts.pop_front();
                    if ((d.word >> 32) == 0x128) ++delivered;
                    check(markers == 12 * delivered, "unexpected marker count");
                }
            }
            d.clk = 1; d.eval();
            d.clk = d.cpu_ack = 0;
        }
        d.eval();
        bool exec = d.executing;
        if (exec) {
            check(!d.fault, "IA-32 trap");
            check_time();
            if (d.waiting_swap) {
                ++stall;
                check(!d.completed, "stalled swap advanced");
            }
            if (d.accepted) {
                if (d.post_addr == 0x10c) {
                    const uint32_t expected[] = {
                        0x0fffe23f, 0x1000023f | ((65535u - queued_at_swap) << 12), 0x0ffff03f
                    };
                    check(reports < 3 && d.post_data == expected[reports], "posted status");
                    ++reports;
                }
                if (d.post_addr == 0x104) {
                    check(d.post_data == expect(), "guest read the wrong tick");
                    samples.push_back(d.post_data);
                }
                check((d.post_addr == 0x128) == bool(d.completed), "wrong swap decode");
                posts.push_back((uint64_t(d.post_addr) << 32) | d.post_data);
            }
            if (d.completed) {
                ++submitted;
                if (submitted == 1) queued_at_swap = posts.size();
                // Only the DDR window remains in this fixed-credit design.
                // Require both former credit-change bits to stay clear.
                costs.push_back(service >= (125000000 / 60) * 9 / 16 ? 4u : 0u);
                service = 0;
            } else if (!d.blocked) {
                ++service;
            }
            ++clocks;
        }
        d.cpu_clk = 1; d.eval();
        d.cpu_clk = 0; d.eval();
        if (exec) check_time();
    }
    check(reports == 3 && queued_at_swap > 1000, "missing posted status coverage");
    check(stall > 4100000 && clocks > 10416667, "missing stall or timer wrap");
    check(submitted == 5 && delivered == 5 && posts.empty(), "missing swaps");
    std::vector<uint32_t> want = fast
        ? std::vector<uint32_t>{start+2,start+4,start+4,start+6,start+8,start+10,start+10}
        : std::vector<uint32_t>{start,start+2,start+3,start+4,start+4,start+4,start+5};
    check(samples == want, "wrong guest samples");
    std::printf("PASS timer %s, %llu CPU clocks, %u swap-stall clocks, %u swaps, %zu reads\n",
                fast ? "two ticks per swap" : "real-time 60 Hz",
                static_cast<unsigned long long>(clocks), stall, delivered, samples.size());
    d.final();
}

int main(int argc, char** argv) {
    Verilated::commandArgs(argc, argv);
    test_timer(false);
    test_timer(true);
}

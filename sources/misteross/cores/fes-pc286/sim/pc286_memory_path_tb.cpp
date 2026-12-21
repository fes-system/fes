// SPDX-License-Identifier: MIT
// Compare a cold instruction stream with fast and slow DDR responses.
#include "Vpc286_memory_path_tb.h"

#include <cstdint>
#include <cstdio>
#include <stdexcept>
#include <vector>

namespace {
void require(bool ok, const char *why) {
    if (!ok) throw std::runtime_error(why);
}

struct Result {
    unsigned guest_clocks = 0;
    unsigned code_waits = 0;
    unsigned code_reads = 0;
    unsigned data_reads = 0;
    unsigned data_writes = 0;
};

Result run(unsigned latency) {
    Vpc286_memory_path_tb top;
    std::vector<uint8_t> ram(4 << 20);
    Result result;
    unsigned clock = 0;
    unsigned reply_clock = 0;
    unsigned reply_address = 0;
    bool pending = false;

    auto edge = [&] {
        top.clk = 0;
        top.p0_waitrequest = 0;
        top.p0_readdatavalid = pending && clock == reply_clock;
        if (top.p0_readdatavalid) {
            for (unsigned word = 0; word < 4; ++word) {
                unsigned address = reply_address + 4 * word;
                top.p0_readdata[word] = uint32_t(ram[address]) | (uint32_t(ram[address + 1]) << 8) |
                                        (uint32_t(ram[address + 2]) << 16) | (uint32_t(ram[address + 3]) << 24);
            }
            pending = false;
        }
        top.eval();
        if (top.cpu_enabled && top.cpu_tick) {
            ++result.guest_clocks;
            if (top.phase == 2 && top.status == 13 && !top.complete) ++result.code_waits;
        }
        if (top.p0_read) {
            require(!pending && top.p0_burstcount == 1, "unexpected DDR read");
            require(top.p0_address >= 0x3400000 && top.p0_address < 0x3440000, "DDR read address");
            reply_address = (top.p0_address - 0x3400000) * 16;
            reply_clock = clock + latency;
            pending = true;
            if (top.cpu_enabled) {
                if (top.status == 13) ++result.code_reads;
                else if (top.status == 5) ++result.data_reads;
            }
        }
        if (top.p0_write && top.p0_address >= 0x3400000 && top.p0_address < 0x3440000) {
            if (top.cpu_enabled && top.status == 6) ++result.data_writes;
            unsigned address = (top.p0_address - 0x3400000) * 16;
            for (unsigned byte = 0; byte < 16; ++byte) {
                if (top.p0_byteenable & (1u << byte))
                    ram[address + byte] = uint8_t(top.p0_writedata[byte / 4] >> (8 * (byte % 4)));
            }
        }
        top.clk = 1;
        top.eval();
        ++clock;
    };

    top.reset = 1;
    top.cpu_enabled = 0;
    for (unsigned i = 0; i < 4; ++i) edge();
    top.reset = 0;
    while (!top.ready && clock < 500000) edge();
    require(top.ready, "memory clear did not complete");
    // The repeated reads share one data line while the instructions cross
    // many code lines. Stores exercise write-through without evicting data.
    std::vector<uint8_t> program{0xbb, 0x00, 0x08}; // mov bx,0800h
    for (unsigned i = 0; i < 96; ++i) {
        program.insert(program.end(), {0x8b, 0x07, 0x89, 0x47, 0x02});
    }
    program.push_back(0xf4);
    for (unsigned i = 0; i < program.size(); ++i) ram[0x100 + i] = program[i];
    ram[0x800] = 0xa5;
    ram[0x801] = 0x5a;
    top.cpu_enabled = 1;
    for (unsigned i = 0; i < 1000000 && !top.halted && !top.unsupported; ++i) edge();
    require(top.halted && !top.unsupported, "CPU did not finish memory program");
    require(ram[0x802] == 0xa5 && ram[0x803] == 0x5a, "DDR write-through lost data");
    top.final();
    return result;
}
}

int main() {
    try {
        Result fast = run(2);
        Result slow = run(19);
        std::printf("fast ticks=%u fetch_wait=%u code_reads=%u data_reads=%u data_writes=%u\n",
                    fast.guest_clocks, fast.code_waits, fast.code_reads, fast.data_reads, fast.data_writes);
        std::printf("slow ticks=%u fetch_wait=%u code_reads=%u data_reads=%u data_writes=%u\n",
                    slow.guest_clocks, slow.code_waits, slow.code_reads, slow.data_reads, slow.data_writes);
        require(slow.code_reads == fast.code_reads && slow.code_reads >= 30, "code line fill count");
        require(slow.data_reads == fast.data_reads && slow.data_reads == 1, "cached operand reads");
        require(slow.data_writes == fast.data_writes && slow.data_writes == 96, "write-through stores");
        require(slow.code_waits > fast.code_waits && slow.guest_clocks > fast.guest_clocks,
                "slow DDR did not extend instruction fetch");
        std::puts("PC286 memory path timing PASS");
        return 0;
    } catch (const std::exception &error) {
        std::fprintf(stderr, "PC286 memory path timing FAIL: %s\n", error.what());
        return 1;
    }
}

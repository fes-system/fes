#pragma once
// Execute original x86 byte streams through the two-wide interface. The memory
// model changes state strictly on a successful ready/valid store transaction.
#include "Vpcp5_uv.h"

#include <algorithm>
#include <array>
#include <cstdint>
#include <cstdio>
#include <random>
#include <stdexcept>
#include <vector>

using Bytes = std::vector<uint8_t>;

static void check(bool value, const char* message) {
    if (!value) throw std::runtime_error(message);
}

static void append32(Bytes& bytes, uint32_t value) {
    for (int i = 0; i < 4; ++i) bytes.push_back(value >> (8*i));
}

struct Machine {
    Vpcp5_uv cpu;
    Bytes code;
    std::array<uint8_t,256 * 1024> mem{};
    std::vector<unsigned> retired;
    unsigned writes = 0, pairs = 0, mem_u = 0, mem_v = 0;
    bool overlap = false;
    // How the memory answers an announced pair of loads: never, always, or
    // at random. both counts the replies that answered two.
    enum { PairNever, PairAlways, PairRandom } pair_answers = PairAlways;
    unsigned both = 0, halves = 0;
    bool pair_announced = false;
    uint32_t pair_addr = 0, pair_second = 0, pair_seed = 0x2545f491;
    bool pair_write = false;
    // How the memory answers a load sent from decode: with the bytes it held
    // on that clock, the earliest a real memory could have read them, a
    // fixed count of clocks later. EarlyOff withholds early_enable.
    enum { EarlyOff, EarlyNever, EarlyAlways, EarlyRandom } early_answers = EarlyAlways;
    // The stages a packet crosses between decode and execute.
    static constexpr unsigned TRANSIT = 2;
    static constexpr unsigned EARLY_CLOCKS = TRANSIT + 1;
    struct Early { bool hit = false, pair = false; uint32_t data = 0, second = 0; };
    std::array<Early,EARLY_CLOCKS> early{};
    unsigned early_sent = 0, early_hits = 0;
    uint32_t early_seed = 0x9e3779b9;
    // A store sent from decode is answered with a promise as a load is with
    // data, and a store committed on that promise is written on its clock
    // and has no reply. The memory is busy, or without room, at random
    // when store_refusals.
    unsigned commits = 0, promises = 0;
    bool store_refusals = false;
    uint32_t refusal_seed = 0x1234567;

    explicit Machine(Bytes program = {}, bool pairing = true) : code(std::move(program)) {
        cpu.clk = 0;
        cpu.reset = 1;
        cpu.redirect_valid = 0;
        cpu.advance_external = 0;
        cpu.scalar_gpr_we = 0;
        cpu.scalar_flags_we = 0;
        cpu.pair_enable = pairing;
        step();
        cpu.reset = 0;
    }

    uint32_t reg(unsigned index) {
        cpu.debug_reg = index;
        cpu.eval();
        return cpu.debug_data;
    }

    void offer(unsigned limit) {
        unsigned bytes = cpu.pc < code.size() ? std::min<size_t>(limit, code.size()-cpu.pc) : 0;
        cpu.insn_count = bytes;
        for (int i=0; i<4; ++i) cpu.insn_bytes[i] = 0;
        for (unsigned i=0; i<bytes; ++i)
            cpu.insn_bytes[i/4] |= uint32_t(code[cpu.pc+i]) << (8*(i%4));
        cpu.eval();
    }

    // One clock. Returns whether a memory request waited on this clock.
    bool tick(unsigned limit, bool ready, bool fault) {
        cpu.clk = 0;
        offer(limit);
        cpu.mem_ready = ready;
        cpu.mem_fault = fault;
        cpu.mem_rdata = 0;
        cpu.mem_pair_done = 0;
        cpu.mem_second_rdata = 0;
        cpu.early_enable = early_answers != EarlyOff;
        cpu.early_hit = 0;
        cpu.early_pair = 0;
        cpu.early_void = 0;
        refusal_seed = refusal_seed * 1664525u + 1013904223u;
        cpu.store_busy = store_refusals && (refusal_seed >> 16 & 7) == 0;
        cpu.store_room = !(store_refusals && (refusal_seed >> 20 & 7) == 0);
        cpu.eval();
        bool access = cpu.mem_valid;
        // An early answer shares a clock with a request's reply only if
        // that is a store's, which has no data.
        Early due = early[0];
        std::move(early.begin()+1, early.end(), early.begin());
        early.back() = Early{};
        if (due.hit && !(access && ready && !cpu.mem_write)) {
            cpu.early_hit = 1;
            cpu.mem_rdata = due.data;
            cpu.early_pair = due.pair;
            cpu.mem_second_rdata = due.second;
            ++early_hits;
        }
        if (cpu.redirect_valid) pair_announced = false;
        cpu.eval();
        const bool commit = cpu.mem_commit;
        if (commit) {
            // No reply comes with a committed store, and none follows it.
            check(access && cpu.mem_write && !cpu.redirect_valid, "a commit without its store");
            cpu.mem_ready = 0;
            cpu.mem_fault = 0;
            ready = true;
            fault = false;
            ++commits;
        }
        if (access && ready && !fault) {
            unsigned n = cpu.mem_be == 1 ? 1 : cpu.mem_be == 3 ? 2 : 4;
            check(cpu.mem_be == 1 || cpu.mem_be == 3 || cpu.mem_be == 15, "invalid byte enable");
            check(cpu.mem_addr <= mem.size()-n, "memory address out of fixture bounds");
            for (unsigned i=0; i<n; ++i) {
                uint8_t& byte = mem[cpu.mem_addr+i];
                if (cpu.mem_write) byte = cpu.mem_wdata >> (8*i);
                else cpu.mem_rdata |= uint32_t(byte) << (8*i);
            }
            if (cpu.mem_write) ++writes;
            if (pair_announced) {
                check(cpu.mem_write == pair_write && cpu.mem_addr == pair_addr, "announced pair was not requested");
                pair_seed = pair_seed * 1664525u + 1013904223u;
                if (commit || pair_answers == PairAlways || (pair_answers == PairRandom && (pair_seed >> 16 & 1))) {
                    cpu.mem_pair_done = !commit;
                    for (unsigned i=0; i<4 && (pair_addr&~15u)+pair_second+i < mem.size(); ++i) {
                        uint8_t& byte = mem[(pair_addr&~15u)+pair_second+i];
                        if (pair_write) byte = cpu.mem_second_wdata >> (8*i);
                        else cpu.mem_second_rdata |= uint32_t(byte) << (8*i);
                    }
                    if (pair_write) ++writes;
                    ++both;
                } else ++halves;
            }
        }
        if (access && ready) pair_announced = false;
        cpu.eval();
        if (cpu.announce) {
            pair_announced = cpu.announce_pair;
            pair_addr = cpu.announce_addr;
            pair_write = cpu.announce_write;
            pair_second = cpu.announce_second;
        }
        if (cpu.early_announce) {
            ++early_sent;
            check(early_answers != EarlyOff, "early load sent while disabled");
            unsigned n = cpu.early_be == 1 ? 1 : cpu.early_be == 3 ? 2 : 4;
            uint32_t at = cpu.early_addr, line = at & ~15u;
            early_seed = early_seed * 1664525u + 1013904223u;
            Early& e = early.back();
            // A memory that would make a request wait or fault has no early answer.
            e.hit = ready && !fault && (at & 15) + n <= 16 && line + 16 <= mem.size() &&
                    (early_answers == EarlyAlways || (early_answers == EarlyRandom && (early_seed >> 16 & 3)));
            for (unsigned i=0; e.hit && !cpu.early_write && i<n; ++i) e.data |= uint32_t(mem[at+i]) << (8*i);
            if (e.hit && cpu.early_write) {
                // A promise covers the second store of a pair, and is not
                // given to a pair this memory would answer singly.
                if (cpu.early_dual) {
                    pair_seed = pair_seed * 1664525u + 1013904223u;
                    e.hit = pair_answers == PairAlways || (pair_answers == PairRandom && (pair_seed >> 16 & 1));
                }
                e.pair = e.hit && cpu.early_dual;
                promises += e.hit;
            } else if (e.hit && cpu.early_dual) {
                pair_seed = pair_seed * 1664525u + 1013904223u;
                e.pair = pair_answers == PairAlways || (pair_answers == PairRandom && (pair_seed >> 16 & 1));
                for (unsigned i=0; e.pair && i<4 && line+cpu.early_second+i < mem.size(); ++i)
                    e.second |= uint32_t(mem[line+cpu.early_second+i]) << (8*i);
                ++(e.pair ? both : halves);
            }
        }
        cpu.clk = 1;
        cpu.eval();
        if (cpu.retire_count) retired.push_back(cpu.retire_pc0);
        if (cpu.retire_count == 2) {
            retired.push_back(cpu.retire_pc1);
            ++pairs;
            if (access) {
                if (code[cpu.retire_pc0] == 0x89) ++mem_u;
                if (code[cpu.retire_pc1] == 0x89) ++mem_v;
            }
        }
        cpu.clk = 0;
        cpu.eval();
        return access && !ready;
    }

    // Advance to the next architectural event: a retirement, a stop, a
    // waiting transfer, or an idle clock. Unless overlap is set, no bytes
    // are offered while a packet executes, so pc is architectural on return.
    void step(unsigned limit=16, bool ready=true, bool fault=false) {
        for (;;) {
            bool waited = tick(overlap || !cpu.busy ? limit : 0, ready, fault);
            if (cpu.retire_count || cpu.stopped || !cpu.busy || waited) break;
        }
    }

    void run(unsigned max=100000) {
        while (!cpu.stopped && max--) step();
        check(cpu.stopped && cpu.stop_reason == 1, "program did not side-exit on sentinel");
    }

    void resume(uint32_t pc) {
        cpu.redirect_pc = pc;
        cpu.redirect_valid = 1;
        step();
        cpu.redirect_valid = 0;
        check(!cpu.stopped && cpu.retire_count == 0 && cpu.pc == pc, "redirect");
    }
};

// SPDX-License-Identifier: GPL-3.0-or-later
// fes_68070_cpu against an independent instruction-level emulator, one
// instruction at a time. Both start from the same random memory and
// registers; after every instruction the registers, both stack pointers, the
// status register and every byte either side wrote must agree.
//
// The oracle is Musashi (scripts/fes_68070_oracle.py provisions it at a
// pinned revision; none of it is in this repository). It is linked as a
// compiled library through m68k.h, set to 68010: that type has the 68000's instruction
// results and the four-word format 0 frame the 68070 shares. Musashi's own
// SCC68070 type decodes 68020 extension words and shift flags, which the
// 68070 does not have. Where the 68010 and 68070 differ the streams leave the
// instruction out: the 68010's extra instructions, MOVE from SR (privileged
// on the 68010 only) and RTE (the long formats differ).
// It does not model address errors, so a case ends when
// the engine takes a bus or address error, as it does at a STOP or a halt.
// What the 68070 defines differently from the oracle is listed in
// `adopted` below with its data sheet reference, and checked by cpu_tb.cpp
// instead.
//
// Usage: lockstep [first seed] [seeds] [instructions per seed]
#include "m68070_bench.h"

extern "C" {
#include "m68k.h"
}

#include <algorithm>
#include <cstdio>
#include <cstdlib>
#include <map>
#include <random>
#include <string>

namespace {

std::vector<uint8_t> reference(m68070::MEMORY_BYTES, 0);
std::vector<uint32_t> reference_written;

uint32_t mask(uint32_t address) { return address & (m68070::MEMORY_BYTES - 1); }

}  // namespace

extern "C" {
unsigned int m68k_read_memory_8(unsigned int address) { return reference[mask(address)]; }
unsigned int m68k_read_memory_16(unsigned int address) {
    return reference[mask(address)] << 8 | reference[mask(address + 1)];
}
unsigned int m68k_read_memory_32(unsigned int address) {
    return m68k_read_memory_16(address) << 16 | m68k_read_memory_16(address + 2);
}
unsigned int m68k_read_disassembler_8(unsigned int address) { return m68k_read_memory_8(address); }
unsigned int m68k_read_disassembler_16(unsigned int address) { return m68k_read_memory_16(address); }
unsigned int m68k_read_disassembler_32(unsigned int address) { return m68k_read_memory_32(address); }
void m68k_write_memory_8(unsigned int address, unsigned int value) {
    reference[mask(address)] = uint8_t(value);
    reference_written.push_back(mask(address));
}
void m68k_write_memory_16(unsigned int address, unsigned int value) {
    m68k_write_memory_8(address, value >> 8);
    m68k_write_memory_8(address + 1, value);
}
void m68k_write_memory_32(unsigned int address, unsigned int value) {
    m68k_write_memory_16(address, value >> 16);
    m68k_write_memory_16(address + 2, value);
}
}

namespace {

// Condition codes an instruction leaves undefined, which the comparison
// ignores for that instruction. Each entry names its source.
uint16_t undefined_flags(uint16_t opcode, uint16_t sr) {
    // DIVU and DIVS that overflow (V set): the manual leaves N and Z
    // undefined and says C is cleared, which the engine does. The oracle
    // sets N for DIVU and keeps the old C for DIVS.
    if ((opcode & 0xf0c0) == 0x80c0 && (sr & 2)) return 0x000d;
    // ABCD, SBCD and NBCD: the manual leaves N and V undefined.
    if ((opcode & 0xb1f0) == 0x8100 || (opcode & 0xffc0) == 0x4800) return 0x000a;
    return 0;
}

struct Totals {
    uint64_t instructions = 0, user = 0, traced = 0;
    std::vector<bool> opcodes = std::vector<bool>(65536);
    std::map<std::string, unsigned> ended;
};

bool run_case(uint32_t seed, unsigned steps, Totals &totals) {
    std::mt19937 random(seed);
    m68070::Bench bench;
    auto even = [&] { return uint32_t(random()) & (m68070::MEMORY_BYTES - 2); };
    // Mostly valid instructions, with some arbitrary words among them.
    auto word = [&]() -> uint16_t {
        for (;;) {
            const uint16_t value = uint16_t(random());
            if (value == 0x4e72 || value == 0x4e73) continue;      // STOP ends the case; RTE
            if ((value & 0xffc0) == 0x40c0) continue;              // MOVE from SR
            if ((value & 0xffc0) == 0xf600) continue;              // the oracle runs the 68040's MOVE16
            const bool valid = m68k_is_valid_instruction(value, M68K_CPU_TYPE_68000);
            if (valid != bool(m68k_is_valid_instruction(value, M68K_CPU_TYPE_68010))) continue;
            if (valid || random() % 8 == 0) return value;
        }
    };
    for (uint32_t address = 0; address < m68070::MEMORY_BYTES; address += 2) bench.poke16(address, word());
    for (uint32_t vector = 0; vector < 256; ++vector) bench.poke32(vector * 4, even());
    reference = bench.memory;

    m68k_init();
    m68k_set_cpu_type(M68K_CPU_TYPE_68010);
    m68k_pulse_reset();
    // The oracle's first call after reset only spends its reset cycles, and
    // it leaves reset with Z set where the engine has every flag clear.
    m68k_execute(1);
    m68k_set_reg(M68K_REG_SR, 0x2700);
    bench.wait_states = seed % 3;
    bench.reset();
    for (unsigned n = 0; n < 15; ++n) {
        const uint32_t value = n < 8 ? uint32_t(random()) : even();
        bench.set_reg(n, value);
        m68k_set_reg(m68k_register_t(M68K_REG_D0 + n), value);
    }
    const uint32_t user_stack = even();
    bench.set_other_sp(user_stack);
    m68k_set_reg(M68K_REG_USP, user_stack);

    for (unsigned step = 0; step < steps; ++step) {
        const uint32_t pc = bench.pc();
        const uint16_t opcode = bench.word(pc);
        const uint16_t sr_before = bench.sr();
        bench.group0 = false;
        bench.written.clear();
        reference_written.clear();
        if (!bench.step()) {
            std::printf("FAIL seed %u step %u: no instruction boundary after %08x (%04x)\n", seed, step, pc, opcode);
            return false;
        }
        const char *end = bench.group0 ? "bus or address error" : bench.top.halted ? "halt" :
                          bench.top.stopped ? "stop" : nullptr;
        if (end) {
            ++totals.ended[end];
            return true;
        }
        m68k_execute(1);
        ++totals.instructions;
        totals.opcodes[opcode] = true;
        if (!(sr_before & 0x2000)) ++totals.user;
        if (sr_before & 0x8000) ++totals.traced;

        std::string difference;
        auto compare = [&](const char *name, uint32_t got, uint32_t want) {
            if (got == want) return;
            char text[96];
            std::snprintf(text, sizeof text, "\n  %s: engine %08x, oracle %08x", name, got, want);
            difference += text;
        };
        static const char *const names[] = {"d0", "d1", "d2", "d3", "d4", "d5", "d6", "d7",
                                            "a0", "a1", "a2", "a3", "a4", "a5", "a6", "a7"};
        for (unsigned n = 0; n < 16; ++n)
            compare(names[n], bench.cpu().fes_68070_cpu__DOT__regs[n], m68k_get_reg(nullptr, m68k_register_t(M68K_REG_D0 + n)));
        compare("pc", bench.pc(), m68k_get_reg(nullptr, M68K_REG_PC));
        const uint16_t ignore = undefined_flags(opcode, bench.sr());
        compare("sr", bench.sr() & ~ignore, m68k_get_reg(nullptr, M68K_REG_SR) & ~ignore);
        // Carry the engine's value of an ignored flag into the oracle, so
        // the instructions that follow start from the same flags.
        if (ignore) m68k_set_reg(M68K_REG_SR, bench.sr());
        compare("other stack pointer", bench.other_sp(),
                m68k_get_reg(nullptr, bench.sr() & 0x2000 ? M68K_REG_USP : M68K_REG_ISP));
        std::vector<uint32_t> touched = bench.written;
        touched.insert(touched.end(), reference_written.begin(), reference_written.end());
        std::sort(touched.begin(), touched.end());
        touched.erase(std::unique(touched.begin(), touched.end()), touched.end());
        for (uint32_t address : touched) {
            if (bench.memory[address] == reference[address]) continue;
            char text[96];
            std::snprintf(text, sizeof text, "\n  memory %06x: engine %02x, oracle %02x", address,
                          bench.memory[address], reference[address]);
            difference += text;
        }
        if (!difference.empty()) {
            char listing[128];
            m68k_disassemble(listing, pc, M68K_CPU_TYPE_68000);
            std::printf("FAIL seed %u step %u at %08x: %04x %04x %04x  %s%s\n", seed, step, pc, opcode,
                        unsigned(m68k_read_memory_16(pc + 2)), unsigned(m68k_read_memory_16(pc + 4)),
                        listing, difference.c_str());
            return false;
        }
    }
    ++totals.ended["instruction limit"];
    return true;
}

}  // namespace

int main(int argc, char **argv) {
    Verilated::commandArgs(argc, argv);
    const uint32_t first = argc > 1 ? uint32_t(std::strtoul(argv[1], nullptr, 0)) : 1;
    const unsigned seeds = argc > 2 ? unsigned(std::strtoul(argv[2], nullptr, 0)) : 200;
    const unsigned steps = argc > 3 ? unsigned(std::strtoul(argv[3], nullptr, 0)) : 2000;
    Totals totals;
    unsigned failures = 0;
    for (uint32_t seed = first; seed < first + seeds; ++seed)
        if (!run_case(seed, steps, totals) && ++failures >= 10) break;
    std::printf("%llu instructions compared over %u seeds\n", (unsigned long long)totals.instructions, seeds);
    std::printf("  in user state: %llu; with trace set: %llu; distinct first words: %ld\n",
                (unsigned long long)totals.user, (unsigned long long)totals.traced,
                long(std::count(totals.opcodes.begin(), totals.opcodes.end(), true)));
    for (const auto &entry : totals.ended) std::printf("  ended by %s: %u\n", entry.first.c_str(), entry.second);
    std::printf(failures ? "fes_68070_cpu lockstep: %u failing seeds\n" : "fes_68070_cpu lockstep: PASS\n", failures);
    return failures ? 1 : 0;
}

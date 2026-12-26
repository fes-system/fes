// SPDX-License-Identifier: GPL-3.0-or-later
// The memory and bus that the fes_68070_cpu benches put round the engine:
// big-endian RAM mirrored through the whole address space, an acknowledge a
// chosen number of clocks after each request, and a record of what was
// written.
#pragma once

#include "Vfes_68070_cpu.h"
#include "Vfes_68070_cpu___024root.h"
#include "verilated.h"

#include <cstdint>
#include <functional>
#include <vector>

namespace m68070 {

constexpr uint32_t MEMORY_BYTES = 1u << 20;

struct Bench {
    Vfes_68070_cpu top;
    std::vector<uint8_t> memory = std::vector<uint8_t>(MEMORY_BYTES, 0);
    std::vector<uint32_t> written;         // byte addresses, masked, since the caller last cleared it
    unsigned wait_states = 0;
    unsigned waited = 0;
    uint64_t clocks = 0;
    bool group0 = false;                   // a bus or address error since the caller last cleared it
    // Answers an address the test wants to fail: true gives a bus error.
    std::function<bool(uint32_t)> faults = [](uint32_t) { return false; };
    uint8_t vector = 0;                    // interrupt acknowledge: 0 asks for the autovector
    bool acknowledge_error = false;        // interrupt acknowledge ends in a bus error

    auto &cpu() { return *top.rootp; }
    static uint32_t mask(uint32_t address) { return address & (MEMORY_BYTES - 1); }
    uint16_t word(uint32_t address) const {
        return uint16_t(memory[mask(address)] << 8 | memory[mask(address + 1)]);
    }
    uint32_t longword(uint32_t address) const { return uint32_t(word(address)) << 16 | word(address + 2); }
    void poke16(uint32_t address, uint16_t value) {
        memory[mask(address)] = uint8_t(value >> 8);
        memory[mask(address + 1)] = uint8_t(value);
    }
    void poke32(uint32_t address, uint32_t value) {
        poke16(address, uint16_t(value >> 16));
        poke16(address + 2, uint16_t(value));
    }
    void load(uint32_t address, std::initializer_list<uint16_t> words) {
        for (uint16_t value : words) {
            poke16(address, value);
            address += 2;
        }
    }

    void clock() {
        top.bus_ack = 0;
        top.bus_err = 0;
        top.bus_avec = 0;
        top.eval();
        if (top.bus_req) {
            if (waited < wait_states) ++waited;
            else {
                waited = 0;
                top.bus_ack = 1;
                const uint32_t address = top.bus_addr;
                if (top.bus_fc == 7) {
                    top.bus_err = acknowledge_error;
                    top.bus_avec = !acknowledge_error && vector == 0;
                    top.bus_rdata = vector;
                } else if (faults(address)) top.bus_err = 1;
                else if (top.bus_we) {
                    if (top.bus_word) {
                        poke16(address, top.bus_wdata);
                        written.push_back(mask(address));
                        written.push_back(mask(address + 1));
                    } else {
                        memory[mask(address)] = uint8_t(top.bus_wdata);
                        written.push_back(mask(address));
                    }
                } else top.bus_rdata = top.bus_word ? word(address) : memory[mask(address)];
            }
        }
        top.eval();
        top.clk = 1;
        top.eval();
        top.clk = 0;
        top.eval();
        ++clocks;
        if (top.fault) group0 = true;
    }
    void reset() {
        top.reset = 1;
        top.ipl = 0;
        clock();
        clock();
        top.reset = 0;
        run_to_boundary();
    }
    // Runs until the engine is between instructions, halted or stopped.
    // False if none of those came within the limit.
    bool run_to_boundary(unsigned limit = 4000) {
        for (unsigned n = 0; n < limit; ++n) {
            clock();
            if (top.boundary || top.halted || top.stopped) return true;
        }
        return false;
    }
    // One instruction from a boundary, exception processing included.
    bool step(unsigned limit = 4000) {
        clock();                           // leave the boundary
        if (top.boundary || top.halted || top.stopped) return true;
        return run_to_boundary(limit);
    }

    uint32_t d(unsigned n) { return cpu().fes_68070_cpu__DOT__regs[n]; }
    uint32_t a(unsigned n) { return cpu().fes_68070_cpu__DOT__regs[8 + n]; }
    uint32_t pc() { return cpu().fes_68070_cpu__DOT__pc; }
    uint16_t sr() { return cpu().fes_68070_cpu__DOT__sr; }
    uint32_t other_sp() { return cpu().fes_68070_cpu__DOT__other_sp; }
    void set_reg(unsigned n, uint32_t value) { cpu().fes_68070_cpu__DOT__regs[n] = value; }
    void set_sr(uint16_t value) { cpu().fes_68070_cpu__DOT__sr = value; }
    void set_other_sp(uint32_t value) { cpu().fes_68070_cpu__DOT__other_sp = value; }
};

}  // namespace m68070

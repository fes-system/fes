// SPDX-License-Identifier: GPL-3.0-or-later
// cdi_machine: the SCC68070 and the MCD212 with a ROM and two DRAM banks in
// the bench. The ROM is this bench's own program; it leaves what it saw in
// the DRAM.
//
// Prints PASS <name> or FAIL <name>: <detail> per check; exits 1 on a failure.
#include "Vcdi_machine.h"
#include "verilated.h"

#include <cstdint>
#include <cstdio>
#include <string>
#include <vector>

namespace {

int failures = 0;

void equal(const std::string &name, uint32_t got, uint32_t want) {
    if (got == want) std::printf("PASS %s\n", name.c_str());
    else {
        std::printf("FAIL %s: got %08x, want %08x\n", name.c_str(), got, want);
        ++failures;
    }
}

constexpr uint32_t ROM = 0x400000, ENTRY = 0x400400, HANDLER = 0x400600, CSR1 = 0x4ffff0, CSR2 = 0x4fffe0, DCR1 = 0x4ffff2;
constexpr uint32_t BANK_BYTES = 1u << 19;  // 512K bytes a bank: TD = 0

using Words = std::vector<uint16_t>;
Words operator+(Words a, const Words &b) {
    a.insert(a.end(), b.begin(), b.end());
    return a;
}
Words address(uint32_t a) { return {uint16_t(a >> 16), uint16_t(a)}; }
Words word_to(uint16_t value, uint32_t to) { return Words{0x33fc, value} + address(to); }     // MOVE.W #v,to
Words long_to(uint32_t value, uint32_t to) { return Words{0x23fc} + address(value) + address(to); }
Words copy_byte(uint32_t from, uint32_t to) { return Words{0x13f9} + address(from) + address(to); }
Words copy_word(uint32_t from, uint32_t to) { return Words{0x33f9} + address(from) + address(to); }
Words count(uint32_t at) { return Words{0x5279} + address(at); }                              // ADDQ.W #1,at
Words test_word(uint32_t at) { return Words{0x4a79} + address(at); }                          // TST.W at
Words wait_bit(unsigned bit, uint32_t at) { return Words{0x0839, uint16_t(bit)} + address(at) + Words{0x67f6}; }
Words wait_clear(unsigned bit, uint32_t at) { return Words{0x0839, uint16_t(bit)} + address(at) + Words{0x66f6}; }
const Words STOP = {0x4e72, 0x2700}, RTE = {0x4e73};

struct Machine {
    Vcdi_machine top;
    std::vector<uint8_t> rom = std::vector<uint8_t>(1u << 20, 0xff);
    std::vector<uint8_t> ram[2] = {std::vector<uint8_t>(BANK_BYTES, 0), std::vector<uint8_t>(BANK_BYTES, 0)};
    uint64_t clocks = 0;
    std::vector<uint8_t> board = std::vector<uint8_t>(1u << 20, 0);   // h300000-h3FFFFF
    unsigned board_outside = 0;            // board_cs up for another address
    uint64_t de_clock = 0;                 // when DCR1's DE was written as one
    bool da_at_de = true;

    Machine() {
        top.in2_n = top.in4_n = top.in5_n = top.nmi_n = top.int2_n = 1;
        top.rxd = 1;
        top.req1_n = top.req2_n = top.done_n = 1;
        top.bank1 = top.bank2 = 1;
    }
    void load(uint32_t at, const Words &words) {
        for (uint16_t w : words) {
            rom[at - ROM] = uint8_t(w >> 8);
            rom[at - ROM + 1] = uint8_t(w);
            at += 2;
        }
    }
    // A DRAM word by the processor's address, through table 4-1 for TD = 0.
    uint16_t word(uint32_t a) const {
        const std::vector<uint8_t> &bank = ram[(a >> 18) & 1];
        const uint32_t within = ((a >> 21) & 1) << 18 | (a & 0x3ffff);
        return uint16_t(bank[within] << 8 | bank[within + 1]);
    }
    void clock() {
        top.ram_ack = top.io_ack = top.ext_ack = top.ext_err = top.ext_avec = 0;
        top.timer_tick = top.uart_tick = top.i2c_tick = 1;
        top.scl_in = !top.scl_low;
        top.sda_in = !top.sda_low;
        top.eval();
        const uint32_t r = top.rom_addr & 0xfffff;
        top.rom_rdata = top.bus_word ? uint16_t(rom[r] << 8 | rom[(r + 1) & 0xfffff]) : rom[r];
        if (top.ram_req) {
            std::vector<uint8_t> &bank = ram[top.ram_bank];
            const uint32_t a = top.ram_addr & (BANK_BYTES - 1);
            top.ram_ack = 1;
            if (top.bus_we) {
                if (top.bus_word) {
                    bank[a] = uint8_t(top.bus_wdata >> 8);
                    bank[a + 1] = uint8_t(top.bus_wdata);
                } else bank[a] = uint8_t(top.bus_wdata);
            } else top.ram_rdata = top.bus_word ? uint16_t(bank[a] << 8 | bank[a + 1]) : bank[a];
        }
        if (top.board_cs != (top.bus_addr >> 20 == 3)) ++board_outside;
        if (top.bus_req && top.board_cs && !top.nvram_cs && (top.bus_addr >> 16 & 0xf) != 2) {
            const uint32_t a = top.bus_addr & 0xfffff;
            top.ext_ack = 1;
            if (top.bus_we) board[a] = uint8_t(top.bus_wdata);
            else top.ext_rdata = board[a];
        }
        top.eval();
        if (top.bus_req && top.bus_we && top.bus_word && top.bus_addr == DCR1 && (top.bus_wdata & 0x8000) && !de_clock) {
            de_clock = clocks;
            da_at_de = top.da;
        }
        top.clk = 1;
        top.eval();
        top.clk = 0;
        top.eval();
        ++clocks;
    }
    void reset() {
        top.reset = 1;
        clock();
        clock();
        top.reset = 0;
    }
    bool run_to_stop(unsigned limit) {
        for (unsigned n = 0; n < limit && !top.stopped; ++n) clock();
        return top.stopped;
    }
};

// The reset vectors come from the ROM through the memory swap, the DRAM is
// reached in both banks and both halves of each, an absent address ends in
// the bus-error exception once the watchdog is on, and the start-up sequence
// of the data sheet's section 3.2 can be followed by polling DA.
void boot() {
    Machine m;
    const Words fault = test_word(0x500000);
    const Words before = long_to(HANDLER, 0x000008) +
                         word_to(0x1234, 0x000100) + word_to(0x5678, 0x040100) +
                         word_to(0x9abc, 0x200100) + word_to(0xdef0, 0x240100) +
                         copy_word(0x000100, 0x002000) + copy_word(0x040100, 0x002002) +
                         copy_word(0x200100, 0x002004) + copy_word(0x240100, 0x002006) +
                         copy_word(ROM + 4, 0x002008) +
                         word_to(0x1111, 0x210000) + Words{0x13fc, 0x00a7} + address(0x310001) +   // MOVE.B #$A7,$310001
                         copy_byte(0x310001, 0x00200a) + copy_word(0x210000, 0x00200c) +
                         Words{0x13fc, 0x005c} + address(0x320010) + Words{0x13fc, 0x00c5} + address(0x320012) +
                         copy_byte(0x324010, 0x00200e) + copy_word(0x320010, 0x002010) + copy_byte(0x320012, 0x002012) +
                         word_to(0x0001, CSR1);
    const uint32_t resume = ENTRY + 2 * uint32_t(before.size() + fault.size());
    m.load(ROM, address(0x00008000) + address(ENTRY));
    m.load(ENTRY, before + fault +
                  copy_byte(CSR2 + 1, 0x002020) + copy_byte(CSR2 + 1, 0x002021) +
                  wait_clear(7, CSR1 + 1) + wait_bit(7, CSR1 + 1) + word_to(0x0000, DCR1) +
                  wait_clear(7, CSR1 + 1) + word_to(0x8000, DCR1) + count(0x002030) + STOP);
    m.load(HANDLER, count(0x002040) + Words{0x33ef, 0x0006} + address(0x002042) +          // MOVE.W 6(A7),$2042
                    Words{0x2f7c} + address(resume) + Words{0x0002} + RTE);                 // MOVE.L #resume,2(A7)
    m.reset();
    equal("boot: the program ran to its STOP", m.run_to_stop(3000000), 1);
    equal("boot: bank 1, lower half", m.word(0x000100) == 0x1234 && m.word(0x002000) == 0x1234, 1);
    equal("boot: bank 2, lower half", m.word(0x040100) == 0x5678 && m.word(0x002002) == 0x5678, 1);
    equal("boot: bank 1, upper half", m.word(0x200100) == 0x9abc && m.word(0x002004) == 0x9abc, 1);
    equal("boot: bank 2, upper half", m.word(0x240100) == 0xdef0 && m.word(0x002006) == 0xdef0, 1);
    equal("boot: the four are different places", m.ram[0][0x100] == 0x12 && m.ram[1][0x100] == 0x56 &&
          m.ram[0][0x40100] == 0x9a && m.ram[1][0x40100] == 0xde, 1);
    equal("boot: the ROM is at h400000 after the swap", m.word(0x002008), uint16_t(ENTRY >> 16));
    equal("boot: a board device at h310001 holds its byte", m.board[0x10001], 0xa7);
    equal("boot: and reads it back", m.word(0x00200a) >> 8, 0xa7);
    equal("boot: the DRAM under it at h210000 is untouched", m.word(0x00200c), 0x1111);
    equal("boot: the board select is h300000-h3FFFFF alone", m.board_outside, 0);
    equal("boot: the non-volatile RAM repeats every h4000", m.word(0x00200e) >> 8, 0x5c);
    equal("boot: a word read has its byte in the upper half", m.word(0x002010), 0x5cff);
    equal("boot: its next byte is two addresses on", m.word(0x002012) >> 8, 0xc5);
    equal("boot: one bus error was taken", m.word(0x002040), 1);
    equal("boot: with the long frame's format and the bus-error vector", m.word(0x002042), 0xf008);
    equal("boot: the MCD212 flagged it, once", m.word(0x002020), 0x0100);
    equal("boot: the program set DE", m.word(0x002030), 1);
    equal("boot: DE was written after DA fell", m.de_clock != 0 && !m.da_at_de, 1);
}

}  // namespace

int main(int argc, char **argv) {
    Verilated::commandArgs(argc, argv);
    boot();
    std::printf(failures ? "cdi_machine: %d failures\n" : "cdi_machine: PASS\n", failures);
    return failures ? 1 : 0;
}

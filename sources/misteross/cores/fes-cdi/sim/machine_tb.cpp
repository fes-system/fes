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
#include <deque>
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

constexpr uint32_t ROM = 0x400000, ENTRY = 0x400400, HANDLER = 0x400600, SLAVE = 0x400700, CSR1 = 0x4ffff0, CSR2 = 0x4fffe0, DCR1 = 0x4ffff2;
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
    struct Due { unsigned bank; uint32_t addr; bool word; };
    std::deque<Due> due;
    std::vector<uint8_t> board = std::vector<uint8_t>(1u << 20, 0);   // h300000-h3FFFFF
    unsigned backdrop = 0, other = 0;      // unblanked pixels that are full red, and that are not
    unsigned board_outside = 0;            // board_cs up for another address
    uint64_t de_clock = 0;                 // when DCR1's DE was written as one
    bool da_at_de = true;

    Machine() {
        top.in4_n = top.in5_n = top.nmi_n = 1;
        top.pal = 1;
        top.pointer_offscreen = 3;
        top.rxd = 1;
        top.req2_n = top.done_n = 1;
        top.bank1 = top.bank2 = 1;
        top.rom_ready = 1;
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
        top.ram_ack = top.ram_rvalid = top.io_ack = top.ext_ack = top.ext_err = top.ext_avec = 0;
        top.uart_tick = top.i2c_tick = 1;
        top.scl_in = !top.scl_low;
        top.sda_in = !top.sda_low;
        top.eval();
        const uint32_t r = top.rom_addr & 0xfffff;
        top.rom_rdata = top.bus_word ? uint16_t(rom[r] << 8 | rom[(r + 1) & 0xfffff]) : rom[r];
        // The DRAM takes a request at once and gives a read's words one a
        // clock from the next clock.
        top.ram_ack = top.ram_req;
        top.ram_rvalid = !due.empty();
        if (top.ram_rvalid) {
            const std::vector<uint8_t> &bank = ram[due.front().bank];
            const uint32_t a = due.front().addr;
            top.ram_rdata = due.front().word ? uint16_t(bank[a] << 8 | bank[a + 1]) : bank[a];
        }
        bool asked = false;
        unsigned count_asked = 0;
        Due d{};
        if (top.ram_req) {
            std::vector<uint8_t> &bank = ram[top.ram_bank];
            const uint32_t a = top.ram_addr & (BANK_BYTES - 1);
            if (top.ram_we) {
                if (top.ram_word) {
                    bank[a] = uint8_t(top.bus_wdata >> 8);
                    bank[a + 1] = uint8_t(top.bus_wdata);
                } else bank[a] = uint8_t(top.bus_wdata);
            } else {
                asked = true;
                d = {top.ram_bank, a, bool(top.ram_word)};
                count_asked = top.ram_count;
            }
        }
        const uint32_t block = top.bus_addr >> 16;
        if (top.board_cs != (block >= 0x33 && block <= 0x3f)) ++board_outside;
        if (top.bus_req && top.board_cs) {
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
        if (top.ram_rvalid) due.pop_front();
        if (asked) for (unsigned k = 0; k < count_asked; ++k) due.push_back({d.bank, (d.addr + 2 * k) & (BANK_BYTES - 1), d.word});
        ++clocks;
        if (top.pixel_ce && !top.hblank && !top.vblank)
            ++(top.red == 0xff && top.green == 0x10 && top.blue == 0x10 ? backdrop : other);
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
                         word_to(0x1111, 0x210000) + Words{0x13fc, 0x00a7} + address(0x330001) +   // MOVE.B #$A7,$330001
                         copy_byte(0x330001, 0x00200a) + copy_word(0x210000, 0x00200c) + copy_word(0x3025c4, 0x00205a) + copy_word(0x302586, 0x00205c) +
                         Words{0x13fc, 0x005c} + address(0x320010) + Words{0x13fc, 0x00c5} + address(0x320012) +
                         long_to(SLAVE, 0x000068) + Words{0x13fc, 0x008f} + address(0x31001d) +
                         Words{0x13fc, 0x0020} + address(0x31001b) + Words{0x13fc, 0x00f6} + address(0x310005) +
                         Words{0x46fc, 0x2000} + test_word(0x002050) + Words{0x67f8} + Words{0x46fc, 0x2700} +
                         copy_byte(0x324010, 0x00200e) + copy_word(0x320010, 0x002010) + copy_byte(0x320012, 0x002012) +
                         word_to(0x0001, CSR1);
    const uint32_t resume = ENTRY + 2 * uint32_t(before.size() + fault.size());
    m.load(ROM, address(0x00008000) + address(ENTRY));
    m.load(ENTRY, before + fault +
                  copy_byte(CSR2 + 1, 0x002020) + copy_byte(CSR2 + 1, 0x002021) +
                  wait_clear(7, CSR1 + 1) + wait_bit(7, CSR1 + 1) + word_to(0x0000, DCR1) +
                  wait_clear(7, CSR1 + 1) + word_to(0x8000, DCR1) + count(0x002030) + STOP);
    m.load(SLAVE, copy_byte(0x31000d, 0x002052) + copy_byte(0x31000d, 0x002053) + copy_byte(0x31000d, 0x002054) +
                  copy_byte(0x31000d, 0x002056) + copy_byte(0x310019, 0x002055) + count(0x002050) + RTE);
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
    equal("boot: a board device at h330001 holds its byte", m.board[0x30001], 0xa7);
    equal("boot: the MCD221's identification register, and another of its registers", uint32_t(m.word(0x00205a)) << 16 | m.word(0x00205c), 0xcd020000);
    equal("boot: and reads it back", m.word(0x00200a) >> 8, 0xa7);
    equal("boot: the DRAM under it at h210000 is untouched", m.word(0x00200c), 0x1111);
    equal("boot: the board select is h330000-h3FFFFF", m.board_outside, 0);
    equal("boot: the non-volatile RAM repeats every h4000", m.word(0x00200e) >> 8, 0x5c);
    equal("boot: a word read has its byte in the upper half", m.word(0x002010), 0x5cff);
    equal("boot: its next byte is two addresses on", m.word(0x002012) >> 8, 0xc5);
    equal("boot: the slave's reply to hF6 came through one level 2 interrupt", m.word(0x002050), 1);
    equal("boot: the reply's bytes, 50 Hz", uint32_t(m.word(0x002052)) << 16 | (m.word(0x002054) & 0xff00) | m.word(0x002056) >> 8, 0xa5f60200);
    equal("boot: ISRH is clear once they are read", m.word(0x002054) & 0xff, 0x00);
    equal("boot: one bus error was taken", m.word(0x002040), 1);
    equal("boot: with the long frame's format and the bus-error vector", m.word(0x002042), 0xf008);
    equal("boot: the MCD212 flagged it, once", m.word(0x002020), 0x0100);
    equal("boot: the program set DE", m.word(0x002030), 1);
    equal("boot: DE was written after DA fell", m.de_clock != 0 && !m.da_at_de, 1);
}

// An interrupt instruction in the ICA reaches the processor as INT1: level 5
// by the LIR, the on-chip autovector 61.
void video_interrupt() {
    Machine m;
    m.load(ROM, address(0x00008000) + address(ENTRY));
    m.load(ENTRY, long_to(HANDLER, 4 * 61) + Words{0x13fc, 0x0050} + address(0x80001001) +   // MOVE.B #$50,LIR
                  long_to(0xd800000c, 0x000400) + long_to(0x60000000, 0x000404) + long_to(0x00000000, 0x000408) +
                  word_to(0x0200, 0x4fffe2) + word_to(0x8200, DCR1) +
                  Words{0x46fc, 0x2000} + test_word(0x002060) + Words{0x67f8} + STOP);
    m.load(HANDLER, copy_byte(CSR2 + 1, 0x002062) + count(0x002060) + RTE);
    m.reset();
    equal("video interrupt: the program ran to its STOP", m.run_to_stop(3000000), 1);
    equal("video interrupt: taken once, through vector 61", m.word(0x002060), 1);
    equal("video interrupt: the handler read IT1 in CSR2R", m.word(0x002062) >> 8, 0x04);
    m.backdrop = m.other = 0;
    for (unsigned n = 0; n < 2 * 312 * 1920; ++n) m.clock();
    equal("picture: the backdrop the ICA set is what comes out, and nothing else", m.backdrop > 100000 && m.other == 0, 1);
}

// h88 on the slave's channel C resets the player: the processor starts again
// from the ROM's vectors, through the memory swap, with the DRAM kept and the
// slave cleared. The same byte on channel A does nothing.
void slave_reset(uint32_t channel_register, unsigned want_boots) {
    Machine m;
    const std::string name = channel_register == 0x310005 ? "slave reset: h88 on C" : "slave reset: h88 on A";
    const Words second = copy_byte(0x31001b, 0x002072) + STOP;
    const Words first = long_to(0xdeadbeef, 0x000000) + long_to(0x00badbad, 0x000004) +
                        Words{0x13fc, 0x008f} + address(0x31001d) + Words{0x13fc, 0x00a0} + address(0x31001b) +
                        copy_byte(0x31001b, 0x002073) +
                        Words{0x13fc, 0x0088} + address(channel_register) +
                        Words{0x323c, 0xffff, 0x51c9, 0xfffe} +         // MOVE.W #-1,D1; DBF D1,* (a while)
                        STOP;
    m.load(ROM, address(0x00008000) + address(ENTRY));
    m.load(ENTRY, count(0x002070) + Words{0x0c79, 0x0002} + address(0x002070) +              // CMPI.W #2,$2070
                  Words{0x6600, uint16_t(2 + 2 * second.size())} + second + first);          // BNE first
    m.reset();
    equal(name + ": the program ran to a STOP", m.run_to_stop(3000000), 1);
    equal(name + ": boots", m.word(0x002070), want_boots);
    equal(name + ": the slave's mask was set, and is clear after a reset", m.word(0x002072), 0x00a0);
}

}  // namespace

int main(int argc, char **argv) {
    Verilated::commandArgs(argc, argv);
    boot();
    video_interrupt();
    slave_reset(0x310005, 2);
    slave_reset(0x310001, 1);
    std::printf(failures ? "cdi_machine: %d failures\n" : "cdi_machine: PASS\n", failures);
    return failures ? 1 : 0;
}

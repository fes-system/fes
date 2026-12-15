// SPDX-License-Identifier: GPL-3.0-or-later
// cdi_mcd212 on its own: the bench is the bus master and the memories. The
// expected values are the MCD212 data sheet's tables 3-1, 3-2, 4-1, 5-5,
// 5-6 and 9-2 to 9-7.
//
// Prints PASS <name> or FAIL <name>: <detail> per check; exits 1 on a failure.
#include "Vcdi_mcd212.h"
#include "verilated.h"

#include <cstdint>
#include <cstdio>
#include <string>

namespace {

int failures = 0;

void equal(const std::string &name, uint32_t got, uint32_t want) {
    if (got == want) std::printf("PASS %s\n", name.c_str());
    else {
        std::printf("FAIL %s: got %08x, want %08x\n", name.c_str(), got, want);
        ++failures;
    }
}

constexpr uint32_t CSR1 = 0x4ffff0, CSR2 = 0x4fffe0, DCR1 = 0x4ffff2;
enum Target { NONE, RAM, ROM, IO, REGISTER, ERROR };

struct Result {
    Target target = NONE;
    unsigned clocks = 0;                   // the clock of the request in which it was answered, from 1
    unsigned bank = 0;
    uint32_t addr = 0;                     // as given to the memory selected
    uint16_t data = 0;
};

struct Part {
    Vcdi_mcd212 top;
    uint64_t clocks = 0;

    Part() {
        top.bank1 = top.bank2 = 1;
        top.cs = 1;
    }
    void clock() {
        top.eval();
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
    // One bus cycle. The memories answer at once with a value made from
    // their address; the part alone decides when the ROM is acknowledged.
    Result access(uint32_t addr, bool we, bool word, uint16_t wdata = 0, unsigned limit = 6000) {
        Result r;
        top.req = 1;
        top.addr = addr;
        top.we = we;
        top.word = word;
        top.wdata = wdata;
        for (unsigned n = 1; n <= limit; ++n) {
            top.ram_ack = top.io_ack = 0;
            top.eval();
            top.ram_ack = top.ram_req;
            top.io_ack = top.io_cs;
            top.ram_rdata = uint16_t(0xa000 | (top.ram_addr & 0xfff));
            top.rom_rdata = uint16_t(0xb000 | (top.rom_addr & 0xfff));
            top.io_rdata = 0xc000;
            top.eval();
            if (top.ack) {
                r.clocks = n;
                r.target = top.err ? ERROR : top.ram_req ? RAM : top.rom_cs ? ROM : top.io_cs ? IO : REGISTER;
                r.bank = top.ram_bank;
                r.addr = top.ram_req ? top.ram_addr : top.rom_addr;
                r.data = top.rdata;
                clock();
                break;
            }
            clock();
        }
        top.req = 0;
        clock();
        return r;
    }
    void write(uint32_t addr, uint16_t value) { access(addr, true, true, value); }
    uint8_t status(uint32_t addr) { return uint8_t(access(addr + 1, false, false).data); }
    void end_swap() { for (int n = 0; n < 4; ++n) access(2 * n, false, true); }
};

void swap_and_decode() {
    Part part;
    part.reset();
    equal("swap: a byte access goes to the ROM and is not counted", part.access(1, false, false).target, ROM);
    bool rom = true;
    for (uint32_t n = 0; n < 4; ++n) {
        const Result r = part.access(2 * n, false, true);
        rom = rom && r.target == ROM && r.addr == 2 * n && r.data == (0xb000 | 2 * n);
    }
    equal("swap: the first four word accesses go to the ROM at their own offset", rom, 1);
    const Result fifth = part.access(0, false, true);
    equal("swap: the fifth goes to the DRAM", fifth.target == RAM && fifth.bank == 0 && fifth.addr == 0, 1);

    equal("decode: h400000 is ROM", part.access(0x400000, false, true).target, ROM);
    const Result top_rom = part.access(0x4ffbfe, false, true);
    equal("decode: h4FFBFE is the last ROM word", top_rom.target == ROM && top_rom.addr == 0xffbfe, 1);
    equal("decode: a write to the ROM area selects it too", part.access(0x400000, true, true).target, ROM);
    equal("decode: h4FFC00 is system I/O", part.access(0x4ffc00, false, true).target, IO);
    equal("decode: h4FFFDE is system I/O", part.access(0x4fffde, false, true).target, IO);
    equal("decode: h4FFFE0 is a register", part.access(0x4fffe0, false, true).target, REGISTER);
    equal("decode: h4FFFFE is a register", part.access(0x4ffffe, false, true).target, REGISTER);
    equal("decode: nothing at h500000", part.access(0x500000, false, true).target, NONE);
    part.top.cs = 0;
    equal("decode: nothing without CS", part.access(0x000000, false, true).target, NONE);
}

void rom_delay() {
    Part part;
    part.reset();
    equal("rom delay: 12 clocks after reset", part.access(0, false, true).clocks, 12);
    part.end_swap();
    const unsigned want[4] = {4, 6, 8, 10};
    for (unsigned code = 0; code < 4; ++code) {
        part.write(CSR1, uint16_t(0x0008 | code << 8));
        equal("rom delay: DD1,DD2 = " + std::to_string(code), part.access(0x400000, false, true).clocks, want[code]);
    }
    part.write(CSR1, 0x0300);
    equal("rom delay: DD clear gives 12 whatever DD1 and DD2", part.access(0x400000, false, true).clocks, 12);
    equal("the DRAM and the registers answer at once",
          part.access(0x000000, false, true).clocks == 1 && part.access(CSR1, false, true).clocks == 1, 1);
}

void dram_banks() {
    Part part;
    part.reset();
    part.end_swap();
    struct Case { uint32_t addr; int bank; uint32_t within; };
    const Case small[] = {{0x000000, 0, 0x00000}, {0x03fffe, 0, 0x3fffe}, {0x040000, 1, 0x00000}, {0x200000, 0, 0x40000},
                          {0x240000, 1, 0x40000}, {0x27fffe, 1, 0x7fffe}, {0x080000, -1, 0}, {0x100000, -1, 0},
                          {0x280000, -1, 0}, {0x3c0000, -1, 0}};
    bool right = true;
    for (const Case &c : small) {
        part.top.ram_addr = 0;
        const Result r = part.access(c.addr, false, true, 0, 40);
        right = right && (c.bank < 0 ? r.target == NONE : r.target == RAM && int(r.bank) == c.bank && r.addr == c.within);
    }
    equal("dram: table 4-1 for TD = 0", right, 1);
    part.write(CSR1, 0x0020);
    const Case large[] = {{0x000000, 0, 0x000000}, {0x0ffffe, 0, 0x0ffffe}, {0x100000, 1, 0x000000}, {0x1ffffe, 1, 0x0ffffe},
                          {0x200000, 0, 0x100000}, {0x2c0000, 0, 0x1c0000}, {0x300000, 1, 0x100000}, {0x3ffffe, 1, 0x1ffffe}};
    right = true;
    for (const Case &c : large) {
        const Result r = part.access(c.addr, false, true, 0, 40);
        right = right && r.target == RAM && int(r.bank) == c.bank && r.addr == c.within;
    }
    equal("dram: table 4-1 for TD = 1", right, 1);
    part.top.bank2 = 0;
    equal("dram: a bank that is not fitted is not acknowledged",
          part.access(0x100000, false, true, 0, 40).target == NONE && part.access(0x000000, false, true).target == RAM, 1);
}

// Clocks from one rise of DA to the next, and for how many of them DA was up.
void measure(Part &part, uint64_t &period, uint64_t &high) {
    auto to = [&](bool level) { while (bool(part.top.da) != level) part.clock(); };
    to(false);
    to(true);
    const uint64_t rise = part.clocks;
    to(false);
    high = part.clocks - rise;
    to(true);
    period = part.clocks - rise;
}

void lines_and_fields() {
    struct Mode { const char *name; uint16_t dcr; uint16_t csr; unsigned cycles, lines, active; };
    const Mode modes[] = {
        {"28 MHz, 50 Hz", 0x0000, 0x0000, 112, 312, 280},
        {"28 MHz, 50 Hz, ST", 0x0000, 0x0002, 112, 312, 240},
        {"30 MHz, 50 Hz", 0x4000, 0x0000, 120, 312, 280},
        {"30 MHz, 60 Hz", 0x6000, 0x0000, 120, 262, 240},
    };
    for (const Mode &m : modes) {
        Part part;
        part.reset();
        part.end_swap();
        part.write(DCR1, m.dcr);
        part.write(CSR1, m.csr);
        uint64_t period, high;
        measure(part, period, high);
        measure(part, period, high);
        const uint64_t line = 16 * m.cycles;
        equal(std::string("timing, ") + m.name + ": lines in a field", uint32_t(period / line), m.lines);
        equal(std::string("timing, ") + m.name + ": whole lines", uint32_t(period % line), 0);
        equal(std::string("timing, ") + m.name + ": lines with DA up", uint32_t(high / line), m.active);
    }
    Part part;
    part.reset();
    part.end_swap();
    equal("status: DA and PA are bits 7 and 5 of CSR1R", part.status(CSR1) & 0x5f, 0x00);
    equal("status: PA is one without interlace", part.status(CSR1) & 0x20, 0x20);
    while (!part.top.da) part.clock();
    equal("status: DA reads one in the active lines, with PA", part.status(CSR1), 0xa0);
    equal("timing: DA rises 26 lines after the field starts", part.top.line, 26);
    part.write(DCR1, 0x1000);              // interlace
    // Three rises of DA in a row: two fields, one after the other.
    uint64_t rise[3];
    unsigned parity[3];
    for (int n = 0; n < 3; ++n) {
        while (part.top.da) part.clock();
        while (!part.top.da) part.clock();
        rise[n] = part.clocks;
        parity[n] = part.top.pa;
    }
    const uint64_t period = rise[1] - rise[0], other = rise[2] - rise[1];
    equal("interlace: PA changes each field", parity[0] != parity[1] && parity[1] != parity[2], 1);
    equal("interlace: two fields are 625 lines", uint32_t((period + other) / (16 * 112)), 625);
}

void watchdog() {
    Part part;
    part.reset();
    part.end_swap();
    equal("watchdog: off, an absent address is never answered", part.access(0x500000, false, true, 0, 3 * 1792).target, NONE);
    part.access(CSR1 + 1, true, false, 0x01);  // a byte write to the low half
    equal("watchdog: BE is clear before", part.status(CSR2), 0x00);
    const Result r = part.access(0x500000, false, true);
    equal("watchdog: on, the cycle ends in a bus error", r.target, ERROR);
    equal("watchdog: after one whole line and within two", r.clocks > 1792 && r.clocks <= 2 * 1792 + 1, 1);
    equal("watchdog: BE is set in CSR2R", part.status(CSR2), 0x01);
    equal("watchdog: reading CSR2R cleared it", part.status(CSR2), 0x00);
    equal("watchdog: a cycle that is answered is left alone", part.access(0x000000, false, true).target, RAM);
}

void interrupt() {
    Part part;
    part.reset();
    part.end_swap();
    auto raise = [&](bool first) {
        (first ? part.top.it1_set : part.top.it2_set) = 1;
        part.clock();
        part.top.it1_set = part.top.it2_set = 0;
        part.clock();
    };
    equal("interrupt: INT is inactive after reset", part.top.irq, 0);
    raise(true);
    equal("interrupt: IT1 asserts INT", part.top.irq, 1);
    equal("interrupt: IT1 is bit 2 of CSR2R", part.status(CSR2), 0x04);
    equal("interrupt: reading CSR2R releases INT", part.top.irq == 0 && part.status(CSR2) == 0, 1);
    raise(false);
    equal("interrupt: IT2 asserts INT and is bit 1", part.top.irq == 1 && part.status(CSR2) == 0x02, 1);
    part.access(CSR1 + 1, true, false, 0xff);  // the low half alone: DI1 stays clear
    raise(true);
    equal("interrupt: a byte write leaves the other half", part.top.irq, 1);
    part.status(CSR2);
    part.access(CSR1 + 1, true, false, 0x00);
    part.access(CSR1, true, false, 0x80);      // DI1, by a byte write to the high half
    raise(true);
    equal("interrupt: DI1 keeps IT1 from INT", part.top.irq, 0);
    raise(false);
    equal("interrupt: IT2 still reaches INT", part.top.irq, 1);
    part.write(CSR2, 0x8000);              // DI2
    equal("interrupt: DI2 keeps IT2 from INT", part.top.irq, 0);
    equal("interrupt: the bits are set all the same", part.status(CSR2), 0x06);
}

}  // namespace

int main(int argc, char **argv) {
    Verilated::commandArgs(argc, argv);
    swap_and_decode();
    rom_delay();
    dram_banks();
    lines_and_fields();
    watchdog();
    interrupt();
    std::printf(failures ? "cdi_mcd212: %d failures\n" : "cdi_mcd212: PASS\n", failures);
    return failures ? 1 : 0;
}

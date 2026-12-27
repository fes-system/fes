// SPDX-License-Identifier: GPL-2.0-or-later
// The machine bus returns each read on the next enabled cycle. Check all
// addresses, directions and writes, supplying the fixture's read responses.
#include "Vcpu6502.h"
#include "Vcpu6502___024root.h"
#include <cstdio>
#include <iostream>

struct Registers {
    unsigned pc, s, a, x, y, p;
    bool read() {
        return bool(std::cin >> pc >> s >> a >> x >> y >> p);
    }
};

int main() {
    std::ios::sync_with_stdio(false);
    std::cin.tie(nullptr);
    Vcpu6502 cpu;
    cpu.SO = 1;
    cpu.IRQ = cpu.NMI = 0;
    cpu.RDY = 1;
    auto edge = [&]() {
        cpu.clk = 1;
        cpu.eval();
        cpu.clk = 0;
        cpu.eval();
    };
    // Verify startup before the individual vectors bypass the reset sequence.
    // Hold each request for a disabled edge, including the two vector reads.
    cpu.reset = 1;
    edge();
    cpu.reset = 0;
    for (unsigned address : {0x0100, 0x01ff, 0x01fe, 0xfffc, 0xfffd, 0x1234}) {
        cpu.RDY = 0;
        edge();
        cpu.RDY = 1;
        cpu.eval();
        if (cpu.WE || cpu.AB != address) {
            std::fprintf(stderr, "reset expected read at %04x, got %04x WE=%u\n",
                         address, cpu.AB, cpu.WE);
            return 1;
        }
        edge();
        cpu.DI = address == 0xfffc ? 0x34 : address == 0xfffd ? 0x12 : 0;
    }
    constexpr unsigned fetch = 3, decode = 12, jammed = 32;
    unsigned failures = 0, test = 0;
    Registers initial, expected;
    while (initial.read()) {
        unsigned count, opcode = 0;
        if (!expected.read() || !(std::cin >> count) || !count) return 2;
        cpu.reset = 1;
        edge();
        cpu.reset = 0;
        auto &r = *cpu.rootp;
        r.cpu6502__DOT__state = fetch;
        r.cpu6502__DOT__PC = initial.pc;
        r.cpu6502__DOT__S = initial.s;
        r.cpu6502__DOT__A = initial.a;
        r.cpu6502__DOT__X = initial.x;
        r.cpu6502__DOT__Y = initial.y;
        r.cpu6502__DOT__N = initial.p >> 7;
        r.cpu6502__DOT__V = (initial.p >> 6) & 1;
        r.cpu6502__DOT__D = (initial.p >> 3) & 1;
        r.cpu6502__DOT__I = (initial.p >> 2) & 1;
        r.cpu6502__DOT__Z = (initial.p >> 1) & 1;
        r.cpu6502__DOT__C = initial.p & 1;
        bool failed = false;
        for (unsigned i = 0; i < count; ++i) {
            unsigned address, data, write;
            if (!(std::cin >> address >> data >> write)) return 2;
            if (!i) opcode = data;
            cpu.eval();
            if (cpu.AB != address || cpu.WE != write || (write && cpu.DO != data)) {
                if (failures < 10 && !failed)
                    std::printf("%02x case %u cycle %u: bus %04x/%u/%02x expected %04x/%u/%02x\n",
                                opcode, test, i, cpu.AB, cpu.WE, cpu.DO, address, write, data);
                failed = true;
            }
            edge();
            cpu.DI = data;
        }
        // The final operation commits while issuing the next opcode fetch.
        // A jammed CPU never issues that fetch.
        cpu.eval();
        bool jam = (opcode & 15) == 2 && (opcode < 0x80 || (opcode & 16));
        if (cpu.WE || (jam && r.cpu6502__DOT__state != jammed)) failed = true;
        unsigned pc = jam ? r.cpu6502__DOT__PC : cpu.AB;
        if (!jam) edge();
        unsigned p = (r.cpu6502__DOT__N << 7) | (r.cpu6502__DOT__V << 6)
                   | (r.cpu6502__DOT__D << 3) | (r.cpu6502__DOT__I << 2)
                   | (r.cpu6502__DOT__Z << 1) | r.cpu6502__DOT__C;
        if ((!jam && r.cpu6502__DOT__state != decode) || pc != expected.pc ||
            r.cpu6502__DOT__A != expected.a || r.cpu6502__DOT__S != expected.s ||
            r.cpu6502__DOT__X != expected.x || r.cpu6502__DOT__Y != expected.y ||
            p != (expected.p & 0xcf)) {
            if (failures < 10 && !failed)
                std::printf("%02x case %u: PC/S/A/X/Y/P %04x %02x %02x %02x %02x %02x expected %04x %02x %02x %02x %02x %02x\n",
                            opcode, test, pc, r.cpu6502__DOT__S, r.cpu6502__DOT__A, r.cpu6502__DOT__X,
                            r.cpu6502__DOT__Y, p, expected.pc, expected.s, expected.a,
                            expected.x, expected.y, expected.p & 0xcf);
            failed = true;
        }
        failures += failed;
        ++test;
    }
    std::printf("NMOS 6502: %u mismatches in %u cases\n", failures, test);
    return !test || !std::cin.eof() || failures != 0;
}

// SPDX-License-Identifier: GPL-3.0-or-later
// Directed programs for fes_68070_cpu with expected results worked out by
// hand from the instruction definitions and the SCC68070 stack formats.
//
// Prints PASS <name> or FAIL <name>: <detail> per check; exits 1 on a failure.
#include "m68070_bench.h"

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

constexpr uint32_t STACK = 0x8000, ENTRY = 0x1000;

// Runs from reset until STOP. False if the engine halted or never stopped.
bool run(m68070::Bench &bench, unsigned wait_states) {
    bench.wait_states = wait_states;
    bench.poke32(0, STACK);
    bench.poke32(4, ENTRY);
    bench.reset();
    for (int n = 0; n < 10000 && !bench.top.stopped && !bench.top.halted; ++n) bench.step();
    return bench.top.stopped;
}

// Arithmetic, a store, a subroutine, and three exceptions that return.
void basics(unsigned wait_states) {
    m68070::Bench bench;
    const std::string tag = " (" + std::to_string(wait_states) + " wait)";
    bench.poke32(4 * 4, 0x1300);           // illegal instruction
    bench.poke32(5 * 4, 0x1400);           // zero divide
    bench.poke32(32 * 4, 0x1200);          // TRAP #0
    bench.load(ENTRY, {
        0x7005,                            // MOVEQ #5,D0
        0x7203,                            // MOVEQ #3,D1
        0xd041,                            // ADD.W D1,D0
        0x23c0, 0x0000, 0x2000,            // MOVE.L D0,$2000
        0x4eb9, 0x0000, 0x1100,            // JSR $1100
        0x4e40,                            // TRAP #0                (at $1012)
        0x4afc,                            // ILLEGAL                (at $1014)
        0x80fc, 0x0000,                    // DIVU #0,D0             (at $1016)
        0x4e72, 0x2700,                    // STOP #$2700
    });
    bench.load(0x1100, {0x5280, 0x4e75});  // ADDQ.L #1,D0 ; RTS
    bench.load(0x1200, {
        0x5281,                            // ADDQ.L #1,D1
        0x3a17,                            // MOVE.W (A7),D5        status register
        0x2c2f, 0x0002,                    // MOVE.L 2(A7),D6       program counter
        0x3e2f, 0x0006,                    // MOVE.W 6(A7),D7       format and vector offset
        0x4e73,                            // RTE
    });
    bench.load(0x1300, {
        0x5482,                            // ADDQ.L #2,D2
        0x382f, 0x0006,                    // MOVE.W 6(A7),D4       format and vector offset
        0x54af, 0x0002,                    // ADDQ.L #2,2(A7)       step over the instruction
        0x4e73,                            // RTE
    });
    bench.load(0x1400, {0x5283, 0x4e73});  // ADDQ.L #1,D3 ; RTE
    if (!run(bench, wait_states)) {
        std::printf("FAIL basics%s: did not reach STOP (pc %08x)\n", tag.c_str(), bench.pc());
        ++failures;
        return;
    }
    equal("add and subroutine" + tag, bench.d(0), 9);
    equal("store" + tag, bench.longword(0x2000), 8);
    equal("trap handler ran" + tag, bench.d(1), 4);
    equal("trap frame status register" + tag, bench.d(5) & 0xffff, 0x2700);
    equal("trap frame program counter" + tag, bench.d(6), 0x1014);
    equal("trap frame format 0, vector offset $80" + tag, bench.d(7) & 0xffff, 0x0080);
    equal("illegal handler ran" + tag, bench.d(2), 2);
    equal("illegal frame format 0, vector offset $10" + tag, bench.d(4) & 0xffff, 0x0010);
    equal("zero divide handler ran" + tag, bench.d(3), 1);
    equal("stack balanced after three RTEs" + tag, bench.a(7), STACK);
    equal("stopped after the STOP" + tag, bench.pc(), 0x101e);
}

// An address error stacks the 17-word frame of data sheet figure 14, RTE
// unstacks it, and RTE refuses a format that is neither 0 nor 15.
void long_frame() {
    m68070::Bench bench;
    bench.poke32(3 * 4, 0x1500);           // address error
    bench.poke32(14 * 4, 0x1600);          // format error
    bench.load(ENTRY, {
        0x207c, 0x0000, 0x3001,            // MOVEA.L #$3001,A0
        0x3010,                            // MOVE.W (A0),D0        a word at an odd address
        0x7201,                            // MOVEQ #1,D1           (at $1008)
        0x3f3c, 0x7000,                    // MOVE.W #$7000,-(A7)   a frame of format 7
        0x2f3c, 0x0000, 0x1040,            // MOVE.L #$1040,-(A7)
        0x3f3c, 0x2700,                    // MOVE.W #$2700,-(A7)
        0x4e73,                            // RTE
    });
    bench.load(0x1040, {0x4e72, 0x2700});  // STOP #$2700
    bench.load(0x1500, {
        0x2a4f,                            // MOVEA.L A7,A5
        0x3417,                            // MOVE.W (A7),D2        status register
        0x362f, 0x0006,                    // MOVE.W 6(A7),D3       format and vector offset
        0x382f, 0x0008,                    // MOVE.W 8(A7),D4       special status word
        0x2a2f, 0x0014,                    // MOVE.L $14(A7),D5     address of the faulty cycle
        0x4e73,                            // RTE
    });
    bench.load(0x1600, {
        0x3c2f, 0x0006,                    // MOVE.W 6(A7),D6       format and vector offset
        0x4e72, 0x2700,                    // STOP #$2700
    });
    if (!run(bench, 1)) {
        std::printf("FAIL long frame: did not reach STOP (pc %08x)\n", bench.pc());
        ++failures;
        return;
    }
    equal("address error frame is 17 words", bench.a(5), STACK - 34);
    equal("address error frame status register", bench.d(2) & 0xffff, 0x2700);
    equal("address error frame format 15, vector offset $0c", bench.d(3) & 0xffff, 0xf00c);
    // DF, a read, supervisor data: bits 12, 8 and function code 101.
    equal("special status word", bench.d(4) & 0xffff, 0x1105);
    equal("address of the faulty cycle", bench.d(5), 0x3001);
    equal("RTE unstacked the long frame and went on", bench.d(1), 1);
    equal("format 7 is a format error, short frame at vector offset $38", bench.d(6) & 0xffff, 0x0038);
    equal("stopped in the format error handler", bench.pc(), 0x1608);
}

}  // namespace

int main(int argc, char **argv) {
    Verilated::commandArgs(argc, argv);
    basics(0);
    basics(3);
    long_frame();
    std::printf(failures ? "fes_68070_cpu: %d failures\n" : "fes_68070_cpu: PASS\n", failures);
    return failures ? 1 : 0;
}

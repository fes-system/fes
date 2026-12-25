// SPDX-License-Identifier: GPL-3.0-or-later
// Directed programs for fes_68070_cpu with expected results worked out by
// hand from the instruction definitions and the SCC68070 stack formats.
//
// Prints PASS <name> or FAIL <name>: <detail> per check; exits 1 on a failure.
#include "m68070_bench.h"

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

void load(m68070::Bench &bench, uint32_t address, const std::vector<uint16_t> &words) {
    for (uint16_t word : words) {
        bench.poke16(address, word);
        address += 2;
    }
}

// The 68010's additions are illegal instructions, MOVE from SR works in
// user state, and STOP in user state is a privilege violation.
void instruction_set() {
    m68070::Bench bench;
    bench.poke32(4 * 4, 0x1300);           // illegal instruction
    bench.poke32(8 * 4, 0x1500);           // privilege violation
    const std::vector<std::vector<uint16_t>> absent = {
        {0x4e7a, 0x0801},                  // MOVEC VBR,D0
        {0x4e7b, 0x0801},                  // MOVEC D0,VBR
        {0x0e10, 0x0000},                  // MOVES.B (A0),D0
        {0x4e74, 0x0004},                  // RTD #4
        {0x42c0},                          // MOVE CCR,D0
        {0x4848},                          // BKPT #0
    };
    std::vector<uint16_t> program;
    for (const auto &words : absent) {
        const uint32_t next = ENTRY + uint32_t(program.size() + 3 + words.size()) * 2;
        program.insert(program.end(), {0x4df9, uint16_t(next >> 16), uint16_t(next)});   // LEA next,A6
        program.insert(program.end(), words.begin(), words.end());
    }
    program.insert(program.end(), {
        0x40c5,                            // MOVE SR,D5            supervisor state
        0x46fc, 0x0015,                    // MOVE #$0015,SR        to user state
        0x40c6,                            // MOVE SR,D6            user state
        0x4e72, 0x2700,                    // STOP #$2700           privileged
    });
    load(bench, ENTRY, program);
    bench.load(0x1300, {
        0x5282,                            // ADDQ.L #1,D2
        0x0c6f, 0x0010, 0x0006,            // CMPI.W #$0010,6(A7)   format 0, vector offset $10
        0x6702,                            // BEQ.S +2
        0x5283,                            // ADDQ.L #1,D3
        0x2f4e, 0x0002,                    // MOVE.L A6,2(A7)       return past the instruction
        0x4e73,                            // RTE
    });
    bench.load(0x1500, {
        0x3e2f, 0x0006,                    // MOVE.W 6(A7),D7
        0x4e72, 0x2700,                    // STOP #$2700
    });
    if (!run(bench, 0)) {
        std::printf("FAIL instruction set: did not reach STOP (pc %08x)\n", bench.pc());
        ++failures;
        return;
    }
    equal("six 68010 instructions took the illegal vector", bench.d(2), 6);
    equal("each with format 0 and vector offset $10", bench.d(3), 0);
    equal("MOVE from SR in supervisor state", bench.d(5) & 0xffff, 0x2700);
    equal("MOVE from SR in user state", bench.d(6) & 0xffff, 0x0015);
    equal("STOP in user state is a privilege violation", bench.d(7) & 0xffff, 0x0020);
}

// Results the lockstep comparison corrected, kept here because lockstep is
// not run in CI.
void corrected() {
    m68070::Bench bench;
    bench.load(ENTRY, {
        0x203c, 0x0001, 0x0000,            // MOVE.L #$00010000,D0
        0x80fc, 0x0002,                    // DIVU #2,D0            quotient $8000
        0x40c1,                            // MOVE SR,D1
        0x7405,                            // MOVEQ #5,D2
        0x44fc, 0x001f,                    // MOVE #$1F,CCR
        0x45bc, 0x000a,                    // CHK #10,D2            in bounds
        0x40c3,                            // MOVE SR,D3
        0x4e72, 0x2700,                    // STOP #$2700
    });
    if (!run(bench, 0)) {
        std::printf("FAIL corrected: did not reach STOP (pc %08x)\n", bench.pc());
        ++failures;
        return;
    }
    equal("DIVU quotient $8000, remainder 0", bench.d(0), 0x00008000);
    equal("DIVU sets N from the quotient's top bit", bench.d(1) & 0xffff, 0x2708);
    equal("CHK in bounds keeps X and N, clears Z, V and C", bench.d(3) & 0xffff, 0x2718);
}

// ABCD, SBCD and NBCD over every pair of decimal operands and both values of
// X, against decimal arithmetic. Z starts set: it may only be cleared.
void decimal() {
    m68070::Bench bench;
    bench.poke32(0, STACK);
    bench.poke32(4, ENTRY);
    bench.load(ENTRY, {0xc101, 0x60fc});   // ABCD D1,D0 ; BRA.S to it
    bench.load(0x1100, {0x8101, 0x60fc});  // SBCD D1,D0
    bench.load(0x1200, {0x4800, 0x60fc});  // NBCD D0
    bench.reset();
    static const char *const names[] = {"ABCD", "SBCD", "NBCD"};
    for (int op = 0; op < 3; ++op) {
        unsigned wrong = 0;
        bench.cpu().fes_68070_cpu__DOT__pc = ENTRY + 0x100 * op;
        for (int a = 0; a < 100; ++a) for (int b = 0; b < (op == 2 ? 1 : 100); ++b) for (int x = 0; x < 2; ++x) {
            bench.set_reg(0, uint32_t(a / 10 * 16 + a % 10));
            bench.set_reg(1, uint32_t(b / 10 * 16 + b % 10));
            bench.set_sr(uint16_t(0x2704 | x << 4));
            bench.step();
            const int value = op == 0 ? a + b + x : op == 1 ? a - b - x : -a - x;
            const bool carry = value < 0 || value > 99;
            const int digits = (value + 100) % 100;
            const uint32_t want = uint32_t(digits / 10 * 16 + digits % 10);
            const uint16_t flags = uint16_t((carry ? 0x11 : 0) | (digits == 0 ? 4 : 0));
            if ((bench.d(0) & 0xff) != want || (bench.sr() & 0x15) != flags) {
                if (!wrong++) std::printf("FAIL %s %02d,%02d X=%d: got %02x flags %02x, want %02x flags %02x\n",
                                          names[op], a, b, x, bench.d(0) & 0xff, bench.sr() & 0x15, want, flags);
            }
            bench.step();                  // the branch back
        }
        equal(std::string(names[op]) + " over all decimal operands", wrong, 0);
    }
}

void run_until_stopped(m68070::Bench &bench) {
    for (int n = 0; n < 2000 && bench.top.stopped; ++n) bench.clock();
    for (int n = 0; n < 20000 && !bench.top.stopped && !bench.top.halted; ++n) bench.clock();
}

// One interrupt request against a counting loop. The handler records the
// status register and the frame's vector offset and stops.
void interrupt(const std::string &name, uint16_t loop_sr, uint8_t level, uint8_t vector, bool error,
               bool taken, uint16_t want_sr, uint16_t want_offset) {
    m68070::Bench bench;
    for (uint32_t number : {24u, 25u + 1, 25u + 3, 25u + 4, 0x40u}) bench.poke32(number * 4, 0x1200);
    bench.load(ENTRY, {0x46fc, loop_sr, 0x5280, 0x60fc});   // MOVE #sr,SR ; ADDQ.L #1,D0 ; BRA.S to it
    bench.load(0x1200, {
        0x40c1,                            // MOVE SR,D1
        0x342f, 0x0006,                    // MOVE.W 6(A7),D2
        0x4e72, 0x2700,                    // STOP #$2700
    });
    bench.poke32(0, STACK);
    bench.poke32(4, ENTRY);
    bench.reset();
    for (int n = 0; n < 9; ++n) bench.step();
    bench.vector = vector;
    bench.acknowledge_error = error;
    bench.top.ipl = level;
    for (int n = 0; n < 40 && !bench.top.stopped; ++n) bench.step();
    if (!taken) {
        equal(name, bench.top.stopped, 0);
        return;
    }
    equal(name + ": taken", bench.top.stopped, 1);
    equal(name + ": mask raised to the level", bench.d(1) & 0xffff, want_sr);
    equal(name + ": vector offset", bench.d(2) & 0xffff, want_offset);
}

// Level 7 is taken whatever the mask, once per edge, and wakes a STOP.
void level_seven() {
    m68070::Bench bench;
    bench.poke32(31 * 4, 0x1400);
    bench.load(ENTRY, {0x4e72, 0x2700, 0x4e72, 0x2700, 0x4e72, 0x2700});   // STOP #$2700, three times
    bench.load(0x1400, {
        0x362f, 0x0006,                    // MOVE.W 6(A7),D3
        0x5284,                            // ADDQ.L #1,D4
        0x4e73,                            // RTE
    });
    bench.poke32(0, STACK);
    bench.poke32(4, ENTRY);
    bench.reset();
    run_until_stopped(bench);
    bench.top.ipl = 7;
    run_until_stopped(bench);
    equal("level 7 wakes STOP at mask 7, autovector 31", bench.d(3) & 0xffff, 0x007c);
    equal("level 7 held is taken once", bench.d(4), 1);
    equal("and execution went on to the second STOP", bench.pc(), ENTRY + 8);
    bench.top.ipl = 0;
    for (int n = 0; n < 8; ++n) bench.clock();
    bench.top.ipl = 7;
    run_until_stopped(bench);
    equal("a second edge is taken", bench.d(4), 2);
}

// M68000 User's Manual 6.3.2: a level 7 still requested when an instruction
// sets a lower mask is taken by the level comparison, with no new edge.
void level_seven_mask_lowered() {
    m68070::Bench bench;
    bench.poke32(31 * 4, 0x1400);
    bench.load(ENTRY, {0x4e72, 0x2700, 0x46fc, 0x2000, 0x4e72, 0x2700});   // STOP; MOVE #$2000,SR; STOP
    bench.load(0x1400, {0x5284, 0x4e73});                                  // ADDQ.L #1,D4; RTE
    bench.poke32(0, STACK);
    bench.poke32(4, ENTRY);
    bench.reset();
    run_until_stopped(bench);
    bench.top.ipl = 7;
    for (int n = 0; n < 5000 && bench.d(4) < 3; ++n) bench.clock();
    equal("level 7 held is taken again below mask 7", bench.d(4), 3);
    bench.top.ipl = 0;
    run_until_stopped(bench);
    equal("and no more once it is released", bench.d(4), 3);
}

// A bus error on a write: the long frame's read/write bit, write data and
// fault address.
void bus_error_write() {
    m68070::Bench bench;
    bench.faults = [](uint32_t address) { return (address & 0xfffff000) == 0x3000; };
    bench.poke32(2 * 4, 0x1500);
    bench.load(ENTRY, {
        0x203c, 0x1234, 0x5678,            // MOVE.L #$12345678,D0
        0x33c0, 0x0000, 0x3000,            // MOVE.W D0,$3000
    });
    bench.load(0x1500, {
        0x2a4f,                            // MOVEA.L A7,A5
        0x362f, 0x0006,                    // MOVE.W 6(A7),D3       format and vector offset
        0x382f, 0x0008,                    // MOVE.W 8(A7),D4       special status word
        0x3a2f, 0x0012,                    // MOVE.W $12(A7),D5     write data, low word
        0x2c2f, 0x0014,                    // MOVE.L $14(A7),D6     address of the faulty cycle
        0x4e72, 0x2700,                    // STOP #$2700
    });
    if (!run(bench, 1)) {
        std::printf("FAIL bus error on a write: did not reach STOP (pc %08x)\n", bench.pc());
        ++failures;
        return;
    }
    equal("bus error frame is 17 words", bench.a(5), STACK - 34);
    equal("bus error frame format 15, vector offset $08", bench.d(3) & 0xffff, 0xf008);
    // DF, a write (RW clear), supervisor data.
    equal("special status word of a word write", bench.d(4) & 0xffff, 0x1005);
    equal("the data of the faulty write", bench.d(5) & 0xffff, 0x5678);
    equal("address of the faulty write", bench.d(6), 0x3000);
}

}  // namespace

int main(int argc, char **argv) {
    Verilated::commandArgs(argc, argv);
    basics(0);
    basics(3);
    long_frame();
    bus_error_write();
    instruction_set();
    corrected();
    decimal();
    interrupt("level 2 autovector", 0x2000, 2, 0, false, true, 0x2200, 0x0068);
    interrupt("level 4 with vector $40", 0x2000, 4, 0x40, false, true, 0x2400, 0x0100);
    interrupt("level 4 at mask 4 is not taken", 0x2400, 4, 0, false, false, 0, 0);
    interrupt("level 5 at mask 4", 0x2400, 5, 0, false, true, 0x2500, 0x0074);
    interrupt("bus error in the acknowledge is spurious", 0x2000, 2, 0, true, true, 0x2200, 0x0060);
    level_seven();
    level_seven_mask_lowered();
    std::printf(failures ? "fes_68070_cpu: %d failures\n" : "fes_68070_cpu: PASS\n", failures);
    return failures ? 1 : 0;
}

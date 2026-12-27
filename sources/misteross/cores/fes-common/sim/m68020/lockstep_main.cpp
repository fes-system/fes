// SPDX-License-Identifier: GPL-3.0-or-later
// Random programs for lockstep.sv, with waits, port sizes, bus errors, retries, interrupts,
// another bus master, HALT and resets: Vlockstep SEED CLOCKS GAP [FAULTS]. GAP is the number of
// clocks between two enables, or -1 for a random one. With 0 for FAULTS there are no bus
// errors, and a program ends at its first address error or long frame, for two versions that differ there. Ends with 1 at the first difference.
#include "Vlockstep.h"
#include "verilated.h"
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <vector>

static uint64_t state;
static uint32_t rnd() {
    state ^= state << 13; state ^= state >> 7; state ^= state << 17;
    return uint32_t(state >> 16);
}
static bool one_in(uint32_t n) { return rnd() % n == 0; }

// An opcode word: all lines, with more of the groups that are rarely legal.
static uint16_t opcode() {
    static const uint8_t line[] = {0, 0, 1, 2, 3, 4, 4, 4, 5, 6, 7, 8, 9, 11, 12, 13, 14, 14, 14, 0};
    uint32_t r = rnd();
    int group = r >> 24 & 31;
    if (group < 4) return r & 0xfffe;
    if (group == 4) return 0x4e70 | (r & 0xf);              // RESET to RTR
    if (group == 5) return 0x4c00 | (r & 0x7f);             // MUL.L, DIV.L
    if (group == 6) return 0x4e7a | (r & 1);                // MOVEC
    if (group == 7) return 0xe8c0 | (r & 0x73f);            // bit fields
    if (group < 12) return r & 0x7f;
    if (group == 12) return 0xf000 | (r & 0xfff);
    return (r & 0xfff) | line[(r >> 16) % 20] << 12;
}

// A long word of data: often small, mostly even, and at times a plausible exception frame.
static uint32_t operand(int odd_percent) {
    uint32_t d = rnd();
    if (one_in(6)) d = rnd() % 3 - 1;
    if (int(rnd() % 100) >= odd_percent) d &= ~0x10001u;
    if (one_in(3)) d &= 0x0fffffffu | (one_in(4) ? 0xb0000000u : 0);
    if (one_in(8)) d &= 0xffff0fffu;
    if (one_in(16)) d = (d & 0xffff0fff) | rnd() % 3 * 0x1000 | (one_in(4) ? 0xb000 : 0);
    return d;
}

int main(int argc, char **argv) {
    if (argc < 4) { fprintf(stderr, "usage: Vlockstep SEED CLOCKS GAP [FAULTS]\n"); return 2; }
    bool long_frames = argc < 5 || atoi(argv[4]);
    int seed = atoi(argv[1]), gap = atoi(argv[3]);
    long limit = atol(argv[2]), clocks = 0, instructions = 0, errors = 0;
    state = seed * 0x9E3779B97F4A7C15ull + 1;
    Verilated::randReset(2);
    Verilated::randSeed(seed + 1);
    Vlockstep t;
    std::vector<bool> seen(65536);
    auto clock = [&] { t.clk = 1; t.eval(); t.clk = 0; t.eval(); clocks++; };

    while (clocks < limit) {                                // one program from a reset on
        t.rst = t.init = 1; t.seed = rnd(); t.clk_en_p = t.clk_en_n = 0; t.dsack_n = 3; t.ipl_n = 7;
        t.berr_n = t.avec_n = t.br_n = t.cdis_n = t.reset_in_n = t.halt_in_n = 1;
        for (int i = 0; i < 4; i++) clock();
        t.rst = t.init = 0;
        uint32_t mode = rnd();
        bool ports = mode & 1, waits = mode & 2, faults = mode & 4, irqs = mode & 8, dma = mode & 16, halts = mode & 32;
        int odd = one_in(4) ? 15 : 0, until = 0, wait = 0, port = 0, dead = 0;
        bool falling = false, idle = true, halted = false;
        enum { DATA, BERR, RETRY } answer = DATA;
        for (long left = 2000 + rnd() % 40000; left && dead <= 40; left--) {
            t.clk_en_p = t.clk_en_n = 0;
            if (until) until--;
            else {
                (falling ? t.clk_en_n : t.clk_en_p) = 1;
                falling = !falling; until = gap >= 0 ? gap : rnd() % 4;
            }
            if (t.as_n) {
                t.dsack_n = 3; t.berr_n = t.avec_n = 1;
                if (!halted) t.halt_in_n = 1;
            } else {
                if (idle) {                                 // a cycle starts
                    port = ports ? rnd() % 3 : 0;
                    wait = waits ? rnd() % 4 * (rnd() % 3) * (gap + 2) : 0;
                    uint32_t r = rnd() % 1000;
                    answer = !faults ? DATA : (r < 4 && long_frames) || (t.fc == 7 && r < 300) ? BERR : r < 9 ? RETRY : DATA;
                    t.data_in = t.fc == 2 || t.fc == 6 ? uint32_t(opcode()) << 16 | opcode() : operand(odd);
                }
                if (wait) wait--;
                else if (answer != DATA) { t.berr_n = 0; if (answer == RETRY) t.halt_in_n = 0; errors++; }
                else if (t.fc == 7 && t.dsack_n == 3 && one_in(2)) t.avec_n = 0;
                else if (t.avec_n) t.dsack_n = port;
            }
            idle = t.as_n;
            if (one_in(400)) t.ipl_n = irqs ? rnd() & 7 : 7;
            if (one_in(300)) t.br_n = dma ? rnd() & 1 : 1;
            if (one_in(halted ? 30 : 4000)) { halted = halts && !halted; t.halt_in_n = !halted; }
            if (one_in(2000)) t.cdis_n = rnd() & 1;
            if (one_in(20000)) t.reset_in_n = 0;
            else if (one_in(64)) t.reset_in_n = 1;
            clock();
            if (t.insn) { instructions++; seen[t.ir] = true; }
            if (t.fault && !long_frames) break;
            if (t.bad) { printf("seed %d: they differ at clock %ld, opcode %04x\n", seed, clocks, t.ir); return 1; }
            if (t.halt_out) dead++;                         // a double bus fault ends the program
        }
    }
    long opcodes = 0;
    for (bool s : seen) opcodes += s;
    printf("seed %d: the same for %ld clocks, %ld instructions, %ld opcodes, %ld clocks of bus errors\n",
           seed, clocks, instructions, opcodes, errors);
}

// SPDX-License-Identifier: GPL-3.0-or-later
// Runs a memory image on the FES 68EC020 and writes the memory back out.
//
//   Vm68020 IMAGE OUT [--ports] [--waits] [--irq] [--dma] [--slow-enable] [--seed N] [--max CLOCKS]
//
// The image fills memory from address 0 and the program starts through its reset
// vector. A write to FFFFF0 ends the run; a word other than 1 is the number of
// a failed test. A write to FFFFE0 sets the interrupt level, which the
// acknowledge takes back; one to FFFFC0 does so 400 clocks later, and checks that the
// processor then takes the interrupt at once. A write to FFFFD0 prints the clock. E00000 to E0FFFF
// answers with BERR. --ports answers every bus cycle as a port of random width,
// --waits adds random wait states, --irq interrupts the program at random,
// --dma takes the bus away at random, --slow-enable varies the spacing of the
// clock enables. --faults HANDLER puts the bus error handler of faults.S at 600 and answers
// random cycles of the user program, and of RTE, with BERR.
// Along the way the bench checks the bus protocol.
#include "Vm68020.h"
#include "verilated.h"
#include <algorithm>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <string>
#include <vector>

static const uint32_t SIZE = 1u << 24, DONE = 0xFFFFF0, LEVEL = 0xFFFFE0, LATE = 0xFFFFC0, MARK = 0xFFFFD0, MODE = 0xFFFFB0, CHECK = 0xFFFFB4, LEAVE = 0xFFFFB8;
static std::vector<uint8_t> mem(SIZE);

int main(int argc, char** argv) {
    bool ports = false, waits = false, irq = false, slow = false, dma = false;
    uint64_t max = 400000000, seed = 1;
    std::vector<std::string> files;
    std::string faults;
    for (int i = 1; i < argc; i++) {
        std::string a = argv[i];
        if (a == "--ports") ports = true;
        else if (a == "--waits") waits = true;
        else if (a == "--irq") irq = true;
        else if (a == "--dma") dma = true;
        else if (a == "--faults") faults = argv[++i];
        else if (a == "--slow-enable") slow = true;
        else if (a == "--seed") seed = strtoull(argv[++i], nullptr, 0);
        else if (a == "--max") max = strtoull(argv[++i], nullptr, 0);
        else files.push_back(a);
    }
    if (files.size() < 1) { puts("usage: Vm68020 IMAGE [OUT] [options]"); return 2; }
    FILE* f = fopen(files[0].c_str(), "rb");
    if (!f || !fread(mem.data(), 1, SIZE, f)) { printf("cannot read %s\n", files[0].c_str()); return 2; }
    fclose(f);
    if (!faults.empty()) {
        f = fopen(faults.c_str(), "rb");
        if (!f || !fread(&mem[0x600], 1, 0x400, f)) { printf("cannot read %s\n", faults.c_str()); return 2; }
        fclose(f);
        mem[10] = 0x06; mem[11] = 0x00; mem[8] = mem[9] = 0;
    }

    uint64_t x = seed * 0x9E3779B97F4A7C15ull + 1;
    auto rnd = [&](uint32_t n) { x ^= x << 13; x ^= x >> 7; x ^= x << 17; return uint32_t(x >> 32) % n; };

    Verilated::randReset(2);
    Verilated::randSeed(int(seed));
    Vm68020 d;
    d.rst = 1; d.dsack_n = 3; d.berr_n = d.avec_n = d.br_n = d.cdis_n = d.reset_in_n = d.halt_in_n = 1; d.ipl_n = 7;
    uint64_t clocks = 0, cycles = 0;
    int gap = 0, wait = 0, port = 0;
    bool half = false, active = false, prev_as = true, done = false;
    uint32_t a0 = 0; int siz0 = 0, fc0 = 0;
    int irq_wait = 5000;
    unsigned irq_level = 0;
    uint64_t late = 0;                                        // when a late interrupt comes
    int bus_wait = 0, bus_held = 0;
    uint64_t faulted = 0;                                     // cycles that got a random BERR
    uint32_t buffer[16] = {}; unsigned buffers = 0;           // the last data input buffers
    auto in_buffer = [&](uint32_t a) { for (uint32_t b : buffer) if (a - b < 4) return true; return false; };
    bool leaving = false;                                     // the handler is at its RTE
    uint32_t where[8] = {};                                   // the last of them
    auto fail = [&](const char* m) { printf("bus protocol: %s at clock %llu, address %06x\n", m, (unsigned long long)clocks, d.addr); exit(1); };
    for (uint64_t t = 0; clocks < max && !done; t++) {
        if (t == 8) d.rst = 0;
        d.clk_en_p = d.clk_en_n = 0;
        if (gap == 0) { (half ? d.clk_en_n : d.clk_en_p) = 1; half = !half; gap = slow ? rnd(3) : 0; }
        else gap--;
        bool p = d.clk_en_p;
        d.clk = 0; d.eval(); d.clk = 1; d.eval();
        if (p) clocks++;
        if (t < 8) continue;
        if (d.halt_out) { printf("the processor stopped after a double bus fault at clock %llu\n", (unsigned long long)clocks); return 1; }
        if (!d.as_n && prev_as) {                             // a cycle begins
            active = true; cycles++;
            if (d.addr == MARK && !d.rw) printf("mark %llu\n", (unsigned long long)clocks);
            a0 = d.addr; siz0 = d.siz; fc0 = d.fc;
            wait = waits ? rnd(4) * rnd(3) : 0;
            port = ports ? rnd(3) : 0;                        // 0: 32 bits, 1: 16, 2: 8
        } else if (!d.as_n && (d.addr != a0 || d.siz != siz0 || d.fc != fc0)) fail("the address changed during a cycle");
        if (d.as_n && !prev_as) {                             // it ended: do the write
            if (active) fail("the cycle ended without an answer");
            d.dsack_n = 3; d.avec_n = d.berr_n = 1;
        }
        prev_as = d.as_n;
        if (active && !d.as_n && (d.rw || !d.ds_n)) {
            if (wait > 0) { if (p) wait--; }
            else {
                active = false;
                uint32_t a = d.addr & (SIZE - 1);
                int n = d.siz ? d.siz : 4;
                int width = port == 0 ? 4 : port == 1 ? 2 : 1;
                if (d.fc == 7 && (d.addr >> 4) == 0xFFFFFFF) {
                    if ((d.addr >> 1 & 7) != irq_level && !irq) fail("wrong level acknowledged");
                    if (late && clocks > late + 60 && !irq) fail("a late interrupt had to wait");
                    late = 0;
                    d.avec_n = 0; d.ipl_n = 7;
                } else if (d.fc == 7 || (a >> 16) == 0xE0) d.berr_n = 0;
                else if (!faults.empty() && a < 0xA00000 &&
                         (d.fc <= 2 ? rnd(40) == 0 : leaving && d.fc == 5 && d.rw && !in_buffer(a) && rnd(400) == 0)) {
                    d.berr_n = 0; leaving = false; where[faulted++ % 8] = a;
                }
                else {
                    if (d.fc <= 2) leaving = false;
                    int off = a & (width - 1), count = std::min(n, width - off);
                    if (d.rw && a >= MODE && a < MODE + 4) {
                        uint32_t v = rnd(65536) * 65537u;
                        for (int i = 0; i < 4; i++) mem[MODE + i] = v >> (24 - 8 * i);
                    }
                    if (d.rw) {
                        uint32_t v = 0;
                        for (int lane = 0; lane < 4; lane++)
                            v |= uint32_t(lane >= off && lane < off + width - off ? mem[(a & ~(width - 1)) + lane] : rnd(256)) << (24 - 8 * lane);
                        d.data_in = v;
                    } else {
                        for (int i = 0; i < count; i++) mem[(a + i) & (SIZE - 1)] = d.data_out >> (24 - 8 * (off + i));
                        if (!faults.empty() && a + count == CHECK + 4) {
                            uint32_t v = 0; bool known = false;
                            for (int i = 0; i < 4; i++) v = v << 8 | mem[CHECK + i];
                            for (uint32_t w : where) known |= v == w || v == (w & ~3u);    // a narrow port splits a fetch
                            if (!known) fail("a frame names an address that had no bus error");
                        }
                        if (a + count == LEAVE + 4) {
                            leaving = true;
                            uint32_t b = 0;
                            for (int i = 0; i < 4; i++) b = b << 8 | mem[LEAVE + i];
                            buffer[buffers++ % 16] = b;
                        }
                        if (a == DONE + 1 || (a == DONE && count > 1)) done = true;
                        if (a == LEVEL + 1 || (a == LEVEL && count > 1)) { irq_level = mem[LEVEL + 1]; d.ipl_n = 7 - irq_level; }
                        if (a == LATE + 1 || (a == LATE && count > 1)) { irq_level = mem[LATE + 1]; late = clocks + 400; }
                    }
                    d.dsack_n = port == 0 ? 0 : port == 1 ? 1 : 2;
                }
            }
        }
        if (!d.bus_oe && !d.as_n) fail("a cycle while another master has the bus");
        if (d.bus_oe != d.bg_n) fail("the grant and the bus do not agree");
        if (dma && p) {                                       // another master: asks, waits for the grant, stays a while
            if (d.br_n) { if (--bus_wait <= 0) { d.br_n = 0; bus_held = 0; } }
            else if (d.bg_n) { if (++bus_held > 200) fail("the bus is never granted"); }
            else if (rnd(12) == 0) { d.br_n = 1; bus_wait = 5 + rnd(200); }
        }
        if (p && late && clocks == late) d.ipl_n = 7 - irq_level;
        if (irq && p && --irq_wait <= 0) { d.ipl_n = 7 - (1 + rnd(7)); irq_wait = 50 + rnd(400); }
    }
    if (!done) { printf("no end after %llu clocks, last address %06x\n", (unsigned long long)clocks, a0); }
    if (files.size() > 1) {
        f = fopen(files[1].c_str(), "wb"); fwrite(mem.data(), 1, SIZE, f); fclose(f);
    }
    printf("%llu clocks, %llu bus cycles\n", (unsigned long long)clocks, (unsigned long long)cycles);
    if (faulted) printf("%llu of them got a bus error\n", (unsigned long long)faulted);
    int result = mem[DONE] << 8 | mem[DONE + 1];
    if (done && result != 1) printf("test %d of the program failed\n", result);
    return done && result == 1 ? 0 : 1;
}

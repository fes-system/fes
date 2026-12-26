// SPDX-License-Identifier: GPL-3.0-or-later
// Runs a compiled program on the FES 68000 and compares what it reports with
// the same source built for the host. The bench disturbs the CPU with random
// wait states, 6800 cycles, interrupts, DMA, retries and HALT; none of that may
// change a result.
//
//   prog HEXFILE MODE [SEED]     MODE: letters out of w v i d r h, or -; a
//                                digit sets random gaps between clock enables
#include "rig.h"
#include <cstring>

static std::vector<u32> want;
void emit(uint32_t v) { want.push_back(v); }
#include "prog/torture.c"

int main(int argc, char** argv) {
    if (argc < 3) { std::fprintf(stderr, "usage: prog HEXFILE MODE [SEED]\n"); return 2; }
    const char* mode = argv[2];
    auto on = [mode](char c) { return std::strchr(mode, c) != nullptr; };
    Rig r; r.record = false; r.seed = argc > 3 ? std::strtoul(argv[3], nullptr, 0) : 12345;
    for (const char* c = mode; *c; c++) if (*c > '0' && *c <= '9') r.gap = '0' - *c;

    FILE* f = std::fopen(argv[1], "r"); if (!f) { std::perror(argv[1]); return 2; }
    unsigned x; u32 n = 0; char line[200];
    while (std::fgets(line, sizeof line, f)) {
        if (line[0] == '#') continue;
        int used; for (char* s = line; std::sscanf(s, "%4x%n", &x, &used) == 1; s += used) r.mem[n++] = x;
    }
    std::fclose(f);
    torture();

    std::vector<u32> got; u32 high = 0; bool end = false; int unexpected = -1;
    long irqs = 0, grants = 0, retries = 0, halts = 0, slow = 0;
    int level = 0, dma = 0, halt = 0;
    r.reply = [&](const Cycle& c) {
        Reply a;
        if (on('w')) a.waits = r.rnd() % 8 ? r.rnd() % 3 : r.rnd() % 12;
        if (c.fc == 7) {
            r.iack_vector = 24 + (c.addr >> 1 & 7);
            if (r.rnd() & 1) a.ack = VPA;
        } else if (on('v') && r.rnd() % 32 == 0) { a.ack = VPA; slow++; }
        else if (on('r') && !halt && r.rnd() % 32 == 0) { a.ack = RETRY; retries++; }
        return a;
    };
    r.finished = [&](const Cycle& c) {
        if (c.kind == 'r' || r.retrying()) return;
        if (c.addr == 0xF00000) high = c.data;
        if (c.addr == 0xF00002) got.push_back(high << 16 | c.data);
        if (c.addr == 0xF00004) end = true;
        if (c.addr == 0xF00006) { level = 0; irqs++; }
        if (c.addr == 0xF00008) { unexpected = c.data; end = true; }
    };
    r.tick = [&] {
        auto* p = r.top.get();
        if (on('i') && !level && r.rnd() % 600 == 0) level = 1 + r.rnd() % 7;
        p->ipl_n = 7 ^ level;
        if (on('d')) {
            if (dma == 0 && r.rnd() % 300 == 0) { p->br_n = 0; dma = 1; }
            else if (dma == 1 && !p->bg_n && p->as_n && !p->bus_oe) { p->bgack_n = 0; dma = 2 + r.rnd() % 80; grants++; }
            else if (dma > 2) { p->br_n = 1; dma--; }
            else if (dma == 2) { p->br_n = 1; p->bgack_n = 1; dma = 0; }
        }
        if (on('h')) {
            if (!halt && !r.retrying() && r.rnd() % 1000 == 0) { halt = 2 + r.rnd() % 60; p->halt_in_n = 0; halts++; }
            else if (halt && --halt == 0) p->halt_in_n = 1;
        }
    };
    r.boot();
    bool ran = r.run_until([&] { return end || r.top->halt_out; }, 60000000);
    if (!ran) r.fail("no end after %ld clocks", r.t / 2);
    if (r.top->halt_out) r.fail("double fault");
    if (unexpected >= 0) r.fail("unexpected exception, SR %04x", unexpected);
    for (size_t i = 0; i < std::max(want.size(), got.size()); i++)
        if (i >= got.size() || i >= want.size() || got[i] != want[i])
            r.fail("number %zu: got %08x, want %08x", i, i < got.size() ? got[i] : 0, i < want.size() ? want[i] : 0);
    std::printf("prog %-8s %s: %zu results, %ld clocks; %ld interrupts, %ld DMA grants, %ld retries, %ld halts, %ld 6800 cycles\n%s", mode,
                r.errors.empty() ? "ok" : "FAIL", got.size(), r.t / 2, irqs, grants, retries, halts, slow, r.errors.c_str());
    return !r.errors.empty();
}

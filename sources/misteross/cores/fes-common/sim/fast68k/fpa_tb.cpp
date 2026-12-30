// SPDX-License-Identifier: GPL-3.0-or-later
// Runs the lines of fpa_vectors.py through fast68k_fpa, one in every clock where it takes one.
#include "Vfpa_top.h"
#include <verilated.h>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <random>
#include <string>
typedef unsigned __int128 u128;
struct Vec { int op, prec, mode, size; u128 a, b, x; int exc; std::string line; };
static u128 hex(const char *s) { u128 v = 0; for (; *s; s++) v = v << 4 | (*s <= '9' ? *s - '0' : *s - 'a' + 10); return v; }
static void put(u128 v, CData &k, IData &e, QData &m) {
    m = (uint64_t)v; int x = (int)(v >> 64) & 0x7FFF; const int s = (int)(v >> 79) & 1;
    if (x == 0x7FFF) k = s << 3 | ((m & ~0ull >> 1) ? 1 : 2);
    else if (!m) { k = s << 3 | 4; x = 0; } else { k = s << 3; while (!(m >> 63)) { m <<= 1; x--; } }
    e = x & 0x3FFFF;
}
int main(int argc, char **argv) {
    Verilated::commandArgs(argc, argv);
    FILE *f = fopen(argv[1], "r"); const bool gaps = argc > 2 && !strcmp(argv[2], "--gaps");
    auto *t = new Vfpa_top; Vec q[64]; bool used[64] = {}, kept[64]; int open = 0, tag = 0; char line[256]; Vec v; bool have = false; long n = 0, wrong = 0, clocks = 0, idle = 0;
    std::mt19937 rng(1);
    auto next = [&] {
        char a[32], b[32], x[32]; have = fgets(line, sizeof line, f) && sscanf(line, "%d %d %d %d %31s %31s %31s %x", &v.op, &v.prec, &v.mode, &v.size, a, b, x, &v.exc) == 8;
        if (have) { v.a = hex(a); v.b = hex(b); v.x = hex(x); v.line = line; }
    };
    auto tick = [&] { t->clk = 0; t->eval(); t->clk = 1; t->eval(); clocks++; };
    t->rst = 1; t->start = 0; for (int i = 0; i < 20; i++) tick();
    t->rst = 0; next();
    while ((have || open) && idle < 1000) {
        t->clk = 0; t->start = 0;
        if (have) {
            put(v.a, t->ak, t->ae, t->am); put(v.b, t->bk, t->be, t->bm); t->op = v.op; t->prec = v.prec; t->mode = v.mode; t->isz = v.size; t->eval();
            const bool div = v.op == 3 || v.op == 4;
            if (!(gaps && rng() % 3) && t->ready && (!div || t->ready_div) && !used[tag]) {
                t->start = 1; t->tag = tag; t->keep = kept[tag] = rng() & 1; q[tag] = v; used[tag] = true; open++; tag = (tag + 1) & 63; next();
            }
        }
        t->eval(); t->clk = 1; t->eval(); clocks++; idle++;
        if (t->done) {
            idle = 0; if (!used[t->r_tag]) { printf("a result that nobody asked for\n"); return 1; }
            const Vec &w = q[t->r_tag]; used[t->r_tag] = false; open--; u128 r; const int k = t->rk; int e = (int)(t->re << 14) >> 14; uint64_t m = t->rm;
            if (w.op == 5) r = m & (w.size == 0 ? 0xFF : w.size == 1 ? 0xFFFF : 0xFFFFFFFF);
            else if (w.op == 6) r = (k & 13) | 0;
            else {
                if (!(k & 7) && !(m >> 63)) { if (!kept[t->r_tag]) printf("not normalised: "); else while (!(m >> 63)) m <<= 1, e--; }
                if (k & 4) e = 0, m = 0; else if (k & 3) e = 0x7FFF; else if (e < 0) m = -e > 63 ? 0 : m >> -e, e = 0; r = (u128)(k >> 3) << 79 | (u128)e << 64 | m; }
            const int exc = w.op == 6 ? (t->exc >> 5) << 6 : (t->exc >> 5 & 1) * 64 | (t->exc & 31) << 1;
            n++; if (r != w.x || exc != w.exc) { if (wrong++ < 12) printf("%s    got %04x%016llx %02x\n", w.line.c_str(), (unsigned)(r >> 64), (unsigned long long)r, exc); }
        }
    }
    if (open || have) { printf("stuck after %ld\n", n); return 1; }
    printf("%ld operations, %ld clocks, %ld wrong\n", n, clocks, wrong); return wrong != 0;
}

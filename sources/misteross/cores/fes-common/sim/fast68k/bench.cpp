// SPDX-License-Identifier: GPL-3.0-or-later
// Runs an image on the fast 680x0 and writes the memory that it leaves.
//   bench IMAGE [OUT] [--base N] [--lat N --beat N --l2 KB --l2lat N] [--cacr N] [--swap 1 or 2] [--waits] [--irq] [--resets N] [--nc N] [--seed N] [--max N] [--trace FILE] [--berr]
// Without --base the image is 16 MiB at 0 and ends by writing its result to FFFFF0. With it, it is a benchmark: a program at
// that address, whose stack and start are given to the processor in place of the vectors, and which writes to BFE000.
// --resets first interrupts the program N times by a reset, each time with the image as it was.
#include "Vfast68k.h"
#include "Vfast68k___024root.h"
#include "verilated.h"
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <deque>
#include <string>
#include <vector>
typedef unsigned long long u64;
static unsigned char *mem; static const unsigned MASK = 0xFFFFFFF;
static u64 rnd = 88172645463325252ull;
static unsigned rn(unsigned n) { rnd ^= rnd << 13; rnd ^= rnd >> 7; rnd ^= rnd << 17; return unsigned(rnd >> 20) % n; }
static u64 rd64(unsigned a) { u64 v = 0; for (int i = 0; i < 8; i++) v = v << 8 | mem[(a + i) & MASK]; return v; }
int main(int c, char **v) {
    int lat = 20, beat = 1, l2kb = 0, l2lat = 8, nc = 0; bool waits = 0, irq = 0; u64 max = 0, busyto = 0; unsigned base = 0, cacr = 0x80008000; u64 lateat = 0, brief = 0; unsigned unit = 0, resets = 0; FILE *tr = 0; std::string img, out;
    for (int i = 1; i < c; i++) {
        std::string s = v[i]; auto n = [&] { return strtoull(v[++i], 0, 0); };
        if (s == "--lat") lat = n(); else if (s == "--beat") beat = n(); else if (s == "--l2") l2kb = n(); else if (s == "--l2lat") l2lat = n(); else if (s == "--base") base = n();
        else if (s == "--waits") waits = 1; else if (s == "--irq") irq = 1; else if (s == "--resets") resets = n(); else if (s == "--nc") nc = n(); else if (s == "--max") max = n(); else if (s == "--seed") { rnd ^= n() * 0x9E3779B97F4A7C15ull; for (int k = 0; k < 9; k++) rn(2); }
        else if (s == "--cacr") cacr = n(); else if (s == "--swap") unit = 4096 * n(); else if (s == "--trace") tr = fopen(v[++i], "wb"); else if (img.empty()) img = s; else out = s;
    }
    if (!max) max = base ? ~0ull : 40000000;
    mem = (unsigned char *)calloc(1, MASK + 1); FILE *f = fopen(img.c_str(), "rb"); if (!f) return 2; if (!fread(mem + base, 1, 1 << 24, f)) return 2; fclose(f);
    if (unit) memcpy(mem + (1 << 24), mem, 1 << 24);                       // paging.S has every second page 16 MiB higher
    std::vector<unsigned char> fresh; if (resets) fresh.assign(mem, mem + (2 << 24)); u64 up = 20, next = resets ? 20 + rn(6000) : ~0ull;
    std::vector<unsigned> tag(l2kb * 32); std::vector<char> tv(l2kb * 32), td(l2kb * 32); u64 cyc = 0, l2miss = 0, l2ref = 0;
    auto dram = [&](u64 now) { u64 s = now > busyto ? now : busyto; busyto = s + 4 * beat; return s + (waits ? 1 + rn(30) : lat); };
    auto access = [&](unsigned line, bool we, int &gap) -> u64 {
        gap = beat; if (!l2kb) return dram(cyc);
        unsigned i = line % (l2kb * 32); l2ref++; gap = 1;
        if (tv[i] && tag[i] == line) { if (we) td[i] = 1; return cyc + l2lat; }
        l2miss++; u64 r = cyc + l2lat; if (!we) { r = dram(cyc + l2lat / 2); gap = beat; } if (tv[i] && td[i]) dram(cyc); tv[i] = 1; td[i] = we; tag[i] = line; return r;
    };
    Vfast68k t; struct R { u64 at, d; }; std::deque<R> iq, dq; u64 ret = 0, idle = 0, st[16] = {}, sr[16] = {}, ev[7] = {}, se[16][7] = {}, unext = 0; int result = -1; bool pend = 0; unsigned npc = 0, spare = 0, late = 0;
    t.rst = 1; t.ipl = 0;
    for (;; cyc++) {
        if (cyc == next) {
            t.rst = 1; up = cyc + 20; next = --resets ? up + rn(6000) : ~0ull; iq.clear(); dq.clear(); unext = 0; idle = 0; result = -1; spare = 0; lateat = brief = 0; t.ipl = 0;
            memcpy(mem, fresh.data(), fresh.size());
        }
        if (cyc == up) t.rst = 0;
        t.clk = 0; t.i_ack = !waits || rn(2); t.i_nc = nc && (t.i_addr >> 7) * 2654435761u >> 20 & 1; t.d_ack = !waits || rn(2); t.i_valid = t.d_valid = t.u_ack = t.u_err = 0;
        if (iq.size() && iq.front().at <= cyc && (!waits || rn(3))) { t.i_valid = 1; t.i_data = iq.front().d; iq.pop_front(); } else t.i_data = rnd;
        if (dq.size() && dq.front().at <= cyc && (!waits || rn(3))) { t.d_valid = 1; t.d_data = dq.front().d; dq.pop_front(); } else t.d_data = rnd;
        t.eval();
        // What must not be cached: the registers at the top of the image, the custom chips, and some pages by chance.
        unsigned pg = t.look; t.look_nc = base ? pg < 0x1000 : pg == 0xFFF || pg == 0xE00 || (nc && (pg * 2654435761u >> 16) % 100 < unsigned(nc));
        if (t.u_req && !t.rst) {
            if (!unext) unext = cyc + 1 + (waits ? rn(12) : 4);
            else if (cyc >= unext) {
                unext = 0; t.u_ack = 1; unsigned a = t.u_addr, n = 1u << t.u_size;
                if (t.u_we) {
                    unsigned d = t.u_wdata; for (unsigned i = 0; i < n; i++) mem[(a + i) & MASK] = d >> 8 * (n - 1 - i);
                    if (base && a == 0xBFE000) {
                        int i = d & 15; if (d >> 8 == 1) { st[i] = cyc; sr[i] = ret; memcpy(se[i], ev, sizeof ev); }
                        else { double q = ret - sr[i]; printf("%d clocks %8llu instr %7.0f CPI %.2f | confl %.2f flush %.4f rr %.2f miss %.2f empty %.2f seq %.2f slow %.2f\n", i, cyc - st[i], q, (cyc - st[i]) / q, (ev[0] - se[i][0]) / q, (ev[1] - se[i][1]) / q, (ev[2] - se[i][2]) / q, (ev[3] - se[i][3]) / q, (ev[4] - se[i][4]) / q, (ev[5] - se[i][5]) / q, (ev[6] - se[i][6]) / q); }
                    } else if (base && a == 0xBFE004) printf("sum %08x\n", d);
                    else if (base && a == 0xBFE008) { printf("end %llu, %llu instructions, CPI %.3f\n", cyc, ret, double(cyc) / ret); if (l2kb) printf("L2 %llu of %llu missed\n", l2miss, l2ref); return 0; }
                    else if (!base && a == 0xFFFFF0) { if (result < 0) { result = d; t.ipl = 7; if (out.empty()) break; } }           // the handler of level 7 empties the cache
                    else if (!base && a == 0xFFFFF8) break;
                    else if (!base && a == 0xFFFFE0) spare = d & 7;
                    else if (!base && a == 0xFFFFC0) lateat = cyc + 400, late = d & 7;
                    else if (!base && a == 0xFFFFC8) brief = cyc + 5;
                    else if (!base && a >= 0xFFFFE4 && a < 0xFFFFF0) printf("%s %08x\n", a == 0xFFFFEC ? "unexpected exception, pc" : a == 0xFFFFE8 ? "format and vector, or status" : "address", d);
                } else {
                    unsigned d = 0; for (unsigned i = 0; i < n; i++) d = d << 8 | mem[(a + i) & MASK];
                    if (!base && a == 0xFFFFD0) d = cacr;
                    if (!base && a >> 12 == 0xE00) t.u_err = 1;
                    if (base && a == 0) d = base + 0xF00000; if (base && a == 4) d = base;
                    t.u_rdata = d;
                }
            }
        }
        if (irq && result < 0) { if (!t.ipl && !rn(300)) t.ipl = 1 + rn(6); else if (t.ipl && !rn(40)) t.ipl = 0; }
        else if (result < 0) { if (lateat && cyc >= lateat) lateat = 0, spare = late; t.ipl = brief > cyc ? 7 : spare; }
        t.eval();
        if (!t.rst) {
            if (t.i_req && t.i_ack) { int g; u64 a = access(t.i_addr, 0, g); for (int k = 0; k < 4; k++) iq.push_back({a + k * g, rd64(t.i_addr * 32 + k * 8)}); }
            if (t.d_req && t.d_ack) {
                int g; u64 a = access(t.d_addr >> 2, t.d_we, g), line = t.d_addr >> 2 << 5, first = t.d_addr & 3;
                if (t.d_we) for (int k = 0; k < 8; k++) { unsigned w = t.d_wdata[7 - k]; for (int j = 0; j < 4; j++) mem[(line + k * 4 + j) & MASK] = w >> (24 - 8 * j); }
                else for (int k = 0; k < 4; k++) dq.push_back({a + k * g, rd64(line + (first + k) % 4 * 8)});
            }
            if (t.retired) { ret++; idle = 0; pend = 1; npc = t.rootp->fast68k__DOT__sim_npc; } else if (++idle > 20000) { printf("stuck at clock %llu after %llu instructions, next pc %x\n", cyc, ret, npc); return 1; }
            for (int k = 0; k < 7; k++) ev[k] += t.events >> k & 1;
            if (t.halted) { printf("halted at clock %llu after %llu instructions, next pc %x\n", cyc, ret, npc); return 1; }
        }
        t.clk = 1; t.eval();
        if (tr && pend) {                                                    // the registers after each instruction
            unsigned r[18]; r[0] = npc; for (int i = 0; i < 16; i++) r[1 + i] = t.rootp->fast68k__DOT__gr[i];
            auto *p = t.rootp; bool z = p->fast68k__DOT__cZu ? p->fast68k__DOT__cZo : p->fast68k__DOT__cR == 0;
            r[17] = p->fast68k__DOT__cX << 4 | p->fast68k__DOT__cN << 3 | z << 2 | p->fast68k__DOT__cV << 1 | p->fast68k__DOT__cC; fwrite(r, 4, 18, tr);
        }
        pend = 0;
        if (cyc > max) { printf("no end after %llu clocks, %llu instructions, next pc %x\n", cyc, ret, npc); return 1; }
    }
    printf("result %d after %llu clocks, %llu instructions, CPI %.2f\n", result, cyc, ret, double(cyc) / ret);
    if (unit) for (unsigned a = 0x8000; a < 0xC00000; a += unit) if (a / unit & 1) memcpy(mem + a, mem + a + (1 << 24), unit);
    if (!out.empty()) { FILE *o = fopen(out.c_str(), "wb"); fwrite(mem, 1, 1 << 24, o); fclose(o); }
    return result != 1;
}

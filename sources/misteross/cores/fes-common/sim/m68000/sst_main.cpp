// SPDX-License-Identifier: GPL-3.0-or-later
// Runs the SingleStepTests/m68000 vectors against the FES 68000.
//
// Each vector gives the CPU state and memory before one instruction, the state
// after it, and every bus cycle in between with its clock count. The state is
// loaded into the registers directly; everything else is observed at the pins,
// except cycles to odd addresses, which have no strobes.
//
//   sst [-v N] [-n N] file.json.bin...     N failures to print, N cases to run
#include "Vm68000.h"
#include "Vm68000___024root.h"
#include "verilated.h"
#include "steps.h"
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <map>
#include <string>
#include <vector>

struct Cycle { char kind; uint32_t start; uint8_t fc; uint32_t addr; uint16_t data; bool uds, lds; };
struct State {
    uint32_t r[15], usp, ssp, sr, pc, pf[2];
    std::vector<std::pair<uint32_t, uint16_t>> ram;
};
struct Case { std::string name; State in, out; std::vector<Cycle> bus; uint32_t length; };

struct Reader {
    std::vector<uint8_t> d; size_t p = 0;
    uint32_t u32() { uint32_t v; std::memcpy(&v, &d[p], 4); p += 4; return v; }
    uint16_t u16() { uint16_t v; std::memcpy(&v, &d[p], 2); p += 2; return v; }
    uint8_t u8() { return d[p++]; }
    void magic(uint32_t want) { u32(); if (u32() != want) { std::fprintf(stderr, "bad vector file\n"); std::exit(2); } }
    State state() {
        State s; magic(0x01234567);
        for (auto& x : s.r) x = u32();
        s.usp = u32(); s.ssp = u32(); s.sr = u32(); s.pc = u32(); s.pf[0] = u32(); s.pf[1] = u32();
        for (uint32_t n = u32(); n; n--) { uint32_t a = u32(); s.ram.push_back({a, u16()}); }
        return s;
    }
    Case next() {
        Case c; magic(0xABC12367);
        magic(0x89ABCDEF); uint32_t n = u32(); c.name.assign((char*)&d[p], n); p += n;
        c.in = state(); c.out = state();
        magic(0x456789AB); c.length = u32();
        uint32_t t = 0;
        for (n = u32(); n; n--) {
            uint8_t k = u8(); uint32_t clocks = u32();
            if (k) {
                Cycle y; y.kind = " wrtRW"[k]; y.start = t;
                y.fc = u32(); y.addr = u32(); y.data = u32(); y.uds = u32(); y.lds = u32();
                c.bus.push_back(y);
            }
            t += clocks;
        }
        return c;
    }
};

static std::vector<uint16_t> mem(1 << 23);
static VerilatedContext ctx;
static Vm68000* top;
#define R(x) top->rootp->m68000__DOT__##x

static void edge(bool p, bool n) {
    top->clk_en_p = p; top->clk_en_n = n;
    top->clk = 1; top->eval();
    top->clk = 0; top->eval();
}

static void set_reg(int i, uint32_t v) {
    R(rf_h)[i] = v >> 16; R(rf_m)[i] = v >> 8 & 0xFF; R(rf_l)[i] = v & 0xFF;
}
static uint32_t reg(int i) { return uint32_t(R(rf_h)[i]) << 16 | R(rf_m)[i] << 8 | R(rf_l)[i]; }
static uint32_t get_sr() { return R(sr_t) << 15 | R(sr_s) << 13 | R(sr_i) << 8 | R(ccr); }

int main(int argc, char** argv) {
    int show = 3; uint32_t limit = ~0u; int bad_files = 0; long total = 0, passed = 0;
    top = new Vm68000{&ctx};
    top->clk = 0; top->rst = 1; top->dtack_n = 1; top->berr_n = 1; top->vpa_n = 1; top->ipl_n = 7;
    top->br_n = 1; top->bgack_n = 1; top->reset_in_n = 1; top->halt_in_n = 1;
    for (int i = 0; i < 4; i++) edge(false, false);
    top->rst = 0;
    for (int i = 0; i < 4; i++) { edge(false, true); edge(false, false); }

    for (int a = 1; a < argc; a++) {
        if (!std::strcmp(argv[a], "-v")) { show = std::atoi(argv[++a]); continue; }
        if (!std::strcmp(argv[a], "-n")) { limit = std::atoi(argv[++a]); continue; }
        Reader rd;
        FILE* f = std::fopen(argv[a], "rb");
        if (!f) { std::perror(argv[a]); return 2; }
        std::fseek(f, 0, SEEK_END); rd.d.resize(std::ftell(f)); std::rewind(f);
        if (std::fread(rd.d.data(), 1, rd.d.size(), f) != rd.d.size()) return 2;
        std::fclose(f);
        if (rd.u32() != 0x1A3F5D71) { std::fprintf(stderr, "%s: not a vector file\n", argv[a]); return 2; }
        uint32_t count = rd.u32(); if (count > limit) count = limit;
        uint32_t good = 0; std::map<std::string, int> why;
        int shown = 0;

        for (uint32_t t = 0; t < count; t++) {
            Case c = rd.next();
            for (auto& [ad, v] : c.in.ram) mem[ad >> 1] = v;
            for (int i = 0; i < 15; i++) set_reg(i, c.in.r[i]);
            set_reg(15, c.in.usp); set_reg(16, c.in.ssp);
            R(sr_t) = c.in.sr >> 15 & 1; R(sr_s) = c.in.sr >> 13 & 1; R(sr_i) = c.in.sr >> 8 & 7; R(ccr) = c.in.sr & 31;
            R(pc) = c.in.pc; R(pc2) = c.in.pc - 2; R(pc4) = c.in.pc - 4;
            R(irn) = c.in.pf[0]; R(irc) = c.in.pf[1];
            R(trace) = 0; R(group0) = 0; R(in_exc) = 0; R(in_reset) = 0; R(stopped) = 0; top->halt_out = 0;
            R(upc) = U_IDLE1; R(bus__DOT__phase) = 0;
            edge(false, false);
            for (int i = 0; i < 2; i++) { edge(false, true); edge(true, false); }

            // the instruction starts here; half counts half clocks
            std::vector<Cycle> bus; uint32_t half = 0; bool ds = false, hang = false;
            for (;;) {
                bool p = half & 1;
                top->clk_en_p = p; top->clk_en_n = !p; top->eval();
                bool end = R(insn_end) || R(idle_end);
                edge(p, !p); half++;
                bool now = !top->uds_n || !top->lds_n;
                uint32_t word = top->addr;
                if (now && !ds)
                    bus.push_back({top->rw ? 'r' : 'w', half - (top->rw ? 2 : 4), top->fc, word << 1,
                                   top->rw ? mem[word] : top->data_out, !top->uds_n, !top->lds_n});
                if (now && !ds && !top->rw) {
                    uint16_t mask = (top->uds_n ? 0 : 0xFF00) | (top->lds_n ? 0 : 0x00FF);
                    mem[word] = (mem[word] & ~mask) | (top->data_out & mask);
                }
                if (R(bus__DOT__phase) == 1 && !p && R(bus__DOT__odd))
                    bus.push_back({R(s_write) ? 'W' : 'R', half - 1, top->fc, uint32_t(R(cycle_addr)) & 0xFFFFFF, 0, true, true});
                ds = now;
                top->dtack_n = top->as_n;
                top->data_in = mem[word];
                if (end) break;
                if (half > 4000) { hang = true; break; }
            }

            std::string diff; char line[200];
            auto note = [&](const char* k, uint32_t want, uint32_t got) {
                if (want == got) return;
                std::snprintf(line, sizeof line, "      %-10s want %08x got %08x\n", k, want, got); diff += line;
                why[k[0] == 'd' || k[0] == 'a' ? "regs" : k]++;
            };
            if (hang) { diff += "      no end\n"; why["hang"]++; }
            static const char* rn[] = {"d0","d1","d2","d3","d4","d5","d6","d7","a0","a1","a2","a3","a4","a5","a6"};
            for (int i = 0; i < 15; i++) note(rn[i], c.out.r[i], reg(i));
            note("usp", c.out.usp, reg(15)); note("ssp", c.out.ssp, reg(16));
            note("sr", c.out.sr, get_sr()); note("pc", c.out.pc, R(pc));
            note("ir", c.out.pf[0], R(irn)); note("irc", c.out.pf[1], R(irc));
            for (auto& [ad, v] : c.out.ram) if (mem[ad >> 1] != v) {
                std::snprintf(line, sizeof line, "      ram %06x want %04x got %04x\n", ad, v, mem[ad >> 1]); diff += line; why["ram"]++;
            }
            note("length", c.length, half / 2);
            bool same = bus.size() == c.bus.size(), trapv = c.in.pf[0] == 0x4E76;
            for (size_t i = 0; same && i < bus.size(); i++) {
                const Cycle &x = c.bus[i], &y = bus[i];
                uint16_t mask = (x.uds ? 0xFF00 : 0) | (x.lds ? 0xFF : 0);
                bool ae = x.kind == 'R' || x.kind == 'W';
                char k = x.kind == 't' ? 'r' : x.kind;
                // The vectors fetch the word after a taken TRAPV in supervisor space already;
                // their README lists TRAPV as unverified and the trap has not started yet.
                bool fc_ok = x.fc == y.fc || (i == 0 && trapv && (x.fc & 3) == (y.fc & 3));
                same = k == y.kind && x.start * 2 == y.start && fc_ok && (x.addr & 0xFFFFFE) == (y.addr & 0xFFFFFE)
                    && x.uds == y.uds && x.lds == y.lds && (ae || ((x.data ^ y.data) & mask) == 0);
            }
            if (!same) {
                why["bus"]++; diff += "      bus cycles (want | got)\n";
                for (size_t i = 0; i < std::max(bus.size(), c.bus.size()); i++) {
                    std::string s = "       ";
                    if (i < c.bus.size()) { auto& x = c.bus[i]; std::snprintf(line, sizeof line, " %3u %c fc%d %06x %04x %d%d", x.start, x.kind, x.fc, x.addr, x.data, x.uds, x.lds); s += line; }
                    else s += std::string(28, ' ');
                    s += "  | ";
                    if (i < bus.size()) { auto& x = bus[i]; std::snprintf(line, sizeof line, " %3u%s %c fc%d %06x %04x %d%d", x.start / 2, x.start & 1 ? ".5" : "", x.kind, x.fc, x.addr, x.data, x.uds, x.lds); s += line; }
                    diff += s + "\n";
                }
            }
            if (diff.empty()) good++;
            else if (shown++ < show) {
                std::printf("  FAIL %s  (sr %04x)\n%s", c.name.c_str(), c.in.sr, diff.c_str());
            }
            for (auto& [ad, v] : c.in.ram) mem[ad >> 1] = 0;
            for (auto& [ad, v] : c.out.ram) mem[ad >> 1] = 0;
            for (auto& x : bus) if (x.kind == 'w') mem[x.addr >> 1] = 0;
            if (hang) { top->rst = 1; edge(false, false); edge(false, false); top->rst = 0; for (int i = 0; i < 4; i++) edge(false, true); edge(false, false); edge(false, false); }
        }
        std::string base = argv[a]; base = base.substr(base.rfind('/') + 1); base = base.substr(0, base.find(".json"));
        std::printf("%-16s %5u / %5u", base.c_str(), good, count);
        for (auto& [k, n] : why) std::printf("  %s:%d", k.c_str(), n);
        std::printf("\n"); std::fflush(stdout);
        total += count; passed += good; if (good != count) bad_files++;
    }
    std::printf("total %ld of %ld passed, %d file(s) with failures\n", passed, total, bad_files);
    top->final(); delete top;
    return bad_files ? 1 : 0;
}

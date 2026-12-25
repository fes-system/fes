// SPDX-License-Identifier: GPL-3.0-or-later
// Pin-level bench for the FES 68000: clock, memory, bus monitor.
//
// Time is counted in half clocks. After half clock t the pins show state t; an
// even t follows a rising edge of the CPU clock (S0, S2, ...), an odd t a
// falling edge. Inputs set at time t are sampled by the edge that leads to
// t + 1. Nothing in here looks inside the CPU.
#pragma once
#include "Vm68000.h"
#include "verilated.h"
#include <cstdarg>
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <functional>
#include <initializer_list>
#include <memory>
#include <string>
#include <vector>

#ifndef MIN_GAP
#define MIN_GAP 0       // 2 for the model with ADDR_REG = 1
#endif

typedef uint8_t u8;
typedef uint16_t u16;
typedef uint32_t u32;

// How a bus cycle is answered
enum Ack {
    DTACK, VPA, NONE,
    BERR,           // bus error instead of DTACK
    BERR_DTACK,     // both at the same time
    BERR_LATE,      // bus error one clock after DTACK
    RETRY           // BERR and HALT, HALT stays two clocks longer
};

struct Reply { Ack ack = DTACK; int waits = 0; };

struct Pins {
    bool as_n, uds_n, lds_n, rw, data_oe, vma_n, e, bg_n, bus_oe, reset_out, halt_out;
    u8 fc; u32 addr; u16 data;
    bool operator==(const Pins& o) const {
        return as_n == o.as_n && uds_n == o.uds_n && lds_n == o.lds_n && rw == o.rw && data_oe == o.data_oe &&
               vma_n == o.vma_n && e == o.e && bg_n == o.bg_n && bus_oe == o.bus_oe && reset_out == o.reset_out &&
               halt_out == o.halt_out && fc == o.fc && addr == o.addr && data == o.data;
    }
};

struct Cycle {
    char kind;          // 'r' or 'w'
    u8 fc; u32 addr; u16 data; bool uds, lds;
    long start, end;    // first half clock of S0, and of the S0 that follows
};

class Rig {
public:
    VerilatedContext ctx;
    std::unique_ptr<Vm68000> top;
    std::vector<u16> mem;
    std::vector<Pins> wave;                     // one entry per half clock
    std::vector<Cycle> log;
    bool record = true;                         // false: keep neither, for long runs
    std::function<void(const Cycle&)> finished; // called at the end of a bus cycle
    std::function<Reply(const Cycle&)> reply;   // default: DTACK, no waits
    std::function<void()> tick;                 // called after every half clock, may change inputs
    u16 iack_vector = 0;                        // data for an acknowledge cycle ended by DTACK
    long t = -1;
    int gap = 0;                                // clk cycles between enables: fixed, or random up to -gap,
                                                // on top of MIN_GAP
    std::string errors;
    u32 seed = 1;

    Rig() : top(new Vm68000{&ctx}), mem(1 << 23) { power_on(); }
    ~Rig() { top->final(); }

    u32 rnd() { seed ^= seed << 13; seed ^= seed >> 17; seed ^= seed << 5; return seed; }

    void fail(const char* f, ...) {
        char s[300]; va_list a; va_start(a, f); std::vsnprintf(s, sizeof s, f, a); va_end(a);
        if (errors.size() < 4000) { errors += "      "; errors += s; errors += "\n"; }
    }

    // ------------------------------------------------------------- memory
    void words(u32 a, std::initializer_list<int> w) { for (int x : w) { mem[(a & 0xFFFFFF) >> 1] = x; a += 2; } }
    void lword(u32 a, u32 v) { mem[a >> 1] = v >> 16; mem[(a >> 1) + 1] = v; }
    u16 w(u32 a) const { return mem[(a & 0xFFFFFF) >> 1]; }
    u32 l(u32 a) const { return u32(w(a)) << 16 | w(a + 2); }
    bool keep_undo = false;                     // the next reset takes back what the CPU wrote

    // -------------------------------------------------------------- clock
    void power_on() {
        auto* p = top.get();
        p->clk = 0; p->clk_en_p = 0; p->clk_en_n = 0; p->rst = 1; p->data_in = 0;
        p->dtack_n = 1; p->berr_n = 1; p->vpa_n = 1; p->ipl_n = 7; p->br_n = 1; p->bgack_n = 1;
        p->reset_in_n = 1; p->halt_in_n = 1;
        for (int i = 0; i < 4; i++) clk(false, false);
        p->rst = 0;
        t = -1; wave.clear(); log.clear(); active = false; e_edge = 0;
    }

    // one half clock
    void half() {
        for (int n = MIN_GAP + (gap < 0 ? int(rnd() % u32(1 - gap)) : gap); n; n--) {
            clk(false, false);
            if (wave.empty() || (!top->reset_in_n && !top->halt_in_n)) continue;
            // FC follows one clk after the start of S0, nothing else may move
            Pins now = pins(), was = wave.back();
            if (now.as_n) was.fc = now.fc;
            if (!(now == was)) fail("t=%ld: outputs moved without a clock edge", t);
        }
        t++; total++;
        clk(!(t & 1), t & 1);
        if (!record && wave.size() > 1) wave.erase(wave.begin());
        wave.push_back(pins());
        monitor();
        if (tick) tick();
        top->eval();
    }
    void run(long halves) { while (halves-- > 0) half(); }
    bool run_until(const std::function<bool()>& done, long max = 20000) {
        while (max-- > 0) { if (done()) return true; half(); }
        return done();
    }

    // Reset through the pins. Time 0 is the first rising edge after the falling
    // edge that sees RESET and HALT high again.
    void boot(int extra_clocks = 0) { hold_reset(extra_clocks); release_reset(); }
    void hold_reset(int extra_clocks = 0) {
        auto* p = top.get();
        p->ipl_n = 7; p->br_n = 1; p->bgack_n = 1; p->dtack_n = 1; p->berr_n = 1; p->vpa_n = 1;
        p->reset_in_n = 0; p->halt_in_n = 0;
        auto keep = tick; tick = nullptr;
        run(24 + 2 * extra_clocks); if (t & 1) half();
        if (p->reset_out || p->halt_out || p->bus_oe || !(p->as_n && p->uds_n && p->lds_n && p->vma_n && p->bg_n))
            fail("an output is active during a processor reset");
        tick = keep;
        while (!undo.empty()) { mem[undo.back().first] = undo.back().second; undo.pop_back(); }
    }
    void release_reset() {
        top->reset_in_n = 1; top->halt_in_n = 1;
        auto keep = tick; tick = nullptr;
        half();
        tick = keep; t = -1; wave.clear(); log.clear(); active = false;
    }

    // SSP $8000, PC $1000, every other vector n at $2000 + 16n: STOP #$2700
    void standard_memory() {
        std::fill(mem.begin(), mem.end(), 0);
        lword(0, 0x8000); lword(4, 0x1000);
        for (u32 v = 2; v < 256; v++) { lword(4 * v, handler(v)); words(handler(v), {0x4E72, 0x2700}); }
        for (u32 a = 0x1000; a < 0x1400; a += 2) mem[a >> 1] = 0x4E71;
        reply = nullptr; tick = nullptr; errors.clear();
    }
    static u32 handler(u32 v) { return 0x2000 + 16 * v; }

    bool retrying() const { return halt_end || (active && how.ack == RETRY); }

    // ------------------------------------------------------ what happened
    // vectors fetched, in order
    std::vector<int> vectors() const {
        std::vector<int> v;
        for (auto& c : log) if (c.kind == 'r' && c.fc == 5 && c.addr < 0x400 && !(c.addr & 2)) v.push_back(c.addr / 4);
        return v;
    }
    const Cycle* find(char kind, u32 addr, long from = 0) const {
        for (auto& c : log) if (c.kind == kind && c.addr == addr && c.start >= from) return &c;
        return nullptr;
    }
    const Cycle* iack(long from = 0) const {
        for (auto& c : log) if (c.fc == 7 && c.start >= from) return &c;
        return nullptr;
    }
    template <class F> std::string row(long from, int n, F f) const {
        std::string s;
        for (long i = from; i < from + n; i++) s += i < long(wave.size()) ? (f(wave[i]) ? 'H' : 'L') : '?';
        return s;
    }

private:
    Cycle cur{}; Reply how{};
    std::vector<std::pair<u32, u16>> undo;
    bool active = false;
    long total = 0, e_edge = 0, halt_end = 0;   // total never restarts

    void clk(bool p, bool n) {
        top->clk_en_p = p; top->clk_en_n = n;
        top->clk = 1; top->eval();
        top->clk = 0; top->eval();
    }
    Pins pins() const {
        auto* p = top.get();
        return {bool(p->as_n), bool(p->uds_n), bool(p->lds_n), bool(p->rw), bool(p->data_oe), bool(p->vma_n), bool(p->e),
                bool(p->bg_n), bool(p->bus_oe), bool(p->reset_out), bool(p->halt_out), u8(p->fc), u32(p->addr) << 1, u16(p->data_out)};
    }

    // Follows the bus cycle, answers it and checks what must always hold.
    void monitor() {
        auto* p = top.get();
        const Pins& a = wave.back();
        const Pins& b = wave.size() > 1 ? wave[wave.size() - 2] : a;
        bool ds = !a.uds_n || !a.lds_n, ds_was = !b.uds_n || !b.lds_n;

        if (!a.as_n && !b.as_n && (a.addr != b.addr || a.fc != b.fc)) fail("t=%ld: address or FC changed while AS is low", t);
        if (ds && ds_was && a.rw != b.rw) fail("t=%ld: R/W changed while a data strobe is low", t);
        if (ds && ds_was && !a.rw && a.data != b.data) fail("t=%ld: write data changed while a data strobe is low", t);
        if (ds && !a.rw && !a.data_oe) fail("t=%ld: write strobe without data", t);
        if (a.rw && a.data_oe) fail("t=%ld: data driven while R/W is high", t);
        if (ds && a.as_n) fail("t=%ld: data strobe without AS", t);
        if (!a.bus_oe && (!a.as_n || ds || a.data_oe) && (p->reset_in_n || p->halt_in_n)) fail("t=%ld: strobe while the bus is released", t);
        if (a.e != b.e && wave.size() > 1) {
            if (!(t & 1)) fail("t=%ld: E moved with the rising clock edge", t);
            if (e_edge && total - e_edge != (a.e ? 12 : 8)) fail("t=%ld: E was %s for %ld half clocks", t, a.e ? "low" : "high", total - e_edge);
            e_edge = total;
        }

        if (ds && !ds_was) {
            // S2 of a read or S4 of a write
            cur = {a.rw ? 'r' : 'w', a.fc, a.addr, a.data, !a.uds_n, !a.lds_n, t - (a.rw ? 2 : 4), 0};
            how = reply ? reply(cur) : Reply{};
            active = true;
        }
        if (active && !ds && ds_was) {
            cur.end = t + 1;
            if (cur.kind == 'w') {
                u16 m = (cur.uds ? 0xFF00 : 0) | (cur.lds ? 0xFF : 0);
                if (how.ack == DTACK || how.ack == VPA || how.ack == BERR_LATE) {
                    u16& x = mem[cur.addr >> 1];
                    if (keep_undo) undo.push_back({cur.addr >> 1, x});
                    x = (x & ~m) | (cur.data & m);
                }
            }
            if (record) log.push_back(cur);
            if (finished) finished(cur);
            active = false;
            p->dtack_n = 1; p->berr_n = 1; p->vpa_n = 1;
            if (how.ack == RETRY) halt_end = t + 4;
        }
        if (halt_end && t == halt_end) { p->halt_in_n = 1; halt_end = 0; }
        if (active) {
            // S4 of a cycle without waits is cur.start + 4. Every answer arrives
            // as late as it may, data is good for the last half clock only.
            long s4 = cur.start + 4 + 2 * how.waits;
            if (t >= s4) switch (how.ack) {
                case DTACK:      p->dtack_n = 0; break;
                case VPA:        p->vpa_n = 0; break;
                case BERR:       p->berr_n = 0; break;
                case BERR_DTACK: p->berr_n = 0; p->dtack_n = 0; break;
                case BERR_LATE:  p->dtack_n = 0; if (t >= s4 + 2) p->berr_n = 0; break;
                case RETRY:      p->berr_n = 0; p->halt_in_n = 0; break;
                case NONE:       break;
            }
            if (cur.kind == 'r') {
                bool good = how.ack == VPA ? a.e && !a.vma_n : t >= s4 + 2;
                cur.data = cur.fc == 7 ? iack_vector : mem[cur.addr >> 1];
                p->data_in = good ? cur.data : u16(~cur.data);
            }
        }
    }
};

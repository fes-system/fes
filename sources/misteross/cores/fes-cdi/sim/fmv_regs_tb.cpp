// SPDX-License-Identifier: GPL-3.0-or-later
// cdi_fmv_regs against a twin of its rules, over processor cycles (words and
// bytes, at its registers and at random offsets of its storage), the level 4
// acknowledge, DMA words on channel 2 (some sent a clock or two after the
// request dropped, as a channel may), and a decoder that takes the stream at
// random, settles some clocks after each byte, and answers a run late; and
// an audio side that settles some clocks after each byte it takes.
//
// The twin runs a clock behind: what the block did in a clock (a cycle
// answered or not) is seen in the next, as its acknowledge. Checks: each
// read's value, from the twin's state and the decoder's status in the clock
// it was answered; each write's strobes and values; every clock the
// interrupt, the DMA request, GCR's RAM enable and the stream chosen; the
// video and audio streams taken, byte for byte, in order (a flush drops what
// was queued); that a cycle reading or acting on the stream was answered
// only with every byte before it taken and the decoder settled, and an h200
// write only with the audio's taken and settled; how soon the
// rest are answered; that no DMA word is ever lost.
//
// Prints PASS <name> or FAIL <name>: <detail> per check; exits 1 on a failure.
#include "Vcdi_fmv_regs.h"
#include "verilated.h"

#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <deque>
#include <map>
#include <string>
#include <vector>

namespace {

int failures = 0;
void check(const std::string &name, bool ok, const std::string &detail = "") {
    if (ok) std::printf("PASS %s\n", name.c_str());
    else { std::printf("FAIL %s: %s\n", name.c_str(), detail.c_str()); ++failures; }
}
uint32_t noise = 270;
uint32_t rnd() { noise = noise * 1664525u + 1013904223u; return noise >> 8; }
int range(int lo, int hi) { return lo + int(rnd() % uint32_t(hi - lo + 1)); }
bool chance(int n) { return rnd() % uint32_t(n) == 0; }

const long long HZ = 1000000;   // as the bench is built (-GHZ)
enum : unsigned { O_WIDTH = 0x52, O_HEIGHT = 0x54, O_ASPECT = 0x56, O_TC0 = 0x58, O_TC1 = 0x5A, O_ROOM = 0x5E, O_VIER = 0x60,
                  O_VISR = 0x62, O_VTIM = 0x64, O_VSTEP = 0x88, O_RUN = 0x8C, O_CLOCK = 0x98, O_NEWEST = 0xA0, O_AFTER = 0xA4, O_PERIOD = 0xA8,
                  O_PERIOD2 = 0xAA, O_VCMD = 0xC0, O_VSEL = 0xC4, O_GCR = 0xDA, O_ICR = 0xDC, O_VDATA = 0xDE, O_ADATA = 0x11E,
                  O_ACMD = 0x200, O_ACURS = 0x20A, O_AVR_HI = 0x210, O_AVR_LO = 0x212, O_AISR = 0x21A, O_AIER = 0x21C };
const unsigned REGS[] = {O_WIDTH, O_HEIGHT, O_ASPECT, O_TC0, O_TC1, O_ROOM, O_VIER, O_VISR, O_VTIM, O_VSTEP, O_RUN, O_CLOCK, O_NEWEST,
                         O_AFTER, O_PERIOD, O_PERIOD2, O_VCMD, O_VSEL, O_GCR, O_ICR, O_VDATA, O_ADATA, O_ACMD, O_ACURS, O_AVR_HI,
                         O_AVR_LO, O_AISR, O_AIER, 0x66, 0x68, 0x6A, 0x74, 0x76, 0x78, 0x7A, 0x7C, 0x7E};
// The window's registers, given out as their storage words.
const unsigned WINDOW[] = {0x66, 0x68, 0x6A, 0x74, 0x76, 0x78, 0x7A, 0x7C, 0x7E};

// The decoder's side, as given in one clock.
struct In {
    bool drained = true, a_drained = true, show = false, empty = false, field = false, room = false, run_done = false, run_any = false, dma = false, tc_drop = false;
    unsigned show_type = 0, width = 0, height = 0, aspect = 0, rate = 0, period = 0, tc_h = 0, tc_m = 0, tc_s = 0, tc_p = 0;
    unsigned run_a0 = 0, run_a4 = 0, a_set = 0, avr = 0, current = 0, ddata = 0;
};
struct Cycle { bool iack = false, we = false, word = true; unsigned off = 0; unsigned wdata = 0; };

// (a register is its even offset alone: a byte at the odd address is storage)
bool waits_stream(const Cycle &c, unsigned merged) {
    const unsigned w = c.off & 1 ? 0xFFFF : c.off;
    if (!c.we) return w == O_WIDTH || w == O_HEIGHT || w == O_ASPECT || w == O_TC0 || w == O_TC1 || w == O_ROOM || w == O_VISR ||
                      w == O_RUN || w == O_NEWEST || w == O_AFTER || w == O_PERIOD || w == O_PERIOD2;
    return w == O_CLOCK || w == O_VSEL || (w == O_VCMD && !(merged & 0x1100));
}
// An h200 write (its even offset) waits for the audio's bytes.
bool waits_audio(const Cycle &c) { return c.we && c.off == O_ACMD; }
bool is_run(const Cycle &c) { const unsigned w = c.off & 1 ? 0xFFFF : c.off; return !c.we && (w == O_RUN || w == O_NEWEST || w == O_AFTER); }

// The twin: the block's state in a clock.
struct Twin {
    unsigned visr = 0, aisr = 0, vier = 0, aier = 0, vector = 0, avr_high = 0, stream = 0xE0;
    bool vdma = false, adma = false, ram_on = false, vtim_on = false;
    long long rem = 0, per = 0;
    bool run_any = false; unsigned run_a0 = 0, run_a4 = 0;
    std::map<unsigned, unsigned> store;      // words written (the rest zero: cleared after the reset)
    int vwords = 0, awords = 0;              // words in each queue
};
unsigned merge(const Twin &s, const Cycle &c) {
    const unsigned w = c.off & ~1u, old = s.store.count(w) ? s.store.at(w) : 0;
    if (c.word) return c.wdata & 0xffff;
    return c.off & 1 ? (old & 0xff00) | (c.wdata & 0xff) : (old & 0x00ff) | (c.wdata & 0xff) << 8;
}
unsigned value_of(const Twin &s, const In &in, unsigned w, unsigned key, bool &known) {
    known = true;
    if (key != w) return s.store.count(w) ? s.store.at(w) : 0;
    switch (w) {
    case O_WIDTH: return in.width;
    case O_HEIGHT: return in.height;
    case O_ASPECT: return in.aspect << 4 | in.rate;
    case O_TC0: return in.tc_s << 6 | in.tc_p;
    case O_TC1: return unsigned(in.tc_drop) << 11 | in.tc_h << 6 | in.tc_m;
    case O_ROOM: return in.room ? 0x2000 : 0;
    case O_VISR: return s.visr;
    case O_RUN: return s.run_any ? 0x4000 : 0;
    case O_NEWEST: return s.run_any ? s.run_a0 : 0;
    case O_AFTER: return s.run_a4;
    case O_PERIOD: case O_PERIOD2: return in.period;
    case O_AISR: return s.aisr;
    case O_ACURS: return in.current;
    case O_AVR_LO: return in.avr & 0xffff;
    case O_AVR_HI: return s.avr_high;
    default: return s.store.count(w) ? s.store.at(w) : 0;
    }
}

void run(uint32_t seed) {
    noise = seed;
    Vcdi_fmv_regs top;
    auto eval = [&]() { top.eval(); };
    top.reset = 1; top.sel = 0; top.iack = 0; top.dack = 0; top.dtc = 0; top.v_in_ready = 0; top.a_in_ready = 0;
    top.v_drained = 1; top.v_run_done = 0; top.v_show = 0; top.v_empty = 0; top.field_start = 0; top.a_set = 0;
    for (int k = 0; k < 3; ++k) { top.clk = 0; eval(); top.clk = 1; eval(); }
    top.reset = 0; top.clk = 0; eval();

    Twin s;                  // the state in the clock before this one
    In prev;                 // the decoder's side in that clock
    Cycle cyc; bool active = false, answered_prev = false; uint64_t started = 0;
    bool run_asked = false; uint64_t run_at = 0;    // the decoder's run under way, and when it answers
    bool prev_ready = true;                          // (in the clock before: the stream all taken)
    bool prev_aready = true;                         // (and the audio's)
    std::deque<uint8_t> vexp, aexp;                  // bytes given and not yet taken
    std::deque<bool> dreq_hist(4, false);
    int settle = 0, asettle = 0;
    long awaited = 0;
    In cur;
    long cycles = 0, reads = 0, bytes = 0, waited = 0, runs = 0, flushes = 0, dmas = 0, late_dmas = 0, iacks = 0, vtims = 0, full_waits = 0;
    int asks = 0; long bad_ask = 0, gave_ups = 0, drops = 0, during_clear = 0; bool exp_overrun = false; long gave_since = 0;
    int vcount_prev = 0, acount_prev = 0;
    const long LIMIT = 1024;   // the block's WAIT_LIMIT
    long bad_read = 0, bad_write = 0, bad_irq = 0, bad_dreq = 0, bad_stream = 0, bad_wait = 0, bad_latency = 0, bad_level = 0, unknown = 0, bad_window = 0, window_set = 0;
    const long CLOCKS = 400000;
    // A pending expectation from the clock before (the decision) to be checked in this one (the acknowledge).
    long clear_until = 8200, warm = 0, steps_cmd = 0, steps_start = 0, steps_not = 0, field_reads = 0, field_clear = 0, clears = 0;
    for (long now = 0; now < CLOCKS; ++now) {
        // Halfway, between cycles: a reset, the storage written by then cleared again.
        if (now >= CLOCKS / 2 && !warm && !active && !top.ack && !prev.dma) {
            top.reset = 1; top.sel = 0; top.iack = 0; top.dack = 0; top.dtc = 0;
            for (int k = 0; k < 2; ++k) { top.clk = 1; eval(); top.clk = 0; eval(); }
            top.reset = 0; eval();
            s = Twin{}; vexp.clear(); aexp.clear(); prev = In{}; cur = In{}; run_asked = false; settle = 0; asettle = 0;
            for (auto &&d : dreq_hist) d = false;
            vcount_prev = acount_prev = 0; prev_ready = true; prev_aready = true; exp_overrun = false; gave_since = 0;
            warm = now; clear_until = now + 8200;
        }
        // ---- The decoder's side for this clock.
        cur.show = chance(300); cur.show_type = unsigned(range(0, 4)); cur.empty = chance(400); cur.field = chance(300);
        if (chance(60)) { cur.width = unsigned(range(0, 4095)); cur.height = unsigned(range(0, 4095)); cur.aspect = unsigned(range(0, 15)); cur.rate = unsigned(range(0, 15));
                          cur.period = unsigned(range(0, 4095)); cur.tc_h = unsigned(range(0, 31)); cur.tc_m = unsigned(range(0, 63)); cur.tc_s = unsigned(range(0, 63));
                          cur.tc_p = unsigned(range(0, 63)); cur.tc_drop = chance(2); }
        if (chance(20)) cur.room = !cur.room;
        cur.a_set = chance(500) ? 1u << range(0, 15) : 0; cur.avr += unsigned(range(0, 3)); if (chance(5000)) cur.avr += 0x10000;
        if (chance(100)) cur.current = unsigned(range(0, 31));
        cur.run_done = run_asked && now >= long(run_at);
        if (cur.run_done) { run_asked = false; cur.run_any = chance(2); cur.run_a0 = unsigned(range(0, 0x7fff)); cur.run_a4 = unsigned(range(0, 0xffff)); }
        cur.drained = settle == 0; cur.a_drained = asettle == 0;
        // The channel: a word now and then while the request is (or was, a clock or two ago) up, between cycles.
        cur.dma = !active && !top.ack && dreq_hist[size_t(range(0, 2))] && chance(3);
        cur.ddata = rnd() & 0xffff;
        top.v_show = cur.show; top.v_show_type = cur.show_type; top.v_empty = cur.empty; top.field_start = cur.field;
        top.v_width = cur.width; top.v_height = cur.height; top.v_aspect = cur.aspect; top.v_rate = cur.rate; top.v_period90 = cur.period;
        top.v_tc_h = cur.tc_h; top.v_tc_m = cur.tc_m; top.v_tc_s = cur.tc_s; top.v_tc_p = cur.tc_p; top.v_tc_drop = cur.tc_drop; top.v_room = cur.room;
        top.v_run_done = cur.run_done; top.v_run_any = cur.run_any; top.v_run_a0 = cur.run_a0; top.v_run_a4 = cur.run_a4;
        top.v_drained = cur.drained; top.a_drained = cur.a_drained; top.a_set = cur.a_set; top.a_avr = cur.avr; top.a_current = cur.current;
        top.dack = cur.dma; top.dtc = cur.dma; top.ddata = cur.ddata;
        const bool vready = (now / 3000) % 4 != 3 && chance(2), aready = chance(3);
        top.v_in_ready = vready; top.a_in_ready = aready;
        // A new cycle, between others (not in the clock of an acknowledge, nor of a DMA word).
        if (!active && !top.ack && !cur.dma && chance(4)) {
            cyc = Cycle{};
            if (chance(40)) cyc.iack = true;
            else {
                cyc.we = chance(2); cyc.word = !chance(6);
                cyc.off = chance(4) ? unsigned(range(0, 0x1fff)) * 2 : REGS[rnd() % (sizeof REGS / sizeof REGS[0])];
                if (!cyc.word && chance(2)) cyc.off |= 1;
                cyc.wdata = rnd() & 0xffff;
                // (while the decoder takes nothing, a run of stream words: its queue fills and they wait)
                if ((now / 3000) % 4 == 3 && chance(2)) { cyc.we = true; cyc.word = true; cyc.off = O_VDATA; }
                const unsigned w = cyc.off & ~1u;
                if (cyc.we && w == O_VCMD) cyc.wdata = (chance(3) ? 0x8000 : 0) | (chance(3) ? 0x2000 : 0) | (chance(8) ? (chance(2) ? 0x1000 : 0x0100) : 0) | (chance(3) ? 0x10 : 0) | (chance(3) ? 0x08 : 0) | (chance(3) ? 0x40 : 0) | (rnd() & 0x0007);
                if (cyc.we && w == O_ACMD) cyc.wdata = (chance(2) ? 0x8000 : 0) | (rnd() & 3);
                if (cyc.we && w == O_VSTEP && !chance(4)) cyc.wdata = s.store.count(w) && (s.store.at(w) & 0x2002) == 0x2002 && !chance(3) ? 0x0200 : 0x2202;   // (set, written again or cleared, as the driver has it)
                if (cyc.we && w == O_VTIM) cyc.wdata = chance(4) ? 0 : unsigned(range(1, 8));
                if (cyc.we && (w == O_VIER || w == O_AIER) && chance(2)) cyc.wdata = 0;
            }
            active = true; started = uint64_t(now);
        }
        top.sel = active && !cyc.iack; top.iack = active && cyc.iack; top.we = cyc.we; top.word = cyc.word; top.addr = cyc.off; top.wdata = cyc.wdata;
        eval();

        // ---- What the block shows in this clock: the outcome of the clock before.
        const bool ack = top.ack;
        const int vcount = s.vwords, acount = s.awords;   // the queues' words in this clock (the block's own count)
        const bool vempty0 = vexp.empty(), aempty0 = aexp.empty();
        int vpop = 0, apop = 0, vpush = 0, apush = 0;
        // The streams taken in this clock.
        if (top.v_in_valid && vready) {
            ++bytes;
            if (vexp.empty() || vexp.front() != top.v_in_data) { if (++bad_stream <= 5) std::printf("     video byte %02x at %ld: expected %s\n", unsigned(top.v_in_data), now, vexp.empty() ? "none" : std::to_string(vexp.front()).c_str()); }
            if (!vexp.empty()) vexp.pop_front();
            if (vexp.size() % 2 == 0) ++vpop;
            settle = chance(3000) ? range(1100, 1600) : chance(40) ? range(20, 200) : range(0, 6);
        } else if (settle) --settle;
        if (top.a_in_valid && aready) {
            if (aexp.empty() || aexp.front() != top.a_in_data) { if (++bad_stream <= 5) std::printf("     audio byte %02x at %ld\n", unsigned(top.a_in_data), now); }
            if (!aexp.empty()) aexp.pop_front();
            if (aexp.size() % 2 == 0) ++apop;
            asettle = chance(50) ? range(20, 200) : range(0, 4);
        } else if (asettle) --asettle;

        // ---- The twin: the clock before, with what it decided.
        Twin n = s;
        bool vtick = false;
        if (s.vtim_on) { if (s.rem - 5625 <= 0) { n.rem = s.rem - 5625 + s.per; vtick = true; ++vtims; } else n.rem = s.rem - 5625; }
        unsigned vset = (vtick ? 0x100u : 0u) | (prev.empty ? 8u : 0u) | (prev.field ? 0x800u : 0u);
        if (prev.show && prev.show_type >= 1 && prev.show_type <= 3) vset |= 1u << (prev.show_type - 1);
        unsigned visr_was = s.visr, aisr_was = s.aisr;
        if (prev.dma) {
            ++dmas; if (!dreq_hist[0]) ++late_dmas;
            if (s.vdma) { vexp.push_back(uint8_t(prev.ddata >> 8)); vexp.push_back(uint8_t(prev.ddata)); ++vpush; }
            else { aexp.push_back(uint8_t(prev.ddata >> 8)); aexp.push_back(uint8_t(prev.ddata)); ++apush; }
        }
        if (top.v_run_req) ++asks;
        if (active && run_asked == false && is_run(cyc) && top.v_run_req) {   // the run asked in this clock
            ++runs; run_asked = true; run_at = uint64_t(now) + uint64_t(chance(4) ? range(50, 400) : range(1, 20));
            if (!prev_ready) { if (++bad_wait <= 5) std::printf("     run asked at %ld before the stream was in\n", now); }
        }
        if (prev.run_done) { n.run_any = prev.run_any; n.run_a0 = prev.run_a0; n.run_a4 = prev.run_a4; }
        if (ack) {
            ++cycles;
            // Given up on: answered at the limit, not ready in the clock it was answered.
            const unsigned cw = cyc.off & ~1u;
            const bool data_w = !cyc.iack && cyc.we && !(cyc.off & 1) && (cw == O_VDATA || cw == O_ADATA);
            const bool ready_then = data_w ? (cw == O_VDATA ? vcount_prev < 16 : acount_prev < 16)
                                           : !(waits_stream(cyc, merge(s, cyc)) && !prev_ready) && !(waits_audio(cyc) && !prev_aready);
            const bool given_up = !cyc.iack && now == long(started) + 3 + LIMIT && !ready_then;
            if (given_up) { ++gave_ups; ++gave_since; if (data_w) { ++drops; exp_overrun = true; } }
            if (bool(top.gave_up) != (gave_since != 0) && ++bad_wait <= 5) std::printf("     gave_up %d at %ld, twin %ld\n", int(top.gave_up), now, gave_ups);
            if (asks != (!cyc.iack && is_run(cyc) && !given_up ? 1 : 0) && ++bad_ask <= 5) std::printf("     cycle %03x at %ld asked for %d runs\n", cyc.off, now, asks);
            asks = 0;
            if (cyc.iack) {
                ++iacks;
                if ((top.rdata & 0xff) != s.vector && ++bad_read <= 5) std::printf("     iack at %ld: vector %02x, twin %02x\n", now, unsigned(top.rdata & 0xff), s.vector);
            } else {
                const unsigned w = cyc.off & ~1u, key = cyc.off & 1 ? 0xFFFF : w, m = merge(s, cyc);
                if (waits_audio(cyc)) { ++awaited; if (!prev_aready && !given_up && ++bad_wait <= 5) std::printf("     200 answered at %ld before the audio was in\n", now); }
                if (waits_stream(cyc, m)) { ++waited; if ((!is_run(cyc) && !prev_ready && !given_up) && ++bad_wait <= 5) std::printf("     %03x answered at %ld before the stream was in\n", w, now); }
                else if (!data_w && !waits_audio(cyc) && started >= clear_until && now != long(started) + 3) { if (++bad_latency <= 5) std::printf("     %03x answered %ld clocks after it began\n", w, now - long(started)); }
                if (data_w && now != long(started) + 3) ++full_waits;
                if (started < clear_until && now > long(started) + 3) ++during_clear;
                if (cyc.we) {
                    const unsigned was = s.store.count(w) ? s.store.at(w) : 0;
                    n.store[w] = m;
                    bool ok = top.a_write && top.a_off == cyc.off && top.a_value == m;
                    ok = ok && bool(top.v_clock_given) == (key == O_CLOCK) && (key != O_CLOCK || top.v_clock_value == (m & 0x7fff));
                    const bool flush = key == O_VCMD && (m & 0x1100);
                    ok = ok && bool(top.v_flush) == flush && bool(top.v_clear_shown) == (key == O_VCMD && (m & 0x2000)) && bool(top.v_display_on) == (key == O_VCMD && (m & 8)) && bool(top.v_display_off) == (key == O_VCMD && (m & 0x10));
                    const bool step = (key == O_VCMD && (m & 0x40)) || (key == O_VSTEP && (m & 0x2002) == 0x2002 && (was & 0x2002) != 0x2002);
                    steps_not += key == O_VSTEP && (m & was & 0x2002) == 0x2002;
                    ok = ok && bool(top.v_display_step) == step;
                    steps_cmd += step && key == O_VCMD; clears += key == O_VCMD && (m & 0x2000); steps_start += step && key == O_VSTEP;
                    if (!ok && ++bad_write <= 5) std::printf("     write %03x=%04x at %ld: strobes wrong\n", cyc.off, m, now);
                    if (given_up && data_w) {}   // (the word dropped)
                    else switch (key) {
                    case O_VIER: n.vier = m; break;
                    case O_VTIM: n.vtim_on = m != 0; n.rem = (long long)(m + 1) * HZ; n.per = (long long)(m + 1) * HZ; break;
                    case O_VCMD: n.vdma = m & 0x8000; if (flush) { ++flushes; vexp.clear(); vpush = -1000; } break;
                    case O_VSEL: n.stream = 0xE0 | (m & 15); break;
                    case O_GCR: n.ram_on = true; break;
                    case O_ICR: n.vector = (m >> 3) & 0xff; break;
                    case O_VDATA: vexp.push_back(uint8_t(m >> 8)); vexp.push_back(uint8_t(m)); ++vpush; break;
                    case O_ADATA: aexp.push_back(uint8_t(m >> 8)); aexp.push_back(uint8_t(m)); ++apush; break;
                    case O_ACMD: n.adma = m & 0x8000; break;
                    case O_AIER: n.aier = m; break;
                    default: break;
                    }
                } else {
                    ++reads;
                    bool known; const unsigned v = value_of(s, prev, w, key, known);
                    const unsigned want = cyc.word ? v : (cyc.off & 1 ? v & 0xff : v >> 8);
                    if (!s.store.count(w)) ++unknown;   // (storage never written: zero, as cleared)
                    if (known && top.rdata != want && ++bad_read <= 5) std::printf("     read %03x%s at %ld: %04x, twin %04x\n", cyc.off, cyc.word ? "" : " (byte)", now, unsigned(top.rdata), want);
                    if (key == O_VISR) { field_reads += (v & 0x800) != 0; field_clear += !(v & 0x800); visr_was = 0; }
                    if (key == O_AISR) aisr_was = 0;
                    if (key == O_AVR_LO) n.avr_high = prev.avr >> 16;
                    if (top.a_write && ++bad_write <= 5) std::printf("     a read at %ld gave a write strobe\n", now);
                }
            }
            active = false;
        } else if (top.a_write || top.v_clock_given || top.v_flush || top.v_clear_shown || top.v_display_on || top.v_display_off || top.v_display_step) {
            if (++bad_write <= 5) std::printf("     a strobe at %ld with no write answered\n", now);
        }
        n.visr = visr_was | vset; n.aisr = aisr_was | prev.a_set;
        // (the counts in the next clock: a flush empties the queue at this clock's edge, what was taken in it too)
        n.vwords = vpush < 0 ? 0 : vcount - vpop + vpush; n.awords = acount - apop + apush;
        s = n;

        // ---- Every clock: the levels.
        if (top.irq != (((s.visr & s.vier) | (s.aisr & s.aier)) != 0) && ++bad_irq <= 5) std::printf("     irq at %ld: %d, twin visr %04x vier %04x\n", now, int(top.irq), s.visr, s.vier);
        const bool want_dreq = s.vdma ? 16 - vcount - (vpush > 0 ? vpush : 0) >= 4 : s.adma && 16 - acount - apush >= 4;
        if (bool(top.dreq) != want_dreq && ++bad_dreq <= 5) std::printf("     dreq at %ld: %d, twin %d (video words %d)\n", now, int(top.dreq), int(want_dreq), vcount);
        if ((bool(top.ram_on) != s.ram_on || top.v_stream_id != s.stream) && ++bad_level <= 5) std::printf("     levels at %ld\n", now);
        {
            const unsigned got[9] = {top.border_r, top.border_g, top.border_b, top.win_y, top.win_x, top.win_h, top.win_w, top.src_y, top.src_x};
            for (int k = 0; k < 9; ++k) {
                const unsigned want = s.store.count(WINDOW[k]) ? s.store.at(WINDOW[k]) : 0;
                if (got[k] != want && ++bad_window <= 5) std::printf("     window register %02x at %ld: %04x, twin %04x\n", WINDOW[k], now, got[k], want);
                if (want) ++window_set;
            }
        }

        // The stream all in, as the block sees it in this clock (for a cycle answered in the next).
        // (nothing given and not taken as the clock began, and the decoder settled)
        prev_ready = cur.drained && vempty0;
        prev_aready = cur.a_drained && aempty0;
        dreq_hist.pop_back(); dreq_hist.push_front(top.dreq);
        vcount_prev = vcount; acount_prev = acount;
        prev = cur;
        top.clk = 1; eval(); top.clk = 0; eval();
    }
    const std::string at = " (seed " + std::to_string(seed) + ")";
    std::printf("     %ld cycles (%ld reads, %ld iack), %ld waited for the stream, %ld runs, %ld flushes, %ld stream words waited for room;\n"
                "     %ld stream bytes taken, %ld DMA words (%ld after the request dropped), %ld VTIM ticks, %ld reads of words never written\n",
                cycles, reads, iacks, waited, runs, flushes, full_waits, bytes, dmas, late_dmas, vtims, unknown);
    std::printf("     %ld given up on at the limit (%ld stream words dropped), %ld waited for the storage to clear\n", gave_ups, drops, during_clear);
    check("each read as the twin's" + at, bad_read == 0, std::to_string(bad_read));
    check("each write's strobes, and none else" + at, bad_write == 0, std::to_string(bad_write));
    check("the interrupt every clock" + at, bad_irq == 0, std::to_string(bad_irq));
    check("the DMA request every clock" + at, bad_dreq == 0, std::to_string(bad_dreq));
    check("RAM enable and the stream chosen every clock" + at, bad_level == 0, std::to_string(bad_level));
    check("the window's registers every clock, as their storage" + at, bad_window == 0 && window_set > 1000, std::to_string(bad_window));
    check("the streams taken in order, a flush dropping what was queued" + at, bad_stream == 0 && bool(top.overrun) == exp_overrun, std::to_string(bad_stream));
    check("a cycle on the stream answered after it is all in" + at, bad_wait == 0, std::to_string(bad_wait));
    check("each run read asks the decoder once, and nothing else does" + at, bad_ask == 0, std::to_string(bad_ask));
    check("the rest answered three clocks on" + at, bad_latency == 0, std::to_string(bad_latency));
    check("the bench covered every kind" + at, steps_cmd > 20 && steps_start > 20 && steps_not > 5 && field_reads > 20 && field_clear > 20 && clears > 20 && waited > 100 && awaited > 20 && runs > 20 && flushes > 5 && late_dmas > 0 && iacks > 20 && vtims > 10 && full_waits > 0 && dmas > 1000 && gave_ups > drops && drops > 0 && during_clear > 1 && unknown > 100,
          "steps " + std::to_string(steps_cmd) + " + " + std::to_string(steps_start) + " written again " + std::to_string(steps_not) + " fields read " + std::to_string(field_reads) + " not " + std::to_string(field_clear) + " plane cleared " + std::to_string(clears) + " waited " + std::to_string(waited) + " runs " + std::to_string(runs) + " flushes " + std::to_string(flushes) + " late DMA " + std::to_string(late_dmas) +
          " given up " + std::to_string(gave_ups) + " dropped " + std::to_string(drops) + " clearing " + std::to_string(during_clear) +
          " iack " + std::to_string(iacks) + " vtim " + std::to_string(vtims) + " full " + std::to_string(full_waits) + " dma " + std::to_string(dmas));
}

} // namespace

int main(int argc, char **argv) {
    Verilated::commandArgs(argc, argv);
    if (const char *e = std::getenv("REGS_SEED")) run(uint32_t(std::strtoul(e, nullptr, 0)));
    else for (uint32_t seed : {270u, 151u, 155u, 34u}) run(seed);
    return failures ? 1 : 0;
}

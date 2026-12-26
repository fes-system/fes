// SPDX-License-Identifier: GPL-3.0-or-later
// Pin-level tests of the FES 68000. Everything SingleStepTests cannot show:
// bus waveforms, wait states, E and VPA, arbitration, bus errors, HALT, reset,
// interrupts, trace, STOP and the complete opcode map.
//
// Expected values come from the M68000 User's Manual (9th edition) unless a
// test says otherwise. Section and table numbers refer to it.
//
//   pins [-g GAP]        GAP: clk cycles between the CPU clock enables; a
//                        negative number means random, up to -GAP
//   pins -o PART/PARTS   opcode map only, one part of it
#include "opcodes.h"
#include "rig.h"
#include <algorithm>
#include <set>

static int gap = 0, passed = 0, failed = 0;

template <class F> static void test(const char* name, F f) {
    Rig r; r.gap = gap; r.standard_memory();
    f(r);
    bool ok = r.errors.empty();
    if (!ok) std::printf("  FAIL %s\n%s", name, r.errors.c_str());
    (ok ? passed : failed)++;
}

static void eq(Rig& r, const char* what, long got, long want) {
    if (got != want) r.fail("%s: got %ld ($%lx), want %ld ($%lx)", what, got, got, want, want);
}
static void eq(Rig& r, const char* what, const std::string& got, const std::string& want) {
    if (got != want) r.fail("%s: got %s, want %s", what, got.c_str(), want.c_str());
}
static void eq(Rig& r, const char* what, const std::vector<int>& got, const std::vector<int>& want) {
    if (got == want) return;
    std::string g, w; for (int x : got) g += " " + std::to_string(x); for (int x : want) w += " " + std::to_string(x);
    r.fail("%s: got%s, want%s", what, g.c_str(), w.c_str());
}

// ------------------------------------------------------------------ helpers
// Interrupt request: raise LEVEL at time WHEN, drop it in the acknowledge cycle.
static std::function<void()> request(Rig& r, long when, int level, bool drop = true) {
    return [&r, when, level, drop] {
        if (r.t == when) r.top->ipl_n = 7 ^ level;
        if (drop && r.top->fc == 7 && !r.top->as_n) r.top->ipl_n = 7;
    };
}
static std::function<Reply(const Cycle&)> answer(u32 addr, Ack ack, int waits = 0) {
    return [=](const Cycle& c) { return c.addr == (addr & 0xFFFFFE) ? Reply{ack, waits} : Reply{}; };
}

struct Want { char kind; int fc; u32 addr; int clock; int data; };      // data -1: not checked
static void expect_cycles(Rig& r, long base, const std::vector<Want>& want) {
    size_t i = 0;
    while (i < r.log.size() && r.log[i].start < base) i++;
    for (auto& x : want) {
        if (i == r.log.size()) { r.fail("missing cycle %c fc%d %06x at clock %d", x.kind, x.fc, x.addr, x.clock); return; }
        const Cycle& c = r.log[i++];
        if (c.kind != x.kind || c.fc != x.fc || c.addr != x.addr || c.start != base + 2 * x.clock || (x.data >= 0 && c.data != x.data))
            r.fail("want %c fc%d %06x clock %d data %04x, got %c fc%d %06x clock %g data %04x", x.kind, x.fc, x.addr,
                   x.clock, x.data & 0xFFFF, c.kind, c.fc, c.addr, (c.start - base) / 2.0, c.data);
    }
}

// ==================================================================== reset
static void reset_tests() {
    // Table 8-14: 40 clocks from RESET and HALT negated to the first instruction.
    test("reset sequence", [](Rig& r) {
        r.boot(); r.run(100);
        expect_cycles(r, 0, {{'r', 6, 0, 14, 0}, {'r', 6, 2, 18, 0x8000}, {'r', 6, 4, 22, 0}, {'r', 6, 6, 26, 0x1000},
                             {'r', 6, 0x1000, 30, -1}, {'r', 6, 0x1002, 36, -1}, {'r', 6, 0x1004, 40, -1}});
    });
    test("reset sets S, clears T, mask 7", [](Rig& r) {
        // MOVE #$0000,SR has made it user mode with mask 0 before the reset
        r.words(0x1000, {0x46FC, 0x0000}); r.boot(); r.run(140);
        r.words(0x1000, {0x40F8, 0x3000});                          // MOVE SR,$3000
        r.boot(); r.run(140);
        eq(r, "SR", r.w(0x3000) & 0xFF00, 0x2700);
    });
    test("RESET alone does not reset the processor", [](Rig& r) {
        r.boot(); r.run(100); r.top->reset_in_n = 0; r.run(60); r.top->reset_in_n = 1; r.run(40);
        eq(r, "vector reads", std::count_if(r.log.begin(), r.log.end(), [](const Cycle& c) { return c.addr == 0; }), 1);
    });
    test("reset ends a cycle that is waiting", [](Rig& r) {
        r.words(0x1000, {0x3038, 0x5000}); r.reply = answer(0x5000, NONE);
        r.boot(); r.run(200); eq(r, "AS waiting", r.top->as_n, 0);
        r.reply = nullptr; r.boot(); r.run(60);
        expect_cycles(r, 0, {{'r', 6, 0, 14, 0}, {'r', 6, 2, 18, 0x8000}});
    });
    // Section 6.3.1 and the RESET instruction: 124 clocks low, 132 in all.
    test("RESET instruction", [](Rig& r) {
        r.words(0x1000, {0x4E70}); r.boot(); r.run(80 + 2 * 140);
        long low = -1, high = -1;
        for (long i = 1; i < long(r.wave.size()); i++) {
            if (r.wave[i].reset_out && !r.wave[i - 1].reset_out) low = i;
            if (!r.wave[i].reset_out && r.wave[i - 1].reset_out) high = i;
        }
        eq(r, "clocks low", (high - low) / 2, 124);
        const Cycle* next = r.find('r', 0x1006, 80); eq(r, "length", next ? (next->start - 80) / 2 : -1, 132);
    });
}

// ================================================================ bus cycles
static void bus_tests() {
    // Section 5.1.1, 5.1.2: one letter per state S0 to S7, then the next S0.
    test("read cycle", [](Rig& r) {
        r.words(0x1000, {0x3038, 0x5000, 0x31C0, 0x5002}); r.mem[0x5000 >> 1] = 0x1234;     // MOVE $5000,D0  MOVE D0,$5002
        r.boot(); r.run(160);
        const Cycle* c = r.find('r', 0x5000); if (!c) { r.fail("no read"); return; }
        eq(r, "AS ", r.row(c->start, 9, [](const Pins& p) { return p.as_n; }),    "HHLLLLLHH");
        eq(r, "UDS", r.row(c->start, 9, [](const Pins& p) { return p.uds_n; }),   "HHLLLLLHH");
        eq(r, "LDS", r.row(c->start, 9, [](const Pins& p) { return p.lds_n; }),   "HHLLLLLHH");
        eq(r, "R/W", r.row(c->start, 9, [](const Pins& p) { return p.rw; }),      "HHHHHHHHH");
        eq(r, "A  ", r.row(c->start + 1, 7, [](const Pins& p) { return p.addr == 0x5000; }), "HHHHHHH");
        eq(r, "FC ", r.row(c->start + 1, 7, [](const Pins& p) { return p.fc == 5; }), "HHHHHHH");
        eq(r, "D  ", r.row(c->start, 9, [](const Pins& p) { return p.data_oe; }), "LLLLLLLLL");
        eq(r, "data stored", r.w(0x5002), 0x1234);
    });
    test("write cycle", [](Rig& r) {
        r.words(0x1000, {0x303C, 0xBEEF, 0x31C0, 0x5002});          // MOVE #$BEEF,D0  MOVE D0,$5002
        r.boot(); r.run(160);
        const Cycle* c = r.find('w', 0x5002); if (!c) { r.fail("no write"); return; }
        eq(r, "AS ", r.row(c->start, 9, [](const Pins& p) { return p.as_n; }),    "HHLLLLLHH");
        eq(r, "UDS", r.row(c->start, 9, [](const Pins& p) { return p.uds_n; }),   "HHHHLLLHH");
        eq(r, "LDS", r.row(c->start, 9, [](const Pins& p) { return p.lds_n; }),   "HHHHLLLHH");
        eq(r, "R/W", r.row(c->start, 9, [](const Pins& p) { return p.rw; }),      "HHLLLLLLH");
        eq(r, "D  ", r.row(c->start, 9, [](const Pins& p) { return p.data_oe; }), "LLLHHHHHL");
        eq(r, "D=BEEF", r.row(c->start + 3, 5, [](const Pins& p) { return p.data == 0xBEEF; }), "HHHHH");
    });
    test("byte strobes", [](Rig& r) {
        // MOVE.B #$5A,D0; to $5000 and $5003; read back both and store the sum
        r.words(0x1000, {0x103C, 0x005A, 0x11C0, 0x5000, 0x11C0, 0x5003, 0x1238, 0x5000, 0xD238, 0x5003, 0x11C1, 0x5005});
        r.boot(); r.run(400);
        const Cycle *a = r.find('w', 0x5000), *b = r.find('w', 0x5002), *c = r.find('r', 0x5000), *d = r.find('r', 0x5002);
        if (!a || !b || !c || !d) { r.fail("cycle missing"); return; }
        eq(r, "strobes", a->uds * 8 + a->lds * 4 + b->uds * 2 + b->lds, 9);
        eq(r, "strobes, read", c->uds * 8 + c->lds * 4 + d->uds * 2 + d->lds, 9);
        eq(r, "byte on both halves", a->data, 0x5A5A); eq(r, "sum", r.w(0x5004), 0xB4);
    });
    // Section 5.1.3: S0 to S19, AS low throughout.
    test("read-modify-write cycle", [](Rig& r) {
        r.words(0x1000, {0x4AF8, 0x5000}); r.mem[0x5000 >> 1] = 0x1234; r.boot(); r.run(160);   // TAS $5000
        const Cycle* c = r.find('r', 0x5000); if (!c) { r.fail("no read"); return; }
        eq(r, "AS ", r.row(c->start, 21, [](const Pins& p) { return p.as_n; }),    "HHLLLLLLLLLLLLLLLLLHH");
        eq(r, "UDS", r.row(c->start, 21, [](const Pins& p) { return p.uds_n; }),   "HHLLLLLHHHHHHHHHLLLHH");
        eq(r, "LDS", r.row(c->start, 21, [](const Pins& p) { return p.lds_n; }),   "HHHHHHHHHHHHHHHHHHHHH");
        eq(r, "R/W", r.row(c->start, 21, [](const Pins& p) { return p.rw; }),      "HHHHHHHHHHHHHHLLLLLLH");
        eq(r, "D  ", r.row(c->start, 21, [](const Pins& p) { return p.data_oe; }), "LLLLLLLLLLLLLLLHHHHHL");
        eq(r, "memory", r.w(0x5000), 0x9234);
    });
    test("wait states", [](Rig& r) {
        r.words(0x1000, {0x31F8, 0x5000, 0x5002}); r.mem[0x5000 >> 1] = 0x4321;                 // MOVE $5000,$5002
        for (int n = 0; n < 8; n++) {
            r.reply = [n](const Cycle& c) { return c.addr >> 4 == 0x500 ? Reply{DTACK, n} : Reply{}; };
            r.mem[0x5002 >> 1] = 0; r.boot(); r.run(240);
            const Cycle *a = r.find('r', 0x5000), *b = r.find('w', 0x5002);
            if (!a || !b) { r.fail("cycle missing"); return; }
            eq(r, "read clocks", (a->end - a->start) / 2, 4 + n); eq(r, "write clocks", (b->end - b->start) / 2, 4 + n);
            eq(r, "data", r.w(0x5002), 0x4321);
        }
    });
}

// ================================================================== E, VPA
// Appendix B: 10 to 19 clocks. Figure 10-6 note 2: the strobes and E fall back
// on the same clock edge. VMA is low well before E rises.
static void vpa_tests() {
    test("6800 cycles", [](Rig& r) {
        r.words(0x1000, {0x31F8, 0x5000, 0x5002}); r.mem[0x5000 >> 1] = 0x4321;
        for (int rd = 0; rd < 2; rd++) {
            std::set<long> lengths;
            u32 addr = rd ? 0x5000 : 0x5002;
            r.reply = answer(addr, VPA);
            for (int j = 0; j < 10; j++) {                          // E runs on: one clock later in each round
                r.mem[0x5002 >> 1] = 0; r.boot(8); r.run(240);
                const Cycle* c = r.find(rd ? 'r' : 'w', addr); if (!c) { r.fail("cycle missing"); return; }
                lengths.insert((c->end - c->start) / 2);
                eq(r, "E  ", r.row(c->end - 14, 15, [](const Pins& p) { return p.e; }), "LLLLLHHHHHHHHLL");
                eq(r, "AS ", r.row(c->end - 14, 15, [](const Pins& p) { return p.as_n; }), "LLLLLLLLLLLLLHH");
                eq(r, "VMA", r.row(c->end - 14, 15, [](const Pins& p) { return p.vma_n; }), "HLLLLLLLLLLLLLH");
                eq(r, "data", r.w(0x5002), 0x4321);
            }
            eq(r, "lengths", std::vector<int>(lengths.begin(), lengths.end()), {10, 11, 12, 13, 14, 15, 16, 17, 18, 19});
        }
    });
    test("VPA after wait states", [](Rig& r) {
        r.words(0x1000, {0x31F8, 0x5000, 0x5002}); r.mem[0x5000 >> 1] = 0x4321;
        r.reply = answer(0x5000, VPA, 3);
        std::set<long> lengths;
        for (int j = 0; j < 10; j++) {
            r.boot(8); r.run(240); const Cycle* c = r.find('r', 0x5000); if (!c) { r.fail("cycle missing"); return; }
            lengths.insert((c->end - c->start) / 2); eq(r, "data", r.w(0x5002), 0x4321);
        }
        eq(r, "shortest", *lengths.begin(), 13); eq(r, "longest", *lengths.rbegin(), 22);
    });
}

// =============================================================== interrupts
static void set_mask(Rig& r, int m) { r.words(0x1000, {0x46FC, 0x2000 | m << 8}); }      // MOVE #m,SR

static void interrupt_tests() {
    // Table 8-14: 44 clocks. Order from Motorola's patent 4,325,121 and vAmiga.
    test("vectored interrupt, 44 clocks", [](Rig& r) {
        set_mask(r, 0); r.iack_vector = 0x40; r.words(r.handler(0x40), {0x4E71, 0x4E71, 0x4E71});
        r.boot(); r.tick = request(r, 150, 4); r.run(400);
        const Cycle* k = r.iack(); if (!k) { r.fail("not taken"); return; }
        u32 h = r.handler(0x40), ret = r.w(0x7FFE);
        long base = k->start - 20;                                  // the last instruction ended here
        const Cycle* last = r.find('r', ret + 2); eq(r, "after a whole instruction", last ? last->end : -1, base);
        expect_cycles(r, base, {{'w', 5, 0x7FFE, 6, -1}, {'r', 7, 0xFFFFF8, 10, 0x40}, {'w', 5, 0x7FFA, 18, 0x2000},
                                {'w', 5, 0x7FFC, 22, 0}, {'r', 5, 0x100, 26, -1}, {'r', 5, 0x102, 30, -1},
                                {'r', 6, h, 34, -1}, {'r', 6, h + 2, 40, -1}, {'r', 6, h + 4, 44, -1}});
        eq(r, "both strobes", k->uds && k->lds, 1);
    });
    test("autovector interrupt", [](Rig& r) {
        r.reply = [](const Cycle& c) { return Reply{c.fc == 7 ? VPA : DTACK, 0}; };
        std::set<long> lengths;
        for (int level = 1; level < 8; level++) {
            set_mask(r, 0); r.words(r.handler(24 + level), {0x40F8, 0x3000, 0x4E72, 0x2700});      // MOVE SR,$3000  STOP
            r.boot(level); r.tick = request(r, 150, level); r.run(460);
            const Cycle* k = r.iack(); if (!k) { r.fail("level %d not taken", level); return; }
            eq(r, "level on A3-A1", k->addr, 0xFFFFF0 | level << 1); eq(r, "vector", r.vectors(), {24 + level});
            eq(r, "SR in the handler", r.w(0x3000), 0x2000 | level << 8); eq(r, "stacked SR", r.w(0x7FFA), 0x2000);
            lengths.insert((k->end - k->start) / 2);
        }
        if (*lengths.begin() < 10 || *lengths.rbegin() > 19) r.fail("acknowledge cycle not tied to E");
    });
    test("spurious interrupt", [](Rig& r) {
        set_mask(r, 0); r.reply = [](const Cycle& c) { return Reply{c.fc == 7 ? BERR : DTACK, 0}; };
        r.boot(); r.tick = request(r, 150, 2); r.run(400);
        eq(r, "vector", r.vectors(), {24}); eq(r, "frame is three words", r.top->halt_out, 0);
        const Cycle* k = r.find('w', 0x7FFA); eq(r, "SR", k ? k->data : -1, 0x2000);
    });
    test("mask", [](Rig& r) {
        for (int m = 0; m < 8; m++) for (int level = 1; level < 8; level++) {
            set_mask(r, m); r.iack_vector = 0x40; r.boot(); r.tick = request(r, 150, level); r.run(300);
            if ((r.iack() != nullptr) != (level > m || level == 7)) r.fail("mask %d level %d: %s", m, level, r.iack() ? "taken" : "not taken");
        }
    });
    auto count = [](const Rig& r) { return std::count_if(r.log.begin(), r.log.end(), [](const Cycle& c) { return c.fc == 7; }); };
    test("level 7 is taken once per change", [&](Rig& r) {
        r.iack_vector = 0x40; r.words(r.handler(0x40), {0x4E73});                                  // RTE
        r.boot(); r.tick = request(r, 150, 7, false); r.run(2000); eq(r, "held", count(r), 1);
        r.tick = nullptr; r.top->ipl_n = 7 ^ 6; r.run(40); r.top->ipl_n = 0; r.run(400); eq(r, "6 to 7", count(r), 2);
        r.top->ipl_n = 7; r.run(400); eq(r, "gone", count(r), 2);
    });
    test("level 7 held while the mask drops", [&](Rig& r) {
        r.iack_vector = 0x40; r.words(0x1000, {0x4E71, 0x4E71, 0x4E71, 0x4E71, 0x4E71, 0x4E71, 0x4E71, 0x4E71, 0x4E71, 0x46FC, 0x2300});
        r.words(r.handler(0x40), {0x4E73});
        r.boot(); r.tick = request(r, 90, 7, false); r.run(1000); if (count(r) < 3) r.fail("taken %ld times", long(count(r)));
    });
    test("a level seen for one clock only does not count", [](Rig& r) {
        set_mask(r, 0); r.iack_vector = 0x40; r.boot();
        r.tick = [&r] { if (r.t == 150) r.top->ipl_n = 7 ^ 3; if (r.t == 152) r.top->ipl_n = 7; }; r.run(400);
        if (r.iack()) r.fail("taken");
    });
    test("higher level during the acknowledge is served next", [](Rig& r) {
        set_mask(r, 0); r.reply = [](const Cycle& c) { return Reply{c.fc == 7 ? VPA : DTACK, 0}; };
        r.boot(); r.tick = [&r] { if (r.t == 150) r.top->ipl_n = 7 ^ 2; if (r.top->fc == 7 && !r.top->as_n) r.top->ipl_n = r.top->addr == 0xFFFFF4 >> 1 ? 7 ^ 5 : 7; };
        r.run(600); eq(r, "vectors", r.vectors(), {26, 29});
        eq(r, "return address of the second", r.l(0x7FF6), r.handler(26)); eq(r, "SR", r.w(0x7FF4), 0x2200);
    });
}

// Clocks from the interrupt decision to the start of the last prefetch. Zero
// for most instructions. Source: emu198x, decisions/motorola-68000-interrupt-
// sample-point.md, measured with a microcode-level model and compared with
// photographs of an A500 running vAmigaTS.
static int lookback(u16 op, int regs) {
    int smode = op >> 3 & 7, dmode = op >> 6 & 7;
    bool src_reg_imm = smode < 2 || (op & 0x3F) == 0x3C;
    if ((op & 0xB1F8) == 0x8108) return 4;                                  // SBCD ABCD -(An)
    if ((op & 0xB138) == 0x9108 && (op >> 6 & 3) != 3) return 4;            // SUBX ADDX -(An)
    if ((op & 0xF1B8) == 0x0108) return 4;                                  // MOVEP from memory
    if ((op & 0xFFF8) == 0x4E58) return 4;                                  // UNLK
    if ((op & 0xFFF8) == 0x4E50) return 8;                                  // LINK
    if (op >> 12 >= 1 && op >> 12 <= 3) {                                   // MOVE
        bool lng = op >> 12 == 2;
        if (dmode == 3) return 4;
        if (lng && src_reg_imm && (dmode == 2 || dmode == 5 || dmode == 6)) return 4;
    }
    if ((op & 0xF138) == 0xB108 && (op >> 6 & 3) != 3) return (op & 0x80) ? 8 : 4;     // CMPM
    if ((op & 0xFFF8) == 0x4870 || op == 0x487B) return 2;                  // PEA indexed
    if ((op & 0xFFB8) == 0x4C98) return 4 + regs * (op & 0x40 ? 8 : 4);     // MOVEM (An)+ to registers
    return 0;
}

// Every instruction that runs straight through, in every mode and size.
static void sample_tests() {
    test("interrupt sampling point of every instruction form", [](Rig& r) {
        for (u32 a = 0x3000; a < 0x8000; a += 2) r.mem[a >> 1] = 0x0100;
        for (u32 a = 0x103000; a < 0x103200; a += 2) r.mem[a >> 1] = 0x0100;
        std::vector<u16> image = r.mem;
        int n = 0, bad = 0;
        for (u32 op = 0; op < 0x10000; op++) {
            const Form* f = find_form(op); if (!f) continue;
            // one register each: ir 11:9 = 2 where that names a register, ir 2:0 = 1
            int line = op >> 12, rx = op >> 9 & 7, ry = op & 7, mode = op >> 3 & 7;
            bool has_rx = (line >= 1 && line <= 3 && (op >> 6 & 7) != 7) || (line == 0 && (op & 0x100)) || (line == 4 && (op & 0x100)) ||
                          line == 5 || line >= 7;
            if (line == 14 && (op & 0xC0) == 0xC0) has_rx = false;
            if (has_rx && rx != 2) continue;
            bool has_ry = !(line == 4 && (op & 0xFFF0) == 0x4E70) && !(mode == 7 && *f->ea) && line != 6 && line != 7;
            if (has_ry && ry != 1) continue;
            if (line == 7 && (op & 0xFF) != 0x40) continue;
            static const char* skip[] = {"TRAP", "RESET", "STOP", "RTE", "RTS", "RTR", "JSR", "JMP", "DBcc", "Bcc/BRA/BSR", "MOVE to SR", "ANDI to SR"};
            if (std::any_of(std::begin(skip), std::end(skip), [&](const char* s) { return !std::strcmp(f->name, s); })) continue;
            // MOVEM $400,D0-D7/A0-A6; MOVE #$2000,SR; two NOPs; the instruction; NOPs
            auto load = [&] {
                std::copy(image.begin() + 0x3000 / 2, image.begin() + 0x8000 / 2, r.mem.begin() + 0x3000 / 2);
                std::copy(image.begin() + 0x103000 / 2, image.begin() + 0x103200 / 2, r.mem.begin() + 0x103000 / 2);
                for (int i = 0; i < 8; i++) r.lword(0x400 + 4 * i, i == 1 ? 8 : 2 * i);
                for (int i = 0; i < 7; i++) r.lword(0x420 + 4 * i, 0x3000 + 0x100 * i);
                r.words(0x1000, {0x4CF8, 0x7FFF, 0x0400, 0x46FC, 0x2000, 0x4E71, 0x4E71, int(op), 0x3010, 0x3010, 0x3010, 0x3010});
                for (u32 a = 0x100E + 2 * op_words(*f, op); a < 0x1040; a += 2) r.mem[a >> 1] = 0x4E71;
            };
            u32 next = 0x100E + 2 * op_words(*f, op);
            load(); r.iack_vector = 0x40; r.tick = nullptr; r.boot(); r.run(1000);
            const Cycle* last = nullptr;
            for (auto& c : r.log) if (c.kind == 'r' && c.fc == 6 && c.addr == next + 2 && !last) last = &c;
            if (!last || !r.vectors().empty()) { r.fail("%04x %s: did not run through", op, f->name); bad++; continue; }
            // The pins are sampled at a falling edge and count from the next one
            // on, so a request has to be there one clock before S0 ends.
            long in_time = last->start - 2 - 2 * lookback(op, 3);   // $3010 names three registers
            for (int late = 0; late < 2; late++) {
                load(); r.tick = request(r, 0, 0); r.boot();
                r.tick = request(r, in_time + late, 3); r.run(1000);
                size_t k = 0; while (k < r.log.size() && r.log[k].fc != 7) k++;
                if (k == 0 || k == r.log.size()) { r.fail("%04x %s: no interrupt", op, f->name); bad++; break; }
                u32 ret = r.log[k - 1].data;
                if (ret != next + (late ? 2 : 0)) {
                    if (bad++ < 40) r.fail("%04x %s: request %s, returns to %04x, next is %04x", op, f->name, late ? "too late" : "in time", ret, next);
                }
            }
            n++;
        }
        if (n < 1000) r.fail("only %d forms", n);
    });
}

// ==================================================================== STOP
static void stop_tests() {
    // US 4,325,121: STOP repeats itself in passes of four clocks. So it answers
    // a request on the same clock as a row of NOPs.
    test("STOP wakes like NOP", [](Rig& r) {
        r.iack_vector = 0x40;
        for (int off = 0; off < 24; off++) {
            long start[2]; u32 ret[2];
            for (int k = 0; k < 2; k++) {
                r.words(0x1000, {0x46FC, 0x2000, 0x4E71, k ? 0x4E72 : 0x4E71, k ? 0x2000 : 0x4E71});
                r.boot(); r.tick = request(r, 200 + off, 1); r.run(500);
                const Cycle* c = r.iack(); start[k] = c ? c->start : -1; ret[k] = r.l(0x7FFC);
            }
            eq(r, "acknowledge", start[1], start[0]); eq(r, "return address", ret[1], 0x100A);
        }
    });
    test("STOP uses the new mask from its second pass", [](Rig& r) {
        // the request is there before STOP but masked: MOVE #$2700,SR; STOP #$2000
        r.iack_vector = 0x40; r.words(0x1000, {0x46FC, 0x2700, 0x4E72, 0x2000});
        r.boot(); r.tick = request(r, 10, 3); r.run(400);
        const Cycle *p = r.find('r', 0x1006), *k = r.iack(); if (!p || !k) { r.fail("cycle missing"); return; }
        eq(r, "clocks from STOP to the acknowledge", (k->start - p->end) / 2, 8 + 10);
        eq(r, "stacked SR", r.w(0x7FFA), 0x2000); eq(r, "return address", r.l(0x7FFC), 0x1008);
    });
    test("STOP that clears S", [](Rig& r) {
        // vAmigaTS stop3: privilege violation in the second pass, new SR, next address
        r.words(0x1000, {0x4E72, 0x0005}); r.boot(); r.run(300);
        eq(r, "vector", r.vectors(), {8}); eq(r, "stacked SR", r.w(0x7FFA), 0x0005); eq(r, "return address", r.l(0x7FFC), 0x1004);
        const Cycle* w = r.find('w', 0x7FFE); eq(r, "clocks", w ? (w->start - 80) / 2 : -1, 8 + 4);
    });
    test("STOP with trace", [](Rig& r) {
        // T set before STOP: trace after the first pass. T set by STOP: nothing.
        r.words(0x1000, {0x46FC, 0xA700, 0x4E72, 0x2700}); r.boot(); r.run(300);
        eq(r, "vector", r.vectors(), {9}); eq(r, "return address", r.l(0x7FFC), 0x1008); eq(r, "SR", r.w(0x7FFA), 0x2700);
        r.words(0x1000, {0x4E72, 0xA700}); r.boot(); r.run(300); eq(r, "vectors", r.vectors(), {});
    });
}

// =================================================================== trace
static void trace_tests() {
    // Section 6.3.8
    test("trace follows each instruction, not the one that sets T", [](Rig& r) {
        r.words(0x1000, {0x46FC, 0xA700, 0x4E71, 0x7001, 0x4E71}); r.words(r.handler(9), {0x4E73});
        r.boot(); r.run(500);
        std::vector<int> pcs;
        for (auto& c : r.log) if (c.kind == 'w' && c.addr == 0x7FFE) pcs.push_back(c.data);
        pcs.resize(3); eq(r, "return addresses", pcs, {0x1006, 0x1008, 0x100A});
    });
    test("trace exception timing", [](Rig& r) {
        // 34 clocks like the other group 1 exceptions (Table 8-14)
        r.words(0x1000, {0x46FC, 0xA700, 0x4E71}); u32 h = r.handler(9); r.words(h, {0x4E71, 0x4E71});
        r.boot(); r.run(300); const Cycle* p = r.find('r', 0x1008); if (!p) { r.fail("no prefetch"); return; }
        expect_cycles(r, p->end, {{'w', 5, 0x7FFE, 4, 0x1006}, {'w', 5, 0x7FFA, 8, 0xA700}, {'w', 5, 0x7FFC, 12, 0}, {'r', 5, 0x24, 16, -1},
                                  {'r', 5, 0x26, 20, -1}, {'r', 6, h, 24, -1}, {'r', 6, h + 2, 30, -1}, {'r', 6, h + 4, 34, -1}});
    });
    test("TRAP first, then trace", [](Rig& r) {
        r.words(0x1000, {0x46FC, 0xA700, 0x4E42}); r.boot(); r.run(400);                           // TRAP #2
        eq(r, "vectors", r.vectors(), {34, 9}); eq(r, "trace returns to the TRAP handler", r.l(0x7FF6), r.handler(34));
        eq(r, "SR of the trace frame", r.w(0x7FF4), 0x2700); eq(r, "TRAP returns to", r.l(0x7FFC), 0x1006);
    });
    test("no trace after illegal and privileged opcodes", [](Rig& r) {
        r.words(0x1000, {0x46FC, 0xA700, 0x4AFC}); r.boot(); r.run(400); eq(r, "illegal", r.vectors(), {4}); eq(r, "return address", r.l(0x7FFC), 0x1004);
        r.words(0x1000, {0x46FC, 0x8000, 0x4E70}); r.boot(); r.run(400); eq(r, "privileged", r.vectors(), {8}); eq(r, "SR", r.w(0x7FFA), 0x8000);
        r.words(0x1000, {0x46FC, 0xA700, 0xA000}); r.boot(); r.run(400); eq(r, "line A", r.vectors(), {10});
        r.words(0x1000, {0x46FC, 0xA700, 0xF000}); r.boot(); r.run(400); eq(r, "line F", r.vectors(), {11});
    });
    test("trace before interrupt", [](Rig& r) {
        // the interrupt then comes before the trace handler's first instruction
        r.words(0x1000, {0x46FC, 0xA200, 0x4E71}); r.iack_vector = 0x40;
        r.boot(); r.tick = request(r, 108, 3); r.run(500);          // during the last prefetch of MOVE to SR
        eq(r, "vectors", r.vectors(), {9, 64}); eq(r, "interrupt returns to the trace handler", r.l(0x7FF6), r.handler(9));
        eq(r, "trace returns to", r.l(0x7FFC), 0x1006); eq(r, "SR of the interrupt frame", r.w(0x7FF4), 0x2200);
    });
}

// ================================================================ bus error
static void error_tests() {
    // Section 5.1.1 NOTE: without DTACK the cycle ends one clock later, in S9.
    test("bus error on a read", [](Rig& r) {
        for (Ack ack : {BERR, BERR_DTACK}) {
            r.words(0x1000, {0x3038, 0x5000}); r.reply = answer(0x5000, ack); r.boot(); r.run(300);
            const Cycle* c = r.find('r', 0x5000); if (!c) { r.fail("no read"); return; }
            eq(r, "clocks", (c->end - c->start) / 2, ack == BERR ? 5 : 4);
            eq(r, "vector", r.vectors(), {2});
            eq(r, "status word", r.w(0x7FF2) & 31, 0x15); eq(r, "address", r.l(0x7FF4), 0x5000);
            eq(r, "opcode", r.w(0x7FF8), 0x3038); eq(r, "SR", r.w(0x7FFA) & 0xFF00, 0x2700);
            u32 pc = r.l(0x7FFC); if (pc < 0x1002 || pc > 0x100A) r.fail("PC %x", pc);              // two to ten bytes ahead
        }
    });
    test("bus error on a write", [](Rig& r) {
        r.words(0x1000, {0x46FC, 0x0000, 0x31C0, 0x5000}); r.reply = answer(0x5000, BERR); r.boot(); r.run(400);
        eq(r, "vector", r.vectors(), {2}); eq(r, "status word, user data write", r.w(0x7FF2) & 31, 0x01); eq(r, "SR", r.w(0x7FFA) & 0xFF00, 0);
    });
    test("bus error on a prefetch", [](Rig& r) {
        r.reply = answer(0x1008, BERR); r.boot(); r.run(300);
        eq(r, "vector", r.vectors(), {2}); eq(r, "status word", r.w(0x7FF2) & 31, 0x16); eq(r, "address", r.l(0x7FF4), 0x1008);
    });
    test("bus error while an interrupt is stacked", [](Rig& r) {
        // not a double fault; I/N is set
        set_mask(r, 0); r.iack_vector = 0x40; bool once = true;
        r.reply = [&once](const Cycle& c) { if (c.addr == 0x7FFA && once) { once = false; return Reply{BERR, 0}; } return Reply{}; };
        r.boot(); r.tick = request(r, 150, 4); r.run(500);
        eq(r, "vector", r.vectors(), {2}); eq(r, "halted", r.top->halt_out, 0);
        const Cycle* c = nullptr; for (auto& x : r.log) if (x.kind == 'r' && x.addr == 8 && x.fc == 5) c = &x;
        if (c) { size_t i = c - &r.log[0]; u16 ssw = r.log[i - 2].data; eq(r, "status word", ssw & 31, 0x0D); }
    });
    test("late bus error is not seen", [](Rig& r) {                                                // Table 5-1 case 4
        r.words(0x1000, {0x3038, 0x5000}); r.reply = answer(0x5000, BERR_LATE); r.boot(); r.run(300); eq(r, "vectors", r.vectors(), {});
    });
    // Section 5.4.4
    test("double bus fault", [](Rig& r) {
        r.words(0x1000, {0x3038, 0x5000}); r.reply = [](const Cycle& c) { return Reply{c.addr == 0x5000 || c.addr == 0x7FFA ? BERR : DTACK, 0}; };
        r.boot(); r.run(300); eq(r, "HALT", r.top->halt_out, 1);
        size_t n = r.log.size(); r.top->ipl_n = 0; r.run(500); eq(r, "cycles after the halt", r.log.size() - n, 0);
        r.reply = nullptr; r.boot(); eq(r, "HALT after reset", r.top->halt_out, 0); r.run(100); eq(r, "runs again", r.find('r', 0x1002) != nullptr, 1);
        r.reply = answer(2, BERR); r.boot(); r.run(100); eq(r, "bus error in the reset vector", r.top->halt_out, 1);
    });
    test("odd stack pointer: address error, then double fault", [](Rig& r) {
        r.lword(0, 0x8001); r.words(0x1000, {0x4AFC}); r.boot(); r.run(300); eq(r, "HALT", r.top->halt_out, 1); eq(r, "vectors", r.vectors(), {});
    });
    // Section 5.4.2
    test("retry", [](Rig& r) {
        for (int wr = 0; wr < 2; wr++) {
            r.words(0x1000, {0x31F8, 0x5000, 0x5002}); r.mem[0x5000 >> 1] = 0x4321; r.mem[0x5002 >> 1] = 0;
            int tries = 0; u32 at = wr ? 0x5002 : 0x5000;
            r.reply = [&](const Cycle& c) { return Reply{c.addr == at && tries++ < 3 ? RETRY : DTACK, 0}; };
            r.boot(); r.run(400); std::vector<const Cycle*> v; for (auto& c : r.log) if (c.addr == at && c.kind == (wr ? 'w' : 'r')) v.push_back(&c);
            eq(r, "runs", v.size(), 4); eq(r, "vectors", r.vectors(), {}); eq(r, "data", r.w(0x5002), 0x4321);
            for (auto* c : v) if (c->fc != 5 || c->uds != v[0]->uds || c->data != v[0]->data) r.fail("the cycle changed");
            if (v.size() > 1) eq(r, "length", (v[0]->end - v[0]->start) / 2, 5);
        }
    });
    test("read-modify-write is not retried", [](Rig& r) {
        for (int part = 0; part < 2; part++) {
            r.words(0x1000, {0x4AF8, 0x5000}); r.mem[0x5000 >> 1] = 0;
            r.reply = [part](const Cycle& c) { return Reply{c.addr == 0x5000 && (c.kind == 'w') == bool(part) ? RETRY : DTACK, 0}; };
            r.boot(); r.run(400); eq(r, "vectors", r.vectors(), {2}); eq(r, "read/write bit", r.w(0x7FF2) >> 4 & 1, !part);
        }
    });
}

// =============================================================== HALT, DMA
static void halt_tests() {
    // Section 5.4.3: the cycle in progress ends, then nothing starts.
    test("HALT", [](Rig& r) {
        for (int off = 0; off < 8; off++) {
            r.boot(); r.run(81 + off); r.top->halt_in_n = 0; long at = r.t; r.run(200);
            long last = r.log.back().end; size_t n = r.log.size();
            // seen up to the end of S4 it stops the next cycle
            long s0 = 80, want = 0; while (s0 + 4 < at) s0 += 8; want = s0 + 8;
            eq(r, "last cycle ends", last, want); eq(r, "AS", r.top->as_n, 1);
            r.top->halt_in_n = 1; r.run(60); if (r.log.size() == n) r.fail("does not go on"); else eq(r, "goes on with", r.log[n].addr, r.log[n - 1].addr + 2);
        }
    });
    test("single step", [](Rig& r) {
        r.boot(); r.run(90); r.top->halt_in_n = 0; r.run(40);
        for (int i = 0; i < 5; i++) {
            size_t n = r.log.size(); r.top->halt_in_n = 1; r.run_until([&] { return !r.top->as_n; }, 40); r.top->halt_in_n = 0; r.run(40);
            eq(r, "one cycle", r.log.size() - n, 1);
        }
    });
}

static void arbitration_tests() {
    // Table 10.12: #35 BR to BG 1.5 to 3.5 clocks, #37 BGACK to BG high 1.5 to
    // 3.5, #57 BGACK high to AS and R/W driven at least 1.5. Section 5.3: the
    // CPU ends the cycle in progress, BG waits for AS if one has just started.
    for (int busy = 0; busy < 2; busy++)
        test(busy ? "arbitration, bus busy" : "arbitration during internal clocks", [busy](Rig& r) {
            if (busy) for (u32 a = 0x1000; a < 0x1100; a += 4) r.words(a, {0x3038, 0x5000});       // MOVE $5000,D0
            else r.words(0x1000, {0x70FF, 0x72FF, 0xC0C1});                                         // MULU #$FFFF pattern
            for (int off = 0; off < 24; off++) {
                r.boot(); r.run((busy ? 100 : 110) + off);
                r.top->br_n = 0; long br = r.t;
                if (!r.run_until([&] { return !r.top->bg_n; }, 20)) { r.fail("no BG"); return; }
                long lat = r.t - br; if (lat < 3 || lat > 7) r.fail("BR to BG %g clocks", lat / 2.0);
                // no change at the end of S1: BG never falls together with AS
                if (!r.wave[r.t].as_n && r.wave[r.t - 1].as_n) r.fail("BG in S2, t=%ld", r.t);
                // the bus is ours once AS is high
                r.run_until([&] { return r.top->as_n && !r.top->bus_oe; }, 60); r.top->bgack_n = 0; long ack = r.t;
                size_t n = r.log.size(); r.run(3); r.top->br_n = 1;                                 // #37A allows 1.5 clocks
                r.run_until([&] { return r.top->bg_n; }, 20); lat = r.t - ack; if (lat < 3 || lat > 7) r.fail("BGACK to BG high %g clocks", lat / 2.0);
                for (int i = 0; i < 60; i++) { r.half(); if (r.top->bus_oe) r.fail("CPU drives the bus"); if (!r.top->bg_n) r.fail("second grant"); }
                eq(r, "cycles while the bus is away", r.log.size() - n, 0);
                r.top->bgack_n = 1; long free = r.t; r.run_until([&] { return r.top->bus_oe; }, 20);
                lat = r.t - free; if (lat < 3 || lat > 5) r.fail("BGACK high to bus driven %g clocks", lat / 2.0);
                r.run(200); if (r.log.size() == n) r.fail("CPU does not go on");
            }
        });
    test("two-wire arbitration", [](Rig& r) {
        r.boot(); r.run(100); r.top->br_n = 0; r.run(60); eq(r, "BG", r.top->bg_n, 0); eq(r, "bus released", r.top->bus_oe, 0); size_t n = r.log.size();
        r.run(40); eq(r, "cycles", r.log.size() - n, 0); r.top->br_n = 1; long at = r.t; r.run_until([&] { return r.top->bus_oe; }, 20);
        if (r.t - at < 3 || r.t - at > 5) r.fail("BR high to bus driven %g clocks", (r.t - at) / 2.0); r.run(60); if (r.log.size() == n) r.fail("CPU does not go on");
    });
    test("BG again for a second master", [](Rig& r) {
        r.boot(); r.run(100); r.top->br_n = 0; r.run(20); r.top->bgack_n = 0; r.run(60);          // BR stays low
        eq(r, "BG", r.top->bg_n, 0); r.top->bgack_n = 1; r.run(20); eq(r, "BG", r.top->bg_n, 0); eq(r, "bus released", r.top->bus_oe, 0);
    });
    test("TAS keeps the bus", [](Rig& r) {
        for (int off = 0; off < 20; off++) {
            r.words(0x1000, {0x4AF8, 0x5000}); r.mem[0x5000 >> 1] = 0; r.boot(); const Cycle* c;
            r.run_until([&] { return !r.top->as_n && r.top->fc == 5; }, 200); r.run(off); r.top->br_n = 0; r.run(60);
            c = r.find('w', 0x5000); if (!c) { r.fail("no write"); return; }
            const Cycle* rd = r.find('r', 0x5000); eq(r, "clocks", (c->end - rd->start) / 2, 10);
        }
    });
    test("arbitration while halted", [](Rig& r) {
        r.boot(); r.run(100); r.top->halt_in_n = 0; r.run(40); r.top->br_n = 0; r.run(20); eq(r, "BG", r.top->bg_n, 0); eq(r, "bus released", r.top->bus_oe, 0);
    });
}

// =============================================================== opcode map
// Runs all 65,536 opcodes in supervisor mode and all legal ones in user mode
// and looks at the vector of the exception that comes instead of the opcode.
static int opcode_map(int part, int parts) {
    Rig r; r.standard_memory(); r.keep_undo = true;
    long bad = 0, n = 0;
    for (int user = 0; user < 2; user++) for (u32 op = part; op < 0x10000; op += parts) {
        const Form* f = find_form(op);
        if (user && !f) continue;
        int want = !f ? (op >> 12 == 10 ? 10 : op >> 12 == 15 ? 11 : 4) : user && f->priv ? 8 : 0;
        u32 at = user ? 0x1004 : 0x1000;
        long start = user ? 80 + 2 * 16 : 80;                       // MOVE #,SR takes 16 clocks
        r.hold_reset();
        r.words(0x1000, {0x46FC, 0x0000}); r.words(at, {int(op), 0x3010, 0x3010, 0x3010, 0x3010});
        r.release_reset(); r.run(start + 2 * 21);
        // 34 clock exception: PC low at 4, SR, PC high, the vector at 16
        int got = 0;
        for (auto& c : r.log) if (c.start == start + 2 * 16 && c.fc == 5 && c.kind == 'r' && (c.addr == 0x10 || c.addr == 0x20 || c.addr == 0x28 || c.addr == 0x2C)) got = c.addr / 4;
        if (r.w(0x7FFE) != at || r.w(0x7FFA) != (user ? 0x0000 : 0x2700)) got = 0;                  // a frame that names the opcode itself
        if (got != want && bad++ < 20)
            std::printf("  FAIL opcode %04x (%s)%s: vector %d, want %d\n", op, f ? f->name : "illegal", user ? " in user mode" : "", got, want);
        n++;
    }
    std::printf("opcode map part %d/%d: %ld runs, %ld wrong\n%s", part, parts, n, bad, r.errors.c_str());
    return bad || !r.errors.empty();
}

int main(int argc, char** argv) {
    for (int i = 1; i + 1 < argc; i += 2) {
        if (!std::strcmp(argv[i], "-g")) gap = std::atoi(argv[i + 1]);
        if (!std::strcmp(argv[i], "-o")) { int a = 0, b = 1; std::sscanf(argv[i + 1], "%d/%d", &a, &b); return opcode_map(a, b); }
    }
    reset_tests(); bus_tests(); vpa_tests(); interrupt_tests(); sample_tests(); stop_tests(); trace_tests();
    error_tests(); halt_tests(); arbitration_tests();
#ifdef STEP_RAM
    const char *model = " with STEP_RAM";
#else
    const char *model = MIN_GAP ? " with ADDR_REG" : "";
#endif
    std::printf("pins%s, enable gap %d: %d tests pass, %d fail\n", model, gap < 0 ? gap : gap + MIN_GAP, passed, failed);
    return failed != 0;
}

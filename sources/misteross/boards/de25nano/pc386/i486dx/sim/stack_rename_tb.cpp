// SPDX-License-Identifier: MIT
// Single-uop ESC sequences at the CPU's D and WB interface. The driver can
// present a new ESC every clock and retires accepted uops in program order.
// The Python runner compares all snapshots and store returns with the current
// 486DX. Report actual issue clocks and queue occupancy separately from state.
#include "Vfes_i386_x87.h"
#if QUEUE_DEPTH
#include "Vfes_i386_x87___024root.h"
#endif
#include "verilated.h"

#include <algorithm>
#include <array>
#include <cstdint>
#include <cstdio>
#include <deque>
#include <random>
#include <stdexcept>
#include <string>

namespace {
struct Instruction {
    unsigned op;
    unsigned format = 0;
    uint32_t data = 0;
    bool store = false;
    bool wait = false;
};
constexpr Instruction fwait{0, 0, 0, false, true};
constexpr Instruction fst_m32{0x115, 1, 0, true}; // FST m32real
constexpr Instruction fstp{0x11d, 1, 0, true}; // FSTP m32real
constexpr Instruction fistp_m32{0x31d, 5, 0, true}; // FISTP m32int
constexpr Instruction fnstsw{0x73d, 4, 0, true}; // FNSTSW m16
constexpr Instruction div_st1{0x0f1};
Instruction fld(uint32_t bits) { return {0x105, 1, bits}; } // FLD m32real
Instruction fild_m32(uint32_t bits) { return {0x305, 5, bits}; } // FILD m32int
Instruction fcom_m32(uint32_t bits) { return {0x015, 1, bits}; } // FCOM m32real
Instruction fcomp_m32(uint32_t bits) { return {0x01d, 1, bits}; } // FCOMP m32real
Instruction fxch(unsigned i) { return {0x1c8u + i}; }
Instruction pop_arithmetic(bool multiply, unsigned i) { return {(multiply ? 0x6c8u : 0x6c0u) + i}; }

struct Retirement {
    unsigned cycle;
    uint32_t data;
};

class Bus {
public:
    Vfes_i386_x87 top;
    unsigned cycle = 0, peak = 0, swap_during_arithmetic = 0, push_during_arithmetic = 0;
    const std::string name;

    explicit Bus(std::string scenario) : name(std::move(scenario)) {
        top.present = 1;
        top.reset = 1;
        top.clk = top.f0 = top.f1 = top.iss = top.iss_fire = top.iss_wait = 0;
        top.iss_first = top.iss_last = top.iss_op = top.iss_fmt = top.iss_part = 0;
        top.flush = top.wb = top.wb_last = top.wb_val = top.wb_part = 0;
        top.wb_opcode_set = top.wb_opcode = 0;
        tick();
        tick();
        top.reset = 0;
        tick();
    }

    // The five back-end stages are AG, M1, M2, EX and WB.
    static constexpr unsigned wb_delay = 5;

    bool tick(const Instruction *next = nullptr, bool allow = true) {
        const bool retiring = !pending.empty() && pending.front().cycle == cycle;
        top.wb = top.wb_last = retiring;
        top.wb_val = retiring ? pending.front().data : 0;
        top.iss = top.iss_first = top.iss_last = next != nullptr;
        top.iss_wait = next && next->wait;
        top.iss_op = next ? next->op : 0;
        top.iss_fmt = next ? next->format : 0;
        top.iss_fire = 0;
        top.eval();
        const bool fire = next && allow && !top.hold && !top.flush;
        top.iss_fire = fire;
        top.eval();
#if QUEUE_DEPTH
        swap_during_arithmetic += top.rootp->fes_i486dx_x87__DOT__q_rename_while_arith;
        push_during_arithmetic += top.rootp->fes_i486dx_x87__DOT__q_push_while_arith;
#endif
        if (fire && next->store)
            std::printf("STORE %s %03x %08x %u\n", name.c_str(), next->op, top.sval, top.nx);
        top.clk = 1;
        top.eval();
        top.clk = 0;
        top.eval();
#if QUEUE_DEPTH
        const unsigned count = top.rootp->fes_i486dx_x87__DOT__q_count;
        if (count > QUEUE_DEPTH) throw std::runtime_error("queue occupancy out of range");
        peak = std::max(peak, count);
#endif
        if (retiring) pending.pop_front();
        if (fire && !next->wait) pending.push_back({cycle + wb_delay, next->data});
        ++cycle;
        return fire;
    }

    void issue(const Instruction &next) {
        for (unsigned n = 0; n < 4096; ++n) if (tick(&next)) return;
        throw std::runtime_error(name + " timed out issuing opcode " + std::to_string(next.op));
    }

    void drain() {
        for (unsigned n = 0; n < 4096; ++n) {
            tick();
            if (pending.empty() && !top.busy_o) return;
        }
        throw std::runtime_error(name + " did not drain");
    }

    void setup() {
        // Push 16, 8, 4, 2 and 32, so ST0 / ST1 takes its actual long divide
        // path and the following swaps can select distinct independent inputs.
        for (uint32_t bits : {0x41800000u, 0x41000000u, 0x40800000u, 0x40000000u, 0x42000000u}) {
            issue(fld(bits));
            drain();
        }
        peak = 0;
    }

    // A fault or redirect at WB drops all younger uops. The directed
    // concurrent-input case checks flush priority over an arriving WB.
    void squash(const Instruction &wrong_path, bool retire_head = false) {
        if (!retire_head) pending.clear();
        top.flush = 1;
        tick(&wrong_path, false);
        pending.clear();
        top.flush = 0;
    }

    void snapshot() {
        drain();
        std::printf("STATE %s %04x %04x %04x %03x %u %u", name.c_str(),
                    top.cw_o, top.sw_o, top.tw_o, top.opcode_o, top.error, top.latched);
        for (unsigned i = 0; i < 8; ++i) {
            if (((top.tw_o >> (2 * i)) & 3u) == 3u) {
                std::printf(" -");
                continue;
            }
            std::printf(" ");
            for (int byte = 9; byte >= 0; --byte) {
                const unsigned offset = 80 * i + 8 * byte;
                std::printf("%02x", unsigned((top.regs_o[offset / 32] >> (offset % 32)) & 255u));
            }
        }
        std::printf("\n");
    }
private:
    std::deque<Retirement> pending;
};

void burst() {
    Bus b("burst");
    b.setup();
    const unsigned start = b.cycle;
    b.issue(div_st1);
    const unsigned divide_accepted = b.cycle - 1;
    b.issue(fxch(2));
    const unsigned exchange_accepted = b.cycle - 1;
    b.issue({0x0cb}); // FMUL ST0,ST3, now independent of the divide
    b.issue(fxch(3));
    b.issue(fld(0x3fc00000u)); // FLD 1.5 with two results in flight
    b.issue({0x0d, 1, 0x3f000000u}); // FMUL m32real by 0.5
    b.issue(fxch(3));
    b.issue({0x0c2}); // FADD ST0,ST2: consumes the earlier division
    b.issue(fwait);
    b.issue(fnstsw);
    b.issue(fstp);
    b.snapshot();
    std::printf("BURST depth=%u peak=%u first_exchange=%u cycles=%u\n",
                unsigned(QUEUE_DEPTH), b.peak, exchange_accepted - divide_accepted, b.cycle - start);
#if QUEUE_DEPTH
    if (b.peak != QUEUE_DEPTH) throw std::runtime_error("burst did not fill the selected queue");
#endif
}

void bypass() {
    // Each candidate must actually execute a renamed exchange and an FLD
    // with older arithmetic in flight. Merely accepting both into a FIFO
    // would yield the same architectural snapshots.
    Bus b("bypass");
    b.setup();
    b.issue(div_st1);
    b.issue(fxch(2));
    b.issue(fld(0x41200000u));
    b.issue(fxch(3));
    b.issue({0x0c1});
    b.issue(fstp);
    b.snapshot();
    std::printf("BYPASS swaps=%u pushes=%u\n", b.swap_during_arithmetic, b.push_during_arithmetic);
#if QUEUE_DEPTH
    if (!b.swap_during_arithmetic || !b.push_during_arithmetic)
        throw std::runtime_error("the exchange and load did not execute during the older arithmetic");
#endif
}

void popping_arithmetic() {
    for (bool multiply : {false, true}) {
        for (unsigned i = 0; i < 8; ++i) {
            Bus b("pop-" + std::to_string(multiply) + "-" + std::to_string(i));
            for (unsigned k = 0; k < 8; ++k) {
                b.issue(fld(0x3f800123u + k * 0x0140213u));
                b.drain();
            }
            b.issue(pop_arithmetic(multiply, i));
            b.issue(fxch(1));
            b.issue(fld(0x41200000u)); // immediately reuses the popped slot
            b.issue(fxch(3));
            b.issue({0x0c2}); // consumes both the new map and the tagged result
            b.issue(fstp);
            b.snapshot();
            std::printf("POP-BYPASS mul=%u i=%u swaps=%u pushes=%u\n",
                        unsigned(multiply), i, b.swap_during_arithmetic, b.push_during_arithmetic);
        }
        // Empty ST(i) must take the original stack-fault behavior. Its
        // masked result can occupy an empty destination; the TOP pop still
        // happens exactly once. An unmasked fault preserves both slots.
        for (bool masked : {false, true}) {
            Bus b("pop-underflow-" + std::to_string(multiply) + "-" + std::to_string(masked));
            b.issue(fld(0x40000000u));
            b.drain();
            if (!masked) { b.issue({0x12d, 4, 0x037eu}); b.drain(); }
            b.issue(pop_arithmetic(multiply, 2));
            b.snapshot();
            if (!masked && !(b.top.error && b.top.latched))
                throw std::runtime_error("unmasked pop failed to latch stack underflow");
        }
        Bus reset("pop-f1-" + std::to_string(multiply));
        reset.setup();
        reset.issue(pop_arithmetic(multiply, 3));
        for (unsigned k = 0; k < Bus::wb_delay + 4; ++k) reset.tick();
        reset.top.f1 = 1; reset.tick(); reset.top.f1 = 0;
        for (unsigned k = 0; k < 32; ++k) reset.tick();
        reset.issue(fld(0x41200000u));
        reset.snapshot();

        Bus fault("pop-no-top-" + std::to_string(multiply));
        fault.issue(pop_arithmetic(multiply, 0));
        fault.snapshot();
        Bus flush("pop-squash-" + std::to_string(multiply));
        flush.setup();
        flush.issue(pop_arithmetic(multiply, 1));
        for (unsigned k = 1; k < Bus::wb_delay; ++k) {
            const auto wrong = fxch(2);
            flush.tick(&wrong);
        }
        flush.squash(fxch(2), true);
        flush.snapshot();
        // A committed pop survives a younger flush. Sweep the capture,
        // bypass and apply cycles with a pending speculative exchange.
        for (unsigned delay = 0; delay < 16; ++delay) {
            Bus b("pop-retired-flush-" + std::to_string(multiply) + "-" + std::to_string(delay));
            b.setup();
            b.issue(pop_arithmetic(multiply, 3));
            for (unsigned k = 0; k < Bus::wb_delay + delay; ++k) b.tick();
            const auto younger = fxch(2);
            b.tick(&younger);
            b.squash(younger);
            b.issue(fld(0x41900000u));
            b.snapshot();
        }
    }
}

void squashes() {
    for (unsigned offset = 0; offset < 12; ++offset) {
        Bus b("flush-" + std::to_string(offset));
        b.setup();
        b.issue(div_st1);
        for (unsigned n = 0; n < Bus::wb_delay; ++n) b.tick();
        for (unsigned n = 0; n < offset; ++n) b.tick();
        // The divide already retired. Attempt younger renamed operations;
        // even the oldest of these remains inside the integer pipeline.
        for (const Instruction next : {fxch(2), fld(0x3f123456u), fxch(1)}) {
            if (!b.tick(&next)) break;
        }
        b.squash(fxch(3));
        b.issue(fld(0x3f800000u));
        b.issue(fstp);
        b.snapshot();
    }
    Bus flush("wb-flush");
    flush.setup();
    flush.issue(div_st1);
    for (unsigned i = 1; i < Bus::wb_delay; ++i) {
        const auto next = fxch(i);
        flush.tick(&next);
    }
    flush.squash(fxch(1), true);
    flush.snapshot();

    Bus reset("f1-pending");
    reset.setup();
    reset.issue(div_st1);
    for (unsigned i = 0; i < Bus::wb_delay; ++i) reset.tick();
    for (const auto next : {fxch(1), fld(0x41200000u), fxch(3)})
        if (!reset.tick(&next)) break;
    for (unsigned i = 0; i < Bus::wb_delay + 6; ++i) reset.tick();
    if (!reset.top.busy_o) throw std::runtime_error("reset did not interrupt a live divide");
    reset.top.f1 = 1;
    reset.tick();
    reset.top.f1 = 0;
    reset.issue(fld(0x3f800000u)); // A stale tagged response must not write back.
    for (unsigned i = 0; i < 100; ++i) reset.tick();
    reset.snapshot();
}

void exceptions() {
    Bus fault("unmasked-div0");
    fault.issue(fld(0)); fault.drain();
    fault.issue(fld(0x3f800000u)); fault.drain();
    fault.issue({0x12d, 4, 0x037bu}); fault.drain(); // unmask ZE
    fault.issue(div_st1);
    for (unsigned n = 0; n < Bus::wb_delay; ++n) fault.tick();
    const auto swap = fxch(1);
    for (unsigned n = 0; n < 100; ++n) {
        if (fault.tick(&swap)) throw std::runtime_error("younger FXCH passed unmasked division fault");
    }
    fault.squash(swap);
    fault.snapshot();
    if (!fault.top.error || !fault.top.latched) throw std::runtime_error("divide fault did not reach IRQ13");
    fault.top.f0 = 1; fault.tick(); fault.top.f0 = 0;
    fault.issue({0x3e2}); // FNCLEX
    fault.issue(swap);
    fault.snapshot();

    Bus empty("empty-stack");
    empty.issue(fld(0x40000000u));
    empty.issue(fxch(3)); // masked invalid operation, real-indefinite result
    empty.issue(fnstsw);
    empty.snapshot();
    Bus overflow("overflow-stack");
    for (unsigned i = 0; i < 9; ++i) overflow.issue(fld(0x3f800000u + i));
    overflow.snapshot();
}

void mixed(unsigned seed, bool pops) {
    Bus b(std::string(pops ? "mixed-pop-" : "mixed-") + std::to_string(seed));
    b.setup();
    std::mt19937 random(seed);
    unsigned used = 5;
    constexpr std::array<uint32_t, 8> values = {0x7f800000, 0x7f800001, 1, 0x80000000,
                                                 0x3f800000, 0x41480000, 0x3f7fffdf, 0};
    for (unsigned n = 0; n < 64; ++n) {
        const unsigned i = random() % used;
        const uint32_t value = values[random() % values.size()];
        switch (random() % (pops ? 12 : 10)) {
            case 0: case 1: b.issue(fxch(i)); break;
            case 2: if (used < 8) { b.issue(fld(value)); ++used; } break;
            case 3: if (used > 1) { b.issue(fstp); --used; } break;
            case 4: b.issue({0x0c0u + i}); break; // FADD
            case 5: b.issue({0x0c8u + i}); break; // FMUL
            case 6: b.issue({0x0f0u + i}); break; // FDIV
            case 7: b.issue({0x00d, 1, value}); break; // FMUL m32
            case 8: b.issue({0x1e0}); break; // FCHS, serialized consumer
            case 9: b.issue(fnstsw); break;
            case 10: if (used > 1) { b.issue(pop_arithmetic(false, i)); --used; } break;
            case 11: if (used > 1) { b.issue(pop_arithmetic(true, i)); --used; } break;
        }
    }
    b.snapshot();
}
void overlap_directed() {
    // II=1 back-to-back independent FMUL/FADD with FXCH renaming.
    {
        Bus b("ovl-ii1-indep");
        b.setup();
        b.issue({0x00d, 1, 0x3fc00000u}); // FMUL m32 (narrow-24: 1.5)
        b.issue(fxch(1));
        b.issue({0x005, 1, 0x40200000u}); // FADD m32 (2.5)
        b.issue(fxch(2));
        b.issue({0x00d, 1, 0x3f000000u}); // FMUL m32 (0.5)
        b.issue(fxch(3));
        b.issue({0x025, 1, 0x3f800000u}); // FSUB m32 (1.0)
        b.issue(fxch(4));
        b.issue({0x02d, 1, 0x40800000u}); // FSUBR m32 (4.0)
        b.snapshot();
    }
    // RAW chain hitting p4 -> wb_reg -> p1 forwarding and stalled p1..p3 hazards.
    {
        Bus b("ovl-raw-chain");
        b.setup();
        b.issue({0x00d, 1, 0x3fc00000u}); // ST0 *= 1.5
        b.issue({0x005, 1, 0x3f800000u}); // ST0 += 1.0 (depends on prior FMUL)
        b.issue({0x00d, 1, 0x40000000u}); // ST0 *= 2.0
        b.issue({0x0c0});                 // FADD ST0, ST0 (both operands depend)
        b.issue({0x00d, 1, 0x3e800000u}); // ST0 *= 0.25
        b.snapshot();
    }
    // Narrow-24 vs wide-64 FMUL (via repeated FDIV to create non-zero low 40 bits).
    {
        Bus b("ovl-wide64-fmul");
        b.issue(fld(0x40400000u)); // 3.0
        b.issue(fld(0x3f800000u)); // 1.0
        b.issue(div_st1);          // ST0 = 1/3 (non-zero low 40 bits)
        b.drain();
        b.issue({0x0c8});          // FMUL ST0, ST0 (wide-64)
        b.issue({0x00d, 1, 0x3fc00000u}); // FMUL m32 (mixed wide-64 * narrow-24 -> wide-64)
        b.issue(fxch(1));
        b.issue({0x00d, 1, 0x40a00000u}); // FMUL m32 (narrow-24 * narrow-24)
        b.issue({0x0c9});          // FMUL ST0, ST1 (wide-64 back-to-back)
        b.snapshot();
    }
    // Masked underflow (tininess-after-rounding rnd_stall) and masked overflow.
    {
        Bus b("ovl-underflow-overflow");
        // Build tiny normal near 2^-16382: 2^-120 * 2^-120... use repeated squaring of 2^-126.
        b.issue(fld(0x00800000u)); // min normal f32 (2^-126)
        b.drain();
        for (int k = 0; k < 7; ++k) b.issue({0x0c8}); // 2^-126 -> 2^-252 -> ... -> 2^-16128
        b.issue({0x00d, 1, 0x00800000u}); // 2^-16254
        b.issue({0x00d, 1, 0x00800000u}); // 2^-16380
        b.issue({0x00d, 1, 0x3d800000u}); // * 2^-4 = 2^-16384 (tiny denormal!)
        b.issue({0x005, 1, 0x3f800000u}); // consume right after underflow
        // Overflow: square max normal f32 repeatedly.
        b.issue(fld(0x7f7fffffu));
        b.issue({0x0c8}); // ~2^256
        for (int k = 0; k < 6; ++k) b.issue({0x0c8}); // hits masked overflow (+Inf, OE, PE, C1)
        b.snapshot();
    }
    // DC/DE FSUB/FSUBR polarity check (ST(i),ST(0) vs ST(0),ST(i)).
    {
        Bus b("ovl-dc-de-sub");
        b.setup();
        b.issue({0x4e1}); // DC E1: FSUBR ST(1), ST(0) = ST(0) - ST(1)
        b.issue({0x4e9}); // DC E9: FSUB  ST(1), ST(0) = ST(1) - ST(0)
        b.issue({0x6e2}); // DE E2: FSUBRP ST(2), ST(0) = ST(0) - ST(2), pop
        b.issue({0x6ea}); // DE EA: FSUBP  ST(2), ST(0) = ST(2) - ST(0), pop
        b.issue({0x6e0}); // DE E0: FSUBRP ST(0), ST(0), pop
        b.issue({0x6e8}); // DE E8: FSUBP  ST(0), ST(0), pop
        b.snapshot();
    }
    // FCHS/FABS/FLD ST(i)/FST(P) ST(i) overlap + empty-stack fallback.
    {
        Bus b("ovl-unary-ops");
        b.setup();
        b.issue({0x1e0}); // FCHS
        b.issue({0x1e1}); // FABS
        b.issue({0x1c2}); // FLD ST(2)
        b.issue({0x5d1}); // FST ST(1)
        b.issue({0x5d9}); // FSTP ST(1)
        b.issue({0x5d8}); // FSTP ST(0)
        b.issue({0x00d, 1, 0x40000000u}); // FMUL ST0, 2.0
        b.issue({0x1e0}); // FCHS consuming in-flight FMUL
        b.snapshot();
        // Empty-stack fallbacks through q_start decode.
        Bus e("ovl-unary-empty");
        e.issue({0x1e0}); // FCHS empty
        e.issue({0x1e1}); // FABS empty
        e.issue({0x1c1}); // FLD ST(1) empty
        e.issue({0x5d1}); // FST ST(1) empty
        e.issue({0x5d8}); // FSTP ST(0) empty
        e.snapshot();
    }
    // Codex P1 regression: tiny underflow reaching p4 (rnd_stall) while an
    // independent younger arithmetic op occupies p1.
    {
        Bus b("ovl-rnd-stall-indep-p1");
        b.issue(fld(0x41200000u)); // ST(2) = 10.0
        b.issue(fld(0x40400000u)); // ST(1) = 3.0
        b.issue(fld(0x00800000u)); // ST(0) = 2^-126
        b.drain();
        for (int k = 0; k < 7; ++k) b.issue({0x0c8}); // 2^-16128
        b.issue({0x00d, 1, 0x00800000u}); // 2^-16254
        b.issue({0x00d, 1, 0x00800000u}); // 2^-16380
        b.drain();
        // Issue tiny multiply (hits rnd_stall 3 cycles later in p4), then
        // immediately FXCH to unrelated registers and issue independent ops
        // so one occupies p1 on the exact cycle rnd_stall asserts.
        b.issue({0x00d, 1, 0x3d800000u}); // ST(0) = 2^-16384 (tiny -> rnd_stall)
        b.issue(fxch(1));                  // bring 3.0 to ST(0)
        b.issue({0x005, 1, 0x3fc00000u}); // ST(0) += 1.5 (p3)
        b.issue(fxch(2));                  // bring 10.0 to ST(0)
        b.issue({0x00d, 1, 0x40000000u}); // ST(0) *= 2.0 (p2)
        b.issue(fxch(1));                  // swap back
        b.issue({0x005, 1, 0x40a00000u}); // independent add (p1 during rnd_stall!)
        b.snapshot();
    }
    // Codex P2 regression: DC arithmetic with occupied ST(0) and empty ST(i)
    // must leave ST(i) occupied with real indefinite and IE|SF set.
    {
        Bus b("ovl-dc-empty-dst");
        b.issue(fld(0x3f800000u)); // ST(0) = 1.0 only
        b.drain();
        b.issue({0x4c1}); // DC C1: FADD ST(1), ST(0) (ST(1) empty)
        b.snapshot();
        if (((b.top.tw_o >> (2 * ((b.top.sw_o >> 11) + 1 & 7))) & 3u) == 3u)
            throw std::runtime_error("DC FADD into empty ST(1) left destination empty");
        if ((b.top.sw_o & 0x41u) != 0x41u)
            throw std::runtime_error("DC FADD into empty ST(1) did not set IE|SF");

        Bus b2("ovl-dc-empty-dst-mul");
        b2.issue(fld(0x40000000u)); // ST(0) = 2.0 only
        b2.drain();
        b2.issue({0x4ca}); // DC CA: FMUL ST(2), ST(0) (ST(2) empty)
        b2.snapshot();
        if (((b2.top.tw_o >> (2 * ((b2.top.sw_o >> 11) + 2 & 7))) & 3u) == 3u)
            throw std::runtime_error("DC FMUL into empty ST(2) left destination empty");
        if ((b2.top.sw_o & 0x41u) != 0x41u)
            throw std::runtime_error("DC FMUL into empty ST(2) did not set IE|SF");
    }
    // Fast-path FILD m32, FISTP m32, FST/FSTP m32, FCOM/FCOMP/FCOMPP + FNSTSW.
    {
        Bus b("ls-fast-fild");
        for (uint32_t v : {0u, 1u, 0xffffffffu, 0x7fffffffu, 0x80000000u, 12345u, 0xffffc001u, 2u})
            b.issue(fild_m32(v));
        b.issue(fild_m32(42u)); // stack overflow -> scalar fallback
        b.snapshot();
    }
    {
        Bus b("ls-fast-fild-overlap");
        b.setup();
        b.issue({0x00d, 1, 0x3fc00000u}); // FMUL m32
        b.issue(fild_m32(7u));             // push during in-flight FMUL
        b.issue({0x005, 1, 0x3f800000u}); // FADD m32 -> 8.0
        b.issue(fistp_m32);                // 8
        b.issue(fild_m32(0xfffffffau));    // -6
        b.issue({0x00d, 1, 0x40000000u}); // * 2.0 = -12.0
        b.issue(fst_m32);
        b.issue(fstp);
        b.snapshot();
    }
    {
        Bus b("ls-fast-fistp-cases");
        // All ranges: |x|<1, 1<=|x|<2^30, near +/-2^31 boundary, overflow, -0, NaN, empty.
        for (uint32_t bits : {
                 0x3e800000u, 0xbe800000u, 0x3f000000u, 0xbf000000u, // 0.25, -0.25, 0.5, -0.5
                 0x3f400000u, 0xbf400000u, 0x3fc00000u, 0xbfc00000u, // 0.75, -0.75, 1.5, -1.5
                 0x40200000u, 0xc0200000u, 0x4e7fffffu, 0xce7fffffu, // 2.5, -2.5, ~2^29
                 0x4effffffu, 0xceffffffu, 0x4f000000u, 0xcf000000u, // near/at 2^31
                 0x50000000u, 0x80000000u, 0x7f800000u, 0x7fc00000u, // overflow, -0, +Inf, QNaN
             }) {
            b.issue(fld(bits));
            b.issue(fistp_m32);
        }
        b.issue(fistp_m32); // empty stack
        b.snapshot();
    }
    {
        Bus b("ls-fast-fst-m32-cases");
        for (uint32_t bits : {
                 0x3f800000u, 0xbf800000u, 0x00800000u, 0x00400000u, // 1, -1, min normal, denorm
                 0x7f7fffffu, 0xff7fffffu, 0x7f800000u, 0x80000000u, // max normal, -max, +Inf, -0
                 0x7fc00000u, 0x7f800001u, 0x3fc00000u, 0x41480000u, // QNaN, SNaN, 1.5, 12.5
             }) {
            b.issue(fld(bits));
            b.issue(fst_m32);
            b.issue(fstp);
        }
        // Build rounding carry-out inside normal range + overflow boundary via FMUL.
        b.issue(fld(0x7f7fffffu));
        b.issue({0x00d, 1, 0x40000000u}); // overflow f32
        b.issue(fstp);
        b.issue(fld(0x00800000u));
        b.issue({0x00d, 1, 0x3f000000u}); // underflow f32 (denorm)
        b.issue(fstp);
        b.snapshot();
    }
    {
        Bus b("ls-fast-fcom-cases");
        b.issue(fld(0x40400000u)); // ST(2) = 3.0
        b.issue(fld(0xc0000000u)); // ST(1) = -2.0
        b.issue(fld(0x40000000u)); // ST(0) = 2.0
        b.issue(fcom_m32(0x40000000u)); // ==
        b.issue(fnstsw);
        b.issue(fcom_m32(0x40400000u)); // <
        b.issue(fnstsw);
        b.issue(fcom_m32(0xc0000000u)); // >
        b.issue(fnstsw);
        b.issue({0x0d1}); // FCOM ST(1): 2.0 > -2.0
        b.issue(fnstsw);
        b.issue({0x0d2}); // FCOM ST(2): 2.0 < 3.0
        b.issue(fnstsw);
        b.issue({0x0d0}); // FCOM ST(0): 2.0 == 2.0
        b.issue(fnstsw);
        // -0.0 == +0.0
        b.issue(fld(0x80000000u));
        b.issue(fcomp_m32(0x00000000u));
        b.issue(fnstsw);
        // NaN fallback -> scalar
        b.issue(fcom_m32(0x7fc00000u));
        b.issue(fnstsw);
        // D8 FCOMP m32(NaN) followed immediately by FLD/FILD must not let the load bypass and steal the pop.
        b.issue(fld(0x40a00000u)); // 5.0
        b.issue(fcomp_m32(0x7fc00000u));
        b.issue(fld(0x41000000u)); // 8.0 (must survive on top)
        b.issue(fild_m32(42u));    // 42.0 (must be ST(0), 8.0 at ST(1), 5.0 popped)
        b.issue(fnstsw);
        b.issue(fstp);
        b.issue(fstp);
        b.issue(fnstsw);
        // Overlap FMUL -> FCOM -> FNSTSW
        b.issue({0x00d, 1, 0x40000000u}); // 4.0
        b.issue({0x0d2}); // FCOM ST(2) (3.0): >
        b.issue(fnstsw);
        // FCOMP ST(1) and FCOMPP
        b.issue({0x0d9}); // FCOMP ST(1)
        b.issue(fnstsw);
        b.issue({0x6d9}); // FCOMPP (pops ST0 and ST1)
        b.issue(fnstsw);
        // Empty fallback
        b.issue({0x0d0});
        b.issue(fnstsw);
        b.snapshot();
    }
    // Check C1 ordering with FCOM after FMUL and FILD/FISTP rounding modes (all 4 RC).
    {
        Bus b("ls-fast-rc-all");
        for (uint16_t rc : {0x037fu, 0x077fu, 0x0b7fu, 0x0f7fu}) {
            b.issue({0x12d, 4, rc}); // FLDCW m16
            for (uint32_t bits : {0x3e800000u, 0xbe800000u, 0x3f000000u, 0xbf000000u, 0x3fc00000u, 0xbfc00000u, 0x40200000u, 0xc0200000u}) {
                b.issue(fld(bits));
                b.issue(fistp_m32);
            }
            b.issue(fld(0x3f800000u));
            b.issue(div_st1); // safe div with empty? use 1/3 below
            b.issue(fild_m32(3u));
            b.issue(fild_m32(1u));
            b.issue(div_st1);
            b.issue(fst_m32);
            b.issue(fstp);
            b.issue(fstp);
            b.issue(fstp);
            b.issue(fnstsw);
        }
        b.snapshot();
    }
}

void store_and_unary_directed() {
    constexpr Instruction fnstsw_ax{0x7e0, 0, 0, true};  // FNSTSW AX (DF E0)
    constexpr Instruction fnstsw_m16{0x53d, 4, 0, true}; // FNSTSW m16 (DD /7)
    constexpr Instruction fnstcw{0x13d, 4, 0, true};     // FNSTCW m16 (D9 /7)
    constexpr Instruction fchs{0x1e0};
    constexpr Instruction fabs_op{0x1e1};
    constexpr Instruction fstp_st0{0x5d8};
    // 1. stsw-nonblock: FCOM -> FNSTSW AX -> immediate FMUL/FLD/FXCH + FNSTSW m16 + FNSTCW + opcode invariance + flush
    {
        Bus b("stsw-nonblock");
        b.issue(fld(0x40400000u)); // 3.0
        b.issue(fld(0x40000000u)); // 2.0
        b.issue({0x0d1});          // FCOM ST(1)
        const unsigned c0 = b.cycle;
        b.issue(fnstsw_ax);
        b.issue({0x00d, 1, 0x40800000u}); // FMUL m32 4.0 (issues immediately behind QK_NOP)
        b.issue(fld(0x3f800000u)); // 1.0
        b.issue(fxch(1));
        b.issue(fnstcw);
        b.issue(fstp);
        b.issue(fstp);
        b.issue(fnstsw_m16);
        b.snapshot();
        std::printf("STSW-NONBLOCK cycles=%u\n", b.cycle - c0);
    }
    {
        Bus b("stsw-flush");
        b.issue(fld(0x40800000u));
        b.drain();
        const unsigned op_before = b.top.opcode_o;
        b.issue(fnstsw_ax);
        for (unsigned k = 0; k < 2; ++k) b.tick();
        b.squash(fnstcw);
        b.snapshot();
        if (b.top.opcode_o != op_before)
            throw std::runtime_error("FNSTSW/flush altered opcode");
    }
    {
        Bus b("stsw-opcode-invariance");
        b.issue(fld(0x40000000u));
        b.issue(fnstsw_ax);
        b.issue(fnstcw);
        b.issue(fnstsw_m16);
        b.snapshot();
        // opcode must stay FLD m32 (0x105), never FNSTSW/FNSTCW
        if (b.top.opcode_o != 0x105)
            throw std::runtime_error("FNSTSW/FNSTCW overwrote opcode");
    }
    // 2. store-back2back: back-to-back FISTP, FSTP, FST+FXCH+FMUL, 5x FSTP, empty, flushes, unmasked fallback
    {
        Bus b("store-back2back-fistp");
        for (uint32_t v : {0x40a00000u, 0xc0400000u, 0x3fc00000u, 0x41200000u, 0x41c80000u})
            b.issue(fld(v));
        b.drain();
        const unsigned c0 = b.cycle;
        for (int i = 0; i < 5; ++i) b.issue(fistp_m32); // fills QUEUE_DEPTH=4 + 5th
        b.snapshot();
        std::printf("STORE-B2B-FISTP cycles=%u\n", b.cycle - c0);
    }
    {
        Bus b("store-back2back-fstp");
        for (uint32_t v : {0x3f800000u, 0x40000000u, 0x40400000u, 0x40800000u, 0x40a00000u})
            b.issue(fld(v));
        b.drain();
        const unsigned c0 = b.cycle;
        for (int i = 0; i < 5; ++i) b.issue(fstp);
        b.snapshot();
        std::printf("STORE-B2B-FSTP cycles=%u\n", b.cycle - c0);
    }
    {
        Bus b("store-fst-fxch-fmul");
        b.issue(fld(0x40400000u)); // 3.0
        b.issue(fld(0x40000000u)); // 2.0
        b.drain();
        b.issue(fst_m32);
        b.issue(fxch(1));
        b.issue({0x00d, 1, 0x40000000u}); // FMUL 2.0
        b.issue(fstp);
        b.issue(fstp);
        b.issue(fnstsw_ax);
        b.snapshot();
    }
    {
        Bus b("store-empty-b2b");
        b.issue(fld(0x40000000u));
        b.drain();
        b.issue(fstp);
        b.issue(fstp); // empty stack
        b.issue(fstp); // empty stack
        b.issue(fnstsw_ax);
        b.snapshot();
    }
    {
        // Flush speculative 2nd store while 1st store commits at WB (sweep delay)
        for (unsigned delay = 0; delay < 6; ++delay) {
            Bus b("store-flush-mid-" + std::to_string(delay));
            b.issue(fld(0x41200000u)); // 10.0
            b.issue(fld(0x40400000u)); // 3.0
            b.drain();
            b.issue(fstp);
            for (unsigned k = 0; k < delay; ++k) b.tick();
            b.tick(&fstp);
            b.squash(fistp_m32, delay == Bus::wb_delay - 1);
            b.issue(fnstsw_ax);
            b.snapshot();
        }
    }
    {
        // Unmasked CW store fallback (IM=0, PE=0)
        Bus b("store-unmasked-cw");
        b.issue(fld(0x3fc00000u)); // 1.5 (inexact as int)
        b.issue({0x12d, 4, 0x035eu}); // FLDCW IM=0, PE=0
        b.drain();
        b.issue(fistp_m32);
        b.snapshot();
    }
    // 3. store-pretake: FMUL->FISTP, FILD->FST, FXCH->FISTP, FSTP ST0->FSTP, FLD ST0->FST, FCOMP->FST
    {
        Bus b("store-pretake");
        b.issue(fld(0x40400000u)); // 3.0
        b.issue(fld(0x40000000u)); // 2.0
        b.drain();
        b.issue({0x00d, 1, 0x40800000u}); // FMUL 4.0 -> 8.0
        b.issue(fistp_m32);
        b.issue(fild_m32(7u));
        b.issue(fst_m32);
        b.issue(fxch(1));
        b.issue(fistp_m32);
        b.issue(fld(0x41100000u)); // 9.0
        b.issue(fld(0x41300000u)); // 11.0
        b.issue(fstp_st0);
        b.issue(fstp);
        b.issue({0x1c0}); // FLD ST(0)
        b.issue(fst_m32);
        b.issue(fcomp_m32(0x41100000u));
        b.issue(fst_m32);
        b.issue(fnstsw_ax);
        b.snapshot();
    }
    // 4. unary-p1-and-div: FLD ST(i)->FMUL (NORM/ZERO/NaN/Inf/Denorm), FCHS/FABS->FADD, p4_rf_wr collision, FSTP ST0, DC/DE FDIV/FDIVR
    {
        Bus b("unary-p1-normal-zero");
        b.issue(fld(0x40400000u)); // 3.0
        b.issue(fld(0x00000000u)); // +0.0
        b.issue({0x1c1});          // FLD ST(1) (3.0)
        b.issue({0x00d, 1, 0x40000000u}); // FMUL 2.0
        b.issue(fchs);
        b.issue({0x005, 1, 0x3f800000u}); // FADD 1.0
        b.issue(fabs_op);
        b.issue({0x005, 1, 0x40000000u}); // FADD 2.0
        b.issue({0x1c1});          // FLD ST(1) (+0.0)
        b.issue({0x00d, 1, 0x40800000u}); // FMUL 4.0 -> +0.0
        b.issue(fchs);             // -0.0
        b.issue({0x005, 1, 0x00000000u}); // FADD +0.0
        b.issue(fstp);
        b.issue(fstp);
        b.issue(fnstsw_ax);
        b.snapshot();
    }
    {
        Bus b("unary-p1-specials");
        for (uint32_t bits : {0x7fc00000u, 0x7f800000u, 0x00000001u, 0xff800000u}) {
            b.issue(fld(bits));
            b.issue(fchs);
            b.issue({0x005, 1, 0x3f800000u}); // FADD 1.0
            b.issue(fabs_op);
            b.issue({0x1c0}); // FLD ST(0)
            b.issue(fstp);
            b.issue(fstp);
        }
        b.issue(fnstsw_ax);
        b.snapshot();
    }
    {
        // Trigger p4_rf_wr colliding with p1.is_pass (FMUL/FADD in flight when FCHS enters p1)
        Bus b("unary-p1-p4-collision");
        b.issue(fld(0x40400000u)); // 3.0
        b.issue(fld(0x40800000u)); // 4.0
        b.issue(fld(0x40a00000u)); // 5.0
        b.drain();
        b.issue({0x00d, 1, 0x40000000u}); // FMUL m32 -> enters p1..p4
        b.tick();
        b.tick();
        b.issue(fchs); // p1.is_pass collides with p4_rf_wr
        b.issue(fabs_op);
        b.issue({0x0c1}); // FADD ST(0), ST(1)
        b.issue(fstp);
        b.issue(fstp);
        b.issue(fnstsw_ax);
        b.snapshot();
    }
    {
        // FSTP ST(0) after FMUL and during FDIV
        Bus b("unary-fstp0-overlap");
        b.setup();
        b.issue(div_st1);
        b.issue(fstp_st0);
        b.issue(fxch(1));
        b.issue({0x00d, 1, 0x40000000u});
        b.issue(fstp_st0);
        b.issue(fstp);
        b.issue(fnstsw_ax);
        b.snapshot();
    }
    {
        // DC F8..FF (FDIVR/FDIV ST(i), ST) and DE F8..FF (FDIVRP/FDIVP ST(i), ST) overlap + FXCH bypass
        Bus b("dc-de-div-overlap");
        b.setup();
        b.issue({0x4f1}); // DC F1: FDIVR ST(1), ST
        b.issue(fxch(2));
        b.issue(fld(0x40400000u));
        b.issue({0x00d, 1, 0x40000000u});
        b.issue({0x6f9}); // DE F9: FDIVRP ST(1), ST
        b.issue(fxch(1));
        b.issue(fstp);
        b.issue({0x4f9}); // DC F9: FDIV ST(1), ST
        b.issue(fxch(2));
        b.issue({0x6f1}); // DE F1: FDIVP ST(1), ST
        b.issue(fstp);
        b.issue(fnstsw_ax);
        b.snapshot();
    }
}

void radix4_div_sqrt_directed() {
    // Exercise FDIV/FDIVR/FDIVP/FSQRT across all 3 PC precisions (00=24b, 10=53b, 11=64b)
    // and all 4 rounding modes, plus special values and odd/even remaining counts.
    constexpr uint16_t pc_cws[3] = {0x007fu, 0x027fu, 0x037fu};
    const char *pc_names[3] = {"pc24", "pc53", "pc64"};
    for (int p = 0; p < 3; ++p) {
        for (uint16_t rc = 0; rc < 4; ++rc) {
            const uint16_t cw = static_cast<uint16_t>(pc_cws[p] | (rc << 10));
            Bus b(std::string("r4-div-") + pc_names[p] + "-rc" + std::to_string(rc));
            b.issue({0x12d, 4, cw}); b.drain();
            // 1.0 / 3.0, 7.0 / 22.0, 355.0 / 113.0, FDIVR, FDIVP, FSQRT(2), FSQRT(3)
            b.issue(fld(0x40400000u)); // 3.0
            b.issue(fld(0x3f800000u)); // 1.0
            b.issue(div_st1);          // 1/3
            b.issue(fld(0x41b00000u)); // 22.0
            b.issue(fld(0x40e00000u)); // 7.0
            b.issue({0x4f1});          // FDIVR ST(1), ST
            b.issue(fld(0x42e20000u)); // 113.0
            b.issue(fld(0x43b18000u)); // 355.0
            b.issue({0x6f9});          // FDIVRP ST(1), ST
            b.issue(fld(0x40000000u)); // 2.0
            b.issue({0x1fa});          // FSQRT
            b.issue(fld(0x40400000u)); // 3.0
            b.issue({0x1fa});          // FSQRT
            b.issue(fnstsw);
            b.snapshot();
        }
    }
    // Check PC=11 FDIV cycle latency (should be ~2x faster than 1-bit restoring ~75 cyc).
    {
        Bus b("r4-div-latency");
        b.issue({0x12d, 4, 0x037fu}); b.drain();
        b.issue(fld(0x40e00000u)); // 7.0
        b.issue(fld(0x40400000u)); // 3.0
        b.drain();
        const uint64_t t0 = b.cycle;
        b.issue(div_st1);
        b.drain();
        const uint64_t lat = b.cycle - t0;
#if QUEUE_DEPTH > 0
        if (lat > 52) {
            throw std::runtime_error("radix-4 PC=11 FDIV latency too high: " + std::to_string(lat));
        }
#endif
        b.snapshot();
    }
    // Boundary numerators (exact powers, 1-ULP apart, a<b, a==b, a>b, subnormal/zero/inf/nan)
    {
        Bus b("r4-div-edges");
        b.issue({0x12d, 4, 0x037fu}); b.drain();
        constexpr std::array<uint32_t, 8> vals = {
            0x3f800000u, 0x3f800001u, 0x3fffffffu, 0x40000000u,
            0x00000001u, 0x7f7fffffu, 0x7f800000u, 0x00000000u,
        };
        for (size_t i = 0; i < vals.size(); ++i) {
            b.issue(fld(vals[(i + 1) % vals.size()]));
            b.issue(fld(vals[i]));
            b.issue(div_st1);
            b.issue(fstp);
            b.issue(fstp);
        }
        b.issue(fld(0x00000001u)); b.issue({0x1fa}); b.issue(fstp);
        b.issue(fld(0x7f7fffffu)); b.issue({0x1fa}); b.issue(fstp);
        b.issue(fnstsw);
        b.snapshot();
    }
}
}

int main(int argc, char **argv) {
    Verilated::commandArgs(argc, argv);
    try {
        burst();
        bypass();
        popping_arithmetic();
        squashes();
        exceptions();
        overlap_directed();
        store_and_unary_directed();
        radix4_div_sqrt_directed();
        for (unsigned i = 1; i <= 64; ++i) { mixed(i, false); mixed(i, true); }
    } catch (const std::exception &error) {
        std::fprintf(stderr, "FAIL %s\n", error.what());
        return 1;
    }
    return 0;
}

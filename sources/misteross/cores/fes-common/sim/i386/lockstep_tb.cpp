// SPDX-License-Identifier: MIT
// Whole-CPU retirement lockstep: fes_i386_cpu beside the Phase 0 oracle.
//
// The oracle steps one instruction; the RTL runs until it retires one, and the
// two architectural states are compared: EIP, the GPRs, EFLAGS bits 0-17 and
// the six segment registers (selector, base, limit, attributes). Memory writes
// are compared as each side reports them: the bytes each instruction writes
// must be the same bytes, with the same values, on both sides. So are I/O
// accesses: each instruction's, in order, with their ports, lengths and data,
// on an I/O space each side keeps (IoSpace). An instruction
// that faults in the oracle must fault in the RTL with the same vector, with
// nothing of it retired; both deliver it, and the delivery, its frame
// included, is compared as a retirement. A fault while an exception is
// delivered is delivered in its place (a double fault when both are
// contributory), and a fault in a double fault's delivery is shutdown, which
// both sides must reach with nothing written. HLT ends a run on both sides.
//
// Where the oracle and SingleStepTests/80386 disagree, divergences.toml names
// the side the FES CPU follows. For an entry that follows the corpus, the
// fields it names are left out of the comparison with the oracle at that
// retirement, and the oracle takes the RTL's values so both run on from the
// same state; the corpus itself checks those values (below). The runner
// writes the opcode-class entries to FES_I386_DIVERGENCES, one per line:
//   <id> <corpus|oracle> <stem,...|*> <predicate,...|-> <field,...>
//
// The CPU reaches memory through its caches and HPS DDR port 0, which the
// port-0 model of pc386_ddr_model.h serves from the guest RAM behind them
// (Rtl::ddr) with the measured latency when FES_I386_LATENCY=1 (the
// default), or with a fixed one. Each I/O access's completion and each MMIO
// read is also delayed by a random 0-12 cycles; latency must never change a
// result. Memory as the retired stores leave it (Rtl::ram, from the CPU's
// store trace) is what the lockstep compares; after a run, once the write
// buffer has drained, DDR must hold the same bytes.
//
// A0000h-BFFFFh is uncached MMIO in a run whose code lies outside it (the
// CPU's attribute map; the oracle's bus routes the window through read and
// write). The device there keeps bytes like RAM. Each instruction's reads
// of it must be the oracle's (as a set: the order of an instruction's loads
// is its microcode's), so a load made on a wrong path or made twice fails.
// Its writes must be the RTL's retired MMIO stores, each once and in order,
// and every store must reach it before a read of a later instruction. The
// stores themselves are compared with the oracle's as any store is.
//
// Modes (FES_I386_MODE):
//   corpus  SingleStepTests/80386 states on stdin, one per line, in the format
//           of vectors_tb.cpp followed by two lists the runner works out from
//           the label-scoped entries: <n> <field>... compared with the corpus
//           only (follow corpus), <n> <field>... with the oracle only (follow
//           oracle). A state that faults, or takes a software interrupt, runs
//           on into its handler, to its HLT. After the run the RTL's final
//           state must equal the corpus's final state, undefined flags and
//           the pushed frame included.
//   random  FES_I386_PROGRAMS random programs from FES_I386_SEED: register,
//           immediate and 16-bit-addressed memory forms of the slice's
//           instructions with prefixes, forward branches, bounded LOOPs
//           (some long enough to train the BTB's counters),
//           backward jumps, pushes and pops, CALLs to subroutines that RET
//           and PUSH BP / MOV BP, SP / LEAVE frames, IN, OUT, INS and OUTS
//           on a few ports, so results forward between instructions and
//           taken branches kill younger producers. Each port holds a byte
//           (IoSpace); in corpus mode every port reads all ones. INTR and NMI
//           are injected (Irq), and a HLT before the program's last wakes.
//           FES_I386_FIRST skips the programs before it (they are still
//           generated), to run one again.
//           Now and then a store through CS rewrites a later instruction's
//           immediate or a one-byte opcode, the next instruction or one up to
//           16 bytes and more ahead: the coherent profile, which the oracle
//           follows. No instruction may run bytes from before a store into
//           them (Rtl::stale).
//           A run stops at its last HLT, once it has delivered an exception,
//           after FES_I386_RETIRE_LIMIT retirements, at an interrupt through
//           a vector entry it rewrote, or at a store into its code other
//           than those rewrites, after which it may run anything.
//           FES_I386_PM protected-mode blocks per hundred items (pm_block,
//           default 2): LGDT and LIDT, PE set, paging on (half of them, over
//           identity tables with pages now and then not present, read-only
//           or supervisor, and an arena of aliased pages), far jumps, far CALLs and
//           RETFs between code descriptors, INT n and IRET through an IDT of
//           interrupt and trap gates, LLDT, LTR, LAR's kin and ARPL, segment
//           loads from the GDT and the LDT, accesses, CR and table moves,
//           back to real mode (unreal), now and then under a small CS limit
//           kept past PE clear (real-gp). An exception or interrupt with PE
//           set is delivered through the IDT and compared as any delivery
//           is. What is not built stops the RTL and ends the run, with its
//           reason (trace_unbuilt); the oracle's step must show the like
//           (below).
//   unbuilt the encodings outside SCOPE, one per line on stdin as hex bytes
//           and a kind (run_unbuilt): those the 386 rejects must raise #UD
//           in lockstep with the oracle; those it defines but this build
//           does not execute must stop the RTL with FAULT_UNIMPLEMENTED
//           before anything retires, the RTL alone.
//   reset-store a store waiting in WB must not write memory on a reset edge.
//   memory    DMA and FLUSH against the caches and the write buffer
//             (run_memory_cases).
//   directed  out-of-limit CALL rel and r/m, RET and JMP faults, divide errors,
//             count-zero REP MOVS with expand-down DS or ES, and a check that
//             fetch, issue and data reads stay inactive after a handler HLT;
//             an INT and a fault whose delivery faults must stop with nothing
//             written.
//   unreal    the directed unreal-mode cases (run_unreal_cases).
//   test386   test386.asm on the RTL alone (run_test386).
//   pmode     the directed protected-mode cases (run_pmode_cases): each
//             fault's vector and error code, EXT, a double fault and
//             shutdown, INT n and IRET, far CALL and RETF (and their
//             frames past a 16-bit stack's limit in the MMIO window, which
//             fault before any read), LLDT, LTR, LAR, LSL, VERR, VERW, ARPL,
//             and what stops as not built.
//   paging    the directed paging cases (run_paging_cases): walks, A and D,
//             each #PF cause with its error code and CR2 at CPL 0 and 3,
//             page-crossing data and instructions, a CR3 write's flush,
//             self-modifying code and forwarding through aliases, REP
//             strings that fault or cross pages, frames past RAM, in the
//             reset shadow and under A20M, double faults, PE and PG set
//             together, and paging toggled around a far jump.
//   x87bcd    the packed decimal cases, FBLD and FBSTP (run_x87_bcd_cases,
//             #1958), the identity on: through the CPU against the oracle's
//             387.
//   x87trans  the eight transcendentals, F2XM1, FYL2X, FPTAN, FPATAN,
//             FYL2XP1, FSINCOS, FSIN and FCOS (run_x87_trans_cases, #1958),
//             the identity on: through the CPU against
//             the oracle's 387 under the transcendental rule (trans_compare:
//             everything exact but a finite, non-zero result, which is
//             within FES_I386_TRANS_ULP_ORACLE representable values of the
//             oracle's -- no default, and unset a value compare fails -- and
//             the oracle resynchronised to the RTL after each compare that
//             passed); with the DE10's, the RTL alone stopping at each as
//             not built. FES_I386_TRANS_CASE runs the cases whose labels
//             start with it, without the self-tests.
//   no387     the directed cases of the ESC instructions with no 387
//             (run_no387_cases): every form in real and protected mode,
//             their faults, #NM, FNSTENV's and FNSAVE's layouts and FPU
//             detection routines, under the no-387 rule (EscStep).
//   i486      the directed 486 cases, read from stdin, against the level-4
//             oracle (run_i486_cases). Every other mode needs the level-3
//             oracle and refuses the level-4 one.
// FES_I386_X87=387 fits the oracle's 387 as on an AT (x87_fitted): the no-387
// rule is off and a run stops as not built (unbuilt 387) at its first ESC or
// WAIT. Unset or "none", the CPU has an empty socket. The testbench reads it
// directly (scripts/test_fes_i386_lockstep.py does not set it), and the no387
// mode refuses it.
// Output: "FAIL <label> <field> <expected> <actual>..." per failing run, then
// one JSON summary line. Exit status 1 on any failure.
#include "Vfes_i386_cpu.h"
#ifndef FES_I386_NETLIST
#include "Vfes_i386_cpu___024root.h"
#endif
#include "i386_oracle.h"
#include "pc386_ddr_model.h"
#include "smc_stale.h"
#include "verilated.h"
#include "x87_built_form.h"

#include <algorithm>
#include <array>
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <fstream>
#include <deque>
#include <functional>
#include <iterator>
#include <iostream>
#include <map>
#include <memory>
#include <optional>
#include <random>
#include <set>
#include <sstream>
#include <stdexcept>
#include <string>
#include <tuple>
#include <vector>

namespace {

using fes_i386::State;

constexpr uint32_t RAM_BYTES = 16u << 20;
constexpr uint32_t MMIO_LO = 0xa0000, MMIO_HI = 0xc0000;  // the MMIO window, when a run has it
// Mixed memory, for the random programs and the memory cases (the corpus's
// final memory is a plain RAM's): with the window, read-only RAM at
// C0000h-C3FFFh and a hole at C4000h-C7FFFh, and in B8000h-BBFFFh a device
// that reads each byte as the one last written there XOR a hash of its
// address, so a load that takes a store's bytes in place of the device's,
// the ROM's or the hole's shows. One slot each: a program whose stack or far
// pointers land there runs astray (Outcome::stray).
constexpr uint32_t MIX_LO = 0xb8000, MIX_HI = 0xbc000, ROM_LO = 0xc0000, HOLE_LO = 0xc4000, HOLE_HI = 0xc8000;
// The debug programs (FES_I386_DEBUG; Phase 5's fifth slice): random
// programs whose blocks arm breakpoints and single-step, through vector 1 to
// a #DB handler at FFFF:FFE4 (DB_HANDLER), beside the interrupts' handler,
// which disables every breakpoint (DR7 &= FFFFFF00h) and returns:
// PUSH EAX; MOV EAX, DR7; AND EAX, FFFFFF00h; MOV DR7, EAX; POP EAX; IRET.
// A run goes on past each #DB.
constexpr uint32_t DB_HANDLER = 0x10ffd4, DB_HANDLER_BYTES = 17;
constexpr uint8_t DB_HANDLER_CODE[DB_HANDLER_BYTES] = {0x66, 0x50, 0x0f, 0x21, 0xf8, 0x66, 0x25, 0x00, 0xff,
                                                        0xff, 0xff, 0x0f, 0x23, 0xf8, 0x66, 0x58, 0xcf};
bool debug_programs = false;
// The 387-present rule (FES_I386_X87=387, the i386dx+387 identity): the
// oracle's 387 is fitted as on an AT board (Oracle::set_at_coprocessor) and
// the no-387 rule (EscStep) is off. This build's RTL has no 387, so a run
// stops, as not built (UNBUILT_X87), at its first ESC or WAIT, which neither
// side steps; the comparison of X87State at each retirement (x87_differences)
// joins the rule with the RTL's 387. Without it the lockstep is as before.
bool x87_fitted = false;
constexpr int UNBUILT_X87 = 387;
// The level-4 oracle (scripts/fes_i486_oracle.py; README, "The level-4
// oracle"). Only the i486 mode runs against it, and that mode against no
// other: every other mode's rules are a 386's against Bochs's level 3.
bool i486 = false;
// The 387's state is compared from this EIP on. A directed program's
// prologue writes all eight registers and empties them, so that both sides
// start its body with the same register contents; before that they differ,
// because the bench restarts the CPU without re-initialising the unit's
// register memory, which on a cold reset reads zero as Bochs's does. Zero
// compares everything, which is what the corpus and random programs want.
uint32_t x87_compare_from = 0;
// The random programs' page directory and its four tables (Generator::pg_tables).
constexpr uint32_t PG_PD = 0xf00000, PG_END = PG_PD + 0x5000, PG_ARENA = 0x200000;
bool mixed = false;
uint8_t device_read(uint32_t paddr, uint8_t written) {
    return mixed && paddr >= MIX_LO && paddr < MIX_HI ? uint8_t(written ^ ((paddr * 0x9e3779b1u) >> 24 | 1)) : written;
}
bool in_mix(uint32_t paddr) { return mixed && paddr >= MIX_LO && paddr < MIX_HI; }
bool in_rom(uint32_t paddr) { return mixed && paddr >= ROM_LO && paddr < HOLE_LO; }
bool in_hole(uint32_t paddr) { return mixed && paddr >= HOLE_LO && paddr < HOLE_HI; }
uint32_t window_top() { return mixed ? HOLE_HI : MMIO_HI; }  // code stays clear of the window below this
constexpr uint32_t EFLAGS_MASK = 0x0003ffff;
constexpr uint32_t EFLAGS_486_MASK = EFLAGS_MASK | (1u << 18) | (1u << 21);
uint32_t eflags_comparison_mask() { return i486 ? EFLAGS_486_MASK : EFLAGS_MASK; }
constexpr int EVENT_CYCLES = 20000;  // an RTL retirement or fault must come within this many cycles
                                     // (a REP string of 63 elements, each missing in both caches)
constexpr int GOVERNED_EVENT_CYCLES = 80000;  // ... under a preset, whose ISA bus time holds a REP string of
                                              // I/O or VGA memory dwords: REP INSD, OUTSD and MOVSD's corpus
                                              // files take up to 31,668 cycles at 286-12 and 30,890 at
                                              // 486DX2-66 (#1362)

std::string hex(uint64_t value) {
    char text[24];
    std::snprintf(text, sizeof text, "%llx", (unsigned long long)value);
    return text;
}

// ---- Buses -------------------------------------------------------------------

// One I/O access: a write (OUT) or a read (IN), its port, its length in
// bytes and its data.
struct IoAccess {
    bool write = false;
    uint16_t port = 0;
    unsigned length = 0;
    uint32_t data = 0;
    bool operator==(const IoAccess &o) const {
        return write == o.write && port == o.port && length == o.length && data == o.data;
    }
    bool operator!=(const IoAccess &o) const { return !(*this == o); }
    uint64_t key() const { return uint64_t(write) << 60 | uint64_t(length) << 52 | uint64_t(port) << 32 | data; }
};

// An I/O space, one per side. Open (corpus mode), every port reads all ones
// and ignores writes, as the corpus's test bus did. Otherwise each port holds
// a byte, which an OUT writes and an IN reads and then increments, so a
// repeated IN reads a new value and an OUT's data reaches the INs after it. A
// word or dword access is its bytes at port, port + 1, and on, wrapping at
// 64K. Each side logs its accesses, and the lockstep compares each
// instruction's, in order.
struct IoSpace {
    bool open = true;
    std::vector<uint8_t> port = std::vector<uint8_t>(65536);
    std::vector<IoAccess> log;
    void reset(bool open_bus) {
        open = open_bus;
        for (uint32_t i = 0; i < 65536; ++i) port[i] = uint8_t(i * 37 + (i >> 8));
        log.clear();
    }
    uint32_t in(uint16_t at, unsigned length) {
        uint32_t value = 0;
        for (unsigned i = 0; i < length; ++i) {
            uint8_t &b = port[uint16_t(at + i)];
            value |= uint32_t(open ? 0xff : b) << (8 * i);
            if (!open) ++b;
        }
        log.push_back({false, at, length, value});
        return value;
    }
    void out(uint16_t at, unsigned length, uint32_t value) {
        if (length < 4) value &= (1u << (8 * length)) - 1;
        if (!open)
            for (unsigned i = 0; i < length; ++i) port[uint16_t(at + i)] = uint8_t(value >> (8 * i));
        log.push_back({true, at, length, value});
    }
};

// The machine's interrupt lines, one set per side: INTR, with the vector the
// PIC returns on INTA, which drops INTR; and NMI, which the RTL sees as a
// one-cycle pulse. acks counts INTAs, unexpected those with INTR low.
struct Pic {
    bool intr = false, nmi = false;
    uint8_t vector = 0;
    uint64_t acks = 0, unexpected = 0;
    uint8_t acknowledge() {
        unexpected += !intr;
        intr = false;
        ++acks;
        return vector;
    }
};

// One byte an MMIO access read or wrote, in the lockstep step that made it.
struct MmioAccess {
    bool write = false;
    uint32_t address = 0;
    uint8_t value = 0;
    uint64_t step = 0;
    bool operator==(const MmioAccess &o) const { return write == o.write && address == o.address && value == o.value; }
    uint64_t key() const { return uint64_t(write) << 40 | uint64_t(address) << 8 | value; }
};
bool in_window(uint32_t paddr) { return paddr >= MMIO_LO && paddr < MMIO_HI; }

uint32_t physical(uint32_t linear, bool a20m) {
    if (linear >= 0xffff0000u) return 0xf0000u | (linear & 0xffffu);
    return a20m ? linear & ~(1u << 20) : linear;
}
// A store byte's physical address from the RTL's page for it
// (trace_store_pg0/pg1: PA bits 25:12 under phys's above bit). A page past
// PA is a hole, whose address the CPU drops (FC000000h up here: write_key).
uint32_t store_physical(uint32_t linear, uint32_t page) {
    return page & 0x4000u ? 0xfc000000u | (linear & 0xfff) : (page & 0x3fffu) << 12 | (linear & 0xfff);
}
// The oracle's physical address as the CPU's map sees it: FFFF0000h-FFFFFFFFh
// is the F0000h shadow (fes_i386_pkg::phys), which a flat segment reaches.
uint32_t alias(uint32_t paddr) { return paddr >= 0xffff0000u ? 0xf0000u | (paddr & 0xffffu) : paddr; }
// A written byte's physical address as both sides' write sets hold it: the
// oracle's (alias), with a hole past the CPU's 64 MiB (PA) as store_physical
// gives it, whose page the RTL does not keep.
uint32_t write_key(uint32_t paddr) {
    paddr = alias(paddr);
    return paddr >= (1u << 26) ? 0xfc000000u | (paddr & 0xfff) : paddr;
}

// The oracle's memory: 16 MiB of RAM, its I/O space and its PIC. With the
// MMIO window on, its bytes are reached through read and write, logged.
class OracleBus final : public fes_i386::Bus {
public:
    fes_i386::PageMemory ram{RAM_BYTES};
    IoSpace io;
    Pic pic;
    bool mmio_window = false;
    bool mixed_read = false;  // the oracle read the mixing device, the ROM or the hole since this was cleared
    std::vector<MmioAccess> mmio_log;
    uint64_t step = 0;
    uint8_t *page(uint32_t paddr, bool write) override {
        paddr = alias(paddr);
        if (mmio_window && (in_window(paddr) || in_hole(paddr) || in_rom(paddr))) return nullptr;
        return paddr < RAM_BYTES ? &ram[paddr & ~0xfffu] : nullptr;
    }
    // A write to read-only RAM or a hole is dropped; a hole reads FFh.
    void read(uint32_t paddr, unsigned length, uint8_t *data) override {
        for (unsigned i = 0; i < length; ++i) {
            const uint32_t at = alias(paddr + i);
            data[i] = mmio_window && in_window(at) ? device_read(at, ram[at])
                    : mmio_window && in_rom(at)    ? ram[at]
                                                   : 0xff;
            if (mmio_window && in_window(at)) mmio_log.push_back({false, at, data[i], step});
            if (mmio_window && (in_mix(at) || in_rom(at) || in_hole(at))) mixed_read = true;
        }
    }
    void write(uint32_t paddr, unsigned length, const uint8_t *data) override {
        for (unsigned i = 0; i < length; ++i) {
            const uint32_t at = alias(paddr + i);
            if (!(mmio_window && in_window(at))) continue;
            ram[at] = data[i];
            mmio_log.push_back({true, at, data[i], step});
        }
    }
    uint32_t in(uint16_t port, unsigned length) override { return io.in(port, length); }
    void out(uint16_t port, unsigned length, uint32_t value) override { io.out(port, length, value); }
    uint8_t interrupt_acknowledge() override { return pic.acknowledge(); }
};

// ---- The RTL and its memory model ------------------------------------------------

// A port with random latency: a request made on one edge completes 0-12
// cycles later. The I/O port, INTA and MMIO reads take one each.
struct Latency {
    std::mt19937_64 *random = nullptr;
    unsigned waiting = 0;
    void request() { waiting = random && (*random)() % 2 ? unsigned((*random)() % 12) + 1 : 0; }
    void tick() {
        if (waiting) --waiting;
    }
    bool ready() const { return waiting == 0; }
};

struct Mismatches;

// Guest RAM as port 0 reaches it: physical 0 at window offset GUEST_OFFSET.
struct GuestRam {
    std::vector<uint8_t> &bytes;
    uint8_t *at(uint32_t offset, bool) {
        if (offset < pc386::GUEST_OFFSET || offset - pc386::GUEST_OFFSET >= RAM_BYTES)
            throw std::runtime_error("port 0 outside guest RAM");
        return &bytes[offset - pc386::GUEST_OFFSET];
    }
};

// How many arithmetic operations the backend was offered and took, per
// req_op, over the whole run. A zero for an operation the suite reaches is a
// HOLE in the gate, not a pass: a lockstep that issued
// no arithmetic proves nothing about the arithmetic. The counters are
// sim-only registers inside fes_i386_x87 with no hardware reader, so
// synthesis removes them; `verilator public_flat_rd` is what makes them
// readable here, which is why no port was added to fes_i386_cpu.
uint64_t x87_backend_offered[8];
uint64_t x87_backend_taken[8];

// Recognize only single-element decrements from the known initial REP count.
// A jump or increase invalidates progress, preventing a faulty counter from
// keeping the per-retirement no-progress watchdog alive indefinitely.
struct RepProgress {
    uint32_t remaining;
    bool valid = true;
    bool observe(uint32_t value) {
        if (!valid || value == remaining) return false;
        if (remaining == 0 || value != remaining - 1) { valid = false; return false; }
        remaining = value;
        return true;
    }
};

struct NoProgressWatchdog {
    int limit;
    int idle = 0;
    uint64_t total = 0;
    uint64_t total_limit;
    explicit NoProgressWatchdog(int cycle_limit, uint32_t possible_progress = 0)
        : limit(cycle_limit), total_limit(uint64_t(cycle_limit) * (uint64_t(possible_progress) + 1)) {}
    bool expired() const { return idle >= limit || total >= total_limit; }
    void tick(bool progress) { ++total; idle = progress ? 0 : idle + 1; }
};

class Rtl {
public:
    explicit Rtl(VerilatedContext &context)
        : top(&context), ram(RAM_BYTES, 0), ddr(RAM_BYTES, 0), guest{ddr}, port0(guest, 0x5eed0000, "port 0") {
        top.cold_reset = 1;
        top.reset = 1;
        top.ram_top = 16;
        set_window(false);
        for (int n = 0; n < 3; ++n) clock();
        top.cold_reset = 0;
    }

    // Read the x87's sim-only backend counters into the file-scope totals.
    // This is called explicitly, just before the summary is printed, and NOT
    // from a destructor: the one Rtl is a local of main and outlives the
    // summary printf, so a destructor tally reported zero -- which is exactly
    // the reading the count exists to distinguish from a real zero, and it
    // took the rule to notice.
    //
    // A netlist build has no hierarchy left -- the seal's Yosys program
    // flattens and purges -- so these registers have no accessor there. The
    // count is an RTL-build measurement; FES_I386_NETLIST marks the other kind.
    void tally_x87_backend() const {
#ifndef FES_I386_NETLIST
        for (int n = 0; n < 8; ++n) {
            x87_backend_offered[n] += top.rootp->fes_i386_cpu__DOT__x87__DOT__bk_offered[n];
            x87_backend_taken[n] += top.rootp->fes_i386_cpu__DOT__x87__DOT__bk_taken[n];
        }
#endif
    }

    Vfes_i386_cpu top;
    std::vector<uint8_t> ram;  // memory as the retired stores leave it
    std::vector<uint8_t> ddr;  // guest RAM in DDR, behind the caches; the MMIO window's device keeps its bytes here
    GuestRam guest;
    pc386::Port0<GuestRam> port0;
    IoSpace io;
    Pic pic;
    Latency port, inta, mmio;
    std::vector<MmioAccess> mmio_log;
    std::vector<uint32_t> dmem_reads;  // byte addresses sent to the L1D
    uint64_t step = 0;                  // the lockstep step running
    std::deque<MmioAccess> mmio_stores; // MMIO bytes retired stores wrote, not yet at the device
    uint64_t mmio_wrong = 0;            // device writes no retired store made, or not in order
    uint64_t mmio_early = 0;            // device reads before an earlier instruction's store reached it
    uint64_t replays = 0;
    uint64_t smc_restarts = 0;  // instructions restarted for self-modifying code
    // Machine DMA and FLUSH, for the memory cases: each request held until
    // its done, whose edge clears it.
    bool dma_valid = false, dma_write = false, flush = false;
    uint32_t dma_address = 0;
    uint8_t dma_wdata = 0, dma_result = 0;
    uint64_t cycles = 0;      // since the last run's summary
    uint64_t ticks = 0;       // since the start: port 0's clock
    uint64_t load_waits = 0;  // cycles D to WB or F2 waited for memory
    uint64_t md_waits = 0;    // cycles D to WB waited for a multiply or divide, since the last retirement
    uint64_t near_returns = 0, return_redirects = 0;
    uint64_t last_mem_wait = 0;      // the cycle of the last memory wait
    uint64_t last_fe_wait = 0;       // the last cycle D had no instruction from the front end
    std::set<uint32_t> step_writes;  // bytes written since the last next()
    std::map<uint32_t, uint8_t> step_first_write_values;  // first value written to each byte this step
    std::set<uint32_t> written;      // bytes either side wrote since the run began, to clear after it
    uint64_t io_unstable = 0;        // I/O requests whose port, size or data changed before their ack
    // Self-modifying code: the bytes a retired store wrote into the blocks
    // the front end has fetched since it last fetched out of sequence, at or
    // after the storing instruction, retaining every writer's start. A
    // block fetched as the store retires counts: the L1I reads it while it
    // still holds the old line. A fetch out of sequence clears them, as the
    // front end then refetches. An instruction other than the storing one
    // that retires over one ran the bytes from before the store: stale, the
    // first such byte, which the lockstep reports. A DMA write's byte counts
    // the same way on the cycle the CPU takes it, the one after its done,
    // but only in the blocks fetched before then: the L1I clears its line on
    // that edge, so a block F1 loads in that cycle misses. It goes with the
    // start of the instruction after the last retirement if the CPU has
    // begun that one, and DMA_WRITE, no instruction's, if not
    // (trace_smc_open): then that one must not run the old byte either.
    // length: an instruction's length, from ram.
    SmcStaleTracker fetched_stores;
    std::optional<uint32_t> stale;
    std::optional<uint32_t> dma_landed;  // the byte a DMA write wrote on the last edge
    std::function<unsigned(uint32_t linear)> length;

    // The attribute map: A0000h-BFFFFh MMIO or RAM, with mixed memory the
    // read-only and hole slots after it, the rest RAM.
    void set_window(bool on) {
        uint64_t map = 0;
        for (int slot = 0; slot < 8; ++slot) map |= uint64_t(on ? 2 : 0) << (2 * slot);
        if (on && mixed) map |= uint64_t(1) << 16 | uint64_t(3) << 18;
        top.attr_upper = map;
        window = on;
    }
    bool window = false;
    bool ems_frame = false;  // E0000h-EFFFFh is MMIO too (the governor bench only)
    // TR4-TR7 as the RTL keeps them (#1730), which Bochs at CPU level 3 has
    // not: what MOV TRn writes, read back by MOV r32, TRn (lockstep's
    // tr_rule). Reset clears them, as it clears the RTL's.
    std::array<uint32_t, 5> trn{};  // TR4-TR7; with the level-4 oracle TR3-TR7

    // Reset with this architectural state.
    void start(const State &s) {
        trn = {};
        for (int n = 0; n < 8; ++n) top.init_gpr[n] = s.gpr[n];
        top.init_eflags = s.eflags;
        top.init_eip = s.eip;
        top.init_cr0 = s.cr0;
        top.init_cr2 = s.cr2;
        top.init_cr3 = s.cr3;
        for (int n = 0; n < 4; ++n) top.init_dr[n] = s.dr[n];
        top.init_dr6 = s.dr6;
        top.init_dr7 = s.dr7;
        top.init_gdtr_base = s.gdtr.base;
        top.init_gdtr_limit = s.gdtr.limit;
        top.init_idtr_base = s.idtr.base;
        top.init_idtr_limit = s.idtr.limit;
        top.init_ldtr_sel = s.ldtr.selector;
        top.init_ldtr_base = s.ldtr.base;
        top.init_ldtr_limit = s.ldtr.limit;
        top.init_ldtr_ar = s.ldtr.ar;
        top.init_ldtr_valid = s.ldtr.valid;
        top.init_tr_sel = s.tr.selector;
        top.init_tr_base = s.tr.base;
        top.init_tr_limit = s.tr.limit;
        top.init_tr_ar = s.tr.ar;
        for (int n = 0; n < 6; ++n) {
            set16(top.init_sel, n, s.seg[n].selector);
            top.init_base[n] = s.seg[n].base;
            top.init_limit[n] = s.seg[n].limit;
            set16(top.init_ar, n, s.seg[n].ar);
        }
        port.waiting = 0;
        io_waiting = false;
        top.intr = 0;
        top.nmi = 0;
        top.inta_ack = 0;
        top.io_ack = 0;
        // The i386dx+387 identity, and the AT board's coprocessor controls,
        // which this bench drives in the machine's place.
        top.x87_present = x87_fitted;
        top.x87_f0 = 0;
        top.x87_f1 = 0;
        step_writes.clear();
        step_first_write_values.clear();
        io.log.clear();
        mmio_log.clear();
        mmio_stores.clear();
        mmio_wrong = mmio_early = 0;
        fetched_stores.reset();
        stale.reset();
        dma_landed.reset();
        dmem_reads.clear();
        top.reset = 1;
        for (int n = 0; n < 3; ++n) clock();
        top.reset = 0;
        // The lines and INTA from after the reset: the last run may have left
        // an INTA pending, which the reset's edges answer.
        inta.waiting = 0;
        inta_waiting = false;
        pic = Pic{};
    }

    // Hold the CPU in reset until the write buffer has drained and nothing
    // is in flight, so DDR holds every retired store.
    void quiesce() {
        if (quiet) return;
        const bool was = top.reset;
        top.reset = 1;
        for (int n = 0; n < 100000 && !(top.trace_mem_idle && port0.idle() && !mmio_pending); ++n) clock();
        if (!(top.trace_mem_idle && port0.idle())) throw std::runtime_error("memory never went idle");
        top.reset = was;
        quiet = true;
    }
    // Memory set up for a run: the stores' view and DDR alike.
    uint8_t poke(uint32_t address, uint8_t value) {
        quiesce();
        if (address < RAM_BYTES) ram[address] = ddr[address] = value;
        return value;
    }
    // After a run: DDR must hold what the retired stores left.
    void check_memory(Mismatches &out);

    void clock() {
        // Ports F0h and F1h pulse for one cycle, as the machine's write
        // strobe does: whatever this cycle set is cleared after it.
        const bool clear_f0 = top.x87_f0, clear_f1 = top.x87_f1;
        top.clk = 0;
        top.eval();
        if (!top.reset && top.trace_near_return) {
            ++near_returns;
            if (top.trace_return_redirect) ++return_redirects;
        }
        if (!top.reset) quiet = false;
        if (top.trace_dread) dmem_reads.push_back(top.trace_dread_addr);
        const bool store = top.trace_store;
        const uint32_t waddr = top.trace_store_addr & ~3u;
        const uint64_t wdata = top.trace_store_data;
        const uint8_t wmask = top.trace_store_mask;
        // The store's physical pages: its address's, and the next page's for
        // its bytes past that page's end (paging, or phys with it off).
        const uint32_t wpg0 = top.trace_store_pg0, wpg1 = top.trace_store_pg1;
        const bool pw = top.trace_pw;
        const uint32_t pw_addr = top.trace_pw_addr, pw_data = top.trace_pw_data;
        // The instruction retiring or storing now: the one after the last
        // retirement.
        const uint32_t current = top.arch_base[fes_i386::SEG_CS] + top.arch_eip;
        if (dma_landed && !top.reset)
            fetched_stores.store(*dma_landed, top.trace_smc_open ? SmcStaleTracker::DMA_OWNER : current, current);
        dma_landed.reset();
        if (top.trace_fetch && !top.reset) {
            const uint32_t block = uint32_t(top.trace_fetch_block) << 4;
            fetched_stores.fetch(block);
        }
        if (store && !top.reset)
            for (int i = 0; i < 8; ++i) {
                // Fetch tracking and retirement use linear addresses. The
                // RAM and DDR shadows below use physical addresses.
                if (wmask >> i & 1) fetched_stores.store(waddr + i, current, current);
            }
        md_waits += top.trace_md_wait;  // this cycle, before the edge that ends it
        if (top.trace_mem_wait) {
            ++load_waits;
            last_mem_wait = cycles;
        }
        if (top.trace_fe_wait) last_fe_wait = cycles;
        replays += top.trace_replay;
        smc_restarts += top.trace_smc;
        if ((top.trace_replay || top.trace_smc || top.trace_pw) && std::getenv("FES_I386_VERBOSE"))
            std::fprintf(stderr, "  cycle %llu %s eip %x cs.base %x%s\n", (unsigned long long)cycles,
                         top.trace_pw ? "a/d store" : top.trace_smc ? "smc restart" : "replay", unsigned(top.arch_eip),
                         unsigned(top.arch_base[fes_i386::SEG_CS]), top.trace_pw ? (" at " + hex(top.trace_pw_addr)).c_str() : "");
        // Port 0, then MMIO: this edge's responses, and the command taken.
        port0.drive(top, ticks++);
        top.mmio_rvalid = 0;
        top.mmio_rdata = uint32_t(cycles * 0x9e3779b9u);
        if (mmio_pending) {
            if (mmio.ready()) {
                top.mmio_rvalid = 1;
                top.mmio_rdata = mmio_value;
                mmio_pending = false;
            } else {
                mmio.tick();
            }
        }
        top.mmio_ready = !mmio_pending && (!mmio.random || (*mmio.random)() % 4 != 0);
        if (top.mmio_valid && top.mmio_ready) {
            const uint32_t dword = uint32_t(top.mmio_address) << 2;
            if (top.mmio_write) {
                for (unsigned k = 0; k < 4; ++k)
                    if (top.mmio_byteenable >> k & 1) {
                        const uint8_t value = uint8_t(top.mmio_wdata >> (8 * k));
                        mmio_byte(dword + k) = value;
                        const MmioAccess write{true, dword + k, value, step};
                        if (mmio_stores.empty() || !(mmio_stores.front() == write)) ++mmio_wrong;
                        else mmio_stores.pop_front();
                        mmio_log.push_back(write);
                    }
            } else {
                mmio_value = 0;
                for (unsigned k = 0; k < 4; ++k) {
                    const uint8_t value = top.mmio_byteenable >> k & 1 ? device_read(dword + k, mmio_byte(dword + k)) : 0xee;
                    if (!(top.mmio_byteenable >> k & 1)) continue;
                    mmio_log.push_back({false, dword + k, value, step});
                    if (!mmio_stores.empty() && mmio_stores.front().step < step) ++mmio_early;
                    mmio_value |= uint32_t(value) << (8 * k);
                }
                mmio_pending = true;
                mmio.request();
            }
        }
        // The I/O port: a request completes after its latency, counted from
        // the cycle it rises, the access made on this side's I/O space then,
        // with io_ack (and IN's data) on this edge. The request must hold its
        // port, size and data until then. Otherwise io_rdata is garbage.
        top.io_ack = 0;
        top.io_rdata = uint32_t(cycles * 0x9e3779b9u);
        if (top.io_req) {
            const IoAccess now{bool(top.io_write), uint16_t(top.io_port), 1u << top.io_size, top.io_wdata};
            if (!io_waiting) {
                io_waiting = true;
                io_request = now;
                port.request();
            } else {
                port.tick();
                if (now != io_request) ++io_unstable;
            }
            if (port.ready()) {
                io_waiting = false;
                if (now.write) {
                    io.out(now.port, now.length, now.data);
                    // Ports F0h and F1h: the AT board's coprocessor
                    // controls, by byte, which the machine decodes without
                    // claiming the cycle (pc386_at_core).
                    for (unsigned n = 0; n < now.length; ++n) {
                        if (now.port + n == 0xf0) top.x87_f0 = 1;
                        if (now.port + n == 0xf1) top.x87_f1 = 1;
                    }
                } else
                    top.io_rdata = io.in(now.port, now.length);
                top.io_ack = 1;
            }
        } else {
            io_waiting = false;
        }
        // The interrupt lines, and INTA as the I/O port completes an access:
        // the PIC returns its vector, and drops INTR, on the acknowledging
        // edge.
        top.intr = pic.intr;
        top.nmi = pic.nmi;
        pic.nmi = false;  // a pulse of one cycle, so the next is an edge too
        top.inta_ack = 0;
        top.inta_vector = uint8_t(cycles * 0x9du);
        if (top.inta_req) {
            if (!inta_waiting) {
                inta_waiting = true;
                inta.request();
            } else {
                inta.tick();
            }
            if (inta.ready()) {
                inta_waiting = false;
                top.inta_vector = pic.acknowledge();
                top.inta_ack = 1;
            }
        } else {
            inta_waiting = false;
        }
        top.dma_valid = dma_valid;
        top.dma_write = dma_write;
        top.dma_address = dma_address;
        top.dma_wdata = dma_wdata;
        top.flush_request = flush;
        top.clk = 1;
        top.eval();
        if (top.dma_done) {
            dma_result = top.dma_rdata;
            dma_valid = false;
            if (dma_write) dma_landed = dma_address;
        }
        if (top.flush_done) flush = false;
        // The retiring store, as the stores' view of memory.
        if (store && std::getenv("FES_I386_VERBOSE"))
            std::fprintf(stderr, "  write %x mask %02x data %016llx\n", waddr, wmask, (unsigned long long)wdata);
        if (store) {
            for (int i = 0; i < 8; ++i) {
                if (!(wmask >> i & 1)) continue;
                const uint32_t lin = waddr + i;
                const uint32_t at = store_physical(lin, ((lin ^ waddr) >> 12) ? wpg1 : wpg0);
                if (window && in_window(at)) mmio_stores.push_back({true, at, uint8_t(wdata >> (8 * i)), step});
                if (at < RAM_BYTES && !(window && (in_rom(at) || in_hole(at)))) ram[at] = uint8_t(wdata >> (8 * i));
                step_writes.insert(at);
                step_first_write_values.emplace(at, uint8_t(wdata >> (8 * i)));
                written.insert(at);
            }
        }
        // The walker's A/D store: memory, not a retirement's write.
        if (pw)
            for (unsigned k = 0; k < 4; ++k) {
                const uint32_t at = pw_addr + k;
                if (at < RAM_BYTES && !(window && (in_rom(at) || in_hole(at) || in_window(at)))) {
                    ram[at] = uint8_t(pw_data >> (8 * k));
                    written.insert(at);
                }
            }
        if (top.trace_retire && !top.trace_exception && !stale) {
            const uint32_t end = current + (length ? length(current) : 15u);
            uint32_t first_stale = 0;
            if (fetched_stores.executed(current, end, first_stale)) stale = first_stale;
        }
        ++cycles;
        if (clear_f0) top.x87_f0 = 0;
        if (clear_f1) top.x87_f1 = 0;
    }

    enum class Event { Retired, Unimplemented, Shutdown, Timeout };
    int event_cycles = EVENT_CYCLES;  // GOVERNED_EVENT_CYCLES under a preset

    // Run until the next retirement, an exception's or interrupt's delivery
    // included (trace_exception), or stop. In HLT the RTL runs on only while
    // an interrupt line is up, which may wake it, or once it has taken INTR
    // (its INTA drops the line before the delivery starts). tick, if given,
    // runs before each cycle.
    Event next(const std::function<void()> &tick = {}, RepProgress *rep_progress = nullptr) {
        step_writes.clear();
        step_first_write_values.clear();
        io.log.clear();
        const uint64_t acks = pic.acks;
        NoProgressWatchdog watchdog(event_cycles, rep_progress ? rep_progress->remaining : 0);
        while (!watchdog.expired()) {
            if (top.trace_unimplemented || top.shutdown || (top.trace_halt && !pic.intr && !pic.nmi && pic.acks == acks))
                break;
            if (tick) tick();
            clock();
            if (top.trace_retire) return Event::Retired;
            watchdog.tick(rep_progress && rep_progress->observe(top.arch_gpr[fes_i386::REG_ECX]));
        }
        if (top.trace_unimplemented) return Event::Unimplemented;
        if (top.shutdown) return Event::Shutdown;
        return Event::Timeout;
    }

    bool stopped() const { return top.trace_halt; }

    // The 387's state, which the CPU reports through arch_x87_* and the
    // oracle's accessor gives the same way (i386_oracle.h X87State). The
    // registers are eight 80-bit words, little-endian in 32-bit lanes.
    fes_i386::X87State x87_state() const {
        fes_i386::X87State s;
        s.control = uint16_t(top.arch_x87_cw);
        s.status = uint16_t(top.arch_x87_sw);
        s.tag = uint16_t(top.arch_x87_tw);
        s.opcode = uint16_t(top.arch_x87_opcode);
        s.pointers.ip = top.arch_x87_ip;
        s.pointers.dp = top.arch_x87_dp;
        s.pointers.cs = uint16_t(top.arch_x87_cs);
        s.pointers.ds = uint16_t(top.arch_x87_ds);
        for (int n = 0; n < 8; ++n) {
            uint64_t significand = 0;
            uint16_t sign_exponent = 0;
            for (int b = 0; b < 10; ++b) {
                const unsigned bit = 80 * unsigned(n) + 8 * unsigned(b);
                uint64_t lane = top.arch_x87_regs[bit / 32];
                if (bit % 32 > 24) lane |= uint64_t(top.arch_x87_regs[bit / 32 + 1]) << 32;
                const uint8_t byte = uint8_t(lane >> (bit % 32));
                if (b < 8) significand |= uint64_t(byte) << (8 * b);
                else sign_exponent |= uint16_t(uint16_t(byte) << (8 * (b - 8)));
            }
            s.r[n] = {significand, sign_exponent};
        }
        return s;
    }
    // The unit works on past the instruction that started it, as a 387 does
    // with BUSY# still active. A caller may wait for it once its program has
    // halted, where the extra cycles cannot run another instruction.
    void settle_x87() {
        // Slice 3's arithmetic runs up to four passes of the one multiplier,
        // four clocks apiece, so the wait is longer than slice 2's forms
        // needed; running out would compare a state in flight.
        for (int n = 0; n < 512 && top.trace_x87_busy; ++n) clock();
    }

    State state() const {
        State s;
        for (int n = 0; n < 8; ++n) s.gpr[n] = top.arch_gpr[n];
        s.eflags = top.arch_eflags & eflags_comparison_mask();
        s.cr0 = top.arch_cr0;
        s.cr2 = top.arch_cr2;
        s.cr3 = top.arch_cr3;
        for (int n = 0; n < 4; ++n) s.dr[n] = top.arch_dr[n];
        s.dr6 = top.arch_dr6;
        s.dr7 = top.arch_dr7;
        s.gdtr = {top.arch_gdtr_base, uint16_t(top.arch_gdtr_limit)};
        s.idtr = {top.arch_idtr_base, uint16_t(top.arch_idtr_limit)};
        s.ldtr = {uint16_t(top.arch_ldtr_sel), top.arch_ldtr_base, top.arch_ldtr_limit, uint16_t(top.arch_ldtr_ar),
                  bool(top.arch_ldtr_valid)};
        s.tr = {uint16_t(top.arch_tr_sel), top.arch_tr_base, top.arch_tr_limit, uint16_t(top.arch_tr_ar), true};
        s.eip = top.arch_eip;
        s.cpl = top.arch_cpl;
        for (int n = 0; n < 6; ++n) {
            s.seg[n].selector = get16(top.arch_sel, n);
            s.seg[n].base = top.arch_base[n];
            s.seg[n].limit = top.arch_limit[n];
            s.seg[n].ar = get16(top.arch_ar, n);
            // Bochs's cache is invalid only after a null selector's load,
            // which leaves P clear.
            s.seg[n].valid = (s.seg[n].ar & 0x80) != 0;
        }
        return s;
    }

private:
    bool quiet = false;         // nothing has run since the last quiesce
    bool io_waiting = false;    // an I/O request is waiting for its ack
    IoAccess io_request;        // ... as it was when it rose
    bool inta_waiting = false;  // an INTA is waiting for the PIC
    bool mmio_pending = false;  // an MMIO read the device has taken, not yet answered
    uint32_t mmio_value = 0;

    uint8_t &mmio_byte(uint32_t address) {
        const bool frame = ems_frame && address >= 0xe0000u && address < 0xf0000u;
        if (!frame && (!window || !in_window(address)))
            throw std::runtime_error("MMIO access outside the window: " + hex(address));
        return ddr[address];
    }

    template <typename W> static void set16(W &wide, int n, uint16_t value) {
        uint32_t &word = wide[n / 2];
        const int shift = 16 * (n % 2);
        word = (word & ~(0xffffu << shift)) | (uint32_t(value) << shift);
    }
    template <typename W> static uint16_t get16(const W &wide, int n) { return uint16_t(wide[n / 2] >> (16 * (n % 2))); }
};

bool reset_store_regression(Rtl &rtl) {
    State state;
    for (int n = 0; n < 6; ++n) state.seg[n] = fes_i386::real_mode_segment(0);
    state.gpr[fes_i386::REG_EAX] = 0x5aa5;
    state.gpr[fes_i386::REG_EBX] = 0x100;

    const std::array<uint8_t, 3> code = {0x89, 0x07, 0xf4};  // MOV [BX+DI], AX; HLT
    for (uint32_t i = 0; i < code.size(); ++i) rtl.poke(i, code[i]);
    rtl.poke(0x100, 0x12);
    rtl.poke(0x101, 0x34);
    rtl.start(state);

    bool pending = false;
    for (int n = 0; n < EVENT_CYCLES; ++n) {
        rtl.top.clk = 0;
        rtl.top.eval();
        if (rtl.top.trace_store) {
            pending = rtl.top.trace_store_addr == 0x100 && rtl.top.trace_store_mask == 0x03;
            break;
        }
        rtl.clock();
    }
    if (!pending) return false;

    rtl.top.reset = 1;
    rtl.top.clk = 0;
    rtl.top.eval();
    const bool write_on_reset = rtl.top.trace_store;
    rtl.clock();
    // Nor does it reach DDR once the write buffer has drained.
    rtl.quiesce();
    return !write_on_reset && rtl.ram[0x100] == 0x12 && rtl.ram[0x101] == 0x34 && rtl.ddr[0x100] == 0x12
           && rtl.ddr[0x101] == 0x34 && rtl.step_writes.empty();
}

// ---- Divergences -------------------------------------------------------------------

// Opcodes with a ModRM byte (as scripts/test_fes_i386_vectors.py's MODRM_ONE
// and MODRM_TWO), and the ones whose MOO stems carry the reg field.
bool modrm_one(uint8_t op) {
    if (op < 0x40) return (op & 7) < 4;
    switch (op) {
    case 0x62: case 0x63: case 0x69: case 0x6b: case 0xc0: case 0xc1: case 0xc4: case 0xc5: case 0xc6: case 0xc7:
    case 0xf6: case 0xf7: case 0xfe: case 0xff:
        return true;
    default:
        return (op >= 0x80 && op < 0x90) || (op >= 0xd0 && op < 0xd4) || (op >= 0xd8 && op < 0xe0);
    }
}
bool modrm_two(uint8_t op) {
    return op <= 0x03 || (op >= 0x20 && op <= 0x26) || (op >= 0x90 && op < 0xa0) || op == 0xa3 || op == 0xa4
        || op == 0xa5 || op == 0xab || op == 0xac || op == 0xad || op == 0xaf || (op >= 0xb2 && op < 0xb8)
        || (op >= 0xba && op < 0xc0);
}
bool grouped(bool two, uint8_t op) {
    if (two) return op == 0xba;
    return (op >= 0x80 && op <= 0x83) || op == 0xc0 || op == 0xc1 || (op >= 0xd0 && op <= 0xd3) || op == 0xf6
        || op == 0xf7 || op == 0xfe || op == 0xff;
}
bool is_prefix(uint8_t b) {
    switch (b) {
    case 0x26: case 0x2e: case 0x36: case 0x3e: case 0x64: case 0x65: case 0x66: case 0x67: case 0xf0: case 0xf2:
    case 0xf3:
        return true;
    default:
        return false;
    }
}

// The instruction's MOO stem without 66h/67h ("C0.4", "0FA4") and the
// predicates divergence entries scope by.
struct Facts {
    std::string stem;
    std::set<std::string> predicates;
};

// Whether the 386EX raises #DE for IDIV of the 2n-bit dividend d by the
// n-bit divisor m (fes_i386_muldiv): it divides a negative dividend's one's
// complement by the divisor's magnitude, a bit per step with no bit out at
// the top, and checks the quotient, with the one more the complement owes,
// for its sign's range. An overflowing dividend leaves a garbage quotient.
bool idiv386_faults(uint64_t d, uint32_t m, unsigned n) {
    const uint64_t mask = n == 32 ? 0xffffffffull : (1ull << n) - 1;
    const bool dn = d >> (2 * n - 1) & 1, mn = m >> (n - 1) & 1;
    const uint64_t am = mn ? (0 - uint64_t(m)) & mask : m;
    const uint64_t a = dn ? ~d : d;
    uint64_t r = a >> n & mask, lo = a & mask, q = 0;
    for (unsigned i = 0; i < n; ++i) {
        r = ((r << 1) | (lo >> (n - 1) & 1)) & mask;
        lo = (lo << 1) & mask;
        const bool big = r >= am;
        q = (q << 1) | big;
        if (big) r = (r - am) & mask;
    }
    if (dn && ((r + 1) & mask) == am) ++q;
    const uint64_t half = 1ull << (n - 1);
    return am == 0 || (dn != mn ? q > half : q >= half);
}

// Whether the quotient of IDIV is outside the signed range (or the divisor
// zero), as the 386 manual and the oracle have it.
bool idiv_overflows(uint64_t d, uint32_t m, unsigned n) {
    const uint64_t mask = n == 32 ? 0xffffffffull : (1ull << n) - 1;
    if ((m & mask) == 0) return true;
    const int64_t dividend = n == 32 ? int64_t(d) : int64_t(d << (64 - 2 * n)) >> (64 - 2 * n);
    const int64_t divisor = int64_t(uint64_t(m) << (64 - n)) >> (64 - n);
    if (n == 32 && dividend == INT64_MIN && divisor == -1) return true;
    const int64_t q = dividend / divisor;
    return q < -int64_t(1ull << (n - 1)) || q >= int64_t(1ull << (n - 1));
}

// The memory operand's linear address for the ModRM at code[at] (real mode,
// the 386EX's scaled base for an invalid SIB included); seg is the override
// or -1.
uint32_t modrm_linear(const uint8_t *code, unsigned at, bool as32, int seg, const State &s) {
    const uint8_t modrm = code[at];
    const unsigned mod = modrm >> 6, rm = modrm & 7;
    uint32_t offset = 0;
    bool stack = false;
    unsigned end = at + 1;
    if (as32) {
        int base = int(rm), index = -1;
        unsigned scale = 0;
        if (rm == 4) {
            const uint8_t sib = code[end++];
            scale = sib >> 6;
            index = (sib >> 3) & 7;
            base = sib & 7;
            if (index == 4) index = -1;
            if (base == 5 && mod == 0) base = -1;
        } else if (rm == 5 && mod == 0) {
            base = -1;
        }
        int32_t disp = 0;
        if (base == -1 || mod == 2) {
            std::memcpy(&disp, code + end, 4);
        } else if (mod == 1) {
            disp = int8_t(code[end]);
        }
        offset = uint32_t(disp);
        if (base >= 0) offset += s.gpr[base] * (index < 0 && rm == 4 ? 1u << scale : 1u);
        if (index >= 0) offset += s.gpr[index] << scale;
        stack = base == 4 || base == 5;
    } else {
        static const int bases[8][2] = {{3, 6}, {3, 7}, {5, 6}, {5, 7}, {6, -1}, {7, -1}, {5, -1}, {3, -1}};
        uint32_t disp = 0;
        int b0 = bases[rm][0], b1 = bases[rm][1];
        if (mod == 0 && rm == 6) {
            b0 = -1;
            disp = code[end] | uint32_t(code[end + 1]) << 8;
        } else if (mod == 1) {
            disp = uint32_t(int32_t(int8_t(code[end])));
        } else if (mod == 2) {
            disp = code[end] | uint32_t(code[end + 1]) << 8;
        }
        offset = disp;
        if (b0 >= 0) offset += s.gpr[b0];
        if (b1 >= 0) offset += s.gpr[b1];
        offset &= 0xffff;
        stack = b0 == 5;
    }
    const int segment = seg >= 0 ? seg : stack ? fes_i386::SEG_SS : fes_i386::SEG_DS;
    return s.seg[segment].base + offset;
}

Facts facts(const uint8_t *code, bool code32, const State &before, int vector, OracleBus &bus) {
    const uint32_t ecx = before.gpr[fes_i386::REG_ECX];
    Facts f;
    unsigned i = 0;
    bool os32 = code32, as32 = code32;
    int seg = -1;
    while (i < 15 && is_prefix(code[i])) {
        static const int overrides[8] = {fes_i386::SEG_ES, fes_i386::SEG_CS, fes_i386::SEG_SS, fes_i386::SEG_DS};
        if (code[i] == 0x66) os32 = !code32;
        if (code[i] == 0x67) as32 = !code32;
        if ((code[i] & 0xe7) == 0x26) seg = overrides[(code[i] >> 3) & 3];
        if (code[i] == 0x64) seg = fes_i386::SEG_FS;
        if (code[i] == 0x65) seg = fes_i386::SEG_GS;
        ++i;
    }
    const bool two = code[i] == 0x0f;
    const uint8_t op = two ? code[i + 1] : code[i];
    unsigned at = i + (two ? 2 : 1);
    char text[16];
    std::snprintf(text, sizeof text, two ? "0F%02X" : "%02X", op);
    f.stem = text;
    if (os32) f.predicates.insert("opsize32");
    if (two ? modrm_two(op) : modrm_one(op)) {
        const uint8_t modrm = code[at];
        const unsigned mod = modrm >> 6, rm = modrm & 7;
        if (grouped(two, op)) f.stem += "." + std::to_string((modrm >> 3) & 7);
        unsigned end = at + 1;
        if (mod != 3 && as32) {
            if (rm == 4) {
                const uint8_t sib = code[end++];
                if (((sib >> 3) & 7) == 4 && (sib >> 6)) f.predicates.insert("invalid-sib");
                if (mod == 0 && (sib & 7) == 5) end += 4;
            }
            end += mod == 0 ? (rm == 5 ? 4 : 0) : mod == 1 ? 1 : 4;
        } else if (mod != 3) {
            end += mod == 0 ? (rm == 6 ? 2 : 0) : mod == 1 ? 1 : 2;
        }
        int count = -1;
        if (!two && (op == 0xd0 || op == 0xd1)) count = 1;
        else if ((!two && (op == 0xd2 || op == 0xd3)) || (two && (op == 0xa5 || op == 0xad))) count = ecx & 0x1f;
        else if ((!two && (op == 0xc0 || op == 0xc1)) || (two && (op == 0xa4 || op == 0xac))) count = code[end] & 0x1f;
        if (count >= 0) {
            const int width = !two && (op == 0xc0 || op == 0xd0 || op == 0xd2) ? 8 : os32 ? 32 : 16;
            if (count > 0) f.predicates.insert("count>0");
            if (count > 1) f.predicates.insert("count>1");
            if (count >= width) f.predicates.insert("count>=width");
            if (count > width) f.predicates.insert("count>width");
        }
        // IDIV whose quotient overflows, which the 386EX's check lets through.
        if (!two && (op == 0xf6 || op == 0xf7) && ((modrm >> 3) & 7) == 7) {
            const unsigned n = op == 0xf6 ? 8 : os32 ? 32 : 16;
            uint32_t m = 0;
            if (mod == 3) {
                m = n == 8 ? before.gpr[rm & 3] >> (rm & 4 ? 8 : 0) : before.gpr[rm];
            } else {
                const uint32_t linear = modrm_linear(code, at, as32, seg, before);
                for (unsigned k = 0; k < n / 8; ++k)
                    m |= uint32_t(linear + k < RAM_BYTES ? bus.ram[linear + k] : 0xff) << (8 * k);
            }
            m &= n == 32 ? ~0u : (1u << n) - 1;
            const uint32_t eax = before.gpr[fes_i386::REG_EAX], edx = before.gpr[fes_i386::REG_EDX];
            const uint64_t d = n == 8 ? eax & 0xffff : n == 16 ? (edx & 0xffff) << 16 | (eax & 0xffff)
                                                             : uint64_t(edx) << 32 | eax;
            if (idiv_overflows(d, m, n) && !idiv386_faults(d, m, n)) f.predicates.insert("idiv-unchecked-overflow");
        }
    } else if (!two && (op == 0xd4 || op == 0xd5) && code[at] == 0) {
        f.predicates.insert("imm8=0");
    }
    // PUSHA's or POPA's eight slots wrap the 16-bit stack misaligned, so one
    // straddles FFFFh.
    if (!two && (op == 0x60 || op == 0x61) && !(before.seg[fes_i386::SEG_SS].ar & 0x4000)) {
        const uint32_t size = os32 ? 4 : 2, sp = before.gpr[fes_i386::REG_ESP] & 0xffff;
        const uint32_t start = op == 0x60 ? (sp - 8 * size) & 0xffff : sp;
        if (start + 8 * size > 0x10000 && start % size) f.predicates.insert("slot-straddles-wrap");
    }
    // The frame of the exception or interrupt the step takes (vector), its
    // three words below ESP, overlaps the vector's entry.
    if (vector >= 0) {
        const auto &ss = before.seg[fes_i386::SEG_SS];
        const uint32_t esp = before.gpr[fes_i386::REG_ESP];
        for (uint32_t k = 1; k <= 6; ++k) {
            const uint32_t at = ss.base + ((ss.ar & 0x4000) ? esp - k : (esp - k) & 0xffff);
            if (at >= uint32_t(vector) * 4 && at < uint32_t(vector) * 4 + 4) f.predicates.insert("frame-over-vector");
        }
    }
    return f;
}

std::vector<std::string> split(const std::string &text, char by) {
    std::vector<std::string> out;
    std::string item;
    std::istringstream input(text);
    while (std::getline(input, item, by))
        if (!item.empty()) out.push_back(item);
    return out;
}

struct Entry {
    std::string id;
    bool corpus;  // follow
    std::set<std::string> stems;  // empty: any
    std::vector<std::string> when;
    std::vector<std::string> fields;
};

std::vector<Entry> load_entries(const char *path) {
    std::vector<Entry> entries;
    if (!path) return entries;
    std::ifstream input(path);
    if (!input) throw std::runtime_error(std::string("cannot read ") + path);
    std::string line;
    while (std::getline(input, line)) {
        std::istringstream words(line);
        std::string id, follow, stems, when, fields;
        if (!(words >> id >> follow >> stems >> when >> fields)) continue;
        Entry e;
        e.id = id;
        e.corpus = follow == "corpus";
        if (stems != "*")
            for (auto &s : split(stems, ',')) e.stems.insert(s);
        if (when != "-") e.when = split(when, ',');
        e.fields = split(fields, ',');
        entries.push_back(e);
    }
    return entries;
}

// Fields some divergence leaves to one side, at one retirement or for a run.
// stack_flags: flags in the FLAGS image an exception's delivery pushes.
struct Fields {
    bool all = false;
    uint32_t eflags = 0, stack_flags = 0;
    std::set<std::string> registers;

    void add(const std::string &field) {
        static const std::map<std::string, int> flags = {{"CF", 0}, {"PF", 2}, {"AF", 4}, {"ZF", 6}, {"SF", 7},
                                                         {"TF", 8}, {"IF", 9}, {"DF", 10}, {"OF", 11}};
        if (field == "*") {
            all = true;
        } else if (field.rfind("eflags.", 0) == 0) {
            auto it = flags.find(field.substr(7));
            eflags |= it != flags.end() ? 1u << it->second : 0;
        } else if (field.rfind("stack.flags.", 0) == 0) {
            auto it = flags.find(field.substr(12));
            stack_flags |= it != flags.end() ? 1u << it->second : 0;
        } else if (field.rfind("stack.", 0) != 0) {
            registers.insert(field);  // a register, "ram", "unlisted-write" or "exception"
        }
    }
    bool has(const std::string &name) const { return all || registers.count(name); }
    bool empty() const { return !all && !eflags && !stack_flags && registers.empty(); }
};

// ---- Comparison ----------------------------------------------------------------------

const char *const GPR_NAMES[8] = {"eax", "ecx", "edx", "ebx", "esp", "ebp", "esi", "edi"};
const char *const SEG_NAMES[6] = {"es", "cs", "ss", "ds", "fs", "gs"};

struct Mismatches {
    std::vector<std::string> items;
    void add(const std::string &field, uint64_t expected, uint64_t actual) {
        items.push_back(field + " " + hex(expected) + " " + hex(actual));
    }
};

void Rtl::check_memory(Mismatches &out) {
    quiesce();
    unsigned reported = 0;
    for (uint32_t address : written)
        if (address < RAM_BYTES && ddr[address] != ram[address] && reported++ < 4)
            out.add("ddr." + hex(address), ram[address], ddr[address]);
}

// After a run that halted: DDR holds the retired stores, and the RTL made
// exactly the oracle's MMIO accesses.
void end_run(OracleBus &bus, Rtl &rtl, bool halted, Mismatches &out) {
    (void)bus;
    rtl.check_memory(out);
    if (!halted || !out.items.empty()) return;
    if (!rtl.mmio_stores.empty()) out.add("mmio-stores-left", 0, rtl.mmio_stores.size());
    if (rtl.mmio_wrong) out.add("mmio-wrong-writes", 0, rtl.mmio_wrong);
}

// The MMIO window for a run, on both sides.
void set_window(fes_i386::Oracle &oracle, OracleBus &bus, Rtl &rtl, bool on) {
    rtl.quiesce();
    if (bus.mmio_window != on) oracle.invalidate(MMIO_LO, window_top() - MMIO_LO);
    bus.mmio_window = on;
    rtl.set_window(on);
    bus.mmio_log.clear();
}
// Code at linear address a stays 16 bytes clear of the window.
bool clear_of_window(uint32_t a) { return a + 16 <= MMIO_LO || a >= window_top() + 16; }

// The CR0 bits the CPU holds and Bochs agrees on: PE, MP, EM, TS and PG.
// Bochs's 387 forces ET (a known limit), and the bits Bochs's 386 reads as
// ones are left as a state loads them (the corpus's 386EX reads bit 16 as 0).
constexpr uint32_t CR0_MASK = 0x8000000fu;
constexpr uint32_t CR0_486_MASK = 0xe005003fu;
uint32_t cr0_comparison_mask() { return i486 ? CR0_486_MASK : CR0_MASK; }

// RTL against the oracle, leaving out skip's fields.
void compare(const State &want, const State &got, const Fields &skip, const std::string &at, Mismatches &out) {
    if (skip.all) return;
    if (!skip.has("eip") && want.eip != got.eip) out.add(at + "eip", want.eip, got.eip);
    const uint32_t cr0_mask = cr0_comparison_mask();
    if ((want.cr0 ^ got.cr0) & cr0_mask) out.add(at + "cr0", want.cr0 & cr0_mask, got.cr0 & cr0_mask);
    // The CPL, in protected mode (real mode's is 0 on both sides).
    if ((want.cr0 & 1) && want.cpl != got.cpl) out.add(at + "cpl", want.cpl, got.cpl);
    // LDTR and TR, with their caches; LDTR's valid bit (a null LLDT clears
    // it, keeping the rest). TR's matters only to a task switch, not built.
    for (const auto &[name, w, g] : {std::tuple{"ldtr", &want.ldtr, &got.ldtr}, std::tuple{"tr", &want.tr, &got.tr}}) {
        if (w->selector != g->selector) out.add(at + name, w->selector, g->selector);
        if (w->base != g->base) out.add(at + name + ".base", w->base, g->base);
        if (w->limit != g->limit) out.add(at + name + ".limit", w->limit, g->limit);
        if (w->ar != g->ar) out.add(at + name + ".ar", w->ar, g->ar);
        if (w == &want.ldtr && w->valid != g->valid) out.add(at + name + ".valid", w->valid, g->valid);
    }
    if (want.cr2 != got.cr2) out.add(at + "cr2", want.cr2, got.cr2);
    if (want.cr3 != got.cr3) out.add(at + "cr3", want.cr3, got.cr3);
    // The debug registers (DR6's fixed bits as the 386 reads them).
    for (int n = 0; n < 4; ++n)
        if (want.dr[n] != got.dr[n]) out.add(at + "dr" + std::to_string(n), want.dr[n], got.dr[n]);
    if (want.dr6 != got.dr6) out.add(at + "dr6", want.dr6, got.dr6);
    if (want.dr7 != got.dr7) out.add(at + "dr7", want.dr7, got.dr7);
    if (want.gdtr.base != got.gdtr.base || want.gdtr.limit != got.gdtr.limit)
        out.add(at + "gdtr", uint64_t(want.gdtr.base) << 16 | want.gdtr.limit, uint64_t(got.gdtr.base) << 16 | got.gdtr.limit);
    if (want.idtr.base != got.idtr.base || want.idtr.limit != got.idtr.limit)
        out.add(at + "idtr", uint64_t(want.idtr.base) << 16 | want.idtr.limit, uint64_t(got.idtr.base) << 16 | got.idtr.limit);
    for (int n = 0; n < 8; ++n)
        if (!skip.has(GPR_NAMES[n]) && want.gpr[n] != got.gpr[n]) out.add(at + GPR_NAMES[n], want.gpr[n], got.gpr[n]);
    const uint32_t mask = eflags_comparison_mask() & ~skip.eflags;
    if ((want.eflags & mask) != (got.eflags & mask)) out.add(at + "eflags", want.eflags & mask, got.eflags & mask);
    for (int n = 0; n < 6; ++n) {
        if (skip.has(SEG_NAMES[n])) continue;
        const auto &w = want.seg[n], &g = got.seg[n];
        const std::string name = at + SEG_NAMES[n];
        if (w.selector != g.selector) out.add(name, w.selector, g.selector);
        if (w.base != g.base) out.add(name + ".base", w.base, g.base);
        if (w.limit != g.limit) out.add(name + ".limit", w.limit, g.limit);
        if (w.ar != g.ar) out.add(name + ".ar", w.ar, g.ar);
    }
}

// The oracle takes the RTL's values of fields that follow the corpus.
void adopt(State &oracle_state, const State &rtl, const Fields &fields) {
    if (fields.all) {
        for (int n = 0; n < 8; ++n) oracle_state.gpr[n] = rtl.gpr[n];
        const uint32_t mask = eflags_comparison_mask();
        oracle_state.eflags = (oracle_state.eflags & ~mask) | (rtl.eflags & mask);
        oracle_state.eip = rtl.eip;
        // A segment whose cache agrees keeps the oracle's valid bit: the
        // RTL's state gives valid from P, which a data segment an outer
        // return nulled keeps set (selector 0, the cache kept).
        for (int n = 0; n < 6; ++n) {
            const fes_i386::Segment &o = oracle_state.seg[n], &r = rtl.seg[n];
            const bool same = o.selector == r.selector && o.base == r.base && o.limit == r.limit && o.ar == r.ar;
            const bool valid = same ? o.valid : r.valid;
            oracle_state.seg[n] = r;
            oracle_state.seg[n].valid = valid;
        }
        return;
    }
    oracle_state.eflags = (oracle_state.eflags & ~fields.eflags) | (rtl.eflags & fields.eflags);
    for (int n = 0; n < 8; ++n)
        if (fields.has(GPR_NAMES[n])) oracle_state.gpr[n] = rtl.gpr[n];
}

// ---- One lockstep run ---------------------------------------------------------------

// Whether a read may meet the store before it in D's store-to-load check:
// with one write and one read (several are other uops' than the two that
// meet in D), a byte of each with the same address bits 11:0.
bool store_meets(const std::vector<fes_i386::Access> &writes, const std::vector<fes_i386::Access> &reads) {
    if (writes.size() != 1 || reads.size() != 1) return false;
    for (unsigned k = 0; k < writes[0].length; ++k)
        for (unsigned i = 0; i < reads[0].length; ++i)
            if (((writes[0].physical + k) & 0xfff) == ((reads[0].physical + i) & 0xfff)) return true;
    return false;
}

struct Summary {
    uint64_t runs = 0, passed = 0, failed = 0, retirements = 0, cycles = 0, halts = 0, limits = 0;
    uint64_t interrupts = 0;  // corpus runs that took a software interrupt, then halted in its handler
    uint64_t external_interrupts = 0, nmis = 0;  // INTRs and NMIs delivered
    uint64_t rep_interrupts = 0;  // ... of them between a REP string's elements
    // Runs that delivered an exception: in the corpus, then halted in its
    // handler; in random programs, stopped there. shutdowns: stopped at a
    // fault in a double fault's delivery, on both sides; nested: steps that
    // delivered a fault raised in a delivery (a double fault among them).
    uint64_t faults = 0, shutdowns = 0, nested = 0;
    uint64_t trace_hash = 1469598103934665603ull;
    std::map<int, uint64_t> fault_vectors;
    std::map<std::string, uint64_t> divergences;  // retirements an entry left to the corpus
    // The level-4 random programs' 486 forms (count_i486_form): each form's
    // retirements and faults, CPUID by leaf, AC toggled by POPFD, #AC and the
    // CPL-0 writes WP stops. Printed only against the level-4 oracle.
    std::map<std::string, uint64_t> i486_forms;
    // Cycles from one retirement to the next, by what retired: after a
    // branch, taken or not; otherwise an instruction with more than one
    // prefix (each but the last costs Q a cycle), an LEA, a selector read
    // (MOV r/m, Sreg); after a shift or rotate, an instruction that consumes
    // the flags (D holds it a cycle) or one that does not; or any other.
    // An instruction with a memory operand is an address one (as LEA, its
    // address may wait in D) unless it reads memory right after an
    // instruction that writes it, or closely follows a segment load (it
    // waits for the base). A read right after a store is store_load when,
    // by the oracle, the instruction makes one read and the store one write,
    // and a byte of each agrees in address bits 11:0 (store_meets): D holds
    // it at least a cycle. Any other read after a store is store_other: D
    // may let it follow directly. A push or
    // pop right after one is stack_stack: one cycle, as its ESP is early
    // from AG. Left out: CALL rel, r/m and ptr, PUSH and POP r/m and RETF
    // (several uops), LEAVE (on a 16-bit stack it waits for ESP's high
    // half), PUSH and POP of (E)SP, which read ESP as data, and anything
    // after POP (E)SP or POPA, which load ESP (POPAD's high word). An
    // exception's delivery is no instruction: neither it nor the handler's
    // first is counted. XCHG of registers, three uops, is several, and so is
    // a multiply or divide, which freezes D to WB while it works, and any
    // retirement that waited for one (the uop in WB waits too). Any
    // instruction within five after a string is after_string: one that reads
    // ESI, EDI or ECX waits in D until the string's last element retires.
    // IN and OUT wait in WB for their access, so are several; the instruction
    // after an I/O one (a string's included) is after_io: it waits in D until
    // that retires. Any retirement within 16 cycles of a wait for memory (a
    // cache miss, an uncached access, a full write buffer) is memory's.
    // Any other instruction right after a push or pop is after_stack: it
    // waits in D if it reads ESP. Any other after a store, not after a shift,
    // is after_store: one cycle, as D's store hold must not catch it. A store
    // counts only as an instruction's last uop, which XCHG's and POP m's are
    // not. A retirement the CPU restarted for self-modifying code since the
    // last is smc's, before any other. One D had to wait for from the front
    // end, after memory's, is fetch's.
    std::map<uint64_t, uint64_t> gap_sequential, gap_prefixed, gap_lea, gap_selector, gap_after_taken,
        gap_after_not_taken, gap_shift_consumer, gap_after_shift, gap_store_load, gap_store_other, gap_after_store,
        gap_address, gap_after_segment, gap_after_stack, gap_stack_stack, gap_several, gap_after_string,
        gap_after_io, gap_memory, gap_smc, gap_fetch;
    uint64_t vector_moved = 0;  // runs stopped at an interrupt whose vector they had rewritten
    uint64_t load_waits = 0;
    uint64_t io_accesses = 0;  // I/O accesses compared
    uint64_t mmio_accesses = 0;   // MMIO bytes compared
    uint64_t mmio_runs = 0;       // runs with the MMIO window on
    uint64_t replays = 0;         // instructions restarted for an uncached load
    uint64_t window_code = 0;     // runs stopped at code in the MMIO window
    uint64_t code_stores = 0;     // runs stopped at a store into their code that they did not plan
    uint64_t stray = 0;           // ... at code outside the program, or TF set (mixed memory)
    // Protected mode: retirements with PE set; deliveries through the IDT,
    // by vector (an INTR's as 256 + vector); runs stopped at what this build
    // does not build there, by reason (why_e); real-mode CS loads where the
    // oracle took the RTL's 386 values (the known limit).
    // ss_error_rule: far CALLs whose #SS error code the oracle took from the
    // RTL (a known limit).
    uint64_t pm_retirements = 0, cs_rule = 0, ss_error_rule = 0;
    // fetch_rule: steps where the oracle took a fault of the first fetch at
    // a transfer's target (a delivery's handler, a task switch's new task)
    // within the transfer's step, and the RTL at its next fetch, as the 386
    // does (#1663): the RTL's next event, that fault's delivery, was taken
    // into the step. iret_save_rule: IRETs with NT set whose back link
    // faulted, where the RTL, as the 386, had saved the old task first.
    uint64_t fetch_rule = 0, iret_save_rule = 0;
    // Phase 5's fifth slice. dr6_rule: #DB deliveries where the RTL's DR6
    // keeps the bits it held, which the 386 never clears and Bochs clears
    // first (B0-B3 and BT). db_rf_rule: #DB faults whose EFLAGS image the
    // oracle took with RF set, as the 386 pushes it (GD after an IRETD that
    // set RF), where Bochs's has it clear. debug_kinds: the #DB deliveries
    // by what DR6 reports (the oracle's new bits: B for a breakpoint, BS,
    // BT, BD), and those with TF set or a breakpoint enabled.
    uint64_t dr6_rule = 0, db_rf_rule = 0;
    // x87_probe_rule (#2020): #PF deliveries from an m80 load or an m64 or
    // m80 store whose CR2 the oracle took from the RTL: the 386 probes the
    // operand's last byte first and reports it, where Bochs translates the
    // operand from its first page (divergences.toml x87-operand-probe).
    uint64_t x87_probe_rule = 0;
    // x87_fault_rule: deliveries from an ESC with a memory operand whose x87
    // pointers and opcode the oracle took back: the 386 writes them after
    // the operand has moved, where Bochs writes them before it moves, so a
    // fault leaves Bochs's changed (divergences.toml x87-pointers-on-fault).
    // x87_partial_rule: m80 stores that fault, whose first eight bytes the
    // oracle wrote and took back: Bochs stores a qword then a word, where
    // the 386 probes the last byte first and stores nothing
    // (divergences.toml x87-operand-probe).
    uint64_t x87_fault_rule = 0, x87_partial_rule = 0;
    // x87_ad_rule: probing forms whose first page faults, where the oracle
    // took the A and D bits the RTL's probe of the last byte set in the
    // second page's PDE and PTE before the first part faulted; Bochs
    // translates the first page first and touches nothing of the second
    // (divergences.toml x87-operand-probe).
    uint64_t x87_ad_rule = 0;
    std::map<std::string, uint64_t> debug_kinds;
    std::map<int, uint64_t> pm_deliveries, unbuilt;
    std::map<std::string, uint64_t> pm_kinds;  // retirements with PE set of this slice's instructions, by kind
    // Code under a CS limit other than FFFFh and FFFFFFFFh: its retirements
    // and the #GP deliveries from it, with PE set and clear.
    std::map<std::string, uint64_t> cs_limit;
    // no387_rule: ESC instructions stepped under the no-387 rule, and those
    // of them the oracle moved past without stepping (EscStep).
    uint64_t no387_rule = 0, no387_skips = 0;
    // The retirements the 387-present rule compared the unit's state at.
    uint64_t x87_compared = 0;
    // The packed decimal forms (#1958): FBLD and FBSTP instructions stepped
    // on both sides with the identity on, and the forms the RTL alone was
    // seen to stop at as not built, which must stay zero.
    uint64_t x87_fbld = 0, x87_fbstp = 0, x87_bcd_not_built = 0;
};

void hash_state(Summary &summary, const State &s) {
    auto mix = [&](uint32_t v) {
        for (int i = 0; i < 4; ++i) summary.trace_hash = (summary.trace_hash ^ ((v >> (8 * i)) & 0xff)) * 1099511628211ull;
    };
    mix(s.eip);
    for (uint32_t r : s.gpr) mix(r);
    mix(s.eflags);
}

// What an instruction does with memory in this build: its ModRM memory
// operand, or the stack. Reads, writes, or both.
struct MemUse {
    bool reads = false, writes = false;
    bool any() const { return reads || writes; }
};

// MOVS, CMPS, STOS, LODS, SCAS, INS or OUTS.
bool is_string(uint8_t op) { return (op >= 0xa4 && op <= 0xa7) || (op >= 0xaa && op <= 0xaf) || (op >= 0x6c && op <= 0x6f); }

// A REP string's count, CX or ECX by its address size; 0 for any other
// instruction.
uint32_t rep_count(const uint8_t *code, bool code32, const State &s) {
    bool rep = false, as32 = code32;
    unsigned i = 0;
    for (; i < 15 && is_prefix(code[i]); ++i) {
        rep = rep || code[i] == 0xf2 || code[i] == 0xf3;
        if (code[i] == 0x67) as32 = !code32;
    }
    if (!rep || !is_string(code[i])) return 0;
    const uint32_t ecx = s.gpr[fes_i386::REG_ECX];
    return as32 ? ecx : ecx & 0xffff;
}

// IN, OUT, INS or OUTS.
bool is_io(uint8_t op) { return (op >= 0xe4 && op <= 0xe7) || (op >= 0xec && op <= 0xef) || (op >= 0x6c && op <= 0x6f); }

// A push (PUSH r, r/m, imm or Sreg, CALL rel, r/m or ptr) or a pop (POP r,
// r/m or Sreg, RET, RETF, LEAVE).
MemUse stack_use(const uint8_t *code) {
    unsigned i = 0;
    while (i < 15 && is_prefix(code[i])) ++i;
    MemUse m;
    const uint8_t op = code[i];
    const unsigned reg = (code[i + 1] >> 3) & 7;
    if (op == 0xff && (reg == 2 || reg == 6)) {
        m.writes = true;
    } else if (op == 0x8f) {
        m.reads = true;
    } else if (op == 0x0f) {
        m.writes = code[i + 1] == 0xa0 || code[i + 1] == 0xa8;
        m.reads = code[i + 1] == 0xa1 || code[i + 1] == 0xa9;
    } else {
        m.writes = (op >= 0x50 && op < 0x58) || op == 0x68 || op == 0x6a || op == 0x06 || op == 0x0e ||
                   op == 0x16 || op == 0x1e || op == 0xe8 || op == 0x9a || op == 0x60 || op == 0x9c ||
                   op == 0xcc || op == 0xcd || op == 0xce || op == 0xc8;
        m.reads = (op >= 0x58 && op < 0x60) || op == 0x07 || op == 0x17 || op == 0x1f || op == 0xc2 ||
                  op == 0xc3 || op == 0xc9 || op == 0xca || op == 0xcb || op == 0x61 || op == 0x9d || op == 0xcf;
    }
    return m;
}

MemUse mem_use(const uint8_t *code) {
    unsigned i = 0;
    while (i < 15 && is_prefix(code[i])) ++i;
    MemUse m = stack_use(code);
    const bool two = code[i] == 0x0f;
    const uint8_t op = two ? code[i + 1] : code[i];
    const uint8_t modrm = code[i + (two ? 2 : 1)];
    const unsigned reg = (modrm >> 3) & 7;
    // PUSH, POP and CALL of r/m have a ModRM operand besides the stack.
    if (m.any() && !(op == 0x8f || (op == 0xff && (reg == 2 || reg == 6)))) return m;
    if (!two && op >= 0xa0 && op <= 0xa3) {  // MOV with a direct offset
        m.reads = !(op & 2);
        m.writes = op & 2;
        return m;
    }
    if (!two && op == 0xd7) {  // XLAT
        m.reads = true;
        return m;
    }
    if (!two && is_string(op)) {  // MOVS, CMPS, STOS, LODS, SCAS, INS, OUTS
        m.reads = op != 0xaa && op != 0xab && op != 0x6c && op != 0x6d;
        m.writes = (op >= 0xa4 && op <= 0xa5) || op == 0xaa || op == 0xab || op == 0x6c || op == 0x6d;
        return m;
    }
    if ((modrm >> 6) == 3) return m;
    if (two) {
        if ((op & 0xf0) == 0x90) m.writes = true;
        else if (op == 0xa4 || op == 0xa5 || op == 0xac || op == 0xad) m.reads = m.writes = true;
        else if (op == 0xba) {  // BT, BTS, BTR, BTC by an immediate: BT only reads
            m.reads = true;
            m.writes = reg != 4;
        } else if (op == 0xbc || op == 0xbd || op == 0xa3) {  // BSF, BSR, BT by a register
            m.reads = true;
        } else if (op == 0xab || op == 0xb3 || op == 0xbb) {  // BTS, BTR, BTC by a register
            m.reads = m.writes = true;
        }
        else if (op == 0xb6 || op == 0xb7 || op == 0xbe || op == 0xbf || op == 0xb2 || op == 0xb4 || op == 0xb5 ||
                 op == 0xaf)
            m.reads = true;
        return m;
    }
    if (op < 0x40 && (op & 7) < 4) {
        m.reads = true;
        m.writes = !(op & 2) && ((op >> 3) & 7) != 7;
    } else if (op >= 0x80 && op <= 0x83) {
        m.reads = true;
        m.writes = reg != 7;
    } else if (op == 0x84 || op == 0x85 || op == 0x8a || op == 0x8b || op == 0x8e || op == 0xc4 || op == 0xc5 ||
               op == 0x69 || op == 0x6b) {
        m.reads = true;
    } else if (op == 0x88 || op == 0x89 || op == 0x8c || op == 0xc6 || op == 0xc7) {
        m.writes = true;
    } else if (op == 0xff && (reg == 2 || reg == 4 || reg == 5 || reg == 6)) {  // CALL, JMP, PUSH r/m, JMP m16:16/32
        m.reads = true;
    } else if (op == 0x8f) {  // POP r/m
        m.writes = true;
    } else if (op == 0x86 || op == 0x87) {  // XCHG
        m.reads = m.writes = true;
    } else if (op == 0xff && reg == 3) {  // CALL m16:16/32: the pointer, then the stack
        m.reads = m.writes = true;
    } else if (op == 0xc0 || op == 0xc1 || (op >= 0xd0 && op <= 0xd3) || op == 0xfe || op == 0xff) {
        m.reads = m.writes = true;
    } else if (op == 0xf6 || op == 0xf7) {
        m.reads = true;
        m.writes = reg == 2 || reg == 3;
    }
    return m;
}

// A segment load (MOV Sreg, r/m, POP Sreg, or a far pointer's: LES and its
// kin).
bool loads_segment(const uint8_t *code) {
    unsigned i = 0;
    while (i < 15 && is_prefix(code[i])) ++i;
    if (code[i] == 0x0f)
        return code[i + 1] == 0xa1 || code[i + 1] == 0xa9 || code[i + 1] == 0xb2 || code[i + 1] == 0xb4 ||
               code[i + 1] == 0xb5;
    return code[i] == 0x8e || code[i] == 0x07 || code[i] == 0x17 || code[i] == 0x1f || code[i] == 0xc4 ||
           code[i] == 0xc5;
}

// MUL, IMUL (all three forms), DIV, IDIV, AAM or AAD: EX's multiply and
// divide unit, which works over several cycles.
bool is_muldiv(const uint8_t *code) {
    unsigned i = 0;
    while (i < 15 && is_prefix(code[i])) ++i;
    const uint8_t op = code[i];
    if (op == 0x0f) return code[i + 1] == 0xaf;
    return ((op == 0xf6 || op == 0xf7) && ((code[i + 1] >> 3) & 7) >= 4) || op == 0x69 || op == 0x6b ||
           op == 0xd4 || op == 0xd5;
}

// A shift or rotate: group 2, SHLD or SHRD.
bool is_shift(const uint8_t *code) {
    unsigned i = 0;
    while (i < 15 && is_prefix(code[i])) ++i;
    const uint8_t op = code[i];
    if (op == 0x0f) return code[i + 1] == 0xa4 || code[i + 1] == 0xa5 || code[i + 1] == 0xac || code[i + 1] == 0xad;
    return op == 0xc0 || op == 0xc1 || (op >= 0xd0 && op <= 0xd3);
}

// An instruction whose result depends on the old flags: ADC, SBB, Jcc,
// SETcc, LAHF, CMC, LOOPE, LOOPNE, RCL, RCR, SALC.
bool consumes_flags(const uint8_t *code) {
    unsigned i = 0;
    while (i < 15 && is_prefix(code[i])) ++i;
    const uint8_t op = code[i], reg = (code[i + 1] >> 3) & 7;
    if (op == 0x0f) return (code[i + 1] & 0xe0) == 0x80;  // Jcc rel16/32, SETcc
    if (op < 0x40 && (op & 7) < 6) return ((op >> 3) & 7) == 2 || ((op >> 3) & 7) == 3;
    if (op >= 0x80 && op <= 0x83) return reg == 2 || reg == 3;
    if (op == 0xc0 || op == 0xc1 || (op >= 0xd0 && op <= 0xd3)) return reg == 2 || reg == 3;
    if (op < 0x40 && (op & 0x27) == 0x27) return true;  // DAA, DAS, AAA, AAS
    return (op >= 0x70 && op <= 0x7f) || op == 0x9f || op == 0xf5 || op == 0xe0 || op == 0xe1 || op == 0xd6;
}

// A branch's opcode and whether it is taken from this state, as the 386
// decides: Jcc by its condition, LOOPcc and JCXZ by CX or ECX (address size).
// CALL, RET, JMP r/m and the far transfers are always taken.
bool branch_taken(const uint8_t *code, const State &s, bool code32, bool &taken) {
    unsigned i = 0;
    bool as32 = code32;
    while (i < 15 && is_prefix(code[i])) {
        if (code[i] == 0x67) as32 = !code32;
        ++i;
    }
    const uint8_t op = code[i];
    auto cond = [&](unsigned cc) {
        const uint32_t f = s.eflags;
        const bool cf = f & 1, pf = f & 4, zf = f & 0x40, sf = f & 0x80, of = f & 0x800;
        bool t = false;
        switch (cc >> 1) {
        case 0: t = of; break;
        case 1: t = cf; break;
        case 2: t = zf; break;
        case 3: t = cf || zf; break;
        case 4: t = sf; break;
        case 5: t = pf; break;
        case 6: t = sf != of; break;
        default: t = zf || sf != of; break;
        }
        return t != bool(cc & 1);
    };
    const uint32_t count = as32 ? s.gpr[fes_i386::REG_ECX] : s.gpr[fes_i386::REG_ECX] & 0xffff;
    const bool zf = s.eflags & 0x40;
    if (op >= 0x70 && op < 0x80) taken = cond(op & 15);
    else if (op == 0x0f && code[i + 1] >= 0x80 && code[i + 1] < 0x90) taken = cond(code[i + 1] & 15);
    else if (op == 0xe9 || op == 0xeb || op == 0xe8 || op == 0xc2 || op == 0xc3 || op == 0xea || op == 0x9a ||
             op == 0xca || op == 0xcb || op == 0xcc || op == 0xcd || op == 0xce || op == 0xcf)
        taken = true;
    else if (op == 0xff && ((code[i + 1] >> 3) & 7) >= 2 && ((code[i + 1] >> 3) & 7) <= 5) taken = true;
    // CLTS, MOV CRn, LGDT, LIDT and LMSW write at WB with a jump to the next
    // instruction.
    else if (op == 0x0f && (code[i + 1] == 0x06 || code[i + 1] == 0x22 ||
                            (code[i + 1] == 0x01 && (((code[i + 2] >> 3) & 7) == 2 || ((code[i + 2] >> 3) & 7) == 3 ||
                                                     ((code[i + 2] >> 3) & 7) == 6))))
        taken = true;
    else if (op == 0xe2) taken = count != 1;
    else if (op == 0xe1) taken = count != 1 && zf;
    else if (op == 0xe0) taken = count != 1 && !zf;
    else if (op == 0xe3) taken = count == 0;
    else return false;
    return true;
}

// ---- The transcendental rule (#1958): F2XM1, FYL2X, FPTAN, FPATAN, FYL2XP1,
// FSINCOS, FSIN and FCOS against the oracle. ----
// The oracle's results for these are not a 387's: against the mathematical
// result it is off by up to about 250,000 representable values on FPATAN and
// by about 9e9 beside a multiple of pi/2, where the RTL is within 2 of a real
// x87 (docs/validation/2026-11-17-de25-x87-transcendentals/references.md). So
// an exact compare of the result is wrong, and this is the rule in its place
// (that record's method.md, rules 1 to 8 with amendments 1 and 2, and
// bound.md). It is on in the x87trans suite alone (trans_rule.on); with it
// off lockstep() is what it was.
//
// At a transcendental's retirement, once the unit is idle:
//   exactly   the control word, the tag word, the opcode, the four pointers,
//             the status word but for C1 -- the six flags, SF, ES, B, C0, C2,
//             C3 and TOP -- every register the instruction did not write, and
//             any result the oracle does not hold as a normal or denormal
//             value: a zero with its sign, an infinity, a NaN, the
//             indefinite, an unsupported encoding. FPTAN's pushed 1.0 is not
//             a result in this sense: it is compared exactly.
//   C1        exactly when SF is set or PE is clear; otherwise it is counted
//             (c1_differs) and not gated, because two real x87 units disagree
//             on it for results that are equal to the bit.
//   a result  that the oracle holds as a normal or denormal value: the RTL's
//             must be one too, of the same sign, and within the bound of it
//             in representable extended values (x87_order). The bound is
//             FES_I386_TRANS_ULP_ORACLE, which has no default: a compare
//             that gets here with it unset fails. For FSIN, FCOS, FSINCOS
//             and FPTAN the distance is gated only when the oracle's result
//             has a magnitude in [2^-10, 2^10]; outside it the value is
//             counted as unchecked, with its distance, and everything else
//             at that retirement is still exact.
// After a compare that passed, and only then, the oracle takes the RTL's
// result registers and the RTL's C0-C3 and flags (which at that point differ
// from its own in C1 and in a recorded divergence's bits and nowhere else),
// so that no later instruction of the program inherits the difference; the
// whole 387 state must then be equal. The registers written are ST(0) for
// F2XM1, FSIN and FCOS, ST(0) and the pushed register for FSINCOS, ST(0)
// (the tangent) for FPTAN, and ST(1) for FYL2X, FPATAN and FYL2XP1; none
// when the instruction changed no register (C2 set) or took a stack fault,
// where everything is exact.
//
// The recorded differences between the 387 and the oracle, each accepted as
// exactly the difference its divergences.toml entry states and counted in
// divergence_retirements under its id (trans_compare). The RTL's side is
// what is asserted: the oracle's state is edited to the 387's before the
// exact compare.
using u128 = unsigned __int128;

std::string dec(u128 value) {
    if (!value) return "0";
    std::string text;
    for (; value; value /= 10) text.insert(text.begin(), char('0' + int(value % 10)));
    return text;
}

enum TransForm : unsigned { T_F2XM1, T_FYL2X, T_FPTAN, T_FPATAN, T_FYL2XP1, T_FSINCOS, T_FSIN, T_FCOS, TRANS_FORMS };
constexpr uint8_t TRANS_MODRM[TRANS_FORMS] = {0xf0, 0xf1, 0xf2, 0xf3, 0xf9, 0xfb, 0xfe, 0xff};
constexpr const char *TRANS_NAME[TRANS_FORMS] = {"f2xm1", "fyl2x", "fptan", "fpatan", "fyl2xp1", "fsincos", "fsin", "fcos"};
// The form of D9 <modrm>, or -1.
int trans_form(uint8_t modrm) {
    for (unsigned f = 0; f < TRANS_FORMS; ++f)
        if (TRANS_MODRM[f] == modrm) return int(f);
    return -1;
}
bool trans_trig(unsigned form) { return form == T_FPTAN || form == T_FSINCOS || form == T_FSIN || form == T_FCOS; }
bool trans_two_operand(unsigned form) { return form == T_FYL2X || form == T_FPATAN || form == T_FYL2XP1; }

enum class X87Kind { Zero, Denormal, PseudoDenormal, Normal, Infinity, NaN, Unsupported };
X87Kind x87_kind(const fes_i386::X87Register &r) {
    const unsigned exponent = r.sign_exponent & 0x7fff;
    const bool integer = r.significand >> 63;
    if (exponent == 0)
        return r.significand == 0 ? X87Kind::Zero : integer ? X87Kind::PseudoDenormal : X87Kind::Denormal;
    if (exponent == 0x7fff)
        return !integer ? X87Kind::Unsupported : r.significand == 1ull << 63 ? X87Kind::Infinity : X87Kind::NaN;
    return integer ? X87Kind::Normal : X87Kind::Unsupported;
}
bool x87_ordered(X87Kind kind) { return kind == X87Kind::Normal || kind == X87Kind::Denormal; }
// A normal or denormal value's place among the representable magnitudes:
// consecutive values map to consecutive integers, across a binade's boundary
// too. `+`, not `|`: the significand's integer bit is 2^63, which an odd
// exponent - 1 already holds (method.md, amendment 2).
u128 x87_order(const fes_i386::X87Register &r) {
    const unsigned exponent = r.sign_exponent & 0x7fff;
    return exponent == 0 ? u128(r.significand) : (u128(exponent - 1) << 63) + r.significand;
}
fes_i386::X87Register x87_from_order(u128 order, bool negative) {
    const uint16_t sign = negative ? 0x8000 : 0;
    if (order < (u128(1) << 63)) return {uint64_t(order), sign};
    const unsigned exponent = unsigned(order >> 63);
    return {uint64_t(order - (u128(exponent - 1) << 63)), uint16_t(sign | exponent)};
}
u128 x87_distance(const fes_i386::X87Register &a, const fes_i386::X87Register &b) {
    const u128 x = x87_order(a), y = x87_order(b);
    return x > y ? x - y : y - x;
}
// A magnitude in [2^-10, 2^10].
bool x87_in_window(const fes_i386::X87Register &r) {
    const unsigned exponent = r.sign_exponent & 0x7fff;
    return x87_kind(r) == X87Kind::Normal && exponent >= 0x3fff - 10
        && (exponent < 0x3fff + 10 || (exponent == 0x3fff + 10 && r.significand == 1ull << 63));
}

struct TransVerdict {
    std::vector<std::string> failures;       // empty: the compare passed
    struct Value { unsigned reg; bool checked; u128 distance; };
    std::vector<Value> values;               // the results compared by distance
    bool c1_differs = false;                 // C1 differed where it is not gated
    std::vector<std::string> divergences;    // the recorded differences this retirement showed
    std::vector<unsigned> written;           // the registers the oracle may take from the RTL
};

// The rule, as a function of the instruction, the oracle's 387 before its
// step and after it, the RTL's after it, and the bound. It touches nothing.
TransVerdict trans_compare(unsigned form, const fes_i386::X87State &before, const fes_i386::X87State &oracle_after,
                           const fes_i386::X87State &got, const std::optional<uint64_t> &bound) {
    using fes_i386::X87Register;
    TransVerdict v;
    fes_i386::X87State want = oracle_after;
    const unsigned top = (before.status >> 11) & 7, st1 = (top + 1) & 7, below = (top + 7) & 7;
    auto empty = [&](unsigned n) { return ((before.tag >> (2 * n)) & 3) == 3; };
    auto set_tag = [&](unsigned n, unsigned tag) { want.tag = uint16_t((want.tag & ~(3u << (2 * n))) | tag << (2 * n)); };
    const bool trig = trans_trig(form), two_operand = trans_two_operand(form);
    const bool pushes = form == T_FPTAN || form == T_FSINCOS;
    const bool stack_fault = empty(top) || (two_operand && empty(st1)) || (pushes && !empty(below));
    const X87Kind x_kind = x87_kind(before.r[top]), y_kind = x87_kind(before.r[st1]);
    auto diverge = [&](const char *id) {
        if (!(x87_differences(want, oracle_after).empty())) v.divergences.push_back(id);
    };

    // x87-trig-infinity-c2: FSIN, FCOS, FSINCOS and FPTAN of an infinity. The
    // 387 raises invalid, returns the indefinite and sets C2 (PRM Table
    // 3-10); the oracle does all but set C2.
    if (trig && !stack_fault && x_kind == X87Kind::Infinity) {
        want.status |= 0x0400;
        diverge("x87-trig-infinity-c2");
    }
    // x87-fyl2xp1-below-minus-one, x87-fyl2xp1-minus-one: FYL2XP1 with ST(0)
    // a normal value at or below -1 and ST(1) a normal value or a zero. The
    // oracle returns a finite value with PE. The 387 below -1: invalid and
    // the indefinite (PRM Table 3-10). At exactly -1, which the manual
    // leaves undefined, the RTL takes log2 of zero: zero divide and an
    // infinity of the sign opposite to ST(1)'s, or invalid and the
    // indefinite when ST(1) is a zero. C1 is clear in each.
    if (form == T_FYL2XP1 && !stack_fault && x_kind == X87Kind::Normal && (before.r[top].sign_exponent & 0x8000)
        && (before.r[top].sign_exponent & 0x7fff) >= 0x3fff && (y_kind == X87Kind::Normal || y_kind == X87Kind::Zero)) {
        const bool minus_one = before.r[top].sign_exponent == 0xbfff && before.r[top].significand == 1ull << 63;
        const bool zero_divide = minus_one && y_kind != X87Kind::Zero;
        want.r[st1] = zero_divide ? X87Register{1ull << 63, uint16_t(0x7fff | (~before.r[st1].sign_exponent & 0x8000))}
                                  : X87Register{0xc000000000000000ull, 0xffff};
        set_tag(st1, 2);
        want.status = uint16_t((want.status & ~0x027f) | (before.status & 0x007f) | (zero_divide ? 0x0004 : 0x0001));
        diverge(minus_one ? "x87-fyl2xp1-minus-one" : "x87-fyl2xp1-below-minus-one");
    }
    // The three below were measured, not assumed: each is the set of forms
    // and operand kinds the oracle was seen to differ on over this suite's
    // denormal cases (FES_I386_TRANS_SPLIT), and on every instance the RTL's
    // flags are a real x87's (divergences.toml). Outside these predicates a
    // flag that differs fails.
    //
    // x87-denormal-underflow: FYL2X and FPATAN with a denormal ST(1), a
    // normal ST(0) and a result too small for a normal value. The
    // instruction is inexact by definition, so the 387 flags underflow with
    // precision (PRM 3.2.5.2, 3.2.6); the oracle sets PE and leaves UE
    // clear.
    if ((form == T_FYL2X || form == T_FPATAN) && !stack_fault && y_kind == X87Kind::Denormal && x_kind == X87Kind::Normal
        && x87_kind(want.r[st1]) == X87Kind::Denormal && (want.status & 0x0020) && !(want.status & 0x0010)
        && !(before.status & 0x0010)) {
        want.status |= 0x0010;
        diverge("x87-denormal-underflow");
    }
    // x87-denormal-flag-intermediate: FYL2X, FPATAN and FYL2XP1 with both
    // operands normal values. The oracle sets DE all the same, from a
    // denormal in its own working; the 387's denormal exception is of an
    // operand (PRM 3.2.4).
    if (two_operand && !stack_fault && x_kind == X87Kind::Normal && y_kind == X87Kind::Normal && (want.status & 0x0002)
        && !(before.status & 0x0002)) {
        want.status &= ~0x0002;
        diverge("x87-denormal-flag-intermediate");
    }
    // x87-fpatan-quotient-underflow: FPATAN with a negative normal ST(0),
    // whose result is a normal value beside pi. The oracle flags underflow
    // when its own ST(1) / ST(0) is tiny and inexact, whatever the result;
    // a result that is not tiny is no underflow (PRM 3.2.5.2), and the 387
    // leaves UE as it was.
    if (form == T_FPATAN && !stack_fault && x_kind == X87Kind::Normal && (before.r[top].sign_exponent & 0x8000)
        && x87_kind(want.r[st1]) == X87Kind::Normal && (want.status & 0x0010) && !(before.status & 0x0010)) {
        want.status &= ~0x0010;
        diverge("x87-fpatan-quotient-underflow");
    }

    auto fail = [&](const std::string &what) { v.failures.push_back(what); };
    if (want.control != got.control) fail("control");
    if (want.tag != got.tag) fail("tag");
    if (want.opcode != got.opcode) fail("opcode");
    if (want.pointers.ip != got.pointers.ip) fail("fip");
    if (want.pointers.cs != got.pointers.cs) fail("fcs");
    if (want.pointers.dp != got.pointers.dp) fail("fdp");
    if (want.pointers.ds != got.pointers.ds) fail("fds");
    const uint16_t status_differs = want.status ^ got.status;
    if (status_differs & ~0x0200) {
        fail("status");
    } else if (status_differs) {
        if ((want.status & 0x0040) || !(want.status & 0x0020)) fail("status.c1");
        else v.c1_differs = true;
    }

    // The registers written: none when a stack fault was taken or the
    // operand was left (C2 set), where the whole state is exact.
    const bool c2 = trig && (want.status & 0x0400);
    const bool pushed = ((want.status >> 11) & 7) == below;
    if (!stack_fault && !c2) {
        if (two_operand) v.written = {st1};
        else if (form == T_FSINCOS && pushed) v.written = {top, below};
        else v.written = {top};
    }
    for (unsigned n = 0; n < 8; ++n) {
        const X87Register &o = want.r[n], &r = got.r[n];
        const std::string name = "r" + std::to_string(n);
        const bool written = std::find(v.written.begin(), v.written.end(), n) != v.written.end();
        if (!written || ((want.tag >> (2 * n)) & 3) == 3 || !x87_ordered(x87_kind(o))) {
            if (!(o == r)) fail(written ? name + ".exact" : name);
            continue;
        }
        if (!x87_ordered(x87_kind(r))) { fail(name + ".not-finite"); continue; }
        if ((o.sign_exponent ^ r.sign_exponent) & 0x8000) { fail(name + ".sign"); continue; }
        const u128 distance = x87_distance(o, r);
        if (trig && !x87_in_window(o)) { v.values.push_back({n, false, distance}); continue; }
        if (!bound) { fail(name + ".bound-unset"); continue; }
        if (distance > *bound) { fail(name + ".distance." + dec(distance)); continue; }
        v.values.push_back({n, true, distance});
    }
    return v;
}

struct TransTally {
    uint64_t executed = 0;        // retirements the rule compared and passed
    uint64_t values = 0;          // results gated by the bound
    uint64_t unchecked = 0;       // trigonometric results outside [2^-10, 2^10]: counted, not gated
    uint64_t resyncs = 0;         // retirements after which the oracle took something from the RTL
    uint64_t resync_values = 0;   // ... registers it took
    uint64_t c1_differs = 0;      // retirements whose ungated C1 differed
    uint64_t not_built = 0;       // the RTL stopped at the form as not built: must stay zero
    u128 worst = 0, worst_unchecked = 0;
    std::map<u128, uint64_t> histogram, histogram_unchecked;   // every distance, each value once
};

struct TransRule {
    bool on = false;
    std::optional<uint64_t> bound;      // FES_I386_TRANS_ULP_ORACLE; no default
    // A transcendental stepped on both sides whose compare waits for the
    // unit: the form, the oracle's 387 before its step, its EIP.
    bool pending = false;
    unsigned form = 0;
    uint32_t eip = 0;
    fes_i386::X87State before;
    TransTally tally[TRANS_FORMS];
    // The first retirement of each form with a result gated by the bound,
    // for the self-test (run_x87_trans_cases).
    struct Captured { bool have = false; fes_i386::X87State before, oracle, rtl; } captured[TRANS_FORMS];
    uint64_t selftests = 0;
    // The open cases (run_x87_trans_cases): how many there are, and whether
    // this run ran them (FES_I386_TRANS_OPEN).
    uint64_t open_cases = 0;
    bool open_run = false;
} trans_rule;

// A transcendental takes up to about 800 clocks after it retires, BUSY held.
constexpr int TRANS_SETTLE_CYCLES = 4096;

// Make the pending compare. With `parked` the RTL is held where no
// instruction can retire -- before an ESC or WAIT, which waits in D for
// BUSY, or in HLT -- and is clocked until the unit is idle; a retirement
// while waiting, or a unit still busy after it, fails. After a pass the
// oracle is resynchronised to the RTL.
void trans_finish(fes_i386::Oracle &oracle, Rtl &rtl, Summary &summary, Mismatches &out, bool parked) {
    TransRule &t = trans_rule;
    const std::string at = std::string("x87trans.") + TRANS_NAME[t.form] + "@" + hex(t.eip) + ".";
    t.pending = false;
    if (parked)
        for (int n = 0; n < TRANS_SETTLE_CYCLES && rtl.top.trace_x87_busy; ++n) {
            rtl.clock();
            if (rtl.top.trace_retire) {
                out.add(at + "retired-while-settling", 0, 1);
                return;
            }
        }
    if (rtl.top.trace_x87_busy) {
        out.add(at + "still-busy", 0, 1);
        return;
    }
    const fes_i386::X87State want = oracle.x87_state(), got = rtl.x87_state();
    const TransVerdict v = trans_compare(t.form, t.before, want, got, t.bound);
    if (!v.failures.empty()) {
        for (const std::string &failure : v.failures) out.add(at + failure, 0, 1);
        auto show = [](const char *side, const fes_i386::X87State &s) {
            std::cerr << "  " << side << " cw " << hex(s.control) << " sw " << hex(s.status) << " tw " << hex(s.tag)
                      << " op " << hex(s.opcode) << " ip " << hex(s.pointers.ip) << " dp " << hex(s.pointers.dp);
            for (int n = 0; n < 8; ++n)
                std::cerr << " r" << n << ' ' << hex(s.r[n].sign_exponent) << ':' << hex(s.r[n].significand);
            std::cerr << '\n';
        };
        std::cerr << at << " (TOP before " << ((t.before.status >> 11) & 7) << ")\n";
        show("before", t.before);
        show("oracle", want);
        show("rtl   ", got);
        return;
    }
    TransTally &tally = t.tally[t.form];
    ++tally.executed;
    ++summary.x87_compared;
    if (v.c1_differs) ++tally.c1_differs;
    for (const std::string &id : v.divergences) ++summary.divergences[id];
    // FES_I386_TRANS_SHOW: each divergence taken and each result compared
    // by distance, with the operands, on stderr.
    if (std::getenv("FES_I386_TRANS_SHOW")) {
        const unsigned top = (t.before.status >> 11) & 7;
        auto reg = [](const fes_i386::X87Register &r) { return hex(r.sign_exponent) + ":" + hex(r.significand); };
        const std::string operands = " st0 " + reg(t.before.r[top]) + " st1 " + reg(t.before.r[(top + 1) & 7]) + " cw "
                                     + hex(t.before.control);
        for (const std::string &id : v.divergences)
            std::cerr << "DIVERGENCE " << id << ' ' << TRANS_NAME[t.form] << operands << " sw before " << hex(t.before.status)
                      << " oracle " << hex(want.status) << " rtl " << hex(got.status) << '\n';
        for (const TransVerdict::Value &value : v.values)
            std::cerr << "VALUE " << TRANS_NAME[t.form] << (value.checked ? " gated " : " unchecked ") << dec(value.distance)
                      << operands << " oracle " << reg(want.r[value.reg]) << " rtl " << reg(got.r[value.reg])
                      << " sw oracle " << hex(want.status) << " rtl " << hex(got.status) << '\n';
        if (v.values.empty())
            std::cerr << "EXACT " << TRANS_NAME[t.form] << operands << " sw oracle " << hex(want.status) << " rtl "
                      << hex(got.status) << '\n';
    }
    bool gated = false;
    for (const TransVerdict::Value &value : v.values) {
        if (value.checked) {
            gated = true;
            ++tally.values;
            ++tally.histogram[value.distance];
            tally.worst = std::max(tally.worst, value.distance);
        } else {
            ++tally.unchecked;
            ++tally.histogram_unchecked[value.distance];
            tally.worst_unchecked = std::max(tally.worst_unchecked, value.distance);
        }
    }
    if (gated && v.divergences.empty() && !t.captured[t.form].have) t.captured[t.form] = {true, t.before, want, got};
    // The resynchronisation: the written registers and the status word's
    // C0-C3 and flags. A register outside `written`, and every other word,
    // was equal or the compare failed.
    bool took = false;
    for (unsigned n : v.written)
        if (!(want.r[n] == got.r[n])) {
            oracle.set_x87_register(n, got.r[n]);
            ++tally.resync_values;
            took = true;
        }
    if ((want.status ^ got.status) & fes_i386::X87_STATUS_SETTABLE) {
        oracle.set_x87_status_bits(fes_i386::X87_STATUS_SETTABLE, got.status);
        took = true;
    }
    if (took) ++tally.resyncs;
    for (const std::string &field : fes_i386::x87_differences(oracle.x87_state(), got))
        out.add(at + "resync." + field, 0, 1);
}

struct Outcome {
    bool halted = false;   // both sides reached HLT
    int exception = -1;    // the last exception both sides delivered
    bool shutdown = false;  // stopped at a fault in a double fault's delivery, on both sides
    bool limit = false;    // stopped at the retirement limit
    bool vector_moved = false;  // stopped at an injected interrupt whose vector entry or handler the program rewrote, or at a real-mode nested delivery whose entry the step's frame overwrote
    bool window_code = false;   // stopped at code in the MMIO window, which neither side fetches
    bool code_store = false;    // stopped at a store into its code that it did not plan
    bool rep_self_store = false;  // the oracle stopped inside REP after overwriting its own bytes
    // Against the level-4 oracle, stopped in the #AC delivery loop that a
    // ring-3 gate 17 and a misaligned ring-3 stack make (see lockstep).
    bool ac_loop = false;
    // With mixed memory, stopped at code outside the program (own) and the
    // injected interrupts' handlers (the real-mode one and the protected-mode
    // IDT's), at code other than the 16 bytes from the
    // instruction before if that one read the mixing device, the ROM or the
    // hole, or with TF set: a return address, far pointer or flags image read
    // back from mixed memory is no longer the program's, and the code it
    // leads to is then anything.
    bool stray = false;
    int interrupt = -1;    // the last software interrupt both sides took (INT n, INT3, INTO)
    int unbuilt = -1;      // stopped at what this build does not build in protected mode (trace_unbuilt)
    std::string code;      // the last instruction's first bytes, for a failure's line
};

// Interrupts injected into a run. The RTL samples INTR and NMI as an
// instruction retires, or a REP string's element; the oracle before the next
// instruction starts, or after a REP string's iteration. So an interrupt for
// the boundary after a step reaches the RTL before its window for that step,
// and the oracle after its first iteration if the step is a REP string, else
// before the next step. One raised on the RTL as a REP string's element m
// retires is taken as element m + 1 does, and the oracle raises it after
// iteration m + 1. INTR stays up on each side until that side's INTA; NMI is
// an edge. Each step raises INTR now and then, more often after the
// instructions whose boundary is special (STI, CLI, MOV SS, POP SS, POPF,
// IRET), and NMI rarely; a REP string of more than one element often raises
// INTR part way, and NMI now and then; and a HLT that is not the program's
// last wakes on INTR.
struct Irq {
    std::mt19937_64 *random = nullptr;
    uint32_t handler = 0;  // the linear address every injected vector's entry points at ...
    std::array<uint8_t, 4> entry{};  // ... as this IP and CS; there NOP, IRET
    bool intr_next = false, nmi_next = false;  // raised on the RTL, for the oracle's next step
    int intr_at = -1, nmi_at = -1;  // raised on the RTL in this step, as this many of its elements had retired
    bool nmi_last = false;  // raised for the step before: NMI is not raised twice in a row, so the
                            // RTL's line is low between its one-cycle pulses
    uint8_t vector = 0;
    // Protected mode: the program's IDT, its gates as written, and the
    // handlers its 386 and 286 gates point at (NOP, IRET in 32- and 16-bit
    // code; Generator::gdt_table).
    uint32_t pm_idt = 0;
    uint16_t pm_idt_limit = 0;
    std::array<uint64_t, 48> pm_gates{};
    uint32_t pm_h32 = 0, pm_h16 = 0;
    bool directed_nmi_only = false;
    std::vector<uint32_t> directed_nmi_points;
    size_t directed_nmi_next = 0;
    uint64_t pm_nmi_alt_gate = 0;
    bool pm_nmi_alt_gate_valid = false;
    std::vector<uint8_t> pm_nmi_handler_bytes;
};

// Run from the state both sides hold now. label_corpus and label_oracle hold
// label-scoped divergence fields.
// A random program's code, and the bytes of it its own stores rewrite
// (Generator::smc_block).
struct Code {
    uint32_t lo = 0, hi = 0;
    std::set<uint32_t> rewritten;
};

// Bochs can end a REP step after its first element when that element
// overwrites the executing instruction. The 386 may already have the bytes in
// its queue and complete the REP. Only stop early for an unplanned store to
// those exact bytes; ordinary code stores still get their full comparison.
std::set<uint32_t> rep_self_store_writes(const Code *own, const uint8_t *code, bool code32, const State &before,
                                         const fes_i386::StepResult &result, const fes_i386::Oracle &oracle) {
    std::set<uint32_t> overlaps;
    if (!own || result.writes.empty() || !result.events.empty() || (before.cr0 & 0x80000000u)
        || rep_count(code, code32, before) < 2)
        return overlaps;
    const auto decoded = oracle.decode(code, 16, code32);
    if (!decoded.complete || decoded.undefined || !decoded.length) return overlaps;
    const auto &cs = before.seg[fes_i386::SEG_CS];
    const uint64_t last_offset = uint64_t(before.eip) + decoded.length - 1;
    // Do not infer a contiguous instruction across IP, CS-limit or linear
    // address wrap. Such a fetch remains under the normal comparison.
    if (last_offset > (code32 ? UINT32_MAX : UINT16_MAX) || last_offset > cs.limit
        || uint64_t(cs.base) + last_offset > UINT32_MAX) return overlaps;
    const uint32_t linear = cs.base + before.eip;
    for (const auto &w : result.writes)
        for (unsigned i = 0; i < w.length; ++i) {
            const uint32_t written = w.linear + i;
            const uint32_t physical = write_key(w.physical + i);
            if (written - linear < decoded.length && physical == write_key(written)
                && physical >= own->lo && physical < own->hi && !own->rewritten.count(physical))
                overlaps.insert(physical);
        }
    return overlaps;
}

bool rep_writes_own_instruction(const Code *own, const uint8_t *code, bool code32, const State &before,
                                const fes_i386::StepResult &result, const fes_i386::Oracle &oracle) {
    return !rep_self_store_writes(own, code, code32, before, result, oracle).empty();
}

// The ESC forms the RTL's x87 unit builds are x87_built_form.h's.

// An ESC instruction's memory operand: its offset, wrapped by address size,
// and its segment (fes_i386::SEG_*), from the bytes at code and the state.
// The 386EX's scaled base for a SIB index of 100b (the divergence
// invalid-sib-scales-base) is not modelled: no case here uses one.
struct EscOperand {
    uint32_t offset = 0;
    int seg = fes_i386::SEG_DS;
};
EscOperand esc_operand(const uint8_t *code, bool code32, const State &state) {
    unsigned i = 0;
    bool adsize = false;
    int seg = -1;
    while (i < 15 && is_prefix(code[i])) {
        if (code[i] == 0x67) adsize = true;
        const uint8_t segs[] = {0x26, 0x2e, 0x36, 0x3e, 0x64, 0x65};
        for (int k = 0; k < 6; ++k)
            if (code[i] == segs[k]) seg = k;
        ++i;
    }
    const uint8_t modrm = code[i + 1];
    const unsigned mod = modrm >> 6, rm = modrm & 7;
    const uint32_t *r = state.gpr;
    auto d8 = [&](unsigned at) { return uint32_t(int32_t(int8_t(code[at]))); };
    auto d16 = [&](unsigned at) { return uint32_t(code[at] | code[at + 1] << 8); };
    auto d32 = [&](unsigned at) { return d16(at) | d16(at + 2) << 16; };
    EscOperand o;
    bool stack = false;
    if (code32 == adsize) {  // 16-bit addressing
        static const int base16[8] = {fes_i386::REG_EBX, fes_i386::REG_EBX, fes_i386::REG_EBP, fes_i386::REG_EBP,
                                      -1, -1, fes_i386::REG_EBP, fes_i386::REG_EBX};
        static const int index16[8] = {fes_i386::REG_ESI, fes_i386::REG_EDI, fes_i386::REG_ESI, fes_i386::REG_EDI,
                                       fes_i386::REG_ESI, fes_i386::REG_EDI, -1, -1};
        uint32_t sum = 0;
        if (mod == 0 && rm == 6) {
            sum = d16(i + 2);
        } else {
            if (base16[rm] >= 0) sum += r[base16[rm]];
            if (index16[rm] >= 0) sum += r[index16[rm]];
            stack = base16[rm] == fes_i386::REG_EBP;
            if (mod == 1) sum += d8(i + 2);
            if (mod == 2) sum += d16(i + 2);
        }
        o.offset = sum & 0xffff;
    } else {
        unsigned at = i + 2;
        uint32_t sum = 0;
        if (rm == 4) {
            const uint8_t sib = code[at++];
            const unsigned base = sib & 7, index = (sib >> 3) & 7;
            if (index != 4) sum += r[index] << (sib >> 6);
            if (base == 5 && mod == 0) {
                sum += d32(at);
                at += 4;
            } else {
                sum += r[base];
                stack = base == fes_i386::REG_ESP || base == fes_i386::REG_EBP;
            }
        } else if (rm == 5 && mod == 0) {
            sum = d32(at);
            at += 4;
        } else {
            sum = r[rm];
            stack = rm == fes_i386::REG_EBP;
        }
        if (mod == 1) sum += d8(at);
        if (mod == 2) sum += d32(at);
        o.offset = sum;
    }
    o.seg = seg >= 0 ? seg : stack ? fes_i386::SEG_SS : fes_i386::SEG_DS;
    return o;
}

// The no-387 rule (no387_rule). Bochs, the oracle, models a 387; the FES CPU
// is a 386 with an empty socket (docs/i386-cpu-design.md, FPU). For an ESC
// instruction (D8h-DFh) with CR0.EM and CR0.TS clear and no LOCK (whose
// #NM and #UD Bochs raises as the FES CPU does):
//   - Bochs's 387 reads as an empty socket for the step (empty_socket): it
//     stores all ones for FNSTSW, FNSTCW and the 387's fields of FNSTENV and
//     FNSAVE, and FNSTSW AX gives FFFFh. After it, no exception is pending.
//   - FNINIT, FNSAVE, FLDENV and FRSTOR keep the x87 pointers (keep), which
//     Bochs clears or loads and the FES CPU leaves.
//   - A memory form that accesses nothing (FST, FSTP, FIST, FISTP, FBSTP,
//     the reserved ones) and a register form Bochs's 386 rejects as #UD are
//     not stepped (skip): the oracle moves past it and takes the x87
//     pointers the instruction writes, its CS and EIP and a memory form's
//     segment selector and offset.
// Bochs's own x87 pointer updates (FPU_update_last_instruction) follow the
// FES CPU's for every other form, so FNSTENV's and FNSAVE's pointer fields
// are compared with Bochs's. With EM or TS set every ESC form raises #NM on
// both sides, but for those Bochs's 386 rejects as #UD (nm_patch): there the
// oracle steps a defined form of the same length in its place, FNOP for a
// register form and FLD m32real with the same ModRM for a memory form,
// which raises the #NM.
struct EscStep {
    bool esc = false;
    bool status = false;
    bool keep = false;
    bool skip = false;
    bool mem = false;
    bool nm_patch = false;
    unsigned at = 0;  // the opcode's byte, after the prefixes
    uint8_t length = 0;
    EscOperand operand;
};
EscStep esc_step(const uint8_t *code, bool code32, const State &state, const fes_i386::Oracle &oracle) {
    EscStep e;
    if (x87_fitted) return e;
    unsigned i = 0;
    bool lock = false;
    for (; i < 15 && is_prefix(code[i]); ++i) lock = lock || code[i] == 0xf0;
    const uint8_t op = code[i];
    if (i >= 15 || (op & 0xf8) != 0xd8 || lock) return e;
    const uint8_t modrm = code[i + 1];
    const unsigned reg = (modrm >> 3) & 7;
    const fes_i386::Decoded decoded = oracle.decode(code, 16, code32);
    e.at = i;
    if (state.cr0 & 0xc) {
        e.nm_patch = decoded.undefined;
        return e;
    }
    e.esc = true;
    e.mem = modrm < 0xc0;
    e.length = decoded.length;
    e.status = e.mem ? (op == 0xdd && (reg == 7 || reg == 6)) || (op == 0xd9 && reg == 6) : op == 0xdf && modrm == 0xe0;
    e.keep = e.mem ? (op == 0xdd && (reg == 6 || reg == 4)) || (op == 0xd9 && reg == 4) : op == 0xdb && modrm == 0xe3;
    const bool no_access = e.mem && ((op == 0xd9 && reg >= 1 && reg <= 3) || (op == 0xdb && reg != 0 && reg != 5)
                                     || (op == 0xdd && (reg == 1 || reg == 2 || reg == 3 || reg == 5))
                                     || (op == 0xdf && (reg == 1 || reg == 2 || reg == 3 || reg == 6 || reg == 7)));
    e.skip = no_access || decoded.undefined;
    if (e.mem) e.operand = esc_operand(code, code32, state);
    return e;
}

// ---- The 486 identity against the level-4 oracle ------------------------------------
// The arena's PTEs (Generator::pg_tables): 16 pages from PG_ARENA.
constexpr uint32_t PG_ARENA_PTE = PG_PD + 0x1000 + 4 * (PG_ARENA >> 12), PG_ARENA_PAGES = 16;
// INVLPG FS:[disp32] with a 32-bit address, as Generator::pg_remap writes it.
constexpr uint8_t REMAP_INVLPG[] = {0x64, 0x67, 0x0f, 0x01, 0x3d};
// Whether a store at address is to one of the arena's PTEs and the RTL's
// next instruction, in the program's identity-mapped code, is the INVLPG of
// that PTE's page.
bool remap_invlpg_follows(uint32_t address, const Rtl &rtl) {
    if (address < PG_ARENA_PTE || address >= PG_ARENA_PTE + 4 * PG_ARENA_PAGES) return false;
    const State s = rtl.state();
    const uint32_t next = s.seg[fes_i386::SEG_CS].base + s.eip;
    if (next + sizeof REMAP_INVLPG + 4 > RAM_BYTES) return false;
    for (unsigned i = 0; i < sizeof REMAP_INVLPG; ++i)
        if (rtl.ram[next + i] != REMAP_INVLPG[i]) return false;
    uint32_t target = 0;
    for (unsigned i = 0; i < 4; ++i) target |= uint32_t(rtl.ram[next + sizeof REMAP_INVLPG + i]) << (8 * i);
    return target >> 12 == (PG_ARENA >> 12) + (address - PG_ARENA_PTE) / 4;
}

// The instruction's bytes past its prefixes, whether it has LOCK and 66h.
struct Opcode {
    unsigned at = 0;
    bool lock = false, os = false;
};
Opcode opcode_of(const uint8_t *code) {
    Opcode o;
    for (; o.at < 14 && is_prefix(code[o.at]); ++o.at) {
        o.lock = o.lock || code[o.at] == 0xf0;
        o.os = o.os || code[o.at] == 0x66;
    }
    return o;
}

// The 486 identity's CPUID answers (the RTL's fes_i386_ex.sv cpuid()):
// leaf 0 the highest leaf, 1, and GenuineIntel; leaf 1 the signature 042Bh
// in EAX (Deano, 21 November 2026; fes_i386_pkg.sv I486_SIGNATURE) and
// zeros, EDX's bit 0 clear because a 486SX has no FPU (data book 241731-002
// Table 9-9 and AP-485); every other leaf zeros (data book Appendix B,
// item 3).
constexpr uint32_t I486SX_SIGNATURE = 0x42b;
// What Bochs's one 486, the DX4 (cpu/cpudb/intel/i486dx4.cc), answers to
// every leaf but 0: its leaf 1, EAX 0480h and EDX 1 (an FPU), EBX and ECX 0.
// The level-4 self-check pins these (fes_i486_cases.py cpuid-1, cpuid-2).
constexpr uint32_t DX4_SIGNATURE = 0x480, DX4_EDX = 1;

// The CPUID rule (level 4; README, "The level-4 oracle"). When the oracle's
// step retired a CPUID of a leaf other than 0 with no event, its EAX, EBX,
// ECX and EDX must be the DX4's leaf 1 exactly; they are then set to the
// 486SX's answer for that leaf, which the comparison holds the RTL to. A
// leaf-0 CPUID is compared as any instruction is.
void cpuid_rule(const uint8_t *code, const State &before, const fes_i386::StepResult &result,
                fes_i386::Oracle &oracle, Summary &summary, Mismatches &out) {
    const Opcode o = opcode_of(code);
    if (o.lock || code[o.at] != 0x0f || code[o.at + 1] != 0xa2 || !result.retired || !result.events.empty()) return;
    const uint32_t leaf = before.gpr[fes_i386::REG_EAX];
    if (leaf == 0) return;
    State after = oracle.get_state();
    const std::string at = "@" + hex(before.eip) + ".cpuid-oracle.";
    if (after.gpr[fes_i386::REG_EAX] != DX4_SIGNATURE) out.add(at + "eax", DX4_SIGNATURE, after.gpr[fes_i386::REG_EAX]);
    if (after.gpr[fes_i386::REG_EBX] != 0) out.add(at + "ebx", 0, after.gpr[fes_i386::REG_EBX]);
    if (after.gpr[fes_i386::REG_ECX] != 0) out.add(at + "ecx", 0, after.gpr[fes_i386::REG_ECX]);
    if (after.gpr[fes_i386::REG_EDX] != DX4_EDX) out.add(at + "edx", DX4_EDX, after.gpr[fes_i386::REG_EDX]);
    after.gpr[fes_i386::REG_EAX] = leaf == 1 ? I486SX_SIGNATURE : 0;
    after.gpr[fes_i386::REG_EBX] = after.gpr[fes_i386::REG_ECX] = after.gpr[fes_i386::REG_EDX] = 0;
    oracle.set_state(after);
    ++summary.divergences["cpuid-486sx"];
}

// Counts the 486 forms the oracle's step ran (Summary::i486_forms): the
// form, and "-fault<vector>" when its first event is an exception; CPUID by
// leaf; POPF or POPFD that changed AC; #AC; and a write at CPL 0 to a
// read-only page that WP stopped (#PF, error P and W, not U).
void count_i486_form(const uint8_t *code, const State &before, const State &after,
                     const fes_i386::StepResult &result, Summary &summary) {
    const bool interrupted = !result.events.empty() && (result.events[0].kind == fes_i386::EventKind::ExternalInterrupt
                                                        || result.events[0].kind == fes_i386::EventKind::Nmi);
    const fes_i386::Event *fault = nullptr;
    for (const auto &e : result.events)
        if (e.kind == fes_i386::EventKind::Exception) {
            fault = &e;
            break;
        }
    if (fault && fault->vector == 17) ++summary.i486_forms["ac-fault"];
    // An #AC that a delivery's push raised: the step's events have another
    // before it (a delivery that stayed at CPL 3 on a misaligned stack).
    for (size_t n = 1; n < result.events.size(); ++n)
        if (result.events[n].kind == fes_i386::EventKind::Exception && result.events[n].vector == 17) {
            ++summary.i486_forms["ac-in-delivery"];
            break;
        }
    if (fault && fault->vector == 14 && (fault->error_code & 7) == 3 && (before.cr0 & 0x10000) && !interrupted)
        ++summary.i486_forms["wp-fault"];
    if (interrupted) return;
    const Opcode o = opcode_of(code);
    const uint8_t op = code[o.at], op2 = code[o.at + 1], modrm = code[o.at + 2];
    std::string form;
    if (op == 0x9d) {
        if (!fault && ((before.eflags ^ after.eflags) & 0x40000)) form = "ac-toggle";
    } else if (op == 0x0f) {
        const bool mem = (modrm >> 6) != 3;
        const std::string size = (op2 & 1) == 0 ? "8" : o.os ? "32" : "16";
        if (op2 >= 0xc8 && op2 <= 0xcf) form = o.os ? "bswap32" : "bswap16";
        else if (op2 == 0xc0 || op2 == 0xc1) form = std::string("xadd-") + (mem ? "m" : "r") + size;
        else if (op2 == 0xb0 || op2 == 0xb1)
            form = std::string("cmpxchg-") + (mem ? "m" : "r") + size + (fault ? "" : (after.eflags & 0x40) ? "-equal" : "-unequal");
        else if (op2 == 0x08) form = "invd";
        else if (op2 == 0x09) form = "wbinvd";
        else if (op2 == 0x01 && ((modrm >> 3) & 7) == 7) form = mem ? "invlpg" : "invlpg-reg";
        else if (op2 == 0xa2) {
            const uint32_t leaf = before.gpr[fes_i386::REG_EAX];
            form = leaf == 0 ? "cpuid-0" : leaf == 1 ? "cpuid-1" : "cpuid-2+";
        }
        if (!form.empty() && o.lock) form += "-lock";
    }
    if (form.empty()) return;
    if (fault) form += "-fault" + std::to_string(fault->vector);
    ++summary.i486_forms[form];
}

// Whether gate 17 of the protected-mode IDT leads to CPL 3 from CPL 3: an
// interrupt or trap gate, present, to a present code segment that is
// conforming or of DPL 3 (the #AC delivery loop below). The IDT and the
// descriptor table are read at their linear addresses, which the random
// programs map to themselves.
bool ac_gate_to_cpl3(const State &s, OracleBus &bus) {
    auto byte = [&](uint32_t a) { return a < RAM_BYTES ? bus.ram[a] : uint8_t(0); };
    if (!(s.cr0 & 1) || 17u * 8 + 7 > s.idtr.limit) return false;
    const uint32_t gate = s.idtr.base + 17u * 8;
    const uint8_t access = byte(gate + 5), type = access & 0x1f;
    if (!(access & 0x80) || (type != 0x06 && type != 0x07 && type != 0x0e && type != 0x0f)) return false;
    const uint16_t selector = uint16_t(byte(gate + 2) | byte(gate + 3) << 8);
    if ((selector & 0xfffc) == 0) return false;
    const uint32_t base = selector & 4 ? s.ldtr.base : s.gdtr.base;
    const uint32_t limit = selector & 4 ? s.ldtr.limit : s.gdtr.limit;
    if ((selector & 0xfff8u) + 7 > limit) return false;
    const uint8_t code = byte(base + (selector & 0xfff8u) + 5);
    if (!(code & 0x80) || (code & 0x18) != 0x18) return false;
    return (code & 0x04) || ((code >> 5) & 3) == 3;
}

// Whether the three words below ESP, a real-mode delivery's frame, overlap
// the interrupt table's entry for vector (interrupt-vector-before-push).
bool frame_over_entry(const State &before, unsigned vector) {
    const auto &ss = before.seg[fes_i386::SEG_SS];
    const uint32_t esp = before.gpr[fes_i386::REG_ESP], entry = before.idtr.base + vector * 4;
    for (uint32_t k = 1; k <= 6; ++k) {
        const uint32_t at = ss.base + ((ss.ar & 0x4000) ? esp - k : (esp - k) & 0xffff);
        if (at >= entry && at < entry + 4) return true;
    }
    return false;
}

Outcome lockstep(fes_i386::Oracle &oracle, OracleBus &bus, Rtl &rtl, const std::vector<Entry> &entries,
                 const Fields &label_corpus, uint64_t retire_limit, bool stop_at_exception, Summary &summary,
                 Mismatches &out, uint32_t code_hi = 0, Irq *irq = nullptr, const Code *own = nullptr, bool long_rep_progress = false) {
    Outcome outcome;
    // Raise INTR (or NMI) for the boundary after the instruction at code, on
    // the RTL now; for the oracle in this step, or for a HLT's wake before
    // its next. The handler's NOP counts as special too: an NMI after it
    // meets the one being handled.
    auto raise = [&](const uint8_t *code, uint32_t at, bool wake) {
        if (irq->directed_nmi_only) {
            if (irq->directed_nmi_next < irq->directed_nmi_points.size()
                && at == irq->directed_nmi_points[irq->directed_nmi_next]) {
                ++irq->directed_nmi_next;
                rtl.pic.nmi = true;
                irq->nmi_at = 0;
            }
            return;
        }
        unsigned i = 0;
        while (i < 15 && is_prefix(code[i])) ++i;
        const uint8_t op = code[i];
        const bool edge = op == 0xfb || op == 0xfa || op == 0x17 || op == 0x9d || op == 0xcf ||
                          (op == 0x8e && ((code[i + 1] >> 3) & 7) == 2) || at == irq->handler;
        if (!rtl.pic.intr && (wake || (*irq->random)() % (edge ? 2 : 32) == 0)) {
            irq->vector = uint8_t(8 + (*irq->random)() % 8);
            rtl.pic.intr = true;
            rtl.pic.vector = irq->vector;
            if (wake) irq->intr_next = true;
            else irq->intr_at = 0;
        }
        // No NMI in protected mode, where it would stop the RTL (its
        // delivery through the IDT is not built): a run stops there only on
        // its own instructions.
        const bool nmi = !wake && !irq->nmi_last && !(oracle.get_state().cr0 & 1)
                      && (*irq->random)() % (edge ? 8 : 256) == 0;
        if (nmi) {
            rtl.pic.nmi = true;
            irq->nmi_at = 0;
        }
        irq->nmi_last = nmi;
    };
    uint64_t last_retirement = 0, smc_seen = rtl.smc_restarts;
    bool retired_before = false, branch_before = false, taken_before = false, shift_before = false;
    bool store_before = false, stack_before = false, pop_sp_before = false;
    std::vector<fes_i386::Access> writes_before;  // the oracle's writes in the last retirement's step
    unsigned since_segment = 99;  // retirements since a segment load
    unsigned since_string = 99;   // ... since a string instruction
    bool io_before = false;       // the last retirement was an I/O instruction
    size_t mmio_seen = bus.mmio_log.size();
    uint32_t mixed_from = 0;  // the linear address of the step that bus.mixed_read covers
    bus.mixed_read = false;
    bus.step = rtl.step = 0;
    for (uint64_t step = 0;; ++step) {
        if (step == retire_limit) {
            outcome.limit = true;
            return outcome;
        }
        bus.step = rtl.step = step;
        {
            const State now = oracle.get_state();
            const uint32_t at = now.seg[fes_i386::SEG_CS].base + now.eip;
            if (bus.mmio_window && !clear_of_window(at)) {
                outcome.window_code = true;
                return outcome;
            }
            const size_t pm_h16_bytes = irq && !irq->pm_nmi_handler_bytes.empty() ? irq->pm_nmi_handler_bytes.size() : 2;
            const bool handler = irq && (at - irq->handler < 2 || at - irq->pm_h32 < 2 || at - irq->pm_h16 < pm_h16_bytes
                                         || debug_programs && at - DB_HANDLER < DB_HANDLER_BYTES);
            if (mixed && own && (!(at >= own->lo && at < own->hi) && !handler || (now.eflags & 0x100) && !debug_programs
                                 || bus.mixed_read && at - mixed_from >= 16 && !handler)) {
                outcome.stray = true;
                return outcome;
            }
            bus.mixed_read = false;
            mixed_from = at;
        }
        const State before = oracle.get_state();
        const uint32_t linear = before.seg[fes_i386::SEG_CS].base + before.eip;
        uint8_t code[16];
        for (int i = 0; i < 16; ++i) code[i] = linear + i < RAM_BYTES ? bus.ram[linear + i] : 0xff;
        outcome.code.clear();
        for (int i = 0; i < 12; ++i) outcome.code += (i ? " " : "") + hex(code[i] | 0x100).substr(1);
        if (std::getenv("FES_I386_VERBOSE"))
            std::fprintf(stderr, "step %llu eip %x [%s] esp %x ebp %x ss.base %x cr0 %x gdtr %x/%x\n", (unsigned long long)step,
                         before.eip, outcome.code.c_str(), before.gpr[fes_i386::REG_ESP], before.gpr[fes_i386::REG_EBP],
                         before.seg[fes_i386::SEG_SS].base, before.cr0, before.gdtr.base, before.gdtr.limit);
        const bool code32 = before.seg[fes_i386::SEG_CS].ar & 0x4000;
        // The 387-present rule: with the identity on, the RTL runs the forms
        // this slice builds and the comparison below adds the 387's state at
        // each retirement. A form a later slice builds stops the run as not
        // built, per form rather than at the first ESC.
        if (x87_fitted) {
            unsigned k = 0;
            while (k < 15 && is_prefix(code[k])) ++k;
            // The transcendental rule (x87trans): a compare still waiting
            // for the unit is made before the next ESC or WAIT, which the
            // RTL holds in D until the unit is idle, so the oracle steps
            // that instruction on the resynchronised state.
            if (trans_rule.on && trans_rule.pending && k < 15 && ((code[k] & 0xf8) == 0xd8 || code[k] == 0x9b)) {
                trans_finish(oracle, rtl, summary, out, true);
                if (!out.items.empty()) return outcome;
            }
            if (k < 15 && (code[k] & 0xf8) == 0xd8 && !x87_built_form(code[k], code[k + 1])) {
                ++summary.unbuilt[UNBUILT_X87];
                outcome.unbuilt = UNBUILT_X87;
                return outcome;
            }
            if (trans_rule.on && before.eip >= x87_compare_from && k < 15 && code[k] == 0xd9 && trans_form(code[k + 1]) >= 0) {
                trans_rule.pending = true;
                trans_rule.form = unsigned(trans_form(code[k + 1]));
                trans_rule.eip = before.eip;
                trans_rule.before = oracle.x87_state();
            }
            if (k < 15 && code[k] == 0xdf && (code[k + 1] >> 6) != 3) {
                if (((code[k + 1] >> 3) & 7) == 4) ++summary.x87_fbld;
                if (((code[k + 1] >> 3) & 7) == 6) ++summary.x87_fbstp;
            }
        }
        if (const char *dump = std::getenv("FES_I386_DUMP")) {
            const uint32_t a = uint32_t(std::strtoul(dump, nullptr, 16));
            std::fprintf(stderr, "  dump %x:", a);
            for (uint32_t i = 0; i < 8; ++i) std::fprintf(stderr, " %02x", a + i < RAM_BYTES ? bus.ram[a + i] : 0);
            std::fprintf(stderr, "  cs.sel %x cs.ar %x cs.limit %x rtl.cs %x/%x/%x\n", before.seg[fes_i386::SEG_CS].selector, before.seg[fes_i386::SEG_CS].ar, before.seg[fes_i386::SEG_CS].limit, rtl.state().seg[1].selector, rtl.state().seg[1].ar, rtl.state().seg[1].limit);
        }

        if (irq) {
            if (irq->intr_next) {
                bus.pic.intr = true;
                bus.pic.vector = irq->vector;
                oracle.set_intr(true);
            }
            if (irq->nmi_next) oracle.nmi();
            irq->intr_next = irq->nmi_next = false;
        }
        // Whether the vectors an injected interrupt may take still point at
        // the handler, which is still there.
        // In protected mode, through the program's IDT, a gate as written and
        // its handler as written.
        auto handler_intact = [&](unsigned v, uint32_t h) {
            if (v == 2 && !irq->pm_nmi_handler_bytes.empty()) {
                for (size_t i = 0; i < irq->pm_nmi_handler_bytes.size(); ++i)
                    if (bus.ram[h + uint32_t(i)] != irq->pm_nmi_handler_bytes[i]) return false;
                return true;
            }
            return bus.ram[h] == 0x90 && bus.ram[h + 1] == 0xcf;
        };
        auto intact = [&](unsigned v) {
            if (!irq) return false;
            if (before.cr0 & 1) {
                if (before.idtr.base != irq->pm_idt || before.idtr.limit != irq->pm_idt_limit || v * 8 + 7 > before.idtr.limit
                    || v >= irq->pm_gates.size())
                    return false;
                uint64_t actual = 0;
                for (unsigned i = 0; i < 8; ++i)
                    actual |= uint64_t(bus.ram[irq->pm_idt + v * 8 + i]) << (8 * i);
                if (actual != irq->pm_gates[v]
                    && !(irq->pm_nmi_alt_gate_valid && v == 2 && actual == irq->pm_nmi_alt_gate)) return false;
                if ((actual >> 40 & 0x1f) == 5) return true;  // task gate
                const uint32_t h = (actual >> 43 & 1) ? irq->pm_h32 : irq->pm_h16;
                return handler_intact(v, h);
            }
            if (bus.ram[irq->handler] != 0x90 || bus.ram[irq->handler + 1] != 0xcf) return false;
            for (unsigned i = 0; i < 4; ++i)
                if (bus.ram[v * 4 + i] != irq->entry[i]) return false;
            return true;
        };
        bool intr_intact = intact(bus.pic.vector), nmi_intact = intact(2);

        // The RTL first, so the oracle can raise what it raised part way
        // through a REP string at the same element. Not while the RTL is in
        // HLT: the wake it takes now is this step's, and a line raised for
        // the next would reach it at the same boundary.
        unsigned intr_plan = 0, nmi_plan = 0;  // elements after which to raise it, if not 0
        if (irq && !rtl.top.trace_halt) {
            const bool nmi_before = irq->nmi_last;
            raise(code, linear, false);
            const uint32_t count = rep_count(code, code32, before);
            if (!irq->directed_nmi_only && count > 1) {
                const unsigned span = count - 1 < 16 ? unsigned(count - 1) : 16u;
                if (!rtl.pic.intr && (*irq->random)() % 2) intr_plan = 1 + unsigned((*irq->random)() % span);
                if (irq->nmi_at < 0 && !nmi_before && (*irq->random)() % 8 == 0)
                    nmi_plan = 1 + unsigned((*irq->random)() % span);
            }
        }
        std::function<void()> watch;
        if (intr_plan || nmi_plan) {
            // A REP string's elements on the RTL: each steps ECX at WB.
            watch = [&, ecx = uint32_t(rtl.top.arch_gpr[fes_i386::REG_ECX]), elements = 0u]() mutable {
                if (rtl.top.arch_gpr[fes_i386::REG_ECX] != ecx) {
                    ecx = rtl.top.arch_gpr[fes_i386::REG_ECX];
                    ++elements;
                }
                if (intr_plan && intr_plan == elements && !rtl.pic.intr) {
                    irq->vector = uint8_t(8 + (*irq->random)() % 8);
                    rtl.pic.intr = true;
                    rtl.pic.vector = irq->vector;
                    irq->intr_at = int(elements);
                    intr_plan = 0;
                }
                if (nmi_plan && nmi_plan == elements) {
                    rtl.pic.nmi = true;
                    irq->nmi_at = int(elements);
                    irq->nmi_last = true;
                    nmi_plan = 0;
                }
            };
        }
        const bool verbose = std::getenv("FES_I386_VERBOSE") != nullptr;
        if (verbose && irq)
            std::fprintf(stderr, "  rtl lines intr %d nmi %d, raised at %d %d, plans %u %u\n", rtl.pic.intr, rtl.pic.nmi,
                         irq->intr_at, irq->nmi_at, intr_plan, nmi_plan);
        // Only the directed 1280-element paging case opts in. Other tests
        // retain the original fixed per-retirement watchdog unchanged.
        RepProgress progress{before.gpr[fes_i386::REG_ECX]};
        RepProgress *rep = long_rep_progress && rep_count(code, code32, before) == 0x500 ? &progress : nullptr;
        Rtl::Event event = rtl.next(watch, rep);
        if (verbose && irq) std::fprintf(stderr, "  rtl raised at %d %d\n", irq->intr_at, irq->nmi_at);
        if (verbose)
            std::fprintf(stderr, "  rtl event %d vector %x unbuilt %d error %x\n", int(event), unsigned(rtl.top.trace_vector),
                         int(rtl.top.trace_unbuilt), unsigned(rtl.top.trace_error));
        // The #AC delivery loop (level 4). At CPL 3 outside V86 mode with AM
        // and AC set, a delivery that stays at CPL 3 pushes onto the current
        // stack, and a misaligned push raises #AC, as hardware does (Deano,
        // 21 November 2026; CVE-2015-5307: a ring-3 #AC handler on an
        // unaligned stack never returns from microcode). When gate 17 is
        // also to CPL 3, #AC's own delivery raises #AC again without end:
        // the RTL delivers nothing and times out, as a real CPU never
        // finishes, while Bochs recurses through exception() until the
        // host's stack overflows. Only that shared loop stops the run here,
        // before the oracle steps: the RTL timed out in the delivery of #AC
        // from a step that began at CPL 3 with AM and AC set on a stack
        // that was not dword-aligned, through a gate 17 that leads to CPL 3
        // (ac_gate_to_cpl3).
        if (i486 && event == Rtl::Event::Timeout && rtl.top.trace_vector == 17 && before.cpl == 3
            && !(before.eflags & 0x20000) && (before.eflags & 0x40000) && (before.cr0 & 0x40000)
            && (before.gpr[fes_i386::REG_ESP] & 3) && ac_gate_to_cpl3(before, bus)) {
            outcome.ac_loop = true;
            ++summary.i486_forms["ac-delivery-loop"];
            return outcome;
        }

        // The oracle raises each line the RTL raised as element m retired
        // after its iteration m + 1; one the step does not reach, before its
        // next step.
        struct HookGuard {
            fes_i386::Oracle &oracle;
            ~HookGuard() { oracle.set_iteration_hook({}); }
        } hook_guard{oracle};
        unsigned iterations = 0;
        if (irq)
            oracle.set_iteration_hook([&](unsigned n) {
                iterations = n;
                if (irq->intr_at >= 0 && n == unsigned(irq->intr_at) + 1) {
                    bus.pic.intr = true;
                    bus.pic.vector = irq->vector;
                    oracle.set_intr(true);
                    intr_intact = intact(irq->vector);
                    irq->intr_at = -1;
                }
                if (irq->nmi_at >= 0 && n == unsigned(irq->nmi_at) + 1) {
                    oracle.nmi();
                    nmi_intact = intact(2);
                    irq->nmi_at = -1;
                }
            });
        bus.io.log.clear();
        // The no-387 rule (EscStep). A step it moves past retires nothing
        // but the instruction: no event may be due at its boundary.
        const EscStep esc = esc_step(code, code32, before, oracle);
        // The V86 IOPL rule: in V86 mode below IOPL 3 the 386 raises #GP(0)
        // for a LOCK, as its manual has it, where Bochs runs the instruction;
        // and for POPF and POPFD before their pop, as its microcode tests
        // IOPL first (80386 microcode_notes.txt, 7FB), where Bochs pops
        // first, so a stack fault comes first (docs/i386-cpu-design.md, V86
        // mode). There the oracle steps CLI in the opcode's place, with each
        // LOCK an ES override: in V86 mode below IOPL 3 Bochs raises #GP(0)
        // for CLI before any operand, so the two deliveries, their frames
        // and the states after them are compared as for any fault. An
        // encoding Bochs rejects as #UD (an invalid LOCK) steps as written.
        unsigned v86_gp = 0;  // the opcode's byte + 1, when the rule applies
        if ((before.cr0 & 1) && (before.eflags & 0x20000) && ((before.eflags >> 12) & 3) != 3) {
            unsigned k = 0;
            bool lock = false;
            for (; k < 15 && is_prefix(code[k]); ++k) lock = lock || code[k] == 0xf0;
            if (k < 15 && (lock || code[k] == 0x9d) && !oracle.decode(code, 16, code32).undefined) v86_gp = k + 1;
        }
        // #1730's rules, where the 386 runs what Bochs at CPU level 3 rejects
        // as #UD (divergences.toml umov, mov-tr). umov: UMOV (0F 10-13) is the
        // 386's MOV (88h-8Bh), so the oracle steps that MOV with a REP prefix
        // in the 0Fh's place, the same length, which neither CPU heeds on a
        // MOV. tr: MOV to and from TR4-TR7. Above CPL 0 (V86 mode included)
        // the oracle steps MOV r32, CR0 with the same r/m (0F 20 /r), whose
        // #GP(0) Bochs raises before any operand as the 386 raises MOV
        // TRn's (microcode_notes.txt 391, 3B6). At CPL 0 it steps MOV of the
        // r/m register to itself (F3 89 /r), and the testbench's TR4-TR7
        // (rtl.trn) give a read's result, set on the oracle after the step,
        // or take a write's value. A LOCK is #UD on both sides as written.
        std::vector<std::pair<unsigned, uint8_t>> undoc;
        // A 486 has TR3 too (PRM 21.3.3), and Bochs's level 4 still rejects
        // every MOV TRn.
        const unsigned tr_first = i486 ? 3 : 4;
        int tr_read = -1, tr_write = -1;  // the TR4-TR7 index a CPL-0 MOV TRn reads or writes
        unsigned tr_rm = 0;
        {
            unsigned k = 0;
            bool lock = false;
            for (; k < 13 && is_prefix(code[k]); ++k) lock = lock || code[k] == 0xf0;
            const unsigned reg = (code[k + 2] >> 3) & 7;
            if (!lock && !v86_gp && code[k] == 0x0f && (code[k + 1] & 0xfc) == 0x10) {
                undoc = {{k, 0xf3}, {k + 1, uint8_t(0x88 | (code[k + 1] & 3))}};
                ++summary.divergences["umov"];
            } else if (!lock && !v86_gp && code[k] == 0x0f && (code[k + 1] == 0x24 || code[k + 1] == 0x26) && reg >= tr_first) {
                tr_rm = code[k + 2] & 7;
                if ((before.cr0 & 1) && (before.cpl != 0 || (before.eflags & 0x20000))) {
                    undoc = {{k + 1, 0x20}, {k + 2, uint8_t(0xc0 | tr_rm)}};
                } else {
                    undoc = {{k, 0xf3}, {k + 1, 0x89}, {k + 2, uint8_t(0xc0 | tr_rm << 3 | tr_rm)}};
                    (code[k + 1] == 0x24 ? tr_read : tr_write) = int(reg - tr_first);
                }
                ++summary.divergences["mov-tr"];
            }
        }
        // The x87 pointers and opcode before an ESC with a memory operand,
        // for x87_fault_rule.
        bool x87_memform = false;
        fes_i386::X87Pointers x87_ptr_before;
        uint16_t x87_op_before = 0;
        if (x87_fitted) {
            unsigned k = 0;
            while (k < 14 && is_prefix(code[k])) ++k;
            x87_memform = (code[k] & 0xf8) == 0xd8 && code[k + 1] < 0xc0;
            if (x87_memform) {
                x87_ptr_before = oracle.x87_pointers();
                x87_op_before = oracle.x87_state().opcode;
            }
        }
        fes_i386::StepResult result;
        if (!undoc.empty()) {
            uint8_t was[3];
            for (size_t i = 0; i < undoc.size(); ++i) {
                was[i] = bus.ram[linear + undoc[i].first];
                bus.ram[linear + undoc[i].first] = undoc[i].second;
                oracle.invalidate(linear + undoc[i].first, 1);
            }
            result = oracle.step();
            for (size_t i = 0; i < undoc.size(); ++i) {
                bus.ram[linear + undoc[i].first] = was[i];
                oracle.invalidate(linear + undoc[i].first, 1);
            }
            const bool done = result.retired && (result.events.empty() || result.events[0].kind != fes_i386::EventKind::Exception);
            if (done && tr_write >= 0) rtl.trn[size_t(tr_write)] = before.gpr[tr_rm];
            if (done && tr_read >= 0) {
                State after = oracle.get_state();
                after.gpr[tr_rm] = rtl.trn[size_t(tr_read)];
                oracle.set_state(after);
            }
        } else if (v86_gp) {
            uint8_t was[15];
            for (unsigned i = 0; i < v86_gp; ++i) {
                was[i] = bus.ram[linear + i];
                bus.ram[linear + i] = i + 1 == v86_gp ? 0xfa : was[i] == 0xf0 ? 0x26 : was[i];
            }
            oracle.invalidate(linear, v86_gp);
            result = oracle.step();
            for (unsigned i = 0; i < v86_gp; ++i) bus.ram[linear + i] = was[i];
            oracle.invalidate(linear, v86_gp);
        } else if (esc.esc && esc.skip) {
            if (irq || (before.eflags & 0x100) || !esc.length)
                out.add(hex(before.eip) + ".no387-skip-unsupported", 0, 1);
            State next = before;
            next.eip = before.eip + esc.length;
            oracle.set_state(next);
            fes_i386::X87Pointers pointers = oracle.x87_pointers();
            pointers.ip = before.eip;
            pointers.cs = before.seg[fes_i386::SEG_CS].selector;
            if (esc.mem) {
                pointers.dp = esc.operand.offset;
                pointers.ds = before.seg[esc.operand.seg].selector;
            }
            oracle.set_x87_pointers(pointers);
            result.retired = true;
            result.eip_before = before.eip;
            ++summary.no387_skips;
        } else if (esc.nm_patch) {
            const uint32_t at = linear + esc.at;
            const uint8_t was[2] = {bus.ram[at], bus.ram[at + 1]};
            if (was[1] >= 0xc0) {
                bus.ram[at] = 0xd9;
                bus.ram[at + 1] = 0xd0;
            } else {
                bus.ram[at] = 0xd9;
                bus.ram[at + 1] = uint8_t(was[1] & 0xc7);
            }
            oracle.invalidate(at, 2);
            result = oracle.step();
            bus.ram[at] = was[0];
            bus.ram[at + 1] = was[1];
            oracle.invalidate(at, 2);
            ++summary.no387_rule;
        } else {
            const fes_i386::X87Pointers kept = oracle.x87_pointers();
            if (esc.esc) oracle.empty_socket(esc.status);
            result = oracle.step();
            if (esc.keep) oracle.set_x87_pointers(kept);
            if (esc.esc) oracle.empty_socket(false);
        }
        if (esc.esc) ++summary.no387_rule;
        // The ICEBP rule (#1730; divergences.toml icebp-gd): the 386's ICEBP
        // clears DR7.GD (microcode_notes.txt 94C) before its delivery reads
        // the gate, as the RTL does; Bochs's INT1 leaves it. When the
        // oracle's step started ICEBP's delivery (its first event INT 1's),
        // GD is cleared on the oracle too.
        if ((before.dr7 & 0x2000) && !result.events.empty()
            && result.events[0].kind == fes_i386::EventKind::SoftwareInterrupt && result.events[0].vector == 1) {
            unsigned k = 0;
            while (k < 15 && is_prefix(code[k])) ++k;
            if (k < 15 && code[k] == 0xf1) {
                State after = oracle.get_state();
                after.dr7 &= ~0x2000u;
                oracle.set_state(after);
                ++summary.divergences["icebp-gd"];
            }
        }
        // The 486 identity against the level-4 oracle: its forms counted, and
        // the CPUID rule.
        if (i486) {
            count_i486_form(code, before, oracle.get_state(), result, summary);
            cpuid_rule(code, before, result, oracle, summary, out);
        }
        if (irq) {
            oracle.set_iteration_hook({});
            irq->intr_next = irq->intr_at >= 0;
            irq->nmi_next = irq->nmi_at >= 0;
            irq->intr_at = irq->nmi_at = -1;
            if (verbose)
                std::fprintf(stderr, "  oracle iterations %u, next intr %d nmi %d\n", iterations, irq->intr_next,
                             irq->nmi_next);
        }
        if (verbose)
            for (const auto &e : result.events)
                std::fprintf(stderr, "  event %d vector %x error %x writes_before %u\n", int(e.kind), e.vector,
                             e.error_code, e.writes_before);
        if (irq && !bus.pic.intr) oracle.set_intr(false);  // its INTA dropped it
        const std::string at = "@" + hex(before.eip) + ".";
        // Under queue16 an instruction may run bytes from before a store.
        if (rtl.stale && !rtl.top.queue16) out.add(at + "stale-fetch." + hex(*rtl.stale), 0, 1);
        rtl.stale.reset();

        // Do not compare the oracle's partial REP step with the RTL's
        // completed one. Check each overlapping byte that made Bochs stop
        // before ending the run, so a missing, misaddressed or wrong-valued
        // RTL self-store still fails.
        const std::set<uint32_t> rep_self_writes =
            event == Rtl::Event::Retired && !rtl.top.trace_exception && !rtl.top.trace_unimplemented
                ? rep_self_store_writes(own, code, code32, before, result, oracle)
                : std::set<uint32_t>{};
        if (!rep_self_writes.empty()) {
            outcome.code_store = true;
            outcome.rep_self_store = true;
            for (uint32_t address : rep_self_writes) {
                if (!rtl.step_writes.count(address)) {
                    out.add(at + "rep-self-write-address." + hex(address), 1, 0);
                    continue;
                }
                if (address >= RAM_BYTES) {
                    out.add(at + "rep-self-write-value." + hex(address), 1, 0);
                    continue;
                }
                const auto write = rtl.step_first_write_values.find(address);
                if (write == rtl.step_first_write_values.end()) {
                    out.add(at + "rep-self-write-value." + hex(address), bus.ram[address], 0);
                } else if (write->second != bus.ram[address]) {
                    out.add(at + "rep-self-write-value." + hex(address), bus.ram[address], write->second);
                }
            }
            return outcome;
        }

        // The oracle's first exception, and the vector the step takes: that,
        // or a software interrupt's. external: an INTR's or NMI's, which the
        // step takes before its instruction. interrupted: the step's first
        // event is that one, so it runs no instruction; what follows is a
        // fault of its delivery.
        unsigned oracle_exceptions = 0;
        int vector = -1, taken = -1, external = -1;
        for (const auto &e : result.events) {
            if (e.kind == fes_i386::EventKind::Exception && oracle_exceptions++ == 0) vector = e.vector;
            if (e.kind == fes_i386::EventKind::SoftwareInterrupt && taken < 0) taken = e.vector;
            if ((e.kind == fes_i386::EventKind::ExternalInterrupt || e.kind == fes_i386::EventKind::Nmi) &&
                external < 0)
                external = e.vector;
        }
        const bool interrupted = !result.events.empty() &&
                                 (result.events[0].kind == fes_i386::EventKind::ExternalInterrupt ||
                                  result.events[0].kind == fes_i386::EventKind::Nmi);
        if (interrupted) taken = external;
        else if (vector >= 0) taken = vector;

        // Fields this instruction leaves to the corpus. An entry that leaves it
        // every field also decides whether it faults: the RTL's outcome stands,
        // and the oracle takes the RTL's state and memory.
        // An interrupt's step runs no instruction, so only the entries for
        // every opcode apply (interrupt-vector-before-push).
        Fields skip = label_corpus;
        const Facts fact = facts(code, code32, before, taken, bus);
        for (const Entry &e : entries) {
            if (!e.corpus || (!e.stems.empty() && (interrupted || !e.stems.count(fact.stem)))) continue;
            bool holds = true;
            for (const auto &p : e.when) holds = holds && fact.predicates.count(p);
            if (!holds) continue;
            for (const auto &field : e.fields) skip.add(field);
            ++summary.divergences[e.id];
        }
        if (v86_gp && !interrupted) ++summary.divergences["v86-iopl-gp"];

        // A fault of the first fetch at a transfer's target: Bochs takes it
        // within the transfer's step (an interrupt's or exception's handler,
        // #1663, or a task switch's new task, whose EIP past CS's limit
        // Bochs checks there too); the RTL, as the 386, at its next fetch,
        // its next event. When the RTL's transfer ends without the oracle's
        // last exception, that next event is taken into the step: its
        // delivery of that vector, with the transfer's writes and I/O. The
        // exception must be the fetch's at the RTL's new CS:EIP: a #PF with
        // that address in the oracle's CR2, or #GP(0) with EIP past CS's
        // limit; and no divergence entry decides the step.
        const State rtl_after = rtl.state();
        const auto &last_event = result.events.empty() ? fes_i386::Event{} : result.events.back();
        const bool fetch_fault =
            last_event.vector == 14 && oracle.get_state().cr2 == rtl_after.seg[fes_i386::SEG_CS].base + rtl_after.eip
            || last_event.vector == 13 && last_event.error_code == 0 && rtl_after.eip > rtl_after.seg[fes_i386::SEG_CS].limit;
        if (event == Rtl::Event::Retired && !result.events.empty() && !skip.all
            && last_event.kind == fes_i386::EventKind::Exception && fetch_fault
            && !(rtl.top.trace_exception && rtl.top.trace_vector == last_event.vector)
            && (rtl.top.trace_exception || rtl_after.tr.selector != before.tr.selector)) {
            const std::set<uint32_t> writes = rtl.step_writes;
            const auto io_log = rtl.io.log;
            const Rtl::Event again = rtl.next();
            rtl.step_writes.insert(writes.begin(), writes.end());
            rtl.io.log.insert(rtl.io.log.begin(), io_log.begin(), io_log.end());
            if (again == Rtl::Event::Retired && rtl.top.trace_exception
                && rtl.top.trace_vector == result.events.back().vector)
                ++summary.fetch_rule;
            event = again;
        }

        // Every byte the oracle writes is cleared after the run.
        for (const auto &w : result.writes)
            for (unsigned i = 0; i < w.length; ++i) rtl.written.insert(write_key(w.physical + i));
        // An injected interrupt through a vector entry the program rewrote,
        // or to a handler it wrote over, runs data from here: stop. (Bochs's
        // step also takes a fault of what it fetches there.)
        if (external >= 0 && !(external == 2 ? nmi_intact : intr_intact)) {
            outcome.vector_moved = true;
            return outcome;
        }
        const bool delivered = event == Rtl::Event::Retired && rtl.top.trace_exception;
        // A fault in a delivery (the INT's, an interrupt's or an exception's):
        // the oracle's last event is what both deliver, a double fault when
        // both faults are contributory. What the step wrote before that
        // delivery began may be partly the oracle's alone: the RTL checks
        // each slot of a far CALL or a delivery before it pushes, as the
        // 386EX does, where Bochs pushes and then faults.
        const fes_i386::Event *last = result.events.empty() ? nullptr : &result.events.back();
        const bool nested = result.events.size() >= 2 && last->kind == fes_i386::EventKind::Exception;
        // Something this build does not build in protected mode stops the
        // RTL as not built, with its reason, and ends the run: a far JMP
        // through a call gate, a 16-bit stack slot past 64 KiB. The
        // oracle's step must show the like: a fault first, or the transfer.
        // The 16-bit stack slot is not compared with the oracle's step.
        if (event == Rtl::Event::Unimplemented && rtl.top.trace_unbuilt != 0) {
            const unsigned why = rtl.top.trace_unbuilt;
            const State now = oracle.get_state();
            const bool faulted = vector >= 0;
            // why_e: 1 a far JMP through a call gate, 2 a 16-bit stack slot
            // past 64 KiB.
            const bool like = faulted
                           || why == 1 && now.seg[fes_i386::SEG_CS].selector != before.seg[fes_i386::SEG_CS].selector
                           || why == 2;
            if (!like) out.add(at + "unbuilt." + std::to_string(why), 0, 1);
            ++summary.unbuilt[int(why)];
            outcome.unbuilt = int(why);
            return outcome;
        }
        if (result.shutdown) {
            // A fault in a double fault's delivery: shutdown, with nothing of
            // the instruction retired and nothing of the deliveries written.
            // An entry that leaves every field to the corpus may let the
            // instruction transfer part way first (a PUSHA or POPA whose
            // slots straddle the wrap); flags an entry leaves to the corpus
            // may have changed first (a divide error's).
            if (event != Rtl::Event::Shutdown) out.add(at + "shutdown", 1, uint32_t(event));
            if (!skip.all) {
                // What the instruction did before its fault may stand:
                // ENTER's pushes, a REP string's elements with their steps of
                // ESI, EDI and ECX, LODS's eAX and CMPS's and SCAS's flags,
                // which the oracle's state shows. Each byte the RTL wrote,
                // the oracle wrote before its first delivery, a fault's or an
                // INT's, and with the same value unless the oracle wrote it
                // again after (the part of a frame it pushed). The RTL may
                // write less: a far CALL or INT that checks its slots before
                // its pushes, as the 386EX does, writes none of them. Nothing
                // of a delivery is written.
                // A task switch that committed on the way (TR changed: the
                // instruction's own, or a delivery's through a task gate)
                // leaves the new task's state and the old task's save on
                // both sides: each byte the RTL wrote the oracle wrote too,
                // with its value, and the state is the oracle's.
                const State oracle_now = oracle.get_state();
                const size_t own = result.events.empty() ? result.writes.size() : result.events[0].writes_before;
                std::set<uint32_t> own_writes, later_writes;
                for (size_t k = 0; k < result.writes.size(); ++k)
                    for (unsigned i = 0; i < result.writes[k].length; ++i)
                        (k < own ? own_writes : later_writes).insert(write_key(result.writes[k].physical + i));
                const bool switched = oracle_now.tr.selector != before.tr.selector;
                // An IRET with NT set saved the old task before its back link
                // faulted (iret_save_rule): the oracle takes those bytes.
                unsigned ipfx = 0;
                while (ipfx < 15 && is_prefix(code[ipfx])) ++ipfx;
                const bool iret_nt = (before.cr0 & 1) && !(before.eflags & 0x20000) && (before.eflags & 0x4000)
                                  && code[ipfx] == 0xcf && !interrupted;
                const uint32_t tss_lo = before.tr.base, tss_hi = tss_lo + ((before.tr.ar & 0x08) ? 0x5eu : 0x2au);
                for (uint32_t address : rtl.step_writes) {
                    if (iret_nt && address >= tss_lo && address < tss_hi && !own_writes.count(address)
                        && !later_writes.count(address) && address < RAM_BYTES) {
                        bus.ram[address] = rtl.ram[address];
                        oracle.invalidate(address, 1);
                        ++summary.iret_save_rule;
                        continue;
                    }
                    if (switched ? !own_writes.count(address) && !later_writes.count(address) : !own_writes.count(address))
                        out.add(at + "fault-write", address, address < RAM_BYTES ? rtl.ram[address] : 0);
                    else if ((switched || !later_writes.count(address)) && address < RAM_BYTES
                             && bus.ram[address] != rtl.ram[address])
                        out.add(at + "fault-write." + hex(address), bus.ram[address], rtl.ram[address]);
                }
                State want = switched ? oracle_now : before;
                // After a switch, the oracle's deliveries set RF and clear
                // TF, IF and NT before their faults, which the RTL's make
                // only at their jumps: those four are the RTL's.
                if (switched) want.eflags = (oracle_now.eflags & ~0x14300u) | (rtl.state().eflags & 0x14300u);
                // A #DB whose delivery shut down has set DR6's bits and
                // cleared GD on both sides first (DR6 kept: dr6_rule).
                if (!result.events.empty() && result.events[0].kind == fes_i386::EventKind::Exception
                    && result.events[0].vector == 1) {
                    want.dr6 = oracle_now.dr6 | (before.dr6 & 0xf00f);
                    want.dr7 = oracle_now.dr7;
                }
                if (!switched) {
                    for (int r : {fes_i386::REG_EAX, fes_i386::REG_ECX, fes_i386::REG_ESI, fes_i386::REG_EDI})
                        want.gpr[r] = oracle_now.gpr[r];
                    // The arithmetic flags: the oracle's delivery sets RF and
                    // clears IF before its second fault. A #PF on the way
                    // wrote CR2 on both sides.
                    want.eflags = (before.eflags & ~0x8d5u) | (oracle_now.eflags & 0x8d5u);
                    want.cr2 = oracle_now.cr2;
                }
                compare(want, rtl.state(), skip, at, out);
            }
            outcome.shutdown = true;
            return outcome;
        }
        if (nested && !skip.all) {
            if (!delivered) {
                // interrupt-vector-before-push, nested: in real mode the first
                // delivery's frame overwrote the entry of the vector the
                // oracle then delivered (a #DF's, after a fault in a delivery
                // whose frame lies over the table). Bochs pushes before it
                // reads a vector, so it read the frame as that vector; the
                // RTL, as the 386EX, reads first and writes nothing of a
                // delivery that faults. The run stops: past here the oracle
                // runs from the pushed words.
                if (!(before.cr0 & 1) && frame_over_entry(before, last->vector)) {
                    ++summary.divergences["interrupt-vector-before-push"];
                    outcome.vector_moved = true;
                    return outcome;
                }
                out.add(at + "nested", last->vector, event == Rtl::Event::Retired ? 0xffu : 0xfeu);
                return outcome;
            }
            if (rtl.top.trace_vector != last->vector) out.add(at + "nested-vector", last->vector, rtl.top.trace_vector);
            ++summary.nested;
        }
        // An entry that leaves every field to the corpus decides whether the
        // instruction faults: the RTL's outcome, a delivery or a retirement,
        // stands, and the oracle takes its state and memory below.
        if (nested && !skip.all) {
        } else if (vector >= 0 && !skip.all) {
            if (!delivered) {
                out.add(at + (event == Rtl::Event::Unimplemented ? "unimplemented" : "exception"), uint32_t(vector),
                        event == Rtl::Event::Retired ? 0xffu : 0xfeu);
                return outcome;
            }
            if (rtl.top.trace_vector != vector) out.add(at + "vector", uint32_t(vector), rtl.top.trace_vector);
        } else if (interrupted) {
            if (!delivered) {
                out.add(at + "interrupt", uint32_t(external), event == Rtl::Event::Retired ? 0xffu : 0xfeu);
                return outcome;
            }
            if (rtl.top.trace_vector != external) out.add(at + "vector", uint32_t(external), rtl.top.trace_vector);
            ++(external == 2 ? summary.nmis : summary.external_interrupts);
            summary.rep_interrupts += iterations > 0;
        } else if (delivered && !skip.all) {
            out.add(at + "unexpected-exception", 0, rtl.top.trace_vector);
            return outcome;
        }
        if (delivered && (before.cr0 & 1))
            ++summary.pm_deliveries[int(rtl.top.trace_vector) + (interrupted && !nested && external != 2 ? 256 : 0)];
        if (const uint32_t limit = before.seg[fes_i386::SEG_CS].limit; limit != 0xffff && limit != 0xffffffff) {
            const std::string mode = before.cr0 & 1 ? "pm" : "real";
            if (event == Rtl::Event::Retired && !delivered) ++summary.cs_limit[mode + "-retired"];
            else if (delivered && rtl.top.trace_vector == 13 && !interrupted) ++summary.cs_limit[mode + "-gp"];
        }
        if (event == Rtl::Event::Unimplemented) {
            out.add(at + "unimplemented", 0, 1);
            return outcome;
        }
        if (event != Rtl::Event::Retired) {
            out.add(at + "timeout", 0, 0);
            return outcome;
        }
        ++summary.retirements;
        if (delivered) {
            retired_before = false;
        } else {
            unsigned prefixes = 0;
            while (prefixes < 15 && is_prefix(code[prefixes])) ++prefixes;
            const uint8_t op = code[prefixes];
            const MemUse use = mem_use(code);
            const bool xchg = op == 0x86 || op == 0x87 || (op >= 0x91 && op <= 0x97);
            const bool muldiv = is_muldiv(code);
            // Group 7 and the CR moves run several uops or wait on T1, and
            // so do protected-mode segment loads, far transfers, INT n,
            // IRET and the system-segment instructions (microcode).
            const uint8_t op2 = code[prefixes + 1];
            const bool system = (op == 0x0f && (op2 == 0x01 || op2 == 0x20 || op2 == 0x22))
                             || ((before.cr0 & 1) && (loads_segment(code) || op == 0xea || op == 0x9a || op == 0xca ||
                                                      op == 0xcb || (op >= 0xcc && op <= 0xcf) || op == 0x63 ||
                                                      (op == 0x0f && op2 <= 0x03) ||
                                                      (op == 0xff && (((op2 >> 3) & 7) == 5 || ((op2 >> 3) & 7) == 3))));
            if (retired_before) {
                auto &gaps = branch_before ? (taken_before ? summary.gap_after_taken : summary.gap_after_not_taken)
                           : system ? summary.gap_several
                           : io_before ? summary.gap_after_io
                           : since_string < 6 ? summary.gap_after_string
                           : prefixes > 1 ? summary.gap_prefixed
                           : use.any() && since_segment < 6 ? summary.gap_after_segment
                           : op == 0x8c ? summary.gap_selector
                           : use.reads && store_before ? (store_meets(writes_before, result.reads)
                                                              ? summary.gap_store_load : summary.gap_store_other)
                           : stack_before && !pop_sp_before && stack_use(code).any() && op != 0xe8 && op != 0x9a &&
                                     op != 0xca && op != 0xcb && op != 0xc9 && op != 0x54 && op != 0x5c &&
                                     op != 0x60 && op != 0x61 && (op < 0xcc || op > 0xcf) && op != 0xff &&
                                     op != 0x8f && op != 0xc8
                               ? summary.gap_stack_stack
                           : op == 0x8d || use.any() ? summary.gap_address
                           : xchg || muldiv || is_io(op) ? summary.gap_several
                           : stack_before ? summary.gap_after_stack
                           : shift_before ? (consumes_flags(code) ? summary.gap_shift_consumer : summary.gap_after_shift)
                           : store_before ? summary.gap_after_store
                                          : summary.gap_sequential;
                // A wait for memory near the gap makes it memory's. D
                // waiting for the front end since the instruction could
                // have issued (five cycles before the last retirement: D to
                // WB) makes it fetch's: a predicted branch's bubble, or a
                // fetch check's replay.
                const bool mem_wait = rtl.last_mem_wait + 16 >= last_retirement;
                const bool fe_wait = rtl.last_fe_wait + 5 >= last_retirement;
                const bool smc = rtl.smc_restarts != smc_seen;
                ++(smc ? summary.gap_smc : rtl.md_waits ? summary.gap_several : mem_wait ? summary.gap_memory
                   : fe_wait ? summary.gap_fetch : gaps)[rtl.cycles - last_retirement];
            }
            // A string's or ENTER's last store is one of several uops, and
            // what follows a string may wait for its ESI, EDI and ECX.
            store_before = use.writes && !xchg && op != 0x8f && !is_string(op) && op != 0xc8;
            writes_before = result.writes;
            stack_before = stack_use(code).any();
            pop_sp_before = op == 0x5c || op == 0x61 || (op == 0x8f && code[prefixes + 1] == 0xc4);
            since_segment = loads_segment(code) ? 0 : since_segment + 1;
            since_string = is_string(op) ? 0 : since_string + 1;
            io_before = is_io(op);
            retired_before = true;
            branch_before = branch_taken(code, before, code32, taken_before);
            shift_before = is_shift(code);
            last_retirement = rtl.cycles;
            smc_seen = rtl.smc_restarts;
        }
        rtl.md_waits = 0;

        {
            // The bytes each side wrote, and their values, unless an entry
            // leaves memory to the corpus: then the oracle takes the RTL's.
            std::set<uint32_t> oracle_writes;
            for (const auto &w : result.writes)
                for (unsigned i = 0; i < w.length; ++i) oracle_writes.insert(write_key(w.physical + i));
            // ARPL that raises no RPL writes nothing (divergence
            // arpl-no-write-no-fault), but Bochs reads its memory operand as a
            // read-modify-write, which the adapter logs as a write of the
            // bytes unchanged: with ZF clear after it, there is no write.
            {
                unsigned i = 0;
                while (i < 15 && is_prefix(code[i])) ++i;
                if (code[i] == 0x63 && (code[i + 1] >> 6) != 3 && result.events.empty() && !(oracle.get_state().eflags & 0x40))
                    oracle_writes.clear();
                // An m80 store that faults (x87_partial_rule): the eight
                // bytes Bochs's qword wrote before its word faulted, where
                // the RTL, as the 386, wrote none of the operand.
                const unsigned reg = (code[i + 1] >> 3) & 7;
                const bool m80_store = x87_fitted && code[i + 1] < 0xc0
                                    && (code[i] == 0xdb && reg == 7 || code[i] == 0xdf && reg == 6);
                const auto fault = std::find_if(result.events.begin(), result.events.end(), [](const fes_i386::Event &e) {
                    return e.kind == fes_i386::EventKind::Exception;
                });
                if (m80_store && fault != result.events.end() && fault->writes_before == 1
                    && result.writes[0].length == 8) {
                    bool rtl_wrote = false;
                    for (unsigned b = 0; b < 8; ++b) rtl_wrote = rtl_wrote || rtl.step_writes.count(write_key(result.writes[0].physical + b));
                    if (!rtl_wrote) {
                        for (unsigned b = 0; b < 8; ++b) {
                            const uint32_t address = write_key(result.writes[0].physical + b);
                            if (address < RAM_BYTES) bus.ram[address] = rtl.ram[address];
                            oracle.invalidate(address, 1);
                            oracle_writes.erase(address);
                        }
                        ++summary.x87_partial_rule;
                    }
                }
            }
            if (skip.has("ram")) {
                std::set<uint32_t> both = oracle_writes;
                both.insert(rtl.step_writes.begin(), rtl.step_writes.end());
                for (uint32_t address : both) {
                    if (address < RAM_BYTES) bus.ram[address] = rtl.ram[address];
                    oracle.invalidate(address, 1);
                }
            } else {
                // A delivery's pushed FLAGS image may differ in the flags an
                // entry leaves to the corpus (stack.flags): the oracle takes
                // the RTL's. It is the delivery's first push, or its third
                // to an inner privilege (after SS and ESP), at the physical
                // address the oracle wrote it (paging included).
                if (delivered && skip.stack_flags && last) {
                    const bool inner = (before.cr0 & 1) && oracle.get_state().cpl < before.cpl;
                    const size_t slot = last->writes_before + (inner ? 2 : 0);
                    for (uint32_t k = 0; k < 2 && slot < result.writes.size(); ++k) {
                        const uint32_t at = write_key(result.writes[slot].physical + k);
                        const uint8_t mask = uint8_t(skip.stack_flags >> (8 * k));
                        if (at < RAM_BYTES && oracle_writes.count(at) && !((bus.ram[at] ^ rtl.ram[at]) & ~mask)) {
                            bus.ram[at] = rtl.ram[at];
                            oracle.invalidate(at, 1);
                        }
                    }
                }
                // A #DB fault's EFLAGS image: the 386 pushes EFLAGS as it is
                // (BREAKPOINT_CMN goes to INTERRUPT_X past FAULT's RF set),
                // so an instruction that runs with RF set (after an IRETD
                // that set it) and takes GD's #DB pushes RF set, where Bochs
                // has cleared RF before the instruction ran (db_rf_rule;
                // divergences.toml db-frame-rf). Its first push, or its third
                // to an inner privilege, a 32-bit image's byte 2.
                if (delivered && last && last->kind == fes_i386::EventKind::Exception && last->vector == 1
                    && (before.eflags & 0x10000) && (before.cr0 & 1)) {
                    const bool inner = oracle.get_state().cpl < before.cpl;
                    const size_t slot = last->writes_before + (inner ? 2 : 0);
                    if (slot < result.writes.size() && result.writes[slot].length == 4) {
                        const uint32_t rf_at = write_key(result.writes[slot].physical + 2);
                        if (rf_at < RAM_BYTES && oracle_writes.count(rf_at) && !(rtl.ram[rf_at] & 1))
                            out.add(at + "db-frame-rf", 1, 0);
                        else if (rf_at < RAM_BYTES && oracle_writes.count(rf_at) && (bus.ram[rf_at] ^ rtl.ram[rf_at]) == 1) {
                            bus.ram[rf_at] = rtl.ram[rf_at];
                            oracle.invalidate(rf_at, 1);
                            ++summary.db_rf_rule;
                        }
                    }
                }
                unsigned pfx = 0;
                while (pfx < 15 && is_prefix(code[pfx])) ++pfx;
                const bool far_call = code[pfx] == 0x9a || code[pfx] == 0xff && ((code[pfx + 1] >> 3) & 7) == 3;
                // An IRET with NT set (a return from a nested task) that
                // faults: the 386 saves the old task in its TSS before it
                // reads and checks the back link (reenigne/x86_microcode
                // 80386 65F-667), and so does the RTL; Bochs checks first
                // and writes nothing. The oracle takes the RTL's bytes in the
                // old TSS (TR's base to its last field).
                const bool iret_task = (before.cr0 & 1) && !(before.eflags & 0x20000) && (before.eflags & 0x4000)
                                    && code[pfx] == 0xcf && vector >= 0 && !interrupted;
                if (iret_task) {
                    const uint32_t lo = before.tr.base, hi = lo + ((before.tr.ar & 0x08) ? 0x5eu : 0x2au);
                    bool saved = false;
                    for (uint32_t address : rtl.step_writes)
                        if (!oracle_writes.count(address)) {
                            if (address >= lo && address < hi && address < RAM_BYTES) {
                                bus.ram[address] = rtl.ram[address];
                                oracle.invalidate(address, 1);
                                saved = true;
                            } else {
                                out.add(at + "fault-write", address, 0);
                            }
                        }
                    for (uint32_t address : oracle_writes)
                        if (!rtl.step_writes.count(address)) out.add(at + "frame-write", address, 0);
                    summary.iret_save_rule += saved;
                } else if (nested || (before.cr0 & 1) && vector >= 0 && far_call) {
                    // The last delivery's frame on both sides; besides it the
                    // RTL writes only bytes the oracle wrote, and the oracle
                    // takes the RTL's bytes it wrote alone (a far CALL's
                    // pushes before its fault, a failed delivery's part of a
                    // frame).
                    std::set<uint32_t> frame;
                    for (size_t k = last ? last->writes_before : result.writes.size(); k < result.writes.size(); ++k)
                        for (unsigned i = 0; i < result.writes[k].length; ++i) frame.insert(write_key(result.writes[k].physical + i));
                    for (uint32_t address : frame)
                        if (!rtl.step_writes.count(address)) out.add(at + "frame-write", address, 0);
                    for (uint32_t address : rtl.step_writes)
                        if (!oracle_writes.count(address)) out.add(at + "fault-write", address, 0);
                    for (uint32_t address : oracle_writes)
                        if (!rtl.step_writes.count(address) && address < RAM_BYTES) {
                            bus.ram[address] = rtl.ram[address];
                            oracle.invalidate(address, 1);
                        }
                    // A protected-mode far CALL whose push faults: Bochs's
                    // #SS (write_new_stack_*) names SS's selector when the
                    // RPL it keeps for SS is not CPL, which a real-mode load
                    // leaves 0 and its state's set leaves the selector's.
                    // The RTL raises #SS(0), as a CALL to the same privilege
                    // does: the oracle takes its error code (a known limit).
                    // The error code is the frame's push at the handler's
                    // SS:ESP.
                    if (far_call && last && last->vector == 12 && last->error_code != 0
                        && last->error_code == (before.seg[fes_i386::SEG_SS].selector & 0xfffcu)
                        && rtl.top.trace_error == 0) {
                        const State now = oracle.get_state();
                        const auto &ss = now.seg[fes_i386::SEG_SS];
                        const uint32_t top = ss.base + ((ss.ar & 0x4000) ? now.gpr[fes_i386::REG_ESP]
                                                                         : now.gpr[fes_i386::REG_ESP] & 0xffff);
                        for (const auto &w : result.writes)
                            if (w.linear == top)
                                for (unsigned i = 0; i < w.length; ++i) {
                                    const uint32_t address = write_key(w.physical + i);
                                    if (address >= RAM_BYTES) continue;
                                    bus.ram[address] = rtl.ram[address];
                                    oracle.invalidate(address, 1);
                                }
                        ++summary.ss_error_rule;
                    }
                    // The #AC error code rule (level 4): an #AC raised in
                    // another event's delivery pushes error code 0 on the
                    // 486SX, as PRM Table 9-8 has it ("always zero"; Deano,
                    // 21 November 2026, "Push 0 now"), where Bochs sets EXT
                    // and pushes 1. The RTL's error code and the bytes it
                    // pushed must be 0; the oracle then takes them.
                    if (i486 && last && last->vector == 17 && last->error_code == 1 && rtl.top.trace_exception
                        && rtl.top.trace_vector == 17) {
                        if (rtl.top.trace_error != 0) out.add(at + "ac-error", 0, rtl.top.trace_error);
                        const State now = oracle.get_state();
                        const auto &ss = now.seg[fes_i386::SEG_SS];
                        const uint32_t top = ss.base + ((ss.ar & 0x4000) ? now.gpr[fes_i386::REG_ESP]
                                                                         : now.gpr[fes_i386::REG_ESP] & 0xffff);
                        for (const auto &w : result.writes)
                            if (w.linear == top)
                                for (unsigned i = 0; i < w.length; ++i) {
                                    const uint32_t address = write_key(w.physical + i);
                                    if (address >= RAM_BYTES) continue;
                                    if (rtl.ram[address] != 0) out.add(at + "ac-error", 0, rtl.ram[address]);
                                    bus.ram[address] = rtl.ram[address];
                                    oracle.invalidate(address, 1);
                                }
                        ++summary.divergences["ac-error-zero"];
                    }
                } else if (oracle_writes != rtl.step_writes) {
                    const uint32_t first = !oracle_writes.empty() ? *oracle_writes.begin() : 0;
                    const uint32_t got = !rtl.step_writes.empty() ? *rtl.step_writes.begin() : 0;
                    out.add(at + "write-bytes", (uint64_t(oracle_writes.size()) << 32) | first,
                            (uint64_t(rtl.step_writes.size()) << 32) | got);
                }
                // A shift or rotate of a device operand by zero: the RTL
                // makes the read-modify-write's write, of the byte the device
                // read, where Bochs logs the write and makes none. Plain
                // memory hides it, the byte being the one stored; with the
                // mixing device the oracle takes the RTL's byte.
                if (mixed && bus.mmio_window && is_shift(code))
                    for (uint32_t address : oracle_writes)
                        if (in_window(address) && bus.ram[address] != rtl.ram[address]
                            && rtl.ram[address] == device_read(address, bus.ram[address])) {
                            bus.ram[address] = rtl.ram[address];
                            oracle.invalidate(address, 1);
                        }
                for (uint32_t address : oracle_writes)
                    if (address < RAM_BYTES && bus.ram[address] != rtl.ram[address])
                        out.add(at + "write." + hex(address), bus.ram[address], rtl.ram[address]);
            }
            // A store into the program's code, or into the page tables of
            // its paging blocks (Generator::pg_tables), which both TLBs may
            // hold the old entries of, ends the run. On a 486 one store does
            // not: a PTE of the arena whose next instruction is the INVLPG of
            // its page (Generator::pg_remap), after which neither TLB holds
            // the old entry.
            if (own)
                for (uint32_t address : oracle_writes)
                    if (address >= own->lo && address < own->hi && !own->rewritten.count(address)
                        || address >= PG_PD && address < PG_END && !(i486 && remap_invlpg_follows(address, rtl)))
                        outcome.code_store = true;
        }
        // The I/O accesses, in order; a request must hold until its ack.
        summary.io_accesses += bus.io.log.size();
        if (bus.io.log != rtl.io.log) {
            size_t k = 0;
            while (k < bus.io.log.size() && k < rtl.io.log.size() && bus.io.log[k] == rtl.io.log[k]) ++k;
            out.add(at + "io." + std::to_string(k), k < bus.io.log.size() ? bus.io.log[k].key() : ~0ull,
                    k < rtl.io.log.size() ? rtl.io.log[k].key() : ~0ull);
        }
        if (rtl.io_unstable) {
            out.add(at + "io-unstable", 0, rtl.io_unstable);
            rtl.io_unstable = 0;
        }
        // MMIO bytes: the RTL's so far, in order, a prefix of the oracle's
        // (its stores may still wait in the write buffer).
        summary.mmio_accesses += bus.mmio_log.size() - mmio_seen;
        mmio_seen = bus.mmio_log.size();
        // The step's reads, as a set (the order of an instruction's loads is
        // its microcode's), each after every write of the steps before.
        // Bochs's INS reads its destination before the port to check it,
        // which a 386 does not: those reads are left out. An instruction that
        // faults may read less than Bochs (a MOVS element whose destination
        // fails its limit check reads no source on the RTL).
        {
            unsigned p = 0;
            while (p < 15 && is_prefix(code[p])) ++p;
            const bool ins = code[p] == 0x6c || code[p] == 0x6d;
            std::multiset<uint64_t> want, got;
            for (const MmioAccess &a : bus.mmio_log)
                if (!a.write && a.step == step && !ins) want.insert(a.key());
            for (const MmioAccess &a : rtl.mmio_log)
                if (!a.write && a.step == step) got.insert(a.key());
            if (rtl.mmio_early) out.add(at + "mmio-early-read", 0, rtl.mmio_early);
            if (rtl.mmio_wrong) out.add(at + "mmio-wrong-write", 0, rtl.mmio_wrong);
            // Where an entry leaves memory to the corpus, the oracle may read
            // elsewhere (its address for a scaled SIB base without an index).
            const bool faulted = vector >= 0;
            if (skip.has("ram")) {
            } else if (faulted ? !std::includes(want.begin(), want.end(), got.begin(), got.end()) : want != got) {
                // The first byte one side read more often than the other.
                std::multiset<uint64_t> only_want, only_got;
                std::set_difference(want.begin(), want.end(), got.begin(), got.end(),
                                    std::inserter(only_want, only_want.begin()));
                std::set_difference(got.begin(), got.end(), want.begin(), want.end(),
                                    std::inserter(only_got, only_got.begin()));
                out.add(at + "mmio-reads." + std::to_string(want.size()) + "." + std::to_string(got.size()),
                        only_want.empty() ? ~0ull : *only_want.begin(), only_got.empty() ? ~0ull : *only_got.begin());
            }
        }
        // Each side acknowledges each INTR it takes once, with INTR up.
        if (bus.pic.acks != rtl.pic.acks || bus.pic.unexpected || rtl.pic.unexpected)
            out.add(at + "inta", bus.pic.acks | bus.pic.unexpected << 32, rtl.pic.acks | rtl.pic.unexpected << 32);
        State oracle_state = oracle.get_state();
        const State rtl_state = rtl.state();
        // A real-mode CS load: the RTL sets CS's limit and attributes to the
        // 386's real-mode values (FFFFh, 93h), where Bochs 3.1 keeps CS's
        // cache (docs/i386-cpu-design.md, the 386 real-mode CS rule): a known
        // limit, not a divergence. The oracle takes the RTL's, so both run on
        // alike.
        {
            auto &ocs = oracle_state.seg[fes_i386::SEG_CS];
            const auto &rcs = rtl_state.seg[fes_i386::SEG_CS];
            if (!(oracle_state.cr0 & 1) && rcs.limit == 0xffff && rcs.ar == 0x93 && (ocs.limit != 0xffff || ocs.ar != 0x93)
                && ocs.selector == rcs.selector && ocs.base == rcs.base) {
                ocs.limit = rcs.limit;
                ocs.ar = rcs.ar;
                ocs.valid = true;
                oracle.set_state(oracle_state);
                ++summary.cs_rule;
            }
        }
        summary.pm_retirements += (oracle_state.cr0 & 1) != 0;
        // What the protected-mode instructions of this slice retired, with
        // PE set before them.
        if ((before.cr0 & 1) && !delivered) {
            unsigned i = 0;
            while (i < 15 && is_prefix(code[i])) ++i;
            const uint8_t op = code[i], op2 = code[i + 1], reg = (code[i + 2] >> 3) & 7;
            const char *kind = op == 0xcd || op == 0xcc || op == 0xce ? (taken >= 0 ? "int" : nullptr)
                             : op == 0xcf ? "iret" : op == 0x9a || op == 0xff && ((op2 >> 3) & 7) == 3 ? "call-far"
                             : op == 0xca || op == 0xcb ? "retf" : op == 0x63 ? "arpl"
                             : op == 0x0f && op2 == 0x02 ? "lar" : op == 0x0f && op2 == 0x03 ? "lsl"
                             : op == 0x0f && op2 == 0x00 ? (reg == 0 ? "sldt" : reg == 1 ? "str" : reg == 2 ? "lldt"
                                                            : reg == 3 ? "ltr" : reg == 4 ? "verr" : reg == 5 ? "verw" : nullptr)
                             : nullptr;
            if (kind) ++summary.pm_kinds[kind];
            for (int n = 0; n < 6; ++n)
                if (oracle_state.seg[n].selector != before.seg[n].selector && (oracle_state.seg[n].selector & 4))
                    ++summary.pm_kinds["ldt-load"];
            // The third slice's: retirements at CPL 3, returns to an outer
            // privilege, IN and OUT at a CPL above IOPL (the bitmap).
            if (before.cpl == 3) ++summary.pm_kinds["cpl3"];
            if (before.cr0 & 0x80000000u) ++summary.pm_kinds["paged"];
            if (oracle_state.cpl > before.cpl) ++summary.pm_kinds["outer-return"];
            if (before.cpl > ((before.eflags >> 12) & 3) && is_io(op) && !is_string(op)) ++summary.pm_kinds["io-bitmap"];
            // Phase 5's second slice: MOV to and from DRn, far CALLs that
            // reach an inner privilege (through a call gate), RETF to an
            // outer one, and far CALLs through a call gate at the same.
            if (op == 0x0f && (op2 == 0x21 || op2 == 0x23)) ++summary.pm_kinds["mov-dr"];
            if (kind && std::string(kind) == "call-far") {
                if (oracle_state.cpl < before.cpl) ++summary.pm_kinds["inner-call"];
                else if ((oracle_state.seg[fes_i386::SEG_CS].selector | 3) != (before.seg[fes_i386::SEG_CS].selector | 3)
                         && (oracle_state.seg[fes_i386::SEG_CS].selector & ~3) != 0x30)
                    ++summary.pm_kinds["gate-call"];
            }
            if (kind && std::string(kind) == "retf" && oracle_state.cpl > before.cpl) ++summary.pm_kinds["outer-retf"];
            // Phase 5's third slice: retirements in V86 mode, IRETDs into it,
            // its IOPL-sensitive forms run at IOPL 3, and I/O through the
            // bitmap there and string I/O under it at a CPL above IOPL.
            const bool vm = (before.eflags & 0x20000) != 0;
            if (vm) ++summary.pm_kinds["v86"];
            if (!vm && (oracle_state.eflags & 0x20000)) ++summary.pm_kinds["v86-entry"];
            if (vm && (op == 0xfa || op == 0xfb || op == 0x9c || op == 0x9d || op == 0xcd || op == 0xcf))
                ++summary.pm_kinds["v86-iopl3"];
            if (vm && is_io(op) && !is_string(op)) ++summary.pm_kinds["v86-io"];
            if ((vm || before.cpl > ((before.eflags >> 12) & 3)) && is_io(op) && is_string(op))
                ++summary.pm_kinds["string-io-bitmap"];
        }
        // A delivery from an outer privilege to an inner one, and one from
        // V86 mode.
        if ((before.cr0 & 1) && delivered && oracle_state.cpl < before.cpl) ++summary.pm_kinds["inner-delivery"];
        if ((before.cr0 & 1) && (before.eflags & 0x20000) && !(oracle_state.eflags & 0x20000)) ++summary.pm_kinds["v86-exit"];
        if ((before.eflags & 0x20000) && interrupted) ++summary.pm_kinds["v86-interrupt"];
        // Phase 5's fourth slice: task switches, by what made them (a far
        // JMP or CALL, IRET with NT, a delivery through a task gate), into a
        // 286 TSS, into V86 mode.
        if ((before.cr0 & 1) && oracle_state.tr.selector != before.tr.selector) {
            unsigned i = 0;
            while (i < 15 && is_prefix(code[i])) ++i;
            const uint8_t op = code[i], op2 = code[i + 1];
            const bool ltr = op == 0x0f && op2 == 0x00 && ((code[i + 2] >> 3) & 7) == 3;
            if (!ltr) {
                ++summary.pm_kinds[delivered || interrupted || taken >= 0 ? "task-delivery"
                                   : op == 0xcf ? "task-iret" : op == 0xea || op == 0xff && ((op2 >> 3) & 7) == 5 ? "task-jmp"
                                   : "task-call"];
                if (!(oracle_state.tr.ar & 0x08)) ++summary.pm_kinds["task-286"];
                if (oracle_state.eflags & 0x20000) ++summary.pm_kinds["task-v86"];
            }
        }
        // A #DB: the 386 never clears DR6 (its manual's 12.2.3; its microcode
        // only ORs DR6, 3A3, 93F and 7E0), where Bochs's exception() clears
        // B0-B3 and BT first, so the RTL's DR6 is the oracle's with the bits
        // it held before (dr6_rule; divergences.toml dr6-sticky).
        for (const auto &e : result.events) {
            if (e.kind != fes_i386::EventKind::Exception || e.vector != 1) continue;
            const uint32_t fresh = oracle_state.dr6 & ~before.dr6;
            ++summary.debug_kinds["db"];
            if (oracle_state.dr6 & 0xf) ++summary.debug_kinds["db-b"];
            if (fresh & 0x4000) ++summary.debug_kinds["db-bs"];
            if (oracle_state.dr6 & 0x8000) ++summary.debug_kinds["db-bt"];
            if (fresh & 0x2000) ++summary.debug_kinds["db-bd"];
            if ((oracle_state.dr6 & 0xf) && (oracle_state.dr6 & 0x4000) && !(before.dr6 & 0x4000)) ++summary.debug_kinds["db-b-bs"];
            if (before.eflags & 0x20000) ++summary.debug_kinds["db-v86"];
            if (before.cr0 & 1) ++summary.debug_kinds["db-pm"];
            if (iterations > 0 || rep_count(code, code32, before) > 1) ++summary.debug_kinds["db-rep"];
            uint32_t want = oracle_state.dr6 | (before.dr6 & 0xf00f);
            // The disabled-B rule (level 4): Bochs keeps the B bits of
            // disabled breakpoints an access matched pending (debug_trap,
            // hwdebug_compare) and ORs them into DR6 at a later #DB; the RTL
            // sets those of the #DB's own instruction. The Intel SDM leaves
            // them open (vol. 3, DR6: B0-B3 "may or may not be set if the
            // breakpoint is not enabled by the Ln or the Gn flags in register
            // DR7"), so at a #DB the B bit of a breakpoint disabled in DR7 is
            // the RTL's; an enabled one's is compared.
            if (i486) {
                uint32_t disabled = 0;
                for (unsigned n = 0; n < 4; ++n)
                    if (!((before.dr7 >> (2 * n)) & 3)) disabled |= 1u << n;
                const uint32_t mixed = (want & ~disabled) | (rtl.state().dr6 & disabled);
                if (mixed != want) ++summary.divergences["dr6-disabled-b"];
                want = mixed;
            }
            if (want != oracle_state.dr6) {
                oracle_state.dr6 = want;
                oracle.set_state(oracle_state);
                ++summary.dr6_rule;
            }
            break;
        }
        if (before.eflags & 0x100) ++summary.debug_kinds["tf-steps"];
        if (before.dr7 & 0xff) ++summary.debug_kinds["armed-steps"];
        // A #PF from an x87 operand's probe (x87_probe_rule). The 386 checks
        // an m80 load's and an m64 or m80 store's last byte before its first
        // (CR B and CW B, FPU_LOAD_CORE 4FC-4FE and FPU_STORE_CORE 562-564
        // of its microcode), so a fault on the second page names that byte;
        // Bochs translates the operand from its first page, naming the
        // second page's first byte, or the first byte when both pages fault.
        // Exactly those two differences are taken, each n bytes or fewer
        // apart for an operand of n: anything else still fails.
        if (x87_fitted && rtl_state.cr2 > oracle_state.cr2) {
            unsigned k = 0;
            while (k < 14 && is_prefix(code[k])) ++k;
            const uint8_t op = code[k], modrm = code[k + 1];
            const unsigned reg = (modrm >> 3) & 7;
            const unsigned n = modrm >= 0xc0 ? 0
                             : (op == 0xdb && (reg == 5 || reg == 7)) || (op == 0xdf && (reg == 4 || reg == 6)) ? 10
                             : (op == 0xdd && (reg == 2 || reg == 3)) || (op == 0xdf && reg == 7) ? 8 : 0;
            const uint32_t d = rtl_state.cr2 - oracle_state.cr2;
            const bool pf = std::any_of(result.events.begin(), result.events.end(), [](const fes_i386::Event &e) {
                return e.kind == fes_i386::EventKind::Exception && e.vector == 14;
            });
            if (pf && n && (d == n - 1 || d < n - 1 && oracle_state.cr2 == (rtl_state.cr2 & ~0xfffu))) {
                oracle_state.cr2 = rtl_state.cr2;
                oracle.set_state(oracle_state);
                ++summary.x87_probe_rule;
            }
        }
        // ... and when the first page faults (x87_ad_rule): both name the
        // operand's first byte, but the RTL's probe, as the 386's CW B and CR B,
        // has walked the second page first and set its A bits, and D for a
        // store. The oracle takes exactly those bits of that page's PDE and
        // PTE, found through CR3 in the RTL's memory, and nothing else.
        if (x87_fitted && (oracle_state.cr0 & 0x80000000u) && rtl_state.cr2 == oracle_state.cr2) {
            unsigned k = 0;
            while (k < 14 && is_prefix(code[k])) ++k;
            const uint8_t op = code[k], modrm = code[k + 1];
            const unsigned reg = (modrm >> 3) & 7;
            const unsigned n = modrm >= 0xc0 ? 0
                             : (op == 0xdb && (reg == 5 || reg == 7)) || (op == 0xdf && (reg == 4 || reg == 6)) ? 10
                             : (op == 0xdd && (reg == 2 || reg == 3)) || (op == 0xdf && reg == 7) ? 8 : 0;
            const bool pf = std::any_of(result.events.begin(), result.events.end(), [](const fes_i386::Event &e) {
                return e.kind == fes_i386::EventKind::Exception && e.vector == 14;
            });
            const uint32_t last = rtl_state.cr2 + n - 1;
            if (pf && n && (last >> 12) != (rtl_state.cr2 >> 12)) {
                const auto rd = [&](uint32_t x) {
                    return uint32_t(rtl.ram[x]) | uint32_t(rtl.ram[x + 1]) << 8 | uint32_t(rtl.ram[x + 2]) << 16
                         | uint32_t(rtl.ram[x + 3]) << 24;
                };
                const uint32_t pde_at = (rtl_state.cr3 & ~0xfffu) + 4 * (last >> 22);
                const uint32_t pte_at = (rd(pde_at) & ~0xfffu) + 4 * ((last >> 12) & 0x3ff);
                bool took = false;
                for (uint32_t at : {pde_at, pte_at}) {
                    if (at >= RAM_BYTES || bus.ram[at] == rtl.ram[at] || ((bus.ram[at] ^ rtl.ram[at]) & ~0x60u)) continue;
                    bus.ram[at] = rtl.ram[at];
                    oracle.invalidate(at, 1);
                    took = true;
                }
                summary.x87_ad_rule += took;
            }
        }
        // A fault in an ESC with a memory operand (x87_fault_rule): the 386
        // writes the x87 pointers and the opcode once the operand has moved
        // (CSOPCD, FSVeIP and OPROFF at 502-50C, 532-534 and 56B-575 of its
        // microcode), so a fault leaves them; Bochs writes them before the
        // access. The oracle takes back what it had, if the RTL kept it.
        if (x87_memform && std::any_of(result.events.begin(), result.events.end(), [](const fes_i386::Event &e) {
                return e.kind == fes_i386::EventKind::Exception;
            })) {
            const fes_i386::X87State rtl_x87 = rtl.x87_state(), oracle_x87 = oracle.x87_state();
            const auto same = [](const fes_i386::X87Pointers &a, const fes_i386::X87Pointers &b) {
                return a.ip == b.ip && a.cs == b.cs && a.dp == b.dp && a.ds == b.ds;
            };
            if (same(rtl_x87.pointers, x87_ptr_before) && rtl_x87.opcode == x87_op_before
                && !(same(oracle_x87.pointers, x87_ptr_before) && oracle_x87.opcode == x87_op_before)) {
                oracle.set_x87_pointers(x87_ptr_before);
                oracle.set_x87_opcode(x87_op_before);
                ++summary.x87_fault_rule;
            }
        }
        compare(oracle_state, rtl_state, skip, at, out);
        // The 387's state, when the unit is idle. A load's work finishes
        // after the instruction has retired, as a real 387's does with BUSY#
        // still active, so a retirement that leaves it working is not a
        // comparison point: waiting here would clock the CPU on past the
        // next instruction. The next retirement compares instead, because
        // the next ESC holds in D until the unit is idle and no other
        // instruction touches the 387; a run that ends while it is working
        // is compared by its caller, where more cycles are harmless.
        if (x87_fitted && before.eip >= x87_compare_from && std::getenv("FES_I386_X87DBG"))
            std::fprintf(stderr, "x87dbg %s busy %d rtl ip %x op %x sw %x oracle ip %x op %x sw %x\n",
                         at.c_str(), int(rtl.top.trace_x87_busy), rtl.x87_state().pointers.ip,
                         rtl.x87_state().opcode, rtl.x87_state().status, oracle.x87_state().pointers.ip,
                         oracle.x87_state().opcode, oracle.x87_state().status);
        if (x87_fitted && before.eip >= x87_compare_from && !rtl.top.trace_x87_busy) {
            if (trans_rule.on && trans_rule.pending) {
                // A transcendental's compare, under its rule: at its own
                // retirement or at a later instruction's that found the
                // unit idle.
                trans_finish(oracle, rtl, summary, out, false);
            } else {
                for (const std::string &field : fes_i386::x87_differences(oracle.x87_state(), rtl.x87_state()))
                    out.add(at + "x87." + field, 0, 1);
                ++summary.x87_compared;
            }
        }
        // ... or once the program has halted, where waiting for the unit
        // cannot run another instruction.
        if (trans_rule.on && trans_rule.pending && out.items.empty() && result.halted && rtl.stopped())
            trans_finish(oracle, rtl, summary, out, true);
        hash_state(summary, rtl_state);
        if (!out.items.empty()) return outcome;
        if (!skip.empty()) {
            adopt(oracle_state, rtl_state, skip);
            oracle.set_state(oracle_state);
        }
        // An entry that leaves every field to the corpus decides whether the
        // RTL halts too: a REP that stores over the HLT after it, which the
        // RTL has fetched, as the 386EX had.
        if (result.halted || rtl.stopped()) {
            if (!(result.halted && rtl.stopped()) && !(skip.all && rtl.stopped()))
                out.add(at + "halt", result.halted, rtl.stopped());
            // A HLT before the program's last, with IF set, wakes on INTR.
            const State now = oracle.get_state();
            if (irq && result.halted && rtl.top.trace_halt && !rtl.top.trace_unimplemented && (now.eflags & 0x200) &&
                now.seg[fes_i386::SEG_CS].base + now.eip != code_hi) {
                raise(code, linear, true);
                continue;
            }
            outcome.halted = true;
            return outcome;
        }
        for (const auto &e : result.events)
            if (e.kind == fes_i386::EventKind::SoftwareInterrupt) outcome.interrupt = e.vector;
        // The debug programs run on past each #DB (their handler at DB_HANDLER).
        if (delivered && !interrupted && !(debug_programs && rtl.top.trace_vector == 1)) {
            outcome.exception = rtl.top.trace_vector;
            if (stop_at_exception) return outcome;
        }
        // ... or one whose frame wrote over the handler.
        const uint32_t handler = !irq ? 0 : !(before.cr0 & 1) ? irq->handler
                               : (irq->pm_gates[unsigned(external) % irq->pm_gates.size()] >> 43 & 1) ? irq->pm_h32 : irq->pm_h16;
        if (interrupted && irq && !handler_intact(unsigned(external), handler)) {
            outcome.vector_moved = true;
            return outcome;
        }
        if (outcome.code_store) return outcome;
    }
}

// After a HLT the CPU stays stopped: no fetch request, D issue or data read.
void check_halt_quiet(Rtl &rtl, const std::string &label, Mismatches &out) {
    bool resumed = false, fetched = false, issued = false, read = false;
    for (unsigned cycle = 0; cycle < 32; ++cycle) {
        rtl.top.clk = 0;
        rtl.top.eval();
        resumed = resumed || !rtl.top.trace_halt;
        fetched = fetched || rtl.top.trace_fetch;
        issued = issued || rtl.top.trace_issue;
        read = read || rtl.top.trace_dread;
        rtl.clock();
    }
    if (resumed) out.add(label + ".halt-held", 1, 0);
    if (fetched) out.add(label + ".fetch-after-halt", 0, 1);
    if (issued) out.add(label + ".issue-after-halt", 0, 1);
    if (read) out.add(label + ".dmem-read-after-halt", 0, 1);
}

// A directed case runs its code with the vector table's #DE, #SS and #GP
// entries at a HLT. A fault case must deliver its vector (#GP(0) unless
// given), pushing the faulting instruction's IP (the code's start unless
// fault_ip gives it, with SP as it started) and CS, then halt in the
// handler and stay stopped. A nested case must stop at a fault in its
// delivery, with nothing written. The divergence list applies, so a #DE's
// pushed FLAGS follow the 386EX.
constexpr uint32_t HANDLER = 0x800;  // 0000:0800

void run_fault_case(fes_i386::Oracle &oracle, OracleBus &bus, Rtl &rtl, const std::vector<Entry> &entries,
                    Summary &summary, const std::string &label, const std::vector<uint8_t> &code, State state,
                    bool nested, uint32_t stack_address = 0, const std::array<uint8_t, 4> *stack_value = nullptr,
                    int expected = 13, bool allow_divergences = false, uint32_t forbidden_dmem_read = UINT32_MAX,
                    uint32_t forbidden_mmio_read = UINT32_MAX, int64_t fault_ip = -1, uint64_t retire_limit = 64) {
    const uint32_t code_base = state.seg[fes_i386::SEG_CS].base + state.eip;
    std::vector<std::pair<uint32_t, uint8_t>> image;
    for (size_t i = 0; i < code.size(); ++i) image.emplace_back(code_base + uint32_t(i), code[i]);
    image.emplace_back(HANDLER, 0xf4);
    for (uint32_t vector : {0u, 6u, 12u, 13u}) {
        image.emplace_back(vector * 4, uint8_t(HANDLER));
        image.emplace_back(vector * 4 + 1, uint8_t(HANDLER >> 8));
    }
    if (stack_value)
        for (unsigned i = 0; i < stack_value->size(); ++i) image.emplace_back(stack_address + i, (*stack_value)[i]);
    for (auto [address, value] : image) {
        bus.ram[address] = rtl.poke(address, value);
        oracle.invalidate(address, 1);
    }
    oracle.set_state(state);
    rtl.start(state);

    Mismatches out;
    Outcome outcome;
    try {
        const std::vector<Entry> no_divergences;
        const std::vector<Entry> &directed_entries = allow_divergences ? entries : no_divergences;
        outcome = lockstep(oracle, bus, rtl, directed_entries, Fields{}, retire_limit, false, summary, out,
                           code_base + uint32_t(code.size()));
    } catch (const std::exception &error) {
        out.add(label + ".oracle-error:" + error.what(), 0, 1);
        oracle.reset();
    }
    if (nested) {
        if (!outcome.shutdown) out.add(label + ".shutdown", 1, 0);
    } else {
        if (outcome.exception != expected)
            out.add(label + ".exception", uint32_t(expected), outcome.exception < 0 ? 0xffu : uint32_t(outcome.exception));
        if (!outcome.halted) out.add(label + ".halt", 1, 0);
        // The frame below the faulting instruction's SP: its IP, then CS.
        const uint32_t sp = (state.gpr[fes_i386::REG_ESP] - 6) & 0xffff;
        const uint32_t frame = state.seg[fes_i386::SEG_SS].base + sp;
        const uint32_t ip = rtl.ram[frame] | uint32_t(rtl.ram[frame + 1]) << 8;
        const uint32_t cs = rtl.ram[frame + 2] | uint32_t(rtl.ram[frame + 3]) << 8;
        const uint32_t want_ip = fault_ip >= 0 ? uint32_t(fault_ip) : state.eip & 0xffff;
        if (ip != want_ip) out.add(label + ".pushed-ip", want_ip, ip);
        if (cs != state.seg[fes_i386::SEG_CS].selector) out.add(label + ".pushed-cs", state.seg[fes_i386::SEG_CS].selector, cs);
        if ((rtl.state().gpr[fes_i386::REG_ESP] & 0xffff) != sp)
            out.add(label + ".esp", sp, rtl.state().gpr[fes_i386::REG_ESP] & 0xffff);
        if (rtl.top.trace_halt) check_halt_quiet(rtl, label, out);
    }
    if (forbidden_dmem_read != UINT32_MAX) {
        const auto reads = std::count(rtl.dmem_reads.begin(), rtl.dmem_reads.end(), forbidden_dmem_read);
        if (reads) out.add(label + ".dmem-read", 0, reads);
    }
    if (forbidden_mmio_read != UINT32_MAX) {
        const auto reads = std::count_if(rtl.mmio_log.begin(), rtl.mmio_log.end(), [&](const MmioAccess &access) {
            return !access.write && access.address == forbidden_mmio_read;
        });
        if (reads) out.add(label + ".mmio-read", 0, reads);
    }

    end_run(bus, rtl, outcome.halted, out);
    summary.cycles += rtl.cycles;
    rtl.cycles = 0;
    rtl.load_waits = 0;
    for (auto [address, value] : image) {
        bus.ram[address] = rtl.poke(address, 0);
        oracle.invalidate(address, 1);
    }
    for (uint32_t address : rtl.written) {
        if (address < RAM_BYTES) bus.ram[address] = rtl.poke(address, 0);
        oracle.invalidate(address, 1);
    }
    rtl.written.clear();
    ++summary.runs;
    if (out.items.empty()) {
        ++summary.passed;
    } else {
        ++summary.failed;
        std::cout << "FAIL directed:" << label;
        for (const auto &item : out.items) std::cout << ' ' << item;
        std::cout << '\n';
    }
}

void run_nop_case(fes_i386::Oracle &oracle, OracleBus &bus, Rtl &rtl, const std::vector<Entry> &entries,
                  Summary &summary, const std::string &label, std::vector<uint8_t> code, State state,
                  uint64_t retire_limit = 64, unsigned min_predicted_returns = 0) {
    code.push_back(0xf4);  // HLT after the instruction under test.
    const uint32_t code_base = state.seg[fes_i386::SEG_CS].base + state.eip;
    std::vector<std::pair<uint32_t, uint8_t>> image;
    for (size_t i = 0; i < code.size(); ++i) image.emplace_back(code_base + uint32_t(i), code[i]);
    for (auto [address, value] : image) {
        bus.ram[address] = rtl.poke(address, value);
        oracle.invalidate(address, 1);
    }
    oracle.set_state(state);
    rtl.start(state);
    const auto returns_before = rtl.near_returns, redirects_before = rtl.return_redirects;

    Mismatches out;
    Outcome outcome;
    try {
        outcome = lockstep(oracle, bus, rtl, entries, Fields{}, retire_limit, false, summary, out,
                           code_base + uint32_t(code.size()));
    } catch (const std::exception &error) {
        out.add(label + ".oracle-error:" + error.what(), 0, 1);
        oracle.reset();
    }
    if (!outcome.halted) out.add(label + ".halt", 1, 0);
    if (outcome.exception >= 0) out.add(label + ".exception", 0xffffffffu, uint32_t(outcome.exception));
    if (outcome.interrupt >= 0) out.add(label + ".interrupt", 0xffffffffu, uint32_t(outcome.interrupt));
    const auto returns = rtl.near_returns - returns_before;
    const auto redirects = rtl.return_redirects - redirects_before;
    if (returns < redirects || returns - redirects < min_predicted_returns)
        out.add(label + ".predicted-returns", min_predicted_returns, returns - redirects);

    end_run(bus, rtl, outcome.halted, out);
    summary.cycles += rtl.cycles;
    rtl.cycles = 0;
    rtl.load_waits = 0;
    for (auto [address, value] : image) {
        bus.ram[address] = rtl.poke(address, 0);
        oracle.invalidate(address, 1);
    }
    for (uint32_t address : rtl.written) {
        if (address < RAM_BYTES) bus.ram[address] = rtl.poke(address, 0);
        oracle.invalidate(address, 1);
    }
    rtl.written.clear();
    ++summary.runs;
    if (out.items.empty()) {
        ++summary.passed;
    } else {
        ++summary.failed;
        std::cout << "FAIL directed:" << label;
        for (const auto &item : out.items) std::cout << ' ' << item;
        std::cout << '\n';
    }
}

void run_fault_regressions(fes_i386::Oracle &oracle, OracleBus &bus, Rtl &rtl, const std::vector<Entry> &entries,
                           Summary &summary) {
    State call;
    for (int k = 0; k < 6; ++k) call.seg[k] = fes_i386::real_mode_segment(0);
    call.seg[fes_i386::SEG_CS] = fes_i386::real_mode_segment(0x100);
    call.eip = 0;
    // 66 E8 disp32=10000h: CALL's instruction fits, but its full-width target
    // is outside the 16-bit CS limit. The push writes its slot first and ESP
    // is as it was at the #GP(0), as on the 386 and in Bochs, whose rollback
    // restores ESP (#1510); the #GP's frame covers the slot.
    run_fault_case(oracle, bus, rtl, entries, summary, "call-rel32-cs-limit",
                   {0x66, 0xe8, 0x00, 0x00, 0x01, 0x00}, call, false);

    State ret = call;
    ret.gpr[fes_i386::REG_ESP] = 0x200;
    ret.gpr[fes_i386::REG_ESI] = 0x300;
    const std::array<uint8_t, 4> target = {0x00, 0x00, 0x01, 0x00};
    // RET's 32-bit pop is outside CS; the following MOV [SI] is a younger
    // data read, which the delivery discards.
    run_fault_case(oracle, bus, rtl, entries, summary, "ret-rel32-cs-limit",
                   {0x66, 0xc3, 0x8b, 0x04, 0xf4}, ret, false, 0x200, &target);

    State jump = call;
    jump.gpr[fes_i386::REG_EBX] = 0x10000;
    jump.gpr[fes_i386::REG_ESI] = 0x300;
    // JMP EBX has the same rejected target; MOV [SI] follows it in memory.
    run_fault_case(oracle, bus, rtl, entries, summary, "jmp-rm-cs-limit",
                   {0x66, 0xff, 0xe3, 0x8b, 0x04, 0xf4}, jump, false);

    // CALL EBX to the same target: #GP(0) after its push, as CALL rel's.
    run_fault_case(oracle, bus, rtl, entries, summary, "call-rm32-cs-limit", {0x66, 0xff, 0xd3, 0xf4}, jump, false);

    // Register-form BOUND is #UD. Its faulting uop must not read the address
    // that would hold the upper bound for the memory form.
    State bound_reg = call;
    bound_reg.gpr[fes_i386::REG_EAX] = 0x1234;
    bound_reg.gpr[fes_i386::REG_EBX] = 0x5000;
    bound_reg.gpr[fes_i386::REG_ESI] = 0x0400;
    bound_reg.gpr[fes_i386::REG_ESP] = 0x0200;
    run_fault_case(oracle, bus, rtl, entries, summary, "bound-register-no-data-read",
                   {0x66, 0x62, 0xc0, 0xf4}, bound_reg, false, 0, nullptr, 6, false, 0x5404);

    // The upper bound's 16-bit effective offset wraps to zero while the lower
    // slot is beyond DS.limit. Validate the whole pair before reading the
    // upper slot, which points into the VGA/MMIO window.
    State bound_wrap = call;
    bound_wrap.seg[fes_i386::SEG_DS].base = 0x000b8000;
    bound_wrap.seg[fes_i386::SEG_DS].limit = 0x0fff;
    bound_wrap.gpr[fes_i386::REG_EBX] = 0xfffe;
    set_window(oracle, bus, rtl, true);
    run_fault_case(oracle, bus, rtl, entries, summary, "bound-wrapped-lower-limit-no-read",
                   {0x62, 0x07, 0xf4}, bound_wrap, false, 0, nullptr, 13, false, UINT32_MAX, 0x000b8000);
    set_window(oracle, bus, rtl, false);

    // INT 20h with SP 1: its probe raises #SS, whose delivery's probe faults
    // the same way.
    State wrap = call;
    wrap.gpr[fes_i386::REG_ESP] = 1;
    run_fault_case(oracle, bus, rtl, entries, summary, "int-stack-wrap", {0xcd, 0x20, 0xf4}, wrap, true);

    // The CALL's #GP with SP 3: the delivery's push of CS would straddle
    // the 64 KiB wrap.
    State gp_wrap = call;
    gp_wrap.gpr[fes_i386::REG_ESP] = 3;
    run_fault_case(oracle, bus, rtl, entries, summary, "gp-stack-wrap",
                   {0x66, 0xe8, 0x00, 0x00, 0x01, 0x00}, gp_wrap, true);

    // Divide errors: #DE with nothing of the instruction written but the
    // flags the 386EX changes first, which its pushed FLAGS show.
    State de = call;
    de.gpr[fes_i386::REG_ESP] = 0x200;
    de.gpr[fes_i386::REG_EAX] = 0x1234;
    de.gpr[fes_i386::REG_EDX] = 0x8765;
    de.gpr[fes_i386::REG_EBX] = 0x4300;  // BL 0
    de.gpr[fes_i386::REG_ESI] = 0x300;
    run_fault_case(oracle, bus, rtl, entries, summary, "div8-by-zero", {0xf6, 0xf3, 0xf4}, de, false, 0, nullptr, 0, true);
    // DIV BX: DX not below BX, so the quotient overflows.
    run_fault_case(oracle, bus, rtl, entries, summary, "div16-overflow", {0xf7, 0xf3, 0xf4}, de, false, 0, nullptr, 0, true);
    // DIV WORD [SI] by zero: its LOAD uop reads the operand too.
    const std::array<uint8_t, 4> zero = {0, 0, 0, 0};
    run_fault_case(oracle, bus, rtl, entries, summary, "div16-memory-zero", {0xf7, 0x34, 0xf4}, de, false, 0x300, &zero,
                   0, true);
    // IDIV EBX: 87651234h:00001234h by 4300h overflows.
    run_fault_case(oracle, bus, rtl, entries, summary, "idiv32-overflow", {0x66, 0xf7, 0xfb, 0xf4}, de, false, 0,
                   nullptr, 0, true);
    // AAM 0.
    run_fault_case(oracle, bus, rtl, entries, summary, "aam-zero", {0xd4, 0x00, 0xf4}, de, false, 0, nullptr, 0, true);
    // IDIV BL: AX -129 by 1. The 386EX divides AX's one's complement, 128,
    // so the quotient is 80h until the one the complement owes is added; it
    // overflows only when checked after that.
    State exact = de;
    exact.gpr[fes_i386::REG_EAX] = 0xff7f;
    exact.gpr[fes_i386::REG_EBX] = 0x0001;
    run_fault_case(oracle, bus, rtl, entries, summary, "idiv8-exact-overflow", {0xf6, 0xfb, 0xf4}, exact, false, 0,
                   nullptr, 0, true);

    // ENTER 10Fh, 0 with SP 110h: its push of BP passes, and the check of
    // the final slot, at SP FFFFh, raises #SS with ESP and EBP unmoved.
    State enter = call;
    enter.gpr[fes_i386::REG_ESP] = 0x110;
    enter.gpr[fes_i386::REG_EBP] = 0x400;
    run_fault_case(oracle, bus, rtl, entries, summary, "enter-final-slot", {0xc8, 0x0f, 0x01, 0x00, 0xf4}, enter,
                   false, 0, nullptr, 12);

    // ENTER 0, 2 with SP 5: the pushes of BP and of the copied slot pass,
    // the frame pointer's straddles the wrap, and the #SS delivery's
    // probe faults the same way, the two pushes written.
    State enter_wrap = enter;
    enter_wrap.gpr[fes_i386::REG_ESP] = 5;
    run_fault_case(oracle, bus, rtl, entries, summary, "enter-stack-wrap", {0xc8, 0x00, 0x00, 0x02, 0xf4},
                   enter_wrap, true);

    // A count-zero REP MOVS is a retired NOP even when either of its data
    // segments has an expand-down cache: neither address is accessed.
    State rep_zero_ds = call;
    rep_zero_ds.gpr[fes_i386::REG_ECX] = 0;
    rep_zero_ds.gpr[fes_i386::REG_ESI] = 0x100;
    rep_zero_ds.gpr[fes_i386::REG_EDI] = 0x200;
    rep_zero_ds.seg[fes_i386::SEG_DS].ar = 0x96;  // present, writable, expand-down data
    rep_zero_ds.seg[fes_i386::SEG_DS].limit = 0x0f;
    run_nop_case(oracle, bus, rtl, entries, summary, "rep-movs-zero-expand-down-ds", {0xf3, 0xa4}, rep_zero_ds);

    State rep_zero_es = rep_zero_ds;
    rep_zero_es.seg[fes_i386::SEG_DS] = fes_i386::real_mode_segment(0);
    rep_zero_es.seg[fes_i386::SEG_ES].ar = 0x96;
    rep_zero_es.seg[fes_i386::SEG_ES].limit = 0x0f;
    run_nop_case(oracle, bus, rtl, entries, summary, "rep-movs-zero-expand-down-es", {0xf3, 0xa4}, rep_zero_es);
}

// A random program ends at an unplanned store into its code. A REP MOVSB
// that overwrites its own encoding makes Bochs stop mid-REP; compare only
// the completed earlier instructions, not the two different partial steps.
void run_rep_self_store_cases(fes_i386::Oracle &oracle, OracleBus &bus, Rtl &rtl,
                              const std::vector<Entry> &entries, Summary &summary) {
    struct Case { const char *label; uint16_t destination, count; bool mismatch, planned, stop, halt; };
    const Case cases[] = {
        {"rep-self", 1, 8, false, false, true, false},
        {"rep-next", 4, 1, false, false, true, false},
        {"rep-data", 0x0200, 2, false, false, false, true},
        {"rep-prior-mismatch", 1, 8, true, false, false, false},
        {"rep-planned", 1, 8, false, true, false, false},
    };
    const uint32_t base = 0x1000, source = 0x3000;
    // NOP first so the negative control can detect an earlier state mismatch.
    const std::vector<uint8_t> code{0x90, 0x2e, 0xf3, 0xa4, 0xf4};
    for (const auto &c : cases) {
        State state;
        for (int k = 0; k < 6; ++k) state.seg[k] = fes_i386::real_mode_segment(0);
        state.seg[fes_i386::SEG_CS] = fes_i386::real_mode_segment(0x100);
        state.seg[fes_i386::SEG_ES] = fes_i386::real_mode_segment(0x100);
        state.gpr[fes_i386::REG_ESP] = 0x8000;
        state.eflags |= 0x400;  // DF, matching #1425's backwards copy.
        state.gpr[fes_i386::REG_ESI] = source - base;  // CS override
        state.gpr[fes_i386::REG_EDI] = c.destination;
        state.gpr[fes_i386::REG_ECX] = c.count;
        for (unsigned i = 0; i < code.size(); ++i) bus.ram[base + i] = rtl.poke(base + i, code[i]);
        for (unsigned i = 0; i < 8; ++i) bus.ram[source + i] = rtl.poke(source + i, uint8_t(0x90 + i));
        oracle.invalidate(base, code.size());
        oracle.set_state(state);
        State actual = state;
        if (c.mismatch) actual.gpr[fes_i386::REG_EAX] = 1;
        rtl.start(actual);
        Mismatches out;
        Outcome outcome;
        const Code own{base, base + uint32_t(code.size()), c.planned ? std::set<uint32_t>{base, base + 1, base + 2, base + 3, base + 4} : std::set<uint32_t>{}};
        try {
            outcome = lockstep(oracle, bus, rtl, entries, Fields{}, 64, false, summary, out,
                               base + uint32_t(code.size()), nullptr, &own);
        } catch (const std::exception &error) {
            out.add(std::string(c.label) + ".oracle-error:" + error.what(), 0, 1);
            oracle.reset();
        }
        Mismatches memory;
        end_run(bus, rtl, outcome.halted, memory);
        const bool expected_mismatch = c.mismatch || c.planned;
        const bool ok = outcome.code_store == c.stop && outcome.halted == c.halt
                     && outcome.rep_self_store == (!c.mismatch && !c.planned && c.destination == 1)
                     && memory.items.empty() && (expected_mismatch ? !out.items.empty() : out.items.empty());
        ++summary.runs;
        if (ok) ++summary.passed;
        else {
            ++summary.failed;
            std::cout << "FAIL directed:" << c.label << " stop " << outcome.code_store << " halt " << outcome.halted;
            for (const auto &item : out.items) std::cout << ' ' << item;
            for (const auto &item : memory.items) std::cout << ' ' << item;
            std::cout << '\n';
        }
        summary.cycles += rtl.cycles;
        rtl.cycles = 0;
        for (unsigned i = 0; i < code.size(); ++i) bus.ram[base + i] = rtl.poke(base + i, 0);
        for (unsigned i = 0; i < 8; ++i) bus.ram[source + i] = rtl.poke(source + i, 0);
        for (uint32_t address : rtl.written) {
            if (address < RAM_BYTES) bus.ram[address] = rtl.poke(address, 0);
            oracle.invalidate(address, 1);
        }
        oracle.invalidate(base, code.size());
        rtl.written.clear();
    }
    // These synthetic oracle writes resemble self-overlap only if the
    // instruction's bytes are incorrectly treated as a contiguous range.
    // Reject 16-bit IP wrap and 32-bit linear-address overflow separately.
    for (int boundary = 0; boundary < 2; ++boundary) {
        State state;
        state.seg[fes_i386::SEG_CS] = fes_i386::real_mode_segment(0);
        state.gpr[fes_i386::REG_ECX] = 8;
        state.eip = boundary ? 0x10 : 0xffff;
        state.seg[fes_i386::SEG_CS].base = boundary ? 0xfffffff0u : 0x1000u;
        const uint32_t written = boundary ? 0 : 0x11000;
        const uint8_t bytes[16] = {0x2e, 0xf3, 0xa4};
        const Code own{written, written + 8, {}};
        fes_i386::StepResult result;
        result.writes.push_back({written, written, 1});
        ++summary.runs;
        if (!rep_writes_own_instruction(&own, bytes, false, state, result, oracle)) ++summary.passed;
        else {
            ++summary.failed;
            std::cout << "FAIL directed:rep-" << (boundary ? "linear-overflow" : "ip-wrap") << '\n';
        }
    }
}

// Self-modifying code, from CS:0 at linear 1000h. The coherent cases run in
// lockstep with the oracle, which follows that profile: each stores into
// bytes the front end has fetched, and the instruction there must run the
// new bytes; the one that stored completes as it was decoded. The profile
// cases run the RTL alone, to its HLT, under each profile, and check one
// register: under queue16 a store with no byte 16 or more past its
// instruction leaves the bytes the front end holds (the CPU fetches the
// 32-byte line its instruction is in before that instruction reaches WB).
void run_smc_cases(fes_i386::Oracle &oracle, OracleBus &bus, Rtl &rtl, const std::vector<Entry> &entries,
                   Summary &summary) {
    State state;
    for (int k = 0; k < 6; ++k) state.seg[k] = fes_i386::real_mode_segment(0x100);
    state.eip = 0;
    state.gpr[fes_i386::REG_ESP] = 0x8000;
    auto nops = [](std::vector<uint8_t> code, size_t n, std::initializer_list<uint8_t> tail) {
        code.insert(code.end(), n, 0x90);
        code.insert(code.end(), tail);
        return code;
    };
    // MOV BYTE [CS:7], 5; MOV AL, 1: the next instruction's immediate.
    run_nop_case(oracle, bus, rtl, entries, summary, "smc-next-immediate",
                 {0x2e, 0xc6, 0x06, 0x07, 0x00, 0x05, 0xb0, 0x01}, state);
    // MOV BYTE [CS:6], 40h over a NOP: INC AX.
    run_nop_case(oracle, bus, rtl, entries, summary, "smc-next-opcode", {0x2e, 0xc6, 0x06, 0x06, 0x00, 0x40, 0x90}, state);
    // MOV BYTE [CS:1Bh], 2, 20 NOPs, MOV BL, 1.
    run_nop_case(oracle, bus, rtl, entries, summary, "smc-ahead",
                 nops({0x2e, 0xc6, 0x06, 0x1b, 0x00, 0x02}, 20, {0xb3, 0x01}), state);
    // MOV WORD [CS:1Fh], 1234h into MOV AX, imm16's immediate across the
    // line at 1020h.
    run_nop_case(oracle, bus, rtl, entries, summary, "smc-line-crossing",
                 nops({0x2e, 0xc7, 0x06, 0x1f, 0x00, 0x34, 0x12}, 23, {0xb8, 0x00, 0x00}), state);
    // MOV BYTE [CS:0Bh], 7; JMP +2; two NOPs; MOV CL, 1: a taken branch
    // after the store.
    run_nop_case(oracle, bus, rtl, entries, summary, "smc-then-jump",
                 {0x2e, 0xc6, 0x06, 0x0b, 0x00, 0x07, 0xeb, 0x02, 0x90, 0x90, 0xb1, 0x01}, state);
    // PUSH 05B2h with the stack in the code: MOV DL, 11h five NOPs on
    // becomes MOV DL, 5.
    State push = state;
    push.gpr[fes_i386::REG_ESP] = 0x000a;
    run_nop_case(oracle, bus, rtl, entries, summary, "smc-push", nops({0x68, 0xb2, 0x05}, 5, {0xb2, 0x11}), push);
    // REP STOSB of three NOPs over the three INC AX after it.
    State rep = state;
    rep.gpr[fes_i386::REG_EAX] = 0x90;
    rep.gpr[fes_i386::REG_ECX] = 3;
    rep.gpr[fes_i386::REG_EDI] = 2;
    run_nop_case(oracle, bus, rtl, entries, summary, "smc-rep-stos", {0xf3, 0xaa, 0x40, 0x40, 0x40}, rep);
    // MOV WORD [CS:0], 9090h over its own first bytes, then MOV AL, 1.
    run_nop_case(oracle, bus, rtl, entries, summary, "smc-own-bytes",
                 {0x2e, 0xc7, 0x06, 0x00, 0x00, 0x90, 0x90, 0xb0, 0x01}, state);
    // Through DS at 0: MOV BYTE [1006h], 5; MOV AL, 1.
    State ds = state;
    ds.seg[fes_i386::SEG_DS] = fes_i386::real_mode_segment(0);
    run_nop_case(oracle, bus, rtl, entries, summary, "smc-ds-alias", {0xc6, 0x06, 0x06, 0x10, 0x05, 0xb0, 0x01}, ds);
    // MOV CX, 3; L: INC BYTE [CS:9]; ADD AL, imm8; LOOP L: each pass adds
    // the immediate it has just incremented.
    run_nop_case(oracle, bus, rtl, entries, summary, "smc-loop",
                 {0xb9, 0x03, 0x00, 0x2e, 0xfe, 0x06, 0x09, 0x00, 0x04, 0x00, 0xe2, 0xf7}, state);

    struct Case {
        const char *label;
        std::vector<uint8_t> code;
        int reg;              // the GPR checked, its low word
        uint16_t coherent, queue16;
        uint32_t eax = 0, ecx = 0, edi = 0;
    };
    const std::vector<Case> cases = {
        // The next instruction's immediate, in the store's own block.
        {"next", {0x2e, 0xc6, 0x06, 0x07, 0x00, 0x05, 0xb0, 0x01, 0xf4}, fes_i386::REG_EAX, 0x05, 0x01},
        // The 16th byte after the store: MOV AH, 11h's immediate.
        {"byte-15", nops({0x2e, 0xc6, 0x06, 0x15, 0x00, 0x22}, 14, {0xb4, 0x11, 0xf4}), fes_i386::REG_EAX, 0x2200, 0x1100},
        // The 17th.
        {"byte-16", nops({0x2e, 0xc6, 0x06, 0x16, 0x00, 0x22}, 15, {0xb4, 0x11, 0xf4}), fes_i386::REG_EAX, 0x2200, 0x2200},
        // A word store over the 16th and 17th bytes: coherent.
        {"straddle", nops({0x2e, 0xc7, 0x06, 0x16, 0x00, 0x22, 0x33}, 14, {0xb8, 0x11, 0x11, 0xf4}), fes_i386::REG_EAX,
         0x3322, 0x3322},
        // REP STOSW of two NOP pairs over its own encoding and MOV BL, 11h
        // after it.
        {"own-and-next", {0xf3, 0xab, 0xb3, 0x11, 0xf4}, fes_i386::REG_EBX, 0x0000, 0x0011, 0x9090, 2, 0},
        // REP STOSB of 24 NOPs over the HLT after it and 22 bytes past the
        // window, then MOV BL, 22h; HLT: under queue16 the old HLT halts,
        // as the corpus's 386EX does after its REP MOVS and STOS over theirs.
        {"past-window", nops({0xf3, 0xaa, 0xf4}, 23, {0xb3, 0x22, 0xf4}), fes_i386::REG_EBX, 0x0022, 0x0000, 0x90, 24, 2},
    };
    for (const Case &c : cases) {
        for (int profile = 0; profile < 2; ++profile) {
            const std::string label = std::string("smc-") + (profile ? "queue16-" : "coherent-") + c.label;
            const uint32_t base = state.seg[fes_i386::SEG_CS].base;
            for (size_t i = 0; i < c.code.size(); ++i) rtl.poke(uint32_t(base + i), c.code[i]);
            rtl.top.queue16 = profile;
            State start = state;
            start.gpr[fes_i386::REG_EAX] = c.eax;
            start.gpr[fes_i386::REG_ECX] = c.ecx;
            start.gpr[fes_i386::REG_EDI] = c.edi;
            start.gpr[fes_i386::REG_EBX] = 0;
            rtl.start(start);
            for (int n = 0; n < 64 && !rtl.stopped(); ++n) rtl.next();
            const uint16_t got = uint16_t(rtl.state().gpr[c.reg]);
            const uint16_t want = profile ? c.queue16 : c.coherent;
            ++summary.runs;
            summary.cycles += rtl.cycles;
            rtl.cycles = 0;
            if (rtl.stopped() && !rtl.top.trace_unimplemented && got == want) {
                ++summary.passed;
            } else {
                ++summary.failed;
                std::cout << "FAIL directed:" << label << " value " << hex(want) << ' ' << hex(got) << '\n';
            }
            rtl.top.queue16 = 0;
            for (size_t i = 0; i < c.code.size(); ++i) rtl.poke(uint32_t(base + i), 0);
            for (uint32_t address : rtl.written) rtl.poke(address, 0);
            rtl.written.clear();
        }
    }
}

// The store-to-load check's cases (D holds a load behind the store in AG
// only when their addresses agree in bits 11:0 within the accesses' sizes),
// from CS:0 at linear 1000h, in lockstep with the oracle. Each runs
//   MOV CX, 2; L: NOT EDX; store; load; LOOP L; HLT
// so the second pass runs from the L1I with the load right behind the store,
// and stores the complement of the first pass's bytes: a load that misses
// the store's bytes reads the first pass's. The store is DL, DX or EDX to
// DS:[BX]; the load AL, AX or EAX from DS:[SI], SI = BX + d for d in -8..8,
// every pair of sizes. Each group counts as one case:
//   stld-mid    BX = 2010h
//   stld-line   BX = 201Eh: accesses that cross a line
//   stld-page   BX = 2FFEh: accesses that cross a page
//   stld-wrap   DS = 3000h, BX = FFFCh, SI = BX + d wrapped at 64 KiB:
//               a load past the wrap is 64 KiB from the store; the pairs
//               with an access that straddles FFFFh, which faults, are left out
//   stld-alias  SI = BX + 1000h + d: the load agrees with the store in bits
//               11:0 but not the same bytes, so it waits for nothing it needs
//   stld-late   INC BX before the store, whose address is then late at D
//   stld-push   PUSH DX or EDX, then a load of AL, AX or EAX from
//               SS:[ESP + d]: the load's base is late (the push writes ESP)
void run_stld_cases(fes_i386::Oracle &oracle, OracleBus &bus, Rtl &rtl, const std::vector<Entry> &entries,
                    Summary &summary) {
    State base;
    for (int k = 0; k < 6; ++k) base.seg[k] = fes_i386::real_mode_segment(0);
    base.seg[fes_i386::SEG_CS] = fes_i386::real_mode_segment(0x100);
    base.eip = 0;
    base.gpr[fes_i386::REG_ESP] = 0x8000;
    base.gpr[fes_i386::REG_EDX] = 0x12345678;
    const int sizes[3] = {1, 2, 4};
    auto store_bytes = [](int n) {
        return n == 1 ? std::vector<uint8_t>{0x88, 0x17} : n == 2 ? std::vector<uint8_t>{0x89, 0x17}
                                                                   : std::vector<uint8_t>{0x66, 0x89, 0x17};
    };
    auto load_bytes = [](int n) {
        return n == 1 ? std::vector<uint8_t>{0x8a, 0x04} : n == 2 ? std::vector<uint8_t>{0x8b, 0x04}
                                                                   : std::vector<uint8_t>{0x66, 0x8b, 0x04};
    };
    auto loop = [](const std::vector<uint8_t> &body) {
        std::vector<uint8_t> code = {0xb9, 0x02, 0x00, 0x66, 0xf7, 0xd2};  // MOV CX, 2; L: NOT EDX
        code.insert(code.end(), body.begin(), body.end());
        code.push_back(0xe2);  // LOOP L
        code.push_back(uint8_t(3 - int(code.size() + 1)));
        return code;
    };
    struct Group {
        const char *label;
        uint16_t ds, bx;
        uint32_t alias;
        bool late;
    };
    const Group groups[] = {
        {"stld-mid", 0, 0x2010, 0, false},     {"stld-line", 0, 0x201e, 0, false},
        {"stld-page", 0, 0x2ffe, 0, false},    {"stld-wrap", 0x3000, 0xfffc, 0, false},
        {"stld-alias", 0, 0x2010, 0x1000, false}, {"stld-late", 0, 0x2010, 0, true},
    };
    // A group's runs count as one case, which fails if any of them does.
    auto group = [&](const std::function<void()> &runs) {
        const uint64_t before = summary.runs, passed = summary.passed, failed = summary.failed;
        runs();
        const bool ok = summary.failed == failed;
        summary.runs = before + 1;
        summary.passed = passed + (ok ? 1 : 0);
        summary.failed = failed + (ok ? 0 : 1);
    };
    for (const Group &g : groups) group([&] {
        for (int ns : sizes)
            for (int nl : sizes)
                for (int d = -8; d <= 8; ++d) {
                    const uint32_t si = uint32_t(g.bx + g.alias + d) & 0xffff;
                    if (uint32_t(g.bx) + uint32_t(ns) > 0x10000 || si + uint32_t(nl) > 0x10000) continue;
                    State state = base;
                    state.seg[fes_i386::SEG_DS] = fes_i386::real_mode_segment(g.ds);
                    state.gpr[fes_i386::REG_EBX] = g.late ? uint32_t(g.bx - 1) : g.bx;
                    state.gpr[fes_i386::REG_ESI] = g.late ? uint32_t(g.bx + 1 + d) & 0xffff : si;
                    std::vector<uint8_t> body;
                    if (g.late) body.push_back(0x43);  // INC BX
                    const auto st = store_bytes(ns), ld = load_bytes(nl);
                    body.insert(body.end(), st.begin(), st.end());
                    body.insert(body.end(), ld.begin(), ld.end());
                    run_nop_case(oracle, bus, rtl, entries, summary,
                                 std::string(g.label) + ":s" + std::to_string(ns) + ":l" + std::to_string(nl) + ":d" +
                                     std::to_string(d),
                                 loop(body), state, 64);
                }
    });
    // stld-push: PUSH DX or EDX; MOV AL, AX or EAX, SS:[ESP + d].
    group([&] {
        for (int ns : {2, 4})
            for (int nl : sizes)
                for (int d = -8; d <= 8; ++d) {
                    std::vector<uint8_t> body;
                    if (ns == 4) body.push_back(0x66);
                    body.push_back(0x52);  // PUSH (E)DX
                    body.push_back(0x67);  // 32-bit addressing: [ESP + disp8]
                    if (nl == 4) body.push_back(0x66);
                    body.insert(body.end(), {uint8_t(nl == 1 ? 0x8a : 0x8b), 0x44, 0x24, uint8_t(int8_t(d))});
                    run_nop_case(oracle, bus, rtl, entries, summary,
                                 "stld-push:s" + std::to_string(ns) + ":l" + std::to_string(nl) + ":d" + std::to_string(d),
                                 loop(body), base, 64);
                }
    });
}

// The early ALU's cases (fes_i386_cpu, "The early ALU": AG's adder gives
// an ADD, INC, DEC or MOV's result, which a younger address or operand
// takes from M1), from CS:0 at linear 1000h, in lockstep with the oracle.
// Each runs MOV CX, 2; L: body; LOOP L; HLT, so the second pass runs from
// the L1I. ESI starts at 00AB2000h, so a 16-bit result must keep its high
// half, EBX at 10h, ESP at 8000h. Each group counts as one case:
//   ealu-16      ADD SI, imm8 or imm16, INC SI, DEC SI, then 0-3 NOPs,
//                then [SI] or MOV EAX, ESI
//   ealu-16-wrap the same from SI = FFFFh, which wraps at 16 bits
//   ealu-32      ADD ESI, imm8 or imm32, INC ESI, DEC ESI, MOV ESI, imm32,
//                MOV ESI, EBX both ways, ADD ESI, EBX both ways, then 0-3
//                NOPs, then [ESI], [ESI + EBX] or [EBX + ESI * 4] (a scaled
//                index, which waits a cycle at D), or MOV EAX, ESI
//   ealu-late    a source that is not ready at AG: a load into SI, then ADD
//                SI, 2; two loads, then ADD ESI, EDI; the ADD runs at EX
//   ealu-esp     ADD ESP or SP, then a push and a load from [ESP + d];
//                MOV EBP, ESP, then [BP]
//   ealu-chain   ADD ESI, then MOV EDI, ESI, then [EDI]; INC SI twice, then
//                [SI]
//   ealu-other   forms that run at EX: ADD BL, SUB SI, ADC SI, ADD SI, BX,
//                MOV SI, imm16, LEA SI, then [SI] or [BX]; ADD ESI, -1 then
//                SETC AL
void run_ealu_cases(fes_i386::Oracle &oracle, OracleBus &bus, Rtl &rtl, const std::vector<Entry> &entries,
                    Summary &summary) {
    State base;
    for (int k = 0; k < 6; ++k) base.seg[k] = fes_i386::real_mode_segment(0);
    base.seg[fes_i386::SEG_CS] = fes_i386::real_mode_segment(0x100);
    base.eip = 0;
    base.gpr[fes_i386::REG_ESP] = 0x8000;
    base.gpr[fes_i386::REG_ESI] = 0x00ab2000;
    base.gpr[fes_i386::REG_EBX] = 0x10;
    using Bytes = std::vector<uint8_t>;
    auto loop = [](const Bytes &body) {
        Bytes code = {0xb9, 0x02, 0x00};  // MOV CX, 2; L:
        code.insert(code.end(), body.begin(), body.end());
        code.push_back(0xe2);  // LOOP L
        code.push_back(uint8_t(3 - int(code.size() + 1)));
        return code;
    };
    auto group = [&](const std::function<void()> &runs) {
        const uint64_t before = summary.runs, passed = summary.passed, failed = summary.failed;
        runs();
        const bool ok = summary.failed == failed;
        summary.runs = before + 1;
        summary.passed = passed + (ok ? 1 : 0);
        summary.failed = failed + (ok ? 0 : 1);
    };
    auto run = [&](const std::string &label, const Bytes &body, const State &state) {
        run_nop_case(oracle, bus, rtl, entries, summary, label, loop(body), state, 64);
    };
    // Producer, 0-3 NOPs, consumer.
    auto distances = [&](const char *name, const std::vector<Bytes> &producers, const std::vector<Bytes> &consumers,
                         const State &state) {
        for (size_t p = 0; p < producers.size(); ++p)
            for (size_t c = 0; c < consumers.size(); ++c)
                for (int k = 0; k < 4; ++k) {
                    Bytes body = producers[p];
                    body.insert(body.end(), size_t(k), 0x90);
                    body.insert(body.end(), consumers[c].begin(), consumers[c].end());
                    run(std::string(name) + ":p" + std::to_string(p) + ":c" + std::to_string(c) + ":n" +
                            std::to_string(k),
                        body, state);
                }
    };
    const std::vector<Bytes> p16 = {{0x83, 0xc6, 0x02}, {0x81, 0xc6, 0x34, 0x12}, {0x46}, {0x4e}, {0x83, 0xc6, 0xfe}};
    const std::vector<Bytes> c16 = {{0x8a, 0x04}, {0x66, 0x89, 0xf0}};  // MOV AL, [SI]; MOV EAX, ESI
    group([&] { distances("ealu-16", p16, c16, base); });
    group([&] {
        State wrap = base;
        wrap.gpr[fes_i386::REG_ESI] = 0x00abffff;
        distances("ealu-16-wrap", p16, c16, wrap);
    });
    group([&] {
        const std::vector<Bytes> p32 = {
            {0x66, 0x83, 0xc6, 0x02},                    // ADD ESI, 2
            {0x66, 0x81, 0xc6, 0x10, 0x00, 0x00, 0x00},  // ADD ESI, 10h
            {0x66, 0x46},                                // INC ESI
            {0x66, 0x4e},                                // DEC ESI
            {0x66, 0xbe, 0x00, 0x30, 0x00, 0x00},        // MOV ESI, 3000h
            {0x66, 0x89, 0xde},                          // MOV ESI, EBX (89h)
            {0x66, 0x8b, 0xf3},                          // MOV ESI, EBX (8Bh)
            {0x66, 0x01, 0xde},                          // ADD ESI, EBX (01h)
            {0x66, 0x03, 0xf3},                          // ADD ESI, EBX (03h)
        };
        const std::vector<Bytes> c32 = {
            {0x67, 0x8a, 0x06},        // MOV AL, [ESI]
            {0x67, 0x8a, 0x04, 0x1e},  // MOV AL, [ESI + EBX]
            {0x67, 0x8a, 0x04, 0xb3},  // MOV AL, [EBX + ESI * 4]
            {0x66, 0x89, 0xf0},        // MOV EAX, ESI
        };
        State low = base;
        low.gpr[fes_i386::REG_ESI] = 0x2000;
        distances("ealu-32", p32, c32, low);
    });
    group([&] {
        State late = base;
        late.gpr[fes_i386::REG_EBX] = 0x1800;
        // MOV WORD [BX], 2100h; MOV SI, [BX]; ADD SI, 2; MOV AL, [SI]
        run("ealu-late:16", {0xc7, 0x07, 0x00, 0x21, 0x8b, 0x37, 0x83, 0xc6, 0x02, 0x8a, 0x04}, late);
        // MOV DWORD [BX], 2100h; MOV ESI, [BX]; MOV EDI, [BX]; ADD ESI, EDI; MOV AL, [ESI]
        run("ealu-late:32", {0x66, 0xc7, 0x07, 0x00, 0x21, 0x00, 0x00, 0x66, 0x8b, 0x37, 0x66, 0x8b, 0x3f, 0x66, 0x01,
                             0xfe, 0x67, 0x8a, 0x06},
            late);
        // The same with the ADD's two sources a load and an early ADD.
        run("ealu-late:mixed", {0x66, 0xc7, 0x07, 0x00, 0x21, 0x00, 0x00, 0x66, 0x8b, 0x37, 0x66, 0x83, 0xc7, 0x04, 0x66,
                                0x01, 0xfe, 0x67, 0x8a, 0x06},
            late);
    });
    group([&] {
        // ADD ESP, 4; PUSH EAX; MOV AX, [ESP + 4]
        run("ealu-esp:32", {0x66, 0x83, 0xc4, 0x04, 0x66, 0x50, 0x67, 0x8b, 0x44, 0x24, 0x04}, base);
        // ADD SP, 2; PUSH AX; MOV AX, [ESP + 2]
        run("ealu-esp:16", {0x83, 0xc4, 0x02, 0x50, 0x67, 0x8b, 0x44, 0x24, 0x02}, base);
        // MOV EBP, ESP; MOV AX, [BP]
        run("ealu-esp:bp", {0x66, 0x8b, 0xec, 0x8b, 0x46, 0x00}, base);
    });
    group([&] {
        State low = base;
        low.gpr[fes_i386::REG_ESI] = 0x2000;
        // ADD ESI, 2; MOV EDI, ESI; MOV AL, [EDI]
        run("ealu-chain:32", {0x66, 0x83, 0xc6, 0x02, 0x66, 0x89, 0xf7, 0x67, 0x8a, 0x07}, low);
        // INC SI; INC SI; MOV AL, [SI]
        run("ealu-chain:16", {0x46, 0x46, 0x8a, 0x04}, base);
    });
    group([&] {
        run("ealu-other:add8", {0x80, 0xc3, 0x02, 0x8a, 0x07}, base);        // ADD BL, 2; MOV AL, [BX]
        run("ealu-other:sub", {0x83, 0xee, 0x02, 0x8a, 0x04}, base);         // SUB SI, 2; MOV AL, [SI]
        run("ealu-other:adc", {0xf9, 0x13, 0xf3, 0x8a, 0x04}, base);         // STC; ADC SI, BX; MOV AL, [SI]
        run("ealu-other:add-rr16", {0x03, 0xf3, 0x8a, 0x04}, base);          // ADD SI, BX; MOV AL, [SI]
        run("ealu-other:mov-imm16", {0xbe, 0x00, 0x20, 0x8a, 0x04}, base);  // MOV SI, 2000h; MOV AL, [SI]
        run("ealu-other:lea16", {0x8d, 0x74, 0x02, 0x8a, 0x04}, base);       // LEA SI, [SI + 2]; MOV AL, [SI]
        State low = base;
        low.gpr[fes_i386::REG_ESI] = 0x2000;
        run("ealu-other:flags", {0x66, 0x83, 0xc6, 0xff, 0x0f, 0x92, 0xc0, 0x67, 0x8a, 0x26}, low);  // ADD ESI, -1; SETC AL; MOV AH, [ESI]
    });
}

// The load-forwarding cases (fes_i386_dfwd's LOAD kind: a 32-bit MOV,
// MOVZX or POP load's data reaches a younger address late into AG from the
// EX register's load data, then from that load data while the load is in
// EX), from CS:0 at linear 1000h, in lockstep with the oracle. Each runs
// MOV CX, 2; L: body; LOOP L; HLT, so the second pass runs from the L1I,
// and each body first stores the value the load reads, so the load also
// takes it from the store. EBX is 1800h, ESP 8000h. Each group counts as
// one case:
//   ldfwd-32     MOV ESI, [BX], MOVZX ESI, byte or word [BX], POP ESI, then
//                0-3 NOPs, then [ESI], [ESI + EBX], [EBX + ESI * 4] (a
//                scaled index, which waits a cycle at D), [SI] or
//                [ESP + ESI]
//   ldfwd-ealu   the same loads of 00AB2100h, then 0-3 NOPs, then ADD SI, 2
//                or ADD ESI, 2 (the early ALU, which takes the loaded high
//                half) and MOV EAX, ESI
//   ldfwd-esp    POP ESP, then [ESP]; POP ESI, then [ESI] and [ESP]; two
//                loads, then [ESI + EDI]
//   ldfwd-other  loads that still wait for EX: MOV SI, [BX] (a 16-bit load
//                keeps ESI's high half), MOVSX ESI, MOV ESI with an ADD
//                from memory, LODSD; then [SI] or [ESI] and MOV EAX, ESI
void run_ldfwd_cases(fes_i386::Oracle &oracle, OracleBus &bus, Rtl &rtl, const std::vector<Entry> &entries,
                     Summary &summary) {
    State base;
    for (int k = 0; k < 6; ++k) base.seg[k] = fes_i386::real_mode_segment(0);
    base.seg[fes_i386::SEG_CS] = fes_i386::real_mode_segment(0x100);
    base.eip = 0;
    base.gpr[fes_i386::REG_ESP] = 0x8000;
    base.gpr[fes_i386::REG_EBX] = 0x1800;
    base.gpr[fes_i386::REG_ESI] = 0x00cd0000;
    using Bytes = std::vector<uint8_t>;
    auto loop = [](const Bytes &body) {
        Bytes code = {0xb9, 0x02, 0x00};  // MOV CX, 2; L:
        code.insert(code.end(), body.begin(), body.end());
        code.push_back(0xe2);  // LOOP L
        code.push_back(uint8_t(3 - int(code.size() + 1)));
        return code;
    };
    auto group = [&](const std::function<void()> &runs) {
        const uint64_t before = summary.runs, passed = summary.passed, failed = summary.failed;
        runs();
        const bool ok = summary.failed == failed;
        summary.runs = before + 1;
        summary.passed = passed + (ok ? 1 : 0);
        summary.failed = failed + (ok ? 0 : 1);
    };
    auto run = [&](const std::string &label, const Bytes &body, const State &state) {
        run_nop_case(oracle, bus, rtl, entries, summary, label, loop(body), state, 64);
    };
    auto le32 = [](uint32_t v) {
        return Bytes{uint8_t(v), uint8_t(v >> 8), uint8_t(v >> 16), uint8_t(v >> 24)};
    };
    auto cat = [](std::initializer_list<Bytes> parts) {
        Bytes out;
        for (const Bytes &part : parts) out.insert(out.end(), part.begin(), part.end());
        return out;
    };
    // The loads of v: the store it reads, then the load.
    auto loads = [&](uint32_t v) {
        const Bytes store = cat({{0x66, 0xc7, 0x07}, le32(v)});  // MOV DWORD [BX], v
        return std::vector<Bytes>{
            cat({store, {0x66, 0x8b, 0x37}}),                  // MOV ESI, [BX]
            cat({store, {0x66, 0x0f, 0xb6, 0x37}}),            // MOVZX ESI, byte [BX]
            cat({store, {0x66, 0x0f, 0xb7, 0x37}}),            // MOVZX ESI, word [BX]
            cat({{0x66, 0x68}, le32(v), {0x66, 0x5e}}),        // PUSH DWORD v; POP ESI
        };
    };
    // Producer, 0-3 NOPs, consumer.
    auto distances = [&](const char *name, const std::vector<Bytes> &producers, const std::vector<Bytes> &consumers,
                         const State &state) {
        for (size_t p = 0; p < producers.size(); ++p)
            for (size_t c = 0; c < consumers.size(); ++c)
                for (int k = 0; k < 4; ++k) {
                    Bytes body = producers[p];
                    body.insert(body.end(), size_t(k), 0x90);
                    body.insert(body.end(), consumers[c].begin(), consumers[c].end());
                    run(std::string(name) + ":p" + std::to_string(p) + ":c" + std::to_string(c) + ":n" +
                            std::to_string(k),
                        body, state);
                }
    };
    group([&] {
        const std::vector<Bytes> consumers = {
            {0x67, 0x8a, 0x06},        // MOV AL, [ESI]
            {0x67, 0x8a, 0x04, 0x1e},  // MOV AL, [ESI + EBX]
            {0x67, 0x8a, 0x04, 0xb3},  // MOV AL, [EBX + ESI * 4]
            {0x8a, 0x04},              // MOV AL, [SI]
            {0x67, 0x8a, 0x04, 0x34},  // MOV AL, [ESP + ESI]
        };
        distances("ldfwd-32", loads(0x2155), consumers, base);
    });
    group([&] {
        const std::vector<Bytes> consumers = {
            {0x83, 0xc6, 0x02, 0x66, 0x89, 0xf0},        // ADD SI, 2; MOV EAX, ESI
            {0x66, 0x83, 0xc6, 0x02, 0x66, 0x89, 0xf0},  // ADD ESI, 2; MOV EAX, ESI
        };
        distances("ldfwd-ealu", loads(0x00ab21fe), consumers, base);
    });
    group([&] {
        // PUSH DWORD 7000h; POP ESP; MOV AX, [ESP]
        run("ldfwd-esp:pop-esp", cat({{0x66, 0x68}, le32(0x7000), {0x66, 0x5c, 0x67, 0x8b, 0x04, 0x24}}), base);
        // PUSH DWORD 2100h; POP ESI; MOV AL, [ESI]; MOV AX, [ESP]
        run("ldfwd-esp:pop-both",
            cat({{0x66, 0x68}, le32(0x2100), {0x66, 0x5e, 0x67, 0x8a, 0x06, 0x67, 0x8b, 0x04, 0x24}}), base);
        // PUSH DWORD 1000h; PUSH DWORD 2100h; POP ESI; POP EDI; MOV AL, [ESI + EDI]
        run("ldfwd-esp:two",
            cat({{0x66, 0x68}, le32(0x1000), {0x66, 0x68}, le32(0x2100), {0x66, 0x5e, 0x66, 0x5f, 0x67, 0x8a, 0x04, 0x3e}}),
            base);
        // MOV DWORD [BX], 2100h; MOV ESI, [BX]; MOV EDI, [ESI]; MOV AL, [EDI]: a chain of loads
        run("ldfwd-esp:chain",
            cat({{0x66, 0xc7, 0x07}, le32(0x2100), {0x66, 0xc7, 0x06, 0x00, 0x21}, le32(0x1800),
                 {0x66, 0x8b, 0x37, 0x67, 0x66, 0x8b, 0x3e, 0x67, 0x8a, 0x07}}),
            base);
    });
    group([&] {
        const Bytes store = cat({{0x66, 0xc7, 0x07}, le32(0xfedc2100)});  // MOV DWORD [BX], FEDC2100h
        // MOV SI, [BX]; MOV AL, [SI]; MOV EAX, ESI
        run("ldfwd-other:mov16", cat({store, {0x8b, 0x37, 0x8a, 0x04, 0x66, 0x89, 0xf0}}), base);
        // MOV SI, [BX]; ADD SI, 2; MOV EAX, ESI
        run("ldfwd-other:mov16-ealu", cat({store, {0x8b, 0x37, 0x83, 0xc6, 0x02, 0x66, 0x89, 0xf0}}), base);
        const Bytes small = cat({{0x66, 0xc7, 0x07}, le32(0x2180)});  // MOV DWORD [BX], 2180h
        // MOVSX ESI, byte [BX]; MOV EAX, ESI; MOVSX ESI, word [BX]; MOV AL, [ESI]
        run("ldfwd-other:movsx",
            cat({small, {0x66, 0x0f, 0xbe, 0x37, 0x66, 0x89, 0xf0, 0x66, 0x0f, 0xbf, 0x37, 0x67, 0x8a, 0x06}}), base);
        State zero = base;
        zero.gpr[fes_i386::REG_ESI] = 0;
        // ADD ESI, [BX]; MOV AL, [ESI]
        run("ldfwd-other:add", cat({small, {0x66, 0x03, 0x37, 0x67, 0x8a, 0x06}}), zero);
        // MOV SI, BX; LODSD; MOV AL, [EAX]
        run("ldfwd-other:lodsd", cat({small, {0x89, 0xde, 0x66, 0xad, 0x67, 0x8a, 0x00}}), base);
    });
}

// The branch target buffer's cases, from CS:0 at linear 1000h, in lockstep
// with the oracle. The BTB keeps its entries across runs, as across resets,
// so every case also runs over whatever the runs before left at 1000h.
//   btb-store-disp  a loop whose JMP back the BTB has learned, until a store
//                   through CS rewrites the JMP's displacement: the JMP
//                   runs the new one, though the BTB still sends fetch to
//                   the old target (the fetch check replays it)
//   btb-cs-size     a DEC CX; JNZ loop with a MOV AX, imm16 in 16-bit code,
//                   then the same bytes in 32-bit code (CS.D), where the
//                   MOV is five bytes and a CLI ends where the JNZ did: the
//                   entry the 16-bit loop left must not make the CLI branch
void run_btb_cases(fes_i386::Oracle &oracle, OracleBus &bus, Rtl &rtl, const std::vector<Entry> &entries,
                   Summary &summary) {
    State state;
    for (int k = 0; k < 6; ++k) state.seg[k] = fes_i386::real_mode_segment(0x100);
    state.eip = 0;
    state.gpr[fes_i386::REG_ESP] = 0x8000;
    // 00: MOV CX, 8; 03 L: DEC CX; JZ 19h; CMP CX, 3; JNE 11h;
    // 0B: MOV BYTE [CS:12h], 3; 11: JMP L (then JMP 16h); NOP x3;
    // 16: INC BX; JMP L; 19: HLT
    run_nop_case(oracle, bus, rtl, entries, summary, "btb-store-disp",
                 {0xb9, 0x08, 0x00, 0x49, 0x74, 0x13, 0x83, 0xf9, 0x03, 0x75, 0x06, 0x2e, 0xc6, 0x06, 0x12, 0x00,
                  0x03, 0xeb, 0xf0, 0x90, 0x90, 0x90, 0x43, 0xeb, 0xea}, state, 400);
    // L: MOV AX, 1; DEC CX; JNZ L; HLT. In 32-bit code: MOV EAX,
    // 75490001h; CLI; HLT.
    const std::vector<uint8_t> sized = {0xb8, 0x01, 0x00, 0x49, 0x75, 0xfa};
    State real = state;
    real.gpr[fes_i386::REG_ECX] = 6;
    run_nop_case(oracle, bus, rtl, entries, summary, "btb-cs-size-16", sized, real, 400);
    State pm = state;
    pm.cr0 = 0x7ffffff1;
    pm.seg[fes_i386::SEG_CS] = fes_i386::Segment{0x0008, 0x1000, 0xffff, 0x409b, true};
    for (int k : {fes_i386::SEG_ES, fes_i386::SEG_SS, fes_i386::SEG_DS, fes_i386::SEG_FS, fes_i386::SEG_GS})
        pm.seg[k] = fes_i386::Segment{0x0010, 0x1000, 0xffff, 0x93, true};
    pm.gpr[fes_i386::REG_ECX] = 6;
    run_nop_case(oracle, bus, rtl, entries, summary, "btb-cs-size-32", sized, pm, 400);
}

// The return stack's cases, from CS:0 at linear 1000h in real mode, in
// lockstep with the oracle. Each loops so the BTB learns its CALLs and RETs
// and the return stack predicts them, then breaks that prediction; every
// RET must go where its pop says, whatever the stack predicted.
//   ras-deep     recursion 20 deep, three times: past the stack's 16
//                entries, the outer RETs predict entries the wrap overwrote
//   ras-drop     calls whose return address is dropped: POP AX; JMP AX,
//                and ADD SP, 2; JMP, between calls that RET
//   ras-rewrite  a MOV over the return address on the stack before RET,
//                then a PUSH imm16; RET with no CALL
//   ras-sizes    RET imm16 after a PUSH and CALL, and a 32-bit CALL (66h E8h)
//                and RET (66h C3h) in 16-bit code
//   ras-int      an interrupt handler's frame, PUSHF and a far CALL, then
//                IRET, around a CALL and RET in the handler, inside a
//                called function (a directed case fails on any INT n)
//   ras-store    a store turns a learned RET into INC BX, with a RET
//                after it: the RET's entry now ends at the INC, where no
//                RET ends
//   ras-limit    a learned PUSH imm16; RET in CS 0180h, after CALLs in CS
//                0100h left the stack's entries below its base: the
//                predicted EIP, entry less CS.base, is past CS's limit, so
//                the next instruction stops on the wrong path until the
//                RET's redirect
void run_ras_cases(fes_i386::Oracle &oracle, OracleBus &bus, Rtl &rtl, const std::vector<Entry> &entries,
                   Summary &summary) {
    State state;
    for (int k = 0; k < 6; ++k) state.seg[k] = fes_i386::real_mode_segment(0x100);
    state.eip = 0;
    state.gpr[fes_i386::REG_ESP] = 0x8000;
    // MOV DX, 3; O: MOV CX, 20; CALL R; DEC DX; JNZ O; JMP done;
    // R: DEC CX; JZ Z; CALL R; Z: INC BX; RET; done:
    run_nop_case(oracle, bus, rtl, entries, summary, "ras-deep",
                 {0xba, 0x03, 0x00, 0xb9, 0x14, 0x00, 0xe8, 0x05, 0x00, 0x4a, 0x75, 0xf7, 0xeb, 0x08, 0x49, 0x74,
                  0x03, 0xe8, 0xfa, 0xff, 0x43, 0xc3}, state, 1000);
    // MOV DX, 6; O: CALL F; DEC DX; JNZ O; JMP done;
    // F: CALL G; CALL P; CALL S; B: CALL G; RET; G: INC BX; RET;
    // P: POP AX; JMP AX; S: ADD SP, 2; JMP B; done:
    run_nop_case(oracle, bus, rtl, entries, summary, "ras-drop",
                 {0xba, 0x06, 0x00, 0xe8, 0x05, 0x00, 0x4a, 0x75, 0xfa, 0xeb, 0x17, 0xe8, 0x0a, 0x00, 0xe8, 0x09,
                  0x00, 0xe8, 0x09, 0x00, 0xe8, 0x01, 0x00, 0xc3, 0x43, 0xc3, 0x58, 0xff, 0xe0, 0x83, 0xc4, 0x02,
                  0xeb, 0xf2}, state, 600);
    // MOV DX, 6; O: CALL T; B: DEC DX; JNZ O; JMP done;
    // T: CMP DX, 3; JNE R; MOV BP, SP; MOV WORD [BP], X; R: RET;
    // X: INC SI; PUSH B; RET; done:
    run_nop_case(oracle, bus, rtl, entries, summary, "ras-rewrite",
                 {0xba, 0x06, 0x00, 0xe8, 0x05, 0x00, 0x4a, 0x75, 0xfa, 0xeb, 0x12, 0x83, 0xfa, 0x03, 0x75, 0x07,
                  0x89, 0xe5, 0xc7, 0x46, 0x00, 0x18, 0x00, 0xc3, 0x46, 0x68, 0x06, 0x00, 0xc3}, state, 600);
    // MOV DX, 4; O: PUSH AX; CALL F; CALL G (66h E8h rel32); DEC DX; JNZ O;
    // JMP done; F: INC BX; RET 2; G: INC SI; RET (66h C3h); done:
    run_nop_case(oracle, bus, rtl, entries, summary, "ras-sizes",
                 {0xba, 0x04, 0x00, 0x50, 0xe8, 0x0b, 0x00, 0x66, 0xe8, 0x09, 0x00, 0x00, 0x00, 0x4a, 0x75, 0xf3,
                  0xeb, 0x07, 0x43, 0xc2, 0x02, 0x00, 0x46, 0x66, 0xc3}, state, 600);
    // MOV DX, 4; O: CALL F; DEC DX; JNZ O; JMP done;
    // F: PUSHF; CALL 0100h:H; INC BX; RET; H: CALL G; IRET; G: INC SI; RET; done:
    run_nop_case(oracle, bus, rtl, entries, summary, "ras-int",
                 {0xba, 0x04, 0x00, 0xe8, 0x05, 0x00, 0x4a, 0x75, 0xfa, 0xeb, 0x0e, 0x9c, 0x9a, 0x13, 0x00, 0x00,
                  0x01, 0x43, 0xc3, 0xe8, 0x01, 0x00, 0xcf, 0x46, 0xc3}, state, 600);
    // MOV DX, 6; O: CALL F; DEC DX; JNZ O; JMP done;
    // F: CMP DX, 3; JNE R; MOV BYTE [CS:R], 43h; R: RET; RET; done:
    run_nop_case(oracle, bus, rtl, entries, summary, "ras-store",
                 {0xba, 0x06, 0x00, 0xe8, 0x05, 0x00, 0x4a, 0x75, 0xfa, 0xeb, 0x0d, 0x83, 0xfa, 0x03, 0x75, 0x06,
                  0x2e, 0xc6, 0x06, 0x16, 0x00, 0x43, 0xc3, 0xc3}, state, 600);
    // MOV DX, 3; O: CALL F; DEC DX; JNZ O; MOV DX, 4; JMP 0180h:0; F: RET;
    // then at 800h, CS 0180h's offset 0: L: PUSH 4; RET; DEC DX; JNZ L.
    std::vector<uint8_t> limit = {0xba, 0x03, 0x00, 0xe8, 0x0b, 0x00, 0x4a, 0x75, 0xfa, 0xba, 0x04, 0x00,
                                  0xea, 0x00, 0x00, 0x80, 0x01, 0xc3};
    limit.resize(0x800, 0x90);
    limit.insert(limit.end(), {0x68, 0x04, 0x00, 0xc3, 0x4a, 0x75, 0xf9});
    run_nop_case(oracle, bus, rtl, entries, summary, "ras-limit", limit, state, 600);

    // 32-bit CS with a non-aligned base: a 16-bit CALL above FFFFh pushes
    // only its low return offset. Its RET must predict base + that offset,
    // not the full fall-through linear address. Loop eight times so the BTB
    // learns both sites and require several returns without a redirect.
    State pm = state;
    pm.cr0 = 0x7ffffff1;
    pm.seg[fes_i386::SEG_CS] = fes_i386::Segment{0x0008, 0x12345, 0x3ffff, 0x409b, true};
    for (int k : {fes_i386::SEG_ES, fes_i386::SEG_SS, fes_i386::SEG_DS, fes_i386::SEG_FS, fes_i386::SEG_GS})
        pm.seg[k] = fes_i386::Segment{0x0010, 0, 0x3ffff, 0x4093, true};
    pm.gpr[fes_i386::REG_ECX] = 8;
    std::vector<uint8_t> call16(0x10201, 0x90);
    const auto put = [](std::vector<uint8_t> &v, size_t at, std::initializer_list<uint8_t> bytes) {
        std::copy(bytes.begin(), bytes.end(), v.begin() + at);
    };
    put(call16, 0, {0xe9, 0xfb, 0x00, 0x01, 0x00});  // JMP 10100h
    put(call16, 0x10100, {0x66, 0xe8, 0xfc, 0x00}); // CALL16 0200h, return 0104h
    put(call16, 0x0200, {0x66, 0xc3});              // RET16
    put(call16, 0x0104, {0x49, 0x0f, 0x85, 0xf5, 0xff, 0x00, 0x00, 0xf4}); // DEC ECX; JNZ 10100h; HLT
    run_nop_case(oracle, bus, rtl, entries, summary, "ras-call16-high", call16, pm, 600, 4);

    std::vector<uint8_t> call32(0x10201, 0x90);
    put(call32, 0, {0xe9, 0xfb, 0x00, 0x01, 0x00});  // JMP 10100h
    put(call32, 0x10100, {0xe8, 0xfb, 0x00, 0x00, 0x00}); // CALL32 10200h
    put(call32, 0x10105, {0x49, 0x0f, 0x85, 0xf4, 0xff, 0xff, 0xff, 0xf4});
    put(call32, 0x10200, {0xc3});                   // RET32
    run_nop_case(oracle, bus, rtl, entries, summary, "ras-call32-high", call32, pm, 600, 4);

    // Alternate an indirect CALL16's target so its BTB prediction redirects
    // every iteration. The committed stack restore must still give each
    // already-trained RET16 the truncated return offset.
    State indirect = pm;
    indirect.gpr[fes_i386::REG_ECX] = 12;
    indirect.gpr[fes_i386::REG_EBX] = 0x0200;
    std::vector<uint8_t> call16_indirect(0x10103, 0x90);
    put(call16_indirect, 0, {0xe9, 0xfb, 0x00, 0x01, 0x00}); // JMP 10100h
    put(call16_indirect, 0x10100, {0x66, 0xff, 0xd3});        // CALL16 BX
    put(call16_indirect, 0x0200, {0x66, 0xc3});
    put(call16_indirect, 0x0210, {0x66, 0xc3});
    put(call16_indirect, 0x0103, {0x66, 0x83, 0xf3, 0x10, 0x49, 0x0f, 0x85, 0xf2, 0xff, 0x00, 0x00, 0xf4});
    run_nop_case(oracle, bus, rtl, entries, summary, "ras-call16-redirect", call16_indirect, indirect, 800, 4);
}

// The indirect near JMP and CALL cases (JMP r/m, CALL r/m), from CS:0 at
// linear 1000h in real mode, in lockstep with the oracle. Each loops so the
// BTB learns its indirect sites' last targets, then breaks the prediction;
// every JMP and CALL must go where its operand says.
//   ind-change    a CALL BX whose target changes once it is learned
//   ind-alt       a CALL BX and a JMP CX whose targets alternate every time
//   ind-call-ret  CALL [mem] to a function that CALLs BX; both RET, so each
//                 RET's prediction comes from an indirect CALL's push
//   ind-table     JMP [mem] through a slot a store rewrites
//   ind-sizes     CALL EBX and a 32-bit RET (66h), CALL [BX+SI], and JMP BX
//                 with EBX's upper half set, which JMP r/m16 drops
//   ind-int       an interrupt handler's frame, PUSHF and a far CALL, then
//                 IRET, around a CALL BX in the handler
//   ind-store     a store turns a learned CALL BX into INC SI; INC SI: its
//                 entry now ends where no CALL ends (the fetch check)
//   ind-limit     a learned JMP EBX whose target moves past CS's limit:
//                 #GP(0) at the JMP, though the BTB predicts it
//   ind-fault     a learned CALL [SI] whose operand load faults (a word at
//                 offset FFFFh): #GP(0) at the CALL, before its push
void run_ind_cases(fes_i386::Oracle &oracle, OracleBus &bus, Rtl &rtl, const std::vector<Entry> &entries,
                   Summary &summary) {
    State state;
    for (int k = 0; k < 6; ++k) state.seg[k] = fes_i386::real_mode_segment(0x100);
    state.eip = 0;
    state.gpr[fes_i386::REG_ESP] = 0x8000;
    // mov dx, 10; o:  mov bx, f; cmp dx, 4; ja c; mov bx, g; c:  call bx; dec dx; jnz o; jmp done; f:
    // inc si; ret; g:  inc di; ret; done:
    run_nop_case(oracle, bus, rtl, entries, summary, "ind-change",
                 {0xba, 0x0a, 0x00, 0xbb, 0x15, 0x00, 0x83, 0xfa, 0x04, 0x77, 0x03, 0xbb, 0x17, 0x00, 0xff, 0xd3,
                  0x4a, 0x75, 0xf0, 0xeb, 0x04, 0x46, 0xc3, 0x47, 0xc3}, state, 600);
    // mov dx, 8; mov bx, f; mov cx, a; o:  call bx; xor bx, f ^ g; jmp cx; a:  inc bp;
    // xor cx, a ^ b; jmp n; b:  inc sp; dec sp; xor cx, a ^ b; n:  dec dx;
    // jnz o; jmp done; f:  inc si; ret; g:  inc di; ret; done:
    run_nop_case(oracle, bus, rtl, entries, summary, "ind-alt",
                 {0xba, 0x08, 0x00, 0xbb, 0x20, 0x00, 0xb9, 0x10, 0x00, 0xff, 0xd3, 0x83, 0xf3, 0x02, 0xff, 0xe1,
                  0x45, 0x83, 0xf1, 0x06, 0xeb, 0x05, 0x44, 0x4c, 0x83, 0xf1, 0x06, 0x4a, 0x75, 0xeb, 0xeb, 0x04,
                  0x46, 0xc3, 0x47, 0xc3}, state, 600);
    // mov word [0x4000], f; mov bx, g; mov dx, 6; o:  call [0x4000]; dec dx; jnz o; jmp done; f:  call
    // bx; inc si; ret; g:  inc di; ret; done:
    run_nop_case(oracle, bus, rtl, entries, summary, "ind-call-ret",
                 {0xc7, 0x06, 0x00, 0x40, 0x15, 0x00, 0xbb, 0x19, 0x00, 0xba, 0x06, 0x00, 0xff, 0x16, 0x00, 0x40,
                  0x4a, 0x75, 0xf9, 0xeb, 0x06, 0xff, 0xd3, 0x46, 0xc3, 0x47, 0xc3}, state, 600);
    // mov word [0x4000], a; mov dx, 8; o:  jmp [0x4000]; a:  inc si; cmp dx, 4; jne n; mov word
    // [0x4000], b; jmp n; b:  inc di; n:  dec dx; jnz o; jmp done; done:
    run_nop_case(oracle, bus, rtl, entries, summary, "ind-table",
                 {0xc7, 0x06, 0x00, 0x40, 0x0d, 0x00, 0xba, 0x08, 0x00, 0xff, 0x26, 0x00, 0x40, 0x46, 0x83, 0xfa,
                  0x04, 0x75, 0x09, 0xc7, 0x06, 0x00, 0x40, 0x1b, 0x00, 0xeb, 0x01, 0x47, 0x4a, 0x75, 0xea, 0xeb,
                  0x00}, state, 600);
    // mov word [0x4000], g; mov dx, 4; o:  mov ebx, f; call ebx; mov bx, 0x4000; xor si, si; call
    // [bx+si]; mov ebx, 0x12340000 + n; jmp bx; n:  dec dx; jnz o; jmp done; f:  inc bp; o32 ret; g:
    // inc di; ret; done:
    run_nop_case(oracle, bus, rtl, entries, summary, "ind-sizes",
                 {0xc7, 0x06, 0x00, 0x40, 0x29, 0x00, 0xba, 0x04, 0x00, 0x66, 0xbb, 0x26, 0x00, 0x00, 0x00, 0x66,
                  0xff, 0xd3, 0xbb, 0x00, 0x40, 0x31, 0xf6, 0xff, 0x10, 0x66, 0xbb, 0x21, 0x00, 0x34, 0x12, 0xff,
                  0xe3, 0x4a, 0x75, 0xe5, 0xeb, 0x05, 0x45, 0x66, 0xc3, 0x47, 0xc3}, state, 600);
    // mov dx, 4; mov bx, g; o:  pushf; call 0x0100:h; dec dx; jnz o; jmp done; h:  call bx; iret; g:
    // inc si; ret; done:
    run_nop_case(oracle, bus, rtl, entries, summary, "ind-int",
                 {0xba, 0x04, 0x00, 0xbb, 0x14, 0x00, 0x9c, 0x9a, 0x11, 0x00, 0x00, 0x01, 0x4a, 0x75, 0xf7, 0xeb,
                  0x05, 0xff, 0xd3, 0xcf, 0x46, 0xc3}, state, 600);
    // mov dx, 6; o:  mov bx, f; cmp dx, 3; jne c; mov word [cs:c], 0x4646; c:  call bx; dec dx; jnz o;
    // jmp done; f:  inc di; ret; done:
    run_nop_case(oracle, bus, rtl, entries, summary, "ind-store",
                 {0xba, 0x06, 0x00, 0xbb, 0x19, 0x00, 0x83, 0xfa, 0x03, 0x75, 0x07, 0x2e, 0xc7, 0x06, 0x12, 0x00,
                  0x46, 0x46, 0xff, 0xd3, 0x4a, 0x75, 0xec, 0xeb, 0x02, 0x47, 0xc3}, state, 600);
    // mov dx, 4; o:  mov ebx, n; cmp dx, 1; jne j; mov ebx, 0x10000; j:  jmp ebx; n:  dec dx; jnz o
    run_fault_case(oracle, bus, rtl, entries, summary, "ind-limit",
                   {0xba, 0x04, 0x00, 0x66, 0xbb, 0x17, 0x00, 0x00, 0x00, 0x83, 0xfa, 0x01, 0x75, 0x06, 0x66, 0xbb,
                  0x00, 0x00, 0x01, 0x00, 0x66, 0xff, 0xe3, 0x4a, 0x75, 0xe9}, state,
                   false, 0, nullptr, 13, false, UINT32_MAX, UINT32_MAX, 0x14, 200);
    // mov word [0x4000], f; mov dx, 4; o:  mov si, 0x4000; cmp dx, 1; jne c; mov si, 0xffff; c:  call
    // [si]; dec dx; jnz o; f:  ret
    run_fault_case(oracle, bus, rtl, entries, summary, "ind-fault",
                   {0xc7, 0x06, 0x00, 0x40, 0x19, 0x00, 0xba, 0x04, 0x00, 0xbe, 0x00, 0x40, 0x83, 0xfa, 0x01, 0x75,
                  0x03, 0xbe, 0xff, 0xff, 0xff, 0x14, 0x4a, 0x75, 0xf0, 0xc3}, state,
                   false, 0, nullptr, 13, false, UINT32_MAX, UINT32_MAX, 0x14, 200);
}

// ---- SingleStepTests mode ---------------------------------------------------------------

constexpr std::array<const char *, 20> MOO_REGISTERS = {
    "cr0", "cr3", "eax", "ebx", "ecx", "edx", "esi", "edi", "ebp", "esp",
    "cs", "ds", "es", "fs", "gs", "ss", "eip", "eflags", "dr6", "dr7"};
using Registers = std::array<uint32_t, MOO_REGISTERS.size()>;

struct Test {
    std::string label;
    Registers initial{}, final{};
    uint32_t final_mask = 0;
    std::vector<std::pair<uint32_t, uint8_t>> initial_ram, final_ram;
    int exception = -1;
    Fields corpus_only, oracle_only;
};

uint32_t read_hex(std::istream &input) {
    std::string token;
    if (!(input >> token)) throw std::runtime_error("truncated test line");
    size_t used = 0;
    unsigned long value = std::stoul(token, &used, 16);
    if (used != token.size() || value > 0xffffffffUL) throw std::runtime_error("bad number: " + token);
    return uint32_t(value);
}

Test parse(const std::string &line) {
    std::istringstream input(line);
    Test test;
    if (!(input >> test.label)) throw std::runtime_error("empty test line");
    for (auto &value : test.initial) value = read_hex(input);
    test.final_mask = read_hex(input);
    test.final = test.initial;
    for (size_t n = 0; n < test.final.size(); ++n)
        if (test.final_mask & (1u << n)) test.final[n] = read_hex(input);
    for (auto *ram : {&test.initial_ram, &test.final_ram}) {
        uint32_t count = read_hex(input);
        if (count > 4096) throw std::runtime_error("RAM list too long");
        for (uint32_t n = 0; n < count; ++n) {
            uint32_t address = read_hex(input), value = read_hex(input);
            if (address >= RAM_BYTES || value > 0xff) throw std::runtime_error("bad RAM entry");
            ram->emplace_back(address, uint8_t(value));
        }
    }
    std::string exception;
    if (!(input >> exception)) throw std::runtime_error("missing exception field");
    test.exception = exception == "-1" ? -1 : int(std::stoul(exception, nullptr, 16));
    for (Fields *fields : {&test.corpus_only, &test.oracle_only}) {
        uint32_t count = read_hex(input);
        for (uint32_t n = 0; n < count; ++n) {
            std::string field;
            if (!(input >> field)) throw std::runtime_error("truncated field list");
            fields->add(field);
        }
    }
    return test;
}

State to_state(const Registers &r) {
    State state;
    state.cr0 = r[0];
    state.cr3 = r[1];
    const int gpr_order[] = {fes_i386::REG_EAX, fes_i386::REG_EBX, fes_i386::REG_ECX, fes_i386::REG_EDX,
                             fes_i386::REG_ESI, fes_i386::REG_EDI, fes_i386::REG_EBP, fes_i386::REG_ESP};
    for (int n = 0; n < 8; ++n) state.gpr[gpr_order[n]] = r[2 + n];
    const int seg_order[] = {fes_i386::SEG_CS, fes_i386::SEG_DS, fes_i386::SEG_ES,
                             fes_i386::SEG_FS, fes_i386::SEG_GS, fes_i386::SEG_SS};
    for (int n = 0; n < 6; ++n) state.seg[seg_order[n]] = fes_i386::real_mode_segment(uint16_t(r[10 + n]));
    state.eip = r[16];
    state.eflags = r[17] & EFLAGS_MASK;
    // DR6's and DR7's fixed bits as a 386 holds them (the corpus lists 0;
    // none of its instructions touch the debug registers).
    state.dr6 = r[18] | 0xffff0ff0u;
    state.dr7 = r[19] | 0x400u;
    return state;
}

// The RTL's final state against the corpus's: every register and RAM byte
// the corpus lists, except fields that follow the oracle.
void compare_corpus(const Test &test, const State &got, const Rtl &rtl, Mismatches &out) {
    const State want = to_state(test.final);
    Fields skip = test.oracle_only;
    compare(want, got, skip, "corpus.", out);
    (void)rtl;
    for (auto [address, value] : test.final_ram)
        if (!skip.has("ram") && rtl.ram[address] != value) out.add("corpus.ram." + hex(address), value, rtl.ram[address]);
}

// Real-mode segment caches in the oracle's state keep only what the corpus
// gives; the RTL loads the same.
int run_corpus(fes_i386::Oracle &oracle, OracleBus &bus, Rtl &rtl, const std::vector<Entry> &entries,
               Summary &summary) {
    std::string line;
    while (std::getline(std::cin, line)) {
        if (line.empty()) continue;
        Test test = parse(line);
        // The MMIO window, unless the test's code starts or ends near it.
        const bool window = clear_of_window(uint32_t(uint16_t(test.initial[10])) * 16 + test.initial[16])
                         && clear_of_window(uint32_t(uint16_t(test.final[10])) * 16 + test.final[16]);
        set_window(oracle, bus, rtl, window);
        summary.mmio_runs += window;
        for (auto [address, value] : test.initial_ram) {
            bus.ram[address] = value;
            rtl.poke(address, value);
        }
        for (auto [address, value] : test.initial_ram) oracle.invalidate(address, 1);
        const State initial = to_state(test.initial);
        oracle.set_state(initial);
        rtl.start(initial);
        bus.io.reset(true);
        rtl.io.reset(true);

        Mismatches out;
        Outcome outcome;
        try {
            outcome = lockstep(oracle, bus, rtl, entries, test.corpus_only, 64, false, summary, out);
        } catch (const std::exception &error) {
            out.add(std::string("oracle-error:") + error.what(), 0, 0);
            oracle.reset();
        }
        if (out.items.empty()) {
            if (!outcome.halted) {
                out.add("halt", 1, 0);
            } else {
                // An exception or a software interrupt is the corpus's
                // exception: the run goes on into the handler, to its HLT.
                const int taken = outcome.exception >= 0 ? outcome.exception : outcome.interrupt;
                if (taken != test.exception)
                    out.add("corpus.exception", test.exception >= 0 ? uint32_t(test.exception) : 0xffffffffu,
                            taken >= 0 ? uint32_t(taken) : 0xffffffffu);
                compare_corpus(test, rtl.state(), rtl, out);
            }
        }
        end_run(bus, rtl, outcome.halted, out);
        if (outcome.halted) {
            ++summary.halts;
            summary.interrupts += outcome.interrupt >= 0;
            if (outcome.exception >= 0) {
                ++summary.faults;
                ++summary.fault_vectors[outcome.exception];
            }
        }
        summary.cycles += rtl.cycles;
        rtl.cycles = 0;
        for (auto [address, value] : test.initial_ram) bus.ram[address] = rtl.poke(address, 0);
        for (auto [address, value] : test.final_ram) bus.ram[address] = rtl.poke(address, 0);
        for (uint32_t address : rtl.written) {
            if (address < RAM_BYTES) bus.ram[address] = rtl.poke(address, 0);
            oracle.invalidate(address, 1);
        }
        rtl.written.clear();
        ++summary.runs;
        if (out.items.empty()) {
            ++summary.passed;
        } else {
            ++summary.failed;
            std::cout << "FAIL " << test.label;
            for (auto &item : out.items) std::cout << ' ' << item;
            std::cout << '\n';
        }
    }
    return 0;
}

// ---- Random programs ----------------------------------------------------------------------

// Instructions of the build, laid out with branch targets on instruction
// boundaries: straight-line code, branches, loops, pushes and pops,
// subroutines and stack frames.
class Generator {
public:
    // side is seeded from a copy of random, so it takes nothing from random:
    // a draw from side leaves every program a seed gives as it was.
    explicit Generator(std::mt19937_64 &random) : rng(random), side(std::mt19937_64(random)()) {}

    struct Item {
        std::vector<uint8_t> bytes;
        int target = -1;     // branch: the item it jumps to
        unsigned rel_at = 0;  // where the displacement starts
        unsigned rel_size = 0;
        // A far transfer to target: rel_at holds a far pointer (its offset,
        // rel_size bytes, then the selector), or the offset or selector a
        // MOV stores for an indirect one. NEAR_ABS: the target's EIP, which a
        // MOV loads or stores for a CALL r/m, plus target_byte (a store that
        // rewrites the target).
        // PM_OFF: a protected-mode far transfer's offset at rel_at, the
        // target's EIP under the program's own CS base, which the code
        // descriptors take (pm_block); its selector is in the bytes already.
        // LIN_ABS: the target's linear address plus target_byte, 32 bits at
        // rel_at, which a MOV loads for a breakpoint's DRn (debug_block).
        enum { NEAR, FAR_PTR, FAR_OFF, FAR_SEL, NEAR_ABS, PM_OFF, LIN_ABS } far = NEAR;
        unsigned target_byte = 0;
        unsigned rewrites = 0;  // the bytes from there a store rewrites (smc_block)
    };

    // The linear addresses the last program's stores rewrite.
    std::set<uint32_t> rewritten;
    // Protected-mode blocks per hundred items (pm_block), and the memory
    // the last program's blocks read: its GDT, LGDT's pointer and a scratch
    // area (image, poked before the run).
    unsigned pm_weight = 2;
    // tasks: the task-switch programs (FES_I386_TASKS; Phase 5's fourth
    // slice): H and its gates, pm_task. Off, a seed's programs are as they
    // were before them, so earlier repros reproduce.
    bool tasks = false;
    // debug: the debug programs (FES_I386_DEBUG; Phase 5's fifth slice),
    // whose debug_block items are drawn from side.
    bool debug = false;
    // undefined: now and then an encoding the 386 rejects in place of an
    // instruction (FES_I386_UNDEFINED; #1701), wherever the program runs:
    // real mode, protected mode at CPL 0 and 3, V86 mode. Its #UD ends the
    // program. Off, a seed's programs are as they were.
    bool undefined = false;
    // isa486: the 486 identity's programs, against the level-4 oracle
    // (run_random with it): now and then a 486 form in place of an
    // instruction (i486_instruction), INVLPG and PTE remaps in the paging
    // bursts (pg_486), and the encodings a 486 rejects in undefined_encoding.
    // Every choice is drawn from side. Off, a seed's programs are as they
    // were.
    bool isa486 = false;
    std::vector<std::pair<uint32_t, uint8_t>> image;

    // base: the program's linear address, which far targets need; eip: its
    // first instruction's EIP, which near absolute targets need.
    std::vector<uint8_t> program(unsigned count, uint32_t base, uint32_t eip) {
        items.clear();
        fence = 0;
        cs_moved = false;
        program_base = base;
        tr_loaded = false;
        program_eip = eip;
        gdt_table();
        while (items.size() < count) {
            if (debug && side() % 100 < 12) {
                debug_block();
                continue;
            }
            const unsigned kind = pick(100);
            if (kind < 6) forward_branch();
            else if (kind < 9) loop_block();
            else if (kind < 10) backward_jump();
            else if (kind < 16) items.push_back(Item{stack_op(pick(2), pick(3) == 0, false), -1, 0, 0});
            else if (kind < 19) call_block(0);
            else if (kind < 21) frame_block();
            else if (kind < 22) far_jump();
            else if (kind < 25) ucode_block();
            else if (kind < 27) items.push_back(Item{muldiv_pair(), -1, 0, 0});
            else if (kind < 31) string_block();
            else if (kind < 32) enter_block();
            else if (kind < 34) io_block();
            else if (kind < 35) {  // STI, HLT: the HLT wakes on INTR (Irq)
                items.push_back(Item{{0xfb}, -1, 0, 0});
                items.push_back(Item{{0xf4}, -1, 0, 0});
            } else if (kind < 37) shadow_block();
            else if (kind < 39) smc_block();
            else if (kind < 39 + pm_weight) pm_block();
            else items.push_back(Item{instruction(false), -1, 0, 0});
        }
        items.push_back(Item{{0xf4}, -1, 0, 0});
        return layout();
    }

private:
    std::mt19937_64 &rng;
    std::mt19937_64 side;  // choices added after a seed's programs were fixed (#1663)
    std::vector<Item> items;
    int fence = 0;  // no backward jump lands before here: inside a subroutine
    // A far transfer has run code under another CS, where a target's EIP
    // is not program_eip plus its offset.
    bool cs_moved = false;
    uint32_t program_base = 0, program_eip = 0;

    unsigned pick(unsigned n) { return unsigned(rng() % n); }
    uint8_t byte() { return uint8_t(rng()); }

    // Up to three segment or REP prefixes, then 66h and 67h at random, and
    // now and then a LOCK, which is #UD on every instruction here.
    void prefixes(std::vector<uint8_t> &out, bool &os32) {
        static const uint8_t harmless[] = {0x26, 0x2e, 0x36, 0x3e, 0x64, 0x65, 0xf2, 0xf3};
        os32 = false;
        for (int n = 0; n < 3 && pick(5) == 0; ++n) out.push_back(harmless[pick(8)]);
        if (pick(400) == 0) out.push_back(0xf0);
        if (pick(3) == 0) {
            out.push_back(0x66);
            os32 = true;
        }
        if (pick(5) == 0) out.push_back(0x67);
    }
    void imm(std::vector<uint8_t> &out, unsigned bytes) {
        for (unsigned i = 0; i < bytes; ++i) out.push_back(byte());
    }
    // One non-branch instruction; keep_ecx avoids writing ECX (a loop body),
    // keep_stack writing ESP, SS or memory (a subroutine's body, which must
    // leave its return address where RET finds it).
    // An encoding the 386's decoder rejects (reenigne/x86_microcode 80386
    // decoder23.txt), with prefixes and now and then LOCK, and the operand
    // bytes its ModRM names (as a 16-bit or 32-bit address, at random). Not
    // 0F 0D or 0F 01 /7 with memory, which Bochs runs (divergences.toml
    // ud-0f0d, ud-invlpg), nor 0F 38 and 0F 3A, which it cannot step.
    std::vector<uint8_t> undefined_encoding() {
        static const uint8_t ud_0f[] = {
            0x04, 0x05, 0x08, 0x09, 0x0a, 0x0b, 0x0c, 0x0e, 0x0f, 0x14, 0x18, 0x1f, 0x25, 0x27, 0x28, 0x30,
            0x31, 0x32, 0x37, 0x40, 0x4f, 0x60, 0x6f, 0x77, 0x7f, 0xa2, 0xa6, 0xa7, 0xaa, 0xae, 0xb0, 0xb1,
            0xb8, 0xb9, 0xc0, 0xc1, 0xc7, 0xc8, 0xcf, 0xd0, 0xe7, 0xf0, 0xff};
        // A 486's: the 386's without INVD, WBINVD, CPUID, CMPXCHG, XADD and
        // BSWAP (08, 09, A2, B0, B1, C0, C1, C8, CF), which it runs.
        static const uint8_t ud_0f_486[] = {
            0x04, 0x05, 0x0a, 0x0b, 0x0c, 0x0e, 0x0f, 0x14, 0x18, 0x1f, 0x25, 0x27, 0x28, 0x30,
            0x31, 0x32, 0x37, 0x40, 0x4f, 0x60, 0x6f, 0x77, 0x7f, 0xa6, 0xa7, 0xaa, 0xae,
            0xb8, 0xb9, 0xc7, 0xd0, 0xe7, 0xf0, 0xff};
        std::vector<uint8_t> out;
        for (int n = 0; n < 2 && side() % 3 == 0; ++n) out.push_back(uint8_t(0x26 + 8 * (side() % 4)));
        if (side() % 3 == 0) out.push_back(0x66);
        if (side() % 3 == 0) out.push_back(0x67);
        if (side() % 6 == 0) out.push_back(0xf0);
        uint8_t modrm = uint8_t(side());
        auto reg = [&](unsigned r) { modrm = uint8_t((modrm & 0xc7) | r << 3); };
        auto regform = [&]() { modrm |= 0xc0; };
        switch (side() % 12) {
        case 0: case 1: case 2: case 3:
            out.insert(out.end(), {0x0f, isa486 ? ud_0f_486[side() % sizeof ud_0f_486] : ud_0f[side() % sizeof ud_0f]});
            break;
        case 4: out.push_back(0xfe); reg(2 + unsigned(side() % 6)); break;
        case 5: out.push_back(0xff); reg(7); break;
        case 6: out.insert(out.end(), {0x0f, 0xba}); reg(unsigned(side() % 4)); break;
        case 7: {
            static const uint8_t ops[] = {0x8f, 0xc6, 0xc7};
            out.push_back(ops[side() % 3]);
            reg(1 + unsigned(side() % 7));
            break;
        }
        case 8: {  // a memory-only instruction with a register operand
            static const uint8_t ops[] = {0x8d, 0xc4, 0xc5, 0x62};
            if (side() % 4 == 0) out.insert(out.end(), {0x0f, uint8_t(side() % 2 ? 0xb2 : 0xb4 + side() % 2)});
            else out.push_back(ops[side() % 4]);
            regform();
            break;
        }
        case 9:  // group 7 /5, /7 by register, /0-/3 by register
            out.insert(out.end(), {0x0f, 0x01});
            if (side() % 2) reg(5);
            else { reg(side() % 2 ? 7 : unsigned(side() % 4)); regform(); }
            break;
        case 10: {  // CR1, CR4-CR7, TR0-TR3 (TR0-TR2 on a 486, which has TR3)
            static const uint8_t ops[] = {0x20, 0x22, 0x24, 0x26};
            const uint8_t op = ops[side() % 4];
            out.insert(out.end(), {0x0f, op});
            if (op < 0x24) reg(side() % 2 ? 1 : 4 + unsigned(side() % 4));
            else reg(unsigned(side() % (isa486 ? 3 : 4)));
            break;
        }
        default:  // MOV Sreg 6, 7 and to CS; group 6 /6, /7
            if (side() % 2) { out.push_back(side() % 2 ? 0x8c : 0x8e); reg(side() % 3 == 0 && out.back() == 0x8e ? 1 : 6 + unsigned(side() % 2)); }
            else { out.insert(out.end(), {0x0f, 0x00}); reg(6 + unsigned(side() % 2)); }
            break;
        }
        out.push_back(modrm);
        for (unsigned n = unsigned(side() % 5); n; --n) out.push_back(uint8_t(side()));  // SIB, displacement, immediate
        return out;
    }

    // ---- The 486 forms (isa486), every choice from side -------------------------
    unsigned s486(unsigned n) { return unsigned(side() % n); }
    // A general register for a 486 form's operand of that width: never ESP
    // (SP; for a byte, AH is fine), and not ECX (CX, CL, CH) under keep_ecx.
    unsigned reg486(bool keep_ecx, bool byte) {
        for (;;) {
            const unsigned r = s486(8);
            if (!byte && r == 4) continue;
            if (keep_ecx && (r == 1 || (byte && r == 5))) continue;
            return r;
        }
    }
    // A segment override now and then (never CS, which would store into the
    // code), then 66h for a 32-bit operand.
    void prefix486(std::vector<uint8_t> &out, bool os32) {
        static const uint8_t seg[] = {0x26, 0x36, 0x3e, 0x64, 0x65};
        if (s486(4) == 0) out.push_back(seg[s486(5)]);
        if (os32) out.push_back(0x66);
    }
    // ModRM with reg and a 16-bit-addressed memory operand, and its
    // displacement.
    void mem486(std::vector<uint8_t> &out, unsigned reg) {
        const unsigned mod = s486(3), rm = s486(8);
        out.push_back(uint8_t(mod << 6 | reg << 3 | rm));
        const unsigned disp = mod == 1 ? 1 : mod == 2 || (mod == 0 && rm == 6) ? 2 : 0;
        for (unsigned n = 0; n < disp; ++n) out.push_back(uint8_t(side()));
    }
    // One 486 form, in 16-bit code, as one item (a CPUID with its leaf's
    // MOV, a CMPXCHG with the MOV that makes it equal, AC's toggle); empty
    // when keep_ecx or keep_stack rules the drawn form out:
    //   BSWAP r32 and, now and then, r16 (66h left out; Deano, 21 November
    //   2026: the low word becomes zero);
    //   XADD and CMPXCHG of each size, register and memory forms, LOCK now
    //   and then on a memory form (and rarely on a register one, #UD); a
    //   CMPXCHG often after a MOV of the accumulator into its destination,
    //   so it finds them equal;
    //   INVD, WBINVD and INVLPG m (at CPL 3 and in V86 mode #GP(0));
    //   CPUID of leaf 0, 1, 2 or a random one;
    //   AC toggled by PUSHFD, POP, XOR and POPFD, so that at CPL 3 with
    //   CR0.AM set the program's misaligned accesses raise #AC.
    std::vector<uint8_t> i486_instruction(bool keep_ecx, bool keep_stack) {
        std::vector<uint8_t> out;
        const bool wide = s486(3) != 0, os32 = wide && s486(2);
        const uint8_t w = wide ? 1 : 0;
        switch (s486(16)) {
        case 0: case 1: {  // BSWAP
            if (s486(5)) out.push_back(0x66);
            out.insert(out.end(), {0x0f, uint8_t(0xc8 | reg486(keep_ecx, false))});
            break;
        }
        case 2: case 3: case 4: case 5: {  // XADD
            const bool mem = !keep_stack && s486(2);
            if (mem && s486(3) == 0) out.push_back(0xf0);
            prefix486(out, os32);
            out.insert(out.end(), {0x0f, uint8_t(0xc0 | w)});
            const unsigned reg = reg486(keep_ecx, !wide);
            if (mem) mem486(out, reg);
            else out.push_back(uint8_t(0xc0 | reg << 3 | reg486(keep_ecx, !wide)));
            break;
        }
        case 6: case 7: case 8: case 9: {  // CMPXCHG
            const bool mem = !keep_stack && s486(2), equal = s486(2);
            const unsigned reg = reg486(keep_ecx, !wide);
            std::vector<uint8_t> body;
            if (mem && s486(3) == 0) body.push_back(0xf0);
            prefix486(body, os32);
            const size_t opcode = body.size();
            body.insert(body.end(), {0x0f, uint8_t(0xb0 | w)});
            if (mem) mem486(body, reg);
            else body.push_back(uint8_t(0xc0 | reg << 3 | reg486(keep_ecx, !wide)));
            if (equal) {  // MOV r/m, accumulator: the same operand, so ZF is set
                std::vector<uint8_t> mov(body.begin(), body.begin() + long(opcode));
                if (!mov.empty() && mov.front() == 0xf0) mov.erase(mov.begin());
                mov.push_back(uint8_t(0x88 | w));
                mov.push_back(uint8_t(body[opcode + 2] & 0xc7));
                mov.insert(mov.end(), body.begin() + long(opcode) + 3, body.end());
                out = mov;
            }
            out.insert(out.end(), body.begin(), body.end());
            break;
        }
        case 10:  // LOCK on a register XADD or CMPXCHG now and then: #UD
            if (s486(4) == 0) {
                out.insert(out.end(), {0xf0, 0x0f, uint8_t((s486(2) ? 0xc0 : 0xb0) | w),
                                       uint8_t(0xc0 | reg486(keep_ecx, !wide) << 3 | reg486(keep_ecx, !wide))});
                break;
            }
            [[fallthrough]];
        case 11:  // INVD or WBINVD
            out.insert(out.end(), {0x0f, uint8_t(s486(2) ? 0x08 : 0x09)});
            break;
        case 12:  // INVLPG m
            prefix486(out, false);
            out.insert(out.end(), {0x0f, 0x01});
            mem486(out, 7);
            break;
        case 13: case 14: {  // CPUID of a leaf
            if (keep_ecx) break;
            static const uint32_t leaves[] = {0, 1, 1, 2};
            const uint32_t leaf = s486(5) ? leaves[s486(4)] : uint32_t(side());
            out.insert(out.end(), {0x66, 0xb8});
            put32(out, leaf);
            out.insert(out.end(), {0x0f, 0xa2});
            break;
        }
        default:  // AC toggled: PUSHFD; POP EAX; XOR EAX, 40000h; PUSH EAX; POPFD
            if (keep_stack) break;
            out = {0x66, 0x9c, 0x66, 0x58, 0x66, 0x35, 0x00, 0x00, 0x04, 0x00, 0x66, 0x50, 0x66, 0x9d};
            break;
        }
        return out;
    }

    std::vector<uint8_t> instruction(bool keep_ecx, bool keep_stack = false) {
        if (undefined && side() % 48 == 0) return undefined_encoding();
        if (isa486 && side() % 10 == 0) {
            std::vector<uint8_t> out = i486_instruction(keep_ecx, keep_stack);
            if (!out.empty()) return out;
        }
        for (;;) {
            std::vector<uint8_t> out;
            bool os32;
            prefixes(out, os32);
            const unsigned z = os32 ? 4 : 2;
            const unsigned form = pick(28);
            bool memory = pick(3) == 0;  // the r/m operand becomes a memory one
            unsigned dst = 8;  // the GPR it writes (8: none or checked below)
            bool dst_byte = false;
            unsigned dst2 = 8;  // a second GPR it writes (XCHG), of the same size
            switch (form) {
            case 0: case 1: case 2: {  // ALU r/m, r and r, r/m
                const uint8_t op = uint8_t((pick(8) << 3) | pick(4));
                const uint8_t modrm = uint8_t(0xc0 | pick(64));
                out.push_back(op);
                out.push_back(modrm);
                if ((op >> 3) != 7) dst = op & 2 ? (modrm >> 3) & 7 : modrm & 7;
                dst_byte = !(op & 1);
                break;
            }
            case 3: {  // ALU AL/eAX, imm
                const uint8_t op = uint8_t((pick(8) << 3) | (4 + pick(2)));
                out.push_back(op);
                imm(out, op & 1 ? z : 1);
                if ((op >> 3) != 7) dst = 0;
                break;
            }
            case 4: {  // group 1, imm
                const uint8_t op = uint8_t(0x80 + pick(4));
                const uint8_t modrm = uint8_t(0xc0 | pick(64));
                out.push_back(op);
                out.push_back(modrm);
                imm(out, op == 0x81 ? z : 1);
                if (((modrm >> 3) & 7) != 7) dst = modrm & 7;
                dst_byte = op == 0x80 || op == 0x82;
                break;
            }
            case 5: {  // INC, DEC, NOT, NEG, TEST
                const unsigned which = pick(4);
                if (which == 0) {
                    out.push_back(uint8_t(0x40 + pick(16)));
                    dst = out.back() & 7;
                } else if (which == 1) {
                    out.push_back(uint8_t(0xfe + pick(2)));
                    out.push_back(uint8_t(0xc0 | (pick(2) << 3) | pick(8)));
                    dst = out.back() & 7;
                    dst_byte = out[out.size() - 2] == 0xfe;
                } else {
                    const uint8_t op = uint8_t(0xf6 + pick(2));
                    const unsigned reg = pick(4);
                    out.push_back(op);
                    out.push_back(uint8_t(0xc0 | (reg << 3) | pick(8)));
                    if (reg < 2) imm(out, op == 0xf7 ? z : 1);
                    else dst = out[out.size() - 1] & 7;
                    dst_byte = op == 0xf6;
                }
                break;
            }
            case 6: {  // TEST r/m, r and accumulator
                if (pick(2)) {
                    out.push_back(uint8_t(0x84 + pick(2)));
                    out.push_back(uint8_t(0xc0 | pick(64)));
                } else {
                    out.push_back(uint8_t(0xa8 + pick(2)));
                    imm(out, out.back() == 0xa9 ? z : 1);
                }
                break;
            }
            case 7: case 8: {  // MOV
                const unsigned which = pick(3);
                if (which == 0) {
                    const uint8_t op = uint8_t(0x88 + pick(4));
                    const uint8_t modrm = uint8_t(0xc0 | pick(64));
                    out.push_back(op);
                    out.push_back(modrm);
                    dst = op & 2 ? (modrm >> 3) & 7 : modrm & 7;
                    dst_byte = !(op & 1);
                } else if (which == 1) {
                    const uint8_t op = uint8_t(0xb0 + pick(16));
                    out.push_back(op);
                    imm(out, op >= 0xb8 ? z : 1);
                    dst = op & 7;
                    dst_byte = op < 0xb8;
                } else {
                    out.push_back(uint8_t(0xc6 + pick(2)));
                    out.push_back(uint8_t(0xc0 | pick(8)));
                    dst = out.back() & 7;
                    dst_byte = out[out.size() - 2] == 0xc6;
                    imm(out, out[out.size() - 2] == 0xc7 ? z : 1);
                }
                break;
            }
            case 9: {  // MOV r/m, Sreg and MOV Sreg, r/m
                if (pick(2)) {
                    out.push_back(0x8c);
                    out.push_back(uint8_t(0xc0 | (pick(6) << 3) | pick(8)));
                    dst = out.back() & 7;
                } else {
                    static const uint8_t segs[] = {0, 2, 3, 4, 5};
                    out.push_back(0x8e);
                    out.push_back(uint8_t(0xc0 | (segs[pick(5)] << 3) | pick(8)));
                }
                break;
            }
            case 10: {  // LEA
                out.push_back(0x8d);
                const bool as32 = std::count(out.begin(), out.end(), 0x67) != 0;
                const unsigned mod = pick(3), reg = pick(8), rm = pick(8);
                out.push_back(uint8_t((mod << 6) | (reg << 3) | rm));
                dst = reg;
                if (as32) {
                    if (rm == 4) {
                        const uint8_t sib = byte();
                        out.push_back(sib);
                        if (mod == 0 && (sib & 7) == 5) imm(out, 4);
                    }
                    imm(out, mod == 0 ? (rm == 5 ? 4 : 0) : mod == 1 ? 1 : 4);
                } else {
                    imm(out, mod == 0 ? (rm == 6 ? 2 : 0) : mod == 1 ? 1 : 2);
                }
                break;
            }
            case 11: case 12: {  // shifts and rotates
                static const uint8_t ops[] = {0xc0, 0xc1, 0xd0, 0xd1, 0xd2, 0xd3};
                const uint8_t op = ops[pick(6)];
                out.push_back(op);
                out.push_back(uint8_t(0xc0 | pick(64)));
                dst = out.back() & 7;
                dst_byte = !(op & 1);
                if (op <= 0xc1) out.push_back(uint8_t(pick(4) ? pick(18) : pick(256)));
                break;
            }
            case 13: {  // SHLD, SHRD
                static const uint8_t ops[] = {0xa4, 0xa5, 0xac, 0xad};
                const uint8_t op = ops[pick(4)];
                out.push_back(0x0f);
                out.push_back(op);
                out.push_back(uint8_t(0xc0 | pick(64)));
                dst = out.back() & 7;
                if (op == 0xa4 || op == 0xac) out.push_back(uint8_t(pick(4) ? pick(34) : pick(256)));
                break;
            }
            case 14: {  // SETcc
                out.push_back(0x0f);
                out.push_back(uint8_t(0x90 + pick(16)));
                out.push_back(uint8_t(0xc0 | pick(64)));
                dst = out.back() & 7;
                dst_byte = true;
                break;
            }
            case 15: {  // MOVZX, MOVSX
                static const uint8_t ops[] = {0xb6, 0xb7, 0xbe, 0xbf};
                out.push_back(0x0f);
                out.push_back(ops[pick(4)]);
                out.push_back(uint8_t(0xc0 | pick(64)));
                dst = (out.back() >> 3) & 7;
                break;
            }
            case 16: {  // CBW, CWD, SAHF, LAHF
                static const uint8_t ops[] = {0x98, 0x99, 0x9e, 0x9f};
                out.push_back(ops[pick(4)]);
                dst = out.back() == 0x99 ? 2 : out.back() == 0x9e ? 8 : 0;
                break;
            }
            case 17: {  // flags and NOP
                static const uint8_t ops[] = {0xf5, 0xf8, 0xf9, 0xfa, 0xfb, 0xfc, 0xfd, 0x90};
                out.push_back(ops[pick(8)]);
                break;
            }
            case 18: {  // LES, LDS, LSS, LFS, LGS: memory only
                static const uint8_t two_byte[] = {0xb2, 0xb4, 0xb5};
                const unsigned which = pick(5);
                if (which < 2) {
                    out.push_back(uint8_t(0xc4 + which));
                } else {
                    out.push_back(0x0f);
                    out.push_back(two_byte[which - 2]);
                }
                dst = pick(8);
                out.push_back(uint8_t(0xc0 | (dst << 3)));
                memory = true;
                break;
            }
            case 19: {  // XCHG r/m, r, and eAX, r
                if (pick(3)) {
                    out.push_back(uint8_t(0x86 + pick(2)));
                    out.push_back(uint8_t(0xc0 | pick(64)));
                    dst = out.back() & 7;
                    dst2 = (out.back() >> 3) & 7;
                    dst_byte = out[out.size() - 2] == 0x86;
                } else {
                    out.push_back(uint8_t(0x91 + pick(7)));
                    dst = 0;
                    dst2 = out.back() & 7;
                }
                break;
            }
            case 20: {  // MOV with a direct offset, XLAT, SALC: 16-bit addressing, no CS override, no ModRM
                out.erase(std::remove_if(out.begin(), out.end(), [](uint8_t b) { return b == 0x67 || b == 0x2e; }),
                          out.end());
                memory = false;
                const unsigned which = pick(4);
                if (which < 2) {
                    out.push_back(uint8_t(0xa0 + pick(4)));
                    if (!(out.back() & 2)) dst = 0;
                    dst_byte = !(out.back() & 1);
                    imm(out, 2);
                } else {
                    out.push_back(which == 2 ? 0xd7 : 0xd6);
                    dst = 0;
                    dst_byte = true;
                }
                break;
            }
            case 21: {  // MUL, IMUL r/m: AX, DX:AX or EDX:EAX
                const uint8_t op = uint8_t(0xf6 + pick(2));
                out.push_back(op);
                out.push_back(uint8_t(0xc0 | ((4 + pick(2)) << 3) | pick(8)));
                dst = 0;
                dst2 = op == 0xf7 ? 2 : 8;
                break;
            }
            case 22: {  // IMUL r, r/m; IMUL r, r/m, imm16/32 or imm8
                const unsigned which = pick(3);
                if (which == 0) {
                    out.push_back(0x0f);
                    out.push_back(0xaf);
                } else {
                    out.push_back(which == 1 ? 0x69 : 0x6b);
                }
                out.push_back(uint8_t(0xc0 | pick(64)));
                dst = (out.back() >> 3) & 7;
                if (which) imm(out, which == 1 ? z : 1);
                break;
            }
            case 23: {  // AAM (now and then AAM 0, a divide error), AAD
                const unsigned which = pick(16);
                out.push_back(uint8_t(0xd4 + (which & 1)));
                out.push_back(which == 0 && pick(64) == 0 ? uint8_t(0) : pick(4) ? uint8_t(10) : uint8_t(1 + pick(255)));
                dst = 0;
                break;
            }
            case 24: {  // BT, BTS, BTR, BTC r/m, imm8 (mostly below 32) or r; BSF, BSR r, r/m
                out.push_back(0x0f);
                const unsigned which = pick(3);
                if (which == 2) {
                    const unsigned kind = pick(4);
                    out.push_back(uint8_t(0xa3 + 8 * kind));
                    out.push_back(uint8_t(0xc0 | pick(64)));
                    if (kind) dst = out.back() & 7;
                } else if (which == 1) {
                    const unsigned reg = 4 + pick(4);
                    out.push_back(0xba);
                    out.push_back(uint8_t(0xc0 | (reg << 3) | pick(8)));
                    if (reg != 4) dst = out.back() & 7;
                    out.push_back(uint8_t(pick(4) ? pick(32) : pick(256)));
                } else {
                    out.push_back(uint8_t(0xbc + pick(2)));
                    out.push_back(uint8_t(0xc0 | pick(64)));
                    dst = (out.back() >> 3) & 7;
                }
                break;
            }
            case 25: {  // DAA, DAS, AAA, AAS; half of them after ADD, ADC, SUB or SBB AL, r/m8, whose AL and flags
                        // they take from the uop just ahead
                static const uint8_t alu[] = {0x02, 0x12, 0x2a, 0x1a};
                if (pick(2)) {
                    out.push_back(alu[pick(4)]);
                    out.push_back(uint8_t(0xc0 | pick(8)));
                }
                out.push_back(uint8_t(0x27 + (pick(4) << 3)));
                dst = 0;
                dst_byte = out.back() < 0x30;
                break;
            }
            default: {  // MOV r, imm32 keeps values wide
                out.push_back(uint8_t(0xb8 + pick(8)));
                dst = out.back() & 7;
                imm(out, z);
                break;
            }
            }
            if (memory) to_memory(out, dst);
            auto writes_ecx = [&](unsigned r) { return r != 8 && (dst_byte ? (r & 3) == 1 : r == 1); };
            if (keep_ecx && (writes_ecx(dst) || writes_ecx(dst2))) continue;
            if (keep_stack) {
                unsigned i = 0;
                while (i < out.size() && is_prefix(out[i])) ++i;
                if ((!dst_byte && (dst == 4 || dst2 == 4)) || mem_use(out.data()).writes ||
                    (out[i] == 0x8e && ((out[i + 1] >> 3) & 7) == 2) || (out[i] == 0x0f && out[i + 1] == 0xb2))
                    continue;
            }
            return out;
        }
    }

    // The instruction's register r/m operand made a 16-bit-addressed memory
    // one, where this build has the memory form: a random ModRM mod and r/m
    // and its displacement. 67h prefixes go, since a 32-bit offset from
    // random registers would nearly always pass the limit, and so do CS
    // overrides, which would store into the code segment.
    void to_memory(std::vector<uint8_t> &out, unsigned &dst) {
        unsigned i = 0;
        while (i < out.size() && is_prefix(out[i])) ++i;
        if (i + 1 >= out.size()) return;
        const bool two = out[i] == 0x0f;
        unsigned at = i + (two ? 2 : 1);
        if (at >= out.size() || (out[at] >> 6) != 3) return;
        const uint8_t saved = out[at];
        const unsigned mod = pick(3), rm = pick(8);
        out[at] = uint8_t((mod << 6) | (saved & 0x38) | rm);
        if (!mem_use(out.data()).any()) {
            out[at] = saved;
            return;
        }
        for (unsigned k = 0; k < i;) {
            if (out[k] == 0x67 || out[k] == 0x2e) {
                out.erase(out.begin() + k);
                --i;
                --at;
            } else {
                ++k;
            }
        }
        const unsigned disp = mod == 1 ? 1 : mod == 2 || rm == 6 ? 2 : 0;
        for (unsigned n = 0; n < disp; ++n) out.insert(out.begin() + at + 1, byte());
        if (mem_use(out.data()).writes) dst = 8;
    }

    // DIV or IDIV after the setup that keeps its quotient in range: AH or
    // (E)DX cleared for DIV; AL or AX sign-extended (CBW, CWD, CDQ) for IDIV.
    // The divisor is a register, half the time loaded with a nonzero
    // immediate first and now and then the one the setup wrote, or a direct
    // memory operand a MOV stores first (memory is mostly zero). One item, so
    // no branch lands between them. A few have no setup: their quotient
    // overflows more often than not (#DE).
    std::vector<uint8_t> muldiv_pair() {
        std::vector<uint8_t> out;
        const bool wide = pick(3) != 0, os32 = wide && pick(3) == 0, sgn = pick(2), raw = pick(64) == 0;
        const bool memory = !raw && pick(2);
        const unsigned reg = 6 + unsigned(sgn), setup = wide ? 2 : 4;
        const uint16_t at = uint16_t(rng());
        // Rarely the register the setup wrote: (E)DX, or AH for a byte.
        unsigned rm = pick(8);
        while (rm == setup && pick(64)) rm = pick(8);
        if (!memory && !raw && pick(2)) {
            if (os32) out.push_back(0x66);
            out.push_back(uint8_t((wide ? 0xb8 : 0xb0) + rm));
            out.push_back(uint8_t(1 + pick(255)));
            imm(out, wide ? (os32 ? 3 : 1) : 0);
        }
        if (memory) {
            if (os32) out.push_back(0x66);
            out.insert(out.end(), {uint8_t(wide ? 0xc7 : 0xc6), 0x06, uint8_t(at), uint8_t(at >> 8)});
            imm(out, wide ? (os32 ? 4 : 2) : 1);
        }
        if (!raw) {
            if (os32) out.push_back(0x66);
            if (sgn) out.push_back(wide ? 0x99 : 0x98);
            else if (wide) out.insert(out.end(), {0x31, 0xd2});
            else out.insert(out.end(), {0x30, 0xe4});
        }
        if (os32) out.push_back(0x66);
        out.push_back(wide ? 0xf7 : 0xf6);
        if (memory) out.insert(out.end(), {uint8_t(0x06 | (reg << 3)), uint8_t(at), uint8_t(at >> 8)});
        else out.push_back(uint8_t(0xc0 | (reg << 3) | rm));
        return out;
    }

    // PUSH r, r/m, imm or Sreg, or POP r, r/m or Sreg, with 66h when os32.
    // keep_stack (a subroutine's body) pops into neither ESP, EBP, SS nor
    // memory. A memory r/m is 16-bit addressed, without a CS override.
    std::vector<uint8_t> stack_op(bool push, bool os32, bool keep_stack) {
        static const uint8_t harmless[] = {0x26, 0x2e, 0x36, 0x3e, 0x64, 0x65, 0xf2, 0xf3};
        std::vector<uint8_t> out;
        const unsigned form = pick(5);
        if (pick(6) == 0) {
            const uint8_t prefix = harmless[pick(8)];
            if (form != 4 || prefix != 0x2e) out.push_back(prefix);
        }
        if (pick(6) == 0 && form != 4) out.push_back(0x67);
        if (os32) out.push_back(0x66);
        if (form == 4) {
            // FF /6 or 8F /0: a register, or memory unless a body pops.
            const bool memory = pick(2) && (push || !keep_stack);
            unsigned r = pick(8);
            while (!push && keep_stack && (r == 4 || r == 5)) r = pick(8);
            out.push_back(push ? 0xff : 0x8f);
            if (memory) {
                const unsigned mod = pick(3), rm = pick(8);
                out.push_back(uint8_t((mod << 6) | (push ? 0x30 : 0) | rm));
                imm(out, mod == 1 ? 1 : mod == 2 || (mod == 0 && rm == 6) ? 2 : 0);
            } else {
                out.push_back(uint8_t(0xc0 | (push ? 0x30 : 0) | r));
            }
        } else if (push && form == 2) {
            const bool wide = pick(2);
            out.push_back(wide ? 0x68 : 0x6a);
            imm(out, wide ? (os32 ? 4 : 2) : 1);
        } else if (form == 3) {
            static const uint8_t pushes[] = {0x06, 0x0e, 0x16, 0x1e, 0xa0, 0xa8};
            static const uint8_t pops[] = {0x07, 0x1f, 0xa1, 0xa9, 0x17};
            const uint8_t op = push ? pushes[pick(6)] : pops[pick(keep_stack ? 4 : 5)];
            if (op >= 0xa0) out.push_back(0x0f);
            out.push_back(op);
        } else {
            unsigned r = pick(8);
            while (!push && keep_stack && (r == 4 || r == 5)) r = pick(8);
            out.push_back(uint8_t((push ? 0x50 : 0x58) + r));
        }
        return out;
    }

    // CALL a subroutine laid out past a JMP over it: CALL L; JMP over; L:
    // body; RET or RET imm16 (RETF or RETF imm16 after a far CALL); over:. The body leaves ESP, SS and the return
    // address alone, or pushes and pops the same size back; it may call
    // another, two deep, which returns with a plain RET so the outer return
    // address stays where its RET pops.
    // A quarter are far: CALL ptr, or CALL m16:16/32 through a pointer
    // stored just before, returning with RETF or RETF imm16. A quarter are
    // CALL r/m near, through a register a MOV loads or a word or dword one
    // stores just before, until a far transfer has moved CS.
    void call_block(unsigned depth) {
        const bool os32 = pick(4) == 0;
        const unsigned kind = pick(cs_moved ? 9 : 12);  // 0-5 rel, 6-7 ptr, 8 far indirect, 9-10 register, 11 memory
        const bool far = kind >= 6 && kind <= 8;
        cs_moved = cs_moved || far;
        int call = int(items.size());
        if (kind < 6) {
            items.push_back(rel_item(os32, 0xe8));
        } else if (kind < 8) {
            items.push_back(ptr_item(os32, 0x9a));
        } else if (kind == 8) {
            call = store_pointer(os32);
            items.push_back(indirect_item(os32, 0x1e));
        } else {
            // MOV r, target (not SP) and CALL r; or MOV [disp16], target and
            // CALL [disp16].
            const unsigned r = kind < 11 ? (pick(7) + 5) % 8 : 0;
            Item mov;
            if (os32) mov.bytes.push_back(0x66);
            if (kind < 11) {
                mov.bytes.push_back(uint8_t(0xb8 + r));
            } else {
                pointer = uint16_t(rng());
                mov.bytes.insert(mov.bytes.end(), {0xc7, 0x06, uint8_t(pointer), uint8_t(pointer >> 8)});
            }
            mov.rel_at = unsigned(mov.bytes.size());
            mov.rel_size = os32 ? 4 : 2;
            mov.bytes.insert(mov.bytes.end(), mov.rel_size, 0);
            mov.far = Item::NEAR_ABS;
            items.push_back(mov);
            Item via;
            if (os32) via.bytes.push_back(0x66);
            if (kind < 11) via.bytes.insert(via.bytes.end(), {0xff, uint8_t(0xd0 | r)});
            else via.bytes.insert(via.bytes.end(), {0xff, 0x16, uint8_t(pointer), uint8_t(pointer >> 8)});
            items.push_back(via);
        }
        const int jump = int(items.size());
        items.push_back(rel_item(pick(4) == 0, 0xe9));
        if (kind < 6 || kind > 8) items[size_t(call)].target = int(items.size());
        else set_far_target(call, int(items.size()));
        const unsigned length = pick(5);
        for (unsigned n = 0; n < length; ++n) {
            const unsigned kind = pick(8);
            if (kind == 0 && depth < 2) {
                call_block(depth + 1);
            } else if (kind == 1) {
                const bool pair32 = pick(3) == 0;
                items.push_back(Item{stack_op(true, pair32, true), -1, 0, 0});
                if (pick(2)) items.push_back(Item{instruction(false, true), -1, 0, 0});
                items.push_back(Item{stack_op(false, pair32, true), -1, 0, 0});
            } else {
                items.push_back(Item{instruction(false, true), -1, 0, 0});
            }
        }
        Item ret;
        if (os32) ret.bytes.push_back(0x66);
        const uint8_t ret_op = far ? 0xca : 0xc2;
        if (depth == 0 && pick(3) == 0) {
            const uint16_t n = pick(4) ? uint16_t(2 * pick(5)) : uint16_t(rng());
            ret.bytes.insert(ret.bytes.end(), {ret_op, uint8_t(n), uint8_t(n >> 8)});
        } else {
            ret.bytes.push_back(uint8_t(ret_op + 1));
        }
        items.push_back(ret);
        items[size_t(jump)].target = int(items.size());
        fence = int(items.size());
    }

    // PUSH (E)BP; MOV (E)BP, (E)SP; a body that may push; LEAVE, all of one
    // operand size.
    void frame_block() {
        const bool os32 = pick(3) == 0;
        auto add = [&](std::vector<uint8_t> bytes) {
            if (os32) bytes.insert(bytes.begin(), 0x66);
            items.push_back(Item{bytes, -1, 0, 0});
        };
        add({0x55});
        add(pick(2) ? std::vector<uint8_t>{0x89, 0xe5} : std::vector<uint8_t>{0x8b, 0xec});
        const unsigned length = pick(5);
        for (unsigned n = 0; n < length; ++n)
            items.push_back(Item{pick(3) == 0 ? stack_op(true, pick(3) == 0, false) : instruction(false), -1, 0, 0});
        add({0xc9});
    }

    // A string instruction, or now and then two or three back to back, with
    // SI and DI (ESI and EDI under 67h) set first at random below 64 KiB,
    // CX (ECX) to 0-9 under REP, now and then CLD or STD, a source segment
    // override, and REP, REPE or REPNE. A quarter are a REP MOVS or CMPS
    // over two words of nonzero data at SI, whose copy overlaps: DI = SI - 4
    // to SI + 4 and ES = DS, which PUSH DS and POP ES set just before it, so
    // one element can load what the element before it stores, and the
    // string's first uop waits for ES. No backward jump lands before the
    // block's end, where a REP would run again with whatever CX holds.
    // lead: instructions just before the first string, which then has REP.
    void string_block() {
        string_items();
        fence = int(items.size());
    }
    void string_items(const std::vector<std::vector<uint8_t>> &lead = {}) {
        static const uint8_t segs[] = {0x26, 0x2e, 0x36, 0x3e, 0x64, 0x65};
        static const uint8_t ops[] = {0xa4, 0xa5, 0xa6, 0xa7, 0xaa, 0xab, 0xac, 0xad, 0xae, 0xaf};
        if (pick(4) == 0) {
            const uint16_t si = uint16_t(rng()), w0 = uint16_t(rng() | 1), w1 = uint16_t(rng() | 1);
            items.push_back(Item{{0xbe, uint8_t(si), uint8_t(si >> 8)}, -1, 0, 0});            // MOV SI, imm16
            items.push_back(Item{{0xc7, 0x04, uint8_t(w0), uint8_t(w0 >> 8)}, -1, 0, 0});        // MOV [SI], imm16
            items.push_back(Item{{0xc7, 0x44, 0x02, uint8_t(w1), uint8_t(w1 >> 8)}, -1, 0, 0});  // MOV [SI + 2], imm16
            items.push_back(Item{{0x8d, 0x7c, uint8_t(int(pick(9)) - 4)}, -1, 0, 0});          // LEA DI, [SI + d8]
            items.push_back(Item{{0xb9, uint8_t(pick(10)), 0}, -1, 0, 0});                       // MOV CX, imm16
            if (pick(3) == 0) items.push_back(Item{{uint8_t(pick(2) ? 0xfc : 0xfd)}, -1, 0, 0});
            items.push_back(Item{{0x1e}, -1, 0, 0});  // PUSH DS
            items.push_back(Item{{0x07}, -1, 0, 0});  // POP ES
            for (const auto &bytes : lead) items.push_back(Item{bytes, -1, 0, 0});
            std::vector<uint8_t> bytes{uint8_t(pick(2) ? 0xf3 : 0xf2)};
            if (pick(3) == 0) bytes.push_back(0x66);
            bytes.push_back(uint8_t((pick(3) ? 0xa4 : 0xa6) + pick(2)));
            items.push_back(Item{bytes, -1, 0, 0});
            return;
        }
        const bool as32 = pick(4) == 0;
        auto mov = [&](unsigned r, uint32_t value) {
            std::vector<uint8_t> bytes;
            if (as32) bytes.push_back(0x66);
            bytes.push_back(uint8_t(0xb8 + r));
            for (unsigned i = 0; i < (as32 ? 4u : 2u); ++i) bytes.push_back(uint8_t(value >> (8 * i)));
            items.push_back(Item{bytes, -1, 0, 0});
        };
        if (pick(2)) mov(6, uint16_t(rng()));
        if (pick(2)) mov(7, uint16_t(rng()));
        const bool rep = !lead.empty() || pick(3) != 0;
        if (rep) mov(1, pick(10));
        if (pick(3) == 0) items.push_back(Item{{uint8_t(pick(2) ? 0xfc : 0xfd)}, -1, 0, 0});
        const unsigned count = pick(4) ? 1 : 2 + pick(2);
        for (const auto &bytes : lead) items.push_back(Item{bytes, -1, 0, 0});
        for (unsigned n = 0; n < count; ++n) {
            std::vector<uint8_t> bytes;
            if (pick(4) == 0) bytes.push_back(segs[pick(6)]);
            if (rep) bytes.push_back(pick(2) ? 0xf3 : 0xf2);
            if (pick(3) == 0) bytes.push_back(0x66);
            if (as32) bytes.push_back(0x67);
            bytes.push_back(ops[pick(10)]);
            items.push_back(Item{bytes, -1, 0, 0});
        }
    }

    // One to three INs and OUTs, imm8 and DX forms, of a byte, word or
    // dword, on a few ports, so the INs read what the OUTs wrote (and DX =
    // FFFFh, whose word wraps to port 0). Now and then DX, AH or eAX is
    // written just before, so the I/O uop takes its port, its merge or its
    // data from the WB register. Or a REP INS or OUTS (or one without REP)
    // of up to four elements, with ES = DS so OUTS can read what INS stored.
    void io_block() {
        static const uint16_t ports[] = {0x20, 0x21, 0x60, 0x80, 0xed, 0x3f8, 0xfffe, 0xffff};
        auto port = [&]() { return pick(4) ? ports[pick(8)] : uint16_t(rng()); };
        auto mov_dx = [&](uint16_t value) { items.push_back(Item{{0xba, uint8_t(value), uint8_t(value >> 8)}, -1, 0, 0}); };
        if (pick(4) == 0) {
            const bool as32 = pick(4) == 0;
            auto mov = [&](unsigned r, uint32_t value) {
                std::vector<uint8_t> bytes;
                if (as32) bytes.push_back(0x66);
                bytes.push_back(uint8_t(0xb8 + r));
                for (unsigned i = 0; i < (as32 ? 4u : 2u); ++i) bytes.push_back(uint8_t(value >> (8 * i)));
                items.push_back(Item{bytes, -1, 0, 0});
            };
            mov(6, uint16_t(rng()));
            mov(7, uint16_t(rng()));
            const bool rep = pick(4) != 0;
            if (rep) mov(1, pick(5));
            mov_dx(port());
            if (pick(3) == 0) items.push_back(Item{{uint8_t(pick(2) ? 0xfc : 0xfd)}, -1, 0, 0});
            items.push_back(Item{{0x1e}, -1, 0, 0});  // PUSH DS
            items.push_back(Item{{0x07}, -1, 0, 0});  // POP ES
            for (unsigned n = 0, count = 1 + pick(2); n < count; ++n) {
                std::vector<uint8_t> bytes;
                if (pick(4) == 0) bytes.push_back(uint8_t(0x26 + 8 * pick(4)));
                if (rep) bytes.push_back(0xf3);
                if (pick(3) == 0) bytes.push_back(0x66);
                if (as32) bytes.push_back(0x67);
                bytes.push_back(uint8_t(0x6c + pick(4)));
                items.push_back(Item{bytes, -1, 0, 0});
            }
            fence = int(items.size());
            return;
        }
        for (unsigned n = 0, count = 1 + pick(3); n < count; ++n) {
            const bool dx = pick(2), out = pick(2), wide = pick(3) != 0, os32 = wide && pick(2);
            if (dx && pick(2)) mov_dx(port());
            const unsigned before = pick(6);
            if (before == 0) items.push_back(Item{{0xb4, byte()}, -1, 0, 0});  // MOV AH, imm8
            else if (before == 1) items.push_back(Item{{0xb0, byte()}, -1, 0, 0});  // MOV AL, imm8
            else if (before == 2) items.push_back(Item{{0x66, 0x40}, -1, 0, 0});  // INC EAX
            std::vector<uint8_t> bytes;
            if (pick(5) == 0) bytes.push_back(pick(2) ? 0xf3 : 0x2e);
            if (os32) bytes.push_back(0x66);
            bytes.push_back(uint8_t((dx ? 0xec : 0xe4) | (out ? 2 : 0) | (wide ? 1 : 0)));
            if (!dx) bytes.push_back(uint8_t(port()));
            items.push_back(Item{bytes, -1, 0, 0});
        }
    }

    // The interrupt shadow's cases, back to back, so an interrupt raised at
    // one meets the next (Irq raises one at them more often): MOV SS twice,
    // whose second does not arm the shadow again; POP SS twice; MOV SS, then
    // STI; CLI, STI, STI; STI, then POP SS. SS takes its own value back, and
    // AX and the stack are left as they were but AX's value. Or CLI and STI,
    // MOV SS or POP SS just before a REP string, whose shadow ends as the
    // string's first element retires (Bochs counts an iteration as an
    // instruction).
    void shadow_block() {
        if (pick(3) == 0) {
            static const std::vector<std::vector<std::vector<uint8_t>>> leads = {
                {{0xfa}, {0xfb}}, {{0x8c, 0xd0}, {0x8e, 0xd0}}, {{0x16}, {0x17}}};
            string_items(leads[pick(unsigned(leads.size()))]);
            fence = int(items.size());
            return;
        }
        static const std::vector<std::vector<uint8_t>> forms = {
            {0x8c, 0xd0, 0x8e, 0xd0, 0x8e, 0xd0},  // MOV AX, SS; MOV SS, AX; MOV SS, AX
            {0x16, 0x16, 0x17, 0x17},              // PUSH SS; PUSH SS; POP SS; POP SS
            {0x8c, 0xd0, 0x8e, 0xd0, 0xfb},        // MOV AX, SS; MOV SS, AX; STI
            {0xfa, 0xfb, 0xfb},                    // CLI; STI; STI
            {0xfb, 0x16, 0x17},                    // STI; PUSH SS; POP SS
        };
        const std::vector<uint8_t> &form = forms[pick(unsigned(forms.size()))];
        for (size_t at = 0; at < form.size();) {
            const size_t length = form[at] == 0x8c || form[at] == 0x8e ? 2 : 1;
            items.push_back(Item{std::vector<uint8_t>(form.begin() + long(at), form.begin() + long(at + length)), -1, 0, 0});
            at += length;
        }
        items.push_back(Item{instruction(false), -1, 0, 0});
    }

    // ENTER imm16, level (mostly 0-4, now and then any byte); a body that
    // may push; LEAVE, all of one operand size.
    void enter_block() {
        const bool os32 = pick(3) == 0;
        const uint16_t size = pick(3) ? uint16_t(2 * pick(8)) : uint16_t(rng());
        const uint8_t level = uint8_t(pick(4) ? pick(5) : pick(256));
        std::vector<uint8_t> enter;
        if (os32) enter.push_back(0x66);
        enter.insert(enter.end(), {0xc8, uint8_t(size), uint8_t(size >> 8), level});
        items.push_back(Item{enter, -1, 0, 0});
        const unsigned length = pick(4);
        for (unsigned n = 0; n < length; ++n)
            items.push_back(Item{pick(3) == 0 ? stack_op(true, pick(3) == 0, false) : instruction(false), -1, 0, 0});
        items.push_back(Item{os32 ? std::vector<uint8_t>{0x66, 0xc9} : std::vector<uint8_t>{0xc9}, -1, 0, 0});
    }

    // The microcode routines' instructions: PUSHA and POPA, alone or around
    // a body that leaves the stack alone; PUSHF and POPF only as such a pair
    // (a POPF of random data could set TF, and single-step traps are not
    // built); or an interrupt block.
    void ucode_block() {
        const unsigned kind = pick(5);
        const bool os32 = pick(3) == 0;
        auto add = [&](std::vector<uint8_t> bytes) {
            if (os32) bytes.insert(bytes.begin(), 0x66);
            items.push_back(Item{bytes, -1, 0, 0});
        };
        auto body = [&]() {
            const unsigned length = pick(4);
            for (unsigned n = 0; n < length; ++n) items.push_back(Item{instruction(false, true), -1, 0, 0});
        };
        if (kind == 0) {
            add({uint8_t(pick(2) ? 0x60 : 0x61)});
        } else if (kind == 1) {
            add({0x60});
            body();
            add({0x61});
            fence = int(items.size());
        } else if (kind == 2) {
            add({0x9c});
            body();
            add({0x9d});
            fence = int(items.size());  // a POPF without its PUSHF could set TF
        } else {
            interrupt_block();
        }
    }

    // SS above the vector table, ES = 0, the vector's entry stored as the
    // handler's CS:IP, then INT n (vectors 20h-FFh), INT3 or INTO; a JMP
    // over the handler, whose body leaves the stack alone and IRETs. INTO
    // with OF clear goes to the JMP. A stack over the vector's entry would
    // take the 386EX's and Bochs's different orders of the entry's read and
    // the pushes (divergence interrupt-vector-before-push).
    void interrupt_block() {
        cs_moved = true;
        const unsigned form = pick(4);
        const uint8_t vector = form == 0 ? 3 : form == 1 ? 4 : uint8_t(0x20 + pick(0xe0));
        const uint16_t ss = uint16_t(0x100 + pick(0xef00));
        items.push_back(Item{{0x68, uint8_t(ss), uint8_t(ss >> 8)}, -1, 0, 0});  // PUSH imm16
        items.push_back(Item{{0x17}, -1, 0, 0});                                // POP SS
        items.push_back(Item{{0x6a, 0x00}, -1, 0, 0});  // PUSH 0
        items.push_back(Item{{0x07}, -1, 0, 0});        // POP ES
        const int at = int(items.size());
        for (unsigned part = 0; part < 2; ++part) {
            const uint16_t where = uint16_t(vector * 4 + 2 * part);
            Item mov;
            mov.bytes = {0x26, 0xc7, 0x06, uint8_t(where), uint8_t(where >> 8), 0, 0};
            mov.rel_at = 5;
            mov.rel_size = 2;
            mov.far = part ? Item::FAR_SEL : Item::FAR_OFF;
            items.push_back(mov);
        }
        if (form == 0) items.push_back(Item{{0xcc}, -1, 0, 0});
        else if (form == 1) items.push_back(Item{{0xce}, -1, 0, 0});
        else items.push_back(Item{{0xcd, vector}, -1, 0, 0});
        const int jump = int(items.size());
        items.push_back(rel_item(false, 0xe9));
        set_far_target(at, int(items.size()));
        const unsigned length = pick(4);
        for (unsigned n = 0; n < length; ++n) items.push_back(Item{instruction(false, true), -1, 0, 0});
        items.push_back(Item{{0xcf}, -1, 0, 0});
        items[size_t(jump)].target = int(items.size());
        fence = int(items.size());
    }

    // A far JMP over 0-3 instructions: JMP ptr, or JMP m16:16/32 through a
    // pointer stored just before. Code after it runs with the new CS.
    void far_jump() {
        cs_moved = true;
        const bool os32 = pick(4) == 0;
        const bool indirect = pick(3) == 0;
        const int at = indirect ? store_pointer(os32) : int(items.size());
        if (indirect) items.push_back(indirect_item(os32, 0x2e));
        else items.push_back(ptr_item(os32, 0xea));
        const unsigned skip = pick(4);
        for (unsigned n = 0; n < skip; ++n) items.push_back(Item{instruction(false), -1, 0, 0});
        set_far_target(at, int(items.size()));
    }

    // JMP or CALL ptr16:16/32, its pointer filled in at layout.
    Item ptr_item(bool os32, uint8_t op) {
        Item item;
        if (os32) item.bytes.push_back(0x66);
        item.bytes.push_back(op);
        item.rel_at = unsigned(item.bytes.size());
        item.rel_size = os32 ? 4 : 2;
        item.bytes.insert(item.bytes.end(), item.rel_size + 2, 0);
        item.far = Item::FAR_PTR;
        return item;
    }
    // JMP or CALL m16:16/32 (modrm 2Eh or 1Eh: [disp16], DS) at the pointer
    // store_pointer chose.
    Item indirect_item(bool os32, uint8_t modrm) {
        Item item;
        if (os32) item.bytes.push_back(0x66);
        item.bytes.insert(item.bytes.end(), {0xff, modrm, uint8_t(pointer), uint8_t(pointer >> 8)});
        return item;
    }
    // MOV [disp16], offset; MOV [disp16 + size], selector: the pointer an
    // indirect far transfer reads, at a random DS offset. Returns the first
    // MOV's item, whose target set_far_target sets for both.
    int store_pointer(bool os32) {
        pointer = uint16_t(rng());
        const int at = int(items.size());
        Item off;
        if (os32) off.bytes.push_back(0x66);
        off.bytes.insert(off.bytes.end(), {0xc7, 0x06, uint8_t(pointer), uint8_t(pointer >> 8)});
        off.rel_at = unsigned(off.bytes.size());
        off.rel_size = os32 ? 4 : 2;
        off.bytes.insert(off.bytes.end(), off.rel_size, 0);
        off.far = Item::FAR_OFF;
        items.push_back(off);
        const uint16_t at_sel = uint16_t(pointer + (os32 ? 4 : 2));
        Item sel;
        sel.bytes = {0xc7, 0x06, uint8_t(at_sel), uint8_t(at_sel >> 8), 0, 0};
        sel.rel_at = 4;
        sel.rel_size = 2;
        sel.far = Item::FAR_SEL;
        items.push_back(sel);
        return at;
    }
    uint16_t pointer = 0;
    // The far transfer at items[at] (or the pointer stored there and the
    // transfer after it) goes to items[target].
    void set_far_target(int at, int target) {
        for (int n = at; n < int(items.size()) && items[size_t(n)].far != Item::NEAR; ++n)
            items[size_t(n)].target = target;
    }
    // A CS:IP for a linear address: the selector 2000h below its paragraph,
    // so the offset stays near 8000h and the code after it well inside CS.
    // ---- Protected mode (pm_block) ------------------------------------------
    // Each program has its protected-mode tables at gdt_lin, out of its
    // code's way: below it at 9F000h, or above it at 3000h. A GDT of 28
    // descriptors; LGDT's pointer at +E0h; a scratch area for far pointers
    // and selectors at +E8h, which the block reaches through FS loaded with
    // the flat data segment (selector 10h) and a 32-bit offset; LIDT's
    // pointers to the IDT (+110h) and back to the real-mode vector table
    // (+118h); an IDT of 48 gates (+120h); the handlers that interrupts and
    // INT n return from, NOP and IRET in 32-bit code (+2A0h) and in 16-bit
    // code (+2A4h); the handler of INT 2Fh, which a CPL-3 run ends with
    // (+2A8h, pm_ring3); the call gate's stub (+2B8h, pm_cgate); an LDT of 8
    // descriptors (+2C0h); a TSS (+300h),
    // with its I/O permission bitmap at +68h; the handler task H's TSS
    // (+400h) and code (+4C0h, pm_task); the ring-0 stack's top (+600h)
    // and the ring-3 stack's (+700h).
    // Descriptors (selector index * 8):
    //   1 data RW 64K at a random base     9 data, not present
    //   2 flat data RW, 4 GiB              10 data RW, DPL 1-3
    //   3 flat data RW, D/B set            11 data RW, random base, limit, G, D/B
    //   4 data read-only, random limit     12 a system descriptor, random type
    //   5 data RW expand-down              13 data RW 64K at 0 (a stack)
    //   6 code RX 16-bit at the program's CS base, 64K
    //   7 code execute-only, the same      14 code RX 16-bit, the same, 4 GiB
    //   8 code conforming, DPL mostly 0    15 eight random bytes
    //   16 code RX 32-bit, flat (the 32-bit handler's)
    //   17 the LDT, mostly present         18 a TSS, mostly an available 386 one
    //   19 code RX 16-bit at the handlers' 64K (the 16-bit handler's)
    //   20 a call gate to the stub (pm_cgate)  21 eight random bytes, or
    //   mostly (side) H's TSS; 15 then mostly a task gate to it (pm_task)
    //   22 code RX 16-bit at the program's CS base, a small limit (pm_limit)
    //   23 code RX 32-bit, the same
    //   24 code RX 16-bit at DPL 3 at the program's CS base (pm_ring3)
    //   25 flat data RW at DPL 3, D/B set (the ring-3 stack)
    //   26 data RW at DPL 3, 64K at a random base
    //   27 data RW at DPL 3, 64K at the tables' 64K (a 16-bit ring-3 stack)
    // Accessed bits at random, so loads write them now and then. The LDT
    // (selector index * 8 + 4): 0 random, 1 data RW 64K at a random base,
    // 2 flat data RW, 3 code RX 16-bit at the program's CS base, 4 data
    // read-only, 5 not present, 6 data RW DPL 3, 7 random.
    // Paging (pg_tables): a page directory at PG_PD whose first four PDEs
    // map 0-16 MiB through four tables after it, identity pages that a run
    // may find not present, supervisor or read-only now and then (all but
    // the program's code, these tables and the protected-mode tables), the
    // rest of the 4 GiB not present. A store into them ends the run
    // (Code's code_store), since both TLBs keep what they hold.
    bool paged = false, pg_on = false;
    void pg_tables() {
        if (paged) return;
        paged = true;
        auto keep = [&](uint32_t page) {
            const uint32_t a = page << 12;
            return a + 0x1000 > (program_base & ~0xfffu) && a < program_base + 0x4000
                || a + 0x1000 > gdt_lin && a < gdt_lin + 0x800 || a >= PG_PD && a < PG_END || page == 0
                || page == 0x10f;
        };
        auto put = [&](uint32_t at, uint32_t v) {
            for (unsigned i = 0; i < 4; ++i) image.emplace_back(at + i, uint8_t(v >> (8 * i)));
        };
        for (uint32_t k = 0; k < 4; ++k)
            put(PG_PD + 4 * k, (PG_PD + 0x1000 * (k + 1)) | 0x07 | (pick(2) ? 0x20 : 0));
        for (uint32_t page = 0; page < 0x1000; ++page) {
            uint32_t pte = page << 12 | 0x07 | (pick(2) ? 0x20 : 0) | (pick(4) == 0 ? 0x40 : 0);
            if (!keep(page) && pick(8) == 0) pte &= ~uint32_t(1u << pick(3));  // not present, read-only or supervisor
            // The arena (PG_ARENA, which descriptor 1 reaches a third of the
            // time): 16 pages over 8 frames, so two linear pages often
            // alias, each present three times in four, its R/W and U/S at
            // random.
            if (page >= (PG_ARENA >> 12) && page < (PG_ARENA >> 12) + 16)
                pte = ((PG_ARENA >> 12) + pick(8)) << 12 | (pick(4) ? 1 : 0) | pick(4) << 1 | pick(4) << 5;
            put(PG_PD + 0x1000 + 4 * page, pte);
        }
    }
    static constexpr uint32_t PM_LGDT = 0xe0, PM_SCRATCH = 0xe8, PM_LIDT = 0x110, PM_LIDT_REAL = 0x118, PM_IDT = 0x120,
                              PM_H32 = 0x2a0, PM_H16 = 0x2a4, PM_HRET = 0x2a8, PM_CGATE = 0x2b8, PM_LDT = 0x2c0,
                              PM_TSS = 0x300, PM_TASK = 0x400, PM_TASKH = 0x4c0,
                              PM_ESP0 = 0x600, PM_ESP3 = 0x700;
    static constexpr unsigned GDT_SIZE = 28, IDT_GATES = 48;
    uint32_t gdt_lin = 0;
    uint16_t gdt_limit = 0;
    struct Desc { uint32_t base, limit; bool g, db; uint8_t ar; };  // ar: P DPL S type
    std::array<Desc, GDT_SIZE> gdt{};
    std::array<uint64_t, GDT_SIZE> raw{};  // the descriptors as stored
    std::array<uint64_t, IDT_GATES> idt{};  // the gates as stored
    // The call gate (descriptor 20, A0h): a 286 or 386 gate, DPL 3 mostly,
    // to the stub at +2B8h in 16-bit code at the handlers' 64K (98h) or in
    // flat 32-bit code (80h), with 0-4 parameters (now and then up to 31):
    // INC AX, then RETF past them at the gate's size. Now and then one that
    // fails a check: not present, its CS null or data, or the stub's offset
    // past the 16-bit CS's limit. A far CALL through it from CPL 3 reaches
    // CPL 0 on the TSS's stack with the parameters copied; from CPL 0 it
    // stays there, and its RETF takes the parameters off the caller's stack.
    uint64_t pm_cgate(std::vector<uint8_t> &stub) {
        const bool g386 = pick(3) != 0, c32 = pick(2) != 0;
        const unsigned count = pick(8) ? pick(5) : pick(32);
        const uint16_t sel = c32 ? 0x80 : 0x98;
        const uint32_t off = gdt_lin + PM_CGATE - (c32 ? 0 : gdt_lin & 0xffff0000u);
        const uint8_t dpl = pick(4) ? 3 : 0;
        stub = {0x40};
        if (g386 != c32) stub.push_back(0x66);
        const uint16_t n = uint16_t(count * (g386 ? 4 : 2));
        stub.insert(stub.end(), {0xca, uint8_t(n), uint8_t(n >> 8)});
        uint64_t g = gate_bytes(sel, off, uint8_t(0x80 | dpl << 5 | (g386 ? 0x0c : 0x04))) | uint64_t(count) << 32;
        if (pick(10) == 0) {
            switch (pick(4)) {
            case 0: g &= ~(uint64_t(0x80) << 40); break;                                   // not present
            case 1: g &= ~(uint64_t(0xffff) << 16); break;                                 // a null CS
            case 2: g = (g & ~(uint64_t(0xffff) << 16)) | uint64_t(0x10) << 16; break;     // a data segment
            default: if (g386) g = (g & ~(uint64_t(0xffff) << 16) & ~(uint64_t(0xffff) << 48)) | uint64_t(0x98) << 16
                                 | uint64_t(1 + pick(0xffff)) << 48;                     // past 98h's limit
            }
        }
        return g;
    }
    // A far jump's selector to a TSS, task gate or call gate, which pm_far_jump
    // does not take: a call gate's is not built, and a task switch's new task
    // runs elsewhere (pm_task makes them).
    bool gate(uint16_t sel) const {
        const unsigned index = sel >> 3;
        if (sel & 4) return index == 0 || index == 7;  // the LDT's random descriptors
        if (index >= GDT_SIZE || index * 8 + 7 > gdt_limit) return false;
        const uint8_t ar = uint8_t(raw[index] >> 40);
        const unsigned type = ar & 15;
        return !(ar & 0x10) && (type == 1 || type == 9 || type == 5 || type == 4 || type == 12);
    }
    static uint64_t desc_bytes(const Desc &d) {
        const uint64_t lo = (d.limit & 0xffff) | (uint64_t(d.base & 0xffff) << 16);
        const uint64_t hi = ((d.base >> 16) & 0xff) | (uint64_t(d.ar) << 8) | (uint64_t((d.limit >> 16) & 0xf) << 16)
                          | (uint64_t(d.db) << 22) | (uint64_t(d.g) << 23) | (uint64_t(d.base >> 24) << 24);
        return lo | hi << 32;
    }
    // A gate: an interrupt or trap gate's 8 bytes.
    static uint64_t gate_bytes(uint16_t sel, uint32_t off, uint8_t ar) {
        return (off & 0xffff) | uint64_t(sel) << 16 | uint64_t(ar) << 40 | uint64_t(off >> 16) << 48;
    }
    // Each vector's gate: mostly an interrupt or trap gate, 386 to the
    // 32-bit handler or 286 to the 16-bit one; now and then one that fails a
    // check (not present; a data descriptor or call gate, not a gate; a
    // null, LDT, data, missing or not-present CS; an offset past CS's
    // limit) or a task gate (to H, pm_task, or the program's own TSS). The
    // interrupts the testbench injects (2, 8-15) take good ones but in a
    // fifth of programs, where one fails. In the task-switch programs, from
    // side, a sixteenth of the gates are task gates to H, DPL 3 a third of
    // the time.
    uint64_t pm_gate(unsigned vector, bool good) {
        const bool trap = pick(4) == 0, g386 = pick(4) != 0;
        // DPL 3 a third of the time, so INT n reaches it from CPL 3.
        const uint8_t type = uint8_t((g386 ? 0x0e : 0x06) | trap | (pick(3) == 0 ? 0x60 : 0));
        if (vector == 0x2f) {  // the ring-3 exit (pm_ring3): DPL 3, to PM_HRET
            const uint16_t hret = uint16_t(gdt_lin + PM_HRET - (gdt_lin & 0xffff0000u));
            return pick(8) ? gate_bytes(0x98, hret, uint8_t(0xe0 | (g386 ? 0x0e : 0x06))) : gate_bytes(0x98, hret, 0x86);
        }
        const uint32_t h32 = gdt_lin + PM_H32, h16 = gdt_lin + PM_H16 - (gdt_lin & 0xffff0000u);
        const uint64_t ok = g386 ? gate_bytes(0x80, h32, uint8_t(0x80 | type)) : gate_bytes(0x98, h16, uint8_t(0x80 | type));
        if (good || pick(3)) return ok;
        (void)vector;
        switch (pick(10)) {
        case 0: return ok & ~(uint64_t(0x80) << 40);                             // not present
        case 1: return (ok & ~(uint64_t(0x1f) << 40)) | uint64_t(pick(2) ? 0x12 : 0x0c) << 40;  // a data descriptor, a call gate
        case 2: return gate_bytes(uint16_t(pick(4)), h32, uint8_t(0x80 | type)); // a null selector
        case 3: return gate_bytes(uint16_t(0x0c | pick(8) << 3), h32, uint8_t(0x80 | type));  // an LDT one
        case 4: return gate_bytes(0x10, h32, uint8_t(0x80 | type));              // a data segment
        case 5: return gate_bytes(uint16_t(0xc0 + 8 * pick(8)), h32, uint8_t(0x80 | type));  // past the GDT
        case 6: return gate_bytes(0x48, h32, uint8_t(0x80 | type));              // not present data
        case 7: return gate_bytes(0x98, 0x10000 + pick(0x10000), uint8_t(0x8e)); // past the 16-bit CS's limit
        case 8: return gate_bytes(tasks && side() % 4 ? 0xa8 : 0x90, 0, 0x85);   // a task gate to H, or to 90h
        default: return ok;
        }
    }
    void gdt_table() {
        image.clear();
        paged = false;
        pg_on = false;
        gdt_lin = program_base < 0x80000 ? 0x9f000 : 0x3000;
        const uint32_t cs_base = program_base - program_eip;
        auto acc = [&]() { return uint8_t(pick(2)); };
        auto rnd_base = [&]() { return uint32_t(pick(0x10000)) << 4; };
        gdt[0] = Desc{0, 0, false, false, 0};
        gdt[1] = Desc{pick(3) ? rnd_base() : PG_ARENA + uint32_t(pick(0x8000)), 0xffff, false, false, uint8_t(0x92 | acc())};
        gdt[2] = Desc{0, 0xfffff, true, false, uint8_t(0x92 | acc())};
        gdt[3] = Desc{0, 0xfffff, true, true, uint8_t(0x92 | acc())};
        gdt[4] = Desc{rnd_base(), pick(2) ? 0xffffu : pick(0x10000), pick(4) == 0, false, uint8_t(0x90 | acc())};
        gdt[5] = Desc{rnd_base(), 0x0fff + pick(0xe000), false, pick(3) == 0, uint8_t(0x96 | acc())};
        gdt[6] = Desc{cs_base, 0xffff, false, false, uint8_t(0x9a | acc())};
        gdt[7] = Desc{cs_base, 0xffff, false, false, uint8_t(0x98 | acc())};
        gdt[8] = Desc{cs_base, 0xffff, false, false, uint8_t(0x9e | acc() | (pick(4) == 0 ? (1 + pick(3)) << 5 : 0))};
        gdt[9] = Desc{rnd_base(), 0xffff, false, false, uint8_t(0x12 | acc())};
        gdt[10] = Desc{rnd_base(), 0xffff, false, false, uint8_t(0x92 | acc() | (1 + pick(3)) << 5)};
        gdt[11] = Desc{pick(2) ? rnd_base() : uint32_t(rng()) & 0xfffff0, pick(0x100000), pick(2) == 0, pick(2) == 0,
                       uint8_t(0x92 | acc())};
        gdt[12] = Desc{rnd_base(), 0xffff, false, false, uint8_t(0x80 | pick(16) | pick(4) << 5)};
        gdt[13] = Desc{0, 0xffff, false, false, uint8_t(0x92 | acc())};
        gdt[14] = Desc{cs_base, 0xfffff, true, false, uint8_t(0x9a | acc())};
        gdt[16] = Desc{0, 0xfffff, true, true, uint8_t(0x9a | acc())};
        gdt[17] = Desc{gdt_lin + PM_LDT, pick(8) ? 0x3fu : pick(0x40), false, false, uint8_t(pick(8) ? 0x82 : 0x02)};
        gdt[18] = Desc{gdt_lin + PM_TSS, pick(4) ? 0xe8u : pick(2) ? 0x67u : 0x68u + pick(0x80), false, false,
                       uint8_t(pick(8) ? 0x89 : pick(3) == 0 ? 0x81 : pick(2) ? 0x09 : 0x8b)};
        gdt[19] = Desc{gdt_lin & 0xffff0000u, 0xffff, false, false, uint8_t(0x9a | acc())};
        gdt[22] = Desc{cs_base, pick(0x10000), false, false, uint8_t(0x9a | acc())};
        gdt[23] = Desc{cs_base, pick(0x10000), false, true, uint8_t(0x9a | acc())};
        gdt[24] = Desc{cs_base, 0xffff, false, false, uint8_t(0xfa | acc())};
        gdt[25] = Desc{0, 0xfffff, true, true, uint8_t(0xf2 | acc())};
        gdt[26] = Desc{rnd_base(), 0xffff, false, false, uint8_t(0xf2 | acc())};
        gdt[27] = Desc{gdt_lin & 0xffff0000u, 0xffff, false, false, uint8_t(0xf2 | acc())};
        limit_set = {false, false};
        gdt_limit = pick(6) == 0 ? uint16_t(8 * (1 + pick(GDT_SIZE)) - 1) : uint16_t(8 * GDT_SIZE - 1);
        std::vector<uint8_t> stub;
        for (unsigned n = 0; n < GDT_SIZE; ++n) {
            uint64_t d = n == 15 || n == 21 ? rng() : desc_bytes(gdt[n]);
            if (n == 20) d = pm_cgate(stub);
            // In the task-switch programs, H's TSS (21, A8h) and a task gate
            // to it (15, 78h), mostly, from side, the random bytes' draw kept
            // (pm_task).
            if (tasks && n == 21 && side() % 8) d = desc_bytes(Desc{gdt_lin + PM_TASK, 0x67, false, false, 0x89});
            if (tasks && n == 15 && side() % 8) d = gate_bytes(0xa8, 0, uint8_t(side() % 3 ? 0x85 : 0xe5));
            raw[n] = d;
            for (unsigned i = 0; i < 8; ++i) image.emplace_back(gdt_lin + 8 * n + i, uint8_t(d >> (8 * i)));
        }
        for (unsigned i = 0; i < 6; ++i)
            image.emplace_back(gdt_lin + PM_LGDT + i, uint8_t((uint64_t(gdt_lin) << 16 | gdt_limit) >> (8 * i)));
        // The IDT and LIDT's pointers, to it and back to the real-mode table.
        const uint16_t idt_limit = pick(8) == 0 ? uint16_t(8 * pick(IDT_GATES) + pick(8)) : uint16_t(8 * IDT_GATES - 1);
        const bool bad_irq = pick(5) == 0;
        for (unsigned v = 0; v < IDT_GATES; ++v) {
            const bool injected = v == 2 || (v >= 8 && v <= 15);
            idt[v] = pm_gate(v, injected && !(bad_irq && pick(4) == 0));
            if (tasks && v != 0x2f && side() % 16 == 0) idt[v] = gate_bytes(0xa8, 0, uint8_t(side() % 3 ? 0x85 : 0xe5));
            for (unsigned i = 0; i < 8; ++i) image.emplace_back(gdt_lin + PM_IDT + 8 * v + i, uint8_t(idt[v] >> (8 * i)));
        }
        for (unsigned i = 0; i < 6; ++i) {
            image.emplace_back(gdt_lin + PM_LIDT + i, uint8_t((uint64_t(gdt_lin + PM_IDT) << 16 | idt_limit) >> (8 * i)));
            image.emplace_back(gdt_lin + PM_LIDT_REAL + i, uint8_t(uint64_t(0x3ff) >> (8 * i)));
        }
        pm_idt_limit = idt_limit;
        // NOP; IRETD in 32-bit code, NOP; IRET in 16-bit code.
        for (auto [at, value] : {std::pair{PM_H32, 0x90}, {PM_H32 + 1, 0xcf}, {PM_H16, 0x90}, {PM_H16 + 1, 0xcf}})
            image.emplace_back(gdt_lin + at, uint8_t(value));
        // INT 2Fh's handler, the ring-3 exit, 16-bit code under 98h: MOV AX,
        // 10h; MOV FS, AX; JMP FAR FS:[scratch + 28h], the continuation the
        // block stored before it left CPL 0.
        {
            std::vector<uint8_t> hret{0xb8, 0x10, 0x00, 0x8e, 0xe0, 0x64, 0x67, 0xff, 0x2d};
            put32(hret, gdt_lin + PM_SCRATCH + 0x28);
            for (size_t i = 0; i < hret.size(); ++i) image.emplace_back(gdt_lin + PM_HRET + uint32_t(i), hret[i]);
            for (size_t i = 0; i < stub.size(); ++i) image.emplace_back(gdt_lin + PM_CGATE + uint32_t(i), stub[i]);
        }
        // The LDT.
        const Desc ldt[8] = {
            Desc{rnd_base(), pick(0x10000), false, false, uint8_t(0x80 | pick(32) | pick(4) << 5)},
            Desc{rnd_base(), 0xffff, false, false, uint8_t(0x92 | acc())},
            Desc{0, 0xfffff, true, false, uint8_t(0x92 | acc())},
            Desc{cs_base, 0xffff, false, false, uint8_t(0x9a | acc())},
            Desc{rnd_base(), 0xffff, false, false, uint8_t(0x90 | acc())},
            Desc{rnd_base(), 0xffff, false, false, uint8_t(0x12 | acc())},
            Desc{rnd_base(), 0xffff, false, false, uint8_t(0xf2 | acc())},
            Desc{}};
        for (unsigned n = 0; n < 8; ++n) {
            const uint64_t d = n == 7 ? rng() : desc_bytes(ldt[n]);
            for (unsigned i = 0; i < 8; ++i) image.emplace_back(gdt_lin + PM_LDT + 8 * n + i, uint8_t(d >> (8 * i)));
        }
        // The TSS: the ring-0 stack for its type (a 386 TSS's ESP0 and SS0 at
        // 4 and 8, a 286 TSS's SP0 and SS0 at 2 and 4), mostly flat 18h at
        // +600h, now and then a 16-bit one or a selector that fails a check;
        // the I/O permission bitmap's base at 66h, mostly 68h, and its bits,
        // mostly clear.
        std::vector<uint8_t> tss(0xe8, 0);
        const bool t386 = (gdt[18].ar & 8) != 0;
        const uint16_t ss0 = pick(6) ? (gdt_lin < 0x10000 && pick(3) == 0 ? 0x68 : 0x18)
                                     : uint16_t(std::array<uint16_t, 8>{0, 0x10, 0x48, 0x4b, 0x50, 0xcb, 0x20, 0x08}[pick(8)]);
        const uint32_t esp0 = ss0 == 0x68 ? (gdt_lin + PM_ESP0) & 0xffff : gdt_lin + PM_ESP0;
        auto put = [&](unsigned at, uint32_t v, unsigned n) { for (unsigned i = 0; i < n; ++i) tss[at + i] = uint8_t(v >> (8 * i)); };
        if (t386) { put(4, esp0, 4); put(8, ss0, 2); }
        else { put(2, esp0, 2); put(4, ss0, 2); }
        put(0x66, pick(6) ? 0x68 : pick(0x100), 2);
        for (unsigned i = 0x68; i < 0xe8; ++i) tss[i] = pick(6) == 0 ? uint8_t(1u << pick(8)) : 0;
        // A 386 TSS's CR3, which a task switch back to it loads under paging
        // (none saves it): the tables'.
        if (t386) put(0x1c, PG_PD, 4);
        for (unsigned i = 0; i < tss.size(); ++i) image.emplace_back(gdt_lin + PM_TSS + i, tss[i]);
        if (!tasks) return;
        // The handler task H (pm_task), from side: a 386 TSS at +400h whose
        // task runs NOP; IRET; JMP back in 16-bit code under 98h (+4C0h), so
        // a task gate's switch to it returns (its IRET is a return from a
        // nested task) and the next starts at its NOP again. Flat SS 18h,
        // the rest 10h, IF clear, CR3 the tables', its ring-0 stack in the
        // TSS; its GPRs and flags at random.
        std::vector<uint8_t> h(0x68, 0);
        auto hput = [&](unsigned at, uint32_t v, unsigned n) { for (unsigned i = 0; i < n; ++i) h[at + i] = uint8_t(v >> (8 * i)); };
        hput(4, gdt_lin + 0x5e0, 4); hput(8, 0x18, 2); hput(0x1c, PG_PD, 4);
        hput(0x20, gdt_lin + PM_TASKH - (gdt_lin & 0xffff0000u), 4);
        hput(0x24, 0x0002 | (uint32_t(side()) & 0x08d5), 4);
        for (unsigned k = 0; k < 8; ++k) hput(0x28 + 4 * k, k == 4 ? gdt_lin + 0x5a0 : uint32_t(side()), 4);
        for (unsigned k = 0; k < 6; ++k) hput(0x48 + 4 * k, k == 1 ? 0x98 : k == 2 ? 0x18 : 0x10, 2);
        hput(0x60, side() % 4 ? 0 : 0x88, 2); hput(0x66, 0x68, 2);
        for (unsigned i = 0; i < h.size(); ++i) image.emplace_back(gdt_lin + PM_TASK + i, h[i]);
        for (auto [at, value] : {std::pair{0u, 0x90}, {1u, 0xcf}, {2u, 0xeb}, {3u, 0xfc}})
            image.emplace_back(gdt_lin + PM_TASKH + at, uint8_t(value));
    }
public:
    uint16_t pm_idt_limit = 0;
    // The protected-mode IDT's base and a gate's bytes, for the testbench's
    // check that an injected interrupt's gate and handler are intact.
    uint32_t pm_idt_base() const { return gdt_lin + PM_IDT; }
    uint64_t pm_gate_bytes(unsigned v) const { return v < IDT_GATES ? idt[v] : 0; }
    uint32_t pm_handler(bool g386) const { return gdt_lin + (g386 ? PM_H32 : PM_H16); }
private:
    // A selector: mostly one of the GDT's, now and then past its limit, or
    // one of the LDT's (TI=1); RPL mostly 0.
    uint16_t selector() {
        const unsigned index = pick(12) == 0 ? GDT_SIZE + pick(16) : pick(GDT_SIZE);
        if (pick(5) == 0) return uint16_t(pick(10) << 3 | 4 | (pick(5) == 0 ? pick(4) : 0));
        return uint16_t(index << 3 | (pick(5) == 0 ? pick(4) : 0));
    }
    // A sane one for a segment register, which the block's exit loads.
    uint16_t sane(bool ss) { return ss ? (pick(2) ? 0x68 : 0x10) : uint16_t(pick(3) == 0 ? 0x08 : pick(2) ? 0x10 : 0x68); }
    void emit(std::initializer_list<uint8_t> bytes) { items.push_back(Item{std::vector<uint8_t>(bytes), -1, 0, 0}); }
    void emit(const std::vector<uint8_t> &bytes) { items.push_back(Item{bytes, -1, 0, 0}); }
    static void put32(std::vector<uint8_t> &out, uint32_t v) {
        for (int i = 0; i < 4; ++i) out.push_back(uint8_t(v >> (8 * i)));
    }
    // MOV AX, selector; MOV Sreg, AX (0 ES, 2 SS, 3 DS, 4 FS, 5 GS).
    void load_seg(unsigned sreg, uint16_t sel) {
        emit({0xb8, uint8_t(sel), uint8_t(sel >> 8)});
        emit({0x8e, uint8_t(0xc0 | sreg << 3)});
    }
    // FS as the flat data segment, for the scratch area.
    void flat_fs() { load_seg(4, 0x10); }
    // Paging on: accesses into the arena (PG_ARENA) through the flat FS (and
    // ES), often across a page's end: loads, stores and read-modify-writes
    // of each size, REP STOS and MOVS, and CR3 written again (a flush).
    void pg_burst() {
        flat_fs();
        for (unsigned n = 2 + pick(6); n > 0; --n) {
            if (isa486 && side() % 3 == 0) pg_486();
            const uint32_t a = pick(3) ? PG_ARENA + pick(0x10000) : PG_ARENA + 0x1000 * pick(16) + 0xffc + pick(4);
            const uint8_t reg = uint8_t(std::array<unsigned, 4>{0, 1, 2, 3}[pick(4)]);
            std::vector<uint8_t> op;
            bool str = false;
            switch (pick(7)) {
            case 0: case 1:  // MOV r, FS:[a] or MOV FS:[a], r, 16 or 32 bits, or a byte
                if (pick(2)) op.push_back(0x66);
                op.insert(op.end(), {0x64, 0x67, uint8_t((pick(2) ? 0x8a : 0x88) | (pick(3) ? 1 : 0)), uint8_t(reg << 3 | 5)});
                put32(op, a);
                break;
            case 2: {  // INC (FF /0) or NOT (F7 /2) FS:[a]
                if (pick(2)) op.push_back(0x66);
                const bool inc = pick(2);
                op.insert(op.end(), {0x64, 0x67, uint8_t(inc ? 0xff : 0xf7), uint8_t(inc ? 0x05 : 0x15)});
                put32(op, a);
                break;
            }
            case 3: case 4: {  // REP STOS or MOVS of a few elements, ES and the source FS's
                load_seg(0, 0x10);
                std::vector<uint8_t> setup{0x66, 0xbf};
                put32(setup, a);
                setup.insert(setup.end(), {0x66, 0xbe});
                put32(setup, PG_ARENA + pick(0x10000));
                setup.insert(setup.end(), {0x66, 0xb9});
                put32(setup, 1 + pick(12));
                setup.push_back(pick(2) ? 0xfc : 0xfd);  // CLD or STD
                emit(setup);
                if (pick(2)) op = {0xf3, 0x67, uint8_t(pick(2) ? 0xaa : 0xab)};
                else op = {0x64, 0xf3, 0x67, uint8_t(pick(2) ? 0xa4 : 0xa5)};
                if (pick(3) == 0) op.insert(op.begin(), 0x66);
                str = true;
                break;
            }
            case 5: {  // CR3 again
                std::vector<uint8_t> cr3{0x66, 0xb8};
                put32(cr3, PG_PD);
                emit(cr3);
                op = {0x0f, 0x22, 0xd8};
                break;
            }
            default:  // PUSH FS:[a], POP FS:[a]
                if (pick(2)) {
                    op = {0x64, 0x67, 0xff, 0x35};
                } else {
                    emit({0x6a, 0x00});  // PUSH 0: a slot to pop
                    op = {0x64, 0x67, 0x8f, 0x05};
                }
                put32(op, a);
                break;
            }
            emit(op);
            if (str) emit({0xfc});  // CLD
        }
    }
    // A 486's paging forms in a burst (isa486, from side): the INVLPG of an
    // arena page, after a third of the time; else a remap first, a store to
    // that page's PTE (a frame of the arena's eight, present three times in
    // four, R/W, U/S, A and D at random) with the INVLPG next, in one item,
    // which remap_invlpg_follows lets the run go on past. The burst's next
    // accesses may reach the page.
    void pg_486() {
        const uint32_t page = s486(PG_ARENA_PAGES);
        std::vector<uint8_t> op;
        if (s486(3)) {
            op = {0x66, 0x64, 0x67, 0xc7, 0x05};  // MOV dword FS:[PTE], imm32
            put32(op, PG_ARENA_PTE + 4 * page);
            put32(op, ((PG_ARENA >> 12) + s486(8)) << 12 | (s486(4) ? 1 : 0) | s486(4) << 1 | s486(4) << 5);
        }
        op.insert(op.end(), REMAP_INVLPG, REMAP_INVLPG + sizeof REMAP_INVLPG);
        put32(op, PG_ARENA + 0x1000 * page + s486(0x1000));
        emit(op);
    }
    // The scratch area's dword at k, through FS: 64h 67h, ModRM mod 00
    // r/m 101 and a 32-bit displacement.
    void scratch_modrm(std::vector<uint8_t> &out, uint8_t op, unsigned reg, unsigned k) {
        out.insert(out.end(), {0x64, 0x67, op, uint8_t(reg << 3 | 5)});
        put32(out, gdt_lin + PM_SCRATCH + 4 * k);
    }
    // A far jump to code descriptor sel at the next item, direct (EA) or
    // through a pointer the block stores first (JMP m16:16).
    void pm_far_jump(uint16_t sel) {
        if (pick(3) == 0) {
            flat_fs();
            Item store;  // MOV dword FS:[scratch], offset | selector << 16
            store.bytes.push_back(0x66);
            scratch_modrm(store.bytes, 0xc7, 0, 0);
            store.rel_at = unsigned(store.bytes.size());
            store.rel_size = 2;
            store.bytes.insert(store.bytes.end(), {0, 0, uint8_t(sel), uint8_t(sel >> 8)});
            store.far = Item::PM_OFF;
            const int at = int(items.size());
            items.push_back(store);
            Item jump;
            scratch_modrm(jump.bytes, 0xff, 5, 0);
            items.push_back(jump);
            items[size_t(at)].target = int(items.size());
        } else {
            Item jump;
            jump.bytes = {0xea, 0, 0, uint8_t(sel), uint8_t(sel >> 8)};
            jump.rel_at = 1;
            jump.rel_size = 2;
            jump.far = Item::PM_OFF;
            jump.target = int(items.size()) + 1;
            items.push_back(jump);
        }
    }
    // A segment register load in protected mode: MOV Sreg, r16; MOV Sreg,
    // m16 or POP Sreg (the selector stored or pushed first); or LES, LDS,
    // LSS, LFS or LGS from a far pointer in the scratch area.
    void pm_seg_load() {
        static const unsigned regs[] = {0, 2, 3, 4, 5};
        const unsigned sreg = regs[pick(5)];
        const uint16_t sel = pick(4) == 0 ? selector() : sane(sreg == 2);
        switch (pick(4)) {
        case 0: load_seg(sreg, sel); break;
        case 1: {  // MOV word FS:[scratch + 4], sel; MOV Sreg, FS:[scratch + 4]
            flat_fs();
            std::vector<uint8_t> store;
            scratch_modrm(store, 0xc7, 0, 1);
            store.insert(store.end(), {uint8_t(sel), uint8_t(sel >> 8)});
            emit(store);
            std::vector<uint8_t> load;
            scratch_modrm(load, 0x8e, sreg, 1);
            emit(load);
            break;
        }
        case 2: {  // PUSH sel; POP Sreg
            emit({0x68, uint8_t(sel), uint8_t(sel >> 8)});
            if (sreg == 4 || sreg == 5) emit({0x0f, uint8_t(sreg == 4 ? 0xa1 : 0xa9)});
            else emit({uint8_t(0x07 | sreg << 3)});
            break;
        }
        default: {  // a far pointer (16- or 32-bit), then LES/LDS/LSS/LFS/LGS r, FS:[scratch + 8]
            flat_fs();
            const bool os32 = pick(2) == 0;
            std::vector<uint8_t> off;
            off.push_back(0x66);
            scratch_modrm(off, 0xc7, 0, 2);
            put32(off, uint32_t(rng()));
            emit(off);
            // The selector's word follows the offset: at +4 (32-bit) or +2.
            std::vector<uint8_t> seg{0x64, 0x67, 0xc7, 0x05};
            put32(seg, gdt_lin + PM_SCRATCH + 8 + (os32 ? 4 : 2));
            seg.insert(seg.end(), {uint8_t(sel), uint8_t(sel >> 8)});
            emit(seg);
            std::vector<uint8_t> lp;
            if (os32) lp.push_back(0x66);
            unsigned reg = pick(7);  // not ESP
            if (reg >= 4) ++reg;
            if (sreg == 0 || sreg == 3) {
                scratch_modrm(lp, sreg == 0 ? 0xc4 : 0xc5, reg, 2);
            } else {
                lp.insert(lp.end(), {0x64, 0x67, 0x0f, uint8_t(sreg == 2 ? 0xb2 : sreg == 4 ? 0xb4 : 0xb5),
                                     uint8_t(reg << 3 | 5)});
                put32(lp, gdt_lin + PM_SCRATCH + 8);
            }
            emit(lp);
            break;
        }
        }
    }
    // A data access through a segment register, a word or dword at a 16- or
    // 32-bit offset, often near its descriptor's limit.
    void pm_access() {
        static const uint8_t prefix[] = {0x26, 0x36, 0x3e, 0x64, 0x65};
        std::vector<uint8_t> out;
        out.push_back(prefix[pick(5)]);
        const bool os32 = pick(3) == 0, as32 = pick(2) == 0;
        if (os32) out.push_back(0x66);
        if (as32) out.push_back(0x67);
        out.push_back(pick(2) ? 0x8b : 0x89);  // MOV r, m or MOV m, r
        unsigned reg = pick(7);  // not ESP
        if (reg >= 4) ++reg;
        uint32_t off = pick(3) == 0 ? uint32_t(rng()) & (as32 ? 0xfffff : 0xffff)
                     : pick(2) ? 0xffff - pick(8) : 0x0fff + pick(16) - 8;
        if (as32 && pick(3) == 0) off = 0x10000 + pick(0x10000);
        out.push_back(uint8_t(reg << 3 | (as32 ? 5 : 6)));
        if (as32) put32(out, off);
        else out.insert(out.end(), {uint8_t(off), uint8_t(off >> 8)});
        emit(out);
    }
    // A random instruction that loads no segment register: in protected
    // mode a random selector would mostly name the LDT, which is not built.
    std::vector<uint8_t> pm_instruction() {
        for (;;) {
            std::vector<uint8_t> out = instruction(false);
            unsigned i = 0;
            while (i < out.size() && is_prefix(out[i])) ++i;
            const uint8_t op = i < out.size() ? out[i] : 0, op2 = i + 1 < out.size() ? out[i + 1] : 0;
            if (op == 0x8e || op == 0x07 || op == 0x17 || op == 0x1f || op == 0xc4 || op == 0xc5) continue;
            if (op == 0x0f && (op2 == 0xa1 || op2 == 0xa9 || op2 == 0xb2 || op2 == 0xb4 || op2 == 0xb5)) continue;
            return out;
        }
    }
    // A far CALL in protected mode to a callee past a JMP over it, through
    // code descriptor 30h at the program's CS base: CALL ptr16:16 or
    // ptr16:32, or CALL m16:16/32 through a pointer stored in the scratch
    // area; the callee returns with RETF or RETF imm16 of the same operand
    // size. CS must hold a GDT selector for the return: the block far-jumps
    // first if it has not.
    void pm_call() {
        if (!pm_cs) {
            pm_far_jump(0x30);
            pm_cs = true;
        }
        const bool os32 = pick(3) == 0;
        if (pick(4) == 0) {  // through the call gate (A0h), whose offset counts for nothing
            if (pick(2)) {
                std::vector<uint8_t> call;
                if (os32) call.push_back(0x66);
                call.insert(call.end(), {0x9a, uint8_t(rng()), uint8_t(rng())});
                if (os32) call.insert(call.end(), {uint8_t(rng()), uint8_t(rng())});
                call.insert(call.end(), {0xa0, 0x00});
                emit(call);
            } else {  // CALL FAR FS:[scratch + 8], the selector in the pointer's last word
                flat_fs();
                std::vector<uint8_t> sel;
                scratch_modrm(sel, 0xc7, 0, os32 ? 3 : 2);
                sel.insert(sel.end(), {0xa0, 0});
                emit(sel);
                std::vector<uint8_t> call;
                if (os32) call.push_back(0x66);
                scratch_modrm(call, 0xff, 3, 2);
                emit(call);
            }
            return;
        }
        if (pick(3) == 0) {
            flat_fs();
            Item store;  // MOV dword FS:[scratch], offset | 30h << 16, or the offset dword and the selector word
            store.bytes.push_back(0x66);
            scratch_modrm(store.bytes, 0xc7, 0, 0);
            store.rel_at = unsigned(store.bytes.size());
            store.rel_size = os32 ? 4 : 2;
            if (os32) store.bytes.insert(store.bytes.end(), {0, 0, 0, 0});
            else store.bytes.insert(store.bytes.end(), {0, 0, 0x30, 0});
            store.far = Item::PM_OFF;
            const int at = int(items.size());
            items.push_back(store);
            if (os32) {
                std::vector<uint8_t> sel;
                scratch_modrm(sel, 0xc7, 0, 1);
                sel.insert(sel.end(), {0x30, 0});
                emit(sel);
            }
            Item call;
            if (os32) call.bytes.push_back(0x66);
            scratch_modrm(call.bytes, 0xff, 3, 0);
            items.push_back(call);
            callee(os32, at);
        } else {
            Item call;
            if (os32) call.bytes.push_back(0x66);
            call.bytes.push_back(0x9a);
            call.rel_at = unsigned(call.bytes.size());
            call.rel_size = os32 ? 4 : 2;
            call.bytes.insert(call.bytes.end(), call.rel_size, 0);
            call.bytes.insert(call.bytes.end(), {0x30, 0});
            call.far = Item::PM_OFF;
            const int at = int(items.size());
            items.push_back(call);
            callee(os32, at);
        }
    }
    // A far call's callee past a JMP over it, which returns with RETF or
    // RETF imm16; at is the item that holds its offset.
    void callee(bool os32, int at) {
        const int jump = int(items.size());
        items.push_back(rel_item(false, 0xe9));
        items[size_t(at)].target = int(items.size());
        for (unsigned n = pick(3); n > 0; --n) items.push_back(Item{pm_instruction(), -1, 0, 0});
        std::vector<uint8_t> ret;
        if (os32) ret.push_back(0x66);
        if (pick(3) == 0) {
            const uint16_t n = pick(4) ? uint16_t(2 * pick(5)) : uint16_t(rng());
            ret.insert(ret.end(), {0xca, uint8_t(n), uint8_t(n >> 8)});
        } else {
            ret.push_back(0xcb);
        }
        emit(ret);
        items[size_t(jump)].target = int(items.size());
        fence = int(items.size());
    }
    // The system-segment instructions: LLDT and LTR (mostly of the GDT's
    // LDT and TSS), SLDT and STR, LAR, LSL, VERR and VERW of a selector,
    // ARPL, each with a register or, through FS, the scratch area.
    void pm_system() {
        const unsigned r = 3;  // BX holds the selector
        auto sel_in_bx = [&](uint16_t sel) { emit({0xbb, uint8_t(sel), uint8_t(sel >> 8)}); };
        auto group6 = [&](unsigned op, bool memory) {
            if (memory) {
                flat_fs();
                // MOV FS:[scratch + 20], BX
                std::vector<uint8_t> mov{0x64, 0x67, 0x89, uint8_t(r << 3 | 5)};
                put32(mov, gdt_lin + PM_SCRATCH + 20);
                emit(mov);
                std::vector<uint8_t> out{0x64, 0x67, 0x0f, 0x00, uint8_t(op << 3 | 5)};
                put32(out, gdt_lin + PM_SCRATCH + 20);
                emit(out);
            } else {
                emit({0x0f, 0x00, uint8_t(0xc0 | op << 3 | r)});
            }
        };
        switch (pick(7)) {
        case 0:  // LLDT
            sel_in_bx(pick(4) ? 0x88 : pick(4) == 0 ? uint16_t(pick(4)) : selector());
            group6(2, pick(4) == 0);
            break;
        case 1:  // LTR
            sel_in_bx(pick(3) ? 0x90 : selector());
            group6(3, pick(4) == 0);
            tr_loaded = true;
            break;
        case 2: {  // SLDT or STR, to a register (16 or 32 bits) or the scratch area
            const unsigned op = pick(2);
            if (pick(3) == 0) {
                flat_fs();
                std::vector<uint8_t> out{0x64, 0x67, 0x0f, 0x00, uint8_t(op << 3 | 5)};
                put32(out, gdt_lin + PM_SCRATCH + 24);
                emit(out);
            } else {
                unsigned reg = pick(7);
                if (reg >= 4) ++reg;
                std::vector<uint8_t> out;
                if (pick(2)) out.push_back(0x66);
                out.insert(out.end(), {0x0f, 0x00, uint8_t(0xc0 | op << 3 | reg)});
                emit(out);
            }
            break;
        }
        case 3: case 4: {  // LAR or LSL r, BX or r, FS:[scratch]
            sel_in_bx(pick(4) == 0 ? uint16_t(rng()) : selector());
            unsigned reg = pick(7);
            if (reg >= 4) ++reg;
            std::vector<uint8_t> out;
            if (pick(2)) out.push_back(0x66);
            const uint8_t op = uint8_t(0x02 + pick(2));
            if (pick(4) == 0) {
                flat_fs();
                std::vector<uint8_t> mov{0x64, 0x67, 0x89, uint8_t(r << 3 | 5)};
                put32(mov, gdt_lin + PM_SCRATCH + 20);
                emit(mov);
                out.insert(out.end(), {0x64, 0x67, 0x0f, op, uint8_t(reg << 3 | 5)});
                put32(out, gdt_lin + PM_SCRATCH + 20);
            } else {
                out.insert(out.end(), {0x0f, op, uint8_t(0xc0 | reg << 3 | r)});
            }
            emit(out);
            break;
        }
        case 5:  // VERR or VERW
            sel_in_bx(pick(4) == 0 ? uint16_t(rng()) : selector());
            group6(4 + pick(2), pick(4) == 0);
            break;
        default: {  // ARPL r/m16, r16: a register, or a word in the scratch area (flat FS, writable)
            unsigned src = pick(7), dst = pick(7);
            if (src >= 4) ++src;
            if (dst >= 4) ++dst;
            if (pick(3) == 0) {
                flat_fs();
                std::vector<uint8_t> store;
                scratch_modrm(store, 0xc7, 0, 6);
                store.insert(store.end(), {uint8_t(rng()), uint8_t(rng())});
                emit(store);
                std::vector<uint8_t> out{0x64, 0x67, 0x63, uint8_t(src << 3 | 5)};
                put32(out, gdt_lin + PM_SCRATCH + 24);
                emit(out);
            } else {
                emit({0x63, uint8_t(0xc0 | src << 3 | dst)});
            }
            break;
        }
        }
    }
    // INT n (any vector of the IDT's, or past it), INT3, or INTO; the
    // handlers IRET back, to CS: the block far-jumps first, mostly, if it
    // has not, so CS holds a GDT selector to return to.
    void pm_int() {
        if (!pm_cs && pick(8)) {
            pm_far_jump(0x30);
            pm_cs = true;
        }
        switch (pick(6)) {
        case 0: emit({0xcc}); break;
        case 1: emit({0xce}); break;
        default: emit({0xcd, uint8_t(pick(8) ? 0x20 + pick(16) : pick(8) ? pick(IDT_GATES) : pick(256))});
        }
    }
    // Code that runs and branches near a small CS limit: a far jump to
    // descriptor 22 (B0h, 16-bit) or 23 (B8h, 32-bit), at the program's CS
    // base, whose limit the program's first such jump sets up to 1K past
    // its target, mostly a few bytes (limit_set, the GDT's bytes in the
    // image rewritten); then
    // instructions, near jumps and conditional jumps, LOOP, JCXZ, JMP
    // through a register, and CALL rel or through a register to a
    // subroutine that returns with RET or RET imm16, each forward over a
    // few instructions, any of which may lie past the limit (#GP(0) at the
    // fetch, or at the branch, call or return); then a
    // far jump back to 30h, which 16-bit code under B0h may leave out, so
    // the block goes on under B0h's limit, and leaves protected mode under
    // it too. A later jump to the same descriptor keeps its limit, so its
    // own offset is mostly past it. The 32-bit code takes its own
    // encodings: no instruction of the 16-bit generator's.
    std::array<bool, 2> limit_set{};
    uint32_t next_eip() const {
        uint32_t eip = program_eip;
        for (const Item &item : items) eip += uint32_t(item.bytes.size());
        return eip;
    }
    // An instruction for 32-bit code: NOP, INC or DEC r32, MOV r32, imm32,
    // ADD, CMP or XOR r32, imm8, XOR r32, r32 (not ESP).
    std::vector<uint8_t> instruction32() {
        unsigned r = pick(7);
        if (r >= 4) ++r;
        switch (pick(5)) {
        case 0: return {0x90};
        case 1: return {uint8_t((pick(2) ? 0x40 : 0x48) | r)};
        case 2: {
            std::vector<uint8_t> out{uint8_t(0xb8 | r)};
            put32(out, uint32_t(rng()));
            return out;
        }
        case 3: return {0x83, uint8_t(0xc0 | (pick(3) == 0 ? 7 : pick(2) ? 0 : 6) << 3 | r), byte()};
        default: return {0x31, uint8_t(0xc0 | r << 3 | r)};
        }
    }
    // A near jump in code of width b32: Jcc, JMP (rel8, or rel16/32 by
    // operand size, 66h at random), LOOP or JCXZ (rel8).
    Item near_jump(bool b32) {
        Item item;
        const bool o16 = pick(4) == 0;  // the other operand size
        if (o16) item.bytes.push_back(0x66);
        const bool wide = (b32 != o16);
        switch (pick(5)) {
        case 0: item.bytes.push_back(uint8_t(0xe0 + pick(4))); item.rel_size = 1; break;  // LOOPNE, LOOPE, LOOP, JCXZ
        case 1: item.bytes.push_back(uint8_t(0x70 + pick(16))); item.rel_size = 1; break;
        case 2: item.bytes.push_back(0xeb); item.rel_size = 1; break;
        case 3: item.bytes.insert(item.bytes.end(), {0x0f, uint8_t(0x80 + pick(16))}); item.rel_size = wide ? 4 : 2; break;
        default: item.bytes.push_back(0xe9); item.rel_size = wide ? 4 : 2; break;
        }
        item.rel_at = unsigned(item.bytes.size());
        item.bytes.insert(item.bytes.end(), item.rel_size, 0);
        return item;
    }
    void pm_limit() {
        const bool b32 = pick(3) == 0;
        const unsigned index = b32 ? 23 : 22;
        const uint16_t sel = uint16_t(index << 3);
        pm_far_jump(sel);
        pm_cs = true;
        if (!limit_set[b32]) {
            limit_set[b32] = true;
            gdt[index].limit = next_eip() + (pick(4) == 0 ? pick(16) : pick(3) ? pick(96) : pick(1024));
            raw[index] = desc_bytes(gdt[index]);
            for (unsigned i = 0; i < 8; ++i) image[8 * index + i].second = uint8_t(raw[index] >> (8 * i));
        }
        auto simple = [&]() { return b32 ? instruction32() : pm_instruction(); };
        for (unsigned n = 1 + pick(5); n > 0; --n) {
            switch (pick(5)) {
            case 0: case 1: {  // a near jump over 0-2 instructions; LOOP and JCXZ with (E)CX 1-3 first
                Item jump = near_jump(b32);
                const uint8_t op = jump.bytes[jump.bytes[0] == 0x66 ? 1 : 0];
                if (op >= 0xe0 && op <= 0xe3) {
                    std::vector<uint8_t> mov{0xb9, uint8_t(1 + pick(3)), 0};
                    if (b32) mov.insert(mov.end(), {0, 0});
                    emit(mov);
                }
                const int at = int(items.size());
                items.push_back(jump);
                for (unsigned k = pick(3); k > 0; --k) items.push_back(Item{simple(), -1, 0, 0});
                items[size_t(at)].target = int(items.size());
                break;
            }
            case 2: case 3: {  // CALL rel or MOV r, sub; CALL r; a JMP over the subroutine. MOV r, next; JMP r.
                const unsigned r = 3 + pick(2) * 3;  // EBX or ESI
                const bool by_reg = pick(2), call = pick(4) != 3;
                const int at = int(items.size());
                if (!by_reg) {
                    items.push_back(b32 ? Item{{0xe8, 0, 0, 0, 0}, -1, 1, 4} : rel_item(false, 0xe8));
                } else {
                    Item mov{{uint8_t(0xb8 + r), 0, 0}, -1, 1, 2};
                    if (b32) {
                        mov.bytes.insert(mov.bytes.end(), {0, 0});
                        mov.rel_size = 4;
                    }
                    mov.far = Item::NEAR_ABS;
                    items.push_back(mov);
                    emit({0xff, uint8_t((call ? 0xd0 : 0xe0) | r)});
                }
                if (!call && by_reg) {
                    for (unsigned k = pick(3); k > 0; --k) items.push_back(Item{simple(), -1, 0, 0});
                    items[size_t(at)].target = int(items.size());
                    break;
                }
                const int over = int(items.size());
                items.push_back(b32 ? Item{{0xe9, 0, 0, 0, 0}, -1, 1, 4} : rel_item(false, 0xe9));
                items[size_t(at)].target = int(items.size());
                for (unsigned k = pick(3); k > 0; --k) items.push_back(Item{simple(), -1, 0, 0});
                if (pick(3) == 0) emit({0xc2, uint8_t(2 * pick(3)), 0});
                else emit({0xc3});
                items[size_t(over)].target = int(items.size());
                break;
            }
            default: items.push_back(Item{simple(), -1, 0, 0}); break;
            }
        }
        if (b32) {
            // JMP 30h:next, ptr16:32.
            Item jump{{0xea, 0, 0, 0, 0, 0x30, 0x00}, int(items.size()) + 1, 1, 4};
            jump.far = Item::PM_OFF;
            items.push_back(jump);
        } else if (pick(2)) {
            pm_far_jump(0x30);
        }
        fence = int(items.size());
    }
    // Protected mode, entered from real mode and left again: CLI (half the
    // time), DS at the GDT's paragraph, LGDT and (mostly) LIDT of the IDT;
    // PE set by MOV CR0 or LMSW; now and then a far jump to a code
    // descriptor; segment loads, from the GDT and (after LLDT) the LDT, data
    // accesses, CR and table reads and writes, stack operations, INT n,
    // far CALLs, the system-segment instructions and random instructions;
    // then the real-mode vector table back in IDTR, sane segments (64K or
    // 4 GiB, SS a 16-bit stack), PE clear by MOV CR0, and mostly a
    // real-mode far jump, whose CS load takes the 386's values. A fault on
    // the way is delivered through the IDT, and the run stops there.
    bool pm_cs = false;  // CS holds a GDT selector in this block
    bool tr_loaded = false;  // the program has loaded TR (LTR)
    // A push of a word or, with 66h, a dword.
    void push_imm(uint32_t v, bool d32) {
        std::vector<uint8_t> out;
        if (d32) out.push_back(0x66);
        out.push_back(0x68);
        if (d32) put32(out, v);
        else out.insert(out.end(), {uint8_t(v), uint8_t(v >> 8)});
        emit(out);
    }
    // CPL 3 and back: LTR of the GDT's TSS, if the program has not loaded
    // TR; IOPL 0-3 by POPF (mostly 0); the continuation's far pointer (30h)
    // in the scratch area for INT 2Fh's handler; a frame of SS (mostly 25h
    // or 27h at RPL 3, the ring-3 stacks; now and then one that fails a
    // check), ESP, FLAGS, CS (C3h, 16-bit code at DPL 3 at the program's
    // CS base; now and then C0h, RPL 0) and the ring-3 code's offset; IRET
    // or IRETD, which nulls the data segments below DPL 3. At CPL 3: CLI,
    // STI, POPF and PUSHF, IN and OUT (the TSS's I/O permission bitmap
    // under IOPL), INT n, INT3 and INTO (each through a gate whose DPL may
    // be below CPL), loads of DPL-3 and other data segments, data accesses,
    // the instructions only CPL 0 runs, a far CALL to DPL-3 code and RETF,
    // IRET to CPL 3, LAR's kin and random instructions; then INT 2Fh, whose
    // handler far-jumps back to CPL 0 at the continuation, on the TSS's
    // stack. Each delivery from CPL 3, an injected interrupt's included,
    // switches to the TSS's stack, and its handler's IRET returns to CPL 3.
    void pm_ring3() {
        if (!tr_loaded) {
            emit({0xbb, 0x90, 0x00});  // MOV BX, 90h
            emit({0x0f, 0x00, 0xdb});  // LTR BX
            tr_loaded = true;
        }
        const unsigned iopl = pick(3) ? 0 : pick(4);
        emit({0x9c});                                      // PUSHF
        emit({0x58});                                      // POP AX
        emit({0x80, 0xe4, 0xcf});                          // AND AH, CFh
        if (iopl) emit({0x80, 0xcc, uint8_t(iopl << 4)});  // OR AH, IOPL
        emit({0x50});                                      // PUSH AX
        emit({0x9d});                                      // POPF
        flat_fs();
        Item store;  // MOV dword FS:[scratch + 28h], continuation | 30h << 16
        store.bytes.push_back(0x66);
        scratch_modrm(store.bytes, 0xc7, 0, 10);
        store.rel_at = unsigned(store.bytes.size());
        store.rel_size = 2;
        store.bytes.insert(store.bytes.end(), {0, 0, 0x30, 0x00});
        store.far = Item::PM_OFF;
        const int cont = int(items.size());
        items.push_back(store);
        // IRET to CPL 3 mostly; RETF (RETF imm16 now and then) a quarter of
        // the time, which has no FLAGS slot and steps past imm16's slots
        // before SS's and ESP's.
        const bool d32 = pick(2), ss16 = pick(3) == 0, retf = pick(4) == 0;
        const uint16_t pop = retf && pick(3) == 0 ? uint16_t((1 + pick(3)) * (d32 ? 4 : 2)) : 0;
        uint16_t ss3 = ss16 ? 0xdb : 0xcb;
        if (pick(12) == 0) ss3 = std::array<uint16_t, 5>{0xc8, 0x6b, 0x4b, 0xd8, 0x13}[pick(5)];
        push_imm(ss3, d32);
        push_imm(ss16 ? (gdt_lin + PM_ESP3) & 0xffff : gdt_lin + PM_ESP3, d32);
        if (!retf) emit(d32 ? std::vector<uint8_t>{0x66, 0x9c} : std::vector<uint8_t>{0x9c});
        for (unsigned k = 0; k < pop / (d32 ? 4u : 2u); ++k) push_imm(uint32_t(rng()), d32);
        push_imm(pick(16) ? 0xc3 : 0xc0, d32);
        Item off;
        if (d32) off.bytes.push_back(0x66);
        off.bytes.push_back(0x68);
        off.rel_at = unsigned(off.bytes.size());
        off.rel_size = d32 ? 4 : 2;
        off.bytes.insert(off.bytes.end(), off.rel_size, 0);
        off.far = Item::PM_OFF;
        const int at = int(items.size());
        items.push_back(off);
        std::vector<uint8_t> ret;
        if (d32) ret.push_back(0x66);
        if (!retf) ret.push_back(0xcf);
        else if (pop) ret.insert(ret.end(), {0xca, uint8_t(pop), 0});
        else ret.push_back(0xcb);
        emit(ret);
        items[size_t(at)].target = int(items.size());
        // DS and ES at DPL 3 mostly, so the body's accesses run.
        if (pick(3)) load_seg(3, 0xd3);
        if (pick(3)) load_seg(0, pick(2) ? 0xcb : 0xd3);
        for (unsigned n = 1 + pick(8); n > 0; --n) {
            if (isa486 && side() % 3 == 0) ac_ring3();
            switch (pick(16)) {
            case 0: {  // CLI, STI, PUSHF and POPF of a random image
                switch (pick(4)) {
                case 0: emit({0xfa}); break;
                case 1: emit({0xfb}); break;
                default: emit({0x68, uint8_t(rng() & 0xd5), uint8_t(rng() & 0x7e)}); emit({0x9d}); emit({0x9c}); break;
                }
                break;
            }
            case 1: {  // IN or OUT, by imm8 or DX
                const uint8_t op = uint8_t(0xe4 + pick(4));
                if (pick(2)) {
                    emit({op, uint8_t(pick(2) ? 0x60 + pick(16) : rng())});
                } else {
                    const uint16_t port = uint16_t(pick(4) ? pick(0x400) : rng());
                    emit({0xba, uint8_t(port), uint8_t(port >> 8)});
                    emit({uint8_t(op | 8)});
                }
                break;
            }
            case 2: pm_int(); break;
            case 3: {  // a data segment load: DPL 3, DPL 0, or any
                static const unsigned regs[] = {0, 3, 4, 5};
                const uint16_t sel = pick(3) ? std::array<uint16_t, 4>{0xd3, 0xcb, 0xdb, 0xd0}[pick(4)]
                                   : pick(2) ? 0x10 : uint16_t(selector() | 3);
                load_seg(regs[pick(4)], sel);
                break;
            }
            case 4: pm_access(); break;
            case 5: {  // what only CPL 0 runs, now and then
                if (pick(3)) { emit(pm_instruction()); break; }
                switch (pick(6)) {
                case 0: emit({0xf4}); break;                      // HLT
                case 1: emit({0x0f, 0x06}); break;                // CLTS
                case 2: emit({0x0f, 0x20, 0xc0}); break;          // MOV EAX, CR0
                case 3: emit({0x0f, 0x01, 0xf0}); break;          // LMSW AX
                case 4: emit({0x0f, uint8_t(pick(2) ? 0x21 : 0x23), uint8_t(0xc0 | pick(8) << 3)}); break;  // MOV DRn
                default: emit({0x0f, 0x00, 0xd3}); break;         // LLDT BX
                }
                break;
            }
            case 6: {  // CALL C3h:callee, which returns with RETF
                Item call;
                call.bytes = {0x9a, 0, 0, 0xc3, 0x00};
                call.rel_at = 1;
                call.rel_size = 2;
                call.far = Item::PM_OFF;
                const int c = int(items.size());
                items.push_back(call);
                callee(false, c);
                break;
            }
            case 7: {  // IRET to CPL 3: PUSHF; PUSH C3h; PUSH next; IRET
                emit({0x9c});
                emit({0x68, 0xc3, 0x00});
                Item next{{0x68, 0, 0}, -1, 1, 2};
                next.far = Item::PM_OFF;
                const int n_at = int(items.size());
                items.push_back(next);
                emit({0xcf});
                items[size_t(n_at)].target = int(items.size());
                break;
            }
            case 8: pm_system(); break;
            case 9: {  // CALL A3h:any through the call gate, to CPL 0 and back by its RETF
                std::vector<uint8_t> call;
                const bool os32 = pick(3) == 0;
                if (os32) call.push_back(0x66);
                call.insert(call.end(), {0x9a, uint8_t(rng()), uint8_t(rng())});
                if (os32) call.insert(call.end(), {uint8_t(rng()), uint8_t(rng())});
                call.insert(call.end(), {0xa3, 0x00});
                emit(call);
                break;
            }
            default: emit(pm_instruction()); break;
            }
        }
        if (pick(12)) emit({0xcd, 0x2f});  // INT 2Fh: back to CPL 0 at the continuation
        items[size_t(cont)].target = int(items.size());
        fence = int(items.size());
        pm_cs = true;
        // DS and ES: the ring-3 trip may have nulled or changed them.
        load_seg(3, sane(false));
        load_seg(0, sane(false));
    }
    // A 486's alignment check at CPL 3 (isa486, from side): AC set by POPFD,
    // which CPL 3 may change, then one of four: a load or store of a word at
    // an odd offset or of a dword at one that is not a multiple of 4 through
    // DS (two of the four); an aligned dword load; or a misaligned stack,
    // DEC ESP, PUSH EAX, POP EAX, INC ESP, so a delivery from CPL 3 may meet
    // a misaligned stack (see the #AC delivery loop in lockstep). CR0.AM
    // decides whether a misaligned access raises #AC(0).
    void ac_ring3() {
        emit({0x66, 0x9c});                          // PUSHFD
        emit({0x66, 0x58});                          // POP EAX
        emit({0x66, 0x0d, 0x00, 0x00, 0x04, 0x00});  // OR EAX, 40000h
        emit({0x66, 0x50});                          // PUSH EAX
        emit({0x66, 0x9d});                          // POPFD
        const bool dword = s486(2);
        uint16_t off = uint16_t(side() & 0xffc);
        switch (s486(4)) {
        case 3:  // DEC ESP; PUSH EAX; POP EAX; INC ESP
            emit({0x66, 0x4c});
            emit({0x66, 0x50});
            emit({0x66, 0x58});
            emit({0x66, 0x44});
            break;
        case 0: case 1: {  // MOV (E)AX, [off] or MOV [off], (E)AX
            off |= dword ? uint16_t(1 + s486(3)) : 1;
            std::vector<uint8_t> op;
            if (dword) op.push_back(0x66);
            op.insert(op.end(), {uint8_t(s486(2) ? 0x8b : 0x89), 0x06, uint8_t(off), uint8_t(off >> 8)});
            emit(op);
            break;
        }
        default:  // MOV EAX, [off], aligned
            emit({0x66, 0x8b, 0x06, uint8_t(off), uint8_t(off >> 8)});
            break;
        }
    }
    // V86 mode (Phase 5's slice 3): from CPL 0, with TR loaded, IRETD to V86
    // mode at the program's own real-mode CS (its base, below 1 MiB) and the
    // continuation's IP, IOPL 3 mostly (else 0-2), IF mostly set, SS the
    // tables' 64K with SP at the ring-3 stack's top, and DS, ES, FS and GS
    // random real-mode values. Then V86 code: CLI, STI, PUSHF and POPF of a
    // random image (no TF), an IRET or IRETD within V86 mode, INT n, INT3 and
    // INTO (their 386 gates' handlers IRETD back to V86 mode; a DPL below 3
    // is #GP), IN, OUT, INS and OUTS through the bitmap (ES:DI in the ring-3
    // stack's area), segment loads, data accesses and random instructions;
    // then INT 2Fh, whose handler far-jumps back to CPL 0 at the
    // continuation. Below IOPL 3 the first IOPL-sensitive form (or HLT) is
    // #GP(0), which ends the program; so does any fault. Injected
    // interrupts are delivered from V86 mode and return to it.
    // Task switches (Phase 5's fourth slice), every choice from side, so a
    // seed's own draws stay as they were: with the program's TSS (90h) in
    // TR and descriptor 21 H's TSS, a JMP or CALL to H (A8h), or through
    // the task gate (78h, descriptor 15) when it is one, an INT 2Dh through
    // a task gate the block writes into the IDT, or a JMP into H as a V86
    // task. H runs the block's own code (its EIP and CS stored into its TSS
    // first; for V86 mode its EFLAGS image, VM and IOPL 3, and real-mode
    // segments), a few instructions, then back: a JMP's by JMP FAR 90h:0, a
    // CALL's or INT's by IRET (NT set), a V86 task's by INT 2Dh through a
    // DPL-3 task gate to 90h. The block restores H's TSS and the IDT's gate
    // after. DS, ES, FS and GS are 10h and SS 10h or 68h first, so the
    // program's task's saved selectors load again.
    void pm_task() {
        if (!pm_cs || raw[21] != desc_bytes(Desc{gdt_lin + PM_TASK, 0x67, false, false, 0x89})) return;
        const uint32_t cs_base = program_base - program_eip;
        unsigned form = unsigned(side() % 6);
        if (form == 5 && ((cs_base & 15) || cs_base >= 0x100000)) form = 0;
        const bool gate15 = (raw[15] >> 40 & 0x1f) == 0x05;
        if ((form == 2 || form == 3) && !gate15) form = form - 2;
        if (!tr_loaded) {
            emit({0xbb, 0x90, 0x00});  // MOV BX, 90h
            emit({0x0f, 0x00, 0xdb});  // LTR BX
            tr_loaded = true;
        }
        flat_fs();
        for (unsigned sreg : {0u, 3u, 5u}) load_seg(sreg, 0x10);
        load_seg(2, side() % 2 ? 0x10 : 0x68);
        const uint32_t h = gdt_lin + PM_TASK, gate2d = gdt_lin + PM_IDT + 8 * 0x2d;
        auto st32 = [&](uint32_t a, uint32_t v) {
            std::vector<uint8_t> out{0x66, 0x64, 0x67, 0xc7, 0x05};
            put32(out, a);
            put32(out, v);
            emit(out);
        };
        auto st16 = [&](uint32_t a, uint16_t v) {
            std::vector<uint8_t> out{0x64, 0x67, 0xc7, 0x05};
            put32(out, a);
            out.insert(out.end(), {uint8_t(v), uint8_t(v >> 8)});
            emit(out);
        };
        // H's EIP: the code after the switch's skip (PM_OFF).
        Item eip;
        eip.bytes = {0x66, 0x64, 0x67, 0xc7, 0x05};
        put32(eip.bytes, h + 0x20);
        eip.rel_at = unsigned(eip.bytes.size());
        eip.rel_size = 2;
        eip.bytes.insert(eip.bytes.end(), {0, 0, 0, 0});
        eip.far = Item::PM_OFF;
        const int eip_at = int(items.size());
        items.push_back(eip);
        const bool v86 = form == 5;
        const uint16_t real_cs = uint16_t(cs_base >> 4), real_ss = uint16_t(gdt_lin >> 4);
        st16(h + 0x4c, v86 ? real_cs : 0x30);
        if (v86) {
            st32(h + 0x24, 0x00023002u | (uint32_t(side()) & 0x08d5));
            st32(h + 0x38, PM_ESP3);
            st16(h + 0x50, real_ss);
            for (unsigned k : {0u, 3u, 4u, 5u}) st16(h + 0x48 + 4 * k, uint16_t(side() % 4 ? real_ss : side()));
        }
        // The IDT's gate 2Dh: a task gate to H (INT 2Dh's switch), or to
        // 90h, DPL 3 (the V86 task's way back).
        if (form == 4 || v86) st32(gate2d + 4, uint32_t((v86 ? 0xe5u : 0x85u) << 8));
        if (form == 4 || v86) st32(gate2d, uint32_t(v86 ? 0x90 : 0xa8) << 16);
        const uint16_t to = form == 2 || form == 3 ? 0x78 : 0xa8;
        switch (form) {
        case 0: case 2: case 5: emit({0xea, 0x00, 0x00, uint8_t(to), 0x00}); break;   // JMP FAR to:0
        case 1: case 3: emit({0x9a, 0x00, 0x00, uint8_t(to), 0x00}); break;           // CALL FAR to:0
        default: emit({0xcd, 0x2d}); break;                                            // INT 2Dh
        }
        // The program's task goes on here, past H's code.
        Item skip{{0xe9, 0, 0}, -1, 1, 2};
        const int skip_at = int(items.size());
        items.push_back(skip);
        items[size_t(eip_at)].target = int(items.size());
        for (unsigned n = 1 + unsigned(side() % 4); n > 0; --n) {
            const uint8_t reg = uint8_t(std::array<unsigned, 7>{0, 1, 2, 3, 5, 6, 7}[side() % 7]);
            switch (side() % 4) {
            case 0: emit({uint8_t(0x40 | reg)}); break;                                  // INC r16
            case 1: emit({uint8_t(0x48 | reg)}); break;                                  // DEC r16
            case 2: emit({uint8_t(0xb8 | reg), uint8_t(side()), uint8_t(side())}); break; // MOV r16, imm16
            default: emit({0x50}); emit({uint8_t(0x58 | reg)}); break;                    // PUSH AX; POP r16
            }
        }
        if (v86) emit({0xcd, 0x2d});                                                    // INT 2Dh
        else if (form == 1 || form == 3 || form == 4) emit({0xcf});                     // IRET
        else emit({0xea, 0x00, 0x00, 0x90, 0x00});                                      // JMP FAR 90h:0
        items[size_t(skip_at)].target = int(items.size());
        // H's handler again (EIP, CS 98h, flags, and the segments a V86
        // task left), and the IDT's gate as it was.
        flat_fs();
        st32(h + 0x20, gdt_lin + PM_TASKH - (gdt_lin & 0xffff0000u));
        st16(h + 0x4c, 0x98);
        st32(h + 0x24, 0x0002);
        if (v86) {
            st32(h + 0x38, gdt_lin + 0x5a0);
            for (unsigned k : {0u, 3u, 4u, 5u}) st16(h + 0x48 + 4 * k, 0x10);
            st16(h + 0x50, 0x18);
        }
        if (form == 4 || v86) {
            st32(gate2d, uint32_t(idt[0x2d]));
            st32(gate2d + 4, uint32_t(idt[0x2d] >> 32));
        }
        // The V86 task's way back nested: the program's task has NT set and
        // H is busy. NT cleared (PUSHF; POP AX; AND AH, BFh; PUSH AX; POPF)
        // and H's descriptor available again.
        if (v86) {
            emit({0x9c});
            emit({0x58});
            emit({0x80, 0xe4, 0xbf});
            emit({0x50});
            emit({0x9d});
            std::vector<uint8_t> out{0x64, 0x67, 0xc6, 0x05};
            put32(out, gdt_lin + 8 * 21 + 5);
            out.push_back(0x89);
            emit(out);
        }
    }
    void pm_v86() {
        const uint32_t cs_base = program_base - program_eip;
        if ((cs_base & 15) || cs_base >= 0x100000) return;
        if (!tr_loaded) {
            emit({0xbb, 0x90, 0x00});  // MOV BX, 90h
            emit({0x0f, 0x00, 0xdb});  // LTR BX
            tr_loaded = true;
        }
        flat_fs();
        Item store;  // MOV dword FS:[scratch + 28h], continuation | 30h << 16 (INT 2Fh's handler's)
        store.bytes.push_back(0x66);
        scratch_modrm(store.bytes, 0xc7, 0, 10);
        store.rel_at = unsigned(store.bytes.size());
        store.rel_size = 2;
        store.bytes.insert(store.bytes.end(), {0, 0, 0x30, 0x00});
        store.far = Item::PM_OFF;
        const int cont = int(items.size());
        items.push_back(store);
        const unsigned iopl = pick(4) ? 3 : pick(3);
        const uint16_t ss = uint16_t(gdt_lin >> 4), es = ss;
        auto real = [&]() { return uint16_t(pick(4) ? pick(0x10000) : ss); };
        push_imm(real(), true);                                      // GS
        push_imm(real(), true);                                      // FS
        push_imm(real(), true);                                      // DS
        push_imm(pick(2) ? es : real(), true);                       // ES
        push_imm(ss, true);
        push_imm((pick(4) ? 0 : uint32_t(rng()) & 0xffff0000u) | PM_ESP3, true);
        push_imm(0x00020002u | iopl << 12 | (pick(4) ? 0x200 : 0) | (uint32_t(rng()) & 0x0cd5), true);
        push_imm(cs_base >> 4, true);
        Item off{{0x66, 0x68, 0, 0, 0, 0}, -1, 2, 4};
        off.far = Item::PM_OFF;
        const int at = int(items.size());
        items.push_back(off);
        emit({0x66, 0xcf});                                          // IRETD
        items[size_t(at)].target = int(items.size());
        // Code under the V86 CS: offsets are the program's own (PM_OFF).
        for (unsigned n = 1 + pick(12); n > 0; --n) {
            switch (pick(14)) {
            case 0: {  // CLI, STI, PUSHF and POPF of a random image, 16 or 32 bits
                switch (pick(5)) {
                case 0: emit({0xfa}); break;
                case 1: emit({0xfb}); break;
                case 2: emit({0x68, uint8_t(rng() & 0xd5), uint8_t(rng() & 0x7e)}); emit({0x9d}); emit({0x9c}); emit({0x58}); break;
                case 3: {
                    std::vector<uint8_t> push{0x66, 0x68};
                    put32(push, uint32_t(rng()) & 0x00037ed5u);
                    emit(push); emit({0x66, 0x9d}); emit({0x66, 0x9c}); emit({0x66, 0x5b});
                    break;
                }
                default: emit({0x9c}); emit({0x5a}); break;
                }
                break;
            }
            case 1: {  // IRET or IRETD within V86 mode: FLAGS, CS, the next IP
                const bool d32 = pick(2);
                emit(d32 ? std::vector<uint8_t>{0x66, 0x9c} : std::vector<uint8_t>{0x9c});
                emit(d32 ? std::vector<uint8_t>{0x66, 0x0e} : std::vector<uint8_t>{0x0e});
                Item next = d32 ? Item{{0x66, 0x68, 0, 0, 0, 0}, -1, 2, 4} : Item{{0x68, 0, 0}, -1, 1, 2};
                next.far = Item::PM_OFF;
                const int n_at = int(items.size());
                items.push_back(next);
                emit(d32 ? std::vector<uint8_t>{0x66, 0xcf} : std::vector<uint8_t>{0xcf});
                items[size_t(n_at)].target = int(items.size());
                break;
            }
            case 2: case 3: {  // INT n, INT3, INTO; mostly INT n through a present DPL-3 386 gate (a round trip)
                std::vector<unsigned> trip;
                for (unsigned v = 0x20; v < 0x2f && v * 8 + 7 <= pm_idt_limit; ++v)
                    if (uint8_t(idt[v] >> 40) == 0xee || uint8_t(idt[v] >> 40) == 0xef) trip.push_back(v);
                if (!trip.empty() && pick(4)) { emit({0xcd, uint8_t(trip[pick(unsigned(trip.size()))])}); break; }
                switch (pick(6)) {
                case 0: emit({0xcc}); break;
                case 1: emit({0xce}); break;
                default: emit({0xcd, uint8_t(pick(8) ? 0x20 + pick(16) : pick(IDT_GATES))});
                }
                break;
            }
            case 4: case 5: {  // IN or OUT, by imm8 or DX
                const uint8_t op = uint8_t(0xe4 + pick(4));
                if (pick(2)) {
                    emit({op, uint8_t(pick(2) ? 0x60 + pick(16) : rng())});
                } else {
                    const uint16_t port = uint16_t(pick(4) ? pick(0x400) : rng());
                    emit({0xba, uint8_t(port), uint8_t(port >> 8)});
                    emit({uint8_t(op | 8)});
                }
                break;
            }
            case 6: {  // INS or OUTS, REP now and then, ES:DI and DS:SI in the ring-3 stack's area
                const uint16_t port = uint16_t(pick(4) ? 0x60 + pick(16) : pick(0x400));
                load_seg(0, es);
                emit({0xbf, uint8_t(PM_ESP3 - 0x80), uint8_t((PM_ESP3 - 0x80) >> 8)});  // MOV DI
                emit({0xbe, uint8_t(PM_ESP3 - 0x40), uint8_t((PM_ESP3 - 0x40) >> 8)});  // MOV SI
                emit({0xba, uint8_t(port), uint8_t(port >> 8)});
                std::vector<uint8_t> str;
                if (pick(3) == 0) {
                    emit({0xb9, uint8_t(pick(4)), 0x00});  // MOV CX, 0-3
                    str.push_back(0xf3);
                }
                if (pick(3) == 0) str.push_back(0x66);
                str.push_back(uint8_t(0x6c + pick(4)));
                if (str.back() >= 0x6e && pick(2)) str.insert(str.begin(), 0x26);  // OUTS from ES: DI's area
                emit(str);
                break;
            }
            case 7: {  // a segment load: MOV, POP, LES; FS or GS, or DS and ES
                static const unsigned regs[] = {0, 3, 4, 5};
                if (pick(3)) load_seg(regs[pick(4)], real());
                else { push_imm(real(), false); emit({uint8_t(pick(2) ? 0x1f : 0x07)}); }
                break;
            }
            case 8: {  // MOV AX, [offset], now and then near or past the 64 KiB limit
                const uint16_t o = uint16_t(pick(8) == 0 ? 0xfffe + pick(2) : pick(0x10000));
                emit({0xa1, uint8_t(o), uint8_t(o >> 8)});
                break;
            }
            case 9: emit({0x8c, uint8_t(0xc0 | pick(6) << 3 | (pick(7) + (pick(7) >= 4)))}); break;  // MOV r16, Sreg (not SP)
            case 10:  // what V86 mode refuses, now and then: HLT, CRn (#GP), LAR, ARPL (#UD)
                if (pick(3)) { emit({0x0f, 0x01, 0xe0}); break; }  // SMSW AX: runs
                switch (pick(5)) {
                case 0: emit({0xf4}); break;
                case 1: emit({0x0f, 0x20, 0xc0}); break;
                case 2: emit({0x0f, 0x02, 0xc0}); break;
                case 3: emit({0x63, 0xc0}); break;
                default: emit({0x0f, 0x01, 0xe0}); break;  // SMSW AX: runs
                }
                break;
            default: emit(instruction(false)); break;
            }
        }
        if (pick(16)) emit({0xcd, 0x2f});  // INT 2Fh: back to CPL 0 at the continuation
        items[size_t(cont)].target = int(items.size());
        fence = int(items.size());
        pm_cs = true;
        load_seg(3, sane(false));
        load_seg(0, sane(false));
    }
    // MOV r32, DRn (not into ESP), or MOV DRn, EAX of a random value; DR7's
    // (or DR5's) with no breakpoint enabled, and GD now and then, which the
    // next MOV DRn takes as #DB.
    void pm_dr() {
        const unsigned n = pick(8);
        if (pick(2)) {
            unsigned reg = pick(7);
            if (reg >= 4) ++reg;
            emit({0x0f, 0x21, uint8_t(0xc0 | n << 3 | reg)});
            return;
        }
        uint32_t v = uint32_t(rng());
        if ((n | 2) == 7) v = (v & ~0x20ffu) | (pick(8) == 0 ? 0x2000u : 0);
        std::vector<uint8_t> mov{0x66, 0xb8};
        put32(mov, v);
        emit(mov);
        emit({0x0f, 0x23, uint8_t(0xc0 | n << 3)});
    }
    void pm_block() {
        pm_cs = false;
        if (pick(2)) emit({0xfa});  // CLI
        load_seg(3, uint16_t(gdt_lin >> 4));
        {
            std::vector<uint8_t> lgdt;
            if (pick(2)) lgdt.push_back(0x66);
            const uint16_t at = uint16_t((gdt_lin & 15) + PM_LGDT);
            lgdt.insert(lgdt.end(), {0x0f, 0x01, 0x16, uint8_t(at), uint8_t(at >> 8)});
            emit(lgdt);
        }
        if (pick(8)) {  // LIDT of the IDT, mostly; else the real-mode table stays in IDTR
            std::vector<uint8_t> lidt;
            if (pick(2)) lidt.push_back(0x66);
            const uint16_t at = uint16_t((gdt_lin & 15) + PM_LIDT);
            lidt.insert(lidt.end(), {0x0f, 0x01, 0x1e, uint8_t(at), uint8_t(at >> 8)});
            emit(lidt);
        }
        switch (pick(3)) {
        case 0: emit({0x0f, 0x20, 0xc0}); emit({0x0c, 0x01}); emit({0x0f, 0x22, 0xc0}); break;  // MOV EAX, CR0; OR AL, 1; MOV CR0, EAX
        case 1: emit({0x0f, 0x01, 0xe0}); emit({0x0c, 0x01}); emit({0x0f, 0x01, 0xf0}); break;  // SMSW AX; OR AL, 1; LMSW AX
        default: {  // MOV EAX, imm32: PE, ET and MP, EM, TS at random; MOV CR0, EAX
            std::vector<uint8_t> mov{0x66, 0xb8};
            put32(mov, 0x11 | pick(8) << 1);
            emit(mov);
            emit({0x0f, 0x22, 0xc0});
        }
        }
        if (pick(2)) emit({0xeb, 0x00});  // JMP $+2
        if (pick(2)) {
            pm_far_jump(pick(4) ? 0x30 : pick(2) ? 0x70 : 0x40);
            pm_cs = true;
        }
        if (pick(3) == 0) {  // the LDT, for TI=1 loads
            emit({0xbb, 0x88, 0x00});        // MOV BX, 88h
            emit({0x0f, 0x00, 0xd3});        // LLDT BX
        }
        if (pick(2) == 0) {  // paging on: CR3 at the tables, then PG
            pg_tables();
            std::vector<uint8_t> cr3{0x66, 0xb8};
            put32(cr3, PG_PD);
            emit(cr3);
            emit({0x0f, 0x22, 0xd8});                                     // MOV CR3, EAX
            emit({0x0f, 0x20, 0xc0});
            emit({0x66, 0x0d, 0x00, 0x00, 0x00, 0x80});                   // OR EAX, 80000000h
            emit({0x0f, 0x22, 0xc0});
            pg_on = true;
        }
        const unsigned ops = 1 + pick(8);
        for (unsigned n = 0; n < ops; ++n) {
            if (tasks && side() % 10 == 0) pm_task();  // from side: the draws below stay as they were
            switch (pick(24)) {
            case 18: case 19: case 20: pm_ring3(); break;
            case 21: case 22: case 23: pm_v86(); break;
            case 17: pm_limit(); break;
            case 12: pm_int(); break;
            case 13: pm_call(); break;
            case 14: case 15: pm_system(); break;
            case 16:  // a segment load from the LDT, or STI
                if (pick(4) == 0) emit({0xfb});
                else load_seg(pick(2) ? 3 : 0, uint16_t((1 + pick(6)) << 3 | 4));
                break;
            case 0: case 1: case 2: case 3: pm_seg_load(); break;
            case 4: case 5:
                if (pg_on && pick(3)) pg_burst();
                else pm_access();
                break;
            case 6: {  // CR, DR and table reads and writes
                if (pick(2) == 0) { pm_dr(); break; }
                switch (pick(6)) {
                case 0: emit({0x0f, 0x01, uint8_t(0xe0 | pick(8))}); break;            // SMSW r16
                case 1: emit({0x0f, 0x20, uint8_t(0xc0 | (pick(3) ? 0 : 2 + pick(2)) << 3 | pick(8))}); break;  // MOV r32, CRn
                case 2:  // MOV CR2/CR3, r32; with paging on, CR3 the tables again (a flush)
                    if (pg_on && pick(2)) {
                        std::vector<uint8_t> cr3{0x66, 0xb8};
                        put32(cr3, PG_PD);
                        emit(cr3);
                        emit({0x0f, 0x22, 0xd8});
                    } else {
                        emit({0x0f, 0x22, uint8_t(0xc0 | (pg_on ? 2 : 2 + pick(2)) << 3 | pick(8))});
                    }
                    break;
                case 3: {  // SGDT or SIDT to the scratch area, then LGDT or LIDT back from it
                    flat_fs();
                    const unsigned t = pick(2);
                    std::vector<uint8_t> st;
                    scratch_modrm(st, 0x01, t, 4);
                    st.insert(st.begin() + 2, 0x0f);
                    emit(st);
                    std::vector<uint8_t> ld;
                    if (pick(2)) ld.push_back(0x66);
                    scratch_modrm(ld, 0x01, 2 + t, 4);
                    ld.insert(ld.begin() + (ld[0] == 0x66 ? 3 : 2), 0x0f);
                    emit(ld);
                    break;
                }
                default: emit({0x0f, 0x01, uint8_t(0xe0 | pick(8))}); break;
                }
                break;
            }
            case 7: {
                uint16_t sel = pick(3) ? 0x30 : pick(2) ? 0x70 : pick(2) ? 0x40 : selector();
                // Not a gate, nor 32-bit code (descriptors 16 and 23), which
                // the 16-bit code after the jump would run as.
                if (gate(sel) || !(sel & 4) && ((sel >> 3) == 16 || (sel >> 3) == 23)) sel = 0x30;
                if (pick(2)) {
                    pm_far_jump(sel);
                    pm_cs = pm_cs || sel == 0x30 || sel == 0x70;
                }
                break;
            }
            case 8: {  // PUSH r, POP r (not ESP)
                unsigned reg = pick(7);
                if (reg >= 4) ++reg;
                emit({uint8_t(0x50 | pick(8))});
                emit({uint8_t(0x58 | reg)});
                break;
            }
            default: emit(pm_instruction()); break;
            }
        }
        // The exit: paging off, the real-mode vector table in IDTR (through
        // the flat FS), sane segments, then PE clear and a real-mode far jump.
        // Now and then (real_limit), while the program has not set the 16-bit
        // small-limit descriptor's limit (B0h, pm_limit), the exit far-jumps
        // to it first and sets that limit to FFE1h-FFFEh; then no far jump,
        // but 0-2 instructions in real mode under the limit CS keeps and a
        // near JMP or CALL (rel16, rel32, or through BX or EBX) or Jcc rel32
        // to a target past it: #GP(0) through the real-mode vector table,
        // whose entry the limit keeps (real-gp), a CALL's slot written first
        // with SP as it was (#1510).
        const bool real_limit = !limit_set[0] && pick(6) == 0;
        if (real_limit) {
            limit_set[0] = true;
            pm_far_jump(0xb0);
            pm_cs = true;
        }
        if (pg_on) {
            emit({0x0f, 0x20, 0xc0});
            emit({0x66, 0x25, 0xff, 0xff, 0xff, 0x7f});                   // AND EAX, 7FFFFFFFh
            emit({0x0f, 0x22, 0xc0});
            pg_on = false;
        }
        flat_fs();
        {
            std::vector<uint8_t> lidt{0x64, 0x67, 0x0f, 0x01, 0x1d};
            put32(lidt, gdt_lin + PM_LIDT_REAL);
            emit(lidt);
        }
        for (unsigned sreg : {0u, 3u, 4u, 5u})
            if (pick(5)) load_seg(sreg, sane(false));
        load_seg(2, sane(true));
        emit({0x0f, 0x20, 0xc0});
        emit({0x24, 0xfe});                // AND AL, FEh
        emit({0x0f, 0x22, 0xc0});
        if (real_limit) {
            // The limit, FFE1h-FFFEh, keeps the real-mode vector table's
            // entries for #GP and the injected interrupts (FFFF:FFE0) under
            // it, and the program's code too; the target is past it.
            const uint32_t limit = 0xffe1 + pick(0x1e);
            gdt[22].limit = limit;
            raw[22] = desc_bytes(gdt[22]);
            for (unsigned i = 0; i < 8; ++i) image[8 * 22 + i].second = uint8_t(raw[22] >> (8 * i));
            for (unsigned k = pick(3); k > 0; --k) emit(pm_instruction());
            const uint32_t past16 = limit + 1 + pick(0xffff - limit), past32 = limit + 1 + pick(0x20000);
            std::vector<uint8_t> out;
            // CALL for JMP (E8 for E9, /2 for /4), from side: a draw from rng
            // here would change the programs after it (#1663's repro).
            const bool call = side() & 1;
            switch (pick(5)) {
            case 0: {  // JMP or CALL rel16
                out = {uint8_t(call ? 0xe8 : 0xe9)};
                const uint16_t rel = uint16_t(past16 - (next_eip() + 3));
                out.insert(out.end(), {uint8_t(rel), uint8_t(rel >> 8)});
                break;
            }
            case 1:  // JMP or CALL rel32 (66h)
                out = {0x66, uint8_t(call ? 0xe8 : 0xe9)};
                put32(out, past32 - (next_eip() + 6));
                break;
            case 2:  // Jcc rel32 (66h), taken or not
                out = {0x66, 0x0f, uint8_t(0x80 + pick(16))};
                put32(out, past32 - (next_eip() + 7));
                break;
            case 3:  // MOV BX, imm16; JMP or CALL BX
                emit({0xbb, uint8_t(past16), uint8_t(past16 >> 8)});
                out = {0xff, uint8_t(call ? 0xd3 : 0xe3)};
                break;
            default: {  // MOV EBX, imm32; JMP or CALL EBX (66h)
                std::vector<uint8_t> mov{0x66, 0xbb};
                put32(mov, past32);
                emit(mov);
                out = {0x66, 0xff, uint8_t(call ? 0xd3 : 0xe3)};
            }
            }
            emit(out);
            fence = int(items.size());
            return;
        }
        if (pick(8)) {
            cs_moved = true;
            Item jump;
            jump.bytes = {0xea, 0, 0, 0, 0};
            jump.rel_at = 1;
            jump.rel_size = 2;
            jump.far = Item::FAR_PTR;
            jump.target = int(items.size()) + 1;
            items.push_back(jump);
        }
        if (pick(2)) emit({0xfb});  // STI
        // Unreal mode: a few accesses past 64K through the segments kept.
        for (unsigned n = pick(3); n > 0; --n) pm_access();
    }

    static void far_point(uint32_t linear, uint16_t &sel, uint32_t &off) {
        const uint32_t para = linear >> 4;
        const uint32_t s = para > 0x800 ? std::min<uint32_t>(para - 0x800, 0xffff) : 0;
        sel = uint16_t(s);
        off = linear - (s << 4);
    }

    // CALL or JMP rel16/32 (rel32 with 66h).
    Item rel_item(bool os32, uint8_t op) {
        Item item;
        if (os32) item.bytes.push_back(0x66);
        item.bytes.push_back(op);
        item.rel_at = unsigned(item.bytes.size());
        item.rel_size = os32 ? 4 : 2;
        item.bytes.insert(item.bytes.end(), item.rel_size, 0);
        return item;
    }

    // A conditional or unconditional jump, or JCXZ, over 0-3 instructions.
    void forward_branch() {
        Item branch = jump_item(pick(3));
        const int at = int(items.size());
        items.push_back(branch);
        const unsigned skip = pick(4);
        for (unsigned n = 0; n < skip; ++n) items.push_back(Item{instruction(false), -1, 0, 0});
        items[size_t(at)].target = int(items.size());
    }

    // MOV (E)CX, 1-5, or one time in four 6-20, which saturates the BTB's
    // counter for the LOOP; a body that leaves ECX alone; LOOP, LOOPE or
    // LOOPNE back.
    void loop_block() {
        const bool as32 = pick(3) == 0;
        std::vector<uint8_t> mov;
        if (as32) mov.push_back(0x66);
        mov.push_back(0xb9);
        mov.push_back(uint8_t(pick(4) == 0 ? 6 + pick(15) : 1 + pick(5)));
        mov.push_back(0);
        if (as32) mov.insert(mov.end(), {0, 0});
        items.push_back(Item{mov, -1, 0, 0});
        const int body = int(items.size());
        const unsigned length = 1 + pick(5);
        for (unsigned n = 0; n < length; ++n) items.push_back(Item{instruction(true), -1, 0, 0});
        Item loop;
        if (as32) loop.bytes.push_back(0x67);
        if (pick(4) == 0) loop.bytes.push_back(0x66);
        loop.bytes.push_back(uint8_t(0xe0 + pick(3)));
        loop.rel_at = unsigned(loop.bytes.size());
        loop.rel_size = 1;
        loop.bytes.push_back(0);
        loop.target = body;
        items.push_back(loop);
    }

    // A rare conditional jump back over a few instructions; the retirement
    // limit bounds it.
    void backward_jump() {
        if (items.size() < 3) return;
        Item branch = jump_item(0);
        branch.target = int(items.size()) - 1 - int(pick(3));
        if (branch.target < fence) return;
        items.push_back(branch);
    }

    // kind 0: Jcc (rel8 or rel16/32), 1: JMP, 2: JCXZ.
    Item jump_item(unsigned kind) {
        Item item;
        const bool os32 = pick(4) == 0;
        if (os32) item.bytes.push_back(0x66);
        if (kind == 2) {
            if (pick(3) == 0) item.bytes.push_back(0x67);
            item.bytes.push_back(0xe3);
            item.rel_size = 1;
        } else if (kind == 1) {
            const bool near = pick(2);
            item.bytes.push_back(near ? 0xe9 : 0xeb);
            item.rel_size = near ? (os32 ? 4 : 2) : 1;
        } else {
            const bool near = pick(2);
            if (near) {
                item.bytes.push_back(0x0f);
                item.bytes.push_back(uint8_t(0x80 + pick(16)));
                item.rel_size = os32 ? 4 : 2;
            } else {
                item.bytes.push_back(uint8_t(0x70 + pick(16)));
                item.rel_size = 1;
            }
        }
        item.rel_at = unsigned(item.bytes.size());
        item.bytes.insert(item.bytes.end(), item.rel_size, 0);
        return item;
    }

    // A store through CS into a later instruction, until a far transfer has
    // moved CS: MOV BYTE or WORD [CS:disp16], imm, the displacement the
    // rewritten byte's EIP. It rewrites one or both bytes of MOV r16, imm16's
    // or an ALU AX, imm16's immediate, MOV r8, imm8's, or a one-byte
    // instruction as another; the next instruction, one after up to three
    // others, or one 14 to 33 bytes of others on.
    void smc_block() {
        static const uint8_t ones[] = {0x40, 0x43, 0x48, 0x4b, 0x90, 0x93, 0x98, 0x99,
                                       0x9e, 0x9f, 0xf5, 0xf8, 0xf9, 0xfc, 0xfd};
        if (cs_moved) {
            items.push_back(Item{instruction(false), -1, 0, 0});
            return;
        }
        Item target;
        unsigned size = 1;
        const unsigned form = pick(4);
        Item store;
        store.far = Item::NEAR_ABS;
        if (form == 0) {
            target.bytes = {ones[pick(sizeof ones)]};
        } else if (form == 1) {
            target.bytes = {uint8_t(0xb0 + pick(8)), byte()};
            store.target_byte = 1;
        } else {
            target.bytes = {form == 2 ? uint8_t(0xb8 + pick(8)) : uint8_t((pick(8) << 3) | 5), byte(), byte()};
            store.target_byte = 1 + pick(2);
            if (store.target_byte == 1 && pick(2)) size = 2;
        }
        store.bytes = {0x2e, uint8_t(size == 2 ? 0xc7 : 0xc6), 0x06, 0, 0};
        store.rel_at = 3;
        store.rel_size = 2;
        store.rewrites = size;
        if (form == 0) store.bytes.push_back(ones[pick(sizeof ones)]);
        else imm(store.bytes, size);
        const size_t at = items.size();
        items.push_back(store);
        const unsigned gap = pick(4);
        if (gap == 1) {
            for (unsigned n = 1 + pick(3); n > 0; --n) items.push_back(Item{instruction(false), -1, 0, 0});
        } else if (gap >= 2) {
            const unsigned bytes = 14 + pick(20);
            for (unsigned filled = 0; filled < bytes;) {
                items.push_back(Item{instruction(false), -1, 0, 0});
                filled += unsigned(items.back().bytes.size());
            }
        }
        items[at].target = int(items.size());
        items.push_back(target);
    }

    // ---- Breakpoints and single step (debug_block) ------------------------------
    // A real-mode block of the debug programs, its choices drawn from side:
    //   0 an instruction breakpoint (DRn at a later instruction's linear
    //     address, now and then one byte into it or after a MOV SS that
    //     shadows it, LEN mostly 00), the instructions before it and after;
    //   1 a data breakpoint (DRn in a scratch area FS addresses, R/W 01 or
    //     11, any LEN, GE and LE at random) and accesses near it: loads,
    //     stores, read-modify-writes, XCHG, PUSH and POP of memory, REP
    //     STOS, MOVS and LODS over it in either direction;
    //   2 TF set by POPF for a stretch of instructions (MOV SS and POP SS,
    //     STI, INT n to the interrupts' handler, short REP strings, PUSHF and
    //     POPF), then cleared;
    //   3 a data breakpoint's accesses under TF.
    // Each arms one breakpoint with the others' DR7 fields random but
    // disabled (so B bits of matching disabled ones show), never GD, and
    // ends with DR7 cleared. The #DB handler (DB_HANDLER) disables every
    // breakpoint before it returns, so an instruction breakpoint's
    // instruction then runs.
    uint32_t dside(uint32_t n) { return uint32_t(side() % n); }
    void push_bytes(std::vector<uint8_t> b) { items.push_back(Item{std::move(b), -1, 0, 0}); }
    void mov_eax(uint32_t v) { push_bytes({0x66, 0xb8, uint8_t(v), uint8_t(v >> 8), uint8_t(v >> 16), uint8_t(v >> 24)}); }
    void mov_dr(unsigned n) { push_bytes({0x0f, 0x23, uint8_t(0xc0 | (n << 3))}); }  // MOV DRn, EAX
    // DR7 with breakpoint n enabled (L, G or both), R/W rw and LEN len, the
    // others' enables clear and their R/W and LEN random; GE, LE and bits
    // 11, 12, 14 and 15 random; GD clear.
    uint32_t dr7_for(unsigned n, unsigned rw, unsigned len) {
        uint32_t v = uint32_t(side()) & 0xffffdb00u;
        v |= uint32_t(1 + dside(3)) << (2 * n);
        v &= ~(0xfu << (16 + 4 * n));
        v |= (rw | len << 2) << (16 + 4 * n);
        return v | 0x400;
    }
    void debug_block() {
        const unsigned form = dside(4);
        const unsigned n = dside(4);
        // The scratch area: away from the program, below 1 MiB, outside the
        // MMIO window and the mixed memory; FS selects it.
        const uint32_t area = program_base >= 0x10000 ? 0x800 : 0x20000;
        if (form == 0) {
            const size_t mov = items.size();
            Item load;
            load.bytes = {0x66, 0xb8, 0, 0, 0, 0};
            load.far = Item::LIN_ABS;
            load.rel_at = 2;
            load.rel_size = 4;
            if (dside(6) == 0) load.target_byte = 1 + dside(2);
            items.push_back(load);
            mov_dr(n);
            mov_eax(dr7_for(n, 0, dside(8) == 0 ? dside(4) : 0));
            mov_dr(7);
            for (unsigned k = dside(3); k > 0; --k) items.push_back(Item{instruction(false), -1, 0, 0});
            if (dside(5) == 0) push_bytes({0x8c, 0xd0, 0x8e, 0xd0});  // MOV AX, SS; MOV SS, AX
            items[mov].target = int(items.size());
            items.push_back(Item{instruction(false), -1, 0, 0});
            for (unsigned k = dside(3); k > 0; --k) items.push_back(Item{instruction(false), -1, 0, 0});
        } else {
            const bool tf = form >= 2;
            if (tf) push_bytes({0x9c, 0x58, 0x80, 0xcc, 0x01, 0x50, 0x9d});  // PUSHF; POP AX; OR AH, 1; PUSH AX; POPF
            const uint16_t off = uint16_t(0x10 + 8 * dside(4));
            if (form != 2) {
                push_bytes({0xb8, uint8_t(area >> 4), uint8_t(area >> 12), 0x8e, 0xe0});  // MOV AX, area >> 4; MOV FS, AX
                mov_eax(area + off + dside(8));
                mov_dr(n);
                mov_eax(dr7_for(n, dside(2) ? 3 : 1, dside(4)));
                mov_dr(7);
            }
            const unsigned count = tf ? 2 + dside(6) : 3 + dside(6);
            for (unsigned k = 0; k < count; ++k) {
                const uint16_t at = uint16_t(off - 4 + dside(16));
                const uint8_t lo = uint8_t(at), hi = uint8_t(at >> 8);
                switch (form == 2 ? 100 + dside(8) : dside(10)) {
                case 0: push_bytes({0x64, 0xa0, lo, hi}); break;                         // MOV AL, FS:[at]
                case 1: push_bytes({0x64, 0xa1, lo, hi}); break;                         // MOV AX, FS:[at]
                case 2: push_bytes({0x66, 0x64, 0xa1, lo, hi}); break;                   // MOV EAX, FS:[at]
                case 3: push_bytes({0x64, 0xa2, lo, hi}); break;                         // MOV FS:[at], AL
                case 4: push_bytes({0x66, 0x64, 0xa3, lo, hi}); break;                   // MOV FS:[at], EAX
                case 5: push_bytes({0x64, 0x80, 0x06, lo, hi, byte()}); break;           // ADD byte FS:[at], ib
                case 6: push_bytes({0x64, 0x87, 0x1e, lo, hi}); break;                   // XCHG FS:[at], BX
                case 7: push_bytes({0x64, 0xff, 0x36, lo, hi}); break;                   // PUSH word FS:[at]
                case 8: push_bytes({0x64, 0x8f, 0x06, lo, hi}); break;                   // POP word FS:[at]
                case 9: {                                                                // a REP string over the area
                    const uint8_t ops[] = {0xaa, 0xab, 0xa4, 0xa5, 0xac, 0xad};
                    const uint8_t op = ops[dside(6)];
                    push_bytes({0x0f, 0xa0, 0x07});                                        // PUSH FS; POP ES
                    push_bytes({0xbf, lo, hi, 0xbe, lo, hi, 0xb9, uint8_t(1 + dside(tf ? 3 : 9)), 0x00});  // DI, SI, CX
                    push_bytes({dside(2) ? uint8_t(0xfc) : uint8_t(0xfd)});                // CLD or STD
                    std::vector<uint8_t> str;
                    if (dside(3) == 0) str.push_back(0x66);
                    str.push_back(0xf3);
                    if (op == 0xa4 || op == 0xa5 || op == 0xac || op == 0xad) str.push_back(0x64);
                    str.push_back(op);
                    push_bytes(str);
                    break;
                }
                case 100: push_bytes({0x8c, 0xd0, 0x8e, 0xd0}); break;                   // MOV AX, SS; MOV SS, AX
                case 101: push_bytes({0x16, 0x17}); break;                               // PUSH SS; POP SS
                case 102: push_bytes({0xfb}); break;                                     // STI
                case 103: push_bytes({0xcd, uint8_t(8 + dside(8))}); break;              // INT 8-15
                case 104: push_bytes({0xb9, uint8_t(1 + dside(3)), 0x00, 0xf3, 0xaa}); break;  // MOV CX, n; REP STOSB
                case 105: push_bytes({0x9c, 0x9d}); break;                               // PUSHF; POPF
                default: items.push_back(Item{instruction(false), -1, 0, 0}); break;
                }
            }
            if (tf) push_bytes({0x9c, 0x58, 0x80, 0xe4, 0xfe, 0x50, 0x9d});  // PUSHF; POP AX; AND AH, FEh; PUSH AX; POPF
        }
        mov_eax(0x400);
        mov_dr(7);
        fence = int(items.size());
    }

    std::vector<uint8_t> layout() {
        rewritten.clear();
        std::vector<uint32_t> offset(items.size() + 1, 0);
        for (size_t n = 0; n < items.size(); ++n) offset[n + 1] = offset[n] + uint32_t(items[n].bytes.size());
        std::vector<uint8_t> out;
        for (size_t n = 0; n < items.size(); ++n) {
            Item &item = items[n];
            if (item.target >= 0 && item.far == Item::LIN_ABS) {
                const uint32_t value = program_base + offset[size_t(item.target)] + item.target_byte;
                for (unsigned i = 0; i < item.rel_size; ++i) item.bytes[item.rel_at + i] = uint8_t(value >> (8 * i));
            } else if (item.target >= 0 && item.far == Item::NEAR_ABS) {
                const uint32_t value = program_eip + offset[size_t(item.target)] + item.target_byte;
                for (unsigned i = 0; i < item.rewrites; ++i)
                    rewritten.insert(program_base + offset[size_t(item.target)] + item.target_byte + i);
                for (unsigned i = 0; i < item.rel_size; ++i) item.bytes[item.rel_at + i] = uint8_t(value >> (8 * i));
            } else if (item.target >= 0 && item.far == Item::PM_OFF) {
                const uint32_t value = program_eip + offset[size_t(item.target)];
                for (unsigned i = 0; i < item.rel_size; ++i) item.bytes[item.rel_at + i] = uint8_t(value >> (8 * i));
            } else if (item.target >= 0 && item.far != Item::NEAR) {
                uint16_t sel;
                uint32_t off;
                far_point(program_base + offset[size_t(item.target)], sel, off);
                const uint32_t value = item.far == Item::FAR_SEL ? sel : off;
                for (unsigned i = 0; i < item.rel_size; ++i) item.bytes[item.rel_at + i] = uint8_t(value >> (8 * i));
                if (item.far == Item::FAR_PTR) {
                    item.bytes[item.rel_at + item.rel_size] = uint8_t(sel);
                    item.bytes[item.rel_at + item.rel_size + 1] = uint8_t(sel >> 8);
                }
            } else if (item.target >= 0) {
                int64_t rel = int64_t(offset[size_t(item.target)]) - int64_t(offset[n + 1]);
                if (item.rel_size == 1 && (rel < -128 || rel > 127)) rel = 0;  // falls through
                for (unsigned i = 0; i < item.rel_size; ++i) item.bytes[item.rel_at + i] = uint8_t(uint64_t(rel) >> (8 * i));
            }
            out.insert(out.end(), item.bytes.begin(), item.bytes.end());
        }
        return out;
    }
};

// Random programs' interrupts: vectors 8-15 and NMI's 2 at a handler, NOP
// and IRET, at FFFF:FFE0, above any program's code (CS.base at most FFFF0h,
// EIP at most D100h, then the program).
constexpr uint32_t IRQ_HANDLER = 0x10ffd0;

int run_random(fes_i386::Oracle &oracle, OracleBus &bus, Rtl &rtl, const std::vector<Entry> &entries,
               Summary &summary, uint64_t seed, uint64_t programs, uint64_t retire_limit, uint64_t first) {
    std::mt19937_64 random(seed);
    Generator generator(random);
    if (const char *weight = std::getenv("FES_I386_PM")) generator.pm_weight = unsigned(std::strtoul(weight, nullptr, 0));
    generator.tasks = std::getenv("FES_I386_TASKS") != nullptr;
    generator.debug = debug_programs = std::getenv("FES_I386_DEBUG") != nullptr;
    generator.undefined = std::getenv("FES_I386_UNDEFINED") != nullptr;
    // Against the level-4 oracle the CPU is the 486 identity: its forms in
    // the programs, and a 486's start state, drawn apart from the programs'
    // own draws so a seed's 386 instructions stay as they were.
    generator.isa486 = i486;
    std::mt19937_64 start486(seed * 0x2545f4914f6cdd1dull + 486);
    for (uint64_t n = 0; n < programs; ++n) {
        State state;
        for (auto &r : state.gpr) r = uint32_t(random());
        // Every arithmetic flag, IF and DF at random; TF stays clear.
        state.eflags = (uint32_t(random()) & 0x0ed5) | 0x2;
        for (int k = 0; k < 6; ++k) state.seg[k] = fes_i386::real_mode_segment(uint16_t(random()));
        state.eip = 0x100 + uint32_t(random() % 0xd000);
        // CR0 as Bochs's 386 reads it after reset (ET, bits 30-5 ones), so
        // SMSW and MOV r32, CR0 agree.
        state.cr0 = 0x7ffffff0;
        if (i486) {
            // A 486's CR0, as its bits are held: ET; CD and NW, CD alone or
            // neither (NW without CD is #GP(0), PRM Table 12-1); AM three
            // times in four, so that CPL 3 with AC set checks alignment; WP
            // and NE at random. AC and ID in EFLAGS at random.
            static const uint32_t cache[] = {0x60000000, 0x40000000, 0};
            const uint64_t r = start486();
            state.cr0 = 0x10 | cache[r % 3] | ((r >> 2) % 4 ? 0x40000 : 0) | (r >> 4 & 1 ? 0x10000 : 0)
                        | (r >> 5 & 1 ? 0x20 : 0);
            state.eflags |= (r >> 6 & 1 ? 0x40000 : 0) | (r >> 7 & 1 ? 0x200000 : 0);
        }
        const uint32_t base = state.seg[fes_i386::SEG_CS].base + state.eip;
        const std::vector<uint8_t> code = generator.program(20 + unsigned(random() % 180), base, state.eip);
        if (n < first) continue;
        // The MMIO window, unless the program's code is near it.
        const bool window = base + uint32_t(code.size()) + 16 <= MMIO_LO || base >= window_top() + 16;
        set_window(oracle, bus, rtl, window);
        summary.mmio_runs += window;
        for (size_t i = 0; i < code.size(); ++i) bus.ram[base + i] = rtl.poke(base + i, code[i]);
        oracle.invalidate(base, uint32_t(code.size()));
        // A reset first: no NMI pending or blocked from the last program, as
        // the RTL's reset leaves it (set_state keeps them).
        oracle.reset();
        oracle.set_state(state);
        rtl.start(state);
        bus.io.reset(false);
        rtl.io.reset(false);
        bus.pic = Pic{};
        oracle.set_intr(false);
        std::vector<std::pair<uint32_t, uint8_t>> image{{IRQ_HANDLER, 0x90}, {IRQ_HANDLER + 1, 0xcf}};
        for (uint32_t vector : {2u, 8u, 9u, 10u, 11u, 12u, 13u, 14u, 15u})
            for (uint32_t i = 0; i < 4; ++i) image.emplace_back(vector * 4 + i, uint8_t(0xffffffe0u >> (8 * i)));
        if (debug_programs) {
            for (uint32_t i = 0; i < 4; ++i) image.emplace_back(4 + i, uint8_t(0xffffffe4u >> (8 * i)));  // FFFF:FFE4
            for (uint32_t i = 0; i < DB_HANDLER_BYTES; ++i) image.emplace_back(DB_HANDLER + i, DB_HANDLER_CODE[i]);
            static_assert(0xffff0 + 0xffe4 == DB_HANDLER);
        }
        static_assert(0xffff0 + 0xffe0 == IRQ_HANDLER);
        // The protected-mode blocks' GDT, LGDT's pointer and scratch area.
        image.insert(image.end(), generator.image.begin(), generator.image.end());
        for (auto [address, value] : image) {
            bus.ram[address] = rtl.poke(address, value);
            oracle.invalidate(address, 1);
            rtl.written.insert(address);
        }
        // Each program's interrupts from its own seed, apart from the
        // programs', so FES_I386_FIRST reruns them too.
        std::mt19937_64 irq_random(seed * 0x9e3779b97f4a7c15ull + n);
        Irq irq;
        irq.random = &irq_random;
        irq.handler = IRQ_HANDLER;
        irq.entry = {0xe0, 0xff, 0xff, 0xff};  // FFFF:FFE0
        irq.pm_idt = generator.pm_idt_base();
        irq.pm_idt_limit = generator.pm_idt_limit;
        for (unsigned v = 0; v < irq.pm_gates.size(); ++v) irq.pm_gates[v] = generator.pm_gate_bytes(v);
        irq.pm_h32 = generator.pm_handler(true);
        irq.pm_h16 = generator.pm_handler(false);

        Mismatches out;
        Outcome outcome;
        try {
            const Code own{base, base + uint32_t(code.size()), generator.rewritten};
            outcome = lockstep(oracle, bus, rtl, entries, Fields{}, retire_limit, true, summary, out,
                               base + uint32_t(code.size()), &irq, &own);
        } catch (const std::exception &error) {
            // Bochs cannot fetch from the MMIO window: code there (a vector
            // entry an interrupt's own frame rewrote, which Bochs reads after
            // its pushes) stops the run.
            if (bus.mmio_window && std::string(error.what()).find("vetoed direct read") != std::string::npos)
                outcome.window_code = true;
            else out.add(std::string("oracle-error:") + error.what(), 0, 0);
            oracle.reset();
        }
        if (out.items.empty() && !outcome.halted && !outcome.limit && outcome.exception < 0 &&
            !outcome.shutdown && !outcome.vector_moved && !outcome.window_code && !outcome.code_store &&
            !outcome.stray && outcome.unbuilt < 0 && !outcome.ac_loop)
            out.add("halt", 1, 0);
        summary.window_code += outcome.window_code;
        summary.code_stores += outcome.code_store;
        summary.stray += outcome.stray;
        end_run(bus, rtl, outcome.halted || outcome.limit, out);
        summary.limits += outcome.limit;
        summary.vector_moved += outcome.vector_moved;
        summary.halts += outcome.halted;
        summary.shutdowns += outcome.shutdown;
        if (outcome.exception >= 0) {
            ++summary.faults;
            ++summary.fault_vectors[outcome.exception];
        }
        summary.cycles += rtl.cycles;
        rtl.cycles = 0;
        summary.load_waits += rtl.load_waits;
        rtl.load_waits = 0;
        for (size_t i = 0; i < code.size(); ++i) bus.ram[base + i] = rtl.poke(base + i, 0);
        oracle.invalidate(base, uint32_t(code.size()));
        for (uint32_t address : rtl.written) {
            if (address < RAM_BYTES) bus.ram[address] = rtl.poke(address, 0);
            oracle.invalidate(address, 1);
        }
        rtl.written.clear();
        ++summary.runs;
        if (out.items.empty()) {
            ++summary.passed;
        } else {
            ++summary.failed;
            std::cout << "FAIL random#" << seed << '#' << n << " cs:ip=" << hex(state.seg[fes_i386::SEG_CS].selector)
                      << ':' << hex(state.eip) << " [" << outcome.code << ']';
            for (auto &item : out.items) std::cout << ' ' << item;
            std::cout << '\n';
        }
    }
    return 0;
}

// ---- Unreal mode (directed) ---------------------------------------------------------
// docs/i386-cpu-design.md's planned unreal-mode test, against the oracle with
// the RTL-only checks of the 386 real-mode CS rule. Each case runs from
// test386.asm on the RTL alone (FES_I386_MODE=test386), as test386_tb.cpp
// runs it on the oracle: the ROM (FES_I386_ROM, 128 KiB) at E0000h, read-only
// in the attribute map, and below 4 GiB through the reset alias; RAM below
// it; every port reads all ones. It prints the same lines: POST <code> <n>
// for each byte the ROM writes to port FES_I386_POST, ERROR <linear> <n> when
// the error routine (FES_I386_ERROR) is entered, FORGIVEN <linear> <n> where
// a listed check (FES_I386_FORGIVE, <linear>:<length>,...) failed and was
// stepped over, then END <reason> <retirements> <cs> <eip>; and for a stop
// as not built, STOP <why> <vector> <linear> <bytes>. The text the ROM
// writes to port FES_I386_OUTPUT goes to FES_I386_TEXT.
int run_test386(fes_i386::Oracle &oracle, Rtl &rtl) {
    auto number = [](const char *name) { return std::strtoul(std::getenv(name) ? std::getenv(name) : "0", nullptr, 0); };
    const char *rom_path = std::getenv("FES_I386_ROM");
    if (!rom_path) throw std::runtime_error("FES_I386_ROM is required");
    std::ifstream input(rom_path, std::ios::binary);
    const std::vector<uint8_t> rom((std::istreambuf_iterator<char>(input)), {});
    if (rom.size() != 0x20000) throw std::runtime_error("the ROM must be 128 KiB");
    const uint16_t post = uint16_t(number("FES_I386_POST")), output = uint16_t(number("FES_I386_OUTPUT"));
    const uint32_t error = uint32_t(number("FES_I386_ERROR"));
    const uint64_t limit = number("FES_I386_LIMIT") ? number("FES_I386_LIMIT") : 30000000;
    std::map<uint32_t, uint32_t> forgive;
    if (const char *list = std::getenv("FES_I386_FORGIVE")) {
        std::stringstream items(list);
        std::string item;
        while (std::getline(items, item, ','))
            if (const size_t colon = item.find(':'); colon != std::string::npos)
                forgive[uint32_t(std::stoul(item.substr(0, colon), nullptr, 0))] =
                    uint32_t(std::stoul(item.substr(colon + 1), nullptr, 0));
    }
    for (uint32_t i = 0; i < rom.size(); ++i) rtl.poke(0xe0000 + i, rom[i]);
    // A0000h-DFFFFh RAM, E0000h-FFFFFh read-only (ATTR_ROM) in 16 KiB slots.
    uint64_t map = 0;
    for (int slot = 16; slot < 24; ++slot) map |= uint64_t(1) << (2 * slot);
    rtl.top.attr_upper = map;
    rtl.io.reset(true);
    oracle.reset();
    rtl.start(oracle.get_state());
    std::string text;
    const char *reason = "limit";
    uint64_t n = 0;
    auto linear = [](const State &state) { return state.seg[fes_i386::SEG_CS].base + state.eip; };
    for (; n < limit; ++n) {
        const State before = rtl.state();
        const uint32_t from = linear(before);
        const Rtl::Event event = rtl.next();
        for (const IoAccess &access : rtl.io.log) {
            if (!access.write) continue;
            if (access.port == post) std::printf("POST %02x %llu\n", access.data & 0xff, (unsigned long long)n);
            else if (output && access.port == output) text.push_back(char(access.data & 0xff));
        }
        if (event == Rtl::Event::Unimplemented) {
            reason = "unbuilt";
            uint8_t bytes[15];
            std::string hex_bytes;
            for (unsigned i = 0; i < 15; ++i) {
                bytes[i] = rtl.ram[physical(from + i, false) % RAM_BYTES];
                char t[4];
                std::snprintf(t, sizeof t, "%02x", bytes[i]);
                hex_bytes += t;
            }
            std::printf("STOP %u %02x %08x %s\n", unsigned(rtl.top.trace_unbuilt), unsigned(rtl.top.trace_vector), from,
                        hex_bytes.c_str());
            break;
        }
        if (event == Rtl::Event::Shutdown) { reason = "shutdown"; break; }
        if (event == Rtl::Event::Timeout) {
            // HLT with IF clear: test386's end, on completion and on error.
            reason = rtl.top.trace_halt && !(rtl.top.arch_eflags & 0x200) ? "halt" : "timeout";
            break;
        }
        const State after = rtl.state();
        if (const auto f = forgive.find(from); f != forgive.end() && linear(after) != from + f->second) {
            std::printf("FORGIVEN %08x %llu\n", from, (unsigned long long)n);
            State next = before;
            next.eip += f->second;
            rtl.start(next);
            continue;
        }
        if (linear(after) == error && from != error) std::printf("ERROR %08x %llu\n", from, (unsigned long long)n);
    }
    const State state = rtl.state();
    std::printf("END %s %llu %04x %08x\n", reason, (unsigned long long)n, state.seg[fes_i386::SEG_CS].selector, state.eip);
    if (const char *path = std::getenv("FES_I386_TEXT")) std::ofstream(path, std::ios::binary) << text;
    return 0;
}

// The directed protected-mode cases (Phase 2's second slice), each from
// 0000:1000 in real mode, against Bochs. The prologue: CLI, LGDT, LIDT of
// the IDT at 3000h (48 gates; LIDT's pointer at 2108h), PE set, JMP 08h:pm;
// DS, ES, FS and GS 10h, SS 10h with SP 0F00h. The GDT at 2000h:
//   08h code 16-bit, base 0, 64K        38h TSS, 386, available, at 2500h
//   10h data, base 0, 64K               40h code 16-bit, base 0, limit FFFh
//   18h code 32-bit, flat               48h data read-only, base 0, 64K
//   20h data, flat (G, B)               50h TSS, 286, available, at 2580h
//   28h data, not present               58h code 16-bit, not present
//   30h LDT at 2400h, 4 descriptors     60h code 16-bit, conforming
//   68h data DPL 3                      70h code 16-bit, DPL 3
//   78h code 16-bit, base 1C00h, limit 0Fh (CS-limit cases)
//   80h code 32-bit, base 1C00h, limit 0Fh
//   88h code 32-bit, base 0, limit 1FFFh (G, a limit of 1)
//   90h code 16-bit, base 0, limit 1FFFh (G)
//   98h past the limit (97h)
// The LDT: 04h null, 0Ch data base 5000h 64K, 14h code 16-bit base 0,
// 1Ch data not present. Gates: every vector a 386 interrupt gate to
// 08h:1800h, where HLT ends the case, but those a case sets: 20h a 286
// interrupt gate to 08h:1810h (INC AX; IRET), 21h not present, 22h a data
// descriptor, 23h a null CS, 24h CS 10h (data), 25h CS 58h (not present),
// 26h 40h:2000h (past its limit), 27h a 386 trap gate to 08h:1800h, 28h a
// task gate to 38h, 29h a 386 trap gate to 18h:1820h (IRETD in 32-bit
// code). Subroutines for far calls at 1900h (INC AX; RETF 0) and 1910h
// (INC AX; RETF 4, 32-bit), and a far pointer to the first at 1920h. Each
// case's ending: HLT, after the software interrupt it names if any; the
// exception the delivery's handler halts in, with its error code (the
// frame's last push); shutdown; or a stop as not built.
// The CS-limit cases far-jump to code a case places (at, tail) under a
// code descriptor of a small limit (its own, if it sets one), and run or
// branch to its last byte, or past it. A real-mode one clears PE there,
// with LIDT of the real-mode vector table first (its pointer at 2110h),
// so CS keeps that limit: the vector table's #GP entry is 0180:0000 (the
// HLT at 1800h, under the limit), INT 60h's is 0000:3000h (past it) and
// INT 61h's 0180:0004 (a HLT at 1804h).
// #1701's probes of what the 386's decoder rejects (reenigne/x86_microcode
// 80386 decoder23.txt), for 16-bit code: undefined 0Fh opcodes, XBTS and
// IBTS, the undefined ModRM reg fields, register forms of the memory-only
// instructions, MOV of CR1 and TR0; with prefixes, LOCK, and memory
// operands, which must not be read. 0F 0D and INVLPG are not here: Bochs
// runs them (divergences.toml ud-0f0d, ud-invlpg), and the unbuilt sweep
// checks the RTL's #UD alone.
// For a 486 (i486_identity, the i486 mode) the list leaves out what a 486
// defines: CPUID, INVD, CMPXCHG, BSWAP and MOV TR3. MOV CR4 stays: the 486
// identity has no VME, PVI or PSE and so no CR4 (Intel486 data book
// 241731-002, 4.2.3.1), and the level-4 oracle is built to raise #UD for it
// (scripts/fes_i486_oracle.py, gate_cr4_on_vme).
std::vector<std::pair<std::string, std::vector<uint8_t>>> ud_probes16(bool i486_identity) {
    std::vector<std::pair<std::string, std::vector<uint8_t>>> probes = {
        {"xbts", {0x0f, 0xa6, 0xc0}}, {"ibts", {0x0f, 0xa7, 0xc8}}, {"xbts-mem", {0x0f, 0xa6, 0x07}},
        {"0fff", {0x0f, 0xff, 0x00}}, {"ud2", {0x0f, 0x0b}}, {"0f05", {0x0f, 0x05}}, {"cpuid", {0x0f, 0xa2}},
        {"invd", {0x0f, 0x08}}, {"rdtsc", {0x0f, 0x31}}, {"cmpxchg", {0x0f, 0xb1, 0xc8}}, {"bswap", {0x0f, 0xc8}},
        {"0fc7", {0x0f, 0xc7, 0x08}}, {"fe2", {0xfe, 0xd0}}, {"fe7-mem", {0xfe, 0x3f}}, {"ff7", {0xff, 0xf8}},
        {"ff3-reg", {0xff, 0xd8}}, {"ff5-reg", {0xff, 0xe8}}, {"les-reg", {0xc4, 0xc0}}, {"lds-reg", {0xc5, 0xc0}},
        {"lea-reg", {0x8d, 0xc0}}, {"bound-reg", {0x62, 0xc0}}, {"lss-reg", {0x0f, 0xb2, 0xc0}},
        {"lfs-reg", {0x0f, 0xb4, 0xc0}}, {"grp7-5", {0x0f, 0x01, 0xe8}}, {"grp7-7-reg", {0x0f, 0x01, 0xf8}},
        {"sgdt-reg", {0x0f, 0x01, 0xc0}}, {"lidt-reg", {0x0f, 0x01, 0xd8}}, {"grp6-6", {0x0f, 0x00, 0xf0}},
        {"bt0", {0x0f, 0xba, 0xc0, 0x01}}, {"bt3-mem", {0x0f, 0xba, 0x1f, 0x01}}, {"mov-cr1", {0x0f, 0x20, 0xc8}},
        {"mov-cr4", {0x0f, 0x22, 0xe0}}, {"mov-tr0", {0x0f, 0x24, 0xc0}}, {"mov-tr3", {0x0f, 0x26, 0xd8}},
        {"pop-8f1", {0x8f, 0xc8}}, {"mov-c6-1", {0xc6, 0xc8, 0x00}}, {"mov-c7-7-mem", {0xc7, 0x3f, 0x00, 0x00}},
        {"mov-sreg6", {0x8c, 0xf0}}, {"lock-0fff", {0xf0, 0x0f, 0xff, 0x00}}, {"lock-fe2-mem", {0xf0, 0xfe, 0x17}},
        {"prefixed-xbts", {0x26, 0x66, 0x67, 0x0f, 0xa6, 0x00}}, {"rep-0f0b", {0xf3, 0x0f, 0x0b}},
        // #1730: LOCK on ICEBP, UMOV and MOV TRn.
        {"lock-icebp", {0xf0, 0xf1}}, {"lock-umov-mem", {0xf0, 0x0f, 0x11, 0x07}}, {"lock-tr6", {0xf0, 0x0f, 0x24, 0xf0}},
    };
    if (i486_identity) {
        static const std::set<std::string> defined = {"cpuid", "invd", "cmpxchg", "bswap", "mov-tr3"};
        probes.erase(std::remove_if(probes.begin(), probes.end(),
                                    [](const auto &probe) { return defined.count(probe.first) != 0; }),
                     probes.end());
    }
    return probes;
}

int run_pmode_cases(fes_i386::Oracle &oracle, OracleBus &bus, Rtl &rtl, const std::vector<Entry> &entries,
                    Summary &summary) {
    struct Asm {
        std::vector<uint8_t> b;
        void op(std::initializer_list<uint8_t> bytes) { b.insert(b.end(), bytes); }
        void w(uint16_t v) { b.push_back(uint8_t(v)); b.push_back(uint8_t(v >> 8)); }
        void d(uint32_t v) { w(uint16_t(v)); w(uint16_t(v >> 16)); }
        size_t here() const { return b.size(); }
        void ax(uint16_t v) { op({0xb8}); w(v); }  // MOV AX, v
    };
    constexpr uint32_t CODE = 0x1000, GDT = 0x2000, IDT = 0x3000, LDT = 0x2400;
    auto desc = [](uint32_t base, uint32_t limit, uint8_t ar, bool g, bool db) {
        return uint64_t(limit & 0xffff) | uint64_t(base & 0xffff) << 16 | uint64_t((base >> 16) & 0xff) << 32
             | uint64_t(ar) << 40 | uint64_t((limit >> 16) & 0xf) << 48 | uint64_t(db) << 54 | uint64_t(g) << 55
             | uint64_t(base >> 24) << 56;
    };
    auto gate = [](uint16_t sel, uint32_t off, uint8_t ar) {
        return (off & 0xffff) | uint64_t(sel) << 16 | uint64_t(ar) << 40 | uint64_t(off >> 16) << 48;
    };
    constexpr unsigned GDT_ENTRIES = 19;
    constexpr uint32_t TAIL = 0x1c00;
    const uint64_t gdt[GDT_ENTRIES] = {0, desc(0, 0xffff, 0x9b, false, false), desc(0, 0xffff, 0x93, false, false),
                              desc(0, 0xfffff, 0x9b, true, true), desc(0, 0xfffff, 0x93, true, true),
                              desc(0, 0xffff, 0x13, false, false), desc(LDT, 0x1f, 0x82, false, false),
                              desc(0x2500, 0x67, 0x89, false, false), desc(0, 0xfff, 0x9b, false, false),
                              desc(0, 0xffff, 0x91, false, false), desc(0x2580, 0x2b, 0x81, false, false),
                              desc(0, 0xffff, 0x1b, false, false), desc(0, 0xffff, 0x9f, false, false),
                              desc(0, 0xffff, 0xf3, false, false), desc(0, 0xffff, 0xfb, false, false),
                              desc(TAIL, 0x0f, 0x9b, false, false), desc(TAIL, 0x0f, 0x9b, false, true),
                              desc(0, 1, 0x9b, true, true), desc(0, 1, 0x9b, true, false)};
    const uint64_t ldt[4] = {0, desc(0x5000, 0xffff, 0x93, false, false), desc(0, 0xffff, 0x9b, false, false),
                             desc(0x5000, 0xffff, 0x13, false, false)};
    // ending: -1 HLT (after software interrupt soft, if not -1), -2
    // shutdown, -3 not built, else the vector, with its error code if not
    // -1. at, tail: bytes the case places at at; descs: GDT entries the case
    // replaces; window: the run has the MMIO window; rtl_alone: the RTL runs
    // without the oracle (a recorded divergence), and an exception ending
    // also checks the 386 gate's frame: CS:EIP rtl_alone_cs:rtl_alone_eip.
    struct Case { const char *label; std::function<void(Asm &)> body; int ending; int error;
                  std::vector<std::pair<unsigned, uint64_t>> gates; bool real; int soft = -1;
                  uint32_t at = 0; std::vector<uint8_t> tail = {}; std::vector<std::pair<unsigned, uint64_t>> descs = {};
                  bool window = false; bool rtl_alone = false; uint16_t rtl_alone_cs = 0; uint32_t rtl_alone_eip = 0;
                  // places: more bytes the case lays down; more_gdt: GDT
                  // entries past the table, its limit taking them in;
                  // alone_frame: a rtl_alone case checks the gate's frame.
                  std::vector<std::pair<uint32_t, std::vector<uint8_t>>> places = {};
                  std::vector<uint64_t> more_gdt = {}; bool alone_frame = true;
                  std::vector<uint32_t> nmi_pulses = {}; uint64_t nmi_gate_alt = 0;
                  std::vector<uint8_t> nmi_handler_bytes = {};
                  bool stop_at_exception = true, expect_halt = false; int expected_nmis = -1;
                  // past_db: the run goes on past each #DB (debug_programs).
                  bool past_db = false; int64_t expected_cr2 = -1; };
    const uint64_t absent = gate(0x08, 0x1800, 0x0e);  // a 386 interrupt gate, not present
    const uint64_t window_ss = desc(MMIO_LO, 0xffff, 0x93, false, false);  // 28h: a 16-bit stack in the window
    std::vector<Case> cases = {
        {"ud", [](Asm &a) { a.op({0x8e, 0xc8}); }, 6, -1, {}, false},                                // MOV CS, AX
        {"np-sel", [](Asm &a) { a.ax(0x28); a.op({0x8e, 0xd8}); }, 11, 0x28, {}, false},             // MOV DS, 28h
        {"gp-sel", [](Asm &a) { a.ax(0x9b); a.op({0x8e, 0xd8}); }, 13, 0x98, {}, false},             // past the GDT
        {"gp-ss-ro", [](Asm &a) { a.ax(0x48); a.op({0x8e, 0xd0}); }, 13, 0x48, {}, false},           // MOV SS, read-only
        {"ss-sel", [](Asm &a) { a.ax(0x28); a.op({0x8e, 0xd0}); }, 12, 0x28, {}, false},             // MOV SS, not present
        {"gp0", [](Asm &a) { a.op({0x8b, 0x06, 0xff, 0xff}); }, 13, 0, {}, false},                   // MOV AX, [FFFFh]
        {"ss0", [](Asm &a) { a.op({0xbb, 0xff, 0xff, 0x36, 0x8b, 0x07}); }, 12, 0, {}, false},       // MOV AX, SS:[FFFFh]
        // DIV CX by 0 (the divergence div-flags: the frame's FLAGS image
        // is the RTL's), through a 386 gate and a 286 one.
        {"de", [](Asm &a) { a.op({0x31, 0xc9, 0xf7, 0xf1}); }, 0, -1, {}, false},
        {"de-286", [](Asm &a) { a.op({0x31, 0xc9, 0xf7, 0xf1}); }, 0, -1, {{0, gate(0x08, 0x1800, 0x86)}}, false},
        {"gp-idt-limit", [](Asm &a) { a.op({0xcd, 0x40}); }, 13, 0x40 * 8 + 2, {}, false},           // INT 40h past the IDT
        {"np-idt", [](Asm &a) { a.op({0xcd, 0x21}); }, 11, 0x21 * 8 + 2, {}, false},
        {"gp-idt-type", [](Asm &a) { a.op({0xcd, 0x22}); }, 13, 0x22 * 8 + 2, {}, false},
        {"gp-gate-null", [](Asm &a) { a.op({0xcd, 0x23}); }, 13, 0, {}, false},
        {"gp-gate-data", [](Asm &a) { a.op({0xcd, 0x24}); }, 13, 0x10, {}, false},
        {"np-gate-cs", [](Asm &a) { a.op({0xcd, 0x25}); }, 11, 0x58, {}, false},
        {"gp-gate-off", [](Asm &a) { a.op({0xcd, 0x26}); }, 13, 0, {}, false},
        // A fault in a hardware exception's delivery: #UD's gate not
        // present, #NP with EXT; then #NP's too, a double fault; then #DF's,
        // shutdown.
        {"ext", [](Asm &a) { a.op({0x8e, 0xc8}); }, 11, 6 * 8 + 3, {{6, absent}}, false},
        {"df", [](Asm &a) { a.op({0x8b, 0x06, 0xff, 0xff}); }, 8, 0, {{13, absent}}, false},
        {"shutdown", [](Asm &a) { a.op({0x8b, 0x06, 0xff, 0xff}); }, -2, -1, {{13, absent}, {8, absent}}, false},
        {"int-iret", [](Asm &a) { a.op({0x31, 0xc0, 0xcd, 0x20, 0x40}); }, -1, -1, {}, false, 0x20},  // INT 20h; INC AX
        {"int-trap-iretd", [](Asm &a) { a.op({0xfb, 0xcd, 0x29}); }, -1, -1, {}, false, 0x29},       // STI; INT 29h
        {"into", [](Asm &a) { a.op({0xb0, 0x7f, 0x04, 0x01, 0xce}); }, -1, -1, {}, false, 4},        // MOV AL, 7Fh; ADD AL, 1; INTO
        // IRETD with RF set in its image to a 16-bit IRET: Bochs clears RF
        // as the next instruction is fetched, so the IRET leaves it clear.
        {"iretd-rf-iret16", [](Asm &a) {
             const size_t iret16 = a.here() + 27, done = iret16 + 1;
             a.op({0x9c, 0x0e, 0x68}); a.w(uint16_t(CODE + done));          // PUSHF; PUSH CS; PUSH done
             a.op({0x66, 0x9c, 0x89, 0xe5});                                // PUSHFD; MOV BP, SP
             a.op({0x66, 0x81, 0x4e, 0x00}); a.d(0x10000);                  // OR dword [BP], RF
             a.op({0x66, 0x0e, 0x66, 0x68}); a.d(uint32_t(CODE + iret16));  // PUSH CS (32); PUSH iret16 (32)
             a.op({0x66, 0xcf});                                            // IRETD
             a.op({0xcf});                                                  // iret16: IRET
             a.op({0x9c});                                                  // done: PUSHF
         }, -1, -1, {}, false},
        {"int3", [](Asm &a) { a.op({0xcc}); }, -1, -1, {}, false, 3},
        {"trap-gate", [](Asm &a) { a.op({0xfb, 0xcd, 0x27}); }, -1, -1, {}, false, 0x27},            // STI; INT 27h: IF kept
        // CALL 08h:sub (16- and 32-bit, direct and through memory); sub:
        // INC AX; RETF imm16 or RETF.
        {"callf-retf", [](Asm &a) { a.op({0x31, 0xc0, 0x9a}); a.w(0x1900); a.w(0x08); }, -1, -1, {}, false},
        {"callf32-retf", [](Asm &a) { a.op({0x66, 0x9a}); a.d(0x1910); a.w(0x08); }, -1, -1, {}, false},
        {"callfm-retf", [](Asm &a) { a.op({0xff, 0x1e}); a.w(0x1920); }, -1, -1, {}, false},           // CALL FAR [1920h]
        {"callf-gp-off", [](Asm &a) { a.op({0x9a}); a.w(0x2000); a.w(0x40); }, 13, 0, {}, false},   // past 40h's limit
        // SP 2: the second slot is at FFFFFFFEh without the 64 KiB wrap,
        // #SS(0); its delivery's frame then wraps misaligned, a double
        // fault, and shutdown (with the wrap the call would reach its HLT).
        {"callf-ss-nowrap", [](Asm &a) { a.op({0xbc, 0x02, 0x00, 0x9a}); a.w(0x1800); a.w(0x08); }, -2, -1, {}, false},
        {"callf-np", [](Asm &a) { a.op({0x9a}); a.w(0x1800); a.w(0x58); }, 11, 0x58, {}, false},
        {"retf-gp-data", [](Asm &a) { a.op({0x6a, 0x10, 0x6a, 0x00, 0xcb}); }, 13, 0x10, {}, false},  // PUSH 10h; PUSH 0; RETF
        {"iret-np", [](Asm &a) { a.op({0x9c, 0x6a, 0x58, 0x6a, 0x00, 0xcf}); }, 11, 0x58, {}, false}, // PUSHF; PUSH 58h; PUSH 0; IRET
        // A frame past a 16-bit stack's limit, the stack in the MMIO window:
        // Bochs reads IRET's EFLAGS slot, then CS's and the offset's, and
        // RETF's CS slot, then the offset's, so the slot at 10000h raises
        // #SS(0) before any read. MOV SS, 28h; MOV SP, n; then the return.
        {"iret-ss-limit", [](Asm &a) { a.ax(0x28); a.op({0x8e, 0xd0, 0xbc, 0xfc, 0xff, 0xcf}); }, 12, 0, {}, false, -1,
         0, {}, {{5, window_ss}}, true},
        {"iretd-ss-limit", [](Asm &a) { a.ax(0x28); a.op({0x8e, 0xd0, 0xbc, 0xf8, 0xff, 0x66, 0xcf}); }, 12, 0, {}, false,
         -1, 0, {}, {{5, window_ss}}, true},
        {"retf-ss-limit", [](Asm &a) { a.ax(0x28); a.op({0x8e, 0xd0, 0xbc, 0xfe, 0xff, 0xcb}); }, 12, 0, {}, false, -1,
         0, {}, {{5, window_ss}}, true},
        {"retf32-ss-limit", [](Asm &a) { a.ax(0x28); a.op({0x8e, 0xd0, 0xbc, 0xfc, 0xff, 0x66, 0xcb}); }, 12, 0, {},
         false, -1, 0, {}, {{5, window_ss}}, true},
        {"lldt-ldt", [](Asm &a) {
             a.ax(0x30); a.op({0x0f, 0x00, 0xd0});                                        // LLDT AX
             a.ax(0x0c); a.op({0x8e, 0xd8, 0x8e, 0xc0});                                  // MOV DS, ES, LDT 0Ch
             a.op({0x0f, 0x00, 0xc3, 0x89, 0x1e, 0x00, 0x01, 0xf4});                      // SLDT BX; MOV [100h], BX; HLT
         }, -1, -1, {}, false},
        {"lldt-np", [](Asm &a) { a.ax(0x30); a.op({0x0f, 0x00, 0xd0}); a.ax(0x1c); a.op({0x8e, 0xd8}); }, 11, 0x1c, {}, false},
        {"lldt-null-ti", [](Asm &a) { a.ax(0x00); a.op({0x0f, 0x00, 0xd0}); a.ax(0x0c); a.op({0x8e, 0xd8}); }, 13, 0x0c, {}, false},
        {"lldt-gp", [](Asm &a) { a.ax(0x10); a.op({0x0f, 0x00, 0xd0}); }, 13, 0x10, {}, false},
        {"ltr-str", [](Asm &a) { a.ax(0x38); a.op({0x0f, 0x00, 0xd8, 0x0f, 0x00, 0xcb, 0xf4}); }, -1, -1, {}, false},  // LTR AX; STR BX
        {"ltr-busy", [](Asm &a) { a.ax(0x38); a.op({0x0f, 0x00, 0xd8, 0x0f, 0x00, 0xd8}); }, 13, 0x38, {}, false},
        {"ltr-null", [](Asm &a) { a.ax(0x03); a.op({0x0f, 0x00, 0xd8}); }, 13, 0, {}, false},
        {"lar-lsl-verr-verw", [](Asm &a) {
             a.op({0xbb, 0x40, 0x00, 0x0f, 0x02, 0xc3});                                   // MOV BX, 40h; LAR AX, BX
             a.op({0x66, 0x0f, 0x03, 0xcb});                                               // LSL ECX, BX
             a.op({0xbb, 0x48, 0x00, 0x0f, 0x00, 0xe3, 0x9c});                             // VERR BX; PUSHF
             a.op({0x0f, 0x00, 0xeb, 0x9c});                                               // VERW BX; PUSHF
             a.op({0xbb, 0x38, 0x00, 0x0f, 0x02, 0xd3, 0x9c});                             // LAR DX, 38h (TSS); PUSHF
             a.op({0xbb, 0x98, 0x00, 0x0f, 0x03, 0xf3, 0x9c, 0xf4});                       // LSL SI, 98h (past); PUSHF; HLT
         }, -1, -1, {}, false},
        {"arpl", [](Asm &a) {
             a.op({0xc7, 0x06, 0x00, 0x01, 0x08, 0x00});                                   // MOV word [100h], 08h
             a.op({0xbb, 0x03, 0x00, 0x63, 0x1e, 0x00, 0x01, 0x9c});                       // MOV BX, 3; ARPL [100h], BX; PUSHF
             a.op({0x63, 0x1e, 0x00, 0x01, 0x9c});                                         // ARPL again: no adjust
             a.op({0xb9, 0x02, 0x00, 0x63, 0xd9, 0xf4});                                   // MOV CX, 2; ARPL CX, BX; HLT
         }, -1, -1, {}, false},
        {"real-lldt-ud", [](Asm &a) { a.op({0x0f, 0x00, 0xd0}); }, 6, -1, {}, true},
        {"real-arpl-ud", [](Asm &a) { a.op({0x63, 0xc0}); }, 6, -1, {}, true},
    };
    // The CS-limit cases. Each far-jumps to sel:off, where its tail is, and
    // ends in a HLT at the limit's byte, or past the limit: #GP(0), whose
    // frame holds the EIP of the instruction that starts or runs past it,
    // or of the branch, call or return whose target is past it.
    auto jmpf = [](uint16_t sel, uint16_t off) {
        return std::function<void(Asm &)>([sel, off](Asm &a) { a.op({0xea}); a.w(off); a.w(sel); });
    };
    // head, then NOPs up to offset to, then last.
    auto fill = [](std::vector<uint8_t> head, size_t to, std::vector<uint8_t> last = {}) {
        while (head.size() < to) head.push_back(0x90);
        head.insert(head.end(), last.begin(), last.end());
        return head;
    };
    constexpr uint8_t HLT = 0xf4;
    auto past = [&](const char *label, uint16_t sel, uint32_t at, std::vector<uint8_t> tail,
                    std::vector<std::pair<unsigned, uint64_t>> descs = {}) {
        cases.push_back(Case{label, jmpf(sel, uint16_t(at - (sel == 0x78 || sel == 0x80 ? TAIL : 0))), 13, 0, {}, false,
                             -1, at, std::move(tail), std::move(descs)});
    };
    auto halts = [&](const char *label, uint16_t sel, uint32_t at, std::vector<uint8_t> tail) {
        cases.push_back(Case{label, jmpf(sel, uint16_t(at - (sel == 0x78 || sel == 0x80 ? TAIL : 0))), -1, -1, {}, false,
                             -1, at, std::move(tail)});
    };
    // 16-bit code, limit 0Fh: off the end, across it, to the last byte; a
    // JMP, a Jcc taken and not, LOOP, CALL rel16 and rel32, CALL and JMP
    // r/m, RET and RET imm16 to the last byte or past it.
    past("cs16-fetch-past", 0x78, TAIL, fill({}, 0x10));
    past("cs16-fetch-cross", 0x78, TAIL, fill({}, 0x0e, {0xb8, 0x34, 0x12}));                 // MOV AX at 0Eh-10h
    halts("cs16-last-byte", 0x78, TAIL, fill({}, 0x0f, {HLT}));
    halts("cs16-jmp-limit", 0x78, TAIL, fill({0xeb, 0x0d}, 0x0f, {HLT}));                     // JMP 0Fh
    past("cs16-jmp-past", 0x78, TAIL, fill({0xeb, 0x0e}, 0x0f, {HLT}));                       // JMP 10h
    halts("cs16-jnz-past-not-taken", 0x78, TAIL, fill({0x31, 0xc0, 0x75, 0x0c}, 0x0f, {HLT})); // XOR AX, AX; JNZ 10h
    past("cs16-jz-past", 0x78, TAIL, fill({0x31, 0xc0, 0x74, 0x0c}, 0x0f, {HLT}));             // XOR AX, AX; JZ 10h
    past("cs16-loop-past", 0x78, TAIL, fill({0xb9, 0x02, 0x00, 0xe2, 0x0b}, 0x0f, {HLT}));     // MOV CX, 2; LOOP 10h
    past("cs16-call-past", 0x78, TAIL, fill({0xe8, 0x0d, 0x00}, 0x0f, {HLT}));                 // CALL 10h
    halts("cs16-call-limit", 0x78, TAIL, fill({0xe8, 0x0c, 0x00}, 0x0f, {HLT}));               // CALL 0Fh
    past("cs16-call-rel32-past", 0x78, TAIL, fill({0x66, 0xe8, 0x0a, 0, 0, 0}, 0x0f, {HLT}));  // CALL 10h (66h)
    past("cs16-call-rm-past", 0x78, TAIL, fill({0xbb, 0x10, 0x00, 0xff, 0xd3}, 0x0f, {HLT}));  // MOV BX, 10h; CALL BX
    past("cs16-jmp-rm-past", 0x78, TAIL, fill({0xbb, 0x10, 0x00, 0xff, 0xe3}, 0x0f, {HLT}));  // MOV BX, 10h; JMP BX
    past("cs16-ret-past", 0x78, TAIL, fill({0x6a, 0x10, 0xc3}, 0x0f, {HLT}));                  // PUSH 10h; RET
    halts("cs16-ret-limit", 0x78, TAIL, fill({0x6a, 0x0f, 0xc3}, 0x0f, {HLT}));                // PUSH 0Fh; RET
    past("cs16-ret-imm-past", 0x78, TAIL, fill({0x6a, 0x10, 0xc2, 0x02, 0x00}, 0x0f, {HLT}));  // PUSH 10h; RET 2
    // The far jump's own offset past the limit (the descriptor's check).
    cases.push_back(Case{"cs16-jmpf-past", jmpf(0x78, 0x10), 13, 0, {}, false});
    // 32-bit code, limit 0Fh.
    past("cs32-fetch-past", 0x80, TAIL, fill({}, 0x10));
    past("cs32-fetch-cross", 0x80, TAIL, fill({}, 0x0d, {0xb8, 1, 2, 3, 4}));                  // MOV EAX at 0Dh-11h
    halts("cs32-jmp-limit", 0x80, TAIL, fill({0xe9, 0x0a, 0, 0, 0}, 0x0f, {HLT}));             // JMP 0Fh
    past("cs32-jmp-past", 0x80, TAIL, fill({0xe9, 0x0b, 0, 0, 0}, 0x0f, {HLT}));               // JMP 10h
    past("cs32-jmp16-past", 0x80, TAIL, fill({0x66, 0xe9, 0x0c, 0x00}, 0x0f, {HLT}));          // JMP 10h (66h)
    past("cs32-jz-past", 0x80, TAIL, fill({0x31, 0xc0, 0x0f, 0x84, 0x08, 0, 0, 0}, 0x0f, {HLT}));  // XOR EAX, EAX; JZ 10h
    past("cs32-loop-past", 0x80, TAIL, fill({0xb9, 2, 0, 0, 0, 0xe2, 0x09}, 0x0f, {HLT}));    // MOV ECX, 2; LOOP 10h
    past("cs32-call-past", 0x80, TAIL, fill({0xe8, 0x0b, 0, 0, 0}, 0x0f, {HLT}));              // CALL 10h
    past("cs32-ret-past", 0x80, TAIL, fill({0x6a, 0x10, 0xc3}, 0x0f, {HLT}));                  // PUSH 10h; RET
    // Page-granular limits (1FFFh), 32- and 16-bit: off the end, a prefix
    // as the last byte, the last byte.
    past("cs32-g-fetch-past", 0x88, 0x1ff0, fill({}, 0x10));
    halts("cs32-g-last-byte", 0x88, 0x1ff0, fill({}, 0x0f, {HLT}));
    past("cs16-g-prefix-cross", 0x90, 0x1ff0, fill({}, 0x0f, {0x66}));                        // 66h at 1FFFh
    // 16-bit code under a 4 GiB limit runs on past offset FFFFh, as EIP
    // 10000h: CS's base FFFF1C08h puts offset FFF8h at 1C00h.
    const uint64_t cs16_big = desc(0xffff1c08, 0xfffff, 0x9b, true, false);
    cases.push_back(Case{"cs16-big-past-64k", jmpf(0x78, 0xfff8), -1, -1, {}, false, -1, TAIL, fill({}, 0x10, {HLT}),
                         {{15, cs16_big}}});
    // 32-bit code under a 4 GiB limit (80h, base 1C02h, so offset FFFFFFFEh
    // is at 1C00h), reached by JMP 80h:off (66h). The last byte, FFFFFFFFh,
    // runs. An instruction straddling 2^32 (ADD EAX, 1 at FFFFFFFEh-2h)
    // raises #GP(0) on the RTL, where Bochs wraps EIP: the divergence
    // fetch-past-4g (README), so the RTL runs alone.
    const uint64_t cs32_4g = desc(0x1c02, 0xfffff, 0x9b, true, true);
    auto jmpf32 = [](uint16_t sel, uint32_t off) {
        return std::function<void(Asm &)>([sel, off](Asm &a) { a.op({0x66, 0xea}); a.d(off); a.w(sel); });
    };
    cases.push_back(Case{"cs32-4g-last-byte", jmpf32(0x80, 0xffffffff), -1, -1, {}, false, -1, TAIL + 1, {HLT},
                         {{16, cs32_4g}}});
    cases.push_back(Case{"cs32-4g-fetch-wrap", jmpf32(0x80, 0xfffffffe), 13, 0, {}, false, -1, TAIL,
                         {0x05, 0x01, 0x00, 0x00, 0x00, HLT}, {{16, cs32_4g}}, false, true, 0x80, 0xfffffffe});
    // At a 64 KiB limit, these uops end exactly at 10000h. The next fetch,
    // rather than a wrapped jump to offset 0, must deliver #GP(0).
    cases.push_back(Case{"cs16-sysop-next-limit", jmpf(0x08, 0xfffd), 13, 0, {}, false, -1,
                         0xfffd, {0x0f, 0x22, 0xc0}});                                  // MOV CR0, EAX
    cases.push_back(Case{"cs16-into-next-limit", jmpf(0x08, 0xffff), 13, 0, {}, false, -1,
                         0xffff, {0xce}});                                              // INTO, OF clear
    // A system uop after sequential execution crossed 10000h keeps the full
    // next EIP in 16-bit code with a larger CS limit.
    cases.push_back(Case{"cs16-sysop-past-64k", jmpf(0x78, 0xfff8), -1, -1, {}, false, -1, TAIL,
                         fill({}, 0x08, {0x0f, 0x20, 0xc0, 0x0f, 0x22, 0xc0, HLT}), {{15, cs16_big}}});
    // Real mode under the limit CS kept (1Fh), after LIDT of the real-mode
    // table and PE clear (13 bytes): off the end, INT n past it and under
    // it, JMP rel8, and far JMP, CALL, RETF and IRET past it.
    const std::vector<uint8_t> to_real = {0x0f, 0x01, 0x1e, 0x10, 0x21,   // LIDT [2110h]
                                          0x0f, 0x20, 0xc0, 0x24, 0xfe,   // MOV EAX, CR0; AND AL, FEh
                                          0x0f, 0x22, 0xc0};              // MOV CR0, EAX
    const std::vector<std::pair<unsigned, uint64_t>> limit1f = {{15, desc(TAIL, 0x1f, 0x9b, false, false)}};
    auto real = [&](const char *label, std::vector<uint8_t> more, int ending = 13, int soft = -1) {
        std::vector<uint8_t> tail = to_real;
        tail.insert(tail.end(), more.begin(), more.end());
        cases.push_back(Case{label, jmpf(0x78, 0), ending, -1, {}, false, soft, TAIL, ending == 13 ? fill(tail, 0x20) : tail,
                             limit1f});
    };
    real("real-cs-fetch-past", {});
    real("real-cs-int-past", {0xcd, 0x60, HLT});                                  // INT 60h: 0000:3000h
    real("real-cs-int-under", {0xcd, 0x61, HLT}, -1, 0x61);                       // INT 61h: 0180:0004
    real("real-cs-jmp-past", {0xeb, 0x11, HLT});                                  // JMP 20h
    real("real-cs-jmpf-past", {0xea, 0x00, 0x30, 0x00, 0x00, HLT});               // JMP 0000:3000h
    real("real-cs-callf-past", {0x9a, 0x00, 0x30, 0x00, 0x00, HLT});              // CALL 0000:3000h
    real("real-cs-retf-past", {0x6a, 0x00, 0x68, 0x00, 0x30, 0xcb, HLT});         // PUSH 0; PUSH 3000h; RETF
    real("real-cs-iret-past", {0x9c, 0x6a, 0x00, 0x68, 0x00, 0x30, 0xcf, HLT});   // PUSHF; PUSH 0; PUSH 3000h; IRET
    // Privilege transitions. Each ring-3 case loads TR (38h, a 386 TSS at
    // 2500h, or 50h, a 286 one at 2580h, each with SS0 10h and ESP0 0E00h),
    // then IRETs to CS 73h (70h, 16-bit code at DPL 3) with SS 6Bh (68h,
    // data at DPL 3) and SP 0D00h, which nulls DS, ES, FS and GS (10h, DPL
    // 0), and runs its body at CPL 3. Gates 2Ah-2Dh have DPL 3: 2Ah a 386
    // gate to IRETD in 32-bit code, 2Bh a 386 gate to the HLT at 1800h, 2Ch
    // a 286 gate to INC AX; IRET, 2Dh a 286 gate to the HLT; every other
    // gate has DPL 0. Each delivery from CPL 3 switches to the TSS's stack.
    auto to_r3 = [](Asm &a, uint16_t tr) {
        a.ax(tr); a.op({0x0f, 0x00, 0xd8});                                     // LTR AX
        a.op({0x6a, 0x6b, 0x68}); a.w(0x0d00); a.op({0x9c, 0x6a, 0x73, 0x68});  // PUSH 6Bh; PUSH 0D00h; PUSHF; PUSH 73h
        const size_t at = a.here();
        a.w(0); a.op({0xcf});                                                   // PUSH r3; IRET
        const uint16_t r3 = uint16_t(CODE + a.here());
        a.b[at] = uint8_t(r3); a.b[at + 1] = uint8_t(r3 >> 8);
    };
    auto r3 = [&](const char *label, std::function<void(Asm &)> body, int ending, int error, int soft = -1,
                  std::vector<std::pair<uint32_t, std::vector<uint8_t>>> tss = {},
                  std::vector<std::pair<unsigned, uint64_t>> descs = {}, uint16_t tr = 0x38) {
        std::vector<uint8_t> tail;
        uint32_t at = 0;
        if (!tss.empty()) { at = tss[0].first; tail = tss[0].second; }
        cases.push_back(Case{label, [=](Asm &a) { to_r3(a, tr); body(a); }, ending, error, {}, false, soft, at, tail,
                             descs});
    };
    const auto int2b = [](Asm &a) { a.op({0xcd, 0x2b}); };
    const auto int2e = [](Asm &a) { a.op({0xcd, 0x2e}); };
    r3("r3-hlt-gp", [](Asm &) {}, 13, 0);                                                     // HLT at CPL 3
    // A near CALL at CPL 3 to a target past CS's limit (73h, FFFFh): its push
    // writes the slot at 6Bh:0CFCh on the ring-3 stack, then #GP(0) on the
    // TSS's stack with the ESP of before the CALL in its frame (#1510). The
    // slot lies outside the frame, so the bytes each side wrote compare it.
    r3("r3-call-rel32-past", [](Asm &a) { a.op({0x66, 0xe8}); a.d(0x20000); }, 13, 0);      // CALL rel32 past FFFFh
    r3("r3-call-rm32-past", [](Asm &a) {                                                    // MOV EBX, 10000h; CALL EBX
        a.op({0x66, 0xbb}); a.d(0x10000); a.op({0x66, 0xff, 0xd3}); }, 13, 0);
    r3("r3-call-m32-past", [](Asm &a) {                                                     // PUSH 10000h; MOV BP, SP;
        a.op({0x66, 0x68}); a.d(0x10000); a.op({0x89, 0xe5, 0x66, 0xff, 0x56, 0x00}); }, 13, 0);  // CALL DWORD [BP]
    r3("r3-int-iretd", [](Asm &a) { a.op({0xcd, 0x2a, 0x43, 0xcd, 0x2b}); }, -1, -1, 0x2b);  // INT 2Ah; INC BX; INT 2Bh
    r3("r3-int-iret16", [](Asm &a) { a.op({0xcd, 0x2c, 0x43, 0xcd, 0x2d}); }, -1, -1, 0x2d); // INT 2Ch; INC BX; INT 2Dh
    r3("r3-int-dpl0", [](Asm &a) { a.op({0xcd, 0x20}); }, 13, 0x20 * 8 + 2);                  // the gate's DPL below CPL
    r3("r3-into-dpl0", [](Asm &a) { a.op({0xb0, 0x7f, 0x04, 0x01, 0xce}); }, 13, 4 * 8 + 2);  // INTO: gate 4's DPL 0
    r3("r3-int3-dpl0", [](Asm &a) { a.op({0xcc}); }, 13, 3 * 8 + 2);
    r3("r3-cli", [](Asm &a) { a.op({0xfa}); }, 13, 0);
    r3("r3-sti", [](Asm &a) { a.op({0xfb}); }, 13, 0);
    // POPF and POPFD of IOPL 3 and IF: neither changes at CPL 3 under IOPL
    // 0; then the image, by PUSHF.
    r3("r3-popf", [=](Asm &a) {
        a.op({0x68}); a.w(0x32d5); a.op({0x9d, 0x9c, 0x58});                    // PUSH 32D5h; POPF; PUSHF; POP AX
        a.op({0x66, 0x68}); a.d(0x00007ed5); a.op({0x66, 0x9d, 0x66, 0x9c, 0x66, 0x5b});  // POPFD; PUSHFD; POP EBX
        int2b(a);
    }, -1, -1, 0x2b);
    r3("r3-ds-null", [](Asm &a) { a.op({0xa1, 0x00, 0x00}); }, 13, 0);                      // MOV AX, [0]: DS nulled
    r3("r3-es-null-push", [=](Asm &a) { a.op({0x06, 0x58, 0x0f, 0xa0, 0x5b}); int2b(a); }, -1, -1, 0x2b);  // PUSH ES; POP AX; PUSH FS; POP BX
    r3("r3-ds-dpl0", [](Asm &a) { a.ax(0x10); a.op({0x8e, 0xd8}); }, 13, 0x10);
    r3("r3-ds-dpl3", [=](Asm &a) { a.ax(0x6b); a.op({0x8e, 0xd8, 0xa1, 0x00, 0x01}); int2b(a); }, -1, -1, 0x2b);
    r3("r3-ds-rpl0-dpl3", [=](Asm &a) { a.ax(0x68); a.op({0x8e, 0xc0}); int2b(a); }, -1, -1, 0x2b);  // max(CPL, RPL) = DPL
    r3("r3-ds-conforming", [=](Asm &a) { a.ax(0x60); a.op({0x8e, 0xe0}); int2b(a); }, -1, -1, 0x2b);  // conforming code, DPL 0
    r3("r3-ss-rpl0", [](Asm &a) { a.ax(0x68); a.op({0x8e, 0xd0}); }, 13, 0x68);
    r3("r3-ss-dpl0", [](Asm &a) { a.ax(0x13); a.op({0x8e, 0xd0}); }, 13, 0x10);
    r3("r3-lgdt", [](Asm &a) { a.op({0x0f, 0x01, 0x16}); a.w(0x2100); }, 13, 0);
    r3("r3-mov-cr0", [](Asm &a) { a.op({0x0f, 0x20, 0xc0}); }, 13, 0);
    r3("r3-ltr", [](Asm &a) { a.op({0x0f, 0x00, 0xd8}); }, 13, 0);
    r3("r3-lar-dpl0", [=](Asm &a) { a.op({0xbb, 0x10, 0x00, 0x0f, 0x02, 0xc3, 0x9c}); int2b(a); }, -1, -1, 0x2b);  // LAR: ZF clear
    r3("r3-verr-dpl3", [=](Asm &a) { a.op({0xbb, 0x6b, 0x00, 0x0f, 0x00, 0xe3, 0x9c}); int2b(a); }, -1, -1, 0x2b);
    // The I/O permission bitmap under IOPL 0. TSS 38h's base word (66h) is
    // 0 in the default image, so the bitmap is the TSS's own bytes: port
    // 60h's bit is in the word at 0Ch, clear; the IN runs and the HLT
    // faults. With TSS 38h's limit FFh and the bitmap at 68h: 60h's bit
    // clear, 61h's set (#GP(0)), a word IN at 67h whose second port's bit
    // is set, a port past the limit; a 286 TSS has no bitmap (#GP(0));
    // INS is not built.
    r3("r3-in-tss-word", [](Asm &a) { a.op({0xe4, 0x60}); }, 13, 0);
    {
        std::vector<uint8_t> map(2 + 0x80, 0x00);
        map[0] = 0x68;                                             // the base, 68h
        map[2 + 0x0c] = 0x02;                                      // port 61h
        map[2 + 0x0d] = 0x01;                                      // port 68h
        const std::vector<std::pair<unsigned, uint64_t>> big = {{7, desc(0x2500, 0xff, 0x89, false, false)}};
        const std::vector<std::pair<uint32_t, std::vector<uint8_t>>> at = {{0x2566, map}};
        r3("r3-in-allowed", [=](Asm &a) { a.op({0xe4, 0x60, 0xba, 0x62, 0x00, 0xec, 0x66, 0xed}); int2b(a); }, -1, -1, 0x2b,
           at, big);                                                                          // IN AL, 60h; IN AL, DX; IN EAX, DX (62h-65h)
        r3("r3-out-denied", [](Asm &a) { a.op({0xe6, 0x61}); }, 13, 0, -1, at, big);
        r3("r3-in-word-denied", [](Asm &a) { a.op({0xba, 0x67, 0x00, 0xed}); }, 13, 0, -1, at, big);  // IN AX, DX at 67h, 68h
        r3("r3-in-past-limit", [](Asm &a) { a.op({0xba, 0x00, 0x08, 0xec}); }, 13, 0, -1, at, big);   // port 800h: past FFh
        r3("r3-in-286-tss", [](Asm &a) { a.op({0xe4, 0x60}); }, 13, 0, -1, {}, {}, 0x50);
        // INS and OUTS through the bitmap (ES and DS 6Bh, DPL 3): INSB and
        // REP INSB from port 60h, OUTSD to 62h-65h; OUTSB to 61h; a REP INSW
        // at 67h whose count is 0, still checked, as Bochs checks once before
        // the REP.
        const auto es6b = [](Asm &a) { a.ax(0x6b); a.op({0x8e, 0xc0, 0x8e, 0xd8, 0x31, 0xff, 0x31, 0xf6}); };
        r3("r3-insb-allowed", [=](Asm &a) {
            es6b(a); a.op({0xba, 0x60, 0x00, 0x6c, 0xb9, 0x03, 0x00, 0xf3, 0x6c});  // MOV DX, 60h; INSB; MOV CX, 3; REP INSB
            a.op({0xb2, 0x62, 0x66, 0x6f}); int2b(a);                             // MOV DL, 62h; OUTSD
        }, -1, -1, 0x2b, at, big);
        r3("r3-outsb-denied", [=](Asm &a) { es6b(a); a.op({0xba, 0x61, 0x00, 0x6e}); }, 13, 0, -1, at, big);
        r3("r3-rep-insw-cx0-denied", [=](Asm &a) { es6b(a); a.op({0xba, 0x67, 0x00, 0x31, 0xc9, 0xf3, 0x6d}); }, 13, 0, -1,
           at, big);
        r3("r3-insb-286-tss", [=](Asm &a) { es6b(a); a.op({0xba, 0x60, 0x00, 0x6c}); }, 13, 0, -1, {}, {}, 0x50);
    }
    // IOPL 3 in the IRET's image: CLI, STI and IN at CPL 3 run.
    cases.push_back(Case{"r0-iret-iopl3", [=](Asm &a) {
        a.ax(0x38); a.op({0x0f, 0x00, 0xd8, 0x6a, 0x6b, 0x68}); a.w(0x0d00); a.op({0x68}); a.w(0x3002);
        a.op({0x6a, 0x73, 0x68});
        const size_t at = a.here();
        a.w(0); a.op({0xcf});
        const uint16_t to = uint16_t(CODE + a.here());
        a.b[at] = uint8_t(to); a.b[at + 1] = uint8_t(to >> 8);
        a.op({0xfa, 0xfb, 0xe4, 0x60, 0x9c}); int2b(a);                                        // CLI; STI; IN AL, 60h; PUSHF
    }, -1, -1, {}, false, 0x2b});
    r3("r3-286-tss", [](Asm &a) { a.op({0xcd, 0x2b}); }, -1, -1, 0x2b, {}, {}, 0x50);
    r3("r3-286-tss-iret16", [](Asm &a) { a.op({0xcd, 0x2c, 0x43, 0xcd, 0x2d}); }, -1, -1, 0x2d, {}, {}, 0x50);
    r3("r3-286-tss-gp", [](Asm &a) { a.op({0xfa}); }, 13, 0, -1, {}, {}, 0x50);
    // The TSS's stack: SS0 null, #TS(0); not present, #SS; DPL 3, #TS;
    // read-only, #TS; each fails again for its own delivery, then #DF's:
    // shutdown. ESP0 4 on the 16-bit SS: the pushes wrap within its limit.
    // A small limit: #SS(SS0).
    r3("r3-ss0-null", int2b, -2, -1, -1, {{0x2508, {0x00, 0x00}}});
    r3("r3-ss0-np", int2b, -2, -1, -1, {{0x2508, {0x28, 0x00}}});
    r3("r3-ss0-dpl3", int2b, -2, -1, -1, {{0x2508, {0x6b, 0x00}}});
    r3("r3-ss0-ro", int2b, -2, -1, -1, {{0x2508, {0x48, 0x00}}});
    r3("r3-ss0-wrap", int2b, -1, -1, 0x2b, {{0x2504, {0x04, 0x00, 0x00, 0x00}}});
    r3("r3-ss0-limit", int2b, -2, -1, -1, {{0x2504, {0x04, 0x00, 0x00, 0x00}}}, {{2, desc(0, 0x0fff, 0x93, false, false)}});
    r3("r3-ss0-big", int2b, -1, -1, 0x2b, {{0x2508, {0x20, 0x00}}});                        // a 32-bit SS0 (20h)
    // Deliveries from CPL 3 to DPL 1 and 2 (gate 2Eh, a 386 gate at DPL 3 to
    // 78h:1800h, code at that DPL), on the TSS's stack for that DPL (80h,
    // data at that DPL): a 386 TSS's ESPn and SSn at 8n + 4 and 8n + 8, a
    // 286 TSS's SPn and SSn at 4n + 2 and 4n + 4. The HLT there is #GP(0),
    // delivered to CPL 0 on SS0.
    for (unsigned dpl : {1u, 2u})
        for (uint16_t tr : {uint16_t(0x38), uint16_t(0x50)}) {
            static const char *labels[2][2] = {{"r3-int-dpl1-386-tss", "r3-int-dpl1-286-tss"},
                                               {"r3-int-dpl2-386-tss", "r3-int-dpl2-286-tss"}};
            const uint8_t ss = uint8_t(0x80 | dpl);
            const bool t386 = tr == 0x38;
            const uint32_t at = t386 ? 0x2500 + 8 * dpl + 4 : 0x2580 + 4 * dpl + 2;
            std::vector<uint8_t> tail = t386 ? std::vector<uint8_t>{0x00, 0x0c, 0x00, 0x00, ss, 0x00}
                                             : std::vector<uint8_t>{0x00, 0x0c, ss, 0x00};
            cases.push_back(Case{labels[dpl - 1][t386 ? 0 : 1], [=](Asm &a) { to_r3(a, tr); int2e(a); }, 13, 0,
                                 {{0x2e, gate(0x78, 0x1800, 0xee)}}, false, -1, at, tail,
                                 {{15, desc(0, 0xffff, uint8_t(0x9b | dpl << 5), false, false)},
                                  {16, desc(0, 0xffff, uint8_t(0x93 | dpl << 5), false, false)}}});
        }
    // A ring-3 far CALL and RETF at CPL 3; a far JMP to conforming code at
    // DPL 0, where CPL stays 3; a JMP to DPL 0 nonconforming code, #GP.
    r3("r3-callf", [=](Asm &a) { a.op({0x31, 0xc0, 0x9a}); a.w(0x1900); a.w(0x73); int2b(a); }, -1, -1, 0x2b);
    r3("r3-jmpf-conforming", [=](Asm &a) {
        const size_t at = a.here();
        a.op({0xea}); a.w(0); a.w(0x63);
        const uint16_t to = uint16_t(CODE + a.here());
        a.b[at + 1] = uint8_t(to); a.b[at + 2] = uint8_t(to >> 8);
        a.op({0x8c, 0xc8}); int2b(a);                                                       // MOV AX, CS
    }, -1, -1, 0x2b);
    r3("r3-jmpf-dpl0", [](Asm &a) { a.op({0xea}); a.w(0x1800); a.w(0x08); }, 13, 0x08);
    r3("r3-iret-same", [=](Asm &a) {                                                        // IRET to CPL 3 of IF and IOPL
        const size_t at = a.here();
        a.op({0x68}); a.w(0x3200); a.op({0x6a, 0x73, 0x68}); a.w(0); a.op({0xcf});           // PUSH 3200h; PUSH 73h; PUSH next; IRET
        const uint16_t to = uint16_t(CODE + a.here());
        a.b[at + 6] = uint8_t(to); a.b[at + 7] = uint8_t(to >> 8);
        a.op({0x9c}); int2b(a);
    }, -1, -1, 0x2b);
    // From CPL 0: IRET to CPL 3 with a bad SS (RPL 0, #GP(68h); not
    // present at DPL 3, #SS(28h)), IRETD to CPL 3, RETF to CPL 3 (not
    // built), and an IRET whose CS has RPL below CPL from CPL 3.
    auto iret_frame = [](Asm &a, uint16_t ss, uint16_t cs, bool d32) {
        if (d32) {
            a.op({0x66, 0x68}); a.d(ss); a.op({0x66, 0x68}); a.d(0x0d00); a.op({0x66, 0x9c, 0x66, 0x68}); a.d(cs);
            const size_t at = a.here();
            a.op({0x66, 0x68}); a.d(0); a.op({0x66, 0xcf});
            const uint32_t to = CODE + uint32_t(a.here());
            for (int i = 0; i < 4; ++i) a.b[at + 2 + i] = uint8_t(to >> (8 * i));
        } else {
            a.op({0x68}); a.w(ss); a.op({0x68}); a.w(0x0d00); a.op({0x9c, 0x68}); a.w(cs);
            const size_t at = a.here();
            a.op({0x68}); a.w(0); a.op({0xcf});
            const uint16_t to = uint16_t(CODE + a.here());
            a.b[at + 1] = uint8_t(to); a.b[at + 2] = uint8_t(to >> 8);
        }
    };
    cases.push_back(Case{"r0-iret-ss-rpl", [=](Asm &a) { iret_frame(a, 0x68, 0x73, false); }, 13, 0x68, {}, false});
    cases.push_back(Case{"r0-iret-ss-np", [=](Asm &a) { iret_frame(a, 0x2b, 0x73, false); }, 12, 0x28, {}, false, -1, 0, {},
                         {{5, desc(0, 0xffff, 0x73, false, false)}}});
    cases.push_back(Case{"r0-iretd-r3", [=](Asm &a) { a.ax(0x38); a.op({0x0f, 0x00, 0xd8}); iret_frame(a, 0x6b, 0x73, true);
                                                       int2b(a); }, -1, -1, {}, false, 0x2b});
    cases.push_back(Case{"r0-iret-cs-dpl-r3", [=](Asm &a) { iret_frame(a, 0x6b, 0x5b, false); }, 13, 0x58, {}, false});
    cases.push_back(Case{"r0-iret-cs-np-r3", [=](Asm &a) { iret_frame(a, 0x6b, 0x5b, false); }, 11, 0x58, {}, false, -1, 0,
                         {}, {{11, desc(0, 0xffff, 0x7b, false, false)}}});
    // RETF to CPL 3 (return_protected): SS 6Bh and SP 0D00h past the
    // return address (and imm16), the 16- and 32-bit forms; a null SS, #GP(0);
    // SS's RPL not the new CPL, #GP(68h); SS not present, #SS(28h); DS (10h,
    // DPL 0) nulled, so a read through it at CPL 3 is #GP(0); a 16-bit
    // frame past the stack's 64 KiB top, #SS(0).
    auto retf_frame = [](Asm &a, uint16_t ss, uint16_t cs, bool d32, uint16_t imm, uint16_t sp = 0x0d00) {
        if (d32) {
            a.op({0x66, 0x68}); a.d(ss); a.op({0x66, 0x68}); a.d(sp);
            for (unsigned k = 0; k < imm / 4u; ++k) { a.op({0x66, 0x68}); a.d(0x5a5a0000u + k); }
            a.op({0x66, 0x68}); a.d(cs);
            const size_t at = a.here();
            a.op({0x66, 0x68}); a.d(0);
            if (imm) { a.op({0x66, 0xca}); a.w(imm); } else { a.op({0x66, 0xcb}); }
            const uint32_t to = CODE + uint32_t(a.here());
            for (int i = 0; i < 4; ++i) a.b[at + 2 + i] = uint8_t(to >> (8 * i));
        } else {
            a.op({0x68}); a.w(ss); a.op({0x68}); a.w(sp);
            for (unsigned k = 0; k < imm / 2u; ++k) { a.op({0x68}); a.w(uint16_t(0x5a00 + k)); }
            a.op({0x68}); a.w(cs);
            const size_t at = a.here();
            a.op({0x68}); a.w(0);
            if (imm) { a.op({0xca}); a.w(imm); } else { a.op({0xcb}); }
            const uint16_t to = uint16_t(CODE + a.here());
            a.b[at + 1] = uint8_t(to); a.b[at + 2] = uint8_t(to >> 8);
        }
    };
    const auto ltr38 = [](Asm &a) { a.ax(0x38); a.op({0x0f, 0x00, 0xd8}); };
    cases.push_back(Case{"r0-retf-r3", [=](Asm &a) { ltr38(a); retf_frame(a, 0x6b, 0x73, false, 0); int2b(a); },
                         -1, -1, {}, false, 0x2b});
    cases.push_back(Case{"r0-retf-r3-imm", [=](Asm &a) { ltr38(a); retf_frame(a, 0x6b, 0x73, false, 6); a.op({0x9c});
                                                         int2b(a); }, -1, -1, {}, false, 0x2b});
    cases.push_back(Case{"r0-retfd-r3", [=](Asm &a) { ltr38(a); retf_frame(a, 0x6b, 0x73, true, 0); int2b(a); },
                         -1, -1, {}, false, 0x2b});
    cases.push_back(Case{"r0-retfd-r3-imm", [=](Asm &a) { ltr38(a); retf_frame(a, 0x6b, 0x73, true, 8); int2b(a); },
                         -1, -1, {}, false, 0x2b});
    cases.push_back(Case{"r0-retf-r3-ss-null", [=](Asm &a) { retf_frame(a, 0x03, 0x73, false, 0); }, 13, 0, {}, false});
    cases.push_back(Case{"r0-retf-r3-ss-rpl", [=](Asm &a) { retf_frame(a, 0x68, 0x73, false, 2); }, 13, 0x68, {}, false});
    cases.push_back(Case{"r0-retf-r3-ss-np", [=](Asm &a) { retf_frame(a, 0x2b, 0x73, false, 0); }, 12, 0x28, {}, false, -1,
                         0, {}, {{5, desc(0, 0xffff, 0x73, false, false)}}});
    cases.push_back(Case{"r0-retf-r3-ds-null", [=](Asm &a) {
        ltr38(a); a.ax(0x6b); a.op({0x8e, 0xc0});                               // ES 6Bh (DPL 3, kept)
        retf_frame(a, 0x6b, 0x73, false, 0); a.op({0x26, 0xa1, 0x00, 0x01, 0xa1, 0x00, 0x00});  // MOV AX, ES:[100h]; MOV AX, [0]
    }, 13, 0, {}, false});
    cases.push_back(Case{"r0-retf-r3-wrap", [=](Asm &a) {
        a.op({0xbc}); a.w(0x0008); retf_frame(a, 0x6b, 0x73, false, 4);           // RETF 4 at SP FFFCh: SS's slot at 10006h
    }, 12, 0, {}, false});
    r3("r3-retf-outer-rpl", [](Asm &a) { a.op({0x6a, 0x6b, 0x68, 0x00, 0x0d, 0x6a, 0x08, 0x6a, 0x00, 0xcb}); }, 13, 0x08);
    // Far CALL through a call gate (call_gate), the gate at 88h (index 17):
    // from CPL 3 to CPL 0 on the TSS's stack (SS0 10h, ESP0 0E00h), 286 and
    // 386 gates with 0 and more parameters, to 16- and 32-bit code, and the
    // RETF back to CPL 3; to DPL 1; on a 32-bit SS0 and a 286 TSS; to the
    // same privilege, from CPL 3 through a gate to conforming code and from
    // CPL 0. The subroutines at 1900h (INC AX; RETF), 1930h (16-bit: the
    // two word parameters into CX and DX; RETF 4), 1940h (32-bit: INC EAX;
    // EBX from ESP; RETF), 1948h (32-bit: the first and third dword
    // parameters into ECX and EDX; RETF 12), 1960h (16-bit: RETFD 4), 1968h
    // (32-bit: a 16-bit RETF 4) and 1970h (32-bit: RETF 124). Then every fault on the way: the gate's DPL
    // below CPL or RPL, #GP(88h); not present, #NP(88h); its CS null,
    // #GP(0), data, #GP(10h), not present, #NP(58h), DPL above CPL,
    // #GP(70h); through a gate to DPL 1 (79h) whose SS1 is null, #TS(0),
    // not present, #SS(28h), RPL 3, #TS(68h), DPL 0, #TS(48h), or whose
    // stack is past its limit, #SS(80h);
    // a parameter past the old stack's top, #SS(0); the gate's offset past
    // its CS's limit, #GP(0), after the pushes, as Bochs checks it.
    auto cgate = [](uint16_t sel, uint32_t off, uint8_t type, uint8_t dpl, uint8_t count, bool present = true) {
        return (off & 0xffff) | uint64_t(sel) << 16 | uint64_t(count & 0x1f) << 32
             | uint64_t((present ? 0x80 : 0) | dpl << 5 | type) << 40 | uint64_t(off >> 16) << 48;
    };
    const auto callg = [](Asm &a) { a.op({0x9a, 0x00, 0x00, 0x8b, 0x00}); };              // CALL 8Bh:0
    const auto call0 = [](Asm &a) { a.op({0x9a, 0x00, 0x00, 0x88, 0x00}); };              // CALL 88h:0
    auto r3g = [&](const char *label, uint64_t g, std::function<void(Asm &)> before, int ending, int error,
                   std::vector<std::pair<uint32_t, std::vector<uint8_t>>> tss = {},
                   std::vector<std::pair<unsigned, uint64_t>> descs = {}, uint16_t tr = 0x38) {
        descs.push_back({17, g});
        r3(label, [=](Asm &a) { a.op({0x31, 0xc0}); before(a); callg(a); a.op({0x9c}); int2b(a); }, ending, error,
           ending == -1 ? 0x2b : -1, tss, descs, tr);
    };
    const auto none = [](Asm &) {};
    const auto push16x2 = [](Asm &a) { a.op({0x68, 0x11, 0x11, 0x68, 0x22, 0x22}); };
    const auto push32x3 = [](Asm &a) {
        for (uint32_t v : {0x11111111u, 0x22222222u, 0x33333333u}) { a.op({0x66, 0x68}); a.d(v); }
    };
    r3g("r3-cg16-n0", cgate(0x08, 0x1900, 4, 3, 0), none, -1, -1);
    r3g("r3-cg16-n2", cgate(0x08, 0x1930, 4, 3, 2), push16x2, -1, -1);
    r3g("r3-cg32-n0", cgate(0x18, 0x1940, 12, 3, 0), none, -1, -1);
    // A 386 gate from a 16-bit stack whose ESP has a high half: it pushes SP.
    r3g("r3-cg32-sp16", cgate(0x18, 0x1940, 12, 3, 0), [](Asm &a) { a.op({0x66, 0x81, 0xcc}); a.d(0x12340000); },
        -1, -1);
    r3g("r3-cg32-n3", cgate(0x18, 0x1948, 12, 3, 3), push32x3, -1, -1);
    // A count of 0 at SP 0: no parameter is read (the slot below would
    // wrap the 16-bit stack, #SS(0)) or written.
    r3g("r3-cg16-n0-sp0", cgate(0x08, 0x1900, 4, 3, 0), [](Asm &a) { a.op({0xbc, 0x00, 0x00}); }, -1, -1);
    r3g("r3-cg32-n0-sp0", cgate(0x18, 0x1940, 12, 3, 0), [](Asm &a) { a.op({0xbc, 0x00, 0x00}); }, -1, -1);
    r3g("r3-cg32-n31", cgate(0x18, 0x1970, 12, 3, 31), none, -1, -1);                    // 31 dwords; RETF 124
    r3g("r3-cg32-to16", cgate(0x08, 0x1960, 12, 3, 1), [](Asm &a) { a.op({0x66, 0x68}); a.d(0x44443333); }, -1, -1);
    r3g("r3-cg16-to32", cgate(0x18, 0x1968, 4, 3, 2), push16x2, -1, -1);
    r3g("r3-cg32-ss32", cgate(0x18, 0x1948, 12, 3, 3), push32x3, -1, -1, {{0x2508, {0x20, 0x00}}});
    r3g("r3-cg16-286tss", cgate(0x08, 0x1930, 4, 3, 2), push16x2, -1, -1, {}, {}, 0x50);
    r3g("r3-cg32-286tss", cgate(0x18, 0x1948, 12, 3, 3), push32x3, -1, -1, {}, {}, 0x50);
    r3g("r3-cg16-dpl1", cgate(0x79, 0x1900, 4, 3, 0), none, -1, -1, {{0x250c, {0x00, 0x0c, 0x00, 0x00, 0x81, 0x00}}},
        {{15, desc(0, 0xffff, 0xbb, false, false)}, {16, desc(0, 0xffff, 0xb3, false, false)}});
    r3g("r3-cg16-conforming", cgate(0x60, 0x1900, 4, 3, 2), none, -1, -1);              // same privilege: no stack switch
    r3g("r3-cg-dpl0", cgate(0x08, 0x1900, 4, 0, 0), none, 13, 0x88);
    r3g("r3-cg-np", cgate(0x08, 0x1900, 4, 3, 0, false), none, 11, 0x88);
    r3g("r3-cg-cs-null", cgate(0x00, 0x1900, 4, 3, 0), none, 13, 0);
    r3g("r3-cg-cs-data", cgate(0x10, 0x1900, 4, 3, 0), none, 13, 0x10);
    r3g("r3-cg-cs-np", cgate(0x58, 0x1900, 4, 3, 0), none, 11, 0x58);
    // SS1 and ESP1 in the 386 TSS (ESP1 0C00h, or 4), code at DPL 1 (78h).
    auto ss1 = [](uint8_t sel, uint8_t esp) {
        return std::vector<std::pair<uint32_t, std::vector<uint8_t>>>{{0x250c, {esp, uint8_t(esp ? 0 : 0x0c), 0, 0, sel, 0}}};
    };
    const uint64_t dpl1_code = desc(0, 0xffff, 0xbb, false, false);
    r3g("r3-cg-ss1-null", cgate(0x79, 0x1900, 4, 3, 0), none, 10, 0, ss1(0x00, 0), {{15, dpl1_code}});
    r3g("r3-cg-ss1-np", cgate(0x79, 0x1900, 4, 3, 0), none, 12, 0x28, ss1(0x29, 0),
        {{15, dpl1_code}, {5, desc(0, 0xffff, 0x33, false, false)}});
    r3g("r3-cg-ss1-rpl3", cgate(0x79, 0x1900, 4, 3, 0), none, 10, 0x68, ss1(0x6b, 0), {{15, dpl1_code}});
    r3g("r3-cg-ss1-dpl0", cgate(0x79, 0x1900, 4, 3, 0), none, 10, 0x48, ss1(0x49, 0), {{15, dpl1_code}});
    r3g("r3-cg-ss1-limit", cgate(0x79, 0x1900, 4, 3, 0), none, 12, 0x80, ss1(0x81, 4),
        {{15, dpl1_code}, {16, desc(0, 0x0fff, 0xb3, false, false)}});
    r3g("r3-cg-ss0-null", cgate(0x08, 0x1900, 4, 3, 0), none, -2, -1, {{0x2508, {0x00, 0x00}}});  // #TS, then its own
    r3g("r3-cg-param-ss", cgate(0x08, 0x1900, 4, 3, 8), [](Asm &a) { a.op({0xbc, 0xfa, 0xff}); }, 12, 0);  // SP FFFAh
    r3g("r3-cg-off-past", cgate(0x40, 0x2000, 4, 3, 1), none, 13, 0);
    cases.push_back(Case{"r0-cg-rpl", [=](Asm &a) { callg(a); }, 13, 0x88, {}, false, -1, 0, {},
                         {{17, cgate(0x08, 0x1900, 4, 0, 0)}}});
    cases.push_back(Case{"r0-cg-cs-dpl3", [=](Asm &a) { call0(a); }, 13, 0x70, {}, false, -1, 0, {},
                         {{17, cgate(0x70, 0x1900, 4, 0, 0)}}});
    cases.push_back(Case{"r0-cg32-same", [=](Asm &a) { a.op({0x66, 0x68}); a.d(0x77777777); call0(a); a.op({0x9c}); },
                         -1, -1, {}, false, -1, 0, {}, {{17, cgate(0x08, 0x1960, 12, 0, 1)}}});
    // SP 2: the gate's pushes wrap, as PUSH does, but the RETF's read of CS
    // at 10000h does not, #SS(0).
    cases.push_back(Case{"r0-cg16-same-wrap", [=](Asm &a) { a.op({0xbc, 0x02, 0x00}); call0(a); a.op({0x9c}); },
                         12, 0, {}, false, -1, 0, {}, {{17, cgate(0x08, 0x1900, 4, 0, 3)}}});
    cases.push_back(Case{"r0-cg-same-off-past", [=](Asm &a) { call0(a); }, 13, 0, {}, false, -1, 0, {},
                         {{17, cgate(0x40, 0x2000, 4, 0, 0)}}});
    cases.push_back(Case{"r0-cgm32-same", [=](Asm &a) {                                  // CALL FAR [1928h] (88h:0)
        a.op({0xff, 0x1e}); a.w(0x1928); a.op({0x9c});
    }, -1, -1, {}, false, -1, 0, {}, {{17, cgate(0x18, 0x1940, 12, 0, 0)}}});
    // The debug registers: MOV to and from each, DR4 and DR5 as DR6 and DR7,
    // DR6's and DR7's fixed bits; DR7.GD, whose next MOV DRn (read or
    // write, at CPL 0 or 3) raises #DB, a fault whose image has RF as it is
    // (set after an IRETD that set it: db_rf_rule), with DR6.BD set and GD
    // cleared; at CPL 3 without GD, #GP(0); in real mode, as at CPL 0.
    auto drs = [](Asm &a) {
        a.op({0x66, 0xb8}); a.d(0x12345678); a.op({0x0f, 0x23, 0xc0});               // MOV EAX, 12345678h; MOV DR0, EAX
        a.op({0x66, 0xbb}); a.d(0x9abcdef0); a.op({0x0f, 0x23, 0xcb});               // MOV EBX, ...; MOV DR1, EBX
        a.op({0x66, 0xb9}); a.d(0x00000001); a.op({0x0f, 0x23, 0xd1});               // DR2, ECX
        a.op({0x66, 0xba}); a.d(0xfffffffc); a.op({0x0f, 0x23, 0xda});               // DR3, EDX
        a.op({0x66, 0x83, 0xc8, 0xff, 0x0f, 0x23, 0xf0, 0x0f, 0x21, 0xf6});         // OR EAX, -1; MOV DR6, EAX; MOV ESI, DR6
        a.op({0x66, 0x31, 0xc0, 0x0f, 0x23, 0xe0, 0x0f, 0x21, 0xe7});               // XOR EAX, EAX; MOV DR4, EAX; MOV EDI, DR4
        a.op({0x0f, 0x23, 0xf8, 0x0f, 0x21, 0xed});                                 // MOV DR7, EAX; MOV EBP, DR5
        // DR5 (DR7): every bit but GD and the enables, so nothing is armed.
        a.op({0x66, 0xb8}); a.d(0xffffdf00); a.op({0x0f, 0x23, 0xe8, 0x0f, 0x21, 0xfb});  // MOV DR5, EAX; MOV EBX, DR7
        a.op({0x0f, 0x21, 0xc0, 0x0f, 0x21, 0xc9, 0x0f, 0x21, 0xd2, 0x0f, 0x21, 0xdc});  // EAX, ECX, EDX, ESP from DR0-DR3
        a.op({0x66, 0xbc}); a.d(0x0f00);                                             // MOV ESP, 0F00h
    };
    cases.push_back(Case{"dr-moves", drs, -1, -1, {}, false});
    cases.push_back(Case{"dr6-bits", [](Asm &a) {                                    // DR6 keeps bits 15-12 and 3-0 only
        a.op({0x66, 0xb8}); a.d(0x5a5aa5a5); a.op({0x0f, 0x23, 0xf0, 0x0f, 0x21, 0xf3});  // MOV DR6, EAX; MOV EBX, DR6
        a.op({0x66, 0xb8}); a.d(0xa5a55a5a); a.op({0x0f, 0x23, 0xf0, 0x0f, 0x21, 0xf1});  // MOV DR6, EAX; MOV ECX, DR6
    }, -1, -1, {}, false});
    cases.push_back(Case{"real-dr-moves", drs, -1, -1, {}, true});
    auto gd = [](Asm &a) { a.op({0x66, 0xb8}); a.d(0x00002000); a.op({0x0f, 0x23, 0xf8}); };  // MOV DR7, 2000h (GD)
    cases.push_back(Case{"dr-gd-read", [=](Asm &a) { gd(a); a.op({0x0f, 0x21, 0xc3}); }, 1, -1, {}, false});
    cases.push_back(Case{"dr-gd-write", [=](Asm &a) { gd(a); a.op({0x0f, 0x23, 0xf8}); }, 1, -1, {}, false});
    cases.push_back(Case{"real-dr-gd", [=](Asm &a) { gd(a); a.op({0x0f, 0x21, 0xf0}); }, 1, -1, {}, true});
    cases.push_back(Case{"dr-gd-lock", [=](Asm &a) { gd(a); a.op({0xf0, 0x0f, 0x21, 0xc3}); }, 6, -1, {}, false});
    cases.push_back(Case{"dr-gd-rf", [=](Asm &a) {                                    // IRETD with RF set, then the #DB (RF set)
        gd(a); a.op({0x66, 0x9c, 0x89, 0xe5, 0x66, 0x81, 0x4e, 0x00}); a.d(0x10000);   // PUSHFD; OR dword [BP], RF
        a.op({0x66, 0x6a, 0x08});                                                      // PUSH dword 08h
        const size_t at = a.here();
        a.op({0x66, 0x68}); a.d(0); a.op({0x66, 0xcf});                                // PUSH next; IRETD
        const uint32_t to = CODE + uint32_t(a.here());
        for (int i = 0; i < 4; ++i) a.b[at + 2 + i] = uint8_t(to >> (8 * i));
        a.op({0x0f, 0x21, 0xc3});
    }, 1, -1, {}, false});
    r3("r3-mov-dr7", [](Asm &a) { a.op({0x0f, 0x21, 0xf8}); }, 13, 0);
    r3("r3-mov-dr0-write", [](Asm &a) { a.op({0x0f, 0x23, 0xc0}); }, 13, 0);
    cases.push_back(Case{"r3-dr-gd", [=](Asm &a) { gd(a); to_r3(a, 0x38); a.op({0x0f, 0x21, 0xf0}); }, 1, -1, {}, false});
    r3("r3-iret-rpl-below", [](Asm &a) { a.op({0x9c, 0x6a, 0x08, 0x6a, 0x00, 0xcf}); }, 13, 0x08);  // IRET to CS 08h

    // V86 mode (Phase 5's slice 3). Each case loads TR (38h, a 386 TSS with
    // SS0 10h and ESP0 0E00h, or 50h, a 286 one), then IRETDs from CPL 0 to
    // V86 mode at 0100:IP, the code after the IRETD (CS's base is CODE),
    // with SS 00C0h and ESP 0100h (linear 0D00h), ES 0300h, DS 0200h, FS
    // 0400h, GS 0500h and IOPL iopl, and runs its body there at CPL 3. The
    // HLT after it is #GP(0), delivered from V86 mode on the TSS's stack to
    // the HLT at 08h:1800h. INT 2Bh (a DPL-3 gate to that HLT) ends a case at
    // IOPL 3; INT 2Ah (DPL 3, to an IRETD in 32-bit code) returns to V86
    // mode. A V86 delivery pushes GS, FS, DS and ES before SS, ESP, EFLAGS
    // (VM set), CS and EIP, and nulls the four.
    auto to_v86 = [](Asm &a, uint16_t tr, unsigned iopl, uint32_t esp) {
        a.ax(tr); a.op({0x0f, 0x00, 0xd8});                                         // LTR AX
        for (uint32_t v : {0x0500u, 0x0400u, 0x0200u, 0x0300u, 0x00c0u, esp, 0x00020002u | iopl << 12, 0x0100u}) {
            a.op({0x66, 0x68}); a.d(v);                                             // PUSH dword v
        }
        const size_t at = a.here();
        a.op({0x66, 0x68}); a.d(0); a.op({0x66, 0xcf});                             // PUSH dword IP; IRETD
        const uint32_t ip = uint32_t(a.here());
        for (int i = 0; i < 4; ++i) a.b[at + 2 + i] = uint8_t(ip >> (8 * i));
    };
    auto v86 = [&](const char *label, std::function<void(Asm &)> body, int ending, int error, unsigned iopl,
                   int soft = -1, std::vector<std::pair<unsigned, uint64_t>> gates = {},
                   std::vector<std::pair<uint32_t, std::vector<uint8_t>>> tss = {},
                   std::vector<std::pair<unsigned, uint64_t>> descs = {}, uint16_t tr = 0x38, uint32_t esp = 0x0100) {
        std::vector<uint8_t> tail;
        uint32_t at = 0;
        if (!tss.empty()) { at = tss[0].first; tail = tss[0].second; }
        cases.push_back(Case{label, [=](Asm &a) { to_v86(a, tr, iopl, esp); body(a); }, ending, error, gates, false, soft,
                             at, tail, descs});
    };
    // The IP of the code after the bytes a body has laid down so far: CS's
    // base is CODE, so IP is the offset in the case's bytes.
    auto ip_here = [](Asm &a, unsigned more) { return uint16_t(a.here() + more); };
    const auto v86_none = [](Asm &) {};
    v86("v86-hlt", v86_none, 13, 0, 0);                                            // HLT: #GP(0), CPL 3
    v86("v86-hlt-iopl3", v86_none, 13, 0, 3);
    v86("v86-int-iretd", [=](Asm &a) { a.op({0xcd, 0x2a, 0x43, 0xcd, 0x2a, 0x43}); int2b(a); }, -1, -1, 3, 0x2b);
    v86("v86-int-iopl0", [](Asm &a) { a.op({0xcd, 0x2a}); }, 13, 0, 0);            // INT n below IOPL 3
    v86("v86-int-dpl0", [](Asm &a) { a.op({0xcd, 0x20}); }, 13, 0x20 * 8 + 2, 3);  // the gate's DPL below 3
    v86("v86-int3-dpl0", [](Asm &a) { a.op({0xcc}); }, 13, 3 * 8 + 2, 0);          // INT3: not IOPL-sensitive
    v86("v86-int3-iopl0", [](Asm &a) { a.op({0xcc, 0x43}); }, 13, 0, 0, -1, {{3, gate(0x18, 0x1820, 0xee)}});
    v86("v86-into-iopl0", [](Asm &a) { a.op({0xb0, 0x7f, 0x04, 0x01, 0xce, 0x43}); }, 13, 0, 0, -1,
        {{4, gate(0x18, 0x1820, 0xee)}});
    v86("v86-int-286-gate", [](Asm &a) { a.op({0xcd, 0x2d}); }, -1, -1, 3, 0x2d);    // word pushes
    v86("v86-int-trap-gate", [](Asm &a) { a.op({0xfb, 0xcd, 0x2e}); }, -1, -1, 3, 0x2e, {{0x2e, gate(0x08, 0x1800, 0xef)}});
    v86("v86-int-conforming", [](Asm &a) { a.op({0xcd, 0x2e}); }, 13, 0x60, 3, -1, {{0x2e, gate(0x60, 0x1800, 0xee)}});
    v86("v86-int-cs-dpl3", [](Asm &a) { a.op({0xcd, 0x2e}); }, 13, 0x70, 3, -1, {{0x2e, gate(0x70, 0x1800, 0xee)}});
    v86("v86-int-cs-dpl1", [](Asm &a) { a.op({0xcd, 0x2e}); }, 13, 0x78, 3, -1, {{0x2e, gate(0x78, 0x1800, 0xee)}}, {},
        {{15, desc(0, 0xffff, 0xbb, false, false)}});
    v86("v86-int-cs-np", [](Asm &a) { a.op({0xcd, 0x2e}); }, 11, 0x58, 3, -1, {{0x2e, gate(0x58, 0x1800, 0xee)}});
    // A conforming or DPL-3 CS is #GP(selector) before the TSS's stack is
    // read: for DPL 3 the slot it would read is past TR's limit (13h),
    // #TS(38h); for conforming code at DPL 0 (TR's limit 7) the #GP's own
    // delivery reads that slot, so both sides shut down.
    v86("v86-int-conforming-small-tss", [](Asm &a) { a.op({0xcd, 0x2e}); }, -2, -1, 3, -1,
        {{0x2e, gate(0x60, 0x1800, 0xee)}}, {}, {{7, desc(0x2500, 0x07, 0x89, false, false)}});
    v86("v86-int-cs-dpl3-small-tss", [](Asm &a) { a.op({0xcd, 0x2e}); }, 13, 0x70, 3, -1,
        {{0x2e, gate(0x70, 0x1800, 0xee)}}, {}, {{7, desc(0x2500, 0x13, 0x89, false, false)}});
    v86("v86-int-ss0-np", int2b, -2, -1, 3, -1, {}, {{0x2508, {0x28, 0x00}}});
    v86("v86-int-286-tss", int2b, -1, -1, 3, 0x2b, {}, {}, {}, 0x50);
    v86("v86-int-ss0-big", [](Asm &a) { a.op({0xcd, 0x2a, 0x43, 0xcd, 0x2d}); }, -1, -1, 3, 0x2d, {}, {{0x2508, {0x20, 0x00}}});
    v86("v86-esp-high", [=](Asm &a) { a.op({0x50, 0x5b}); int2b(a); }, -1, -1, 3, 0x2b, {}, {}, {}, 0x38, 0x12340100);
    // The IOPL-sensitive forms below IOPL 3: #GP(0) before any operand, as
    // the 386's microcode tests IOPL first; POPF at SP FFFFh too, where
    // Bochs pops first (#SS(0)) and the v86-iopl rule lets the #GP stand.
    for (auto [label, bytes] : std::initializer_list<std::pair<const char *, std::vector<uint8_t>>>{
             {"v86-cli-iopl0", {0xfa}}, {"v86-sti-iopl0", {0xfb}}, {"v86-pushf-iopl0", {0x9c}},
             {"v86-pushfd-iopl0", {0x66, 0x9c}}, {"v86-popf-iopl0", {0x9d}}, {"v86-popfd-iopl0", {0x66, 0x9d}},
             {"v86-iret-iopl0", {0xcf}}, {"v86-iretd-iopl0", {0x66, 0xcf}}, {"v86-pushf-sp1-iopl0", {0xbc, 0x01, 0x00, 0x9c}},
             {"v86-hlt-iopl1", {0xf4}}})
        v86(label, [bytes = bytes](Asm &a) { a.b.insert(a.b.end(), bytes.begin(), bytes.end()); }, 13, 0,
            std::string(label) == "v86-hlt-iopl1" ? 1 : 0);
    v86("v86-popf-ss-iopl0", [](Asm &a) { a.op({0xbc, 0xff, 0xff, 0x9d}); }, 13, 0, 0);
    v86("v86-popfd-ss-iopl2", [](Asm &a) { a.op({0xbc, 0xfe, 0xff, 0x66, 0x9d}); }, 13, 0, 2);
    // LOCK below IOPL 3: #GP(0), as the 386 manual has it (Bochs runs the
    // instruction; the lockstep's v86-iopl rule lets the RTL's #GP stand).
    // At IOPL 3 the locked ADD runs.
    v86("v86-lock-iopl0", [](Asm &a) { a.op({0xb8, 0x00, 0x07, 0x8e, 0xc0, 0xf0, 0x26, 0x01, 0x07, 0x63, 0xc0}); }, 13, 0, 0);
    v86("v86-lock-iopl3", [=](Asm &a) { a.op({0xb8, 0x00, 0x07, 0x8e, 0xc0, 0xf0, 0x26, 0x01, 0x07}); int2b(a); }, -1, -1,
        3, 0x2b);
    v86("v86-lock-ud-iopl0", [](Asm &a) { a.op({0xf0, 0x40}); }, 6, -1, 0);       // an invalid LOCK: #UD first
    // At IOPL 3: CLI, STI, PUSHF and POPF of IOPL 0 and NT (IOPL stays 3),
    // POPFD of VM clear, RF set and IOPL 0 (VM and IOPL stay), PUSHFD.
    v86("v86-flags-iopl3", [=](Asm &a) {
        a.op({0xfa, 0xfb, 0x9c, 0x58, 0x68, 0xd5, 0x42, 0x9d, 0x9c, 0x5b});         // CLI; STI; PUSHF; POP AX; PUSH 42D5h; POPF; PUSHF; POP BX
        a.op({0x66, 0x68}); a.d(0x00010ad7); a.op({0x66, 0x9d, 0x66, 0x9c, 0x66, 0x59});  // PUSH dword 10AD7h; POPFD; PUSHFD; POP ECX
        a.op({0xfb}); int2b(a);
    }, -1, -1, 3, 0x2b);
    // IRET within V86 mode at IOPL 3, then IRETD of IF, DF and NT with VM
    // clear and IOPL 0 in the image (both stay), then an IRETD to an EIP past
    // FFFFh, whose next fetch is #GP(0) (Bochs checks no limit there).
    v86("v86-iret-iopl3", [=](Asm &a) {
        a.op({0x9c, 0x0e, 0x68}); a.w(ip_here(a, 3)); a.op({0xcf});                // PUSHF; PUSH CS; PUSH next; IRET
        a.op({0x66, 0x68}); a.d(0x00004602); a.op({0x66, 0x0e, 0x66, 0x68}); a.d(ip_here(a, 6)); a.op({0x66, 0xcf});
        a.op({0x9c, 0x5a});                                                         // PUSHF; POP DX
        a.op({0x66, 0x9c, 0x66, 0x0e, 0x66, 0x68}); a.d(0x00010000u + ip_here(a, 6)); a.op({0x66, 0xcf});
    }, 13, 0, 3);
    // Segment loads as real mode's, each a V86 segment (limit FFFFh, access
    // rights F3h), and their selectors read back.
    v86("v86-segs", [=](Asm &a) {
        a.op({0xb8, 0x00, 0x07, 0x8e, 0xd8, 0x8e, 0xc0, 0x8e, 0xe0, 0x8e, 0xe8});   // MOV AX, 0700h; DS, ES, FS, GS
        a.op({0xc7, 0x06, 0x00, 0x00, 0x34, 0x12, 0xc7, 0x06, 0x02, 0x00, 0x00, 0x08});  // MOV word [0], 1234h; [2], 0800h
        a.op({0xc4, 0x1e, 0x00, 0x00, 0x0f, 0xb4, 0x36, 0x00, 0x00, 0x0f, 0xb5, 0x3e, 0x00, 0x00});  // LES BX; LFS SI; LGS DI
        a.op({0x1e, 0x59, 0x0f, 0xa0, 0x5a, 0x0f, 0xa8, 0x07});                    // PUSH DS; POP CX; PUSH FS; POP DX; PUSH GS; POP ES
        a.op({0xb8, 0xc0, 0x00, 0x8e, 0xd0, 0x8c, 0xc8, 0x26, 0x8b, 0x07});        // MOV SS, 00C0h; MOV AX, CS; MOV AX, ES:[BX]
        int2b(a);
    }, -1, -1, 3, 0x2b);
    // Far JMP to the next instruction under CS 00F0h, far CALL to 0190:0000
    // (INC AX; RETF 0) and back.
    v86("v86-far", [=](Asm &a) {
        a.op({0xea}); a.w(uint16_t(ip_here(a, 4) + 0x100)); a.w(0x00f0);
        a.op({0x9a, 0x00, 0x00, 0x90, 0x01, 0x8c, 0xc9});                            // CALL FAR 0190:0000; MOV CX, CS
        int2b(a);
    }, -1, -1, 3, 0x2b);
    // #UD: ARPL, LAR, LSL, SLDT, STR, LLDT, VERR; #GP(0): CPL 0's.
    for (auto [label, bytes, vector] : std::initializer_list<std::tuple<const char *, std::vector<uint8_t>, int>>{
             {"v86-ud-arpl", {0x63, 0xc0}, 6}, {"v86-ud-lar", {0x0f, 0x02, 0xc3}, 6}, {"v86-ud-lsl", {0x0f, 0x03, 0xc3}, 6},
             {"v86-ud-sldt", {0x0f, 0x00, 0xc0}, 6}, {"v86-ud-str", {0x0f, 0x00, 0xc8}, 6},
             {"v86-ud-lldt", {0x0f, 0x00, 0xd0}, 6}, {"v86-ud-verr", {0x0f, 0x00, 0xe3}, 6},
             {"v86-gp-lgdt", {0x0f, 0x01, 0x16, 0x00, 0x21}, 13}, {"v86-gp-mov-cr0", {0x0f, 0x20, 0xc0}, 13},
             {"v86-gp-mov-dr7", {0x0f, 0x21, 0xf8}, 13}, {"v86-gp-lmsw", {0x0f, 0x01, 0xf0}, 13},
             {"v86-gp-clts", {0x0f, 0x06}, 13}})
        v86(label, [bytes = bytes](Asm &a) { a.b.insert(a.b.end(), bytes.begin(), bytes.end()); }, vector,
            vector == 13 ? 0 : -1, 3);
    v86("v86-smsw-sgdt", [=](Asm &a) {                                               // these run in V86 mode
        a.op({0xb8, 0x00, 0x07, 0x8e, 0xd8, 0x0f, 0x01, 0xe0, 0x0f, 0x01, 0x06, 0x00, 0x00, 0x0f, 0x01, 0x0e, 0x08, 0x00});
        int2b(a);
    }, -1, -1, 3, 0x2b);
    // A fault in a delivery from V86 mode is delivered from V86 mode too: #UD
    // (ARPL) on SS0 48h, expand-down above 0FFFh, at ESP0 1020h, whose EIP
    // slot (0FFCh) is past it, #SS; #SS's 286 gate's ten words fit.
    v86("v86-ud-nested-ss", [](Asm &a) { a.op({0x63, 0xc0}); }, 12, -1, 3, -1, {{12, gate(0x08, 0x1800, 0x86)}},
        {{0x2504, {0x20, 0x10, 0x00, 0x00, 0x48, 0x00}}}, {{9, desc(0, 0x0fff, 0x97, false, false)}});
    // #1701: what the 386's decoder rejects raises #UD (vector 6, no error
    // code) in real mode, at CPL 0 and 3, and in V86 mode below IOPL 3 and at
    // it, before any operand and before a LOCK's or IOPL's check: one probe
    // of each kind, with prefixes, LOCK and memory operands.
    {
        static std::deque<std::string> labels;
        for (const auto &[name, bytes] : ud_probes16(false)) {
            auto body = [bytes = bytes](Asm &a) { a.b.insert(a.b.end(), bytes.begin(), bytes.end()); };
            cases.push_back(Case{labels.emplace_back("ud-real-" + name).c_str(), body, 6, -1, {}, true});
            cases.push_back(Case{labels.emplace_back("ud-pm-" + name).c_str(), body, 6, -1, {}, false});
            r3(labels.emplace_back("ud-r3-" + name).c_str(), body, 6, -1);
            v86(labels.emplace_back("ud-v86-iopl0-" + name).c_str(), body, 6, -1, 0);
            v86(labels.emplace_back("ud-v86-iopl3-" + name).c_str(), body, 6, -1, 3);
        }
    }
    // #1730: the 386's undocumented instructions. ICEBP (F1h) is INT 1
    // through the gate as an exception's delivery: from CPL 3 and V86 mode
    // at any IOPL through gate 1's DPL 0 (the default gate, to the HLT at
    // 08h:1800h), EXT in a fault's error code (#NP(0Bh) for gate 1 not
    // present, against INT 1's 0Ah), DR7.GD cleared (icebp-gd), no DR6 bit,
    // and TF in its frame with no single-step trap after it. UMOV is MOV
    // (umov), its memory forms' faults included. MOV to and from TR4-TR7
    // keeps what it writes at CPL 0 and is #GP(0) above it, with either
    // ModRM form and with GD set (mov-tr).
    {
        static std::deque<std::string> labels;
        auto five = [&](const std::string &name, std::function<void(Asm &)> body, int ending, int error, int soft,
                        bool cpl0_only_ending) {
            // cpl0_only_ending: the ending holds at CPL 0 and in real mode;
            // above CPL 0 the case's HLT (or a MOV TRn) is #GP(0).
            cases.push_back(Case{labels.emplace_back("u-real-" + name).c_str(), body, ending, ending == 13 ? -1 : error,
                                 {}, true, soft});
            cases.push_back(Case{labels.emplace_back("u-pm-" + name).c_str(), body, ending, error, {}, false, soft});
            const int up = cpl0_only_ending ? 13 : ending, up_error = cpl0_only_ending ? 0 : error,
                      up_soft = cpl0_only_ending ? -1 : soft;
            r3(labels.emplace_back("u-r3-" + name).c_str(), body, up, up_error, up_soft);
            v86(labels.emplace_back("u-v86-iopl0-" + name).c_str(), body, up, up_error, 0, up_soft);
            v86(labels.emplace_back("u-v86-iopl3-" + name).c_str(), body, up, up_error, 3, up_soft);
        };
        // ICEBP: the handler's HLT at CPL 0 ends every mode.
        five("icebp", [](Asm &a) { a.op({0xf1}); }, -1, -1, 1, false);
        five("icebp-prefixed", [](Asm &a) { a.op({0x26, 0x66, 0xf1}); }, -1, -1, 1, false);
        {
            // PUSHF; POP AX; OR AH, 1; PUSH AX; POPF; ICEBP (not in V86 mode
            // below IOPL 3, where PUSHF is #GP(0)).
            const auto tf = [](Asm &a) { a.op({0x9c, 0x58, 0x80, 0xcc, 0x01, 0x50, 0x9d, 0xf1}); };
            cases.push_back(Case{"u-real-icebp-tf", tf, -1, -1, {}, true, 1});
            cases.push_back(Case{"u-pm-icebp-tf", tf, -1, -1, {}, false, 1});
            r3("u-r3-icebp-tf", tf, -1, -1, 1);
            v86("u-v86-iopl3-icebp-tf", tf, -1, -1, 3, 1);
        }
        five("icebp-movss", [](Asm &a) { a.op({0x8c, 0xd0, 0x8e, 0xd0, 0xf1}); }, -1, -1, 1, false);  // MOV AX, SS; MOV SS, AX
        cases.push_back(Case{"u-pm-icebp-np", [](Asm &a) { a.op({0xf1}); }, 11, 1 * 8 + 3, {{1, absent}}, false});
        cases.push_back(Case{"u-pm-int1-np", [](Asm &a) { a.op({0xcd, 0x01}); }, 11, 1 * 8 + 2, {{1, absent}}, false});
        cases.push_back(Case{"u-pm-icebp-gp-type", [](Asm &a) { a.op({0xf1}); }, 13, 1 * 8 + 3,
                             {{1, desc(0, 0xffff, 0x93, false, false)}}, false});
        r3("u-r3-icebp-np", [](Asm &a) { a.op({0xf1}); }, 11, 1 * 8 + 3);
        cases.back().gates = {{1, absent}};
        // GD set, then ICEBP: GD clear in the handler.
        const auto gd = [](Asm &a) {
            a.op({0x66, 0xb8}); a.d(0x2400); a.op({0x0f, 0x23, 0xf8});  // MOV EAX, 2400h; MOV DR7, EAX
        };
        cases.push_back(Case{"u-real-icebp-gd", [=](Asm &a) { gd(a); a.op({0xf1}); }, -1, -1, {}, true, 1});
        cases.push_back(Case{"u-pm-icebp-gd", [=](Asm &a) { gd(a); a.op({0xf1}); }, -1, -1, {}, false, 1});
        cases.push_back(Case{"u-pm-icebp-gd-np", [=](Asm &a) { gd(a); a.op({0xf1}); }, 11, 1 * 8 + 3, {{1, absent}}, false});
        // UMOV, each form, then HLT.
        const auto ax = [](Asm &a) { a.op({0x66, 0xb8}); a.d(0x89abcdefu); a.op({0x66, 0xbb}); a.d(0x01234567u); };
        five("umov-rm8-r8", [=](Asm &a) { ax(a); a.op({0x0f, 0x10, 0xe3}); }, -1, -1, -1, true);          // UMOV BL, AH
        five("umov-rm16-r16", [=](Asm &a) { ax(a); a.op({0x0f, 0x11, 0xc3}); }, -1, -1, -1, true);        // UMOV BX, AX
        five("umov-rm32-r32", [=](Asm &a) { ax(a); a.op({0x66, 0x0f, 0x11, 0xc3}); }, -1, -1, -1, true);  // UMOV EBX, EAX
        five("umov-r8-rm8", [=](Asm &a) { ax(a); a.op({0x0f, 0x12, 0xc7}); }, -1, -1, -1, true);          // UMOV AL, BH
        five("umov-r16-rm16", [=](Asm &a) { ax(a); a.op({0x0f, 0x13, 0xd8}); }, -1, -1, -1, true);        // UMOV BX, AX
        five("umov-mem-store", [=](Asm &a) {                                                                // UMOV [0E00h], AX; [0E02h], EAX; [0E07h], AH
            ax(a); a.op({0x0f, 0x11, 0x06, 0x00, 0x0e, 0x66, 0x0f, 0x11, 0x06, 0x02, 0x0e, 0x0f, 0x10, 0x26, 0x07, 0x0e});
        }, -1, -1, -1, true);
        five("umov-mem-load", [=](Asm &a) {                                                                 // UMOV [0E00h], EAX; UMOV CX, [0E01h]; UMOV DL, [0E03h]
            ax(a); a.op({0x66, 0x0f, 0x11, 0x06, 0x00, 0x0e, 0x0f, 0x13, 0x0e, 0x01, 0x0e, 0x0f, 0x12, 0x16, 0x03, 0x0e});
        }, -1, -1, -1, true);
        five("umov-prefixed", [=](Asm &a) {                                                                 // MOV BX, 0E00h; ES: A32 UMOV [EBX], EAX; REP UMOV SI, [BX]
            ax(a); a.op({0xbb, 0x00, 0x0e, 0x66, 0x81, 0xe3}); a.d(0xffff);
            a.op({0x26, 0x66, 0x67, 0x0f, 0x11, 0x03, 0xf3, 0x0f, 0x13, 0x37});
        }, -1, -1, -1, true);
        cases.push_back(Case{"u-pm-umov-gp", [](Asm &a) { a.op({0x0f, 0x13, 0x06, 0xff, 0xff}); }, 13, 0, {}, false});  // UMOV AX, [FFFFh]
        cases.push_back(Case{"u-pm-umov-ss", [](Asm &a) {                                                   // UMOV SS:[FFFFh], AX
            a.op({0xbb, 0xff, 0xff, 0x36, 0x0f, 0x11, 0x07}); }, 12, 0, {}, false});
        r3("u-r3-umov-gp", [](Asm &a) { a.op({0x0f, 0x11, 0x06, 0xff, 0xff}); }, 13, 0);
        // MOV TRn: TR4-TR7 written, then read back into EBX, ECX, EDX and
        // ESI; the memory ModRM forms as registers; with GD set, no #DB.
        const auto tr_all = [](Asm &a) {
            for (unsigned n = 4; n < 8; ++n) {
                a.op({0x66, 0xb8}); a.d(0x10203040u * n + 0x0b0c0d0e);   // MOV EAX, v
                a.op({0x0f, 0x26, uint8_t(0xc0 | n << 3)});              // MOV TRn, EAX
            }
            a.op({0x0f, 0x24, 0xe3, 0x0f, 0x24, 0xe9, 0x0f, 0x24, 0xf2, 0x0f, 0x24, 0xfe});  // MOV EBX, TR4; ECX, TR5; EDX, TR6; ESI, TR7
        };
        five("tr-all", tr_all, -1, -1, -1, true);
        five("tr-read", [](Asm &a) { a.op({0x0f, 0x24, 0xf3}); }, -1, -1, -1, true);                       // MOV EBX, TR6 (reset value)
        five("tr-mem-modrm", [](Asm &a) {                                                                  // MOV EAX, v; MOV TR7, EAX (mod 0); MOV ESI, TR7 (mod 2)
            a.op({0x66, 0xb8}); a.d(0xfeedf00du); a.op({0x0f, 0x26, 0x38, 0x0f, 0x24, 0xbe});
        }, -1, -1, -1, true);
        five("tr-prefixed", [](Asm &a) {                                                                   // O16 MOV TR6, EAX; REP MOV EDI, TR6
            a.op({0x66, 0xb8}); a.d(0x00c0ffeeu); a.op({0x66, 0x0f, 0x26, 0xf0, 0xf3, 0x0f, 0x24, 0xf7});
        }, -1, -1, -1, true);
        cases.push_back(Case{"u-real-tr-gd", [=](Asm &a) { gd(a); tr_all(a); }, -1, -1, {}, true});
        cases.push_back(Case{"u-pm-tr-gd", [=](Asm &a) { gd(a); tr_all(a); }, -1, -1, {}, false});
    }
    // The I/O permission bitmap, which V86 mode always reads, at IOPL 3 too:
    // TSS 38h's limit FFh and the bitmap at 68h, port 61h's and 68h's bits
    // set (as the ring-3 cases).
    {
        std::vector<uint8_t> map(2 + 0x80, 0x00);
        map[0] = 0x68;
        map[2 + 0x0c] = 0x02;
        map[2 + 0x0d] = 0x01;
        const std::vector<std::pair<unsigned, uint64_t>> big = {{7, desc(0x2500, 0xff, 0x89, false, false)}};
        const std::vector<std::pair<uint32_t, std::vector<uint8_t>>> at = {{0x2566, map}};
        const auto es07 = [](Asm &a) { a.op({0xb8, 0x00, 0x07, 0x8e, 0xc0, 0x31, 0xff, 0x31, 0xf6}); };  // ES 0700h; DI, SI 0
        v86("v86-in-allowed", [=](Asm &a) { a.op({0xe4, 0x60, 0xba, 0x62, 0x00, 0xec, 0x66, 0xed, 0xe6, 0x60}); int2b(a); },
            -1, -1, 3, 0x2b, {}, at, big);
        v86("v86-in-iopl0", [](Asm &a) { a.op({0xe4, 0x60, 0x43}); }, 13, 0, 0, -1, {}, at, big);  // then HLT
        v86("v86-out-denied-iopl3", [](Asm &a) { a.op({0xe6, 0x61}); }, 13, 0, 3, -1, {}, at, big);
        v86("v86-in-word-denied", [](Asm &a) { a.op({0xba, 0x67, 0x00, 0xed}); }, 13, 0, 3, -1, {}, at, big);
        v86("v86-in-past-limit", [](Asm &a) { a.op({0xba, 0x00, 0x08, 0xec}); }, 13, 0, 3, -1, {}, at, big);
        v86("v86-in-286-tss", [](Asm &a) { a.op({0xe4, 0x60}); }, 13, 0, 3, -1, {}, {}, {}, 0x50);
        v86("v86-in-tss-word", [](Asm &a) { a.op({0xe4, 0x60}); }, 13, 0, 3);     // TSS 38h's own bytes: allowed, then HLT
        v86("v86-ins-outs", [=](Asm &a) {
            es07(a); a.op({0xba, 0x60, 0x00, 0x6c, 0xb9, 0x03, 0x00, 0xf3, 0x6c});  // MOV DX, 60h; INSB; MOV CX, 3; REP INSB
            a.op({0xb2, 0x62, 0x66, 0x6f, 0xb9, 0x02, 0x00, 0xf3, 0x6f});           // MOV DL, 62h; OUTSD; MOV CX, 2; REP OUTSW
            int2b(a);
        }, -1, -1, 3, 0x2b, {}, at, big);
        v86("v86-insb-iopl0", [=](Asm &a) { es07(a); a.op({0xba, 0x60, 0x00, 0x6c, 0x43}); }, 13, 0, 0, -1, {}, at, big);
        v86("v86-outsb-denied", [=](Asm &a) { es07(a); a.op({0xba, 0x61, 0x00, 0x6e}); }, 13, 0, 3, -1, {}, at, big);
        v86("v86-insw-denied", [=](Asm &a) { es07(a); a.op({0xba, 0x67, 0x00, 0x6d}); }, 13, 0, 3, -1, {}, at, big);
        v86("v86-rep-insb-cx0-denied", [=](Asm &a) { es07(a); a.op({0xba, 0x61, 0x00, 0x31, 0xc9, 0xf3, 0x6c}); }, 13, 0, 3,
            -1, {}, at, big);
        v86("v86-outs-286-tss", [=](Asm &a) { es07(a); a.op({0xba, 0x60, 0x00, 0x6e}); }, 13, 0, 3, -1, {}, {}, {}, 0x50);
    }
    // IRETD with VM set from CPL 3 ignores it (an IRET to CPL 3); from CPL 0
    // on a 32-bit stack (SS 20h); with the frame's GS slot past a 16-bit
    // stack's 64 KiB top (SP FFE0h: the slot at 10000h, #SS(0), before
    // anything is loaded).
    r3("r3-iretd-vm", [=](Asm &a) {
        a.op({0x66, 0x68}); a.d(0x00020202); a.op({0x66, 0x6a, 0x73});
        const size_t at = a.here();
        a.op({0x66, 0x68}); a.d(0); a.op({0x66, 0xcf});
        const uint32_t to = CODE + uint32_t(a.here());
        for (int i = 0; i < 4; ++i) a.b[at + 2 + i] = uint8_t(to >> (8 * i));
        a.op({0x66, 0x9c}); int2b(a);
    }, -1, -1, 0x2b);
    cases.push_back(Case{"v86-iretd-ss32", [=](Asm &a) {
        a.ax(0x20); a.op({0x8e, 0xd0, 0x66, 0xbc}); a.d(0x00000f00);                  // MOV SS, 20h; MOV ESP, 0F00h
        to_v86(a, 0x38, 3, 0x0100); a.op({0x40}); int2b(a);
    }, -1, -1, {}, false, 0x2b});
    // IRETD into V86 mode with EIP's high half set: Bochs keeps the low word.
    cases.push_back(Case{"v86-iretd-eip-high", [=](Asm &a) {
        a.ax(0x38); a.op({0x0f, 0x00, 0xd8});
        for (uint32_t v : {0x0500u, 0x0400u, 0x0200u, 0x0300u, 0x00c0u, 0x0100u, 0x00023002u, 0x0100u}) {
            a.op({0x66, 0x68}); a.d(v);
        }
        a.op({0x66, 0x68}); a.d(0x56780000u | uint32_t(a.here() + 6)); a.op({0x66, 0xcf});  // EIP 5678xxxxh; IRETD
        int2b(a);
    }, -1, -1, {}, false, 0x2b});
    cases.push_back(Case{"v86-iretd-frame-limit", [=](Asm &a) {
        a.ax(0x38); a.op({0x0f, 0x00, 0xd8, 0xbc, 0x04, 0x00});                       // LTR; MOV SP, 4
        for (uint32_t v : {0x0500u, 0x0400u, 0x0200u, 0x0300u, 0x00c0u, 0x0100u, 0x00023002u, 0x0100u, 0x0000u}) {
            a.op({0x66, 0x68}); a.d(v);
        }
        a.op({0x66, 0xcf});                                                          // IRETD at SP FFE0h
    }, 12, 0, {}, false});
    // FES_I386_CASE runs only the case of that label (a debugging aid).
    // Task switches (Phase 5's fourth slice). Each case loads TR (38h, the
    // 386 TSS at 2500h, or 50h, the 286 one at 2580h) and then switches. The
    // GDT runs on (ts_gdt): 98h a 386 TSS at 2600h (task A), A0h a 286 TSS
    // at 2680h (task B), A8h a task gate to 98h, B0h one to A0h (DPL 3), B8h
    // a 386 TSS of DPL 3 at 2700h (task C), C0h a task gate to 38h (DPL 3).
    // A task's image (TaskImage): its EIP and EFLAGS, its GPRs (ESP 0D80h),
    // its selectors (CS 08h, the rest 10h), LDT, back link, CR3 and its
    // ring-0 stack (10h:0E00h); its code at 1A00h (A), 1A40h (B) or 1A80h
    // (C). Each case's ending, as the others': the HLT where it ends, or the
    // exception the default gate's handler halts in, with its error code.
    struct TaskImage {
        bool t32 = true;
        uint32_t eip = 0x1a00, eflags = 0x08d7, cr3 = 0, esp0 = 0x0e00;
        std::array<uint32_t, 8> gpr = {0x11111111, 0x22222222, 0x33333333, 0x44444444,
                                       0x00000d80, 0x66666666, 0x77777777, 0x88888888};
        uint16_t es = 0x10, cs = 0x08, ss = 0x10, ds = 0x10, fs = 0x10, gs = 0x10, ldt = 0, link = 0, ss0 = 0x10;
    };
    auto task_bytes = [](const TaskImage &t) {
        std::vector<uint8_t> b(t.t32 ? 0x68 : 0x2c, 0);
        auto put = [&](unsigned at, uint32_t v, unsigned n) {
            for (unsigned i = 0; i < n; ++i) b[at + i] = uint8_t(v >> (8 * i));
        };
        put(0, t.link, 2);
        if (t.t32) {
            put(4, t.esp0, 4); put(8, t.ss0, 2); put(0x1c, t.cr3, 4); put(0x20, t.eip, 4); put(0x24, t.eflags, 4);
            for (unsigned r = 0; r < 8; ++r) put(0x28 + 4 * r, t.gpr[r], 4);
            put(0x48, t.es, 2); put(0x4c, t.cs, 2); put(0x50, t.ss, 2); put(0x54, t.ds, 2); put(0x58, t.fs, 2);
            put(0x5c, t.gs, 2); put(0x60, t.ldt, 2); put(0x66, 0x68, 2);
        } else {
            put(2, t.esp0, 2); put(4, t.ss0, 2); put(0x0e, t.eip, 2); put(0x10, t.eflags, 2);
            for (unsigned r = 0; r < 8; ++r) put(0x12 + 2 * r, t.gpr[r], 2);
            put(0x22, t.es, 2); put(0x24, t.cs, 2); put(0x26, t.ss, 2); put(0x28, t.ds, 2); put(0x2a, t.ldt, 2);
        }
        return b;
    };
    const std::vector<uint64_t> ts_gdt = {
        desc(0x2600, 0x67, 0x89, false, false),   // 98h: task A, 386
        desc(0x2680, 0x2b, 0x81, false, false),   // A0h: task B, 286
        gate(0x98, 0, 0x85),                      // A8h: task gate to A
        gate(0xa0, 0, 0xe5),                      // B0h: task gate to B, DPL 3
        desc(0x2700, 0x67, 0xe9, false, false),   // B8h: task C, 386, DPL 3
        gate(0x38, 0, 0xe5)};                     // C0h: task gate to 38h, DPL 3
    using Places = std::vector<std::pair<uint32_t, std::vector<uint8_t>>>;
    using Descs = std::vector<std::pair<unsigned, uint64_t>>;
    // A case: its body after LTR; the tasks' images and code (places); IDT
    // gates and GDT entries it replaces (descs, the task entries too, from
    // 19); rtl_alone for a recorded divergence, with no frame check.
    auto ts = [&](const char *label, std::function<void(Asm &)> body, int ending, int error, Places places,
                  Descs gates = {}, Descs descs = {}, uint16_t tr = 0x38, bool alone = false, int soft = -1) {
        Case c{label, [=](Asm &a) { a.ax(tr); a.op({0x0f, 0x00, 0xd8}); body(a); }, ending, error, gates, false, soft};
        std::vector<uint64_t> more = ts_gdt;
        for (auto [n, d] : descs) {
            if (n >= GDT_ENTRIES) more[n - GDT_ENTRIES] = d;
            else c.descs.emplace_back(n, d);
        }
        c.places = places;
        c.more_gdt = more;
        c.rtl_alone = alone;
        c.alone_frame = false;
        cases.push_back(c);
    };
    const auto tsj = [](uint16_t sel) { return [=](Asm &a) { a.op({0xea, 0x00, 0x00}); a.w(sel); }; };
    const auto tsc = [](uint16_t sel) { return [=](Asm &a) { a.op({0x9a, 0x00, 0x00}); a.w(sel); a.op({0x41}); }; };
    const std::vector<uint8_t> HLT1 = {0xf4}, IRET1 = {0x43, 0xcf};            // HLT; INC BX; IRET
    auto task = [&](uint32_t at, const TaskImage &t, std::vector<uint8_t> code) {
        return Places{{at, task_bytes(t)}, {t.eip + (t.eflags & 0x20000 ? uint32_t(t.cs) << 4 : 0u), code}};
    };
    const TaskImage a_img{};
    TaskImage b_img;
    b_img.t32 = false; b_img.eip = 0x1a40; b_img.eflags = 0x0846; b_img.gpr[4] = 0x0d40;
    auto with = [&](std::initializer_list<Places> parts) {
        Places all;
        for (const auto &p : parts) all.insert(all.end(), p.begin(), p.end());
        return all;
    };
    auto a_with = [&](std::function<void(TaskImage &)> edit, std::vector<uint8_t> code = {0xf4}) {
        TaskImage t = a_img;
        edit(t);
        return task(0x2600, t, code);
    };
    // The forms: JMP and CALL to a TSS (386 and 286, from a 386 and a 286
    // task), through a task gate, INT n through one, an exception through
    // one (its error code on the new task's stack, at the new TSS's size),
    // and IRET with NT back to the caller.
    ts("ts-jmp32", tsj(0x98), -1, -1, task(0x2600, a_img, HLT1));
    ts("ts-call32-iret", tsc(0x98), -1, -1, task(0x2600, a_img, IRET1));
    ts("ts-call16-iret", tsc(0xa0), -1, -1, task(0x2680, b_img, IRET1));
    ts("ts-jmp16", tsj(0xa0), -1, -1, task(0x2680, b_img, HLT1));
    ts("ts-from16-jmp32", tsj(0x98), -1, -1, task(0x2600, a_img, HLT1), {}, {}, 0x50);
    ts("ts-from16-call32", tsc(0x98), -1, -1, task(0x2600, a_img, IRET1), {}, {}, 0x50);
    ts("ts-from16-call16", tsc(0xa0), -1, -1, task(0x2680, b_img, IRET1), {}, {}, 0x50);
    ts("ts-jmp-gate", tsj(0xa8), -1, -1, task(0x2600, a_img, HLT1));
    ts("ts-call-gate", tsc(0xa8), -1, -1, task(0x2600, a_img, IRET1));
    ts("ts-call-gate16", tsc(0xb0), -1, -1, task(0x2680, b_img, IRET1));
    ts("ts-int-gate", [](Asm &a) { a.op({0xcd, 0x2e, 0x41}); }, -1, -1, task(0x2600, a_img, IRET1),
       {{0x2e, gate(0x98, 0, 0x85)}}, {}, 0x38, false, 0x2e);
    ts("ts-int-gate16", [](Asm &a) { a.op({0xcd, 0x2e, 0x41}); }, -1, -1, task(0x2680, b_img, IRET1),
       {{0x2e, gate(0xa0, 0, 0x85)}}, {}, 0x38, false, 0x2e);
    ts("ts-int3-gate", [](Asm &a) { a.op({0xcc, 0x41}); }, -1, -1, task(0x2600, a_img, IRET1), {{3, gate(0x98, 0, 0x85)}},
       {}, 0x38, false, 3);
    // A CALL from the new task to a third, and the IRETs back down the links.
    ts("ts-call-chain", tsc(0x98), -1, -1,
       with({task(0x2600, a_img, {0x9a, 0x00, 0x00, 0xa0, 0x00, 0x42, 0xcf}), task(0x2680, b_img, IRET1)}));
    // Exceptions: #UD through a task gate (no error code), #GP(0) into a
    // 386 task and #NP into a 286 one (their error codes pushed there).
    ts("ts-ud-gate", [](Asm &a) { a.op({0x8e, 0xc8}); }, 6, -1, task(0x2600, a_img, HLT1), {{6, gate(0x98, 0, 0x85)}});
    ts("ts-gp-gate32", [](Asm &a) { a.op({0x8b, 0x06, 0xff, 0xff}); }, 13, 0, task(0x2600, a_img, HLT1),
       {{13, gate(0x98, 0, 0x85)}});
    ts("ts-np-gate16", [](Asm &a) { a.ax(0x28); a.op({0x8e, 0xd8}); }, 11, 0x28, task(0x2680, b_img, HLT1),
       {{11, gate(0xa0, 0, 0x85)}});
    // The new task's flags and state: NT in a JMP's new image stays; CR3
    // from a 386 TSS with paging off stays as it was; a 286 TSS gives null
    // FS and GS, live before; the new task's LDT and a data segment in it.
    ts("ts-jmp-nt-image", tsj(0x98), -1, -1, a_with([](TaskImage &t) { t.eflags = 0x4002; }, {0x9c, 0xf4}));
    ts("ts-cr3-pg-off", tsj(0x98), -1, -1, a_with([](TaskImage &t) { t.cr3 = 0x00123000; }));
    // DR7's local enables (L0-L3, LE) cleared by the switch, the global ones
    // kept (DR0-DR3 0, no code at linear 0): MOV EAX, 3FFh; MOV DR7, EAX.
    ts("ts-dr7-local", [](Asm &a) { a.op({0x66, 0xb8}); a.d(0x3ff); a.op({0x0f, 0x23, 0xf8, 0xea, 0x00, 0x00, 0x98, 0x00}); },
       -1, -1, task(0x2600, a_img, HLT1));
    ts("ts-16-fs-gs", tsj(0xa0), -1, -1, task(0x2680, b_img, {0x8c, 0xe0, 0x8c, 0xeb, 0xf4}));   // MOV AX, FS; MOV BX, GS
    ts("ts-ldt", tsj(0x98), -1, -1, a_with([](TaskImage &t) { t.ldt = 0x30; t.ds = 0x0c; }, {0xa1, 0x00, 0x00, 0xf4}));
    // The checks before the switch: a busy TSS, not present, RPL above its
    // DPL, its limit short of 67h, the old one's short of 5Fh; a task gate
    // not present, RPL above its DPL, to a busy TSS, a TI=1, null or data
    // selector, a TSS not present; an IDT task gate not present.
    ts("ts-jmp-busy", tsj(0x38), 13, 0x38, {});
    ts("ts-call-busy", tsc(0x98), 13, 0x98, {}, {}, {{19, desc(0x2600, 0x67, 0x8b, false, false)}});
    ts("ts-jmp-np", tsj(0x98), 11, 0x98, {}, {}, {{19, desc(0x2600, 0x67, 0x09, false, false)}});
    ts("ts-jmp-rpl3", tsj(0x9b), 13, 0x98, {});
    // A TSS's selector with TI=1 (the LDT's entry 3 an available 386 TSS):
    // #GP(selector), the 386's TST_SEL_TASKGT.
    {
        const uint64_t lt = desc(0x2600, 0x67, 0x89, false, false);
        std::vector<uint8_t> b(8);
        for (unsigned i = 0; i < 8; ++i) b[i] = uint8_t(lt >> (8 * i));
        ts("ts-jmp-ti", [](Asm &a) { a.ax(0x30); a.op({0x0f, 0x00, 0xd0, 0xea, 0x00, 0x00, 0x1c, 0x00}); }, 13, 0x1c,
           with({Places{{LDT + 0x18, b}}, task(0x2600, a_img, HLT1)}));
        // A task gate naming it: #GP(selector) too (TASKGT on the gate's TSS selector).
        ts("ts-gate-ti-ldt", [](Asm &a) { a.ax(0x30); a.op({0x0f, 0x00, 0xd0, 0xea, 0x00, 0x00, 0xa8, 0x00}); }, 13, 0x1c,
           with({Places{{LDT + 0x18, b}}, task(0x2600, a_img, HLT1)}), {}, {{21, gate(0x1c, 0, 0x85)}});
    }
    ts("ts-jmp-limit", tsj(0x98), 10, 0x98, {}, {}, {{19, desc(0x2600, 0x66, 0x89, false, false)}});
    ts("ts-jmp16-limit", tsj(0xa0), 10, 0xa0, {}, {}, {{20, desc(0x2680, 0x2a, 0x81, false, false)}});
    ts("ts-old-limit", tsj(0x98), 10, 0x38, task(0x2600, a_img, HLT1), {}, {{7, desc(0x2500, 0x5e, 0x89, false, false)}});
    ts("ts-gate-np", tsj(0xa8), 11, 0xa8, {}, {}, {{21, gate(0x98, 0, 0x05)}});
    ts("ts-gate-rpl3", tsj(0xab), 13, 0xa8, {});
    ts("ts-gate-busy", tsj(0xa8), 13, 0x38, {}, {}, {{21, gate(0x38, 0, 0x85)}});
    ts("ts-gate-ti", tsj(0xa8), 13, 0x9c, {}, {}, {{21, gate(0x9c, 0, 0x85)}});
    ts("ts-gate-null", tsj(0xa8), 13, 0, {}, {}, {{21, gate(0x00, 0, 0x85)}});
    ts("ts-gate-data", tsj(0xa8), 13, 0x10, {}, {}, {{21, gate(0x10, 0, 0x85)}});
    ts("ts-gate-tss-np", tsj(0xa8), 11, 0x98, {}, {}, {{19, desc(0x2600, 0x67, 0x09, false, false)}});
    ts("ts-int-gate-np", [](Asm &a) { a.op({0xcd, 0x2e}); }, 11, 0x2e * 8 + 2, {}, {{0x2e, gate(0x98, 0, 0x05)}});
    ts("ts-int-gate-busy", [](Asm &a) { a.op({0xcd, 0x2e}); }, 13, 0x38, {}, {{0x2e, gate(0x38, 0, 0x85)}});
    // IRET with NT set (POPFD of NT), a return to the old TSS's back link:
    // to a busy TSS (98h marked busy), then each of its checks, which the
    // 386 makes after the old task's save (the oracle takes those bytes:
    // iret_save_rule): null, TI=1, not busy, not present, past the GDT.
    const auto iret_nt = [](Asm &a) {
        a.op({0x66, 0x9c, 0x89, 0xe5, 0x66, 0x81, 0x4e, 0x00}); a.d(0x4000);  // PUSHFD; MOV BP, SP; OR dword [BP], NT
        a.op({0x66, 0x9d, 0xcf});                                             // POPFD; IRET
    };
    const auto link = [](uint16_t sel) { return Places{{0x2500, {uint8_t(sel), uint8_t(sel >> 8)}}}; };
    ts("ts-iret-nt", iret_nt, -1, -1, with({link(0x98), task(0x2600, a_img, HLT1)}), {},
       {{19, desc(0x2600, 0x67, 0x8b, false, false)}});
    ts("ts-iret-nt16", iret_nt, -1, -1, with({link(0xa0), task(0x2680, b_img, HLT1)}), {},
       {{20, desc(0x2680, 0x2b, 0x83, false, false)}});
    ts("ts-iret-link-null", iret_nt, 10, 0, link(0));
    ts("ts-iret-link-ti", iret_nt, 10, 0x9c, link(0x9c));
    ts("ts-iret-link-avail", iret_nt, 10, 0x98, link(0x98));
    ts("ts-iret-link-np", iret_nt, 11, 0x98, link(0x98), {}, {{19, desc(0x2600, 0x67, 0x0b, false, false)}});
    ts("ts-iret-link-past", iret_nt, 10, 0xf8, link(0xf8));
    // An NMI task gate starts task A with NT set. Queue a second NMI at its
    // IRET after it changes the vector to a normal gate and faults its back
    // link; the pending NMI must then run during the #TS handler.
    {
        const std::vector<uint8_t> nmi_task = {
            0xc7, 0x06, 0x10, 0x30, 0x10, 0x1b,  // MOV word [IDT+16], 1B10h
            0xc7, 0x06, 0x12, 0x30, 0x08, 0x00,  // MOV word [IDT+18], 08h
            0xc6, 0x06, 0x15, 0x30, 0x86,        // MOV byte [IDT+21], 86h (16-bit interrupt gate)
            0xc7, 0x06, 0x00, 0x26, 0x00, 0x00,  // MOV word [TSS+0], 0 (faulting back link)
            0xcf};                                 // IRET, with NT set by the task-gate switch
        ts("ts-nmi-iret-link-null", [](Asm &a) { a.op({0x90, 0xf4}); }, 10, 0,
           with({task(0x2600, a_img, nmi_task)}),
           {{2, gate(0x98, 0, 0x85)}, {10, gate(0x08, 0x1b00, 0x86)}}, {}, 0x38);
        Case &c = cases.back();
        c.places.emplace_back(0x1b00, std::vector<uint8_t>{0x90, 0xf4});
        c.places.emplace_back(0x1b10, std::vector<uint8_t>{0x90, 0xcf});
        c.nmi_pulses = {CODE + 50, 0x1a17};  // HLT after LTR, then task IRET
        c.nmi_gate_alt = gate(0x08, 0x1b10, 0x86);
        c.stop_at_exception = false;
        c.expect_halt = true;
        c.expected_nmis = 2;
    }
    // A second NMI raised as the NMI handler's NOP retires waits for the
    // handler's IRET (#1704): the handler (NOP; IRET at 1B10h, through a 286
    // interrupt gate) runs twice, the second time after the first IRET, not
    // at the NOP, which retires before the IRET starts. The body starts at
    // CODE + 44, after the protected-mode entry.
    {
        Case c{"nmi-in-nmi-handler", [](Asm &a) { a.op({0x90, 0x90, 0x90, 0x40}); }, -1, -1,
               {{2, gate(0x08, 0x1b10, 0x86)}}, false};
        c.places = {{0x1b10, {0x90, 0xcf}}};
        c.nmi_pulses = {CODE + 44, 0x1b10};
        c.expected_nmis = 2;
        cases.push_back(c);
    }
    // Raise a second NMI in the handler, then make its ordinary IRET fault.
    // The first entry corrupts the IRET frame or stack; the second entry
    // returns normally. Both NMIs must be delivered before the fault handler
    // halts: IRET has started even though it never completed.
    {
        auto nmi_fault = [&](const char *label, std::vector<uint8_t> fault, int vector,
                             std::vector<std::pair<unsigned, uint64_t>> descs, bool paging = false) {
            std::vector<uint8_t> handler = {
                0x90,                          // NOP: queue second NMI
                0xff, 0x06, 0x00, 0x22,       // INC word [2200h]
                0x83, 0x3e, 0x00, 0x22, 0x01, // CMP word [2200h], 1
                0x75, uint8_t(fault.size())};  // JNE normal IRET
            handler.insert(handler.end(), fault.begin(), fault.end());
            handler.push_back(0xcf);           // second NMI: IRET
            Case c{label, [paging](Asm &a) {
                       if (paging) {
                           a.op({0x66, 0xb8}); a.d(0x6000);         // MOV EAX, page directory
                           a.op({0x0f, 0x22, 0xd8});                // MOV CR3,EAX
                           a.op({0x0f, 0x20, 0xc0});                // MOV EAX,CR0
                           a.op({0x66, 0x0d}); a.d(0x80000000);     // OR EAX,PG
                           a.op({0x0f, 0x22, 0xc0});                // MOV CR0,EAX
                       }
                       a.op({0x90, 0x90, 0x90, 0x40});
                   }, vector, 0,
                   {{2, gate(0x08, 0x1b10, 0x86)}}, false};
            c.descs = std::move(descs);
            c.places = {{0x1b10, handler}, {0x2200, {0, 0}}};
            if (paging) {
                // Identity-map pages 0..8; the next page is not present.
                // A return frame crossing 8FFFh faults, while the #PF and
                // second NMI frames can be pushed into mapped page 8.
                std::vector<uint8_t> directory(4096), table(4096);
                const auto put32 = [](std::vector<uint8_t> &bytes, unsigned at, uint32_t value) {
                    for (unsigned i = 0; i < 4; ++i) bytes[at + i] = uint8_t(value >> (8 * i));
                };
                put32(directory, 0, 0x7003);
                for (unsigned i = 0; i <= 8; ++i) put32(table, 4 * i, i * 4096 | 3);
                c.places.emplace_back(0x6000, std::move(directory));
                c.places.emplace_back(0x7000, std::move(table));
                c.expected_cr2 = 0x9000;
            }
            c.nmi_handler_bytes = handler;
            c.nmi_pulses = {CODE + 44 + (paging ? 21u : 0u), 0x1b10};
            c.stop_at_exception = false;
            c.expect_halt = true;
            c.expected_nmis = 2;
            cases.push_back(std::move(c));
        };
        // MOV AX,28h; MOV SS,AX; MOV SP,0FFCh; IRET. The EFLAGS slot
        // crosses the 0FFFh limit, but exception delivery can push below it.
        nmi_fault("nmi-iret-stack-ss", {0xb8, 0x28, 0, 0x8e, 0xd0, 0xbc, 0xfc, 0x0f, 0xcf},
                  12, {{5, desc(0, 0x0fff, 0x93, false, false)}});
        // MOV BP,SP; MOV word [BP+2],0; IRET: a null CS is #GP(0).
        nmi_fault("nmi-iret-cs-gp", {0x89, 0xe5, 0xc7, 0x46, 0x02, 0, 0, 0xcf}, 13, {});
        // MOV SP,8FFCh; IRET reads the next, not-present page: #PF(0).
        nmi_fault("nmi-iret-stack-pf", {0xbc, 0xfc, 0x8f, 0xcf}, 14, {}, true);
    }
    // The same handler in a code segment (98h) whose limit, 1B10h, ends at
    // its NOP: the IRET's fetch is #GP(0) before the IRET starts, so the
    // NMI block stays and the second NMI waits through the #GP handler.
    {
        Case c{"nmi-iret-fetch-gp", [](Asm &a) { a.op({0x90, 0x90, 0x90, 0x40}); }, 13, 0,
               {{2, gate(0x98, 0x1b10, 0x86)}}, false};
        c.more_gdt = {desc(0, 0x1b10, 0x9b, false, false)};
        c.places = {{0x1b10, {0x90, 0xcf}}};
        c.nmi_pulses = {CODE + 44, 0x1b10};
        c.stop_at_exception = false;
        c.expect_halt = true;
        c.expected_nmis = 1;
        cases.push_back(c);
    }
    // LOCK IRET is #UD before IRET microcode starts. With another NMI
    // pending inside its handler, #UD advances past the faulting instruction
    // and its valid IRET starts before that NMI can be taken.
    {
        Case c{"nmi-iret-lock-ud", [](Asm &a) { a.op({0x90, 0x90, 0x90, 0x40}); }, 6, -1,
               {{2, gate(0x08, 0x1b10, 0x86)}, {6, gate(0x08, 0x1b20, 0x86)}}, false};
        c.places = {{0x1b10, {0x90, 0xf0, 0xcf, 0xcf}},
                    {0x1b20, {0x55, 0x89, 0xe5, 0x83, 0x46, 0x02, 0x02, 0x5d, 0xcf}}};
        c.nmi_handler_bytes = {0x90, 0xf0, 0xcf, 0xcf};
        c.nmi_pulses = {CODE + 44, 0x1b10};
        c.stop_at_exception = false;
        c.expect_halt = true;
        c.expected_nmis = 2;
        cases.push_back(c);
    }
    // After the commit: each of the new task's descriptors faults in the
    // new task (its EIP, its stack). The LDT: TI=1, not an LDT, not
    // present; SS: null, read-only, RPL and DPL not CS's RPL, not present;
    // CS: null, data, DPL not its RPL, not present; DS, ES, FS and GS:
    // DPL below RPL, not present, a system descriptor.
    const Descs ldt_np = {{6, desc(LDT, 0x1f, 0x02, false, false)}};
    ts("ts-ldt-ti", tsj(0x98), 10, 0x34, a_with([](TaskImage &t) { t.ldt = 0x34; }));
    ts("ts-ldt-type", tsj(0x98), 10, 0x10, a_with([](TaskImage &t) { t.ldt = 0x10; }));
    ts("ts-ldt-np", tsj(0x98), 10, 0x30, a_with([](TaskImage &t) { t.ldt = 0x30; }), {}, ldt_np);
    ts("ts-ss-null", tsj(0x98), 10, 0, a_with([](TaskImage &t) { t.ss = 0; }));
    ts("ts-ss-ro", tsj(0x98), 10, 0x48, a_with([](TaskImage &t) { t.ss = 0x48; }));
    ts("ts-ss-rpl", tsj(0x98), 10, 0x68, a_with([](TaskImage &t) { t.ss = 0x6b; }));
    ts("ts-ss-np", tsj(0x98), 12, 0x28, a_with([](TaskImage &t) { t.ss = 0x28; }));
    ts("ts-cs-null", tsj(0x98), 10, 0, a_with([](TaskImage &t) { t.cs = 0; }));
    ts("ts-cs-data", tsj(0x98), 10, 0x10, a_with([](TaskImage &t) { t.cs = 0x10; }));
    ts("ts-cs-dpl", tsj(0x98), 10, 0x70, a_with([](TaskImage &t) { t.cs = 0x70; }));
    ts("ts-cs-np", tsj(0x98), 11, 0x58, a_with([](TaskImage &t) { t.cs = 0x58; }));
    ts("ts-ds-rpl", tsj(0x98), 10, 0x10, a_with([](TaskImage &t) { t.ds = 0x13; }));
    ts("ts-ds-np", tsj(0x98), 11, 0x28, a_with([](TaskImage &t) { t.ds = 0x28; }));
    ts("ts-es-system", tsj(0x98), 10, 0x38, a_with([](TaskImage &t) { t.es = 0x38; }));
    ts("ts-fs-np", tsj(0x98), 11, 0x28, a_with([](TaskImage &t) { t.fs = 0x28; }));
    ts("ts-gs-np", tsj(0x98), 11, 0x28, a_with([](TaskImage &t) { t.gs = 0x28; }));
    ts("ts-ds-null", tsj(0x98), 13, 0, a_with([](TaskImage &t) { t.ds = 0; }, {0xa1, 0x00, 0x00, 0xf4}));
    // A fault after the commit of a switch an exception made: its error code
    // is pushed after the descriptors load, so a fault there is delivered
    // first; and through a task gate from an INT n.
    ts("ts-gp-gate-ds-np", [](Asm &a) { a.op({0x8b, 0x06, 0xff, 0xff}); }, 8, 0, a_with([](TaskImage &t) { t.ds = 0x28; }),
       {{13, gate(0x98, 0, 0x85)}});
    ts("ts-int-gate-cs-np", [](Asm &a) { a.op({0xcd, 0x2e}); }, 11, 0x58, a_with([](TaskImage &t) { t.cs = 0x58; }),
       {{0x2e, gate(0x98, 0, 0x85)}});
    // EIP past the new CS's limit: the 386 checks no limit there, and the
    // new task's first fetch faults; Bochs checks it within the switch
    // (fetch_rule takes the RTL's next event in).
    ts("ts-eip-past", tsj(0x98), 13, 0, a_with([](TaskImage &t) { t.eip = 0x12345; }));
    // A V86 task (VM in the new EFLAGS, IOPL 3) whose selectors name no
    // descriptor: INC BX; INT 2Eh through a DPL-3 task gate to A (or, CALLed,
    // to B), whose IRET returns to the V86 task; its HLT is #GP(0),
    // delivered from V86 mode to the default handler on C's ring-0 stack.
    {
        TaskImage c;
        c.eflags = 0x00023002; c.cs = 0x01a8; c.eip = 0; c.ss = 0x0300; c.gpr[4] = 0x0100;
        c.ds = 0xbeef; c.es = 0x1234; c.fs = 0xffff; c.gs = 0x0001;
        ts("ts-v86-task", tsj(0xb8), 13, 0, with({task(0x2700, c, {0x43, 0xcd, 0x2e, 0x43, 0xf4}), task(0x2600, a_img, IRET1)}),
           {{0x2e, gate(0x98, 0, 0xe5)}});
        ts("ts-v86-task-call", tsc(0xb8), 13, 0, with({task(0x2700, c, {0x43, 0xcd, 0x2e, 0x43, 0xf4}),
                                                          task(0x2680, b_img, IRET1)}), {{0x2e, gate(0xa0, 0, 0xe5)}});
        // CPL 3 and back, as CWSDPMI: JMP to a DPL-3 TSS whose CS is DPL 3,
        // and JMP back through a DPL-3 task gate to 38h, available again.
        TaskImage d;
        d.cs = 0x73; d.ss = 0x6b; d.ds = 0x6b; d.es = 0; d.fs = 0; d.gs = 0; d.eip = 0x1a80; d.gpr[4] = 0x0c00;
        ts("ts-cpl3-and-back", tsj(0xb8), -1, -1, task(0x2700, d, {0x43, 0xea, 0x00, 0x00, 0xc0, 0x00}));
    }
    // Divergences the RTL runs alone. The 386 loads CS before the data
    // segments (TASK_FINAL_PM, 7B3-7CE), where Bochs loads CS last, so with
    // CS null and DS not present it raises #TS(0), Bochs #NP(28h); and it
    // checks SS's privilege before its presence (TST_DES_SS), so an SS not
    // present with an RPL not CS's is #TS, Bochs's #SS. An exception into a
    // task with EIP past CS's limit: Bochs's #GP(0) is within the
    // exception's delivery (EXT set: 1), the 386's at the fetch after it (0).
    ts("ts-cs-before-ds", tsj(0x98), 10, 0, a_with([](TaskImage &t) { t.cs = 0; t.ds = 0x28; }), {}, {}, 0x38, true);
    ts("ts-ss-dpl-before-p", tsj(0x98), 10, 0x28, a_with([](TaskImage &t) { t.ss = 0x2b; }), {}, {}, 0x38, true);
    ts("ts-ud-gate-eip-past", [](Asm &a) { a.op({0x8e, 0xc8}); }, 13, 0, a_with([](TaskImage &t) { t.eip = 0x12345; }),
       {{6, gate(0x98, 0, 0x85)}}, {}, 0x38, true);
    // Breakpoints and single step (Phase 5's fifth slice). Each arms what it
    // needs with MOV DRn (arm: DRn's address, then DR7), most stop at the
    // #DB the default gate's HLT takes (ending 1), where DR6 and the frame
    // are compared; past_db cases go on through vector 1 to a handler in
    // 32-bit code at 18h:1B00h that copies DR6 to ESI, sets RF in its
    // frame and returns (MOV ESI, DR6; OR dword [ESP+8], RF; IRETD).
    {
        auto mov_eax = [](Asm &a, uint32_t v) { a.op({0x66, 0xb8}); a.d(v); };
        auto mov_dr = [](Asm &a, unsigned n) { a.op({0x0f, 0x23, uint8_t(0xc0 | n << 3)}); };
        // DR7's fields for breakpoint n: en (1 L, 2 G, 3 both), R/W, LEN.
        auto f7 = [](unsigned n, unsigned en, unsigned rw, unsigned len) {
            return uint32_t(en) << (2 * n) | uint32_t(rw | len << 2) << (16 + 4 * n);
        };
        auto arm = [=](Asm &a, unsigned n, uint32_t address) { mov_eax(a, address); mov_dr(a, n); };
        auto dr7 = [=](Asm &a, uint32_t v) { mov_eax(a, v | 0x400); mov_dr(a, 7); };
        // A later address: arm_at's MOV EAX's immediate, patched by here().
        auto arm_at = [=](Asm &a, unsigned n) { const size_t at = a.here() + 2; arm(a, n, 0); return at; };
        auto patch = [](Asm &a, size_t at, uint32_t v) { for (int i = 0; i < 4; ++i) a.b[at + i] = uint8_t(v >> (8 * i)); };
        auto here = [](Asm &a) { return CODE + uint32_t(a.here()); };
        auto set_tf = [](Asm &a) { a.op({0x9c, 0x5b, 0x80, 0xcf, 0x01, 0x53, 0x9d}); };  // PUSHF; POP BX; OR BH, 1; PUSH BX; POPF
        auto clear_tf = [](Asm &a) { a.op({0x9c, 0x5b, 0x80, 0xe7, 0xfe, 0x53, 0x9d}); };
        const std::pair<uint32_t, std::vector<uint8_t>> rf_handler{
            0x1b00, {0x0f, 0x21, 0xf6, 0x81, 0x4c, 0x24, 0x08, 0x00, 0x00, 0x01, 0x00, 0xcf}};
        const uint64_t rf_gate = gate(0x18, 0x1b00, 0x8e);
        auto db = [&](const char *label, std::function<void(Asm &)> body, int ending, bool real = false,
                      bool past = false, bool window = false, int soft = -1) {
            Case c{label, body, ending, -1, {}, real, soft};
            if (past) {
                c.gates = {{1, rf_gate}};
                c.places = {rf_handler};
                c.past_db = true;
            }
            c.window = window;
            cases.push_back(c);
        };
        // Instruction breakpoints: DR0 (L0) and DR1 (disabled) at INC AX:
        // #DB before it, B0 and B1 (a disabled match reported too); with
        // DR6's B2 set first, kept (the 386 never clears DR6: dr6_rule).
        auto ibp = [=](Asm &a, unsigned en, uint32_t b6) {
            if (b6) { mov_eax(a, b6); a.op({0x0f, 0x23, 0xf0}); }                   // MOV DR6, EAX
            const size_t d1 = arm_at(a, 1), d0 = arm_at(a, 0);
            dr7(a, f7(0, en, 0, 0));
            patch(a, d1, here(a)); patch(a, d0, here(a));
            a.op({0x40});
        };
        db("db-ibp", [=](Asm &a) { ibp(a, 1, 0); }, 1);
        // GD's #DB with DR6's B1 and BS set first: BD joins them.
        db("db-gd-sticky", [=](Asm &a) {
            mov_eax(a, 0x4002); a.op({0x0f, 0x23, 0xf0});                         // MOV DR6, B1 | BS
            dr7(a, 0x2000); a.op({0x0f, 0x21, 0xc3});                             // GD; MOV EBX, DR0
        }, 1);
        db("db-ibp-g0-sticky", [=](Asm &a) { ibp(a, 2, 0x4); }, 1);
        db("db-real-ibp", [=](Asm &a) { ibp(a, 3, 0); }, 1, true);
        // LEN 01 at the instruction's address plus one (an even address):
        // LEN's mask matches it, as Bochs's; LEN 00 one byte in does not.
        db("db-ibp-len2", [=](Asm &a) {
            const size_t d0 = arm_at(a, 0);
            dr7(a, f7(0, 1, 0, 1));
            if (here(a) & 1) a.op({0x90});
            patch(a, d0, here(a) + 1);
            a.op({0x40});
        }, 1);
        db("db-ibp-mid", [=](Asm &a) {
            const size_t d0 = arm_at(a, 0);
            dr7(a, f7(0, 1, 0, 0));
            patch(a, d0, here(a) + 1);
            a.op({0x66, 0x40});                                                      // INC EAX
        }, -1);
        // After a MOV SS that shadows it, an instruction's breakpoint is
        // passed over (Bochs's BX_INHIBIT_DEBUG).
        db("db-ibp-movss", [=](Asm &a) {
            const size_t d0 = arm_at(a, 0); dr7(a, f7(0, 1, 0, 0));
            a.op({0x8c, 0xd0, 0x8e, 0xd0}); patch(a, d0, here(a)); a.op({0x40});
        }, -1);
        // Ahead of the instruction's own fault: #UD (MOV CS, AX), #GP(0).
        db("db-ibp-ud", [=](Asm &a) {
            const size_t d0 = arm_at(a, 0); dr7(a, f7(0, 1, 0, 0)); patch(a, d0, here(a)); a.op({0x8e, 0xc8});
        }, 1);
        db("db-ibp-gp", [=](Asm &a) {
            const size_t d0 = arm_at(a, 0); dr7(a, f7(0, 1, 0, 0)); patch(a, d0, here(a)); a.op({0x8b, 0x06, 0xff, 0xff});
        }, 1);
        // RF: the handler sets RF in its frame; the instruction then runs
        // with no #DB, and RF clears as it completes, so DR1's breakpoint on
        // the next takes its #DB too.
        db("db-ibp-rf", [=](Asm &a) {
            const size_t d0 = arm_at(a, 0), d1 = arm_at(a, 1);
            dr7(a, f7(0, 1, 0, 0) | f7(1, 2, 0, 0));
            patch(a, d0, here(a)); a.op({0x40});
            patch(a, d1, here(a)); a.op({0x43});
        }, -1, false, true);
        // RF also clears when INTO's taken JNO ends the instruction, although
        // that uop is not end_of_instruction. The handler sets RF before INTO;
        // with OF clear, DR1's next-instruction breakpoint must then fire.
        db("db-ibp-rf-into-no-overflow", [=](Asm &a) {
            const size_t d0 = arm_at(a, 0), d1 = arm_at(a, 1);
            dr7(a, f7(0, 1, 0, 0) | f7(1, 2, 0, 0));
            a.op({0x31, 0xc0});                                                     // XOR EAX, EAX; OF = 0
            patch(a, d0, here(a)); a.op({0xce});                                   // INTO, no-overflow path
            patch(a, d1, here(a)); a.op({0x43});
        }, -1, false, true);
        // REPNE SCASB ends on its first equal byte with ECX still nonzero.
        // RF must clear at that taken compare-condition boundary so DR1's
        // breakpoint on the following instruction fires.
        db("db-ibp-rf-repne-scas-early", [=](Asm &a) {
            const size_t d0 = arm_at(a, 0), d1 = arm_at(a, 1);
            dr7(a, f7(0, 1, 0, 0) | f7(1, 2, 0, 0));
            a.op({0xbf}); a.d(0x100);                                              // EDI = 0100h
            a.op({0xb0, 0x00});                                                    // AL = 0
            a.op({0xc6, 0x05}); a.d(0x100); a.op({0x00});                         // [0100h] = 0
            a.op({0xb9}); a.d(3);                                                  // ECX = 3
            patch(a, d0, here(a)); a.op({0xf2, 0xae});                            // REPNE SCASB
            patch(a, d1, here(a)); a.op({0x43});
        }, -1, false, true);
        // RF over an instruction that reads the MMIO window: LDS SI,
        // FS:[0A0000h] (FS 20h, flat). Its first uop, matched, reads nothing
        // (M1), RF makes it a replay, and the instruction then runs with each
        // device byte read once.
        db("db-ibp-rf-replay", [=](Asm &a) {
            a.ax(0x20); a.op({0x8e, 0xe0});                                         // MOV FS, 20h
            const size_t d0 = arm_at(a, 0); dr7(a, f7(0, 1, 0, 0));
            patch(a, d0, here(a));
            a.op({0x67, 0x64, 0xc5, 0x35}); a.d(MMIO_LO);                          // LDS SI, FS:[0A0000h]
            a.op({0x43});
        }, -1, false, true, true);
        // Data breakpoints, a trap after the access's instruction.
        auto dbp = [=](Asm &a, unsigned n, uint32_t address, unsigned rw, unsigned len) {
            arm(a, n, address); dr7(a, f7(n, 1, rw, len));
        };
        db("db-dbp-write-word", [=](Asm &a) { dbp(a, 2, 0x108, 1, 1); a.op({0xa3, 0x07, 0x01, 0x40}); }, 1);    // MOV [107h], AX
        db("db-dbp-read-not-w", [=](Asm &a) {
            dbp(a, 2, 0x108, 1, 0); a.op({0xa1, 0x08, 0x01, 0x40, 0xa2, 0x08, 0x01, 0x40});  // MOV AX, [108h]; INC; MOV [108h], AL
        }, 1);
        db("db-dbp-rw-read", [=](Asm &a) { dbp(a, 2, 0x10a, 3, 3); a.op({0xa0, 0x0b, 0x01, 0x40}); }, 1);       // MOV AL, [10Bh]
        db("db-dbp-len8", [=](Asm &a) { dbp(a, 3, 0x10f, 1, 2); a.op({0xa3, 0x0e, 0x01, 0x40}); }, 1);          // word at 10Eh
        db("db-dbp-straddle", [=](Asm &a) { dbp(a, 1, 0x110, 3, 3); a.op({0x66, 0xa1, 0x0e, 0x01, 0x40}); }, 1);  // dword at 10Eh
        db("db-dbp-miss", [=](Asm &a) {
            dbp(a, 0, 0x110, 1, 0); arm(a, 1, 0x10e);                               // DR1 at 10Eh, disabled R/W 00
            a.op({0xa3, 0x0e, 0x01, 0x40});
        }, -1);
        db("db-dbp-rmw", [=](Asm &a) { dbp(a, 0, 0x120, 1, 0); a.op({0x80, 0x06, 0x20, 0x01, 0x05, 0x40}); }, 1);  // ADD byte [120h], 5
        db("db-dbp-push", [=](Asm &a) { dbp(a, 0, 0x0efe, 1, 1); a.op({0x50, 0x40}); }, 1);                       // PUSH AX at SP 0F00h
        db("db-dbp-xchg", [=](Asm &a) { dbp(a, 0, 0x120, 3, 0); a.op({0x86, 0x06, 0x20, 0x01, 0x40}); }, 1);    // XCHG [120h], AL
        // Inside a REP string: the trap after the element that hits, with RF
        // set in its frame and the string's registers stepped that far.
        db("db-dbp-rep-stos", [=](Asm &a) {
            dbp(a, 0, 0x124, 1, 0); a.op({0xbf, 0x20, 0x01, 0xb9, 0x08, 0x00, 0xfc, 0xf3, 0xaa, 0x40});
        }, 1);
        db("db-dbp-rep-lods-down", [=](Asm &a) {
            dbp(a, 0, 0x135, 3, 0); a.op({0xbe, 0x3a, 0x01, 0xb9, 0x0a, 0x00, 0xfd, 0xf3, 0xac, 0x40});
        }, 1);
        db("db-dbp-rep-movs-dst", [=](Asm &a) {
            dbp(a, 3, 0x146, 1, 1);
            a.op({0xbe, 0x00, 0x01, 0xbf, 0x40, 0x01, 0xb9, 0x06, 0x00, 0xfc, 0xf3, 0xa5, 0x40});   // REP MOVSW
        }, 1);
        db("db-real-dbp-rep", [=](Asm &a) {
            dbp(a, 0, 0x124, 1, 0); a.op({0xbf, 0x20, 0x01, 0xb9, 0x08, 0x00, 0xfc, 0xf3, 0xaa, 0x40});
        }, 1, true);
        // MOV SS, [120h] reading DR0's field: the shadow carries the trap to
        // the next instruction's end; an INT n there drops it (Bochs's
        // interrupt()), its pushes elsewhere.
        auto ss_word = [](Asm &a) { a.op({0xc7, 0x06, 0x20, 0x01, 0x10, 0x00}); };  // MOV word [120h], 10h
        db("db-dbp-movss", [=](Asm &a) { ss_word(a); dbp(a, 0, 0x120, 3, 1); a.op({0x8e, 0x16, 0x20, 0x01, 0x40}); }, 1);
        db("db-dbp-movss-int", [=](Asm &a) {
            ss_word(a); dbp(a, 0, 0x120, 3, 1); a.op({0x8e, 0x16, 0x20, 0x01, 0xcd, 0x20, 0x43});
        }, -1, false, false, false, 0x20);
        // A descriptor's read matches a data breakpoint as any access does
        // (Bochs's system_read): MOV DS, 10h with DR0 over GDT entry 10h.
        db("db-dbp-gdt", [=](Asm &a) { dbp(a, 0, GDT + 0x10, 3, 3); arm(a, 1, GDT + 0x14); a.ax(0x10); a.op({0x8e, 0xd8, 0x40}); }, 1);
        // A data breakpoint's trap between a REP string's elements reports
        // no match of the string's own address (RF, as Bochs's REP sets it):
        // DR1, disabled, on the REP STOSB.
        db("db-dbp-rep-own", [=](Asm &a) {
            const size_t d1 = arm_at(a, 1);
            dbp(a, 0, 0x124, 1, 0);
            a.op({0xbf, 0x20, 0x01, 0xb9, 0x08, 0x00, 0xfc});
            patch(a, d1, here(a)); a.op({0xf3, 0xaa, 0x40});
        }, 1);
        // A data breakpoint's trap goes on to the next: the handler returns,
        // a second hit traps again, and DR6 holds both B bits.
        db("db-dbp-twice", [=](Asm &a) {
            dbp(a, 0, 0x120, 1, 0); arm(a, 1, 0x122); dr7(a, f7(0, 1, 1, 0) | f7(1, 1, 1, 0));
            a.op({0xa2, 0x20, 0x01, 0x40, 0xa2, 0x22, 0x01, 0x40});
        }, -1, false, true);
        // Single step: TF set by POPF traps after the instruction after it
        // (BS), not after the POPF.
        db("db-tf", [=](Asm &a) { set_tf(a); a.op({0x40}); }, 1);
        db("db-real-tf", [=](Asm &a) { set_tf(a); a.op({0x40}); }, 1, true);
        // MOV SS and POP SS: the trap waits for the instruction after them.
        db("db-tf-movss", [=](Asm &a) { a.op({0x8c, 0xd0}); set_tf(a); a.op({0x8e, 0xd0, 0x40}); }, 1);
        db("db-tf-popss", [=](Asm &a) { a.op({0x16}); set_tf(a); a.op({0x17, 0x40}); }, 1);
        // INT n clears TF: its handler is not stepped, its IRET restores TF,
        // and the instruction after it traps. After POP SS, the trap the
        // shadow carried is dropped by the INT (Bochs's interrupt()).
        db("db-tf-int", [=](Asm &a) { a.op({0x16}); set_tf(a); a.op({0x17, 0xcd, 0x20, 0x43}); clear_tf(a); }, -1, false,
           true, false, 0x20);
        // A fault: no trap after it, its handler not stepped.
        db("db-tf-fault", [=](Asm &a) { set_tf(a); a.op({0x8e, 0xc8}); }, 6);
        // Every instruction stepped, a REP string by its elements, until a
        // POPF clears TF (which traps itself): the handler's IRETD goes on.
        db("db-tf-run", [=](Asm &a) {
            set_tf(a);
            a.op({0xbf, 0x20, 0x01, 0xb9, 0x03, 0x00, 0xfc, 0xf3, 0xaa, 0x40, 0xa2, 0x30, 0x01});
            clear_tf(a);
        }, -1, false, true);
        // The trap merges what else is due at that edge: the next
        // instruction's breakpoint (BS with B0), a data breakpoint's (BS
        // with B2), and a disabled breakpoint's match (B1, with DR0 enabled
        // elsewhere).
        db("db-tf-ibp", [=](Asm &a) {
            const size_t d0 = arm_at(a, 0); dr7(a, f7(0, 1, 0, 0));
            set_tf(a); a.op({0x40}); patch(a, d0, here(a)); a.op({0x43});
        }, 1);
        db("db-tf-dbp", [=](Asm &a) { dbp(a, 2, 0x108, 1, 1); set_tf(a); a.op({0xa3, 0x08, 0x01}); }, 1);
        db("db-tf-dbp-disabled", [=](Asm &a) {
            arm(a, 0, 0x5000); arm(a, 1, 0x108); dr7(a, f7(0, 1, 1, 0) | f7(1, 0, 1, 0));
            set_tf(a); a.op({0xa3, 0x08, 0x01});
        }, 1);
        // POPFD of an image with RF set: RF is clear once it completes (as
        // Bochs), so the next instruction's breakpoint is taken.
        db("db-popfd-rf", [=](Asm &a) {
            const size_t d0 = arm_at(a, 0); dr7(a, f7(0, 1, 0, 0));
            a.op({0x66, 0x9c, 0x89, 0xe5, 0x66, 0x81, 0x4e, 0x00}); a.d(0x10000);   // PUSHFD; MOV BP, SP; OR dword [BP], RF
            a.op({0x66, 0x9d}); patch(a, d0, here(a)); a.op({0x40});              // POPFD; INC AX
        }, 1);
        // TF with a disabled breakpoint's match and none enabled: BS alone
        // (Bochs compares nothing while no breakpoint is enabled).
        db("db-tf-none-enabled", [=](Asm &a) {
            arm(a, 1, 0x108); dr7(a, f7(1, 0, 1, 0)); set_tf(a); a.op({0xa3, 0x08, 0x01});
        }, 1);
        // TF from IRETD's image: no trap after the IRETD, one after the next.
        db("db-tf-iretd", [=](Asm &a) {
            a.op({0x66, 0x9c, 0x89, 0xe5, 0x66, 0x81, 0x4e, 0x00}); a.d(0x100);   // PUSHFD; MOV BP, SP; OR dword [BP], TF
            a.op({0x66, 0x6a, 0x08});                                              // PUSH dword 08h
            const size_t at = a.here();
            a.op({0x66, 0x68}); a.d(0); a.op({0x66, 0xcf});                        // PUSH next; IRETD
            patch(a, at + 2, here(a));
            a.op({0x40, 0x43});
        }, 1);
        // In V86 mode: an instruction breakpoint (armed before the IRETD
        // into it) and a POPF that sets TF (IOPL 3), each delivered to CPL 0.
        v86("db-v86-ibp", [=](Asm &a) { a.op({0x40, 0x40, 0x43}); }, 1, -1, 3);
        cases.back().body = [=](Asm &a) {
            const size_t d0 = arm_at(a, 0); dr7(a, f7(0, 1, 0, 0));
            to_v86(a, 0x38, 3, 0x0100);
            a.op({0x40}); patch(a, d0, here(a)); a.op({0x43});
        };
        v86("db-v86-tf", [=](Asm &a) { set_tf(a); a.op({0x40, 0x43}); }, 1, -1, 3);
    }
    // The T bit: a switch into a 386 TSS whose T bit (64h, bit 0) is set
    // traps before the new task's first instruction, with DR6.BT; JMP,
    // CALL, INT n through a task gate and IRET back to a task whose T bit
    // is set; none into a 286 TSS. DR7's global enable
    // stays across the switch and a local one does not: G0's breakpoint on
    // task A's first instruction faults there, L0's does not.
    const Places t_on{{0x2664, {0x01}}};
    ts("ts-tbit-jmp", tsj(0x98), 1, -1, with({task(0x2600, a_img, HLT1), t_on}));
    ts("ts-tbit-call", tsc(0x98), 1, -1, with({task(0x2600, a_img, IRET1), t_on}));
    ts("ts-tbit-iret", tsc(0x98), 1, -1, with({task(0x2600, a_img, IRET1), Places{{0x2564, {0x01}}}}));
    ts("ts-tbit-int-gate", [](Asm &a) { a.op({0xcd, 0x2e, 0x41}); }, 1, -1, with({task(0x2600, a_img, IRET1), t_on}),
       {{0x2e, gate(0x98, 0, 0x85)}}, {}, 0x38, false, 0x2e);
    ts("ts-tbit-286", tsj(0xa0), -1, -1, with({task(0x2680, b_img, HLT1), Places{{0x2680 + 0x2c, {0x01}}}}));
    auto g_or_l = [](unsigned en) {
        return [=](Asm &a) {
            a.op({0x66, 0xb8}); a.d(0x1a00); a.op({0x0f, 0x23, 0xc0});            // MOV DR0, 1A00h
            a.op({0x66, 0xb8}); a.d(0x400 | en); a.op({0x0f, 0x23, 0xf8});        // MOV DR7, en
            a.op({0xea, 0x00, 0x00, 0x98, 0x00});
        };
    };
    ts("ts-g0-kept", g_or_l(2), 1, -1, task(0x2600, a_img, HLT1));
    // TF set before a JMP to a TSS whose image has TF clear: the step the
    // JMP armed is dropped at the switch (Bochs's task_switch), so none.
    ts("ts-tf-jmp", [](Asm &a) { a.op({0x9c, 0x5b, 0x80, 0xcf, 0x01, 0x53, 0x9d, 0xea, 0x00, 0x00, 0x98, 0x00}); },
       -1, -1, task(0x2600, a_img, HLT1));
    ts("ts-l0-cleared", g_or_l(1), -1, -1, task(0x2600, a_img, HLT1));
    const char *only = std::getenv("FES_I386_CASE");
    for (const Case &c : cases) {
        if (only && std::string(only) != c.label) continue;
        Asm a;
        if (!c.real) {
            a.op({0xfa, 0x31, 0xc0, 0x8e, 0xd8});                // CLI; XOR AX, AX; MOV DS, AX
            a.op({0x0f, 0x01, 0x16}); a.w(0x2100);              // LGDT [2100h]
            a.op({0x0f, 0x01, 0x1e}); a.w(0x2108);              // LIDT [2108h]
            a.op({0x0f, 0x20, 0xc0, 0x0c, 0x01, 0x0f, 0x22, 0xc0});  // MOV EAX, CR0; OR AL, 1; MOV CR0, EAX
            const size_t jmp_pm = a.here();
            a.op({0xea}); a.w(0); a.w(0x08);                    // JMP 08h:pm
            const uint16_t pm = uint16_t(CODE + a.here());
            a.b[jmp_pm + 1] = uint8_t(pm); a.b[jmp_pm + 2] = uint8_t(pm >> 8);
            a.op({0xb8, 0x10, 0x00, 0x8e, 0xd8, 0x8e, 0xc0, 0x8e, 0xe0, 0x8e, 0xe8, 0x8e, 0xd0});  // DS ES FS GS SS 10h
            a.op({0xbc, 0x00, 0x0f});                           // MOV SP, 0F00h
        }
        c.body(a);
        a.op({0xf4});
        std::vector<std::pair<uint32_t, uint8_t>> image;
        for (size_t i = 0; i < a.b.size(); ++i) image.emplace_back(CODE + uint32_t(i), a.b[i]);
        // The TSSs' ring-0 stacks: SS0 10h, ESP0 0E00h (a tail may replace them).
        for (auto [address, value] : {std::pair{0x2504u, 0x00}, {0x2505u, 0x0e}, {0x2508u, 0x10}, {0x2582u, 0x00},
                                      {0x2583u, 0x0e}, {0x2584u, 0x10}})
            image.emplace_back(address, uint8_t(value));
        for (size_t i = 0; i < c.tail.size(); ++i) image.emplace_back(c.at + uint32_t(i), c.tail[i]);
        // The LDT before the places, so a case can place its own entry there.
        for (unsigned n = 0; n < 4; ++n)
            for (unsigned i = 0; i < 8; ++i) image.emplace_back(LDT + 8 * n + i, uint8_t(ldt[n] >> (8 * i)));
        for (const auto &[place, bytes] : c.places)
            for (size_t i = 0; i < bytes.size(); ++i) image.emplace_back(place + uint32_t(i), bytes[i]);
        std::vector<uint64_t> table(std::begin(gdt), std::end(gdt));
        for (auto [n, d] : c.descs) table[n] = d;
        table.insert(table.end(), c.more_gdt.begin(), c.more_gdt.end());
        const unsigned gdt_entries = unsigned(table.size());
        for (unsigned n = 0; n < gdt_entries; ++n)
            for (unsigned i = 0; i < 8; ++i) image.emplace_back(GDT + 8 * n + i, uint8_t(table[n] >> (8 * i)));
        std::array<uint64_t, 48> idt;
        for (unsigned v = 0; v < 48; ++v) idt[v] = gate(0x08, 0x1800, 0x8e);
        idt[0x20] = gate(0x08, 0x1810, 0x86);
        idt[0x21] = gate(0x08, 0x1800, 0x0e);
        idt[0x22] = desc(0, 0xffff, 0x92, false, false);
        idt[0x23] = gate(0x00, 0x1800, 0x8e);
        idt[0x24] = gate(0x10, 0x1800, 0x8e);
        idt[0x25] = gate(0x58, 0x1800, 0x8e);
        idt[0x26] = gate(0x40, 0x2000, 0x8e);
        idt[0x27] = gate(0x08, 0x1800, 0x8f);
        idt[0x28] = gate(0x38, 0, 0x85);
        idt[0x29] = gate(0x18, 0x1820, 0x8f);
        idt[0x2a] = gate(0x18, 0x1820, 0xee);
        idt[0x2b] = gate(0x08, 0x1800, 0xee);
        idt[0x2c] = gate(0x08, 0x1810, 0xe6);
        idt[0x2d] = gate(0x08, 0x1800, 0xe6);
        for (auto [v, g] : c.gates) idt[v] = g;
        for (unsigned v = 0; v < 48; ++v)
            for (unsigned i = 0; i < 8; ++i) image.emplace_back(IDT + 8 * v + i, uint8_t(idt[v] >> (8 * i)));
        for (unsigned i = 0; i < 6; ++i) {
            image.emplace_back(0x2100 + i, uint8_t((uint64_t(GDT) << 16 | (8 * gdt_entries - 1)) >> (8 * i)));
            image.emplace_back(0x2108 + i, uint8_t((uint64_t(IDT) << 16 | (48 * 8 - 1)) >> (8 * i)));
            image.emplace_back(0x2110 + i, uint8_t(uint64_t(0x3ff) >> (8 * i)));
        }
        image.emplace_back(0x1800, 0xf4);                                    // HLT
        image.emplace_back(0x1810, 0x40);                                    // INC AX
        image.emplace_back(0x1811, 0xcf);                                    // IRET
        image.emplace_back(0x1820, 0xcf);                                    // IRETD (32-bit code)
        const uint8_t subs[] = {0x40, 0xca, 0x00, 0x00, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0,   // 1900h: INC AX; RETF 0
                                0x40, 0x66, 0xca, 0x04, 0x00, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0,  // 1910h: INC AX; RETF 4
                                0x00, 0x19, 0x08, 0x00, 0, 0, 0, 0, 0x00, 0x00, 0x88, 0x00,     // 1920h: 08h:1900h; 1928h: 88h:0
                                0, 0, 0, 0,
                                0x89, 0xe5, 0x8b, 0x4e, 0x04, 0x8b, 0x56, 0x06, 0xca, 0x04, 0x00,  // 1930h (16-bit)
                                0, 0, 0, 0, 0,
                                0x40, 0x89, 0xe3, 0xcb, 0, 0, 0, 0,                              // 1940h (32-bit)
                                0x89, 0xe5, 0x8b, 0x4d, 0x08, 0x8b, 0x55, 0x10, 0xca, 0x0c, 0x00,  // 1948h (32-bit)
                                0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0,
                                0x66, 0xca, 0x04, 0x00, 0, 0, 0, 0,                              // 1960h (16-bit): RETFD 4
                                0x66, 0xca, 0x04, 0x00, 0, 0, 0, 0,                              // 1968h (32-bit): RETF 4
                                0xca, 0x7c, 0x00};                                               // 1970h (32-bit): RETF 124
        for (unsigned i = 0; i < sizeof subs; ++i) image.emplace_back(0x1900 + i, subs[i]);
        // The real-mode cases' #UD: the vector table's entry at the HLT; #GP,
        // INT 60h and INT 61h for the CS-limit ones.
        for (auto [vector, entry] : {std::pair{1u, 0x00001800u}, {6u, 0x00001800u}, {13u, 0x01800000u}, {0x60u, 0x00003000u},
                                     {0x61u, 0x01800004u}})
            for (unsigned i = 0; i < 4; ++i) image.emplace_back(vector * 4 + i, uint8_t(entry >> (8 * i)));
        image.emplace_back(0x1804, 0xf4);                                    // HLT (INT 61h's)
        for (auto [address, value] : image) {
            bus.ram[address] = rtl.poke(address, value);
            oracle.invalidate(address, 1);
        }
        State state;
        for (int k = 0; k < 6; ++k) state.seg[k] = fes_i386::real_mode_segment(0);
        state.eip = CODE;
        state.gpr[fes_i386::REG_ESP] = 0x0f00;
        state.cr0 = 0x7ffffff0;
        if (c.window) set_window(oracle, bus, rtl, true);
        oracle.reset();
        oracle.set_state(state);
        rtl.start(state);
        Mismatches out;
        Outcome outcome;
        const std::string label = c.label;
        const uint64_t nmis_before = summary.nmis;
        if (c.rtl_alone) {
            // The RTL alone, to its HLT: the last vector it delivered.
            for (int n = 0; n < 64 && !rtl.stopped(); ++n) {
                const Rtl::Event event = rtl.next();
                if (event != Rtl::Event::Retired) {
                    out.add(label + ".event", 0, uint32_t(event));
                    break;
                }
                if (rtl.top.trace_exception) outcome.exception = int(rtl.top.trace_vector);
            }
            outcome.halted = rtl.stopped();
            if (c.ending >= 0 && outcome.exception == c.ending && c.alone_frame) {
                // A 386 gate's frame from 10h:0F00h: the error code, EIP and CS.
                const State s = rtl.state();
                const uint32_t at = s.seg[fes_i386::SEG_SS].base + (s.gpr[fes_i386::REG_ESP] & 0xffff);
                auto dword = [&](uint32_t p) {
                    return rtl.ram[p] | uint32_t(rtl.ram[p + 1]) << 8 | uint32_t(rtl.ram[p + 2]) << 16
                         | uint32_t(rtl.ram[p + 3]) << 24;
                };
                if (dword(at + 4) != c.rtl_alone_eip) out.add(label + ".frame-eip", c.rtl_alone_eip, dword(at + 4));
                if (uint16_t(dword(at + 8)) != c.rtl_alone_cs) out.add(label + ".frame-cs", c.rtl_alone_cs, dword(at + 8) & 0xffff);
                if (!outcome.halted) out.add(label + ".handler-halt", 1, 0);
            }
        } else {
            try {
                Irq directed_irq;
                Irq *irq = nullptr;
                if (!c.nmi_pulses.empty()) {
                    directed_irq.directed_nmi_only = true;
                    directed_irq.directed_nmi_points = c.nmi_pulses;
                    directed_irq.pm_idt = IDT;
                    directed_irq.pm_idt_limit = 48 * 8 - 1;
                    directed_irq.pm_gates = idt;
                    directed_irq.pm_h32 = directed_irq.pm_h16 = 0x1b10;
                    directed_irq.pm_nmi_alt_gate = c.nmi_gate_alt;
                    directed_irq.pm_nmi_alt_gate_valid = c.nmi_gate_alt != 0;
                    directed_irq.pm_nmi_handler_bytes = c.nmi_handler_bytes;
                    irq = &directed_irq;
                }
                debug_programs = c.past_db;
                outcome = lockstep(oracle, bus, rtl, entries, Fields{}, c.nmi_pulses.empty() && !c.past_db ? 64 : 256,
                                   c.stop_at_exception, summary, out, CODE + uint32_t(a.b.size()), irq);
                debug_programs = false;
            } catch (const std::exception &error) {
                out.add(label + ".oracle-error:" + error.what(), 0, 1);
                oracle.reset();
            }
        }
        const State s = rtl.state();
        if (c.expected_cr2 >= 0 && s.cr2 != uint32_t(c.expected_cr2))
            out.add(label + ".cr2", uint32_t(c.expected_cr2), s.cr2);
        if (c.ending == -1) {
            if (!outcome.halted) out.add(label + ".halt", 1, 0);
            if (outcome.exception >= 0) out.add(label + ".exception", 0xff, uint32_t(outcome.exception));
            if (outcome.interrupt != c.soft) out.add(label + ".interrupt", uint32_t(c.soft), uint32_t(outcome.interrupt));
        } else if (c.ending == -2) {
            if (!outcome.shutdown) out.add(label + ".shutdown", 1, 0);
        } else if (c.ending == -3) {
            if (outcome.unbuilt < 0) out.add(label + ".unbuilt", 1, 0);
        } else {
            if (outcome.exception != c.ending)
                out.add(label + ".exception", uint32_t(c.ending), outcome.exception < 0 ? 0xffu : uint32_t(outcome.exception));
            // The error code: the frame's last push, at SS:ESP.
            if (c.error >= 0 && outcome.exception == c.ending) {
                const uint32_t at = s.seg[fes_i386::SEG_SS].base + (s.gpr[fes_i386::REG_ESP] & 0xffff);
                const uint32_t got = rtl.ram[at] | uint32_t(rtl.ram[at + 1]) << 8;
                if (got != uint32_t(c.error)) out.add(label + ".error-code", uint32_t(c.error), got);
            }
        }
        if (c.expect_halt && !outcome.halted) out.add(label + ".halt-after-exception", 1, 0);
        if (c.expected_nmis >= 0 && summary.nmis - nmis_before != uint64_t(c.expected_nmis))
            out.add(label + ".nmis", uint64_t(c.expected_nmis), summary.nmis - nmis_before);
        end_run(bus, rtl, outcome.halted, out);
        summary.cycles += rtl.cycles;
        rtl.cycles = 0;
        for (auto [address, value] : image) {
            bus.ram[address] = rtl.poke(address, 0);
            oracle.invalidate(address, 1);
        }
        for (uint32_t address : rtl.written) {
            if (address < RAM_BYTES) bus.ram[address] = rtl.poke(address, 0);
            oracle.invalidate(address, 1);
        }
        rtl.written.clear();
        if (c.window) set_window(oracle, bus, rtl, false);
        ++summary.runs;
        if (out.items.empty()) {
            ++summary.passed;
        } else {
            ++summary.failed;
            std::cout << "FAIL pmode:" << label;
            for (const auto &item : out.items) std::cout << ' ' << item;
            std::cout << '\n';
        }
    }
    return 0;
}

// ---- Paging (directed) -------------------------------------------------------------
// docs/i386-cpu-design.md's Paging, which no corpus covers before test386's
// POST 11. Each case enters protected mode from 0000:1000 as run_pmode_cases
// does, with CR3 at a page directory at 8000h, then runs 32-bit flat code
// (CS 18h, DS, ES, FS, GS and SS 20h, ESP 0F00h) with paging on. PDE 0 maps
// 0-4 MiB through the table at 9000h, PDE 1 4-8 MiB through A000h (empty);
// pages 0-0Fh are identity-mapped user pages (the code, the tables, the
// stacks); a case maps its own pages (ptes, pdes) and memory (mem). The
// ring-3 cases IRETD to CS 7Bh and SS 83h (flat, DPL 3) with ESP 0D00h after
// LTR 38h (SS0 10h, ESP0 0E00h), load DS and ES with 83h and end in INT 2Bh.
// Every retirement is compared with Bochs, CR2 among it; a fault's vector,
// error code and CR2 are checked apart, and A and D through the PTEs the
// case reads back into registers.
int run_paging_cases(fes_i386::Oracle &oracle, OracleBus &bus, Rtl &rtl, const std::vector<Entry> &entries,
                     Summary &summary) {
    struct Asm {
        std::vector<uint8_t> b;
        void op(std::initializer_list<uint8_t> bytes) { b.insert(b.end(), bytes); }
        void w(uint16_t v) { b.push_back(uint8_t(v)); b.push_back(uint8_t(v >> 8)); }
        void d(uint32_t v) { w(uint16_t(v)); w(uint16_t(v >> 16)); }
        size_t here() const { return b.size(); }
        // 32-bit code.
        void ld8(uint32_t a) { op({0xa0}); d(a); }                     // MOV AL, [a]
        void ld32(uint32_t a) { op({0xa1}); d(a); }                    // MOV EAX, [a]
        void st8(uint32_t a) { op({0xa2}); d(a); }                     // MOV [a], AL
        void st32(uint32_t a) { op({0xa3}); d(a); }                    // MOV [a], EAX
        void ldr(uint8_t reg, uint32_t a) { op({0x8b, uint8_t(0x05 | reg << 3)}); d(a); }  // MOV r32, [a]
        void sti32(uint32_t a, uint32_t v) { op({0xc7, 0x05}); d(a); d(v); }               // MOV dword [a], v
        void sti8(uint32_t a, uint8_t v) { op({0xc6, 0x05}); d(a); b.push_back(v); }       // MOV byte [a], v
        void mov(uint8_t reg, uint32_t v) { b.push_back(uint8_t(0xb8 + reg)); d(v); }       // MOV r32, v
        void jmp(uint32_t from_base, uint32_t to) {                                         // JMP rel32 to linear to
            op({0xe9}); d(to - (from_base + uint32_t(here()) + 4));
        }
    };
    constexpr uint32_t CODE = 0x1000, GDT = 0x2000, IDT = 0x3000, LDT = 0x7000, PD = 0x8000, PT0 = 0x9000, PT1 = 0xa000;
    constexpr uint8_t EAX = 0, ECX = 1, EDX = 2, EBX = 3, EBP = 5, ESI = 6, EDI = 7;
    auto desc = [](uint32_t base, uint32_t limit, uint8_t ar, bool g, bool db) {
        return uint64_t(limit & 0xffff) | uint64_t(base & 0xffff) << 16 | uint64_t((base >> 16) & 0xff) << 32
             | uint64_t(ar) << 40 | uint64_t((limit >> 16) & 0xf) << 48 | uint64_t(db) << 54 | uint64_t(g) << 55
             | uint64_t(base >> 24) << 56;
    };
    auto gate = [](uint16_t sel, uint32_t off, uint8_t ar) {
        return (off & 0xffff) | uint64_t(sel) << 16 | uint64_t(ar) << 40 | uint64_t(off >> 16) << 48;
    };
    constexpr unsigned GDT_ENTRIES = 17;
    const uint64_t gdt[GDT_ENTRIES] = {0, desc(0, 0xffff, 0x9b, false, false), desc(0, 0xffff, 0x93, false, false),
                              desc(0, 0xfffff, 0x9b, true, true), desc(0, 0xfffff, 0x93, true, true),
                              desc(0, 0xffff, 0x13, false, false), desc(LDT, 0x1f, 0x82, false, false),
                              desc(0x2500, 0x67, 0x89, false, false), desc(0, 0xff, 0x93, false, true),
                              desc(0x10000, 0xffff, 0x93, false, false), desc(0, 0xffff, 0xfb, false, false),
                              desc(0, 0xfffff, 0x91, true, true), 0, 0, 0,
                              desc(0, 0xfffff, 0xfb, true, true), desc(0, 0xfffff, 0xf3, true, true)};
    const uint64_t ldt[4] = {0, desc(0x5000, 0xffff, 0x93, false, false), desc(0, 0xffff, 0x9b, false, false),
                             desc(0, 0xfffff, 0xf3, true, true)};
    // ending: -1 HLT (after software interrupt soft, if not -1), -2
    // shutdown, else the vector, with its error code if not -1 and CR2 if
    // not -1. together: one MOV CR0 sets PE and PG (32RTM's); r3: the body
    // runs at CPL 3; gpr: registers the body starts with.
    struct Case { const char *label; std::function<void(Asm &, uint32_t)> body; int ending; int error; int64_t cr2;
                  std::vector<std::pair<uint32_t, uint32_t>> ptes; std::vector<std::pair<uint32_t, uint32_t>> pdes = {};
                  std::vector<std::pair<uint32_t, std::vector<uint8_t>>> mem = {}; bool r3 = false; int soft = -1;
                  bool together = false; std::vector<std::pair<unsigned, uint64_t>> gates = {}; bool a20m = false;
                  // through: the run goes on past exceptions, to its HLT.
                  bool through = false;
                  // Bochs uses a write translation for ARPL's initial read;
                  // the 386 uses a read. Run those distinguishing cases alone.
                  bool rtl_alone = false; int pte_ad = -1; int word = -1; int zf = -1;
                  // x87: the 387 is fitted (ET set, the oracle's AT 387) and its
                  // state compared from x87_compare_from, which the body sets
                  // after its prologue; pf_log: the (CR2, error code) pairs the
                  // case's #PF handler must have logged.
                  bool x87 = false; std::vector<std::array<uint32_t, 3>> pf_log = {}; };
    const uint32_t P = 0x01, W = 0x02, U = 0x04, A = 0x20, D = 0x40;
    auto pte = [](uint32_t page) { return PT0 + 4 * page; };
    // V86 mode under paging (Phase 5's slice 3): from CPL 0, LTR 38h and an
    // IRETD to V86 mode at 0100:IP (the code after it), SS 00C0h, SP 0100h,
    // DS 0200h, ES 0300h, FS 0400h, GS 0500h, IOPL 3 and IF set. Its
    // accesses are user ones; a delivery's reads and the ring-0 stack's
    // pushes are supervisor ones.
    auto to_v86 = [](Asm &a, uint32_t eflags = 0x00023202u) {
        a.op({0x66, 0xb8, 0x38, 0x00, 0x0f, 0x00, 0xd8});                          // MOV AX, 38h; LTR AX
        for (uint32_t v : {0x0500u, 0x0400u, 0x0200u, 0x0300u, 0x00c0u, 0x0100u, eflags, 0x0100u}) {
            a.op({0x68}); a.d(v);
        }
        const size_t at = a.here();
        a.op({0x68}); a.d(0); a.op({0xcf});                                         // PUSH IP; IRETD
        const uint32_t ip = uint32_t(a.here());
        for (int i = 0; i < 4; ++i) a.b[at + 1 + i] = uint8_t(ip >> (8 * i));
    };
    std::vector<Case> cases = {
        // A walk: A in the PDE and PTE for a read, D too for a write; a
        // write through a read's entry walks again for D.
        {"pg-read-a", [=](Asm &a, uint32_t) { a.ld8(0x10000); a.ldr(EBX, pte(0x10)); a.ldr(ECX, PD); }, -1, -1, -1,
         {{0x10, 0x20000 | P | W | U}}, {}, {{0x20000, {0x5a}}}},
        {"pg-write-d", [=](Asm &a, uint32_t) { a.mov(EAX, 0x77); a.st8(0x10001); a.ldr(EBX, pte(0x10)); a.ld8(0x10001); },
         -1, -1, -1, {{0x10, 0x20000 | P | W | U}}},
        {"pg-read-then-write", [=](Asm &a, uint32_t) {
             a.ld8(0x10000); a.ldr(EBX, pte(0x10)); a.op({0xfe, 0xc0}); a.st8(0x10000); a.ldr(ECX, pte(0x10)); a.ld8(0x10000);
         }, -1, -1, -1, {{0x10, 0x20000 | P | W | U}}, {}, {{0x20000, {0x41}}}},
        {"pg-rmw-d", [=](Asm &a, uint32_t) { a.op({0xfe, 0x05}); a.d(0x10000); a.ldr(EBX, pte(0x10)); a.ld8(0x10000); },
         -1, -1, -1, {{0x10, 0x20000 | P | W | U | A}}, {}, {{0x20000, {0x41}}}},             // INC byte [10000h]
        {"pg-a-set-kept", [=](Asm &a, uint32_t) { a.ld8(0x10000); a.ldr(EBX, pte(0x10)); },
         -1, -1, -1, {{0x10, 0x20000 | P | W | U | A | D}}},
        // Faults at CPL 0: not present (PTE, PDE), read and write.
        {"pg-np-read", [=](Asm &a, uint32_t) { a.ld8(0x10004); }, 14, 0, 0x10004, {{0x10, 0x20000 | W | U}}},
        {"pg-np-write", [=](Asm &a, uint32_t) { a.st8(0x10004); }, 14, 2, 0x10004, {{0x10, 0x20000 | W | U}}},
        {"pg-pde-np-read", [=](Asm &a, uint32_t) { a.ld32(0x400100); }, 14, 0, 0x400100, {}, {{1, 0}}},
        {"pg-pde-np-write", [=](Asm &a, uint32_t) { a.st32(0x400100); }, 14, 2, 0x400100, {}, {{1, 0}}},
        {"pg-pde-np-rmw", [=](Asm &a, uint32_t) { a.op({0xff, 0x05}); a.d(0x400100); }, 14, 2, 0x400100, {}, {{1, 0}}},
        // CPL 0 ignores U/S and R/W (no CR0.WP on a 386): a write to a
        // read-only supervisor page sets D.
        {"pg-r0-ro-write", [=](Asm &a, uint32_t) { a.mov(EAX, 0x99); a.st8(0x10000); a.ldr(EBX, pte(0x10)); },
         -1, -1, -1, {{0x10, 0x20000 | P}}},
        // CPL 3: every PDE and PTE combination of U/S and R/W, read and write.
        {"pg-r3-pte-sup-read", [=](Asm &a, uint32_t) { a.ld8(0x10000); }, 14, 5, 0x10000, {{0x10, 0x20000 | P | W}}, {}, {},
         true},
        {"pg-r3-pte-sup-write", [=](Asm &a, uint32_t) { a.st8(0x10000); }, 14, 7, 0x10000, {{0x10, 0x20000 | P | W}}, {}, {},
         true},
        {"pg-r3-pte-ro-write", [=](Asm &a, uint32_t) { a.st8(0x10002); }, 14, 7, 0x10002, {{0x10, 0x20000 | P | U}}, {}, {},
         true},
        {"pg-r3-pte-ro-read", [=](Asm &a, uint32_t) { a.ld8(0x10002); a.op({0xcd, 0x2b}); }, -1, -1, -1,
         {{0x10, 0x20000 | P | U}}, {}, {}, true, 0x2b},
        {"pg-r3-np-read", [=](Asm &a, uint32_t) { a.ld8(0x10002); }, 14, 4, 0x10002, {{0x10, 0x20000 | U | W}}, {}, {}, true},
        {"pg-r3-np-write", [=](Asm &a, uint32_t) { a.st8(0x10002); }, 14, 6, 0x10002, {{0x10, 0x20000 | U | W}}, {}, {}, true},
        {"pg-r3-pde-ro-write", [=](Asm &a, uint32_t) { a.st32(0x400010); }, 14, 7, 0x400010, {{0x400, 0x20000 | P | W | U}},
         {{1, PT1 | P | U}}, {}, true},
        {"pg-r3-pde-sup-read", [=](Asm &a, uint32_t) { a.ld32(0x400010); }, 14, 5, 0x400010, {{0x400, 0x20000 | P | W | U}},
         {{1, PT1 | P | W}}, {}, true},
        {"pg-r3-user-rw", [=](Asm &a, uint32_t) {
             a.mov(EAX, 0x12345678); a.st32(0x400010); a.ld32(0x400010); a.ldr(EBX, PT1); a.ldr(ECX, PD + 4); a.op({0xcd, 0x2b});
         }, -1, -1, -1, {{0x400, 0x20000 | P | W | U}}, {{1, PT1 | P | W | U}}, {}, true, 0x2b},
        {"pg-r3-rmw-ro", [=](Asm &a, uint32_t) { a.op({0xfe, 0x05}); a.d(0x10000); }, 14, 7, 0x10000,
         {{0x10, 0x20000 | P | U}}, {}, {}, true},
        // XCHG m's load is checked against its segment as its store is
        // (#1644): through a DS its store cannot write (readable code 18h,
        // read-only data 58h), #GP(0) before the page's #PF.
        {"pg-xchg-code-ds-np", [=](Asm &a, uint32_t) {
             a.op({0x66, 0xb8, 0x18, 0x00, 0x8e, 0xd8, 0x87, 0x05}); a.d(0x10004);  // DS 18h; XCHG [10004h], EAX
         }, 13, 0, -1, {}},
        {"pg-xchg-ro-ds-np", [=](Asm &a, uint32_t) {
             a.op({0x66, 0xb8, 0x58, 0x00, 0x8e, 0xd8, 0x86, 0x1d}); a.d(0x10004);  // DS 58h; XCHG [10004h], BL
         }, 13, 0, -1, {}},
        // A writable DS: the load walks as a write (D set, W in a #PF's error).
        {"pg-xchg-np", [=](Asm &a, uint32_t) { a.op({0x87, 0x05}); a.d(0x10004); }, 14, 2, 0x10004, {}},
        // CALL rel32 at CPL 3 from 16-bit code (53h, limit FFFFh) to a target
        // past CS's limit (#1646): its push comes first, as on the 386 and in
        // Bochs, so a push to a page not present, or read-only at CPL 3, is
        // #PF (CR2 the slot), not the target's #GP(0). (A push that does not
        // fault writes its slot before the #GP(0) on the 386: #1510.)
        {"pg-r3-call-past-limit-np", [=](Asm &a, uint32_t base) {
             a.op({0xea}); a.d(base + uint32_t(a.here()) + 6); a.w(0x53);             // JMP 53h:next
             a.op({0x66, 0xbc}); a.d(0x10008);                                       // MOV ESP, 10008h
             a.op({0x66, 0xe8}); a.d(0x20000);                                       // CALL rel32 past FFFFh
         }, 14, 6, 0x10004, {}, {}, {}, true},
        {"pg-r3-call-past-limit-ro", [=](Asm &a, uint32_t base) {
             a.op({0xea}); a.d(base + uint32_t(a.here()) + 6); a.w(0x53);
             a.op({0x66, 0xbc}); a.d(0x10008);
             a.op({0x66, 0xe8}); a.d(0x20000);
         }, 14, 7, 0x10004, {{0x10, 0x20000 | P | U}}, {}, {}, true},
        // The push's page present and writable at CPL 3: the push writes its
        // slot (frame 20000h, D set in the PTE), then the target's #GP(0)
        // with ESP as it was, as on the 386 and in Bochs (#1510). CALL EBX
        // to the same target, not present and present.
        {"pg-r3-call-past-limit-ok", [=](Asm &a, uint32_t base) {
             a.op({0xea}); a.d(base + uint32_t(a.here()) + 6); a.w(0x53);
             a.op({0x66, 0xbc}); a.d(0x10008);
             a.op({0x66, 0xe8}); a.d(0x20000);
         }, 13, 0, -1, {{0x10, 0x20000 | P | W | U}}, {}, {}, true},
        {"pg-r3-call-rm-past-limit-np", [=](Asm &a, uint32_t base) {
             a.op({0xea}); a.d(base + uint32_t(a.here()) + 6); a.w(0x53);
             a.op({0x66, 0xbc}); a.d(0x10008);
             a.op({0x66, 0xbb}); a.d(0x20000); a.op({0x66, 0xff, 0xd3});             // MOV EBX, 20000h; CALL EBX
         }, 14, 6, 0x10004, {}, {}, {}, true},
        {"pg-r3-call-rm-past-limit-ok", [=](Asm &a, uint32_t base) {
             a.op({0xea}); a.d(base + uint32_t(a.here()) + 6); a.w(0x53);
             a.op({0x66, 0xbc}); a.d(0x10008);
             a.op({0x66, 0xbb}); a.d(0x20000); a.op({0x66, 0xff, 0xd3});
         }, 13, 0, -1, {{0x10, 0x20000 | P | W | U}}, {}, {}, true},
        // CPL 3 runs from a page whose PDE is supervisor (the ITLB holds it
        // from CPL 0): #PF at the IRET's target.
        {"pg-r3-exec-sup", [=](Asm &, uint32_t) {}, 14, 5, -1, {}, {{0, PT0 | P | W}}, {}, true},
        // Descriptor reads are supervisor accesses at any CPL: the GDT's page
        // supervisor, a segment load at CPL 3 passes; the LDT's page not
        // present, a TI=1 load at CPL 3 is #PF without U/S.
        {"pg-r3-gdt-sup", [=](Asm &a, uint32_t) { a.op({0x66, 0xb8, 0x83, 0x00, 0x8e, 0xe0, 0xcd, 0x2b}); }, -1, -1, -1,
         {{0x2, 0x2000 | P | W}}, {}, {}, true, 0x2b},                                       // MOV AX, 83h; MOV FS, AX
        {"pg-r3-ldt-np", [=](Asm &a, uint32_t) { a.op({0x66, 0xb8, 0x1f, 0x00, 0x8e, 0xe0}); }, 14, 0, LDT + 0x18,
         {{0x7, LDT | W | U}}, {}, {}, true},                                                // MOV AX, 1Fh; MOV FS, AX
        // V86 mode: #PF from it (U/S set in the error code) on a page not
        // present, supervisor or read-only, and at a fetch; its user pages
        // read and written; an INT round trip through 32-bit code; a GDT on
        // a supervisor page, which the delivery reads.
        {"pg-v86-np-read", [=](Asm &a, uint32_t) { to_v86(a); a.op({0xb8, 0x00, 0x10, 0x8e, 0xd8, 0xa0, 0x04, 0x00}); },
         14, 4, 0x10004, {{0x10, 0x20000 | W | U}}},
        {"pg-v86-sup-write", [=](Asm &a, uint32_t) { to_v86(a); a.op({0xb8, 0x00, 0x10, 0x8e, 0xd8, 0xa2, 0x04, 0x00}); },
         14, 7, 0x10004, {{0x10, 0x20000 | P | W}}},
        {"pg-v86-ro-write", [=](Asm &a, uint32_t) { to_v86(a); a.op({0xb8, 0x00, 0x10, 0x8e, 0xd8, 0xa2, 0x04, 0x00}); },
         14, 7, 0x10004, {{0x10, 0x20000 | P | U}}},
        {"pg-v86-user-rw", [=](Asm &a, uint32_t) {
             to_v86(a); a.op({0xb8, 0x00, 0x10, 0x8e, 0xd8, 0xa2, 0x04, 0x00, 0xa0, 0x05, 0x00, 0xcd, 0x2b});
         }, -1, -1, -1, {{0x10, 0x20000 | P | W | U}}, {}, {}, false, 0x2b},
        {"pg-v86-fetch-np", [=](Asm &a, uint32_t) { to_v86(a); a.op({0xea, 0x10, 0x00, 0x00, 0x10}); }, 14, 4, 0x10010,
         {{0x10, 0x20000 | W | U}}},
        // An IRETD in V86 mode to EIP 1xxxxh, past CS's limit, on a page not
        // present: the next fetch is #GP(0), the limit first, not #PF.
        {"pg-v86-eip-past-limit-np", [=](Asm &a, uint32_t) {
             to_v86(a); a.op({0x66, 0x9c, 0x66, 0x0e, 0x66, 0x68}); a.d(0x10000u + uint32_t(a.here() + 6)); a.op({0x66, 0xcf});
         }, 13, 0, -1, {{0x11, 0x40000 | W | U}}},
        // POPF below IOPL 3 with its stack on a page not present: the 386
        // tests IOPL before the pop, so #GP(0), where Bochs pops first
        // (#PF; the v86-iopl rule lets the #GP stand); on a present page,
        // #GP(0) on both.
        {"pg-v86-popf-np-iopl0", [=](Asm &a, uint32_t) {
             to_v86(a, 0x00020202u); a.op({0xb8, 0x00, 0x10, 0x8e, 0xd0, 0xbc, 0x10, 0x00, 0x9d});  // SS 1000h; SP 10h; POPF
         }, 13, 0, -1, {{0x10, 0x20000 | W | U}}},
        {"pg-v86-popf-iopl0", [=](Asm &a, uint32_t) {
             to_v86(a, 0x00020202u); a.op({0xb8, 0x00, 0x10, 0x8e, 0xd0, 0xbc, 0x10, 0x00, 0x9d});
         }, 13, 0, -1, {{0x10, 0x20000 | P | W | U}}},
        {"pg-v86-int-iretd", [=](Asm &a, uint32_t) { to_v86(a); a.op({0xcd, 0x2a, 0x43, 0xcd, 0x2b}); }, -1, -1, -1, {}, {},
         {{0x1820, {0xcf}}}, false, 0x2b, false, {{0x2a, gate(0x18, 0x1820, 0xee)}}},
        {"pg-v86-gdt-sup", [=](Asm &a, uint32_t) { to_v86(a); a.op({0xcd, 0x2b}); }, -1, -1, -1, {{0x2, 0x2000 | P | W}}, {},
         {}, false, 0x2b},
        // A page-crossing access, whose second page is not adjacent, and
        // its #PF on the second page (CR2 that page's first byte), with
        // nothing of a crossing write made.
        {"pg-cross-read", [=](Asm &a, uint32_t) { a.ld32(0x10ffe); a.ldr(EBX, 0x10ffc); a.ldr(ECX, 0x11000); },
         -1, -1, -1, {{0x10, 0x20000 | P | W | U}, {0x11, 0x40000 | P | W | U}}, {},
         {{0x20ffc, {0x01, 0x02, 0x11, 0x22}}, {0x40000, {0x33, 0x44, 0x05, 0x06}}}},
        {"pg-cross-write", [=](Asm &a, uint32_t) {
             a.mov(EAX, 0xa1b2c3d4); a.st32(0x10fff); a.ldr(EBX, 0x10ffc); a.ldr(ECX, 0x11000); a.ldr(EDX, pte(0x11));
         }, -1, -1, -1, {{0x10, 0x20000 | P | W | U}, {0x11, 0x40000 | P | W | U}}},
        {"pg-cross-read-pf", [=](Asm &a, uint32_t) { a.ld32(0x10ffe); }, 14, 0, 0x11000, {{0x10, 0x20000 | P | W | U}}},
        {"pg-cross-write-pf", [=](Asm &a, uint32_t) { a.mov(EAX, 0x55667788); a.st32(0x10ffd); }, 14, 2, 0x11000,
         {{0x10, 0x20000 | P | W | U}}},
        {"pg-r3-cross-sup", [=](Asm &a, uint32_t) { a.ld32(0x10ffe); }, 14, 5, 0x11000,
         {{0x10, 0x20000 | P | W | U}, {0x11, 0x40000 | P | W}}, {}, {}, true},
        // An instruction across two pages in non-adjacent frames; its second
        // page not present (CR2 the page's first byte), and at CPL 3 a
        // supervisor page.
        {"pg-cross-insn", [=](Asm &a, uint32_t base) { a.mov(EAX, 0); a.jmp(base, 0x13ffc); }, -1, -1, -1,
         {{0x13, 0x30000 | P | W | U}, {0x14, 0x50000 | P | W | U}}, {},
         {{0x30ffc, {0x90, 0x90, 0xb8, 0x44}}, {0x50000, {0x33, 0x22, 0x11, 0xf4}}}},
        {"pg-cross-insn-pf", [=](Asm &a, uint32_t base) { a.mov(EAX, 0); a.jmp(base, 0x13ffc); }, 14, 0, 0x14000,
         {{0x13, 0x30000 | P | W | U}}, {}, {{0x30ffc, {0x90, 0x90, 0xb8, 0x44}}}},
        {"pg-r3-cross-insn-sup", [=](Asm &a, uint32_t base) { a.jmp(base, 0x13ffc); }, 14, 5, 0x14000,
         {{0x13, 0x30000 | P | W | U}, {0x14, 0x50000 | P | W}}, {}, {{0x30ffc, {0x90, 0x90, 0xb8, 0x44}}}, true},
        {"pg-fetch-np", [=](Asm &a, uint32_t base) { a.jmp(base, 0x18010); }, 14, 0, 0x18010, {}},
        {"pg-r3-cross-insn-np", [=](Asm &a, uint32_t base) { a.jmp(base, 0x13ffc); }, 14, 4, 0x14000,
         {{0x13, 0x30000 | P | W | U}}, {}, {{0x30ffc, {0x90, 0x90, 0xb8, 0x44}}}, true},
        // A store into the second page of an instruction that crosses into a
        // non-adjacent frame, the instruction fetched already (its second
        // pass, both pages in the ITLB): it runs the new byte.
        {"pg-smc-cross-insn", [=](Asm &a, uint32_t base) { a.mov(EAX, 0); a.mov(ECX, 2); a.jmp(base, 0x13ff0); }, -1, -1,
         -1, {{0x13, 0x30000 | P | W | U}, {0x14, 0x50000 | P | W | U}}, {},
         {{0x30ff0, {0x88, 0x05, 0x01, 0x40, 0x01, 0x00,             // MOV [14001h], AL
                     0x90, 0x90, 0x90, 0x90, 0x90, 0x90, 0x90, 0x90, 0xb8, 0x44}},  // ... MOV EAX at 13FFEh
          {0x50000, {0x33, 0x22, 0x11, 0x49, 0x75, 0xea, 0xf4}}}},  // DEC ECX; JNZ 13FF0h; HLT
        // Under A20M a PTE frame at 1 MiB is frame 0's, and the walk's reads
        // are masked too.
        {"pg-a20m-frame", [=](Asm &a, uint32_t) { a.ld32(0x10010); a.ldr(EBX, pte(0x10)); }, -1, -1, -1,
         {{0x10, 0x100000 | P | W | U}}, {}, {{0x10, {0xa1, 0xb2, 0xc3, 0xd4}}, {0x100010, {0x11, 0x22, 0x33, 0x44}}}, false,
         -1, false, {}, true},
        // A CR3 write flushes the TLBs: a PTE stored meanwhile is not seen
        // until it (Bochs's TLB, and these 16 entries, keep the old frame).
        {"pg-cr3-flush", [=](Asm &a, uint32_t) {
             a.ld8(0x10000); a.sti32(pte(0x10), 0x21000 | P | W | U); a.op({0x8a, 0x0d}); a.d(0x10000);  // MOV CL, [10000h]
             a.mov(EAX, PD); a.op({0x0f, 0x22, 0xd8}); a.op({0x8a, 0x15}); a.d(0x10000);              // CR3; MOV DL, [10000h]
         }, -1, -1, -1, {{0x10, 0x20000 | P | W | U}}, {}, {{0x20000, {0x11}}, {0x21000, {0x22}}}},
        // Self-modifying code through an alias: pages 15h and 16h map one
        // frame; a store through 16h's rewrites the next instruction (NOP to
        // INC EAX) of the code running from 15h's.
        {"pg-smc-alias", [=](Asm &a, uint32_t base) { a.mov(EAX, 0); a.jmp(base, 0x15000); }, -1, -1, -1,
         {{0x15, 0x30000 | P | W | U}, {0x16, 0x30000 | P | W | U}}, {},
         {{0x30000, {0xc6, 0x05, 0x0a, 0x60, 0x01, 0x00, 0x40, 0x90, 0x90, 0x90, 0x90, 0xf4}}}},  // MOV byte [1600Ah], 40h
        // A load right behind a store to the same frame through another
        // linear page (pages 15h and 16h alias, A and D set, so the store
        // does not walk): it must take the store's bytes, whole and in part.
        {"pg-fwd-alias", [=](Asm &a, uint32_t) {
             a.ld32(0x16100); a.ld32(0x15100);                                       // both pages in the DTLB
             a.mov(EAX, 0x11223344); a.st32(0x15100); a.ldr(EBX, 0x16100);
             a.mov(EAX, 0x99); a.st8(0x16102); a.ldr(ECX, 0x15100); a.op({0x8a, 0x15}); a.d(0x16102);  // MOV DL, [16102h]
         }, -1, -1, -1, {{0x15, 0x30000 | P | W | U | A | D}, {0x16, 0x30000 | P | W | U | A | D}}, {}, {{0x30100, {1, 2, 3, 4}}}},
        // The same through a store into the instruction right after the
        // storing one, whose block the fetch buffer has dropped behind six
        // 10-byte instructions: only the instruction's own physical page
        // (ipp0) sees the store.
        {"pg-smc-alias-deep", [=](Asm &a, uint32_t base) { a.mov(EAX, 0); a.jmp(base, 0x15000); }, -1, -1, -1,
         {{0x15, 0x30000 | P | W | U}, {0x16, 0x30000 | P | W | U}}, {},
         {{0x30000, [] {
              std::vector<uint8_t> c = {0xc6, 0x05, 0x08, 0x60, 0x01, 0x00, 0x55,   // MOV byte [16008h], 55h
                                        0xb8, 0x11, 0x22, 0x33, 0x44};              // MOV EAX, 44332211h
              for (uint32_t i = 0; i < 6; ++i)                                      // MOV dword [5000h + 4i], i
                  c.insert(c.end(), {0xc7, 0x05, uint8_t(4 * i), 0x50, 0x00, 0x00, uint8_t(i), 0, 0, 0});
              c.push_back(0xf4);
              return c;
          }()}}},
        // A wrong path's load sets no A: the JMP is not predicted.
        {"pg-wrong-path-a", [=](Asm &a, uint32_t) { a.op({0xeb, 0x05}); a.ld8(0x17000); a.ldr(EBX, pte(0x17)); },
         -1, -1, -1, {{0x17, 0x31000 | P | W | U}}},
        // #PF inside REP MOVS and STOS, the elements before it done.
        {"pg-rep-movs-pf", [=](Asm &a, uint32_t) {
             a.mov(ESI, 0x10ff0); a.mov(EDI, 0x5000); a.mov(ECX, 0x20); a.op({0xfc, 0xf3, 0xa4});  // CLD; REP MOVSB
         }, 14, 0, 0x11000, {{0x10, 0x20000 | P | W | U}}, {}, {{0x20ff0, {1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16}}}},
        {"pg-rep-stos-pf", [=](Asm &a, uint32_t) {
             a.mov(EDI, 0x10ff8); a.mov(ECX, 4); a.mov(EAX, 0xdeadbeef); a.op({0xfc, 0xf3, 0xab});  // CLD; REP STOSD
         }, 14, 2, 0x11000, {{0x10, 0x20000 | P | W | U}}},
        {"pg-movs-dst-pf", [=](Asm &a, uint32_t) {
             a.mov(ESI, 0x5000); a.mov(EDI, 0x10ffe); a.mov(ECX, 3); a.op({0xfc, 0xf3, 0x66, 0xa5});  // REP MOVSW
         }, 14, 2, 0x11000, {{0x10, 0x20000 | P | W | U}}},
        {"pg-movs-pages", [=](Asm &a, uint32_t) {
             a.mov(ESI, 0x10ffc); a.mov(EDI, 0x11ffe); a.mov(ECX, 3); a.op({0xfc, 0xf3, 0xa5});      // REP MOVSD across both
             a.ldr(EBX, 0x11ffc); a.ldr(EDX, 0x12000); a.ldr(EBP, pte(0x12));
         }, -1, -1, -1, {{0x10, 0x20000 | P | W | U}, {0x11, 0x40000 | P | W | U}, {0x12, 0x23000 | P | W | U}}, {},
         {{0x20ffc, {1, 2, 3, 4}}, {0x40000, {5, 6, 7, 8, 9, 10, 11, 12}}}},
        // A long REP MOVSD across three source and three destination pages,
        // each walked once, the string running on between the walks.
        {"pg-rep-movs-long", [=](Asm &a, uint32_t) {
             a.mov(ESI, 0x10800); a.mov(EDI, 0x13c00); a.mov(ECX, 0x500); a.op({0xfc, 0xf3, 0xa5});  // REP MOVSD
             a.ldr(EBX, 0x14ffc); a.ldr(EDX, 0x15000); a.ldr(EBP, pte(0x15));
         }, -1, -1, -1, {{0x10, 0x20000 | P | W | U}, {0x11, 0x40000 | P | W | U}, {0x12, 0x23000 | P | W | U},
                         {0x13, 0x24000 | P | W | U}, {0x14, 0x41000 | P | W | U}, {0x15, 0x25000 | P | W | U}}, {},
         {{0x20ff0, {1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16}}, {0x40ff8, {21, 22, 23, 24, 25, 26, 27, 28}}}},
        // MOVSB from a page not present to past ES's limit (40h, 256 bytes):
        // the source's #PF, as Bochs reads first.
        {"pg-movs-src-pf-es-limit", [=](Asm &a, uint32_t) {
             a.op({0x66, 0xb8, 0x40, 0x00, 0x8e, 0xc0}); a.mov(ESI, 0x10000); a.mov(EDI, 0x1000); a.op({0xa4});
         }, 14, 0, 0x10000, {}},
        // A #GP delivered onto a 16-bit stack (48h, at 10000h, not present)
        // at SP 0Fh, whose fourth slot wraps: the first push's #PF comes
        // first, then #PF again, a double fault and shutdown.
        {"pg-delivery-push-pf", [=](Asm &a, uint32_t) {
             a.op({0x66, 0xb8, 0x48, 0x00, 0x8e, 0xd0}); a.mov(4, 0x0f);              // SS 48h; ESP 0Fh
             a.op({0x66, 0xb8, 0x9b, 0x00, 0x8e, 0xd8});                             // MOV DS, 9Bh: #GP(98h)
         }, -2, -1, 0x1000b, {}},
        // A PTE frame past guest RAM (a hole: FFh, stores dropped) and in
        // the reset shadow at FFFF0000h (F0000h).
        {"pg-frame-hole", [=](Asm &a, uint32_t) { a.ld32(0x10000); a.mov(EBX, 0x1234); a.op({0x89, 0x1d}); a.d(0x10004);
                                                  a.ldr(ECX, 0x10004); },
         -1, -1, -1, {{0x10, 0x04000000 | P | W | U}}},
        {"pg-frame-shadow", [=](Asm &a, uint32_t) { a.ld32(0x10010); }, -1, -1, -1, {{0x10, 0xffff0000 | P | W | U}}, {},
         {{0xf0010, {0xa5, 0x5a, 0xc3, 0x3c}}}},
        // A #PF in a #PF's delivery (gate 14 through a null CS: #GP) is a
        // double fault.
        {"pg-pf-gp-df", [=](Asm &a, uint32_t) { a.ld8(0x10004); }, 8, 0, 0x10004, {}, {}, {}, false, -1, false,
         {{14, gate(0x00, 0x1800, 0x8e)}}},
        // A stack in a page not present: INT's pushes #PF, and so do its
        // deliveries: double fault, then shutdown.
        {"pg-stack-np-shutdown", [=](Asm &a, uint32_t) { a.mov(4, 0x10100); a.op({0xcd, 0x2b}); }, -2, -1, 0x100fc, {}},
        // MOV CR0 setting PE and PG together, from real mode (32RTM's).
        {"pg-pe-pg-together", [=](Asm &a, uint32_t) { a.ld8(0x10000); a.ldr(EBX, CODE); }, -1, -1, -1,
         {{0x10, 0x20000 | P | W | U}}, {}, {{0x20000, {0x66}}}, false, -1, true},
        // Paging off around a far jump and on again (CWSDPMI's).
        {"pg-toggle-farjmp", [=](Asm &a, uint32_t base) {
             a.op({0x0f, 0x20, 0xc0, 0x25}); a.d(0x7fffffff); a.op({0x0f, 0x22, 0xc0});  // MOV EAX, CR0; AND; MOV CR0, EAX
             a.ld8(0x20000);                                                             // the frame, unpaged
             const size_t at = a.here();
             a.op({0xea}); a.d(0); a.w(0x18);                                            // JMP 18h:next
             const uint32_t next = base + uint32_t(a.here());
             for (int i = 0; i < 4; ++i) a.b[at + 1 + i] = uint8_t(next >> (8 * i));
             a.op({0x0f, 0x20, 0xc0, 0x0d}); a.d(0x80000000); a.op({0x0f, 0x22, 0xc0});  // MOV EAX, CR0; OR; MOV CR0, EAX
             a.op({0x8a, 0x1d}); a.d(0x10000);                                          // MOV BL, [10000h]
         }, -1, -1, -1, {{0x10, 0x21000 | P | W | U}}, {}, {{0x20000, {0x31}}, {0x21000, {0x32}}}},
    };
    // #1701 under paging: what the 386 rejects is #UD at CPL 0 and 3 in
    // 32-bit code, and in V86 mode, before its memory operand on a page not
    // present (no walk, no #PF); then the 16-bit probes in V86 mode.
    {
        static std::deque<std::string> labels;
        const std::vector<std::pair<std::string, std::vector<uint8_t>>> mem32 = {
            {"fe2", {0xfe, 0x15}}, {"xbts", {0x0f, 0xa6, 0x05}}, {"0fff", {0x0f, 0xff, 0x05}},
            {"lock-fe2", {0xf0, 0xfe, 0x15}}, {"bt0", {0x0f, 0xba, 0x05}}, {"lea-reg", {0x8d, 0xc0}},
            {"grp7-5", {0x0f, 0x01, 0x2d}}, {"pop-8f7", {0x8f, 0x3d}},
        };
        for (bool r3 : {false, true})
            for (const auto &[name, bytes] : mem32) {
                const bool modrm_mem = (bytes.back() & 0xc7) == 0x05;
                cases.push_back(Case{labels.emplace_back(std::string(r3 ? "pg-ud-r3-" : "pg-ud-r0-") + name).c_str(),
                                     [=, bytes = bytes](Asm &a, uint32_t) {
                                         a.b.insert(a.b.end(), bytes.begin(), bytes.end());
                                         if (modrm_mem) a.d(0x10004);
                                         if (name == "bt0") a.op({0x01});
                                     }, 6, -1, -1, {{0x10, 0x20000 | W | U}}, {}, {}, r3});
            }
        for (const auto &[name, bytes] : ud_probes16(false))
            cases.push_back(Case{labels.emplace_back("pg-ud-v86-" + name).c_str(), [=, bytes = bytes](Asm &a, uint32_t) {
                                     to_v86(a);
                                     a.b.insert(a.b.end(), bytes.begin(), bytes.end());
                                 }, 6, -1, -1, {}});
    }
    // #1730: UMOV is MOV under paging too, so its operand's page not present
    // is #PF with MOV's error code (W/R for the store, U/S at CPL 3) and
    // CR2, at CPL 0 and 3.
    for (bool r3 : {false, true}) {
        const int user = r3 ? int(U) : 0;
        cases.push_back(Case{r3 ? "pg-umov-r3-store" : "pg-umov-r0-store", [](Asm &a, uint32_t) {
                                 a.op({0x0f, 0x11, 0x05}); a.d(0x10004);                 // UMOV [10004h], EAX
                             }, 14, W | user, 0x10004, {{0x10, 0x20000 | W | U}}, {}, {}, r3});
        cases.push_back(Case{r3 ? "pg-umov-r3-load" : "pg-umov-r0-load", [](Asm &a, uint32_t) {
                                 a.op({0x0f, 0x12, 0x0d}); a.d(0x10005);                 // UMOV CL, [10005h]
                             }, 14, user, 0x10005, {{0x10, 0x20000 | W | U}}, {}, {}, r3});
    }
    // Task switches under paging (Phase 5's fourth slice). GDT 60h: a 386
    // TSS (task A) at 2600h; 70h: a #PF handler's task H at 2680h, through
    // IDT 14, a task gate (DOS/4GW Professional's, as Descent runs it). Each
    // task is flat 32-bit code (CS 18h, the rest 20h) on the tables' CR3.
    {
        auto tss32 = [](uint32_t eip, uint32_t cr3, uint32_t esp, uint16_t ds = 0x20) {
            std::vector<uint8_t> b(0x68, 0);
            auto put = [&](unsigned at, uint32_t v, unsigned n) {
                for (unsigned i = 0; i < n; ++i) b[at + i] = uint8_t(v >> (8 * i));
            };
            put(4, 0x0e00, 4); put(8, 0x20, 2); put(0x1c, cr3, 4); put(0x20, eip, 4); put(0x24, 0x0002, 4);
            put(0x38, esp, 4); put(0x48, ds, 2); put(0x4c, 0x18, 2); put(0x50, 0x20, 2); put(0x54, ds, 2);
            put(0x58, ds, 2); put(0x5c, ds, 2); put(0x66, 0x68, 2);
            return b;
        };
        auto bytes8 = [](uint64_t d) {
            std::vector<uint8_t> b(8);
            for (unsigned i = 0; i < 8; ++i) b[i] = uint8_t(d >> (8 * i));
            return b;
        };
        const auto ltr38 = [](Asm &a) { a.op({0x66, 0xb8, 0x38, 0x00, 0x0f, 0x00, 0xd8}); };   // MOV AX, 38h; LTR AX
        const auto jmp60 = [](Asm &a) { a.op({0xea}); a.d(0); a.w(0x60); };                     // JMP FAR 60h:0
        // H maps the page CR2 names (identity, user, writable), reloads CR3
        // and returns by IRET with NT set; it starts over there next time.
        const std::vector<uint8_t> handler = {
            0x83, 0xc4, 0x04,                          // ADD ESP, 4: the error code
            0x0f, 0x20, 0xd0, 0x89, 0xc3,              // MOV EAX, CR2; MOV EBX, EAX
            0xc1, 0xeb, 0x0c, 0x25, 0x00, 0xf0, 0xff, 0xff, 0x83, 0xc8, 0x07,  // SHR EBX, 12; AND EAX, ~FFFh; OR EAX, 7
            0x89, 0x04, 0x9d, 0x00, 0x90, 0x00, 0x00,  // MOV [9000h + EBX * 4], EAX
            0x0f, 0x20, 0xd8, 0x0f, 0x22, 0xd8,        // MOV EAX, CR3; MOV CR3, EAX
            0xcf, 0xeb, 0xdd};                         // IRETD; JMP the start
        cases.push_back(Case{"pg-ts-pf-gate", [=](Asm &a, uint32_t) {
            ltr38(a); a.ld8(0x10004); a.ldr(EBX, 0x11008); a.ldr(ECX, 0x2680 + 0x24); }, -1, -1, -1,
            {{0x10, 0}, {0x11, 0}}, {}, {{0x251c, {0x00, 0x80, 0x00, 0x00}},  // 38h's CR3 (a switch saves none)
                                         {0x2070, bytes8(desc(0x2680, 0x67, 0x89, false, false))},
                                         {0x2680, tss32(0x1b00, PD, 0x0d00)}, {0x1b00, handler},
                                         {0x10004, {0x5a}}, {0x11008, {0x12, 0x34, 0x56, 0x78}}},
            false, -1, false, {{14, gate(0x70, 0, 0x85)}}, false, true});
        // A switch to a TSS whose CR3 maps the GDT's page elsewhere: the new
        // task's descriptors load through it (its DS from the other GDT,
        // based at 5000h).
        {
            std::vector<std::pair<uint32_t, std::vector<uint8_t>>> mem = {
                {0x2060, bytes8(desc(0x2600, 0x67, 0x89, false, false))},
                {0x2600, tss32(0x1b40, 0xb000, 0x0d00)}, {0x1b40, {0xa1, 0x00, 0x00, 0x00, 0x00, 0xf4}},
                {0x5000, {0xc3, 0xa5, 0x5a, 0x3c}}};
            std::vector<uint8_t> pd(8, 0), pt(0x40, 0), alt(8 * GDT_ENTRIES, 0);
            for (unsigned i = 0; i < 4; ++i) pd[i] = uint8_t((0xc000u | 7u) >> (8 * i));
            for (uint32_t p = 0; p < 0x10; ++p)
                for (unsigned i = 0; i < 4; ++i) pt[4 * p + i] = uint8_t(((p == 2 ? 0x4000u : p << 12) | 7u) >> (8 * i));
            for (unsigned n = 0; n < GDT_ENTRIES; ++n) {
                const uint64_t d = n == 4 ? desc(0x5000, 0xfffff, 0x93, true, true) : gdt[n];
                for (unsigned i = 0; i < 8; ++i) alt[8 * n + i] = uint8_t(d >> (8 * i));
            }
            mem.push_back({0xb000, pd});
            mem.push_back({0xc000, pt});
            mem.push_back({0x4000, alt});
            cases.push_back(Case{"pg-ts-cr3-gdt", [=](Asm &a, uint32_t) { ltr38(a); jmp60(a); }, -1, -1, -1, {}, {}, mem});
        }
        // The new TSS on a page not present, and running into one: the
        // switch's read of its first or last byte faults before anything
        // is written, as Bochs probes them.
        cases.push_back(Case{"pg-ts-tss-np", [=](Asm &a, uint32_t) { ltr38(a); jmp60(a); }, 14, 0, 0x10000,
                             {{0x10, 0}}, {}, {{0x2060, bytes8(desc(0x10000, 0x67, 0x89, false, false))}}});
        cases.push_back(Case{"pg-ts-tss-cross", [=](Asm &a, uint32_t) { ltr38(a); jmp60(a); }, 14, 0, 0x11027,
                             {{0x10, 0x10000 | P | W | U}, {0x11, 0}},
                             {}, {{0x2060, bytes8(desc(0x10fc0, 0x67, 0x89, false, false))},
                                  {0x10fc0, tss32(0x1b40, PD, 0x0d00)}}});
        // POPFD sets NT just before IRETD, which so returns to the back link
        // (task 60h, busy): no stack read. ESP after the POPFD is 13000h,
        // whose page no access has walked, so a stack read there would set
        // its PTE's accessed bit, which the new task reads (Codex's review:
        // the RTL's IRET waits for NT to be committed, not reading by a
        // stale one).
        cases.push_back(Case{"pg-ts-popf-nt-iret", [=](Asm &a, uint32_t) {
            ltr38(a);
            a.op({0xbc}); a.d(0x12ffc);  // MOV ESP, 12FFCh
            a.op({0x9d, 0xcf});          // POPFD; IRETD
        }, -1, -1, -1, {{0x12, 0x12000 | P | W | U}, {0x13, 0x13000 | P | W | U}},
                             {}, {{0x2060, bytes8(desc(0x2600, 0x67, 0x8b, false, false))},
                                  {0x2500, {0x60, 0x00}}, {0x2600, tss32(0x1b40, PD, 0x0d00)},
                                  {0x1b40, {0xa1, 0x4c, 0x90, 0x00, 0x00, 0xf4}},  // MOV EAX, [904Ch] (13000h's PTE); HLT
                                  {0x12ffc, {0x02, 0x40, 0x00, 0x00}}}});
    }
    {
        auto arpl = [](Asm &a, uint32_t) {
            a.op({0x66, 0xbb, 0x01, 0x00, 0x63, 0x1d}); a.d(0x10000); // MOV BX,1; ARPL [10000h],BX
        };
        Case np{"pg-arpl-np-read", arpl, 14, 0, 0x10000, {{0x10, 0x20000 | W | U}}};
        np.rtl_alone = true;
        cases.push_back(np);
        Case no_write{"pg-arpl-no-adjust", arpl, -1, -1, -1, {{0x10, 0x20000 | P | W | U}}, {},
                      {{0x20000, {0x03, 0x00}}}};
        no_write.rtl_alone = true; no_write.pte_ad = A; no_write.word = 3; no_write.zf = 0;
        cases.push_back(no_write);
        Case ro{"pg-arpl-r3-ro-no-adjust", [=](Asm &a, uint32_t b) { arpl(a, b); a.op({0xcd, 0x2b}); },
                -1, -1, -1, {{0x10, 0x20000 | P | U}}, {}, {{0x20000, {0x03, 0x00}}}, true, 0x2b};
        ro.rtl_alone = true; ro.pte_ad = A; ro.word = 3; ro.zf = 0;
        cases.push_back(ro);
        Case write_fault{"pg-arpl-r3-ro-adjust", arpl, 14, 7, 0x10000, {{0x10, 0x20000 | P | U}}, {},
                         {{0x20000, {0x00, 0x00}}}, true};
        write_fault.rtl_alone = true; write_fault.pte_ad = A; write_fault.word = 0;
        cases.push_back(write_fault);
        Case write{"pg-arpl-adjust", arpl, -1, -1, -1, {{0x10, 0x20000 | P | W | U}}, {},
                   {{0x20000, {0x00, 0x00}}}};
        write.rtl_alone = true; write.pte_ad = A | D; write.word = 1; write.zf = 1;
        cases.push_back(write);
        Case user_write{"pg-arpl-r3-adjust", [=](Asm &a, uint32_t b) { arpl(a, b); a.op({0xcd, 0x2b}); },
                        -1, -1, -1, {{0x10, 0x20000 | P | W | U}}, {}, {{0x20000, {0x00, 0x00}}}, true, 0x2b};
        user_write.rtl_alone = true; user_write.pte_ad = A | D; user_write.word = 1; user_write.zf = 1;
        cases.push_back(user_write);
    }
    // The patched Bochs flat-4G path checks the multi-byte SS limit before
    // paging. Test both cold and already-cached segment access, with and
    // without the high page mapped, in full lockstep.
    for (bool word : {true, false}) {
        for (bool warm : {false, true}) for (bool mapped : {false, true}) {
            static std::deque<std::string> names;
            const char *label = names.emplace_back(std::string(word ? "pg-r3-pushfw-wrap" : "pg-r3-pushfd-wrap")
                                + (warm ? "-warm" : "") + (mapped ? "-mapped" : "-unmapped")).c_str();
            Case c{label, [word, warm](Asm &a, uint32_t) {
                if (warm) {
                    a.mov(4, 0x5001); // a legal cross-page push warms Bochs's flat-SS fast path
                    a.op({0x66, 0x9c});
                }
                a.mov(4, 1); // ESP=1, word/dword push crosses 4 GiB
                if (word) a.op({0x66, 0x9c}); else a.op({0x9c});
            }, 12, 0, 0, {}, mapped ? std::vector<std::pair<uint32_t,uint32_t>>{{1023, PT1 | P | W | U}} : std::vector<std::pair<uint32_t,uint32_t>>{},
               {}, true};
            if (mapped) { c.ptes.emplace_back(0x7ff, 0x20000 | P | W | U); c.mem.push_back({0x20fff, {0xa5}}); }
            cases.push_back(c);
        }
        Case valid{word ? "pg-r3-pushfw-inlimit-np" : "pg-r3-pushfd-inlimit-np", [word](Asm &a, uint32_t) {
            a.mov(4, 0); // push starts fffffffe/fffffffc and ends at limit
            if (word) a.op({0x66, 0x9c}); else a.op({0x9c});
        }, 14, 6, -1, {}, {}, {}, true};
        cases.push_back(valid);
    }
    // ---- An x87 operand across a page or a limit (#2020) ----
    // A 386 checks both ends of an m80 load's and an m64 or m80 store's
    // operand before any of it moves (fes_i386_cpu, "x87 operand probes"),
    // and moves an m64 load upwards from its operand with no probe. So an
    // operand across a page whose other half is not present raises a
    // restartable #PF, not exception 9, which needs an operand that wraps
    // an addressing limit (386 PRM 11.1.5.2): the probe forms report the
    // last byte when its page faults, the rest the second page's first
    // byte, and a store makes no write. Each form here faults into a
    // handler that logs CR2, the error code and the dword at a marker
    // address, maps the page CR2 names (identity) and returns, so the ESC
    // runs again and completes; the next form unmaps the pages again.
    {
        constexpr uint32_t X87_PF_HANDLER = 0x1b00, MARK_NONE = 0x4ff0;
        const auto handler = [](uint32_t mark) {
            std::vector<uint8_t> h = {
                0x50, 0x53,                                // PUSH EAX; PUSH EBX
                0x0f, 0x20, 0xd0,                          // MOV EAX, CR2
                0x8b, 0x1d, 0x00, 0x40, 0x00, 0x00,        // MOV EBX, [4000h]: the log's next slot
                0x89, 0x03,                                // MOV [EBX], EAX
                0x8b, 0x44, 0x24, 0x08,                    // MOV EAX, [ESP+8]: the error code
                0x89, 0x43, 0x04,                          // MOV [EBX+4], EAX
                0xa1, 0, 0, 0, 0,                          // MOV EAX, [mark]
                0x89, 0x43, 0x08,                          // MOV [EBX+8], EAX
                0x83, 0xc3, 0x0c,                          // ADD EBX, 12
                0x89, 0x1d, 0x00, 0x40, 0x00, 0x00,        // MOV [4000h], EBX
                0x0f, 0x20, 0xd0, 0x89, 0xc3,              // MOV EAX, CR2; MOV EBX, EAX
                0xc1, 0xeb, 0x0c, 0x25, 0x00, 0xf0, 0xff, 0xff, 0x83, 0xc8, 0x07,  // SHR EBX, 12; AND EAX, ~FFFh; OR EAX, 7
                0x89, 0x04, 0x9d, 0x00, 0x90, 0x00, 0x00,  // MOV [9000h + EBX * 4], EAX
                0x0f, 0x20, 0xd8, 0x0f, 0x22, 0xd8,        // MOV EAX, CR3; MOV CR3, EAX
                0x5b, 0x58, 0x83, 0xc4, 0x04, 0xcf};       // POP EBX; POP EAX; ADD ESP, 4; IRETD
            for (unsigned i = 0; i < 4; ++i) h[21 + i] = uint8_t(mark >> (8 * i));
            return h;
        };
        const auto esc = [](Asm &a, uint8_t opcode, unsigned reg, uint32_t at) {
            a.op({opcode, uint8_t(reg << 3 | 5)}); a.d(at);
        };
        const auto prologue = [=](Asm &a, uint32_t base) {
            a.op({0xdb, 0xe3});                                    // FNINIT
            for (int n = 0; n < 8; ++n) esc(a, 0xd9, 0, 0x4f00);   // eight FLD m32
            a.op({0xdb, 0xe3});
            x87_compare_from = base + uint32_t(a.here());
            a.sti32(0x4000, 0x4004);                               // the log's first slot
        };
        // A form: its ESC and reg field, its operand's bytes, whether it
        // stores, and whether it probes its last byte first.
        struct Form { uint8_t op; unsigned reg; unsigned n; bool store; bool probe; };
        const std::vector<Form> forms = {
            {0xdb, 5, 10, false, true},   // FLD m80
            {0xdb, 7, 10, true, true},    // FSTP m80
            {0xdd, 0, 8, false, false},   // FLD m64
            {0xdd, 2, 8, true, true},     // FST m64
            {0xdd, 3, 8, true, true},     // FSTP m64
            {0xdf, 5, 8, false, false},   // FILD m64
            {0xdf, 7, 8, true, true},     // FISTP m64
            {0xd9, 0, 4, false, false},   // FLD m32
            {0xdc, 0, 8, false, false},   // FADD m64
            {0xd9, 3, 4, true, false},    // FSTP m32
            {0xdf, 0, 2, false, false},   // FILD m16
            {0xdf, 3, 2, true, false},    // FISTP m16
        };
        constexpr uint32_t MARKER = 0xa5a5a5a5, ANY = 0;
        // absent: the pages unmapped before each form (bit 0 page 10h, bit 1
        // page 11h); at: each form's operand by its size.
        struct Variant { const char *label; unsigned absent; std::function<uint32_t(unsigned)> at; uint32_t mark; };
        const std::vector<Variant> variants = {
            // The second page absent, the operand split after its first dword
            // (m80, m64), inside it (m32) or after its first byte (m16).
            {"pg-x87-straddle", 2, [](unsigned n) { return n >= 8 ? 0x10ffcu : n == 4 ? 0x10ffeu : 0x10fffu; }, 0x10ffc},
            // ... split inside the first dword, and an m80 with only its top
            // word on the second page.
            {"pg-x87-straddle-mid", 2, [](unsigned n) { return n == 10 ? 0x10ff8u : n == 8 ? 0x10ffeu : n == 4 ? 0x10ffdu : 0x10fffu; },
             0x10ff8},
            // The first page absent, the second present: the probe passes and
            // the first part faults, so CR2 is the operand's first byte.
            {"pg-x87-first-absent", 1, [](unsigned n) { return n >= 8 ? 0x10ffcu : n == 4 ? 0x10ffeu : 0x10fffu; }, 0x11000},
            // Both absent: a probe faults on the second page first, the rest
            // on the first; each form faults twice.
            {"pg-x87-both-absent", 3, [](unsigned n) { return n >= 8 ? 0x10ffcu : n == 4 ? 0x10ffeu : 0x10fffu; }, MARK_NONE},
        };
        const std::vector<uint8_t> three = {0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0xc0, 0x00, 0x40};
        for (const Variant &v : variants) {
            std::vector<std::array<uint32_t, 3>> log;
            for (const Form &f : forms) {
                const uint32_t ea = v.at(f.n), last = ea + f.n - 1, page2 = 0x11000;
                const uint32_t error = f.store ? 2 : 0, first = f.store && v.mark != MARK_NONE ? MARKER : ANY;
                if (v.absent == 2) log.push_back({f.probe ? last : page2, error, first});
                else if (v.absent == 1) log.push_back({ea, error, first});
                else if (f.probe) { log.push_back({last, error, ANY}); log.push_back({ea, error, ANY}); }
                else { log.push_back({ea, error, ANY}); log.push_back({page2, error, ANY}); }
            }
            Case c{v.label, [=](Asm &a, uint32_t base) {
                prologue(a, base);
                for (const Form &f : forms) {
                    if (f.store && v.mark != MARK_NONE) a.sti32(v.mark, MARKER);
                    if (v.absent & 1) a.sti32(pte(0x10), 0);
                    if (v.absent & 2) a.sti32(pte(0x11), 0);
                    a.op({0x0f, 0x20, 0xd8, 0x0f, 0x22, 0xd8});    // MOV EAX, CR3; MOV CR3, EAX
                    esc(a, f.op, f.reg, v.at(f.n));
                }
                esc(a, 0xd9, 6, 0x4e00);                           // FNSTENV: the pointers
            }, -1, -1, -1, {{0x10, 0x10000 | P | W | U}, {0x11, 0x11000 | P | W | U}}, {},
               {{X87_PF_HANDLER, handler(v.mark)}, {0x4f00, {0x00, 0x00, 0xc0, 0x3f}},          // f32 1.5
                {0x10ff8, std::vector<uint8_t>(16, 0)}, {0x10ffc, three}},
               false, -1, false, {{14, gate(0x18, X87_PF_HANDLER, 0x8e)}}, false, true};
            c.x87 = true;
            c.pf_log = log;
            cases.push_back(c);
        }
        // An operand past a 16-bit segment's limit (DS 10h: base 0, limit
        // FFFFh), whose probe is past it: #GP(0) before a byte moves, with
        // 32-bit addressing and with 16-bit, where the probe's offset wraps
        // and the 386 adds it with a 32-bit ALU (fes_i386_cpu, m1_xwrap).
        // Bochs stores an m80 as a qword then a word, so its FSTP m80 writes
        // eight bytes first (x87_partial_rule), and under a 16-bit address
        // size it wraps the word's offset to 0000h, so its m80 load and
        // store there complete: those two run on the RTL alone
        // (divergences.toml x87-operand-wrap).
        struct Limit { const char *label; std::vector<uint8_t> insn; bool alone; uint8_t ds = 0x10; };
        const std::vector<Limit> limits = {
            {"pg-x87-limit16-fstp64", {0x67, 0xdd, 0x1e, 0xfa, 0xff}, false},       // FSTP m64 [FFFAh], a16
            {"pg-x87-limit16-fld80", {0x67, 0xdb, 0x2e, 0xf8, 0xff}, true},         // FLD m80 [FFF8h], a16
            {"pg-x87-limit16-fstp80", {0x67, 0xdb, 0x3e, 0xf8, 0xff}, true},        // FSTP m80 [FFF8h], a16
            {"pg-x87-limit32-fstp80", {0xdb, 0x3d, 0xf8, 0xff, 0x00, 0x00}, false}, // FSTP m80 [0000FFF8h]
            {"pg-x87-limit32-fst64", {0xdd, 0x15, 0xfc, 0xff, 0x00, 0x00}, false},  // FST m64 [0000FFFCh]
            // Through DS 58h, read-only, across a page not present: the
            // store's probe checks the segment as a write first, so #GP(0)
            // before the page is walked, as Bochs's write check is too.
            {"pg-x87-ro-fstp64", {0xdd, 0x1d, 0xfc, 0x0f, 0x01, 0x00}, false, 0x58},  // FSTP m64 [10FFCh]
        };
        // The same wrap under DS 20h's 4 GiB limit: the probe's unwrapped
        // offset (10001h) is in the limit, so nothing faults, and the parts
        // wrap by the address size as Bochs's do (an m80's word at 0000h).
        {
            Case c{"pg-x87-wrap-biglimit", [=](Asm &a, uint32_t base) {
                prologue(a, base);
                esc(a, 0xd9, 0, 0x4f00);                           // FLD m32
                a.op({0x67, 0xdd, 0x16, 0xfa, 0xff});              // FST m64 [FFFAh], a16
                a.op({0x67, 0xdb, 0x3e, 0xf8, 0xff});              // FSTP m80 [FFF8h], a16
                a.op({0x67, 0xdb, 0x2e, 0xf8, 0xff});              // FLD m80 [FFF8h], a16
                esc(a, 0xd9, 6, 0x4e00);                           // FNSTENV: the pointers
            }, -1, -1, -1, {{0x10, 0x10000 | P | W | U}}, {}, {{0x4f00, {0x00, 0x00, 0xc0, 0x3f}}}};
            c.x87 = true;
            cases.push_back(c);
        }
        // A store's probe of a second page whose PTE has neither A nor D, the
        // first page absent: the probe is checked as a write, as the 386's CW B
        // is, and the first part then faults on the first page.
        {
            Case c{"pg-x87-first-absent-fresh", [=](Asm &a, uint32_t base) {
                prologue(a, base);
                esc(a, 0xd9, 0, 0x4f00);                           // FLD m32
                esc(a, 0xdd, 3, 0x10ffc);                          // FSTP m64 across 10h (absent) and 11h
                a.ldr(EBX, pte(0x11));                             // MOV EBX, 11h's PTE: its A and D
            }, -1, -1, -1, {{0x10, 0}, {0x11, 0x11000 | P | W | U}}, {},
               {{X87_PF_HANDLER, handler(pte(0x11))}, {0x4f00, {0x00, 0x00, 0xc0, 0x3f}}},
               false, -1, false, {{14, gate(0x18, X87_PF_HANDLER, 0x8e)}}, false, true};
            c.x87 = true;
            // The handler's marker is 11h's PTE as the fault leaves it: A and
            // D set by the probe (x87_ad_rule).
            c.pf_log = {{0x10ffc, 2, 0x11000 | P | W | U | A | D}};
            cases.push_back(c);
        }
        for (const Limit &l : limits) {
            Case c{l.label, [=](Asm &a, uint32_t base) {
                prologue(a, base);
                esc(a, 0xd9, 0, 0x4f00);                           // FLD m32: something to store
                a.op({0x66, 0xb8, l.ds, 0x00, 0x8e, 0xd8});         // MOV AX, DS's; MOV DS, AX
                a.b.insert(a.b.end(), l.insn.begin(), l.insn.end());
            }, 13, 0, -1, {{0x10, 0x10000 | P | W | U}, {0x11, 0}}, {},
               {{0x4f00, {0x00, 0x00, 0xc0, 0x3f}}, {0xfff8, std::vector<uint8_t>(8, 0xa5)}}};
            c.x87 = true;
            c.rtl_alone = l.alone;
            cases.push_back(c);
        }
    }
    const bool was_fitted = x87_fitted;
    const char *only = std::getenv("FES_I386_CASE");
    for (const Case &c : cases) {
        if (only && std::string(only) != c.label) continue;
        Asm a;
        a.op({0xfa, 0x31, 0xc0, 0x8e, 0xd8});                        // CLI; XOR AX, AX; MOV DS, AX
        a.op({0x0f, 0x01, 0x16}); a.w(0x2100);                      // LGDT [2100h]
        a.op({0x0f, 0x01, 0x1e}); a.w(0x2108);                      // LIDT [2108h]
        a.op({0x66, 0xb8}); a.d(PD); a.op({0x0f, 0x22, 0xd8});      // MOV EAX, PD; MOV CR3, EAX
        a.op({0x0f, 0x20, 0xc0, 0x66, 0x0d}); a.d(c.together ? 0x80000001 : 1);  // MOV EAX, CR0; OR EAX, ...
        a.op({0x0f, 0x22, 0xc0});                                   // MOV CR0, EAX
        const size_t jmp_pm = a.here();
        a.op({0xea}); a.w(0); a.w(0x18);                            // JMP 18h:pm32
        const uint16_t pm = uint16_t(CODE + a.here());
        a.b[jmp_pm + 1] = uint8_t(pm); a.b[jmp_pm + 2] = uint8_t(pm >> 8);
        a.op({0x66, 0xb8, 0x20, 0x00, 0x8e, 0xd8, 0x8e, 0xc0, 0x8e, 0xe0, 0x8e, 0xe8, 0x8e, 0xd0});  // DS ES FS GS SS 20h
        a.op({0xbc}); a.d(0x0f00);                                  // MOV ESP, 0F00h
        if (!c.together) { a.op({0x0f, 0x20, 0xc0, 0x0d}); a.d(0x80000000); a.op({0x0f, 0x22, 0xc0}); }  // PG on
        if (c.r3) {
            a.op({0x66, 0xb8, 0x38, 0x00, 0x0f, 0x00, 0xd8});       // MOV AX, 38h; LTR AX
            a.op({0x66, 0xb8, 0x30, 0x00, 0x0f, 0x00, 0xd0});       // MOV AX, 30h; LLDT AX
            a.op({0x68}); a.d(0x83); a.op({0x68}); a.d(0x0d00); a.op({0x9c, 0x68}); a.d(0x7b);  // SS, ESP, EFLAGS, CS
            const size_t at = a.here();
            a.op({0x68}); a.d(0); a.op({0xcf});                     // PUSH r3; IRETD
            const uint32_t r3 = CODE + uint32_t(a.here());
            for (int i = 0; i < 4; ++i) a.b[at + 1 + i] = uint8_t(r3 >> (8 * i));
            if (std::string(c.label) != "pg-r3-exec-sup")
                a.op({0x66, 0xb8, 0x83, 0x00, 0x8e, 0xd8, 0x8e, 0xc0});  // MOV AX, 83h; MOV DS, AX; MOV ES, AX
        }
        c.body(a, CODE);
        a.op({0xf4});
        std::map<uint32_t, uint8_t> image;
        for (size_t i = 0; i < a.b.size(); ++i) image[CODE + uint32_t(i)] = a.b[i];
        // The TSS's ring-0 stack: SS0 10h, ESP0 0E00h.
        for (auto [address, value] : {std::pair{0x2504u, 0x00}, {0x2505u, 0x0e}, {0x2508u, 0x10}}) image[address] = uint8_t(value);
        for (unsigned n = 0; n < GDT_ENTRIES; ++n)
            for (unsigned i = 0; i < 8; ++i) image[GDT + 8 * n + i] = uint8_t(gdt[n] >> (8 * i));
        for (unsigned n = 0; n < 4; ++n)
            for (unsigned i = 0; i < 8; ++i) image[LDT + 8 * n + i] = uint8_t(ldt[n] >> (8 * i));
        std::array<uint64_t, 48> idt;
        for (unsigned v = 0; v < 48; ++v) idt[v] = gate(0x08, 0x1800, 0x8e);
        idt[0x2b] = gate(0x08, 0x1800, 0xee);
        for (auto [v, g] : c.gates) idt[v] = g;
        for (unsigned v = 0; v < 48; ++v)
            for (unsigned i = 0; i < 8; ++i) image[IDT + 8 * v + i] = uint8_t(idt[v] >> (8 * i));
        for (unsigned i = 0; i < 6; ++i) {
            image[0x2100 + i] = uint8_t((uint64_t(GDT) << 16 | (8 * GDT_ENTRIES - 1)) >> (8 * i));
            image[0x2108 + i] = uint8_t((uint64_t(IDT) << 16 | (48 * 8 - 1)) >> (8 * i));
        }
        image[0x1800] = 0xf4;                                        // HLT
        // The tables: PDE 0 and 1, identity pages 0-0Fh (user), the case's.
        std::map<uint32_t, uint32_t> entry;
        entry[PD] = PT0 | 0x07;
        entry[PD + 4] = PT1 | 0x07;
        for (uint32_t p = 0; p < 0x10; ++p) entry[pte(p)] = p << 12 | 0x07;
        for (auto [n, v] : c.pdes) entry[PD + 4 * n] = v;
        for (auto [p, v] : c.ptes) entry[p < 0x400 ? pte(p) : PT1 + 4 * (p - 0x400)] = v;
        for (auto [address, v] : entry)
            for (unsigned i = 0; i < 4; ++i) image[address + i] = uint8_t(v >> (8 * i));
        for (const auto &[address, bytes] : c.mem)
            for (size_t i = 0; i < bytes.size(); ++i) image[address + uint32_t(i)] = bytes[i];
        for (auto [address, value] : image) {
            bus.ram[address] = rtl.poke(address, value);
            oracle.invalidate(address, 1);
        }
        State state;
        for (int k = 0; k < 6; ++k) state.seg[k] = fes_i386::real_mode_segment(0);
        state.eip = CODE;
        state.gpr[fes_i386::REG_ESP] = 0x0f00;
        state.cr0 = c.x87 ? 0x7ffffff0 | 0x10 : 0x7ffffff0;
        x87_fitted = c.x87 || was_fitted;
        oracle.set_at_coprocessor(x87_fitted);
        oracle.reset();
        oracle.set_state(state);
        oracle.set_a20(!c.a20m);
        rtl.top.a20m = c.a20m;
        rtl.start(state);
        Mismatches out;
        Outcome outcome;
        if (c.rtl_alone) {
            for (int n = 0; n < 128 && !rtl.stopped(); ++n) {
                if (rtl.next() != Rtl::Event::Retired) {
                    out.add(std::string(c.label) + ".event", 0, 1);
                    break;
                }
                if (rtl.top.trace_exception) {
                    if (rtl.top.trace_vector == c.soft) outcome.interrupt = c.soft;
                    else { outcome.exception = int(rtl.top.trace_vector); break; }
                }
            }
            outcome.halted = rtl.stopped();
        } else {
            try {
                outcome = lockstep(oracle, bus, rtl, entries, Fields{}, c.x87 ? 1500 : 96, !c.through, summary, out, 0, nullptr, nullptr, std::string(c.label) == "pg-rep-movs-long");
            } catch (const std::exception &error) {
                out.add(std::string(c.label) + ".oracle-error:" + error.what(), 0, 1);
                oracle.reset();
            }
        }
        const State s = rtl.state();
        const std::string label = c.label;
        if (c.rtl_alone && c.soft >= 0 && outcome.halted && outcome.interrupt < 0) {
            // The software INT's delivery is not traced as an exception.
            // Its 386 gate must leave the return CS:EIP on the ring-0 stack
            // and reach the handler's HLT; no other path reaches that frame.
            const uint32_t at = s.seg[fes_i386::SEG_SS].base + s.gpr[fes_i386::REG_ESP];
            const auto dword = [&](uint32_t p) {
                return uint32_t(rtl.ram[p]) | uint32_t(rtl.ram[p + 1]) << 8
                     | uint32_t(rtl.ram[p + 2]) << 16 | uint32_t(rtl.ram[p + 3]) << 24;
            };
            if (at + 7 < RAM_BYTES && s.seg[fes_i386::SEG_CS].selector == 0x08
                && dword(at) == CODE + uint32_t(a.b.size()) - 1 && (dword(at + 4) & 0xffff) == 0x7b)
                outcome.interrupt = c.soft;
        }
        if (c.pte_ad >= 0) {
            const unsigned got = rtl.ram[pte(0x10)] & (A | D);
            if (got != unsigned(c.pte_ad)) out.add(label + ".pte-ad", unsigned(c.pte_ad), got);
        }
        if (c.word >= 0) {
            const unsigned got = rtl.ram[0x20000] | unsigned(rtl.ram[0x20001]) << 8;
            if (got != unsigned(c.word)) out.add(label + ".word", unsigned(c.word), got);
        }
        if (c.zf >= 0 && bool(s.eflags & 0x40) != bool(c.zf)) out.add(label + ".zf", c.zf, bool(s.eflags & 0x40));
        if (c.ending == -1) {
            if (!outcome.halted) out.add(label + ".halt", 1, 0);
            if (outcome.exception >= 0 && !c.through) out.add(label + ".exception", 0xff, uint32_t(outcome.exception));
            if (outcome.interrupt != c.soft) out.add(label + ".interrupt", uint32_t(c.soft), uint32_t(outcome.interrupt));
        } else if (c.ending == -2) {
            if (!outcome.shutdown) out.add(label + ".shutdown", 1, 0);
        } else {
            if (outcome.exception != c.ending)
                out.add(label + ".exception", uint32_t(c.ending), outcome.exception < 0 ? 0xffu : uint32_t(outcome.exception));
            // The error code: the frame's last push, at SS:ESP (identity-mapped).
            if (c.error >= 0 && outcome.exception == c.ending) {
                const uint32_t at = s.seg[fes_i386::SEG_SS].base + (s.gpr[fes_i386::REG_ESP] & 0xffff);
                const uint32_t got = rtl.ram[at] | uint32_t(rtl.ram[at + 1]) << 8;
                if (got != uint32_t(c.error)) out.add(label + ".error-code", uint32_t(c.error), got);
            }
        }
        if (c.cr2 >= 0 && s.cr2 != uint32_t(c.cr2)) out.add(label + ".cr2", uint32_t(c.cr2), s.cr2);
        if (c.x87 && c.rtl_alone) {
            // The x87 limit cases the RTL runs alone: nothing moved. The
            // stack still holds the one FLD m32 (TOP 7), and the store's
            // operand keeps its A5h bytes.
            if (((rtl.x87_state().status >> 11) & 7) != 7) out.add(label + ".x87-top", 7, (rtl.x87_state().status >> 11) & 7);
            for (uint32_t a = 0xfff8; a < 0x10000; ++a)
                if (rtl.ram[a] != 0xa5) out.add(label + ".operand." + hex(a), 0xa5, rtl.ram[a]);
        }
        if (c.x87 && !c.pf_log.empty()) {
            // The handler's log, from 4004h to the slot 4000h names: CR2,
            // the error code and the marker's dword (0 in pf_log: any).
            const auto dword = [&](uint32_t x) {
                return uint32_t(rtl.ram[x]) | uint32_t(rtl.ram[x + 1]) << 8 | uint32_t(rtl.ram[x + 2]) << 16
                     | uint32_t(rtl.ram[x + 3]) << 24;
            };
            std::vector<std::array<uint32_t, 3>> log;
            for (uint32_t at = 0x4004; at + 12 <= dword(0x4000) && at < 0x4400; at += 12)
                log.push_back({dword(at), dword(at + 4), dword(at + 8)});
            if (log.size() != c.pf_log.size()) out.add(label + ".pf-count", uint32_t(c.pf_log.size()), uint32_t(log.size()));
            for (size_t n = 0; n < std::min(log.size(), c.pf_log.size()); ++n) {
                const std::string at = label + ".pf" + std::to_string(n);
                if (log[n][0] != c.pf_log[n][0]) out.add(at + "-cr2", c.pf_log[n][0], log[n][0]);
                if (log[n][1] != c.pf_log[n][1]) out.add(at + "-error", c.pf_log[n][1], log[n][1]);
                if (c.pf_log[n][2] && log[n][2] != c.pf_log[n][2]) out.add(at + "-marker", c.pf_log[n][2], log[n][2]);
            }
        }
        if (label.rfind("pg-r3-pushf", 0) == 0) {
            const uint32_t at = s.seg[fes_i386::SEG_SS].base + s.gpr[fes_i386::REG_ESP];
            const auto rd32 = [&](uint32_t x) {
                return uint32_t(rtl.ram[x]) | uint32_t(rtl.ram[x + 1]) << 8
                     | uint32_t(rtl.ram[x + 2]) << 16 | uint32_t(rtl.ram[x + 3]) << 24;
            };
            const bool word = label.find("pushfw") != std::string::npos;
            const bool crossing = label.find("wrap") != std::string::npos;
            const bool mapped = label.find("-mapped") != std::string::npos;
            const uint32_t expected_eip = CODE + uint32_t(a.b.size()) - 1 - (word ? 2u : 1u);
            if (uint64_t(at) + 23 >= RAM_BYTES) out.add(label + ".frame-range", 0, at);
            else {
                if (rd32(at+4) != expected_eip) out.add(label + ".frame-eip", expected_eip, rd32(at+4));
                if ((rd32(at+8) & 0xffff) != 0x7b) out.add(label + ".frame-cs", 0x7b, rd32(at+8));
                if (rd32(at+16) != uint32_t(crossing)) out.add(label + ".frame-esp", uint32_t(crossing), rd32(at+16));
                if ((rd32(at+20) & 0xffff) != 0x83) out.add(label + ".frame-ss", 0x83, rd32(at+20));
            }
            if (crossing && mapped) {
                if (rtl.ram[0x20fff] != 0xa5) out.add(label + ".partial-write", 0xa5, rtl.ram[0x20fff]);
                if (rtl.ram[PD + 4092] & (A | D)) out.add(label + ".high-pde-ad", 0, rtl.ram[PD + 4092] & (A | D));
                if (rtl.ram[PT1 + 4092] & (A | D)) out.add(label + ".high-pte-ad", 0, rtl.ram[PT1 + 4092] & (A | D));
            }
        }
        if (label == "pg-r3-pushfw-inlimit-np" && s.cr2 != 0xfffffffeu) out.add(label + ".cr2-full", 0xfffffffeu, s.cr2);
        if (label == "pg-r3-pushfd-inlimit-np" && s.cr2 != 0xfffffffcu) out.add(label + ".cr2-full", 0xfffffffcu, s.cr2);
        end_run(bus, rtl, outcome.halted, out);
        oracle.set_a20(true);
        rtl.top.a20m = 0;
        summary.cycles += rtl.cycles;
        rtl.cycles = 0;
        for (auto [address, value] : image) {
            bus.ram[address] = rtl.poke(address, 0);
            oracle.invalidate(address, 1);
        }
        for (uint32_t address : rtl.written) {
            if (address < RAM_BYTES) bus.ram[address] = rtl.poke(address, 0);
            oracle.invalidate(address, 1);
        }
        rtl.written.clear();
        ++summary.runs;
        if (out.items.empty()) {
            ++summary.passed;
        } else {
            ++summary.failed;
            std::cout << "FAIL paging:" << label;
            for (const auto &item : out.items) std::cout << ' ' << item;
            std::cout << '\n';
        }
    }
    x87_fitted = was_fitted;
    x87_compare_from = 0;
    oracle.set_at_coprocessor(was_fitted);
    return 0;
}

// ---- The ESC instructions with no 387 (directed) -------------------------------------
// docs/i386-cpu-design.md's FPU section, which no corpus covers. Every case
// runs in lockstep with Bochs under the no-387 rule (EscStep), and the bench
// also checks what the empty socket gives, worked out here apart from the
// oracle. Three environments: real mode (CS 0FF0h, code at 0200h, so the
// instruction pointer's linear address has bit 16 set; DS 0700h, ES 8000h,
// SS 0, SP 0F00h); 16-bit protected mode (CS 08h; DS 20h, base 7000h; ES
// 28h, base 18000h; SS 10h), and 32-bit (CS 18h, flat, 32-bit; the same
// data segments), each entered from 0000:1000 as run_pmode_cases does, with
// every IDT gate (or real-mode vector) at a HLT. The cases:
//   form.<env>.<op><modrm>  MOV AX, 1234h; FLD dword [180h], which sets the
//       x87 pointers; the form, a memory form's operand at [100h]; FNSTENV
//       [300h]; HLT. Checked: the form's stores at 100h (FNSTSW and FNSTCW
//       FFFFh, FNSTENV's and FNSAVE's layouts) and nothing else there; AX
//       (FFFFh after FNSTSW AX); the pointers FNSTENV stores at 300h, the
//       form's CS and EIP and a memory form's DS and offset, but a control
//       form's, which leaves them. Every ModRM of every opcode: register
//       forms by their byte, memory forms by their reg field.
//   fault.*  An operand past a limit: real mode at DS:FFFFh, every memory
//       form, raises #GP(0) when the form accesses memory and retires when
//       it does not (FST, FIST, FBSTP, the reserved ones); at SS:FFFFh
//       (BP-based), #SS(0); in 16-bit protected mode a read-only DS
//       refuses the stores, a 256-byte DS the reads, and FNSAVE's register
//       image past it faults after the environment's stores.
//   wrap.*  FNSTENV with a 32-bit layout at DS:FFF0h in real mode: each
//       field wraps at 64 KiB, as Bochs wraps them.
//   nm.<form>.<cr0>  EM, MP and TS in each combination: an ESC form raises
//       #NM when EM or TS is set, WAIT when MP and TS are; otherwise each
//       retires.
//   lock.*  LOCK raises #UD on an ESC form, before EM's #NM.
//   layout.*  FNSTENV and FNSAVE in both operand sizes in each environment,
//       after a load through ES (and a 32-bit SIB address, and a 32-bit
//       address in real mode).
//   detect.*  FPU detection routines, which must find no coprocessor: the
//       FNSTSW low byte and FNSTCW 103Fh test (Intel's), the FNSTCW high
//       byte, the WAIT forms (FINIT, FSTSW), FNSTSW AX, and DOS/4GW's
//       FNINIT, FNSTSW, FNSTCW at its start; BL is 1 for a coprocessor and
//       0 for none.
int run_no387_cases(fes_i386::Oracle &oracle, OracleBus &bus, Rtl &rtl, const std::vector<Entry> &entries,
                    Summary &summary) {
    struct Asm {
        bool c32 = false;
        std::vector<uint8_t> b;
        void op(std::initializer_list<uint8_t> bytes) { b.insert(b.end(), bytes); }
        void w(uint16_t v) { b.push_back(uint8_t(v)); b.push_back(uint8_t(v >> 8)); }
        void d(uint32_t v) { w(uint16_t(v)); w(uint16_t(v >> 16)); }
        size_t here() const { return b.size(); }
        // A ModRM memory operand at [off]: disp16 in 16-bit code, disp32 in 32-bit.
        void m(unsigned reg, uint32_t off) {
            b.push_back(uint8_t(reg << 3 | (c32 ? 5 : 6)));
            if (c32) d(off); else w(uint16_t(off));
        }
        void esc(uint8_t opcode, unsigned reg, uint32_t off) { b.push_back(opcode); m(reg, off); }
        void ax(uint16_t v) { if (c32) b.push_back(0x66); b.push_back(0xb8); w(v); }  // MOV AX, v
    };
    constexpr uint32_t CODE = 0x1000, GDT = 0x2000, IDT = 0x3000, HANDLER = 0x1800, DATA = 0x7000, EXTRA = 0x18000;
    auto desc = [](uint32_t base, uint32_t limit, uint8_t ar, bool g, bool db) {
        return uint64_t(limit & 0xffff) | uint64_t(base & 0xffff) << 16 | uint64_t((base >> 16) & 0xff) << 32
             | uint64_t(ar) << 40 | uint64_t((limit >> 16) & 0xf) << 48 | uint64_t(db) << 54 | uint64_t(g) << 55
             | uint64_t(base >> 24) << 56;
    };
    auto gate = [](uint16_t sel, uint32_t off, uint8_t ar) {
        return (off & 0xffff) | uint64_t(sel) << 16 | uint64_t(ar) << 40 | uint64_t(off >> 16) << 48;
    };
    //   08h code 16-bit, base 0, 64K      20h data, base 7000h, 64K     30h data read-only, base 7000h
    //   10h data, base 0, 64K             28h data, base 18000h, 64K    38h data, base 7000h, limit FFh
    //   18h code 32-bit, flat
    const uint64_t gdt[8] = {0, desc(0, 0xffff, 0x9b, false, false), desc(0, 0xffff, 0x93, false, false),
                             desc(0, 0xfffff, 0x9b, true, true), desc(DATA, 0xffff, 0x93, false, false),
                             desc(EXTRA, 0xffff, 0x93, false, false), desc(DATA, 0xffff, 0x91, false, false),
                             desc(DATA, 0xff, 0x93, false, false)};
    enum EnvKind { REAL, PM16, PM32 };
    struct Env { EnvKind kind; const char *name; uint16_t cs, ds, es; };
    const Env envs[3] = {{REAL, "real", 0x0ff0, 0x0700, 0x8000}, {PM16, "pm16", 0x08, 0x20, 0x28},
                         {PM32, "pm32", 0x18, 0x20, 0x28}};
    constexpr uint32_t REAL_IP = 0x0200;

    // The x87 pointers' words in the 387's layouts (the FES CPU's "x87
    // pointers"): all ones for the 387's fields, its opcode and the 32-bit
    // layouts' reserved halves; in real mode, the selector times 16 plus the
    // offset.
    auto env_image = [](bool pe, bool o32, const fes_i386::X87Pointers &p) {
        uint32_t f[7] = {0xffffffffu, 0xffffffffu, 0xffffffffu, 0, 0, 0, 0};
        if (pe) {
            f[3] = p.ip;
            f[4] = 0x07ff0000u | p.cs;
            f[5] = p.dp;
            f[6] = 0xffff0000u | p.ds;
        } else {
            const uint32_t lip = (uint32_t(p.cs) << 4) + p.ip, ldp = (uint32_t(p.ds) << 4) + p.dp;
            f[3] = 0xffff0000u | (lip & 0xffff);
            f[4] = ((lip & 0xffff0000u) >> 4) | 0x7ff;
            f[5] = 0xffff0000u | (ldp & 0xffff);
            f[6] = (ldp & 0xffff0000u) >> 4;
        }
        std::vector<uint8_t> image;
        for (uint32_t v : f)
            for (unsigned i = 0; i < (o32 ? 4u : 2u); ++i) image.push_back(uint8_t(v >> (8 * i)));
        return image;
    };
    // The 387's control forms, which leave the x87 pointers, and the forms
    // that access memory.
    auto control = [](uint8_t op, uint8_t modrm) {
        const unsigned reg = (modrm >> 3) & 7;
        if (modrm < 0xc0) return (op == 0xd9 && reg >= 4) || (op == 0xdd && (reg == 4 || reg == 6 || reg == 7));
        return (op == 0xdb && modrm >= 0xe0 && modrm <= 0xe4) || (op == 0xdf && modrm == 0xe0);
    };
    auto accesses = [](uint8_t op, uint8_t modrm) {
        const unsigned reg = (modrm >> 3) & 7;
        if (modrm >= 0xc0) return false;
        switch (op) {
        case 0xd9: return reg == 0 || reg >= 4;
        case 0xdb: return reg == 0 || reg == 5;
        case 0xdd: return reg == 0 || reg == 4 || reg == 6 || reg == 7;
        case 0xdf: return reg == 0 || reg == 4 || reg == 5;
        default: return true;  // D8, DA, DC, DE: arithmetic with a memory operand
        }
    };

    struct Check { uint32_t address; std::vector<uint8_t> bytes; };
    struct Case {
        std::string label;
        const Env *env;
        std::vector<uint8_t> body;      // after the environment's prologue
        uint32_t cr0 = 0;               // MP, EM, TS (bits 1-3)
        int vector = -1;                // the exception the run must end in, else HLT
        std::vector<Check> checks;      // bytes the run must leave, at linear addresses
        int ax = -1, bl = -1;           // AX and BL after the run, if checked
        uint16_t bp = 0;
    };
    std::vector<Case> cases;
    auto prologue = [&](Asm &a, const Env &e) {
        if (e.kind == REAL) return;
        a.c32 = false;
        a.op({0xfa, 0x31, 0xc0, 0x8e, 0xd8});                    // CLI; XOR AX, AX; MOV DS, AX
        a.op({0x0f, 0x01, 0x16}); a.w(0x2100);                  // LGDT [2100h]
        a.op({0x0f, 0x01, 0x1e}); a.w(0x2108);                  // LIDT [2108h]
        a.op({0x0f, 0x20, 0xc0, 0x0c, 0x01, 0x0f, 0x22, 0xc0});  // MOV EAX, CR0; OR AL, 1; MOV CR0, EAX
        const size_t jmp = a.here();
        a.op({0xea}); a.w(0); a.w(e.cs);                        // JMP cs:pm
        const uint16_t pm = uint16_t(CODE + a.here());
        a.b[jmp + 1] = uint8_t(pm); a.b[jmp + 2] = uint8_t(pm >> 8);
        a.c32 = e.kind == PM32;
        a.ax(e.ds); a.op({0x8e, 0xd8});                          // MOV DS, AX
        a.ax(e.es); a.op({0x8e, 0xc0});                          // MOV ES, AX
        a.ax(0x10); a.op({0x8e, 0xd0});                          // MOV SS, AX
        a.op({0xbc}); if (a.c32) a.d(0x0f00); else a.w(0x0f00);  // MOV (E)SP, 0F00h
    };
    // Where the case's body starts: its CS offset, and the pointers' model.
    auto start = [&](const Env &e, Asm &a) { return e.kind == REAL ? REAL_IP + uint32_t(a.here()) : CODE + uint32_t(a.here()); };
    auto data = [&](const Env &e) { return e.kind == REAL ? uint32_t(e.ds) << 4 : DATA; };

    // form.*: every ModRM of every ESC opcode in each environment.
    for (const Env &e : envs) {
        for (unsigned op = 0xd8; op <= 0xdf; ++op) {
            for (unsigned modrm = 0; modrm < 0x100; ++modrm) {
                const bool mem = modrm < 0xc0;
                if (mem && (modrm & 0xc7) != 0) continue;  // one memory form per reg field
                Asm a;
                prologue(a, e);
                a.c32 = e.kind == PM32;
                Asm body;
                body.c32 = a.c32;
                const uint32_t base = start(e, a);
                body.ax(0x1234);
                const uint32_t fld_ip = base + uint32_t(body.here());
                body.esc(0xd9, 0, 0x180);                       // FLD dword [180h]
                const uint32_t form_ip = base + uint32_t(body.here());
                if (mem) body.esc(uint8_t(op), (modrm >> 3) & 7, 0x100);
                else body.op({uint8_t(op), uint8_t(modrm)});
                body.esc(0xd9, 6, 0x300);                       // FNSTENV [300h]
                const bool pe = e.kind != REAL, o32 = e.kind == PM32;
                fes_i386::X87Pointers before{fld_ip, 0x180, e.cs, e.ds};
                fes_i386::X87Pointers after = before;
                const uint8_t form_modrm = mem ? uint8_t(modrm | (o32 ? 5 : 6)) : uint8_t(modrm);
                if (!control(uint8_t(op), form_modrm)) {
                    after.ip = form_ip;
                    if (mem) after.dp = 0x100;
                }
                Case c;
                c.label = std::string("form.") + e.name + "." + hex(op).substr(hex(op).size() - 2) + "." +
                          (mem ? "m" + std::to_string((modrm >> 3) & 7) : hex(modrm | 0x100).substr(1));
                c.env = &e;
                c.body = body.b;
                // The form's operand at 100h, a pattern but for what it stores.
                std::vector<uint8_t> operand(0x70);
                for (unsigned i = 0; i < operand.size(); ++i) operand[i] = uint8_t(0x10 + i);
                if (mem && op == 0xd9 && ((modrm >> 3) & 7) == 7) operand[0] = operand[1] = 0xff;      // FNSTCW
                if (mem && op == 0xdd && ((modrm >> 3) & 7) == 7) operand[0] = operand[1] = 0xff;      // FNSTSW
                if (mem && (op == 0xd9 || op == 0xdd) && ((modrm >> 3) & 7) == 6) {                    // FNSTENV, FNSAVE
                    const std::vector<uint8_t> image = env_image(pe, o32, before);
                    std::copy(image.begin(), image.end(), operand.begin());
                    if (op == 0xdd) std::fill(operand.begin() + long(image.size()), operand.begin() + long(image.size()) + 80, 0xff);
                }
                c.checks.push_back({data(e) + 0x100, operand});
                c.checks.push_back({data(e) + 0x300, env_image(pe, o32, after)});
                c.ax = op == 0xdf && modrm == 0xe0 ? 0xffff : 0x1234;
                cases.push_back(c);
            }
        }
    }
    // fault.*: every memory form with its operand at DS:FFFFh, in real mode.
    for (unsigned op = 0xd8; op <= 0xdf; ++op) {
        for (unsigned reg = 0; reg < 8; ++reg) {
            Asm body;
            body.esc(uint8_t(op), reg, 0xffff);
            Case c;
            c.label = "fault.real." + hex(op).substr(hex(op).size() - 2) + ".m" + std::to_string(reg);
            c.env = &envs[REAL];
            c.body = body.b;
            c.vector = accesses(uint8_t(op), uint8_t(reg << 3 | 6)) ? 13 : -1;
            cases.push_back(c);
        }
    }
    // At SS:FFFFh through BP: #SS(0) for FLD, FNSTSW, FNSTENV; FST retires.
    for (auto [name, op, reg, vector] : std::initializer_list<std::tuple<const char *, uint8_t, unsigned, int>>{
             {"fld", 0xd9, 0, 12}, {"fnstsw", 0xdd, 7, 12}, {"fnstenv", 0xd9, 6, 12}, {"fst", 0xd9, 2, -1}}) {
        Case c;
        c.label = std::string("fault.real.ss.") + name;
        c.env = &envs[REAL];
        c.body = {op, uint8_t(0x46 | reg << 3), 0x00};  // op [BP+0]
        c.bp = 0xffff;
        c.vector = vector;
        cases.push_back(c);
    }
    // 16-bit protected mode: DS read-only (30h), then DS of 256 bytes (38h).
    for (auto [name, op, reg, sel, off, vector] :
         std::initializer_list<std::tuple<const char *, uint8_t, unsigned, uint16_t, uint16_t, int>>{
             {"ro.fnstsw", 0xdd, 7, 0x30, 0x100, 13}, {"ro.fnstcw", 0xd9, 7, 0x30, 0x100, 13},
             {"ro.fnstenv", 0xd9, 6, 0x30, 0x100, 13}, {"ro.fnsave", 0xdd, 6, 0x30, 0x100, 13},
             {"ro.fst", 0xd9, 2, 0x30, 0x100, -1}, {"ro.fld", 0xd9, 0, 0x30, 0x100, -1},
             {"small.fld", 0xd9, 0, 0x38, 0x100, 13}, {"small.fst", 0xd9, 2, 0x38, 0x100, -1},
             {"small.fld-m64", 0xdd, 0, 0x38, 0xfc, 13}, {"small.fldenv", 0xd9, 4, 0x38, 0xf8, 13},
             {"small.fnstenv", 0xd9, 6, 0x38, 0xf0, -1}, {"small.fnsave-partial", 0xdd, 6, 0x38, 0xf0, 13}}) {
        Asm body;
        body.ax(sel); body.op({0x8e, 0xd8});  // MOV DS, AX
        body.esc(op, reg, off);
        Case c;
        c.label = std::string("fault.pm16.") + name;
        c.env = &envs[PM16];
        c.body = body.b;
        c.vector = vector;
        cases.push_back(c);
    }
    // wrap.*: a 32-bit FNSTENV at DS:FFF0h in real mode.
    {
        Asm body;
        body.op({0x66}); body.esc(0xd9, 6, 0xfff0);
        Case c;
        c.label = "wrap.real.fnstenv-o32";
        c.env = &envs[REAL];
        c.body = body.b;
        const std::vector<uint8_t> image = env_image(false, true, fes_i386::X87Pointers{});
        const uint32_t ds = uint32_t(envs[REAL].ds) << 4;
        c.checks.push_back({ds + 0xfff0, std::vector<uint8_t>(image.begin(), image.begin() + 16)});
        c.checks.push_back({ds, std::vector<uint8_t>(image.begin() + 16, image.end())});
        cases.push_back(c);
    }
    // nm.*: each form under each combination of EM, MP and TS.
    const std::vector<std::pair<const char *, std::vector<uint8_t>>> nm_forms = {
        {"fninit", {0xdb, 0xe3}}, {"fnstsw-ax", {0xdf, 0xe0}}, {"fnop", {0xd9, 0xd0}}, {"fcmovb", {0xda, 0xc0}},
        {"db-e7", {0xdb, 0xe7}}, {"fld", {0xd9, 0x06, 0x00, 0x01}}, {"fst", {0xd9, 0x16, 0x00, 0x01}},
        {"d9-m1", {0xd9, 0x0e, 0x00, 0x01}}, {"fnstenv", {0xd9, 0x36, 0x00, 0x01}},
        {"fnsave", {0xdd, 0x36, 0x00, 0x01}}, {"frstor", {0xdd, 0x26, 0x00, 0x01}}, {"wait", {0x9b}}};
    for (const auto &[name, bytes] : nm_forms) {
        for (uint32_t bits = 0; bits < 8; ++bits) {
            const bool mp = bits & 1, em = bits & 2, ts = bits & 4;
            Case c;
            c.label = std::string("nm.") + name + "." + (mp ? "mp" : "") + (em ? "em" : "") + (ts ? "ts" : "") +
                      (bits ? "" : "none");
            c.env = &envs[REAL];
            c.body = bytes;
            c.cr0 = bits << 1;
            c.vector = (bytes[0] == 0x9b ? mp && ts : em || ts) ? 7 : -1;
            cases.push_back(c);
        }
    }
    // LOCK raises #UD on every ESC form, before EM's #NM.
    for (auto [name, cr0, bytes] : std::initializer_list<std::tuple<const char *, uint32_t, std::vector<uint8_t>>>{
             {"lock.fninit", 0, {0xf0, 0xdb, 0xe3}}, {"lock.fld", 0, {0xf0, 0xd9, 0x06, 0x00, 0x01}},
             {"lock.fninit-em", 4, {0xf0, 0xdb, 0xe3}}, {"lock.es-fld", 0, {0xf0, 0x26, 0xd9, 0x06, 0x00, 0x01}}}) {
        Case c;
        c.label = name;
        c.env = &envs[REAL];
        c.body = bytes;
        c.cr0 = cr0;
        c.vector = 6;
        cases.push_back(c);
    }
    {
        // Real mode, a 32-bit address (67h): FLD dword [00000120h].
        Asm body;
        const uint32_t fld_ip = REAL_IP;
        body.op({0x67, 0xd9, 0x05}); body.d(0x120);
        body.esc(0xd9, 6, 0x200);
        Case c;
        c.label = "layout.real.a32";
        c.env = &envs[REAL];
        c.body = body.b;
        c.checks.push_back({(uint32_t(envs[REAL].ds) << 4) + 0x200,
                            env_image(false, false, fes_i386::X87Pointers{fld_ip, 0x120, envs[REAL].cs, envs[REAL].ds})});
        cases.push_back(c);
    }
    // layout.*: FNSTENV and FNSAVE in each size, after FLD dword ES:[120h].
    for (const Env &e : envs) {
        for (bool o32 : {false, true}) {
            for (bool save : {false, true}) {
                Asm a;
                prologue(a, e);
                a.c32 = e.kind == PM32;
                Asm body;
                body.c32 = a.c32;
                const uint32_t base = start(e, a);
                const uint32_t fld_ip = base;
                body.op({0x26}); body.esc(0xd9, 0, 0x120);   // FLD dword ES:[120h]
                if (o32 != body.c32) body.op({0x66});
                body.esc(save ? 0xdd : 0xd9, 6, 0x200);     // FNSAVE or FNSTENV [200h]
                Case c;
                c.label = std::string("layout.") + e.name + (o32 ? ".o32." : ".o16.") + (save ? "fnsave" : "fnstenv");
                c.env = &e;
                c.body = body.b;
                std::vector<uint8_t> image = env_image(e.kind != REAL, o32, fes_i386::X87Pointers{fld_ip, 0x120, e.cs, e.es});
                if (save) image.insert(image.end(), 80, 0xff);
                c.checks.push_back({data(e) + 0x200, image});
                cases.push_back(c);
            }
        }
    }
    {
        // 32-bit protected mode, a SIB address: FLD dword [EAX+ECX*4+10h]
        // with EAX 100h and ECX 8: the data pointer 130h.
        Asm a;
        prologue(a, envs[PM32]);
        Asm body;
        body.c32 = true;
        const uint32_t base = start(envs[PM32], a);
        body.op({0xb8}); body.d(0x100); body.op({0xb9}); body.d(8);   // MOV EAX, 100h; MOV ECX, 8
        const uint32_t fld_ip = base + uint32_t(body.here());
        body.op({0xd9, 0x44, 0x88, 0x10});                            // FLD dword [EAX+ECX*4+10h]
        body.esc(0xd9, 6, 0x200);
        Case c;
        c.label = "layout.pm32.sib";
        c.env = &envs[PM32];
        c.body = body.b;
        c.checks.push_back({DATA + 0x200, env_image(true, true, fes_i386::X87Pointers{fld_ip, 0x130, 0x18, 0x20})});
        cases.push_back(c);
    }
    // detect.*: FPU detection routines, in real mode and 32-bit protected
    // mode. Each ends with BL 1 (a coprocessor) or 0 (none) and a HLT.
    for (EnvKind kind : {REAL, PM32}) {
        const Env &e = envs[kind];
        auto routine = [&](const char *name, std::function<void(Asm &, std::vector<size_t> &)> test) {
            Asm body;
            body.c32 = kind == PM32;
            std::vector<size_t> to_none;  // rel8 jumps to the no-coprocessor ending
            test(body, to_none);
            body.op({0xb3, 0x01, 0xf4});  // MOV BL, 1; HLT
            const size_t none = body.here();
            body.op({0xb3, 0x00});        // MOV BL, 0 (HLT follows)
            for (size_t at : to_none) body.b[at] = uint8_t(none - (at + 1));
            Case c;
            c.label = std::string("detect.") + e.name + "." + name;
            c.env = &e;
            c.body = body.b;
            c.bl = 0;
            cases.push_back(c);
        };
        auto jne = [](Asm &a, std::vector<size_t> &to) { a.op({0x75, 0}); to.push_back(a.here() - 1); };
        auto movw = [](Asm &a, uint32_t off, uint16_t v) {  // MOV word [off], v
            if (a.c32) a.op({0x66});
            a.op({0xc7}); a.m(0, off); a.w(v);
        };
        routine("intel", [&](Asm &a, std::vector<size_t> &to) {
            a.op({0xdb, 0xe3});                                   // FNINIT
            movw(a, 0x100, 0x5a5a);
            a.esc(0xdd, 7, 0x100);                                // FNSTSW [100h]
            a.op({0x80}); a.m(7, 0x100); a.op({0x00});            // CMP byte [100h], 0
            jne(a, to);
            a.esc(0xd9, 7, 0x100);                                // FNSTCW [100h]
            if (a.c32) a.op({0x66});
            a.op({0xa1}); if (a.c32) a.d(0x100); else a.w(0x100); // MOV AX, [100h]
            if (a.c32) a.op({0x66});
            a.op({0x25}); a.w(0x103f);                            // AND AX, 103Fh
            if (a.c32) a.op({0x66});
            a.op({0x3d}); a.w(0x003f);                            // CMP AX, 3Fh
            jne(a, to);
        });
        routine("cw-high", [&](Asm &a, std::vector<size_t> &to) {
            a.op({0xdb, 0xe3});                                   // FNINIT
            movw(a, 0x102, 0);
            a.esc(0xd9, 7, 0x102);                                // FNSTCW [102h]
            a.op({0x80}); a.m(7, 0x103); a.op({0x03});            // CMP byte [103h], 3
            jne(a, to);
        });
        routine("wait-forms", [&](Asm &a, std::vector<size_t> &to) {
            a.op({0x9b, 0xdb, 0xe3});                             // FINIT
            movw(a, 0x100, 0x5a5a);
            a.op({0x9b}); a.esc(0xdd, 7, 0x100);                  // FSTSW [100h]
            a.op({0x9b});                                         // WAIT
            a.op({0x80}); a.m(7, 0x100); a.op({0x00});            // CMP byte [100h], 0
            jne(a, to);
        });
        routine("fnstsw-ax", [&](Asm &a, std::vector<size_t> &to) {
            a.op({0xdb, 0xe3});                                   // FNINIT
            a.ax(0x5a5a);
            a.op({0xdf, 0xe0});                                   // FNSTSW AX
            a.op({0x84, 0xc0});                                   // TEST AL, AL
            jne(a, to);
        });
        routine("dos4gw", [&](Asm &a, std::vector<size_t> &to) {
            a.op({0xdb, 0xe3});                                   // FNINIT
            a.esc(0xdd, 7, 0x100);                                // FNSTSW [100h]
            a.esc(0xd9, 7, 0x102);                                // FNSTCW [102h]
            a.op({0x80}); a.m(7, 0x100); a.op({0x00});            // CMP byte [100h], 0
            jne(a, to);
            if (a.c32) a.op({0x66});
            a.op({0x81}); a.m(7, 0x102); a.w(0x037f);             // CMP word [102h], 037Fh
            jne(a, to);
            a.op({0xdb, 0xe3});                                   // FNINIT
        });
    }

    for (const Case &c : cases) {
        const Env &e = *c.env;
        Asm a;
        prologue(a, e);
        a.b.insert(a.b.end(), c.body.begin(), c.body.end());
        a.op({0xf4});
        const uint32_t code_base = e.kind == REAL ? (uint32_t(e.cs) << 4) + REAL_IP : CODE;
        std::vector<std::pair<uint32_t, uint8_t>> image;
        for (size_t i = 0; i < a.b.size(); ++i) image.emplace_back(code_base + uint32_t(i), a.b[i]);
        for (unsigned n = 0; n < 8; ++n)
            for (unsigned i = 0; i < 8; ++i) image.emplace_back(GDT + 8 * n + i, uint8_t(gdt[n] >> (8 * i)));
        for (unsigned v = 0; v < 32; ++v) {
            const uint64_t g = gate(0x08, HANDLER, 0x8e);
            for (unsigned i = 0; i < 8; ++i) image.emplace_back(IDT + 8 * v + i, uint8_t(g >> (8 * i)));
            image.emplace_back(v * 4, uint8_t(HANDLER)); image.emplace_back(v * 4 + 1, uint8_t(HANDLER >> 8));
            image.emplace_back(v * 4 + 2, 0); image.emplace_back(v * 4 + 3, 0);
        }
        for (unsigned i = 0; i < 6; ++i) {
            image.emplace_back(0x2100 + i, uint8_t((uint64_t(GDT) << 16 | 0x3f) >> (8 * i)));
            image.emplace_back(0x2108 + i, uint8_t((uint64_t(IDT) << 16 | (32 * 8 - 1)) >> (8 * i)));
        }
        image.emplace_back(HANDLER, 0xf4);
        // The data: a pattern at 100h-1FFh of DS and ES, 300h-36Bh 0CCh.
        const uint32_t ds = data(e), es = e.kind == REAL ? uint32_t(e.es) << 4 : EXTRA;
        for (uint32_t i = 0x100; i < 0x200; ++i) {
            image.emplace_back(ds + i, uint8_t(0x10 + i - 0x100));
            image.emplace_back(es + i, uint8_t(0x90 + i - 0x100));
        }
        for (uint32_t i = 0x300; i < 0x36c; ++i) image.emplace_back(ds + i, 0xcc);
        for (auto [address, value] : image) {
            bus.ram[address] = rtl.poke(address, value);
            oracle.invalidate(address, 1);
        }
        State state;
        for (int k = 0; k < 6; ++k) state.seg[k] = fes_i386::real_mode_segment(0);
        if (e.kind == REAL) {
            state.seg[fes_i386::SEG_CS] = fes_i386::real_mode_segment(e.cs);
            state.seg[fes_i386::SEG_DS] = fes_i386::real_mode_segment(e.ds);
            state.seg[fes_i386::SEG_ES] = fes_i386::real_mode_segment(e.es);
            state.eip = REAL_IP;
        } else {
            state.eip = CODE;
        }
        state.gpr[fes_i386::REG_ESP] = 0x0f00;
        state.gpr[fes_i386::REG_EBP] = c.bp;
        state.cr0 = 0x7ffffff0 | c.cr0;
        oracle.reset();
        oracle.set_state(state);
        rtl.start(state);
        Mismatches out;
        Outcome outcome;
        try {
            outcome = lockstep(oracle, bus, rtl, entries, Fields{}, 200, true, summary, out, code_base + uint32_t(a.b.size()));
        } catch (const std::exception &error) {
            out.add(c.label + ".oracle-error:" + error.what(), 0, 1);
            oracle.reset();
        }
        const State s = rtl.state();
        if (c.vector < 0) {
            if (!outcome.halted) out.add(c.label + ".halt", 1, 0);
            if (outcome.exception >= 0) out.add(c.label + ".exception", 0xff, uint32_t(outcome.exception));
        } else if (outcome.exception != c.vector) {
            out.add(c.label + ".exception", uint32_t(c.vector), outcome.exception < 0 ? 0xffu : uint32_t(outcome.exception));
        }
        for (const Check &check : c.checks)
            for (size_t i = 0; i < check.bytes.size(); ++i)
                if (rtl.ram[check.address + i] != check.bytes[i]) {
                    out.add(c.label + ".byte." + hex(check.address + uint32_t(i)), check.bytes[i], rtl.ram[check.address + i]);
                    break;
                }
        if (c.ax >= 0 && (s.gpr[fes_i386::REG_EAX] & 0xffff) != uint32_t(c.ax))
            out.add(c.label + ".ax", uint32_t(c.ax), s.gpr[fes_i386::REG_EAX] & 0xffff);
        if (c.bl >= 0 && (s.gpr[fes_i386::REG_EBX] & 0xff) != uint32_t(c.bl))
            out.add(c.label + ".bl", uint32_t(c.bl), s.gpr[fes_i386::REG_EBX] & 0xff);
        end_run(bus, rtl, outcome.halted, out);
        summary.cycles += rtl.cycles;
        rtl.cycles = 0;
        for (auto [address, value] : image) {
            bus.ram[address] = rtl.poke(address, 0);
            oracle.invalidate(address, 1);
        }
        for (uint32_t address : rtl.written) {
            if (address < RAM_BYTES) bus.ram[address] = rtl.poke(address, 0);
            oracle.invalidate(address, 1);
        }
        rtl.written.clear();
        ++summary.runs;
        if (out.items.empty()) {
            ++summary.passed;
        } else {
            ++summary.failed;
            std::cout << "FAIL no387:" << c.label;
            for (const auto &item : out.items) std::cout << ' ' << item;
            std::cout << '\n';
        }
    }
    return 0;
}


// ---- The ESC instructions with a 387 (directed) ------------------------------
// The forms this slice builds, run through the CPU with the i386dx+387
// identity on (#1768 slice 2). The lockstep compares every retirement as
// usual, and with the identity on it compares the 387's whole state too, so
// these programs are what exercises the unit inside the CPU; the random and
// corpus programs run no ESC at all.
//
// Each program starts with FNINIT, so the comparison does not depend on the
// 387's state after a CPU reset, which is the open cpu-reset-387-state
// divergence (Bochs leaves CW 0040h with every tag valid; the unit resets as
// FINIT does). Real mode at 0000:1000, data at 7000h, every vector a HLT.
//   const       FNINIT, the seven constants, FXCH, FINCSTP, FDECSTP, FFREE
//   loads       FLD m32, m64 and m80, FILD m16, m32 and m64, from the data
//               pattern, then FXAM and FTST on each
//   stores      the same values stored back as m32, m64, m80 and as 16-,
//               32- and 64-bit integers, which the lockstep compares as
//               writes and the bytes left behind
//   words       FLDCW, FNSTCW, FNSTSW AX, FNSTSW m16, FNCLEX
//   env         FNSTENV and FLDENV in both operand sizes
//   save        FNSAVE and FRSTOR in both operand sizes, with TOP moved
//   stack       eight pushes then a ninth (overflow), and FSTP from empty
//               (underflow), with the exceptions masked
//   wait        WAIT with a 387 fitted, which waits for BUSY# and no more
int run_x87_cases(fes_i386::Oracle &oracle, OracleBus &bus, Rtl &rtl, const std::vector<Entry> &entries,
                  Summary &summary) {
    struct Asm {
        std::vector<uint8_t> b;
        void op(std::initializer_list<uint8_t> bytes) { b.insert(b.end(), bytes); }
        void w(uint16_t v) { b.push_back(uint8_t(v)); b.push_back(uint8_t(v >> 8)); }
        void m(unsigned reg, uint16_t off) { b.push_back(uint8_t(reg << 3 | 6)); w(off); }
        void esc(uint8_t opcode, unsigned reg, uint16_t off) { b.push_back(opcode); m(reg, off); }
        void o32() { b.push_back(0x66); }
    };
    constexpr uint32_t CODE = 0x1000, HANDLER = 0x1800, DS = 0x7000;
    struct Operand { uint16_t at; std::vector<uint8_t> bytes; };
    struct Case {
        std::string label;
        std::function<void(Asm &)> body;
        std::vector<Operand> operands{};
    };
    std::vector<Case> cases = {
        {"const", [](Asm &a) {
            a.op({0xdb, 0xe3});                                    // FNINIT
            for (uint8_t n = 0xe8; n <= 0xee; ++n) a.op({0xd9, n}); // FLD1 .. FLDZ
            a.op({0xd9, 0xc9});                                    // FXCH ST(1)
            a.op({0xd9, 0xf7});                                    // FINCSTP
            a.op({0xd9, 0xf6});                                    // FDECSTP
            a.op({0xdd, 0xc2});                                    // FFREE ST(2)
            a.op({0xd9, 0xd0});                                    // FNOP
        }},
        {"loads", [](Asm &a) {
            a.op({0xdb, 0xe3});
            a.esc(0xd9, 0, 0x100);                                 // FLD m32
            a.op({0xd9, 0xe5}); a.op({0xd9, 0xe4});                // FXAM, FTST
            a.esc(0xdd, 0, 0x108);                                 // FLD m64
            a.op({0xd9, 0xe5}); a.op({0xd9, 0xe4});
            a.esc(0xdb, 5, 0x110);                                 // FLD m80
            a.op({0xd9, 0xe5});
            a.op({0xdb, 0xe3});
            a.esc(0xdf, 0, 0x120);                                 // FILD m16
            a.esc(0xdb, 0, 0x124);                                 // FILD m32
            a.esc(0xdf, 5, 0x128);                                 // FILD m64
            a.op({0xd9, 0xe0}); a.op({0xd9, 0xe1});                // FCHS, FABS
        }},
        {"stores", [](Asm &a) {
            a.op({0xdb, 0xe3});
            a.esc(0xd9, 0, 0x100);                                 // FLD m32
            a.esc(0xd9, 2, 0x300);                                 // FST m32
            a.esc(0xdd, 2, 0x304);                                 // FST m64
            a.esc(0xdf, 2, 0x30c);                                 // FIST m16
            a.esc(0xdb, 2, 0x310);                                 // FIST m32
            a.esc(0xd9, 3, 0x314);                                 // FSTP m32
            a.esc(0xdb, 0, 0x124);                                 // FILD m32
            a.esc(0xdf, 7, 0x320);                                 // FISTP m64
            a.esc(0xd9, 0, 0x104);                                 // FLD m32
            a.esc(0xd9, 3, 0x328);                                 // FSTP m32
            // #1877's reproduction: FSTP m80 stores upwards, so its last
            // chunk is the word at 348h, and the data pointer must still be
            // the operand's 340h.
            a.esc(0xd9, 0, 0x104);                                 // FLD m32
            a.esc(0xdb, 7, 0x340);                                 // FSTP m80
        }},
        // ---- A store with one exception unmasked (#1872) ----
        // The only programs here that unmask anything. Each unmasked store
        // sets ES and the board's BUSY# latch, which holds every later ESC
        // but FNINIT and FNCLEX, and this bench never answers it with IRQ
        // 13; so each is followed by what a handler would do: OUT F0h,
        // which clears the latch, then FNSTSW AX, then FNCLEX, which clears
        // ES. An unmasked precision exception stores and pops; an unmasked
        // overflow or underflow stores nothing, leaves the operand on the
        // stack and reports neither PE nor C1 (387 PRM 3.2.5.1, 3.2.5.2 and
        // 3.2.6). The stores are m16 and m32 only: an m64 or m80 store
        // leaves the data pointer at its last chunk, which is #1877's to
        // fix, and the unit bench runs every width against the host.
        {"store-unmasked-pm", [](Asm &a) {
            const auto clear = [&a] {
                a.op({0xe6, 0xf0}); a.op({0xdf, 0xe0}); a.op({0xdb, 0xe2});  // OUT F0h, AL; FNSTSW AX; FNCLEX
            };
            a.op({0xdb, 0xe3});
            a.esc(0xd9, 5, 0x240);                                 // FLDCW 035Fh: PM clear
            a.esc(0xdd, 0, 0x248);                                 // FLD m64 0.1
            a.esc(0xd9, 2, 0x300);                                 // FST m32: inexact
            clear();
            a.esc(0xd9, 3, 0x304);                                 // FSTP m32: stores and pops
            clear();
            a.esc(0xdd, 0, 0x248);
            a.esc(0xdf, 2, 0x308);                                 // FIST m16: 0.1 to 0
            clear();
            a.esc(0xdb, 3, 0x30c);                                 // FISTP m32
            clear();
            a.esc(0xdb, 5, 0x150);                                 // FLD m80 pi
            a.esc(0xdf, 3, 0x310);                                 // FISTP m16: 3
            clear();
        }, {{0x240, {0x5f, 0x03}}, {0x248, {0x9a, 0x99, 0x99, 0x99, 0x99, 0x99, 0xb9, 0x3f}}}},
        {"store-unmasked-um", [](Asm &a) {
            const auto clear = [&a] { a.op({0xe6, 0xf0}); a.op({0xdf, 0xe0}); a.op({0xdb, 0xe2}); };
            a.op({0xdb, 0xe3});
            a.esc(0xd9, 5, 0x242);                                 // FLDCW 036Fh: UM clear
            a.esc(0xdd, 0, 0x250);                                 // FLD m64 1e-40
            a.esc(0xd9, 2, 0x320);                                 // FST m32: tiny and inexact
            clear();
            a.esc(0xd9, 3, 0x324);                                 // FSTP m32: no store, no pop
            clear();
            a.esc(0xdb, 5, 0x260);                                 // FLD m80 2^-140
            a.esc(0xd9, 3, 0x328);                                 // FSTP m32: tiny and exact
            clear();
            a.esc(0xdb, 5, 0x190);                                 // FLD m80 2^-8300
            a.esc(0xd9, 3, 0x32c);                                 // FSTP m32: past the denormals
            clear();
        }, {{0x242, {0x6f, 0x03}}, {0x250, {0x9c, 0x57, 0x77, 0x27, 0x26, 0x6c, 0xa1, 0x37}},
            {0x260, {0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x80, 0x73, 0x3f}}}},
        {"store-unmasked-om", [](Asm &a) {
            const auto clear = [&a] { a.op({0xe6, 0xf0}); a.op({0xdf, 0xe0}); a.op({0xdb, 0xe2}); };
            a.op({0xdb, 0xe3});
            a.esc(0xd9, 5, 0x244);                                 // FLDCW 0377h: OM clear
            a.esc(0xdd, 0, 0x258);                                 // FLD m64 1e300
            a.esc(0xd9, 2, 0x330);                                 // FST m32: overflows
            clear();
            a.esc(0xd9, 3, 0x334);                                 // FSTP m32: no store, no pop
            clear();
            a.esc(0xdb, 5, 0x180);                                 // FLD m80 2^9000
            a.esc(0xd9, 3, 0x338);                                 // FSTP m32
            clear();
            a.esc(0xdb, 3, 0x33c);                                 // FISTP m32: invalid, masked
        }, {{0x244, {0x77, 0x03}}, {0x258, {0x9c, 0x75, 0x00, 0x88, 0x3c, 0xe4, 0x37, 0x7e}}}},
        // Tininess after rounding, every exception masked: one binade under
        // f32's smallest normal, a value whose significand rounds up to that
        // normal at f32's precision is not tiny and reports PE alone, and
        // one that is exact at that precision is tiny and reports UE as
        // well, though the denormalised rounding of both carries to the same
        // normal. (f64's pair is the unit bench's: its store is m64.)
        {"store-tiny-boundary", [](Asm &a) {
            a.op({0xdb, 0xe3});
            const uint16_t at[] = {0x270, 0x27a};
            for (unsigned n = 0; n < 2; ++n) {
                a.esc(0xdb, 5, at[n]);                             // FLD m80
                a.esc(0xd9, 3, uint16_t(0x350 + 4 * n));           // FSTP m32
                a.op({0xdf, 0xe0});                                // FNSTSW AX
                a.op({0xdb, 0xe2});                                // FNCLEX
            }
        }, {{0x270, {0x00, 0x00, 0x00, 0x00, 0x80, 0xff, 0xff, 0xff, 0x80, 0x3f}},   // 25 ones: not tiny
            {0x27a, {0x00, 0x00, 0x00, 0x00, 0x00, 0xff, 0xff, 0xff, 0x80, 0x3f}}}}, // 24 ones: tiny
        // ---- The data pointer of every multi-chunk form (#1877) ----
        // Each form is the last ESC before an FNSTENV, so the lockstep's x87
        // state comparison checks the data pointer the form left, and the
        // FNSTENV stores it to memory as well. The stores move upwards (the
        // last chunk at 4 or 8 past the operand) and the loads downwards
        // (the last at the operand), and both must leave the operand's
        // offset. Then the same under a 32-bit address size, whose offset is
        // not truncated to 16 bits.
        {"fdp-chunks", [=](Asm &a) {
            a.op({0xdb, 0xe3});
            const auto env = [&a] { a.esc(0xd9, 6, 0x3c0); };     // FNSTENV
            a.esc(0xdd, 0, 0x108);                                 // FLD m64
            env();
            a.esc(0xdd, 2, 0x350);                                 // FST m64
            env();
            a.esc(0xdd, 3, 0x358);                                 // FSTP m64
            env();
            a.esc(0xdb, 5, 0x110);                                 // FLD m80
            env();
            a.esc(0xdb, 7, 0x360);                                 // FSTP m80
            env();
            a.esc(0xdf, 5, 0x128);                                 // FILD m64
            env();
            a.esc(0xdf, 7, 0x370);                                 // FISTP m64
            env();
            a.esc(0xd9, 0, 0x100);                                 // FLD m32
            a.esc(0xdc, 0, 0x108);                                 // FADD m64
            env();
            a.esc(0xd9, 6, 0x380);                                 // FNSTENV: leaves it
            a.esc(0xd9, 4, 0x380);                                 // FLDENV: loads it
            a.esc(0xdd, 6, 0x3e0);                                 // FNSAVE: clears it
            a.esc(0xdd, 4, 0x3e0);                                 // FRSTOR: loads it
            env();
            // 32-bit addressing: 67h, ModRM mod 00 r/m 101, disp32.
            const auto esc32 = [&a](uint8_t opcode, unsigned reg, uint32_t off) {
                a.op({0x67, opcode, uint8_t(reg << 3 | 5)});
                a.w(uint16_t(off)); a.w(uint16_t(off >> 16));
            };
            esc32(0xdb, 5, 0x110);                                 // FLD m80
            esc32(0xdb, 7, 0x450);                                 // FSTP m80
            env();
            esc32(0xdd, 0, 0x108);                                 // FLD m64
            esc32(0xdd, 3, 0x448);                                 // FSTP m64
            env();
            // Unreal mode, so an offset above 64 KiB is legal and a data
            // pointer cut to 16 bits would show: DS takes a 4 GiB data
            // descriptor in protected mode and keeps it back in real mode,
            // with base 0, so every offset below is linear.
            a.op({0xfa});                                          // CLI
            a.op({0x0f, 0x01, 0x16}); a.w(0x1f0);                  // LGDT [1F0h]
            a.op({0x0f, 0x20, 0xc0, 0x0c, 0x01, 0x0f, 0x22, 0xc0});  // MOV EAX, CR0; OR AL, 1; MOV CR0, EAX
            a.op({0xbb, 0x08, 0x00, 0x8e, 0xdb});                  // MOV BX, 8; MOV DS, BX
            a.op({0x24, 0xfe, 0x0f, 0x22, 0xc0});                  // AND AL, FEh; MOV CR0, EAX
            esc32(0xdb, 5, DS + 0x110);                            // FLD m80
            esc32(0xdb, 7, 0x17350);                               // FSTP m80 above 64 KiB
            esc32(0xd9, 6, DS + 0x3c0);                            // FNSTENV
            esc32(0xdd, 0, DS + 0x108);                            // FLD m64
            esc32(0xdd, 3, 0x17360);                               // FSTP m64 above 64 KiB
            esc32(0xd9, 6, DS + 0x3c0);
        }, {{0x1f0, {0x0f, 0x00, 0x00, 0x72, 0x00, 0x00}},         // GDTR: limit 0Fh, base 7200h
            {0x200, {0, 0, 0, 0, 0, 0, 0, 0, 0xff, 0xff, 0x00, 0x00, 0x00, 0x93, 0xcf, 0x00}}}},  // null; 4 GiB data
        // ---- Slice 4's forms, through the CPU ----
        // These are what the unit's own bench cannot reach: the bench supplies
        // the operand format itself, so a memory divide that x87_decode
        // accepts but x87_format does not map would pass there and raise
        // FAULT_UNIMPLEMENTED here. Codex found exactly that on PR #1889, and
        // `div-mem` is the case that would have caught it.
        {"div-reg", [](Asm &a) {
            a.op({0xdb, 0xe3});                                    // FNINIT
            a.esc(0xd9, 0, 0x100);                                 // FLD m32
            a.esc(0xdd, 0, 0x108);                                 // FLD m64
            a.op({0xd8, 0xf1});                                    // FDIV ST,ST(1)
            a.esc(0xd9, 0, 0x104);
            a.op({0xd8, 0xf9});                                    // FDIVR ST,ST(1)
            a.op({0xdc, 0xf1});                                    // FDIVR ST(1),ST
            a.op({0xdc, 0xf9});                                    // FDIV ST(1),ST
            a.op({0xde, 0xf9});                                    // FDIVP ST(1),ST
            a.op({0xdf, 0xe0});                                    // FNSTSW AX
        }},
        {"div-mem", [](Asm &a) {
            a.op({0xdb, 0xe3});
            a.esc(0xd9, 0, 0x100);                                 // FLD m32
            a.esc(0xd8, 6, 0x104);                                 // FDIV m32
            a.esc(0xd8, 7, 0x104);                                 // FDIVR m32
            a.esc(0xdc, 6, 0x108);                                 // FDIV m64
            a.esc(0xdc, 7, 0x108);                                 // FDIVR m64
            a.esc(0xda, 6, 0x124);                                 // FIDIV m32
            a.esc(0xda, 7, 0x124);                                 // FIDIVR m32
            a.esc(0xde, 6, 0x120);                                 // FIDIV m16
            a.esc(0xde, 7, 0x120);                                 // FIDIVR m16
            a.esc(0xd9, 3, 0x360);                                 // FSTP m32, so the
            a.op({0xdf, 0xe0});                                    // result lands in RAM
        }},
        {"div-zero", [](Asm &a) {
            // Divide-by-zero and the two invalid pairs, every exception
            // masked, so the results and flags are compared rather than an
            // IRQ 13 the bench cannot deliver.
            a.op({0xdb, 0xe3});
            a.esc(0xd9, 0, 0x100);                                 // a finite value
            a.op({0xd9, 0xee});                                    // FLDZ
            a.op({0xde, 0xf9});                                    // FDIVP: x / 0
            a.op({0xdf, 0xe0});
            a.op({0xdb, 0xe3});
            a.op({0xd9, 0xee}); a.op({0xd9, 0xee});                // 0 / 0
            a.op({0xde, 0xf9});
            a.op({0xdf, 0xe0});
        }},
        {"sqrt", [](Asm &a) {
            a.op({0xdb, 0xe3});
            a.op({0xd9, 0xe8});                                    // FLD1
            a.op({0xd9, 0xfa});                                    // FSQRT: an exact root
            a.esc(0xd9, 0, 0x100);
            a.op({0xd9, 0xfa});
            a.esc(0xdd, 0, 0x108);
            a.op({0xd9, 0xfa});
            a.op({0xd9, 0xe8}); a.op({0xd9, 0xe0});                // FLD1, FCHS
            a.op({0xd9, 0xfa});                                    // the root of -1: invalid
            a.op({0xdf, 0xe0});
        }},
        // ---- Deepening the arithmetic the gate actually reaches ----
        // The suite above reaches the backend 48 times in all, and two of
        // those are square roots. Non-zero is the pass rule, but 48 is a thin
        // gate for the one thing this configuration changes, so these cases
        // exist to raise the count rather than to check a new behaviour: every
        // add, subtract and multiply form -- into ST(0), into ST(i), and the
        // popping ones -- each memory width, and a square-root chain. They are
        // cheap, and a gate that barely touches what it is gating is the
        // failure mode a count exists to expose.
        {"arith-forms-reg", [](Asm &a) {
            a.op({0xdb, 0xe3});                                    // FNINIT
            a.esc(0xd9, 0, 0x100);                                 // FLD m32
            a.esc(0xdd, 0, 0x108);                                 // FLD m64
            a.esc(0xdb, 5, 0x110);                                 // FLD m80
            // D8: into ST(0), against ST(1) and ST(2).
            for (uint8_t m : {0xc1, 0xc2, 0xc9, 0xca, 0xe1, 0xe2, 0xe9, 0xea})
                a.op({0xd8, m});
            // DC: into ST(i).
            for (uint8_t m : {0xc1, 0xc9, 0xe1, 0xe9}) a.op({0xdc, m});
            // DE: the popping forms, refilling the stack as they pop.
            a.esc(0xd9, 0, 0x104);
            a.op({0xde, 0xc1});                                    // FADDP ST(1),ST
            a.esc(0xd9, 0, 0x104);
            a.op({0xde, 0xc9});                                    // FMULP ST(1),ST
            a.esc(0xd9, 0, 0x104);
            a.op({0xde, 0xe1});                                    // FSUBRP
            a.esc(0xd9, 0, 0x104);
            a.op({0xde, 0xe9});                                    // FSUBP
        }},
        {"arith-forms-mem", [](Asm &a) {
            a.op({0xdb, 0xe3});
            a.esc(0xd9, 0, 0x100);                                 // FLD m32
            for (unsigned reg : {0u, 1u, 4u, 5u}) {
                a.esc(0xd8, reg, 0x104);                           // FADD/FMUL/FSUB/FSUBR m32
                a.esc(0xdc, reg, 0x108);                           // ... m64
                a.esc(0xde, reg, 0x120);                           // FIADD/.. m16
                a.esc(0xda, reg, 0x124);                           // ... m32
            }
        }},
        {"sqrt-chain", [](Asm &a) {
            a.op({0xdb, 0xe3});
            a.esc(0xdb, 5, 0x110);                                 // FLD m80
            for (int n = 0; n < 6; ++n) a.op({0xd9, 0xfa});         // FSQRT, repeatedly
            a.esc(0xdd, 0, 0x108);                                 // FLD m64
            for (int n = 0; n < 4; ++n) a.op({0xd9, 0xfa});
            a.op({0xd8, 0xf1});                                    // FDIV ST,ST(1)
            a.op({0xd9, 0xfa});                                    // FSQRT of the quotient
        }},
        {"prem", [](Asm &a) {
            // A reduction that needs several partial steps, looped the way
            // software does: FPREM, then FNSTSW AX, then test C2 and branch
            // back. That compares every partial step's whole state, and the
            // step size -- n = (expDiff & 31) | 32 -- against Bochs, which
            // computes the same quantity in cpu/fpu/fprem.cc.
            a.op({0xdb, 0xe3});
            a.esc(0xdb, 5, 0x1a0);                                 // FLD m80: a big dividend
            a.op({0xd9, 0xe8});                                    // FLD1 as the divisor
            a.op({0xd9, 0xc9});                                    // FXCH, so ST(1) is the divisor
            const size_t loop = a.b.size();
            a.op({0xd9, 0xf8});                                    // FPREM
            a.op({0xdf, 0xe0});                                    // FNSTSW AX
            a.op({0xa9}); a.w(0x0400);                             // TEST AX, C2
            a.op({0x75});                                          // JNZ back to the loop
            a.b.push_back(uint8_t(int8_t(int(loop) - int(a.b.size()) - 1)));
            a.esc(0xd9, 3, 0x368);                                 // FSTP m32
        }},
        {"prem1", [](Asm &a) {
            a.op({0xdb, 0xe3});
            a.esc(0xdb, 5, 0x1a0);
            a.op({0xd9, 0xe8});
            a.op({0xd9, 0xc9});
            const size_t loop = a.b.size();
            a.op({0xd9, 0xf5});                                    // FPREM1
            a.op({0xdf, 0xe0});
            a.op({0xa9}); a.w(0x0400);
            a.op({0x75});
            a.b.push_back(uint8_t(int8_t(int(loop) - int(a.b.size()) - 1)));
            a.esc(0xd9, 3, 0x36c);
        }},
        {"div-prec", [](Asm &a) {
            // The same divide under each precision-control setting, which is
            // what the early termination changes: the iteration count is
            // chosen by PC, so this says the three paths agree with Bochs.
            a.op({0xdb, 0xe3});
            a.esc(0xd9, 5, 0x140);                                 // FLDCW: PC 24
            a.esc(0xd9, 0, 0x100);
            a.esc(0xd8, 6, 0x104);                                 // FDIV m32
            a.esc(0xd9, 5, 0x142);                                 // FLDCW: PC 53
            a.esc(0xd8, 6, 0x104);
            a.esc(0xd9, 5, 0x130);                                 // FLDCW: PC 64
            a.esc(0xd8, 6, 0x104);
            a.op({0xd9, 0xfa});                                    // FSQRT at PC 64
            a.op({0xdf, 0xe0});
        }},
        {"words", [](Asm &a) {
            a.op({0xdb, 0xe3});
            a.esc(0xd9, 5, 0x130);                                 // FLDCW
            a.esc(0xd9, 7, 0x330);                                 // FNSTCW
            a.op({0xdf, 0xe0});                                    // FNSTSW AX
            a.esc(0xdd, 7, 0x332);                                 // FNSTSW m16
            a.op({0xdb, 0xe2});                                    // FNCLEX
            a.op({0xdb, 0xe1}); a.op({0xdb, 0xe4});                // FDISI, FSETPM
        }},
        {"env", [](Asm &a) {
            a.op({0xdb, 0xe3});
            a.esc(0xd9, 0, 0x100);
            a.esc(0xd9, 6, 0x340);                                 // FNSTENV (16-bit)
            a.esc(0xd9, 4, 0x340);                                 // FLDENV
            a.o32(); a.esc(0xd9, 6, 0x360);                        // FNSTENV (32-bit)
            a.o32(); a.esc(0xd9, 4, 0x360);                        // FLDENV
        }},
        {"save", [](Asm &a) {
            a.op({0xdb, 0xe3});
            a.esc(0xd9, 0, 0x100);
            a.esc(0xdd, 0, 0x108);
            a.esc(0xdd, 6, 0x380);                                 // FNSAVE (16-bit)
            a.esc(0xdd, 4, 0x380);                                 // FRSTOR
            a.o32(); a.esc(0xdd, 6, 0x400);                        // FNSAVE (32-bit)
            a.o32(); a.esc(0xdd, 4, 0x400);                        // FRSTOR
        }},
        {"stack", [](Asm &a) {
            a.op({0xdb, 0xe3});
            for (int n = 0; n < 9; ++n) a.esc(0xd9, 0, 0x100);     // eight fit, the ninth overflows
            a.op({0xdb, 0xe3});
            a.esc(0xd9, 3, 0x330);                                 // FSTP m32 from empty
            a.op({0xd9, 0xe0});                                    // FCHS from empty
        }},
        // A wrong-path ESC form the unit does not build (D9 /1 with a
        // memory operand, reserved) behind a branch the front end first
        // runs past: its uop issues and is flushed, and nothing it did may
        // outlive the flush. Quake's FNINIT under the DE25 i486DX stalled
        // for ever on exactly this (#2135 slice 1): the unit marked the
        // flushed form's first uop as issued, which holds every later ESC.
        {"wrong-path-unbuilt", [](Asm &a) {
            a.op({0xdb, 0xe3});                                    // FNINIT
            a.op({0x39, 0xc0});                                    // CMP AX, AX: ZF set
            a.op({0x74, 0x03});                                    // JZ over the next three bytes
            a.op({0xd9, 0x4f, 0x00});                              // D9 /1 m: reserved, on the wrong path only
            a.op({0xdb, 0xe3});                                    // FNINIT
            a.esc(0xd9, 0, 0x100);                                 // FLD m32
            a.op({0x39, 0xc0});
            a.op({0x74, 0x03});
            a.op({0xd9, 0x4f, 0x00});
            a.esc(0xd9, 0, 0x104);                                 // FLD m32: a waiting form after it
            a.op({0xd8, 0xc1});                                    // FADD ST, ST(1)
        }},
        {"wait", [](Asm &a) {
            a.op({0xdb, 0xe3});
            a.op({0x9b});                                          // WAIT
            a.esc(0xd9, 0, 0x100);
            a.op({0x9b});
            a.op({0xdf, 0xe0});
        }},
        // ---- Slice 3's arithmetic (#1768). ----
        // The forms through the CPU rather than the unit's own interface:
        // the decode's new uops, the x87 pointers and the opcode a memory
        // form leaves, and the issue interlock. Every control word these
        // load keeps all six exceptions masked, as the operand table's
        // comment requires.
        {"arith-reg", [](Asm &a) {
            a.op({0xdb, 0xe3});
            a.esc(0xd9, 0, 0x100);                                 // FLD m32 1.5
            a.esc(0xdd, 0, 0x108);                                 // FLD m64 -2.25
            a.op({0xd8, 0xc1});                                    // FADD ST,ST(1)
            a.op({0x90});                                          // a non-ESC retiring while the unit works
            a.op({0xd8, 0xc9});                                    // FMUL ST,ST(1)
            a.op({0x90});                                          // a non-ESC retiring while the unit works
            a.op({0xd8, 0xe1});                                    // FSUB ST,ST(1)
            a.op({0x90});                                          // a non-ESC retiring while the unit works
            a.op({0xd8, 0xe9});                                    // FSUBR ST,ST(1)
            a.op({0x90});                                          // a non-ESC retiring while the unit works
            a.op({0xdc, 0xc1});                                    // FADD ST(1),ST
            a.op({0x90});
            a.op({0xdc, 0xe1});                                    // FSUBR ST(1),ST
            a.op({0x90});
            a.op({0xdc, 0xe9});                                    // FSUB ST(1),ST
            a.op({0x90});
            a.op({0xdc, 0xc9});                                    // FMUL ST(1),ST
            a.op({0x90});
            a.op({0xde, 0xc1});                                    // FADDP ST(1),ST
            a.op({0x90});
            a.op({0xdf, 0xe0});                                    // FNSTSW AX
            a.esc(0xd9, 3, 0x300);                                 // FSTP m32: the result, through memory
            a.esc(0xd9, 0, 0x100);
            a.esc(0xd9, 0, 0x104);                                 // FLD m32 -1.0
            a.op({0xde, 0xe9});                                    // FSUBP ST(1),ST
            a.op({0x90});
            a.esc(0xd9, 3, 0x30c);
            a.esc(0xd9, 0, 0x100); a.esc(0xd9, 0, 0x104);
            a.op({0xde, 0xe1});                                    // FSUBRP ST(1),ST
            a.op({0x90});
            a.esc(0xd9, 3, 0x318);
            a.esc(0xd9, 0, 0x100); a.esc(0xd9, 0, 0x104);
            a.op({0xde, 0xc9});                                    // FMULP ST(1),ST
            a.op({0x90});
            a.esc(0xd9, 3, 0x324);
            a.op({0xdf, 0xe0});
        }},
        {"arith-mem", [](Asm &a) {
            a.op({0xdb, 0xe3});
            a.esc(0xd9, 0, 0x100);                                 // FLD m32 1.5
            a.esc(0xd8, 0, 0x104);                                 // FADD m32
            a.esc(0xdc, 1, 0x108);                                 // FMUL m64, through UC_FRD8
            a.esc(0xd8, 4, 0x100);                                 // FSUB m32
            a.esc(0xdc, 5, 0x108);                                 // FSUBR m64
            a.esc(0xda, 0, 0x124);                                 // FIADD m32
            a.esc(0xde, 1, 0x120);                                 // FIMUL m16
            a.esc(0xda, 4, 0x124);                                 // FISUB m32
            a.esc(0xde, 5, 0x120);                                 // FISUBR m16
            a.op({0xdf, 0xe0});                                    // FNSTSW AX
            a.esc(0xd9, 3, 0x300);                                 // FSTP m32: the result, through memory
            a.esc(0xd9, 6, 0x340);                                 // FNSTENV: the pointers and opcode
        }},
        {"compare", [](Asm &a) {
            // The result stores below are m32. The registers are compared
            // in full by the x87 state comparison anyway; the store is here
            // so a result also goes through a memory write, which the
            // lockstep compares at every retirement whether or not the unit
            // is still busy.
            // FNSTSW AX after each compare puts the status word in a GPR,
            // which the lockstep compares at every retirement whether or not
            // the unit is still busy, so the condition codes are checked
            // even where the x87 state comparison is skipped. Each popping
            // form gets its operands pushed again first, so the ordinary
            // path runs; the one case with an empty ST(1) is last and
            // deliberate.
            a.op({0xdb, 0xe3});
            a.esc(0xd9, 0, 0x100);
            a.esc(0xdd, 0, 0x108);
            a.op({0xd8, 0xd1}); a.op({0xdf, 0xe0});                // FCOM ST(1), FNSTSW AX
            a.op({0xdd, 0xe1}); a.op({0xdf, 0xe0});                // FUCOM ST(1), FNSTSW AX
            a.esc(0xd8, 2, 0x100); a.op({0xdf, 0xe0});             // FCOM m32
            a.esc(0xdc, 2, 0x108); a.op({0xdf, 0xe0});             // FCOM m64
            a.esc(0xda, 2, 0x124); a.op({0xdf, 0xe0});             // FICOM m32
            a.esc(0xde, 3, 0x120); a.op({0xdf, 0xe0});             // FICOMP m16, which pops
            a.esc(0xdd, 0, 0x108);                                 // push ST(1) again
            a.op({0xd8, 0xd9}); a.op({0xdf, 0xe0});                // FCOMP ST(1), which pops
            a.esc(0xdd, 0, 0x108);
            a.op({0xde, 0xd9}); a.op({0xdf, 0xe0});                // FCOMPP, which pops twice
            a.esc(0xd9, 0, 0x100); a.esc(0xdd, 0, 0x108);
            a.op({0xda, 0xe9}); a.op({0xdf, 0xe0});                // FUCOMPP, which pops twice
            a.esc(0xd9, 0, 0x100);
            a.op({0xd8, 0xd1}); a.op({0xdf, 0xe0});                // FCOM with ST(1) empty
        }},
        {"round", [](Asm &a) {
            a.op({0xdb, 0xe3});
            a.esc(0xdb, 5, 0x110);                                 // FLD m80 3.0
            a.op({0xd9, 0xfc});                                    // FRNDINT
            a.op({0x90});
            a.esc(0xd9, 0, 0x100);                                 // FLD m32 1.5
            a.op({0xd9, 0xfc});                                    // FRNDINT
            a.op({0x90});
            a.esc(0xdb, 5, 0x150);                                 // FLD m80, an inexact value
            a.op({0xd9, 0xfc});                                    // FRNDINT
            a.op({0x90});
            a.op({0xd9, 0xf4});                                    // FXTRACT, which pushes
            a.op({0x90});
            a.op({0xd9, 0xfd});                                    // FSCALE
            a.op({0x90});
            a.esc(0xdf, 0, 0x120);                                 // FILD m16
            a.op({0xd9, 0xfd});                                    // FSCALE
            a.op({0x90});
            a.op({0xd9, 0xe5});                                    // FXAM
            a.op({0xdf, 0xe0});                                    // FNSTSW AX
            a.esc(0xd9, 3, 0x300);                                 // FSTP m32, through memory
            a.esc(0xd9, 3, 0x30c);
        }},
        {"precision", [](Asm &a) {
            a.op({0xdb, 0xe3});
            a.esc(0xd9, 5, 0x140);                                 // FLDCW: PC 24
            a.esc(0xdb, 5, 0x150);
            a.op({0xd8, 0xc8});                                    // FMUL ST,ST(0)
            a.op({0x90});                                          // a non-ESC retiring while the unit works
            a.esc(0xd8, 0, 0x100);                                 // FADD m32
            a.esc(0xd9, 5, 0x142);                                 // FLDCW: PC 53
            a.op({0xd8, 0xc8});
            a.op({0x90});                                          // a non-ESC retiring while the unit works
            a.esc(0xd9, 5, 0x144);                                 // FLDCW: PC 64, round down
            a.op({0xd8, 0xc8});
            a.op({0x90});                                          // a non-ESC retiring while the unit works
            a.esc(0xd9, 5, 0x146);                                 // FLDCW: PC 64, round up
            a.op({0xd8, 0xc8});
            a.op({0x90});                                          // a non-ESC retiring while the unit works
            a.esc(0xd9, 5, 0x148);                                 // FLDCW: PC 64, toward zero
            a.op({0xd8, 0xc8});
            a.op({0x90});                                          // a non-ESC retiring while the unit works
            a.op({0xdf, 0xe0});
            a.esc(0xd9, 3, 0x300);                                 // FSTP m32, through memory
        }},
        {"arith-flags", [](Asm &a) {
            a.op({0xdb, 0xe3});
            a.esc(0xdb, 5, 0x160);                                 // FLD m80: the largest denormal
            a.esc(0xd8, 0, 0x100);                                 // FADD m32 -> the denormal exception
            a.op({0xdf, 0xe0});
            a.op({0xdb, 0xe2});                                    // FNCLEX
            a.esc(0xdb, 5, 0x170);                                 // FLD m80: 1 + 2^-70
            a.esc(0xd9, 0, 0x100);
            a.op({0xd8, 0xc1});                                    // FADD -> precision
            a.op({0x90});                                          // a non-ESC retiring while the unit works
            a.op({0xdf, 0xe0});
            a.op({0xdb, 0xe2});
            a.esc(0xdb, 5, 0x180);                                 // FLD m80: 2^9000
            a.op({0xd8, 0xc8});                                    // FMUL -> masked overflow
            a.op({0x90});                                          // a non-ESC retiring while the unit works
            a.op({0xdf, 0xe0});
            a.op({0xdb, 0xe2});
            a.esc(0xdb, 5, 0x190);                                 // FLD m80: 2^-8300
            a.op({0xd8, 0xc8});                                    // FMUL -> masked underflow
            a.op({0x90});                                          // a non-ESC retiring while the unit works
            a.op({0xdf, 0xe0});
            a.esc(0xd9, 3, 0x300);                                 // FSTP m32, through memory
        }},
    };

    // The wrong-path unbuilt form with an older operation still in the unit:
    // a slow form (FSQRT, FDIV) has committed and runs on to its apply while
    // the wrong path's D9 /1 issues, at every distance from 0 to 80 NOPs,
    // which spans the slow lane's latency. Five programs, each starting at
    // CODE, so none runs into the handler at HANDLER (1800h).
    for (const auto &[lo, hi] : std::array<std::pair<unsigned, unsigned>, 5>{{{0, 30}, {31, 47}, {48, 60}, {61, 71}, {72, 80}}}) {
        cases.push_back({"wrong-path-unbuilt-busy-" + std::to_string(lo) + "-" + std::to_string(hi), [lo, hi](Asm &a) {
            for (unsigned nops = lo; nops <= hi; ++nops) {
                a.op({0xdb, 0xe3});                                // FNINIT
                a.esc(0xd9, 0, 0x100);                             // FLD m32
                a.op({0xd9, 0xfa});                                // FSQRT: slow, runs past its commit
                for (unsigned n = 0; n < nops; ++n) a.op({0x90});
                a.op({0x39, 0xc0});                                // CMP AX, AX
                a.op({0x74, 0x03});                                // JZ over the next three bytes
                a.op({0xd9, 0x4f, 0x00});                          // D9 /1 m, on the wrong path only
                a.esc(0xd9, 0, 0x104);                             // FLD m32
                a.op({0xd8, 0xf1});                                // FDIV ST, ST(1): slow
                for (unsigned n = 0; n < nops; ++n) a.op({0x90});
                a.op({0x39, 0xc0});
                a.op({0x74, 0x03});
                a.op({0xd9, 0x4f, 0x00});
                a.op({0xdb, 0xe3});                                // FNINIT
            }
        }});
    }

    // Seeded guest programs exercise mixed x87 streams in the CPU, rather
    // than only feeding the unit through its direct interface. Keep the
    // operands finite and the exponents modest so these cases test the
    // decode/uop/interlock path without depending on unmasked IRQ 13 wiring.
    std::mt19937_64 random(0x1879'2026'1115ull);
    auto random_ext80 = [&]() {
        std::vector<uint8_t> bytes(10);
        const uint64_t significand = random() | 0x8000000000000000ull;
        const uint16_t exponent = uint16_t(0x3fff + int(random() % 25) - 12);
        const uint16_t sign_exponent = uint16_t(exponent | ((random() & 1) << 15));
        std::memcpy(bytes.data(), &significand, sizeof significand);
        std::memcpy(bytes.data() + 8, &sign_exponent, sizeof sign_exponent);
        return bytes;
    };
    auto ext80 = [](uint16_t sign_exponent, uint64_t significand) {
        std::vector<uint8_t> bytes(10);
        std::memcpy(bytes.data(), &significand, sizeof significand);
        std::memcpy(bytes.data() + 8, &sign_exponent, sizeof sign_exponent);
        return bytes;
    };
    const std::vector<uint8_t> one = ext80(0x3fff, 0x8000000000000000ull);
    const std::vector<uint8_t> negative_one = ext80(0xbfff, 0x8000000000000000ull);
    const std::array<std::pair<std::vector<uint8_t>, std::vector<uint8_t>>, 8> operand_classes = {{
        {ext80(0x0000, 0), ext80(0x8000, 0)},                                      // signed zero
        {ext80(0x0000, 1), ext80(0x0000, 0x7fffffffffffffffull)},                 // denormals
        {ext80(0x0000, 0x8000000000000000ull), ext80(0x8000, 0x8000000000000000ull)}, // pseudo-denormals
        {ext80(0x3fff, 0x4000000000000000ull), one},                              // unnormal, normal
        {ext80(0x7fff, 0x8000000000000000ull), ext80(0xffff, 0x8000000000000000ull)}, // infinities
        {ext80(0x7fff, 0xc000000000000000ull), one},                              // quiet NaN
        {ext80(0x7fff, 0xa000000000000000ull), negative_one},                     // signaling NaN
        {one, negative_one},                                                      // finite random normals below
    }};
    constexpr std::array<const char *, 8> operand_names = {
        "zero", "denormal", "pseudo-denormal", "unnormal", "infinity", "qnan", "snan", "normal"};
    constexpr std::array<unsigned, 3> precision_fields = {0, 2, 3}; // 24, 53 and 64 bits
    constexpr std::array<unsigned, 3> precision_bits = {24, 53, 64};
    constexpr unsigned RANDOM_X87_CASES = 8 * 3 * 4;
    constexpr unsigned RANDOM_X87_OPS = 24;
    for (unsigned test = 0; test < RANDOM_X87_CASES; ++test) {
        const unsigned operand_class = test / 12;
        const unsigned control = test % 12;
        const unsigned precision_index = control / 4;
        const unsigned precision = precision_fields[precision_index];
        const unsigned rounding = control % 4;
        const uint16_t cw = uint16_t((0x037f & ~0x0300) | (precision << 8) | (rounding << 10));
        const auto [lhs, rhs] = operand_class == 7
                                    ? std::pair<std::vector<uint8_t>, std::vector<uint8_t>>{random_ext80(), random_ext80()}
                                    : operand_classes[operand_class];
        std::vector<std::array<uint8_t, 2>> ops;
        ops.reserve(RANDOM_X87_OPS);
        constexpr std::array<std::array<uint8_t, 2>, 6> choices = {{{0xd8, 0xc1}, // FADD ST,ST(1)
                                                                    {0xd8, 0xc9}, // FMUL ST,ST(1)
                                                                    {0xd8, 0xe1}, // FSUB ST,ST(1)
                                                                    {0xd8, 0xe9}, // FSUBR ST,ST(1)
                                                                    {0xd8, 0xd1}, // FCOM ST(1)
                                                                    {0xd9, 0xfc}}}; // FRNDINT
        for (unsigned n = 0; n < RANDOM_X87_OPS; ++n)
            ops.push_back(choices[random() % choices.size()]);
        cases.push_back({"random-" + std::string(operand_names[operand_class]) + "-pc" +
                             std::to_string(precision_bits[precision_index]) + "-rc" + std::to_string(rounding), [ops](Asm &a) {
            a.op({0xdb, 0xe3});
            a.esc(0xd9, 5, 0x230); // FLDCW: the masked exceptions and this case's PC/RC
            a.esc(0xdb, 5, 0x220); // load rhs first, then lhs as ST(0)
            a.esc(0xdb, 5, 0x210);
            for (const auto &op : ops) {
                a.op({op[0], op[1]});
                if (op[0] == 0xd8 && op[1] == 0xd1) a.op({0xdf, 0xe0}); // expose compare flags
                a.op({0x90}); // let the unit finish before the next ESC
            }
        }, {{0x210, lhs}, {0x220, rhs}, {0x230, {uint8_t(cw), uint8_t(cw >> 8)}}}});
    }

    const bool was_fitted = x87_fitted;
    x87_fitted = true;
    oracle.set_at_coprocessor(true);
    for (const Case &c : cases) {
        Asm a;
        // The prologue writes all eight registers and then empties them, so
        // both sides start each program with the same register contents as
        // well as the same words. Without it they differ from reset and stay
        // differing, because nothing in this slice reads or writes a
        // register the tag word calls empty: that is the open
        // cpu-reset-387-state divergence, which this sidesteps rather than
        // depends on.
        a.op({0xdb, 0xe3});                                // FNINIT
        for (int n = 0; n < 8; ++n) a.esc(0xd9, 0, 0x100); // eight FLD m32
        a.op({0xdb, 0xe3});                                // FNINIT
        x87_compare_from = CODE + uint32_t(a.b.size());    // the body, not the prologue
        c.body(a);
        a.op({0xf4});
        // A program that reached the handler's page would halt there, short of its end.
        if (CODE + a.b.size() > HANDLER) {
            std::fprintf(stderr, "x87 case %s: %zu bytes run into the handler at %X\n", std::string(c.label).c_str(),
                         a.b.size(), unsigned(HANDLER));
            std::exit(2);
        }
        std::vector<std::pair<uint32_t, uint8_t>> image;
        for (size_t i = 0; i < a.b.size(); ++i) image.emplace_back(CODE + uint32_t(i), a.b[i]);
        for (unsigned v = 0; v < 32; ++v) {
            image.emplace_back(v * 4, uint8_t(HANDLER)); image.emplace_back(v * 4 + 1, uint8_t(HANDLER >> 8));
            image.emplace_back(v * 4 + 2, 0); image.emplace_back(v * 4 + 3, 0);
        }
        image.emplace_back(HANDLER, 0xf4);
        // The operands, each at the offset its form reads, so a drifting
        // table cannot hand FLDCW a control word with an exception unmasked
        // (which would set ES, latch BUSY# and hold the run for ever: this
        // bench drives no IRQ 13).
        const Operand operands[] = {
            {0x100, {0x00, 0x00, 0xc0, 0x3f}},                                    // f32 1.5
            {0x104, {0x00, 0x00, 0x80, 0xbf}},                                    // f32 -1.0
            {0x108, {0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x02, 0xc0}},            // f64 -2.25
            {0x110, {0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0xc0, 0x00, 0x40}},  // f80 3.0
            {0x120, {0x34, 0x12}},                                                // i16 1234h
            {0x124, {0x78, 0x56, 0x34, 0x12}},                                    // i32 12345678h
            {0x128, {0x21, 0x43, 0x65, 0x87, 0x09, 0x00, 0x00, 0x00}},            // i64
            {0x130, {0x7f, 0x03}},                                                // the control word, all masked
            // Slice 3's operands. The control words differ only in the
            // precision and rounding fields; all six exceptions stay masked.
            {0x140, {0x7f, 0x00}},    // PC 24, to nearest
            {0x142, {0x7f, 0x02}},    // PC 53, to nearest
            {0x144, {0x7f, 0x07}},    // PC 64, down
            {0x146, {0x7f, 0x0b}},    // PC 64, up
            {0x148, {0x7f, 0x0f}},    // PC 64, toward zero
            // pi, whose significand fills all 64 bits, so every arithmetic
            // form on it is inexact at every precision.
            {0x150, {0x35, 0xc2, 0x68, 0x21, 0xa2, 0xda, 0x0f, 0xc9, 0x00, 0x40}},
            {0x160, {0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x7f, 0x00, 0x00}},  // the largest denormal
            {0x170, {0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x80, 0xb9, 0x3f}},  // 2^-70
            {0x180, {0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x80, 0x27, 0x63}},  // 2^9000
            {0x190, {0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x80, 0xd4, 0x1f}},  // 2^-8300
            // Slice 4's: a dividend whose exponent is 200 above the divisor's,
            // so FPREM against 1.0 needs several partial steps and the chain
            // exercises the step size against Bochs rather than one reduction.
            {0x1a0, {0x00, 0x00, 0x00, 0x00, 0xf0, 0xbd, 0x57, 0x93, 0xc7, 0x40}},
        };
        for (const Operand &o : operands)
            for (unsigned i = 0; i < o.bytes.size(); ++i)
                image.emplace_back(DS + o.at + i, o.bytes[i]);
        for (const Operand &o : c.operands)
            for (unsigned i = 0; i < o.bytes.size(); ++i)
                image.emplace_back(DS + o.at + i, o.bytes[i]);
        for (uint32_t i = 0x300; i < 0x460; ++i) image.emplace_back(DS + i, 0xcc);
        for (auto [address, value] : image) {
            bus.ram[address] = rtl.poke(address, value);
            oracle.invalidate(address, 1);
        }
        State state;
        for (int k = 0; k < 6; ++k) state.seg[k] = fes_i386::real_mode_segment(0);
        state.seg[fes_i386::SEG_DS] = fes_i386::real_mode_segment(uint16_t(DS >> 4));
        state.eip = CODE;
        state.gpr[fes_i386::REG_ESP] = 0x0f00;
        // ET, as a 386 leaves it with a 387 that drives ERROR# low after
        // RESET (fes_i386_cpu's x87_present and pc386_system's reset CR0).
        state.cr0 = 0x7ffffff0 | 0x10;
        oracle.reset();
        oracle.set_state(state);
        rtl.start(state);
        Mismatches out;
        Outcome outcome;
        try {
            // The wrong-path sweeps retire thousands of instructions.
            outcome = lockstep(oracle, bus, rtl, entries, Fields{}, std::string(c.label).rfind("wrong-path", 0) == 0 ? 20000 : 400, true, summary, out,
                               CODE + uint32_t(a.b.size()));
        } catch (const std::exception &error) {
            out.add(std::string(c.label) + ".oracle-error:" + error.what(), 0, 1);
            oracle.reset();
        }
        if (!outcome.halted) out.add(std::string(c.label) + ".halt", 1, 0);
        if (outcome.exception >= 0) out.add(std::string(c.label) + ".exception", 0xff, uint32_t(outcome.exception));
        // The program has halted, so waiting for the unit cannot run another
        // instruction: its last operation's state is compared here.
        const uint32_t ip_before_settle = rtl.x87_state().pointers.ip;
        const bool busy_before_settle = rtl.top.trace_x87_busy;
        rtl.settle_x87();
        const fes_i386::X87State want = oracle.x87_state(), got = rtl.x87_state();
        for (const std::string &field : fes_i386::x87_differences(want, got))
            out.add(std::string(c.label) + ".x87." + field, 0, 1);
        // Both states in full on a failure: the fields differ in kind, so
        // the mismatch list can only name them.
        if (!out.items.empty()) {
            auto show = [](const char *side, const fes_i386::X87State &s) {
                std::cerr << "  " << side << " cw " << hex(s.control) << " sw " << hex(s.status)
                          << " tw " << hex(s.tag) << " op " << hex(s.opcode)
                          << " ip " << hex(s.pointers.ip) << " cs " << hex(s.pointers.cs)
                          << " dp " << hex(s.pointers.dp) << " ds " << hex(s.pointers.ds);
                for (int n = 0; n < 8; ++n)
                    std::cerr << " r" << n << ' ' << hex(s.r[n].sign_exponent) << ':' << hex(s.r[n].significand);
                std::cerr << '\n';
            };
            // stderr: the runner reads stdout as its own protocol.
            std::cerr << "x87:" << c.label << " states (ip before settling " << hex(ip_before_settle)
                      << ", busy " << busy_before_settle << ", eip " << hex(rtl.state().eip)
                      << ", limit " << outcome.limit << ", halted " << outcome.halted
                      // `unbuilt` is the field worth having: a form missing
                      // from x87_built_form above stops the run with every
                      // other outcome flag clear and no mismatch of its own,
                      // which reads as a program that simply did not halt.
                      << ", unbuilt " << outcome.unbuilt << ")\n";
            show("oracle", want);
            show("rtl   ", got);
        }
        end_run(bus, rtl, outcome.halted, out);
        summary.cycles += rtl.cycles;
        rtl.cycles = 0;
        for (auto [address, value] : image) {
            bus.ram[address] = rtl.poke(address, 0);
            oracle.invalidate(address, 1);
        }
        for (uint32_t address : rtl.written) {
            if (address < RAM_BYTES) bus.ram[address] = rtl.poke(address, 0);
            oracle.invalidate(address, 1);
        }
        rtl.written.clear();
        ++summary.runs;
        if (out.items.empty()) {
            ++summary.passed;
        } else {
            ++summary.failed;
            std::cout << "FAIL x87:" << c.label;
            for (const auto &item : out.items) std::cout << ' ' << item;
            std::cout << '\n';
        }
    }
    x87_fitted = was_fitted;
    x87_compare_from = 0;
    oracle.set_at_coprocessor(was_fitted);
    return 0;
}

// ---- Packed decimal: FBLD and FBSTP (#1958), a suite of its own. ----
// The x87 suite above keeps the programs it had, so its trace hash does not
// move; everything for DF /4 and DF /6 is here (FES_I386_MODE=x87bcd).
//
// The programs run through the CPU against the oracle's 387 with the 387's
// state compared at every retirement. This is the only place the third
// decode table is checked: the access shape in fes_i386_decode fails unsafe
// -- a form missing from it runs and reads or writes the wrong bytes -- so
// every operand here has ten distinct bytes and every store's neighbours are
// compared. The forms are reached through 16-bit and 32-bit addressing.
// Every exception is masked: this bench drives no IRQ 13, as the x87 suite
// does not, so the unmasked cases are the unit bench's.

int run_x87_bcd_cases(fes_i386::Oracle &oracle, OracleBus &bus, Rtl &rtl, const std::vector<Entry> &entries,
                      Summary &summary) {
    struct Asm {
        std::vector<uint8_t> b;
        void op(std::initializer_list<uint8_t> bytes) { b.insert(b.end(), bytes); }
        void w(uint16_t v) { b.push_back(uint8_t(v)); b.push_back(uint8_t(v >> 8)); }
        void d(uint32_t v) { w(uint16_t(v)); w(uint16_t(v >> 16)); }
        // [disp16]
        void esc(uint8_t opcode, unsigned reg, uint16_t off) { b.push_back(opcode); b.push_back(uint8_t(reg << 3 | 6)); w(off); }
        // [BX+SI+disp8]
        void esc_bxsi(uint8_t opcode, unsigned reg, uint8_t d8) { op({opcode, uint8_t(reg << 3 | 0x40), d8}); }
        // 67h: [disp32], and [EBX+disp8]
        void esc32(uint8_t opcode, unsigned reg, uint32_t off) { op({0x67, opcode, uint8_t(reg << 3 | 5)}); d(off); }
        void esc32_ebx(uint8_t opcode, unsigned reg, uint8_t d8) { op({0x67, opcode, uint8_t(reg << 3 | 0x43), d8}); }
        void fbld(uint16_t off) { esc(0xdf, 4, off); }
        void fbstp(uint16_t off) { esc(0xdf, 6, off); }
        void fld80(uint16_t off) { esc(0xdb, 5, off); }
        void fnstsw() { op({0xdf, 0xe0}); }
        // FNSTSW AX, which puts the flags, C1 and TOP where every retirement
        // compares them, then NOPs: the 387's whole state is compared only
        // at a retirement the unit is idle at, and the NOPs are those.
        void look() { fnstsw(); op({0x90, 0x90, 0x90}); }
    };
    constexpr uint32_t CODE = 0x1000, HANDLER = 0x1800, DS = 0x7000;
    struct Operand { uint16_t at; std::vector<uint8_t> bytes; };
    struct Case {
        std::string label;
        std::function<void(Asm &)> body;
        std::vector<Operand> operands{};
    };
    auto bcd = [](const char *digits) {   // 20 hex digits, most significant first
        std::vector<uint8_t> v(10);
        for (int n = 0; n < 10; ++n) v[9 - n] = uint8_t(std::stoul(std::string(digits + 2 * n, 2), nullptr, 16));
        return v;
    };
    auto ext = [](uint16_t se, uint64_t sig) {
        std::vector<uint8_t> v(10);
        for (int n = 0; n < 8; ++n) v[n] = uint8_t(sig >> (8 * n));
        v[8] = uint8_t(se);
        v[9] = uint8_t(se >> 8);
        return v;
    };
    // The operands every case has. Each packed decimal operand's ten bytes
    // differ from one another, so a read of the wrong width or at the wrong
    // offset loads a different value.
    const std::vector<Operand> common = {
        {0x100, bcd("00123456789012345678")},
        {0x110, bcd("80987654321098765432")},
        {0x120, bcd("00000000000000000000")},
        {0x130, bcd("80000000000000000000")},
        {0x140, bcd("00999999999999999999")},
        {0x150, bcd("7f102938475610293847")},   // junk in bits 78 to 72
        {0x160, bcd("ff564738291056473829")},
        {0x170, bcd("00a1b2c3d4e5f6789abc")},   // digits A to F: acc * 10 + nibble on both references
        {0x180, bcd("80ffffffffffffffffff")},
        {0x190, {0x7f, 0x03}}, {0x192, {0x7f, 0x07}}, {0x194, {0x7f, 0x0b}}, {0x196, {0x7f, 0x0f}},  // RC 0 to 3
        {0x1a0, ext(0x3fff, 0xc000000000000000ull)},   // 1.5
        {0x1b0, ext(0x4000, 0xa000000000000000ull)},   // 2.5
        {0x1c0, ext(0xbffe, 0x8000000000000000ull)},   // -0.5
        {0x1d0, ext(0xbffd, 0x8000000000000000ull)},   // -0.25
        {0x1e0, ext(0x403a, 0xde0b6b3a763ffff0ull)},   // 999999999999999999
        {0x1f0, ext(0x403a, 0xde0b6b3a763fffe8ull)},   // 999999999999999998.5
        {0x200, ext(0x4016, 0xbc614ec000000000ull)},   // 12345678.75
        {0x210, ext(0x8001, 0x8000000000000000ull)},   // the smallest normal, negative
        {0x220, ext(0x403a, 0xde0b6b3a76400000ull)},   // 10^18: out of range
        {0x230, ext(0x7fff, 0x8000000000000000ull)},   // infinity
        {0x240, ext(0xffff, 0xc000000000000001ull)},   // a quiet NaN
        {0x250, ext(0xc062, 0xc9f2c9cd04674edfull)},   // -10^30
        {0x260, ext(0x403a, 0xde0b6b3a763ffff8ull)},   // 999999999999999999.5
        {0x270, ext(0x0000, 0x0000000012345678ull)},   // a denormal
        {0x280, {0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x02, 0xc0}},   // f64 -2.25
        {0x288, {0x00, 0x00, 0xc0, 0x3f}},                           // f32 1.5
        {0x290, {0x21, 0x43, 0x65, 0x87, 0x09, 0x00, 0x00, 0x00}},   // i64
    };
    std::vector<Case> cases = {
        {"fbld-forms", [](Asm &a) {
            a.op({0xdb, 0xe3});
            for (uint16_t at : {0x100, 0x110, 0x120, 0x130, 0x140, 0x150, 0x160}) {
                a.fbld(at);
                a.op({0xd9, 0xe5});                                // FXAM
                a.look();
            }
        }},
        {"fbld-invalid-digits", [](Asm &a) {
            a.op({0xdb, 0xe3});
            a.fbld(0x170);
            a.fbld(0x180);
            a.look();
        }},
        {"fbld-overflow", [](Asm &a) {
            a.op({0xdb, 0xe3});
            for (int n = 0; n < 8; ++n) a.op({0xd9, 0xe8});         // eight FLD1: ST(7) is in use
            a.fbld(0x100);                                         // a masked stack overflow
            a.look();
            a.fbld(0x130);                                         // ... and of a negative zero
            a.look();
        }},
        {"fbstp-invalid", [](Asm &a) {
            a.op({0xdb, 0xe3});
            uint16_t dst = 0x300;
            for (uint16_t at : {0x220, 0x230, 0x240, 0x250}) {
                a.op({0xd9, 0xe8});                                // FLD1 beneath, so the pop shows
                a.fld80(at);
                a.fbstp(dst);
                dst = uint16_t(dst + 0x10);
                a.look();
                a.op({0xd9, 0xe5});                                // FXAM of what the pop exposed
            }
            a.op({0xdb, 0xe3});
            a.fbstp(dst);                                          // an empty ST(0): the stack fault
            a.look();
            a.op({0xd9, 0xe8});
            a.fld80(0x260);                                        // rounds up to 10^18 to nearest
            a.fbstp(uint16_t(dst + 0x10));
            a.look();
        }},
        {"addr16-bx-si", [](Asm &a) {
            a.op({0xdb, 0xe3});
            a.op({0xbb}); a.w(0x0100);                             // MOV BX, 100h
            a.op({0xbe}); a.w(0x0008);                             // MOV SI, 8
            a.esc_bxsi(0xdf, 4, 0x08);                             // FBLD [BX+SI+8]: 110h
            a.esc_bxsi(0xdf, 4, 0x38);                             // FBLD [BX+SI+38h]: 140h
            a.op({0xbb}); a.w(0x0300);
            a.esc_bxsi(0xdf, 6, 0x18);                             // FBSTP [BX+SI+18h]: 320h
            a.esc_bxsi(0xdf, 6, 0x48);                             // FBSTP: 350h
            a.look();
        }},
        {"addr32", [](Asm &a) {
            a.op({0xdb, 0xe3});
            a.op({0x66, 0xbb}); a.d(0x00000100);                   // MOV EBX, 100h
            a.esc32_ebx(0xdf, 4, 0x10);                            // FBLD [EBX+10h]: 110h
            a.esc32(0xdf, 4, 0x00000100);                          // FBLD [100h]
            a.op({0x66, 0xbb}); a.d(0x00000300);
            a.esc32_ebx(0xdf, 6, 0x20);                            // FBSTP [EBX+20h]: 320h
            a.esc32(0xdf, 6, 0x00000340);                          // FBSTP [340h]
            a.look();
        }},
        {"roundtrip-in-flight", [](Asm &a) {
            // No instruction between the ESCs, so each waits in D while the
            // one before it finishes: a load read by a store, a store read
            // back by a load, two loads and two stores running.
            a.op({0xdb, 0xe3});
            a.fbld(0x100);
            a.fbstp(0x300);
            a.fbld(0x300);
            a.fbstp(0x310);
            a.fbld(0x140);                                         // 18 nines, then
            a.fbld(0x130);                                         // a negative zero
            a.fbld(0x110);
            a.op({0xde, 0xc1});                                    // FADDP ST(1),ST
            a.fbstp(0x320);
            a.fbstp(0x330);                                        // the zero
            a.fbstp(0x340);                                        // the nines
            a.fnstsw();
        }},
        {"after-other-forms", [](Asm &a) {
            // Each new form after a form that leaves working state behind.
            a.op({0xdb, 0xe3});
            a.esc(0xdd, 0, 0x280);                                 // FLD m64
            a.esc(0xd9, 0, 0x288);                                 // FLD m32
            a.op({0xd8, 0xf1});                                    // FDIV ST,ST(1)
            a.fbstp(0x300);
            a.op({0xd9, 0xe1});                                    // FABS
            a.op({0xd9, 0xfa});                                    // FSQRT
            a.fbld(0x110);
            a.esc(0xdf, 2, 0x360);                                 // FIST m16 (out of range: invalid)
            a.fbstp(0x310);
            a.fld80(0x270);                                        // a denormal
            a.fbstp(0x320);
            a.fbld(0x100);
            a.esc(0xdf, 7, 0x368);                                 // FISTP m64
            a.esc(0xdf, 5, 0x290);                                 // FILD m64
            a.fbld(0x150);
            a.op({0xd8, 0xc9});                                    // FMUL ST,ST(1)
            a.fbstp(0x330);
            a.fbstp(0x340);
            a.fnstsw();
        }},
    };
    // FBSTP under each rounding mode: the control word, then stores whose
    // results the modes round apart, and each read back with FBLD.
    for (unsigned rc = 0; rc < 4; ++rc) {
        cases.push_back({"fbstp-rc" + std::to_string(rc), [rc](Asm &a) {
            a.op({0xdb, 0xe3});
            a.esc(0xd9, 5, uint16_t(0x190 + 2 * rc));              // FLDCW
            uint16_t dst = 0x300;
            for (uint16_t at : {0x1a0, 0x1b0, 0x1c0, 0x1d0, 0x1e0, 0x1f0, 0x200, 0x210, 0x260}) {
                a.fld80(at);
                a.fbstp(dst);
                a.look();
                a.fbld(dst);
                a.op({0xdd, 0xd8});                                // FSTP ST(0), to keep the stack short
                dst = uint16_t(dst + 0x10);
            }
        }});
    }
    // Seeded programs: packed decimal loads of random digits, loads of
    // random finite values across the exponents 18 digits span, and stores
    // under a random rounding mode, with nothing between the ESCs.
    std::mt19937 random(0x19582026u);
    constexpr unsigned RANDOM_CASES = 16;
    for (unsigned n = 0; n < RANDOM_CASES; ++n) {
        std::vector<Operand> operands;
        for (unsigned k = 0; k < 4; ++k) {
            std::vector<uint8_t> digits(10);
            for (int i = 0; i < 9; ++i) digits[i] = uint8_t((random() % 10) << 4 | (random() % 10));
            const unsigned keep = 1 + random() % 9;
            for (unsigned i = keep; i < 9; ++i) digits[i] = 0;
            digits[9] = uint8_t(random() & 0x80);
            operands.push_back({uint16_t(0x2a0 + 0x10 * k), digits});
            const uint16_t se = uint16_t((0x3fff - 3 + random() % 64) | (random() & 1) << 15);
            const uint64_t sig = (uint64_t(random()) << 32 | random()) | 1ull << 63;
            operands.push_back({uint16_t(0x2e0 + 0x10 * k), ext(se, sig)});
        }
        std::vector<std::array<unsigned, 2>> ops;
        unsigned depth = 0;
        for (unsigned k = 0; k < 14; ++k) {
            unsigned kind = random() % 5;   // 0 FBLD, 1 FLD m80, 2 or 3 FBSTP, 4 FCHS
            if (depth == 0 && kind > 1) kind = random() % 2;
            if (depth >= 6 && kind < 2) kind = 2;
            ops.push_back({kind, unsigned(random() % 4)});
            depth = kind < 2 ? depth + 1 : kind < 4 ? depth - 1 : depth;
        }
        const unsigned rc = random() % 4;
        cases.push_back({"random-" + std::to_string(n), [ops, rc](Asm &a) {
            a.op({0xdb, 0xe3});
            a.esc(0xd9, 5, uint16_t(0x190 + 2 * rc));
            uint16_t dst = 0x300;
            for (const auto &o : ops) {
                if (o[0] == 0) a.fbld(uint16_t(0x2a0 + 0x10 * o[1]));
                else if (o[0] == 1) a.fld80(uint16_t(0x2e0 + 0x10 * o[1]));
                else if (o[0] == 4) a.op({0xd9, 0xe0});
                else {
                    a.fbstp(dst);
                    dst = uint16_t(dst + 0x10);
                }
            }
            a.fnstsw();
        }, operands});
    }

    const bool was_fitted = x87_fitted;
    x87_fitted = true;
    oracle.set_at_coprocessor(true);
    State base;
    for (int k = 0; k < 6; ++k) base.seg[k] = fes_i386::real_mode_segment(0);
    base.seg[fes_i386::SEG_DS] = fes_i386::real_mode_segment(uint16_t(DS >> 4));
    base.eip = CODE;
    base.gpr[fes_i386::REG_ESP] = 0x0f00;
    base.cr0 = 0x7ffffff0 | 0x10;   // ET, as with a 387 fitted (run_x87_cases)

    for (const Case &c : cases) {
        Asm a;
        // run_x87_cases' prologue: every register written and emptied, so
        // both sides start with the same register contents.
        a.op({0xdb, 0xe3});
        for (int n = 0; n < 8; ++n) a.esc(0xd9, 0, 0x288);
        a.op({0xdb, 0xe3});
        x87_compare_from = CODE + uint32_t(a.b.size());
        c.body(a);
        a.op({0xf4});
        std::vector<std::pair<uint32_t, uint8_t>> image;
        for (size_t i = 0; i < a.b.size(); ++i) image.emplace_back(CODE + uint32_t(i), a.b[i]);
        for (unsigned v = 0; v < 32; ++v) {
            image.emplace_back(v * 4, uint8_t(HANDLER)); image.emplace_back(v * 4 + 1, uint8_t(HANDLER >> 8));
            image.emplace_back(v * 4 + 2, 0); image.emplace_back(v * 4 + 3, 0);
        }
        image.emplace_back(HANDLER, 0xf4);
        for (const std::vector<Operand> *set : {&common, &c.operands})
            for (const Operand &o : *set)
                for (unsigned i = 0; i < o.bytes.size(); ++i) image.emplace_back(DS + o.at + i, o.bytes[i]);
        // The stores' destinations and their neighbours, which a store of
        // the wrong width or at the wrong offset would leave differing.
        for (uint32_t i = 0x300; i < 0x460; ++i) image.emplace_back(DS + i, 0xcc);
        for (auto [address, value] : image) {
            bus.ram[address] = rtl.poke(address, value);
            oracle.invalidate(address, 1);
        }
        oracle.reset();
        oracle.set_state(base);
        rtl.start(base);
        Mismatches out;
        Outcome outcome;
        try {
            outcome = lockstep(oracle, bus, rtl, entries, Fields{}, 400, true, summary, out,
                               CODE + uint32_t(a.b.size()));
        } catch (const std::exception &error) {
            out.add(std::string(c.label) + ".oracle-error:" + error.what(), 0, 1);
            oracle.reset();
        }
        if (!outcome.halted) out.add(std::string(c.label) + ".halt", 1, 0);
        if (outcome.exception >= 0) out.add(std::string(c.label) + ".exception", 0xff, uint32_t(outcome.exception));
        if (outcome.unbuilt >= 0) out.add(std::string(c.label) + ".unbuilt", 0, uint32_t(outcome.unbuilt));
        rtl.settle_x87();
        const fes_i386::X87State want = oracle.x87_state(), got = rtl.x87_state();
        for (const std::string &field : fes_i386::x87_differences(want, got))
            out.add(std::string(c.label) + ".x87." + field, 0, 1);
        if (!out.items.empty()) {
            auto show = [](const char *side, const fes_i386::X87State &s) {
                std::cerr << "  " << side << " cw " << hex(s.control) << " sw " << hex(s.status)
                          << " tw " << hex(s.tag) << " op " << hex(s.opcode)
                          << " ip " << hex(s.pointers.ip) << " dp " << hex(s.pointers.dp);
                for (int n = 0; n < 8; ++n)
                    std::cerr << " r" << n << ' ' << hex(s.r[n].sign_exponent) << ':' << hex(s.r[n].significand);
                std::cerr << '\n';
            };
            std::cerr << "x87bcd:" << c.label << " states (eip " << hex(rtl.state().eip) << ", halted "
                      << outcome.halted << ", unbuilt " << outcome.unbuilt << ")\n";
            show("oracle", want);
            show("rtl   ", got);
        }
        end_run(bus, rtl, outcome.halted, out);
        summary.cycles += rtl.cycles;
        rtl.cycles = 0;
        for (auto [address, value] : image) {
            bus.ram[address] = rtl.poke(address, 0);
            oracle.invalidate(address, 1);
        }
        for (uint32_t address : rtl.written) {
            if (address < RAM_BYTES) bus.ram[address] = rtl.poke(address, 0);
            oracle.invalidate(address, 1);
        }
        rtl.written.clear();
        ++summary.runs;
        if (out.items.empty()) {
            ++summary.passed;
        } else {
            ++summary.failed;
            std::cout << "FAIL x87bcd:" << c.label;
            for (const auto &item : out.items) std::cout << ' ' << item;
            std::cout << '\n';
        }
    }
    x87_fitted = was_fitted;
    x87_compare_from = 0;
    oracle.set_at_coprocessor(was_fitted);
    return 0;
}

// ---- The eight transcendentals (#1958), a suite of their own. ----
// F2XM1, FYL2X, FPTAN, FPATAN, FYL2XP1, FSINCOS, FSIN and FCOS: D9 F0-F3,
// F9, FB, FE and FF (FES_I386_MODE=x87trans). The x87 and x87bcd suites keep
// the programs they had, so their trace hashes do not move.
//
// The programs run through the CPU against the oracle's 387 under the
// transcendental rule above (trans_compare, trans_finish): everything exact
// but a finite, non-zero result, which is within FES_I386_TRANS_ULP_ORACLE
// of the oracle's, and the oracle resynchronised to the RTL after each
// compare that passed. The cases, by docs/validation/
// 2026-11-17-de25-x87-transcendentals/rules.md's rule numbers:
//   <form>-ordinary     operands in range, each result stored and summed, so
//                       later instructions consume it; every second one with
//                       non-ESC instructions retiring while the unit works
//                       (G1; SIN1, COS1, SC1, TAN1, ATAN1, ATAN2, EXP1,
//                       LOG1, LOG5).
//   <form>-rc<n>        under each rounding mode, FLDCW 037Fh, 077Fh, 0B7Fh
//                       and 0F7Fh (G4).
//   <form>-pc24, -pc53  under precision control 24 and 53 bits, which does
//                       not apply (G3).
//   <form>-special      the one-operand forms on zeros of both signs,
//                       infinities, a quiet and a signalling NaN, two
//                       denormals and two unsupported encodings, each loaded
//                       with FLD m80 (G7, G8, G9, G12; TRIG4, SIN1, COS1,
//                       SC1, TAN1, EXP2).
//   <form>-special-<y>  the two-operand forms with that ST(1) against each
//                       of the same in ST(0) and a few normal values (ATAN3,
//                       ATAN4, LOG2, LOG3, LOG4, LOG6).
//   <form>-empty        an empty stack, and for the two-operand forms an
//                       empty ST(1): the masked stack underflow (G13).
//   <form>-full         FPTAN and FSINCOS with ST(7) in use: the masked
//                       stack overflow (G13, TAN2).
//   <form>-range        FSIN, FCOS, FSINCOS and FPTAN at 2^63 - 1 ulp, 2^63,
//                       2^63 + 1 ulp and the largest finite value, each
//                       sign: C2 set and the operand unchanged at and above
//                       2^63, nothing pushed (TRIG1, TRIG2, TRIG3).
//   <form>-denormal-rc<n>
//                       denormals, a pseudo-denormal and the smallest normal
//                       values in each operand slot under each rounding
//                       mode (G9, G12): where the oracle's flags were
//                       measured to differ from the 387's, the recorded
//                       differences (divergences.toml) and nothing wider.
//                       Nine of these instructions are open cases, not run
//                       unless FES_I386_TRANS_OPEN is set (see `open`).
//   fsincos-order       FSINCOS of a zero and of 0.5: ST(0) the cosine,
//                       ST(1) the sine (SC1); fptan-one, FPTAN's pushed 1.0
//                       read back by FLD1 and FUCOMPP (TAN1).
//   fyl2xp1-below-minus-one, fyl2xp1-minus-one
//                       the recorded difference (LOG5; divergences.toml).
//   random-<n>          seeded programs mixing the transcendentals with the
//                       other built forms: results added, multiplied,
//                       compared, rounded, stored and fed to another
//                       transcendental, under a random rounding mode.
//   selftest-<form>     the rule shown able to fail, on the first retirement
//                       of each form whose result the bound gated: a result
//                       moved to exactly the bound from the oracle's passes
//                       and one more fails, an unset bound fails, and so do
//                       a result of the other sign, a flag, C0, C2, C3 or
//                       TOP changed, and a register the instruction did not
//                       write changed by one; a C1 that differs passes with
//                       PE set and fails with PE clear or SF set.
//                       selftest-distance: values
//                       either side of a power of two are 1 apart.
//   oracle-setter       Oracle::set_x87_register and set_x87_status_bits on
//                       the oracle alone (both backends).
// Every exception is masked: this bench drives no IRQ 13, as the x87 and
// x87bcd suites do not, so the unmasked cases are the unit bench's. F2XM1 and FYL2XP1 operands are kept inside
// the ranges the manual defines (EXP1, LOG5) but for the recorded FYL2XP1
// cases: outside them the manual says undefined and the references disagree
// (rules.md M10).

int run_x87_trans_cases(fes_i386::Oracle &oracle, OracleBus &bus, Rtl &rtl, const std::vector<Entry> &entries,
                        Summary &summary) {
    using R = fes_i386::X87Register;
    constexpr uint32_t CODE = 0x1000, HANDLER = 0x0900, DS = 0x7000;
    constexpr uint64_t J = 1ull << 63;
    // A program and the operands it loads, each at its own offset in DS.
    struct Prog {
        std::vector<uint8_t> b;
        std::vector<std::pair<uint16_t, std::vector<uint8_t>>> data;
        uint16_t next = 0x1000, store = 0x300;
        void op(std::initializer_list<uint8_t> bytes) { b.insert(b.end(), bytes); }
        void w(uint16_t v) { b.push_back(uint8_t(v)); b.push_back(uint8_t(v >> 8)); }
        void esc(uint8_t opcode, unsigned reg, uint16_t off) { b.push_back(opcode); b.push_back(uint8_t(reg << 3 | 6)); w(off); }
        uint16_t put(const std::vector<uint8_t> &bytes) {
            const uint16_t at = next;
            data.emplace_back(at, bytes);
            next = uint16_t(next + ((bytes.size() + 1) & ~size_t(1)));
            return at;
        }
        void fld(const R &v) {
            std::vector<uint8_t> out(10);
            for (int n = 0; n < 8; ++n) out[n] = uint8_t(v.significand >> (8 * n));
            out[8] = uint8_t(v.sign_exponent);
            out[9] = uint8_t(v.sign_exponent >> 8);
            esc(0xdb, 5, put(out));                               // FLD m80
        }
        void fldcw(uint16_t cw) { esc(0xd9, 5, put({uint8_t(cw), uint8_t(cw >> 8)})); }
        void t(unsigned form) { op({0xd9, TRANS_MODRM[form]}); }
        void fninit() { op({0xdb, 0xe3}); }
        void fnstsw() { op({0xdf, 0xe0}); }                       // FNSTSW AX: an ESC, so it waits for the unit
        void fst32() { esc(0xd9, 2, store); store = uint16_t(store + 4); }   // FST m32
        void nops(unsigned n) { for (unsigned k = 0; k < n; ++k) op({0x90}); }
    };
    struct Case {
        std::string label;
        std::function<void(Prog &)> body;
    };
    // An extended value from a double, exactly (normal doubles and zero).
    auto dbl = [](double d) {
        uint64_t bits;
        std::memcpy(&bits, &d, sizeof bits);
        const uint16_t sign = uint16_t(bits >> 63 << 15);
        const unsigned exponent = unsigned(bits >> 52) & 0x7ff;
        if (exponent == 0) return R{0, sign};
        return R{J | (bits & 0xfffffffffffffull) << 11, uint16_t(sign | (exponent - 1023 + 0x3fff))};
    };
    auto negated = [](R v) { v.sign_exponent ^= 0x8000; return v; };
    struct Named { const char *name; R v; };
    const std::vector<Named> specials = {
        {"pzero", {0, 0x0000}}, {"nzero", {0, 0x8000}},
        {"pinf", {J, 0x7fff}}, {"ninf", {J, 0xffff}},
        {"qnan", {0xc000000000000001ull, 0x7fff}}, {"snan", {0xa000000000000000ull, 0xffff}},
        {"denormal", {0x0000000012345678ull, 0x0000}}, {"ndenormal", {0x7fffffffffffffffull, 0x8000}},
        {"unnormal", {0x4000000000000000ull, 0x3fff}}, {"pseudonan", {0x4000000000000001ull, 0x7fff}},
    };
    const R one = dbl(1.0);
    const R pi_2{0xc90fdaa22168c235ull, 0x3fff}, pi{0xc90fdaa22168c235ull, 0x4000};   // the nearest to pi/2 and to pi
    // The operands in range, by form. Trigonometric: small, moderate, beside
    // a zero and a pole (the oracle's result is then outside [2^-10, 2^10]
    // for one form or another: value unchecked), and large.
    const std::vector<R> trig_operands = {dbl(0.5), dbl(-0.5), dbl(1.0), dbl(2.0), dbl(-3.0), dbl(10.0), dbl(100.5),
                                          dbl(0x1.3c0ca4283de1bp+40), dbl(-0x1.19999999999ap+62), pi_2, pi,
                                          dbl(0x1p-30), dbl(-0x1.8p-12)};
    const std::vector<R> exp_operands = {dbl(0.5), dbl(-0.5), dbl(0.75), dbl(-0.999), dbl(0x1p-20), dbl(-0x1.4p-40),
                                         dbl(1.0), dbl(-1.0), dbl(0.3)};
    // {ST(1), ST(0)}
    const std::vector<std::array<R, 2>> log_operands = {{dbl(1.0), dbl(2.0)}, {dbl(3.0), dbl(10.0)}, {dbl(-2.5), dbl(0.3)},
                                                        {dbl(1.0), dbl(1.0000001)}, {dbl(7.0), dbl(0x1.4cccccccccccdp+100)},
                                                        {dbl(-0.125), dbl(0x1.8p-200)}, {dbl(5.0), dbl(1.0)},
                                                        {dbl(1.0), dbl(0.999999)}};
    const std::vector<std::array<R, 2>> atan_operands = {{dbl(1.0), dbl(1.0)}, {dbl(1.0), dbl(-1.0)}, {dbl(-1.0), dbl(-1.0)},
                                                         {dbl(-1.0), dbl(1.0)}, {dbl(0.001), dbl(5.0)}, {dbl(5.0), dbl(0.001)},
                                                         {dbl(3.0), dbl(-4.0)}, {dbl(-0x1p+300), dbl(0x1.8p-200)},
                                                         {dbl(0x1.2p-70), dbl(-7.5)}};
    const std::vector<std::array<R, 2>> log1p_operands = {{dbl(1.0), dbl(0.25)}, {dbl(2.0), dbl(-0.25)}, {dbl(-3.0), dbl(0.1)},
                                                          {dbl(1.0), dbl(0x1p-30)}, {dbl(-0.5), dbl(-0x1.8p-50)},
                                                          {dbl(100.0), dbl(0.29)}, {dbl(1.5), dbl(-0.29)}};
    auto pairs_of = [&](unsigned form) -> const std::vector<std::array<R, 2>> & {
        return form == T_FYL2X ? log_operands : form == T_FPATAN ? atan_operands : log1p_operands;
    };
    auto singles_of = [&](unsigned form) -> const std::vector<R> & { return form == T_F2XM1 ? exp_operands : trig_operands; };
    // One instruction's results into the sum beneath: a two-result form's
    // two are multiplied first, each result is stored, and the sum is added
    // to. `busy` puts non-ESC instructions straight after the form, which
    // retire while the unit works.
    auto consume = [](Prog &p, unsigned form, bool busy) {
        p.t(form);
        if (busy) { p.nops(2); p.op({0x40}); }                    // NOP, NOP, INC AX
        if (form == T_FPTAN || form == T_FSINCOS) p.op({0xde, 0xc9});   // FMULP ST(1),ST
        p.fst32();
        p.op({0xde, 0xc1});                                       // FADDP ST(1),ST
        p.fnstsw();
    };
    auto ordinary = [&](unsigned form, uint16_t cw, size_t limit) {
        return [=, &consume, &pairs_of, &singles_of](Prog &p) {
            p.fninit();
            if (cw != 0x037f) p.fldcw(cw);
            p.op({0xd9, 0xee});                                    // FLDZ: the sum
            if (trans_two_operand(form)) {
                const auto &pairs = pairs_of(form);
                for (size_t n = 0; n < pairs.size() && n < limit; ++n) {
                    p.fld(pairs[n][0]);
                    p.fld(pairs[n][1]);
                    consume(p, form, n & 1);
                }
            } else {
                const auto &singles = singles_of(form);
                for (size_t n = 0; n < singles.size() && n < limit; ++n) {
                    p.fld(singles[n]);
                    consume(p, form, n & 1);
                }
            }
        };
    };
    std::vector<Case> cases;
    for (unsigned form = 0; form < TRANS_FORMS; ++form) {
        const std::string name = TRANS_NAME[form];
        const bool two = trans_two_operand(form), trig = trans_trig(form), pushes = form == T_FPTAN || form == T_FSINCOS;
        cases.push_back({name + "-ordinary", ordinary(form, 0x037f, 100)});
        for (unsigned rc = 0; rc < 4; ++rc)
            cases.push_back({name + "-rc" + std::to_string(rc), ordinary(form, uint16_t(0x037f | rc << 10), 5)});
        cases.push_back({name + "-pc24", ordinary(form, 0x007f, 5)});
        cases.push_back({name + "-pc53", ordinary(form, 0x027f, 5)});
        if (!two) {
            cases.push_back({name + "-special", [=](Prog &p) {
                for (const Named &s : specials) {
                    p.fninit();
                    p.op({0xd9, 0xe8});                            // FLD1 beneath
                    p.fld(s.v);
                    p.t(form);
                    p.fnstsw();
                }
            }});
            cases.push_back({name + "-empty", [=](Prog &p) {
                p.fninit();
                p.t(form);
                p.fnstsw();
            }});
        } else {
            // ST(0)'s values: the specials and a few normal ones, kept
            // inside FYL2XP1's range for that form.
            std::vector<R> xs;
            for (const Named &s : specials) xs.push_back(s.v);
            if (form == T_FYL2XP1) {
                xs.push_back(dbl(0.25));
                xs.push_back(dbl(-0.25));
            } else {
                for (double d : {1.0, 2.0, 0.5, -2.0}) xs.push_back(dbl(d));
            }
            std::vector<Named> ys = specials;
            ys.push_back({"one", dbl(1.0)});
            ys.push_back({"minus3", dbl(-3.0)});
            for (const Named &y : ys)
                cases.push_back({name + "-special-" + y.name, [=](Prog &p) {
                    for (const R &x : xs) {
                        p.fninit();
                        p.op({0xd9, 0xe8});                        // FLD1 beneath, so the pop shows
                        p.fld(y.v);
                        p.fld(x);
                        p.t(form);
                        p.fnstsw();
                    }
                }});
            cases.push_back({name + "-empty", [=](Prog &p) {
                p.fninit();
                p.t(form);                                         // both empty
                p.fnstsw();
                p.fninit();
                p.op({0xd9, 0xe8});
                p.t(form);                                         // ST(1) empty
                p.fnstsw();
            }});
        }
        if (pushes)
            cases.push_back({name + "-full", [=](Prog &p) {
                p.fninit();
                for (int n = 0; n < 7; ++n) p.op({0xd9, 0xe8});     // seven FLD1 and the operand: ST(7) in use
                p.fld(dbl(0.5));
                p.t(form);
                p.fnstsw();
            }});
        if (trig)
            cases.push_back({name + "-range", [=](Prog &p) {
                const R range[] = {{0xffffffffffffffffull, 0x403d}, {J, 0x403e}, {J | 1, 0x403e},
                                   {0xffffffffffffffffull, 0x7ffe}};
                for (const R &magnitude : range)
                    for (bool negative : {false, true}) {
                        p.fninit();
                        p.op({0xd9, 0xe8});
                        p.fld(negative ? negated(magnitude) : magnitude);
                        p.t(form);
                        p.fnstsw();
                    }
            }});
    }
    // Denormal operands, and the smallest normal values, in each slot and
    // under each rounding mode: where the result is tiny the 387 flags
    // underflow with precision (G9, G12). One case a form and rounding
    // mode; FES_I386_TRANS_SPLIT makes each instruction a case of its own,
    // to see every difference rather than a program's first.
    {
        const R tiny{0x0000000012345678ull, 0x0000}, big{0x7fffffffffffffffull, 0x8000}, pseudo{J, 0x0000};
        const R least{J, 0x0001}, small{0xb504f333f9de6484ull, 0x0180};
        struct Item { unsigned form, rc; bool two; R y, x; };
        std::vector<Item> items;
        for (unsigned form = 0; form < TRANS_FORMS; ++form)
            for (unsigned rc = 0; rc < 4; ++rc) {
                if (!trans_two_operand(form)) {
                    for (const R &x : {tiny, big, pseudo, least, small}) items.push_back({form, rc, false, {}, x});
                    continue;
                }
                // A tiny ST(1) against normal ST(0)s, then a tiny ST(0).
                const std::vector<R> xs = form == T_FYL2XP1 ? std::vector<R>{dbl(0.2), dbl(-0.2), dbl(0x1p-20)}
                                          : form == T_FYL2X ? std::vector<R>{dbl(1.5), dbl(3.0), dbl(0.7), dbl(1e10)}
                                          : std::vector<R>{dbl(1.5), dbl(3.0), dbl(0.7), dbl(-3.0), dbl(-1e10), dbl(1e-10)};
                for (const R &y : {tiny, big, pseudo, least, small})
                    for (const R &x : xs) items.push_back({form, rc, true, y, x});
                for (const R &y : {dbl(1.0), dbl(-3.0), dbl(0x1p-100)})
                    for (const R &x : {tiny, pseudo, least, small}) items.push_back({form, rc, true, y, x});
            }
        auto emit = [](Prog &p, const Item &i) {
            p.fninit();
            p.fldcw(uint16_t(0x037f | i.rc << 10));
            p.op({0xd9, 0xe8});
            if (i.two) p.fld(i.y);
            p.fld(i.x);
            p.t(i.form);
            p.fnstsw();
        };
        auto text = [](const R &r) { return hex(r.sign_exponent) + ":" + hex(r.significand); };
        // Every item is gated. Nine of them -- FSIN and FSINCOS of the
        // smallest normal value and FPTAN of the largest denormal, under a
        // directed rounding mode -- once differed from the oracle and both
        // hosts in a flag and a tag, because the unit stepped a tiny result
        // off its operand; below 2^-68 it now returns the operand, as they do.
        auto single = [=](const Item &i) {
            return std::string(TRANS_NAME[i.form]) + "-denormal-rc" + std::to_string(i.rc) + "-st0-" + text(i.x)
                 + (i.two ? "-st1-" + text(i.y) : "");
        };
        if (std::getenv("FES_I386_TRANS_SPLIT")) {
            for (const Item &i : items) cases.push_back({single(i), [=](Prog &p) { emit(p, i); }});
        } else {
            for (unsigned form = 0; form < TRANS_FORMS; ++form)
                for (unsigned rc = 0; rc < 4; ++rc)
                    cases.push_back({std::string(TRANS_NAME[form]) + "-denormal-rc" + std::to_string(rc), [=](Prog &p) {
                        for (const Item &i : items)
                            if (i.form == form && i.rc == rc) emit(p, i);
                    }});
        }
    }
    cases.push_back({"fsincos-order", [=](Prog &p) {
        p.fninit();
        p.op({0xd9, 0xee});                                        // FLDZ
        p.t(T_FSINCOS);                                            // ST(0) 1.0, ST(1) +0
        p.op({0xd9, 0xe5});                                        // FXAM: a normal value
        p.fnstsw();
        p.op({0xd9, 0xc9});                                        // FXCH
        p.op({0xd9, 0xe5});                                        // FXAM: a zero
        p.fnstsw();
        p.fninit();
        p.fld(dbl(0.5));
        p.t(T_FSINCOS);                                            // cos 0.5 above sin 0.5
        p.op({0xd8, 0xd1});                                        // FCOM ST(1): greater
        p.fnstsw();
    }});
    cases.push_back({"fptan-one", [=](Prog &p) {
        p.fninit();
        p.fld(dbl(0.5));
        p.t(T_FPTAN);
        p.op({0xd9, 0xe8});                                        // FLD1
        p.op({0xda, 0xe9});                                        // FUCOMPP: equal
        p.fnstsw();
        p.fst32();
    }});
    cases.push_back({"fyl2xp1-below-minus-one", [=](Prog &p) {
        for (const R &x : {dbl(-1.5), dbl(-2.0), dbl(-1e10), R{J | 1, 0xbfff}})
            for (const R &y : {dbl(1.0), dbl(-1.0), dbl(2.5), R{0, 0x0000}, R{0, 0x8000}}) {
                p.fninit();
                p.op({0xd9, 0xe8});
                p.fld(y);
                p.fld(x);
                p.t(T_FYL2XP1);
                p.fnstsw();
            }
    }});
    cases.push_back({"fyl2xp1-minus-one", [=](Prog &p) {
        for (const R &y : {dbl(1.0), dbl(-1.0), dbl(2.5), R{0, 0x0000}, R{0, 0x8000}}) {
            p.fninit();
            p.op({0xd9, 0xe8});
            p.fld(y);
            p.fld(dbl(-1.0));
            p.t(T_FYL2XP1);
            p.fnstsw();
        }
    }});
    // Seeded programs. Every transcendental's operands are loaded fresh and
    // in range, or are the results of the ones before it where that keeps
    // them in range; what follows consumes the result.
    std::mt19937 random(0x19582027u);
    constexpr unsigned RANDOM_CASES = 24;
    for (unsigned n = 0; n < RANDOM_CASES; ++n) {
        // A normal value with a magnitude in [2^lo, 2^hi) and a random sign.
        auto value = [&](int lo, int hi, bool positive = false) {
            const uint64_t sig = (uint64_t(random()) << 32 | random()) | J;
            const uint16_t exponent = uint16_t(0x3fff + lo + int(random() % unsigned(hi - lo)));
            return R{sig, uint16_t(exponent | (positive ? 0 : (random() & 1) << 15))};
        };
        struct Step { unsigned kind; R a, b; unsigned busy, tail; };
        std::vector<Step> steps;
        for (unsigned k = 0; k < 10; ++k) {
            Step s{unsigned(random() % 9), {}, {}, unsigned(random() % 3), unsigned(random() % 6)};
            switch (s.kind) {
                case 0: case 1: case 2: case 3: s.a = value(-6, 20); break;        // FSIN, FCOS, FSINCOS, FPTAN
                case 4: s.a = value(-30, 0); break;                                 // F2XM1: |x| < 1
                case 5: s.a = value(-4, 4); s.b = value(-30, 30, true); break;      // FYL2X: x > 0
                case 6: s.a = value(-4, 4); s.b = value(-40, -2); break;            // FYL2XP1: |x| < 0.25
                case 7: s.a = value(-20, 20); s.b = value(-20, 20); break;          // FPATAN
                default: s.a = value(-6, 20); s.b = value(-4, 4); break;            // the chain
            }
            steps.push_back(s);
        }
        const unsigned rc = random() % 4;
        cases.push_back({"random-" + std::to_string(n), [=](Prog &p) {
            p.fninit();
            p.fldcw(uint16_t(0x037f | rc << 10));
            p.op({0xd9, 0xe8});                                    // FLD1: the running value
            for (const Step &s : steps) {
                auto busy = [&] { if (s.busy == 1) p.nops(1); else if (s.busy == 2) { p.nops(3); p.op({0x40}); } };
                switch (s.kind) {
                    case 0: p.fld(s.a); p.t(T_FSIN); busy(); break;
                    case 1: p.fld(s.a); p.t(T_FCOS); busy(); break;
                    case 2:
                        p.fld(s.a); p.t(T_FSINCOS); busy();
                        if (s.tail & 1) p.t(T_FPATAN);             // atan2(sin, cos)
                        else p.op({0xde, 0xc9});                   // FMULP
                        break;
                    case 3:
                        p.fld(s.a); p.t(T_FPTAN); busy();
                        if (s.tail & 1) p.t(T_FPATAN);             // atan(tan x)
                        else p.op({0xde, 0xf9});                   // FDIVP ST(1),ST: the tangent
                        break;
                    case 4:
                        p.fld(s.a); p.t(T_F2XM1); busy();
                        if (s.tail & 1) {                          // y * log2(2^x): FLD1; FADDP; FLD1; FXCH; FYL2X
                            p.op({0xd9, 0xe8}); p.op({0xde, 0xc1}); p.op({0xd9, 0xe8}); p.op({0xd9, 0xc9}); p.t(T_FYL2X);
                        }
                        break;
                    case 5: p.fld(s.a); p.fld(s.b); p.t(T_FYL2X); busy(); break;
                    case 6: p.fld(s.a); p.fld(s.b); p.t(T_FYL2XP1); busy(); break;
                    case 7:
                        p.fld(s.a); p.fld(s.b); p.t(T_FPATAN); busy();
                        if (s.tail & 1) p.t(s.tail & 2 ? T_FSIN : T_FCOS);   // of the angle
                        break;
                    default:
                        // FSIN, then F2XM1 of it (|sin| <= 1), a quarter of
                        // that (within [-1/8, 1/4]) as FYL2XP1's ST(0).
                        p.fld(s.b);
                        p.fld(s.a); p.t(T_FSIN); p.t(T_F2XM1); busy();
                        p.fld(R{J, 0x3ffd});                       // 0.25
                        p.op({0xde, 0xc9});                        // FMULP
                        p.t(T_FYL2XP1);
                        break;
                }
                // One result above the running value: other built forms
                // consume it, and it ends in the running value.
                switch (s.tail) {
                    case 0: p.op({0xd8, 0xd1}); p.fnstsw(); break;                     // FCOM ST(1)
                    case 1: p.op({0xd9, 0xe1}); p.op({0xd9, 0xfa}); break;             // FABS, FSQRT
                    case 2: p.fst32(); break;
                    case 3: p.op({0xd9, 0xc0}); p.op({0xd9, 0xfc}); p.op({0xde, 0xe9}); break;   // FLD ST; FRNDINT; FSUBP
                    case 4: p.op({0xd9, 0xe0}); p.op({0xd9, 0xe5}); break;             // FCHS, FXAM
                    default: p.op({0xd8, 0xc8}); break;                                // FMUL ST,ST(0)
                }
                if (s.busy == 0) p.op({0xde, 0xc1});               // FADDP ST(1),ST
                else p.op({0xde, 0xc9});                           // FMULP ST(1),ST
                // Keep the running value's exponent modest: back to 1.0 when
                // it is not a normal value within 2^+-2000. FXTRACT would
                // do, but a reload is plainer.
                p.op({0xdd, 0xd8});                                // FSTP ST(0)
                p.op({0xd9, 0xe8});                                // FLD1
            }
            p.fnstsw();
        }});
    }

    const bool was_fitted = x87_fitted;
    x87_fitted = true;
    oracle.set_at_coprocessor(true);
    State base;
    for (int k = 0; k < 6; ++k) base.seg[k] = fes_i386::real_mode_segment(0);
    base.seg[fes_i386::SEG_DS] = fes_i386::real_mode_segment(uint16_t(DS >> 4));
    base.eip = CODE;
    base.gpr[fes_i386::REG_ESP] = 0x0f00;
    base.cr0 = 0x7ffffff0 | 0x10;   // ET, as with a 387 fitted (run_x87_cases)
    auto verdict = [&](const std::string &label, const Mismatches &out) {
        ++summary.runs;
        if (out.items.empty()) {
            ++summary.passed;
        } else {
            ++summary.failed;
            std::cout << "FAIL x87trans:" << label;
            for (const auto &item : out.items) std::cout << ' ' << item;
            std::cout << '\n';
        }
    };

    // oracle-setter: the oracle alone. FNINIT; FLD1; FLDPI; HLT leaves TOP 6
    // with pi in physical 6 and 1.0 in 7. The setters then write a negative
    // quiet NaN over ST(0), a negative zero over ST(1) and 2.0 into the
    // empty physical 2, and status bits; x87_state() must read each back
    // with its tag and nothing else changed; and FNSTENV, FXAM and FNSTSW AX
    // stepped after it must see the same tag word, status word and ST(0).
    {
        Mismatches out;
        const uint8_t code[] = {0xdb, 0xe3, 0xd9, 0xe8, 0xd9, 0xeb, 0xf4,          // FNINIT; FLD1; FLDPI; HLT
                                0xd9, 0x36, 0x00, 0x04,                            // FNSTENV [0400h]
                                0xd9, 0x2e, 0x00, 0x04,                            // FLDCW [0400h]: the masks back
                                0xd9, 0xe5, 0xdf, 0xe0, 0xf4};                     // FXAM; FNSTSW AX; HLT
        std::vector<uint32_t> touched;
        for (size_t i = 0; i < sizeof code; ++i) touched.push_back(CODE + uint32_t(i));
        for (uint32_t i = 0; i < 14; ++i) touched.push_back(DS + 0x400 + i);
        for (size_t i = 0; i < sizeof code; ++i) bus.ram[CODE + i] = rtl.poke(CODE + uint32_t(i), code[i]);
        for (uint32_t address : touched) oracle.invalidate(address, 1);
        oracle.reset();
        oracle.set_state(base);
        bool halted = false;
        for (int n = 0; n < 8 && !halted; ++n) halted = oracle.step().halted;
        if (!halted) out.add("oracle-setter.halt", 1, 0);
        const fes_i386::X87State s = oracle.x87_state();
        if (((s.status >> 11) & 7) != 6 || s.tag != 0x0fff) out.add("oracle-setter.before", 0x0fff, s.tag);
        const R nan{0xc000000000001234ull, 0xffff}, zero{0, 0x8000}, two{J, 0x4000};
        oracle.set_x87_register(6, nan);
        oracle.set_x87_register(7, zero);
        oracle.set_x87_register(2, two);
        oracle.set_x87_status_bits(0x0200, 0xffff);                 // C1 alone
        fes_i386::X87State want = s;
        want.r[6] = nan;
        want.r[7] = zero;
        want.r[2] = two;
        want.tag = uint16_t((0xffff & ~(3u << 4) & ~(3u << 12) & ~(3u << 14)) | 2u << 12 | 1u << 14);   // 2 valid, 6 special, 7 zero
        want.status = uint16_t(s.status | 0x0200);
        for (const std::string &field : fes_i386::x87_differences(want, oracle.x87_state()))
            out.add("oracle-setter.readback." + field, 0, 1);
        oracle.set_x87_status_bits(0x4500, 0x4100);                 // C3 and C0 set, C2 clear
        oracle.set_x87_status_bits(0x007f, 0x0021);                 // PE and IE, every mask set: ES stays clear
        want.status = uint16_t((want.status & ~0x457f) | 0x4121);
        for (const std::string &field : fes_i386::x87_differences(want, oracle.x87_state()))
            out.add("oracle-setter.status." + field, want.status, oracle.x87_state().status);
        // TOP, ES and B are not the setter's, nor is a ninth register.
        for (uint16_t mask : {uint16_t(0x3800), uint16_t(0x0080), uint16_t(0x8000)}) {
            bool refused = false;
            try { oracle.set_x87_status_bits(mask, 0); } catch (const std::invalid_argument &) { refused = true; }
            if (!refused) out.add("oracle-setter.mask-not-refused", mask, 0);
        }
        {
            bool refused = false;
            try { oracle.set_x87_register(8, two); } catch (const std::invalid_argument &) { refused = true; }
            if (!refused) out.add("oracle-setter.register-not-refused", 8, 0);
        }
        // What the oracle's own instructions then read.
        State next = oracle.get_state();
        next.eip = CODE + 7;
        oracle.set_state(next);
        halted = false;
        for (int n = 0; n < 8 && !halted; ++n) halted = oracle.step().halted;
        if (!halted) out.add("oracle-setter.halt-2", 1, 0);
        auto word = [&](uint32_t at) { return uint16_t(bus.ram[DS + at] | bus.ram[DS + at + 1] << 8); };
        if (word(0x402) != want.status) out.add("oracle-setter.fnstenv-status", want.status, word(0x402));
        if (word(0x404) != want.tag) out.add("oracle-setter.fnstenv-tag", want.tag, word(0x404));
        // FXAM of a negative NaN: C3 0, C2 0, C1 1, C0 1.
        const uint16_t ax = uint16_t(oracle.get_state().gpr[fes_i386::REG_EAX]);
        if ((ax & 0x4700) != 0x0300) out.add("oracle-setter.fxam", 0x0300, ax & 0x4700);
        for (uint32_t address : touched) {
            bus.ram[address] = rtl.poke(address, 0);
            oracle.invalidate(address, 1);
        }
        oracle.reset();
        verdict("oracle-setter", out);
    }

    trans_rule.on = true;
    const char *only = std::getenv("FES_I386_TRANS_CASE");   // a label's prefix, to run some cases again
    for (const Case &c : cases) {
        if (only && c.label.compare(0, std::strlen(only), only) != 0) continue;
        Prog p;
        // run_x87_cases' prologue: every register written and emptied, so
        // both sides start with the same register contents.
        p.fninit();
        const uint16_t f32 = p.put({0x00, 0x00, 0xc0, 0x3f});      // f32 1.5
        for (int n = 0; n < 8; ++n) p.esc(0xd9, 0, f32);
        p.fninit();
        x87_compare_from = CODE + uint32_t(p.b.size());
        c.body(p);
        p.op({0xf4});
        Mismatches out;
        if (CODE + p.b.size() > DS || p.next < 0x1000 || p.store > 0x460)
            out.add(c.label + ".program-too-large", DS - CODE, p.b.size());
        std::vector<std::pair<uint32_t, uint8_t>> image;
        for (size_t i = 0; i < p.b.size(); ++i) image.emplace_back(CODE + uint32_t(i), p.b[i]);
        for (unsigned v = 0; v < 32; ++v) {
            image.emplace_back(v * 4, uint8_t(HANDLER)); image.emplace_back(v * 4 + 1, uint8_t(HANDLER >> 8));
            image.emplace_back(v * 4 + 2, 0); image.emplace_back(v * 4 + 3, 0);
        }
        image.emplace_back(HANDLER, 0xf4);
        for (const auto &[at, bytes] : p.data)
            for (unsigned i = 0; i < bytes.size(); ++i) image.emplace_back(DS + at + i, bytes[i]);
        // The stores' destinations and their neighbours.
        for (uint32_t i = 0x300; i < 0x460; ++i) image.emplace_back(DS + i, 0xcc);
        for (auto [address, value] : image) {
            bus.ram[address] = rtl.poke(address, value);
            oracle.invalidate(address, 1);
        }
        oracle.reset();
        oracle.set_state(base);
        rtl.start(base);
        trans_rule.pending = false;
        Outcome outcome;
        if (out.items.empty()) {
            try {
                outcome = lockstep(oracle, bus, rtl, entries, Fields{}, 4000, true, summary, out, CODE + uint32_t(p.b.size()));
            } catch (const std::exception &error) {
                out.add(c.label + ".oracle-error:" + error.what(), 0, 1);
                oracle.reset();
            }
            if (!outcome.halted) out.add(c.label + ".halt", 1, 0);
            if (outcome.exception >= 0) out.add(c.label + ".exception", 0xff, uint32_t(outcome.exception));
            if (outcome.unbuilt >= 0) out.add(c.label + ".unbuilt", 0, uint32_t(outcome.unbuilt));
            if (outcome.limit) out.add(c.label + ".retire-limit", 0, 1);
            // A transcendental whose compare was never made is not a pass.
            if (trans_rule.pending) out.add(c.label + ".transcendental-compare-pending", 0, 1);
            trans_rule.pending = false;
            rtl.settle_x87();
            const fes_i386::X87State want = oracle.x87_state(), got = rtl.x87_state();
            for (const std::string &field : fes_i386::x87_differences(want, got)) out.add(c.label + ".x87." + field, 0, 1);
            if (!out.items.empty()) {
                auto show = [](const char *side, const fes_i386::X87State &s) {
                    std::cerr << "  " << side << " cw " << hex(s.control) << " sw " << hex(s.status)
                              << " tw " << hex(s.tag) << " op " << hex(s.opcode)
                              << " ip " << hex(s.pointers.ip) << " dp " << hex(s.pointers.dp);
                    for (int n = 0; n < 8; ++n)
                        std::cerr << " r" << n << ' ' << hex(s.r[n].sign_exponent) << ':' << hex(s.r[n].significand);
                    std::cerr << '\n';
                };
                std::cerr << "x87trans:" << c.label << " states at the end (eip " << hex(rtl.state().eip) << ", code "
                          << outcome.code << ", halted " << outcome.halted << ", unbuilt " << outcome.unbuilt << ")\n";
                show("oracle", want);
                show("rtl   ", got);
            }
            end_run(bus, rtl, outcome.halted, out);
        }
        summary.cycles += rtl.cycles;
        rtl.cycles = 0;
        for (auto [address, value] : image) {
            bus.ram[address] = rtl.poke(address, 0);
            oracle.invalidate(address, 1);
        }
        for (uint32_t address : rtl.written) {
            if (address < RAM_BYTES) bus.ram[address] = rtl.poke(address, 0);
            oracle.invalidate(address, 1);
        }
        rtl.written.clear();
        verdict(c.label, out);
    }
    trans_rule.on = false;
    x87_fitted = was_fitted;
    x87_compare_from = 0;
    oracle.set_at_coprocessor(was_fitted);
    if (only) return 0;

    // The rule shown able to fail (method.md, rule 8), per form, on the
    // states of a retirement that passed.
    for (unsigned form = 0; form < TRANS_FORMS; ++form) {
        Mismatches out;
        const std::string label = std::string("selftest-") + TRANS_NAME[form];
        const TransRule::Captured &c = trans_rule.captured[form];
        if (!c.have) {
            out.add(label + ".no-gated-result", 1, 0);
        } else if (!trans_rule.bound) {
            out.add(label + ".bound-unset", 1, 0);
        } else {
            const uint64_t bound = *trans_rule.bound;
            auto run = [&](const fes_i386::X87State &got, const std::optional<uint64_t> &with) {
                return trans_compare(form, c.before, c.oracle, got, with);
            };
            auto failed_with = [](const TransVerdict &v, const std::string &what) {
                return std::find(v.failures.begin(), v.failures.end(), what) != v.failures.end();
            };
            const TransVerdict as_run = run(c.rtl, bound);
            if (!as_run.failures.empty()) out.add(label + ".as-run", 0, 1);
            unsigned gated = 0;
            for (const TransVerdict::Value &value : as_run.values) {
                if (!value.checked) continue;
                ++gated;
                const unsigned n = value.reg;
                const std::string r = "r" + std::to_string(n);
                const bool negative = c.oracle.r[n].sign_exponent & 0x8000;
                const u128 centre = x87_order(c.oracle.r[n]);
                for (int direction : {1, -1}) {
                    fes_i386::X87State got = c.rtl;
                    got.r[n] = x87_from_order(direction > 0 ? centre + bound : centre - bound, negative);
                    if (!run(got, bound).failures.empty()) out.add(label + "." + r + ".at-bound-failed", 0, 1);
                    got.r[n] = x87_from_order(direction > 0 ? centre + bound + 1 : centre - bound - 1, negative);
                    if (!failed_with(run(got, bound), r + ".distance." + dec(u128(bound) + 1)))
                        out.add(label + "." + r + ".past-bound-passed", 1, 0);
                    ++trans_rule.selftests;
                }
                if (!failed_with(run(c.rtl, std::nullopt), r + ".bound-unset")) out.add(label + "." + r + ".unset-passed", 1, 0);
                fes_i386::X87State got = c.rtl;
                got.r[n].sign_exponent ^= 0x8000;
                if (!failed_with(run(got, bound), r + ".sign")) out.add(label + "." + r + ".other-sign-passed", 1, 0);
                got = c.rtl;
                got.r[n] = {J, 0x7fff};
                if (!failed_with(run(got, bound), r + ".not-finite")) out.add(label + "." + r + ".infinity-passed", 1, 0);
                trans_rule.selftests += 3;
            }
            if (!gated) out.add(label + ".no-gated-result", 1, 0);
            // Everything else is exact: each of these alone must fail.
            for (uint16_t bit : {uint16_t(0x0001), uint16_t(0x0020), uint16_t(0x0040), uint16_t(0x0100), uint16_t(0x0400),
                                 uint16_t(0x4000), uint16_t(0x0800)}) {
                fes_i386::X87State got = c.rtl;
                got.status ^= bit;
                if (!failed_with(run(got, bound), "status")) out.add(label + ".status-passed", bit, 0);
                ++trans_rule.selftests;
            }
            // C1: with PE set and SF clear, as every captured retirement
            // has them, a C1 that differs passes and is counted; with PE
            // clear on both sides, or SF set on both, it fails.
            {
                fes_i386::X87State oracle_state = c.oracle, got = c.rtl;
                got.status = uint16_t((got.status & ~0x0200) | (~oracle_state.status & 0x0200));
                if ((oracle_state.status & 0x0060) != 0x0020) out.add(label + ".captured-flags", 0x20, oracle_state.status & 0x60);
                const TransVerdict ungated = trans_compare(form, c.before, oracle_state, got, bound);
                if (!ungated.failures.empty() || !ungated.c1_differs) out.add(label + ".c1-ungated-failed", 0, 1);
                oracle_state.status &= ~0x0020;
                got.status &= ~0x0020;
                if (!failed_with(trans_compare(form, c.before, oracle_state, got, bound), "status.c1"))
                    out.add(label + ".c1-exact-result-passed", 1, 0);
                oracle_state.status |= 0x0060;
                got.status |= 0x0060;
                if (!failed_with(trans_compare(form, c.before, oracle_state, got, bound), "status.c1"))
                    out.add(label + ".c1-stack-fault-passed", 1, 0);
                trans_rule.selftests += 3;
            }
            {
                fes_i386::X87State got = c.rtl;
                got.tag ^= 1;
                if (!failed_with(run(got, bound), "tag")) out.add(label + ".tag-passed", 1, 0);
                got = c.rtl;
                got.control ^= 0x0400;
                if (!failed_with(run(got, bound), "control")) out.add(label + ".control-passed", 1, 0);
                got = c.rtl;
                got.pointers.ip ^= 1;
                if (!failed_with(run(got, bound), "fip")) out.add(label + ".fip-passed", 1, 0);
                got = c.rtl;
                got.opcode ^= 1;
                if (!failed_with(run(got, bound), "opcode")) out.add(label + ".opcode-passed", 1, 0);
                trans_rule.selftests += 4;
            }
            for (unsigned n = 0; n < 8; ++n) {
                if (std::find(as_run.written.begin(), as_run.written.end(), n) != as_run.written.end()) continue;
                fes_i386::X87State got = c.rtl;
                got.r[n].significand ^= 1;
                if (!failed_with(run(got, bound), "r" + std::to_string(n))) out.add(label + ".unwritten-passed", n, 0);
                ++trans_rule.selftests;
            }
        }
        verdict(label, out);
    }
    {
        // The distance across a binade's boundary, which `|` in place of `+`
        // read as about 2^63, and across the denormals' top.
        Mismatches out;
        const R below{0xffffffffffffffffull, 0x3ffe}, at{J, 0x3fff}, above{J | 1, 0x3fff};
        const R below_odd{0xffffffffffffffffull, 0x3fff}, at_odd{J, 0x4000};
        const R denormal{0x7fffffffffffffffull, 0x0000}, least{J, 0x0001};
        if (x87_distance(below, at) != 1) out.add("selftest-distance.binade", 1, uint64_t(x87_distance(below, at)));
        if (x87_distance(below_odd, at_odd) != 1) out.add("selftest-distance.binade-odd", 1, uint64_t(x87_distance(below_odd, at_odd)));
        if (x87_distance(below, above) != 2) out.add("selftest-distance.two", 2, uint64_t(x87_distance(below, above)));
        if (x87_distance(denormal, least) != 1) out.add("selftest-distance.denormal", 1, uint64_t(x87_distance(denormal, least)));
        for (const R &v : {below, at, above, below_odd, at_odd, denormal, least, R{1, 0}, R{0xffffffffffffffffull, 0x7ffe}})
            if (!(x87_from_order(x87_order(v), false) == v)) out.add("selftest-distance.round-trip", 0, 1);
        ++trans_rule.selftests;
        verdict("selftest-distance", out);
    }
    return 0;
}

// 0000:1000 in real mode with a GDT at 2000h (LGDT's pointer at 2100h):
//   08h code, 16-bit, base 0, 64K      18h data, base 0, 64K
//   10h data, base 0, 4 GiB (G)        20h code, 16-bit, base 0, 4 GiB (G)
// It enters protected mode, far-jumps to a code descriptor, loads DS, ES,
// FS, GS and SS there, clears PE, far-jumps to 0000 in real mode (whose CS
// load sets CS to limit FFFFh and access rights 93h on the RTL, where
// Bochs 3.1 keeps the cache: the lockstep's cs_rule adoption), reloads the
// segments in real mode and reads or writes through them:
//   unreal       all five loaded with 10h: each reads or writes at 2 MiB
//                (32-bit addresses), no fault; HLT.
//   normal-gs    GS loaded with 18h: a word at GS:FFFFh raises #GP(0).
//   normal-ss    SS loaded with 18h: a word at SS:FFFFh raises #SS(0).
//   cs-rule      the code descriptor is 20h (4 GiB): with PE clear CS still
//                reads at 10000h; after the real-mode far jump CS's limit
//                is FFFFh (RTL), so a word at CS:FFFFh raises #GP(0).
//   cs-rule-hlt  as cs-rule, halting after the far jump: the RTL's CS must
//                be limit FFFFh, access rights 93h, D/B and G clear.
//   cs-delivery  as cs-rule, but the real-mode far jump is an o32 JMP to
//                0000:00012345h, past the FFFFh limit that jump loads, so it
//                raises #GP(0); the delivery's frame holds the 16-bit IP
//                2345h, at SP 0EFAh.
//   pm-sreg-limit  in protected mode, DS loaded with 18h, MOV ES, [FFFEh]
//                reads the selector 10h from DS's last word, which must not
//                fault (the read is a word); then HLT with PE set.
// The run checks the RTL's segment caches after the reloads as well
// (unreal: DS, ES, FS, GS and SS at limit FFFFFFFFh).
int run_unreal_cases(fes_i386::Oracle &oracle, OracleBus &bus, Rtl &rtl, const std::vector<Entry> &entries,
                     Summary &summary) {
    (void)entries;
    struct Asm {
        std::vector<uint8_t> b;
        void op(std::initializer_list<uint8_t> bytes) { b.insert(b.end(), bytes); }
        void w(uint16_t v) { b.push_back(uint8_t(v)); b.push_back(uint8_t(v >> 8)); }
        void d(uint32_t v) { w(uint16_t(v)); w(uint16_t(v >> 16)); }
        size_t here() const { return b.size(); }
    };
    constexpr uint32_t CODE = 0x1000, GDT = 0x2000;
    auto desc = [](uint32_t base, uint32_t limit, uint8_t ar, bool g, bool db) {
        return uint64_t(limit & 0xffff) | uint64_t(base & 0xffff) << 16 | uint64_t((base >> 16) & 0xff) << 32
             | uint64_t(ar) << 40 | uint64_t((limit >> 16) & 0xf) << 48 | uint64_t(db) << 54 | uint64_t(g) << 55
             | uint64_t(base >> 24) << 56;
    };
    const uint64_t gdt[5] = {0, desc(0, 0xffff, 0x9b, false, false), desc(0, 0xfffff, 0x93, true, false),
                             desc(0, 0xffff, 0x93, false, false), desc(0, 0xfffff, 0x9b, true, false)};
    struct Case {
        const char *label;
        uint16_t code_sel;
        uint16_t gs_sel, ss_sel;
        int ending;
        bool far_target_past_real_limit = false;
    };  // ending: negative HLT, else delivered vector
    const Case cases[] = {
        {"unreal", 0x08, 0x10, 0x10, -1},
        {"normal-gs", 0x08, 0x18, 0x10, 13},
        {"normal-ss", 0x08, 0x10, 0x18, 12},
        {"cs-rule", 0x20, 0x10, 0x10, 13},
        {"cs-rule-hlt", 0x20, 0x10, 0x10, -2},
        {"cs-delivery", 0x20, 0x10, 0x10, 13, true},
        {"pm-sreg-limit", 0x08, 0x10, 0x10, -3},
    };
    for (const Case &c : cases) {
        Asm a;
        a.op({0xfa, 0x31, 0xc0, 0x8e, 0xd8});                // CLI; XOR AX, AX; MOV DS, AX
        a.op({0x0f, 0x01, 0x16}); a.w(0x2100);              // LGDT [2100h]
        a.op({0x0f, 0x20, 0xc0, 0x0c, 0x01, 0x0f, 0x22, 0xc0});  // MOV EAX, CR0; OR AL, 1; MOV CR0, EAX
        const size_t jmp_pm = a.here();
        a.op({0xea}); a.w(0); a.w(c.code_sel);              // JMP code_sel:pm
        const uint16_t pm = uint16_t(CODE + a.here());
        a.b[jmp_pm + 1] = uint8_t(pm); a.b[jmp_pm + 2] = uint8_t(pm >> 8);
        a.op({0xb8, 0x10, 0x00, 0x8e, 0xd8, 0x8e, 0xc0, 0x8e, 0xe0});  // MOV AX, 10h; MOV DS, ES, FS, AX
        a.op({0xb8}); a.w(c.gs_sel); a.op({0x8e, 0xe8});    // MOV AX, gs_sel; MOV GS, AX
        a.op({0xb8}); a.w(c.ss_sel); a.op({0x8e, 0xd0});    // MOV AX, ss_sel; MOV SS, AX
        if (c.ending == -3) {
            a.op({0xb8, 0x18, 0x00, 0x8e, 0xd8});           // MOV AX, 18h; MOV DS, AX
            a.op({0xc7, 0x06, 0xfe, 0xff, 0x10, 0x00});     // MOV word [FFFEh], 10h
            a.op({0x8e, 0x06, 0xfe, 0xff});                 // MOV ES, [FFFEh]
            a.op({0xf4});
        }
        a.op({0x0f, 0x20, 0xc0, 0x24, 0xfe, 0x0f, 0x22, 0xc0});  // MOV EAX, CR0; AND AL, FEh; MOV CR0, EAX
        if (c.code_sel == 0x20) {
            a.op({0x66, 0xbb}); a.d(0x10000);              // MOV EBX, 10000h
            a.op({0x2e, 0x67, 0x8b, 0x03});                // MOV AX, CS:[EBX]: CS's 4 GiB limit, PE clear
        }
        if (c.far_target_past_real_limit) {
            a.op({0x66, 0xea}); a.d(0x12345); a.w(0);      // o32 JMP 0000:00012345 under the kept 4 GiB CS limit
        } else {
            const size_t jmp_rm = a.here();
            a.op({0xea}); a.w(0); a.w(0);                   // JMP 0000:rm
            const uint16_t rm = uint16_t(CODE + a.here());
            a.b[jmp_rm + 1] = uint8_t(rm); a.b[jmp_rm + 2] = uint8_t(rm >> 8);
            if (c.ending <= -2) {
                a.op({0xf4});
            } else {
                // Real-mode reloads, then accesses.
                a.op({0xb8, 0x00, 0x01, 0x8e, 0xd8, 0x8e, 0xc0, 0x8e, 0xe0, 0x8e, 0xe8, 0x8e, 0xd0});
                a.op({0xbc, 0x00, 0x08});                   // MOV SP, 0800h (SS.base 1000h)
                if (c.ending == -1) {
                    a.op({0x66, 0xbb}); a.d(0x00200000);     // MOV EBX, 200000h
                    a.op({0x67, 0x66, 0x8b, 0x03});          // MOV EAX, [EBX]
                    a.op({0x26, 0x67, 0x66, 0x89, 0x03});    // MOV ES:[EBX], EAX
                    a.op({0x64, 0x67, 0x66, 0x89, 0x43, 0x04});  // MOV FS:[EBX+4], EAX
                    a.op({0x65, 0x67, 0x66, 0x8b, 0x4b, 0x08});  // MOV ECX, GS:[EBX+8]
                    a.op({0x36, 0x67, 0x66, 0x89, 0x4b, 0x0c});  // MOV SS:[EBX+12], ECX
                    a.op({0xf4});
                } else if (c.ending == 12) {
                    a.op({0xbb, 0xff, 0xff, 0x36, 0x8b, 0x07});  // MOV BX, FFFFh; MOV AX, SS:[BX]
                    a.op({0xf4});
                } else if (c.code_sel == 0x20) {
                    a.op({0x2e, 0x8b, 0x1e, 0xff, 0xff});    // MOV BX, CS:[FFFFh]
                    a.op({0xf4});
                } else {
                    a.op({0x65, 0x8b, 0x06, 0xff, 0xff});    // MOV AX, GS:[FFFFh]
                    a.op({0xf4});
                }
            }
        }
        std::vector<std::pair<uint32_t, uint8_t>> image;
        for (size_t i = 0; i < a.b.size(); ++i) image.emplace_back(CODE + uint32_t(i), a.b[i]);
        for (unsigned n = 0; n < 5; ++n)
            for (unsigned i = 0; i < 8; ++i) image.emplace_back(GDT + 8 * n + i, uint8_t(gdt[n] >> (8 * i)));
        for (unsigned i = 0; i < 6; ++i) image.emplace_back(0x2100 + i, uint8_t((uint64_t(GDT) << 16 | 0x27) >> (8 * i)));
        image.emplace_back(HANDLER, 0xf4);
        for (uint32_t vector : {12u, 13u}) {
            image.emplace_back(vector * 4, uint8_t(HANDLER));
            image.emplace_back(vector * 4 + 1, uint8_t(HANDLER >> 8));
            image.emplace_back(vector * 4 + 2, 0);
            image.emplace_back(vector * 4 + 3, 0);
        }
        for (auto [address, value] : image) {
            bus.ram[address] = rtl.poke(address, value);
            oracle.invalidate(address, 1);
        }
        State state;
        for (int k = 0; k < 6; ++k) state.seg[k] = fes_i386::real_mode_segment(0);
        state.eip = CODE;
        state.gpr[fes_i386::REG_ESP] = 0x0f00;
        state.cr0 = 0x7ffffff0;
        oracle.reset();
        oracle.set_state(state);
        rtl.start(state);
        Mismatches out;
        Outcome outcome;
        const uint64_t cs_rule = summary.cs_rule;
        try {
            const std::vector<Entry> no_divergences;
            outcome = lockstep(oracle, bus, rtl, no_divergences, Fields{}, 64, true, summary, out, CODE + uint32_t(a.b.size()));
        } catch (const std::exception &error) {
            out.add(std::string(c.label) + ".oracle-error:" + error.what(), 0, 1);
            oracle.reset();
        }
        const State s = rtl.state();
        const std::string label = c.label;
        if (c.ending < 0) {
            if (!outcome.halted) out.add(label + ".halt", 1, 0);
            if (outcome.exception >= 0) out.add(label + ".exception", 0xff, uint32_t(outcome.exception));
        } else if (outcome.exception != c.ending) {
            out.add(label + ".exception", uint32_t(c.ending), outcome.exception < 0 ? 0xffu : uint32_t(outcome.exception));
        }
        if (c.far_target_past_real_limit) {
            const uint32_t frame = s.seg[fes_i386::SEG_SS].base + 0x0efa;
            const uint32_t ip = rtl.ram[frame] | uint32_t(rtl.ram[frame + 1]) << 8;
            if ((s.gpr[fes_i386::REG_ESP] & 0xffff) != 0x0efa)
                out.add(label + ".esp", 0x0efa, s.gpr[fes_i386::REG_ESP] & 0xffff);
            if (ip != 0x2345) out.add(label + ".pushed-ip", 0x2345, ip);
        }
        if (c.ending == -3 && s.seg[fes_i386::SEG_ES].selector != 0x10)
            out.add(label + ".es", 0x10, s.seg[fes_i386::SEG_ES].selector);
        if (c.ending == -1)
            for (int k : {fes_i386::SEG_DS, fes_i386::SEG_ES, fes_i386::SEG_FS, fes_i386::SEG_GS, fes_i386::SEG_SS})
                if (s.seg[k].limit != 0xffffffffu || s.seg[k].base != 0x1000) out.add(label + ".unreal." + SEG_NAMES[k], 0xffffffffu, s.seg[k].limit);
        // The 386 rule: the real-mode far jump sets CS's cache, where Bochs
        // kept the 4 GiB code descriptor's (the oracle took the RTL's).
        if (c.ending == -2) {
            const auto &cs = s.seg[fes_i386::SEG_CS];
            if (cs.limit != 0xffff || cs.ar != 0x93 || cs.base != 0) out.add(label + ".cs", 0x93ffff, uint64_t(cs.ar) << 32 | cs.limit);
        }
        if (c.code_sel == 0x20 && summary.cs_rule == cs_rule) out.add(label + ".cs-rule-unused", 1, 0);
        end_run(bus, rtl, outcome.halted, out);
        summary.cycles += rtl.cycles;
        rtl.cycles = 0;
        for (auto [address, value] : image) {
            bus.ram[address] = rtl.poke(address, 0);
            oracle.invalidate(address, 1);
        }
        for (uint32_t address : rtl.written) {
            if (address < RAM_BYTES) bus.ram[address] = rtl.poke(address, 0);
            oracle.invalidate(address, 1);
        }
        rtl.written.clear();
        ++summary.runs;
        if (out.items.empty()) {
            ++summary.passed;
        } else {
            ++summary.failed;
            std::cout << "FAIL unreal:" << label;
            for (const auto &item : out.items) std::cout << ' ' << item;
            std::cout << '\n';
        }
    }
    return 0;
}

// The CR0 the directed 486 cases start from: CD, NW, AM, WP, NE and ET set,
// so that the 486 comparison mask (CR0_486_MASK) sees the same bits as the
// RTL's 386, which reads bits 30-5 as ones (arch_cr0). AM matters only at
// CPL 3 with AC set and WP only with paging on, so a case that needs either
// clear writes CR0 itself, and that write is its probe.
constexpr uint32_t I486_START_CR0 = 0x60050030u;

// One directed 486 case, from 0000:1000 in real mode with SP 0F00h and
// I486_START_CR0, to its HLT or its first delivered exception. image is
// placed first and cleared after. expect_vector, when not -1, is the
// exception the run must end at on both sides. Prints the case's line.
void run_i486_case(fes_i386::Oracle &oracle, OracleBus &bus, Rtl &rtl, Summary &summary, const std::string &label,
                   const std::vector<std::pair<uint32_t, uint8_t>> &image, uint32_t code_end, int expect_vector) {
    // A0000h-BFFFFh is MMIO, as in the random programs, so a case there has
    // each step's reads of it compared (the *-mmio cases). This also clears
    // the MMIO logs, whose steps count from 0 in each case.
    set_window(oracle, bus, rtl, true);
    for (auto [address, value] : image) {
        bus.ram[address] = rtl.poke(address, value);
        oracle.invalidate(address, 1);
    }
    State state;
    for (int k = 0; k < 6; ++k) state.seg[k] = fes_i386::real_mode_segment(0);
    state.eip = 0x1000;
    state.gpr[fes_i386::REG_ESP] = 0x0f00;
    state.cr0 = I486_START_CR0;
    oracle.reset();
    oracle.set_state(state);
    rtl.start(state);
    Mismatches out;
    Outcome outcome;
    try {
        const std::vector<Entry> no_divergences;
        outcome = lockstep(oracle, bus, rtl, no_divergences, Fields{}, 4096, true, summary, out, code_end);
    } catch (const std::exception &error) {
        out.add(std::string("oracle-error:") + error.what(), 0, 1);
        oracle.reset();
    }
    if (out.items.empty() && outcome.limit) out.add("limit", 0, 1);
    if (out.items.empty() && outcome.unbuilt >= 0) out.add("unbuilt", 0, uint32_t(outcome.unbuilt));
    if (out.items.empty() && expect_vector >= 0 && outcome.exception != expect_vector)
        out.add("ending", uint32_t(expect_vector), outcome.exception < 0 ? 0xffu : uint32_t(outcome.exception));
    if (out.items.empty()) end_run(bus, rtl, outcome.halted, out);
    summary.cycles += rtl.cycles;
    rtl.cycles = 0;
    for (auto [address, value] : image) {
        (void)value;
        bus.ram[address] = rtl.poke(address, 0);
        oracle.invalidate(address, 1);
    }
    for (uint32_t address : rtl.written) {
        if (address < RAM_BYTES) bus.ram[address] = rtl.poke(address, 0);
        oracle.invalidate(address, 1);
    }
    rtl.written.clear();
    ++summary.runs;
    ++summary.passed;
    if (out.items.empty()) std::cout << "I486 " << label << " agree\n";
    else std::cout << "I486 " << label << " stop " << out.items.front() << '\n';
}

// The i486 mode, against the level-4 oracle. First the directed 486 cases
// (scripts/fes_i486_cases.py), from stdin, one a line: a label, the address
// of the case's probe (the first instruction that needs a 486; 0 for none)
// and the bytes to place, as address:hex runs. Then the #UD probes a 486
// keeps (ud_probes16(true)), each alone in real mode, labelled ud-<name>,
// which must end at exception 6 on both sides. The RTL is a 386 until the
// 486 identity is built, so a case is not a pass or a fail here: this
// prints, for the runner to hold against its list of expected stops,
//   I486 <label> agree                       the RTL kept step to the end
//   I486 <label> stop @<eip>.<field> <oracle> <rtl>   the first mismatch
// The state comparison uses the 486's CR0 and EFLAGS masks (CR0_486_MASK,
// EFLAGS_486_MASK). The 486 identity has no CR4.
int run_i486_cases(fes_i386::Oracle &oracle, OracleBus &bus, Rtl &rtl, Summary &summary) {
    std::string line;
    while (std::getline(std::cin, line)) {
        std::istringstream words(line);
        std::string label, probe, runs;
        if (!(words >> label >> probe >> runs)) continue;
        std::vector<std::pair<uint32_t, uint8_t>> image;
        uint32_t code_end = 0;
        for (const std::string &run : split(runs, ';')) {
            const size_t colon = run.find(':');
            if (colon == std::string::npos || (run.size() - colon - 1) % 2) throw std::runtime_error("bad image: " + label);
            const uint32_t address = uint32_t(std::stoul(run.substr(0, colon), nullptr, 16));
            const uint32_t length = uint32_t((run.size() - colon - 1) / 2);
            if (address + length > RAM_BYTES) throw std::runtime_error("image outside RAM: " + label);
            for (uint32_t n = 0; n < length; ++n)
                image.emplace_back(address + n, uint8_t(std::stoul(run.substr(colon + 1 + 2 * n, 2), nullptr, 16)));
            if (address == 0x1000) code_end = address + length;
        }
        run_i486_case(oracle, bus, rtl, summary, label, image, code_end, -1);
    }
    // Each probe at 1000h with a HLT after it; vectors 0-31 lead to the HLT at 1800h.
    for (const auto &[name, bytes] : ud_probes16(true)) {
        std::vector<std::pair<uint32_t, uint8_t>> image;
        for (uint32_t vector = 0; vector < 32; ++vector)
            for (uint32_t n = 0; n < 4; ++n) image.emplace_back(vector * 4 + n, n == 0 ? 0x00 : n == 1 ? 0x18 : 0x00);
        image.emplace_back(0x1800, 0xf4);
        for (size_t n = 0; n < bytes.size(); ++n) image.emplace_back(0x1000 + uint32_t(n), bytes[n]);
        image.emplace_back(0x1000 + uint32_t(bytes.size()), 0xf4);
        run_i486_case(oracle, bus, rtl, summary, "ud-" + name, image, 0x1001 + uint32_t(bytes.size()), 6);
    }
    return 0;
}

// The memory system's ports the lockstep does not drive: DMA and FLUSH. Each
// case runs a program from 0000:1000 in real mode with the RTL alone, makes
// its request part way, and checks what the CPU or DDR shows after it.
//   dma-write-data  a loop reading 2000h until it reads 5Ah; DMA writes 5Ah
//                   there once the loop has the line cached: the CPU must see
//                   it and reach its HLT
//   dma-write-code  JMP $ at 1000h, cached in the L1I; DMA writes HLT over the
//                   JMP's opcode: the CPU must refetch it and halt
//   dma-read-store  a store of A5h to 3000h, then JMP $; DMA reads 3000h as
//                   soon as the store retires, with it still in the write
//                   buffer: the read must return A5h
//   flush           a store of 3Ch to 3001h, then JMP $; FLUSH as soon as it
//                   retires: when FLUSH is done DDR must hold it
//   dma-write-* a DMA write of 2 over MOV BL, 1's immediate, at each of a
//                   sweep of cycles, under each profile. Where the write is
//                   done two cycles or more before a run of the MOV retires,
//                   that run must load 2 (the CPU restarts it); where it is
//                   done after, 1. No instruction may run the old byte once
//                   the CPU has taken the write before it (Rtl::stale), and
//                   some write must find the MOV in flight. The programs:
//     ahead         six DIVs, then the MOV and HLT: the front end fetched the
//                   MOV long before, and WB holds a DIV
//     after-branch  a loop of DEC CX; JZ out; JMP back, then the MOV and HLT:
//                   WB is empty while the MOV, the JZ's target, comes in
//     loop-back     the MOV heads a loop whose JMP back lies in the next
//                   line, its target in the upper half of the line before:
//                   on the cycle after the JMP, F1 has loaded the target
//     cold          the MOV and HLT straight after reset
//     stream        after-branch with a write asked for again as each is
//                   done, from the sweep's cycle on: the CPU must still halt
//     uncached      after-branch with an uncached load of A0000h before the
//                   MOV: whatever the CPU restarts, it reads the device once
struct DmaSweep {
    const char *label;
    std::vector<uint8_t> code;  // at 0000:1000
    uint32_t mov;               // MOV BL, 1's address
    uint64_t to, step;          // the write's cycles
    bool stream = false;
    bool window = false;        // A0000h-BFFFFh is MMIO
};

int run_dma_sweeps(Rtl &rtl, Summary &summary) {
    State state;
    for (int k = 0; k < 6; ++k) state.seg[k] = fes_i386::real_mode_segment(0);
    state.eip = 0x1000;
    // XOR DX, DX; MOV AX, 1234h; MOV CX, 3; DIV CX x6; MOV BL, 1; HLT
    std::vector<uint8_t> ahead = {0x31, 0xd2, 0xb8, 0x34, 0x12, 0xb9, 0x03, 0x00};
    for (int n = 0; n < 6; ++n) ahead.insert(ahead.end(), {0xf7, 0xf1});
    ahead.insert(ahead.end(), {0xb3, 0x01, 0xf4});
    // MOV CX, 20; JMP L; NOP x19; L (1018h): MOV BL, 1; DEC CX; JZ M; NOP x3;
    // JMP L (1020h); M: HLT
    std::vector<uint8_t> loop_back = {0xb9, 0x14, 0x00, 0xeb, 0x13};
    loop_back.insert(loop_back.end(), 19, 0x90);
    loop_back.insert(loop_back.end(), {0xb3, 0x01, 0x49, 0x74, 0x05, 0x90, 0x90, 0x90, 0xeb, 0xf6, 0xf4});
    const std::vector<DmaSweep> sweeps = {
        {"ahead", ahead, 0x1014, 200, 2},
        // MOV CX, 20; L: DEC CX; JZ M; JMP L; M: MOV BL, 1; HLT
        {"after-branch", {0xb9, 0x14, 0x00, 0x49, 0x74, 0x02, 0xeb, 0xfb, 0xb3, 0x01, 0xf4}, 0x1008, 600, 1},
        {"stream", {0xb9, 0x14, 0x00, 0x49, 0x74, 0x02, 0xeb, 0xfb, 0xb3, 0x01, 0xf4}, 0x1008, 600, 1, true},
        {"loop-back", loop_back, 0x1018, 600, 1},
        // MOV AX, A000h; MOV DS, AX; MOV CX, 20; L: DEC CX; JZ M; JMP L;
        // M: MOV AL, [0]; MOV BL, 1; HLT
        {"uncached", {0xb8, 0x00, 0xa0, 0x8e, 0xd8, 0xb9, 0x14, 0x00, 0x49, 0x74, 0x02, 0xeb, 0xfb, 0xa0, 0x00, 0x00,
                      0xb3, 0x01, 0xf4}, 0x1010, 600, 1, false, true},
        {"cold", {0xb3, 0x01, 0xf4}, 0x1000, 80, 1},
    };
    for (const DmaSweep &sweep : sweeps) {
        for (int profile = 0; profile < 2; ++profile) {
            std::string detail;
            uint64_t restarted = 0;
            rtl.top.queue16 = profile;
            rtl.set_window(sweep.window);
            for (uint64_t at = 0; at < sweep.to && detail.empty(); at += sweep.step) {
                for (size_t i = 0; i < sweep.code.size(); ++i) rtl.poke(uint32_t(0x1000 + i), sweep.code[i]);
                rtl.start(state);
                const uint64_t restarts = rtl.smc_restarts;
                uint64_t done = ~0ull;
                std::vector<std::pair<uint64_t, uint32_t>> movs;  // each run of the MOV: when it retired, BL
                for (uint64_t n = 0; n < (sweep.stream ? 100000u : 4000u) && !rtl.top.trace_halt; ++n) {
                    if (sweep.stream ? n >= at && !rtl.dma_valid : n == at) {
                        rtl.dma_valid = true;
                        rtl.dma_write = true;
                        rtl.dma_address = sweep.mov + 1;
                        rtl.dma_wdata = 2;
                    }
                    const bool waiting = rtl.dma_valid;
                    const uint32_t current = rtl.top.arch_eip;
                    rtl.clock();
                    if (waiting && !rtl.dma_valid && done == ~0ull) done = n;
                    if (rtl.top.trace_retire && !rtl.top.trace_exception && current == sweep.mov)
                        movs.push_back({n, rtl.state().gpr[fes_i386::REG_EBX] & 0xff});
                }
                restarted += rtl.smc_restarts - restarts;
                for (const auto &[retired, bl] : movs) {
                    const bool ok = done == ~0ull || done > retired ? bl == 1
                                  : done + 2 <= retired              ? bl == 2
                                                                     : bl == 1 || bl == 2;
                    if (!ok) {
                        detail = "at" + std::to_string(at) + ":bl" + hex(bl) + ":done" + std::to_string(done) +
                                 ":retired" + std::to_string(retired);
                        break;
                    }
                }
                if (detail.empty() && (!rtl.top.trace_halt || movs.empty())) detail = "at" + std::to_string(at) + ":no-halt";
                if (detail.empty() && rtl.stale) detail = "at" + std::to_string(at) + ":stale-fetch." + hex(*rtl.stale);
                const auto reads = std::count_if(rtl.mmio_log.begin(), rtl.mmio_log.end(),
                                                 [](const MmioAccess &a) { return !a.write; });
                if (detail.empty() && sweep.window && reads != 1)
                    detail = "at" + std::to_string(at) + ":device-reads" + std::to_string(reads);
                rtl.dma_valid = false;
                for (size_t i = 0; i < sweep.code.size(); ++i) rtl.poke(uint32_t(0x1000 + i), 0);
                for (uint32_t address : rtl.written) rtl.poke(address, 0);
                rtl.written.clear();
            }
            if (detail.empty() && !restarted) detail = "no-restart";
            ++summary.runs;
            summary.cycles += rtl.cycles;
            rtl.cycles = 0;
            if (detail.empty()) {
                ++summary.passed;
            } else {
                ++summary.failed;
                std::cout << "FAIL memory:dma-write-" << sweep.label << (profile ? "-queue16 " : "-coherent ") << detail
                          << " 1 0\n";
            }
        }
    }
    rtl.top.queue16 = 0;
    rtl.set_window(false);
    return 0;
}

// A store of CL, 0-3 NOPs, then a load of the byte it wrote, run twice in a
// LOOP so the second runs from the L1I and stores 1 over the first's 2, after
// 0-15 NOPs that move it in its blocks, from 0000:1000 with the window and
// mixed memory, the RTL alone. The load meets the store in M2's store merge
// and must read what the memory or the device holds there, not the store's
// byte where the memory system drops it or the device answers.
//   fwd-ram       a RAM byte: the store's 1
//   fwd-rom       read-only RAM holding AAh: AAh
//   fwd-hole      a hole: FFh
//   fwd-mmio      a device byte (B8010h): 1 as the device reads it back
//   fwd-mmio-inc  MOV BX, 000Fh; INC BX; MOV ES:[DI], CL; MOV AH, ES:[BX],
//                 DI = 0010h, in the device: the late address gives the load
//                 the two bubbles that put the store in rt_* as it reads
//   fwd-mmio-mov  MOV BX, DI in place of the first two
//   fwd-mmio-near a store of CL to B8010h, then a load of B8014h, which
//                 follows it directly (no byte in common): the device's
//                 read of the byte there
//   fwd-a20       under A20M a store through FFFF:0010h, then a load of
//                 0000:0000h, the same physical byte: 1
//   fwd-no-a20    the same without A20M, two bytes: the load reads AAh
int run_forward_cases(Rtl &rtl, Summary &summary) {
    State state;
    for (int k = 0; k < 6; ++k) state.seg[k] = fes_i386::real_mode_segment(0);
    state.eip = 0x1000;
    struct Case {
        const char *label;
        std::vector<uint8_t> setup, store, load;  // store and load run in the loop
        bool a20m;
        uint32_t at;  // the byte the load reads, physical; AAh before the run
        bool ah;      // the load is into AH, else AL
        int want;     // the byte the load must read; -1: the device's read of the stored byte, -2: of the
                      // byte there before the run
        uint8_t stored;
        uint8_t initial = 0xaa;
    };
    // MOV DX, seg; MOV ES, DX
    auto es = [](uint16_t seg) { return std::vector<uint8_t>{0xba, uint8_t(seg), uint8_t(seg >> 8), 0x8e, 0xc2}; };
    const std::vector<uint8_t> store_cl = {0x26, 0x88, 0x0e, 0x10, 0x00};  // MOV ES:[0010h], CL
    const std::vector<uint8_t> load_al = {0x26, 0xa0, 0x10, 0x00};              // MOV AL, ES:[0010h]
    // MOV DX, B800h; MOV ES, DX; MOV DI, 0010h
    const std::vector<uint8_t> vga = {0xba, 0x00, 0xb8, 0x8e, 0xc2, 0xbf, 0x10, 0x00};
    const std::vector<Case> cases = {
        {"fwd-ram", es(0x2000), store_cl, load_al, false, 0x20010, false, 0x01, 0x01},
        {"fwd-rom", es(0xc000), store_cl, load_al, false, 0xc0010, false, 0xaa, 0x01},
        {"fwd-hole", es(0xc400), store_cl, load_al, false, 0xc4010, false, 0xff, 0x01},
        {"fwd-mmio", es(0xb800), store_cl, load_al, false, 0xb8010, false, -1, 0x01},
        {"fwd-mmio-near", es(0xb800), store_cl, {0x26, 0xa0, 0x14, 0x00}, false, 0xb8014, false, -2, 0x01},
        // MOV BX, 000Fh; INC BX; MOV ES:[DI], CL / MOV AH, ES:[BX]
        {"fwd-mmio-inc", vga, {0xbb, 0x0f, 0x00, 0x43, 0x26, 0x88, 0x0d}, {0x26, 0x8a, 0x27}, false, 0xb8010, true, -1,
         0x01},
        // MOV BX, DI; MOV ES:[DI], CL / MOV AH, ES:[BX]
        {"fwd-mmio-mov", vga, {0x89, 0xfb, 0x26, 0x88, 0x0d}, {0x26, 0x8a, 0x27}, false, 0xb8010, true, -1, 0x01},
        // MOV DX, FFFFh; MOV DS, DX / MOV [0010h], CL / MOV AL, ES:[0000h]
        {"fwd-a20", {0xba, 0xff, 0xff, 0x8e, 0xda}, {0x88, 0x0e, 0x10, 0x00}, {0x26, 0xa0, 0x00, 0x00}, true, 0, false,
         0x01, 0x01, 0xaa},
        {"fwd-no-a20", {0xba, 0xff, 0xff, 0x8e, 0xda}, {0x88, 0x0e, 0x10, 0x00}, {0x26, 0xa0, 0x00, 0x00}, false, 0,
         false, 0xaa, 0x01},
    };
    for (const Case &c : cases) {
        std::string detail;
        for (int align = 0; align < 16 && detail.empty(); ++align)
            for (int nops = 0; nops < 4 && detail.empty(); ++nops) {
                // setup; NOP x align; MOV CX, 2; L: store; NOP x nops; load; LOOP L; HLT
                std::vector<uint8_t> code = c.setup;
                code.insert(code.end(), size_t(align), 0x90);
                code.insert(code.end(), {0xb9, 0x02, 0x00});
                const size_t loop = code.size();
                code.insert(code.end(), c.store.begin(), c.store.end());
                code.insert(code.end(), size_t(nops), 0x90);
                code.insert(code.end(), c.load.begin(), c.load.end());
                code.insert(code.end(), {0xe2, uint8_t(int(loop) - int(code.size() + 2)), 0xf4});
                for (size_t i = 0; i < code.size(); ++i) rtl.poke(uint32_t(0x1000 + i), code[i]);
                rtl.poke(c.at, c.initial);
                rtl.top.a20m = c.a20m;
                rtl.set_window(true);
                rtl.start(state);
                for (int n = 0; n < 4000 && !rtl.top.trace_halt; ++n) rtl.clock();
                const uint32_t eax = rtl.state().gpr[fes_i386::REG_EAX];
                const uint8_t got = uint8_t(c.ah ? eax >> 8 : eax);
                const uint8_t want = c.want == -2 ? device_read(c.at, c.initial)
                                   : c.want < 0 ? device_read(c.at, c.stored) : uint8_t(c.want);
                const std::string where = "align" + std::to_string(align) + ":nops" + std::to_string(nops);
                if (!rtl.top.trace_halt || rtl.top.trace_unimplemented) detail = where + ":no-halt";
                else if (got != want) detail = where + ":" + hex(want) + ":" + hex(got);
                if (detail.empty() && std::string(c.label) == "fwd-a20") {
                    Mismatches memory;
                    rtl.check_memory(memory);
                    if (!memory.items.empty() || rtl.ram[0] != c.stored || rtl.ddr[0] != c.stored)
                        detail = where + ":a20-physical-store:" + hex(rtl.ram[0]) + ":" + hex(rtl.ddr[0]) +
                                 (memory.items.empty() ? "" : ":" + memory.items.front());
                }
                rtl.top.a20m = 0;
                rtl.set_window(false);
                for (size_t i = 0; i < code.size(); ++i) rtl.poke(uint32_t(0x1000 + i), 0);
                rtl.poke(c.at, 0);
                for (uint32_t address : rtl.written) rtl.poke(address, 0);
                rtl.written.clear();
            }
        ++summary.runs;
        summary.cycles += rtl.cycles;
        rtl.cycles = 0;
        if (detail.empty()) {
            ++summary.passed;
        } else {
            ++summary.failed;
            std::cout << "FAIL memory:" << c.label << ' ' << detail << " 1 0\n";
        }
    }

    // Prime line zero, then place the word store and aliased byte load
    // back-to-back so the load reaches M2 while the crossing store commits.
    // The second store byte maps from 100000h to physical zero under A20M.
    State cross = state;
    cross.seg[fes_i386::SEG_DS] = fes_i386::real_mode_segment(0xffff);
    cross.gpr[fes_i386::REG_EDX] = 0xaabb;
    cross.gpr[fes_i386::REG_EDI] = 0x000f;
    const std::vector<uint8_t> crossing = {0x26, 0xa0, 0x00, 0x00,  // MOV AL, ES:[0000h]
                                           0x89, 0x15,              // MOV [DI], DX (FFFFFh across A20M)
                                           0x26, 0xa0, 0x00, 0x00,  // MOV AL, ES:[0000h]
                                           0xf4};
    for (size_t i = 0; i < crossing.size(); ++i) rtl.poke(uint32_t(0x1000 + i), crossing[i]);
    rtl.poke(0, 0x11);
    rtl.top.a20m = 1;
    rtl.set_window(true);
    rtl.start(cross);
    for (int n = 0; n < 4000 && !rtl.top.trace_halt; ++n) rtl.clock();
    const uint8_t got = uint8_t(rtl.state().gpr[fes_i386::REG_EAX]);
    const bool halted = rtl.top.trace_halt;
    Mismatches a20_memory;
    rtl.check_memory(a20_memory);
    const bool passed = halted && !rtl.top.trace_unimplemented && got == 0xaa &&
                        a20_memory.items.empty() && rtl.ram[0] == 0xaa && rtl.ddr[0] == 0xaa &&
                        rtl.ram[0xfffff] == 0xbb && rtl.ddr[0xfffff] == 0xbb;
    ++summary.runs;
    summary.cycles += rtl.cycles;
    rtl.cycles = 0;
    if (passed) ++summary.passed;
    else {
        ++summary.failed;
        std::cout << "FAIL memory:fwd-a20-cross " << (rtl.top.trace_halt ? hex(got) : "no-halt")
                  << " aa " << hex(got) << '\n';
    }
    rtl.top.a20m = 0;
    rtl.set_window(false);
    for (size_t i = 0; i < crossing.size(); ++i) rtl.poke(uint32_t(0x1000 + i), 0);
    for (uint32_t address : rtl.written) rtl.poke(address, 0);
    rtl.written.clear();

    // The same stale-hit window at FFFF0000h, whose second store byte maps
    // to the F0000h reset shadow. The first byte is above the physical range
    // and is dropped; the second is RAM in this test's map.
    State reset_cross = state;
    reset_cross.seg[fes_i386::SEG_DS].base = 0xfffefff0;
    reset_cross.seg[fes_i386::SEG_ES].base = 0x000f0000;
    reset_cross.gpr[fes_i386::REG_EDX] = 0xaabb;
    reset_cross.gpr[fes_i386::REG_EDI] = 0x000f;
    for (size_t i = 0; i < crossing.size(); ++i) rtl.poke(uint32_t(0x1000 + i), crossing[i]);
    rtl.poke(0x000f0000, 0x11);
    rtl.top.a20m = 0;
    rtl.set_window(true);
    rtl.start(reset_cross);
    for (int n = 0; n < 4000 && !rtl.top.trace_halt; ++n) rtl.clock();
    const uint8_t reset_got = uint8_t(rtl.state().gpr[fes_i386::REG_EAX]);
    const bool reset_halted = rtl.top.trace_halt;
    Mismatches reset_memory;
    rtl.check_memory(reset_memory);
    const bool reset_passed = reset_halted && !rtl.top.trace_unimplemented && reset_got == 0xaa &&
                              reset_memory.items.empty() && rtl.ram[0xf0000] == 0xaa && rtl.ddr[0xf0000] == 0xaa;
    ++summary.runs;
    summary.cycles += rtl.cycles;
    rtl.cycles = 0;
    if (reset_passed) ++summary.passed;
    else {
        ++summary.failed;
        std::cout << "FAIL memory:fwd-reset-cross " << (rtl.top.trace_halt ? hex(reset_got) : "no-halt")
                  << " aa " << hex(reset_got) << '\n';
    }
    rtl.set_window(false);
    for (size_t i = 0; i < crossing.size(); ++i) rtl.poke(uint32_t(0x1000 + i), 0);
    rtl.poke(0x000f0000, 0);
    for (uint32_t address : rtl.written) rtl.poke(address, 0);
    rtl.written.clear();
    return 0;
}

int run_memory_cases(Rtl &rtl, Summary &summary) {
    State state;
    for (int k = 0; k < 6; ++k) state.seg[k] = fes_i386::real_mode_segment(0);
    state.eip = 0x1000;
    struct Case {
        const char *label;
        std::vector<uint8_t> code;
    };
    const std::vector<Case> cases = {
        // L: MOV AL, [2000h]; CMP AL, 5Ah; JNE L; HLT
        {"dma-write-data", {0xa0, 0x00, 0x20, 0x3c, 0x5a, 0x75, 0xf9, 0xf4}},
        // L: JMP L
        {"dma-write-code", {0xeb, 0xfe}},
        // MOV BYTE [3000h], A5h; L: JMP L
        {"dma-read-store", {0xc6, 0x06, 0x00, 0x30, 0xa5, 0xeb, 0xfe}},
        // MOV BYTE [3001h], 3Ch; L: JMP L
        {"flush", {0xc6, 0x06, 0x01, 0x30, 0x3c, 0xeb, 0xfe}},
    };
    for (const Case &c : cases) {
        for (size_t i = 0; i < c.code.size(); ++i) rtl.poke(uint32_t(0x1000 + i), c.code[i]);
        rtl.poke(0x2000, 0);
        rtl.start(state);
        const std::string label = c.label;
        bool ok = false;
        uint64_t asked = 0;
        std::string detail;
        for (int n = 0; n < 20000 && !ok; ++n) {
            rtl.clock();
            if (label == "dma-write-data" || label == "dma-write-code") {
                // Once the loop has run a while (its lines are cached), the DMA write.
                if (n == 2000) {
                    rtl.dma_valid = true;
                    rtl.dma_write = true;
                    rtl.dma_address = label == "dma-write-data" ? 0x2000 : 0x1000;
                    rtl.dma_wdata = label == "dma-write-data" ? 0x5a : 0xf4;
                }
                ok = n > 2000 && rtl.top.trace_halt && !rtl.top.trace_unimplemented;
            } else if (!asked && rtl.top.trace_retire) {
                // The store's instruction has just retired.
                asked = 1;
                if (label == "dma-read-store") {
                    rtl.dma_valid = true;
                    rtl.dma_write = false;
                    rtl.dma_address = 0x3000;
                } else {
                    rtl.flush = true;
                }
            } else if (asked && label == "dma-read-store" && !rtl.dma_valid) {
                ok = rtl.dma_result == 0xa5;
                detail = hex(rtl.dma_result);
                break;
            } else if (asked && label == "flush" && !rtl.flush) {
                ok = rtl.ddr[0x3001] == 0x3c;
                detail = hex(rtl.ddr[0x3001]);
                break;
            }
        }
        if (ok && rtl.stale) {
            ok = false;
            detail = "stale-fetch." + hex(*rtl.stale);
        }
        ++summary.runs;
        summary.cycles += rtl.cycles;
        rtl.cycles = 0;
        if (ok) {
            ++summary.passed;
        } else {
            ++summary.failed;
            std::cout << "FAIL memory:" << label << ' ' << (detail.empty() ? "no-halt" : "value") << " 1 "
                      << (detail.empty() ? "0" : detail) << '\n';
        }
        rtl.dma_valid = rtl.flush = false;
        for (size_t i = 0; i < c.code.size(); ++i) rtl.poke(uint32_t(0x1000 + i), 0);
        for (uint32_t address : {0x2000u, 0x3000u, 0x3001u}) rtl.poke(address, 0);
        for (uint32_t address : rtl.written) rtl.poke(address, 0);
        rtl.written.clear();
    }
    run_forward_cases(rtl, summary);
    return run_dma_sweeps(rtl, summary);
}

// An encoding the 386 rejects that the oracle cannot step: the RTL alone
// must raise #UD from state, deliver it through the vector table with the
// instruction's IP pushed and halt in the handler, with nothing of it
// retired. oracle_runs: Bochs at CPU level 3 runs it (a [[lockstep]]
// divergence in divergences.toml), so its decode must not call it #UD, or
// the entry no longer matches. Else Bochs's step cannot run it at all (0F 38
// and 0F 3A, whose three-byte tables it lacks below CPU level 6).
void run_ud_alone(fes_i386::Oracle &oracle, OracleBus &bus, Rtl &rtl, Summary &summary, const std::string &hex_bytes,
                  const std::vector<uint8_t> &code, const State &state, bool oracle_runs) {
    const std::string label = "ud-rtl:" + hex_bytes;
    Mismatches out;
    const fes_i386::Decoded decoded = oracle.decode(code.data(), unsigned(code.size()), false);
    if (oracle_runs && (!decoded.complete || decoded.undefined)) out.add(label + ".oracle-runs", 1, 0);
    const uint32_t code_base = state.seg[fes_i386::SEG_CS].base + state.eip;
    std::vector<std::pair<uint32_t, uint8_t>> image;
    for (size_t i = 0; i < code.size(); ++i) image.emplace_back(code_base + uint32_t(i), code[i]);
    image.emplace_back(HANDLER, 0xf4);
    image.emplace_back(6 * 4, uint8_t(HANDLER));
    image.emplace_back(6 * 4 + 1, uint8_t(HANDLER >> 8));
    for (auto [address, value] : image) {
        bus.ram[address] = rtl.poke(address, value);
        oracle.invalidate(address, 1);
    }
    rtl.start(state);
    Rtl::Event event = rtl.next();
    if (event != Rtl::Event::Retired || !rtl.top.trace_exception || rtl.top.trace_vector != 6)
        out.add(label + ".first-event", 6,
                event != Rtl::Event::Retired ? 0x100u + unsigned(event) : rtl.top.trace_exception ? rtl.top.trace_vector : 0xffu);
    for (int n = 0; n < 4 && !rtl.stopped() && event == Rtl::Event::Retired; ++n) event = rtl.next();
    if (!rtl.stopped() || !rtl.top.trace_halt) out.add(label + ".halt", 1, 0);
    const uint32_t sp = (state.gpr[fes_i386::REG_ESP] - 6) & 0xffff;
    const uint32_t frame = state.seg[fes_i386::SEG_SS].base + sp;
    const uint32_t ip = rtl.ram[frame] | uint32_t(rtl.ram[frame + 1]) << 8;
    if (ip != (state.eip & 0xffff)) out.add(label + ".pushed-ip", state.eip & 0xffff, ip);
    if ((rtl.state().gpr[fes_i386::REG_ESP] & 0xffff) != sp) out.add(label + ".esp", sp, rtl.state().gpr[fes_i386::REG_ESP] & 0xffff);
    end_run(bus, rtl, true, out);
    summary.cycles += rtl.cycles;
    rtl.cycles = 0;
    for (auto [address, value] : image) {
        bus.ram[address] = rtl.poke(address, 0);
        oracle.invalidate(address, 1);
    }
    for (uint32_t address : rtl.written) {
        if (address < RAM_BYTES) bus.ram[address] = rtl.poke(address, 0);
        oracle.invalidate(address, 1);
    }
    rtl.written.clear();
    ++summary.runs;
    if (out.items.empty()) {
        ++summary.passed;
    } else {
        ++summary.failed;
        std::cout << "FAIL " << label;
        for (const auto &item : out.items) std::cout << ' ' << item;
        std::cout << '\n';
    }
}

// The encodings the runner lists outside SCOPE, one per line as hex bytes
// and what the 386 does with them (#1701). "ud": the 386's decoder rejects
// the encoding, so it must raise #UD in lockstep with the oracle, in real
// mode from 1000:0100, with nothing of it retired, and its delivery through
// the vector table must push its IP; "ud-rtl" and "ud-rtl-runs" the same,
// the RTL alone, where the oracle cannot step it or runs it (run_ud_alone).
// "stop": the 386 defines it but this
// build does not run it, so it must stop the CPU with FAULT_UNIMPLEMENTED
// before anything retires (the RTL alone), and no check passes over it.
int run_unbuilt(fes_i386::Oracle &oracle, OracleBus &bus, Rtl &rtl, const std::vector<Entry> &entries,
                Summary &summary) {
    State state;
    for (int k = 0; k < 6; ++k) state.seg[k] = fes_i386::real_mode_segment(0x1000);
    state.eip = 0x100;
    state.gpr[fes_i386::REG_ESP] = 0x0f00;
    const uint32_t base = state.seg[fes_i386::SEG_CS].base + state.eip;
    std::string line;
    while (std::getline(std::cin, line)) {
        if (line.empty()) continue;
        std::istringstream fields(line);
        std::string hex_bytes, kind;
        fields >> hex_bytes >> kind;
        std::vector<uint8_t> code;
        for (size_t i = 0; i + 1 < hex_bytes.size(); i += 2)
            code.push_back(uint8_t(std::stoul(hex_bytes.substr(i, 2), nullptr, 16)));
        code.resize(16, 0);
        code.push_back(0xf4);
        if (kind == "ud") {
            run_fault_case(oracle, bus, rtl, entries, summary, "ud:" + hex_bytes, code, state, false, 0, nullptr, 6,
                           false, UINT32_MAX, UINT32_MAX, -1, 4);
            continue;
        }
        if (kind == "ud-rtl" || kind == "ud-rtl-runs") {
            run_ud_alone(oracle, bus, rtl, summary, hex_bytes, code, state, kind == "ud-rtl-runs");
            continue;
        }
        if (kind != "stop") throw std::runtime_error("unbuilt: unknown kind " + kind);
        for (size_t i = 0; i < code.size(); ++i) rtl.poke(base + i, code[i]);
        rtl.start(state);
        const Rtl::Event event = rtl.next();
        ++summary.runs;
        summary.cycles += rtl.cycles;
        rtl.cycles = 0;
        if (event == Rtl::Event::Unimplemented) {
            ++summary.passed;
        } else {
            ++summary.failed;
            std::cout << "FAIL unbuilt:" << hex_bytes << ' '
                      << (event != Rtl::Event::Retired ? "timeout" : rtl.top.trace_exception ? "exception" : "retired")
                      << " 1 0\n";
        }
        for (size_t i = 0; i < code.size(); ++i) rtl.poke(base + i, 0);
    }
    return 0;
}

uint64_t env(const char *name, uint64_t fallback) {
    const char *value = std::getenv(name);
    return value ? std::strtoull(value, nullptr, 0) : fallback;
}

// ---- Governor -------------------------------------------------------------------------
// The governor bench (scripts/pc386_governor_bench.py in fes-pc): the RTL alone runs
// the flat program FES_I386_PROGRAM at 0000:1000h in real mode, under the
// governor settings main set, with A0000h-BFFFFh uncached MMIO as the
// machine's VGA memory is and E0000h-EFFFFh as its EMS frame is, until it
// halts with IF clear. Every OUT to
// ports 80h-8Fh prints, with the cycle the access completed and the reference
// clocks the governor had charged before that OUT (trace_gov_charge, summed
// two cycles later, so it holds every instruction before the OUT and not
// the OUT itself):
//   MARK <port> <value> <cycle> <charged>
// With FES_I386_IRQ_PERIOD set, once the program marks 40h on port 80h it
// raises INTR (vector 20h) that many cycles after that mark, and after each
// handler's mark on port 81h, until it marks port 8Fh (so the first one
// waits out the debt the program's earlier loops left), and prints each:
//   IRQ <cycle>
// Last, the GPRs, EFLAGS and EIP it halted with, and the run:
//   STATE <eax> <ecx> <edx> <ebx> <esp> <ebp> <esi> <edi> <eflags> <eip>
//   GOVERNOR cycles=<n> retired=<n> halted=<0|1> debt_max=<n> hold_cycles=<n> charged=<n>
void run_governor(Rtl &rtl, Summary &summary) {
    const char *path = std::getenv("FES_I386_PROGRAM");
    if (!path) throw std::runtime_error("governor: FES_I386_PROGRAM names the program");
    std::ifstream file(path, std::ios::binary);
    const std::vector<uint8_t> program{std::istreambuf_iterator<char>(file), std::istreambuf_iterator<char>()};
    if (program.empty() || program.size() > 0x6000) throw std::runtime_error("governor: no program, or too long");
    rtl.set_window(true);
    // And the EMS frame (E0000h-EFFFFh) MMIO, as pc386 maps it when the board
    // is fitted: MMIO that is not VGA memory, which local-bus video leaves on
    // the ISA charge.
    for (int slot = 16; slot < 20; ++slot) rtl.top.attr_upper |= uint64_t(2) << (2 * slot);
    rtl.ems_frame = true;
    constexpr uint32_t ORIGIN = 0x1000;
    for (uint32_t i = 0; i < program.size(); ++i) rtl.poke(ORIGIN + i, program[i]);
    State state;
    for (int n = 0; n < 6; ++n) state.seg[n] = fes_i386::real_mode_segment(0);
    state.eip = ORIGIN;
    rtl.start(state);

    const uint64_t limit = env("FES_I386_CYCLE_LIMIT", 400000000);
    const uint64_t period = env("FES_I386_IRQ_PERIOD", 0);
    struct Mark {
        uint16_t port;
        uint32_t value;
        uint64_t cycle;
    };
    std::deque<Mark> marks;
    uint64_t cycle = 0, charged = 0, retired = 0, hold_cycles = 0, halted_for = 0, next_irq = 0;
    unsigned debt_max = 0;
    bool armed = false, done = false, handled = true;
    size_t seen = 0;
    while (cycle < limit) {
        if (armed && !done && handled && period && cycle >= next_irq) {
            rtl.pic.intr = true;
            rtl.pic.vector = 0x20;
            handled = false;
            std::printf("IRQ %llu\n", (unsigned long long)cycle);
        }
        rtl.clock();
        charged += rtl.top.trace_gov_charge;
        debt_max = std::max(debt_max, unsigned(rtl.top.trace_gov_debt));
        hold_cycles += rtl.top.trace_gov_hold;
        retired += rtl.top.trace_retire;
        for (; seen < rtl.io.log.size(); ++seen) {
            const IoAccess &access = rtl.io.log[seen];
            if (!access.write || access.port < 0x80 || access.port > 0x8f) continue;
            marks.push_back({access.port, access.data, cycle});
            if (access.port == 0x80 && access.data == 0x40) {
                armed = true;
                next_irq = cycle + period;
            }
            if (access.port == 0x81) {
                handled = true;
                next_irq = cycle + period;
            }
            if (access.port == 0x8f) done = true;
        }
        while (!marks.empty() && cycle >= marks.front().cycle + 2) {
            const Mark &m = marks.front();
            std::printf("MARK %02x %u %llu %llu\n", m.port, m.value, (unsigned long long)m.cycle,
                        (unsigned long long)charged);
            marks.pop_front();
        }
        halted_for = rtl.top.trace_halt ? halted_for + 1 : 0;
        if (halted_for > 1000 && marks.empty()) break;
        ++cycle;
    }
    const bool halted = rtl.top.trace_halt && !rtl.top.trace_unimplemented;
    const State s = rtl.state();
    std::printf("STATE");
    for (uint32_t r : s.gpr) std::printf(" %08x", r);
    std::printf(" %08x %08x\n", s.eflags, s.eip);
    ++summary.runs;
    if (halted && done) ++summary.passed;
    else ++summary.failed;
    std::printf("GOVERNOR cycles=%llu retired=%llu halted=%d debt_max=%u hold_cycles=%llu charged=%llu\n",
                (unsigned long long)cycle, (unsigned long long)retired, int(halted && done), debt_max,
                (unsigned long long)hold_cycles, (unsigned long long)charged);
}

}  // namespace

int main(int argc, char **argv) {
    Verilated::commandArgs(argc, argv);
    std::ios::sync_with_stdio(false);
    const std::string mode = std::getenv("FES_I386_MODE") ? std::getenv("FES_I386_MODE") : "corpus";
    const auto watchdog_selftest = [] {
        RepProgress progress{3};
        NoProgressWatchdog stall(GOVERNED_EVENT_CYCLES, progress.remaining);
        // No architectural progress must still exhaust the original bound.
        for (int n = 0; n < GOVERNED_EVENT_CYCLES; ++n) {
            if (stall.expired()) return false;
            stall.tick(progress.observe(3));
        }
        if (!stall.expired() || stall.total != GOVERNED_EVENT_CYCLES) return false;
        if (!progress.observe(2) || progress.observe(2) || !progress.observe(1)) return false;
        if (progress.observe(3) || progress.valid || progress.observe(0)) return false;
        RepProgress jump{3};
        if (jump.observe(1) || jump.valid || jump.observe(2)) return false;
        NoProgressWatchdog total(3, 1);
        for (int n = 0; n < 6; ++n) {
            if (total.expired()) return false;
            total.tick(true);
        }
        return total.expired();
    };
    if (mode == "rep-watchdog-selftest") {
        if (!watchdog_selftest()) return 1;
        std::puts("PASS REP watchdog no-progress and total bounds, strict decrement");
        return 0;
    }
    if (mode == "paging" && !watchdog_selftest()) return 1;
    mixed = mode == "random" || mode == "memory";
    const uint64_t seed = env("FES_I386_SEED", 1);

    OracleBus bus;
    std::unique_ptr<fes_i386::Oracle> oracle = fes_i386::make_oracle(bus);
    i486 = oracle->name() == "bochs-level4";
    if (i486 ? mode != "i486" && mode != "random" : mode == "i486")
        throw std::runtime_error(i486 ? "the level-4 oracle runs only FES_I386_MODE=i486 and random"
                                      : "FES_I386_MODE=i486 needs the level-4 oracle");
    if (const char *x87 = std::getenv("FES_I386_X87")) {
        if (std::string(x87) != "387" && std::string(x87) != "none")
            throw std::runtime_error("FES_I386_X87 is 387 or none");
        x87_fitted = std::string(x87) == "387";
    }
    // The directed no-387 cases check the empty socket; with the 387 fitted
    // each would stop at its first ESC.
    if (x87_fitted && mode == "no387") throw std::runtime_error("FES_I386_MODE=no387 does not run with FES_I386_X87=387");
    oracle->set_at_coprocessor(x87_fitted);
    VerilatedContext context;
    Rtl rtl(context);
    // The governor's settings, which every reset samples: the preset, its
    // frequency (100 kHz units, 0 the preset's) and turbo; max (0) when unset.
    rtl.top.gov_preset = uint8_t(env("FES_I386_PRESET", 0));
    rtl.top.gov_frequency = uint16_t(env("FES_I386_FREQUENCY", 0));
    rtl.top.gov_turbo = uint8_t(env("FES_I386_TURBO", 0));
    if (rtl.top.gov_preset) rtl.event_cycles = GOVERNED_EVENT_CYCLES;
    rtl.length = [&](uint32_t linear) {
        uint8_t bytes[15];
        for (uint32_t n = 0; n < 15; ++n) bytes[n] = linear + n < RAM_BYTES ? rtl.ram[linear + n] : 0xff;
        const fes_i386::Decoded decoded = oracle->decode(bytes, 15, rtl.state().seg[fes_i386::SEG_CS].ar & 0x4000);
        return decoded.complete ? unsigned(decoded.length) : 15u;
    };
    std::mt19937_64 latency_random(seed * 7919 + 17);
    const bool latency = env("FES_I386_LATENCY", 1);
    if (latency) rtl.port.random = rtl.inta.random = rtl.mmio.random = &latency_random;
    rtl.port0.fixed = !latency;

    Summary summary;
    const std::vector<Entry> entries = load_entries(std::getenv("FES_I386_DIVERGENCES"));
    if (mode == "reset-store") {
        ++summary.runs;
        if (reset_store_regression(rtl)) {
            ++summary.passed;
        } else {
            ++summary.failed;
            std::cout << "FAIL reset-store reset-edge-write 0 1\n";
        }
    } else if (mode == "self-store") {
        run_rep_self_store_cases(*oracle, bus, rtl, entries, summary);
    } else if (mode == "directed") {
        run_fault_regressions(*oracle, bus, rtl, entries, summary);
        run_rep_self_store_cases(*oracle, bus, rtl, entries, summary);
        run_smc_cases(*oracle, bus, rtl, entries, summary);
        run_btb_cases(*oracle, bus, rtl, entries, summary);
        run_ras_cases(*oracle, bus, rtl, entries, summary);
        run_ind_cases(*oracle, bus, rtl, entries, summary);
        run_stld_cases(*oracle, bus, rtl, entries, summary);
        run_ealu_cases(*oracle, bus, rtl, entries, summary);
        run_ldfwd_cases(*oracle, bus, rtl, entries, summary);
    } else if (mode == "unreal") {
        run_unreal_cases(*oracle, bus, rtl, entries, summary);
    } else if (mode == "pmode") {
        run_pmode_cases(*oracle, bus, rtl, entries, summary);
    } else if (mode == "paging") {
        run_paging_cases(*oracle, bus, rtl, entries, summary);
    } else if (mode == "no387") {
        run_no387_cases(*oracle, bus, rtl, entries, summary);
    } else if (mode == "x87") {
        run_x87_cases(*oracle, bus, rtl, entries, summary);
    } else if (mode == "x87bcd") {
        run_x87_bcd_cases(*oracle, bus, rtl, entries, summary);
    } else if (mode == "x87trans") {
        // The bound has no default: unset, a value compare fails.
        if (const char *text = std::getenv("FES_I386_TRANS_ULP_ORACLE")) {
            char *end = nullptr;
            const unsigned long long value = std::strtoull(text, &end, 10);
            if (!*text || *end) throw std::runtime_error("FES_I386_TRANS_ULP_ORACLE is a decimal count of representable values");
            trans_rule.bound = uint64_t(value);
        }
        run_x87_trans_cases(*oracle, bus, rtl, entries, summary);
    } else if (mode == "test386") {
        return run_test386(*oracle, rtl);
    } else if (mode == "unbuilt") {
        run_unbuilt(*oracle, bus, rtl, entries, summary);
    } else if (mode == "i486") {
        run_i486_cases(*oracle, bus, rtl, summary);
    } else if (mode == "memory") {
        run_memory_cases(rtl, summary);
    } else if (mode == "governor") {
        run_governor(rtl, summary);
    } else if (mode == "random") {
        run_random(*oracle, bus, rtl, entries, summary, seed, env("FES_I386_PROGRAMS", 1000),
                   env("FES_I386_RETIRE_LIMIT", 2000), env("FES_I386_FIRST", 0));
    } else {
        // The corpus is a 386EX's, with its prefetch queue: queue16.
        rtl.top.queue16 = 1;
        run_corpus(*oracle, bus, rtl, entries, summary);
    }

    auto histogram = [](const std::map<uint64_t, uint64_t> &map) {
        std::string text;
        for (auto &[gap, count] : map)
            text += (text.empty() ? "" : ", ") + std::string("\"") + std::to_string(gap) + "\": " + std::to_string(count);
        return "{" + text + "}";
    };
    std::string vectors, divergences;
    for (auto &[vector, count] : summary.fault_vectors)
        vectors += (vectors.empty() ? "" : ", ") + std::string("\"") + std::to_string(vector) + "\": " + std::to_string(count);
    for (auto &[id, count] : summary.divergences)
        divergences += (divergences.empty() ? "" : ", ") + std::string("\"") + id + "\": " + std::to_string(count);
    auto counts = [](const std::map<int, uint64_t> &map) {
        std::string text;
        for (auto &[key, count] : map)
            text += (text.empty() ? "" : ", ") + std::string("\"") + std::to_string(key) + "\": " + std::to_string(count);
        return text;
    };
    const std::string pm_deliveries = counts(summary.pm_deliveries), unbuilt = counts(summary.unbuilt);
    auto named = [](const std::map<std::string, uint64_t> &map) {
        std::string text;
        for (auto &[kind, count] : map)
            text += (text.empty() ? "" : ", ") + std::string("\"") + kind + "\": " + std::to_string(count);
        return text;
    };
    const std::string pm_kinds = named(summary.pm_kinds), cs_limit = named(summary.cs_limit);
    // The transcendental rule's counts, per form: every distance is in its
    // histogram once.
    std::string trans = std::string("{\"bound\": ") + (trans_rule.bound ? std::to_string(*trans_rule.bound) : "null")
                        + ", \"selftests\": " + std::to_string(trans_rule.selftests)
                        + ", \"open_cases\": " + std::to_string(trans_rule.open_cases)
                        + ", \"open_run\": " + (trans_rule.open_run ? "true" : "false") + ", \"forms\": {";
    for (unsigned form = 0; form < TRANS_FORMS; ++form) {
        const TransTally &tally = trans_rule.tally[form];
        auto distances = [](const std::map<u128, uint64_t> &map) {
            std::string text;
            for (auto &[distance, count] : map)
                text += (text.empty() ? "" : ", ") + std::string("\"") + dec(distance) + "\": " + std::to_string(count);
            return "{" + text + "}";
        };
        trans += std::string(form ? ", " : "") + "\"" + TRANS_NAME[form] + "\": {\"executed\": " + std::to_string(tally.executed)
                 + ", \"values\": " + std::to_string(tally.values) + ", \"unchecked\": " + std::to_string(tally.unchecked)
                 + ", \"resyncs\": " + std::to_string(tally.resyncs) + ", \"resync_values\": " + std::to_string(tally.resync_values)
                 + ", \"c1_differs\": " + std::to_string(tally.c1_differs) + ", \"not_built\": " + std::to_string(tally.not_built)
                 + ", \"worst\": " + dec(tally.worst) + ", \"worst_unchecked\": " + dec(tally.worst_unchecked)
                 + ", \"histogram\": " + distances(tally.histogram)
                 + ", \"histogram_unchecked\": " + distances(tally.histogram_unchecked) + "}";
    }
    trans += "}}";
    // The 486 forms, against the level-4 oracle only: the level-3 summary
    // line is as it was.
    const std::string i486_forms = i486 ? ", \"i486_forms\": {" + named(summary.i486_forms) + "}" : "";
    // The FAIL lines go through std::cout, unsynced with stdio: flush them
    // first, so the summary line is whole after them.
    std::cout.flush();
    rtl.tally_x87_backend();
    std::printf("{\"mode\": \"%s\", \"seed\": %llu, \"latency\": %s, \"runs\": %llu, \"passed\": %llu, \"failed\": %llu, "
                "\"retirements\": %llu, \"cycles\": %llu, \"halts\": %llu, \"interrupts\": %llu, \"faults\": %llu, \"fault_vectors\": {%s}, "
                "\"shutdowns\": %llu, \"nested\": %llu, "
                "\"retire_limits\": %llu, \"load_wait_cycles\": %llu, \"io_accesses\": %llu, "
                "\"external_interrupts\": %llu, \"nmis\": %llu, \"rep_interrupts\": %llu, \"vector_moved_stops\": %llu, "
                "\"divergence_retirements\": {%s}, "
                "\"trace_hash\": \"%016llx\", "
                "\"gaps\": {\"sequential\": %s, \"prefixed\": %s, \"lea\": %s, \"selector\": %s, "
                "\"after_taken\": %s, \"after_not_taken\": %s, \"shift_consumer\": %s, \"after_shift\": %s, "
                "\"store_load\": %s, \"store_other\": %s, \"after_store\": %s, \"address\": %s, \"after_segment\": %s, \"after_stack\": %s, \"stack_stack\": %s, "
                "\"several\": %s, \"after_string\": %s, \"after_io\": %s, \"memory\": %s, \"smc\": %s, \"fetch\": %s}, "
                "\"mmio_accesses\": %llu, \"mmio_runs\": %llu, \"replays\": %llu, \"smc_restarts\": %llu, "
                "\"window_code_stops\": %llu, \"code_store_stops\": %llu, \"stray_stops\": %llu, "
                "\"port0_reads\": %llu, \"port0_writes\": %llu, "
                "\"pm_retirements\": %llu, \"cs_rule\": %llu, \"ss_error_rule\": %llu, \"fetch_rule\": %llu, "
                "\"iret_save_rule\": %llu, \"pm_deliveries\": {%s}, "
                "\"unbuilt_stops\": {%s}, \"pm_kinds\": {%s}, \"cs_limit\": {%s}, "
                "\"no387_rule\": %llu, \"no387_skips\": %llu, \"x87_compared\": %llu, "
                "\"x87_bcd_forms\": {\"fbld\": %llu, \"fbstp\": %llu, \"not_built\": %llu}, "
                "\"x87_trans\": %s, "
                "\"dr6_rule\": %llu, \"db_rf_rule\": %llu, \"x87_probe_rule\": %llu, \"x87_fault_rule\": %llu, \"x87_partial_rule\": %llu, \"x87_ad_rule\": %llu, "
                "\"debug_kinds\": {%s}, \"x87_backend_offered\": [%llu, %llu, %llu, %llu, %llu, %llu, %llu, %llu], \"x87_backend_taken\": [%llu, %llu, %llu, %llu, %llu, %llu, %llu, %llu]%s}\n",
                mode.c_str(), (unsigned long long)seed, latency ? "true" : "false",
                (unsigned long long)summary.runs, (unsigned long long)summary.passed,
                (unsigned long long)summary.failed, (unsigned long long)summary.retirements,
                (unsigned long long)summary.cycles, (unsigned long long)summary.halts,
                (unsigned long long)summary.interrupts,
                (unsigned long long)summary.faults, vectors.c_str(), (unsigned long long)summary.shutdowns,
                (unsigned long long)summary.nested,
                (unsigned long long)summary.limits,
                (unsigned long long)summary.load_waits,
                (unsigned long long)summary.io_accesses, (unsigned long long)summary.external_interrupts,
                (unsigned long long)summary.nmis, (unsigned long long)summary.rep_interrupts,
                (unsigned long long)summary.vector_moved, divergences.c_str(),
                (unsigned long long)summary.trace_hash, histogram(summary.gap_sequential).c_str(),
                histogram(summary.gap_prefixed).c_str(), histogram(summary.gap_lea).c_str(),
                histogram(summary.gap_selector).c_str(), histogram(summary.gap_after_taken).c_str(),
                histogram(summary.gap_after_not_taken).c_str(), histogram(summary.gap_shift_consumer).c_str(),
                histogram(summary.gap_after_shift).c_str(), histogram(summary.gap_store_load).c_str(),
                histogram(summary.gap_store_other).c_str(),
                histogram(summary.gap_after_store).c_str(), histogram(summary.gap_address).c_str(),
                histogram(summary.gap_after_segment).c_str(), histogram(summary.gap_after_stack).c_str(),
                histogram(summary.gap_stack_stack).c_str(), histogram(summary.gap_several).c_str(),
                histogram(summary.gap_after_string).c_str(), histogram(summary.gap_after_io).c_str(),
                histogram(summary.gap_memory).c_str(), histogram(summary.gap_smc).c_str(),
                histogram(summary.gap_fetch).c_str(), (unsigned long long)summary.mmio_accesses, (unsigned long long)summary.mmio_runs,
                (unsigned long long)rtl.replays, (unsigned long long)rtl.smc_restarts,
                (unsigned long long)summary.window_code, (unsigned long long)summary.code_stores,
                (unsigned long long)summary.stray,
                (unsigned long long)rtl.port0.beats_read,
                (unsigned long long)rtl.port0.beats_written,
                (unsigned long long)summary.pm_retirements, (unsigned long long)summary.cs_rule,
                (unsigned long long)summary.ss_error_rule, (unsigned long long)summary.fetch_rule,
                (unsigned long long)summary.iret_save_rule, pm_deliveries.c_str(),
                unbuilt.c_str(), pm_kinds.c_str(), cs_limit.c_str(),
                (unsigned long long)summary.no387_rule,
                (unsigned long long)summary.no387_skips, (unsigned long long)summary.x87_compared,
                (unsigned long long)summary.x87_fbld, (unsigned long long)summary.x87_fbstp,
                (unsigned long long)summary.x87_bcd_not_built, trans.c_str(),
                (unsigned long long)summary.dr6_rule,
                (unsigned long long)summary.db_rf_rule, (unsigned long long)summary.x87_probe_rule,
                (unsigned long long)summary.x87_fault_rule, (unsigned long long)summary.x87_partial_rule,
                (unsigned long long)summary.x87_ad_rule,
                named(summary.debug_kinds).c_str(),
                (unsigned long long)x87_backend_offered[0],
                (unsigned long long)x87_backend_offered[1],
                (unsigned long long)x87_backend_offered[2],
                (unsigned long long)x87_backend_offered[3],
                (unsigned long long)x87_backend_offered[4],
                (unsigned long long)x87_backend_offered[5],
                (unsigned long long)x87_backend_offered[6],
                (unsigned long long)x87_backend_offered[7],
                (unsigned long long)x87_backend_taken[0],
                (unsigned long long)x87_backend_taken[1],
                (unsigned long long)x87_backend_taken[2],
                (unsigned long long)x87_backend_taken[3],
                (unsigned long long)x87_backend_taken[4],
                (unsigned long long)x87_backend_taken[5],
                (unsigned long long)x87_backend_taken[6],
                (unsigned long long)x87_backend_taken[7], i486_forms.c_str());
    return summary.failed ? 1 : 0;
}

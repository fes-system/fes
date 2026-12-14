// SPDX-License-Identifier: GPL-3.0-or-later
// fes.mister-shell 1.2 PLL switch bench (sim.py --pll).
#include "Vpll_switch_bench.h"
#include "Vpll_switch_bench___024root.h"
#include "verilated.h"
#include <cstdint>
#include <cstdio>
#include <cstdlib>

static Vpll_switch_bench* top;
static long cycles;
static const uint32_t NTSC = 2537933971u, PAL = 2201376898u;

static void fail(const char* what) {
    std::printf("MiSTer shell PLL bench: FAIL at cycle %ld: %s\n", cycles, what);
    std::exit(1);
}

// Every core clock comes from the selected setting's IOPLL, or is held low by its gate.
static void check_clocks() {
    top->eval();
    if (top->gated ? top->outclk != 0 : top->outclk != (top->select == 0 ? 7 : 0))
        fail("a core clock is not the selected setting's");
    if (top->gated && top->locked) fail("a clock was gated while locked");
}

// The switch moves only well inside a lock drop: locked low for at least
// four clocks on each side of any change of select.
static int unlocked_for, last_select = 0, since_switch = 100;
static bool gated_before;
static void tick() {
    gated_before = top->gated;
    top->clk = 0; top->eval();
    top->clk = 1; top->eval();
    ++cycles;
    ++since_switch;
    check_clocks();
    if (top->select != last_select) {
        if (top->locked || unlocked_for < 4) fail("select moved outside a lock drop");
        if (!gated_before) fail("select moved while the clocks ran");
        last_select = top->select;
        since_switch = 0;
    }
    unlocked_for = top->locked ? 0 : unlocked_for + 1;
    if (top->locked && since_switch < 4) fail("locked rose straight after the switch moved");
}

// One upstream mgmt write: held until waitrequest is low on a clock edge.
// Returns the cycles waitrequest held it.
static int write(int address, uint32_t data) {
    top->mgmt_address = address; top->mgmt_writedata = data; top->mgmt_write = 1;
    int held = 0;
    top->eval();
    while (top->mgmt_waitrequest) { tick(); ++held; if (held > 10000) fail("waitrequest never fell"); }
    tick();
    top->mgmt_write = 0; top->eval();
    return held;
}

// NES's sequence (NES.sv cfg_block): mode 0, K, start; then wait idle.
static void retune(uint32_t k, bool* locked_fell) {
    write(0, 0);
    write(7, k);
    write(2, 0);
    *locked_fell = false;
    for (int i = 0; i < 1000; ++i) {
        top->eval();
        if (!top->locked) *locked_fell = true;
        if (!top->mgmt_waitrequest) return;
        tick();
    }
    fail("start never answered");
}

static bool unmatched() { return top->rootp->pll_switch_bench__DOT__core_pll__DOT__switch__DOT__unmatched; }


int main(int argc, char** argv) {
    Verilated::commandArgs(argc, argv);
    top = new Vpll_switch_bench;
    top->pll_locked = 3;
    for (int i = 0; i < 8; ++i) tick();
    if (top->select != 0 || !top->locked) fail("does not start on setting 0, locked");
    bool fell;

    retune(PAL, &fell);
    if (top->select != 1 || !fell || !top->locked) fail("PAL K did not move to setting 1 through a lock drop");
    retune(PAL, &fell);
    if (top->select != 1 || fell) fail("the current K retuned");
    retune(NTSC, &fell);
    if (top->select != 0 || !fell) fail("NTSC K did not move back to setting 0");

    retune(12345u, &fell);
    if (top->select != 0 || fell || !unmatched()) fail("an unlisted K changed the clocks or went unrecorded");

    // A start with no K written, and one after a register the shell does not offer.
    write(2, 0);
    for (int i = 0; i < 8; ++i) tick();
    if (top->select != 0 || !top->locked) fail("a start with no K changed the clocks");
    write(7, PAL); write(4, 0x0404); write(2, 0);
    for (int i = 0; i < 600; ++i) tick();
    if (top->select != 0 || !top->locked) fail("a start after an unoffered register changed the clocks");
    write(0, 1); write(7, PAL); write(2, 0);
    for (int i = 0; i < 600; ++i) tick();
    if (top->select != 0) fail("polling mode was taken");

    // The target IOPLL not locked: the switch waits for it, upstream's waitrequest holds.
    top->pll_locked = 1;
    write(7, PAL);
    write(2, 0);
    for (int i = 0; i < 100; ++i) tick();
    if (top->select != 0 || !top->mgmt_waitrequest) fail("switched to an unlocked IOPLL or let go of waitrequest");
    top->pll_locked = 3;
    for (int i = 0; i < 1000 && top->mgmt_waitrequest; ++i) tick();
    if (top->select != 1 || top->mgmt_waitrequest) fail("did not switch once the IOPLL locked");

    // Status register 1 reads done once idle.
    top->mgmt_read = 1; top->mgmt_address = 1; top->eval();
    if (top->mgmt_readdata != 1) fail("status does not read done");
    top->mgmt_read = 0;

    std::printf("MiSTer shell PLL bench: PASS (%ld cycles)\n", cycles);
    delete top;
    return 0;
}

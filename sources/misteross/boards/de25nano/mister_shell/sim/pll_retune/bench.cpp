// SPDX-License-Identifier: GPL-3.0-or-later
// fes.mister-shell 1.2 PLL retune bench (sim.py --pll).
#include "Vpll_retune_bench.h"
#include "verilated.h"
#include <cstdint>
#include <cstdio>
#include <cstdlib>

static Vpll_retune_bench* top;
static long cycles;
static const uint32_t NTSC = 2537933971u, PAL = 2201376898u, ODD = 3552627270u;

static void fail(const char* what) {
    std::printf("MiSTer shell PLL bench: FAIL at cycle %ld: %s\n", cycles, what);
    std::exit(1);
}

static uint32_t reg(int address) {
    switch (address) {
    case 0x10: return top->m_reg;
    case 0x12: return top->permit_reg;
    case 0x16: return top->status_reg;
    case 0x17: return top->c0_reg;
    case 0x18: return top->c1_reg;
    case 0x19: return top->c2_reg;
    case 0x20: return top->reset_reg;
    case 0x22: return top->request_reg;
    }
    fail("the bench reads no such register");
    return 0;
}

// A retune ends only once the IOPLL has held lock for the controller's HOLD.
static int locked_for;
static bool was_retuning;
static void tick() {
    top->clk = 0; top->eval();
    top->clk = 1; top->eval();
    ++cycles;
    if (top->protocol_error) fail("the reconfiguration port protocol slipped");
    locked_for = top->pll_locked ? locked_for + 1 : 0;
    if (was_retuning && !top->retuning && locked_for < 1000) fail("a retune ended before the IOPLL held lock");
    was_retuning = top->retuning;
}

// One upstream mgmt write: held until waitrequest is low on a clock edge.
static void write(int address, uint32_t data) {
    top->mgmt_address = address; top->mgmt_writedata = data; top->mgmt_write = 1;
    int held = 0;
    top->eval();
    while (top->mgmt_waitrequest) { tick(); if (++held > 100000) fail("waitrequest never fell"); }
    tick();
    top->mgmt_write = 0; top->eval();
}

// NES's sequence (NES.sv cfg_block): mode 0, K, start; then wait idle. Locked
// must stay low from the first register write to the end of the retune.
static void retune(uint32_t k, bool* fell) {
    write(0, 0);
    write(7, k);
    write(2, 0);
    *fell = false;
    bool rose = false;
    for (int i = 0; i < 100000; ++i) {
        top->eval();
        if (!top->locked) { *fell = true; if (rose) fail("locked fell twice in one retune"); }
        else if (*fell) rose = true;
        if (!top->mgmt_waitrequest) {
            if (*fell && !rose) fail("answered before relocking");
            return;
        }
        tick();
    }
    fail("start never answered");
}

static uint32_t c_word(int c) { return ((c & 1u) << 31) | ((uint32_t)(c / 2) << 23) | (uint32_t)((c + 1) / 2); }
static void expect_setting(int m, int c0, int c1, int c2, const char* what) {
    const uint32_t cmask = 0xFF8001FFu, reserved = (1u << 22) | (1u << 11);
    if (((reg(0x10) >> 20) & 0x1FF) != (uint32_t)m) fail(what);
    if ((reg(0x10) & ~0x9FF00000u) != ((1u << 29) | (1u << 19) | (1u << 17) | (1u << 9) | 2u)) fail("N or a reserved bit of the M register changed");
    const int c[3] = {c0, c1, c2};
    for (int o = 0; o < 3; ++o) {
        if ((reg(0x17 + o) & cmask) != c_word(c[o])) fail(what);
        if ((reg(0x17 + o) & ~cmask) != reserved) fail("a C register's other bits changed");
    }
    if (reg(0x12) != 8 || reg(0x20) != 0 || reg(0x22) != 0) fail("recalibration permit, reset or request left set");
    if (reg(0x16) != 0x00000001u) fail("calibration status not cleared, or another bit of it changed");
}

static void start(bool wrong) {
    top = new Vpll_retune_bench;
    top->wrong_start = wrong;
    for (int i = 0; i < 400; ++i) tick();
}

int main(int argc, char** argv) {
    Verilated::commandArgs(argc, argv);
    start(false);
    if (!top->locked || !top->verified || top->mismatch) fail("does not start locked with the start setting verified");
    bool fell;

    retune(PAL, &fell);
    if (!fell || !top->locked) fail("PAL K did not retune through a lock drop");
    expect_setting(143, 28, 56, 112, "PAL K did not write PAL's M and C");
    retune(PAL, &fell);
    if (fell) fail("the current K retuned");
    retune(ODD, &fell);
    if (!fell) fail("the third K did not retune");
    expect_setting(143, 27, 54, 108, "the third K did not write an odd C");
    retune(NTSC, &fell);
    if (!fell) fail("NTSC K did not retune");
    expect_setting(134, 26, 52, 104, "NTSC K did not write the start's M and C");

    retune(12345u, &fell);
    if (fell || !top->unmatched) fail("an unlisted K retuned or went unrecorded");
    expect_setting(134, 26, 52, 104, "an unlisted K changed the counters");

    // A start with no K written, and one after a register the shell does not offer.
    write(2, 0);
    for (int i = 0; i < 200; ++i) tick();
    if (!top->locked || top->retuning) fail("a start with no K retuned");
    write(7, PAL); write(4, 0x0404); write(2, 0);
    for (int i = 0; i < 2000; ++i) tick();
    if (!top->locked || ((reg(0x10) >> 20) & 0x1FF) != 134) fail("a start after an unoffered register retuned");
    write(0, 1); write(7, PAL); write(2, 0);
    for (int i = 0; i < 2000; ++i) tick();
    if (((reg(0x10) >> 20) & 0x1FF) != 134) fail("polling mode was taken");

    // Status register 1 reads done once idle.
    top->mgmt_read = 1; top->mgmt_address = 1; top->eval();
    if (top->mgmt_readdata != 1) fail("status does not read done");
    top->mgmt_read = 0;
    long first = cycles;
    delete top;

    // An IOPLL whose M register does not read as the start setting's: the
    // layout is not what the controller writes, so it retunes nothing.
    cycles = 0;
    start(true);
    if (!top->locked || top->verified || !top->mismatch) fail("a wrong start setting was not refused");
    retune(PAL, &fell);
    if (fell || ((reg(0x10) >> 20) & 0x1FF) != 135) fail("retuned an IOPLL it could not verify");
    std::printf("MiSTer shell PLL bench: PASS (%ld + %ld cycles)\n", first, cycles);
    delete top;
    return 0;
}

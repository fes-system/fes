// SPDX-License-Identifier: GPL-2.0-or-later
// fes_de25_capture_step against a model of the HVIO I/O PLL's core_avl bus and
// its capture C counter: 5-cycle byte transfers, a word that takes effect at
// its commit cycle, a bus that reads all ones and drops writes for DEAF cycles
// after the lock, and a counter that falls one VCO period behind for every
// capture clock it runs with low_count + 1. Each step must move the capture
// clock exactly STEP VCO periods, acknowledged once, and leave the counter's
// own word; home must bring the phase back to 0. The machine clock and the
// capture clock tick together here: the handshake is level-based both ways.
#include "Vfes_de25_capture_step.h"
#include "verilated.h"
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <map>

namespace {
constexpr unsigned ADDR_CK2 = (0x05C + 2 * 4) >> 2;
constexpr unsigned ADDR_ENABLE = 0x010 >> 2;
constexpr int DEAF = 120, PHASES = 25, STEP = 11;
// low_count 12 in [30:23], high_count 13 and the rest arbitrary.
constexpr uint32_t INITIAL = (12u << 23) | 0x000d0a5cu;

Vfes_de25_capture_step *dut;
std::map<unsigned, uint32_t> regs;
int lock_wait = 60, deaf = 0;
long behind = 0;   // VCO periods the capture clock has fallen behind since the lock
int rn = 0, wn = 0;
uint32_t rword = 0, wword = 0;
uint64_t cycles = 0;

void fail(const char *what) {
    std::fprintf(stderr, "FAIL capture step: %s at cycle %llu\n", what, (unsigned long long)cycles);
    std::exit(1);
}

void tick() {
    const bool read = dut->core_avl_read, write = dut->core_avl_write;
    const unsigned address = dut->core_avl_address;
    const uint8_t data = dut->core_avl_writedata;
    dut->clk = 1;
    dut->cap_clk = 1;
    dut->eval();
    // The capture counter ran this cycle with the word in effect before the edge.
    const uint32_t low = (regs[ADDR_CK2] >> 23) & 0xffu;
    behind += long(low) - 12;
    if (write) {
        if (wn < 4) wword |= uint32_t(data) << (8 * wn);
        if (++wn == 5) {
            if (!deaf) regs[address] = wword;
            wn = 0;
            wword = 0;
        }
    } else if (wn) fail("write dropped mid-transfer");
    if (read) {
        if (rn == 0) rword = deaf ? 0xffffffffu : regs[address];
        ++rn;
    } else rn = 0;
    if (deaf) --deaf;
    if (lock_wait > 0 && --lock_wait == 0) { dut->pll_locked = 1; deaf = DEAF; }
    dut->core_avl_readdata = (read && rn >= 1 && rn <= 4) ? uint8_t(rword >> (8 * (rn - 1))) : 0;
    dut->clk = 0;
    dut->cap_clk = 0;
    dut->eval();
    ++cycles;
}

void request(bool home) {
    for (int i = 0; i < 100 && (dut->step_ack || dut->home_ack); ++i) tick();
    if (dut->step_ack || dut->home_ack) fail("acknowledgement left high");
    (home ? dut->home_req : dut->step_req) = 1;
    int i = 0;
    for (; i < 20000 && !(home ? dut->home_ack : dut->step_ack); ++i) tick();
    if (i == 20000) fail("no acknowledgement");
    if (home ? dut->step_ack : dut->home_ack) fail("the other acknowledgement");
    (home ? dut->home_req : dut->step_req) = 0;
    for (i = 0; i < 100 && (dut->step_ack || dut->home_ack); ++i) tick();
    if (dut->step_ack || dut->home_ack) fail("acknowledgement held");
    if (regs[ADDR_CK2] != INITIAL) fail("the counter's word left changed");
    if (dut->mismatch) fail("read-back mismatch");
}
}  // namespace

int main(int argc, char **argv) {
    Verilated::commandArgs(argc, argv);
    dut = new Vfes_de25_capture_step;
    regs[ADDR_CK2] = INITIAL;
    for (int i = 0; i < 20000 && !dut->ready; ++i) tick();
    if (!dut->ready) fail("never ready");
    if (regs[ADDR_ENABLE] != 1) fail("writes not enabled");
    long phase = 0;
    for (int s = 0; s < PHASES + 3; ++s) {
        request(false);
        phase = (phase + STEP) % PHASES;
        if (behind != long(s + 1) * STEP) fail("a step moved other than STEP VCO periods");
    }
    std::printf("%d steps: %ld VCO periods behind, phase %ld\n", PHASES + 3, behind, phase);
    request(true);
    if (behind % PHASES != 0) fail("home left the phase off 0");
    const long homed = behind;
    request(true);
    if (behind != homed) fail("home at phase 0 moved the clock");
    request(false);
    if (behind != homed + STEP) fail("step after home");
    std::printf("PASS capture step: each step moves exactly %d VCO periods, home returns to phase 0\n", STEP);
    delete dut;
    return 0;
}

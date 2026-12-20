// SPDX-License-Identifier: GPL-2.0-or-later
// fes_de25_capture_pll_phase against a model of the HVIO I/O PLL's core_avl bus:
// 5-cycle byte transfers, the C counter words, the reset register, a lock that
// falls while the reset is held and rises RELOCK cycles after it is released,
// and a bus that reads all ones and drops writes for DEAF cycles after each
// lock. Each step must leave the PLL relocked with exactly the word asked for,
// acknowledged once; a relock that never comes must latch the timeout.
#include "Vfes_de25_capture_pll_phase.h"
#include "verilated.h"
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <map>

namespace {
constexpr unsigned ADDR_CK2 = (0x05C + 2 * 4) >> 2;
constexpr unsigned ADDR_RESET = 0x080 >> 2;
constexpr unsigned ADDR_ENABLE = 0x010 >> 2;
constexpr int RELOCK = 300, DEAF = 120;
constexpr uint32_t INITIAL = 0x2a400a5cu | (3u << 19) | (1u << 11);

Vfes_de25_capture_pll_phase *dut;
std::map<unsigned, uint32_t> regs;
bool locked = false, in_reset = false, never_relock = false;
int lock_wait = 60, deaf = 0;
uint32_t applied = 0;   // the C word the counter started from at the last reset release
int rn = 0, wn = 0;
uint32_t rword = 0, wword = 0;
unsigned resets = 0;
uint64_t cycles = 0;

void fail(const char *what) {
    std::fprintf(stderr, "FAIL capture PLL phase: %s at cycle %llu\n", what, (unsigned long long)cycles);
    std::exit(1);
}

void tick() {
    const bool read = dut->core_avl_read, write = dut->core_avl_write;
    const unsigned address = dut->core_avl_address;
    const uint8_t data = dut->core_avl_writedata;
    dut->clk = 1;
    dut->eval();
    // The PLL at this edge, from what the bus showed before it.
    if (write) {
        if (wn < 4) wword |= uint32_t(data) << (8 * wn);
        if (++wn == 5) {
            if (!deaf) {
                if (address == ADDR_RESET) {
                    const bool set = wword & 4u;
                    if (set && !in_reset) { in_reset = true; locked = false; ++resets; }
                    if (!set && in_reset) {
                        in_reset = false;
                        applied = regs[ADDR_CK2];
                        lock_wait = never_relock ? -1 : RELOCK;
                    }
                }
                regs[address] = wword;
            }
            wn = 0;
            wword = 0;
        }
    } else if (wn) fail("write dropped mid-transfer");
    if (read) {
        if (rn == 0) rword = deaf ? 0xffffffffu : regs[address];
        ++rn;
    } else rn = 0;
    if (deaf) --deaf;
    if (!in_reset && lock_wait > 0 && --lock_wait == 0) { locked = true; deaf = DEAF; }
    dut->pll_locked = locked;
    dut->core_avl_readdata = (read && rn >= 1 && rn <= 4) ? uint8_t(rword >> (8 * (rn - 1))) : 0;
    dut->clk = 0;
    dut->eval();
    ++cycles;
}

void step(unsigned mux, unsigned preset, bool expect_timeout) {
    const unsigned before = resets;
    dut->phase_mux = mux;
    dut->counter_preset = preset;
    dut->step_req = 1;
    int acks = 0;
    for (int i = 0; i < 200000 && !acks; ++i) {
        tick();
        if (dut->step_ack) { ++acks; dut->step_req = 0; }
    }
    if (!acks) fail("no acknowledgement");
    for (int i = 0; i < 2000; ++i) {
        tick();
        if (dut->step_ack) fail("second acknowledgement");
    }
    const uint32_t want = (INITIAL & ~((7u << 19) | (0xffu << 11))) | (mux << 19) | (preset << 11);
    if (resets != before + 1) fail("the PLL was not reset exactly once");
    if (dut->timeout != expect_timeout) fail("timeout flag");
    if (expect_timeout) return;
    if (applied != want) fail("the PLL relocked with another word");
    if (!dut->ready) fail("not ready after the step");
    if (dut->mismatch) fail("read-back mismatch");
    std::printf("step mux %u preset %u: relocked with %08x after %u resets\n", mux, preset, applied, resets);
}
}  // namespace

int main(int argc, char **argv) {
    Verilated::commandArgs(argc, argv);
    dut = new Vfes_de25_capture_pll_phase;
    regs[ADDR_CK2] = INITIAL;
    regs[ADDR_RESET] = 0x10u;
    dut->reset_n = 0;
    for (int i = 0; i < 8; ++i) tick();
    dut->reset_n = 1;
    for (int i = 0; i < 20000 && !dut->ready; ++i) tick();
    if (!dut->ready) fail("never ready");
    if (dut->initial_word != INITIAL) fail("initial word");
    if (regs[ADDR_ENABLE] != 1) fail("writes not enabled");
    step(5, 2, false);
    step(0, 30, false);
    step(7, 17, false);
    if (regs[ADDR_RESET] != 0x10u) fail("reset register left changed");
    never_relock = true;
    step(1, 3, true);
    std::printf("PASS capture PLL phase: each step relocks with its word, once; a lost relock times out\n");
    delete dut;
    return 0;
}

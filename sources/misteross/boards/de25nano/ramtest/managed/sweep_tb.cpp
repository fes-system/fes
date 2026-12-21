// SPDX-License-Identifier: GPL-2.0-or-later
// Drives fes_de25_ramtest_sweep_bench: clk, and cap_clk wherever the
// stepper model puts it, on a grid of PHASE_STEPS steps per clock. Checks
// that the sweep finds the model's one-clock read window, centres the sample
// in it, reports it in picoseconds and breaks no chip timing. First, a hold
// arrives in the middle of a write burst, a read and a capture clock move: each time the
// sweep must drain, go quiet, ask for nothing more, and run again only after
// the next execution release.
//
// Build-time defines: PHASE_STEPS, CLOCK_MIN, CLK_PS, CAS, READ_SAMPLE_PS, CELLS.
#include "Vfes_de25_ramtest_sweep_bench.h"
#include "verilated.h"

#include <cstdio>
#include <cstdlib>

static Vfes_de25_ramtest_sweep_bench *top;
static int step = 0;  // Steps since clk's last rising edge (1 to PHASE_STEPS).

static void advance() {
    step = step % PHASE_STEPS + 1;
    top->step_clk = !top->step_clk;
    top->clk = step == PHASE_STEPS || step < PHASE_STEPS / 2;
    // cap_clk rises cap_step steps after clk (at clk's own edge for 0).
    int rise = top->cap_step == 0 ? PHASE_STEPS : top->cap_step;
    top->cap_clk = (step - rise + PHASE_STEPS) % PHASE_STEPS < PHASE_STEPS / 2;
    top->eval();
}

static int bcd(uint32_t value) {
    int out = 0;
    for (int shift = 16; shift >= 0; shift -= 4) out = out * 10 + ((value >> shift) & 0xf);
    return out;
}

int main(int argc, char **argv) {
    Verilated::commandArgs(argc, argv);
    top = new Vfes_de25_ramtest_sweep_bench;
    top->reset_n = 0;
    top->run_permitted = 1;
    top->hold_requested = 0;
    for (int i = 0; i < 8 * PHASE_STEPS; ++i) advance();
    top->reset_n = 1;
    const char *names[] = {"write burst", "read", "capture clock move"};
    for (int kind = 0; kind < 3; ++kind) {
        // Hold on the third clock of asking (mid-burst for writes).
        int seen = 0;
        long waited = 0;
        while (seen < 3) {
            for (int i = 0; i < PHASE_STEPS; ++i) advance();
            if ((top->asking >> kind) & 1) ++seen;
            if (top->done || ++waited > 4000000) {
                std::printf("FAIL no %s to hold in\n", names[kind]);
                return 1;
            }
        }
        top->hold_requested = 1;
        long drain = 0;
        while (!top->quiet) {
            for (int i = 0; i < PHASE_STEPS; ++i) advance();
            if (++drain > 5000) {
                std::printf("FAIL hold during a %s never went quiet\n", names[kind]);
                return 1;
            }
        }
        for (int c = 0; c < 400; ++c) {
            for (int i = 0; i < PHASE_STEPS; ++i) advance();
            if (!top->quiet || top->asking || top->done) {
                std::printf("FAIL sweep held during a %s still asks (0x%x)\n", names[kind], top->asking);
                return 1;
            }
        }
        // The next execution release: run_permitted drops, then both clear.
        top->run_permitted = 0;
        for (int c = 0; c < 4; ++c) for (int i = 0; i < PHASE_STEPS; ++i) advance();
        top->hold_requested = 0;
        top->run_permitted = 1;
        std::printf("PASS hold during a %s: quiet after %ld clocks, nothing asked after\n", names[kind], drain);
    }
    long cycles = 0;
    while (!top->done) {
        for (int i = 0; i < PHASE_STEPS; ++i) advance();
        if (++cycles > 4000000) {
            std::printf("FAIL sweep did not finish\n");
            return 1;
        }
    }
    // The window the bench gives: one clock centred READ_SAMPLE_PS after the
    // launching edge, CAS - 0.5 clocks after the READ.
    const double step_ps = double(CLK_PS) / PHASE_STEPS;
    const double launch = (CAS - 0.5) * CLK_PS;
    const double centre = launch + READ_SAMPLE_PS;
    const double sample = CLOCK_MIN * CLK_PS +
                          (double(top->cap_clock - CLOCK_MIN) * PHASE_STEPS + top->cap_phase) * step_ps;
    int start = bcd(top->window_start_ps), width = bcd(top->window_width_ps), at = bcd(top->sample_ps);
    std::printf("sweep: found %d window %d ps wide from %d ps, sample %d ps after launch "
                "(clock %d phase %d) in %ld cycles, violations %u\n",
                top->found, width, start, at, top->cap_clock, top->cap_phase, cycles, top->violations);
    std::printf("eye:");
    const int cells = CELLS;
    for (int cell = 0; cell < cells; ++cell) {
        int code = int((top->eye[(2 * cell) / 32] >> ((2 * cell) % 32)) & 3);
        std::printf("%s%c", cell % PHASE_STEPS ? "" : " ", code == 3 ? '#' : code == 1 ? '+' : '.');
    }
    std::printf("\n");
    bool ok = top->found && top->violations == 0;
    // The window is a clock wide, give or take a step at each end.
    if (width < CLK_PS - 3 * step_ps || width > CLK_PS + step_ps) ok = false;
    // The chosen sample is within two steps of the window's centre.
    if (sample - centre > 2 * step_ps || centre - sample > 2 * step_ps) ok = false;
    if (at - (sample - launch) > 1 || (sample - launch) - at > 1) ok = false;
    std::printf("%s sweep centre %.0f ps after the READ, chose %.0f ps\n", ok ? "PASS" : "FAIL", centre, sample);
    delete top;
    return ok ? 0 : 1;
}

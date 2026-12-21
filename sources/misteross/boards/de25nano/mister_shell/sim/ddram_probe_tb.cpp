// SPDX-License-Identifier: GPL-3.0-or-later
// Bench for the DDRAM probe fixture's work (sim.py --ddram): rtl/probe.sv,
// built with VERILATOR's small regions, on the shell's DDRAM path and the
// shared HPS window model, with capture bursts beside it. It must report
// every word matched, and its capture traffic must survive.
#include "Vddram_probe_bench.h"
#include "verilated.h"

#include "window_model.h"

namespace {

Vddram_probe_bench *top;
uint64_t next_d = kDdramPs, next_m = kMachinePs;

void step() {
    bool d = next_d <= next_m, m = next_m <= next_d;
    if (m) window_edge(top);
    if (d) top->ddram_clk = 1;
    if (m) top->machine_clk = 1;
    top->eval();
    if (d) next_d += kDdramPs;
    if (m) { window_drive(top); next_m += kMachinePs; }
    top->eval();
    top->ddram_clk = 0;
    top->machine_clk = 0;
    top->eval();
}

} // namespace

int main(int argc, char **argv) {
    Verilated::commandArgs(argc, argv);
    top = new Vddram_probe_bench;
    top->reset_n = 0;
    top->hold = 1;
    top->probe_reset = 1;
    top->grant_valid = 0;
    top->grant_base = kGrantBase;
    top->eval();
    for (int i = 0; i < 20; ++i) step();
    top->reset_n = 1;
    top->grant_valid = 1;
    for (int i = 0; i < 50; ++i) step();
    top->hold = 0;
    for (int i = 0; i < 200 && top->flushing; ++i) step();
    top->probe_reset = 0;
    uint64_t steps = 0;
    while (top->result == 0 && steps < 40000000) { step(); ++steps; }
    std::printf("probe: result %d first_bad 0x%x latency %u-%u clocks, read-back %u clocks, %llu/%llu window bursts\n",
                top->result, top->first_bad, top->latency_min, top->latency_max, top->read_clocks,
                (unsigned long long)win.read_bursts, (unsigned long long)win.write_bursts);
    CHECK(top->result == 1, "the probe did not match");
    CHECK(top->fault_port == 0, "window fault %d", top->fault_port);
    if (failures) {
        std::printf("ddram probe bench: %d failures\n", failures);
        return 1;
    }
    std::printf("ddram probe bench: pass\n");
    delete top;
    return 0;
}

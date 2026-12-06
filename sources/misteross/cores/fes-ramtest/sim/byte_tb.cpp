// SPDX-License-Identifier: GPL-2.0-or-later
// One build per memory rate (RAM_MHZ): the byte preflight must pass through
// fes_sdram_de10 against a timing-checking chip, fail closed on a missing
// acknowledgement, and stop cleanly at any point.
#include "Vbyte_bench.h"
#include "verilated.h"
#include <cstdlib>
#include <iostream>

static void require(bool ok, const char* message) {
    if (!ok) { std::cerr << message << '\n'; std::exit(1); }
}
static void tick(Vbyte_bench& top) {
    top.clk = 1; top.eval(); top.clk = 0; top.eval();
}
static void init(Vbyte_bench& top) {
    top.clk = 0; top.reset = 1; top.stop = 0; top.stall_ack = 0;
    top.eval(); tick(top); tick(top); top.reset = 0;
}
int main() {
    {
        Vbyte_bench top; init(top);
        for (int i = 0; i < 1200000 && !(top.pass || top.fail); ++i) tick(top);
        if (top.fail) std::cerr << "step=" << unsigned(top.fault_step)
            << " expected=" << std::hex << top.fault_expect << " got=" << top.fault_got << '\n';
        require(top.pass && !top.fail, "controller byte lane did not pass");
        require(top.violations == 0, "the chip model saw a timing or protocol violation");
        require(top.completed == 128 && top.checks == 512, "incomplete byte coverage");
        require(top.high_rows_seen == 3, "shared DQM/high row bits not exercised");
        require(top.refresh_masked_writes != 0, "no masked write after refresh");
        std::cout << "PASS: byte controller " << RAM_MHZ << " MHz and refresh adjacency\n";
    }
    { Vbyte_bench top; init(top); top.stall_ack = 1;
      for (int i = 0; i < 60000 && !top.fail; ++i) tick(top);
      require(top.fail && top.timed_out && !top.pass, "missing ACK did not fail closed");
      require(top.fault_addr == 0 && top.fault_step == 0 && top.fault_be == 3
          && top.fault_payload == 0xa55a, "timeout lost its request record"); }
    // Stop before the chip is ready, during the first requests, and later.
    for (unsigned delay : {1u, 34000u, 37000u}) {
        Vbyte_bench top; init(top);
        for (unsigned i = 0; i < delay; ++i) tick(top);
        top.stop = 1;
        for (int i = 0; i < 60000 && !top.stopped; ++i) tick(top);
        require(top.stopped && !top.pass && !top.fail, "stop failed during byte preflight");
    }
    std::cout << "PASS: timeout receipt and preflight stops\n";
}

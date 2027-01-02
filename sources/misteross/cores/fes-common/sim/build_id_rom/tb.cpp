// SPDX-License-Identifier: MIT
// The ID is whole within twelve clocks and holds from then on.
#include "Vfes_build_id_rom.h"
#include "verilated.h"
#include <cstdio>
#include <string>
int main(int argc, char** argv) {
    VerilatedContext context;
    context.commandArgs(argc, argv);
    Vfes_build_id_rom dut{&context};
    const std::string expected = argv[1];
    for (int clock = 1; clock <= 64; ++clock) {
        dut.clk = 0; dut.eval();
        dut.clk = 1; dut.eval();
        char id[33];
        std::snprintf(id, sizeof id, "%08x%08x%08x%08x", dut.build_id[3], dut.build_id[2], dut.build_id[1],
                      dut.build_id[0]);
        if (clock >= 12 && expected != id) {
            std::printf("FAIL: clock %d reads %s, not %s\n", clock, id, expected.c_str());
            return 1;
        }
    }
    std::puts("PASS");
    return 0;
}

// SPDX-License-Identifier: MIT
// Reads the build ID through the derived DE25 scanout's register port, one
// word a clock and between reads of its own registers.
#include "Vfes_de25_min_scanout.h"
#include "verilated.h"
#include <cstdio>
#include <string>
int main(int argc, char** argv) {
    VerilatedContext context;
    context.commandArgs(argc, argv);
    Vfes_de25_min_scanout dut{&context};
    const std::string id = argv[1];
    const uint32_t identity = std::stoul(argv[2], nullptr, 16);
    dut.byteenable = 15;
    auto clock = [&] { dut.clk_sys = 0; dut.eval(); dut.clk_sys = 1; dut.eval(); };
    for (int n = 0; n < 4; ++n) clock();
    dut.reset_n = 1;
    for (int n = 0; n < 8; ++n) clock();
    dut.read = 1;
    for (int n : {0, 1, 2, 3, -1, 3, 1, -1, 0, 2}) {
        dut.address = n < 0 ? 0 : 0x64 + 4 * n;
        clock();
        const uint32_t expected = n < 0 ? identity : std::stoul(id.substr(24 - 8 * n, 8), nullptr, 16);
        if (!dut.readdatavalid || dut.readdata != expected) {
            std::printf("FAIL: word %d reads %08x, not %08x\n", n, dut.readdata, expected);
            return 1;
        }
    }
    std::puts("PASS");
    return 0;
}

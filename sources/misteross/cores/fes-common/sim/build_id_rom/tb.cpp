// SPDX-License-Identifier: MIT
// Reads the eight build ID words through the mailbox, in both directions. skew
// lets the index settle one clock after the request bit, as an asynchronous
// HPS register may.
#include "Vbuild_id_mailbox.h"
#include "verilated.h"
#include <cstdio>
#include <string>
int main(int argc, char** argv) {
    VerilatedContext context;
    context.commandArgs(argc, argv);
    Vbuild_id_mailbox dut{&context};
    const std::string expected = argv[1];
    auto clock = [&] { dut.clk = 0; dut.eval(); dut.clk = 1; dut.eval(); };
    for (int n = 0; n < 8; ++n) clock();
    uint32_t toggle = 0, index = 0;
    for (int skew = 0; skew < 2; ++skew) {
        for (int n = 0; n < 16; ++n) {
            const int word = n < 8 ? n : 15 - n;
            toggle ^= 0x80000000u;
            if (skew) { dut.gpo = toggle | 0x01000000u | index; clock(); }
            index = (8u + word) << 16;
            dut.gpo = toggle | 0x01000000u | index;
            int waited = 0;
            do clock(); while (((dut.gpi >> 23 & 1) != toggle >> 31) && ++waited < 16);
            char read[5];
            std::snprintf(read, sizeof read, "%02x%02x", dut.gpi & 0xff, dut.gpi >> 8 & 0xff);
            if (waited == 16 || dut.gpi >> 22 & 1 || expected.substr(4 * word, 4) != read) {
                std::printf("FAIL: skew %d word %d reads %s, gpi %08x\n", skew, word, read, dut.gpi);
                return 1;
            }
        }
    }
    std::puts("PASS");
    return 0;
}

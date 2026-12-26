// SPDX-License-Identifier: GPL-2.0-or-later
// Run the unmodified Klaus Dormann 6502 functional test in synchronous RAM.
#include "Vcpu6502.h"
#include <array>
#include <cstdio>
#include <fstream>

int main(int argc, char **argv) {
    Verilated::commandArgs(argc, argv);
    std::array<unsigned char, 65536> ram{};
    if (argc != 2 || !std::ifstream(argv[1], std::ios::binary).read(
            reinterpret_cast<char *>(ram.data()), ram.size())) return 2;
    ram[0xfffc] = 0;
    ram[0xfffd] = 4;
    Vcpu6502 cpu;
    cpu.RDY = cpu.SO = 1;
    cpu.NMI = cpu.IRQ = cpu.DI = 0;
    unsigned repetitions = 0, last = 0, last_tick = 0;
    for (unsigned tick = 0; tick < 150000000; ++tick) {
        cpu.reset = tick < 2;
        cpu.clk = 0;
        cpu.eval();
        const unsigned address = cpu.AB;
        if (cpu.WE) ram[address] = cpu.DO;
        cpu.clk = 1;
        cpu.eval();
        cpu.DI = ram[address];
        // Success and errors both trap with JMP to self.
        if (address < 65534 && ram[address] == 0x4c &&
            ram[address+1] == (address & 255) && ram[address+2] == (address >> 8)) {
            if (last != address || tick != last_tick + 3) repetitions = 0;
            last = address;
            last_tick = tick;
            if (++repetitions == 4) {
                std::printf("Trap at $%04x after %u cycles\n", address, tick);
                return address == 0x3469 ? 0 : 1;
            }
        }
    }
    return 1;
}

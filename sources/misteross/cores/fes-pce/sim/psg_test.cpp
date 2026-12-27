// SPDX-License-Identifier: GPL-2.0-or-later
#include "Vpce_psg.h"
#include <cstdint>
#include <cstdio>
#include <stdexcept>

int main() {
    Vpce_psg p;
    auto tick = [&]() {
        p.clk = 1; p.eval();
        p.clk = 0; p.eval();
    };
    auto write = [&](int reg, int value) {
        p.addr = reg; p.wdata = value; p.wr = 1;
        tick();
        p.wr = 0;
    };
    auto expect = [&](int left, int right) {
        tick(); tick();
        if (int16_t(p.left) != left || int16_t(p.right) != right)
            throw std::runtime_error("PSG sample mismatch");
    };
    p.clk = p.wr = p.tick = 0;
    p.reset = 1; p.eval(); tick(); p.reset = 0;
    expect(0,0);
    write(1,0xff);
    for (int n = 0; n < 6; ++n) {
        write(0,n); write(5,0xff); write(4,0xdf); write(6,31);
        expect(4800*(n+1),4800*(n+1));
    }
    write(1,0xf0);
    expect(28800,0);
    write(0,7); write(6,0);
    expect(28800,0);
    write(1,0xff);
    for (int n = 0; n < 6; ++n) {
        write(0,n); write(6,0);
    }
    expect(-30720,-30720);
    for (int n = 0; n < 6; ++n) {
        write(0,n); write(4,0);
    }
    write(0,0); write(2,2);
    for (int i = 0; i < 32; ++i) write(6,i);
    write(4,0x9f);
    expect(-5120,-5120);
    for (int i = 1; i <= 32; ++i) {
        p.tick = 1; tick(); tick(); p.tick = 0;
        const int level = (i%32-16)*320;
        expect(level,level);
    }
    write(4,0); write(0,4); write(5,0x0f); write(7,0x9f); write(4,0x9f);
    p.tick = 1;
    int changes = 0;
    for (int i = 0; i < 4096; ++i) {
        const auto prev = p.right;
        tick();
        if (p.left) throw std::runtime_error("noise channel leakage");
        changes += p.right != prev;
    }
    if (changes < 5) throw std::runtime_error("stationary PSG noise");
    std::puts("PSG: six channels, attenuation, direct DAC, wavetable rollover and noise passed");
}

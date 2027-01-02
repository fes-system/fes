// SPDX-License-Identifier: GPL-3.0-or-later
// Drive status reads through the real request and reply synchronizers.
#include "Vfes_ia32_link.h"
#include "verilated.h"
#include <cstdint>
#include <cstdio>
#include <stdexcept>

int main(int argc, char **argv) {
    Verilated::commandArgs(argc, argv);
    Vfes_ia32_link d;
    d.cpu_clk = d.clk = d.run = d.request = d.store = d.bar_read = d.cpu_ack = 0;
    d.delivered = d.delivered_swap = d.status = 0;
    d.reset = 1;
    auto tick = [&]() {
        d.clk = 1;
        d.eval();
        d.clk = 0;
        for (int i = 0; i < 2; ++i) {
            d.cpu_clk = 1;
            d.eval();
            d.cpu_clk = 0;
            d.eval();
            if (d.cpu_request) throw std::runtime_error("status generated a DDR request");
            if (d.done) d.bar_read = 0;
        }
    };
    auto restart = [&]() {
        d.reset = 1;
        d.run = 0;
        for (int i = 0; i < 6; ++i) tick();
        d.reset = 0;
        d.run = 1;
        for (int i = 0; i < 6; ++i) tick();
    };
    auto read = [&](uint32_t writes, uint32_t swaps, uint32_t card, uint32_t want) {
        d.data[0] = (swaps << 19) | (writes & 0x7ffff);
        d.status = card;
        d.bar_read = 1;
        for (int i = 0; i < 12 && d.bar_read; ++i) tick();
        if (d.bar_read || d.result[0] != want) throw std::runtime_error("wrong posted status");
        tick();
    };
    restart();
    // Low bits of the card and the already pending swaps are live.
    read(0, 0, 0x2ffff57e, 0x2ffff57e);
    read(3, 1, 0x2ffff57e, 0x3fffc77e);
    read(65535, 7, 0x1ffff03f, 0x7000023f);
    read(65536, 8, 0x0ffff03f, 0x7000023f);
    restart();
    read(3, 1, 0x0ffff03f, 0x1fffc23f);
    // Deliver a swap. Moving it to the card must not count it twice.
    d.delivered = d.delivered_swap = 1;
    tick();
    d.delivered = d.delivered_swap = 0;
    read(3, 1, 0x1ffff03f, 0x1fffd23f);
    // Cross the 19-bit write counter boundary with two posts in flight.
    d.delivered = 1;
    for (unsigned n = 1; n < 0x7ffff; ++n) tick();
    d.delivered = 0;
    read(0x80001, 1, 0x0ffff03f, 0x0fffd23f);
    restart();
    read(0, 0, 0x0ffff03f, 0x0ffff03f);
    d.final();
    std::puts("PASS guest status, FIFO saturation, pending swaps, counter wrap and restart");
}

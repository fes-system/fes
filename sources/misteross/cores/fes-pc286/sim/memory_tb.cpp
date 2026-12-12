// SPDX-License-Identifier: MIT
// Exercise the DE10 RAM endpoint with DDR latency longer than a 286 bus cycle.
#include "Vpc286_memory.h"

#include <cstdio>
#include <stdexcept>

namespace {
Vpc286_memory mem;

void check(bool ok, const char *why) {
    if (!ok) throw std::runtime_error(why);
}

void clock_edge() {
    mem.clk = 1;
    mem.eval();
    mem.clk = 0;
    mem.eval();
}

void restart() {
    mem.reset = 1;
    mem.valid = mem.p0_readdatavalid = 0;
    mem.p0_waitrequest = 1;
    clock_edge();
    mem.reset = 0;
    clock_edge();
    check(!mem.ready && mem.p0_write && mem.p0_address == 0x3400000, "clear advanced while stalled");
    mem.p0_waitrequest = 0;
    for (unsigned i = 0; i < 0x60000; ++i) {
        check(!mem.ready && mem.p0_write && !mem.p0_read && mem.p0_byteenable == 0xffff &&
              mem.p0_address == (i < 0x40000 ? 0x3400000 + i : 0x3080000 + i - 0x40000),
              "incomplete RAM or VRAM clear");
        clock_edge();
    }
    check(mem.ready && mem.idle, "not idle after clear");
}

void access(unsigned addr, int lanes = 0, unsigned data = 0) {
    mem.address = addr;
    mem.write = lanes != 0;
    mem.lanes = lanes ? lanes : 3;
    mem.wdata = data;
    mem.valid = 1;
    mem.p0_waitrequest = 1;
    mem.eval();
}

void finish(unsigned expected) {
    check(mem.done && (mem.write || mem.rdata == expected), "wrong RAM response");
    clock_edge();
    mem.valid = mem.p0_readdatavalid = 0;
    mem.eval();
    check(mem.idle && !mem.done && !mem.p0_read && !mem.p0_write, "duplicate response");
}

void transfer(unsigned addr, unsigned value, int lanes = 0) {
    access(addr, lanes, value);
    check(!mem.done, "unexpected immediate response");
    clock_edge();
    for (int i = 0; i < 12; ++i) {
        check(!mem.idle && !mem.done && mem.p0_write == bool(lanes) && mem.p0_read == !lanes &&
              mem.p0_address == 0x3400000 + (addr >> 4) && mem.p0_burstcount == 1,
              "request not held");
        clock_edge();
    }
    mem.p0_waitrequest = 0;
    mem.eval();
    if (lanes) {
        check(mem.p0_byteenable == (lanes << (addr & 14)) &&
              mem.p0_writedata[(addr >> 2) & 3] == value * 0x10001u, "write-through lanes");
    } else {
        clock_edge();
        for (int i = 0; i < 24; ++i) {
            check(!mem.idle && !mem.done && !mem.p0_read && !mem.p0_write, "early or repeated read");
            clock_edge();
        }
        for (int i = 0; i < 4; ++i)
            mem.p0_readdata[i] = (value + 2*i) | ((value + 2*i + 1) << 16);
        mem.p0_readdatavalid = 1;
        mem.eval();
    }
    finish(lanes ? 0 : value + ((addr >> 1) & 7));
}

void local(unsigned addr, unsigned expected, int budget = 1) {
    access(addr);
    for (int i = 0; i < budget && !mem.done; ++i) {
        check(!mem.p0_read && !mem.p0_write, "unexpected DDR request");
        clock_edge();
    }
    check(!mem.p0_read && !mem.p0_write, "local access touched DDR");
    finish(expected);
}
}

int main() {
    restart();
    transfer(0x0202, 0x1230);
    for (int i = 0; i < 8; ++i) local(0x0200 + 2*i, 0x1230 + i);
    transfer(0x020e, 0xaf00, 2);
    local(0x020e, 0xaf37);
    transfer(0x020e, 0x0042, 1);
    local(0x020e, 0xaf42);
    transfer(0x0200, 0x4567, 3);
    local(0x0200, 0x4567);
    local(0x020e, 0xaf42);
    transfer(0x100200, 0x1111, 3); // a write miss cannot replace a resident line
    local(0x0200, 0x4567);
    transfer(0x100200, 0x1111);
    local(0x10020e, 0x1118);
    transfer(0x0200, 0x4567);
    local(0xc0000, 0x1234, 3);
    local(0xff0000, 0xabcd, 3);
    local(0x400000, 0xffff);
    local(0x0200, 0x4567);
    restart();
    transfer(0x0200, 0);
    std::puts("PC286 memory PASS: stalled DDR, local reads, byte stores, eviction, ROM and relaunch");
}

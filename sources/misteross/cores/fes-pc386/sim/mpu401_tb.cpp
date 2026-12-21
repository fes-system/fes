// SPDX-License-Identifier: MIT
// Unit testbench for pc386_mpu401: UART mode, reset ACK semantics, version/rev,
// TX/RX 16-byte FIFOs, simultaneous push/pop, and IRQ assertion.

#include "Vpc386_mpu401.h"
#include "verilated.h"

#include <cassert>
#include <cstdint>
#include <cstdio>
#include <vector>

namespace {

void tick(Vpc386_mpu401& top) {
    top.clk = 0; top.eval();
    top.clk = 1; top.eval();
}

void write_reg(Vpc386_mpu401& top, int addr, uint8_t val) {
    top.access = 1; top.write = 1; top.address = addr; top.wdata = val;
    tick(top);
    top.access = 0; top.write = 0;
}

uint8_t read_reg(Vpc386_mpu401& top, int addr) {
    top.access = 1; top.write = 0; top.address = addr;
    top.eval();
    uint8_t v = top.rdata;
    tick(top);
    top.access = 0;
    return v;
}

void reset_dut(Vpc386_mpu401& top) {
    top.reset = 1; top.access = 0; top.write = 0; top.tx_pop = 0; top.rx_push = 0;
    for (int i = 0; i < 4; ++i) tick(top);
    top.reset = 0;
    tick(top);
}

} // namespace

int main(int argc, char** argv) {
    Verilated::commandArgs(argc, argv);
    Vpc386_mpu401 top;
    reset_dut(top);

    // Initially command mode, RX empty (bit 7 = 1), TX not full (bit 6 = 0).
    assert(!top.uart_mode_out);
    assert(!top.irq);
    assert(read_reg(top, 1) == 0xbf);

    // Reset (FFh) in command mode pushes FEh ACK and raises IRQ.
    write_reg(top, 1, 0xff);
    assert(top.irq);
    assert((read_reg(top, 1) & 0x80) == 0);
    assert(read_reg(top, 0) == 0xfe);
    assert(!top.irq);

    // Version (ACh) pushes FEh then 15h; revision (ADh) pushes FEh then 01h.
    write_reg(top, 1, 0xac);
    tick(top);
    assert(read_reg(top, 0) == 0xfe);
    assert(read_reg(top, 0) == 0x15);
    assert(!top.irq);

    write_reg(top, 1, 0xad);
    tick(top);
    assert(read_reg(top, 0) == 0xfe);
    assert(read_reg(top, 0) == 0x01);
    assert(!top.irq);

    // Data writes ignored while in command mode.
    write_reg(top, 0, 0x90);
    assert(!top.tx_valid);

    // Enter UART mode (3Fh): sets uart_mode_out and queues FEh ACK.
    write_reg(top, 1, 0x3f);
    assert(top.uart_mode_out);
    assert(read_reg(top, 0) == 0xfe);
    assert(!top.irq);

    // Non-FF commands ignored in UART mode.
    write_reg(top, 1, 0xac);
    assert(!top.irq);

    // Fill TX FIFO to 16 bytes, verify tx_full bit 6 asserts, then drain.
    for (int i = 0; i < 16; ++i) write_reg(top, 0, static_cast<uint8_t>(0x80 + i));
    assert((read_reg(top, 1) & 0x40) != 0);
    // Simultaneous pop and push when full succeeds without losing a byte.
    top.tx_pop = 1;
    write_reg(top, 0, 0xee);
    top.tx_pop = 0;
    std::vector<uint8_t> drained;
    for (int i = 0; i < 16; ++i) {
        assert(top.tx_valid);
        drained.push_back(top.tx_data);
        top.tx_pop = 1; tick(top); top.tx_pop = 0;
    }
    assert(!top.tx_valid);
    for (int i = 1; i < 16; ++i) assert(drained[i - 1] == static_cast<uint8_t>(0x80 + i));
    assert(drained[15] == 0xee);

    // Bridge RX push raises IRQ 9 and delivers bytes in order.
    for (int i = 0; i < 15; ++i) {
        assert(!top.rx_full);
        top.rx_push = 1; top.rx_data = static_cast<uint8_t>(0x20 + i); tick(top); top.rx_push = 0;
    }
    assert(top.rx_full);
    assert(top.irq);
    for (int i = 0; i < 15; ++i) assert(read_reg(top, 0) == static_cast<uint8_t>(0x20 + i));
    assert(!top.irq);

    // Reset (FFh) from UART mode leaves UART mode, clears FIFOs, and does NOT push FEh.
    write_reg(top, 0, 0x90);
    top.rx_push = 1; top.rx_data = 0xaa; tick(top); top.rx_push = 0;
    write_reg(top, 1, 0xff);
    assert(!top.uart_mode_out);
    assert(!top.tx_valid);
    assert(!top.irq);

    // Simultaneous command ACK (3Fh) + bridge rx_push loses neither byte (FEh then 5Ah).
    top.access = 1; top.write = 1; top.address = 1; top.wdata = 0x3f;
    top.rx_push = 1; top.rx_data = 0x5a;
    tick(top);
    top.access = 0; top.write = 0; top.rx_push = 0;
    assert(top.uart_mode_out);
    assert(top.rx_full); // held until deferred rx byte drains
    tick(top);
    assert(!top.rx_full);
    assert(read_reg(top, 0) == 0xfe);
    assert(read_reg(top, 0) == 0x5a);
    assert(!top.irq);

    // Simultaneous version (ACh) + bridge rx_push preserves FEh, 15h, 77h in order.
    write_reg(top, 1, 0xff);
    top.access = 1; top.write = 1; top.address = 1; top.wdata = 0xac;
    top.rx_push = 1; top.rx_data = 0x77;
    tick(top);
    top.access = 0; top.write = 0; top.rx_push = 0;
    tick(top); // pend_byte (15h) pushes
    tick(top); // ext_rx_byte (77h) drains
    assert(read_reg(top, 0) == 0xfe);
    assert(read_reg(top, 0) == 0x15);
    assert(read_reg(top, 0) == 0x77);
    assert(!top.irq);

    std::puts("PASS mpu401_tb");
    return 0;
}

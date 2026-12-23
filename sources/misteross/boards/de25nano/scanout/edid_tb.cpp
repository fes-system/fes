// SPDX-License-Identifier: GPL-2.0-or-later
// The EDID reader against an I2C slave model of the ADV7513, read back through
// the guard's registers as software reads it.
#include "Vfes_de25_edid_tb.h"
#include "generated/fes_de25_scanout.h"
#include "verilated.h"
#include <array>
#include <cstdint>
#include <cstdio>
#include <stdexcept>
#include <string>
#include <vector>

static void check(bool ok, const std::string& text) { if (!ok) throw std::runtime_error(text); }

// Register map at 0x72 and EDID memory at 0x7e, with START/STOP and ACK rules.
struct Chip {
    std::array<uint8_t, 256> edid{};
    std::vector<std::array<unsigned, 2>> writes;
    unsigned ready_after = 1, status_reads = 0, edid_reads = 0;
    int refuse_edid_byte = -1;
    bool connected = true, triggered = false;

    // Bytes of a transaction: 0 device, 1 register, 2 data written, 3 its end;
    // after a repeated START 4 device|1, 5 data read, 6 its end.
    bool scl = true, sda = true, low = false, active = false;
    unsigned bits = 0, byte = 0, field = 0, device = 0, reg = 0, starts = 0, stops = 0;

    uint8_t value() {
        if (device == 0x7e) { ++edid_reads; return edid[reg]; }
        check(reg == 0x96, "only the interrupt status is read");
        ++status_reads;
        return triggered && connected && status_reads >= ready_after ? 0x04 : 0x00;
    }
    bool acknowledge() {
        if (field == 0) { device = byte; return device == 0x72 || device == 0x7e; }
        if (field == 1) { reg = byte; return !(device == 0x7e && int(reg) == refuse_edid_byte); }
        if (field == 4) check(byte == (device | 1), "repeated START addressed another device");
        return true;
    }
    // Returns whether the chip holds SDA low, given the lines after the last edge.
    bool observe(bool now_scl, bool now_sda) {
        if (scl && now_scl && sda && !now_sda) {                        // START
            if (active) { check(field == 2 && bits == 1, "repeated START out of place"); field = 4; }
            else { ++starts; field = 0; }
            active = true; bits = 0; low = false;
        } else if (scl && now_scl && !sda && now_sda && active) {       // STOP
            check((field == 3 || field == 6) && bits == 1, "a transaction ended early");
            if (field == 3) {
                writes.push_back({reg, byte});
                if (reg == 0xc9 && byte == 0x13) { triggered = true; status_reads = 0; }
            }
            active = false; low = false; ++stops;
        } else if (active && !scl && now_scl) {                         // SCL rises: sample
            if (bits < 8 && field != 5 && field != 3 && field != 6) byte = (byte << 1 | now_sda) & 0xff;
            if (bits == 8 && field == 5) check(now_sda, "the single data byte must end in NACK");
            ++bits;
        } else if (active && scl && !now_scl) {                         // SCL falls: drive
            low = false;
            if (bits == 9) { bits = 0; ++field; if (field == 5) byte = value(); }
            if (field == 5 && bits < 8) low = !(byte >> (7 - bits) & 1);
            else if (field != 5 && bits == 8) low = acknowledge();
        }
        scl = now_scl; sda = now_sda;
        return low;
    }
};

struct Bench {
    Vfes_de25_edid_tb d;
    Chip chip;
    uint64_t ref = 0, sys = 0;
    Bench() {
        for (unsigned i = 0; i < 256; ++i) chip.edid[i] = uint8_t(i * 73 + 19);
        d.irq_n = 1; d.guard_reset_n = 0; d.reset_n = 0; d.setup_ready = 0;
        run(8); d.guard_reset_n = 1; d.reset_n = 1; run(8);
    }
    // 20 ns reference against a drifting 10.03 ns system clock.
    void ref_cycle() {
        for (int level : {0, 1}) {
            d.clk_ref = level; ref += 1000; d.eval();
            d.slave_low = chip.observe(d.scl, d.sda); d.eval();
            while (sys + 501 < ref) { sys += 501; d.clk_sys = !d.clk_sys; d.eval(); }
        }
    }
    void run(unsigned cycles) { while (cycles--) ref_cycle(); }
    void edge() { const auto was = d.clk_sys; do ref_cycle(); while (d.clk_sys == was); }
    // One bus access on the system clock alone, so back-to-back timing is exact.
    void sys_cycle() { d.clk_sys = 0; d.eval(); d.clk_sys = 1; d.eval(); }
    uint32_t read(unsigned address) {
        d.address = address; d.read = 1; sys_cycle(); d.read = 0;
        for (unsigned i = 0; i < 4 && !d.readdatavalid; ++i) {
            d.avm_readdatavalid = 1; d.avm_readdata = 0x80000001; sys_cycle(); d.avm_readdatavalid = 0;
        }
        check(d.readdatavalid, "read did not complete");
        return d.readdata;
    }
    void write(unsigned address, uint32_t value) {
        d.address = address; d.write = 1; d.writedata = value; sys_cycle(); d.write = 0;
        check(d.writeresponsevalid, "write did not complete");
    }
    uint32_t status() { return read(FES_DE25_SCANOUT_GUARD_EDID_STATUS_OFFSET); }
    unsigned result() { return status() & FES_DE25_SCANOUT_EDID_RESULT_MASK; }
    unsigned pass() { return (status() & FES_DE25_SCANOUT_EDID_PASS_MASK) >> 8; }
    void until(unsigned wanted, const char* what) {
        for (unsigned i = 0; i < 40000 && result() != wanted; ++i) run(100);
        check(result() == wanted, what);
    }
    void contents() {
        const uint32_t before = status();
        check(before & FES_DE25_SCANOUT_EDID_VALID, "not marked valid");
        for (unsigned i = 0; i < 256; i += 4) {
            write(FES_DE25_SCANOUT_GUARD_EDID_STATUS_OFFSET, i);
            const uint32_t word = read(FES_DE25_SCANOUT_GUARD_EDID_DATA_OFFSET);
            for (unsigned b = 0; b < 4; ++b)
                check(uint8_t(word >> 8 * b) == chip.edid[i + b], "EDID byte " + std::to_string(i + b));
        }
        check(status() == before, "status changed while idle");
        check(read(FES_DE25_SCANOUT_GUARD_FAULT_OFFSET) == 0, "EDID access faulted the guard");
    }
};

static void copies() {
    Bench b;
    b.run(5000);
    check(b.chip.starts == 0, "the bus was used before the setup block finished");
    b.chip.ready_after = 2;
    b.d.setup_ready = 1;
    b.until(FES_DE25_SCANOUT_EDID_RESULT_COMPLETE, "no EDID");
    b.contents();
    const std::vector<std::array<unsigned, 2>> wake{{0x96, 4}, {0xc4, 0}, {0xc9, 3}, {0xc9, 0x13}, {0xc9, 3}};
    check(b.chip.writes == wake, "register writes differ from HdmiWake()");
    const unsigned starts = b.chip.starts;
    b.run(200000);
    check(b.chip.starts == starts, "the bus must stay quiet after one pass");
    check((b.read(FES_DE25_SCANOUT_COMMAND_OFFSET) & ~0x80000001u) == FES_DE25_SCANOUT_EDID_SUPPORTED, "support bit");
    check(b.read(FES_DE25_SCANOUT_STATUS_OFFSET) == 0x80000001, "another register changed");
    b.d.guard_reset_n = 0; b.edge(); b.sys_cycle(); b.d.guard_reset_n = 1; b.sys_cycle();
    b.contents();
    b.write(FES_DE25_SCANOUT_GUARD_EPOCH_OFFSET, 7);
    b.contents();
    check(b.read(FES_DE25_SCANOUT_GUARD_EPOCH_OFFSET) == 7, "an EDID select changed the epoch");
    b.d.address = FES_DE25_SCANOUT_GUARD_EDID_DATA_OFFSET; b.d.write = 1; b.sys_cycle(); b.d.write = 0;
    check(b.read(FES_DE25_SCANOUT_GUARD_FAULT_OFFSET) == FES_DE25_SCANOUT_GUARD_FAULT_ACCESS, "data is read-only");
}

// The interrupt can arrive at any point. The transaction in progress must end
// in a STOP before `busy` lets the setup block see it, and nothing may follow.
static void hotplug() {
    for (unsigned at = 0; at < 60; ++at) {
        Bench b;
        b.d.setup_ready = 1;
        while (b.chip.edid_reads < 3) b.run(1);
        b.run(at * 97);
        const unsigned pass = b.pass();
        b.d.irq_n = 0;
        b.run(4);
        unsigned held = 0;
        while (b.d.busy) { b.run(1); check(++held < 4000, "the bus was never released"); }
        check(b.d.scl && b.d.sda && !b.chip.active && b.chip.starts == b.chip.stops, "bus not idle at release");
        const unsigned starts = b.chip.starts;
        b.run(20000);
        check(b.chip.starts == starts, "a transaction ran beside the setup block");
        b.d.setup_ready = 0; b.d.irq_n = 1; b.run(3000);
        check(b.chip.starts == starts, "a transaction ran during setup");
        for (auto& byte : b.chip.edid) byte ^= 0x5a;
        b.d.setup_ready = 1; b.run(1000);
        check(b.pass() == pass + 1 && !(b.status() & FES_DE25_SCANOUT_EDID_VALID), "a new pass must void the old bytes");
        b.until(FES_DE25_SCANOUT_EDID_RESULT_COMPLETE, "no EDID after a hotplug");
        b.contents();
    }
}

static void failures() {
    { Bench b; b.chip.connected = false; b.d.setup_ready = 1;
      b.until(FES_DE25_SCANOUT_EDID_RESULT_NONE, "a TV without EDID must be reported");
      b.run(200000);
      check(b.result() == FES_DE25_SCANOUT_EDID_RESULT_NONE && b.pass() == 2, "two passes, then stop");
      check(!(b.status() & FES_DE25_SCANOUT_EDID_VALID), "no EDID marked valid"); }
    { Bench b; b.chip.refuse_edid_byte = 9; b.d.setup_ready = 1;
      b.until(FES_DE25_SCANOUT_EDID_RESULT_NO_ACKNOWLEDGE, "a refused byte must be reported");
      b.chip.refuse_edid_byte = -1;
      b.until(FES_DE25_SCANOUT_EDID_RESULT_COMPLETE, "the second pass must recover");
      b.contents(); }
}

int main(int argc, char** argv) {
    Verilated::commandArgs(argc, argv);
    try { copies(); hotplug(); failures(); }
    catch (const std::exception& e) { std::fprintf(stderr, "FAIL: %s\n", e.what()); return 1; }
    std::puts("PASS: EDID copied over I2C and the serial link, hotplug at 60 points, missing and refused EDID");
}

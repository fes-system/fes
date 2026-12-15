// SPDX-License-Identifier: GPL-3.0-or-later
// cdi_m48t08 against the M48T08 data sheet: the RAM, the clock's counting
// and its calendar, and the R, W and ST bits.
//
// Prints PASS <name> or FAIL <name>: <detail> per check; exits 1 on a failure.
#include "Vcdi_m48t08.h"
#include "verilated.h"

#include <cstdint>
#include <cstdio>
#include <string>

namespace {

int failures = 0;

void equal(const std::string &name, uint32_t got, uint32_t want) {
    if (got == want) std::printf("PASS %s\n", name.c_str());
    else {
        std::printf("FAIL %s: got %08x, want %08x\n", name.c_str(), got, want);
        ++failures;
    }
}

constexpr unsigned CONTROL = 0x1ff8, SECONDS = 0x1ff9, MINUTES = 0x1ffa, HOURS = 0x1ffb, DAY = 0x1ffc, DATE = 0x1ffd,
                   MONTH = 0x1ffe, YEAR = 0x1fff;

struct Part {
    Vcdi_m48t08 top;
    void clock() {
        top.eval();
        top.clk = 1;
        top.eval();
        top.clk = 0;
        top.eval();
    }
    uint8_t access(unsigned addr, bool we, uint8_t data = 0) {
        top.cs = 1;
        top.we = we;
        top.addr = addr;
        top.wdata = data;
        unsigned waited = 0;
        do { clock(); ++waited; } while (!top.ack && waited < 8);
        if (!top.ack) { std::printf("FAIL no acknowledge at %04x\n", addr); ++failures; }
        const uint8_t got = top.rdata;
        top.cs = 0;
        top.we = 0;
        clock();
        return got;
    }
    uint8_t read(unsigned addr) { return access(addr, false); }
    void write(unsigned addr, uint8_t data) { access(addr, true, data); }
    void seconds(unsigned n) {
        for (unsigned k = 0; k < n; ++k) {
            top.second = 1;
            clock();
            top.second = 0;
            clock();
        }
    }
    // Year, month, date, day, hour, minute, second as BCD.
    void set(uint8_t y, uint8_t mo, uint8_t d, uint8_t day, uint8_t h, uint8_t mi, uint8_t s) {
        write(CONTROL, 0x80);
        write(YEAR, y); write(MONTH, mo); write(DATE, d); write(DAY, day);
        write(HOURS, h); write(MINUTES, mi); write(SECONDS, s);
        write(CONTROL, 0x00);
    }
    uint64_t now() {
        write(CONTROL, 0x40);
        const uint64_t t = uint64_t(read(YEAR)) << 48 | uint64_t(read(MONTH)) << 40 | uint64_t(read(DATE)) << 32 |
                           uint64_t(read(DAY)) << 24 | uint64_t(read(HOURS)) << 16 | uint64_t(read(MINUTES)) << 8 |
                           (read(SECONDS) & 0x7f);
        write(CONTROL, 0x00);
        return t;
    }
};

void same(const std::string &name, uint64_t got, uint64_t want) {
    if (got == want) std::printf("PASS %s\n", name.c_str());
    else {
        std::printf("FAIL %s: got %014llx, want %014llx\n", name.c_str(), (unsigned long long)got, (unsigned long long)want);
        ++failures;
    }
}

void ram() {
    Part part;
    for (unsigned a : {0u, 1u, 0x0fffu, 0x1000u, 0x1ff7u}) part.write(a, uint8_t(a * 7 + 3));
    bool ok = true;
    for (unsigned a : {0u, 1u, 0x0fffu, 0x1000u, 0x1ff7u}) ok = ok && part.read(a) == uint8_t(a * 7 + 3);
    equal("ram: five bytes across the array hold", ok, 1);
    part.write(YEAR, 0x55);
    equal("ram: the byte under the clock is not the year register", part.read(0x1ff7), uint8_t(0x1ff7 * 7 + 3));
}

void counting() {
    Part part;
    part.set(0x93, 0x04, 0x30, 0x05, 0x23, 0x59, 0x58);
    same("clock: as set", part.now(), 0x93043005235958ull);
    part.seconds(1);
    same("clock: one second", part.now(), 0x93043005235959ull);
    part.seconds(1);
    same("clock: midnight into a new month and day of the week", part.now(), 0x93050106000000ull);
    part.set(0x93, 0x02, 0x28, 0x07, 0x23, 0x59, 0x59);
    part.seconds(1);
    same("clock: 28 February 1993 to 1 March, day 7 to day 1", part.now(), 0x93030101000000ull);
    part.set(0x96, 0x02, 0x28, 0x01, 0x23, 0x59, 0x59);
    part.seconds(1);
    same("clock: 28 February 1996 to the 29th", part.now(), 0x96022902000000ull);
    part.set(0x99, 0x12, 0x31, 0x06, 0x23, 0x59, 0x59);
    part.seconds(1);
    same("clock: 31 December 99 to 1 January 00", part.now(), 0x00010107000000ull);
    part.set(0x00, 0x02, 0x28, 0x02, 0x23, 0x59, 0x59);
    part.seconds(1);
    same("clock: year 00 is a leap year", part.now(), 0x00022903000000ull);
    part.set(0x93, 0x06, 0x09, 0x04, 0x09, 0x09, 0x09);
    part.seconds(1);
    same("clock: nine seconds to ten", part.now(), 0x93060904090910ull);
}

void control() {
    Part part;
    part.set(0x93, 0x06, 0x15, 0x03, 0x12, 0x00, 0x00);
    part.write(CONTROL, 0x40);             // R
    part.seconds(5);
    equal("R: the registers hold while it is set", part.read(SECONDS), 0x00);
    equal("R: the control register reads it back", part.read(CONTROL), 0x40);
    part.write(CONTROL, 0x00);
    part.clock();
    equal("R: the clock went on underneath", part.read(SECONDS), 0x05);
    part.write(CONTROL, 0x80);             // W
    part.write(MINUTES, 0x30);
    part.seconds(3);
    equal("W: the written register holds while it is set", part.read(MINUTES), 0x30);
    part.write(CONTROL, 0x00);
    part.seconds(1);
    same("W: clearing it loads the clock", part.now(), 0x93061503123006ull);
    part.write(SECONDS, 0x80 | 0x06);      // ST
    part.seconds(10);
    equal("ST: the clock is stopped", part.read(SECONDS), 0x86);
    part.write(SECONDS, 0x06);
    part.seconds(2);
    equal("ST: and starts again", part.read(SECONDS), 0x08);
    part.write(CONTROL, 0x2a);
    equal("control: sign and calibration read back", part.read(CONTROL), 0x2a);
    part.write(CONTROL, 0x80);
    part.write(DAY, 0xff);
    equal("day: FT reads back, the unused bits read 0", part.read(DAY), 0x47);
    part.write(CONTROL, 0x00);
    part.write(MINUTES, 0x44);             // without W
    part.seconds(1);
    equal("a register written without W is replaced at the next update", part.read(MINUTES), 0x30);
}

}  // namespace

int main(int argc, char **argv) {
    Verilated::commandArgs(argc, argv);
    ram();
    counting();
    control();
    std::printf(failures ? "cdi_m48t08: %d failures\n" : "cdi_m48t08: PASS\n", failures);
    return failures ? 1 : 0;
}

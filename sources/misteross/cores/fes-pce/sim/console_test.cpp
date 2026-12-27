// SPDX-License-Identifier: GPL-2.0-or-later
// Boot through the hardware reset vector. Observe only external pins.
#include "Vpce_console.h"
#include "disc_program.h"
#include <array>
#include <cstdint>
#include <cstdio>
#include <fstream>
#include <stdexcept>
#include <vector>

using Bytes = std::vector<uint8_t>;

static void check(bool result, const char *why) {
    if (!result) throw std::runtime_error(why);
}

struct Console {
    Vpce_console dut;
    Bytes rom;
    unsigned delivered = 0, ticks = 0, writes = 0;
    explicit Console(const Bytes &image) : rom(image) {
        dut.clk = 0;
        dut.ce = 1;
        dut.pad = dut.usa = dut.sgx = dut.cd = 0;
        dut.sector_valid = dut.sector_data = dut.toc_we = 0;
        dut.toc_track = dut.toc_lba = dut.toc_data = 0;
        dut.reset = 1;
        dut.save_we = 1;
        dut.save_in = 0;
        dut.rom_ready = 1;
        dut.rom_size = rom.size();
        for (unsigned i = 0; i < 2048; ++i) {
            dut.save_addr = i;
            step();
        }
        dut.save_we = dut.reset = 0;
    }
    void step() {
        dut.rom_ready = (++ticks % 7 != 0); // exercise bus stalls
        dut.eval();
        dut.rom_data = rom.at(dut.rom_addr);
        dut.sector_valid = dut.request && ticks % 3 != 0;
        dut.sector_data = static_cast<uint8_t>(delivered * 17 + 3);
        dut.eval();
        if (dut.sector_valid && dut.sector_ready) {
            check(dut.lba == 7 && !dut.audio_sector, "unexpected sector request");
            ++delivered;
        }
        dut.clk = 1;
        dut.eval();
        if (dut.save_written) ++writes;
        dut.clk = 0;
        dut.eval();
    }
    unsigned saved(unsigned offset) {
        dut.reset = 1;
        dut.save_addr = offset;
        step();
        return dut.save_out;
    }
};

static void cartridge_banks() {
    // Each 8 KiB page is tagged with its index. Run in bank zero, sample
    // both sides of the split and report the mapped tags through backup RAM.
    for (unsigned size : {0x2000,0x40000,0x60000,0xc0000,0x100000,0x280000}) {
        Bytes code = {0x78,0xd4, 0xa9,0xff,0x53,1, 0xa9,0xf7,0x53,2,
                      0xa9,0x80,0x8d,7,0x18};
        Bytes expected;
        for (unsigned page = 0; page < (size == 0x280000 ? 4u : 1u); ++page) {
            code.insert(code.end(), {0x8d,uint8_t(0xf0+page),0xff}); // $1ff0..3 physical
            for (unsigned bank : {0x1f,0x20,0x3f,0x40,0x5f,0x60,0x7f}) {
                code.insert(code.end(), {0xa9,uint8_t(bank),0x53,4,0xad,0,0x50,
                                         0x8d,uint8_t(expected.size()),0x20});
                unsigned tag = bank % (size/8192);
                if (size == 0x60000) tag = bank < 64 ? bank % 32 : 32 + bank % 16;
                if (size == 0xc0000) tag = bank < 64 ? bank : 64 + bank % 32;
                if (size == 0x280000 && bank >= 64) tag = bank + 64 * page;
                expected.push_back(uint8_t(tag));
            }
        }
        code.insert(code.end(), {0x80,0xfe});
        code.resize(size, 0xff);
        code[8190] = 0; code[8191] = 0xe0;
        for (unsigned i = 4096; i < size; i += 8192) code[i] = uint8_t(i / 8192);
        Console c(code);
        for (int i = 0; i < 25000 && c.writes < expected.size(); ++i) c.step();
        check(c.writes == expected.size(), "HuCard mapper boot");
        for (unsigned i = 0; i < expected.size(); ++i)
            check(c.saved(i) == expected[i], "HuCard bank tag mismatch");
    }
    std::puts("HuCard mirroring, split 384/768 KiB and banked 2.5 MiB passed");
}

static void disc_boot() {
    Bytes code = disc_program();
    for (int sgx : {0,1}) {
        Console c(code);
        c.dut.sgx = sgx;
        c.dut.usa = sgx;
        c.dut.cd = 1;
        c.dut.pad = 0x42;
        c.dut.toc_we = 1;
        c.dut.toc_lba = 200;
        c.step();
        c.dut.toc_track = 1;
        c.dut.toc_lba = 0;
        c.dut.toc_data = 1;
        c.step();
        c.dut.toc_we = 0;
        for (int i = 0; i < 500000 && c.writes < 19; ++i) c.step();
        check(c.delivered == 2048 && c.writes == 19 && c.saved(11) == 0x5a, "CD boot completion");
        check(c.saved(0) == 0 && c.saved(1) == (sgx ? 0x55 : 0x66) &&
              c.saved(2) == 0x66 && c.saved(3) == 0x77, "RAM banks or BRAM protection");
        check(c.saved(4) == (sgx ? 0x3b : 0x7b) && c.saved(5) == (sgx ? 0x3d : 0x7d), "controller mux");
        check(c.saved(12) == c.saved(5) && c.saved(13) == (sgx ? 0x30 : 0x70) &&
              c.saved(14) == c.saved(13), "pad CLR and I/O read latch");
        check(c.saved(15) == 0 && c.saved(16) == 0xa6 && c.saved(19) == c.saved(1),
              "block transfers with internal I/O");
        check(c.saved(17) == (sgx ? 0xaa : 0x55) && c.saved(18) == (sgx ? 0x55 : 0xaa),
              "Super System Card region ID");
        check(c.saved(6) == 3 && c.saved(7) == 242 && (c.saved(10) & 0xf8) == 0xd8, "CD data/status");
        check((c.saved(8) & 4) && !(c.saved(9) & 4), "timer pending/ack");
    }
    std::puts("PC Engine + SuperGrafx: reset, mapper, RAM, pad, timer, SCSI and 2 KiB CD transfer passed");
}

static void hucard(const char *path) {
    std::ifstream input(path, std::ios::binary);
    Bytes image((std::istreambuf_iterator<char>(input)), {});
    check(image.size() == 32768, "need FES 32 KiB backup diagnostic");
    Console c(image);
    c.dut.pad = 1;
    constexpr int frame = 1365 * 262;
    for (int i = 0; i < frame * 4; ++i) c.step();
    std::array<unsigned,512> colors{};
    unsigned rising = 0;
    for (int i = 0; i < frame * 3; ++i) {
        auto last = int16_t(c.dut.audio_l);
        c.step();
        if (c.dut.pixel_ce && c.dut.de) ++colors.at(c.dut.grb);
        check(c.dut.audio_l == c.dut.audio_r, "stereo mismatch");
        if (last < 0 && int16_t(c.dut.audio_l) > 0) ++rising;
    }
    std::printf("FES HuCard: RGB pixels %u/%u/%u, %u audio periods, %u backup writes\n",
                colors[0x38], colors[0x1c0], colors[7], rising, c.writes);
    check(colors[0x38] == 3 * 64 * 48 && colors[0x1c0] == 3 * 64 * 48 &&
          colors[7] == 3 * 64 * 48, "missing or corrupt bars");
    check(rising == 24 || rising == 25, "wrong PSG pitch");
    check(c.saved(16) == 0x6d && c.saved(17) == 0xb3 &&
          c.saved(2046) == 0x29 && c.saved(2047) == 0xc5, "BRAM signature");
    c.dut.pad = 2;
    c.dut.reset = 0;
    unsigned writes = c.writes, green = 0;
    for (int i = 0; i < frame * 5; ++i) {
        c.step();
        if (i >= frame * 4 && c.dut.pixel_ce && c.dut.de && c.dut.grb == 0x1c0) ++green;
    }
    check(green == 64 * 48 + 64 && writes == c.writes, "BRAM readback after reset");
    std::puts("FES HuCard: readback after reset passed");
}

int main(int argc, char **argv) {
    cartridge_banks();
    disc_boot();
    if (argc > 1) hucard(argv[1]);
}

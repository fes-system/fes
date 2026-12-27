// SPDX-License-Identifier: GPL-2.0-or-later
#pragma once
#include <cstdint>
#include <vector>

// Synthetic System Card for the portable and FES shell tests.
inline std::vector<uint8_t> disc_program() {
    // Program mapped at E000. MPR0 = I/O, 1 = RAM, 2 = CD RAM,
    // 3 = backup RAM, 4 = Super System RAM, 5 = second work RAM bank.
    std::vector<uint8_t> code = {0x78,0xd4,0xd8, 0xa2,0xff,0x9a};
    auto map = [&](int reg, uint8_t bank) {
        code.insert(code.end(), {0xa9,bank,0x53,uint8_t(1 << reg)});
    };
    auto store = [&](uint16_t dest) {
        code.insert(code.end(), {0x8d,uint8_t(dest),uint8_t(dest >> 8)});
    };
    auto write = [&](uint16_t dest, uint8_t data) {
        code.insert(code.end(), {0xa9,data});
        store(dest);
    };
    auto copy = [&](uint16_t src, uint16_t dest) {
        code.insert(code.end(), {0xad,uint8_t(src),uint8_t(src >> 8)});
        store(dest);
    };
    map(0,0xff); map(1,0xf8); map(2,0x80); map(3,0xf7); map(4,0x68); map(5,0xf9);
    write(0x6000,0xab); // locked, must have no effect
    write(0x1807,0x80);
    write(0x2000,0x55); write(0xa000,0x66); write(0x8000,0x77);
    copy(0x2000,0x6001); copy(0xa000,0x6002); copy(0x8000,0x6003);
    write(0x1000,1); copy(0x1000,0x6004);
    write(0x1000,0); copy(0x1000,0x6005);
    copy(0x0800,0x600c); // ordinary reads replace the I/O buffer
    write(0x1000,2); copy(0x1000,0x600d);
    write(0x1000,3); copy(0x1000,0x600e);
    write(0x080f,0xa6);
    // TII from an internal port returns zero without updating the latch.
    code.insert(code.end(), {0x73,0x00,0x10,0x0f,0x60,1,0});
    copy(0x0800,0x6010);
    // Reads of the external CD interface and block writes still work.
    code.insert(code.end(), {0x73,0xc5,0x18,0x11,0x60,2,0});
    code.insert(code.end(), {0x73,0x00,0x20,0x0f,0x08,1,0});
    copy(0x0800,0x6013);
    write(0x0c00,0); write(0x0c01,1);
    write(0x1800,0x81);
    for (uint8_t b : {8,0,0,7,1,0}) {
        write(0x1801,b); write(0x1802,0x80); write(0x1802,0);
    }
    // Wait for DATA IN. TAI alternates $1808/$1809, so use a fixed
    // source loop instead to read the auto-acknowledging data port.
    code.insert(code.end(), {0xad,0x00,0x18,0x29,0xf8,0xc9,0xc8,0xd0,0xf7,0xa2,0});
    for (unsigned page = 0; page < 8; ++page)
        code.insert(code.end(), {0xad,8,0x18,0x9d,0,uint8_t(0x40+page),0xe8,0xd0,0xf7});
    copy(0x4000,0x6006); copy(0x47ff,0x6007);
    copy(0x1403,0x6008); write(0x0c01,0); write(0x1403,0); copy(0x1403,0x6009);
    copy(0x1800,0x600a);
    write(0x600b,0x5a);
    code.insert(code.end(), {0x80,0xfe});
    code.resize(8192,0xff);
    code[8190] = 0; code[8191] = 0xe0;
    return code;
}

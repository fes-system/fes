// SPDX-License-Identifier: GPL-2.0-or-later
#include "framebuffer_capture.h"

#include <cassert>
#include <cstdio>
#include <map>

using namespace dreamcast_framebuffer;

static constexpr uint32_t size_reg(unsigned words, unsigned rows, unsigned modulo) {
    return (words - 1) | ((rows - 1) << 10) | (modulo << 20);
}

struct Cursor {
    std::map<uint32_t, uint32_t> words;
    uint32_t addr = 0;
    void seek(uint32_t address) { addr = address; }
    uint32_t next() { auto word = words.at(addr); addr += 4; return word; }
    uint32_t at(uint32_t address) { seek(address); return next(); }
};

static bool invalid(uint32_t control, uint32_t size, uint32_t address) {
    try { (void)layout(control, size, address); }
    catch (const std::runtime_error&) { return true; }
    return false;
}

int main() {
    Cursor cursor{{{12, 5}, {16, size_reg(2, 2, 3)}, {20, 0x1600000},
                   {0x02600000, 0x07e0f800}, {0x02600004, 0xffff001f},
                   {0x02600010, 0xf80007e0}, {0x02600014, 0x001fffff}}};
    auto field = read_field(cursor);
    assert(field.bytes_per_pixel == 2 && field.parity() == 1 && field.base == 0x600000);
    assert(field.width() == 4 && field.rows == 2 && field.stride == 16);
    assert(rgb_field(cursor, field) == (std::vector<uint8_t>{255,0,0, 0,255,0, 0,0,255, 255,255,255,
                                                            0,255,0, 255,0,0, 255,255,255, 0,0,255}));

    field = layout(13, size_reg(1, 2, 2), 0x00000500);
    cursor.words = {{0x02000500, 0xff123456}, {0x02000508, 0xff000000}};
    assert(field.bytes_per_pixel == 4 && field.width() == 1 && field.stride == 8 && field.parity() == 0);
    assert(rgb_field(cursor, field) == (std::vector<uint8_t>{0x12,0x34,0x56, 0,0,0}));
    const auto sample = probe_field(cursor, field);
    assert(sample.nonzero_words == 32 && sample.checksum != Probe{}.checksum);
    cursor.words[0x02000500] = 0xaa000000;
    const auto black = probe_field(cursor, field);
    assert(black.nonzero_words == 0);
    cursor.words[0x02000500] = 0xbb000000;
    assert(probe_field(cursor, field).checksum == black.checksum);

    field = layout(9, size_reg(480, 239, 1), 0x01600000);
    assert(field.bytes_per_pixel == 3 && field.width() == 640 && field.stride == 1920 && field.parity() == 1);
    field = layout(9, size_reg(3, 2, 2), 0x00200000);
    cursor.words = {{0x02200000, 0x04030201}, {0x02200004, 0x08070605}, {0x02200008, 0x0c0b0a09},
                    {0x02200010, 0xff000000}, {0x02200014, 0x00000000}, {0x02200018, 0x00000000}};
    assert(rgb_field(cursor, field) == (std::vector<uint8_t>{3,2,1, 6,5,4, 9,8,7, 12,11,10,
                                                             0,0,0, 0,0,255, 0,0,0, 0,0,0}));
    assert(probe_field(cursor, field).nonzero_words > 32);
    assert(invalid(9, size_reg(3, 2, 1), 0x7fffec));
    assert(invalid(1, size_reg(3, 2, 1), 0));
    assert(invalid(0, size_reg(2, 2, 1), 0));
    assert(invalid(9, size_reg(2, 2, 1), 0));
    assert(invalid(5, size_reg(2, 2, 0), 0));
    assert(invalid(5, size_reg(2, 2, 1), 0x7ffffc));
    assert(invalid(5, size_reg(2, 2, 1), 0x02000000));
    assert(invalid(13, size_reg(1, 2, 1), 2));
    std::puts("PASS Dreamcast framebuffer RGB565, RGB888, XRGB8888, stride, bank and black-field decoding");
}

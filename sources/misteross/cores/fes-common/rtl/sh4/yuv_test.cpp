#include "Vfes_dreamcast_yuv.h"
#include <cassert>
#include <cstdint>
#include <cstdio>

static Vfes_dreamcast_yuv dut;
static unsigned cycle;
static void tick() {
    dut.clk = 1;
    dut.eval();
    dut.clk = 0;
    dut.eval();
    assert(++cycle < 2000000);
}

static uint32_t access(unsigned address, bool write = false, uint32_t data = 0) {
    dut.reg_valid = 1;
    dut.reg_address = address >> 2;
    dut.reg_wstrb = write ? 15 : 0;
    dut.reg_wdata = data;
    tick();
    assert(dut.reg_selected && dut.reg_rvalid == !write);
    dut.reg_valid = 0;
    return dut.reg_rdata;
}

static constexpr unsigned base = 0x5f8148, ctrl = 0x5f814c, count = 0x5f8150;

static void frame(unsigned start, unsigned width, unsigned height) {
    assert(access(base) == start);
    assert(access(ctrl) == ((height - 1) << 8 | (width - 1)));
    for (unsigned block = 0; block < width * height; ++block) {
        uint8_t bytes[384];
        for (unsigned i = 0; i < sizeof(bytes); ++i)
            bytes[i] = uint8_t(31 * i + 13 * block + (i >> 7));
        unsigned sent = 0, pairs = 0;
        while (sent != 96) {
            dut.in_valid = sent == 95 || cycle % 7 != 0;
            unsigned offset = sent * 4;
            dut.in_data = 0;
            for (unsigned i = 0; i < 4; ++i)
                dut.in_data |= uint32_t(bytes[offset + i]) << (8 * i);
            dut.out_ready = cycle % 5 > 1;
            dut.eval();
            if (dut.out_valid) {
                unsigned x = 2 * (pairs % 8), y = pairs / 8;
                unsigned uv = y / 2 * 8 + x / 2;
                unsigned luma = 128 + (y / 8 * 2 + x / 8) * 64 + y % 8 * 8 + x % 8;
                unsigned row = block / width * 16 + y;
                unsigned col = block % width * 16 + x;
                unsigned addr = start + 2 * (row * width * 16 + col);
                assert(dut.out_address == ((addr & 0x7fffff) >> 2));
                assert(dut.out_data == (bytes[uv] | unsigned(bytes[luma]) << 8 |
                       unsigned(bytes[64 + uv]) << 16 | unsigned(bytes[luma + 1]) << 24));
                if (dut.out_ready) ++pairs;
            }
            if (dut.in_ready && dut.in_valid) ++sent;
            tick();
            assert(bool(dut.complete) == (sent == 96 && block + 1 == width * height));
        }
        dut.in_valid = 0;
        assert(pairs == 128 && access(count) == block + 1 && !dut.complete);
    }
}

int main() {
    dut.reset = 1;
    tick();
    dut.reset = 0;
    access(ctrl, true, 0xe13);
    access(base, true, 0x798000);
    frame(0x798000, 20, 15);
    access(ctrl, true, 0x101);
    access(base, true, 0x7fff00);
    assert(access(count) == 0);
    frame(0x7fff00, 2, 2);
    frame(0x7fff00, 2, 2);
    access(ctrl, true, 0x1000000);
    assert(!dut.in_ready);
    access(ctrl, true, 0);
    frame(0x7fff00, 1, 1);
    std::puts("PASS YUV420 movie, quadrant packing, stalls, VRAM wrap, count, restart and interrupt");
}

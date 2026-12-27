// SPDX-License-Identifier: GPL-2.0-or-later
// Drive the public video bus. All patterns are generated here, no ROM needed.
#include "Vpce_video.h"
#include "verilated.h"

#include <cstdio>
#include <cstdlib>

namespace {
constexpr unsigned line_ticks = 1365;
constexpr unsigned frame_ticks = line_ticks * 262;
constexpr unsigned vdc2 = 0x10;
constexpr unsigned first_line = 20;
constexpr unsigned first_dot = 48;

void require(bool ok, const char* message) {
    if (!ok) {
        std::fprintf(stderr, "video: %s\n", message);
        std::exit(1);
    }
}

struct Video {
    Vpce_video dut;
    bool pixel_ce = false;

    explicit Video(bool super = false) {
        dut.sgx = super;
        dut.sel = dut.we = dut.st_imm = dut.ce = 0;
        dut.addr = dut.wdata = 0;
        dut.reset = 1;
        edge();
        dut.reset = 0;
    }
    void clock_edge() {
        dut.clk = 0;
        dut.eval();
        dut.clk = 1;
        dut.eval();
    }
    void edge() {
        clock_edge();
        pixel_ce = dut.pixel_ce;
#ifdef PCE_SINGLE_READ_VRAM
        // Preserve the pixel strobe sampled on the logical edge. Leave
        // the next physical edge free for a deferred VRAM access, even
        // when this was a CPU-only cycle.
        const bool selected = dut.sel, enabled = dut.ce;
        const bool active = dut.de, hs = dut.hsync, vs = dut.vsync;
        const unsigned color = dut.grb;
        dut.sel = dut.ce = 0;
        clock_edge();
        require(!dut.pixel_ce && dut.de == active && dut.hsync == hs &&
                dut.vsync == vs && dut.grb == color, "spare VRAM clock changed video");
        dut.sel = selected;
        dut.ce = enabled;
#endif
    }
    void run(unsigned ticks) {
        dut.ce = 1;
        for (unsigned i = 0; i < ticks; i++)
            edge();
        dut.ce = 0;
    }
    void write(unsigned addr, unsigned data, bool immediate = false) {
        dut.sel = dut.we = 1;
        dut.st_imm = immediate;
        dut.addr = addr;
        dut.wdata = data;
        edge();
        dut.sel = dut.we = dut.st_imm = 0;
    }
    unsigned read(unsigned addr) {
        dut.addr = addr;
        dut.sel = 1;
        dut.eval();
        unsigned data = dut.rdata;
        edge();
        dut.sel = 0;
        return data;
    }
    void reg(unsigned index, unsigned data, unsigned base = 0) {
        write(base, index);
        word(data, base);
    }
    void word(unsigned data, unsigned base = 0) {
        write(base + 2, data);
        write(base + 3, data >> 8);
    }
    void seek(unsigned address, unsigned base = 0) {
        reg(0, address, base);
        write(base, 2);
    }
    unsigned read_word(unsigned base = 0) {
        unsigned lo = read(base + 2);
        return lo | (read(base + 3) << 8);
    }
    unsigned peek(unsigned address, unsigned base = 0) {
        reg(1, address, base);
        write(base, 2);
        return read_word(base);
    }
    void palette(unsigned index, unsigned data) {
        write(0x402, index);
        write(0x403, index >> 8);
        write(0x404, data);
        write(0x405, data >> 8);
    }
    void identity_colors() {
        for (unsigned i = 0; i < 512; i++)
            palette(i, i);
    }
    void screen(unsigned width, unsigned height, unsigned base = 0) {
        reg(10, 0x0202, base);
        reg(11, 0x0400 | (width / 8 - 1), base);
        reg(12, 0x0f02, base);
        reg(13, height - 1, base);
        reg(14, 3, base);
    }
    template<class Pattern>
    void tile(unsigned code, Pattern f, unsigned base = 0) {
        seek(code * 16, base);
        for (unsigned pair = 0; pair < 2; pair++)
            for (unsigned y = 0; y < 8; y++) {
                unsigned planes = 0;
                for (unsigned x = 0; x < 8; x++) {
                    unsigned bits = f(x,y) >> (2 * pair);
                    planes |= (bits & 1) << (7-x);
                    planes |= ((bits >> 1) & 1) << (15-x);
                }
                word(planes, base);
            }
    }
    template<class Pattern>
    void sprite(unsigned code, Pattern f, unsigned base = 0) {
        seek(code * 64, base);
        for (unsigned plane = 0; plane < 4; plane++)
            for (unsigned y = 0; y < 16; y++) {
                unsigned bits = 0;
                for (unsigned x = 0; x < 16; x++)
                    bits |= ((f(x,y) >> plane) & 1) << (15-x);
                word(bits, base);
            }
    }
    template<class Expected>
    void check_frame(unsigned width, unsigned height, unsigned div,
                     unsigned lines, Expected expected, bool alternate = false) {
        unsigned pixels = 0;
        dut.ce = 1;
        for (unsigned y = 0; y < lines; y++)
            for (unsigned t = 0; t < line_ticks; t++) {
                if (alternate) {
                    const unsigned last = dut.grb;
                    const bool active = dut.de;
                    dut.ce = 0;
                    edge();
                    require(!pixel_ce && dut.grb == last && dut.de == active,
                            "pause between master ticks");
                    dut.ce = 1;
                }
                edge();
                bool draw = (t + 1) % div == 0;
                require(pixel_ce == draw, "dot divider or line period");
                if (!draw)
                    continue;
                require(dut.hsync == (t < 96), "horizontal sync");
                require(dut.vsync == (y < 3), "vertical sync");
                unsigned x = t / div - first_dot;
                unsigned row = y - first_line;
                require(dut.de == (x < width && row < height), "active area");
                if (!dut.de)
                    continue;
                unsigned wanted = expected(x,row);
                if (dut.grb != wanted) {
                    std::fprintf(stderr, "video: (%u,%u) got %03x want %03x\n",
                                 x, row, dut.grb, wanted);
                    std::exit(1);
                }
                pixels++;
            }
        dut.ce = 0;
        require(pixels == width * height, "clipped frame");
    }
};

void bus_and_dma() {
    Video v;
    require(v.read(0x18) == 0, "plain machine VDC alias");
    v.palette(511, 0x1a5);
    v.write(0x7fc, 0x5a);
    v.write(0x7fd, 0);
    v.write(0x402, 255);
    v.write(0x403, 1);
    require(v.read(0x404) == 0xa5 && v.read(0x405) == 255, "VCE read");
    require(v.read(0x404) == 0x5a && v.read(0x405) == 254, "VCE wrap");

    // High-only and low-only updates preserve the other byte, including
    // adjacent transfers with no idle edge on the CPU port.
    v.palette(34, 0x199);
    v.write(0x402, 34);
    v.write(0x404, 0x77);
    require(v.read(0x404) == 0x77 && v.read(0x405) == 255, "VCE low update");
    v.write(0x402, 34);
    v.write(0x405, 0);
    v.write(0x402, 34);
    require(v.read(0x404) == 0x77 && v.read(0x405) == 254, "VCE high update");

    const unsigned strides[] = {1,32,64,128};
    for (unsigned i = 0; i < 4; i++) {
        v.reg(5, i << 11);
        v.seek(0x500);
        v.word(0x1500 + i);
        v.word(0x6200 + i);
        require(v.peek(0x500) == 0x1500 + i, "MARR prefetch");
        require(v.read_word() == 0x6200 + i, "VRR increment");
        require(v.peek(0x500 + strides[i]) == 0x6200 + i, "VWR increment");
    }
    v.reg(5, 0);
    v.seek(0x1200);
    for (unsigned i = 0; i < 10; i++)
        v.word(0x9900 + i);
    v.reg(15, 6); // source backwards, destination forwards, completion IRQ
    v.reg(16, 0x1209);
    v.reg(17, 0x2000);
    v.reg(18, 9);
    v.run(12); // three dots, second source read has just completed
    require(v.read(0) == 0 && !v.dut.irq, "early DMA completion");
    require(v.peek(0x1205) == 0x9905, "CPU prefetch during DMA");
    v.run(22*4);
    require(v.dut.irq && v.read(0) == 0x10, "DMA completion");
    require(!v.dut.irq && v.read(0) == 0, "status acknowledge");
    for (unsigned i = 0; i < 10; i++)
        require(v.peek(0x2000+i) == 0x9909-i, "VRAM copy");
    v.reg(15, 8);
    v.reg(16, 0x1200);
    v.reg(17, 0x3008);
    v.reg(18, 8);
    v.run(18*4);
    require(!v.dut.irq && v.read(0) == 0, "masked DMA");
    for (unsigned i = 0; i < 9; i++)
        require(v.peek(0x3008-i) == 0x9900+i, "decreasing destination");
}

void active_bus() {
    Video v;
    v.write(0x400, 2); // two master ticks per dot
    v.screen(32,8);
    v.reg(5, 0x80);
    v.palette(5, 0x1b7);
    v.palette(12, 0x074);
    v.tile(128, [](unsigned, unsigned) { return 5; });
    v.tile(129, [](unsigned, unsigned) { return 12; });
    v.seek(0);
    for (unsigned i = 0; i < 4; i++)
        v.word(128 + (i & 1));
    v.seek(0x6000);
    v.run(first_line * line_ticks + first_dot * 2);

    // Every CPU transfer below also clocks the display. Align MARR high
    // with the BAT fetch for the second tile (dot 4 of the active line).
    v.dut.ce = 1;
    v.word(0x1468);
    v.word(0xa35f);
    v.word(0x91bd);
    v.edge();
    v.reg(1, 0x6000);
    require(v.pixel_ce && v.dut.de && v.dut.grb == 0x1b7, "MARR during display");
    v.write(0, 2);
    require(v.read_word() == 0x1468 && v.read_word() == 0xa35f &&
            v.read_word() == 0x91bd, "VRR prefetch during display");
    v.edge();
    require(v.pixel_ce && v.dut.de && v.dut.grb == 0x074, "tile after CPU fetches");
    v.dut.ce = 0;
}

unsigned pattern(unsigned code, unsigned x, unsigned y) {
    return (5*code + 3*x + 7*y) & 15;
}

void backgrounds() {
    Video v;
    v.identity_colors();
    v.reg(9, 0x60); // 128 x 64 BAT
    for (unsigned i = 0; i < 8; i++)
        v.tile(512+i, [i](unsigned x, unsigned y) { return pattern(i,x,y); });
    v.seek(0);
    for (unsigned i = 0; i < 8192; i++)
        v.word((((i/128 + i) & 15) << 12) | (512 + ((i + i/128*3) & 7)));
    v.reg(5, 0x8c);
    v.reg(6, 64+4);
    v.reg(7, 1019);
    v.reg(8, 509);
    const unsigned widths[] = {256,320,512,512};
    const unsigned divs[] = {4,3,2,2};
    for (unsigned i = 0; i < 4; i++) {
        unsigned lines = i == 2 ? 263 : 262;
        v.write(0x400, i | (lines == 263 ? 4 : 0));
        v.screen(widths[i], 224);
        v.check_frame(widths[i], 224, divs[i], lines,
            [](unsigned x, unsigned y) {
                unsigned sx = (x + 1019) % 1024;
                unsigned sy = (y + 509) % 512;
                unsigned col = sx / 8, row = sy / 8;
                unsigned pen = pattern((col + 3*row) & 7, sx%8, sy%8);
                return pen ? (((row + col) & 15) << 4) + pen : 0;
            }, i == 1);
        require(v.dut.irq && v.read(0) == 0x24, "RCR and vertical blank");
        require(!v.dut.irq, "IRQ release");
    }

    // One active scanline after a BYR write takes the supplied row directly.
    v.write(0x400, 0);
    v.run((first_line+4) * line_ticks);
    require(!v.dut.irq, "early raster IRQ");
    v.run(1);
    require(v.dut.irq && v.read(0) == 4, "raster IRQ line");
    v.reg(7, 0);
    v.reg(8, 7);
    v.run(line_ticks - 1 + (first_dot+1)*4);
    require(v.pixel_ce && v.dut.de && v.dut.grb == pattern(0,0,7),
            "scroll reload");
    v.edge();
    require(!v.pixel_ce && v.dut.de && v.dut.grb == pattern(0,0,7),
            "clock enable hold");
}

void palette_modes() {
    Video v;
    v.screen(8,8);
    v.reg(5, 0x80);
    v.seek(0);
    v.word(128);
    v.tile(128, [](unsigned, unsigned) { return 11; });
    v.identity_colors();
    v.reg(9, 3);
    v.check_frame(8,8,4,262,[](unsigned, unsigned) { return 3; });
    v.reg(9, 0x83);
    v.check_frame(8,8,4,262,[](unsigned, unsigned) { return 8; });
    v.palette(8, 0x1c0);
    v.write(0x400, 0x80);
    v.check_frame(8,8,4,262,[](unsigned, unsigned) { return 0x124; });
}

void sprites() {
    Video v;
    v.identity_colors();
    v.screen(256,64);
    v.tile(128, [](unsigned x, unsigned) { return x % 2 ? 5 : 0; });
    v.seek(0);
    for (unsigned i = 0; i < 32*8; i++)
        v.word(0x4080);
    for (unsigned i = 0; i < 4; i++)
        v.sprite(128+i, [i](unsigned x, unsigned y) { return pattern(i,x,y); });
    v.sprite(140, [](unsigned, unsigned) { return 7; });
    v.seek(0x7000);
    for (unsigned i = 0; i < 64; i++) {
        v.word(i == 1 ? 66 : i < 17 ? 64 : 0);
        v.word(32 + (i == 0 ? 0 : i == 1 ? 4 : i == 2 ? 48 : 220));
        v.word((i == 0 ? 128 : 140) * 2);
        v.word(i == 0 ? 0x9982 : i == 1 ? 0x0083 : 0x0006);
    }
    v.reg(5, 0xc3);
    v.reg(15, 1);
    v.reg(19, 0x7000);
    constexpr unsigned end_sat = (first_line + 64 + 3) * line_ticks;
    v.run(end_sat);
    require(!v.dut.irq && v.read(0) == 0, "early SATB completion");
    v.run(1);
    require(v.dut.irq && v.read(0) == 8, "SATB DMA completion");
    require(!v.dut.irq, "SATB IRQ acknowledge");
    v.run(frame_ticks - end_sat - 1);
    v.check_frame(256,64,4,262,[](unsigned x, unsigned y) {
        unsigned bg = x % 2 ? 0x45 : 0;
        if (x < 32 && y < 32) {
            unsigned sx = 31-x, sy = 31-y;
            unsigned pen = pattern(sy/16*2 + sx/16,sx%16,sy%16);
            if (pen)
                return 0x120 + pen;
        }
        if (x >= 4 && x < 20 && y >= 2 && y < 18)
            return 0x137u;
        if (y < 16 && ((x >= 48 && x < 64) || (x >= 220 && x < 236)) && !bg)
            return 0x167u;
        return bg;
    });
    require(v.dut.irq && (v.read(0) & 0xb) == 3, "sprite zero hit and overflow");
    require(!v.dut.irq, "sprite IRQ acknowledge");

    // Change SAT RAM without updating SATB. Auto-transfer at the end of
    // this frame should replace the old sprites for the following one.
    v.seek(0x7000);
    for (unsigned i = 0; i < 64; i++) {
        v.word(64);
        v.word(i == 0 ? 24 : i == 16 ? 52 : 32 + 128);
        v.word(140 * 2);
        v.word(i == 0 ? 0x3081 : 0x0085);
    }
    for (unsigned i = 1; i < 4; i++)
        v.sprite(136 + i*2, [](unsigned, unsigned) { return 7; });
    v.sprite(136, [](unsigned, unsigned) { return 7; });
    v.reg(15, 0x11);
    v.reg(5, 0x43);
    v.write(0x400, 2);
    v.screen(512,64);
    v.run(frame_ticks);
    require((v.read(0) & 8) != 0, "automatic SATB DMA");
    v.check_frame(512,64,2,262,[](unsigned x, unsigned y) {
        if (x < 8)
            return 0x117u; // left-clipped 16x64
        if (x >= 128 && x < 144 && y < 16)
            return 0x157u;
        return 0u; // sprite 16 at x=20 missed the line limit
    }, true);
    require((v.read(0) & 0x0b) == 0x0a, "overflow without sprite zero hit");
}

void supergrafx() {
    Video v(true);
    require(v.read(0x18) == 255 && v.read(0x29) == 0x11, "VPC reset decode");
    v.write(0xe, 1);
    v.write(0, 0, true);
    v.write(2, 0x34, true);
    v.write(3, 0x12, true);
    v.write(0, 2, true);
    v.write(2, 0xa7, true);
    v.write(3, 0x61, true);
    v.seek(0x1234);
    v.word(0x55aa);
    require(v.peek(0x1234) == 0x55aa && v.peek(0x1234,vdc2) == 0x61a7,
            "ST0-2 steering and direct stores");
    v.identity_colors();
    for (unsigned base : {0u,vdc2}) {
        v.screen(64,16,base);
        v.tile(128, [base](unsigned x, unsigned) { return base ? 5 : (x ? 2 : 0); },base);
        v.seek(0,base);
        for (unsigned i = 0; i < 64; i++)
            v.word(128,base);
        v.reg(5, 0x80,base);
    }
    v.write(0x0a, 64+16);
    v.write(0x0c, 64+32);
    v.write(0x08, 0x21);
    v.write(0x09, 0x30);
    v.check_frame(64,16,4,262,[](unsigned x, unsigned) {
        if (x < 16)
            return x % 8 ? 2 : 0;
        if (x < 32)
            return 5;
        return x % 8 ? 2 : 5;
    });
    v.write(0x0a, 64+32);
    v.write(0x0c, 64+16);
    v.write(0x08, 0x02);
    v.write(0x09, 0x01);
    v.check_frame(64,16,4,262,[](unsigned x, unsigned) {
        return x < 16 ? 5 : x < 32 && x % 8 ? 2 : 0;
    });

    // Overlapping planes with a sprite only on A, only on B, and on
    // both. Priority acts on each VDC's already resolved 9-bit output.
    v.write(0xa, 0);
    v.write(0xc, 0);
    for (unsigned base : {0u,vdc2}) {
        v.sprite(128, [base](unsigned, unsigned) { return base ? 7 : 6; },base);
        v.seek(0x7000,base);
        for (unsigned i = 0; i < 64; i++) {
            v.word(i ? 0 : 64,base);
            v.word(base ? 40 : 32,base);
            v.word(256,base);
            v.word(0x80,base);
        }
        v.reg(19,0x7000,base);
        v.reg(5,base ? 0xc8 : 0xc0,base);
    }
    v.run(frame_ticks);
    require(v.dut.irq && v.read(0) == 0, "first VDC masked");
    require(v.dut.irq && (v.read(vdc2) & 0x20) && !v.dut.irq, "second VDC IRQ");
    for (unsigned mode = 0; mode < 4; mode++) {
        v.write(9, (mode << 6) | 0x30);
        v.check_frame(64,16,4,262,[mode](unsigned x, unsigned) {
            if (x < 8)
                return mode == 2 ? 5 : 0x106;
            if (x < 16)
                return 0x106;
            if (x < 24)
                return mode == 1 || x % 8 == 0 ? 0x107 : 2;
            return x % 8 ? 2 : 5;
        }, mode == 2);
    }
}

} // namespace

int main(int argc, char **argv) {
    Verilated::commandArgs(argc, argv);
    bus_and_dma();
    active_bus();
    backgrounds();
    palette_modes();
    sprites();
    supergrafx();
    std::puts("PASS pce_video: VRAM, DMA, palette, timing, scrolling, sprites, SGX");
    return 0;
}

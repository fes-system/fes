// No captured bytes or external ROMs are needed for these regressions.
#include "bench.hpp"
#include <cstring>
#include <iostream>

static void parser_test() {
    std::string bytes(64 + 3*24, '\0');
    auto word = [&](unsigned index, uint32_t value) {
        for (int i = 0; i < 4; ++i) bytes[index*4+i] = char(value >> (i*8));
    };
    auto parse = [&](unsigned limit = 0, bool fifo_only = false) {
        std::istringstream input(bytes);
        return read_capture(input, limit, fifo_only);
    };
    word(0, 0x564f4f44);
    word(1, 1); word(2, 1); word(3, 4); word(4, 4); word(5, 1);
    word(11, 3);
    word(19, 0x120); word(20, 0xcafe); word(21, 100);
    word(24, 2); word(25, 0x400000); word(27, 1);
    word(30, 4); word(31, 0x800000); word(33, 2);
    auto trace = parse();
    check(trace.total == 103 && trace.writes.size() == 103 && trace.writes[99].data == 0xcafe &&
          trace.writes[100].addr == 0x400000 && trace.writes[102].record == 2, "repeat decoding");
    Bench b(true);
    b.run(trace.writes);
    word(11, 0);
    check(parse(1).writes.size() == 100, "unknown record count or RLE prefix");
    const auto valid = bytes;
    auto reject = [&](unsigned prefix = 1) {
        bool rejected = false;
        try { parse(prefix); } catch (const std::runtime_error&) { rejected = true; }
        check(rejected, "malformed capture accepted");
        bytes = valid;
    };
    // Include errors beyond a requested prefix and overflow before expansion.
    for (auto [index, value] : std::initializer_list<std::pair<unsigned, unsigned>>{
             {0, 0}, {1, 2}, {2, 2}, {3, 2}, {4, 2}, {5, 2}, {7, 1}, {11, 2}, {14, 1},
             {18, 1}, {18, 6}, {18, 256}, {19, 2}, {19, 0x1000000},
             {21, 0}, {21, 0xffffffff}, {25, 0}, {31, 0x400000}, {33, 0}}) {
        word(index, value);
        reject();
    }
    word(3, 2); word(4, 2);
    check(parse(0, true).total == 103, "FIFO transport depended on memory geometry");
    bytes = valid;
    reject(4);
    for (auto len : {61, 64, 82, 135}) {
        bytes.resize(len);
        reject();
    }
}

static void bar_test() {
    std::string bytes(24, char(0xff));
    auto word = [&](int offset, uint32_t v) {
        for (int i=0; i<4; ++i) bytes[offset+i] = char(v>>(8*i));
    };
    word(0,0x114);
    word(4,0x10);
    word(12,0x432100);
    word(16,0x1234dead);
    std::istringstream input(bytes);
    auto trace = read_bar(input,2);
    check(trace.total==2 && trace.writes[1].record==1 && trace.writes[1].addr==0x432100 &&
          trace.writes[1].data==0x1234dead, "BAR byte order");
    auto reject = [&](unsigned count) {
        std::istringstream bad(bytes);
        try { read_bar(bad,count); } catch (const std::runtime_error&) { return; }
        throw std::runtime_error("accepted invalid BAR stream");
    };
    reject(0);
    reject(16777217);
    reject(3);
    for (unsigned h : {1u,2u}) {
        word(20,h == 1 ? 0xffff : 0xffff0000);
        std::istringstream half(bytes);
        check(read_bar(half,2).writes[1].halves == h, "BAR halfword");
    }
    word(20,0xff);
    reject(2);
    word(20,0xffff);
    word(12,0x800000);
    reject(2);
    std::istringstream prefix(bytes);
    check(read_bar(prefix,1).total==1 && prefix.tellg()==12, "BAR prefix overread");
    word(20,0xffffffff);
    word(12,0x400001);
    reject(2);
    word(12,0x1000000);
    reject(2);
    bytes.pop_back();
    reject(2);
}

static void setup_test() {
    // All 30 fixed setup slots, sequentially and across the chip selects.
    Stream params;
    for (unsigned i=0; i<480; ++i)
        params.push_back({(((i/30)%3)<<10) + 8 + 4*(i%30), i*0x51e3001du});
    Bench b;
    b.run(params,false);
    b.require_success(params);
    check(b.cycles <= params.size()+6 && !b.host_stalls && !b.busy(), "setup throughput");
    // The final Y write must participate in the immediately following
    // triangle's vertex order check. Reset must discard a pending update.
    Stream bad = {{0x110,0x200}, {0x0c,0}, {0x14,0}, {0x1c,0}, {0x14,16}, {0x80,0}};
    b.reset();
    b.run(bad,false);
    check(b.dut.fault && b.dut.fault_addr==0x80, "stale vertex order");
    b.reset();
    const Stream pending = {{0x14,16}};
    while (!b.issued && b.cycles<8) b.tick(pending,false,true,true,0);
    check(b.issued == 1 && !b.dut.occupancy && b.busy(), "missing pending setup");
    b.reset();
    const Stream clean = {{0x110,0x200}, {0x80,0}};
    b.run(clean,false);
    b.require_success(clean);
}

static void fifo_test() {
    Stream writes;
    for (unsigned i = 0; i < 8192; ++i)
        writes.push_back({(i * 132217u) & 0xfffffc, i * 0x9e3779b9u});
    Bench b(true);
    b.run(writes);
    check(b.high_water == 64 && b.host_stalls && !b.ram.beats, "FIFO did not fill, stall and drain");
}

static void depth_lfb_test() {
    Stream s = {{0x614,0xd8}, {0x514,0x8f}, {0x432100,0x1234dead},
                {0x52be3c,0xabcd0123}, {0x128,0}, {0x214,0xa8},
                {0x114,0x1f}, {0x432100,0x56789abc}, {0x400000,0x43210000}};
    for (bool stress : {false,true}) {
        Bench b;
        b.run(s,stress);
        b.require_success(s);
        verify_pixels(s,b);
        const auto z = b.ram.fb.begin()+2*surface;
        unsigned last = 599*832+798;
        check(z[0]==0 && z[1]==0x4321 && z[100*640+128]==0x9abc &&
              z[100*832+128]==0xdead && z[last-1]==untouched && z[last]==0x0123 &&
              z[last+1]==0xabcd && z[last+2]==untouched, "packed depth stride or lanes");
    }
}

static void lfb_test() {
    Stream s = {{0x110,0}, {0x514,0x80}, {0x432100,0x1234dead}};
    for (unsigned i=0; i<8; ++i)
        s.push_back({0x400000+4*i, 0x12340000+i});
    s.insert(s.end(), {{0x114,0x10}, {0x400000+479*2048+1276,0xabcd0123},
                       {0x128,0}, {0x114,0}, {0x400000,0x07e0f800}});
    Bench b;
    b.run(s);
    b.require_success(s);
    verify_pixels(s,b);
    check(b.ram.fb[100*640+128]==0xdead && b.ram.fb[100*640+129]==0x1234 &&
          b.ram.fb[surface]==0xf800 && b.ram.fb[surface+1]==0x07e0 &&
          b.ram.fb[2*surface-1]==0xabcd, "LFB stride, lanes or swap");
}

static void clear_test() {
    Stream commands = {
        {0x110, 0x4601}, {0x118, (13 << 16) | 51}, {0x11c, (5 << 16) | 19},
        {0x148, 0x00ff00}, {0x130, 0xdeadbeef}, {0x124, 0}, {0x128, 0},
        {0x110, 0x4201}, {0x148, 0xff0000}, {0x124, 0},
        {0x118, (8 << 16) | 8}, {0x124, 0}, {0x120, 0}
    };
    Bench b;
    b.run(commands);
    b.require_success(commands);
    verify_pixels(commands, b);
    check(b.front() == 1 && b.ram.beats == 3*4*14 && b.ram.pixels == 3*38*14 && b.ram.stalls,
          "clear, swap or mask count");
    check(b.ram.aw_first && b.ram.w_first, "both AXI write channel orders must occur");
    Memory expected(fb_words, untouched);
    for (unsigned y = 5; y < 19; ++y)
        for (unsigned x = 13; x < 51; ++x) {
            unsigned i = width*y + x;
            expected[i] = 0xf800;
            expected[i + surface] = 0x07e0;
            expected[i + 2*surface] = 0xbeef;
        }
    check(b.ram.fb == expected, "clipped RGB+Z fill overwrote guards or selected wrong buffer");
}

static uint32_t ieee(float value) {
    uint32_t bits;
    std::memcpy(&bits, &value, sizeof(bits));
    return bits;
}

static void blended_test() {
    // Red at alpha 128 over blue. Switch to an intensity map for
    // saturated addition and destination-colour modulation.
    Stream s = {{0x110,0x4201}, {0x118,4}, {0x11c,4}, {0x148,255}, {0x124,0},
                {8,0}, {12,0}, {16,64}, {20,0}, {24,0}, {28,64},
                {0x104,0x0542610a}, {0x10c,0x45110}, {0x20,255<<12}, {0x30,128<<12}, {0x80,0}};
    auto verify = [](const Stream& commands, unsigned pixel) {
        Bench b;
        b.run(commands);
        b.require_success(commands);
        verify_pixels(commands,b);
        check(b.ram.fb[surface]==pixel && b.ram.fb[surface+3]==31 &&
              b.ram.dst_reads, "destination blend or coverage");
    };
    verify(s,0x800f);
    s.insert(s.end(),{{0x104,0x0d420019}, {0x300,0x8c261300}, {0x800000,0x80808080},
                      {0x10c,0x44410}, {0x80,0}});
    verify(s,0xfc1f);
    s.insert(s.end(),{{0x10c,0x40210}, {0x80,0}});
    verify(s,0x8210);
    // The left lane has zero alpha. Both lanes must update depth even
    // though only the right lane writes colour.
    s.insert(s.end(),{{0x10c,0x45110}, {0x110,0x46f1},
                      {0x2c,123<<12}, {0x30,0}, {0x50,255<<12}, {0x104,0x0142610a}, {0x80,0}});
    Bench mixed;
    mixed.run(s);
    mixed.require_success(s);
    verify_pixels(s,mixed);
    check(mixed.ram.fb[surface]==0x8210 && mixed.ram.fb[surface+1]==0xf800 &&
          mixed.ram.fb[2*surface]==123 && mixed.ram.fb[2*surface+1]==123, "transparent Z strobes");
}

// The same physical beat can be cached in different permutations. Walk
// all eight row widths with signed coordinates, fractional alpha and
// alternating clamped / wrapped axes. Compare the entire memory image.
static void word_pipeline_test() {
    for (unsigned format : {11u,14u}) {
        Stream s = {{0x110,0x80321}, {0x118,640}, {0x11c,480}, {0x148,0x604080},
                    {0x124,0}, {0x104,0x0c000035}, {0x10c,0x45110}, {0x108,9},
                    {0x12c,0x401020}, {0x30,71<<12}, {0x30c,1},
                    {0xb34,0x80ff0000}, {0xb38,0x8000ff00},
                    {0xb34,0x810000ff}, {0xb38,0x81ffffff}};
        for (unsigned level=0;level<8;++level) {
            unsigned width=256>>level;
            unsigned mode=0x8c26100f | (format<<8);
            s.insert(s.end(),{{0x300,mode},{0x304,level*0x104}});
            for (unsigned y=0;y<std::min(16u,width);++y) {
                for (unsigned x=0;x<std::min(20u,width);x+=2) {
                    unsigned bits = (x*29+y*17)&255;
                    unsigned value = format==11 ? (0x83e0001fu ^ (bits*0x810081u)) :
                                     ((bits<<24) | ((x+1)&3)<<16 | ((255-bits)<<8) | (y&3));
                    s.push_back({0x800000+(level<<17)+(y<<9)+2*x,value});
                }
            }
            unsigned scale = 1u<<level;
            float left = 32.f*level;
            s.insert(s.end(),{{0x88,ieee(left)},{0x8c,0},{0x90,ieee(left+25)},
                {0x94,0},{0x98,ieee(left)},{0x9c,ieee(18)},
                {0xbc,ieee(1)},{0xb4,ieee(-1.25f*scale)},{0xb8,ieee(-.75f*scale)},
                {0xd4,ieee(.875f*scale)},{0xf8,ieee(.75f*scale)},{0x100,0},
                {0x300,mode|0xc0},{0x100,0}});
        }
        for (bool stalls : {false,true}) {
            Bench b;
            b.run(s,stalls);
            b.require_success(s);
            verify_pixels(s,b);
            check(b.dut.fast_pairs > 3000 && !b.dut.pair_count && b.ram.dst_reads && b.dut.overlap_reads,
                  "16-bit filter bypassed the pipeline or destination blend");
        }
    }
}

static void projected_test() {
    // At W reciprocal 1/2, S/W=1/2 selects S=1. The second sample
    // wraps -1/2 down to texel 255. Check the last row after inversion.
    Stream s = {{0x21c,479u<<22}, {0x110,0x246f8}, {0x104,0x0d420019},
                {0x300,0x8c261301}, {0x800000,0x0000ff00}, {0x8000fc,0x80000000},
                {0x88,ieee(524288)}, {0x8c,ieee(524288)}, {0x90,ieee(524292)},
                {0x94,ieee(524288)}, {0x98,ieee(524288)}, {0x9c,ieee(524292)},
                {0xbc,ieee(.5)}, {0xb4,ieee(.5)}, {0x100,0}};
    auto verify = [](const Stream& commands, unsigned expected) {
        Bench b;
        b.run(commands);
        b.require_success(commands);
        verify_pixels(commands,b);
        check(b.ram.fb[2*surface-width]==expected && b.ram.fb[3*surface-width]==4096 &&
              b.ram.fb[surface]==untouched, "projected texel, inverted row or W depth");
    };
    verify(s,0xffff);
    s.insert(s.end(),{{0xb4,ieee(-.25)}, {0x100,0}});
    verify(s,0x8410);
    // Gradient 1 / 0.5 selects the second mip. The NCC sample is
    // Y=128, I adds 200 to red, Q subtracts 200 from blue.
    s.insert(s.end(),{{0x300,0x8c261101}, {0x304,0x100}, {0x820000,0x06060606},
                      {0xb24,128}, {0xb38,200<<18}, {0xb4c,312},
                      {0xb4,0}, {0xd4,ieee(1)}, {0x100,0}});
    verify(s,0xfc00);
    // Switch tables while the same texel is cached.
    s.insert(s.end(),{{0xb54,255}, {0x300,0x8c261121}, {0x100,0}});
    verify(s,0xffff);
}

static void keyed_palette_test() {
    // At reciprocal W=1/2, projected S selects green entry 255.
    // Keyed texels must preserve depth as well as colour.
    Stream s = {{0x110,0x146fa}, {0x104,0x0d422429}, {0x134,0x00ff00},
                {0x130,0xfff0}, {0xb34,0xffff0000}, {0xb50,0xff00ff00},
                {0x300,0x8c2615c9}, {0x800000,0xfffefffe},
                {0x88,0}, {0x8c,0}, {0x90,ieee(4)}, {0x94,0},
                {0x98,0}, {0x9c,ieee(4)}, {0xa4,ieee(255)},
                {0xbc,ieee(.5)}, {0xb4,ieee(.5)}, {0x100,0}};
    auto verify = [&](unsigned colour, unsigned depth) {
        Bench b;
        b.run(s);
        b.require_success(s);
        verify_pixels(s,b);
        check(b.ram.fb[surface]==colour && b.ram.fb[2*surface]==depth,
              "projected palette, chroma rejection or signed bias");
    };
    verify(untouched,untouched);
    s.insert(s.end(),{{0x134,0xff0000}, {0x100,0}});
    verify(0x07e0,4080);
    s.insert(s.end(),{{0x130,0x8000}, {0x100,0}});
    verify(0x07e0,0);
    // The title path exceeds both fixed BAR fields. S/W = 255,
    // clamped to the last texel. Large reciprocal W encodes depth 0.
    s.insert(s.end(),{{0x8000fc,0xff000000}, {0xb50,0xff0000ff}, {0x130,0}, {0xbc,ieee(80)},
                      {0xb4,ieee(20400)}, {0xa8,ieee(255)}, {0x100,0}});
    verify(0x001f,0);
}

static void pipelined_palette_test() {
    // The four neighbours at (32,1) use two physical tiles. Moving
    // the same samples to (32,4) straddles both tile boundaries.
    Stream s = {{0x110,0x4601}, {0x118,96}, {0x11c,48}, {0x130,65535}, {0x124,0},
                {0x104,0x0d422429}, {0x134,0x00ff00}, {0x110,0x146fb},
                {0x130,0}, {0xb34,0xffff0000}, {0xb50,0xff00ff00},
                {0x300,0x8c2615cf}, {0x80001c,0xfeffffff}, {0x800020,0xfffefffe},
                {0x80021c,0xfffefefe}, {0x800220,0xfefffeff},
                {0x88,0}, {0x8c,0}, {0x90,ieee(96)}, {0x94,0},
                {0x98,0}, {0x9c,ieee(48)}, {0xa0,ieee(255)}, {0xa4,ieee(255)},
                {0xa8,ieee(255)}, {0xbc,ieee(.5)}, {0xb4,ieee(15)},
                {0xb8,ieee(.25)}, {0xd4,ieee(.03125)}, {0xf8,ieee(.015625)}, {0x100,0}};
    for (bool across : {false,true}) for (bool stress : {false,true}) {
        auto shifted = s;
        if (across) for (auto& command : shifted) {
            if (command.addr >= 0x800000) command.addr += 3*512;
            if (command.addr == 0xb8) command.data = ieee(1.75);
        }
        Bench b;
        b.run(shifted,stress);
        b.require_success(shifted);
        verify_pixels(shifted,b);
        check(b.ram.tex_reads == (across ? 4u : 2u) && b.cycles < 15000, "P8 pipeline throughput");
    }
    // Change a palette entry with hot lines, then upload new indices.
    // Cross both clamp edges while interpolating the projected S coordinate.
    s.insert(s.end(),{{0xb50,0xff0000ff}, {0x100,0}, {0x800020,0xfefefefe},
                      {0xb4,ieee(-2)}, {0xd4,ieee(2)}, {0x100,0},
                      {0xb4,ieee(160)}, {0xd4,ieee(-2)}, {0x100,0}});
    Bench b;
    b.run(s);
    b.require_success(s);
    verify_pixels(s,b);
}

static void banked_palette_test() {
    // Keep every result on screen. Exercise both orders of each axis,
    // single-tap centres and clamps, with a nonzero aligned base.
    Stream s = {{0x110,0x4200}, {0x104,0x08000001}, {0x300,0x8c2615cf},
                {0x30c,4}, {0xb34,0x80ff0000}, {0xb38,0x8000ff00},
                {0xb34,0x810000ff}, {0xb38,0x81ffffff}, {0xbc,ieee(.5)},
                {0x8c,0}, {0x94,0}, {0x9c,ieee(4)}};
    for (unsigned y : {0,1,2,3,4,64,128,255}) {
        unsigned word = y & 1 ? 0x01000302 : 0x03020100;
        if (y == 64 || y == 128) word ^= y == 64 ? 0x01010101 : 0x02020202;
        for (unsigned x : {0,28,32,220,224,252}) s.push_back({0x800000 + 512*y + x,word});
    }
    unsigned left = 0;
    auto sample = [&](float u, float v) {
        s.insert(s.end(),{{0x88,ieee(left)}, {0x90,ieee(left+4)}, {0x98,ieee(left)},
                          {0xb4,ieee(u/2)}, {0xb8,ieee(v/2)}, {0x100,0}});
        left += 4;
    };
    // A centred texel at x=31 must not fetch the next tile. Rows 0
    // and 64 occupy different sets. Row 128 shares the set of row 0.
    sample(31.5, .5);
    sample(31.5, 64.5);
    sample(31.5, .5);
    sample(31.5, 128.5);
    sample(31.5, .5);
    sample(32.25, 1.25);
    sample(30.75, 1.75);
    sample(31.75, 1.75);
    // The 32-byte base offset carries into the row at x=224.
    sample(223.75, 3.75);
    sample(223.75, 2.75);
    sample(32.75, .75);
    sample(0, 0);
    sample(255.9375, 255.9375);
    s.push_back({0xb38,0x81ff00ff});
    sample(255.9375, 255.9375);
    // Touch four tiles in two validity words. Both words must preserve
    // their older hits. An upload then invalidates even matching tags.
    sample(31.75, 3.75);
    sample(32.25, 4.25);
    sample(223.75, 4.25);
    sample(32.25, 1.25);
    s.push_back({0x800000 + 512*3 + 28,0x03030303});
    sample(31.75, 3.75);
    // Three 32 KiB-spaced texture bases share a set. A, B and C fill,
    // a hit on A does not promote it, then A and B have to refill.
    for (unsigned i=0; i<3; ++i) {
        s.push_back({0x30c,4 + 4096*i});
        s.push_back({0x800000,i * 0x01010101});
    }
    for (unsigned i : {0,1,0,2,1,0,1,0,1}) {
        s.push_back({0x30c,4 + 4096*i});
        sample(.5, .5);
    }
    for (bool stress : {false,true}) {
        Bench b;
        b.run(s,stress);
        b.require_success(s);
        verify_pixels(s,b);
        check(b.ram.tex_reads == 21, "P8 bank selection, validity or zero-weight fetch");
    }
}

static void clamped_edges_test() {
    // All four corners have distinct colours. Exercise both clamps
    // and both filters as a single triangle crosses the final texel.
    Stream s = {{0x110,0x4200}, {0x104,0x08000001}, {0x300,0x8c2615c9},
                {0xb34,0x80ff0000}, {0xb38,0x8000ff00},
                {0xb34,0x810000ff}, {0xb38,0x81ffffff},
                {0x800000,0}, {0x8000fc,0x01010101},
                {0x81fe00,0x02020202}, {0x81fefc,0x03030303},
                {0x8c,0}, {0x94,0}, {0x9c,ieee(16)}, {0xbc,ieee(.5)}};
    unsigned left = 0;
    for (unsigned filter : {0x8c2615c9u,0x8c2615cfu}) {
        for (float t : {-256.f, 128.f, 640.f}) {
            for (float u : {-128.f, 127.5f, 256.f}) {
                s.insert(s.end(),{{0x300,filter}, {0x88,ieee(left)}, {0x90,ieee(left+32)},
                                  {0x98,ieee(left)}, {0xb4,ieee(u)}, {0xb8,ieee(t)},
                                  {0xd4,ieee(.0625)}, {0x100,0}});
                left += 32;
            }
        }
    }
    // W=4096 in the interpolator, then half as large. Run the same
    // out-of-range projection through the pipeline and serial divider.
    for (float w : {0x1p-22f, 0x1p-23f}) {
        s.insert(s.end(),{{0x88,ieee(left)}, {0x90,ieee(left+4)}, {0x98,ieee(left)},
                          {0xb4,ieee(256*w)}, {0xb8,ieee(256*w)},
                          {0xd4,0}, {0xbc,ieee(w)}, {0x100,0}});
        left += 4;
    }
    for (bool stress : {false,true}) {
        Bench b;
        b.run(s,stress);
        b.require_success(s);
        verify_pixels(s,b);
        check(b.cycles < 42000, "clamped P8 samples serialized");
    }
}

static void blend_lanes_test() {
    // Mix a colour gradient over the old destination, crossing partial
    // beats and transparent, fractional and fully opaque alpha values.
    Stream s = {{0x110,0x4201}, {0x118,96}, {0x11c,48}, {0x148,0x21347a}, {0x124,0},
                {8,16}, {12,0}, {16,96*16}, {20,0}, {24,16}, {28,48*16},
                {0x104,0x0142610a}, {0x10c,0x45110}, {0x20,12<<12}, {0x40,2<<12},
                {0x30,0}, {0x50,4<<12}, {0x80,0}, {0x30,127<<12}, {0x50,0}, {0x80,0}};
    for (bool stress : {false,true}) {
        Bench b;
        b.run(s,stress);
        b.require_success(s);
        verify_pixels(s,b);
        check(b.ram.dst_reads && b.cycles < 29000, "untextured blend did not reuse destination");
    }
}

static void point_palette_test() {
    // Just below a row and line boundary, nearest fetches only (31,0).
    // The projected coordinate is twice the supplied S or T plane.
    Stream s = {{0x110,0x4200}, {0x104,0x08000001}, {0x300,0x8c2615c9},
                {0xb34,0x80ff0000}, {0xb38,0x8000ff00},
                {0xb34,0x810000ff}, {0xb38,0x81ffffff},
                {0x80001c,0x01000000}, {0x800020,2}, {0x80021c,0x03000000}, {0x800220,0},
                {0x88,0}, {0x8c,0}, {0x90,ieee(96)}, {0x94,0}, {0x98,0}, {0x9c,ieee(48)},
                {0xbc,ieee(.5)}, {0xb4,ieee(15.96875)}, {0xb8,ieee(.46875)}, {0x100,0}};
    for (bool stress : {false,true}) {
        Bench b;
        b.run(s,stress);
        b.require_success(s);
        verify_pixels(s,b);
        check(b.ram.tex_reads == 1 && b.cycles < 10000, "P8 point fetch or throughput");
    }
    // Keep the first draw visible. Reuse its cache line in bilinear mode,
    // then step across the other banks and clamps with nearest filtering.
    s.insert(s.end(),{{0x300,0x8c2615cf}, {0x88,ieee(96)}, {0x90,ieee(112)},
                      {0x98,ieee(96)}, {0x100,0}, {0x300,0x8c2615c9},
                      {0x88,ieee(112)}, {0x90,ieee(208)}, {0x98,ieee(112)},
                      {0xb4,ieee(-.25)}, {0xb8,ieee(.5)}, {0xd4,ieee(1.5)},
                      {0xf8,ieee(-.125)}, {0x100,0}});
    for (bool stress : {false,true}) {
        Bench b;
        b.run(s,stress);
        b.require_success(s);
        verify_pixels(s,b);
    }
}

static void split_queue_test() {
    // No fast clear. Each new Z beat needs a read. Redraw the same
    // addresses immediately to check the cross-draw B response fence.
    Stream s = {{0x118,640}, {0x11c,480}, {0x110,0x4631}, {0x2c,100<<12},
                {8,0}, {12,0}, {16,640*16}, {20,0}, {24,0}, {28,32*16},
                {0x80,0}, {0x2c,50<<12}, {0x80,0}, {0x128,0}};
    Bench b;
    b.run(s);
    b.require_success(s);
    verify_pixels(s,b);
    check(b.ram.colour_runs && b.ram.depth_runs, "interleaved writes fragmented");
    check(b.ram.ar_during_write && b.ram.w_during_read, "reads serialized with writes");
}

static void depth_prefetch_test() {
    // At pixel centres the two rows cover [0,96) and [0,32).
    // Only eight beats are needed, including a non-contiguous row jump.
    Stream s = {{0x118,640}, {0x11c,480}, {0x110,0x4631}, {0x2c,100<<12},
                {8,0}, {12,0}, {16,128*16}, {20,0}, {24,0}, {28,2*16}, {0x80,0}};
    for (bool stress : {false,true}) {
        Bench b;
        b.run(s,stress);
        b.require_success(s);
        verify_pixels(s,b);
        check(b.ram.dst_reads == 8 && b.z_ahead == 7, "missing or excessive Z prefetch");
        if (!stress) check(b.z_early == 7, "Z data did not arrive before beat transition");
    }
    // One beat per row. Hold the first response until four distinct
    // rows are on the bus, then wrap both queues through empty tail
    // rows. Check both memory directions and the last empty span.
    for (bool bottom : {false,true}) {
        Stream thin = {{0x118,640}, {0x11c,480}, {0x21c,479u<<22},
                       {0x110,bottom ? 0x24631u : 0x4631u}, {0x2c,100<<12},
                       {8,0}, {12,0}, {16,7*16}, {20,0}, {24,0}, {28,128*16}, {0x80,0}};
        Bench narrow;
        narrow.rng = 0x700;
        while (narrow.ram.reads.size() < 4 && narrow.cycles < 1000)
            narrow.tick(thin, true, true, true, 80);
        check(narrow.ram.reads.size()==4 && narrow.ram.dst_reads==4, "Z walk waited for an earlier span");
        for (unsigned j=0; j<4; ++j) {
            unsigned row = bottom ? 479-j : j;
            check(narrow.ram.reads[j].addr == 4*surface + 2*width*row, "wrong prefetched Z row");
        }
        narrow.run(thin);
        narrow.require_success(thin);
        verify_pixels(thin,narrow);
        check(narrow.ram.dst_reads==119, "Z walk read an empty span");
    }
    // Cover 35 + 25 + 15 + 5 beats so the span and retirement cursors
    // wrap twice. Delay the head past the fourth address handshake.
    s = {{0x118,640}, {0x11c,480}, {0x110,0x4631}, {0x2c,100<<12},
         {8,0}, {12,0}, {16,640*16}, {20,0}, {24,0}, {28,4*16}, {0x80,0}};
    for (bool fail : {false,true}) {
        Bench slow;
        slow.rng = 0x700;
        while (slow.ram.reads.size() < 4 && slow.cycles < 10000)
            slow.tick(s, true, true, true, 48);
        check(slow.ram.paired_z == 3 && slow.ram.reads.size()==4, "four Z credits not used");
        if (fail) {
            slow.ram.bad_r = true;
            for (int i=0; i<128 && !slow.ram.idle(); ++i)
                slow.tick(s, true, true, true, 48);
            slow.tick(s, true, true, true, 48);
            check(slow.dut.mem_fault && slow.dut.drained && !slow.front(), "four Z read fault drain");
        } else {
            slow.run(s);
            slow.require_success(s);
            check(slow.ram.dst_reads==80, "incorrect Z walk length");
            verify_pixels(s,slow);
        }
    }
}

static void cleared_depth_test() {
    // Full clear and three partially written lines all survive redraw.
    // A lower depth overwrites the same lanes. Equal depth then fails.
    Stream s = {{0x110,0x4611}, {0x118,640}, {0x11c,480}, {0x130,65535}, {0x124,0},
                {0x110,0x4631}, {0x2c,100<<12},
                {8,0}, {12,0}, {16,64}, {20,0}, {24,0}, {28,64}, {0x80,0}};
    auto verify = [&](unsigned reads) {
        Bench b;
        b.run(s);
        b.require_success(s);
        verify_pixels(s,b);
        check(b.ram.dst_reads==reads, "cleared Z beat tracking");
    };
    verify(0);
    s.push_back({0x80,0});
    verify(0);
    s.insert(s.end(),{{0x2c,50<<12}, {0x80,0}, {0x80,0}});
    verify(0);
    // A wider triangle must see the preserved clear value in untouched lanes.
    s.insert(s.end(),{{0x2c,80<<12}, {16,128}, {0x80,0}, {16,64}});
    verify(0);
    // 51 rows plus 128 pixels is exactly 2048 beats. Evict the
    // original triangle and require three refills on the return visit.
    auto saved = s;
    s.insert(s.end(),{{8,2048}, {12,816}, {16,2112}, {20,816}, {24,2048}, {28,880},
                      {0x80,0}, {8,0}, {12,0}, {16,64}, {20,0}, {24,0}, {28,64}, {0x80,0}});
    verify(3);
    // Dirty beats zero and one in one packed word, then evict both.
    // Beat two remains clear. Only the two dirty beats may be refetched.
    s = saved;
    auto strip = [&](unsigned x, unsigned y, unsigned length) {
        s.insert(s.end(),{{8,x*16}, {12,y*16}, {16,(x+length)*16}, {20,y*16},
                          {24,x*16}, {28,(y+1)*16}, {0x80,0}});
    };
    strip(0,0,64);
    // 12 rows and 480 pixels advance 510 beats. These two lines
    // must not evict beats 0 or 1. The next pair wraps exactly.
    strip(480,12,64);
    strip(0,0,96);
    verify(0);
    strip(512,12,64);
    strip(0,0,96);
    verify(2);
    strip(512,12,64);
    verify(4);
    // The thin diagonal crosses the same depth cache index on
    // rows 0 and 13. Preload both lines, then block the first
    // response long enough for an unbounded walk to see the old hit.
    for (bool bottom : {false,true}) {
        Stream slant = {{0x118,640}, {0x11c,480}, {0x130,65535}, {0x110,0x4611}, {0x124,0},
                        {0x21c,479u<<22}, {0x110,bottom ? 0x24631u : 0x4631u}, {0x2c,100<<12}};
        auto triangle = [&](unsigned x, unsigned y, unsigned w, unsigned tip, unsigned h) {
            slant.insert(slant.end(),{{8,x*16}, {12,y*16}, {16,(x+w)*16}, {20,y*16},
                                      {24,tip*16}, {28,(y+h)*16}, {0x80,0}});
        };
        unsigned first = bottom ? 64 : 192;
        unsigned second = bottom ? 192 : 64;
        triangle(first,0,16,first,1);
        triangle(second,13,16,second,1);
        triangle(bottom ? 64 : 208,0,8,bottom ? 224 : 48,16);
        for (unsigned delay : {0u,120u}) {
            Bench walk;
            walk.rng = 0x700;
            while (walk.ram.dst_reads == 0 && walk.cycles < 250000)
                walk.tick(slant,true,true,true,walk.issued == slant.size() ? delay : 0);
            walk.run(slant);
            walk.require_success(slant);
            verify_pixels(slant,walk);
            check(walk.ram.dst_reads == 2, "prefetch bypassed a pending Z eviction");
        }
    }
    // Every lane fails the repeated equal-depth test. Each conflict
    // costs two reads, including the first return, but a second visit
    // to the same strip must hit. No failed test writes a depth lane.
    s = saved;
    s.insert(s.end(),{{0x124,0}, {0x2c,100<<12}});
    strip(0,0,64);
    strip(128,51,64);
    strip(0,0,64);
    strip(0,0,64);
    strip(128,51,64);
    // Passing a read-only test must install the original 100, never
    // the incoming 30. The next write of 40 must still pass.
    s.insert(s.end(),{{0x110,0x4231}, {0x2c,30<<12}});
    strip(0,0,64);
    s.insert(s.end(),{{0x110,0x4631}, {0x2c,40<<12}});
    strip(0,0,64);
    verify(6);
    s = saved;
    s.insert(s.end(),{{0x130,500}, {0x124,0}, {0x80,0}});
    verify(0);
    s.insert(s.end(),{{0x124,0}, {0x114,0x8f}, {0x400000,0}, {0x80,0}});
    verify(3);
    s.insert(s.end(),{{0x118,2}, {0x11c,2}, {0x124,0}, {0x118,640}, {0x11c,480}, {0x80,0}});
    verify(6);
}

static void tmu_probe_test() {
    Stream s = {{0x110,0x300}, {0x104,0x08000001}, {0xb20,1<<18}, {0x300,0xd00},
                {8,0}, {12,0}, {16,576}, {20,0}, {24,0}, {28,576}, {0x80,0},
                {0xb20,0}, {0x110,0x4200}, {0x300,0x8241a00}, {0x30c,0x40000},
                {0x800000,0x07e0f800}, {0x800004,0x001fffff}, {0x54,1<<18}, {0x80,0},
                {0x30c,0}, {0x300,0x80000100}, {0x8e0000,0xaaaa1234},
                {0x8e0200,0xbbbb5678}, {0x900000,0xcccccc9a},
                {0x30c,0x20000}, {0x304,0x300808}, {0x300,0x80000300},
                {0x8e0000,0x1234abcd}, {0x900000,0xaabbccdd}};
    Bench b;
    b.run(s);
    b.require_success(s);
    verify_pixels(s,b);
    unsigned sum=0;
    for (unsigned y=0;y<4;y++) for (unsigned x=0;x<4;x++) sum+=b.ram.fb[y*width+x];
    check(sum==2 && b.ram.fb[surface]==0xf800 && b.ram.fb[surface+1]==0x07e0 &&
          b.ram.fb[surface+2]==0xffff && b.ram.fb[surface+3]==0x001f, "TMU configuration or RGB565");
    const auto& t=b.ram.texture;
    check(t[0x15550]==0x34 && t[0x15552]==0x78 && t[0x15554]==0x9a && t[0x15555]==0xa5 &&
          t[0x10aaa8]==0xcd && t[0x10aaaa]==0xa5 && t[0x10aaac]==0xdd, "small mip strobes");
}

static void color1_test() {
    Stream s = {{0x110,0x300}, {0x104,2}, {0x144,0x00ff00}, {0x148,0xff0000},
                {8,0}, {12,0}, {16,576}, {20,0}, {24,0}, {28,576}, {0x480,0},
                {0x110,0x4200}, {0x104,0x613a}, {0x80,0}};
    Bench b;
    b.run(s);
    b.require_success(s);
    verify_pixels(s,b);
    check(b.ram.fb[0]==0xf800 && b.ram.fb[surface]==0x07e0 &&
          b.ram.fb[36]==untouched, "Color1 front triangle or Color0 restore");
}

static void edge_test() {
    // The diagonal of the 32x32 square passes exactly through pixel centres.
    // Both command signs, mixed float/fixed inputs, FBI and TMU chip masks.
    Stream s = {
        {0x110, 0x4201}, {0x104, 0x0400613a}, {0x118, 640}, {0x11c, 480},
        {0x544, 0xff0000}, {0x944, 0}, {0x928, 0},
        {8, 11*16}, {12, 7*16}, {16, 43*16}, {20, 7*16}, {24, 11*16}, {28, 39*16},
        {0x80, 0x1234}, {0x144, 0xff},
        {0x88, ieee(43)}, {0x90, ieee(11)}, {0x94, ieee(39)}, {0x98, ieee(43)},
        {0x100, ieee(-1)}, {0x120, 0}
    };
    Bench b;
    b.run(s);
    b.require_success(s);
    verify_pixels(s, b);
    check(b.ram.pixels == 1024 && b.front() == 0, "shared edge double hit");
    for (unsigned y = 0; y < 32; ++y)
        for (unsigned x = 0; x < 32; ++x)
            check(b.ram.fb[surface + (7+y)*width + 11+x] == (x+y < 31 ? 0xf800 : 31),
                  "shared edge crack or wrong tie");
}

static void gradient_test() {
    // Each draw occupies a different clip window. Vary winding, subpixel
    // placement, clipping through negative coordinates, both register maps
    // and both encodings of all colour gradients.
    Stream s = {{0x21c, 1}};
    uint32_t noise = 371;
    auto next = [&]() { noise = noise*1103515245u+12345u; return int(noise >> 16); };
    for (int n = 0; n < 64; ++n) {
        unsigned x = 76*(n%8), y = 58*(n/8);
        bool fp = n & 1, remap = n & 2, reverse = n & 4;
        s.push_back({0x110, (n & 8) ? 0x301u : 0x201u});
        s.push_back({0x104, (n & 16) ? (1u<<26) : 0u});
        s.push_back({0x118, (x << 16) | (x+75)});
        s.push_back({0x11c, (y << 16) | (y+57)});
        unsigned alias = (remap ? 0x200000 : 0) + (fp ? 128 : 0);
        for (unsigned k = 0; k < 6; ++k) {
            int px = (int(x) + ((k == 2) != reverse ? 77 : -3)) * 16;
            int py = (int(y) + 32*int(k/2) - 4) * 16;
            int v = ((k & 1) ? py : px) + next()%32;
            s.push_back({alias + 8 + 4*k, fp ? ieee(v/16.f) : uint32_t(v)});
        }
        for (unsigned channel = 0; channel < 3; ++channel)
            for (unsigned field = 0; field < 3; ++field) {
                int v = field ? next()-32768 : (next()%300-20)*4096;
                unsigned index = remap ? 3*channel+field : channel+8*field;
                s.push_back({alias + 32 + 4*index, fp ? ieee(v/4096.f) : uint32_t(v)});
            }
        s.push_back({fp ? 0x100u : 0x80u, reverse ? 0x80000000u : 0u});
    }
    Bench b;
    b.run(s);
    b.require_success(s);
    verify_pixels(s, b);
    check(b.triangles == 64 && b.ram.pixels > 120000 && b.host_stalls, "gradient workload");
}

static void span_test() {
    // At every possible starting lane, the long edge advances exactly
    // 21 pixels per row and passes through a sample centre on every row.
    // The width tapers from six pixels to zero. Alternate winding.
    Stream s = {{0x110, 0x301}, {0x104, 1u << 26}, {0x118, 640}, {0x11c, 480},
                {0x20, 7*4096}, {0x24, 64*4096}, {0x28, 240*4096},
                {0x40, 1517}, {0x48, uint32_t(-1265)}, {0x64, 4*4096}};
    for (unsigned x = 0; x < 16; ++x) {
        const unsigned y = 29*x;
        const bool reverse = x & 1;
        s.insert(s.end(), {
            {8, (reverse ? x+6 : x)*16}, {12, y*16},
            {16, (reverse ? x : x+6)*16}, {20, y*16},
            {24, (x+588)*16}, {28, (y+28)*16}, {0x80, reverse ? 0x80000000u : 0u}
        });
    }
    for (bool stress : {false, true}) {
        Bench b;
        b.run(s, stress);
        b.require_success(s);
        verify_pixels(s, b);
        check(b.ram.pixels == 16*98, "thin triangles lost an edge or a partial beat");
        // Bound setup, covered samples, drain and command overhead
        // independently of the hundreds of clipped pixels per row.
        if (!stress) check(b.cycles < 16*28*11, "span setup exceeded cycle budget");
    }
}

static void palette_depth_test() {
    // Red and green palette entries 254/255. The second triangle
    // replaces only the right half of the first one's depth gradient.
    Stream s = {
        {0x110,0x4601}, {0x118,32}, {0x11c,8}, {0x130,65535}, {0x124,0},
        {0x104,0x08000005}, {0xb34,0xffff0000}, {0xb50,0xff00ff00},
        {0x300,0x0c2615c0}, {0x800000,0xfffefffe},
        {8,0}, {12,0}, {16,64*16}, {20,0}, {24,0}, {28,32*16},
        // An LFB pair overrides the clear. Z=100 fails against 50 and
        // Z=101 passes against 150, even with outstanding AXI writes.
        {0x114,0x8f}, {0x400000,(150<<16)|50},
        {0x110,0x4631}, {0x2c,100<<12}, {0x4c,1<<12}, {0x80,0},
        {0x34,1<<18}, {0xac,ieee(115)}, {0xcc,0}, {0x100,0},
        {0x128,0}
    };
    Bench b;
    b.run(s);
    b.require_success(s);
    verify_pixels(s,b);
    check(b.ram.fb[2*surface]==50 && b.ram.fb[2*surface+1]==101 &&
          b.ram.fb[surface]==0 && b.ram.fb[surface+1]==0xf800, "LFB to raster depth visibility");
    check(b.ram.fb[surface+15]==0xf800 && b.ram.fb[surface+16]==0x07e0 &&
          b.ram.fb[2*surface+15]==115 && b.ram.fb[2*surface+16]==115,
          "P8 equal-depth rejection or Z write");
    // Rewrite the cached odd entry to blue. Interpolate the palette
    // colours halfway between red and blue, leaving depth untouched.
    s.insert(s.end(), {{0x128,0}, {0x338,0xff0000ff}, {0x300,0x0c2615c6},
                       {0x110,0x42f1}, {0x80,0}});
    Bench filtered;
    filtered.run(s);
    filtered.require_success(s);
    verify_pixels(s,filtered);
    // Stagger the Z responses. With coincident completions a
    // pending sampler address can reach AXI after both reads finish.
    // Require a mix of both types and check success and fault drain.
    for (bool fail : {false,true}) {
        Bench slow;
        slow.rng = 0x700;
        while (!slow.ram.paired && slow.cycles < 100000)
            slow.tick(s, true, true, true, slow.ram.dst_reads % 2 ? 72 : 48);
        check(slow.ram.paired && slow.ram.reads.size() >= 2 &&
              std::count_if(slow.ram.reads.begin(), slow.ram.reads.end(),
                            [](const auto& b) { return !Axi::is_z(b.addr); }) == 1,
              "no concurrent sampler and Z reads");
        if (!fail) {
            slow.run(s);
            slow.require_success(s);
            verify_pixels(s,slow);
        } else {
            slow.ram.bad_r = true;
            for (int i=0; i<128 && !slow.ram.idle(); ++i)
                slow.tick(s, true, true, true, 48);
            slow.tick(s, true, true, true, 48);
            check(slow.dut.mem_fault && slow.dut.drained && !slow.front(), "paired read fault drain");
        }
    }
    check(filtered.ram.fb[surface]==0x780f, "P8 cache or filtering");
    for (unsigned f=0; f<8; ++f) {
        auto commands = s;
        commands.insert(commands.end(), {{0x110,0x4411|(f<<5)}, {0x21c,1},
            {0x200044,115<<12}, {0x200048,static_cast<unsigned>(-1024)},
            {0x20004c,4096}, {0x80,0}});
        Bench test;
        test.run(commands);
        test.require_success(commands);
        verify_pixels(commands,test);
    }
}

static void texture_test() {
    // Level 5 is 8x8, with a wrapping base. Alternate sparse and
    // sequential download modes. Four texels per little-endian word.
    constexpr unsigned upload = 0x800000 + (5 << 17);
    Stream s = {
        {0x110, 0x201}, {0x118, 8}, {0x11c, 8}, {0x104, 0x0c000005},
        {0x30c, 0x7fff8}, {0x304, 20 + 20*64}, {0x300, 0x200}
    };
    for (unsigned y = 0; y < 8; ++y) {
        s.push_back({upload + y*512, 0xffaa5500});
        s.push_back({upload + y*512 + 8, 0x00ff0080});
    }
    s.insert(s.end(), {
        {0x300, 0x0c2612c0}, {8, 0}, {12, 0}, {16, 16*16}, {20, 0}, {24, 0}, {28, 16*16},
        {0x54, 32 << 18}, {0x78, 32 << 18}, {0x80, 0},
        // Change just the last four texels of row zero after a cached draw.
        {0xb00, 0x80000200}, {upload+4, 0x00ffffff}, {0xb00, 0x0c2612c0}, {0x80, 0}
    });
    Bench point;
    point.run(s);
    point.require_success(s);
    verify_pixels(s, point);
    check(point.uploads == 17 && point.ram.texture.at(0x154c4) == 255 && point.ram.tex_reads &&
          !point.ram.dst_reads && point.ram.fb[0] == 0 && point.ram.fb[3] == 0xffff &&
          point.ram.fb[4] == 0xffff && point.ram.fb[width+4] == 0x8410, "A8 addressing, cache or point sample");

    // Changing S and T makes a wrong span origin visible even with this small texture.
    Stream thin = s;
    thin.insert(thin.end(), {
        {0x118, 640}, {0x11c, 64}, {0x300, 0x0c261200},
        {8, 3*16}, {12, 16*16}, {16, 9*16}, {20, 16*16}, {24, 591*16}, {28, 44*16},
        {0x54, 3 << 18}, {0x58, 5 << 18}, {0x80, 0}
    });
    Bench sampled;
    sampled.run(thin);
    sampled.require_success(thin);
    verify_pixels(thin, sampled);
    check(sampled.ram.pixels == point.ram.pixels + 98, "thin texture coverage");

    // A unit W plane is valid with perspective correction enabled.
    // Bilinear sampling crosses texture edges in both wrap and clamp modes.
    s.insert(s.end(), {
        {0x104, 0x0c002435}, {0x144, 0x30ffe0}, {0x110, 0x80301}, {0x10c, 0x5110},
        {0x300, 0x0c26120f}, {0xbc, ieee(1)}, {0xb4, ieee(-48)}, {0xb8, ieee(16)},
        {0x100, ieee(1)}, {0x300, 0x0c2612cf}, {0x100, ieee(1)}, {0x128, 1}
    });
    Bench blended;
    blended.run(s);
    blended.require_success(s);
    verify_pixels(s, blended);
    check(blended.ram.dst_reads && blended.ram.bus_stalls && blended.front() == 1, "bilinear blend or swap");
    for (bool missing_last : {false, true}) {
        Bench error;
        error.ram.missing_last = missing_last;
        error.ram.bad_r = !missing_last;
        error.run(s);
        check(error.dut.mem_fault && !error.dut.host_ready && !error.front(), "bad R response escaped");
    }
    s.push_back({0xdc, ieee(.25)});
    s.push_back({0x100, 0});
    Bench perspective;
    perspective.run(s);
    check(perspective.dut.fault && perspective.dut.fault_addr == 0x100, "non-unit W accepted");
}

static void axi_test() {
    // Hold the final B response. The rasterizer may release only
    // setup registers. Neither the fence nor the swap can pass it.
    Stream tail = {{0x110,0x201}, {0x118,16}, {0x11c,1}, {0x124,0},
                   {0x008,0}, {0x00c,0}, {0x820,0}, {0x09c,0},
                   {0x120,0}, {0x128,0}};
    for (bool error : {false,true}) {
        Bench overlap;
        overlap.rng = 7 << 8;
        overlap.ram.bad_b = error;
        for (int i=0; i<80; ++i) overlap.tick(tail,false,true,true,130);
        check(overlap.issued == 8 && overlap.early_setup == 4 && !overlap.front() &&
              overlap.pending() && !overlap.ram.idle(), "parameter drain overlap");
        overlap.run(tail);
        if (error) {
            check(overlap.dut.mem_fault && overlap.issued == 8 && !overlap.front(),
                  "fence passed bad B response");
        } else {
            overlap.require_success(tail);
            verify_pixels(tail,overlap);
            check(overlap.front() == 1, "swap blocked after parameter drain");
        }
    }

    // Fill eight B credits and the data ring before allowing responses.
    Stream clear = {{0x110, 0x201}, {0x118, 640}, {0x11c, 3}, {0x124, 0}, {0x128, 0}};
    Bench b;
    b.dut.memory_ready = 0;
    for (int i = 0; i < 10; ++i) b.tick(clear, false, true, true, 0);
    check(!b.accepted && b.ram.idle(), "uncalibrated memory accepted commands");
    b.dut.memory_ready = 1;
    b.rng = 7 << 8; // AW, W and AR ready together
    for (int i = 0; i < 110; ++i) b.tick(clear, false, true, true, 150);
    check(b.ram.peak == 8 && b.ram.full_bursts == 8 && !b.front() && !b.ram.beats && b.ram.held, "early completion at credit limit");
    b.run(clear);
    b.require_success(clear);
    verify_pixels(clear,b);

    // Sixteen aligned runs per 4 KiB plus both partial masks. No other
    // command may be needed to publish the tail or finish the last B.
    Stream rows = {{0x110, 0x201}, {0x118, (17 << 16) | 639}, {0x11c, 5}, {0x124, 0}};
    Bench aligned;
    aligned.run(rows, false);
    aligned.require_success(rows);
    verify_pixels(rows,aligned);
    check(aligned.ram.beats == 195 && aligned.ram.bursts == 25 &&
          aligned.ram.full_bursts == 20, "partial and full AXI bursts");

    Bench pressure;
    pressure.run(rows);
    pressure.require_success(rows);
    verify_pixels(rows,pressure);
    check(pressure.ram.stalls && pressure.ram.bursts == 25 &&
          pressure.ram.full_bursts == 20, "W stalls fragmented clear bursts");

    // Stop input while a short run is still collecting. Its W channel
    // may finish before AW. The accepted prefix must drain in isolation.
    Bench pause;
    for (int i=0; i<100 && pause.ram.colour.size()<3; ++i)
        pause.tick(rows, false, false, true, 0);
    check(pause.ram.colour.size()==3, "missing partial burst");
    pause.dut.memory_ready = 0;
    pause.rng = 2 << 8;
    for (int i=0; i<12; ++i) pause.tick(rows, false, true, true, 1);
    check(pause.ram.aw && !pause.ram.w && !pause.dut.drained, "early split burst drain");
    for (int i=0; i<12; ++i) pause.tick(rows, false, true, true, 0);
    check(pause.dut.drained && pause.ram.beats==3, "held burst failed to drain");
    pause.dut.memory_ready = 1;
    pause.run(rows);
    pause.require_success(rows);
    verify_pixels(rows,pause);

    Bench error;
    error.ram.bad_b = true;
    error.run(clear);
    check(error.dut.mem_fault && !error.front() && !error.dut.host_ready, "bad B response escaped");
    error.reset();
    error.run(clear);
    error.require_success(clear);
    check(error.front() == 1, "AXI fault did not clear on reset");

    // Four aligned eight-byte segments and a repeated partial lane at
    // end-of-stream. There is no command to force the last tile out.
    Stream load = {{0x300, 0x80000200}};
    for (unsigned i = 0; i < 9; ++i) load.push_back({0x800000+4*i, i});
    load.push_back({0x800020, 0x76543210});
    Bench packed;
    packed.run(load, false);
    packed.require_success(load);
    verify_pixels(load,packed);
    check(packed.uploads == 10 && packed.ram.upload_beats == 5, "texture write combining");
}

static void reset_test() {
    Stream s = {{0x110, 0x201}, {0x118, 640}, {0x11c, 480}, {0x124, 0}, {0x128, 0}};
    Bench b;
    for (int i = 0; i < 80; ++i) b.tick(s, false, false, true, 0);
    check(b.ram.held && b.pending() && b.busy(), "reset test failed to stall draw");
    b.reset();
    b.run({{0x120, 0}});
    check(!b.front() && !b.ram.beats && !b.pending(), "pre-reset draw or swap escaped");
}

static void swap_test() {
    Stream swaps(8, {0x128, 1});
    swaps[0].data = 3;  // interval 1, so wait for the second rising edge
    Bench b;
    auto step = [&](bool blank) { b.tick(swaps, blank, true, true, 0); };
    for (int i = 0; i < 16; ++i) step(false);
    check(b.accepted == 7 && b.pending() == 7 && !b.front() && !b.dut.host_ready, "swap counter overflow");
    step(true); step(true); step(true); step(false);
    check(!b.issued && !b.front(), "vblank level counted more than once");
    for (int i = 1; i <= 8; ++i) {
        step(true);
        step(false);
        check(b.front() == unsigned(i % 2) && b.pending() == unsigned(8-i), "bad retrace swap");
    }
    check(!b.busy() && b.issued == 8, "queue did not drain after swaps");
}

static void fault_test() {
    for (Stream s : std::initializer_list<Stream>{
             {{0x214,0xd0}, {0x110,0x400}, {0x124,0}},
             {{0x214,0xd0}, {0x110,0x431}, {0x80,0}},
             {{0x114,0x8f}, {0x52be3c,1}}, {{0x214,0xd0}, {0x114,15}, {0x52be40,1}},
             {{0x214,0xd0}, {0x114,15}, {0x52c000,1}}, {{0x214,0xb0}, {0x114,15}, {0x400000,1}},
             {{0x214,0xd0}, {0x114,0}, {0x52be3c,1}}, {{0x114,0x10f}, {0x400000,1}},
             {{0x114,0}, {0x400500,1}}, {{0x114,0}, {0x4f0000,1}},
             {{0x114,0x100}, {0x400000,1}}, {{0x114,5}, {0x400000,1}},
             {{0x914,0}, {0x400000,1}}, {{0x401000, 1}}, {{0x800000, 0}}, {{0x12, 0}}, {{0x88, ieee(2048)}},
             {{0x004, 0}}, {{0x084, 0}}, {{0x20013c, 1}}, {{0x3fc, 1}}, {{0x150, 0}},
             {{0xb4, ieee(32768)}}, {{0xbc, ieee(128)}}, {{0xa0, 0x7fc00000}}, {{0x110, 0x100218}, {0x80, 0}},
             {{0x104, 1u<<27}, {0x80, 0}}, {{0x108, 1}, {0x100, 0}},
             {{0x110, 0x20201}, {0x124, 0}}, {{0x0c, 16}, {0x80, 0}}}) {
        size_t expected = s.size();
        s.push_back({0x128, 0});
        Bench b;
        b.run(s);
        check(b.dut.fault && b.issued == expected && !b.ram.beats, "unsupported operation did not stop");
        b.tick(s, true, true, true, 0);
        check(b.dut.fault && !b.front() && !b.dut.host_ready, "fault must stick until reset");
        b.reset();
        b.run({{0x128, 0}});
        check(b.front() && !b.dut.fault, "fault reset did not unblock FIFO");
    }
}

void selftest() {
    parser_test();
    bar_test();
    fifo_test();
    setup_test();
    clear_test();
    lfb_test();
    depth_lfb_test();
    blended_test();
    word_pipeline_test();
    projected_test();
    keyed_palette_test();
    pipelined_palette_test();
    banked_palette_test();
    point_palette_test();
    clamped_edges_test();
    blend_lanes_test();
    split_queue_test();
    depth_prefetch_test();
    cleared_depth_test();
    tmu_probe_test();
    color1_test();
    edge_test();
    gradient_test();
    span_test();
    texture_test();
    palette_depth_test();
    axi_test();
    reset_test();
    swap_test();
    fault_test();
    std::cout << "SST-1 capture, FIFO, RGB+Z fill, shared edges, 64 gradients, thin spans, RGB+Z LFB, A8, P8, ARGB1555, AP88, RGB565, YIQ, intensity, projection, blends, Z/W tests, AXI, reset, swaps, faults PASS\n";
}

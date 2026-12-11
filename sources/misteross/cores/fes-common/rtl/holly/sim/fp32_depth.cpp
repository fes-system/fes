#include "Vholly_depth_raster.h"
#include <array>
#include <bit>
#include <cassert>
#include <cstdint>
#include <cstdio>

using Word = uint32_t;
using VertexRAM = std::array<Word, 16>;

static Word bits(float value) {
    return std::bit_cast<Word>(value);
}

extern "C" Word depth_test_add(Word a, Word b) {
    return bits(std::bit_cast<float>(a) + std::bit_cast<float>(b));
}

extern "C" Word depth_test_multiply(Word a, Word b) {
    return bits(std::bit_cast<float>(a) * std::bit_cast<float>(b));
}

int main() {
    Vholly_depth_raster dut;
    VertexRAM geometry{};
    unsigned clocks = 0;
    auto tick = [&]() {
        dut.clk = 0;
        dut.eval();
        Word word = geometry[dut.raw_address];
        dut.clk = 1;
        dut.eval();
        dut.raw_data = word;
        dut.clk = 0;
        dut.eval();
        assert(++clocks < 4000);
    };
    auto start = [&](const VertexRAM &vertices) {
        geometry = vertices;
        dut.request = 1;
        tick();
        while (!dut.loaded) tick();
        dut.submit = 1;
        tick();
        dut.request = 0;
        dut.submit = 0;
        geometry.fill(0x7fc00000); // The region may now decode the next triangle.
    };
    dut.reset = 1;
    dut.request = 0;
    dut.submit = 0;
    dut.bypass = 0;
    dut.clipped = 0;
    dut.walk_valid = 0;
    dut.out_ready = 0;
    dut.tile_x = 2;
    dut.tile_y = 1;
    tick();
    dut.reset = 0;
    // At local (x,y) the first plane is 1 + x/32 + y/16.
    VertexRAM slope{bits(64),bits(32),bits(1),0, bits(96),bits(32),bits(2),0,
                    bits(64),bits(64),bits(3),0};
    VertexRAM flat = slope;
    flat[2] = flat[6] = flat[10] = bits(.75f);
    unsigned stalls = 0;
    VertexRAM clipped_slope{64u<<14,32u<<14,1u<<24,0, 96u<<14,32u<<14,2u<<24,0,
                            64u<<14,64u<<14,3u<<24,0};
    VertexRAM halfway = clipped_slope;
    halfway[2] = halfway[6] = halfway[10] = 0x01000003;
    const std::array<VertexRAM,4> triangles{slope, flat, clipped_slope, halfway};
    for (unsigned test = 0; test < triangles.size(); ++test) {
        dut.clipped = test >= 2;
        start(triangles[test]);
        unsigned sent = 0, received = 0;
        while (received < 40) {
            unsigned x = 2 * (sent % 16), y = sent / 16;
            dut.out_ready = clocks % 9 < 5;
            dut.walk_valid = sent < 40;
            dut.walk_x = x;
            dut.walk_y = y;
            dut.walk_pair = sent % 3 != 0;
            for (unsigned i = 0; i < 4; ++i) dut.walk_weights[i] = sent + i;
            dut.eval();
            bool accepted = dut.walk_valid && dut.walk_ready;
            if (dut.out_valid) {
                unsigned expected_x = 2 * (received % 16), expected_y = received / 16;
                assert(dut.x == expected_x && dut.y == expected_y);
                assert(bool(dut.pair) == (received % 3 != 0));
                float expected = 1 + (expected_x + .5f) / 32 + (expected_y + .5f) / 16;
                Word first = test == 1 ? bits(.75f) : test == 3 ? 0x3f800002 : bits(expected);
                Word second = test == 1 || test == 3 ? first : bits(expected + 1.f / 32);
                assert(dut.depth == first);
                if (dut.pair) assert(dut.second_depth == second);
                for (unsigned i = 0; i < 4; ++i) assert(dut.weights[i] == received + i);
                if (dut.out_ready) ++received;
                else ++stalls;
            }
            tick();
            if (accepted) ++sent;
        }
        assert(sent == 40 && !dut.busy);
    }
    assert(stalls > 0);
    // Request the next plane on the first transfer into an empty pipeline.
    // Keep requesting through a second pair and a full setup time of stalls.
    dut.clipped = 0;
    start(slope);
    dut.walk_valid = 1;
    dut.walk_pair = 1;
    dut.out_ready = 0;
    dut.walk_x = 0;
    dut.walk_y = 0;
    while (!dut.walk_ready) tick();
    geometry = flat;
    dut.request = 1;
    dut.eval();
    assert(dut.walk_ready && !dut.busy);
    tick();
    dut.walk_x = 2;
    assert(dut.walk_ready && dut.busy);
    tick();
    dut.walk_valid = 0;
    while (!dut.out_valid) tick();
    for (unsigned i = 0; i < 150; ++i) {
        assert(!dut.loaded && dut.busy && dut.out_valid);
        assert(dut.depth == bits(1.f + .5f / 32 + .5f / 16));
        assert(dut.second_depth == bits(1.f + 1.5f / 32 + .5f / 16));
        tick();
    }
    dut.out_ready = 1;
    tick();
    assert(dut.out_valid && dut.busy && !dut.loaded);
    assert(dut.depth == bits(1.f + 2.5f / 32 + .5f / 16));
    assert(dut.second_depth == bits(1.f + 3.5f / 32 + .5f / 16));
    tick();
    assert(!dut.busy && !dut.loaded);
    while (!dut.loaded) tick();
    dut.submit = 1;
    tick();
    dut.request = 0;
    dut.submit = 0;
    dut.walk_valid = 1;
    while (!dut.walk_ready) tick();
    tick();
    dut.walk_valid = 0;
    while (!dut.out_valid) tick();
    assert(dut.depth == bits(.75f) && dut.second_depth == bits(.75f));
    tick();
    // Reset must discard a blocked result before the next tile starts.
    dut.out_ready = 0;
    dut.walk_valid = 1;
    while (!dut.walk_ready) tick();
    tick();
    dut.walk_valid = 0;
    while (!dut.out_valid) tick();
    dut.reset = 1;
    tick();
    dut.reset = 0;
    dut.out_ready = 1;
    for (unsigned i = 0; i < 5; ++i) { tick(); assert(!dut.out_valid && !dut.busy); }
    // A folded background has a constant raw depth and no setup dependency.
    dut.bypass = 1;
    dut.constant_depth = bits(.125f);
    dut.walk_valid = 1;
    dut.eval();
    assert(dut.walk_ready && dut.out_valid && dut.depth == bits(.125f));
    std::puts("FP32 and clipped triangle setup, nearest-even conversion, paired pixels, stalls, reset and background passed");
}

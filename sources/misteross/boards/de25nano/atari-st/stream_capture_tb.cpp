// SPDX-License-Identifier: GPL-3.0-or-later
// Verify Atari ST clk_sys Low-res stream derivation (st_native_low_video_de25)
// and Medium/High-res FV56 capture streamer (fes_st_med_high_capture).
#include "Vst_stream_capture_sim_top.h"
#include "verilated.h"

#include <array>
#include <cstdint>
#include <cstdlib>
#include <iostream>
#include <vector>

namespace {

uint16_t rgb9_to_565(uint16_t c) {
    const uint16_t r3 = (c >> 6) & 7u;
    const uint16_t g3 = (c >> 3) & 7u;
    const uint16_t b3 = c & 7u;
    const uint16_t r5 = (r3 << 2) | (r3 >> 1);
    const uint16_t g6 = (g3 << 3) | g3;
    const uint16_t b5 = (b3 << 2) | (b3 >> 1);
    return static_cast<uint16_t>((r5 << 11) | (g6 << 5) | b5);
}

void set_palette(Vst_stream_capture_sim_top& dut, const std::array<uint16_t, 16>& colors) {
    for (int i = 0; i < 5; ++i) dut.palette[i] = 0;
    for (unsigned entry = 0; entry < 16; ++entry) {
        for (unsigned bit = 0; bit < 9; ++bit) {
            if (colors[entry] & (1u << bit)) {
                const unsigned packed = entry * 9u + bit;
                dut.palette[packed / 32u] |= 1u << (packed % 32u);
            }
        }
    }
}

void require(bool cond, const char* msg) {
    if (!cond) {
        std::cerr << "FAIL: " << msg << '\n';
        std::exit(1);
    }
}

}  // namespace

int main(int argc, char** argv) {
    Verilated::commandArgs(argc, argv);
    Vst_stream_capture_sim_top dut;
    std::array<uint16_t, 262144> ram{};
    ram.fill(0);

    std::array<uint16_t, 16> pal{};
    pal[0] = 0x1c7;  // border / color 0: R=7, G=0, B=7
    pal[1] = 0x038;  // color 1: G=7
    pal[2] = 0x1c0;  // color 2: R=7
    pal[3] = 0x007;  // color 3: B=7
    for (unsigned i = 4; i < 16; ++i) pal[i] = static_cast<uint16_t>((i * 041) & 0x1ff);
    set_palette(dut, pal);

    dut.clk = 0;
    dut.reset = 1;
    dut.hold = 0;
    dut.native_vblank = 0;
    dut.native_display = 0;
    dut.native_line = 0;
    dut.native_cycle = 0;
    dut.native_pixel_ce = 0;
    dut.native_lookup_ce = 0;
    dut.sync_mode = 2;
    dut.screen_base = 0x010000;
    dut.resolution = 0;
    dut.mh_memory_ready = 0;
    dut.mh_memory_data = 0;
    dut.low_memory_ready = 0;
    dut.low_memory_data = 0;

    auto step = [&]() {
        dut.eval();
        dut.mh_memory_ready = dut.mh_memory_req;
        dut.mh_memory_data = dut.mh_memory_req ? ram.at(dut.mh_memory_addr) : 0;
        dut.low_memory_ready = dut.low_memory_req;
        dut.low_memory_data = dut.low_memory_req ? ram.at(dut.low_memory_addr) : 0;
        dut.clk = 1;
        dut.eval();
        dut.clk = 0;
        dut.eval();
    };

    for (int i = 0; i < 6; ++i) step();
    dut.reset = 0;
    for (int i = 0; i < 4; ++i) step();

    // 1. Verify fes_st_med_high_capture Medium (640x200, 4-colour, 2 bitplanes).
    dut.resolution = 1;
    dut.screen_base = 0x020000;
    for (unsigned y = 0; y < 200; ++y) {
        for (unsigned g = 0; g < 40; ++g) {
            uint16_t p0 = 0, p1 = 0;
            for (unsigned bit = 0; bit < 16; ++bit) {
                const unsigned idx = (y * 3u + g * 5u + bit) & 3u;
                if (idx & 1u) p0 |= 1u << (15u - bit);
                if (idx & 2u) p1 |= 1u << (15u - bit);
            }
            const unsigned w = 0x020000u / 2u + (y * 40u + g) * 2u;
            ram[w] = p0;
            ram[w + 1] = p1;
        }
    }
    dut.native_vblank = 1;
    step();
    dut.native_vblank = 0;

    unsigned mh_beats = 0;
    bool mh_done = false;
    for (int cyc = 0; cyc < 300000 && !mh_done; ++cyc) {
        step();
        if (dut.mh_line_we) {
            require(dut.mh_frame_width == 640 && dut.mh_frame_height == 200 && dut.mh_frame_beats == 80,
                    "Med geometry mismatch");
            const unsigned y = dut.mh_line_y;
            const unsigned b = dut.mh_line_beat;
            const unsigned g = b >> 1;
            const unsigned base_px = g * 16u + (b & 1u) * 8u;
            for (unsigned p = 0; p < 8; ++p) {
                const unsigned idx = (y * 3u + g * 5u + ((b & 1u) * 8u + p)) & 3u;
                const uint16_t exp = rgb9_to_565(pal[idx]);
                const uint16_t got = (dut.mh_line_data[p / 2] >> ((p & 1u) * 16u)) & 0xffffu;
                if (got != exp) {
                    std::cerr << "Med mismatch y=" << y << " b=" << b << " p=" << p
                              << " idx=" << idx << " got=0x" << std::hex << got
                              << " exp=0x" << exp << std::dec << '\n';
                    std::exit(1);
                }
            }
            (void)base_px;
            ++mh_beats;
        }
        if (dut.mh_frame_done) mh_done = true;
    }
    require(mh_done && mh_beats == 200u * 80u, "Med frame incomplete");

    // 2. Verify fes_st_med_high_capture High (640x400, mono + invert bit).
    dut.resolution = 2;
    dut.screen_base = 0x030000;
    pal[0] = 0x001;  // invert = 1 -> bit 0 produces 0xFFFF, bit 1 produces 0x0000
    set_palette(dut, pal);
    for (unsigned y = 0; y < 400; ++y) {
        for (unsigned g = 0; g < 40; ++g) {
            uint16_t p0 = 0;
            for (unsigned bit = 0; bit < 16; ++bit) {
                if (((y + g + bit) & 3u) == 0u) p0 |= 1u << (15u - bit);
            }
            ram[0x030000u / 2u + y * 40u + g] = p0;
        }
    }
    dut.native_vblank = 1;
    step();
    dut.native_vblank = 0;
    mh_beats = 0;
    mh_done = false;
    for (int cyc = 0; cyc < 500000 && !mh_done; ++cyc) {
        step();
        if (dut.mh_line_we) {
            require(dut.mh_frame_width == 640 && dut.mh_frame_height == 400 && dut.mh_frame_beats == 80,
                    "High geometry mismatch");
            const unsigned y = dut.mh_line_y;
            const unsigned b = dut.mh_line_beat;
            const unsigned g = b >> 1;
            for (unsigned p = 0; p < 8; ++p) {
                const bool bit_val = ((y + g + (b & 1u) * 8u + p) & 3u) == 0u;
                const uint16_t exp = (bit_val ^ true) ? 0xFFFFu : 0x0000u;
                const uint16_t got = (dut.mh_line_data[p / 2] >> ((p & 1u) * 16u)) & 0xffffu;
                require(got == exp, "High pixel RGB565 mismatch");
            }
            ++mh_beats;
        }
        if (dut.mh_frame_done) mh_done = true;
    }
    require(mh_done && mh_beats == 400u * 80u, "High frame incomplete");

    // 3. Verify out-of-range screen_base clamps cleanly to black without bogus SDRAM reads.
    dut.screen_base = 0x080000;
    dut.native_vblank = 1;
    step();
    dut.native_vblank = 0;
    mh_done = false;
    for (int cyc = 0; cyc < 300000 && !mh_done; ++cyc) {
        step();
        require(!dut.mh_memory_req, "out-of-range screen_base issued SDRAM read");
        if (dut.mh_line_we) {
            for (int i = 0; i < 4; ++i) require(dut.mh_line_data[i] == 0, "out-of-range not black");
        }
        if (dut.mh_frame_done) mh_done = true;
    }
    require(mh_done, "out-of-range High frame did not complete");

    // 4. Verify st_native_low_video_de25 PAL (416x276) and NTSC (416x255) streaming.
    dut.resolution = 0;
    dut.screen_base = 0x010000;
    pal[0] = 0x007;  // blue border
    pal[1] = 0x1c0;  // red pixel index 1
    set_palette(dut, pal);
    for (unsigned y = 0; y < 247; ++y) {
        for (unsigned g = 0; g < 20; ++g) {
            const unsigned w = 0x010000u / 2u + y * 80u + g * 4u;
            ram[w] = 0xAAAAu;  // index 1 on even pixels, 0 on odd
            ram[w + 1] = 0;
            ram[w + 2] = 0;
            ram[w + 3] = 0;
        }
    }
    for (int is_pal = 1; is_pal >= 0; --is_pal) {
        dut.sync_mode = is_pal ? 2 : 0;
        const unsigned lines = is_pal ? 313u : 263u;
        const unsigned cycs = is_pal ? 512u : 508u;
        const unsigned top = is_pal ? 63u : 34u;
        const unsigned rows = is_pal ? 200u : 226u;
        const unsigned disp_l = is_pal ? 56u : 52u;
        const unsigned disp_r = is_pal ? 376u : 372u;
        const unsigned exp_h = is_pal ? 276u : 255u;

        unsigned stream_pixels = 0;
        bool low_done = false;
        std::vector<uint16_t> seen_y(exp_h, 0);
        auto sample_low = [&]() {
            if (dut.low_stream_we) {
                require(dut.low_stream_pal == is_pal, "Low stream_pal mismatch");
                require(dut.low_stream_x < 416u && dut.low_stream_y < exp_h, "Low stream coords out of bounds");
                ++seen_y[dut.low_stream_y];
                ++stream_pixels;
            }
            if (dut.low_frame_done) low_done = true;
        };
        for (unsigned l = 0; l < lines && !low_done; ++l) {
            for (unsigned c = 0; c < cycs && !low_done; ++c) {
                dut.native_line = l;
                dut.native_cycle = c;
                dut.native_vblank = (l == 0 && c == 0);
                dut.native_display = (l >= top && l < top + rows && c >= disp_l && c < disp_r);
                dut.native_pixel_ce = 1;
                dut.native_lookup_ce = 0;
                step();
                sample_low();
                dut.native_vblank = 0;
                dut.native_pixel_ce = 0;
                for (int gap = 0; gap < 6 && !low_done; ++gap) {
                    dut.native_lookup_ce = (gap == 4);
                    step();
                    sample_low();
                }
            }
        }
        require(low_done, "Low frame_done did not pulse");
        require(stream_pixels == 416u * exp_h, "Low stream pixel count mismatch");
        for (unsigned y = 0; y < exp_h; ++y) require(seen_y[y] == 416u, "Low row pixel count mismatch");
    }

    std::cout << "PASS: stream_capture_tb verified Low (416x276 PAL + 416x255 NTSC), Med (640x200), High (640x400), and clamp\n";
    return 0;
}

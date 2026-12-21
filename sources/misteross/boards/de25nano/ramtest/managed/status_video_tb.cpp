// Render one 720p frame of the text screen in each result state, after the
// detail snapshot crosses, into frame-<state>.rgb (rgb24) in the working
// directory. ramtest_managed/sim.py reads them with the HIL screen check.
// Built with SWEEP_CELLS (and the module's sweep parameters), it also gives the
// screen a sweep result and writes frame-sweep.rgb in the pass state.
#include "Vfes_de25_ramtest_video.h"
#include "verilated.h"
#include <cstdint>
#include <fstream>
#include <iostream>
#include <stdexcept>
#include <string>
#include <vector>
static void check(bool ok, const char *why) { if (!ok) throw std::runtime_error(why); }
#ifdef SWEEP_CELLS
template <typename W> static void put(W &word, unsigned low, unsigned width, uint32_t value) {
    for (unsigned i = 0; i < width; ++i) {
        const unsigned bit = low + i;
        if ((value >> i) & 1) word[bit / 32] |= 1u << (bit % 32);
        else word[bit / 32] &= ~(1u << (bit % 32));
    }
}
#endif
int main(int argc, char **argv) {
    Verilated::commandArgs(argc, argv);
    try {
        Vfes_de25_ramtest_video d;
        const char *names[] = {"waiting", "running", "pass", "fail", "stopped"};
        // errors = 0x0000002A (payload bits 143:112): word 3 of 6, bits 16..31.
        d.detail_payload[3] = 0x2Au << 16;
        d.detail_toggle = 1;
#ifdef SWEEP_CELLS
        // A window from cell 40 to 52 with partial cells at its edges, sampled in its middle.
        put(d.sweep_result, 0, 20, 0x17500);
        put(d.sweep_result, 20, 20, 0x04500);
        put(d.sweep_result, 40, 20, 0x15250);
        for (unsigned cell = 0; cell < SWEEP_CELLS; ++cell)
            put(d.sweep_result, 60 + 2 * cell, 2, cell == 39 || cell == 53 ? 1 : cell >= 40 && cell <= 52 ? 3 : 0);
        put(d.sweep_result, 60 + 2 * SWEEP_CELLS, 1, 1);
        d.sweep_valid = 1;
#endif
        std::vector<uint8_t> frame(1280 * 720 * 3);
        for (unsigned state = 0; state < 5; ++state) {
            d.result_flags = 1u << state;
            // Two frames: the first lets the status and the snapshot cross.
            for (unsigned pass = 0; pass < 2; ++pass)
                for (unsigned v = 0; v < 750; ++v) for (unsigned h = 0; h < 1650; ++h) {
                    d.pixel_clk = 0; d.eval();
                    if (pass && v < 720 && h < 1280) {
                        const uint32_t rgb = d.video & 0xffffff;
                        uint8_t *p = &frame[(v * 1280 + h) * 3];
                        p[0] = rgb >> 16; p[1] = rgb >> 8; p[2] = rgb;
                    }
                    d.pixel_clk = 1; d.eval();
                }
            check(d.detail_ack == 1, "detail snapshot was not acknowledged");
#ifdef SWEEP_CELLS
            if (state != 2) continue;
            std::ofstream out("frame-sweep.rgb", std::ios::binary);
#else
            std::ofstream out(std::string("frame-") + names[state] + ".rgb", std::ios::binary);
#endif
            out.write(reinterpret_cast<const char *>(frame.data()), frame.size());
            check(out.good(), "frame write failed");
        }
#ifdef SWEEP_CELLS
        std::cout << "PASS status raster: the sweep result frame written\n";
#else
        std::cout << "PASS status raster: five result frames written\n";
#endif
    } catch (const std::exception &e) { std::cerr << "FAIL " << e.what() << '\n'; return 1; }
}

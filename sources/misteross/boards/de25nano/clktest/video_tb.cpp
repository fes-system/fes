#include "Vfes_de25_clktest_video.h"
#include "verilated.h"
#include <cstdint>
#include <iostream>
#include <stdexcept>

static void check(bool ok, const char *why) {
    if (!ok) throw std::runtime_error(why);
}

int main(int argc, char **argv) {
    Verilated::commandArgs(argc, argv);
    try {
        Vfes_de25_clktest_video d;
        d.clk_sys = 0;
        d.pixel_clk = 0;
        d.reset_n = 0;
        d.base_hz = 12289157;
        d.cascade_hz = 12288000;
        d.dps_hz = 12288000;
        d.dps_steps = 123456;
        d.base_alive = 1;
        d.casc_alive = 1;
        d.dps_alive = 1;
        d.casc_pass = 0;
        d.casc_fail = 0;
        d.dps_pass = 0;
        d.dps_fail = 0;
        d.pll1_lock = 1;
        d.casc_lock = 1;
        d.hvio_init = 1;
        d.dps_overrun = 0;
        d.dps_en = 1;
        d.eval();

        auto tick_both = [&]() {
            d.clk_sys = 0; d.pixel_clk = 0; d.eval();
            d.clk_sys = 1; d.pixel_clk = 1; d.eval();
        };

        for (int i = 0; i < 8; ++i) tick_both();
        d.reset_n = 1;
        // Let double-dabble + snapshot CDC settle.
        for (int i = 0; i < 300; ++i) tick_both();

        struct Case {
            uint8_t casc_pass, casc_fail, dps_pass, dps_fail, dps_en;
            uint32_t casc_rgb, dps_rgb;
            const char *name;
        } cases[] = {
            {0, 0, 0, 0, 1, 0x2020e0, 0x2020e0, "WAIT/WAIT"},
            {1, 0, 1, 0, 1, 0x00e000, 0x00e000, "PASS/PASS"},
            {1, 0, 0, 1, 1, 0x00e000, 0xe00000, "PASS/FAIL"},
            {0, 1, 0, 0, 0, 0xe00000, 0x606060, "FAIL/OFF"},
        };

        for (const auto &c : cases) {
            d.casc_pass = c.casc_pass;
            d.casc_fail = c.casc_fail;
            d.dps_pass  = c.dps_pass;
            d.dps_fail  = c.dps_fail;
            d.dps_en    = c.dps_en;
            for (int i = 0; i < 300; ++i) tick_both();

            // Wait for VSYNC so the next DE==1 starts cleanly at active line 0.
            for (int guard = 0; guard < 1650 * 800; ++guard) {
                d.clk_sys = 0; d.pixel_clk = 0; d.eval();
                bool vs = (d.video >> 26) & 1u;
                d.clk_sys = 1; d.pixel_clk = 1; d.eval();
                if (vs) break;
            }
            bool saw_ident = false, saw_casc_box = false, saw_dps_box = false, saw_ink = false;
            bool prev_de = false;
            int ry = -1;
            int rx = 0;
            for (unsigned cyc = 0; cyc < 1650 * 750; ++cyc) {
                d.clk_sys = 0; d.pixel_clk = 0; d.eval();
                const uint32_t rgb = d.video & 0xffffffu;
                const bool de = (d.video >> 24) & 1u;
                if (de) {
                    if (!prev_de) {
                        ++ry;
                        rx = 0;
                    } else {
                        ++rx;
                    }
                    if (rgb == 0xffffffu) saw_ink = true;
                    if (rx == 160 + 3 * 270 && ry == 3 * 28 && rgb == 0xd020d0u) saw_ident = true;
                    if (rx == 160 + 3 * 270 && ry == 3 * 120) {
                        check(rgb == c.casc_rgb, "unexpected cascade status box color");
                        saw_casc_box = true;
                    }
                    if (rx == 160 + 3 * 270 && ry == 3 * 152) {
                        check(rgb == c.dps_rgb, "unexpected DPS status box color");
                        saw_dps_box = true;
                    }
                }
                prev_de = de;
                d.clk_sys = 1; d.pixel_clk = 1; d.eval();
                if (ry == 719 && !de && prev_de == false && saw_dps_box) break;
            }
            check(ry >= 719 && saw_ink && saw_ident && saw_casc_box && saw_dps_box, c.name);
        }
        std::cout << "PASS clktest video raster: 720p framing, text ink, identity and PASS/FAIL/WAIT/OFF boxes\n";
    } catch (const std::exception &e) {
        std::cerr << "FAIL " << e.what() << "\n";
        return 1;
    }
    return 0;
}

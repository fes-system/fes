// SPDX-License-Identifier: GPL-2.0-or-later
// Full managed shell testbench for fes_de25_clktest_standard:
// Exercises clk_sys (100 MHz), machine_clk (51 MHz), pixel_clk (74.25 MHz),
// and the three asynchronous measured clocks (BASE 12.289157 MHz, CASCADE 12.288 MHz,
// DPS 12.288 MHz), mailbox commands, and PASS/FAIL convergence.
#include "Vfes_de25_clktest_standard.h"
#include "Vfes_de25_clktest_standard___024root.h"
#include "verilated.h"
#include <cstdint>
#include <cstdlib>
#include <iostream>
#include <limits>
#include <string>

namespace {

constexpr uint64_t kSysHalfPs   = 5000;   // 100.000 MHz
constexpr uint64_t kMachHalfPs  = 9804;   // 51.000 MHz
constexpr uint64_t kPixHalfPs   = 6734;   // 74.250 MHz
constexpr double   kBaseHalfPs  = 40686.274510; // 12.289157 MHz
constexpr double   kExactHalfPs = 40690.104167; // 12.288000 MHz

constexpr uint32_t kGpo = 0x0c;
constexpr uint32_t kGpi = 0x10;

[[noreturn]] void fail(const std::string &s) {
    std::cerr << "FAIL " << s << "\n";
    std::exit(1);
}

void require(bool cond, const std::string &s) {
    if (!cond) fail(s);
}

struct Board {
    Vfes_de25_clktest_standard dut;
    Vfes_de25_clktest_standard___024root &root;
    double now_ps = 0.0;
    double next_sys = 5000.0;
    double next_mach = 9804.0;
    double next_pix = 6734.0;
    double next_base = kBaseHalfPs;
    double next_casc = kExactHalfPs;
    double next_dps = kExactHalfPs;
    double dps_half_ps = kExactHalfPs;
    bool toggle = false;
    unsigned display_pending = 0;
    bool saw_raster_aligned = false, saw_video_de = false, prev_hs = false, saw_hs_rise = false, saw_hs_period = false, saw_hs_width = false;
    uint64_t pixel_edges = 0, checked_aligned_cycles = 0, hs_rise_cycle = 0, prev_hs_rise_cycle = 0;

    Board() : root(*dut.rootp) {
        dut.clk_sys = 0;
        dut.machine_clk = 0;
        dut.pixel_clk = 0;
        dut.base_clk = 0;
        dut.cascade_clk = 0;
        dut.dps_clk = 0;
        dut.reset_n = 0;
        dut.pixel_reset_n = 0;
        dut.scanout_reset_n = 0;
        dut.video_ready = 1;
        dut.stream_ready = 1;
        dut.clock_fault = 0;
        dut.computer_read = 0;
        dut.computer_write = 0;
        dut.telemetry_read = 0;
        dut.telemetry_write = 0;
        dut.telemetry_byteenable = 0xf;
        dut.telemetry_address = 0;
        dut.telemetry_writedata = 0;
        dut.scanout_read = 0;
        dut.scanout_write = 0;
        dut.avm_waitrequest = 0;
        dut.avm_readdatavalid = 0;
        dut.pll1_locked = 1;
        dut.cascade_locked = 1;
        dut.hvio_init_done = 1;
        dut.dps_overrun = 0;
        dut.dps_step_toggle = 0;
        dut.hvio_init_shadow = 0xA900082Au;
        dut.hvio_init_rd_raw[0] = 0xAABBCCDDu;
        dut.hvio_init_rd_raw[1] = 0x2A001122u;
        dut.hvio_init_rd_raw[2] = 0xA900u;
        dut.eval();
        run_sys(16);
        dut.reset_n = 1;
        dut.pixel_reset_n = 1;
        dut.scanout_reset_n = 1;
        run_sys(16);
    }

    // Advance to the next clock edge; returns 1 on clk_sys rising edge.
    int step() {
        double best = std::min(std::min(next_sys, next_mach),
                               std::min(std::min(next_pix, next_base), std::min(next_casc, next_dps)));
        now_ps = best;
        int ret = 0;
        if (next_sys == best) {
            next_sys += static_cast<double>(kSysHalfPs);
            dut.clk_sys = !dut.clk_sys;
            if (dut.clk_sys) {
                ret = 1;
                dut.avm_readdatavalid = (display_pending != 0) ? 1 : 0;
                dut.avm_response = 0;
                if (dut.avm_readdatavalid) --display_pending;
                if (dut.avm_read && !dut.avm_waitrequest) display_pending += dut.avm_burstcount;
            }
        }
        if (next_mach == best) {
            next_mach += static_cast<double>(kMachHalfPs);
            dut.machine_clk = !dut.machine_clk;
        }
        const bool pix_edge = (next_pix == best);
        if (next_pix == best) {
            next_pix += static_cast<double>(kPixHalfPs);
            dut.pixel_clk = !dut.pixel_clk;
        }
        if (next_base == best) {
            next_base += kBaseHalfPs;
            dut.base_clk = !dut.base_clk;
        }
        if (next_casc == best) {
            next_casc += kExactHalfPs;
            dut.cascade_clk = !dut.cascade_clk;
        }
        if (next_dps == best) {
            next_dps += dps_half_ps;
            dut.dps_clk = !dut.dps_clk;
        }
        dut.eval();
        if (pix_edge && dut.pixel_clk) {
            ++pixel_edges;
            if (dut.video_de) saw_video_de = true;
            if (dut.pixel_reset_n && root.fes_de25_clktest_standard__DOT__raster_aligned) {
                saw_raster_aligned = true;
                ++checked_aligned_cycles;
                require(((root.fes_de25_clktest_standard__DOT__machine_video >> 25) & 3u) ==
                            ((root.fes_de25_clktest_standard__DOT__scanout_video >> 25) & 3u),
                        "machine and scanout HS/VS phase drifted after alignment");
            }
            const bool hs = dut.video_hs != 0;
            if (!prev_hs && hs) {
                if (saw_hs_rise) {
                    require(pixel_edges - prev_hs_rise_cycle == 1650u,
                            "HS period discontinuous across raster alignment or frame boundary");
                    saw_hs_period = true;
                }
                prev_hs_rise_cycle = pixel_edges;
                hs_rise_cycle = pixel_edges;
                saw_hs_rise = true;
            } else if (prev_hs && !hs && saw_hs_rise) {
                require(pixel_edges - hs_rise_cycle == 40u,
                        "HS pulse width distorted across raster alignment or frame boundary");
                saw_hs_width = true;
            }
            prev_hs = hs;
        }
        return ret;
    }

    void run_sys(int cycles) {
        for (int i = 0; i < cycles;) {
            if (step() == 1) ++i;
        }
    }

    void write(uint32_t addr, uint32_t val) {
        dut.computer_address = addr;
        dut.computer_writedata = val;
        dut.computer_byteenable = 0xf;
        dut.computer_write = 1;
        dut.eval();
        for (int i = 0; i < 32; ++i) {
            const bool accepted = !dut.computer_waitrequest;
            run_sys(1);
            if (accepted) {
                dut.computer_write = 0;
                require(dut.computer_writeresponsevalid && dut.computer_response == 0,
                        "computer write refused");
                return;
            }
        }
        fail("computer write stalled");
    }

    uint32_t read(uint32_t addr) {
        dut.computer_address = addr;
        dut.computer_read = 1;
        dut.eval();
        for (int i = 0; i < 80; ++i) {
            const bool accepted = !dut.computer_waitrequest;
            run_sys(1);
            if (accepted) {
                dut.computer_read = 0;
                require(dut.computer_readdatavalid && dut.computer_response == 0,
                        "computer read refused");
                return dut.computer_readdata;
            }
        }
        fail("computer read stalled");
    }

    uint32_t telemetry_read(uint32_t offset) {
        dut.telemetry_address = offset;
        dut.telemetry_read = 1;
        dut.eval();
        for (int i = 0; i < 16; ++i) {
            const bool accepted = !dut.telemetry_waitrequest;
            run_sys(1);
            if (accepted) {
                dut.telemetry_read = 0;
                require(dut.telemetry_readdatavalid && dut.telemetry_response == 0,
                        "telemetry read refused");
                return dut.telemetry_readdata;
            }
        }
        fail("telemetry read stalled");
    }

    void telemetry_write(uint32_t offset, uint32_t val) {
        dut.telemetry_address = offset;
        dut.telemetry_writedata = val;
        dut.telemetry_byteenable = 0xf;
        dut.telemetry_write = 1;
        dut.eval();
        for (int i = 0; i < 16; ++i) {
            const bool accepted = !dut.telemetry_waitrequest;
            run_sys(1);
            if (accepted) {
                dut.telemetry_write = 0;
                require(dut.telemetry_writeresponsevalid && dut.telemetry_response == 0,
                        "telemetry write refused");
                return;
            }
        }
        fail("telemetry write stalled");
    }

    uint32_t request(uint32_t opcode, uint32_t index, uint32_t argument) {
        toggle = !toggle;
        write(kGpo, (opcode << 24) | (index << 16) | argument | (toggle ? 0x80000000u : 0));
        for (int i = 0; i < 4096; ++i) {
            const uint32_t word = read(kGpi);
            if ((word >> 24) == 0xf5 && ((word >> 23) & 1u) == static_cast<uint32_t>(toggle))
                return word;
        }
        fail("mailbox did not acknowledge");
    }

    uint16_t ok(uint32_t opcode, uint32_t index, uint32_t argument, const char *what) {
        const uint32_t word = request(opcode, index, argument);
        if (word & 0x400000u)
            fail(std::string(what) + " error " + std::to_string(word & 0xffff));
        return static_cast<uint16_t>(word);
    }
};

} // namespace

int main(int argc, char **argv) {
    Verilated::commandArgs(argc, argv);
    Board b;

    require(b.ok(1, 0, 0, "identity") == 0x4546, "identity differs");
    require((b.ok(1, 7, 0, "capabilities") & 0x200f) == 0x200f, "shell capabilities differ");
    b.ok(2, 0, 1, "release");
    require(b.dut.dps_enable == 1, "dps_enable should default to 1");
    require(b.dut.ui_active == 0, "ui_active should stay low at boot");

    // 2 * GATE_CYCLES (10000) + CDC latency -> first valid delta window completes.
    for (int i = 0; i < 30000 && (!b.dut.casc_pass || !b.dut.dps_pass); ++i)
        b.run_sys(1);

    require(b.dut.casc_pass == 1 && b.dut.casc_fail == 0, "expected CASCADE PASS");
    require(b.dut.dps_pass == 1 && b.dut.dps_fail == 0, "expected DPS PASS");
    require(b.dut.cascade_hz_obs >= 12280000u && b.dut.cascade_hz_obs <= 12290000u,
            "unexpected cascade_hz_obs");
    require(b.dut.base_hz_obs >= 12280000u && b.dut.base_hz_obs <= 12300000u,
            "unexpected base_hz_obs");

    // Verify LWH2F telemetry CSR reads and live DPS enable/disable control.
    b.dut.dps_step_toggle = 1;
    b.run_sys(8);
    require(b.telemetry_read(0x00) == 0x434C4B54u, "telemetry MAGIC mismatch");
    require(b.telemetry_read(0x04) == 0x00010004u, "telemetry VERSION mismatch");
    const uint32_t st = b.telemetry_read(0x08);
    require((st & 0x5u) == 0x5u, "telemetry STATUS missing casc_pass/dps_pass");
    require((st & 0xau) == 0u, "telemetry STATUS unexpected fail bits");
    require((st & 0xff0u) == 0xf70u, "telemetry STATUS missing lock/init/alive/dps_en bits (or overrun set)");
    require(b.telemetry_read(0x0c) == 12288000u, "telemetry TARGET_HZ mismatch");
    require(b.telemetry_read(0x10) == b.dut.base_hz_obs, "telemetry BASE_HZ mismatch");
    require(b.telemetry_read(0x14) == b.dut.cascade_hz_obs, "telemetry CASCADE_HZ mismatch");
    require(b.telemetry_read(0x18) == b.dut.dps_hz_obs, "telemetry DPS_HZ mismatch");
    const uint32_t seqs = b.telemetry_read(0x20);
    require((seqs & 0xffu) > 0u && ((seqs >> 8) & 0xffu) > 0u && ((seqs >> 16) & 0xffu) > 0u,
            "telemetry sample counters should be > 0");
    require(b.telemetry_read(0x24) == 0xA900082Au, "telemetry INIT_SHADOW mismatch");
    require(b.telemetry_read(0x28) == 0xAABBCCDDu, "telemetry INIT_RD_RAW0 mismatch");
    require(b.telemetry_read(0x2c) == 0x2A001122u, "telemetry INIT_RD_RAW1 mismatch");
    require(b.telemetry_read(0x38) == 0x0000A900u, "telemetry INIT_RD_RAW2 mismatch");
    require(b.telemetry_read(0x34) == 1u, "telemetry DPS_CTRL should default to 1");
    b.telemetry_write(0x34, 0u);
    b.run_sys(64);
    require(b.telemetry_read(0x34) == 0u && b.dut.dps_enable == 0, "telemetry DPS_CTRL=0 did not disable DPS");
    b.telemetry_write(0x34, 1u);
    b.run_sys(64);
    require(b.telemetry_read(0x34) == 1u && b.dut.dps_enable == 1, "telemetry DPS_CTRL=1 did not re-enable DPS");

    // Negative control: detune dps_clk back to unpulled 12.289157 MHz with tight TOLERANCE?
    // Wait: SCALE_MUL=1000 gives 1 kHz quantum; simulate an unpulled frequency outside TOLERANCE_HZ (12.310 MHz)
    // to verify real-time FAIL transition across the next window.
    b.dps_half_ps = 40617.384240; // ~12.310 MHz (+1800 ppm, +22 kHz off target)
    bool dps_failed = false;
    for (int i = 0; i < 30000; ++i) {
        b.run_sys(1);
        if (b.dut.dps_fail == 1 && b.dut.dps_pass == 0) {
            dps_failed = true;
            break;
        }
    }
    require(dps_failed, "expected DPS FAIL when clock drifts outside tolerance");

    while (!b.saw_video_de || !b.saw_raster_aligned || b.checked_aligned_cycles <= 1650u * 750u) {
        if (b.pixel_edges > 3000000u) fail("full aligned 720p frame continuity check timed out");
        b.step();
    }
    require(b.saw_video_de && !b.dut.ui_active, "status_video raster did not reach video output");
    require(b.saw_hs_period && b.saw_hs_width, "HS continuity check did not observe period and width");

    b.ok(2, 0, 0, "hold");
    std::cout << "PASS clktest managed shell: transport, dual fractional measurement PASS, and detune FAIL\n";
    return 0;
}

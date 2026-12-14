// SPDX-License-Identifier: GPL-2.0-or-later
// Genuine asynchronous 3-clock Verilator testbench for fes_de25_min_session_display:
// machine_clk (120.5 MHz), clk_sys (100.0 MHz), pixel_clk (74.25 MHz).
#include "Vfes_de25_min_session_display.h"
#include "generated/fes_de25_scanout.h"
#include "verilated.h"

#include <algorithm>
#include <array>
#include <cstdint>
#include <deque>
#include <iostream>
#include <sstream>
#include <stdexcept>
#include <string>

static void require(bool condition, const std::string& message) {
    if (!condition) throw std::runtime_error(message);
}

static void equal(std::uint64_t actual, std::uint64_t expected, const std::string& message) {
    if (actual == expected) return;
    std::ostringstream detail;
    detail << message << ": got 0x" << std::hex << actual << ", expected 0x" << expected;
    throw std::runtime_error(detail.str());
}

struct MinSessionTB {
    Vfes_de25_min_session_display dut;
    std::uint64_t time_ps = 0;
    std::uint64_t next_mach_ps = 4149;  // ~120.51 MHz half period
    std::uint64_t next_sys_ps = 5000;   // 100.00 MHz half period
    std::uint64_t next_pix_ps = 6734;   // ~74.25 MHz half period

    static constexpr std::uint64_t kMachHalfPs = 4149;
    static constexpr std::uint64_t kSysHalfPs = 5000;
    static constexpr std::uint64_t kPixHalfPs = 6734;

    std::uint32_t grant_base = 0x26000000u;
    std::array<std::uint32_t, 2> slot_rgb{{0x00123456u, 0x00abcdefu}};
    unsigned active_slot = 1;
    std::deque<std::uint32_t> pending_addrs;

    bool track_pixels = false;
    bool expect_crop = false;
    unsigned h = 0, v = 0;
    bool in_frame = false;
    bool prev_vs = false, prev_hs = false;
    std::uint64_t de_pixels = 0;
    std::uint64_t pillar_zero_pixels = 0;
    std::uint64_t checked_active_pixels = 0;
    std::uint64_t vsync_toggles = 0;
    std::uint64_t line16_toggles = 0;
    std::uint8_t prev_vsync_toggle = 0;
    std::uint8_t prev_line16_toggle = 0;

    MinSessionTB() {
        dut.machine_clk = 0;
        dut.clk_sys = 0;
        dut.pixel_clk = 0;
        dut.reset_n = 0;
        dut.pixel_reset_n = 0;
        dut.exec_reset = 0;
        dut.clock_fault = 0;
        dut.display_ready = 0;
        dut.stream_ready = 0;
        dut.crop_960 = 0;
        dut.request = 0;
        dut.opcode = 0;
        dut.index = 0;
        dut.argument = 0;
        dut.address = 0;
        dut.read = 0;
        dut.write = 0;
        dut.byteenable = 0;
        dut.writedata = 0;
        dut.avm_waitrequest = 0;
        dut.avm_readdatavalid = 0;
        dut.avm_response = 0;
        for (int i = 0; i < 4; ++i) dut.avm_readdata[i] = 0;
        dut.eval();
        step_sys(4);
        dut.reset_n = 1;
        dut.pixel_reset_n = 1;
        dut.stream_ready = 1;
        dut.display_ready = 1;
        step_sys(16);
        require(dut.locked && !dut.faulted && !dut.ui_active && dut.quiesced_sys, "initial cold state");
    }

    ~MinSessionTB() { dut.final(); }

    void advance_edge() {
        const std::uint64_t next_t = std::min({next_mach_ps, next_sys_ps, next_pix_ps});
        const bool mach_hit = (next_t == next_mach_ps);
        const bool sys_hit = (next_t == next_sys_ps);
        const bool pix_hit = (next_t == next_pix_ps);
        time_ps = next_t;

        bool sys_rising = false;
        bool pix_rising = false;

        if (mach_hit) {
            dut.machine_clk = !dut.machine_clk;
            next_mach_ps += kMachHalfPs;
        }
        if (sys_hit) {
            dut.clk_sys = !dut.clk_sys;
            sys_rising = (dut.clk_sys != 0);
            next_sys_ps += kSysHalfPs;
        }
        if (pix_hit) {
            dut.pixel_clk = !dut.pixel_clk;
            pix_rising = (dut.pixel_clk != 0);
            next_pix_ps += kPixHalfPs;
        }

        if (sys_rising) {
            if (!pending_addrs.empty()) {
                const std::uint32_t addr = pending_addrs.front();
                pending_addrs.pop_front();
                const unsigned slot = (addr - grant_base) / FES_DE25_SCANOUT_SLOT_BYTES;
                const std::uint32_t px = slot_rgb.at(slot);
                for (int i = 0; i < 4; ++i) dut.avm_readdata[i] = px;
                dut.avm_readdatavalid = 1;
                dut.avm_response = 0;
            } else {
                dut.avm_readdatavalid = 0;
                dut.avm_response = 0;
            }
            if (dut.avm_read && !dut.avm_waitrequest) {
                require(dut.avm_address >= grant_base &&
                        std::uint64_t(dut.avm_address) + 16ull * dut.avm_burstcount <=
                        std::uint64_t(grant_base) + FES_DE25_SCANOUT_ALLOCATION_BYTES,
                        "DMA read outside grant window");
                for (unsigned b = 0; b < dut.avm_burstcount; ++b)
                    pending_addrs.push_back(dut.avm_address + 16u * b);
            }
        }

        dut.eval();
        if (sys_rising) {
            dut.avm_readdatavalid = 0;
            dut.avm_response = 0;
        }

        if (pix_rising) {
            if (dut.hdmi_vsync_toggle != prev_vsync_toggle) {
                ++vsync_toggles;
                prev_vsync_toggle = dut.hdmi_vsync_toggle;
            }
            if (dut.hdmi_line16_toggle != prev_line16_toggle) {
                ++line16_toggles;
                prev_line16_toggle = dut.hdmi_line16_toggle;
            }
            if (dut.video_vs && !prev_vs) {
                in_frame = true;
                h = 0;
                v = 0;
            }
            if (track_pixels && dut.video_de) {
                const bool cropped_band = expect_crop && (h < 160u || h >= 1120u);
                const std::uint32_t expected_rgb = cropped_band ? 0u : slot_rgb[active_slot];
                equal(dut.video_rgb, expected_rgb, cropped_band ? "pillarbox rgb" : "active rgb");
                if (cropped_band) ++pillar_zero_pixels;
                else ++checked_active_pixels;
                if (++h == 1280u) {
                    h = 0;
                    ++v;
                }
            }
            if (dut.video_de) ++de_pixels;
            prev_vs = dut.video_vs;
            prev_hs = dut.video_hs;
        }
    }

    void step_sys(unsigned cycles) {
        for (unsigned i = 0; i < cycles; ++i) {
            while (!dut.clk_sys) advance_edge();
            while (dut.clk_sys) advance_edge();
        }
    }

    void step_mach(unsigned cycles) {
        for (unsigned i = 0; i < cycles; ++i) {
            while (!dut.machine_clk) advance_edge();
            while (dut.machine_clk) advance_edge();
        }
    }

    void write_csr(std::uint32_t offset, std::uint32_t value) {
        while (dut.clk_sys != 0) advance_edge();
        dut.address = offset;
        dut.writedata = value;
        dut.byteenable = 0xf;
        dut.write = 1;
        dut.read = 0;
        dut.eval();
        step_sys(1);
        require(dut.writeresponsevalid && !dut.response, "CSR write ack");
        dut.write = 0;
        dut.byteenable = 0;
        step_sys(1);
    }

    std::uint32_t read_csr(std::uint32_t offset) {
        while (dut.clk_sys != 0) advance_edge();
        dut.address = offset;
        dut.byteenable = 0xf;
        dut.read = 1;
        dut.write = 0;
        dut.eval();
        step_sys(1);
        require(dut.readdatavalid && !dut.response, "CSR read ack");
        const std::uint32_t val = dut.readdata;
        dut.read = 0;
        step_sys(1);
        return val;
    }

    std::uint16_t gp(std::uint8_t op, std::uint8_t idx, std::uint16_t arg) {
        while (dut.machine_clk != 0) advance_edge();
        dut.opcode = op;
        dut.index = idx;
        dut.argument = arg;
        dut.request = 1;
        dut.eval();
        for (unsigned t = 0; t < 200; ++t) {
            step_mach(1);
            if (dut.response_valid) {
                require(!dut.response_error, "GP command unexpected error");
                const std::uint16_t out = dut.response_data;
                dut.request = 0;
                dut.eval();
                step_mach(4);
                require(!dut.response_valid, "GP response stayed high after request drop");
                return out;
            }
        }
        throw std::runtime_error("GP request timed out");
    }

    void submit_frame(std::uint32_t sequence, std::uint32_t slot) {
        write_csr(FES_DE25_SCANOUT_GRANT_LO_OFFSET, grant_base);
        write_csr(FES_DE25_SCANOUT_GRANT_HI_OFFSET, 0);
        write_csr(FES_DE25_SCANOUT_GRANT_SPAN_OFFSET, FES_DE25_SCANOUT_ALLOCATION_BYTES);
        write_csr(FES_DE25_SCANOUT_GENERATION_LO_OFFSET, 0x11112222u);
        write_csr(FES_DE25_SCANOUT_GENERATION_HI_OFFSET, 0x33334444u);
        write_csr(FES_DE25_SCANOUT_SEQUENCE_OFFSET, sequence);
        write_csr(FES_DE25_SCANOUT_SLOT_OFFSET, slot);
        write_csr(FES_DE25_SCANOUT_COMMAND_OFFSET, FES_DE25_SCANOUT_COMMAND_SUBMIT);
    }
};

int main(int argc, char** argv) {
    Verilated::commandArgs(argc, argv);
    MinSessionTB tb;

    // 1. MENU_INFO contract (picture rectangle 160, 0, 960, 720 and premultiplied RGBA format 2).
    equal(tb.gp(0x12, 0, 0), 1280u, "menu width");
    equal(tb.gp(0x12, 1, 0), 720u, "menu height");
    equal(tb.gp(0x12, 7, 0), 2u, "pixel format premultiplied RGBA");
    equal(tb.gp(0x12, 14, 0), 160u, "picture left");
    equal(tb.gp(0x12, 15, 0), 0u, "picture top");
    equal(tb.gp(0x12, 16, 0), 960u, "picture width");
    equal(tb.gp(0x12, 17, 0), 720u, "picture height");

    // 2. Configure & enable session display via GP, submit cropped frame via CSR.
    tb.gp(0x13, 0, 1);  // MENU_CONFIGURE layout=1
    tb.gp(0x14, 0, 1);  // MENU_CONTROL enable=1
    tb.dut.crop_960 = 1;
    tb.expect_crop = true;
    tb.active_slot = 1;
    tb.submit_frame(1, 1);

    // Wait for ui_active to assert on scanout frame start.
    for (unsigned i = 0; i < 400000 && !tb.dut.ui_active; ++i) tb.step_sys(1);
    require(tb.dut.ui_active && !tb.dut.quiesced_sys, "ui_active asserted and quiesced_sys dropped");

    // Check active pixels + pillarbox across one complete 720p60 frame aligned to VSYNC.
    while (!tb.dut.video_vs) tb.step_sys(1);
    while (tb.dut.video_vs) tb.step_sys(1);
    tb.checked_active_pixels = 0;
    tb.pillar_zero_pixels = 0;
    tb.track_pixels = true;
    tb.h = 0; tb.v = 0;
    const std::uint64_t vs0 = tb.vsync_toggles;
    const std::uint64_t l16_0 = tb.line16_toggles;
    for (unsigned i = 0; i < 2000000 && (tb.checked_active_pixels < 960u * 720u || tb.pillar_zero_pixels < 320u * 720u); ++i) {
        tb.step_sys(1);
        if (tb.dut.faulted) {
            tb.write_csr(FES_DE25_SCANOUT_COMMAND_OFFSET, FES_DE25_SCANOUT_COMMAND_SNAPSHOT);
            std::cerr << "FAULT i=" << i
                      << " errs=0x" << std::hex << tb.read_csr(FES_DE25_SCANOUT_SNAPSHOT_ERRORS_OFFSET)
                      << " uf=0x" << tb.read_csr(FES_DE25_SCANOUT_SNAPSHOT_UNDERFLOWS_OFFSET)
                      << " state=0x" << tb.read_csr(FES_DE25_SCANOUT_FIRST_FAULT_STATE_OFFSET)
                      << " occ=0x" << tb.read_csr(FES_DE25_SCANOUT_FIRST_FAULT_OCCUPANCY_OFFSET)
                      << std::dec << "\n";
            require(false, "no fault during cropped scanout");
        }
    }
    tb.step_sys(20000);
    require(tb.vsync_toggles > vs0 && tb.line16_toggles > l16_0 + 40, "beacon toggles fired across frame");
    require(tb.checked_active_pixels >= 960u * 720u && tb.pillar_zero_pixels >= 320u * 720u,
            "verified 960x720 active box and 320x720 pillarbox");

    // 3. Quiesce via GP and STOP via CSR -> drained & quiesced_sys returns to 1.
    tb.track_pixels = false;
    tb.write_csr(FES_DE25_SCANOUT_COMMAND_OFFSET, FES_DE25_SCANOUT_COMMAND_STOP);
    for (unsigned i = 0; i < 200000 &&
         !(tb.read_csr(FES_DE25_SCANOUT_STATUS_OFFSET) & FES_DE25_SCANOUT_STATUS_DRAINED); ++i) {
        tb.step_sys(10);
    }
    tb.gp(0x14, 0, 0);  // MENU_CONTROL quiesce=0
    for (unsigned i = 0; i < 500 && !tb.dut.quiesced_sys; ++i) tb.step_mach(1);
    require(tb.dut.quiesced_sys && !tb.dut.ui_active && !tb.dut.faulted, "clean quiesce");

    std::cout << "PASS fes_de25_min_session_display 3-clock Verilator suite\n";
    return 0;
}

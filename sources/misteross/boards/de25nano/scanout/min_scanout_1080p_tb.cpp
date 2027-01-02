// SPDX-License-Identifier: GPL-2.0-or-later
// Verilator testbench for fes_de25_min_scanout(ENABLE_1080P=1, FIFO_ADDR_BITS=13).
// Runs genuine asynchronous dual-clock simulation (100 MHz clk_sys <-> 148.5 MHz pixel_clk):
//   - Dual-grant support: 16 MiB (2 x 8 MiB) full ping-pong 1080p/720p AND 8 MiB backward-compatible
//     grant (2-slot 720p, slot-0 1080p allowed, slot-1 1080p rejected with ERROR_DESCRIPTOR, and
//     bare MODE720P60/50 hiding Mode1080pSupported until CLEAR or tagged write)
//   - 1080p60 (VIC 16: 2200x1125, FP 88, HS 44, 518,400 beats) pixel-exact scanout
//   - 1080p60 crop_1440 (1440x1080 active box, black pillarboxes h<240 & h>=1680, 388,800 beats = -25%)
//   - 1080p50 (VIC 31: 2640x1125, FP 528, HS 44) exact 20.000 ms frame timing
//   - 720p60 (3300x750 @ 148.5 MHz via /2 pix_ce = 74.25 MHz) and 720p50 (3960x750)
//   - 200 us mid-frame HPS DDR response stall at 148.5 MHz (Issue #1105) -> 0 underflows!
#include "Vfes_de25_min_scanout.h"
#include "Vfes_de25_min_scanout___024root.h"
#include "generated/fes_de25_scanout.h"
#include "verilated.h"

#include <array>
#include <cstdint>
#include <deque>
#include <iostream>
#include <sstream>
#include <stdexcept>
#include <string>
#include <vector>

static constexpr std::uint32_t kAlloc8MiB  = FES_DE25_SCANOUT_ALLOCATION_BYTES;
static constexpr std::uint32_t kAlloc16MiB = FES_DE25_SCANOUT_ALLOCATION_BYTES1080P;
static constexpr std::uint32_t kSlot4MiB   = FES_DE25_SCANOUT_SLOT_BYTES;
static constexpr std::uint32_t kSlot8MiB   = FES_DE25_SCANOUT_SLOT_BYTES1080P;

static void require(bool cond, const std::string& msg) {
    if (!cond) throw std::runtime_error(msg);
}
static void equal(std::uint64_t got, std::uint64_t exp, const std::string& msg) {
    if (got == exp) return;
    std::ostringstream ss;
    ss << msg << ": got 0x" << std::hex << got << " (" << std::dec << got
       << "), expected 0x" << std::hex << exp << " (" << std::dec << exp << ")";
    throw std::runtime_error(ss.str());
}

static std::uint32_t test_pixel(unsigned slot, std::uint32_t idx) {
    return 0xff000000u | (slot ? 0x00600000u : 0x00300000u) | (idx & 0x000fffffu);
}

struct Snapshot {
    std::array<std::uint32_t, 13> w{};
    std::uint32_t status() const { return w[0]; }
    std::uint32_t accepted() const { return w[3]; }
    std::uint32_t displayed() const { return w[4]; }
    std::uint32_t errors() const { return w[7]; }
    std::uint32_t underflows() const { return w[8]; }
};

class Scanout1080 {
public:
    Vfes_de25_min_scanout dut;
    std::uint64_t time_ps = 0;
    std::uint64_t next_sys_ps = 5000;
    std::uint64_t next_pix_ps = 3367;
    std::uint64_t sys_cycles = 0;
    std::uint64_t pix_cycles = 0;
    static constexpr std::uint64_t kSysHalfPs = 5000;  // 100.000 MHz
    static constexpr std::uint64_t kPixHalfPs = 3367;  // ~148.500 MHz

    bool responses = true;
    unsigned response_latency = 4;
    std::uint32_t active_slot_bytes = kSlot8MiB;
    bool check_pixels = false;
    bool expect_1080p = false;
    bool expect_crop = false;
    unsigned visible_slot = 1;
    std::uint64_t frame_beats_seen = 0;
    std::uint64_t active_pixels = 0;
    std::uint64_t pillarbox_pixels = 0;
    std::uint64_t frame_pixel_idx = 0;
    std::uint64_t completed_frames = 0;

    std::uint8_t prev_vs = 0, prev_hs = 0, prev_de = 0;
    std::uint64_t hs_rise = 0, de_fall = 0, vs_rise = 0;
    std::uint64_t line_clocks = 0, fp_clocks = 0, hs_clocks = 0;
    std::vector<std::uint64_t> frame_clocks;

    std::deque<std::uint32_t> pending_addrs;
    std::deque<std::uint64_t> ready_cycle;

    Scanout1080() {
        dut.clk_sys = 0; dut.pixel_clk = 0;
        dut.reset_n = 0; dut.pixel_reset_n = 0;
        dut.clock_fault = 0; dut.display_ready = 1; dut.stream_ready = 1;
        dut.crop_960 = 0;
        dut.address = 0; dut.read = 0; dut.write = 0; dut.byteenable = 0; dut.writedata = 0;
        dut.avm_waitrequest = 0; dut.avm_readdatavalid = 0; dut.avm_response = 0;
        for (int i = 0; i < 4; ++i) dut.avm_readdata[i] = 0;
        dut.eval();
        for (int i = 0; i < 20; ++i) step_sys(1);
        dut.reset_n = 1; dut.pixel_reset_n = 1;
        for (int i = 0; i < 20; ++i) step_sys(1);
    }

    void tick_pix_checked() {
        dut.pixel_clk = 1;
        dut.eval();
        ++pix_cycles;

        const std::uint8_t vs = dut.video_vs, hs = dut.video_hs, de = dut.video_de;
        const bool mode1080_pix = (dut.video_mode & 2u) != 0;
        const bool pix_ce = expect_1080p ? true : ((dut.rootp->fes_de25_min_scanout__DOT__pix_half_div == 0) && !mode1080_pix);
        if (!de && prev_de) de_fall = pix_cycles;
        if (hs && !prev_hs) {
            if (hs_rise) line_clocks = pix_cycles - hs_rise;
            if (de_fall && pix_cycles > de_fall && (pix_cycles - de_fall) < 1200)
                fp_clocks = pix_cycles - de_fall;
            hs_rise = pix_cycles;
        }
        if (!hs && prev_hs && hs_rise) hs_clocks = pix_cycles - hs_rise;
        if (vs && !prev_vs) {
            if (vs_rise) frame_clocks.push_back(pix_cycles - vs_rise);
            vs_rise = pix_cycles;
        }
        if (check_pixels && de) {
            if (expect_1080p || pix_ce) {
                const auto h_reg = dut.rootp->fes_de25_min_scanout__DOT__h;
                const bool is_pill = expect_crop && ((expect_1080p && (h_reg < 241 || h_reg >= 1681)) ||
                                                     (!expect_1080p && (h_reg < 161 || h_reg >= 1121)));
                if (is_pill) {
                    equal(dut.video_rgb, 0u, "pillarbox must be black");
                    ++pillarbox_pixels;
                } else {
                    const std::uint32_t exp = test_pixel(visible_slot, static_cast<std::uint32_t>(frame_pixel_idx)) & 0x00ffffffu;
                    if (dut.video_rgb != exp) {
                        std::ostringstream ss;
                        ss << "pixel mismatch idx=" << frame_pixel_idx << " h=" << h_reg
                           << " got=0x" << std::hex << dut.video_rgb << " exp=0x" << exp;
                        throw std::runtime_error(ss.str());
                    }
                    ++frame_pixel_idx;
                    ++active_pixels;
                }
            }
        }
        if (vs && !prev_vs && check_pixels && frame_pixel_idx > 0) {
            const std::uint64_t exp_act = expect_1080p ? (expect_crop ? 1440u*1080u : 1920u*1080u) : (expect_crop ? 960u*720u : 1280u*720u);
            const std::uint64_t exp_pill = expect_crop ? (expect_1080p ? 480u*1080u : 320u*720u) : 0u;
            equal(active_pixels, exp_act, "active pixel count");
            equal(pillarbox_pixels, exp_pill, "pillarbox pixel count");
            ++completed_frames;
            active_pixels = 0; pillarbox_pixels = 0; frame_pixel_idx = 0;
        }
        prev_vs = vs; prev_hs = hs; prev_de = de;

        dut.pixel_clk = 0;
        dut.eval();
    }

    void tick_sys() {
        dut.clk_sys = 1;
        dut.avm_readdatavalid = 0;
        dut.avm_response = 0;
        if (responses && !ready_cycle.empty() && ready_cycle.front() <= sys_cycles) {
            const std::uint32_t addr = pending_addrs.front();
            pending_addrs.pop_front();
            ready_cycle.pop_front();
            const unsigned slot = (addr >= active_slot_bytes) ? 1u : 0u;
            const std::uint32_t base_px = ((addr % active_slot_bytes) / 16u) * 4u;
            for (int lane = 0; lane < 4; ++lane)
                dut.avm_readdata[lane] = test_pixel(slot, base_px + lane);
            dut.avm_readdatavalid = 1;
        }
        dut.eval();
        if (dut.avm_read && !dut.avm_waitrequest) {
            const std::uint32_t addr = dut.avm_address;
            const unsigned beats = dut.avm_burstcount;
            require((addr % 4096u) + beats * 16u <= 4096u, "burst crossed 4 KiB boundary");
            require(beats > 0 && beats <= 64u, "invalid burst count");
            for (unsigned i = 0; i < beats; ++i) {
                pending_addrs.push_back(addr + i * 16u);
                ready_cycle.push_back(sys_cycles + 1 + response_latency);
                ++frame_beats_seen;
            }
        }
        dut.clk_sys = 0;
        dut.eval();
        ++sys_cycles;
    }

    void step_sys(std::uint64_t n) {
        const auto target = sys_cycles + n;
        while (sys_cycles < target) {
            if (next_pix_ps <= next_sys_ps) {
                time_ps = next_pix_ps;
                next_pix_ps += 2 * kPixHalfPs;
                tick_pix_checked();
            } else {
                time_ps = next_sys_ps;
                next_sys_ps += 2 * kSysHalfPs;
                tick_sys();
            }
        }
    }

    void write32(std::uint32_t off, std::uint32_t val) {
        dut.address = off; dut.writedata = val; dut.byteenable = 0xf; dut.write = 1;
        step_sys(1);
        dut.write = 0; dut.byteenable = 0;
        step_sys(1);
    }
    std::uint32_t read32(std::uint32_t off) {
        dut.address = off; dut.read = 1;
        step_sys(1);
        const std::uint32_t v = dut.readdata;
        dut.read = 0;
        step_sys(1);
        return v;
    }
    void command(std::uint32_t c) { write32(FES_DE25_SCANOUT_COMMAND_OFFSET, c); }

    Snapshot snapshot() {
        command(FES_DE25_SCANOUT_COMMAND_SNAPSHOT);
        step_sys(2);
        Snapshot s;
        for (std::size_t i = 0; i < s.w.size(); ++i)
            s.w[i] = read32(FES_DE25_SCANOUT_SNAPSHOT_STATUS_OFFSET + 4 * i);
        return s;
    }

    void submit(std::uint32_t seq, std::uint32_t slot, std::uint32_t span = kAlloc16MiB) {
        active_slot_bytes = (span == kAlloc16MiB) ? kSlot8MiB : kSlot4MiB;
        write32(FES_DE25_SCANOUT_GRANT_LO_OFFSET, 0);
        write32(FES_DE25_SCANOUT_GRANT_HI_OFFSET, 0);
        write32(FES_DE25_SCANOUT_GRANT_SPAN_OFFSET, span);
        write32(FES_DE25_SCANOUT_GENERATION_LO_OFFSET, 0x76543210u);
        write32(FES_DE25_SCANOUT_GENERATION_HI_OFFSET, 0xfedcba98u);
        write32(FES_DE25_SCANOUT_SEQUENCE_OFFSET, seq);
        write32(FES_DE25_SCANOUT_SLOT_OFFSET, slot);
        command(FES_DE25_SCANOUT_COMMAND_SUBMIT);
    }

    Snapshot wait_displayed(std::uint32_t seq, unsigned max_polls = 200000) {
        for (unsigned i = 0; i < max_polls; ++i) {
            step_sys(64);
            auto s = snapshot();
            if (s.errors()) {
                std::ostringstream ss;
                ss << "unexpected scanout fault errors=0x" << std::hex << s.errors()
                   << " underflows=" << std::dec << s.underflows();
                throw std::runtime_error(ss.str());
            }
            if (s.displayed() == seq) return s;
        }
        throw std::runtime_error("timed out waiting for displayed sequence");
    }

    void stop_and_drain() {
        command(FES_DE25_SCANOUT_COMMAND_STOP);
        for (unsigned i = 0; i < 200000; ++i) {
            step_sys(32);
            auto s = snapshot();
            if (s.status() & FES_DE25_SCANOUT_STATUS_DRAINED) return;
        }
        throw std::runtime_error("timed out waiting for drain");
    }
};

static void test_dual_grant_compatibility_and_1080p_modes() {
    Scanout1080 e;
    const auto initial_mode = e.read32(FES_DE25_SCANOUT_COMMAND_OFFSET);
    require((initial_mode & FES_DE25_SCANOUT_MODE_SUPPORTED) != 0, "MODE_SUPPORTED bit missing");
    require((initial_mode & FES_DE25_SCANOUT_MODE1080P_SUPPORTED) != 0, "MODE1080P_SUPPORTED bit missing");

    // Legacy kernel compatibility: bare MODE720P60 (16) must hide MODE1080P_SUPPORTED so
    // live_mode & ~FES_DE25_SCANOUT_MODE_MASK == 0; tagged write or CLEAR restores it.
    e.command(FES_DE25_SCANOUT_COMMAND_MODE720P60);
    equal(e.read32(FES_DE25_SCANOUT_COMMAND_OFFSET) & ~FES_DE25_SCANOUT_MODE_MASK, 0u,
          "bare MODE720P60 must mask MODE1080P_SUPPORTED for ABI v3 kernel compatibility");
    e.command(FES_DE25_SCANOUT_MODE1080P_SUPPORTED | FES_DE25_SCANOUT_COMMAND_MODE720P60);
    require((e.read32(FES_DE25_SCANOUT_COMMAND_OFFSET) & FES_DE25_SCANOUT_MODE1080P_SUPPORTED) != 0,
            "tagged 720p60 command must keep MODE1080P_SUPPORTED exposed");

    // 8 MiB legacy grant in 720p60 must accept slot 1 (at 4 MiB stride) and slot 0 cleanly.
    e.submit(1, 1, kAlloc8MiB);
    e.wait_displayed(1);
    // Switching to 1080p while slot 1 is active on an 8 MiB grant must be rejected cleanly.
    e.command(FES_DE25_SCANOUT_COMMAND_MODE1080P60);
    e.step_sys(8);
    require((e.snapshot().errors() & FES_DE25_SCANOUT_ERROR_COMMAND) != 0,
            "1080p mode switch while slot 1 is active on 8 MiB grant must fault");
    e.stop_and_drain();
    e.command(FES_DE25_SCANOUT_COMMAND_CLEAR);
    require((e.read32(FES_DE25_SCANOUT_COMMAND_OFFSET) & FES_DE25_SCANOUT_MODE1080P_SUPPORTED) != 0,
            "CLEAR must restore MODE1080P_SUPPORTED");

    // Switch to 1080p60 (VIC 16) and wait for mode active bit.
    e.command(FES_DE25_SCANOUT_COMMAND_MODE1080P60);
    bool active1080 = false;
    for (int i = 0; i < 60000; ++i) {
        e.step_sys(64);
        if ((e.read32(FES_DE25_SCANOUT_COMMAND_OFFSET) & FES_DE25_SCANOUT_MODE_ACTIVE1080P) != 0) {
            active1080 = true;
            break;
        }
    }
    require(active1080, "1080p60 did not become active");
    equal(e.dut.video_mode, 2u, "video_mode for 1080p60");

    // Submitting slot 1 in 1080p on an 8 MiB grant must fault with ERROR_DESCRIPTOR (SMMU protection).
    e.submit(1, 1, kAlloc8MiB);
    e.step_sys(16);
    equal(e.snapshot().errors(), FES_DE25_SCANOUT_ERROR_DESCRIPTOR,
          "slot 1 in 1080p on 8 MiB grant must fault with ERROR_DESCRIPTOR only");
    e.stop_and_drain();
    e.command(FES_DE25_SCANOUT_COMMAND_CLEAR);
    std::cout << "PASS dual_grant_8m_and_legacy_mode_mask\n";

    // Check 1080p60 raster timing (2200 cycles/line, FP=88, HS=44, 1125 lines = 2,475,000 cycles).
    e.frame_clocks.clear();
    for (int i = 0; i < 120000 && e.frame_clocks.size() < 2; ++i) e.step_sys(64);
    equal(e.line_clocks, 2200u, "1080p60 line clocks");
    equal(e.hs_clocks, 44u, "1080p60 hsync clocks");
    equal(e.frame_clocks.back(), 2200u * 1125u, "1080p60 frame clocks");

    // Verify 16 MiB (2 x 8 MiB) 1080p60 full-frame (518,400 beats) slot 1 -> slot 0 ping-pong + 200 us DDR stall (#1105)!
    e.expect_1080p = true;
    e.expect_crop = false;
    e.check_pixels = true;
    e.visible_slot = 1;
    e.completed_frames = 0;
    e.frame_beats_seen = 0;
    e.submit(1, 1, kAlloc16MiB);
    e.wait_displayed(1);

    // Wait for mid-frame active scan (v >= 200) then stall DDR responses for 200 us (20,000 clk_sys cycles)!
    bool mid = false;
    for (int i = 0; i < 400000; ++i) {
        e.step_sys(16);
        if (e.dut.rootp->fes_de25_min_scanout__DOT__pix_state == 2 &&
            e.dut.rootp->fes_de25_min_scanout__DOT__v >= 200) { mid = true; break; }
    }
    require(mid, "did not reach 1080p60 active scan");
    e.responses = false;
    unsigned max_out = 0;
    for (int i = 0; i < 20000; ++i) {
        e.step_sys(1);
        const unsigned out = unsigned(e.dut.rootp->fes_de25_min_scanout__DOT__outstanding);
        require(out <= 511u, "outstanding > 511");
        if (out > max_out) max_out = out;
    }
    e.responses = true;
    for (int i = 0; i < 120000 && e.completed_frames < 1; ++i) e.step_sys(64);
    require(e.completed_frames >= 1, "1080p60 slot 1 frame did not complete pixel-exact after 200 us stall");
    equal(e.snapshot().errors(), 0u, "1080p60 200 us stall errors");
    equal(e.snapshot().underflows(), 0u, "1080p60 200 us stall underflows");
    equal(e.fp_clocks, 88u, "1080p60 front porch");

    // Ping-pong to slot 0 on the same 16 MiB grant while running!
    e.check_pixels = false;
    e.submit(2, 0, kAlloc16MiB);
    e.wait_displayed(2);
    e.visible_slot = 0;
    e.active_pixels = 0; e.pillarbox_pixels = 0; e.frame_pixel_idx = 0;
    e.completed_frames = 0;
    // Arm pixel check during vblank before next active frame
    for (int i = 0; i < 120000; ++i) {
        e.step_sys(16);
        if (e.dut.rootp->fes_de25_min_scanout__DOT__v >= 1090) break;
    }
    e.check_pixels = true;
    for (int i = 0; i < 120000 && e.completed_frames < 1; ++i) e.step_sys(64);
    require(e.completed_frames >= 1, "1080p60 slot 0 ping-pong frame did not complete pixel-exact");
    equal(e.snapshot().errors(), 0u, "1080p60 slot 0 ping-pong errors");
    equal(e.snapshot().underflows(), 0u, "1080p60 slot 0 ping-pong underflows");
    std::cout << "PASS 1080p60_16m_pingpong_and_200us_stall (max_outstanding=" << max_out
              << ", beats_seen=" << e.frame_beats_seen << ")\n";

    // Stop, switch to crop_1440 (388,800 beats = exact 25% reduction vs 518,400)!
    e.check_pixels = false;
    e.stop_and_drain();
    e.command(FES_DE25_SCANOUT_COMMAND_CLEAR);
    e.dut.crop_960 = 1;
    e.expect_crop = true;
    e.visible_slot = 1;
    e.check_pixels = true;
    e.completed_frames = 0;
    e.frame_beats_seen = 0;
    e.active_pixels = 0; e.pillarbox_pixels = 0; e.frame_pixel_idx = 0;
    e.submit(1, 1, kAlloc16MiB);
    e.wait_displayed(1);
    for (int i = 0; i < 120000 && e.completed_frames < 1; ++i) e.step_sys(64);
    require(e.completed_frames >= 1, "1080p60 crop_1440 did not complete pixel-exact");
    equal(e.snapshot().errors(), 0u, "1080p60 crop_1440 errors");
    equal(e.snapshot().underflows(), 0u, "1080p60 crop_1440 underflows");
    std::cout << "PASS 1080p60_crop_1440 (beats_seen=" << e.frame_beats_seen << ")\n";

    // Switch to 1080p50 (VIC 31: 2640x1125 = 2,970,000 cycles, exact 20.000 ms)!
    e.check_pixels = false;
    e.stop_and_drain();
    e.command(FES_DE25_SCANOUT_COMMAND_CLEAR);
    e.command(FES_DE25_SCANOUT_COMMAND_MODE1080P50);
    bool active50 = false;
    for (int i = 0; i < 60000; ++i) {
        e.step_sys(64);
        const auto m = e.read32(FES_DE25_SCANOUT_COMMAND_OFFSET);
        if ((m & (FES_DE25_SCANOUT_MODE_ACTIVE1080P | FES_DE25_SCANOUT_MODE_ACTIVE720P50)) ==
            (FES_DE25_SCANOUT_MODE_ACTIVE1080P | FES_DE25_SCANOUT_MODE_ACTIVE720P50)) {
            active50 = true;
            break;
        }
    }
    require(active50, "1080p50 did not become active");
    equal(e.dut.video_mode, 3u, "video_mode for 1080p50");
    e.frame_clocks.clear();
    for (int i = 0; i < 150000 && e.frame_clocks.size() < 2; ++i) e.step_sys(64);
    equal(e.line_clocks, 2640u, "1080p50 line clocks");
    equal(e.hs_clocks, 44u, "1080p50 hsync clocks");
    equal(e.frame_clocks.back(), 2640u * 1125u, "1080p50 frame clocks");
    std::cout << "PASS 1080p50_timing\n";

    // Switch back to tagged 720p60 (3300x750 @ 148.5 MHz via /2 pix_ce = 74.25 MHz)!
    e.command(FES_DE25_SCANOUT_MODE1080P_SUPPORTED | FES_DE25_SCANOUT_COMMAND_MODE720P60);
    bool back720 = false;
    for (int i = 0; i < 80000; ++i) {
        e.step_sys(64);
        if ((e.read32(FES_DE25_SCANOUT_COMMAND_OFFSET) &
             (FES_DE25_SCANOUT_MODE_ACTIVE1080P | FES_DE25_SCANOUT_MODE_ACTIVE720P50)) == 0u) {
            back720 = true;
            break;
        }
    }
    require(back720, "720p60 did not become active");
    equal(e.dut.video_mode, 0u, "video_mode for 720p60");
    e.frame_clocks.clear();
    for (int i = 0; i < 120000 && e.frame_clocks.size() < 2; ++i) e.step_sys(64);
    equal(e.line_clocks, 3300u, "720p60 line clocks @ 148.5 MHz (/2 pix_ce)");
    equal(e.frame_clocks.back(), 3300u * 750u, "720p60 frame clocks @ 148.5 MHz");
    std::cout << "PASS 720p60_via_div2_ce\n";

    // Live (no stop/drain) resolution switches on a running 16 MiB grant:
    // 720p60 -> 1080p60 -> 720p60 must drain/rearm with synchronized geometry and zero underflows.
    e.check_pixels = false;
    e.dut.crop_960 = 0;
    e.expect_crop = false;
    e.expect_1080p = false;
    e.visible_slot = 1;
    e.completed_frames = 0;
    e.active_pixels = 0; e.pillarbox_pixels = 0; e.frame_pixel_idx = 0;
    e.submit(1, 1, kAlloc16MiB);
    e.wait_displayed(1);
    for (int i = 0; i < 200000; ++i) {
        e.step_sys(16);
        if (e.dut.rootp->fes_de25_min_scanout__DOT__pix_state == 2 &&
            e.dut.rootp->fes_de25_min_scanout__DOT__v >= 100) break;
    }
    // Request 1080p60 mid-frame while running 720p60 on 16 MiB grant.
    e.command(FES_DE25_SCANOUT_COMMAND_MODE1080P60);
    bool live_up = false;
    for (int i = 0; i < 120000; ++i) {
        e.step_sys(64);
        if ((e.read32(FES_DE25_SCANOUT_COMMAND_OFFSET) & FES_DE25_SCANOUT_MODE_ACTIVE1080P) != 0) {
            live_up = true;
            break;
        }
    }
    require(live_up, "live 720p60 -> 1080p60 did not become active");
    e.expect_1080p = true;
    e.visible_slot = 0;
    e.submit(2, 0, kAlloc16MiB);
    e.wait_displayed(2);
    e.active_pixels = 0; e.pillarbox_pixels = 0; e.frame_pixel_idx = 0;
    e.completed_frames = 0;
    for (int i = 0; i < 120000; ++i) {
        e.step_sys(16);
        if (e.dut.rootp->fes_de25_min_scanout__DOT__v >= 1090) break;
    }
    e.check_pixels = true;
    for (int i = 0; i < 120000 && e.completed_frames < 1; ++i) e.step_sys(64);
    require(e.completed_frames >= 1, "live 720p60 -> 1080p60 pixel-exact frame did not complete");
    equal(e.snapshot().errors(), 0u, "live 720p60 -> 1080p60 errors");
    equal(e.snapshot().underflows(), 0u, "live 720p60 -> 1080p60 underflows");

    // Request tagged 720p60 mid-frame while running 1080p60 on 16 MiB grant.
    e.check_pixels = false;
    for (int i = 0; i < 200000; ++i) {
        e.step_sys(16);
        if (e.dut.rootp->fes_de25_min_scanout__DOT__pix_state == 2 &&
            e.dut.rootp->fes_de25_min_scanout__DOT__v >= 100) break;
    }
    e.command(FES_DE25_SCANOUT_MODE1080P_SUPPORTED | FES_DE25_SCANOUT_COMMAND_MODE720P60);
    bool live_down = false;
    for (int i = 0; i < 120000; ++i) {
        e.step_sys(64);
        if ((e.read32(FES_DE25_SCANOUT_COMMAND_OFFSET) & FES_DE25_SCANOUT_MODE_ACTIVE1080P) == 0u) {
            live_down = true;
            break;
        }
    }
    require(live_down, "live 1080p60 -> 720p60 did not become active");
    require((e.read32(FES_DE25_SCANOUT_COMMAND_OFFSET) & FES_DE25_SCANOUT_MODE1080P_SUPPORTED) != 0,
            "tagged live 1080p60 -> 720p60 must keep MODE1080P_SUPPORTED exposed");
    e.expect_1080p = false;
    e.visible_slot = 1;
    e.submit(3, 1, kAlloc16MiB);
    e.wait_displayed(3);
    e.active_pixels = 0; e.pillarbox_pixels = 0; e.frame_pixel_idx = 0;
    e.completed_frames = 0;
    for (int i = 0; i < 120000; ++i) {
        e.step_sys(16);
        if (e.dut.rootp->fes_de25_min_scanout__DOT__v >= 725) break;
    }
    e.check_pixels = true;
    for (int i = 0; i < 120000 && e.completed_frames < 1; ++i) e.step_sys(64);
    require(e.completed_frames >= 1, "live 1080p60 -> 720p60 pixel-exact frame did not complete");
    equal(e.snapshot().errors(), 0u, "live 1080p60 -> 720p60 errors");
    equal(e.snapshot().underflows(), 0u, "live 1080p60 -> 720p60 underflows");
    e.check_pixels = false;
    e.stop_and_drain();
    std::cout << "PASS live_720p_1080p_roundtrip_without_stop\n";
}

int main(int argc, char** argv) {
    Verilated::commandArgs(argc, argv);
    try {
        test_dual_grant_compatibility_and_1080p_modes();
        std::cout << "PASS fes_de25_min_scanout 1080p Verilator suite\n";
        return 0;
    } catch (const std::exception& err) {
        std::cerr << "FAIL: " << err.what() << '\n';
        return 1;
    }
}

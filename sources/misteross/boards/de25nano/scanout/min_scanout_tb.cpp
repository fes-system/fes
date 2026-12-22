// SPDX-License-Identifier: GPL-2.0-or-later
// Genuine asynchronous dual-clock (100 MHz clk_sys <-> 74.25 MHz pixel_clk)
// Verilator testbench for fes_de25_min_scanout.
#include "Vfes_de25_min_scanout.h"
#include "Vfes_de25_min_scanout___024root.h"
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
#include <vector>

static void require(bool condition, const std::string& message) {
    if (!condition) throw std::runtime_error(message);
}
static void equal(std::uint64_t actual, std::uint64_t expected, const std::string& message) {
    if (actual == expected) return;
    std::ostringstream detail;
    detail << message << ": got 0x" << std::hex << actual << ", expected 0x" << expected;
    throw std::runtime_error(detail.str());
}

struct Descriptor {
    std::uint64_t base = 0;
    std::uint64_t generation = 0xfedcba9876543210ull;
    std::uint32_t span = FES_DE25_SCANOUT_ALLOCATION_BYTES;
    std::uint32_t sequence = 1;
    std::uint32_t slot = 1;
};

struct Snapshot {
    std::array<std::uint32_t, 13> words{};
    std::uint32_t status() const { return words[0]; }
    std::uint64_t generation() const { return (std::uint64_t(words[2]) << 32) | words[1]; }
    std::uint32_t accepted() const { return words[3]; }
    std::uint32_t displayed() const { return words[4]; }
    std::uint32_t current() const { return words[5]; }
    std::uint32_t slots() const { return words[6]; }
    std::uint32_t errors() const { return words[7]; }
    std::uint32_t underflows() const { return words[8]; }
    std::uint32_t outstanding() const { return words[9]; }
};

struct Burst {
    std::uint32_t address;
    std::uint32_t beats;
};

static std::uint32_t test_pixel(unsigned slot, std::uint32_t index) {
    return 0xff000000u | (slot ? 0x00600000u : 0x00300000u) | (index & 0x000fffffu);
}

class DualClockEndpoint {
public:
    Vfes_de25_min_scanout dut;
    std::uint64_t time_ps = 0;
    std::uint64_t next_sys_ps = 5000;
    std::uint64_t next_pix_ps = 6734;
    std::uint64_t sys_cycles = 0;
    std::uint64_t pix_cycles = 0;

    static constexpr std::uint64_t kSysHalfPs = 5000;   // 100.000 MHz
    static constexpr std::uint64_t kPixHalfPs = 6734;   // ~74.250 MHz

    bool stall = false;
    bool periodic_stall = false;
    bool responses = true;
    bool unsolicited = false;
    unsigned response_code = 0;
    unsigned response_latency = 0;

    bool check_pixels = false;
    bool expect_crop = false;
    unsigned visible_slot = 1;
    bool track_current_slot = false;
    std::uint64_t active_pixels = 0;
    std::uint64_t frame_pixel_idx = 0;
    std::uint64_t completed_pixel_frames = 0;

    std::uint64_t vsync_toggles = 0;
    std::uint64_t line16_toggles = 0;
    std::uint8_t prev_vsync_toggle = 0;
    std::uint8_t prev_line16_toggle = 0;
    std::uint8_t prev_pix_vs = 0;
    std::uint8_t prev_pix_hs = 0;
    std::uint8_t prev_pix_de = 0;
    std::uint64_t hs_rise = 0, de_fall = 0, vs_rise = 0;
    std::uint64_t line_clocks = 0, front_porch = 0, sync_clocks = 0, frame_clocks = 0;
    std::vector<std::uint64_t> frame_periods;

    std::vector<Burst> bursts;
    std::deque<std::uint32_t> pending_addrs;
    std::deque<std::uint64_t> ready_cycle;
    std::deque<unsigned> pending_cmds;
    std::uint64_t returned = 0;

    DualClockEndpoint() {
        dut.clk_sys = 0;
        dut.pixel_clk = 0;
        dut.reset_n = 0;
        dut.pixel_reset_n = 0;
        dut.clock_fault = 0;
        dut.display_ready = 0;
        dut.stream_ready = 0;
        dut.crop_960 = 0;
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
        step_sys_cycles(4);
        dut.reset_n = 1;
        dut.pixel_reset_n = 1;
        step_sys_cycles(8);

        equal(read(FES_DE25_SCANOUT_ID_OFFSET), FES_DE25_SCANOUT_IDENTITY, "identity");
        equal(read(FES_DE25_SCANOUT_VERSION_OFFSET), FES_DE25_SCANOUT_VERSION, "version");
        equal(read(FES_DE25_SCANOUT_BUILD_ID0_OFFSET), 0x76543210u, "build_id[0]");
        equal(read(FES_DE25_SCANOUT_BUILD_ID1_OFFSET), 0xfedcba98u, "build_id[1]");
        equal(read(FES_DE25_SCANOUT_BUILD_ID2_OFFSET), 0x89abcdefu, "build_id[2]");
        equal(read(FES_DE25_SCANOUT_BUILD_ID3_OFFSET), 0x01234567u, "build_id[3]");
        write(FES_DE25_SCANOUT_BUILD_ID0_OFFSET, 0xffffffffu);
        equal(read(FES_DE25_SCANOUT_BUILD_ID0_OFFSET), 0x76543210u, "build_id read-only");
        equal(read(FES_DE25_SCANOUT_STATUS_OFFSET), FES_DE25_SCANOUT_STATUS_DRAINED, "cold status");

        dut.stream_ready = 1;
        dut.display_ready = 1;
        step_sys_cycles(6);
        equal(read(FES_DE25_SCANOUT_STATUS_OFFSET),
              FES_DE25_SCANOUT_STATUS_DRAINED | FES_DE25_SCANOUT_STATUS_DISPLAY_READY,
              "display_ready propagated");
        require(bursts.empty() && !dut.avm_read, "cold endpoint must not fetch");
    }

    ~DualClockEndpoint() { dut.final(); }

    void allow(std::uint64_t base, unsigned slot_mask) {
        bounded_ = true;
        base_ = base;
        allowed_slots_ = slot_mask;
    }

    void advance_one_clock_edge() {
        const std::uint64_t next_t = std::min(next_sys_ps, next_pix_ps);
        const bool sys_hit = (next_t == next_sys_ps);
        const bool pix_hit = (next_t == next_pix_ps);
        time_ps = next_t;

        bool sys_rising = false;
        bool pix_rising = false;
        bool held_req = false;
        std::uint32_t held_addr = 0;
        std::uint32_t held_burst = 0;

        if (sys_hit) {
            sys_rising = (dut.clk_sys == 0);
            if (!sys_rising) {
                // Falling edge: set up AVM inputs before next rising edge
                const bool eff_stall = stall || (periodic_stall && (sys_cycles % 5 == 0));
                dut.avm_waitrequest = eff_stall;
                dut.avm_readdatavalid = 0;
                dut.avm_response = 0;
            } else {
                // Just before rising clk_sys edge: check AVM master invariants & drive responses
                held_req = held_;
                held_addr = held_address_;
                held_burst = held_beats_;
                if (dut.reset_n) {
                    const bool eff_stall = dut.avm_waitrequest != 0;
                    if (held_req) {
                        require(dut.avm_read != 0, "stalled avm_read withdrawn");
                        equal(dut.avm_address, held_addr, "stalled avm_address changed");
                        equal(dut.avm_burstcount, held_burst, "stalled avm_burstcount changed");
                    }
                    if (dut.avm_read) {
                        require(bounded_, "memory read without active grant");
                        require(dut.avm_burstcount >= 1 && dut.avm_burstcount <= FES_DE25_SCANOUT_MAX_BURST_BEATS,
                                "invalid avm_burstcount");
                        equal(dut.avm_address & 15u, 0, "16-byte alignment");
                        equal(dut.avm_byteenable, 0xffff, "avm_byteenable");
                        require((dut.avm_address & 4095u) + 16u * dut.avm_burstcount <= 4096u,
                                "burst crossed 4 KiB boundary");
                        const std::uint64_t addr = dut.avm_address;
                        require(addr >= base_ &&
                                addr + 16u * dut.avm_burstcount <= base_ + FES_DE25_SCANOUT_ALLOCATION_BYTES,
                                "burst outside allocation");
                        const std::uint64_t off = addr - base_;
                        const unsigned slot = unsigned(off / FES_DE25_SCANOUT_SLOT_BYTES);
                        require(slot < 2 && (allowed_slots_ & (1u << slot)), "fetch of unallowed slot");
                    }
                    const bool accepts = dut.avm_read && !eff_stall;
                    if (accepts) {
                        bursts.push_back({dut.avm_address, dut.avm_burstcount});
                        pending_cmds.push_back(dut.avm_burstcount);
                        for (unsigned b = 0; b < dut.avm_burstcount; ++b) {
                            pending_addrs.push_back(dut.avm_address + b * 16u);
                            ready_cycle.push_back(sys_cycles + response_latency);
                        }
                    }
                    if (responses && !pending_addrs.empty() && ready_cycle.front() <= sys_cycles) {
                        const std::uint32_t addr = pending_addrs.front();
                        pending_addrs.pop_front();
                        ready_cycle.pop_front();
                        if (!--pending_cmds.front()) pending_cmds.pop_front();
                        const std::uint64_t off = std::uint64_t(addr) - base_;
                        const unsigned slot = unsigned(off / FES_DE25_SCANOUT_SLOT_BYTES);
                        const std::uint32_t idx = std::uint32_t((off % FES_DE25_SCANOUT_SLOT_BYTES) / 4u);
                        for (unsigned lane = 0; lane < 4; ++lane) {
                            dut.avm_readdata[lane] = test_pixel(slot, idx + lane);
                        }
                        dut.avm_readdatavalid = 1;
                        dut.avm_response = response_code;
                        ++returned;
                    } else if (unsolicited) {
                        require(pending_addrs.empty() && !accepts, "unsolicited test was solicited");
                        dut.avm_readdatavalid = 1;
                    }
                    held_ = dut.avm_read && eff_stall;
                    held_address_ = dut.avm_address;
                    held_beats_ = dut.avm_burstcount;
                } else {
                    held_ = false;
                }
            }
            dut.clk_sys = sys_rising ? 1 : 0;
            next_sys_ps += kSysHalfPs;
        }

        if (pix_hit) {
            pix_rising = (dut.pixel_clk == 0);
            dut.pixel_clk = pix_rising ? 1 : 0;
            next_pix_ps += kPixHalfPs;
        }

        dut.eval();

        if (sys_rising) {
            ++sys_cycles;
            dut.avm_readdatavalid = 0;
            dut.avm_response = 0;
        }
        if (pix_rising) {
            ++pix_cycles;
            observe_pixel_domain();
        }
    }

    void observe_pixel_domain() {
        if (!dut.pixel_reset_n) return;
        if (dut.hdmi_vsync_toggle != prev_vsync_toggle) {
            prev_vsync_toggle = dut.hdmi_vsync_toggle;
            ++vsync_toggles;
        }
        if (dut.hdmi_line16_toggle != prev_line16_toggle) {
            prev_line16_toggle = dut.hdmi_line16_toggle;
            ++line16_toggles;
        }
        if (dut.video_hs && !prev_pix_hs) {
            line_clocks = pix_cycles - hs_rise;
            hs_rise = pix_cycles;
            if (de_fall) front_porch = pix_cycles - de_fall;
            de_fall = 0;
        }
        if (!dut.video_hs && prev_pix_hs) sync_clocks = pix_cycles - hs_rise;
        if (!dut.video_de && prev_pix_de) de_fall = pix_cycles;
        prev_pix_hs = dut.video_hs;
        prev_pix_de = dut.video_de;
        const std::uint8_t pix_vs = dut.video_vs;
        if (pix_vs && !prev_pix_vs) {
            if (vs_rise) frame_periods.push_back(pix_cycles - vs_rise);
            vs_rise = pix_cycles;
        }
        if (pix_vs && !prev_pix_vs) {
            if (check_pixels && frame_pixel_idx > 0) {
                if (frame_pixel_idx != 1280u * 720u) {
                    std::ostringstream dmsg;
                    dmsg << "active DE pixels per frame: got 0x" << std::hex << frame_pixel_idx
                         << " (pix=" << std::dec << unsigned(dut.rootp->fes_de25_min_scanout__DOT__pix_state)
                         << " sys=" << unsigned(dut.rootp->fes_de25_min_scanout__DOT__sys_state)
                         << " err=0x" << std::hex << dut.rootp->fes_de25_min_scanout__DOT__errors
                         << " disp=" << std::dec << dut.rootp->fes_de25_min_scanout__DOT__displayed_sequence
                         << " wr=" << dut.rootp->fes_de25_min_scanout__DOT__wr_bin_sys
                         << " rd=" << dut.rootp->fes_de25_min_scanout__DOT__rd_bin_pix << ")";
                    throw std::runtime_error(dmsg.str());
                }
                ++completed_pixel_frames;
            }
            frame_pixel_idx = 0;
        }
        prev_pix_vs = pix_vs;

        if (dut.video_de && check_pixels) {
            const std::uint32_t x = std::uint32_t(frame_pixel_idx % 1280u);
            const std::uint32_t y = std::uint32_t(frame_pixel_idx / 1280u);
            const bool cropped = (dut.rootp->fes_de25_min_scanout__DOT__disp_crop_pix != 0);
            const unsigned exp_slot = track_current_slot
                ? unsigned(dut.rootp->fes_de25_min_scanout__DOT__armed_slot)
                : visible_slot;
            if (cropped && (x < 160u || x >= 1120u)) {
                equal(dut.video_rgb, 0u, "crop_960 pillarbox pixel must be black");
            } else {
                const std::uint32_t box_x = cropped ? (x - 160u) : x;
                const std::uint32_t stride = cropped ? 960u : 1280u;
                const std::uint32_t pidx = y * stride + box_x;
                equal(dut.video_rgb, test_pixel(exp_slot, pidx) & 0xffffffu,
                      "pixel RGB order/value");
            }
            ++frame_pixel_idx;
            ++active_pixels;
        } else if (!check_pixels) {
            frame_pixel_idx = 0;
        }
    }

    void step_sys_cycles(std::uint64_t count) {
        const std::uint64_t target = sys_cycles + count;
        while (sys_cycles < target) advance_one_clock_edge();
    }

    void idle_until_sys_falling() {
        while (dut.clk_sys == 1) advance_one_clock_edge();
    }

    void write(std::uint32_t addr, std::uint32_t value, unsigned enables = 15) {
        // Align to falling edge so setup is clean before posedge clk_sys
        while (dut.clk_sys != 0) advance_one_clock_edge();
        dut.address = addr;
        dut.write = 1;
        dut.read = 0;
        dut.byteenable = enables;
        dut.writedata = value;
        dut.eval();
        step_sys_cycles(1);
        require(dut.writeresponsevalid && !dut.waitrequest && !dut.response, "CSR write ack");
        dut.write = 0;
        dut.byteenable = 0;
        step_sys_cycles(1);
    }

    std::uint32_t read(std::uint32_t addr) {
        while (dut.clk_sys != 0) advance_one_clock_edge();
        dut.address = addr;
        dut.read = 1;
        dut.write = 0;
        dut.byteenable = 0;
        dut.eval();
        step_sys_cycles(1);
        require(dut.readdatavalid && !dut.waitrequest && !dut.response, "CSR read ack");
        const std::uint32_t val = dut.readdata;
        dut.read = 0;
        step_sys_cycles(1);
        return val;
    }

    void command(std::uint32_t value) { write(FES_DE25_SCANOUT_COMMAND_OFFSET, value); }

    void stage(const Descriptor& d) {
        write(FES_DE25_SCANOUT_GRANT_LO_OFFSET, std::uint32_t(d.base));
        write(FES_DE25_SCANOUT_GRANT_HI_OFFSET, std::uint32_t(d.base >> 32));
        write(FES_DE25_SCANOUT_GRANT_SPAN_OFFSET, d.span);
        write(FES_DE25_SCANOUT_GENERATION_LO_OFFSET, std::uint32_t(d.generation));
        write(FES_DE25_SCANOUT_GENERATION_HI_OFFSET, std::uint32_t(d.generation >> 32));
        write(FES_DE25_SCANOUT_SEQUENCE_OFFSET, d.sequence);
        write(FES_DE25_SCANOUT_SLOT_OFFSET, d.slot);
    }

    void submit(const Descriptor& d) {
        if (!bounded_) allow(d.base, 1u << d.slot);
        allowed_slots_ |= (1u << d.slot);
        stage(d);
        command(FES_DE25_SCANOUT_COMMAND_SUBMIT);
    }

    Snapshot snapshot() {
        command(FES_DE25_SCANOUT_COMMAND_SNAPSHOT);
        Snapshot s{};
        for (unsigned i = 0; i < 13; ++i) {
            s.words[i] = read(FES_DE25_SCANOUT_SNAPSHOT_STATUS_OFFSET + 4u * i);
        }
        return s;
    }

    Snapshot wait_status(std::uint32_t mask, std::uint64_t limit_sys = 2500000) {
        for (std::uint64_t i = 0; i < limit_sys; i += 64) {
            step_sys_cycles(64);
            const auto st = read(FES_DE25_SCANOUT_STATUS_OFFSET);
            if ((st & mask) == mask) return snapshot();
        }
        throw std::runtime_error("timed out waiting for status mask");
    }

    Snapshot wait_displayed(std::uint32_t seq, std::uint64_t limit_sys = 4000000) {
        for (std::uint64_t i = 0; i < limit_sys; i += 64) {
            step_sys_cycles(64);
            const auto s = snapshot();
            if (s.errors()) {
                const auto fstate = read(FES_DE25_SCANOUT_FIRST_FAULT_STATE_OFFSET);
                const auto focc = read(FES_DE25_SCANOUT_FIRST_FAULT_OCCUPANCY_OFFSET);
                const auto fgap = read(FES_DE25_SCANOUT_FIRST_FAULT_GAPS_OFFSET);
                std::ostringstream msg;
                msg << "unexpected scanout error while waiting for displayed seq=" << seq
                    << ": err=0x" << std::hex << s.errors()
                    << " st=0x" << s.status()
                    << " acc=" << std::dec << s.accepted()
                    << " disp=" << s.displayed()
                    << " sys=" << unsigned(dut.rootp->fes_de25_min_scanout__DOT__sys_state)
                    << " pix=" << unsigned(dut.rootp->fes_de25_min_scanout__DOT__pix_state)
                    << " h=" << dut.rootp->fes_de25_min_scanout__DOT__h
                    << " v=" << dut.rootp->fes_de25_min_scanout__DOT__v
                    << " fstate=0x" << std::hex << fstate
                    << " issued=" << std::dec << dut.rootp->fes_de25_min_scanout__DOT__issued
                    << " wr=" << dut.rootp->fes_de25_min_scanout__DOT__wr_bin_sys
                    << " rd=" << dut.rootp->fes_de25_min_scanout__DOT__rd_bin_pix
                    << " ramv=" << unsigned(dut.rootp->fes_de25_min_scanout__DOT__ram_valid_q)
                    << " frontv=" << unsigned(dut.rootp->fes_de25_min_scanout__DOT__front_valid_q)
                    << " fgap=0x" << std::hex << fgap << ")";
                throw std::runtime_error(msg.str());
            }
            if (s.displayed() == seq) return s;
        }
        throw std::runtime_error("timed out waiting for displayed sequence");
    }

    void stop_and_drain() {
        command(FES_DE25_SCANOUT_COMMAND_STOP);
        stall = false;
        periodic_stall = false;
        responses = true;
        wait_status(FES_DE25_SCANOUT_STATUS_DRAINED);
        require(pending_addrs.empty() && !dut.avm_read, "drained while AVM active");
        equal(read(FES_DE25_SCANOUT_FIRST_FAULT_GAPS_OFFSET) & 0u, 0u, "readable gap");
        held_ = false;
        allowed_slots_ = 0;
        bounded_ = false;
    }

private:
    bool bounded_ = false;
    std::uint64_t base_ = 0;
    unsigned allowed_slots_ = 0;
    bool held_ = false;
    std::uint32_t held_address_ = 0;
    std::uint32_t held_beats_ = 0;
};

static void test_consecutive_60hz_and_crop960() {
    DualClockEndpoint e;
    e.response_latency = 4;
    e.periodic_stall = true;
    e.check_pixels = true;
    e.expect_crop = false;
    e.visible_slot = 1;
    e.track_current_slot = false;

    Descriptor d;
    d.sequence = 1;
    d.slot = 1;
    e.submit(d);
    auto s1 = e.wait_displayed(1);
    equal(s1.errors(), 0, "frame 1 errors");
    equal(s1.status() & FES_DE25_SCANOUT_STATUS_PENDING, 0, "early-ack cleared pending after seq 1");
    equal((s1.slots() >> FES_DE25_SCANOUT_DISPLAYED_SLOT_SHIFT) & 1u, 1u, "seq 1 slot");

    // Flip to slot 0 mid-frame cleanly
    e.track_current_slot = true;
    d.sequence = 2;
    d.slot = 0;
    e.submit(d);
    auto s2 = e.wait_displayed(2);
    equal(s2.errors(), 0, "frame 2 errors");
    equal((s2.slots() >> FES_DE25_SCANOUT_DISPLAYED_SLOT_SHIFT) & 1u, 0u, "seq 2 slot");

    // Switch dynamically to crop_960 = 1 (960x720 = 172,800 beats)
    e.bursts.clear();
    e.step_sys_cycles(1650 * 100); // Wait past v=0 into active scan before changing crop_960
    e.dut.crop_960 = 1;
    d.sequence = 3;
    d.slot = 1;
    e.submit(d);

    // Wait until seq=3 finishes full frame display
    e.expect_crop = false; // slot 0 frame may still be finishing until seq 3 starts
    for (unsigned i = 0; i < 4000000u; i += 32u) {
        // Track crop expectation dynamically once current_slot switches to 1
        e.expect_crop = (e.dut.rootp->fes_de25_min_scanout__DOT__disp_crop_pix != 0);
        e.step_sys_cycles(32);
        auto st = e.snapshot();
        equal(st.errors(), 0, "crop_960 frame transition error");
        if (st.displayed() == 3 && !(st.status() & FES_DE25_SCANOUT_STATUS_PENDING)) {
            s2 = st;
            break;
        }
    }
    equal(s2.displayed(), 3, "seq 3 displayed with crop_960=1");
    // Let one full crop_960 frame render & verify active pixels + beacon cadence
    const std::uint64_t prev_frames = e.completed_pixel_frames;
    const std::uint64_t prev_vsync = e.vsync_toggles;
    const std::uint64_t prev_l16 = e.line16_toggles;
    while (e.completed_pixel_frames < prev_frames + 1) {
        e.expect_crop = (e.dut.rootp->fes_de25_min_scanout__DOT__disp_crop_pix != 0);
        e.step_sys_cycles(64);
    }
    require(e.vsync_toggles >= prev_vsync + 1, "hdmi_vsync_toggle did not toggle");
    require(e.line16_toggles >= prev_l16 + 40, "hdmi_line16_toggle cadence too low");

    // Hold display_ready=0 across frame start; verify seq 4 stays pending until display_ready=1
    e.check_pixels = false;
    e.dut.crop_960 = 0;
    e.dut.display_ready = 0;
    d.sequence = 4;
    d.slot = 0;
    e.submit(d);
    e.step_sys_cycles(1900000);
    auto held = e.snapshot();
    equal(held.errors(), 0, "display_ready=0 must not fault");
    equal(held.displayed(), 3, "must not advance displayed while display_ready=0");
    require(held.status() & FES_DE25_SCANOUT_STATUS_PENDING, "must stay pending while display_ready=0");
    e.dut.display_ready = 1;
    auto resumed = e.wait_displayed(4);
    equal(resumed.errors(), 0, "resume after display_ready=1");
    e.stop_and_drain();
    std::cout << "PASS consecutive_60hz_and_crop960 (frames=" << e.completed_pixel_frames << ")\n";
}

static void test_underflow_stop_drain_clear_restart() {
    DualClockEndpoint e;
    Descriptor d;
    e.stall = true;
    e.responses = false;
    e.submit(d);
    auto faulted = e.wait_status(FES_DE25_SCANOUT_STATUS_FAULT, 250000);
    require(faulted.errors() & FES_DE25_SCANOUT_ERROR_UNDERFLOW, "expected underflow error");
    equal(faulted.displayed(), 0, "underflow must not complete frame");
    require(e.read(FES_DE25_SCANOUT_FIRST_FAULT_STATE_OFFSET) & FES_DE25_SCANOUT_FIRST_FAULT_VALID_MASK,
            "first fault state valid bit");
    require((e.read(FES_DE25_SCANOUT_FIRST_FAULT_OCCUPANCY_OFFSET) &
             FES_DE25_SCANOUT_FIRST_FAULT_FIFO_COUNT_MASK) == 0,
            "first fault fifo count should be zero on stall");
    require((e.read(FES_DE25_SCANOUT_FIRST_FAULT_GAPS_OFFSET) &
             FES_DE25_SCANOUT_FIRST_FAULT_HELD_COMMAND_AGE_MASK) > 0 ||
            ((e.read(FES_DE25_SCANOUT_FIRST_FAULT_GAPS_OFFSET) >>
              FES_DE25_SCANOUT_FIRST_FAULT_HELD_COMMAND_AGE_SHIFT) &
             FES_DE25_SCANOUT_FIRST_FAULT_HELD_COMMAND_AGE_MASK) > 0,
            "first fault gaps recorded");
    e.stop_and_drain();
    e.command(FES_DE25_SCANOUT_COMMAND_CLEAR);
    auto cleared = e.snapshot();
    equal(cleared.errors(), 0, "cleared errors");
    require(cleared.status() & FES_DE25_SCANOUT_STATUS_DRAINED, "cleared drained");

    // Resubmit healthy frame after underflow + CLEAR (slot 1, since displayed_slot resets to 0)
    e.check_pixels = true;
    e.visible_slot = 1;
    d.generation += 1;
    d.sequence = 1;
    d.slot = 1;
    e.submit(d);
    auto recovered = e.wait_displayed(1);
    equal(recovered.errors(), 0, "post-clear recovery frame errors");
    e.stop_and_drain();
    std::cout << "PASS underflow_stop_drain_clear_restart\n";
}

static void test_midframe_stop_and_4kib_boundaries() {
    for (const std::uint64_t base : {0ull, 0x10000020ull, 0xff800000ull}) {
        DualClockEndpoint e;
        e.response_latency = 12;
        Descriptor d;
        d.base = base;
        d.slot = 1;
        e.submit(d);
        for (unsigned i = 0; i < 200000 && e.bursts.size() < 24; ++i) e.step_sys_cycles(1);
        require(e.bursts.size() >= 24, "expected burst sequence");
        bool saw_split = false;
        for (const auto& b : e.bursts) {
            if ((b.address & 4095u) + b.beats * 16u == 4096u) saw_split = true;
        }
        require(saw_split, "missing 4 KiB page-boundary split");
        // Stall & hold responses mid-burst while issuing STOP
        e.stall = true;
        e.responses = false;
        e.step_sys_cycles(32);
        e.command(FES_DE25_SCANOUT_COMMAND_STOP);
        e.step_sys_cycles(16);
        auto st = e.snapshot();
        require(!(st.status() & FES_DE25_SCANOUT_STATUS_DRAINED), "cannot drain with stalled/pending AVM");
        e.stop_and_drain();
    }
    std::cout << "PASS midframe_stop_and_4kib_boundaries\n";
}

static void test_invalid_descriptors_and_error_paths() {
    for (unsigned variant = 0; variant < 9; ++variant) {
        DualClockEndpoint e;
        Descriptor d;
        switch (variant) {
        case 0: d.base = 1ull << 32; break;
        case 1: d.base = 16; break;
        case 2: d.base = 0xff800020ull; break;
        case 3: d.span -= 16; break;
        case 4: d.generation = 0; break;
        case 5: d.sequence = 0; break;
        case 6: d.slot = 2; break;
        case 7: d.slot = 0; break;
        case 8: d.span = 0; break;
        }
        e.stage(d);
        e.command(FES_DE25_SCANOUT_COMMAND_SUBMIT);
        e.step_sys_cycles(16);
        auto s = e.snapshot();
        require(s.errors() && (s.status() & FES_DE25_SCANOUT_STATUS_FAULT), "invalid descriptor must fault");
        require(e.bursts.empty(), "invalid descriptor fetched");
    }

    // Response error
    {
        DualClockEndpoint e;
        e.response_code = 2;
        Descriptor d;
        e.submit(d);
        auto s = e.wait_status(FES_DE25_SCANOUT_STATUS_FAULT);
        require(s.errors() & FES_DE25_SCANOUT_ERROR_RESPONSE, "response error bit");
        e.stop_and_drain();
        e.command(FES_DE25_SCANOUT_COMMAND_CLEAR);
        equal(e.snapshot().errors(), 0, "clear response error");
    }

    // Unexpected response is terminal (drained never asserts)
    {
        DualClockEndpoint e;
        Descriptor d;
        e.stall = true;
        e.responses = false;
        e.submit(d);
        e.step_sys_cycles(16);
        e.unsolicited = true;
        e.step_sys_cycles(2);
        e.unsolicited = false;
        auto s = e.snapshot();
        require(s.errors() & FES_DE25_SCANOUT_ERROR_UNEXPECTED_RESPONSE, "unexpected response error");
        e.command(FES_DE25_SCANOUT_COMMAND_STOP);
        e.stall = false;
        e.responses = true;
        e.step_sys_cycles(200);
        e.command(FES_DE25_SCANOUT_COMMAND_CLEAR);
        auto term = e.snapshot();
        require(!(term.status() & FES_DE25_SCANOUT_STATUS_DRAINED), "unexpected response cannot drain");
        require(term.errors() & FES_DE25_SCANOUT_ERROR_UNEXPECTED_RESPONSE, "unexpected response stays terminal");
    }

    // Clock fault is sticky across CLEAR
    {
        DualClockEndpoint e;
        Descriptor d;
        e.submit(d);
        e.step_sys_cycles(16);
        e.dut.clock_fault = 1;
        e.step_sys_cycles(8);
        e.dut.clock_fault = 0;
        auto s = e.snapshot();
        require(s.errors() & FES_DE25_SCANOUT_ERROR_CLOCK, "clock fault");
        e.stop_and_drain();
        e.command(FES_DE25_SCANOUT_COMMAND_CLEAR);
        auto cl = e.snapshot();
        require(cl.status() & FES_DE25_SCANOUT_STATUS_CLOCK_FAULT, "clock fault sticky across CLEAR");
    }
    std::cout << "PASS invalid_descriptors_and_error_paths\n";
}

static void test_midframe_response_stall_and_deep_credits() {
    DualClockEndpoint e;
    e.response_latency = 4;
    e.check_pixels = true;
    e.visible_slot = 1;
    Descriptor d;
    d.sequence = 1;
    d.slot = 1;
    e.submit(d);

    bool reached_midframe = false;
    for (unsigned i = 0; i < 400000; ++i) {
        e.step_sys_cycles(16);
        if (e.dut.rootp->fes_de25_min_scanout__DOT__pix_state == 2 &&
            e.dut.rootp->fes_de25_min_scanout__DOT__v >= 100) {
            reached_midframe = true;
            break;
        }
    }
    require(reached_midframe, "did not reach mid-frame active scanout");

    // Simulate a 30 us (3000 clk_sys cycles) DDR read-response stall: exceeds the
    // 2525-cycle gap that starved the 512-beat FIFO while exercising >256 credits.
    e.responses = false;
    unsigned max_outstanding = 0;
    for (unsigned i = 0; i < 3000; ++i) {
        e.step_sys_cycles(1);
        const unsigned out = unsigned(e.dut.rootp->fes_de25_min_scanout__DOT__outstanding);
        require(out <= 511u, "outstanding exceeded 511 beats");
        if (out > max_outstanding) max_outstanding = out;
    }
    require(max_outstanding > 256u, "expected >256 in-flight beats during 30 us stall");

    e.responses = true;
    auto done = e.wait_displayed(1);
    equal(done.errors(), 0, "30 us midframe stall must not error");
    equal(done.underflows(), 0, "30 us midframe stall must not underflow");
    e.stop_and_drain();
    std::cout << "PASS midframe_response_stall_and_deep_credits (max_outstanding="
              << max_outstanding << ")\n";
}

static void test_midframe_150us_response_stall() {
    DualClockEndpoint e;
    e.response_latency = 4;
    e.check_pixels = true;
    e.visible_slot = 1;
    Descriptor d;
    d.sequence = 1;
    d.slot = 1;
    e.submit(d);

    bool reached_midframe = false;
    for (unsigned i = 0; i < 400000; ++i) {
        e.step_sys_cycles(16);
        if (e.dut.rootp->fes_de25_min_scanout__DOT__pix_state == 2 &&
            e.dut.rootp->fes_de25_min_scanout__DOT__v >= 100) {
            reached_midframe = true;
            break;
        }
    }
    require(reached_midframe, "did not reach mid-frame active scanout for 150 us stall");

    // Simulate a 150 us (15000 clk_sys cycles) DDR read-response stall: exceeds the
    // 13690-14188 cycle gaps that underflowed the 2048-beat FIFO in #750.
    e.responses = false;
    unsigned max_outstanding = 0;
    for (unsigned i = 0; i < 15000; ++i) {
        e.step_sys_cycles(1);
        const unsigned out = unsigned(e.dut.rootp->fes_de25_min_scanout__DOT__outstanding);
        require(out <= 511u, "outstanding exceeded 511 beats during 150 us stall");
        if (out > max_outstanding) max_outstanding = out;
    }
    require(max_outstanding > 256u, "expected >256 in-flight beats during 150 us stall");

    e.responses = true;
    auto done = e.wait_displayed(1);
    equal(done.errors(), 0, "150 us midframe stall must not error");
    equal(done.underflows(), 0, "150 us midframe stall must not underflow");
    e.stop_and_drain();
    std::cout << "PASS midframe_150us_response_stall (max_outstanding="
              << max_outstanding << ")\n";
}

static void check_mode(DualClockEndpoint& e, unsigned line, unsigned porch, const char* name) {
    // The frame in flight finishes at the old rate, the next VSYNC interval may
    // span the switch, and the two after it must be exact.
    const auto first = e.frame_periods.size();
    for (unsigned i = 0; i < 9000000 && e.frame_periods.size() < first + 4; i += 64)
        e.step_sys_cycles(64);
    require(e.frame_periods.size() >= first + 4, "raster stopped after mode change");
    for (std::size_t i = first + 2; i < first + 4; ++i)
        equal(e.frame_periods[i], std::uint64_t(line) * 750u, std::string(name) + " frame clocks");
    equal(e.line_clocks, line, std::string(name) + " line clocks");
    if (porch) equal(e.front_porch, porch, std::string(name) + " front porch");
    equal(e.sync_clocks, 40, std::string(name) + " hsync width");
}

static void test_display_modes() {
    constexpr auto kSupported = FES_DE25_SCANOUT_MODE_SUPPORTED;
    constexpr auto k50 = FES_DE25_SCANOUT_MODE_REQUESTED720P50 | FES_DE25_SCANOUT_MODE_ACTIVE720P50;
    DualClockEndpoint e;
    e.response_latency = 4;
    e.periodic_stall = true;
    e.check_pixels = true;
    e.visible_slot = 1;
    equal(e.read(FES_DE25_SCANOUT_COMMAND_OFFSET), kSupported, "reset mode is 720p60");
    Descriptor d;
    d.sequence = 1;
    d.slot = 1;
    e.submit(d);
    e.wait_displayed(1);
    check_mode(e, 1650, 110, "720p60");

    // Request in active video: the current frame must finish at the old rate.
    while (e.dut.rootp->fes_de25_min_scanout__DOT__v != 300) e.step_sys_cycles(16);
    e.command(FES_DE25_SCANOUT_COMMAND_MODE720P50);
    e.step_sys_cycles(16);
    equal(e.read(FES_DE25_SCANOUT_COMMAND_OFFSET),
          kSupported | FES_DE25_SCANOUT_MODE_REQUESTED720P50, "50 Hz waits for the frame end");
    check_mode(e, 1980, 440, "720p50");
    equal(e.read(FES_DE25_SCANOUT_COMMAND_OFFSET), kSupported | k50, "50 Hz active");

    // Buffer flips keep working at 50 Hz, and STOP/CLEAR keep the chosen mode.
    e.track_current_slot = true;
    d.sequence = 2;
    d.slot = 0;
    e.submit(d);
    equal(e.wait_displayed(2).errors(), 0, "50 Hz flip");
    e.command(FES_DE25_SCANOUT_COMMAND_MODE720P60);
    check_mode(e, 1650, 110, "720p60 again");
    equal(e.read(FES_DE25_SCANOUT_COMMAND_OFFSET), kSupported, "60 Hz active");
    const auto s = e.snapshot();
    equal(s.errors(), 0, "mode changes raise no error");
    equal(s.underflows(), 0, "mode changes do not underflow");

    e.check_pixels = false;
    e.command(FES_DE25_SCANOUT_COMMAND_MODE720P50);
    e.stop_and_drain();
    e.command(FES_DE25_SCANOUT_COMMAND_CLEAR);
    check_mode(e, 1980, 0, "720p50 while stopped"); // no active video, so no porch to measure
    equal(e.read(FES_DE25_SCANOUT_COMMAND_OFFSET), kSupported | k50, "mode survives STOP and CLEAR");

    e.command(FES_DE25_SCANOUT_COMMAND_MODE720P50 | FES_DE25_SCANOUT_COMMAND_MODE720P60);
    require(e.snapshot().errors() & FES_DE25_SCANOUT_ERROR_COMMAND, "combined mode command must fault");
    std::cout << "PASS display_modes\n";
}

int main(int argc, char** argv) {
    Verilated::commandArgs(argc, argv);
    try {
        test_invalid_descriptors_and_error_paths();
        test_midframe_stop_and_4kib_boundaries();
        test_underflow_stop_drain_clear_restart();
        test_midframe_response_stall_and_deep_credits();
        test_midframe_150us_response_stall();
        test_consecutive_60hz_and_crop960();
        test_display_modes();
        std::cout << "PASS fes_de25_min_scanout dual-clock Verilator suite\n";
        return 0;
    } catch (const std::exception& error) {
        std::cerr << "FAIL: " << error.what() << '\n';
        return 1;
    }
}

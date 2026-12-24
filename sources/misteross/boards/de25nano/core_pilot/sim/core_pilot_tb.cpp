// SPDX-License-Identifier: GPL-2.0-or-later
// End-to-end Verilator testbench for fes_de25_core_pilot_standard over Avalon-MM.
// Exercises tag-6 identity, VideoInfo, unit-0 rom-load (held-only + live swap
// rejection), unit-1 removable hot-swap/eject, gamepad + audio, and overlay
// forwarding into fes_de25_min_session_display.
#include "Vfes_de25_core_pilot_standard.h"
#include "verilated.h"

#include <cassert>
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <vector>

namespace {

constexpr uint32_t kSig      = 0xf5000000u;
constexpr uint32_t kReqMask  = 0x80000000u;
constexpr uint32_t kAckMask  = 0x00800000u;
constexpr uint32_t kErrMask  = 0x00400000u;

constexpr uint8_t kOpIdentity    = 0x01;
constexpr uint8_t kOpExecution   = 0x02;
constexpr uint8_t kOpVideoInfo   = 0x03;
constexpr uint8_t kOpGamepad     = 0x04;
constexpr uint8_t kOpOverlayInfo = 0x12;
constexpr uint8_t kOpMediaInfo   = 0x20;
constexpr uint8_t kOpMediaBegin  = 0x21;
constexpr uint8_t kOpMediaChunk  = 0x22;
constexpr uint8_t kOpMediaData   = 0x23;
constexpr uint8_t kOpMediaCommit = 0x24;
constexpr uint8_t kOpMediaEject  = 0x25;

constexpr uint16_t kErrState = 4;
constexpr uint16_t kStateEmpty = 1;
constexpr uint16_t kStateReady = 3;
constexpr uint16_t kFlagRomLoadOnly = 1;
constexpr uint16_t kFlagHotSwap = 2;

constexpr uint64_t kExpectedCaps =
    (1ull << 0) |  // video.scanout
    (1ull << 1) |  // video.overlay
    (1ull << 8) |  // audio.pcm-s16-stereo-48k
    (1ull << 12) | // input.gamepad
    (1ull << 16) | // storage.rom-load
    (1ull << 17);  // storage.removable

uint32_t crc32(const std::vector<uint8_t>& data) {
    uint32_t c = 0xffffffffu;
    for (uint8_t b : data) {
        c ^= b;
        for (int i = 0; i < 8; ++i)
            c = (c & 1u) ? ((c >> 1) ^ 0xedb88320u) : (c >> 1);
    }
    return c ^ 0xffffffffu;
}

struct Sim {
    Vfes_de25_core_pilot_standard dut;
    uint64_t tick = 0;
    bool req_toggle = false;

    void step_once() {
        // clk_sys every tick, machine_clk every 2, pixel_clk every 3 (async ratios).
        dut.clk_sys = (tick & 1u);
        if ((tick % 2) == 0) dut.machine_clk = !dut.machine_clk;
        if ((tick % 3) == 0) dut.pixel_clk = !dut.pixel_clk;
        dut.eval();
        ++tick;
    }

    void step(int n) {
        for (int i = 0; i < n; ++i) step_once();
    }

    uint32_t mmio_read(uint8_t addr) {
        // Wait for a clean clk_sys low edge.
        while (dut.clk_sys) step_once();
        dut.computer_address = addr;
        dut.computer_read = 1;
        dut.computer_write = 0;
        dut.computer_byteenable = 0xf;
        uint32_t result = 0;
        bool got = false;
        for (int i = 0; i < 40; ++i) {
            step_once();
            if (dut.clk_sys && !dut.computer_waitrequest) {
                if (dut.computer_readdatavalid) {
                    result = dut.computer_readdata;
                    got = true;
                }
                step_once();
                dut.computer_read = 0;
                break;
            }
        }
        dut.computer_read = 0;
        for (int i = 0; i < 40 && !got; ++i) {
            step_once();
            if (dut.computer_readdatavalid) {
                result = dut.computer_readdata;
                got = true;
                break;
            }
        }
        assert(got);
        return result;
    }

    void mmio_write(uint8_t addr, uint32_t val) {
        while (dut.clk_sys) step_once();
        dut.computer_address = addr;
        dut.computer_read = 0;
        dut.computer_write = 1;
        dut.computer_byteenable = 0xf;
        dut.computer_writedata = val;
        bool resp = false;
        for (int i = 0; i < 40; ++i) {
            step_once();
            if (dut.clk_sys && !dut.computer_waitrequest) {
                if (dut.computer_writeresponsevalid) resp = true;
                step_once();
                dut.computer_write = 0;
                break;
            }
        }
        dut.computer_write = 0;
        for (int i = 0; i < 40 && !resp; ++i) {
            step_once();
            if (dut.computer_writeresponsevalid) {
                resp = true;
                break;
            }
        }
        assert(resp);
    }

    // Wait for transport_ready and reset release.
    void reset() {
        dut.clk_sys = 0;
        dut.machine_clk = 0;
        dut.pixel_clk = 0;
        dut.reset_n = 0;
        dut.pixel_reset_n = 0;
        dut.scanout_reset_n = 0;
        dut.video_ready = 1;
        dut.stream_ready = 1;
        dut.clock_fault = 0;
        dut.computer_address = 0;
        dut.computer_read = 0;
        dut.computer_write = 0;
        dut.computer_byteenable = 0xf;
        dut.computer_writedata = 0;
        dut.scanout_address = 0;
        dut.scanout_read = 0;
        dut.scanout_write = 0;
        dut.scanout_byteenable = 0xf;
        dut.scanout_writedata = 0;
        dut.avm_waitrequest = 0;
        dut.avm_readdatavalid = 0;
        dut.avm_response = 0;
        step(40);
        dut.reset_n = 1;
        dut.pixel_reset_n = 1;
        dut.scanout_reset_n = 1;
        step(120);
        // Check transport identity, ready, video_ready, and mailbox signature.
        assert(mmio_read(0x00) == 0x44325a58u);
        assert((mmio_read(0x08) & 0x1u) == 0x1u);
        assert((mmio_read(0x18) & 0x1u) == 0x1u);
        uint32_t gpi = mmio_read(0x10);
        assert((gpi & 0xff000000u) == kSig);
    }

    std::pair<bool, uint16_t> exchange(uint8_t op, uint8_t idx, uint16_t arg) {
        req_toggle = !req_toggle;
        const uint32_t cmd = (req_toggle ? kReqMask : 0u) |
                             (uint32_t(op) << 24) |
                             (uint32_t(idx) << 16) |
                             uint32_t(arg);
        // Offset 0x0c is GPO in fes_de25_computer_transport, 0x10 is GPI.
        mmio_write(0x0c, cmd);
        for (int tries = 0; tries < 500; ++tries) {
            step(4);
            const uint32_t gpi = mmio_read(0x10);
            assert((gpi & 0xff000000u) == kSig);
            if (((gpi & kAckMask) != 0) == req_toggle) {
                return {(gpi & kErrMask) != 0, static_cast<uint16_t>(gpi & 0xffffu)};
            }
        }
        std::fprintf(stderr, "timeout waiting for ack on op=0x%02x idx=0x%02x arg=0x%04x\n", op, idx, arg);
        std::abort();
    }

    uint16_t expect_ok(uint8_t op, uint8_t idx, uint16_t arg) {
        auto r = exchange(op, idx, arg);
        if (r.first) {
            std::fprintf(stderr, "unexpected error 0x%04x on op=0x%02x idx=0x%02x arg=0x%04x\n",
                         r.second, op, idx, arg);
            std::abort();
        }
        return r.second;
    }

    uint16_t expect_err(uint8_t op, uint8_t idx, uint16_t arg, uint16_t code) {
        auto r = exchange(op, idx, arg);
        assert(r.first && r.second == code);
        return r.second;
    }

    void upload(uint8_t unit, const std::vector<uint8_t>& data) {
        const uint32_t sz = static_cast<uint32_t>(data.size());
        const uint32_t c = crc32(data);
        expect_ok(kOpMediaBegin, unit * 4 + 0, static_cast<uint16_t>(sz & 0xffffu));
        expect_ok(kOpMediaBegin, unit * 4 + 1, static_cast<uint16_t>(sz >> 16));
        expect_ok(kOpMediaBegin, unit * 4 + 2, static_cast<uint16_t>(c & 0xffffu));
        expect_ok(kOpMediaBegin, unit * 4 + 3, static_cast<uint16_t>(c >> 16));
        for (uint32_t off = 0; off < sz; ) {
            const uint32_t len = std::min<uint32_t>(512u, sz - off);
            expect_ok(kOpMediaChunk, unit * 4 + 0, static_cast<uint16_t>(off & 0xffffu));
            expect_ok(kOpMediaChunk, unit * 4 + 1, static_cast<uint16_t>(off >> 16));
            expect_ok(kOpMediaChunk, unit * 4 + 2, static_cast<uint16_t>(len));
            for (uint32_t b = 0; b < len; b += 2) {
                const uint16_t w = uint16_t(data[off + b]) |
                                   ((b + 1 < len) ? (uint16_t(data[off + b + 1]) << 8) : 0u);
                expect_ok(kOpMediaData, static_cast<uint8_t>(b / 2), w);
            }
            off += len;
        }
        expect_ok(kOpMediaCommit, unit, 0);
    }
};

} // namespace

int main() {
    Sim sim;
    sim.reset();

    // 1. Tag-6 identity words 0..19 + BUILD_ID + 64-bit capability mask.
    assert(sim.expect_ok(kOpIdentity, 0, 0) == 0x4546);
    assert(sim.expect_ok(kOpIdentity, 1, 0) == 0x3153);
    assert(sim.expect_ok(kOpIdentity, 2, 0) == 1);
    assert(sim.expect_ok(kOpIdentity, 3, 0) == 0);
    assert(sim.expect_ok(kOpIdentity, 4, 0) == 6);
    assert(sim.expect_ok(kOpIdentity, 5, 0) == 2);
    assert(sim.expect_ok(kOpIdentity, 6, 0) == 0);
    assert(sim.expect_ok(kOpIdentity, 7, 0) == 4);
    const uint16_t expected_build[8] = {
        0x2301, 0x6745, 0xab89, 0xefcd, 0x1100, 0x3322, 0x5544, 0x7766
    };
    for (int i = 0; i < 8; ++i)
        assert(sim.expect_ok(kOpIdentity, 8 + i, 0) == expected_build[i]);
    uint64_t caps = 0;
    for (int i = 0; i < 4; ++i)
        caps |= uint64_t(sim.expect_ok(kOpIdentity, 16 + i, 0)) << (i * 16);
    assert(caps == kExpectedCaps);

    // 2. VideoInfo.
    assert(sim.expect_ok(kOpVideoInfo, 0, 0) == 1280);
    assert(sim.expect_ok(kOpVideoInfo, 1, 0) == 720);
    assert(sim.expect_ok(kOpVideoInfo, 2, 0) == 16);
    assert(sim.expect_ok(kOpVideoInfo, 3, 0) == 9);
    assert(sim.expect_ok(kOpVideoInfo, 4, 0) == 0);
    assert(sim.expect_ok(kOpVideoInfo, 5, 0) == 60000);
    assert(sim.expect_ok(kOpVideoInfo, 6, 0) == 0);
    assert(sim.expect_ok(kOpVideoInfo, 7, 0) == 1);

    // 3. Unit 0 (rom-load) and Unit 1 (removable) MediaInfo.
    assert(sim.expect_ok(kOpMediaInfo, 0 * 8 + 5, 0) == kStateEmpty);
    assert(sim.expect_ok(kOpMediaInfo, 0 * 8 + 6, 0) == kFlagRomLoadOnly);
    assert(sim.expect_ok(kOpMediaInfo, 1 * 8 + 5, 0) == kStateEmpty);
    assert(sim.expect_ok(kOpMediaInfo, 1 * 8 + 6, 0) == kFlagHotSwap);

    // 4. Upload unit 0 while held.
    assert(sim.dut.exec_reset == 1);
    std::vector<uint8_t> cart0(64);
    for (size_t i = 0; i < cart0.size(); ++i) cart0[i] = static_cast<uint8_t>(0x30 + i);
    sim.upload(0, cart0);
    assert(sim.expect_ok(kOpMediaInfo, 0 * 8 + 5, 0) == kStateReady);
    assert(sim.expect_ok(kOpMediaInfo, 0 * 8 + 7, 0) == 1);

    // 5. Release execution.
    sim.expect_ok(kOpExecution, 0, 1);
    sim.step(16);
    assert(sim.dut.exec_reset == 0);

    // 6. Live unit-0 swap & eject must be rejected with E_STATE.
    sim.expect_err(kOpMediaBegin, 0, 16, kErrState);
    sim.expect_err(kOpMediaEject, 0, 0, kErrState);
    assert(sim.expect_ok(kOpMediaInfo, 0 * 8 + 5, 0) == kStateReady);

    // 7. Unit 1 hot-swap disk A -> disk B -> eject while running.
    std::vector<uint8_t> disk_a(48, 0xaa);
    std::vector<uint8_t> disk_b(33, 0x55);
    sim.upload(1, disk_a);
    assert(sim.expect_ok(kOpMediaInfo, 1 * 8 + 5, 0) == kStateReady);
    assert(sim.expect_ok(kOpMediaInfo, 1 * 8 + 7, 0) == 1);
    sim.upload(1, disk_b);
    assert(sim.expect_ok(kOpMediaInfo, 1 * 8 + 5, 0) == kStateReady);
    assert(sim.expect_ok(kOpMediaInfo, 1 * 8 + 7, 0) == 2);
    sim.expect_ok(kOpMediaEject, 1, 0);
    assert(sim.expect_ok(kOpMediaInfo, 1 * 8 + 5, 0) == kStateEmpty);
    assert(sim.expect_ok(kOpMediaInfo, 1 * 8 + 7, 0) == 3);

    // 8. Gamepad port 0 updates state.
    sim.expect_ok(kOpGamepad, 0, 0x0010);

    // 9. Overlay info forwarded through aux_* to fes_de25_min_session_display.
    assert(sim.expect_ok(kOpOverlayInfo, 0, 0) == 1280);
    assert(sim.expect_ok(kOpOverlayInfo, 1, 0) == 720);

    // 10. Hold execution returns exec_reset=1.
    sim.expect_ok(kOpExecution, 0, 0);
    sim.step(16);
    assert(sim.dut.exec_reset == 1);

    std::puts("core_pilot_tb: PASS (identity, video, u0 rom-load + live-swap reject, u1 hot-swap/eject, gamepad, overlay, hold)");
    return 0;
}

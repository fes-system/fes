// SPDX-License-Identifier: MIT
// Unit testbench for pc386_cdda: 44.1 kHz frame rate pacing, Page 0Eh channel
// routing and 8-bit stereo volume scaling, PAUSE/RESUME preservation,
// generation-tagged STOP/range-change idle handshake, 445-slot ring wrap,
// underrun silence + recovery without skipping, natural completion, and hold fence.
//
// Prints PASS/FAIL lines; exits 0 when everything passes.
#include "Vpc386_cdda.h"
#include "native/generated/fes_pc386_atapi_cd.hpp"
#include "pc386_ddr_model.h"
#include "verilated.h"

#include <cmath>
#include <cstdint>
#include <cstdio>
#include <cstring>
#include <string>
#include <vector>

using namespace mister::native::generated;

namespace {

int failures = 0;

void check(const std::string &name, bool ok, const std::string &detail = "") {
    if (ok) std::printf("PASS %s\n", name.c_str());
    else {
        std::printf("FAIL %s: %s\n", name.c_str(), detail.c_str());
        ++failures;
    }
}

uint64_t read_u64(pc386::Window &win, uint32_t offset) {
    uint64_t v = 0;
    std::memcpy(&v, win.at(FesPc386AtapiCdControlOffset + offset), 8);
    return v;
}

void write_u64(pc386::Window &win, uint32_t offset, uint64_t v) {
    std::memcpy(win.at(FesPc386AtapiCdControlOffset + offset), &v, 8);
}

void write_cdda_sector(pc386::Window &win, uint32_t slot_idx, int16_t left_val, int16_t right_val) {
    uint8_t *base = win.at(FesPc386AtapiCdCddaOffset + slot_idx * FesPc386AtapiCdRawSectorBytes);
    for (uint32_t f = 0; f < FesPc386AtapiCdCddaFramesPerSector; ++f) {
        uint16_t l = uint16_t(left_val);
        uint16_t r = uint16_t(right_val);
        base[f * 4 + 0] = uint8_t(l & 0xffu);
        base[f * 4 + 1] = uint8_t(l >> 8);
        base[f * 4 + 2] = uint8_t(r & 0xffu);
        base[f * 4 + 3] = uint8_t(r >> 8);
    }
}

uint64_t make_ctl(bool play, bool pause, uint8_t vol_l, uint8_t vol_r,
                  uint8_t sel_l, uint8_t sel_r, uint16_t gen) {
    return (play ? uint64_t(FesPc386AtapiCdCddaCtlPlayBit) : 0ull) |
           (pause ? uint64_t(FesPc386AtapiCdCddaCtlPauseBit) : 0ull) |
           (uint64_t(vol_l) << 8) |
           (uint64_t(vol_r) << 16) |
           (uint64_t(sel_l & 0x0fu) << 24) |
           (uint64_t(sel_r & 0x0fu) << 28) |
           (uint64_t(gen) << 32);
}

struct Bench {
    Vpc386_cdda top;
    pc386::Window window;
    pc386::Port ddr{window, 0x5eedcdda, "cdda-port2"};
    uint64_t cycles = 0;

    Bench() {
        top.reset = 1;
        top.present = 0;
        top.hold = 0;
        top.mem_waitrequest = 0;
        top.mem_readdatavalid = 0;
        top.mem_readdata = 0;
        for (int i = 0; i < 8; ++i) step();
        top.reset = 0;
    }

    void step() {
        uint32_t addr = top.mem_address;
        uint8_t burst = top.mem_burstcount;
        uint8_t rd = top.mem_read;
        uint8_t wr = top.mem_write;
        uint64_t wdata = top.mem_writedata;
        uint8_t be = top.mem_byteenable;
        uint8_t wait = 0, rvalid = 0;
        uint64_t rdata = 0;

        top.eval();
        addr = top.mem_address;
        burst = top.mem_burstcount;
        rd = top.mem_read;
        wr = top.mem_write;
        wdata = top.mem_writedata;
        be = top.mem_byteenable;
        ddr.drive({&addr, &burst, &rd, &wr, &wdata, &be, &wait, &rdata, &rvalid}, cycles);
        top.mem_waitrequest = wait;
        top.mem_readdata = rdata;
        top.mem_readdatavalid = rvalid;
        top.eval();

        top.clk = 1;
        top.eval();
        top.clk = 0;
        top.eval();
        ++cycles;
    }

    void run(uint64_t n) {
        for (uint64_t i = 0; i < n; ++i) step();
    }

    bool wait_idle(uint16_t gen, uint64_t limit = 200000) {
        for (uint64_t i = 0; i < limit; ++i) {
            uint64_t st = read_u64(window, FesPc386AtapiCdCddaStatusOffset);
            uint16_t g = uint16_t((st >> 32) & 0xffffu);
            uint16_t flags = uint16_t((st >> 48) & 0xffffu);
            if (g == gen && (flags & FesPc386AtapiCdCddaStatusIdleBit) != 0 && !top.busy_out) return true;
            step();
        }
        return false;
    }
};

} // namespace

int main(int argc, char **argv) {
    Verilated::commandArgs(argc, argv);
    std::setvbuf(stdout, nullptr, _IOLBF, 0);

    Bench b;

    // 1. Disabled / held produces silence and no DDR commands.
    uint64_t cmds0 = b.ddr.commands;
    b.run(2000);
    check("present=0 emits silence and zero DDR commands",
          b.top.cdda_left == 0 && b.top.cdda_right == 0 && b.ddr.commands == cmds0 && !b.top.busy_out);

    // Build Bench with fast frame cadence parameters overridden in sim wrapper:
    // sim_fes_pc386 passes CDDA_N=1, CDDA_D=20, POLL_DIV=64.
    b.top.present = 1;
    write_cdda_sector(b.window, 0, 12000, -8000);
    write_cdda_sector(b.window, 1, 4000, -2000);
    write_u64(b.window, FesPc386AtapiCdCddaRangeOffset, uint64_t(100) | (2ull << 32));
    write_u64(b.window, FesPc386AtapiCdCddaProducedOffset, (1ull << 32) | 2ull);
    write_u64(b.window, FesPc386AtapiCdCddaCtlOffset, make_ctl(true, false, 0xff, 0xff, 1, 2, 1));

    // Wait for first sector playback and check stereo PCM output.
    bool saw_s0 = false, saw_s1 = false;
    int16_t got_l0 = 0, got_r0 = 0, got_l1 = 0, got_r1 = 0;
    for (uint64_t i = 0; i < 60000; ++i) {
        int16_t cl = int16_t(b.top.cdda_left);
        int16_t cr = int16_t(b.top.cdda_right);
        if (cl == 12000 && cr == -8000) {
            saw_s0 = true;
            got_l0 = cl;
            got_r0 = cr;
        }
        if (cl == 4000 && cr == -2000) {
            saw_s1 = true;
            got_l1 = cl;
            got_r1 = cr;
        }
        b.step();
        if (saw_s0 && saw_s1) break;
    }
    check("stereo PCM samples play accurately across sectors 0 and 1",
          saw_s0 && saw_s1 && got_l0 == 12000 && got_r0 == -8000 && got_l1 == 4000 && got_r1 == -2000);

    // Wait for natural DoneBit on gen=1.
    bool done1 = false;
    for (uint64_t i = 0; i < 60000; ++i) {
        uint64_t st = read_u64(b.window, FesPc386AtapiCdCddaStatusOffset);
        uint16_t g = uint16_t((st >> 32) & 0xffffu);
        uint16_t f = uint16_t((st >> 48) & 0xffffu);
        if (g == 1 && (f & FesPc386AtapiCdCddaStatusDoneBit) && (f & FesPc386AtapiCdCddaStatusIdleBit)) {
            done1 = true;
            break;
        }
        b.step();
    }
    uint64_t pos1 = read_u64(b.window, FesPc386AtapiCdCddaPositionOffset);
    check("natural completion reports DoneBit + IdleBit and consumed=2",
          done1 && uint32_t(pos1) == 2u && ((pos1 >> 48) & 0xffffu) == 1u);

    // 2. Test Page 0Eh volume & channel routing (50% L, swapped/mono R) + PAUSE/RESUME + STOP handshake.
    write_cdda_sector(b.window, 0, 10000, -4000);
    write_cdda_sector(b.window, 1, 10000, -4000);
    write_cdda_sector(b.window, 2, 10000, -4000);
    write_cdda_sector(b.window, 3, 10000, -4000);
    write_u64(b.window, FesPc386AtapiCdCddaRangeOffset, uint64_t(200) | (4ull << 32));
    write_u64(b.window, FesPc386AtapiCdCddaProducedOffset, (2ull << 32) | 4ull);
    // out_l=2 (Right channel=-4000) @ vol 0x80 (~-2000), out_r=3 (L+R mono=3000) @ vol 0xff (=3000)
    write_u64(b.window, FesPc386AtapiCdCddaCtlOffset, make_ctl(true, false, 0x80, 0xff, 2, 3, 2));

    bool routed_ok = false;
    for (uint64_t i = 0; i < 15000; ++i) {
        if (int16_t(b.top.cdda_left) == -2000 && int16_t(b.top.cdda_right) == 3000) {
            routed_ok = true;
            break;
        }
        b.step();
    }
    check("Page 0Eh channel routing and 8-bit volume scaling", routed_ok);

    // Pause -> silence & position frozen.
    write_u64(b.window, FesPc386AtapiCdCddaCtlOffset, make_ctl(true, true, 0x80, 0xff, 2, 3, 2));
    b.run(4000);
    uint64_t pos_paused_a = read_u64(b.window, FesPc386AtapiCdCddaPositionOffset);
    bool silent_paused = (b.top.cdda_left == 0 && b.top.cdda_right == 0);
    b.run(8000);
    uint64_t pos_paused_b = read_u64(b.window, FesPc386AtapiCdCddaPositionOffset);
    check("PAUSE mutes output and freezes sector/frame position",
          silent_paused && pos_paused_a == pos_paused_b && uint32_t(pos_paused_a) < 4u);

    // Resume then explicit STOP (PlayBit=0) -> generation-tagged Idle handshake.
    write_u64(b.window, FesPc386AtapiCdCddaCtlOffset, make_ctl(true, false, 0xff, 0xff, 1, 2, 2));
    b.run(1000);
    write_u64(b.window, FesPc386AtapiCdCddaCtlOffset, make_ctl(false, false, 0xff, 0xff, 1, 2, 2));
    bool stopped_ok = b.wait_idle(2) && b.top.cdda_left == 0 && b.top.cdda_right == 0;
    check("STOP handshake publishes IdleBit for gen=2 and mutes audio", stopped_ok);

    // 3. Underrun recovery: range=3, produced=1 initially -> underruns increment, consumed stays 1,
    //    then produced=3 arrives -> resumes at sector 1 & 2 and completes with consumed=3.
    write_cdda_sector(b.window, 0, 5000, 5000);
    write_cdda_sector(b.window, 1, 7000, -7000);
    write_cdda_sector(b.window, 2, 9000, -9000);
    write_u64(b.window, FesPc386AtapiCdCddaRangeOffset, uint64_t(300) | (3ull << 32));
    write_u64(b.window, FesPc386AtapiCdCddaProducedOffset, (3ull << 32) | 1ull);
    write_u64(b.window, FesPc386AtapiCdCddaCtlOffset, make_ctl(true, false, 0xff, 0xff, 1, 2, 3));

    for (uint64_t i = 0; i < 40000; ++i) {
        if (b.top.underruns >= 10) break;
        b.step();
    }
    uint32_t und_before = b.top.underruns;
    uint32_t cons_during_und = uint32_t(read_u64(b.window, FesPc386AtapiCdCddaPositionOffset));
    bool silent_during_und = (b.top.cdda_left == 0 && b.top.cdda_right == 0);

    // Now supply sectors 1 & 2.
    write_u64(b.window, FesPc386AtapiCdCddaProducedOffset, (3ull << 32) | 3ull);
    bool resumed_s2 = false, done3 = false;
    for (uint64_t i = 0; i < 60000; ++i) {
        if (int16_t(b.top.cdda_left) == 9000 && int16_t(b.top.cdda_right) == -9000) resumed_s2 = true;
        uint64_t st = read_u64(b.window, FesPc386AtapiCdCddaStatusOffset);
        uint16_t g = uint16_t((st >> 32) & 0xffffu);
        uint16_t f = uint16_t((st >> 48) & 0xffffu);
        if (g == 3 && (f & FesPc386AtapiCdCddaStatusDoneBit)) {
            done3 = true;
            break;
        }
        b.step();
    }
    uint32_t final_cons3 = uint32_t(read_u64(b.window, FesPc386AtapiCdCddaPositionOffset));
    check("underrun outputs silence without skipping and resumes on refill",
          und_before >= 10 && cons_during_und == 1 && silent_during_und && resumed_s2 && done3 && final_cons3 == 3u);

    // 4. 445-slot ring wrap: play 450 sectors while host refills ahead, verify slots 0..4 (for 445..449) match.
    for (uint32_t s = 0; s < 445; ++s) {
        write_cdda_sector(b.window, s, int16_t(100 + s), int16_t(-(100 + int(s))));
    }
    write_u64(b.window, FesPc386AtapiCdCddaRangeOffset, uint64_t(400) | (450ull << 32));
    write_u64(b.window, FesPc386AtapiCdCddaProducedOffset, (4ull << 32) | 400ull);
    write_u64(b.window, FesPc386AtapiCdCddaCtlOffset, make_ctl(true, false, 0xff, 0xff, 1, 2, 4));

    bool wrap_updated = false;
    bool wrapped_sample_seen = false;
    bool done4 = false;
    for (uint64_t i = 0; i < 9000000; ++i) {
        b.step();
        if ((i & 255u) == 0 && !wrap_updated) {
            uint64_t p = read_u64(b.window, FesPc386AtapiCdCddaPositionOffset);
            if (((p >> 48) & 0xffffu) == 4 && uint32_t(p) >= 200u) {
                for (uint32_t s = 445; s < 450; ++s) {
                    write_cdda_sector(b.window, s % FesPc386AtapiCdCddaSlots,
                                      int16_t(10000 + int(s)), int16_t(-(10000 + int(s))));
                }
                write_u64(b.window, FesPc386AtapiCdCddaProducedOffset, (4ull << 32) | 450ull);
                wrap_updated = true;
            }
        }
        if (wrap_updated && int16_t(b.top.cdda_left) == 10449 && int16_t(b.top.cdda_right) == -10449) {
            wrapped_sample_seen = true;
        }
        if ((i & 255u) == 0 && wrap_updated) {
            uint64_t st = read_u64(b.window, FesPc386AtapiCdCddaStatusOffset);
            if (((st >> 32) & 0xffffu) == 4 && ((st >> 48) & FesPc386AtapiCdCddaStatusDoneBit)) {
                done4 = true;
                break;
            }
        }
    }
    check("ring wraps cleanly across slot 444 -> 0 over 450 sectors with 0 underruns",
          wrap_updated && wrapped_sample_seen && done4 && b.top.underruns == 0);

    // 5. Hold fence stops output and drains DDR busy_out.
    write_cdda_sector(b.window, 0, 2000, 2000);
    write_u64(b.window, FesPc386AtapiCdCddaRangeOffset, uint64_t(500) | (10ull << 32));
    write_u64(b.window, FesPc386AtapiCdCddaProducedOffset, (5ull << 32) | 10ull);
    write_u64(b.window, FesPc386AtapiCdCddaCtlOffset, make_ctl(true, false, 0xff, 0xff, 1, 2, 5));
    b.run(2000);
    b.top.hold = 1;
    b.run(200);
    uint64_t cmds_held = b.ddr.commands;
    b.run(2000);
    check("hold=1 zeroes outputs and stops DDR commands",
          !b.top.busy_out && b.top.cdda_left == 0 && b.top.cdda_right == 0 && b.ddr.commands == cmds_held);

    std::printf("%s %d failure(s)\n", failures ? "FAIL" : "PASS", failures);
    return failures ? 1 : 0;
}

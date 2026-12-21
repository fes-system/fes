// SPDX-License-Identifier: MIT
// 4-client storage arbiter testbench for pc386_port2: exercises AUX (64-beat ATA
// prefetch), FDC (64-beat reads), ATAPI (1-beat transfers) and CD-DA (32-beat
// reads) simultaneously under periodic display (presenter + capture) load,
// verifying round-robin fairness and that ATA prefetch latency stays well inside 92 us.
//
// Prints PASS/FAIL lines; exits 0 when everything passes.
#include "Vpc386_port2.h"
#include "pc386_ddr_model.h"
#include "verilated.h"

#include <algorithm>
#include <cstdint>
#include <cstdio>
#include <cstring>
#include <string>

namespace {

int failures = 0;

void check(const std::string &name, bool ok, const std::string &detail = "") {
    if (ok) std::printf("PASS %s\n", name.c_str());
    else {
        std::printf("FAIL %s: %s\n", name.c_str(), detail.c_str());
        ++failures;
    }
}

struct ReadClient {
    uint64_t req_start = 0;
    uint64_t completed = 0;
    uint64_t max_latency = 0;
    uint8_t beats_left = 0;
    bool active = false;
    uint32_t addr = 0;
    uint8_t burst = 1;
};

} // namespace

int main(int argc, char **argv) {
    Verilated::commandArgs(argc, argv);
    std::setvbuf(stdout, nullptr, _IOLBF, 0);

    Vpc386_port2 top;
    pc386::Window window;
    pc386::Port ddr(window, 0x4c11e2, "port2-arb");

    // Seed unique 64-bit tags for each client's memory range.
    const uint32_t aux_word = (pc386::WINDOW_BASE + 0x08000000u) >> 3;
    const uint32_t fdc_word = (pc386::WINDOW_BASE + 0x01800000u) >> 3;
    const uint32_t atapi_word = (pc386::WINDOW_BASE + 0x02010000u) >> 3;
    const uint32_t cdda_word = (pc386::WINDOW_BASE + 0x02400000u) >> 3;
    const uint32_t pres_word = (pc386::WINDOW_BASE + 0x00800000u) >> 3;
    const uint32_t cap_word = (pc386::WINDOW_BASE + 0x00a00000u) >> 3;

    auto write_tag = [&](uint32_t base_word, uint64_t tag) {
        std::memcpy(window.at((base_word << 3) - pc386::WINDOW_BASE), &tag, 8);
    };
    write_tag(aux_word, 0x1111111111111111ull);
    write_tag(fdc_word, 0x2222222222222222ull);
    write_tag(atapi_word, 0x3333333333333333ull);
    write_tag(cdda_word, 0x4444444444444444ull);
    write_tag(pres_word, 0x5555555555555555ull);

    top.reset = 1;
    top.plane_read = 0; top.plane_address = 0; top.plane_burstcount = 1;
    top.present_read = 0; top.present_address = pres_word; top.present_burstcount = 16;
    top.capture_write = 0; top.capture_address = cap_word; top.capture_burstcount = 16; top.capture_writedata = 0xdeadbeefcafe0001ull;
    top.ems_read = 0; top.ems_write = 0; top.ems_address = 0; top.ems_writedata = 0; top.ems_byteenable = 0;
    top.aux_read = 0; top.aux_write = 0; top.aux_byteenable = 0xff; top.aux_writedata = 0;
    top.fdc_read = 0; top.fdc_write = 0; top.fdc_byteenable = 0xff; top.fdc_writedata = 0;
    top.atapi_read = 0; top.atapi_write = 0; top.atapi_byteenable = 0xff; top.atapi_writedata = 0;
    top.cdda_read = 0; top.cdda_write = 0; top.cdda_byteenable = 0xff; top.cdda_writedata = 0;
    top.mpu_read = 0; top.mpu_write = 0; top.mpu_address = 0; top.mpu_burstcount = 1;
    top.mpu_byteenable = 0xff; top.mpu_writedata = 0;
    top.waitrequest = 0; top.readdatavalid = 0;

    for (int i = 0; i < 8; ++i) {
        top.clk = 1; top.eval();
        top.clk = 0; top.eval();
    }
    top.reset = 0;

    ReadClient aux{0, 0, 0, 0, false, aux_word, 64};
    ReadClient fdc{0, 0, 0, 0, false, fdc_word, 64};
    ReadClient atapi{0, 0, 0, 0, false, atapi_word, 1};
    ReadClient cdda{0, 0, 0, 0, false, cdda_word, 32};

    uint64_t pres_completed = 0, cap_completed = 0;
    uint8_t pres_beats = 0, cap_beats = 0;
    bool tag_mismatch = false;

    constexpr uint64_t kCycles = 200000;
    for (uint64_t cyc = 0; cyc < kCycles; ++cyc) {
        if (!aux.active) {
            aux.active = true; aux.beats_left = aux.burst; aux.req_start = cyc;
            top.aux_read = 1; top.aux_address = aux.addr; top.aux_burstcount = aux.burst;
        }
        if (!fdc.active) {
            fdc.active = true; fdc.beats_left = fdc.burst; fdc.req_start = cyc;
            top.fdc_read = 1; top.fdc_address = fdc.addr; top.fdc_burstcount = fdc.burst;
        }
        if (!atapi.active) {
            atapi.active = true; atapi.beats_left = atapi.burst; atapi.req_start = cyc;
            top.atapi_read = 1; top.atapi_address = atapi.addr; top.atapi_burstcount = atapi.burst;
        }
        if (!cdda.active) {
            cdda.active = true; cdda.beats_left = cdda.burst; cdda.req_start = cyc;
            top.cdda_read = 1; top.cdda_address = cdda.addr; top.cdda_burstcount = cdda.burst;
        }
        if (pres_beats == 0 && (cyc % 1500u) == 100u) {
            top.present_read = 1;
            pres_beats = 16;
        }
        if (cap_beats == 0 && (cyc % 2000u) == 300u) {
            top.capture_write = 1;
            cap_beats = 16;
        }

        top.eval();
        uint32_t p_addr = top.address;
        uint8_t p_burst = top.burstcount;
        uint8_t p_read = top.read;
        uint8_t p_write = top.write;
        uint64_t p_wdata = top.writedata;
        uint8_t p_be = top.byteenable;
        uint8_t p_wait = 0, p_rvalid = 0;
        uint64_t p_rdata = 0;
        ddr.drive({&p_addr, &p_burst, &p_read, &p_write, &p_wdata, &p_be, &p_wait, &p_rdata, &p_rvalid}, cyc);
        top.waitrequest = p_wait;
        top.readdatavalid = p_rvalid;
        top.eval();

        bool aux_taken = top.aux_read && !top.aux_waitrequest;
        bool fdc_taken = top.fdc_read && !top.fdc_waitrequest;
        bool atapi_taken = top.atapi_read && !top.atapi_waitrequest;
        bool cdda_taken = top.cdda_read && !top.cdda_waitrequest;
        bool pres_taken = top.present_read && !top.present_waitrequest;
        bool cap_taken = top.capture_write && !top.capture_waitrequest;

        auto check_rx = [&](ReadClient &c, uint8_t rvalid, uint64_t expected_tag) {
            if (!rvalid) return;
            if (c.beats_left == c.burst && p_rdata != expected_tag) tag_mismatch = true;
            if (--c.beats_left == 0) {
                uint64_t lat = (cyc + 1) - c.req_start;
                if (lat > c.max_latency) c.max_latency = lat;
                ++c.completed;
                c.active = false;
            }
        };
        check_rx(aux, top.aux_readdatavalid, 0x1111111111111111ull);
        check_rx(fdc, top.fdc_readdatavalid, 0x2222222222222222ull);
        check_rx(atapi, top.atapi_readdatavalid, 0x3333333333333333ull);
        check_rx(cdda, top.cdda_readdatavalid, 0x4444444444444444ull);
        if (top.present_readdatavalid && --pres_beats == 0) ++pres_completed;

        top.clk = 1; top.eval();
        top.clk = 0; top.eval();

        // Update request lines cleanly after clock edge.
        if (aux_taken) top.aux_read = 0;
        if (fdc_taken) top.fdc_read = 0;
        if (atapi_taken) top.atapi_read = 0;
        if (cdda_taken) top.cdda_read = 0;
        if (pres_taken) top.present_read = 0;
        if (cap_taken && --cap_beats == 0) {
            top.capture_write = 0;
            ++cap_completed;
        }
    }

    // At 100 MHz, 92 us = 9200 clocks; worst ATA prefetch must stay well under it.
    check("no tag mismatch across concurrent 4-client reads", !tag_mismatch);
    check("display clients completed bursts without starvation", pres_completed > 50 && cap_completed > 50);
    check("all 4 storage clients make fair round-robin progress",
          aux.completed >= 100 && fdc.completed >= 100 && atapi.completed >= 100 && cdda.completed >= 100,
          "aux=" + std::to_string(aux.completed) + " fdc=" + std::to_string(fdc.completed) +
          " atapi=" + std::to_string(atapi.completed) + " cdda=" + std::to_string(cdda.completed));
    check("ATA 64-beat prefetch worst latency well under 92 us (9200 clocks)",
          aux.max_latency > 0 && aux.max_latency < 2000,
          "max_latency=" + std::to_string(aux.max_latency) + " clocks");

    std::printf("%s %d failure(s)\n", failures ? "FAIL" : "PASS", failures);
    return failures ? 1 : 0;
}

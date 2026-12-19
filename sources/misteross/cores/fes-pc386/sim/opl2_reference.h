// SPDX-License-Identifier: MIT
// Nuked-OPL3 stepped beside the pc386 OPL3 (docs/pc386-machine-design.md,
// "OPL3", verification). The wrapper hands the core a register write only
// between samples, so the reference applies every write the RTL released
// before a sample tick, generates that stereo sample, and expects the RTL's
// next stereo pair to equal it. Call clock() after each RTL clock edge with
// the wrapper's observation points (sim/pc386_audio.vlt makes them public).
#pragma once

#include "opl3.h"

#include <cstdint>
#include <cstdio>
#include <deque>
#include <string>
#include <utility>

class Opl2Reference {
public:
    Opl2Reference() { OPL3_Reset(&chip, 49716); }

    // write: the opl2_reg_wr_t bits {valid, bank, address[7:0], data[7:0]};
    // tick: the wrapper's sample enable; valid/left/right: its stereo output.
    void clock(uint32_t write, bool tick, bool valid, int16_t left, int16_t right) {
        if ((write >> 17) & 1) {
            OPL3_WriteReg(&chip, uint16_t((write >> 8) & 0x1ff), uint8_t(write));
            ++writes;
        }
        ++since_tick;
        if (tick) {
            since_tick = 0;
            int16_t out[2];
            OPL3_Generate(&chip, out);
            expected.push_back({out[0], out[1]});
        }
        if (valid) {
            if (since_tick > busy_clocks) busy_clocks = since_tick;
            if (expected.empty()) {
                note("RTL sample with no reference sample");
                return;
            }
            auto want = expected.front();
            expected.pop_front();
            if (left == want.first && right == want.second) ++exact;
            else {
                if (!mismatches) {
                    char text[128];
                    std::snprintf(text, sizeof text,
                                  "sample %llu: RTL (%d,%d), Nuked-OPL3 (%d,%d)",
                                  (unsigned long long)samples, left, right, want.first, want.second);
                    first_mismatch = text;
                }
                ++mismatches;
            }
            if (left || right) ++nonzero;
            ++samples;
        }
    }

    uint64_t samples = 0, exact = 0, mismatches = 0, nonzero = 0, writes = 0;
    uint64_t busy_clocks = 0;      // longest sample computation, tick to output
    std::string first_mismatch;

private:
    void note(const char *text) {
        if (!mismatches) first_mismatch = text;
        ++mismatches;
    }
    opl3_chip chip;
    std::deque<std::pair<int16_t, int16_t>> expected;
    uint64_t since_tick = 0;
};

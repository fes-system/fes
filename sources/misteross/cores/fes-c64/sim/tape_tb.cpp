// SPDX-License-Identifier: MIT
#include "Vc64_tape.h"
#include "verilated.h"
#include <cstdio>
#include <stdexcept>
#include <vector>

using Pulses = std::vector<unsigned>;
void require(bool ok, const char* message) {
    if (!ok) throw std::runtime_error(message);
}

void playback(unsigned version, Pulses body, Pulses expected) {
    Vc64_tape t;
    t.reset = 1;
    t.mounted = t.motor = t.phi = t.accepted = 0;
    t.size = 20 + body.size();
    unsigned edges = 0, counter = 0;
    unsigned limit = 2000;
    for (unsigned period : expected) limit += 8 * period;
    for (unsigned clock = 0; clock < limit; ++clock) {
        t.clk = 0;
        t.eval();
        t.accepted = t.fetch && clock % 3 == 2;
        if (t.accepted) {
            require(t.address == 12 || (t.address >= 20 && t.address < t.size), "TAP overread");
            t.data = t.address == 12 ? version : body.at(t.address - 20);
        }
        t.phi = clock % 8 == 1;
        t.motor = clock >= 200 && !(clock > 310 && clock <= 800);
        t.eval();
        if (t.motor && t.phi) ++counter;
        if (t.flag) {
            require(t.phi && t.motor && !t.sense_n, "spurious FLAG");
            require(edges < expected.size() && expected[edges++] == counter, "wrong pulse period");
            counter = 0;
        }
        t.clk = 1;
        t.eval();
        if (clock == 1) { t.reset = 0; t.mounted = 1; }
    }
    require(t.sense_n && !t.fetch && edges == expected.size(), "wrong end of tape");
}

// Eject in the middle of a pulse with another byte already buffered.
// The replacement starts at its own version field and its first pulse.
void rewind(bool reset) {
    Vc64_tape t;
    unsigned edges = 0, running = 0;
    for (unsigned clock = 0; clock < 800; ++clock) {
        const bool interrupt = clock >= 200 && clock < 208;
        const bool second = clock >= 208;
        t.reset = clock < 2 || (interrupt && reset);
        t.mounted = !interrupt || reset;
        t.size = 22;
        t.motor = (clock >= 32 && clock < 200) || clock >= 240;
        t.phi = clock % 8 == 1;
        t.clk = 0;
        t.eval();
        if (interrupt) require(t.sense_n && !t.fetch, "transport active through reset or eject");
        t.accepted = t.fetch;
        if (t.fetch) {
            require(t.address == 12 || t.address == 20 || t.address == 21, "bad rewind address");
            t.data = t.address == 12 ? unsigned(second) : second ? t.address - 19 : 45;
        }
        t.eval();
        if (second && t.motor && t.phi) ++running;
        if (t.flag) {
            require(second && (edges == 0 ? running == 8 : running == 24), "stale tape edge");
            ++edges;
        }
        t.clk = 1;
        t.eval();
    }
    require(t.sense_n && edges == 2, "replacement tape did not finish");
}

int main(int argc, char** argv) {
    Verilated::commandArgs(argc, argv);
    playback(0, {45,65,0,86}, {360,520,2048,688});
    playback(1, {45,0,1,7,0,86}, {360,1793,688});
    playback(1, {0,1,0,1,2}, {65537,16});
    playback(1, {45,0,1,7}, {360}); // truncated extension
    playback(1, {0,0,0,0}, {});
    playback(2, {45,65}, {});
    rewind(false);
    rewind(true);
    std::puts("PASS C64 TAP v0/v1 periods, motor pause, reset, reinsertion, sense, EOF and invalid durations");
}

// SPDX-License-Identifier: GPL-3.0-or-later
// cdi_pointer: a mouse and two pads as two relative pointing devices.
//
// Prints PASS <name> or FAIL <name>: <detail> per check; exits 1 on a failure.
#include "Vcdi_pointer.h"
#include "verilated.h"

#include <cstdint>
#include <cstdio>
#include <string>
#include <vector>

namespace {

int failures = 0;

void equal(const std::string &name, int64_t got, int64_t want) {
    if (got == want) std::printf("PASS %s\n", name.c_str());
    else {
        std::printf("FAIL %s: got %lld, want %lld\n", name.c_str(), (long long)got, (long long)want);
        ++failures;
    }
}

constexpr unsigned REST = 1000;            // scripts/sim_fes_cdi.py's PARAMS
constexpr unsigned UP = 1, DOWN = 2, LEFT = 4, RIGHT = 8, A = 16, B = 32, SELECT = 64, START = 128;

struct Move { uint64_t clock; int dx, dy; };

struct Part {
    Vcdi_pointer top;
    uint64_t clocks = 0;
    std::vector<Move> moves[2];
    void clock() {
        top.eval();
        top.clk = 1;
        top.eval();
        top.clk = 0;
        top.eval();
        ++clocks;
        for (unsigned n = 0; n < 2; ++n)
            if (top.pointer_move >> n & 1)
                moves[n].push_back({clocks, int16_t(top.pointer_dx >> 16 * n), int16_t(top.pointer_dy >> 16 * n)});
    }
    void run(unsigned n) { while (n--) clock(); }
    Part() {
        top.reset = 1;
        run(2);
        top.reset = 0;
        run(2);
    }
    void mouse(int dx, int dy, unsigned buttons) {
        top.mouse_valid = 1;
        top.mouse_dx = uint16_t(dx);
        top.mouse_dy = uint16_t(dy);
        top.mouse_buttons = buttons;
        clock();
        top.mouse_valid = 0;
    }
};

void mouse() {
    Part part;
    part.mouse(-5, 127, 1);
    part.run(3);
    equal("mouse: a report is one movement of the first device", part.moves[0].size() == 1 && part.moves[1].empty(), 1);
    equal("mouse: across", part.moves[0][0].dx, -5);
    equal("mouse: down", part.moves[0][0].dy, 127);
    equal("mouse: its primary button is button 1, and stays", part.top.pointer_buttons, 1);
    part.mouse(0, 0, 2);
    part.run(3);
    equal("mouse: its secondary is button 2", part.top.pointer_buttons, 2);
    part.top.reset = 1;
    part.run(2);
    part.top.reset = 0;
    part.run(2);
    equal("mouse: a reset lets its buttons go", part.top.pointer_buttons, 0);
}

void pads() {
    for (unsigned n = 0; n < 2; ++n) {
        const std::string p = n ? "pad 2: " : "pad 1: ";
        Part part;
        part.top.controller_buttons = RIGHT << 8 * n;
        part.run(20 * REST);
        std::vector<Move> &m = part.moves[n];
        equal(p + "a movement for each packet", m.size(), 20);
        equal(p + "the other device is still", part.moves[!n].size(), 0);
        bool paced = true;
        std::string speeds;
        for (size_t k = 0; k < m.size(); ++k) {
            paced = paced && (!k || m[k].clock - m[k - 1].clock == REST) && m[k].dy == 0;
            speeds += std::to_string(m[k].dx) + " ";
        }
        equal(p + "at the packets' rate, across only", paced, 1);
        equal(p + "1 four times, 9 eight times, then 18",
              speeds == "1 1 1 1 9 9 9 9 9 9 9 9 18 18 18 18 18 18 18 18 ", 1);
        part.top.controller_buttons = 0;
        part.run(2);
        m.clear();
        part.run(3 * REST);
        equal(p + "nothing when let go", m.size(), 0);
        part.top.controller_buttons = (UP | LEFT) << 8 * n;
        part.run(3);
        equal(p + "a press moves it at once, slowly again, up and left negative",
              m.size() == 1 && m[0].dx == -1 && m[0].dy == -1, 1);
        part.top.controller_buttons = (UP | DOWN | RIGHT) << 8 * n;
        part.run(REST);
        equal(p + "up and down together do not move it that way", m.size() == 2 && m[1].dx == 1 && m[1].dy == 0, 1);
        const unsigned want[4][2] = {{A, 1}, {B, 2}, {START, 3}, {SELECT, 0}};
        for (auto &w : want) {
            part.top.controller_buttons = w[0] << 8 * n;
            part.run(2);
            equal(p + "button " + std::to_string(w[0]), part.top.pointer_buttons, w[1] << 2 * n);
        }
    }
}

void together() {
    Part part;
    part.top.controller_buttons = RIGHT | A;
    part.mouse(10, -3, 2);                 // the report and the pad's first movement in one clock
    part.run(2);
    equal("mouse and pad 1: both move the first device", part.moves[0].size() == 1 && part.moves[0][0].dx == 11 && part.moves[0][0].dy == -3, 1);
    equal("mouse and pad 1: and either's buttons press its own", part.top.pointer_buttons, 3);
}

}  // namespace

int main(int argc, char **argv) {
    Verilated::commandArgs(argc, argv);
    mouse();
    pads();
    together();
    std::printf(failures ? "cdi_pointer: %d failures\n" : "cdi_pointer: PASS\n", failures);
    return failures ? 1 : 0;
}

// SPDX-License-Identifier: MIT
// HID key state to the Spectrum matrix: letters, Shift, and the punctuation
// keys that type their key-cap character as SYMBOL SHIFT chords.
#include "Vspectrum_keyboard.h"
#include "verilated.h"
#include <cstdint>
#include <cstdlib>
#include <initializer_list>
#include <iostream>

namespace {
// Matrix indices, row-major as in spectrum_keyboard.v.
enum : int { CAPS = 0, Z = 1, C = 3, V = 4, A = 5, R = 13, T = 14, K0 = 20, K7 = 23,
             P = 25, O = 26, L = 31, K = 32, J = 33, SYM = 36, M = 37, N = 38 };
constexpr int SHIFT = 129, CTRL = 128;

Vspectrum_keyboard d;

void run(int count) {
    while (count--) { d.clk = 0; d.eval(); d.clk = 1; d.eval(); }
}
void key(int bit, bool pressed) {
    const uint32_t mask = uint32_t(1) << (bit & 31);
    if (pressed) d.rows[bit / 32] |= mask; else d.rows[bit / 32] &= ~mask;
}
void expect(std::initializer_list<int> down, const char *what) {
    uint64_t want = 0xffffffffffULL;
    for (int index : down) want &= ~(uint64_t(1) << index);
    const uint64_t got = d.matrix & 0xffffffffffULL;
    if (got != want) {
        std::cerr << "FAIL Spectrum HID: " << what << " got " << std::hex << got
                  << " want " << want << '\n';
        std::exit(1);
    }
}
void press(std::initializer_list<int> keys, std::initializer_list<int> down, const char *what) {
    for (int k : keys) key(k, true);
    run(100);
    expect(down, what);
    for (int k : keys) key(k, false);
    run(100);
    expect({}, "all keys up");
}
}  // namespace

int main(int argc, char **argv) {
    Verilated::commandArgs(argc, argv);
    d.clk = 0; d.reset = 1;
    for (int i = 0; i < 5; ++i) d.rows[i] = 0;
    run(2); d.reset = 0; run(100);
    expect({}, "idle");
    press({0x04}, {A}, "A");
    press({SHIFT, 0x04}, {CAPS, A}, "Shift+A");
    press({CTRL, 0x11}, {SYM, N}, "Ctrl+N");
    press({0x36}, {SYM, N}, ",");
    press({0x37}, {SYM, M}, ".");
    press({0x38}, {SYM, V}, "/");
    press({0x2d}, {SYM, J}, "-");
    press({0x2e}, {SYM, L}, "=");
    press({0x33}, {SYM, O}, ";");
    press({0x34}, {SYM, K7}, "'");
    press({SHIFT, 0x36}, {SYM, R}, "<");
    press({SHIFT, 0x37}, {SYM, T}, ">");
    press({SHIFT, 0x38}, {SYM, C}, "?");
    press({SHIFT, 0x2d}, {SYM, K0}, "_");
    press({SHIFT, 0x2e}, {SYM, K}, "+");
    press({SHIFT, 0x33}, {SYM, Z}, ":");
    press({SHIFT, 0x34}, {SYM, P}, "\"");
    press({0x2a}, {CAPS, K0}, "Backspace");
    // A snapshot that changes before it settles is not applied.
    key(0x36, true); run(10); key(0x36, false); run(100);
    expect({}, "unsettled comma");
    std::cout << "PASS Spectrum HID: punctuation\n";
    return 0;
}

// SPDX-License-Identifier: MIT
// fes.keyboard.events through the GP mailbox (key_port_top): what the
// mailbox refuses, and the status word of each answer. The bench is the host
// at GPO and GPI and the guest at ports 60h and 64h.
//
// Prints PASS <name> or FAIL <name>: <detail> per check; exits 1 on a failure.
#include "Vkey_port_top.h"
#include "verilated.h"

#include <cstdint>
#include <cstdio>
#include <string>

namespace {

enum : uint8_t { IDENTITY = 1, EXECUTION = 2, KEYBOARD_HID = 3, KEYBOARD_EVENT = 33, KEYBOARD_STATUS = 34 };
constexpr uint8_t A = 0x04, B = 0x05, C = 0x06;

int failures = 0;

void check(const std::string &name, bool ok, const std::string &detail = "") {
    if (ok) std::printf("PASS %s\n", name.c_str());
    else {
        std::printf("FAIL %s: %s\n", name.c_str(), detail.c_str());
        ++failures;
    }
}
std::string hex(unsigned value) {
    char text[16];
    std::snprintf(text, sizeof text, "%04x", value);
    return text;
}

struct Bench {
    Vkey_port_top top;
    bool toggle = false;
    void clock() {
        top.clk = 1; top.eval();
        top.clk = 0; top.eval();
    }
    void run(unsigned clocks) { for (unsigned n = 0; n < clocks; ++n) clock(); }
    // One request: the response, or 0x10000 + the error code.
    unsigned exchange(uint8_t opcode, uint8_t index, uint16_t argument) {
        const uint32_t fields = uint32_t(opcode) << 24 | uint32_t(index) << 16 | argument;
        top.gpo = (toggle ? 0x80000000u : 0) | fields;
        run(4);
        toggle = !toggle;
        top.gpo = (toggle ? 0x80000000u : 0) | fields;
        for (int n = 0; n < 1000; ++n) {
            clock();
            if (bool((top.gpi >> 23) & 1) == toggle)
                return ((top.gpi >> 22) & 1 ? 0x10000u : 0) | uint16_t(top.gpi);
        }
        return 0x20000;  // no acknowledgement
    }
    void out(bool command, uint8_t value) {
        top.a2 = command; top.access = 1; top.write = 1; top.wdata = value;
        clock();
        top.access = 0; top.write = 0;
        clock();
    }
    // The 8042's next byte within 3 ms, or -1.
    int in() {
        for (int n = 0; n < 30000; ++n) {
            top.a2 = 1;
            top.eval();
            if (top.rdata & 1) {
                top.a2 = 0; top.access = 1; top.write = 0;
                top.eval();
                const int value = top.rdata;
                clock();
                top.access = 0;
                return value;
            }
            clock();
        }
        return -1;
    }
};

}  // namespace

int main(int argc, char **argv) {
    Verilated::commandArgs(argc, argv);
    Bench b;
    b.run(8);
    const unsigned minor = b.exchange(IDENTITY, 6, 0), low = b.exchange(IDENTITY, 7, 0), high = b.exchange(IDENTITY, 16, 0);
    check("identity: minor 1, video in word 7 and fes.keyboard.events as bit 24 in word 16",
          minor == 1 && low == 0x0001 && high == 0x0100, hex(minor) + " " + hex(low) + " " + hex(high));
    const unsigned rows = b.exchange(KEYBOARD_HID, 0, 0x0010);
    check("KeyboardHid is an invalid opcode without fes.keyboard.hid", rows == 0x10001, hex(rows));

    const unsigned held = b.exchange(KEYBOARD_EVENT, A, 1), held_argument = b.exchange(KEYBOARD_EVENT, A, 2);
    check("KeyboardEvent while held is an invalid state, after its argument is checked",
          held == 0x10004 && held_argument == 0x10003, hex(held) + " " + hex(held_argument));
    const unsigned held_status = b.exchange(KEYBOARD_STATUS, 0, 0), bad_index = b.exchange(KEYBOARD_STATUS, 1, 0),
                   bad_argument = b.exchange(KEYBOARD_STATUS, 0, 1);
    check("KeyboardStatus answers while held; index and argument must be zero",
          held_status == 0 && bad_index == 0x10002 && bad_argument == 0x10003,
          hex(held_status) + " " + hex(bad_index) + " " + hex(bad_argument));

    b.exchange(EXECUTION, 0, 1);
    b.run(100);
    const unsigned argument = b.exchange(KEYBOARD_EVENT, A, 2);
    const unsigned press = b.exchange(KEYBOARD_EVENT, A, 1);
    const int make = b.in();
    const unsigned after = b.exchange(KEYBOARD_STATUS, 0, 0);
    check("a press is accepted and queued, reaches the guest, and is then counted delivered",
          argument == 0x10003 && press == 0xc000 && make == 0x1e && after == 0x0001,
          hex(argument) + " " + hex(press) + " " + hex(unsigned(make)) + " " + hex(after));
    const unsigned unmapped = b.exchange(KEYBOARD_EVENT, 0x74, 1), high_code = b.exchange(KEYBOARD_EVENT, 0xff, 1);
    check("a key code the core does not map is accepted and not queued",
          unmapped == 0x8001 && high_code == 0x8001, hex(unmapped) + " " + hex(high_code));

    // The guest disables scanning: an event is refused, not an error.
    b.out(false, 0xf5);
    const int f5 = b.in();
    const unsigned refused = b.exchange(KEYBOARD_EVENT, B, 1);
    b.out(false, 0xf4);
    const int f4 = b.in();
    check("an event is refused, with no error, while the guest has scanning disabled",
          f5 == 0xfa && f4 == 0xfa && refused == 0x0001, hex(refused));

    // B's make waits unread in the 8042 and C's behind it in the keyboard
    // when the guest sends F6.
    const unsigned b_press = b.exchange(KEYBOARD_EVENT, B, 1);
    b.run(20000);  // past the byte time since F4's reply was read
    const unsigned c_press = b.exchange(KEYBOARD_EVENT, C, 1);
    b.run(2000);
    b.out(false, 0xf6);
    b.run(100);
    const unsigned dropped = b.exchange(KEYBOARD_STATUS, 0, 0);
    check("an event the guest's F6 clears from the keyboard is counted dropped",
          b_press == 0xc001 && c_press == 0xc002 && dropped == 0x0102,
          hex(b_press) + " " + hex(c_press) + " " + hex(dropped));

    b.exchange(EXECUTION, 0, 0);
    const unsigned reset = b.exchange(KEYBOARD_STATUS, 0, 0);
    check("Hold clears both counts", reset == 0, hex(reset));
    return failures ? 1 : 0;
}

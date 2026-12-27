// SPDX-License-Identifier: GPL-2.0-or-later
// Exercises all fes.core 2.0 primitives on fes_core_mailbox (direct + aux forwarding).
#include "Vfes_core_mailbox.h"
#include "verilated.h"

#include <cstdint>
#include <cstdlib>
#include <iostream>
#include <string>

namespace {

[[noreturn]] void fail(const std::string& msg) {
    std::cerr << "fes.core primitives: " << msg << '\n';
    std::exit(EXIT_FAILURE);
}

void require(bool cond, const std::string& msg) {
    if (!cond) fail(msg);
}

constexpr uint32_t kReq = 0x80000000u;
constexpr uint32_t kAck = 0x00800000u;
constexpr uint32_t kErr = 0x00400000u;

struct Runner {
    Vfes_core_mailbox dut;
    bool toggle = false;
    int aux_seen = 0;
    uint8_t last_aux_op = 0;
    uint8_t last_aux_idx = 0;
    uint16_t last_aux_arg = 0;
    int kbd_events = 0;
    uint8_t last_kbd_usage = 0;
    bool last_kbd_pressed = false;
    int ptr_rel_events = 0;
    int ptr_abs_events = 0;
    uint16_t last_abs_x = 0, last_abs_y = 0;
    uint8_t last_abs_port = 0, last_abs_btn = 0;

    void tick(bool capture_aux = false, uint16_t aux_data = 0, bool aux_err = false) {
        dut.clk = 1;
        dut.eval();
        if (dut.keyboard_event_valid) {
            ++kbd_events;
            last_kbd_usage = dut.keyboard_event_usage;
            last_kbd_pressed = dut.keyboard_event_pressed != 0;
        }
        if (dut.pointer_valid) ++ptr_rel_events;
        if (dut.pointer_abs_valid) {
            ++ptr_abs_events;
            last_abs_port = dut.pointer_abs_port;
            last_abs_x = dut.pointer_abs_x;
            last_abs_y = dut.pointer_abs_y;
            last_abs_btn = dut.pointer_abs_buttons;
        }
        if (capture_aux && dut.aux_request) {
            ++aux_seen;
            last_aux_op = dut.aux_opcode;
            last_aux_idx = dut.aux_index;
            last_aux_arg = dut.aux_argument;
            dut.aux_response_valid = 1;
            dut.aux_response_error = aux_err ? 1 : 0;
            dut.aux_response_data = aux_data;
        } else {
            dut.aux_response_valid = 0;
            dut.aux_response_error = 0;
            dut.aux_response_data = 0;
        }
        dut.clk = 0;
        dut.eval();
    }

    uint32_t exchange(uint8_t op, uint8_t idx, uint16_t arg,
                      bool expect_aux = false, uint16_t aux_data = 0, bool aux_err = false) {
        toggle = !toggle;
        dut.gpo = (toggle ? kReq : 0u) | (uint32_t(op) << 24) | (uint32_t(idx) << 16) | arg;
        const uint32_t want_ack = toggle ? kAck : 0u;
        const int prev_aux = aux_seen;
        for (int i = 0; i < 20; ++i) {
            tick(expect_aux, aux_data, aux_err);
            if ((dut.gpi & kAck) == want_ack) {
                if (expect_aux) require(aux_seen == prev_aux + 1, "expected aux forward");
                else require(aux_seen == prev_aux, "unexpected aux forward");
                return dut.gpi;
            }
        }
        fail("ACK timeout for opcode " + std::to_string(op));
    }

    void reset_dut() {
        dut.build_id[0] = 0x44556677u;
        dut.build_id[1] = 0x00112233u;
        dut.build_id[2] = 0x89abcdefu;
        dut.build_id[3] = 0x01234567u;
        dut.clk = 0;
        dut.reset = 1;
        dut.gpo = 0;
        dut.video_ready = 1;
        dut.video_interlaced = 0;
        dut.aux_response_valid = 0;
        dut.aux_response_error = 0;
        dut.aux_response_data = 0;
        dut.eval();
        for (int i = 0; i < 4; ++i) tick();
        dut.reset = 0;
        for (int i = 0; i < 4; ++i) tick();
    }
};

}  // namespace

int main(int argc, char** argv) {
    Verilated::commandArgs(argc, argv);
    const bool aux_kbd = (argc > 1 && std::string(argv[1]) == "aux-kbd");
    const uint16_t want_kbd_mode = (argc > 2) ? uint16_t(std::stoul(argv[2])) : 3u;

    Runner r;
    r.reset_dut();

    // Verify KEYBOARD_MODE is always answered internally.
    uint32_t gpi = r.exchange(9, 1, 0);
    require((gpi & kErr) == 0 && (gpi & 0xffffu) == want_kbd_mode, "KEYBOARD_MODE mismatch");

    // Gamepad analog (opcode 5): port 2, axis 3 -> index 11.
    gpi = r.exchange(5, 11, 0x1234u);
    require((gpi & kErr) == 0, "gamepad analog failed");
    require(((r.dut.gamepad_analog[5] >> 16) & 0xffffu) == 0x1234u, "gamepad analog word mismatch");
    gpi = r.exchange(5, 16, 0x0001u);
    require((gpi & kErr) != 0 && (gpi & 0xffffu) == 2u, "gamepad analog invalid index");

    // Keypad state (opcode 6).
    gpi = r.exchange(6, 3, 0xbeefu);
    require((gpi & kErr) == 0 && ((r.dut.keypad_state >> 48) & 0xffffu) == 0xbeefu, "keypad mismatch");

    // Keyboard HID (opcode 7) honors KEYBOARD_MODE[0].
    gpi = r.exchange(7, 1, 0x0010u);
    if (want_kbd_mode & 1u) {
        require((gpi & kErr) == 0 && ((r.dut.keyboard_rows[0] >> 16) & 0xffffu) == 0x0010u, "keyboard HID failed");
    } else {
        require((gpi & kErr) != 0 && (gpi & 0xffffu) == 1u, "keyboard HID should reject when mode[0]=0");
    }

    // Keyboard event (opcode 8) & status (opcode 9, index 0).
    if (aux_kbd) {
        gpi = r.exchange(8, 0x04, 1, true, 0xc001u);
        require((gpi & kErr) == 0 && (gpi & 0xffffu) == 0xc001u, "aux keyboard event failed");
        require(r.kbd_events == 0, "direct kbd pulse should stay 0 when AUX_KEYBOARD_EVENTS=1");
        gpi = r.exchange(9, 0, 0, true, 0x0102u);
        require((gpi & kErr) == 0 && (gpi & 0xffffu) == 0x0102u, "aux keyboard status failed");
        // Invalid event usage rejected internally without aux forwarding.
        gpi = r.exchange(8, 0x03, 1, false);
        require((gpi & kErr) != 0 && (gpi & 0xffffu) == 2u, "invalid kbd usage should reject internally");
    } else {
        gpi = r.exchange(8, 0x04, 1);
        require((gpi & kErr) == 0 && (gpi & 0xffffu) == 0x8000u, "direct keyboard event failed");
        require(r.kbd_events == 1 && r.last_kbd_usage == 0x04 && r.last_kbd_pressed, "direct keyboard pulse mismatch");
        gpi = r.exchange(9, 0, 0);
        require((gpi & kErr) == 0 && (gpi & 0xffffu) == 0u, "direct keyboard status mismatch");
    }

    // Pointer relative (opcode 10) & absolute (opcode 11).
    gpi = r.exchange(10, (1u << 4) | 0x3u, 0xfe05u);
    require((gpi & kErr) == 0 && r.ptr_rel_events == 1, "pointer relative failed");

    gpi = r.exchange(11, 4 + 0, 0x0123u);  // port 1 X
    require((gpi & kErr) == 0, "pointer abs X failed");
    gpi = r.exchange(11, 4 + 1, 0x0456u);  // port 1 Y
    require((gpi & kErr) == 0, "pointer abs Y failed");
    gpi = r.exchange(11, 4 + 2, 0x0005u);  // port 1 Commit (buttons=5)
    require((gpi & kErr) == 0 && r.ptr_abs_events == 1 &&
            r.last_abs_port == 1 && r.last_abs_x == 0x0123u &&
            r.last_abs_y == 0x0456u && r.last_abs_btn == 5u,
            "pointer abs commit mismatch");
    gpi = r.exchange(11, 4 + 2, 0x0010u);  // invalid button bit
    require((gpi & kErr) != 0 && (gpi & 0xffffu) == 3u, "pointer abs bad buttons");
    gpi = r.exchange(11, 4 + 3, 0u);  // reserved field 3
    require((gpi & kErr) != 0 && (gpi & 0xffffu) == 2u, "pointer abs field 3");

    // Hold resets gamepad_analog.
    gpi = r.exchange(2, 0, 0);
    require((gpi & kErr) == 0 && r.dut.gamepad_analog[5] == 0u, "Hold did not clear gamepad_analog");

    // Aux forwarding for Overlay (18..21), Blitter (22), HostAudio (23),
    // MediaSnapshot (38..41), Block (48..51), Persist (56..59), WallClock (60).
    const uint8_t aux_ops[] = {18, 19, 20, 21, 22, 23, 38, 39, 40, 41, 48, 49, 50, 51, 56, 57, 58, 59, 60};
    for (uint8_t op : aux_ops) {
        const uint16_t ret = uint16_t(0xa500u | op);
        gpi = r.exchange(op, uint8_t(op & 0x0f), uint16_t(0x1000u | op), true, ret);
        require((gpi & kErr) == 0 && (gpi & 0xffffu) == ret,
                "aux forward failed for opcode " + std::to_string(op));
        require(r.last_aux_op == op, "aux opcode mismatch");
    }

    std::cout << "fes.core primitives (" << (aux_kbd ? "aux-kbd" : "direct-kbd")
              << ", mode=" << want_kbd_mode << "): PASS\n";
    return 0;
}

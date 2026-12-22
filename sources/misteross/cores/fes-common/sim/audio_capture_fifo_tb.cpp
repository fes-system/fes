// SPDX-License-Identifier: GPL-2.0-or-later
#include "Vfes_audio_capture_fifo.h"
#include "verilated.h"

#include <cassert>
#include <cstdint>
#include <cstdio>

static void tick(Vfes_audio_capture_fifo &dut) {
    dut.clk = 0;
    dut.eval();
    dut.clk = 1;
    dut.eval();
}

static uint32_t pack(int16_t l, int16_t r) {
    return (static_cast<uint32_t>(static_cast<uint16_t>(l)) << 16) |
           static_cast<uint32_t>(static_cast<uint16_t>(r));
}

int main() {
    Vfes_audio_capture_fifo dut;
    dut.clk = 0;
    dut.rst = 1;
    dut.clear = 0;
    dut.push_tick = 0;
    dut.left_sample = 0;
    dut.right_sample = 0;
    dut.pop_valid = 0;
    tick(dut);
    tick(dut);

    // 1. Reset leaves FIFO empty, zero level, no overflow.
    assert(dut.empty == 1 && dut.full == 0 && dut.level == 0 && dut.overflow == 0);
    dut.rst = 0;
    tick(dut);

    // 2. Empty pop returns 0 without underflowing.
    dut.pop_valid = 1;
    tick(dut);
    dut.pop_valid = 0;
    assert(dut.pop_data == 0 && dut.empty == 1 && dut.level == 0);

    // 3. Push 4 stereo samples and pop back in exact FIFO order.
    const uint32_t seq[4] = {
        pack(1234, -5678),
        pack(-32768, 32767),
        pack(0x0055, 0x00aa),
        pack(1, -1),
    };
    for (int i = 0; i < 4; ++i) {
        dut.left_sample = static_cast<uint16_t>(seq[i] >> 16);
        dut.right_sample = static_cast<uint16_t>(seq[i] & 0xffffu);
        dut.push_tick = 1;
        tick(dut);
        dut.push_tick = 0;
        assert(dut.level == static_cast<uint32_t>(i + 1));
    }
    assert(dut.empty == 0 && dut.full == 0 && dut.overflow == 0);

    for (int i = 0; i < 4; ++i) {
        dut.pop_valid = 1;
        tick(dut);
        dut.pop_valid = 0;
        assert(dut.pop_data == seq[i]);
        assert(dut.level == static_cast<uint32_t>(3 - i));
    }
    assert(dut.empty == 1 && dut.level == 0);

    // 4. Simultaneous push + pop preserves level and exact ordering.
    dut.left_sample = 0x1111;
    dut.right_sample = 0x2222;
    dut.push_tick = 1;
    tick(dut);
    dut.push_tick = 0;
    assert(dut.level == 1);

    for (uint16_t i = 0; i < 16; ++i) {
        uint16_t expected_l = (i == 0) ? 0x1111 : static_cast<uint16_t>(0x3000 + i - 1);
        uint16_t expected_r = (i == 0) ? 0x2222 : static_cast<uint16_t>(0x4000 + i - 1);
        dut.left_sample = static_cast<uint16_t>(0x3000 + i);
        dut.right_sample = static_cast<uint16_t>(0x4000 + i);
        dut.push_tick = 1;
        dut.pop_valid = 1;
        tick(dut);
        dut.push_tick = 0;
        dut.pop_valid = 0;
        assert(dut.level == 1);
        assert(dut.pop_data == ((static_cast<uint32_t>(expected_l) << 16) | expected_r));
    }
    dut.pop_valid = 1;
    tick(dut);
    dut.pop_valid = 0;
    assert(dut.pop_data == ((0x300fu << 16) | 0x400fu));
    assert(dut.empty == 1 && dut.overflow == 0);

    // 5. Fill to DEPTH (2048), verify overflow drops incoming sample without overwriting head.
    for (uint32_t i = 0; i < 2048; ++i) {
        dut.left_sample = static_cast<uint16_t>(i);
        dut.right_sample = static_cast<uint16_t>(~i);
        dut.push_tick = 1;
        tick(dut);
    }
    dut.push_tick = 0;
    assert(dut.full == 1 && dut.level == 2048 && dut.overflow == 0);

    dut.left_sample = 0xdead;
    dut.right_sample = 0xbeef;
    dut.push_tick = 1;
    tick(dut);
    dut.push_tick = 0;
    assert(dut.full == 1 && dut.level == 2048 && dut.overflow == 1);

    // Head must still be sample 0.
    dut.pop_valid = 1;
    tick(dut);
    dut.pop_valid = 0;
    assert(dut.pop_data == ((0u << 16) | 0xffffu));
    assert(dut.level == 2047 && dut.full == 0 && dut.overflow == 1);

    // 6. Clear resets pointers, level, pop_data, and overflow.
    dut.clear = 1;
    tick(dut);
    dut.clear = 0;
    assert(dut.empty == 1 && dut.full == 0 && dut.level == 0 && dut.overflow == 0 && dut.pop_data == 0);

    std::printf("PASS fes_audio_capture_fifo: ordering, simul push/pop, empty=0, overflow drop & clear verified\n");
    return 0;
}

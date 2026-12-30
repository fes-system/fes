// SPDX-License-Identifier: GPL-2.0-or-later
#pragma once
#include <cstddef>
#include <cstdint>

namespace sst1 {
constexpr uint32_t peripheral = 0x10340;
constexpr uint32_t identity = 0x31545353;
constexpr uint32_t capacity = 2048;

// One producer per active fes.voodoo session. Bus supplies ordered, bounded
// bool read(offset, value&) and bool write(offset, value) on the feed slave.
// Calls never spin. Retry a short post after yielding to the OS.
template<class Bus> class Producer {
    Bus& bus;
    uint32_t count = 0;
    bool started = false, poisoned = false;

    bool fail() { poisoned = true; return false; }
    static uint32_t word(const uint8_t* p) {
        return p[0] | uint32_t(p[1]) << 8 | uint32_t(p[2]) << 16 | uint32_t(p[3]) << 24;
    }
public:
    explicit Producer(Bus& bus) : bus(bus) {}

    bool post(const uint8_t* bytes, size_t size, size_t& sent) {
        sent = 0;
        uint32_t id, state, accepted, credits;
        if (poisoned || size % 8 || (!bytes && size) ||
            !bus.read(0, id) || id != identity || !bus.read(16, state) ||
            (state & 15) != (started ? 3u : 1u) ||
            !bus.read(20, accepted) || accepted != count ||
            !bus.read(4, credits) || credits > capacity) return fail();
        while (sent < size && credits) {
            uint32_t offset = word(bytes + sent);
            if ((offset & 0xff000003u) || !bus.write(8, offset) ||
                !bus.write(12, word(bytes + sent + 4))) return fail();
            sent += 8;
            ++count;
            --credits;
        }
        // Ring the doorbell only after the initial prefill. Read back the
        // accepted count to order posted MMIO writes and detect a restart.
        if (!started && sent) {
            if (!bus.write(16, 1)) return fail();
            started = true;
        }
        if (!bus.read(20, accepted) || accepted != count) return fail();
        return true;
    }

    bool drained(bool& idle) {
        uint32_t state, issued;
        idle = false;
        if (poisoned || !started || !bus.read(16, state) || (state & 15) != 3 ||
            !bus.read(24, issued)) return fail();
        idle = !(state & 16) && issued == count;
        return true;
    }
};
}

// SPDX-License-Identifier: GPL-2.0-or-later
// Cartridge port tests with a stalled, single-beat DDR model.
#include "Vpce_cart.h"
#include <array>
#include <cstdint>
#include <cstdio>
#include <stdexcept>

namespace {
constexpr unsigned base = 0x06000000; // DDR addresses count 64-bit words
constexpr unsigned image_size = 8192;

void check(bool ok, const char *why) {
    if (!ok) throw std::runtime_error(why);
}

// Vary the two sides of the cache alias as well as neighboring bytes.
uint8_t pattern(unsigned offset, unsigned seed) {
    return uint8_t(37 * offset + 13 * (offset >> 8) + seed);
}

struct Cart {
    Vpce_cart d;
    std::array<uint8_t, image_size + 8> ram{};

    Cart() {
        d.clk = d.req = d.busy = d.read_valid = d.download = d.load_wr = 0;
        d.addr = d.load_addr = d.load_word = d.read_data = 0;
        d.reset = 1;
        edge();
        d.reset = 0;
        check(!d.loaded && !d.ready && !d.load_wait, "reset state");
    }

    void edge() {
        d.clk = 1;
        d.eval();
        d.clk = 0;
        d.eval();
    }

    void send(unsigned pos, unsigned seed) {
        check(!d.load_wait, "unexpected download backpressure");
        const uint16_t value = pattern(pos, seed) | (pattern(pos+1, seed) << 8);
        d.load_addr = pos;
        d.load_word = value;
        d.load_wr = 1;
        d.busy = 1;
        edge();
        d.load_wr = 0;
        d.load_addr = 0;
        d.load_word = ~value;
        const unsigned lane = pos % 8;
        for (unsigned i = 0; i <= (pos < 8 ? 5u : 0u); ++i) {
            check(d.wr && !d.rd && d.load_wait && !d.loaded, "lost write under stall");
            check(d.ddr_addr == base + pos/8, "wrong write address");
            check(d.byte_en == (3u << lane), "wrong byte enables");
            check(uint16_t(d.write_data >> (8*lane)) == value, "wrong write lanes");
            if (pos < 8) edge();
        }
        d.busy = 0;
        for (unsigned b = 0; b < 8; b++)
            if (d.byte_en & (1u << b))
                ram[pos-lane+b] = uint8_t(d.write_data >> (8*b));
        edge();
        check(!d.wr && !d.load_wait, "write repeated after acceptance");
    }

    void reject_word(unsigned pos) {
        d.download = d.load_wr = 1;
        d.load_addr = pos;
        edge();
        d.load_wr = 0;
        check(!d.wr && !d.load_wait && !d.loaded, "invalid word reached DDR");
    }

    void finish(bool valid) {
        d.download = 0;
        edge();
        check(bool(d.loaded) == valid, "unexpected image admission");
        if (!valid) {
            d.req = 1;
            for (int i = 0; i < 4; ++i) {
                edge();
                check(!d.ready && !d.rd, "invalid image served a read");
            }
            d.req = 0;
        }
    }

    void load(unsigned bytes, unsigned seed, bool valid) {
        d.download = 1;
        for (unsigned pos = 0; pos < bytes; pos += 2)
            send(pos, seed);
        finish(valid);
        check(d.size == bytes, "wrong size after download");
        for (unsigned i = 0; i < bytes; i++)
            check(ram[i] == pattern(i, seed), "halfword byte order");
    }

    uint64_t issue_miss(unsigned pos) {
        d.addr = pos;
        d.req = d.busy = 1;
        d.eval();
        for (int i = 0; i < 4 && !d.rd; ++i) {
            check(!d.ready, "stale hit on expected miss");
            edge();
        }
        for (int i = 0; i < 7; ++i) {
            check(d.rd && !d.wr && !d.ready && d.load_wait, "read did not hold under stall");
            check(d.ddr_addr == base + pos/8 && d.byte_en == 0xff, "wrong read beat");
            edge();
        }
        d.busy = 0;
        edge();
        for (int i = 0; i < 6; ++i) {
            check(!d.rd && !d.ready && d.load_wait, "repeated or premature read");
            edge();
        }
        uint64_t value = 0;
        for (unsigned b = 0; b < 8; ++b)
            value |= uint64_t(ram[(pos & ~7u)+b]) << (8*b);
        return value;
    }

    void respond(uint64_t beat) {
        d.read_data = beat;
        d.read_valid = 1;
        edge();
        d.read_valid = 0;
        d.read_data = ~beat;
        check(!d.rd && !d.load_wait, "outstanding read after response");
    }

    void read(unsigned pos, unsigned seed, bool miss) {
        if (miss) {
            respond(issue_miss(pos));
        } else {
            d.addr = pos;
            d.req = 1;
            edge(); // registered lookup of a different line can take a clock
        }
        check(!d.rd && d.ready && d.data == pattern(pos, seed), "wrong cartridge read");
        d.req = 0;
        edge();
    }
};
} // namespace

int main() {
    Cart c;
    c.load(image_size-2, 1, false);
    c.load(image_size+2, 2, false);
    c.reject_word(2); // missing initial halfword, followed by a full image
    c.load(image_size, 3, false);
    c.d.download = 1;
    c.send(0, 4);
    c.reject_word(0); // repeated address
    c.reject_word(3); // unaligned
    c.reject_word(0x280000);
    c.finish(false);

    c.load(image_size, 5, true);
    c.read(0x13, 5, true);
    for (unsigned i = 0x10; i < 0x18; ++i)
        c.read(i, 5, false);
    c.read(0x20, 5, true);
    c.read(0x1013, 5, true); // same cache index, different tag
    c.read(0x20, 5, false);
    c.read(0x13, 5, true);
    c.read(image_size-1, 5, true);

    // Begin a new image while an old DDR reply is still on its way.
    uint64_t old = c.issue_miss(0x38);
    c.d.req = 0;
    c.d.download = 1;
    c.edge();
    check(c.d.load_wait && !c.d.loaded && !c.d.ready, "lost pending read at reload");
    c.respond(old);
    c.load(image_size, 0x63, true);
    c.read(0x38, 0x63, true);
    c.read(0x13, 0x63, true);
    c.load(image_size, 0xb7, true);
    c.read(0x13, 0xb7, true);
    c.load(2, 0, false);
    std::puts("PASS pce_cart: DDR stalls, byte lanes, 4 KiB aliases, invalid images, reload");
}

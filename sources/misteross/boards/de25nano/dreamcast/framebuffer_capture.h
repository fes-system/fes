// SPDX-License-Identifier: GPL-2.0-or-later
#pragma once

#include <array>
#include <cstdint>
#include <stdexcept>
#include <vector>

namespace dreamcast_framebuffer {

constexpr uint32_t vram_window = 0x02000000, vram_bytes = 0x00800000;

struct Field {
    uint32_t control, size, source;
    unsigned row_words, rows, stride, base;
    bool rgb32;

    unsigned width() const { return row_words * (rgb32 ? 1 : 2); }
    unsigned parity() const { return source >> 24; }
    uint32_t row_address(unsigned y) const { return vram_window + base + y * stride; }
};

inline Field layout(uint32_t control, uint32_t size, uint32_t source) {
    const unsigned depth = (control >> 2) & 3;
    const unsigned words = (size & 0x3ff) + 1, rows = ((size >> 10) & 0x3ff) + 1;
    const unsigned stride = 4 * (words + ((size >> 20) & 0x3ff) - 1);
    const unsigned base = source & 0xffffff;
    if (!(control & 1) || (depth != 1 && depth != 3) || (source >> 25) || (base & 3) ||
        stride < 4 * words || base + (rows - 1) * stride + 4 * words > vram_bytes)
        throw std::runtime_error("no supported active RGB565 or XRGB8888 field in Dreamcast VRAM");
    return {control, size, source, words, rows, stride, base, depth == 3};
}

template<class ReadCursor>
Field read_field(ReadCursor& read) {
    const auto control = read.at(12); // Latches the corresponding size and field address.
    const auto size = read.at(16);
    return layout(control, size, read.at(20));
}

inline std::array<uint8_t, 3> rgb565(uint32_t word) {
    const unsigned r = (word >> 11) & 31, g = (word >> 5) & 63, b = word & 31;
    return {uint8_t(r << 3 | r >> 2), uint8_t(g << 2 | g >> 4), uint8_t(b << 3 | b >> 2)};
}

template<class ReadCursor>
std::vector<uint8_t> rgb_field(ReadCursor& read, const Field& mode) {
    std::vector<uint8_t> pixels;
    pixels.reserve(mode.width() * mode.rows * 3);
    for (unsigned y = 0; y < mode.rows; ++y) {
        read.seek(mode.row_address(y));
        for (unsigned x = 0; x < mode.row_words; ++x) {
            const uint32_t word = read.next();
            if (mode.rgb32) {
                pixels.push_back(uint8_t(word >> 16));
                pixels.push_back(uint8_t(word >> 8));
                pixels.push_back(uint8_t(word));
            } else {
                for (const auto rgb : {rgb565(word), rgb565(word >> 16)})
                    pixels.insert(pixels.end(), rgb.begin(), rgb.end());
            }
        }
    }
    return pixels;
}

struct Probe {
    unsigned nonzero_words = 0;
    uint32_t checksum = 2166136261u;
    static constexpr unsigned side = 8, samples = side * side;
};

// First word in each eighth, sampled at the midpoint. Ignore the X byte in XRGB.
template<class ReadCursor>
Probe probe_field(ReadCursor& read, const Field& mode) {
    Probe result;
    for (unsigned y = 0; y < Probe::side; ++y) {
        const auto row = mode.row_address((2*y + 1) * mode.rows / (2 * Probe::side));
        for (unsigned x = 0; x < Probe::side; ++x) {
            const auto word = read.at(row + 4 * ((2*x + 1) * mode.row_words / (2 * Probe::side)));
            const auto rgb = mode.rgb32 ? word & 0xffffff : word;
            result.nonzero_words += rgb != 0;
            result.checksum = (result.checksum ^ rgb) * 16777619u;
        }
    }
    return result;
}

} // namespace dreamcast_framebuffer

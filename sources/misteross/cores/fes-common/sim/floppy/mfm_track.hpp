// SPDX-License-Identifier: GPL-3.0-or-later
// MFM tracks for the benches of floppy drives: written cell by cell, and turned into a
// slot of an image of raw tracks (fes.media.pc-floppy-tracks).
#pragma once
#include <cstdint>
#include <vector>

constexpr int REVOLUTION = 5675264;                            // in clocks of the drive
typedef std::vector<uint8_t> Bytes;

inline uint16_t crc(const Bytes &data) {
    uint16_t c = 0xffff;
    for (uint8_t v : data) { c ^= v << 8; for (int i = 0; i < 8; i++) c = c << 1 ^ (c & 0x8000 ? 0x1021 : 0); }
    return c;
}

// A track as its cells.
struct Cells {
    std::vector<uint8_t> cell;
    std::vector<bool> noise;
    std::vector<double> length;
    double speed = 1;
    void put(bool v) { cell.push_back(v); noise.push_back(false); length.push_back(speed); }
    void raw(uint16_t word) { for (int i = 15; i >= 0; i--) put(word >> i & 1); }
    void byte(uint8_t v) {
        for (int i = 7; i >= 0; i--) {
            const bool bit = v >> i & 1, last = !cell.empty() && cell.back();
            put(!bit && !last); put(bit);
        }
    }
    void bytes(uint8_t v, int n) { while (n--) byte(v); }
    void field(Bytes body, bool bad) {
        for (int i = 0; i < 3; i++) raw(0x4489);
        Bytes all{0xa1, 0xa1, 0xa1}; all.insert(all.end(), body.begin(), body.end());
        const uint16_t sum = crc(all) ^ (bad ? 0x0100 : 0);
        for (uint8_t v : body) byte(v);
        byte(sum >> 8); byte(sum);
    }
    std::vector<uint16_t> image() const {
        const int n = cell.size(), beats = (n + 111) / 112;
        std::vector<uint16_t> out(8192, 0);
        out[0] = 0x4641; out[1] = 0x5452; out[2] = beats; out[3] = n - 112 * (beats - 1);
        double total = 0, at = 0;
        for (double v : length) total += v;
        int before = 0;
        for (int b = 0; b < beats; b++) {
            bool weak_beat = false;
            for (int i = 0; i < 112 && b * 112 + i < n; i++) {
                const int k = b * 112 + i;
                at += length[k]; weak_beat |= noise[k];
                if (cell[k]) out[8 * (b + 1) + i / 16] |= 0x8000 >> i % 16;
            }
            const int end = b == beats - 1 ? REVOLUTION : int(at / total * REVOLUTION);
            out[8 * (b + 1) + 7] = weak_beat << 15 | (end - before);
            before = end;
        }
        return out;
    }
};

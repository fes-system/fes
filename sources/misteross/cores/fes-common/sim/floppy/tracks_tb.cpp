// SPDX-License-Identifier: GPL-3.0-or-later
// floppy_tracks against a model: random images of raw tracks, random head
// movements, and a memory that takes its time.
//   Vfloppy_tracks [--seed N] [--gaps]      --gaps: a machine clock faster than the drive's
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <map>
#include <memory>
#include <string>
#include <vector>
#include "Vfloppy_tracks.h"
#include "Vfloppy_tracks___024root.h"
#include "verilated.h"

constexpr int PLAY = 5;                                        // floppy_tracks's state
constexpr int REVOLUTION = 5675264, HOLE = 57344;
static uint64_t state;
static uint32_t random32() { state ^= state << 13; state ^= state >> 7; state ^= state << 17; return state >> 32; }
static int pick(int n) { return random32() % n; }

// A track as its image, and where every cell begins.
struct Track {
    std::vector<uint16_t> image;
    bool uneven = false;
    std::vector<bool> cell, noise;
    std::vector<int> begin;                                    // of the beats
    int beats = 0;
    // Clocks from the beat's start until cell n of it begins.
    int cell_at(int beat, int n, int &length) const {
        const int count = beat == beats - 1 ? cell.size() - 112 * beat : 112;
        const int clocks = begin[beat + 1] - begin[beat];
        const auto edge = [&](int k) { return (k * clocks + count - 1) / count; };
        length = edge(n + 1) - edge(n);
        return edge(n);
    }
};
static Track make(int cells, bool uneven, bool noisy) {
    Track t;
    t.uneven = uneven;
    t.beats = (cells + 111) / 112;
    t.image.assign(8192, 0);
    t.image[0] = 0x4641; t.image[1] = 0x5452; t.image[2] = t.beats; t.image[3] = cells - 112 * (t.beats - 1);
    // Up to 10 % faster and slower stretches, and the last beat takes the rest.
    std::vector<double> weight;
    double total = 0, speed = 1, at = 0;
    for (int b = 0; b < t.beats; b++) {
        if (uneven && !pick(60)) speed = 0.9 + pick(200) / 1000.0;
        weight.push_back(speed * (b == t.beats - 1 ? t.image[3] : 112)); total += weight.back();
    }
    t.begin.push_back(0);
    for (int b = 0; b < t.beats; b++) {
        at += weight[b];
        t.begin.push_back(b == t.beats - 1 ? REVOLUTION : int(at / total * REVOLUTION));
    }
    int zeros = 0; bool last = false;
    for (int b = 0; b < t.beats; b++) {
        const bool silent = noisy && !pick(40);
        for (int i = 0; i < 112 && int(t.cell.size()) < cells; i++) {
            const bool one = !silent && !last && (zeros == 3 || pick(2));
            zeros = one ? 0 : zeros + 1; last = one;
            t.cell.push_back(one); t.noise.push_back(silent);
            if (one) t.image[8 * (b + 1) + i / 16] |= 0x8000 >> i % 16;
        }
        t.image[8 * (b + 1) + 7] = silent << 15 | (t.begin[b + 1] - t.begin[b]);
    }
    return t;
}

int main(int argc, char **argv) {
    int seed = 1;
    bool gaps = false;
    for (int i = 1; i < argc; i++)
        if (!strcmp(argv[i], "--seed") && i + 1 < argc) seed = atoi(argv[++i]);
        else if (!strcmp(argv[i], "--gaps")) gaps = true;
    state = 0x9e3779b97f4a7c15ull * seed;
    auto top = std::make_unique<Vfloppy_tracks>();
    std::map<int, Track> disk;
    const int shapes[] = {101344, 99000, 105700, 111000, 112 * 900, 112 * 900 + 1};
    for (int i = 0; i < 6; i++) disk[i * 33] = make(shapes[i], i % 2, i > 1);
    disk[7].image.assign(8192, 0);                             // no data at all

    long clock = 0, angle = 0, hits = 0, noise_pulses = 0, noise_cells = 0, checked = 0;
    int wait = -1, errors = 0, silent = 0, longest = 0, slow = 40;
    long place = -1;                                           // of the cells in the track, in clocks
    int beat = 0, track = 0;
    bool steady = false;                                       // the head stays and the memory is fast enough
    const auto fail = [&](const char *what) { if (errors++ < 10) printf("clock %ld: %s\n", clock, what); };
    const auto memory = [&] {
        const bool ask = top->mem_req;
        if (ask && wait < 0) wait = pick(slow);
        top->mem_ack = ask && wait == 0; top->mem_rdata = random32();
        if (top->mem_ack) {
            const auto from = disk.find(top->mem_addr >> 13);
            if (from != disk.end()) top->mem_rdata = from->second.image[top->mem_addr & 8191];
            else top->mem_rdata = 0;
        }
        if (wait >= 0) wait--;
    };
    const auto step = [&] {
        top->clk = 0; top->eval();
        const bool index = top->index, pulse = top->pulse;
        // Clocks that aren't the drive's change nothing but the memory port.
        for (int i = gaps ? pick(3) : 0; i; i--) {
            top->ce = 0; memory(); top->eval(); top->clk = 1; top->eval(); top->clk = 0; top->eval();
            if (top->index != index || top->pulse != pulse) fail("the drive moves without its clock");
        }
        top->ce = 1;
        if (top->turning && index != (angle < HOLE)) fail("the index hole is in the wrong place");
        const auto it = disk.find(top->track);
        if (top->turning && top->listening && it != disk.end() && it->second.beats) {
            const Track &t = it->second;
            const auto &core = *top->rootp;
            // The cells come in at the start of a beat and pass without a break from there.
            const bool plays = core.floppy_tracks__DOT__state == PLAY && track == core.floppy_tracks__DOT__track_q;
            if (plays && place < 0) {
                beat = (core.floppy_tracks__DOT__beat + t.beats - 1) % t.beats;
                place = t.begin[beat];
                // The place comes from counting beats, so it is off by what the beats differ.
                const long off = (angle - place + REVOLUTION + REVOLUTION / 2) % REVOLUTION - REVOLUTION / 2;
                if (labs(off) > (t.uneven ? REVOLUTION / 30 : 6500)) fail("the wrong place on the track");
            }
            if (!plays) {
                if (place >= 0 && steady) fail("the track breaks off");
                place = -1; if (pulse) fail("a pulse before the track comes in");
                longest = std::max(longest, ++silent);
                goto edge;
            }
            silent = 0;
            if (place == REVOLUTION) place = beat = 0;
            if (place == t.begin[beat + 1]) beat++;
            const int count = beat == t.beats - 1 ? t.cell.size() - 112 * beat : 112, in = place - t.begin[beat];
            int n = long(in) * count / (t.begin[beat + 1] - t.begin[beat]), length, first;
            while (n + 1 < count && t.cell_at(beat, n + 1, length) <= in) n++;
            while (n && t.cell_at(beat, n, length) > in) n--;
            first = t.cell_at(beat, n, length);
            const size_t cell = 112 * size_t(beat) + n;
            const bool expect = t.cell[cell] && in - first >= 24 && in - first < 32;
            if (t.noise[cell]) { noise_cells += in == first; noise_pulses += pulse && in - first == 24; }
            else {
                checked++; hits += pulse;
                if (pulse != expect && !(cell && t.noise[cell - 1])) fail(pulse ? "a pulse that is not on the disk" : "a pulse is missing");
            }
            place++;
        } else if (pulse) fail("a pulse from nothing");
    edge:
        memory();
        const bool turning = top->turning && !top->rst;
        top->eval(); top->clk = 1; top->eval();
        if (turning) angle = angle == REVOLUTION - 1 ? 0 : angle + 1;
        clock++;
    };
    top->rst = 1; top->turning = 0; top->listening = 1; top->track = 0; top->mem_ack = 0;
    for (int i = 0; i < 10; i++) step();
    top->rst = 0;
    std::vector<int> tracks;
    for (auto &t : disk) tracks.push_back(t.first);
    const auto run = [&](int to, long clocks) {
        silent = 0; if (to != track || !top->turning) place = -1;
        top->track = track = to; top->turning = 1;
        for (long i = 0; i < clocks; i++) step();
    };
    // Each track for more than a turn, then jumps, also while the last one is still coming in.
    for (int t : tracks) {
        steady = true; run(t, REVOLUTION + 100000); steady = false;
        if (disk[t].beats && place < 0) fail("a track that doesn't come in");
    }
    for (int i = 0; i < 400; i++) run(tracks[pick(tracks.size())], pick(3) ? pick(30000) : pick(400));
    // The motor stops, and the disk is where it was when it starts again.
    for (int i = 0; i < 20; i++) {
        top->turning = 0; for (int k = pick(3000); k >= 0; k--) step();
        run(tracks[pick(tracks.size())], 20000);
    }
    // While nothing listens the disk turns without a read of the memory.
    for (int i = 0; i < 20; i++) {
        top->listening = 0;
        for (int k = 0; k < 100; k++) step();              // a read that has begun still ends
        for (int k = pick(30000); k >= 0; k--) {
            place = -1; silent = 0; step();
            if (top->mem_req) fail("a read while nothing listens");
        }
        top->listening = 1; run(tracks[pick(tracks.size())], 20000);
    }
    if (noise_pulses * 6 < noise_cells || noise_pulses * 2 > noise_cells) fail("noise does not sound like noise");
    // A memory that is far too slow loses beats but not the place.
    const int waited = longest;
    slow = 3000;
    for (int i = 0; i < 20; i++) run(tracks[0], 100000);
    longest = waited;
    slow = 40;
    run(tracks[1], 100); run(tracks[0], 300000);
    printf("seed %d: %ld clocks checked, %ld pulses, %ld in %ld cells of noise, longest wait for a new track %d clocks: %s\n",
           seed, checked, hits / 8, noise_pulses, noise_cells, longest, errors ? "FAILED" : "ok");
    top->final();
    return errors != 0;
}

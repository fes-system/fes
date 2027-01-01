// SPDX-License-Identifier: GPL-3.0-or-later
// The reading half of a floppy controller over a drive: sectors of every size with good
// and bad checksums, marks, speeds and noise, all read back from images of raw tracks.
//   Vfloppy_read_top [--seed N]
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <map>
#include <memory>
#include <vector>
#include "Vfloppy_read_top.h"
#include "verilated.h"

constexpr int REVOLUTION = 5675264;                            // in clocks of the drive
constexpr double TURN = 52222222 * 0.2;                        // in clocks of the machine
enum { ID, FIND, SECTOR, TRACK };
typedef std::vector<uint8_t> Bytes;
static uint64_t state;
static uint32_t random32() { state ^= state << 13; state ^= state >> 7; state ^= state << 17; return state >> 32; }
static int pick(int n) { return random32() % n; }

static uint16_t crc(const Bytes &data) {
    uint16_t c = 0xffff;
    for (uint8_t v : data) { c ^= v << 8; for (int i = 0; i < 8; i++) c = c << 1 ^ (c & 0x8000 ? 0x1021 : 0); }
    return c;
}

struct Sector {
    uint8_t c, h, r, n, mark = 0xfb;
    bool bad_id = false, bad_data = false, weak = false;
    Bytes data;
};
// A track as its cells.
struct Cells {
    std::vector<uint8_t> cell;
    std::vector<bool> noise;
    std::vector<double> length;
    double speed = 1;
    bool weak = false;
    void put(bool v) { cell.push_back(v && !weak); noise.push_back(weak); length.push_back(speed); }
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
struct Track {
    std::vector<Sector> sectors;
    std::vector<uint16_t> image;
    Bytes head;                                                // the first bytes after the index hole
};
// speed: how much faster and slower parts of the track are, in percent.
static Track make(std::vector<Sector> sectors, int percent) {
    Track t; Cells c;
    const auto speed = [&] { c.speed = percent ? 1 + (pick(2 * percent + 1) - percent) / 100.0 : 1; };
    c.bytes(0x4e, 30);
    for (Sector &s : sectors) {
        speed();
        c.bytes(0, 12); c.field({0xfe, s.c, s.h, s.r, s.n}, s.bad_id);
        c.bytes(0x4e, 22); c.bytes(0, 12);
        Bytes body{s.mark};
        for (int i = 0; i < 128 << (s.n & 3); i++) s.data.push_back(random32());
        body.insert(body.end(), s.data.begin(), s.data.end());
        const size_t from = c.cell.size();
        c.field(body, s.bad_data);
        if (s.weak) for (size_t i = from + 16 * 104; i < from + 16 * 120; i++) { c.cell[i] = 0; c.noise[i] = true; }
        c.bytes(0x4e, 30);
    }
    c.speed = 1;
    if (c.cell.size() > 104000) { printf("a track of %zu cells\n", c.cell.size()); exit(2); }
    while (c.cell.size() < 99000) c.byte(0x4e);
    t.sectors = sectors; t.image = c.image();
    return t;
}

int main(int argc, char **argv) {
    int seed = 1;
    for (int i = 1; i < argc; i++) if (!strcmp(argv[i], "--seed") && i + 1 < argc) seed = atoi(argv[++i]);
    state = 0x9e3779b97f4a7c15ull * seed;
    auto top = std::make_unique<Vfloppy_read_top>();
    std::map<int, Track> disk;
    const auto list = [&](int n, int size, int c) {
        std::vector<Sector> s;
        for (int i = 0; i < n; i++) { Sector x; x.c = c; x.h = 0; x.r = i + 1; x.n = size; s.push_back(x); }
        return s;
    };
    disk[0] = make(list(9, 2, 0), 0);
    disk[2] = make(list(10, 2, 1), 2);
    disk[4] = make(list(5, 3, 2), 5);
    disk[6] = make(list(16, 1, 3), 3);
    auto odd = list(9, 2, 4);                                  // a protected track
    odd[1].bad_data = true; odd[2].mark = 0xf8; odd[3].bad_id = true; odd[4].weak = true; odd[4].bad_data = true;
    odd[5].r = 247; odd[6].n = 0; odd[7].c = 77;
    disk[8] = make(odd, 4);

    long clock = 0;
    int wait = -1, errors = 0, reads = 0;
    const auto fail = [&](const char *what, int a = 0, int b = 0) { if (errors++ < 20) printf("clock %ld: %s (%d, %d)\n", clock, what, a, b); };
    const auto step = [&] {
        top->clk = 0; top->eval();
        if (top->mem_req && wait < 0) wait = pick(200);
        top->mem_ack = top->mem_req && wait == 0;
        const auto from = disk.find(top->mem_addr >> 13);
        top->mem_rdata = from == disk.end() ? 0 : from->second.image[top->mem_addr & 8191];
        if (wait >= 0) wait--;
        top->eval(); top->clk = 1; top->eval(); clock++;
    };
    struct Result { Bytes bytes; bool done = false; long clocks; };
    const auto run = [&](int op, int c, int r, double turns) {
        Result out; const long from = clock;
        top->op = op; top->want_c = c; top->want_r = r; top->start = 1; step(); top->start = 0;
        while (!out.done && clock - from < TURN * turns) {
            step();
            if (top->byte_valid) out.bytes.push_back(top->byte_data);
            out.done = top->done;
        }
        if (!out.done) fail("an operation that doesn't end", op, r);
        else if (top->busy) fail("busy after the end", op, r);
        out.clocks = clock - from;
        return out;
    };
    top->rst = 1; top->turning = 1; top->listening = 1; top->track = 0; top->start = 0; top->cancel = 0;
    for (int i = 0; i < 10; i++) step();
    top->rst = 0;
    for (auto &[n, t] : disk) {
        top->track = n;
        const int c = n / 2;
        for (const Sector &s : t.sectors) {
            const bool found = s.c == c && !s.bad_id;
            const Result got = run(SECTOR, c, s.r, 5.1); reads++;
            if (top->not_found == found) fail("found", n, s.r);
            if (top->crc_error != (s.c == c && (s.bad_id || s.bad_data))) fail("crc_error", n, s.r);
            if (!found) { if (!got.bytes.empty()) fail("bytes of a sector that isn't there", n, s.r); continue; }
            if (top->deleted != (s.mark == 0xf8)) fail("deleted", n, s.r);
            if (top->id_r != s.r || top->id_n != s.n) fail("the ID", n, s.r);
            if (s.weak) {
                const Result again = run(SECTOR, c, s.r, 2);
                if (again.bytes == got.bytes) fail("weak bytes that stay the same", n, s.r);
                if (Bytes(got.bytes.begin(), got.bytes.begin() + 90) != Bytes(s.data.begin(), s.data.begin() + 90)) fail("the data before weak bytes", n, s.r);
            } else if (got.bytes != s.data) fail("the data", n, s.r);
        }
        // The IDs come one after the other, from wherever the head is.
        int at = -1, wrong = 0;
        for (size_t i = 0; i < t.sectors.size() + 3; i++) {
            const Result got = run(ID, 0, 0, 1.1);
            if (got.bytes.size() != 6) { fail("an ID of another length", n, got.bytes.size()); break; }
            const auto is = [&](int k) { const Sector &s = t.sectors[k]; return got.bytes[0] == s.c && got.bytes[2] == s.r && got.bytes[3] == s.n; };
            if (at < 0) { for (at = 0; at < int(t.sectors.size()) && !is(at);) at++; }
            else at = (at + 1) % t.sectors.size();
            if (at >= int(t.sectors.size()) || !is(at)) { wrong++; break; }
            if (top->crc_error != t.sectors[at].bad_id) fail("the checksum of an ID", n, at);
        }
        if (wrong) fail("IDs out of order", n);
        run(FIND, c, 0, 1.1); if (top->not_found) fail("a cylinder that is not found", n);
        run(FIND, c + 1, 0, 5.1); if (!top->not_found) fail("a cylinder that is found", n);
        // The whole track has every ID field, and about as many bytes as it has cells for. Data
        // can look like a sync mark half a cell away, and a WD1772 falls for that too. So
        // the data isn't compared, and a few more bytes come.
        const Result all = run(TRACK, 0, 0, 2.1);
        const int cells = 112 * (t.image[2] - 1) + t.image[3], length = all.bytes.size();
        if (length < cells / 16 - 2 || length > cells / 16 + 100) fail("the length of a track", length, cells / 16);
        size_t from = 0;
        for (const Sector &s : t.sectors) {
            const Bytes want{0xa1, 0xa1, 0xfe, s.c, s.h, s.r, s.n};
            bool there = false;
            for (; from + want.size() <= all.bytes.size() && !(there = !memcmp(&all.bytes[from], want.data(), want.size())); from++) {}
            if (!there) { fail("a sector that the whole track doesn't have", n, s.r); break; }
        }
    }
    // An empty track, a stopped disk and an abort.
    top->track = 20; run(SECTOR, 10, 1, 5.1); if (!top->not_found) fail("a sector on an empty track");
    top->track = 0; top->op = SECTOR; top->want_c = 0; top->want_r = 3; top->start = 1; step(); top->start = 0;
    for (int i = 0; i < 3000000; i++) step();
    top->cancel = 1; step(); top->cancel = 0;
    for (int i = 0; i < 1000000; i++) { step(); if (top->busy || top->done || top->byte_valid) { fail("life after an abort"); break; } }
    run(SECTOR, 0, 3, 1.3); if (top->not_found || top->crc_error) fail("a sector after an abort");
    printf("seed %d: %d sectors read: %s\n", seed, reads, errors ? "FAILED" : "ok");
    top->final();
    return errors != 0;
}

// SPDX-License-Identifier: GPL-3.0-or-later
// cdi_fmv_parse against streams this bench writes from ISO 11172-2's syntax
// (2.4.2) and code tables (annex B), knowing as it writes them every record,
// coefficient and matrix the parser should give: sequences with loaded and
// default matrices, pictures of each type with every f_code and full-pel
// vectors, slices that start anywhere and leave rows out, skipped runs in P
// and B pictures, address escapes and stuffing, every code of every table,
// escaped coefficients short and long, extra zero bytes before start codes,
// user data, and the choices in the parser's header (broken codes, a
// coefficient past the 64th, pictures without references or of type D, a
// sequence too big). The far side, cdi_fmv_recon, is played by the bench,
// taking records and coefficients when it is free, with random delays.
//
// Prints PASS <name> or FAIL <name>: <detail> per check; exits 1 on a failure.
#include "Vcdi_fmv_parse.h"
#include "verilated.h"

#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <deque>
#include <set>
#include <iterator>
#include <string>
#include <vector>

namespace {

int failures = 0;
void check(const std::string &name, bool ok, const std::string &detail = "") {
    if (ok) std::printf("PASS %s\n", name.c_str());
    else { std::printf("FAIL %s: %s\n", name.c_str(), detail.c_str()); ++failures; }
}

uint32_t noise = 1180;
uint32_t rnd() { noise = noise * 1664525u + 1013904223u; return noise >> 8; }
int range(int lo, int hi) { return lo + int(rnd() % uint32_t(hi - lo + 1)); }
bool chance(int n) { return rnd() % uint32_t(n) == 0; }

// Annex B: bit strings and what they stand for. B.2 types: quant 16, forward 8, backward 4, pattern 2,
// intra 1. B.1: 34 stuffing, 35 escape. B.5c: run * 256 + level, -1 end of block, -2 escape.
struct Code { const char *bits; int value; };
const Code T_MBA[] = {{"1", 1}, {"011", 2}, {"010", 3}, {"0011", 4}, {"0010", 5}, {"00011", 6}, {"00010", 7},
        {"0000111", 8}, {"0000110", 9}, {"00001011", 10}, {"00001010", 11}, {"00001001", 12}, {"00001000", 13},
        {"00000111", 14}, {"00000110", 15}, {"0000010111", 16}, {"0000010110", 17}, {"0000010101", 18},
        {"0000010100", 19}, {"0000010011", 20}, {"0000010010", 21}, {"00000100011", 22}, {"00000100010", 23},
        {"00000100001", 24}, {"00000100000", 25}, {"00000011111", 26}, {"00000011110", 27}, {"00000011101", 28},
        {"00000011100", 29}, {"00000011011", 30}, {"00000011010", 31}, {"00000011001", 32}, {"00000011000", 33},
        {"00000001111", 34}, {"00000001000", 35}};
const Code T_TYPE_I[] = {{"1", 1}, {"01", 17}};
const Code T_TYPE_P[] = {{"1", 10}, {"01", 2}, {"001", 8}, {"00011", 1}, {"00010", 26}, {"00001", 18}, {"000001", 17}};
const Code T_TYPE_B[] = {{"10", 12}, {"11", 14}, {"010", 4}, {"011", 6}, {"0010", 8}, {"0011", 10},
        {"00011", 1}, {"00010", 30}, {"000011", 26}, {"000010", 22}, {"000001", 17}};
const Code T_CBP[] = {{"111", 60}, {"1101", 4}, {"1100", 8}, {"1011", 16}, {"1010", 32}, {"10011", 12}, {"10010", 48},
        {"10001", 20}, {"10000", 40}, {"01111", 28}, {"01110", 44}, {"01101", 52}, {"01100", 56}, {"01011", 1},
        {"01010", 61}, {"01001", 2}, {"01000", 62}, {"001111", 24}, {"001110", 36}, {"001101", 3}, {"001100", 63},
        {"0010111", 5}, {"0010110", 9}, {"0010101", 17}, {"0010100", 33}, {"0010011", 6}, {"0010010", 10},
        {"0010001", 18}, {"0010000", 34}, {"00011111", 7}, {"00011110", 11}, {"00011101", 19}, {"00011100", 35},
        {"00011011", 13}, {"00011010", 49}, {"00011001", 21}, {"00011000", 41}, {"00010111", 14}, {"00010110", 50},
        {"00010101", 22}, {"00010100", 42}, {"00010011", 15}, {"00010010", 51}, {"00010001", 23}, {"00010000", 43},
        {"00001111", 25}, {"00001110", 37}, {"00001101", 26}, {"00001100", 38}, {"00001011", 29}, {"00001010", 45},
        {"00001001", 53}, {"00001000", 57}, {"00000111", 30}, {"00000110", 46}, {"00000101", 54}, {"00000100", 58},
        {"000000111", 31}, {"000000110", 47}, {"000000101", 55}, {"000000100", 59}, {"000000011", 27}, {"000000010", 39}};
const Code T_MOTION[] = {{"1", 0}, {"010", 1}, {"011", -1}, {"0010", 2}, {"0011", -2}, {"00010", 3}, {"00011", -3},
        {"0000110", 4}, {"0000111", -4}, {"00001010", 5}, {"00001011", -5}, {"00001000", 6}, {"00001001", -6},
        {"00000110", 7}, {"00000111", -7}, {"0000010110", 8}, {"0000010111", -8}, {"0000010100", 9}, {"0000010101", -9},
        {"0000010010", 10}, {"0000010011", -10}, {"00000100010", 11}, {"00000100011", -11}, {"00000100000", 12},
        {"00000100001", -12}, {"00000011110", 13}, {"00000011111", -13}, {"00000011100", 14}, {"00000011101", -14},
        {"00000011010", 15}, {"00000011011", -15}, {"00000011000", 16}, {"00000011001", -16}};
const Code T_DC_LUMA[] = {{"100", 0}, {"00", 1}, {"01", 2}, {"101", 3}, {"110", 4}, {"1110", 5}, {"11110", 6}, {"111110", 7}, {"1111110", 8}};
const Code T_DC_CHROMA[] = {{"00", 0}, {"01", 1}, {"10", 2}, {"110", 3}, {"1110", 4}, {"11110", 5}, {"111110", 6}, {"1111110", 7}, {"11111110", 8}};
const Code T_COEF[] = {{"10", -1}, {"11", 1}, {"011", 257}, {"0100", 2}, {"0101", 513},
        {"00101", 3}, {"00111", 769}, {"00110", 1025}, {"000110", 258}, {"000111", 1281},
        {"000101", 1537}, {"000100", 1793}, {"0000110", 4}, {"0000100", 514}, {"0000111", 2049},
        {"0000101", 2305}, {"000001", -2},
        {"00100110", 5}, {"00100001", 6}, {"00100101", 259}, {"00100100", 770},
        {"00100111", 2561}, {"00100011", 2817}, {"00100010", 3073}, {"00100000", 3329},
        {"0000001010", 7}, {"0000001100", 260}, {"0000001011", 515}, {"0000001111", 1026},
        {"0000001001", 1282}, {"0000001110", 3585}, {"0000001101", 3841}, {"0000001000", 4097},
        {"000000011101", 8}, {"000000011000", 9}, {"000000010011", 10}, {"000000010000", 11},
        {"000000011011", 261}, {"000000010100", 516}, {"000000011100", 771}, {"000000010010", 1027},
        {"000000011110", 1538}, {"000000010101", 1794}, {"000000010001", 2050}, {"000000011111", 4353},
        {"000000011010", 4609}, {"000000011001", 4865}, {"000000010111", 5121}, {"000000010110", 5377},
        {"0000000011010", 12}, {"0000000011001", 13}, {"0000000011000", 14}, {"0000000010111", 15},
        {"0000000010110", 262}, {"0000000010101", 263}, {"0000000010100", 517}, {"0000000010011", 772},
        {"0000000010010", 1283}, {"0000000010001", 2306}, {"0000000010000", 2562}, {"0000000011111", 5633},
        {"0000000011110", 5889}, {"0000000011101", 6145}, {"0000000011100", 6401}, {"0000000011011", 6657},
        {"00000000011111", 16}, {"00000000011110", 17}, {"00000000011101", 18}, {"00000000011100", 19},
        {"00000000011011", 20}, {"00000000011010", 21}, {"00000000011001", 22}, {"00000000011000", 23},
        {"00000000010111", 24}, {"00000000010110", 25}, {"00000000010101", 26}, {"00000000010100", 27},
        {"00000000010011", 28}, {"00000000010010", 29}, {"00000000010001", 30}, {"00000000010000", 31},
        {"000000000011000", 32}, {"000000000010111", 33}, {"000000000010110", 34}, {"000000000010101", 35},
        {"000000000010100", 36}, {"000000000010011", 37}, {"000000000010010", 38}, {"000000000010001", 39},
        {"000000000010000", 40}, {"000000000011111", 264}, {"000000000011110", 265}, {"000000000011101", 266},
        {"000000000011100", 267}, {"000000000011011", 268}, {"000000000011010", 269}, {"000000000011001", 270},
        {"0000000000010011", 271}, {"0000000000010010", 272}, {"0000000000010001", 273}, {"0000000000010000", 274},
        {"0000000000010100", 1539}, {"0000000000011010", 2818}, {"0000000000011001", 3074}, {"0000000000011000", 3330},
        {"0000000000010111", 3586}, {"0000000000010110", 3842}, {"0000000000010101", 4098}, {"0000000000011111", 6913},
        {"0000000000011110", 7169}, {"0000000000011101", 7425}, {"0000000000011100", 7681}, {"0000000000011011", 7937}};
std::set<const char *> used;               // every code written
template <size_t N> const char *code_of(const Code (&t)[N], int v) {
    for (const Code &c : t) if (c.value == v) { used.insert(c.bits); return c.bits; }
    std::printf("bench: no code for %d\n", v); std::exit(2);
}
template <size_t N> int pick(const Code (&t)[N]) { return t[rnd() % N].value; }

const int ZIGZAG[64] = {0, 1, 8, 16, 9, 2, 3, 10, 17, 24, 32, 25, 18, 11, 4, 5, 12, 19, 26, 33, 40, 48, 41, 34, 27, 20, 13, 6, 7, 14, 21, 28,
                        35, 42, 49, 56, 57, 50, 43, 36, 29, 22, 15, 23, 30, 37, 44, 51, 58, 59, 52, 45, 38, 31, 39, 46, 53, 60, 61, 54, 47, 55, 62, 63};
const int DEFAULT_INTRA[64] = {8, 16, 19, 22, 26, 27, 29, 34, 16, 16, 22, 24, 27, 29, 34, 37, 19, 22, 26, 27, 29, 34, 34, 38,
                               22, 22, 26, 27, 29, 34, 37, 40, 22, 26, 27, 29, 32, 35, 40, 48, 26, 27, 29, 32, 35, 40, 48, 58,
                               26, 27, 29, 34, 38, 46, 56, 69, 27, 29, 35, 38, 46, 56, 69, 83};

struct Writer {
    std::vector<uint8_t> out; uint32_t acc = 0; int n = 0;
    void put(uint32_t v, int bits) { for (int k = bits - 1; k >= 0; --k) { acc = acc << 1 | ((v >> k) & 1); if (++n == 8) { out.push_back(uint8_t(acc)); acc = 0; n = 0; } } }
    void put(const char *bits) { for (; *bits; ++bits) put(*bits == '1', 1); }
    void start(uint8_t code) {
        if (n) put(0, 8 - n);                               // next_start_code: zero bits to the byte
        for (int k = chance(3) ? range(1, 3) : 0; k; --k) out.push_back(0);   // and zero bytes
        out.push_back(0); out.push_back(0); out.push_back(1); out.push_back(code);
    }
};

// What the parser should give.
struct Coef { int index, level; bool dc, last, abandon; };
struct Rec {
    int x, y; bool blank, intra, fwd, bwd; int fx, fy, bx, by, qscale, pattern;
    std::vector<Coef> coefs;
};
struct Event {             // in order: 'q' a matrix write, 'p' a picture asked, 'r' a record, 'd' a picture done
    char kind; int a = 0, b = 0, c = 0; Rec rec{};
};
std::string show(const Event &e) {
    char s[256];
    if (e.kind == 'r') std::snprintf(s, sizeof s, "record x %d y %d blank %d intra %d f %d b %d v %d,%d %d,%d q %d pattern %d coefs %zu",
                                    e.rec.x, e.rec.y, e.rec.blank, e.rec.intra, e.rec.fwd, e.rec.bwd, e.rec.fx, e.rec.fy, e.rec.bx, e.rec.by, e.rec.qscale, e.rec.pattern, e.rec.coefs.size());
    else std::snprintf(s, sizeof s, "%c %d %d %d", e.kind, e.a, e.b, e.c);
    return s;
}
bool same(const Event &a, const Event &b) {
    if (a.kind != b.kind) return false;
    if (a.kind != 'r') return a.a == b.a && a.b == b.b && a.c == b.c;
    const Rec &p = a.rec, &q = b.rec;
    if (p.x != q.x || p.y != q.y || p.blank != q.blank) return false;
    if (p.blank) return true;
    if (p.intra != q.intra || p.pattern != q.pattern || p.qscale != q.qscale) return false;
    if (!p.intra && (p.fwd != q.fwd || p.bwd != q.bwd)) return false;
    if (!p.intra && p.fwd && (p.fx != q.fx || p.fy != q.fy)) return false;
    if (!p.intra && p.bwd && (p.bx != q.bx || p.by != q.by)) return false;
    if (p.coefs.size() != q.coefs.size()) return false;
    for (size_t i = 0; i < p.coefs.size(); ++i) {
        const Coef &c = p.coefs[i], &d = q.coefs[i];
        if (c.last != d.last || c.abandon != d.abandon) return false;
        if (c.abandon && i + 1 == p.coefs.size() && c.index == 0 && c.level == 0 && !c.dc) continue;
        if (c.index != d.index || c.level != d.level || c.dc != d.dc) return false;
    }
    return true;
}

// ---- The writer of streams ----------------------------------------------
struct Stream {
    Writer w;
    std::vector<Event> want;
    std::vector<int> refs_ok;                 // the answer to each picture's pic_valid
    int mbw = 0, mbh = 0; bool have_seq = false;
    long codes_mba = 0, escapes = 0, long_escapes = 0, skips = 0, broken = 0, blanks = 0, fullpel = 0;
    long bad[8] = {};                         // 1 increment, 2 skipped past the end, 3 type, 4 motion, 5 pattern, 6 DC size, 7 slice row
    long noseq = 0, mba_escapes = 0, stuffing = 0, loaded = 0, d_pictures = 0, f_zero = 0, no_refs = 0, too_big = 0;

    void sequence(int width, int height) {
        w.start(0xB3);
        w.put(uint32_t(width), 12); w.put(uint32_t(height), 12);
        w.put(uint32_t(range(1, 15)), 4); w.put(uint32_t(range(1, 8)), 4); w.put(rnd() & 0x3ffff, 18); w.put(1, 1);
        w.put(rnd() & 0x3ff, 10); w.put(0, 1);
        for (int m = 0; m < 2; ++m) {
            const bool load = chance(2);
            w.put(load, 1); loaded += load;
            int q[64];
            for (int i = 0; i < 64; ++i) q[ZIGZAG[i]] = load ? range(1, 255) : m ? 16 : DEFAULT_INTRA[ZIGZAG[i]];
            if (load) for (int i = 0; i < 64; ++i) w.put(uint32_t(q[ZIGZAG[i]]), 8);
            // Loaded, they come in the stream's (zigzag) order; the defaults in natural order.
            for (int i = 0; i < 64; ++i) { const int n = load ? ZIGZAG[i] : i; want.push_back({'q', m == 0, n, q[n]}); }
        }
        mbw = (width + 15) / 16; mbh = (height + 15) / 16;
        have_seq = width && height && width <= 496 && height <= 496;
        too_big += !have_seq;
    }

    // One motion vector component (2.4.2.7, 2.4.4.2), written and predicted.
    void vector(int f_code, int &pred) {
        const int f = 1 << (f_code - 1);
        const int code = range(-16, 16);
        w.put(code_of(T_MOTION, code));
        int delta = code;
        if (f != 1 && code) {
            const int r = range(0, f - 1);
            w.put(uint32_t(r), f_code - 1);
            delta = ((std::abs(code) - 1) * f + r + 1) * (code < 0 ? -1 : 1);
        }
        int v = pred + delta;
        if (v < -16 * f) v += 32 * f;
        if (v > 16 * f - 1) v -= 32 * f;
        pred = v;
    }

    // A block's coefficients (2.4.2.8); false if the bench broke it.
    bool block(Rec &r, int b, bool intra, int dc[3], bool bad_dc) {
        int pos = 0;
        if (intra && bad_dc) {                                  // broken: no such DC size
            w.put(b < 4 ? "1111111" : "11111111"); w.put(1, 1); ++bad[6];
            if (r.coefs.empty() || r.coefs.back().last) r.coefs.push_back({0, 0, false, true, true});
            else { r.coefs.back().last = true; r.coefs.back().abandon = true; }
            return false;
        }
        if (intra) {
            const int c = b < 4 ? 0 : b - 3, size = range(0, 8);
            w.put(c ? code_of(T_DC_CHROMA, size) : code_of(T_DC_LUMA, size));
            int diff = 0;
            if (size) {
                const int mag = range(1 << (size - 1), (1 << size) - 1);
                diff = chance(2) ? mag : -mag;
                w.put(uint32_t(diff > 0 ? diff : diff + (1 << size) - 1), size);
            }
            dc[c] += diff * 8;
            r.coefs.push_back({0, dc[c] < -2048 ? -2048 : dc[c] > 2047 ? 2047 : dc[c], true, false, false});
            pos = 1;
        }
        const int count = range(intra ? 0 : 1, 14);
        for (int k = 0; k < count; ++k) {
            if (chance(400)) {                                  // broken: no such code
                w.put("0000000000000001"); ++broken;
                if (r.coefs.empty() || r.coefs.back().last) r.coefs.push_back({0, 0, false, true, true});
                else { r.coefs.back().last = true; r.coefs.back().abandon = true; }
                return false;
            }
            // Choose the coefficient, then write it: one that would go past the 64th ends the block
            // instead, but now and then is written to break it.
            const bool first = !intra && k == 0;
            int form, run, level;
            if (first && chance(2)) { form = 0; run = 0; level = chance(2) ? 1 : -1; }
            else if (chance(4)) {
                form = 1; run = chance(10) ? range(0, 63) : range(0, 8); level = chance(3) ? range(-255, 255) : range(-127, 127);
                if (!level) level = 1;
            } else {
                int v; do v = pick(T_COEF); while (v < 0 || (first && v == 1));   // (0, 1) first is the "1s" form
                form = 2; run = v >> 8; level = v & 0xff;
                if (chance(2)) level = -level;
            }
            if (pos + run > 63 && !chance(15)) break;
            if (form == 0) { w.put(1, 1); w.put(level < 0, 1); }
            else if (form == 1) {
                w.put("000001"); w.put(uint32_t(run), 6);
                if (level >= 128) { w.put(0, 8); w.put(uint32_t(level), 8); ++long_escapes; }
                else if (level <= -128) { w.put(128, 8); w.put(uint32_t(level + 256), 8); ++long_escapes; }
                else w.put(uint32_t(level & 0xff), 8);
                ++escapes;
            } else { w.put(code_of(T_COEF, run << 8 | std::abs(level))); w.put(level < 0, 1); }
            if (pos + run > 63) {                               // past the 64th: the parser gives up here
                ++broken;
                if (r.coefs.empty() || r.coefs.back().last) r.coefs.push_back({0, 0, false, true, true});
                else { r.coefs.back().last = true; r.coefs.back().abandon = true; }
                return false;
            }
            r.coefs.push_back({pos + run, level, false, false, false});
            pos += run + 1;
        }
        w.put("10");
        r.coefs.back().last = true;
        return true;
    }

    void picture(int type) {
        const int tref = range(0, 1023);
        const int ok = chance(25) ? 0 : 1;
        w.start(0x00);
        w.put(uint32_t(tref), 10); w.put(uint32_t(type), 3); w.put(rnd() & 0xffff, 16);
        int ff = 0, fb = 0; bool full_f = false, full_b = false;
        if (type == 2 || type == 3) { full_f = chance(4); ff = chance(40) ? 0 : range(1, 7); w.put(full_f, 1); w.put(uint32_t(ff), 3); }
        if (type == 3) { full_b = chance(4); fb = chance(40) ? 0 : range(1, 7); w.put(full_b, 1); w.put(uint32_t(fb), 3); }
        if (type == 4) w.put(0, 1);
        if (chance(5)) { w.put(1, 1); w.put(rnd() & 0xff, 8); }   // extra_information_picture
        w.put(0, 1);
        if (chance(4)) { w.start(0xB2); for (int k = range(1, 9); k; --k) w.put(uint32_t(range(2, 255)), 8); }
        if (!have_seq) {                                    // shown, with nothing to decode it in
            want.push_back({'p', type, tref, 1}); refs_ok.push_back(ok); ++noseq;
            if (chance(2)) { w.start(0x01); w.put(rnd(), 24); }
            want.push_back({'d', 0});
            return;
        }
        want.push_back({'p', type, tref, 0});
        refs_ok.push_back(ok);
        const bool decoded = (type == 1 || ((type == 2 || type == 3) && ff && (type == 2 || fb) && ok));
        d_pictures += type == 4; f_zero += (type == 2 || type == 3) && (!ff || (type == 3 && !fb)); no_refs += (type == 2 || type == 3) && !ok;
        std::vector<bool> written(size_t(mbw * mbh));
        if (!decoded) {
            if (chance(2)) { w.start(0x01); w.put(rnd(), 24); }
        } else {
            // Slices, in order down the picture; rows left out at random.
            int next = 0;
            while (next < mbw * mbh) {
                if (chance(25)) {                                   // broken: a slice below the picture
                    w.start(uint8_t(mbh + range(1, 3))); w.put(uint32_t(range(1, 31)), 5); w.put(0, 1); w.put("1"); w.put("1"); ++bad[7];
                }
                int start = next + (chance(5) ? range(0, mbw) : 0);
                if (start >= mbw * mbh) break;
                // The slice's row, and now and then the row before it (its first increment then crosses a row).
                const int vpos = std::max(1, start / mbw + 1 - (chance(6) ? 1 : 0));
                int qscale = range(1, 31);
                w.start(uint8_t(vpos));
                w.put(uint32_t(qscale), 5);
                while (chance(6)) { w.put(1, 1); w.put(rnd() & 0xff, 8); }
                w.put(0, 1);
                int addr = (vpos - 1) * mbw - 1;
                int dc[3] = {1024, 1024, 1024}, pf_x = 0, pf_y = 0, pb_x = 0, pb_y = 0, last_f = 0, last_b = 0;
                const int end = std::min(mbw * mbh, start + range(1, 3 * mbw));
                bool firstmb = true, alive = true;
                while (alive) {
                    const int inject = chance(20) ? range(1, 6) : 0;
                    if (inject == 1) { w.put("00000000001"); w.put(0xffff, 16); ++bad[1]; break; }   // broken: no such increment
                    // The increment to the next coded macroblock (broken: a skipped run past the picture).
                    const bool past = inject == 2 && !firstmb;
                    const int target = past ? mbw * mbh + range(0, 2) : firstmb ? start : addr + 1 + (chance(4) ? range(1, 40) : 0);
                    if (target >= end && !firstmb && !past) break;
                    if (target >= mbw * mbh && !past) break;
                    int inc = target - addr;
                    if (chance(30)) { w.put("00000001111"); ++stuffing; }
                    while (inc > 33) { w.put("00000001000"); inc -= 33; ++codes_mba; ++mba_escapes; }
                    w.put(code_of(T_MBA, inc)); ++codes_mba;
                    if (!firstmb) for (int a = addr + 1; a < target && a < mbw * mbh; ++a) {   // skipped
                        Rec s{a % mbw, a / mbw, false, false, true, false, 0, 0, 0, 0, qscale, 0, {}};
                        dc[0] = dc[1] = dc[2] = 1024;
                        if (type == 2) { pf_x = pf_y = 0; }
                        else { s.fwd = last_f; s.bwd = last_b; s.fx = full_f ? pf_x * 2 : pf_x; s.fy = full_f ? pf_y * 2 : pf_y; s.bx = full_b ? pb_x * 2 : pb_x; s.by = full_b ? pb_y * 2 : pb_y; }
                        Event e{'r'}; e.rec = s; want.push_back(e); written[size_t(a)] = true; ++skips;
                    }
                    if (past) { w.put(0xffffff, 24); ++bad[2]; break; }
                    addr = target; firstmb = false;
                    if (inject == 3) { w.put("0000000"); w.put(0xffff, 16); ++bad[3]; break; }   // broken: no such type
                    const int t = type == 1 ? pick(T_TYPE_I) : type == 2 ? pick(T_TYPE_P) : pick(T_TYPE_B);
                    w.put(type == 1 ? code_of(T_TYPE_I, t) : type == 2 ? code_of(T_TYPE_P, t) : code_of(T_TYPE_B, t));
                    if (t & 16) { qscale = range(1, 31); w.put(uint32_t(qscale), 5); }
                    if (inject == 4 && (t & 12)) { w.put("0000000000"); w.put(0xffff, 16); ++bad[4]; break; }   // broken: no such motion code
                    if (t & 8) { vector(ff, pf_x); vector(ff, pf_y); }
                    if (t & 4) { vector(fb, pb_x); vector(fb, pb_y); }
                    int pattern = (t & 1) ? 63 : 0;
                    if (inject == 5 && (t & 2)) { w.put("000000000"); w.put(0xffff, 16); ++bad[5]; break; }   // broken: no such pattern
                    if (t & 2) { do pattern = pick(T_CBP); while (!pattern); w.put(code_of(T_CBP, pattern)); }
                    if (t & 1) pf_x = pf_y = pb_x = pb_y = 0;
                    else dc[0] = dc[1] = dc[2] = 1024;
                    if (type == 2 && !(t & 8)) pf_x = pf_y = 0;
                    Rec r{addr % mbw, addr / mbw, false, bool(t & 1), type == 2 || (t & 8), type != 2 && (t & 4),
                          full_f ? pf_x * 2 : pf_x, full_f ? pf_y * 2 : pf_y, full_b ? pb_x * 2 : pb_x, full_b ? pb_y * 2 : pb_y, qscale, pattern, {}};
                    if (r.intra) r.fwd = r.bwd = false;
                    fullpel += (r.fwd && full_f) || (r.bwd && full_b);
                    last_f = (t >> 3) & 1; last_b = (t >> 2) & 1;
                    written[size_t(addr)] = true;
                    const int bad_block = inject == 6 ? range(0, 5) : -1;
                    for (int b = 0; b < 6 && alive; ++b) if (pattern & (32 >> b)) alive = block(r, b, t & 1, dc, b == bad_block);
                    Event e{'r'}; e.rec = r; want.push_back(e);
                }
                next = std::max(end, addr + 1);
                if (chance(8)) w.put(0, range(1, 30));               // zero bits before the next start code
            }
        }
        for (int a = 0; a < mbw * mbh; ++a) if (!written[size_t(a)]) { Event e{'r'}; e.rec = Rec{a % mbw, a / mbw, true, false, false, false, 0, 0, 0, 0, 0, 0, {}}; want.push_back(e); ++blanks; }
        want.push_back({'d', decoded});
    }
};

}  // namespace

int main(int argc, char **argv) {
    Verilated::commandArgs(argc, argv);
    Stream s;
    for (int seq = 0; seq < 40; ++seq) {
        const bool big = seq == 7;
        const int width = big ? 512 : seq < 3 ? range(300, 384) : range(1, 128), height = big ? 64 : seq < 3 ? range(200, 288) : range(1, 112);
        s.sequence(width, height);
        if (chance(3)) { s.w.start(0xB5); s.w.put(rnd(), 16); }
        for (int g = range(1, 3); g; --g) {
            s.w.start(0xB8); s.w.put(rnd() & 0x1ffffff, 25); s.w.put(0, 2);
            for (int p = range(1, 6); p; --p) s.picture(seq == 11 && p == 1 ? 4 : p == 1 ? 1 : range(1, 3));
        }
    }
    s.w.start(0xB7);
    s.w.out.push_back(0); s.w.out.push_back(0); s.w.out.push_back(1); s.w.out.push_back(0xB3);   // a start code to end on

    // ---- The parser ----
    Vcdi_fmv_parse top;
    std::vector<Event> got;
    auto clock = [&]() { top.clk = 1; top.eval(); top.clk = 0; top.eval(); };
    top.reset = 1; top.flush = 0; top.es_valid = 0; top.pic_go = 0; top.mb_ready = 0; top.coef_ready = 0; top.recon_busy = 0;
    clock(); clock(); top.reset = 0;
    size_t at = 0, asked = 0; int busy = 0, blocks_left = 0; bool taking = false; Rec *cur = nullptr;
    long errors = 0; uint64_t clocks = 0; bool slow = false;
    for (uint64_t guard = 0; guard < 400000000ull; ++guard) {
        if (at == s.w.out.size() / 2) slow = true;
        top.es_valid = at < s.w.out.size() && !(slow && chance(3));
        if (at < s.w.out.size()) top.es_data = s.w.out[at];
        const bool free = !taking && busy == 0;
        top.mb_ready = free && !(slow && chance(2));
        top.coef_ready = taking && !(slow && chance(3));
        top.recon_busy = taking || busy > 0;
        top.pic_go = top.pic_valid && asked < s.refs_ok.size() && !(slow && chance(4));
        top.pic_refs_ok = asked < s.refs_ok.size() ? s.refs_ok[asked] : 1;
        top.eval();
        const bool took = top.es_valid && top.es_ready;
        if (top.pic_valid && top.pic_go) { got.push_back({'p', top.pic_type, top.pic_tref, top.pic_noseq}); ++asked; }
        if (top.q_we) got.push_back({'q', top.q_intra, top.q_index, top.q_value});
        if (top.pic_done) got.push_back({'d', top.pic_decoded});
        errors += top.error;
        if (top.mb_valid && top.mb_ready) {
            Event e{'r'};
            e.rec = Rec{top.mb_x, top.mb_y, bool(top.mb_blank), bool(top.mb_intra), bool(top.mb_fwd), bool(top.mb_bwd),
                        int(int16_t(top.mb_fx << 3)) >> 3, int(int16_t(top.mb_fy << 3)) >> 3, int(int16_t(top.mb_bx << 3)) >> 3, int(int16_t(top.mb_by << 3)) >> 3,
                        top.mb_qscale, top.mb_pattern, {}};
            got.push_back(e);
            cur = &got.back().rec;
            blocks_left = top.mb_blank ? 0 : __builtin_popcount(top.mb_pattern);
            taking = blocks_left > 0;
            if (!taking) busy = range(0, slow ? 60 : 3);
        } else if (top.coef_valid && top.coef_ready) {
            cur->coefs.push_back({top.coef_index, int(int16_t(top.coef_level << 4)) >> 4, bool(top.coef_dc), bool(top.coef_last), bool(top.coef_abandon)});
            if (top.coef_last) --blocks_left;
            if (top.coef_abandon || blocks_left == 0) { taking = false; busy = range(0, slow ? 300 : 3); }
        } else if (busy) --busy;
        clock(); ++clocks;
        if (took) ++at;
        if (at == s.w.out.size() && got.size() >= s.want.size() && !top.mb_valid) break;
    }

    size_t first = 0;
    while (first < s.want.size() && first < got.size() && same(s.want[first], got[first])) ++first;
    if (first < s.want.size() || got.size() != s.want.size()) {
        std::printf("     first difference at event %zu of %zu (got %zu)\n", first, s.want.size(), got.size());
        if (first < s.want.size()) std::printf("     want %s\n", show(s.want[first]).c_str());
        if (first < got.size()) std::printf("     got  %s\n", show(got[first]).c_str());
        for (size_t i = first > 12 ? first - 12 : 0; i < first + 3; ++i)
            std::printf("     %zu want %s | got %s\n", i, i < s.want.size() ? show(s.want[i]).c_str() : "-", i < got.size() ? show(got[i]).c_str() : "-");
        if (first < s.want.size() && first < got.size() && s.want[first].kind == 'r') {
            const Rec &a = s.want[first].rec, &b = got[first].rec;
            for (size_t i = 0; i < std::max(a.coefs.size(), b.coefs.size()); ++i) {
                const bool ha = i < a.coefs.size(), hb = i < b.coefs.size();
                std::printf("       %zu: want %d %d%s%s%s  got %d %d%s%s%s\n", i, ha ? a.coefs[i].index : -1, ha ? a.coefs[i].level : 0, ha && a.coefs[i].dc ? " dc" : "", ha && a.coefs[i].last ? " last" : "", ha && a.coefs[i].abandon ? " abandon" : "",
                            hb ? b.coefs[i].index : -1, hb ? b.coefs[i].level : 0, hb && b.coefs[i].dc ? " dc" : "", hb && b.coefs[i].last ? " last" : "", hb && b.coefs[i].abandon ? " abandon" : "");
            }
        }
    }
    long pictures = 0, records = 0;
    for (const Event &e : s.want) { pictures += e.kind == 'd'; records += e.kind == 'r'; }
    std::printf("     %zu bytes, %ld pictures, %ld records (%ld skipped, %ld blank), %ld escapes (%ld long), %ld broken, %ld with full-pel vectors, %ld parser errors, %llu clocks\n",
                s.w.out.size(), pictures, records, s.skips, s.blanks, s.escapes, s.long_escapes, s.broken, s.fullpel, errors, (unsigned long long)clocks);
    check("every event as the stream was written, in order", first == s.want.size() && got.size() == s.want.size());
    // The codes written as literals: stuffing and escape (B.1), end of block and escape (B.5c).
    long unused = 0, total = 0;
    auto count = [&](const Code *t, size_t n) { for (size_t i = 0; i < n; ++i) { ++total; if (!used.count(t[i].bits) && t[i].value != 34 && t[i].value != 35 && t[i].value >= 0) ++unused; } };
    count(T_MBA, std::size(T_MBA)); count(T_TYPE_I, std::size(T_TYPE_I)); count(T_TYPE_P, std::size(T_TYPE_P)); count(T_TYPE_B, std::size(T_TYPE_B));
    count(T_CBP, std::size(T_CBP)); count(T_MOTION, std::size(T_MOTION)); count(T_DC_LUMA, std::size(T_DC_LUMA)); count(T_DC_CHROMA, std::size(T_DC_CHROMA));
    for (const Code &c : T_COEF) { ++total; if (c.value >= 0 && !used.count(c.bits)) ++unused; }
    check("every code of every table written", unused == 0, std::to_string(unused) + " of " + std::to_string(total) + " never written");
    std::printf("     broken: %ld increments, %ld skipped runs past the end, %ld types, %ld motion codes, %ld patterns, %ld DC sizes, %ld slices below; "
                "%ld address escapes, %ld stuffing, %ld matrices loaded, %ld D pictures, %ld with an f_code of 0, %ld without references, %ld sequences too big\n",
                s.bad[1], s.bad[2], s.bad[3], s.bad[4], s.bad[5], s.bad[6], s.bad[7], s.mba_escapes, s.stuffing, s.loaded, s.d_pictures, s.f_zero, s.no_refs, s.too_big);
    std::printf("     %ld pictures with no sequence\n", s.noseq);
    bool every = s.noseq && s.skips && s.blanks && s.long_escapes && s.broken && s.fullpel && errors && s.mba_escapes && s.stuffing && s.loaded && s.d_pictures && s.f_zero && s.no_refs && s.too_big;
    for (int k = 1; k < 8; ++k) every = every && s.bad[k];
    check("the stream covered every kind", every);
    return failures ? 1 : 0;
}

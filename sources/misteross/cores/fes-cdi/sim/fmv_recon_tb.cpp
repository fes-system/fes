// SPDX-License-Identifier: GPL-3.0-or-later
// cdi_fmv_recon against a reference written from ISO 11172-2 2.4.4 and the
// choices in the RTL's header: random macroblocks of every kind (blank,
// intra, forward, backward, both, neither), vectors with half pels in every
// combination and past the picture's edges, full-range levels, abandoned
// blocks and reloaded matrices, over three stores of random pels behind a
// memory that answers at once, then one 25 clocks away (about the board's
// port), then one of random latency; each takes a burst whenever asked, its
// words coming back in order. Every store is compared after every macroblock.
//
// Prints PASS <name> or FAIL <name>: <detail> per check; exits 1 on a failure.
#include "Vcdi_fmv_recon.h"
#include "verilated.h"

#include <algorithm>
#include <cmath>
#include <cstdint>
#include <cstdio>
#include <deque>
#include <string>
#include <vector>

namespace {

int failures = 0;
void check(const std::string &name, bool ok, const std::string &detail = "") {
    if (ok) std::printf("PASS %s\n", name.c_str());
    else { std::printf("FAIL %s: %s\n", name.c_str(), detail.c_str()); ++failures; }
}

uint32_t noise = 2024;
uint32_t rnd() { noise = noise * 1664525u + 1013904223u; return noise >> 8; }
int range(int lo, int hi) { return lo + int(rnd() % uint32_t(hi - lo + 1)); }

const int MBW = 6, MBH = 4, W = MBW * 16, H = MBH * 16;
const int YWORDS = W * H / 2, STORE_WORDS = YWORDS + YWORDS / 2;
const uint32_t BASE[7] = {0x100, 0x100 + STORE_WORDS + 7, 0x100 + 2 * STORE_WORDS + 31, 0x100 + 3 * STORE_WORDS + 64, 0x100 + 4 * STORE_WORDS + 99,
                          0x100 + 5 * STORE_WORDS + 130, 0x100 + 6 * STORE_WORDS + 161};
const int MEM_WORDS = 0x100 + 7 * STORE_WORDS + 200;

const int ZIGZAG[64] = {0, 1, 8, 16, 9, 2, 3, 10, 17, 24, 32, 25, 18, 11, 4, 5, 12, 19, 26, 33, 40, 48, 41, 34, 27, 20, 13, 6, 7, 14, 21, 28,
                        35, 42, 49, 56, 57, 50, 43, 36, 29, 22, 15, 23, 30, 37, 44, 51, 58, 59, 52, 45, 38, 31, 39, 46, 53, 60, 61, 54, 47, 55, 62, 63};

struct Coef { int index, level; bool dc, last, abandon; };
struct Record {
    int x, y; bool blank, intra, fwd, bwd; int fx, fy, bx, by, qscale, pattern;
    int cur, fs, bs;
    std::vector<Coef> coefs;
};

// ---- The reference -------------------------------------------------------
struct Reference {
    std::vector<uint8_t> mem = std::vector<uint8_t>(size_t(MEM_WORDS) * 2);
    uint8_t wi[64], wn[64];
    int64_t K[8][8];
    Reference() {
        for (int n = 0; n < 8; ++n) for (int k = 0; k < 8; ++k)
            K[n][k] = std::llround((k ? 1.0 : std::sqrt(0.5)) / 2.0 * std::cos((2 * n + 1) * k * M_PI / 16.0) * 32768.0);
    }
    uint8_t *plane(int store, int p) { return &mem[size_t(BASE[store]) * 2 + (p == 0 ? 0 : p == 1 ? size_t(W * H) : size_t(W * H + W * H / 4))]; }
    void idct(const int *in, int *out) const {   // cdi_fmv_idct's arithmetic
        int64_t t[64];
        for (int y = 0; y < 8; ++y) for (int u = 0; u < 8; ++u) {
            int64_t s = 0; for (int v = 0; v < 8; ++v) s += K[y][v] * in[v * 8 + u];
            t[y * 8 + u] = (s + 256) >> 9;
        }
        for (int y = 0; y < 8; ++y) for (int x = 0; x < 8; ++x) {
            int64_t s = 0; for (int u = 0; u < 8; ++u) s += K[x][u] * t[y * 8 + u];
            const int64_t r = (s + (int64_t(1) << 20)) >> 21;
            out[y * 8 + x] = int(r < -256 ? -256 : r > 255 ? 255 : r);
        }
    }
    static int floor_half(int v) { return v >= 0 ? v / 2 : -((-v + 1) / 2); }
    // 2.4.4.2-3: a size x size prediction at (x, y), vector v in half pels; pels past the edge are the edge's.
    static void predict(const uint8_t *p, int pw, int ph, int x, int y, int size, int vx, int vy, int *out) {
        const int ix = x + floor_half(vx), iy = y + floor_half(vy), hx = vx & 1, hy = vy & 1;
        auto at = [&](int a, int b) { a = a < 0 ? 0 : a >= pw ? pw - 1 : a; b = b < 0 ? 0 : b >= ph ? ph - 1 : b; return int(p[b * pw + a]); };
        for (int j = 0; j < size; ++j) for (int i = 0; i < size; ++i) {
            const int a = at(ix + i, iy + j), b = at(ix + i + 1, iy + j), c = at(ix + i, iy + j + 1), d = at(ix + i + 1, iy + j + 1);
            out[j * size + i] = !hx && !hy ? a : hx && !hy ? (a + b + 1) >> 1 : !hx && hy ? (a + c + 1) >> 1 : (a + b + c + d + 2) >> 2;
        }
    }
    void macroblock(const Record &m) {
        int pel[3][256];
        for (int p = 0; p < 3; ++p) {
            const int size = p ? 8 : 16, pw = p ? W / 2 : W, ph = p ? H / 2 : H;
            for (int i = 0; i < size * size; ++i) pel[p][i] = m.blank || m.intra ? (p ? 128 : 16) : 128;
            if (m.blank || m.intra || (!m.fwd && !m.bwd)) continue;
            auto cv = [&](int v) { return p ? v / 2 : v; };   // toward zero
            int a[256], b[256];
            if (m.fwd) predict(plane(m.fs, p), pw, ph, m.x * size, m.y * size, size, cv(m.fx), cv(m.fy), a);
            if (m.bwd) predict(plane(m.bs, p), pw, ph, m.x * size, m.y * size, size, cv(m.bx), cv(m.by), b);
            for (int i = 0; i < size * size; ++i) pel[p][i] = m.fwd && m.bwd ? (a[i] + b[i] + 1) >> 1 : m.fwd ? a[i] : b[i];
        }
        size_t c = 0;
        for (int blk = 0; blk < 6 && !m.blank; ++blk) {
            if (!(m.pattern & (32 >> blk))) continue;
            int coef[64] = {};
            bool abandoned = false;
            for (;;) {
                const Coef &e = m.coefs[c++];
                const int z = ZIGZAG[e.index];
                int r;
                if (e.dc) r = e.level;
                else {
                    long num = m.intra ? 2L * e.level * m.qscale * wi[z] : (2L * e.level + (e.level > 0 ? 1 : -1)) * m.qscale * wn[z];
                    r = int(num / 16);   // toward zero
                    if (r && !(r & 1)) r -= r > 0 ? 1 : -1;
                    r = r < -2048 ? -2048 : r > 2047 ? 2047 : r;
                }
                coef[z] = r;
                if (e.last) { abandoned = e.abandon; break; }
            }
            if (abandoned) break;
            int res[64]; idct(coef, res);
            const int p = blk < 4 ? 0 : blk - 3, size = p ? 8 : 16, ox = blk < 4 ? (blk & 1) * 8 : 0, oy = blk < 4 ? (blk >> 1) * 8 : 0;
            for (int j = 0; j < 8; ++j) for (int i = 0; i < 8; ++i) {
                int &d = pel[p][(oy + j) * size + ox + i];
                const int v = (m.intra ? 0 : d) + res[j * 8 + i];
                d = v < 0 ? 0 : v > 255 ? 255 : v;
            }
        }
        for (int p = 0; p < 3; ++p) {
            const int size = p ? 8 : 16, pw = p ? W / 2 : W;
            uint8_t *d = plane(m.cur, p);
            for (int j = 0; j < size; ++j) for (int i = 0; i < size; ++i) d[(m.y * size + j) * pw + m.x * size + i] = uint8_t(pel[p][j * size + i]);
        }
    }
};

// ---- The part and its memory ----------------------------------------------
struct Part {
    Vcdi_fmv_recon top;
    std::vector<uint8_t> mem = std::vector<uint8_t>(size_t(MEM_WORDS) * 2);
    bool slow = false;
    int latency = 1;                         // clocks from a burst's grant to its first word
    struct Owed { uint16_t word; uint64_t due; };
    std::deque<Owed> burst;                  // words owed, in order
    unsigned most = 0;                       // the most words owed at once
    uint64_t clocks = 0;
    long outside = 0;                        // reads or writes past the memory
    void clock() { top.clk = 1; top.eval(); top.clk = 0; top.eval(); ++clocks; }
    Part() {
        top.reset = 1; top.drop = 0; top.mb_valid = 0; top.coef_valid = 0; top.q_we = 0; top.rd_ack = 0; top.rd_valid = 0; top.wr_ack = 0;
        top.mbw = MBW; top.mbh = MBH;
        // store_base is 7 x 24 bits packed, store 0 in the low bits, in 32-bit words.
        uint32_t words[6] = {};
        for (int s = 0; s < 7; ++s) for (int b = 0; b < 24; ++b) if (BASE[s] >> b & 1) words[(24 * s + b) / 32] |= 1u << ((24 * s + b) % 32);
        for (int w = 0; w < 6; ++w) top.store_base[w] = words[w];
        clock(); clock(); top.reset = 0;
    }
    // One clock of the memory: answer a request, return a word, take a write.
    void memory() {
        top.rd_ack = 0; top.rd_valid = 0; top.wr_ack = 0;
        top.eval();
        if (!burst.empty() && burst.front().due <= clocks && !(slow && rnd() % 4 == 0)) {
            top.rd_valid = 1; top.rd_data = burst.front().word; burst.pop_front();
        }
        if (top.rd_req && !(slow && rnd() % 3 == 0)) {
            top.rd_ack = 1;
            const uint64_t due = clocks + uint64_t(slow ? range(1, 30) : latency);
            for (unsigned k = 0; k < top.rd_len; ++k) {
                const size_t a = size_t(top.rd_addr + k) * 2;
                uint16_t w = 0;
                if (a + 1 >= mem.size()) ++outside;
                else w = uint16_t(mem[a] | mem[a + 1] << 8);
                burst.push_back({w, std::max(due + k, burst.empty() ? 0 : burst.back().due)});
            }
            most = std::max(most, unsigned(burst.size()));
        }
        if (top.wr_req && !(slow && rnd() % 3 == 0)) {
            top.wr_ack = 1;
            const size_t a = size_t(top.wr_addr) * 2;
            if (a + 1 >= mem.size()) ++outside;
            else { mem[a] = uint8_t(top.wr_data); mem[a + 1] = uint8_t(top.wr_data >> 8); }
        }
    }
    // A macroblock through the part; returns its clocks, or 0 if it never finished.
    uint64_t run(const Record &m, uint64_t drop_at = 0) {
        top.cur_store = m.cur; top.fwd_store = m.fs; top.bwd_store = m.bs;
        top.mb_x = m.x; top.mb_y = m.y; top.mb_blank = m.blank; top.mb_intra = m.intra; top.mb_fwd = m.fwd; top.mb_bwd = m.bwd;
        top.mb_fx = m.fx & 0x1fff; top.mb_fy = m.fy & 0x1fff; top.mb_bx = m.bx & 0x1fff; top.mb_by = m.by & 0x1fff;
        top.mb_qscale = m.qscale; top.mb_pattern = m.pattern;
        const uint64_t start = clocks;
        size_t c = 0; bool taken = false;
        for (int guard = 0; guard < 200000; ++guard) {
            top.mb_valid = !taken;
            const bool dropping = drop_at && clocks - start == drop_at;
            if (dropping) { top.drop = 1; c = m.coefs.size(); }   // no more coefficients
            const bool give = c < m.coefs.size() && taken && !(slow && rnd() % 3 == 0);
            top.coef_valid = give;
            if (c < m.coefs.size()) {
                const Coef &e = m.coefs[c];
                top.coef_index = e.index; top.coef_level = e.level & 0xfff; top.coef_dc = e.dc; top.coef_last = e.last; top.coef_abandon = e.abandon;
            }
            memory();
            const bool take = !taken && top.mb_ready;
            const bool took = give && top.coef_ready;
            clock();
            top.drop = 0;
            if (take) taken = true;
            if (took) ++c;
            top.mb_valid = 0; top.coef_valid = 0;
            if (taken && !top.busy && c == m.coefs.size()) return clocks - start;
        }
        return 0;
    }
};

}  // namespace

int main(int argc, char **argv) {
    Verilated::commandArgs(argc, argv);
    Part part; Reference ref;
    for (size_t i = 0; i < part.mem.size(); ++i) part.mem[i] = ref.mem[i] = uint8_t(rnd());
    auto matrices = [&]() {
        for (int q = 0; q < 2; ++q) for (int i = 0; i < 64; ++i) {
            const uint8_t v = uint8_t(range(1, 255));
            (q ? ref.wi : ref.wn)[i] = v;
            part.top.q_we = 1; part.top.q_intra = q; part.top.q_index = i; part.top.q_value = v;
            part.clock();
        }
        part.top.q_we = 0;
    };
    matrices();

    auto vector = [&](bool far) { return far ? range(-160, 160) : range(-12, 12); };
    long drops = 0;
    long wrong = 0, stuck = 0, blank = 0, intra = 0, none = 0, both = 0, abandoned = 0, clipped = 0, edges = 0;
    uint64_t worst = 0, worst_far = 0;
    for (int n = 0; n < 6000; ++n) {
        if (n == 2000) { matrices(); part.latency = 25; }
        if (n == 4000) { matrices(); part.slow = true; }
        Record m{};
        m.x = range(0, MBW - 1); m.y = range(0, MBH - 1);
        m.cur = range(0, 6); m.fs = (m.cur + range(1, 6)) % 7; m.bs = (m.cur + range(1, 6)) % 7;
        const int kind = range(0, 19);
        m.blank = kind == 0; m.intra = kind >= 1 && kind <= 5;
        if (!m.blank && !m.intra) { const int d = range(0, 6); m.fwd = d != 0 && d != 2; m.bwd = d >= 2; }
        const bool far = rnd() % 4 == 0;
        m.fx = vector(far); m.fy = vector(far); m.bx = vector(far); m.by = vector(far);
        m.qscale = range(1, 31);
        m.pattern = m.blank ? 0 : m.intra ? 63 : range(0, 63);
        blank += m.blank; intra += m.intra; none += !m.blank && !m.intra && !m.fwd && !m.bwd; both += m.fwd && m.bwd; edges += far;
        for (int b = 0; b < 6 && !m.blank; ++b) {
            if (!(m.pattern & (32 >> b))) continue;
            int place = 0;
            if (m.intra) m.coefs.push_back({0, rnd() % 16 == 0 ? (rnd() & 1 ? 2047 : -2048) : range(0, 2040), true, false, false});
            const int count = range(m.intra ? 0 : 1, 12);
            for (int k = 0; k < count; ++k) {
                place += range(m.intra || k ? 1 : 0, 6);
                if (place > 63) break;
                const bool big = rnd() % 10 == 0;
                int level = big ? range(-2048, 2047) : range(-40, 40);
                if (level == 0) level = 1;
                clipped += big;
                m.coefs.push_back({place, level, false, false, false});
            }
            if (!m.coefs.empty()) m.coefs.back().last = true;
            if (rnd() % 30 == 0) { m.coefs.back().abandon = true; ++abandoned; break; }
        }
        ref.macroblock(m);
        // Now and then a macroblock dropped part way: what it leaves is not checked, the next ones are.
        if (n % 40 == 39) {
            if (!part.run(m, uint64_t(range(1, 1500)))) { ++stuck; break; }
            part.mem = ref.mem; ++drops;
            continue;
        }
        const uint64_t took = part.run(m);
        if (!took) { ++stuck; break; }
        if (m.fwd && m.bwd && m.pattern == 63 && !part.slow) (part.latency == 1 ? worst : worst_far) = std::max(part.latency == 1 ? worst : worst_far, took);
        if (part.mem != ref.mem) {
            ++wrong;
            if (wrong == 1) {
                size_t i = 0; while (part.mem[i] == ref.mem[i]) ++i;
                std::printf("     first difference: macroblock %d at byte %zu: part %u reference %u (x %d y %d intra %d f %d b %d v %d,%d %d,%d)\n",
                            n, i, part.mem[i], ref.mem[i], m.x, m.y, m.intra, m.fwd, m.bwd, m.fx, m.fy, m.bx, m.by);
            }
            part.mem = ref.mem;
        }
    }
    std::printf("     %ld blank, %ld intra, %ld with no prediction, %ld with both, %ld abandoned, %ld far vectors, %ld wide levels\n",
                blank, intra, none, both, abandoned, edges, clipped);
    std::printf("     worst clocks for a coded macroblock with both predictions, memory answering at once: %llu (a block's budget is ~510, a macroblock's ~3070)\n",
                (unsigned long long)worst);
    std::printf("     the same, the memory 25 clocks away: %llu; the most words asked and not in: %u\n", (unsigned long long)worst_far, part.most);
    std::printf("     %ld macroblocks dropped part way\n", drops);
    check("every macroblock finished, the dropped ones too", stuck == 0);
    check("no read or write outside the memory", part.outside == 0, std::to_string(part.outside));
    check("every store equals the reference after every macroblock", wrong == 0, std::to_string(wrong) + " macroblocks wrong");
    check("every kind of macroblock was made", blank && intra && none && both && abandoned && edges && clipped);
    check("a coded macroblock with both predictions, memory answering at once, takes under 3070 clocks", worst > 0 && worst < 3070, std::to_string(worst) + " clocks");
    check("and with the memory 25 clocks away, within 100 clocks of that (the rows asked ahead)", worst_far > 0 && worst_far <= worst + 100, std::to_string(worst_far) + " clocks");
    return failures ? 1 : 0;
}

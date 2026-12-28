// SPDX-License-Identifier: GPL-3.0-or-later
// cdi_fmv_ctrl against a twin of its rules (the board model's, written out
// again here) on video streams this bench writes: sequences of each picture
// rate, groups with and without leading B pictures, time stamps on some
// pictures and not others, packs and the driver's clock, the display turned
// off and on and stepped a picture at a time, the picture shown cleared, flushes in mid-stream (and the pictures after one with no
// sequence to decode them in), and a decoder played by the bench that takes
// a little while for each picture.
//
// Each store holds, as far as the bench is concerned, the picture last
// decoded into it, so a store used twice too soon shows: no picture may go
// into a store whose picture is still shown, on the plane, a reference or
// waiting to be shown, every reference a P or B picture is given must be
// the twin's, and each period must show the twin's picture from its store
// (the twin choosing among the pictures the bench's decoder has finished),
// at the twin's clock. The run and the buffer's room, read at random, must
// be the twin's. Several streams, each from its own seed (CTRL_SEED=n runs
// one).
//
// Prints PASS <name> or FAIL <name>: <detail> per check; exits 1 on a failure.
#include "Vcdi_fmv_ctrl.h"
#include "verilated.h"

#include <algorithm>
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <deque>
#include <string>
#include <vector>

namespace {

int failures = 0;
long all_waited = 0;                         // steps asked before there was a picture for them
void check(const std::string &name, bool ok, const std::string &detail = "") {
    if (ok) std::printf("PASS %s\n", name.c_str());
    else { std::printf("FAIL %s: %s\n", name.c_str(), detail.c_str()); ++failures; }
}
uint32_t noise = 270;
uint32_t rnd() { noise = noise * 1664525u + 1013904223u; return noise >> 8; }
int range(int lo, int hi) { return lo + int(rnd() % uint32_t(hi - lo + 1)); }
bool chance(int n) { return rnd() % uint32_t(n) == 0; }

const int64_t HZ = 1000000;                  // the bench's clock (the part's parameter)
const int64_t PERIOD[16] = {0, 3754, 3750, 3600, 3003, 3000, 1800, 1502, 1500, 0, 0, 0, 0, 0, 0, 0};

// ---- The stream ---------------------------------------------------------
struct Byte { uint8_t b; bool pts; uint64_t pts_v; bool pack; uint64_t scr; bool flush_before; };

struct Writer {
    std::vector<uint8_t> es;
    void code(uint8_t c) { es.push_back(0); es.push_back(0); es.push_back(1); es.push_back(c); }
    void filler(int n) { for (int k = 0; k < n; ++k) es.push_back(uint8_t(range(1, 255))); }
};

// A clip: a sequence and its groups. Returns the ES, and the display time of each picture start code.
struct PicTime { size_t at; uint64_t pts; bool last, never; };   // last: the group's last picture (always timed); never: its group has no time
struct Clip { std::vector<uint8_t> es; std::vector<PicTime> pic_times; };
Clip clip(int rate, uint64_t base, bool last_clip) {
    Writer w; Clip c;
    const int wpx = 16 * range(1, 24), hpx = 16 * range(1, 18);
    w.code(0xB3);
    const int vbv = range(1, 5);                  // x 2 KiB (the pictures here are small: a buffer of a disc's pictures in number)
    w.es.push_back(uint8_t(wpx >> 4)); w.es.push_back(uint8_t((wpx & 15) << 4 | hpx >> 8)); w.es.push_back(uint8_t(hpx));
    w.es.push_back(uint8_t(0x10 | rate)); w.es.push_back(0xff); w.es.push_back(0xff);
    w.es.push_back(uint8_t(0xe0 | (vbv >> 5))); w.es.push_back(uint8_t((vbv & 31) << 3 | 4));
    for (int g = range(1, 3); g; --g) {
        w.code(0xB8);
        w.es.push_back(uint8_t(range(1, 255))); w.es.push_back(uint8_t(range(8, 255))); w.es.push_back(uint8_t(range(1, 255))); w.es.push_back(0x40);
        // Display order 0..n-1: anchors every m, B pictures between; some groups begin with B pictures.
        // Now and then a group with no time at all (short: three pictures decoded and waiting for a time hold the
        // decoder until the next group header lets them go), or with its times out of order (an anchor shown
        // before the B pictures that use it).
        const bool never = !(last_clip && g == 1) && chance(8), shuffled = !never && chance(10);
        const int m = range(1, 3), n = never ? range(2, 3) : range(2, 12), lead = m > 1 && chance(3) ? m - 1 : 0;
        std::vector<std::pair<int, int>> order;          // (tref, type) in decode order
        int prev = -1;
        for (int t = lead; t < n; ++t) {
            if ((t - lead) % m) continue;
            order.push_back({t, prev < 0 ? 1 : 2});
            for (int b = prev < 0 ? 0 : prev + 1; b < t; ++b) order.push_back({b, 3});
            prev = t;
        }
        std::vector<int> when(static_cast<size_t>(n));
        for (int k = 0; k < n; ++k) when[size_t(k)] = k;
        if (shuffled) for (int k = n - 1; k > 0; --k) std::swap(when[size_t(k)], when[size_t(range(0, k))]);
        for (size_t o = 0; o < order.size(); ++o) {
            const auto [tref, type] = order[o];
            const int jitter = chance(6) ? range(-3, 3) : 0;   // a time a tick or three off
            c.pic_times.push_back({w.es.size(), uint64_t(int64_t(base + uint64_t(when[size_t(tref)]) * uint64_t(PERIOD[rate])) + jitter), !never && o + 1 == order.size(), never});
            const int t = type == 3 && chance(20) ? 4 : type;   // now and then a D picture
            const bool broken = type == 2 && chance(12);         // a P picture with an f_code of 0 (third byte 0: the bench's mark)
            w.code(0x00);
            w.es.push_back(uint8_t(tref >> 2)); w.es.push_back(uint8_t((tref & 3) << 6 | t << 3)); w.es.push_back(broken ? 0x00 : 0xff); w.es.push_back(0xf8 | 2);
            // (no picture over the buffer: the standard's VBV rule, and the part takes a picture once it is all there;
            // none under a sixteenth of it, as on a disc, where the buffer holds a few pictures, not hundreds)
            for (int s = range(1, 3); s; --s) { w.code(uint8_t(range(1, 0xAF))); w.filler(range(vbv * 2048 / 16, vbv * 2048 / 3 - 40)); }
        }
        base += uint64_t(n) * uint64_t(PERIOD[rate]);
    }
    w.code(0xB7);
    c.es = w.es;
    return c;
}

// ---- The twin -----------------------------------------------------------
// The board model's rules: decoding takes no time, three pictures decoded and
// not shown at most, each period shows the decoded picture with the earliest
// time. (The part decodes in its own time: the bench allows for that below.)
struct Pic { int id; unsigned tref, type; int64_t pts; uint64_t start; bool noseq; unsigned size; bool broken; bool drop; };
struct Expect { bool ok; int fwd, bwd; bool known; };
struct Twin {
    uint64_t es_pos = 0; uint32_t shift = 0xffffffff; int code = -1; std::vector<uint8_t> hdr; uint64_t code_at = 0;
    bool have_seq = false; unsigned width = 0, height = 0, rate = 0, vbv = 0, tc = 0;   // tc: the group header's first 25 bits
    int64_t gop_base = -1;
    std::deque<std::pair<uint64_t, uint64_t>> pts_q;
    bool pic_open = false; Pic cur{};
    std::deque<Pic> waiting; std::vector<Pic> decoded; std::vector<int> groupless;
    bool dec_seq = false; unsigned dec_size = 0;
    std::deque<std::pair<uint64_t, unsigned>> seqs;   // sequence headers, queued in stream order for the decoder
    int older = -1, newer = -1; unsigned older_size = 0, newer_size = 0;
    std::vector<Expect> expect;                       // per picture id, as decoded
    int ids = 0, finished = 0;
    uint64_t map_scr = 0; uint32_t map_clock = 0; uint64_t pack_scr = 0; bool pack_open = false;
    uint64_t old_scr = 0, mapped_at = 0; uint32_t old_clock = 0;   // the mapping before the last, and when that came
    int64_t period() const { return PERIOD[rate & 15]; }
    void flush(int next_id) {
        waiting.clear(); decoded.clear(); pts_q.clear(); groupless.clear(); seqs.clear(); pic_open = false;
        have_seq = false; gop_base = -1; code = -1; shift = 0xffffffff; older = newer = -1; dec_seq = false; pack_open = false;
        ids = finished = next_id; expect.resize(size_t(next_id));
    }
    void byte(uint8_t b, bool has_pts, uint64_t pts) {
        if (has_pts) pts_q.push_back({es_pos, pts});
        const uint64_t here = es_pos++;
        if (pic_open && here == cur.start + 6) cur.broken = b == 0;
        shift = shift << 8 | b;
        if (code >= 0 && hdr.size() < 8) { hdr.push_back(b); if (hdr.size() == 8 || (code == 0 && hdr.size() == 2)) header(); }
        if ((shift & 0xffffff00) == 0x100) {
            const int c = int(shift & 0xff);
            if (c <= 0xaf && c != 0) return;
            if (pic_open && (c == 0 || c == 0xb3 || c == 0xb8 || c == 0xb7)) finish();
            code = c; hdr.clear(); code_at = here - 3;
        }
    }
    void header() {
        const uint8_t *h = hdr.data();
        if (code == 0xb3) {
            width = h[0] << 4 | h[1] >> 4; height = (h[1] & 15) << 8 | h[2]; rate = h[3] & 15;
            vbv = ((h[6] & 0x1f) << 5 | h[7] >> 3) * 2048;
            have_seq = true;
            seqs.push_back({code_at, (width + 15) / 16 << 8 | (height + 15) / 16});
        } else if (code == 0xb8) {
            tc = unsigned(h[0]) << 17 | unsigned(h[1]) << 9 | unsigned(h[2]) << 1 | h[3] >> 7;
            // The group before's pictures still untimed will never be shown: let go (decoded first, if not yet).
            for (int g : groupless) {
                for (Pic &w : waiting) if (w.id == g) w.drop = true;
                for (size_t k = 0; k < decoded.size(); ++k) if (decoded[k].id == g) { decoded.erase(decoded.begin() + long(k)); break; }
            }
            gop_base = -1; groupless.clear();
            decode();
        }
        else if (code == 0) {
            cur = Pic{ids++, unsigned(h[0] << 2 | h[1] >> 6), unsigned((h[1] >> 3) & 7), -1, code_at, false, 0, false, false};
            expect.push_back({false, -1, -1, false});
            while (!pts_q.empty() && pts_q.front().first <= code_at) {
                const auto p = pts_q.front(); pts_q.pop_front();
                if (pts_q.empty() || pts_q.front().first > code_at) cur.pts = int64_t(p.second);
            }
            pic_open = true;
        }
        code = -1;
    }
    void finish() {
        pic_open = false;
        finished = cur.id + 1;
        Pic p = cur;
        if (p.pts >= 0) {
            gop_base = p.pts - int64_t(p.tref) * period();
            for (int g : groupless) {
                for (Pic &w : waiting) if (w.id == g) w.pts = gop_base + int64_t(w.tref) * period();
                for (Pic &w : decoded) if (w.id == g) w.pts = gop_base + int64_t(w.tref) * period();
            }
            groupless.clear();
        } else if (gop_base >= 0) p.pts = gop_base + int64_t(p.tref) * period();
        else groupless.push_back(p.id);
        waiting.push_back(p);
        decode();
    }
    void decode() {
        while (decoded.size() < 3 && !waiting.empty()) {
            Pic p = waiting.front(); waiting.pop_front();
            while (!seqs.empty() && seqs.front().first < p.start) { dec_seq = true; dec_size = seqs.front().second; seqs.pop_front(); }
            p.noseq = !dec_seq; p.size = dec_size;
            Expect e{false, -1, -1, true};
            if (p.type == 1 || p.type == 2) { e.fwd = newer; older = -1; }   // the older anchor goes as an I or P picture starts
            if (!p.noseq) {
                if (p.type == 1) e.ok = true;
                else if (p.type == 2) e.ok = newer >= 0 && newer_size == p.size;   // (the anchors there: whether it decodes is the parser's)
                else if (p.type == 3) { e.ok = newer >= 0 && older >= 0 && newer_size == p.size && older_size == p.size; e.fwd = older; e.bwd = newer; }
                if (p.type == 2) e.fwd = newer;
                if (e.ok && !p.broken && (p.type == 1 || p.type == 2)) { older = newer; older_size = newer_size; newer = p.id; newer_size = p.size; }
            }
            expect[size_t(p.id)] = e;
            if (!p.drop) decoded.push_back(p);
        }
    }
    // The picture a period shows: of those the part's decoder has finished, the earliest time (-1 for none);
    // on a tie the first in decode order.
    int choose(const std::vector<uint64_t> &done, uint64_t by) const {
        int best = -1; int64_t t = 0;
        for (const Pic &p : decoded) if (size_t(p.id) < done.size() && done[size_t(p.id)] && done[size_t(p.id)] <= by && p.pts >= 0 && (best < 0 || p.pts < t)) { best = p.id; t = p.pts; }
        return best;
    }
    const Pic *find(int id) const { for (const Pic &p : decoded) if (p.id == id) return &p; return nullptr; }
    void shown(int id) {
        for (size_t k = 0; k < decoded.size(); ++k) if (decoded[k].id == id) { decoded.erase(decoded.begin() + long(k)); break; }
        decode();
    }
    bool room() const {
        uint64_t first = es_pos;
        for (const Pic &p : waiting) if (p.start < first) first = p.start;
        if (pic_open && cur.start < first) first = cur.start;
        return !have_seq || es_pos - first < vbv;
    }
    std::pair<int64_t, unsigned> run() const {
        std::vector<int64_t> t;
        for (const Pic &p : waiting) if (p.pts >= 0) t.push_back(p.pts);
        for (const Pic &p : decoded) if (p.pts >= 0) t.push_back(p.pts);
        if (t.empty()) return {-1, 0};
        std::sort(t.begin(), t.end());
        int64_t newest = t[0]; unsigned after = 0;
        for (size_t k = 1; k < t.size() && std::llabs(t[k] - newest - period()) <= 2; ++k) { newest = t[k]; ++after; }
        return {newest, after};
    }
    // (the run's answer is taken at the clock edge before it shows: a mapping given at that edge is not in it)
    unsigned a0(int64_t pts, uint64_t answered) const {
        const bool before = mapped_at + 1 == answered;
        const uint64_t ms = before ? old_scr : map_scr; const uint32_t mc = before ? old_clock : map_clock;
        const int64_t d = int64_t((uint64_t(pts) - ms) & ((1ull << 33) - 1));
        const int64_t sd = d >= (1ll << 32) ? d - (1ll << 33) : d;
        return (uint32_t(int64_t(mc) * 32 + sd / 4) >> 5) & 0x7fff;
    }
};

void run(uint32_t seed) {
    std::printf("seed %u:\n", seed);
    noise = seed;
    // The stream: clips one after another, a flush now and then (in a clip or between two).
    std::vector<Byte> in;
    uint64_t base = 200000;
    long planned_flushes = 0, untimed = 0, repeats = 0, exact = 0, never_timed = 0;
    uint64_t last_pts = 0;
    bool dropped_last = false;
    for (int k = 0; k < 24; ++k) {
        // (often 23.976 then 60 frames a second and back: a period so much shorter that two come at once)
        const int rate = chance(3) ? (k % 2 ? 1 : 8) : range(1, 8);
        Clip c = clip(rate, base, k == 23);
        base += 2000000;
        // (half of them inside a picture's start code: the code is cut, and is none)
        size_t flush_at = chance(3) ? size_t(range(0, int(c.es.size()) - 1)) : SIZE_MAX;
        if (flush_at != SIZE_MAX && !c.pic_times.empty() && chance(2)) flush_at = c.pic_times[size_t(range(0, int(c.pic_times.size()) - 1))].at + size_t(range(1, 3));
        // Packets: a PTS with the payload's first byte, for the first picture start code beginning in it (most of the time).
        size_t pos = 0, pi = 0;
        while (pos < c.es.size()) {
            size_t len = std::min(c.es.size() - pos, size_t(range(40, 1500)));
            {   // at most one picture's code begins in a packet (a disc's pictures are larger than its packets)
                size_t q = pi; while (q < c.pic_times.size() && c.pic_times[q].at < pos) ++q;
                if (q < c.pic_times.size() && c.pic_times[q].at < pos + len) {
                    ++q;
                    if (q < c.pic_times.size() && c.pic_times[q].at < pos + len) len = c.pic_times[q].at - pos;
                }
            }
            if (chance(3)) {   // a packet ending where a picture's code begins (the next one's time at the code's own byte)
                size_t q = pi; while (q < c.pic_times.size() && c.pic_times[q].at <= pos) ++q;
                if (q < c.pic_times.size() && c.pic_times[q].at - pos <= 1500) len = c.pic_times[q].at - pos;
            }
            Byte first{c.es[pos], false, 0, true, (base + pos) & ((1ull << 33) - 1), pos == flush_at};
            while (pi < c.pic_times.size() && c.pic_times[pi].at < pos) ++pi;
            if (pi < c.pic_times.size() && c.pic_times[pi].at < pos + len) {
                // (A group's last picture keeps its time, so each group is timed; and no two in a row lose theirs:
                // three decoded and waiting for a time would hold the decoder, as in the model.)
                bool keep = !chance(4) || dropped_last;
                for (size_t q = pi; q < c.pic_times.size() && c.pic_times[q].at < pos + len; ++q) keep = keep || c.pic_times[q].last;
                if (c.pic_times[pi].never) { keep = false; --untimed; ++never_timed; }
                if (keep) { first.pts = true; first.pts_v = chance(12) && last_pts ? last_pts : c.pic_times[pi].pts; last_pts = first.pts_v; ++(first.pts_v == c.pic_times[pi].pts ? exact : repeats); }
                else ++untimed;
                dropped_last = !keep && !c.pic_times[pi].never;
            } else if (chance(40) && pi < c.pic_times.size() && !c.pic_times[pi].never) { first.pts = true; first.pts_v = c.pic_times[pi].pts; }   // a stamp ahead of its picture
            in.push_back(first);
            for (size_t q = pos + 1; q < pos + len; ++q) in.push_back({c.es[q], false, 0, false, 0, q == flush_at});
            pos += len;
        }
        planned_flushes += flush_at != SIZE_MAX;
    }

    Vcdi_fmv_ctrl top;
    Twin tw;
    auto clock = [&]() { top.clk = 1; top.eval(); top.clk = 0; top.eval(); };
    top.reset = 1; top.flush = 0; top.clear_shown = 0; top.display_on = 0; top.display_off = 0; top.display_step = 0; top.field_start = 0; top.clock_given = 0; top.pack = 0;
    top.es_in_valid = 0; top.es_out_ready = 1; top.pic_valid = 0; top.pic_done = 0; top.run_req = 0;
    clock(); clock(); top.reset = 0;

    // The bench's decoder: reads the stream as the part passes it on, and takes a while for each picture.
    struct Fake {
        uint32_t shift = 0xffffffff; int code = -1; std::vector<uint8_t> hdr;
        bool have_seq = false; unsigned mbw = 1, mbh = 1;
        int state = 0;                   // 0 reading, 1 asking, 2 decoding (to the next end code), 3 finishing
        unsigned tref = 0, type = 0; int wait = 0, delay = 0, id = -1; bool noseq = false, decodable = false, broken = false;
    } fk;
    std::deque<uint8_t> fifo;
    std::vector<uint64_t> done;           // when the bench's decoder finished each picture (0: not yet)
    const bool nolag = std::getenv("CTRL_NOLAG") != nullptr;
    int store_pic[7] = {-1, -1, -1, -1, -1, -1, -1};
    int ids = 0;
    long wrong_refs = 0, wrong_store = 0, show_bad = 0, shows = 0, empties = 0, noseq_pics = 0, noseq_shown = 0;
    long room_yes = 0, room_no = 0, room_reads = 0, room_bad = 0, runs = 0, run_bad = 0, flushes = 0, b_with_refs = 0;
    size_t at = 0, packed = SIZE_MAX;
    int go_id = -1;
    struct Given { int id; unsigned type; bool ok; int fwd, bwd; };
    std::vector<Given> part_refs;
    uint64_t now = 0, last_go = 0, last_show = 0, last_took = 0;
    long settled_checks = 0, settled_bad = 0;
    bool displaying = false;
    // The picture shown, and the one on the plane, there or not: as each picture shown says, gone when cleared, the plane a field behind.
    bool shown_there = false, plane_there = false, cleared = false, fielded = false; long clears = 0, clears_shown = 0, planes_emptied = 0, there_bad = 0;
    // A step: one picture, waited for, and the periods stopped. When it was asked, since when the decoder has had
    // it ready, and until when one called off may still come (its scan of the table under way).
    bool step_want = false; uint64_t step_ready = 0, step_gone = 0; long steps = 0, steps_shown = 0, steps_late = 0, steps_waited = 0, step_bad = 0; bool step_had_none = false;
    uint64_t last_tick = 0; long double_ticks = 0;
    const uint64_t TICK_LATE = 400;
    bool acc_on = false; int64_t acc = 0; std::deque<uint64_t> ticks; long tick_bad = 0; uint64_t tick_worst = 0;
    for (; now < 60000000ull; ) {
        ++now;
        // Inputs.
        if (at < in.size() && in[at].flush_before) {
            top.display_on = top.display_off = top.display_step = top.field_start = top.clock_given = top.run_req = top.pack = 0;
            top.es_in_valid = top.pic_valid = top.pic_done = 0;
            top.clear_shown = 0; top.flush = 1; clock(); top.flush = 0; cleared = fielded = false;
            tw.flush(ids); fk = Fake{}; fifo.clear(); ++flushes; in[at].flush_before = false; displaying = false; step_want = false; step_gone = 0;
            acc_on = false; ticks.clear();   // (a flush clears a period not yet shown)
            continue;
        }
        const bool feed = at < in.size() && top.room && !chance(3);   // as a driver: while there is room
        top.es_in_valid = feed;
        if (feed) { top.es_in_data = in[at].b; top.es_in_pts_valid = in[at].pts; top.es_in_pts = in[at].pts_v; }
        top.pack = at < in.size() && in[at].pack && packed != at;
        if (top.pack) { top.scr = in[at].scr; packed = at; }
        top.display_on = !displaying && now > 300000 && chance(2000);
        top.display_off = displaying && chance(400000);
        // (a step while the display runs, now and then, and a few one after another while it does not)
        top.display_step = !top.display_on && !top.display_off && !step_want && now > 300000 && chance(displaying ? 300000 : 1500);
        top.field_start = now % 20000 == 0;
        top.clear_shown = chance(100000);
        // (the driver's clock now and then, and now and then in a pack's own clock)
        top.clock_given = now % 7000 == 0 || (top.pack && chance(4)); top.clock_value = rnd() & 0x7fff;
        top.run_req = chance(500);
        if (fk.state == 1 && fk.delay) --fk.delay;
        top.pic_valid = fk.state == 1 && !fk.delay; top.pic_type = fk.type; top.pic_tref = fk.tref; top.pic_noseq = fk.noseq;
        top.mbw = fk.mbw; top.mbh = fk.mbh;
        // (not while a period's scan of the table may be going by: which side of it the picture falls is the
        // part's own timing, and the bench could not always tell which it showed)
        top.pic_done = fk.state == 3 && fk.wait == 0 && !(last_tick && now - last_tick <= TICK_LATE); top.pic_decoded = fk.decodable;
        top.eval();

        // What the part did this clock.
        if (fielded) { planes_emptied += plane_there && !shown_there; plane_there = shown_there; }
        if (cleared) shown_there = false; else if (top.show) shown_there = top.shown_valid;
        if ((bool(top.shown_valid) != shown_there || bool(top.plane_valid) != plane_there) && ++there_bad <= 5)
            std::printf("     at %llu: shown %d plane %d, twin %d %d\n", (unsigned long long)now, int(top.shown_valid), int(top.plane_valid), shown_there, plane_there);
        if (top.clear_shown) { ++clears; clears_shown += shown_there; }
        const bool show_cleared = cleared && top.show;     // (a picture shown in the clock of a clear: shown, and gone)
        cleared = top.clear_shown; fielded = top.field_start;
        if (top.pic_valid && top.pic_go) {
            const int id = ids++;
            last_go = now;
            fk.state = 2; fk.id = id;
            fk.wait = chance(6) && !nolag ? range(400, 90000) : range(20, 400);   // now and then longer than a period
            fk.decodable = !fk.noseq && (fk.type == 1 || ((fk.type == 2 || fk.type == 3) && top.pic_refs_ok && !fk.broken));
            if (fk.noseq) ++noseq_pics;
            else {
                // The pictures it is given (compared with the twin's once the twin has decoded it).
                part_refs.push_back({id, fk.type, bool(top.pic_refs_ok), store_pic[top.fwd_store], store_pic[top.bwd_store]});
                if (fk.type == 3 && top.pic_refs_ok) ++b_with_refs;
                go_id = id;
            }
        }
        if (top.show || top.empty) {
            if (top.show) last_show = now;
            // Each period after the twin's tick by the sequencer's work in hand (a picture's end and a header,
            // up to ~200 clocks) and its scan of the table, one for one.
            while (!ticks.empty() && now - ticks.front() > TICK_LATE) { if (++tick_bad <= 5) std::printf("     tick at %llu: no period\n", (unsigned long long)ticks.front()); ticks.pop_front(); }
            const bool stepped = ticks.empty() && top.show && (step_want || (step_gone && now - step_gone <= TICK_LATE));
            if (stepped) {
                ++steps_shown; if (step_had_none) ++steps_waited;
                if (!step_ready && step_want && ++step_bad <= 5) std::printf("     step shown at %llu with the decoder still behind\n", (unsigned long long)now);
                step_want = false; step_gone = 0; step_ready = 0;
            } else if (ticks.empty()) { if (++tick_bad <= 5) std::printf("     period at %llu: no tick of the twin's before it\n", (unsigned long long)now); }
            else { tick_worst = std::max(tick_worst, now - ticks.front()); ticks.pop_front(); }
            const int want = tw.choose(done, now);
            int got = -1;
            if (top.show) {
                ++shows;
                if (show_cleared) got = want;
                else if (top.shown_valid) got = store_pic[top.shown_store];
                else {   // a picture with nothing to decode it in: the twin's must be one too
                    const Pic *p = tw.find(want);
                    got = p && p->noseq ? want : -9;
                    ++noseq_shown;
                }
            } else ++empties;
            if (got != want && ++show_bad <= 5) std::printf("     period at %llu: part %s %d, twin %d\n", (unsigned long long)now, top.show ? "shows" : "empty", got, want);
            if (got >= 0) tw.shown(got);
        }
        if (top.run_done) {
            ++runs;
            const auto r = tw.run();
            const bool same = (r.first >= 0) == bool(top.run_any) && (r.first < 0 || (top.run_a4 == r.second && top.run_a0 == tw.a0(r.first, now)));
            if (!same && ++run_bad <= 5) std::printf("     run: twin %lld+%u (%04x), part %d +%u %04x\n", (long long)r.first, r.second, r.first >= 0 ? tw.a0(r.first, now) : 0, top.run_any, top.run_a4, top.run_a0);
        }
        // (when the part has started just the pictures the twin has decoded: the twin decodes at once)
        // Settled, and no byte for two clocks: the registers are the twin's (which takes each byte at once).
        if (top.settled && now - last_took >= 2) {
            ++settled_checks;
            const unsigned tc = unsigned(top.tc_drop) << 24 | unsigned(top.tc_h) << 19 | unsigned(top.tc_m) << 13 | 1u << 12 | unsigned(top.tc_s) << 6 | unsigned(top.tc_p);
            const unsigned twtc = (tw.tc & ~(1u << 12)) | 1u << 12;
            if ((bool(top.have_seq) != tw.have_seq || tc != twtc || (tw.have_seq && (top.width != tw.width || top.height != tw.height || top.rate != tw.rate))) && ++settled_bad <= 5)
                std::printf("     settled at %llu: sequence %d %ux%u rate %u, twin %d %ux%u rate %u\n", (unsigned long long)now, int(top.have_seq), unsigned(top.width), unsigned(top.height), unsigned(top.rate),
                            int(tw.have_seq), tw.width, tw.height, tw.rate);
        }
        if (last_go != now && top.settled && now - last_took >= 2 && (tw.waiting.empty() ? tw.finished == ids : tw.waiting.front().id == ids)) { ++room_reads; ++(top.room ? room_yes : room_no); if (bool(top.room) != tw.room() && ++room_bad <= 3) {
            uint64_t first = tw.es_pos; for (const Pic &p : tw.waiting) if (p.start < first) first = p.start;
            std::printf("     room at %llu: part %d, twin %d (es_pos %llu, first waiting %llu, open %d at %llu, vbv %u; %zu waiting, %zu decoded, decoder %d)\n", (unsigned long long)now, top.room, tw.room(),
                        (unsigned long long)tw.es_pos, (unsigned long long)first, tw.pic_open, (unsigned long long)tw.cur.start, tw.vbv, tw.waiting.size(), tw.decoded.size(), fk.state);
            std::printf("       waiting:"); for (const Pic &p : tw.waiting) std::printf(" %d@%llu%s", p.id, (unsigned long long)p.start, p.drop ? "d" : ""); std::printf("\n       decoded:");
            for (const Pic &p : tw.decoded) std::printf(" %d(pts %lld)", p.id, (long long)p.pts); std::printf("\n       part has asked for %d; fifo %zu\n", ids, fifo.size());
        } }

        // The twin, the same clock (the driver's clock before a pack in the same clock, as the part).
        if (top.clock_given && tw.pack_open) { tw.old_scr = tw.map_scr; tw.old_clock = tw.map_clock; tw.mapped_at = now; tw.map_scr = tw.pack_scr; tw.map_clock = top.clock_value; tw.pack_open = false; }
        if (top.pack) { tw.pack_scr = top.scr; tw.pack_open = true; }
        const bool took = top.es_in_valid && top.es_in_ready;
        if (took) last_took = now;
        if (took) tw.byte(top.es_in_data, top.es_in_pts_valid, top.es_in_pts);
        if (top.es_out_valid) fifo.push_back(top.es_out_data);
        if (top.display_off || top.display_step) displaying = false;
        if (top.display_on) displaying = true;
        if (step_want && (top.display_on || top.display_off)) { step_want = false; step_gone = now; step_ready = 0; }
        // A step's picture: three decoded or all there are, one of them with a time, and none being decoded.
        {
            size_t in_hand = 0; bool timed = false;
            for (const Pic &p : tw.decoded) if (size_t(p.id) < done.size() && done[size_t(p.id)] && done[size_t(p.id)] < now) { ++in_hand; timed = timed || p.pts >= 0; }
            const bool ready = timed && fk.state < 2 && (in_hand == 3 || (in_hand == tw.decoded.size() && tw.waiting.empty() && tw.finished == ids));   // (ids: those never to be shown too)
            if (!step_want || !ready) step_ready = 0; else if (!step_ready) step_ready = now;
            if (step_ready && now - step_ready == TICK_LATE && ++steps_late <= 5) std::printf("     step not shown at %llu, ready since %llu\n", (unsigned long long)now, (unsigned long long)step_ready);
            if (top.display_step) { step_want = true; ++steps; step_had_none = !ready; }
        }
        // The period clock, as the twin has it: 90 kHz ticks counted on this clock, from 20 ms before the
        // first period at display-on.
        {
            const int64_t per = int64_t(top.period90) * HZ;
            if (top.display_on && !acc_on) { acc_on = true; acc = per - 1800 * HZ; }
            else if (acc_on && top.period90) {
                if (acc + 90000 >= per) { acc += 90000 - per; if (last_tick && now - last_tick < 1000) ++double_ticks; ticks.push_back(now); last_tick = now; } else acc += 90000;
            }
            if (top.display_off || top.display_step) acc_on = false;
        }
        clock();
        if (took) ++at;
        if (go_id >= 0) {   // the store the part gave it (a register: after the clock)
            const int id = go_id; go_id = -1;
            const int cs = top.cur_store;
                const bool clash = (top.shown_valid && top.shown_store == cs) || (top.plane_valid && top.plane_store == cs)
                    || (fk.type != 1 && top.pic_refs_ok && (top.fwd_store == cs || top.bwd_store == cs))
                    || std::any_of(tw.decoded.begin(), tw.decoded.end(), [&](const Pic &p) { return p.id != id && p.id == store_pic[cs]; });
                if (clash && ++wrong_store <= 5) std::printf("     picture %d into store %d, which holds %d still wanted\n", id, cs, store_pic[cs]);
                store_pic[cs] = id;
        }

        // The bench's decoder reads on.
        while (!fifo.empty() && (fk.state == 0 || fk.state == 2)) {
            const uint8_t b = fifo.front(); fifo.pop_front();
            fk.shift = fk.shift << 8 | b;
            if (fk.code >= 0 && fk.hdr.size() < 4) {
                fk.hdr.push_back(b);
                if (fk.code == 0xb3 && fk.hdr.size() == 3) {
                    const unsigned w = fk.hdr[0] << 4 | fk.hdr[1] >> 4, h = (fk.hdr[1] & 15) << 8 | fk.hdr[2];
                    fk.have_seq = true; fk.mbw = (w + 15) / 16; fk.mbh = (h + 15) / 16; fk.code = -1;
                } else if (fk.code == 0 && fk.hdr.size() == 3) {
                    fk.tref = fk.hdr[0] << 2 | fk.hdr[1] >> 6; fk.type = (fk.hdr[1] >> 3) & 7; fk.broken = fk.hdr[2] == 0;
                    fk.noseq = !fk.have_seq; fk.state = 1; fk.code = -1;
                    fk.delay = chance(5) && !nolag ? range(1, 60000) : 0;   // now and then the decoder comes to it late
                    break;
                }
            }
            if ((fk.shift & 0xffffff00) == 0x100) {
                const int c = int(fk.shift & 0xff);
                if (c <= 0xaf && c != 0) continue;
                fk.code = c; fk.hdr.clear();
                if (fk.state == 2) { fk.state = 3; break; }   // the picture's end: its header waits
            }
        }
        if (fk.state == 3) { if (fk.wait > 0) --fk.wait; else if (top.pic_done) { fk.state = 0; if (done.size() <= size_t(fk.id)) done.resize(size_t(fk.id) + 1); done[size_t(fk.id)] = now; } }
        if (at == in.size() && fifo.empty() && fk.state == 0 && now - last_show > 600000) break;
    }
    std::printf("     %zu bytes in %llu clocks: %d pictures (%ld with no sequence, %ld of those shown, %ld B with references), %ld flushes, %ld packets with a picture and no PTS, %ld in groups with none;\n"
                "     %ld shown, %ld empty, %ld times repeated, %ld exact; %ld runs read, %ld room reads\n",
                in.size(), (unsigned long long)now, ids, noseq_pics, noseq_shown, b_with_refs, flushes, untimed, never_timed, shows, empties, repeats, exact, runs, room_reads);
    if (std::getenv("CTRL_DUMP")) {
        for (const Pic &q : tw.decoded) std::printf("     twin decoded %d type %u tref %u pts %lld done %d noseq %d\n", q.id, q.type, q.tref, (long long)q.pts, size_t(q.id) < done.size() && done[size_t(q.id)], q.noseq);
        for (const Pic &q : tw.waiting) std::printf("     twin waiting %d type %u tref %u pts %lld\n", q.id, q.type, q.tref, (long long)q.pts);
        std::printf("     at %zu of %zu, room %d, fk state %d delay %d, stalls %u/%u, displaying %d, ids %d\n", at, in.size(), top.room, fk.state, fk.delay, top.stalls_table, top.stalls_store, displaying, ids);
    }
    check("the whole stream went through", at == in.size() && flushes == planned_flushes);
    check("the parser's pictures are the table's, in order", !top.pairing_error);
    long compared = 0;
    for (const Given &g : part_refs) {
        if (size_t(g.id) >= tw.expect.size() || !tw.expect[size_t(g.id)].known) continue;   // (dropped by a flush)
        const Expect &e = tw.expect[size_t(g.id)];
        ++compared;
        bool ok = g.type == 1 || g.ok == e.ok;
        if (e.ok && g.type == 2) ok = ok && g.fwd == e.fwd;
        if (e.ok && g.type == 3) ok = ok && g.fwd == e.fwd && g.bwd == e.bwd;
        if (!ok && ++wrong_refs <= 5) std::printf("     picture %d (type %u): references %d (%d, %d), twin %d (%d, %d)\n", g.id, g.type, g.ok, g.fwd, g.bwd, e.ok, e.fwd, e.bwd);
    }
    std::printf("     references compared for %ld pictures\n", compared);
    check("references as the twin's, from the right stores", wrong_refs == 0, std::to_string(wrong_refs));
    std::printf("     %ld clears, %ld of a picture shown; the plane emptied %ld times\n", clears, clears_shown, planes_emptied);
    check("the picture shown gone when cleared, and off the plane at the next field", there_bad == 0 && planes_emptied > 0, std::to_string(there_bad));
    check("no picture decoded into a store still wanted", wrong_store == 0, std::to_string(wrong_store));
    for (uint64_t t : ticks) if (now - t > TICK_LATE && ++tick_bad <= 5) std::printf("     tick at %llu: no period\n", (unsigned long long)t);
    std::printf("     each period at most %llu clocks after the twin's tick; %ld periods at once\n", (unsigned long long)tick_worst, double_ticks);
    check("each period at the twin's clock", tick_bad == 0, std::to_string(tick_bad));
    check("each period shows the twin's picture", show_bad == 0, std::to_string(show_bad));
    std::printf("     %ld steps, %ld shown (%ld of them waited for)\n", steps, steps_shown, steps_waited);
    check("each step shows one picture, once the decoder is ahead", step_bad == 0 && steps_late == 0 && steps_shown > 3,
          std::to_string(step_bad) + " early, " + std::to_string(steps_late) + " late, " + std::to_string(steps_shown) + " shown");
    all_waited += steps_waited;
    check("the run as the twin's", run_bad == 0, std::to_string(run_bad) + " of " + std::to_string(runs));
    check("room as the twin's", room_bad == 0, std::to_string(room_bad) + " of " + std::to_string(room_reads));
    check("settled: the sequence registers as the twin's", settled_bad == 0 && settled_checks > 1000, std::to_string(settled_bad) + " of " + std::to_string(settled_checks));
    check("room read both ways", room_yes && room_no, std::to_string(room_yes) + " with room, " + std::to_string(room_no) + " without");
    check("no stalls for the table or a store", top.stalls_table == 0 && top.stalls_store == 0);
    check("the stream covered every kind", never_timed && repeats && noseq_pics && noseq_shown && untimed && shows && empties && runs && b_with_refs);
}

}  // namespace

int main(int argc, char **argv) {
    Verilated::commandArgs(argc, argv);
    if (const char *seed = std::getenv("CTRL_SEED")) run(uint32_t(std::strtoul(seed, nullptr, 0)));
    else for (uint32_t seed : {270u, 151u, 155u, 187u, 34u, 216u, 234u, 292u}) run(seed);   // (each found something once)
    if (!std::getenv("CTRL_SEED")) check("steps asked before there was a picture", all_waited > 10, std::to_string(all_waited));
    return failures ? 1 : 0;
}

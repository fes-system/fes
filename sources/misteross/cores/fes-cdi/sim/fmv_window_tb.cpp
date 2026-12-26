// SPDX-License-Identifier: GPL-3.0-or-later
// cdi_fmv_window against a twin of the window's rules (the board model's),
// over fields of the MCD212's timing (768 or 720 pixels a line, 280 or 240
// lines, a pixel every second clock or now and then later), windows and
// picture offsets at random (empty, past the picture, past the screen, over
// the whole screen), pictures of every size in seven stores (and sizes past
// their stores, as a refused sequence header leaves), a memory that
// answers the window's reads with a random latency, taking a burst while
// the last one's words are still to come. The registers and the
// picture given change at any clock; the window takes them at a field's
// start, some fields straight after a line, with a fetch under way. The
// stores not shown are rewritten while the window reads. Six seeds, each a
// run of its own (WINDOW_SEED for one).
//
// Checks: every shown pixel of every field, in the clock it is shown: the
// switch's output is the twin's plane pixel where ext_video is high and the
// MCD212's own elsewhere (and the MCD212's own outside shown pixels);
// field_start a clock after vsync rises; no read outside the field's store;
// `late` never set with a memory fast enough. Then the widest picture with a
// memory far away: every line in time. Then fields with a memory too
// slow: `late` set, and each line the twin's pixels until it shows the
// border, the border from there on.
//
// Prints PASS <name> or FAIL <name>: <detail> per check; exits 1 on a failure.
#include "Vcdi_fmv_window.h"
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
void check(const std::string &name, bool ok, const std::string &detail = "") {
    if (ok) std::printf("PASS %s\n", name.c_str());
    else { std::printf("FAIL %s: %s\n", name.c_str(), detail.c_str()); ++failures; }
}
uint32_t noise = 77;
uint32_t rnd() { noise = noise * 1664525u + 1013904223u; return noise >> 8; }
int range(int lo, int hi) { return lo + int(rnd() % uint32_t(hi - lo + 1)); }
bool chance(int n) { return rnd() % uint32_t(n) == 0; }

const uint32_t MEM_WORDS = 1u << 21;
std::vector<uint16_t> mem(MEM_WORDS);
uint32_t base[7];
struct Geom { unsigned mbw = 1, mbh = 1, width = 16, height = 16; };
Geom geom[7];
uint32_t store_words(const Geom &g) { return g.mbw * g.mbh * 192; }

struct Regs { unsigned br = 0, bg = 0, bb = 0, y = 0, x = 0, h = 0, w = 0, sy = 0, sx = 0; };
struct Plane { bool valid = false; unsigned store = 0; };

// What a field shows, as the window takes it.
struct Field { bool started = false, valid = false; Regs r; Geom g; uint32_t base = 0; };

uint8_t pel(uint32_t word_at, unsigned col) { const uint16_t w = mem[word_at + col / 2]; return col & 1 ? uint8_t(w >> 8) : uint8_t(w); }
uint8_t limit(int64_t v) { const int64_t r = (v + 65536) >> 17; return uint8_t(r < 0 ? 0 : r > 255 ? 255 : r); }
uint32_t border(const Field &f) { return (f.r.br & 0xFF) << 16 | (f.r.bg & 0xFF) << 8 | (f.r.bb & 0xFF); }

// The twin: the plane's pixel at x of line L. inside: whether it is the picture's (not the border).
uint32_t plane_pixel(const Field &f, unsigned x, unsigned L, bool &inside) {
    inside = false;
    if (!f.started || !f.valid) return border(f);
    const long W = std::min<long>(f.g.width, f.g.mbw * 16), H = std::min<long>(f.g.height, f.g.mbh * 16);
    const long dy = long(L) - long(f.r.y), dx = long(x) - 2 * long(f.r.x);
    if (dy < 0 || dy >= long(f.r.h) || dx < 0 || dx >= 2 * long(f.r.w)) return border(f);
    const long py = long(f.r.sy) + dy, px = long(f.r.sx) + dx / 2;
    if (px >= W || py >= H) return border(f);
    const long q = dx & 1 ? (px + 1 < W ? px + 1 : px) : px;
    const uint32_t yrow = f.base + uint32_t(py) * f.g.mbw * 8;
    const uint32_t cbrow = f.base + f.g.mbw * f.g.mbh * 128 + uint32_t(py / 2) * f.g.mbw * 4;
    const uint32_t crrow = cbrow + f.g.mbw * f.g.mbh * 32;
    const int64_t ys = pel(yrow, unsigned(px)) + pel(yrow, unsigned(q));
    const int64_t bs = pel(cbrow, unsigned(px / 2)) + pel(cbrow, unsigned(q / 2)) - 256;
    const int64_t rs = pel(crrow, unsigned(px / 2)) + pel(crrow, unsigned(q / 2)) - 256;
    inside = true;
    return uint32_t(limit(ys * 65536 + 91881 * rs)) << 16 | uint32_t(limit(ys * 65536 - 22553 * bs - 46802 * rs)) << 8 |
           limit(ys * 65536 + 116130 * bs);
}

Vcdi_fmv_window top;
uint64_t now = 0;
// The memory: each burst's words after a latency, in order, with gaps; the next burst taken
// while up to IN_FLIGHT words are still to come, or (one_at_a_time) none.
struct Word { uint16_t data; uint64_t ready; };
std::deque<Word> burst;
const size_t IN_FLIGHT = 48;
bool one_at_a_time = false;
int lat_lo = 1, lat_hi = 12;
long reads_outside = 0;
Field field;                        // the field being shown
Field before;                       // the one before (a burst asked as the field was taken may be its)
uint64_t taken_at = 0;
uint64_t asked_at = 0;              // when the burst being asked was first asked
bool asking = false;
std::string outside_detail;

// The inputs given in a clock, the picture given and the registers.
Regs regs;
Plane plane;

void apply() {
    top.border_r = uint16_t(regs.br); top.border_g = uint16_t(regs.bg); top.border_b = uint16_t(regs.bb);
    top.win_y = uint16_t(regs.y); top.win_x = uint16_t(regs.x); top.win_h = uint16_t(regs.h); top.win_w = uint16_t(regs.w);
    top.src_y = uint16_t(regs.sy); top.src_x = uint16_t(regs.sx);
    top.plane_valid = plane.valid; top.plane_store = plane.store & 7;
    const Geom &g = geom[plane.store];
    top.plane_mbw = g.mbw; top.plane_mbh = g.mbh; top.plane_width = g.width; top.plane_height = g.height;
}

// A store's picture at random (its layout and size, its pels).
void fill_store(unsigned s) {
    Geom &g = geom[s];
    do { g.mbw = unsigned(range(1, 31)); g.mbh = unsigned(range(1, 31)); } while (g.mbw * g.mbh > 1023);
    if (chance(2)) { g.mbw = 22; g.mbh = chance(2) ? 18 : 15; }
    g.width = g.mbw * 16 - unsigned(chance(2) ? range(0, 15) : 0);
    g.height = g.mbh * 16 - unsigned(chance(2) ? range(0, 15) : 0);
    // (a size past the stores', as a sequence header the parser refused leaves it: the stores' size is shown)
    if (chance(8)) g.width = unsigned(range(int(g.mbw) * 16 + 1, 4095));
    if (chance(8)) g.height = unsigned(range(int(g.mbh) * 16 + 1, 4095));
    for (uint32_t k = 0; k < store_words(g); ++k) mem[base[s] + k] = uint16_t(rnd());
}

Regs random_regs() {
    Regs r;
    r.br = rnd() & 0xFFFF; r.bg = rnd() & 0xFFFF; r.bb = rnd() & 0xFFFF;
    switch (range(0, 9)) {
    case 8: case 9: r.y = unsigned(range(0, 40)); r.x = unsigned(range(0, 40)); r.h = unsigned(range(200, 300));
            r.w = unsigned(range(300, 384)); r.sy = unsigned(range(0, 8)); r.sx = unsigned(range(0, 8)); break;
    case 0: r.y = unsigned(range(0, 30)); r.x = unsigned(range(0, 30)); r.h = unsigned(range(220, 290));
            r.w = unsigned(range(340, 384)); r.sy = unsigned(range(0, 3)); r.sx = unsigned(range(0, 3)); break;   // the screen
    case 1: r.y = unsigned(range(0, 8)); r.x = 0; r.h = unsigned(range(260, 300)); r.w = unsigned(range(352, 400));
            r.sy = unsigned(range(0, 3)); r.sx = 0; break;                                       // past the picture
    case 2: r.y = 0; r.x = 0; r.h = 1; r.w = 0; r.sy = 0; r.sx = 0; break;                       // empty
    case 3: r.y = rnd() & 0xFFFF; r.x = rnd() & 0xFFFF; r.h = rnd() & 0xFFFF; r.w = rnd() & 0xFFFF;
            r.sy = rnd() & 0xFFFF; r.sx = rnd() & 0xFFFF; break;                                 // anything
    default: r.y = unsigned(range(0, 300)); r.x = unsigned(range(0, 400)); r.h = unsigned(range(0, 300));
             r.w = unsigned(range(0, 420)); r.sy = unsigned(chance(4) ? range(0, 600) : range(0, 40));
             r.sx = unsigned(chance(4) ? range(0, 600) : range(0, 40)); break;
    }
    return r;
}

// Counts.
long pixels = 0, inside_px = 0, inside_odd = 0, inside_clamp = 0, border_px = 0, ext_px = 0, bad = 0, fs_bad = 0;
long late_lines = 0, late_bad = 0, fields_valid = 0, mid_changes = 0, size_mismatch = 0, size_past = 0, fetch_at_take = 0;
std::string first_bad, first_late_bad;

// One clock: the inputs given, the outputs seen, the edge.
struct Video { bool pixel_ce = false, hblank = true, vblank = true, vsync = false; };
bool slow = false;
bool vsync_was = true;              // (as the window has it from reset: a vsync high then is no field's start)
long take_in = -1;                  // clocks until the window takes the field (2 after vsync rises)
long fs_due = -1;
bool line_broken = false;
unsigned cur_x = 0, cur_L = 0;
uint64_t last_shown = 0;
bool in_field_lines = false;

void clock(const Video &v) {
    // The registers and the picture given change at random.
    if (!slow && chance(20000)) { regs = random_regs(); ++mid_changes; }
    // (and, as the decoder gives its plane, in the clock the window takes it)
    if (!slow && take_in == 0 && chance(2)) { plane.valid = !chance(6); plane.store = unsigned(range(0, 6)); }
    if (!slow && take_in == 0 && chance(2)) regs = random_regs();
    if (!slow && take_in == 0 && chance(3)) { regs.y = unsigned(range(0, 20)); regs.h = 600; regs.sy = 0; regs.sx = 0; regs.w = 300; }   // (past the screen's last line)
    if (!slow && chance(30000)) { plane.valid = !chance(6); plane.store = unsigned(range(0, 6)); }
    // A store neither shown nor given is rewritten now and then.
    if (chance(40000)) {
        const unsigned s = unsigned(range(0, 6));
        if (!(field.valid && field.base == base[s]) && !(plane.store == s)) fill_store(s);
    }
    apply();
    top.pixel_ce = v.pixel_ce; top.hblank = v.hblank; top.vblank = v.vblank; top.vsync = v.vsync;
    const bool ext = chance(3) ? false : true;
    top.ext_video = ext;
    const uint32_t in_rgb = rnd() & 0xFFFFFF;
    top.in_red = uint8_t(in_rgb >> 16); top.in_green = uint8_t(in_rgb >> 8); top.in_blue = uint8_t(in_rgb);
    top.rd_ack = 0; top.rd_valid = 0;
    top.clk = 0; top.eval();
    // The memory.
    if (top.rd_req && !asking) { asking = true; asked_at = now; }
    if (top.rd_req && (one_at_a_time ? burst.empty() : burst.size() + top.rd_len <= IN_FLIGHT) && !chance(3)) {
        top.rd_ack = 1;
        const uint64_t ready = now + 1 + uint64_t(range(lat_lo, lat_hi));
        const uint32_t lo = field.base, hi = field.base + store_words(field.g);
        for (unsigned k = 0; k < top.rd_len; ++k) {
            const uint32_t a = (top.rd_addr + k) & 0xFFFFFF;
            const bool before_ok = asked_at <= taken_at + 1 && before.valid && a >= before.base && a < before.base + store_words(before.g);
            if ((!field.valid || a < lo || a >= hi) && !before_ok) {
                if (!reads_outside++) { char b[160]; std::snprintf(b, sizeof b, "word %06x, store %06x-%06x, at %llu", a, lo, hi, (unsigned long long)now); outside_detail = b; }
            }
            burst.push_back({a < MEM_WORDS ? mem[a] : uint16_t(0), ready});
        }
        asking = false;
    }
    if (!burst.empty() && burst.front().ready <= now && !chance(4)) { top.rd_valid = 1; top.rd_data = burst.front().data; burst.pop_front(); }
    top.eval();

    // field_start: a clock after vsync rises.
    if (fs_due == 0 ? !top.field_start : top.field_start) { if (!fs_bad++) std::printf("field_start wrong at %llu\n", (unsigned long long)now); }
    // The window takes the field in the clock after field_start.
    if (take_in == 0) {
        before = field; taken_at = now;
        field.started = true; field.valid = plane.valid; field.r = regs; field.g = geom[plane.store]; field.base = base[plane.store];
        if (field.valid) {
            ++fields_valid;
            if (field.g.width != field.g.mbw * 16) ++size_mismatch;
            if (field.g.width > field.g.mbw * 16 || field.g.height > field.g.mbh * 16) ++size_past;
        }
        // (the field before's fetch of the line after its last was just started, a line it covers)
        {
            const Field &b = before;
            const long W = std::min<long>(b.g.width, b.g.mbw * 16), H = std::min<long>(b.g.height, b.g.mbh * 16);
            const long next = long(cur_L) + 1, dy = next - long(b.r.y);
            if (b.started && b.valid && now <= last_shown + 4 && dy >= 0 && dy < long(b.r.h) && long(b.r.sy) + dy < H &&
                b.r.w != 0 && long(b.r.sx) < W) ++fetch_at_take;
        }
    }
    // The switch's output.
    const uint32_t out = uint32_t(top.red) << 16 | uint32_t(top.green) << 8 | top.blue;
    const bool shown = v.pixel_ce && !v.hblank && !v.vblank;
    if (shown) {
        bool inside;
        const uint32_t want = plane_pixel(field, cur_x, cur_L, inside);
        ++pixels;
        last_shown = now;
        const uint32_t plane_px = slow && line_broken ? border(field) : want;
        uint32_t got_plane = out;
        if (ext) {
            ++ext_px;
            if (slow && !line_broken && out != want && out == border(field)) { line_broken = true; ++late_lines; }
            else if (slow && line_broken && out != border(field)) { if (!late_bad++) first_late_bad = "line not border after its late pixel"; }
            else if (!slow || !line_broken) {
                if (out != plane_px && !bad++) {
                    char b[240]; std::snprintf(b, sizeof b, "x %u line %u at %llu: got %06x want %06x (in %d, window y %u x %u h %u w %u src %u %u, size %ux%u)",
                                               cur_x, cur_L, (unsigned long long)now, out, plane_px, inside, field.r.y, field.r.x, field.r.h, field.r.w,
                                               field.r.sy, field.r.sx, field.g.width, field.g.height);
                    first_bad = b;
                }
            }
            if (inside) {
                ++inside_px;
                const long dx = long(cur_x) - 2 * long(field.r.x);
                if (dx & 1) { ++inside_odd; if (long(field.r.sx) + dx / 2 + 1 >= long(std::min<unsigned>(field.g.width, field.g.mbw * 16))) ++inside_clamp; }
            } else ++border_px;
        } else if (out != in_rgb && !bad++) {
            char b[120]; std::snprintf(b, sizeof b, "x %u line %u: the MCD212's pixel not passed (got %06x, in %06x)", cur_x, cur_L, out, in_rgb);
            first_bad = b;
        }
        (void)got_plane;
        ++cur_x;
    } else if (out != in_rgb && !bad++) {
        char b[120]; std::snprintf(b, sizeof b, "at %llu: not a shown pixel, the MCD212's not passed", (unsigned long long)now);
        first_bad = b;
    }
    if (!slow && top.late && !late_bad++) first_late_bad = "late with a fast memory";

    top.clk = 1; top.eval();
    ++now;
    if (fs_due >= 0) --fs_due;
    if (take_in >= 0) --take_in;
    if (v.vsync && !vsync_was) { fs_due = 0; take_in = 1; }
    vsync_was = v.vsync;
}

// A field of the MCD212's timing.
void run_field(unsigned width, unsigned lines, unsigned hb, bool irregular) {
    // (vsync as soon as the last line has been shown, now and then, so a field starts with a fetch under way)
    const bool straight = chance(2);
    const unsigned top_lines = 22, bottom_lines = straight ? 0 : unsigned(range(1, 10)), vs = straight ? 0 : 1;
    auto blank_line = [&](bool sync) {
        Video v; v.vblank = true; v.vsync = sync;
        for (unsigned c = 0; c < hb + 2 * width; ++c) { v.hblank = c < hb; v.pixel_ce = c & 1; clock(v); }
    };
    for (unsigned l = 0; l < top_lines; ++l) blank_line(l >= vs && l <= vs + 2);
    cur_L = 0;
    for (unsigned l = 0; l < lines; ++l) {
        Video v; v.vblank = false;
        for (unsigned c = 0; c < hb; ++c) { v.hblank = true; v.pixel_ce = c & 1; clock(v); }
        cur_x = 0; line_broken = false;
        v.hblank = false;
        for (unsigned p = 0; p < width; ++p) {
            v.pixel_ce = false; clock(v);
            if (irregular && chance(8)) clock(v);
            v.pixel_ce = true; clock(v);
        }
        ++cur_L;
    }
    for (unsigned l = 0; l < bottom_lines; ++l) blank_line(false);
}

}  // namespace

int main(int argc, char **argv) {
    Verilated::commandArgs(argc, argv);
    // With no WINDOW_SEED, each of these seeds in a run of its own.
    if (!std::getenv("WINDOW_SEED")) {
        int bad_runs = 0;
        for (const char *seed : {"77", "3", "10", "21", "40", "58"}) {
            const std::string cmd = std::string("WINDOW_SEED=") + seed + " '" + argv[0] + "'";
            if (std::system(cmd.c_str()) != 0) ++bad_runs;
        }
        return bad_runs ? 1 : 0;
    }
    noise = uint32_t(std::strtoul(std::getenv("WINDOW_SEED"), nullptr, 0));
    const std::string at = std::string(" (seed ") + std::getenv("WINDOW_SEED") + ")";
    const int FIELDS = std::getenv("WINDOW_FIELDS") ? std::atoi(std::getenv("WINDOW_FIELDS")) : 80;
    for (unsigned s = 0; s < 7; ++s) base[s] = 0x400 + s * 0x2E000 + unsigned(range(0, 255));
    for (unsigned s = 0; s < 7; ++s) fill_store(s);
    for (int k = 0; k < 6; ++k) top.store_base[k] = 0;
    for (unsigned s = 0; s < 7; ++s) for (int k = 0; k < 24; ++k) if (base[s] >> k & 1) top.store_base[(24 * s + k) / 32] |= 1u << ((24 * s + k) % 32);
    regs = random_regs(); plane.valid = true; plane.store = 0;
    apply();
    top.reset = 1;
    Video idle;
    for (int k = 0; k < 4; ++k) clock(idle);
    top.reset = 0;
    for (int k = 0; k < 4; ++k) clock(idle);   // (vsync low before the first field)

    for (int f = 0; f < FIELDS; ++f) {
        if (chance(2)) regs = random_regs();
        if (chance(2)) { regs.y = unsigned(range(0, 20)); regs.h = 600; regs.sy = 0; }   // (past the screen's last line)
        const unsigned width = chance(3) ? 720 : 768, lines = chance(3) ? 240 : 280;
        run_field(width, lines, unsigned(range(60, 500)), chance(3));
    }
    check("the switch: the twin's plane where ext_video is high, the MCD212's elsewhere" + at, bad == 0 && pixels > 0, first_bad);
    check("field_start a clock after vsync rises" + at, fs_bad == 0);
    check("reads only in the field's store" + at, reads_outside == 0, outside_detail);
    check("late never set with a fast memory" + at, late_bad == 0 && !top.late, first_late_bad);
    std::printf("pixels %ld (ext %ld): picture %ld (second of a pair %ld, at the right edge %ld), border %ld; fields with a picture %ld "
                "(size not whole macroblocks %ld, past the stores %ld); register changes %ld; fields begun with a fetch under way %ld\n",
                pixels, ext_px, inside_px, inside_odd, inside_clamp, border_px, fields_valid, size_mismatch, size_past, mid_changes, fetch_at_take);
    check("coverage: picture, pairs, the right edge, border, sizes, a field begun mid-fetch" + at, inside_px > 100000 && inside_odd > 50000 &&
          inside_clamp > 0 && border_px > 100000 && fields_valid > FIELDS / 2 && size_mismatch > 0 && size_past > 0 && fetch_at_take > 0);

    // The widest picture over the whole screen, first with a memory far away that takes the next
    // burst while the last one's words are on their way (a burst at a time would need twice a
    // line's time), then with one too slow.
    slow = true; lat_lo = 80; lat_hi = 100;
    regs.y = 0; regs.x = 0; regs.h = 0xFFFF; regs.w = 384; regs.sy = 0; regs.sx = 0; plane.valid = true;
    // (a picture of the widest, in a store not shown)
    plane.store = field.base == base[0] ? 1 : 0;
    { Geom &g = geom[plane.store]; g.mbw = 31; g.mbh = 31; g.width = 496; g.height = 496; for (uint32_t k = 0; k < store_words(g); ++k) mem[base[plane.store] + k] = uint16_t(rnd()); }
    for (int f = 0; f < 3; ++f) run_field(768, 60, 300, false);
    check("every line in time with a memory far away" + at, !top.late && late_lines == 0 && bad == 0, std::to_string(late_lines) + " lines late " + first_bad);
    one_at_a_time = true; lat_lo = 60; lat_hi = 140;
    for (int f = 0; f < 3; ++f) run_field(768, 60, 300, false);
    check("late: set with a memory too slow" + at, top.late && late_lines > 0, std::to_string(late_lines) + " lines");
    check("late: each line the twin's pixels, then the border" + at, late_bad == 0 && bad == 0, first_late_bad + first_bad);
    std::printf("late lines %ld\n", late_lines);
    return failures ? 1 : 0;
}

// SPDX-License-Identifier: GPL-3.0-or-later
// cdi_fmv_audio against a twin of the board model's rules, written as the
// model has them: AVR as floor(clocks x 45 kHz / HZ), the level in bytes x
// HZ drained by bitrate / 8 a clock, the next unit at an absolute clock, the
// driver's clock as h98 x 32 + floor(clocks x 22.5 kHz / HZ) from its write,
// and the first stamp put on it as cdi_fmv_ctrl does; without an h98 since
// the audio was set running, the stamp's distance from its own pack's SCR
// in AVR's ticks since that pack. The twin takes a
// payload byte's effects in the clock after the demux took it, the clock
// it leaves the demux.
//
// The stream is written here from ISO 11172-1 (2.4.3): packs, audio packets
// (streams hC0 to hC3, most of them the one last asked for) with stuffing, the STD buffer field and a PTS, a PTS and
// DTS, or neither; other streams' packets; end codes; payloads with Layer
// II frame headers among random bytes (some with bit rate index 0 or 15,
// some of layer I or III). The register writes (h200 with 2, 1, 0, h8000
// and others; h204 by word and by byte; h208, of these streams; h98; other offsets), the video's
// map of the driver's clock, and a reset now and then come at random; the
// map is now and then set to start the audio some clocks ahead. The stream
// is fed in bursts while the level is low, and now and then not at all for
// a while after an end code or as it plays, with more, some of those times,
// in the frame's time after it ran out.
//
// Checks, every clock: the AISR bits set, AVR and the stream playing; that `drained` is up only
// with no payload byte in the demux. And that every rule was reached.
//
// Prints PASS <name> or FAIL <name>: <detail> per check; exits 1 on a failure.
#include "Vcdi_fmv_audio.h"
#include "verilated.h"
#include "fmv_mp2_twin.h"

#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <string>
#include <vector>

uint32_t noise = 11172;
uint32_t rnd() { noise = noise * 1664525u + 1013904223u; return noise >> 8; }
int range(int lo, int hi) { return lo + int(rnd() % uint32_t(hi - lo + 1)); }
bool chance(int n) { return rnd() % uint32_t(n) == 0; }

namespace {

int failures = 0;
void check(const std::string &name, bool ok, const std::string &detail = "") {
    if (ok) std::printf("PASS %s\n", name.c_str());
    else { std::printf("FAIL %s: %s\n", name.c_str(), detail.c_str()); ++failures; }
}
int64_t HZ = 1000000;   // as the bench is built (-GHZ); the sound's bench gives its own
const uint64_t MASK33 = (1ull << 33) - 1;

// A byte of the stream and what it is to the audio.
enum Kind : uint8_t { OTHER, PAYLOAD, END };
struct Byte { uint8_t b; Kind kind; bool pts_valid; uint64_t pts; bool pack = false; uint64_t scr = 0; int head = -1; };   // head: the packet's length is in with it; its stream

void stamp(std::vector<Byte> &o, unsigned prefix, uint64_t t) {
    const uint8_t s[5] = {uint8_t(prefix << 4 | ((t >> 30) & 7) << 1 | 1), uint8_t(t >> 22), uint8_t(((t >> 15) & 0x7f) << 1 | 1),
                          uint8_t(t >> 7), uint8_t((t & 0x7f) << 1 | 1)};
    for (uint8_t b : s) o.push_back({b, OTHER, false, 0});
}
void put(std::vector<Byte> &o, std::initializer_list<int> bs) { for (int b : bs) o.push_back({uint8_t(b), OTHER, false, 0}); }

// A pack and its packets; `want` audio payload bytes, more or less.
void write_pack(std::vector<Byte> &o, int want, uint64_t &next_pts, unsigned asked) {
    for (int z = chance(5) ? range(1, 4) : 0; z; --z) put(o, {0});
    // (mostly a little before the next stamp, across the 33 bits' end now and then)
    if (chance(20)) next_pts = uint64_t(range(0, 2000));
    const uint64_t scr = (chance(4) ? uint64_t(rnd()) << 9 ^ rnd() : next_pts - uint64_t(range(0, 4000))) & MASK33;
    put(o, {0, 0, 1, 0xBA}); stamp(o, 2, scr); o.back().pack = true; o.back().scr = scr;
    const uint32_t mux = rnd() & 0x3fffff;
    put(o, {int(0x80 | (mux >> 15)), int((mux >> 7) & 0xff), int((mux << 1 | 1) & 0xff)});
    if (chance(4)) { const int n = range(6, 20); put(o, {0, 0, 1, 0xBB, 0, n}); for (int k = 0; k < n; ++k) put(o, {int(rnd() & 0xff)}); }
    for (int q = range(1, 3); q; --q) {
        const int pick = range(0, 4);
        const uint8_t id = pick < 3 ? uint8_t(0xC0 | (chance(8) ? unsigned(range(0, 3)) : asked)) : pick == 3 ? 0xE0 : 0xBE;
        const bool audio = (id & 0xE0) == 0xC0;
        std::vector<Byte> h;
        int t = 0;
        if (id != 0xBE) {
            for (int k = chance(3) ? range(1, 16) : 0; k; --k) put(h, {0xFF});
            if (chance(2)) put(h, {int(0x40 | (rnd() & 0x3f)), int(rnd() & 0xff)});
            t = range(0, 2);
        }
        const uint64_t pts = next_pts;
        if (t == 1) stamp(h, 2, pts);
        else if (t == 2) { stamp(h, 3, pts); stamp(h, 1, pts + 3003); }
        else if (id != 0xBE) put(h, {0x0F});
        if (t) next_pts = (next_pts + uint64_t(range(0, 4000))) & MASK33;
        const int n = audio ? range(want / 2, want) : range(0, 200);
        std::vector<Byte> pay;
        for (int k = 0; k < n; ++k) pay.push_back({uint8_t(rnd()), audio ? PAYLOAD : OTHER, false, 0});
        // Layer II headers among the payload (and now and then another layer, or a bit rate index of 0 or 15).
        for (int k = 0; k + 4 <= n; k += range(4, 400)) {
            const int layer = chance(6) ? (chance(2) ? 1 : 3) : 2;
            const int index = chance(8) ? (chance(2) ? 0 : 15) : range(1, 14);
            pay[size_t(k)].b = 0xFF; pay[size_t(k + 1)].b = uint8_t(0xF0 | (4 - layer) << 1 | (rnd() & 1));
            pay[size_t(k + 2)].b = uint8_t(index << 4 | (rnd() & 0xf));
        }
        if (n && t && audio) { pay[0].pts_valid = true; pay[0].pts = pts; }
        const int len = int(h.size()) + n;
        put(o, {0, 0, 1, id, len >> 8, len & 0xff}); o.back().head = id;
        o.insert(o.end(), h.begin(), h.end());
        o.insert(o.end(), pay.begin(), pay.end());
    }
    if (chance(12)) { put(o, {0, 0, 1}); o.push_back({0xB9, END, false, 0}); }
}

// The twin: the model's rules.
struct Twin {
    bool running = false, fed = false, any_payload = false, started = false, end_seen = false, end_done = false;
    bool ca_known = false, first_known = false;
    int64_t level = 0;                  // bytes x HZ
    uint64_t acc = 0;                   // AVR x HZ
    uint16_t atim = 0;
    int64_t a_next = 0;                 // the clock a unit may next be asked in
    int64_t dry_at = -1;                // the clock the decoder is dry in, if nothing comes before it
    int64_t ca_w = 0, ca_w_clk = 0;
    uint64_t first_pts = 0, own_scr = 0;
    int64_t own_avr = 0;                // AVR when that pack came
    uint32_t hdr = 0, bitrate = 0;
    uint16_t a_set = 0;
    // The stream: playing, asked for while running (from the next pack; -1 none), to be told of; the packet in is its.
    unsigned current = 0; int asked = -1; bool tell = false, mine = false;
    // The demux's output in this clock: the byte taken in the clock before.
    bool held = false; Byte held_byte{};
    bool payload() const { return held && held_byte.kind == PAYLOAD; }
    uint32_t avr() const { return uint32_t(acc / uint64_t(HZ)); }
};
uint32_t clock_of(uint64_t pts, uint64_t map_scr, uint32_t map_clock) {
    const int64_t d = int64_t((pts - map_scr) & MASK33);
    const int64_t sd = d >= (1ll << 32) ? d - (1ll << 33) : d;
    return uint32_t(int64_t(map_clock) * 32 + sd / 4);
}
const unsigned KBPS[16] = {0, 32, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320, 384, 0};

}  // namespace

// ---- The sound: real Layer II streams in, played from their start.
// A session: the stream written (frames of one sampling frequency, or now and then several),
// in packs with its first packet's PTS; h98 and the video's map set so that the first stamp
// comes `ahead` ticks of 22.5 kHz after h98's write; h200 = 2; the stream fed. Every other
// session is sound alone, as after a film: h98 and the map are left from before h200 = 2 and
// would never start it, and the first stamp is that far from its own pack's SCR. Then the sound
// is taken until everything has played and some sample times more.
struct Played { int64_t at; int16_t l, r; bool starved; };
int sound(const char *mp2_sv) {
    using namespace mp2twin;
    if (!read_window(mp2_sv)) { check("the window read from the RTL", false, mp2_sv); return 1; }
    Vcdi_fmv_audio top;
    int64_t now = 0;
    auto clock = [&]() { top.clk = 1; top.eval(); top.clk = 0; top.eval(); ++now; };
    auto idle = [&]() { top.a_write = 0; top.in_valid = 0; };
    auto write = [&](unsigned off, unsigned v) { top.a_write = 1; top.a_off = off; top.a_value = v; top.in_valid = 0; top.eval(); clock(); top.a_write = 0; };
    top.reset = 1; idle(); top.mapped = 0; clock(); clock(); top.reset = 0;
    long bad_samples = 0, bad_start = 0, bad_gap = 0, bad_silence = 0, sessions = 0, played_total = 0, mixed = 0, restarts = 0;
    Cover cv;
    for (int s = 0; s < 8; ++s) {
        // The stream: frames, under 7000 bytes (the buffer is 8192).
        std::vector<uint8_t> es;
        const bool several = s % 4 == 3;
        for (int tries = 0; tries < 200; ++tries) {
            std::vector<uint8_t> f; write_frame(f, cv);
            Header h{}; parse_header(f.data(), h);
            if (!several && !es.empty()) { Header h0{}; parse_header(es.data(), h0); if (h.fs_index != h0.fs_index) continue; }
            if (es.size() + f.size() > 7000) break;
            es.insert(es.end(), f.begin(), f.end());
        }
        const std::vector<Out> want = decode(es);
        for (size_t i = 1; i < want.size(); ++i) if (want[i].rate != want[i - 1].rate) { ++mixed; break; }
        // In packs: the first packet with its PTS.
        // (its stamp 0 in one, its pack's SCR before the 33 bits' end, as Mad Dog's are)
        const bool alone = s & 1;
        const int ahead = range(200, 400);
        const uint64_t pts0 = s == 5 ? 0 : (uint64_t(rnd()) << 9 ^ rnd()) & MASK33;
        std::vector<uint8_t> sys;
        for (size_t at = 0; at < es.size();) {
            const uint64_t c = (pts0 - 4 * uint64_t(ahead)) & MASK33;
            sys.insert(sys.end(), {0, 0, 1, 0xBA, uint8_t(0x21 | ((c >> 30) & 7) << 1), uint8_t(c >> 22), uint8_t(((c >> 15) & 0x7f) << 1 | 1), uint8_t(c >> 7), uint8_t((c & 0x7f) << 1 | 1), 0x80, 0, 1});
            const size_t n = std::min<size_t>(es.size() - at, size_t(range(200, 2000)));
            const bool first = at == 0;
            const size_t len = n + (first ? 5 : 1);
            sys.insert(sys.end(), {0, 0, 1, 0xC0, uint8_t(len >> 8), uint8_t(len)});
            if (first) {
                const uint64_t t = pts0;
                sys.insert(sys.end(), {uint8_t(0x21 | ((t >> 30) & 7) << 1), uint8_t(t >> 22), uint8_t(((t >> 15) & 0x7f) << 1 | 1), uint8_t(t >> 7), uint8_t((t & 0x7f) << 1 | 1)});
            } else sys.push_back(0x0F);
            sys.insert(sys.end(), es.begin() + long(at), es.begin() + long(at + n));
            at += n;
        }
        // The clocks: h98 = v, the map putting the first stamp `ahead` ticks on.
        const unsigned v = rnd() & 0x7fff;
        top.mapped = 1; top.map_clock = v; top.map_scr = (pts0 - 4 * uint64_t(ahead)) & ((1ull << 33) - 1);
        write(0x204, 14);
        int64_t w98 = now;
        if (alone) { write(0x098, v); top.map_scr = (pts0 + 100000) & MASK33; top.map_clock = v; }
        write(0x200, 0x0002);
        if (!alone) { w98 = now; write(0x098, v); }
        // Playing starts `ahead` ticks after h98 (counted from the clock after its write); a sample period later, the first sample.
        // Alone, `ahead` ticks after the pack's SCR is in, give or take the tick AVR was in.
        int64_t start = w98 + 1 + (int64_t(ahead) * HZ + 22499) / 22500;
        std::vector<Played> got;
        size_t fed = 0;
        const bool cut = s == 6;           // a session stopped half way
        const int64_t until = start + int64_t(want.size() + 400) * HZ / 32000;
        while (now < until) {
            top.in_valid = fed < sys.size() && (now & 3) == 0; top.in_data = fed < sys.size() ? sys[fed] : 0;
            top.eval();
            const bool took = top.in_valid && top.in_ready;
            clock();
            if (took && ++fed == 9 && alone) start = now + int64_t(ahead) * HZ / 22500 - HZ / 45000;
            if (top.pcm_ce) got.push_back({now, int16_t(top.pcm_left), int16_t(top.pcm_right), bool(top.starved)});
            if (cut && got.size() == want.size() / 2) break;
        }
        ++sessions;
        // Checks: the start, then every sample as the twin's, each a period after the one before, then silence.
        if (got.empty() || got[0].at < start || got[0].at > start + HZ / 32000 + 3 + (alone ? 2 * HZ / 45000 : 0)) { if (++bad_start <= 5) std::printf("     session %d: first sample at %lld, start %lld\n", s, got.empty() ? -1ll : (long long)got[0].at, (long long)start); }
        for (size_t i = 0; i < got.size(); ++i) {
            if (i < want.size()) {
                if ((got[i].starved || got[i].l != want[i].l || got[i].r != want[i].r) && ++bad_samples <= 5)
                    std::printf("     session %d sample %zu: %d %d%s, twin %d %d\n", s, i, got[i].l, got[i].r, got[i].starved ? " starved" : "", want[i].l, want[i].r);
                if (i) {
                    const int64_t rate = want[i].rate == 1 ? 48000 : want[i].rate == 2 ? 32000 : 44100, gap = got[i].at - got[i - 1].at;
                    if ((gap != HZ / rate && gap != HZ / rate + 1) && ++bad_gap <= 5) std::printf("     session %d sample %zu: %lld clocks after the last\n", s, i, (long long)gap);
                }
            } else if ((!got[i].starved || got[i].l || got[i].r) && ++bad_silence <= 5) std::printf("     session %d: a sample past the stream's end\n", s);
        }
        played_total += long(std::min(got.size(), want.size()));
        if (!cut && got.size() < want.size() + 50 && ++bad_samples <= 5) std::printf("     session %d: %zu played of %zu\n", s, got.size(), want.size());
        if (cut) {
            // Stopped: no sound after.
            write(0x200, 0x0001); ++restarts;
            bool quiet = true;
            for (int k = 0; k < 20000; ++k) { idle(); clock(); if (top.pcm_ce || top.pcm_left || top.pcm_right) quiet = false; }
            if (!quiet && ++bad_silence <= 5) std::printf("     session %d: sound after the stop\n", s);
        }
        write(0x200, 0x0001);
        for (int k = 0; k < 3000; ++k) { idle(); clock(); }
    }
    // Two tunes in one system stream, hC0's and hC1's packs by turns, a frame each with its stamp; hC1
    // chosen as the audio runs, before any of it has come (as Chaos Control does) or while hC0 plays:
    // hC0 to the change, then hC1 alone from its next pack, at that pack's stamp.
    long bad_choice = 0, chosen_samples = 0;
    for (int t = 0; t < 6; ++t) {
        const bool playing = t & 1;
        const size_t JOIN = 4, FRAMES = 8;
        std::vector<uint8_t> es[2][FRAMES];
        std::vector<uint8_t> frame; Header h0{};
        for (int c = 0; c < 2; ++c) for (size_t k = 0, part = 0; k < FRAMES; ++k) {
            if (k == JOIN) part = 0;
            for (;;) {   // (four frames under 7000 bytes)
                frame.clear(); write_frame(frame, cv);
                Header h{}; parse_header(frame.data(), h);
                if (c == 0 && k == 0) h0 = h;
                if (h.fs_index == h0.fs_index && part + frame.size() <= 1750 * (k % JOIN + 1)) break;
            }
            part += frame.size(); es[c][k] = frame;
        }
        const uint64_t pts0 = (uint64_t(rnd()) << 9 ^ rnd()) & MASK33;
        const int ahead = range(200, 400);
        int64_t stamped = 0;   // the clock the pack hC1 starts from came in
        auto feed = [&](const std::vector<uint8_t> &bytes, std::vector<Played> &got, int &told) {
            for (size_t at = 0; at < bytes.size();) {
                top.in_valid = (now & 3) == 0; top.in_data = bytes[at]; top.eval();
                const bool took = top.in_valid && top.in_ready;
                clock();
                if (took && ++at == 9) stamped = now;
                told += (top.a_set >> 1) & 1;
                if (top.pcm_ce) got.push_back({now, int16_t(top.pcm_left), int16_t(top.pcm_right), bool(top.starved)});
            }
            top.in_valid = 0;
        };
        auto pack = [&](int c, size_t k) {
            const uint64_t p = (pts0 + 2000 * k) & MASK33, r = (p - 4 * uint64_t(ahead)) & MASK33;
            std::vector<uint8_t> o{0, 0, 1, 0xBA};
            auto stamp5 = [&](uint64_t v) { o.insert(o.end(), {uint8_t(0x21 | ((v >> 30) & 7) << 1), uint8_t(v >> 22), uint8_t(((v >> 15) & 0x7f) << 1 | 1), uint8_t(v >> 7), uint8_t((v & 0x7f) << 1 | 1)}); };
            stamp5(r); o.insert(o.end(), {0x80, 0, 1});
            const size_t len = es[c][k].size() + 5;
            o.insert(o.end(), {0, 0, 1, uint8_t(0xC0 | c), uint8_t(len >> 8), uint8_t(len)}); stamp5(p);
            o.insert(o.end(), es[c][k].begin(), es[c][k].end());
            return o;
        };
        auto play = [&](std::vector<Played> &got, int &told, size_t samples) {
            for (int64_t end = now + int64_t(samples) * HZ / 32000 + HZ / 20; now < end && got.size() < samples;) {
                clock(); told += (top.a_set >> 1) & 1;
                if (top.pcm_ce) got.push_back({now, int16_t(top.pcm_left), int16_t(top.pcm_right), bool(top.starved)});
            }
        };
        auto expect = [&](const std::vector<Played> &got, const std::vector<Out> &want, size_t n, const char *what) {
            bool ok = got.size() >= n && want.size() >= n;
            for (size_t i = 0; ok && i < n; ++i) ok = !got[i].starved && got[i].l == want[i].l && got[i].r == want[i].r;
            chosen_samples += long(n);
            if (!ok) { ++bad_choice; std::printf("     choice %d: %s: %zu samples of %zu, or not its own\n", t, what, got.size(), n); }
        };
        auto tune = [&](int c, size_t from) { std::vector<uint8_t> e; for (size_t k = from; k < from + JOIN; ++k) e.insert(e.end(), es[c][k].begin(), es[c][k].end()); return decode(e); };
        std::vector<Played> before, after; int told = 0;
        top.mapped = 0; write(0x208, 0); write(0x204, 14); write(0x200, 0x0002);
        size_t from = 0;
        if (playing) {
            for (size_t k = 0; k < JOIN; ++k) for (int c = 0; c < 2; ++c) feed(pack(c, k), before, told);
            play(before, told, 1500);
            expect(before, tune(0, 0), 1500, "the first tune");
            from = JOIN;
        }
        if (told || top.a_current != 0) { ++bad_choice; std::printf("     choice %d: told of a change with none asked\n", t); }
        write(0x208, 1);
        int64_t start = 0;
        // (the pack of hC0 first: the change holds from it, and hC1 starts on its own)
        for (size_t k = from; k < from + JOIN; ++k) for (int c = 0; c < 2; ++c) { feed(pack(c, k), after, told); if (k == from && c == 1) start = stamped + int64_t(ahead) * HZ / 22500 - HZ / 45000; }
        // (what hC0 still played until that pack was in)
        while (!after.empty() && after.front().at < start) after.erase(after.begin());
        play(after, told, 1152 * JOIN);
        expect(after, tune(1, from), 1152 * JOIN, "the tune chosen");
        if (after.empty() || after[0].at > start + HZ / 32000 + 3 + 2 * HZ / 45000) { ++bad_choice; std::printf("     choice %d: started late\n", t); }
        if (told != 1 || top.a_current != 1) { ++bad_choice; std::printf("     choice %d: told %d times, stream %d\n", t, told, int(top.a_current)); }
        write(0x200, 0x0001);
        for (int k = 0; k < 3000; ++k) { idle(); clock(); }
    }
    std::printf("     %ld sessions, %ld samples played, %ld with several frequencies, %ld stopped half way\n", sessions, played_total, mixed, restarts);
    check("sound: playing starts at the first stamp", bad_start == 0, std::to_string(bad_start));
    check("sound: every sample as the decoder's twin, in order, none missed", bad_samples == 0, std::to_string(bad_samples));
    check("sound: each sample a period of its own rate after the one before", bad_gap == 0, std::to_string(bad_gap));
    check("sound: silence past the end and after a stop", bad_silence == 0, std::to_string(bad_silence));
    check("sound: the stream chosen as it runs, alone, from its next pack's stamp, told of once", bad_choice == 0 && chosen_samples > 20000, std::to_string(bad_choice));
    check("sound: no byte dropped", !top.overflow);
    check("sound: the sessions covered every kind", mixed > 0 && restarts > 0 && played_total > 20000);
    return failures ? 1 : 0;
}

// Fed as the player's driver feeds it: a pack for each request (AISR bit 11, ATIM 14), once its SCR
// is no more than 300 ticks of 22.5 kHz ahead of the clock (half of AVR); the stream a disc's fullest,
// a pack a sector (75 a second), the audio's 192 kbit/s in every other one. None may come later than
// the request after its time, and the decoder never runs dry.
void fed_by_driver() {
    Vcdi_fmv_audio top;
    long dry = 0; bool wanted = false;
    auto clock = [&]() { top.clk = 1; top.eval(); top.clk = 0; top.eval(); dry += (top.a_set >> 8) & 1; wanted |= (top.a_set >> 11) & 1; };
    auto write = [&](unsigned off, unsigned v) { top.a_write = 1; top.a_off = off; top.a_value = v; clock(); top.a_write = 0; };
    top.reset = 1; top.in_valid = 0; top.a_write = 0; top.mapped = 0; clock(); clock(); top.reset = 0;
    write(0x204, 14); write(0x200, 2);
    const int PACKS = 75 * 20;
    int64_t worst = 0;
    for (int p = 0; p < PACKS;) {
        for (wanted = false; !wanted;) clock();
        const int64_t late = int64_t(top.a_avr / 2) + 300 - 300ll * p;
        if (late < 0) continue;
        worst = std::max(worst, late);
        std::vector<Byte> o;
        const uint64_t scr = 1200ull * uint64_t(p);
        put(o, {0, 0, 1, 0xBA}); stamp(o, 2, scr); put(o, {0x80, 0, 1});
        const int len = 5 + 640;
        put(o, {0, 0, 1, p & 1 ? 0xE0 : 0xC0, len >> 8, len & 0xff}); stamp(o, 2, scr + 7200);
        for (int k = 0; k < 640; ++k) put(o, {k == 0 ? 0xFF : k == 1 ? 0xFD : k == 2 ? 0xA0 : 0x55});
        for (const Byte &b : o) { top.in_valid = 1; top.in_data = b.b; clock(); top.in_valid = 0; }
        ++p;
    }
    std::printf("     fed by the driver: %d packs, the latest %.1f ms after its time, dry %ld times\n", PACKS, double(worst) / 22.5, dry);
    check("a stream of 75 packs a second taken in time, a pack a request", worst <= 600 && dry == 0, std::to_string(worst) + " " + std::to_string(dry));
}

int main(int argc, char **argv) {
    Verilated::commandArgs(argc, argv);
    if (argc >= 4 && std::string(argv[1]) == "sound") { HZ = std::atoll(argv[2]); return sound(argv[3]); }
    fed_by_driver();
    Vcdi_fmv_audio top;
    auto clock = [&]() { top.clk = 1; top.eval(); top.clk = 0; top.eval(); };
    long told = 0, changes = 0, changed_playing = 0, same = 0, chosen_stopped = 0, others = 0, bad_current = 0;
    long bad_set = 0, bad_avr = 0, bad_drained = 0, bad_ready = 0;
    long units = 0, ends = 0, dry = 0, dry_after_end = 0, refilled = 0, starts = 0, waited_starts = 0, own_starts = 0, own_waited = 0, old_clocks = 0, restarts = 0, runs = 0, avr_ticks = 0, resets = 0, rates = 0, end_codes = 0, payload = 0;
    Twin s;
    std::vector<Byte> stream; size_t at = 0;
    uint64_t next_pts = rnd();
    bool mapped = false; uint64_t map_scr = 0; uint32_t map_clock = 0;
    int burst = 0, quiet = 0;
    top.reset = 1; top.in_valid = 0; top.a_write = 0; top.mapped = 0; top.map_scr = 0; top.map_clock = 0;
    clock(); clock();
    for (int64_t c = 0; c < 80000000; ++c) {
        const bool reset = c == 0 || chance(5000000);
        if (reset && c) ++resets;
        // ---- This clock's inputs.
        if (at + 64 > stream.size() && !reset) { stream.erase(stream.begin(), stream.begin() + long(at)); at = 0; write_pack(stream, chance(3) ? 600 : 120, next_pts, s.asked >= 0 ? unsigned(s.asked) & 3 : s.current & 3); }
        // (fed as a driver feeds: a burst when the level is low, and now and then a long pause after an end code)
        if (!burst && !quiet && s.level < 2500 * HZ && chance(chance(2) ? 300 : 3000)) burst = range(200, 6000);
        const bool offer = !reset && !quiet && (burst ? chance(2) : chance(400));
        if (burst) --burst;
        if (quiet) --quiet;
        if (offer && stream[at].kind == END && chance(2)) { burst = 0; quiet = range(1000, 400000); }
        // (and a pause as it plays, so that it runs out; then now and then more just in time)
        if (s.started && !burst && !quiet && s.level < 1500 * HZ && chance(8000)) quiet = range(1000, 200000);
        if (s.dry_at >= 0 && quiet && chance(40000)) { quiet = 0; burst = range(200, 6000); }
        top.in_valid = offer; top.in_data = offer ? stream[at].b : 0;
        bool w = !reset && chance(s.started ? 20000 : 3000); unsigned off = 0, value = 0;
        if (w) {
            const int pick = range(0, 10);
            if (pick < 3) { off = 0x200; value = chance(4) ? 0x0001 : 0x0002; }
            else if (pick == 3) { off = 0x200; value = chance(2) ? 0x0000 : chance(2) ? 0x8000 : rnd() & 0xffff; }
            else if (pick == 4) { off = chance(4) ? 0x205 : 0x204; value = chance(5) ? 0 : unsigned(range(1, 30)); }
            else if (pick == 5) { off = 0x098; value = rnd() & 0xffff; }
            else if (pick == 6) { off = 0x201; value = 0x0002; }   // (h200's odd byte: storage only)
            else if (pick == 7) { off = chance(4) ? 0x209 : 0x208; value = chance(8) ? rnd() & 0xffff : (rnd() & 0xffe0) | unsigned(range(0, 3)); }
            else { off = unsigned(range(0, 0x3fff)); value = rnd() & 0xffff; }
        }
        top.a_write = w; top.a_off = off; top.a_value = value;
        if (chance(30000)) { mapped = !mapped || chance(2); map_scr = (uint64_t(rnd()) << 9 ^ rnd()) & MASK33; map_clock = rnd() & 0x7fff; }
        // (now and then, the map set to start the audio a little ahead of the driver's clock)
        if (s.running && !s.started && s.first_known && s.ca_known && chance(20000)) {
            const int64_t now = s.ca_w + (c - s.ca_w_clk) * 22500 / HZ;
            const int k = range(0, 3000);
            mapped = true; map_clock = uint32_t((now >> 5) & 0x7fff); map_scr = (s.first_pts - uint64_t(4 * k) - 4 * uint64_t(now & 31)) & MASK33;
            ++waited_starts;
        }
        top.mapped = mapped; top.map_scr = map_scr; top.map_clock = map_clock;
        top.reset = reset;
        top.eval();
        if (offer && !top.in_ready && ++bad_ready <= 5) std::printf("     a byte refused at %lld\n", (long long)c);
        // `drained`: no payload byte in the demux in this clock.
        if (bool(top.drained) != !s.payload() && ++bad_drained <= 5) std::printf("     drained %d at %lld\n", int(top.drained), (long long)c);

        // ---- The twin: this clock.
        Twin n = s;
        n.a_set = 0;
        if (w && (off >> 1) == 0x102) n.atim = uint16_t(value);
        if (w && off == 0x098) { n.ca_w = int64_t(value & 0x7fff) * 32; n.ca_w_clk = c + 1; n.ca_known = true; }
        if (!s.running || s.fed) n.acc += 45000;
        int64_t lvl = s.level;
        if (s.running && s.started) lvl -= std::min<int64_t>(lvl, int64_t(s.bitrate / 8));
        if (s.running) {
            if (!s.started && s.first_known && !(mapped && s.ca_known)) {
                const uint64_t left = (s.first_pts - s.own_scr - 2 * uint64_t(int64_t(s.acc / uint64_t(HZ)) - s.own_avr)) & MASK33;
                if (left == 0 || left >= 1ull << 32) { n.started = true; ++own_starts; own_waited += int64_t(s.acc / uint64_t(HZ)) - s.own_avr > 100; }
            } else if (!s.started && s.first_known) {
                const int64_t now = s.ca_w + (c - s.ca_w_clk) * 22500 / HZ;
                const int32_t d = int32_t(((uint32_t(now) - clock_of(s.first_pts, map_scr, map_clock)) & 0xfffff) << 12) >> 12;
                if (d >= 0) { n.started = true; ++starts; }
            }
            if (c == s.dry_at) { n.a_set |= 0x0100; n.dry_at = -1; ++dry; dry_after_end += s.end_done; }
            if (s.level > 0 && lvl == 0) n.dry_at = c + 26 * (HZ / 1000);
            if (s.end_seen && !s.end_done && lvl == 0) { n.a_set |= 0x8000; n.end_done = true; ++ends; }
            if (lvl <= (8192 - 2304) * HZ && c >= s.a_next) { n.a_set |= 0x0800; n.a_next = c + int64_t(s.atim ? s.atim : 1) * (HZ * 64 / 90000); ++units; }
        }
        if (s.payload()) {
            if (s.tell) { n.a_set |= 0x0002; n.tell = false; ++told; }
            n.any_payload = true; lvl += HZ; ++payload;
            refilled += n.dry_at >= 0; n.dry_at = -1;
            if (s.held_byte.pts_valid && !s.first_known) { n.first_known = true; n.first_pts = s.held_byte.pts; }
            if (!s.bitrate) {
                n.hdr = s.hdr << 8 | s.held_byte.b;
                if ((n.hdr & 0xfff00000) == 0xfff00000 && ((n.hdr >> 17) & 3) == 2) { n.bitrate = KBPS[(n.hdr >> 12) & 15] * 1000; rates += n.bitrate != 0; }
            }
        }
        if (s.held && s.held_byte.pack && !s.first_known) { n.own_scr = s.held_byte.scr; n.own_avr = int64_t(n.acc / uint64_t(HZ)); }
        if (s.held && s.held_byte.kind == END) { n.end_seen = true; ++end_codes; }
        if (offer && s.running && (s.any_payload || s.payload())) n.fed = true;
        n.level = lvl;
        // The stream asked for, from a pack on: another one starts from nothing, on the pack's SCR.
        if (s.held && s.held_byte.pack && s.asked >= 0) {
            if (unsigned(s.asked) != s.current) {
                ++changes; changed_playing += s.started;
                n.level = 0; n.started = false; n.first_known = false; n.dry_at = -1; n.hdr = 0;
                n.own_scr = s.held_byte.scr; n.own_avr = int64_t(n.acc / uint64_t(HZ));
            } else ++same;
            n.current = unsigned(s.asked); n.asked = -1; n.tell = true;
        }
        if (w && (off >> 1) == 0x104) { if (s.running) n.asked = int(value & 31); else { n.current = value & 31; ++chosen_stopped; } }
        if (w && off == 0x200 && value == 0x0002) { if (!s.running) { old_clocks += s.ca_known && mapped; n.ca_known = false; } n.running = true; ++runs; }
        if (w && off == 0x200 && value == 0x0001) {
            n.running = false; n.fed = false; n.level = 0; n.started = false; n.first_known = false; n.end_seen = false; n.end_done = false; n.dry_at = -1; ++restarts;
            n.hdr = 0; n.bitrate = 0;   // (the next film's may be another)
            if (s.asked >= 0) n.current = unsigned(s.asked);
            n.asked = -1; n.tell = false;
        }
        n.held = offer;
        if (offer) {
            n.held_byte = stream[at];
            if (stream[at].head >= 0) { n.mine = stream[at].head == int(0xC0 | s.current); others += !n.mine && (stream[at].head & 0xE0) == 0xC0; }
            if (n.held_byte.kind == PAYLOAD && !n.mine) n.held_byte.kind = OTHER;
        }
        if (n.avr() != s.avr()) ++avr_ticks;
        if (reset) { n = Twin{}; stream.clear(); at = 0; quiet = 0; }
        s = n;
        clock();
        if (offer) ++at;

        // ---- What the block shows after the clock.
        if (top.a_set != s.a_set && ++bad_set <= 5) std::printf("     AISR set %04x at %lld, twin %04x\n", unsigned(top.a_set), (long long)c, unsigned(s.a_set));
        if (top.a_current != s.current && ++bad_current <= 5) std::printf("     stream %u at %lld, twin %u\n", unsigned(top.a_current), (long long)c, s.current);
        if (top.a_avr != s.avr() && ++bad_avr <= 5) std::printf("     AVR %u at %lld, twin %u\n", unsigned(top.a_avr), (long long)c, s.avr());
    }
    std::printf("     %ld payload bytes, %ld runs, %ld restarts, %ld resets, %ld starts by the film (%ld maps set ahead), %ld alone (%ld after a wait), %ld film clocks left from before, %ld units, %ld times dry (%ld after an end; %ld filled in time), %ld ends of %ld end codes,\n"
                "     %ld AVR ticks, %ld bit rates found\n", payload, runs, restarts, resets, starts, waited_starts, own_starts, own_waited, old_clocks, units, dry, dry_after_end, refilled, ends, end_codes, avr_ticks, rates);
    check("the AISR bits set every clock as the twin's", bad_set == 0, std::to_string(bad_set));
    std::printf("     streams: %ld changed at a pack (%ld playing), %ld asked for again, %ld told of, %ld chosen stopped, %ld packets of others\n", changes, changed_playing, same, told, chosen_stopped, others);
    check("the stream playing every clock as the twin's", bad_current == 0, std::to_string(bad_current));
    check("the bench chose streams every way", changes > 50 && changed_playing > 10 && same > 20 && told > 50 && chosen_stopped > 10 && others > 1000);
    check("AVR every clock as the twin's", bad_avr == 0, std::to_string(bad_avr));
    check("drained only with no payload byte in the demux, and every byte taken", bad_drained == 0 && bad_ready == 0, std::to_string(bad_drained) + " " + std::to_string(bad_ready));
    check("the bench reached every rule", units > 500 && dry > 10 && dry_after_end > 5 && refilled > 5 && ends > 10 && starts > 50 && waited_starts > 10 && own_starts > 50 && own_waited > 20 && old_clocks > 10 && restarts > 20 && resets > 1 && avr_ticks > 10000 && rates > 1,
          "units " + std::to_string(units) + " dry " + std::to_string(dry) + " after an end " + std::to_string(dry_after_end) + " filled " + std::to_string(refilled) + " ends " + std::to_string(ends) + " starts " + std::to_string(starts) + " alone " + std::to_string(own_starts) + " waited " + std::to_string(own_waited) + " old " + std::to_string(old_clocks) + " restarts " + std::to_string(restarts) + " resets " + std::to_string(resets));
    return failures ? 1 : 0;
}

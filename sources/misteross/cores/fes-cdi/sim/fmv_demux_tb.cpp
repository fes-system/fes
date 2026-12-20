// SPDX-License-Identifier: GPL-3.0-or-later
// cdi_fmv_demux against system streams this bench writes from ISO 11172-1
// (2.4.3): packs with their SCR, system headers, packets of several streams
// (video, audio, padding) with stuffing, the STD buffer field, a PTS, a PTS
// and DTS, or neither, payloads cut anywhere (a start code across two
// packets among them), packets of no length and packets cut short in their
// header, zero bytes between packs, and the end code; with the output held
// back at random. Checks the chosen stream's bytes, each PTS and the byte it
// comes with, each SCR, and the end. A stream of ISO 11172 files can be
// given too (DEMUX_FILE, with DEMUX_ES its video stream as another program
// took it out): then the bytes are checked against that.
//
// Prints PASS <name> or FAIL <name>: <detail> per check; exits 1 on a failure.
#include "Vcdi_fmv_demux.h"
#include "verilated.h"

#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <string>
#include <vector>

namespace {

int failures = 0;
void check(const std::string &name, bool ok, const std::string &detail = "") {
    if (ok) std::printf("PASS %s\n", name.c_str());
    else { std::printf("FAIL %s: %s\n", name.c_str(), detail.c_str()); ++failures; }
}
uint32_t noise = 11172;
uint32_t rnd() { noise = noise * 1664525u + 1013904223u; return noise >> 8; }
int range(int lo, int hi) { return lo + int(rnd() % uint32_t(hi - lo + 1)); }
bool chance(int n) { return rnd() % uint32_t(n) == 0; }

// 2.4.3.2: a 33-bit time stamp in five bytes after a 4-bit prefix, with its marker bits.
void stamp(std::vector<uint8_t> &o, unsigned prefix, uint64_t t) {
    o.push_back(uint8_t(prefix << 4 | ((t >> 30) & 7) << 1 | 1));
    o.push_back(uint8_t(t >> 22)); o.push_back(uint8_t(((t >> 15) & 0x7f) << 1 | 1));
    o.push_back(uint8_t(t >> 7)); o.push_back(uint8_t((t & 0x7f) << 1 | 1));
}

struct Want { std::vector<uint8_t> es; std::vector<std::pair<size_t, uint64_t>> pts; std::vector<uint64_t> scr; };

std::vector<uint8_t> write_stream(Want &w, uint8_t chosen, long &cut, long &both, long &stuffed) {
    std::vector<uint8_t> o;
    uint8_t last3[3] = {1, 1, 1};
    for (int p = 0; p < 300; ++p) {
        for (int z = chance(5) ? range(1, 4) : 0; z; --z) o.push_back(0);
        const uint64_t scr = (uint64_t(rnd()) << 9 ^ rnd()) & ((1ull << 33) - 1);
        o.insert(o.end(), {0, 0, 1, 0xBA}); stamp(o, 2, scr);
        const uint32_t mux = rnd() & 0x3fffff;
        o.push_back(uint8_t(0x80 | (mux >> 15))); o.push_back(uint8_t(mux >> 7)); o.push_back(uint8_t(mux << 1 | 1));
        w.scr.push_back(scr);
        if (chance(4)) {                                               // a system header, skipped whole
            const int n = range(6, 20);
            o.insert(o.end(), {0, 0, 1, 0xBB, 0, uint8_t(n)});
            for (int k = 0; k < n; ++k) o.push_back(uint8_t(rnd()));
        }
        for (int q = range(0, 4); q; --q) {
            const int pick = range(0, 5);
            const uint8_t id = pick < 3 ? chosen : pick == 3 ? uint8_t(chosen ^ 1) : pick == 4 ? 0xC0 : 0xBE;
            std::vector<uint8_t> h;
            int t = 0;
            if (id != 0xBE) {
                const int st = chance(3) ? range(1, 16) : 0; stuffed += st > 0;
                for (int k = 0; k < st; ++k) h.push_back(0xFF);
                if (chance(2)) { h.push_back(uint8_t(0x40 | (rnd() & 0x3f))); h.push_back(uint8_t(rnd())); }
                t = range(0, 2);
            }
            const uint64_t pts = (uint64_t(rnd()) << 9 ^ rnd()) & ((1ull << 33) - 1);
            if (t == 1) stamp(h, 2, pts);
            else if (t == 2) { stamp(h, 3, pts); stamp(h, 1, pts + 3003); }
            else if (id != 0xBE) h.push_back(0x0F);
            int n = chance(20) ? 0 : range(0, 300);
            // The payload: random, but now and then a start code across this packet's end.
            std::vector<uint8_t> pay;
            for (int k = 0; k < n; ++k) pay.push_back(uint8_t(rnd()));
            if (n >= 2 && chance(4)) { pay[size_t(n - 2)] = 0; pay[size_t(n - 1)] = 0; }
            int len = int(h.size()) + n;
            bool short_head = false;
            if (id == chosen && !h.empty() && chance(30)) { len = range(0, int(h.size()) - 1); short_head = true; ++cut; }
            o.push_back(0); o.push_back(0); o.push_back(1); o.push_back(id); o.push_back(uint8_t(len >> 8)); o.push_back(uint8_t(len));
            const std::vector<uint8_t> body = [&] { std::vector<uint8_t> b = h; b.insert(b.end(), pay.begin(), pay.end()); b.resize(size_t(len)); return b; }();
            o.insert(o.end(), body.begin(), body.end());
            if (id == chosen && !short_head && n > 0) {
                if (t) { w.pts.push_back({w.es.size(), pts}); both += t == 2; }
                w.es.insert(w.es.end(), pay.begin(), pay.end());
            }
            (void)last3;
        }
    }
    o.insert(o.end(), {0, 0, 1, 0xB9});
    return o;
}

struct Got { std::vector<uint8_t> es; std::vector<std::pair<size_t, uint64_t>> pts; std::vector<uint64_t> scr; bool ended = false; int ends = 0; };

Got run(const std::vector<uint8_t> &in, uint8_t chosen, bool slow) {
    Vcdi_fmv_demux top; Got g;
    auto clock = [&]() { top.clk = 1; top.eval(); top.clk = 0; top.eval(); };
    top.reset = 1; top.in_valid = 0; top.out_ready = 0; top.stream_id = chosen; clock(); clock(); top.reset = 0;
    size_t at = 0;
    for (uint64_t guard = 0; guard < 4 * in.size() + 1000 && !(at == in.size() && !top.out_valid); ++guard) {
        top.in_valid = at < in.size() && !(slow && chance(3));
        if (at < in.size()) top.in_data = in[at];
        top.out_ready = !(slow && chance(2));
        top.eval();
        const bool took = top.in_valid && top.in_ready;
        if (top.out_valid && top.out_ready) {
            if (top.out_pts_valid) g.pts.push_back({g.es.size(), top.out_pts});
            g.es.push_back(top.out_data);
        }
        if (top.pack) g.scr.push_back(top.scr);
        clock();
        if (top.end_code) ++g.ends;
        if (took) ++at;
    }
    if (top.pack) g.scr.push_back(top.scr);
    g.ended = top.ended;
    return g;
}

std::vector<uint8_t> slurp(const char *path) {
    std::vector<uint8_t> v; FILE *f = std::fopen(path, "rb"); if (!f) return v;
    for (int c; (c = std::fgetc(f)) != EOF;) v.push_back(uint8_t(c));
    std::fclose(f); return v;
}

}  // namespace

int main(int argc, char **argv) {
    Verilated::commandArgs(argc, argv);
    if (const char *file = std::getenv("DEMUX_FILE")) {
        const std::vector<uint8_t> in = slurp(file), es = slurp(std::getenv("DEMUX_ES"));
        const Got g = run(in, 0xE0, false);
        std::printf("     %zu bytes in, %zu out, %zu PTS, %zu packs; the other program's stream %zu bytes\n", in.size(), g.es.size(), g.pts.size(), g.scr.size(), es.size());
        check("the file's video stream as the other program took it out", g.es == es);
        return failures ? 1 : 0;
    }
    long cut = 0, both = 0, stuffed = 0;
    Want w;
    const std::vector<uint8_t> in = write_stream(w, 0xE3, cut, both, stuffed);
    for (int slow = 0; slow < 2; ++slow) {
        const Got g = run(in, 0xE3, slow);
        const std::string how = slow ? " (held back)" : "";
        size_t first = 0; while (first < w.es.size() && first < g.es.size() && w.es[first] == g.es[first]) ++first;
        check("the chosen stream's bytes" + how, g.es == w.es, "first difference at " + std::to_string(first) + " of " + std::to_string(w.es.size()) + ", got " + std::to_string(g.es.size()));
        check("each PTS with its packet's first byte" + how, g.pts == w.pts, std::to_string(g.pts.size()) + " of " + std::to_string(w.pts.size()));
        check("each pack's SCR" + how, g.scr == w.scr, std::to_string(g.scr.size()) + " of " + std::to_string(w.scr.size()));
        check("the end code" + how, g.ended && g.ends == 1, std::to_string(g.ends) + " end pulses");
    }
    std::printf("     %zu bytes in, %zu of the stream, %zu PTS (%ld with a DTS), %ld packets cut in their header, %ld stuffed\n", in.size(), w.es.size(), w.pts.size(), both, cut, stuffed);
    check("the stream covered every kind", cut && both && stuffed);
    return failures ? 1 : 0;
}

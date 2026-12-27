// SPDX-License-Identifier: GPL-3.0-or-later
// Address translation for image_main.cpp: random translation tables for the 68030, the table
// search as the manual describes it, and faults for the handler in paging.S to deal with.
//
// The 16 Mbytes of the image are spread over physical memory in pieces. The tables start
// almost empty, so nearly every page has its first access end in a bus error. The
// handler tells the bench what PTEST found, the bench compares that with its own search and
// repairs the tables. While it does, it may also break them somewhere else.
#pragma once
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <map>
#include <vector>

struct Mmu {
    static const uint32_t TABLES = 0x40000000, TABLE_SIZE = 1u << 24;
    enum { S_B = 0x8000, S_L = 0x4000, S_S = 0x2000, S_W = 0x0800, S_I = 0x0400, S_M = 0x0200 };

    struct Found { unsigned status = 0; uint32_t desc = 0, frame = 0, gone = 0; bool ci = false, used = true; std::vector<uint32_t> path; std::vector<bool> wide; };
    struct Piece { uint32_t la, size; bool pinned; };        // of physical memory
    struct Spot { uint32_t la; unsigned fc; bool pinned; };

    uint8_t* t;                                               // the memory with the tables
    uint64_t x;
    uint32_t tc = 0, top = 0x100, phys = 0x80000000;
    uint64_t crp = 0, srp = 0;
    int ps, is, ti[4];
    bool fcl, sre;
    bool on = false;                                          // the program has turned it on
    bool hit = false;                                         // a table search got a random bus error
    bool pin = false;
    bool stale = false;                                       // an entry of the cache may still fault although its page is good now
    bool nested = false;                                      // the same, until the last flush: that handler may have run inside this one
    uint32_t again = 1;
    std::map<uint32_t, Piece> pieces;
    std::map<uint64_t, uint32_t> frames;                      // logical address and size to physical
    std::vector<Spot> spots;
    uint64_t repaired = 0, broken = 0, searched = 0;

    uint32_t rnd(uint32_t n) { x ^= x << 13; x ^= x >> 7; x ^= x << 17; return uint32_t(x >> 32) % n; }
    uint32_t get(uint32_t a) { a -= TABLES; if (a > TABLE_SIZE - 4) die("the search left the tables"); return t[a] << 24 | t[a + 1] << 16 | t[a + 2] << 8 | t[a + 3]; }
    void put(uint32_t a, uint32_t v) { a -= TABLES; for (int i = 0; i < 4; i++) t[a + i] = v >> (24 - 8 * i); }
    [[noreturn]] void die(const char* m) { printf("mmu: %s\n", m); exit(1); }

    Mmu(uint8_t* tables, uint64_t seed) : t(tables), x(seed * 0x9E3779B97F4A7C15ull + 12345) {
        for (int i = 0; i < 9; i++) rnd(2);
        for (;;) {                                            // widths that add up to 32
            ps = 8 + rnd(8); is = rnd(3) ? 0 : rnd(9); int left = 32 - ps - is, k = 0;
            for (int& v : ti) v = 0;
            for (; k < 4 && left; k++) { ti[k] = k == 3 ? left : 1 + rnd(left < 11 ? left : 11); left -= ti[k]; }
            bool ok = left == 0;
            for (int v : ti) ok &= v <= 11;
            if (ok) break;
        }
        if (ti[0] && ti[1] && ti[2] == 0 && rnd(2)) ti[3] = rnd(16);     // a width after a zero does not count
        fcl = rnd(2); sre = rnd(2);
        tc = 1u << 31 | sre << 25 | fcl << 24 | ps << 20 | is << 16 | ti[0] << 12 | ti[1] << 8 | ti[2] << 4 | ti[3];
        crp = root(); srp = root();
        pin = true;
        for (unsigned fc : {1, 2, 5, 6})
            for (uint32_t a : {0u, 0x7EF000u, 0x7F0000u, 0xFFF000u})
                for (uint32_t b = a; b < a + 0x1000; b += 1u << ps) fix(b, fc, fc == 5 || fc == 1);
        pin = false;
    }
    int width(int level) { return level > 3 ? 0 : level > 0 && !width(level - 1) ? 0 : ti[level]; }
    uint32_t table(int level, bool wide) {                    // -1: function codes
        uint32_t size = (level < 0 ? 8u : 1u << width(level)) * (wide ? 8 : 4), a = top;
        top += (size + 15) & ~15u;
        if (rnd(2)) top += 16 * rnd(9);
        if (top > TABLE_SIZE) die("no room for tables");
        return TABLES + a;
    }
    uint32_t loose() { return rnd(2) ? 0x80000000u : 0x7FFF0000u; }      // a limit that keeps nothing out
    uint64_t root() {
        bool wide = rnd(2);
        return uint64_t((fcl ? rnd(65536) << 16 : loose()) | (wide ? 3 : 2)) << 32 | table(fcl ? -1 : 0, wide);
    }

    // The table search of section 9.5, without its effects on the tables.
    Found search(unsigned fc, uint32_t la, int levels = 7) {
        Found f;
        uint64_t r = sre && (fc & 4) ? srp : crp;
        uint32_t base = uint32_t(r), lim = uint32_t(r >> 48) << 16;
        int kind = r >> 32 & 3, level = fcl ? -1 : 0, n = 0;
        bool limited = !fcl;
        f.gone = is;
        auto done = [&]() { if (f.status & (S_B | S_L)) f.status |= S_I; f.status |= n; return f; };
        auto rest = [&]() { return f.gone >= 32 ? 0 : la << f.gone >> f.gone; };
        while (n < levels) {
            uint32_t ix = level < 0 ? fc : la << f.gone >> (32 - width(level));
            if (limited && level >= 0 && (lim >> 31 ? ix < (lim >> 16 & 0x7FFF) : ix > lim >> 16)) { f.status |= S_L; return done(); }
            uint32_t at = (base & ~15u) + ix * (kind == 3 ? 8 : 4);
            if (level >= 0) f.gone += width(level);
            level++;
            bool last = level > 0 && !width(level), indirect = false;
        again:
            f.desc = at; f.path.push_back(at); f.wide.push_back(kind == 3); n++;
            uint32_t w = get(at), a = kind == 3 ? get(at + 4) : w;
            bool wide = kind == 3;
            if ((w & 3) == 0 || (indirect && (w & 3) != 1)) { f.status |= S_I; return done(); }
            if ((w & 2) && last) {                            // indirect
                kind = w & 3; at = a & ~3u; indirect = true;
                if (n == levels) return done();
                goto again;
            }
            if (w & 4) f.status |= S_W;
            if (wide && (w & 0x100) && !(fc & 4)) f.status |= S_S;
            f.used &= w >> 3 & 1;
            limited = wide; lim = w & 0xFFFF0000;
            if ((w & 3) == 1) {
                if (w & 0x10) f.status |= S_M;
                f.ci = w & 0x40;
                if (n < levels && !last && !indirect && limited) {
                    ix = la << f.gone >> (32 - width(level));
                    if (lim >> 31 ? ix < (lim >> 16 & 0x7FFF) : ix > lim >> 16) { f.status |= S_L; return done(); }
                }
                uint32_t mask = ~0u << ps;
                f.frame = (a & mask) + (rest() & mask);
                return done();
            }
            base = a; kind = w & 3;
        }
        return done();
    }
    bool good(const Found& f, unsigned fc, bool wr) { (void)fc; return !(f.status & (S_I | S_S)) && !(wr && (f.status & S_W)); }

    uint32_t frame(uint32_t la, uint32_t size) {
        la &= ~(size - 1);
        uint64_t key = uint64_t(la) << 32 | size;
        auto it = frames.find(key);
        if (it != frames.end() && (rnd(8) || size > 0x10000)) return it->second;
        uint32_t page = 1u << ps;
        phys += page * rnd(5);                                // a big piece need not be aligned to its size
        uint32_t p = phys; phys += size;
        if (phys < p) die("no room for pages");
        frames[key] = p; pieces[p] = {la, size, pin};
        return p;
    }
    // A page descriptor for the address, in the entry at `at`.
    void leaf(uint32_t at, bool wide, uint32_t la, uint32_t size, int level, unsigned fc, bool last) {
        uint32_t flags = 1 | rnd(2) << 3 | rnd(2) << 4 | (rnd(4) == 0 ? 0x40 : 0) | (!pin && rnd(6) == 0 ? 4 : 0);
        if (last && rnd(4) == 0) {                            // indirect
            bool w = rnd(2);
            uint32_t to = TABLES + top + 4 * rnd(3); top += 16; if (top > TABLE_SIZE) die("no room for tables");
            put(at, (wide ? rnd(1u << 30) << 2 : to) | (w ? 3 : 2)); if (wide) put(at + 4, to | rnd(4));
            at = to; wide = w;
        }
        uint32_t p = frame(la, size) | (last ? rnd(1u << (ps - 8)) << 8 : 0);        // address bits below the page do not count
        if (wide) {
            uint32_t lim = last || !width(level) ? rnd(65536) << 16 : loose();
            put(at + 4, p | rnd(256)); put(at, lim | flags | (!pin && rnd(6) == 0 ? 0x100 : 0));
        } else put(at, p | flags);
        if (!pin) spots.push_back({la, fc, false});
    }
    // Changes the tables until this access is allowed.
    void fix(uint32_t la, unsigned fc, bool wr) {
        for (int i = 0; i < 40; i++) {
            Found f = search(fc, la);
            if (good(f, fc, wr)) return;
            uint32_t at = f.path.empty() ? 0 : f.path.back();
            size_t k = f.path.size();
            if (f.status & S_L) put(at, (get(at) & 0xFFFF) | loose());
            else if (f.status & S_I) {
                bool wide = f.wide.back();
                int level = int(k) - (fcl ? 1 : 0);           // of the next table
                bool deep = level > 0 && !width(level);
                if (k >= 2 && (get(f.path[k - 2]) & 2) && deep && !width(level - 1)) {       // the target of an indirect one
                    put(f.path[k - 2], 0); continue;
                }
                uint32_t size = f.gone >= 32 ? 0 : uint32_t((1ull << 32) >> f.gone);
                if (deep || (level > 0 && size <= 0x100000 && size >= 1u << ps && rnd(3) == 0)) leaf(at, wide, la, size, level, fc, deep);
                else {
                    bool w = rnd(2);
                    uint32_t to = table(level, w), flags = (w ? 3 : 2) | rnd(2) << 3 | (!pin && rnd(12) == 0 ? 4 : 0);
                    if (wide) { put(at + 4, to | rnd(16)); put(at, loose() | flags | (!pin && rnd(12) == 0 ? 0x100 : 0)); }
                    else put(at, to | flags);
                }
            } else
                for (size_t j = 0; j < k; j++) {              // protection
                    uint32_t w = get(f.path[j]);
                    if ((w & 2) && j + 2 == k && (w & 3) != 1 && int(j) - (fcl ? 1 : 0) + 1 > 0 && !width(int(j) + 1 - (fcl ? 1 : 0))) continue;    // indirect: no flags
                    if (wr) w &= ~4u;
                    if (f.wide[j] && !(fc & 4)) w &= ~0x100u;
                    put(f.path[j], w);
                }
        }
        die("cannot repair the tables");
    }
    // Is the descriptor on the way to a page that has to stay?
    bool needed(uint32_t at) {
        for (unsigned fc : {1, 2, 5, 6})
            for (uint32_t a : {0u, 0x7EF000u, 0x7F0000u, 0xFFF000u})
                for (uint32_t b = a; b < a + 0x1000; b += 1u << ps)
                    for (uint32_t p : search(fc, b).path) if (p == at) return true;
        return false;
    }
    void breaks() {
        if (spots.empty()) return;
        Spot s = spots[rnd(spots.size())];
        Found f = search(s.fc, s.la);
        if (f.path.empty() || (f.status & S_I)) return;
        size_t j = f.path.size() - 1 - (rnd(4) == 0 ? rnd(f.path.size()) : 0);
        uint32_t at = f.path[j], w = get(at);
        if (needed(at)) return;
        bool leaf = j + 1 == f.path.size();
        broken++;
        switch (rnd(leaf ? 6 : 2)) {
            case 0: if (leaf || top < TABLE_SIZE / 2) put(at, w & ~3u); break;
            case 1: if (f.wide[j] && leaf) put(at, w | 0x100); else if (leaf) put(at, w & ~8u); break;
            case 2: put(at, w | 4); break;
            case 3: put(at, w & ~0x18u); break;
            case 4: put(at, w ^ 0x40); break;
            default: if (f.wide[j]) put(at, (w & 0xFFFF) | (rnd(2) ? 0xFFFF0000u : 0)); break;
        }
    }

    // A cycle at a physical address that is not in the tables. Returns its address in the image.
    uint32_t cycle(uint32_t a, unsigned fc, bool wr, bool ci) {
        if (a < 1u << 24) { if (on) die("a cycle without translation"); return a; }
        on = true;
        auto it = pieces.upper_bound(a);
        if (it == pieces.begin()) die("no such physical address");
        --it;
        if (a - it->first >= it->second.size) die("no such physical address");
        uint32_t la = it->second.la + (a - it->first);
        Found f = search(fc, la);
        const char* m = nullptr;
        if (!good(f, fc, wr)) m = "a cycle that the tables forbid";
        else if ((f.frame & ~0u << ps) != (a & ~0u << ps)) m = "a stale or wrong page";
        else if (f.ci != ci) m = "CIOUT does not follow CI";
        else if (!f.used) m = "a descriptor without U";
        else if (wr && !(f.status & S_M)) m = "a write without M";
        if (m) { printf("fc %u %s, logical %08x, physical %08x, search %04x %08x\n", fc, wr ? "write" : "read", la, a, f.status, f.frame); die(m); }
        return la & 0xFFFFFF;
    }
    // The handler has reported a fault. The answer tells it how to flush: 0 everything, 1 PFLUSH of the page, 2 PLOAD.
    int fault(uint32_t la, uint32_t desc, unsigned status, unsigned ssw) {
        unsigned fc = ssw & 7;
        bool wr = (ssw & 0x100) && (!(ssw & 0x40) || (ssw & 0x80));
        Found f = search(fc, la);
        if (!(status & S_B)) {
            if (f.status != status || f.desc != desc) {
                printf("fc %u, address %08x: PTEST found %04x at %08x, not %04x at %08x\n", fc, la, status, desc, f.status, f.desc);
                die("PTEST is wrong");
            }
        } else if (!hit) die("a bus error in a search that had none");
        // After a selective flush the entry of another page can still have its old fault. But never twice for one page.
        if (good(f, fc, wr) && ((!hit && !stale && !nested) || (!hit && again == la))) { printf("fc %u, address %08x, ssw %04x, search %04x\n", fc, la, ssw, f.status); die("a fault without a reason"); }
        again = good(f, fc, wr) && !hit ? la : 1;
        stale |= hit; nested = stale; hit = false; repaired++;
        fix(la, fc, wr);
        if (rnd(2)) { breaks(); fix(la, fc, wr); }
        else if (int answer = rnd(3)) { stale = true; return answer; }
        stale = false;
        return 0;
    }
};

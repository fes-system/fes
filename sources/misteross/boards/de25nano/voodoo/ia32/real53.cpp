// SPDX-License-Identifier: GPL-3.0-or-later
#include "Vfes_ia32_real53.h"
#include <cassert>
#include <cfenv>
#include <cmath>
#include <cstdint>
#include <cstdio>
#include <cstring>
#include <optional>
#include <map>
#include <random>

// All exponents used in arithmetic are chosen so the exact 53-bit rounded
// result also lies in the normal binary64 range, or is an exact zero.
static double from_bits(uint64_t u) {
    double d;
    memcpy(&d, &u, sizeof d);
    return d;
}
struct Real {
    uint32_t lo, hi, se;
    explicit Real(double x) {
        uint64_t bits;
        memcpy(&bits, &x, sizeof x);
        uint64_t m = (bits << 11) | (1ull << 63);
        lo = x == 0 ? 0 : uint32_t(m);
        hi = x == 0 ? 0 : uint32_t(m >> 32);
        se = ((bits >> 48) & 0x8000) | (x == 0 ? 0 : 15360 + ((bits >> 52) & 2047));
    }
    void assign(VlWide<3>& value) const {
        value[0] = lo;
        value[1] = hi;
        value[2] = se;
    }
    bool equals(const VlWide<3>& value) const {
        return value[0] == lo && value[1] == hi && value[2] == se;
    }
};
struct Expected {
    Real value;
    int slot;
    bool pe;
};
int main(int argc, char **argv) {
    Verilated::commandArgs(argc, argv);
    Vfes_ia32_real53 dut;
    std::mt19937_64 random(0xb415fc06);
    std::map<int, Expected> pipeline;
    std::optional<Expected> dividing;
    int due = 0;
    unsigned divisions = 0, collisions = 0;
    unsigned checked = 0, rejected = 0, early = 0, fallback = 0;
    assert(std::fesetround(FE_TONEAREST) == 0);
    for (int i = 0; i < 160025; ++i) {
        unsigned op = random() % 4, tag = random() & 7;
        uint64_t a = (random() & 0x800fffffffffffffull) | ((700 + random()%601) << 52);
        uint64_t b = (random() & 0x800fffffffffffffull) | ((700 + random()%601) << 52);
        if (i % 5 == 0) b = (b & 0x800fffffffffffffull) | ((a & 0x7ff0000000000000ull) - ((random()%60)<<52));
        if (i % 7 == 0) b = (a ^ (random() & (1ull<<63))) + (random() % 3) - 1;
        if (i % 11 == 0) b = (a & 0xfff0000000000000ull) - (53ull<<52);
        if (i % 13 == 0) a |= 0x000fffffffffffffull;
        if (i % 17 == 0) b = a ^ (1ull<<63);
        if (i % 19 == 0) b = a;
        if (i % 23 == 0) a &= 0xfff0000000000000ull;
        constexpr uint64_t low = (1ull << 27)-1;
        if (i % 6 < 2) {
            a &= ~low;
            b &= ~low;
            if (i % 31 == 0) a |= 1ull << 26;
        }
        if (i % 37 < 3) a &= 1ull << 63;
        if (i % 37 >= 2 && i % 37 < 5) b &= 1ull << 63;
        bool zero = !(a<<1) || !(b<<1);
        volatile double x = from_bits(a), y = from_bits(b);
        Real(x).assign(dut.a);
        Real(y).assign(dut.b);
        dut.valid = i % 29 != 0 && i < 160000;
        dut.tag = tag;
        dut.reset = i == 0 || i == 30001;
        dut.precision_mode = 2;
        dut.round_mode = 0;
        dut.op = op;
        bool eligible = false;
        switch (i % 71) {
        case 0: dut.precision_mode = 3; break;
        case 1: dut.precision_mode = 0; break;
        case 2: dut.round_mode = 1; break;
        case 3: dut.op = 4; break;
        case 4: dut.a[0] |= 1; break;
        case 5: dut.b[2] = 0x7fff; break;
        case 6: dut.b[1] = 0x1234; break;
        case 7: dut.a[2] = 0; dut.a[0] = 1; break;
        case 8: dut.a[2] = 0x2fff; break;
        case 9: dut.b[2] = 0x5000; break;
        default: eligible = !zero || (op != 3 && bool(a<<1) != bool(b<<1)); break;
        }
        dut.clk = 0;
        dut.eval();
        assert(dut.eligible == eligible);
        rejected += !eligible;
        if (eligible && !dut.reset)
            assert(dut.ready == (op != 3 || !dividing));
        std::feclearexcept(FE_ALL_EXCEPT);
        volatile double answer = op == 0 ? x+y : op == 1 ? x-y : op == 2 ? x*y : x/y;
        bool pe = std::fetestexcept(FE_INEXACT);
        std::optional<Expected> expected;
        if (dut.reset) {
            pipeline.clear();
            dividing.reset();
        } else {
            if (dut.valid && eligible && dut.ready) {
                Expected result{Real(answer), int(tag), pe};
                if (op == 3) {
                    dividing = result;
                    due = i + 19;
                } else {
                    bool exact = zero || (op == 2 && !((a|b) & low));
                    bool narrow = exact && !pipeline.count(i+1);
                    if (narrow) {
                        ++early;
                        assert(!pe);
                    } else if (exact) ++fallback;
                    auto inserted = pipeline.emplace(i + (narrow ? 1 : 3), result);
                    assert(inserted.second);
                }
            }
            auto now = pipeline.find(i);
            if (now != pipeline.end()) {
                expected = now->second;
                pipeline.erase(now);
                if (dividing && i >= due) ++collisions;
            } else if (dividing && i >= due) {
                expected = dividing;
                dividing.reset();
                ++divisions;
            }
        }
        dut.clk = 1;
        dut.eval();
        assert(dut.returned == expected.has_value());
        if (!expected) continue;
        const auto& top = *expected;
        if (dut.inexact != top.pe || dut.slot != top.slot || !top.value.equals(dut.value)) {
            fprintf(stderr, "cycle %d expected %04x %08x %08x #%d pe=%d, got %04x %08x %08x #%d pe=%d\n",
                    i, top.value.se, top.value.hi, top.value.lo, top.slot, top.pe,
                    dut.value[2], dut.value[1], dut.value[0], dut.slot, dut.inexact);
            return 1;
        }
        checked++;
    }
    assert(pipeline.empty() && !dividing);
    assert(checked > 90000 && rejected > 20000 && divisions > 5000 && collisions > 3000);
    assert(early > 900 && fallback > 3000);
    printf("PASS %u early exact results, %u full pipeline conflicts\n", early, fallback);
    printf("PASS %u quotients, %u result-port conflicts\n", divisions, collisions);
    printf("PASS real53 %u normal arithmetic results incl PE and %u rejected operations\n", checked, rejected);
}

// SPDX-License-Identifier: GPL-3.0-or-later
// cdi_fmv_idct against the accuracy test of IEEE 1180-1990 (cited by
// ISO 11172-2 annex A), and bit for bit against the integer twin below, the
// arithmetic its header states, on full-range, single-coefficient and zero
// blocks, with the handshakes held at random.
//
// Prints PASS <name> or FAIL <name>: <detail> per check; exits 1 on a failure.
#include "Vcdi_fmv_idct.h"
#include "verilated.h"

#include <cmath>
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <string>

namespace {

int failures = 0;

void check(const std::string &name, bool ok, const std::string &detail = "") {
    if (ok) std::printf("PASS %s\n", name.c_str());
    else { std::printf("FAIL %s: %s\n", name.c_str(), detail.c_str()); ++failures; }
}

// 2.4.4.1's basis, c(k) / 2 * cos((2n + 1) k pi / 16).
double basis(int n, int k) { return (k ? 1.0 : std::sqrt(0.5)) / 2.0 * std::cos((2 * n + 1) * k * M_PI / 16.0); }

// The twin: the RTL header's arithmetic.
struct Twin {
    int64_t K[8][8];
    Twin() { for (int n = 0; n < 8; ++n) for (int k = 0; k < 8; ++k) K[n][k] = std::llround(basis(n, k) * 32768.0); }
    void run(const int *in, int *out) const {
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
};

struct Part {
    Vcdi_fmv_idct top;
    uint32_t noise = 12345;
    bool stall = false;
    uint32_t next() { noise = noise * 1664525u + 1013904223u; return noise >> 16; }
    void clock() { top.clk = 1; top.eval(); top.clk = 0; top.eval(); }
    Part() { top.reset = 1; top.in_valid = 0; top.out_ready = 0; clock(); clock(); top.reset = 0; }
    // One block through the part; returns false if it never finished.
    bool run(const int *in, int *out) {
        int sent = 0, got = 0;
        for (int guard = 0; guard < 4000 && got < 64; ++guard) {
            top.in_valid = sent < 64 && !(stall && next() % 3 == 0);
            top.in_coef = int16_t(sent < 64 ? in[sent] : 0) & 0xfff;
            top.out_ready = !(stall && next() % 3 == 0);
            top.eval();
            const bool take = top.in_valid && top.in_ready;
            const bool give = top.out_valid && top.out_ready;
            if (give) out[got++] = int16_t(uint16_t(top.out_pel) << 7) >> 7;
            clock();
            if (take) ++sent;
        }
        top.in_valid = 0; top.out_ready = 0;
        return got == 64;
    }
};

uint32_t randx = 1;
long ieee_random(long L, long H) {   // the standard's generator, values in -L..H (its long arithmetic, modulo 2^32)
    randx = randx * 1103515245u + 12345u;
    const long i = long(randx & 0x7ffffffeu);
    double x = double(i) / double(0x7fffffff);
    x *= (L + H + 1);
    return long(x) - L;
}

}  // namespace

int main(int argc, char **argv) {
    Verilated::commandArgs(argc, argv);
    Part part; Twin twin;
    long mismatches = 0, unfinished = 0;
    auto through = [&](const int *in, int *out) {
        if (!part.run(in, out)) ++unfinished;
        int want[64]; twin.run(in, want);
        for (int i = 0; i < 64; ++i) if (out[i] != want[i]) { ++mismatches; break; }
    };

    // The accuracy test: 10000 blocks of random pixels in -L..H for each
    // range, and again negated; forward DCT in double precision, rounded and
    // limited to -2048..2047; the reference inverse in double precision,
    // rounded and limited to -256..255.
    const long ranges[3][2] = {{256, 255}, {5, 5}, {300, 300}};
    for (const auto &range : ranges) for (int sign = 1; sign >= -1; sign -= 2) {
        randx = 1;
        long peak = 0; double square[64] = {}, mean[64] = {};
        for (int b = 0; b < 10000; ++b) {
            double pixel[64]; for (double &p : pixel) p = double(ieee_random(range[0], range[1]) * sign);
            int coef[64], ref[64], got[64];
            for (int v = 0; v < 8; ++v) for (int u = 0; u < 8; ++u) {
                double s = 0; for (int y = 0; y < 8; ++y) for (int x = 0; x < 8; ++x) s += basis(y, v) * basis(x, u) * pixel[y * 8 + x];
                const long c = long(std::floor(s + 0.5)); coef[v * 8 + u] = int(c < -2048 ? -2048 : c > 2047 ? 2047 : c);
            }
            for (int y = 0; y < 8; ++y) for (int x = 0; x < 8; ++x) {
                double s = 0; for (int v = 0; v < 8; ++v) for (int u = 0; u < 8; ++u) s += basis(y, v) * basis(x, u) * coef[v * 8 + u];
                const long r = long(std::floor(s + 0.5)); ref[y * 8 + x] = int(r < -256 ? -256 : r > 255 ? 255 : r);
            }
            through(coef, got);
            for (int i = 0; i < 64; ++i) {
                const long e = got[i] - ref[i];
                if (std::labs(e) > peak) peak = std::labs(e);
                square[i] += double(e * e); mean[i] += double(e);
            }
        }
        double pmse = 0, omse = 0, pmean = 0, omean = 0;
        for (int i = 0; i < 64; ++i) {
            square[i] /= 10000; mean[i] /= 10000;
            pmse = std::fmax(pmse, square[i]); omse += square[i];
            pmean = std::fmax(pmean, std::fabs(mean[i])); omean += mean[i];
        }
        omse /= 64; omean = std::fabs(omean / 64);
        char name[64], detail[160];
        std::snprintf(name, sizeof name, "IEEE 1180 L=%ld H=%ld sign %+d", range[0], range[1], sign);
        std::snprintf(detail, sizeof detail, "peak %ld, pixel mse %.4f, overall mse %.4f, pixel mean %.4f, overall mean %.5f", peak, pmse, omse, pmean, omean);
        std::printf("     %s\n", detail);
        check(name, peak <= 1 && pmse <= 0.06 && omse <= 0.02 && pmean <= 0.015 && omean <= 0.0015, detail);
    }

    // Zero in, zero out (the test's last requirement).
    { int in[64] = {}, out[64]; through(in, out); bool zero = true; for (int v : out) zero = zero && v == 0; check("zero block gives zero", zero); }

    // Single coefficients at every place, at the ends of the range.
    const int values[] = {-2048, -1000, -1, 1, 1000, 2047};
    for (int place = 0; place < 64; ++place) for (int value : values) {
        int in[64] = {}, out[64]; in[place] = value; through(in, out);
    }
    // The widest values each pass can make: F(v, u) = +-2048 with the signs
    // of K(y, v) K(x, u), which drives t(y, u) and then f(y, x) to their
    // bounds, for every (y, x), and negated.
    for (int y = 0; y < 8; ++y) for (int x = 0; x < 8; ++x) for (int sign = 1; sign >= -1; sign -= 2) {
        int in[64], out[64];
        for (int v = 0; v < 8; ++v) for (int u = 0; u < 8; ++u) {
            const int s = sign * (twin.K[y][v] < 0 ? -1 : 1) * (twin.K[x][u] < 0 ? -1 : 1);
            in[v * 8 + u] = s > 0 ? 2047 : -2048;
        }
        through(in, out);
    }
    // Full-range blocks, some sparse and some dense, with the handshakes held.
    part.stall = true;
    long clipped = 0;
    for (int b = 0; b < 20000; ++b) {
        int in[64], out[64];
        const unsigned density = 1 + part.next() % 64;
        for (int &c : in) c = part.next() % 64 < density ? int(part.next() % 4096) - 2048 : 0;
        through(in, out);
        for (int v : out) if (v == -256 || v == 255) { ++clipped; break; }
    }
    check("every block finished", unfinished == 0, std::to_string(unfinished) + " did not");
    check("bit for bit with the twin", mismatches == 0, std::to_string(mismatches) + " blocks differ");
    check("full-range blocks reach the limits", clipped > 1000, std::to_string(clipped) + " blocks clipped");
    return failures ? 1 : 0;
}

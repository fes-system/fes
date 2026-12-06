// SPDX-License-Identifier: GPL-2.0-or-later
#include "Vpattern_count_bench.h"
#include "verilated.h"
#include <cstdint>
#include <iostream>

static void require(bool ok, const char* message) {
    if (!ok) {
        std::cerr << message << '\n';
        std::exit(1);
    }
}

template <typename W>
static void copy6(const W& src, uint32_t dst[6]) {
    for (int i = 0; i < 6; ++i)
        dst[i] = src[i];
}

static bool same6(const uint32_t a[6], const uint32_t b[6]) {
    for (int i = 0; i < 6; ++i)
        if (a[i] != b[i])
            return false;
    return true;
}

static uint32_t sum6(const uint32_t a[6]) {
    uint32_t total = 0;
    for (int i = 0; i < 6; ++i)
        total += a[i];
    return total;
}

static void tick(Vpattern_count_bench& top) {
    top.clk = 1;
    top.eval();
    top.clk = 0;
    top.eval();
}

struct Run {
    const char* name;
    unsigned corrupt_phases;
    bool last_only;
    bool withhold;
    // The last counted word is still one cycle behind pass/fail.
    bool skew;
    uint32_t counts[6];
};

// Each run's table replaces the previous one. The copy is taken only after
// the deferred final count, so pass/fail and the next clock still show the
// previous table.
static void run_once(Vpattern_count_bench& top, const Run& run) {
    uint32_t before[6];
    copy6(top.latched, before);

    top.corrupt_phases = run.corrupt_phases;
    top.corrupt_last_only = run.last_only;
    top.withhold_done = run.withhold;
    top.reset = 1;
    for (int i = 0; i < 4; ++i)
        tick(top);
    top.reset = 0;

    bool finished = false;
    for (int i = 0; i < 40000 && !finished; ++i) {
        tick(top);
        finished = top.pass || top.fail;
    }
    require(finished, run.name);

    uint32_t now[6], live[6];
    copy6(top.latched, now);
    // pass/fail is visible before the snapshot, and before the deferred count.
    require(same6(now, before), run.name);
    copy6(top.live, live);
    if (run.skew)
        require(sum6(live) + 1 == top.errors, run.name);
    else
        require(sum6(live) == top.errors, run.name);

    tick(top);
    copy6(top.latched, now);
    require(same6(now, before), run.name);
    copy6(top.live, live);
    require(sum6(live) == top.errors, run.name);

    tick(top);
    uint32_t got[6];
    copy6(top.latched, got);
    require(same6(got, run.counts), run.name);
    copy6(top.live, live);
    require(same6(live, run.counts), run.name);
    require(top.errors == sum6(run.counts), run.name);
    require(static_cast<bool>(top.fail) == (sum6(run.counts) != 0), run.name);
    require(static_cast<bool>(top.pass) == (sum6(run.counts) == 0), run.name);
    require(top.latched_ok, run.name);
}

int main() {
    Vpattern_count_bench top;
    top.clk = 0;
    top.reset = 1;
    top.corrupt_phases = 0;
    top.corrupt_last_only = 0;
    top.withhold_done = 0;
    top.eval();

    const Run runs[] = {
        {"phase 0 and INVR final words", 0x21, true, false, true, {1, 0, 0, 0, 0, 1}},
        {"INVR final word only", 0x20, true, false, true, {0, 0, 0, 0, 0, 1}},
        {"clean pass", 0, true, false, false, {0, 0, 0, 0, 0, 0}},
        {"5555 final word", 0x04, true, false, false, {0, 0, 1, 0, 0, 0}},
        {"every read fails", 0x3f, false, false, true, {4, 4, 4, 4, 4, 4}},
        {"timeout on the first word", 0, true, true, true, {1, 0, 0, 0, 0, 0}},
    };
    for (const Run& run : runs)
        run_once(top, run);

    std::cout << "PASS: pattern table matches the total, including the final word\n";
    return 0;
}

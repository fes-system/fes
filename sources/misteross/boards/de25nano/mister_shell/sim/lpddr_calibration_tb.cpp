// SPDX-License-Identifier: GPL-3.0-or-later
// fes_mister_lpddr_calibration against an AXI4-Lite status register that takes
// an address and answers after any wait. It must read again until bit 0 is
// set and report nothing before then; keep its address request still until
// taken; ask for one answer per address; never read again once calibrated;
// and start over, uncalibrated, after a reset.
#include "Vfes_mister_lpddr_calibration.h"
#include "verilated.h"
#include <cstdio>
#include <cstdlib>
#include <random>

namespace {
std::mt19937_64 rng(0x4c50444452);
bool chance(int percent) { return static_cast<int>(rng() % 100) < percent; }
std::uint64_t now = 0;

[[noreturn]] void fail(const char* what) {
    std::fprintf(stderr, "lpddr_calibration_tb: %s at clock %llu\n", what, static_cast<unsigned long long>(now));
    std::exit(1);
}
void check(bool ok, const char* what) { if (!ok) fail(what); }
}

int main(int argc, char** argv) {
    Verilated::commandArgs(argc, argv);
    Vfes_mister_lpddr_calibration dut;
    unsigned reads_total = 0;
    for (int round = 0; round < 200; ++round) {
        // The status reads busy this many times, then calibrated.
        const unsigned busy_reads = static_cast<unsigned>(rng() % 6);
        unsigned reads = 0;
        bool owed = false;
        dut.reset_n = 0; dut.arready = 0; dut.rvalid = 0; dut.rdata_calibrated = 1;
        dut.clk = 0; dut.eval(); dut.clk = 1; dut.eval();
        check(!dut.calibrated && !dut.arvalid && !dut.rready, "reset leaves a request or a result");
        dut.reset_n = 1;
        const int length = 400 + static_cast<int>(rng() % 400);
        for (int cycle = 0; cycle < length; ++cycle, ++now) {
            dut.clk = 0; dut.eval();
            // The register's side of this clock edge, from what the reader held before it.
            const bool take_address = dut.arvalid && dut.arready;
            const bool take_data = dut.rvalid && dut.rready;
            if (take_address) { check(!owed, "a second address before the first answer"); owed = true; ++reads; }
            if (take_data) { check(owed, "an answer nobody asked for was taken"); owed = false; }
            const bool held = dut.arvalid && !dut.arready;
            const bool before = dut.calibrated;
            dut.clk = 1; dut.eval();
            if (held) check(dut.arvalid, "the address request dropped before it was taken");
            if (take_data) {
                const bool done = reads > busy_reads;
                check(dut.calibrated == done, "the result is not bit 0 of the answer");
            } else {
                check(dut.calibrated == before, "the result changed without an answer");
            }
            if (dut.calibrated) check(!dut.arvalid, "read again after calibration");
            // The register's next outputs.
            dut.arready = chance(40);
            if (take_data || !owed) dut.rvalid = 0;
            if (owed && !dut.rvalid && chance(30)) {
                dut.rvalid = 1;
                dut.rdata_calibrated = reads > busy_reads;
            }
            if (!dut.rvalid) dut.rdata_calibrated = chance(50);  // the bus is anything between answers
        }
        check(dut.calibrated, "never calibrated");
        check(reads == busy_reads + 1, "read count differs from the status history");
        reads_total += reads;
    }
    std::printf("lpddr_calibration_tb: PASS, %u reads in 200 rounds\n", reads_total);
    return 0;
}

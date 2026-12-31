// SPDX-License-Identifier: GPL-2.0-or-later
// Exercise the guest side of the shared HPS window independently of
// the processor. Return beat zero on acceptance and gap all later beats.
#include <cstdint>
#include <cstdio>
#include <stdexcept>
#include <verilated.h>
#include "Vfes_sst1_dma.h"

namespace {
Vfes_sst1_dma d;
constexpr unsigned guest = 1u << 20;
constexpr unsigned base = 0x31123000;
void check(bool ok, const char* message) {
    if (!ok) throw std::runtime_error(message);
}

void tick(bool ack = false, bool fault = false) {
    d.clk = 0;
    d.eval();
    check(d.cpu_ack == ack && d.fault == fault, "wrong response or fault");
    d.clk = 1;
    d.eval();
}

uint32_t pattern(unsigned line, unsigned lane, unsigned version) {
    return line * 31 + lane + (version << 28);
}

void reply(unsigned line, unsigned version) {
    d.eval();
    for (unsigned n=0; n<8; ++n)
        check(d.cpu_reply[n] == pattern(line,n,version), "wrong or stale line");
}

// Start and finish on a single beat, then exercise lookahead on all
// four positions in each 256-bit line, including stalled boundaries.
// The register at the RAM output must never select a padding record.
void setup(unsigned count) {
    d.records = count;
    d.start = 1;
    tick();
    d.start = 0;
    tick();
    check(d.win_read && !d.win_write && d.win_burstcount == (count+1)/2 &&
          d.win_address == base+(64u<<20), "bad command burst");
    for (unsigned i=0; i<(count+1)/2; ++i) {
        for (unsigned lane=0; lane<4; ++lane)
            d.win_readdata[lane] = (lane&1 ? 0x7f000000u : 0x09000000u) + i*2 + lane/2;
        d.win_readdatavalid = 1;
        tick();
    }
    d.win_readdatavalid = 0;
    check(!d.valid, "missing command prefetch");
    tick();
    for (unsigned i=0; i<count; ++i) {
        for (unsigned t=0; t<=1+i%3; ++t) {
            d.ready = t==1+i%3;
            d.eval();
            check(d.valid && d.word == 0x7f00000009000000ull + (uint64_t(i)<<32) + i,
                  "bad registered command");
            tick();
        }
    }
    d.ready = 0;
    check(!d.valid && d.idle, "command overrun");
}

enum class Tail { normal, cancel, error };
void fetch(unsigned line, unsigned lines, unsigned version=1, Tail tail=Tail::normal) {
    d.cpu_line = line;
    d.cpu_request = 1;
    d.win_waitrequest = 1;
    tick();
    for (unsigned i=0; i<3; ++i) {
        d.eval();
        check(d.win_read && !d.win_write && d.win_byteenable == 65535 &&
              d.win_burstcount == lines*2 && d.win_address == base+(64u<<20)+line*32,
              "unstable or out-of-range burst");
        tick();
    }
    d.win_waitrequest = 0;
    for (unsigned k=0; k<2*lines; ++k) {
        if (k) tick();
        if (k == 2 && tail == Tail::cancel) d.enable = 0;
        d.win_readdatavalid = 1;
        d.win_response = k == 3 && tail == Tail::error ? 2 : 0;
        for (unsigned i=0; i<4; ++i)
            d.win_readdata[i] = pattern(line+k/2,(k%2)*4+i,version);
        if (k == 1) reply(line,version);
        tick(k == 1, d.win_response != 0);
        d.win_readdatavalid = d.win_response = 0;
        if (k == 1) {
            // Nothing on the tail may still depend on the command bus.
            d.cpu_request = 0;
            d.cpu_line = 0;
        }
    }
    d.enable = 1;
    tick();
    check(d.idle, "did not drain burst");
}

void hit(unsigned line, unsigned version=1) {
    d.cpu_line = line;
    d.cpu_request = 1;
    tick();
    reply(line,version);
    check(!d.win_read && !d.win_write, "hit touched HPS port");
    tick(true);
    d.cpu_request = 0;
    tick();
}

void evict(unsigned line) {
    d.cpu_line = line;
    d.cpu_store = d.cpu_request = 1;
    for (unsigned i=0; i<8; ++i) d.cpu_payload[i] = pattern(line,i,2);
    tick();
    for (unsigned half=0; half<2; ++half) {
        check(d.win_write && !d.win_read && d.win_burstcount == 2 &&
              d.win_address == base+(64u<<20)+line*32, "wrong eviction burst");
        for (unsigned i=0; i<4; ++i)
            check(d.win_writedata[i] == pattern(line,half*4+i,2), "eviction data");
        tick();
    }
    d.win_writeresponsevalid = 1;
    tick(true);
    d.win_writeresponsevalid = d.cpu_request = d.cpu_store = 0;
    tick();
}
}

int main() {
    d.reset = 1;
    d.grant_valid = d.enable = 1;
    d.grant_base = base;
    tick();
    d.reset = 0;
    setup(1);
    setup(63);
    setup(64);
    d.cpu_request = 1;
    d.cpu_line = guest-5;
    tick(false,true);
    d.cpu_line = guest-1;
    d.cpu_store = 1;
    tick(false,true);
    d.cpu_store = 0;
    for (unsigned i=1; i<=4; ++i) fetch(guest-i,1);
    // Wrap the 16 slots. A write invalidates just its own line.
    unsigned p = guest+14;
    fetch(p,4);
    for (unsigned i=1; i<4; ++i) hit(p+i);
    evict(p+1);
    hit(p+2);
    fetch(p+1,4,2);
    hit(p+2,2);
    fetch(p+17,4);
    fetch(p+1,4,2);
    for (unsigned i=1; i<=4; ++i) fetch(2*guest-i,i);
    // Never reuse a partially filled entry after hold or a bus error.
    fetch(p+32,4,1,Tail::cancel);
    fetch(p+35,4,2);
    fetch(p+64,4,1,Tail::error);
    fetch(p+67,4,2);
    hit(p+68,2);
    // Hold between a hit lookup and the registered response.
    d.cpu_line = p+68;
    d.cpu_request = 1;
    tick();
    d.enable = 0;
    tick();
    d.cpu_request = 0;
    d.enable = 1;
    fetch(p+68,4,3);
    std::puts("PASS guest read-ahead, boundaries, hits, evictions, stalls, cancellation and faults");
}

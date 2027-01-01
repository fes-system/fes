// SPDX-License-Identifier: GPL-2.0-or-later
// Exercise the guest side of the shared HPS window independently of
// the processor. Return beat zero on acceptance and gap all later beats.
#include <array>
#include <vector>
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
// Standalone queue test. Do not model memory as an always-ready wire.
// Use per-beat delays, delayed write responses and an ordered scoreboard.
constexpr unsigned ring = base + (128u<<20);
using Beat = std::array<uint32_t,4>;

void send(uint64_t value) {
    d.posted_valid = 1;
    d.posted_word = value;
    d.eval();
    check(d.posted_ready, "queue rejected test input");
    tick();
    d.posted_valid = 0;
}
void restart() {
    d.enable = d.app_run = d.app_ready = d.posted_valid = 0;
    tick();
    check(!d.app_valid && d.idle, "did not drain after hold");
    d.enable = d.app_run = 1;
}
void queue_test() {
    restart();
    constexpr uint64_t swap = uint64_t(0x128)<<32;
    auto submit = [](bool expensive) {
        d.app_ready=1;
        for (unsigned i=0; i<12; ++i) send(((expensive ? 5ull : 4ull)<<54)|i);
        send(swap);
        tick();
        tick();
        check(!d.app_valid && d.posted_ready, "stuck snapshot");
        d.app_ready=0;
    };
    // Reset opens the spill window for nine draws. An expensive
    // snapshot reopens it for the triggering swap and eight more.
    for (bool refresh : {false,true}) {
        for (unsigned count : {0u,8u,9u}) {
            if (refresh) for (unsigned i=0; i<9; ++i) submit(false);
            for (unsigned i=0; i<count; ++i) submit(refresh && !i);
            // One held output and 63 FIFO entries. Only an open
            // window can admit the 64th entry to complete a burst.
            for (unsigned i=0; i<64; ++i) send(uint64_t(0x104)<<32);
            bool open = refresh ? count==8 : count<9;
            for (unsigned i=0; i<8; ++i) {
                tick();
                check(!d.win_write && !d.win_read && d.posted_ready==open,
                      "wrong posting window");
            }
            restart();
        }
    }

    // Only FBI swaps consume a credit. The broadcast and FBI alias
    // count, a TMU-only write and a snapshot at the same offset do not.
    constexpr uint64_t alias = uint64_t(0x528)<<32;
    constexpr uint64_t texture = uint64_t(0x928)<<32;
    constexpr uint64_t sample = (4ull<<54)|swap;
    for (unsigned count : {0u,9u,10u}) {
        for (unsigned i=0; i<count; ++i) submit(i==9);
        for (auto item : {texture,sample,swap,alias}) send(item);
        // Keep offering a third swap through the stall, then accept
        // it in the same cycle that the second swap leaves.
        d.posted_valid=1;
        d.posted_word=swap|1;
        for (unsigned i=0; i<20; ++i) {
            d.eval();
            check(!d.posted_ready && !d.win_read && !d.win_write, "wrong swap credit count");
            tick();
        }
        d.app_ready=1;
        for (auto item : {texture,sample,swap,alias}) {
            d.eval();
            check(d.app_valid && d.app_word==item, "lost local record");
            check(d.posted_ready==(item==alias), "wrong credit release");
            tick();
        }
        d.app_ready=0;
        send(alias|2);
        check(!d.posted_ready, "lost simultaneous swap update");
        d.app_ready=1;
        for (auto item : {swap|1,alias|2}) {
            check(d.app_valid && d.app_word==item, "lost replacement swap");
            tick();
        }
        check(!d.app_valid && d.posted_ready, "swap credits lost");
        restart();
    }

    // The third credit opens exactly at the deadline, remains open
    // through a long stall and closes as the first swap leaves. The
    // second pass also exercises an add and drop on the same edge.
    constexpr unsigned deadline = 524288;
    for (unsigned pass=0; pass<2; ++pass) {
        send(swap|1);
        send(alias|2);
        for (unsigned i=2; i<deadline; ++i) {
            check(!d.posted_ready, "third credit opened early");
            tick();
        }
        check(d.posted_ready, "third credit did not open");
        for (unsigned i=0; i<(pass ? 0u : (1u<<20)); ++i) {
            tick();
            check(d.posted_ready, "third credit expired");
        }
        check(d.app_valid && d.app_word==(swap|1), "held swap changed");
        d.app_ready=pass;
        send(swap|3);
        check(!d.posted_ready, "swap limit or deadline reset");
        if (!pass) {
            tick();
            check(!d.posted_ready, "fourth credit opened");
            d.app_ready=1;
            tick();
        }
        d.app_ready=0;
        for (unsigned i=0; i<deadline; ++i) {
            check(!d.posted_ready, "handoff did not restart deadline");
            tick();
        }
        check(d.posted_ready, "credit did not reopen");
        d.app_ready=1;
        for (auto item : {alias|2,swap|3}) {
            check(d.app_valid && d.app_word==item, "late credit changed order");
            tick();
        }
        check(!d.app_valid && d.posted_ready, "late credit drain");
        // A hold must discard the elapsed time as well as queued data.
        for (unsigned i=0; i<deadline; ++i) tick();
        restart();
    }

    // Back up across the entire 2 MiB aperture, resume from an odd
    // column and wrap both pointers. Only the synthesised controller
    // knows which records went to memory and which stayed local.
    constexpr unsigned records=570003;
    auto word=[](unsigned i) {
        // More than 4096 blocks between swaps so the ring fills
        // before the second swap reaches the stalled sink.
        unsigned n=i%270000;
        uint64_t header=n<12 ? 5u<<22 : n==12 ? 0x528 : 0x4104;
        if (i==records-1) header=3u<<23;
        return (header<<32) | (i*0xc7234501u);
    };
    std::vector<Beat> ram(4096*32);
    unsigned pushed=0, popped=0, put=0, get=0, left=0, tx=0, rx=0;
    unsigned delay=0, pending=0, count=0, rng=0x291035u;
    bool stopped=false, stalled=false, offering=false;
    uint64_t offered=0;
    Beat held{};
    for (unsigned n=0; n<3000000 && popped<records; n++) {
        rng=rng*1664525u+1013904223u;
        d.posted_valid=pushed<records && (d.posted_valid || (rng&7));
        d.posted_word=word(pushed);
        d.app_ready=n>670000 && (rng & 0x1c0);
        d.win_waitrequest=(rng&0xc00)==0;
        d.win_writeresponsevalid=delay==1;
        d.win_readdatavalid=pending && !delay && (rng & 0x7000);
        if (d.win_readdatavalid)
            for(unsigned k=0; k<4; k++) d.win_readdata[k]=ram.at(rx)[k];
        d.eval();
        bool push=d.posted_valid && d.posted_ready;
        bool pop=d.app_valid && d.app_ready;
        if (offering) check(d.app_valid && d.app_word==offered, "queue changed under output stall");
        offering=d.app_valid && !d.app_ready;
        offered=d.app_word;
        if (stalled) {
            check(d.win_write, "dropped queued write");
            for (unsigned k=0; k<4; k++) check(held[k]==d.win_writedata[k], "unstable queue data");
        }
        stalled=d.win_write && d.win_waitrequest;
        if (stalled) for (unsigned k=0; k<4; k++) held[k]=d.win_writedata[k];
        if (d.win_write || d.win_read)
            check(d.win_write!=d.win_read && !pending && !delay && d.win_burstcount==32 &&
                  d.win_byteenable==0xffff, "invalid queue burst");
        if (d.win_write) {
            check(d.win_address==ring+512*(put%4096) && put-get<4096, "out-of-range queue write");
            if (!d.win_waitrequest) {
                if (!left) { left=32; tx=32*(put%4096); }
                for(unsigned k=0; k<4; k++) ram.at(tx)[k]=d.win_writedata[k];
                ++tx;
                if (!--left) { ++put; delay=4+(rng>>28); }
            }
        }
        if (d.win_read) {
            check(!left && d.win_address==ring+512*(get%4096) && get<put, "out-of-range queue read");
            if (!d.win_waitrequest) { pending=32; rx=32*(get%4096); }
        }
        if (d.win_readdatavalid) {
            ++rx;
            if (!--pending) ++get;
        }
        if (delay) --delay;
        if (!d.app_ready && put-get==4096 && !d.posted_ready) stopped=true;
        if (d.win_writeresponsevalid && d.capture_response) ++count;
        if (pop) check(popped<pushed && d.app_word==word(popped++), "reordered queue record");
        tick();
        if (push) { ++pushed; d.posted_valid=0; }
    }
    check(stopped && popped==records && put>8192 && put==get && !count &&
          !d.app_valid && d.idle, "no full queue, wrap or final drain");
    d.win_waitrequest = d.win_writeresponsevalid = d.win_readdatavalid = 0;
    restart();
}

void fill_block() {
    // The first record moves to the held output port. The next 64
    // must use the first block, starting at an odd ingress address.
    send(5ull<<54);
    for (unsigned n=1; n<=64; n++) send((uint64_t(0x104)<<32) | n);
    d.win_waitrequest=1;
    tick();
    check(d.win_write && d.win_address==ring && d.win_burstcount==32, "no spill");
}

void spill_test() {
    for (unsigned mode=0; mode<6; mode++) {
        restart();
        if (mode==4) {
            d.capture_write = 1;
            d.capture_burstcount = 1;
            tick();
            d.capture_write = 0;
        }
        fill_block();
        if (!mode) d.enable = 0;
        for(unsigned n=0; n<32; n++) {
            d.win_waitrequest=1;
            tick();
            check(d.win_write && d.win_address==ring && d.win_writedata[0]==1+2*n &&
                  (d.win_writedata[1]>>25 | d.win_writedata[2]<<7)==2+2*n, "hold changed write data");
            d.win_waitrequest=0;
            d.win_writeresponsevalid=n==31 && (mode==2 || mode==4);
            d.win_response=mode==2 && n==31 ? 2 : 0;
            tick(false,d.win_response!=0);
            d.win_writeresponsevalid = d.win_response = 0;
        }
        if (mode!=2) {
            d.win_writeresponsevalid=1;
            d.win_response=mode==1 ? 2 : 0;
            d.eval();
            check(!d.capture_response, "spill response leaked to capture");
            tick(false,d.win_response!=0);
            d.win_writeresponsevalid=d.win_response=0;
        }
        if (mode<=2) continue;
        d.win_waitrequest=1;
        tick();
        check(d.win_read && d.win_address==ring, "missing refill");
        if (mode==3) d.enable=0;
        tick();
        check(d.win_read && d.win_address==ring, "refill dropped under hold");
        // First beat with AR acceptance. A hold or error drops the
        // block but all 32 responses still belong to the port.
        d.win_waitrequest=0;
        d.win_readdatavalid=1;
        for (unsigned n=0; n<32; n++) {
            d.win_response=mode==5 && n==9 ? 2 : 0;
            tick(false,d.win_response!=0);
            if (d.win_response) d.enable=0;
        }
        d.win_response=d.win_readdatavalid=0;
        check(d.idle, "incomplete refill");
        if (!d.enable) check(!d.app_valid, "refill survived hold or fault");
    }
    restart();
    d.app_run=0;
}
}

int main() {
    d.app_run = d.app_ready = d.posted_valid = 0;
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
    queue_test();
    spill_test();
    std::puts("PASS posting queue, full ring, wrap, hold, errors and capture priority");
    std::puts("PASS guest read-ahead, boundaries, hits, evictions, stalls, cancellation and faults");
}

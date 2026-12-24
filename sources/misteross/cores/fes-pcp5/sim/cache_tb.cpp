// SPDX-License-Identifier: MIT
#include "Vpcp5_cached_exec.h"
#include "span_fixture.h"
#include "refill.h"
#include <array>
#include <deque>
#include <map>

// Lines this far apart share a set of the direct-mapped data cache.
constexpr uint32_t data_cache_bytes=256*1024;

struct CachedMachine : GuestMemory {
    Vpcp5_cached_exec rtl;
    unsigned cycles=0, issued=0, pairs=0, integer_during_fp=0;
    unsigned reads=0, writes=0;
    std::vector<uint32_t> read_lines;
    // Separate from resettable measurement counters.
    unsigned clock=0, read_delay=3;
    // Beats owed by the accepted burst, one a clock from its first.
    struct Beat { unsigned at; uint32_t line; std::array<uint32_t,4> data; };
    std::deque<Beat> beats;
    std::map<uint32_t,unsigned> returned;   // each line's latest response clock
    // The clock on which the owed beat for this line returns, else zero.
    unsigned return_at(uint32_t line) const {
        for (const auto& beat : beats) if (beat.line==line) return beat.at;
        return 0;
    }
    void respond() {
        rtl.av_rvalid=!beats.empty() && beats.front().at==clock;
        if (rtl.av_rvalid) for (unsigned i=0; i<4; ++i) rtl.av_rdata[i]=beats.front().data[i];
    }
    explicit CachedMachine(bool paired = true) {
        rtl.pair_enable=paired;
        rtl.reset=1; step(); rtl.reset=0;
    }
    void step() {
        rtl.clk=0;
        rtl.av_wait=clock%7<2;
        respond();
        rtl.eval();
        bool pending_fp=rtl.fp_busy;
        if (!rtl.av_wait && (rtl.av_read || rtl.av_write)) {
            uint32_t a=rtl.av_address<<4;
            check(a <= mem.size()-16,"Avalon access out of bounds");
            if (rtl.av_read) {
                check(beats.empty(),"multiple outstanding reads");
                check(whole_groups(rtl.av_burst,a,mem.size()),"refill is not whole groups of one block");
                for (unsigned n=0;n<rtl.av_burst;++n) {
                    Beat beat{clock+read_delay+n,a+16*n,{}};
                    for (unsigned i=0;i<4;++i) beat.data[i]=word(beat.line+4*i);
                    beats.push_back(beat);
                    read_lines.push_back(beat.line);
                }
                if (read_delay==0) { respond(); rtl.eval(); }
                ++reads;
            } else {
                check(rtl.av_burst==1,"store is not one beat");
                for (unsigned i=0;i<16;++i) if (rtl.av_be&(1u<<i))
                    mem.at(a+i)=rtl.av_wdata[i/4] >> (8*(i%4));
                ++writes;
            }
        }
        if (rtl.av_rvalid) { returned[beats.front().line]=clock; beats.pop_front(); }
        rtl.clk=1; rtl.eval();
        if (rtl.retire_count && pending_fp && (mem.at(rtl.retire_pc0)&0xf8)!=0xd8 && mem.at(rtl.retire_pc0)!=0x9b)
            integer_during_fp+=rtl.retire_count;
        issued+=rtl.retire_count;
        pairs+=rtl.retire_count==2;
        ++clock; ++cycles;
        rtl.clk=0; rtl.eval();
    }
    void run() {
        for (unsigned i=0;i<10000;i++) {
            step();
            if (rtl.stopped && !rtl.fp_busy) return;
        }
        throw std::runtime_error("cached execution timeout at "+std::to_string(rtl.pc));
    }
};

static void split_and_self_modify() {
    CachedMachine m;
    m.mov(0,0xabcdef12);
    m.bytes({0xa3}); m.imm(0x20f);          // two physical RAM writes
    m.bytes({0x8b,0x0d}); m.imm(0x20f);    // load across same boundary
    m.bytes({0x89,0x0d}); m.imm(0x31e);    // second unaligned store
    m.bytes({0xc6,0x05}); auto dest=m.cursor+6;
    m.imm(dest); m.bytes({0x71});
    m.mov(2,0x12345699);                    // previous store rewrites imm8
    m.bytes({0x89,0x15}); m.imm(0x340);
    m.bytes({0x0f,0x0b});
    m.run();
    check(m.rtl.pc==m.cursor-2,"unexpected PC after self-modification");
    check(m.word(0x20f)==0xabcdef12 && m.word(0x31e)==0xabcdef12,"split dword copy");
    check(m.mem[0x20e]==0 && m.mem[0x213]==0 && m.mem[0x31d]==0 && m.mem[0x322]==0,"split store guard");
    check(m.word(0x340)==0x12345671,"stale instruction after code write");
}

static void resident_store() {
    CachedMachine m;
    m.word(0x600,0x01234567);
    m.bytes({0xa1}); m.imm(0x600);          // allocate the D-cache line
    m.bytes({0xc6,0x05}); m.imm(0x601); m.bytes({0xab});
    m.bytes({0x8b,0x0d}); m.imm(0x600);
    m.bytes({0x89,0x0d}); m.imm(0x800);
    m.bytes({0x0f,0x0b});
    m.run();
    check(m.word(0x800)==0x0123ab67 && m.word(0x600)==0x0123ab67, "write-through byte merge");
    check(std::count(m.read_lines.begin(),m.read_lines.end(),0x600)==1, "write hit re-fetched the resident line");
}

static void conflicting_store_miss() {
    CachedMachine m;
    constexpr uint32_t resident=0x600;
    constexpr uint32_t conflict=resident+data_cache_bytes;
    m.word(resident,0x01234567);
    m.bytes({0xa1}); m.imm(resident);         // cache the original dword
    m.bytes({0xc6,0x05}); m.imm(conflict); m.bytes({0xab});
    m.bytes({0x8b,0x0d}); m.imm(resident);
    m.bytes({0x89,0x0d}); m.imm(0x800);
    m.bytes({0x0f,0x0b});
    m.run();
    check(m.word(0x800)==0x01234567 && m.word(conflict)==0xab, "conflicting store changed resident data");
    check(std::count(m.read_lines.begin(),m.read_lines.end(),resident)==1, "conflicting store evicted a different tag");
}

static void retire_after_refill(unsigned read_delay) {
    CachedMachine m(false);
    m.read_delay=read_delay;
    constexpr uint32_t line=0x400;
    m.word(line+7,0xc519a062);
    m.bytes({0x0f,0xb7,0x05}); m.imm(line+7);    // MOVZX EAX, word [407h]
    m.bytes({0x8b,0x0d}); m.imm(line+7);         // read the filled line again
    m.bytes({0xa3}); m.imm(0x500);
    m.bytes({0x89,0x0d}); m.imm(0x504);
    m.bytes({0x0f,0x0b});
    unsigned response_clock=0;
    bool retired=false;
    for (unsigned i=0;i<500 && !m.rtl.stopped;i++) {
        const auto edge=m.clock;
        m.step();
        if (m.returned.count(line)) response_clock=m.returned[line];
        if (m.rtl.retire_count && m.rtl.retire_pc0==0) {
            check(response_clock && edge==response_clock+1,
                  "cold load did not retire one clock after its Avalon response");
            retired=true;
        }
    }
    check(retired && m.rtl.stopped && m.word(0x500)==0xa062 && m.word(0x504)==0xc519a062,
          "cold word or warm dword returned the wrong bytes");
    check(std::count(m.read_lines.begin(),m.read_lines.end(),line)==1,"forwarded line was not cached");
}

// DMA writes a line of the block being refilled, either the demanded line
// or a neighbour the burst brings with it.
static void dma_against_refill(bool on_response, uint32_t line) {
    CachedMachine m;
    m.word(line,1);
    m.bytes({0xa1}); m.imm(0x400);
    m.bytes({0x8b,0x0d}); m.imm(line);
    m.bytes({0x89,0x0d}); m.imm(0x500);
    m.bytes({0x0f,0x0b});
    bool snooped=false;
    for (unsigned i=0;i<500 && !m.rtl.stopped;i++) {
        // The stale snapshot must be dropped both before and on its return edge.
        m.rtl.snoop=0;
        const auto due=m.return_at(line);
        if (!snooped && due && (on_response ? due==m.clock : due>m.clock)) {
            m.word(line,2); m.rtl.snoop=1; m.rtl.snoop_line=line>>4; snooped=true;
        }
        m.step();
    }
    check(m.rtl.stopped && snooped && m.word(0x500)==2,"stale DMA line escaped invalidation");
    check(std::count(m.read_lines.begin(),m.read_lines.end(),line)==2,"discarded data was not refetched");
}

// One burst fills the block from the demanded group on. A store behind the
// demanded load waits for the last beat, so no beat read before it replaces
// what it wrote.
static void block_refill() {
    CachedMachine m;
    constexpr uint32_t block=0x800, group=block+group_bytes, last=block+block_bytes-16;
    for (uint32_t line=block; line<=last; line+=16) m.word(line,0x01010101*(line>>4));
    const uint32_t loaded=m.word(group+0x20), early=m.word(group+0x10), late=m.word(last-0x10);
    m.bytes({0xa1}); m.imm(group+0x20);
    m.bytes({0xa3}); m.imm(last);
    m.bytes({0x8b,0x0d}); m.imm(last);
    m.bytes({0x89,0x0d}); m.imm(0x500);
    m.bytes({0x8b,0x15}); m.imm(group+0x10);
    m.bytes({0x89,0x15}); m.imm(0x504);
    m.bytes({0x8b,0x15}); m.imm(last-0x10);
    m.bytes({0x89,0x15}); m.imm(0x508);
    m.bytes({0x0f,0x0b});
    for (unsigned i=0;i<500 && !m.rtl.stopped;i++) m.step();
    check(m.rtl.stopped && m.word(last)==loaded && m.word(0x500)==loaded && m.word(0x504)==early && m.word(0x508)==late,
          "burst returned the wrong beat or replaced a later store");
    for (uint32_t line=block; line<=last; line+=16)
        check(std::count(m.read_lines.begin(),m.read_lines.end(),line)==(line>=group),
              "refill did not read from the demanded group to the end of its block once");
}

// An x87 store is acknowledged while its head still owns the fetched bytes.
// One that rewrites the next instruction's immediate must have that
// instruction fetched again.
static void x87_store(bool self_modify) {
    CachedMachine m;
    m.word(0x800,0x47000000);                // 32768.0
    m.fld(0x800);
    m.fistp(0);
    const uint32_t target=m.cursor+1;        // immediate of the MOV below
    if (self_modify) m.word(m.cursor-4,target); else m.word(m.cursor-4,0x810);
    m.mov(2,0x11111111);
    m.bytes({0x89,0x15}); m.imm(0x840);      // MOV [840h], EDX
    m.bytes({0x0f,0x0b});
    m.run();
    check(m.rtl.pc==m.cursor-2,"x87 store did not complete");
    check(self_modify ? m.word(0x840)==32768 : m.word(0x810)==32768 && m.word(0x840)==0x11111111,
          self_modify ? "stale immediate after x87 code write" : "x87 store wrote the wrong value");
}

int main(int argc, char** argv) {
    try {
        split_and_self_modify();
        dma_against_refill(false,0x400);
        dma_against_refill(true,0x400);
        dma_against_refill(false,0x420);
        dma_against_refill(true,0x420);
        dma_against_refill(false,0x400+group_bytes-32);
        dma_against_refill(true,0x400+group_bytes-32);
        dma_against_refill(false,0x400+block_bytes-32);
        dma_against_refill(true,0x400+block_bytes-32);
        block_refill();
        retire_after_refill(0);
        retire_after_refill(3);
        resident_store();
        conflicting_store_miss();
        x87_store(false);
        x87_store(true);
        if (argc==2) benchmark<CachedMachine>(argv[1]);
        std::cout << "PASS PCP5 cached fetch/data, DMA and code coherence\n";
        return 0;
    } catch (const std::exception& e) {
        std::cerr << "FAIL " << e.what() << '\n'; return 1;
    }
}

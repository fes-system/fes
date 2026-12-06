// SPDX-License-Identifier: MIT
#include "Vpcp5_cached_exec.h"
#include "span_fixture.h"
#include <array>

struct CachedMachine : GuestMemory {
    Vpcp5_cached_exec rtl;
    unsigned cycles=0, issued=0, pairs=0, integer_during_fp=0;
    unsigned reads=0, writes=0;
    std::vector<uint32_t> read_lines;
    // Separate from resettable measurement counters.
    unsigned clock=0, return_at=0;
    std::array<uint32_t,4> reply{};
    explicit CachedMachine(bool paired = true) {
        rtl.pair_enable=paired;
        rtl.reset=1; step(); rtl.reset=0;
    }
    void step() {
        rtl.clk=0;
        rtl.av_wait=clock%7<2;
        rtl.av_rvalid=clock==return_at && return_at!=0;
        for (unsigned i=0; i<4; ++i) rtl.av_rdata[i]=reply[i];
        rtl.eval();
        bool pending_fp=rtl.fp_busy;
        if (!rtl.av_wait && (rtl.av_read || rtl.av_write)) {
            uint32_t a=rtl.av_address<<4;
            check(a <= mem.size()-16,"Avalon access out of bounds");
            if (rtl.av_read) {
                check(return_at<=clock,"multiple outstanding reads");
                for (unsigned i=0;i<4;++i) reply[i]=word(a+4*i);
                return_at=clock+3;
                ++reads;
                read_lines.push_back(a);
            } else {
                for (unsigned i=0;i<16;++i) if (rtl.av_be&(1u<<i))
                    mem.at(a+i)=rtl.av_wdata[i/4] >> (8*(i%4));
                ++writes;
            }
        }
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
    constexpr uint32_t conflict=resident+16*1024;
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

static void dma_against_refill() {
    CachedMachine m;
    m.word(0x400,1);
    m.bytes({0xa1}); m.imm(0x400);
    m.bytes({0xa3}); m.imm(0x500);
    m.bytes({0x0f,0x0b});
    bool snooped=false;
    for (unsigned i=0;i<500 && !m.rtl.stopped;i++) {
        // DMA arrives while the stale pre-DMA snapshot is in flight.
        m.rtl.snoop=0;
        if (!snooped && m.return_at>m.clock && m.rtl.av_address==0x40) {
            m.word(0x400,2); m.rtl.snoop=1; m.rtl.snoop_line=0x40; snooped=true;
        }
        m.step();
    }
    check(m.rtl.stopped && snooped && m.word(0x500)==2,"stale DMA line escaped invalidation");
}

int main(int argc, char** argv) {
    try {
        split_and_self_modify();
        dma_against_refill();
        resident_store();
        conflicting_store_miss();
        if (argc==2) benchmark<CachedMachine>(argv[1]);
        std::cout << "PASS PCP5 cached fetch/data, DMA and code coherence\n";
        return 0;
    } catch (const std::exception& e) {
        std::cerr << "FAIL " << e.what() << '\n'; return 1;
    }
}

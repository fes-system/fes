// SPDX-License-Identifier: MIT
// CPU-level-5 Pentium register compares. Directly seed extended operands so
// binary32 load conversion cannot quiet the signaling NaNs under test.
#include "Vpcp5_fp.h"
#include "Vpcp5_fp___024root.h"
#include "i386_oracle.h"
#include <array>
#include <cstdio>
#include <stdexcept>

namespace {
using namespace fes_i386;
void check(bool ok,const char *reason) { if (!ok) throw std::runtime_error(reason); }
class Memory final : public Bus {
public:
    PageMemory mem{65536};
    uint8_t* page(uint32_t addr,bool) override { return addr<mem.size() ? mem.data()+(addr&~4095u) : nullptr; }
    void read(uint32_t,unsigned,uint8_t*) override { throw std::runtime_error("unmapped read"); }
    void write(uint32_t,unsigned,const uint8_t*) override { throw std::runtime_error("unmapped write"); }
    uint32_t in(uint16_t,unsigned) override { throw std::runtime_error("unexpected IN"); }
    void out(uint16_t,unsigned,uint32_t) override { throw std::runtime_error("unexpected OUT"); }
    uint8_t interrupt_acknowledge() override { throw std::runtime_error("unexpected IRQ"); }
};
struct Bench {
    Memory bus;
    std::unique_ptr<Oracle> ref{make_oracle(bus)};
    Vpcp5_fp d;
    unsigned cases=0, waits=0, empty=0, sticky=0, reordered=0, early=0;
    void tick() { d.clk=1; d.eval(); d.clk=0; d.eval(); }
    void select(uint8_t op,uint8_t modrm) {
        d.format_opcode=d.opcode=op;
        d.format_modrm=d.modrm=modrm;
        d.eval();
    }
    void step(uint8_t op,uint8_t modrm) {
        auto addr=ref->get_state().eip;
        bus.mem[addr]=op; bus.mem[addr+1]=modrm; ref->invalidate(addr,2);
        auto r=ref->step();
        check(r.retired && r.events.empty() && r.writes.empty(),"Pentium register instruction unexpectedly faulted or stored");
    }
    void send(uint8_t op,uint8_t modrm) {
        select(op,modrm);
        check(d.supported && !d.mem_be && !d.mem_store,"register x87 instruction requested memory or stopped");
        unsigned stall=0;
        while (!d.ready && ++stall<120) tick();
        check(d.ready,"x87 dispatch timed out");
        d.issue=1; d.register_issue=1; tick(); d.issue=0; d.register_issue=0; d.eval();
        step(op,modrm);
    }
    void start() {
        d.issue=0; d.register_issue=0; d.reset=1; d.clk=0; d.eval(); tick(); d.reset=0;
        ref->reset(); ref->set_a20(true);
        auto s=ref->get_state(); s.eip=0x200; s.seg[SEG_CS]={0,0,0xffff,0x9b,true};
        s.gpr[REG_EAX]=0x6a7c1234; ref->set_state(s);
        send(0xdb,0xe3);
    }
    static uint8_t operand_class_bits(X87Register v) {
        const uint16_t exp = v.sign_exponent & 0x7fffu;
        const bool sign = (v.sign_exponent >> 15) & 1u;
        const bool zero = exp == 0 && v.significand == 0;
        const bool normal = (v.significand >> 63) && exp != 0 && exp != 0x7fffu;
        const bool denormal = exp == 0 && v.significand != 0;
        const bool inf = exp == 0x7fffu && v.significand == 0x8000000000000000ull;
        return uint8_t((sign << 4) | (zero << 3) | (normal << 2) | (denormal << 1) | inf);
    }
    const auto &read_reg(unsigned idx) const {
        return ((d.rootp->pcp5_fp__DOT__reg_bank >> idx) & 1u)
            ? d.rootp->pcp5_fp__DOT__bank_b[idx]
            : d.rootp->pcp5_fp__DOT__bank_a[idx];
    }
    void write_reg(unsigned idx, X87Register value) {
        auto &r = ((d.rootp->pcp5_fp__DOT__reg_bank >> idx) & 1u)
            ? d.rootp->pcp5_fp__DOT__bank_b[idx]
            : d.rootp->pcp5_fp__DOT__bank_a[idx];
        r[0] = uint32_t(value.significand);
        r[1] = uint32_t(value.significand >> 32);
        r[2] = value.sign_exponent;
        d.rootp->pcp5_fp__DOT__register_class[idx] = operand_class_bits(value);
    }
    void seed(unsigned physical,X87Register value) {
        ref->set_x87_register(physical,value);
        write_reg(physical, value);
        d.rootp->pcp5_fp__DOT__valid|=uint8_t(1u<<physical);
    }
    void status() {
        select(0xdf,0xe0);
        check(d.supported && !d.mem_be && !d.mem_store,"FNSTSW AX requested a memory transfer");
        unsigned stall=0;
        // FNSTSW AX may issue on the clock its one outstanding operation returns
        // or retires. Whenever it is offered, the status must be Bochs's.
        while (!d.ready && ++stall<120) tick();
        check(d.ready,"FNSTSW AX never became ready");
        waits+=stall!=0; early+=d.busy;
        auto state=ref->x87_state();
        auto word=d.mem_wdata;
        if (d.status!=state.status) {
            std::fprintf(stderr,"case %u: RTL status %04x Bochs %04x\n",cases,d.status,state.status);
            throw std::runtime_error("architectural x87 status differs");
        }
        for (unsigned i=0;i<8;++i) {
            unsigned tag=d.rootp->pcp5_fp__DOT__names[i];
            bool valid=d.rootp->pcp5_fp__DOT__valid&(1u<<tag);
            check(valid==(((state.tag>>(2*i))&3)!=3),"stack tag differs");
            if (valid) {
                const auto &r=read_reg(tag);
                check(r[2]==state.r[i].sign_exponent && ((uint64_t(r[1])<<32)|r[0])==state.r[i].significand,
                      "compare modified a live register");
            }
        }
        send(0xdf,0xe0);
        check(ref->get_state().gpr[REG_EAX]==(0x6a7c0000|word),"status data differs from Bochs AX");
    }
    void older_divide() {
        start();
        seed(0,{0xc000000000000000ull,0x4000}); // 3
        seed(1,{0x8000000000000000ull,0x3fff});
        seed(3,{0x8000000000000000ull,0x3fff});
        tick(); send(0xdc,0xfb); // FDIV ST(3), ST(0): 1/3 is inexact
        select(0xda,0xe9);
        check(d.busy && d.ready,"independent compare should issue during the divide");
        send(0xda,0xe9); status();
        check(d.status&0x20,"FNSTSW AX missed the older divide's precision flag");
        ++reordered;
    }
    void register_store(unsigned idx, bool pop, bool source_valid, bool dest_valid) {
        start();
        if (source_valid)
            seed(0,{0x8123456789abcdefull,0x3fff});
        if (idx && dest_valid)
            seed(idx,{0xffff000011112222ull,0x4001});
        tick();
        send(0xdd,0xd0+(pop?8:0)+idx);
        status();
    }
    void pending_store() {
        start();
        seed(0,{0xc000000000000000ull,0x4000});
        seed(3,{0x8000000000000000ull,0x3fff});
        tick();
        send(0xdc,0xfb); // FDIV ST(3), ST(0)
        select(0xdd,0xdb);
        check(d.busy && !d.ready,"FSTP clobbered an older destination");
        send(0xdd,0xdb); // FSTP ST(3)
        status();
    }
    void compare(uint8_t op,uint8_t modrm,X87Register a,X87Register b,unsigned mask,bool prior=false) {
        start();
        const unsigned idx=modrm&7;
        if (mask&1) seed(0,a);
        if (idx && (mask&2)) seed(idx,b);
        if (idx!=3) seed(3,{0x9222222222222222ull,0xbfff}); // survivor after pops
        if (prior) {
            // An earlier masked compare sets IE, SF and unordered CC, then
            // the real comparison replaces its CC while preserving sticky flags.
            send(0xdd,0xe4); // empty ST(4)
            while (d.busy) tick();
            ref->set_x87_status_bits(0x0200,0x0200);
            d.rootp->pcp5_fp__DOT__c1=1;
            ++sticky;
        }
        tick(); send(op,modrm); status(); ++cases;
        if (mask!=3) ++empty;
    }
};
}
int main() {
    try {
        Bench b;
        check(b.ref->name()=="bochs-level5-pentium","unexpected CPU oracle");
        constexpr std::array<X87Register,13> values={{{0,0},{0,0x8000},{0x8000000000000000ull,0x3fff},
            {0x8000000000000001ull,0x3fff},{0x8000000000000000ull,0xbfff},{0x8000000000000000ull,0x7fff},
            {0x8000000000000000ull,0xffff},{0xc000000000002005ull,0x7fff},{0xa000000000000001ull,0xffff},
            {1,0},{0x8000000000000000ull,0},{7,1},{1,0x7fff}}};
        for (auto a:values) for (auto operand:values) {
            b.compare(0xda,0xe9,a,operand,3);
            b.compare(0xde,0xd9,a,operand,3); // strict FCOMPP distinguishes QNaN
            for (unsigned i=0;i<8;++i) for (unsigned pop:{0u,8u})
                b.compare(0xdd,0xe0+pop+i,a,operand,3);
        }
        for (unsigned mask=0;mask<4;++mask) {
            b.compare(0xda,0xe9,values[2],values[3],mask,true);
            b.compare(0xdd,0xe2,values[2],values[3],mask,true);
            b.compare(0xdd,0xea,values[2],values[3],mask,true);
        }
        b.older_divide();
        for (unsigned i=0;i<8;++i)
            for (bool pop:{false,true})
                for (bool src:{false,true})
                    for (bool dst:{false,true})
                        b.register_store(i,pop,src,dst);
        b.pending_store();
        check(b.early!=0,"no FNSTSW AX was offered while its operation was still outstanding");
        std::printf("{\"status\":\"pass\",\"compare_cases\":%u,\"empty_operand_cases\":%u,\"prior_sticky_cases\":%u,\"status_waits\":%u,\"status_early\":%u,\"older_divide\":%u,\"register_stores\":65}\n",b.cases,b.empty,b.sticky,b.waits,b.early,b.reordered);
    } catch (const std::exception &e) { std::fprintf(stderr,"FAIL: %s\n",e.what()); return 1; }
}

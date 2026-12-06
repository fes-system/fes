// Execute original selector-loading instructions on the configured Bochs
// Pentium and compare their descriptor cache, exception and table writes.
#include "Vpcp5_descriptor.h"
#include "i386_oracle.h"
#include <algorithm>
#include <array>
#include <cstdio>
#include <cstring>
#include <stdexcept>
#include <vector>

namespace {
using namespace fes_i386;
void check(bool ok,const char *text) { if (!ok) throw std::runtime_error(text); }
constexpr unsigned gdt=0x3003,ldt=0x4009,idt=0x5000,site=0x1000;
struct Memory:Bus {
    PageMemory bytes{1<<20};
    uint8_t *page(uint32_t a,bool) override { check(a<bytes.size(),"page out of range"); return bytes.data()+(a&~4095); }
    void read(uint32_t a,unsigned n,uint8_t *v) override { check(a+n<=bytes.size(),"read outside fixture"); std::copy_n(bytes.data()+a,n,v); }
    void write(uint32_t a,unsigned n,const uint8_t *v) override { check(a+n<=bytes.size(),"write outside fixture"); std::copy_n(v,n,bytes.data()+a); }
    uint32_t in(uint16_t,unsigned) override { throw std::runtime_error("unexpected port read"); }
    void out(uint16_t,unsigned,uint32_t) override { throw std::runtime_error("unexpected port write"); }
    uint8_t interrupt_acknowledge() override { throw std::runtime_error("unexpected INTA"); }
    void word(unsigned addr,uint32_t v) { for (unsigned i=0;i<4;++i) bytes[addr+i]=v>>(8*i); }
    void desc(unsigned p,uint32_t base,uint32_t lim,uint8_t ar,unsigned flags) {
        word(p,(base<<16)|(lim&65535)); word(p+4,(base&0xff000000)|((base>>16)&255)|(uint32_t(ar)<<8)|(lim&0xf0000)|(flags<<20));
    }
};

struct Case {
    unsigned op=0, sel=0x28, cpl=0, ar=0x92, flags=4, table_limit=0x7f;
    bool ldtr_valid=true;
    unsigned target=0x21,page_fault=0;
};
void one(Oracle &oracle,Memory &mem,const Case &t) {
    std::fill_n(mem.bytes.data(),mem.bytes.size(),0);
    auto p=(t.sel&4 ? ldt : gdt)+(t.sel&~7u);
    const unsigned privilege=t.cpl<<5;
    mem.desc(gdt+8,0,0xfffff,0x9b|privilege,12);
    mem.desc(gdt+16,0,0xfffff,0x93|privilege,12);
    for (unsigned v=0;v<32;++v) { mem.word(idt+8*v,((8+t.cpl)<<16)|0x1800); mem.word(idt+8*v+4,0x8e00); }
    if (t.sel>=4) mem.desc(p,0x10000,0x12345,t.ar,t.flags);
    if (t.op==2) {
        mem.bytes[site]=0xea; mem.word(site+1,t.target);
        mem.bytes[site+5]=t.sel; mem.bytes[site+6]=t.sel>>8;
    } else if (t.op<=1) {
        mem.bytes[site]=0x8e; mem.bytes[site+1]=t.op==0 ? 0xd8 : 0xd0;
    } else { mem.bytes[site]=0x0f; mem.bytes[site+1]=0; mem.bytes[site+2]=t.op==3 ? 0xd0 : 0xd8; }
    auto snapshot=std::vector<uint8_t>(mem.bytes.data(),mem.bytes.data()+mem.bytes.size());
    oracle.reset(); oracle.set_a20(true); oracle.set_intr(false);
    State s=oracle.get_state(); s.cr0=0x60000011; s.cpl=t.cpl; s.eip=site; s.eflags=2;
    s.gdtr={gdt,uint16_t(t.table_limit)}; s.idtr={idt,255};
    s.ldtr={0x18,ldt,t.table_limit,0x82,t.ldtr_valid};
    s.gpr[REG_EAX]=t.sel; s.gpr[REG_ESP]=0x9000;
    for (auto &seg:s.seg) seg={uint16_t(16+t.cpl),0,0xffffffff,uint16_t(0xc093u|privilege),true};
    s.seg[SEG_CS]={uint16_t(8+t.cpl),0,0xffffffff,uint16_t(0xc09bu|privilege),true};
    oracle.set_state(s); oracle.invalidate(0,1<<20);

    Vpcp5_descriptor d;
    auto tick=[&]() { d.clk=0; d.eval(); d.clk=1; d.eval(); d.clk=0; d.eval(); };
    d.reset=1; d.start=0; d.mem_ready=0; d.mem_fault=0; tick(); d.reset=0;
    d.operation=t.op; d.selector=t.sel; d.cpl=t.cpl; d.gdtr_base=gdt; d.gdtr_limit=t.table_limit;
    d.ldtr_base=ldt; d.ldtr_limit=t.table_limit; d.ldtr_valid=t.ldtr_valid;
    d.check_offset=1; d.target_offset=t.target;
    d.start=1; tick(); d.start=0;
    bool held=false; std::array<uint32_t,4> previous{};
    std::vector<unsigned> writes; unsigned requests=0;
    for (unsigned clocks=0;!d.done;++clocks) {
        check(clocks<80,"descriptor timeout");
        d.mem_ready=clocks%4==3; d.mem_fault=d.mem_valid && t.page_fault==requests+1;
        d.mem_fault_error=0x1b; d.eval();
        std::array<uint32_t,4> req={d.mem_addr,d.mem_be,d.mem_write,d.mem_wdata};
        if (held) check(d.mem_valid && req==previous,"descriptor request changed under stall");
        previous=req; held=d.mem_valid && !d.mem_ready;
        if (d.mem_valid) {
            check(d.mem_lock,"unlocked descriptor access"); check(d.mem_addr+4<=snapshot.size(),"invalid table pointer");
            uint32_t value=0; for (unsigned i=0;i<4;++i) value|=uint32_t(snapshot[d.mem_addr+i])<<(8*i);
            d.mem_rdata=value;
            if (d.mem_ready) {
                ++requests;
                if (d.mem_write && !d.mem_fault)
                    for (unsigned i=0;i<4;++i) if (d.mem_be&(1u<<i)) { snapshot[d.mem_addr+i]=d.mem_wdata>>(8*i); writes.push_back(d.mem_addr+i); }
            }
        }
        tick();
    }
    if (t.page_fault) {
        check(d.fault && d.fault_vector==14 && d.fault_error==0x1b && !d.cache_valid && writes.empty(),"page-fault precedence/partial state");
        return;
    }
    auto step=oracle.step();
    if (d.fault) {
        check(!step.retired && !step.events.empty() && step.events[0].kind==EventKind::Exception &&
              d.fault_vector==step.events[0].vector && d.fault_error==step.events[0].error_code,"Pentium fault differs");
        check(writes.empty() && !d.cache_valid && !step.events[0].writes_before,"invalid descriptor produced a write");
    } else {
        check(step.retired && step.events.empty(),"failed to reject invalid selector");
        State after=oracle.get_state();
        auto reg=t.op==0 ? after.seg[SEG_DS] : t.op==1 ? after.seg[SEG_SS] : t.op==2 ? after.seg[SEG_CS] : t.op==3 ? after.ldtr : after.tr;
        check(bool(d.cache_valid)==reg.valid,"hidden cache valid bit differs");
        if (reg.valid) {
            if (d.cache_ar!=reg.ar) std::fprintf(stderr,"RTL AR=%04x expected=%04x\n",d.cache_ar,reg.ar);
            check(d.cache_selector==reg.selector && d.cache_base==reg.base && d.cache_limit==reg.limit && d.cache_ar==reg.ar,"loaded descriptor cache differs");
        }
        std::vector<unsigned> reference_writes;
        for (auto &w:step.writes) for (unsigned b=0;b<w.length;++b) reference_writes.push_back(w.physical+b);
        check(reference_writes==writes,"descriptor write address/order differs");
        for (auto a:writes) check(snapshot[a]==mem.bytes[a],"descriptor update differs");
    }
}

} // namespace
int main() {
    try {
        Memory m; auto oracle=make_oracle(m); unsigned n=0, injected=0;
        auto test=[&](Case t) {
            try { one(*oracle,m,t); }
            catch (...) {
                std::fprintf(stderr,"op=%u sel=%04x cpl=%u ar=%02x flags=%u lim=%x target=%x page-fault=%u\n",t.op,t.sel,t.cpl,t.ar,t.flags,t.table_limit,t.target,t.page_fault); throw;
            }
            ++n; injected+=bool(t.page_fault);
        };
        for (unsigned op=0;op<5;++op) {
            for (unsigned cpl:{0u,3u}) for (unsigned ti:{0u,4u}) for (unsigned rpl:{0u,3u}) {
                for (unsigned access:{0x92u,0xf3u,0x90u,0x12u,0x9au,0xfau,0x9eu,0x98u,0x82u,0x89u,0x8bu,0x81u,0x09u,0x02u}) {
                    if (op==2 && !(access&0x10)) continue; // system descriptors dispatch to tasks/gates via READ_RAW
                    Case t; t.op=op; t.sel=0x28+ti+rpl; t.cpl=cpl; t.ar=access; test(t);
                }
            }
            for (unsigned sel:{0u,3u,4u,0x28u,0x2cu}) {
                Case t; t.op=op; t.sel=sel; t.ar=op==2 ? 0x9a : op==3 ? 0x82 : op==4 ? 0x89 : 0x92;
                t.table_limit=0x2e; test(t);
                t.table_limit=0x2f; t.ldtr_valid=false; test(t);
            }
        }
        for (unsigned target:{0x12345u,0x12346u,0x12345fffu,0x12346000u}) for (unsigned g:{0u,8u}) {
            Case t; t.op=2; t.ar=0x9a; t.target=target; t.flags=g|4; test(t);
        }
        for (unsigned ack:{1u,2u,3u}) { Case t; t.page_fault=ack; test(t); t.op=4; t.ar=0x89; test(t); }
        std::printf("{\"status\":\"pass\",\"selector_cases\":%u,\"injected_page_faults\":%u}\n",n-injected,injected);
    } catch (const std::exception &e) { std::fprintf(stderr,"%s\n",e.what()); return 1; }
}

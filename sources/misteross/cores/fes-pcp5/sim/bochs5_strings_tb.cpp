// String instructions under the Pentium oracle and the cached AT memory bus.
#include "Vat_irq_probe.h"
#include "i386_oracle.h"
#include <deque>
#include <algorithm>
#include <array>
#include <cstdlib>
#include <map>
#include <cstdio>
#include <cstdint>
#include <stdexcept>
#include <string>
#include <set>
#include <utility>
#include <set>
#include <vector>

namespace {
using namespace fes_i386;
using Bytes=std::vector<uint8_t>;
constexpr uint32_t bios=0xf0000, handler=0x800, es_base=0x30000;
constexpr unsigned vector=8;
// One refill burst: the aligned group of cache lines the RAM unit reads.
constexpr unsigned group_lines=8, group_bytes=16*group_lines;

void check(bool ok,const char *why) { if (!ok) throw std::runtime_error(why); }
struct Port {
    uint16_t address;
    unsigned size;
    uint32_t data;
    bool write;
    bool operator==(const Port &b) const {
        return address==b.address && size==b.size && data==b.data && write==b.write;
    }
};

uint32_t device_input(uint16_t address,unsigned width,size_t sequence) {
    uint32_t value=0;
    for (unsigned i=0;i<width;++i) {
        uint16_t a=address+i;
        value|=uint32_t(uint8_t((a^(a>>8))*53+sequence*17+0xa1))<<(i*8);
    }
    return value;
}

class Memory final : public Bus {
public:
    PageMemory ram{1<<20};
    unsigned acks=0;
    std::vector<Port> ports;
    static uint32_t physical(uint32_t p) {
        if (p>=0xffff0000) return bios+(p&65535);
        check(p<(1<<20),"address outside guest"); return p;
    }
    uint8_t *page(uint32_t p,bool) override { return ram.data()+(physical(p)&~4095u); }
    void read(uint32_t p,unsigned n,uint8_t *v) override { std::copy_n(ram.data()+physical(p),n,v); }
    void write(uint32_t p,unsigned n,const uint8_t *v) override { std::copy_n(v,n,ram.data()+physical(p)); }
    uint32_t in(uint16_t port,unsigned n) override {
        uint32_t data=device_input(port,n,ports.size());
        ports.push_back({port,n,data,false}); return data;
    }
    void out(uint16_t port,unsigned n,uint32_t value) override { ports.push_back({port,n,value,true}); }
    uint8_t interrupt_acknowledge() override { ++acks; return vector; }
};

struct Example {
    enum Io { None, Input, Output } io=None;
    unsigned width=1, count=3, si=0x401d, di=0x703f;
    uint16_t port=0x1f0;
    bool backwards=false, scan=false, compare=false, store=false, protected_store=false, entry_zf=false;
    uint32_t accumulator=0x41e58082, plain_operand=0;
    unsigned break_on=0; // 1-based REP comparison that reverses its continuation condition
    Bytes prefixes;
    unsigned fault=0, prior_elements=0, irq_after=0;
    bool comparison() const { return scan || compare; }
    bool repeated() const {
        return std::any_of(prefixes.begin(),prefixes.end(),[](uint8_t p) { return p==0xf2 || p==0xf3; });
    }
};

void mov32(Bytes &bytes,unsigned reg,uint32_t value) {
    bytes.insert(bytes.end(),{0x66,uint8_t(0xb8+reg)});
    for (unsigned i=0;i<4;++i) bytes.push_back(uint8_t(value>>(8*i)));
}

unsigned install(Memory &bus,const Example &x) {
    // Each page and segment has distinct data. Include writable guards around
    // the operands and a separate patterned part of CS for source overrides.
    uint32_t seed=0x7d8fc731;
    for (unsigned i=0;i<bus.ram.size();++i) {
        seed^=seed<<13; seed^=seed>>17; seed^=seed<<5; bus.ram[i]=uint8_t(seed);
    }
    Bytes program;
    for (auto [seg,sel] : {std::pair<unsigned,unsigned>{3,0x1000},{2,0x2000},{0,0x3000},{4,0x4000},{5,0x5000}}) {
        program.insert(program.end(),{0xb8,uint8_t(sel),uint8_t(sel>>8),0x8e,uint8_t(0xc0+(seg<<3))});
    }
    mov32(program,REG_ESP,0x5a7b8000);
    mov32(program,REG_ECX,0xb5370000|x.count);
    mov32(program,REG_ESI,0xccd10000|x.si);
    mov32(program,REG_EDI,0xdd210000|x.di);
    program.insert(program.end(),{0xb0,0,0x3c,1,x.backwards ? uint8_t(0xfd) : uint8_t(0xfc),0xfb,0x90});
    if (x.comparison()) {
        program.insert(program.end(),{0xb0,0,0x3c,uint8_t(x.entry_zf ? 0 : 1)});
        mov32(program,REG_EAX,x.accumulator);
        bool rep_equal=std::find(x.prefixes.begin(),x.prefixes.end(),0xf3)!=x.prefixes.end();
        unsigned source_base=0x10000;
        for (auto prefix:x.prefixes) {
            if (prefix==0x26) source_base=es_base;
            if (prefix==0x2e) source_base=bios;
            if (prefix==0x36) source_base=0x20000;
            if (prefix==0x64) source_base=0x40000;
            if (prefix==0x65) source_base=0x50000;
        }
        for (unsigned i=0;i<(x.repeated() ? x.count : 1);++i) {
            unsigned offset=(x.di+(x.backwards ? -i*x.width : i*x.width))&65535;
            unsigned src=(x.si+(x.backwards ? -i*x.width : i*x.width))&65535;
            if (x.compare && src+x.width>65536) break;
            if (offset+x.width>65536) break; // this iteration faults before reading the operand
            bool equal=rep_equal!=(x.break_on==i+1);
            uint32_t unequal=i%2 ? x.accumulator-1 : x.accumulator+1;
            uint32_t value=x.repeated() ? (equal ? x.accumulator : unequal) : x.plain_operand;
            for (unsigned j=0;j<x.width;++j) {
                if (x.compare) bus.ram[source_base+src+j]=uint8_t(x.accumulator>>(8*j));
                bus.ram[es_base+offset+j]=uint8_t(value>>(8*j));
            }
        }
    }
    if (x.io!=Example::None) mov32(program,REG_EDX,0xab460000|x.port);
    if (x.protected_store)
        program.insert(program.end(),{0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0});
    if (x.store) mov32(program,REG_EAX,x.accumulator);
    unsigned ip=program.size();
    program.insert(program.end(),x.prefixes.begin(),x.prefixes.end());
    uint8_t op=x.io==Example::Input ? 0x6c : x.io==Example::Output ? 0x6e : x.scan ? 0xae : x.compare ? 0xa6 : x.store ? 0xaa : 0xa4;
    program.push_back(op+(x.width!=1)); program.push_back(0xf4);
    std::copy(program.begin(),program.end(),bus.ram.data()+bios);
    Bytes reset={0xea,0,0,0,0xf0}, ivt={0,8,0,0};
    std::copy(reset.begin(),reset.end(),bus.ram.data()+0xffff0);
    std::copy(ivt.begin(),ivt.end(),bus.ram.data()+vector*4);
    bus.ram[handler]=0x43; bus.ram[handler+1]=0xcf; // INC BX; IRET
    return ip;
}

struct Machine {
    Vat_irq_probe cpu;
    Memory mem;
    std::deque<std::array<uint32_t,4>> beats;   // owed by the accepted burst, one a clock
    std::vector<uint32_t> written, reads;
    // DDR as the bus leaves it: refills read it and every accepted bus write,
    // a store's or a write-back data cache's victim, lands in it. mem.ram holds
    // what the CPU reports it stored, and stored_lines the lines it stored to.
    std::vector<uint8_t> ddr;
    std::set<uint32_t> stored_lines;
    unsigned limit=12000;
    unsigned now=0,reply=0,destination_bytes=0,held_acks=0;
    bool acked=false,pending_io=false;
    // The operand store the CPU had acknowledged on the last clock, under
    // that clock's bus wait, and the instruction it belonged to.
    bool operand_stored=false;
    uint32_t operand_store_pc=0;
    Port held_io{};
    std::vector<Port> cycles;
    explicit Machine(Memory &image) {
        std::copy_n(image.ram.data(),image.ram.size(),mem.ram.data());
        ddr.assign(image.ram.data(),image.ram.data()+image.ram.size());
        cpu.fixture_io=0; cpu.fixture_rdata=0;
        cpu.manual=1; cpu.manual_intr=0; cpu.manual_ack=0; cpu.irq0=0; cpu.hold=0; cpu.cpu_reset=0;
        cpu.reset=1; cpu.clk=0; cpu.eval(); cpu.clk=1; cpu.eval(); cpu.clk=0; cpu.reset=0; cpu.eval();
    }
    uint32_t reg(unsigned r) { cpu.debug_reg=r; cpu.eval(); return cpu.debug_data; }
    // A line as the program sees it: a write-back data cache's modified copy
    // or queued victim, else DDR.
    std::array<uint8_t,16> program_line(uint32_t line) {
        std::array<uint8_t,16> v;
        cpu.peek_line=line; cpu.eval();
        for (unsigned b=0;b<16;++b) v[b]=cpu.peek_hit ? uint8_t(cpu.peek_data[b/4]>>((b%4)*8)) : ddr[16*line+b];
        return v;
    }
    // Every line the CPU has stored to holds, as the program sees it, what the
    // CPU reports it stored (and, for stores still on the bus, may lag it).
    void memory_holds_stores(const char *why) {
        for (uint32_t line : stored_lines) {
            if (cpu.store_on_bus && cpu.store_line==line) continue;
            const auto v=program_line(line);
            check(std::equal(v.begin(),v.end(),mem.ram.data()+16*line),why);
        }
    }
    // At the end: memory as the program sees it equals the reference's (not
    // after a fault, which the reference has delivered and the RTL has not),
    // and a flush leaves exactly that in DDR.
    void memory_matches(const char *where,const uint8_t *reference,const Example &x,bool compare=true) {
        for (unsigned n=0;n<16 && !owed.empty();++n) tick(x,~0u);   // the last store may still be on its way
        check(owed.empty(),"a retired store never completed");
        std::vector<uint8_t> seen(ddr);
        for (uint32_t line : stored_lines) {
            const auto v=program_line(line);
            std::copy(v.begin(),v.end(),seen.begin()+16*line);
        }
        if (compare) {
            const auto at=std::mismatch(seen.begin(),seen.end(),reference).first-seen.begin();
            if (size_t(at)<seen.size())
                fprintf(stderr,"memory differs from Bochs at %05zx: RTL %02x Bochs %02x (DDR %02x) in %s\n",size_t(at),seen[at],reference[at],ddr[at],where);
            check(size_t(at)==seen.size(),"memory as the program sees it differs from Bochs");
        }
        // As a warm reset does, hold the CPU (a program may stop mid-run) while
        // the cache writes its modified lines back.
        const bool held=cpu.hold;
        cpu.hold=1; cpu.flush=1; limit=now+40000;
        do tick(x); while (!cpu.flushed);
        cpu.flush=0; cpu.hold=held;
        if (ddr!=seen) {
            const auto at=std::mismatch(ddr.begin(),ddr.end(),seen.begin()).first-ddr.begin();
            fprintf(stderr,"flushed DDR differs at %05zx: DDR %02x seen %02x (line stored %d) in %s\n",size_t(at),ddr[at],seen[at],int(stored_lines.count(uint32_t(at>>4))),where);
        }
        check(ddr==seen,"DDR after a flush differs from memory as the program saw it");
    }
    void tick(const Example &x,unsigned ip=0) {
        check(++now<limit,"MOVS fixture timeout");
        cpu.clk=0; cpu.av_wait=now%9<5; cpu.av_rvalid=!beats.empty() && now>=reply;
        if (cpu.av_rvalid) {
            for (unsigned i=0;i<4;++i) cpu.av_rdata[i]=beats.front()[i];
            beats.pop_front();
        }
        // Keep INTA pending for multiple clocks before acknowledging once.
        cpu.manual_ack=cpu.inta_req && !acked && ++held_acks==5;
        cpu.fixture_io=x.io!=Example::None;
        cpu.fixture_rdata=device_input(cpu.device_port,2,mem.ports.size());
        cpu.eval();
        operand_stored=cpu.operand_store; operand_store_pc=cpu.pc;
        if (cpu.device_access && cpu.fixture_io) {
            const unsigned n=cpu.device_word ? 2 : 1;
            unsigned value=cpu.device_write ? cpu.device_wdata : cpu.fixture_rdata;
            cycles.push_back({cpu.device_port,n,value&(n==2 ? 0xffffu : 255u),bool(cpu.device_write)});
        }
        if (cpu.io_valid) {
            unsigned n=1u<<cpu.io_size;
            const uint32_t mask=UINT32_MAX>>(32-n*8);
            const Port held={cpu.io_port,n,cpu.io_wdata&mask,bool(cpu.io_write)};
            check(!pending_io || held==held_io,"held CPU port input/output changed");
            pending_io=!cpu.io_done; held_io=held;
            if (cpu.io_done) {
                Port accepted=held;
                if (!accepted.write) accepted.data=cpu.io_rdata&mask;
                unsigned pos=0;
                for (const auto &physical:cycles) {
                    const uint16_t a=accepted.address+pos;
                    const unsigned size=a==0x1f0 && n-pos>=2 ? 2 : 1;
                    const uint32_t part=(accepted.data>>(pos*8))&(size==2 ? 0xffffu : 255u);
                    check(pos<n && physical==Port{a,size,part,accepted.write},"physical ISA cycle differs");
                    pos+=size;
                }
                check(pos==n,"incorrect number of ISA subcycles");
                mem.ports.push_back(accepted); cycles.clear();
            }
        } else check(!pending_io,"CPU dropped held port transaction");
        if (cpu.inta_req && cpu.manual_ack) { acked=true; cpu.manual_intr=0; }
        if (!cpu.av_wait && (cpu.av_read || cpu.av_write)) {
            uint32_t base=(cpu.av_address-0x3400000)<<4;
            // Sequential fetch may run past the fixture's megabyte into extended
            // memory the machine has and the fixture does not. Those lines
            // read as zero; a store there is still an error.
            const bool beyond=cpu.av_read && base>=mem.ram.size() && base<(16u<<20);
            check(base+16<=mem.ram.size() || beyond,"invalid physical bus address");
            // Zero-count fixtures execute in F000 and use operands in the
            // conventional RAM segments between 1000 and 5000.
            if (!x.count && x.repeated())
                check(base<0x10000 || base>=0x60000,"zero-count REP touched operand memory");
            if (cpu.av_write)
                for (unsigned b=0;b<16;++b) if (cpu.av_be & (1u<<b)) ddr[base+b]=cpu.av_wdata[b/4]>>((b%4)*8);
            if (cpu.av_read) {
                // A refill reads its whole group. Only the line the CPU
                // asked for counts as a read of operand memory.
                check(beats.empty(),"overlapping Avalon reads");
                check(cpu.av_burst==group_lines && base%group_bytes==0 && mem.ram.size()%group_bytes==0,"refill is not one aligned group");
                reads.push_back(base+16*cpu.av_demand);
                reply=now+5;
                for (unsigned n=0;n<cpu.av_burst;++n) {
                    beats.emplace_back();
                    for (unsigned b=0;b<16 && !beyond;++b) beats.back()[b/4]|=uint32_t(ddr[base+16*n+b])<<((b%4)*8);
                }
            }
        }
        // A store completes on the bus or, in a write-back data cache, in its
        // resident line; memory here is as the program sees it, so the cache's
        // later write of the modified line (a victim) changes nothing.
        if (cpu.store_event) {
            const uint32_t base=cpu.store_line<<4;
            check(base+16<=mem.ram.size(),"invalid physical store address");
            stored_lines.insert(cpu.store_line);
            // writes() already counted an acknowledged store it found waiting here.
            const bool counted=counted_early;
            counted_early=false;
            for (unsigned b=0;b<16 && !counted;++b) {
                const unsigned a=base+b,shift=(b%4)*8;
                if (cpu.store_be & (1u<<b)) {
                    mem.ram[a]=cpu.store_wdata[b/4]>>shift;
                    // A store that retired before it completed was owed, in order.
                    if (!owed.empty()) {
                        check(owed.front().first==a && owed.front().second==mem.ram[a],
                              "a retired store completed elsewhere, out of order or with other data");
                        owed.pop_front(); owed_clocks=0;
                    } else written.push_back(a);
                    if (a>=es_base && a<es_base+65536) {
                        ++destination_bytes;
                        if (x.io==Example::Input)
                            check(destination_bytes<=mem.ports.size()*x.width,"INS wrote before port data was accepted");
                    }
                }
            }
        }
        if (x.irq_after && !acked && cpu.pc==bios+ip) {
            // MOVS presents each element on DDR. A read-only SCAS exposes its
            // completed iteration in architectural CX, even when the read hits the D-cache.
            bool at_element=(x.comparison() || x.io==Example::Output) ? (reg(REG_ECX)&65535)==x.count-x.irq_after :
                                     destination_bytes==x.irq_after*x.width;
            if (at_element) cpu.manual_intr=1;
        }
        cpu.clk=1; cpu.eval(); cpu.clk=0; cpu.eval();
        if (owed.empty()) owed_clocks=0;
        else check(++owed_clocks<=OWED_LIMIT,"a retired store did not complete in time");
        early_loads+=cpu.early_load_event; commits+=cpu.commit_event;
    }
    // Loads the fast engine took from the early channel, and stores it committed.
    static inline unsigned long early_loads=0, commits=0;
    bool counted_early=false;
    // The bytes of stores that retired before they completed: a store the
    // fast engine commits is in the request register, and then perhaps the
    // write buffer, when its instruction retires.
    // Nothing else may complete before them, and the oldest completes within
    // OWED_LIMIT clocks: the request register, a walk or a bus transfer
    // ahead of it, and a place in the write buffer.
    std::deque<std::pair<uint32_t,uint8_t>> owed;
    static constexpr unsigned OWED_LIMIT=64;
    unsigned owed_clocks=0;
    void state(const State &s,uint32_t flag_mask=UINT32_MAX) {
        check(cpu.pc==s.seg[SEG_CS].base+s.eip && cpu.cs==s.seg[SEG_CS].selector &&
              !((cpu.eflags^s.eflags)&flag_mask) && cpu.cr0==s.cr0,"PC, CS, flags or CR0 differ");
        for (unsigned r=0;r<8;++r) {
            cpu.debug_reg=r; cpu.eval(); check(cpu.debug_data==s.gpr[r],"GPR differs from Bochs");
        }
    }
    void writes(const StepResult &step,size_t n,Memory &oracle_mem) {
        std::vector<uint32_t> bytes;
        for (size_t i=0;i<n;++i) {
            const auto &w=step.writes.at(i);
            for (unsigned j=0;j<w.length;++j) bytes.push_back(w.physical+j);
        }
        // A retired store may still be waiting for the bus. It belongs to this step.
        if (cpu.store_on_bus && !counted_early && owed.empty() && bytes.size()>written.size()) {
            const uint32_t base=cpu.store_line<<4;
            stored_lines.insert(cpu.store_line);
            for (unsigned b=0;b<16;++b) if (cpu.store_be & (1u<<b)) {
                mem.ram[base+b]=cpu.store_wdata[b/4]>>((b%4)*8);
                written.push_back(base+b);
            }
            counted_early=true;
        }
        check(written.size()<=bytes.size() && std::equal(written.begin(),written.end(),bytes.begin()),
              "MOVS write addresses or order differ");
        for (auto a:written) check(mem.ram[a]==oracle_mem.ram[a],"MOVS written data differs");
        for (size_t i=written.size();i<bytes.size();++i) owed.emplace_back(bytes[i],oracle_mem.ram[bytes[i]]);
        check(mem.ports==oracle_mem.ports,"port events differ from independent Pentium");
        written.clear();
    }
};

bool run(Oracle &ref,Memory &memory,const Example &x) {
    const unsigned ip=install(memory,x);
    memory.acks=0; memory.ports.clear();
    ref.reset(); ref.set_intr(false); ref.set_iteration_hook({}); ref.set_a20(true);
    auto initial=ref.get_state(); initial.gpr[REG_EDX]=0x543; ref.set_state(initial);
    ref.invalidate(0,1<<20); ref.invalidate(0xffff0000,65536);
    Machine m(memory);
    unsigned moves=0,returns=0;
    bool delivered=false, reference_flag_difference=false;
    while (!m.cpu.stopped) {
        m.tick(x,ip);
        if (x.irq_after && m.cpu.pc==handler && !delivered) {
            check(m.acked && !m.cpu.retire_count && ref.get_state().eip==ip,"IRQ entry advanced REP");
            ref.set_iteration_hook([&](unsigned iterations) { if (iterations==x.irq_after) ref.set_intr(true); });
            const auto step=ref.step();
            ref.set_iteration_hook({}); ref.set_intr(false);
            check(!step.retired && step.events.size()==1 && step.events[0].kind==EventKind::ExternalInterrupt &&
                  step.events[0].vector==vector && memory.acks==1,"independent Pentium missed REP interrupt");
            m.writes(step,step.writes.size(),memory); m.state(ref.get_state());
            m.memory_holds_stores("a reported store is missing from memory");
            check(m.mem.ram[0x27ffa]==(ip&255) && m.mem.ram[0x27ffb]==ip>>8 &&
                  m.destination_bytes==(x.comparison() || x.io==Example::Output ? 0 : x.irq_after*x.width),"IRQ frame did not point at REP prefix");
            delivered=true;
        }
        if (m.cpu.retire_count) {
            check(m.cpu.retire_count==1,"dual retirement during real-mode MOVS");
            const auto before=ref.get_state(); const auto step=ref.step();
            check(step.retired && step.events.empty(),"unexpected event at RTL retirement");
            m.writes(step,step.writes.size(),memory); m.state(ref.get_state());
            m.memory_holds_stores("a reported store is missing from memory");
            if (before.seg[SEG_CS].selector==0xf000 && before.eip==ip) ++moves;
            if (before.seg[SEG_CS].selector==0 && before.eip==handler+1) {
                check(ref.get_state().eip==ip,"IRET skipped first prefix"); ++returns;
            }
        }
    }
    const auto before=ref.get_state();
    if (x.fault) {
        check(m.cpu.stop_reason==3 && !moves && before.eip==ip,"MOVS fault changed IP");
        uint32_t iteration_flags=before.eflags;
        if (x.comparison()) ref.set_iteration_hook([&](unsigned) { iteration_flags=ref.get_state().eflags; });
        const auto step=ref.step();
        ref.set_iteration_hook({});
        check(!step.retired && !step.events.empty() && step.events.front().kind==EventKind::Exception &&
              step.events.front().vector==x.fault,"independent Pentium fault vector differs");
        m.writes(step,step.events.front().writes_before,memory);
        check(m.destination_bytes==(x.comparison() || x.io==Example::Output ? 0 : x.prior_elements*x.width),"wrong completed element count on fault");
        // Bochs has delivered the fault. The scalar side exits at its prefix
        // before delivery, retaining all completed elements' SI, DI and CX.
        auto at_fault=before; const auto after=ref.get_state();
        for (unsigned r : {REG_ESI,REG_EDI,REG_ECX}) at_fault.gpr[r]=after.gpr[r];
        if (x.comparison()) {
            // Intel SDM vol. 2B, REP/REPE/REPNE, restores flags at entry
            // to this invocation. Pinned Bochs can deliver its #GP with the
            // last completed comparison's flags. Check both independently.
            const auto saved=memory.ram[0x27ffe]|unsigned(memory.ram[0x27fff])<<8;
            reference_flag_difference=saved!=(before.eflags&65535);
            check(!reference_flag_difference || saved==(iteration_flags&65535),
                  "Bochs saved neither entry nor last comparison flags on #GP");
            check((m.reg(REG_ECX)&65535)==x.count-x.prior_elements,"SCAS lost completed fault iterations");
        }
        if (x.io!=Example::None)
            check(memory.ports.size()==x.prior_elements && m.cycles.empty(),"faulting string attempted a device access");
        m.state(at_fault);
    } else {
        check(m.cpu.stop_reason==1 && memory.ram[bios+before.eip]==0xf4 && moves==1,
              "MOVS missed its completion sentinel");
        if (x.io!=Example::None)
            check(memory.ports.size()==(x.repeated() ? x.count : 1) && m.cycles.empty(),"I/O element count differs");
        if (x.comparison()) {
            const unsigned compared=x.repeated() ? (x.break_on ? x.break_on : x.count) : 1;
            check((before.gpr[REG_EDI]&65535)==((x.di+(x.backwards ? -compared*x.width : compared*x.width))&65535)
                  && (before.gpr[REG_ECX]&65535)==(x.repeated() ? x.count-compared : x.count),
                  "string comparison stopped on the wrong element");
            if (x.compare) check((before.gpr[REG_ESI]&65535)==((x.si+(x.backwards ? -compared*x.width : compared*x.width))&65535),
                                 "CMPS source index advanced to a different element");
        }
        check(delivered==bool(x.irq_after) && returns==unsigned(delivered) &&
              m.acked==delivered,"REP restart or interrupt acknowledge count differs");
    }
    m.memory_matches(__func__,memory.ram.data(),x,!x.fault);
    return reference_flag_difference;
}
unsigned not_registers(Oracle &ref,Memory &mem) {
    Bytes bytes;
    unsigned checks=0;
    for (unsigned w : {1u,2u,4u}) for (unsigned r=0;r<8;++r) {
        for (uint32_t v : {0u,1u,0x7fffffffu,0x80000000u,0xffffffffu,0x593bc1e7u}) {
            for (bool cf : {false,true}) {
                bytes.insert(bytes.end(),{0xb0,0,0x3c,uint8_t(cf)});
                mov32(bytes,w==1 ? r%4 : r,v);
                if (w==4) bytes.push_back(0x66);
                bytes.insert(bytes.end(),{uint8_t(w==1 ? 0xf6 : 0xf7),uint8_t(0xd0|r)});
                ++checks;
            }
        }
    }
    bytes.push_back(0xf4);
    Example setup;
    install(mem,setup);
    std::copy(bytes.begin(),bytes.end(),mem.ram.data()+bios);
    ref.reset(); ref.set_a20(true);
    auto initial=ref.get_state(); initial.gpr[REG_EDX]=0x543; ref.set_state(initial);
    ref.invalidate(0,1<<20); ref.invalidate(0xffff0000,65536);
    Machine m(mem);
    unsigned retired=0;
    while (!m.cpu.stopped) {
        m.tick(setup);
        if (m.cpu.retire_count) {
            const auto before=ref.get_state();
            auto addr=mem.physical(before.seg[SEG_CS].base+before.eip);
            if (mem.ram[addr]==0x66) ++addr;
            if (mem.ram[addr]==0xf6 || mem.ram[addr]==0xf7) ++retired;
            auto step=ref.step();
            check(step.retired && step.events.empty() && step.writes.empty() && m.written.empty(),
                  "NOT register took an exception or wrote memory");
            m.state(ref.get_state());
        }
    }
    check(retired==checks && m.cpu.pc==bios+bytes.size()-1 && m.cpu.stop_reason==1,"register NOT forms incomplete");
    return retired;
    m.memory_matches(__func__,mem.ram.data(),Example{});   // what the program left in memory, before and after a flush
}

void protected_compare(Oracle &ref,Memory &bus,bool cmps,unsigned width,bool backwards,
                       uint8_t repeat,bool page_fault) {
    Example setup;
    install(bus,setup);
    bus.acks=0;
    bus.ports.clear();
    auto put=[&](unsigned address, const Bytes &bytes) {
        std::copy(bytes.begin(),bytes.end(),bus.ram.data()+address);
    };
    auto dword=[&](unsigned address, uint32_t value) {
        put(address,{uint8_t(value),uint8_t(value>>8),uint8_t(value>>16),uint8_t(value>>24)});
    };
    put(bios,{0x0f,0x01,0x16,0,3,0x0f,0x01,0x1e,8,3,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
              0x66,0xea,0,2,0,0,8,0});
    put(0x300,{23,0,0,0x40,0,0,0,0,0xff,7,0,0x60,0,0});
    put(0x4008,{0xff,0xff,0,0,0xf,0x9a,0x40,0,0xff,0xff,0,0,0,0x92,0xcf,0});
    put(0x6070,{0,4,8,0,0,0x8e,0,0});
    // Install the missing page and discard the #PF error before IRETD.
    put(bios+0x400,{0xc7,5,0xc4,0xa0,0,0,0x67,0x10,3,0,0x83,0xc4,4,0xcf});
    dword(0x9000,0xa067);
    for (unsigned page : {0u,4u,6u,7u,0xau,0x22u,0x30u,0xf0u})
        dword(0xa000+4*page,page*4096+0x67);
    dword(0xa000+4*0x31,0);
    const uint32_t src=0x22110, dst=page_fault ? 0x31000-2*width : 0x30110;
    const uint32_t value=0x4ab1a493;
    const int stride=backwards ? -int(width) : int(width);
    auto operand=[&](unsigned address, uint32_t data) {
        for (unsigned byte=0;byte<width;++byte) bus.ram[address+byte]=data>>(8*byte);
    };
    for (unsigned element=0;element<4;++element) {
        const bool equal=(element==2) == (repeat==0xf2);
        operand(src+element*stride,value);
        operand(dst+element*stride,value+(equal ? 0 : 1));
    }

    Bytes code={0xb8,16,0,0,0,0x8e,0xd8,0x8e,0xc0,0x8e,0xd0};
    auto imm=[&](unsigned reg, uint32_t data) {
        code.insert(code.end(),{uint8_t(0xb8+reg),uint8_t(data),uint8_t(data>>8),uint8_t(data>>16),uint8_t(data>>24)});
    };
    imm(REG_ESP,0x7800);
    if (page_fault) {
        imm(REG_EAX,0x9000); code.insert(code.end(),{0x0f,0x22,0xd8});
        imm(REG_EAX,0xe0010011); code.insert(code.end(),{0x0f,0x22,0xc0});
    }
    imm(REG_EAX,value); imm(REG_ECX,0x10000); imm(REG_ESI,src); imm(REG_EDI,dst);
    code.insert(code.end(),{0x38,0xc0,uint8_t(backwards ? 0xfd : 0xfc)}); // establish ZF and DF
    const unsigned ip=0x200+code.size();
    if (width==2 && !backwards) code.push_back(0x66);
    if (repeat) code.push_back(repeat);
    if (width==2 && backwards) code.push_back(0x66);
    code.push_back((cmps ? 0xa6 : 0xae)+(width!=1));
    const unsigned stop=0x200+code.size();
    code.push_back(0xf4); put(bios+0x200,code);

    ref.reset(); ref.set_a20(true); ref.set_intr(false); ref.set_iteration_hook({});
    auto initial=ref.get_state(); initial.gpr[REG_EDX]=0x543; ref.set_state(initial);
    ref.invalidate(0,1<<20); ref.invalidate(0xffff0000,65536);
    Machine m(bus);
    bool faulted=false;
    while (!m.cpu.stopped) {
        m.tick(setup);
        if (m.cpu.pc==bios+0x400 && !faulted) {
            const auto before=ref.get_state();
            uint32_t iteration_flags=before.eflags;
            ref.set_iteration_hook([&](unsigned) { iteration_flags=ref.get_state().eflags; });
            const auto step=ref.step();
            ref.set_iteration_hook({});
            check(page_fault && before.eip==ip && !step.retired && step.events.size()==1 &&
                  step.events[0].kind==EventKind::Exception && step.events[0].vector==14 &&
                  m.reg(REG_ECX)==0xfffe && m.reg(REG_EDI)==0x31000 &&
                  (m.mem.ram[0x77fc]&0x40)!=0,
                  "protected comparison fault lost restart state or entry flags");
            // Intel REP restores compare flags at entry. Pinned Bochs can
            // instead save the last comparison, as in the real-mode cases.
            constexpr uint32_t compare_flags=0x8d5;
            unsigned saved=bus.ram[0x77fc]|unsigned(bus.ram[0x77fd])<<8;
            check(!((saved^before.eflags)&compare_flags) || !((saved^iteration_flags)&compare_flags),
                  "Pentium reference did not save entry or last comparison flags");
            saved=(saved & ~compare_flags)|(before.eflags & compare_flags);
            bus.ram[0x77fc]=saved; bus.ram[0x77fd]=saved>>8;
            auto after=ref.get_state();
            after.eflags=(after.eflags & ~compare_flags)|(before.eflags & compare_flags);
            ref.set_state(after);
            m.writes(step,step.writes.size(),bus); m.state(ref.get_state());
            faulted=true;
        }
        if (m.cpu.retire_count) {
            const auto step=ref.step();
            check(step.retired && step.events.empty(),"protected comparison retired an exception");
            m.writes(step,step.writes.size(),bus); m.state(ref.get_state());
        }
    }
    const unsigned elements=repeat ? 3 : 1;
    check(faulted==page_fault && m.cpu.pc==bios+stop && m.cpu.stop_reason==1 &&
          m.reg(REG_ECX)==0x10000-(repeat ? elements : 0) &&
          m.reg(REG_EDI)==dst+elements*stride && m.reg(REG_ESI)==src+(cmps ? elements*stride : 0),
          "protected comparison missed its REP termination");
    m.memory_matches(__func__,bus.ram.data(),Example{});   // what the program left in memory, before and after a flush
}

void comparison_suite(Oracle &ref,Memory &bus,bool cmps) {
    unsigned protected_forms=0;
    for (unsigned width : {1u,2u,4u}) {
        for (bool backwards : {false,true})
            for (uint8_t repeat : {0,0xf2,0xf3}) {
                protected_compare(ref,bus,cmps,width,backwards,repeat,false);
                ++protected_forms;
            }
        protected_compare(ref,bus,cmps,width,false,0xf2,true);
        ++protected_forms;
    }
    unsigned alias=0, forms=0,wrap=0,zero=0,faults=0,irqs=0,reference_flags=0;
    auto test=[&](const Example &x,unsigned &count) {
        try { reference_flags+=run(ref,bus,x); } catch (...) {
            std::fprintf(stderr,"%s width=%u DF=%u CX=%u SI=%04x DI=%04x ZF=%u break_on=%u fault_after=%u irq_after=%u prefixes",
                         cmps ? "CMPS" : "SCAS",x.width,x.backwards,x.count,x.si,x.di,x.entry_zf,x.break_on,x.prior_elements,x.irq_after);
            for (uint8_t b:x.prefixes) std::fprintf(stderr," %02x",b);
            std::fputc('\n',stderr); throw;
        }
        ++count;
    };
    for (unsigned w : {1u,2u,4u}) for (bool df : {false,true}) {
        Example x; x.scan=!cmps; x.compare=cmps; x.width=w; x.backwards=df; x.count=5;
        const unsigned sign=1u<<(w*8-1),mask=sign+(sign-1);
        for (uint8_t rep : {0,0xf2,0xf3}) for (uint8_t seg : {0,0x26,0x2e,0x36,0x3e,0x64,0x65}) {
            // A segment override is legal and SCAS still reads ES. Vary
            // initial ZF to prove the first comparison always executes.
            x.prefixes.clear();
            if (rep) x.prefixes.push_back(rep);
            if (seg) x.prefixes.push_back(seg);
            if (w==4) x.prefixes.push_back(0x66);
            std::sort(x.prefixes.begin(),x.prefixes.end());
            do {
                for (bool zf : {false,true}) {
                    x.entry_zf=zf;
                    if (rep)
                        for (unsigned stop : {0u,1u,3u,5u}) { x.break_on=stop; test(x,forms); }
                    else {
                        x.break_on=0;
                        for (auto operands : {std::pair<uint32_t,uint32_t>{0,1},{sign,1},{sign-1,mask},{16,1},{mask,mask}}) {
                            x.accumulator=operands.first; x.plain_operand=operands.second; test(x,forms);
                        }
                    }
                }
            } while (std::next_permutation(x.prefixes.begin(),x.prefixes.end()));
        }
        for (uint8_t rep : {0xf2,0xf3}) {
            x.prefixes={rep,0x36}; if (w==4) x.prefixes.push_back(0x66);
            x.si=0xffff; x.di=0xffff; x.count=0; x.break_on=0; x.irq_after=0; test(x,zero);
            x.si=df ? 0 : 65536-w; x.di=df ? w : 65536-2*w; x.count=4; test(x,wrap);
            if (cmps) {
                x.prefixes={rep,0x26}; if (w==4) x.prefixes.push_back(0x66);
                x.si=x.di=0x372f; x.count=5; x.break_on=rep==0xf2 ? 1 : 0; test(x,alias);
                x.prefixes[1]=0x36;
            }
            x.si=0x421d; x.di=0x372f; x.count=5;
            for (unsigned n : {1u,3u}) for (unsigned stop : {4u,0u}) {
                x.break_on=stop; x.irq_after=n; test(x,irqs);
            }
            if (w>1) for (unsigned prior : {0u,1u,2u,3u}) for (bool entry_zf : {false,true}) {
                x.entry_zf=entry_zf; x.count=5; x.break_on=0; x.irq_after=0; x.prior_elements=prior; x.fault=13;
                const unsigned bad=(0xffff+(df ? int(prior*w) : -int(prior*w)))&65535;
                // Destination only; source only; and both invalid. SS on the
                // source distinguishes the first fault from ES's later #GP.
                for (unsigned sites=0;sites<(cmps ? 3u : 1u);++sites) {
                    x.si=sites ? bad : 0x421d; x.di=sites==1 ? 0x372f : bad;
                    x.fault=sites ? 12 : 13; x.irq_after=0; test(x,faults);
                    if (prior==3) { x.irq_after=1; test(x,faults); }
                }
            }
            x.fault=0; x.irq_after=0;
        }
    }
    std::printf("{\"status\":\"pass\",");
    if (cmps) std::printf("\"cmps_forms\":%u,\"aliased_sources\":%u,",forms,alias);
    else std::printf("\"not_registers\":%u,\"scas_forms\":%u,",not_registers(ref,bus),forms);
    std::printf("\"protected_forms\":%u,\"zero_count\":%u,\"index_wrap\":%u,\"segment_faults\":%u,"
                "\"bochs_saved_last_compare_flags\":%u,\"interrupt_restarts\":%u}\n",
                protected_forms,zero,wrap,faults,reference_flags,irqs);
}
void string_io_suite(Oracle &ref,Memory &bus) {
    unsigned forms=0,zero=0,wrap=0,faults=0,interrupts=0;
    auto test=[&](const Example &x,unsigned &count) {
        try { run(ref,bus,x); } catch (...) {
            std::fprintf(stderr,"%s width=%u port=%04x DF=%d SI=%04x DI=%04x CX=%u irq_after=%u fault=%u prefixes",
                         x.io==Example::Input ? "INS" : "OUTS",x.width,x.port,x.backwards,x.si,x.di,
                         x.count,x.irq_after,x.fault);
            for (auto b:x.prefixes) std::fprintf(stderr," %02x",b);
            std::fputc('\n',stderr); throw;
        }
        ++count;
    };
    for (auto io : {Example::Input,Example::Output}) for (unsigned w : {1u,2u,4u}) for (bool df : {false,true}) {
        Example x; x.io=io; x.width=w; x.backwards=df;
        for (uint8_t rep : {0,0xf2,0xf3}) for (uint8_t seg : {0,0x26,0x2e,0x36,0x3e,0x64,0x65}) {
            x.prefixes.clear();
            if (rep) x.prefixes.push_back(rep);
            if (seg) x.prefixes.push_back(seg);
            if (w==4) x.prefixes.push_back(0x66);
            std::sort(x.prefixes.begin(),x.prefixes.end());
            do { test(x,forms); } while (std::next_permutation(x.prefixes.begin(),x.prefixes.end()));
        }
        for (uint8_t rep : {0xf2,0xf3}) {
            x.prefixes={rep,0x26}; if (w==4) x.prefixes.push_back(0x66);
            x.fault=0; x.irq_after=0; x.count=0; x.si=0xffff; x.di=0xffff; test(x,zero);
            x.port=0xfffe; x.count=4; x.si=x.di=df ? 0 : 65536-w; test(x,wrap);
            x.port=0x1f0; x.count=5; x.si=0x503e; x.di=0x401f;
            for (unsigned n : {1u,4u}) { x.irq_after=n; test(x,interrupts); }
            if (w>1) for (unsigned prior : {0u,1u,3u}) for (uint8_t seg : {0x3e,0x36}) {
                x.prefixes={rep,seg}; if (w==4) x.prefixes.push_back(0x66);
                x.irq_after=0; x.prior_elements=prior;
                x.fault=io==Example::Output && seg==0x36 ? 12 : 13;
                const unsigned bad=(0xffff+(df ? int(prior*w) : -int(prior*w)))&65535;
                if (io==Example::Input) x.di=bad; else x.si=bad;
                test(x,faults);
                if (prior==3) { x.irq_after=1; test(x,faults); }
            }
        }
    }
    std::printf("{\"status\":\"pass\",\"string_io_forms\":%u,\"zero_count\":%u,\"index_wrap\":%u,"
                "\"segment_faults\":%u,\"interrupt_restarts\":%u}\n",forms,zero,wrap,faults,interrupts);
}

#include "bochs5_bios_helpers.h"
#include "bochs5_divide_cases.h"
#include "bochs5_memory_alu.h"
#include "bochs5_frame_helpers.h"
#include "bochs5_kernel.h"
#include "bochs5_dos_helpers.h"
#include "bochs5_mode_helpers.h"
#include "bochs5_v86.h"
#include "bochs5_census.h"
} // namespace

int main(int argc,char **argv) {
    try {
        Memory bus; auto ref=make_oracle(bus);
        check(argc==2,"choose movs, scas or helpers");
        if (std::string(argv[1])=="string-io") { string_io_suite(*ref,bus); return 0; }
        if (std::string(argv[1])=="stores") { stores_suite(*ref,bus); return 0; }
        if (std::string(argv[1])=="divide") { divide_suite(*ref,bus); return 0; }
        if (std::string(argv[1])=="helpers") { bios_helpers(*ref,bus); return 0; }
        if (std::string(argv[1])=="mode-controls") { mode_controls(*ref,bus); return 0; }
        if (std::string(argv[1])=="v86") { v86_suite(*ref,bus); return 0; }
        if (std::string(argv[1])=="census") { instruction_census(*ref,bus,CensusMode::Flat32); return 0; }
        if (std::string(argv[1])=="census-paged") { instruction_census(*ref,bus,CensusMode::Paged32); return 0; }
        if (std::string(argv[1])=="census16") { instruction_census(*ref,bus,CensusMode::Protected16); return 0; }
        if (std::string(argv[1])=="census-real") { instruction_census(*ref,bus,CensusMode::Real); return 0; }
        if (std::string(argv[1])=="census-user16") { instruction_census(*ref,bus,CensusMode::User16); return 0; }
        if (std::string(argv[1])=="census-v86") { instruction_census(*ref,bus,CensusMode::Virtual); return 0; }
        if (std::string(argv[1])=="dos-helpers") { dos_helpers(*ref,bus); return 0; }
        if (std::string(argv[1])=="kernel") { kernel_helpers(*ref,bus); return 0; }
        if (std::string(argv[1])=="scas" || std::string(argv[1])=="cmps") {
            comparison_suite(*ref,bus,std::string(argv[1])=="cmps"); return 0;
        }
        check(std::string(argv[1])=="movs","unknown string suite");
        unsigned forms=0,overlaps=0,zero=0,wrapping=0,faults=0,interrupts=0;
        auto test=[&](const Example &x,unsigned &counter) {
            try { run(*ref,bus,x); } catch (...) {
                std::fprintf(stderr,"MOVS width=%u DF=%u CX=%u SI=%04x DI=%04x vector=%u irq_after=%u prefixes",
                             x.width,x.backwards,x.count,x.si,x.di,x.fault,x.irq_after);
                for (auto b:x.prefixes) std::fprintf(stderr," %02x",b);
                std::fputc('\n',stderr); throw;
            }
            ++counter;
        };
        for (unsigned w : {1u,2u,4u}) for (bool df : {false,true}) {
            Example x; x.width=w; x.backwards=df;
            for (uint8_t rep : {0,0xf2,0xf3}) for (uint8_t seg : {0,0x26,0x2e,0x36,0x3e,0x64,0x65}) {
                x.prefixes.clear();
                if (seg) x.prefixes.push_back(seg);
                if (rep) x.prefixes.push_back(rep);
                if (w==4) x.prefixes.push_back(0x66);
                std::sort(x.prefixes.begin(),x.prefixes.end());
                do { test(x,forms); } while (std::next_permutation(x.prefixes.begin(),x.prefixes.end()));
            }
            // A plain MOVS still copies its operand when CX happens to be zero.
            x.prefixes=w==4 ? Bytes{0x66} : Bytes{}; x.count=0;
            test(x,forms);
            for (uint8_t rep : {0xf2,0xf3}) {
                x.prefixes={rep,0x26}; if (w==4) x.prefixes.push_back(0x66);
                x.count=4; x.si=0x4121; x.di=df ? x.si-1 : x.si+1;
                test(x,overlaps);
                x.count=0; x.si=0xffff; x.di=0xffff;
                test(x,zero);
                x.count=3; x.si=df ? 0 : 65536-w; x.di=df ? 2*w : 65536-2*w;
                test(x,wrapping);
                x.count=5; x.si=0x404d; x.di=0x702f;
                for (unsigned n : {1u,4u}) { x.irq_after=n; test(x,interrupts); }
                x.irq_after=0;
                if (w>1) for (unsigned prior : {0u,1u,2u}) for (unsigned source : {0u,1u,2u,3u}) {
                    x.count=4; x.prior_elements=prior; x.si=0x41f; x.di=0x6bf;
                    // Crossing FFFF faults immediately or after prior elements.
                    const unsigned bad=(0xffff+(df ? int(prior*w) : -int(prior*w)))&0xffff;
                    x.prefixes={rep,uint8_t(source>=2 ? 0x36 : 0x3e)};
                    if (w==4) x.prefixes.push_back(0x66);
                    if (source) x.si=bad;
                    if (!source || source==3) x.di=bad; // both invalid: SS source faults before ES destination
                    x.fault=source>=2 ? 12 : 13; test(x,faults); x.fault=0;
                }
            }
        }
        std::printf("{\"status\":\"pass\",\"forms\":%u,\"overlap\":%u,\"zero_count\":%u,\"index_wrap\":%u,"
                    "\"segment_faults\":%u,\"interrupt_restarts\":%u}\n",forms,overlaps,zero,wrapping,faults,interrupts);
    } catch (const std::exception &error) { std::fprintf(stderr,"FAIL: %s\n",error.what()); return 1; }
}

// SPDX-License-Identifier: MIT
#include "Vat_irq_probe.h"
#include "refill.h"
#include <deque>
#include <algorithm>
#include <array>
#include <cstdint>
#include <cstdlib>
#include <cstring>
#include <iostream>
#include <random>
#include <stdexcept>
#include <utility>
#include <vector>

namespace {
constexpr unsigned bios = 0xf0000, handler = 0x800;
constexpr unsigned operand_beat = 0x3400000+(0x4000>>4);
void check(bool value, const char *message) {
    if (!value) throw std::runtime_error(message);
}
struct Guest {
    Vat_irq_probe cpu;
    // DDR as the bus sees it, and ram, memory as the program sees it: a
    // write-back data cache's modified lines read in place of DDR, which
    // they are not yet in, without disturbing the machine. Writes go to DDR.
    std::vector<uint8_t> dram = std::vector<uint8_t>(1<<20, 0);
    uint8_t program_byte(size_t a) {
        cpu.peek_line=a>>4; cpu.eval();
        return cpu.peek_hit ? uint8_t(cpu.peek_data[(a>>2)&3]>>(8*(a&3))) : dram[a];
    }
    struct ProgramByte {
        Guest *g; size_t a;
        operator uint8_t() const { return g->program_byte(a); }
        ProgramByte &operator=(uint8_t v) { g->dram[a]=v; return *this; }
    };
    struct ProgramView {
        Guest *g;
        ProgramByte operator[](size_t a) const { return {g,a}; }
        size_t size() const { return g->dram.size(); }
        std::vector<uint8_t>::iterator begin() const { return g->dram.begin(); }   // for writes
        operator std::vector<uint8_t>() const {
            std::vector<uint8_t> copy(g->dram);
            for (size_t a=0;a<copy.size();a+=16) {
                g->cpu.peek_line=a>>4; g->cpu.eval();
                if (g->cpu.peek_hit) for (size_t i=0;i<16;++i) copy[a+i]=g->program_byte(a+i);
            }
            return copy;
        }
    } ram{this};
    std::vector<uint8_t> view() { return ram; }  // a snapshot of memory as the program sees it
    std::deque<std::array<unsigned,4>> beats;   // owed by the accepted burst, one a clock
    unsigned clocks=0, clock_limit=20000, response_at=0, acks=0, pulses=0, writes=0, io_writes=0;
    bool previous_strobe=false, reading_operand=false;
    bool dma_accepted=false, block_writes=false, block_operand_read=false;
    bool free_bus=false;                        // no periodic waitrequest
    unsigned string_clocks=0;                   // clocks a fast REP MOVSD admission was open
    std::vector<std::array<unsigned,3>> vga;    // accepted VGA stores: word address, data, lanes
    struct BusEvent { unsigned clock; bool write; unsigned address; };
    std::vector<BusEvent> bus;                  // accepted DDR reads and writes, in order
    unsigned last_beat=0;                       // clock of the latest refill's last beat
    unsigned beat_gap=1;                        // clocks from one beat of a burst to the next
    uint8_t dma_data=0;
    Guest(std::initializer_list<uint8_t> program) {
        put(0xffff0, {0xea,0,0,0,0xf0});
        put(bios, program);
        put(8*4, {0,8,0,0});
        put(handler, {0xb0,0x20,0xe6,0x20,0xcf}); // EOI; IRET
        cpu.fixture_io=0; cpu.fixture_rdata=0; cpu.irq1=0; cpu.kbd_data=0;
        cpu.manual=1;
        cpu.reset=1; tick(); cpu.reset=0;
    }
    void put(unsigned address, std::initializer_list<uint8_t> bytes) {
        std::copy(bytes.begin(),bytes.end(),dram.begin()+address);
    }
    unsigned word(unsigned a) { return program_byte(a) | unsigned(program_byte(a+1))<<8; }
    unsigned dword(unsigned a) { return word(a) | word(a+2)<<16; }
    void put_dword(unsigned a, unsigned value) {
        put(a,{uint8_t(value),uint8_t(value>>8),uint8_t(value>>16),uint8_t(value>>24)});
    }
    unsigned reg(unsigned index) {
        cpu.debug_reg=index; cpu.eval(); return cpu.debug_data;
    }
    void tick() {
        check(++clocks<clock_limit,"guest timeout");
        cpu.clk=0;
        cpu.av_wait=(!free_bus && (clocks%7)==0) || (block_writes && cpu.av_write);
        cpu.av_rvalid=!beats.empty() && response_at<=clocks;
        if (cpu.av_rvalid) {
            for (unsigned i=0;i<4;i++) cpu.av_rdata[i]=beats.front()[i];
            beats.pop_front();
            response_at=clocks+beat_gap;
            if (beats.empty()) last_beat=clocks;
        }
        cpu.eval();
        if (block_operand_read && cpu.av_read && cpu.av_address==operand_beat) {
            cpu.av_wait=1;
            cpu.eval();
        }
        // Sample acceptance after driving this cycle's backpressure.
        dma_accepted=cpu.dma_valid && cpu.dma_done;
        if (dma_accepted) dma_data=cpu.dma_rdata;
        if (cpu.inta_ack && cpu.inta_req) ++acks;
        if (cpu.inta_strobe && !previous_strobe) ++pulses;
        previous_strobe=cpu.inta_strobe;
        if (cpu.io_done && cpu.io_valid) ++io_writes;
        string_clocks+=cpu.string_busy;
        if (cpu.mmio_valid && cpu.mmio_ready && cpu.mmio_write)
            vga.push_back({unsigned(cpu.mmio_addr),unsigned(cpu.mmio_wdata),unsigned(cpu.mmio_be)});
        if ((cpu.av_read || cpu.av_write) && !cpu.av_wait) {
            auto address=(cpu.av_address-0x3400000)<<4;
            check(address+16<=dram.size(),"guest memory out of range");
            bus.push_back({clocks,bool(cpu.av_write),address});
            if (cpu.av_read) {
                check(beats.empty(),"overlapping DDR reads");
                check(whole_groups(cpu.av_burst,address,dram.size()),"refill is not whole groups of one block");
                reading_operand=cpu.av_address==operand_beat;
                response_at=clocks+(reading_operand ? 18 : 3);
                for (unsigned n=0;n<cpu.av_burst;++n) {
                    beats.emplace_back();
                    for (unsigned i=0;i<16;++i) beats.back()[i/4]|=unsigned(dram[address+16*n+i])<<(8*(i%4));
                }
            } else {
                check(cpu.av_burst==1,"store is not one beat");
                ++writes;
                for (unsigned i=0;i<16;++i)
                    if ((cpu.av_be>>i)&1) dram[address+i]=cpu.av_wdata[i/4]>>(8*(i%4));
            }
        }
        cpu.clk=1; cpu.eval();
    }
    template<typename F> void until(F predicate) {
        while (!predicate()) {
            if (cpu.stopped) {
                std::cerr<<"stopped at "<<std::hex<<cpu.pc<<" reason "<<unsigned(cpu.stop_reason)<<"\n";
                throw std::runtime_error("unexpected guest stop");
            }
            tick();
        }
    }
    void at(unsigned ip) { until([&]{return cpu.pc==bios+ip;}); }
    void irq(unsigned ip, unsigned base=bios) {
        until([&]{return cpu.inta_req;});
        check(cpu.pc==base+ip,"interrupt accepted at incorrect IP");
        cpu.manual_intr=0; // PIC drops INTR during the INTA sequence.
        for (int i=0;i<12;i++) {
            tick();
            check(cpu.inta_req && cpu.pc==base+ip && !cpu.retire_count,"unstable held INTA");
        }
        cpu.manual_ack=1; tick(); tick(); cpu.manual_ack=0; // extended ack
        check(!cpu.inta_req && acks==1,"duplicate INTA acknowledge");
    }
    void entry(unsigned ip, unsigned sp, unsigned flags) {
        while (cpu.pc!=handler) {
            check(!cpu.retire_count && !cpu.stopped,"exception entry retired or stopped");
            tick();
        }
        check(!cpu.retire_count && cpu.last_vector==8 && cpu.cs==0 && reg(4)==sp-6,"incorrect vector entry");
        check(word(sp-6)==ip && word(sp-4)==0xf000 && word(sp-2)==(flags&0xffff),"incorrect interrupt frame");
        check(!(cpu.eflags&0x300),"interrupt left IF or TF set");
    }
    void returned(unsigned ip, unsigned sp, unsigned flags) {
        at(ip);
        check(cpu.retire_count==1 && cpu.cs==0xf000 && reg(4)==sp && cpu.eflags==flags,"incorrect IRET restore");
    }
};

void pic_timer() {
    Guest m({0xbc,0x00,0x70, // mov sp,7000h
             0xb0,0x11,0xe6,0x20,0xb0,0x08,0xe6,0x21,0xb0,0x04,0xe6,0x21,0xb0,0x01,0xe6,0x21,
             0xb0,0xff,0xe6,0x21, // mask all PIC inputs
             0xb0,0xfe,0xe6,0x21, // unmask only IRQ0
             0xfb,0x43,0x90,0xeb,0xfe}); // STI; INC BX; NOP; loop
    m.cpu.manual=0;
    m.at(23); m.cpu.irq0=1; m.tick(); m.tick();
    check(!m.cpu.pic_intr && !m.cpu.inta_req,"PIC mask ignored");
    m.at(27); // IF still zero, unmasked edge is pending.
    check(m.cpu.pic_intr && !m.cpu.inta_req && !(m.cpu.eflags&0x200),"CLI/reset masking");
    m.until([&]{return m.cpu.inta_req;});
    check(m.cpu.pc==bios+29 && m.reg(3)==1,"STI shadow failed to protect INC");
    auto flags=m.cpu.eflags;
    m.until([&]{return m.cpu.inta_ack;});
    m.cpu.irq0=0; m.tick();
    m.entry(29,0x7000,flags);
    m.returned(29,0x7000,flags);
    check(m.pulses==2 && m.acks==1 && m.io_writes==7,"PIC INTA/EOI count");
    m.at(30);
    m.cpu.irq0=1; m.tick(); m.tick();
    m.until([&]{return m.cpu.inta_ack;}); m.cpu.irq0=0; m.tick();
    m.entry(30,0x7000,flags);
    m.returned(30,0x7000,flags);
    check(m.pulses==4 && m.acks==2 && m.io_writes==8,"IRQ0 after EOI/IRET");
}

void shadow(std::initializer_list<uint8_t> program,unsigned inject,unsigned expected,unsigned sp=0x7000) {
    Guest m(program);
    m.at(inject);
    m.cpu.manual_intr=1;
    m.irq(expected);
    auto flags=m.cpu.eflags;
    m.entry(expected,sp,flags); m.returned(expected,sp,flags);
}

void held_access(bool memory) {
    Guest m({0xbc,0,0x70,0xfb,0x90,0xa1,0,0x40,0x90,0xeb,0xfe});
    if (!memory) m.put(bios+5,{0xe6,0x80,0x90,0xeb,0xfe});
    m.put(0x4000,{0x34,0x12});
    m.until([&]{return memory ? m.reading_operand : bool(m.cpu.io_valid);});
    m.tick(); m.cpu.manual_intr=1;
    for (int i=0;i<7;i++) {
        m.tick();
        check(!m.cpu.inta_req && m.cpu.pc==bios+5,"IRQ preempted an outstanding access");
    }
    unsigned next=memory ? 8 : 7;
    m.irq(next);
    check(memory ? m.reg(0)==0x1234 : m.io_writes==1,"held access did not commit exactly once");
    auto flags=m.cpu.eflags;
    m.entry(next,0x7000,flags); m.returned(next,0x7000,flags);
}

// A held DMA request targets the same byte as a split, implicitly locked
// XCHG. The DMA master must see the committed CPU store or write after it.
void exchange_dma(bool dma_write) {
    Guest m({0x66,0xb8,0x78,0x56,0x34,0x12,0x66,0x87,0x06,0x0f,0x40,0xeb,0xfe});
    m.put(0x400f,{0xad,0xde,0xef,0xbe});
    m.until([&]{return m.reading_operand;}); // delayed response for the first half
    m.cpu.dma_addr=0x4010; m.cpu.dma_wdata=0xc7;
    m.cpu.dma_write=dma_write; m.cpu.dma_valid=1;
    m.until([&]{return m.dma_accepted;});
    check(m.cpu.pc==bios+11 && m.reg(0)==0xbeefdeadu && m.cpu.eflags==2,
          "DMA acquired the bus before XCHG committed");
    if (!dma_write) check(m.dma_data==0x56,"DMA saw the old XCHG operand");
    m.cpu.dma_valid=0;
    check(m.ram[0x400f]==0x78 && m.ram[0x4010]==(dma_write ? 0xc7 : 0x56) &&
          m.ram[0x4011]==0x34 && m.ram[0x4012]==0x12,"interleaved DMA corrupted XCHG");
}

void reset_request() {
    Guest m({0xbc,0,0x70,0xfb,0x90,0xeb,0xfe});
    m.cpu.manual_intr=1;
    m.until([&]{return m.cpu.inta_req;});
    m.cpu.cpu_reset=1; m.cpu.manual_intr=0; m.cpu.manual_ack=1;
    m.tick(); m.tick();
    check(!m.cpu.inta_req && !m.acks,"reset acknowledged an orphan INTA");
    m.cpu.cpu_reset=0; m.tick(); m.cpu.manual_ack=0; m.at(5);
    check(!m.writes && !m.cpu.last_vector && m.reg(4)==0x7000,"orphan vector changed reset state");
}

void stopped_irq() {
    // Leave IF set in each case. Scalar unsupported opcode and VGA fetch have
    // their own stop reason; protected mode reaches the explicit IDT gate.
    for (int kind=0;kind<4;kind++) {
        Guest m({0xbc,0,0x70,0xfb,0x90,0xf4});
        if (kind==1) m.put(bios+5,{0xea,0,0,0,0xa0});
        if (kind==2) m.put(bios+5,{0xb8,0,0,0x8e,0xd0,0xbc,0xff,0xff,0x9d});
        if (kind==3) m.put(bios+5,{0x0f,0x20,0xc0,0x0c,0x01,0x0f,0x22,0xc0,0x90});
        if (kind==3) m.until([&]{return m.cpu.cr0&1;});
        else m.until([&]{return bool(m.cpu.stopped);});
        unsigned pc=m.cpu.pc, reason=(kind==2 || kind==3) ? 3 : 1;
        m.cpu.manual_intr=1;
        for (int i=0;i<16;i++) {
            m.tick();
            check(m.cpu.pc==pc && m.cpu.stopped && m.cpu.stop_reason==reason &&
                  !m.cpu.inta_req && !m.cpu.last_vector && !m.writes,"IRQ changed a stopped/protected CPU");
        }
    }
}

void mmio_fetch_irq() {
    Guest m({0xbc,0,0x70,0xfb,0x90,0xea,0,0,0,0xa0});
    m.until([&]{return m.cpu.pc==0xa0000;});
    check(m.cpu.eflags&0x200,"executable-MMIO IRQ test did not leave IF set");
    // Raise IRQ on entry, before a staged translation samples the device
    // page. Reusing the older RAM classification here can acknowledge it.
    m.cpu.manual_intr=1;
    m.until([&]{return bool(m.cpu.stopped);});
    for (unsigned i=0; i<4; ++i) {
        check(m.cpu.pc==0xa0000 && m.cpu.stopped && m.cpu.stop_reason==1 &&
              !m.cpu.inta_req && !m.cpu.last_vector && !m.writes,
              "IRQ outranked the newly classified executable-MMIO stop");
        m.tick();
    }
}

void flat_irq() {
    for (bool request_after_fault : {false,true}) {
        Guest m({0xfb,0x90,0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
                 0x66,0xea,0,1,0,0,8,0});
        m.put(0x200,{23,0,0,3,0,0});
        m.put(0x308,{0xff,0xff,0,0,0,0x9a,0xcf,0,0xff,0xff,0,0,0,0x92,0xcf,0});
        m.put(0x100,{0xb8,16,0,0,0,0x8e,0xd8,0x8e,0xc0,0x8e,0xd0, // final MOV SS hands off
                     0xbb,1,0,0,0,0xb9,2,0,0,0,0xf4});
        if (request_after_fault) m.until([&]{return bool(m.cpu.stopped);});
        else m.until([&]{return m.cpu.pc==0x10b;});
        m.cpu.manual_intr=1;
        m.until([&]{return bool(m.cpu.stopped);});
        for (int i=0;i<4;i++) {
            m.tick();
            check(m.cpu.stopped && m.cpu.stop_reason==(request_after_fault ? 1 : 3) &&
                  m.cpu.pc==(request_after_fault ? 0x115 : 0x110) && !m.cpu.inta_req &&
                  m.reg(3)==1 && m.reg(1)==(request_after_fault ? 2 : 0),
                  "protected handoff lost IRQ shadow, paired past it, or replaced a prior fault");
        }
    }
}

// Back-to-back packets keep integer execute occupied, so no boundary occurs
// unless a pending request stops decode.
void flat_irq_stream(bool loads) {
    Guest m({0xfb,0x90,0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    m.put(0x200,{23,0,0,3,0,0});
    m.put(0x308,{0xff,0xff,0,0,0,0x9a,0xcf,0,0xff,0xff,0,0,0,0x92,0xcf,0});
    constexpr unsigned loop=0x10b;
    m.put(0x100,{0xb8,16,0,0,0,0x8e,0xd8,0x8e,0xc0,0x8e,0xd0});
    if (loads) m.put(loop,{0x8b,0x05,0,0x20,0,0,0x43,0xeb,0xf7}); // MOV EAX,[2000h]; INC EBX; JMP loop
    else m.put(loop,{0xeb,0xfe});                                // JMP loop
    m.put_dword(0x2000,0x12345678);
    m.until([&]{return m.cpu.pc==loop && m.cpu.flat_packet_visible;});
    unsigned retired=0;
    for (unsigned i=0;i<48;i++) {
        m.tick();
        retired+=m.cpu.retire_count;
    }
    check(retired>=8 && !m.cpu.stopped,"flat loop did not run before the request");
    m.cpu.manual_intr=1;
    for (unsigned waited=0; !m.cpu.stopped; ++waited) {
        check(waited<64,"continuous packet stream starved the interrupt");
        m.tick();
    }
    const unsigned at=m.cpu.pc-loop;
    check(m.cpu.stop_reason==3 && !m.cpu.inta_req && !m.cpu.integer_busy &&
          (loads ? at==0 || at==6 || at==7 : at==0) && (!loads || m.reg(0)==0x12345678),
          "interrupt did not stop a running flat loop at an instruction boundary");
}

void flat_system_reentry(unsigned padding) {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    m.put(0x200,{23,0,0,3,0,0});
    m.put(0x308,{0xff,0xff,0,0,0,0x9a,0xcf,0,0xff,0xff,0,0,0,0x92,0xcf,0});
    m.put(0x100,{0xb8,16,0,0,0,0x8e,0xd8,0x8e,0xc0,0x8e,0xd0,
                 0xbb,0x71,0,0,0}); // MOV EBX,71h in U/V
    std::fill_n(m.ram.begin()+0x110,padding,0x90);
    m.put(0x110+padding,{0x0f,0x20,0xc2, // MOV EDX,CR0 in the scalar sequencer
                         0x43,          // INC EBX in U/V
                         0xfb,0x90,0xfa,// STI; NOP; CLI
                         0x43,0xf4});   // INC EBX; HLT (diagnostic stop)
    m.until([&]{return m.cpu.pc==0x10b;});
    unsigned retired=0;
    bool saw_if=false;
    do {
        m.tick();
        retired+=m.cpu.retire_count;
        saw_if|=(m.cpu.eflags&0x200)!=0;
    } while (!m.cpu.stopped);
    check(m.cpu.pc==0x118+padding && m.reg(2)==0x60000011 && m.reg(3)==0x73 &&
          retired==7+padding && saw_if && !(m.cpu.eflags&0x200),
          "flat system instruction replay did not retire exactly once");
}

// The stages a packet crosses between the fast engine's decode and execute.
constexpr unsigned TRANSIT=2;
void flat_packet_dma_write() {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    m.put(0x200,{23,0,0,3,0,0});
    m.put(0x308,{0xff,0xff,0,0,0,0x9a,0xcf,0,0xff,0xff,0,0,0,0x92,0xcf,0});
    constexpr unsigned loop=0x10b;
    m.put(0x100,{0xb8,16,0,0,0,0x8e,0xd8,0x8e,0xc0,0x8e,0xd0,
                 0xeb,0xfe,0x43,0xf4}); // JMP to self; INC EBX; HLT
    m.until([&]{return m.cpu.pc==loop && m.cpu.flat_packet_visible;});
    unsigned loop_retires=0;
    for (unsigned i=0;i<8;i++) {
        m.tick();
        loop_retires+=m.cpu.retire_count;
        check(m.cpu.pc==loop,"same-EIP packet changed the loop target");
    }
    check(loop_retires>=2,"same-EIP loop did not reacquire its consumed packet");

    // Complete a DMA write exactly on the edge that would issue the old
    // packet. The replacement jump leaves EIP unchanged until refetch.
    m.block_writes=true;
    m.cpu.dma_addr=loop+1; m.cpu.dma_wdata=0;
    m.cpu.dma_write=1; m.cpu.dma_valid=1;
    m.until([&]{return m.cpu.av_write && m.cpu.av_wait && m.cpu.flat_packet_visible && (m.clocks+1)%7!=0;});
    m.block_writes=false;
    const unsigned issued=m.cpu.flat_issues;
    m.tick();
    // Older jumps may be in flight or retire on this edge. No packet may
    // leave decode.
    check(m.dma_accepted && m.cpu.flat_issues==issued && m.cpu.pc==loop && !m.reg(3),
          "old flat packet issued on the DMA write edge");
    m.cpu.dma_valid=0;
    m.until([&]{return bool(m.cpu.stopped);});
    check(m.cpu.pc==loop+3 && m.cpu.stop_reason==1 && m.reg(3)==1,
          "same-EIP refill failed to execute the DMA replacement exactly once");
}

void paged_packet_entry(Guest& m, unsigned target, unsigned eax=0) {
    m.put(0x200,{23,0,0,3,0,0});
    m.put(0x308,{0xff,0xff,0,0,0,0x9a,0xcf,0,0xff,0xff,0,0,0,0x92,0xcf,0});
    m.put(0x100,{0xb8,16,0,0,0,0x8e,0xd8,0x8e,0xc0,0x8e,0xd0,
                 0xb8,0,0x90,0,0,0x0f,0x22,0xd8,      // MOV CR3,9000h
                 0xb8,0x11,0,0x01,0xe0,0x0f,0x22,0xc0, // MOV CR0,PG|WP|PE
                 0xb8,0,0,0,0,0xe9,0,0,0,0});       // MOV EAX,imm32; JMP target
    m.put_dword(0x11c,eax);
    m.put_dword(0x121,target-0x125);
    m.put_dword(0x9000,0xa023);
    m.put_dword(0xa000,0x63); // setup
    m.put_dword(0xa00c,0x3063); // code
    m.put_dword(0xa018,0x3063); // writable linear alias of code
    m.put_dword(0xa01c,0x7063); // data
}

void paged_packet_throughput() {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    constexpr unsigned start=0x3000;
    paged_packet_entry(m,start);
    // Both independent U/V groups fit in the same resident line.
    m.put(start,{0x43,0x41,0x42,0x40,0xf4}); // INC EBX/ECX, INC EDX/EAX, HLT
    m.until([&]{return m.cpu.pc==start;});
    const auto edx=m.reg(2);
    // The second pair decodes while the first executes.
    m.until([&]{return m.cpu.pc==start+2;});
    check((m.cpu.cr0&0x80000000u) && m.cpu.retire_count==2 && m.cpu.integer_busy,
          "resident paged packet did not retire the first pair with the second in execute");
    m.tick();
    check(m.cpu.pc==start+4 && m.cpu.retire_count==2,
          "resident paged U/V pair waited for a redundant packet capture");
    m.until([&]{return bool(m.cpu.stopped);});
    check(m.cpu.pc==start+4 && m.cpu.stop_reason==1 &&
          m.reg(0)==1 && m.reg(1)==1 && m.reg(2)==edx+1 && m.reg(3)==1,
          "consecutive packet test changed architectural results");
}

// Three passes over twelve five-byte moves. In every line, one of the first
// two packets runs into the line after the next one.
void paged_packet_line_crossing() {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    constexpr unsigned start=0x3000, passes=3, body=14;
    paged_packet_entry(m,start);
    std::vector<uint8_t> code={0xb9,passes,0,0,0};            // MOV ECX,passes
    for (unsigned n=0;n<12;++n) {
        const uint8_t reg[6]={0,2,3,6,7,5};
        code.insert(code.end(),{uint8_t(0xb8+reg[n%6]),uint8_t(n+1),0,0,0}); // MOV r32,n+1
    }
    code.insert(code.end(),{0x49,0x75,0xc1,0xf4});            // DEC ECX; JNZ start+5; HLT
    std::copy(code.begin(),code.end(),m.ram.begin()+start);
    m.until([&]{return m.cpu.pc==start;});
    std::vector<unsigned> retired_at;
    for (unsigned clock=0;clock<400 && !m.cpu.stopped;++clock) {
        m.tick();
        for (unsigned n=0;n<m.cpu.retire_count;++n) retired_at.push_back(clock);
    }
    check(m.cpu.stopped && m.cpu.stop_reason==1 && retired_at.size()==1+passes*body && !m.reg(1) &&
          m.reg(0)==7 && m.reg(2)==8 && m.reg(3)==9 && m.reg(6)==10 && m.reg(7)==11 && m.reg(5)==12,
          "line-crossing pairs retired the wrong instructions");
    const unsigned second=1+body, third=1+2*body;
    // Each pass after the first finds every line in the instruction cache.
    // The line after the next is read while pc is still a line short of it,
    // and completes the packet after an instruction or a pair as it arrives.
    std::cout<<"warm line-crossing pass: "<<retired_at[third]-retired_at[second]<<" clocks\n";
    check(retired_at[third]-retired_at[second]==10,
          "a warm packet waited more than a clock for the line after the next");
}

// Leave a page's first line for its last one, then run into the next page. The
// first line is still held where the next page's first line belongs, and has
// the other of the two pages the lookahead can be in.
void paged_packet_held_other_page(unsigned entry) {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    constexpr unsigned start=0x3000, passes=4, next=0x4000;
    const unsigned last=0x3ff0+entry;
    paged_packet_entry(m,start);
    m.put_dword(0xa010,0x4063);
    std::vector<uint8_t> code={0xb9,passes,0,0,0};            // MOV ECX,passes
    const unsigned away=last-(start+11), back=start+5-(next+14);
    code.insert(code.end(),{0x46,0xe9,uint8_t(away),uint8_t(away>>8),0,0}); // INC ESI; JMP last
    std::copy(code.begin(),code.end(),m.ram.begin()+start);
    std::fill(m.ram.begin()+last,m.ram.begin()+next,0x43);     // INC EBX to the end of the page
    code={0x42,0x42,0x42,0x42,0x42,0x42,0x42,0x49,             // 7x INC EDX; DEC ECX
          0x0f,0x85,uint8_t(back),uint8_t(back>>8),0xff,0xff,0xf4}; // JNZ start+5; HLT
    std::copy(code.begin(),code.end(),m.ram.begin()+next);
    m.until([&]{return m.cpu.pc==start;});
    const unsigned ebx=m.reg(3), edx=m.reg(2), esi=m.reg(6);
    for (unsigned clock=0;clock<2000 && !m.cpu.stopped;++clock) m.tick();
    check(m.cpu.stopped && m.cpu.stop_reason==1 && m.cpu.pc==next+14 && !m.reg(1) &&
          m.reg(3)==ebx+passes*(16-entry) && m.reg(2)==edx+passes*7 && m.reg(6)==esi+passes,
          "a held line of the other page was taken for the next page's");
}

// A jump out of the fetched lines to a move that runs into the next line.
void paged_packet_redirect_crossing() {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    constexpr unsigned start=0x3000, passes=3, body=4;
    paged_packet_entry(m,start);
    m.put(start,{0xb9,passes,0,0,0,                      // MOV ECX,passes
                 0xe9,0x84,0,0,0});                      // JMP start+8Eh
    m.put(start+0x8e,{0xb8,0x78,0x56,0x34,0x12,          // MOV EAX,12345678h
                      0x49,0x0f,0x85,0x6b,0xff,0xff,0xff, // DEC ECX; JNZ start+5
                      0xf4});
    m.until([&]{return m.cpu.pc==start;});
    std::vector<unsigned> retired_at;
    for (unsigned clock=0;clock<400 && !m.cpu.stopped;++clock) {
        m.tick();
        for (unsigned n=0;n<m.cpu.retire_count;++n) retired_at.push_back(clock);
    }
    check(m.cpu.stopped && m.cpu.stop_reason==1 && retired_at.size()==1+passes*body && !m.reg(1) &&
          m.reg(0)==0x12345678,"redirected line-crossing move retired the wrong instructions");
    // The target's line is read on the clock the jump is taken, and the
    // line after it on the next. Each reaches the packet as it arrives.
    std::cout<<"warm branch target: "<<retired_at[1+2*body+1]-retired_at[1+2*body]<<" clocks\n";
    check(retired_at[1+2*body+1]-retired_at[1+2*body]==3,
          "a warm branch target waited for more than the two reads of its lines");
}

// A store into the line a transfer is about to reach, through the code's
// own address or a writable alias of it, a varying number of clocks before
// the transfer. The target's line is resident from an earlier visit, and
// fetch reads it as decode names it, so the visit after the store must
// still see the stored byte.
void paged_target_store(unsigned kind, bool alias, unsigned lead, unsigned gap, unsigned target_offset) {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    constexpr unsigned start=0x3000;
    const unsigned target=start+0x80+target_offset;
    paged_packet_entry(m,start);
    std::vector<uint8_t> code={0xbc,0,0x78,0,0,0xb2,2,0xbe};       // MOV ESP,7800h; MOV DL,2; MOV ESI,imm32
    const unsigned stored=(alias ? 0x6000 : start)+0x81+target_offset;
    for (unsigned n=0;n<4;++n) code.push_back(uint8_t(stored>>(8*n)));
    const auto rel32=[&](uint8_t opcode) {
        code.push_back(opcode);
        const unsigned rel=target-(start+code.size()+4);
        for (unsigned n=0;n<4;++n) code.push_back(uint8_t(rel>>(8*n)));
    };
    rel32(0xe8);                                                   // CALL target: EAX=1
    for (unsigned n=0;n<lead;++n) code.push_back(0x90);
    if (kind!=0) {                                                 // MOV EDI,back; PUSH EDI
        code.push_back(0xbf);
        const unsigned at=code.size();
        code.insert(code.end(),{0,0,0,0,0x57});
        const unsigned back=start+code.size()+2+gap+(kind==1 ? 5 : 2);
        for (unsigned n=0;n<4;++n) code[at+n]=uint8_t(back>>(8*n));
    }
    code.insert(code.end(),{0x88,0x16});                           // MOV [ESI],DL
    for (unsigned n=0;n<gap;++n) code.push_back(0x90);
    if (kind==0) rel32(0xe8);                                      // CALL target
    else if (kind==1) rel32(0xe9);                                 // JMP target
    else { code.push_back(0xeb); code.push_back(uint8_t(target-(start+code.size()+1))); }
    code.push_back(0xf4);
    check(code.size()<=0x80 && (kind!=2 || target-(start+code.size()-1)<0x80),"target store fixture does not fit");
    std::copy(code.begin(),code.end(),m.ram.begin()+start);
    m.put(target,{0xb8,1,0,0,0,0xc3});                             // MOV EAX,1; RET
    for (unsigned clock=0;clock<2000 && !m.cpu.stopped;++clock) m.tick();
    if (!(m.cpu.stopped && m.cpu.stop_reason==1 && m.cpu.pc==start+code.size()-1 && m.reg(0)==2 && m.reg(4)==0x7800)) {
        std::cerr<<"target store kind "<<kind<<" alias "<<alias<<" lead "<<lead<<" gap "<<gap<<" offset "<<target_offset
                 <<" eax "<<m.reg(0)<<"\n";
        check(false,"a transfer reached its target without the byte just stored there");
    }
}
// A transfer whose own bytes run into a line not yet fetched still gets
// that line: naming its target never displaces a line the head needs.
void paged_straddling_transfer(unsigned kind, unsigned offset, bool backward) {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    constexpr unsigned start=0x3100;
    const unsigned target=backward ? start-0x40 : start+0x60;
    paged_packet_entry(m,start);
    std::vector<uint8_t> code={0xbc,0,0x78,0,0,0xb9,3,0,0,0};       // MOV ESP,7800h; MOV ECX,3
    while (code.size()<offset) code.push_back(0x90);
    const unsigned loop=start+code.size();
    if (kind==2) code.insert(code.end(),{0x49,0x0f,0x85});         // DEC ECX; JNZ target
    else code.push_back(kind==0 ? 0xe9 : 0xe8);                    // JMP or CALL target
    const unsigned rel=target-(start+code.size()+4);
    for (unsigned n=0;n<4;++n) code.push_back(uint8_t(rel>>(8*n)));
    code.push_back(0xf4);
    std::copy(code.begin(),code.end(),m.ram.begin()+start);
    // The target counts a visit and, for the conditional form, returns to
    // the branch until it falls through.
    std::vector<uint8_t> body={0x40};                              // INC EAX
    if (kind==2) {
        body.push_back(0xe9);
        const unsigned back=loop-(target+body.size()+4);
        for (unsigned n=0;n<4;++n) body.push_back(uint8_t(back>>(8*n)));
    } else body.push_back(0xf4);
    std::copy(body.begin(),body.end(),m.ram.begin()+target);
    for (unsigned clock=0;clock<3000 && !m.cpu.stopped;++clock) m.tick();
    check(m.cpu.stopped && m.cpu.stop_reason==1 && m.reg(0)==(kind==2 ? 2u : 1u) &&
          m.cpu.pc==(kind==2 ? start+code.size()-1 : target+1),
          "a transfer running into an unfetched line did not complete");
}
void paged_straddling_transfers() {
    for (unsigned kind=0;kind<3;++kind)
        for (unsigned offset=10;offset<16;++offset)
            for (bool backward : {false,true}) paged_straddling_transfer(kind,offset,backward);
}

void paged_target_stores() {
    for (unsigned kind=0;kind<3;++kind)
        for (bool alias : {false,true})
            for (unsigned lead=0;lead<4;++lead)
                for (unsigned gap=0;gap<6;++gap)
                    for (unsigned offset : {0u,0xdu}) paged_target_store(kind,alias,lead,gap,offset);
}

void paged_packet_branch(bool taken, bool split) {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    const unsigned start=split ? 0x300f : 0x3000;
    paged_packet_entry(m,start,taken);
    m.put(start,{0x85,0xc0,0x75,0x05, // TEST EAX,EAX; JNE start+9
                 0x43,0xeb,0x06,      // INC EBX; JMP start+13
                 0xf4,0xf4,
                 0x41,0xeb,0x01,      // INC ECX; JMP start+13
                 0xf4,
                 0x42,0xf4});         // INC EDX; HLT (diagnostic stop)
    m.until([&]{return m.cpu.pc==start;});
    check(m.cpu.cr0&0x80000000u,"packet branch ran without paging");
    const auto edx=m.reg(2);
    unsigned retired=0, pairs=0;
    do {
        m.tick();
        retired+=m.cpu.retire_count;
        pairs+=m.cpu.retire_count==2;
    } while (!m.cpu.stopped);
    // Both pairs end in a branch, so two double retirements show that the
    // conditional one paired.
    check((split || pairs==2) && retired==5 && m.cpu.stop_reason==1 &&
          m.cpu.pc==start+14 && m.reg(3)==!taken && m.reg(1)==taken && m.reg(2)==edx+1,
          "fast paged branch paired incorrectly or executed a stale fall-through packet");
}

// A load behind a branch that resolves as predicted was sent as it left
// decode, so it completes on the clock after the branch.
void paged_load_behind_branch() {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    constexpr unsigned start=0x3000, passes=6;
    paged_packet_entry(m,start);
    m.put(start,{0xbe,0,0x70,0,0,0xb9,passes,0,0,0,      // MOV ESI,7000h; MOV ECX,passes
                 0x49,0x74,0x05,                          // DEC ECX; JZ done
                 0x8b,0x06,0x43,0xeb,0xf8,                // MOV EAX,[ESI]; INC EBX; JMP loop
                 0xf4});
    m.put_dword(0x7000,0x5a5a1234);
    m.until([&]{return m.cpu.pc==start;});
    std::vector<unsigned> retired_at;
    for (unsigned clock=0;clock<400 && !m.cpu.stopped;++clock) {
        m.tick();
        for (unsigned n=0;n<m.cpu.retire_count;++n) retired_at.push_back(clock);
    }
    check(m.cpu.stopped && m.cpu.stop_reason==1 && retired_at.size()==2+5*(passes-1)+2 &&
          m.reg(0)==0x5a5a1234 && m.reg(3)==passes-1,"loads behind a branch retired the wrong instructions");
    // The fourth pass: its branch, then the load and its neighbour.
    const unsigned branch=2+5*3+1;
    std::cout<<"load behind a branch: "<<retired_at[branch+1]-retired_at[branch]<<" clock(s)\n";
    check(retired_at[branch+1]-retired_at[branch]==1,"a load behind a correctly predicted branch waited for its answer");
}
// Two loads from one line behind such a branch are announced as a pair.
void paged_load_pair_behind_branch() {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    constexpr unsigned start=0x3000, passes=6;
    paged_packet_entry(m,start);
    m.put(start,{0xbe,0,0x70,0,0,0xb9,passes,0,0,0,      // MOV ESI,7000h; MOV ECX,passes
                 0x49,0x74,0x08,                          // DEC ECX; JZ done
                 0x8b,0x06,0x8b,0x56,0x04,0x43,0xeb,0xf5, // MOV EAX,[ESI]; MOV EDX,[ESI+4]; INC EBX; JMP loop
                 0xf4});
    m.put_dword(0x7000,0x5a5a1234);
    m.put_dword(0x7004,0x0badf00d);
    m.until([&]{return m.cpu.pc==start;});
    std::vector<unsigned> retired_at;
    for (unsigned clock=0;clock<400 && !m.cpu.stopped;++clock) {
        m.tick();
        for (unsigned n=0;n<m.cpu.retire_count;++n) retired_at.push_back(clock);
    }
    check(m.cpu.stopped && m.cpu.stop_reason==1 && retired_at.size()==2+6*(passes-1)+2 &&
          m.reg(0)==0x5a5a1234 && m.reg(2)==0x0badf00d && m.reg(3)==passes-1,
          "load pairs behind a branch retired the wrong instructions");
    const unsigned branch=2+6*3+1;
    check(retired_at[branch+1]-retired_at[branch]==1 && retired_at[branch+2]==retired_at[branch+1],
          "two loads from one line behind a correctly predicted branch did not retire together on the clock after it");
}
// A load behind a branch that resolves the other way is never requested:
// the page it names keeps a clear accessed bit.
void paged_load_behind_mispredict(unsigned pad) {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    constexpr unsigned start=0x3000;
    paged_packet_entry(m,start);
    m.put_dword(0xa020,0x8003);                          // linear 8000h: present, never accessed
    std::vector<uint8_t> code={0xbe,0,0x80,0,0,0xbf,0,0x70,0,0}; // MOV ESI,8000h; MOV EDI,7000h
    for (unsigned n=0;n<pad;++n) code.push_back(0x90);
    code.insert(code.end(),{0x8b,0x17,                   // MOV EDX,[EDI]
                            0x85,0xc0,0x74,0x03,         // TEST EAX,EAX; JZ over (taken, predicted not)
                            0x8b,0x1e,0xf4,              // MOV EBX,[ESI]; HLT
                            0x8b,0x0f,0xf4});            // over: MOV ECX,[EDI]; HLT
    std::copy(code.begin(),code.end(),m.ram.begin()+start);
    m.put_dword(0x7000,0x600d600d);
    m.put_dword(0x8000,0xbadbadba);
    for (unsigned clock=0;clock<600 && !m.cpu.stopped;++clock) m.tick();
    check(m.cpu.stopped && m.cpu.stop_reason==1 && m.cpu.pc==start+code.size()-1 && m.reg(1)==0x600d600d &&
          m.reg(2)==0x600d600d && m.reg(3)==0 && m.dword(0xa020)==0x8003,
          "a load behind a mispredicted branch was requested or the taken path was lost");
}

// Whatever a pair behind a mispredicted branch would have moved stays put:
// no register, stack pointer, memory dword or page-table bit changes.
void paged_pair_behind_mispredict(unsigned pad, unsigned kind) {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    constexpr unsigned start=0x3000;
    paged_packet_entry(m,start);
    m.put_dword(0xa020,0x8003);                          // linear 8000h: present, never accessed
    std::vector<uint8_t> code={0xbe,0,0x80,0,0,0xbf,0,0x70,0,0,0xbc,0x10,0x80,0,0, // ESI=8000h EDI=7000h ESP=8010h
                               0xbb,0x11,0,0,0,0xbd,0x22,0,0,0};                   // EBX=11h EBP=22h
    for (unsigned n=0;n<pad;++n) code.push_back(0x90);
    static const std::vector<uint8_t> wrong[]={
        {0x8b,0x1e,0x8b,0x6e,0x04},                      // MOV EBX,[ESI]; MOV EBP,[ESI+4]
        {0x5b,0x5d},                                     // POP EBX; POP EBP
        {0x53,0x55},                                     // PUSH EBX; PUSH EBP
        {0x89,0x1e,0x89,0x6e,0x04},                      // MOV [ESI],EBX; MOV [ESI+4],EBP
        {0x53,0xe8,0,0,0,0}};                            // PUSH EBX; CALL next
    const auto &body=wrong[kind];
    code.insert(code.end(),{0x8b,0x17,0x85,0xc0,0x74,uint8_t(body.size()+1)}); // MOV EDX,[EDI]; TEST EAX,EAX; JZ over
    code.insert(code.end(),body.begin(),body.end());
    code.push_back(0xf4);
    code.insert(code.end(),{0x8b,0x0f,0xf4});            // over: MOV ECX,[EDI]; HLT
    std::copy(code.begin(),code.end(),m.ram.begin()+start);
    m.put_dword(0x7000,0x600d600d);
    for (unsigned at=0x8000;at<0x8020;at+=4) m.put_dword(at,0xbad00000+at);
    for (unsigned clock=0;clock<600 && !m.cpu.stopped;++clock) m.tick();
    bool memory=true;
    for (unsigned at=0x8000;at<0x8020;at+=4) memory=memory && m.dword(at)==0xbad00000+at;
    check(m.cpu.stopped && m.cpu.stop_reason==1 && m.cpu.pc==start+code.size()-1 && m.reg(1)==0x600d600d &&
          m.reg(2)==0x600d600d && m.reg(3)==0x11 && m.reg(5)==0x22 && m.reg(4)==0x8010 && memory &&
          m.dword(0xa020)==0x8003,"a pair behind a mispredicted branch had an effect");
}

// Transfers in flight behind an instruction that faults have no effect: no
// register, stack pointer, memory dword or page-table bit changes, and the
// stop is at the faulting instruction.
void paged_transfers_behind_fault(unsigned pad, unsigned kind) {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,0x66,0xea,0,1,0,0,8,0});
    constexpr unsigned start=0x3000;
    paged_packet_entry(m,start);
    m.put_dword(0xa020,0x8003);                          // linear 8000h: present, never accessed
    std::vector<uint8_t> code={0xbe,0,0x80,0,0,0xbf,0,0x70,0,0,0xbc,0,0x78,0,0, // ESI=8000h EDI=7000h ESP=7800h
                               0xbb,0x11,0,0,0,0xbd,0x22,0,0,0,0xb9,0x33,0,0,0, // EBX=11h EBP=22h ECX=33h
                               0x8b,0x57,0x08,0x8b,0x57,0x0c};                  // MOV EDX,[EDI+8]; MOV EDX,[EDI+12]
    for (unsigned n=0;n<pad;++n) code.push_back(0x90);
    code.insert(code.end(),{0x8b,0x17});                 // MOV EDX,[EDI]
    unsigned fault=code.size();
    switch (kind) {
        case 0: code.insert(code.end(),{0xa1,0,0x40,0,0}); break;           // MOV EAX,[4000h] (absent)
        case 1: code.insert(code.end(),{0xa3,0,0x40,0,0}); break;           // MOV [4000h],EAX
        case 2: code.insert(code.end(),{0x01,0x0d,0,0x40,0,0}); break;      // ADD [4000h],ECX
        default: code.insert(code.end(),{0x45,0x8b,0x05,0,0x40,0,0});       // INC EBP; MOV EAX,[4000h]: V faults
    }
    code.insert(code.end(),{0x8b,0x1e,                   // MOV EBX,[ESI]
                            0x89,0x4f,0x08,              // MOV [EDI+8],ECX
                            0x55,                        // PUSH EBP
                            0x01,0x4f,0x0c,              // ADD [EDI+12],ECX
                            0x8b,0x77,0x04,              // MOV ESI,[EDI+4]
                            0x89,0x0f,0xf4});            // MOV [EDI],ECX; HLT
    std::copy(code.begin(),code.end(),m.ram.begin()+start);
    m.put_dword(0x7000,0x600d600d); m.put_dword(0x7004,0x44444444);
    m.put_dword(0x7008,0x88888888); m.put_dword(0x700c,0xcccccccc);
    m.put_dword(0x77fc,0x57ac57ac); m.put_dword(0x8000,0xbadbadba);
    for (unsigned clock=0;clock<800 && !m.cpu.stopped;++clock) m.tick();
    // The U instruction of a pair whose V faults has retired.
    const unsigned ebp=kind==3 ? 0x23 : 0x22;
    if (kind==3) ++fault;
    check(m.cpu.stopped && m.cpu.stop_reason==2 && m.cpu.pc==start+fault,"an absent page did not stop at its instruction");
    for (unsigned i=0;i<40;++i) m.tick();
    check(m.cpu.stopped && m.cpu.stop_reason==2 && m.cpu.pc==start+fault && m.reg(2)==0x600d600d &&
          m.reg(3)==0x11 && m.reg(5)==ebp && m.reg(1)==0x33 && m.reg(4)==0x7800 && m.reg(6)==0x8000 &&
          m.dword(0x7000)==0x600d600d && m.dword(0x7008)==0x88888888 && m.dword(0x700c)==0xcccccccc &&
          m.dword(0x77fc)==0x57ac57ac && m.dword(0xa020)==0x8003 && m.dword(0xa010)==0,
          "a transfer behind a faulting instruction had an effect");
}

// Several packets behind a branch that resolves the other way, stores and
// a load from an absent page among them, leave nothing behind.
void paged_stores_behind_mispredict(unsigned pad, bool absent) {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,0x66,0xea,0,1,0,0,8,0});
    constexpr unsigned start=0x3000;
    paged_packet_entry(m,start);
    m.put_dword(0xa020,0x8003);                          // linear 8000h: present, never accessed
    std::vector<uint8_t> code={0xbe,0,0x80,0,0,0xbf,0,0x70,0,0,0xbc,0,0x78,0,0, // ESI=8000h EDI=7000h ESP=7800h
                               0xbb,0x11,0,0,0,0xbd,0x22,0,0,0,0xb9,0x33,0,0,0, // EBX=11h EBP=22h ECX=33h
                               0x8b,0x57,0x08};                                 // MOV EDX,[EDI+8]
    for (unsigned n=0;n<pad;++n) code.push_back(0x90);
    std::vector<uint8_t> wrong;
    if (absent) wrong.insert(wrong.end(),{0x8b,0x1d,0,0x40,0,0});  // MOV EBX,[4000h] (absent)
    wrong.insert(wrong.end(),{0x89,0x4f,0x08,            // MOV [EDI+8],ECX
                              0x8b,0x1e,                 // MOV EBX,[ESI]
                              0x55,                      // PUSH EBP
                              0x89,0x4e,0x04,            // MOV [ESI+4],ECX
                              0x41,                      // INC ECX
                              0x89,0x4f,0x0c,            // MOV [EDI+12],ECX
                              0x01,0x4f,0x04,            // ADD [EDI+4],ECX
                              0xf4});
    code.insert(code.end(),{0x8b,0x17,0x85,0xc0,0x74,uint8_t(wrong.size())}); // MOV EDX,[EDI]; TEST EAX,EAX; JZ over
    code.insert(code.end(),wrong.begin(),wrong.end());
    code.insert(code.end(),{0x8b,0x77,0x04,0xf4});       // over: MOV ESI,[EDI+4]; HLT
    std::copy(code.begin(),code.end(),m.ram.begin()+start);
    m.put_dword(0x7000,0x600d600d); m.put_dword(0x7004,0x44444444);
    m.put_dword(0x7008,0x88888888); m.put_dword(0x700c,0xcccccccc);
    m.put_dword(0x77fc,0x57ac57ac); m.put_dword(0x8000,0xbadbadba); m.put_dword(0x8004,0xbadbad04);
    for (unsigned clock=0;clock<800 && !m.cpu.stopped;++clock) m.tick();
    for (unsigned i=0;i<40;++i) m.tick();
    check(m.cpu.stopped && m.cpu.stop_reason==1 && m.cpu.pc==start+code.size()-1 && m.reg(2)==0x600d600d &&
          m.reg(3)==0x11 && m.reg(5)==0x22 && m.reg(1)==0x33 && m.reg(4)==0x7800 && m.reg(6)==0x44444444 &&
          m.dword(0x7004)==0x44444444 && m.dword(0x7008)==0x88888888 && m.dword(0x700c)==0xcccccccc &&
          m.dword(0x77fc)==0x57ac57ac && m.dword(0x8004)==0xbadbad04 && m.dword(0xa020)==0x8003 &&
          m.dword(0xa010)==0,"packets behind a mispredicted branch had an effect");
}

// A load directly behind a store sees it: in the same dword, in another
// dword of its line, through a byte store, and behind a store to a line
// the data cache does not hold.
// The fast engine's entry without paging: flat 32-bit segments and EAX.
void flat_packet_entry(Guest& m, unsigned target, unsigned eax=0) {
    m.put(0x200,{23,0,0,3,0,0});
    m.put(0x308,{0xff,0xff,0,0,0,0x9a,0xcf,0,0xff,0xff,0,0,0,0x92,0xcf,0});
    m.put(0x100,{0xb8,16,0,0,0,0x8e,0xd8,0x8e,0xc0,0x8e,0xd0,
                 0xb8,0,0,0,0,0xe9,0,0,0,0});       // MOV EAX,imm32; JMP target
    m.put_dword(0x10c,eax);
    m.put_dword(0x111,target-0x115);
}
void paged_store_then_load_stream(unsigned pad, bool resident, bool paged=true) {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,0x66,0xea,0,1,0,0,8,0});
    constexpr unsigned start=0x3000;
    if (paged) paged_packet_entry(m,start,0x12345678);
    else flat_packet_entry(m,start,0x12345678);
    std::vector<uint8_t> code={0xbf,0,0x71,0,0,0xbd,0x22,0,0,0};   // EDI=7100h EBP=22h
    if (resident) code.insert(code.end(),{0x8b,0x17});             // MOV EDX,[EDI]
    code.insert(code.end(),{0x89,0x07});                           // MOV [EDI],EAX
    for (unsigned n=0;n<pad;++n) code.push_back(0x90);
    code.insert(code.end(),{0x8b,0x1f,                             // MOV EBX,[EDI]
                            0x8b,0x4f,0x04,                        // MOV ECX,[EDI+4]
                            0x89,0x5f,0x04,                        // MOV [EDI+4],EBX
                            0x8b,0x6f,0x04,                        // MOV EBP,[EDI+4]
                            0xc6,0x47,0x01,0x5a,                   // MOV byte [EDI+1],5Ah
                            0x8b,0x37,                             // MOV ESI,[EDI]
                            0x43,                                  // INC EBX
                            0x89,0x5f,0x08,                        // MOV [EDI+8],EBX
                            0x03,0x5f,0x08,                        // ADD EBX,[EDI+8]
                            0x01,0x5f,0x08,                        // ADD [EDI+8],EBX
                            0x8b,0x47,0x08,                        // MOV EAX,[EDI+8]
                            0xf4});
    std::copy(code.begin(),code.end(),m.ram.begin()+start);
    m.put_dword(0x7100,0xdeadbeef); m.put_dword(0x7104,0x0badf00d); m.put_dword(0x7108,0xfeedface);
    for (unsigned clock=0;clock<800 && !m.cpu.stopped;++clock) m.tick();
    for (unsigned i=0;i<40;++i) m.tick();
    const unsigned b=0x12345679;
    check(m.cpu.stopped && m.cpu.stop_reason==1 && m.cpu.pc==start+code.size()-1 &&
          m.reg(1)==0x0badf00d && m.reg(5)==0x12345678 && m.reg(6)==0x12345a78 && m.reg(3)==2*b &&
          m.reg(0)==3*b && m.dword(0x7100)==0x12345a78 && m.dword(0x7104)==0x12345678 && m.dword(0x7108)==3*b,
          "a load behind a store missed it");
}

// A load whose address register is written behind a store of the same
// dword leaves decode only when that register has left execute, on or after
// the clock the store completes, and still reads what the store wrote: a
// dword store, a byte store into the dword, or an x87 store.
void paged_store_then_delayed_load(unsigned pad, unsigned kind, bool paged) {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,0x66,0xea,0,1,0,0,8,0});
    constexpr unsigned start=0x3000, passes=4;
    if (paged) paged_packet_entry(m,start,0x12345678);
    else flat_packet_entry(m,start,0x12345678);
    std::vector<uint8_t> code={0xdb,0xe3,0xbf,0,0x71,0,0,0x8b,0x17}; // FNINIT; EDI=7100h; MOV EDX,[EDI]
    for (unsigned pass=0;pass<passes;++pass) {
        if (kind==0) code.insert(code.end(),{0x89,0x07});          // MOV [EDI],EAX
        else if (kind==1) code.insert(code.end(),{0x88,0x47,0x01}); // MOV [EDI+1],AL
        else code.insert(code.end(),{0xd9,0xe8,0xd9,0x1f});        // FLD1; FSTP dword [EDI]
        for (unsigned n=0;n<pad;++n) code.push_back(0x90);
        if (pass&1) code.insert(code.end(),{0x8d,0x37,0x8b,0x1e}); // LEA ESI,[EDI]; MOV EBX,[ESI]
        else code.insert(code.end(),{0x8b,0x1f});                  // MOV EBX,[EDI]
        code.insert(code.end(),{0x01,0xd8});                       // ADD EAX,EBX
    }
    code.push_back(0xf4);
    std::copy(code.begin(),code.end(),m.ram.begin()+start);
    m.put_dword(0x7100,0xdeadbeef);
    for (unsigned clock=0;clock<1200 && !m.cpu.stopped;++clock) m.tick();
    for (unsigned i=0;i<40;++i) m.tick();
    uint32_t eax=0x12345678, word=0xdeadbeef;
    for (unsigned pass=0;pass<passes;++pass) {
        word=kind==0 ? eax : kind==1 ? (word&~0xff00u)|((eax&0xff)<<8) : 0x3f800000u;
        eax+=word;
    }
    check(m.cpu.stopped && m.cpu.stop_reason==1 && m.cpu.pc==start+code.size()-1 && m.reg(0)==eax &&
          m.reg(3)==word && m.dword(0x7100)==word,"a load behind a store missed it");
}

// An interrupt arriving while paged loads and stores stream through the
// integer pipes stops at an instruction boundary with every older store
// made and no younger one.
void paged_irq_stream(unsigned wait) {
    Guest m({0xfb,0x90,0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,0x66,0xea,0,1,0,0,8,0});
    constexpr unsigned loop=0x3000;
    // The reset stub here is two bytes longer than paged_packet_entry assumes.
    m.put(0x200,{23,0,0,3,0,0});
    m.put(0x308,{0xff,0xff,0,0,0,0x9a,0xcf,0,0xff,0xff,0,0,0,0x92,0xcf,0});
    m.put(0x100,{0xb8,16,0,0,0,0x8e,0xd8,0x8e,0xc0,0x8e,0xd0,
                 0xb8,0,0x90,0,0,0x0f,0x22,0xd8,0xb8,0x11,0,0x01,0xe0,0x0f,0x22,0xc0,
                 0x31,0xc0,0x31,0xdb,0xe9,0,0,0,0});     // XOR EAX,EAX; XOR EBX,EBX; JMP loop
    m.put_dword(0x120,loop-0x124);
    m.put_dword(0x9000,0xa023); m.put_dword(0xa000,0x63); m.put_dword(0xa00c,0x3063); m.put_dword(0xa01c,0x7063);
    m.put(loop,{0xa1,0,0x70,0,0,0x40,0xa3,0,0x70,0,0,    // MOV EAX,[7000h]; INC EAX; MOV [7000h],EAX
                0x8b,0x15,0x04,0x70,0,0,0x43,            // MOV EDX,[7004h]; INC EBX
                0x89,0x1d,0x08,0x70,0,0,0xeb,0xe6});     // MOV [7008h],EBX; JMP loop
    m.put_dword(0x7004,0x5a5a1234);
    m.until([&]{return m.cpu.pc==loop;});
    unsigned retired=0;
    for (unsigned i=0;i<120+wait;i++) { m.tick(); retired+=m.cpu.retire_count; }
    check(retired>=20 && !m.cpu.stopped,"paged loop did not run before the request");
    m.cpu.manual_intr=1;
    for (unsigned waited=0; !m.cpu.stopped; ++waited) {
        check(waited<64,"continuous paged packet stream starved the interrupt");
        m.tick();
    }
    const unsigned at=m.cpu.pc-loop;
    check(m.cpu.stop_reason==3 && !m.cpu.inta_req && !m.cpu.integer_busy,"interrupt stop is not a boundary");
    for (unsigned i=0;i<40;++i) m.tick();
    const unsigned done=at>=18 ? m.reg(3)-1 : m.reg(3);
    check(m.cpu.stopped && m.cpu.pc==loop+at && (at==0 || at==5 || at==6 || at==11 || at==17 || at==18 || at==24) &&
          m.reg(0)==(at>=6 ? done+1 : done) && m.dword(0x7000)==(at>=11 ? done+1 : done) &&
          m.dword(0x7008)==(at>=24 ? done+1 : done) && (done==0 || m.reg(2)==0x5a5a1234),
          "an interrupt left a paged load/store stream between instructions");
}


// An instruction the scalar sequencer runs for the fast engine: the fast
// engine has the next packet in execute three clocks after it retires and
// the clocks the packet takes to cross the transit stages.
void paged_scalar_excursion() {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    constexpr unsigned start=0x3000, passes=6;
    paged_packet_entry(m,start);
    m.put(start,{0xb9,passes,0,0,0,0xb8,1,0,0,0,         // MOV ECX,passes; MOV EAX,1
                 0x43,0x42,0xd3,0xe0,0x47,0x45,          // INC EBX; INC EDX; SHL EAX,CL; INC EDI; INC EBP
                 0x49,0x75,0xf7,0xf4});                  // DEC ECX; JNZ loop; HLT
    m.until([&]{return m.cpu.pc==start;});
    std::vector<unsigned> retired_at;
    for (unsigned clock=0;clock<600 && !m.cpu.stopped;++clock) {
        m.tick();
        for (unsigned n=0;n<m.cpu.retire_count;++n) retired_at.push_back(clock);
    }
    check(m.cpu.stopped && m.cpu.stop_reason==1 && retired_at.size()==2+7*passes &&
          m.reg(0)==1u<<(6+5+4+3+2+1) && m.reg(3)==passes,"scalar excursions retired the wrong instructions");
    const unsigned shift=2+7*3+2;                        // the fourth pass's SHL
    std::cout<<"scalar excursion: "<<retired_at[shift]-retired_at[shift-1]<<" clock(s) in, "
             <<retired_at[shift+1]-retired_at[shift]<<" out\n";
    // The high-clock profile stages the sequencer's packet and operands.
    check(retired_at[shift]-retired_at[shift-1]==(m.cpu.high_clock ? 4u : 2u),
          "a scalar instruction waited for execute to stand empty or for its packet");
    check(retired_at[shift+1]-retired_at[shift]==(m.cpu.high_clock ? 4u : 3u)+TRANSIT,
          "the fast engine resumed late after a scalar instruction");
}
// A scalar instruction directly behind stores reads what they wrote, and
// one behind a faulting load is not run.
void paged_scalar_behind_memory(unsigned pad) {
    constexpr unsigned start=0x3000;
    {
        Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,0x66,0xea,0,1,0,0,8,0});
        paged_packet_entry(m,start);
        std::vector<uint8_t> code={0xbe,0,0x70,0,0,0xbc,0,0x78,0,0,0xb8,5,0,0,0,0xba,7,0,0,0}; // ESI=7000h ESP=7800h EAX=5 EDX=7
        for (unsigned n=0;n<pad;++n) code.push_back(0x90);
        code.insert(code.end(),{0x89,0x06,0xd1,0x26,             // MOV [ESI],EAX; SHL dword [ESI],1
                                0x8b,0x3e,                       // MOV EDI,[ESI]
                                0x50,0x52,0xd1,0x24,0x24,        // PUSH EAX; PUSH EDX; SHL dword [ESP],1
                                0x5b,0x5d,0xf4});                // POP EBX; POP EBP; HLT
        std::copy(code.begin(),code.end(),m.ram.begin()+start);
        for (unsigned clock=0;clock<800 && !m.cpu.stopped;++clock) m.tick();
        check(m.cpu.stopped && m.cpu.stop_reason==1 && m.cpu.pc==start+code.size()-1 && m.reg(7)==10 &&
              m.reg(3)==14 && m.reg(5)==5 && m.reg(4)==0x7800 && m.dword(0x7000)==10,
              "a scalar instruction behind stores lost them");
    }
    {
        Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,0x66,0xea,0,1,0,0,8,0});
        paged_packet_entry(m,start);
        std::vector<uint8_t> code={0xbb,1,0,0,0,0xb9,4,0,0,0};   // EBX=1 ECX=4
        for (unsigned n=0;n<pad;++n) code.push_back(0x90);
        const unsigned load=code.size()+1;
        code.insert(code.end(),{0x43,0xa1,0,0x40,0,0,            // INC EBX; MOV EAX,[4000h] (absent)
                                0xd3,0xe3,0xf4});                // SHL EBX,CL; HLT
        std::copy(code.begin(),code.end(),m.ram.begin()+start);
        for (unsigned clock=0;clock<800 && !m.cpu.stopped;++clock) m.tick();
        check(m.cpu.stopped && m.cpu.stop_reason==2 && m.cpu.pc==start+load && m.reg(3)==2,
              "a scalar instruction ran behind a faulting load");
    }
    for (unsigned kind=0;kind<4;++kind) {
        const bool indirect=kind&1, undefined=kind&2;
        Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,0x66,0xea,0,1,0,0,8,0});
        paged_packet_entry(m,start);
        std::vector<uint8_t> code={0xbb,1,0,0,0,0xb9,4,0,0,0,0xbe,0,0,0,0}; // EBX=1 ECX=4 ESI=over
        for (unsigned n=0;n<pad;++n) code.push_back(0x90);
        if (indirect) code.insert(code.end(),{0x43,0xff,0xe6});  // INC EBX; JMP ESI
        else code.insert(code.end(),{0x85,0xc0,0x74,0x03});      // TEST EAX,EAX; JZ over (taken, predicted not)
        if (undefined) code.insert(code.end(),{0x0f,0x0b,0xf4}); // UD2; HLT
        else code.insert(code.end(),{0xd3,0xe3,0xf4});           // SHL EBX,CL; HLT
        const unsigned over=start+code.size();
        code[11]=uint8_t(over); code[12]=uint8_t(over>>8);
        code.insert(code.end(),{0xba,1,0,0,0,0xf4});             // over: MOV EDX,1; HLT
        std::copy(code.begin(),code.end(),m.ram.begin()+start);
        for (unsigned clock=0;clock<800 && !m.cpu.stopped;++clock) m.tick();
        check(m.cpu.stopped && m.cpu.stop_reason==1 && m.cpu.pc==start+code.size()-1 &&
              m.reg(3)==(indirect ? 2u : 1u) && m.reg(2)==1,"a scalar instruction ran behind a transfer away from it");
    }
}
// The fast engine stores into the scalar instruction directly behind it.
void paged_store_into_scalar(unsigned pad, bool alias) {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    constexpr unsigned start=0x3000;
    paged_packet_entry(m,start);
    std::vector<uint8_t> code={0xbe,0,0x70,0,0};         // MOV ESI,7000h
    for (unsigned n=0;n<pad;++n) code.push_back(0x90);
    const unsigned field=(alias ? 0x6000 : start)+code.size()+7+2;
    code.insert(code.end(),{0xc6,0x05,uint8_t(field),uint8_t(field>>8),0,0,0x05,   // MOV byte [field],5
                            0xc1,0x26,0x01,0xf4});                                  // SHL dword [ESI],1; HLT
    std::copy(code.begin(),code.end(),m.ram.begin()+start);
    m.put_dword(0x7000,0x100);
    for (unsigned clock=0;clock<600 && !m.cpu.stopped;++clock) m.tick();
    check(m.cpu.stopped && m.cpu.stop_reason==1 && m.cpu.pc==start+code.size()-1 && m.dword(0x7000)==0x2000,
          "the scalar sequencer ran an instruction older than the store into it");
}
// The same stores and reads around read-modify-writes in the pipes. Stores
// patch the immediate of the read-modify-write directly behind them, and a
// read-modify-write patches the one behind it. Warm: an older store has
// written the page the patch goes through, so the patching store has its
// promise and is committed on its first clock in execute; the patched
// instruction is then gap bytes behind it, in the same line or the next two.
// Elsewhere: the store goes to the same offset of another page, and patches nothing.
// Held_at: a DMA read is asked for on that clock, so at some of them the
// committed patch waits in the memory unit with the instruction it patches behind it.
void paged_memory_alu_order(unsigned pad, bool alias, bool rmw_patch, bool warm=false, unsigned gap=0, bool elsewhere=false,
                            unsigned held_at=~0u) {
    constexpr unsigned start=0x3000;
    {
        Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,0x66,0xea,0,1,0,0,8,0});
        paged_packet_entry(m,start);
        std::vector<uint8_t> code={0xbe,0,0x70,0,0,0xbc,0,0x78,0,0,0xb8,5,0,0,0,0xba,7,0,0,0};
        for (unsigned n=0;n<pad;++n) code.push_back(0x90);
        code.insert(code.end(),{0x89,0x06,0x83,0x06,0x01,        // MOV [ESI],EAX; ADD dword [ESI],1
                                0x8b,0x3e,                       // MOV EDI,[ESI]
                                0x50,0x52,0x83,0x04,0x24,0x01,   // PUSH EAX; PUSH EDX; ADD dword [ESP],1
                                0x5b,0x5d,0xf4});                // POP EBX; POP EBP; HLT
        std::copy(code.begin(),code.end(),m.ram.begin()+start);
        for (unsigned clock=0;clock<800 && !m.cpu.stopped;++clock) m.tick();
        for (unsigned n=0;n<40;++n) m.tick();
        check(m.cpu.stopped && m.cpu.stop_reason==1 && m.cpu.pc==start+code.size()-1 && m.reg(7)==6 &&
              m.reg(3)==8 && m.reg(5)==5 && m.reg(4)==0x7800 && m.dword(0x7000)==6,
              "a read-modify-write between stores and reads lost one");
    }
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,0x66,0xea,0,1,0,0,8,0});
    paged_packet_entry(m,start);
    std::vector<uint8_t> code={0xbe,0,0x70,0,0};         // MOV ESI,7000h
    const unsigned page=elsewhere ? 0x7000 : alias ? 0x6000 : start;
    if (warm) code.insert(code.end(),{0xc6,0x05,0x80,uint8_t((page>>8)+0xf),0,0,0x00}); // MOV byte [page+F80h],0
    for (unsigned n=0;n<pad;++n) code.push_back(0x90);
    const unsigned field=page+code.size()+7+gap+2;
    if (rmw_patch) code.insert(code.end(),{0x80,0x05,uint8_t(field),uint8_t(field>>8),0,0,0x04}); // ADD byte [field],4
    else code.insert(code.end(),{0xc6,0x05,uint8_t(field),uint8_t(field>>8),0,0,0x05});          // MOV byte [field],5
    for (unsigned n=0;n<gap;++n) code.push_back(0x90);
    code.insert(code.end(),{0x83,0x06,0x01,0xf4});                                                 // ADD dword [ESI],1; HLT
    std::copy(code.begin(),code.end(),m.ram.begin()+start);
    m.put_dword(0x7000,0x100);
    if (held_at!=~0u) {
        m.until([&]{return m.cpu.pc==start;});
        for (unsigned clock=0;clock<held_at;++clock) m.tick();
        m.cpu.dma_addr=0x7125; m.cpu.dma_write=0; m.cpu.dma_valid=1;
        for (unsigned clock=0;clock<200 && !m.dma_accepted;++clock) m.tick();
        check(m.dma_accepted,"DMA beside a code patch was not answered");
        m.cpu.dma_valid=0;
    }
    for (unsigned clock=0;clock<600 && !m.cpu.stopped;++clock) m.tick();
    for (unsigned n=0;n<40;++n) m.tick();
    check(m.cpu.stopped && m.cpu.stop_reason==1 && m.cpu.pc==start+code.size()-1 &&
          m.dword(0x7000)==(elsewhere ? 0x101u : 0x105u),
          elsewhere ? "a store to the offset of the code in another page changed what ran, or stopped it" :
                      "a read-modify-write ran older than the store into it");
}
// The scalar instruction reloads CR3 after the code page's entry has moved:
// the fast engine resumes in the page the new translation names.
void paged_resume_after_flush(unsigned pad) {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    constexpr unsigned start=0x3000;
    paged_packet_entry(m,start);
    m.put_dword(0xa028,0xa063);                          // the page table at its own address
    std::vector<uint8_t> code;
    for (unsigned n=0;n<pad;++n) code.push_back(0x90);
    code.insert(code.end(),{0xc7,0x05,0x0c,0xa0,0,0,0x63,0xb0,0,0,  // MOV dword [A00Ch],B063h
                            0x0f,0x20,0xd8,0x0f,0x22,0xd8});        // MOV EAX,CR3; MOV CR3,EAX
    const unsigned after=code.size();
    code.insert(code.end(),{0xbb,1,0,0,0,0xf4});         // MOV EBX,1; HLT
    std::copy(code.begin(),code.end(),m.ram.begin()+start);
    const std::vector<uint8_t> moved={0xbb,2,0,0,0,0xf4};
    std::copy(moved.begin(),moved.end(),m.ram.begin()+0xb000+after);
    for (unsigned clock=0;clock<800 && !m.cpu.stopped;++clock) m.tick();
    check(m.cpu.stopped && m.cpu.stop_reason==1 && m.cpu.pc==start+code.size()-1 && m.reg(3)==2,
          "the fast engine resumed in the page an older translation named");
}
// The fast engine resumes after a scalar instruction at each distance below
// a byte-granular-ended code limit; the code room it takes there must let
// the instructions that fit run.
void paged_resume_near_code_limit(unsigned distance) {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    constexpr unsigned limit=0x3fff;
    const unsigned resume=limit-distance, start=resume-12;
    paged_packet_entry(m,start);
    m.put(0x308,{0x03,0x00,0,0,0,0x9a,0xc0,0});              // code limit 3FFFh (4 KiB granular)
    m.put(start,{0xb8,1,0,0,0,0xb9,1,0,0,0,0xd3,0xe0,      // MOV EAX,1; MOV ECX,1; SHL EAX,CL
                 0x42,0xf4});                              // resume: INC EDX; HLT
    m.until([&]{return m.cpu.pc==start;});
    const auto edx=m.reg(2);
    for (unsigned clock=0;clock<600 && !m.cpu.stopped;++clock) m.tick();
    check(m.cpu.stopped && m.cpu.stop_reason==1 && m.cpu.pc==resume+1 && m.reg(0)==2 && m.reg(2)==edx+1,
          "the fast engine resumed with the wrong code room below the limit");
}
// An instruction the fast engine resumes at that crosses the code limit is
// not run.
void paged_resume_across_code_limit(unsigned distance) {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    constexpr unsigned limit=0x3fff;
    const unsigned resume=limit-distance, start=resume-12;
    paged_packet_entry(m,start);
    m.put(0x308,{0x03,0x00,0,0,0,0x9a,0xc0,0});              // code limit 3FFFh (4 KiB granular)
    m.put(start,{0xb8,1,0,0,0,0xb9,1,0,0,0,0xd3,0xe0,      // MOV EAX,1; MOV ECX,1; SHL EAX,CL
                 0xbb,0x44,0x33,0x22,0x11});               // resume: MOV EBX,11223344h, past the limit
    m.until([&]{return m.cpu.pc==start;});
    const auto ebx=m.reg(3);
    for (unsigned clock=0;clock<600 && !m.cpu.stopped;++clock) m.tick();
    check(m.cpu.stopped && m.cpu.stop_reason==3 && m.cpu.pc==resume && m.reg(0)==2 && m.reg(3)==ebx,
          "the fast engine resumed at an instruction that crosses the code limit");
}
// A DMA write changes the instruction the fast engine resumes at after a
// scalar instruction, requested on each clock around the excursion.
void dma_into_resume_head(unsigned at) {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    constexpr unsigned start=0x3000, resume=start+12;
    paged_packet_entry(m,start);
    m.put(start,{0xb8,1,0,0,0,0xb9,1,0,0,0,0xd3,0xe0,      // MOV EAX,1; MOV ECX,1; SHL EAX,CL
                 0xbb,0x11,0x22,0x33,0x44,0xf4});          // resume: MOV EBX,44332211h; HLT
    m.until([&]{return m.cpu.pc==start;});
    const auto ebx=m.reg(3);
    unsigned accepted=~0u, written=~0u;
    for (unsigned clock=0;clock<600 && !m.cpu.stopped;++clock) {
        if (clock==at) { m.cpu.dma_addr=resume+1; m.cpu.dma_wdata=0x55; m.cpu.dma_write=1; m.cpu.dma_valid=1; }
        m.tick();
        if (m.dma_accepted) { m.cpu.dma_valid=0; accepted=clock; }
        if (written==~0u && m.reg(3)!=ebx) written=clock;
    }
    // A write accepted before the instruction leaves decode is what it runs.
    // One accepted while it crosses the transit stages may be: the write
    // comes from outside the CPU, in no order with a packet in flight.
    const unsigned ran=m.reg(3);
    check(m.cpu.stopped && m.cpu.stop_reason==1 && m.cpu.pc==resume+5 &&
          (accepted>=written ? ran==0x44332211u : accepted+TRANSIT<written ? ran==0x44332255u :
           ran==0x44332211u || ran==0x44332255u),
          "the fast engine resumed at an instruction older than a DMA write into it");
}
// The scalar instruction stores into the instruction the fast engine
// resumes at, through its own address or an alias of its page.
void paged_scalar_store_ahead(unsigned pad, bool alias) {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    constexpr unsigned start=0x3000;
    paged_packet_entry(m,start);
    std::vector<uint8_t> code;
    for (unsigned n=0;n<pad;++n) code.push_back(0x90);
    const unsigned field=(alias ? 0x6000 : start)+code.size()+7+1;
    code.insert(code.end(),{0x83,0x05,uint8_t(field),uint8_t(field>>8),0,0,0x01,   // ADD dword [field],1
                            0xbb,0x10,0x32,0x54,0x76,0xf4});                        // MOV EBX,76543210h; HLT
    std::copy(code.begin(),code.end(),m.ram.begin()+start);
    for (unsigned clock=0;clock<600 && !m.cpu.stopped;++clock) m.tick();
    check(m.cpu.stopped && m.cpu.stop_reason==1 && m.cpu.pc==start+code.size()-1 && m.reg(3)==0x76543211,
          "the fast engine resumed at an instruction older than the scalar store into it");
}

void paged_packet_branch_page_end(bool taken) {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    paged_packet_entry(m,0x3ffc,taken);
    m.put(0x3ff8,{0x42,0xf4});         // INC EDX; HLT (diagnostic stop)
    m.put(0x3ffc,{0x85,0xc0,0x75,0xf8}); // TEST EAX,EAX; JNE 3FF8h
    // The following page at 4000h is absent. Only the untaken branch may
    // demand it; a prepared sequential packet cannot raise its fault early.
    m.until([&]{return m.cpu.pc==0x3ffc;});
    const auto edx=m.reg(2);
    unsigned retired=0;
    do {
        m.tick();
        retired+=m.cpu.retire_count;
    } while (!m.cpu.stopped);
    check((taken && retired==3 && m.cpu.pc==0x3ff9 && m.cpu.stop_reason==1 && m.reg(2)==edx+1) ||
          (!taken && retired==2 && m.cpu.pc==0x4000 && m.cpu.stop_reason==2 && m.reg(2)==edx),
          "paged branch speculated across a missing code page or lost its demanded fetch fault");
}

void paged_packet_alias_write(bool split) {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    const unsigned start=split ? 0x3008 : 0x3004;
    const auto patch=start+9; // middle of the following MOV's displacement
    const auto alias=patch+0x3000;
    paged_packet_entry(m,start);
    m.put(start,{0xc6,0x05,uint8_t(alias),uint8_t(alias>>8),0,0,4, // MOV byte [alias],4
                 0x8b,0x1d,0,0x70,0,0, // MOV EBX,[7000h]; changes to 7004h
                 0x41,0xf4}); // INC ECX; HLT (diagnostic stop)
    m.put_dword(0x7000,0xdeadbeef);
    m.put_dword(0x7004,0x12345678);
    m.until([&]{return m.cpu.pc==start;});
    check(m.cpu.cr0&0x80000000u,"packet alias store ran without paging");
    const auto writes=m.writes;
    m.block_writes=true;
    m.until([&]{return m.cpu.av_write && m.cpu.av_wait;});
    // The store may be acknowledged from the write buffer and retire. The
    // instruction it patches waits behind it until the write lands.
    unsigned retired=m.cpu.pc!=start;
    for (unsigned i=0;i<5;++i) {
        m.tick();
        retired+=m.cpu.retire_count;
        check((m.cpu.pc==start || m.cpu.pc==start+7) && retired==(m.cpu.pc!=start) && !m.ram[patch] && !m.reg(3),
              "younger instruction executed while its code patch was still held");
    }
    m.block_writes=false;
    do {
        m.tick();
        retired+=m.cpu.retire_count;
    } while (!m.cpu.stopped);
    check(retired==3 && m.cpu.pc==start+14 && m.cpu.stop_reason==1 &&
          m.ram[patch]==4 && m.writes==writes+1 && m.reg(3)==0x12345678 && m.reg(1)==1,
          "paged alias store did not invalidate the next instruction bytes exactly once");
}

// A store nowhere near the fetched lines retires once the write holding
// register has it. A load of the same bytes still waits for the bus write.
void paged_packet_store_then_load() {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    constexpr unsigned start=0x3000;
    paged_packet_entry(m,start);
    m.put(start,{0xc7,0x05,0x80,0x70,0,0,0x78,0x56,0x34,0x12, // MOV dword [7080h],12345678h
                 0x8b,0x1d,0x80,0x70,0,0,                     // MOV EBX,[7080h]
                 0x41,0xf4});                                 // INC ECX; HLT (diagnostic stop)
    m.put_dword(0x7080,0xdeadbeef);
    m.until([&]{return m.cpu.pc==start;});
    const auto writes=m.writes;
    m.block_writes=true;
    unsigned retired=0;
    do {
        m.tick();
        retired+=m.cpu.retire_count;
    } while (!(m.cpu.av_write && m.cpu.av_wait));
    for (unsigned i=0;i<5;++i) {
        m.tick();
        retired+=m.cpu.retire_count;
        check(m.ram[0x7080]==0xef && !m.reg(3) && !m.reg(1),
              "a load passed the held store it depends on");
    }
    check(retired==1 && m.cpu.pc==start+10,"acknowledged store did not retire while its bus write was held");
    m.block_writes=false;
    do {
        m.tick();
        retired+=m.cpu.retire_count;
    } while (!m.cpu.stopped);
    check(retired==3 && m.cpu.pc==start+17 && m.cpu.stop_reason==1 && m.writes==writes+1 &&
          m.reg(3)==0x12345678 && m.reg(1)==1,"store followed by its load lost the stored value");
}

// A store held on the bus delays a load from its own line only. The
// stores here and below go to a block no load has refilled, so they reach
// the bus with a write-back data cache too (it allocates no line on a
// write miss). The loads are from the last group of a block, whose refill is
// over before the store leaves.
void paged_packet_load_beside_store() {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    constexpr unsigned start=0x3000;
    paged_packet_entry(m,start);
    m.put(start,{0x8b,0x15,0xc0,0x71,0,0,                     // MOV EDX,[71C0h]: warm the other line
                 0x40,0x40,0x40,0x40,                         // INC EAX four times
                 0xc7,0x05,0x80,0x72,0,0,0x78,0x56,0x34,0x12, // MOV dword [7280h],12345678h
                 0x8b,0x1d,0xc4,0x71,0,0,                     // MOV EBX,[71C4h]
                 0x41,0xf4});                                 // INC ECX; HLT (diagnostic stop)
    m.put_dword(0x7280,0xdeadbeef);
    m.put_dword(0x71c0,0x0badf00d);
    m.put_dword(0x71c4,0x600dcafe);
    m.until([&]{return m.cpu.pc==start;});
    const auto writes=m.writes;
    m.block_writes=true;
    m.until([&]{return m.cpu.av_write && m.cpu.av_wait;});
    for (unsigned i=0;i<12;++i) m.tick();
    check(m.cpu.av_write && m.ram[0x7280]==0xef && m.reg(3)==0x600dcafe && m.reg(2)==0x0badf00d,
          "a load from another resident line waited for a held store");
    // The guest may already have stopped with its store still on the bus.
    m.block_writes=false;
    m.until([&]{return bool(m.cpu.stopped);});
    for (unsigned i=0;i<8;++i) m.tick();
    check(m.cpu.stop_reason==1 && m.writes==writes+1 && m.ram[0x7280]==0x78 && m.reg(1)==1,
          "held store was lost behind the load that passed it");
}

// An acknowledged store may reach the bus on any clock of a later load that
// crosses a line. Its completion belongs to no half of that load.
void paged_packet_split_load_behind_store() {
    for (unsigned held=0;held<10;++held) {
        Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
                 0x66,0xea,0,1,0,0,8,0});
        constexpr unsigned start=0x3000;
        paged_packet_entry(m,start);
        m.put(start,{0x8b,0x15,0xce,0x71,0,0,                     // MOV EDX,[71CEh]: an earlier split load
                     0x40,0x40,0x40,0x40,                         // INC EAX four times
                     0xc7,0x05,0x80,0x72,0,0,0x78,0x56,0x34,0x12, // MOV dword [7280h],12345678h
                     0x8b,0x1d,0xde,0x71,0,0,                     // MOV EBX,[71DEh]: crosses a line
                     0x41,0xf4});                                 // INC ECX; HLT (diagnostic stop)
        for (unsigned i=0;i<0x40;++i) m.ram[0x71c0+i]=uint8_t(0xa0+3*i);
        m.until([&]{return m.cpu.pc==start;});
        m.block_writes=true;
        m.until([&]{return m.cpu.av_write && m.cpu.av_wait;});
        for (unsigned i=0;i<held;++i) m.tick();
        m.block_writes=false;
        m.until([&]{return bool(m.cpu.stopped);});
        check(m.cpu.stop_reason==1 && m.reg(2)==m.dword(0x71ce) && m.reg(3)==m.dword(0x71de) &&
              m.dword(0x7280)==0x12345678 && m.reg(1)==1,
              "a store completing during a split load corrupted the load");
    }
}

// A load is sent as its packet leaves decode and answered as the packet
// reaches execute, and its line read answers a second load from another of
// the line's dwords, so loads from one warm line retire two at a time, each
// pair on the clock after the last: the registered link is stages of the
// pipe.
void paged_packet_load_chain() {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    constexpr unsigned start=0x3000;
    paged_packet_entry(m,start);
    m.put(start,{0xbb,0x80,0x70,0,0,                               // MOV EBX,7080h
                 // Three MOV BP, which issue alone: a load whose base is still being written does not pair.
                 0x66,0xbd,0,0,0x66,0xbd,0,0,0x66,0xbd,0,0,
                 0x8b,0x03,0x8b,0x53,0x04,0x8b,0x73,0x08,0x8b,0x7b,0x0c,   // MOV EAX/EDX/ESI/EDI,[EBX+0/4/8/12]
                 0x8b,0x7b,0x0c,0x8b,0x73,0x08,0x8b,0x53,0x04,0x8b,0x03,   // and again, in reverse
                 0x8b,0x03,0x8b,0x53,0x04,0x8b,0x73,0x08,0x8b,0x7b,0x0c,   // and forward
                 0xf4});                                           // HLT (diagnostic stop)
    const unsigned value[4]={0x11223344,0x55667788,0x99aabbcc,0xddeeff01};
    for (unsigned i=0;i<4;++i) m.put_dword(0x7080+4*i,value[i]);
    m.until([&]{return m.cpu.pc==start;});
    std::vector<unsigned> retired_at;
    for (unsigned clock=0;clock<400 && !m.cpu.stopped;++clock) {
        m.tick();
        for (unsigned n=0;n<m.cpu.retire_count;++n) retired_at.push_back(clock);
    }
    check(m.cpu.stopped && m.cpu.stop_reason==1 && retired_at.size()==16 && m.reg(0)==value[0] &&
          m.reg(2)==value[1] && m.reg(6)==value[2] && m.reg(7)==value[3],"chained loads returned the wrong values");
    retired_at.erase(retired_at.begin(),retired_at.begin()+3);
    // The first pair finds its line absent: the refill answers only its first load.
    check(retired_at[2]>retired_at[1],"a refill answered both loads of a pair");
    check(retired_at[4]==retired_at[3] && retired_at[6]==retired_at[5] && retired_at[8]==retired_at[7] &&
          retired_at[10]==retired_at[9] && retired_at[12]==retired_at[11],
          "warm loads from one line did not retire in pairs");
    // The loads sent while the refill was awaited found no line and are
    // requested again in execute. Those sent after it are answered on arrival.
    check(retired_at[9]-retired_at[7]==1 && retired_at[11]-retired_at[9]==1,"warm pairs of loads did not retire on successive clocks");
}

// Two PUSHes into one line are one write of both dwords, acknowledged
// together, and the POPs that read them back are a pair of loads.
void paged_packet_push_pairs() {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    constexpr unsigned start=0x3000;
    paged_packet_entry(m,start);
    m.put(start,{0xbc,0x90,0x70,0,0, 0x90,                         // MOV ESP,7090h; NOP
                 0x68,1,1,1,1, 0x68,2,2,2,2, 0x68,3,3,3,3, 0x68,4,4,4,4,   // PUSH four dwords
                 0x58,0x5a,0x5e,0x5f,                              // POP EAX, EDX, ESI, EDI
                 0xf4});                                           // HLT (diagnostic stop)
    m.until([&]{return m.cpu.pc==start;});
    std::vector<unsigned> retired_at;
    for (unsigned clock=0;clock<400 && !m.cpu.stopped;++clock) {
        m.tick();
        for (unsigned n=0;n<m.cpu.retire_count;++n) retired_at.push_back(clock);
    }
    check(m.cpu.stopped && m.cpu.stop_reason==1 && retired_at.size()==10 && m.reg(4)==0x7090 &&
          m.dword(0x708c)==0x01010101 && m.dword(0x7088)==0x02020202 && m.dword(0x7084)==0x03030303 &&
          m.dword(0x7080)==0x04040404 && m.reg(0)==0x04040404 && m.reg(2)==0x03030303 &&
          m.reg(6)==0x02020202 && m.reg(7)==0x01010101,"paired PUSHes and POPs moved the wrong values");
    // The second pair of PUSHes waits for the write holding register, and the
    // first pair of POPs reads the line it holds, so that pair is answered singly.
    check(retired_at[3]==retired_at[2] && retired_at[5]==retired_at[4],"PUSHes into one line did not retire in pairs");
    check(retired_at[7]>retired_at[6] && retired_at[9]==retired_at[8],"POPs from one line did not retire as expected");
}

// The write buffer holds four stores, counting the one on the bus (the P5
// has two; faster than P5 is allowed), and a store to the line of the
// youngest waiting store merges into it: while the first is held there,
// the next four are acknowledged, one of them merged, and the sixth waits.
// They reach DDR in program order, the merged pair as one write.
void paged_packet_buffered_and_combined_stores() {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    constexpr unsigned start=0x3000;
    paged_packet_entry(m,start);
    m.put(start,{0xc7,0x05,0x80,0x70,0,0,1,0,0,0,              // MOV dword [7080h],1
                 0xc7,0x05,0x00,0x71,0,0,2,0,0,0,              // MOV dword [7100h],2
                 0xc7,0x05,0x04,0x71,0,0,3,0,0,0,              // MOV dword [7104h],3: merges
                 0xc7,0x05,0x80,0x71,0,0,4,0,0,0,              // MOV dword [7180h],4
                 0xc7,0x05,0x00,0x72,0,0,5,0,0,0,              // MOV dword [7200h],5
                 0xc7,0x05,0x80,0x72,0,0,6,0,0,0,              // MOV dword [7280h],6: waits
                 0x41,0xf4});                                  // INC ECX; HLT (diagnostic stop)
    m.until([&]{return m.cpu.pc==start;});
    const auto events=m.bus.size();
    m.block_writes=true;
    unsigned retired=0;
    do {
        m.tick();
        retired+=m.cpu.retire_count;
    } while (!(m.cpu.av_write && m.cpu.av_wait));
    for (unsigned i=0;i<24;++i) {
        m.tick();
        retired+=m.cpu.retire_count;
    }
    check(retired==5 && m.cpu.pc==start+50,"the write buffer did not hold exactly four stores and one merge");
    m.block_writes=false;
    m.until([&]{return bool(m.cpu.stopped);});
    for (unsigned i=0;i<30;++i) m.tick();   // the guest stops with stores still buffered
    std::vector<unsigned> order;
    for (auto e=m.bus.begin()+events; e!=m.bus.end(); ++e) if (e->write) order.push_back(e->address);
    check(order==std::vector<unsigned>{0x7080,0x7100,0x7180,0x7200,0x7280} && m.dword(0x7080)==1 &&
          m.dword(0x7100)==2 && m.dword(0x7104)==3 && m.dword(0x7180)==4 && m.dword(0x7200)==5 &&
          m.dword(0x7280)==6 && m.reg(1)==1,"buffered stores left out of order, unmerged or lost");
}

// Stores are acknowledged while a refill is still filling its group, and
// reach DDR after it. A load that misses afterwards reads DDR only after
// them: no read passes a buffered write.
void paged_packet_stores_beside_refill() {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    constexpr unsigned start=0x3000;
    paged_packet_entry(m,start);
    m.put(start,{0x8b,0x1d,0x00,0x74,0,0,                     // MOV EBX,[7400h]: refills its group
                 0x89,0x1d,0x80,0x70,0,0,                     // MOV [7080h],EBX
                 0x89,0x1d,0x00,0x71,0,0,                     // MOV [7100h],EBX
                 0x8b,0x0d,0x00,0x78,0,0,                     // MOV ECX,[7800h]: another group
                 0x42,0xf4});                                 // INC EDX; HLT (diagnostic stop)
    m.put_dword(0x7400,0x5eed1234);
    m.put_dword(0x7800,0x0ddba11);
    m.until([&]{return m.cpu.pc==start;});
    m.free_bus=true;
    m.beat_gap=2;           // a group that outlasts both stores' transfers through the link
    const auto events=m.bus.size();
    std::vector<unsigned> retired_at;
    unsigned group_end=0;   // the last beat of the 7400h refill
    const auto group_read=[&]{
        return std::find_if(m.bus.begin()+events,m.bus.end(),[](const Guest::BusEvent& e){return e.address==0x7400;});
    };
    while (!m.cpu.stopped) {
        m.tick();
        for (unsigned n=0;n<m.cpu.retire_count;++n) retired_at.push_back(m.clocks);
        if (!group_end && group_read()!=m.bus.end() && m.last_beat>group_read()->clock) group_end=m.last_beat;
    }
    for (unsigned i=0;i<20;++i) m.tick();   // the guest stops with stores still buffered
    std::vector<std::pair<bool,unsigned>> order;
    for (auto e=m.bus.begin()+events; e!=m.bus.end(); ++e)
        if (e->address>=0x7000) order.push_back({e->write,e->address});   // leave out code fetches
    check(order==std::vector<std::pair<bool,unsigned>>{{false,0x7400},{true,0x7080},{true,0x7100},{false,0x7800}},
          "a read passed a buffered store or the stores passed the refill before them");
    // Both stores retired while the 7400h group was still filling.
    std::cout<<"stores beside a refill: retired "<<group_end-retired_at[1]<<" and "<<group_end-retired_at[2]<<" clocks before its last beat\n";
    check(retired_at.size()==5 && group_end && retired_at[2]<group_end,
          "stores waited for the refill before them to finish");
    check(m.dword(0x7080)==0x5eed1234 && m.dword(0x7100)==0x5eed1234 && m.reg(1)==0x0ddba11 && m.reg(3)==0x5eed1234,
          "stores beside a refill moved the wrong values");
}

// A load from a resident line waits for a store to that line even when the
// store is still behind another in the write buffer.
void paged_packet_load_behind_buffered_store() {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    constexpr unsigned start=0x3000;
    paged_packet_entry(m,start);
    m.put(start,{0x8b,0x15,0x00,0x71,0,0,                     // MOV EDX,[7100h]: warm its line
                 0x40,0x40,0x40,0x40,                         // INC EAX four times
                 0xc7,0x05,0x80,0x70,0,0,1,0,0,0,             // MOV dword [7080h],1
                 0xc7,0x05,0x00,0x71,0,0,2,0,0,0,             // MOV dword [7100h],2
                 0x8b,0x1d,0x00,0x71,0,0,                     // MOV EBX,[7100h]
                 0x41,0xf4});                                 // INC ECX; HLT (diagnostic stop)
    m.put_dword(0x7100,0xdeadbeef);
    m.until([&]{return m.cpu.pc==start;});
    m.block_writes=true;
    m.until([&]{return m.cpu.av_write && m.cpu.av_wait;});
    for (unsigned i=0;i<12;++i) {
        m.tick();
        check(m.reg(2)==0xdeadbeef && !m.reg(3) && !m.reg(1),"a load read a line whose buffered store was still waiting");
    }
    m.block_writes=false;
    m.until([&]{return bool(m.cpu.stopped);});
    for (unsigned i=0;i<20;++i) m.tick();   // the guest stops with stores still buffered
    check(m.cpu.stop_reason==1 && m.reg(3)==2 && m.reg(1)==1 && m.dword(0x7100)==2,
          "a load behind a buffered store lost the stored value");
}

// A load from another dword of a line with a buffered store reads it at
// once; a load straddling into the stored dword, or the second load of a
// pair that is that dword, waits for the store and reads its value.
void paged_packet_load_beside_buffered_store(bool pair) {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    constexpr unsigned start=0x3000;
    paged_packet_entry(m,start);
    std::vector<uint8_t> code{0x8b,0x15,0x00,0x71,0,0,                 // MOV EDX,[7100h]: warm its line
                              0x40,0x40,0x40,0x40,                     // INC EAX four times
                              0xc7,0x05,0x80,0x70,0,0,1,0,0,0,         // MOV dword [7080h],1
                              0xc7,0x05,0x00,0x71,0,0,2,0,0,0,         // MOV dword [7100h],2
                              0x8b,0x35,0x08,0x71,0,0};                // MOV ESI,[7108h]
    if (pair) code.insert(code.end(),{0x8b,0x1d,0x00,0x71,0,0});       // MOV EBX,[7100h]: its pair
    else code.insert(code.end(),{0x8b,0x1d,0x01,0x71,0,0});            // MOV EBX,[7101h]: straddles
    code.insert(code.end(),{0x41,0xf4});                               // INC ECX; HLT (diagnostic stop)
    for (unsigned i=0;i<code.size();++i) m.ram[start+i]=code[i];
    m.put_dword(0x7100,0xdeadbeef);
    m.put_dword(0x7104,0x55667788);
    m.put_dword(0x7108,0x12345678);
    m.until([&]{return m.cpu.pc==start;});
    m.block_writes=true;
    m.until([&]{return m.cpu.av_write && m.cpu.av_wait;});
    for (unsigned i=0;i<12;++i) {
        m.tick();
        check(!m.reg(3) && !m.reg(1),"a load read a dword whose buffered store was still waiting");
    }
    // A pair whose second load waits may answer its first alone.
    check(pair || m.reg(6)==0x12345678,"a load from another dword waited for a buffered store");
    m.block_writes=false;
    m.until([&]{return bool(m.cpu.stopped);});
    for (unsigned i=0;i<20;++i) m.tick();   // the guest stops with stores still buffered
    check(m.cpu.stop_reason==1 && m.reg(6)==0x12345678 && m.reg(3)==(pair ? 2u : 0x88000000u) && m.reg(1)==1,
          "a load beside a buffered store read the wrong value");
}

// A code patch acknowledged behind a store held on the bus: a jump to the
// patched line must wait for it, as for a patch on the bus itself.
void paged_packet_patch_behind_held_store() {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    constexpr unsigned entry=0x3010, patcher=0x3014, first=0x3030, target=0x3800;
    paged_packet_entry(m,entry);
    m.put(entry,{0x85,0xdb,0x74,0x1c,                   // TEST EBX,EBX; JE first
                 0xc7,0x05,0x80,0x70,0,0,0,0,0,0,       // MOV dword [7080h],0
                 0xc6,0x05,0x00,0x68,0,0,0x41,          // MOV byte [6800h],41h: the alias of target
                 0xe9,0xd6,0x07,0,0});                  // JMP target
    m.put(first,{0xc6,0x05,0xf0,0x6f,0,0,0,             // MOV byte [6FF0h],0: translate the alias page
                 0xe9,0xc4,0x07,0,0});                  // JMP target
    m.put(target,{0x43,0x85,0xc9,0x75,0x05,             // INC EBX (patched to INC ECX); TEST ECX,ECX; JNE done
                  0xe9,0x06,0xf8,0xff,0xff,             // JMP entry
                  0xf4});                               // done: HLT (diagnostic stop)
    m.until([&]{return m.cpu.pc==patcher;});
    check((m.cpu.cr0&0x80000000u) && m.reg(3)==1 && !m.reg(1),"patch target did not run once before its patch");
    for (unsigned i=0;i<12;++i) m.tick();   // the first pass's store leaves the buffer
    const auto events=m.bus.size();
    m.block_writes=true;
    m.until([&]{return m.cpu.av_write && m.cpu.av_wait;});
    for (unsigned i=0;i<12;++i) {
        m.tick();
        check(m.ram[target]==0x43 && m.reg(3)==1 && !m.reg(1),
              "stale branch-target bytes executed while their patch waited behind a held store");
    }
    m.block_writes=false;
    m.until([&]{return bool(m.cpu.stopped);});
    for (unsigned i=0;i<20;++i) m.tick();   // the guest stops with stores still buffered
    const auto patches=std::count_if(m.bus.begin()+events,m.bus.end(),
                                     [&](const Guest::BusEvent& e){return e.write && e.address==target;});
    check(m.cpu.pc==target+10 && m.cpu.stop_reason==1 && m.ram[target]==0x41 && patches==1 &&
          m.reg(3)==1 && m.reg(1)==1,"patch behind a held store did not execute its new bytes exactly once");
}

// A warm reset waits for the write buffer: the memory unit resets only when
// idle, so stores acknowledged before the reset still reach DDR.
void paged_packet_reset_drains_buffer() {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    constexpr unsigned start=0x3000;
    paged_packet_entry(m,start);
    m.put(start,{0xc7,0x05,0x80,0x70,0,0,1,0,0,0,              // MOV dword [7080h],1
                 0xc7,0x05,0x00,0x71,0,0,2,0,0,0,              // MOV dword [7100h],2
                 0xeb,0xfe});                                  // JMP $
    m.until([&]{return m.cpu.pc==start;});
    m.block_writes=true;
    m.until([&]{return m.cpu.av_write && m.cpu.av_wait;});
    for (unsigned i=0;i<12;++i) m.tick();
    check(m.cpu.pc==start+20,"both stores were not acknowledged before the reset");
    m.cpu.cpu_reset=1;
    for (unsigned i=0;i<6;++i) m.tick();
    m.block_writes=false;
    for (unsigned i=0;i<20;++i) m.tick();
    m.cpu.cpu_reset=0;
    check(m.dword(0x7080)==1 && m.dword(0x7100)==2,"a warm reset discarded buffered stores");
}

// A store from the first line of a code group still streaming in, through
// an alias, into a later line of that group: the patched line runs its new
// bytes exactly once.
void paged_packet_patch_streaming_group() {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    constexpr unsigned entry=0x3010, group=0x3800, patched=0x3830;
    paged_packet_entry(m,entry);
    m.put(entry,{0xe9,0xeb,0x07,0,0});                      // JMP 3800h: a cold group
    m.put(group,{0xc6,0x05,0x30,0x68,0,0,0x41});            // MOV byte [6830h],41h: the alias of 3830h
    for (unsigned a=group+7; a<patched; ++a) m.ram[a]=0x90; // NOP up to the patched line
    m.put(patched,{0x43,0xf4});                             // INC EBX (patched to INC ECX); HLT
    m.until([&]{return m.cpu.pc==entry;});
    const auto ebx=m.reg(3), ecx=m.reg(1);
    m.until([&]{return bool(m.cpu.stopped);});
    for (unsigned i=0;i<20;++i) m.tick();
    check(m.cpu.pc==patched+1 && m.cpu.stop_reason==1 && m.ram[patched]==0x41 && m.reg(1)==ecx+1 && m.reg(3)==ebx,
          "a line of a streaming code group ran stale bytes after a store into it");
}

// U stores into the V it would pair with: V runs the byte the store wrote,
// once. The engine cut its next head after V, and cuts it again at V.
// Elsewhere: the same store misses the code, and the two retire as a pair.
// Push: U is a PUSH whose dword lands on V and the bytes after it.
// Alias (paged): the store goes through the writable linear alias of the
// code page, so only the page offsets match.
void packet_patch_own_pair(bool paged, unsigned kind) {
    enum { store, elsewhere, push, alias };
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    constexpr unsigned start=0x3010, pushed=0x9090f441;  // INC ECX; HLT
    const unsigned v=kind==push ? start+6 : start+7, at=kind==elsewhere ? 0x7000 : kind==alias ? v+0x3000 : v;
    if (paged) paged_packet_entry(m,start,pushed); else flat_packet_entry(m,start,pushed);
    if (kind==push)
        m.put(start,{0xbc,uint8_t(v+4),uint8_t((v+4)>>8),0,0,       // MOV ESP,V+4
                     0x50,                                          // PUSH EAX
                     0x43,0xf4,0x90,0x90});                         // V: INC EBX; HLT
    else
        m.put(start,{0xc6,0x05,uint8_t(at),uint8_t(at>>8),0,0,0x41, // MOV byte [V],41h
                     0x43,                                          // V: INC EBX, patched to INC ECX
                     0xf4});                                        // HLT (diagnostic stop)
    m.until([&]{return m.cpu.pc==start;});
    check(bool(m.cpu.cr0&0x80000000u)==paged,"own-pair patch ran in the wrong mode");
    const auto ebx=m.reg(3), ecx=m.reg(1), splits=m.cpu.split_pairs;
    bool pair=false;
    while (!m.cpu.stopped) {
        m.tick();
        pair|=m.cpu.retire_count==2;
    }
    for (unsigned i=0;i<20;++i) m.tick();
    const bool patched=kind!=elsewhere;
    check(m.cpu.pc==v+1 && m.cpu.stop_reason==1 && m.ram[v]==(patched ? 0x41 : 0x43) &&
          m.reg(1)==ecx+patched && m.reg(3)==ebx+!patched,
          "a store into the V of its own pair did not run V's new byte exactly once");
    check(pair==!patched && m.cpu.split_pairs-splits==patched,
          "the store and V did not pair, or split, as the case requires");
}

// ISA DMA meets a store waiting in the write buffer behind a held one: a
// DMA read returns the stored byte, and a DMA write lands after the store.
void paged_packet_dma_behind_buffered_store(bool dma_write) {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    constexpr unsigned start=0x3000;
    paged_packet_entry(m,start);
    m.put(start,{0x8b,0x15,0x00,0x71,0,0,                     // MOV EDX,[7100h]: warm its line
                 0xc7,0x05,0x80,0x70,0,0,1,0,0,0,             // MOV dword [7080h],1
                 0xc7,0x05,0x00,0x71,0,0,0x22,0,0,0,          // MOV dword [7100h],22h
                 0xeb,0xfe});                                 // JMP $
    m.ram[0x7100]=0x11;
    m.until([&]{return m.cpu.pc==start;});
    m.until([&]{return m.cpu.pc==start+6;});
    m.block_writes=true;
    m.until([&]{return m.cpu.av_write && m.cpu.av_wait;});
    for (unsigned i=0;i<12;++i) m.tick();
    check(m.cpu.pc==start+26,"both stores were not acknowledged");
    m.cpu.dma_addr=0x7100; m.cpu.dma_write=dma_write; m.cpu.dma_wdata=0x33; m.cpu.dma_valid=1;
    for (unsigned i=0;i<12;++i) {
        m.tick();
        check(!m.dma_accepted,"DMA passed a store still in the write buffer");
    }
    m.block_writes=false;
    m.until([&]{return m.dma_accepted;});
    m.cpu.dma_valid=0;
    for (unsigned i=0;i<20;++i) m.tick();
    check(dma_write ? m.ram[0x7100]==0x33 && m.dword(0x7080)==1 : m.dma_data==0x22 && m.ram[0x7100]==0x22,
          "DMA and a buffered store to the same byte left the wrong value");
}

// Flat paged protected mode for the string tests: identity pages except an
// absent page 4, an IRQ gate that counts in EBX, and a #PF handler that maps
// 4000h to 8000h. Selector 18h is a data segment based at 1000h.
constexpr unsigned string_src=0x10000, string_dst=0x12000;
void string_entry(Guest& m, unsigned start) {
    m.put(0x200,{31,0,0,5,0,0});
    m.put(0x508,{0xff,0xff,0,0,0,0x9a,0xcf,0,0xff,0xff,0,0,0,0x92,0xcf,0,
                 0xff,0xff,0,0x10,0,0x92,0xcf,0});
    m.put(0x210,{0xff,0x07,0,6,0,0});
    m.put(0x640,{0x80,4,8,0,0,0x8e,0,0});
    m.put(0x670,{0,4,8,0,0,0x8e,0,0});
    m.put(0x400,{0xc7,0x05,0x10,0xa0,0,0,0x03,0x80,0,0,0x83,0xc4,0x04,0xcf});
    m.put(0x480,{0x43,0xcf});
    m.put(0x100,{0xb8,16,0,0,0,0x8e,0xd8,0x8e,0xc0,0x8e,0xd0,
                 0xbc,0,0x70,0,0,0x0f,0x01,0x1d,0x10,0x02,0,0,
                 0xb8,0,0x90,0,0,0x0f,0x22,0xd8,
                 0xb8,0x11,0,0x01,0xe0,0x0f,0x22,0xc0,0xe9,0,0,0,0});
    m.put_dword(0x128,start-0x12c);
    m.put_dword(0x9000,0xa003);
    for (unsigned page=0; page<0x30; ++page) if (page!=4) m.put_dword(0xa000+4*page,(page<<12)|3);
    for (unsigned page=0xa0; page<0xb0; ++page) m.put_dword(0xa000+4*page,(page<<12)|3);
}
std::vector<uint8_t> string_setup(unsigned src, unsigned dst, unsigned count) {
    std::vector<uint8_t> code={0xbe,0,0,0,0,0xbf,0,0,0,0,0xb9,0,0,0,0};
    for (unsigned i=0;i<4;++i) {
        code[1+i]=src>>(8*i); code[6+i]=dst>>(8*i); code[11+i]=count>>(8*i);
    }
    return code;
}
void put_code(Guest& m, unsigned address, const std::vector<uint8_t>& code) {
    std::copy(code.begin(),code.end(),m.ram.begin()+address);
}
// What the instruction does to memory, one dword at a time in address order.
// Clocks each instruction of a warm loop body takes to retire after its
// predecessor, in flat paged mode with every x87 exception masked and no
// bus backpressure. The operands are 1.5f, 2.25f and the double 3.125 at
// 7080h; results go to 7090h and up.
struct X87Step { std::vector<uint8_t> code; unsigned clocks; const char *name; };
struct X87Run { std::vector<unsigned> clocks; std::array<unsigned,13> stored; unsigned eax; };
X87Run x87_run(const std::vector<X87Step>& body, unsigned operands=0x7080, void (*setup)(Guest&)=nullptr) {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    constexpr unsigned start=0x3000;
    paged_packet_entry(m,start);
    std::vector<uint8_t> code{0xdb,0xe3,0xbb,uint8_t(operands),uint8_t(operands>>8),0,0,0xb9,3,0,0,0}; // FNINIT; MOV EBX,operands; MOV ECX,3
    const unsigned top=code.size();
    for (auto& step : body) code.insert(code.end(),step.code.begin(),step.code.end());
    code.push_back(0x49);                                       // DEC ECX
    code.push_back(0x75); code.push_back(uint8_t(top-(code.size()+1))); // JNZ top
    code.push_back(0xf4);
    check(code.size()<=0x80,"x87 timing loop does not fit");
    put_code(m,start,code);
    const float a=1.5f, b=2.25f; const double c=3.125;
    uint32_t bits; uint64_t wide;
    memcpy(&bits,&a,4); m.put_dword(operands,bits);
    memcpy(&bits,&b,4); m.put_dword(operands+4,bits);
    memcpy(&wide,&c,8); m.put_dword(operands+8,uint32_t(wide)); m.put_dword(operands+12,uint32_t(wide>>32));
    if (setup) setup(m);
    m.until([&]{return m.cpu.pc==start;});
    m.free_bus=true;
    std::vector<unsigned> retired_at;
    for (unsigned clock=0;clock<2000 && !m.cpu.stopped;++clock) {
        m.tick();
        for (unsigned n=0;n<m.cpu.retire_count;++n) retired_at.push_back(clock);
    }
    const unsigned per_pass=body.size()+2;
    if (!(m.cpu.stopped && m.cpu.stop_reason==1 && retired_at.size()==3+3*per_pass))
        std::cerr<<"x87 timing loop stopped at "<<std::hex<<m.cpu.pc<<std::dec<<" for reason "<<int(m.cpu.stop_reason)
                 <<" after "<<retired_at.size()<<" of "<<3+3*per_pass<<" instructions\n";
    check(m.cpu.stopped && m.cpu.stop_reason==1 && retired_at.size()==3+3*per_pass,"x87 timing loop did not complete");
    for (unsigned n=0;n<40;++n) m.tick();                      // let the last store reach the bus
    X87Run run;
    // The last pass runs from resident lines with a trained branch.
    const unsigned first=3+2*per_pass;
    for (unsigned n=0;n<body.size();++n) run.clocks.push_back(retired_at[first+n]-retired_at[first+n-1]);
    for (unsigned n=0;n<run.stored.size();++n) run.stored[n]=m.dword(operands+16+4*n);
    run.eax=m.reg(0);
    return run;
}
unsigned float_bits(float value) { uint32_t bits; memcpy(&bits,&value,4); return bits; }
void x87_instruction_clocks() {
    const std::vector<X87Step> body{
        // A memory operand costs the two clocks of the engine's registered
        // link to the memory unit. Loads that follow one another in the
        // queue are sent on the early port as they leave the head, so each
        // after the first takes a clock, a qword included. A dword store to
        // a page already promised is announced and committed, two clocks.
        {{0xd9,0x03},5,"FLD m32 after a branch"}, {{0xd8,0x4b,0x04},1,"FMUL m32"},
        {{0xdc,0x43,0x08},3,"FADD m64 of a product"}, {{0xd9,0x5b,0x10},4,"FSTP m32 of a sum"},
        {{0xd9,0x03},5,"FLD m32"}, {{0xd9,0x43,0x04},3,"FLD m32"}, {{0xd9,0xc9},0,"FXCH paired behind FLD"},
        {{0xdd,0x5b,0x18},11,"FSTP m64"}, {{0xd9,0x5b,0x14},2,"FSTP m32"},
        {{0xd9,0x03},5,"FLD m32"}, {{0xd9,0xc0},1,"FLD ST0"}, {{0xdd,0xd9},1,"FSTP ST1"},
        {{0xd8,0x0b},3,"FMUL m32"}, {{0xdf,0xe0},3,"FNSTSW AX after a multiply"},
        {{0xd8,0x5b,0x04},5,"FCOMP m32"}, {{0xdf,0xe0},3,"FNSTSW AX after a compare"},
        {{0xd9,0x03},5,"FLD m32"}, {{0xd8,0x4b,0x04},1,"FMUL m32"}, {{0xd8,0x03},3,"FADD m32 of a product"},
        {{0xd9,0x5b,0x10},4,"FSTP m32 of a sum"}};
    const auto run=x87_run(body);
    const double stored=1.5; uint64_t wide; memcpy(&wide,&stored,8);
    check(run.stored[0]==float_bits(4.875f) && run.stored[1]==float_bits(2.25f) &&
          run.stored[2]==uint32_t(wide) && run.stored[3]==uint32_t(wide>>32) && (run.eax&0xffff)==0x4000,
          "x87 timing loop computed the wrong values");
    bool exact=true;
    for (unsigned n=0;n<body.size();++n) if (run.clocks[n]!=body[n].clocks) {
        std::cerr<<"x87 clocks: "<<body[n].name<<" (step "<<n<<") took "<<run.clocks[n]<<", expected "<<body[n].clocks<<"\n";
        exact=false;
    }
    check(exact,"warm x87 instructions did not take their pinned clocks");
}
// A dword load of the dword the youngest store wrote whole takes the
// stored value as it enters the queue. A byte store, or a store elsewhere,
// leaves the load to read memory.
void x87_store_forwarding() {
    constexpr unsigned any=~0u;
    const std::vector<X87Step> body{
        {{0xc7,0x43,0x20,0x00,0x00,0x40,0x40},any,"MOV [EBX+20],3.0"}, {{0xd9,0x43,0x20},any,"FLD m32 just stored"},
        {{0xc7,0x43,0x28,0x07,0x00,0x00,0x00},any,"MOV [EBX+28],7"}, {{0xdb,0x43,0x28},any,"FILD m32 just stored"},
        {{0xde,0xc1},any,"FADDP"},
        {{0xd9,0x53,0x2c},any,"FST m32"}, {{0xd9,0x43,0x2c},any,"FLD m32 just stored by FST"},
        {{0xde,0xc1},any,"FADDP"},
        {{0xc7,0x43,0x30,0x04,0x03,0x02,0x01},any,"MOV [EBX+30],1020304h"}, {{0xc6,0x43,0x30,0x10},any,"MOV byte [EBX+30],10h"},
        {{0xdb,0x43,0x30},any,"FILD m32 after a byte store"}, {{0xdb,0x5b,0x34},any,"FISTP m32"},
        {{0xc7,0x43,0x38,0x00,0x00,0x80,0x3f},any,"MOV [EBX+38],1.0"}, {{0xc7,0x43,0x3c,0,0,0,0},any,"MOV [EBX+3C],0"},
        {{0xd9,0x43,0x38},any,"FLD m32 behind a store elsewhere"}, {{0xde,0xc1},any,"FADDP"},
        {{0xd9,0x5b,0x10},any,"FSTP m32"},
        {{0xc7,0x05,0x40,0x80,0,0,0x56,0x04,0,0},any,"MOV [8040h],456h (ROM)"},
        {{0xdb,0x05,0x40,0x80,0,0},any,"FILD m32 just stored to ROM"}, {{0xdb,0x5b,0x40},any,"FISTP m32"}};
    // Linear page 8000h is ROM at F0000h, which ignores the store.
    const auto run=x87_run(body,0x7080,[](Guest& m){ m.put_dword(0xa020,0xf0063); m.put_dword(0xf0040,0x123); });
    check(run.stored[0]==float_bits(21.0f) && run.stored[7]==float_bits(10.0f) && run.stored[9]==0x01020310 &&
          run.stored[12]==0x123,
          "x87 loads behind stores to their dword read the wrong values");
}
void x87_store_retries_after_translation_miss() {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    constexpr unsigned start=0x3000;
    paged_packet_entry(m,start);
    m.put_dword(0xa02c,0xb063); // map a cold writable page at B000h
    m.put(start,{0xdb,0xe3,0xb9,2,0,0,0,
                 0xd9,0x05,0x80,0x70,0,0,       // FLD dword [7080h]
                 0xd9,0x1d,0,0xb0,0,0,          // FSTP dword [B000h]
                 0x49,0x75,0xf1,0xf4});         // DEC ECX; repeat; HLT
    m.put_dword(0x7080,0x40200000);
    m.until([&]{return m.cpu.pc==start;});
    m.free_bus=true;
    std::vector<unsigned> store_cycles;
    unsigned retired=0, load_clock=0;
    for (unsigned i=0;i<500 && !m.cpu.stopped;++i) {
        m.tick();
        for (unsigned n=0;n<m.cpu.retire_count;++n) {
            if (retired==2 || retired==6) load_clock=m.clocks;
            if (retired==3 || retired==7) store_cycles.push_back(m.clocks-load_clock);
            ++retired;
        }
    }
    check(m.cpu.stopped && m.cpu.stop_reason==1 && store_cycles.size()==2,
          "x87 store did not complete twice after a cold-page translation miss");
    check(store_cycles[0]>2,"cold-page x87 store unexpectedly took the warm path");
    check(store_cycles[1]==2,
          "repeated x87 store did not retry its early promise after a cold-page miss");
    check(m.dword(0xb000)==0x40200000,"x87 retry store wrote the wrong value");
}
void x87_straddling_store_page_fault(bool sib, bool read_only, bool queued) {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    m.put(0x200,{23,0,0,5,0,0});
    m.put(0x508,{0xff,0xff,0,0,0,0x9a,0xcf,0,0xff,0xff,0,0,0,0x92,0xcf,0});
    m.put(0x210,{0xff,0x07,0,6,0,0});
    m.put(0x670,{0,4,8,0,0,0x8e,0,0});
    m.put(0x100,{0xb8,16,0,0,0,0x8e,0xd8,0x8e,0xc0,0x8e,0xd0,
                 0xbc,0,0x70,0,0,0x0f,0x01,0x1d,0x10,0x02,0,0,
                 0xb8,0,0x90,0,0,0x0f,0x22,0xd8,       // MOV CR3,9000h
                 0xb8,0x11,0,0x01,0xe0,0x0f,0x22,0xc0, // MOV CR0,PG|WP|PE
                 0xe9,0xd4,0x2e,0,0});                 // JMP 3000h
    m.put_dword(0x9000,0xa023);
    for (unsigned page : {0u,3u,6u,7u,0xau}) m.put_dword(0xa000+page*4,(page<<12)|0x63);
    m.put_dword(0xa020,read_only ? 0x8001 : 0);
    m.put(0x400,{0x0f,0x20,0xd6,0x5d,                    // MOV ESI,CR2; POP EBP
                 0xff,0x05,0x00,0x6f,0,0,                // INC dword [6F00h]
                 0xc7,0x05,0x20,0xa0,0,0,0x03,0x80,0,0,  // map 8000h writable
                 0x50,0x0f,0x20,0xd8,0x0f,0x22,0xd8,0x58,0xcf}); // reload CR3; IRETD
    // Warm writable page 7000h (which provisional disp=0 / SIB=00 targets),
    // then jump to 307Ah/307Eh so FSTP straddles into the cold 3080h group.
    m.put(0x3000,{0xdb,0xe3,                             // FNINIT
                  0xb8,0,0x38,0,0,                       // MOV EAX,3800h (EAX+EAX=7000h)
                  0xbb,0,0x70,0,0,                       // MOV EBX,7000h
                  0xc7,0x03,0,0,0x20,0x40,               // MOV dword [EBX],40200000h
                  0xd9,0x03,                             // FLD dword [EBX]
                  0xeb,uint8_t(queued ? 0x64 : 0x68)});  // JMP 307Ah or 307Eh
    if (queued) m.put(0x307a,{0xd9,0x03,0xd8,0x0b});     // FLD [EBX]; FMUL [EBX] -> 6.25f
    if (sib) m.put(0x307e,{0xd9,0x1c,0x25,0,0x80,0,0,0xf4});      // FSTP dword [8000h] (SIB+disp32); HLT
    else m.put(0x307e,{0xd9,0x9b,0,0x10,0,0,0xf4});               // FSTP dword [EBX+1000h]; HLT
    m.put_dword(0x8000,0x11223344);
    m.until([&]{return m.cpu.pc==0x3000;});
    m.free_bus=true;
    bool entered=false;
    for (unsigned i=0;i<1500 && !m.cpu.stopped;++i) {
        m.tick();
        if (!entered && m.cpu.pc==0x400) {
            entered=true;
            check(m.cpu.last_vector==14 && !m.cpu.retire_count && m.cpu.cr2==0x8000 &&
                  m.reg(4)==0x7000-16 && m.dword(0x7000-12)==0x307e &&
                  m.dword(0x7000-16)==(read_only ? 3u : 2u) &&
                  m.dword(0x7000)==0x40200000 && m.dword(0x8000)==0x11223344,
                  "straddling x87 store did not fault precisely on the destination");
        }
    }
    for (unsigned n=0;n<40;++n) m.tick();
    const unsigned expected=queued ? 0x40c80000u : 0x40200000u;
    check(entered && m.cpu.stopped && m.cpu.stop_reason==1 &&
          m.cpu.pc==(sib ? 0x3085u : 0x3084u) && m.dword(0x6f00)==1 &&
          m.dword(0x7000)==0x40200000 && m.dword(0x8000)==expected,
          "straddling x87 store committed prematurely or failed to restart once");
}
void x87_store_before_dma_read() {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    constexpr unsigned start=0x3000;
    paged_packet_entry(m,start);
    m.put(start,{0xdb,0xe3,                         // FNINIT
                 0xbb,0x84,0x70,0,0,               // MOV EBX,7084h
                 0xd9,0x03,                         // FLD dword [EBX]
                 0xbb,0x80,0x70,0,0,               // MOV EBX,7080h
                 0xd9,0x1b,                         // FSTP dword [EBX]
                 0xeb,0xfe});                       // loop
    m.put_dword(0x7084,float_bits(2.0f));
    m.put_dword(0x7080,0x3f800000);                 // old value: 1.0f
    m.until([&]{return m.cpu.pc==start;});
    m.until([&]{return m.cpu.pc==start+14;});       // FSTP is at the head
    bool committed=false;
    for (unsigned n=0;n<200 && !committed;++n) {
        if (m.cpu.commit_event) committed=true;
        else m.tick();
    }
    check(committed,"x87 sample store did not commit");
    m.tick();
    m.cpu.dma_addr=0x7083; m.cpu.dma_write=0; m.cpu.dma_valid=1;
    m.until([&]{return m.dma_accepted;});
    m.cpu.dma_valid=0;
    for (unsigned n=0;n<20;++n) m.tick();
    if (m.dma_data!=0x40 || m.dword(0x7080)!=0x40000000)
        std::cerr<<"x87 DMA sample: byte="<<std::hex<<unsigned(m.dma_data)<<" dword="<<m.dword(0x7080)<<"\n";
    check(m.dma_data==0x40 && m.dword(0x7080)==0x40000000,"DMA read did not see the x87 sample store");
    check(m.ram[0x7081]==0x00 && m.ram[0x7082]==0x00 && m.ram[0x7083]==0x40,
          "x87 sample store left a stale byte after DMA read");
}
void int_store_before_dma_read() {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    constexpr unsigned start=0x3000;
    paged_packet_entry(m,start);
    m.put(start,{0xdb,0xe3,                         // FNINIT
                 0xbb,0x84,0x70,0,0,               // MOV EBX,7084h
                 0x8b,0x0b,                         // MOV ECX,[EBX]
                 0xb8,0,0,0,0x40,                   // MOV EAX,40000000h
                 0xbb,0x80,0x70,0,0,               // MOV EBX,7080h
                 0x89,0x03,                         // MOV [EBX],EAX
                 0xeb,0xfe});                       // loop
    m.put_dword(0x7084,float_bits(2.0f));
    m.put_dword(0x7080,0x3f800000);                 // old value: 1.0f
    m.until([&]{return m.cpu.pc==start;});
    bool committed=false;
    for (unsigned n=0;n<200 && !committed;++n) {
        if (m.cpu.commit_event) committed=true;
        else m.tick();
    }
    check(committed,"integer sample store did not commit");
    m.tick();
    m.cpu.dma_addr=0x7083; m.cpu.dma_write=0; m.cpu.dma_valid=1;
    m.until([&]{return m.dma_accepted;});
    m.cpu.dma_valid=0;
    for (unsigned n=0;n<20;++n) m.tick();
    if (m.dma_data!=0x40 || m.dword(0x7080)!=0x40000000)
        std::cerr<<"int DMA sample: byte="<<std::hex<<unsigned(m.dma_data)<<" dword="<<m.dword(0x7080)<<"\n";
    check(m.dma_data==0x40 && m.dword(0x7080)==0x40000000,"DMA read did not see the x87 sample store");
    check(m.ram[0x7081]==0x00 && m.ram[0x7082]==0x00 && m.ram[0x7083]==0x40,
          "x87 sample store left a stale byte after DMA read");
}
// An interrupt finds a boundary in a loop of FILD and FISTP wherever it
// arrives, with DMA reads beside it or not, and each store before it
// happened once.
void irq_x87_store_stream(bool dma, unsigned delay) {
    Guest m({0xfb,0x90,0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    const unsigned loop=0x3007;
    paged_packet_entry(m,0x3000);
    m.put(0x3000,{0xdb,0xe3,0xbb,0x80,0x70,0,0});                         // FNINIT; MOV EBX,7080h
    m.put(loop,{0x42,0x89,0x53,0x20,0xdb,0x43,0x20,0xdb,0x5b,0x24,0xeb,0xf4}); // INC EDX; MOV [EBX+20h],EDX; FILD; FISTP [EBX+24h]; JMP
    m.until([&]{return m.cpu.pc==loop;});
    unsigned retired=0, beat=0;
    auto step=[&]{
        if (dma) {
            if (m.dma_accepted) m.cpu.dma_valid=0;
            else if (!m.cpu.dma_valid) { m.cpu.dma_addr=0x7200+(beat++&0xff); m.cpu.dma_write=0; m.cpu.dma_valid=1; }
        }
        m.tick(); retired+=m.cpu.retire_count;
    };
    for (unsigned i=0;i<300+delay;i++) step();
    check(retired>=8 && !m.cpu.stopped,"x87 store loop did not run before the request");
    m.cpu.manual_intr=1;
    for (unsigned waited=0; !m.cpu.stopped; ++waited) {
        check(waited<200,"a stream of x87 stores starved the interrupt");
        step();
    }
    m.cpu.dma_valid=0;
    for (unsigned n=0;n<40;++n) m.tick();
    const unsigned at=m.cpu.pc-loop, edx=m.reg(2);
    const bool moved=at!=1, fistp=at==0 || at==10;
    if (!(m.cpu.stop_reason==3 && (at==0 || at==1 || at==4 || at==7 || at==10) &&
          m.dword(0x70a0)==(moved ? edx : edx-1) && m.dword(0x70a4)==(fistp ? edx : edx-1)))
        std::cerr<<"x87 store stream dma "<<dma<<" delay "<<delay<<": at "<<at<<" edx "<<edx
                 <<" [70a0] "<<m.dword(0x70a0)<<" [70a4] "<<m.dword(0x70a4)<<"\n";
    check(m.cpu.stop_reason==3 && (at==0 || at==1 || at==4 || at==7 || at==10) &&
          m.dword(0x70a0)==(moved ? edx : edx-1) && m.dword(0x70a4)==(fistp ? edx : edx-1),
          "interrupt did not stop an x87 store loop at a boundary");
}
// Quake reads the DMA count with OUT and IN beside its x87 conversions.
// Port accesses around FISTP leave each store and load in order.
void x87_store_port_io(unsigned order, bool dma) {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,0x66,0xea,0,1,0,0,8,0});
    constexpr unsigned start=0x3000;
    paged_packet_entry(m,start);
    const std::vector<uint8_t> mov{0x89,0x4b,0x20}, fild{0xdb,0x43,0x20}, fistp{0xdb,0x5b,0x24},
                               out{0xe6,0x80}, in{0xe4,0x21}, load{0x8b,0x53,0x24}, add{0x01,0xd6};
    std::vector<std::vector<uint8_t>> body;
    switch (order) {
    case 0: body={mov,fild,fistp,out,in,load,add}; break;   // store, then ports
    case 1: body={mov,fild,out,fistp,in,load,add}; break;   // OUT between
    case 2: body={mov,out,fild,in,fistp,load,add}; break;   // ports before the store
    default: body={mov,fild,fistp,in,out,in,load,add}; break;
    }
    std::vector<uint8_t> code{0xdb,0xe3,0xbb,0x80,0x70,0,0,0xb9,40,0,0,0,0x31,0xf6}; // FNINIT; EBX=7080h ECX=40 ESI=0
    const unsigned top=code.size();
    for (auto& b : body) code.insert(code.end(),b.begin(),b.end());
    code.push_back(0x49); code.push_back(0x75); code.push_back(uint8_t(top-(code.size()+1))); code.push_back(0xf4);
    put_code(m,start,code);
    m.until([&]{return m.cpu.pc==start;});
    const unsigned writes=m.io_writes;
    unsigned beat=0;
    for (unsigned clock=0;clock<20000 && !m.cpu.stopped;++clock) {
        if (dma) {
            if (m.dma_accepted) m.cpu.dma_valid=0;
            else if (!m.cpu.dma_valid) { m.cpu.dma_addr=0x7200+(beat++&0xff); m.cpu.dma_write=0; m.cpu.dma_valid=1; }
        }
        m.tick();
    }
    m.cpu.dma_valid=0;
    for (unsigned n=0;n<40;++n) m.tick();
    const bool good=m.cpu.stopped && m.cpu.stop_reason==1 && m.reg(6)==820 && m.dword(0x70a4)==1 && m.io_writes-writes==40*(order==3 ? 3u : 2u);
    if (!good) std::cerr<<"x87 port order "<<order<<" dma "<<dma<<": stopped "<<unsigned(m.cpu.stopped)<<" esi "<<m.reg(6)
                        <<" ecx "<<m.reg(1)<<" [70a4] "<<m.dword(0x70a4)<<" outs "<<m.io_writes-writes<<"\n";
    check(good,"port accesses beside FISTP lost or reordered a store");
}
// Quake turns floats into integers with FISTP and an integer load of the
// same dword. A DMA beat or a hold beside the committed store must not let
// the load see the dword before the store.
void x87_fistp_load_disturbed(unsigned kind, unsigned at, unsigned length) {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,0x66,0xea,0,1,0,0,8,0});
    constexpr unsigned start=0x3000;
    paged_packet_entry(m,start);
    put_code(m,start,{0xdb,0xe3,0xbb,0x80,0x70,0,0,0xb9,8,0,0,0,0x31,0xf6,   // FNINIT; EBX=7080h ECX=8 ESI=0
                      0x89,0x4b,0x20,0xdb,0x43,0x20,0xdb,0x5b,0x24,              // MOV [EBX+20h],ECX; FILD; FISTP [EBX+24h]
                      0x8b,0x43,0x24,0x01,0xc6,0x49,0x75,0xef,0xf4});            // MOV EAX,[EBX+24h]; ADD ESI,EAX; DEC ECX; JNZ; HLT
    m.until([&]{return m.cpu.pc==start;});
    for (unsigned clock=0;clock<3000 && !m.cpu.stopped;++clock) {
        const bool on=clock>=at && clock<at+length;
        if (kind==2) m.cpu.hold=on;
        else if (on) { m.cpu.dma_addr=0x7200+(clock&3); m.cpu.dma_wdata=uint8_t(clock); m.cpu.dma_write=kind; m.cpu.dma_valid=1; }
        else if (m.cpu.dma_valid && m.dma_accepted) m.cpu.dma_valid=0;
        m.tick();
    }
    m.cpu.hold=0;
    for (unsigned n=0;n<200 && m.cpu.dma_valid;++n) { m.tick(); if (m.dma_accepted) m.cpu.dma_valid=0; }
    check(!m.cpu.dma_valid,"a DMA beat beside FISTP and a load was never answered");
    for (unsigned n=0;n<40;++n) m.tick();
    if (!(m.cpu.stopped && m.cpu.stop_reason==1 && m.reg(6)==36 && m.dword(0x70a4)==1))
        std::cerr<<"FISTP load kind "<<kind<<" at "<<at<<" length "<<length<<": stopped "<<m.cpu.stopped
                 <<" esi "<<m.reg(6)<<" ecx "<<m.reg(1)<<" [70a4] "<<m.dword(0x70a4)<<"\n";
    check(m.cpu.stopped && m.cpu.stop_reason==1 && m.reg(6)==36 && m.dword(0x70a4)==1,
          "an integer load behind FISTP saw the dword before the store");
}
// A store whose page offset falls on the lines being fetched blocks decode
// on the clock it is announced. A promised FISTP announced then still owns
// its head: if a hold stops its commit, it requests and finishes instead of
// waiting, headless, for an interrupt.
void x87_store_aliased_hold(unsigned line, unsigned at, unsigned length) {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,0x66,0xea,0,1,0,0,8,0});
    constexpr unsigned start=0x3000;
    paged_packet_entry(m,start);
    const unsigned base=0x7000+line*16-0x24;   // [EBX+24h] is on that line of its page
    put_code(m,start,{0xdb,0xe3,0xbb,uint8_t(base),uint8_t(base>>8),0,0,0xb9,8,0,0,0,0x31,0xf6, // FNINIT; EBX; ECX=8; ESI=0
                      0x89,0x4b,0x20,0xdb,0x43,0x20,0xdb,0x5b,0x24,              // MOV [EBX+20h],ECX; FILD; FISTP [EBX+24h]
                      0x8b,0x43,0x24,0x01,0xc6,0x49,0x75,0xef,0xf4});            // MOV EAX,[EBX+24h]; ADD ESI,EAX; DEC ECX; JNZ; HLT
    m.until([&]{return m.cpu.pc==start;});
    for (unsigned clock=0;clock<3000 && !m.cpu.stopped;++clock) {
        m.cpu.hold=clock>=at && clock<at+length;
        m.tick();
    }
    m.cpu.hold=0;
    for (unsigned n=0;n<40;++n) m.tick();
    const bool good=m.cpu.stopped && m.cpu.stop_reason==1 && m.reg(6)==36 && m.dword(base+0x24)==1;
    if (!good) std::cerr<<"aliased FISTP line "<<line<<" hold at "<<at<<" length "<<length<<": stopped "<<unsigned(m.cpu.stopped)
                        <<" pc "<<std::hex<<m.cpu.pc<<std::dec<<" esi "<<m.reg(6)<<" ecx "<<m.reg(1)<<"\n";
    check(good,"a held commit left an aliased FISTP without its head");
}
// Quake's runtime unmasks invalid operations and zero divides, so an x87
// instruction may hold younger issue. FXCH still pairs behind one that
// cannot raise anything, and runs alone behind one that holds: here 0/1.5,
// whose zero dividend is not a normal operand. An FXCH pairs whatever
// follows it.
void x87_fxch_pairs_unmasked() {
    constexpr unsigned any=~0u, alone=~1u;
    const std::vector<X87Step> body{
        {{0xc7,0x43,0x40,0x7a,0x03,0,0},any,"MOV [EBX+40],37Ah"}, {{0xd9,0x6b,0x40},any,"FLDCW"},
        {{0xd9,0x03},any,"FLD m32"}, {{0xd9,0x43,0x04},any,"FLD m32"},
        {{0xd9,0xc9},0,"FXCH paired behind FLD"}, {{0xd8,0xc1},any,"FADD ST,ST1"},
        {{0xd9,0xc9},0,"FXCH paired behind FADD"}, {{0xd9,0x5b,0x10},any,"FSTP m32"},
        {{0xd9,0xc0},any,"FLD ST0"}, {{0xd9,0xc9},0,"FXCH paired before an integer instruction"},
        {{0x90},any,"NOP"}, {{0xdd,0xd8},any,"FSTP ST0"},
        {{0xd9,0xee},any,"FLDZ"}, {{0xd8,0x33},any,"FDIV m32 of zero"},
        {{0xd9,0xc9},alone,"FXCH behind a holding divide"},
        {{0xd9,0x5b,0x14},any,"FSTP m32"}, {{0xd9,0x5b,0x18},any,"FSTP m32"}};
    const auto run=x87_run(body);
    check(run.stored[0]==float_bits(2.25f) && run.stored[1]==float_bits(3.75f) && run.stored[2]==0,
          "unmasked x87 pairs computed the wrong values");
    bool exact=true;
    for (unsigned n=0;n<body.size();++n)
        if (body[n].clocks==alone ? run.clocks[n]==0 : body[n].clocks!=any && run.clocks[n]!=body[n].clocks) {
            std::cerr<<"x87 clocks: "<<body[n].name<<" (step "<<n<<") took "<<run.clocks[n]<<"\n";
            exact=false;
        }
    check(exact,"FXCH did not pair as its partner allows");
}
// A paired FXCH leaves C1 clear even when its partner rounded up, as 1.5/2.25
// does at 64-bit precision, and is the last instruction FNSTENV reports.
void x87_fxch_pair_status() {
    constexpr unsigned any=~0u;
    auto body=[](bool exchange) {
        std::vector<X87Step> b{{{0xd9,0x43,0x04},any,"FLD m32"}, {{0xd9,0x03},any,"FLD m32"},
                               {{0xd8,0x73,0x04},any,"FDIV m32"}};
        if (exchange) b.push_back({{0xd9,0xc9},0,"FXCH paired behind FDIV"});
        b.insert(b.end(),{{{0xd9,0x73,0x14},any,"FNSTENV"}, {{0xdf,0xe0},any,"FNSTSW AX"},
                          {{0xdd,0xd8},any,"FSTP ST0"}, {{0xdd,0xd8},any,"FSTP ST0"}});
        return b;
    };
    const auto alone=x87_run(body(false)), paired=x87_run(body(true));
    check(alone.eax&0x200,"1.5/2.25 did not round up, so C1 proves nothing");
    check(paired.clocks[3]==0,"FXCH behind FDIV did not pair");
    // FNSTENV at 7094h: FIP at 70A0h, FOP in the high half of 70A4h.
    const unsigned fxch_ip=0x3000+12+3+2+3;
    check(!(paired.eax&0x200) && !(paired.stored[2]&0x200),"a paired FXCH left C1 set");
    if (paired.stored[4]!=fxch_ip || ((paired.stored[5]>>16)&0x7ff)!=0x1c9) std::cerr<<std::hex<<"FIP "<<paired.stored[4]<<" FOP "<<(paired.stored[5]>>16)<<std::dec<<"\n";
    check(paired.stored[4]==fxch_ip && ((paired.stored[5]>>16)&0x7ff)==0x1c9,"a paired FXCH is not the last x87 instruction");
}
// Only an operand inside one sixteen-byte line leaves the head early. The
// same chain with a dword or the qword across a line boundary keeps the
// head for the whole transfer and computes the same values.
void x87_operand_lines() {
    const double stored=1.5*2.25+3.125+1.5;
    for (auto [operands,load,multiply,add] : {std::array<unsigned,4>{0x708e,8,5,6}, std::array<unsigned,4>{0x7086,5,3,15},
                                              std::array<unsigned,4>{0x7080,5,3,6}}) {
        const std::vector<X87Step> body{
            {{0xd9,0x03},4,"FLD m32 after a branch"}, {{0xdd,0x5b,0x18},7,"FSTP m64"},
            {{0xd9,0x03},load,"FLD m32"}, {{0xd8,0x4b,0x04},multiply,"FMUL m32"},
            {{0xdc,0x43,0x08},add,"FADD m64 of a product"}, {{0xd8,0x03},9,"FADD m32 of a sum"},
            {{0xd9,0x5b,0x10},9,"FSTP m32 of a sum"}};
        const auto run=x87_run(body,operands);
        check(run.stored[0]==float_bits(float(stored)),"x87 chain across a line computed the wrong value");
        bool exact=true;
        for (unsigned n=2;n<5;++n) if (run.clocks[n]!=body[n].clocks) {
            std::cerr<<"x87 operands at "<<std::hex<<operands<<std::dec<<": "<<body[n].name<<" took "<<run.clocks[n]
                     <<", expected "<<body[n].clocks<<"\n";
            exact=false;
        }
        check(exact,"x87 operand did not take the clocks its line position allows");
    }
}
// The head is checked against the stack the queue will leave. An add that
// follows a queued multiply, compare and pop finds the stack empty. The
// pipes refuse it with everything older retired, and the sequencer gives
// it the masked response: the indefinite in ST(0), with IE and SF and
// nothing else. The add pushes nothing, so the store that writes the
// indefinite pops from an empty stack's TOP and leaves it at 1.
void x87_queued_stack() {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    constexpr unsigned start=0x3000, operands=0x7080;
    paged_packet_entry(m,start);
    // FNINIT; MOV EBX,operands; FLD m32; FMUL m32; FCOMP m32; FADD m32; FSTP m32; FNSTSW AX; HLT
    put_code(m,start,{0xdb,0xe3,0xbb,0x80,0x70,0,0,0xd9,0x03,0xd8,0x4b,0x04,0xd8,0x5b,0x04,0xd8,0x03,0xd9,0x5b,0x10,
                      0xdf,0xe0,0xf4});
    m.put_dword(operands,float_bits(1.5f));
    m.put_dword(operands+4,float_bits(2.25f));
    m.until([&]{return m.cpu.pc==start;});
    m.free_bus=true;
    unsigned retired=0;
    for (unsigned clock=0;clock<2000 && !m.cpu.stopped;++clock) { m.tick(); retired+=m.cpu.retire_count; }
    for (unsigned i=0;i<40;++i) { m.tick(); retired+=m.cpu.retire_count; }
    if (!(m.cpu.stopped && m.cpu.stop_reason==1 && m.cpu.pc==start+22 && retired==8 &&
          m.dword(operands+16)==0xffc00000 && (m.reg(0)&0xffff)==0x0841))
        std::cerr<<"x87 add on the emptied stack: stopped "<<int(m.cpu.stopped)<<" reason "<<int(m.cpu.stop_reason)
                 <<" at "<<std::hex<<m.cpu.pc<<" stored "<<m.dword(operands+16)<<" status "<<(m.reg(0)&0xffff)
                 <<std::dec<<" after "<<retired<<" instructions\n";
    check(m.cpu.stopped && m.cpu.stop_reason==1 && m.cpu.pc==start+22 && retired==8 &&
          m.dword(operands+16)==0xffc00000 && (m.reg(0)&0xffff)==0x0841,
          "x87 add behind a queued pop did not answer the empty stack with the indefinite");
}
// Every kind of instruction the queue takes, behind a multiply that keeps
// it occupied: integer and qword loads, compares with and without pops,
// register arithmetic, exchanges, sign changes, constants and a register
// store. A push into the register a queued pop has just freed still leaves
// the head at once.
void x87_queued_kinds() {
    const std::vector<X87Step> body{
        {{0xd9,0x03},5,"FLD m32 after a branch"}, {{0xd8,0x4b,0x04},1,"FMUL m32"},
        {{0xdb,0x03},1,"FILD m32"}, {{0xdd,0x43,0x08},1,"FLD m64"}, {{0xd9,0xe0},1,"FCHS"},
        {{0xd9,0xc9},0,"FXCH paired behind FCHS"}, {{0xd8,0xd1},1,"FCOM ST1"}, {{0xd8,0xc2},1,"FADD ST2"},
        {{0xd8,0x53,0x04},3,"FCOM m32 of a sum"}, {{0xd9,0xe8},1,"FLD1"}, {{0xde,0xc1},1,"FADDP ST1"},
        {{0xdd,0xd2},3,"FST ST2 of a sum"}, {{0xdc,0x5b,0x08},1,"FCOMP m64"}, {{0xdf,0x6b,0x08},1,"FILD m64 into the freed register"},
        {{0xd9,0xe0},1,"FCHS"}, {{0xda,0xe9},1,"FUCOMPP"}, {{0xd9,0xee},1,"FLDZ"}, {{0xde,0xc1},1,"FADDP ST1"},
        {{0xdd,0x5b,0x18},14,"FSTP m64 of a sum"}, {{0xdf,0xe0},1,"FNSTSW AX"}};
    const auto run=x87_run(body);
    const double stored=1069547520.0+3.375+1.0; uint64_t wide; memcpy(&wide,&stored,8);
    check(run.stored[2]==uint32_t(wide) && run.stored[3]==uint32_t(wide>>32) && (run.eax&0x7d00)==0x0100,
          "queued x87 instructions computed the wrong value or condition codes");
    bool exact=true;
    for (unsigned n=0;n<body.size();++n) if (run.clocks[n]!=body[n].clocks) {
        std::cerr<<"queued x87 clocks: "<<body[n].name<<" (step "<<n<<") took "<<run.clocks[n]<<", expected "<<body[n].clocks<<"\n";
        exact=false;
    }
    check(exact,"queued x87 instructions did not take their pinned clocks");
}
// A multiply with an extended denormal operand, on either side, against the
// same product reached through normal operands only. The denormal is
// 2^-16420 and both products are 2^-16320.
void x87_denormal_operand(bool right) {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    constexpr unsigned start=0x3000, operands=0x7080;
    paged_packet_entry(m,start);
    std::vector<uint8_t> code{0xdb,0xe3,0xbb,0x80,0x70,0,0,0xd9,0x03};  // FNINIT; MOV EBX; FLD 2^-126
    for (unsigned n=0;n<7;++n) code.insert(code.end(),{0xd8,0xc8});      // square to 2^-16128
    code.insert(code.end(),{0xd8,0x0b,0xd9,0xc0,0xd8,0x4b,0x0c,0xd9,0xc9, // 2^-16254; copy; by 2^-66; FXCH
                            0xd8,0x0b,0xd8,0x4b,0x04});                 // by 2^-126 and 2^-40
    if (right) code.insert(code.end(),{0xd9,0x43,0x08,0xde,0xc9});      // FLD 2^100; FMULP ST1
    else code.insert(code.end(),{0xd8,0x4b,0x08});                      // FMUL 2^100
    code.insert(code.end(),{0xda,0xe9,0xdf,0xe0,0xf4});                 // FUCOMPP; FNSTSW AX; HLT
    put_code(m,start,code);
    m.put_dword(operands,0x00800000);
    m.put_dword(operands+4,0x2b800000);
    m.put_dword(operands+8,0x71800000);
    m.put_dword(operands+12,0x1e800000);
    m.until([&]{return m.cpu.pc==start;});
    m.free_bus=true;
    while (!m.cpu.stopped) m.tick();
    for (unsigned i=0;i<40;++i) m.tick();
    check(m.cpu.stop_reason==1 && m.cpu.pc==start+code.size()-1 && (m.reg(0)&0x7f02)==0x4002,
          "x87 multiply normalized a denormal operand incorrectly");
}
// An interrupt arriving anywhere in a run of queued instructions is taken
// at an instruction boundary with nothing queued lost or run twice.
void x87_queued_interrupt(unsigned delay) {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    constexpr unsigned start=0x3000, operands=0x7080, loop=start+18;
    string_entry(m,start);
    put_code(m,start,{0xdb,0xe3,0xbe,0x80,0x70,0,0,0xb9,40,0,0,0,0x31,0xdb,0xd9,0xee,0xfb,0x90, // ...; XOR EBX; FLDZ; STI; NOP
                      0xd9,0x06,0xd8,0x4e,0x04,0xde,0xc1,0x49,0x75,0xf6,                       // FLD; FMUL; FADDP; DEC ECX; JNZ
                      0xd9,0x5e,0x10,0xf4});
    m.put_dword(operands,float_bits(1.5f));
    m.put_dword(operands+4,float_bits(2.25f));
    m.until([&]{return m.cpu.pc==loop;});
    m.free_bus=true;
    for (unsigned i=0;i<60+delay;++i) m.tick();
    m.cpu.manual_intr=1;
    while (!m.cpu.inta_req) { check(!m.cpu.stopped,"guest stopped before the interrupt"); m.tick(); }
    const unsigned at=m.cpu.pc;
    check(at==loop || at==loop+2 || at==loop+5 || at==loop+7 || at==loop+8,"interrupt taken inside an x87 instruction");
    m.cpu.manual_intr=0;
    for (unsigned i=0;i<12;++i) m.tick();
    m.cpu.manual_ack=1; m.tick(); m.tick(); m.cpu.manual_ack=0;
    m.until([&]{return m.cpu.pc==0x480;});
    check(m.reg(4)==0x7000-12 && m.dword(0x6ff4)==at && m.dword(0x6ff8)==8,"interrupted x87 run pushed the wrong frame");
    while (!m.cpu.stopped) m.tick();
    for (unsigned i=0;i<40;++i) m.tick();
    check(m.cpu.stop_reason==1 && m.cpu.pc==loop+13 && m.reg(3)==1 && m.reg(1)==0 &&
          m.dword(operands+16)==float_bits(135.0f),"x87 run lost or repeated an instruction around its interrupt");
}
// A load from an absent page that left the head behind an older multiply.
// The fault is delivered at the load, after the multiply. With the zero
// divide exception unmasked, a load that left the head behind a divide by
// zero is discarded with its fault: the numeric error is delivered first,
// at the load, with the page still unmapped.
void x87_queued_fault(bool numeric) {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    constexpr unsigned start=0x2000, operands=0x7080;
    string_entry(m,start);
    m.ram[0x120]=0x31;                                          // CR0.NE: #MF on vector 16
    m.put(0x680,{0xc0,4,8,0,0,0x8e,0,0});
    m.put(0x4c0,{0xdb,0xe2,0xcf});                              // FNCLEX; IRETD
    std::vector<uint8_t> code{0xdb,0xe3,0xbb,0x80,0x70,0,0,0xbe,0,0x40,0,0};
    if (numeric) code.insert(code.end(),{0xd9,0x6b,0x0c,0xd9,0x03,0xd9,0xee,0xde,0xf9}); // FLDCW; FLD; FLDZ; FDIVP
    else code.insert(code.end(),{0xd9,0x03,0xd8,0x4b,0x04});   // FLD; FMUL
    const unsigned load=start+code.size();
    code.insert(code.end(),{0xd8,0x06,0xd9,0x5b,0x10,0xf4});   // FADD dword [ESI]; FSTP; HLT
    put_code(m,start,code);
    m.put_dword(operands,float_bits(1.5f));
    m.put_dword(operands+4,float_bits(2.25f));
    m.put_dword(operands+12,0x037b);
    m.put_dword(0x8000,float_bits(1.0f));
    m.until([&]{return m.cpu.pc==start;});
    m.free_bus=true;
    if (numeric) {
        m.until([&]{return m.cpu.pc==0x400 || m.cpu.pc==0x4c0;});
        check(m.cpu.pc==0x4c0 && m.cpu.last_vector==16 && m.cpu.cr2==0 && m.dword(0xa010)==0 &&
              m.reg(4)==0x7000-12 && m.dword(0x6ff4)==load,
              "a discarded x87 load delivered its page fault before the numeric error");
    }
    m.until([&]{return m.cpu.pc==0x400;});
    check(m.cpu.last_vector==14 && !m.cpu.retire_count && m.cpu.cr2==0x4000 && m.reg(4)==0x7000-16 &&
          m.dword(0x6ff0)==0 && m.dword(0x6ff4)==load && m.dword(0x6ff8)==8,
          "queued x87 load page fault pushed the wrong frame or linear address");
    do m.tick(); while (!m.cpu.stopped);
    for (unsigned i=0;i<40;++i) m.tick();
    check(m.cpu.pc==load+5 && m.cpu.stop_reason==1 && m.reg(4)==0x7000 &&
          m.dword(operands+16)==float_bits(numeric ? 1.0f : 4.375f),
          "x87 chain did not complete after its page fault was repaired");
}

void model_movsd(std::vector<uint8_t>& ram, unsigned src, unsigned dst, unsigned count) {
    for (unsigned n=0;n<count;++n) {
        const std::array<uint8_t,4> element={ram[src+4*n],ram[src+4*n+1],ram[src+4*n+2],ram[src+4*n+3]};
        std::copy(element.begin(),element.end(),ram.begin()+dst+4*n);
    }
}
// Code, the remapped page and the string buffers. Descriptor and page-table
// accessed bits and the stack differ by design.
bool same_memory(Guest& m, const std::vector<uint8_t>& expected) {
    const std::vector<uint8_t> memory=m.ram;
    for (auto [low,high] : {std::pair{0x2000u,0x4000u},{0x8000u,0x9000u},{0x10000u,0x14000u},{0xa0000u,0xb0000u}})
        if (!std::equal(memory.begin()+low,memory.begin()+high,expected.begin()+low)) return false;
    return true;
}
void fill_pattern(Guest& m, unsigned address, unsigned bytes) {
    for (unsigned i=0;i<bytes;++i) m.ram[address+i]=uint8_t(i*7+(i>>8)+0x31);
}

// Resident source lines and a page already written: a pair is loaded and
// stored every two clocks, after eight to start and finish.
void string_move_throughput() {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    constexpr unsigned start=0x3000, count=48;
    string_entry(m,start);
    auto code=string_setup(string_src,string_dst,count);
    code.insert(code.begin(),0xfc);                      // CLD
    code.insert(code.end(),{0xf3,0xa5});                 // warm the source lines
    const auto again=string_setup(string_src,string_dst+0x400,count);
    code.insert(code.end(),again.begin(),again.end());
    const unsigned measured=start+code.size();
    code.insert(code.end(),{0xf3,0xa5,0xf4});
    put_code(m,start,code);
    fill_pattern(m,string_src,4*count);
    std::vector<uint8_t> expected=m.ram;
    model_movsd(expected,string_src,string_dst,count);
    model_movsd(expected,string_src,string_dst+0x400,count);
    m.until([&]{return m.cpu.pc==measured;});
    check(m.string_clocks!=0 && m.reg(1)==count,"first REP MOVSD did not run in the fast engine");
    const auto before=m.string_clocks;
    unsigned retired=0;
    do {
        m.tick();
        retired+=m.cpu.retire_count;
    } while (!m.cpu.stopped);
    const auto clocks=m.string_clocks-before;
    for (unsigned i=0;i<8;++i) m.tick();
    std::cout<<"REP MOVSD: "<<count<<" resident dwords in "<<clocks<<" clocks\n";
    check(m.cpu.pc==measured+2 && m.cpu.stop_reason==1 && retired==1 && m.reg(1)==0 &&
          m.reg(6)==string_src+4*count && m.reg(7)==string_dst+0x400+4*count && same_memory(m,expected),
          "fast REP MOVSD lost data, a register or its single retirement");
    check(clocks==count+8,"resident aligned REP MOVSD did not cost a clock an element");
}

// Every alignment of source and destination in their lines, and every
// distance at which a store can reach a later load, copies as the
// sequential instruction does. The copy runs twice so the second finds its
// lines resident and moves what it can in pairs.
void string_move_case(unsigned src, unsigned dst, unsigned count) {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    constexpr unsigned start=0x3000;
    string_entry(m,start);
    std::vector<uint8_t> code={0xfc};
    for (unsigned pass=0;pass<2;++pass) {
        const auto setup=string_setup(src,dst,count);
        code.insert(code.end(),setup.begin(),setup.end());
        code.insert(code.end(),{0xf3,0xa5});
    }
    code.push_back(0xf4);
    put_code(m,start,code);
    fill_pattern(m,string_src,0x800);
    fill_pattern(m,string_dst,0x800);
    std::vector<uint8_t> expected=m.ram;
    model_movsd(expected,src,dst,count);
    model_movsd(expected,src,dst,count);
    do m.tick(); while (!m.cpu.stopped);
    for (unsigned i=0;i<8;++i) m.tick();
    if (!(m.cpu.pc==start+code.size()-1 && m.cpu.stop_reason==1 && m.reg(1)==0 && m.reg(6)==src+4*count &&
          m.reg(7)==dst+4*count && same_memory(m,expected))) {
        std::cerr<<"REP MOVSD src "<<std::hex<<src<<" dst "<<dst<<std::dec<<" count "<<count<<"\n";
        check(false,"REP MOVSD alignment or overlap case copied the wrong bytes or left the wrong registers");
    }
}
void string_move_alignments() {
    for (unsigned count : {1u,2u,3u,7u,66u,131u})
        for (unsigned from : {0u,1u,4u,8u,11u,12u})
            for (unsigned to : {0u,3u,4u,8u,12u,15u}) string_move_case(string_src+0x100+from,string_dst+0x100+to,count);
    for (int apart : {-12,-8,-5,-4,-3,-1,1,2,3,4,5,6,7,8,9,12,16,0x1004,0x1008})
        for (unsigned from : {0u,2u,4u,8u,12u})
            for (unsigned count : {2u,9u,70u}) string_move_case(string_src+0x200+from,string_src+0x200+from+apart,count);
    // Loads run ahead of stores only outside the distances they could reach.
    for (int apart : {-128,-64,-24,20,24,28,32,40,64,120,124,125,126,127,128,129,132,136,0x1010,0x1080})
        for (unsigned from : {0u,4u}) string_move_case(string_src+0x200+from,string_src+0x200+from+apart,70);
    // Both ends cross into another page inside an admission, one of them or
    // both on the same element.
    for (unsigned from : {0xfa0u,0xfc8u,0xffeu})
        for (unsigned to : {0xf80u,0xfc0u,0xfecu,0xffdu}) string_move_case(string_src+from,string_dst+to,70);
}

// A second linear page over the source's own: stores through it reach loads
// that linear addresses alone keep far apart.
void string_move_alias(int apart) {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    constexpr unsigned start=0x3000, count=70, src=string_src+0x200, alias=0x15000;
    string_entry(m,start);
    m.put_dword(0xa000+4*(alias>>12),string_src|7);
    std::vector<uint8_t> code={0xfc};
    for (unsigned pass=0;pass<2;++pass) {
        const auto setup=string_setup(src,alias+0x200+apart,count);
        code.insert(code.end(),setup.begin(),setup.end());
        code.insert(code.end(),{0xf3,0xa5});
    }
    code.push_back(0xf4);
    put_code(m,start,code);
    fill_pattern(m,string_src,0x800);
    std::vector<uint8_t> expected=m.ram;
    model_movsd(expected,src,src+apart,count);
    model_movsd(expected,src,src+apart,count);
    do m.tick(); while (!m.cpu.stopped);
    for (unsigned i=0;i<8;++i) m.tick();
    check(m.string_clocks!=0 && m.cpu.pc==start+code.size()-1 && m.cpu.stop_reason==1 && m.reg(1)==0 &&
          m.reg(6)==src+4*count && m.reg(7)==alias+0x200+apart+4*count && same_memory(m,expected),
          "REP MOVSD through another mapping of its source copied the wrong bytes");
}

enum class StringMove { Empty, OverlapDword, OverlapByte, Long, Backward, OtherSegment, AfterSti };

void string_move(StringMove kind) {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    constexpr unsigned start=0x3000;
    string_entry(m,start);
    unsigned src=string_src, dst=string_dst, count=24, es_base=0;
    bool fast=true, forward=true;
    std::vector<uint8_t> prefix={0xfc};
    switch (kind) {
    case StringMove::Empty: count=0; break;
    case StringMove::OverlapDword: dst=src+4; break;
    case StringMove::OverlapByte: dst=src+1; break;
    case StringMove::Long: count=150; break;
    case StringMove::Backward: prefix={0xfd}; src+=4*23; dst+=4*23; fast=false; forward=false; break;
    case StringMove::OtherSegment: prefix={0xfc,0xb8,0x18,0,0,0,0x8e,0xc0}; es_base=0x1000; fast=false; break;
    case StringMove::AfterSti: fast=false; break;
    }
    auto code=prefix;
    const auto setup=string_setup(src,dst,count);
    code.insert(code.end(),setup.begin(),setup.end());
    if (kind==StringMove::AfterSti) code.push_back(0xfb);
    const unsigned rep=start+code.size();
    code.insert(code.end(),{0xf3,0xa5,0xf4});
    put_code(m,start,code);
    fill_pattern(m,string_src,0x400);
    fill_pattern(m,string_dst,0x400);
    std::vector<uint8_t> expected=m.ram;
    if (forward) model_movsd(expected,src,es_base+dst,count);
    else for (unsigned n=0;n<count;++n)
        for (unsigned i=0;i<4;++i) expected[dst-4*n+i]=expected[src-4*n+i];
    m.until([&]{return m.cpu.pc==rep;});
    const unsigned edi=m.reg(7);
    unsigned retired=0;
    do {
        m.tick();
        retired+=m.cpu.retire_count;
    } while (!m.cpu.stopped);
    for (unsigned i=0;i<8;++i) m.tick();
    check((m.string_clocks!=0)==fast,"REP MOVSD ran in the wrong executor");
    const int step=forward ? 4 : -4;
    check(m.cpu.pc==rep+2 && m.cpu.stop_reason==1 && m.reg(1)==0 && edi==dst &&
          m.reg(6)==src+step*int(count) && m.reg(7)==dst+step*int(count) && !(m.cpu.eflags&0x10000),
          "REP MOVSD left the wrong EIP, ESI, EDI, ECX or RF");
    check(!fast || retired==1,"fast REP MOVSD did not retire exactly once");
    check(same_memory(m,expected),"REP MOVSD copied the wrong bytes");
}

// An interrupt arriving inside a long copy is taken between admissions with
// the prefix's EIP, completed elements only, and RF in the saved flags.
void string_move_interrupt() {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    constexpr unsigned start=0x3000, count=200;
    string_entry(m,start);
    auto code=string_setup(string_src,string_dst,count);
    code.insert(code.begin(),{0xfc,0xfb,0x90});          // CLD; STI; NOP
    const unsigned rep=start+code.size();
    code.insert(code.end(),{0xf3,0xa5,0xf4});
    put_code(m,start,code);
    fill_pattern(m,string_src,4*count);
    std::vector<uint8_t> expected=m.ram;
    model_movsd(expected,string_src,string_dst,count);
    m.until([&]{return bool(m.cpu.string_busy);});
    for (unsigned i=0;i<20;++i) m.tick();
    check(m.cpu.string_busy && m.reg(1)==count,"architectural ECX moved inside an admission");
    m.cpu.manual_intr=1;
    unsigned retired=0;
    while (!m.cpu.inta_req) {
        check(!m.cpu.stopped,"guest stopped before the interrupt");
        m.tick();
        retired+=m.cpu.retire_count;
    }
    const unsigned left=m.reg(1);
    check(!retired && m.cpu.pc==rep && !m.cpu.string_busy && left==count-64 &&
          m.reg(6)==string_src+4*(count-left) && m.reg(7)==string_dst+4*(count-left) &&
          std::equal(expected.begin()+string_dst,expected.begin()+string_dst+4*(count-left),m.view().begin()+string_dst) &&
          m.dword(string_dst+4*(count-left))==0,
          "interrupt did not find a yielded REP MOVSD at its prefix with completed elements only");
    m.irq(rep,0);
    m.until([&]{return m.cpu.pc==0x480;});
    check(m.reg(4)==0x7000-12 && m.dword(0x6ff4)==rep && m.dword(0x6ff8)==8 &&
          (m.dword(0x6ffc)&0x10200)==0x10200,"interrupted REP MOVSD pushed the wrong frame or no RF");
    do {
        m.tick();
        retired+=m.cpu.retire_count;
    } while (!m.cpu.stopped);
    for (unsigned i=0;i<8;++i) m.tick();
    check(m.cpu.pc==rep+2 && m.cpu.stop_reason==1 && m.reg(1)==0 && m.reg(3)==1 &&
          m.reg(6)==string_src+4*count && m.reg(7)==string_dst+4*count && m.reg(4)==0x7000 &&
          !(m.cpu.eflags&0x10000) && same_memory(m,expected),
          "REP MOVSD did not resume correctly after its interrupt");
}

// The element that faults leaves no trace, even when only its second page is
// absent: the frame names the prefix, the registers count completed
// elements, and the copy finishes after the repair.
void string_move_fault(bool store, bool split, unsigned lead) {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    // lead more elements complete first, so that loads run ahead of the
    // stores by the time one faults.
    constexpr unsigned start=0x2000;
    const unsigned count=16+lead, edge=(split ? 0x3ff2 : 0x3ff0)-4*lead, done=(split ? 3 : 4)+lead;
    string_entry(m,start);
    const unsigned src=store ? string_src : edge, dst=store ? edge : string_dst;
    auto code=string_setup(src,dst,count);
    code.insert(code.begin(),0xfc);
    const unsigned rep=start+code.size();
    code.insert(code.end(),{0xf3,0xa5,0xf4});
    put_code(m,start,code);
    fill_pattern(m,string_src,4*count);
    fill_pattern(m,edge,16+4*lead);
    fill_pattern(m,0x8000,0x40);
    const std::vector<uint8_t> initial=m.ram;
    std::vector<uint8_t> expected=m.ram;
    // Linear 4000h is physical 8000h once mapped.
    for (unsigned n=0;n<count;++n)
        for (unsigned i=0;i<4;++i) {
            const unsigned s=src+4*n+i, d=dst+4*n+i;
            expected[d>=0x4000 && d<0x5000 ? d+0x4000 : d]=expected[s>=0x4000 && s<0x5000 ? s+0x4000 : s];
        }
    m.until([&]{return m.cpu.pc==0x400;});
    check(m.string_clocks!=0,"faulting REP MOVSD did not run in the fast engine");
    check(m.cpu.last_vector==14 && !m.cpu.retire_count && m.cpu.cr2==0x4000 && m.reg(4)==0x7000-16 &&
          m.dword(0x6ff0)==(store ? 2u : 0u) && m.dword(0x6ff4)==rep && m.dword(0x6ff8)==8,
          "REP MOVSD page fault pushed the wrong frame or linear address");
    check(m.reg(1)==count-done && m.reg(6)==src+4*done && m.reg(7)==dst+4*done,
          "REP MOVSD page fault did not leave completed elements only");
    check(std::equal(expected.begin()+dst,expected.begin()+dst+4*done,m.view().begin()+dst) &&
          std::equal(initial.begin()+dst+4*done,initial.begin()+(store ? 0x4000 : dst+4*count),m.view().begin()+dst+4*done) &&
          std::equal(initial.begin()+0x8000,initial.begin()+0x8040,m.view().begin()+0x8000),
          "REP MOVSD page fault lost a completed element or stored part of the faulting one");
    unsigned retired=0;
    do {
        m.tick();
        retired+=m.cpu.retire_count;
    } while (!m.cpu.stopped);
    for (unsigned i=0;i<8;++i) m.tick();
    check(m.cpu.pc==rep+2 && m.cpu.stop_reason==1 && m.reg(1)==0 && m.reg(4)==0x7000 &&
          m.reg(6)==src+4*count && m.reg(7)==dst+4*count && same_memory(m,expected),
          "REP MOVSD did not complete after its page fault was repaired");
}

// VGA memory is a device: every element is one ordered word store.
// A copy into video memory runs on into a page that maps its own source, at
// a distance its loads would reach if they still ran ahead.
void string_move_vga_end(int apart) {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    // The element that lands at the page's start finds the source at apart.
    constexpr unsigned start=0x3000, page=0xa1000, count=62, video=30;
    const unsigned src=string_src+0x1000-4*video-apart, dst=page-4*video;
    string_entry(m,start);
    m.put_dword(0xa000+4*(page>>12),(string_src+0x1000)|3);
    std::vector<uint8_t> code={0xfc};
    // The first copy brings the source and the translation in: a walk would
    // make the loads sent before it ask again.
    for (unsigned pass=0;pass<2;++pass) {
        const auto setup=string_setup(src,pass ? dst : page+0x400,count);
        code.insert(code.end(),setup.begin(),setup.end());
        code.insert(code.end(),{0xf3,0xa5});
    }
    code.push_back(0xf4);
    put_code(m,start,code);
    fill_pattern(m,string_src,0x2000);
    std::vector<uint8_t> expected=m.ram;
    model_movsd(expected,src,string_src+0x1400,count);
    model_movsd(expected,src+4*video,string_src+0x1000,count-video);
    m.cpu.mmio_ready=1; m.cpu.mmio_rvalid=1;
    do m.tick(); while (!m.cpu.stopped);
    for (unsigned i=0;i<8;++i) m.tick();
    check(m.string_clocks!=0 && m.cpu.pc==start+code.size()-1 && m.cpu.stop_reason==1 && m.reg(1)==0 &&
          m.vga.size()==video && same_memory(m,expected),
          "REP MOVSD out of video memory into its own source copied the wrong bytes");
}

// Each store leaves in order whatever the device does, and a port write
// after the copy finds them all taken. busy: clocks the device refuses
// before it takes each store.
void string_move_vga(unsigned vga, unsigned count, unsigned busy) {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    constexpr unsigned start=0x3000;
    string_entry(m,start);
    std::vector<uint8_t> code={0xfc};
    unsigned rep=0;
    for (unsigned pass=0;pass<2;++pass) {
        const auto setup=string_setup(string_src,vga,count);
        code.insert(code.end(),setup.begin(),setup.end());
        rep=start+code.size();
        code.insert(code.end(),{0xf3,0xa5,0xe6,0x80});       // OUT 80h,AL
    }
    code.push_back(0xf4);
    put_code(m,start,code);
    fill_pattern(m,string_src,4*count);
    const std::vector<uint8_t> expected=m.view();
    m.cpu.mmio_rvalid=1;
    unsigned refused=0, measured=0, writes=0;
    while (!m.cpu.stopped) {
        m.cpu.mmio_ready=refused==busy;
        const auto stores=m.vga.size();
        const auto ports=m.io_writes;
        const auto before=m.string_clocks;
        m.tick();
        refused=m.vga.size()!=stores ? 0u : std::min(refused+1,busy);
        measured+=m.io_writes==1 && m.string_clocks!=before;
        if (m.io_writes!=ports)
            check(m.vga.size()==count*++writes,"a port write passed a REP MOVSD's store to VGA memory");
    }
    for (unsigned i=0;i<8;++i) m.tick();
    check(m.string_clocks!=0 && writes==2 && m.cpu.pc==rep+4 && m.cpu.stop_reason==1 && m.reg(1)==0 &&
          m.reg(6)==string_src+4*count && m.reg(7)==vga+4*count && same_memory(m,expected),
          "REP MOVSD to VGA memory lost a register or wrote guest RAM");
    check(m.vga.size()==2*count,"REP MOVSD to VGA memory did not store once an element");
    for (unsigned n=0;n<2*count;++n)
        check(m.vga[n][0]==((vga>>2)+n%count) && m.vga[n][1]==m.dword(string_src+4*(n%count)) && m.vga[n][2]==0xf,
              "REP MOVSD to VGA memory stored the wrong word or order");
    if (count==48 && busy==0) {
        std::cout<<"REP MOVSD: "<<count<<" resident dwords to VGA memory in "<<measured<<" clocks\n";
        check(measured==2*count+10,"resident REP MOVSD to VGA memory did not cost two clocks an element");
    }
}

// The owner holds the CPU and other masters take the bus at any clock of a
// copy: every element still moves once and in order, and a DMA read finds
// memory as the copy has left it.
void string_move_beside(bool video, unsigned period, unsigned length, bool dma) {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    constexpr unsigned start=0x3000, count=60;
    const unsigned dst=video ? 0xa0f90 : string_dst+0xf90;
    string_entry(m,start);
    std::vector<uint8_t> code={0xfc};
    for (unsigned pass=0;pass<2;++pass) {
        const auto setup=string_setup(string_src+0x104,dst,count);
        code.insert(code.end(),setup.begin(),setup.end());
        code.insert(code.end(),{0xf3,0xa5});
    }
    code.push_back(0xf4);
    put_code(m,start,code);
    fill_pattern(m,string_src,0x400);
    std::vector<uint8_t> expected=m.ram;
    if (!video) model_movsd(expected,string_src+0x104,dst,count);
    const std::vector<uint8_t> initial=m.view();
    m.cpu.mmio_ready=1; m.cpu.mmio_rvalid=1;
    unsigned phase=0, probes=0;
    while (!m.cpu.stopped) {
        ++phase;
        if (dma) {
            if (!m.cpu.dma_valid && phase%period==0) {
                m.cpu.dma_addr=video ? string_src+0x104+probes%64 : dst+probes*13%(4*count);
                m.cpu.dma_write=0; m.cpu.dma_valid=1;
                ++probes;
            }
        } else m.cpu.hold=phase%period<length;
        m.tick();
        if (m.dma_accepted) {
            const unsigned address=m.cpu.dma_addr;
            check(m.dma_data==initial[address] || m.dma_data==expected[address],"DMA beside a REP MOVSD read neither value");
            m.cpu.dma_valid=0;
        }
    }
    m.cpu.hold=0; m.cpu.dma_valid=0;
    for (unsigned i=0;i<8;++i) m.tick();
    check(m.string_clocks!=0 && m.cpu.pc==start+code.size()-1 && m.cpu.stop_reason==1 && m.reg(1)==0 &&
          m.reg(6)==string_src+0x104+4*count && m.reg(7)==dst+4*count && same_memory(m,expected),
          "REP MOVSD beside a hold or DMA copied the wrong bytes");
    check(m.vga.size()==(video ? 2*count : 0),"REP MOVSD beside a hold or DMA did not store once an element");
    for (unsigned n=0;n<m.vga.size();++n)
        check(m.vga[n][0]==(dst>>2)+n%count && m.vga[n][1]==m.dword(string_src+0x104+4*(n%count)),
              "REP MOVSD beside a hold or DMA stored the wrong word or order");
}

// The first store marks its page written in a page table entry the copy has
// already sent a load of. That load is not used.
void string_move_page_table() {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    constexpr unsigned start=0x3000, page=0x24, count=8, src=0xa000+4*page-4, dst=page<<12, warm=0x12000;
    string_entry(m,start);
    std::vector<uint8_t> code={0xfc};
    for (unsigned to : {warm,dst}) {                                // the first copy brings the entries in
        const auto setup=string_setup(src,to,count);
        code.insert(code.end(),setup.begin(),setup.end());
        code.insert(code.end(),{0xf3,0xa5});
    }
    code.push_back(0xf4);
    put_code(m,start,code);
    m.until([&]{return bool(m.cpu.stopped) || m.cpu.pc==start+code.size()-1;});
    for (unsigned i=0;i<64;++i) m.tick();
    check(m.dword(warm+4)==((page<<12)|3) && m.dword(dst)==(((page-1)<<12)|3) && m.dword(dst+4)==((page<<12)|0x63),
          "REP MOVSD kept a page table entry from before its own store marked it");
}

// An x87 load after a copy to video memory reads the device, not the store.
void string_move_vga_read(unsigned nops) {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    constexpr unsigned start=0x3000, count=12, dst=0xa0040;   // the device reads as zero
    m.put_dword(0x5000,~0u);
    string_entry(m,start);
    std::vector<uint8_t> code={0xfc,0xdb,0xe3};
    for (unsigned pass=0;pass<2;++pass) {                           // the second pass has the page's promise
        const auto setup=string_setup(string_src,dst,count);
        code.insert(code.end(),setup.begin(),setup.end());
        code.insert(code.end(),{0xf3,0xa5});
        code.insert(code.end(),nops,0x90);
        code.insert(code.end(),{0xdb,0x05,uint8_t(dst+4*count-4),0x00,0x0a,0x00,0xdb,0x1d,0x00,0x50,0x00,0x00}); // FILD, FISTP
    }
    code.push_back(0xf4);
    put_code(m,start,code);
    fill_pattern(m,string_src,4*count);
    m.cpu.mmio_ready=1; m.cpu.mmio_rvalid=1;
    while (!m.cpu.stopped) m.tick();
    for (unsigned i=0;i<64;++i) m.tick();
    check(m.cpu.pc==start+code.size()-1 && m.vga.size()==2*count && m.dword(0x5000)==0,
          "x87 load after a REP MOVSD to video memory took the stored value");
}

// Copies between random pages, near and far, with stores to the source just
// before, loads and x87 moves of the destination just after, cold and warm
// lines, holds and slow memory, against a model of the same program.
void string_move_random(unsigned seed) {
    std::mt19937 random(seed);
    const auto pick=[&](unsigned n){return unsigned(random()%n);};
    constexpr unsigned start=0x2000, log=0x5000, counts=0x6000, low=0x10000, high=0x2e000;
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    string_entry(m,start);
    m.clock_limit=200000;
    m.free_bus=pick(2); m.beat_gap=1+pick(3);
    const unsigned latency=pick(40), hold=pick(3) ? 0 : 20+pick(60);
    for (unsigned a=low;a<high;++a) m.dram[a]=random();
    std::vector<uint8_t> expected=m.dram, code={0xfc,0xdb,0xe3};    // CLD; FNINIT
    unsigned logged=0;
    const auto bytes=[&](std::initializer_list<uint8_t> b){code.insert(code.end(),b);};
    const auto dword=[&](unsigned v){for (int i=0;i<4;++i) code.push_back(v>>(8*i));};
    const auto store=[&](unsigned a,unsigned v,unsigned n){for (unsigned i=0;i<n;++i) expected[a+i]=v>>(8*i);};
    const auto load=[&](unsigned a){return expected[a]|expected[a+1]<<8|expected[a+2]<<16|unsigned(expected[a+3])<<24;};
    const auto next_log=[&](unsigned v){store(log+4*logged,v,4); return log+4*logged++;};
    const auto log_load=[&](unsigned a){bytes({0xa1}); dword(a); bytes({0xa3}); dword(next_log(load(a)));};
    const auto log_x87=[&](unsigned a){                             // FILD, FISTP qword
        const unsigned first=load(a), second=load(a+4);
        bytes({0xdf,0x2d}); dword(a); bytes({0xdf,0x3d}); dword(next_log(first)); next_log(second);
    };
    std::array<unsigned,4> offsets;
    for (auto& o : offsets) o=pick(0x1000);
    const auto place=[&]{                                           // often one cache set, often aligned
        const unsigned offset=pick(3) ? (offsets[pick(4)]+pick(64))&0xfff : pick(0x1000);
        return low+0x1000*pick(0x1d)+(pick(3) ? offset&~3u : offset);
    };
    for (unsigned i=0;i<2;++i) { const unsigned v=random(); store(counts+4*i,v,4); m.put_dword(counts+4*i,v); }
    unsigned last=place();
    for (unsigned steps=4+pick(14);steps;--steps) {
        const unsigned count=pick(6) ? 1+pick(24) : pick(160), src=pick(3) ? place() : last;
        const unsigned dst=pick(4) ? place() : std::max(low,src+pick(400)-200), kind=pick(3), tail=pick(3) ? 0 : pick(4);
        last=dst;
        for (unsigned n=pick(4);n;--n) {
            const unsigned a=src+pick(4*count+8), v=random();
            if (pick(2)) { bytes({0xc6,0x05}); dword(a); code.push_back(v); store(a,v,1); }
            else { bytes({0xc7,0x05}); dword(a); dword(v); store(a,v,4); }
        }
        for (unsigned n=pick(3);n;--n) log_x87(src+4*pick(count+1));
        if (kind==0) {                                              // the registers come from memory
            const unsigned at=counts+12*steps, values[]={src,dst,count};
            for (unsigned i=0;i<3;++i) { store(at+4*i,values[i],4); m.put_dword(at+4*i,values[i]); }
            bytes({0x8b,0x35}); dword(at); bytes({0x8b,0x3d}); dword(at+4); bytes({0x8b,0x0d}); dword(at+8);
        } else {
            const auto setup=string_setup(src,dst,count);
            code.insert(code.end(),setup.begin(),setup.end());
        }
        code.insert(code.end(),pick(4),0x90);
        for (unsigned n=pick(3);n;--n) {                            // the prefix follows a store to the source
            const unsigned a=src+(pick(2) ? pick(12) : pick(4*count+8)), v=random();
            switch (pick(6)) {
            case 0: bytes({0xc6,0x05}); dword(a); code.push_back(v); store(a,v,1); break;
            case 1: bytes({0x66,0xc7,0x05}); dword(a); code.push_back(v); code.push_back(v>>8); store(a,v,2); break;
            case 2: bytes({0x83,0x05}); dword(a); code.push_back(v&0x7f); store(a,load(a)+(v&0x7f),4); break;
            case 3: { const unsigned from=load(counts), after=load(counts+4);
                      bytes({0xdf,0x2d}); dword(counts); bytes({0xdf,0x3d}); dword(a); store(a,from,4); store(a+4,after,4); break; }
            default: bytes({0xc7,0x05}); dword(a); dword(v); store(a,v,4);
            }
        }
        if (!pick(4)) bytes({0xeb,0x00});
        bytes({0xf3,0xa5});
        model_movsd(expected,src,dst,count);
        if (pick(2)) {
            bytes({0x89,0x35}); dword(next_log(src+4*count));
            bytes({0x89,0x3d}); dword(next_log(dst+4*count));
            bytes({0x89,0x0d}); dword(next_log(0));
        }
        for (unsigned n=pick(3);n;--n) log_x87(dst+4*pick(count+1));
        if (tail) {
            bytes({0xb9,uint8_t(tail),0,0,0,0xf3,0xa4});
            for (unsigned i=0;i<tail;++i) expected[dst+4*count+i]=expected[src+4*count+i];
        }
        for (unsigned n=pick(4);n;--n) log_load(dst+pick(4*count+4));
        if (!pick(3)) log_load(src+pick(4*count+1));
    }
    code.push_back(0xf4);
    check(start+code.size()<0x4000 && log+4*logged<counts,"random REP MOVSD program is too long");
    put_code(m,start,code);
    std::copy(code.begin(),code.end(),expected.begin()+start);
    while (!m.cpu.stopped) {
        const size_t owed=m.beats.size();
        m.cpu.hold=hold && m.clocks%hold<3;
        m.tick();
        if (m.beats.size()>owed) m.response_at+=latency;
    }
    m.cpu.hold=0;
    for (unsigned i=0;i<4000;++i) m.tick();                         // the store buffer drains
    const auto memory=m.view();
    check(m.cpu.pc==start+code.size()-1,"random REP MOVSD program stopped early");
    for (unsigned a=start;a<high+0x1000;++a)
        if ((a<0x7000 || a>=low) && memory[a]!=expected[a]) {
            std::cerr<<"seed "<<seed<<" address "<<std::hex<<a<<"\n";
            throw std::runtime_error("random REP MOVSD program left the wrong bytes");
        }
}

// Clocks a warm loop takes per iteration, its first instruction at each
// offset of a line in turn: one for each pair or lone instruction and one for
// the taken branch, whichever line the bytes lie in. Offsets not named in
// slower take that; those named take the clocks more given.
void warm_loop_clocks() {
    struct Shape { const char* name; unsigned clocks; std::vector<uint8_t> body; std::vector<std::array<unsigned,3>> slower; };
    const std::vector<uint8_t> add6={0x81,0xc3,1,0,0,0};             // ADD EBX,1
    std::vector<uint8_t> sevens, sixteens;
    for (unsigned n=0;n<4;++n) { sevens.insert(sevens.end(),add6.begin(),add6.end()); sevens.push_back(0x42); }
    for (unsigned n=0;n<3;++n) {                                     // CMP [5000h],1 and ADD EBX,1: a pair of sixteen bytes
        sixteens.insert(sixteens.end(),{0x81,0x3d,0,0x50,0,0,1,0,0,0});
        sixteens.insert(sixteens.end(),add6.begin(),add6.end());
    }
    const std::vector<Shape> shapes={
        {"alone",2,{},{}},
        {"four adds",4,{0x01,0xd8,0x01,0xda,0x01,0xd8,0x01,0xda},{}},
        {"a load",4,{0xa1,0,0x50,0,0,0x01,0xc3},{}},
        {"seven-byte pairs",6,sevens,{{10,15,1}}},
        {"sixteen-byte pairs",6,sixteens,{{1,5,2},{6,6,1},{7,13,2},{14,15,3}}}};
    for (const auto& shape : shapes) for (unsigned offset=0;offset<16;++offset) {
        unsigned taken[2];
        for (unsigned r=0;r<2;++r) {
            Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
                     0x66,0xea,0,1,0,0,8,0});
            constexpr unsigned start=0x3000;
            string_entry(m,start);
            std::vector<uint8_t> code={0xb9,uint8_t(r ? 30 : 10),0,0,0};
            code.insert(code.end(),16+offset-code.size(),0x90);
            code.insert(code.end(),shape.body.begin(),shape.body.end());
            code.push_back(0x49);                                    // DEC ECX; JNZ; HLT
            code.insert(code.end(),{0x75,uint8_t(16+offset-code.size()-2),0xf4});
            put_code(m,start,code);
            while (!m.cpu.stopped) m.tick();
            taken[r]=m.clocks;
        }
        unsigned expected=shape.clocks;
        for (const auto& s : shape.slower) if (offset>=s[0] && offset<=s[1]) expected+=s[2];
        if (taken[1]-taken[0]!=20*expected) {
            std::cerr<<"warm loop, "<<shape.name<<", offset "<<offset<<": "<<(taken[1]-taken[0])/20.0<<" clocks, not "<<expected<<"\n";
            throw std::runtime_error("a warm loop waited for instruction bytes");
        }
    }
}

// A committed x87 store has no reply. The instruction after it runs into a
// page not yet translated, which must still be asked for.
void x87_commit_before_page_end(unsigned bytes) {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    std::vector<uint8_t> code={0xdb,0xe3};                           // FNINIT
    code.insert(code.end(),{0xdb,0x05,0x00,0x50,0,0});               // FILD [5000h]
    code.insert(code.end(),{0xdb,0x15,0x04,0x50,0,0});               // FIST [5004h], which brings its line in
    code.insert(code.end(),24,0x90);
    code.insert(code.end(),{0xdb,0x1d,0x04,0x50,0,0});               // FISTP [5004h]
    const unsigned start=0x11000-bytes-unsigned(code.size());
    code.insert(code.end(),{0xb8,0x78,0x56,0x34,0x12,0xf4});         // MOV EAX,12345678h; HLT
    string_entry(m,start);
    m.put_dword(0x5000,77);
    put_code(m,start,code);
    m.until([&]{return bool(m.cpu.stopped);});
    for (unsigned i=0;i<64;++i) m.tick();
    check(m.reg(0)==0x12345678 && m.dword(0x5004)==77,"an instruction across a page end after an x87 store was lost");
}

// Programs of instructions one to ten bytes long, x87 pairs, jumps over
// junk, calls, returns and stores into later instructions, run a few times
// over with holds and slow memory, against a model of the same program.
void fetch_random(unsigned seed) {
    std::mt19937 random(seed);
    const auto pick=[&](unsigned n){return unsigned(random()%n);};
    constexpr unsigned data=0x5000, words=64, stack=0x7000;
    const unsigned start=0x11000-pick(0x600), passes=1+pick(4);
    constexpr unsigned regs[6]={0,2,3,5,6,7};
    enum Kind {Inc,AddByte,AddWord,Move,Xor,Store,Load,Branch,Jump,X87,Patch,Call,Return};
    struct Op { Kind kind; unsigned at,a,b,c; };                     // at: the immediate's or return's address
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    string_entry(m,start);
    m.clock_limit=400000;
    m.free_bus=pick(2); m.beat_gap=1+pick(3);
    const unsigned latency=pick(40), hold=pick(3) ? 0 : 20+pick(60);
    std::vector<uint8_t> code={0xdb,0xe3,0xb9,uint8_t(passes),0,0,0};
    std::array<uint32_t,8> r{};
    std::array<uint32_t,words> memory{};
    for (unsigned i=0;i<words;++i) { memory[i]=random()%100000; m.put_dword(data+4*i,memory[i]); }
    const auto bytes=[&](std::initializer_list<uint8_t> b){code.insert(code.end(),b);};
    const auto dword=[&](unsigned v){for (int i=0;i<4;++i) code.push_back(v>>(8*i));};
    const auto here=[&]{return start+unsigned(code.size());};
    const auto junk=[&](unsigned n){while (n--) code.push_back(random());};
    for (unsigned i=0;i<6;++i) { r[regs[i]]=random(); code.push_back(0xb8+regs[i]); dword(r[regs[i]]); }
    const unsigned top=here();
    std::vector<Op> ops;
    struct Open { unsigned op, at; }; std::vector<Open> skips;       // short branches awaiting their targets
    struct Hole { unsigned op, at; }; std::vector<Hole> patches;
    const unsigned count=30+pick(90), mix=pick(3);
    for (unsigned n=0;n<count;++n) {
        while (!skips.empty() && ops[skips[0].op].c==n) {
            code[skips[0].at-start]=here()-skips[0].at-1; skips.erase(skips.begin());
        }
        const unsigned roll=pick(mix==0 ? 7 : 24), d=regs[pick(6)], e=regs[pick(6)], w=pick(words);
        Op op{};
        if (roll<7) op.kind=Kind(roll);
        else if (roll<12) op.kind=Branch; else if (roll<15) op.kind=Jump; else if (roll<18) op.kind=X87;
        else if (roll<20) op.kind=Patch; else if (roll<22) op.kind=Call; else op.kind=Return;
        if (op.kind==Branch && !skips.empty()) op.kind=AddByte;
        op.a=d; op.b=e; op.c=w;
        switch (op.kind) {
        case Inc: code.push_back(0x40+d); break;
        case AddByte: bytes({0x83,uint8_t(0xc0+d),uint8_t(pick(128))}); op.at=here()-1; break;
        case AddWord: bytes({0x81,uint8_t(0xc0+d)}); op.at=here(); dword(random()); break;
        case Move: code.push_back(0xb8+d); op.at=here(); dword(random()); break;
        case Xor: bytes({0x31,uint8_t(0xc0+8*e+d)}); break;
        case Store: bytes({0xc7,0x05}); dword(data+4*w); op.at=here(); dword(random()%100000); break;
        case Load: bytes({0x8b,uint8_t(5+8*d)}); dword(data+4*w); break;
        case Branch:                                                 // CMP r,imm8; JB/JAE/JZ/JNZ over up to three
            op.b=pick(4); bytes({0x83,uint8_t(0xf8+d),uint8_t(pick(128))}); op.at=here()-1;
            bytes({uint8_t(0x72+op.b),0}); op.c=n+2+pick(3); skips.push_back({n,here()-1}); break;
        case Jump: { const unsigned over=pick(24);
            if (pick(2)) bytes({0xeb,uint8_t(over)}); else { code.push_back(0xe9); dword(over); }
            junk(over); break; }
        case X87:                                                    // FILD a; FILD b; FADD; FXCH; FISTP; FISTP
            op.a=pick(words); op.b=pick(words);
            bytes({0xdb,0x05}); dword(data+4*op.a); bytes({0xdb,0x05}); dword(data+4*op.b);
            bytes({0xd8,0xc1,0xd9,0xc9});
            bytes({0xdb,0x1d}); dword(data+4*w); bytes({0xdb,0x1d}); dword(data+4*((w+7)%words)); break;
        case Patch: bytes({0xc6,0x05}); patches.push_back({n,here()}); dword(0); op.at=here(); code.push_back(pick(128)); break;
        case Call: { const unsigned over=pick(20);                   // CALL over junk; POP r
            code.push_back(0xe8); dword(over); op.at=here(); junk(over); code.push_back(0x58+d); break; }
        case Return: { const unsigned over=pick(20);                 // PUSH target; RET
            code.push_back(0x68); dword(here()+5+over); code.push_back(0xc3); junk(over); break; }
        }
        ops.push_back(op);
    }
    for (const auto& s : skips) { code[s.at-start]=here()-s.at-1; ops[s.op].c=std::min(ops[s.op].c,count); }
    for (const auto& h : patches) {                                  // an immediate byte, often of the next few
        std::vector<unsigned> targets;
        for (unsigned n=0;n<count;++n) if (ops[n].kind==AddByte || ops[n].kind==AddWord || ops[n].kind==Move) targets.push_back(n);
        std::vector<unsigned> near;
        for (unsigned n : targets) if (n>h.op && n<h.op+6) near.push_back(n);
        const auto& from=near.empty() ? targets : near;
        const unsigned at=from.empty() ? data-4 : ops[from[pick(from.size())]].at;
        ops[h.op].b=at;
        for (unsigned i=0;i<4;++i) code[h.at-start+i]=at>>(8*i);
    }
    code.push_back(0x49); bytes({0x0f,0x85}); dword(top-(here()+4)); // DEC ECX; JNZ top; HLT
    code.push_back(0xf4);
    check(here()<0x13000,"random fetch program is too long");
    put_code(m,start,code);
    const auto imm=[&](unsigned at){const auto *c=&code[at-start]; return c[0]|c[1]<<8|c[2]<<16|uint32_t(c[3])<<24;};
    for (unsigned pass=0;pass<passes;++pass) for (unsigned n=0;n<count;++n) {
        const Op& op=ops[n];
        switch (op.kind) {
        case Inc: ++r[op.a]; break;
        case AddByte: r[op.a]+=int8_t(code[op.at-start]); break;
        case AddWord: r[op.a]+=imm(op.at); break;
        case Move: r[op.a]=imm(op.at); break;
        case Xor: r[op.a]^=r[op.b]; break;
        case Store: memory[op.c]=imm(op.at); break;
        case Load: r[op.a]=memory[op.c]; break;
        case Branch: { const uint32_t v=int8_t(code[op.at-start]), x=r[op.a];
            if (op.b==0 ? x<v : op.b==1 ? x>=v : op.b==2 ? x==v : x!=v) n=op.c-1;
            break; }
        case X87: { const int64_t a=int32_t(memory[op.a]), sum=a+int32_t(memory[op.b]);
            memory[op.c]=a; memory[(op.c+7)%words]=sum==int32_t(sum) ? uint32_t(sum) : 0x80000000u; break; }
        case Patch: if (op.b>=start) code[op.b-start]=code[op.at-start]; break;
        case Call: r[op.a]=op.at; break;
        default: break;
        }
    }
    while (!m.cpu.stopped) {
        const size_t owed=m.beats.size();
        m.cpu.hold=hold && m.clocks%hold<3;
        m.tick();
        if (m.beats.size()>owed) m.response_at+=latency;
    }
    m.cpu.hold=0;
    for (unsigned i=0;i<4000;++i) m.tick();                          // the store buffer drains
    bool good=m.cpu.pc==here()-1 && m.reg(1)==0 && m.reg(4)==stack;
    for (unsigned i : regs) good&=m.reg(i)==r[i];
    for (unsigned i=0;i<words;++i) good&=m.dword(data+4*i)==memory[i];
    if (!good) std::cerr<<"seed "<<seed<<" stopped at "<<std::hex<<m.cpu.pc<<"\n";
    check(good,"random fetch program left the wrong result");
}

// The copy replaces the instructions after its own prefix. Whether the
// replaced bytes arrive before or after a yield, only the new ones execute.
void string_move_over_code(bool late) {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    constexpr unsigned start=0x3000, count=70;
    string_entry(m,start);
    const unsigned rep=start+1+15, after=rep+2;
    const unsigned dst=late ? after-4*(count-2) : after;
    auto code=string_setup(string_src,dst,count);
    code.insert(code.begin(),0xfc);
    code.insert(code.end(),{0xf3,0xa5,0x43,0x43,0x43,0xf4,0xf4,0xf4,0xf4,0xf4}); // INC EBX three times; HLT
    fill_pattern(m,string_src,4*count);
    fill_pattern(m,dst,4*count);
    // The elements landing after the prefix are INC EDX; INC EDX; NOP...; HLT.
    m.put(string_src+(late ? 4*(count-2) : 0),{0x42,0x42,0x90,0x90,0x90,0x90,0x90,0xf4});
    put_code(m,start,code);
    std::vector<uint8_t> expected=m.ram;
    model_movsd(expected,string_src,dst,count);
    m.until([&]{return m.cpu.pc==rep;});
    const unsigned before=m.reg(2);
    unsigned retired=0;
    do {
        m.tick();
        retired+=m.cpu.retire_count;
    } while (!m.cpu.stopped);
    for (unsigned i=0;i<8;++i) m.tick();
    check(m.string_clocks!=0 && m.cpu.pc==after+7 && m.cpu.stop_reason==1 && m.reg(1)==0 &&
          m.reg(2)==before+2 && m.reg(3)==0 && m.reg(6)==string_src+4*count && m.reg(7)==dst+4*count &&
          same_memory(m,expected),
          "REP MOVSD over the following code executed a stale byte or lost the copy");
}

// The patched line is in the instruction cache but not in the fetch window
// when its store is acknowledged. A jump there must wait for the write.
// With the alias page already translated the store is acknowledged before
// the target line arrives; otherwise its page walk lets the line arrive first.
void paged_packet_patch_branch_target(bool translated) {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    // The patching store and its jump sit in lines the first pass already
    // fetched, so nothing else occupies the memory port when they run.
    constexpr unsigned entry=0x3010, patcher=0x3014, first=0x3020, target=0x3800;
    paged_packet_entry(m,entry);
    m.put(entry,{0x85,0xdb,0x74,0x0c,                   // TEST EBX,EBX; JE first
                 0xc6,0x05,0x00,0x68,0,0,0x41,          // MOV byte [6800h],41h: the alias of target
                 0xe9,0xe0,0x07,0,0});                  // JMP target
    if (translated) m.put(first,{0xc6,0x05,0xf0,0x6f,0,0,0, // MOV byte [6FF0h],0
                                 0xe9,0xd4,0x07,0,0});      // JMP target
    else m.put(first,{0xe9,0xdb,0x07,0,0});             // JMP target
    m.put(target,{0x43,0x85,0xc9,0x75,0x05,             // INC EBX (patched to INC ECX); TEST ECX,ECX; JNE done
                  0xe9,0x06,0xf8,0xff,0xff,             // JMP entry
                  0xf4});                               // done: HLT (diagnostic stop)
    m.until([&]{return m.cpu.pc==patcher;});
    check((m.cpu.cr0&0x80000000u) && m.reg(3)==1 && !m.reg(1),"patch target did not run once before its patch");
    const auto events=m.bus.size();
    m.block_writes=true;
    m.until([&]{return m.cpu.av_write && m.cpu.av_wait;});
    for (unsigned i=0;i<12;++i) {
        m.tick();
        check(m.ram[target]==0x43 && m.reg(3)==1 && !m.reg(1),
              "stale branch-target bytes executed while their patch was held");
    }
    m.block_writes=false;
    m.until([&]{return bool(m.cpu.stopped);});
    // A store of the first pass may still be buffered at the patcher.
    const auto patches=std::count_if(m.bus.begin()+events,m.bus.end(),
                                     [&](const Guest::BusEvent& e){return e.write && e.address==target;});
    check(m.cpu.pc==target+10 && m.cpu.stop_reason==1 && m.ram[target]==0x41 && patches==1 &&
          m.reg(3)==1 && m.reg(1)==1,"patched branch target did not execute its new bytes exactly once");
}

// A store into the second line of a move that a jump then reaches. Both
// lines are already in the instruction cache and the store's page is
// translated, so neither line is fetched when the store is acknowledged.
void paged_packet_patch_crossing_target() {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    constexpr unsigned entry=0x3010, patcher=0x3014, first=0x3020, target=0x380e;
    paged_packet_entry(m,entry);
    m.put(entry,{0x85,0xdb,0x74,0x0c,                   // TEST EBX,EBX; JE first
                 0xc6,0x05,0x10,0x68,0,0,0x41,          // MOV byte [6810h],41h: the alias of target+2
                 0xe9,0xee,0x07,0,0});                  // JMP target
    m.put(first,{0xc6,0x05,0xf0,0x6f,0,0,0,             // MOV byte [6FF0h],0
                 0xe9,0xe2,0x07,0,0});                  // JMP target
    m.put(target,{0xb8,0x44,0x33,0x22,0x11,             // MOV EAX,11223344h (patched to 11224144h)
                  0x43,0x83,0xfb,0x02,0x74,0x05,        // INC EBX; CMP EBX,2; JE done
                  0xe9,0xf2,0xf7,0xff,0xff,             // JMP entry
                  0xf4});                               // done: HLT (diagnostic stop)
    m.until([&]{return m.cpu.pc==patcher;});
    check((m.cpu.cr0&0x80000000u) && m.reg(3)==1 && m.reg(0)==0x11223344,
          "crossing patch target did not run once before its patch");
    const auto events=m.bus.size();
    m.block_writes=true;
    m.until([&]{return m.cpu.av_write && m.cpu.av_wait;});
    for (unsigned i=0;i<12;++i) {
        m.tick();
        check(m.ram[target+2]==0x33 && m.reg(3)==1 && m.reg(0)==0x11223344,
              "stale second-line bytes executed while their patch was held");
    }
    m.block_writes=false;
    m.until([&]{return bool(m.cpu.stopped);});
    // A store of the first pass may still be buffered at the patcher.
    const auto patches=std::count_if(m.bus.begin()+events,m.bus.end(),
                                     [&](const Guest::BusEvent& e){return e.write && e.address==((target+2)&~15u);});
    check(m.cpu.pc==target+16 && m.cpu.stop_reason==1 && m.ram[target+2]==0x41 && patches==1 &&
          m.reg(3)==2 && m.reg(0)==0x11224144,"patched second line did not execute its new bytes exactly once");
}

// A store two lines ahead of itself, into an instruction that straight-line
// code then reaches. That line is in the instruction cache and the store's
// page is translated, so the line is neither held nor requested when the
// store is acknowledged.
void paged_packet_patch_line_after_next() {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    constexpr unsigned warm=0x37f0, start=0x3800, patcher=start+4, patched=start+0x24;
    paged_packet_entry(m,warm);
    m.put(warm,{0xc6,0x05,0xf0,0x6f,0,0,0,               // MOV byte [6FF0h],0
                0xe9,0x04,0,0,0});                       // JMP start
    m.put(start,{0x85,0xdb,0x74,0x07,                    // TEST EBX,EBX; JE start+0Bh
                 0xc6,0x05,0x24,0x68,0,0,0x41,           // MOV byte [6824h],41h: the alias of patched
                 0xba,1,0,0,0,0xbe,2,0,0,0,0xbf,3,0,0,0, // MOV EDX,1; MOV ESI,2; MOV EDI,3
                 0xbd,4,0,0,0,0xba,5,0,0,0,              // MOV EBP,4; MOV EDX,5
                 0x43,0x85,0xc9,0x75,0x05,               // INC EBX (patched to INC ECX); TEST ECX,ECX; JNE done
                 0xe9,0xd2,0xff,0xff,0xff,               // JMP start
                 0xf4});                                 // done: HLT (diagnostic stop)
    m.until([&]{return m.cpu.pc==patcher;});
    check((m.cpu.cr0&0x80000000u) && m.reg(3)==1 && !m.reg(1),"straight-line patch target did not run once before its patch");
    const auto writes=m.writes;
    m.block_writes=true;
    m.until([&]{return m.cpu.av_write && m.cpu.av_wait;});
    for (unsigned i=0;i<12;++i) {
        m.tick();
        check(m.ram[patched]==0x43 && m.reg(3)==1 && !m.reg(1),
              "stale bytes two lines ahead executed while their patch was held");
    }
    m.block_writes=false;
    m.until([&]{return bool(m.cpu.stopped);});
    check(m.cpu.pc==patched+10 && m.cpu.stop_reason==1 && m.ram[patched]==0x41 && m.writes==writes+1 &&
          m.reg(3)==1 && m.reg(1)==1 && m.reg(2)==5,"patched line after the next did not execute its new bytes exactly once");
}

void scalar_same_linear_mode_switch() {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,0x10,0});
    m.put(0x200,{23,0,0,3,0,0});
    m.put(0x308,{0xff,0xff,0,0,0,0x9a,0,0,0xff,0xff,0,0,0,0x9a,0xcf,0});
    m.put(0x100,{0xeb,0x1e});
    // CS.D=1 reads a 16-bit pointer (0008:0120), changing mode at the
    // same linear head. CS.D=0 reads the same bytes as 0010:00080120.
    m.put(0x120,{0x66,0xea,0x20,1,8,0,0x10,0});
    m.put(0x80120,{0xbb,0x78,0x56,0x34,0x12,0xf4});
    m.until([&]{return m.cpu.pc==0x120 && m.cpu.cs==0x10;});
    m.until([&]{return m.cpu.pc==0x120 && m.cpu.cs==8;});
    check(m.cpu.retire_count==1,"same-linear code-mode change did not retire once");
    m.until([&]{return bool(m.cpu.stopped);});
    check(m.cpu.pc==0x80125 && m.cpu.cs==0x10 && m.reg(3)==0x12345678 && m.cpu.stop_reason==1,
          "same-linear scalar packet lost code width after descriptor change");
}

void scalar_source_refresh() {
    Guest m({0xb8,0x20,0,0x40,0x40,0x89,0xc3,0xf4}); // MOV AX,20h; INC AX twice; MOV BX,AX; HLT
    m.at(0);
    unsigned retired=0;
    do {
        m.tick();
        retired+=m.cpu.retire_count;
    } while (!m.cpu.stopped);
    check(retired==4 && m.cpu.pc==bios+7 && m.reg(0)==0x22 && m.reg(3)==0x22,
          "scalar register reuse read a stale value after writeback");
}

void expect_cr0_commit(Guest& m, unsigned head, unsigned next, unsigned value) {
    const unsigned before=m.cpu.cr0;
    const unsigned deadline=m.clocks+256;
    check(m.cpu.pc==head && before!=value && !m.cpu.tlb_flush,"incorrect CR0 commit setup");
    do {
        m.tick();
        if (m.cpu.cr0==before)
            check(m.cpu.pc==head && !m.cpu.retire_count && !m.cpu.tlb_flush && !m.cpu.stopped,
                  "CR0 write retired, flushed or stopped before commit");
    } while (m.cpu.cr0==before && m.clocks<deadline);
    check(m.cpu.cr0==value && m.cpu.pc==next && m.cpu.retire_count==1 && m.cpu.tlb_flush,
          "CR0, next EIP, retirement and TLB flush did not commit on the same edge");
    m.tick();
    check(!m.cpu.tlb_flush,"control write repeated the TLB flush");
}

void real_mode_lmsw_commit() {
    for (bool memory : {false,true}) {
        Guest m({0xb8,0x0b,0,0x0f,0x01,0xf0,0x43,0xf4}); // MOV AX,0Bh; LMSW AX; INC BX; HLT
        if (memory) {
            m.put(bios,{0x0f,0x01,0x36,0,0x40,0x43,0xf4}); // LMSW [4000h]; INC BX; HLT
            m.put(0x4000,{0x0b,0});
            auto uncommitted=[&]{return m.cpu.pc==bios && m.cpu.cr0==0x60000010 &&
                                       !m.cpu.retire_count && !m.cpu.tlb_flush;};
            auto held_read=[&]{return m.cpu.av_read && m.cpu.av_wait && m.cpu.av_address==operand_beat;};
            m.block_operand_read=true;
            m.until(held_read);
            for (unsigned i=0;i<5;++i) {
                m.tick();
                check(held_read() && uncommitted() && !m.reading_operand,
                      "LMSW lost its held request or committed before the memory grant");
            }
            m.block_operand_read=false;
            m.until([&]{return m.reading_operand;});
            const auto response=m.response_at; // Deliberately delayed on this line.
            for (unsigned i=0;i<7;++i) {
                m.tick();
                check(m.clocks<response && uncommitted(),"LMSW committed before its memory response");
            }
        } else m.at(3);
        expect_cr0_commit(m,bios+(memory ? 0 : 3),bios+(memory ? 5 : 6),0x6000001b);
        m.until([&]{return bool(m.cpu.stopped);});
        check(m.cpu.stop_reason==1 && m.reg(3)==1,"LMSW failed to resume at the next instruction");
    }

    // The last byte of a real-mode segment cannot supply a whole m16 operand.
    Guest fault({0x0f,0x01,0x36,0xff,0xff,0x43,0xf4}); // LMSW [FFFFh]; INC BX; HLT
    fault.put(0xffff,{0x0b});
    fault.at(0);
    constexpr unsigned crossing_beat=0x3400000+(0xffff>>4);
    const unsigned deadline=fault.clocks+256;
    do {
        fault.tick();
        check(fault.cpu.pc==bios && fault.cpu.cr0==0x60000010 && !fault.cpu.retire_count &&
              !fault.cpu.tlb_flush && !(fault.cpu.av_read && fault.cpu.av_address==crossing_beat),
              "faulting LMSW issued a read or changed control or retirement state");
    } while (!fault.cpu.stopped && fault.clocks<deadline);
    check(fault.cpu.stopped && fault.cpu.stop_reason==3 && !fault.reg(3),"LMSW lost its segment-limit fault");
}

void paging_control_commit() {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    paged_packet_entry(m,0x3000);
    constexpr unsigned head=0x118, next=0x11b;
    // The next linear instruction resolves to a different physical page
    // as soon as PG is committed. A leaked unpaged packet sets EBX to 1.
    m.put_dword(0xa000,0x5063);
    m.put(next,{0xbb,1,0,0,0,0xf4});
    m.put(0x5000+next,{0xbb,2,0,0,0,0xf4});
    m.until([&]{return m.cpu.pc==head;});
    check(m.cpu.cr0==0x60000011,"incorrect CR0 before enabling paging");
    expect_cr0_commit(m,head,next,0xe0010011);
    m.until([&]{return bool(m.cpu.stopped);});
    check(m.cpu.pc==next+5 && m.reg(3)==2 && m.cpu.stop_reason==1,
          "paging commit reused the unpaged next instruction");
}

void protected_gate(bool external_irq, bool wide = true) {
    // Load protected descriptor table, enter protected mode and transfer to
    // 32-bit code. LIDT runs through the U/V side exit.
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    m.put(0x200,{23,0,0,3,0,0});
    m.put(0x308,{0xff,0xff,0,0,0,0x9a,0xcf,0,0xff,0xff,0,0,0,0x92,0xcf,0});
    m.put(0x210,{0xff,0x07,0,0x09,0,0});
    m.put(0x940,{0x00,0x03,8,0,0,uint8_t(wide ? 0x8e : 0x86),0,0});
    m.put(0x100,{0xb8,16,0,0,0,0x8e,0xd8,0x8e,0xc0,0x8e,0xd0,
                 0xbc,0,0x70,0,0,0x0f,0x01,0x1d,0x10,0x02,0,0,
                 0xfb,0x90,0xcd,0x08,0x43,0xf4});
    m.put(0x300,{0x41,uint8_t(wide ? 0xcf : 0x66),0xcf}); // INC ECX; IRETD or IRET
    const unsigned resume_ip=external_irq ? 0x119 : 0x11b;
    if (external_irq) {
        m.put(0x119,{0x90,0x90});
        m.until([&]{return m.cpu.pc==0x118;});
        m.cpu.manual_intr=1;
        m.irq(resume_ip,0);
    }
    m.until([&]{return m.cpu.pc==0x300;});
    const unsigned step = wide ? 4 : 2;
    const unsigned frame = 0x7000-3*step;
    check(m.cpu.last_vector==8 && m.reg(4)==frame && m.word(frame)==resume_ip &&
          m.word(frame+step)==8 && (m.word(frame+2*step)&0x200) && !(m.cpu.eflags&0x200),
          "incorrect protected mode interrupt frame");
    m.until([&]{return m.cpu.pc==resume_ip && m.reg(4)==0x7000;});
    check((m.cpu.eflags&0x200) && m.reg(1)==1 &&
          m.acks==unsigned(external_irq), "protected mode interrupt return or PIC entry retired incorrectly");
}

void protected_port_io() {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    m.put(0x200,{23,0,0,3,0,0});
    m.put(0x308,{0xff,0xff,0,0,0,0x9a,0xcf,0,0xff,0xff,0,0,0,0x92,0xcf,0});
    m.put(0x100,{0xb8,16,0,0,0,0x8e,0xd8,0x8e,0xc0,0x8e,0xd0,
                 0xb8,0x11,0x22,0x33,0x44,0xe4,0x80,
                 0xba,0xf0,0x01,0,0,0x66,0xed,0xee,0xef,0xf4});
    m.cpu.fixture_io=1;
    m.cpu.fixture_rdata=0x5aa5;
    m.until([&]{return m.cpu.pc==0x112;});
    check(m.reg(0)==0x443322a5,"protected byte IN changed the upper EAX lanes");
    m.until([&]{return bool(m.cpu.stopped);});
    check(m.reg(0)==0x44335aa5 && m.cpu.pc==0x11b && m.io_writes==4,
          "protected mode I/O did not preserve width, EIP or return data");
}

void protected_string_side_exit() {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    m.put(0x200,{23,0,0,3,0,0});
    m.put(0x308,{0xff,0xff,0,0,0,0x9a,0xcf,0,0xff,0xff,0,0,0,0x92,0xcf,0});
    m.put(0x100,{0xb8,16,0,0,0,0x8e,0xd8,0x8e,0xc0,0x8e,0xd0, // load flat segments
                 0xfc,0xbe,0,0x20,1,0,0xbf,0,0x30,1,0,       // CLD; ESI, EDI
                 0xb9,1,0,0,0,0x66,0xf3,0xa5,                // REP MOVSW
                 0xb9,1,0,0,0,0xf3,0x66,0xa5,                // same prefixes in reverse
                 0xb9,2,0,0,0,0xf3,0xa5,                    // REP MOVSD
                 0xb8,0x5a,0xa5,0xb6,0xc7,0xb9,2,0,0,0,      // EAX marker and ECX
                 0xf2,0xaa,0xb9,1,0,0,0,0xf3,0xab,0xf4});    // REPNE STOSB; REP STOSD; HLT
    m.put(0x12000,{0x01,0x23,0x45,0x67,0x89,0xab,0xcd,0xef,0x12,0x34,0x56,0x78});
    m.put(0x13012,{0x7d});
    m.until([&]{return bool(m.cpu.stopped);});
    check(m.cpu.pc==0x140 && m.cpu.stop_reason==1 && m.reg(1)==0 &&
          m.reg(6)==0x1200c && m.reg(7)==0x13012,
          "protected string side exit lost EIP, count or index width");
    check(m.dword(0x13000)==0x67452301 && m.dword(0x13004)==0xefcdab89 &&
          m.dword(0x13008)==0x78563412 && m.word(0x1300c)==0x5a5a &&
          m.dword(0x1300e)==0xc7b6a55a && m.ram[0x13012]==0x7d,
          "protected string side exit changed the copy, fill or untouched byte");
}

void protected_memory_stack_side_exit() {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    m.put(0x200,{23,0,0,3,0,0});
    m.put(0x308,{0xff,0xff,0,0,0,0x9a,0xcf,0,0xff,0xff,0,0,0,0x92,0xcf,0});
    m.put(0x100,{0xb8,16,0,0,0,0x8e,0xd8,0x8e,0xc0,0x8e,0xd0,
                 0xbc,0,0x70,1,0,0xbd,0x10,0x20,1,0, // ESP and EBP
                 0xff,0x75,0xf8,0x5a,                   // PUSH [EBP-8]; POP EDX
                 0xff,0x54,0x24,4,0xf4});              // CALL [ESP+4]; HLT
    m.put_dword(0x12008,0x76543210);
    m.put_dword(0x17004,0x250);
    m.put(0x250,{0xbb,0xef,0xbe,0xad,0xde,0xc3});       // MOV EBX; RET
    m.until([&]{return bool(m.cpu.stopped);});
    check(m.cpu.pc==0x11d && m.cpu.stop_reason==1 && m.reg(4)==0x17000 &&
          m.reg(2)==0x76543210 && m.reg(3)==0xdeadbeef &&
          m.dword(0x16ffc)==0x11d,
          "protected PUSH/CALL side exit lost the source, return address or ESP");
}

void protected_multiply_side_exit() {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    m.put(0x200,{23,0,0,3,0,0});
    m.put(0x308,{0xff,0xff,0,0,0,0x9a,0xcf,0,0xff,0xff,0,0,0,0x92,0xcf,0});
    m.put(0x100,{0xb8,16,0,0,0,0x8e,0xd8,0x8e,0xc0,0x8e,0xd0,
                 0xb9,3,0,0,0,0xb8,0,0,0,0x80,0xf7,0xe1, // MUL ECX, result EDX:EAX
                 0xba,0x34,0x12,0,0, // keep EAX, pick independent destination
                 0x69,0x15,0x24,0x25,1,0,0x6d,0x4e,0xc6,0x41, // IMUL EDX,[12524h],imm32
                 0x0f,0xaf,0x0d,0x24,0x25,1,0,0xf4});         // IMUL ECX,[12524h]; HLT
    m.put_dword(0x12524,0xfffffff9);
    m.until([&]{return m.cpu.pc==0x117;});
    check(m.reg(0)==0x80000000 && m.reg(2)==1 && (m.cpu.eflags&0x801)==0x801,
          "protected MUL side exit lost the high product or overflow");
    m.until([&]{return bool(m.cpu.stopped);});
    check(m.cpu.pc==0x12d && m.cpu.stop_reason==1 && m.reg(1)==0xffffffeb &&
          m.reg(2)==uint32_t(0x41c64e6du*-7u) && !(m.cpu.eflags&0x801),
          "protected IMUL side exits lost an operand, EIP or CF/OF");
}

void protected_double_shift_side_exit() {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    m.put(0x200,{23,0,0,3,0,0});
    m.put(0x308,{0xff,0xff,0,0,0,0x9a,0xcf,0,0xff,0xff,0,0,0,0x92,0xcf,0});
    m.put(0x100,{0xb8,16,0,0,0,0x8e,0xd8,0x8e,0xc0,0x8e,0xd0,
                 0xb8,0xef,0xcd,0xab,0x89,0xba,0x67,0x45,0x23,1,
                 0x0f,0xa4,0xc2,15,                       // SHLD EDX,EAX,15
                 0xbe,0x21,0x43,0x65,0x87,0xbb,0x40,0x30,0x20,0x10,
                 0x0f,0xac,0xf3,27,                       // SHRD EBX,ESI,27
                 0xb9,4,0,0,0,0x66,0x0f,0xa5,0xd0,0xf4}); // SHLD AX,DX,CL; HLT
    const uint32_t left=(0x01234567u<<15)|(0x89abcdefu>>17);
    const uint32_t right=(0x10203040u>>27)|(0x87654321u<<5);
    const uint32_t word=(0xcdefu<<4)|((left&0xffff)>>12);
    m.until([&]{return bool(m.cpu.stopped);});
    check(m.cpu.pc==0x130 && m.cpu.stop_reason==1 && m.reg(2)==left && m.reg(3)==right &&
          m.reg(0)==(0x89ab0000u|(word&0xffff)),
          "protected double-shift side exit lost operands, width or EIP");
}

void protected_memory_divide_side_exit() {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    m.put(0x200,{23,0,0,3,0,0});
    m.put(0x308,{0xff,0xff,0,0,0,0x9a,0xcf,0,0xff,0xff,0,0,0,0x92,0xcf,0});
    m.put(0x100,{0xb8,16,0,0,0,0x8e,0xd8,0x8e,0xc0,0x8e,0xd0,
                 0xbc,0,0x70,1,0,0xb8,20,0,0,0,0x31,0xd2,
                 0xf7,0x35,0,0x25,1,0,0x89,0xc3, // DIV [12500h]; preserve quotient
                 0xb8,0xeb,0xff,0xff,0xff,0x99, // EAX=-21; CDQ
                 0xf7,0x7c,0x24,0x38,0xf4});   // IDIV [ESP+38h]; HLT
    m.put_dword(0x12500,3);
    m.put_dword(0x17038,4);
    m.until([&]{return bool(m.cpu.stopped);});
    check(m.cpu.pc==0x129 && m.cpu.stop_reason==1 && m.reg(3)==6 &&
          m.reg(0)==0xfffffffbu && m.reg(2)==0xffffffffu && m.reg(4)==0x17000,
          "protected memory divide side exit lost operands, quotient, remainder or EIP");
}

void protected_far_transfer_side_exit() {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    m.put(0x200,{23,0,0,3,0,0});
    m.put(0x308,{0xff,0xff,0,0,0,0x9a,0xcf,0,0xff,0xff,0,0,0,0x92,0xcf,0});
    m.put(0x100,{0xb8,16,0,0,0,0x8e,0xd8,0x8e,0xc0,0x8e,0xd0,
                 0xbc,0,0x70,1,0,0xcb,0xf4}); // ESP; RETF
    m.put_dword(0x17000,0x230);
    m.put_dword(0x17004,8);
    m.put(0x17008,{0xa0,2,8,0}); // Stack for the following operand-size override.
    m.put(0x230,{0xbb,0x78,0x56,0x34,0x12,0xff,0x2d,0,0x21,1,0,0xf4});
    m.put(0x12100,{0x80,2,0,0,8,0});
    m.put(0x280,{0x66,0xca,6,0,0xf4}); // RETF word, remove six parameter bytes.
    m.put(0x2a0,{0xb8,0xef,0xcd,0xab,0x89,0xff,0x1d,8,0x21,1,0,0xf4});
    m.put(0x12108,{0,4,0,0,8,0}); // Same-ring far CALL to the final helper.
    m.put(0x400,{0xb9,0x0d,0xf0,0xad,0x0b,0xcb});
    m.until([&]{return bool(m.cpu.stopped);});
    check(m.cpu.pc==0x2ab && m.cpu.stop_reason==1 && m.cpu.cs==8 &&
          m.reg(0)==0x89abcdef && m.reg(1)==0x0badf00d && m.reg(3)==0x12345678 && m.reg(4)==0x17012,
          "protected far transfers lost a target, operand size or stack adjustment");
}

enum class ImmediateFarCall { Callback, Word, FastWide, FastWord, NotPresent, TargetLimit, SplitFetch,
                              StackLimit, StackPage, SystemGate };

void protected_immediate_far_call(ImmediateFarCall form) {
    const bool callback=form==ImmediateFarCall::Callback;
    const bool word=form==ImmediateFarCall::Word || form==ImmediateFarCall::FastWord;
    const bool split=form==ImmediateFarCall::SplitFetch;
    const bool cs16=callback || form==ImmediateFarCall::Word;
    const bool not_present=form==ImmediateFarCall::NotPresent, limit=form==ImmediateFarCall::TargetLimit;
    const bool stack_limit=form==ImmediateFarCall::StackLimit, stack_page=form==ImmediateFarCall::StackPage;
    const bool gate=form==ImmediateFarCall::SystemGate;
    const unsigned source_base=cs16 ? 0x216b0 : 0;
    const unsigned ip=cs16 ? 0xe9f : split ? 0x1ffc : 0x140, selector=cs16 ? 0x28 : 8;
    const unsigned source=source_base+ip, target_base=callback ? 0x10000000 : 0;
    const unsigned width=word ? 2 : 4;
    const unsigned target=target_base+(word ? 0x600 : 0xee0000);
    const unsigned next=source+3+width+(cs16!=word ? 1 : 0);
    const unsigned sp=stack_page ? 0x7004 : 0x7000;
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    m.put(0x200,{0x2f,0,0,3,0,0});
    m.put(0x210,{0xff,0x07,0,4,0,0});
    m.put(0x308,{0xff,0xff,0,0,0,0x9a,0xcf,0,0xff,0xff,0,0,0,0x92,0xcf,0});
    if (stack_limit) {
        m.put(0x310,{0xf8,0x6f,0,0,0,0x97,0x40,0}); // expand-down SS
        m.put(0x318,{0xff,0xff,0,0,0,0x92,0xcf,0}); // flat data, including the IDT pointer
    }
    m.put(0x320,{0xff,0,0,8,0,0x82,0,0}); // GDT 20h: LDTR at 800h
    m.put(0x328,{0xff,0xff,0xb0,0x16,2,0x9a,0,0}); // GDT 28h: CS16 at 216B0h
    m.put(0x8a0,{0xff,0xff,0,0,0,uint8_t(not_present ? 0x1a : 0x9a),
                 uint8_t(limit ? 0x40 : 0xcf),uint8_t(target_base>>24)}); // LDT A4h: CS32
    if (gate) m.put(0x8a0,{0,8,8,0,1,0x8c,0,0}); // call gate with a parameter copy (unsupported)
    m.put(0x100,{0xb8,16,0,0,0,0x8e,0xd0,0xb0,uint8_t(stack_limit ? 0x18 : 0x10),0x8e,0xd8,0x8e,0xc0,
                 0xbc,uint8_t(sp),uint8_t(sp>>8),0,0,            // MOV ESP
                 0xb8,0x20,0,0,0,0x0f,0x00,0xd0,               // LLDT AX
                 0x0f,0x01,0x1d,0x10,0x02,0,0,                 // LIDT [210h]
                 0xb8,0,0x90,0,0,0x0f,0x22,0xd8,               // MOV CR3,9000h
                 0xb8,0x11,0,1,0xe0,0x0f,0x22,0xc0});          // MOV CR0, PG|WP|PE
    m.put(0x131,{0xea,uint8_t(callback ? ip-4 : ip),uint8_t((callback ? ip-4 : ip)>>8),0,0,
                  uint8_t(selector),0});
    m.put_dword(0x9000,0xa003);
    if (!word) {
        m.put_dword(0x9000+4*(target>>22),0xb003);
        m.put_dword(0xb000+4*((target>>12)&0x3ff),0x12003);
    }
    for (unsigned page : {0u,1u,7u,0xau,0x22u}) m.put_dword(0xa000+page*4,(page<<12)|3);
    if (!stack_page) m.put_dword(0xa000+6*4,0x6003);
    m.put(0x458,{0,7,8,0,0,0x8e,0,0}); // #NP
    m.put(0x468,{0,7,8,0,0,0x8e,0,0}); // #GP
    if (split) m.put(0x470,{0,7,8,0,0,0x8e,0,0}); // #PF
    if (callback) {
        // Captured CWSDPMI CALL encoding. The callback consumes the caller's
        // prior PUSHFD along with the two CALL dwords via IRETD.
        m.put(source-4,{0xfb,0xf9,0x66,0x9c,0x66,0x9a,0,0,0xee,0,0xa4,0,0xf4});
        m.put(0x12000,{0xf8,0xbb,1,0,0,0,0xcf}); // CLC; MOV EBX,1; IRETD
    } else if (split) {
        m.put(source,{0x9a,0,0,0xee});
        m.put(0x8000,{0,0xa4,0,0xf4}); // selector is not yet mapped
        m.put(0x700,{0x0f,0x20,0xd6,
                     0xc7,0x05,8,0xa0,0,0,3,0x80,0,0, // map 2000h -> 8000h
                     0x83,0xc4,4,0xcf}); // discard #PF error and IRETD
        m.put(0x12000,{0xcb});
    } else {
        if (cs16) m.put(source,{0x9a,0,6,0xa4,0,0xf4});
        else if (word) m.put(source,{0x66,0x9a,0,6,0xa4,0,0xf4});
        else m.put(source,{0x9a,0,0,0xee,0,0xa4,0,0xf4});
        if (word) m.put(0x600,{0x66,0xcb});
        else m.put(0x12000,{0xcb});
    }

    if (stack_limit || stack_page || gate) {
        m.put_dword(sp-4,0xdeadbeef);
        m.put_dword(sp-8,0xcafef00d);
        // #SS and stack #PF are intentionally undeliverable here, so the
        // unchanged ESP and first slot aren't masked by an exception frame.
        m.until([&]{return bool(m.cpu.stopped);});
        check(m.cpu.pc==source && m.cpu.cs==selector && m.reg(4)==sp && !m.cpu.retire_count &&
              m.cpu.stop_reason==(gate ? 1 : 3) && m.cpu.pending_exception==(gate ? 0 : stack_limit ? 12 : 14) &&
              (!stack_page || m.cpu.cr2==sp-8) && m.dword(sp-4)==(gate ? 0xdeadbeefu : selector) &&
              m.dword(sp-8)==0xcafef00d && !(m.ram[0x8a5]&1),
              "immediate far CALL partially committed after a stack fault or unsupported gate");
        return;
    }

    uint32_t flags=0;
    if (callback) {
        m.until([&]{return m.cpu.pc==source-2;});
        flags=m.cpu.eflags;
        check((flags&0x201)==0x201,"callback test did not set IF/CF before PUSHFD");
    }
    if (not_present || limit || split) {
        m.until([&]{return m.cpu.pc==0x700;});
        check(m.cpu.last_vector==(split ? 14 : not_present ? 11 : 13) && !m.cpu.retire_count &&
              m.reg(4)==sp-16 && m.dword(sp-16)==(not_present ? 0xa4u : 0u) &&
              m.dword(sp-12)==ip && m.dword(sp-8)==selector && !(m.ram[0x8a5]&1),
              "immediate far CALL fault retired, changed CS/SP, or accessed the target descriptor");
        if (!split) return;
    }
    m.until([&]{return m.cpu.pc==target;});
    const unsigned before=sp-(callback ? 4 : 0), frame=before-2*width;
    auto slot=[&](unsigned addr){return word ? m.word(addr) : m.dword(addr);};
    check(m.cpu.cs==0xa4 && m.reg(4)==frame && slot(frame)==ip+next-source && slot(frame+width)==selector &&
          (m.ram[0x8a5]&1), "immediate far CALL selected a wrong target or return frame");
    if (callback) check(m.dword(before)==flags,"callback CALL did not preserve the PUSHFD image");
    m.until([&]{return m.cpu.pc==next;});
    check(m.cpu.cs==selector && m.reg(4)==sp && (!callback || (m.cpu.eflags==flags && m.reg(3)==1)) &&
          (!split || m.reg(6)==0x2000), "immediate far CALL did not return to the next instruction");
}

void protected_segment_stack_side_exit() {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    m.put(0x200,{31,0,0,3,0,0});
    m.put(0x308,{0xff,0xff,0,0,0,0x9a,0xcf,0,0xff,0xff,0,0,0,0x92,0xcf,0,
                 0xff,0xff,0,0,0,0x92,0xcf,0});
    m.put(0x100,{0xb8,16,0,0,0,0x8e,0xd8,0x8e,0xc0,0x8e,0xd0,
                 0xbc,0,0x70,1,0,0x1e,0x07,              // ESP; PUSH DS; POP ES
                 0xb8,24,0,0,0,0x8e,0xe8,0x0f,0xa8,0x0f,0xa1, // GS; PUSH GS; POP FS
                 0x8c,0xe3,0x66,0x06,0x66,0x1f,0x9c,0x59,0x51,0x9d,0xf4});
    m.put_dword(0x16ffc,0xa5c3d2e1);
    m.until([&]{return m.cpu.pc==0x123;});
    check(m.reg(3)==24 && m.reg(4)==0x17000 && m.dword(0x16ffc)==0x00100018,
          "protected segment stack side exit lost a selector or stack slot");
    const unsigned flags=m.cpu.eflags;
    m.until([&]{return bool(m.cpu.stopped);});
    check(m.cpu.pc==0x127 && m.cpu.stop_reason==1 && m.reg(1)==flags && m.reg(3)==24 && m.reg(4)==0x17000 &&
          m.cpu.eflags==flags && m.dword(0x16ffc)==flags,
          "protected flag side exit lost EFLAGS, a selector or stack pointer");
}

void protected_debug_registers() {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    m.put(0x200,{23,0,0,5,0,0});
    m.put(0x508,{0xff,0xff,0,0,0,0x9a,0xcf,0,0xff,0xff,0,0,0,0x92,0xcf,0});
    m.put(0x100,{0xb8,16,0,0,0,0x8e,0xd8,0x8e,0xc0,0x8e,0xd0,
                 0xb8,0x34,0x12,0,0,0x0f,0x23,0xc0,0x0f,0x21,0xc1,
                 0xb8,0x0f,0xe0,0,0,0x0f,0x23,0xf0,0x0f,0x21,0xe2,
                 0x31,0xc0,0x0f,0x23,0xf8,0x0f,0x21,0xeb,
                 0xb8,1,0,0,0,0x0f,0x23,0xf8});
    m.until([&]{return bool(m.cpu.stopped);});
    check(m.cpu.pc==0x12e && m.cpu.stop_reason==1 && m.reg(1)==0x1234 &&
          m.reg(2)==0xffffefff && m.reg(3)==0x400,
          "debug register aliases or disabled-breakpoint check failed");
}

void protected_bit_register_side_exit() {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    m.put(0x200,{23,0,0,3,0,0});
    m.put(0x308,{0xff,0xff,0,0,0,0x9a,0xcf,0,0xff,0xff,0,0,0,0x92,0xcf,0});
    m.put(0x100,{0xb8,16,0,0,0,0x8e,0xd8,0x8e,0xc0,0x8e,0xd0,
                 0xbb,0x30,1,0,0,0xba,0x24,0,0,0,0x31,0xf6,
                 0xe9,0xe2,0x0e,0,0}); // JMP 0FFEh
    m.put(0xffe,{0x0f,0xab,0xde,0x0f,0xa3,0xd3, // Original BTS ESI,EBX and BT EBX,EDX
                 0x0f,0x92,0xc1,                 // SETC CL in U/V after the scalar BT
                 0x66,0x0f,0xba,0xfe,0x30,0xf4}); // BTC SI,30h preserves upper ESI
    m.until([&]{return bool(m.cpu.stopped);});
    check(m.cpu.pc==0x100c && m.cpu.stop_reason==1 && (m.reg(1)&0xff)==1 &&
          m.reg(6)==0x10001 && (m.cpu.eflags&1)==0,
          "protected BT family lost the operand width, resulting flags, or U/V handoff");
}

void protected_bit_memory_side_exit() {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    m.put(0x200,{23,0,0,3,0,0});
    m.put(0x308,{0xff,0xff,0,0,0,0x9a,0xcf,0,0xff,0xff,0,0,0,0x92,0xcf,0});
    m.put(0x100,{0xb8,16,0,0,0,0x8e,0xd8,0x8e,0xc0,0x8e,0xd0,
                 0xbc,0xe8,0x6f,0,0,0xbf,0xff,0xff,0xff,0xff,
                 0x0f,0xab,0x7c,0x24,0x18,     // Original BTS [ESP+18h],EDI; bit -1
                 0x0f,0x92,0xc3,               // SETC BL in U/V after the store
                 0xbf,33,0,0,0,
                 0xf0,0x0f,0xab,0x7c,0x24,0x18, // LOCK BTS; bit 33 already set
                 0x0f,0x92,0xc1,0xf4});
    m.put_dword(0x7000,0x12ab3478);
    m.put_dword(0x7004,2);
    m.until([&]{return bool(m.cpu.stopped);});
    check(m.cpu.pc==0x12b && m.cpu.stop_reason==1 && (m.reg(3)&0xff)==0 && (m.reg(1)&0xff)==1 &&
          m.dword(0x6ffc)==0x80000000 && m.dword(0x7000)==0x12ab3478 && m.dword(0x7004)==2,
          "protected BTS side exit lost signed indexing, writeback, or carry");
}

void protected_shift_side_exit() {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    m.put(0x200,{23,0,0,3,0,0});
    m.put(0x308,{0xff,0xff,0,0,0,0x9a,0xcf,0,0xff,0xff,0,0,0,0x92,0xcf,0});
    m.put(0x100,{0xb8,16,0,0,0,0x8e,0xd8,0x8e,0xc0,0x8e,0xd0,
                 0xb8,0xef,0xbe,0xce,0x81,0xb9,8,0,0,0,
                 0x66,0xc1,0xe0,8,0xd3,0xf8,   // Original SHL AX,8 and SAR EAX,CL
                 0xbc,0,0x70,0,0,
                 0xc1,0x7c,0x24,0x1c,8,0xf4}); // Original SAR [ESP+1Ch],8
    m.put_dword(0x701c,0xfff);
    m.until([&]{return bool(m.cpu.stopped);});
    check(m.cpu.pc==0x125 && m.cpu.stop_reason==1 && m.reg(0)==0xff81ceef &&
          m.dword(0x701c)==0xf && (m.cpu.eflags&0xc5)==0x05,
          "protected shift side exit lost word lanes, signed result, memory, or flags");
}

void protected_word_call_side_exit() {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    m.put(0x200,{23,0,0,3,0,0});
    m.put(0x308,{0xff,0xff,0,0,0,0x9a,0xcf,0,0xff,0xff,0,0,0,0x92,0xcf,0});
    m.put(0x100,{0xb8,16,0,0,0,0x8e,0xd8,0x8e,0xc0,0x8e,0xd0,
                 0xbc,0,0x70,0,0,0xb8,0,4,0x34,0x12,
                 0x66,0xff,0xd0,0xf4}); // CALL AX
    m.put(0x400,{0xf4});
    m.until([&]{return bool(m.cpu.stopped);});
    check(m.cpu.pc==0x400 && m.cpu.stop_reason==1 && m.reg(4)==0x6ffe && m.word(0x6ffe)==0x118,
          "protected word CALL side exit lost the destination or return address");
}

enum class ScalarRelative { ShortJcc, Loop, LoopLimit, NearJcc, NearJccLimit, NearJccNotTaken,
                            NearExactEnd, NearCrossEnd, NearWord, WordCall, WideJump };

void scalar_relative_widths(ScalarRelative form) {
    const bool word_call=form==ScalarRelative::WordCall, wide_jump=form==ScalarRelative::WideJump;
    const bool code32=word_call || wide_jump || form==ScalarRelative::NearWord;
    const bool limited=form==ScalarRelative::NearJccLimit || form==ScalarRelative::NearJccNotTaken;
    const bool fault=form==ScalarRelative::LoopLimit || form==ScalarRelative::NearJccLimit || form==ScalarRelative::NearCrossEnd;
    const unsigned base=0x10000, source=code32 ? 0x1ffd8 : form==ScalarRelative::NearExactEnd ? 0xfff9 :
                                       form==ScalarRelative::NearCrossEnd ? 0xfffa : 0xffd8;
    const uint8_t src_low=uint8_t(source), src_high=uint8_t(source>>8), src_top=uint8_t(source>>16);
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    m.put(0x200,{23,0,0,3,0,0});
    m.put(0x308,{0xff,0xff,0,0,1,0x9a,uint8_t(code32 ? 0x41 : limited ? 0 : 1),0,
                 0xff,0xff,0,0,0,0x92,0xcf,0});
    // The nonflat code base keeps these branches in the scalar sequencer.
    if (code32) m.put(base+0x100,{0xb8,16,0,0,0,0x8e,0xd8,0x8e,0xc0,0x8e,0xd0,
                                  0xbc,0,0x70,0,0,0xea,src_low,src_high,src_top,0,8,0});
    else m.put(base+0x100,{0xb8,16,0,0x8e,0xd8,0x8e,0xc0,0x8e,0xd0,0xbc,0,0x70,
                           0xb9,2,0,0x39,0xc0,0x66,0xea,src_low,src_high,0,0,8,0}); // CX=2, ZF=1
    const unsigned from=base+source;
    unsigned next=0x10;
    switch (form) {
    case ScalarRelative::ShortJcc: m.put(from,{0x66,0x74,0x35}); break; // CS.D, not the override
    case ScalarRelative::Loop: m.put(from,{0xe2,0x36}); break;          // wrap to 0010h
    case ScalarRelative::LoopLimit: m.put(from,{0x66,0xe2,0x35}); break;
    case ScalarRelative::NearJcc:
    case ScalarRelative::NearJccLimit:
        m.put(from,{0x66,0x0f,0x84,0x31,0,0,0}); next=0x10010; break;
    case ScalarRelative::NearJccNotTaken:
        // The target would exceed the limit, but ZF=1 keeps this JNZ untaken.
        m.put(from,{0x66,0x0f,0x85,0x31,0,0,0}); next=0xffdf; break;
    case ScalarRelative::NearExactEnd:
    case ScalarRelative::NearCrossEnd:
        // The exact end wraps sequential IP before adding the wide displacement.
        m.put(from,{0x66,0x0f,0x84,0x20,0,0,0}); next=0x20; break;
    case ScalarRelative::NearWord:
        m.put(from,{0x66,0x0f,0x85,0xfd,0xff}); next=0xffda; break; // 1FFDDh-3 wraps to FFDAh
    case ScalarRelative::WordCall:
        m.put(from,{0x66,0xe8,0x34,0}); break; // 1FFDCh + 34h wraps to 0010h
    case ScalarRelative::WideJump:
        m.put(from,{0xe9,0x33,0xfe,0xff,0xff}); next=0x1fe10; break;
    }
    m.until([&]{return m.cpu.pc==from;});
    m.until([&]{return m.cpu.pc!=from || m.cpu.stopped;});
    if (fault) check(m.cpu.stopped && m.cpu.stop_reason==3 && !m.cpu.retire_count &&
                     m.cpu.pc==from && m.reg(4)==0x7000 && m.reg(1)==2,
                     "invalid relative branch committed registers or advanced EIP");
    else check(!m.cpu.stopped && m.cpu.pc==base+next && m.cpu.retire_count==1 &&
               m.reg(4)==(word_call ? 0x6ffeu : 0x7000u) &&
               (!word_call || m.word(0x6ffe)==0xffdc) && (form!=ScalarRelative::Loop || m.reg(1)==1),
               "relative branch selected the wrong target width, loop count, or CALL return IP");
}

void protected_x87_unavailable(bool wait_traps) {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    m.put(0x200,{23,0,0,5,0,0});
    m.put(0x508,{0xff,0xff,0,0,0,0x9a,0xcf,0,0xff,0xff,0,0,0,0x92,0xcf,0});
    m.put(0x210,{0xff,0x07,0,6,0,0});
    m.put(0x638,{0,3,8,0,0,0x8e,0,0}); // Vector 7
    m.put(0x100,{0xb8,16,0,0,0,0x8e,0xd8,0x8e,0xc0,0x8e,0xd0,
                 0xbc,0,0x70,0,0,0x0f,0x01,0x1d,0x10,0x02,0,0,
                 0x0f,0x20,0xc0,0x0c,uint8_t(wait_traps ? 0x0a : 0x08),0x0f,0x22,0xc0,
                 0x9b,0xdb,0xe3,0xf4}); // WAIT; FNINIT
    m.put(0x300,{0x0f,0x06,0xcf}); // CLTS; IRETD
    m.until([&]{return m.cpu.pc==0x300;});
    check(m.cpu.last_vector==7 && m.cpu.retire_count==0 && m.reg(4)==0x6ff4 &&
          m.dword(0x6ff4)==(wait_traps ? 0x11fu : 0x120u) && m.dword(0x6ff8)==8,
          "x87 exception frame lost the original WAIT or ESC pointer");
    m.until([&]{return bool(m.cpu.stopped);});
    if (m.cpu.pc!=0x122 || m.cpu.stop_reason!=1 || (m.cpu.cr0&8) || m.reg(4)!=0x7000)
        std::cerr<<"x87 restart pc "<<std::hex<<m.cpu.pc<<" reason "<<unsigned(m.cpu.stop_reason)
                 <<" CR0 "<<m.cpu.cr0<<" ESP "<<m.reg(4)<<" WAIT trap "<<wait_traps<<"\n";
    check(m.cpu.pc==0x122 && m.cpu.stop_reason==1 && !(m.cpu.cr0&8) && m.reg(4)==0x7000,
          "CLTS and IRETD failed to restart the x87 instruction");
}

enum class BoundedX87 { Normal, DataLimit, StackLimit, DmaIrq, UnavailableBeforeLimit, IrqBeforePrefix, IrqBeforeStatus };

void bounded_x87(BoundedX87 scenario) {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x01,0x1e,0x10,2,
             0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,0x66,0xea,0,1,0,0,8,0});
    m.put(0x200,{23,0,0,3,0,0});
    m.put(0x210,{0xff,7,0,6,0,0});
    m.put(0x308,{0xff,0xff,0,0,1,0x9a,0x40,0,0xff,0xff,0,0,1,0x92,0x42,0});
    m.put(0x638,{0,4,8,0,0,0x8e,0,0}); // #NM
    m.put(0x660,{0x90,4,8,0,0,0x8e,0,0}); // #SS
    m.put(0x668,{0xa0,4,8,0,0,0x8e,0,0}); // #GP
    m.put(0x10400,{0x0f,0x06,0xcf}); // CLTS; IRETD
    m.put(0x10490,{0x0f,0x20,0xd2,0xf4}); // MOV EDX,CR2; HLT
    m.put(0x104a0,{0x0f,0x20,0xd2,0xf4});
    m.put(0x10100,{0xb8,16,0,0,0,0x8e,0xd8,0x8e,0xc0,0x8e,0xd0,0xbc,0,0x70,0,0});
    if (scenario==BoundedX87::IrqBeforePrefix || scenario==BoundedX87::IrqBeforeStatus) {
        const bool prefix=scenario==BoundedX87::IrqBeforePrefix;
        m.put(0x640,{0xb0,4,8,0,0,0x8e,0,0});
        m.put(0x104b0,{0xcf}); // IRETD
        if (prefix) m.put(0x10110,{0xfb,0x90,0x66,0xd9,0x3d,0,0x20,1,0,0xf4}); // STI; NOP; 66 FNSTCW [12000h]
        else m.put(0x10110,{0xfb,0x90,0xdf,0xe0,0xf4}); // STI; NOP; FNSTSW AX
        m.put(0x22000,{0x5a,0xa5});
        m.until([&]{return m.cpu.pc==0x10112 && m.cpu.flat_packet_visible;});
        check(!m.cpu.bounded_fp_prepared && m.reg(0)==16 && (m.cpu.eflags&0x200),
              "interrupt test missed the unclaimed x87 head");
        m.cpu.manual_intr=1;
        m.cpu.eval();
        check(!m.cpu.flat_packet_visible && m.cpu.speculative_fp_candidate,
              "IRQ did not mask the permit independently of x87 decode");
        m.tick();
        check(m.cpu.inta_req && m.cpu.pc==0x10112 && !m.cpu.retire_count &&
              !m.cpu.bounded_fp_prepared && !m.cpu.pending_exception && m.reg(0)==16 && m.word(0x22000)==0xa55a,
              "blocked x87 head prepared, changed AX, faulted, or retired before IRQ");
        m.irq(0x112,0x10000);
        m.until([&]{return m.cpu.pc==0x104b0;});
        check(m.dword(0x16ff4)==0x112 && m.word(0x22000)==0xa55a && m.reg(0)==16,
              "IRQ frame or held x87 effects changed before IRET");
        m.until([&]{return bool(m.cpu.stopped);});
        check(m.cpu.pc==(prefix ? 0x10119u : 0x10114u) && m.cpu.stop_reason==1 &&
              (prefix ? m.word(0x22000)==0x037f && m.reg(0)==16 : m.reg(0)==0 && m.word(0x22000)==0xa55a),
              "IRETD did not execute the suspended x87 head");
        return;
    }
    if (scenario==BoundedX87::DmaIrq) {
        m.put(0x640,{0xb0,4,8,0,0,0x8e,0,0});
        m.put(0x104b0,{0xcf}); // IRETD
        m.put(0x10110,{0xfb,0x90,0xd9,0x35,0,0x20,1,0,0xf4}); // STI; NOP; FNSTENV; HLT
        m.put_dword(0x22018,0x12345678);
        m.until([&]{return bool(m.cpu.bounded_fp_prepared);});
        check(m.cpu.pc==0x10112 && (m.cpu.eflags&0x200),"bounded operand prepared at wrong IP");
        m.cpu.manual_intr=1;
        m.cpu.dma_addr=0x10113; m.cpu.dma_wdata=0x25; // change FNSTENV to FLDENV
        m.cpu.dma_write=1; m.cpu.dma_valid=1;
        m.until([&]{return bool(m.cpu.dma_done);});
        m.tick(); m.cpu.dma_valid=0;
        m.irq(0x118,0x10000);
        m.until([&]{return m.cpu.pc==0x104b0;});
        check(m.ram[0x10113]==0x25 && m.word(0x22000)==0x037f && m.dword(0x22018)==0xffff0000 &&
              m.dword(0x16ff4)==0x118 && m.dword(0x16ff8)==8,
              "IRQ or executable DMA tore the prepared FNSTENV");
        m.until([&]{return bool(m.cpu.stopped);});
        check(m.cpu.pc==0x10118 && m.reg(4)==0x7000,"IRETD lost the next instruction");
        return;
    }
    if (scenario==BoundedX87::UnavailableBeforeLimit) {
        m.put(0x10110,{0x0f,0x20,0xc0,0x0c,8,0x0f,0x22,0xc0,  // raise TS
                       0xd9,0x3d,0xff,0xff,2,0,0xf4}); // FNSTCW crosses DS limit
        m.ram[0x3ffff]=0x4f;
        m.until([&]{return m.cpu.pc==0x10400;});
        check(m.cpu.last_vector==7 && m.dword(0x16ff4)==0x118 && m.ram[0x3ffff]==0x4f,
              "bounded prepare outranked #NM");
        m.until([&]{return bool(m.cpu.stopped);});
        check(m.cpu.last_vector==13 && m.cpu.pc==0x104a3 && m.dword(0x16ff4)==0x118 &&
              m.ram[0x3ffff]==0x4f,"retried FNSTCW lost its segment fault");
        return;
    }
    if (scenario==BoundedX87::DataLimit || scenario==BoundedX87::StackLimit) {
        const bool use_stack=scenario==BoundedX87::StackLimit;
        m.put(0x10110,{0xb8,0x23,1,0,0,0x0f,0x22,0xd0,0xbd,0xff,0xff,2,0});
        if (use_stack) m.put(0x1011d,{0x66,0xd9,0x7d,0,0xf4}); // FNSTCW [EBP]
        else m.put(0x1011d,{0xd9,0x35,0xf0,0xff,2,0,0xf4}); // FNSTENV writes fields through the DS limit
        m.put_dword(0x3fff0,0xa5c3d2e1);
        m.ram[0x3ffff]=0x4f;
        m.ram[0x40000]=0x73;
        m.until([&]{return bool(m.cpu.stopped);});
        check(m.cpu.pc==(use_stack ? 0x10493u : 0x104a3u) && m.cpu.last_vector==(use_stack ? 12 : 13) &&
              m.reg(2)==0x123 && m.dword(0x16ff0)==0 && m.dword(0x16ff4)==0x11d &&
              m.ram[0x40000]==0x73 && (use_stack ? m.ram[0x3ffff]==0x4f : m.word(0x3fff0)==0x037f),
              "bounded x87 changed the faulting field or lost the protected segment fault");
    } else {
        m.put(0x10110,{0x0f,0x20,0xc0,0x0c,8,0x0f,0x22,0xc0, // raise TS
                       0xdb,0xe3,0xd9,0x3d,0,0x20,1,0,       // FNINIT; FNSTCW
                       0xbb,0x71,0x43,0x28,0x16,              // integer operation returns to scalar
                       0xd9,0xe8,0xd9,0x1d,4,0x20,1,0,        // FLD1; FSTP
                       0xbd,0x0a,0x20,1,0,0x66,0xd9,0x6d,0xfe,// MOV EBP,1200Ah; FLDCW [EBP-2]
                       0xba,0,0,0,0,0x66,0xd9,0x7d,0,0xf4}); // scalar MOV; FNSTCW [EBP]; HLT
        m.put_dword(0x22008,0xa55a0b7f);
        m.until([&]{return m.cpu.pc==0x10400;});
        check(m.cpu.last_vector==7 && m.dword(0x16ff4)==0x118,
              "bounded FNINIT missed the original #NM resume address");
        m.until([&]{return bool(m.cpu.stopped);});
        check(m.cpu.pc==0x1013f && m.cpu.stop_reason==1 && !(m.cpu.cr0&8) &&
              m.dword(0x22008)==0x0b7f0b7f &&
              m.reg(3)==0x16284371 && m.word(0x22000)==0x037f && m.dword(0x22004)==0x3f800000,
              "bounded x87 handoff lost the retry, scalar operation or FP state");
    }
}

void protected_x87_numeric_error(bool native) {
    Guest m({0xb0,0x11,0xe6,0x20,0xb0,0x08,0xe6,0x21,0xb0,0x04,0xe6,0x21,
             0xb0,0x01,0xe6,0x21,0xb0,0xfb,0xe6,0x21, // master IRQ2 cascade
             0xb0,0x11,0xe6,0xa0,0xb0,0x70,0xe6,0xa1,0xb0,0x02,0xe6,0xa1,
             0xb0,0x01,0xe6,0xa1,0xb0,0xdf,0xe6,0xa1, // slave IRQ5 (AT IRQ13)
             0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    m.cpu.manual=0;
    m.put(0x200,{23,0,0,5,0,0});
    m.put(0x508,{0xff,0xff,0,0,0,0x9a,0xcf,0,0xff,0xff,0,0,0,0x92,0xcf,0});
    m.put(0x210,{0xff,0x07,0,6,0,0});
    const unsigned vector=native ? 16 : 0x75;
    m.put(0x600+8*vector,{0,3,8,0,0,0x8e,0,0});
    m.put(0x100,{0xb8,16,0,0,0,0x8e,0xd8,0x8e,0xc0,0x8e,0xd0,
                 0xbc,0,0x70,0,0,0x0f,0x01,0x1d,0x10,0x02,0,0,
                 0x0f,0x20,0xc0,0x0c,uint8_t(native ? 0x20 : 0),0x0f,0x22,0xc0,
                 0xfb,0x90,0xdb,0xe3,0xd9,0xe8,0xd9,0xee,0xd9,0x2d,0,0x40,0,0,
                 0xd8,0xf9,0x9b,0xf4}); // Unmask divide-by-zero; FDIVR; WAIT
    m.put(0x4000,{0x7b,3});
    if (native) m.put(0x300,{0xdb,0xe2,0xcf});
    else m.put(0x300,{0xdb,0xe2,0xb0,0x20,0xe6,0xa0,0xe6,0x20,0xcf});
    m.until([&]{return m.cpu.pc==0x300;});
    check(m.cpu.last_vector==vector && m.reg(4)==0x6ff4 && m.dword(0x6ff4)==0x12f &&
          bool(m.cpu.x87_irq13)==!native && m.acks==unsigned(!native),
          "numeric exception selected the wrong route or restart pointer");
    m.until([&]{return bool(m.cpu.stopped);});
    check(m.cpu.pc==0x130 && m.cpu.stop_reason==1 && m.reg(4)==0x7000 && !m.cpu.x87_irq13,
          "FNCLEX and IRETD did not release WAIT");
}

void protected_segment_base(bool short_code) {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    m.put(0x200,{23,0,0,5,0,0});
    m.put(0x508,{uint8_t(short_code ? 0x1a : 0xff),uint8_t(short_code ? 1 : 0xff),
                 0,0,1,0x9a,0x40,0,0xff,0xff,0,0,1,0x92,0xcf,0});
    m.put(0x10100,{0xb8,16,0,0,0,0x8e,0xd8,0x8e,0xc0,0x8e,0xd0,
                   0xbc,0,0x70,0,0,0xa1,0,0x40,0,0,0x50,0x5a,
                   0xbb,0x78,0x56,0x34,0x12,0xf4});
    m.put_dword(0x14000,0xcafef00d);
    m.put_dword(0x4000,0xaaaaaaaa);
    m.until([&]{return bool(m.cpu.stopped);});
    check(m.cpu.cs==8 && m.reg(0)==0xcafef00d && m.reg(2)==0xcafef00d &&
          m.reg(4)==0x7000 && m.dword(0x16ffc)==0xcafef00d && m.dword(0x6ffc)==0,
          "fast path lost the protected code, data or stack base");
    check(m.cpu.pc==(short_code ? 0x10117u : 0x1011cu) &&
          m.cpu.stop_reason==(short_code ? 3u : 1u) &&
          m.reg(3)==(short_code ? 0u : 0x12345678u),
          "fast path crossed the protected code segment limit");
}

void protected_segment_override() {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    m.put(0x200,{31,0,0,5,0,0});
    m.put(0x508,{0xff,0xff,0,0,0,0x9a,0xcf,0,0xff,0xff,0,0,0,0x92,0xcf,0,
                 0xff,0xff,0,0,1,0x92,0x40,0});
    m.put(0x100,{0xb8,16,0,0,0,0x8e,0xd8,0x8e,0xc0,0x8e,0xd0,
                 0xb8,24,0,0,0,0x8e,0xe0,0x64,0xa1,0,0x40,0,0,
                 0x64,0x8b,0x35,4,0x40,0,0,0xf4});
    m.put_dword(0x14000,0xdabc1234);
    m.put_dword(0x14004,0xcafef00d);
    m.until([&]{return bool(m.cpu.stopped);});
    check(m.cpu.pc==0x11f && m.cpu.stop_reason==1 &&
          m.reg(0)==0xdabc1234 && m.reg(6)==0xcafef00d,
          "fast-path side exits did not execute protected FS loads");
}

void protected_memory_alu() {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    m.put(0x200,{23,0,0,5,0,0});
    m.put(0x508,{0xff,0xff,0,0,0,0x9a,0xcf,0,0xff,0xff,0,0,0,0x92,0xcf,0});
    m.put(0x100,{0xb8,16,0,0,0,0x8e,0xd8,0x8e,0xc0,0x8e,0xd0,
                 0xbe,0,0x40,0,0,0x66,0x81,0x26,0xfa,0xff,0x8b,0x06,
                 0xbb,5,0,0,0,0x01,0x1e,     // ADD [ESI],EBX
                 0x28,0x5e,1,0x8b,0x06,        // SUB [ESI+1],BL; MOV EAX,[ESI]
                 0xfe,0x06,0x66,0xff,0x4e,1,0x8b,0x0e,0xf4}); // INC byte; DEC word; MOV ECX,[ESI]
    m.put_dword(0x4000,0xa5c3037f);
    m.until([&]{return m.reg(0)==0xa5c3037a;});
    check(m.dword(0x4000)==0xa5c3037a && !(m.cpu.eflags&0x8c1),
          "fast-path side exit did not execute protected word AND and preserve the other lanes");
    m.until([&]{return bool(m.cpu.stopped);});
    check(m.cpu.pc==0x12b && m.cpu.stop_reason==1 && m.reg(0)==0xa5c3fe7f &&
          m.reg(1)==0xa5c3fd80 && m.dword(0x4000)==0xa5c3fd80 && (m.cpu.eflags&0x8d1)==0x81,
          "fast-path side exit lost protected register-sourced memory arithmetic");
}

enum class PagedAccess { Data, SplitStore, SplitEnvironment, SplitInteger, Fetch, SplitFetch, SplitLoop,
                         SplitScalarBts, SplitScalarBtsSib, SplitFpPrefix, SplitFpSib,
                         MemoryAlu, ReadOnlyMemoryAlu, SplitMemoryAlu, PushMemory };

void protected_ea_range_before_page_walk(bool stack) {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    m.put(0x200,{31,0,0,5,0,0});
    m.put(0x210,{0xff,0x07,0,6,0,0});
    m.put(0x508,{0xff,0xff,0,0,0,0x9a,0xcf,0,0xff,0xff,0,0,0,0x92,0xcf,0});
    m.put(0x518,{0xff,uint8_t(stack ? 0x7f : 0x2f),0,0,uint8_t(stack ? 0 : 2),0x92,0x40,0});
    m.put(0x660,{0,4,8,0,0,0x8e,0,0}); // #SS
    m.put(0x668,{0,4,8,0,0,0x8e,0,0}); // #GP
    m.put(0x100,{0xb8,16,0,0,0,0x8e,0xd8,0x8e,0xc0,0x8e,0xd0,
                 0xbc,0,0x70,0,0,0x0f,0x01,0x1d,0x10,0x02,0,0,
                 0xb8,0,0x90,0,0,0x0f,0x22,0xd8,
                 0xb8,0x11,0,1,0xe0,0x0f,0x22,0xc0,
                 0xb8,24,0,0,0,0x8e,uint8_t(stack ? 0xd0 : 0xd8),
                 0xbd,0xfe,0x7f,0,0});
    m.put_dword(0x9000,0xa003);
    for (unsigned page : {0u,6u,7u}) m.put_dword(0xa000+page*4,(page<<12)|3);
    m.put_dword(0xa000+0x22*4,0x8003);
    if (stack) m.put(0x133,{0xff,0x75,0,0xf4}); // PUSH [SS:7FFEh], last byte exceeds SS.limit
    else m.put(0x133,{0xf7,0x35,0xfe,0x2f,0,0,0xf4}); // DIV [DS:2FFEh], last byte exceeds DS.limit
    const unsigned operand_pte=0xa000+4*(stack ? 7 : 0x22);
    m.until([&]{return m.cpu.pc==0x400;});
    check(m.cpu.last_vector==(stack ? 12 : 13) && m.cpu.cr2==0 && !m.cpu.retire_count &&
          m.reg(4)==0x6ff0 && m.dword(0x6ff0)==0 && m.dword(0x6ff4)==0x133 &&
          m.dword(0x6ff8)==8 && !(m.dword(operand_pte)&0x20),
          "staged EA range fault lost its source IP or walked the operand page");
}

void protected_lods_irq_epilogue() {
    constexpr unsigned base=0x216b0, stack_base=0x25c60, sp=0x22e8;
    constexpr unsigned src=0x27f58, dst=0x26cca;
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0xea,0,1,0x28,0});
    m.put(0x200,{0x6f,0,0,5,0,0});
    m.put(0x210,{0xff,7,0,6,0,0});
    m.put(0x528,{0xff,0xff,0xb0,0x16,2,0x9a,0,0,       // CS16 28h: 216B0h
                 0xff,0xff,0x60,0x5c,2,0x92,0x40,0,   // SS/ES 30h: 25C60h
                 0xff,0xff,0,0,0,0x92,0xcf,0,         // DS 38h: flat
                 0xff,0xff,0,0,0,0x9a,0xcf,0,         // incoming code 40h
                 0x67,0,0,0x20,0,0x89,0,0});          // outgoing TSS 48h
    m.put(0x568,{0x67,0,0,0x30,0,0x89,0,0});            // incoming TSS 68h
    m.put(base+0x100,{0xb8,0x30,0,0x8e,0xc0,0x8e,0xd0,0x66,0xbc,0xe8,0x22,0,0,
                      0xb8,0x38,0,0x8e,0xd8,0x0f,0x01,0x1e,0x10,2,
                      0xb8,0x48,0,0x0f,0x00,0xd8,
                      0x66,0xbf,0xf8,0x22,0,0,0x66,0xbb,0x6a,0x10,0xcd,0xab,
                      0x66,0xb8,0,0x90,0,0,0x0f,0x22,0xd8,
                      0x66,0xb8,0x11,0,1,0xe0,0x0f,0x22,0xc0,
                      0xea,0xa7,0x0e,0x28,0});
    m.put_dword(0x9000,0xa003);
    for (unsigned page : {0u,1u,2u,3u,0x21u,0x22u,0x23u,0x26u,0x27u})
        m.put_dword(0xa000+4*page,(page<<12)|3);
    // Exact bytes from the original CWSDPMI IRQ epilogue after the callback's IRETD.
    m.put(0x22557,{0x66,0x58,0x66,0x5e,0x1f,0x0a,0xc0,0x74,0x16,
                   0x66,0x67,0xad,0x66,0x26,0x67,0x89,0x47,0x2a,
                   0x67,0xad,0x26,0x67,0x89,0x47,0x20,0x26,0x67,0x83,0x47,0x2e,0x06,
                   0x06,0x1f,0x66,0x8b,0xf7,0x07,0x66,0x5f,0x66,0xb9,0x19,0,0,0,
                   0xf3,0x67,0xa5,0x33,0xdb,0xea,0,0,0x68,0});
    m.put_dword(stack_base+sp,0x00110001);
    m.put_dword(stack_base+sp+4,0x1c3a);
    m.put(stack_base+sp+8,{0x38,0,0x30,0});
    m.put_dword(stack_base+sp+12,0x106a);
    m.put(0x1c3a,{0xf8,4,0,0xf0,2,0x32});
    for (unsigned i=0;i<50;++i) m.ram[src+i]=uint8_t(i^0x5a);
    m.put(0x27f86,{0xff,0xff});
    m.put_dword(0x301c,0x9000); m.put_dword(0x3020,0x23eee);
    m.put_dword(0x3024,2); m.put_dword(0x3038,0x7000);
    m.put_dword(0x3048,0x38); m.put_dword(0x304c,0x40);
    m.put_dword(0x3050,0x38); m.put_dword(0x3054,0x38);
    m.put(0x23eee,{0xf4});
    m.until([&]{return m.cpu.pc==0x22560;});
    const unsigned flags=m.cpu.eflags;
    m.until([&]{return m.cpu.pc==0x22563;});
    check(m.cpu.retire_count==1 && m.reg(0)==0xf00004f8 && m.reg(6)==0x1c3e && m.cpu.eflags==flags,
          "IRQ LODSD lost the captured EAX/ESI/flags state");
    m.until([&]{return m.cpu.pc==0x2256b;});
    check(m.cpu.retire_count==1 && m.reg(0)==0xf0003202 && m.reg(6)==0x1c40 && m.cpu.eflags==flags,
          "IRQ LODSW lost the upper EAX or advanced ESI by the wrong width");
    m.until([&]{return m.cpu.pc==0x23eee && m.cpu.cs==0x40 && m.cpu.retire_count;});
    check(m.dword(0x27f82)==0xf00004f8 && m.word(0x27f78)==0x3202 && m.word(0x27f86)==5 &&
          [&]{ const auto seen=m.view(); return std::equal(seen.begin()+src,seen.begin()+src+50,seen.begin()+dst); }() &&
          m.dword(0x2020)==0xede && m.dword(0x202c)==0 && m.dword(0x2034)==0xabcd0000 &&
          m.dword(0x2038)==0x22f8 && m.dword(0x2040)==0x232a && m.dword(0x2044)==0x109c,
          "IRQ epilogue lost its exact stores, 25-word copy, or outgoing task state");
}

enum class LodsCase { Wrap, SplitPage, SegmentLimit, StackLimit };

void protected_lods_restart_and_wrap(LodsCase kind) {
    const bool wrap=kind==LodsCase::Wrap, stack=kind==LodsCase::StackLimit, page=kind==LodsCase::SplitPage;
    const unsigned index=wrap ? 0x1234ffff : stack ? 0x7ffe : 0x3ffe;
    constexpr unsigned operation=0x16d;
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0xea,0,1,8,0});
    m.put(0x200,{0x27,0,0,5,0,0});
    m.put(0x210,{0xff,7,0,6,0,0});
    m.put(0x508,{0xff,0xff,0,0,0,0x9a,0,0,0xff,0xff,0,0,0,0x92,0xcf,0});
    m.put(0x518,{0xff,uint8_t(stack ? 0x7f : 0x3f),0,0,0,0x92,0x40,0});
    m.put(0x520,{0xff,0xff,0,0,0,0x9a,0xcf,0});
    for (unsigned v : {12u,13u,14u}) m.put(0x600+8*v,{0,4,0x20,0,0,0x8e,0,0});
    m.put(0x100,{0xb8,0x10,0,0x8e,0xd8,0x8e,0xc0,0x8e,0xd0,0x66,0xbc,0,0x70,0,0,
                 0x0f,0x01,0x1e,0x10,2,0xb8,uint8_t(wrap || page ? 0x10 : 0x18),0,
                 0x8e,uint8_t(stack ? 0xd0 : 0xd8),
                 0x66,0xb8,0,0x90,0,0,0x0f,0x22,0xd8,
                 0x66,0xb8,0x11,0,1,0xe0,0x0f,0x22,0xc0,0xea,0x60,1,8,0});
    m.put(0x160,{0x66,0xb8,0x44,0x33,0x22,0x11,0x66,0xbe,
                 uint8_t(index),uint8_t(index>>8),uint8_t(index>>16),uint8_t(index>>24),0xf9});
    m.put_dword(0x9000,0xa003);
    for (unsigned s : {0u,3u,6u,7u,0xau,0xfu}) m.put_dword(0xa000+4*s,(s<<12)|3);
    if (wrap) {
        m.put(operation,{0xac,0xfd,0x66,0xbe,2,0,0,0,0x66,0x67,0xad,0xf4});
        m.put(0xffff,{0xba});
        m.put_dword(2,0xaabbccdd);
        m.until([&]{return m.cpu.pc==operation;});
        const unsigned flags=m.cpu.eflags;
        m.until([&]{return m.cpu.pc==operation+1;});
        if (m.cpu.retire_count!=1 || m.reg(0)!=0x112233ba || m.reg(6)!=0x12340000 || m.cpu.eflags!=flags)
            std::cerr<<std::hex<<"LODSB EAX "<<m.reg(0)<<" ESI "<<m.reg(6)<<" EFLAGS "<<m.cpu.eflags
                     <<" from "<<flags<<" retired "<<unsigned(m.cpu.retire_count)<<"\n";
        check(m.cpu.retire_count==1 && m.reg(0)==0x112233ba && m.reg(6)==0x12340000 && m.cpu.eflags==flags,
              "16-bit LODSB did not wrap SI or preserve EAX and EFLAGS");
        m.until([&]{return m.cpu.pc==operation+11;});
        check(m.cpu.retire_count==1 && m.reg(0)==0xaabbccdd && m.reg(6)==0xfffffffe && m.cpu.eflags==(flags|0x400),
              "DF=1 LODSD did not wrap full ESI or preserve flags");
        return;
    }
    if (stack) m.put(operation,{0x36,0x66,0x67,0xad,0xf4});
    else m.put(operation,{0x66,0x67,0xad,0xf4});
    m.put(0x3ffe,{0x78,0x56}); m.put(0x8000,{0x34,0x12});
    m.put(0x400,{0xc7,0x05,0x10,0xa0,0,0,3,0x80,0,0,0x83,0xc4,4,0xcf});
    m.until([&]{return m.cpu.pc==operation;});
    const unsigned flags=m.cpu.eflags;
    m.until([&]{return m.cpu.pc==0x400;});
    check(m.cpu.last_vector==(page ? 14 : stack ? 12 : 13) && !m.cpu.retire_count &&
          m.cpu.cr2==(page ? 0x4000u : 0u) && m.reg(0)==0x11223344 && m.reg(6)==index &&
          m.reg(4)==0x6ff0 && m.dword(0x6ff0)==0 && m.dword(0x6ff4)==operation &&
          m.dword(0x6ff8)==8 && m.dword(0x6ffc)==(flags|0x10000) &&
          (page || !(m.dword(0xa000+4*(index>>12))&0x20)),
          "LODS fault changed EAX/ESI, walked past a segment limit, or lost its restart frame");
    if (page) {
        m.until([&]{return m.cpu.pc==operation+3;});
        check(m.cpu.retire_count==1 && m.reg(0)==0x12345678 && m.reg(6)==0x4002 &&
              m.reg(4)==0x7000 && m.cpu.eflags==flags,
              "split LODSD failed to retry exactly once or clear saved RF");
    }
}

// hold, if not ~0u, is raised for two clocks that many after the faulting
// instruction is first at the head.
void protected_page_fault(PagedAccess access, bool bounded=false, unsigned hold=~0u) {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    m.put(0x200,{23,0,0,5,0,0});
    m.put(0x508,{0xff,0xff,0,0,0,0x9a,0xcf,0,0xff,0xff,0,0,0,0x92,0xcf,0});
    if (bounded) m.ram[0x516]=0x42; // same base and stack, 2FFFFh byte-granularity limit
    m.put(0x210,{0xff,0x07,0,6,0,0});
    m.put(0x670,{0,4,8,0,0,0x8e,0,0});
    m.put(0x100,{0xb8,16,0,0,0,0x8e,0xd8,0x8e,0xc0,0x8e,0xd0,
                 0xbc,0,0x70,0,0,0x0f,0x01,0x1d,0x10,0x02,0,0,
                 0xb8,0,0x90,0,0,0x0f,0x22,0xd8,   // MOV CR3, 9000h
                 0xb8,0x11,0,0x01,0xe0,0x0f,0x22,0xc0, // MOV CR0, PG|WP|PE
                 0xbb,0x78,0x56,0x34,0x12});
    m.put_dword(0x9000,0xa003);
    for (unsigned page : {0u,3u,6u,0xau}) m.put_dword(0xa000+page*4,(page<<12)|3);
    m.put(0x400,{0x0f,0x20,0xd6, // MOV ESI, CR2
                 0xc7,0x05,0x10,0xa0,0,0,0x03,0x80,0,0, // map 4000h -> 8000h, writable
                 0x83,0xc4,0x04,0xcf}); // discard #PF error and IRETD
    const bool bts_sib=access==PagedAccess::SplitScalarBtsSib;
    const bool split_bts=access==PagedAccess::SplitScalarBts || bts_sib;
    const bool fp_sib=access==PagedAccess::SplitFpSib;
    const bool split_fp=access==PagedAccess::SplitFpPrefix || fp_sib;
    const unsigned fault_ip=access==PagedAccess::Fetch ? 0x4000 :
                            access==PagedAccess::SplitLoop ? 0x3fff :
                            fp_sib ? 0x3ffd : (access==PagedAccess::SplitFetch || split_fp) ? 0x3ffe :
                            split_bts ? 0x3ffc :
                            access==PagedAccess::SplitInteger ? 0x137 : 0x12c;
    switch (access) {
    case PagedAccess::Data:
        m.put(0x12c,{0x8b,0x15,0,0x40,0,0,0xf4}); // MOV EDX,[4000h]
        m.put_dword(0x8000,0xcafef00d);
        break;
    case PagedAccess::SplitMemoryAlu:
        // Neither half of a split read-modify-write is written before the
        // fault in its second page.
        m.put(0x12c,{0x83,0x05,0xfe,0x3f,0,0,0x05,0xf4}); // ADD dword [3FFEh],5
        m.put_dword(0x3ffc,0x00105555);
        break;
    case PagedAccess::PushMemory:
        // The read of a PUSH m faults as a read and leaves ESP.
        m.put(0x12c,{0xff,0x35,0,0x40,0,0,0xf4}); // PUSH dword [4000h]
        m.put_dword(0x8000,0x5a5aa5a5);
        break;
    case PagedAccess::MemoryAlu:
    case PagedAccess::ReadOnlyMemoryAlu:
        // The read of a read-modify-write faults as a write, whether its page
        // is absent or present but read-only, and changes nothing.
        m.put(0x12c,{0x83,0x05,0,0x40,0,0,0x05,0xf4}); // ADD dword [4000h],5
        m.put_dword(0x8000,0x10);
        if (access==PagedAccess::ReadOnlyMemoryAlu) {
            m.put_dword(0xa010,0x8001);
            m.put(0x400,{0x0f,0x20,0xd6,0xc7,0x05,0x10,0xa0,0,0,0x03,0x80,0,0,
                         0x0f,0x20,0xd8,0x0f,0x22,0xd8,0x83,0xc4,0x04,0xcf}); // ... reload CR3 ...
        }
        break;
    case PagedAccess::SplitStore:
        m.put(0x12c,{0x89,0x1d,0xfe,0x3f,0,0,0xf4}); // MOV [3FFEh],EBX
        m.put(0x3ffe,{0xde,0xad});
        m.put(0x8000,{0xbe,0xef});
        break;
    case PagedAccess::SplitEnvironment:
        m.put(0x12c,{0xd9,0x35,0xf0,0x3f,0,0,0xf4}); // FNSTENV [3FF0h]
        for (unsigned address=0x3ff0; address<0x4000; address+=4)
            m.put_dword(address,0xdeadbeef);
        m.put_dword(0x8000,0xfeedcafe);
        break;
    case PagedAccess::SplitInteger:
        m.put(0x12c,{0xdb,0xe3,0xd9,0xe8,0xd9,0xe0,0xbc,0xf0,0x3f,0,0, // FNINIT; FLD1; FCHS; MOV ESP,3FF0h
                     0xdf,0x7c,0x24,0x0c,0xdf,0xe0,0xf4}); // FISTP qword [ESP+0Ch]; FNSTSW AX
        m.put_dword(0x3ffc,0x11223344);
        m.put_dword(0x8000,0xa1b2c3d4);
        m.put(0x400,{0xdd,0x3d,0,0x32,0,0,0x0f,0x20,0xd6, // save pre-retry status; MOV ESI,CR2
                     0xc7,0x05,0x10,0xa0,0,0,0x03,0x80,0,0,0x83,0xc4,4,0xcf});
        break;
    case PagedAccess::Fetch:
        m.put(0x12c,{0xe9,0xcf,0x3e,0,0}); // JMP 4000h
        m.put(0x8000,{0xb8,0x78,0x56,0x34,0x12,0xf4});
        break;
    case PagedAccess::SplitFetch:
        m.put(0x12c,{0xe9,0xcd,0x3e,0,0}); // JMP 3FFEh
        m.put(0x3ffe,{0xb8,0x78});
        m.put(0x8000,{0x56,0x34,0x12,0xf4});
        break;
    case PagedAccess::SplitLoop:
        m.put(0x12c,{0x31,0xc9,0xe9,0xcc,0x3e,0,0}); // XOR ECX,ECX; JMP 3FFFh
        m.put(0x3fff,{0xe3});
        m.put(0x8000,{2,0x40,0x40,0xf4}); // JECXZ skips the two INCs after restart
        break;
    case PagedAccess::SplitScalarBts:
    case PagedAccess::SplitScalarBtsSib:
        // The slow scalar LOCK BTS must wait for its displacement (and optional SIB)
        // on the absent code page, even though its register and ModR/M are present.
        m.put(0x12c,{0xbf,3,0,0,0,0xe9,0xc6,0x3e,0,0}); // EDI=3; JMP 3FFCh
        m.put(0x3ffc,{0xf0,0x0f,0xab,uint8_t(bts_sib ? 0x3c : 0x3d)});
        if (bts_sib) m.put(0x8000,{0x25,0,0x35,0,0,0xf4}); // no base or index, disp32
        else m.put(0x8000,{0,0x35,0,0,0xf4}); // [3500h], EDI; HLT
        m.put_dword(0x3500,0x11223340);
        break;
    case PagedAccess::SplitFpPrefix:
    case PagedAccess::SplitFpSib:
        // The saved fast tap first sees only 66 D9, or 66 D9 /7 without SIB.
        // It must demand the missing fetch page before FNSTCW can issue.
        m.put(0x12c,{0xe9,uint8_t(fp_sib ? 0xcc : 0xcd),0x3e,0,0});
        if (fp_sib) {
            m.put(0x3ffd,{0x66,0xd9,0x3c});
            m.put(0x8000,{0x25,0,0x35,0,0,0xf4}); // no base or index, disp32
        } else {
            m.put(0x3ffe,{0x66,0xd9});
            m.put(0x8000,{0x3d,0,0x35,0,0,0xf4});
        }
        m.put_dword(0x3500,0x1122a55a);
        break;
    }
    if (hold!=~0u) {
        m.until([&]{return m.cpu.pc==fault_ip;});
        for (unsigned clock=0;m.cpu.pc!=0x400;++clock) {
            m.cpu.hold=clock>=hold && clock<hold+2;
            m.tick();
        }
        m.cpu.hold=0;
    }
    m.until([&]{return m.cpu.pc==0x400;});
    const unsigned error=access==PagedAccess::ReadOnlyMemoryAlu ? 3 :
                         access==PagedAccess::SplitStore || access==PagedAccess::SplitEnvironment ||
                         access==PagedAccess::SplitInteger || access==PagedAccess::MemoryAlu ||
                         access==PagedAccess::SplitMemoryAlu ? 2 : 0;
    const unsigned stack=access==PagedAccess::SplitInteger ? 0x3ff0 : 0x7000;
    check(m.cpu.last_vector==14 && !m.cpu.retire_count && m.reg(4)==stack-16 &&
          m.dword(stack-12)==fault_ip && m.dword(stack-8)==8 &&
          m.dword(stack-16)==error,
          "incorrect paged fault frame or retirement");
    if (access==PagedAccess::MemoryAlu || access==PagedAccess::ReadOnlyMemoryAlu)
        check(m.dword(0x8000)==0x10 && m.cpu.cr2==0x4000,"faulting memory ALU wrote or lost CR2");
    if (access==PagedAccess::SplitMemoryAlu)
        check(m.dword(0x3ffc)==0x00105555 && m.dword(0x8000)==0 && m.cpu.cr2==0x4000,
              "faulting split memory ALU wrote a half or lost CR2");
    if (access==PagedAccess::SplitInteger)
        check(m.dword(0x3ffc)==0x11223344 && m.dword(0x8000)==0xa1b2c3d4,
              "FISTP wrote before the second page passed translation");
    if (access==PagedAccess::SplitStore)
        check(m.word(0x3ffe)==0xadde && m.word(0x8000)==0xefbe,
              "split store changed either page before its full translation");
    if (split_bts)
        check(m.dword(0x3500)==0x11223340,"scalar locked BTS executed before SIB/displacement-page translation");
    if (split_fp)
        check(m.dword(0x3500)==0x1122a55a,"x87 store issued before the ModR/M or SIB fetch fault");
    if (access==PagedAccess::SplitEnvironment)
        check(m.word(0x3ff0)==0x037f && m.word(0x3ff4)==0 && m.word(0x3ff8)==0xffff &&
              m.dword(0x3ffc)!=0xdeadbeef && m.dword(0x8000)==0xfeedcafe,
              "FNSTENV did not write each valid field before its page fault");
    m.until([&]{return bool(m.cpu.stopped);});
    check(m.reg(4)==stack-(access==PagedAccess::PushMemory ? 4 : 0) && m.reg(6)==0x4000 && (m.dword(0xa010)&1),
          "IRETD lost ESP or page fault linear address");
    switch (access) {
    case PagedAccess::Data:
        check(m.reg(2)==0xcafef00d && m.cpu.pc==0x132,"faulting load did not restart");
        break;
    case PagedAccess::PushMemory:
        for (unsigned n=0;n<40;++n) m.tick();
        check(m.dword(0x6ffc)==0x5a5aa5a5 && m.cpu.pc==0x132,"faulting PUSH m did not restart once");
        break;
    case PagedAccess::MemoryAlu:
    case PagedAccess::ReadOnlyMemoryAlu:
        for (unsigned n=0;n<40;++n) m.tick();   // let the store reach the bus
        check(m.dword(0x8000)==0x15 && m.cpu.pc==0x133,"faulting memory ALU did not restart once");
        break;
    case PagedAccess::SplitMemoryAlu:
        for (unsigned n=0;n<40;++n) m.tick();
        check(m.dword(0x3ffc)==0x00155555 && m.dword(0x8000)==0 && m.cpu.pc==0x133,
              "faulting split memory ALU did not restart once");
        break;
    case PagedAccess::SplitStore:
        check(m.word(0x3ffe)==0x5678 && m.word(0x8000)==0x1234 && m.cpu.pc==0x132,
              "faulting split store did not restart in physical page order");
        break;
    case PagedAccess::SplitEnvironment:
        check(m.word(0x3ff0)==0x037f && m.word(0x3ff8)==0xffff &&
              m.dword(0x8000)!=0xfeedcafe && m.cpu.pc==0x132,
              "FNSTENV did not restart across the repaired page");
        break;
    case PagedAccess::SplitInteger:
        check(m.word(0x3200)==0x3800 && uint16_t(m.reg(0))==0 &&
              m.dword(0x3ffc)==0xffffffff && m.dword(0x8000)==0xffffffff && m.cpu.pc==0x13d,
              "retried FISTP did not pop once after writing both physical pages");
        break;
    case PagedAccess::Fetch:
    case PagedAccess::SplitFetch:
        check(m.reg(0)==0x12345678 && m.cpu.pc==fault_ip+5,"faulting fetch did not restart");
        break;
    case PagedAccess::SplitLoop:
        check(m.reg(0)==0xe0010011 && m.cpu.pc==0x4003,"split JECXZ did not take its branch after restart");
        break;
    case PagedAccess::SplitScalarBts:
    case PagedAccess::SplitScalarBtsSib:
        check(m.dword(0x3500)==0x11223348 && m.cpu.pc==fault_ip+(bts_sib ? 9 : 8) && !(m.cpu.eflags&1),
              "retried scalar locked BTS did not preserve the bit index or retire once");
        break;
    case PagedAccess::SplitFpPrefix:
    case PagedAccess::SplitFpSib:
        check(m.dword(0x3500)==0x1122037f && m.cpu.pc==fault_ip+(fp_sib ? 8 : 7),
              "retried prefixed FNSTCW did not resume with the complete saved geometry");
        break;
    }
}

void protected_task_jump(bool paged,bool far_memory=false) {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    m.put(0x200,{47,0,0,5,0,0});
    m.put(0x508,{0xff,0xff,0,0,0,0x9a,0xcf,0,0xff,0xff,0,0,0,0x92,0xcf,0,
                 0x67,0,0,0x20,0,0x89,0,0,0x67,0,0,0x30,0,0x89,0,0,
                 15,0,0,0x40,0,0x82,0,0});
    constexpr unsigned directory_a=0x9000, table_a=0xa000, directory_b=0xc000, table_b=0xd000;
    constexpr unsigned marker_a=0xbace0001, marker_b=0xbace0002;
    const unsigned ldt_page=paged ? 0x14000 : 0x4000;
    m.put(ldt_page+8,{0xff,0xff,0,0,0,0x9a,0xcf,0}); // Incoming CS uses the new LDT.
    m.put(0x100,{0xb8,16,0,0,0,0x8e,0xd8,0x8e,0xc0,0x8e,0xd0,
                 0xb8,0x18,0,0,0,0x0f,0x00,0xd8,
                 0xea,0,0,0,0,0x20,0,0xf4});   // LTR AX; JMP TSS 20h; HLT sentinel
    m.put(0x300,{0x42,0xea,0,0,0,0,0x18,0});   // INC EDX; JMP back to the old task.
    const unsigned task_b_entry=paged ? 0x5300 : 0x300;
    const unsigned task_a_resume=paged ? 0x1112 : far_memory ? 0x18a : 0x11a;
    if (far_memory) {
        m.put(0x200,{55,0,0,5,0,0});
        m.put(0x530,{0xff,0xff,0,0,0,0x9a,0,0}); // private 16-bit monitor code selector
        m.put(0x113,{0xea,0x80,1,0,0,0x30,0});
        m.put(0x180,{0x8c,0xdb,0x8e,0xe3,0x66,0x64,0xff,0x2e,0x20,6,0xf4});
        m.put(0x620,{0xef,0xbe,0xad,0xde,0x20,0}); // task entry uses TSS.EIP, not this offset
    }
    if (paged) {
        m.put_dword(directory_a,table_a|3);
        m.put_dword(directory_b,table_b|3);
        for (unsigned table : {table_a,table_b})
            for (unsigned page : {0u,2u,3u}) m.put_dword(table+4*page,(page<<12)|3); // shared GDT and TSS images
        m.put_dword(table_a+4*1,0x8003);
        m.put_dword(table_b+4*1,0xb003); // same code address, different physical instructions
        m.put_dword(table_b+4*4,ldt_page|3);
        m.put_dword(table_b+4*5,0x16003); // incoming task entry exists only in B
        m.put_dword(table_a+4*6,0x1a003);
        m.put_dword(table_b+4*6,0x1b003);
        m.put_dword(0x1a000,marker_a); m.put_dword(0x1b000,marker_b);
        // The JMP task switch reads CR3 from the incoming TSS. Saving the old
        // task leaves its CR3 image untouched, so the OS initializes both.
        m.put_dword(0x201c,directory_a); m.put_dword(0x301c,directory_b);
        m.put(0x113,{0xb8,0,0x90,0,0,0x0f,0x22,0xd8,
                     0xb8,0x11,0,1,0xe0,0x0f,0x22,0xc0,0xe9});
        m.put_dword(0x124,0x1100-0x128); // enable paging, then transfer into task A's code page
        m.put(0x8100,{0x8b,0x1d,0,0x60,0,0,0xb8,0x18,0,0,0,0xea,0,0,0,0,0x20,0,
                      0x0f,0x20,0xda,0x8b,0x0d,0,0x60,0,0,0xf4}); // read CR3 and A's data again
        m.put(0x16300,{0x8b,0x1d,0,0x60,0,0,0xe9});
        m.put_dword(0x16307,0x1180u-0x530bu);
        m.put(0xb180,{0x42,0x0f,0x20,0xd9,0xea,0,0,0,0,0x18,0}); // INC EDX; MOV ECX,CR3; JMP task A
        m.put(0x8180,{0xf4}); // catches A's stale instruction mapping in B
        m.put(0xb112,{0xf4}); // catches B's stale instruction mapping on return
    }
    m.put_dword(0x3020,task_b_entry);
    m.put_dword(0x3024,0x46);
    m.put_dword(0x3028,0x12345678);
    m.put_dword(0x3030,0x9abcde00);
    m.put_dword(0x3038,0x7000);
    m.put_dword(0x3048,0x10); // ES
    m.put_dword(0x304c,0x0c); // CS
    m.put_dword(0x3050,0x10); // SS
    m.put_dword(0x3054,0x10); // DS
    m.put_dword(0x3060,0x28); // LDTR
    m.until([&]{return m.cpu.pc==task_b_entry && m.cpu.retire_count!=0;});
    check(m.cpu.cs==0x0c && m.reg(0)==0x12345678 && m.reg(2)==0x9abcde00 && m.reg(4)==0x7000 &&
          (m.cpu.cr0&8) && m.ram[0x51d]==0x89 && m.ram[0x525]==0x8b &&
          m.dword(0x2020)==task_a_resume && m.dword(0x2028)==0x18 && m.ram[ldt_page+13]==0x9b,
          "task switch did not install GPR/LDT state and update both task descriptors");
    m.until([&]{return bool(m.cpu.stopped);});
    check(m.cpu.pc==task_a_resume+(paged ? 9u : 0u) && m.cpu.stop_reason==1 && m.cpu.cs==(far_memory ? 0x30 : 8) && m.reg(0)==0x18 &&
          m.ram[0x51d]==0x8b && m.ram[0x525]==0x89 && m.dword(0x3030)==0x9abcde01,
          "reverse task switch lost the old resume PC or the new task image");
    if (paged) {
        check(m.dword(0x2034)==marker_a && m.reg(3)==marker_a && m.dword(0x3034)==marker_b &&
              m.reg(1)==marker_a && m.reg(2)==directory_a && m.dword(0x302c)==directory_b &&
              m.dword(0x3020)==0x118b && m.dword(0x201c)==directory_a && m.dword(0x301c)==directory_b,
              "task CR3 or cached instruction/data translations survived the wrong address space");
        check(m.dword(table_a+4*4)==0 && m.dword(table_a+4*5)==0 && (m.dword(table_b+4*4)&0x60)==0x60 &&
              (m.dword(table_b+4*5)&0x20) && (m.dword(table_a+4)&0x20) && (m.dword(table_b+4)&0x20),
              "new-task LDT accessed-bit write or code fetches used the wrong page table");
    }
}

void level_through_iret() {
    Guest m({0xbc,0,0x70,0xfb,0x90,0x43,0xeb,0xfe});
    m.cpu.manual_intr=1;
    m.until([&]{return m.cpu.inta_req;});
    auto flags=m.cpu.eflags;
    m.cpu.manual_ack=1; m.tick(); m.cpu.manual_ack=0;
    m.entry(5,0x7000,flags); m.returned(5,0x7000,flags);
    m.until([&]{return m.cpu.inta_req;});
    check(m.cpu.pc==bios+5 && m.reg(3)==0 && m.acks==1,"held INTR bypassed IF or got a shadow after IRET");
}

void stack_flags() {
    Guest m({0xbc,0,0x70,0x66,0x9d,0x66,0x9c,0x9c,0xfa,0x9d,0x90,0xeb,0xfe});
    m.put(0x7000,{0xff,0xff,0xff,0xff});
    m.at(5); check(m.cpu.eflags==0x247fd7 && m.reg(4)==0x7004,"POPFD mask");
    m.at(8);
    check(m.word(0x7000)==0x7fd7 && m.word(0x7002)==0x24 && m.word(0x6ffe)==0x7fd7,"PUSHFD/PUSHF image");
    m.at(9); check(!(m.cpu.eflags&0x200),"CLI failed");
    m.cpu.manual_intr=1;
    m.irq(10); // POPF enabling IF admits at the very next instruction.
    check(m.cpu.eflags==0x247fd7 && m.reg(4)==0x7000,"POPF flags/SP");
    m.entry(10,0x7000,0x247fd7);

    for (unsigned op : {0x9cu,0x9du}) {
        for (bool wide : {false,true}) {
            Guest f({0xbc,0,0,0x90});
            auto sp=op==0x9c ? 1u : 0xffffu;
            f.put(bios+1,{uint8_t(sp),uint8_t(sp>>8)});
            f.put(bios+3,{uint8_t(wide ? 0x66 : op),uint8_t(op)});
            f.until([&]{return bool(f.cpu.stopped);});
            check(f.cpu.stop_reason==3 && f.cpu.pc==bios+3 && f.reg(4)==sp &&
                  f.cpu.eflags==2 && !f.writes,"faulting PUSHF/POPF changed state");
        }
    }
}

// Scalar protected-mode XCHG with memory and LDS through 32-bit addressing,
// in 32-bit code with bounded data segments (so the fast engine stays off).
void protected_xchg_and_lds(bool read_only) {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    m.put(0x200,{0x2f,0,0,5,0,0});
    m.put(0x508,{0xff,0xff,0,0,0,0x9a,0xcf,0, 0xff,0xff,0,0,0,0x92,0xcf,0,
                 0xff,0xff,0,0,1,0x92,0x40,0,     // 18h: data at 10000h
                 0xff,0xff,0,0,1,0x90,0x40,0,     // 20h: read-only alias
                 0xff,0xff,0,0,2,0x92,0x40,0});   // 28h: data at 20000h
    m.put(0x100,{0xb8,16,0,0,0,0x8e,0xd0,0xbc,0,0x70,0,0,     // SS, ESP
                 0xb8,0x18,0,0,0,0x8e,0xd8,0xb8,0x20,0,0,0,0x8e,0xc0, // DS 18h, ES read-only 20h
                 0xbe,0,0x40,0,0,0xb9,1,0,0,0,                    // ESI=4000h, ECX=1
                 0xbb,0x78,0x56,0x34,0x12,0xba,0xef,0xbe,0,0,0xb8,0x5a,0,0,0}); // EBX, EDX, EAX
    if (read_only) {
        m.put(0x133,{0x26,0x87,0x1e,0xf4}); // XCHG ES:[ESI],EBX into the read-only alias
    } else {
        m.put(0x133,{0x87,0x5c,0x8e,0xfc,       // XCHG [ESI+ECX*4-4],EBX
                     0x66,0x87,0x56,0x08,       // XCHG [ESI+8],DX
                     0x86,0x46,0x0c,            // XCHG [ESI+0Ch],AL
                     0xc5,0x7c,0x8e,0x0c,       // LDS EDI,[ESI+ECX*4+0Ch]: DS=28h
                     0x66,0xc5,0x7e,0x18,       // LDS DI,[ESI+18h] in the new DS: DS=18h
                     0x8b,0x0d,0,0,0,0,0xf4});  // MOV ECX,[0]; HLT (diagnostic stop)
    }
    m.put_dword(0x14000,0xaabbccdd); m.put_dword(0x14008,0x33331111); m.put_dword(0x1400c,0x44444422);
    m.put_dword(0x14010,0xcafef00d); m.put_dword(0x14014,0x28);
    m.put_dword(0x24018,0x00184321); m.put_dword(0x10000,0x600d5eed);
    m.until([&]{return bool(m.cpu.stopped);});
    if (read_only) {
        check(m.cpu.pc==0x133 && m.cpu.stop_reason==3 && m.reg(3)==0x12345678 && m.dword(0x14000)==0xaabbccdd &&
              !m.cpu.retire_count, "read-only XCHG committed or did not stop at the instruction");
        return;
    }
    check(m.cpu.stop_reason==1 && m.dword(0x14000)==0x12345678 && m.reg(3)==0xaabbccdd &&
          m.dword(0x14008)==0x3333beef && m.reg(2)==0x1111 && m.dword(0x1400c)==0x4444445a && m.reg(0)==0x22 &&
          m.reg(7)==0xcafe4321 && m.reg(1)==0x600d5eed,
          "protected XCHG or 32-bit-address LDS produced wrong memory, registers or DS");
}

void flat_scalar_fallback() {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,1,0,8,0});
    m.put(0x200,{0x17,0,0,5,0,0});
    m.put(0x508,{0xff,0xff,0,0,0,0x9a,0xcf,0, 0xff,0xff,0,0,0,0x92,0xcf,0});
    m.put(0x10100,{0xb8,16,0,0,0,0x8e,0xd0,0x8e,0xd8,0x8e,0xc0,
                 0xb8,0xef,0xbe,0x78,0x56,0xbe,0,0x40,0,0,
                 0xb9,2,0,0,0,0xbf,0,0,0,0,
                 0x66,0x87,0x46,0x06, // XCHG [ESI+6],AX
                 0x47,0xe2,0xfd,      // count the two LOOP iterations in EDI
                 0x89,0xfb,0xbe,0,0x40,1,0,0xbf,0,0x50,1,0,
                 0x66,0xad,0x66,0xab, // LODSW; STOSW, with full ESI and EDI
                 0x0f,0x01,0x05,0,0x60,1,0,    // SGDT [16000h]
                 0x0f,0x01,0x0d,8,0x60,1,0,    // SIDT [16008h]
                 0xbc,0,0x70,1,0,0xbd,0x78,0x56,0x34,0x12,
                 0xf9,0x9c,0x5a,0xf8,0xf5,    // STC; PUSHFD; POP EDX; CLC; CMC
                 0xc8,0xb4,0,0,0x89,0xe1,0xc9, // ENTER B4h,0; MOV ECX,ESP; LEAVE
                 0xbc,0,0x80,1,0,0x68,0xea,0x1d,0xad,0xab,
                 0x8f,0x44,0x24,0x04, // POP [ESP+4] uses the incremented ESP
                 0x97,0x66,0x97,    // XCHG EAX,EDI; XCHG AX,DI
                 0x0f,0x01,0x9b,0x16,0x60,1,0, // LIDT [EBX+16016h]
                 0x0f,0x01,0x0d,0x20,0x60,1,0, // SIDT [16020h]
                 0xf4});
    m.put_dword(0x4004,0x1234dcba);
    m.put_dword(0x14000,0x01235678); m.put_dword(0x15000,0xdeadbeef);
    m.put_dword(0x16f48,0xbecabeca);
    m.put_dword(0x16018,0x54320123); m.put_dword(0x1601c,0x76);
    m.until([&]{return m.cpu.flat_active || m.cpu.stopped;});
    check(m.cpu.flat_active,"flat XCHG fixture did not enter the fast engine");
    m.until([&]{return bool(m.cpu.stopped);});
    check(m.cpu.pc==0x10179 && m.reg(0)==0x00015678 && m.reg(7)==0x56785002,
          "flat accumulator XCHG did not preserve the unswapped upper halves");
    check(m.dword(0x4004)==0xbeefdcba && m.reg(3)==2 && m.reg(6)==0x14002 &&
          m.dword(0x15000)==0xdead5678,"flat word XCHG, LOOP, LODSW or STOSW did not retire through the scalar sequencer");
    check(m.word(0x16000)==0x17 && m.dword(0x16002)==0x500 &&
          m.word(0x16008)==0xffff && m.dword(0x1600a)==0, // IDTR keeps its reset limit until the first LIDT
          "flat SGDT or SIDT did not write the six-byte table register");
    check(m.word(0x16020)==0x123 && m.dword(0x16022)==0x00765432,
          "flat LIDT did not load both fields through a register-based address");
    check(m.reg(1)==0x16f48 && m.reg(5)==0x12345678 &&
          m.dword(0x16ffc)==0x12345678 && m.dword(0x16f48)==0xbecabeca,
          "flat ENTER or LEAVE lost the 32-bit stack frame");
    check((m.reg(2)&1) && (m.cpu.eflags&1),"flat carry controls lost CF");
    check(m.reg(4)==0x18000 && m.dword(0x18000)==0 && m.dword(0x18004)==0xabad1dea,
          "flat POP m did not use the incremented ESP");
}

void flat_bit_scan() {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,1,0,8,0});
    m.put(0x200,{0x17,0,0,5,0,0});
    m.put(0x508,{0xff,0xff,0,0,0,0x9a,0xcf,0, 0xff,0xff,0,0,0,0x92,0xcf,0});
    m.put(0x10100,{0xb8,16,0,0,0,0x8e,0xd0,0x8e,0xd8,0x8e,0xc0,
                 0xb8,0xef,0xbe,0x78,0x56,0xb9,0x10,0,0,0x80,
                 0x31,0xd2,0x31,0xed,       // EDX=EBP=0 and ZF=1
                 0x0f,0xbc,0xf9,           // BSF EDI,ECX
                 0x0f,0x95,0xc2,           // SETNZ DL
                 0x66,0x0f,0xbd,0x05,0,0x40,0,0, // BSR AX,[4000h]
                 0x0f,0xbd,0x1d,0,0x40,0,0,     // BSR EBX,[4000h]
                 0x0f,0xbc,0xc5,           // BSF EAX,EBP (zero)
                 0x0f,0x94,0x05,4,0x40,0,0,     // SETZ [4004h]
                 0x0f,0x95,0x84,0x53,0xe4,0x3f,0,0, // SETNZ [EBX+EDX*2+3fe4h]
                 0xf9,0xd1,0xd2,0x89,0xd5, // STC; RCL EDX,1; MOV EBP,EDX
                 0x66,0xd1,0xda,           // RCR DX,1
                 0xf4});
    m.put_dword(0x4000,0x80008010);
    m.put_dword(0x4004,0xaabbccdd);
    m.until([&]{return m.cpu.flat_active || m.cpu.stopped;});
    check(m.cpu.flat_active,"bit-scan fixture did not enter the fast engine");
    m.until([&]{return bool(m.cpu.stopped);});
    check(m.reg(7)==4 && m.reg(2)==1 && m.reg(3)==31 && m.reg(0)==0x5678000f &&
          (m.cpu.eflags&0x40),"bit scan returned the wrong index, width or zero flag");
    check(m.dword(0x4004)==0xaabb0001,"flat SETcc m did not write only the addressed byte");
    check(m.reg(5)==3 && (m.cpu.eflags&1),"flat RCL or RCR lost carry or used the wrong width");
}

// CWSDPMI r1 (CWSDPMI.EXE SHA-256 0a890815df6cbdc052915a856c16944cedec825267e7b6e453c351a0cdc695f2,
// shipped beside the benchmark QUAKE.EXE) runs its client at CPL3. Once the client
// installs a protected-mode IRQ handler (INT 31h/0205h), an IRQ taken in protected
// mode enters the ring-0 16-bit irq_common stub through a DPL3 386 interrupt gate,
// which IRETDs outward to the ring-3 handler on the locked stack. The handler's IRETD
// lands on _user_interrupt_return, which calls through the DPL3 386 call gate g_iret
// (0080h) to ring 0. ring0_iret then IRETDs back to the interrupted client. The byte
// ranges below are copied verbatim from that binary: code offsets 3F64h-402Dh
// (file 4164h, irq0..irq15 stubs and irq_common) and 10E0h-1121h (file 12E0h,
// _user_interrupt_return and ring0_iret). The descriptor shapes follow its
// CONTROL.C: 16-bit g_rcode/g_pcode, B=1 g_rdata/g_pdata, SS0 = g_rdata.
void cwsdpmi_ring3_irq(bool flat) {
    constexpr unsigned cws_cs=0x20000, cws_ds=0x30000, tss=0x5000, ring0_sp=0x1000;
    constexpr unsigned handler_table=0x2426, locked_count=0x398, locked_top=0x3484;
    const unsigned client_base=flat ? 0 : 0x40000;
    const unsigned loop=0x40100-client_base, isr=0x40200-client_base;
    const unsigned key=0x40800-client_base, count=0x40804-client_base, client_sp=0x4f000-client_base;
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    m.clock_limit=200000;
    m.put(0x200,{0x87,0,0,0x10,0,0});          // GDTR: 17 descriptors at 1000h
    m.put(0x210,{0xff,0x07,0,0x20,0,0});       // IDTR at 2000h
    m.put(0x1008,{0xff,0xff,0,0,0,0x9a,0xcf,0, 0xff,0xff,0,0,0,0x92,0xcf,0,
                  0xff,0xff,0,0,2,0x9a,0,0,       // 18h g_rcode
                  0xff,0xff,0,0,3,0x92,0x40,0,    // 20h g_rdata
                  0xff,0xff,0,0,2,0xfa,0,0,       // 2Bh g_pcode
                  0xff,0xff,0,0,3,0xf2,0x40,0});  // 33h g_pdata
    if (flat) m.put(0x1038,{0xff,0xff,0,0,0,0xfa,0xcf,0, 0xff,0xff,0,0,0,0xf2,0xcf,0}); // 3Bh/43h client
    else m.put(0x1038,{0xff,0xff,0,0,4,0xfa,0x40,0, 0xff,0xff,0,0,4,0xf2,0x40,0});
    m.put(0x1060,{0x67,0,0,0x50,0,0x89,0,0});   // 60h: 386 TSS
    m.put(0x1080,{0xe5,0x10,0x18,0,0,0xec,0,0}); // 80h g_iret: DPL3 386 call gate, no parameters
    m.put(0x2000+0x89*8,{0x68,0x3f,0x18,0,0,0xee,0,0}); // IRQ1 at the remapped master base 88h
    m.put_dword(tss+4,ring0_sp); m.put(tss+8,{0x20,0});
    m.put(cws_cs+0x3f64,{
        0x6a,0x00,0xeb,0x3c,0x6a,0x06,0xeb,0x38,0x6a,0x0c,0xeb,0x34,0x6a,0x12,0xeb,0x30,0x6a,0x18,0xeb,0x2c,
        0x6a,0x1e,0xeb,0x28,0x6a,0x24,0xeb,0x24,0x6a,0x2a,0xeb,0x20,0x6a,0x30,0xeb,0x1c,0x6a,0x36,0xeb,0x18,
        0x6a,0x3c,0xeb,0x14,0x6a,0x42,0xeb,0x10,0x6a,0x48,0xeb,0x0c,0x6a,0x4e,0xeb,0x08,0x6a,0x54,0xeb,0x04,
        0x6a,0x5a,0xeb,0x00,0x55,0x8b,0xec,0x1e,0x06,0x66,0x56,0x66,0x57,0x66,0x51,0x6a,0x33,0x1f,0x80,0x3e,
        0x98,0x03,0x00,0x75,0x0a,0x66,0x8d,0x3e,0x84,0x34,0x6a,0x33,0x07,0xeb,0x0b,0x66,0x8b,0x7e,0x10,0x8e,
        0x46,0x14,0x66,0x83,0xef,0x14,0xfe,0x06,0x98,0x03,0x66,0xb9,0x05,0x00,0x00,0x00,0x66,0x0f,0xb7,0xf5,
        0x83,0xc6,0x04,0xfc,0xf3,0x66,0x36,0x67,0xa5,0x66,0x83,0xef,0x20,0x66,0x26,0x67,0xc7,0x47,0x08,0x02,
        0x30,0x00,0x00,0x26,0x67,0xc7,0x47,0x04,0x2b,0x00,0x66,0x26,0x67,0xc7,0x07,0xe0,0x10,0x00,0x00,0x87,
        0x5e,0x02,0x66,0x8b,0x8f,0x26,0x24,0x66,0x89,0x4e,0x04,0x8b,0x8f,0x2a,0x24,0x89,0x4e,0x08,0xc7,0x46,
        0x0c,0x02,0x30,0x66,0x89,0x7e,0x10,0x8c,0x46,0x14,0x66,0x59,0x66,0x5f,0x66,0x5e,0x07,0x1f,0x5d,0x5b,
        0x66,0xcf});
    m.put(cws_cs+0x10e0,{
        0x9a,0x00,0x00,0x80,0x00,0x66,0x83,0xec,0x04,0x66,0x55,0x66,0x8b,0xec,0x1e,0x06,0x66,0x56,0x66,0x57,
        0x66,0x51,0x66,0xb9,0x05,0x00,0x00,0x00,0x66,0x8b,0xfd,0x66,0x83,0xc7,0x04,0x16,0x07,0x66,0x67,0xc5,
        0x75,0x10,0xfc,0xf3,0x66,0x67,0xa5,0x66,0x59,0x66,0x5f,0x66,0x5e,0x6a,0x33,0x1f,0xfe,0x0e,0x98,0x03,
        0x07,0x1f,0x66,0x5d,0x66,0xcf});
    m.put_dword(cws_ds+handler_table+6,isr); m.put(cws_ds+handler_table+10,{0x3b,0}); // IRQ1 -> 003B:isr
    // Ring-3 client: a busy loop and a keyboard handler that reads port 60h,
    // pulses the 61h acknowledge bit and sends the master EOI.
    m.put(client_base+loop-8,{0x66,0xb8,0x43,0,0x8e,0xd8,0x8e,0xc0, // MOV AX,43h; MOV DS,AX; MOV ES,AX
                              0x43,0xeb,0xfd}); // INC EBX; JMP loop
    m.put(client_base+isr,{0x50,0xe4,0x60,0xa2,uint8_t(key),uint8_t(key>>8),uint8_t(key>>16),0,
                           0xff,0x05,uint8_t(count),uint8_t(count>>8),uint8_t(count>>16),0,
                           0xe4,0x61,0x0c,0x80,0xe6,0x61,0x24,0x7f,0xe6,0x61,
                           0xb0,0x20,0xe6,0x20,0x58,0xcf}); // ... POP EAX; IRETD
    m.put(0x100,{0xb8,16,0,0,0,0x8e,0xd8,0x8e,0xc0,0x8e,0xd0,0xbc,0,0x70,0,0,
                 0x0f,0x01,0x1d,0x10,0x02,0,0,                       // LIDT [210h]
                 0xb0,0x11,0xe6,0x20,0xb0,0x88,0xe6,0x21,             // ICW1, ICW2 = 88h
                 0xb0,0x04,0xe6,0x21,0xb0,0x01,0xe6,0x21,0xb0,0xfd,0xe6,0x21, // ICW3, ICW4, unmask IRQ1
                 0xb8,0x60,0,0,0,0x0f,0x00,0xd8,                      // LTR 60h
                 0xb8,0,0x90,0,0,0x0f,0x22,0xd8,                      // MOV CR3,9000h
                 0xb8,0x11,0,1,0xe0,0x0f,0x22,0xc0,                   // MOV CR0,PG|WP|PE
                 0x6a,0x43,0x68,uint8_t(client_sp),uint8_t(client_sp>>8),uint8_t(client_sp>>16),0,
                 0x68,0x02,0x32,0,0,0x6a,0x3b,                        // EFLAGS IOPL3|IF, CS 3Bh
                 0x68,uint8_t(loop-8),uint8_t((loop-8)>>8),uint8_t((loop-8)>>16),0,0xcf}); // IRETD to CPL3
    m.put_dword(0x9000,0xa007);
    for (unsigned page=0;page<256;++page) m.put_dword(0xa000+4*page,(page<<12)|7);
    m.cpu.manual=0;
    const unsigned client_flags=0x3202;
    m.until([&]{return m.cpu.pc==client_base+loop && m.cpu.cs==0x3b;});
    check(m.reg(4)==client_sp && (m.cpu.eflags&0x3200)==client_flags-2,"setup did not enter the CPL3 client");
    for (int i=0;i<200;++i) m.tick();
    check(bool(m.cpu.flat_active)==flat,"CPL3 client loop ran on the wrong engine");
    for (unsigned n=1;n<=2;++n) {
        const uint8_t scan=n==1 ? 0x1e : 0x9e;
        m.cpu.kbd_data=scan;
        m.cpu.irq1=1;
        m.until([&]{return m.cpu.pc==client_base+isr;});
        m.cpu.irq1=0;
        check(m.cpu.cs==0x3b && m.reg(4)==locked_top-12 && !(m.cpu.eflags&0x200) && (m.cpu.eflags&0x3000)==0x3000 &&
              m.cpu.last_vector==0x89 && m.ram[cws_ds+locked_count]==1,
              "CWSDPMI irq_common did not reach the ring-3 handler on the locked stack");
        check(m.dword(cws_ds+locked_top-12)==0x10e0 && m.dword(cws_ds+locked_top-8)==0x2b &&
              m.dword(cws_ds+locked_top-4)==0x3002 && m.dword(cws_ds+locked_top+4)==0x3b &&
              m.dword(cws_ds+locked_top+12)==client_sp && m.dword(cws_ds+locked_top+16)==0x43 &&
              (m.dword(cws_ds+locked_top+8)&0x200),
              "incorrect locked-stack frame for the ring-3 handler");
        // The handler's IRETD reaches _user_interrupt_return; its CALL FAR
        // through g_iret runs ring0_iret at CPL0 on the TSS stack.
        m.until([&]{return m.cpu.pc==cws_cs+0x10e5;});
        check(m.cpu.cs==0x18 && m.reg(4)==ring0_sp-16 && m.dword(cws_ds+ring0_sp-4)==0x33 &&
              m.dword(cws_ds+ring0_sp-8)==locked_top && m.dword(cws_ds+ring0_sp-12)==0x2b &&
              m.dword(cws_ds+ring0_sp-16)==0x10e5 && (m.cpu.eflags&0x3200)==0x3000,
              "call gate did not switch to the ring-0 TSS stack with an outer CALL frame");
        m.until([&]{return m.cpu.cs==0x3b && m.cpu.pc>=client_base+loop && m.cpu.pc<client_base+loop+3;});
        for (int i=0;i<200;++i) m.tick();
        check(m.reg(4)==client_sp && (m.cpu.eflags&0x3200)==client_flags-2 && m.ram[cws_ds+locked_count]==0 &&
              bool(m.cpu.flat_active)==flat &&
              m.ram[client_base+key]==scan && m.dword(client_base+count)==n,
              "ring0_iret did not return to the interrupted CPL3 client");
    }
    check(m.acks==2 && !m.cpu.pic_intr,"PIC did not acknowledge both keyboard IRQs and accept their EOIs");
}
}
// A byte or dword read-modify-write takes five clocks alone in U in each
// of its forms: the Pentium's three, and two for its store through the
// engine's registered link to the memory unit. Its read was sent from
// decode and is answered as it reaches execute. An x87
// instruction may follow it directly. Each writes a line other than the one written before it. INC
// and DEC keep CF for ADC. The word form, which the Pentium decodes a clock
// longer, takes at least four, and one whose base was just written at least
// two more than a load in its place. Results are those of three passes.
void memory_alu_clocks() {
    constexpr unsigned any=~0u;
    const std::vector<X87Step> body{
        {{0x8b,0x03},any,"MOV EAX,[EBX]"},
        {{0x83,0x43,0x10,0x05},2,"ADD dword [EBX+10h],5"},
        {{0xff,0x43,0x20},2,"INC dword [EBX+20h]"},
        {{0x01,0x43,0x18},2,"ADD [EBX+18h],EAX"},
        {{0x28,0x7b,0x30},2,"SUB byte [EBX+30h],BH"},
        {{0xfe,0x4c,0x23,0x1d},2,"DEC byte [EBX+1Dh] by SIB"},
        {{0x83,0x53,0x24,0x00},2,"ADC dword [EBX+24h],0"},
        {{0xff,0x05,0xb4,0x70,0,0},any,"INC dword [70B4h]"},
        {{0xd9,0x03},any,"FLD m32 behind a store"}, {{0xd9,0x5b,0x28},any,"FSTP m32"},
        {{0x8d,0x73,0x14},any,"LEA ESI,[EBX+14h]"}, {{0x8b,0x16},any,"MOV EDX,[ESI] behind its base"},
        {{0x8d,0x73,0x2c},any,"LEA ESI,[EBX+2Ch]"}, {{0xff,0x06},any,"INC dword [ESI] behind its base"},
        {{0x83,0x43,0x3e,0x07},any,"ADD dword [EBX+3Eh],7 across lines"},
        {{0x66,0x83,0x43,0x1e,0xff},any,"ADD word [EBX+1Eh],-1"}};
    const auto run=x87_run(body);
    bool exact=true;
    for (unsigned n=0;n<body.size();++n) if (body[n].clocks!=any && run.clocks[n]!=body[n].clocks) {
        std::cerr<<"memory ALU clocks: "<<body[n].name<<" took "<<run.clocks[n]<<", expected "<<body[n].clocks<<"\n";
        exact=false;
    }
    check(run.stored[0]==15 && run.stored[2]==3u*float_bits(1.5f) && run.stored[3]==0xfffdfd00 &&
          run.stored[4]==3 && run.stored[5]==2 && run.stored[6]==float_bits(1.5f) &&
          run.stored[8]==0xb0 && run.stored[9]==3 && run.stored[7]==3 &&
          run.stored[11]==0x150000 && run.stored[12]==0,
          "memory ALU loop computed the wrong values");
    std::cerr<<"memory ALU: the seventh in a row, behind a full write buffer, "<<run.clocks[7]<<" clocks\n";
    std::cerr<<"memory ALU: word form "<<run.clocks[15]<<" clocks, load behind its base "<<run.clocks[11]
             <<", read-modify-write behind its base "<<run.clocks[13]<<", across lines "<<run.clocks[14]<<"\n";
    check(run.clocks[15]>=4 && run.clocks[13]>=run.clocks[11]+1 && run.clocks[14]>=3,
          "a read-modify-write ran faster than the Pentium");
    check(exact,"read-modify-write instructions did not take their pinned clocks");
}
// Hold drops the announcement of either transfer of a read-modify-write.
// The handshake then carries the same request, the read with its intent.
void memory_alu_hold(unsigned at, unsigned length) {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,0x66,0xea,0,1,0,0,8,0});
    constexpr unsigned start=0x3000;
    paged_packet_entry(m,start);
    put_code(m,start,{0xbb,0x80,0x70,0,0,0xb9,4,0,0,0,                   // EBX=7080h ECX=4
                      0x83,0x43,0x10,0x05,0xff,0x43,0x14,0x49,0x75,0xf6,0xf4}); // ADD [EBX+10h],5; INC [EBX+14h]; LOOP; HLT
    m.until([&]{return m.cpu.pc==start;});
    for (unsigned clock=0;clock<2000 && !m.cpu.stopped;++clock) {
        m.cpu.hold=clock>=at && clock<at+length;
        m.tick();
    }
    m.cpu.hold=0;
    for (unsigned n=0;n<40;++n) m.tick();
    check(m.cpu.stopped && m.cpu.stop_reason==1 && m.dword(0x7090)==20 && m.dword(0x7094)==4,
          "a held read-modify-write lost or repeated a transfer");
}
// An interrupt finds a boundary in a loop of read-modify-writes, wherever
// in the loop it arrives, and each one before it wrote once. Paged, the
// read and store are announced.
void irq_memory_alu_stream(bool paged, unsigned delay) {
    Guest m({0xfb,0x90,0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    const unsigned loop=paged ? 0x3000 : 0x10b;
    if (paged) paged_packet_entry(m,loop);
    else {
        m.put(0x200,{23,0,0,3,0,0});
        m.put(0x308,{0xff,0xff,0,0,0,0x9a,0xcf,0,0xff,0xff,0,0,0,0x92,0xcf,0});
        m.put(0x100,{0xb8,16,0,0,0,0x8e,0xd8,0x8e,0xc0,0x8e,0xd0});
    }
    const uint8_t counter=paged ? 0x70 : 0x20;
    m.put(loop,{0x83,0x05,0,counter,0,0,0x01,0x43,0xeb,0xf6}); // ADD dword [counter],1; INC EBX; JMP loop
    m.until([&]{return m.cpu.pc==loop;});
    const unsigned ebx=m.reg(3), count=m.dword(counter<<8);
    unsigned retired=0;
    for (unsigned i=0;i<(paged ? 300 : 96)+delay;i++) {
        m.tick();
        retired+=m.cpu.retire_count;
    }
    check(retired>=8 && !m.cpu.stopped,"memory ALU loop did not run before the request");
    m.cpu.manual_intr=1;
    for (unsigned waited=0; !m.cpu.stopped; ++waited) {
        check(waited<64,"a stream of read-modify-writes starved the interrupt");
        m.tick();
    }
    const unsigned at=m.cpu.pc-loop, incs=m.reg(3)-ebx;
    check(m.cpu.stop_reason==3 && !m.cpu.inta_req && !m.cpu.integer_busy && (at==0 || at==7 || at==8),
          "interrupt did not stop a memory ALU loop at an instruction boundary");
    for (unsigned n=0;n<40;++n) m.tick();
    check(m.dword(counter<<8)-count==incs+(at==7),"an interrupted memory ALU loop lost or repeated a store");
}
// PUSH m takes four clocks alone in U, the Pentium's two and two for its
// store through the engine's registered link, its read having been sent
// from decode: behind another PUSH m, behind a PUSH whose ESP is still in
// flight, and addressed by ESP itself. Directly behind MOV ESP it waits
// for the address until that instruction has left execute, three clocks
// where the Pentium's AGI stall is one. An x87 instruction may come directly before or
// after it. The ESP-addressed operands lie in a line no store of the loop
// has just written.
// A store promised by its early answer is committed on its first clock in
// execute: alone, and as a pair of pushes. One in the packet directly
// behind a committed store waits for its reply, three clocks, as every
// store did before, and the one behind that is committed again.
void store_clocks() {
    constexpr unsigned any=~0u;
    const std::vector<X87Step> body{
        {{0xbc,0,0x78,0,0},any,"MOV ESP,7800h"},
        {{0x40},any,"INC EAX"},
        {{0x89,0x43,0x10},1,"MOV [EBX+10h],EAX"},
        {{0x40},any,"INC EAX"},
        {{0x89,0x43,0x20},3,"MOV [EBX+20h],EAX behind a committed store"},
        {{0x89,0x53,0x30},1,"MOV [EBX+30h],EDX behind a store that waited"},
        {{0x40},any,"INC EAX"},
        {{0x89,0x43,0x14},3,"MOV [EBX+14h],EAX with a second in its line, behind a committed store"},
        {{0x89,0x53,0x18},0,"MOV [EBX+18h],EDX in its line"},
        {{0x40},any,"INC EAX"},
        {{0x50},1,"PUSH EAX with a second"},
        {{0x52},0,"PUSH EDX"},
        {{0x42},any,"INC EDX"},
        {{0xc6,0x43,0x25,0x5a},any,"MOV byte [EBX+25h],5Ah"},
        {{0x8b,0x73,0x24},any,"MOV ESI,[EBX+24h] behind a store into it"},
        {{0x89,0x73,0x34},any,"MOV [EBX+34h],ESI"}};
    const auto run=x87_run(body);
    bool exact=true;
    for (unsigned n=0;n<body.size();++n) if (body[n].clocks!=any && run.clocks[n]!=body[n].clocks) {
        std::cerr<<"store clocks: "<<body[n].name<<" took "<<run.clocks[n]<<", expected "<<body[n].clocks<<"\n";
        exact=false;
    }
    std::cerr<<"store: alone "<<run.clocks[2]<<" clocks, behind a committed store "<<run.clocks[4]<<", a pair behind one "<<run.clocks[7]
             <<", a push pair "<<run.clocks[10]<<", a load behind a store into its dword "<<run.clocks[14]<<"\n";
    check(run.stored[0]==run.eax-3 && run.stored[4]==run.eax-2 && run.stored[1]==run.eax-1 && run.stored[2]==run.stored[8] &&
          run.stored[5]==0x5a00 && run.stored[9]==0x5a00,"store loop stored the wrong values");
    check(exact,"stores did not take their pinned clocks");
}

// A store that faults in the fast engine among other transfers: to a
// read-only page as a store, a read-modify-write, the first of two in one
// line or a byte. The fault is taken with everything older done and nothing
// younger begun, with the write's error code and its address in CR2, and
// the instruction then runs once. A store to a page not yet written (kinds
// 4 and 5) sets its dirty bit and no other.
void paged_store_page_fault(unsigned kind, unsigned pad) {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,0x66,0xea,0,1,0,0,8,0});
    m.put(0x200,{23,0,0,5,0,0});
    m.put(0x508,{0xff,0xff,0,0,0,0x9a,0xcf,0,0xff,0xff,0,0,0,0x92,0xcf,0});
    m.put(0x210,{0xff,0x07,0,6,0,0});
    m.put(0x670,{0,4,8,0,0,0x8e,0,0});
    m.put(0x100,{0xb8,16,0,0,0,0x8e,0xd8,0x8e,0xc0,0x8e,0xd0,
                 0xbc,0,0x70,0,0,0x0f,0x01,0x1d,0x10,0x02,0,0,
                 0xb8,0,0x90,0,0,0x0f,0x22,0xd8,       // MOV CR3,9000h
                 0xb8,0x11,0,0x01,0xe0,0x0f,0x22,0xc0, // MOV CR0,PG|WP|PE
                 0xbb,0x78,0x56,0x34,0x12});
    m.put_dword(0x9000,0xa003);
    for (unsigned page : {0u,3u,6u,7u,0xau,0xbu,0xcu}) m.put_dword(0xa000+page*4,(page<<12)|3);
    m.put_dword(0xa020,0x8001);                          // linear 8000h: present, read-only
    m.put(0x400,{0x0f,0x20,0xd6,0x5d,                    // MOV ESI,CR2; POP EBP (the error code)
                 0xff,0x05,0x00,0x6f,0,0,                // INC dword [6F00h]
                 0xc7,0x05,0x20,0xa0,0,0,0x03,0x80,0,0,  // make 8000h writable
                 0x50,0x0f,0x20,0xd8,0x0f,0x22,0xd8,0x58,0xcf}); // PUSH EAX; reload CR3; POP EAX; IRETD
    std::vector<uint8_t> code={0xbf,0,0x71,0,0,0xb9,0x33,0,0,0,0xba,0,0,0,0, // EDI=7100h ECX=33h EDX=0
                               0x8b,0x1f};                                   // MOV EBX,[EDI]
    for (unsigned n=0;n<pad;++n) code.push_back(0x90);
    code.insert(code.end(),{0x89,0x4f,0x04,0x42});       // MOV [EDI+4],ECX; INC EDX
    const unsigned at=0x12c+code.size();
    const unsigned target=kind<4 ? 0x8010 : 0xb010;
    const uint8_t page=target>>8;
    switch (kind) {
        case 0: case 4: code.insert(code.end(),{0x89,0x0d,0x10,page,0,0}); break;                    // MOV [target],ECX
        case 1: case 5: code.insert(code.end(),{0x01,0x0d,0x10,page,0,0}); break;                    // ADD [target],ECX
        case 2: code.insert(code.end(),{0x89,0x0d,0x10,page,0,0,0x89,0x0d,0x18,page,0,0}); break;    // and [target+8]
        default: code.insert(code.end(),{0xc6,0x05,0x10,page,0,0,0x5a});                             // MOV byte [target],5Ah
    }
    code.insert(code.end(),{0x42,                        // INC EDX
                            0x89,0x57,0x08,              // MOV [EDI+8],EDX
                            0x89,0x0d,0x20,0xc0,0,0,     // MOV [C020h],ECX
                            0x8b,0x5f,0x08,              // MOV EBX,[EDI+8]
                            0x01,0x4f,0x0c,              // ADD [EDI+12],ECX
                            0xf4});
    put_code(m,0x12c,code);
    m.put_dword(0x7108,0x88888888); m.put_dword(0x710c,0x1000); m.put_dword(target,0x100); m.put_dword(target+8,0x200);
    const bool faults=kind<4;
    bool entered=false;
    for (unsigned clock=0;clock<3000 && !m.cpu.stopped;++clock) {
        m.tick();
        if (!entered && m.cpu.pc==0x400) {
            entered=true;
            check(faults && m.cpu.last_vector==14 && m.cpu.cr2==target && m.dword(0x7000-16)==3 &&
                  m.dword(0x7000-12)==at && m.reg(2)==1 && m.dword(0x7104)==0x33 && m.dword(0x7108)==0x88888888 &&
                  m.dword(0x710c)==0x1000 && m.dword(target)==0x100 && m.dword(target+8)==0x200 &&
                  m.dword(0xc020)==0 && m.dword(0xa030)==0xc003 && m.dword(0xa020)==0x8001,
                  "a store's page fault was not precise");
        }
    }
    for (unsigned n=0;n<40;++n) m.tick();
    const unsigned stored=kind==1 || kind==5 ? 0x133 : kind==3 ? 0x15a : 0x33;
    check(m.cpu.stopped && m.cpu.stop_reason==1 && m.cpu.pc==0x12c+code.size()-1 && entered==faults &&
          m.dword(0x6f00)==unsigned(faults) && m.reg(2)==2 && m.reg(3)==2 && m.dword(0x7104)==0x33 &&
          m.dword(0x7108)==2 && m.dword(0x710c)==0x1033 && m.dword(target)==stored &&
          m.dword(target+8)==(kind==2 ? 0x33u : 0x200u) && m.dword(0xc020)==0x33 && m.dword(0xa030)==0xc063 &&
          (faults ? m.reg(6)==target && m.reg(5)==3 && m.dword(0xa020)==0x8063 :
                    m.dword(0xa02c)==0xb063 && m.dword(0xa020)==0x8001),
          "a store among other transfers faulted, or wrote a page, incorrectly");
}

// A stream of stores of every kind the fast engine issues, with the bus
// held (kind 0), a DMA byte written (1) or read (2) beside it, or the loop
// laid across the start of a code page not yet walked (3), on each clock
// in turn. Every store lands once and in order.
void paged_store_stream_disturbed(unsigned kind, unsigned at, unsigned length) {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,0x66,0xea,0,1,0,0,8,0});
    constexpr unsigned passes=6;
    const unsigned start=kind==3 ? 0x4000-16-at : 0x3000;
    paged_packet_entry(m,start);
    m.put_dword(0xa010,0x4003);                          // linear 4000h: present, never accessed
    put_code(m,start,{0xbf,0,0x71,0,0,0xbc,0,0x78,0,0,0xb9,passes,0,0,0,0xba,0,0,0,0, // EDI=7100h ESP=7800h ECX EDX=0
                      0x42,                              // INC EDX
                      0x89,0x17,0x89,0x57,0x40,          // MOV [EDI],EDX; MOV [EDI+40h],EDX
                      0x52,0x52,                         // PUSH EDX; PUSH EDX
                      0x01,0x57,0x08,                    // ADD [EDI+8],EDX
                      0x8b,0x1f,0x03,0x5f,0x08,          // MOV EBX,[EDI]; ADD EBX,[EDI+8]
                      0x89,0x5f,0x0c,                    // MOV [EDI+0Ch],EBX
                      0x5e,0x5e,                         // POP ESI; POP ESI
                      0x01,0x77,0x44,                    // ADD [EDI+44h],ESI
                      0x89,0x57,0x10,0x89,0x5f,0x18,     // MOV [EDI+10h],EDX; MOV [EDI+18h],EBX
                      0xff,0x77,0x0c,0x8f,0x47,0x48,     // PUSH dword [EDI+0Ch]; POP dword [EDI+48h]
                      0x49,0x75,0xd9,0xf4});             // DEC ECX; JNZ loop; HLT
    m.put_dword(0x7124,0xa5c3e1f0);
    m.until([&]{return m.cpu.pc==start;});
    bool asked=false, answered=false;
    for (unsigned clock=0;clock<3000 && !m.cpu.stopped;++clock) {
        if (kind==0) m.cpu.hold=clock>=at && clock<at+length;
        else if (kind<3 && clock==at) {
            m.cpu.dma_addr=kind==1 ? 0x7121 : 0x7125; m.cpu.dma_write=kind==1; m.cpu.dma_wdata=0x77;
            m.cpu.dma_valid=1; asked=true;
        }
        m.tick();
        if (asked && m.dma_accepted) {
            m.cpu.dma_valid=0; asked=false; answered=true;
            check(kind==1 || m.dma_data==0xe1,"DMA beside a store stream read the wrong byte");
        }
    }
    m.cpu.hold=0;
    for (unsigned n=0;n<40;++n) m.tick();
    unsigned d0=0,d8=0,dc=0,d44=0,d10=0,d18=0;
    for (unsigned edx=1;edx<=passes;++edx) { d0=edx; d8+=edx; dc=d0+d8; d44+=edx; d10=edx; d18=dc; }
    check(m.cpu.stopped && m.cpu.stop_reason==1 && (kind==0 || kind==3 || answered) &&
          m.dword(0x7100)==d0 && m.dword(0x7140)==d0 && m.dword(0x7108)==d8 && m.dword(0x710c)==dc &&
          m.dword(0x7144)==d44 && m.dword(0x7110)==d10 && m.dword(0x7118)==d18 && m.dword(0x7148)==dc &&
          m.dword(0x77fc)==dc && m.dword(0x77f8)==passes && m.reg(4)==0x7800 &&
          m.dword(0x7120)==(kind==1 ? 0x7700u : 0u),
          "a disturbed store stream lost, repeated or reordered a store");
}
// A stream of stores to pages already written, most of them committed with
// no reply, with a store on the wrong path of a branch that alternates, and
// one event at each clock: an interrupt (kind 0), which must find every
// committed store taken and none lost with the packets it drops, or the
// address line gate masked for length clocks (kind 1), which flushes the
// translations the stores were promised.
void paged_store_stream_events(unsigned kind, unsigned at, unsigned length) {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,0x66,0xea,0,1,0,0,8,0});
    constexpr unsigned start=0x3000, passes=12;
    string_entry(m,start);
    put_code(m,start,{0xbf,0,0x71,0,0,0xb9,passes,0,0,0,0x31,0xd2,0x31,0xdb,0xfb, // EDI=7100h ECX; EDX=EBX=0; STI
                      0x42,0x89,0x17,0x89,0x57,0x40,     // INC EDX; MOV [EDI],EDX; MOV [EDI+40h],EDX
                      0x01,0x57,0x08,                    // ADD [EDI+8],EDX
                      0xf6,0xc2,0x01,0x75,0x03,          // TEST DL,1; JNZ over
                      0x89,0x57,0x30,                    // MOV [EDI+30h],EDX
                      0x52,0x8f,0x47,0x48,               // PUSH EDX; POP dword [EDI+48h]
                      0x01,0x57,0x44,                    // ADD [EDI+44h],EDX
                      0x49,0x75,0xe5,0xf4});             // DEC ECX; JNZ loop; HLT
    m.until([&]{return m.cpu.pc==start;});
    m.free_bus=true;
    bool taken=false;
    for (unsigned clock=0;clock<3000 && !m.cpu.stopped;++clock) {
        if (kind==1) m.cpu.manual_a20m=clock>=at && clock<at+length;
        else if (clock>=at && !taken) {
            m.cpu.manual_intr=1;
            if (m.cpu.inta_req) {
                m.cpu.manual_intr=0;
                for (unsigned i=0;i<length;++i) m.tick();
                m.cpu.manual_ack=1; m.tick(); m.tick(); m.cpu.manual_ack=0;
                taken=true;
            }
        }
        m.tick();
    }
    m.cpu.manual_a20m=0; m.cpu.manual_intr=0;
    for (unsigned n=0;n<40;++n) m.tick();
    const unsigned sum=passes*(passes+1)/2;
    check(m.cpu.stopped && m.cpu.stop_reason==1 && m.reg(3)==unsigned(taken) && m.reg(4)==0x7000 &&
          m.dword(0x7100)==passes && m.dword(0x7140)==passes && m.dword(0x7108)==sum && m.dword(0x7130)==passes &&
          m.dword(0x7148)==passes && m.dword(0x7144)==sum && m.dword(0x6ffc)==passes,
          kind ? "a store stream lost or repeated a store around a change of the address line gate" :
                 "a store stream lost or repeated a store around an interrupt");
}
void push_memory_clocks() {
    constexpr unsigned any=~0u;
    const std::vector<X87Step> body{
        {{0xbc,0,0x78,0,0},any,"MOV ESP,7800h"},
        {{0xff,0x73,0x04},7,"PUSH dword [EBX+4] behind MOV ESP"},
        {{0xff,0x74,0x24,0x24},4,"PUSH dword [ESP+24h] behind a PUSH m"},
        {{0x50},any,"PUSH EAX"},
        {{0xff,0x74,0x24,0x2c},4,"PUSH dword [ESP+2Ch] behind a PUSH"},
        {{0xd9,0x03},any,"FLD m32"},
        {{0xff,0x33},any,"PUSH dword [EBX] behind an x87 load"},
        {{0xd9,0x5b,0x28},any,"FSTP m32 behind a PUSH m"},
        {{0x5a},any,"POP EDX"}, {{0x89,0x53,0x30},any,"MOV [EBX+30h],EDX"},
        {{0x5a},any,"POP EDX"}, {{0x89,0x53,0x34},any,"MOV [EBX+34h],EDX"},
        {{0xc7,0x05,0x20,0x78,0,0,0x44,0x33,0x22,0x11},any,"MOV dword [7820h],11223344h"}};
    const auto run=x87_run(body);
    bool exact=true;
    for (unsigned n=0;n<body.size();++n) if (body[n].clocks!=any && run.clocks[n]!=body[n].clocks) {
        std::cerr<<"PUSH m clocks: "<<body[n].name<<" took "<<run.clocks[n]<<", expected "<<body[n].clocks<<"\n";
        exact=false;
    }
    std::cerr<<"PUSH m: behind an x87 load "<<run.clocks[6]<<" clocks, FSTP behind it "<<run.clocks[7]<<"\n";
    check(run.stored[8]==float_bits(1.5f) && run.stored[9]==0x11223344 && run.stored[6]==float_bits(1.5f),
          "PUSH m loop pushed the wrong values");
    check(exact,"PUSH m did not take its pinned clocks");
}
// MOVZX/MOVSX, CBW/CDQ, LAHF/SAHF, CLD, TEST and CMP of memory with an
// immediate, SETcc and LEAVE, which the Pentium spends more than a clock
// on, compute the right values here (they may take fewer clocks).
void multiclock_values() {
    constexpr unsigned any=~0u;
    const std::vector<X87Step> body{
        {{0xbc,0,0x78,0,0},any,"MOV ESP,7800h"}, {{0x89,0xc2},any,"MOV EDX,EAX"},
        {{0x0f,0xb6,0x03},any,"MOVZX EAX,byte [EBX]"},
        {{0x0f,0xb7,0xf2},any,"MOVZX ESI,DX"},
        {{0x0f,0xbe,0x7b,0x01},any,"MOVSX EDI,byte [EBX+1]"},
        {{0x98},any,"CWDE"},
        {{0x99},any,"CDQ"},
        {{0x9f},any,"LAHF"},
        {{0x9e},any,"SAHF"},
        {{0xfc},any,"CLD"},
        {{0xf7,0x03,1,0,0,0},any,"TEST dword [EBX],1"},
        {{0x83,0x7b,0x04,0x05},any,"CMP dword [EBX+4],5"},
        {{0x0f,0x94,0xc2},any,"SETZ DL"},
        {{0x55},any,"PUSH EBP"}, {{0x89,0xe5},any,"MOV EBP,ESP"}, {{0x99},any,"CDQ"},
        {{0xc9},any,"LEAVE"},
        {{0x89,0x43,0x24},any,"MOV [EBX+24h],EAX"}, {{0x89,0x73,0x28},any,"MOV [EBX+28h],ESI"},
        {{0x89,0x7b,0x2c},any,"MOV [EBX+2Ch],EDI"}};
    const auto run=x87_run(body);
    // 1.5f is 3fc00000h, so MOVZX and MOVSX read 0; LAHF then puts the
    // flags of DEC ECX (ZF clear, SF clear on the last pass: 02h) in AH.
    check((run.stored[5]&0xffff)==0x0200 && run.stored[7]==0,
          "multi-clock loop computed the wrong values");
}
// Hold over any clock of a loop of multi-clock instructions leaves each
// one's result: MOVZX of memory, TEST and CMP of memory with an immediate,
// CDQ and LEAVE, between stores the next packet announces as the wait ends.
void multiclock_hold(unsigned at, unsigned length) {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,0x66,0xea,0,1,0,0,8,0});
    constexpr unsigned start=0x3000;
    paged_packet_entry(m,start);
    put_code(m,start,{0xbb,0x80,0x70,0,0,0xbc,0,0x78,0,0,0xb9,4,0,0,0,0x31,0xf6,  // EBX=7080h ESP=7800h ECX=4 ESI=0
                      0x0f,0xb6,0x43,0x10,       // MOVZX EAX,byte [EBX+10h]
                      0x01,0xc6,                 // ADD ESI,EAX
                      0xf7,0x43,0x10,1,0,0,0,    // TEST dword [EBX+10h],1
                      0x99,                      // CDQ
                      0x89,0x53,0x14,            // MOV [EBX+14h],EDX
                      0x55,0x89,0xe5,0xc9,       // PUSH EBP / MOV EBP,ESP / LEAVE
                      0x83,0x7b,0x10,0x07,       // CMP dword [EBX+10h],7
                      0xff,0x43,0x10,            // INC dword [EBX+10h]
                      0x49,0x75,0xe1,0xf4});     // DEC ECX / JNZ / HLT
    m.put_dword(0x7090,5);
    m.until([&]{return m.cpu.pc==start;});
    for (unsigned clock=0;clock<2000 && !m.cpu.stopped;++clock) {
        m.cpu.hold=clock>=at && clock<at+length;
        m.tick();
    }
    m.cpu.hold=0;
    for (unsigned n=0;n<40;++n) m.tick();
    check(m.cpu.stopped && m.cpu.stop_reason==1 && m.dword(0x7090)==9 && m.reg(6)==5+6+7+8 &&
          m.reg(4)==0x7800 && m.dword(0x7094)==0,
          "a held multi-clock instruction lost or repeated its result");
}
// An interrupt finds a boundary in a loop of multi-clock instructions.
void irq_multiclock_stream(unsigned delay) {
    Guest m({0xfb,0x90,0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    const unsigned loop=0x3005;
    paged_packet_entry(m,0x3000);
    m.put(0x3000,{0xbc,0,0x78,0,0});                         // MOV ESP,7800h
    m.put(loop,{0x0f,0xb6,0x05,0,0x70,0,0, 0x98, 0x9f, 0x43, 0xeb,0xf4}); // MOVZX EAX,byte [7000h]; CWDE; LAHF; INC EBX; JMP loop
    m.put_dword(0x7000,0x81);
    m.until([&]{return m.cpu.pc==loop;});
    const unsigned ebx=m.reg(3);
    unsigned retired=0;
    for (unsigned i=0;i<300+delay;i++) {
        m.tick();
        retired+=m.cpu.retire_count;
    }
    check(retired>=8 && !m.cpu.stopped,"multi-clock loop did not run before the request");
    m.cpu.manual_intr=1;
    for (unsigned waited=0; !m.cpu.stopped; ++waited) {
        check(waited<64,"a stream of multi-clock instructions starved the interrupt");
        m.tick();
    }
    const unsigned at=m.cpu.pc-loop;
    check(m.cpu.stop_reason==3 && !m.cpu.inta_req && !m.cpu.integer_busy &&
          (at==0 || at==7 || at==8 || at==9 || at==10) && m.reg(3)-ebx>=1 &&
          (at==0 || (m.reg(0)&0xff)==0x81) && (at<9 || (m.reg(0)&0xff00)!=0x8100),
          "interrupt did not stop a multi-clock loop at an instruction boundary");
}
// Two MOV stores pair when V stores an aligned dword in U's sixteen-byte
// line and U's bytes lie in another dword of it (PENTOPT 10.2): not in one
// dword, not across lines, not a misaligned V.
void store_pair_clocks() {
    constexpr unsigned any=~0u, alone=~1u;
    const std::vector<X87Step> body{
        {{0xba,0x11,0x11,0x11,0x11},any,"MOV EDX,11111111h"}, {{0xbe,0x22,0x22,0x22,0x22},any,"MOV ESI,22222222h"},
        {{0x89,0x53,0x10},any,"MOV [EBX+10h],EDX"}, {{0x89,0x73,0x14},0,"MOV [EBX+14h],ESI paired in its line"},
        {{0x89,0x73,0x1c},any,"MOV [EBX+1Ch],ESI"}, {{0x89,0x53,0x20},alone,"MOV [EBX+20h],EDX in the next line"},
        {{0x89,0x73,0x24},0,"MOV [EBX+24h],ESI paired behind it"},
        {{0x88,0x53,0x28},any,"MOV [EBX+28h],DL"}, {{0x89,0x73,0x28},alone,"MOV [EBX+28h],ESI in the same dword"},
        {{0x89,0x53,0x2c},0,"MOV [EBX+2Ch],EDX paired behind it"},
        {{0x88,0x53,0x30},any,"MOV [EBX+30h],DL"}, {{0x89,0x73,0x36},alone,"MOV [EBX+36h],ESI misaligned"},
        {{0x90},any,"NOP"}};
    const auto run=x87_run(body);
    bool exact=true;
    for (unsigned n=0;n<body.size();++n)
        if ((body[n].clocks==alone && run.clocks[n]==0) || (body[n].clocks!=any && body[n].clocks!=alone && run.clocks[n]!=body[n].clocks)) {
            std::cerr<<"store pair clocks: "<<body[n].name<<" took "<<run.clocks[n]<<"\n";
            exact=false;
        }
    check(run.stored[0]==0x11111111 && run.stored[1]==0x22222222 && run.stored[3]==0x22222222 &&
          run.stored[4]==0x11111111 && run.stored[5]==0x22222222 && run.stored[6]==0x22222222 &&
          run.stored[7]==0x11111111 && run.stored[8]==0x11 && run.stored[9]==0x22220000,
          "paired stores wrote the wrong values");
    check(exact,"MOV stores did not pair as the Pentium's do");
}
// A MOV of an immediate with a displacement pairs as U's store, and each
// half stores its own value; in V it may run alone.
void store_pair_immediates() {
    constexpr unsigned any=~0u;
    const std::vector<X87Step> body{
        {{0xba,0x11,0x11,0x11,0x11},any,"MOV EDX,11111111h"}, {{0xbe,0x22,0x22,0x22,0x22},any,"MOV ESI,22222222h"},
        {{0xc6,0x43,0x2c,0x55},any,"MOV byte [EBX+2Ch],55h"}, {{0x89,0x73,0x28},0,"MOV [EBX+28h],ESI paired"},
        {{0xc7,0x43,0x30,0x33,0x33,0x33,0x33},any,"MOV dword [EBX+30h],33333333h"},
        {{0x89,0x73,0x34},0,"MOV [EBX+34h],ESI paired"},
        {{0x89,0x53,0x38},any,"MOV [EBX+38h],EDX"},
        {{0xc7,0x43,0x3c,0x44,0x44,0x44,0x44},any,"MOV dword [EBX+3Ch],44444444h"},
        {{0x90},any,"NOP"}};
    const auto run=x87_run(body);
    bool exact=true;
    for (unsigned n=0;n<body.size();++n) if (body[n].clocks!=any && run.clocks[n]!=body[n].clocks) {
        std::cerr<<"immediate store pair: "<<body[n].name<<" took "<<run.clocks[n]<<"\n";
        exact=false;
    }
    check(run.stored[6]==0x22222222 && (run.stored[7]&0xff)==0x55 && run.stored[8]==0x33333333 &&
          run.stored[9]==0x22222222 && run.stored[10]==0x11111111 && run.stored[11]==0x44444444,
          "paired immediate stores wrote the wrong values");
    check(exact,"MOV stores of immediates with a displacement did not pair");
}
// Hold at any clock of a loop of paired stores loses or repeats nothing.
void store_pair_hold(unsigned at, unsigned length) {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,0x66,0xea,0,1,0,0,8,0});
    constexpr unsigned start=0x3000;
    paged_packet_entry(m,start);
    put_code(m,start,{0xbb,0x80,0x70,0,0,0xb9,6,0,0,0,0x31,0xd2,      // EBX=7080h ECX=6 EDX=0
                      0x42,0x89,0xd6,0x81,0xc6,0,1,0,0,              // INC EDX / MOV ESI,EDX / ADD ESI,100h
                      0x89,0x53,0x10,0x89,0x73,0x14,                 // MOV [EBX+10h],EDX / MOV [EBX+14h],ESI
                      0x01,0x53,0x18,                                // ADD [EBX+18h],EDX
                      0x49,0x75,0xeb,0xf4});                         // DEC ECX / JNZ / HLT
    m.until([&]{return m.cpu.pc==start;});
    for (unsigned clock=0;clock<2000 && !m.cpu.stopped;++clock) {
        m.cpu.hold=clock>=at && clock<at+length;
        m.tick();
    }
    m.cpu.hold=0;
    for (unsigned n=0;n<40;++n) m.tick();
    check(m.cpu.stopped && m.cpu.stop_reason==1 && m.dword(0x7090)==6 && m.dword(0x7094)==0x106 &&
          m.dword(0x7098)==21,"a held pair of stores lost or repeated its result");
}
// An interrupt stops a loop of paired stores at a boundary, with memory
// matching the instructions retired.
void irq_store_pair_stream(unsigned delay) {
    Guest m({0xfb,0x90,0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    const unsigned loop=0x3005;
    paged_packet_entry(m,0x3000);
    m.put(0x3000,{0xbb,0x80,0x70,0,0});                                    // MOV EBX,7080h
    m.put(loop,{0x42,0x89,0xd6,0x89,0x53,0x10,0x89,0x73,0x14,0xeb,0xf5});    // INC EDX; MOV ESI,EDX; two stores; JMP loop
    m.until([&]{return m.cpu.pc==loop;});
    unsigned retired=0;
    for (unsigned i=0;i<300+delay;i++) { m.tick(); retired+=m.cpu.retire_count; }
    check(retired>=8 && !m.cpu.stopped,"store pair loop did not run before the request");
    m.cpu.manual_intr=1;
    for (unsigned waited=0; !m.cpu.stopped; ++waited) {
        check(waited<64,"a stream of paired stores starved the interrupt");
        m.tick();
    }
    for (unsigned n=0;n<40;++n) m.tick();
    const unsigned at=m.cpu.pc-loop, edx=m.reg(2), esi=m.reg(6);
    const bool stored_u=at==0 || at==6 || at==9, stored_v=at==0 || at==9;
    check(m.cpu.stop_reason==3 && (at==0 || at==1 || at==3 || at==6 || at==9) &&
          esi==(at==1 ? edx-1 : edx) &&
          m.dword(0x7090)==(stored_u ? edx : edx-1) && m.dword(0x7094)==(stored_v ? esi : edx-1),
          "interrupt did not stop a store pair loop at a boundary");
}
// Hold drops the announcement of either transfer of a PUSH m. The
// handshake then carries the same request.
void push_memory_hold(unsigned at, unsigned length) {
    Guest m({0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,0x66,0xea,0,1,0,0,8,0});
    constexpr unsigned start=0x3000;
    paged_packet_entry(m,start);
    put_code(m,start,{0xbb,0x80,0x70,0,0,0xbc,0,0x78,0,0,0xb9,4,0,0,0,0x31,0xf6,  // EBX=7080h ESP=7800h ECX=4 ESI=0
                      0xff,0x43,0x10,0xff,0x73,0x10,0x5a,0x01,0xd6,0x49,0x75,0xf4,0xf4}); // INC [EBX+10h]; PUSH [EBX+10h]; POP EDX; ADD ESI,EDX; DEC ECX; JNZ; HLT
    m.until([&]{return m.cpu.pc==start;});
    for (unsigned clock=0;clock<2000 && !m.cpu.stopped;++clock) {
        m.cpu.hold=clock>=at && clock<at+length;
        m.tick();
    }
    m.cpu.hold=0;
    for (unsigned n=0;n<40;++n) m.tick();
    check(m.cpu.stopped && m.cpu.stop_reason==1 && m.dword(0x7090)==4 && m.reg(6)==10 && m.reg(4)==0x7800,
          "a held PUSH m lost or repeated a transfer");
}
// An interrupt finds a boundary in a loop of PUSH m and POP, wherever in
// the loop it arrives, and each PUSH m before it stored once.
void irq_push_memory_stream(bool paged, unsigned delay) {
    Guest m({0xfb,0x90,0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
             0x66,0xea,0,1,0,0,8,0});
    const unsigned loop=paged ? 0x3005 : 0x110;
    if (paged) {
        paged_packet_entry(m,0x3000);
        m.put(0x3000,{0xbc,0,0x78,0,0});                         // MOV ESP,7800h
    } else {
        m.put(0x200,{23,0,0,3,0,0});
        m.put(0x308,{0xff,0xff,0,0,0,0x9a,0xcf,0,0xff,0xff,0,0,0,0x92,0xcf,0});
        m.put(0x100,{0xb8,16,0,0,0,0x8e,0xd8,0x8e,0xc0,0x8e,0xd0,0xbc,0,0x60,0,0}); // ... MOV ESP,6000h
    }
    const uint8_t counter=paged ? 0x70 : 0x20;
    m.put(loop,{0xff,0x35,0,counter,0,0,0x58,0x43,0xeb,0xf6}); // PUSH dword [counter]; POP EAX; INC EBX; JMP loop
    m.put_dword(counter<<8,0x13572468);
    m.until([&]{return m.cpu.pc==loop;});
    const unsigned ebx=m.reg(3), top=m.reg(4);
    unsigned retired=0;
    for (unsigned i=0;i<(paged ? 300 : 96)+delay;i++) {
        m.tick();
        retired+=m.cpu.retire_count;
    }
    check(retired>=8 && !m.cpu.stopped,"PUSH m loop did not run before the request");
    m.cpu.manual_intr=1;
    for (unsigned waited=0; !m.cpu.stopped; ++waited) {
        check(waited<64,"a stream of PUSH m starved the interrupt");
        m.tick();
    }
    const unsigned at=m.cpu.pc-loop;
    check(m.cpu.stop_reason==3 && !m.cpu.inta_req && !m.cpu.integer_busy && (at==0 || at==6 || at==7 || at==8),
          "interrupt did not stop a PUSH m loop at an instruction boundary");
    check(m.reg(4)==top-(at==6 ? 4 : 0) && m.dword(top-4)==0x13572468 && m.reg(3)-ebx>=1 &&
          (at==0 || at==8 || m.reg(0)==0x13572468 || at==6),
          "an interrupted PUSH m loop lost or repeated a transfer");
}
// Clocks per instruction: a warm 16-pass loop of eight copies, less the empty loop.
int main() {
    try {
        pic_timer(); exchange_dma(false); exchange_dma(true);
        shadow({0xbc,0,0x70,0xfb,0x90,0xfb,0x43,0x90},6,6); // repeated STI with IF set
        shadow({0xbc,0,0x70,0xfb,0x90,0x8e,0xd0,0x43,0x90},7,8); // MOV SS
        shadow({0xbc,0,0x70,0xfb,0x90,0x16,0x17,0x43,0x90},7,8); // POP SS
        shadow({0xbc,0,0x70,0xfb,0x90,0x8e,0xd0,0x8e,0xd0,0x43},7,9); // two SS loads
        held_access(false); held_access(true);
        reset_request(); stopped_irq(); mmio_fetch_irq(); flat_irq(); flat_irq_stream(false); flat_irq_stream(true); flat_system_reentry(0); flat_system_reentry(14);
        flat_packet_dma_write();
        for (bool split : {false,true}) {
            paged_packet_branch(false,split); paged_packet_branch(true,split);
            paged_packet_alias_write(split);
        }
        paged_packet_store_then_load();
        paged_packet_buffered_and_combined_stores();
        paged_packet_stores_beside_refill();
        paged_packet_load_behind_buffered_store();
        paged_packet_load_beside_buffered_store(false);
        paged_packet_load_beside_buffered_store(true);
        paged_packet_patch_behind_held_store();
        paged_packet_reset_drains_buffer();
        paged_packet_patch_streaming_group();
        for (bool paged : {false,true}) for (unsigned kind=0;kind<3+paged;++kind) packet_patch_own_pair(paged,kind);
        paged_packet_dma_behind_buffered_store(false); paged_packet_dma_behind_buffered_store(true);
        std::cout<<"PASS PCP5 write buffer: two stores, refills and loads behind them, code patches\n";
        paged_packet_load_chain();
        paged_packet_push_pairs();
        paged_packet_redirect_crossing();
        paged_target_stores();
        paged_load_behind_branch();
        paged_scalar_excursion();
        for (unsigned at=0;at<40;++at) dma_into_resume_head(at);
        for (unsigned distance=1;distance<40;++distance) paged_resume_near_code_limit(distance);
        for (unsigned distance=0;distance<4;++distance) paged_resume_across_code_limit(distance);
        for (unsigned pad=0;pad<16;++pad) paged_resume_after_flush(pad);
        for (unsigned pad=0;pad<20;++pad) for (bool alias : {false,true}) paged_store_into_scalar(pad,alias);
        for (unsigned pad=0;pad<4;++pad) paged_scalar_behind_memory(pad);
        for (unsigned pad=0;pad<20;++pad) for (bool alias : {false,true}) for (bool rmw : {false,true})
            paged_memory_alu_order(pad,alias,rmw);
        for (unsigned pad=0;pad<20;++pad) for (bool alias : {false,true}) for (bool rmw : {false,true})
            for (unsigned gap : {0u,3u,9u,14u,20u,30u,40u}) {
                paged_memory_alu_order(pad,alias,rmw,true,gap);
                if (!alias) paged_memory_alu_order(pad,false,rmw,true,gap,true);
            }
        for (unsigned pad : {0u,3u,7u}) for (bool alias : {false,true}) for (bool rmw : {false,true})
            for (unsigned gap : {0u,9u,20u}) for (unsigned at=0;at<40;++at)
                paged_memory_alu_order(pad,alias,rmw,true,gap,false,at);
        for (unsigned pad=0;pad<20;++pad) for (bool alias : {false,true}) paged_scalar_store_ahead(pad,alias);
        paged_load_pair_behind_branch();
        for (unsigned pad=0;pad<4;++pad) paged_load_behind_mispredict(pad);
        for (unsigned pad=0;pad<4;++pad) for (unsigned kind=0;kind<5;++kind) paged_pair_behind_mispredict(pad,kind);
        for (unsigned pad=0;pad<8;++pad) for (unsigned kind=0;kind<4;++kind) paged_transfers_behind_fault(pad,kind);
        for (unsigned pad=0;pad<8;++pad) for (bool absent : {false,true}) paged_stores_behind_mispredict(pad,absent);
        for (unsigned pad=0;pad<4;++pad) for (bool resident : {false,true}) for (bool paged : {true,false})
            paged_store_then_load_stream(pad,resident,paged);
        for (unsigned pad=0;pad<6;++pad) for (unsigned kind=0;kind<3;++kind) for (bool paged : {true,false})
            paged_store_then_delayed_load(pad,kind,paged);
        for (unsigned wait=0;wait<32;++wait) paged_irq_stream(wait);
        paged_straddling_transfers();
        paged_packet_line_crossing();
    for (unsigned entry=0;entry<16;++entry) paged_packet_held_other_page(entry);
        warm_loop_clocks();
        for (unsigned bytes=1;bytes<5;++bytes) x87_commit_before_page_end(bytes);
        for (unsigned seed=1;seed<=60;++seed) fetch_random(seed);
        x87_instruction_clocks();
        x87_store_forwarding();
        int_store_before_dma_read();
        x87_store_before_dma_read();
        for (unsigned order=0;order<4;++order) for (bool dma : {false,true}) x87_store_port_io(order,dma);
        for (bool dma : {false,true}) for (unsigned delay=0;delay<40;++delay) irq_x87_store_stream(dma,delay);
        for (unsigned kind=0;kind<3;++kind) for (unsigned at=0;at<160;++at) for (unsigned length : {1u,3u,9u}) x87_fistp_load_disturbed(kind,at,length);
        for (unsigned line=0;line<4;++line) for (unsigned at=0;at<200;++at) for (unsigned length : {1u,2u,3u}) x87_store_aliased_hold(line,at,length);
        x87_store_retries_after_translation_miss();
        for (bool sib : {false,true}) for (bool read_only : {false,true}) for (bool queued : {false,true})
            x87_straddling_store_page_fault(sib,read_only,queued);
        x87_fxch_pairs_unmasked();
        x87_fxch_pair_status();
        memory_alu_clocks();
        for (unsigned at=0;at<40;++at) for (unsigned length : {1u,2u,3u}) memory_alu_hold(at,length);
        for (bool paged : {false,true}) for (unsigned delay=0;delay<12;++delay) irq_memory_alu_stream(paged,delay);
        push_memory_clocks();
        store_clocks();
        for (unsigned kind=0;kind<6;++kind) for (unsigned pad=0;pad<6;++pad) paged_store_page_fault(kind,pad);
        for (unsigned at=0;at<160;++at) for (unsigned length : {1u,2u,5u}) paged_store_stream_disturbed(0,at,length);
        for (unsigned kind=1;kind<3;++kind) for (unsigned at=0;at<160;++at) paged_store_stream_disturbed(kind,at,0);
        for (unsigned at=0;at<56;++at) paged_store_stream_disturbed(3,at,0);
        for (unsigned at=0;at<150;++at) for (unsigned length : {1u,4u}) paged_store_stream_events(0,at,length);
        for (unsigned at=0;at<150;++at) for (unsigned length : {1u,2u,5u}) paged_store_stream_events(1,at,length);
        store_pair_clocks();
        store_pair_immediates();
        for (unsigned at=0;at<60;++at) for (unsigned length : {1u,2u,3u}) store_pair_hold(at,length);
        for (unsigned delay=0;delay<16;++delay) irq_store_pair_stream(delay);
        multiclock_values();
        for (unsigned at=0;at<60;++at) for (unsigned length : {1u,2u,3u}) multiclock_hold(at,length);
        for (unsigned delay=0;delay<16;++delay) irq_multiclock_stream(delay);
        for (unsigned at=0;at<40;++at) for (unsigned length : {1u,2u,3u}) push_memory_hold(at,length);
        for (bool paged : {false,true}) for (unsigned delay=0;delay<12;++delay) irq_push_memory_stream(paged,delay);
        x87_operand_lines();
        x87_queued_stack();
        x87_queued_kinds();
        x87_denormal_operand(false); x87_denormal_operand(true);
        for (unsigned delay=0;delay<12;++delay) x87_queued_interrupt(delay);
        x87_queued_fault(false); x87_queued_fault(true);
        paged_packet_load_beside_store();
        paged_packet_split_load_behind_store();
        paged_packet_patch_branch_target(false); paged_packet_patch_branch_target(true);
        paged_packet_patch_crossing_target();
        paged_packet_patch_line_after_next();
        string_move_throughput();
        string_move_alignments();
        for (int apart : {-8,0,4,8,12,16,24,32,100,120,124,128,136}) string_move_alias(apart);
        for (auto kind : {StringMove::Empty, StringMove::OverlapDword, StringMove::OverlapByte, StringMove::Long,
                          StringMove::Backward, StringMove::OtherSegment, StringMove::AfterSti}) string_move(kind);
        string_move_interrupt();
        for (bool split : {false,true}) for (unsigned lead : {0u,14u,15u,40u}) { string_move_fault(true,split,lead); string_move_fault(false,split,lead); }
        for (int apart : {4,8,12,16,20,24,32}) string_move_vga_end(apart);
        for (unsigned busy : {0u,1u,2u,3u,5u,40u}) {
            string_move_vga(0xa0040,48,busy);
            string_move_vga(0xa0fd8,70,busy);
            string_move_vga(0xa0fd4,7,busy);
        }
        string_move_vga(0xa0040,7,400);
        for (bool video : {false,true}) {
            for (unsigned period=4;period<24;++period) string_move_beside(video,period,0,true);
            for (unsigned period : {5u,7u,11u,16u,23u})
                for (unsigned length : {1u,2u,3u}) string_move_beside(video,period,length,false);
        }
        string_move_over_code(false); string_move_over_code(true);
        string_move_page_table();
        for (unsigned nops : {0u,1u,2u,4u,8u}) string_move_vga_read(nops);
        for (unsigned seed=1;seed<=60;++seed) string_move_random(seed);
        paged_packet_branch_page_end(false); paged_packet_branch_page_end(true);
        scalar_same_linear_mode_switch();
        scalar_source_refresh();
        real_mode_lmsw_commit(); paging_control_commit();
        protected_gate(false); protected_gate(true); protected_gate(false,false); protected_gate(true,false);
        protected_port_io(); protected_string_side_exit(); protected_memory_stack_side_exit();
        protected_debug_registers(); protected_bit_register_side_exit(); protected_bit_memory_side_exit();
        protected_shift_side_exit(); protected_word_call_side_exit();
        for (auto form : {ScalarRelative::ShortJcc, ScalarRelative::Loop, ScalarRelative::LoopLimit,
                          ScalarRelative::NearJcc, ScalarRelative::NearJccLimit, ScalarRelative::NearJccNotTaken,
                          ScalarRelative::NearExactEnd, ScalarRelative::NearCrossEnd, ScalarRelative::NearWord,
                          ScalarRelative::WordCall, ScalarRelative::WideJump}) scalar_relative_widths(form);
        protected_multiply_side_exit(); protected_double_shift_side_exit();
        protected_memory_divide_side_exit(); protected_far_transfer_side_exit();
        for (auto form : {ImmediateFarCall::Callback, ImmediateFarCall::Word, ImmediateFarCall::FastWide,
                          ImmediateFarCall::FastWord, ImmediateFarCall::NotPresent, ImmediateFarCall::TargetLimit,
                          ImmediateFarCall::SplitFetch, ImmediateFarCall::StackLimit,
                          ImmediateFarCall::StackPage, ImmediateFarCall::SystemGate}) protected_immediate_far_call(form);
        protected_segment_stack_side_exit();
        level_through_iret(); stack_flags();
        protected_x87_unavailable(false); protected_x87_unavailable(true);
        for (auto scenario : {BoundedX87::Normal, BoundedX87::DataLimit, BoundedX87::StackLimit,
                              BoundedX87::DmaIrq, BoundedX87::UnavailableBeforeLimit,
                              BoundedX87::IrqBeforePrefix, BoundedX87::IrqBeforeStatus}) bounded_x87(scenario);
        protected_x87_numeric_error(false); protected_x87_numeric_error(true);
        protected_task_jump(false); protected_task_jump(true); protected_task_jump(false,true);
        protected_segment_base(false);
        protected_segment_base(true);
        protected_segment_override();
        protected_memory_alu();
        protected_ea_range_before_page_walk(false); protected_ea_range_before_page_walk(true);
        protected_lods_irq_epilogue();
        for (auto form : {LodsCase::Wrap, LodsCase::SplitPage, LodsCase::SegmentLimit, LodsCase::StackLimit})
            protected_lods_restart_and_wrap(form);
        for (auto access : {PagedAccess::Data, PagedAccess::SplitStore, PagedAccess::SplitEnvironment,
                            PagedAccess::SplitInteger, PagedAccess::Fetch, PagedAccess::SplitFetch, PagedAccess::SplitLoop,
                            PagedAccess::SplitScalarBts, PagedAccess::SplitScalarBtsSib,
                            PagedAccess::SplitFpPrefix, PagedAccess::SplitFpSib,
                            PagedAccess::MemoryAlu, PagedAccess::ReadOnlyMemoryAlu, PagedAccess::SplitMemoryAlu,
                            PagedAccess::PushMemory})
            protected_page_fault(access);
        protected_page_fault(PagedAccess::SplitEnvironment,true);
        protected_page_fault(PagedAccess::SplitInteger,true);
        for (unsigned hold=0;hold<10;++hold) for (auto access : {PagedAccess::MemoryAlu,PagedAccess::SplitMemoryAlu,PagedAccess::PushMemory})
            protected_page_fault(access,false,hold);
        paged_packet_throughput();
        protected_xchg_and_lds(false); protected_xchg_and_lds(true); flat_scalar_fallback(); flat_bit_scan();
        cwsdpmi_ring3_irq(false); cwsdpmi_ring3_irq(true);
        std::cout<<"PASS PCP5 AT IRQ and faults: 8259, protected frames, IRET/EOI, held accesses, flags, and paged restart\n";
    } catch (const std::exception& error) {
        std::cerr<<"FAIL "<<error.what()<<"\n"; return 1;
    }
}

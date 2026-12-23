// SPDX-License-Identifier: MIT
#include "Vpcp5_at_memory.h"
#include "Vpcp5_at_memory___024root.h"
#include "refill.h"
#include <array>
#include <deque>
#include <cstdint>
#include <iostream>
#include <stdexcept>
#include <vector>

// Physical lines this far apart share a set of the two-way data cache.
static constexpr uint32_t data_cache_bytes=256*1024;
// A write-back data cache completes stores to its resident lines in place.
static const bool write_back=Vpcp5_at_memory___024root::pcp5_at_memory__DOT__ram__DOT__WRITE_BACK;
static void check(bool ok, const char *message) {
    if (!ok) throw std::runtime_error(message);
}

struct Machine {
    Vpcp5_at_memory rtl;
    // DDR as the bus sees it, and mem, memory as the program sees it: a
    // write-back data cache's modified lines and queued victims read in place
    // of DDR, which they are not yet in (at_memory_peek.vlt exposes them).
    // Writes through mem go to DDR, as DMA's would.
    std::vector<uint8_t> dram = std::vector<uint8_t>(1u << 25, 0);
    uint8_t program_byte(uint32_t a) {
        const auto& r=*rtl.rootp;
        const uint32_t line=a>>4, set=line&8191;
        const int tag_bits=Vpcp5_at_memory___024root::pcp5_at_memory__DOT__ram__DOT__LINE_BITS-13;
        const uint32_t tag_mask=(1u<<(tag_bits+2))-1u;
        const uint32_t modified_tag=(3u<<tag_bits)|(line>>13);  // {modified, valid, tag}
        const uint32_t *found=nullptr;
        for (unsigned n=0;n<r.pcp5_at_memory__DOT__ram__DOT__victim_count;++n)
            if (r.pcp5_at_memory__DOT__ram__DOT__victim_lines[(r.pcp5_at_memory__DOT__ram__DOT__victim_head+n)&31]==line)
                found=r.pcp5_at_memory__DOT__ram__DOT__victim_datas[(r.pcp5_at_memory__DOT__ram__DOT__victim_head+n)&31].data();
        if (r.pcp5_at_memory__DOT__ram__DOT__d_victim_valid && r.pcp5_at_memory__DOT__ram__DOT__d_victim_line==line) found=r.pcp5_at_memory__DOT__ram__DOT__d_victim_data.data();
        if ((r.pcp5_at_memory__DOT__ram__DOT__two_way__DOT__dcache__DOT__tags0[set]&tag_mask)==modified_tag)
            found=r.pcp5_at_memory__DOT__ram__DOT__two_way__DOT__dcache__DOT__lines0[set].data();
        if ((r.pcp5_at_memory__DOT__ram__DOT__two_way__DOT__dcache__DOT__tags1[set]&tag_mask)==modified_tag)
            found=r.pcp5_at_memory__DOT__ram__DOT__two_way__DOT__dcache__DOT__lines1[set].data();
        return found ? uint8_t(found[(a>>2)&3]>>(8*(a&3))) : dram[a];
    }
    struct ProgramByte {
        Machine *m; uint32_t a;
        operator uint8_t() const { return m->program_byte(a); }
        ProgramByte &operator=(uint8_t v) { m->dram[a]=v; return *this; }
        ProgramByte &operator|=(uint8_t v) { m->dram[a]=uint8_t(*this)|v; return *this; }
    };
    struct ProgramView {
        Machine *m;
        ProgramByte operator[](uint32_t a) const { return {m,a}; }
    } mem{this};
    std::array<uint8_t, 1u << 17> vga{};
    // Beats owed by the accepted burst, one a clock from ram_return.
    std::deque<std::array<uint32_t,4>> beats;
    unsigned clock = 0, ram_return = 0, io_return = 0, io_cycles = 0;
    std::vector<uint32_t> ram_reads;
    unsigned ram_writes = 0;
    uint32_t io_response = 0, data = 0;
    bool cpu_done = false, dma_done = false, cpu_faulted = false, fetch_invalidated = false;
    bool no_ram_wait = false, force_ram_wait = false;
    uint32_t page_fault_at = 0, page_error = 0;
    Machine() { rtl.cpu_probe = 0; }

    void step() {
        rtl.clk = 0;
        rtl.cpu_fetch_hold = rtl.cpu_valid;
        rtl.av_wait = force_ram_wait || (!no_ram_wait && clock % 5 == 0);
        rtl.av_rvalid = !beats.empty() && ram_return <= clock;
        rtl.mmio_ready = clock % 3 != 0;
        rtl.mmio_rvalid = io_return && io_return == clock;
        rtl.mmio_rdata = rtl.mmio_rvalid ? io_response : 0xdeadbeef;
        if (rtl.av_rvalid) for (unsigned i = 0; i != 4; ++i) rtl.av_rdata[i] = beats.front()[i];
        rtl.eval();
        // This bench answers the requester on the memory unit's own clock.
        rtl.cpu_hold_ready = rtl.cpu_ready;
        rtl.eval();
        cpu_done = rtl.cpu_ready;
        fetch_invalidated = rtl.fetch_invalidate;
        cpu_faulted = rtl.cpu_fault;
        if (rtl.fetch_page_fault || rtl.cpu_fault) {
            page_fault_at = rtl.fault_linear;
            page_error = rtl.fault_code;
        }
        dma_done = rtl.dma_done;
        data = dma_done ? rtl.dma_rdata : rtl.cpu_rdata;
        if (!rtl.av_wait && (rtl.av_read || rtl.av_write)) {
            check(rtl.av_address >= 0x3400000 && rtl.av_address < 0x3600000, "guest DDR escaped physical window");
            auto address = (rtl.av_address - 0x3400000) << 4;
            check(address < 0xa0000 || address >= 0xc0000, "VGA went through the cache");
            if (rtl.av_write)
                check((address < 0xc0000 || address >= 0xc8000) && (address < 0xf0000 || address >= 0x100000),
                      "write to ROM reached DDR");
            if (rtl.av_read) {
                ram_reads.push_back(address);
                check(beats.empty(), "multiple outstanding RAM reads");
                check(whole_groups(rtl.av_burst,address,dram.size()),"refill is not whole groups of one block");
                ram_return = clock + 3;
                for (unsigned n = 0; n != rtl.av_burst; ++n) {
                    beats.emplace_back();
                    for (unsigned i = 0; i != 16; ++i)
                        beats.back()[i/4] |= uint32_t(dram[address+16*n+i]) << (8*(i%4));
                }
            } else {
                check(rtl.av_burst == 1, "store is not one beat");
                ++ram_writes;
                for (unsigned i = 0; i != 16; ++i)
                    if (rtl.av_be & (1u<<i)) dram[address+i] = rtl.av_wdata[i/4] >> (8*(i%4));
            }
        }
        if (rtl.mmio_valid && rtl.mmio_ready) {
            auto address = rtl.mmio_addr << 2;
            check(address >= 0xa0000 && address < 0xc0000, "MMIO outside VGA");
            ++io_cycles;
            address -= 0xa0000;
            io_response = 0;
            if (!rtl.mmio_write) io_return = clock+2;
            for (unsigned i = 0; i != 4; ++i) {
                if (rtl.mmio_write && (rtl.mmio_be & (1<<i))) vga[address+i] = rtl.mmio_wdata >> (8*i);
                io_response |= uint32_t(vga[address+i]) << (8*i);
            }
        }
        if (rtl.av_rvalid) beats.pop_front();
        rtl.clk=1; rtl.eval();
        ++clock;
    }
    uint32_t transfer(uint32_t a, unsigned be, bool write=false, uint32_t v=0, bool dma=false,
                      unsigned span=0, bool write_intent=false, bool probe=false) {
        rtl.cpu_valid = !dma; rtl.dma_valid = dma;
        rtl.dma_addr = a; rtl.dma_write = write; rtl.dma_wdata = v;
        rtl.cpu_addr = a; rtl.cpu_write = write; rtl.cpu_wdata = v; rtl.cpu_be = be; rtl.cpu_span = span;
        rtl.cpu_write_intent = write_intent;
        rtl.cpu_probe = probe;
        for (unsigned i = 0; i != 200; ++i) {
            step();
            if (dma ? dma_done : cpu_done) {
                rtl.dma_valid = 0; rtl.cpu_valid = 0; rtl.cpu_probe = 0;
                return data;
            }
        }
        throw std::runtime_error("AT bus failed to acknowledge");
    }
    void fetch(uint32_t pc, uint32_t expected) {
        rtl.pc = rtl.fetch_eip = pc;
        for (unsigned i=0; i!=200; ++i) {
            step();
            if (rtl.insn_count >= 4 && rtl.insn_bytes[0] == expected) return;
        }
        throw std::runtime_error("instruction fetch returned stale bytes");
    }

    void vga_read_then_dma() {
        const auto issued = io_cycles;
        rtl.cpu_valid = 1; rtl.cpu_write = 0; rtl.cpu_addr = 0xa1231; rtl.cpu_be = 3;
        vga[0x1231] = 0x47; vga[0x1232] = 0xbc;
        for (unsigned i=0; i<100 && io_cycles==issued; ++i) step();
        check(io_cycles == issued+1 && !cpu_done, "VGA read did not wait for its return");
        rtl.dma_valid = 1; rtl.dma_write = 0; rtl.dma_addr = 0x2040;
        mem[0x2040] = 0x87;
        for (unsigned i=0; i<100 && !cpu_done; ++i) {
            step();
            check(!dma_done, "DMA acknowledged before the outstanding CPU read");
        }
        check(cpu_done && (data & 0xffff)==0xbc47 && io_cycles==issued+1,
              "lost or repeated VGA read while DMA was pending");
        rtl.cpu_valid = 0;
        for (unsigned i=0; i<100 && !dma_done; ++i) {
            step();
            check(!cpu_done, "CPU read acknowledged twice");
        }
        check(dma_done && data==0x87, "pending DMA read lost after VGA response");
        rtl.dma_valid = 0;
    }
};

static void paged_l1_latency() {
    Machine m;
    constexpr uint32_t page = 0x10000000, line = page+0x200;
    constexpr unsigned hit_clocks = 3, slow_clocks = 4;
    auto put = [&](uint32_t a, uint32_t v) {
        for (unsigned i=0;i<4;i++) m.mem[a+i]=v>>(8*i);
    };
    m.no_ram_wait = true;
    m.rtl.reset = 1; m.step(); m.rtl.reset = 0;
    // Prime the page tables with A/D already set. No simulated DDR wait
    // or competing request is allowed to hide a cache hit in the timing test.
    put(0x4100,0x5067);
    put(0x5000,0x7067);
    put(0x5004,0x7067);     // a second virtual mapping of the same RAM
    put(0x5008,0x7067+data_cache_bytes);    // same cache set, different physical tag
    put(0x500c,0xa0067);    // VGA
    put(0x5010,0x107067);   // masked A20 aliases RAM at 7000h
    put(0x5014,0x7063);     // supervisor-only
    put(0x5018,0x7065);     // read-only user
    put(0x5020,0x8067);     // two VAs select the same predictor entry
    // Same predictor entry and physical tag as the mapping above, in a set
    // whose colour differs in the lowest and the highest predicted bit.
    put(0x5000+4*(8+data_cache_bytes/4096),0x29067);
    put(0x8200,0x12345678);
    put(0x29200,0xabcd9032);
    std::array<uint32_t,4> pattern{0xf3192042,0xe29aa71b,0x276ff890,0x1254a547};
    for (unsigned i=0;i<4;i++) put(0x7200+4*i,pattern[i]);
    put(0x7210,0x235a8d91);
    put(0x7200+data_cache_bytes,0x2fb76103);
    put(0x107200,0xabe16041);
    m.rtl.paging = 1; m.rtl.directory = 4; m.rtl.fetch_user = 1; m.rtl.data_user = 1;
    m.rtl.fetch_required = 4;
    m.fetch(page,0);
    check(m.transfer(line,15)==pattern[0] && !m.cpu_faulted,"paged hit test warmup");
    for (unsigned i=0;i<20;i++) m.step();
    const auto warm_reads=m.ram_reads.size();
    for (unsigned mode=0;mode<3;mode++) {
        const char *label=mode==0 ? "read" : mode==1 ? "write" : "mixed";
        const auto start=m.clock, writes=m.ram_writes;
        for (unsigned i=0;i<256;i++) {
            const unsigned lane=(mode==2 ? i/2 : i)&3;
            const bool write=mode==1 || (mode==2 && !(i&1));
            const auto before=m.clock;
            const uint32_t value=0xb728d100+mode*256+i;
            const auto observed=m.transfer(line+4*lane,15,write,value);
            check(!m.cpu_faulted && m.clock-before==hit_clocks,
                  "warm aligned paged response took the wrong number of clocks");
            if (write) pattern[lane]=value;
            else check(observed==pattern[lane],"early hit returned the wrong dword or stale store data");
        }
        check(m.ram_reads.size()==warm_reads && !m.io_cycles &&
              m.ram_writes-writes==(mode==0 || write_back ? 0u : mode==1 ? 256u : 128u),
              "warm paged hit test unexpectedly reached DDR or MMIO");
        std::cout<<"PCP5 paged aligned same-line "<<label<<": 256 requests, "<<m.clock-start<<" clocks\n";
    }

    if (write_back) {
        // The store completes in its resident line without reaching Avalon,
        // and a DMA read of that line sees it there.
        m.force_ram_wait=true;
        const auto writes_before=m.ram_writes; const uint8_t original_byte=m.dram[0x7200];
        m.rtl.cpu_valid=1; m.rtl.cpu_addr=line; m.rtl.cpu_be=15; m.rtl.cpu_write=1;
        m.rtl.cpu_wdata=0x944a5ef3; m.rtl.cpu_write_intent=0; m.rtl.cpu_span=0;
        for (unsigned i=0;i==0 || (!m.cpu_done && i<12);++i) {
            m.step(); check(!m.rtl.av_write,"store to a resident line reached Avalon");
        }
        check(m.cpu_done,"store to a resident line did not complete in the cache");
        m.rtl.cpu_valid=0; m.force_ram_wait=false;
        m.rtl.dma_valid=1; m.rtl.dma_write=0; m.rtl.dma_addr=0x7200;
        for (int i=0;i<20 && !m.dma_done;i++) m.step();
        check(m.dma_done && (m.data&255)==0xf3 && m.ram_writes==writes_before && m.dram[0x7200]==original_byte &&
              m.mem[0x7200]==0xf3,"DMA read missed a modified line or the line reached DDR early");
        m.rtl.dma_valid=0;
    } else {
        // Hold a translated write on Avalon while a physical DMA read arrives.
        // External acceptance, the single CPU ACK, and instruction invalidation coincide.
        m.force_ram_wait=true;
        m.rtl.cpu_valid=1; m.rtl.cpu_addr=line; m.rtl.cpu_be=15; m.rtl.cpu_write=1;
        m.rtl.cpu_wdata=0x944a5ef3; m.rtl.cpu_write_intent=0; m.rtl.cpu_span=0;
        for (unsigned i=0;!m.rtl.av_write && i<12;++i) {
            m.step(); check(!m.cpu_done && !m.dma_done,"write acknowledged before acceptance");
        }
        check(m.rtl.av_write,"timed out waiting for pending write");
        auto bus_address=m.rtl.av_address; auto bus_byte_enables=m.rtl.av_be; auto writes_before=m.ram_writes;
        auto original_byte=m.mem[0x7200]; std::array<uint32_t,4> bus_data{};
        for (int i=0;i<4;++i) bus_data[i]=m.rtl.av_wdata[i];
        m.rtl.dma_valid=1; m.rtl.dma_write=0; m.rtl.dma_addr=0x7200;
        for (int i=0;i<8;i++) {
            m.step();
            check(m.rtl.av_write && !m.rtl.av_read && m.rtl.av_address==bus_address &&
                  m.rtl.av_be==bus_byte_enables && !m.cpu_done && !m.dma_done &&
                  !m.fetch_invalidated && m.ram_writes==writes_before && m.mem[0x7200]==original_byte,
                  "stalled ordered write or DMA changed");
            for(int lane=0;lane<4;++lane)
                check(m.rtl.av_wdata[lane]==bus_data[lane],"stalled write data changed");
        }
        m.force_ram_wait=false;
        m.step();
        check(m.cpu_done && !m.dma_done && !m.fetch_invalidated && m.ram_writes==writes_before+1 && m.mem[0x7200]==0xf3,
              "RAM store did not synchronously retire on its one Avalon acceptance");
        m.rtl.cpu_valid=0;
        for(int i=0;i<20 && !m.dma_done;i++) m.step();
        check(m.dma_done && (m.data&255)==0xf3 && m.ram_writes==writes_before+1,
              "DMA overtook or duplicated an accepted CPU store");
        m.rtl.dma_valid=0;
    }
    pattern[0]=0x944a5ef3;
    std::cout<<(write_back ? "PASS paged CPU store completed in its resident line, seen by a following DMA read\n"
                           : "PASS paged CPU store stalled eight clocks with held Avalon payload and following DMA read\n");
    auto before=m.clock;
    check((m.transfer(line+1,3)&0xffff)==((pattern[0]>>8)&0xffff) && m.clock-before==hit_clocks,
          "contained halfword missed its qualified cache hit");
    before=m.clock;
    check(m.transfer(line+1,15)==((pattern[0]>>8)|(pattern[1]<<24)) && m.clock-before==hit_clocks,
          "contained unaligned dword missed its qualified cache hit");
    before=m.clock;
    check(m.transfer(line,15,false,0,false,4)==pattern[0] && m.clock-before==slow_clocks,
          "explicit-span read did not retain the ordinary response path");
    before=m.clock;
    check(m.transfer(line,15,false,0,false,0,true)==pattern[0] && m.clock-before==slow_clocks,
          "read with write intent bypassed the ordinary response path");
    check(m.transfer(line+16,15)==0x235a8d91,"cold next-line read did not return its refill");
    before=m.clock;
    auto reads=m.ram_reads.size();
    for (auto addr:{line,line+16,line,line+16}) {
        check(m.transfer(addr,15)==(addr==line ? pattern[0] : 0x235a8d91) && m.clock-before==hit_clocks,
              "alternating resident lines missed their qualified cache hits");
        before=m.clock;
    }
    check(m.ram_reads.size()==reads,"already resident line refetched on a prefetch mismatch");
    m.transfer(line+0x2080,15); // warm the conflicting mapping without evicting the tested line
    reads=m.ram_reads.size();
    check(m.transfer(line+0x2000,15)==0x2fb76103 && m.ram_reads.size()==reads+1 &&
          m.ram_reads.back()==0x7200+data_cache_bytes,"wrong physical tag was accepted or not refilled");
    check(m.transfer(line+0x1000,15)==pattern[0],"physical alias did not return the original RAM");
    check(m.transfer(line,15)==pattern[0],"second mapping did not warm the shared physical line");
    before=m.clock;
    check(m.transfer(line+0x1000,15)==pattern[0] && m.clock-before==hit_clocks,
          "physical alias lost a correctly qualified hit");

    // DMA wins arbitration even when there is a translated, warm CPU
    // request. The delayed CPU must observe the accepted DMA byte write.
    m.rtl.cpu_valid=1; m.rtl.cpu_addr=line; m.rtl.cpu_write=0; m.rtl.cpu_be=15;
    m.step();
    check(!m.cpu_done,"CPU acknowledged before arbitration");
    m.rtl.dma_valid=1; m.rtl.dma_write=1; m.rtl.dma_addr=0x7201; m.rtl.dma_wdata=0x65;
    for (unsigned i=0;i<100 && !m.dma_done;i++) {
        m.step();
        check(!m.cpu_done,"early CPU hit completed ahead of the DMA grant");
    }
    check(m.dma_done,"competing DMA store did not complete");
    m.rtl.dma_valid=0;
    for (unsigned i=0;i<100 && !m.cpu_done;i++) m.step();
    pattern[0]=(pattern[0]&~0xff00u)|0x6500;
    check(m.cpu_done && m.data==pattern[0],"CPU accepted stale data after competing DMA store");
    m.rtl.cpu_valid=0;

    check(m.transfer(line+0x4000,15)==0xabe16041,"unexpected A20 mapping before mask");
    m.rtl.a20m=1;
    check(m.transfer(line+0x4000,15)==pattern[0],"A20 remap reused the wrong physical cache line");
    m.rtl.a20m=0;
    check(m.transfer(line+0x4000,15)==0xabe16041,"clearing A20 mask left a stale fast hit");
    for (unsigned i=0;i<4;i++) m.vga[0x200+i]=0xc451ab29u>>(8*i);
    check(m.transfer(line+0x3000,15)==0xc451ab29,"paged VGA read used DDR cache data");
    const auto mmio=m.io_cycles;
    reads=m.ram_reads.size();
    check(m.transfer(line+0x3000,15)==0xc451ab29 && m.io_cycles==mmio+1 && m.ram_reads.size()==reads,
          "warm VGA translation bypassed the ordinary MMIO response");

    m.rtl.data_user=0;
    check(m.transfer(line+0x5000,15)==pattern[0],"supervisor warmup did not read protected RAM");
    m.rtl.data_user=1;
    reads=m.ram_reads.size();
    m.transfer(line+0x5000,15);
    check(m.cpu_faulted && m.page_fault_at==line+0x5000 && m.page_error==5 && m.ram_reads.size()==reads,
          "cached supervisor operand bypassed user permission fault");
    check(m.transfer(line+0x6000,15)==pattern[0],"read-only RAM warmup faulted");
    reads=m.ram_reads.size();
    const auto writes=m.ram_writes;
    m.transfer(line+0x6000,15,false,0,false,0,true);
    check(m.cpu_faulted && m.page_fault_at==line+0x6000 && m.page_error==7 &&
          m.ram_reads.size()==reads && m.ram_writes==writes,
          "cached RMW preflight ignored write permission");

    check(m.transfer(line+0x8000,15)==0x12345678 && m.transfer(line+0x8000+data_cache_bytes,15)==0xabcd9032,
          "failed to warm two differently colored physical pages");
    const auto resident_reads = m.ram_reads.size();
    for (unsigned i=0; i<4; ++i) {
        const bool upper = (i&1) != 0;
        const uint32_t address = line + 0x8000 + (upper ? data_cache_bytes : 0);
        const uint32_t expected = upper ? 0xabcd9032 : 0x12345678;
        before=m.clock;
        check(m.transfer(address,15)==expected && m.clock-before==slow_clocks,
              "set misprediction accepted a matching tag from the wrong bank");
        before=m.clock;
        check((m.transfer(address+1,1)&255)==((expected>>8)&255) && m.clock-before==hit_clocks,
              "contained byte did not benefit from the learned physical set");
    }
    check(m.ram_reads.size()==resident_reads,"correcting a set prediction caused a DDR refill");

    // A store to a line that is not resident leaves the line sharing its
    // set in place. The stored line itself is still read from DDR.
    {
        const uint32_t resident=m.transfer(line,15);
        m.transfer(line+0x2000,15,true,0x5a5a1234);
        for (unsigned i=0;i<20;i++) m.step();
        auto reads_before=m.ram_reads.size();
        check(m.transfer(line,15)==resident && m.ram_reads.size()==reads_before,
              "store to an absent line evicted the resident line of its set");
        check(m.transfer(line+0x2000,15)==0x5a5a1234 && m.ram_reads.size()==reads_before+1,
              "stored line was not read back from DDR");
        for (unsigned i=0;i<40;i++) m.step();   // the rest of that refill holds a store back
        std::cout<<"PASS store to an absent line keeps its set's resident line\n";
    }

    // A store away from the lines held for decode left them alone above. One
    // into the line at the fetch address or the line after it revokes them.
    for (uint32_t target : {page+8, page+0x18}) {
        m.fetch(page,0);
        m.rtl.cpu_valid=1; m.rtl.cpu_addr=target; m.rtl.cpu_be=15; m.rtl.cpu_write=1; m.rtl.cpu_wdata=0;
        bool revoked=false, done=false;
        for (unsigned i=0; i<12; ++i) {
            m.step(); revoked|=m.fetch_invalidated;
            if (m.cpu_done) { done=true; m.rtl.cpu_valid=0; }
        }
        check(done,"store into a fetched line did not complete");
        check(revoked,"store into a fetched line left its instruction bytes visible");
    }
    std::cout<<"PASS stores revoke decode bytes only in the lines fetch holds\n";
}

static void paging() {
    Machine m;
    auto put = [&](uint32_t a, uint32_t v) {
        for (unsigned i=0;i<4;i++) m.mem[a+i]=v>>(8*i);
    };
    m.rtl.reset=1;
    m.step();
    m.rtl.reset=0;
    put(0x4100,0x5007);
    put(0x5000,0x7007);
    put(0x5004,0x9007);
    m.mem[0x7ffe]=0x78; m.mem[0x7fff]=0x56;
    m.mem[0x9000]=0x34; m.mem[0x9001]=0x12;
    m.rtl.paging=1; m.rtl.directory=4; m.rtl.fetch_user=1; m.rtl.data_user=1; m.rtl.fetch_required=4;
    m.fetch(0x10000ffe,0x12345678);
    check((m.mem[0x4100]&0x60)==0x20 && (m.mem[0x5000]&0x60)==0x20 &&
          (m.mem[0x5004]&0x60)==0x20, "cross-page fetch did not set both accessed bits");
    check(m.transfer(0x10000ffe,15)==0x12345678 && !m.cpu_faulted, "noncontiguous read pages");
    check(m.transfer(0x10000ffe,15,false,0xdeadbeef,false,0,true)==0x12345678 &&
          !m.cpu_faulted && m.mem[0x7ffe]==0x78 && m.mem[0x9000]==0x34,
          "RMW preflight wrote the operand instead of reading it");
    m.transfer(0x10000ffe,15,true,0x9abcdef0);
    check(!m.cpu_faulted && m.mem[0x7ffe]==0xf0 && m.mem[0x7fff]==0xde &&
          m.mem[0x9000]==0xbc && m.mem[0x9001]==0x9a &&
          (m.mem[0x5000]&0x60)==0x60 && (m.mem[0x5004]&0x60)==0x60, "split paged store or dirty bits");
    m.fetch(0x10000ffe,0x9abcdef0); // physical data writes invalidated both instruction lines
    const auto probe_reads=m.ram_reads.size();
    const auto probe_writes=m.ram_writes;
    m.transfer(0x10000ffe,15,false,0,false,0,true,true);
    check(!m.cpu_faulted && m.ram_reads.size()==probe_reads && m.ram_writes==probe_writes &&
          m.mem[0x7ffe]==0xf0 && m.mem[0x9000]==0xbc,"write probe transferred data");
    m.transfer(0x5004,1,true,0x66,true); // DMA is physical and marks the second PTE absent
    m.rtl.pc=m.rtl.fetch_eip=0x10000ff0;
    m.rtl.tlb_flush=1; m.step(); m.rtl.tlb_flush=0;
    m.transfer(0x10000ffe,15,false,0,false,0,true);
    check(m.cpu_faulted && m.page_fault_at==0x10001000 && m.page_error==6 &&
          m.mem[0x7ffe]==0xf0 && m.mem[0x9000]==0xbc,
          "RMW preflight lost the write bit on a missing second page");
    m.transfer(0x10000ffe,15,false,0,false,0,true,true);
    check(m.cpu_faulted && m.page_fault_at==0x10001000 && m.page_error==6,
          "write probe skipped its second page or lost the write bit");
    m.transfer(0x10000ffe,15,true,0xdeadbeef);
    check(m.cpu_faulted && m.page_fault_at==0x10001000 && m.page_error==6 &&
          m.mem[0x7ffe]==0xf0 && m.mem[0x7fff]==0xde && m.mem[0x9000]==0xbc,
          "second-page fault changed data or lost CR2/error-code information");
    m.transfer(0x10000ffc,15,true,0xdeadbeef,false,8);
    check(m.cpu_faulted && m.mem[0x7ffc]==0 && m.mem[0x7ffd]==0 && m.mem[0x7ffe]==0xf0,
          "qword preflight allowed the first dword to modify RAM");
    m.transfer(0x10000fc0,15,true,0xdeadbeef,false,104);
    check(m.cpu_faulted && m.page_fault_at==0x10001000 && m.page_error==6 && m.mem[0x7fc0]==0,
          "full TSS preflight missed an absent trailing page");
    m.rtl.pc=m.rtl.fetch_eip=0x10000ffc;
    for (unsigned i=0;i<60;i++) {
        m.step();
        check(!m.rtl.fetch_page_fault,"unused following page fault escaped speculatively");
    }
    check(m.rtl.insn_count==4,"available instruction fragment");
    m.rtl.fetch_required=5;
    for (unsigned i=0;i<100 && !m.rtl.fetch_page_fault;i++) m.step();
    check(m.rtl.fetch_page_fault && m.rtl.fault_linear==0x10001000 && m.rtl.fault_code==4,
          "instruction crossing a missing page did not fault when needed");
    m.transfer(0x5004,1,true,0x65,true); // present, read-only user page
    m.rtl.tlb_flush=1; m.step(); m.rtl.tlb_flush=0;
    const auto read_only = m.transfer(0x10001000,1);
    check((read_only&0xff)==0xbc && !m.cpu_faulted, "read-only operand should still be readable");
    const auto rejected_writes=m.ram_writes;
    m.transfer(0x10001000,1,true,0xef);
    check(m.cpu_faulted && m.page_fault_at==0x10001000 && m.page_error==7 &&
          m.ram_writes==rejected_writes && m.mem[0x9000]==0xbc,"read-only write reached the bus");
    m.transfer(0x10001000,1,false,0,false,0,true);
    check(m.cpu_faulted && m.page_fault_at==0x10001000 && m.page_error==7 && m.mem[0x9000]==0xbc,
          "RMW preflight ignored write permission on a cached page");
}

// The data cache has two ways: lines data_cache_bytes apart share a set,
// and both stay resident until a third replaces the one used less recently.
static void two_way_data_cache(Machine& m) {
    const uint32_t g = 0x200000, h = g + data_cache_bytes, i = g + 2*data_cache_bytes;
    for (uint32_t base : {g, h, i})
        for (uint32_t n = 0; n != group_bytes; ++n) m.mem[base+n] = uint8_t((base >> 16) + 7*n);
    auto word = [&](uint32_t a) {
        return uint32_t(m.mem[a]) | uint32_t(m.mem[a+1])<<8 | uint32_t(m.mem[a+2])<<16 | uint32_t(m.mem[a+3])<<24;
    };
    auto reads = [&] { return m.ram_reads.size(); };
    auto settle = [&] { for (unsigned n = 0; n != 20; ++n) m.step(); };
    check(m.transfer(g,15)==word(g) && m.transfer(h,15)==word(h),"same-set lines did not read");
    auto before = reads();
    check(m.transfer(g,15)==word(g) && m.transfer(h,15)==word(h) && reads()==before,
          "two lines of one set did not both stay resident");
    // With g used last in set 0, i replaces h there. h's group filled the
    // group's other sets after g's, so i replaces g's lines in those.
    check(m.transfer(g,15)==word(g),"resident line lost");
    check(m.transfer(i,15)==word(i) && reads()==before+1,"third line of a set was not refilled");
    before = reads();
    check(m.transfer(g,15)==word(g) && reads()==before,"refill replaced the line used last");
    check(m.transfer(h,15)==word(h) && reads()==before+1,"refill kept the line used less recently");
    std::cout<<"PASS two-way data cache keeps two lines a set and replaces the less recent\n";
    // Set 0 holds g and h, the other sets i and h. With g used last, set 0
    // would replace h, but refilling g's group (for g+16) must rewrite g in
    // its own way and keep h beside it.
    check(m.transfer(g,15)==word(g),"resident line lost before the group refill");
    settle();
    before = reads();
    check(m.transfer(g+16,15)==word(g+16) && reads()==before+1,"absent line of a partly resident group not refilled");
    check(m.transfer(g,15)==word(g) && m.transfer(h,15)==word(h) && reads()==before+1,
          "group refill displaced its resident line's set-mate");
    m.transfer(g,15,true,0x13572468);
    settle();
    check(m.transfer(g,15)==0x13572468 && word(g)==0x13572468 && reads()==before+1,
          "store to a refilled group's resident line read back stale");
    std::cout<<"PASS group refill leaves resident lines in their ways\n";
    // A refill from the start of a block passes over the later groups, there
    // since an earlier refill, and a line of theirs written since keeps its store.
    const uint32_t b = g + 0x1000, tail = b + 2*group_bytes, written = tail + group_bytes + 32;
    for (uint32_t n = 0; n != block_bytes; ++n) m.mem[b+n] = uint8_t(0x31 + 5*n);
    before = reads();
    check(m.transfer(tail,15)==word(tail) && reads()==before+1 && m.ram_reads.back()==tail,
          "refill did not start at the demanded group");
    m.transfer(written,15,true,0x24681357);
    settle();
    check(m.transfer(b,15)==word(b) && reads()==before+2 && m.ram_reads.back()==b,"start of the block was not refilled");
    settle();
    check(m.transfer(written,15)==0x24681357 && m.transfer(written+16,15)==word(written+16) && reads()==before+2,
          "refill of a block replaced a line written since the last one");
    std::cout<<"PASS block refill passes over resident and modified lines\n";
    // Every line a refill of a whole block replaces may be modified, and each
    // must reach DDR. The third block of the same sets replaces the first.
    const uint32_t v = g + 0x2000;
    auto stored = [&](uint32_t way, uint32_t n) { return 0x5a000000u | way<<16 | n; };
    for (uint32_t way = 0; way != 2; ++way) {
        m.transfer(v+way*data_cache_bytes,15); settle();
        for (uint32_t n = 0; n != block_bytes; n += 16) m.transfer(v+way*data_cache_bytes+n,15,true,stored(way,n));
    }
    const auto written_back = m.ram_writes;
    m.transfer(v+2*data_cache_bytes,15);
    for (unsigned n = 0; n != 8; ++n) settle();
    check(m.ram_writes==written_back+block_bytes/16,"a block refill did not write back the lines it replaced");
    for (uint32_t way = 0; way != 2; ++way)
        for (uint32_t n = 0; n != block_bytes; n += 16)
            check(m.transfer(v+way*data_cache_bytes+n,15)==stored(way,n),"a block refill lost a modified line it replaced");
    std::cout<<"PASS block refill writes back a whole block of modified lines\n";
}

// The early port, announcements and committed stores, which only the integer
// pipes use, with the same RAM mapped to itself or paging off.
static void early_port(bool paged) {
    Machine m;
    constexpr uint32_t ram=0x20000, other=ram+0x3000, code=0x30000;
    auto put = [&](uint32_t a, uint32_t v) { for (unsigned i=0;i<4;i++) m.mem[a+i]=v>>(8*i); };
    auto word = [&](uint32_t a) {
        return uint32_t(m.mem[a]) | uint32_t(m.mem[a+1])<<8 | uint32_t(m.mem[a+2])<<16 | uint32_t(m.mem[a+3])<<24;
    };
    m.no_ram_wait=true;
    m.rtl.reset=1; m.step(); m.rtl.reset=0;
    put(0x4000,0x5067); put(0x4004,0x6067);
    for (uint32_t p=0;p<0x800;p++) put(0x5000+4*p,p<<12 | 0x67);   // 0 to 8 MiB
    m.rtl.paging=paged; m.rtl.directory=4; m.rtl.fetch_required=4;
    m.rtl.pc=m.rtl.fetch_eip=code;
    m.fetch(code,0);
    for (unsigned i=0;i<8;i++) put(ram+4*i,0x11110000+i);
    auto settle = [&](unsigned n=40) { while (n--) m.step(); };
    // Sends one early access and gives its answer, which has a fixed clock.
    struct Answer { bool hit, pair; uint32_t data, second; };
    auto early = [&](uint32_t a, unsigned be, bool store=false, bool intent=false, bool pair=false, unsigned second=0) {
        m.rtl.cpu_early=1; m.rtl.cpu_early_addr=a; m.rtl.cpu_early_be=be; m.rtl.cpu_early_write=store;
        m.rtl.cpu_early_intent=intent; m.rtl.cpu_early_pair=pair; m.rtl.cpu_early_second=second;
        m.step();
        m.rtl.cpu_early=0;
        m.rtl.clk=0; m.rtl.eval();
        Answer r{bool(m.rtl.cpu_early_hit),bool(m.rtl.cpu_early_pair_done),m.rtl.cpu_rdata,m.rtl.cpu_second_rdata};
        m.step();
        return r;
    };
    // An announced access: its request follows one clock later.
    auto announce = [&](uint32_t a, bool store, bool pair, unsigned second) {
        m.rtl.cpu_announce=1; m.rtl.cpu_announce_write=store; m.rtl.cpu_announce_addr=a; m.rtl.cpu_announce_be=15;
        m.rtl.cpu_announce_pair=pair; m.rtl.cpu_announce_second=second;
        m.step();
        m.rtl.cpu_announce=0;
    };
    auto commit = [&](uint32_t a, uint32_t v, bool pair=false, unsigned second=0, uint32_t v2=0) {
        check(early(a,15,true,false,pair,second).hit,"no promise for a store about to be committed");
        announce(a,true,pair,second);
        m.rtl.cpu_valid=1; m.rtl.cpu_write=1; m.rtl.cpu_addr=a; m.rtl.cpu_be=15; m.rtl.cpu_span=0;
        m.rtl.cpu_wdata=v; m.rtl.cpu_second_wdata=v2; m.rtl.cpu_commit=1;
        m.step();
        m.rtl.cpu_valid=0; m.rtl.cpu_commit=0; m.rtl.cpu_write=0; m.rtl.cpu_wdata=0xdeadbeef; m.rtl.cpu_second_wdata=0xdeadbeef;
    };
    auto warm = [&](uint32_t a) { const auto v=m.transfer(a,15); check(!m.cpu_faulted,"warming read faulted"); settle(); return v; };

    // A line in the cache is answered, with its second dword; one that is
    // not, or that crosses out of its line, is not.
    m.transfer(ram,15,true,0x11110000); settle();
    warm(ram);
    Answer r=early(ram+4,15,false,false,true,12);
    check(r.hit && r.pair && r.data==0x11110001 && r.second==0x11110003,"early pair in the cache was not answered");
    check(early(ram+2,15).data==0x00011111,"early misaligned load in its line read wrong bytes");
    check(!early(ram+14,15).hit,"early load across two lines was answered");
    check(!early(other,15).hit,"early load of an absent line was answered");
    // Promises, and what is refused both.
    check(early(ram+8,15,true).hit && early(ram+8,15,false,true).hit,"store to a written RAM page was not promised");
    check(!early(ram+14,15,true).hit,"store across two lines was promised");
    for (uint32_t a : {0xa0000u,0xb8000u,0xc0000u,0xf0000u,0xffff0u}) {
        warm(a); warm(a);
        check(!early(a,15,true).hit && !early(a,15,false,true).hit,"a store that is not RAM's was promised");
        check(!early(a,15).hit,"an early load that is not RAM's was answered");
    }
    if (!paged) for (uint32_t a : {0x2000000u,0x80000000u,0xfffffff0u})
        check(!early(a,15,true).hit && !early(a,15).hit,"an address beyond RAM was answered early");
    // Announced accesses complete, pairs included.
    announce(ram+4,false,true,8);
    check(m.transfer(ram+4,15)==0x11110001,"announced load read wrong data");
    announce(ram+4,true,false,0);
    m.transfer(ram+4,15,true,0x22220001);
    check(m.transfer(ram+4,15)==0x22220001,"announced store was lost");
    // A committed store, alone and as a pair, is seen by the next load.
    commit(ram+4,0x33330001);
    check(m.transfer(ram+4,15)==0x33330001,"committed store was lost");
    commit(ram+8,0x33330002,true,12,0x33330003);
    check(m.transfer(ram+8,15)==0x33330002 && m.transfer(ram+12,15)==0x33330003,"committed pair was lost");
    // One committed to an absent line with the bus stalled, then a DMA read.
    warm(other+0xf00);      // its translation, from a block of its own
    for (unsigned i=0;i<6;i++) {
        m.force_ram_wait=true;
        commit(other+block_bytes*i,0x44440000+i);
        m.rtl.dma_valid=1; m.rtl.dma_write=0; m.rtl.dma_addr=other+block_bytes*i;
        for (unsigned n=0;n<4;n++) { m.step(); check(!m.dma_done,"DMA passed a committed store"); }
        m.force_ram_wait=false;
        for (unsigned n=0;n<200 && !m.dma_done;n++) m.step();
        check(m.dma_done && (m.data&255)==i,"DMA read before the committed store it followed");
        m.rtl.dma_valid=0;
        settle();
        check(word(other+block_bytes*i)==0x44440000+i,"committed store did not reach memory");
    }
    // Committed into a line held for decode: its bytes are withdrawn, then
    // fetched as written.
    m.transfer(code+0x18,15,true,0); settle();
    m.fetch(code+0x10,0);
    check(early(code+0x10,15,true).hit,"no promise for a store near the held code");
    announce(code+0x10,true,false,0);
    m.rtl.cpu_valid=1; m.rtl.cpu_write=1; m.rtl.cpu_addr=code+0x10; m.rtl.cpu_be=15; m.rtl.cpu_wdata=0x90909090; m.rtl.cpu_commit=1;
    m.step(); bool withdrawn=m.fetch_invalidated;
    m.rtl.cpu_valid=0; m.rtl.cpu_commit=0; m.rtl.cpu_write=0;
    for (unsigned i=0;i<12;i++) { m.step(); withdrawn|=m.fetch_invalidated; }
    check(withdrawn,"committed store left stale code to decode");
    m.fetch(code+0x10,0x90909090);
    // The address line gate folds an odd megabyte on the even one below.
    m.transfer(0x100000+ram,15,true,0x55550001);
    m.transfer(ram,15,true,0x55550000); settle(); warm(0x100000+ram); warm(ram);
    check(early(0x100000+ram,15).data==0x55550001,"open address line gate folded an early load");
    m.rtl.a20m=1; m.step(); m.step(); settle();
    if (paged) warm(0x100000+ram);
    warm(0x100000+ram);
    r=early(0x100000+ram,15);
    check(r.hit && r.data==0x55550000,"closed address line gate did not fold an early load");
    if (paged) m.transfer(0x100000+ram,15,true,0x55550000);
    commit(0x100000+ram,0x66660000);
    check(m.transfer(ram,15)==0x66660000,"closed address line gate did not fold a committed store");
    m.rtl.a20m=0; settle();
    check(m.transfer(0x100000+ram,15)==0x55550001,"folded store also reached the odd megabyte");
    // A flush, as a write of CR0 makes, voids what is in flight and
    // promises nothing on its own clock.
    m.transfer(ram,15,true,0x77770000);
    m.rtl.cpu_early=1; m.rtl.cpu_early_write=1; m.rtl.cpu_early_addr=ram; m.rtl.cpu_early_be=15; m.step();
    m.rtl.cpu_early=0; m.rtl.paging=!paged; m.rtl.tlb_flush=1; m.rtl.clk=0; m.rtl.eval();
    check(!m.rtl.cpu_early_hit && m.rtl.cpu_early_void,"promise survived a change of paging");
    m.step(); m.rtl.tlb_flush=0;
    check(m.transfer(ram,15)==0x77770000 && !m.cpu_faulted,"read after a change of paging was wrong");
    std::cout<<"PASS early loads, promises and committed stores, paging "<<(paged ? "on" : "off")<<"\n";
}

int main() {
    try {
        paged_l1_latency();
        paging();
        early_port(true);
        early_port(false);
        Machine m;
        m.rtl.pc = m.rtl.fetch_eip = 0xfffffff0;
        m.mem[0xffff0]=0xea;
        m.mem[0xfffff]=0x61;
        m.rtl.reset=1; m.step(); m.rtl.reset=0;
        m.fetch(0xfffffff0,0xea);
        m.transfer(0xfffffff0,1,true,0x90);
        check((m.transfer(0xfffffff0,1)&255)==0xea,"reset alias is writable");
        m.transfer(0x100001,3,true,0x3322);
        m.rtl.a20m=1;
        m.transfer(0x100001,3,true,0x5544);
        check(m.mem[1]==0x44 && m.mem[2]==0x55 && m.mem[0x100001]==0x22,"A20 alias");
        m.transfer(0x100001,1,true,0x77,true);
        check(m.transfer(0x100001,1,false,0,true)==0x77,"DMA incorrectly masked A20");
        check(m.transfer(0xfffff,15)==0x55440061,"A20 crossing operand");
        m.transfer(0x9ffff,15,true,0x44332211);
        check(m.mem[0x9ffff]==0x11 && m.vga[0]==0x22 && m.vga[1]==0x33 && m.vga[2]==0x44,"RAM/VGA split");
        check(m.transfer(0x9ffff,15)==0x44332211,"uncached VGA partial read");
        m.transfer(0xbfffe,15,true,0x12345678);
        check(m.vga[0x1fffe]==0x78 && m.vga[0x1ffff]==0x56 && m.mem[0xc0000]==0,"VGA/ROM split");
        check(m.io_cycles==8,"MMIO command duplication");
        // Native VGA accepts all enabled lanes of one addressed dword.
        const unsigned before = m.io_cycles;
        m.transfer(0xa1000,15,true,0x76543210);
        m.transfer(0xa1001,3,true,0xcdab);
        check(m.transfer(0xa1000,15)==0x76cdab10, "packed VGA dword or word lanes");
        check((m.transfer(0xa1001,3)&0xffff)==0xcdab, "unaligned VGA word response");
        check(m.io_cycles-before==4, "single VGA dword was serialized into byte requests");
        m.transfer(0xa1003,3,true,0xfeec);
        check((m.transfer(0xa1003,3)&0xffff)==0xfeec && m.vga[0x1005]==0, "VGA word crossing a dword");
        m.vga_read_then_dma();
        m.transfer(0x200,15,true,0xccbbaa90);
        m.fetch(0x200,0xccbbaa90);
        m.transfer(0x200,1,true,0x75,true);
        m.fetch(0x200,0xccbbaa75);
        // Reset must forget every resident line, whatever replaced its bytes.
        check((m.transfer(0x200,15))==0xccbbaa75,"data line did not warm before reset");
        for (unsigned i=0;i<40 && !m.rtl.idle;i++) m.step();
        m.rtl.reset=1; m.step(); m.rtl.reset=0;
        m.mem[0x200]=0x31; m.mem[0x201]=0x42;
        const auto reads_before_reset=m.ram_reads.size();
        for (unsigned i=0;i<20000 && !m.rtl.idle;i++) m.step();
        check(m.rtl.idle,"caches never became ready after reset");
        check(m.transfer(0x200,15)==0xccbb4231,"data cache served a line from before reset");
        m.fetch(0x200,0xccbb4231);
        check(m.ram_reads.size()>=reads_before_reset+2,"reset left an instruction or data line resident");
        std::cout<<"PASS reset empties both caches\n";
        // A data store sharing a resident instruction line's set leaves that
        // line cached. Leaving and returning to it needs no DDR read.
        m.fetch(0x600,0);
        m.transfer(0x10200,15,true,0x11111111);
        for (unsigned i=0;i<20;i++) m.step();
        const auto reads_before_return=m.ram_reads.size();
        m.fetch(0x200,0xccbb4231);
        for (unsigned i=0;i<20;i++) m.step();
        check(m.ram_reads.size()==reads_before_return,"data store evicted an instruction line it did not write");
        std::cout<<"PASS data store keeps the instruction line of its set\n";
        two_way_data_cache(m);
        m.rtl.a20m=0;
        // Verify 16-32 MiB is real RAM (no alias to 0-16 MiB, not VGA/ROM) and >=32 MiB is open bus.
        const uint32_t low_word = m.transfer(0x0000200,15);
        m.transfer(0x1000200,15,true,0x55aa1234);
        m.transfer(0x1000000,15,true,0x12345678);
        m.transfer(0x1fffffc,15,true,0x89abcdef);
        check(m.transfer(0x1000200,15)==0x55aa1234,"16-32 MiB RAM readback failed");
        check(m.transfer(0x0000200,15)==low_word,"16-32 MiB RAM aliased 0-16 MiB");
        check(m.transfer(0x1000000,15)==0x12345678,"16 MiB boundary RAM readback failed");
        check(m.transfer(0x1fffffc,15)==0x89abcdef,"32 MiB top RAM readback failed");
        const unsigned io_before_high = m.io_cycles;
        for (const uint32_t addr : {0x10a0000u, 0x10b0000u, 0x10c0000u, 0x10f0000u}) {
            const uint32_t pattern = 0xa5000000u ^ addr;
            m.transfer(addr,15,true,pattern);
            check(m.transfer(addr,15)==pattern,"high RAM region misclassified as VGA/ROM");
        }
        check(m.io_cycles==io_before_high,"16-32 MiB RAM access reached VGA MMIO");
        check(m.transfer(0x2000000,15)==0xffffffff,"top of RAM aliased");
        m.rtl.pc=m.rtl.fetch_eip=0x9000; m.step(); m.step();
        m.rtl.hold=1;
        for (unsigned i=0; i!=60; ++i) m.step();    // a data refill, then an instruction refill
        check(m.rtl.idle && !m.rtl.av_read && !m.rtl.av_write,"DDR did not drain");
        std::cout<<"PASS PCP5 AT memory, ROM, A20, VGA byte lanes, DMA, grant drain\n";
    } catch (const std::exception& error) {
        std::cerr<<"FAIL "<<error.what()<<"\n"; return 1;
    }
}

// SPDX-License-Identifier: MIT
#include "Vat_span_probe.h"
#include "span_fixture.h"
#include "span16_fixture.h"
#include <deque>
#include <array>
#include <map>

namespace {
enum class Delay { CachedSpan, BootProbe };
// A clock on which nothing retires is counted by what execute lacked. It
// waits for a load or a store; or it is empty, for the reason decode issued
// nothing the clocks before: bytes or a packet not fetched, an address
// register still in flight, a return or indirect transfer unresolved,
// packets dropped behind a branch, fault or code store, or a head that is
// another unit's (x87, string or sequencer), which the integer pipe drains
// for and refills after.
enum Cycle { Retire, Read, Write, X87Prepare, X87Wait, FetchBytes, FetchPacket,
             AddressWait, ControlWait, Dropped, OtherUnit, Other, CycleCount };
constexpr std::array<const char*,CycleCount> cycle_names{
    "retire", "read_request", "write_request", "x87_operand_setup", "x87_scheduler",
    "fetch_bytes_missing", "fetch_packet_missing",
    "address_in_flight", "control_unresolved", "packets_dropped", "other_unit_head", "other"
};
// pcp5_uv's gap_t.
enum Gap { NoGap, GapHeld, GapFetch, GapForeign, GapControl, GapAddress, GapDropped };
// One refill burst: the aligned group of cache lines the RAM unit reads.
constexpr unsigned group_lines=8, group_bytes=16*group_lines;
constexpr uint32_t span_base=0x10000000, directory=0x36000, identity_table=0x37000, span_tables=0x38000;
#ifndef PCP5_SPAN_MACHINE_HZ
#define PCP5_SPAN_MACHINE_HZ 61437908
#endif
constexpr unsigned reference_hz=PCP5_SPAN_MACHINE_HZ;
struct Capture {
    std::vector<uint32_t> entry, final, retired;
    std::vector<uint8_t> ram;
    unsigned reads=0, writes=0, stores=0, entry_clock=0;
    // An x87 instruction and the FXCH folded behind it retire together in either issue mode.
    unsigned fxch_pairs=0;
    std::array<unsigned,CycleCount> buckets{};
    std::map<uint32_t,unsigned> front_gaps;
    unsigned fetch_walks=0, data_walks=0, fetch_walk_cycles=0, data_walk_cycles=0;
    unsigned data_reads=0, data_writes=0, early_reads=0, avalon_wait_cycles=0, translated_fetch_cycles=0;
    // Loads sent from decode, and what execute made of their answers.
    unsigned early_sent=0, early_used=0, early_stale=0, early_missed=0;
};

template<Delay delay, bool span16_mode=false, bool paged=false, bool warm=false>
struct Machine : GuestMemory {
    Vat_span_probe rtl;
    static inline std::array<Capture,2> runs;
    static inline bool no_wait=false;
    Capture &record;
    bool paired, measuring=false, settling=false;
    bool armed=true;                // the timed window may open
    uint32_t entry_pc;
    unsigned cycles=0, issued=0, pairs=0, integer_during_fp=0;
    unsigned tick=0, return_at=0;
    // `mem` is the guest's memory as the CPU has stored it. `ddr` is what the
    // bus holds: the write-back data cache keeps a stored line until it is
    // evicted, so the two differ while the span runs.
    std::vector<uint8_t> ddr;
    std::deque<std::array<uint32_t,4>> beats;   // owed by the accepted burst, one a clock

    explicit Machine(bool enable, uint32_t entry=0xfffb, size_t bytes_of_ram=1u<<20)
        : record(runs[enable]), paired(enable), entry_pc(entry) {
        mem.resize(bytes_of_ram);
        // The small reset stub installs a GDT and enters protected mode.
        cursor=0xffff0; bytes({0xea,0,0,0,0xf0});
        cursor=0xf0000;
        bytes({0xfa,0x0f,0x01,0x16,0,2,0x0f,0x20,0xc0,0x0c,1,0x0f,0x22,0xc0,
               0x66,0xea,0x00,0x08,0,0,8,0});
        cursor=0x200; bytes({paged ? uint8_t(39) : uint8_t(23),0,0,3,0,0});
        cursor=0x308; bytes({0xff,0xff,0,0,0,0x9a,0xcf,0,0xff,0xff,0,0,0,0x92,0xcf,0});
        cursor=0x800;
        if constexpr (paged) {
            // Match the P5 game's common CS/DS/SS base and 4 KiB paging
            // (CR4.PSE=0). Map only the stub and the captured span's pages.
            // Keep the synthetic physical offsets for the paired flat control.
            word(directory,identity_table|0x23);
            word(identity_table,0x63); // old CS stub and GDT at linear 0
            for (auto page : {0u,0x1000u,0x8000u,0x11000u,0x60000u,0xe0000u,0xe3a000u,0xed8000u}) {
                const auto linear=span_base+page;
                const auto table=span_tables+((linear-span_base)>>22)*0x1000;
                word(directory+(linear>>22)*4,table|0x23);
                // Preset A/D as in a loaded scene. The TLB still walks
                // when it first sees one of these translations.
                word(table+((linear>>12)&1023)*4,page|0x63);
            }
            mov(0,directory); bytes({0x0f,0x22,0xd8}); // MOV CR3,EAX
            mov(0,0xe0000011); bytes({0x0f,0x22,0xc0}); // CR0.PG, then far jump
            bytes({0xea,0x00,0x09,0,0,0x18,0});
            cursor=0x318;
            bytes({0xff,0x0e,0,0,0,0x9a,0xc0,0x10,0xff,0xff,0,0,0,0x92,0xcf,0x10});
            cursor=0x900;
        }
        mov(0,paged ? 0x20 : 0x10); bytes({0x8e,0xd8,0x8e,0xc0,0x8e,0xd0});
        mov(0,1); bytes({0x85,0xc0}); mov(0,0); mov(2,0);
        bytes({0xe9}); imm(0u-(cursor+4));
        cursor=0;

        rtl.pair_enable=0; rtl.debug_reg=0;
        rtl.reset=1; step(); rtl.reset=0;
    }

    std::vector<uint32_t> state() {
        std::vector<uint32_t> result{rtl.pc,rtl.eflags,rtl.fp_control,rtl.fp_status,rtl.fp_valid};
        for (unsigned r=0;r<8;++r) {
            rtl.debug_reg=r; rtl.eval();
            result.push_back(rtl.debug_data);
            if (rtl.fp_valid&(1u<<r))
                for (unsigned i=0;i<3;++i) result.push_back(rtl.fp_value[i]);
        }
        return result;
    }

    void step() {
        rtl.clk=0;
        if (!measuring && armed && rtl.flat_active && rtl.guest_eip==entry_pc) {
            record.entry=state();
            record.entry_clock=tick;
            measuring=true;
            rtl.pair_enable=paired;
        }
        // Same backpressure patterns as cache_tb and bochs5_boot_tb, both
        // returning an accepted read's first beat three clocks later.
        // Anchor the timed window's wait phase, not the synthetic setup's
        // duration. Changing fetch or paging can change the setup duration.
        const unsigned phase=span16_mode && measuring ? tick-record.entry_clock : tick;
        rtl.av_wait=!no_wait && (delay==Delay::CachedSpan ? phase%7<2 : phase%5==1);
        rtl.av_rvalid=!beats.empty() && return_at<=tick;
        if (rtl.av_rvalid) {
            for (unsigned i=0;i<4;++i) rtl.av_rdata[i]=beats.front()[i];
            beats.pop_front();
        }
        rtl.eval();
        const bool pending=rtl.fp_busy;
        Cycle idle=Other;
        const uint32_t sampled_eip=rtl.guest_eip;
        if constexpr (span16_mode) if (measuring) {
            check(bool(rtl.cr0&0x80000000u)==paged,"unexpected paging state in timed span");
            if constexpr (paged) {
                check(rtl.cr3==directory && rtl.pc==span_base+sampled_eip,"wrong paged span context");
                if (rtl.fetch_translation_hit) {
                    check((rtl.fetch_phys&~15u)==(rtl.fetch_eip&~15u),"paged span fetch did not translate to its physical page");
                    ++record.translated_fetch_cycles;
                }
                if (rtl.data_valid)
                    check(rtl.data_address>=span_base && rtl.data_address<span_base+mem.size(),
                          "paged span data request is outside the mapped segment");
            }
            if (rtl.page_walk_launch) ++(rtl.page_walk_fetch ? record.fetch_walks : record.data_walks);
            if (rtl.page_walk) ++(rtl.page_walk_fetch ? record.fetch_walk_cycles : record.data_walk_cycles);
            // One reply may answer two transfers in the same line.
            if (rtl.data_done)
                (rtl.data_valid && rtl.data_write ? record.data_writes : record.data_reads)+=rtl.data_pair ? 2 : 1;
            if (rtl.early_read_hit) ++record.early_reads;
            record.early_sent+=rtl.early_sent; record.early_used+=rtl.early_used;
            record.early_stale+=rtl.early_stale; record.early_missed+=rtl.early_missed;
            if (rtl.av_wait && (rtl.av_read || rtl.av_write)) ++record.avalon_wait_cycles;

            const auto need=std::max(1u,unsigned(rtl.decode_need));
            if (rtl.execute_waits) idle=rtl.execute_stores ? Write : Read;
            else if (rtl.data_valid) idle=rtl.data_write ? Write : Read;
            else if (rtl.x87_prepare) idle=X87Prepare;
            else if (rtl.x87_wait) idle=X87Wait;
            else if (rtl.execute_empty) switch (rtl.execute_gap) {
                case GapFetch: idle=rtl.decode_bytes<need && rtl.fetch_bytes<need ? FetchBytes : FetchPacket; break;
                case GapAddress: idle=AddressWait; break;
                case GapControl: idle=ControlWait; break;
                case GapDropped: idle=Dropped; break;
                case GapForeign: idle=OtherUnit; break;
                default: break;
            }
        }
        check(!rtl.mmio_valid && !rtl.io_valid,"span reached a peripheral");
        if (!rtl.reset && ddr.empty()) ddr=mem; // the fixture is complete before the first clock out of reset
        if (!rtl.av_wait && (rtl.av_read || rtl.av_write)) {
            check(rtl.av_read!=rtl.av_write,"simultaneous Avalon read/write");
            check(rtl.av_address>=0x3400000 && rtl.av_address-0x3400000<mem.size()/16,"access outside guest DDR window");
            const unsigned at=(rtl.av_address-0x3400000)<<4;
            if (rtl.av_read) {
                check(beats.empty(),"second outstanding DDR read");
                check(rtl.av_burst==group_lines && at%group_bytes==0 && at+group_bytes<=mem.size(),"refill is not one aligned group");
                for (unsigned n=0;n<rtl.av_burst;++n) {
                    beats.emplace_back();
                    for (unsigned i=0;i<16;++i) beats.back()[i/4]|=uint32_t(ddr.at(at+16*n+i))<<(8*(i%4));
                }
                return_at=tick+3;
                if (measuring) ++record.reads;
            } else {
                for (unsigned i=0;i<16;++i)
                    if (rtl.av_be&(1u<<i)) ddr.at(at+i)=rtl.av_wdata[i/4]>>(8*(i%4));
                if (measuring || settling) ++record.writes;
            }
        }
        if (rtl.store_event) {
            const unsigned at=rtl.store_line<<4;
            check(at+16<=mem.size(),"store outside guest memory");
            for (unsigned i=0;i<16;++i)
                if (rtl.store_be&(1u<<i)) mem[at+i]=rtl.store_wdata[i/4]>>(8*(i%4));
            if (measuring || settling) ++record.stores;
        }
        rtl.clk=1; rtl.eval();
        if constexpr (span16_mode) if (measuring) {
            ++record.buckets[rtl.retire_count ? Retire : idle];
            if (!rtl.retire_count && idle==FetchPacket) ++record.front_gaps[sampled_eip];
        }
        if (measuring && rtl.retire_count) {
            record.retired.push_back(rtl.retire_pc0);
            if (rtl.retire_count==2) record.retired.push_back(rtl.retire_pc1);
            const uint8_t op=mem.at(rtl.retire_pc0);
            if (pending && (op&0xf8)!=0xd8 && op!=0x9b) integer_during_fp+=rtl.retire_count;
        }
        issued+=rtl.retire_count; pairs+=rtl.retire_count==2;
        if (measuring && rtl.retire_count==2 && rtl.retire_fxch) ++record.fxch_pairs;
        ++tick; ++cycles;
        rtl.clk=0; rtl.eval();
    }

    // A paged store is acknowledged from the write holding register, so the
    // span's last one may still be waiting for the bus when the span ends.
    // No later store can pass it, and it is one of the span's DDR writes.
    void settle_store() {
        check(!measuring,"the timed span is still open");
        settling=true;
        for (unsigned i=0;i<100 && rtl.store_detached;++i) step();
        settling=false;
        check(!rtl.store_detached,"an acknowledged store never reached the bus");
    }

    void run() {
        for (unsigned i=0;i<10000;++i) {
            step();
            if (rtl.stopped && !rtl.fp_busy) {
                check(!record.entry.empty() && rtl.stop_reason==1,"unexpected AT span termination");
                record.final=state(); record.ram=mem;
                return;
            }
        }
        throw std::runtime_error("AT span timeout at "+std::to_string(rtl.pc));
    }
};

template<bool paged,bool warm>
void measure16(const std::vector<uint8_t>& exe,bool no_wait) {
    using M=Machine<Delay::CachedSpan,true,paged,warm>;
    M::no_wait=no_wait;
    const auto scalar=span16::run<M>(exe,false,warm), paired=span16::run<M>(exe,true,warm);
    check(M::runs[0].entry==M::runs[1].entry && M::runs[0].entry_clock==M::runs[1].entry_clock,
          "16-pixel scalar and paired setup differ");
    check(scalar.pairs==M::runs[0].fxch_pairs && paired.pairs>M::runs[1].fxch_pairs &&
          M::runs[0].fxch_pairs==M::runs[1].fxch_pairs,"16-pixel issue mode incorrect");
    auto row=[no_wait](const char* mode,const SpanResult& time,const Capture& data) {
        unsigned sum=0;
        for (auto n:data.buckets) sum+=n;
        check(time.clocks==sum && data.buckets[Retire]+time.pairs==time.issued,"incomplete cycle accounting");
        check(data.data_reads==67 && data.data_writes==30,"16-pixel data requests differ from Pentium");
        check(paged ? data.translated_fetch_cycles && (warm || data.data_walks) : !data.fetch_walks && !data.data_walks,
              "span did not exercise the requested translation path");
        std::cout<<"{\"benchmark\":\""<<(warm ? "quake_at_span16_warm" : "quake_at_span16")<<"\",\"paging\":"<<(paged ? "true" : "false")
                 <<",\"no_avalon_backpressure\":"<<(no_wait ? "true" : "false")
                 <<",\"clock_hz\":"<<reference_hz<<",\"mode\":\""<<mode<<"\",\"clocks\":"<<time.clocks
                 <<",\"retirements\":"<<time.issued<<",\"pairs\":"<<time.pairs<<",\"fxch_pairs\":"<<data.fxch_pairs<<",\"pixels\":16"
                 <<",\"integer_during_x87\":"<<time.overlap<<",\"ddr_reads\":"<<data.reads<<",\"ddr_writes\":"<<data.writes<<",\"stores\":"<<data.stores
                 <<",\"avalon_wait_cycles\":"<<data.avalon_wait_cycles
                 <<",\"data_reads\":"<<data.data_reads<<",\"data_writes\":"<<data.data_writes
                 <<",\"early_reads\":"<<data.early_reads
                 <<",\"early_loads\":{\"sent\":"<<data.early_sent<<",\"used\":"<<data.early_used
                 <<",\"behind_store\":"<<data.early_stale<<",\"no_hit\":"<<data.early_missed<<"}"
                 <<",\"fetch_walks\":"<<data.fetch_walks
                 <<",\"data_walks\":"<<data.data_walks<<",\"fetch_walk_cycles\":"<<data.fetch_walk_cycles
                 <<",\"data_walk_cycles\":"<<data.data_walk_cycles
                 <<",\"translated_fetch_cycles\":"<<data.translated_fetch_cycles<<",\"cycle_buckets\":{";
        for (unsigned i=0;i<CycleCount;++i)
            std::cout<<(i ? ",\"" : "\"")<<cycle_names[i]<<"\":"<<data.buckets[i];
        std::cout<<"},\"fetch_packet_gap_eips\":"<<data.front_gaps.size()<<"}\n";
    };
    row("scalar",scalar,M::runs[0]); row("paired",paired,M::runs[1]);
}

template<Delay delay>
void measure(const std::vector<uint8_t>& exe, const char *label) {
    using M=Machine<delay>;
    const auto scalar=quake_span<M>(exe,false), paired=quake_span<M>(exe,true);
    const auto &s=M::runs[0], &p=M::runs[1];
    check(s.entry==p.entry && s.entry_clock==p.entry_clock,"AT span entry or Avalon phase differs");
    check(s.final==p.final && s.ram==p.ram,"AT span final register or memory mismatch");
    check(s.retired==p.retired && s.retired.size()==scalar.issued && scalar.issued==paired.issued,
          "AT span retirement stream differs");
    if (paired.clocks>=scalar.clocks) std::cerr<<label<<": "<<paired.clocks<<" clocks paired, "<<scalar.clocks<<" scalar\n";
    check(scalar.pairs==s.fxch_pairs && paired.pairs>p.fxch_pairs && s.fxch_pairs==p.fxch_pairs &&
          paired.clocks<scalar.clocks,"AT span pairing regression");
    auto row=[&](const char *mode,const SpanResult &result,const Capture &capture) {
        std::cout<<"{\"benchmark\":\"quake_at_span\",\"delay\":\""<<label<<"\",\"mode\":\""<<mode
                 <<"\",\"clocks\":"<<result.clocks<<",\"retirements\":"<<result.issued<<",\"pairs\":"<<result.pairs
                 <<",\"fxch_pairs\":"<<capture.fxch_pairs
                 <<",\"integer_during_x87\":"<<result.overlap<<",\"ddr_reads\":"<<capture.reads
                 <<",\"ddr_writes\":"<<capture.writes<<",\"pixels\":16}\n";
    };
    row("scalar",scalar,s); row("paired",paired,p);
}
}

int main(int argc,char **argv) {
    try {
        check(argc==2 || ((argc==3 || (argc==4 && std::string(argv[3])=="--no-wait")) &&
                         (std::string(argv[2])=="--span16" || std::string(argv[2])=="--span16-flat")),
              "supply pinned Quake DOS executable and optional --span16 or --span16-flat, then --no-wait");
        std::ifstream file(argv[1],std::ios::binary);
        check(file.is_open(),"unable to read Quake DOS executable");
        const std::vector<uint8_t> exe{std::istreambuf_iterator<char>(file),{}};
        if (argc>=3) {
            // The cold lines come first; the warm pass follows as a second metric.
            if (std::string(argv[2])=="--span16") { measure16<true,false>(exe,argc==4); measure16<true,true>(exe,argc==4); }
            else { measure16<false,false>(exe,argc==4); measure16<false,true>(exe,argc==4); }
            return 0;
        }
        measure<Delay::CachedSpan>(exe,"cache_span");
        measure<Delay::BootProbe>(exe,"boot_probe");
    } catch (const std::exception &e) {
        std::cerr<<"FAIL "<<e.what()<<'\n'; return 1;
    }
}

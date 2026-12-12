#include "gapc_read.hpp"
#include <cassert>
#include <string_view>
struct Io {
    std::array<std::uint32_t,256> words{};
    std::array<std::uint32_t,gapc::joined_stream_words-2> joined{};
    std::array<std::uint32_t,2> overlaps{};
    bool pinned=false;
    std::uint32_t extension=0x56425431;
    unsigned index, releases=0, ops=0, cursor=0, stream_word=0, cursor_report=0;
    void write(std::uint32_t reg,std::uint32_t value) {
        assert(reg==0x2c && (value>>8)==0x474350);
        index=value&255;
        if(index==0xb1) pinned=words[index]!=0;
        if(index==0xb2) { releases++; pinned=false; }
        if(index==0x8c) { cursor_report=cursor; cursor=0; }
        if(index==0x8d) {
            stream_word=cursor<2 ? overlaps[cursor] : joined.at(cursor-2);
            cursor++;
        }
        ops++;
    }
    std::uint32_t read(std::uint32_t reg) {
        assert(reg==0x30);
        ops++;
        if(index==0x8c) return cursor_report;
        if(index==0x8d) return stream_word;
        if(index==0xb7 && !pinned) return extension;
        return words[index];
    }
    void valid() {
        words.fill(0); joined.fill(0); overlaps.fill(0); releases=ops=cursor=0;
        pinned=false; extension=0x56425431;
        words[0xb0]=0x47504a32;
        words[0xb1]=words[0xb3]=1;
        words[0xb4]=words[0xb5]=words[0xb7]=1;
        words[0xb6]=100;words[0xb9]=200;words[0xc0]=200;joined[0]=200;
        joined[192+12]=200; joined[240]=200;
        overlaps[0]=2;words[0xc8]=1;words[0xcc]=1;words[0xcd]=1;
        joined[252]=1; joined[253]=2; joined[257]=200;
    }
};
struct HealthIo {
    std::array<std::uint32_t,5> words{0x0002000au,0x00010003u,4,8,2};
    std::uint32_t stamp=0x47440001u;
    unsigned index=0, cursor=0, changed_sweeps=0;
    bool change_each_sweep=false, reset_during_sweep=false;

    void write(std::uint32_t reg, std::uint32_t value) {
        // No pin or transport-drop selector during a health sweep.
        assert(reg==0x2c && (value>>8)==0x474350);
        index=value&255;
        assert(index==0x8c || index==0x8d);
        if (index==0x8c) {
            if (cursor && reset_during_sweep) { ++stamp; reset_during_sweep=false; }
            if (cursor && (change_each_sweep || changed_sweeps)) {
                ++words[0];
                if (changed_sweeps) --changed_sweeps;
            }
            cursor=0;
        }
    }
    std::uint32_t read(std::uint32_t reg) {
        assert(reg==0x30);
        if (index==0x8c) return stamp;
        assert(cursor < words.size());
        return words[cursor++];
    }
};

static void check_discard_counters() {
    HealthIo io;
    const gapc::DiscardTotals expected{10,2,3,1,4,8,2};
    const auto before=gapc::read_discard_counters(io);
    assert(before.epoch==1 && before.totals==expected);
    // A counter changing on the first read must be retried, not torn.
    io.changed_sweeps=1;
    const auto after=gapc::read_discard_counters(io);
    const gapc::DiscardTotals change{1,0,0,0,0,0,0};
    assert(gapc::discard_delta(before, after)==change);
    io.reset_during_sweep=true;
    const auto reset=gapc::read_discard_counters(io);
    assert(reset.epoch==2 && !gapc::discard_delta(after, reset));
    auto invalid=after;
    invalid.totals[1]=0xffff;
    assert(!gapc::discard_delta(before, invalid));
    invalid=after;
    invalid.totals[5]=0;
    assert(!gapc::discard_delta(before, invalid));
    invalid=after;
    invalid.epoch=0xffff;
    assert(!gapc::discard_delta(invalid, invalid));
    auto rejects=[](HealthIo legacy) {
        try {gapc::read_discard_counters(legacy);} catch (const std::runtime_error&) {return true;}
        return false;
    };
    HealthIo legacy, unstable, malformed;
    legacy.stamp=0;
    unstable.change_each_sweep=true;
    malformed.words[2]=0xffff0000u;
    assert(rejects(legacy) && rejects(unstable) && rejects(malformed));
}

struct FaultIo {
    std::array<std::uint32_t,8> words{0x0002000au,0x00010003u,4,8,2,0x47415831u,0,0};
    std::uint32_t stamp=0x47440001u;
    unsigned index=0, cursor=0, arm_writes=0, delay=1;
    bool pending=false, reset_on_arm=false, fail_on_arm=false, missing_ack=false;

    void write(std::uint32_t reg,std::uint32_t value) {
        assert(reg==0x2c && (value>>8)==0x474350);
        const auto cmd=value&255;
        if (cmd==0x8c) {
            if (pending && delay && !--delay && !missing_ack) {
                pending=false;
                if (reset_on_arm) ++stamp;
                words[6]=(words[6]&0xffff0000u)+0x10000u;
                if (fail_on_arm) { words[6]|=3; words[7]=0xa00224a2u; }
                else words[7]=0;
            }
            cursor=0;
        } else if (cmd==0xb3) {
            assert(index==0x8d && cursor==words.size()); // no incomplete or destructive command
            pending=true;
            ++arm_writes;
        } else assert(cmd==0x8d);
        index=cmd;
    }
    std::uint32_t read(std::uint32_t reg) {
        assert(reg==0x30);
        if (index==0x8c) return stamp;
        assert(index==0x8d && cursor<words.size());
        return words[cursor++];
    }
};

static void check_axi_failure() {
    FaultIo io;
    auto empty=gapc::read_axi_failure(io);
    assert(!io.arm_writes && !empty.arm && !empty.valid());
    io.fail_on_arm=true;
    const auto first=gapc::arm_axi_failure(io);
    assert(io.arm_writes==1 && first.epoch==1 && first.arm==1 && first.ordinal==3 && first.valid());
    assert(first.expected_tag()==2 && first.observed_tag()==10 && first.adapter_phase()==4 &&
           first.adapter_state()==4 && !first.shared_edge() && !first.at_done() && !first.cpu_sq());
    assert(std::string_view(first.expected_direction())=="read" &&
           std::string_view(first.observed_direction())=="read" && first.reasons()==4 && !first.adapter_faults());
    const gapc::AxiFailure sq{1,1,1,0x80047a88u}; // same WRAM SQ tag on both sides, no CPU kind
    assert(sq.valid() && sq.cpu_sq() && sq.shared_edge() && sq.adapter_phase()==2 && !sq.adapter_state());
    assert(sq.expected_tag()==8 && sq.observed_tag()==8 && sq.reasons()==8 && !sq.adapter_faults());
    assert(std::string_view(sq.expected_direction())=="write" && std::string_view(sq.observed_direction())=="write");
    assert(gapc::read_axi_failure(io)==first && io.arm_writes==1);
    io.delay=2; io.fail_on_arm=false;
    const auto rearmed=gapc::arm_axi_failure(io);
    assert(io.arm_writes==2 && rearmed.arm==2 && !rearmed.valid() && !rearmed.ordinal);
    auto refuses=[](FaultIo bad, unsigned arm_writes) {
        bool rejected=false;
        try {gapc::arm_axi_failure(bad);} catch (const std::runtime_error&) {rejected=true;}
        return rejected && bad.arm_writes==arm_writes;
    };
    FaultIo legacy, pinned, saturated, reset, invalid, unacknowledged;
    legacy.words[5]=0; pinned.stamp=98; saturated.words[6]=0xffff0000u;
    reset.reset_on_arm=true; invalid.words[7]=0x80000000u; unacknowledged.missing_ack=true;
    assert(refuses(legacy,0) && refuses(pinned,0) && refuses(saturated,0) && refuses(invalid,0));
    assert(refuses(reset,1) && refuses(unacknowledged,1));
}

int main() {
    static_assert(gapc::joined_stream_words==260);
    check_discard_counters();
    check_axi_failure();
    Io x;
    gapc::ReadMisses misses;
    x.valid();
    auto r=gapc::poll_once(x,misses);assert(r && r->holly_ticks==100 && x.releases==1 && x.ops==590);
    assert(r->routines[0].back()==200 && !r->routines[2].back());
    assert((r->timing==std::array<std::uint32_t,6>{1,2,0,0,0,200}));
    // Bad timestamps, source/count disagreement, wrong callback attribution
    // and a suffix that would leave more retires than slots before VBlank.
    for (auto values : {std::array<std::uint32_t,6>{0,2,0,0,0,0},
                        {2,3,0,0,0,199}, {1,201,0,0,0,200}, {1,0,2,0,0,200},
                        {1,2,0,1,0,200}, {1,2,0,0,1,199}, {3,2,0,0,0,199}}) {
        x.valid();
        std::copy(values.begin(),values.end(),x.joined.begin()+252);
        bool refused=false;
        try {gapc::poll_once(x,misses);} catch (const std::runtime_error&) {refused=true;}
        assert(refused && x.releases==1);
    }
    // A take before the final assertion is valid. Absence of an assertion
    // gives no suffix even if an earlier interrupt is still being serviced.
    x.valid(); x.words[0xc8]=0; x.joined[252]=x.joined[257]=0;
    assert(gapc::poll_once(x,misses));
    x.valid(); x.joined[252]=199; x.joined[257]=2;
    assert(gapc::poll_once(x,misses));
    x.valid(); x.joined.back()=1;
    bool stale=false;
    try {gapc::poll_once(x,misses);} catch (const std::runtime_error&) {stale=true;}
    assert(stale && x.releases==1);
    assert(misses.no_publication==0 && misses.lost_pin==0);
    gapc::LeaseCursor cursor;
    const auto running=0x10001u, changed_epoch=0x20001u;
    assert(cursor.accept(running,running,*r));
    assert(!cursor.accept(running,running,*r));
    auto after_reset=*r; // Epoch, ordinal and sequence can alias after reset.
    after_reset.lease=2;
    assert(!cursor.accept(running,changed_epoch,after_reset));
    assert(!cursor.accept(running,running&~1u,after_reset));
    assert(cursor.accept(running,running,after_reset));
    assert(!cursor.accept(running,running,*r));
    x.valid();x.words[0xb1]=0;assert(!gapc::poll_once(x,misses) && x.ops==6 && !x.releases);
    assert(misses.no_publication==1 && misses.lost_pin==0);
    x.valid();x.words[0xb3]=99;assert(!gapc::poll_once(x,misses) && x.releases==1);
    x.valid();x.words[0xb3]=0;x.words[0xc0]=0;
    assert(!gapc::poll_once(x,misses) && x.releases==1 && x.ops==590);
    assert(misses.no_publication==1 && misses.lost_pin==2);
    for (unsigned index:{0xb9u,0xc0u,0xc8u,0xcdu,0xb6u}) {
        x.valid();x.words[index]=1000;
        bool rejected=false;
        try {gapc::poll_once(x,misses);} catch (const std::runtime_error&) {rejected=true;}
        assert(rejected && x.releases==1);
    }
    // Same whole-gap total with a wrong CPU role or phase still rejects.
    for (unsigned moved : {1u,32u,48u,64u,128u}) {
        x.valid(); x.joined[0]=199; x.joined[moved]=1;
        bool rejected=false;
        try {gapc::poll_once(x,misses);} catch (const std::runtime_error&) {rejected=true;}
        assert(rejected && x.releases==1);
    }
    x.valid();
    x.words[0xb6]=18'500'000;
    x.words[0xc8]=11; x.words[0xca]=10;
    x.joined[252]=36'999'801; x.joined[253]=36'999'900; x.joined[255]=36'999'951;
    x.words[0xb9]=37'000'000; x.words[0xc0]=36'999'972; x.words[0xc2]=10; x.words[0xc7]=18;
    x.joined[0]=14'999'971; x.joined[2]=19; x.joined[6]=1; x.joined[32]=6; x.joined[54]=3;
    x.joined[64]=14'999'991; x.joined[64+33]=4; x.joined[64+54]=5;
    x.joined[128]=6'999'990; x.joined[128+63]=3; x.joined[128+54]=7;
    const std::array<std::uint32_t,48> tail{
        2,1,0,26, 13,1, 0,0, 0,0, 0,0, 14'999'957,0,0,0,
        0,1,4,4,  0,0, 7,2, 0,0, 0,0, 14'999'982,0,0,0,
        3,0,4,3,  0,0, 0,0, 8,3, 1,1, 6'999'977,0,0,0};
    std::copy(tail.begin(),tail.end(),x.joined.begin()+192);
    // A reply from before DONE, then a line crossing the second cut.
    const std::array<std::uint32_t,12> fills{14'999'999,0,1,0, 14'999'999,1,0,0, 6'999'999,0,0,1};
    std::copy(fills.begin(),fills.end(),x.joined.begin()+240);
    r=gapc::poll_once(x,misses);
    assert(r && x.releases==1);
    assert(r->routines[0][0]==14 && r->routines[0][1]==1);
    assert(r->routines[1][2]==9 && r->routines[1][3]==2);
    assert((r->routines[2]==std::array<std::uint32_t,9>{0,0,0,0,11,3,2,1,6'999'977}));
    // Keep the band sum intact while breaking the independent outside
    // total, reserved words or the non-wrapping body + entry sum.
    for (unsigned i:{3u,13u,14u,15u,4u}) {
        auto bad=x;
        bad.joined[192+12]--;
        bad.joined[192+i]++;
        if (i==4) {
            bad.joined[192+4]=0xffffffffu;
            bad.joined[192+5]=16;
        }
        bool refused=false;
        try {gapc::poll_once(bad,misses);} catch (const std::runtime_error&) {refused=true;}
        assert(refused && !bad.pinned);
    }
    assert(r->joined_cpu[0][0]==14'999'991);
    assert((r->activity[0]==std::array<std::uint32_t,6>{20,14'999'971,1,0,1,0}));
    assert(r->activity[1][3]==1 && r->activity[2][5]==1);
    // A net change of one across the gap still fails if a band boundary
    // would require two concurrent fills.
    x.joined[244]--; x.joined[245]++;
    bool impossible=false;
    try {gapc::poll_once(x,misses);} catch (const std::runtime_error&) {impossible=true;}
    assert(impossible && x.releases==2);
    assert(r->joined_cpu[0][gapc::joined_fp_wait]==6 && r->sh4_detail_cpu[0][0]==6);
    assert(r->joined_cpu[1][gapc::joined_fp_wait]==4 && r->sh4_detail_cpu[1][1]==4);
    assert(r->joined_cpu[2][gapc::joined_other_cpu]==10 && r->sh4_detail_cpu[2].back()==3);
    for (unsigned band=0; band<3; ++band)
        assert(std::equal(r->data_wait_cpu[band].begin(),r->data_wait_cpu[band].end(),tail.begin()+16*band));
    for (unsigned moved : {192u,195u,220u}) {
        x.valid(); x.joined[204]--; x.joined[moved]++;
        bool rejected=false;
        try {gapc::poll_once(x,misses);} catch (const std::runtime_error&) {rejected=true;}
        assert(rejected && x.releases==1); // same whole-gap total, wrong parent or band
    }
    x.valid(); x.joined[240]--; x.joined[244]++;
    bool wrong_band=false;
    try {gapc::poll_once(x,misses);} catch (const std::runtime_error&) {wrong_band=true;}
    assert(wrong_band && x.releases==1);
    for (unsigned signature : {0x47415043u,0x47504a31u}) {
        x.valid(); x.words[0xb0]=signature;
        bool old_rejected=false;
        try { gapc::poll_once(x,misses); } catch (const std::runtime_error&) { old_rejected=true; }
        assert(old_rejected && !x.releases && x.ops==2);
    }
    for (unsigned extension : {0x50494631u,0x4c504331u,0x50435231u}) { // PIF1, LPC1 and PCR1
        x.valid(); x.extension=extension;
        bool old_rejected=false;
        try {gapc::poll_once(x,misses);} catch (const std::runtime_error&) {old_rejected=true;}
        assert(old_rejected && !x.releases && x.ops==4);
    }
    assert(misses.no_publication==1 && misses.lost_pin==2);
}

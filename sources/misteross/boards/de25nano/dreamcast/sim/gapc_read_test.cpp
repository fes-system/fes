#include "gapc_read.hpp"
#include <cassert>
struct Io {
    std::array<std::uint32_t,256> words{};
    unsigned index, releases=0, ops=0, cursor=0, stream_word=0, cursor_report=0;
    void write(std::uint32_t reg,std::uint32_t value) {
        assert(reg==0x2c && (value>>8)==0x474350);
        index=value&255;
        if(index==0xb2) releases++;
        if(index==0x8c) { cursor_report=cursor; cursor=0; }
        if(index==0x8d) {
            stream_word=cursor<2 ? words[0x8c+cursor] : words[0x20+cursor-2];
            cursor++;
        }
        ops++;
    }
    std::uint32_t read(std::uint32_t reg) {
        assert(reg==0x30);
        ops++;
        if(index==0x8c) return cursor_report;
        if(index==0x8d) return stream_word;
        return words[index];
    }
    void valid() {
        words.fill(0); releases=ops=cursor=0;
        words[0xb0]=0x47504a31;
        words[0xb1]=words[0xb3]=1;
        words[0xb4]=words[0xb5]=words[0xb7]=1;
        words[0xb6]=100;words[0xb9]=200;words[0xc0]=200;words[0x20]=200;
        words[0x8c]=2;words[0xc8]=1;words[0xcc]=1;words[0xcd]=1;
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

int main() {
    check_discard_counters();
    Io x;
    gapc::ReadMisses misses;
    x.valid();
    auto r=gapc::poll_once(x,misses);assert(r && r->holly_ticks==100 && x.releases==1 && x.ops==264);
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
    x.valid();x.words[0xb1]=0;assert(!gapc::poll_once(x,misses) && x.ops==4 && !x.releases);
    assert(misses.no_publication==1 && misses.lost_pin==0);
    x.valid();x.words[0xb3]=99;assert(!gapc::poll_once(x,misses) && x.releases==1);
    x.valid();x.words[0xb3]=0;x.words[0xc0]=0;
    assert(!gapc::poll_once(x,misses) && x.releases==1 && x.ops==264);
    assert(misses.no_publication==1 && misses.lost_pin==2);
    for (unsigned index:{0xb9u,0xc0u,0xc8u,0xcdu,0x8cu,0xb6u,0x20u,0x60u}) {
        x.valid();x.words[index]=1000;
        bool rejected=false;
        try {gapc::poll_once(x,misses);} catch (const std::runtime_error&) {rejected=true;}
        assert(rejected && x.releases==1);
    }
    // Same whole-gap total with a wrong CPU role or phase still rejects.
    for (unsigned moved : {0x21u,0x40u,0x60u}) {
        x.valid(); x.words[0x20]=199; x.words[moved]=1;
        bool rejected=false;
        try {gapc::poll_once(x,misses);} catch (const std::runtime_error&) {rejected=true;}
        assert(rejected && x.releases==1);
    }
    x.valid();
    x.words[0xb6]=18'500'000;
    x.words[0xb9]=x.words[0xc0]=37'000'000;
    x.words[0x20]=x.words[0x40]=15'000'000; x.words[0x60]=7'000'000;
    assert(gapc::poll_once(x,misses) && x.releases==1);
    x.valid(); x.words[0xb0]=0x47415043;
    bool old_rejected=false;
    try { gapc::poll_once(x,misses); } catch (const std::runtime_error&) { old_rejected=true; }
    assert(old_rejected && !x.releases);
    assert(misses.no_publication==1 && misses.lost_pin==2);
}

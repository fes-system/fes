#pragma once
#include <algorithm>
#include <array>
#include <cstdint>
#include <optional>
#include <stdexcept>

namespace gapc {
inline constexpr unsigned band_slots=15'000'000;
inline constexpr std::array<const char*,32> joined_names{
    "retire", "sleep", "fpu_wait", "sq_wait", "pio_wait", "other_fetch_wait", "other_cpu",
    "ifetch_bridge", "ifetch_pregrant", "ifetch_address", "ifetch_axi_first",
    "ifetch_post_r", "ifetch_adapter_tail",
    "operand_read_bridge", "operand_read_pregrant", "operand_read_address",
    "operand_read_axi_first", "operand_read_post_r", "operand_read_adapter_tail",
    "operand_read_cpu_tail",
    "victim_bridge", "victim_pregrant", "victim_address", "victim_write_data",
    "victim_axi_b", "victim_post_b",
    "store_bridge", "store_grant_address", "store_write_data", "store_axi_b", "store_post_b",
    "decode_execute",
};
struct Record {
    std::uint32_t ordinal, done_request, holly_ticks, sequence, lease, dropped;
    std::array<std::uint32_t, 8> owner_cpu_slots{}; // each two slots represent one Holly edge
    std::array<std::uint32_t, 8> exclusive_cpu{};
    std::array<std::uint32_t, 8> events{};
    std::array<std::uint32_t, 2> overlaps_cpu_slots{};
    std::array<std::array<std::uint32_t, joined_names.size()>,3> joined_cpu{};
};
struct ReadMisses {
    std::uint32_t no_publication=0, lost_pin=0;
};
// Leases are monotonic within the loaded image, including logical resets.
class LeaseCursor {
public:
    bool accept(std::uint32_t before, std::uint32_t after, const Record& result) {
        if (!(before&1) || !(after&1) || (before>>16)!=(after>>16) || result.lease<=last_)
            return false;
        last_=result.lease;
        return true;
    }
private:
    std::uint32_t last_=0;
};

enum CpuBucket : unsigned {
    Retired, Sleep, FpWait, TaSqWait, CpuOperandWram,
    CpuPioSendBackpressure, FetchWait, Unclassified
};
constexpr CpuBucket coarse_join(unsigned bucket) {
    if (bucket<=3) return static_cast<CpuBucket>(bucket);
    if (bucket==4) return CpuPioSendBackpressure;
    if (bucket==5 || (bucket>=7 && bucket<=12)) return FetchWait;
    if (bucket>=13 && bucket<=30) return CpuOperandWram;
    return Unclassified;
}
template<class Mmio> void verify_aperture(Mmio& io) {
    io.write(0x2c, 0x474350b0);
    if (io.read(0x30)!=0x47504a31)
        throw std::runtime_error("not the exact diagnostic aperture");
}
template<class Mmio> std::optional<Record> poll_once(Mmio& io, ReadMisses& misses) {
    verify_aperture(io);
    auto read = [&](std::uint32_t i) {
        io.write(0x2c, 0x47435000 | i);
        return io.read(0x30);
    };
    Record r{};
    r.lease=read(0xb1);
    if (!r.lease) {
        ++misses.no_publication;
        return std::nullopt;
    }
    bool released=false;
    try {
        r.ordinal=read(0xb4);
        r.done_request=read(0xb5);
        r.holly_ticks=read(0xb6);
        r.sequence=read(0xb7);
        std::uint64_t own=0, cpu=0, wram=0;
        bool invalid_bins=false;
        for(unsigned i=0;i<8;i++) {
            r.owner_cpu_slots[i]=read(0xb8+i);
            r.exclusive_cpu[i]=read(0xc0+i);
            r.events[i]=read(0xc8+i);
            own+=r.owner_cpu_slots[i];
            cpu+=r.exclusive_cpu[i];
            if (i>=1 && i<=5) wram+=r.owner_cpu_slots[i];
            invalid_bins |= (r.owner_cpu_slots[i]&1) ||
                            (r.events[i]>(i<4 ? r.holly_ticks : 2ull*r.holly_ticks));
        }
        invalid_bins|=read(0x8c)!=0;
        r.overlaps_cpu_slots[0]=read(0x8d);
        r.overlaps_cpu_slots[1]=read(0x8d);
        std::array<std::uint64_t,8> folded{};
        std::uint64_t remaining=2ull*r.holly_ticks;
        for (unsigned band=0; band<r.joined_cpu.size(); ++band) {
            std::uint64_t sum=0;
            for (unsigned bucket=0; bucket<joined_names.size(); ++bucket) {
                const auto slots=read(0x8d);
                r.joined_cpu[band][bucket]=slots;
                sum+=slots;
                folded[coarse_join(bucket)]+=slots;
            }
            const auto need=band==2 ? remaining : std::min<std::uint64_t>(remaining,band_slots);
            invalid_bins|=sum!=need;
            remaining-=need;
        }
        for (unsigned i=0;i<folded.size();++i)
            invalid_bins|=folded[i]!=r.exclusive_cpu[i];
        invalid_bins|=read(0x8c)!=2+r.joined_cpu.size()*joined_names.size();
        const auto still_held = read(0xb3);
        r.dropped=read(0xb2);
        released=true;
        // An expired or reset lease can make later words zero or stale.
        // Discard them before judging whether a complete record is malformed.
        if (still_held!=r.lease) {
            ++misses.lost_pin;
            return std::nullopt;
        }
        if (invalid_bins || !r.holly_ticks || r.holly_ticks>50'000'000 ||
            own!=2ull*r.holly_ticks || cpu!=own ||
            ((r.overlaps_cpu_slots[0]|r.overlaps_cpu_slots[1])&1) ||
            std::uint64_t(r.overlaps_cpu_slots[0])+r.overlaps_cpu_slots[1]>wram ||
            std::uint64_t(r.events[5])+r.events[6]>r.events[4])
            throw std::runtime_error("invalid snapshot totals");
        return r;
    } catch(...) {
        if (!released) { try { read(0xb2); } catch(...) {} }
        throw;
    }
}
}

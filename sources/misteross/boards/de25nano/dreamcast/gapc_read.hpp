#pragma once
#include <array>
#include <cstdint>
#include <optional>
#include <stdexcept>

namespace gapc {
struct Record {
    std::uint32_t ordinal, done_request, holly_ticks, sequence, lease;
    std::array<std::uint32_t, 8> owner_cpu_slots{}; // each two slots represent one Holly edge
    std::array<std::uint32_t, 8> exclusive_cpu{};
    std::array<std::uint32_t, 8> events{};
    std::array<std::uint32_t, 2> overlaps_cpu_slots{};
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
template<class Mmio> void verify_aperture(Mmio& io) {
    io.write(0x2c, 0x474350b0);
    if (io.read(0x30)!=0x47415043)
        throw std::runtime_error("not the exact diagnostic aperture");
}
template<class Mmio> std::optional<Record> poll_once(Mmio& io) {
    verify_aperture(io);
    auto read = [&](std::uint32_t i) {
        io.write(0x2c, 0x47435000 | i);
        return io.read(0x30);
    };
    Record r{};
    r.lease=read(0xb1);
    if (!r.lease)
        return std::nullopt;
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
        r.overlaps_cpu_slots[0]=read(0x8c);
        r.overlaps_cpu_slots[1]=read(0x8d);
        const auto still_held = read(0xb3);
        read(0xb2);
        released=true;
        // An expired or reset lease can make later words zero or stale.
        // Discard them before judging whether a complete record is malformed.
        if (still_held!=r.lease)
            return std::nullopt;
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

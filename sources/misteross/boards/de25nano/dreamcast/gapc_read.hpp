#pragma once
#include <algorithm>
#include <array>
#include <cstdint>
#include <optional>
#include <stdexcept>

namespace gapc {
inline constexpr unsigned band_slots=15'000'000;
inline constexpr std::array<unsigned,3> band_starts{0,75,150};
inline constexpr unsigned joined_fp_wait=2, joined_other_cpu=6;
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
inline constexpr std::array<const char*,32> sh4_detail_names{
    "fp_fsrra", "fp_ftrv", "fp_fipr", "fp_fmac", "fp_fmul", "fp_fadd", "fp_fsub", "fp_fdiv",
    "fp_fsqrt", "fp_fsca", "fp_fcmp", "fp_float", "fp_ftrc", "fp_fcnvsd", "fp_fcnvds", "fp_other",
    "core_issue_consume", "core_instruct_translate", "core_issue_control", "core_data_translate",
    "core_data_tlb", "core_data_request_modify", "core_data_wait_internal", "core_data_wait_external",
    "core_integer_result", "core_multiply_mac", "core_fp_setup", "core_fp_finish",
    "core_sq_internal", "core_exception_debug", "core_data_wait_queued", "core_other",
};
inline constexpr unsigned joined_band_words=joined_names.size()+sh4_detail_names.size();
inline constexpr unsigned core_data_wait_internal=16+6;
inline constexpr std::array<const char*,3> data_wait_names{
    "wait_cache_return", "wait_refill_handoff", "wait_request_setup",
};
// Shared RAM per band: 3 waits, complement, 4 (non-entry, entry)
// pairs, other outside retirements, 3 reserved zeros.
inline constexpr unsigned detail_band_words=16;
inline constexpr std::array<const char*,9> routine_names{
    "pc_8c141b96", "entry_8c141b96", "pc_8c155ab0", "entry_8c155ab0",
    "pc_8c126df4", "entry_8c126df4", "pc_8c1418ae", "entry_8c1418ae", "pc_other",
};
enum Activity : unsigned { Callback, Outside, Entries, FillStarted, FillCompleted, FillCancelled };
inline constexpr std::array<const char*,6> activity_names{
    "retire_callback", "retire_outside", "callback_entries",
    "ifill_started", "ifill_completed", "ifill_cancelled",
};
inline constexpr unsigned fill_band_words=activity_names.size()-FillStarted+1;
inline constexpr std::array<const char*,6> timing_names{
    "vblank_in_last_slot", "vblank_in_irq_slot", "vblank_in_shared_irq_slot",
    "vblank_in_w1c_slot", "vblank_in_retire_callback", "vblank_in_retire_outside",
};
inline constexpr unsigned joined_stream_words=2+timing_names.size()+band_starts.size()*(joined_band_words+detail_band_words+fill_band_words);
struct Record {
    std::uint32_t ordinal, done_request, holly_ticks, sequence, lease, dropped;
    std::array<std::uint32_t, 8> owner_cpu_slots{}; // each two slots represent one Holly edge
    std::array<std::uint32_t, 8> exclusive_cpu{};
    std::array<std::uint32_t, 8> events{};
    std::array<std::uint32_t,timing_names.size()> timing{};
    std::array<std::uint32_t, 2> overlaps_cpu_slots{};
    std::array<std::array<std::uint32_t, joined_names.size()>,band_starts.size()> joined_cpu{};
    std::array<std::array<std::uint32_t, sh4_detail_names.size()>,band_starts.size()> sh4_detail_cpu{};
    std::array<std::array<std::uint32_t, data_wait_names.size()>,band_starts.size()> data_wait_cpu{};
    std::array<std::array<std::uint32_t, activity_names.size()>,band_starts.size()> activity{};
    std::array<std::array<std::uint32_t, routine_names.size()>,band_starts.size()> routines{};
};
struct ReadMisses {
    std::uint32_t no_publication=0, lost_pin=0;
};

// Unpinned 8c/8d health stream. It doesn't acquire, release, or consume
// a publication. An old GPJ1 image has the same payload ID but no health ID.
inline constexpr std::array<const char*,7> discard_names{
    "writer_dones", "marker_discards", "axi_owner_discards", "sq_owner_discards",
    "histogram_discards", "marker_pairs", "histogram_completions",
};
using DiscardTotals = std::array<std::uint32_t, discard_names.size()>;
struct DiscardCounters {
    std::uint16_t epoch;
    DiscardTotals totals;
};

template<class Mmio> DiscardCounters read_discard_counters(Mmio& io) {
    auto read = [&](std::uint32_t index) {
        io.write(0x2c, 0x47435000 | index);
        return io.read(0x30);
    };
    std::optional<DiscardCounters> previous;
    for (unsigned attempt = 0; attempt < 4; ++attempt) {
        const auto stamp = read(0x8c);
        if ((stamp >> 16) != 0x4744)
            throw std::runtime_error("GPJ1 discard counters require the updated diagnostic and no pinned record");
        const auto first = read(0x8d), second = read(0x8d), third = read(0x8d);
        DiscardCounters current{static_cast<std::uint16_t>(stamp), {
            first & 0xffff, first >> 16, second & 0xffff, second >> 16, third & 0xffff,
            read(0x8d), read(0x8d),
        }};
        if (read(0x8c) != stamp) {
            previous.reset();
            continue;
        }
        if (third >> 16)
            throw std::runtime_error("invalid GPJ1 discard counter header");
        // All totals are nondecreasing within this short sweep. Two
        // identical sweeps mean the combined totals coexisted.
        if (previous && current.epoch == previous->epoch && current.totals == previous->totals)
            return current;
        previous = current;
    }
    throw std::runtime_error("unstable GPJ1 discard counter snapshot");
}

inline std::optional<DiscardTotals> discard_delta(const DiscardCounters& before, const DiscardCounters& after) {
    if (before.epoch != after.epoch || after.epoch == 0xffff)
        return std::nullopt;
    DiscardTotals out{};
    for (unsigned i = 0; i < out.size(); ++i) {
        // Saturated 16-bit totals and backwards/wrapped totals cannot
        // distinguish zero activity from an unmeasurable delta.
        if ((i < 5 && after.totals[i] >= 0xffff) || after.totals[i] < before.totals[i])
            return std::nullopt;
        out[i] = after.totals[i] - before.totals[i];
    }
    return out;
}

// First rejected CPU slot after an explicit arm. The tags are the private
// {owner token, kind} values, not the physical AXI bus ID.
struct AxiFailure {
    std::uint16_t epoch, arm, ordinal;
    std::uint32_t slot;
    bool valid() const { return slot >> 31; }
    unsigned expected_tag() const { return slot & 15; }
    unsigned observed_tag() const { return (slot >> 4) & 15; }
    unsigned adapter_phase() const { return (slot >> 8) & 7; }
    bool adapter_write() const { return (slot >> 11) & 1; }
    bool shared_edge() const { return (slot >> 12) & 1; }
    bool adapter_owned() const { return (slot >> 13) & 1; }
    bool cpu_sq() const { return (slot >> 14) & 1; }
    unsigned reasons() const { return (slot >> 15) & 63; }
    unsigned adapter_faults() const { return (slot >> 21) & 63; }
    unsigned adapter_state() const { return (slot >> 27) & 7; }
    bool at_done() const { return (slot >> 30) & 1; }
    const char* expected_direction() const {
        const auto kind=expected_tag() & 7;
        if (cpu_sq() || kind==3 || kind==4) return "write";
        if (kind==1 || kind==2) return "read";
        return "none";
    }
    const char* observed_direction() const {
        return !adapter_owned() ? "none" : adapter_write() ? "write" : "read";
    }
    bool operator==(const AxiFailure& rhs) const {
        return epoch==rhs.epoch && arm==rhs.arm && ordinal==rhs.ordinal && slot==rhs.slot;
    }
};

template<class Mmio> AxiFailure read_axi_failure(Mmio& io) {
    auto read = [&](std::uint32_t index) {
        io.write(0x2c, 0x47435000 | index);
        return io.read(0x30);
    };
    std::optional<AxiFailure> previous;
    for (unsigned attempt=0; attempt<4; ++attempt) {
        const auto stamp=read(0x8c);
        if ((stamp >> 16)!=0x4744)
            throw std::runtime_error("GPJ1 first AXI failure needs an unpinned diagnostic aperture");
        for (unsigned word=0; word<5; ++word) read(0x8d); // existing health words
        if (read(0x8d)!=0x47415831)
            throw std::runtime_error("GPJ1 first AXI failure needs the GAX1 extension");
        const auto identity=read(0x8d), slot=read(0x8d);
        AxiFailure current{static_cast<std::uint16_t>(stamp), static_cast<std::uint16_t>(identity>>16),
                           static_cast<std::uint16_t>(identity), slot};
        if (previous && *previous==current) {
            if (current.valid() ? !current.arm || !current.ordinal || !current.reasons()
                                : current.ordinal || current.slot)
                throw std::runtime_error("invalid GPJ1 first AXI failure record");
            // Leave the cursor at the deliberate arm position only after a
            // full, stable sweep. A normal health or CSV read never arms it.
            return current;
        }
        previous=current;
    }
    throw std::runtime_error("unstable GPJ1 first AXI failure snapshot");
}

template<class Mmio> AxiFailure arm_axi_failure(Mmio& io) {
    const auto previous=read_axi_failure(io);
    if (previous.epoch==0xffff || previous.arm==0xffff)
        throw std::runtime_error("GPJ1 first AXI failure epoch or arm saturated");
    io.write(0x2c, 0x474350b3);
    for (unsigned attempt=0; attempt<4; ++attempt) {
        const auto current=read_axi_failure(io);
        if (current.epoch!=previous.epoch || current.arm>previous.arm+1u || current.arm<previous.arm)
            break;
        if (current.arm==previous.arm+1u) return current;
    }
    throw std::runtime_error("GPJ1 first AXI failure arm not acknowledged");
}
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
// All event times are one-based CPU slots. An IRQ or clear may refer to a
// pending bit from before DONE, so do not impose an order on the four slots.
inline bool valid_timing(const Record& r) {
    const auto length=2ull*r.holly_ticks;
    const auto& t=r.timing;
    constexpr unsigned event_index[]={0,5,6,2};
    for (unsigned i=0;i<4;i++) {
        const auto count=r.events[event_index[i]];
        if ((!t[i])!=(!count) || t[i]>length || count>t[i]) return false;
        // Raw and W1C strobes occur only on the first CPU edge of a pair.
        if ((i==0 || i==3) && t[i] && (!(t[i]&1) || 2ull*count>1ull+t[i])) return false;
    }
    if (t[1] && t[1]==t[2]) return false;
    if (!t[0]) return !t[4] && !t[5];
    std::uint64_t callback=0, outside=0;
    for (const auto& band : r.activity) {
        callback+=band[Callback];
        outside+=band[Outside];
    }
    const auto suffix=std::uint64_t(t[4])+t[5];
    return t[4]<=callback && t[5]<=outside && suffix<=length-t[0]+1 &&
           callback+outside-suffix<t[0];
}
template<class Mmio> void verify_aperture(Mmio& io) {
    io.write(0x2c, 0x474350b0);
    if (io.read(0x30)!=0x47504a32)
        throw std::runtime_error("not the GPJ2 SH-4 detail aperture");
    io.write(0x2c, 0x474350b7); // unpinned capability, before acquiring the record
    if (io.read(0x30)!=0x56425431)
        throw std::runtime_error("GPJ2 VBlank timing requires the unpinned VBT1 extension");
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
                // The former FP and residual parent slots now refine retire.
                const bool callback=bucket==joined_fp_wait || bucket==joined_other_cpu;
                folded[callback ? Retired : coarse_join(bucket)]+=slots;
            }
            // Detail leaves replace two on-wire parents. Restore the original
            // CSV totals without counting these leaves twice in the budget.
            std::uint64_t fp_slots=0, core_slots=0;
            for (unsigned i=0; i<sh4_detail_names.size(); ++i) {
                const auto slots=read(0x8d);
                r.sh4_detail_cpu[band][i]=slots;
                (i<16 ? fp_slots : core_slots)+=slots;
                sum+=slots;
            }
            const auto need=band==2 ? remaining : std::min<std::uint64_t>(remaining,band_slots);
            invalid_bins|=sum!=need;
            if (sum==need) {
                auto& counts=r.activity[band];
                counts[Entries]=r.joined_cpu[band][joined_other_cpu]; // entry is a subset of callback
                counts[Callback]=r.joined_cpu[band][joined_fp_wait]+counts[Entries];
                counts[Outside]=r.joined_cpu[band][0];
                r.joined_cpu[band][0]+=counts[Callback];
                r.joined_cpu[band][joined_fp_wait]=static_cast<std::uint32_t>(fp_slots);
                r.joined_cpu[band][joined_other_cpu]=static_cast<std::uint32_t>(core_slots);
            }
            folded[FpWait]+=fp_slots;
            folded[Unclassified]+=core_slots;
            remaining-=need;
        }
        for (unsigned i=0;i<folded.size();++i)
            invalid_bins|=folded[i]!=r.exclusive_cpu[i];
        remaining=2ull*r.holly_ticks;
        for (unsigned band=0; band<band_starts.size(); ++band) {
            std::uint64_t internal=0;
            for (auto& slots : r.data_wait_cpu[band]) {
                slots=read(0x8d);
                internal+=slots;
            }
            const auto need=band==2 ? remaining : std::min<std::uint64_t>(remaining,band_slots);
            const auto complement=read(0x8d);
            auto& pcs=r.routines[band];
            std::uint64_t outside=0;
            for (unsigned i=0;i+1<pcs.size();i+=2) {
                const auto body=read(0x8d);
                pcs[i+1]=read(0x8d);
                outside+=std::uint64_t(body)+pcs[i+1];
                pcs[i]=body+pcs[i+1]; // CSV range total includes entry hits
            }
            pcs.back()=read(0x8d);
            outside+=pcs.back();
            for (unsigned i=data_wait_names.size()+1+pcs.size();i<detail_band_words;++i)
                invalid_bins|=read(0x8d)!=0;
            invalid_bins|=internal!=r.sh4_detail_cpu[band][core_data_wait_internal] ||
                          outside!=r.activity[band][Outside] || internal+outside+complement!=need;
            remaining-=need;
        }
        // The I-cache has at most one outstanding fill. It may already be
        // active at DONE or still be active at START. Across all cuts there
        // must be a single initial occupancy explaining every band.
        std::int64_t balance=0, low=0, high=0;
        remaining=2ull*r.holly_ticks;
        for (unsigned band=0; band<band_starts.size(); ++band) {
            auto& counts=r.activity[band];
            std::uint64_t total=read(0x8d); // no fill event on this CPU edge
            for (unsigned i=FillStarted;i<counts.size();++i) {
                counts[i]=read(0x8d);
                total+=counts[i];
            }
            const auto need=band==2 ? remaining : std::min<std::uint64_t>(remaining,band_slots);
            invalid_bins|=total!=need;
            remaining-=need;
            balance+=std::int64_t(counts[FillStarted])-counts[FillCompleted]-counts[FillCancelled];
            low=std::min(low,balance);
            high=std::max(high,balance);
        }
        invalid_bins|=high-low>1;
        for (auto& value : r.timing) value=read(0x8d);
        invalid_bins|=!valid_timing(r);
        invalid_bins|=read(0x8c)!=joined_stream_words;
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

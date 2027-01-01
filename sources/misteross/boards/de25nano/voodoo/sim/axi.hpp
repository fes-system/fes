// AXI memory model. Independently stall AW, W and AR, make writes visible
// only at B, and check each channel against the card-side accepted beat.
#pragma once
#include "Vfes_sst1_tb.h"
#include "trace.hpp"
#include <algorithm>
#include <deque>

constexpr unsigned width = 640, height = 480, surface = width * height;
constexpr unsigned fb_words = 2 * surface + 13 * 64 * 600;
constexpr uint16_t untouched = 0x5a5a;
using Memory = std::vector<uint16_t>;
constexpr unsigned bank = 4 * 1024 * 1024;
using Textures = std::vector<uint8_t>;

struct Axi {
    struct Beat {
        unsigned addr = 0, mask = 0;
        uint64_t due = 0;
        std::array<uint32_t, 8> data{};
        bool read = false;
    };

    Memory fb = Memory(fb_words, untouched);
    Textures texture = Textures(bank, 0xa5);
    // Keep the oracle in linear byte order. Expand each 32-byte
    // physical line into four segments of eight consecutive bytes.
    static unsigned linear(unsigned byte) {
        const unsigned block = byte / 1024;
        const unsigned column = (byte / 32) % 32;
        const unsigned row = (byte / 8) % 4;
        return block*1024 + row*256 + column*8 + byte%8;
    }
    struct Burst {
        uint64_t due;
        std::vector<Beat> beats;
    };
    std::deque<Burst> replies;
    std::deque<Beat> colour, depth;
    static bool is_z(unsigned addr) { return addr >= 4*surface && addr < bank; }
    bool sending_z = false;
    unsigned colour_runs = 0, depth_runs = 0, ar_during_write = 0, w_during_read = 0;
    unsigned count = 0, index = 0, bursts = 0, full_bursts = 0;
    Beat active, stalled;
    std::deque<Beat> reads;
    unsigned paired = 0, paired_z = 0;
    bool aw = false, w = false, ar = false, held = false;
    unsigned beats = 0, pixels = 0, upload_beats = 0, tex_reads = 0, dst_reads = 0;
    unsigned bus_stalls = 0, stalls = 0, peak = 0, aw_first = 0, w_first = 0;
    bool bad_b = false, bad_r = false, missing_last = false;

    bool idle() const { return !(aw || w || ar || !reads.empty()) && replies.empty() && colour.empty() && depth.empty(); }

    void reset() {
        replies.clear();
        reads.clear();
        colour.clear();
        depth.clear();
        aw = w = ar = held = false;
        bad_b = bad_r = missing_last = false;
    }

    void drive(Vfes_sst1_tb& d, uint64_t cycle, bool ready, uint32_t gates) const {
        d.awready = ready && (gates & 1);
        d.wready = ready && (gates & 2);
        d.arready = ready && (gates & 4);
        d.bvalid = !replies.empty() && replies.front().due <= cycle;
        d.bresp = bad_b ? 2 : 0;
        d.rvalid = !reads.empty() && reads.front().due <= cycle;
        if (d.rvalid) std::copy_n(reads.front().data.begin(), 8, &d.rdata[0]);
        d.rlast = !missing_last;
        d.rresp = bad_r ? 2 : 0;
    }

    void commit(const Beat& b) {
        if (b.addr >= bank) {
            ++upload_beats;
            for (unsigned i = 0; i < 8; ++i) {
                unsigned mask = (b.mask >> (4*i)) & 15;
                if (!mask) continue;
                for (unsigned j = 0; j < 4; ++j) if (mask & (1u<<j)) texture[linear(b.addr-bank + 4*i+j)] = b.data[i] >> (8*j);
            }
            return;
        }
        ++beats;
        for (unsigned lane = 0; lane < 16; ++lane) {
            unsigned mask = (b.mask >> (2*lane)) & 3;
            if (!mask) continue;
            if (mask != 3) throw std::runtime_error("partial RGB565 word");
            fb[b.addr/2 + lane] = b.data[lane/2] >> (16*(lane&1));
            ++pixels;
        }
    }

    void observe(Vfes_sst1_tb& d, uint64_t cycle, unsigned latency) {
        if (d.drained != idle() || d.mem_idle != (d.memory_ready && !d.mem_fault && idle()))
            throw std::runtime_error("incorrect memory drain signal");
        if (!aw && !w && (d.awvalid || d.wvalid)) sending_z = is_z(d.awaddr);
        auto& expected = sending_z ? depth : colour;
        if (!aw && !w && (d.awvalid || d.wvalid)) {
            count = d.awlen + 1;
            index = 0;
            if (count > 8 || expected.size() < count ||
                (d.awaddr & 4095) + 32*count > 4096)
                throw std::runtime_error("invalid write burst");
            aw = w = true;
            ++bursts;
            if (count > 1 && d.awaddr < bank) ++(sending_z ? depth_runs : colour_runs);
            full_bursts += count == 8;
            peak = std::max<unsigned>(peak, replies.size()+1);
            if (peak > 8) throw std::runtime_error("write credit overflow");
        }
        if (d.awvalid != aw || d.wvalid != w || d.arvalid != ar || d.rready != !reads.empty() || d.arlen)
            throw std::runtime_error("lost or extra AXI transaction");
        if ((aw && (d.awaddr != expected.front().addr || d.awlen+1u != count)) ||
            (ar && d.araddr != active.addr))
            throw std::runtime_error("AXI address mismatch");
        if (w) {
            const auto& beat = expected.at(index);
            if (beat.addr != expected.front().addr + 32*index || d.wlast != (index+1 == count) ||
                d.wstrb != beat.mask || !std::equal(beat.data.begin(), beat.data.end(), &d.wdata[0]))
                throw std::runtime_error("AXI burst payload mismatch");
        }
        if ((aw && !d.awready) || (w && !d.wready) || (ar && !d.arready)) ++bus_stalls;
        ar_during_write += ar && d.arready && (aw || w || !replies.empty());
        w_during_read += w && d.wready && (ar || !reads.empty());
        if (d.bvalid && d.bready) {
            if (!d.bresp) for (auto& beat : replies.front().beats) commit(beat);
            replies.pop_front();
        }
        if (d.rvalid && d.rready && d.rlast) reads.pop_front();
        if (ar && d.arready) {
            ar = false;
            if (!reads.empty()) {
                bool a = is_z(active.addr);
                check(reads.size() < 4, "too many outstanding card reads");
                bool all_z = true;
                for (const auto& earlier : reads) {
                    check(a || is_z(earlier.addr), "duplicate outstanding sampler read");
                    all_z &= is_z(earlier.addr);
                }
                if (a && all_z) ++paired_z;
                else ++paired;
            }
            active.due = cycle+1+latency;
            bool tmu = active.addr >= bank;
            if (tmu) ++tex_reads;
            else ++dst_reads;
            for (unsigned i = 0; i < 8; ++i) {
                if (tmu) active.data[i] = le32(&texture[linear(active.addr-bank + i*4)]);
                else {
                    unsigned index = active.addr/2 + i*2;
                    active.data[i] = fb[index] | (uint32_t(fb[index+1]) << 16);
                }
            }
            reads.push_back(active);
        }
        if (aw || w) {
            if (aw && w && d.awready != d.wready) {
                if (d.awready) ++aw_first;
                else ++w_first;
            }
            if (d.awready) aw = false;
            if (w && d.wready && ++index == count) w = false;
            if (!aw && !w) {
                replies.push_back({cycle+1+latency, {expected.begin(),expected.begin()+count}});
                expected.erase(expected.begin(),expected.begin()+count);
            }
        }

        if (held && (!d.mem_valid || stalled.read != d.mem_read || stalled.addr != d.mem_addr*32u ||
                     stalled.mask != d.mem_be || !std::equal(stalled.data.begin(), stalled.data.end(), &d.mem_data[0])))
            throw std::runtime_error("memory request changed while stalled");
        held = d.mem_valid && !d.mem_ready;
        if (!d.mem_valid) return;
        Beat request;
        request.read = d.mem_read;
        request.addr = d.mem_addr * 32;
        request.mask = d.mem_be;
        std::copy_n(&d.mem_data[0], 8, request.data.begin());
        if (held) {
            stalled = request;
            ++stalls;
            return;
        }
        if (d.fifo_only || !request.mask ||
            (request.addr < bank && request.addr >= fb.size()*2))
            throw std::runtime_error("invalid memory request");
        if (request.read) {
            if (request.mask != 0xffffffff || ar || reads.size() >= 4) throw std::runtime_error("invalid read");
            for (const auto& read : reads)
                check(read.addr != request.addr, "duplicate outstanding card read");
            auto conflict = [&](const auto& queue) {
                for (const auto& b : queue)
                    if (b.addr == request.addr) throw std::runtime_error("read overtook write");
            };
            conflict(colour);
            conflict(depth);
            for (const auto& burst : replies) conflict(burst.beats);
            active = request;
            ar = true;
        } else {
            for (const auto& read : reads)
                if (read.addr == request.addr) throw std::runtime_error("write overtook response");
            if (ar && active.addr == request.addr)
                throw std::runtime_error("write overtook read");
            (is_z(request.addr) ? depth : colour).push_back(request);
        }
    }
};

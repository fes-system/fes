// SPDX-License-Identifier: GPL-2.0-or-later
// Models the two memory ports visible outside the actual Qsys component.
// Independent AW and W stalls, ordered B, variable read latency and pauses
// between beats. No DUT internals or test-only frame buffer access.
#pragma once
#include "Vfes_de25_voodoo.h"
#include "trace.hpp"
#include <algorithm>
#include <deque>
#include <fstream>

using Dut = Vfes_de25_voodoo;
using Bytes = std::vector<uint8_t>;

inline Bytes load_file(const std::string& path) {
    std::ifstream in(path, std::ios::binary);
    check(in.good(), "cannot read " + path);
    return Bytes(std::istreambuf_iterator<char>(in), {});
}

struct Frame {
    Bytes rgb;
    explicit Frame(const std::string& ppm) : rgb(load_file(ppm)) {
        const std::string header = "P6\n640 480\n255\n";
        check(rgb.size() == header.size() + 640*480*3 &&
              std::equal(header.begin(), header.end(), rgb.begin()), "expected 640x480 P6 frame");
        rgb.erase(rgb.begin(), rgb.begin() + header.size());
    }

    uint32_t colour(unsigned x, unsigned y) const {
        auto p = &rgb[(y*640 + x)*3];
        return (uint32_t(p[0]) << 16) | (p[1] << 8) | p[2];
    }

    void compare(const char* plane, unsigned x, unsigned y, uint32_t actual, uint32_t expected) const {
        if (actual == expected) return;
        throw std::runtime_error(std::string(plane) + " mismatch at " + std::to_string(x) + "," +
                                 std::to_string(y) + " got " + std::to_string(actual) +
                                 " expected " + std::to_string(expected));
    }
};

struct Lpddr {
    struct WriteBeat {
        unsigned addr = 0, mask = 0, due = 0;
        std::array<uint32_t, 8> data{};
    };
    std::vector<WriteBeat> pending;
    unsigned write_base = 0, write_count = 0;
    bool old_last = false;
    unsigned old_awlen = 0;
    // Different from the standalone bench (0x5a and 0xa5). Images must
    // not depend on contents left by a previous user of the physical bank.
    Bytes bytes = Bytes(8 << 20, 0x36);
    std::deque<std::vector<WriteBeat>> writes;
    bool aw = false, w = false;
    bool stop_aw = false, stop_ar = false, stop_r = false;
    bool bad_r = false, short_r = false, bad_b = false;
    unsigned cycle = 0, seed = 0x3df12345;
    struct Read {
        unsigned address, remaining, due;
        bool scanning;
    };
    std::deque<Read> reads;
    unsigned bursts = 0, rendered = 0, returned = 0, first = 0;
    bool overlap = false;
    std::vector<unsigned> surfaces;
    bool ar_held = false, aw_held = false, w_held = false;
    unsigned old_ar = 0, old_len = 0, old_aw = 0, old_mask = 0;
    std::array<uint32_t, 8> old_data{};
    Lpddr() { std::fill(bytes.begin() + (4 << 20), bytes.end(), 0xc9); }

    bool idle() const { return !aw && pending.empty() && reads.empty() && writes.empty(); }

    void drive(Dut& d) {
        seed = seed * 1664525u + 1013904223u;
        d.fpga_ddr_awready = !stop_aw && (seed & 0x300u);
        d.fpga_ddr_wready = (seed & 0xc00u) != 0;
        d.fpga_ddr_arready = !stop_ar && (seed & 0x3000u);
        d.fpga_ddr_bvalid = !writes.empty() && writes.front().front().due <= cycle;
        d.fpga_ddr_bresp = bad_b ? 2 : 0;
        d.fpga_ddr_rvalid = !reads.empty() && reads.front().due <= cycle && !stop_r;
        d.fpga_ddr_rlast = !reads.empty() && (reads.front().remaining == 1 || short_r);
        d.fpga_ddr_rresp = bad_r ? 2 : 0;
        if (d.fpga_ddr_rvalid)
            for (unsigned i = 0; i < 8; ++i)
                d.fpga_ddr_rdata[i] = le32(&bytes[reads.front().address + i*4]);
    }

    void sample(const Dut& d) {
        ++cycle;
        if (!reads.empty() && reads.front().scanning && (aw || w || !writes.empty())) overlap = true;
        if (aw_held) check(d.fpga_ddr_awvalid && d.fpga_ddr_awaddr == old_aw &&
                           d.fpga_ddr_awlen == old_awlen, "dropped AW");
        if (ar_held) check(d.fpga_ddr_arvalid && d.fpga_ddr_araddr == old_ar &&
                           d.fpga_ddr_arlen == old_len, "changed AR");
        if (w_held) check(d.fpga_ddr_wvalid && d.fpga_ddr_wstrb == old_mask &&
                          d.fpga_ddr_wlast == old_last &&
                          std::equal(old_data.begin(), old_data.end(), &d.fpga_ddr_wdata[0]), "changed W");
        aw_held = d.fpga_ddr_awvalid && !d.fpga_ddr_awready;
        ar_held = d.fpga_ddr_arvalid && !d.fpga_ddr_arready;
        w_held = d.fpga_ddr_wvalid && !d.fpga_ddr_wready;
        old_awlen = d.fpga_ddr_awlen;
        old_last = d.fpga_ddr_wlast;
        old_aw = d.fpga_ddr_awaddr;
        check(!d.fpga_ddr_awvalid || old_aw < (4u<<20), "texture write on FBI port");
        check(!d.fpga_ddr_arvalid || d.fpga_ddr_araddr < (4u<<20), "texture read on FBI port");
        old_ar = d.fpga_ddr_araddr;
        old_len = d.fpga_ddr_arlen;
        old_mask = d.fpga_ddr_wstrb;
        if (w_held) std::copy_n(&d.fpga_ddr_wdata[0], 8, old_data.begin());

        if (d.fpga_ddr_bvalid && d.fpga_ddr_bready) {
            if (!d.fpga_ddr_bresp) for (const auto& beat : writes.front())
                for (unsigned i = 0; i < 32; ++i)
                    if ((beat.mask >> i) & 1)
                        bytes.at(beat.addr + i) = beat.data[i/4] >> (8*(i%4));
            rendered += writes.front().size();
            writes.pop_front();
        }
        if (d.fpga_ddr_awvalid && d.fpga_ddr_awready) {
            check(!aw && old_awlen < 8 && !(old_aw & 31) &&
                  (old_aw & 4095) + 32*(old_awlen+1) <= 4096 && old_aw < bytes.size(),
                  "invalid or overlapping AW");
            for (const auto& r : reads) if (!r.scanning)
                check(r.address < old_aw || r.address >= old_aw + 32*(old_awlen+1), "AW overtook read");
            write_base = old_aw;
            write_count = old_awlen+1;
            aw = true;
        }
        if (d.fpga_ddr_wvalid && d.fpga_ddr_wready) {
            check(!w && pending.size() < 8 && old_mask, "invalid or overlapping W");
            pending.emplace_back();
            std::copy_n(&d.fpga_ddr_wdata[0], 8, pending.back().data.begin());
            pending.back().mask = old_mask;
            w = old_last;
        }
        if (aw && w) {
            check(pending.size() == write_count, "wrong WLAST");
            for (unsigned i=0; i<write_count; ++i) pending[i].addr = write_base + 32*i;
            pending.front().due = cycle + 2 + (seed >> 28);
            writes.push_back(std::move(pending));
            pending.clear();
            aw = w = false;
            check(writes.size() <= 8, "too many outstanding writes");
        }
        if (d.fpga_ddr_arvalid && d.fpga_ddr_arready) {
            check(reads.size() < 5 && (old_len == 7 || old_len == 0) && !(old_ar & 31) &&
                  (old_ar & 4095) + 32*(old_len+1) <= 4096 && old_ar < bytes.size(),
                  "invalid AR or read overtook a write");
            bool scanning = old_len == 7;
            check(old_ar < (4<<20), "TMU read escaped to LPDDR");
            // The card may use all four credits for distinct depth beats,
            // or share them with the single destination colour reader.
            unsigned card_reads = 0;
            for (const auto& r : reads) {
                if (scanning) check(!r.scanning, "two scan bursts");
                else if (!r.scanning) {
                    check(++card_reads < 4, "fifth card read");
                    check(r.address != old_ar, "duplicate card read");
                    check(r.address >= 4*640*480 || old_ar >= 4*640*480, "two colour reads");
                }
            }
            if (!scanning) {
                check(!aw || old_ar < write_base || old_ar >= write_base + 32*write_count,
                      "read conflicts with pending AW");
                for (const auto& burst : writes)
                    for (const auto& beat : burst) check(beat.addr != old_ar, "AR overtook write");
            }
            if (scanning) {
                if (bursts % 2400 == 0) {
                    first = old_ar;
                    surfaces.push_back(first);
                }
                check((first == 0 || first == 614400) && old_ar == first + (bursts%2400)*256,
                      "wrong display surface or row address");
                ++bursts;
            }
            reads.push_back({old_ar, old_len+1, cycle + 3 + (seed >> 27), scanning});
        }
        if (d.fpga_ddr_rvalid && d.fpga_ddr_rready) {
            check(!reads.empty(), "unexpected read response");
            ++returned;
            auto& r = reads.front();
            if (d.fpga_ddr_rlast) reads.pop_front();
            else {
                --r.remaining;
                r.address += 32;
                r.due = cycle + (seed >> 30);
            }
        }
    }
};

struct Window {
    static constexpr unsigned grant = 0x31123000, base = grant + 0xa00000, slot = 0x200000;
    Bytes memory = Bytes(3*slot, 0xe7);
    unsigned offset = 0, left = 0, frames = 0;
    std::deque<unsigned> replies;
    Bytes commands;
    static constexpr unsigned guest = grant + 0x6000000;
    Bytes application;
    static constexpr unsigned queue = guest+(32<<20);
    Bytes ring;
    unsigned spills = 0, refills = 0, ringLeft = 0;
    bool ringRead = false;
    unsigned guestReads = 0, guestWrites = 0, position = 0, eviction = 0;
    bool guestRead = false;
    unsigned beats = 0, pending = 0, due = 0, offers = 0;
    bool stall = false, corrupt = false, blocked = false;
    bool overlap = false;

    void drive(Dut& d, const Lpddr& ram) {
        d.win_waitrequest = stall || (ram.seed >> 29) == 1;
        d.win_writeresponsevalid = !replies.empty() && replies.front() <= ram.cycle;
        d.win_readdatavalid = !d.win_writeresponsevalid && pending &&
                              ram.cycle >= due && (ram.seed & 7);
        d.win_response = corrupt && d.win_readdatavalid ? 2 : 0;
        if (d.win_readdatavalid) {
            for (unsigned i=0; i<4; ++i) {
                unsigned pos = beats*16 + i*4;
                // Padding after an odd final record must never enter the FIFO.
                d.win_readdata[i] = ringRead ? le32(&ring.at(position+i*4)) :
                                    guestRead ? le32(&application.at(position+i*4)) :
                                    pos < commands.size() ? le32(&commands[pos]) : ~0u;
            }
        }
    }

    void sample(const Dut& d, unsigned cycle, const Frame& frame) {
        if (d.win_writeresponsevalid) replies.pop_front();
        check(!blocked || d.win_read, "lost stalled read");
        blocked = d.win_read && d.win_waitrequest;
        if (d.win_read) {
            check(!left && !eviction && !ringLeft && !d.win_write && !pending, "interleaved window burst");
            unsigned total = (commands.size()+15)/16;
            bool refill = !ring.empty() && d.win_address >= queue;
            bool cpu = !refill && !application.empty() && d.win_address >= guest-128;
            if (refill) {
                check(refills<spills && d.win_byteenable==65535 && d.win_burstcount==32 &&
                      d.win_address==queue+512*(refills%4096), "out-of-range queue read");
            } else if (cpu) {
                unsigned page = (4096u - (d.win_address & 4095)) / 32;
                unsigned lines = d.win_address < guest ? 1 : std::min(4u,page);
                check(beats == total && d.win_byteenable == 65535 &&
                      !(d.win_address&31) && d.win_address < guest+(32<<20) &&
                      d.win_burstcount == 2*lines, "out-of-range CPU read");
            } else {
                check(beats < total && d.win_byteenable == 65535 &&
                      d.win_address == grant + 0x4000000 + beats*16 &&
                      d.win_burstcount == std::min(32u, total-beats), "out-of-range DMA");
            }
            if (!blocked) {
                ringRead = refill;
                guestRead = cpu;
                if (refill) {
                    position=d.win_address-queue;
                    ++refills;
                } else if (cpu) {
                    position = d.win_address - (guest-128);
                    ++guestReads;
                }
                ++offers;
                pending = d.win_burstcount;
                due = cycle + 15;
            }
        }
        overlap |= d.win_write && pending;
        if (d.win_readdatavalid) {
            --pending;
            if (guestRead || ringRead) position += 16;
            else ++beats;
        }
        if (!d.win_write || d.win_waitrequest) return;
        if (d.win_address >= queue || ringLeft) {
            check(!left && !pending && !eviction && !ring.empty() && spills-refills<4096 &&
                  d.win_byteenable==65535 && d.win_burstcount==32 &&
                  d.win_address==queue+512*(spills%4096), "out-of-range queue write");
            if (!ringLeft) ringLeft=32;
            unsigned dest=d.win_address-queue+16*(32-ringLeft);
            for (unsigned i=0; i<16; ++i)
                ring.at(dest+i) = d.win_writedata[i/4] >> (8*(i%4));
            if (!--ringLeft) {
                ++spills;
                replies.push_back(cycle + 21);
            }
            return;
        }
        if (d.win_address >= guest || eviction) {
            check(!left && !pending && d.win_byteenable == 65535 && !(d.win_address&31) &&
                  d.win_address >= guest && d.win_address < guest+(32<<20) &&
                  d.win_burstcount == 2, "out-of-range CPU eviction");
            if (!eviction) {
                eviction = 2;
                position = d.win_address - (guest-128);
            }
            check(position == d.win_address - (guest-128) + 16*(2-eviction), "unstable eviction");
            for (unsigned i=0; i<16; ++i)
                application.at(position+i) = d.win_writedata[i/4] >> (8*(i%4));
            position += 16;
            if (!--eviction) {
                ++guestWrites;
                replies.push_back(cycle + 21);
            }
            return;
        }
        if (!left) {
            left = d.win_burstcount;
            offset = d.win_address - base;
            check(left && !(offset & 15) && offset < memory.size() &&
                  (offset & 4095) + 16*left <= 4096, "out-of-range capture burst");
        }
        for (unsigned i = 0; i < 16; ++i)
            if ((d.win_byteenable >> i) & 1)
                memory.at(offset+i) = d.win_writedata[i/4] >> (8*(i%4));
        if ((offset % slot) == slot-64 && le32(&memory[offset])) {
            auto p = &memory[offset];
            // Width word bits 10 and 11 are the interlace and odd-field flags.
            check(le32(p+4) == (480u<<16 | 640u), "expected progressive 640x480 capture");
            check(le32(p+16) == 0x36355646 && le32(p+24) == le32(p),
                  "invalid FV56 commit, format or sequence");
            auto data = &memory[offset - (slot-64)];
            for (unsigned y = 0; y < 480; ++y)
                for (unsigned x = 0; x < 640; ++x) {
                    unsigned idx = 1600*y + 2*x;
                    auto c = frame.colour(x, y);
                    frame.compare("FV56", x, y, data[idx] | data[idx+1] << 8,
                                  (c>>8 & 0xf800) | (c>>5 & 0x7e0) | (c>>3 & 31));
                }
            ++frames;
        }
        offset += 16;
        if (!--left) replies.push_back(cycle + 7);
    }
};

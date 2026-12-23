// SPDX-License-Identifier: MIT
// Exercise the 486DX port-0 read cache against two independent byte memories.
// The backing store observes master handshakes; the CPU oracle observes only
// slave handshakes. Both sides retain the starting word address of a burst.
#include "Vfes_i486dx_read_cache.h"
#include <array>
#include <cstdint>
#include <cstdlib>
#include <deque>
#include <iostream>
#include <map>
#include <random>
#include <stdexcept>
#include <string>

using Beat = std::array<uint32_t, 4>;
constexpr uint32_t guest = 0x34000000 >> 4;  // Avalon addresses are 16-byte words
#ifndef READ_CACHE_MAX_BURST
#define READ_CACHE_MAX_BURST 255
#endif
#ifndef READ_CACHE_INDEX_BITS
#define READ_CACHE_INDEX_BITS 4
#endif
#ifndef READ_CACHE_RAM_MIB
#define READ_CACHE_RAM_MIB 16
#endif
#ifndef READ_CACHE_PREFETCH
#define READ_CACHE_PREFETCH 0
#endif
constexpr unsigned index_bits = READ_CACHE_INDEX_BITS;
constexpr uint32_t ram_words = (uint32_t(READ_CACHE_RAM_MIB) << 20) >> 4;

class Memory {
    std::map<uint32_t, Beat> words;
public:
    Beat read(uint32_t address) const {
        auto pos = words.find(address);
        if (pos != words.end()) return pos->second;
        Beat value{};
        for (unsigned i = 0; i < value.size(); ++i)
            value[i] = ((address * 0x9e3779b9u) ^ (0xa5bad001u * (i + 1))) + (address >> (i + 1));
        return value;
    }

    void write(uint32_t address, Beat value, unsigned mask) {
        Beat word = read(address);
        for (unsigned i = 0; i < 16; ++i) {
            if (!(mask & (1u << i))) continue;
            unsigned shift = 8 * (i % 4), lane = i / 4;
            uint32_t byte = 0xffu << shift;
            word[lane] = (word[lane] & ~byte) | (value[lane] & byte);
        }
        words[address] = word;
    }
};

template<class T>
Beat unpack(const T& sig) {
    return {sig[0], sig[1], sig[2], sig[3]};
}

struct WriteBurst {
    uint32_t base = 0;
    unsigned length = 0, count = 0;
    uint32_t take(uint32_t address, unsigned size) {
        if (!count) {
            base = address;
            length = size;
        } else if (address != base || size != length) {
            throw std::runtime_error("write burst changed base address or length before its last beat");
        }
        uint32_t word = base + count++;
        if (count == length) count = 0;
        return word;
    }
};

class Bench {
    Vfes_i486dx_read_cache d;
    std::mt19937 rng;
    Memory cpu, ddr;
    WriteBurst cpu_writes, ddr_writes;
    std::deque<Beat> expected;
    struct Pending { unsigned cycle; Beat value; };
    std::deque<Pending> pending;
    bool held = false;
    uint32_t held_addr = 0;
    unsigned held_beats = 0, held_enable = 0;
    bool held_write = false;
    Beat held_data{};
    bool accepted = false;
public:
    unsigned cycle = 0, master_reads = 0, master_writes = 0, returned = 0, last_m_burst = 0;
    explicit Bench(unsigned seed) : rng(seed) {
        d.clk = 0; d.reset = 0; d.invalidate = 0;
        d.read = d.write = 0; d.address = 0; d.burstcount = 0; d.byteenable = 0xffff;
        d.m_waitrequest = 1; d.m_readdatavalid = 0;
        for (int i = 0; i < 4; ++i) d.writedata[i] = d.m_readdata[i] = 0;
    }

    void must(bool yes, const std::string& what) {
        if (!yes) throw std::runtime_error("cycle " + std::to_string(cycle) + ": " + what);
    }

    void tick() {
        bool reply = !pending.empty() && pending.front().cycle == cycle;
        d.clk = 0;
        d.m_waitrequest = rng() % 3 != 0;
        d.m_readdatavalid = reply;
        for (int i = 0; i < 4; ++i) d.m_readdata[i] = reply ? pending.front().value[i] : rng();
        d.eval();
        if (reply) pending.pop_front();
        if (held && !d.reset) {
            must(d.m_address == held_addr && d.m_burstcount == held_beats &&
                 bool(d.m_write) == held_write && bool(d.m_read) == !held_write,
                 "memory command was lost or changed while waitrequest was asserted");
            must(!held_write || (d.m_byteenable == held_enable && unpack(d.m_writedata) == held_data),
                 "memory write data changed while waitrequest was asserted");
        }
        held = !d.reset && d.m_waitrequest && (d.m_read || d.m_write);
        if (held) {
            held_addr = d.m_address; held_beats = d.m_burstcount; held_write = d.m_write;
            held_enable = d.m_byteenable; held_data = unpack(d.m_writedata);
        }
        accepted = !d.reset && !d.waitrequest && (d.read || d.write);
        if (accepted && d.read) {
            for (unsigned i = 0; i < d.burstcount; ++i) expected.push_back(cpu.read(d.address + i));
        }
        if (accepted && d.write)
            cpu.write(cpu_writes.take(d.address, d.burstcount), unpack(d.writedata), d.byteenable);
        if (!d.reset && !d.m_waitrequest && d.m_read) {
            unsigned at = pending.empty() ? cycle + 7 + rng() % 9 : pending.back().cycle;
            for (unsigned i = 0; i < d.m_burstcount; ++i) {
                at += 1 + rng() % 5;
                pending.push_back({at, ddr.read(d.m_address + i)});
            }
            last_m_burst = d.m_burstcount;
            ++master_reads;
        }
        if (!d.reset && !d.m_waitrequest && d.m_write) {
            ddr.write(ddr_writes.take(d.m_address, d.m_burstcount), unpack(d.m_writedata), d.m_byteenable);
            ++master_writes;
        }
        if (!d.reset && d.readdatavalid) {
            must(!expected.empty(),"unsolicited CPU response");
            must(expected.front() == unpack(d.readdata), "read returned bytes different from the CPU oracle");
            expected.pop_front();
            ++returned;
        }
        d.clk = 1; d.eval(); d.clk = 0; d.eval();
        ++cycle;
    }

    void wait_for_accept() {
        for (int i = 0; i < 500; ++i) {
            tick();
            if (accepted) return;
        }
        must(false, "timed out accepting a CPU command");
    }

    void drain() {
        for (int i = 0; i < 500; ++i) {
            tick();
            if (d.idle && expected.empty() && pending.empty() && !ddr_writes.count) return;
        }
        must(false, "timed out draining the cache");
    }

    void reset() {
        // As on the board, reset follows drain, or resets the downstream
        // port guard too. No read response from the old epoch survives it.
        expected.clear(); pending.clear(); held = false;
        cpu_writes = {}; ddr_writes = {};
        d.read = 0; d.write = 0; d.reset = 1;
        tick(); tick(); d.reset = 0;
    }

    void invalidate() {
        d.invalidate = 1; tick(); d.invalidate = 0;
    }

    void finish_sweep() {
        for (unsigned i = 0; i < (1u << index_bits) + 2; ++i) tick();
    }

    void request(uint32_t a, unsigned n) {
        d.address = a; d.read = 1; d.write = 0; d.burstcount = n; d.byteenable = 0xffff;
        wait_for_accept();
        d.read = 0;
        // An accepted slave command must no longer rely on these wires.
        d.address = a ^ 0x5555u; d.burstcount = 19;
    }

    // -1 means verify values without requiring a cache allocation outcome.
    void check_read(uint32_t a, unsigned n, int forwarded) {
        const unsigned before = master_reads;
        request(a,n);
        drain();
        if (forwarded >= 0)
            must(master_reads - before == unsigned(forwarded), "unexpected number of downstream reads");
    }

    void write(uint32_t a, unsigned n, unsigned lanes, bool invalidate_midburst = false, bool wait_idle = true) {
        unsigned before = master_writes;
        for (unsigned i = 0; i < n; ++i) {
            d.address = a; d.burstcount = n; d.read = 0; d.write = 1;
            d.byteenable = (i & 1) ? ((lanes << 8) | (lanes >> 8)) & 0xffff : lanes;
            for (int k = 0; k < 4; ++k) d.writedata[k] = rng();
            wait_for_accept(); d.write = 0;
            if (i + 1 < n && rng() % 2) tick();
            if (invalidate_midburst && i == 0) invalidate();
        }
        if (wait_idle) drain();
        must(master_writes - before == n, "lost or extra downstream write beat");
        for (unsigned i = 0; i < n; ++i)
            must(cpu.read(a+i) == ddr.read(a+i), "write byte enables or addresses changed");
    }

    void overwrite_while_held(uint32_t a) {
        for (unsigned i = 0; i < 2; ++i) {
            Beat value{};
            for (auto& lane : value) lane = rng();
            cpu.write(a+i,value,0xffff); ddr.write(a+i,value,0xffff);
        }
    }

    void run() {
        const uint32_t a = guest + 0x120, b = a + 2, alias = a + (2u << index_bits);
        reset();
        finish_sweep();
        check_read(a,2,1); check_read(a,2,0);
        check_read(alias,2,1); check_read(alias,2,0); check_read(a,2,1);
        // The highest index bit distinguishes lines half a cache apart.
        const uint32_t upper_index = a + (1u << index_bits);
        check_read(upper_index,2,1); check_read(a,2,0);
        write(upper_index+1,1,0x2081);
        check_read(upper_index,2,0); check_read(a,2,0);
        // Different physical tags sharing one index must survive partial CPU
        // and DMA writes to the alias, including a write outside guest RAM.
        write(alias,2,0x4182); check_read(a,2,0);
        write(alias+1,1,0x1,false,false);
        write(alias+1,1,0x2,false,false); check_read(a,2,0);
        write(a+ram_words,1,0xff); check_read(a,2,0);
        // Present the read immediately after the matching DMA write.
        write(a+1,1,0xff00,false,false); check_read(a,2,0);
        // BIOS/VRAM aperture, below and above guest RAM, one DMA beat,
        // unaligned pair, and unusual-length bursts bypass allocation.
        for (uint32_t k : {guest - 2, guest + (0xa0000 >> 4), guest + (0xffff0 >> 4), guest + ram_words})
            for (int i = 0; i < 2; ++i) check_read(k,2,1);
        if (READ_CACHE_RAM_MIB > 16) {
            const uint32_t hi = guest + (0x1000000u >> 4);
            const uint32_t hi_um = hi + (0xa0000u >> 4);
            const uint32_t hi_top = guest + ram_words - 2;
            invalidate(); finish_sweep();
            check_read(hi,2,1); check_read(hi,2,0);
            write(hi+1,1,0x33cc); check_read(hi,2,0);
            check_read(hi_um,2,1); check_read(hi_um,2,0);
            check_read(guest + (0xa0000u >> 4),2,1);
            check_read(guest + (0xa0000u >> 4),2,1);
            check_read(hi_top,2,1); check_read(hi_top,2,0);
            write(hi_top,2,0x5aa5); check_read(hi_top,2,0);
            const uint32_t hi_alias = a + (0x1000000u >> 4);
            // Direct-mapped: hi_alias evicts a, update keeps hi_alias resident,
            // reading a back sees original data and evicts hi_alias.
            check_read(a,2,1); check_read(hi_alias,2,1);
            write(hi_alias,2,0x0f0f);
            check_read(hi_alias,2,0);
            check_read(a,2,1);
            check_read(hi_alias,2,1);
        }
        for (int i = 0; i < 2; ++i) {
            check_read(a+1,1,1); check_read(a+1,2,1);
            if (READ_CACHE_MAX_BURST > 2) check_read(a,3,1);
        }
        check_read(a,2,-1);
        write(a+1,1,0x0421); check_read(a,2,0);
        write(a,2,0xc007); check_read(a,2,0);
        check_read(b,2,READ_CACHE_PREFETCH ? 0 : 1);
        // Starting at the upper 128-bit half crosses two 32-byte lines.
        write(a+1,2,0x8181); check_read(a,2,1); check_read(b,2,1);
        if (READ_CACHE_MAX_BURST == 255) {
            // The generic port still forwards arbitrary bursts. This write
            // lasts longer than a full tag sweep at this test's cache depth.
            write(a+1,253,0x2879);
            check_read(a,2,1); check_read(b,2,1); check_read(a+1,127,1);
        }
        invalidate(); overwrite_while_held(a); check_read(a,2,1);
        reset(); overwrite_while_held(a); check_read(a,2,1);
        write(a,2,0x8864,true);
        check_read(a,2,-1);
        // A warm port reset between beats drops the outstanding transaction
        // on both sides. A later launch can externally rewrite the guest RAM.
        invalidate(); finish_sweep();
        unsigned pre_reset = returned;
        request(alias,2);
        for (int i = 0; i < 500 && pre_reset == returned; ++i) tick();
        must(returned == pre_reset+1,"reset exercised between return beats");
        reset(); overwrite_while_held(alias);
        check_read(alias,2,1); check_read(a,2,-1);
        // Invalidate after accepting a miss, between its first and last
        // returns. The CPU still gets both original beats; no stale tag wins.
        invalidate(); drain(); finish_sweep();
        const unsigned seen = returned;
        request(a,2);
        for (int i = 0; i < 500 && seen == returned; ++i) tick();
        must(returned == seen+1, "expected first beat before invalidation");
        invalidate(); drain(); finish_sweep();
        overwrite_while_held(a); check_read(a,2,1); check_read(a,2,0);
        // Legal next command presented before the upper beat of a hit.
        request(a,2); request(b,2); request(a+1,1); drain();
#if READ_CACHE_PREFETCH
        // 1. Sequential miss widens to 4 beats; next line hits with 0 downstream reads.
        invalidate(); drain(); finish_sweep();
        check_read(a,2,1);
        must(last_m_burst == 4, "expected 4-beat prefetch burst on cacheable miss");
        check_read(a,2,0);
        check_read(b,2,0);
        // 2. Store to prefetched line updates it cleanly without losing bytes.
        write(b,2,0x3c5a);
        check_read(b,2,0);
        // 3. Page-end line (address[7:1] == 0x7f) must NOT widen past 4 KiB.
        invalidate(); drain(); finish_sweep();
        const uint32_t page_end = guest + (0x200000u >> 4) + (0xfe0u >> 4);
        check_read(page_end,2,1);
        must(last_m_burst == 2, "page-end miss must stay a 2-beat burst");
        check_read(page_end+2,2,1);
        // 4. Invalidate during LOOKUP keeps m_burstcount == 4 and caches neither line.
        invalidate(); drain(); finish_sweep();
        const uint32_t inv_base = guest + (0x210000u >> 4);
        d.address = inv_base; d.read = 1; d.write = 0; d.burstcount = 2; d.byteenable = 0xffff;
        tick(); // IDLE -> LOOKUP
        d.invalidate = 1;
        for (int i = 0; i < 500 && !accepted; ++i) tick();
        d.read = 0; d.invalidate = 0;
        must(accepted, "timed out accepting invalidated lookup read");
        drain(); finish_sweep();
        must(last_m_burst == 4, "invalidated lookup must keep burstcount 4");
        overwrite_while_held(inv_base);
        overwrite_while_held(inv_base+2);
        check_read(inv_base,2,1);
        check_read(inv_base+2,2,0);
        // 5. Invalidate between beat 1 and beat 2 of a 4-beat fill caches neither line stale.
        invalidate(); drain(); finish_sweep();
        const uint32_t mid_base = guest + (0x220000u >> 4);
        const unsigned mid_seen = returned;
        request(mid_base,2);
        for (int i = 0; i < 500 && mid_seen == returned; ++i) tick();
        must(returned == mid_seen+1, "expected demand beat before mid-fill invalidate");
        invalidate(); drain(); finish_sweep();
        overwrite_while_held(mid_base);
        overwrite_while_held(mid_base+2);
        check_read(mid_base,2,1);
        check_read(mid_base+2,2,0);
        // 6. Confirm coherence after reset/invalidate.
        invalidate(); drain(); finish_sweep();
#endif
        for (unsigned i = 0; i < 300; ++i) {
            uint32_t k = a + 2 * (rng() % 30);
            switch (rng() % 9) {
            case 0: invalidate(); overwrite_while_held(k); break;
            case 1: write(k+1,1,1u << (rng() % 16)); break;
            case 2: write(k,2,rng() | 1); break;
            case 3: request(k,2); request(k+2,2); drain(); break;
            default: check_read(k,2,-1);
            }
        }
        drain();
        std::cout << "PASS " << returned << " CPU response beats matched the byte model; "
                  << master_reads << " memory reads and " << master_writes << " writes\n";
    }
};

int main(int argc, char** argv) {
    Verilated::commandArgs(argc, argv);
    unsigned seed = std::getenv("SEED") ? std::strtoul(std::getenv("SEED"), nullptr, 0) : 1;
    try { Bench(seed).run(); }
    catch (const std::exception& error) { std::cerr << "seed " << seed << ", " << error.what() << "\n"; return 1; }
}

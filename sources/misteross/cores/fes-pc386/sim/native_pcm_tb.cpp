// SPDX-License-Identifier: MIT
#include "Vpc386_native_pcm.h"
#include <array>
#include <cstdint>
#include <cstdio>
#include <stdexcept>
#include <vector>

namespace {
constexpr uint32_t base = 0x31005000 / 8, head = base + 8192, magic = 0x314d4350;
constexpr uint32_t disk = 0x38000000 / 8;
void check(bool ok, const char *message) {
    if (!ok) throw std::runtime_error(message);
}
uint16_t sample_at(uint32_t seq, unsigned pos) {
    return static_cast<uint16_t>(seq * 0x91eb + pos * 0xf3 + (pos >> 2));
}
uint32_t crc_for(uint32_t seq) {
    uint32_t crc = ~0u;
    for (unsigned i = 0; i < 256; ++i) {
        for (unsigned shift : {0u, 8u}) {
            crc ^= (sample_at(seq, i) >> shift) & 0xff;
            for (unsigned bit = 0; bit < 8; ++bit)
                crc = (crc >> 1) ^ ((crc & 1) ? 0xedb88320 : 0);
        }
    }
    return ~crc;
}
struct Bench {
    Vpc386_native_pcm hw;
    uint64_t clock = 0, command_data = 0;
    uint32_t disk_address = disk, command_address = 0;
    bool refused = false, command_read = false, command_write = false;
    std::array<uint64_t, 8193> memory{};
    std::vector<uint64_t> timestamps{0};
    std::vector<uint32_t> committed;
    unsigned beats = 0, disk_accepts = 0;
    void write(uint32_t address, uint64_t value) {
        check(address >= base && address <= head, "write outside PCM ring");
        unsigned index = address - base;
        if (address == head) {
            auto seq = static_cast<uint32_t>(value);
            unsigned slot = ((seq - 1) % 64) * 128;
            check(value >> 32 == magic && memory[slot] == value && seq < timestamps.size(), "head precedes commit");
            check(memory[slot + 1] == timestamps.at(seq), "first sample timestamp");
            check(memory[slot + 2] >> 32 == 48000 && uint32_t(memory[slot + 2]) == (seq >= 4), "rate/drop count");
            check(memory[slot + 3] == crc_for(seq), "CRC");
            for (unsigned n = 0; n < 256; ++n)
                check(uint16_t(memory[slot + 8 + n / 4] >> (16 * (n % 4))) == sample_at(seq, n), "PCM order");
            check(beats == 69, "missing or excess PCM slot writes");
            beats = 0;
            committed.push_back(seq);
        } else {
            auto offset = index % 128;
            if (beats == 0) check(offset == 0 && value == (uint64_t(magic) << 32), "clear first");
            else if (offset == 0) check(beats == 68 && uint32_t(value) != 0, "early commit");
            else check(!uint32_t(memory[index - offset]), "slot exposed during update");
            ++beats;
        }
        memory[index] = value;
    }
    void tick(bool stall = false) {
        hw.clk = 0;
        hw.system_clocks = clock;
        hw.s_address = disk_address;
        hw.s_read = 1; // continuous reads exercise command-boundary arbitration
        hw.s_write = 0;
        hw.s_burstcount = 64;
        hw.s_byteenable = 0xff;
        hw.m_waitrequest = stall || clock % 7 < 3;
        hw.m_readdatavalid = clock % 3 == 0;
        hw.eval();
        if (!hw.reset) {
            check(hw.s_readdatavalid == hw.m_readdatavalid, "lost a disk read response");
            if (refused) check(hw.m_address == command_address && hw.m_read == command_read &&
                hw.m_write == command_write && hw.m_writedata == command_data, "refused command changed");
            refused = hw.m_waitrequest && (hw.m_write || hw.m_read);
            command_address = hw.m_address;
            command_data = hw.m_writedata;
            command_read = hw.m_read;
            command_write = hw.m_write;
            if (hw.m_write && !hw.m_waitrequest) {
                check(hw.s_waitrequest && hw.m_burstcount == 1 && hw.m_byteenable == 0xff, "PCM beat");
                write(hw.m_address, hw.m_writedata);
            }
            if (!hw.s_waitrequest) {
                check(hw.m_read && !hw.m_write && hw.m_burstcount == 64 &&
                      hw.m_address == disk_address, "disk command not forwarded");
                ++disk_address;
                ++disk_accepts;
            }
        }
        hw.clk = 1;
        hw.eval();
        ++clock;
    }
    void source_block(uint32_t seq, bool stall) {
        timestamps.push_back(clock);
        for (unsigned n = 0; n < 256; ++n) {
            hw.sample = sample_at(seq, n);
            hw.sample_valid = 1;
            tick(stall);
        }
        hw.sample_valid = 0;
    }
    void wait_head(uint32_t seq) {
        for (int i = 0; i < 30000 && (committed.empty() || committed.back() != seq); ++i) tick();
        check(!committed.empty() && committed.back() == seq, "timed out waiting for committed block");
    }
};
}
int main() {
    try {
        Bench b;
        b.hw.reset = 1;
        b.tick();
        b.hw.reset = 0;
        // No available DDR bus through three complete blocks. Both local
        // buffers survive and the third block becomes a visible sequence gap.
        for (unsigned seq = 1; seq <= 3; ++seq) b.source_block(seq, true);
        b.wait_head(2);
        for (unsigned seq = 4; seq <= 68; ++seq) {
            b.source_block(seq, false);
            b.wait_head(seq);
        }
        check(b.committed.size() == 67 && b.committed[0] == 1 && b.committed[1] == 2 &&
              b.committed[2] == 4 && b.disk_accepts > 10000, "source drop, wrap or disk progress");
        std::puts("PASS native PCM samples, CRC, timestamps, commit, slow bus, ring wrap and concurrent disk");
    } catch (const std::exception &e) {
        std::printf("FAIL native PCM: %s\n", e.what());
        return 1;
    }
}

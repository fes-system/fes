// SPDX-License-Identifier: MIT
// Verilator co-sim testbench for DE25 pc386_net_bridge (fes.fabric.pc386-net).

#include "Vnet_bridge_sim_top.h"
#include "verilated.h"

#include <array>
#include <cassert>
#include <cstdint>
#include <cstdio>
#include <cstring>
#include <deque>
#include <iostream>
#include <vector>

namespace {

constexpr uint32_t kWinBase = 0x30000000u + 0x025A0000u;
constexpr uint32_t kWinBytes = 0x00020000u;
constexpr uint32_t kMagic = 0x4E455431u; // "NET1"

constexpr uint32_t kHostCtl = 0x0000u;
constexpr uint32_t kHostMac = 0x0008u;
constexpr uint32_t kHostTxConsumed = 0x0010u;
constexpr uint32_t kHostRxProduced = 0x0018u;
constexpr uint32_t kCoreTxProduced = 0x0040u;
constexpr uint32_t kCoreRxConsumed = 0x0048u;

constexpr uint32_t kTxRingOff = 0x08000u;
constexpr uint32_t kRxRingOff = 0x10000u;
constexpr uint32_t kSlotBytes = 2048u;
constexpr uint32_t kRingSlots = 16u;

struct PendingRead {
    uint64_t data;
    int delay;
};

struct Harness {
    Vnet_bridge_sim_top dut;
    std::vector<uint64_t> ddr;
    std::deque<PendingRead> reads;
    uint64_t cycles = 0;
    uint64_t ddr_writes = 0;
    uint64_t ddr_reads = 0;

    Harness() : ddr(kWinBytes / 8, 0) {
        dut.clk = 0;
        dut.reset = 1;
        dut.hold = 0;
        dut.io_access = 0;
        dut.io_write = 0;
        dut.io_word = 0;
        dut.io_addr = 0;
        dut.io_wdata = 0;
        dut.mem_waitrequest = 0;
        dut.mem_readdatavalid = 0;
        dut.mem_readdata = 0;
        for (int i = 0; i < 8; ++i) tick();
        dut.reset = 0;
    }

    uint64_t& ddr_word(uint32_t off) {
        assert((off & 7u) == 0 && off < kWinBytes);
        return ddr[off / 8];
    }

    void tick() {
        // Drive waitrequest occasionally to verify backpressure handling.
        bool stall = (cycles % 7 == 3);
        dut.mem_waitrequest = stall ? 1 : 0;

        dut.mem_readdatavalid = 0;
        if (!reads.empty()) {
            reads.front().delay--;
            if (reads.front().delay <= 0) {
                dut.mem_readdatavalid = 1;
                dut.mem_readdata = reads.front().data;
                reads.pop_front();
            }
        }

        dut.clk = 0;
        dut.eval();

        if (!stall && (dut.mem_read || dut.mem_write)) {
            uint32_t byte_addr = static_cast<uint32_t>(dut.mem_address) << 3;
            assert(byte_addr >= kWinBase && byte_addr < kWinBase + kWinBytes);
            assert(dut.mem_byteenable == 0xFF);
            uint32_t off = byte_addr - kWinBase;
            if (dut.mem_write) {
                ddr_word(off) = dut.mem_writedata;
                ++ddr_writes;
            }
            if (dut.mem_read) {
                reads.push_back(PendingRead{ddr_word(off), 2});
                ++ddr_reads;
            }
        }

        dut.clk = 1;
        dut.eval();
        ++cycles;
    }

    void step(int n) {
        for (int i = 0; i < n; ++i) tick();
    }

    void io_write8(uint8_t addr, uint8_t val) {
        dut.io_access = 1;
        dut.io_write = 1;
        dut.io_word = 0;
        dut.io_addr = addr;
        dut.io_wdata = val;
        tick();
        dut.io_access = 0;
        dut.io_write = 0;
        step(2);
    }

    void io_write16(uint8_t addr, uint16_t val) {
        dut.io_access = 1;
        dut.io_write = 1;
        dut.io_word = 1;
        dut.io_addr = addr;
        dut.io_wdata = val;
        tick();
        dut.io_access = 0;
        dut.io_write = 0;
        dut.io_word = 0;
        tick();
    }

    uint8_t io_read8(uint8_t addr) {
        dut.io_access = 1;
        dut.io_write = 0;
        dut.io_word = 0;
        dut.io_addr = addr;
        bool stall = (cycles % 7 == 3);
        dut.mem_waitrequest = stall ? 1 : 0;
        dut.mem_readdatavalid = 0;
        if (!reads.empty()) {
            reads.front().delay--;
            if (reads.front().delay <= 0) {
                dut.mem_readdatavalid = 1;
                dut.mem_readdata = reads.front().data;
                reads.pop_front();
            }
        }
        dut.clk = 0;
        dut.eval();
        if (!stall && (dut.mem_read || dut.mem_write)) {
            uint32_t byte_addr = static_cast<uint32_t>(dut.mem_address) << 3;
            assert(byte_addr >= kWinBase && byte_addr < kWinBase + kWinBytes);
            assert(dut.mem_byteenable == 0xFF);
            uint32_t off = byte_addr - kWinBase;
            if (dut.mem_write) { ddr_word(off) = dut.mem_writedata; ++ddr_writes; }
            if (dut.mem_read) { reads.push_back(PendingRead{ddr_word(off), 2}); ++ddr_reads; }
        }
        uint8_t v = static_cast<uint8_t>(dut.io_rdata & 0xFFu);
        dut.clk = 1;
        dut.eval();
        ++cycles;
        dut.io_access = 0;
        tick();
        return v;
    }

    uint16_t io_read16(uint8_t addr) {
        dut.io_access = 1;
        dut.io_write = 0;
        dut.io_word = 1;
        dut.io_addr = addr;
        bool stall = (cycles % 7 == 3);
        dut.mem_waitrequest = stall ? 1 : 0;
        dut.mem_readdatavalid = 0;
        if (!reads.empty()) {
            reads.front().delay--;
            if (reads.front().delay <= 0) {
                dut.mem_readdatavalid = 1;
                dut.mem_readdata = reads.front().data;
                reads.pop_front();
            }
        }
        dut.clk = 0;
        dut.eval();
        if (!stall && (dut.mem_read || dut.mem_write)) {
            uint32_t byte_addr = static_cast<uint32_t>(dut.mem_address) << 3;
            assert(byte_addr >= kWinBase && byte_addr < kWinBase + kWinBytes);
            assert(dut.mem_byteenable == 0xFF);
            uint32_t off = byte_addr - kWinBase;
            if (dut.mem_write) { ddr_word(off) = dut.mem_writedata; ++ddr_writes; }
            if (dut.mem_read) { reads.push_back(PendingRead{ddr_word(off), 2}); ++ddr_reads; }
        }
        uint16_t v = static_cast<uint16_t>(dut.io_rdata & 0xFFFFu);
        dut.clk = 1;
        dut.eval();
        ++cycles;
        dut.io_access = 0;
        dut.io_word = 0;
        tick();
        return v;
    }

    void set_host_ctl(uint16_t gen, bool enable, bool link_up, const std::array<uint8_t, 6>& mac) {
        uint64_t mac_word = static_cast<uint64_t>(gen) << 48;
        for (int i = 0; i < 6; ++i) {
            mac_word |= static_cast<uint64_t>(mac[i]) << (8 * i);
        }
        ddr_word(kHostMac) = mac_word;
        uint64_t ctl = static_cast<uint64_t>(kMagic) |
                       (static_cast<uint64_t>(gen) << 32) |
                       (enable ? (1ULL << 48) : 0ULL) |
                       (link_up ? (1ULL << 49) : 0ULL);
        ddr_word(kHostCtl) = ctl;
    }

    void set_host_tx_consumed(uint16_t gen, uint32_t val) {
        ddr_word(kHostTxConsumed) = static_cast<uint64_t>(val) | (static_cast<uint64_t>(gen) << 32);
    }

    void set_host_rx_produced(uint16_t gen, uint32_t val) {
        ddr_word(kHostRxProduced) = static_cast<uint64_t>(val) | (static_cast<uint64_t>(gen) << 32);
    }

    void send_guest_frame(const std::vector<uint8_t>& frame) {
        io_write8(0x6, static_cast<uint8_t>(frame.size() & 0xFFu));
        io_write8(0x7, static_cast<uint8_t>((frame.size() >> 8) & 0x07u));
        for (size_t i = 0; i < frame.size(); i += 2) {
            uint16_t w = frame[i];
            if (i + 1 < frame.size()) w |= static_cast<uint16_t>(frame[i + 1]) << 8;
            io_write16(0x4, w);
        }
        io_write8(0x0, 0x02); // CMD_TX_SUBMIT
    }

    std::vector<uint8_t> read_ddr_tx_frame(uint32_t seq) {
        uint32_t slot = seq % kRingSlots;
        uint32_t base = kTxRingOff + slot * kSlotBytes;
        uint64_t hdr = ddr_word(base);
        uint16_t len = static_cast<uint16_t>(hdr & 0xFFFFu);
        uint32_t hdr_seq = static_cast<uint32_t>(hdr >> 32);
        assert(hdr_seq == seq);
        std::vector<uint8_t> out(len);
        for (uint32_t i = 0; i < len; ++i) {
            uint64_t beat = ddr_word(base + 8 + (i / 8) * 8);
            out[i] = static_cast<uint8_t>((beat >> (8 * (i % 8))) & 0xFFu);
        }
        return out;
    }

    void push_ddr_rx_frame(uint16_t gen, uint32_t seq, const std::vector<uint8_t>& frame) {
        uint32_t slot = seq % kRingSlots;
        uint32_t base = kRxRingOff + slot * kSlotBytes;
        ddr_word(base) = static_cast<uint64_t>(frame.size()) | (static_cast<uint64_t>(seq) << 32);
        size_t beats = (frame.size() + 7) / 8;
        for (size_t b = 0; b < beats; ++b) {
            uint64_t w = 0;
            for (size_t j = 0; j < 8 && b * 8 + j < frame.size(); ++j) {
                w |= static_cast<uint64_t>(frame[b * 8 + j]) << (8 * j);
            }
            ddr_word(base + 8 + static_cast<uint32_t>(b) * 8) = w;
        }
        set_host_rx_produced(gen, seq + 1);
    }

    std::vector<uint8_t> recv_guest_frame() {
        uint16_t len = static_cast<uint16_t>(io_read8(0x8)) |
                       (static_cast<uint16_t>(io_read8(0x9)) << 8);
        std::vector<uint8_t> out(len);
        for (uint16_t i = 0; i < len; i += 2) {
            uint16_t w = io_read16(0x4);
            out[i] = static_cast<uint8_t>(w & 0xFFu);
            if (i + 1 < len) out[i + 1] = static_cast<uint8_t>(w >> 8);
        }
        return out;
    }

    std::vector<uint8_t> make_frame(size_t len, uint8_t seed) {
        std::vector<uint8_t> f(len);
        for (size_t i = 0; i < len; ++i) {
            f[i] = static_cast<uint8_t>((seed * 31u + i * 17u + 0x5Au) & 0xFFu);
        }
        return f;
    }

    bool wait_until(auto pred, int max_cycles = 20000) {
        for (int i = 0; i < max_cycles; ++i) {
            if (pred()) return true;
            tick();
        }
        return pred();
    }
};

} // namespace

int main(int argc, char** argv) {
    Verilated::commandArgs(argc, argv);
    Harness h;

    // 1. Inactive host: ID=0xFF, irq=0, zero DDR writes.
    h.step(200);
    assert(h.io_read8(0x0) == 0xFF);
    assert(h.dut.irq_out == 0);
    assert(h.ddr_writes == 0);
    std::cout << "[PASS] 1. inactive host emits zero DDR writes\n";

    // 2. Activate gen=1 with MAC and link_up=1.
    const std::array<uint8_t, 6> mac1 = {0x02, 0xFE, 0x53, 0x11, 0x22, 0x33};
    h.set_host_ctl(1, true, true, mac1);
    assert(h.wait_until([&] { return h.io_read8(0x0) == 0xF5; }));
    for (int i = 0; i < 6; ++i) {
        assert(h.io_read8(static_cast<uint8_t>(0xA + i)) == mac1[i]);
    }
    uint8_t status = h.io_read8(0x1);
    assert((status & 0x01) != 0); // host_active
    assert((status & 0x02) != 0); // link_up
    assert((status & 0x04) != 0); // tx_ready
    assert((h.io_read8(0x2) & 0x04) != 0); // ISR.LINK_CHG
    h.io_write8(0x3, 0x07); // IMR enable all
    assert(h.dut.irq_out == 1);
    h.io_write8(0x2, 0x04); // W1C LINK_CHG
    assert(h.dut.irq_out == 0);
    std::cout << "[PASS] 2. generation activation, MAC0..5, LINK_CHG IRQ\n";

    // 3. TX frames: 61 B (odd), 64 B, 1518 B (max).
    uint32_t expected_tx = 0;
    for (size_t len : {size_t{61}, size_t{64}, size_t{1518}}) {
        auto frame = h.make_frame(len, static_cast<uint8_t>(len & 0xFF));
        h.send_guest_frame(frame);
        assert(h.wait_until([&] { return (h.io_read8(0x2) & 0x02) != 0; }));
        h.io_write8(0x2, 0x02);
        assert(h.wait_until([&] {
            return static_cast<uint32_t>(h.ddr_word(kCoreTxProduced) & 0xFFFFFFFFu) == expected_tx + 1;
        }));
        auto got = h.read_ddr_tx_frame(expected_tx);
        assert(got == frame);
        ++expected_tx;
    }
    h.set_host_tx_consumed(1, expected_tx);
    std::cout << "[PASS] 3. TX frames 61B, 64B, 1518B exact\n";

    // 4. RX frames: 61 B (odd), 64 B, 1518 B (max), including CMD_RX_REWIND header peek.
    uint32_t expected_rx = 0;
    for (size_t len : {size_t{61}, size_t{64}, size_t{1518}}) {
        auto frame = h.make_frame(len, static_cast<uint8_t>(0x80 + (len & 0x3F)));
        h.push_ddr_rx_frame(1, expected_rx, frame);
        assert(h.wait_until([&] { return (h.io_read8(0x1) & 0x08) != 0; })); // rx_ready
        assert((h.io_read8(0x2) & 0x01) != 0); // ISR.RX_READY
        assert(h.dut.irq_out == 1);

        // Peek first 4 words, rewind, then read full frame.
        uint16_t w0 = h.io_read16(0x4);
        uint16_t w1 = h.io_read16(0x4);
        assert(w0 == (uint16_t(frame[0]) | (uint16_t(frame[1]) << 8)));
        assert(w1 == (uint16_t(frame[2]) | (uint16_t(frame[3]) << 8)));
        h.io_write8(0x0, 0x04); // CMD_RX_REWIND

        auto got = h.recv_guest_frame();
        assert(got == frame);
        h.io_write8(0x0, 0x03); // CMD_RX_ACK
        h.io_write8(0x2, 0x01); // W1C RX_READY
        assert(h.wait_until([&] {
            return static_cast<uint32_t>(h.ddr_word(kCoreRxConsumed) & 0xFFFFFFFFu) == expected_rx + 1;
        }));
        ++expected_rx;
    }
    std::cout << "[PASS] 4. RX frames 61B, 64B, 1518B + CMD_RX_REWIND exact\n";

    // 5. 20 back-to-back TX + RX frames wrapping 16-slot rings.
    for (uint32_t i = 0; i < 20; ++i) {
        size_t len = 60 + (i * 73) % 1458;
        auto tx_f = h.make_frame(len, static_cast<uint8_t>(i + 1));
        h.send_guest_frame(tx_f);
        assert(h.wait_until([&] {
            return static_cast<uint32_t>(h.ddr_word(kCoreTxProduced) & 0xFFFFFFFFu) == expected_tx + 1;
        }));
        assert(h.read_ddr_tx_frame(expected_tx) == tx_f);
        ++expected_tx;
        h.set_host_tx_consumed(1, expected_tx);

        auto rx_f = h.make_frame(len, static_cast<uint8_t>(i + 99));
        h.push_ddr_rx_frame(1, expected_rx, rx_f);
        assert(h.wait_until([&] { return (h.io_read8(0x1) & 0x08) != 0; }));
        assert(h.recv_guest_frame() == rx_f);
        h.io_write8(0x0, 0x03);
        ++expected_rx;
    }
    assert(h.wait_until([&] {
        return static_cast<uint32_t>(h.ddr_word(kCoreRxConsumed) & 0xFFFFFFFFu) == expected_rx;
    }));
    std::cout << "[PASS] 5. 20-frame wraparound TX+RX stress\n";

    // 6. TX ring full triggers tx_overflow.
    for (uint32_t i = 0; i < 16; ++i) {
        auto tx_f = h.make_frame(64, static_cast<uint8_t>(0x40 + i));
        h.send_guest_frame(tx_f);
        assert(h.wait_until([&] {
            return static_cast<uint32_t>(h.ddr_word(kCoreTxProduced) & 0xFFFFFFFFu) == expected_tx + 1;
        }));
        ++expected_tx;
    }
    assert(h.wait_until([&] { return (h.io_read8(0x1) & 0x04) == 0; })); // !tx_ready
    h.send_guest_frame(h.make_frame(64, 0xEE));
    assert(h.wait_until([&] { return (h.io_read8(0x1) & 0x10) != 0; })); // tx_overflow
    h.set_host_tx_consumed(1, expected_tx);
    assert(h.wait_until([&] { return (h.io_read8(0x1) & 0x04) != 0; })); // tx_ready again
    std::cout << "[PASS] 6. TX ring full sets tx_overflow and recovers\n";

    // 7. CMD_RESET clears ISR/IMR/overflow.
    h.io_write8(0x0, 0x01); // CMD_RESET
    assert((h.io_read8(0x1) & 0x10) == 0);
    assert(h.io_read8(0x2) == 0);
    assert(h.io_read8(0x3) == 0);

    // 8. Generation bump resets counters and updates MAC.
    const std::array<uint8_t, 6> mac2 = {0x02, 0xFE, 0x53, 0xAA, 0xBB, 0xCC};
    h.set_host_ctl(2, true, true, mac2);
    assert(h.wait_until([&] {
        return h.io_read8(0x0) == 0xF5 && h.io_read8(0xA) == mac2[0] && h.io_read8(0xF) == mac2[5] &&
               static_cast<uint32_t>(h.ddr_word(kCoreTxProduced) & 0xFFFFFFFFu) == 0 &&
               static_cast<uint16_t>((h.ddr_word(kCoreTxProduced) >> 32) & 0xFFFFu) == 2;
    }));
    std::cout << "[PASS] 7-8. CMD_RESET and generation bump reset state cleanly\n";

    // 9. hold=1 freezes DDR transactions.
    h.dut.hold = 1;
    h.step(50);
    uint64_t r0 = h.ddr_reads, w0 = h.ddr_writes;
    h.step(200);
    assert(h.ddr_reads == r0 && h.ddr_writes == w0);
    std::cout << "[PASS] 9. hold freezes DDR traffic\n";

    std::cout << "ALL net_bridge_tb CHECKS PASSED (cycles=" << h.cycles
              << " reads=" << h.ddr_reads << " writes=" << h.ddr_writes << ")\n";
    return 0;
}

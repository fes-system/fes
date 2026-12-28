// SPDX-License-Identifier: MIT
// Co-simulation bench: derived DE25 pc386_uart + pc386_uart_bridge paired with
// a simulated 64 KiB fes.fabric.pc386-serial DDR window.
#include <cassert>
#include <cstdint>
#include <cstdio>
#include <cstring>
#include <vector>

#include "Vuart_bridge_sim_top.h"
#include "verilated.h"

namespace {

constexpr uint32_t kWinBase = 0x02580000u; // matches FES_PC386_SERIAL_WINDOW_OFFSET (relative)
constexpr uint32_t kMagic   = 0x53455231u; // "SER1"
constexpr uint32_t kHostCtl = 0x0000u;
constexpr uint32_t kHostTxC = 0x0008u;
constexpr uint32_t kHostRxP = 0x0010u;
constexpr uint32_t kCoreTxP = 0x0040u;
constexpr uint32_t kCoreRxC = 0x0048u;
constexpr uint32_t kTxRing  = 0x1000u;
constexpr uint32_t kRxRing  = 0x5000u;
constexpr uint32_t kSlots   = 2048u;

constexpr uint64_t kCtlEnable = 1ULL << 48;
constexpr uint64_t kCtlCts    = 1ULL << 49;
constexpr uint64_t kCtlDsr    = 1ULL << 50;
constexpr uint64_t kCtlRi     = 1ULL << 51;
constexpr uint64_t kCtlDcd    = 1ULL << 52;
constexpr uint64_t kCtlTurbo  = 1ULL << 53;

constexpr uint64_t kStatDtr      = 1ULL << 48;
constexpr uint64_t kStatRts      = 1ULL << 49;
constexpr uint64_t kStatOverflow = 1ULL << 50;

struct Bench {
    Vuart_bridge_sim_top top;
    std::vector<uint8_t> ddr;
    uint32_t ddr_writes = 0;
    uint32_t ddr_reads  = 0;
    bool pending_rd = false;
    uint32_t pending_rd_off = 0;
    int pending_rd_delay = 0;
    uint32_t base_addr_w = 0;

    Bench() : ddr(0x10000, 0) {
        top.clk = 0;
        top.reset = 1;
        top.hold = 0;
        top.access = 0;
        top.write = 0;
        top.address = 0;
        top.wdata = 0;
        top.mem_waitrequest = 0;
        top.mem_readdatavalid = 0;
        top.mem_readdata = 0;
        for (int i = 0; i < 8; ++i) tick();
        top.reset = 0;
    }

    uint64_t read64(uint32_t off) const {
        uint64_t v = 0;
        std::memcpy(&v, &ddr[off], 8);
        return v;
    }

    void write64(uint32_t off, uint64_t v) {
        std::memcpy(&ddr[off], &v, 8);
    }

    uint32_t decode_off(uint32_t word_addr) const {
        uint64_t byte_addr = static_cast<uint64_t>(word_addr) << 3;
        // FES_APPLICATION_HPS_DDR_WINDOW_BASE + FES_PC386_SERIAL_WINDOW_OFFSET
        uint64_t off = byte_addr & 0xFFFFu;
        return static_cast<uint32_t>(off);
    }

    void tick() {
        top.mem_readdatavalid = 0;
        if (pending_rd) {
            if (pending_rd_delay == 0) {
                top.mem_readdatavalid = 1;
                top.mem_readdata = read64(pending_rd_off);
                pending_rd = false;
            } else {
                --pending_rd_delay;
            }
        }
        top.clk = 0;
        top.eval();
        // Sample Avalon-MM request before rising edge
        bool do_wr = top.mem_write && !top.mem_waitrequest;
        bool do_rd = top.mem_read && !top.mem_waitrequest;
        uint32_t off = decode_off(top.mem_address);
        uint64_t wdata = top.mem_writedata;
        top.clk = 1;
        top.eval();
        if (do_wr) {
            assert((off + 8) <= ddr.size());
            write64(off, wdata);
            ++ddr_writes;
        }
        if (do_rd) {
            assert(!pending_rd);
            assert((off + 8) <= ddr.size());
            pending_rd = true;
            pending_rd_off = off;
            pending_rd_delay = 2;
            ++ddr_reads;
        }
    }

    void run(int cycles) {
        for (int i = 0; i < cycles; ++i) tick();
    }

    void uart_wr(uint8_t addr, uint8_t val) {
        top.access = 1;
        top.write = 1;
        top.address = addr;
        top.wdata = val;
        tick();
        top.access = 0;
        top.write = 0;
        tick();
    }

    uint8_t uart_rd(uint8_t addr) {
        top.access = 1;
        top.write = 0;
        top.address = addr;
        top.eval();
        uint8_t v = top.rdata;
        tick();
        top.access = 0;
        tick();
        return v;
    }

    void set_host_ctl(uint16_t gen, uint64_t bits) {
        write64(kHostCtl, static_cast<uint64_t>(kMagic) | (static_cast<uint64_t>(gen) << 32) | bits);
    }

    void host_push_rx(uint32_t& rx_prod, uint16_t gen, const std::vector<uint8_t>& bytes) {
        for (uint8_t b : bytes) {
            write64(kRxRing + (rx_prod % kSlots) * 8u, b);
            ++rx_prod;
        }
        write64(kHostRxP, static_cast<uint64_t>(rx_prod) | (static_cast<uint64_t>(gen) << 32));
    }

    std::vector<uint8_t> host_drain_tx(uint32_t& tx_cons, uint16_t gen) {
        uint64_t word = read64(kCoreTxP);
        uint32_t prod = static_cast<uint32_t>(word & 0xFFFFFFFFu);
        std::vector<uint8_t> out;
        while (tx_cons != prod) {
            out.push_back(static_cast<uint8_t>(read64(kTxRing + (tx_cons % kSlots) * 8u) & 0xFFu));
            ++tx_cons;
        }
        if (!out.empty()) {
            write64(kHostTxC, static_cast<uint64_t>(tx_cons) | (static_cast<uint64_t>(gen) << 32));
        }
        return out;
    }
};

} // namespace

int main(int argc, char** argv) {
    Verilated::commandArgs(argc, argv);
    Bench b;

    // 1. Inactive host: zero DDR writes, TX drains cleanly, modem lines low.
    b.uart_wr(3, 0x80); // DLAB=1
    b.uart_wr(0, 0x01); // DLL=1 -> 115200 baud
    b.uart_wr(1, 0x00);
    b.uart_wr(3, 0x03); // 8N1
    b.uart_wr(2, 0x07); // FCR enable + clear
    b.uart_wr(0, 'X');
    b.run(20000);
    assert(b.ddr_writes == 0);
    assert((b.uart_rd(6) & 0xF0) == 0x00);
    std::printf("PASS 1: inactive host (0 writes, modem lines low)\n");

    // 2. Activate host (gen=1, turbo=0), toggle DTR/RTS, send TX bytes.
    uint16_t gen = 1;
    uint32_t tx_cons = 0, rx_prod = 0;
    b.set_host_ctl(gen, kCtlEnable | kCtlCts | kCtlDsr);
    b.run(1000);
    b.uart_wr(4, 0x0B); // MCR: DTR=1, RTS=1, OUT2=1
    b.run(500);
    uint64_t ctp = b.read64(kCoreTxP);
    assert(((ctp >> 32) & 0xFFFFu) == gen);
    assert((ctp & kStatDtr) && (ctp & kStatRts) && !(ctp & kStatOverflow));

    const char* msg = "ATDT127.0.0.1\r";
    for (const char* p = msg; *p; ++p) {
        while ((b.uart_rd(5) & 0x20) == 0) b.run(100);
        b.uart_wr(0, static_cast<uint8_t>(*p));
    }
    b.run(250000); // wait for 115200 baud shifting (14 bytes * ~87us @ 100MHz ~ 122k cycles)
    auto got_tx = b.host_drain_tx(tx_cons, gen);
    assert(std::string(got_tx.begin(), got_tx.end()) == msg);
    std::printf("PASS 2: active TX + DTR/RTS (%zu bytes @ 115200 baud)\n", got_tx.size());

    // 3. Modem lines + delta + IRQ 4
    b.uart_wr(1, 0x08); // IER: modem status IRQ
    b.set_host_ctl(gen, kCtlEnable | kCtlCts | kCtlDsr | kCtlRi | kCtlDcd);
    b.run(500);
    assert(b.top.irq == 1);
    uint8_t msr = b.uart_rd(6);
    assert((msr & 0xF0) == 0xF0); // DCD, RI, DSR, CTS high
    assert((msr & 0x08) != 0);    // DDCD set
    std::printf("PASS 3: modem lines + MSR deltas + IRQ 4\n");

    // 4. RX delivery + backpressure in 16550A FIFO mode (32 bytes, 0 overruns!)
    b.uart_wr(1, 0x01); // RDA IRQ
    std::vector<uint8_t> rx_fifo_bytes;
    for (int i = 0; i < 32; ++i) rx_fifo_bytes.push_back(static_cast<uint8_t>(0x41 + (i % 26)));
    b.host_push_rx(rx_prod, gen, rx_fifo_bytes);
    std::vector<uint8_t> guest_rx;
    for (int guard = 0; guard < 50000 && guest_rx.size() < 32; ++guard) {
        b.tick();
        if (guard % 50 == 0) {
            uint8_t lsr = b.uart_rd(5);
            assert((lsr & 0x02) == 0); // LSR.OE must stay 0!
            if (lsr & 0x01) guest_rx.push_back(b.uart_rd(0));
        }
    }
    assert(guest_rx == rx_fifo_bytes);
    std::printf("PASS 4a: 16550A FIFO RX backpressure (32 bytes, 0 overruns)\n");

    // 4b. RX delivery + backpressure in 16450 non-FIFO mode (16 bytes, 0 overruns!)
    b.uart_wr(2, 0x00); // FCR disable -> 16450 mode
    std::vector<uint8_t> rx_16450;
    for (int i = 0; i < 16; ++i) rx_16450.push_back(static_cast<uint8_t>(0x61 + i));
    b.host_push_rx(rx_prod, gen, rx_16450);
    guest_rx.clear();
    for (int guard = 0; guard < 50000 && guest_rx.size() < 16; ++guard) {
        b.tick();
        if (guard % 80 == 0) {
            uint8_t lsr = b.uart_rd(5);
            assert((lsr & 0x02) == 0); // LSR.OE must stay 0!
            if (lsr & 0x01) guest_rx.push_back(b.uart_rd(0));
        }
    }
    assert(guest_rx == rx_16450);
    std::printf("PASS 4b: 16450 non-FIFO RX backpressure (16 bytes, 0 overruns)\n");

    // 5. Turbo baud (1 MHz bit tick = ~10 us/byte vs ~87 us/byte at 115200 baud)
    b.uart_wr(2, 0x07); // FCR enable
    b.set_host_ctl(gen, kCtlEnable | kCtlCts | kCtlDsr | kCtlDcd | kCtlTurbo);
    b.run(500);
    std::vector<uint8_t> turbo_bytes;
    for (int i = 0; i < 16; ++i) turbo_bytes.push_back(static_cast<uint8_t>('0' + (i % 10)));
    for (uint8_t c : turbo_bytes) {
        while ((b.uart_rd(5) & 0x20) == 0) b.run(20);
        b.uart_wr(0, c);
    }
    // 16 bytes @ turbo (~10us * 16 = 160us = 16k cycles at 100MHz) completes well before 35k cycles!
    b.run(35000);
    auto got_turbo = b.host_drain_tx(tx_cons, gen);
    assert(got_turbo == turbo_bytes);
    std::printf("PASS 5: turbo_baud TX (%zu bytes in <=35k cycles)\n", got_turbo.size());

    // 6. Generation bump resets cursors cleanly + ring wraparound (>2048 bytes TX and RX)
    gen = 2;
    tx_cons = 0;
    rx_prod = 0;
    b.write64(kHostTxC, static_cast<uint64_t>(gen) << 32);
    b.write64(kHostRxP, static_cast<uint64_t>(gen) << 32);
    b.set_host_ctl(gen, kCtlEnable | kCtlCts | kCtlDsr | kCtlTurbo);
    b.run(600);
    assert((b.read64(kCoreTxP) & 0xFFFFFFFFu) == 0u);
    assert((b.read64(kCoreRxC) & 0xFFFFFFFFu) == 0u);

    // Push & drain 2100 TX bytes in chunks to wrap TxRing past 2048
    std::vector<uint8_t> sent_all, recv_all;
    for (int i = 0; i < 2100; ++i) {
        uint8_t ch = static_cast<uint8_t>(i & 0xFF);
        while ((b.uart_rd(5) & 0x20) == 0) {
            auto d = b.host_drain_tx(tx_cons, gen);
            recv_all.insert(recv_all.end(), d.begin(), d.end());
            b.run(20);
        }
        b.uart_wr(0, ch);
        sent_all.push_back(ch);
        if ((i & 63) == 63) {
            b.run(2000);
            auto d = b.host_drain_tx(tx_cons, gen);
            recv_all.insert(recv_all.end(), d.begin(), d.end());
        }
    }
    for (int k = 0; k < 20; ++k) {
        b.run(2000);
        auto d = b.host_drain_tx(tx_cons, gen);
        recv_all.insert(recv_all.end(), d.begin(), d.end());
    }
    assert(recv_all == sent_all);
    assert((b.read64(kCoreTxP) & kStatOverflow) == 0);
    std::printf("PASS 6: gen bump + TxRing wraparound (%zu bytes, 0 overflow)\n", recv_all.size());

    std::printf("ALL UART BRIDGE CO-SIM CHECKS PASSED\n");
    return 0;
}

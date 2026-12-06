#include "Vfes_aica_boot.h"

#include <array>
#include <cassert>
#include <cstdint>
#include <cstdio>
#include <fstream>
#include <vector>

class Bench {
    Vfes_aica_boot dut_;
    std::vector<uint32_t> wave_ = std::vector<uint32_t>(2 * 1024 * 1024 / 4);
    uint64_t cycle_ = 0;
    unsigned wait_ = 0;
    bool busy_ = false, write_ = false;
    uint32_t word_ = 0, mask_ = 0, data_ = 0;

public:
    Bench() {
        dut_.reset = 1;
        dut_.g2_valid = dut_.g2_pio = dut_.g2_write = dut_.wave_ready = 0;
        dut_.g2_address = dut_.g2_mask = dut_.g2_wdata = dut_.wave_rdata = 0;
        step();
        dut_.reset = 0;
    }

    void step() {
        dut_.clk = 0;
        dut_.wave_ready = 0;
        dut_.eval();
        if (dut_.wave_valid) {
            if (!busy_) {
                busy_ = true;
                write_ = dut_.wave_write;
                word_ = dut_.wave_word;
                mask_ = dut_.wave_mask;
                data_ = dut_.wave_wdata;
                wait_ = cycle_ % 7;
            }
            assert(write_ == bool(dut_.wave_write) && word_ == dut_.wave_word);
            assert(mask_ == dut_.wave_mask && data_ == dut_.wave_wdata);
            if (wait_ == 0) {
                auto& word = wave_[word_];
                if (write_)
                    for (unsigned i = 0; i < 4; ++i)
                        if (mask_ & (1u << i))
                            word = (word & ~(0xffu << (8 * i))) | (data_ & (0xffu << (8 * i)));
                dut_.wave_ready = 1;
                dut_.wave_rdata = word;
                busy_ = false;
            } else {
                --wait_;
            }
        } else {
            assert(!busy_);
        }
        dut_.clk = 1;
        dut_.eval();
        ++cycle_;
        if (dut_.arm_fault) {
            std::fprintf(stderr, "ARM fault pc=%08x op=%08x at cycle %llu\n",
                         dut_.arm_pc, dut_.arm_fault_op, static_cast<unsigned long long>(cycle_));
            std::abort();
        }
    }

    uint32_t g2(unsigned addr, bool write = false, uint32_t data = 0, unsigned mask = 15, bool pio = true) {
        dut_.g2_address = addr;
        dut_.g2_valid = 1;
        dut_.g2_pio = pio;
        dut_.g2_write = write;
        dut_.g2_wdata = data;
        dut_.g2_mask = mask;
        const auto limit = cycle_ + 10000;
        do {
            step();
            assert(dut_.g2_selected && cycle_ < limit);
        } while (!dut_.g2_ready);
        const uint32_t value = dut_.g2_rdata;
        step();
        dut_.g2_valid = 0;
        return value;
    }

    void advance(unsigned n) { while (n--) step(); }
    bool main_irq() const { return dut_.main_irq; }
    uint32_t pc() const { return dut_.arm_pc; }
    uint64_t cycle() const { return cycle_; }
};

static void boot_with_fiq() {
    constexpr unsigned wave = 0x00800000;
    Bench b;
    b.g2(0x00702c00, true, 0x0301);
    b.g2(wave, true, 0xea000006, 15, false); // Reset vector to 0x20.
    b.g2(wave + 0x1c, true, 0xea00000f, 15, false); // FIQ vector to 0x60.
    const std::array<uint32_t, 9> driver{
        0xe321f0d1, 0xe3a0dc02, // FIQ mode, sp = 0x200.
        0xe321f0d3, 0xe3a0db01, // Supervisor mode, sp = 0x400.
        0xe321f093, 0xe3a00c01, // Enable FIQ, r0 = 0x100.
        0xe580d000, 0xe2800004, // Publish supervisor sp.
        0xeafffffe,
    };
    const std::array<uint32_t, 14> handler{
        0xe24ee004, 0xe52de004, // Push return address onto FIQ stack.
        0xe3a08f41, 0xe588d000, // Publish handler sp to RAM.
        0xe59f9018, 0xe3a0a020, // Load SCIPD address and the SCPU mask.
        0xe589a004, 0xe59f9010, // Acknowledge SCPU, load M latch address.
        0xe3a0a001, 0xe589a000, // Acknowledge latched level.
        0xe8fd8000, 0xe1a00000, // Exception return on the FIQ stack.
        0x008028a0, 0x00802d04,
    };
    for (unsigned i = 0; i < driver.size(); ++i)
        b.g2(wave + 0x20 + 4*i, true, driver[i], 15, false);
    for (unsigned i = 0; i < handler.size(); ++i)
        b.g2(wave + 0x60 + 4*i, true, handler[i], 15, false);
    b.g2(wave + 0x1ffffc, true, 0x11223344);
    b.g2(wave + 0x1ffffc, true, 0xaaffccff, 5);
    assert(b.g2(wave + 0x1ffffc) == 0x11ff33ff && b.g2(wave) == 0xea000006);
    b.g2(0x00700000, true, 0xffffffff);
    assert(b.g2(0x00700000) == 0x47ff);
    b.g2(0x00700000, true, 0xa000, 2);
    assert(b.g2(0x00700000) == 0x00ff);
    assert(b.g2(wave + 0x100) == 0 && b.pc() == 0);
    b.g2(0x00702c00, true, 0x0300);
    b.advance(512);
    assert(b.g2(wave + 0x100) == 0x400);
    b.g2(0x0070289c, true, 0x20);
    b.g2(0x007028a0, true, 0x20);
    b.advance(512);
    assert(b.g2(wave + 0x104) == 0x1fc);
    assert(b.g2(0x007028a0) == 0x400); // Only the sample remains pending.
    assert(b.pc() == 0x40); // Returned to the supervisor loop.
    b.g2(0x007028b4, true, 0x400);
    assert(b.main_irq());
    b.g2(0x007028bc, true, 0x400);
    assert(!b.main_irq());
    b.g2(0x00702c00, true, 0x301);
    b.g2(wave + 0x100, true, 0);
    b.advance(512);
    assert(b.pc() == 0 && b.g2(wave + 0x100) == 0);
    b.g2(0x00702c00, true, 0x300);
    b.advance(512);
    assert(b.g2(wave + 0x100) == 0x400);
    std::puts("AICA: G2 DMA, masked wave RAM, ARM reset, FIQ and exception return");
}

static void replay_driver(const char* wave_file) {
    Bench b;
    std::ifstream input(wave_file, std::ios::binary);
    assert(input);
    b.g2(0x00702c00, true, 0x301);
    unsigned size = 0;
    for (std::array<uint8_t, 4> bytes; input.read(reinterpret_cast<char*>(bytes.data()), 4); size += 4) {
        assert(size < 0x200000);
        uint32_t word = 0;
        for (unsigned i = 0; i < bytes.size(); ++i) word |= uint32_t(bytes[i]) << (8 * i);
        if (word) b.g2(0x00800000 + size, true, word, 15, false);
    }
    assert(input.eof() && size == 0x200000);
    b.g2(0x00702c00, true, 0x300);
    const auto release = b.cycle();
    for (unsigned i = 0; i < 2000; ++i) {
        b.advance(2270);
        if (b.g2(0x008000f8) == 0x43455845) {
            std::printf("Stock driver wrote EXEC after %llu fabric cycles\n",
                        static_cast<unsigned long long>(b.cycle() - release));
            return;
        }
    }
    std::fprintf(stderr, "Stock driver did not post EXEC, ARM PC=%08x\n", b.pc());
    std::abort();
}

int main(int argc, char** argv) {
    assert(argc <= 2);
    boot_with_fiq();
    if (argc == 2) replay_driver(argv[1]);
}

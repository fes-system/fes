#include "Vfes_aica_boot_io.h"
#include "native/dreamcast/bios_g2_devices.h"

#include <array>
#include <cassert>
#include <cstdint>
#include <cstdio>

class Fixture {
    Vfes_aica_boot_io dut_;
    AicaStartup reference_;
    uint64_t cycles_ = 0;
    unsigned samples_ = 0;
    static constexpr uint32_t base = 0x00700000;

    void clock() {
        dut_.clk = 0;
        dut_.eval();
        dut_.clk = 1;
        dut_.eval();
    }

public:
    Fixture() {
        dut_.reset = 1;
        dut_.valid = 0;
        dut_.arm = 0;
        dut_.write = 0;
        dut_.offset = 0;
        dut_.byte_enable = 0;
        dut_.wdata = 0;
        clock();
        dut_.reset = 0;
    }

    void compare_lines() const {
        assert(bool(dut_.main_irq) == reference_.interrupt());
        assert(bool(dut_.arm_reset) == !reference_.arm().enabled());
        assert(bool(dut_.arm_fiq) == reference_.arm_fiq());
    }

    void advance(unsigned count = 1) {
        while (count--) {
            const auto next = ++cycles_ * 44'100 / 100'000'000;
            if (next != samples_) {
                reference_.tick(false);
                ++samples_;
            }
            clock();
        }
        compare_lines();
    }

    unsigned samples() const { return samples_; }

    uint16_t access(uint16_t offset, bool write = false, uint16_t value = 0, unsigned mask = 3,
                    bool arm = false) {
        // Keep individual register transactions off the sample edge. A
        // separate test below exercises simultaneous timer wrap and clear.
        if ((cycles_ + 1) * 44'100 / 100'000'000 != samples_)
            advance();
        dut_.valid = 1;
        dut_.offset = offset & ~3u;
        dut_.arm = arm;
        dut_.write = write;
        dut_.byte_enable = mask;
        dut_.wdata = value;
        dut_.clk = 0;
        dut_.eval();
        assert(dut_.selected);
        const uint16_t observed = dut_.rdata;
        uint32_t expected = 0;
        if (arm) {
            if (write)
                reference_.arm_write(0x00800000 + offset, mask == 3 ? 2 : 1, value);
            else
                expected = reference_.arm_read(0x00800000 + offset, 2);
        } else {
            assert(reference_.access(base + offset, true, write, mask, value, expected));
        }
        advance();
        dut_.valid = 0;
        if (!write) assert(observed == expected);
        return observed;
    }

    void simultaneous_clear_and_wrap() {
        constexpr unsigned pending = 0x400 | 0x40;
        access(0x2890, true, 0xff);
        const unsigned edge = ((samples_ + 1) * 100'000'000ull + 44'099) / 44'100;
        advance(edge - cycles_ - 1);
        dut_.valid = dut_.write = 1;
        dut_.offset = 0x28a4;
        dut_.byte_enable = 3;
        dut_.wdata = pending;
        uint32_t reply;
        assert(reference_.access(base + 0x28a4, true, true, 3, pending, reply));
        advance();
        dut_.valid = 0;
        assert((access(0x28a0) & pending) == pending);
    }
};

int main() {
    Fixture f;
    assert(f.access(0x2c00) == 0);
    f.access(0x2c00, true, 0x0301);
    f.access(0x2c00, true, 0x0200, 2);
    assert(f.access(0x2c00) == 0x0201);

    // Both CPUs see the same timer and pending registers. AICA's ARM latch
    // holds the first level until M is written even when that source clears.
    f.access(0x28a8, true, 0x20); // SCPU level 1.
    f.access(0x28ac, true, 0x40); // Timer A level 2.
    f.access(0x289c, true, 0x60);
    f.access(0x28b4, true, 0x40);
    f.access(0x28a0, true, 0x20);
    f.access(0x2890, true, 0x1ff); // Wrap on second sample.
    f.access(0x2894, true, 0x200);
    f.access(0x2c00, true, 0x0300);
    assert(f.access(0x28a0) == 0x20);
    assert(f.access(0x2d00, false, 0, 3, true) == 0);
    f.access(0x28b8, true, 0x20); // Main-side event does not update SC latch.
    assert(f.access(0x2d00, false, 0, 3, true) == 0);
    f.advance(4540);
    assert(f.samples() == 2);
    assert(f.access(0x28a0, false, 0, 3, true) == 0x460);
    assert(f.access(0x28b8) == 0x460);
    assert(f.access(0x2d00, false, 0, 3, true) == 1);
    f.access(0x28a4, true, 0x20, 3, true);
    assert(f.access(0x2d00, false, 0, 3, true) == 1);
    f.access(0x2d04, true, 1, 3, true);
    assert(f.access(0x2d00, false, 0, 3, true) == 2);
    f.access(0x28a4, true, 0x40, 3, true);
    f.access(0x2d04, true, 1, 3, true);
    f.access(0x28bc, true, 0x40);
    assert(f.access(0x28b8) == 0x420);
    f.simultaneous_clear_and_wrap();

    // No host work for 10 ms. At 100 MHz this spans exactly 441 samples
    // regardless of the fractional phase at the start of the interval.
    const unsigned before = f.samples();
    f.access(0x2890, true, 0x100);
    f.advance(1'000'000);
    assert(f.samples() == before + 441);
    assert(f.access(0x2890) == 0x100 + 220);
    assert((f.access(0x2894) & 255) == (f.samples() / 4));
    std::puts("AICA boot I/O: reset, timer, SH-4 IRQ and ARM FIQ match the headless reference");
}

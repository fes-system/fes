#pragma once

#include "aica_arm.h"

#include <array>
#include <cstdint>
#include <vector>

// CPU accesses to the G2 expansion port with no adapter fitted. This
// does not service expansion DMA or other unmodeled G2 registers.
inline bool empty_g2_expansion_access(uint32_t address, bool pio, uint32_t& rdata) {
    if (!pio || address < 0x01000000 || address >= 0x02000000)
        return false;
    rdata = 0;
    return true;
}

// Wave RAM, register state and ARM execution for headless AICA bring-up.
class AicaStartup {
    static constexpr uint32_t wave_base = 0x00800000;
    static constexpr uint32_t wave_size = 2 * 1024 * 1024;
    std::vector<uint8_t> wave_ram_ = std::vector<uint8_t>(wave_size);
    uint32_t master_control_ = 0;
    uint32_t arm_video_control_ = 0;
    std::array<uint32_t, 3> timers_{};
    std::array<unsigned, 3> dividers_{};
    std::array<uint32_t, 2> irq_enable_{};
    std::array<uint32_t, 2> irq_pending_{};
    std::array<uint32_t, 3> irq_level_{};
    uint32_t arm_irq_input_level_ = 0;
    bool arm_irq_input_ = false;
    uint32_t arm_irq_latch_ = 0;
    bool arm_irq_pending_ = false;
    AicaArm arm_;
    static uint16_t voice_mask(unsigned field) {
        static constexpr uint16_t masks[18] = {
            0x47ff, 0xffff, 0xffff, 0xffff, 0xffdf, 0x7fff, 0x7bff, 0xffff,
            0x00ff, 0x0f1f, 0xff7f, 0x1fff, 0x1fff, 0x1fff, 0x1fff, 0x1fff,
            0x1f1f, 0x1f1f
        };
        return masks[field];
    }
    std::array<std::array<uint32_t, 18>, 64> voices_{};
    std::array<uint32_t, 18> effect_output_{};
    std::array<uint32_t, 128> coefficients_{};
    std::array<uint32_t, 64> addresses_{};
    std::array<uint32_t, 512> program_{};
    std::array<uint32_t, (0x45c8 - 0x4000) / 4> dsp_work_{};

public:
    template<class Archive> void checkpoint(Archive& a) {
        a(wave_ram_, master_control_, arm_video_control_, timers_, dividers_, irq_enable_, irq_pending_,
          irq_level_, arm_irq_input_level_, arm_irq_input_, arm_irq_latch_, arm_irq_pending_,
          arm_, voices_, effect_output_, coefficients_, addresses_, program_, dsp_work_);
    }
    void tick(bool clock_arm = true) {
        if (clock_arm)
            arm_.tick(*this);
        uint32_t events = 1u << 10; // A sample period elapsed.
        for (unsigned i = 0; i < timers_.size(); ++i) {
            if (++dividers_[i] == (1u << (timers_[i] >> 8))) {
                dividers_[i] = 0;
                const uint32_t count = (timers_[i] + 1) & 0xff;
                timers_[i] = (timers_[i] & 0x700) | count;
                if (count == 0)
                    events |= 1u << (6 + i);
            }
        }
        for (auto& pending : irq_pending_)
            pending |= events;
        update_arm_interrupt();
    }

    bool interrupt() const {
        return (irq_pending_[1] & irq_enable_[1]) != 0;
    }

    bool arm_fiq() const { return arm_irq_pending_; }
    const AicaArm& arm() const { return arm_; }

private:
    void latch_arm_interrupt() {
        if (arm_irq_pending_ || !arm_irq_input_) return;
        arm_irq_latch_ = arm_irq_input_level_;
        arm_irq_pending_ = true;
    }

    void update_arm_interrupt() {
        const uint32_t pending = irq_pending_[0] & irq_enable_[0];
        arm_irq_input_ = pending != 0;
        if (!pending) return;
        unsigned source = 0;
        while (!(pending & (1u << source))) ++source;
        if (source > 7) source = 7; // Sources 8–10 share the last level selector.
        arm_irq_input_level_ = 0;
        for (unsigned i = 0; i < 3; ++i)
            arm_irq_input_level_ |= ((irq_level_[i] >> source) & 1) << i;
        latch_arm_interrupt();
    }

public:
    uint32_t arm_read(uint32_t address, unsigned width) {
        address &= 0x00ffffff;
        if (address < wave_base) {
            const auto idx = (address & (wave_size - 1)) & ~(width - 1);
            uint32_t word = 0;
            for (unsigned i = 0; i < width; ++i) word |= uint32_t(wave_ram_[idx + i]) << (8 * i);
            const unsigned rot = (address & 3) * 8;
            return width == 4 && rot ? (word >> rot) | (word << (32 - rot)) : word;
        }
        const unsigned offset = address & 0x7fff;
        if (offset == 0x2d00) return arm_irq_latch_;
        if (offset == 0x2d04) return 0;
        uint32_t word = 0;
        access(0x00700000 + (offset & ~3u), true, false, 0xf, 0, word);
        return (word >> (8 * (offset & 3))) & (width == 1 ? 0xffu : 0xffffu);
    }

    void arm_write(uint32_t address, unsigned width, uint32_t value) {
        address &= 0x00ffffff;
        if (address < wave_base) {
            const auto idx = (address & (wave_size - 1)) & ~(width - 1);
            for (unsigned i = 0; i < width; ++i) wave_ram_[idx + i] = uint8_t(value >> (8 * i));
            return;
        }
        const unsigned offset = address & 0x7fff;
        if (offset == 0x2d00) return;
        if (offset == 0x2d04) {
            if (value & 1) {
                arm_irq_pending_ = false;
                latch_arm_interrupt();
            }
            return;
        }
        uint32_t reply = 0;
        const unsigned lane = offset & 3;
        access(0x00700000 + (offset & ~3u), true, true, (width == 1 ? 1u : 3u) << lane,
               value << (8 * lane), reply);
    }

    bool access(uint32_t address, bool pio, bool write, uint8_t mask, uint32_t wdata, uint32_t& rdata) {
        if (address >= wave_base && address < wave_base + wave_size) {
            auto* word = &wave_ram_[address - wave_base];
            rdata = 0;
            for (unsigned lane = 0; lane < 4; ++lane) {
                if (write && (mask & (1u << lane)))
                    word[lane] = static_cast<uint8_t>(wdata >> (8 * lane));
                rdata |= uint32_t(word[lane]) << (8 * lane);
            }
            return true;
        }

        if (!pio)
            return false;
        const uint32_t lanes = ((mask & 1) ? 0xffu : 0u) | ((mask & 2) ? 0xff00u : 0u);
        const unsigned offset = address - 0x00700000;
        const unsigned irq = offset >= 0x28b4 ? 1 : 0;
        uint32_t* reg;
        uint32_t writable;
        switch (offset) {
        case 0x2800: // Master volume, DAC width, memory size and mono.
            reg = &master_control_;
            writable = 0x830f;
            break;
        case 0x2890:
        case 0x2894:
        case 0x2898: {
            const unsigned index = (offset - 0x2890) / 4;
            reg = &timers_[index];
            writable = 0x7ff;
            if (write && ((*reg ^ wdata) & lanes & 0x700))
                dividers_[index] = 0;
            break;
        }
        case 0x289c:
        case 0x28b4:
            reg = &irq_enable_[irq];
            writable = 0x7ff;
            break;
        case 0x28a0:
        case 0x28b8:
            if (write && (wdata & lanes & (1u << 5))) {
                irq_pending_[irq] |= 1u << 5;
                if (irq == 0) update_arm_interrupt();
            }
            rdata = irq_pending_[irq];
            return true;
        case 0x28a4:
        case 0x28bc:
            if (write) {
                irq_pending_[irq] &= ~(wdata & lanes & 0x7ff);
                if (irq == 0) update_arm_interrupt();
            }
            rdata = 0;
            return true;
        case 0x28a8:
        case 0x28ac:
        case 0x28b0:
            reg = &irq_level_[(offset - 0x28a8) / 4];
            writable = 0xff;
            break;
        case 0x2c00: { // ARM reset and video mode.
            const uint32_t selected = lanes & 0xff01;
            if (write) {
                arm_video_control_ = (arm_video_control_ & ~selected) | (wdata & selected);
                if (selected & 1) {
                    if (!arm_.enabled() && !(wdata & 1)) {
                        arm_irq_input_ = false;
                        arm_irq_input_level_ = 0;
                        arm_irq_pending_ = false;
                        arm_irq_latch_ = 0;
                    }
                    arm_.reset_pin(wdata & 1);
                }
            }
            rdata = arm_video_control_;
            return true;
        }
        default:
            if (offset < 0x2000 && (offset & 0x7f) < 0x48) {
                const unsigned field = (offset & 0x7f) / 4;
                reg = &voices_[offset / 0x80][field];
                writable = voice_mask(field);
            } else if (offset >= 0x2000 && offset < 0x2048) {
                reg = &effect_output_[(offset - 0x2000) / 4];
                writable = 0x0f1f;
            } else if (offset >= 0x3000 && offset < 0x3200) {
                reg = &coefficients_[(offset - 0x3000) / 4];
                writable = 0xfff8;
            } else if (offset >= 0x3200 && offset < 0x3300) {
                reg = &addresses_[(offset - 0x3200) / 4];
                writable = 0xffff;
            } else if (offset >= 0x3400 && offset < 0x3c00) {
                reg = &program_[(offset - 0x3400) / 4];
                writable = 0xffff;
            } else if (offset >= 0x4000 && offset < 0x45c8) {
                // TEMP and MEMS have 24-bit entries. MIXS has 20-bit
                // entries. The low part is in the first of two words.
                reg = &dsp_work_[(offset - 0x4000) / 4];
                if (offset >= 0x45c0)
                    writable = 0; // External audio inputs.
                else if (offset >= 0x4580 || (offset & 4))
                    writable = 0xffff;
                else
                    writable = offset >= 0x4500 ? 0xf : 0xff;
            } else {
                return false;
            }
            break;
        }
        if (write) {
            const uint32_t selected = lanes & writable;
            *reg = (*reg & ~selected) | (wdata & selected);
            if (offset == 0x289c) update_arm_interrupt();
        }
        rdata = *reg;
        return true;
    }
};

// G2 endpoint for the Japanese Rockwell modem during a disconnected boot.
// Each modem register occupies the low byte of a 32-bit G2 word.
class OfflineModem {
    enum class Stage { power_off, reset, controller_test, dsp_test, idle };
    static constexpr uint64_t test_cycles = 10'000'000; // 50 ms at 200 MHz.
    Stage stage_ = Stage::power_off;
    std::array<uint8_t, 33> registers_{};
    uint64_t deadline_ = 0;

    void set_test_word(unsigned low, unsigned high, uint16_t value) {
        registers_[low] = static_cast<uint8_t>(value);
        registers_[high] = static_cast<uint8_t>(value >> 8);
    }

    void advance(uint64_t cycle) {
        if (stage_ == Stage::controller_test && cycle >= deadline_) {
            stage_ = Stage::dsp_test;
            deadline_ += test_cycles;
            set_test_word(0x1a, 0x1b, 0xf083);
            set_test_word(0x18, 0x19, 0x46ee);
            set_test_word(0x16, 0x17, 0x00fa);
            set_test_word(0x14, 0x15, 0x0a09);
            set_test_word(0x12, 0x13, 0x3730);
            set_test_word(0x00, 0x11, 0x2041);
        }
        if (stage_ == Stage::dsp_test && cycle >= deadline_) {
            stage_ = Stage::idle;
            registers_.fill(0);
            registers_[0x1e] = 0x08; // Transmit buffer is empty.
        }
    }

public:
    template<class Archive> void checkpoint(Archive& a) { a(stage_, registers_, deadline_); }
    bool access(uint64_t cycle, uint32_t address, bool write, uint8_t mask, uint32_t wdata, uint32_t& rdata) {
        constexpr uint32_t modem_base = 0x00600000;
        if (address < modem_base || address >= modem_base + 0x800)
            return false;
        const unsigned word = (address - modem_base) / 4;
        if (word < 0x100) {
            rdata = word & 1 ? 0x10 : 0x01;
            return true;
        }
        const unsigned reg = word - 0x100;
        if (reg >= registers_.size())
            return false;

        advance(cycle);
        rdata = registers_[reg];
        if (!write || (mask & 1) == 0)
            return true;
        const auto value = static_cast<uint8_t>(wdata);
        if (reg == 0x20 && value == 0) {
            stage_ = Stage::reset;
            registers_.fill(0);
        } else if (reg == 0x20 && stage_ == Stage::reset) {
            stage_ = Stage::controller_test;
            deadline_ = cycle + test_cycles;
            registers_[0x20] = value;
            registers_[0x1e] = 0x08;
            set_test_word(0x1c, 0x1d, 0xea3c);
            set_test_word(0x1a, 0x1b, 0x5536);
            set_test_word(0x18, 0x19, 0x5f4c);
            set_test_word(0x16, 0x17, 0x3835);
            set_test_word(0x14, 0x15, 0x0801);
            set_test_word(0x12, 0x13, 0x3730);
            set_test_word(0x00, 0x11, 0x4241);
        } else if (stage_ == Stage::idle) {
            registers_[reg] = value;
        }
        return true;
    }
};

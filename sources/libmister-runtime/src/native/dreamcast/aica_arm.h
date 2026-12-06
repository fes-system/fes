#pragma once

#include <array>
#include <cstdint>

// ARM-state interpreter for the AICA sound processor in the diagnostic host.
// The bus supplies wave RAM and AICA registers and owns the sample clock.
class AicaArm {
    static constexpr uint32_t N = 1u << 31, Z = 1u << 30, C = 1u << 29, V = 1u << 28;
    std::array<uint32_t, 16> r_{};
    std::array<std::array<uint32_t, 7>, 6> banks_{};
    std::array<uint32_t, 6> spsr_{};
    uint32_t psr_ = 0xd3;
    int credit_ = 0;
    bool enabled_ = false, fault_ = false;
    uint32_t fault_pc_ = 0, fault_op_ = 0;

    static unsigned bank(uint32_t psr) {
        switch (psr & 31) {
        case 0x11: return 1;
        case 0x12: return 2;
        case 0x13: return 3;
        case 0x17: return 4;
        case 0x1b: return 5;
        default: return 0;
        }
    }

    void set_psr(uint32_t psr) {
        const unsigned old = bank(psr_), next = bank(psr);
        if (old != next) {
            for (unsigned i = 8; i < 15; ++i) {
                const unsigned from = i < 13 && old != 1 ? 0 : old;
                const unsigned to = i < 13 && next != 1 ? 0 : next;
                banks_[from][i - 8] = r_[i];
                r_[i] = banks_[to][i - 8];
            }
        }
        psr_ = psr;
    }

    void exception(unsigned mode, uint32_t vector, uint32_t link, unsigned mask) {
        const auto old = psr_;
        set_psr((old & ~0x3fu) | mode | mask);
        spsr_[bank(psr_)] = old;
        r_[14] = link;
        r_[15] = vector;
    }

    bool condition(unsigned cond) const {
        const bool n = psr_ & N, z = psr_ & Z, c = psr_ & C, v = psr_ & V;
        switch (cond >> 1) {
        case 0: return z != bool(cond & 1);
        case 1: return c != bool(cond & 1);
        case 2: return n != bool(cond & 1);
        case 3: return v != bool(cond & 1);
        case 4: return (c && !z) != bool(cond & 1);
        case 5: return (n == v) != bool(cond & 1);
        case 6: return (!z && n == v) != bool(cond & 1);
        default: return cond == 14;
        }
    }

    static uint32_t ror(uint32_t v, unsigned n) {
        n &= 31;
        return n ? (v >> n) | (v << (32 - n)) : v;
    }

    uint32_t shift(uint32_t v, unsigned kind, unsigned count, bool immediate, bool& carry) const {
        if (count == 0) {
            if (!immediate || kind == 0) return v;
            if (kind == 3) {
                const bool low = v & 1;
                v = (v >> 1) | (carry ? N : 0);
                carry = low;
                return v;
            }
            count = 32;
        }
        switch (kind) {
        case 0:
            carry = count <= 32 && ((v >> (32 - count)) & 1);
            return count < 32 ? v << count : 0;
        case 1:
            carry = count <= 32 && ((v >> (count - 1)) & 1);
            return count < 32 ? v >> count : 0;
        case 2:
            carry = (v >> (count >= 32 ? 31 : count - 1)) & 1;
            return count < 32 ? (v >> count) | ((v & N) ? (~0u << (32 - count)) : 0) : (v & N ? ~0u : 0);
        default:
            v = ror(v, count);
            carry = v & N;
            return v;
        }
    }

    template<class Bus> unsigned step(Bus& bus, bool fiq) {
        const uint32_t pc = r_[15];
        if (fiq && !(psr_ & 0x40)) {
            exception(0x11, 0x1c, pc + 4, 0xc0);
            return 3;
        }
        const uint32_t op = bus.arm_read(pc, 4);
        const auto unsupported = [&]() {
            fault_ = true;
            fault_pc_ = pc;
            fault_op_ = op;
            return 1;
        };
        r_[15] = pc + 4;
        if (!condition(op >> 28)) return 1;
        const auto reg = [&](unsigned i) { return i == 15 ? pc + 8 : r_[i]; };
        const auto result = [&](unsigned dst, uint32_t value, bool restore = false) {
            if (dst == 15 && restore && bank(psr_)) set_psr(spsr_[bank(psr_)]);
            r_[dst] = dst == 15 ? value & ~3u : value;
        };
        const unsigned rd = (op >> 12) & 15, rn = (op >> 16) & 15, rm = op & 15;
        if ((op & 0x0ffffff0) == 0x012fff10) {
            if (reg(rm) & 1) return unsupported(); // Thumb is outside this diagnostic.
            result(15, reg(rm));
            return 3;
        }
        if ((op & 0x0e000000) == 0x0a000000) {
            if (op & (1u << 24)) r_[14] = pc + 4;
            const uint32_t offset = (op & 0x00ffffff) << 2;
            r_[15] = pc + 8 + (offset & 0x02000000 ? offset | 0xfc000000 : offset);
            return 3;
        }
        if ((op & 0x0fbf0fff) == 0x010f0000) {
            result(rd, op & (1u << 22) ? spsr_[bank(psr_)] : psr_);
            return 1;
        }
        if ((op & 0x0db0f000) == 0x0120f000 && ((op & (1u << 25)) || !(op & 0xff0))) {
            uint32_t mask = 0;
            for (unsigned i = 0; i < 4; ++i)
                if (op & (1u << (16 + i))) mask |= 0xffu << (8 * i);
            const uint32_t v = op & (1u << 25) ? ror(op & 255, ((op >> 8) & 15) * 2) : reg(rm);
            if (op & (1u << 22)) {
                if (bank(psr_)) {
                    auto& saved = spsr_[bank(psr_)];
                    saved = (saved & ~mask) | (v & mask);
                }
            } else {
                mask &= (psr_ & 31) == 0x10 ? 0xf0000000 : 0xf00000df;
                set_psr((psr_ & ~mask) | (v & mask));
            }
            return 1;
        }
        if ((op & 0x0fc000f0) == 0x00000090) {
            uint32_t v = reg(rm) * reg((op >> 8) & 15);
            if (op & (1u << 21)) v += reg(rd);
            result(rn, v);
            if (op & (1u << 20)) psr_ = (psr_ & ~(N | Z)) | (v & N) | (v == 0 ? Z : 0);
            return 3;
        }
        if ((op & 0x0e000000) == 0x08000000) {
            const unsigned list = op & 0xffff;
            unsigned count = 0;
            for (unsigned i = 0; i < 16; ++i) count += (list >> i) & 1;
            if (!count) return unsupported();
            const bool pre = op & (1u << 24), up = op & (1u << 23),
                       user = op & (1u << 22), wb = op & (1u << 21), load = op & (1u << 20);
            if (user && !(load && (list & 0x8000))) return unsupported();
            const uint32_t base = reg(rn);
            uint32_t addr = up ? base + (pre ? 4 : 0) : base - 4 * count + (pre ? 0 : 4);
            uint32_t next_pc = 0;
            for (unsigned i = 0; i < 16; ++i) {
                if (!((list >> i) & 1)) continue;
                if (load) {
                    const uint32_t word = bus.arm_read(addr, 4);
                    if (i == 15) next_pc = word;
                    else result(i, word);
                } else {
                    bus.arm_write(addr, 4, i == 15 ? pc + 12 : reg(i));
                }
                addr += 4;
            }
            if (wb && !(load && (list & (1u << rn)))) r_[rn] = up ? base + 4 * count : base - 4 * count;
            // An exception return switches register banks only after writeback.
            if (load && (list & 0x8000)) result(15, next_pc, user);
            return count + 2;
        }
        const bool half = (op & 0x0e000090) == 0x00000090 && (op & 0x60);
        if (half || (op & 0x0c000000) == 0x04000000) {
            const bool pre = op & (1u << 24), up = op & (1u << 23), wb = op & (1u << 21), load = op & (1u << 20);
            uint32_t off = op & 0xfff;
            bool carry = psr_ & C;
            const unsigned kind = (op >> 5) & 3;
            if (half) off = op & (1u << 22) ? ((op >> 4) & 0xf0) | rm : reg(rm);
            else if (op & (1u << 25)) {
                if (op & 16) return unsupported();
                off = shift(reg(rm), kind, (op >> 7) & 31, true, carry);
            }
            const uint32_t base = reg(rn), adjusted = up ? base + off : base - off;
            const uint32_t addr = pre ? adjusted : base;
            const unsigned width = half ? (kind == 2 ? 1 : 2) : (op & (1u << 22) ? 1 : 4);
            if (load) {
                uint32_t v = bus.arm_read(addr, width);
                if (half && kind == 2 && (v & 0x80)) v |= 0xffffff00;
                if (half && kind == 3 && (v & 0x8000)) v |= 0xffff0000;
                result(rd, v);
            } else {
                if (half && kind != 1) return unsupported();
                bus.arm_write(addr, width, rd == 15 ? pc + 12 : reg(rd));
            }
            if ((!pre || wb) && !(load && rd == rn)) result(rn, adjusted);
            return (load ? 3 : 2) + (load && rd == 15 ? 2 : 0);
        }
        if ((op & 0x0c000000) == 0 && ((op & (1u << 25)) || (op & 0x90) != 0x90)) {
            const bool imm = op & (1u << 25), regshift = !imm && (op & 16);
            const unsigned alu = (op >> 21) & 15;
            const bool test = alu >= 8 && alu <= 11, flags = op & (1u << 20);
            if (test && !flags) return unsupported();
            bool carry = psr_ & C, ov = psr_ & V;
            const uint32_t a = reg(rn);
            const uint32_t b = imm ? ror(op & 255, ((op >> 8) & 15) * 2) :
                shift(reg(rm) + (regshift && rm == 15 ? 4 : 0), (op >> 5) & 3,
                      regshift ? reg((op >> 8) & 15) & 255 : (op >> 7) & 31, !regshift, carry);
            if (imm && ((op >> 8) & 15)) carry = b & N;
            const auto add = [&](uint32_t x, uint32_t y, bool cy) {
                const uint64_t sum = uint64_t(x) + y + cy;
                const uint32_t out = uint32_t(sum);
                carry = sum >> 32;
                ov = (~(x ^ y) & (x ^ out) & N) != 0;
                return out;
            };
            uint32_t v;
            switch (alu) {
            case 0: case 8: v = a & b; break;
            case 1: case 9: v = a ^ b; break;
            case 2: case 10: v = add(a, ~b, true); break;
            case 3: v = add(b, ~a, true); break;
            case 4: case 11: v = add(a, b, false); break;
            case 5: v = add(a, b, psr_ & C); break;
            case 6: v = add(a, ~b, psr_ & C); break;
            case 7: v = add(b, ~a, psr_ & C); break;
            case 12: v = a | b; break;
            case 13: v = b; break;
            case 14: v = a & ~b; break;
            default: v = ~b; break;
            }
            if (flags && (rd != 15 || test))
                psr_ = (psr_ & ~(N | Z | C | V)) | (v & N) | (v == 0 ? Z : 0) | (carry ? C : 0) | (ov ? V : 0);
            if (!test) result(rd, v, flags);
            return 1 + unsigned(regshift) + (rd == 15 && !test ? 2 : 0);
        }
        if ((op & 0x0f000000) == 0x0f000000) {
            exception(0x13, 8, pc + 4, 0x80);
            return 3;
        }
        return unsupported();
    }

public:
    void reset_pin(bool held) {
        if (!held && !enabled_) *this = AicaArm{};
        enabled_ = !held;
    }

    template<class Bus> void tick(Bus& bus) {
        if (!enabled_ || fault_) return;
        credit_ += 512; // 22.5792 MHz ARM clock divided by the 44.1 kHz sample clock.
        while (credit_ > 0 && !fault_) credit_ -= step(bus, bus.arm_fiq());
    }

    bool enabled() const { return enabled_; }
    uint32_t pc() const { return r_[15]; }
    bool fault() const { return fault_; }
    uint32_t fault_pc() const { return fault_pc_; }
    uint32_t fault_op() const { return fault_op_; }
};

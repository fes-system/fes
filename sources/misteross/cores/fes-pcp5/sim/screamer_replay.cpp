// Replay observed integer pairs against the actual U/V RTL. Each candidate
// starts from its guest state. A checked pair must reproduce the two PCs,
// observed memory transfer, next PC, registers and integer status flags.
#include "Vpcp5_uv.h"
#include "i386_oracle.h"
#include <algorithm>
#include <array>
#include <cstring>
#include <fstream>
#include <iostream>
#include <map>
#include <sstream>
#include <stdexcept>
#include <vector>

struct Insn {
    uint32_t pc, ea, value;
    unsigned len, accesses, width, write;
    std::array<uint32_t, 11> r;
    std::array<uint8_t, 15> bytes{};
};

static std::vector<std::vector<Insn>> load(const char *path) {
    std::ifstream stream(path);
    std::vector<std::vector<Insn>> samples;
    std::string line;
    unsigned complete = 0, previous_frame = 0, previous_hud = 16, start_frame = 0;
    constexpr unsigned anchor[] = {14, 12, 9};
    while (std::getline(stream, line)) {
        std::istringstream row(line);
        std::string tag, bytes;
        row >> tag;
        if (tag == "HUD") {
            unsigned hud, frame;
            if (!(row >> hud >> frame) || hud + 1 != previous_hud || frame <= previous_frame)
                throw std::runtime_error("invalid race countdown sequence");
            previous_hud = hud;
            previous_frame = frame;
        } else if (tag == "BEGIN") {
            unsigned trial, offset;
            if (!(row >> trial >> start_frame >> offset) || complete >= 3 || trial != complete + 1 ||
                previous_hud != anchor[complete] || start_frame != previous_frame ||
                offset != complete * 50000)
                throw std::runtime_error("misbound race window");
            if (complete != samples.size())
                throw std::runtime_error("overlapping trace windows");
            samples.emplace_back();
        } else if (tag == "END") {
            unsigned trial, frame;
            if (!(row >> trial >> frame) || trial != complete + 1 || frame < start_frame ||
                samples.size() != complete + 1 || samples.back().size() != 16386)
                throw std::runtime_error("incomplete trace window");
            ++complete;
        } else if (tag == "I") {
            Insn i{};
            row >> std::hex >> i.pc >> std::dec >> i.len >> bytes;
            if (bytes.size() != i.len * 2 || i.len < 1 || i.len > 15)
                throw std::runtime_error("instruction length");
            for (unsigned j = 0; j < i.len; j++)
                i.bytes[j] = std::stoul(bytes.substr(2 * j, 2), nullptr, 16);
            for (auto &r : i.r)
                row >> std::hex >> r;
            row >> std::dec >> i.accesses >> std::hex >> i.ea >> std::dec >> i.width >> i.write >> std::hex >>
                i.value;
            if (!row || samples.empty() || samples.size() == complete)
                throw std::runtime_error("malformed trace");
            samples.back().push_back(i);
        } else {
            throw std::runtime_error("unknown trace record");
        }
    }
    if (complete != 3 || samples.size() != complete)
        throw std::runtime_error("missing race window");
    return samples;
}

// The QEMU TCG plugin reports lazy EFLAGS even in a one-instruction TB.
// Its software-visible PC/GPR/memory trace is checked independently below.
// Count only pairs that do not consume incoming status bits; verify flags
// against the level-5 oracle and check unchanged flags for both seed values.
constexpr unsigned status_bits = 0x8d5;
static unsigned needed_flags(const Insn &i) {
    const unsigned op = i.bytes[0];
    if ((op >= 0x10 && op <= 0x15) || (op >= 0x18 && op <= 0x1d) ||
        ((op == 0x81 || op == 0x83) && ((i.bytes[1] >> 3) & 6) == 2))
        return 1;
    if ((op >= 0x70 && op <= 0x7f) || (op == 0x0f && (i.bytes[1] & 0xf0) == 0x80)) {
        const unsigned cc = (op == 0x0f ? i.bytes[1] : op) & 15;
        constexpr unsigned read[] = {0x800, 1, 0x40, 0x41, 0x80, 4, 0x880, 0x8c0};
        return read[cc / 2];
    }
    return 0;
}

// The previous valid/known mask flows through flag-preserving operations.
// Start from zero to ask which new flags U provides to a dependent V branch.
// Start from status_bits to compare the architecturally defined output bits.
static unsigned defined_after(const Insn &i, unsigned previous) {
    unsigned op = i.bytes[0];
    if (op == 0xc1 || op == 0xd1) {
        const unsigned count = op == 0xd1 ? 1 : i.bytes[i.len - 1] & 31;
        if (!count)
            return previous;
        return count == 1 ? status_bits & ~0x10 : status_bits & ~0x810;
    }
    if (op >= 0x40 && op <= 0x4f)
        return (status_bits & ~1u) | (previous & 1);
    // SAHF loads every status flag except OF.
    if (op == 0x9e)
        return (status_bits & ~0x800u) | (previous & 0x800);
    const bool test = op == 0x84 || op == 0x85 || op == 0xa8 || op == 0xa9 ||
                      ((op == 0xf6 || op == 0xf7) && ((i.bytes[1] >> 3) & 7) == 0);
    const bool negate = (op == 0xf6 || op == 0xf7) && ((i.bytes[1] >> 3) & 7) == 3;
    const bool immediate_group = op == 0x80 || op == 0x81 || op == 0x83;
    if ((op < 0x40 && (op & 7) <= 5) || immediate_group || test || negate) {
        unsigned group = immediate_group ? (i.bytes[1] >> 3) & 7 : (op >> 3) & 7;
        const bool logical = test || (!negate && (group == 1 || group == 4 || group == 6));
        return logical ? status_bits & ~0x10 : status_bits;
    }
    return previous;
}

struct GuestMemory final : fes_i386::Bus {
    fes_i386::PageMemory ram{16 * 1024 * 1024};
    uint8_t *page(uint32_t address, bool) override {
        return address < ram.size() ? ram.data() + (address & ~4095u) : nullptr;
    }
    void read(uint32_t addr, unsigned n, uint8_t *out) override {
        if (uint64_t(addr) + n > ram.size())
            throw std::runtime_error("unmapped Bochs read");
        std::memcpy(out, ram.data() + addr, n);
    }
    void write(uint32_t addr, unsigned n, const uint8_t *data) override {
        if (uint64_t(addr) + n > ram.size())
            throw std::runtime_error("unmapped Bochs write");
        std::memcpy(ram.data() + addr, data, n);
    }
    uint32_t in(uint16_t, unsigned) override { throw std::runtime_error("unexpected port read"); }
    void out(uint16_t, unsigned, uint32_t) override { throw std::runtime_error("unexpected port write"); }
    uint8_t interrupt_acknowledge() override { throw std::runtime_error("unexpected interrupt"); }
};

struct Reference {
    GuestMemory bus;
    std::unique_ptr<fes_i386::Oracle> cpu = fes_i386::make_oracle(bus);
    Reference() {
        if (cpu->name() != "bochs-level5-pentium")
            throw std::runtime_error("expected level-5 Pentium oracle");
        cpu->reset();
        cpu->set_a20(true);
    }
    const char *difference(const Insn &a, const Insn &b, const Insn &next, uint32_t in_flags,
                           uint32_t out_flags) {
        if (uint64_t(a.pc) + a.len + b.len > bus.ram.size())
            return "reference_range";
        const auto &mem = a.accesses ? a : b;
        if (mem.accesses) {
            if (uint64_t(mem.ea) + mem.width > bus.ram.size() || mem.width > 4)
                return "reference_range";
            // Complement store bytes so the check observes an actual update.
            uint32_t data = mem.write ? ~mem.value : mem.value;
            std::memcpy(bus.ram.data() + mem.ea, &data, mem.width);
        }
        std::copy_n(a.bytes.begin(), a.len, bus.ram.data() + a.pc);
        std::copy_n(b.bytes.begin(), b.len, bus.ram.data() + b.pc);
        fes_i386::State state;
        state.cr0 = 0x11;
        state.eflags = in_flags;
        state.eip = a.pc;
        std::copy_n(a.r.begin(), 8, state.gpr);
        for (auto &seg : state.seg)
            seg = {16, 0, 0xffffffff, 0xc093, true};
        state.seg[fes_i386::SEG_CS] = {8, 0, 0xffffffff, 0xc09b, true};
        cpu->set_state(state);
        cpu->invalidate(a.pc, a.len + b.len);
        for (const auto *insn : {&a, &b}) {
            auto step = cpu->step();
            auto after = cpu->get_state();
            const auto &expected = insn == &a ? b : next;
            if (!step.retired || !step.events.empty() || step.eip_before != insn->pc ||
                after.eip != expected.pc || !std::equal(after.gpr, after.gpr + 8, expected.r.begin()))
                return "reference_state";
            if (step.reads.size() + step.writes.size() != insn->accesses)
                return "reference_access_count";
            if (insn->accesses) {
                auto &access = insn->write ? step.writes : step.reads;
                if (access.size() != 1 || access[0].linear != insn->ea || access[0].length != insn->width)
                    return "reference_access";
                if (insn->write && std::memcmp(bus.ram.data() + insn->ea, &insn->value, insn->width))
                    return "reference_store";
            }
        }
        uint32_t diff =
            (cpu->get_state().eflags ^ out_flags) & defined_after(b, defined_after(a, status_bits));
        if (diff) {
            if (diff == 0x10)
                return "reference_AF";
            if (diff == 0x800)
                return "reference_OF";
            return "reference_other_flags";
        }
        return nullptr;
    }
};

struct Counts {
    unsigned offered = 0, pairs = 0, loads = 0, stores = 0, alu = 0, forwarded = 0;
    std::map<std::string, unsigned> rejected;
    std::map<uint64_t, unsigned> sites;
};

static void cycle(Vpcp5_uv &d) {
    d.clk = 0;
    d.eval();
    d.clk = 1;
    d.eval();
    d.clk = 0;
    d.eval();
}

static bool execute(Vpcp5_uv &d, Reference &ref, const Insn &a, const Insn &b, const Insn &next, Counts &c) {
    // A flat contiguous code fragment and unchanged CS are needed. QEMU also
    // reports attempted faulting instructions and peripheral accesses. Refuse
    // candidates without a matching architectural successor or single access.
    if (a.r[9] != b.r[9] || b.r[9] != next.r[9] || a.pc + a.len != b.pc || a.len + b.len > 16 ||
        a.r[10] != a.pc || b.r[10] != b.pc || next.r[10] != next.pc)
        return false;
    for (uint32_t in_flags : {uint32_t(2), uint32_t(0x8d7)}) {
        d.redirect_valid = 1;
        d.redirect_pc = a.pc;
        d.scalar_gpr_we = 1;
        d.scalar_flags_we = 1;
        d.scalar_flags_data = in_flags;
        for (unsigned j = 0; j < 8; j++) {
            d.scalar_gpr_addr = j;
            d.scalar_gpr_data = a.r[j];
            cycle(d);
        }
        d.scalar_gpr_we = 0;
        d.scalar_flags_we = 0;
        d.redirect_valid = 0;
        for (unsigned j = 0; j < 4; j++)
            d.insn_bytes[j] = 0;
        d.insn_count = a.len + b.len;
        for (unsigned j = 0; j < d.insn_count; j++) {
            unsigned byte = j < a.len ? a.bytes[j] : b.bytes[j - a.len];
            d.insn_bytes[j / 4] |= byte << (8 * (j % 4));
        }
        const Insn &mem = a.accesses ? a : b;
        d.mem_ready = 1;
        d.mem_fault = 0;
        d.mem_rdata = mem.value;
        // The pair issues on this clock and transfers memory from execute on
        // the next. Offer nothing more, so pc is the architectural successor.
        cycle(d);
        d.insn_count = 0;
        d.eval();
        bool valid = d.mem_valid, store = d.mem_write;
        bool memory_ok = !valid && !(a.accesses || b.accesses);
        if (valid && (a.accesses + b.accesses) == 1) {
            const unsigned width = d.mem_be == 1 ? 1 : d.mem_be == 15 ? 4 : 0;
            const uint32_t mask = width == 1 ? 0xff : 0xffffffffu;
            memory_ok = width == mem.width && d.mem_addr == mem.ea && store == bool(mem.write) &&
                        (!store || ((d.mem_wdata ^ mem.value) & mask) == 0);
        }
        cycle(d);
        if (d.retire_count != 2)
            return false;
        if (in_flags == 2)
            ++c.offered;
        auto reject = [&](const char *why) {
            ++c.rejected[why];
            return false;
        };
        if (needed_flags(a) || (needed_flags(b) & ~defined_after(a, 0)))
            return reject("incoming_flags");
        if (d.retire_pc0 != a.pc || d.retire_pc1 != b.pc)
            return reject("decoded_length");
        if (!memory_ok)
            return reject("memory");
        if (d.pc != next.pc)
            return reject("next_pc");
        for (unsigned j = 0; j < 8; j++) {
            d.debug_reg = j;
            d.eval();
            if (d.debug_data != next.r[j])
                return reject("gpr");
        }
        // Check every defined output arithmetic flag with the independent CPU.
        if (const char *reason = ref.difference(a, b, next, in_flags, d.eflags))
            return reject(reason);
    }
    ++c.pairs;
    if (needed_flags(b))
        ++c.forwarded;
    if (!a.accesses && !b.accesses)
        ++c.alu;
    else if (a.write || b.write)
        ++c.stores;
    else
        ++c.loads;
    ++c.sites[(uint64_t(a.pc) << 32) | b.pc];
    return true;
}

int main(int argc, char **argv) try {
    if (argc != 2)
        throw std::runtime_error("screamer-replay private-instructions.txt");
    const auto samples = load(argv[1]);
    Vpcp5_uv d;
    Reference ref;
    d.reset = 1;
    d.pair_enable = 1;
    cycle(d);
    d.reset = 0;
    for (unsigned n = 0; n < samples.size(); n++) {
        const auto &v = samples[n];
        Counts counts;
        // Reserve the final two records for the V slot and post-state.
        for (size_t at = 0; at + 2 < v.size();) {
            bool paired = execute(d, ref, v[at], v[at + 1], v[at + 2], counts);
            at += paired ? 2 : 1;
        }
        std::cout << "window=" << n + 1 << " records=" << v.size() << " offered=" << counts.offered
                  << " verified_pairs=" << counts.pairs << " distinct_sites=" << counts.sites.size()
                  << " forwarded_flags=" << counts.forwarded << " alu=" << counts.alu
                  << " loads=" << counts.loads << " stores=" << counts.stores;
        for (const auto &reason : counts.rejected)
            std::cout << " rejected_" << reason.first << '=' << reason.second;
        std::cout << '\n';
        for (const auto &reason : counts.rejected)
            if (reason.first != "incoming_flags")
                throw std::runtime_error("offered pair disagrees with the execution references");
        if (!counts.pairs)
            throw std::runtime_error("no independently verified RTL pairs in window");
    }
    d.final();
    return 0;
} catch (const std::exception &error) {
    std::cerr << error.what() << '\n';
    return 1;
}

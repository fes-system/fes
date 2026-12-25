// SPDX-License-Identifier: MIT
// Compare actual Pentium FST/FSTP m32real instructions with the PCP5 memory
// port. Deposit arbitrary 80-bit inputs into an already allocated ST(0) so
// FLD m32 cannot bias the tests toward values already rounded to binary32.
#include "Vpcp5_exec.h"
#include "Vpcp5_exec___024root.h"
#include "i386_oracle.h"
#include <array>
#include <cstdio>
#include <iostream>
#include <random>

namespace {
using namespace fes_i386;
constexpr uint32_t cw_address = 0x4000, destination = 0x5000, sentinel = 0x5a39c67e;
using Bytes = std::vector<uint8_t>;

void require(bool ok, const char *reason) {
    if (!ok)
        throw std::runtime_error(reason);
}

class Memory final : public Bus {
  public:
    PageMemory ram{65536};
    uint8_t *page(uint32_t addr, bool) override {
        return addr < ram.size() ? ram.data() + (addr & ~4095u) : nullptr;
    }
    void read(uint32_t addr, unsigned n, uint8_t *p) override {
        require(uint64_t(addr) + n <= ram.size(), "unmapped read");
        std::memcpy(p, ram.data() + addr, n);
    }
    void write(uint32_t addr, unsigned n, const uint8_t *p) override {
        require(uint64_t(addr) + n <= ram.size(), "unmapped write");
        std::memcpy(ram.data() + addr, p, n);
    }
    uint32_t in(uint16_t, unsigned) override { throw std::runtime_error("I/O"); }
    void out(uint16_t, unsigned, uint32_t) override { throw std::runtime_error("I/O"); }
    uint8_t interrupt_acknowledge() override { throw std::runtime_error("interrupt"); }
    void dword(uint32_t a, uint32_t v) { write(a, 4, reinterpret_cast<uint8_t *>(&v)); }
    uint32_t dword(uint32_t a) {
        uint32_t value;
        read(a, 4, reinterpret_cast<uint8_t *>(&value));
        return value;
    }
};

void tick(Vpcp5_exec &d) {
    d.clk = 0;
    d.eval();
    d.clk = 1;
    d.eval();
    d.clk = 0;
    d.eval();
}

void present(Vpcp5_exec &d, const Bytes &code) {
    for (unsigned i = 0; i < 4; ++i)
        d.insn_bytes[i] = 0;
    for (unsigned i = 0; i < code.size(); ++i)
        d.insn_bytes[i / 4] |= uint32_t(code[i]) << ((i % 4) * 8);
    d.insn_count = code.size();
    d.eval();
}

class Comparison {
  public:
    Memory mem;
    std::unique_ptr<Oracle> ref{make_oracle(mem)};
    Vpcp5_exec d;
    unsigned cases = 0, faults = 0, underflow = 0, overflow = 0, invalid = 0, increment = 0;
    unsigned raised_sf = 0, forwarded_stores = 0, sticky_cases = 0;
    unsigned wide_loads = 0, wide_faults = 0, rounded = 0, extended_stores = 0, double_stores = 0;
    unsigned environments = 0, integer64_stores = 0, integer_stores = 0, integer_invalid = 0, examined = 0;
    unsigned integer_refused = 0, behind_cases = 0, behind_waited = 0, unmasked_stack_faults = 0, examined_pending = 0;
    unsigned withheld = 0;
    unsigned mixed_masks = 0;
    unsigned trigonometric = 0;

    Comparison() {
        d.bounded_x87 = 0;
        d.scalar_x87_active = 0;
        require(ref->name() == "bochs-level5-pentium", "wrong oracle model");
        // Ring 0 code/data GDT and an interrupt gate for the #GP fault cases.
        const uint8_t descriptors[] = {0xff, 0xff, 0, 0, 0, 0x9b, 0xcf, 0,
                                       0xff, 0xff, 0, 0, 0, 0x93, 0xcf, 0};
        const uint8_t gate[] = {0x00, 0x30, 0x08, 0, 0, 0x8e, 0, 0};
        mem.write(0x1008, sizeof(descriptors), descriptors);
        mem.write(0x2000 + 13 * 8, sizeof(gate), gate);
    }

    void prepare(unsigned cw) {
        State s;
        s.cr0 = 0x11;
        for (auto &seg : s.seg)
            seg = {16, 0, 0xffffffff, 0xc093, true};
        s.seg[SEG_CS] = {8, 0, 0xffffffff, 0xc09b, true};
        s.gdtr = {0x1000, 23};
        s.idtr = {0x2000, 2047};
        s.gpr[REG_ESP] = 0xf000;
        ref->reset();
        ref->set_a20(true);
        ref->set_state(s);
        mem.dword(cw_address, cw);
        mem.dword(destination, sentinel);
        d.insn_count = 0;
        d.fp_cr0 = 0;
        d.fp_cs = 8; d.fp_ds = 16; d.fp_ss = 16;
        d.mem_ready = d.mem_late_ready = 1;
        d.mem_fault = 0;
        d.reset = 1;
        tick(d);
        d.reset = 0;
        both({0xdb, 0xe3}); // FNINIT
        d.mem_rdata = d.mem_late_rdata = cw;
        both({0xd9, 0x2d, 0, 0x40, 0, 0}); // FLDCW [4000h]
    }

    // A dword store asks first whether it can be committed early, one clock,
    // and waits three for the answer. This bench gives none, so the request follows.
    void unpromised(uint16_t status) {
        for (unsigned i = 0; i < 4 && !d.mem_valid; ++i) {
            tick(d);
            require(!d.retire_count && !d.stopped && d.fp_status == status, "x87 store moved before its request");
        }
    }

    // An integer store with the invalid operation unmasked waits one clock for
    // its range check. One that is refused requests and changes nothing on it.
    void range_checked(uint16_t status) {
        tick(d);
        require(!d.mem_valid && !d.retire_count && !d.stopped && d.fp_status == status && d.fp_st0_valid,
                "a refused integer store moved before its range check");
    }

    StepResult step(const Bytes &op) {
        const auto ip = ref->get_state().eip;
        mem.write(ip, op.size(), op.data());
        ref->invalidate(ip, op.size());
        return ref->step();
    }

    void both(const Bytes &op) {
        auto event = step(op);
        require(event.retired && event.events.empty(), "oracle setup");
        present(d, op);
        const auto pc = d.pc;
        tick(d);
        // An integer instruction retires from execute, some clocks after
        // issue. An x87 load leaves the head to wait for its operand, and a
        // dword store stays there while it asks for its early commit.
        for (unsigned clock=0; clock<12 && !d.retire_count && !d.stopped; ++clock) {
            if (d.integer_busy || d.pc != pc) present(d, {});
            tick(d);
        }
        require(d.retire_count == 1 && !d.stopped, "RTL setup");
        present(d, {});
        tick(d);
    }

    void prefixed_control_words() {
        const Bytes load{0x66,0xd9,0x6d,0xfe}; // Original FLDCW [EBP-2].
        const Bytes store{0x66,0xd9,0x7c,0x8d,0xfc}; // FNSTCW [EBP+ECX*4-4].
        auto setup = [&] {
            prepare(0x037f);
            both({0xbd,0x02,0x40,0,0});
            both({0xb9,0x02,0,0,0});
        };
        setup();
        mem.dword(cw_address,0xface0b7f);
        d.mem_rdata = d.mem_late_rdata = mem.dword(cw_address);
        for (unsigned count=1; count<load.size(); ++count) {
            present(d,load);
            d.insn_count=count;
            d.eval();
            require(!d.mem_valid && d.fetch_required>count,"incomplete prefixed FLDCW");
            tick(d);
            require(!d.stopped && d.retire_count==0,"partial FLDCW retired");
        }
        present(d,load);
        d.mem_ready = d.mem_late_ready = 0;
        tick(d);
        require(d.mem_valid && !d.mem_write && d.mem_be==3 && d.mem_addr==cw_address &&
                d.fp_mem_ss && d.fp_control==0x037f,"FLDCW held SS word operand");
        d.mem_ready = d.mem_late_ready = 1;
        both(load);
        require(d.fp_control==ref->x87_state().control && d.fp_control==0x0b7f &&
                d.pc==ref->get_state().eip,"prefixed FLDCW commit");

        mem.dword(cw_address+6,sentinel);
        present(d,store);
        d.insn_count=3;
        d.eval();
        require(d.fetch_required==4 && !d.mem_valid,"partial x87 SIB fetch");
        present(d,store);
        require(d.mem_valid && d.mem_write && d.mem_addr==cw_address+6 && d.mem_be==3 &&
                d.fp_mem_ss,"prefixed FNSTCW SIB word operand");
        const uint32_t stored=(sentinel&0xffff0000u)|(d.mem_wdata&0xffff);
        both(store);
        require(mem.dword(cw_address+6)==stored && d.pc==ref->get_state().eip,"FNSTCW word and IP");

        for (const auto &op : {load,store}) {
            setup();
            const auto start=d.pc;
            d.mem_rdata = d.mem_late_rdata = 0x0b7f; d.mem_fault=1;
            present(d,op);
            tick(d);
            require(d.stopped && d.pc==start && d.retire_count==0 && d.fp_control==0x037f,
                    "faulting prefixed control word altered x87 state");
            d.mem_fault=0;
        }
        // The prefixed environment encodings request a 14-byte layout.
        // They must not enter the 28-byte environment sequencer.
        for (uint8_t mr : {0x65,0x75}) {
            setup();
            present(d,{0x66,0xd9,mr,0xfe});
            require(!d.mem_valid,"prefixed environment touched a word");
            tick(d);
            require(d.stopped && d.retire_count==0,"prefixed environment aliased a control word");
        }
    }

    void transfer_environment(uint32_t address, bool store, bool fault = false) {
        std::array<uint32_t,7> rtl_image{};
        const Bytes operation{0xd9,uint8_t(store ? 0x35 : 0x25),
                              uint8_t(address),uint8_t(address>>8),0,0};
        const auto start = d.pc;
        const auto before_control = d.fp_control;
        const auto before_status = d.fp_status;
        present(d,operation);
        for (unsigned beat=0; beat<7; ++beat) {
            const unsigned word = store ? beat : 6-beat;
            d.mem_ready = d.mem_late_ready = 0;
            d.mem_rdata = d.mem_late_rdata = mem.dword(address+4*word);
            tick(d);
            require(d.mem_valid && bool(d.mem_write)==store && d.mem_be==15 &&
                    d.mem_addr==address+4*word && d.mem_span==0 &&
                    !d.retire_count && d.pc==start,
                    "held x87 environment operand");
            if (store) rtl_image[word]=d.mem_wdata;
            d.mem_ready = d.mem_late_ready = 1;
            d.mem_fault=fault && beat==6;
            tick(d);
            if (beat!=6) {
                require(!d.retire_count && d.fp_control==before_control && d.fp_status==before_status &&
                        d.wide_operand_active, "environment committed before final word");
                present(d,{});
            }
        }
        if (fault) {
            require(d.stopped && d.stop_reason==2 && !d.retire_count && d.pc==start &&
                    d.fp_control==before_control && d.fp_status==before_status,
                    "faulting FLDENV changed committed state");
            return;
        }
        require(d.retire_count==1 && step(operation).retired, "x87 environment retirement");
        const auto compared=ref->x87_state();
        require(d.fp_control==compared.control && d.fp_status==compared.status,
                "environment status or control differed from Pentium");
        if (store) {
            for (unsigned word=0; word<7; ++word) {
                if (rtl_image[word]!=mem.dword(address+4*word))
                    std::fprintf(stderr,"environment word %u RTL %08x reference %08x\n",
                                 word,rtl_image[word],mem.dword(address+4*word));
                require(rtl_image[word]==mem.dword(address+4*word),"x87 environment bytes");
            }
        }
        present(d,{});
        tick(d);
        ++environments;
    }

    void environment_round_trip() {
        constexpr unsigned address = 0x5ff6;
        prepare(0x037f);
        mem.dword(0x4100,0x3fc00000); // m32real at a known DS offset
        d.mem_rdata = d.mem_late_rdata = 0x3fc00000;
        both({0xd9,0x05,0,0x41,0,0});
        both({0xd9,0xee}); // FLDZ
        both({0xd9,0xc9}); // FXCH ST(1); two nonempty types
        transfer_environment(address,true);
        mem.dword(address,0xffff077e); // unmask invalid, round toward minus infinity
        mem.dword(address+4,mem.dword(address+4)|0x0201); // Restore C1 and an unmasked IE.
        transfer_environment(address,false);
        transfer_environment(address,true);
        require((d.fp_control&0x3f)==0x3f, "FNSTENV did not mask exceptions after saving");
        transfer_environment(address,false,true);
    }

    void native_unmasked(bool raises) {
        prepare(0x037a); // Quake clears IM and ZM.
        both({0xd9,0xe8});
        both({0xd9,uint8_t(raises ? 0xee : 0xe8)});
        both({0xde,uint8_t(raises ? 0xf9 : 0xc1)}); // FDIVP or FADDP ST(1),ST(0).
        for (unsigned cycles=0; d.fp_busy && cycles<100; ++cycles)
            tick(d);
        require(!d.fp_busy,"serial x87 arithmetic did not drain");
        both({0xdf,0xe0}); // Read status while a native exception is pending.
        const auto fpu=ref->x87_state();
        const auto st=fpu.r[(fpu.status>>11)&7];
        require(d.fp_st0_valid && d.fp_status==fpu.status && d.fp_st0[0]==uint32_t(st.significand) &&
                d.fp_st0[1]==uint32_t(st.significand>>32) && d.fp_st0[2]==st.sign_exponent,
                "unmasked x87 result, pending status or suppressed pop differed from Pentium");
        require(bool(d.fp_status&0x80)==raises,"mixed-mask fixture did not exercise the expected exception");
        ++mixed_masks;
    }

    // Issue without draining: under Quake's masks an operation that cannot
    // raise IE or ZE joins older work in flight, and one that does raise
    // still suppresses its result and pop exactly as the Pentium does.
    void overlapped_unmasked(unsigned raised) {
        prepare(0x037a);
        unsigned joined=0;
        auto issue = [&](const Bytes &op) {
            auto event = step(op);
            require(event.retired && event.events.empty(), "oracle chain");
            present(d, op);
            for (unsigned cycles=0; ; ++cycles) {
                require(cycles<200 && !d.stopped,"overlapped x87 chain stalled");
                const bool busy=d.fp_busy;
                tick(d);
                if (d.retire_count==1) {
                    joined+=busy;
                    break;
                }
            }
            present(d,{});
        };
        auto compare_top = [&] {
            const auto fpu=ref->x87_state();
            const auto st=fpu.r[(fpu.status>>11)&7];
            require(d.fp_st0_valid && d.fp_status==fpu.status && d.fp_st0[0]==uint32_t(st.significand) &&
                    d.fp_st0[1]==uint32_t(st.significand>>32) && d.fp_st0[2]==st.sign_exponent,
                    "overlapped x87 chain register, status or stack depth differed from Pentium");
        };
        issue({0xd9,0xe8}); issue({0xd9,0xe8}); // FLD1; FLD1
        issue({0xd8,0xc1}); // FADD ST,ST(1): 2, 1
        issue({0xd9,0xc0}); // FLD ST(0) waits for the sum
        issue({0xd8,0xc9}); // FMUL ST,ST(1): 4, 2, 1
        issue({0xd9,0xe8});
        issue({0xd8,0xf2}); // FDIV ST,ST(2): 1/2, 4, 2, 1
        issue({0xd9,0xc9}); // FXCH passes the divide
        issue({0xd8,0xe3}); // FSUB ST,ST(3): 3, 1/2, 2, 1
        issue({0xd9,0xca}); // FXCH ST(2): 2, 1/2, 3, 1
        unsigned depth=4;
        if (raised==4) {
            issue({0xd9,0xee}); issue({0xde,0xf9}); // FLDZ; FDIVP raises ZE and keeps both.
            ++depth;
        } else if (raised==1) {
            issue({0xd9,0xee}); issue({0xd8,0xf0}); // FLDZ; FDIV ST,ST(0) raises IE.
            ++depth;
        } else {
            issue({0xd9,0xe8}); issue({0xde,0xf9}); // FLD1; FDIVP pops.
        }
        require(joined>=6,"x87 operations under Quake's masks did not overlap");
        for (unsigned cycles=0; d.fp_busy && cycles<200; ++cycles)
            tick(d);
        require(!d.fp_busy,"overlapped x87 chain did not drain");
        both({0xdf,0xe0});
        compare_top();
        require((d.fp_status&0x80ff)==(raised ? 0x8080|raised : 0),"overlapped fixture missed its exception");
        both({0xdb,0xe2}); // FNCLEX, then compare every register beneath.
        for (unsigned n=1; n<depth; ++n) {
            both({0xdd,0xd8}); // FSTP ST(0)
            compare_top();
        }
        both({0xdd,0xd8});
        require(!d.fp_st0_valid && d.fp_status==ref->x87_state().status,"overlapped x87 chain left stack entries");
        ++mixed_masks;
    }

    void trig(uint8_t form, X87Register operand) {
        wide_load(0xdb,0x2d,10,operand.significand,operand.sign_exponent);
        both({0xd9,form});
        const bool range=(operand.sign_exponent&0x7fff)>=0x403e;
        if (!range && operand.significand) {
            const auto next=d.pc;
            present(d,{0xd9,0xe8}); // A younger FLD1 must wait for the backend.
            tick(d);
            require(!d.retire_count && d.pc==next && !d.stopped,"x87 issue passed an active transcendental");
            present(d,{});
        }
        for (unsigned cycles=0; d.fp_busy && cycles<20000; ++cycles)
            tick(d);
        require(!d.fp_busy,"transcendental microsequence did not drain");
        auto compare_top = [&](bool exact) {
            const auto fpu=ref->x87_state();
            const auto top=(fpu.status>>11)&7;
            const auto st=fpu.r[top];
            const uint64_t significand=d.fp_st0[0] | (uint64_t(d.fp_st0[1])<<32);
            const uint64_t distance=st.significand>significand ?
                st.significand-significand : significand-st.significand;
            if (!d.fp_st0_valid || d.fp_st0[2]!=st.sign_exponent || distance>(exact ? 0u : 16u))
                std::fprintf(stderr,"x87 trig %02x input %04x:%016llx, result %04x:%016llx vs %04x:%016llx\n",
                             form,operand.sign_exponent,(unsigned long long)operand.significand,
                             unsigned(d.fp_st0[2]),(unsigned long long)significand,
                             st.sign_exponent,(unsigned long long)st.significand);
            require(d.fp_st0_valid && d.fp_st0[2]==st.sign_exponent && distance<=(exact ? 0u : 16u),
                    "trigonometric result outside oracle tolerance");
            require(((d.fp_status^fpu.status)&~0x0200)==0,"trigonometric status or stack position");
        };
        const bool exact=range || !operand.significand;
        compare_top(exact || form==0xf2);
        if (!range && (form==0xf2 || form==0xfb)) {
            both({0xdd,0xd8}); // The result under the push.
            compare_top(exact);
        }
        ++trigonometric;
    }

    static uint8_t operand_class_bits(X87Register v) {
        const uint16_t exp = v.sign_exponent & 0x7fffu;
        const bool sign = (v.sign_exponent >> 15) & 1u;
        const bool zero = exp == 0 && v.significand == 0;
        const bool normal = (v.significand >> 63) && exp != 0 && exp != 0x7fffu;
        const bool denormal = exp == 0 && v.significand != 0;
        const bool inf = exp == 0x7fffu && v.significand == 0x8000000000000000ull;
        return uint8_t((sign << 4) | (zero << 3) | (normal << 2) | (denormal << 1) | inf);
    }
    const auto &read_reg(unsigned idx) const {
        return ((d.rootp->pcp5_exec__DOT__floats__DOT__reg_bank >> idx) & 1u)
            ? d.rootp->pcp5_exec__DOT__floats__DOT__bank_b[idx]
            : d.rootp->pcp5_exec__DOT__floats__DOT__bank_a[idx];
    }
    void write_reg(unsigned idx, X87Register value) {
        auto &v = ((d.rootp->pcp5_exec__DOT__floats__DOT__reg_bank >> idx) & 1u)
            ? d.rootp->pcp5_exec__DOT__floats__DOT__bank_b[idx]
            : d.rootp->pcp5_exec__DOT__floats__DOT__bank_a[idx];
        v[0] = uint32_t(value.significand);
        v[1] = uint32_t(value.significand >> 32);
        v[2] = value.sign_exponent;
        d.rootp->pcp5_exec__DOT__floats__DOT__register_class[idx] = operand_class_bits(value);
    }

    void extended_store(X87Register source, bool empty, bool fail_upper = false) {
        prepare(0x037f);
        if (!empty) {
            both({0xd9,0xe8});
            write_reg(7, source);
            ref->set_x87_register(7, source);
            tick(d);
        }
        constexpr uint16_t address=0x4ffd;
        const Bytes store = {0xdb,0x3d,uint8_t(address),uint8_t(address>>8),0,0};
        const auto initial_status = d.fp_status;
        const auto pc = d.pc;
        uint32_t value[3];
        present(d,store);
        for (unsigned i=0;i<3;i++) {
            d.mem_ready = d.mem_late_ready = 0;
            tick(d);
            require(d.mem_valid && d.mem_write && d.mem_addr==address+4*i && d.mem_be==(i==2?3:15) &&
                    d.mem_span==(i==0?8:0) && !d.retire_count && d.fp_status==initial_status &&
                    bool(d.fp_st0_valid)==!empty && d.pc==pc, "extended store port");
            value[i]=d.mem_wdata;
            d.mem_ready = d.mem_late_ready = 1;
            d.mem_fault=fail_upper && i==2;
            tick(d);
            if (i<2) present(d,{});
        }
        if (fail_upper) {
            require(d.stopped && d.stop_reason==2 && !d.retire_count && d.pc==pc && d.fp_status==initial_status &&
                    bool(d.fp_st0_valid)==!empty, "upper-word fault retired or popped the x87 store");
            return;
        }
        require(d.retire_count==1 && !d.stopped && d.pc==pc+store.size(), "extended store retirement");
        present(d,{});
        tick(d);
        const auto event = step(store);
        auto state = ref->x87_state();
        require(event.retired && event.events.empty() &&
                std::memcmp(&mem.ram.data()[address],value,10)==0 && d.fp_status==state.status,
                "extended store differs from Pentium");
        ++extended_stores;
    }

    void double_store(X87Register source, unsigned cw, bool pop) {
        prepare(cw);
        both({0xd9,0xe8});
        write_reg(7, source);
        ref->set_x87_register(7, source);
        tick(d);
        constexpr uint16_t address=0x4ffd;
        const Bytes store = {0xdd,uint8_t(pop?0x1d:0x15),uint8_t(address),uint8_t(address>>8),0,0};
        const auto initial_status = d.fp_status;
        const auto pc = d.pc;
        uint32_t value[2];
        present(d,store);
        for (unsigned i=0;i<2;i++) {
            d.mem_ready = d.mem_late_ready = 0;
            tick(d);
            require(d.mem_valid && d.mem_write && d.mem_addr==address+4*i && d.mem_be==15 &&
                    d.mem_span==(i==0?8:0) && !d.retire_count && d.fp_status==initial_status &&
                    d.fp_st0_valid && d.pc==pc, "double store port");
            value[i]=d.mem_wdata;
            d.mem_ready = d.mem_late_ready = 1;
            tick(d);
            if (i==0) present(d,{});
        }
        require(d.retire_count==1 && !d.stopped && d.pc==pc+store.size(), "double store retirement");
        present(d,{});
        tick(d);
        require(step(store).retired,"oracle double store");
        const auto state=ref->x87_state();
        if (std::memcmp(&mem.ram.data()[address],value,8)!=0 || d.fp_status!=state.status ||
            bool(d.fp_st0_valid)==pop)
            error(source,cw,pop,"double store mismatch",d.fp_status,state.status);
        ++double_stores;
    }

    void integer64_store(X87Register source, unsigned cw, bool empty, bool displacement) {
        prepare(0x037f);
        if (!empty) {
            both({0xd9,0xe8});
            write_reg(7, source);
            ref->set_x87_register(7,source);
            tick(d);
        }
        constexpr uint32_t address=0x5ffc;
        const Bytes store=displacement ? Bytes{0xdf,0x7c,0x24,0x0c} : Bytes{0xdf,0x3c,0x24};
        both({0xbc,uint8_t(displacement ? 0xf0 : 0xfc),0x5f,0,0});
        mem.dword(cw_address,cw);
        d.mem_rdata = d.mem_late_rdata = cw;
        both({0xd9,0x2d,0,0x40,0,0});
        const auto pc=d.pc, initial_status=unsigned(d.fp_status);
        mem.dword(address,sentinel);
        mem.dword(address+4,~sentinel);
        const auto event=step(store);
        const auto state=ref->x87_state();
        require(event.retired && event.events.empty(),"oracle FISTP m64int");
        const bool stored=!event.writes.empty();
        for (unsigned n=1;n<store.size();++n) {
            present(d,store);
            d.insn_count=n;
            d.eval();
            require(d.fetch_required>n && !d.mem_valid,"partial FISTP fetch issued");
        }
        present(d,store);
        if (stored) {
            for (unsigned i=0;i<2;i++) {
                d.mem_ready = d.mem_late_ready = 0;
                tick(d);
                require(d.mem_valid && d.mem_write && d.mem_addr==address+4*i && d.mem_be==15 &&
                        d.mem_span==(i==0?8:0) && d.fp_mem_ss && d.pc==pc && !d.retire_count &&
                        bool(d.fp_st0_valid)==!empty && d.fp_status==initial_status,"held FISTP m64int");
                if (d.mem_wdata!=mem.dword(address+4*i))
                    error(source,cw,true,"FISTP bytes",d.mem_wdata,mem.dword(address+4*i));
                d.mem_ready = d.mem_late_ready = 1;
                tick(d);
                if (i==0) present(d,{});
            }
        } else {
            require(!d.mem_valid && mem.dword(address)==sentinel && mem.dword(address+4)==~sentinel,
                    "unmasked FISTP invalid wrote the destination");
            tick(d);
            require(!d.mem_valid && !d.retire_count && !d.stopped && d.fp_status==initial_status &&
                    bool(d.fp_st0_valid)==!empty, "a refused FISTP m64int moved before its range check");
            tick(d);
        }
        require(!d.stopped && d.retire_count==1 && d.pc==pc+store.size(),"FISTP retirement");
        present(d,{});
        tick(d);
        if (d.fp_status!=state.status)
            error(source,cw,true,"FISTP m64int status",d.fp_status,state.status);
        const unsigned top=(state.status>>11)&7;
        require(bool(d.fp_st0_valid)==(((state.tag>>(2*top))&3)!=3) && d.fp_control==state.control,
                "FISTP m64int tag/control");
        if (d.fp_st0_valid)
            require(d.fp_st0[0]==uint32_t(source.significand) && d.fp_st0[1]==uint32_t(source.significand>>32) &&
                    d.fp_st0[2]==source.sign_exponent,"unmasked integer invalid changed ST0");
        present(d,{0x9b});
        require(bool(d.fp_error_wait)==bool(state.status&0x80),"FISTP pending numeric exception");
        ++integer64_stores;
    }

    // FIST(P) m16int and m32int: the bytes, the status word and the pop.
    // An unmasked invalid operation stores nothing and pops nothing.
    void integer_store(X87Register source, unsigned cw, bool word, bool pop) {
        prepare(cw);
        both({0xd9,0xe8});
        write_reg(7, source);
        ref->set_x87_register(7,source);
        tick(d);
        const Bytes store={uint8_t(word ? 0xdf : 0xdb),uint8_t(pop ? 0x1d : 0x15),0,0x50,0,0};
        const char *name=word ? "FIST m16int" : "FIST m32int";
        const uint16_t before=d.fp_status;
        mem.dword(destination,sentinel);
        const auto pc=d.pc;
        const auto event=step(store);
        const auto state=ref->x87_state();
        require(event.retired && event.events.empty(),"oracle FIST");
        const bool stored=!event.writes.empty();
        present(d,store);
        uint32_t value=sentinel;
        if (stored) {
            unpromised(before);
            if (!(d.mem_valid && d.mem_write && d.mem_addr==destination && d.mem_be==(word ? 3 : 15)))
                error(source,cw,pop,name,d.mem_be,word ? 3 : 15);
            value=word ? (sentinel&0xffff0000u)|(d.mem_wdata&0xffff) : uint32_t(d.mem_wdata);
        } else {
            if (d.mem_valid) error(source,cw,pop,name,1,0);
            range_checked(before);
        }
        tick(d);
        if (d.stopped || d.retire_count!=1 || d.pc!=pc+store.size())
            error(source,cw,pop,name,d.stopped,0);
        present(d,{});
        tick(d);
        if (value!=mem.dword(destination)) error(source,cw,pop,name,value,mem.dword(destination));
        if (d.fp_status!=state.status) error(source,cw,pop,name,d.fp_status,state.status);
        require(bool(d.fp_st0_valid)==!(pop && stored),"FIST pop");
        if (d.fp_st0_valid)
            require(d.fp_st0[0]==uint32_t(source.significand) && d.fp_st0[1]==uint32_t(source.significand>>32) &&
                    d.fp_st0[2]==source.sign_exponent,"FIST changed ST0");
        present(d,{0x9b});
        require(bool(d.fp_error_wait)==bool(state.status&0x80),"FIST pending numeric exception");
        ++integer_stores;
        integer_invalid+=(state.status&1)!=0;
        integer_refused+=!stored;
    }

    // FCOM or FCOMP that raises the invalid operation unmasked, on an empty
    // register or a NaN: the oracle sets C3, C2 and C0, and the RTL leaves
    // them as they were, as the Pentium's manual has FCOM do ("flags not
    // set if unmasked invalid-arithmetic-operand (#IA) exception is
    // generated") and as exec_tb.cpp pins it under Quake's masks ("FCOMP
    // m32 quiet NaN", "FCOMP with an empty register", "FUCOMPP with an
    // empty register"). The alias encodings are the same instructions.
    // This is the status word the RTL must show after such a compare: the
    // oracle's, with the three codes it had before. FTST has no such note
    // in the manual and agrees with the oracle exactly.
    static uint16_t withheld_codes(uint16_t before, uint16_t after) {
        return (after&0x81)==0x81 ? uint16_t((after&~0x4500)|(before&0x4500)) : after;
    }

    // The control word and every register against the Pentium's, and the
    // status word against the one given, once the unit is idle: a divide or
    // a square root takes about 70 clocks.
    void compare_stack(const char *what, int expected=-1) {
        present(d,{});
        for (unsigned i=0;i<256;++i) tick(d);
        const auto state=ref->x87_state();
        auto &root=*d.rootp;
        bool same=d.fp_status==(expected<0 ? state.status : uint16_t(expected)) && d.fp_control==state.control;
        for (unsigned n=0;n<8 && same;++n) {
            const unsigned at=root.pcp5_exec__DOT__floats__DOT__names[n];
            const bool valid=root.pcp5_exec__DOT__floats__DOT__valid>>at&1;
            const auto &value=((root.pcp5_exec__DOT__floats__DOT__reg_bank>>at)&1u)
                ? root.pcp5_exec__DOT__floats__DOT__bank_b[at]
                : root.pcp5_exec__DOT__floats__DOT__bank_a[at];
            same=valid==(((state.tag>>(2*n))&3)!=3) &&
                 (!valid || (value[0]==uint32_t(state.r[n].significand) &&
                             value[1]==uint32_t(state.r[n].significand>>32) &&
                             (value[2]&0xffff)==state.r[n].sign_exponent));
        }
        if (!same) {
            std::fprintf(stderr,"%s: status %04x, Pentium %04x, tags %04x\n",what,unsigned(d.fp_status),
                         unsigned(state.status),unsigned(state.tag));
            throw std::runtime_error("x87 state comparison");
        }
    }

    void two_registers(unsigned cw, X87Register top, X87Register upper) {
        prepare(cw);
        both({0xd9,0xe8});
        both({0xd9,0xe8});
        for (auto [at,value] : {std::pair<unsigned,X87Register>{7,upper},{6,top}}) {
            write_reg(at, value);
            ref->set_x87_register(at,value);
        }
        tick(d);
    }

    // An instruction presented on the clock after an arithmetic one issues,
    // whose result is still on its way to ST(0).
    void behind(const Bytes &first, const Bytes &second, X87Register top={0xc000000000000000ull,0x4000},
                X87Register upper={0xe000000000000000ull,0xc001}, unsigned cw=0x037f) {
        two_registers(cw,top,upper);
        for (const auto &op : {first,second}) {
            const auto event=step(op);
            require(event.retired && event.events.empty(),"oracle pair");
        }
        present(d,first);
        tick(d);
        require(d.retire_count==1 && !d.stopped,"the arithmetic did not issue");
        unsigned clocks=0;
        for (;;++clocks) {
            present(d,second);
            tick(d);
            if (d.retire_count) break;
            require(!d.stopped && clocks<200,"the instruction behind the arithmetic did not issue");
        }
        require(d.retire_count==1 && !d.stopped,"the instruction behind the arithmetic");
        compare_stack("behind an arithmetic result");
        ++behind_cases;
        behind_waited+=clocks!=0;
    }

    // A compare that finds a register empty with the invalid operation
    // unmasked: no pop, the exception pending, and the codes withheld.
    void unmasked_stack_fault(const Bytes &op, unsigned loaded) {
        prepare(0x037e);
        for (unsigned n=0;n<loaded;++n) both({0xd9,0xe8});
        const uint16_t before=ref->x87_state().status;
        both(op);
        const uint16_t after=ref->x87_state().status;
        require((after&0x45c1)==0x45c1,"the oracle's unmasked stack fault");
        compare_stack("an unmasked stack fault",op[0]==0xd9 ? after : withheld_codes(before,after));
        withheld+=op[0]!=0xd9;
        require((d.fp_status&0x80c1)==0x80c1,"the unmasked stack fault is not pending");
        present(d,{0x9b});
        require(d.fp_error_wait,"the unmasked stack fault does not hold WAIT");
        ++unmasked_stack_faults;
    }

    // FXAM, FTST and the compares of ST(0) with itself: the class and sign
    // of ST(0) in the condition codes, with the invalid operation masked
    // and not. A freed ST(0) keeps its value, whose sign FXAM reports.
    void examine(const Bytes &op, X87Register source, bool empty, unsigned cw) {
        prepare(cw);
        both({0xd9,0xe8});
        write_reg(7, source);
        ref->set_x87_register(7,source);
        tick(d);
        if (empty) both({0xdd,0xc0});
        const uint16_t before=ref->x87_state().status;
        both(op);
        const auto state=ref->x87_state();
        const uint16_t expected=op[0]==0xd9 ? state.status : withheld_codes(before,state.status);
        for (unsigned i=0;i<12 && d.fp_status!=expected;++i) tick(d);
        if (d.fp_status!=expected) error(source,cw,false,"examined ST(0)",d.fp_status,expected);
        compare_stack("examined ST(0)",expected);
        present(d,{0x9b});
        require(bool(d.fp_error_wait)==bool(state.status&0x80),"examined register's pending exception");
        present(d,{});
        ++examined;
        examined_pending+=(state.status&0x80)!=0;
        withheld+=expected!=state.status;
    }

    void round_to_integer(X87Register source, unsigned cw, bool empty = false) {
        prepare(cw);
        if (!empty) {
            both({0xd9,0xe8});
            write_reg(7, source);
            ref->set_x87_register(7, source);
            tick(d);
        }
        both({0xd9,0xfc});
        for (unsigned cycles = 0; d.fp_busy && cycles < 20000; ++cycles)
            tick(d);
        require(!d.fp_busy, "FRNDINT microsequence did not drain");
        const auto fpu = ref->x87_state();
        const auto st = fpu.r[(fpu.status >> 11) & 7];
        if (!d.fp_st0_valid || d.fp_status != fpu.status || d.fp_st0[0] != uint32_t(st.significand) ||
            d.fp_st0[1] != uint32_t(st.significand >> 32) || d.fp_st0[2] != st.sign_exponent)
            error(source,cw,false,"rounded integer",d.fp_status,fpu.status);
        ++rounded;
    }

    void wide_load(uint8_t opcode, uint8_t modrm, unsigned width, uint64_t lo, uint16_t hi,
                   bool fail_last = false, bool preset_st0 = false) {
        prepare(0x037f);
        if (preset_st0)
            both({0xd9,0xe8}); // FLD1
        const bool initially_valid = d.fp_st0_valid;
        constexpr uint32_t src = 0x4ffd; // An unaligned operand straddling a page boundary.
        std::array<uint32_t,3> part{uint32_t(lo),uint32_t(lo >> 32),hi};
        mem.write(src, width, reinterpret_cast<uint8_t *>(part.data()));
        const Bytes load = {opcode, modrm, uint8_t(src), uint8_t(src >> 8), 0, 0};
        const auto initial_status = d.fp_status;
        const auto pc = d.pc;
        const unsigned beats = (width + 3) / 4;
        present(d, load);
        for (unsigned i = 0; i < beats; ++i) {
            unsigned mask = width - 4*i == 2 ? 3 : 15;
            d.mem_ready = d.mem_late_ready = 0;
            d.mem_rdata = d.mem_late_rdata = part[i];
            tick(d);
            require(d.mem_valid && !d.mem_write && d.mem_addr == src + 4*i && d.mem_be == mask &&
                    !d.retire_count && d.fp_status == initial_status && bool(d.fp_st0_valid) == initially_valid &&
                    d.pc == pc, "wide load transfer");
            const bool last = i+1 == beats;
            d.mem_ready = d.mem_late_ready = 1;
            d.mem_fault = fail_last && last;
            tick(d);
            if (!last) {
                require(!d.retire_count && !d.stopped && d.wide_operand_active, "partial wide load retired");
                // The coherent fetch window can change after the first beat.
                // The remainder must use the original instruction and address.
                present(d, {});
            }
        }
        if (fail_last) {
            require(d.stopped && d.stop_reason == 2 && !d.retire_count && d.pc == pc &&
                    bool(d.fp_st0_valid) == initially_valid && d.fp_status == initial_status &&
                    !d.wide_operand_active,
                    "faulting wide load changed x87 state");
            ++wide_faults;
            return;
        }
        require(d.retire_count == 1 && d.pc == pc + load.size() && !d.stopped, "wide load retirement");
        present(d, {});
        // A 64-bit-significand FIDIV takes longer than the load path.
        for (unsigned cycles = 0; d.fp_busy && cycles < 100; ++cycles)
            tick(d);
        require(!d.fp_busy, "wide operand queue did not drain");
        require(step(load).retired, "oracle wide load");
        const auto fpu = ref->x87_state();
        const auto top = (fpu.status >> 11) & 7;
        const bool valid = ((fpu.tag >> (2*top)) & 3) != 3;
        const auto st = fpu.r[top];
        require(bool(d.fp_st0_valid) == valid && d.fp_status == fpu.status &&
                (!valid || (d.fp_st0[0] == uint32_t(st.significand) &&
                d.fp_st0[1] == uint32_t(st.significand >> 32) && d.fp_st0[2] == st.sign_exponent)),
                "wide operand state disagrees with Pentium");
        ++wide_loads;
    }

    void set_prior_flags() {
        // Push the smallest binary32 subnormal, then convert and pop it.
        // The previous store leaves DE and PE sticky and may set C1.
        mem.dword(0x4100, 1);
        d.mem_rdata = d.mem_late_rdata = 1;
        both({0xd9, 0x05, 0, 0x41, 0, 0});
        both({0xdb, 0x1d, 0, 0x42, 0, 0});
        require((d.fp_status & 0x22) == 0x22 && d.fp_status == ref->x87_state().status,
                "sticky precondition");
        ++sticky_cases;
    }

    void forwarded(unsigned cw, bool pop) {
        prepare(cw);
        both({0xd9, 0xe8}); // start with an exact 1
        // 1 + 2^-24 is halfway between consecutive binary32 values. Issue
        // the store immediately, while the extended add still owns ST(0).
        mem.dword(0x4100, 0x33800000);
        d.mem_rdata = d.mem_late_rdata = 0x33800000;
        const Bytes add = {0xd8, 0x05, 0, 0x41, 0, 0};
        require(step(add).retired, "reference add");
        present(d, add);
        tick(d);
        require(!d.retire_count && !d.stopped, "the add did not queue for its operand");
        const Bytes store = {0xd9, uint8_t(pop ? 0x1d : 0x15), 0, 0x50, 0, 0};
        require(step(store).retired, "reference forwarded store");
        present(d, store);
        unsigned stalls = 0, issued = 0;
        for (unsigned clock = 0; clock < 100 && !(d.mem_valid && d.mem_write); ++clock) {
            tick(d);
            stalls += issued;
            if (d.retire_count) {
                require(!issued && d.retire_count == 1 && d.fp_busy, "RTL add dispatch");
                issued = 1;
            }
            require(!d.stopped, "RTL add stopped");
        }
        require(stalls && d.mem_valid && d.mem_write && d.mem_wdata == mem.dword(destination),
                "pending producer did not forward its rounded result");
        tick(d);
        require(d.retire_count == 1, "forwarded store completion");
        present(d, {});
        for (unsigned n = 0; d.fp_busy && n < 100; ++n)
            tick(d);
        auto state = ref->x87_state();
        require(!d.fp_busy && d.fp_status == state.status && bool(d.fp_st0_valid) == !pop,
                "ordered status retirement of producer/store");
        ++forwarded_stores;
    }

    void run(X87Register source, unsigned cw, bool pop, bool empty, bool fault, bool prior = false) {
        prepare(cw);
        if (!empty) {
            both({0xd9, 0xe8}); // FLD1 allocates physical register 7 at TOP.
            write_reg(7, source);
            ref->set_x87_register(7, source);
            tick(d); // settle the test-only deposit before presenting the store
        }
        if (prior)
            set_prior_flags();
        const auto before = ref->x87_state();
        if (fault) {
            // Read-only DS faults on the guest store. The ring 0 handler is
            // entered through a real interrupt gate, with SS still writable.
            auto s = ref->get_state();
            s.seg[SEG_DS].ar = 0xc091;
            ref->set_state(s);
        }
        const Bytes store = {0xd9, uint8_t(pop ? 0x1d : 0x15), 0, 0x50, 0, 0};
        auto event = step(store);
        auto after = ref->x87_state();
        // Delay write acknowledgement and verify that neither flags nor TOP
        // move during the stall. On a successful transfer the outgoing bytes
        // are sampled before FSTP changes the physical ST(0) mapping.
        d.mem_ready = d.mem_late_ready = 0;
        present(d, store);
        unpromised(before.status);
        require(d.mem_valid && d.mem_write && d.mem_be == 15 && d.mem_addr == destination, "RTL store port");
        uint32_t value = d.mem_wdata;
        for (unsigned i = 0; i < 3; ++i) {
            tick(d);
            if (d.fp_status != before.status)
                error(source, cw, pop, "stalled status", d.fp_status, before.status);
            if (d.mem_wdata != value)
                error(source, cw, pop, "stalled bytes", d.mem_wdata, value);
            require(!d.retire_count && d.mem_valid, "store advanced before acknowledgement");
        }
        const auto store_pc = d.pc;
        d.mem_ready = d.mem_late_ready = 1;
        d.mem_fault = fault;
        tick(d);
        if (fault) {
            require(!event.retired && !event.events.empty() && event.events[0].vector == 13,
                    "missing oracle #GP");
            require(d.stopped && d.stop_reason == 2 && !d.retire_count && d.pc == store_pc,
                    "faulting store retired");
            require(before.status == after.status && before.tag == after.tag &&
                        mem.dword(destination) == sentinel,
                    "fault changed oracle status, tag or destination");
            ++faults;
        } else {
            require(event.retired && event.events.empty() && event.writes.size() == 1 &&
                        event.writes[0].linear == destination && event.writes[0].length == 4,
                    "oracle FST transfer");
            require(d.retire_count == 1 && d.retire_pc0 == store_pc && !d.stopped, "RTL FST retirement");
            if (value != mem.dword(destination))
                error(source, cw, pop, "stored bytes", value, mem.dword(destination));
        }
        present(d, {});
        tick(d);
        if (after.status != d.fp_status)
            error(source, cw, pop, "status", d.fp_status, after.status);
        const unsigned top = (after.status >> 11) & 7;
        bool valid = ((after.tag >> (top * 2)) & 3) != 3;
        require(bool(d.fp_st0_valid) == valid && d.fp_control == after.control,
                "stack tag or control changed");
        if (valid) {
            auto &st = after.r[top];
            require(st.sign_exponent == d.fp_st0[2] &&
                        st.significand == ((uint64_t(d.fp_st0[1]) << 32) | d.fp_st0[0]),
                    "ST(0) value changed");
        }
        ++cases;
        underflow += (after.status & 0x10) != 0;
        overflow += (after.status & 8) != 0;
        invalid += (after.status & 1) != 0;
        increment += (after.status & 0x200) != 0;
        raised_sf += (after.status & 0x40) != 0;
        if (empty && !fault) {
            both({0xdb, 0xe2}); // FNCLEX clears the new sticky stack fault with the exception bits.
            require(d.fp_status == ref->x87_state().status && (d.fp_status & 0x7f) == 0, "FNCLEX");
        }
    }

    [[noreturn]] static void error(X87Register v, unsigned cw, bool pop, const char *reason, uint32_t got,
                                   uint32_t expected) {
        std::fprintf(stderr, "%s: CW=%04x value=%04x:%016llx pop=%u got=%08x expected=%08x\n", reason, cw,
                     v.sign_exponent, (unsigned long long)v.significand, unsigned(pop), got, expected);
        throw std::runtime_error("x87 store comparison");
    }
};
} // namespace

int main() try {
    Comparison test;
    test.prefixed_control_words();
    test.environment_round_trip();
    test.native_unmasked(false);
    test.native_unmasked(true);
    for (unsigned raised : {0u,4u,1u})
        test.overlapped_unmasked(raised);
    for (uint8_t form : {0xf2,0xfb,0xfe,0xff}) {
        for (auto operand : {X87Register{0,0}, X87Register{0,0x8000},
                             X87Register{0x8000000000000000ull,0x3ffe}, X87Register{0x8000000000000000ull,0xbffe},
                             X87Register{0x8000000000000000ull,0x3fff}, X87Register{0x8000000000000000ull,0x403e}})
            test.trig(form,operand);
    }
    const std::array<uint16_t, 15> exponents{0,      1,      0x3f67, 0x3f68, 0x3f69, 0x3f6a, 0x3f7f, 0x3f80,
                                             0x3f81, 0x3fff, 0x4000, 0x407e, 0x407f, 0x7ffe, 0x7fff};
    const std::array<uint64_t, 13> mantissas{0,
                                             1,
                                             0x8000000000000000ull,
                                             0x8000000000000001ull,
                                             0x8000007fffffffffull,
                                             0x8000008000000000ull,
                                             0x8000008000000001ull,
                                             0x8000018000000000ull,
                                             0xffffff0000000000ull,
                                             0xffffff7fffffffffull,
                                             0xffffff8000000000ull,
                                             0xffffffc000000000ull,
                                             0xffffffffffffffffull};
    std::mt19937_64 rng(0x5035465354);
    const std::array<uint64_t,10> doubles{0, 0x8000000000000000ull, 1, 0x800fffffffffffffull,
        0x0010000000000000ull, 0x3ff0000000000000ull, 0xffefffffffffffffull,
        0x7ff0000000000000ull, 0x7ff8000000000000ull, 0xfff00000deadbeefull};
    for (auto bits : doubles)
        test.wide_load(0xdd, 0x05, 8, bits, 0);
    for (unsigned i = 0; i < 128; ++i) {
        test.wide_load(0xdd, 0x05, 8, rng(), 0); // FLD m64real
        test.wide_load(0xdb, 0x2d, 10, rng(), uint16_t(rng())); // FLD m80real
        test.wide_load(0xdf, 0x2d, 8, rng(), 0); // FILD m64int
        test.wide_load(0xdf, 0x05, 2, uint16_t(rng()), 0); // FILD m16int
    }
    test.wide_load(0xdf, 0x2d, 8, 1, 0, true);
    test.wide_load(0xdb, 0x2d, 10, 0x8000000000000000ull, 0x3fff, true);
    for (auto bits : doubles)
        test.wide_load(0xdc, 0x0d, 8, bits, 0, false, true); // FMUL m64real
    for (unsigned field = 0; field < 8; ++field) {
        const uint8_t modrm = uint8_t((field << 3) | 5);
        for (auto operand : {0, 1, 3, -1, -3, 32767, -32768})
            test.wide_load(0xde, modrm, 2, uint16_t(operand), 0, false, true);
        for (auto operand : {0, 1, 3, -1, -3, 2147483647, -2147483647-1})
            test.wide_load(0xda, modrm, 4, uint32_t(operand), 0, false, true);
    }
    for (unsigned pc : {0u, 2u, 3u}) {
        for (unsigned rc = 0; rc < 4; ++rc) {
            const unsigned cw = 0x7f | (pc << 8) | (rc << 10);
            for (auto exponent : exponents)
                for (auto sig : mantissas)
                    for (unsigned sign : {0u, 0x8000u})
                        for (bool pop : {false, true})
                            test.run({sig, uint16_t(sign | exponent)}, cw, pop, false, false);
            for (unsigned i = 0; i < 100; ++i) {
                const uint16_t exponent = uint16_t(16227 + rng() % 300) | uint16_t((rng() & 1) << 15);
                test.run({rng() | (uint64_t(1) << 63), exponent}, cw, rng() & 1, false, false);
            }
            for (bool pop : {false, true})
                test.forwarded(cw, pop);
            for (bool pop : {false, true})
                for (bool fault : {false, true})
                    for (bool empty : {false, true})
                        for (bool prior : {false, true})
                            test.run({0x8000018000000000ull, 0x3fff}, cw, pop, empty, fault, prior);
        }
    }
    for (unsigned rc=0;rc<4;++rc) {
        const unsigned cw=0x037f|(rc<<10);
        test.round_to_integer({0,0},cw,true);
        for (auto exponent : {0, 0x3ffc, 0x3ffe, 0x3fff, 0x4000, 0x403d, 0x403e, 0x7fff})
            for (auto sig : mantissas)
                for (auto sign : {0,0x8000})
                    test.round_to_integer({sig,uint16_t(exponent|sign)},cw);
    }
    // Either side of the limits of a word and of a doubleword, in every
    // rounding mode: 32767 and 32768 with a quarter, a half and three
    // quarters above them, and the same about 2^31.
    for (unsigned rc=0;rc<4;++rc) for (unsigned invalid_mask : {1u,0u}) {
        const unsigned cw=0x037e|invalid_mask|(rc<<10);
        for (auto exponent : {0, 0x3ffe, 0x3fff, 0x4000, 0x400b, 0x400c, 0x400d, 0x400e, 0x400f, 0x4010,
                              0x401c, 0x401d, 0x401e, 0x401f, 0x4020, 0x403e, 0x7fff})
            for (auto sig : {0ull, 0x4000000000000000ull,
                             0x8000000000000000ull, 0x8000000000000001ull, 0x8000400000000000ull,
                             0x8000800000000000ull, 0x8000800000000001ull, 0x8000c00000000000ull,
                             0x8001000000000000ull, 0xfffe000000000000ull, 0xfffe000000000001ull,
                             0xfffe800000000000ull, 0xffff000000000000ull, 0xffff000000000001ull,
                             0xffff800000000000ull, 0xfffd000000000000ull, 0xfffd800000000000ull,
                             0x8000000040000000ull, 0x8000000080000000ull, 0x8000000080000001ull,
                             0x80000000c0000000ull, 0x8000000100000000ull, 0xfffffffe00000000ull,
                             0xfffffffe00000001ull, 0xfffffffe80000000ull, 0xffffffff00000000ull,
                             0xffffffff00000001ull, 0xffffffff80000000ull, 0xfffffffd00000000ull,
                             0xfffffffd80000000ull, 0xffffffffffffffffull})
                for (auto sign : {0,0x8000})
                    for (bool word : {true,false})
                        for (bool pop : {false,true})
                            test.integer_store({sig,uint16_t(exponent|sign)},cw,word,pop);
        for (unsigned i=0;i<400;++i) {
            const bool word=i&1;
            const uint16_t exponent=uint16_t((word ? 0x400a : 0x401a)+rng()%8) | uint16_t((rng()&1)<<15);
            // Half of them are whole near the limit, so the fraction alone decides.
            const uint64_t sig=(rng()|(1ull<<63)) & (i&2 ? ~0ull : ~0ull<<(word ? 44 : 28));
            test.integer_store({sig,exponent},cw,word,rng()&1);
        }
    }
    for (const Bytes &form : {Bytes{0xd9,0xe4},Bytes{0xd9,0xe5},Bytes{0xd8,0xd0},Bytes{0xd8,0xd8},
                              Bytes{0xdc,0xd0},Bytes{0xdc,0xd8},Bytes{0xde,0xd0}}) {
        for (auto value : {X87Register{0,0}, {1,0}, {0x8000000000000000ull,0}, {0xffffffffffffffffull,0},
                           {0x8000000000000000ull,1}, {0x8000000000000000ull,0x3fff},
                           {0xc000000000000000ull,0x4000}, {0xffffffffffffffffull,0x7ffe},
                           {0x8000000000000000ull,0x7fff}, {0xc000000000000000ull,0x7fff},
                           {0x8000000000000001ull,0x7fff}, {0xffffffffffffffffull,0x7fff},
                           {0x4000000000000000ull,0x3fff}, {0,0x3fff}, {0,0x7fff},
                           {0x4000000000000000ull,0x7fff}}) {
            for (bool empty : {false,true})
                for (unsigned cw : {0x037fu,0x037eu}) {
                    test.examine(form,value,empty,cw);
                    test.examine(form,{value.significand,uint16_t(value.sign_exponent|0x8000)},empty,cw);
                }
        }
    }
    // The compares that take ST(0) alone or by an alias encoding, on an
    // empty register with the invalid operation unmasked.
    for (unsigned loaded : {0u,1u})
        for (const Bytes &op : {Bytes{0xd8,0xd1},Bytes{0xd8,0xd9},Bytes{0xdc,0xd1},Bytes{0xdc,0xd9},Bytes{0xde,0xd1}})
            test.unmasked_stack_fault(op,loaded);
    test.unmasked_stack_fault({0xd9,0xe4},0);
    // The forms that need no datapath, each behind a divide, a multiply and
    // a square root that have issued and not yet written ST(0).
    for (const Bytes &first : {Bytes{0xd8,0xf1},Bytes{0xd8,0xc9},Bytes{0xd9,0xfa}})
        for (const Bytes &second : {Bytes{0xd9,0xe5},Bytes{0xd9,0xe4},Bytes{0xd9,0xd0},Bytes{0xd9,0xf6},Bytes{0xd9,0xf7},
                                    Bytes{0xdd,0xc0},Bytes{0xdd,0xc1},Bytes{0xdf,0xc0},Bytes{0xdf,0xc1},
                                    Bytes{0xdc,0xd1},Bytes{0xdc,0xd9},Bytes{0xde,0xd1},
                                    Bytes{0xd9,0xd9},Bytes{0xdf,0xd1},Bytes{0xdf,0xd9},
                                    Bytes{0xdd,0xc9},Bytes{0xdf,0xc9},Bytes{0xdb,0xe0}})
            test.behind(first,second);
    // FTST behind a divide of zero by zero, whose NaN is still on its way
    // to a ST(0) that holds a zero, and behind the divide of a quiet NaN,
    // which raises nothing and leaves the unmasked exception to FTST.
    test.behind({0xd8,0xf1},{0xd9,0xe4},{0,0},{0,0});
    test.behind({0xd8,0xf1},{0xd9,0xe4},{0xc000000000000000ull,0x7fff},{0x8000000000000000ull,0x3fff},0x037e);
    for (unsigned rc=0;rc<4;rc++) {
        for (unsigned masks : {0x3fu,0x3eu,0x1fu,0u}) {
            const unsigned cw=0x0340|masks|(rc<<10);
            for (bool disp : {false,true}) {
                test.integer64_store({0,0},cw,true,disp);
                for (auto value : {X87Register{0,0}, {1,0}, {0x8000000000000000ull,0x3ffe},
                                   {0xc000000000000000ull,0x3fff}, {0xa000000000000000ull,0x4000},
                                   {0x8123456789abcdefull,0x4034}, {0xfffffffffffffffeull,0x403d},
                                   {0xffffffffffffffffull,0x403d}, {0x8000000000000000ull,0x403e},
                                   {0x8000000000000001ull,0x403e}, {0x8000000000000000ull,0x403f},
                                   {0x8000000000000000ull,0x7fff}, {0xc000000000000000ull,0x7fff},
                                   {0x8000000000000001ull,0x7fff}, {0x4000000000000000ull,0x3fff}}) {
                    test.integer64_store(value,cw,false,disp);
                    value.sign_exponent|=0x8000;
                    test.integer64_store(value,cw,false,disp);
                }
            }
        }
    }
    // First observed operands at original Quake 00A4:3BD78 and 00A4:3537C.
    // The guest sets RC=truncate before both stores.
    test.integer64_store({0x9b13ff0000000000ull,0x400b},0x0c7f,false,true);
    require(test.mem.dword(0x5ffc)==0x1362 && test.mem.dword(0x6000)==0,"original FISTP [ESP+0Ch]");
    test.integer64_store({0x86e0000000000000ull,0x400e},0x0c7f,false,false);
    require(test.mem.dword(0x5ffc)==0x86e0 && test.mem.dword(0x6000)==0,"original FISTP [ESP]");
    test.extended_store({0,0},true);
    test.extended_store({0x8000000000000000ull,0x3fff},false,true);
    for (auto exponent : exponents)
        for (auto sig : mantissas)
            test.extended_store({sig,exponent},false);
    for (unsigned rc=0;rc<4;++rc) {
        const unsigned cw=0x037f|(rc<<10);
        for (auto exponent : {0, 15307, 15308, 15359, 15360, 15361, 16383, 17406, 17407, 0x7fff})
            for (auto sig : {0ull,1ull,0x8000000000000000ull,0x8000000000000400ull,
                             0xfffffffffffff400ull,0xfffffffffffffc00ull,0xffffffffffffffffull})
                for (auto sign : {0,0x8000})
                    for (bool pop : {false,true})
                        test.double_store({sig,uint16_t(exponent|sign)},cw,pop);
    }
    require(test.underflow && test.overflow && test.increment && test.invalid && test.raised_sf &&
                test.faults && test.integer_invalid && test.integer_invalid<test.integer_stores &&
                test.integer_refused && test.behind_waited && test.examined_pending && test.withheld,
            "missing flag or fault coverage");
    std::cout << "{\"cases\":" << test.cases << ",\"faults\":" << test.faults
              << ",\"underflows\":" << test.underflow << ",\"overflows\":" << test.overflow
              << ",\"invalid\":" << test.invalid << ",\"stack_faults\":" << test.raised_sf
              << ",\"c1_set\":" << test.increment << ",\"prior_sticky\":" << test.sticky_cases
              << ",\"forwarded_stores\":" << test.forwarded_stores << ",\"environments\":" << test.environments
              << ",\"mixed_masks\":" << test.mixed_masks << ",\"trigonometric\":" << test.trigonometric
              << ",\"wide_operands\":" << test.wide_loads << ",\"wide_faults\":" << test.wide_faults << ",\"rounded_integers\":" << test.rounded << ",\"extended_stores\":" << test.extended_stores << ",\"double_stores\":" << test.double_stores << ",\"integer64_stores\":" << test.integer64_stores
              << ",\"integer_stores\":" << test.integer_stores << ",\"integer_invalid\":" << test.integer_invalid
              << ",\"integer_refused\":" << test.integer_refused << ",\"examined\":" << test.examined
              << ",\"examined_pending\":" << test.examined_pending
              << ",\"compare_codes_withheld\":" << test.withheld
              << ",\"behind_arithmetic\":" << test.behind_cases << ",\"behind_waited\":" << test.behind_waited
              << ",\"unmasked_stack_faults\":" << test.unmasked_stack_faults << "}\n";
    return 0;
} catch (const std::exception &e) {
    std::cerr << e.what() << '\n';
    return 1;
}

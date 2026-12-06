// SPDX-License-Identifier: MIT
#include "Vpcp5_exec.h"
#include "span_fixture.h"
#include <functional>

struct Machine : GuestMemory {
    Vpcp5_exec rtl;
    uint32_t fault_addr = UINT32_MAX;
    unsigned cycles = 0, pairs = 0, issued = 0, integer_during_fp = 0;
    unsigned delay = 0;
    uint32_t reg(unsigned n) {
        rtl.debug_reg = n;
        rtl.eval();
        return rtl.debug_data;
    }
    explicit Machine(bool paired = true, bool bounded = false) {
        rtl.bounded_x87 = bounded;
        rtl.pair_enable = paired;
        rtl.fp_cr0 = 0;
        rtl.reset = 1;
        step();
        rtl.reset = 0;
    }
    void step(const std::function<void(const Vpcp5_exec&)>& inspect = {}) {
        rtl.clk = 0;
        rtl.eval();
        uint32_t pc = rtl.pc;
        check(pc <= mem.size()-16, "instruction fetch out of bounds");
        for (unsigned i = 0; i < 4; i++) rtl.insn_bytes[i] = word(pc+4*i);
        rtl.insn_count = 16;
        rtl.mem_ready = delay == 0 || cycles % delay == 0;
        rtl.eval();
        uint32_t addr = rtl.mem_addr;
        rtl.mem_fault = addr == fault_addr;
        rtl.mem_rdata = addr <= mem.size()-4 ? word(addr) : 0;
        rtl.eval();
        if (inspect) inspect(rtl);
        bool fp_outstanding = rtl.fp_busy;
        if (rtl.mem_valid && rtl.mem_ready && !rtl.mem_fault) {
            check(addr <= mem.size()-4,"data access out of bounds");
            if (rtl.mem_write) for (unsigned i = 0; i < 4; i++)
                if (rtl.mem_be & (1u<<i)) mem.at(addr+i) = rtl.mem_wdata >> (8*i);
        }
        rtl.clk = 1;
        rtl.eval();
        ++cycles;
        unsigned count = rtl.retire_count;
        if (count && fp_outstanding && (mem[rtl.retire_pc0] & 0xf8) != 0xd8 && mem[rtl.retire_pc0] != 0x9b)
            integer_during_fp += count;
        pairs += count == 2;
        issued += count;
        rtl.clk = 0;
        rtl.eval();
    }
    void run() {
        for (int i = 0; i < 2000; i++) {
            step();
            if (rtl.stopped && !rtl.fp_busy) return;
        }
        throw std::runtime_error("execution timed out at pc="+std::to_string(rtl.pc));
    }
};

static void check_fp(unsigned precision) {
    Machine m;
    m.delay = 3;
    m.word(0x800, 0x3f800000);  // 1
    m.word(0x804, 0x40400000);  // 3
    m.word(0x808, 0x40700000);  // 3.75
    m.word(0x820, 0x0c7f | (precision << 8));  // truncate
    m.bytes({0xd9,0x2d}); m.imm(0x820); // FLDCW
    m.fld(0x804);
    m.fld(0x800);
    m.bytes({0xd8,0xf1});              // FDIV ST,ST(1)
    m.bytes({0xd9,0xc9});              // FXCH can pass an in-flight FDIV
    m.bytes({0xd8,0x0d}); m.imm(0x808); // FMUL ST,m32 -> 11.25
    m.mov(0,0x810);
    m.mov(1,0x812);
    m.bytes({0xdb,0x18});              // FISTP [EAX] -> 11
    m.fistp(0x814);                   // FISTP -> 0
    m.bytes({0x9b,0x0f,0x0b});       // FWAIT, then exit
    m.run();
    check(m.rtl.stop_reason==1 && m.rtl.pc==m.cursor-2,"incorrect execution boundary");
    check(m.word(0x810)==11 && m.word(0x814)==0,"out-of-order result or stack exchange");
    check(m.rtl.fp_control == (0x0c7f | (precision << 8)),"precision lost");
    check((m.rtl.fp_status & 0x3820)==0x20,"TOP or precision status lost");
    check(m.integer_during_fp>0 && m.pairs>0,"integer stream stalled behind x87");
}

// Check the conversion and condition-code paths independently of the core's
// arithmetic backend (whose own tests cover extended-format results).
static void check_rounding() {
    const int32_t answers[4][4] = {{2,4,-2,-4}, {2,3,-3,-4}, {3,4,-2,-3}, {2,3,-2,-3}};
    const uint32_t numbers[4] = {0x40200000,0x40600000,0xc0200000,0xc0600000};
    for (unsigned rc=0; rc<4; rc++) {
        Machine m;
        m.word(0x700,0x037f | (rc<<10));
        m.bytes({0xd9,0x2d}); m.imm(0x700);
        for (unsigned i=0; i<4; i++) {
            m.word(0x800+i*4,numbers[i]);
            m.fld(0x800+i*4); m.fistp(0x900+i*4);
        }
        m.bytes({0x9b,0x0f,0x0b});
        m.run();
        for (unsigned i=0; i<4; i++)
            check(int32_t(m.word(0x900+i*4))==answers[rc][i],"FISTP rounding/sign");
        check((m.rtl.fp_status & 0x3820)==0x20,"precision flag lost");
    }
}

static void check_integer_load_magnitude() {
    constexpr uint64_t poison=0xa53c5ac3966930cf, negative257=uint64_t(0)-257;
    for (unsigned width : {16,32,64}) for (unsigned test=0; test<3; ++test) {
        Machine m;
        const uint64_t sign=uint64_t(1)<<(width-1), mask=sign|(sign-1);
        const uint64_t raw=((test==0 ? 0 : test==1 ? sign : negative257)&mask)|(poison&~mask);
        m.word(0x800,uint32_t(raw)); m.word(0x804,uint32_t(raw>>32));
        m.bytes({uint8_t(width==32 ? 0xdb : 0xdf),uint8_t(width==64 ? 0x2d : 0x05)}); // FILD m16/m32/m64
        m.imm(0x800);
        m.bytes({0x9b,0x0f,0x0b});
        m.run();
        const unsigned exponent=test==0 ? 0 : test==1 ? 0xbfff+width-1 : 0xc007;
        const uint32_t high=test==0 ? 0 : test==1 ? 0x80000000 : 0x80800000;
        check(m.rtl.fp_st0_valid && m.rtl.fp_st0[0]==0 && m.rtl.fp_st0[1]==high &&
              m.rtl.fp_st0[2]==exponent && (m.rtl.fp_status&0x3f)==0,"signed FILD normalization or raw-width mask");
    }
    Machine m;
    m.word(0x800,uint32_t(negative257));
    m.bytes({0xd9,0xe8,0xda,0x0d}); m.imm(0x800); // FLD1; FIMUL m32
    m.bytes({0x9b,0x0f,0x0b});
    m.run();
    check(m.rtl.fp_st0_valid && m.rtl.fp_st0[0]==0 && m.rtl.fp_st0[1]==0x80800000 &&
          m.rtl.fp_st0[2]==0xc007 && (m.rtl.fp_status&0x3f)==0,"signed memory FIMUL normalization");
}

static void check_frndint() {
    struct Case {
        uint64_t before, after;
        uint16_t before_exp, after_exp, control, status;
    };
    constexpr Case cases[] = {
        {0xa000000000000000,0x8000000000000000,0x4000,0x4000,0x037f,0x020}, // nearest-even 2.5 -> 2
        {0xa000000000000000,0xc000000000000000,0xc000,0xc000,0x077f,0x220}, // round down -2.5 -> -3
        {0xffffffffffffffff,0x8000000000000000,0x3fff,0x4000,0x037f,0x220}, // exponent carry
        {0x8000000000000000,0,0xbffe,0x8000,0x037f,0x020}, // tie at distance 64 makes negative zero
        {1,0x8000000000000000,0x0000,0x3fff,0x0b7f,0x222}, // round up a denormal at distance 65
        {0x8000000000000001,0x8000000000000001,0x7fff,0x7fff,0x037e,0x001}, // suppress and defer IE
    };
    for (const auto& test : cases) {
        Machine m;
        m.word(0x800,uint32_t(test.before)); m.word(0x804,uint32_t(test.before >> 32));
        m.word(0x808,test.before_exp); m.word(0x810,test.control);
        m.bytes({0xdb,0x2d}); m.imm(0x800); // FLD m80
        m.bytes({0xd9,0x2d}); m.imm(0x810); // FLDCW
        m.bytes({0xd9,0xfc}); // FRNDINT
        unsigned wait=m.cursor;
        m.bytes({0x9b,0x0f,0x0b});
        m.run();
        check(m.rtl.fp_st0_valid && m.rtl.fp_st0[0]==uint32_t(test.after) &&
              m.rtl.fp_st0[1]==uint32_t(test.after >> 32) && m.rtl.fp_st0[2]==test.after_exp &&
              (m.rtl.fp_status&0x023f)==test.status && m.rtl.pc==wait+(test.control&1),
              "FRNDINT value, C1, floating status or WAIT boundary");
    }
}

static void check_integer_store_precision_mask() {
    for (bool wide : {false,true}) {
        Machine m;
        constexpr unsigned dest=0x900, untouched=0xdeadbeef;
        m.word(0x800,0x40200000); // 2.5
        m.word(0x810,0x035f); // nearest-even, precision unmasked
        m.fld(0x800);
        m.bytes({0xd9,0x2d}); m.imm(0x810); // FLDCW
        m.word(dest,untouched); m.word(dest+4,untouched);
        const unsigned store=m.cursor;
        if (wide) { m.bytes({0xdf,0x3d}); m.imm(dest); } // FISTP m64
        else m.fistp(dest);
        m.bytes({0x9b,0x0f,0x0b});
        m.run();
        if (wide) {
            check(m.rtl.pc==store+6 && m.word(dest)==2 && m.word(dest+4)==0 && !m.rtl.fp_st0_valid &&
                  (m.rtl.fp_status&0x80a0)==0x80a0,"m64 FISTP lost its store/pop or deferred precision exception");
        } else {
            check(m.rtl.pc==store && m.word(dest)==untouched && m.word(dest+4)==untouched &&
                  m.rtl.fp_st0_valid && m.rtl.fp_st0[0]==0 && m.rtl.fp_st0[1]==0xa0000000 &&
                  m.rtl.fp_st0[2]==0x4000 && (m.rtl.fp_status&0x80a0)==0,
                  "unsupported m32 FISTP precision mask changed memory, stack or flags");
        }
    }
}

static void check_signed_integer_store() {
    struct Case { uint32_t src; uint16_t cw; uint64_t expected; uint16_t status; };
    constexpr Case cases[] = {
        {0xc0200000,0x037f,0xfffffffffffffffe,0x020}, // nearest-even -2.5 -> -2
        {0xc0200000,0x077f,0xfffffffffffffffd,0x220}, // round down -2.5 -> -3
        {0xbf000000,0x0f7f,0,0x020}, // truncate -0.5 -> 0
        {0x5f000000,0x037f,0x8000000000000000,0x001}, // +2^63 overflow returns the indefinite
    };
    for (const auto& test : cases) {
        Machine m;
        m.word(0x800,test.src); m.word(0x810,test.cw);
        m.fld(0x800);
        m.bytes({0xd9,0x2d}); m.imm(0x810); // FLDCW
        m.bytes({0xdf,0x3d}); m.imm(0x900); // FISTP m64
        m.bytes({0x9b,0x0f,0x0b});
        m.run();
        check(m.word(0x900)==uint32_t(test.expected) && m.word(0x904)==uint32_t(test.expected>>32) &&
              (m.rtl.fp_status&0x023f)==test.status && !m.rtl.fp_st0_valid && m.rtl.pc==m.cursor-2,
              "signed m64 FISTP result, C1, flags or pop");
    }
}

static void check_trig_snapshot() {
    unsigned clocks=0;
    for (bool reset_first : {false,true}) {
        Machine m;
        if (reset_first) {
            m.bytes({0xd9,0xe8,0xd9,0xff,0x0f,0x0b}); // Start FCOS(1), then reset while busy.
            for (unsigned i=0; i<16 && !(m.rtl.pc==4 && m.rtl.fp_busy); ++i) m.step();
            check(m.rtl.pc==4 && m.rtl.fp_busy,"trig reset did not interrupt a running operation");
            m.rtl.reset=1; m.step(); m.rtl.reset=0;
            check(!m.rtl.fp_busy,"trig reset left an outstanding operation");
            m.cursor=0;
        }
        m.bytes({0xd9,0xe8,0xd9,0xfe}); // FLD1; FSIN
        m.bytes({0xdb,0x3d}); m.imm(0x800); // FSTP m80
        m.bytes({0xd9,0xe8,0xd9,0xe0,0xd9,0xfe}); // FLD1; FCHS; FSIN
        m.bytes({0xdb,0x3d}); m.imm(0x810);
        m.bytes({0xd9,0xee,0xd9,0xff,0x0f,0x0b}); // FLDZ; FCOS takes the zero shortcut.
        const unsigned start=m.cycles;
        m.run();
        check(m.word(0x804)==0xd76aa478 && (m.word(0x808)&0xffff)==0x3ffe &&
              m.word(0x810)==m.word(0x800) && m.word(0x814)==m.word(0x804) &&
              (m.word(0x818)&0xffff)==0xbffe,"successive FSIN did not use each operation's operand");
        check(m.rtl.fp_st0_valid && m.rtl.fp_st0[0]==0 && m.rtl.fp_st0[1]==0x80000000 &&
              m.rtl.fp_st0[2]==0x3fff && m.rtl.pc==m.cursor-2,"FCOS zero shortcut after successive FSIN");
        if (reset_first) check(m.cycles-start==clocks,"trig reset altered the next program's cadence");
        else clocks=m.cycles-start;
    }
    std::cout<<"x87 trig snapshot sequence: "<<clocks<<" clocks\n";
}

static void check_store_forwarding() {
    for (bool serial : {false,true}) {
        Machine m;
        m.word(0x700,serial ? 0x037e : 0x037f);
        m.bytes({0xd9,0x2d}); m.imm(0x700); // FLDCW
        m.bytes({0xd9,0xe8,0xd9,0xe8,0xd8,0xc1}); // FLD1; FLD1; FADD ST,ST(1)
        m.fistp(0x900);
        m.bytes({0x9b,0x0f,0x0b});
        unsigned value_cycle=0, store_cycle=0;
        bool value_busy=false, store_busy=false;
        for (unsigned i=0; i<100 && !(m.rtl.stopped && !m.rtl.fp_busy); ++i) {
            m.step([&](const Vpcp5_exec& rtl) {
                if (!value_cycle && rtl.fp_st0_valid && rtl.fp_st0[2]==0x4000 &&
                    rtl.fp_st0[1]==0x80000000 && rtl.fp_st0[0]==0) {
                    value_cycle=m.cycles;
                    value_busy=rtl.fp_busy;
                }
                if (!store_cycle && rtl.mem_valid && rtl.mem_write && rtl.mem_addr==0x900) {
                    store_cycle=m.cycles;
                    store_busy=rtl.fp_busy;
                }
            });
        }
        check(m.rtl.stopped && m.word(0x900)==2 && value_cycle && value_busy,
              "x87 return or ST0 visibility changed");
        check(serial ? store_cycle>value_cycle && !store_busy : store_cycle==value_cycle && store_busy,
              "x87 conversion did not honor its masked/serial forwarding cadence");
    }
}

static void check_compare_and_stack() {
    Machine m;
    // ST(0)=0, ST(1)=1. FCOMPP must compare older ST0 with ST1 before popping twice.
    m.bytes({0xd9,0xe8,0xd9,0xee,0xde,0xd9,0x9b,0x0f,0x0b});
    m.run();
    check((m.rtl.fp_status & 0x7d00)==0x100 && !m.rtl.fp_st0_valid,"FCOMPP order or stack depth");
    Machine full;
    for (int n=0; n<9; n++) full.bytes({0xd9,0xe8});
    full.run();
    check(full.rtl.pc==16 && full.rtl.stop_reason==1 && full.rtl.fp_st0_valid,
          "overflow left imprecise restart address");
    Machine unmasked;
    unmasked.word(0x700,0x037b);
    unmasked.bytes({0xd9,0xe8,0xd9,0xee,0xd9,0x2d}); unmasked.imm(0x700);
    const auto offset=unmasked.cursor;
    unmasked.bytes({0xd8,0xf9,0xdf,0xe0,0x9b}); // FDIVR; FNSTSW AX; WAIT
    unmasked.run();
    check(unmasked.rtl.pc==offset+4 && unmasked.rtl.stop_reason==1 &&
          unmasked.rtl.fp_control==0x037b && (unmasked.rtl.fp_status&0xb884)==0xb084 &&
          unmasked.rtl.fp_st0_valid && unmasked.rtl.fp_st0[0]==0 && unmasked.rtl.fp_st0[1]==0,
          "unmasked divide changed ST(0) or failed to defer its exception");
}

static void check_store_fault() {
    Machine m;
    m.fault_addr=0x880;
    m.bytes({0xd9,0xe8}); // FLD1
    m.fistp(0x880);
    m.run();
    check(m.rtl.stop_reason==2 && m.rtl.pc==2,"wrong fault restart address");
    check(m.word(0x880)==0 && m.rtl.fp_st0_valid && (m.rtl.fp_status & 0x3800)==0x3800,
          "faulting store modified memory or popped stack");
    m.fault_addr=UINT32_MAX;
    m.rtl.redirect_valid=1; m.rtl.redirect_pc=2; m.step(); m.rtl.redirect_valid=0;
    m.bytes({0x0f,0x0b});
    m.run();
    check(m.word(0x880)==1 && m.rtl.pc==m.cursor-2,"failed to restart FISTP");
}

static void check_real_store_admission() {
    enum Case { MaskedOverflow, UnsupportedOverflowMask, InvalidSNaN, InvalidEmpty };
    for (bool wide : {false,true}) for (Case test : {MaskedOverflow,UnsupportedOverflowMask,InvalidSNaN,InvalidEmpty}) {
        Machine m;
        constexpr unsigned source=0x800, control=0x810, dest=0x900, untouched=0xdeadbeef;
        if (test!=InvalidEmpty) {
            m.word(source,test==InvalidSNaN ? 1 : 0);
            m.word(source+4,0x80000000);
            m.word(source+8,test==InvalidSNaN ? 0x7fff : 0x4400);
            m.bytes({0xdb,0x2d}); m.imm(source); // FLD m80, retaining the raw encoding
        }
        m.word(control,test==MaskedOverflow ? 0x037f : test==UnsupportedOverflowMask ? 0x0377 : 0x037e);
        m.bytes({0xd9,0x2d}); m.imm(control); // FLDCW
        unsigned store=m.cursor;
        m.word(dest,untouched); m.word(dest+4,untouched);
        m.bytes({uint8_t(wide ? 0xdd : 0xd9),0x1d}); m.imm(dest); // FSTP m32/m64
        m.bytes({0x9b,0x0f,0x0b});
        m.run();
        if (test==MaskedOverflow) {
            check(m.rtl.pc==store+7 && !m.rtl.fp_st0_valid && (m.rtl.fp_status&0x28)==0x28 &&
                  m.word(dest)==(wide ? 0 : 0x7f800000) && m.word(dest+4)==(wide ? 0x7ff00000 : untouched),
                  "masked real overflow did not store/pop or retain its sticky flags");
        } else {
            check(m.word(dest)==untouched && m.word(dest+4)==untouched && bool(m.rtl.fp_st0_valid)==(test!=InvalidEmpty),
                  "suppressed real store changed memory or stack");
            if (test==UnsupportedOverflowMask) {
                check(m.rtl.pc==store && (m.rtl.fp_status&0x3f)==0,
                      "store with unsupported overflow mask executed");
            } else {
                check(m.rtl.pc==store+6 && (m.rtl.fp_status&0x41)==(test==InvalidEmpty ? 0x41 : 1),
                      "unmasked real invalid did not surface at WAIT");
                if (test==InvalidSNaN)
                    check(m.rtl.fp_st0[0]==1 && m.rtl.fp_st0[1]==0x80000000 && m.rtl.fp_st0[2]==0x7fff,
                          "suppressed real store changed the raw SNaN");
            }
        }
    }
}

// Bounded x87 stages a decoded memory operand once, including across stalls
// and invalidated instruction bytes. Full-range integer and FP issue bypass it.
static void check_bounded_prepare() {
    for (bool operands : {false,true}) {
        unsigned previous = 0;
        for (bool bounded : {false,true}) {
            Machine m(true,bounded);
            m.mov(0,4); m.mov(1,8);
            m.bytes({0xdb,0xe3,0xd9,0xe8}); // FNINIT; FLD1
            if (operands) {
                m.bytes({0xd9,0x3d}); m.imm(0x800); // FNSTCW
                m.bytes({0xdb,0x3d}); m.imm(0x810); // FSTP m80
                m.bytes({0xd9,0x35}); m.imm(0x820); // FNSTENV
                m.bytes({0xd9,0x25}); m.imm(0x820); // FLDENV
            }
            m.bytes({0x9b,0x0f,0x0b});
            m.run();
            check(m.pairs==1 && m.reg(0)==4 && m.reg(1)==8 && m.rtl.pc==m.cursor-2,
                  "bounded prepare stalled integer issue or changed final EIP");
            if (operands)
                check(m.word(0x800)==0x037f && m.word(0x814)==0x80000000 && m.word(0x818)==0x3fff &&
                      m.rtl.fp_control==0x037f && !m.rtl.fp_st0_valid,"bounded operand result");
            if (bounded) {
                check(m.cycles==previous+(operands ? 4u : 0u),"bounded preparation cadence");
                std::cout<<"x87 prepare "<<(operands ? "four operands" : "registers")
                         <<": "<<previous<<" -> "<<m.cycles<<" clocks\n";
            } else previous=m.cycles;
        }
    }
}

int main(int argc, char** argv) {
    try {
        check_bounded_prepare();
        for (unsigned pc : {0,2,3}) check_fp(pc);
        check_store_fault();
        check_real_store_admission();
        check_rounding();
        check_integer_load_magnitude();
        check_frndint();
        check_integer_store_precision_mask();
        check_signed_integer_store();
        check_trig_snapshot();
        check_store_forwarding();
        check_compare_and_stack();
        if (argc==2) benchmark<Machine>(argv[1]);
        std::cout << "PASS PCP5 integer/x87 execution and restart\n";
        return 0;
    } catch(const std::exception& e) {
        std::cerr << "FAIL " << e.what() << '\n';
        return 1;
    }
}

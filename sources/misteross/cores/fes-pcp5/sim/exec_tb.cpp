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
        rtl.scalar_x87_active = 0;
        rtl.pair_enable = paired;
        rtl.fp_cr0 = 0;
        rtl.reset = 1;
        step();
        rtl.reset = 0;
    }
    // The early port's answers, each a fixed count of clocks after it was
    // asked: a load's bytes as they were then, or a store's promise.
    struct Early { bool hit=false, pair=false; uint32_t data=0, second=0; };
    std::array<Early,3> early{};
    void step(const std::function<void(const Vpcp5_exec&)>& inspect = {}) {
        rtl.clk = 0;
        rtl.eval();
        uint32_t pc = rtl.pc;
        check(pc <= mem.size()-16, "instruction fetch out of bounds");
        for (unsigned i = 0; i < 4; i++) rtl.insn_bytes[i] = word(pc+4*i);
        rtl.insn_count = 16;
        rtl.mem_ready = rtl.mem_late_ready = delay == 0 || cycles % delay == 0;
        rtl.eval();
        uint32_t addr = rtl.mem_addr;
        rtl.mem_fault = addr == fault_addr;
        rtl.mem_rdata = rtl.mem_late_rdata = addr <= mem.size()-4 ? word(addr) : 0;
        rtl.mem_store_room = 1;
        const Early due = early[0];
        early = {early[1],early[2],Early{}};
        rtl.mem_early_hit = due.hit && !(rtl.mem_valid && rtl.mem_ready && !rtl.mem_write);
        rtl.mem_early_pair = rtl.mem_early_hit && due.pair;
        if (rtl.mem_early_hit) { rtl.mem_rdata = due.data; rtl.mem_second_rdata = due.second; }
        rtl.eval();
        if (rtl.mem_commit) {   // taken at once, and given no reply
            rtl.mem_ready = rtl.mem_late_ready = 0;
            rtl.eval();
            check(rtl.mem_commit && rtl.mem_valid && rtl.mem_write && !rtl.mem_fault,"a commit without its store");
        }
        if (rtl.mem_early) {
            const uint32_t from = rtl.mem_early_addr, second = (from & ~15u) | rtl.mem_early_second;
            const unsigned size = rtl.mem_early_be == 15 ? 4 : rtl.mem_early_be == 3 ? 2 : 1;
            if ((from & 15) + size <= 16 && from != fault_addr && (from | 15) < mem.size() - 4)
                early[2] = {true,bool(rtl.mem_early_dual),word(from),word(second)};
        }
        if (inspect) inspect(rtl);
        bool fp_outstanding = rtl.fp_busy;
        if (rtl.mem_valid && (rtl.mem_ready || rtl.mem_commit) && !rtl.mem_fault) {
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
        // Either width stores, pops and leaves the precision exception for the WAIT.
        check(m.rtl.pc==store+6 && m.word(dest)==2 && m.word(dest+4)==(wide ? 0 : untouched) && !m.rtl.fp_st0_valid &&
              (m.rtl.fp_status&0x80a0)==0x80a0,
              wide ? "m64 FISTP lost its store/pop or deferred precision exception" :
                     "m32 FISTP lost its store/pop or deferred precision exception");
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

// FNSTSW m16 behind one multiply stores the status that multiply leaves,
// with its inexact flag and rounding direction, whichever clock of that
// multiply it arrives on and however long the store holds the head.
static void check_status_store() {
    for (uint32_t operand : {0x3f8ccccdu, 0x3fd55555u}) // squares round down, then up
    for (unsigned delay=0; delay<5; ++delay) {
        Machine m;
        m.word(0x800,0x007f);               // single precision, all masked
        m.word(0x804,operand);
        m.word(0x900,0xffffffff);
        m.bytes({0xdb,0xe3});               // FNINIT
        m.bytes({0xd9,0x2d}); m.imm(0x800); // FLDCW
        m.fld(0x804);
        m.bytes({0xd8,0x0d}); m.imm(0x804); // FMUL m32
        for (unsigned n=0; n<delay; ++n) m.bytes({0x90});
        m.bytes({0xdd,0x3d}); m.imm(0x900); // FNSTSW m16
        m.bytes({0xd8,0x0d}); m.imm(0x804); // FMUL m32
        m.bytes({0xdf,0xe0});               // FNSTSW AX
        m.bytes({0xa3}); m.imm(0x910);      // MOV [0x910],EAX
        m.bytes({0x9b,0x0f,0x0b});
        m.run();
        const uint32_t expected = operand == 0x3fd55555u ? 0xffff3a20 : 0xffff3820;
        check(m.word(0x900)==expected,"FNSTSW m16 behind a multiply stored the wrong status");
        check((m.word(0x910)&0xfdff)==0x3820,"FNSTSW AX behind a second multiply read the wrong status");
    }
}

// A denormal operand goes through the normalizing stage; a normal one
// issued with nothing ahead of it skips that stage. Both orders, back to
// back, give the same products.
static void check_denormal_operands() {
    Machine m;
    m.word(0x800,0x00000001);           // 2^-149, a single-precision denormal
    m.word(0x804,0x40400000);           // 3.0
    m.bytes({0xd9,0xe8});               // FLD1
    m.bytes({0xd8,0x0d}); m.imm(0x800); // FMUL m32 denormal
    m.bytes({0xd8,0x0d}); m.imm(0x804); // FMUL m32 normal, behind it
    m.bytes({0xdb,0x3d}); m.imm(0x900); // FSTP m80
    m.fld(0x804);
    m.bytes({0xd8,0x0d}); m.imm(0x804); // FMUL m32 normal, nothing ahead
    m.bytes({0xd8,0x0d}); m.imm(0x800); // FMUL m32 denormal, behind it
    m.bytes({0xdb,0x3d}); m.imm(0x910);
    m.fld(0x804);
    m.bytes({0xd8,0x35}); m.imm(0x800); // FDIV m32 denormal, nothing ahead
    m.bytes({0xdb,0x3d}); m.imm(0x920);
    m.word(0x810,1); m.word(0x814,0); m.word(0x818,0); // 2^-16445, an extended denormal
    m.word(0x820,0x71800000);           // 2^100
    m.bytes({0xdb,0x2d}); m.imm(0x810); // FLD m80
    m.bytes({0xd8,0x0d}); m.imm(0x820); // FMUL m32 of the denormal register, nothing ahead
    m.bytes({0xdb,0x3d}); m.imm(0x930);
    m.bytes({0x9b,0x0f,0x0b});
    m.run();
    check(m.word(0x930)==0 && m.word(0x934)==0x80000000 && (m.word(0x938)&0xffff)==0x0026,
          "a multiply of a denormal register computed the wrong product");
    check(m.word(0x920)==0 && m.word(0x924)==0xc0000000 && (m.word(0x928)&0xffff)==0x4095,
          "a divide by a denormal computed the wrong quotient");
    check(m.word(0x900)==0 && m.word(0x904)==0xc0000000 && (m.word(0x908)&0xffff)==0x3f6b,
          "a normal multiply behind a denormal one computed the wrong product");
    check(m.word(0x910)==0 && m.word(0x914)==0x90000000 && (m.word(0x918)&0xffff)==0x3f6d,
          "a denormal multiply behind a normal one computed the wrong product");
}

static void check_store_forwarding() {
    for (bool serial : {false,true}) {
        Machine m;
        m.word(0x700,serial ? 0x037e : 0x037f);
        m.bytes({0xd9,0x2d}); m.imm(0x700); // FLDCW
        m.bytes({0xd9,0xe8}); m.fistp(0x910); m.bytes({0x9b}); // the page is promised from here on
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
        // A conversion that raises nothing unmasked is announced on the clock its operand
        // returns, its page being promised, and committed on the next. With the
        // invalid operation unmasked it first waits a clock for the range check.
        check(store_cycle==value_cycle+1+serial && store_busy,"x87 conversion did not store its forwarded operand");
    }
}

// Quake's DOS runtime clears the invalid and zero-divide masks. Operations
// that provably cannot raise either still overlap as they do fully masked.
static unsigned quake_mask_chain(unsigned control, unsigned delay) {
    Machine m;
    m.delay=delay;
    constexpr unsigned a=0x800, b=0x804, c=0x808, d=0x80c, e=0x810, cw=0x820, out=0x900, blocks=6;
    m.word(a,0x3fc00000); m.word(b,0x40000000); m.word(c,0x40400000); // 1.5, 2, 3
    m.word(d,0x40800000); m.word(e,0x3f000000);                       // 4, 0.5
    m.word(cw,control);
    m.bytes({0xd9,0x2d}); m.imm(cw);      // FLDCW
    for (unsigned n=0; n<blocks; ++n) {
        m.fld(a); m.fld(b); m.fld(c);
        m.bytes({0xd8,0x35}); m.imm(d);   // FDIV m32: c/d, b, a
        m.bytes({0xd9,0xc9});             // FXCH ST(1) passes the divide
        m.bytes({0xd8,0x0d}); m.imm(e);   // FMUL m32: b*e, c/d, a
        m.bytes({0xd9,0xca});             // FXCH ST(2)
        m.bytes({0xd8,0x05}); m.imm(c);   // FADD m32: a+c, c/d, b*e
        m.bytes({0xde,0xc2});             // FADDP ST(2),ST: c/d, a+c+b*e
        m.bytes({0xde,0xc9});             // FMULP ST(1),ST waits for the divide
        m.bytes({0xd9,0x1d}); m.imm(out+4*n); // FSTP m32
    }
    m.bytes({0x9b,0x0f,0x0b});
    const unsigned start=m.cycles;
    m.run();
    check(m.rtl.stop_reason==1 && m.rtl.pc==m.cursor-2,"exception-mask chain boundary");
    for (unsigned n=0; n<blocks; ++n) check(m.word(out+4*n)==0x40840000,"exception-mask chain result"); // 4.125
    check(m.rtl.fp_control==((control&0x1f3f)|0x40) && (m.rtl.fp_status&0xb8ff)==0 && !m.rtl.fp_st0_valid,
          "exception-mask chain status or stack depth");
    return m.cycles-start;
}

static void check_quake_mask_overlap() {
    bool overlapped=true;
    for (unsigned delay : {0u,3u}) {
        const unsigned masked=quake_mask_chain(0x127f,delay), quake=quake_mask_chain(0x127a,delay);
        std::cout<<"x87 chain, memory ready every "<<(delay ? delay : 1)<<": masked "<<masked
                 <<" clocks, IE/ZE unmasked "<<quake<<" clocks\n";
        overlapped&=quake==masked;
    }
    check(overlapped,"operations that cannot raise an unmasked exception did not overlap");
}

// An unmasked exception stays precise while older safe operations are in
// flight: it suppresses its own result and pop, FNSTSW AX and the next
// waiting instruction see it, and nothing younger takes effect.
static void check_quake_mask_precision() {
    struct Value { uint64_t significand; uint16_t exponent; };
    struct Case {
        const char* name;
        std::vector<uint8_t> code; // operands and the operation under test
        unsigned flags;            // sticky exception bits, zero when the operation completes
        std::vector<Value> stack;  // ST(0) first, after the operation
        unsigned codes=0;          // C3..C0 as status bits
    };
    constexpr unsigned a=0x800, b=0x804, c=0x808, d=0x80c, zero=0x810, negative=0x814, quiet=0x818,
                       signalling=0x81c, infinity=0x820, huge=0x824, cw=0x830, younger=0x900, integer=0x910,
                       dump=0xa00, resume=0x400;
    constexpr Value A{0xc000000000000000,0x3fff}, B{0x8000000000000000,0x4000}, Q{0xc000000000000000,0x3ffe},
                    Z{0,0}, N{0x8000000000000000,0xc000}, I{0x8000000000000000,0x7fff},
                    H{0x8000000000000000,0x4027}, QB{0xc000000000000000,0x3ffd};
    auto at = [](std::initializer_list<uint8_t> op, unsigned address) {
        std::vector<uint8_t> v(op);
        for (unsigned i=0; i<4; ++i) v.push_back(address>>(8*i));
        return v;
    };
    auto join = [](std::initializer_list<std::vector<uint8_t>> parts) {
        std::vector<uint8_t> v;
        for (const auto& part : parts) v.insert(v.end(),part.begin(),part.end());
        return v;
    };
    const std::vector<uint8_t> fldz{0xd9,0xee}, fxch{0xd9,0xc9};
    const auto fld_b=at({0xd9,0x05},b);
    const Case cases[] = {
        {"FDIVRP by a zero register",join({fldz,fld_b,{0xde,0xf1}}),4,{B,Z,Q,A}},
        {"FDIVP by a zero register",join({fld_b,fldz,{0xde,0xf9}}),4,{Z,B,Q,A}},
        {"FDIV ST,ST(i) by a zero register",join({fldz,fld_b,{0xd8,0xf1}}),4,{B,Z,Q,A}},
        {"FDIVR ST,ST(i) by a zero register",join({fld_b,fldz,{0xd8,0xf9}}),4,{Z,B,Q,A}},
        {"FDIV ST(i),ST by a zero register",join({fld_b,fldz,{0xdc,0xf9}}),4,{Z,B,Q,A}},
        {"FDIVR ST(i),ST by a zero register",join({fldz,fld_b,{0xdc,0xf1}}),4,{B,Z,Q,A}},
        {"FDIV m32 by zero",join({fld_b,at({0xd8,0x35},zero)}),4,{B,Q,A}},
        {"FDIVR m32 of a zero register",join({fldz,at({0xd8,0x3d},b)}),4,{Z,Q,A}},
        {"FIDIV m32 by zero",join({fld_b,at({0xda,0x35},zero)}),4,{B,Q,A}},
        {"FDIVP of the pending quotient by zero",join({fldz,{0xde,0xf9}}),4,{Z,Q,A}},
        {"FDIVP zero by zero",join({fldz,fldz,{0xde,0xf9}}),1,{Z,Z,Q,A}},
        {"FSQRT of a negative",join({at({0xd9,0x05},negative),{0xd9,0xfa}}),1,{N,Q,A}},
        {"FCOMP m32 quiet NaN",join({fld_b,at({0xd8,0x1d},quiet)}),1,{B,Q,A}},
        {"FLD m32 signalling NaN",at({0xd9,0x05},signalling),1,{Q,A}},
        {"FSUB m32 infinity from infinity",join({at({0xd9,0x05},infinity),at({0xd8,0x25},infinity)}),1,{I,Q,A}},
        {"FMUL m32 infinity by a zero register",join({fldz,at({0xd8,0x0d},infinity)}),1,{Z,Q,A}},
        {"FISTP m32 out of range",join({at({0xd9,0x05},huge),at({0xdb,0x1d},integer)}),1,{H,Q,A}},
        {"FCOMP with an empty register",{0xd8,0xdd},0x41,{Q,A}},
        {"FUCOMPP with an empty register",join({fxch,{0xdd,0xd8},{0xda,0xe9}}),0x41,{Q}},
        {"FSTP ST(i) of an empty ST(0)",join({{0xdd,0xd8},{0xdd,0xd8},{0xdd,0xd9}}),0x41,{}},
        // The same shapes complete, pop and release younger work when nothing is raised.
        {"FDIVP zero by a nonzero register",join({fldz,fld_b,{0xde,0xf9}}),0,{Z,Q,A}},
        {"FDIVP of the pending quotient",join({fld_b,{0xde,0xf9}}),0,{QB,A}},
        {"FCOMP m32",join({fld_b,at({0xd8,0x1d},b)}),0,{Q,A},0x4000},
        {"FISTP m32",join({fld_b,at({0xdb,0x1d},integer)}),0,{Q,A}},
    };
    for (unsigned delay : {0u,3u}) for (const auto& test : cases) {
        Machine m;
        m.delay=delay;
        m.word(a,0x3fc00000); m.word(b,0x40000000); m.word(c,0x40400000); m.word(d,0x40800000);
        m.word(zero,0); m.word(negative,0xc0000000); m.word(quiet,0x7fc00000); m.word(signalling,0x7fa00000);
        m.word(infinity,0x7f800000); m.word(huge,0x53800000); m.word(cw,0x127a);
        m.word(younger,0xdeadbeef); m.word(integer,0xdeadbeef);
        m.bytes({0xd9,0x2d}); m.imm(cw);    // FLDCW
        m.fld(a); m.fld(c);
        m.bytes({0xd8,0x35}); m.imm(d);     // An older FDIV m32 is still in flight.
        for (auto byte : test.code) m.mem.at(m.cursor++)=byte;
        m.bytes({0xdf,0xe0});               // FNSTSW AX waits for both and reports the summary.
        const unsigned waiting=m.cursor;
        m.bytes({0xd9,0x1d}); m.imm(younger); // FSTP m32 is the next waiting instruction.
        m.bytes({0xd9,0xe8,0xd9,0xe8});     // Two FLD1 must never run behind an exception.
        m.bytes({0x0f,0x0b});
        const unsigned end=m.cursor-2;
        m.run();
        const unsigned depth=test.stack.size();
        const unsigned top=(8-depth)&7;
        const unsigned status=(test.flags ? 0x8080|test.flags : 0)|(top<<11)|test.codes;
        if ((m.reg(0)&0xffff)!=status || m.rtl.pc!=(test.flags ? waiting : end))
            std::cerr<<test.name<<" delay "<<delay<<": AX "<<std::hex<<(m.reg(0)&0xffff)<<" expected "<<status
                     <<" status "<<m.rtl.fp_status<<" pc "<<m.rtl.pc<<std::dec<<'\n';
        check((m.reg(0)&0xffff)==status,"FNSTSW AX after an operation under Quake's exception masks");
        if (test.flags) {
            check(m.rtl.stop_reason==1 && m.rtl.pc==waiting && m.rtl.fp_status==status,
                  "unmasked exception was not reported at the next waiting instruction");
            check(m.word(younger)==0xdeadbeef && m.word(integer)==0xdeadbeef,
                  "an instruction behind an unmasked exception stored");
        } else {
            // The younger FSTP popped the first value and both FLD1 ran.
            check(m.rtl.stop_reason==1 && m.rtl.pc==end &&
                  (m.rtl.fp_status&0xb8ff)==(((top-1)&7)<<11),
                  "exception-free risky operation did not release younger instructions");
            check(m.rtl.fp_st0_valid && m.rtl.fp_st0[2]==0x3fff && m.rtl.fp_st0[1]==0x80000000,
                  "younger FLD1 after an exception-free risky operation");
            const auto& first=test.stack.at(0);
            check(m.word(younger)==(first.exponent==0 ? 0u : first.exponent==0x3ffe ? 0x3f400000 : 0x3ec00000),
                  "younger FSTP after an exception-free risky operation");
        }
        // Clear the exception and read back every register the stack holds.
        m.rtl.redirect_valid=1; m.rtl.redirect_pc=resume; m.step(); m.rtl.redirect_valid=0;
        m.cursor=resume;
        m.bytes({0xdb,0xe2});               // FNCLEX
        const unsigned extra=test.flags ? 0 : 1;
        for (unsigned n=0; n<depth+extra; ++n) { m.bytes({0xdb,0x3d}); m.imm(dump+16*n); } // FSTP m80
        m.bytes({0x9b,0x0f,0x0b});
        m.run();
        check(m.rtl.pc==m.cursor-2 && !m.rtl.fp_st0_valid && (m.rtl.fp_status&0xb8ff)==0,
              "stack depth after an operation under Quake's exception masks");
        for (unsigned n=0; n<depth+extra; ++n) {
            // Without an exception the FSTP consumed ST(0) and two ones were pushed.
            const Value one{0x8000000000000000,0x3fff};
            const Value expected=test.flags ? test.stack[n] : n<2 ? one : test.stack[n-1];
            const uint64_t significand=m.word(dump+16*n)|(uint64_t(m.word(dump+16*n+4))<<32);
            if (significand!=expected.significand || (m.word(dump+16*n+8)&0xffff)!=expected.exponent)
                std::cerr<<test.name<<" delay "<<delay<<": ST("<<n<<") "<<std::hex<<(m.word(dump+16*n+8)&0xffff)
                         <<':'<<significand<<std::dec<<'\n';
            check(significand==expected.significand && (m.word(dump+16*n+8)&0xffff)==expected.exponent,
                  "register contents after an operation under Quake's exception masks");
        }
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

static void check_straddling_store_promise() {
    Machine m;
    m.fault_addr=0xa00;
    m.mov(3,0x900);
    m.bytes({0xd9,0xe8});             // FLD1
    const uint32_t store_pc=m.cursor;
    m.bytes({0xd9,0x9b}); m.imm(0x100); // FSTP dword [EBX+100h]
    m.bytes({0x0f,0x0b});
    std::array<bool,3> early_hits={};
    unsigned partial_cycles=0;
    for (int i=0; i<200 && !(m.rtl.stopped && !m.rtl.fp_busy); ++i) {
        m.rtl.clk=0;
        m.rtl.eval();
        const uint32_t pc=m.rtl.pc;
        const bool incomplete=pc==store_pc && partial_cycles<5;
        for (unsigned w=0; w<4; ++w) m.rtl.insn_bytes[w]=m.word(pc+4*w);
        if (incomplete) {
            m.rtl.insn_bytes[0]&=0xffffu;
            for (unsigned w=1; w<4; ++w) m.rtl.insn_bytes[w]=0;
            m.rtl.insn_count=2;
            ++partial_cycles;
        } else {
            m.rtl.insn_count=16;
        }
        m.rtl.mem_store_room=1;
        m.rtl.mem_store_busy=0;
        m.rtl.mem_early_hit=early_hits[2];
        m.rtl.mem_ready=m.rtl.mem_late_ready=1;
        m.rtl.eval();
        const uint32_t addr=m.rtl.mem_addr;
        m.rtl.mem_fault=addr==m.fault_addr;
        m.rtl.mem_rdata=m.rtl.mem_late_rdata=addr<=m.mem.size()-4 ? m.word(addr) : 0;
        m.rtl.eval();
        check(!(incomplete && m.rtl.mem_early && m.rtl.mem_early_write),
              "incomplete x87 store sent an early store promise");
        check(!m.rtl.mem_commit,"straddling x87 store committed on a provisional or faulting address");
        if (m.rtl.mem_valid && m.rtl.mem_ready && !m.rtl.mem_fault && m.rtl.mem_write) {
            for (unsigned b=0; b<4; ++b)
                if (m.rtl.mem_be&(1u<<b)) m.mem.at(addr+b)=m.rtl.mem_wdata>>(8*b);
        }
        early_hits={m.rtl.mem_early && m.rtl.mem_early_write && m.rtl.mem_early_addr!=m.fault_addr,
                    early_hits[0], early_hits[1]};
        m.rtl.clk=1;
        m.rtl.eval();
        m.rtl.clk=0;
        m.rtl.eval();
    }
    check(partial_cycles==5 && m.rtl.stopped && m.rtl.stop_reason==2 && m.rtl.pc==store_pc,
          "straddling x87 store did not stop with a fault at its PC");
    check(m.word(0x900)==0 && m.word(0xa00)==0 && m.rtl.fp_st0_valid && (m.rtl.fp_status & 0x3800)==0x3800,
          "straddling faulting x87 store modified memory or popped stack");
}

static void check_real_store_admission() {
    enum Case { MaskedOverflow, UnmaskedOverflow, InvalidSNaN, InvalidEmpty };
    for (bool wide : {false,true}) for (Case test : {MaskedOverflow,UnmaskedOverflow,InvalidSNaN,InvalidEmpty}) {
        Machine m;
        constexpr unsigned source=0x800, control=0x810, dest=0x900, untouched=0xdeadbeef;
        if (test!=InvalidEmpty) {
            m.word(source,test==InvalidSNaN ? 1 : 0);
            m.word(source+4,0x80000000);
            m.word(source+8,test==InvalidSNaN ? 0x7fff : 0x4400);
            m.bytes({0xdb,0x2d}); m.imm(source); // FLD m80, retaining the raw encoding
        }
        m.word(control,test==MaskedOverflow ? 0x037f : test==UnmaskedOverflow ? 0x0377 : 0x037e);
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
            if (test==UnmaskedOverflow) {
                // Nothing stored or popped, and the overflow alone left for the WAIT.
                check(m.rtl.pc==store+6 && (m.rtl.fp_status&0x80bf)==0x8088,
                      "unmasked real overflow did not surface at WAIT with its flag alone");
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
        check_straddling_store_promise();
        check_real_store_admission();
        check_rounding();
        check_integer_load_magnitude();
        check_frndint();
        check_integer_store_precision_mask();
        check_signed_integer_store();
        check_trig_snapshot();
        check_store_forwarding();
        check_denormal_operands();
        check_status_store();
        check_compare_and_stack();
        check_quake_mask_precision();
        check_quake_mask_overlap();
        if (argc==2) benchmark<Machine>(argv[1]);
        std::cout << "PASS PCP5 integer/x87 execution and restart\n";
        return 0;
    } catch(const std::exception& e) {
        std::cerr << "FAIL " << e.what() << '\n';
        return 1;
    }
}

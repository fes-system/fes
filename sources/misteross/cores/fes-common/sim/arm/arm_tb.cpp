// SPDX-License-Identifier: GPL-3.0-or-later
// Exercise both variants through pins alone. Instructions are injected on
// fetches. Register checks run real stores, including after exception returns.
#include "Vfes_arm.h"
#include <array>
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <random>

using u32 = uint32_t;
using u64 = uint64_t;
constexpr bool v5 = PROFILE;
static unsigned checks, steps, stalls;
static u32 last_op;

static void expect(const char *what, u32 got, u32 want) {
    ++checks;
    if (got != want) {
        std::fprintf(stderr, "op %08x at step %u: %s = %08x, expected %08x\n",
                     last_op, steps, what, got, want);
        std::exit(1);
    }
}

struct Rig {
    Vfes_arm cpu;
    std::array<u32,1024> mem{};
    std::mt19937 random{0x71a44};
    unsigned faults = 0;

    void tick(bool enable, bool ready, u32 value) {
        const bool lock = cpu.lock_next;
        cpu.ce = enable;
        cpu.ready = ready;
        cpu.rdata = value;
        cpu.eval();
        expect("lock independent of ce and ready",cpu.lock_next,lock);
        cpu.clk = 1;
        cpu.eval();
        cpu.clk = 0;
        cpu.eval();
        faults += cpu.fault;
        if (!cpu.valid || cpu.fetch || cpu.wstrb) expect("no read lock",cpu.lock_next,0);
    }

    void reset(u32 entry = 0x100) {
        cpu.irq = cpu.fiq = 0;
        cpu.reset_pc = entry;
        cpu.reset = 1;
        cpu.clk = 0;
        cpu.eval();
        expect("reset clears lock",cpu.lock_next,0);
        tick(false, false, 0);
        cpu.reset = 0;
        cpu.eval();
        expect("reset pc",cpu.pc,entry & (entry & 1 ? ~1u : ~3u));
        expect("reset T",cpu.thumb,entry & 1);
        expect("reset fetch",cpu.valid && cpu.fetch,1);
        expect("CP15 reset",cpu.cp15_control,v5 ? 0x78 : 0);
        expect("DTCM reset",cpu.cp15_dtcm,v5 ? 0x0a : 0);
        expect("ITCM reset",cpu.cp15_itcm,v5 ? 0x0c : 0);
        mem.fill(0);
        faults = 0;
    }

    // Alternate CPU pauses and memory stalls. Poison read data while the
    // request is pending, including when ready is high but ce is low.
    void wait_bus(bool lock = false, bool force_stalls = false) {
        const u32 addr = cpu.addr, data = cpu.wdata, lanes = cpu.wstrb, fetch = cpu.fetch;
        expect("aligned bus",addr & 3,0);
        expect("read lock",cpu.lock_next,lock);
        for (unsigned n = force_stalls ? 3 : random() % 4; n; --n) {
            tick(n == 1, n == 2, random());
            ++stalls;
            expect("held valid",cpu.valid,1);
            expect("held fetch",cpu.fetch,fetch);
            expect("held lock",cpu.lock_next,lock);
            expect("held address",cpu.addr,addr);
            expect("held lanes",cpu.wstrb,lanes);
            expect("held data",cpu.wdata,data);
        }
    }

    void issue(u32 opcode, bool allow_stalls = true) {
        ++steps;
        last_op = opcode;
        expect("instruction request",cpu.valid && cpu.fetch && !cpu.wstrb,1);
        expect("fetch address",cpu.addr,cpu.pc & ~3u);
        if (cpu.thumb) opcode = (cpu.pc & 2) ? opcode << 16 | 0xde00 : opcode | 0xde000000;
        if (allow_stalls) wait_bus();
        tick(true, true, opcode);
    }

    void step(u32 opcode, bool fault = false, unsigned swap_lanes = 0) {
        unsigned old_faults = faults;
        unsigned beats = 0;
        issue(opcode);
        for (unsigned n = 0; !cpu.fetch; ++n) {
            if (n > 40) expect("timeout",n,0);
            if (!cpu.valid) {
                if (random() & 1) tick(false,true,random());
                tick(true,false,random());
                continue;
            }
            const bool lock = swap_lanes && beats == 0;
            wait_bus(lock,swap_lanes != 0);
            ++beats;
            if (cpu.addr >= mem.size()*4) expect("bad data address",cpu.addr,0);
            u32 &data = mem[cpu.addr/4];
            u32 before = data;
            for (unsigned lane = 0; lane < 4; ++lane) {
                if (cpu.wstrb & (1u << lane)) {
                    const u32 mask = 255u << (8*lane);
                    data = (data & ~mask) | (cpu.wdata & mask);
                }
            }
            const u32 addr = cpu.addr;
            tick(true,true,before);
            if (lock) {
                expect("paired swap write",cpu.valid && !cpu.fetch,1);
                expect("swap address",cpu.addr,addr);
                expect("swap lanes",cpu.wstrb,swap_lanes);
            }
        }
        if (swap_lanes) expect("swap beats",beats,2);
        expect("undefined",faults-old_faults,fault);
        if (fault) expect("fault opcode",cpu.fault_op,opcode);
    }

    // r12 stays zero. r11 is scratch for status checks.
    void set(unsigned r, u32 value) {
        mem[0x80/4] = value;
        step(0xe59c0080 | r << 12); // LDR r,[r12,#0x80]
    }
    u32 get(unsigned r) {
        step(0xe58c0084 | r << 12); // STR r,[r12,#0x84]
        return mem[0x84/4];
    }
    u32 status() {
        step(0xe10fb000); // MRS r11,CPSR
        return get(11);
    }
};

static void alu(Rig &r) {
    r.reset();
    std::mt19937 rng{0x5591};
    // Cover each data processing operation with both input carry values,
    // checking arithmetic overflow with a wider signed sum.
    for (unsigned i = 0; i < 2048; ++i) {
        unsigned op = i % 16;
        u32 a = rng(), b = rng(), carry = (i >> 4) & 1, overflow = (i >> 5) & 1;
        if (i < 32) { a = 0x80000000; b = 0x7fffffff; }
        r.set(0,a);
        r.set(1,b);
        r.set(2,0xdeadbeef);
        r.set(3,(carry << 29) | (overflow << 28));
        r.step(0xe128f003); // MSR CPSR_f,r3
        r.step(0xe0102001 | op << 21);
        u32 value = 0;
        auto add = [&](u32 left, u32 right, unsigned cin) {
            u64 sum = u64(left)+right+cin;
            int64_t s = int64_t(int32_t(left))+int32_t(right)+cin;
            value = u32(sum);
            carry = sum >> 32;
            overflow = s > INT32_MAX || s < INT32_MIN;
        };
        switch (op) {
            case 0: case 8: value = a & b; break;
            case 1: case 9: value = a ^ b; break;
            case 2: case 10: add(a,~b,1); break;
            case 3: add(b,~a,1); break;
            case 4: case 11: add(a,b,0); break;
            case 5: add(a,b,carry); break;
            case 6: add(a,~b,carry); break;
            case 7: add(b,~a,carry); break;
            case 12: value = a | b; break;
            case 13: value = b; break;
            case 14: value = a & ~b; break;
            case 15: value = ~b; break;
        }
        expect("alu",r.get(2),op >= 8 && op <= 11 ? 0xdeadbeef : value);
        expect("NZCV",r.status() >> 28,
               (value >> 31)*8 + (value == 0)*4 + carry*2 + overflow);
    }

    // Check both carry inputs and signs against repeated one-bit shifts.
    for (u32 operand : {0x67fd0e18u,0x9802f1e7u}) {
        for (unsigned kind = 0; kind < 4; ++kind) {
            for (unsigned n = 0; n < 256; ++n) {
                u32 value = operand, c = operand >> 31;
                r.set(0,value);
                r.set(1,n | 0xab00);
                r.step(c ? 0xe1500000 : 0xe15c0000); // CMP r0,r0 or CMP r12,r0
                r.step(0xe1b02110 | (kind << 5)); // MOVS r2,r0,shift r1
                for (unsigned j = 0; j < n; ++j) {
                    c = kind == 0 ? value >> 31 : value & 1;
                    if (kind == 0) value <<= 1;
                    else if (kind == 1) value >>= 1;
                    else if (kind == 2) value = u32(int32_t(value) >> 1);
                    else value = (value >> 1) | (c << 31);
                }
                expect("barrel",r.get(2),value);
                expect("shift carry",(r.status() >> 29) & 1,c);
            }
        }
    }
    r.step(0xe1500000);
    r.step(0xe1b02060); // RRX
    expect("RRX",r.get(2),0xcc0178f3);
    r.step(0xe1b02020); // LSR #32
    expect("LSR #32",r.get(2),0);
    r.step(0xe1b02040); // ASR #32
    expect("ASR #32",r.get(2),0xffffffff);
    r.step(0xe3b02102); // MOVS r2,#0x80000000
    expect("rotated immediate",r.get(2),0x80000000);
    expect("immediate carry",r.status() >> 28,10);
}

static void shift_counts(Rig &r) {
    constexpr u32 value = 0x9802f1e7, addend = 0xc8001023;
    r.reset();
    r.set(13,17);
    r.reset(); // SVC SP still holds 17 in RAM, but its valid bit is clear.
    r.set(0,value);
    r.set(3,addend);
    r.step(0xe1b02d70); // MOVS r2,r0,ROR sp
    expect("unwritten count preserves carry",r.status() >> 28,8);
    for (unsigned n = 0; n < 256; ++n) {
        if (n) r.set(13,0xab00 | n);
        r.issue(0xe0832d70,false); // ADD r2,r3,r0,ROR sp
        r.tick(false,true,~0u);
        r.tick(true,false,0);
        expect("register rotate cadence",r.cpu.fetch,1);
        unsigned shift = n & 31;
        u32 rotated = (value >> shift) | (value << ((32-shift)&31));
        expect("register rotate and add",r.get(2),addend + rotated);
    }
    // A pending write must take precedence even for a fresh slot.
    r.set(1,7);
    r.set(2,3);
    r.step(0xe08e8291); // UMULL r8,lr,r1,r2
    r.issue(0xe0802830,false); // ADD r2,r0,r0,LSR r8
    r.tick(true,false,0);
    expect("forwarded shift count",r.get(2),value + (value >> 21));
}

// GBATEK, Mis-aligned LDRH,LDRSH. Use the same word and offsets for
// ARM and Thumb. On an odd address ARM7 rotates the unsigned result
// and sign-extends a byte for LDRSH. ARM9 aligns both reads down.
static void halfword_reads(Rig &r) {
    constexpr u32 word = 0x7f3b81a5;
    constexpr u32 half[] = {0x81a5, v5 ? 0x81a5 : 0xa5000081, 0x7f3b, v5 ? 0x7f3b : 0x3b00007f};
    constexpr u32 sign[] = {0xffff81a5, v5 ? 0xffff81a5 : 0xffffff81, 0x7f3b, v5 ? 0x7f3b : 0x7f};
    for (u32 offset=0; offset<4; ++offset) {
        r.reset(0x102); // ARM reset must discard bit 1.
        r.mem[128] = word;
        r.set(0,0x200);
        r.set(1,offset);
        r.step(0xe19020b1); // LDRH r2,[r0,r1]
        expect("ARM LDRH register",r.get(2),half[offset]);
        r.step(0xe19020f1); // LDRSH r2,[r0,r1]
        expect("ARM LDRSH register",r.get(2),sign[offset]);
        r.step(0xe1d020b0 | offset);
        expect("ARM LDRH immediate",r.get(2),half[offset]);
        r.step(0xe1d020f0 | offset);
        expect("ARM LDRSH immediate",r.get(2),sign[offset]);

        for (u32 start : {0x101u,0x103u}) {
            r.reset(start);
            r.mem[128] = word;
            r.step(0x2080); // MOVS r0,#128
            r.step(0x0080); // LSLS r0,r0,#2
            r.step(0x2100 | offset);
            r.step(0x5a42); // LDRH r2,[r0,r1]
            r.step(0x601a); // STR r2,[r3]
            r.step(0x5e42); // LDRSH r2,[r0,r1]
            r.step(0x605a); // STR r2,[r3,#4]
            expect("Thumb LDRH",r.mem[0],half[offset]);
            expect("Thumb LDRSH",r.mem[1],sign[offset]);
        }
    }
}

static void memory(Rig &r) {
    r.reset();
    r.set(0,0x200);
    r.set(1,0x80e7);
    r.mem[128] = 0x12345678;
    r.step(0xe4c01001); // STRB r1,[r0],#1
    expect("byte lanes",r.mem[128],0x123456e7);
    r.step(0xe1e010b1); // STRH r1,[r0,#1]!
    expect("halfword lanes",r.mem[128],0x80e756e7);
    expect("pre/post writeback",r.get(0),0x202);
    r.step(0xe1d020d1); // LDRSB r2,[r0,#1]
    expect("sign byte",r.get(2),0xffffff80);
    r.step(0xe1d020f0);
    expect("sign half",r.get(2),0xffff80e7);
    r.step(0xe1d030b0);
    expect("unsigned half",r.get(3),0x80e7);
    r.step(0xe5104001); // LDR r4,[r0,#-1]
    expect("rotate",r.get(4),0xe780e756);
    r.set(0,0x1fc);
    r.set(2,1);
    r.step(0xe7901102); // LDR r1,[r0,r2,LSL #2]
    expect("register offset",r.get(1),0x80e756e7);
    r.set(0,0x201);
    r.step(0xe1402091,false,2); // SWPB r2,r1,[r0]
    expect("SWPB load",r.get(2),0x56);
    expect("SWPB store",r.mem[128],0x80e7e7e7);
    r.set(0,0x200);
    r.step(0xe1002091,false,15); // SWP r2,r1,[r0]
    expect("SWP load",r.get(2),0x80e7e7e7);
    expect("SWP store",r.mem[128],0x80e756e7);

    for (unsigned mode=0; mode<4; ++mode) {
        const unsigned control = mode << 23;
        const u32 first = 128 + (mode & 1 ? 0 : -4) + (mode == 0 || mode == 3);
        r.set(0,0x200);
        for (auto k : {1,2,4,5}) r.set(k,k+10);
        r.step(0xe8200036 | control); // STMxx r0!,{r1,r2,r4,r5}
        expect("STM base",r.get(0),mode & 1 ? 0x210 : 0x1f0);
        unsigned i = first;
        for (auto k : {1,2,4,5}) expect("STM",r.mem[i++],k+10);
        r.step(0xe83001c8 | (control ^ 0x01800000)); // inverse LDMxx
        expect("LDM base",r.get(0),0x200);
        i = first;
        for (auto k : {3,6,7,8}) expect("LDM",r.get(k),r.mem[i++]);
    }
    if (v5) {
        r.set(4,0x200);
        r.set(2,0xaabbccdd);
        r.step(0xe1c420f8); // STRD
        expect("STRD first",r.mem[130],0xaabbccdd);
        expect("STRD second",r.mem[131],11);
        r.set(2,0);
        r.set(3,0);
        r.step(0xe1c420d8); // LDRD
        expect("LDRD first",r.get(2),0xaabbccdd);
        expect("LDRD second",r.get(3),11);
    }
    // Cancel a pending write with synchronous reset while CE is paused.
    r.issue(0xe5801000);
    r.tick(true,false,0);
    expect("write pending",r.cpu.wstrb,15);
    r.reset();
    r.issue(0xe1002091);
    r.tick(true,false,0);
    expect("swap read pending",r.cpu.lock_next,1);
    r.reset();
}

static void multiply(Rig &r) {
    r.reset();
    r.set(1,0xffffffff);
    r.set(2,0x80000001);
    r.set(4,7);
    r.step(0xe0234291); // MLA
    expect("MLA",r.get(3),0x80000006);
    r.step(0xe0843291); // UMULL
    expect("UMULL low",r.get(3),0x7fffffff);
    expect("UMULL high",r.get(4),0x80000000);
    r.step(0xe0e43291); // SMLAL
    expect("SMLAL low",r.get(3),0xfffffffe);
    expect("SMLAL high",r.get(4),0x80000000);
    if (!v5) return;
    r.set(1,0x00018000);
    r.set(2,0xfffd0004);
    r.set(3,9);
    r.step(0xe16f4f11);
    expect("CLZ",r.get(4),15);
    r.step(0xe1043281); // SMLABB
    expect("SMLABB",r.get(4),u32(9-4*32768));
    r.step(0xe16402c1); // SMULBT
    expect("SMULBT",r.get(4),3*32768);
    r.step(0xe12402a1); // SMULWB
    expect("SMULWB",r.get(4),6);
    r.step(0xe1243281); // SMLAWB
    expect("SMLAWB",r.get(4),15);
    r.step(0xe14432e1); // SMLALTT
    expect("SMLALTT low",r.get(3),6);
    expect("SMLALTT high",r.get(4),15);
    r.set(1,0x7fffffff);
    r.set(2,1);
    r.step(0xe1024051);
    expect("QADD saturation",r.get(4),0x7fffffff);
    r.step(0xe1624051);
    expect("QDSUB",r.get(4),0x7ffffffd);
    expect("sticky Q",r.status() & 0x08000000,0x08000000);
}

// A multiply has a dedicated accumulation clock. Ready, input data and
// interrupt requests cannot cause a transfer or change the latched operands.
static void finish_multiply(Rig &r) {
    expect("idle accumulate",r.cpu.valid,0);
    r.tick(false,true,0xffffffff);
    expect("paused accumulate",r.cpu.valid,0);
    r.tick(true,true,0xdeadbeef);
    expect("fetch after multiply",r.cpu.valid && r.cpu.fetch,1);
}

static void multiply_control(Rig &r) {
    r.reset();
    r.set(1,0xffffffff);
    r.set(2,0xffffffff);
    r.issue(0xe0943291); // UMULLS r3,r4,r1,r2
    r.tick(true,false,0);
    expect("reset during multiply",r.cpu.valid,0);
    r.reset();
    expect("cancelled high",r.get(4),0);
    expect("cancelled low",r.get(3),0);
    expect("cancelled flags",r.status() >> 30,0);
    r.issue(0x00130291); // MULEQS r3,r1,r2 with Z clear
    r.tick(true,false,0);
    expect("failed predicate skips accumulate",r.cpu.fetch,1);
    expect("no flag update",r.status() >> 30,0);
    r.set(1,0x80000000);
    r.set(2,2);
    r.issue(0xe0943291); // UMULLS r3,r4,r1,r2
    r.tick(true,false,0);
    finish_multiply(r);
    expect("64-bit nonzero",r.status() >> 30,0);
    r.issue(0xe0130291); // MULS r3,r1,r2
    r.tick(true,false,0);
    finish_multiply(r);
    expect("32-bit zero",r.status() >> 30,1);
}

// A two-register result must not add an idle cycle ahead of FETCH. Exercise
// the very first fetch edge, including when exception entry also writes LR.
static void paired_writes(Rig &r) {
    constexpr u32 umull = 0xe08e8291;   // UMULL r8,lr,r1,r2
    constexpr u32 smlaltt = 0xe14e82e1; // SMLALTT r8,lr,r1,r2
    constexpr u32 ldm = 0xe8bd4100;     // LDMIA sp!,{r8,lr}
    constexpr u32 a = 0x80000003, b = 0x00010005;
    constexpr u64 product = u64(a)*b;
    enum Next { Consume, Multiply, Store, Irq, StalledIrq, Fiq, StalledFiq, Reset };
    for (u32 op : {umull,smlaltt,ldm}) {
        if (op == smlaltt && !v5) continue;
        // SMLALTT adds -32768 to 7:1, borrowing from the high half.
        const u32 r8 = op == ldm ? 0x11223344 : op == umull ? u32(product) : 0xffff8001;
        const u32 lr = op == ldm ? 0x55667788 : op == umull ? u32(product >> 32) : 6;
        const u32 sp = op == ldm ? 0x208 : 0x200;
        for (Next next : {Consume,Multiply,Store,Irq,StalledIrq,Fiq,StalledFiq,Reset}) {
            r.reset();
            r.step(0xe321f01f); // SYS with interrupts enabled
            r.set(1,a);
            r.set(2,b);
            r.set(8,1);
            r.set(13,0x200);
            r.set(14,7);
            const u32 resume = r.cpu.pc + 4;
            r.issue(op);
            r.tick(true,false,0); // EXEC
            if (op == ldm) {
                for (u32 address : {0x200,0x204}) {
                    expect("LDM read",r.cpu.valid && !r.cpu.fetch && !r.cpu.wstrb,1);
                    expect("LDM address",r.cpu.addr,address);
                    r.tick(true,true,address == 0x200 ? r8 : lr);
                }
            } else {
                r.cpu.irq = next == Irq || next == StalledIrq;
                r.cpu.fiq = next == Fiq || next == StalledFiq;
                finish_multiply(r);
            }
            expect("immediate fetch",r.cpu.valid && r.cpu.fetch,1);
            expect("successor",r.cpu.addr,resume);
            if (next == Reset) {
                r.reset(); // No intervening clock, even with CE paused.
                expect("cleared SVC SP",r.get(13),0);
                expect("cleared SVC LR",r.get(14),0);
                r.step(0xe321f01f);
                expect("cleared r8",r.get(8),0);
                expect("cleared SP",r.get(13),0);
                expect("cleared LR",r.get(14),0);
                continue;
            }
            if (next == Consume) {
                // SUB r5,sp,lr consumes the base and final load together.
                // SUB r5,r8,lr consumes both halves of the product.
                r.issue(op == ldm ? 0xe04d500e : 0xe048500e,false);
                r.tick(true,false,0);
                expect("immediate consumer",r.get(5),(op == ldm ? sp : r8) - lr);
            } else if (next == Multiply) {
                // Both Rm and Rs consume the write committing on this edge.
                const u32 src = op == ldm ? sp : r8;
                r.issue(op == ldm ? 0xe0050d9d : 0xe0050898,false);
                r.tick(false,true,0xffffffff); // hold EXEC with poisoned data
                r.tick(true,false,0);
                finish_multiply(r);
                expect("forwarded multiply operands",r.get(5),src * src);
            } else if (next == Store) {
                // STR sp,[r0] or STR r8,[r0] reads the deferred value on Rd.
                r.issue(op == ldm ? 0xe580d000 : 0xe5808000,false);
                r.tick(true,false,0);
                expect("forwarded store",r.cpu.wstrb,15);
                expect("forwarded store value",r.cpu.wdata,op == ldm ? sp : r8);
                r.wait_bus(false,true);
                r.tick(true,true,0);
            } else {
                const bool fiq = next == Fiq || next == StalledFiq;
                r.cpu.fiq = fiq;
                r.cpu.irq = !fiq;
                if (next == StalledIrq || next == StalledFiq) r.wait_bus(false,true);
                r.issue(0xe3a050ff,false); // MOV r5,#255 must be discarded
                r.cpu.irq = r.cpu.fiq = 0;
                expect("vector fetch",r.cpu.valid && r.cpu.fetch,1);
                expect("vector",r.cpu.pc,fiq ? 28 : 24);
                r.issue(0xe1a0600e,false); // MOV r6,lr at the vector
                r.tick(true,false,0);
                expect("exception LR",r.get(6),resume+4);
                expect("exception SP",r.get(13),0);
                expect("exception r8",r.get(8),fiq ? 0 : r8);
                r.step(0xe25ef004); // SUBS pc,lr,#4
                expect("resume",r.cpu.pc,resume);
                expect("discarded fetch",r.get(5),0);
            }
            expect("SYS r8",r.get(8),r8);
            expect("SYS SP",r.get(13),sp);
            expect("SYS LR",r.get(14),lr);
        }
    }
}

static void thumb(Rig &r) {
    r.reset();
    r.set(0,0x301);
    r.set(6,0x200);
    r.set(13,0x400);
    r.set(14,0x109);
    r.step(0xe12fff10); // BX r0
    expect("Thumb entry",r.cpu.pc,0x300);
    expect("Thumb state",r.cpu.thumb,1);
    for (auto op : {0x202a,0x2103,0x00c9,0x180a,0x434a,0xb507}) r.step(op);
    expect("push r0",r.mem[252],42);
    expect("push r1",r.mem[253],24);
    expect("push r2",r.mem[254],66*24);
    expect("push lr",r.mem[255],0x109);
    r.step(0xbd38); // POP {r3,r4,r5,pc}
    expect("pop pc",r.cpu.pc,0x108);
    r.step(0x46a8); // MOV r8,r5
    r.step(0x80bd);
    r.step(0x88bc);
    r.step(0x603c);
    expect("Thumb halfword",r.mem[0],66*24);
    for (auto op : {0xb082,0xaa01,0x9201,0x9901,0xb002,0x6039}) r.step(op);
    expect("SP-relative",r.mem[0],0x3fc);
    u32 adr = r.cpu.pc;
    r.step(0xa402); // ADD r4,pc,#8
    r.step(0x603c);
    expect("aligned PC",r.mem[0],(adr & ~3u) + 12);
    r.step(0x2404);
    r.mem[1] = 0xfedc80ff;
    for (auto op : {0x573d,0x5b3d,0x5f3d}) {
        r.step(op);
        r.step(0x603d);
        expect("Thumb register load",r.mem[0],
               op == 0x573d ? 0xffffffff : op == 0x5b3d ? 0x80ff : 0xffff80ff);
    }
    r.step(0x2800); // CMP r0,#0
    u32 before = r.cpu.pc;
    r.step(0xd002); // BEQ
    expect("untaken B",r.cpu.pc,before+2);
    r.step(0xd1fd); // BNE
    expect("taken B",r.cpu.pc,before);
    r.step(0xf000);
    r.step(0xf804);
    expect("BL",r.cpu.pc,before+12);
    r.step(0x4770);
    expect("BX lr",r.cpu.pc,before+4);
    r.step(0x4730);
    expect("ARM state",r.cpu.thumb,0);
    expect("BX r6",r.cpu.pc,0x200);
    expect("high MOV",r.get(8),66*24);
    if (v5) {
        before = r.cpu.pc;
        r.step(0xfb000000); // BLX pc+10
        expect("BLX immediate",r.cpu.pc,before+10);
        expect("BLX T",r.cpu.thumb,1);
        r.step(0x47b0); // BLX r6
        expect("BLX return",r.get(14),before+13);
    }
    r.reset(0x103);
    r.mem[0x108/4] = 0x55aa;
    r.step(0x4801); // unaligned Thumb PC, aligned PC-relative literal
    r.step(0x6038);
    expect("Thumb literal",r.mem[0],0x55aa);
}

static void load_pc(Rig &r) {
    for (bool legacy : {false,true}) {
        if (!v5 && !legacy) continue;
        r.reset();
        if (v5) {
            r.set(0,legacy ? 0x8000 : 0);
            r.step(0xee010f10); // MCR p15,0,r0,c1,c0,0
            r.step(0xee111f10);
            expect("control fixed ones",r.get(1),legacy ? 0x8078 : 0x78);
        }
        r.set(2,0x301);
        r.set(13,0x200);
        r.mem[128] = 0x301;
        r.mem[129] = 0x400;
        r.step(0xe49df004); // LDR pc,[sp],#4
        expect("LDR pc target",r.cpu.pc,0x300);
        expect("LDR pc T",r.cpu.thumb,!legacy);
        if (legacy) r.step(0xe12fff12); // BX r2 still selects Thumb
        r.step(0xbd00); // POP {pc}
        expect("POP pc target",r.cpu.pc,0x400);
        expect("POP pc T",r.cpu.thumb,legacy);
    }
}

static void exceptions(Rig &r) {
    r.reset();
    r.step(0xe321f01f); // MSR CPSR_c,#SYS, enable IRQ and FIQ
    r.set(8,0x8888);
    r.set(13,0x444);
    r.set(14,0xeee);
    r.set(0,0x200);
    u32 interrupted = r.cpu.pc;
    r.cpu.irq = r.cpu.fiq = 1;
    r.step(0xe3a08007); // discarded by FIQ
    r.cpu.irq = r.cpu.fiq = 0;
    expect("FIQ priority",r.cpu.pc,28);
    expect("FIQ mode",r.status(),0xd1);
    expect("FIQ r8",r.get(8),0);
    expect("FIQ lr",r.get(14),interrupted+4);
    r.step(0xe8c06100); // STMIA r0,{r8,sp,lr}^
    expect("user r8",r.mem[128],0x8888);
    expect("user SP",r.mem[129],0x444);
    expect("user LR",r.mem[130],0xeee);
    r.step(0xe25ef004); // SUBS pc,lr,#4
    expect("FIQ return",r.cpu.pc,interrupted);
    expect("FIQ restore",r.status(),0x1f);
    r.set(2,0x203);
    r.step(0xe12fff12);
    r.cpu.irq = 1;
    r.step(0x2001);
    r.cpu.irq = 0;
    expect("IRQ vector",r.cpu.pc,24);
    expect("IRQ mode",r.status(),0x92);
    expect("IRQ LR",r.get(14),0x206);
    r.set(13,0x300);
    r.mem[192] = 0x4321;
    r.mem[193] = 0x202;
    r.step(0xe8fd8002); // LDMIA sp!,{r1,pc}^
    expect("IRQ PC",r.cpu.pc,0x202);
    expect("IRQ state restored",r.cpu.thumb,1);
    r.step(0xdf13); // Thumb SWI
    expect("SVC vector",r.cpu.pc,8);
    expect("SVC mode",r.status(),0x93);
    expect("SVC LR",r.get(14),0x204);
    r.step(0xe14f3000); // MRS r3,SPSR
    expect("SPSR_svc",r.get(3),0x3f);
    r.step(0xe1b0f00e); // MOVS pc,lr
    expect("SVC return",r.cpu.pc,0x204);
    expect("SVC T",r.cpu.thumb,1);
    r.step(0x4738); // BX r7, now at 0 in ARM state
    expect("IRQ loaded r1",r.get(1),0x4321);
    expect("restored sp",r.get(13),0x444);
    r.step(0xe321f010); // user mode
    r.step(0xe321f0d3); // unprivileged mode change ignored
    expect("USR mode",r.status(),0x10);
    u32 resume = r.cpu.pc + 4;
    r.step(0xe7f000f0,true); // UDF
    expect("undefined vector",r.cpu.pc,4);
    expect("undefined mode",r.status(),0x9b);
    expect("undefined LR",r.get(14),resume);
    r.step(0xe36ff01f); // MSR SPSR_fsxc,#SYS
    r.step(0xe1b0f00e);
    expect("write SPSR",r.status(),0x1f);
}

static void region_registers(Rig &r) {
    r.reset();
    if (!v5) {
        r.step(0xee050f50,true); // MCR p15,0,r0,c5,c0,2
        r.step(0xee151f10,true); // MRC p15,0,r1,c5,c0,0
        return;
    }
    auto write = [&](unsigned crn, unsigned op2, u32 value, unsigned crm = 0) {
        r.set(0,value);
        r.step(0xee000f10 | (crn << 16) | (op2 << 5) | crm);
    };
    auto read = [&](unsigned crn, unsigned op2, unsigned crm = 0) {
        r.step(0xee101f10 | (crn << 16) | (op2 << 5) | crm);
        return r.get(1);
    };
    // Two encodings of the same eight fields per side. Exercise every
    // standard value in every position and both extended read-only values.
    for (unsigned side : {0,1}) {
        const unsigned ext = side+2;
        write(5,ext^1,0x56102356);
        for (unsigned n = 0; n < 8; ++n) {
            for (u32 permission : {5u,6u,0u,1u,2u,3u}) {
                const u32 wide = permission << (4*n);
                const u32 narrow = (permission & 3) << (2*n);
                write(5,ext,wide);
                expect("extended permission",read(5,ext),wide);
                expect("standard permission view",read(5,side),narrow);
                write(5,side,0xffff0000 | narrow);
                expect("standard permission",read(5,side),narrow);
                expect("standard clears extension",read(5,ext),(permission & 3) << (4*n));
                expect("other access permissions",read(5,ext^1),0x56102356);
            }
        }
        write(5,ext,0x56565656);
        write(5,side,0xe4e4);
        expect("replace all eight permissions",read(5,ext),0x32103210);
    }

    write(2,0,0xffffff96);
    write(2,1,0xffffff69);
    write(3,0,0xffffffc3);
    for (unsigned n = 0; n < 8; ++n)
        write(6,0,0x02000fd7 | (n << 12),n); // 4 KiB regions, reserved bits set
    expect("data cacheable",read(2,0),0x96);
    expect("instruction cacheable",read(2,1),0x69);
    expect("bufferable",read(3,0),0xc3);
    for (unsigned n = 0; n < 8; ++n)
        expect("region descriptor",read(6,0,n),0x02000017 | (n << 12));
    r.reset();
    for (unsigned n = 0; n < 8; ++n)
        expect("region disabled at reset",read(6,0,n) & 1,0);
}

static void control(Rig &r) {
    r.reset();
    if (!v5) {
        r.step(0xee100f10,true); // no CP15 on v4
        expect("CP15 vector",r.cpu.pc,4);
        r.set(0,0x027c000a);
        r.step(0xee090f11,true); // MCR p15,0,r0,c9,c1,0
        r.step(0xee191f30,true); // MRC p15,0,r1,c9,c0,1
        expect("v4 has no TCM",r.cpu.cp15_dtcm | r.cpu.cp15_itcm,0);
        return;
    }
    r.step(0xee100f10);
    expect("CPU ID",r.get(0),0x41059461);
    r.step(0xee100f50); // MRC p15,0,r0,c0,c0,2
    expect("physical TCM sizes",r.get(0),0x00140180);
    auto read9 = [&](unsigned cm, unsigned op2) {
        r.step(0xee191f10 | (op2 << 5) | cm); // MRC p15,0,r1,c9,cm,op2
        return r.get(1);
    };
    auto write9 = [&](unsigned cm, unsigned op2, u32 value) {
        r.set(0,value);
        r.step(0xee090f10 | (op2 << 5) | cm); // MCR p15,0,r0,c9,cm,op2
    };
    expect("DTCM reset readback",read9(1,0),0x0a);
    expect("ITCM reset readback",read9(1,1),0x0c);
    // Exercise independent load/segment fields and reserved bit masks.
    write9(0,0,0xfffffffd);
    write9(0,1,0x7ffffffe);
    expect("data lockdown",read9(0,0),0x80000001);
    expect("instruction lockdown",read9(0,1),2);
    write9(0,0,1);
    write9(0,1,0x80000003);
    write9(1,0,0x027c0fcb);
    write9(1,1,0xffffffe1);
    expect("DTCM",r.cpu.cp15_dtcm,0x027c000a);
    expect("ITCM",r.cpu.cp15_itcm,0x20);
    expect("DTCM readback",read9(1,0),0x027c000a);
    expect("ITCM readback",read9(1,1),0x20);
    expect("data segment retained",read9(0,0),1);
    expect("instruction load retained",read9(0,1),0x80000003);
    r.set(0,0xffffff7f);
    r.step(0xe128f000); // MSR CPSR_f,r0 sets NZCV and Q
    r.step(0xee010f10); // probe c1, keep little-endian
    r.step(0xee11ff10); // MRC p15,0,APSR_nzcv,c1,c0,0
    expect("control fixed zeros in NZCV",r.status(),0x080000d3);
    r.step(0xee111f10);
    expect("control writable fields",r.get(1),0x000ff07d);
    // Probe each input independently, including the endian control
    // latch. Only inspect the CP15 output before resetting the core.
    for (unsigned bit=0; bit<32; ++bit) {
        r.set(0,1u << bit);
        r.step(0xee010f10);
        bool writable = bit == 0 || bit == 2 || bit == 7 || (bit >= 12 && bit <= 19);
        expect("control single bit",r.cpu.cp15_control,0x78 | (writable ? 1u << bit : 0));
        r.reset();
        expect("control reset",r.cpu.cp15_control,0x78);
    }
    r.set(0,0x52078);
    r.step(0xee010f10); // enable TCM and high vectors
    expect("control",r.cpu.cp15_control,0x52078);
    r.step(0xee111f10);
    expect("control readback",r.get(1),0x52078);
    for (u32 wait : {0xee070f90,0xee0f0f58}) { // c7,c0,4 or c15,c8,2
        r.issue(wait);
        for (unsigned i=0; i<10; ++i) {
            r.tick(true,true,0);
            expect("WFI",r.cpu.valid,0);
        }
        r.cpu.irq = 1;
        r.tick(true,true,0);
        r.cpu.irq = 0;
        expect("wake",r.cpu.fetch,1);
    }
    r.step(0xef000015); // SWI
    expect("high vectors",r.cpu.pc,0xffff0008);
    r.step(0xe1200070); // BKPT
    expect("prefetch abort",r.cpu.pc,0xffff000c);
    r.reset();
    expect("reset data lockdown",read9(0,0),0);
    expect("reset instruction lockdown",read9(0,1),0);
}

// The architectural PC belongs to this fetch, even across a carry,
// a paused EXEC, a redirect or a reset that discards the instruction.
static void pc_operands(Rig &r) {
    for (u32 entry : {0x100u,0xfff8u,0x7ffffffcu,0xfffffff8u,0xfffffffcu}) {
        r.reset(entry);
        r.issue(0xe1a0200f); // MOV r2,pc
        r.tick(false,true,~0u);
        r.tick(true,false,0);
        expect("R15",r.get(2),entry+8);
        r.set(1,3);
        u32 pc = r.cpu.pc;
        r.step(0xe08f211f); // ADD r2,pc,pc,LSL r1
        expect("shifted R15",r.get(2),(pc+12)+((pc+12)<<3));
        pc = r.cpu.pc;
        r.step(0xe58cf000); // STR pc,[r12]
        expect("store R15",r.mem[0],pc+12);
        pc = r.cpu.pc;
        r.step(0xe88c8004); // STMIA r12,{r2,pc}
        expect("multiple R15",r.mem[1],pc+12);
        r.issue(0xe1a0200f);
        r.reset(entry|3);
        r.step(0x4678); // MOV r0,pc
        r.step(0x6008); // STR r0,[r1]
        expect("Thumb high-half R15",r.mem[0],entry+6);
    }
}

int main() {
    Rig rig;
    alu(rig);
    shift_counts(rig);
    memory(rig);
    multiply(rig);
    multiply_control(rig);
    thumb(rig);
    exceptions(rig);
    control(rig);
    region_registers(rig);
    load_pc(rig);
    paired_writes(rig);
    pc_operands(rig);
    halfword_reads(rig);
    std::printf("ARMv%d: %u instructions, %u wait cycles, %u checks passed\n",
                v5 ? 5 : 4, steps, stalls, checks);
}

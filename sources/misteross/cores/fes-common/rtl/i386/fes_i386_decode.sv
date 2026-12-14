// SPDX-License-Identifier: MIT
// DC: the x86 instruction Q aligned (fes_i386_pkg::fetched_t) to one uop
// (docs/i386-cpu-design.md, "Decode and microcode"). Phase 1 decodes the
// one-uop forms:
//   ALU group 1, INC, DEC, NEG, NOT, TEST, MOV (including to and from a
//   segment register in real mode), LEA, shifts and rotates, SHLD and SHRD,
//   SETcc, MOVZX and MOVSX, CBW/CWDE, CWD/CDQ, SAHF, LAHF, the flag set and
//   clear instructions, NOP, HLT, and the near JMP, Jcc, LOOP, LOOPE, LOOPNE
//   and JCXZ; PUSH and POP of a register, an immediate or a segment register,
//   RET and RET imm16, LEAVE, JMP r/m and CALL rel; XCHG, MOV to and from
//   a direct offset, XLAT and SALC; PUSH, POP and CALL of r/m; MUL, IMUL
//   (all three forms), DIV, IDIV, AAM and AAD; IN and OUT; BT, BTS, BTR and
//   BTC by an immediate, BSF and BSR; DAA, DAS, AAA and AAS; the first uops
//   of MOVS, CMPS, STOS, LODS, SCAS, INS, OUTS and ENTER, of BT, BTS, BTR and
//   BTC by a register with a memory operand (fes_i386_seq builds the rest),
//   and of the microcode routines (PUSHA, POPA, INT, INTO, IRET and BOUND);
//   CLTS and WAIT; MOV to and from CR0, CR2 and CR3, SMSW, LMSW, LGDT,
//   SGDT, LIDT and SIDT (the writes and the tables' second halves in
//   microcode); the ESC instructions (D8h-DFh) of a 386 with an empty 387
//   socket (below);
// with a ModRM memory operand where they take one.
// In protected mode (pe), a segment load (MOV Sreg, POP Sreg, LES and its
// kin), a far JMP or CALL, RETF and IRET start microcode that reads the
// descriptor: their first uop puts the selector in T0 (POP Sreg's ESP
// unmoved), or the offset in T1. INT n and INT3 start the delivery through
// the IDT, their first uop reading the gate's low dword into T1, and INTO's
// JNO falls into it. LLDT, LTR, LAR, LSL, VERR and VERW put their selector
// in T0 for their routines, ARPL its source in T2; SLDT and STR are moves of
// LDTR's and TR's selectors. These group 6 forms, LAR, LSL and ARPL raise #UD
// in real mode, as the 386's do. In V86 mode (vm) segment loads, far JMP
// and CALL, RETF and IRET take the real-mode forms (IRET the V86 routine),
// and the group 6 forms, LAR, LSL and ARPL raise #UD; INT n, INT3, INTO and
// exceptions go through the IDT (the V86 delivery's routine). Below IOPL
// 3, PUSHF, POPF, INT n, IRET and a LOCK prefix raise #GP(0) before any
// operand (CLI and STI by their CPL check, CPL 3), as the 386's microcode
// tests IOPL before its stack access.
// IN, OUT, INS and OUTS always take the TSS's I/O permission bitmap there,
// as INS and OUTS do at a CPL above IOPL. The memory operand is a
// load (src2, or src1 for CMP and TEST), a store, or both in one uop
// (read-modify-write), and replaces the register it stands for: no GPR is
// read or written for it. Its segment is the override, else SS for a BP-,
// EBP- or ESP-based address (stack, fes_i386_amode), else DS. A stack
// operation's memory operand is at SS:ESP (or SS:EBP for LEAVE), which D
// sets up; it also writes ESP (stk says how). CALL rel is two uops: the
// push of the next EIP, then JMP rel, which D builds from the push's
// otherwise unused imm (the displacement).
// WAIT raises #NM when CR0.MP and CR0.TS are both set (wait_nm), after
// every check above, and an ESC instruction when CR0.EM or CR0.TS is set
// (esc_nm). Otherwise, with no 387 (docs/i386-cpu-design.md, FPU):
//   FNSTSW m16 and FNSTCW store FFFFh, and FNSTSW AX moves FFFFh into AX;
//   FNSTENV and FNSAVE store all ones at the operand, then the ROM the rest
//   of the 387's layout; FLDENV and FRSTOR load the operand's first field,
//   then the ROM the rest, and FLDCW its word, all discarded;
//   the other forms that read memory (FLD, FILD, FBLD, arithmetic with a
//   memory operand) load their operand and discard it: a dword or a word
//   in one uop; an 8- or 10-byte operand from its highest part down, the
//   ROM loading the rest;
//   the other memory forms (FST, FSTP, FIST, FISTP, FBSTP, the reserved
//   ones) access nothing: the operand's offset goes to AG, as LEA's does,
//   for the data pointer;
//   the register forms do nothing.
// Each form's last uop writes the x87 instruction pointer, and a memory
// form's the data pointer too, as it retires (uop_t x87p), but for FNINIT,
// FNCLEX, FENI, FDISI and FSETPM, FNSTSW, FNSTCW, FLDCW, FNSTENV, FLDENV,
// FNSAVE and FRSTOR, the 387's control forms.
// Encodings the i386 rejects raise #UD in every mode and at every CPL, as
// the 386's decoder sends them to its #UD entry (#1701; reenigne/
// x86_microcode 80386 decoder23.txt): LOCK on anything but a read-modify-
// write of ADD, OR, ADC, SBB, AND, SUB, XOR, NOT, NEG, INC, DEC, BTS, BTR or
// BTC; MOV to CS or to segment register 6 or 7; LEA, LES, LDS, LSS, LFS,
// LGS, BOUND, far CALL and JMP r/m and SGDT to LIDT with a register
// operand; C6h/C7h and 8Fh with reg != 0; FEh /2-/7, FFh /7, 0F 00 /6 and
// /7, 0F 01 /5 and /7, 0F BA /0-/3; MOV to or from CR1, CR4-CR7 and TR0-
// TR3; and every 0Fh opcode the 386 does not define, XBTS and IBTS (0F A6,
// 0F A7) included, which only the B-step 386 ran.
// The 386's undocumented instructions (#1730): ICEBP (F1h), INT 1 as an
// exception's delivery; UMOV (0F 10-0F 13), MOV; MOV to and from TR4-TR7
// (0F 24, 0F 26), registers that keep what is written.
// An instruction over 15 bytes raises #GP(0). LOADALL (0F 07), the one
// instruction of the 386 that this build does not run, decodes as
// FAULT_UNIMPLEMENTED. An instruction that runs past CS's limit raises
// #GP(0) ahead of all of these, but D applies that, since only D knows the
// instruction's EIP (fes_i386_cpu, cs_gp).
//
// src1 is always the destination's register: a byte or word result merges
// into its old value. A LOOP or JCXZ counts in CX or ECX by address size, which
// is the uop's size; its target is truncated by operand size (opsize32).
module fes_i386_decode #(
    parameter bit I486 = 1'b0  // the i486 identity (fes_i386_cpu): its instructions decode
) (
    input  fes_i386_pkg::fetched_t q,
    input  logic                   code32,      // CS.D
    input  logic                   stack,       // the address is BP-, EBP- or ESP-based (fes_i386_amode)
    input  logic                   wait_nm,     // CR0.MP and CR0.TS are both set: WAIT raises #NM
    input  logic                   esc_nm,      // CR0.EM or CR0.TS is set: an ESC instruction raises #NM
    input  logic                   x87,         // a 387 is fitted (the i386dx+387 identity)
    input  logic                   pe,          // CR0.PE: protected mode
    input  logic                   vm,          // EFLAGS.VM: V86 mode (with pe)
    input  logic [1:0]             cpl,         // the CPL (0 in real mode)
    input  logic [1:0]             iopl,        // EFLAGS.IOPL
    input  logic                   nt,          // EFLAGS.NT as it stands (IRET's form; D checks it, ntchk)
    input  logic                   dr_gd,       // DR7.GD: a MOV to or from DRn raises #DB
    output fes_i386_pkg::uop_t     uop,
    output logic                   x87_insn,    // the instruction goes to the x87 unit: an ESC, or WAIT
    output logic                   x87_wait,    // ... and it is WAIT (9Bh), which only waits for BUSY#
    output logic [2:0]             x87_fmt,     // an ESC memory form's operand format (fes_i386_pkg X87F_*)
    output logic [10:0]            x87_op,      // ... its 387 opcode: the ESC's low three bits and the ModRM byte
    output logic [5:0]             x87_part,    // ... and the operand chunk or environment field its uop moves
    output logic                   opsize32,
    output logic                   lea,         // address operands go to AG
    output logic                   lea_early,   // ... and the offset is the whole result (32-bit LEA)
    output logic [31:0]            lea_disp,    // zero-extended from 16 bits when !addr32
    output logic                   branch,      // AG computes the target from EIP + length + imm
    output logic                   consumes,    // the result depends on the old flags
    output logic                   reads_seg,   // b is the selector of segment seg_index
    output logic [2:0]             seg_index,
    output logic                   stop,        // nothing after this uop can retire: HLT or a fault
    output logic [2:0]             stk,         // a stack operation (fes_i386_pkg STK_*)
    output logic                   push_eip,    // src2 is the next instruction's EIP
    output logic                   cs_base,     // src1 is CS's base (EX adds the target)
    output logic [4:0]             seq,         // a fixed uop sequence (fes_i386_pkg SEQ_*, fes_i386_seq)
    output logic                   sel_part,    // the uop reads a far pointer's selector
    output logic                   far_jmp,     // a far jump by far_sel:imm
    output logic                   far_chk,     // ... whose offset (imm) D checks against CS's limit
    output logic [15:0]            far_sel,
    output logic [5:0]             wseg,        // the segment registers the uop writes, one-hot
    output logic [8:0]             upc,         // SEQ_UCODE: the ROM address of the routine's second uop
    output logic                   direct,      // the memory operand has no base or index: a moffs, the vector's entry
    output logic                   xlat,        // ... is XLAT's [BX + AL]
    output logic [2:0]             m_seg,       // the ModRM operand's segment, apart from a stack uop's SS
    output logic [3:0]             slot,        // STK_PEEK: the stack slot, -8 to 7, from ESP
    output logic [2:0]             str_op,      // SEQ_STRING: the instruction (fes_i386_pkg str_e)
    output logic [1:0]             str_rep,     // ... its REP prefix (rep_e)
    output logic [4:0]             ecnt,        // SEQ_ENTER: the nesting level, mod 32
    output logic                   b_sys,       // src2's value is the system register sys_idx names
    output logic [4:0]             sys_idx,     // ... a fes_i386_pkg sys_rd_e
    output logic [6:0]             moff         // the memory operand is this many bytes past the ModRM operand's
);
    typedef fes_i386_pkg::uop_t uop_t;

    logic [10:0][7:0] by;
    logic [14:0][7:0] byx;  // by, then zeros, so an immediate's select stays in range
    logic [7:0]       b0, op2, modrm;
    logic [1:0]       mode;
    logic [2:0]       reg_f, rm;
    logic             two, addr32, reg_form;
    logic [1:0]       osz;  // a size_e: SIZE_16 or SIZE_32

    assign by = q.bytes;
    assign byx = {32'b0, by};
    assign b0 = by[0];
    assign two = b0 == 8'h0f;
    assign op2 = by[1];
    // UMOV (0F 10-13) is MOV (88h-8Bh) outside the 386's ICE mode: its
    // decoder sends both to the same entries (reenigne/x86_microcode 80386
    // decoder23.txt "UMOV rm,r", "UMOV r,rm"; decode2.txt 28-2F), and FES
    // has no ICE. The one-byte table decodes it by b0m.
    logic       umov;
    logic [7:0] b0m;
    assign umov = two && op2[7:2] == 6'b000100;
    assign b0m = umov ? {6'b100010, op2[1:0]} : b0;
    assign modrm = two ? by[2] : by[1];
    assign mode = modrm[7:6];
    assign reg_f = modrm[5:3];
    assign rm = modrm[2:0];
    assign reg_form = mode == 2'b11;
    logic osz32;  // the operand size as the prefixes set it
    assign osz32 = code32 ^ q.prefixes.opsize;
    // INT3, INT n, INTO and ICEBP push 16-bit slots in real mode, whatever
    // the operand size: D's stack steps follow opsize32. CLTS's jump to the
    // next instruction is not cut to 16 bits, so one that ends at FFFFh
    // leaves EIP 10000h as any other instruction does.
    assign opsize32 = osz32 && !(!two && (b0 >= 8'hcc && b0 <= 8'hce || b0 == 8'hf1)) || two && op2 == 8'h06;
    assign addr32 = code32 ^ q.prefixes.adsize;
    assign osz = osz32 ? 2'd2 : 2'd1;

    // A flag consumer: ADC, SBB, Jcc, SETcc, RCL, RCR, LAHF, CMC, LOOPE,
    // LOOPNE, PUSHF, INTO, SALC, DAA, DAS, AAA, AAS. Straight from the opcode and ModRM bytes, not through the
    // decode below, because D's issue waits on it (fes_i386_cpu); a superset
    // here would hold instructions needlessly, which the lockstep's gap check
    // catches. by[1][5:4] == 01 is ModRM reg 2 or 3.
    assign consumes = (b0[7:6] == 2'b00 && b0[2:1] != 2'b11 && b0[5:4] == 2'b01)  // ADC, SBB r/m and acc
                   || (b0[7:2] == 6'b100000 && by[1][5:4] == 2'b01)               // ADC, SBB r/m, imm
                   || ((b0[7:1] == 7'b1100000 || b0[7:2] == 6'b110100) && by[1][5:4] == 2'b01)  // RCL, RCR
                   || b0[7:4] == 4'h7                                             // Jcc rel8
                   || (two && op2[7:5] == 3'b100)                                 // Jcc rel16/32, SETcc
                   || b0 == 8'h9f || b0 == 8'hf5 || b0[7:1] == 7'b1110000         // LAHF, CMC, LOOPNE, LOOPE
                   || b0 == 8'h9c || b0 == 8'hce || b0 == 8'hd6                   // PUSHF, INTO, SALC
                   || (b0[7:5] == 3'b001 && b0[2:0] == 3'b111);                   // DAA, DAS, AAA, AAS

    // Protected mode, not V86 mode (pm): the forms that read descriptors.
    logic pm;
    assign pm = pe && !vm;
    // IN and OUT at a CPL above IOPL, or in V86 mode, take the TSS's I/O
    // permission bitmap's check (see Faults below), and so do INS and OUTS
    // (io_str), whose string starts after it.
    logic io_chk, io_bm, io_str;
    assign io_bm = pe && (cpl > iopl || vm);
    assign io_chk = io_bm && !two && (b0[7:2] == 6'b111001 || b0[7:2] == 6'b111011);
    assign io_str = io_bm && !two && b0[7:2] == 6'b011011;

    // Where the displacement is: after the ModRM and, in 32-bit addressing
    // with r/m 100b, a SIB byte.
    logic       sib_form;
    logic [2:0] mpos, dpos, dlen;  // ModRM and displacement positions, displacement bytes
    assign sib_form = addr32 && !reg_form && rm == 3'd4;
    assign mpos = two ? 3'd2 : 3'd1;
    assign dpos = mpos + 3'd1 + 3'(sib_form);
    always_comb begin
        if (reg_form) dlen = 3'd0;
        else if (mode == 2'b01) dlen = 3'd1;
        else if (!addr32) dlen = mode == 2'b10 || rm == 3'd6 ? 3'd2 : 3'd0;
        else dlen = mode == 2'b10 || (sib_form ? by[dpos - 3'd1][2:0] == 3'd5 : rm == 3'd5) ? 3'd4 : 3'd0;
    end

    // Immediates. One after a ModRM's operand bytes is the instruction's last
    // bytes, so its place comes from the length, beside the decode; one
    // straight after the opcode is at byte 1.
    logic [3:0]  blen;  // the instruction's bytes after its prefixes
    logic [31:0] imm8_m, imm8s_m, immz_m, imm8_o, rel8, relz1, relz2;
    assign blen = q.length - q.prefix_count;
    assign imm8_m = {24'b0, byx[blen - 4'd1]};
    assign imm8s_m = {{24{byx[blen - 4'd1][7]}}, byx[blen - 4'd1]};
    assign immz_m = osz32 ? {byx[blen - 4'd1], byx[blen - 4'd2], byx[blen - 4'd3], byx[blen - 4'd4]}
                             : {16'b0, byx[blen - 4'd1], byx[blen - 4'd2]};
    assign imm8_o = {24'b0, by[1]};
    // Branch displacements, as AG's disp: 32 bits, or zero-extended from 16
    // when the operand size is 16 (the target wraps at 64 KiB).
    assign rel8 = osz32 ? {{24{by[1][7]}}, by[1]} : {16'b0, {8{by[1][7]}}, by[1]};
    assign relz1 = osz32 ? {by[4], by[3], by[2], by[1]} : {16'b0, by[2], by[1]};
    assign relz2 = osz32 ? {by[5], by[4], by[3], by[2]} : {16'b0, by[3], by[2]};

    // ---- The opcode table -------------------------------------------------------
    logic [2:0]  cls;
    logic [4:0]  op;
    logic [1:0]  size, src_size;
    logic        count_cl;
    logic        s1_valid, s1_hi8, s2_valid, s2_hi8, d_valid, d_seg, d_temp, d_hi8;
    logic        seg2, seg2_t;
    logic [2:0]  seg2_idx;  // a far pointer's segment register, or CS
    logic [2:0]  s1_idx, s2_idx, d_idx;
    logic [31:0] imm;
    logic [3:0]  cond;
    logic        rd_cf, rd_oszap, wr_cf, wr_oszap;
    logic        known, undefined;
    logic        nm;        // WAIT's or an ESC instruction's #NM
    logic [1:0]  x87p;      // uop_t x87p: the x87 pointers the (last) uop writes
    logic        lptr;      // LES and its kin (SEQ_LPTR)
    logic        pseg;      // a protected-mode MOV Sreg or POP Sreg (UC_PSEG, UC_PPOP)
    logic        fptr;      // JMP and CALL m16:16/32 (SEQ_JMPFM, SEQ_CALLFM)
    logic        d_t1;      // the destination is T1, not T0
    logic        probe;     // probe_e: the uop probes INT's stack slots
    logic        ivt;       // the memory operand is the interrupt vector's entry
    logic        gdesc;     // ... a protected-mode delivery's IDT gate, its low dword (INT n, INT3)
    logic        nwrap;     // a protected-mode RETF's or IRET's slot, without the 64 KiB wrap (uop_t nwrap)
    logic        moffs;     // ... a direct offset, the bytes after the opcode (A0h-A3h)
    logic        lock_any;  // LOCK is valid whatever the first uop (XCHG with memory)
    logic        eoi_taken; // ends the instruction only when taken (INTO's JNO)
    logic [7:0]  vec;       // INT3, INT n, INTO, ICEBP: the vector
    logic        ice;       // ICEBP (uop_t ice)
    logic        eoi;       // the uop ends the instruction
    logic [1:0]  mkind;     // a mem_kind_e
    logic        m_in_a;    // the memory operand stands for src1 (and the destination), else src2
    logic [2:0]  mbytes;    // the access's bytes, when not the operation's size
    logic        lockable;  // LOCK is valid on the memory form
    logic        strop;     // a string instruction: no ModRM, DS:ESI and ES:EDI (SEQ_STRING)
    logic        enter;     // ENTER: src1 is ESP, read for the string engine's copies
    logic [1:0]  io;        // an I/O access at WB (fes_i386_pkg io_e)

    localparam logic [2:0] C_ALU = 3'd0, C_SHIFT = 3'd1, C_MUL = 3'd2, C_DIV = 3'd3, C_BRANCH = 3'd4, C_SEGMENT = 3'd5,
                           C_SYSTEM = 3'd6, C_SPECIAL = 3'd7;

    always_comb begin
        cls = C_ALU;
        op = 5'd0;
        size = osz;
        src_size = osz;
        count_cl = 1'b0;
        s1_valid = 1'b0;
        s1_idx = 3'd0;
        s1_hi8 = 1'b0;
        s2_valid = 1'b0;
        s2_idx = 3'd0;
        s2_hi8 = 1'b0;
        d_valid = 1'b0;
        d_seg = 1'b0;
        d_temp = 1'b0;
        seg2 = 1'b0;
        seg2_t = 1'b1;
        seg2_idx = 3'd0;
        sel_part = 1'b0;
        far_jmp = 1'b0;
        far_chk = 1'b0;
        lptr = 1'b0;
        pseg = 1'b0;
        fptr = 1'b0;
        d_t1 = 1'b0;
        probe = fes_i386_pkg::PROBE_NONE;
        upc = 9'd0;
        ivt = 1'b0;
        gdesc = 1'b0;
        nwrap = 1'b0;
        moffs = 1'b0;
        xlat = 1'b0;
        lock_any = 1'b0;
        slot = 4'd0;
        eoi_taken = 1'b0;
        vec = 8'd0;
        d_idx = 3'd0;
        d_hi8 = 1'b0;
        imm = 32'd0;
        cond = 4'd0;
        rd_cf = 1'b0;
        rd_oszap = 1'b0;
        wr_cf = 1'b0;
        wr_oszap = 1'b0;
        lea = 1'b0;
        branch = 1'b0;
        reads_seg = 1'b0;
        seg_index = 3'd0;
        known = 1'b1;
        undefined = 1'b0;
        nm = 1'b0;
        mkind = 2'd0;  // MEM_NONE
        m_in_a = 1'b0;
        mbytes = 3'd0;  // by size
        lockable = 1'b0;
        ice = 1'b0;
        strop = 1'b0;
        enter = 1'b0;
        io = 2'd0;
        b_sys = 1'b0;
        sys_idx = 5'd0;
        x87_insn = 1'b0;
        x87_wait = 1'b0;
        x87_fmt = 3'(fes_i386_pkg::X87F_NONE);
        x87_op = {b0[2:0], modrm};
        moff = 7'd0;
        x87p = 2'(fes_i386_pkg::X87P_NONE);
        str_op = 3'd0;
        str_rep = 2'd0;
        ecnt = 5'd0;
        stk = fes_i386_pkg::STK_NONE;
        push_eip = 1'b0;
        cs_base = 1'b0;
        seq = fes_i386_pkg::SEQ_NONE;
        eoi = 1'b1;

        if (!two || umov) begin
            casez (b0m)
                8'b01010???: begin
                    // PUSH r16/32
                    op = 5'd9;  // ALU_MOV
                    s2_valid = 1'b1;
                    s2_idx = b0[2:0];
                    m_in_a = 1'b1;
                    mkind = 2'd2;
                    stk = fes_i386_pkg::STK_PUSH;
                end
                8'b01011???: begin
                    // POP r16/32
                    op = 5'd9;
                    s1_valid = 1'b1;
                    s1_idx = b0[2:0];
                    d_valid = 1'b1;
                    d_idx = b0[2:0];
                    mkind = 2'd1;
                    stk = fes_i386_pkg::STK_POP;
                end
                8'b011010?0: begin
                    // PUSH imm16/32 (68h), imm8 sign-extended (6Ah)
                    op = 5'd9;
                    imm = b0[1] ? {{24{by[1][7]}}, by[1]} : osz32 ? {by[4], by[3], by[2], by[1]} : {16'b0, by[2], by[1]};
                    m_in_a = 1'b1;
                    mkind = 2'd2;
                    stk = fes_i386_pkg::STK_PUSH;
                end
                8'b011010?1: begin
                    // IMUL r, r/m, imm16/32 (69h), imm8 sign-extended (6Bh): the
                    // register is src1 and the destination, r/m the multiplicand
                    // (src2) and imm the multiplier
                    cls = C_MUL;
                    op = 5'd6;  // MULDIV_IMUL3
                    mkind = reg_form ? 2'd0 : 2'd1;
                    wr_cf = 1'b1;
                    wr_oszap = 1'b1;
                    s1_valid = 1'b1;
                    s1_idx = reg_f;
                    s2_valid = 1'b1;
                    s2_idx = rm;
                    d_valid = 1'b1;
                    d_idx = reg_f;
                    imm = b0[1] ? imm8s_m : immz_m;
                end
                8'b1101010?: begin
                    // AAM (D4h): AH and AL from AL / imm8 and AL % imm8; AAD (D5h):
                    // AL from AL + AH * imm8, AH 0. EAX is src1 and the destination.
                    cls = b0[0] ? C_MUL : C_DIV;
                    op = b0[0] ? 5'd3 : 5'd2;  // MULDIV_AAD, MULDIV_AAM
                    size = 2'd0;
                    wr_cf = 1'b1;
                    wr_oszap = 1'b1;
                    s1_valid = 1'b1;
                    d_valid = 1'b1;
                    imm = imm8_o;
                end
                8'b1100001?: begin
                    // RET imm16 (C2h), RET (C3h): EX adds CS's base to the popped EIP.
                    cls = C_BRANCH;
                    op = 5'd10;  // BR_RET
                    imm = {16'b0, by[2], by[1]};
                    mkind = 2'd1;
                    cs_base = 1'b1;
                    stk = b0[0] ? fes_i386_pkg::STK_POP : fes_i386_pkg::STK_RET_IMM;
                end
                8'hc9: begin
                    // LEAVE: ESP from EBP, then POP EBP
                    op = 5'd9;
                    s1_valid = 1'b1;
                    s1_idx = 3'd5;
                    d_valid = 1'b1;
                    d_idx = 3'd5;
                    mkind = 2'd1;
                    stk = fes_i386_pkg::STK_LEAVE;
                end
                // Group 1, r/m and accumulator forms: ADD OR ADC SBB AND SUB XOR CMP.
                // Columns 6 and 7 hold segment PUSH and POP and the BCD adjusts.
                8'b00??????: if (b0[2:1] == 2'b11 && !b0[5]) begin
                    // Columns 6 and 7 of rows 0-1: PUSH and POP of ES, CS, SS
                    // and DS (POP CS, 0Fh, is the escape).
                    if (!b0[0]) begin
                        op = 5'd15;  // ALU_MOVZX of the selector
                        src_size = 2'd1;
                        reads_seg = 1'b1;
                        seg_index = {1'b0, b0[4:3]};
                        m_in_a = 1'b1;
                        mkind = 2'd2;
                        mbytes = 3'd2;   // a word, whatever the operand size
                        stk = fes_i386_pkg::STK_PUSH;
                    end else begin
                        cls = C_SEGMENT;
                        op = 5'd0;  // SEGOP_LOAD_REAL
                        size = 2'd1;
                        mkind = 2'd1;
                        mbytes = 3'd2;   // the selector's word; ESP still steps by 4
                        d_valid = 1'b1;
                        d_seg = 1'b1;
                        d_idx = {1'b0, b0[4:3]};
                        stk = fes_i386_pkg::STK_POP;
                        pseg = pm;
                        seg2_idx = {1'b0, b0[4:3]};
                    end
                end else if (b0[2:0] == 3'b111) begin
                    // Column 7 of rows 2-3: DAA (27h), DAS (2Fh), AAA (37h)
                    // and AAS (3Fh) adjust AL by AF and, for DAA and DAS, CF;
                    // AAA and AAS carry into AH. EAX is src1 and the
                    // destination.
                    case (b0[4:3])
                        2'd0: op = 5'd25;  // ALU_DAA
                        2'd1: op = 5'd26;  // ALU_DAS
                        2'd2: op = 5'd27;  // ALU_AAA
                        default: op = 5'd28;  // ALU_AAS
                    endcase
                    size = b0[4] ? 2'd1 : 2'd0;
                    rd_cf = !b0[4];
                    rd_oszap = 1'b1;
                    wr_cf = 1'b1;
                    wr_oszap = 1'b1;
                    s1_valid = 1'b1;
                    d_valid = 1'b1;
                end else begin
                    known = b0[2:1] != 2'b11;
                    op = {2'b00, b0[5:3]};
                    size = b0[0] ? osz : 2'd0;
                    rd_cf = b0[5:3] == 3'd2 || b0[5:3] == 3'd3;
                    wr_cf = 1'b1;
                    wr_oszap = 1'b1;
                    if (b0[2:1] == 2'b10) begin
                        // AL/eAX, imm
                        s1_valid = 1'b1;
                        imm = b0[0] ? (osz32 ? {by[4], by[3], by[2], by[1]} : {16'b0, by[2], by[1]}) : imm8_o;
                    end else begin
                        s1_valid = 1'b1;
                        s1_idx = b0[1] ? reg_f : rm;
                        s2_valid = 1'b1;
                        s2_idx = b0[1] ? rm : reg_f;
                        if (!reg_form) begin
                            // r/m, r: CMP loads, the rest read-modify-write; r, r/m loads.
                            m_in_a = !b0[1];
                            mkind = b0[1] || b0[5:3] == 3'd7 ? 2'd1 : 2'd3;
                            lockable = !b0[1] && b0[5:3] != 3'd7;
                        end
                    end
                    s1_hi8 = !b0[0] && s1_idx[2];
                    s2_hi8 = !b0[0] && s2_idx[2];
                    if (!b0[0]) begin
                        s1_idx = {1'b0, s1_idx[1:0]};
                        s2_idx = {1'b0, s2_idx[1:0]};
                    end
                    d_valid = b0[5:3] != 3'd7;
                    d_idx = s1_idx;
                    d_hi8 = s1_hi8;
                end
                8'b0100????: begin
                    // INC, DEC r16/32
                    op = b0[3] ? 5'd11 : 5'd10;  // ALU_DEC, ALU_INC
                    rd_cf = 1'b1;  // CF is kept
                    wr_oszap = 1'b1;
                    s1_valid = 1'b1;
                    s1_idx = b0[2:0];
                    d_valid = 1'b1;
                    d_idx = b0[2:0];
                end
                8'b0111????: begin
                    // Jcc rel8
                    cls = C_BRANCH;
                    op = 5'd0;  // BR_JCC
                    cond = b0[3:0];
                    rd_cf = 1'b1;
                    rd_oszap = 1'b1;
                    branch = 1'b1;
                    imm = rel8;
                end
                8'b100000??: begin
                    // Group 1, r/m, imm: 80h, 81h, 82h (80h's alias), 83h (sign-extended imm8)
                    op = {2'b00, reg_f};
                    m_in_a = 1'b1;
                    mkind = reg_form ? 2'd0 : reg_f == 3'd7 ? 2'd1 : 2'd3;
                    lockable = reg_f != 3'd7;
                    size = b0[0] ? osz : 2'd0;
                    rd_cf = reg_f == 3'd2 || reg_f == 3'd3;
                    wr_cf = 1'b1;
                    wr_oszap = 1'b1;
                    s1_valid = 1'b1;
                    s1_idx = b0[0] ? rm : {1'b0, rm[1:0]};
                    s1_hi8 = !b0[0] && rm[2];
                    d_valid = reg_f != 3'd7;
                    d_idx = s1_idx;
                    d_hi8 = s1_hi8;
                    imm = b0[1:0] == 2'b01 ? immz_m : b0[1:0] == 2'b11 ? imm8s_m : imm8_m;
                end
                8'b1000010?: begin
                    // TEST r/m, r
                    op = 5'd8;  // ALU_TEST
                    m_in_a = 1'b1;
                    mkind = reg_form ? 2'd0 : 2'd1;
                    size = b0[0] ? osz : 2'd0;
                    wr_cf = 1'b1;
                    wr_oszap = 1'b1;
                    s1_valid = 1'b1;
                    s1_idx = b0[0] ? rm : {1'b0, rm[1:0]};
                    s1_hi8 = !b0[0] && rm[2];
                    s2_valid = 1'b1;
                    s2_idx = b0[0] ? reg_f : {1'b0, reg_f[1:0]};
                    s2_hi8 = !b0[0] && reg_f[2];
                end
                8'b100010??: begin
                    // MOV r/m, r (a store) and MOV r, r/m (a load); UMOV
                    // (0F 10-13) as them (b0m)
                    op = 5'd9;  // ALU_MOV
                    m_in_a = !b0m[1];
                    mkind = reg_form ? 2'd0 : b0m[1] ? 2'd1 : 2'd2;
                    size = b0m[0] ? osz : 2'd0;
                    s1_valid = 1'b1;
                    s1_idx = b0m[1] ? reg_f : rm;
                    s2_valid = 1'b1;
                    s2_idx = b0m[1] ? rm : reg_f;
                    s1_hi8 = !b0m[0] && s1_idx[2];
                    s2_hi8 = !b0m[0] && s2_idx[2];
                    if (!b0m[0]) begin
                        s1_idx = {1'b0, s1_idx[1:0]};
                        s2_idx = {1'b0, s2_idx[1:0]};
                    end
                    d_valid = 1'b1;
                    d_idx = s1_idx;
                    d_hi8 = s1_hi8;
                end
                8'h8c: begin
                    // MOV r/m, Sreg: the selector, zero-extended to a 32-bit
                    // register, or stored as a word
                    undefined = reg_f > 3'd5;
                    m_in_a = 1'b1;
                    mkind = reg_form ? 2'd0 : 2'd2;
                    mbytes = 3'd2;
                    op = 5'd15;  // ALU_MOVZX
                    src_size = 2'd1;
                    s1_valid = 1'b1;
                    s1_idx = rm;
                    d_valid = 1'b1;
                    d_idx = rm;
                    reads_seg = 1'b1;
                    seg_index = reg_f;
                end
                8'h8d: begin
                    // LEA: the offset alone
                    undefined = reg_form;
                    op = 5'd14;  // ALU_LEA
                    lea = !reg_form;
                    s1_valid = 1'b1;
                    s1_idx = reg_f;
                    d_valid = 1'b1;
                    d_idx = reg_f;
                end
                8'h8e: begin
                    // MOV Sreg, r/m16: not CS, not 6 or 7
                    mkind = reg_form ? 2'd0 : 2'd1;
                    undefined = reg_f == 3'd1 || reg_f > 3'd5;
                    cls = C_SEGMENT;
                    op = 5'd0;  // SEGOP_LOAD_REAL
                    size = 2'd1;
                    s2_valid = 1'b1;
                    s2_idx = rm;
                    d_valid = 1'b1;
                    d_seg = 1'b1;
                    d_idx = reg_f;
                    pseg = pm;
                    seg2_idx = reg_f;
                end
                8'h98: begin
                    // CBW, CWDE
                    op = 5'd16;  // ALU_MOVSX
                    src_size = osz32 ? 2'd1 : 2'd0;
                    s1_valid = 1'b1;
                    s2_valid = 1'b1;
                    d_valid = 1'b1;
                end
                8'h99: begin
                    // CWD, CDQ
                    op = 5'd31;  // ALU_SIGN
                    s1_valid = 1'b1;
                    s1_idx = 3'd2;
                    s2_valid = 1'b1;
                    d_valid = 1'b1;
                    d_idx = 3'd2;
                end
                8'h9c: begin
                    // PUSHF, PUSHFD: FLAGS' image, VM and RF clear
                    op = 5'd30;  // ALU_FLAGS
                    imm = 32'd10;  // FLAG_READ
                    rd_cf = 1'b1;
                    rd_oszap = 1'b1;
                    m_in_a = 1'b1;
                    mkind = 2'd2;
                    stk = fes_i386_pkg::STK_PUSH;
                end
                8'h9d: begin
                    // POPF, POPFD
                    op = 5'd30;  // ALU_FLAGS
                    imm = 32'd9;  // FLAG_LOAD
                    wr_cf = 1'b1;
                    wr_oszap = 1'b1;
                    mkind = 2'd1;
                    stk = fes_i386_pkg::STK_POP;
                end
                8'h9e: begin
                    // SAHF
                    op = 5'd30;  // ALU_FLAGS
                    imm = 32'd7;  // FLAG_SAHF
                    size = 2'd0;
                    s2_valid = 1'b1;
                    s2_hi8 = 1'b1;
                    wr_cf = 1'b1;
                    wr_oszap = 1'b1;
                end
                8'h9f: begin
                    // LAHF
                    op = 5'd30;  // ALU_FLAGS
                    imm = 32'd8;  // FLAG_LAHF
                    size = 2'd0;
                    rd_cf = 1'b1;
                    rd_oszap = 1'b1;
                    s1_valid = 1'b1;
                    s1_hi8 = 1'b1;
                    d_valid = 1'b1;
                    d_hi8 = 1'b1;
                end
                8'b1010100?: begin
                    // TEST AL/eAX, imm
                    op = 5'd8;  // ALU_TEST
                    size = b0[0] ? osz : 2'd0;
                    wr_cf = 1'b1;
                    wr_oszap = 1'b1;
                    s1_valid = 1'b1;
                    imm = b0[0] ? (osz32 ? {by[4], by[3], by[2], by[1]} : {16'b0, by[2], by[1]}) : imm8_o;
                end
                8'b1011????: begin
                    // MOV r, imm
                    op = 5'd9;  // ALU_MOV
                    size = b0[3] ? osz : 2'd0;
                    s1_valid = 1'b1;
                    s1_idx = b0[3] ? b0[2:0] : {1'b0, b0[1:0]};
                    s1_hi8 = !b0[3] && b0[2];
                    d_valid = 1'b1;
                    d_idx = s1_idx;
                    d_hi8 = s1_hi8;
                    imm = b0[3] ? (osz32 ? {by[4], by[3], by[2], by[1]} : {16'b0, by[2], by[1]}) : imm8_o;
                end
                8'b1100000?, 8'b110100??: begin
                    // Group 2: C0h, C1h by imm8; D0h, D1h by 1; D2h, D3h by CL
                    cls = C_SHIFT;
                    m_in_a = 1'b1;
                    mkind = reg_form ? 2'd0 : 2'd3;
                    op = {2'b00, reg_f};
                    size = b0[0] ? osz : 2'd0;
                    rd_cf = 1'b1;
                    wr_cf = 1'b1;
                    wr_oszap = 1'b1;
                    s1_valid = 1'b1;
                    s1_idx = b0[0] ? rm : {1'b0, rm[1:0]};
                    s1_hi8 = !b0[0] && rm[2];
                    d_valid = 1'b1;
                    d_idx = s1_idx;
                    d_hi8 = s1_hi8;
                    count_cl = b0[4] && b0[1];
                    imm = !b0[4] ? imm8_m : 32'd1;
                end
                8'b1100011?: begin
                    // MOV r/m, imm (reg 0 only)
                    undefined = reg_f != 3'd0;
                    m_in_a = 1'b1;
                    mkind = reg_form ? 2'd0 : 2'd2;
                    op = 5'd9;  // ALU_MOV
                    size = b0[0] ? osz : 2'd0;
                    s1_valid = 1'b1;
                    s1_idx = b0[0] ? rm : {1'b0, rm[1:0]};
                    s1_hi8 = !b0[0] && rm[2];
                    d_valid = 1'b1;
                    d_idx = s1_idx;
                    d_hi8 = s1_hi8;
                    imm = b0[0] ? immz_m : imm8_m;
                end
                8'b111000??: begin
                    // LOOPNE, LOOPE, LOOP, JCXZ: CX or ECX by address size
                    cls = C_BRANCH;
                    op = b0[1:0] == 2'd0 ? 5'd8 : b0[1:0] == 2'd1 ? 5'd7 : b0[1:0] == 2'd2 ? 5'd6 : 5'd9;
                    size = addr32 ? 2'd2 : 2'd1;
                    rd_oszap = !b0[1];
                    branch = 1'b1;
                    s1_valid = 1'b1;
                    s1_idx = 3'd1;
                    d_valid = b0[1:0] != 2'd3;
                    d_idx = 3'd1;
                    imm = rel8;
                end
                8'he8, 8'he9, 8'heb: begin
                    // JMP rel16/32, rel8; CALL rel16/32, which pushes the
                    // next EIP, then JMP rel by imm (SEQ_CALL)
                    imm = b0[1] ? rel8 : relz1;
                    if (b0[0]) begin
                        cls = C_BRANCH;
                        op = 5'd1;  // BR_JMP
                        branch = 1'b1;
                    end else begin
                        op = 5'd9;
                        m_in_a = 1'b1;
                        mkind = 2'd2;
                        push_eip = 1'b1;
                        stk = fes_i386_pkg::STK_PUSH;
                        seq = fes_i386_pkg::SEQ_CALL;
                        eoi = 1'b0;
                    end
                end
                8'hea: begin
                    // JMP ptr16:16 or ptr16:32: CS from c (far_sel). In
                    // protected mode the offset into T1, then the ROM's
                    // descriptor read and jump.
                    imm = relz1;
                    if (pm) begin
                        op = 5'd9;  // ALU_MOV
                        size = 2'd2;
                        d_valid = 1'b1;
                        d_temp = 1'b1;
                        d_t1 = 1'b1;
                        seq = fes_i386_pkg::SEQ_UCODE;
                        upc = fes_i386_ucode_pkg::UC_PJMP;
                        eoi = 1'b0;
                    end else begin
                        cls = C_BRANCH;
                        op = 5'd1;  // BR_JMP
                        far_jmp = 1'b1;
                        far_chk = 1'b1;
                        seg2 = 1'b1;
                        seg2_idx = 3'd1;
                        seg2_t = 1'b0;
                    end
                end
                8'b1000011?: begin
                    // XCHG r/m, r: with registers, three XORs that write no
                    // flags (SEQ_XCHG), or a MOV of the register to itself
                    // when it is one; with memory, the moves through T1
                    // (SEQ_XCHGM), which LOCK may prefix.
                    size = b0[0] ? osz : 2'd0;
                    if (reg_form) begin
                        op = reg_f == rm ? 5'd9 : 5'd6;  // ALU_MOV, ALU_XOR
                        s1_valid = 1'b1;
                        s1_idx = b0[0] ? rm : {1'b0, rm[1:0]};
                        s1_hi8 = !b0[0] && rm[2];
                        s2_valid = 1'b1;
                        s2_idx = b0[0] ? reg_f : {1'b0, reg_f[1:0]};
                        s2_hi8 = !b0[0] && reg_f[2];
                        d_valid = 1'b1;
                        d_idx = s1_idx;
                        d_hi8 = s1_hi8;
                        if (reg_f != rm) begin
                            seq = fes_i386_pkg::SEQ_XCHG;
                            eoi = 1'b0;
                        end
                    end else begin
                        op = 5'd9;
                        size = 2'd2;  // T1's load, unmerged
                        mbytes = b0[0] ? (osz32 ? 3'd4 : 3'd2) : 3'd1;
                        mkind = 2'd1;
                        s1_idx = b0[0] ? reg_f : {1'b0, reg_f[1:0]};  // carried, unread
                        s1_hi8 = !b0[0] && reg_f[2];
                        d_valid = 1'b1;
                        d_temp = 1'b1;
                        d_t1 = 1'b1;
                        lock_any = 1'b1;
                        seq = fes_i386_pkg::SEQ_XCHGM;
                        eoi = 1'b0;
                    end
                end
                8'b10010???: if (b0[2:0] != 3'd0) begin
                    // XCHG eAX, r (SEQ_XCHG); 90h is NOP
                    op = 5'd6;  // ALU_XOR
                    s1_valid = 1'b1;
                    s1_idx = b0[2:0];
                    s2_valid = 1'b1;
                    d_valid = 1'b1;
                    d_idx = b0[2:0];
                    seq = fes_i386_pkg::SEQ_XCHG;
                    eoi = 1'b0;
                end else begin
                    cls = C_SPECIAL;
                    op = 5'd0;  // SPECIAL_NOP
                end
                8'b101000??: begin
                    // MOV AL/eAX, moffs (A0h, A1h) and MOV moffs, AL/eAX (A2h,
                    // A3h): the offset follows the opcode, by address size
                    op = 5'd9;  // ALU_MOV
                    size = b0[0] ? osz : 2'd0;
                    moffs = 1'b1;
                    m_in_a = b0[1];
                    mkind = b0[1] ? 2'd2 : 2'd1;
                    s1_valid = 1'b1;
                    s2_valid = 1'b1;
                    d_valid = 1'b1;
                end
                8'b1010010?, 8'b1010011?, 8'b1010101?, 8'b1010110?, 8'b1010111?, 8'b011011??: begin
                    // MOVS (A4h, A5h), CMPS (A6h, A7h), STOS (AAh, ABh),
                    // LODS (ACh, ADh), SCAS (AEh, AFh), INS (6Ch, 6Dh), OUTS
                    // (6Eh, 6Fh) (SEQ_STRING). This uop starts the
                    // instruction, a NOP that reads ESI and EDI (where the
                    // instruction uses them) and, under REP, ECX, for D's
                    // copies; fes_i386_seq builds the elements from it, at
                    // its size, address size and source segment. REP, F2h or
                    // F3h, repeats; for CMPS and SCAS F3h is REPE and F2h
                    // REPNE. INS stores at ES:EDI as STOS does, OUTS loads
                    // seg:ESI as LODS does, each from or to port DX.
                    cls = C_SPECIAL;
                    op = 5'd0;  // SPECIAL_NOP
                    size = b0[0] ? osz : 2'd0;
                    strop = 1'b1;
                    str_op = b0[7:2] == 6'b011011 ? (b0[1] ? 3'(fes_i386_pkg::STR_OUTS) : 3'(fes_i386_pkg::STR_INS))
                           : b0[3:1] == 3'b010 ? 3'(fes_i386_pkg::STR_MOVS)
                           : b0[3:1] == 3'b011 ? 3'(fes_i386_pkg::STR_CMPS)
                           : b0[3:1] == 3'b101 ? 3'(fes_i386_pkg::STR_STOS)
                           : b0[3:1] == 3'b110 ? 3'(fes_i386_pkg::STR_LODS) : 3'(fes_i386_pkg::STR_SCAS);
                    str_rep = q.prefixes.rep;
                    // ESI: MOVS, CMPS, LODS, OUTS; EDI: all but LODS and OUTS.
                    s1_valid = b0[7:2] == 6'b011011 ? b0[1] : b0[3:1] != 3'b101 && b0[3:1] != 3'b111;
                    s1_idx = 3'd6;
                    s2_valid = b0[7:2] == 6'b011011 ? !b0[1] : b0[3:1] != 3'b110;
                    s2_idx = 3'd7;
                    count_cl = q.prefixes.rep != 2'd0;
                    seq = fes_i386_pkg::SEQ_STRING;
                    eoi = 1'b0;
                end
                8'b1110?1??: begin
                    // IN AL/eAX, imm8 (E4h, E5h) or DX (ECh, EDh); OUT imm8 or
                    // DX, AL/eAX (E6h, E7h, EEh, EFh): an I/O access at WB.
                    // IN merges the port's data into eAX at WB; OUT sends
                    // eAX. The port is DX (src2) or the imm8.
                    op = 5'd9;  // ALU_MOV
                    size = b0[0] ? osz : 2'd0;
                    io = b0[1] ? 2'(fes_i386_pkg::IO_OUT) : 2'(fes_i386_pkg::IO_IN);
                    s1_valid = 1'b1;
                    s1_idx = 3'd0;
                    d_valid = !b0[1];
                    d_idx = 3'd0;
                    s2_valid = b0[3];
                    s2_idx = 3'd2;
                    imm = {24'b0, by[1]};
                end
                8'hc8: begin
                    // ENTER imm16, imm8 (SEQ_ENTER): the push of EBP, at
                    // SS:ESP less the size, ESP unmoved. It reads ESP as
                    // src1 for the string engine's copies; imm carries the
                    // final ESP's step past the engine's last push slot, the
                    // size less imm16.
                    op = 5'd9;  // ALU_MOV
                    enter = 1'b1;
                    s2_valid = 1'b1;
                    s2_idx = 3'd5;
                    m_in_a = 1'b1;
                    mkind = 2'd2;
                    stk = fes_i386_pkg::STK_PEEK;
                    slot = 4'hf;
                    imm = (osz32 ? 32'd4 : 32'd2) - {16'b0, by[2], by[1]};
                    ecnt = by[3][4:0];
                    seq = fes_i386_pkg::SEQ_ENTER;
                    eoi = 1'b0;
                end
                8'hd6: begin
                    // SALC: AL from CF, as SBB AL, AL writing no flags
                    op = 5'd3;  // ALU_SBB
                    size = 2'd0;
                    rd_cf = 1'b1;
                    s1_valid = 1'b1;
                    s2_valid = 1'b1;
                    d_valid = 1'b1;
                end
                8'hd7: begin
                    // XLAT: AL from [BX + AL], or [EBX + AL] by address size
                    op = 5'd9;
                    size = 2'd0;
                    xlat = 1'b1;
                    mkind = 2'd1;
                    s1_valid = 1'b1;
                    d_valid = 1'b1;
                end
                8'h8f: begin
                    // POP r/m (reg 0): a register as POP r; memory, the
                    // stack's slot into T1 and the rest from fes_i386_seq
                    // (SEQ_POPM). A 32-bit address that reads ESP reads it
                    // after the pop.
                    undefined = reg_f != 3'd0;
                    op = 5'd9;
                    mkind = 2'd1;
                    if (reg_form) begin
                        s1_valid = 1'b1;
                        s1_idx = rm;
                        d_valid = 1'b1;
                        d_idx = rm;
                        stk = fes_i386_pkg::STK_POP;
                    end else begin
                        size = 2'd2;
                        mbytes = osz32 ? 3'd4 : 3'd2;
                        stk = fes_i386_pkg::STK_PEEK;
                        d_valid = 1'b1;
                        d_temp = 1'b1;
                        d_t1 = 1'b1;
                        seq = fes_i386_pkg::SEQ_POPM;
                        eoi = 1'b0;
                    end
                end
                8'b0110000?: begin
                    // PUSHA, PUSHAD (SEQ_UCODE): EDI's store at the lowest of
                    // the eight slots below ESP; POPA, POPAD: DI's load from
                    // the lowest above it. Then the ROM's routine, ESP
                    // unmoved until its last uop.
                    op = 5'd9;  // ALU_MOV
                    stk = fes_i386_pkg::STK_PEEK;
                    if (b0[0]) begin
                        s1_valid = 1'b1;
                        s1_idx = 3'd7;
                        d_valid = 1'b1;
                        d_idx = 3'd7;
                        mkind = 2'd1;
                    end else begin
                        s2_valid = 1'b1;
                        s2_idx = 3'd7;
                        m_in_a = 1'b1;
                        mkind = 2'd2;
                        slot = 4'b1000;  // -8
                    end
                    seq = fes_i386_pkg::SEQ_UCODE;
                    upc = b0[0] ? fes_i386_ucode_pkg::UC_POPA : fes_i386_ucode_pkg::UC_PUSHA;
                    eoi = 1'b0;
                end
                8'h9a: begin
                    // CALL ptr16:16 or ptr16:32 (SEQ_CALLF): a read of the
                    // return address's lower slot, which checks the offset and
                    // that slot's limit before anything is written, then push
                    // CS (an operand-sized slot, zero-extended), push the next
                    // EIP, and JMP. In protected mode the offset into T1,
                    // then the ROM's descriptor read, checks, pushes and jump.
                    imm = relz1;
                    if (pm) begin
                        op = 5'd9;  // ALU_MOV
                        size = 2'd2;
                        d_valid = 1'b1;
                        d_temp = 1'b1;
                        d_t1 = 1'b1;
                        seq = fes_i386_pkg::SEQ_UCODE;
                        upc = fes_i386_ucode_pkg::UC_PCALL;
                        eoi = 1'b0;
                    end else begin
                        op = 5'd9;  // ALU_MOV
                        mkind = 2'd1;
                        stk = fes_i386_pkg::STK_PROBE;
                        far_chk = 1'b1;
                        seg2_idx = 3'd1;
                        seg2_t = 1'b0;
                        seq = fes_i386_pkg::SEQ_CALLF;
                        eoi = 1'b0;
                    end
                end
                8'b1100110?, 8'hf1: begin
                    // INT3 (CCh), INT n (CDh) (SEQ_UCODE): the vector's offset
                    // into T1, then the ROM's routine; in protected mode the
                    // gate's low dword into T1, then the delivery's.
                    // ICEBP (F1h, #1730) is INT 1 through these routines, as
                    // the 386's ICEBP (microcode_notes.txt 93C) goes to
                    // BREAKPOINT_CMN and INTERRUPT_X, an exception's entry:
                    // no IOPL check in V86 mode, its gate not checked against
                    // CPL, EXT in a fault's error code (ice), and DR7.GD
                    // cleared (94C) as its first uop reaches WB.
                    ice = b0 == 8'hf1;
                    vec = b0 == 8'hf1 ? 8'd1 : b0[0] ? by[1] : 8'd3;
                    op = 5'd9;  // ALU_MOV
                    size = 2'd2;
                    mbytes = pe ? 3'd4 : 3'd2;
                    mkind = 2'd1;
                    ivt = !pe;
                    gdesc = pe;
                    d_valid = 1'b1;
                    d_temp = 1'b1;
                    d_t1 = 1'b1;
                    seq = fes_i386_pkg::SEQ_UCODE;
                    upc = vm ? fes_i386_ucode_pkg::UC_VINT : pe ? fes_i386_ucode_pkg::UC_PINT : fes_i386_ucode_pkg::UC_INT;
                    eoi = 1'b0;
                end
                8'h62: begin
                    // BOUND r, m (SEQ_UCODE): the upper bound, past the lower
                    // by the operand size, into T1, the register carried in
                    // src1 for the ROM's compares. Both bounds load, and so
                    // check their limits, before either compare can raise
                    // #BR, as the 386EX does. A register operand is #UD.
                    undefined = reg_form;
                    op = 5'd9;  // ALU_MOV
                    size = 2'd2;
                    mbytes = osz32 ? 3'd4 : 3'd2;
                    mkind = reg_form ? 2'd0 : 2'd1;
                    sel_part = 1'b1;
                    s1_valid = 1'b1;
                    s1_idx = reg_f;
                    d_valid = 1'b1;
                    d_temp = 1'b1;
                    d_t1 = 1'b1;
                    seq = fes_i386_pkg::SEQ_UCODE;
                    upc = fes_i386_ucode_pkg::UC_BOUND;
                    eoi = 1'b0;
                end
                8'hce: begin
                    // INTO (SEQ_UCODE): JNO to the next instruction, ending it
                    // if taken; else the ROM's INT routine, vector 4, or in
                    // protected mode the delivery's.
                    vec = 8'd4;
                    cls = C_BRANCH;
                    op = 5'd0;  // BR_JCC
                    cond = 4'b0001;  // NO
                    rd_oszap = 1'b1;
                    branch = 1'b1;
                    eoi_taken = 1'b1;
                    seq = fes_i386_pkg::SEQ_UCODE;
                    upc = vm ? fes_i386_ucode_pkg::UC_VVEC : pe ? fes_i386_ucode_pkg::UC_PVEC : fes_i386_ucode_pkg::UC_VECTOR;
                    eoi = 1'b0;
                end
                8'hcf: begin
                    // IRET, IRETD (SEQ_UCODE): in real mode the offset's slot
                    // into T1, then the ROM's routine. In protected mode the
                    // EFLAGS slot into T4, as Bochs reads the slots from the
                    // top, so a frame past the stack's limit faults before
                    // any read; then the routine, which reads CS's slot, the
                    // offset's and CS's descriptor. In V86 mode the
                    // real-mode form's first uop, then the V86 routine.
                    // In protected mode with NT set, a return from a nested
                    // task (fes_i386_cpu, "Task switches"): a NOP, then the
                    // old task's save (UC_TSSAVE), before any stack read.
                    // NT as DC sees it may be stale (a POPF in flight): the
                    // first uop (ntchk, ntset) waits in D for NT to be
                    // committed and replays the IRET, accessing nothing,
                    // when it is not what DC saw (fes_i386_cpu, nt_busy).
                    nwrap = pm;
                    op = 5'd9;  // ALU_MOV
                    size = 2'd2;
                    mbytes = osz32 ? 3'd4 : 3'd2;
                    mkind = pm && nt ? 2'd0 : 2'd1;
                    stk = pm && nt ? fes_i386_pkg::STK_NONE : fes_i386_pkg::STK_PEEK;
                    slot = pm ? 4'd2 : 4'd0;
                    d_valid = !(pm && nt);
                    d_temp = 1'b1;
                    d_t1 = 1'b1;
                    d_idx = pm ? 3'd3 : 3'd0;  // T4, T1
                    seq = fes_i386_pkg::SEQ_UCODE;
                    upc = vm ? fes_i386_ucode_pkg::UC_VIRET : pm && nt ? fes_i386_ucode_pkg::UC_TSSAVE
                        : pe ? fes_i386_ucode_pkg::UC_PIRET : fes_i386_ucode_pkg::UC_IRET;
                    eoi = 1'b0;
                end
                8'b1100101?: begin
                    // RETF imm16 (CAh), RETF (CBh) (SEQ_RETF): the offset into
                    // T1 and the selector into T0, ESP unmoved, then JMP. A
                    // temporary's load is 32-bit, so nothing merges into it.
                    // In protected mode the selector's slot into T0, as Bochs
                    // reads it first, then the ROM's routine, which reads the
                    // offset's slot and CS's descriptor.
                    nwrap = pm;
                    op = 5'd9;  // ALU_MOV
                    size = 2'd2;
                    mbytes = osz32 ? 3'd4 : 3'd2;
                    mkind = 2'd1;
                    stk = fes_i386_pkg::STK_PEEK;
                    slot = pm ? 4'd1 : 4'd0;
                    imm = b0[0] ? 32'd0 : {16'b0, by[2], by[1]};
                    d_valid = 1'b1;
                    d_temp = 1'b1;
                    d_t1 = !pm;
                    seg2_idx = 3'd1;
                    seg2_t = 1'b0;
                    seq = pm ? fes_i386_pkg::SEQ_UCODE : fes_i386_pkg::SEQ_RETF;
                    upc = fes_i386_ucode_pkg::UC_PRETF;
                    eoi = 1'b0;
                end
                8'h63: begin
                    // ARPL r/m16, r16 (SEQ_UCODE, protected mode only): the
                    // source into T2, the destination's register carried in
                    // src1 for the ROM, which reads the destination into T1
                    // and writes it, with ZF, only when it raises its RPL.
                    undefined = !pm;
                    op = 5'd9;  // ALU_MOV
                    size = 2'd2;
                    s1_idx = rm;
                    s2_valid = 1'b1;
                    s2_idx = reg_f;
                    d_valid = 1'b1;
                    d_temp = 1'b1;
                    d_t1 = 1'b1;
                    d_idx = 3'd1;  // T2
                    seq = fes_i386_pkg::SEQ_UCODE;
                    upc = reg_form ? fes_i386_ucode_pkg::UC_PARPLR : fes_i386_ucode_pkg::UC_PARPLM;
                    eoi = 1'b0;
                end
                8'b1100010?: begin
                    // LES (C4h), LDS (C5h): SEQ_LPTR
                    undefined = reg_form;
                    seg2_idx = b0[0] ? 3'd3 : 3'd0;
                    lptr = 1'b1;
                end
                8'hf4: begin
                    cls = C_SPECIAL;
                    op = 5'd1;  // SPECIAL_HLT
                end
                8'b11011???: begin
                    // ESC (D8h-DFh). With a 387 fitted (x87) the forms the
                    // unit builds, whose accesses are the socket's with the
                    // unit's values in place of the all-ones fields, and
                    // real stores where the empty socket made none; a form a
                    // later slice builds stops as not built. With no 387 the
                    // empty socket's forms, exactly as before the unit
                    // existed: see the header. LOCK raises #UD on every
                    // form, and #NM comes first either way.
                    nm = esc_nm;
                    x87_insn = 1'b1;
                    if (x87) begin
                        x87_fmt = fes_i386_pkg::x87_format(b0[2:0], reg_f);
                        // A form a later slice builds stops as not built,
                        // but #NM comes first: with EM or TS set a 386
                        // raises it for every ESC, whatever the form, which
                        // is what lazy context switching relies on.
                        known = esc_nm || fes_i386_pkg::x87_decode({b0[2:0], modrm}, x87_fmt)
                                       != fes_i386_pkg::X87_UNIMPL;
                        if (reg_form) begin
                            if (b0 == 8'hdf && modrm == 8'he0) begin
                                // FNSTSW AX: the status word into AX.
                                op = 5'd9;  // ALU_MOV
                                size = 2'd1;
                                s1_valid = 1'b1;
                                d_valid = 1'b1;
                                b_sys = 1'b1;
                                sys_idx = 5'(fes_i386_pkg::SYS_RD_ONES);
                            end else begin
                                // Every other register form does nothing to
                                // the integer state; the unit acts on it.
                                cls = C_SPECIAL;
                                op = 5'd0;  // SPECIAL_NOP
                                if (!(b0 == 8'hdb && modrm >= 8'he0 && modrm <= 8'he4))
                                    x87p = 2'(fes_i386_pkg::X87P_IP);
                            end
                        end else begin
                            op = 5'd9;  // ALU_MOV
                            size = 2'd2;
                            mbytes = 3'd4;
                            x87p = 2'(fes_i386_pkg::X87P_IPDP);
                            // The access shape, by ESC and reg field.
                            // FBLD and FBSTP (DF /4, /6) come first.
                            // **This is the table that fails unsafe** (see
                            // the D8 arm): the lockstep's x87 BCD suite reads
                            // and writes operands a wrong shape would misread.
                            if ({b0[2:0], reg_f} == 6'o74) begin
                                // FBLD (DF /4): ten bytes read as FLD m80's
                                // are, the probe of the last byte, then the
                                // ROM's dwords at 0 and 4 and its word at 8.
                                size = 2'd0;
                                mbytes = 3'd1;
                                mkind = 2'd1;
                                moff = 7'd9;
                                x87p = 2'(fes_i386_pkg::X87P_NONE);
                                seq = fes_i386_pkg::SEQ_UCODE;
                                upc = fes_i386_ucode_pkg::UC_XLD10;
                                eoi = 1'b0;
                            end else if ({b0[2:0], reg_f} == 6'o76) begin
                                // FBSTP (DF /6): ten bytes stored as FSTP
                                // m80's are, the probe of the last byte,
                                // then the ROM's dwords at 0 and 4 and its
                                // word at 8. The x87 data pointer is the
                                // operand's whichever chunk is last:
                                // fes_i386_cpu takes it back from the last
                                // uop's chunk (#1877).
                                size = 2'd0;
                                mbytes = 3'd1;
                                moff = 7'd9;
                                mkind = 2'd1;
                                x87p = 2'(fes_i386_pkg::X87P_NONE);
                                seq = fes_i386_pkg::SEQ_UCODE;
                                upc = fes_i386_ucode_pkg::UC_FST10;
                                eoi = 1'b0;
                            end else
                            case ({b0[2:0], reg_f})
                                6'o17, 6'o57: begin
                                    // FNSTCW (D9 /7), FNSTSW m16 (DD /7):
                                    // the unit's word.
                                    size = 2'd1;
                                    mbytes = 3'd2;
                                    m_in_a = 1'b1;
                                    mkind = 2'd2;
                                    b_sys = 1'b1;
                                    sys_idx = 5'(fes_i386_pkg::SYS_RD_ONES);
                                    x87p = 2'(fes_i386_pkg::X87P_NONE);
                                end
                                6'o16, 6'o56: begin
                                    // FNSTENV (D9 /6), FNSAVE (DD /6): the
                                    // control word, then the ROM's fields.
                                    size = osz;
                                    mbytes = 3'd0;
                                    m_in_a = 1'b1;
                                    mkind = 2'd2;
                                    b_sys = 1'b1;
                                    sys_idx = 5'(fes_i386_pkg::SYS_RD_ONES);
                                    x87p = 2'(fes_i386_pkg::X87P_NONE);
                                    seq = fes_i386_pkg::SEQ_UCODE;
                                    upc = b0[2] ? fes_i386_ucode_pkg::UC_FNSAVE : fes_i386_ucode_pkg::UC_FNSTENV;
                                    eoi = 1'b0;
                                end
                                6'o14, 6'o54: begin
                                    // FLDENV (D9 /4), FRSTOR (DD /4): the
                                    // control word's load, then the ROM.
                                    size = osz;
                                    mbytes = 3'd0;
                                    mkind = 2'd1;
                                    x87p = 2'(fes_i386_pkg::X87P_NONE);
                                    seq = fes_i386_pkg::SEQ_UCODE;
                                    upc = b0[2] ? fes_i386_ucode_pkg::UC_FRSTOR : fes_i386_ucode_pkg::UC_FLDENV;
                                    eoi = 1'b0;
                                end
                                6'o15: begin
                                    // FLDCW (D9 /5)
                                    size = 2'd1;
                                    mbytes = 3'd2;
                                    mkind = 2'd1;
                                    x87p = 2'(fes_i386_pkg::X87P_NONE);
                                end
                                6'o10, 6'o30: mkind = 2'd1;  // FLD m32, FILD m32
                                6'o70: begin                 // FILD m16
                                    size = 2'd1;
                                    mbytes = 3'd2;
                                    mkind = 2'd1;
                                end
                                6'o50, 6'o75: begin
                                    // FLD m64, FILD m64: the dword at 0,
                                    // then the ROM's at 4, upwards as a
                                    // 386 reads them, so a fault on either
                                    // page reports what the 386's does
                                    // (#2020).
                                    mkind = 2'd1;
                                    x87p = 2'(fes_i386_pkg::X87P_NONE);
                                    seq = fes_i386_pkg::SEQ_UCODE;
                                    upc = fes_i386_ucode_pkg::UC_XLD8;
                                    eoi = 1'b0;
                                end
                                6'o35: begin
                                    // FLD m80 (DB /5): the probe of the
                                    // last byte, then the ROM's dwords at 0
                                    // and 4 and its word at 8 (see "x87
                                    // operand probes" in fes_i386_cpu).
                                    size = 2'd0;
                                    mbytes = 3'd1;
                                    mkind = 2'd1;
                                    moff = 7'd9;
                                    x87p = 2'(fes_i386_pkg::X87P_NONE);
                                    seq = fes_i386_pkg::SEQ_UCODE;
                                    upc = fes_i386_ucode_pkg::UC_XLD10;
                                    eoi = 1'b0;
                                end
                                6'o00, 6'o01, 6'o02, 6'o03, 6'o04, 6'o05, 6'o06, 6'o07,
                                6'o20, 6'o21, 6'o22, 6'o23, 6'o24, 6'o25, 6'o26, 6'o27:
                                    // Slice 3's arithmetic and compares and
                                    // slice 4's divides, with a 32-bit real
                                    // (D8 /0-/7) or a 32-bit integer
                                    // (DA /0-/7) operand: one dword read, as
                                    // FLD m32 and FILD m32 are.
                                    //
                                    // **This is the THIRD table a form has to
                                    // be in**, after x87_decode and
                                    // x87_format, and it is the one with no
                                    // guard: a reg field missing here falls
                                    // through to the default and gets the
                                    // wrong memory access, so the form runs
                                    // and reads the wrong bytes rather than
                                    // stopping. The identity-on lockstep
                                    // caught it -- div-reg, div-zero, sqrt,
                                    // prem and prem1 all passed while both
                                    // memory-divide programs failed.
                                    mkind = 2'd1;
                                6'o60, 6'o61, 6'o62, 6'o63, 6'o64, 6'o65,
                                6'o66, 6'o67: begin
                                    // ... with a 16-bit integer (DE /0-/7):
                                    // one word, as FILD m16 is.
                                    size = 2'd1;
                                    mbytes = 3'd2;
                                    mkind = 2'd1;
                                end
                                6'o40, 6'o41, 6'o42, 6'o43, 6'o44, 6'o45,
                                6'o46, 6'o47: begin
                                    // ... with a 64-bit real (DC /0-/7): the
                                    // dword at 0, then the ROM's at 4, as
                                    // FLD m64 is.
                                    mkind = 2'd1;
                                    x87p = 2'(fes_i386_pkg::X87P_NONE);
                                    seq = fes_i386_pkg::SEQ_UCODE;
                                    upc = fes_i386_ucode_pkg::UC_XLD8;
                                    eoi = 1'b0;
                                end
                                6'o12, 6'o13, 6'o32, 6'o33: begin
                                    // FST and FSTP m32, FIST and FISTP m32:
                                    // one dword of the unit's value.
                                    m_in_a = 1'b1;
                                    mkind = 2'd2;
                                    b_sys = 1'b1;
                                    sys_idx = 5'(fes_i386_pkg::SYS_RD_ONES);
                                end
                                6'o72, 6'o73: begin
                                    // FIST and FISTP m16: one word.
                                    size = 2'd1;
                                    mbytes = 3'd2;
                                    m_in_a = 1'b1;
                                    mkind = 2'd2;
                                    b_sys = 1'b1;
                                    sys_idx = 5'(fes_i386_pkg::SYS_RD_ONES);
                                end
                                6'o52, 6'o53, 6'o77: begin
                                    // FST and FSTP m64, FISTP m64: the probe
                                    // of the last byte, then the ROM's
                                    // dwords at 0 and 4.
                                    size = 2'd0;
                                    mbytes = 3'd1;
                                    moff = 7'd7;
                                    mkind = 2'd1;
                                    x87p = 2'(fes_i386_pkg::X87P_NONE);
                                    seq = fes_i386_pkg::SEQ_UCODE;
                                    upc = fes_i386_ucode_pkg::UC_FST8;
                                    eoi = 1'b0;
                                end
                                6'o37: begin
                                    // FSTP m80 (DB /7): the probe of the
                                    // last byte, then the ROM's dwords at 0
                                    // and 4 and its word at 8.
                                    size = 2'd0;
                                    mbytes = 3'd1;
                                    moff = 7'd9;
                                    mkind = 2'd1;
                                    x87p = 2'(fes_i386_pkg::X87P_NONE);
                                    seq = fes_i386_pkg::SEQ_UCODE;
                                    upc = fes_i386_ucode_pkg::UC_FST10;
                                    eoi = 1'b0;
                                end
                                default: begin
                                    // A form this build does not run (the
                                    // encodings no 387 defines),
                                    // stopped by known above. The offset
                                    // goes to AG, as the empty socket's
                                    // does, so the trace has the data
                                    // pointer.
                                    op = 5'd14;  // ALU_LEA
                                    lea = 1'b1;
                                end
                            endcase
                        end
                    end else if (reg_form) begin
                        if (b0 == 8'hdf && modrm == 8'he0) begin
                            op = 5'd9;  // ALU_MOV
                            size = 2'd1;
                            s1_valid = 1'b1;
                            d_valid = 1'b1;
                            imm = 32'h0000_ffff;
                        end else begin
                            cls = C_SPECIAL;
                            op = 5'd0;  // SPECIAL_NOP
                            if (!(b0 == 8'hdb && modrm >= 8'he0 && modrm <= 8'he4))
                                x87p = 2'(fes_i386_pkg::X87P_IP);
                        end
                    end else begin
                        op = 5'd9;  // ALU_MOV
                        size = 2'd2;
                        mbytes = 3'd4;
                        x87p = 2'(fes_i386_pkg::X87P_IPDP);
                        case ({b0[2:0], reg_f})
                            6'o17, 6'o57: begin
                                // FNSTCW (D9 /7), FNSTSW m16 (DD /7): FFFFh
                                size = 2'd1;
                                mbytes = 3'd2;
                                m_in_a = 1'b1;
                                mkind = 2'd2;
                                imm = 32'h0000_ffff;
                                x87p = 2'(fes_i386_pkg::X87P_NONE);
                            end
                            6'o16, 6'o56: begin
                                // FNSTENV (D9 /6), FNSAVE (DD /6): the control
                                // word's all ones, then the ROM
                                size = osz;
                                mbytes = 3'd0;
                                m_in_a = 1'b1;
                                mkind = 2'd2;
                                imm = 32'hffff_ffff;
                                x87p = 2'(fes_i386_pkg::X87P_NONE);
                                seq = fes_i386_pkg::SEQ_UCODE;
                                upc = b0[2] ? fes_i386_ucode_pkg::UC_FNSAVE : fes_i386_ucode_pkg::UC_FNSTENV;
                                eoi = 1'b0;
                            end
                            6'o14, 6'o54: begin
                                // FLDENV (D9 /4), FRSTOR (DD /4): the control
                                // word's load, then the ROM
                                size = osz;
                                mbytes = 3'd0;
                                mkind = 2'd1;
                                x87p = 2'(fes_i386_pkg::X87P_NONE);
                                seq = fes_i386_pkg::SEQ_UCODE;
                                upc = b0[2] ? fes_i386_ucode_pkg::UC_FRSTOR : fes_i386_ucode_pkg::UC_FLDENV;
                                eoi = 1'b0;
                            end
                            6'o15: begin
                                // FLDCW (D9 /5)
                                size = 2'd1;
                                mbytes = 3'd2;
                                mkind = 2'd1;
                                x87p = 2'(fes_i386_pkg::X87P_NONE);
                            end
                            6'o00, 6'o01, 6'o02, 6'o03, 6'o04, 6'o05, 6'o06, 6'o07, 6'o10,
                            6'o20, 6'o21, 6'o22, 6'o23, 6'o24, 6'o25, 6'o26, 6'o27, 6'o30:
                                // m32real arithmetic (D8), FLD m32real (D9 /0),
                                // m32int arithmetic (DA), FILD m32int (DB /0)
                                mkind = 2'd1;
                            6'o60, 6'o61, 6'o62, 6'o63, 6'o64, 6'o65, 6'o66, 6'o67, 6'o70: begin
                                // m16int arithmetic (DE), FILD m16int (DF /0)
                                size = 2'd1;
                                mbytes = 3'd2;
                                mkind = 2'd1;
                            end
                            6'o40, 6'o41, 6'o42, 6'o43, 6'o44, 6'o45, 6'o46, 6'o47, 6'o50, 6'o75: begin
                                // m64real arithmetic (DC), FLD m64real (DD /0),
                                // FILD m64int (DF /5): the dword at 4, then
                                // the ROM's at 0
                                mkind = 2'd1;
                                moff = 7'd4;
                                x87p = 2'(fes_i386_pkg::X87P_NONE);
                                seq = fes_i386_pkg::SEQ_UCODE;
                                upc = fes_i386_ucode_pkg::UC_FRD8;
                                eoi = 1'b0;
                            end
                            6'o35, 6'o74: begin
                                // FLD m80real (DB /5), FBLD (DF /4): the word
                                // at 8, then the ROM's dwords at 4 and 0
                                size = 2'd1;
                                mbytes = 3'd2;
                                mkind = 2'd1;
                                moff = 7'd8;
                                x87p = 2'(fes_i386_pkg::X87P_NONE);
                                seq = fes_i386_pkg::SEQ_UCODE;
                                upc = fes_i386_ucode_pkg::UC_FRD10;
                                eoi = 1'b0;
                            end
                            default: begin
                                // FST, FSTP, FIST, FISTP of every size,
                                // FBSTP and the reserved forms: no access,
                                // the offset from AG (LEA's)
                                op = 5'd14;  // ALU_LEA
                                lea = 1'b1;
                            end
                        endcase
                    end
                end
                8'h9b: begin
                    // WAIT: with no FPU a NOP, or #NM when MP and TS are
                    // both set (docs/i386-cpu-design.md, FPU). With a 387
                    // fitted it waits for BUSY# like an ESC, and does
                    // nothing else: the CPU's ERROR# is tied inactive on an
                    // AT board, so it never raises exception 16.
                    cls = C_SPECIAL;
                    op = 5'd0;  // SPECIAL_NOP
                    nm = wait_nm;
                    x87_insn = x87;
                    x87_wait = x87;
                end
                8'hf5, 8'b1111100?, 8'b1111101?, 8'b1111110?: begin
                    // CMC, CLC, STC, CLI, STI, CLD, STD
                    op = 5'd30;  // ALU_FLAGS
                    case (b0[3:0])
                        4'h8: imm = 32'd0;  // FLAG_CLC
                        4'h9: imm = 32'd1;  // FLAG_STC
                        4'ha: imm = 32'd3;  // FLAG_CLI
                        4'hb: imm = 32'd4;  // FLAG_STI
                        4'hc: imm = 32'd5;  // FLAG_CLD
                        4'hd: imm = 32'd6;  // FLAG_STD
                        default: imm = 32'd2;  // FLAG_CMC
                    endcase
                    rd_cf = b0 == 8'hf5;
                    wr_cf = b0 == 8'hf5 || b0[3:1] == 3'b100;
                end
                8'b1111011?: if (reg_f[2]) begin
                    // Group 3: MUL, IMUL (/4, /5), DIV, IDIV (/6, /7) of AL or eAX
                    // by r/m: EAX is src1 and the destination, r/m src2. A 16- or
                    // 32-bit form also writes EDX: the high half MUL keeps
                    // (SEQ_MUL), or DIV's remainder, after a LOAD uop that hands
                    // the unit EDX and carries the divide's op in imm (SEQ_DIV).
                    cls = reg_f[1] ? C_DIV : C_MUL;
                    op = {4'd0, reg_f[0]};  // MULDIV_UNSIGNED, MULDIV_SIGNED
                    mkind = reg_form ? 2'd0 : 2'd1;
                    size = b0[0] ? osz : 2'd0;
                    wr_cf = 1'b1;
                    wr_oszap = 1'b1;
                    s1_valid = 1'b1;
                    s2_valid = 1'b1;
                    s2_idx = b0[0] ? rm : {1'b0, rm[1:0]};
                    s2_hi8 = !b0[0] && rm[2];
                    d_valid = 1'b1;
                    if (b0[0]) begin
                        if (reg_f[1]) begin
                            op = 5'd5;  // MULDIV_LOAD
                            imm = {31'd0, reg_f[0]};
                            s1_idx = 3'd2;
                            d_valid = 1'b0;
                            wr_cf = 1'b0;
                            wr_oszap = 1'b0;
                            seq = fes_i386_pkg::SEQ_DIV;
                        end else begin
                            seq = fes_i386_pkg::SEQ_MUL;
                        end
                        eoi = 1'b0;
                    end
                end else begin
                    // Group 3: TEST r/m, imm (/0, /1); NOT; NEG.
                    op = reg_f[1] ? (reg_f[0] ? 5'd12 : 5'd13) : 5'd8;  // NEG, NOT, TEST
                    m_in_a = 1'b1;
                    mkind = reg_form ? 2'd0 : reg_f[1] ? 2'd3 : 2'd1;
                    lockable = reg_f[1];
                    size = b0[0] ? osz : 2'd0;
                    wr_cf = reg_f != 3'd2;
                    wr_oszap = reg_f != 3'd2;
                    s1_valid = 1'b1;
                    s1_idx = b0[0] ? rm : {1'b0, rm[1:0]};
                    s1_hi8 = !b0[0] && rm[2];
                    d_valid = reg_f[1];
                    d_idx = s1_idx;
                    d_hi8 = s1_hi8;
                    imm = b0[0] ? immz_m : imm8_m;
                end
                8'b1111111?: begin
                    if (b0[0] && reg_f == 3'd4) begin
                        // FFh /4: JMP r/m16/32; EX adds CS's base to the target EIP.
                        cls = C_BRANCH;
                        op = 5'd11;  // BR_JMP_INDIRECT
                        s2_valid = 1'b1;
                        s2_idx = rm;
                        mkind = reg_form ? 2'd0 : 2'd1;
                        cs_base = 1'b1;
                    end else if (b0[0] && reg_f == 3'd2) begin
                        // FFh /2: CALL r/m near: the target, zero-extended
                        // by operand size, into T1 (SEQ_CALLI)
                        op = 5'd15;  // ALU_MOVZX
                        size = 2'd2;
                        src_size = osz;
                        s2_valid = 1'b1;
                        s2_idx = rm;
                        mkind = reg_form ? 2'd0 : 2'd1;
                        mbytes = osz32 ? 3'd4 : 3'd2;
                        d_valid = 1'b1;
                        d_temp = 1'b1;
                        d_t1 = 1'b1;
                        seq = fes_i386_pkg::SEQ_CALLI;
                        eoi = 1'b0;
                    end else if (b0[0] && reg_f == 3'd6) begin
                        // FFh /6: PUSH r/m: a register as PUSH r; memory into
                        // T1, then its push (SEQ_PUSHM)
                        op = 5'd9;
                        if (reg_form) begin
                            s2_valid = 1'b1;
                            s2_idx = rm;
                            m_in_a = 1'b1;
                            mkind = 2'd2;
                            stk = fes_i386_pkg::STK_PUSH;
                        end else begin
                            size = 2'd2;
                            mbytes = osz32 ? 3'd4 : 3'd2;
                            mkind = 2'd1;
                            d_valid = 1'b1;
                            d_temp = 1'b1;
                            d_t1 = 1'b1;
                            seq = fes_i386_pkg::SEQ_PUSHM;
                            eoi = 1'b0;
                        end
                    end else if (b0[0] && (reg_f == 3'd3 || reg_f == 3'd5)) begin
                        // FFh /3, /5: CALL and JMP m16:16/32 (SEQ_CALLFM,
                        // SEQ_JMPFM). In protected mode the selector into T0,
                        // then the ROM.
                        undefined = reg_form;
                        fptr = 1'b1;
                        size = 2'd2;  // the temporaries' loads, unmerged
                        seg2_idx = 3'd1;
                        seg2_t = 1'b0;
                        seq = reg_f[2] ? fes_i386_pkg::SEQ_JMPFM : fes_i386_pkg::SEQ_CALLFM;
                    end else begin
                        // FEh /0 /1: INC, DEC r/m8; FFh /0 /1: INC, DEC r/m16/32.
                        // FEh /2-/7 and FFh /7 are #UD (the 386's decoder).
                        undefined = reg_f[2:1] != 2'b00;
                        op = reg_f[0] ? 5'd11 : 5'd10;
                        m_in_a = 1'b1;
                        mkind = reg_form ? 2'd0 : 2'd3;
                        lockable = 1'b1;
                        size = b0[0] ? osz : 2'd0;
                        rd_cf = 1'b1;
                        wr_oszap = 1'b1;
                        s1_valid = 1'b1;
                        s1_idx = b0[0] ? rm : {1'b0, rm[1:0]};
                        s1_hi8 = !b0[0] && rm[2];
                        d_valid = 1'b1;
                        d_idx = s1_idx;
                        d_hi8 = s1_hi8;
                    end
                end
                // The 386 defines every one-byte opcode, and FES builds
                // them all.
                default: known = 1'b0;
            endcase
        end else begin
            casez (op2)
                8'h00: begin
                    // Group 6, protected mode only. SLDT and STR (/0, /1) give
                    // LDTR's or TR's selector: a word to memory, a register
                    // zero-extended at a 32-bit size, as Bochs does. LLDT,
                    // LTR, VERR and VERW (/2-/5) put the selector, a word, in
                    // T0 for the ROM's routine. /6 and /7 are #UD.
                    undefined = !pm || reg_f[2:1] == 2'b11;
                    op = 5'd9;  // ALU_MOV
                    if (!reg_f[2] && !reg_f[1]) begin
                        size = reg_form ? osz : 2'd1;
                        m_in_a = 1'b1;
                        mkind = reg_form ? 2'd0 : 2'd2;
                        mbytes = 3'd2;
                        s1_valid = 1'b1;
                        s1_idx = rm;
                        d_valid = 1'b1;
                        d_idx = rm;
                        b_sys = 1'b1;
                        sys_idx = reg_f[0] ? 5'(fes_i386_pkg::SYS_RD_TR) : 5'(fes_i386_pkg::SYS_RD_LDTR);
                    end else begin
                        size = 2'd2;
                        mkind = reg_form ? 2'd0 : 2'd1;
                        mbytes = 3'd2;
                        s2_valid = 1'b1;
                        s2_idx = rm;
                        d_valid = 1'b1;
                        d_temp = 1'b1;
                        seq = fes_i386_pkg::SEQ_UCODE;
                        case (reg_f[1:0])
                            2'd2: upc = fes_i386_ucode_pkg::UC_PLLDT;
                            2'd3: upc = fes_i386_ucode_pkg::UC_PLTR;
                            2'd0: upc = fes_i386_ucode_pkg::UC_PVERR;
                            default: upc = fes_i386_ucode_pkg::UC_PVERW;
                        endcase
                        eoi = 1'b0;
                    end
                end
                8'h02, 8'h03: begin
                    // LAR (02h), LSL (03h) r, r/m16, protected mode only: the
                    // selector, a word, into T0, the register carried in src1
                    // for the ROM's routine.
                    undefined = !pm;
                    op = 5'd9;  // ALU_MOV
                    size = 2'd2;
                    mkind = reg_form ? 2'd0 : 2'd1;
                    mbytes = 3'd2;
                    s1_idx = reg_f;
                    s2_valid = 1'b1;
                    s2_idx = rm;
                    d_valid = 1'b1;
                    d_temp = 1'b1;
                    seq = fes_i386_pkg::SEQ_UCODE;
                    upc = op2[0] ? fes_i386_ucode_pkg::UC_PLSL : fes_i386_ucode_pkg::UC_PLAR;
                    eoi = 1'b0;
                end
                8'h01: begin
                    // Group 7. SGDT and SIDT (/0, /1) store the limit's word,
                    // then the ROM the base's dword 2 bytes on, all 32 bits
                    // whatever the operand size, as Bochs does. LGDT and
                    // LIDT (/2, /3) load the limit's word into T0, then the
                    // ROM the base into T1 and the table register's write.
                    // SMSW (/4) gives CR0's low word, or all of it to a
                    // 32-bit register as Bochs does; LMSW (/6) puts its word
                    // in T1 for the ROM's write of CR0. /5 and /7 are #UD;
                    // so are the tables' register forms.
                    op = 5'd9;  // ALU_MOV
                    case (reg_f)
                        3'd0, 3'd1: begin
                            undefined = reg_form;
                            size = 2'd1;
                            m_in_a = 1'b1;
                            mkind = 2'd2;
                            mbytes = 3'd2;
                            b_sys = 1'b1;
                            sys_idx = reg_f[0] ? 5'(fes_i386_pkg::SYS_RD_IDTL) : 5'(fes_i386_pkg::SYS_RD_GDTL);
                            seq = fes_i386_pkg::SEQ_UCODE;
                            upc = reg_f[0] ? fes_i386_ucode_pkg::UC_SIDT : fes_i386_ucode_pkg::UC_SGDT;
                            eoi = 1'b0;
                        end
                        3'd2, 3'd3: begin
                            undefined = reg_form;
                            size = 2'd2;
                            mkind = 2'd1;
                            mbytes = 3'd2;
                            d_valid = 1'b1;
                            d_temp = 1'b1;
                            seq = fes_i386_pkg::SEQ_UCODE;
                            upc = reg_f[0] ? fes_i386_ucode_pkg::UC_LIDT : fes_i386_ucode_pkg::UC_LGDT;
                            eoi = 1'b0;
                        end
                        3'd4: begin
                            size = reg_form ? osz : 2'd1;
                            m_in_a = 1'b1;
                            mkind = reg_form ? 2'd0 : 2'd2;
                            mbytes = 3'd2;
                            s1_valid = 1'b1;
                            s1_idx = rm;
                            d_valid = 1'b1;
                            d_idx = rm;
                            b_sys = 1'b1;
                            sys_idx = 5'(fes_i386_pkg::SYS_RD_CR0);
                        end
                        3'd6: begin
                            size = 2'd2;
                            mkind = reg_form ? 2'd0 : 2'd1;
                            mbytes = 3'd2;
                            s2_valid = 1'b1;
                            s2_idx = rm;
                            d_valid = 1'b1;
                            d_temp = 1'b1;
                            d_t1 = 1'b1;
                            seq = fes_i386_pkg::SEQ_UCODE;
                            upc = fes_i386_ucode_pkg::UC_LMSW;
                            eoi = 1'b0;
                        end
                        // INVLPG m (the i486 identity): both TLBs flushed at
                        // WB, a jump to the next instruction (SYSOP_INVLPG).
                        // The operand's address is not formed or checked: a
                        // 486 makes no access for it.
                        3'd7: if (I486) begin
                            undefined = reg_form;
                            cls = C_SYSTEM;
                            op = 5'(fes_i386_pkg::SYSOP_INVLPG);
                            branch = 1'b1;
                        end else undefined = 1'b1;
                        default: undefined = 1'b1;
                    endcase
                end
                8'h20, 8'h22: begin
                    // MOV r32, CRn (20h) and MOV CRn, r32 (22h): CR0, CR2 and
                    // CR3, the others #UD. The ModRM is a register form
                    // whatever its mod. A write puts the register in T1 for
                    // the ROM's write, which jumps to the next instruction.
                    undefined = !(reg_f == 3'd0 || reg_f == 3'd2 || reg_f == 3'd3);
                    op = 5'd9;  // ALU_MOV
                    size = 2'd2;
                    if (!op2[1]) begin
                        s1_valid = 1'b1;
                        s1_idx = rm;
                        d_valid = 1'b1;
                        d_idx = rm;
                        b_sys = 1'b1;
                        sys_idx = reg_f == 3'd0 ? 5'(fes_i386_pkg::SYS_RD_CR0)
                                : reg_f == 3'd2 ? 5'(fes_i386_pkg::SYS_RD_CR2) : 5'(fes_i386_pkg::SYS_RD_CR3);
                    end else begin
                        s2_valid = 1'b1;
                        s2_idx = rm;
                        d_valid = 1'b1;
                        d_temp = 1'b1;
                        d_t1 = 1'b1;
                        seq = fes_i386_pkg::SEQ_UCODE;
                        upc = reg_f == 3'd0 ? fes_i386_ucode_pkg::UC_WCR0
                            : reg_f == 3'd2 ? fes_i386_ucode_pkg::UC_WCR2 : fes_i386_ucode_pkg::UC_WCR3;
                        eoi = 1'b0;
                    end
                end
                8'h21, 8'h23: begin
                    // MOV r32, DRn (21h) and MOV DRn, r32 (23h): DR0-DR3, DR6
                    // and DR7, with DR4 as DR6 and DR5 as DR7. The ModRM is a
                    // register form whatever its mod. A write puts the
                    // register in T1 and the number in imm for the ROM's
                    // write, which jumps to the next instruction.
                    op = 5'd9;  // ALU_MOV
                    size = 2'd2;
                    if (!op2[1]) begin
                        s1_valid = 1'b1;
                        s1_idx = rm;
                        d_valid = 1'b1;
                        d_idx = rm;
                        b_sys = 1'b1;
                        sys_idx = !reg_f[2] ? 5'(5'(fes_i386_pkg::SYS_RD_DR0) + 5'(reg_f[1:0]))
                                : reg_f[0] ? 5'(fes_i386_pkg::SYS_RD_DR7) : 5'(fes_i386_pkg::SYS_RD_DR6);
                    end else begin
                        s2_valid = 1'b1;
                        s2_idx = rm;
                        d_valid = 1'b1;
                        d_temp = 1'b1;
                        d_t1 = 1'b1;
                        imm = {29'd0, reg_f};
                        seq = fes_i386_pkg::SEQ_UCODE;
                        upc = fes_i386_ucode_pkg::UC_WDR;
                        eoi = 1'b0;
                    end
                end
                8'h06: begin
                    // CLTS: CR0.TS cleared at WB, by a jump to the next
                    // instruction (SYSOP_CLTS). Real mode is CPL 0.
                    cls = C_SYSTEM;
                    op = 5'd0;  // SYSOP_CLTS
                    branch = 1'b1;
                end
                8'b1000????: begin
                    // Jcc rel16/32
                    cls = C_BRANCH;
                    op = 5'd0;  // BR_JCC
                    cond = op2[3:0];
                    rd_cf = 1'b1;
                    rd_oszap = 1'b1;
                    branch = 1'b1;
                    imm = relz2;
                end
                8'b1001????: begin
                    // SETcc r/m8
                    op = 5'd17;  // ALU_SETCC
                    m_in_a = 1'b1;
                    mkind = reg_form ? 2'd0 : 2'd2;
                    cond = op2[3:0];
                    size = 2'd0;
                    rd_cf = 1'b1;
                    rd_oszap = 1'b1;
                    s1_valid = 1'b1;
                    s1_idx = {1'b0, rm[1:0]};
                    s1_hi8 = rm[2];
                    d_valid = 1'b1;
                    d_idx = s1_idx;
                    d_hi8 = s1_hi8;
                end
                8'b1010?00?: begin
                    // PUSH FS (A0h), POP FS (A1h), PUSH GS (A8h), POP GS (A9h)
                    if (!op2[0]) begin
                        op = 5'd15;
                        src_size = 2'd1;
                        reads_seg = 1'b1;
                        seg_index = op2[3] ? 3'd5 : 3'd4;
                        m_in_a = 1'b1;
                        mkind = 2'd2;
                        mbytes = 3'd2;
                        stk = fes_i386_pkg::STK_PUSH;
                    end else begin
                        cls = C_SEGMENT;
                        op = 5'd0;
                        size = 2'd1;
                        mkind = 2'd1;
                        mbytes = 3'd2;   // the selector's word; ESP still steps by 4
                        d_valid = 1'b1;
                        d_seg = 1'b1;
                        d_idx = op2[3] ? 3'd5 : 3'd4;
                        stk = fes_i386_pkg::STK_POP;
                        pseg = pm;
                        seg2_idx = op2[3] ? 3'd5 : 3'd4;
                    end
                end
                8'b1010?10?: begin
                    // SHLD, SHRD r/m, r by imm8 (A4h, ACh) or by CL (A5h, ADh)
                    cls = C_SHIFT;
                    m_in_a = 1'b1;
                    mkind = reg_form ? 2'd0 : 2'd3;
                    op = op2[3] ? 5'd9 : 5'd8;  // SHIFT_SHRD, SHIFT_SHLD
                    wr_cf = 1'b1;
                    wr_oszap = 1'b1;
                    s1_valid = 1'b1;
                    s1_idx = rm;
                    s2_valid = 1'b1;
                    s2_idx = reg_f;
                    d_valid = 1'b1;
                    d_idx = rm;
                    count_cl = op2[0];
                    imm = imm8_m;
                end
                8'b10110010, 8'b1011010?: begin
                    // LSS (B2h), LFS (B4h), LGS (B5h): SEQ_LPTR
                    undefined = reg_form;
                    seg2_idx = op2[2] ? (op2[0] ? 3'd5 : 3'd4) : 3'd2;
                    lptr = 1'b1;
                end
                8'hba: begin
                    // BT, BTS, BTR, BTC r/m, imm8 (/4 to /7; /0 to /3 are
                    // #UD). BT writes nothing but flags. LOCK is valid on
                    // a read-modify-write: the others' memory form, as on the
                    // 386EX.
                    undefined = !reg_f[2];
                    case (reg_f[1:0])
                        2'd0: op = 5'd19;  // ALU_BT
                        2'd1: op = 5'd20;  // ALU_BTS
                        2'd2: op = 5'd21;  // ALU_BTR
                        default: op = 5'd22;  // ALU_BTC
                    endcase
                    m_in_a = 1'b1;
                    mkind = reg_form ? 2'd0 : reg_f[1:0] == 2'd0 ? 2'd1 : 2'd3;
                    lockable = reg_f[1:0] != 2'd0;
                    wr_cf = 1'b1;
                    wr_oszap = 1'b1;
                    s1_valid = 1'b1;
                    s1_idx = rm;
                    d_valid = reg_f[1:0] != 2'd0;
                    d_idx = rm;
                    imm = imm8_m;
                end
                8'b101??011: begin
                    // BT (A3h), BTS (ABh), BTR (B3h), BTC (BBh) r/m, r: the
                    // register numbers the bit. With a register operand,
                    // one uop. A memory operand's address moves by the
                    // register (SEQ_BTM): this uop puts that displacement in
                    // T1, and imm carries the bit test's op. LOCK is valid
                    // on BTS's, BTR's and BTC's memory form, as on the 386EX.
                    case (op2[4:3])
                        2'd0: op = 5'd19;  // ALU_BT
                        2'd1: op = 5'd20;  // ALU_BTS
                        2'd2: op = 5'd21;  // ALU_BTR
                        default: op = 5'd22;  // ALU_BTC
                    endcase
                    s2_valid = 1'b1;
                    s2_idx = reg_f;
                    if (reg_form) begin
                        wr_cf = 1'b1;
                        wr_oszap = 1'b1;
                        s1_valid = 1'b1;
                        s1_idx = rm;
                        d_valid = op2[4:3] != 2'd0;
                        d_idx = rm;
                    end else begin
                        op = 5'd18;  // ALU_BITDISP
                        size = 2'd2;
                        src_size = osz;
                        d_valid = 1'b1;
                        d_temp = 1'b1;
                        d_t1 = 1'b1;
                        lock_any = op2[4:3] != 2'd0;
                        imm = {30'd0, op2[4:3]};
                        seq = fes_i386_pkg::SEQ_BTM;
                        eoi = 1'b0;
                    end
                end
                8'b1011110?: begin
                    // BSF (BCh), BSR (BDh) r, r/m: src1 is the destination,
                    // whose value a source of 0 keeps
                    op = op2[0] ? 5'd24 : 5'd23;  // ALU_BSR, ALU_BSF
                    mkind = reg_form ? 2'd0 : 2'd1;
                    wr_cf = 1'b1;
                    wr_oszap = 1'b1;
                    s1_valid = 1'b1;
                    s1_idx = reg_f;
                    s2_valid = 1'b1;
                    s2_idx = rm;
                    d_valid = 1'b1;
                    d_idx = reg_f;
                end
                8'haf: begin
                    // IMUL r, r/m: the register is src1 and the destination
                    cls = C_MUL;
                    op = 5'd1;  // MULDIV_SIGNED
                    mkind = reg_form ? 2'd0 : 2'd1;
                    wr_cf = 1'b1;
                    wr_oszap = 1'b1;
                    s1_valid = 1'b1;
                    s1_idx = reg_f;
                    s2_valid = 1'b1;
                    s2_idx = rm;
                    d_valid = 1'b1;
                    d_idx = reg_f;
                end
                8'b1011?11?: begin
                    // MOVZX (B6h, B7h), MOVSX (BEh, BFh)
                    op = op2[3] ? 5'd16 : 5'd15;
                    mkind = reg_form ? 2'd0 : 2'd1;
                    mbytes = op2[0] ? 3'd2 : 3'd1;
                    src_size = op2[0] ? 2'd1 : 2'd0;
                    s1_valid = 1'b1;
                    s1_idx = reg_f;
                    s2_valid = 1'b1;
                    s2_idx = op2[0] ? rm : {1'b0, rm[1:0]};
                    s2_hi8 = !op2[0] && rm[2];
                    d_valid = 1'b1;
                    d_idx = reg_f;
                end
                8'h24, 8'h26: begin
                    // MOV r32, TRn (24h) and MOV TRn, r32 (26h), #1730:
                    // TR4-TR7, the others #UD. The ModRM is a register form
                    // whatever its mod, as the 386's decoder routes both
                    // forms of TR4-TR7 to 391 and 3B6 (decode2.txt 49, 4B,
                    // 5D, 5F). Each is a register that keeps what is
                    // written: TR6's TLB test command does nothing
                    // (docs/i386-cpu-design.md, Architecture). A write puts
                    // the register in T1 and 8 + the number in imm for the
                    // ROM's write (SYSOP_DR).
                    // The i486 identity adds TR3, storage only.
                    undefined = !reg_f[2] && !(I486 && reg_f == 3'd3);
                    op = 5'd9;  // ALU_MOV
                    size = 2'd2;
                    if (!op2[1]) begin
                        s1_valid = 1'b1;
                        s1_idx = rm;
                        d_valid = 1'b1;
                        d_idx = rm;
                        b_sys = 1'b1;
                        sys_idx = !reg_f[2] ? 5'(fes_i386_pkg::SYS_RD_TR3) : 5'(5'(fes_i386_pkg::SYS_RD_TR4) + 5'(reg_f[1:0]));
                    end else begin
                        s2_valid = 1'b1;
                        s2_idx = rm;
                        d_valid = 1'b1;
                        d_temp = 1'b1;
                        d_t1 = 1'b1;
                        imm = {28'd0, 1'b1, reg_f};
                        seq = fes_i386_pkg::SEQ_UCODE;
                        upc = fes_i386_ucode_pkg::UC_WDR;
                        eoi = 1'b0;
                    end
                end
                // ---- The i486 identity's instructions (#1962 slice 2). Each is #UD,
                // the 0Fh map's default, at I486 = 0.
                8'b11001???: if (I486) begin
                    // BSWAP r32 (C8h-CFh): EX's byte reversal of src1
                    // (SEGOP_BSWAP). With a 16-bit operand size, which the
                    // PRM leaves undefined, EX's operand is the low word, so
                    // the low word written is zero and the high word stays:
                    // what Bochs gives, and what later Intel and AMD parts
                    // were measured to do (no 486 measurement was found).
                    cls = C_SEGMENT;
                    op = 5'(fes_i386_pkg::SEGOP_BSWAP);
                    s1_valid = 1'b1;
                    s1_idx = op2[2:0];
                    d_valid = 1'b1;
                    d_idx = op2[2:0];
                end else undefined = 1'b1;
                8'b1100000?: if (I486) begin
                    // XADD r/m, r (C0h, C1h). Registers: XCHG's three XORs,
                    // then the ADD into r/m (SEQ_XADD), or the ADD alone when
                    // they are one register. Memory: r/m into T1, the
                    // read-modify-write ADD, then r from T1 (SEQ_XADDM),
                    // which LOCK may prefix.
                    size = op2[0] ? osz : 2'd0;
                    if (reg_form) begin
                        op = reg_f == rm ? 5'd0 : 5'd6;  // ALU_ADD, ALU_XOR
                        wr_cf = reg_f == rm;
                        wr_oszap = reg_f == rm;
                        s1_valid = 1'b1;
                        s1_idx = op2[0] ? rm : {1'b0, rm[1:0]};
                        s1_hi8 = !op2[0] && rm[2];
                        s2_valid = 1'b1;
                        s2_idx = op2[0] ? reg_f : {1'b0, reg_f[1:0]};
                        s2_hi8 = !op2[0] && reg_f[2];
                        d_valid = 1'b1;
                        d_idx = s1_idx;
                        d_hi8 = s1_hi8;
                        if (reg_f != rm) begin
                            seq = fes_i386_pkg::SEQ_XADD;
                            eoi = 1'b0;
                        end
                    end else begin
                        op = 5'd9;
                        size = 2'd2;  // T1's load, unmerged
                        mbytes = op2[0] ? (osz32 ? 3'd4 : 3'd2) : 3'd1;
                        mkind = 2'd1;
                        s1_idx = op2[0] ? reg_f : {1'b0, reg_f[1:0]};  // carried, unread
                        s1_hi8 = !op2[0] && reg_f[2];
                        d_valid = 1'b1;
                        d_temp = 1'b1;
                        d_t1 = 1'b1;
                        lock_any = 1'b1;
                        seq = fes_i386_pkg::SEQ_XADDM;
                        eoi = 1'b0;
                    end
                end else undefined = 1'b1;
                8'b1011000?: if (I486) begin
                    // CMPXCHG r/m, r (B0h, B1h). Registers: CMP eAX, r/m, then
                    // r/m from r where ZF is set and eAX from r/m where it is
                    // clear, each a select by the flags (SEQ_CMPX); the first
                    // uop carries r in its (unwritten) destination.
                    // Memory: r/m into T1, the CMP with T1, T1 from r where ZF
                    // is set, T1 stored back (a 486 always writes), eAX from
                    // T1 where ZF is clear (SEQ_CMPXM), which LOCK may prefix.
                    size = op2[0] ? osz : 2'd0;
                    if (reg_form) begin
                        op = 5'd7;  // ALU_CMP
                        wr_cf = 1'b1;
                        wr_oszap = 1'b1;
                        s1_valid = 1'b1;
                        s1_idx = 3'd0;
                        s2_valid = 1'b1;
                        s2_idx = op2[0] ? rm : {1'b0, rm[1:0]};
                        s2_hi8 = !op2[0] && rm[2];
                        d_idx = op2[0] ? reg_f : {1'b0, reg_f[1:0]};  // carried, unwritten
                        d_hi8 = !op2[0] && reg_f[2];
                        seq = fes_i386_pkg::SEQ_CMPX;
                        eoi = 1'b0;
                    end else begin
                        op = 5'd9;
                        size = 2'd2;
                        mbytes = op2[0] ? (osz32 ? 3'd4 : 3'd2) : 3'd1;
                        mkind = 2'd1;
                        s1_idx = op2[0] ? reg_f : {1'b0, reg_f[1:0]};  // carried, unread
                        s1_hi8 = !op2[0] && reg_f[2];
                        d_valid = 1'b1;
                        d_temp = 1'b1;
                        d_t1 = 1'b1;
                        lock_any = 1'b1;
                        seq = fes_i386_pkg::SEQ_CMPXM;
                        eoi = 1'b0;
                    end
                end else undefined = 1'b1;
                8'h08, 8'h09: if (I486) begin
                    // INVD, WBINVD (the i486 identity): CPL 0 only; nothing
                    // to do on caches that are coherent, so a NOP.
                    cls = C_SPECIAL;
                    op = 5'd0;  // SPECIAL_NOP
                end else undefined = 1'b1;
                8'ha2: if (I486) begin
                    // CPUID (the i486 identity): EBX, ECX, EDX, then EAX, each
                    // from EX's table by EAX's leaf (SEGOP_CPUID, SEQ_CPUID).
                    cls = C_SEGMENT;
                    op = 5'(fes_i386_pkg::SEGOP_CPUID);
                    size = 2'd2;
                    src_size = 2'd2;
                    s1_valid = 1'b1;
                    s1_idx = 3'd0;
                    d_valid = 1'b1;
                    d_idx = 3'd3;
                    imm = 32'd3;
                    seq = fes_i386_pkg::SEQ_CPUID;
                    eoi = 1'b0;
                end else undefined = 1'b1;
                // The 386 defines LOADALL (07h), which is not built: it
                // stops as FAULT_UNIMPLEMENTED. Every other encoding here
                // is #UD, XBTS and IBTS (A6h, A7h) included: the 386's
                // decoder sends them to its #UD entry (reenigne/
                // x86_microcode 80386 decoder23.txt, decode2.txt;
                // microcode_notes.txt 82B).
                8'h07: known = 1'b0;
                default: undefined = 1'b1;
            endcase
        end

        // IN or OUT at a CPL above IOPL (protected mode): its port into T5
        // (DX, or the imm8), then the ROM's check of the TSS's I/O
        // permission bitmap and the access, which fes_i386_seq makes from
        // this uop's ctl.cond (the direction), src_size (the size), src2 (DX)
        // and imm (the port).
        if (io_chk) begin
            cond = {2'b00, io};
            src_size = size;
            io = 2'(fes_i386_pkg::IO_NONE);
            op = 5'd9;  // ALU_MOV
            size = 2'd2;
            s1_valid = 1'b0;
            d_valid = 1'b1;
            d_temp = 1'b1;
            d_t1 = 1'b1;
            d_idx = 3'd4;  // T5
            seq = fes_i386_pkg::SEQ_UCODE;
            upc = fes_i386_ucode_pkg::UC_IOCHK;
            eoi = 1'b0;
        end

        // INS or OUTS under the bitmap: its first uop, a NOP, starts the
        // ROM's check, whose last uop starts the string (fes_i386_seq).
        if (io_str) begin
            seq = fes_i386_pkg::SEQ_UCODE;
            upc = fes_i386_ucode_pkg::UC_IOSTR;
        end

        // A far pointer's first uop: the selector's word into T0. LES and
        // its kin keep the register as the destination for the second.
        // In protected mode JMP m16:16/32 and LES and its kin go to the ROM
        // after it.
        if (lptr || fptr) begin
            op = 5'd9;  // ALU_MOV
            mkind = reg_form ? 2'd0 : 2'd1;
            mbytes = 3'd2;
            s1_valid = lptr;
            s1_idx = reg_f;
            d_valid = 1'b1;
            d_temp = 1'b1;
            d_idx = lptr ? reg_f : 3'd0;
            sel_part = 1'b1;
            if (lptr) seq = fes_i386_pkg::SEQ_LPTR;
            if (pm) begin
                seq = fes_i386_pkg::SEQ_UCODE;
                upc = lptr ? fes_i386_ucode_pkg::UC_PLPTR
                    : reg_f == 3'd3 ? fes_i386_ucode_pkg::UC_PCALLM : fes_i386_ucode_pkg::UC_PJMPM;
            end
            eoi = 1'b0;
        end

        // A protected-mode MOV Sreg or POP Sreg: the selector into T0, then
        // the ROM's descriptor read and load of segment seg2_idx. POP's slot
        // is read without moving ESP, which the ROM steps once the load has
        // passed its checks.
        if (pseg && !undefined) begin
            cls = C_ALU;
            op = 5'd9;  // ALU_MOV
            size = 2'd2;
            mbytes = 3'd2;  // the selector's word, whatever the move's size
            d_seg = 1'b0;
            d_temp = 1'b1;
            d_idx = 3'd0;
            if (stk == fes_i386_pkg::STK_POP) stk = fes_i386_pkg::STK_PEEK;
            seq = fes_i386_pkg::SEQ_UCODE;
            upc = stk != fes_i386_pkg::STK_NONE ? fes_i386_ucode_pkg::UC_PPOP : fes_i386_ucode_pkg::UC_PSEG;
            eoi = 1'b0;
        end

        // The memory operand replaces the register it stands for.
        if (mkind != 2'd0) begin
            if (m_in_a) begin
                s1_valid = 1'b0;
                s1_hi8 = 1'b0;
                d_valid = 1'b0;
                d_hi8 = 1'b0;
            end else begin
                s2_valid = 1'b0;
                s2_hi8 = 1'b0;
            end
        end
        if (enter) begin
            s1_valid = 1'b1;
            s1_idx = 3'd4;
        end
    end

    // ---- The address's displacement ---------------------------------------------
    logic [31:0] d8, d16, d32;
    assign d8 = {{24{byx[dpos][7]}}, byx[dpos]};
    assign d16 = {16'b0, byx[dpos + 3'd1], byx[dpos]};
    assign d32 = {byx[dpos + 3'd3], byx[dpos + 3'd2], byx[dpos + 3'd1], byx[dpos]};
    always_comb begin
        if (moffs) lea_disp = addr32 ? {by[4], by[3], by[2], by[1]} : {16'b0, by[2], by[1]};
        else if (xlat) lea_disp = 32'd0;
        else if (dlen == 3'd1) lea_disp = addr32 ? d8 : {16'b0, d8[15:0]};
        else if (dlen == 3'd2) lea_disp = d16;
        else if (dlen == 3'd4) lea_disp = d32;
        else lea_disp = 32'd0;
    end
    assign lea_early = osz == 2'd2;

    // ---- Faults and the uop ---------------------------------------------------
    // LOCK is checked before the 15-byte limit (Phase 0 divergence
    // lock-ud-before-length-gp), and before what is not built: a LOCK on
    // an instruction it cannot lock is #UD whatever the instruction, LOADALL
    // included (#1701).
    // Privilege, in protected mode: the instructions only CPL 0 runs (HLT,
    // CLTS, MOV to or from CRn, DRn and TRn, LGDT, LIDT, LMSW, LLDT, LTR) raise
    // #GP(0) at another CPL, and CLI and STI at a CPL above IOPL, each
    // before its operands, as Bochs checks them, after LOCK's and the
    // form's #UD. An I/O instruction at a CPL above IOPL asks the TSS's I/O
    // permission bitmap (io_chk, io_str). In V86 mode (CPL 3) below IOPL
    // 3, PUSHF, POPF, INT n, IRET and a LOCK prefix raise #GP(0) there too
    // (v86_gp), before any operand: the 386's microcode tests IOPL at each
    // one's V86 entry before its stack access (80386 microcode_notes.txt,
    // 7F9-7FF). Bochs pops POPF first, and runs a LOCK: the lockstep's
    // v86-iopl rule lets the RTL's #GP stand.
    // IOPL changes only
    // at CPL 0, where it gates nothing here, and reaching another CPL
    // flushes, so the IOPL D sees is the instruction's.
    // A MOV to or from DRn with DR7.GD set raises #DB before its CPL check,
    // as Bochs's MOV_DdRd and MOV_RdDd do. Only a DR7 write or #DB's
    // delivery changes GD, each flushing what follows it.
    logic       priv_op, cpl_gp, v86_gp, gd_db;
    logic [4:0] fault;
    logic       lock_ok;
    assign priv_op = two ? op2 == 8'h06 || op2[7:2] == 6'b001000 || op2 == 8'h24 || op2 == 8'h26
                         || I486 && (op2 == 8'h08 || op2 == 8'h09 || op2 == 8'h01 && reg_f == 3'd7)
                         || op2 == 8'h00 && reg_f[2:1] == 2'b01 || op2 == 8'h01 && (reg_f[2:1] == 2'b01 || reg_f == 3'd6)
                         : b0 == 8'hf4;
    assign v86_gp = vm && iopl != 2'd3 && (!two && (b0 == 8'h9c || b0 == 8'h9d || b0 == 8'hcd || b0 == 8'hcf) || q.prefixes.lock);
    assign cpl_gp = pe && (cpl != 2'd0 && priv_op || cpl > iopl && !two && b0[7:1] == 7'b1111101) || v86_gp;
    assign gd_db = dr_gd && two && op2[7:2] == 6'b001000 && op2[0];
    assign lock_ok = lockable && !reg_form || lock_any;
    assign x87_part = {4'b0, moff[3:2]};
    assign fault = q.prefixes.lock && !lock_ok ? 5'(fes_i386_pkg::FAULT_UD)
                 : !known && !cpl_gp ? 5'(fes_i386_pkg::FAULT_UNIMPLEMENTED)
                 : undefined ? 5'(fes_i386_pkg::FAULT_UD)
                 : q.too_long ? 5'(fes_i386_pkg::FAULT_GP0)
                 : gd_db ? 5'(fes_i386_pkg::FAULT_DB)
                 : cpl_gp ? 5'(fes_i386_pkg::FAULT_GP0)
                 : nm ? 5'(fes_i386_pkg::FAULT_NM) : 5'(fes_i386_pkg::FAULT_NONE);
    assign stop = fault != 5'd0 || (cls == C_SPECIAL && op == 5'd1);

    uop_t u;
    assign u.seg2 = seg2 && fault == 5'd0;
    assign u.seg2_idx = seg2_idx;
    assign u.seg2_t = seg2_t;
    assign wseg = (u.dst.valid && d_seg ? 6'(1) << d_idx : 6'd0) | (u.seg2 ? 6'(1) << seg2_idx : 6'd0);
    // A far pointer's selector follows its offset.
    // INT3, INT n and INTO carry the vector's entry, vector * 4, here.
    assign far_sel = ivt || gdesc || eoi_taken ? {6'd0, vec, 2'b00} : osz32 ? {by[6], by[5]} : {by[4], by[3]};
    assign u.probe = probe;
    assign u.eoi_taken = eoi_taken;
    // A string's elements and their steps come from fes_i386_seq.
    assign u.str_si = 1'b0;
    assign u.str_di = 1'b0;
    assign u.str_cx = 1'b0;
    assign u.str_down = 1'b0;
    assign u.st2 = 1'b0;
    assign u.rep_stop = 2'd0;
    assign u.io = io;
    assign u.iret = 1'b0;
    assign u.bound = 1'b0;
    // A protected-mode segment load's descriptor accesses come from the ROM;
    // INT n's and INT3's first uop reads the gate's low dword.
    assign u.desc = gdesc ? 4'(fes_i386_pkg::DESC_IDT_LO) : 4'd0;
    assign u.x87p = x87p;
    assign u.hold = 1'b0;
    assign u.xfer = 1'b0;
    assign u.nstk = 1'b0;
    assign u.sflt = 2'(fes_i386_pkg::SFLT_GP);
    assign u.segchk = 5'd0;
    assign u.nwrap = nwrap;
    assign u.v86 = 1'b0;
    assign u.ntchk = b0 == 8'hcf && pm;
    assign u.ntset = b0 == 8'hcf && pm && nt;
    assign u.ice = ice && fault == 5'd0;
    assign u.tcom = 1'b0;
    assign u.tscpl = 1'b0;
    assign u.seg2_pm = 1'b0;
    assign u.shadow = 1'b0;
    assign u.bound_pair = b0 == 8'h62 && !reg_form;
    assign u.sp_add = 1'b0;
    assign u.sp_write = stk != fes_i386_pkg::STK_NONE && stk != fes_i386_pkg::STK_PEEK && stk != fes_i386_pkg::STK_PROBE;
    assign u.cls = fes_i386_pkg::uop_class_e'(cls);
    assign u.op = op;
    assign u.src1.valid = s1_valid;
    assign u.src1.space = fes_i386_pkg::RS_GPR;
    assign u.src1.index = {1'b0, s1_idx};
    assign u.src1.hi8 = s1_hi8;
    assign u.src2.valid = s2_valid;
    assign u.src2.space = fes_i386_pkg::RS_GPR;
    assign u.src2.index = {1'b0, s2_idx};
    assign u.src2.hi8 = s2_hi8;
    assign u.dst.valid = d_valid && fault == 5'd0;
    assign u.dst.space = d_seg ? fes_i386_pkg::RS_SEG : d_temp ? fes_i386_pkg::RS_TEMP : fes_i386_pkg::RS_GPR;
    assign u.dst.index = {d_t1, d_idx};
    assign u.dst.hi8 = d_hi8;
    assign u.size = fes_i386_pkg::size_e'(size);
    assign u.src_size = fes_i386_pkg::size_e'(src_size);
    assign u.count_cl = count_cl;
    assign u.imm = imm;
    assign u.mem.kind = fes_i386_pkg::mem_kind_e'(mkind);
    assign u.mem.bytes = mbytes != 3'd0 ? 4'(mbytes) : size == 2'd0 ? 4'd1 : size == 2'd1 ? 4'd2 : 4'd4;
    // A direct offset, XLAT's [BX + AL] or a string's ESI and EDI has no BP
    // base, whatever byte 1 looks like as a ModRM.
    assign direct = ivt || gdesc || moffs || strop;
    assign m_seg = q.prefixes.seg_valid ? q.prefixes.seg
                 : stack && !direct && !xlat ? 3'(fes_i386_pkg::SEG_SS) : 3'(fes_i386_pkg::SEG_DS);
    assign u.mem.seg = stk != fes_i386_pkg::STK_NONE ? fes_i386_pkg::SEG_SS : fes_i386_pkg::seg_e'(m_seg);
    assign u.mem.base = '0;
    assign u.mem.index = '0;
    assign u.mem.scale = 2'd0;
    assign u.mem.disp = lea_disp;
    assign u.mem.addr32 = addr32;
    assign u.mem.lock = q.prefixes.lock;
    assign u.mem.system = ivt || gdesc;
    assign u.mem.in_a = m_in_a;
    assign u.flags.read.cf = rd_cf;
    assign u.flags.read.oszap = rd_oszap;
    assign u.flags.write.cf = wr_cf;
    assign u.flags.write.oszap = wr_oszap;
    assign u.ctl.cond = cond;
    assign u.ctl.predict_taken = 1'b0;
    assign u.ctl.end_of_instruction = eoi;
    assign u.ctl.ilen = q.length;
    assign u.ctl.fault = fes_i386_pkg::fault_e'(fault);
    assign u.ctl.why = fes_i386_pkg::WHY_ENCODING;
    assign uop = u;
endmodule

// SPDX-License-Identifier: MIT
// Fork of cores/fes-common/rtl/i386/fes_i386_x87.sv at b549d4ffc.
// DE25 i486DX fork. A two- or four-entry issue queue feeds the original
// executor. Each D8 operation keeps its physical destination tag, allowing
// committed FXCH and ordinary FLD m32 to change the stack while it runs.
// The CPU-visible legacy interface and its conservative sequencer follow.
// The 387-compatible unit inside fes_i386_cpu (docs/i386-cpu-design.md,
// "x87"; the plan in docs/validation/2026-11-12-i386-x87-plan). This is the
// x87 phase's slices 2 and 3.
//
// Slice 2 built the unit's state, its interface to the CPU, the AT board's
// error path, the loads and stores with their conversions, FXCH, the
// constants, FCHS, FABS, FTST, FXAM and the stack faults. Slice 3 adds the
// arithmetic: add, subtract and reverse subtract with their integer, ST(i)
// and popping forms, multiply, the ordered and unordered compares, FRNDINT,
// FSCALE and FXTRACT, under precision as well as rounding control, with
// every exception they raise. Divide, square root and the remainders are
// slice 4's, and the transcendentals and BCD slice 5's: a form a later slice
// builds raises FAULT_UNIMPLEMENTED (unimpl), which is how the build stops
// at an instruction it does not run.
//
// Sources, which the plan record lists in full:
//   387 PRM  Intel 80387 Programmer's Reference Manual 231917-001 (1987):
//            section 2 (the registers, the tag, status and control words),
//            section 3.1.7 (the operand rules and the exceptions), section
//            4.8.1 and Appendix C.1 (the RESET state), Appendix F.1-F.2 (the
//            PC/AT interface: ERROR# into IRQ 13 through a latch that holds
//            BUSY#, port F0h clearing it).
//   HRM      Intel 80386 Hardware Reference Manual (1987) section 5.1: the
//            386 waits for BUSY# before every ESC instruction except FNINIT
//            and FNCLEX.
//   386 PRM  Intel 386 DX Programmer's Reference Manual 230985-003: the
//            instruction set's x87 entries and section 11.
//
// The design, from the plan and Deano's decisions on #1768:
//
// - **Integrated, not a coprocessor bus.** The unit sits in the CPU and
//   keeps every behaviour software can see of a 387 on an AT board. There is
//   no 800000F8h bus and no ERROR# pin into the CPU: an unmasked exception
//   sets the status word's ES, which is IRQ 13's level, and latches BUSY#.
//
// - **The identity.** With `present` clear the unit answers nothing and the
//   CPU takes exactly its empty-socket path (fes_i386_decode), so the
//   i386dx+387 identity is a machine setting and the no-387 behaviour stays
//   selectable per title.
//
// - **One ESC instruction in flight.** The CPU's issue interlock holds an
//   ESC uop in D while an older ESC has not retired (fes_i386_cpu, x87_busy),
//   so the register stack a store reads is always committed state and a
//   squashed instruction leaves nothing to undo. Every architectural change
//   this unit makes happens at the instruction's commit (`wb_last`), in
//   program order, as the x87 pointers already do.
//
// - **BUSY# is a hold in D, and there are two of them.** An ESC waits on
//   the board's BUSY# latch, and it waits on the unit's own work. They are
//   separate, and only the first is what the HRM calls the BUSY# wait.
//   While the latch is set, every ESC but FNINIT and FNCLEX, and WAIT,
//   holds before it runs (`hold`), after #NM and #UD. A write to port F0h
//   clears the latch, F1h resets the unit. The no-wait forms (FNSTSW,
//   FNSTCW, FNSTENV, FNSAVE) skip only the pending-error check, not the
//   wait for BUSY#, so they hold too: the 387 PRM's Appendix F.1 list that
//   leaves FSETPM out is the 286/287 AT's, and the HRM's rule is the one a
//   386 follows (slice 0's `fsetpm` case). **FNINIT and FNCLEX skip the
//   latch and nothing else: they still wait for the unit's work**, because
//   this unit cannot abort an operation in flight. See `hold` below for why
//   that is a decision and what it costs.
//
// - **The tag word is derived.** The unit keeps one empty bit a register and
//   reads the other three classes (valid, zero, special) out of the value,
//   which is what FNSTENV stores and what the oracle's accessor compares
//   ("empty stays empty, any other from the value", bochs_oracle.cpp). A
//   387 keeps the tag word itself, so an FLDENV whose tags disagree with its
//   registers reads back differently; divergences.toml records it.
//
// - **One shifter, written as a product.** A left shift by n is the low
//   half of the significand times 2^n, and a right shift by n the high half
//   of the significand times 2^(64-n), with the low half as the sticky bit.
//   Every step that shifts goes through S_SHIFT and S_MUL and returns to
//   the state `sh_ret` names. fes_i386_x87 does this on its multiplier; the
//   arithmetic here is fes_x87_core's, so the only multiplicand left is a
//   power of two and the product is one 128-bit left shift (`mul_p`).
//
// The 80-bit value this unit stores is {sign, exponent[14:0],
// significand[63:0]}, the memory format, and its value is
// significand * 2^(exponent - 16383 - 63) with the significand's bit 63 set
// for a normal number.

// The unit. Its interface to the CPU is per-uop, because an ESC instruction
// with a memory operand is several uops (fes_i386_decode and the microcode
// loops the no-387 forms already use):
//   - `iss` is an ESC uop at the head of D, with `iss_first` on the
//     instruction's first and `iss_last` on its last, and `iss_part` the part
//     or field it moves. `hold` keeps it in D: the board's latch is set, or
//     the unit is not ready to answer. A form a later slice builds never
//     reaches the unit, because fes_i386_decode stops the instruction as not
//     built through the same x87_decode.
//   - a store uop takes its value from `sval` in EX, which the unit holds
//     stable until the instruction commits; `nx` says an unmasked exception
//     other than precision means the access must not be made (mem_held).
//   - `wb` is a uop's commit, with `wb_val` a load's value and `wb_part` its
//     part; `wb_last` commits the instruction, which is when every
//     architectural change this unit makes happens.
//   - `flush` drops an instruction the pipeline squashed.
// A load's operation finishes after the instruction retires, as a real 387's
// does with BUSY# still active: nothing the CPU does depends on it, and the
// next ESC holds in D until the unit is idle.
module fes_i486dx_x87 #(parameter int QUEUE_DEPTH = 2) (
    input  logic        clk,
    input  logic        reset,
    input  logic        present,     // the i386dx+387 identity
    // The AT board's coprocessor controls (IBM PC AT Technical Reference,
    // "NMI and Coprocessor Controls"), which the machine decodes and the CPU
    // passes through: a write to F0h clears the latched BUSY#, one to F1h
    // resets the unit.
    input  logic        f0,
    input  logic        f1,
    output logic        error,       // ERROR#: the status word's ES, IRQ 13's level
    output logic        latched,     // the board's BUSY# latch
    // Issue, from D.
    input  logic        iss,
    input  logic        iss_wait,    // the uop is WAIT (9Bh), not an ESC
    input  logic [10:0] iss_op,      // {ESC's low three bits, the ModRM byte}
    input  logic [2:0]  iss_fmt,     // the memory operand's format (FMT_*)
    input  logic        iss_first,
    input  logic        iss_fire,    // ... and the uop issues this cycle (the CPU's issue)
    input  logic        iss_last,
    input  logic [5:0]  iss_part,
    output logic        hold,
    output logic [31:0] sval,
    output logic        nx,
    // Commit, at WB.
    input  logic        wb,
    input  logic        wb_last,
    input  logic [31:0] wb_val,
    input  logic [5:0]  wb_part,
    input  logic        flush,
    // FLDENV and FRSTOR load the last instruction's opcode out of the
    // environment, where the CPU finds it: the real-mode layouts carry it
    // beside the instruction pointer's high bits and the 32-bit protected
    // one beside the code selector, while the 16-bit protected layout has
    // no room for it and leaves it zero (387 PRM, the FLDENV layouts).
    input  logic        wb_opcode_set,
    input  logic [10:0] wb_opcode,
    // The state the CPU and the bench read.
    output logic [15:0] cw_o,
    output logic [15:0] sw_o,
    output logic [15:0] tw_o,
    output logic [10:0] opcode_o,
    output logic        busy_o,
    // The sequencer's state, for the unit's own bench and the CPU's trace;
    // nothing in the machine reads it, so the fit trims the wires.
    // Six bits, not five: slice 4 took the sequencer past 31 states, and a
    // truncated trace reported Q_SEED as a low-numbered slice-2 state --
    // wrong precisely while diagnosing the new square-root path. Codex
    // found it on PR #1889.
    output logic [5:0]  trace_seq,
    // FINIT clears the x87 pointers as well as the words (387 PRM, FINIT),
    // and the CPU keeps them, so the unit says when: in the cycle FNINIT
    // commits, or FNSAVE, which leaves the unit as FINIT does. It is in
    // that cycle and not the one after, because the CPU keeps the pointers
    // in its commit block.
    output logic        clr_pointers,
    // The eight physical registers, which the bench reads through the CPU's
    // arch_* outputs to build the oracle's X87State; nothing in the machine
    // uses them, so the seal's fit trims the wires.
    output logic [639:0] regs_o
);
    import fes_i386_pkg::*;

    // ---- The value classes (387 PRM section 3.1.7). ----
    // A pseudo-denormal (exponent 0 with the significand's bit 63 set) is a
    // denormal whose exponent reads as 1; an unnormal (a non-zero exponent
    // with bit 63 clear), a pseudo-NaN and a pseudo-infinity are the
    // unsupported formats, which raise invalid when an operation uses them.
    typedef enum logic [2:0] { C_ZERO, C_DEN, C_NORM, C_INF, C_QNAN, C_SNAN, C_UNSUP, C_EMPTY } cls_e;
    function automatic cls_e class_of(input logic [79:0] v, input logic empty);
        logic [14:0] e;
        logic [63:0] s;
        e = v[78:64];
        s = v[63:0];
        if (empty) class_of = C_EMPTY;
        else if (e == 15'd0) class_of = s == 64'd0 ? C_ZERO : C_DEN;
        else if (e == 15'h7fff) begin
            if (!s[63]) class_of = C_UNSUP;
            else if (s[62:0] == 63'd0) class_of = C_INF;
            else class_of = s[62] ? C_QNAN : C_SNAN;
        end else class_of = s[63] ? C_NORM : C_UNSUP;
    endfunction
    // The two tag bits FNSTENV stores: 00 valid, 01 zero, 10 special, 11
    // empty, which the oracle's accessor computes the same way.
    function automatic logic [1:0] tag_of(input cls_e c);
        tag_of = c == C_EMPTY ? 2'b11 : c == C_ZERO ? 2'b01 : c == C_NORM ? 2'b00 : 2'b10;
    endfunction
    // The quiet NaN a masked invalid operation delivers, "real indefinite"
    // (387 PRM, Table 3.4): the sign set, every exponent bit set and the
    // significand 1100...0.
    localparam logic [79:0] INDEFINITE = {1'b1, 15'h7fff, 1'b1, 1'b1, 62'd0};

    // ---- The control, status and tag words. ----
    // The status word's bits: 15 B, 14 C3, 13-11 TOP, 10 C2, 9 C1, 8 C0,
    // 7 ES, 6 SF, 5-0 PE UE OE ZE DE IE (387 PRM section 2.4).
    logic [15:0] cw;
    logic [5:0]  fl;      // the six exception flags, PE UE OE ZE DE IE
    logic        sf;
    logic [3:0]  cc;      // C3 C2 C1 C0
    logic [2:0]  top;
    logic [10:0] opcode;
    logic [7:0]  empty;   // one bit a physical register
    logic [1:0]  rc, pc;  // the control word's rounding and precision fields
    assign rc = cw[11:10];
    assign pc = cw[9:8];
    // ES is the exception summary: any flag that is not masked. It is not a
    // bit of its own, so it follows every change to the flags and to the
    // control word -- an exception sets it, FNCLEX and FNINIT clear it with
    // the flags, FLDCW, FLDENV and FRSTOR recompute it, and FNSTENV clears
    // it by masking everything. That is how the oracle has it: Bochs
    // re-evaluates `status & ~control & exceptions` at each of those and
    // sets or clears ES and B together (`clear_unmasked_fpu_exception`,
    // called from its FLDENV, FNINIT, FNCLEX and FNSTENV). B mirrors ES on
    // a 387 (387 PRM Appendix C.1, where RESET leaves both set, with IM
    // clear and IE set).
    logic es;
    assign es = |(fl & ~cw[5:0]);
    assign sw_o = {es, cc[3], top, cc[2], cc[1], cc[0], es, sf, fl};
    assign cw_o = cw;
    assign opcode_o = opcode;
    // The tag word: the empty bit a register's own writes keep, and the two
    // class bits the write stored with it, so the word costs no read of the
    // stack (fes_i386_x87's header, "The tag word is derived").
    // Reset leaves them at 01, zero, which is the class of the zeroed
    // memory the stack powers up with, so an FLDENV whose tag word marks a
    // register that has never been written reads back a settled tag rather
    // than whatever the block held.
    // Logical slots retain the architected TOP and empty-bit numbering.
    // A slot names one of eight physical value/tag cells. A successful FXCH
    // between nonempty slots permutes two 3-bit names without reading data.
    localparam int N_PHYS = 16;
    localparam int P_BITS = $clog2(N_PHYS);
    typedef logic [P_BITS-1:0] ptag_t;
    ptag_t reg_name [0:7];
    logic [1:0] cls_bits [0:N_PHYS-1];
    logic [N_PHYS-1:0] narrow24_bits;
    always_comb begin
        tw_o = 16'd0;
        for (int n = 0; n < 8; n++) tw_o[2*n +: 2] = empty[n] ? 2'b11 : cls_bits[reg_name[n]];
    end
    assign error = present && es;

    // ---- The register stack. ----
    // Sixteen 80-bit physical registers (eight architectural slots via
    // reg_name[]). Keep exactly one synchronous read and write port per
    // copy so Yosys/Quartus infer MLABs rather than flip-flops.
    logic [79:0] rf_a [0:N_PHYS-1];
    logic [79:0] rf_b [0:N_PHYS-1];
    logic [79:0] rf_q [0:7];   // the values the tag word and the bench read
    logic [2:0]  ra_idx, rb_idx, rw_idx;
    logic [2:0]  ra_live;     // the index ra_val holds, a cycle behind ra_idx
    logic        rw_en;
    logic [79:0] rw_val;
    logic [79:0] ra_val_mem, ra_val, rb_val;
    logic        ra_use_wb, pre_take_use_wb;
    logic tag_override;
    ptag_t write_tag, physical_write;
    assign physical_write = tag_override ? write_tag : reg_name[rw_idx];
    // Overlapped fast-pipe read/write port mux signals (driven below).
    logic        rf_wr_en;
    ptag_t       rf_wr_tag, ra_ptag, rb_ptag;
    logic [79:0] rf_wr_val;
    logic        p4_rf_wr;
    ptag_t       p4_rf_tag;
    logic [79:0] p4_rf_val;
    logic        pipe_rf_rd_en;
    ptag_t       pipe_rf_ra_tag, pipe_rf_rb_tag;
    ptag_t       h_free_tag;
    logic [79:0] q_push_val;
    assign ra_ptag = pipe_rf_rd_en ? pipe_rf_ra_tag
                   : pre_take ? (drain_q_swap ? reg_name[q_swap_slot]
                               : drain_q_fstp0 ? reg_name[top + 3'd1]
                               : reg_name[top])
                   : (seq == S_IDLE && take && val_form) ? reg_name[spec_top]
                   : reg_name[ra_idx];
    assign rb_ptag = pipe_rf_rd_en ? pipe_rf_rb_tag : reg_name[rb_idx];
    assign rf_wr_en  = p4_rf_wr || (p1_pass_wb && p1.wr_en) || q_push || rw_en;
    assign rf_wr_tag = p4_rf_wr ? p4_rf_tag : ((p1_pass_wb && p1.wr_en) ? p1.tag : (q_push ? h_free_tag : physical_write));
    assign rf_wr_val = p4_rf_wr ? p4_rf_val : ((p1_pass_wb && p1.wr_en) ? p1_pass_val : (q_push ? q_push_val : rw_val));
    assign pre_take_use_wb = pre_take && (
           drain_q_push
        || (drain_p4 && p4_rf_wr && (p4_rf_tag == reg_name[top]))
        || (drain_p1_done && p1_pass_wb && p1.wr_en && (p1.tag == reg_name[top]))
    );
    assign ra_val = ra_use_wb ? wb_reg_val : ra_val_mem;
    always_ff @(posedge clk) begin
        if (!(p1_valid && !p1.is_scalar && (rnd_stall || mul_stall))) begin
            ra_val_mem <= rf_a[ra_ptag];
            rb_val     <= rf_b[rb_ptag];
        end
        if (reset || f1)
            ra_use_wb <= 1'b0;
        else if (!(p1_valid && !p1.is_scalar && (rnd_stall || mul_stall)))
            ra_use_wb <= pre_take_use_wb;
        ra_live <= ra_idx;
        if (reset) begin
            for (int n = 0; n < N_PHYS; n++) cls_bits[n] <= 2'b01;
            narrow24_bits <= '1;
        end else if (rf_wr_en) begin
            rf_a[rf_wr_tag] <= rf_wr_val;
            rf_b[rf_wr_tag] <= rf_wr_val;
            cls_bits[rf_wr_tag] <= tag_of(class_of(rf_wr_val, 1'b0));
            narrow24_bits[rf_wr_tag] <= (rf_wr_val[39:0] == 40'd0);
        end
    end
    always_comb for (int n = 0; n < 8; n++) rf_q[n] = rf_a[reg_name[n]];
    always_comb for (int n = 0; n < 8; n++) regs_o[80*n +: 80] = rf_a[reg_name[n]];

    // ---- Shifts. ----
    // `mul_p` is sh_src times 2^sh_pow: a left shift by n is its low half
    // with sh_pow = n, and a right shift by n its high half with sh_pow =
    // 64 - n and the low half as the sticky bit. n is 1 to 63; 0 needs no
    // shift and 64 or more leaves nothing but the sticky bit. S_SHIFT
    // settles sh_pow and raises `mul_start`, which loads the product, and
    // `mul_done` comes four clocks after `mul_start`, the time
    // fes_i386_x87's multiply takes, so the two units' sequencers keep the
    // same timing. The product holds until the next shift.
    logic         mul_start;
    logic         mul_done;
    logic [127:0] mul_p;
    logic [3:0]   mul_v;
    logic [63:0]  sh_src;
    logic [5:0]   sh_pow;
    always_ff @(posedge clk) begin
        mul_v <= reset ? 4'd0 : {mul_v[2:0], mul_start};
        if (mul_start) mul_p <= {64'd0, sh_src} << sh_pow;
    end
    assign mul_done = mul_v[0];

    // The leading-zero count of a 64-bit magnitude (64 when it is zero).
    function automatic logic [6:0] clz64(input logic [63:0] v);
        clz64 = 7'd64;
        for (int n = 0; n < 64; n++) if (v[n]) clz64 = 7'(63 - n);
    endfunction

    // Rounding under the control word's RC field (387 PRM section 2.3.2).
    // The position is one of four, so the shift is a mux: 0 and 1 for an
    // integer store, 11 for a 64-bit real and 40 for a 32-bit one. `sticky`
    // already holds the bits an earlier shift dropped. Round to nearest
    // breaks a tie to even; round down and round up go by the sign.
    localparam logic [1:0] P_0 = 2'd0, P_1 = 2'd1, P_11 = 2'd2, P_40 = 2'd3;
    function automatic logic [66:0] round_sel(input logic [64:0] m, input logic [1:0] sel,
                                              input logic sticky, input logic sign, input logic [1:0] mode);
        logic [64:0] q;
        logic        r, s, inc;
        case (sel)
            P_0: begin q = m; r = 1'b0; s = sticky; end
            P_1: begin q = {1'b0, m[64:1]}; r = m[0]; s = sticky; end
            P_11: begin q = {11'd0, m[64:11]}; r = m[10]; s = sticky || |m[9:0]; end
            default: begin q = {40'd0, m[64:40]}; r = m[39]; s = sticky || |m[38:0]; end
        endcase
        case (mode)
            2'd0: inc = r && (s || q[0]);
            2'd1: inc = sign && (r || s);
            2'd2: inc = !sign && (r || s);
            default: inc = 1'b0;
        endcase
        // The rounded magnitude, whether it is inexact, and whether the
        // rounding took it away from zero (C1).
        round_sel = {inc, r || s, inc ? q + 65'd1 : q};
    endfunction

    // ---- Rounding to the destination's precision (387 PRM section 2.3.2). ----
    // The arithmetic rounds its 64-bit significand at the bit the control
    // word's PC field names -- bit 0 for the extended format (PC 11), bit 11
    // for the 53-bit (PC 10) and bit 40 for the 24-bit (PC 00) -- and clears
    // the bits below it, which is what a destination's precision means. The
    // guard and round bits sit below bit 0 and the sticky holds what the
    // shifts dropped, so the three positions are one mux and not three
    // rounders. PC 01 is reserved and reads as the extended format, as
    // Bochs's softfloat does.
    //
    // Precision control applies to add, subtract, multiply, divide and
    // square root and to nothing else (387 PRM section 2.3.2), so FRNDINT,
    // FSCALE and FXTRACT pass PC_EXT whatever the control word says.
    localparam logic [1:0] PC_EXT = 2'd3;
    // {carry out of bit 63, inexact, the rounding went away from zero (C1),
    // the rounded magnitude}. On a carry the caller takes the significand as
    // 2^63 and steps the exponent, which is the only pattern a carry leaves.
    function automatic logic [66:0] round_pc(input logic [63:0] m, input logic g, input logic r,
                                            input logic s, input logic sign,
                                            input logic [1:0] mode, input logic [1:0] prec);
        logic [64:0] q;
        logic        rbit, sbit, lsb, inc;
        case (prec)
            2'd0:    begin rbit = m[39]; sbit = |m[38:0] || g || r || s; lsb = m[40]; end
            2'd2:    begin rbit = m[10]; sbit = |m[9:0]  || g || r || s; lsb = m[11]; end
            default: begin rbit = g;     sbit = r || s;                 lsb = m[0];  end
        endcase
        case (mode)
            2'd0: inc = rbit && (sbit || lsb);   // to nearest, ties to even
            2'd1: inc = sign && (rbit || sbit);  // down
            2'd2: inc = !sign && (rbit || sbit); // up
            default: inc = 1'b0;                 // toward zero
        endcase
        // One adder: the bits the precision keeps, plus the increment at its
        // lowest kept bit.
        q = {1'b0, m[63:40], prec == 2'd0 ? 29'd0 : m[39:11],
             prec == 2'd0 || prec == 2'd2 ? 11'd0 : m[10:0]}
          + {24'd0, inc && prec == 2'd0, 28'd0, inc && prec == 2'd2, 10'd0,
             inc && prec != 2'd0 && prec != 2'd2};
        round_pc = {q[64], rbit || sbit, inc, q[63:0]};
    endfunction
    // The largest finite significand a precision can hold, which masked
    // overflow stores when the rounding is toward zero.
    function automatic logic [63:0] max_sig(input logic [1:0] prec);
        max_sig = prec == 2'd0 ? 64'hffff_ff00_0000_0000
                : prec == 2'd2 ? 64'hffff_ffff_ffff_f800 : 64'hffff_ffff_ffff_ffff;
    endfunction

    // ---- The instruction in flight. ----
    // One ESC instruction is in flight at a time (the CPU's interlock), so
    // these are the operation's own registers. `busy` is the 387's BUSY#:
    // it stays set until the operation finishes, which for a load is after
    // the instruction has retired, as a real 387's does.
    // Every shift -- a load's, a store's, a conversion's and a denormal's --
    // goes through S_SHIFT and S_MUL on the shifter and comes back to the
    // state `sh_ret` names. The arithmetic itself is fes_x87_core's (B_*),
    // and the transcendentals and the exact forms are fes_x87_trans's (T_GO,
    // T_RUN).
    typedef enum logic [5:0] {
        S_IDLE, S_ARG, S_PRE, S_SHIFT, S_MUL, S_POST, S_POST2, S_RDY, S_SAVE_RD, S_APPLY, S_APPLY2,
        A_CVT,      // a memory operand's conversion has finished: take it
        A_CAP,      // take both operands, so the classes below can read them
        A_SETUP,    // the dispatch, and the pre-normalising shifts
        A_PNA,      // take pa's pre-normalising shift
        A_PNB,      // ... and pb's
        A_OP,       // to the backend, or to the engine
        A_TINY,     // take the denormalising shift of a tiny result
        A_RND,      // round at PC, then overflow, underflow and the flags
        B_WAIT = 6'd20,  // preserve the later state IDs observed by the x87 bench
        // ---- Packed decimal (#1958). ----
        T_BST_IN,   // FBSTP: take the rounded integer
        T_BST,      // ... double-dabble it to 18 digits, a bit a clock, and pack
        // ---- The transcendentals, the exact forms and FBLD (#1958, #2027). ----
        T_GO,       // start fes_x87_trans on the normalised operands, or FBLD's digits
        T_RUN       // ... and take its last result, unrounded, into A_RND's registers
    } seq_e;
    seq_e        seq;
    seq_e        sh_ret;      // the state S_MUL returns to when the multiply is done
    x87_op_e     cur;
    logic [2:0]  cur_fmt;
    logic        cur_pop;       // the form pops ST(0) after it stores
    logic [2:0]  cur_i;         // the form's ST(i) index
    logic [79:0] mval;          // the memory operand, or a register image's chunks
    logic [79:0] sres;          // a store's value in its operand's format
    logic [5:0]  pfl;           // the operation's exception flags
    logic        psf, pc1;      // ... its stack flag and C1
    logic [3:0]  pcc;           // ... the condition codes it sets
    logic        pcc_wr;
    logic        pnx;           // an unmasked exception: make no access
    logic [2:0]  save_reg;      // the register FNSAVE or FRSTOR is moving
    logic        busy;
    logic        es_q;          // ES a cycle ago, for the board's latch
    logic        env_load;      // FLDENV or FRSTOR is loading, field by field
    logic        committed;     // the instruction in flight has retired
    logic [1:0]  nw;            // a no-wait form waiting to commit: 1 FNINIT, 2 FNCLEX
    logic        nw_waiting;    // ... and its own uop has not issued yet
    logic [10:0] cur_op_raw;    // its 387 opcode, which commit stores
    logic        cur_ctrl;      // ... and whether it is a control form
    localparam int Q_ADDR = $clog2(QUEUE_DEPTH);
    typedef logic [Q_ADDR:0] q_ptr_t;
    typedef logic [Q_ADDR-1:0] q_slot_t;
    q_ptr_t q_tail, q_wbptr, q_head;
    q_ptr_t q_count /* verilator public_flat_rd */;
    assign q_count = q_tail - q_head;
    logic q_active, q_accept, q_enqueue, q_commit, q_pop;
    logic scalar_iss, scalar_wb, scalar_hold;
    logic q_start, q_swap, q_push;
    logic q_rename_while_arith /* verilator public_flat_rd */;
    logic q_push_while_arith /* verilator public_flat_rd */;
    typedef enum logic [1:0] { QK_NORM = 2'd0, QK_NOP = 2'd1, QK_ST = 2'd2, QK_ST_POP = 2'd3 } q_kind_e;
    typedef struct packed { logic pop; logic sf; logic c1; logic [5:0] fl; } q_st_meta_t;
    q_kind_e    q_kind    [QUEUE_DEPTH];
    q_st_meta_t q_st_meta [QUEUE_DEPTH];
    q_kind_e    head_kind;
    q_st_meta_t head_meta;
    logic       q_all_st_or_nop;
    logic [2:0] q_spec_pops, spec_top;
    logic       q_stsw_fast, q_nop_pop, spec_store_go, q_st_enq, q_st_pop, q_fstp0;
    logic       drain_p4, drain_p1_done, drain_q_push, drain_q_swap, drain_q_fstp0, pre_take;
    logic [79:0] p1_pass_val;
    logic        p1_pass_wb, p1_pass_fwd_ok;
    logic [10:0] q_op [QUEUE_DEPTH];
    logic [31:0] q_mem [QUEUE_DEPTH];
    logic [QUEUE_DEPTH-1:0] q_norm32, q_zero32;
    logic        wb_zero32, wb_normal32, head_mem_zero32;
    logic [10:0] head_op, head_op_r;
    q_kind_e     head_kind_r;
    logic [25:0] head_dec_r;
    logic [31:0] head_mem;
    ptag_t q_arith_tag;
    logic [2:0] q_swap_slot;
    logic q_captured, q_clear_c1;
    logic pipe_busy;
    assign busy_o = busy || q_count != 0 || pipe_busy;
    assign trace_seq = 6'(seq);

    // ---- Packed decimal: FBLD and FBSTP (DF /4 and /6, #1958). ----
    // Their operand is ten bytes, moved in
    // the chunks FLD and FSTP m80 use, so it arrives as X87F_F80 (all eight
    // format values are taken); the opcode says which it is, since DF's only
    // other memory forms are integers. Both `cur_fmt` and `cur_op_raw` are
    // set when the instruction is taken, so this is settled from S_ARG on.
    logic bcd;
    assign bcd = cur_fmt == X87F_F80 && cur_op_raw[10:8] == 3'b111;
    // FBLD converts on the transcendental engine (#2027 slice 6): its digits
    // are each a table constant, digit times its power of ten, and their sum
    // is exact, since eighteen digits of at most 15 each stay below 2^61.
    // FBSTP's: the rounded integer still to shift out (at most 10^18 - 1,
    // which is below 2^60), the digits so far and the count left.
    // The integer shifts out of rnd_q, which nothing reads once S_POST2 has
    // checked it, and the digits gather in sres, which the CPU takes only at
    // S_RDY.
    logic [5:0]  bs_n;
    // Double-dabble's adjustment: a digit of five or more gains three
    // before the shift, so the shift's doubling carries into the next digit
    // (5..9 become 8..12, and twice 5..9 is 10..18).
    // A function, as this file's other loops are: the locked Yosys loses the
    // package's type names after a `for (int ...)` loop in an always block
    // (the netlist bench found it on the first run of this code), and a
    // loop in a function does not have that effect.
    function automatic logic [71:0] bcd_adjust(input logic [71:0] d);
        for (int n = 0; n < 18; n++)
            bcd_adjust[4*n +: 4] = d[4*n +: 4] >= 4'd5 ? d[4*n +: 4] + 4'd3 : d[4*n +: 4];
    endfunction
    logic [71:0] bs_adj;
    assign bs_adj = bcd_adjust(sres[71:0]);
    // The value a masked invalid FBSTP stores, "packed decimal indefinite".
    // The 387 PRM (Table 3-7) fixes only its top two bytes, FFh FFh, and
    // prints the low eight as undefined; C0h then zeros is what the host
    // x87 and the oracle both store, so bytes 0 to 7 are theirs, measured,
    // and not the manual's.
    localparam logic [79:0] BCD_INDEFINITE = 80'hffff_c000_0000_0000_0000;
    // The largest magnitude 18 digits hold, 10^18 - 1.
    localparam logic [64:0] BCD_MAX = 65'h0_0de0_b6b3_a763_ffff;

    // ---- The board's BUSY# latch (387 PRM Appendix F.2). ----
    // ERROR# going active latches BUSY#, which holds the next waiting ESC or
    // WAIT until a write to port F0h clears it. A write to F1h resets the
    // unit with ERROR# active and leaves the latch as it is, as the oracle's
    // adapter does (bochs_oracle.cpp, the F1h case). The latch is set in the
    // same cycle as ES, below, so an ESC already waiting in D cannot slip
    // past it.

    // ---- Issue. ----
    // FNINIT and FNCLEX are the two forms that do not wait for BUSY# (HRM
    // section 5.1), so they pass the board's latch; every other ESC, and
    // WAIT, holds on it. They do not pass the unit's own work (`hold`).
    x87_op_e iss_dec;
    logic iss_nowait;
    assign iss_dec = x87_decode(iss_op, iss_fmt);
    assign iss_nowait = !iss_wait && (iss_dec == X87_INIT || iss_dec == X87_CLEX);
    // The forms whose value the CPU needs before the instruction retires:
    // a real or integer store, whose conversion the unit runs as the
    // instruction's first uop waits in D. FNSTCW, FNSTSW, FNSTENV and
    // FNSAVE answer out of state, FNSAVE after a register read apiece.
    logic started;             // the unit has taken the instruction at D's head
    logic fired;               // ... and that instruction's first uop has issued
    logic val_form, take, iss_save_rd;
    assign val_form = iss_dec == X87_ST_M || iss_dec == X87_STP_M;
    assign iss_save_rd = iss && !iss_wait && iss_dec == X87_SAVE && iss_part[5];
    // A form a later slice builds never reaches the unit: fes_i386_decode
    // stops the instruction as not built, through the same x87_decode.
    logic unbuilt;
    assign unbuilt = !iss_wait && iss_dec == X87_UNIMPL;
    // The hold (BUSY#): a new instruction's first uop waits for the board's
    // latch and for the unit, which owns the instruction before it until its
    // work is done -- `fired` says that instruction's first uop has gone, so
    // a first uop now is a new instruction's. It waits for a no-wait form
    // that has issued and not yet committed too (`nw`): FNINIT resets the
    // unit and FNCLEX clears its flags at their own commit, and a 387 is
    // busy while it does (33 clocks for FNINIT, datasheet pp. 37-39), so an
    // ESC after one must not be taken before it. An instruction the unit has
    // taken waits only for its own value.
    //
    // FNINIT and FNCLEX skip the board's latch and not the unit, which is a
    // decision and not an oversight. A real 387 taking FNINIT while busy
    // *aborts* the operation in flight; this unit has no abort, so its
    // operation runs to its apply and writes the stack, TOP and the flags
    // whenever that falls. Letting the no-wait forms overtake it without
    // that abort was measured on #1821 and takes the bench to 86 of 87:
    // `overlap.const-then-init` ends at TOP=7 with a register pushed, the
    // push having landed after FNINIT's reset, where the oracle and a 387
    // both end at TOP=0 with the stack empty. The faithful version is two
    // behaviours and not one deletion -- FNINIT cancelling the operation the
    // way `flush` does, and FNCLEX letting it run and set its flags
    // afterwards -- and the second carries an oracle question, because Bochs
    // is atomic: FLD of a denormal then FNCLEX leaves DE clear there and
    // here, and would leave it set under the overtaking version. That is a
    // divergences.toml entry and a design change. What is *not* at stake is
    // the exception itself: the operation's apply sets `latched` in the same
    // cycle it sets the flags, and FNCLEX clears only the flags and the
    // stack flag, never the board's latch, which on an AT only a write to
    // port F0h clears.
    //
    // A first uop waits for the unit only while the unit has not taken it
    // (`!started`): a store's own conversion makes the unit busy before its
    // first uop issues, so testing `busy` alone would hold it for ever. Once
    // its first uop has gone (`fired`), a first uop is a new instruction's
    // and waits again. A no-wait form's slot (`nw`) is its own until its uop
    // issues (`nw_waiting`), for the same reason: with the governor holding
    // D it waits a cycle or more between being taken and issuing, and it
    // must not wait on itself.
    assign scalar_hold = present && iss && !unbuilt
               && (iss_nowait ? fired || busy || nw != 2'd0 && !nw_waiting
                  : iss_wait ? latched || busy || nw != 2'd0
                             : iss_first && (fired || !started && (busy || latched || nw != 2'd0))
                              || val_form && seq != S_RDY
                              || iss_save_rd && iss_part[4:2] + top != ra_live);
    // FNINIT and FNCLEX are taken into their own slot (`nw`) rather than
    // the instruction's, so one of them can sit behind an ESC the unit has
    // taken; `take_nw` still waits for the unit to be idle, for the reason
    // set out above `hold`.
    logic take_nw;
    // A flush in the same cycle wins: D still holds the wrong-path
    // instruction this cycle, so taking it would leave `started` or the
    // no-wait slot set for an instruction that can never commit.
    assign take = present && scalar_iss && !flush && iss_first && !started && !busy && !latched
               && nw == 2'd0 && !iss_wait && !iss_nowait && iss_dec != X87_UNIMPL;
    assign take_nw = present && scalar_iss && !flush && iss_first && iss_nowait && nw == 2'd0 && !started && !busy;
    // The control forms, which leave the x87 pointers and the opcode as they
    // are: the same list fes_i386_decode gives X87P_NONE. FNOP (D9 D0) is
    // not one of them; FENI, FDISI and FSETPM (DB E0, E1, E4) are.
    logic ctrl_form;
    assign ctrl_form = iss_dec == X87_INIT || iss_dec == X87_CLEX || iss_dec == X87_STSW
                    || iss_dec == X87_STCW || iss_dec == X87_LDCW || iss_dec == X87_STENV
                    || iss_dec == X87_LDENV || iss_dec == X87_SAVE || iss_dec == X87_RSTOR
                    || iss_dec == X87_NOP && iss_op[10:8] == 3'b011;

    // ---- The load conversions (387 PRM section 2.2 and Table 3.4). ----
    // A load of a 32- or 64-bit real, or of a 16-, 32- or 64-bit integer, to
    // the extended format. Every one is exact; a denormal 32- or 64-bit
    // operand raises the denormal exception and is normalised, and a
    // signalling NaN raises invalid and is quieted. A 10-byte load is a bit
    // copy, which is why it raises neither: the unsupported formats it can
    // bring in raise invalid where an operation uses them.
    // The normalising left shift is a multiply by 2^lz, so the conversion
    // hands the sequencer a magnitude and the exponent it has before the
    // shift: the result is {sign, expb - lz, mag << lz}.
    logic [79:0] ld_v;       // the result when no shift is needed
    logic        ld_shift;
    logic [63:0] ld_mag;
    logic [16:0] ld_expb;
    logic        ld_sign;
    logic [5:0]  ld_fl;
    always_comb begin
        logic [63:0] iv;
        logic [22:0] f32;
        logic [51:0] f64;
        logic [7:0]  e32;
        logic [10:0] e64;
        ld_v = 80'd0;
        ld_shift = 1'b0;
        ld_mag = 64'd0;
        ld_expb = 17'd0;
        ld_sign = 1'b0;
        ld_fl = 6'd0;
        iv = 64'd0;
        f32 = mval[22:0];
        e32 = mval[30:23];
        f64 = mval[51:0];
        e64 = mval[62:52];
        case (cur_fmt)
            // FBLD's value is the engine's, which T_RUN leaves in `ares`.
            X87F_F80: ld_v = mval;
            X87F_F32: begin
                ld_sign = mval[31];
                if (e32 == 8'd0 && f32 == 23'd0) ld_v = {mval[31], 79'd0};
                else if (e32 == 8'd0) begin
                    // A denormal: normalise it and raise the denormal
                    // exception (387 PRM section 3.1.7).
                    ld_shift = 1'b1;
                    ld_mag = {41'd0, f32};
                    ld_expb = 17'd16297;
                    ld_fl = 6'b000010;
                end else if (e32 == 8'hff) begin
                    // FLD quiets a signalling NaN and raises invalid. An
                    // arithmetic or compare form does neither here: the NaN
                    // reaches the operation still signalling, so the 387's
                    // NaN rule can tell it from a quiet one -- it delivers
                    // the quiet operand where the other signals -- and the
                    // operation raises the invalid itself.
                    ld_v = f32 == 23'd0 ? {mval[31], 15'h7fff, 1'b1, 63'd0}
                                        : {mval[31], 15'h7fff, 1'b1,
                                           f32[22] || a_mem ? f32 : {1'b1, f32[21:0]}, 40'd0};
                    if (f32 != 23'd0 && !f32[22] && !a_mem) ld_fl = 6'b000001;
                end else
                    ld_v = {mval[31], 15'(17'(e32) + 17'd16256), 1'b1, f32, 40'd0};
            end
            X87F_F64: begin
                ld_sign = mval[63];
                if (e64 == 11'd0 && f64 == 52'd0) ld_v = {mval[63], 79'd0};
                else if (e64 == 11'd0) begin
                    ld_shift = 1'b1;
                    ld_mag = {12'd0, f64};
                    ld_expb = 17'd15372;
                    ld_fl = 6'b000010;
                end else if (e64 == 11'h7ff) begin
                    ld_v = f64 == 52'd0 ? {mval[63], 15'h7fff, 1'b1, 63'd0}
                                        : {mval[63], 15'h7fff, 1'b1,
                                           f64[51] || a_mem ? f64 : {1'b1, f64[50:0]}, 11'd0};
                    if (f64 != 52'd0 && !f64[51] && !a_mem) ld_fl = 6'b000001;
                end else
                    ld_v = {mval[63], 15'(17'(e64) + 17'd15360), 1'b1, f64, 11'd0};
            end
            default: begin
                // FILD of a 16-, 32- or 64-bit integer, sign-extended, which
                // is exact: the magnitude normalised, or +0.0 for zero (a
                // zero integer loads as positive).
                iv = cur_fmt == X87F_I16 ? {{48{mval[15]}}, mval[15:0]}
                   : cur_fmt == X87F_I32 ? {{32{mval[31]}}, mval[31:0]} : mval[63:0];
                ld_sign = iv[63];
                if (iv == 64'd0) ld_v = 80'd0;
                else begin
                    ld_shift = 1'b1;
                    ld_mag = iv[63] ? (~iv + 64'd1) : iv;
                    ld_expb = 17'd16446;
                end
            end
        endcase
    end

    // ---- The store conversions. ----
    // ST(0) rounded to its operand's format under the control word's RC
    // field. Precision control does not apply: a store to a 32- or 64-bit
    // real rounds to that format, and an integer store to an integer
    // (387 PRM section 2.3.2; docs/i386-cpu-design.md, x87).
    // The rounding happens at a fixed bit of the significand, after a right
    // shift when the result is a denormal of the target format or an
    // integer: the shift is a multiply by 2^(64-k), whose high half is the
    // shifted magnitude and whose low half is the sticky bit.
    cls_e        st_cls;
    logic [14:0] st_exp;
    logic [63:0] st_sig;
    logic        st_sign;
    logic signed [17:0] st_e;     // the unbiased exponent, a pseudo-denormal's read as -16382
    logic [6:0]  st_k;            // the right shift
    logic [1:0]  st_p;            // the rounding position (P_*)
    logic        st_shift, st_direct, st_big;
    logic [79:0] st_v;            // the value a class that needs no rounding stores
    logic [5:0]  st_fl;
    assign st_cls = class_of(ra_val, empty[spec_top]);
    assign st_sign = ra_val[79];
    assign st_exp = ra_val[78:64];
    assign st_sig = ra_val[63:0];
    assign st_e = st_exp == 15'd0 ? -18'sd16382 : $signed({3'b0, st_exp}) - 18'sd16383;
    // The target format, as selectors rather than widths, so every shift in
    // the rounding and packing below is a mux: f64 says which real format,
    // and iw which integer width (0 is 16 bits, 1 is 32, 2 is 64).
    logic       f_f64, f_int;
    logic [1:0] f_iw;
    logic [14:0] f_bias;
    assign f_f64 = cur_fmt == X87F_F64;
    assign f_int = cur_fmt == X87F_I16 || cur_fmt == X87F_I32 || cur_fmt == X87F_I64 || bcd;
    assign f_iw = cur_fmt == X87F_I16 ? 2'd0 : cur_fmt == X87F_I32 ? 2'd1 : 2'd2;
    assign f_bias = f_f64 ? 15'd1023 : 15'd127;
    logic signed [17:0] st_te;
    assign st_te = st_e + $signed({3'b0, f_bias});
    // Whether a real store's value, rounded to the target's precision as
    // though its exponent range were unbounded, carries up to the next
    // power of two. A store decides tininess after rounding, as the
    // arithmetic does (A_RND): a value just under the target's smallest
    // normal whose rounding carries it there is not tiny. Only a value one
    // binade under that normal (st_te == 0) can carry far enough, and it
    // carries only when every bit the target keeps is a one and the
    // rounding goes up -- in which case the denormalised rounding S_POST
    // does carries to that normal too, so the stored bits are unchanged and
    // only the underflow decision reads this.
    logic st_tcarry;
    always_comb begin
        logic ones, rbit, sticky, up;
        ones = f_f64 ? &st_sig[63:11] : &st_sig[63:40];
        rbit = f_f64 ? st_sig[10] : st_sig[39];
        sticky = f_f64 ? |st_sig[9:0] : |st_sig[38:0];
        // Nearest, down, up, toward zero. With every kept bit a one a tie
        // rounds up to even, so nearest goes up on the round bit alone.
        case (rc)
            2'd0: up = rbit;
            2'd1: up = st_sign && (rbit || sticky);
            2'd2: up = !st_sign && (rbit || sticky);
            default: up = 1'b0;
        endcase
        st_tcarry = ones && up;
    end
    // The value a masked invalid operation stores at an integer destination,
    // "integer indefinite" (387 PRM Table 3.4).
    function automatic logic [63:0] int_indefinite(input logic [1:0] iw);
        int_indefinite = iw == 2'd0 ? 64'h8000 : iw == 2'd1 ? 64'h8000_0000 : 64'h8000_0000_0000_0000;
    endfunction
    always_comb begin
        st_k = 7'd0;
        st_p = P_0;
        st_shift = 1'b0;
        st_direct = 1'b1;
        st_big = 1'b0;
        st_v = 80'd0;
        st_fl = 6'd0;
        case (cur_fmt)
            X87F_F80: if (bcd) begin
                // FBSTP rounds ST(0) to an integer under RC exactly as the
                // 64-bit integer store below does (f_iw is 2 for this
                // format), and S_POST2 then range-checks the rounded
                // magnitude against 18 digits and T_BST converts it. What
                // differs here: a zero keeps its sign in the sign byte, and
                // every invalid source -- empty, a NaN, an infinity, an
                // unsupported format, or a magnitude of 2^64 or more, which
                // cannot be 18 digits whatever it rounds to -- stores the
                // packed decimal indefinite (387 PRM Table 3-10). A denormal
                // or pseudo-denormal source raises no denormal exception:
                // the PRM's Appendix B lists only IS, I and P for FBSTP, and
                // the host x87 and the oracle were both measured to set PE
                // alone.
                case (st_cls)
                    C_ZERO: st_v = {st_sign, 79'd0};
                    C_EMPTY, C_QNAN, C_SNAN, C_INF, C_UNSUP: begin
                        st_big = 1'b1;
                        st_fl = 6'b000001;
                        st_v = BCD_INDEFINITE;
                    end
                    default: begin
                        st_direct = 1'b0;
                        st_p = P_1;
                        if (st_e > 18'sd63) begin
                            st_big = 1'b1;
                            st_direct = 1'b1;
                            st_fl = 6'b000001;
                            st_v = BCD_INDEFINITE;
                        end else if (st_e == 18'sd63) begin
                            st_p = P_0;
                        end else begin
                            st_k = (18'sd62 - st_e) > 18'sd64 ? 7'd64 : 7'((18'sd62 - st_e));
                            st_shift = st_k != 7'd0;
                        end
                    end
                endcase
            end else begin
                // FSTP m80 is a bit copy, so no operand raises anything but
                // the stack fault of an empty ST(0).
                st_v = st_cls == C_EMPTY ? INDEFINITE : ra_val;
                st_fl = st_cls == C_EMPTY ? 6'b000001 : 6'd0;
            end
            X87F_F32, X87F_F64: begin
                st_p = f_f64 ? P_11 : P_40;
                case (st_cls)
                    C_EMPTY, C_UNSUP: begin
                        st_v = f_f64 ? 80'hfff8_0000_0000_0000 : 80'hffc0_0000;
                        st_fl = 6'b000001;
                    end
                    C_ZERO: st_v = f_f64 ? {16'd0, st_sign, 63'd0} : {48'd0, st_sign, 31'd0};
                    C_INF: st_v = f_f64 ? {16'd0, st_sign, 11'h7ff, 52'd0}
                                        : {48'd0, st_sign, 8'hff, 23'd0};
                    C_QNAN, C_SNAN: begin
                        // The significand's top bits, with a signalling NaN
                        // quieted and invalid raised.
                        logic [63:0] q;
                        q = st_cls == C_SNAN ? {2'b11, st_sig[61:0]} : st_sig;
                        st_v = f_f64 ? {16'd0, st_sign, 11'h7ff, q[62:11]}
                                     : {48'd0, st_sign, 8'hff, q[62:40]};
                        if (st_cls == C_SNAN) st_fl = 6'b000001;
                    end
                    default: begin
                        // A finite number: round it, after a right shift
                        // when the result is the target's denormal.
                        st_direct = 1'b0;
                        if (st_te <= 18'sd0) begin
                            st_k = (18'sd1 - st_te) > 18'sd64 ? 7'd64 : 7'((18'sd1 - st_te));
                            st_shift = st_k != 7'd0;
                        end
                    end
                endcase
            end
            default: begin
                case (st_cls)
                    C_ZERO: st_v = 80'd0;
                    C_EMPTY, C_QNAN, C_SNAN, C_INF, C_UNSUP: begin
                        st_big = 1'b1;
                        st_fl = 6'b000001;
                        st_v = {16'd0, int_indefinite(f_iw)};
                    end
                    default: begin
                        st_direct = 1'b0;
                        st_p = P_1;
                        if (st_e > 18'sd63) begin
                            st_big = 1'b1;
                            st_direct = 1'b1;
                            st_fl = 6'b000001;
                            st_v = {16'd0, int_indefinite(f_iw)};
                        end else if (st_e == 18'sd63) begin
                            st_p = P_0;
                        end else begin
                            st_k = (18'sd62 - st_e) > 18'sd64 ? 7'd64 : 7'((18'sd62 - st_e));
                            st_shift = st_k != 7'd0;
                        end
                    end
                endcase
            end
        endcase
    end

    // ---- The shifted magnitude, and the rounding. ----
    // `shm` is the significand after the shift the conversion asked for and
    // `shs` the bits it dropped; with no shift they are the significand
    // itself. A shift of 64 or more leaves nothing but the sticky bit.
    // The conversion's own state is registered as the sequencer leaves
    // S_PRE, so the rounding and the packing below start from registers:
    // the one combinational path from the register stack to the stored
    // value was 18 levels of logic and missed the clock by 7.5 ns.
    logic [63:0] shm;
    logic        shs;
    logic [6:0]  sh_k;        // the shift the sequencer started
    logic [14:0] sh_exp;      // a normalising load's exponent after the shift
    // The shift's operands (sh_src and sh_pow, above) are registers, so the
    // shifter starts from them and not from the end of the exponent
    // arithmetic. A normalising shift (sh_norm) leaves its count to S_SHIFT,
    // which has the one leading-zero counter: it sets sh_pow and takes the
    // count off the exponent `sh_ret` says the shift belongs to.
    logic        sh_norm;
    assign shm = sh_k == 7'd0 ? sh_src : sh_k >= 7'd64 ? 64'd0 : mul_p[127:64];
    assign shs = sh_k == 7'd0 ? 1'b0 : sh_k >= 7'd64 ? sh_src != 64'd0 : mul_p[63:0] != 64'd0;
    logic               c_sign, c_f64, c_int;
    logic [1:0]         c_p, c_iw;
    logic signed [17:0] c_te;
    logic               c_tcarry;   // st_tcarry, registered with c_te
    logic [66:0]        rnd_w;
    logic [64:0]        rnd_q;
    logic               rnd_inex_q, rnd_up_q;
    assign rnd_w = round_sel({1'b0, shm}, c_p, shs, c_sign, rc);

    // The real result, packed. A normal target's exponent field goes below
    // the rounded significand's leading one; the rounding's carry into that
    // one raises the exponent by itself. A denormal target's rounded value
    // is the pattern already, and a carry into its leading one makes it the
    // smallest normal, which is the next pattern up. Both shifts are fixed,
    // so they are wires.
    logic [63:0]        real_bits;
    logic signed [17:0] real_te;
    logic               real_ovf, real_unf, real_carry;
    always_comb begin
        real_carry = c_f64 ? rnd_q[53] : rnd_q[24];
        real_te = c_te + 18'(real_carry);
        real_ovf = c_te > 18'sd0 && real_te > (c_f64 ? 18'sd2046 : 18'sd254);
        // Underflow is raised on a tiny result: masked, only when it is
        // inexact as well; unmasked, "when the result is tiny, regardless of
        // inexactness" (387 PRM 3.2.5.2 p.3-24).
        real_unf = (c_te < 18'sd0 || (c_te == 18'sd0 && !c_tcarry)) && (rnd_inex_q || !cw[4]);
        // The exponent field sits below the rounded significand's leading
        // one, so the rounding's carry into that one raises the exponent by
        // itself: the base takes the exponent before the carry and the sum
        // takes the whole rounded value.
        if (c_te > 18'sd0)
            real_bits = c_f64 ? {1'b0, 11'(c_te - 18'sd1), 52'd0} + {10'd0, rnd_q[53:0]}
                              : {33'd0, 8'(c_te - 18'sd1), 23'd0} + {39'd0, rnd_q[24:0]};
        else
            real_bits = rnd_q[63:0];
    end
    // The integer result and its range check: a signed value of 16, 32 or 64
    // bits takes -2^(n-1) to 2^(n-1)-1.
    logic        int_oor;
    logic [63:0] int_bits;
    always_comb begin
        logic [64:0] lim;
        lim = c_iw == 2'd0 ? 65'h8000 : c_iw == 2'd1 ? 65'h8000_0000 : 65'h8000_0000_0000_0000;
        if (!c_sign) lim = lim - 65'd1;
        int_oor = rnd_q > lim;
        int_bits = c_sign ? (~rnd_q[63:0] + 64'd1) : rnd_q[63:0];
    end

    // ---- Slice 3's arithmetic: the form. ----
    // Add, subtract, reverse subtract, multiply, the compares, FRNDINT,
    // FSCALE and FXTRACT. The operation's own opcode says which it is, which
    // way round its operands go, where its result lands and what it pops, so
    // x87_decode gives the unit one X87_ARITH and one X87_CMP and the rest is
    // read off `cur_op_raw` here.
    //
    // The operand order is the trap. D8 E0+i is FSUB ST,ST(i) and D8 E8+i is
    // FSUBR ST,ST(i), but DC E0+i is FSUBR ST(i),ST and DC E8+i is FSUB
    // ST(i),ST -- the E0/E8 sense is the other way round once the
    // destination is ST(i) (386 PRM, the FSUB and FSUBR entries). Written as
    // "the destination minus the other operand", D8 E8h and DC E0h are the
    // reversed ones, which is `a_rev` below.
    logic       a_reg;      // a register form, so the second operand is ST(i)
    logic [2:0] a_rf;       // a memory form's reg field
    logic       a_mul;      // the operation is a multiply, not an add
    logic       a_div;      // ... a divide (slice 4)
    logic       a_sub;      // ... a subtract, which is an add with b's sign flipped
    logic       a_rev;      // ... and the operands go the other way round
    logic       a_dsti;     // the destination is ST(i), not ST(0)
    logic       a_pop1;     // the form pops ST(0) when it is done
    logic       a_pop2;     // ... twice: FCOMPP and FUCOMPP
    logic       a_unord;    // the compare is the unordered flavour (FUCOM*)
    logic [2:0] a_dst;      // the destination's physical register
    logic       a_form;     // the operation in flight is one of slice 3's
    logic       a_mem;      // ... and its second operand comes from memory
    assign a_form = cur == X87_ARITH || cur == X87_CMP || cur == X87_RNDINT
                 || cur == X87_SCALE || cur == X87_XTRACT || cur == X87_DIV
                 || cur == X87_SQRT || cur == X87_PREM || cur == X87_TRANS;
    assign a_mem = (cur == X87_ARITH || cur == X87_CMP || cur == X87_DIV)
                && cur_op_raw[7:6] != 2'b11;
    always_comb begin
        a_reg = cur_op_raw[7:6] == 2'b11;
        a_rf = cur_op_raw[5:3];
        a_mul = 1'b0;
        a_div = cur == X87_DIV;
        a_sub = 1'b0;
        a_rev = 1'b0;
        a_dsti = 1'b0;
        a_pop1 = 1'b0;
        a_pop2 = 1'b0;
        a_unord = 1'b0;
        if (cur == X87_ARITH || cur == X87_DIV) begin
            if (!a_reg) begin
                // D8, DC, DA and DE reg fields 0, 1, 4 and 5: add, multiply,
                // subtract and reverse subtract, into ST(0). Fields 6 and 7
                // are the two divides, and 7 is the reversed one just as 5 is.
                a_mul = cur == X87_ARITH && a_rf == 3'd1;
                a_sub = cur == X87_ARITH && (a_rf == 3'd4 || a_rf == 3'd5);
                a_rev = a_rf == 3'd5 || a_rf == 3'd7;
            end else begin
                // C0+i and C8+i are add and multiply, E0+i and E8+i the two
                // subtracts, F0+i and F8+i the two divides; DC and DE put the
                // result in ST(i), and DE pops. The F0/F8 sense is E0/E8's,
                // including the swap once the destination is ST(i): DC F0+i is
                // FDIVR ST(i),ST and DC F8+i is FDIV ST(i),ST (386 PRM).
                a_mul = cur == X87_ARITH && !cur_op_raw[5] && cur_op_raw[3];
                a_sub = cur == X87_ARITH && cur_op_raw[5];
                a_dsti = cur_op_raw[10:8] != 3'b000;
                a_rev = a_dsti ? !cur_op_raw[3] : cur_op_raw[3];
                a_pop1 = cur_op_raw[10:8] == 3'b110;
            end
        end else if (cur == X87_TRANS) begin
            // FYL2X, FYL2XP1 and FPATAN take ST(1) and ST(0), leave the
            // result in ST(1) and pop: the destination and the pop are
            // FADDP ST(1),ST's, so `pa` is ST(1) and `pb` is ST(0).
            a_dsti = t_two;
            a_pop1 = t_two;
        end else if (cur == X87_CMP) begin
            if (!a_reg) a_pop1 = a_rf == 3'd3;
            else begin
                // DD E0+i and E8+i are FUCOM and FUCOMP, DA E9 is FUCOMPP;
                // D8 D0+i and D8+i are FCOM and FCOMP and DE D9 is FCOMPP.
                a_unord = cur_op_raw[10:8] == 3'b101 || cur_op_raw[10:8] == 3'b010;
                a_pop2 = cur_op_raw[10:8] == 3'b110 || cur_op_raw[10:8] == 3'b010;
                a_pop1 = !a_pop2 && cur_op_raw[3];
            end
        end
    end
    assign a_dst = a_dsti ? top + cur_i : top;

    // ---- The transcendentals: which, and its shape. ----
    // The engine's instruction number (fes_x87_trans_pkg TR_*) off the
    // opcode's low byte. FSINCOS and FPTAN push; the three two-operand forms
    // pop; the four trigonometric forms have the 2^63 range and C2.
    // FPREM, FPREM1, FRNDINT, FSCALE and FXTRACT run on the engine too
    // (#2027 slice 6); their numbers follow the transcendentals'.
    logic [3:0] t_ins;
    logic       t_two, t_push, t_trig, t_exact;
    always_comb begin
        case (cur_op_raw[7:0])
            8'hfe: t_ins = 4'd0;      // FSIN
            8'hff: t_ins = 4'd1;      // FCOS
            8'hfb: t_ins = 4'd2;      // FSINCOS
            8'hf2: t_ins = 4'd3;      // FPTAN
            8'hf0: t_ins = 4'd4;      // F2XM1
            8'hf1: t_ins = 4'd5;      // FYL2X
            8'hf9: t_ins = 4'd6;      // FYL2XP1
            8'hf8: t_ins = 4'd8;      // FPREM
            8'hf5: t_ins = 4'd9;      // FPREM1
            8'hfc: t_ins = 4'd10;     // FRNDINT
            8'hfd: t_ins = 4'd11;     // FSCALE
            8'hf4: t_ins = 4'd12;     // FXTRACT
            default: t_ins = 4'd7;    // FPATAN
        endcase
        // FBLD's opcode byte is a memory form's ModR/M, below C0h.
        if (bcd) t_ins = 4'd13;
    end
    // The exact forms take x from ST(0) and y from ST(1), as `pa` and `pb`
    // hold them; the transcendentals' two-operand forms have them the other
    // way round.
    assign t_exact = cur == X87_PREM || cur == X87_RNDINT || cur == X87_SCALE || cur == X87_XTRACT;
    assign t_two = !t_exact && t_ins >= 4'd5;
    assign t_push = t_ins == 4'd2 || t_ins == 4'd3;
    assign t_trig = t_ins <= 4'd3;
    logic       tr_c2;       // a trigonometric form sets C2
    logic       tr_nowr;     // ... and, out of range, writes and pushes nothing
    logic       tr_eng;      // the result is the engine's: inexact by definition
    logic       tr_under;    // a stack underflow, which a push form's overflow check must not override

    // ---- The arithmetic's operands. ----
    // `pa` and `pb` are the two values in the operation's own order, each
    // with the empty bit it was read with, and `pb`'s sign is flipped for a
    // subtract only where the arithmetic uses it: a NaN operand is delivered
    // with its own sign, so the NaN rule below reads the values as they are.
    logic [79:0] pa, pb;
    logic        pa_e0, pb_e0;      // ... and whether each was empty
    // A memory form's operand, converted: mval, cur_fmt and the normalising
    // shift's result all hold from the conversion until the operation ends.
    logic [79:0] m_val;
    assign m_val = ld_shift ? {ld_sign, sh_exp, mul_p[63:0]} : ld_v;
    cls_e        ca, cb;
    logic        sign_a, sign_b;
    assign ca = class_of(pa, pa_e0);
    assign cb = class_of(pb, pb_e0);
    assign sign_a = pa[79];
    assign sign_b = pb[79] ^ a_sub;

    // The effective exponent: a denormal's exponent field reads 0 and its
    // value is significand * 2^(1 - 16383 - 63), so one is 1 here and the
    // significand keeps its leading zeros until the pre-normalising shift.
    // Reading it this way also puts a pseudo-denormal (field 0 with bit 63
    // set) at the smallest normal's exponent, which is its value.
    function automatic logic signed [17:0] eff_e(input logic [79:0] v);
        eff_e = v[78:64] == 15'd0 ? 18'sd1 : $signed({3'b0, v[78:64]});
    endfunction

    // The effective exponent's low bit, which is all the square root's parity
    // needs. A denormal's effective exponent is 1, so its parity bit is 1;
    // every other value's is the exponent field's own bit 0. Subtracting the
    // pre-normalising shift flips it by that shift's low bit, so the parity
    // after normalisation is one XOR away and needs no subtract.
    function automatic logic eff_e0(input logic [79:0] v);
        eff_e0 = v[78:64] == 15'd0 ? 1'b1 : v[64];
    endfunction

    // ---- The operand classes that give a result without the datapath. ----
    // An empty register, an unsupported format, a NaN, an infinity and the
    // zeros (387 PRM section 3.1.7 and Table 3.5). Everything else is a
    // finite non-zero pair, which the datapath computes.
    logic        sp_hit;
    logic [79:0] sp_v;
    logic [5:0]  sp_fl;
    logic        sp_sf;
    // An operand that is empty, an unsupported format or a NaN: the result
    // and the flags are that operand's alone, so a denormal the memory
    // conversion already reported is dropped along with it.
    logic        sp_bad;
    // The operands' magnitudes compared, once: the compares' order, and the
    // larger of two NaNs' payloads -- a NaN has every exponent bit and the
    // significand's bit 63 set, so two NaNs' magnitudes order as their low
    // 63 bits do.
    logic [78:0] mag_a, mag_b;
    logic        mag_gt, mag_eq;
    assign mag_a = {pa[78:64] == 15'd0 ? 15'd1 : pa[78:64], pa[63:0]};
    assign mag_b = {pb[78:64] == 15'd0 ? 15'd1 : pb[78:64], pb[63:0]};
    assign mag_gt = mag_a > mag_b;
    assign mag_eq = mag_a == mag_b;
    assign sp_bad = ca == C_EMPTY || cb == C_EMPTY || ca == C_UNSUP || cb == C_UNSUP
                 || ca == C_QNAN || cb == C_QNAN || ca == C_SNAN || cb == C_SNAN;
    always_comb begin
        logic nan_a, nan_b, pick_a;
        sp_hit = 1'b1;
        sp_v = INDEFINITE;
        sp_fl = 6'd0;
        sp_sf = 1'b0;
        pick_a = 1'b1;
        nan_a = ca == C_QNAN || ca == C_SNAN;
        nan_b = cb == C_QNAN || cb == C_SNAN;
        if (ca == C_EMPTY || cb == C_EMPTY) begin
            // A stack underflow: invalid, the stack flag, and the real
            // indefinite in the destination.
            sp_fl = 6'b000001;
            sp_sf = 1'b1;
        end else if (ca == C_UNSUP || cb == C_UNSUP) begin
            sp_fl = 6'b000001;
        end else if (nan_a || nan_b) begin
            // One NaN is delivered quieted; two give the one with the larger
            // significand, and a signalling operand raises invalid. The
            // delivered NaN keeps its own sign, so a subtract's flip does not
            // reach it.
            if (nan_a && nan_b) begin
                // A quiet operand beats a signalling one, and otherwise the
                // larger significand wins (Intel's NaN rules; the host bench
                // settles it, where a quiet ST(0) beats a signalling memory
                // operand whose payload is larger).
                if (ca == C_SNAN && cb == C_QNAN) pick_a = 1'b0;
                else if (ca == C_QNAN && cb == C_SNAN) pick_a = 1'b1;
                else if (!mag_eq) pick_a = mag_gt;
                // Equal payloads: the positive one is delivered. The host
                // bench settles it both ways round -- a negative ST(0) with
                // a positive ST(1) of the same payload gives the positive
                // one, and so does the other way round -- so it is the sign
                // that decides and not which operand it is.
                else pick_a = !pa[79];
            end else
                pick_a = nan_a;
            sp_v = pick_a ? {pa[79:64], 2'b11, pa[61:0]} : {pb[79:64], 2'b11, pb[61:0]};
            if (ca == C_SNAN || cb == C_SNAN) sp_fl = 6'b000001;
        end else if (a_div) begin
            // The divide (387 PRM section 3.1.7 and Table 3.5). Zero over
            // zero and infinity over infinity are invalid; a finite non-zero
            // over zero is the DIVIDE-BY-ZERO exception, which is a
            // PRE-operation one, so unmasked it leaves the operands and TOP
            // alone and reports nothing else (slice 3's rule 1).
            if (ca == C_INF && cb == C_INF) sp_fl = 6'b000001;
            else if (ca == C_ZERO && cb == C_ZERO) sp_fl = 6'b000001;
            else if (ca == C_INF) sp_v = {sign_a ^ sign_b, 15'h7fff, 1'b1, 63'd0};
            else if (cb == C_INF) sp_v = {sign_a ^ sign_b, 79'd0};
            else if (cb == C_ZERO) begin
                sp_fl = 6'b000100;
                sp_v = {sign_a ^ sign_b, 15'h7fff, 1'b1, 63'd0};
            end else if (ca == C_ZERO) sp_v = {sign_a ^ sign_b, 79'd0};
            else sp_hit = 1'b0;
        end else if (a_mul) begin
            if (ca == C_INF || cb == C_INF) begin
                // Infinity times zero is invalid; otherwise an infinity with
                // the product's sign.
                if (ca == C_ZERO || cb == C_ZERO) sp_fl = 6'b000001;
                else sp_v = {sign_a ^ sign_b, 15'h7fff, 1'b1, 63'd0};
            end else if (ca == C_ZERO || cb == C_ZERO) begin
                sp_v = {sign_a ^ sign_b, 79'd0};
            end else
                sp_hit = 1'b0;
        end else begin
            if (ca == C_INF && cb == C_INF) begin
                // Infinity minus infinity is invalid; two of a sign give it.
                if (sign_a != sign_b) sp_fl = 6'b000001;
                else sp_v = {sign_a, 15'h7fff, 1'b1, 63'd0};
            end else if (ca == C_INF) sp_v = {sign_a, 15'h7fff, 1'b1, 63'd0};
            else if (cb == C_INF) sp_v = {sign_b, 15'h7fff, 1'b1, 63'd0};
            else if (ca == C_ZERO && cb == C_ZERO)
                // Two zeros of a sign give it; of opposite signs the sum is
                // positive, except under round down (387 PRM section 3.1.7).
                sp_v = {sign_a == sign_b ? sign_a : rc == 2'd1, 79'd0};
            else
                sp_hit = 1'b0;
        end
        // A denormal operand raises the denormal exception whatever the
        // operation does with it -- a real x87 gives the largest denormal
        // plus zero back with DE alone -- but not beside an operand that is
        // empty, unsupported or a NaN, where the 387 reports that operand's
        // own exception or none at all. The host bench found both halves.
        //
        // Slice 4 adds the third half, also measured: **a denormal operand
        // does not raise DE beside the divide's own invalid or
        // divide-by-zero either.** A pseudo-denormal divided by zero reports
        // ZE alone on the host, not DE and ZE, which is the same shape as
        // the rule above and as slice 3's rule 5 -- the operation's own
        // pre-operation exception is the only thing reported. Four of 684
        // cases say so.
        if (!sp_bad && !sp_fl[0] && !sp_fl[2] && (ca == C_DEN || cb == C_DEN))
            sp_fl[1] = 1'b1;
    end

    // ---- The compares (387 PRM, the FCOM and FUCOM entries). ----
    // C3 C2 C0 are 0 0 0 when ST(0) is above the operand, 0 0 1 below,
    // 1 0 0 equal, and 1 1 1 when the two are not comparable; C1 is cleared.
    // FCOM raises invalid for any NaN, FUCOM only for a signalling one -- a
    // quiet NaN answers "not comparable" without an exception, which is what
    // the unordered compares are for. An empty register is a stack
    // underflow as well as invalid.
    //
    // The order is a magnitude compare on the effective exponent and the
    // significand, which is the value's own order: a denormal's effective
    // exponent is the smallest normal's, so its smaller significand puts it
    // below, and a pseudo-denormal, whose value *is* the smallest normal's,
    // compares equal to it rather than below.
    logic [3:0] cmp_cc;
    logic [5:0] cmp_fl;
    logic       cmp_sf;
    always_comb begin
        logic        gt, lt, eq, uo, nan_q, nan_s;
        nan_q = ca == C_QNAN || cb == C_QNAN;
        nan_s = ca == C_SNAN || cb == C_SNAN;
        uo = ca == C_EMPTY || cb == C_EMPTY || ca == C_UNSUP || cb == C_UNSUP || nan_q || nan_s;
        cmp_fl = 6'd0;
        cmp_sf = 1'b0;
        if (ca == C_EMPTY || cb == C_EMPTY) begin
            cmp_fl = 6'b000001;
            cmp_sf = 1'b1;
        end else if (ca == C_UNSUP || cb == C_UNSUP || nan_s) cmp_fl = 6'b000001;
        else if (nan_q) begin
            if (!a_unord) cmp_fl = 6'b000001;
        end else if (ca == C_DEN || cb == C_DEN) cmp_fl = 6'b000010;
        gt = 1'b0;
        lt = 1'b0;
        eq = 1'b0;
        if (ca == C_ZERO && cb == C_ZERO) eq = 1'b1;     // +0 and -0 compare equal
        else if (ca == C_ZERO) begin gt = pb[79]; lt = !pb[79]; end
        else if (cb == C_ZERO) begin gt = !pa[79]; lt = pa[79]; end
        else if (pa[79] != pb[79]) begin gt = !pa[79]; lt = pa[79]; end
        else begin
            eq = mag_eq;
            gt = !mag_eq && (pa[79] != mag_gt);
            lt = !mag_eq && (pa[79] == mag_gt);
        end
        cmp_cc = uo ? 4'b1101 : eq ? 4'b1000 : lt ? 4'b0001 : 4'b0000;
    end

    // ---- The arithmetic's datapath. ----
    // The working value is a 67-bit field: a 65-bit integer part whose bits
    // 63:0 are the significand, with a guard and a round bit below it, and a
    // sticky bit of its own for what a shift dropped. Both operands are
    // normalised before the datapath sees them, so an add's alignment is the
    // only shift that drops bits and a subtract's cancellation is the only
    // one that needs a leading-zero count.
    logic signed [17:0] oa_e, ob_e;    // ... and their effective exponents
    logic [63:0]        wm;            // the working significand
    logic               wg, wrd, ws;   // ... its guard, round and sticky bits
    logic signed [17:0] we;            // ... and its exponent, biased by 16383
    logic               wsign;
    logic [5:0]         wfl;           // the flags the operands and the steps raised
    logic               wsf;           // ... and the stack flag
    logic [1:0]         wprec;         // the precision this operation rounds to
    logic               wtiny;         // the denormalising shift has been taken
    logic               wsat;          // FSCALE's scale saturated, so the true exponent is
                                       // out of the bias adjust's reach by construction
    logic [79:0]        ares, ares2;   // the result the apply writes, and FXTRACT's second
    logic [3:0]         acc;           // the condition codes it writes
    logic               acc_wr;
    logic               a_push;        // the form pushes (FXTRACT)

    logic [2:0]  a2_idx;               // the register the apply's second cycle writes

    // ---- The value the CPU stores. ----
    // A memory store's part of the converted value; FNSTCW's, FNSTSW's and
    // an environment's first three fields out of the words themselves (the
    // CPU builds fields 3 to 6, the x87 pointers, itself); and a save
    // image's chunk of the register the unit has read.
    always_comb begin
        if (iss_dec == X87_STCW) sval = {16'hffff, cw};
        else if (iss_dec == X87_STSW) sval = {16'hffff, sw_o};
        else if (iss_dec == X87_STENV || iss_dec == X87_SAVE) begin
            if (iss_part[5])
                sval = iss_part[1:0] == 2'd0 ? ra_val[31:0]
                     : iss_part[1:0] == 2'd1 ? ra_val[63:32] : {16'd0, ra_val[79:64]};
            else
                // A 32-bit layout stores these as dwords whose upper halves
                // are reserved and read all ones, as the empty socket's and
                // the oracle's do; a 16-bit layout stores the word alone.
                sval = iss_part[2:0] == 3'd0 ? {16'hffff, cw}
                     : iss_part[2:0] == 3'd1 ? {16'hffff, sw_o} : {16'hffff, tw_o};
        end else
            sval = iss_part[1:0] == 2'd0 ? sres[31:0]
                 : iss_part[1:0] == 2'd1 ? sres[63:32] : {16'd0, sres[79:64]};
    end
    assign nx = present && pnx;

    // ---- The sequencer. ----
    // A store's conversion runs while the instruction's first uop waits in
    // D; every other form's work starts at the instruction's commit, which
    // is where every architectural change happens. A load's work therefore
    // finishes after the instruction has retired, as a real 387's does with
    // BUSY# still active: the next ESC waits on the hold above.
    logic [2:0]  push_i, pop_i;
    assign push_i = top - 3'd1;
    assign pop_i = top;
    // ---- The arithmetic backend. ----
    // `fes_x87_core` takes the operands as they stand -- it normalises
    // denormals itself, so the A_PNA/A_PNB pre-normalising shifts are not on
    // this path -- and returns the result BEFORE rounding. Its `raw_t` and
    // A_RND's working registers are the same representation: the exponent is
    // biased by 16383 and signed, the significand's bit 66 is the integer
    // bit, and bits 2, 1 and 0 are the guard, round and sticky. The bit
    // positions were checked against round_pc at all three precisions rather
    // than assumed; the record records that check.
    //
    // The lanes raise IE, DE and ZE only -- never PE, UE or OE, which are the
    // rounding's -- so OR-ing `bk_raw.flags` into `pfl` cannot double-count
    // what A_RND is about to set.
    logic                     bk_req_valid, bk_req_ready, bk_raw_valid;
    logic [2:0]               bk_op;
    logic                     bk_cancel;
    fes_x87_pkg::raw_t        bk_raw;
    // The CPU's `flush` must NOT reach the backend. Arithmetic is entered
    // after the instruction commits (S_IDLE on `wb && wb_last`), and a
    // retired instruction deliberately runs on through a later squash
    // (`flush && started && !committed` below is the only thing that stops
    // it), exactly as a 387 does with BUSY# still active. A straight-through
    // flush would cancel a committed operation and leave the unit waiting for
    // a result that was thrown away.
    assign bk_cancel = reset || f1 || (flush && started && !committed);
    // The transcendental engine drives the same backend while it runs, one
    // operation at a time, rounded to nearest at extended precision.
    logic                     tr_start, tr_busy, tr_done, tr_req_valid, tr_fin_zero, tr_fin_sign;
    logic [2:0]               tr_req_op;
    logic [79:0]              tr_req_a, tr_req_b, tr_second;
    logic signed [17:0]       tr_fin_exp;
    logic [66:0]              tr_fin_sig;
    logic [1:0]               tr_second_mode;
    logic [2:0]               tr_prem_q;
    logic                     tr_prem_part, tr_rnd_pe, tr_rnd_c1;
    assign tr_start = seq == T_GO;
    // ---- Unified backend: shared fes_x87_slow + 4-stage II=1 fast pipe ----
    // Replaces fes_x87_core #(.PIPELINED(1'b0)) (9 DSP combinational fast lane)
    // with a 4-stage II=1 overlapped pipeline, 16-physical-register rename,
    // and a bit-exact 1-DSP narrow-24 FMUL with 9-limb iterative 64x64 fallback.
    // All stage registers use packed structs (no unpacked arrays of structs).
    localparam logic [2:0] XOP_ADD  = 3'(fes_x87_pkg::OP_ADD);
    localparam logic [2:0] XOP_SUB  = 3'(fes_x87_pkg::OP_SUB);
    localparam logic [2:0] XOP_MUL  = 3'(fes_x87_pkg::OP_MUL);
    localparam logic [2:0] XOP_DIV  = 3'(fes_x87_pkg::OP_DIV);
    localparam logic [2:0] XOP_SQRT = 3'(fes_x87_pkg::OP_SQRT);

    function automatic logic [6:0] fast_lzc67(input logic [66:0] x);
        if (x[66]) return 7'd0;
        if (x[65]) return 7'd1;
        if (x[64]) return 7'd2;
        if (x[63:0] == 64'd0) return 7'd67;
        return 7'd3 + {1'b0, fes_x87_pkg::normalization_shift(x[63:0])};
    endfunction

    function automatic logic signed [17:0] fast_biased(input logic [14:0] field);
        return field == 15'd0 ? 18'sd1 : $signed({3'd0, field});
    endfunction

    // Scalar / transcendental admission & serial denormal normalizer (from fes_x87_core g_serial).
    logic        sc_req_valid;
    logic [2:0]  sc_req_op;
    logic [79:0] sc_req_a, sc_req_b;
    logic [1:0]  sc_req_pc, sc_req_rc;
    assign sc_req_valid = tr_busy ? tr_req_valid : bk_req_valid;
    assign sc_req_op    = tr_busy ? tr_req_op    : bk_op;
    assign sc_req_a     = tr_busy ? tr_req_a     : pa;
    assign sc_req_b     = tr_busy ? tr_req_b     : pb;
    assign sc_req_pc    = tr_busy ? 2'd3         : wprec;
    assign sc_req_rc    = tr_busy ? 2'd0         : rc;

    logic        sc_is_slow, sc_norm_slow, sc_norm_busy, sc_norm_valid;
    logic        sc_disp_valid, sc_slow_reserved;
    logic        slow_ready, slow_valid, sc_fast_accept, sc_fast_ready;
    fes_x87_pkg::raw_t slow_raw;
    fes_x87_pkg::request_t sc_req_s, sc_norm;

    assign sc_is_slow   = (sc_req_op == XOP_DIV) || (sc_req_op == XOP_SQRT);
    assign sc_norm_slow = (sc_norm.op == fes_x87_pkg::OP_DIV) || (sc_norm.op == fes_x87_pkg::OP_SQRT);
    assign bk_req_ready = !(reset || f1) && !bk_cancel && !sc_norm_busy && !sc_disp_valid && !sc_norm_valid
                       && !(p1_valid && p1.is_scalar) && (sc_req_op != 3'd7)
                       && (!sc_is_slow || (slow_ready && !sc_slow_reserved));
    wire sc_accept = sc_req_valid && bk_req_ready;
    wire sc_op_needs_norm = (sc_norm.op != fes_x87_pkg::OP_CMP) && (sc_norm.op != fes_x87_pkg::OP_UCMP);
    wire sc_need_norm_a = sc_disp_valid && sc_op_needs_norm && sc_norm.ua.is_denormal && !sc_norm.ua.significand[63];
    wire sc_need_norm_b = sc_disp_valid && sc_op_needs_norm && (sc_norm.op != fes_x87_pkg::OP_SQRT)
                       && sc_norm.ub.is_denormal && !sc_norm.ub.significand[63];
    assign sc_norm_busy = sc_need_norm_a || sc_need_norm_b;
    wire [63:0] sc_nsig = sc_need_norm_a ? sc_norm.ua.significand : sc_norm.ub.significand;
    wire signed [17:0] sc_nexp = sc_need_norm_a ? sc_norm.ua.exponent : sc_norm.ub.exponent;
    wire sc_sh_byte = (sc_nsig[63:56] == 8'd0);
    wire [63:0] sc_nsig_next = sc_sh_byte ? {sc_nsig[55:0], 8'd0} : {sc_nsig[62:0], 1'b0};
    wire signed [17:0] sc_nexp_next = sc_nexp - (sc_sh_byte ? 18'sd8 : 18'sd1);
    wire sc_fast_fire = sc_norm_valid && !sc_norm_slow && sc_fast_ready;
    wire sc_slow_fire = sc_norm_valid && sc_norm_slow && slow_ready;

    always_comb begin
        sc_req_s.op   = fes_x87_pkg::op_t'(sc_req_op);
        sc_req_s.pc   = sc_req_pc;
        sc_req_s.rc   = sc_req_rc;
        sc_req_s.slot = 4'd0;
        sc_req_s.ua   = fes_x87_pkg::make_unpack(sc_req_a, sc_req_a[63:0], fast_biased(sc_req_a[78:64]));
        sc_req_s.ub   = fes_x87_pkg::make_unpack(sc_req_b, sc_req_b[63:0], fast_biased(sc_req_b[78:64]));
    end

    always_ff @(posedge clk) begin
        if (reset || f1 || bk_cancel) begin
            sc_disp_valid    <= 1'b0;
            sc_norm_valid    <= 1'b0;
            sc_slow_reserved <= 1'b0;
        end else begin
            if (sc_norm_busy) begin
                if (sc_need_norm_a) begin
                    sc_norm.ua.significand <= sc_nsig_next;
                    sc_norm.ua.exponent    <= sc_nexp_next;
                end else begin
                    sc_norm.ub.significand <= sc_nsig_next;
                    sc_norm.ub.exponent    <= sc_nexp_next;
                end
            end else if (!sc_norm_valid || sc_fast_fire || sc_slow_fire) begin
                if (sc_disp_valid) begin
                    sc_norm_valid <= 1'b1;
                    sc_disp_valid <= 1'b0;
                end else if (sc_accept) begin
                    sc_norm <= sc_req_s;
                    if (sc_req_a[63] && sc_req_b[63]) begin
                        sc_norm_valid <= 1'b1;
                    end else begin
                        sc_disp_valid <= 1'b1;
                        sc_norm_valid <= 1'b0;
                    end
                end else begin
                    sc_norm_valid <= 1'b0;
                end
            end
            if (slow_valid && !p4_sc_valid) sc_slow_reserved <= 1'b0;
            if (sc_accept && sc_is_slow)    sc_slow_reserved <= 1'b1;
        end
    end

    // Shared iterative divide / square root lane.
    fes_i486dx_x87_slow slow (
        .clk, .reset(reset || f1), .flush(bk_cancel),
        .in_valid(sc_norm_valid && sc_norm_slow), .in_ready(slow_ready), .req(sc_norm),
        .out_valid(slow_valid), .out_ready(!p4_sc_valid), .res(slow_raw)
    );

    // ---- 4-stage unified II=1 fast pipeline (p1 -> p2 -> p3 -> p4) ----
    typedef struct packed {
        logic        is_scalar;
        logic        is_pass;
        logic        is_cmp;
        logic        is_fild;
        logic        narrow24;
        logic        mul_needs_iter;
        logic        pass_special;
        logic        pass_zero;
        logic        pass_n24;
        logic [1:0]  pass_kind; // 0=copy(FLD ST/FST ST), 1=FCHS, 2=FABS
        logic [2:0]  op;        // XOP_ADD / XOP_SUB / XOP_MUL
        logic        is_mem;
        logic        rev;
        logic [31:0] mem32;
        logic [1:0]  pc, rc;
        logic        fwd_a_wb, fwd_b_wb;
        logic        wr_en;
        ptag_t       tag;
        logic [7:0]  c1_seq;
    } p1_t;

    typedef struct packed {
        logic               is_scalar, wr_en, special, is_mul, is_narrow24, subtract;
        logic [1:0]         pc, rc;
        ptag_t              tag;
        logic [7:0]         c1_seq;
        logic               sign;
        logic signed [17:0] exponent;
        logic [66:0]        larger, smaller;
        logic [79:0]        value;
        logic [5:0]         flags;
    } p2_t;

    typedef struct packed {
        logic               is_scalar, wr_en, special, is_mul;
        logic [1:0]         pc, rc;
        ptag_t              tag;
        logic [7:0]         c1_seq;
        logic               sign;
        logic signed [17:0] exponent;
        logic [66:0]        sum_norm;
        logic               carry;
        logic [79:0]        value;
        logic [5:0]         flags;
    } p3_t;

    typedef struct packed {
        logic              is_scalar, wr_en, denorm_done, was_tiny;
        ptag_t             tag;
        logic [7:0]        c1_seq;
        fes_x87_pkg::raw_t raw;
    } p4_t;

    logic p1_valid, p2_valid, p3_valid, p4_valid;
    p1_t  p1;
    p2_t  p2;
    p3_t  p3;
    p4_t  p4;
    logic [79:0] wb_reg_val;
    logic [7:0]  last_c1_seq;

    // Single 24x24->48 DSP multiplier shared between II=1 narrow-24 fast path
    // and 10-cycle iterative 22x22-limb wide-64 fallback.
    typedef enum logic [1:0] { M_IDLE = 2'd0, M_RUN = 2'd1, M_LAST = 2'd2 } mul_st_e;
    mul_st_e mul_state;
    logic [63:0]  mul_a, mul_b;
    logic         mul_sign, mul_de;
    logic signed [17:0] mul_exp;
    logic [3:0]   mul_idx;
    logic [2:0]   mul_sh_reg;
    logic [127:0] mul_acc, mul_shifted, mul_prod_128;
    logic [23:0]  dsp_a, dsp_b;
    (* multstyle = "dsp" *) logic [47:0] dsp_p_reg, dsp_p_comb;
    assign dsp_p_comb = dsp_a * dsp_b;

    wire p4_sc_valid = p4_valid && p4.is_scalar;
    assign bk_raw_valid = (p4_sc_valid || slow_valid) && !(reset || f1) && !bk_cancel;
    assign bk_raw       = p4_sc_valid ? p4.raw : slow_raw;

    assign pipe_busy = (p1_valid && !p1.is_scalar)
                    || (p2_valid && !p2.is_scalar)
                    || (p3_valid && !p3.is_scalar)
                    || (p4_valid && !p4.is_scalar);

    // Stage 4 stall (1-cycle denormalization before masked rounding) & safe forwarding.
    logic rnd_stall, p4_fwd_ok, p4_tiny_cond, p4_prec_carry, p4_disc_raw;
    logic [66:0] p4_rp;
    logic [63:0] p4_mag;
    logic signed [17:0] p4_e2;
    logic [5:0]  p4_res_fl;
    logic [79:0] p4_res_val;
    logic        p4_res_c1;

    assign rnd_stall = p4_valid && !p4.is_scalar && !p4.raw.special && !p4.denorm_done
                    && (p4.raw.significand != 67'd0) && (p4.raw.exponent < 18'sd1);
    assign p4_fwd_ok = p4_valid && !p4.is_scalar && !p4.raw.special && !rnd_stall
                    && (p4.raw.significand != 67'd0)
                    && (p4.raw.exponent >= 18'sd2) && (p4.raw.exponent <= 18'sd32765);

    always_comb begin
        case (p4.raw.pc)
            2'b00: begin
                p4_disc_raw   = |p4.raw.significand[42:0];
                p4_prec_carry = &p4.raw.significand[66:43];
                if (p4.raw.rc == 2'd0) p4_prec_carry = p4_prec_carry && p4.raw.significand[42];
            end
            2'b10: begin
                p4_disc_raw   = |p4.raw.significand[13:0];
                p4_prec_carry = &p4.raw.significand[66:14];
                if (p4.raw.rc == 2'd0) p4_prec_carry = p4_prec_carry && p4.raw.significand[13];
            end
            default: begin
                p4_disc_raw   = |p4.raw.significand[2:0];
                p4_prec_carry = &p4.raw.significand[66:3];
                if (p4.raw.rc == 2'd0) p4_prec_carry = p4_prec_carry && p4.raw.significand[2];
            end
        endcase
        if (p4.raw.rc != 2'd0)
            p4_prec_carry = p4_prec_carry && p4_disc_raw
                         && ((p4.raw.rc == 2'd1 && p4.raw.sign) || (p4.raw.rc == 2'd2 && !p4.raw.sign));
        p4_tiny_cond = (p4.raw.exponent < 18'sd0) || (p4.raw.exponent == 18'sd0 && !p4_prec_carry);

        p4_rp      = round_pc(p4.raw.significand[66:3], p4.raw.significand[2],
                              p4.raw.significand[1], p4.raw.significand[0],
                              p4.raw.sign, p4.raw.rc, p4.raw.pc);
        p4_mag     = p4_rp[66] ? 64'h8000_0000_0000_0000 : p4_rp[63:0];
        p4_e2      = p4.raw.exponent + (p4_rp[66] ? 18'sd1 : 18'sd0);
        p4_res_fl  = p4.raw.flags;
        p4_res_val = p4.raw.value;
        p4_res_c1  = 1'b0;
        if (p4.raw.special) begin
            p4_res_val = p4.raw.value;
            p4_res_fl  = p4.raw.flags;
            p4_res_c1  = 1'b0;
        end else if (p4.raw.significand == 67'd0) begin
            p4_res_val = {p4.raw.sign, 79'd0};
            p4_res_fl  = p4.raw.flags;
            p4_res_c1  = 1'b0;
        end else if (p4.denorm_done) begin
            p4_res_fl[5] = p4_res_fl[5] | p4_rp[65];
            if (p4.was_tiny && p4_rp[65]) p4_res_fl[4] = 1'b1;
            p4_res_val = {p4.raw.sign, (p4_mag == 64'd0 || !p4_mag[63]) ? 15'd0 : 15'd1, p4_mag};
            p4_res_c1  = p4_rp[64];
        end else if ((p4.raw.exponent > 18'sd32766) || (p4.raw.exponent == 18'sd32766 && p4_rp[66])) begin
            logic ovf_inf;
            ovf_inf      = (p4.raw.rc == 2'd0) || (p4.raw.rc == 2'd1 && p4.raw.sign) || (p4.raw.rc == 2'd2 && !p4.raw.sign);
            p4_res_fl[3] = 1'b1;
            p4_res_fl[5] = 1'b1;
            p4_res_c1    = ovf_inf;
            p4_res_val   = ovf_inf ? {p4.raw.sign, 15'h7fff, 64'h8000_0000_0000_0000}
                                   : {p4.raw.sign, 15'h7ffe, max_sig(p4.raw.pc)};
        end else begin
            p4_res_fl[5] = p4_res_fl[5] | p4_rp[65];
            p4_res_val   = {p4.raw.sign, p4_e2[14:0], p4_mag};
            p4_res_c1    = p4_rp[64];
        end
    end

    assign p4_rf_wr  = p4_valid && !p4.is_scalar && p4.wr_en && !rnd_stall;
    assign p4_rf_tag = p4.tag;
    assign p4_rf_val = p4_res_val;

    // Stage 1 combinational operand unpack, special cases, FADD compare, and FMUL DSP mux.
    logic [79:0] p1_mem_ext, p1_raw_a, p1_raw_b, p1_va, p1_vb;
    fes_x87_pkg::unpack_t p1_ua, p1_ub;
    logic p1_b_sign, p1_a_larger, p1_subtract, p1_narrow24, p1_is_mul, p1_needs_mul_iter, mul_stall;
    logic [63:0] p1_large_sig, p1_small_sig;
    logic [17:0] p1_distance;
    p2_t  p2_d;

    logic [1:0]  mul_ai, mul_bi;
    logic [21:0] mul_limb_a, mul_limb_b;

    always_comb begin
        case (mul_idx)
            4'd0: begin mul_ai = 2'd0; mul_bi = 2'd0; end
            4'd1: begin mul_ai = 2'd0; mul_bi = 2'd1; end
            4'd2: begin mul_ai = 2'd1; mul_bi = 2'd0; end
            4'd3: begin mul_ai = 2'd0; mul_bi = 2'd2; end
            4'd4: begin mul_ai = 2'd1; mul_bi = 2'd1; end
            4'd5: begin mul_ai = 2'd2; mul_bi = 2'd0; end
            4'd6: begin mul_ai = 2'd1; mul_bi = 2'd2; end
            4'd7: begin mul_ai = 2'd2; mul_bi = 2'd1; end
            default: begin mul_ai = 2'd2; mul_bi = 2'd2; end
        endcase
        case (mul_ai)
            2'd0:    mul_limb_a = mul_a[21:0];
            2'd1:    mul_limb_a = mul_a[43:22];
            default: mul_limb_a = {2'd0, mul_a[63:44]};
        endcase
        case (mul_bi)
            2'd0:    mul_limb_b = mul_b[21:0];
            2'd1:    mul_limb_b = mul_b[43:22];
            default: mul_limb_b = {2'd0, mul_b[63:44]};
        endcase
        case (mul_sh_reg)
            3'd0: mul_shifted = {84'd0, dsp_p_reg[43:0]};
            3'd1: mul_shifted = {62'd0, dsp_p_reg[43:0], 22'd0};
            3'd2: mul_shifted = {40'd0, dsp_p_reg[43:0], 44'd0};
            3'd3: mul_shifted = {20'd0, dsp_p_reg[41:0], 66'd0};
            default: mul_shifted = {dsp_p_reg[39:0], 88'd0};
        endcase
        mul_prod_128 = mul_acc + mul_shifted;
    end

    always_comb begin
        p1_mem_ext = (p1.mem32[30:0] == 31'd0)
                   ? {p1.mem32[31], 79'd0}
                   : {p1.mem32[31], (15'(p1.mem32[30:23]) + 15'd16256), 1'b1, p1.mem32[22:0], 40'd0};
        p1_raw_a = p1.fwd_a_wb ? wb_reg_val : ra_val_mem;
        p1_raw_b = p1.is_mem ? p1_mem_ext : (p1.fwd_b_wb ? wb_reg_val : rb_val);
        p1_va    = p1.rev ? p1_raw_b : p1_raw_a;
        p1_vb    = p1.rev ? p1_raw_a : p1_raw_b;
        if (p1.is_scalar) begin
            p1_ua = sc_norm.ua;
            p1_ub = sc_norm.ub;
        end else begin
            p1_ua = fes_x87_pkg::make_unpack(p1_va, p1_va[63:0], fast_biased(p1_va[78:64]));
            p1_ub = fes_x87_pkg::make_unpack(p1_vb, p1_vb[63:0], fast_biased(p1_vb[78:64]));
        end
        p1_is_mul  = !p1.is_pass && !p1.is_cmp && !p1.is_fild && (p1.op == XOP_MUL);
        p1_b_sign  = p1_ub.sign ^ (p1.op == XOP_SUB);
        p1_a_larger = p1_ub.is_zero
                   || (!p1_ua.is_zero && (p1_ua.exponent > p1_ub.exponent
                       || (p1_ua.exponent == p1_ub.exponent && p1_ua.significand >= p1_ub.significand)));
        p1_large_sig = p1_a_larger ? p1_ua.significand : p1_ub.significand;
        p1_small_sig = p1_a_larger ? p1_ub.significand : p1_ua.significand;
        p1_distance  = (p1_ua.is_zero || p1_ub.is_zero) ? 18'd0
                     : 18'(p1_a_larger ? p1_ua.exponent - p1_ub.exponent : p1_ub.exponent - p1_ua.exponent);
        p1_subtract  = p1_ua.sign != p1_b_sign;
        p1_narrow24  = p1.narrow24;

        p2_d             = '0;
        p2_d.is_scalar   = p1.is_scalar;
        p2_d.wr_en       = p1.wr_en;
        p2_d.is_mul      = p1_is_mul;
        p2_d.is_narrow24 = p1_narrow24;
        p2_d.subtract    = p1_subtract;
        p2_d.pc          = p1.pc;
        p2_d.rc          = p1.rc;
        p2_d.tag         = p1.tag;
        p2_d.c1_seq      = p1.c1_seq;
        p2_d.sign        = p1_is_mul ? (p1_ua.sign ^ p1_ub.sign) : (p1_a_larger ? p1_ua.sign : p1_b_sign);
        p2_d.exponent    = p1_is_mul ? (p1_ua.exponent + p1_ub.exponent - 18'sd16383)
                                     : (p1_a_larger ? p1_ua.exponent : p1_ub.exponent);
        p2_d.larger      = {p1_large_sig, 3'b000};
        p2_d.smaller     = {p1_small_sig, 3'b000};

        if (p1.is_pass) begin
            p2_d.special = 1'b1;
            p2_d.is_mul  = 1'b0;
            case (p1.pass_kind)
                2'd1:    p2_d.value = {~p1_raw_a[79], p1_raw_a[78:0]};
                2'd2:    p2_d.value = {1'b0, p1_raw_a[78:0]};
                default: p2_d.value = p1_raw_a;
            endcase
        end else if (p1.is_fild) begin
            logic [31:0] fild_mag;
            fild_mag    = p1.mem32[31] ? (~p1.mem32 + 32'd1) : p1.mem32;
            p2_d.is_mul = 1'b0;
            if (p1.mem32 == 32'd0) begin
                p2_d.special = 1'b1;
                p2_d.value   = 80'd0;
            end else begin
                p2_d.special  = 1'b0;
                p2_d.sign     = p1.mem32[31];
                p2_d.exponent = 18'sd16414;
                p2_d.larger   = {fild_mag, 35'd0};
                p2_d.smaller  = 67'd0;
                p2_d.subtract = 1'b0;
            end
        end else if (p1_ua.is_unsupported || p1_ub.is_unsupported || p1_ua.is_nan || p1_ub.is_nan) begin
            p2_d.special  = 1'b1;
            p2_d.value    = fes_x87_pkg::nan_value_u(p1_ua, p1_ub);
            p2_d.flags[0] = p1_ua.is_unsupported || p1_ub.is_unsupported
                         || fes_x87_pkg::is_snan_u(p1_ua) || fes_x87_pkg::is_snan_u(p1_ub);
        end else begin
            p2_d.flags[1] = p1_ua.is_denormal || p1_ub.is_denormal;
            if (p1_is_mul) begin
                if ((p1_ua.is_inf && p1_ub.is_zero) || (p1_ub.is_inf && p1_ua.is_zero)) begin
                    p2_d.special = 1'b1;
                    p2_d.value   = 80'hffffc000000000000000;
                    p2_d.flags   = 6'b000001;
                end else if (p1_ua.is_inf || p1_ub.is_inf) begin
                    p2_d.special = 1'b1;
                    p2_d.value   = {p2_d.sign, 15'h7fff, 64'h8000000000000000};
                end else if (p1_ua.is_zero || p1_ub.is_zero) begin
                    p2_d.special = 1'b1;
                    p2_d.value   = {p2_d.sign, 79'd0};
                end
            end else if (p1_ua.is_inf || p1_ub.is_inf) begin
                p2_d.special = 1'b1;
                if (p1_ua.is_inf && p1_ub.is_inf && p1_subtract) begin
                    p2_d.value = 80'hffffc000000000000000;
                    p2_d.flags = 6'b000001;
                end else begin
                    p2_d.value = {p1_ua.is_inf ? p1_ua.sign : p1_b_sign, 15'h7fff, 64'h8000000000000000};
                end
            end else if (p1_ua.is_zero && p1_ub.is_zero) begin
                p2_d.special = 1'b1;
                p2_d.value   = {p1_subtract ? (p1.rc == 2'b01) : p1_ua.sign, 79'd0};
            end
        end

        p1_needs_mul_iter = (mul_state != M_IDLE) || (p1_valid && p1.mul_needs_iter);
        mul_stall         = p1_needs_mul_iter && (mul_state != M_LAST);
        if (mul_state == M_LAST) begin
            p2_d.special     = 1'b0;
            p2_d.is_mul      = 1'b1;
            p2_d.is_narrow24 = 1'b0;
            p2_d.sign        = mul_sign;
            p2_d.flags       = {4'd0, mul_de, 1'b0};
            p2_d.exponent    = mul_exp + $signed({17'd0, mul_prod_128[127]});
            p2_d.larger      = mul_prod_128[127] ? {mul_prod_128[127:62], |mul_prod_128[61:0]}
                                                 : {mul_prod_128[126:61], |mul_prod_128[60:0]};
        end

        if (mul_state == M_IDLE) begin
            dsp_a = p1_ua.significand[63:40];
            dsp_b = p1_ub.significand[63:40];
        end else begin
            dsp_a = {2'd0, mul_limb_a};
            dsp_b = {2'd0, mul_limb_b};
        end
    end

    // Store FADD alignment distance in p2_d.smaller? No, align right into p2 register
    // on p1->p2 OR keep a 18-bit distance field? Use a dedicated 18-bit p2_dist FF so
    // FADD right-shift sits cleanly in stage 2 (balanced timing with 68-bit add/sub).
    logic [6:0] p2_dist;

    // Stage 2 combinational: FADD align + add/sub, narrow-24 normalize.
    p3_t p3_d;
    always_comb begin
        logic [66:0] s2_sm;
        logic [67:0] s2_sum;
        s2_sm  = fes_x87_pkg::shr_sticky(p2.smaller, {11'd0, p2_dist});
        s2_sum = p2.subtract ? ({1'b0, p2.larger} - {1'b0, s2_sm})
                             : ({1'b0, p2.larger} + {1'b0, s2_sm});
        p3_d           = '0;
        p3_d.is_scalar = p2.is_scalar;
        p3_d.wr_en     = p2.wr_en;
        p3_d.special   = p2.special;
        p3_d.is_mul    = p2.is_mul;
        p3_d.pc        = p2.pc;
        p3_d.rc        = p2.rc;
        p3_d.tag       = p2.tag;
        p3_d.c1_seq    = p2.c1_seq;
        p3_d.sign      = p2.sign;
        p3_d.value     = p2.value;
        p3_d.flags     = p2.flags;
        if (p2.is_mul && !p2.special) begin
            if (p2.is_narrow24) begin
                p3_d.exponent = p2.exponent + $signed({17'd0, dsp_p_reg[47]});
                p3_d.sum_norm = dsp_p_reg[47] ? {dsp_p_reg, 19'd0} : {dsp_p_reg[46:0], 20'd0};
            end else begin
                p3_d.exponent = p2.exponent;
                p3_d.sum_norm = p2.larger;
            end
        end else begin
            p3_d.exponent = p2.exponent;
            p3_d.sum_norm = s2_sum[67] ? {s2_sum[67:2], |s2_sum[1:0]} : s2_sum[66:0];
            p3_d.carry    = s2_sum[67];
        end
    end

    // Stage 3 combinational: FADD LZC + normalize, emit raw_t.
    p4_t p4_d;
    always_comb begin
        logic [6:0] s3_lz;
        s3_lz            = 7'd0;
        p4_d             = '0;
        p4_d.is_scalar   = p3.is_scalar;
        p4_d.wr_en       = p3.wr_en;
        p4_d.denorm_done = 1'b0;
        p4_d.was_tiny    = 1'b0;
        p4_d.tag         = p3.tag;
        p4_d.c1_seq      = p3.c1_seq;
        p4_d.raw.slot    = 4'd0;
        p4_d.raw.pc      = p3.pc;
        p4_d.raw.rc      = p3.rc;
        p4_d.raw.sign    = p3.sign;
        p4_d.raw.special = p3.special;
        p4_d.raw.value   = p3.value;
        p4_d.raw.flags   = p3.flags;
        p4_d.raw.cc      = 3'd0;
        if (p3.is_mul || p3.special) begin
            p4_d.raw.exponent    = p3.exponent;
            p4_d.raw.significand = p3.sum_norm;
        end else begin
            s3_lz                = p3.carry ? 7'd0 : fast_lzc67(p3.sum_norm);
            p4_d.raw.significand = p3.sum_norm << s3_lz;
            p4_d.raw.exponent    = p3.exponent + $signed({17'd0, p3.carry}) - $signed({11'd0, s3_lz});
            if (p3.sum_norm == 67'd0)
                p4_d.raw.sign = (p3.rc == 2'b01);
        end
    end

    // Fast 1-cycle FCOM/FCOMP/FCOMPP comparison (guaranteed NORM/ZERO operands).
    logic [3:0] cmp_fast_cc;
    always_comb begin
        logic za, zb, c_eq, c_gt;
        za   = (p1_va[78:64] == 15'd0) && (p1_va[63:0] == 64'd0);
        zb   = (p1_vb[78:64] == 15'd0) && (p1_vb[63:0] == 64'd0);
        c_eq = (p1_va[78:0] == p1_vb[78:0]);
        c_gt = (p1_va[78:0] > p1_vb[78:0]);
        if (za && zb)
            cmp_fast_cc = 4'b1000;
        else if (za)
            cmp_fast_cc = p1_vb[79] ? 4'b0000 : 4'b0001;
        else if (zb)
            cmp_fast_cc = p1_va[79] ? 4'b0001 : 4'b0000;
        else if (p1_va[79] != p1_vb[79])
            cmp_fast_cc = p1_va[79] ? 4'b0001 : 4'b0000;
        else
            cmp_fast_cc = c_eq ? 4'b1000 : ((p1_va[79] == c_gt) ? 4'b0001 : 4'b0000);
    end

    // Stage 1 combinational pass-through writeback (FLD ST/FST ST/FCHS/FABS).
    always_comb begin
        case (p1.pass_kind)
            2'd1:    p1_pass_val = {~p1_raw_a[79], p1_raw_a[78:0]};
            2'd2:    p1_pass_val = {1'b0, p1_raw_a[78:0]};
            default: p1_pass_val = p1_raw_a;
        endcase
    end
    assign p1_pass_wb     = p1_valid && !p1.is_scalar && p1.is_pass && !p4_rf_wr && !rnd_stall && !mul_stall;
    assign p1_pass_fwd_ok = p1_pass_wb && p1.wr_en && !p1.pass_special;

    wire pipe_ready = !rnd_stall && !mul_stall;
    assign sc_fast_ready = pipe_ready && !pipe_do_arith && !pipe_do_unary && !pipe_do_cmp && !pipe_do_fild;
    assign sc_fast_accept = sc_norm_valid && !sc_norm_slow && sc_fast_ready;
    // x is ST(0) and y ST(1): a two-operand form has them in `pb`
    // and `pa`, a one-operand form has x in `pa`.
    fes_i486dx_x87_trans trans (
        .clk, .reset(reset || f1), .cancel(bk_cancel),
        .start(tr_start), .instruction(t_ins), .rc(rc),
        .xs(t_two ? pb[79] : pa[79]), .xe((t_two ? ob_e : oa_e) - 18'sd16383),
        .xm(t_two ? pb[63:0] : pa[63:0]),
        .ys(t_exact ? pb[79] : pa[79]), .ye((t_exact ? ob_e : oa_e) - 18'sd16383),
        .ym(t_exact ? pb[63:0] : pa[63:0]), .bcd(mval[71:0]),
        .req_valid(tr_req_valid), .req_ready(bk_req_ready), .req_op(tr_req_op),
        .req_a(tr_req_a), .req_b(tr_req_b), .raw_valid(bk_raw_valid), .raw(bk_raw),
        .busy(tr_busy), .done(tr_done), .fin_zero(tr_fin_zero), .fin_sign(tr_fin_sign),
        .fin_exp(tr_fin_exp), .fin_sig(tr_fin_sig), .second_mode(tr_second_mode),
        .second(tr_second), .prem_q(tr_prem_q), .prem_part(tr_prem_part),
        .rnd_pe(tr_rnd_pe), .rnd_c1(tr_rnd_c1)
    );
    // The decoded operation, from the same form bits the sequencer's datapath
    // reads. `pb`'s sign already carries `a_sub` through `sign_b`, but the
    // backend takes the operands as stored, so a subtract is OP_SUB rather
    // than an add of a negated operand.
    always_comb begin
        if (cur == X87_SQRT)      bk_op = 3'(fes_x87_pkg::OP_SQRT);
        else if (cur == X87_DIV)  bk_op = 3'(fes_x87_pkg::OP_DIV);
        else if (a_mul)           bk_op = 3'(fes_x87_pkg::OP_MUL);
        else if (a_sub)           bk_op = 3'(fes_x87_pkg::OP_SUB);
        else                      bk_op = 3'(fes_x87_pkg::OP_ADD);
    end
    // The forms the backend answers directly. FRNDINT, FSCALE, FXTRACT, FPREM
    // and FPREM1 run on the transcendental engine, which drives the backend
    // itself (#2027 slice 6).
    logic bk_setup_arith;
    // The usual finite add/subtract/multiply can offer its captured
    // operands during setup. A missed handshake proceeds through A_OP.
    assign bk_setup_arith = seq == A_SETUP && cur == X87_ARITH
                          && !sp_hit && ca == C_NORM && cb == C_NORM;
    assign bk_req_valid = (seq == A_OP && bk_form) || bk_setup_arith;
    // How many operations of each kind the backend has been offered and has
    // taken. Nothing reads these in hardware, so synthesis removes them; the
    // `verilator public_flat_rd` attribute is what lets a bench read them, and
    // it is the whole mechanism -- no port is added, so no other instantiation
    // of fes_i386_cpu changes. The lockstep run reports them per operation,
    // because a green lockstep that issued no arithmetic proves nothing: on a
    // slice-2 base every arithmetic form decodes to X87_UNIMPL and the gate
    // would pass having reached the backend zero times.
    logic [31:0] bk_offered [0:7] /* verilator public_flat_rd */;
    logic [31:0] bk_taken [0:7] /* verilator public_flat_rd */;
    // No reset: a lockstep run resets the CPU between programs and the count
    // is wanted over the whole run, not the last program.
    always_ff @(posedge clk) begin
        if (bk_req_valid) bk_offered[bk_op] <= bk_offered[bk_op] + 32'd1;
        if (bk_req_valid && bk_req_ready) bk_taken[bk_op] <= bk_taken[bk_op] + 32'd1;
        if (pipe_do_arith) begin
            bk_offered[h_arith_op] <= bk_offered[h_arith_op] + 32'd1;
            bk_taken[h_arith_op]   <= bk_taken[h_arith_op] + 32'd1;
        end
    end
    logic bk_form;
    assign bk_form = cur == X87_ARITH || cur == X87_DIV || cur == X87_SQRT;

    assign busy = seq != S_IDLE || rw_en;

    // Only these one-uop instructions may be accepted ahead of the
    // executor. Any control/store/WAIT, unmasked environment, or instruction
    // with multiple (possibly faulting) operand accesses keeps the original
    // issue and WB protocol. With all exceptions masked an accepted older
    // operation cannot raise the board's asynchronous BUSY# latch.
    // ---- Overlapped issue decode & free-tag allocator ----
    logic        q_candidate, q_work, q_idle, q_pipe_open, q_can_bypass, q_normal32, q_early_pop;
    logic        h_is_mem, h_is_reg_i, h_is_pop, h_dsti, h_rev, h_is_arith;
    logic        h_is_push32, h_is_push_i32, h_is_fchs_fabs, h_is_fld_st, h_is_fst_st, h_is_fstp_st;
    logic        h_is_cmp_m32, h_is_cmp_reg, h_is_fcompp, h_is_cmp, h_cmp_pop1, h_cmp_pop2, h_cmp_ea, h_cmp_eb;
    logic [2:0]  h_cmp_ti_idx;
    ptag_t       h_cmp_tb;
    logic        h_pipe_elig_arith, h_pipe_elig_unary, h_pipe_elig_cmp;
    logic [2:0]  h_arith_op, h_dst_slot, h_u_dst_slot;
    logic        h_ea, h_eb, h_u_wr;
    ptag_t       h_ta, h_tb, h_t0, h_ti;
    logic        h_has_free_tag;
    logic        h_p1_match_a, h_p1_match_b, h_p1_fwd_a, h_p1_fwd_b, h_p4_fwd_a, h_p4_fwd_b;
    logic        h_p4_match_a, h_p4_match_b, h_cls_ok_a, h_cls_ok_b;
    logic        h_raw_a, h_raw_b, h_fwd_a, h_fwd_b;
    ptag_t       h_src_a;
    logic        p4_fwd_n24, h_n24_a, h_n24_b, h_z_a, h_z_b, sc_n24, sc_spec;
    logic        pipe_do_arith, pipe_do_unary, pipe_do_cmp, pipe_do_fild, pipe_raw_stall, pipe_drain_stall;

    always_comb begin
        logic [2:0] sp;
        q_slot_t    slot;
        q_all_st_or_nop = 1'b1;
        sp              = 3'd0;
        for (int k = 0; k < QUEUE_DEPTH; k++) begin
            slot = q_slot_t'(q_head) + q_slot_t'(k);
            if (q_ptr_t'(k) < q_count) begin
                if (q_kind[slot] == QK_NORM) q_all_st_or_nop = 1'b0;
                if (q_kind[slot] == QK_ST_POP) sp = sp + 3'd1;
            end
        end
        q_spec_pops = sp;
    end
    assign spec_top  = top + q_spec_pops;
    assign head_kind = head_kind_r;
    assign head_meta = q_st_meta[q_slot_t'(q_head)];

    assign q_candidate = iss_first && iss_last && !iss_wait && (&cw[5:0])
                      && ((iss_op[10:8] == 3'b000 && (iss_dec == X87_ARITH || iss_dec == X87_DIV || iss_dec == X87_CMP))
                          || iss_op[10:4] == 7'h4c  // DC C0..CF: FADD/FMUL ST(i), ST
                          || iss_op[10:4] == 7'h4e  // DC E0..EF: FSUBR/FSUB ST(i), ST
                          || iss_op[10:4] == 7'h4f  // DC F0..FF: FDIVR/FDIV ST(i), ST
                          || iss_op[10:4] == 7'h6c  // DE C0..CF: FADDP/FMULP ST(i), ST
                          || iss_op[10:4] == 7'h6e  // DE E0..EF: FSUBRP/FSUBP ST(i), ST
                          || iss_op[10:4] == 7'h6f  // DE F0..FF: FDIVRP/FDIVP ST(i), ST
                          || iss_op == 11'h6d9      // DE D9: FCOMPP
                          || iss_dec == X87_XCH
                          || iss_op == 11'h1e0 || iss_op == 11'h1e1  // FCHS / FABS
                          || iss_op[10:3] == 8'h38  // D9 C0..C7: FLD ST(i)
                          || iss_op[10:4] == 7'h5d  // DD D0..DF: FST/FSTP ST(i)
                          || (iss_dec == X87_LD_M && iss_op[10:8] == 3'b001 && iss_fmt == X87F_F32)
                          || (iss_dec == X87_LD_M && iss_op[10:8] == 3'b011 && iss_fmt == X87F_I32));
    assign q_stsw_fast = iss_first && iss_last && !iss_wait
                      && (iss_dec == X87_STSW || iss_dec == X87_STCW)
                      && !started && !busy && q_count == 0 && !q_active && !pipe_busy;
    assign q_accept = present && iss && (&cw[5:0]) && !latched && nw == 0
                   && ((q_candidate && (q_active || pipe_busy || (!started && !busy))) || q_stsw_fast);
    assign spec_store_go = val_form && iss_first && iss_last && (&cw[5:0])
                        && q_all_st_or_nop && (q_count < q_ptr_t'(QUEUE_DEPTH));
    assign scalar_iss = iss && !q_accept && !q_active && !pipe_busy && (q_count == 0 || spec_store_go);
    assign hold = q_accept ? q_count == q_ptr_t'(QUEUE_DEPTH)
                           : (scalar_hold || (present && iss && !unbuilt && ((q_count != 0 && !spec_store_go) || q_active || pipe_busy)));
    assign q_st_enq = (seq == S_RDY) && scalar_iss && iss_fire && !flush && (&cw[5:0])
                   && iss_first && iss_last && !fired && (cur == X87_ST_M || cur == X87_STP_M);
    assign q_enqueue = q_accept && !hold && iss_fire && !flush;
    // The scalar interface gives flush priority over an uncommitted ESC
    // even when its WB pulse is present on the same edge.
    assign q_commit = wb && wb_last && !flush && q_wbptr != q_tail;
    assign scalar_wb = wb && q_wbptr == q_tail && !q_active && !pipe_busy;
    assign head_op = head_op_r;
    // On an empty committed prefix, the first retiring instruction can go
    // directly to the executor; its load operand is on the WB bus this edge.
    assign head_mem = q_head == q_wbptr ? wb_val : q_mem[q_slot_t'(q_head)];
    assign q_work = q_head != q_wbptr || q_commit;
    assign q_idle = !busy && !started && nw == 0 && !pipe_busy;
    assign q_pipe_open = !busy && !started && nw == 0 && !latched;
    assign q_can_bypass = q_active && q_captured;
    assign q_nop_pop = q_work && (head_kind == QK_NOP) && !q_active && !pipe_busy;
    assign q_st_pop  = q_work && (head_kind == QK_ST || head_kind == QK_ST_POP) && !q_active && !pipe_busy;
    // Only a retired, masked DE arithmetic operation with two occupied operands can pop
    // during capture. Empty operands and FCOMPP take the scalar path.
    assign q_early_pop = q_active && seq == A_CAP && cur != X87_CMP && cur_op_raw[10:9] == 2'b11
                      && !empty[top] && !empty[top + cur_i];
    assign q_swap_slot = top + head_op[2:0];
    assign wb_zero32 = (wb_val[30:0] == 31'd0);
    assign wb_normal32 = (wb_val[30:23] != 8'd0 && wb_val[30:23] != 8'hff) || wb_zero32;
    assign q_normal32 = (q_head == q_wbptr) ? wb_normal32 : q_norm32[q_slot_t'(q_head)];
    assign head_mem_zero32 = (q_head == q_wbptr) ? wb_zero32 : q_zero32[q_slot_t'(q_head)];
    assign h_is_push32 = head_dec_r[23] && q_normal32 && empty[push_i];
    assign h_is_push_i32 = head_dec_r[24] && empty[push_i];
    assign q_push_val = head_mem_zero32 ? {head_mem[31], 79'd0}
                      : {head_mem[31], (15'(head_mem[30:23]) + 15'd16256), 1'b1, head_mem[22:0], 40'd0};

    // Free physical tag finder (marks architectural slots and in-flight non-scalar tags).
    // Uses a function loop and explicit assignments (avoids locked-Yosys for-loop quirk in always_comb).
    function automatic logic [P_BITS:0] find_free_tag(input logic [N_PHYS-1:0] used_mask);
        find_free_tag = '0;
        for (int idx = N_PHYS - 1; idx >= 0; idx--) begin
            if (!used_mask[idx])
                find_free_tag = {1'b1, ptag_t'(idx)};
        end
    endfunction

    always_comb begin
        logic [N_PHYS-1:0] used;
        logic [P_BITS:0]   free_pick;
        used = (N_PHYS'(1) << reg_name[0]) | (N_PHYS'(1) << reg_name[1])
             | (N_PHYS'(1) << reg_name[2]) | (N_PHYS'(1) << reg_name[3])
             | (N_PHYS'(1) << reg_name[4]) | (N_PHYS'(1) << reg_name[5])
             | (N_PHYS'(1) << reg_name[6]) | (N_PHYS'(1) << reg_name[7]);
        if (p1_valid && !p1.is_scalar && p1.wr_en) used |= (N_PHYS'(1) << p1.tag);
        if (p2_valid && !p2.is_scalar && p2.wr_en) used |= (N_PHYS'(1) << p2.tag);
        if (p3_valid && !p3.is_scalar && p3.wr_en) used |= (N_PHYS'(1) << p3.tag);
        if (p4_valid && !p4.is_scalar && p4.wr_en) used |= (N_PHYS'(1) << p4.tag);
        if (q_active && q_captured)                used |= (N_PHYS'(1) << q_arith_tag);
        free_pick      = find_free_tag(used);
        h_has_free_tag = free_pick[P_BITS];
        h_free_tag     = free_pick[P_BITS-1:0];
    end

    // Pre-decode static queue-opcode fields on enqueue and mirror the head entry
    // in registers so q_start / pipe_do_* never decode through q_op[q_head].
    function automatic logic [25:0] decode_q_op(input logic [10:0] op);
        logic       is_d8, is_dc, is_de, is_mem, is_reg_i, is_pop, dsti;
        logic [2:0] aop;
        logic       rev, is_arith, is_cmp_m32, is_cmp_reg, is_fcompp, is_cmp, cmp_pop1;
        logic [2:0] cmp_ti_idx;
        logic       is_fchs_fabs, is_fld_st, is_fst_st, is_fstp_st, u_wr;
        logic       is_swap_op, is_fstp0_op, is_push32_op, is_push_i32_op;
        is_d8    = (op[10:8] == 3'b000);
        is_dc    = (op[10:8] == 3'b100);
        is_de    = (op[10:8] == 3'b110);
        is_mem   = is_d8 && (op[7:6] != 2'b11);
        is_reg_i = (op[7:6] == 2'b11) && (is_d8 || is_dc || is_de);
        is_pop   = is_de && (op[7:6] == 2'b11);
        dsti     = (is_dc || is_de) && (op[7:6] == 2'b11);
        case (op[5:3])
            3'd0:    aop = XOP_ADD;
            3'd1:    aop = XOP_MUL;
            3'd4,
            3'd5:    aop = XOP_SUB;
            default: aop = 3'd7;
        endcase
        rev          = (aop == XOP_SUB)
                    && (is_reg_i ? (dsti ? !op[3] : op[3]) : (op[5:3] == 3'd5));
        is_arith     = (is_mem || is_reg_i) && (aop != 3'd7);
        is_cmp_m32   = is_d8 && (op[7:6] != 2'b11) && (op[5:4] == 2'b01);
        is_cmp_reg   = (op[10:4] == 7'b000_1101);
        is_fcompp    = (op == 11'h6d9);
        is_cmp       = is_cmp_m32 || is_cmp_reg || is_fcompp;
        cmp_pop1     = (is_cmp_m32 || is_cmp_reg) && op[3];
        cmp_ti_idx   = is_fcompp ? 3'd1 : op[2:0];
        is_fchs_fabs = (op == 11'h1e0) || (op == 11'h1e1);
        is_fld_st    = (op[10:3] == 8'h38);
        is_fst_st    = (op[10:4] == 7'h5d);
        is_fstp_st   = is_fst_st && op[3];
        u_wr         = is_fchs_fabs || is_fld_st || (is_fst_st && !(is_fstp_st && op[2:0] == 3'd0));
        is_swap_op   = (op[10:3] == 8'h39);
        is_fstp0_op  = (op == 11'h5d8);
        is_push32_op   = (op[10:8] == 3'd1) && (op[7:6] != 2'b11) && (op[5:3] == 3'd0);
        is_push_i32_op = (op[10:8] == 3'b011) && (op[7:6] != 2'b11) && (op[5:3] == 3'd0);
        decode_q_op  = {u_wr, is_push_i32_op, is_push32_op, is_fstp0_op, is_swap_op,
                        is_fstp_st, is_fst_st, is_fld_st, is_fchs_fabs,
                        cmp_ti_idx, cmp_pop1, is_cmp, is_fcompp, is_cmp_reg, is_cmp_m32,
                        rev, aop, dsti, is_pop, is_reg_i, is_mem, is_arith};
    endfunction

    always_comb begin
        h_is_arith   = head_dec_r[0];
        h_is_mem     = head_dec_r[1];
        h_is_reg_i   = head_dec_r[2];
        h_is_pop     = head_dec_r[3];
        h_dsti       = head_dec_r[4];
        h_arith_op   = head_dec_r[7:5];
        h_rev        = head_dec_r[8];
        h_dst_slot   = h_dsti ? (top + head_op_r[2:0]) : top;
        h_ea         = h_dsti ? empty[top + head_op_r[2:0]] : empty[top];
        h_eb         = h_dsti ? empty[top] : (h_is_mem ? 1'b0 : empty[top + head_op_r[2:0]]);
        h_ta         = reg_name[h_dsti ? (top + head_op_r[2:0]) : top];
        h_tb         = reg_name[h_dsti ? top : (top + head_op_r[2:0])];
        h_t0         = reg_name[top];
        h_ti         = reg_name[top + head_op_r[2:0]];

        h_is_cmp_m32   = head_dec_r[9];
        h_is_cmp_reg   = head_dec_r[10];
        h_is_fcompp    = head_dec_r[11];
        h_is_cmp       = head_dec_r[12];
        h_cmp_pop1     = head_dec_r[13];
        h_cmp_pop2     = h_is_fcompp;
        h_cmp_ti_idx   = head_dec_r[16:14];
        h_is_fchs_fabs = head_dec_r[17];
        h_is_fld_st    = head_dec_r[18];
        h_is_fst_st    = head_dec_r[19];
        h_is_fstp_st   = head_dec_r[20];
        h_u_wr         = head_dec_r[25];
        h_u_dst_slot   = h_is_fld_st ? push_i : (h_is_fst_st ? (top + head_op_r[2:0]) : top);
        h_cmp_tb       = reg_name[top + h_cmp_ti_idx];
        h_cmp_ea       = empty[top];
        h_cmp_eb       = h_is_cmp_m32 ? 1'b0 : empty[top + h_cmp_ti_idx];

        h_src_a        = h_is_arith ? h_ta : (h_is_fld_st ? h_ti : h_t0);

        // RAW hazard and 1-mux forwarding checks against p1..p4.
        h_p1_match_a = p1_valid && !p1.is_scalar && p1.wr_en && (p1.tag == h_src_a);
        h_p1_match_b = (h_is_arith && !h_is_mem && p1_valid && !p1.is_scalar && p1.wr_en && (p1.tag == h_tb))
                    || (h_is_cmp && !h_is_cmp_m32 && p1_valid && !p1.is_scalar && p1.wr_en && (p1.tag == h_cmp_tb));
        h_p4_match_a = p4_valid && !p4.is_scalar && p4.wr_en && (p4.tag == h_src_a);
        h_p4_match_b = (h_is_arith && !h_is_mem && p4_valid && !p4.is_scalar && p4.wr_en && (p4.tag == h_tb))
                    || (h_is_cmp && !h_is_cmp_m32 && p4_valid && !p4.is_scalar && p4.wr_en && (p4.tag == h_cmp_tb));
        h_p1_fwd_a   = h_p1_match_a && p1_pass_fwd_ok;
        h_p1_fwd_b   = h_p1_match_b && p1_pass_fwd_ok;
        h_p4_fwd_a   = h_p4_match_a && p4_fwd_ok;
        h_p4_fwd_b   = h_p4_match_b && p4_fwd_ok;
        h_fwd_a      = h_p4_fwd_a || h_p1_fwd_a;
        h_fwd_b      = h_p4_fwd_b || h_p1_fwd_b;
        h_raw_a      = (h_p1_match_a && !p1_pass_fwd_ok)
                    || (p2_valid && !p2.is_scalar && p2.wr_en && (p2.tag == h_src_a))
                    || (p3_valid && !p3.is_scalar && p3.wr_en && (p3.tag == h_src_a))
                    || (h_p4_match_a && !p4_fwd_ok);
        h_raw_b      = (h_is_arith && !h_is_mem && (
                       (h_p1_match_b && !p1_pass_fwd_ok)
                    || (p2_valid && !p2.is_scalar && p2.wr_en && (p2.tag == h_tb))
                    || (p3_valid && !p3.is_scalar && p3.wr_en && (p3.tag == h_tb))
                    || (h_p4_match_b && !p4_fwd_ok)))
                    || (h_is_cmp && !h_is_cmp_m32 && (
                       (h_p1_match_b && !p1_pass_fwd_ok)
                    || (p2_valid && !p2.is_scalar && p2.wr_en && (p2.tag == h_cmp_tb))
                    || (p3_valid && !p3.is_scalar && p3.wr_en && (p3.tag == h_cmp_tb))
                    || (h_p4_match_b && !p4_fwd_ok)));

        // Treat in-flight p1..p4 tags as eligible until checked by h_raw_*.
        // For settled tags, require NORM/ZERO (cls_bits[1] == 0).
        h_cls_ok_a = h_raw_a || h_fwd_a || !cls_bits[h_is_cmp ? h_t0 : h_ta][1];
        h_cls_ok_b = h_is_cmp ? (h_is_cmp_m32 || h_raw_b || h_fwd_b || !cls_bits[h_cmp_tb][1])
                              : (h_is_mem || h_raw_b || h_fwd_b || !cls_bits[h_tb][1]);

        h_pipe_elig_arith = h_is_arith && !h_ea && !h_eb && (!h_is_mem || q_normal32) && h_cls_ok_a && h_cls_ok_b;
        h_pipe_elig_unary = (h_is_fchs_fabs && !empty[top])
                         || (h_is_fld_st && !empty[top + head_op[2:0]] && empty[push_i])
                         || (h_is_fst_st && !empty[top] && head_op != 11'h5d8);
        h_pipe_elig_cmp   = h_is_cmp && !h_cmp_ea && !h_cmp_eb && (!h_is_cmp_m32 || q_normal32) && h_cls_ok_a && h_cls_ok_b;

        pipe_do_arith    = 1'b0;
        pipe_do_unary    = 1'b0;
        pipe_do_cmp      = 1'b0;
        pipe_do_fild     = 1'b0;
        pipe_raw_stall   = 1'b0;
        pipe_drain_stall = 1'b0;
        if (q_work && (head_kind == QK_NORM) && q_pipe_open
            && !(head_dec_r[21] && !empty[top] && !empty[q_swap_slot])
            && !(head_dec_r[22] && !empty[top]) && !h_is_push32) begin
            if (h_pipe_elig_arith) begin
                if (h_raw_a || h_raw_b) pipe_raw_stall = 1'b1;
                else if (pipe_ready && (h_has_free_tag || (h_is_pop && head_op[2:0] == 3'd0))) pipe_do_arith = 1'b1;
            end else if (h_pipe_elig_unary) begin
                if (h_raw_a) pipe_raw_stall = 1'b1;
                else if (pipe_ready && (h_has_free_tag || !h_u_wr)) pipe_do_unary = 1'b1;
            end else if (h_pipe_elig_cmp) begin
                if (h_raw_a || h_raw_b) pipe_raw_stall = 1'b1;
                else if (pipe_ready) pipe_do_cmp = 1'b1;
            end else if (h_is_push_i32) begin
                if (pipe_ready && h_has_free_tag) pipe_do_fild = 1'b1;
            end else if (pipe_busy) begin
                pipe_drain_stall = 1'b1;
            end
        end
    end

    assign pipe_rf_rd_en  = pipe_do_arith || pipe_do_unary || pipe_do_cmp;
    assign pipe_rf_ra_tag = h_src_a;
    assign pipe_rf_rb_tag = h_is_cmp ? h_cmp_tb : h_tb;
    assign p4_fwd_n24 = p4_rp[66] || (p4_rp[39:0] == 40'd0);
    assign h_n24_a    = h_p4_fwd_a ? p4_fwd_n24 : (h_p1_fwd_a ? p1.pass_n24 : narrow24_bits[h_ta]);
    assign h_n24_b    = h_is_mem ? 1'b1 : (h_p4_fwd_b ? p4_fwd_n24 : (h_p1_fwd_b ? p1.pass_n24 : narrow24_bits[h_tb]));
    assign h_z_a      = h_p4_fwd_a ? 1'b0 : (h_p1_fwd_a ? p1.pass_zero : (cls_bits[h_ta] == 2'b01));
    assign h_z_b      = h_is_mem ? head_mem_zero32 : (h_p4_fwd_b ? 1'b0 : (h_p1_fwd_b ? p1.pass_zero : (cls_bits[h_tb] == 2'b01)));
    assign sc_n24     = (sc_norm.ua.significand[39:0] == 40'd0) && (sc_norm.ub.significand[39:0] == 40'd0);
    assign sc_spec    = sc_norm.ua.is_unsupported || sc_norm.ub.is_unsupported
                     || sc_norm.ua.is_nan || sc_norm.ub.is_nan
                     || sc_norm.ua.is_inf || sc_norm.ub.is_inf
                     || sc_norm.ua.is_zero || sc_norm.ub.is_zero;

    assign q_swap  = q_work && (head_kind == QK_NORM) && (q_pipe_open || q_can_bypass) && head_dec_r[21]
                  && !empty[top] && !empty[q_swap_slot];
    assign q_fstp0 = q_work && (head_kind == QK_NORM) && (q_pipe_open || q_can_bypass) && head_dec_r[22]
                  && !empty[top];
    assign q_push  = q_work && (head_kind == QK_NORM) && (q_pipe_open || q_can_bypass) && !rw_en && seq != S_APPLY
                  && !p4_rf_wr && !(p1_pass_wb && p1.wr_en) && h_has_free_tag && h_is_push32;
    assign q_rename_while_arith = q_swap && (q_can_bypass || pipe_busy);
    assign q_push_while_arith   = q_push && (q_can_bypass || pipe_busy);
    assign q_start = q_work && (head_kind == QK_NORM) && q_idle && !q_swap && !q_fstp0 && !q_push && !h_is_push32 && !h_is_push_i32
                  && !h_pipe_elig_arith && !h_pipe_elig_unary && !h_pipe_elig_cmp
                  && !pipe_raw_stall && !pipe_drain_stall;
    assign q_pop   = q_start || q_swap || q_fstp0 || q_push || q_nop_pop || q_st_pop
                  || pipe_do_arith || pipe_do_unary || pipe_do_cmp || pipe_do_fild;

    // Draining-edge speculative pre-take for val_form stores (saves 1 cycle on S_IDLE->S_PRE).
    assign drain_p4      = (q_count == 0) && !p1_valid && !p2_valid && !p3_valid && p4_valid && !p4.is_scalar && !rnd_stall;
    assign drain_p1_done = (q_count == 0) && p1_valid && !p1.is_scalar && (p1.is_cmp || p1_pass_wb)
                        && !p2_valid && !p3_valid && !p4_valid && !rnd_stall && !mul_stall;
    assign drain_q_push  = (q_count == q_ptr_t'(1)) && q_push && !pipe_busy;
    assign drain_q_swap  = (q_count == q_ptr_t'(1)) && q_swap && !pipe_busy;
    assign drain_q_fstp0 = (q_count == q_ptr_t'(1)) && q_fstp0 && !pipe_busy;
    assign pre_take      = present && iss && val_form && iss_first && !iss_wait && !flush
                        && !started && !busy && !latched && nw == 0 && !q_active
                        && (drain_p4 || drain_p1_done || drain_q_push || drain_q_swap || drain_q_fstp0);

    // The three pointers bound the executed prefix, CPU-retired prefix
    // and issued suffix. CPU flush discards only the last one. A page-fault
    // never retires the load, so the queue never observes its operand.
    always_ff @(posedge clk) begin
        if (reset || f1) begin
            q_head <= 0;
            q_wbptr <= 0;
            q_tail <= 0;
            q_active <= 0;
            q_captured <= 0;
            q_clear_c1 <= 0;
            tag_override <= 0;
            head_op_r <= '0;
            head_kind_r <= QK_NORM;
            head_dec_r <= '0;
            for (int k = 0; k < QUEUE_DEPTH; k++) begin
                q_kind[k]    <= QK_NORM;
                q_st_meta[k] <= '0;
            end
        end else begin
            q_ptr_t      next_head;
            q_slot_t     q_next_slot;
            logic        enq_any;
            logic [10:0] enq_op;
            q_kind_e     enq_kind;
            logic [25:0] enq_dec, next_dec;
            next_head   = q_pop ? (q_head + q_ptr_t'(1)) : q_head;
            q_next_slot = q_slot_t'(q_head + q_ptr_t'(1));
            enq_any     = (q_enqueue || q_st_enq) && !flush;
            enq_op      = q_enqueue ? iss_op : cur_op_raw;
            enq_kind    = q_enqueue ? (q_stsw_fast ? QK_NOP : QK_NORM) : (cur_pop ? QK_ST_POP : QK_ST);
            enq_dec     = decode_q_op(enq_op);
            next_dec    = decode_q_op(q_op[q_next_slot]);
            if (q_enqueue) begin
                q_op[q_slot_t'(q_tail)]   <= iss_op;
                q_kind[q_slot_t'(q_tail)] <= q_stsw_fast ? QK_NOP : QK_NORM;
                q_tail <= q_tail + q_ptr_t'(1);
            end else if (q_st_enq) begin
                q_op[q_slot_t'(q_tail)]      <= cur_op_raw;
                q_kind[q_slot_t'(q_tail)]    <= cur_pop ? QK_ST_POP : QK_ST;
                q_st_meta[q_slot_t'(q_tail)] <= {cur_pop, psf, pc1, pfl};
                q_tail <= q_tail + q_ptr_t'(1);
            end
            if (enq_any && next_head == q_tail) begin
                head_op_r   <= enq_op;
                head_kind_r <= enq_kind;
                head_dec_r  <= enq_dec;
            end else if (q_pop) begin
                head_op_r   <= q_op[q_next_slot];
                head_kind_r <= q_kind[q_next_slot];
                head_dec_r  <= next_dec;
            end
            if (q_commit) begin
                q_mem[q_slot_t'(q_wbptr)] <= wb_val;
                q_norm32[q_slot_t'(q_wbptr)] <= wb_normal32;
                q_zero32[q_slot_t'(q_wbptr)] <= wb_zero32;
                q_wbptr <= q_wbptr + q_ptr_t'(1);
            end
            if (flush) q_tail <= q_wbptr;
            if (q_pop) q_head <= q_head + q_ptr_t'(1);

            // Retain the physical result destination across younger stack
            // operations. D8 writes ST(0); the DE register forms write ST(i)
            // relative to the original TOP, before their pop.
            if (q_start) begin
                q_active <= 1;
                q_arith_tag <= reg_name[head_op[10] ? q_swap_slot : top];
                q_captured <= 0;
                q_clear_c1 <= 0;
            end
            if ((q_active && seq == A_CAP && cur != X87_CMP && ((cur_op_raw[10:8] == 3'b000 && !empty[top]) || (cur_op_raw[10:8] == 3'b100 && !empty[top + cur_i]))) || q_early_pop)
                q_captured <= 1;
            if (q_can_bypass && (q_push || q_swap || q_fstp0)) q_clear_c1 <= 1;
            if (q_active && seq == S_APPLY) begin
                q_active <= 0;
                q_captured <= 0;
            end
            tag_override <= q_active && seq == S_APPLY && bk_form;
            write_tag    <= q_arith_tag;
        end
        // F1 resets the x87 state and empties the stack. Its previous
        // physical contents, which FRSTOR/FLDENV may expose, keep their names.
        if (reset)
            for (int i = 0; i < 8; ++i) reg_name[i] <= ptag_t'(i);
        else if (!f1) begin
            if (q_swap) begin
                reg_name[top] <= reg_name[q_swap_slot];
                reg_name[q_swap_slot] <= reg_name[top];
            end else if (q_push) begin
                reg_name[push_i] <= h_free_tag;
            end else if (pipe_do_arith && !(h_is_pop && head_op[2:0] == 3'd0)) begin
                reg_name[h_dst_slot] <= h_free_tag;
            end else if (pipe_do_unary && h_u_wr) begin
                reg_name[h_u_dst_slot] <= h_free_tag;
            end else if (pipe_do_fild) begin
                reg_name[push_i] <= h_free_tag;
            end
        end
`ifndef SYNTHESIS
        if (!reset && !f1 && q_work) begin
            assert(head_op_r == q_op[q_slot_t'(q_head)]);
            assert(head_kind_r == q_kind[q_slot_t'(q_head)]);
            assert(head_dec_r == decode_q_op(q_op[q_slot_t'(q_head)]));
        end
`endif
    end
    assign env_load = started && (cur == X87_LDENV || cur == X87_RSTOR);
    // The cycle FNINIT or FNSAVE commits, which is when the CPU clears the
    // x87 pointers it keeps.
    assign clr_pointers = present && scalar_wb && wb_last
                       && (nw == 2'd1 || started && (cur == X87_INIT || cur == X87_SAVE));

    // The exceptions this operation raises that are not masked, which set ES
    // and the board's latch instead of a result.
    function automatic logic unmasked(input logic [5:0] f, input logic [15:0] c);
        unmasked = |(f & ~c[5:0]);
    endfunction
    // Whether an unmasked PRE-operation exception fired: invalid, denormal or
    // divide-by-zero. Those are detected before the result exists, so an
    // unmasked one reports nothing else at all -- not the other flags, and
    // not the condition codes a remainder would otherwise write.
    function automatic logic pre_um(input logic [5:0] f, input logic [15:0] c);
        pre_um = |(f[2:0] & ~c[2:0]);
    endfunction
    // Whether an unmasked exception holds back a result whose destination is
    // memory, which is what makes a store make no access and not pop (#1872).
    // The pre-operation exceptions do, as they do everywhere. Overflow and
    // underflow do too, where a register destination would take the biased
    // result instead: "No result is stored in memory. Instead, the operand is
    // left intact in the stack" (387 PRM 3.2.5.1 p.3-24, 3.2.5.2 p.3-25).
    // Precision never does: "The 80387 delivers the rounded or
    // over/underflowed result to the destination, regardless of whether a
    // trap occurs" (3.2.6 p.3-26). The forms that are neither arithmetic nor
    // a store -- the loads, the constants, the register moves -- raise none
    // of overflow, underflow and precision, so they take this rule too.
    function automatic logic mem_held(input logic [5:0] f, input logic [15:0] c);
        mem_held = |(f[4:0] & ~c[4:0]);
    endfunction

    always_ff @(posedge clk) begin
        mul_start <= 1'b0;
        if (reset) begin
            cw <= 16'h037f;
            fl <= 6'd0;
            sf <= 1'b0;
            es_q <= 1'b0;
            cc <= 4'd0;
            top <= 3'd0;
            opcode <= 11'd0;
            empty <= 8'hff;
            seq <= S_IDLE;
            started <= 1'b0;
            fired <= 1'b0;
            committed <= 1'b0;
            nw <= 2'd0;
            nw_waiting <= 1'b0;
            latched <= 1'b0;
            rw_en <= 1'b0;
            pnx <= 1'b0;
        end else if (f1) begin
            // The F1h reset: the 387's RESET state (387 PRM Appendix C.1 and
            // section 4.8.1), which is FNINIT's except that IM is clear and
            // IE and ES are set, so ERROR# is active: control 037Eh, status
            // 8081h with B mirroring ES, and every register empty.
            cw <= 16'h037e;
            fl <= 6'b000001;
            sf <= 1'b0;
            es_q <= 1'b1;   // ES is already active, so the latch sees no edge
            cc <= 4'd0;
            top <= 3'd0;
            opcode <= 11'd0;
            empty <= 8'hff;
            seq <= S_IDLE;
            started <= 1'b0;
            fired <= 1'b0;
            committed <= 1'b0;
            nw <= 2'd0;
            nw_waiting <= 1'b0;
            rw_en <= 1'b0;
            pnx <= 1'b0;
        end else begin
            rw_en <= 1'b0;
            es_q <= es;
            if (f0) latched <= 1'b0;
            // A squashed instruction leaves nothing behind, but one that has
            // retired runs on: its work finishes after it, as a 387's does
            // with BUSY# still active.
            // A wrong-path FNINIT or FNCLEX never commits, so its pending
            // apply goes with the flush whatever else is in flight.
            if (flush) begin
                nw <= 2'd0;
                nw_waiting <= 1'b0;
            end
            if (flush && started && !committed) begin
                started <= 1'b0;
                fired <= 1'b0;
                committed <= 1'b0;
                pnx <= 1'b0;
                seq <= S_IDLE;
            end else begin
            if (take_nw) begin
                nw <= iss_dec == X87_INIT ? 2'd1 : 2'd2;
                nw_waiting <= 1'b1;
            end
            if (scalar_iss && iss_fire && iss_nowait) nw_waiting <= 1'b0;
            if (scalar_wb && wb_last && started) committed <= 1'b1;
            // A load uop's value, and an environment's or a save image's
            // fields, as each commits.
            if (scalar_wb && started) begin
                if (cur == X87_LDENV || cur == X87_RSTOR) begin
                    if (!wb_part[5]) begin
                        case (wb_part[2:0])
                            3'd0: cw <= wb_val[15:0];
                            3'd1: begin
                                // The status word, TOP and the flags with it;
                                // a loaded ES raises ERROR# again.
                                fl <= wb_val[5:0];
                                sf <= wb_val[6];
                                // ES and B come from the flags and the
                                // control word, not from the image.
                                cc <= {wb_val[14], wb_val[10], wb_val[9], wb_val[8]};
                                top <= wb_val[13:11];
                            end
                            3'd2: for (int n = 0; n < 8; n++) empty[n] <= wb_val[2*n +: 2] == 2'b11;
                            default:
                                // The x87 pointers, which the CPU keeps; it
                                // hands back the opcode beside them.
                                if (wb_opcode_set) opcode <= wb_opcode;
                        endcase
                    end else begin
                        // FRSTOR's register image, a register's three chunks
                        // in order; the third writes the register.
                        case (wb_part[1:0])
                            2'd0: mval[31:0] <= wb_val;
                            2'd1: mval[63:32] <= wb_val;
                            default: begin
                                // The image holds ST(0) to ST(7), so the
                                // register is TOP plus the image's index
                                // (387 PRM, the FRSTOR image). FRSTOR has
                                // loaded the status word, and TOP with it,
                                // before the image's chunks arrive.
                                rw_idx <= top + wb_part[4:2];
                                rw_val <= {wb_val[15:0], mval[63:0]};
                                rw_en <= 1'b1;
                            end
                        endcase
                    end
                end else if (cur == X87_LD_M || cur == X87_LDCW || a_mem) begin
                    case (wb_part[1:0])
                        2'd0: mval[31:0] <= wb_val;
                        2'd1: mval[63:32] <= wb_val;
                        default: mval[79:64] <= wb_val[15:0];
                    endcase
                end
            end
            case (seq)
                // The forms that are not stores start their work at the
                // instruction's commit: a load has its whole operand only
                // then, and a register form has nothing to wait for.
                S_IDLE: if (q_start) begin
                    // Its CPU uop has already retired; both register-format
                    // instructions and m32 loads have all their data now.
                    if (head_op == 11'h1e0)
                        cur <= X87_CHS;
                    else if (head_op == 11'h1e1)
                        cur <= X87_ABS;
                    else if (head_op[10:3] == 8'h38)
                        cur <= X87_LD_ST;
                    else if (head_op[10:3] == 8'h39)
                        cur <= X87_XCH;
                    else if (head_op[10:4] == 7'h5d)
                        cur <= head_op[3] ? X87_STP_ST : X87_ST_ST;
                    else if ((head_op[10:8] == 3'b001 || head_op[10:8] == 3'b011) && head_op[7:6] != 2'b11)
                        cur <= X87_LD_M;
                    else if ((head_op[10:8] == 3'b000 && head_op[5:4] == 2'b01) || head_op == 11'h6d9)
                        cur <= X87_CMP;
                    else if ((head_op[10:8] == 3'b000 || head_op[10:8] == 3'b100 || head_op[10:8] == 3'b110) && head_op[5:4] == 2'b11)
                        cur <= X87_DIV;
                    else
                        cur <= X87_ARITH;
                    cur_fmt <= head_op[10:8] == 3'b011 ? X87F_I32 : X87F_F32;
                    cur_i <= head_op[2:0];
                    cur_pop <= head_op[10:4] == 7'h5d && head_op[3];
                    cur_op_raw <= head_op;
                    cur_ctrl <= 1'b0;
                    started <= 1'b1;
                    fired <= 1'b1;
                    committed <= 1'b1;
                    pnx <= 1'b0;
                    pfl <= '0;
                    psf <= 1'b0;
                    pc1 <= 1'b0;
                    pcc_wr <= 1'b0;
                    mval[31:0] <= head_mem;
                    ra_idx <= top;
                    rb_idx <= top + head_op[2:0];
                    // S_PRE handles the committed memory operand. Neither
                    // queued arithmetic nor FLD/FXCH reads ra_val or rb_val
                    // until A_CAP or S_APPLY on the following cycle.
                    seq <= S_PRE;
                end else if (started && scalar_wb && wb_last && !flush) begin
                    // S_ARG gives the last operand part a cycle to land in
                    // mval and the register reads a cycle to arrive, so
                    // S_PRE sees the whole instruction.
                    ra_idx <= top;
                    rb_idx <= top + cur_i;
                    seq <= S_ARG;
                end else if (take) begin
                    cur <= iss_dec;
                    cur_fmt <= iss_fmt;
                    // FSCALE's second operand is ST(1); its ModRM byte (D9 FDh)
                    // names no register, so the index comes from the form.
                    cur_i <= (iss_dec == X87_SCALE || iss_dec == X87_PREM || iss_dec == X87_TRANS) ? 3'd1
                           : iss_op[2:0];
                    cur_pop <= iss_dec == X87_STP_M || iss_dec == X87_STP_ST;
                    cur_op_raw <= iss_op;
                    cur_ctrl <= ctrl_form;
                    started <= 1'b1;
                    fired <= 1'b0;
                    committed <= 1'b0;
                    pnx <= 1'b0;
                    pfl <= 6'd0;
                    psf <= 1'b0;
                    pc1 <= 1'b0;
                    pcc_wr <= 1'b0;
                    if (val_form) begin
                        ra_idx <= top;
                        seq <= S_PRE;
                    end else if (iss_dec == X87_SAVE) begin
                        ra_idx <= top + iss_part[4:2];
                        seq <= S_SAVE_RD;
                    end
                end else if (pre_take) begin
                    cur <= iss_dec;
                    cur_fmt <= iss_fmt;
                    cur_i <= iss_op[2:0];
                    cur_pop <= iss_dec == X87_STP_M;
                    cur_op_raw <= iss_op;
                    cur_ctrl <= 1'b0;
                    started <= 1'b1;
                    fired <= 1'b0;
                    committed <= 1'b0;
                    pnx <= 1'b0;
                    pfl <= 6'd0;
                    psf <= 1'b0;
                    pc1 <= 1'b0;
                    pcc_wr <= 1'b0;
                    ra_idx <= top;
                    seq <= S_PRE;
                end
                // A store's conversion: the register read lands, then the
                // shift (a multiply) when the result is a denormal of the
                // target or an integer, then the rounding.
                S_ARG: seq <= S_PRE;
                S_PRE: if (cur == X87_LD_M) begin
                    // FBLD's digits become a value on the engine.
                    if (bcd) seq <= T_GO;
                    // A load's normalising left shift, a multiply by 2^lz.
                    else if (ld_shift) begin
                        sh_src <= ld_mag;
                        sh_norm <= 1'b1;
                        sh_exp <= ld_expb[14:0];
                        sh_ret <= S_APPLY;
                        seq <= S_SHIFT;
                    end else
                        seq <= S_APPLY;
                end else if (a_form) begin
                    // Slice 3's forms. A memory operand goes through the
                    // load conversions first, which is a shift of its own
                    // for a denormal real and for every integer.
                    pfl <= 6'd0;
                    psf <= 1'b0;
                    pc1 <= 1'b0;
                    pcc_wr <= 1'b0;
                    wtiny <= 1'b0;
                    wsat <= 1'b0;
                    // Precision control applies to add, subtract, multiply,
                    // divide and square root and to nothing else (387 PRM
                    // section 2.3.2).
                    wprec <= (cur == X87_ARITH || cur == X87_DIV || cur == X87_SQRT)
                           ? pc : PC_EXT;
                    if (a_mem && ld_shift) begin
                        sh_src <= ld_mag;
                        sh_norm <= 1'b1;
                        sh_exp <= ld_expb[14:0];
                        sh_ret <= A_CVT;
                        seq <= S_SHIFT;
                    end else begin
                        seq <= A_CAP;
                    end
                end else if (cur != X87_ST_M && cur != X87_STP_M) seq <= S_APPLY;
                       else begin
                    // The magnitude to round, shifted or not (shm, shs).
                    sh_src <= st_sig;
                    sh_k <= st_shift ? st_k : 7'd0;
                    pfl <= st_fl;
                    psf <= st_cls == C_EMPTY;
                    c_sign <= st_sign;
                    c_p <= st_p;
                    c_te <= st_te;
                    c_f64 <= f_f64;
                    c_int <= f_int;
                    c_iw <= f_iw;
                    c_tcarry <= st_tcarry;
                    if (st_direct) begin
                        sres <= st_v;
                        pnx <= mem_held(st_fl, cw);
                        seq <= S_RDY;
                    end else if (!f_int && !f_f64 && !bcd && cur_fmt == X87F_F32
                                 && st_cls == C_NORM && st_exp >= 15'd16257 && st_exp <= 15'd16509) begin
                        // Fast 1-cycle normal-range FST/FSTP m32 (guaranteed no denormal/ovf/unf).
                        logic [23:0] q24;
                        logic [24:0] sum25;
                        logic        gf, sf_b, inexf, incf, carryf;
                        logic [7:0]  exp8;
                        q24   = st_sig[63:40];
                        gf    = st_sig[39];
                        sf_b  = |st_sig[38:0];
                        inexf = gf || sf_b;
                        case (rc)
                            2'd0:    incf = gf && (sf_b || q24[0]);
                            2'd1:    incf = st_sign && inexf;
                            2'd2:    incf = !st_sign && inexf;
                            default: incf = 1'b0;
                        endcase
                        sum25  = {1'b0, q24} + {24'd0, incf};
                        carryf = sum25[24];
                        exp8   = 8'(st_exp - 15'd16256) + {7'd0, carryf};
                        sres   <= {48'd0, st_sign, exp8, carryf ? 23'd0 : sum25[22:0]};
                        pfl    <= {inexf, 5'd0};
                        pc1    <= incf;
                        pnx    <= 1'b0;
                        seq    <= S_RDY;
                    end else if (f_int && f_iw == 2'd1 && !bcd && st_cls == C_NORM && st_exp < 15'd16383) begin
                        // Fast 1-cycle FISTP m32 for 0 < |x| < 1.0 (always inexact, never overflows).
                        logic g0, s0, inc0;
                        g0 = (st_exp == 15'd16382);
                        s0 = (st_exp < 15'd16382) || (st_sig[62:0] != 63'd0);
                        case (rc)
                            2'd0:    inc0 = g0 && s0;
                            2'd1:    inc0 = st_sign;
                            2'd2:    inc0 = !st_sign;
                            default: inc0 = 1'b0;
                        endcase
                        sres <= {48'd0, inc0 ? (st_sign ? 32'hffff_ffff : 32'd1) : 32'd0};
                        pfl  <= 6'b10_0000;
                        pc1  <= inc0;
                        pnx  <= 1'b0;
                        seq  <= S_RDY;
                    end else if (f_int && f_iw == 2'd1 && !bcd && st_cls == C_NORM
                                 && st_exp >= 15'd16383 && st_exp <= 15'd16412) begin
                        // Fast 1-cycle FISTP m32 for 1.0 <= |x| < 2^30 (guaranteed no overflow).
                        logic [4:0]  ki;
                        logic [31:0] q32, rem32, rmag;
                        logic        gi, si, inexi, inci;
                        ki    = 5'(15'd16414 - st_exp);
                        q32   = st_sig[63:32] >> ki;
                        rem32 = st_sig[63:32] << (6'd32 - {1'b0, ki});
                        gi    = rem32[31];
                        si    = (|rem32[30:0]) || (|st_sig[31:0]);
                        inexi = gi || si;
                        case (rc)
                            2'd0:    inci = gi && (si || q32[0]);
                            2'd1:    inci = st_sign && inexi;
                            2'd2:    inci = !st_sign && inexi;
                            default: inci = 1'b0;
                        endcase
                        rmag = q32 + {31'd0, inci};
                        sres <= {48'd0, st_sign ? (~rmag + 32'd1) : rmag};
                        pfl  <= {inexi, 5'd0};
                        pc1  <= inci;
                        pnx  <= 1'b0;
                        seq  <= S_RDY;
                    end else if (st_shift && st_k < 7'd64) begin
                        sh_norm <= 1'b0;
                        sh_pow <= 6'(7'd64 - st_k);
                        sh_ret <= S_POST;
                        seq <= S_SHIFT;
                    end else
                        seq <= S_POST;
                end
                S_SHIFT: begin
                    logic [6:0] lz;
                    lz = clz64(sh_src);
                    if (sh_norm) begin
                        sh_pow <= lz[5:0];
                        case (sh_ret)
                            A_PNA: oa_e <= oa_e - 18'(lz);
                            A_PNB: ob_e <= ob_e - 18'(lz);
                            default: sh_exp <= sh_exp - 15'(lz);
                        endcase
                    end
                    mul_start <= 1'b1;
                    seq <= S_MUL;
                end
                S_MUL: if (mul_done) seq <= sh_ret;

                // ---- Slice 3's arithmetic. ----
                // A memory operand's conversion, once its normalising shift
                // has run: the magnitude is the product's low half and the
                // exponent the one the conversion worked out before it.
                A_CVT: seq <= A_CAP;
                // Both operands, in the operation's own order. `pa` and `pb`
                // are registers because the operand classes, the NaN rule
                // and the compare all read them, so the cycle after this one
                // is the first that can act on them.
                A_CAP: begin
                    logic [79:0] vd, vo;
                    logic        ed, eo;
                    // The destination's value and the other operand's. For a
                    // compare and the one-operand forms the destination is
                    // ST(0) and the "other" is the operand being compared or
                    // ignored; FSCALE's is ST(1), which cur_i is set to.
                    vd = a_dsti ? rb_val : ra_val;
                    ed = a_dsti ? empty[top + cur_i] : empty[top];
                    vo = a_dsti ? ra_val : a_mem ? m_val : rb_val;
                    eo = a_dsti ? empty[top] : a_mem ? 1'b0 : empty[top + cur_i];
                    // `a_rev` is the only thing that swaps them: the two
                    // subtract senses, written as the destination minus the
                    // other operand.
                    pa <= a_rev ? vo : vd;
                    pb <= a_rev ? vd : vo;
                    pa_e0 <= a_rev ? eo : ed;
                    pb_e0 <= a_rev ? ed : eo;
                    pfl <= a_mem ? ld_fl : 6'd0;
                    seq <= A_SETUP;
                end
                // The dispatch: the operand classes that need no datapath,
                // the compares, and the pre-normalising shifts. Every
                // operand the datapath sees has its significand's bit 63
                // set, so a denormal is shifted left by its leading zeros
                // and its exponent follows; the exponent is signed and
                // 18 bits wide, so it may go below zero and come back.
                A_SETUP: begin
                    oa_e <= eff_e(pa);
                    ob_e <= eff_e(pb);
                    wsign <= 1'b0;
                    if (cur == X87_CMP) begin
                        // A compare writes the condition codes and nothing
                        // else, and needs no rounding.
                        pfl <= sp_bad ? cmp_fl : pfl | cmp_fl;
                        psf <= cmp_sf;
                        pc1 <= 1'b0;
                        pcc <= cmp_cc;
                        pcc_wr <= 1'b1;
                        seq <= S_APPLY;
                    end else if (cur == X87_TRANS) begin
                        // ---- The transcendentals' operand classes. ----
                        // Everything the engine is not entered for: the stack
                        // faults, the unsupported formats and the NaNs, which
                        // are the arithmetic's rules, and each instruction's
                        // zeros, infinities and range, which are the 387's
                        // (docs/validation/2026-11-17-de25-x87-transcendentals
                        // rules.md, by rule number). A finite non-zero operand
                        // in range goes on to the engine through the same
                        // pre-normalising shifts the arithmetic uses.
                        logic        go, viapi;
                        logic [5:0]  tf;         // a two-operand answer's flags
                        logic [1:0]  pik;        // which multiple of pi/4: 0 pi/4, 1 pi/2, 2 3pi/4, 3 pi
                        logic        sx, sy, x_one, x_lt1, x_neg1, x_ltneg1;
                        go = 1'b0;
                        viapi = 1'b0;
                        tf = 6'd0;
                        pik = 2'd0;
                        sy = pa[79];
                        sx = pb[79];
                        x_one = pb == 80'h3fff_8000_0000_0000_0000;
                        x_lt1 = pb[78:64] < 15'h3fff;
                        x_neg1 = pb == 80'hbfff_8000_0000_0000_0000;
                        x_ltneg1 = pb[79] && pb[78:0] > 79'h3fff_8000_0000_0000_0000;
                        tr_c2 <= 1'b0;
                        tr_nowr <= 1'b0;
                        tr_eng <= 1'b0;
                        tr_under <= 1'b0;
                        pc1 <= 1'b0;
                        ares2 <= 80'h3fff_8000_0000_0000_0000;      // FPTAN's 1.0, and the cosine of zero
                        if (!t_two) begin
                            // One operand, x in `pa`.
                            if (ca == C_EMPTY) begin
                                // G13: a stack underflow.
                                pfl <= 6'b000001;
                                psf <= 1'b1;
                                tr_under <= 1'b1;
                                ares <= INDEFINITE;
                                ares2 <= INDEFINITE;
                            end else if (t_push && !empty[push_i]) begin
                                // G13, TAN2: a stack overflow, which the
                                // apply finds again and marks with C1.
                                pfl <= 6'b000001;
                                psf <= 1'b1;
                                ares <= INDEFINITE;
                                ares2 <= INDEFINITE;
                            end else if (ca == C_UNSUP) begin
                                pfl <= 6'b000001;               // G7
                                ares <= INDEFINITE;
                                ares2 <= INDEFINITE;
                            end else if (ca == C_QNAN || ca == C_SNAN) begin
                                pfl <= ca == C_SNAN ? 6'b000001 : 6'd0;     // G8
                                ares <= {pa[79:64], 2'b11, pa[61:0]};
                                ares2 <= {pa[79:64], 2'b11, pa[61:0]};
                            end else if (ca == C_INF) begin
                                if (t_trig) begin
                                    // TRIG4: invalid, the indefinite, and C2
                                    // set, which the manual states and the
                                    // modern references do not do.
                                    pfl <= 6'b000001;
                                    tr_c2 <= 1'b1;
                                    ares <= INDEFINITE;
                                    ares2 <= INDEFINITE;
                                end else
                                    // EXP2: 2^+inf - 1 is +inf, 2^-inf - 1 is -1.
                                    ares <= pa[79] ? 80'hbfff_8000_0000_0000_0000 : pa;
                            end else if (ca == C_ZERO) begin
                                // SIN1, COS1, SC1, TAN1, EXP2: exact, no flag.
                                ares <= t_ins == 4'd1 ? 80'h3fff_8000_0000_0000_0000 : pa;
                            end else if (t_trig && ca != C_DEN && pa[78:64] >= 15'd16383 + 15'd63) begin
                                // TRIG2: |x| >= 2^63. C2, and nothing else.
                                tr_c2 <= 1'b1;
                                tr_nowr <= 1'b1;
                            end else
                                go = 1'b1;
                        end else if (sp_bad) begin
                            // Two operands, y in `pa` and x in `pb`: an empty
                            // register, an unsupported format or a NaN is the
                            // arithmetic's rule (G7, G8, G13).
                            pfl <= sp_fl;
                            psf <= sp_sf;
                            ares <= sp_v;
                        end else if (t_ins == 4'd7) begin
                            // FPATAN: no operand pair is invalid (ATAN3, ATAN4).
                            if (ca == C_ZERO) begin
                                if (!sx) ares <= {sy, 79'd0};       // over a positive x: the zero
                                else begin viapi = 1'b1; pik = 2'd3; end
                            end else if (ca == C_INF) begin
                                viapi = 1'b1;
                                pik = cb == C_INF ? (sx ? 2'd2 : 2'd0) : 2'd1;
                            end else if (cb == C_ZERO) begin
                                viapi = 1'b1;
                                pik = 2'd1;
                            end else if (cb == C_INF) begin
                                if (!sx) ares <= {sy, 79'd0};
                                else begin viapi = 1'b1; pik = 2'd3; end
                            end else
                                go = 1'b1;
                        end else if (t_ins == 4'd5) begin
                            // FYL2X (LOG1 to LOG4).
                            if (cb == C_ZERO) begin
                                if (ca == C_ZERO) begin
                                    tf = 6'b000001;
                                    ares <= INDEFINITE;
                                end else begin
                                    // log2 0 is minus infinity: a zero divide
                                    // for a finite y.
                                    if (ca != C_INF) tf = 6'b000100;
                                    ares <= {!sy, 15'h7fff, 1'b1, 63'd0};
                                end
                            end else if (sx) begin
                                tf = 6'b000001;               // LOG2: a negative x
                                ares <= INDEFINITE;
                            end else if (cb == C_INF) begin
                                if (ca == C_ZERO) begin
                                    tf = 6'b000001;
                                    ares <= INDEFINITE;
                                end else
                                    ares <= {sy, 15'h7fff, 1'b1, 63'd0};
                            end else if (x_one) begin
                                if (ca == C_INF) begin
                                    tf = 6'b000001;
                                    ares <= INDEFINITE;
                                end else
                                    ares <= {sy, 79'd0};
                            end else if (ca == C_ZERO)
                                ares <= {sy ^ x_lt1, 79'd0};
                            else if (ca == C_INF)
                                ares <= {sy ^ x_lt1, 15'h7fff, 1'b1, 63'd0};
                            else
                                go = 1'b1;
                        end else begin
                            // FYL2XP1 (LOG5, LOG6).
                            if (cb == C_ZERO) begin
                                if (ca == C_INF) begin
                                    tf = 6'b000001;
                                    ares <= INDEFINITE;
                                end else
                                    ares <= {sy ^ sx, 79'd0};
                            end else if (cb == C_INF) begin
                                if (sx || ca == C_ZERO) begin
                                    tf = 6'b000001;
                                    ares <= INDEFINITE;
                                end else
                                    ares <= {sy, 15'h7fff, 1'b1, 63'd0};
                            end else if (x_ltneg1) begin
                                tf = 6'b000001;               // LOG5: more negative than -1
                                ares <= INDEFINITE;
                            end else if (x_neg1) begin
                                // log2 0 again: the manual leaves it undefined.
                                if (ca == C_ZERO) begin
                                    tf = 6'b000001;
                                    ares <= INDEFINITE;
                                end else begin
                                    if (ca != C_INF) tf = 6'b000100;
                                    ares <= {!sy, 15'h7fff, 1'b1, 63'd0};
                                end
                            end else if (ca == C_ZERO)
                                ares <= {sy ^ sx, 79'd0};
                            else if (ca == C_INF)
                                ares <= {sy ^ sx, 15'h7fff, 1'b1, 63'd0};
                            else
                                go = 1'b1;
                        end
                        // A denormal operand raises DE on these answers too, unless
                        // an invalid or a zero divide is the only thing reported.
                        if (t_two && !sp_bad && !go)
                            pfl <= tf | (!tf[0] && !tf[2] && (ca == C_DEN || cb == C_DEN) ? 6'b000010 : 6'd0);
                        if (viapi) begin
                            // A multiple of pi/4, to 67 bits and a sticky, so
                            // A_RND rounds it under the control word and the
                            // inexact flag and C1 are its own.
                            wsign <= sy;
                            we <= pik == 2'd0 ? 18'sd16382 : pik == 2'd1 ? 18'sd16383 : 18'sd16384;
                            wm <= pik == 2'd2 ? 64'h96cb_e3f9_990e_91a7 : 64'hc90f_daa2_2168_c234;
                            wg <= 1'b1;
                            wrd <= pik != 2'd2;
                            ws <= 1'b1;
                            seq <= A_RND;
                        end else if (go) begin
                            // G9: a denormal operand raises DE and is normalised.
                            pfl <= pfl | (ca == C_DEN || (t_two && cb == C_DEN) ? 6'b000010 : 6'd0);
                            if (ca == C_DEN) begin
                                sh_src <= pa[63:0];
                                sh_norm <= 1'b1;
                                sh_ret <= A_PNA;
                                seq <= S_SHIFT;
                            end else if (t_two && cb == C_DEN) begin
                                sh_src <= pb[63:0];
                                sh_norm <= 1'b1;
                                sh_ret <= A_PNB;
                                seq <= S_SHIFT;
                            end else
                                seq <= A_OP;
                        end else
                            seq <= S_APPLY;
                    end else if (cur == X87_RNDINT || cur == X87_XTRACT
                                 || cur == X87_SQRT) begin
                        // The one-operand forms: only ST(0)'s class counts,
                        // so the two-operand special cases do not apply.
                        pfl <= pfl | (ca == C_EMPTY || ca == C_UNSUP || ca == C_SNAN ? 6'b000001
                                    : ca == C_DEN ? 6'b000010 : 6'd0);
                        psf <= ca == C_EMPTY;
                        wsign <= pa[79];
                        if (ca == C_EMPTY || ca == C_UNSUP) begin
                            ares <= INDEFINITE;
                            ares2 <= INDEFINITE;
                            seq <= S_APPLY;
                        end else if (ca == C_QNAN || ca == C_SNAN) begin
                            ares <= {pa[79:64], 2'b11, pa[61:0]};
                            ares2 <= {pa[79:64], 2'b11, pa[61:0]};
                            seq <= S_APPLY;
                        end else if (cur == X87_XTRACT && ca == C_ZERO) begin
                            // FXTRACT of zero: the exponent is minus
                            // infinity and divide-by-zero is raised, and the
                            // significand keeps the operand's sign
                            // (387 PRM, the FXTRACT entry).
                            pfl <= pfl | 6'b000100;
                            ares <= {1'b1, 15'h7fff, 1'b1, 63'd0};
                            ares2 <= pa;
                            seq <= S_APPLY;
                        end else if (cur == X87_XTRACT && ca == C_INF) begin
                            ares <= {1'b0, 15'h7fff, 1'b1, 63'd0};
                            ares2 <= pa;
                            seq <= S_APPLY;
                        end else if (cur == X87_RNDINT && (ca == C_ZERO || ca == C_INF)) begin
                            ares <= pa;
                            seq <= S_APPLY;
                        end else if (cur == X87_SQRT && pa[79] && ca != C_ZERO) begin
                            // The square root of a negative is invalid, and
                            // that is a pre-operation exception, so it is the
                            // only thing reported -- a negative denormal gives
                            // IE and not IE with DE. Negative zero is not a
                            // negative here: it comes back as itself below.
                            pfl <= 6'b000001;
                            ares <= INDEFINITE;
                            seq <= S_APPLY;
                        end else if (cur == X87_SQRT && (ca == C_ZERO || ca == C_INF)) begin
                            // Both zeros and positive infinity are their own
                            // square roots, with no exception.
                            ares <= pa;
                            seq <= S_APPLY;
                        end else if (ca == C_DEN) begin
                            sh_src <= pa[63:0];
                            sh_norm <= 1'b1;
                            sh_ret <= A_PNA;
                            seq <= S_SHIFT;
                        end else
                            seq <= A_OP;
                    end else if (cur == X87_PREM) begin
                        // FPREM's and FPREM1's own operand classes, read off
                        // the host rather than the manual (model/fprem_host.c
                        // has the status words): an infinite dividend and a
                        // zero divisor are invalid, a zero dividend gives
                        // itself with NO exception at all, and a divisor of
                        // infinity gives the dividend back unchanged with C2
                        // clear and no exception -- a divisor of infinity is
                        // not an invalid case and does not reduce, which is
                        // the one a PRM reading gets wrong.
                        wsign <= pa[79];
                        pcc <= 4'd0;
                        pcc_wr <= 1'b1;
                        if (ca == C_EMPTY || cb == C_EMPTY) begin
                            pfl <= pfl | 6'b000001;
                            psf <= 1'b1;
                            ares <= INDEFINITE;
                            seq <= S_APPLY;
                        end else if (ca == C_UNSUP || cb == C_UNSUP) begin
                            pfl <= pfl | 6'b000001;
                            ares <= INDEFINITE;
                            seq <= S_APPLY;
                        end else if (ca == C_QNAN || ca == C_SNAN
                                     || cb == C_QNAN || cb == C_SNAN) begin
                            pfl <= sp_fl;
                            ares <= sp_v;
                            seq <= S_APPLY;
                        end else if (ca == C_INF || cb == C_ZERO) begin
                            pfl <= 6'b000001;
                            ares <= INDEFINITE;
                            seq <= S_APPLY;
                        end else if (ca == C_ZERO) begin
                            // Zero over anything finite is itself, with no
                            // exception at all. A DIVISOR of infinity needs no
                            // case of its own: its exponent makes the
                            // difference very negative, which is the path that
                            // hands the dividend back.
                            pfl <= pfl | (cb == C_DEN ? 6'b000010 : 6'd0);
                            ares <= pa;
                            seq <= S_APPLY;
                        end else begin
                            pfl <= pfl | (ca == C_DEN || cb == C_DEN ? 6'b000010 : 6'd0);
                            if (ca == C_DEN) begin
                                sh_src <= pa[63:0];
                                sh_norm <= 1'b1;
                                sh_ret <= A_PNA;
                                seq <= S_SHIFT;
                            end else if (cb == C_DEN) begin
                                sh_src <= pb[63:0];
                                sh_norm <= 1'b1;
                                sh_ret <= A_PNB;
                                seq <= S_SHIFT;
                            end else
                                seq <= A_OP;
                        end
                    end else if (cur == X87_SCALE) begin
                        // FSCALE's own operand classes: the add's and the
                        // multiply's rules do not apply, because the second
                        // operand is a scale and not a term. An infinite
                        // scale takes the result to an infinity or a zero,
                        // and the two combinations that would ask for both
                        // at once are invalid (387 PRM, the FSCALE entry).
                        logic bad_pair;
                        bad_pair = (ca == C_ZERO && cb == C_INF && !pb[79])
                                || (ca == C_INF && cb == C_INF && pb[79]);
                        wsign <= pa[79];
                        if (ca == C_EMPTY || cb == C_EMPTY) begin
                            pfl <= pfl | 6'b000001;
                            psf <= 1'b1;
                            ares <= INDEFINITE;
                            seq <= S_APPLY;
                        end else if (ca == C_UNSUP || cb == C_UNSUP || bad_pair) begin
                            pfl <= pfl | 6'b000001;
                            ares <= INDEFINITE;
                            seq <= S_APPLY;
                        end else if (ca == C_QNAN || ca == C_SNAN || cb == C_QNAN || cb == C_SNAN) begin
                            pfl <= sp_fl;
                            ares <= sp_v;
                            seq <= S_APPLY;
                        end else if (cb == C_INF) begin
                            // A finite non-zero ST(0) scaled by an infinity.
                            pfl <= pfl | (ca == C_DEN ? 6'b000010 : 6'd0);
                            ares <= pb[79] ? {pa[79], 79'd0} : {pa[79], 15'h7fff, 1'b1, 63'd0};
                            seq <= S_APPLY;
                        end else if (ca == C_ZERO || ca == C_INF) begin
                            // A zero or an infinity scales to itself, and a
                            // denormal scale still raises the denormal
                            // exception (the host bench).
                            pfl <= pfl | (cb == C_DEN ? 6'b000010 : 6'd0);
                            ares <= pa;
                            seq <= S_APPLY;
                        end else begin
                            pfl <= pfl | (ca == C_DEN || cb == C_DEN ? 6'b000010 : 6'd0);
                            if (ca == C_DEN) begin
                                sh_src <= pa[63:0];
                                sh_norm <= 1'b1;
                                sh_ret <= A_PNA;
                                seq <= S_SHIFT;
                            end else if (cb == C_DEN) begin
                                sh_src <= pb[63:0];
                                sh_norm <= 1'b1;
                                sh_ret <= A_PNB;
                                seq <= S_SHIFT;
                            end else
                                seq <= A_OP;
                        end
                    end else if (sp_hit) begin
                        // An empty register, an unsupported format, a NaN,
                        // an infinity or a pair of zeros: the result is the
                        // operand classes' and the datapath never runs.
                        //
                        // Where the operation's own PRE-operation exception
                        // fired -- invalid, or slice 4's divide-by-zero --
                        // it is the only thing reported, so a denormal the
                        // memory conversion already flagged goes with
                        // everything else. The host settles it on FDIVR with
                        // a denormal m32 over zero, which reports ZE alone
                        // and not ZE and DE: six to eight cases per memory
                        // row. This is slice 3's rule 5 holding for a masked
                        // exception as well as an unmasked one.
                        pfl <= (sp_bad || sp_fl[0] || sp_fl[2]) ? sp_fl : pfl | sp_fl;
                        psf <= sp_sf;
                        pc1 <= sp_sf && ca != C_EMPTY && cb != C_EMPTY;
                        ares <= sp_v;
                        seq <= S_APPLY;
                    end else begin
                        // A denormal operand raises the denormal exception
                        // even where the result is exact: a real x87 sets DE
                        // for a pseudo-denormal operand as well, which is
                        // what class_of calls a denormal.
                        wsign <= sign_a;
                        pfl <= pfl | (ca == C_DEN || cb == C_DEN ? 6'b000010 : 6'd0);
                        if (ca == C_DEN) begin
                            sh_src <= pa[63:0];
                            sh_norm <= 1'b1;
                            sh_ret <= A_PNA;
                            seq <= S_SHIFT;
                        end else if (cb == C_DEN) begin
                            sh_src <= pb[63:0];
                            sh_norm <= 1'b1;
                            sh_ret <= A_PNB;
                            seq <= S_SHIFT;
                        end else
                            seq <= bk_setup_arith && bk_req_ready ? B_WAIT : A_OP;
                    end
                end
                // pa's pre-normalising shift has run; pb may need one too.
                A_PNA: begin
                    // The engine reads its operands' significands out of pa
                    // and pb, normalised here; the backend normalises its own
                    // and takes them as they were.
                    if (!bk_form) pa[63:0] <= mul_p[63:0];
                    if (cb == C_DEN && cur != X87_RNDINT && cur != X87_XTRACT) begin
                        sh_src <= pb[63:0];
                        sh_norm <= 1'b1;
                        sh_ret <= A_PNB;
                        seq <= S_SHIFT;
                    end else
                        seq <= A_OP;
                end
                A_PNB: begin
                    if (!bk_form) pb[63:0] <= mul_p[63:0];
                    seq <= A_OP;
                end
                // The operation's first datapath step: the add, subtract,
                // multiply, divide and square root go to the backend, and
                // the transcendentals and the exact forms (FPREM, FPREM1,
                // FRNDINT, FSCALE, FXTRACT) to the engine, which drives it.
                // Every path into A_OP arrives here -- the direct one and
                // the two that come back from a denormal's pre-normalising
                // shift, whose result the engine reads out of pa and pb.
                A_OP: if (bk_form) begin
                    if (bk_req_ready) seq <= B_WAIT;
                end else if (cur == X87_TRANS || t_exact) seq <= T_GO;
                // The denormalising shift of a tiny result, which runs
                // before the rounding so the result is rounded once.
                A_TINY: begin
                    // The guard and round bits the arithmetic left are below
                    // bit 0 once the shift has moved the significand down,
                    // so they join the sticky rather than being dropped.
                    wm <= mul_p[127:64];
                    wg <= mul_p[63];
                    wrd <= mul_p[62];
                    ws <= ws || wg || wrd || |mul_p[61:0];
                    seq <= A_RND;
                end
                // Rounding at the destination's precision, and then the
                // exponent rules. A real x87 settles those, and the host
                // bench the record sets out is where they come from.
                //
                // The value is rounded once at PC as though the exponent
                // range were unbounded, and that rounded exponent decides
                // whether it is tiny: tininess after rounding. A product
                // whose exact value is below the smallest normal but whose
                // rounding carries it back up is not tiny and reports
                // precision alone; one whose rounding does not is tiny and
                // reports underflow as well. Precision control moves that
                // line, because it moves where the rounding carries -- one
                // pair of operands is tiny at PC 64 and not at PC 24, and
                // another is the other way round, which is how the bench
                // tells this rule from the alternatives.
                //
                // Then:
                //   - masked overflow stores an infinity, or the precision's
                //     largest finite value where the rounding is toward
                //     zero, with OE and PE, and C1 says which way it went;
                //   - unmasked overflow or underflow stores the result with
                //     its exponent moved by 24576, which is the 387's bias
                //     adjust, and reports OE or UE whether or not the result
                //     is inexact. Where the adjust cannot reach -- FSCALE's
                //     scale saturates, so its exponent is out of reach by
                //     construction -- the masked result is stored instead,
                //     and an infinity in every rounding mode;
                //   - masked underflow denormalises the value as it was and
                //     rounds it there, so the result goes through one
                //     rounding and not two, and reports UE where that
                //     rounding lost bits: a tiny exact result raises nothing;
                //   - the precision exception never holds a result back.
                // Take the result before rounding. `bk_raw` and `bk_raw_valid`
                // are both lane outputs registered on the same edge, so this
                // reads a settled value and not one assigned in this state --
                // the hazard that has appeared in every slice of this unit.
                B_WAIT: if (bk_raw_valid) begin
                    // An exact cancellation. The core leaves the exponent it
                    // was working at beside a significand of zero, and it is
                    // `fes_x87_round` that zeroes the exponent field when the
                    // significand rounds to nothing -- so on this path, which
                    // does not use that rounder, the zero has to be packed
                    // here. A_RND would otherwise store {sign, e, 0}, which
                    // is a pseudo-denormal rather than a zero: the unit bench
                    // caught it 240 times, on every add and subtract case
                    // whose operands cancel, and on no multiply, divide or
                    // square root.
                    //
                    // Guard, round and sticky are in the same 67 bits, so a
                    // zero there is an exact zero and nothing rounds. The
                    // sign is the core's, which already carries x87's rule
                    // that a cancellation is +0 except when rounding down.
                    if (bk_raw.significand == 67'd0) begin
                        pfl  <= pfl | bk_raw.flags;
                        pc1  <= 1'b0;
                        ares <= {bk_raw.sign, 79'd0};
                        seq  <= S_APPLY;
                    end else begin
                    wsign <= bk_raw.sign;
                    we    <= bk_raw.exponent;
                    wm    <= bk_raw.significand[66:3];
                    wg    <= bk_raw.significand[2];
                    wrd   <= bk_raw.significand[1];
                    ws    <= bk_raw.significand[0];
                    // The lanes raise IE, DE and ZE; A_RND adds PE, UE and
                    // OE. `special` can only be set for an operand class
                    // A_SETUP has already answered and never reaches here,
                    // so the value it would carry is not read. The assertion
                    // below is what makes that a checked claim rather than a
                    // comment: every bench case that reaches this state runs
                    // it, and A_SETUP's dispatch is what has to keep it true.
                    // synthesis translate_off
                    if (bk_raw.special)
                        $fatal(1, "fes_i386_x87: the DE25 backend returned a special-cased result; A_SETUP should have answered this operand class without the datapath");
                    // synthesis translate_on
                    pfl   <= pfl | bk_raw.flags;
                    seq   <= A_RND;
                    end
                end
                A_RND: begin
                    logic [66:0]        rp;
                    logic [63:0]        mag;
                    logic signed [17:0] e2;
                    logic [6:0]         k;
                    rp = round_pc(wm, wg, wrd, ws, wsign, rc, wprec);
                    mag = rp[66] ? 64'h8000_0000_0000_0000 : rp[63:0];
                    e2 = we + 18'(rp[66]);
                    // A remainder's C1 is the quotient's bit 0, not the
                    // rounding's direction -- and FPREM and FPREM1 never
                    // round, so there is nothing to record. On the engine
                    // FRNDINT's C1 is its rounding's, set in T_RUN; what
                    // reaches A_RND is already exact.
                    if (cur != X87_PREM && cur != X87_RNDINT) pc1 <= rp[64];
                    if (wtiny) begin
                        // The denormalised value, rounded here for the first
                        // and only time: the exponent field is 0, or 1 where
                        // the rounding took it up to the smallest normal.
                        if (rp[65]) begin
                            pfl[5] <= 1'b1;
                            pfl[4] <= 1'b1;
                        end
                        ares <= {wsign, mag[63] ? 15'd1 : 15'd0, mag};
                        seq <= S_APPLY;
                    end else if (e2 > 18'sd32766) begin
                        logic inf, fits;
                        inf = !cw[3] || rc == 2'd0 || (rc == 2'd1 && wsign) || (rc == 2'd2 && !wsign);
                        fits = e2 - 18'sd24576 <= 18'sd32766 && !wsat;
                        if (rp[65]) pfl[5] <= 1'b1;
                        pfl[3] <= 1'b1;
                        if (cw[3] || !fits) begin
                            pfl[5] <= 1'b1;
                            pc1 <= inf;
                            ares <= inf ? {wsign, 15'h7fff, 1'b1, 63'd0}
                                        : {wsign, 15'h7ffe, max_sig(wprec)};
                        end else
                            ares <= {wsign, 15'(e2 - 18'sd24576), mag};
                        seq <= S_APPLY;
                    end else if (e2 < 18'sd1) begin
                        if (cw[4] || wsat || we < -18'sd24575) begin
                            // Denormalise the value as it was, not as the
                            // rounding above left it, so the result goes
                            // through one rounding only. The precision
                            // exception is the denormalised rounding's too,
                            // so nothing is recorded here.
                            k = (18'sd1 - we) > 18'sd66 ? 7'd66 : 7'((18'sd1 - we));
                            wtiny <= 1'b1;
                            we <= 18'sd1;
                            if (k < 7'd65) begin
                                sh_src <= wm;
                                sh_norm <= 1'b0;
                                sh_pow <= 6'(7'd64 - k);
                                sh_ret <= A_TINY;
                                seq <= S_SHIFT;
                            end else begin
                                // Below the round bit: nothing is left but
                                // the sticky, which rounds to zero or to the
                                // smallest denormal.
                                wm <= 64'd0;
                                wg <= 1'b0;
                                wrd <= 1'b0;
                                ws <= 1'b1;
                            end
                        end else begin
                            if (rp[65]) pfl[5] <= 1'b1;
                            pfl[4] <= 1'b1;
                            ares <= {wsign, 15'(e2 + 18'sd24576), mag};
                            seq <= S_APPLY;
                        end
                    end else begin
                        if (rp[65]) pfl[5] <= 1'b1;
                        ares <= {wsign, 15'(e2), mag};
                        seq <= S_APPLY;
                    end
                end
                // ---- The transcendental engine. ----
                // `tr_start` is this state: the engine takes the operands the
                // pre-normalising shifts have settled in pa, oa_e, pb and
                // ob_e, which were assigned at least a clock ago.
                T_GO: seq <= T_RUN;
                // Its last operation's result, unrounded, into the registers
                // A_RND reads, so the rounding under the control word,
                // overflow, underflow and C1 are the arithmetic's. `tr_done`
                // and the fin_* values are the engine's registers, written
                // on the same edge. The instruction is inexact by definition
                // (rules.md G6), so PE is set whatever the last operation was.
                T_RUN: if (tr_done && bcd) begin
                    // FBLD: the sum is exact and raises nothing, so it is the
                    // loaded value as it stands, with no rounding. The sign
                    // is bit 79 and bits 78 to 72 are ignored (387 PRM Figure
                    // 2-10, note 3), and unlike FILD a zero keeps its sign:
                    // "the sign of the source is preserved, including the case
                    // where the value is negative zero" (387 PRM section 4.3.8).
                    ares <= tr_fin_zero ? {mval[79], 79'd0} : {mval[79], tr_fin_exp[14:0], tr_fin_sig[66:3]};
                    seq <= S_APPLY;
                end else if (tr_done) begin
                    // The exact forms are not inexact by definition: FRNDINT
                    // reports its rounding's PE and C1, FPREM its quotient,
                    // and the rest round in A_RND like any exact value.
                    tr_eng <= cur == X87_TRANS;
                    if (cur == X87_TRANS || (cur == X87_RNDINT && tr_rnd_pe)) pfl[5] <= 1'b1;
                    if (cur == X87_RNDINT) pc1 <= tr_rnd_c1;
                    if (cur == X87_PREM) begin
                        // C2 alone for a partial step; otherwise the quotient's
                        // low three bits as C0, C3 and C1. An unmasked
                        // pre-operation exception reports none of them.
                        pcc <= pre_um(pfl, cw) ? 4'd0
                             : tr_prem_part ? 4'b0100
                             : {tr_prem_q[1], 1'b0, tr_prem_q[0], tr_prem_q[2]};
                        pc1 <= !pre_um(pfl, cw) && !tr_prem_part && tr_prem_q[0];
                    end
                    wtiny <= 1'b0;
                    // A scale of 2^16 or more stands in for the true one, so the
                    // bias adjust of an unmasked overflow or underflow cannot.
                    wsat <= cur == X87_SCALE && cb != C_ZERO && ob_e >= 18'sd16399;
                    // FPTAN pushes 1.0; FSINCOS pushes the engine's cosine and
                    // FXTRACT the significand.
                    if (t_ins == 4'd2 || cur == X87_XTRACT) ares2 <= tr_second;
                    if (tr_fin_zero) begin
                        // FRNDINT's zero keeps the operand's sign (387 PRM).
                        ares <= {cur == X87_RNDINT ? pa[79] : tr_fin_sign, 79'd0};
                        seq <= S_APPLY;
                    end else begin
                        wsign <= tr_fin_sign;
                        we <= tr_fin_exp;
                        wm <= tr_fin_sig[66:3];
                        wg <= tr_fin_sig[2];
                        wrd <= tr_fin_sig[1];
                        ws <= tr_fin_sig[0];
                        seq <= A_RND;
                    end
                end
                S_POST: begin
                    rnd_q <= rnd_w[64:0];
                    rnd_inex_q <= rnd_w[65];
                    rnd_up_q <= rnd_w[66];
                    seq <= S_POST2;
                end
                S_POST2: begin
                    // The rounded result, its flags, and whether an unmasked
                    // exception means the CPU must make no access.
                    logic [5:0] f;
                    logic       c1v;
                    f = pfl;
                    c1v = rnd_up_q;
                    if (bcd) begin
                        // FBSTP: the rounded magnitude has to fit 18 digits.
                        // One that does not is invalid and stores the packed
                        // decimal indefinite, with nothing rounded up; one
                        // that does goes to T_BST with its flags, C1 and
                        // the no-access decision already final, since the
                        // CPU takes the value the moment the sequencer
                        // reaches S_RDY.
                        if (rnd_q > BCD_MAX) begin
                            f[0] = 1'b1;
                            c1v = 1'b0;
                            sres <= BCD_INDEFINITE;
                        end else if (rnd_inex_q) f[5] = 1'b1;
                    end else if (c_int) begin
                        if (int_oor) begin
                            f[0] = 1'b1;
                            c1v = 1'b0;
                            sres <= {16'd0, int_indefinite(c_iw)};
                        end else begin
                            if (rnd_inex_q) f[5] = 1'b1;
                            sres <= {16'd0, int_bits};
                        end
                    end else begin
                        if (real_ovf) begin
                            // Masked overflow stores infinity, or the
                            // format's largest finite value when the
                            // rounding is toward zero (387 PRM 3.1.7); C1
                            // says which way the rounding went.
                            logic inf;
                            inf = rc == 2'd0 || (rc == 2'd1 && c_sign) || (rc == 2'd2 && !c_sign);
                            f[3] = 1'b1;
                            f[5] = 1'b1;
                            c1v = inf;
                            sres <= c_f64
                                ? (inf ? {16'd0, c_sign, 11'h7ff, 52'd0}
                                       : {16'd0, c_sign, 11'h7fe, 52'hfffffffffffff})
                                : (inf ? {48'd0, c_sign, 8'hff, 23'd0}
                                       : {48'd0, c_sign, 8'hfe, 23'h7fffff});
                        end else begin
                            if (real_unf) f[4] = 1'b1;
                            if (rnd_inex_q) f[5] = 1'b1;
                            sres <= c_f64 ? {16'd0, c_sign, real_bits[62:0]}
                                          : {48'd0, c_sign, real_bits[30:0]};
                        end
                    end
                    // An unmasked overflow or underflow stores nothing, so
                    // there is no rounded result for the precision exception
                    // or C1 to describe: the operand is left on the stack
                    // for the handler, which reads OE or UE alone. The 387
                    // PRM does not say this in as many words; the host x87
                    // (FST m32 and m64, each of OM and UM clear) and the
                    // oracle (Bochs's FPU_exception for a store) both do it.
                    if (unmasked(f & 6'b011000, cw)) begin
                        f[5] = 1'b0;
                        c1v = 1'b0;
                    end
                    pfl <= f;
                    pc1 <= c1v;
                    // Whether the CPU makes the access, which S_APPLY's pop
                    // follows: an unmasked precision exception stores and
                    // pops, every other unmasked one stores nothing.
                    pnx <= mem_held(f, cw);
                    seq <= bcd && !f[0] ? T_BST_IN : S_RDY;
                end
                // ---- Packed decimal (#1958). ----
                // FBSTP: the rounded integer to 18 digits by double-dabble,
                // one bit a clock from the top: each digit of five or more
                // gains three, then the digits shift left with the next bit
                // coming in at the bottom. Sixty bits hold 10^18 - 1.
                T_BST_IN: begin
                    sres[71:0] <= 72'd0;
                    bs_n <= 6'd60;
                    seq <= T_BST;
                end
                // The packed value: the sign in bit 79, zeros in bits 78 to
                // 72 (387 PRM Figure 2-10, note 3: "zeros when storing") and
                // the digits. The top byte is written a clock after the
                // last bit went in, for the same reason as above.
                T_BST: begin
                    if (bs_n != 6'd0) begin
                        sres[71:0] <= {bs_adj[70:0], rnd_q[59]};
                        rnd_q[59:0] <= {rnd_q[58:0], 1'b0};
                        bs_n <= bs_n - 6'd1;
                    end else begin
                        sres[79:72] <= {c_sign, 7'd0};
                        seq <= S_RDY;
                    end
                end
                S_RDY: if (flush) seq <= S_IDLE;
                       else if (q_st_enq) begin
                           seq <= S_IDLE;
                           started <= 1'b0;
                           fired <= 1'b0;
                           committed <= 1'b0;
                           pnx <= 1'b0;
                       end else if (scalar_wb && wb_last) begin
                           if (cur == X87_ST_M || cur == X87_STP_M) begin
                               if (unmasked(pfl, cw)) latched <= 1'b1;
                               fl <= fl | pfl;
                               if (psf) sf <= 1'b1;
                               cc[1] <= pc1;
                               if (!mem_held(pfl, cw) && cur_pop) begin
                                   empty[top] <= 1'b1;
                                   top <= top + 3'd1;
                               end
                               seq <= S_IDLE;
                               started <= 1'b0;
                               fired <= 1'b0;
                               committed <= 1'b0;
                               pnx <= 1'b0;
                           end else
                               seq <= S_APPLY;
                       end
                // FNSAVE's register read, one for each register's three
                // chunks: the first chunk waits for it.
                S_SAVE_RD: begin
                    if (flush) seq <= S_IDLE;
                    else if (scalar_wb && wb_last) seq <= S_APPLY;
                    else if (iss && iss_part[5]) ra_idx <= top + iss_part[4:2];
                end
                // Every architectural change the operation makes, at the
                // instruction's commit. An unmasked exception leaves the
                // stack and the destination as they were and sets ES, which
                // raises ERROR# and latches BUSY#, as a 387 on an AT does.
                S_APPLY: begin
                    logic [5:0]  f;
                    logic        stk, um, c1, ccw, wr, pop, push, c1_wr, ovf;
                    logic [79:0] v;
                    logic [3:0]  nc;
                    cls_e        c0cls, cicls;
                    f = pfl;
                    stk = psf;
                    c1 = pc1;
                    ccw = 1'b0;
                    ovf = 1'b0;
                    // The control forms, FNOP and FFREE leave the condition
                    // codes as they are; every other form writes C1.
                    c1_wr = !(cur == X87_NOP || cur == X87_STCW || cur == X87_STSW || cur == X87_STENV
                              || cur == X87_LDENV || cur == X87_SAVE || cur == X87_RSTOR
                              || cur == X87_FREE || cur == X87_LDCW);
                    nc = cc;
                    if (pcc_wr) begin
                        // A compare's codes, worked out when its operands
                        // were read.
                        ccw = 1'b1;
                        nc = pcc;
                    end
                    v = 80'd0;
                    wr = 1'b0;
                    pop = 1'b0;
                    push = 1'b0;
                    c0cls = class_of(ra_val, empty[top]);
                    cicls = class_of(rb_val, empty[top + cur_i]);
                    seq <= S_IDLE;
                    started <= 1'b0;
                    fired <= 1'b0;
                    committed <= 1'b0;
                    pnx <= 1'b0;
                    case (cur)
                        X87_LD_M, X87_LD_ST, X87_CONST: begin
                            // A push: an occupied destination is a stack
                            // overflow, whose masked result is the real
                            // indefinite (387 PRM section 3.1.7).
                            push = 1'b1;
                            v = cur == X87_CONST ? constant_of(cur_i, rc)
                              : cur == X87_LD_ST ? rb_val
                              : 80'd0;
                            if (cur == X87_LD_M) begin
                                f = ld_fl;
                                v = bcd ? ares : m_val;
                            end
                            if (cur == X87_LD_ST && cicls == C_EMPTY) begin
                                f[0] = 1'b1;
                                stk = 1'b1;
                                c1 = 1'b0;
                                v = INDEFINITE;
                            end
                            if (!empty[push_i]) begin
                                f[0] = 1'b1;
                                stk = 1'b1;
                                c1 = 1'b1;
                                v = INDEFINITE;
                            end
                            wr = 1'b1;
                        end
                        X87_ST_ST, X87_STP_ST: begin
                            // FST and FSTP of ST(i): an empty ST(0) is a
                            // stack underflow.
                            v = ra_val;
                            if (c0cls == C_EMPTY) begin
                                f[0] = 1'b1;
                                stk = 1'b1;
                                c1 = 1'b0;
                                v = INDEFINITE;
                            end
                            wr = 1'b1;
                            pop = cur == X87_STP_ST;
                        end
                        X87_XCH: begin
                            // FXCH: an empty register at either end is a
                            // stack underflow, and the masked result puts
                            // the real indefinite in both.
                            if (c0cls == C_EMPTY || cicls == C_EMPTY) begin
                                f[0] = 1'b1;
                                stk = 1'b1;
                                c1 = 1'b0;
                            end
                            wr = 1'b1;
                        end
                        X87_CHS, X87_ABS: begin
                            v = {cur == X87_CHS ? ~ra_val[79] : 1'b0, ra_val[78:0]};
                            if (c0cls == C_EMPTY) begin
                                f[0] = 1'b1;
                                stk = 1'b1;
                                v = INDEFINITE;
                            end
                            c1 = 1'b0;
                            wr = 1'b1;
                        end
                        X87_TST: begin
                            // FTST compares ST(0) with +0.0: C3 C2 C0 are
                            // 0 0 0 above, 0 0 1 below, 1 0 0 equal, and
                            // 1 1 1 when the two are not comparable, which
                            // raises invalid (387 PRM, FTST).
                            ccw = 1'b1;
                            c1 = 1'b0;
                            case (c0cls)
                                C_EMPTY: begin
                                    nc = {1'b1, 1'b1, 1'b0, 1'b1};
                                    f[0] = 1'b1;
                                    stk = 1'b1;
                                end
                                C_QNAN, C_SNAN, C_UNSUP: begin
                                    nc = {1'b1, 1'b1, 1'b0, 1'b1};
                                    f[0] = 1'b1;
                                end
                                C_ZERO: nc = {1'b1, 1'b0, 1'b0, 1'b0};
                                default: begin
                                    nc = {1'b0, 1'b0, 1'b0, ra_val[79]};
                                    if (c0cls == C_DEN) f[1] = 1'b1;
                                end
                            endcase
                        end
                        X87_XAM: begin
                            // FXAM's classes (387 PRM, Table 3.6): C1 is the
                            // sign, and C3 C2 C0 name the class, with the
                            // unsupported formats 0 0 0.
                            ccw = 1'b1;
                            c1 = ra_val[79] && c0cls != C_EMPTY;
                            case (c0cls)
                                C_UNSUP: nc = {1'b0, 1'b0, 1'b0, 1'b0};
                                C_QNAN, C_SNAN: nc = {1'b0, 1'b0, 1'b0, 1'b1};
                                C_NORM: nc = {1'b0, 1'b1, 1'b0, 1'b0};
                                C_INF: nc = {1'b0, 1'b1, 1'b0, 1'b1};
                                C_ZERO: nc = {1'b1, 1'b0, 1'b0, 1'b0};
                                C_EMPTY: nc = {1'b1, 1'b0, 1'b0, 1'b1};
                                default: nc = {1'b1, 1'b1, 1'b0, 1'b0};  // denormal
                            endcase
                        end
                        X87_ARITH, X87_RNDINT, X87_SCALE, X87_DIV, X87_SQRT,
                        X87_PREM: begin
                            // The result goes to ST(0), or to ST(i) for the
                            // DC and DE forms, and DE pops ST(0) after it.
                            // X87_DIV belongs here and not in a case of its
                            // own: a divide's destination, pop and write are
                            // the add's. Leaving it out of this list and the
                            // register write below left the flags landing and
                            // the result not written, which read as "the
                            // divide returned its dividend".
                            v = ares;
                            wr = 1'b1;
                            pop = a_pop1 && !(q_active && q_captured);
                        end
                        X87_TRANS: begin
                            // The trigonometric forms write C2: clear where
                            // the operand was reduced, set where it was out
                            // of range, which leaves the stack as it was.
                            if (t_trig) begin
                                ccw = 1'b1;
                                nc = {cc[3], tr_c2, 1'b0, cc[0]};
                            end
                            // A result the engine produced is inexact and, if
                            // it is tiny, an underflow (rules.md G6, G12).
                            if (tr_eng && ares[78:64] == 15'd0 && ares[63:0] != 64'd0) f[4] = 1'b1;
                            if (tr_nowr) c1 = 1'b0;
                            else if (t_push) begin
                                // FSINCOS and FPTAN: the result replaces ST(0)
                                // and the cosine or the 1.0 is pushed, as
                                // FXTRACT's two results are.
                                push = 1'b1;
                                v = ares2;
                                wr = 1'b1;
                                if (!empty[push_i] && !tr_under) begin
                                    f = 6'b000001;
                                    stk = 1'b1;
                                    c1 = 1'b1;
                                    ovf = 1'b1;
                                    v = INDEFINITE;
                                end
                            end else begin
                                v = ares;
                                wr = 1'b1;
                                pop = a_pop1;
                            end
                        end
                        X87_CMP: pop = a_pop1 || a_pop2;
                        X87_XTRACT: begin
                            // FXTRACT replaces ST(0) with its exponent and
                            // pushes the significand, so the push carries the
                            // significand and the apply's second cycle writes
                            // the exponent to the register ST(0) was.
                            push = 1'b1;
                            v = ares2;
                            wr = 1'b1;
                            if (!empty[push_i]) begin
                                // A stack overflow, and only that, puts the
                                // real indefinite in both: a NaN operand
                                // gives both results the quieted NaN, so the
                                // second write below tests the overflow and
                                // not the invalid flag.
                                f[0] = 1'b1;
                                stk = 1'b1;
                                c1 = 1'b1;
                                ovf = 1'b1;
                                v = INDEFINITE;
                            end
                        end
                        X87_FREE: empty[top + cur_i] <= 1'b1;
                        X87_INCSTP: begin
                            top <= top + 3'd1;
                            c1 = 1'b0;
                        end
                        X87_DECSTP: begin
                            top <= top - 3'd1;
                            c1 = 1'b0;
                        end
                        X87_INIT, X87_SAVE: begin
                            // FNINIT, and FNSAVE once its image is stored,
                            // leave the unit as FINIT does (387 PRM section
                            // 4.8.1): control 037Fh, no flags, every tag
                            // empty, the pointers and the opcode cleared.
                            cw <= 16'h037f;
                            fl <= 6'd0;
                            sf <= 1'b0;
                            cc <= 4'd0;
                            top <= 3'd0;
                            empty <= 8'hff;
                            opcode <= 11'd0;
                        end
                        X87_CLEX: begin
                            // FNCLEX clears the exception flags, the stack
                            // flag and ES, and keeps the condition codes and
                            // TOP (387 PRM, FCLEX).
                            fl <= 6'd0;
                            sf <= 1'b0;
                        end
                        X87_LDCW: begin
                            cw <= mval[15:0];
                            // A new mask set can expose a flag the old one
                            // masked, and ES follows the registered control
                            // word, so the edge detector below would see it
                            // a cycle after this apply has made the unit
                            // idle. Latch BUSY# here, against the word being
                            // loaded (387 PRM section 2.3.1: FLDCW reports
                            // an exception it unmasks at the next ESC or
                            // WAIT).
                            if (unmasked(fl | f, mval[15:0])) latched <= 1'b1;
                        end
                        X87_STENV: cw[5:0] <= 6'h3f;  // FNSTENV masks every exception
                        X87_ST_M, X87_STP_M: pop = cur_pop;
                        X87_LDENV, X87_RSTOR:
                            // The whole environment is in: ERROR# now
                            // follows the flags and masks it loaded.
                            if (es) latched <= 1'b1;
                        default: ;  // FNOP, FNSTCW, FNSTSW
                    endcase
                    // Invalid, denormal and divide-by-zero are detected
                    // before the result exists, so an unmasked one leaves the
                    // operands and TOP alone. Overflow, underflow and
                    // precision are detected after it: unmasked, the result
                    // is still written, with the bias adjust A_RND applied,
                    // so they must not hold the write back. A real x87 is
                    // where both halves come from (the host probe: 0 times
                    // infinity with IM clear leaves both operands on the
                    // stack, while an inexact add with PM clear writes its
                    // result and pops). Every other form's destination is
                    // memory or raises none of the three, and there overflow
                    // and underflow hold the result back as well while
                    // precision still does not (mem_held, #1872): a store
                    // whose access S_POST2 let through pops here.
                    um = a_form ? pre_um(f, cw) : mem_held(f, cw);
                    // ... and because such an exception means the operation
                    // never produced a result, the exceptions the result
                    // would have raised are not reported with it: a real x87
                    // adding the largest denormal to just over one with DM
                    // clear reports the denormal alone, and not the precision
                    // exception the sum would have raised.
                    if (a_form && um) begin
                        f[5:3] = 3'b000;
                        // ... and C1, which says which way the rounding
                        // went, has nothing to say about a result that was
                        // never produced. A stack fault keeps its C1,
                        // because there it says overflow or underflow and
                        // the handler reads it.
                        if (!stk) c1 = 1'b0;
                    end
                    // ERROR# rises with this apply, and the board latches
                    // BUSY# on that edge. Setting it here rather than from
                    // the edge detector below closes the cycle between this
                    // apply, which makes the unit idle, and the detector's
                    // own edge, where an ESC would see neither busy nor
                    // latched (387 PRM Appendix F.2, the AT's latch).
                    // Any unmasked exception raises ERROR# and latches
                    // BUSY#, including the ones that do not hold the result
                    // back: the latch is what the next ESC waits on, and the
                    // flags and the latch have to go up together. `um` above
                    // gates the write and this gates the latch, and they are
                    // not the same set -- an unmasked precision exception
                    // writes its result and still latches.
                    if (unmasked(f, cw)) latched <= 1'b1;
                    // The flags and the stack flag are sticky; ES stays set
                    // until FNCLEX, FNINIT or the F1h reset clears it.
                    if (cur != X87_INIT && cur != X87_SAVE && cur != X87_CLEX) begin
                        fl <= fl | f;
                        if (stk) sf <= 1'b1;

                        if (c1_wr) cc[1] <= c1;
                        if (ccw) cc <= {nc[3], nc[2], c1, nc[0]};
                    end
                    // An unmasked exception leaves the registers and TOP as
                    // they were; a masked one delivers its result.
                    if (!um) begin
                        if (a_pop2) begin
                            // FCOMPP and FUCOMPP drop both registers.
                            empty[top] <= 1'b1;
                            empty[top + 3'd1] <= 1'b1;
                            top <= top + 3'd2;
                        end else if (push) begin
                            top <= push_i;
                            empty[push_i] <= 1'b0;
                            rw_idx <= push_i;
                            rw_val <= v;
                            rw_en <= wr;
                        end else if (pop) begin
                            empty[top] <= 1'b1;
                            top <= top + 3'd1;
                        end
                        if (cur == X87_ST_ST || cur == X87_STP_ST) begin
                            rw_idx <= top + cur_i;
                            rw_val <= v;
                            rw_en <= 1'b1;
                            // FSTP ST(0) writes the destination and pops the
                            // same register: the pop wins, so it reads empty.
                            if (empty[top + cur_i] && !(pop && cur_i == 3'd0))
                                empty[top + cur_i] <= 1'b0;
                        end
                        if (cur == X87_CHS || cur == X87_ABS) begin
                            rw_idx <= top;
                            rw_val <= v;
                            rw_en <= 1'b1;
                            // A masked stack underflow leaves the real
                            // indefinite in the destination, so it is no
                            // longer empty and its tag reads special.
                            empty[top] <= 1'b0;
                        end
                        if (cur == X87_XCH) begin
                            // Two writes, so two cycles: ST(0) now and
                            // ST(i) next.
                            rw_idx <= top;
                            rw_val <= f[0] ? INDEFINITE : rb_val;
                            rw_en <= 1'b1;
                            empty[top] <= 1'b0;
                            empty[top + cur_i] <= 1'b0;
                            sres <= f[0] ? INDEFINITE : ra_val;
                            a2_idx <= top + cur_i;
                            seq <= S_APPLY2;
                        end
                        if (cur == X87_ARITH || cur == X87_RNDINT || cur == X87_SCALE
                            || cur == X87_DIV || cur == X87_SQRT
                            || cur == X87_PREM || (cur == X87_TRANS && !t_push && !tr_nowr)) begin
                            rw_idx <= a_dst;
                            rw_val <= v;
                            rw_en <= 1'b1;
                            // A popping form whose destination is ST(0) --
                            // FADDP ST(0),ST -- writes the register and pops
                            // it: the pop wins, so it reads empty.
                            // Bypassed arithmetic started with an occupied
                            // destination. Its logical slot may have moved
                            // or been popped; only its physical value changes.
                            if (!(q_active && q_captured) && !(pop && a_dst == top))
                                empty[a_dst] <= 1'b0;
                        end
                        if (cur == X87_XTRACT || (cur == X87_TRANS && t_push && !tr_nowr)) begin
                            // A push form's stack underflow leaves the indefinite
                            // in the register ST(0) was too, so it stops being empty.
                            if (cur == X87_TRANS) empty[top] <= 1'b0;
                            // The push above wrote the significand; the
                            // exponent goes to the register ST(0) was.
                            sres <= ovf ? INDEFINITE : ares;
                            a2_idx <= top;
                            seq <= S_APPLY2;
                        end
                    end
                end
                S_APPLY2: begin
                    rw_idx <= a2_idx;
                    rw_val <= sres;
                    rw_en <= 1'b1;
                    seq <= S_IDLE;
                end
                default: ;
            endcase
            // The opcode a non-control ESC instruction leaves behind, which
            // FNSTENV and FNSAVE store: the forms fes_i386_decode gives
            // X87P_NONE leave it, as a 387 does. It is written at the
            // instruction's commit, with the x87 pointers, so one that
            // faults or is squashed leaves it alone.
            if (scalar_wb && wb_last && started && !cur_ctrl) opcode <= cur_op_raw;
            if (q_commit && q_kind[q_slot_t'(q_wbptr)] != QK_NOP) opcode <= q_op[q_slot_t'(q_wbptr)];
            if (q_early_pop) begin
                empty[top] <= 1'b1;
                top <= top + 3'd1;
            end
            if (q_fstp0) begin
                empty[top] <= 1'b1;
                top <= top + 3'd1;
            end
            if (q_push) begin
                top <= push_i;
                empty[push_i] <= 1'b0;
            end
            if (pipe_do_arith && h_is_pop) begin
                empty[top] <= 1'b1;
                top <= top + 3'd1;
            end
            if (pipe_do_unary) begin
                if (h_is_fld_st) begin
                    top <= push_i;
                    empty[push_i] <= 1'b0;
                end else if (h_is_fstp_st) begin
                    empty[top] <= 1'b1;
                    top <= top + 3'd1;
                    if (head_op[2:0] != 3'd0) empty[top + head_op[2:0]] <= 1'b0;
                end else if (h_is_fst_st) begin
                    empty[top + head_op[2:0]] <= 1'b0;
                end
            end
            if (pipe_do_cmp) begin
                if (h_cmp_pop2) begin
                    empty[top] <= 1'b1;
                    empty[top + 3'd1] <= 1'b1;
                    top <= top + 3'd2;
                end else if (h_cmp_pop1) begin
                    empty[top] <= 1'b1;
                    top <= top + 3'd1;
                end
            end
            if (pipe_do_fild) begin
                top <= push_i;
                empty[push_i] <= 1'b0;
            end
            // Fast FCOM/FCOMP/FCOMPP result from stage 1 (no p2..p4 stage).
            if (!rnd_stall && !mul_stall && p1_valid && !p1.is_scalar && p1.is_cmp) begin
                cc[3] <= cmp_fast_cc[3];
                cc[2] <= cmp_fast_cc[2];
                cc[0] <= cmp_fast_cc[0];
                if (p1.c1_seq == last_c1_seq && !(q_swap || q_fstp0 || q_push || pipe_do_arith || pipe_do_unary || pipe_do_cmp || pipe_do_fild))
                    cc[1] <= 1'b0;
            end
            // FXCH, FSTP ST(0) and a non-faulting FLD all clear C1. If any one
            // passed an older arithmetic operation, its later completion
            // still records its sticky exceptions but cannot overwrite C1.
            if (q_swap || q_fstp0 || q_push || (q_active && q_clear_c1 && seq == S_APPLY)) cc[1] <= 1'b0;
            if (p1_pass_wb && p1.c1_seq == last_c1_seq && !(q_swap || q_fstp0 || q_push || pipe_do_arith || pipe_do_unary || pipe_do_cmp || pipe_do_fild))
                cc[1] <= 1'b0;
            if (p4_valid && !p4.is_scalar && !rnd_stall) begin
                fl <= fl | p4_res_fl;
                if (p4.c1_seq == last_c1_seq && !(q_swap || q_fstp0 || q_push || pipe_do_arith || pipe_do_unary || pipe_do_cmp || pipe_do_fild))
                    cc[1] <= p4_res_c1;
            end
            // The instruction the unit owns has issued its first uop, which
            // is set after the case so that a take and an issue in the same
            // cycle -- a load form, which does not hold -- leaves it set.
            // Only an instruction the unit has taken (or takes now) owns it:
            // a form it never takes -- one it does not build, issued on a
            // wrong path and flushed -- must leave nothing behind, since a
            // flush clears `fired` only with `started` (#2135 slice 1:
            // Quake's FNINIT held for ever behind a flushed D9 /1). `hold`
            // lets an unbuilt form issue while an older operation still holds
            // `started` (it has committed and runs on to its apply), so
            // `started` alone does not make the issuing uop the unit's: an
            // unbuilt form never sets `fired`, or this edge would override
            // the apply's clear (Codex, #2195).
            if (scalar_iss && iss_fire && iss_first && !iss_wait && !iss_nowait && !unbuilt && (started || take) && !q_st_enq) fired <= 1'b1;
            // FNINIT and FNCLEX, at their own commit, after the case above
            // so FNINIT's reset wins over an operation finishing with it.
            if (scalar_wb && wb_last && nw != 2'd0) begin
                nw <= 2'd0;
                nw_waiting <= 1'b0;
                if (nw == 2'd1) begin
                    cw <= 16'h037f;
                    fl <= 6'd0;
                    sf <= 1'b0;
                    cc <= 4'd0;
                    top <= 3'd0;
                    empty <= 8'hff;
                    opcode <= 11'd0;
                end else begin
                    fl <= 6'd0;
                    sf <= 1'b0;
                end
            end
            end
            // Already-committed speculative store commits outside the flush-abort
            // branch so a flush of a younger speculative store cannot suppress it.
            if (q_st_pop) begin
                fl <= fl | head_meta.fl;
                if (head_meta.sf) sf <= 1'b1;
                cc[1] <= head_meta.c1;
                if (head_meta.pop) begin
                    empty[top] <= 1'b1;
                    top <= top + 3'd1;
                end
            end
            // The environment arrives field by field, with the control
            // word before the status word, so the summary can rise on the
            // old flags part way through: the latch waits for the whole
            // instruction, and its own apply sets it if ES is still active.
            //
            // A write to port F0h in this cycle wins. The apply that raises
            // an exception sets the latch itself, in the same cycle as the
            // flags, so this edge fires the cycle *after* it, when ES is up
            // and `es_q` has not caught up -- and an F0h write landing in
            // that one cycle would be undone by it, leaving the latch set
            // and every later ESC held for ever. Clearing the latch is what
            // the port is for, and a genuinely new exception sets it from
            // its own apply above and not from here.
            if (es && !es_q && !env_load && !f0) latched <= 1'b1;
        end
    end

    // Unified 4-stage fast pipeline state machine (non-scalar ops survive CPU flush).
    always_ff @(posedge clk) begin
        if (reset || f1) begin
            p1_valid    <= 1'b0;
            p2_valid    <= 1'b0;
            p3_valid    <= 1'b0;
            p4_valid    <= 1'b0;
            mul_state   <= M_IDLE;
            mul_idx     <= 4'd0;
            mul_sh_reg  <= 3'd0;
            mul_acc     <= 128'd0;
            last_c1_seq <= 8'd0;
            wb_reg_val  <= 80'd0;
        end else begin
            // Sequence counter for C1 ordering across overlapped ops.
            if (q_swap || q_fstp0 || q_push || pipe_do_arith || pipe_do_unary || pipe_do_cmp || pipe_do_fild)
                last_c1_seq <= last_c1_seq + 8'd1;

            // Cancel in-flight scalar op only (never retired overlapped ops).
            if (bk_cancel) begin
                if (p1_valid && p1.is_scalar) begin
                    p1_valid  <= 1'b0;
                    mul_state <= M_IDLE;
                end
                if (p2_valid && p2.is_scalar) p2_valid <= 1'b0;
                if (p3_valid && p3.is_scalar) p3_valid <= 1'b0;
                if (p4_valid && p4.is_scalar) p4_valid <= 1'b0;
            end else begin
                // Stage 4: 1-cycle denormalize stall for tiny non-scalar results.
                if (rnd_stall) begin
                    p4.raw.significand <= fes_x87_pkg::shr_sticky(p4.raw.significand, 18'(18'sd1 - p4.raw.exponent));
                    p4.raw.exponent    <= 18'sd1;
                    p4.denorm_done     <= 1'b1;
                    p4.was_tiny        <= p4_tiny_cond;
                end else begin
                    if (p4_rf_wr) wb_reg_val <= p4_res_val;
                    else if (p1_pass_wb && p1.wr_en) wb_reg_val <= p1_pass_val;
                    else if (pre_take && drain_q_push) wb_reg_val <= q_push_val;

                    // Stage 3 -> Stage 4
                    p4_valid <= p3_valid;
                    p4       <= p4_d;

                    // Stage 2 -> Stage 3
                    p3_valid <= p2_valid;
                    p3       <= p3_d;

                    // Stage 1 -> Stage 2 + 1-DSP multiplier FSM
                    if (p1_needs_mul_iter) begin
                        case (mul_state)
                            M_IDLE: begin
                                mul_a      <= p1_ua.significand;
                                mul_b      <= p1_ub.significand;
                                mul_sign   <= p2_d.sign;
                                mul_de     <= p2_d.flags[1];
                                mul_exp    <= p1_ua.exponent + p1_ub.exponent - 18'sd16383;
                                dsp_p_reg  <= 48'd0;
                                mul_sh_reg <= 3'd0;
                                mul_acc    <= 128'd0;
                                mul_idx    <= 4'd0;
                                mul_state  <= M_RUN;
                                p2_valid   <= 1'b0;
                            end
                            M_RUN: begin
                                mul_acc    <= mul_prod_128;
                                dsp_p_reg  <= dsp_p_comb;
                                mul_sh_reg <= {1'b0, mul_ai} + {1'b0, mul_bi};
                                if (mul_idx == 4'd8) mul_state <= M_LAST;
                                else mul_idx <= mul_idx + 4'd1;
                                p2_valid   <= 1'b0;
                            end
                            M_LAST: begin
                                p2_valid  <= 1'b1;
                                p2        <= p2_d;
                                p2_dist   <= (p1_distance >= 18'd67) ? 7'd67 : p1_distance[6:0];
                                mul_state <= M_IDLE;
                            end
                            default: begin
                                mul_state <= M_IDLE;
                                p2_valid  <= 1'b0;
                            end
                        endcase
                    end else begin
                        p2_valid <= p1_valid && !p1.is_cmp && !p1_pass_wb;
                        p2       <= p2_d;
                        p2_dist  <= (p1_distance >= 18'd67) ? 7'd67 : p1_distance[6:0];
                        if (p1_valid && p1_is_mul && !p2_d.special && p1_narrow24)
                            dsp_p_reg <= dsp_p_comb;
                    end

                    // Stage 0 -> Stage 1 (only when !mul_stall && !rnd_stall)
                    if (!mul_stall) begin
                        if (pipe_do_arith) begin
                            p1_valid    <= 1'b1;
                            p1          <= '0;
                            p1.op       <= h_arith_op;
                            p1.is_mem   <= h_is_mem;
                            p1.rev      <= h_rev;
                            p1.mem32    <= head_mem;
                            p1.pc       <= pc;
                            p1.rc       <= rc;
                            p1.fwd_a_wb <= h_fwd_a;
                            p1.fwd_b_wb <= h_fwd_b;
                            p1.narrow24       <= h_n24_a && h_n24_b;
                            p1.mul_needs_iter <= (h_arith_op == XOP_MUL) && !h_z_a && !h_z_b && !(h_n24_a && h_n24_b);
                            p1.wr_en    <= !(h_is_pop && head_op[2:0] == 3'd0);
                            p1.tag      <= h_free_tag;
                            p1.c1_seq   <= last_c1_seq + 8'd1;
                        end else if (pipe_do_unary) begin
                            p1_valid        <= 1'b1;
                            p1              <= '0;
                            p1.is_pass      <= 1'b1;
                            p1.pass_kind    <= h_is_fchs_fabs ? (head_op[0] ? 2'd2 : 2'd1) : 2'd0;
                            p1.pass_special <= h_p4_fwd_a ? 1'b0 : (h_p1_fwd_a ? 1'b0 : cls_bits[h_src_a][1]);
                            p1.pass_zero    <= h_p4_fwd_a ? 1'b0 : (h_p1_fwd_a ? p1.pass_zero : (cls_bits[h_src_a] == 2'b01));
                            p1.pass_n24     <= h_p4_fwd_a ? p4_fwd_n24 : (h_p1_fwd_a ? p1.pass_n24 : narrow24_bits[h_src_a]);
                            p1.pc           <= pc;
                            p1.rc           <= rc;
                            p1.fwd_a_wb     <= h_fwd_a;
                            p1.wr_en        <= h_u_wr;
                            p1.tag          <= h_free_tag;
                            p1.c1_seq       <= last_c1_seq + 8'd1;
                        end else if (pipe_do_cmp) begin
                            p1_valid    <= 1'b1;
                            p1          <= '0;
                            p1.is_cmp   <= 1'b1;
                            p1.is_mem   <= h_is_cmp_m32;
                            p1.mem32    <= head_mem;
                            p1.fwd_a_wb <= h_fwd_a;
                            p1.fwd_b_wb <= h_fwd_b;
                            p1.c1_seq   <= last_c1_seq + 8'd1;
                        end else if (pipe_do_fild) begin
                            p1_valid   <= 1'b1;
                            p1         <= '0;
                            p1.is_fild <= 1'b1;
                            p1.mem32   <= head_mem;
                            p1.pc      <= PC_EXT;
                            p1.rc      <= rc;
                            p1.wr_en   <= 1'b1;
                            p1.tag     <= h_free_tag;
                            p1.c1_seq  <= last_c1_seq + 8'd1;
                        end else if (sc_fast_accept) begin
                            p1_valid     <= 1'b1;
                            p1           <= '0;
                            p1.is_scalar <= 1'b1;
                            p1.op        <= 3'(sc_norm.op);
                            p1.pc        <= sc_norm.pc;
                            p1.rc        <= sc_norm.rc;
                            p1.narrow24       <= sc_n24;
                            p1.mul_needs_iter <= (3'(sc_norm.op) == XOP_MUL) && !sc_spec && !sc_n24;
                        end else begin
                            p1_valid <= 1'b0;
                        end
                    end
                end
            end
        end
    end

    // synthesis translate_off
    always_ff @(posedge clk) begin
        if (!(reset || f1) && p1_valid) begin
            if (p1_is_mul && !p2_d.special) begin
                if (p1.narrow24 !== ((p1_ua.significand[39:0] == 40'd0) && (p1_ub.significand[39:0] == 40'd0)))
                    $fatal(1, "fes_i486dx_x87: p1.narrow24 mismatch");
                if (p1.mul_needs_iter !== !p1.narrow24)
                    $fatal(1, "fes_i486dx_x87: p1.mul_needs_iter mismatch on mul");
            end else if (p1.mul_needs_iter) begin
                $fatal(1, "fes_i486dx_x87: p1.mul_needs_iter asserted on non-mul/special");
            end
        end
    end
    // synthesis translate_on
endmodule

// SPDX-License-Identifier: MIT
// Non-speculative x87 fast path. Stack names change at dispatch;
// arithmetic results use the physical destination captured before FXCH/pop.
// Only the head of the queue applies condition codes and sticky exceptions.
// With an exception unmasked, an operation that might raise it holds every
// younger instruction until it has retired.
package pcp5_fp_format_pkg;
    typedef enum logic [2:0] {REAL32, REAL64, REAL80, INT16, INT32, INT64} format_t;

    // The scalar sequencer has already decoded the instruction and its
    // segmented effective address. The x87 unit still owns operand transfers.
    // FLDENV, FNSTENV, FRSTOR and FNSAVE move the x87 state in one of four
    // layouts. The unit moves the 28 bytes of 32-bit protected code itself.
    // The sequencer runs the rest as steps, each one transfer the unit
    // already knows the width of, and names the step here:
    //   STEP_IMAGE    one register's ten bytes, by the opcodes of FLD and
    //                 FSTP m80real, whatever its tag, with nothing raised;
    //   STEP_FIELD16  one word of the 14-byte environment, by the opcodes of
    //                 FLDCW and FNSTCW, the field in the ModR/M r/m bits;
    //   STEP_FIELD32  one doubleword of the 28-byte environment of real and
    //                 virtual 8086 code.
    // An instruction that takes ST(1) as well as ST(0) is a step too: the
    // sequencer issues it as D9 C1, which names ST(1), and the step is the
    // engine's number for the instruction (fes_x87_trans_pkg TR_*), all of
    // which are 5 or more.
    typedef enum logic [3:0] {STEP_NONE, STEP_IMAGE, STEP_FIELD16, STEP_FIELD32,
                              STEP_YL2X = 4'd5, STEP_YL2XP1 = 4'd6, STEP_PATAN = 4'd7, STEP_PREM = 4'd8, STEP_PREM1 = 4'd9, STEP_SCALE = 4'd11} step_t;
    typedef struct packed {
        logic [7:0] opcode, modrm;
        logic [15:0] selector;
        logic [31:0] offset, ip;
        step_t step;
        // The layout of real and virtual 8086 code: the two pointers are
        // linear addresses, and the opcode shares a field with one of them.
        logic real_layout;
    } scalar_x87_t;

    function automatic format_t decode_format(input logic [7:0] op, rm_byte);
        if (rm_byte[7:6] == 3) return REAL32;
        case (op)
            8'hda: return INT32;
            8'hdc: return REAL64;
            8'hde: return INT16;
            8'hdb: begin
                if (rm_byte[5:3] == 0) return INT32;
                if (rm_byte[5:3] inside {3'd5,3'd7}) return REAL80;
            end
            8'hdd: if (rm_byte[5:3] inside {3'd0,3'd2,3'd3}) return REAL64;
            8'hdf: begin
                if (rm_byte[5:3] inside {3'd0,3'd2,3'd3}) return INT16;
                if (rm_byte[5:3] inside {3'd5,3'd7}) return INT64;
            end
            default: ;
        endcase
        return REAL32;
    endfunction
    // The sequencer's instructions have one format more: FBLD's packed
    // decimal, ten bytes as an extended real is. It is decoded here, for
    // the one path that runs it, and not in each of the predecoders.
    function automatic format_t sequenced_format(input logic [7:0] op, rm_byte);
        return op == 8'hdf && rm_byte[7:6] != 3 && (rm_byte[5:3] inside {3'd4,3'd6}) ? REAL80 : decode_format(op,rm_byte);
    endfunction

    // What an instruction that may wait in the issue queue needs of the
    // register stack and does to it when it raises nothing unmasked. A
    // load moves one or two dwords; a word operand does not queue, and
    // neither does a store to memory.
    // The stack fields follow the unit's own decode: supported exactly
    // when the needed registers are valid and the pushed one is free.
    typedef struct packed {
        logic eligible, load, two_words;
        logic need_st0, need_sti, need_free, sets_sti, push;
        logic [1:0] pops;
    } queue_class_t;

    function automatic queue_class_t queue_class(input logic [7:0] op, rm_byte);
        queue_class_t c;
        logic memory;
        logic [2:0] group;
        c = '0;
        memory = rm_byte[7:6] != 3;
        group = rm_byte[5:3];
        case (op)
            8'hd8, 8'hda, 8'hdc, 8'hde: begin
                if (memory) begin
                    c.eligible = op != 8'hde;
                    c.load = 1;
                    c.need_st0 = 1;
                    c.two_words = op == 8'hdc;
                    c.pops = {1'b0,group == 3};
                end else if (group inside {3'd2,3'd3}) begin
                    // A register compare reports an empty operand itself.
                    if (op == 8'hd8) begin
                        c.eligible = 1;
                        c.pops = {1'b0,group == 3};
                    end else if (op == 8'hde && rm_byte == 8'hd9) begin
                        c.eligible = 1;
                        c.pops = 2'd2;
                    end
                end else if (op == 8'hda) begin
                    if (rm_byte == 8'he9) begin
                        c.eligible = 1;
                        c.pops = 2'd2;
                    end
                end else begin
                    c.eligible = 1;
                    c.need_st0 = 1;
                    c.need_sti = 1;
                    c.pops = {1'b0,op == 8'hde};
                end
            end
            8'hd9: begin
                if (memory) begin
                    if (group == 0) begin
                        c.eligible = 1; c.load = 1; c.need_free = 1; c.push = 1;
                    end
                end else if (rm_byte[7:3] == 5'b11000) begin
                    c.eligible = 1; c.need_sti = 1; c.need_free = 1; c.push = 1;
                end else if (rm_byte[7:3] == 5'b11001) begin
                    c.eligible = 1; c.need_st0 = 1; c.need_sti = 1;
                end else if (rm_byte inside {8'he0,8'he1}) begin
                    c.eligible = 1; c.need_st0 = 1;
                end else if (rm_byte inside {8'he8,8'hee}) begin
                    c.eligible = 1; c.need_free = 1; c.push = 1;
                end
            end
            8'hdb: if (memory) begin
                if (group == 0) begin
                    c.eligible = 1; c.load = 1; c.need_free = 1; c.push = 1;
                end
            end
            8'hdd: begin
                if (memory) begin
                    if (group == 0) begin
                        c.eligible = 1; c.load = 1; c.two_words = 1; c.need_free = 1; c.push = 1;
                    end
                end else if (rm_byte[5:4] == 2'b01) begin
                    c.eligible = 1; c.sets_sti = 1; c.pops = {1'b0,rm_byte[3]};
                end else if (rm_byte[5:4] == 2'b10) begin
                    c.eligible = 1; c.pops = {1'b0,rm_byte[3]};
                end
            end
            8'hdf: if (memory) begin
                if (group == 5) begin
                    c.eligible = 1; c.load = 1; c.two_words = 1; c.need_free = 1; c.push = 1;
                end
            end
            default: ;
        endcase
        return c;
    endfunction
endpackage

// The shared rounding (fes_x87_round) in one stage: at this core's machine
// clock the denormalising shift, the increment and the packing fit in one
// clock, so a result returns two clocks sooner. Same inputs, same results.
module pcp5_fp_round (
    input logic clk, reset, in_valid,
    input fes_x87_pkg::raw_t raw,
    output logic out_valid,
    output fes_x87_pkg::result_t res,
    // The result was a value too small for a normal one before it was
    // rounded, exact or not: what an unmasked underflow is raised for.
    output logic res_tiny
);
    import fes_x87_pkg::*;
    raw_t denorm;
    logic [63:0] truncated, ulp, mantissa;
    logic guard_bit, tail, inexact, increment, tiny, precision_carry, discarded_raw, to_infinity;
    logic [64:0] rounded;
    logic signed [17:0] exponent;
    logic [5:0] flags;
    logic [79:0] packed_value;
    always_comb begin
        // x87 tests tininess after rounding to PC with an unbounded exponent.
        case (raw.pc)
            2'b00: begin
                discarded_raw = |raw.significand[42:0];
                precision_carry = &raw.significand[66:43] && (raw.rc != 0 || raw.significand[42]);
            end
            2'b10: begin
                discarded_raw = |raw.significand[13:0];
                precision_carry = &raw.significand[66:14] && (raw.rc != 0 || raw.significand[13]);
            end
            default: begin
                discarded_raw = |raw.significand[2:0];
                precision_carry = &raw.significand[66:3] && (raw.rc != 0 || raw.significand[2]);
            end
        endcase
        if (raw.rc != 0)
            precision_carry = precision_carry && discarded_raw &&
                ((raw.rc == 1 && raw.sign) || (raw.rc == 2 && !raw.sign));
        tiny = raw.exponent < 0 || (raw.exponent == 0 && !precision_carry);
        denorm = raw;
        if (raw.exponent < 1) begin
            denorm.significand = shr_sticky(raw.significand,18'(18'sd1-raw.exponent));
            denorm.exponent = 18'sd1;
        end
        case (denorm.pc)
            2'b00: begin
                truncated = denorm.significand[66:3] & 64'hffffff0000000000;
                ulp = 64'h0000010000000000;
                guard_bit = denorm.significand[42];
                tail = |denorm.significand[41:0];
            end
            2'b10: begin
                truncated = denorm.significand[66:3] & 64'hfffffffffffff800;
                ulp = 64'h0000000000000800;
                guard_bit = denorm.significand[13];
                tail = |denorm.significand[12:0];
            end
            default: begin // PC=01 is reserved; deterministically use PC64.
                truncated = denorm.significand[66:3];
                ulp = 64'd1;
                guard_bit = denorm.significand[2];
                tail = |denorm.significand[1:0];
            end
        endcase
        inexact = guard_bit | tail;
        case (denorm.rc)
            2'b00: increment = guard_bit && (tail || |(truncated & ulp));
            2'b01: increment = denorm.sign && inexact;
            2'b10: increment = !denorm.sign && inexact;
            default: increment = 0;
        endcase
        rounded = {1'b0,truncated} + (increment ? {1'b0,ulp} : 65'd0);
        mantissa = rounded[64] ? rounded[64:1] : rounded[63:0];
        exponent = denorm.exponent + (rounded[64] ? 18'sd1 : 18'sd0);
        flags = denorm.flags;
        flags[5] = flags[5] | inexact;
        // Masked underflow: tiny after PC rounding AND lost precision.
        if (tiny && inexact) flags[4] = 1;
        packed_value = {denorm.sign,exponent[14:0],mantissa};
        if (mantissa == 0 || (exponent == 1 && !mantissa[63])) packed_value[78:64] = 0;
        to_infinity = denorm.rc == 0 || (denorm.rc == 1 && denorm.sign) || (denorm.rc == 2 && !denorm.sign);
        if (exponent >= 18'sd32767) begin
            flags[3] = 1;
            flags[5] = 1;
            if (to_infinity) packed_value = {denorm.sign,15'h7fff,64'h8000000000000000};
            else begin
                case (denorm.pc)
                    2'b00: mantissa = 64'hffffff0000000000;
                    2'b10: mantissa = 64'hfffffffffffff800;
                    default: mantissa = 64'hffffffffffffffff;
                endcase
                packed_value = {denorm.sign,15'h7ffe,mantissa};
            end
        end
    end
    always_ff @(posedge clk) begin
        out_valid <= in_valid && !reset;
        res.slot <= denorm.slot;
        res.cc <= denorm.cc;
        res.value <= denorm.special ? denorm.value : packed_value;
        res.flags <= denorm.special ? denorm.flags : flags;
        res.incremented <= !denorm.special && (exponent >= 18'sd32767 ? to_infinity : increment);
        res_tiny <= !raw.special && tiny && (|raw.significand);
    end
endmodule

module pcp5_fp #(parameter bit PREDECODED_FORMAT = 0) (
    input logic clk, reset,
    input logic [7:0] opcode, modrm,
    input logic [7:0] format_opcode, format_modrm,
    input pcp5_fp_format_pkg::format_t predecoded_format,
    input logic predecoded_qword_store,
    input logic [31:0] mem_rdata,
    input logic [47:0] mem_upper,
    input logic [223:0] env_read,
    input logic [2:0] env_index,
    input logic [31:0] instruction_offset, data_offset,
    input logic [15:0] code_selector, data_selector,
    input logic issue, register_issue,
    // The scalar sequencer issues this instruction, behind an empty queue.
    input logic sequenced,
    // The step of a state transfer the sequencer is running, and its layout.
    input pcp5_fp_format_pkg::step_t step,
    input logic step_real,
    // An FXCH paired behind this issue: it exchanges ST(0) with
    // ST(exchange_index) of the stack this instruction leaves, unless this
    // instruction holds younger issue, when it is left to run on its own.
    input logic exchange,
    input logic [2:0] exchange_index,
    input logic [31:0] exchange_ip,
    output logic supported, ready, busy, error_pending, waits_for_error,
    output logic [3:0] mem_be,
    output logic [2:0] mem_extra_words,
    output logic mem_store, mem_env, mem_load_env,
    output logic [6:0] operand_span,
    output logic [31:0] mem_wdata,
    output logic [47:0] mem_upper_wdata,
    output logic [15:0] status, control_word,
    output logic [79:0] st0,
    output logic st0_valid,
    // The stack as the next issue finds it: its top, and which positions
    // hold a value. queue_open: nothing outstanding can change the stack or
    // the status word except an issue that does not hold younger ones.
    // issue_holds: this instruction, issuing now, does hold them, and its
    // effect on the stack is not yet known.
    output logic [2:0] stack_top,
    output logic [7:0] stack_valid,
    output logic queue_open, issue_holds
);
    import fes_x87_pkg::*;
    import fes_x87_trans_pkg::*;
    import pcp5_fp_format_pkg::*;
    typedef enum logic [4:0] {
        INVALID, LOAD, EXCHANGE, ARITH, STORE_INT, LOAD_CONTROL, STORE_CONTROL,
        INIT, CLEAR_FLAGS, WAIT_FP, STORE_STATUS, SIGN_CHANGE, STORE_REAL, STORE_REGISTER, ROUND_INTEGER, STORE_REAL80,
        LOAD_ENV, STORE_ENV, TRIG, STACK_CONTROL, EXAMINE, LEGACY,
        FIELD_LOAD, FIELD_STORE, IMAGE_LOAD, IMAGE_STORE
    } action_t;
    action_t action;
    op_t operation;
    logic [79:0] regs [8];
    logic [2:0] names [8];
    logic [7:0] valid, pending;
    logic [2:0] top, index, src0, srci, destination, push_reg;
    logic memory, pop, reverse_args, compare_op, compare_pop2, to_i, test_zero;
    format_t format;
    logic load_copy, load_one, load_zero, load_packed, store_packed;

    // The sequencer's steps of a state transfer. No instruction the pipes
    // issue is one.
    wire image_step = sequenced && step == STEP_IMAGE;
    wire field_step = sequenced && step[3:1] == 3'b001;
    // FPREM1, FPREM, FSCALE and FYL2X take ST(1) as well as ST(0). The
    // sequencer issues each as D9 C1 with the instruction in the step, so
    // that the register the ModR/M byte names, which the unit reads anyway,
    // is ST(1). The first three are exact and leave their result in ST(0).
    // FYL2X leaves its result in ST(1) and pops.
    wire pair_step = sequenced && step[3:2] != 0;
    wire exact_step = pair_step && step[3];
    wire pop_step = pair_step && !step[3];
    wire remainder_step = exact_step && !step[1];
    wire [7:0] pair_modrm = step == STEP_PREM1 ? 8'hf5 : step == STEP_PREM ? 8'hf8 :
                            step == STEP_SCALE ? 8'hfd : step == STEP_PATAN ? 8'hf3 :
                            step == STEP_YL2XP1 ? 8'hf9 : 8'hf1;
    wire field_dword = step[0];
    wire [2:0] field = modrm[2:0];

    assign memory = modrm[7:6] != 3;
    assign index = top + modrm[2:0];
    assign src0 = names[top];
    assign srci = names[index];
    assign push_reg = names[top - 3'd1];
    assign destination = to_i ? srci : src0;

    assign format = PREDECODED_FORMAT ? predecoded_format : sequenced_format(format_opcode,format_modrm);
    assign stack_top = top;
    for (genvar position=0; position<8; position++) begin : stack_position
        assign stack_valid[position] = valid[names[position]];
    end

    always_comb begin
        action = INVALID;
        operation = OP_ADD;
        pop = 0;
        reverse_args = 0;
        compare_op = 0;
        compare_pop2 = 0;
        to_i = 0;
        test_zero = 0;
        load_copy = 0;
        load_one = 0;
        load_zero = 0;
        load_packed = 0;
        store_packed = 0;
        case (opcode)
            8'h9b: action = WAIT_FP;
            8'hd8, 8'hda, 8'hdc, 8'hde: begin
                if (memory || opcode != 8'hda) begin
                    action = ARITH;
                    to_i = !memory && opcode != 8'hd8;
                    pop = !memory && opcode == 8'hde;
                    case (modrm[5:3])
                        0: operation = OP_ADD;
                        1: operation = OP_MUL;
                        2, 3: begin
                            compare_op = 1;
                            to_i = 0;
                            operation = OP_CMP;
                            // DC D0+i and DC D8+i compare as D8 does, and
                            // DE D0+i compares and pops.
                            pop = modrm[5:3] == 3 || (!memory && opcode == 8'hde);
                            compare_pop2 = opcode == 8'hde && modrm == 8'hd9;
                            if (!memory && opcode == 8'hde && modrm[5:3] == 3 && !compare_pop2) action = INVALID;
                        end
                        4, 5: begin
                            operation = OP_SUB;
                            reverse_args = modrm[3] ^ to_i;
                        end
                        6, 7: begin
                            operation = OP_DIV;
                            reverse_args = modrm[3] ^ to_i;
                        end
                    endcase
                end else if (modrm == 8'he9) begin // FUCOMPP ST(0), ST(1)
                    action = ARITH;
                    operation = OP_UCMP;
                    compare_op = 1;
                    pop = 1;
                    compare_pop2 = 1;
                end
            end
            8'hd9: begin
                if (memory) begin
                    case (modrm[5:3])
                        0: action = LOAD;
                        2, 3: begin action = STORE_REAL; pop = modrm[3]; end
                        4: action = LOAD_ENV;
                        5: action = field_step ? FIELD_LOAD : LOAD_CONTROL;
                        6: action = STORE_ENV;
                        7: action = field_step ? FIELD_STORE : STORE_CONTROL;
                        default: ;
                    endcase
                end else if (modrm[7:3] == 5'b11000) begin
                    action = LOAD;
                    load_copy = 1;
                end else if (modrm[7:3] == 5'b11001) begin
                    action = EXCHANGE;
                end else if (modrm[7:3] == 5'b11011) begin
                    // FSTP ST(i) that reports no empty ST(0).
                    action = STORE_REGISTER;
                    pop = 1;
                end else begin
                    case (modrm)
                        8'hd0, 8'hf6, 8'hf7: action = STACK_CONTROL; // FNOP, FDECSTP, FINCSTP
                        8'he0, 8'he1: action = SIGN_CHANGE;
                        8'he4: begin // FTST
                            action = ARITH;
                            operation = OP_CMP;
                            compare_op = 1;
                            test_zero = 1;
                        end
                        8'he5: action = EXAMINE; // FXAM
                        8'he8: begin action = LOAD; load_one = 1; end
                        // FLDL2T, FLDL2E, FLDPI, FLDLG2 and FLDLN2, for the sequencer.
                        8'he9, 8'hea, 8'heb, 8'hec, 8'hed: if (sequenced) begin action = LOAD; load_one = 1; end
                        8'hee: begin action = LOAD; load_zero = 1; end
                        8'hfa: begin action = ARITH; operation = OP_SQRT; end
                        8'hf2,8'hfb,8'hfe,8'hff: action = TRIG;
                        8'hf0, 8'hf4: if (sequenced) action = TRIG; // F2XM1 and FXTRACT
                        8'hfc: action = ROUND_INTEGER;
                        default: ;
                    endcase
                end
            end
            8'hdb: begin
                if (!memory && modrm == 8'he3) action = INIT;
                if (!memory && modrm == 8'he2) action = CLEAR_FLAGS;
                // FENI, FDISI and FSETPM do nothing after the 287.
                if (!memory && (modrm inside {8'he0,8'he1,8'he4})) action = LEGACY;
                if (memory && (modrm[5:3] inside {3'd0,3'd5})) action = LOAD;
                if (memory && modrm[5:3] == 7) begin action = STORE_REAL80; pop = 1; end
                if (memory && (modrm[5:3] == 2 || modrm[5:3] == 3)) begin
                    action = STORE_INT;
                    pop = modrm[3];
                end
                if (image_step) begin
                    action = modrm[4] ? IMAGE_STORE : IMAGE_LOAD;
                    pop = 0;
                end
            end
            8'hdd: begin
                if (memory && modrm[5:3] == 0) action = LOAD;
                if (memory && (modrm[5:3] inside {3'd2,3'd3})) begin
                    action = STORE_REAL;
                    pop = modrm[3];
                end
                if (memory && modrm[5:3] == 7) action = STORE_STATUS;
                if (!memory && modrm[5:3] == 0) action = STACK_CONTROL; // FFREE ST(i)
                if (!memory && modrm[5:3] == 1) action = EXCHANGE;
                if (!memory && modrm[5:4] == 2'b01) begin // FST/FSTP ST(i)
                    action = STORE_REGISTER;
                    pop = modrm[3];
                end
                if (!memory && modrm[5:4] == 2'b10) begin // FUCOM / FUCOMP ST(i)
                    action = ARITH;
                    operation = OP_UCMP;
                    compare_op = 1;
                    pop = modrm[3];
                end
            end
            8'hdf: begin
                if (modrm == 8'he0) action = STORE_STATUS; // FNSTSW AX
                if (memory && (modrm[5:3] inside {3'd0,3'd5})) action = LOAD;
                // FBLD, for the sequencer: a load of the ten bytes as they
                // are, which the engine then turns into their value.
                if (memory && modrm[5:3] == 4 && sequenced) begin action = LOAD; load_packed = 1; end
                // FBSTP, for the sequencer: a store of ST(0) as an integer,
                // of eighteen decimal digits and a sign in ten bytes.
                if (memory && modrm[5:3] == 6 && sequenced) begin action = STORE_INT; pop = 1; store_packed = 1; end
                if (memory && modrm[5:3] == 7) begin action = STORE_INT; pop = 1; end
                if (memory && (modrm[5:3] inside {3'd2,3'd3})) begin action = STORE_INT; pop = modrm[3]; end
                // FFREE ST(i) and a pop, FXCH, and FSTP ST(i) twice.
                if (!memory && modrm[5:3] == 0) begin action = STACK_CONTROL; pop = 1; end
                if (!memory && modrm[5:3] == 1) action = EXCHANGE;
                if (!memory && modrm[5:4] == 2'b01) begin action = STORE_REGISTER; pop = 1; end
            end
            default: ;
        endcase
        if (pair_step) action = TRIG;
    end

    // Widen real/integer operands exactly. A raw extended-real load
    // preserves its complete 80-bit encoding, including special values.
    wire [63:0] raw64 = {mem_upper[31:0],mem_rdata};
    wire integer_format = format inside {INT16,INT32,INT64};
    wire sign_real = format == REAL64 ? raw64[63] : mem_rdata[31];
    wire [10:0] exponent_real = format == REAL64 ? raw64[62:52] : {3'd0,mem_rdata[30:23]};
    wire special_real = format == REAL64 ? &raw64[62:52] : &mem_rdata[30:23];
    wire [62:0] fraction_real = format == REAL64 ? {raw64[51:0],11'd0} :
                                                    {mem_rdata[22:0],40'd0};
    wire [63:0] integer_value = format == INT64 ? raw64 :
                                format == INT16 ? {{48{mem_rdata[15]}},mem_rdata[15:0]} :
                                                  {{32{mem_rdata[31]}},mem_rdata};
    // Narrow integers use the low bits of the same modular negation.
    wire [63:0] negated_raw64;
`ifdef PCP5_HIGH_CLOCK
    // Two's-complement negation flips each bit above the lowest set bit.
    // Reduce whole lower bytes in parallel with the local bit prefix.
    wire [7:0] byte_nonzero;
    for (genvar n=0; n<8; n++) begin : negate_byte
        assign byte_nonzero[n] = |raw64[8*n+:8];
        wire lower_bytes_nonzero;
        if (n == 0) begin : first_byte
            assign lower_bytes_nonzero = 0;
        end else begin : upper_byte
            assign lower_bytes_nonzero = |byte_nonzero[n-1:0];
        end
        for (genvar b=0; b<8; b++) begin : negate_bit
            wire lower_bits_nonzero;
            if (b == 0) begin : first_bit
                assign lower_bits_nonzero = 0;
            end else begin : upper_bit
                assign lower_bits_nonzero = |raw64[8*n+:b];
            end
            assign negated_raw64[8*n+b] = raw64[8*n+b] ^ (lower_bytes_nonzero || lower_bits_nonzero);
        end
    end
`else
    assign negated_raw64 = -raw64;
`endif
    logic [63:0] load_magnitude;
    always_comb begin
        case (format)
            INT16: load_magnitude = {48'd0,mem_rdata[15] ? negated_raw64[15:0] : mem_rdata[15:0]};
            INT32: load_magnitude = {32'd0,mem_rdata[31] ? negated_raw64[31:0] : mem_rdata};
            INT64: load_magnitude = raw64[63] ? negated_raw64 : raw64;
            default: load_magnitude = {1'b0,fraction_real};
        endcase
    end
`ifdef PCP5_HIGH_CLOCK
    function automatic logic [2:0] load_byte_lzc(input logic [7:0] b);
        casez (b)
            8'b1???????: load_byte_lzc = 3'd0;
            8'b01??????: load_byte_lzc = 3'd1;
            8'b001?????: load_byte_lzc = 3'd2;
            8'b0001????: load_byte_lzc = 3'd3;
            8'b00001???: load_byte_lzc = 3'd4;
            8'b000001??: load_byte_lzc = 3'd5;
            8'b0000001?: load_byte_lzc = 3'd6;
            8'b00000001: load_byte_lzc = 3'd7;
            default: load_byte_lzc = 3'd0;
        endcase
    endfunction
    // Count within each byte in parallel, then use only the highest nonzero
    // byte's count. No byte selected leaves a zero magnitude unshifted.
    wire [5:0] load_shift;
    wire [7:0] load_byte_nonzero, load_byte_first;
    wire [5:0] load_shift_piece [8];
    for (genvar n=0; n<8; n++) begin : load_shift_byte
        wire [7:0] chunk = load_magnitude[8*n+:8];
        assign load_byte_nonzero[n] = |chunk;
        assign load_byte_first[n] = load_byte_nonzero[n] && !(|(load_byte_nonzero & (8'hfe << n)));
        localparam [2:0] coarse_shift = 3'(7-n);
        assign load_shift_piece[n] = {6{load_byte_first[n]}} & {coarse_shift,load_byte_lzc(chunk)};
    end
    for (genvar b=0; b<6; b++) begin : load_shift_bit
        wire [7:0] terms;
        for (genvar n=0; n<8; n++) begin : load_shift_term
            assign terms[n] = load_shift_piece[n][b];
        end
        assign load_shift[b] = |terms;
    end
`else
    wire [5:0] load_shift = normalization_shift(load_magnitude);
`endif
    wire [63:0] normalized_magnitude = load_magnitude << load_shift;
    wire [14:0] real_bias = format == REAL64 ? 15'd15360 : 15'd16256;
    logic [79:0] memory_value;
    logic [5:0] operand_flags;
    always_comb begin
        memory_value = '0;
        operand_flags = '0;
        if (integer_format) begin
            if (integer_value != 0)
                memory_value = {integer_value[63],15'd16446 - 15'(load_shift),normalized_magnitude};
        end else if (format == REAL80) begin
            memory_value = {mem_upper,mem_rdata};
        end else if (exponent_real == 0) begin
            memory_value[79] = sign_real;
            if (fraction_real != 0) begin
                memory_value[78:64] = real_bias + 15'd1 - 15'(load_shift);
                memory_value[63:0] = normalized_magnitude;
                operand_flags[1] = 1;
            end
        end else if (special_real) begin
            memory_value = {sign_real,15'h7fff,1'b1,fraction_real};
            if (fraction_real != 0 && !fraction_real[62]) begin
                operand_flags[0] = 1;
                if (action == LOAD) memory_value[62] = 1;
            end
        end else begin
            memory_value = {sign_real,real_bias + 15'(exponent_real),1'b1,fraction_real};
        end
    end

    // Eight outstanding operations. Fast completions may pass an older
    // divide; only the associated physical value bypasses retirement order.
    logic [2:0] head, tail, result_dest [8];
    logic [3:0] count;
    logic [7:0] done, writes_value, writes_cc;
    logic [5:0] incoming_flags [8];
    logic [6:0] flags [8], sticky;  // SF and the six exception bits
    logic [2:0] cc [8], condition_codes;
    logic [7:0] increments, writes_c1, clears_c1;
    logic c1, raw_valid, result_valid, arith_ready, retire;
    logic deferred_pop, deferred_pop_two;
    logic exception_hold;
    logic [2:0] hold_slot;
    logic trig_active, trig_push, trig_cosine, trig_done, trig_req, trig_zero, trig_sign;
    logic trig_denormal, trig_exact_run, trig_remainder, trig_partial, trig_pop, trig_packed;
    logic [2:0] trig_quotient;
    logic [2:0] trig_slot, trig_backend_op;
    logic [66:0] trig_significand;
    logic signed [17:0] trig_exponent;
    logic [79:0] trig_left, trig_right, trig_second;
    raw_t raw, round_input;
    result_t result;
    wire [2:0] result_slot = result.slot[2:0];
    wire [2:0] returned = result_dest[result_slot];
    wire [5:0] unmasked = ~control_word[5:0];
    // Quake's DOS runtime unmasks invalid operations and divide by zero.
    // These exceptions suppress the result and any associated stack pop, so
    // nothing younger may issue until the raising operation has retired.
    // So does an unmasked denormal operand. The three are found before the
    // result is; unmasked precision is found with it, and the result is
    // written and the stack popped as if it were masked.
    wire serial = |unmasked;
    // The pipes run x87 instructions with the invalid operation and the
    // zero divide unmasked, and with no other. Under any other open mask
    // the sequencer issues every one, each alone in the queue.
    wire masks_supported = (unmasked & 6'b111010) == 0;
    assign queue_open = masks_supported && !pending_error && !trig_active && !exception_hold;
    wire [5:0] result_flags = result.flags | incoming_flags[result_slot];
    wire result_unmasked = |(result_flags & unmasked & 6'b000111);
    wire returning_value = result_valid && !trig_active && writes_value[result_slot];
    wire commit_forward = returning_value && !result_unmasked;
`ifdef PCP5_HIGH_CLOCK
    // Only an operation holding younger issue can return an unmasked
    // exception, and nothing dispatches behind it. Keep result flags out of
    // the operand bypass while preserving exception-aware commit.
    wire dispatch_forward = returning_value && !exception_hold;
`else
    wire dispatch_forward = commit_forward;
`endif

    function automatic logic available(input logic [2:0] tag);
        return !pending[tag] || (dispatch_forward && returned == tag);
    endfunction
    function automatic logic [79:0] read_reg(input logic [2:0] tag);
        return dispatch_forward && returned == tag ? result.value : regs[tag];
    endfunction

    logic [79:0] arg0, argi;
    assign arg0 = read_reg(src0);
    assign argi = memory ? memory_value : test_zero ? 80'd0 : read_reg(srci);
    // The sequencer issues each step that takes ST(1) as D9 C1, so what the
    // steps decide at dispatch reads ST(1) by the stack alone: it waits
    // neither for the ModR/M byte nor for a memory operand's conversion.
    wire [2:0] pair_srci = names[top + 3'd1];
    // Those checks ask only ST(1)'s sign and whether it is a zero, a normal
    // number or an infinity. Each register's answers are chosen by the
    // stack, or the returning result's, instead of ST(1) read whole.
    typedef struct packed {logic sign, zero, normal, denormal, inf;} operand_class_t;
    function automatic operand_class_t operand_class(input logic [79:0] value);
        return '{sign: value[79], zero: is_zero(value), normal: is_normal(value), denormal: is_denormal(value),
                 inf: is_inf(value)};
    endfunction
    operand_class_t register_class [8];
    always_comb for (int i=0; i<8; i++) register_class[i] = operand_class(regs[i]);
    wire operand_class_t pair_second = dispatch_forward && returned == pair_srci ? operand_class(result.value) :
                                       register_class[pair_srci];
`ifndef SYNTHESIS
    always_comb assert (pair_second == operand_class(read_reg(pair_srci)));
`endif
    // ST(i) is the left operand where exactly one of the destination and
    // the reversal names it, so each request input chooses from three
    // values by one select worked out apart from them.
    wire swap_args = reverse_args ^ to_i;
    assign busy = count != 0;
    assign retire = busy && done[head];
    wire pending_error = |(sticky[5:0] & unmasked);
    assign error_pending = pending_error;
    // FNSTSW reads the status word its one outstanding operation leaves, on
    // the clock that operation retires or its result returns, when it
    // raises nothing unmasked.
    wire retiring_last = count == 4'd1 && retire && !(|(flags[head][5:0] & unmasked));
    wire returning_last = count == 4'd1 && result_valid && !trig_active && !done[head] &&
                          !result_unmasked && !deferred_pop;
    wire status_settled = !busy || retiring_last || returning_last;
    wire [6:0] sticky_now = retiring_last ? sticky | flags[head] :
                            returning_last ? sticky | {1'b0,result_flags} : sticky;
    wire [2:0] cc_now = !writes_cc[head] ? condition_codes :
                        retiring_last ? cc[head] : returning_last ? result.cc : condition_codes;
    wire c1_now = !writes_c1[head] ? c1 :
                  retiring_last ? increments[head] : returning_last ? result.incremented && !clears_c1[head] : c1;
    assign status = {pending_error,cc_now[2],top,cc_now[1],c1_now,cc_now[0],pending_error,sticky_now};
    wire st0_forward = commit_forward && returned == src0;
    assign st0 = st0_forward ? result.value : regs[src0];
    assign st0_valid = valid[src0] && (!pending[src0] || st0_forward);

    // FXTRACT runs on the same engine and is exact: ST(0) takes the
    // exponent and the significand is pushed, as FSINCOS pushes its cosine.
    // So are FPREM1, FPREM and FSCALE.
    wire trig_exact = exact_step || modrm == 8'hf4;
    wire trig_wants_push = modrm inside {8'hf2,8'hfb,8'hf4};
    // FPTAN, FSINCOS, FSIN and FCOS, alone of the forms on the engine, leave
    // an operand of 2^63 or more as it is and say so in C2, which they
    // clear otherwise. Theirs are the ModR/M bytes with this bit set.
    wire trig_circular = !pair_step && modrm[1];
    wire trig_range = trig_circular && arg0[78:64] >= 15'd16446 && arg0[78:64] != 15'h7fff;
    // An empty ST(0) is a stack underflow, and a second result with no
    // free register to take it a stack overflow. Masked, and from the
    // sequencer, either leaves the indefinite in every result.
    wire trig_underflow = action == TRIG && (!valid[src0] || (pair_step && !valid[pair_srci]));
    wire trig_overflow = action == TRIG && valid[src0] && trig_wants_push && valid[push_reg] && !trig_range;
    // The logarithm of a negative value is an invalid operation, which
    // masked leaves the indefinite as a stack fault does. So is a zero by
    // the logarithm of a zero. A negative zero has the logarithm a zero has.
    wire trig_invalid = sequenced && !trig_underflow &&
                        (step == STEP_YL2X ? (is_zero(arg0) ? pair_second.zero :
                                              arg0[79] && (is_normal(arg0) || is_denormal(arg0))) :
                         (unary_invalid || exact_invalid) && !trig_overflow);
    wire trig_fault = trig_underflow || trig_overflow || trig_invalid;
    // What a zero in ST(0) or ST(1) makes of the three forms that pop needs
    // no engine. It is a zero: of FYL2X where ST(1) is one and ST(0) is
    // above zero, of FYL2XP1 where either is one and ST(0) is above -1, and
    // of FPATAN where ST(1) is one and ST(0) is not negative. Or it is
    // FPATAN's angle of an axis: pi where ST(1) is a zero and ST(0) is
    // negative, and half of pi where ST(0) alone is a zero, rounded as the
    // control word says and inexact.
    wire pair_second_finite = valid[pair_srci] && (pair_second.normal || pair_second.denormal);
    wire pair_second_zero = valid[pair_srci] && pair_second.zero;
    wire first_finite = valid[src0] && (is_normal(arg0) || is_denormal(arg0));
    wire below_one = arg0[78:64] < 15'h3fff;
    wire axis_answer = pop_step && step == STEP_PATAN &&
                       ((pair_second_zero && arg0[79] && (first_zero || first_finite)) || (first_zero && pair_second_finite));
    wire zero_answer = pop_step && !axis_answer &&
                       (step == STEP_YL2X ? pair_second_zero && first_finite && !arg0[79] :
                        step == STEP_YL2XP1 ? (first_zero && (pair_second_zero || pair_second_finite)) ||
                                              (pair_second_zero && first_finite) :
                                              pair_second_zero && (first_zero || first_finite));
    // The logarithm of a zero divides by zero: masked, an infinity of the
    // sign ST(1) does not have.
    wire log_zero = pop_step && step == STEP_YL2X && first_zero && pair_second_finite;
    // FYL2XP1 of an ST(0) of -1 or below is undefined on a Pentium. The
    // oracle leaves ST(0) itself as the result, inexact, and so does this.
    wire below_range = pop_step && step == STEP_YL2XP1 && first_finite && arg0[79] && !below_one && pair_second_finite;
    wire trig_answer = zero_answer || axis_answer || log_zero || below_range;
    // What the forms that do not pop make of an operand that is no finite
    // number needs no engine either.
    // The forms of ST(0) alone give a NaN back quieted, where FPTAN,
    // FSINCOS and FXTRACT push it as well, and a signalling one is an
    // invalid operation. An infinity is one for all but two: F2XM1 leaves
    // the positive one and makes -1 of the negative, and FXTRACT pushes it
    // above an exponent of positive infinity. A value with no integer bit
    // is one for all. FXTRACT pushes a zero above an exponent of negative
    // infinity, which divides by zero.
    wire unary = action == TRIG && !pair_step && valid[src0];
    wire extract = modrm == 8'hf4;
    wire unary_nan = unary && is_nan(arg0);
    wire unary_invalid = unary && (is_unsupported(arg0) || (is_inf(arg0) && !extract && modrm != 8'hf0));
    wire extract_zero = unary && extract && is_zero(arg0);
    wire extract_inf = unary && extract && is_inf(arg0);
    wire power_inf = unary && modrm == 8'hf0 && is_inf(arg0);
    // FPREM and FPREM1 of an infinity, or by a zero, are invalid; of a zero,
    // or of a number by an infinity, they leave ST(0) and a quotient of
    // zero. FSCALE leaves a zero or an infinity in ST(0) whatever number
    // ST(1) is, and any number where ST(1) is a zero; by positive infinity
    // a number becomes an infinity and by negative infinity a zero, of its
    // sign, an infinity stays by the positive and a zero by the negative,
    // and the other two are invalid.
    wire first_inf = valid[src0] && is_inf(arg0);
    wire second_inf = valid[pair_srci] && pair_second.inf;
    wire scale_step = exact_step && step[1];
    wire exact_invalid = exact_step &&
                         (remainder_step ? (first_inf && (pair_second_finite || pair_second_zero || second_inf)) ||
                                           (pair_second_zero && (first_finite || first_zero)) :
                          second_inf && (pair_second.sign ? first_inf : first_zero));
    wire exact_same = exact_step &&
                      (remainder_step ? (first_zero && (pair_second_finite || second_inf)) || (first_finite && second_inf) :
                       ((first_inf || first_zero) && (pair_second_finite || pair_second_zero)) || (first_finite && pair_second_zero) ||
                       (second_inf && (pair_second.sign ? first_zero : first_inf)));
    wire scale_limit = scale_step && first_finite && second_inf;
    wire special_write = unary_nan || extract_zero || extract_inf || scale_limit || (power_inf && arg0[79]);
    wire special_operand = special_write || power_inf || exact_same || unary_invalid || exact_invalid;
    wire [79:0] quieted = {arg0[79:63],1'b1,arg0[61:0]};
    wire [79:0] special_value = unary_nan ? quieted :
                                extract ? {extract_zero,15'h7fff,64'h8000000000000000} :
                                scale_limit ? {arg0[79],pair_second.sign ? 79'd0 : {15'h7fff,64'h8000000000000000}} :
                                80'hbfff8000000000000000;
    wire answer_sign = pair_second.sign ^ (step == STEP_YL2X ? below_one : step == STEP_YL2XP1 && arg0[79]);
    wire axis_up = control_word[11:10] == 0 || control_word[11:10] == (pair_second.sign ? 2'd1 : 2'd2);
    wire [79:0] answer_value = log_zero ? {!pair_second.sign,15'h7fff,64'h8000000000000000} :
                               {answer_sign,zero_answer ? 79'd0 :
                                {pair_second_zero ? 15'h4000 : 15'h3fff,56'hc90fdaa22168c2,axis_up ? 8'h35 : 8'h34}};
    // A denormal operand, ST(0) or the ST(1) of a form that takes it, ends the
    // instruction before any result write when unmasked (after IE and ZE), and
    // sets DE when masked.
    wire trig_denormal_operand = is_denormal(arg0) || (pair_step && valid[pair_srci] && pair_second.denormal);
    wire trig_denormal_active = action == TRIG && valid[src0] && trig_denormal_operand && !trig_fault && !log_zero;
    wire trig_denormal_trap = trig_denormal_active && unmasked[1];
    wire trig_calculate = action == TRIG && !is_zero(arg0) && !trig_range && !trig_fault && !trig_answer &&
                          !trig_denormal_trap && !special_operand;
    // FBLD pushes its packed decimal as a load does, and the engine sums
    // the eighteen digits of what is then ST(0) into the same register. The
    // sum is exact, a zero where every digit is, and the sign is the
    // operand's. The engine starts a clock after the push, and so reads
    // the digits where it reads x: in ST(0).
    wire packed_start = action == LOAD && load_packed && !load_fault;
    logic packed_go;
    wire trig_issue = issue && trig_calculate;
    wire [3:0] issue_instruction = pair_step ? step :
                                   modrm == 8'hf2 ? TR_FPTAN : modrm == 8'hfb ? TR_FSINCOS :
                                   modrm == 8'hfe ? TR_FSIN : modrm == 8'hf4 ? TR_FXTRACT :
                                   modrm == 8'hf0 ? TR_F2XM1 : TR_FCOS;
    // The microsequencer samples only the instruction on start. Its first
    // operand read is in S_INIT, after this snapshot, and x87 issue stays
    // busy until the microsequence and its final rounding complete.
    // A denormal x is normalized here first, a byte a clock while its top
    // byte is zero and then a bit a clock, and the start waits for it. A
    // normal x of a one-operand form, and FBLD's digits, start on the clock
    // of issue.
    //
    // y, ST(1) of a form that takes it, is held here for the whole run and
    // normalized the same way: the engine reads y on every step, and a
    // denormal must reach it with the exponent it really has and its
    // integer bit set. argi names ST(1) from the clock after issue, when the
    // sequencer's wait, with the same ModR/M byte, is in decode; y is taken
    // then, and the start waits a clock more for it.
    logic [79:0] trig_operand, trig_y;
    logic [5:0] trig_shift;
    // y's exponent field less 16384, less the normalising shift. Every bit is
    // loaded from the operand ({~e[14], e[13:0]}, sign-extended, is e - 16384),
    // never a constant, so trig_y_load is only ever an enable: a load of a
    // constant becomes a synchronous clear on the enable's net (LNT-30010).
    logic signed [17:0] trig_y_field;
    logic trig_normalizing, trig_y_pair, trig_y_load;
    logic [3:0] trig_held_instruction;
    wire trig_y_ready = !trig_y_pair || (!trig_y_load && (trig_y[63] || trig_y[63:0] == 0));
    wire trig_start = (trig_issue && arg0[63] && !pair_step) || packed_go ||
                      (trig_normalizing && trig_operand[63] && trig_y_ready);
    wire [3:0] trig_instruction = packed_go ? TR_FBLD : trig_normalizing ? trig_held_instruction : issue_instruction;
    always_ff @(posedge clk) begin
        if (trig_issue || packed_go) begin
            trig_operand <= arg0;
            trig_shift <= 0;
            trig_held_instruction <= issue_instruction;
        end else if (trig_normalizing && !trig_operand[63]) begin
            if (trig_operand[63:56] == 0) begin
                trig_operand[63:0] <= {trig_operand[55:0],8'd0};
                trig_shift <= trig_shift + 6'd8;
            end else begin
                trig_operand[63:0] <= {trig_operand[62:0],1'b0};
                trig_shift <= trig_shift + 6'd1;
            end
        end
        trig_normalizing <= !reset && (trig_issue ? !arg0[63] || pair_step : trig_normalizing && !trig_start);
        trig_y_load <= !reset && trig_issue && pair_step;
        if (trig_issue || packed_go) trig_y_pair <= trig_issue && pair_step;
        if (trig_y_load) begin
            trig_y <= argi;
            trig_y_field <= $signed({{4{!argi[78]}},argi[77:64]});
        end else if (trig_normalizing && trig_y_pair && !trig_y[63] && trig_y[63:0] != 0) begin
            if (trig_y[63:56] == 0) begin
                trig_y[63:0] <= {trig_y[55:0],8'd0};
                trig_y_field <= trig_y_field - 18'sd8;
            end else begin
                trig_y[63:0] <= {trig_y[62:0],1'b0};
                trig_y_field <= trig_y_field - 18'sd1;
            end
        end
    end
`ifndef SYNTHESIS
    always_comb assert (!trig_y_load || argi == read_reg(pair_srci));
`endif
    wire signed [17:0] trig_y_exp = trig_y_field + $signed({17'd0,trig_y[78:64] == 0}) + 18'sd1;
    wire signed [17:0] trig_input_exp = (trig_operand[78:64] == 0 ? 18'sd1 : $signed({3'd0,trig_operand[78:64]}))
                                        - 18'sd16383 - $signed({12'd0,trig_shift});
    localparam logic [79:0] ONE = 80'h3fff8000000000000000;

    // Transcendentals borrow the integer-significand arithmetic backend.
    // Their internal operations are private to the microsequence.
    fes_x87_trans trig (
        .clk,.reset,.cancel(1'b0),.start(trig_start),.instruction(trig_instruction),.rc(control_word[11:10]),
        .xs(trig_operand[79]),.xe(trig_input_exp),.xm(trig_operand[63:0]),
        // y is ST(1), held and normalized above, for the forms that take
        // it. No other form's microprogram reads y.
        .ys(trig_y[79]),.ye(trig_y_exp),.ym(trig_y[63:0]),.bcd(trig_operand[71:0]),
        .req_valid(trig_req),.req_ready(arith_ready),.req_op(trig_backend_op),.req_a(trig_left),.req_b(trig_right),
        .raw_valid(raw_valid && trig_active),.raw,.busy(),.done(trig_done),.fin_zero(trig_zero),.fin_sign(trig_sign),
        .fin_exp(trig_exponent),.fin_sig(trig_significand),.second_mode(),.second(trig_second),
        .prem_q(trig_quotient),.prem_part(trig_partial),.rnd_pe(),.rnd_c1()
    );
    // With the overflow or the underflow unmasked, a result that raises it
    // goes to its register with its exponent 24576 less or more, rounded as
    // if the exponent had no bound, and the instruction completes. Nothing
    // tells that before the result is rounded. So under either mask, where
    // the sequencer issues each instruction alone, a result is rounded
    // twice: the first rounding is not returned and only says which way the
    // exponent goes, and the second rounds what the first was given, with
    // the exponent moved, on the port a transcendental's result takes.
    // With both masked none of this runs.
    wire wrap_mode = unmasked[3] || unmasked[4];
    logic wrap_seen, wrap_go, round_slow, result_tiny, round_valid;
    logic held_sign;
    logic signed [17:0] held_exponent;
    logic [66:0] held_significand;
    logic [5:0] held_flags;
    logic [3:0] held_slot;
    wire round_fire = trig_active ? trig_done : raw_valid;
    wire round_first = round_fire && wrap_mode && !round_input.special;
    wire wrap_over = result.flags[3] && unmasked[3] && !result_unmasked;
    wire wrap_under = result_tiny && unmasked[4] && !result_unmasked;
    always_ff @(posedge clk) begin
        wrap_seen <= round_first && !reset;
        wrap_go <= wrap_seen && !reset;
        result_valid <= (wrap_go || (round_fire && !round_first)) && !reset;
        if (round_first) begin
            held_sign <= round_input.sign;
            held_exponent <= round_input.exponent;
            held_significand <= round_input.significand;
            held_flags <= round_input.flags;
            held_slot <= round_input.slot;
        end
        if (wrap_seen) begin
            if (wrap_over) begin held_exponent <= held_exponent - 18'sd24576; held_flags[3] <= 1; end
            else if (wrap_under) begin held_exponent <= held_exponent + 18'sd24576; held_flags[4] <= 1; end
        end
    end
    always_comb begin
        round_input = raw;
        if (round_slow) begin
            round_input = '0;
            round_input.slot = {1'b0,trig_slot};
            round_input.pc = 2'b11;
            round_input.rc = control_word[11:10];
            round_input.sign = trig_packed ? trig_operand[79] : trig_sign;
            round_input.exponent = trig_exponent;
            round_input.significand = trig_significand;
            round_input.special = trig_zero;
            round_input.value = {round_input.sign,79'd0};
            // A transcendental is inexact by definition; an exact form's
            // flags are its last rounding's, and so are those of the zero
            // that is the logarithm of one.
            round_input.flags = {!trig_exact_run && !(trig_pop && trig_zero),3'd0,trig_denormal,1'b0};
            if (wrap_go) begin
                round_input.slot = held_slot;
                if (!trig_active) round_input.pc = control_word[9:8];
                round_input.sign = held_sign;
                round_input.exponent = held_exponent;
                round_input.significand = held_significand;
                round_input.special = 0;
                round_input.flags = held_flags;
            end
        end
    end

    wire trig_tiny = !trig_exact_run && !trig_zero && result.value[78:64] == 0;

    logic [31:0] last_ip, last_data;
    logic [15:0] last_cs, last_ds;
    logic [10:0] last_opcode;
    // Tag each physical register by its class, then order the 2-bit tags by
    // stack name, so the tag word selects tags rather than whole 80-bit
    // registers.
    logic [1:0] physical_tag [8];
    logic [15:0] tag_word;
    always_comb begin
        for (int i=0; i<8; i++)
            physical_tag[i] = !valid[i] ? 2'b11 : register_class[i].zero ? 2'b01 : register_class[i].normal ? 2'b00 : 2'b10;
        for (int i=0; i<8; i++) tag_word[2*i+:2] = physical_tag[names[i]];
    end
    assign mem_load_env = action == LOAD_ENV;
    assign mem_env = mem_load_env || action == STORE_ENV;
    // One field of the environment for a sequencer step. Fields 0 to 2 are
    // the control, status and tag words. Protected 16-bit code then stores
    // the two pointers as offset (3, 5) and selector (4, 6). Real and virtual
    // 8086 code stores each as a linear address, selector * 16 + offset: its
    // low word in 3 and 5, and the rest twelve bits up in 4 and 6, where the
    // instruction's pointer leaves the opcode its low eleven bits.
    wire data_pointer = field[2] && field != 3'd4;
    wire [15:0] pointer_selector = data_pointer ? last_ds : last_cs;
    wire [31:0] pointer_offset = data_pointer ? last_data : last_ip;
    wire [31:0] pointer = pointer_offset + {12'd0,step_real ? pointer_selector : 16'd0,4'd0};
    // A linear address read back: twenty bits of it from the 14 bytes, all of
    // it from the 28. Protected code holds a 16-bit offset.
    wire [15:0] pointer_high = step_real ? {field_dword ? mem_rdata[27:16] : 12'd0,mem_rdata[15:12]} : 16'd0;
    logic [31:0] field_value;
    always_comb case (field)
        0: field_value = {16'hffff,control_word};
        1: field_value = {16'hffff,status};
        2: field_value = {16'hffff,tag_word};
        3, 5: field_value = {16'hffff,pointer[15:0]};
        default: field_value = step_real ? {4'd0,pointer[31:16],1'b0,data_pointer ? 11'd0 : last_opcode} :
                                           {16'hffff,pointer_selector};
    endcase

    // FIST(P) m32/m64 round once, then test the signed destination range.
    // Use the packet's saved width before the live action decode. Direct
    // executors without registered geometry still derive it locally.
    wire qword_integer_store = PREDECODED_FORMAT ? predecoded_qword_store :
                               action == STORE_INT && format == INT64;
    logic [63:0] integer_magnitude;
    logic [5:0] int_flags;
    logic [63:0] int_result;
    logic int_increment, round_increment, guard_bit, lower_bits;
    logic [6:0] distance;
    assign distance = arg0[78:64] < 15'd16382 ? 7'd65 :
                   arg0[78:64] >= 15'd16446 ? 7'd0 : 7'(15'd16446 - arg0[78:64]);
    assign integer_magnitude = arg0[63:0] >> distance;
`ifdef PCP5_HIGH_CLOCK
    // Determine the guard at distance-1 and sticky below it without
    // building a shifter just to reduce its output. Split the discarded
    // region at byte boundaries and decode the intra-byte masks once.
    wire [3:0] discard_byte = distance[6:3];
    wire [2:0] discard_bit = distance[2:0];
    wire [6:0] guard_pick;
    wire [5:0] sticky_mask;
    wire [7:0] byte_guard, byte_sticky;
    for (genvar b = 0; b < 7; b++) begin : discard_bit_masks
        assign guard_pick[b] = discard_bit == 3'(b+1);
        if (b < 6) begin : sticky_bit
            assign sticky_mask[b] = discard_bit > 3'(b+1);
        end
    end
    for (genvar n = 0; n < 8; n++) begin : discard_bytes
        wire here = discard_byte == 4'(n);
        wire below = discard_byte > 4'(n);
        wire next_byte = discard_byte == 4'(n+1);
        wire boundary_msb = arg0[8*n+7];
        wire [6:0] byte_low = arg0[8*n+:7];
        // At an exact byte boundary the preceding byte supplies its
        // top bit to guard. Beyond bit 63, all significand bits are sticky.
        assign byte_guard[n] = (here && |(byte_low & guard_pick)) ||
                               (next_byte && discard_bit == 0 && boundary_msb);
        assign byte_sticky[n] = (here && |(byte_low[5:0] & sticky_mask)) ||
                                (below && |byte_low) ||
                                ((discard_byte > 4'(n+1) || (next_byte && discard_bit != 0)) && boundary_msb);
    end
    assign guard_bit = |byte_guard;
    assign lower_bits = |byte_sticky;
`else
    logic [63:0] discarded;
`endif
    always_comb begin
`ifndef PCP5_HIGH_CLOCK
        discarded = distance >= 64 ? arg0[63:0] : arg0[63:0] << (7'd64 - distance);
        guard_bit = distance <= 64 && discarded[63];
        lower_bits = distance > 64 ? |discarded : |discarded[62:0];
`endif
        case (control_word[11:10])
            0: round_increment = guard_bit && (lower_bits || integer_magnitude[0]);
            1: round_increment = arg0[79] && (guard_bit || lower_bits);
            2: round_increment = !arg0[79] && (guard_bit || lower_bits);
            default: round_increment = 0;
        endcase
    end

    wire [63:0] rounded_magnitude = integer_magnitude + 64'(round_increment);
    wire invalid_integer_operand = !valid[src0] || is_unsupported(arg0);
    // Test the signed bounds on the unshifted extended-real significand.
    wire [14:0] int_exponent = arg0[78:64];
    wire [63:0] int_significand = arg0[63:0];
    wire [1:0] int_rc = control_word[11:10];
    wire int_negative = arg0[79];
    // At -2^31, nearest-even accepts MIN-1/2, but round-down rejects any
    // fraction. At -2^63 the significand is already integral.
    wire upper_mag_nonzero = |int_significand[62:32];
    wire lower_tail_nonzero = |int_significand[30:0];
    wire low32_nonzero = int_significand[31] || lower_tail_nonzero;
    wire negative_limit_out = upper_mag_nonzero ||
                             ((qword_integer_store || int_rc == 1) && low32_nonzero) ||
                             (int_rc == 0 && int_significand[31] && lower_tail_nonzero);
    // The largest positive integer is odd, so nearest-even rejects the
    // half-way case. For m64 this is the only value below +2^63 that can
    // round out. For m32, round-up additionally rejects any fraction above MAX.
    wire positive_below_out = (&int_significand[63:33]) &&
                             ((qword_integer_store && (int_rc == 0 || int_rc == 2) && (&int_significand[32:0])) ||
                              (!qword_integer_store && (((int_rc == 0 || int_rc == 2) && int_significand[32]) ||
                                                         (int_rc == 2 && low32_nonzero))));
    // Biased exponents at 2^31 and 2^63 are 401Eh and 403Eh. Bit 5 selects
    // the band. Within that band, low bits 11 are above the limit, 10 are
    // at it, and 01 is the only rounding-sensitive exponent below it.
    wire high_exp = |int_exponent[13:6];
    wire mode_equal = int_exponent[5] == qword_integer_store;
    wire [2:0] at_band = {int_exponent[14], !high_exp, &int_exponent[4:2]};
    wire low_out = (&int_exponent[1:0]) ||
                   (int_exponent[1:0] == 2'b10 && (!int_negative || negative_limit_out)) ||
                   (int_exponent[1:0] == 2'b01 && !int_negative && positive_below_out);
    // FIST(P) m16 has its limit at 2^15, exponent 400Eh. Whatever a word
    // refuses that a doubleword admits is found here, beside the two bands
    // above: every exponent from 4010h, and in the band 400Ch-400Fh the
    // same three cases one doubleword of the significand lower.
    wire word_integer_store = format == INT16;
    wire word_tail_nonzero = |int_significand[46:0];
    wire word_negative_out = (|int_significand[62:48]) ||
                             (int_rc == 1 && (int_significand[47] || word_tail_nonzero)) ||
                             (int_rc == 0 && int_significand[47] && word_tail_nonzero);
    wire word_positive_out = (&int_significand[63:49]) &&
                             (((int_rc == 0 || int_rc == 2) && int_significand[48]) ||
                              (int_rc == 2 && (int_significand[47] || word_tail_nonzero)));
    wire word_low_out = (&int_exponent[1:0]) ||
                        (int_exponent[1:0] == 2'b10 && (!int_negative || word_negative_out)) ||
                        (int_exponent[1:0] == 2'b01 && !int_negative && word_positive_out);
    wire word_out = int_exponent[14] && (high_exp || (|int_exponent[5:4]) || ((&int_exponent[3:2]) && word_low_out));
    // FBSTP rounds ST(0) to an integer as FISTP does and stores its
    // magnitude in decimal. The rounding here gives the magnitude, the
    // sign left out; sixty-four clocks then turn it into digits, a bit a
    // clock from the top, each digit of five or more gaining three before
    // it doubles. They run while the instruction waits to issue and change
    // nothing the program can see, so a store that faults leaves the
    // stack and the status word as they were. A carry out of the
    // eighteenth digit is a value the format does not hold, as is 2^63 or
    // more: the invalid operation, which masked stores the indefinite.
    logic pack_run, pack_done, pack_over;
    logic [5:0] pack_count;
    logic [63:0] pack_bin;
    logic [71:0] pack_bcd;
    wire int_signed = arg0[79] && !store_packed;
    wire packed_large = int_exponent[14] && (high_exp || (&int_exponent[5:1]));
    wire invalid_integer = store_packed ? invalid_integer_operand || packed_large || pack_over :
                           invalid_integer_operand ||
                           (int_exponent[14] && (high_exp || (int_exponent[5] && !qword_integer_store))) ||
                           ((&at_band) && mode_equal && low_out) ||
                           (word_integer_store && word_out);

`ifdef PCP5_HIGH_CLOCK
    // Form the incremented signed base in parallel with guard/sticky.
    // For a negative result, -(m+r) is ~m+1 when r=0 and ~m when r=1.
    wire [63:0] signed_base = integer_magnitude ^ {64{int_signed}};
    wire [63:0] signed_plus_one = signed_base + 64'd1;
    wire signed_increment = int_signed ^ round_increment;
    wire [63:0] int_rounded = signed_increment ? signed_plus_one : signed_base;
`else
    wire [63:0] int_rounded = int_signed ? -rounded_magnitude : rounded_magnitude;
`endif
    wire pack_request = sequenced && store_packed && !busy;
    logic [71:0] pack_adjusted;
    always_comb for (int digit = 0; digit < 18; digit++)
        pack_adjusted[4*digit +: 4] = pack_bcd[4*digit +: 4] >= 4'd5 ? pack_bcd[4*digit +: 4] + 4'd3 : pack_bcd[4*digit +: 4];
    always_ff @(posedge clk) begin
        if (reset || !pack_request || issue) begin
            pack_run <= 0;
            pack_done <= 0;
        end else if (pack_run) begin
            pack_bcd <= {pack_adjusted[70:0],pack_bin[~pack_count]};
            pack_over <= pack_over || pack_adjusted[71];
            pack_count <= pack_count + 1'b1;
            if (&pack_count) begin
                pack_run <= 0;
                pack_done <= 1;
            end
        end else if (!pack_done) begin
            pack_run <= 1;
            pack_bin <= int_rounded;
            pack_bcd <= 0;
            pack_over <= 0;
            pack_count <= 0;
        end
    end
    wire [79:0] packed_image = invalid_integer ? 80'hffff_c000_0000_0000_0000 : {arg0[79],7'd0,pack_bcd};
    always_comb begin
        int_increment = round_increment;
        int_flags = {guard_bit || lower_bits,5'b0};
        int_result = int_rounded;
        if (invalid_integer) begin
            // A word stores the low half: 8000h.
            int_result = qword_integer_store ? 64'h8000000000000000 : {32'd0,16'h8000,word_integer_store,15'd0};
            int_flags = 6'd1;
            int_increment = 0;
        end
    end

    logic [79:0] integral_value;
    logic [6:0] integral_flags;
    logic integral_up;
    always_comb begin
        logic [63:0] unit, rounded_significand;
        logic rounded_carry;
`ifdef PCP5_HIGH_CLOCK
        logic [63:0] fraction_mask, increment_source, rounded_up;
        logic use_rounded_up;
        unit = 64'd1 << distance;
        // Precompute the next integral significand before the guard/sticky
        // decision. Filling the low bits with ones makes +1 advance by unit.
        // The bits below unit, without a subtraction.
        fraction_mask = ~(64'hffff_ffff_ffff_ffff << distance);
        increment_source = arg0[63:0] | fraction_mask;
        rounded_up = increment_source + 1'b1;
        use_rounded_up = round_increment && distance < 7'd64;
        rounded_significand = use_rounded_up ? rounded_up : arg0[63:0] & ~fraction_mask;
        // Exponent rollover does not have to wait for the increment carry.
        rounded_carry = use_rounded_up && (&increment_source);
`else
        logic [64:0] rounded;
        unit = 64'd1 << distance;
        rounded = {1'b0,arg0[63:0] & ~(unit - 1)} + (round_increment ? {1'b0,unit} : 65'd0);
        rounded_significand = rounded[63:0];
        rounded_carry = rounded[64];
`endif
        integral_value = arg0;
        integral_up = 0;
        integral_flags = 0;
        if (!valid[src0] || is_unsupported(arg0)) begin
            integral_value = 80'hffffc000000000000000;
            integral_flags = !valid[src0] ? 7'h41 : 7'h01;
        end else if (is_snan(arg0)) begin
            integral_value[62] = 1;
            integral_flags = 1;
        end else if (arg0[78:64] < 15'd16446 && arg0[63:0] != 0) begin
            integral_up = round_increment;
            integral_flags[5] = guard_bit || lower_bits;
            integral_flags[1] = arg0[78:64] == 0;
            if (arg0[78:64] < 15'd16383)
                integral_value = round_increment ? {arg0[79],15'h3fff,64'h8000000000000000} : {arg0[79],79'd0};
            else if (rounded_carry)
                integral_value = {arg0[79],arg0[78:64] + 15'd1,64'h8000000000000000};
            else integral_value[63:0] = rounded_significand;
        end
    end

    // The FST/FSTP store rounds to the destination format under RC.
    // The executive precision-control setting affects arithmetic only.
    logic [31:0] real32_result;
    logic [63:0] real64_result;
    logic [6:0] real32_flags, real64_flags;
    logic real32_increment, real64_increment, real32_small, real64_small;
    pcp5_narrow_real #(.EXP_BITS(8),.FRAC_BITS(23)) narrow32 (
        .value(arg0),.valid(valid[src0]),.round_control(control_word[11:10]),
        .stored(real32_result),.flags(real32_flags),.incremented(real32_increment),.below_format(real32_small)
    );
    pcp5_narrow_real #(.EXP_BITS(11),.FRAC_BITS(52)) narrow64 (
        .value(arg0),.valid(valid[src0]),.round_control(control_word[11:10]),
        .stored(real64_result),.flags(real64_flags),.incremented(real64_increment),.below_format(real64_small)
    );
    wire wide_real_store = format == REAL64;
    wire [6:0] narrowed_flags = wide_real_store ? real64_flags : real32_flags;
    // FST and FSTP to memory with the overflow or the underflow unmasked
    // and raised store nothing and pop nothing, and set that flag alone.
    // Unmasked, the underflow is raised for a value too small for the
    // format whether or not rounding it loses anything.
    wire store_overflow = narrowed_flags[3] && unmasked[3];
    wire store_underflow = (wide_real_store ? real64_small : real32_small) && unmasked[4];
    wire store_trap = action == STORE_REAL && (store_overflow || store_underflow);
    wire [6:0] real_store_flags = store_overflow ? 7'h08 : store_underflow ? 7'h10 : narrowed_flags;
    wire real_store_increment = !(store_overflow || store_underflow) &&
                                (wide_real_store ? real64_increment : real32_increment);

    localparam logic [79:0] INDEFINITE = 80'hffffc000000000000000;
    // The constants D9 E8 to D9 ED load, by the low bits of the ModR/M
    // byte: 1.0, then log2 10, log2 e, pi, log10 2 and ln 2. Each of the
    // five is the Pentium's longer internal constant rounded to 64 bits by
    // the rounding control: the value here is the one rounded down or
    // toward zero, and rounding up takes the next. To nearest, log2 10
    // rounds down and the other four up.
    logic [79:0] loaded_constant;
    always_comb begin
        logic next;
        next = control_word[11:10] == 2'b10 || (control_word[11:10] == 2'b00 && modrm[2:0] != 3'd1);
        case (modrm[2:0])
            3'd1: loaded_constant = {16'h4000,56'hd49a784bcd1b8a,next ? 8'hff : 8'hfe};
            3'd2: loaded_constant = {16'h3fff,56'hb8aa3b295c17f0,next ? 8'hbc : 8'hbb};
            3'd3: loaded_constant = {16'h4000,56'hc90fdaa22168c2,next ? 8'h35 : 8'h34};
            3'd4: loaded_constant = {16'h3ffd,56'h9a209a84fbcff7,next ? 8'h99 : 8'h98};
            3'd5: loaded_constant = {16'h3ffe,56'hb17217f7d1cf79,next ? 8'hac : 8'hab};
            default: loaded_constant = 80'h3fff8000000000000000;
        endcase
    end
    // D9 D8+i only pops an empty ST(0).
    wire empty_quiet = action == STORE_REGISTER && !valid[src0] && opcode == 8'hd9;
    wire empty_copy = action == STORE_REGISTER && !valid[src0] && opcode != 8'hd9;
    wire stack_compare = compare_op && !memory && (!valid[src0] || (!test_zero && !valid[srci]));
    // FTST of a NaN or of an unsupported encoding is unordered and invalid
    // by its one operand. It is answered at issue as an empty register is,
    // without the stack fault, and it sets the condition codes with the
    // invalid operation unmasked too, which FCOM does not. Whether the
    // unit takes the instruction, and when, does not depend on it.
    wire test_invalid = test_zero && valid[src0] && (is_nan(arg0) || is_unsupported(arg0));
    wire empty_compare = stack_compare || test_invalid;
    wire [79:0] raw_store = valid[src0] || image_step ? arg0 : INDEFINITE;
    wire empty_extended_store = action == STORE_REAL80 && !valid[src0];
    // A stack fault. With the invalid operation masked a source that is
    // empty reads as the indefinite, and so the result is the indefinite; a
    // load onto an occupied register pushes it. Unmasked, nothing is
    // written and the stack is left as it was. The pipes predict the stack
    // their queue leaves from instructions that do not fault, so they refuse
    // these and the sequencer issues them.
    wire answer_fault = sequenced;
    wire one_operand = operation == OP_SQRT || test_zero;
    wire stack_arith = action == ARITH && (!valid[src0] || (!memory && !one_operand && !valid[srci]));
    wire empty_arith = stack_arith || test_invalid;
    wire load_overflow = action == LOAD && valid[push_reg];
    wire load_fault = load_overflow || (action == LOAD && load_copy && !valid[srci]);
    wire exchange_fault = action == EXCHANGE && !(valid[src0] && valid[srci]);
    wire sign_fault = action == SIGN_CHANGE && !valid[src0];
    wire empty_integer = action == STORE_INT && !valid[src0];
    wire indefinite_result = empty_arith && !compare_op;
    // ST(0), and ST(i), take a copy, a changed sign or the indefinite.
    wire fill_first = action == SIGN_CHANGE || (exchange_fault && !valid[src0]) || (indefinite_result && !to_i);
    wire fill_second = (action == STORE_REGISTER && !empty_quiet) || (exchange_fault && !valid[srci]) ||
                       (indefinite_result && to_i) || (trig_fault && pop_step) || trig_answer;
    // FXAM: C3, C2 and C0 name the class of ST(0), and C1 is its sign, empty or not.
    wire [2:0] examined = !valid[src0] ? 3'b101 :
                          arg0[78:64] == 0 ? {1'b1,arg0[63:0] != 0,1'b0} :
                          !arg0[63] ? 3'b000 :
                          arg0[78:64] != 15'h7fff ? 3'b010 : {1'b0,arg0[62:0] == 0,1'b1};
    wire dispatch_stack_fault = empty_arith || empty_copy || empty_extended_store || empty_integer ||
                                load_fault || exchange_fault || sign_fault || trig_fault;
    wire round_denormal_trap = action == ROUND_INTEGER && integral_flags[1] && unmasked[1];
    wire [6:0] nonreal_dispatch_flags = test_invalid || trig_invalid ? 7'h01 : dispatch_stack_fault ? 7'h41 :
                                       log_zero || extract_zero ? 7'h04 :
                                       trig_denormal_trap || round_denormal_trap ? 7'h02 :
                                       axis_answer || below_range ? {1'b0,1'b1,3'd0,trig_denormal_active,1'b0} :
                                       trig_denormal_active ? 7'h02 :
                                       unary_nan ? {6'd0,!arg0[62]} :
                                       action == ROUND_INTEGER ? integral_flags :
                                       {1'b0,action == STORE_INT ? int_flags :
                                        action == LOAD && memory ? operand_flags : 6'd0};
    wire [6:0] dispatch_flags = action == STORE_REAL && !dispatch_stack_fault ?
                                real_store_flags : nonreal_dispatch_flags;
    // FISTP m64 still stores and pops for unmasked precision. It reports
    // that exception at the next waiting x87 instruction.
    // Dispatch only suppresses supported instructions for flags they can
    // unmask. Preserve all conversion flags independently for the ROB.
    wire converted_real_invalid = !valid[src0] || is_unsupported(arg0) || is_snan(arg0);
    wire dispatch_unmasked = action == STORE_INT ? invalid_integer && unmasked[0] :
                             (action == STORE_REAL || action == ROUND_INTEGER) ?
                                 (converted_real_invalid && unmasked[0]) || store_trap || round_denormal_trap :
                             dispatch_stack_fault ? unmasked[0] : log_zero || extract_zero ? unmasked[2] :
                             trig_denormal_trap ? 1'b1 : unary_nan ? !arg0[62] && unmasked[0] :
                             // A denormal real is loaded whether its exception is masked or not.
                             action == LOAD && memory && operand_flags[0] && unmasked[0];
    // The same answer for the three stores whose request it suppresses, from
    // their register operand alone: no store waits on the memory operand's
    // conversion or on the transcendental checks, which name no store.
    wire store_unmasked = action == STORE_INT ? invalid_integer && unmasked[0] :
                          action == STORE_REAL ? (converted_real_invalid && unmasked[0]) || store_trap :
                          empty_extended_store && unmasked[0];
    // Invalid operation and zero divide follow from the operands alone, and
    // every result-dependent exception must stay masked. Arithmetic on normal
    // or zero operands (a divide on normal operands only) therefore cannot
    // raise an unmasked exception and overlaps as it does fully masked.
    // Register, real-store and integer-store dispatch flags are final, so a clean move is
    // safe too. Classify the bypassed operands; this feeds registers only.
    function automatic logic is_normal(input logic [79:0] x);
        return x[63] && x[78:64] != 0 && x[78:64] != 15'h7fff;
    endfunction
    wire real_operand = format == REAL32 || format == REAL64;
    wire memory_normal = integer_format ? integer_value != 0 : real_operand && exponent_real != 0 && !special_real;
    wire memory_zero = integer_format ? integer_value == 0 :
                       real_operand && exponent_real == 0 && fraction_real == 0;
    wire first_normal = valid[src0] && is_normal(arg0);
    wire first_zero = valid[src0] && is_zero(arg0);
    wire second_normal = memory ? memory_normal : valid[srci] && is_normal(argi);
    wire second_zero = memory ? memory_zero : test_zero || (valid[srci] && is_zero(argi));
    logic arithmetic_safe;
    always_comb case (operation)
        OP_ADD, OP_SUB, OP_MUL, OP_CMP, OP_UCMP:
            arithmetic_safe = (first_normal || first_zero) && (second_normal || second_zero);
        OP_DIV: arithmetic_safe = first_normal && second_normal;
        default: arithmetic_safe = 0;
    endcase
    wire risky_arithmetic = action == ARITH && !empty_arith && !(masks_supported && arithmetic_safe);
    wire clean_move = (action inside {LOAD,EXCHANGE,SIGN_CHANGE,STORE_INT,STORE_REAL,STORE_REGISTER}) &&
                      masks_supported && !(|(dispatch_flags[5:0] & unmasked & 6'b000101));
    wire hold_issue = serial && (action == ARITH ? empty_arith || risky_arithmetic : !clean_move);
    wire await_arithmetic = serial && risky_arithmetic;
    assign issue_holds = hold_issue;
    // The stack the issuing instruction leaves, and the paired FXCH on it.
    wire exchanging = exchange && !hold_issue;
    wire [2:0] left_top = action == LOAD ? top - 3'd1 : pop ? top + (compare_pop2 ? 3'd2 : 3'd1) : top;
    wire [2:0] exchanged = left_top + exchange_index;
    // Of a state transfer's steps only the first of a load waits: its
    // control word may unmask what the status word then holds. Field 7 is
    // the read that probes for a page fault before that first step.
    logic pair_wait;
    always_ff @(posedge clk) if (reset) pair_wait <= 0; else if (issue) pair_wait <= pair_step;
    wire nonwaiting = action inside {STORE_STATUS,STORE_CONTROL,STORE_ENV,INIT,CLEAR_FLAGS,LEGACY,
                                     FIELD_STORE,IMAGE_LOAD,IMAGE_STORE} ||
                      (action == FIELD_LOAD && field != 0 && field != 7) ||
                      // The wait the sequencer puts behind an instruction that
                      // takes ST(1) is that instruction's end, not a WAIT: what
                      // the instruction raised is for the next one to find.
                      (action == WAIT_FP && pair_wait);
    assign waits_for_error = pending_error && action != INVALID && !nonwaiting;
    // Segment bounds depend on the encoded operand. An unmasked store
    // exception suppresses its request but does not select a different span.
    logic [3:0] operand_be;
    wire [2:0] operand_extra_words = mem_env ? 3'd6 : format == REAL80 ? 3'd2 :
                                     (format == REAL64 || format == INT64) ? 3'd1 : 3'd0;
    assign operand_span = mem_load_env ? 7'd28 :
                          !mem_env && env_index==0 && operand_extra_words!=0 ? 7'd8 :
                          (!mem_env && env_index==2) || operand_be==3 ? 7'd2 : 7'd4;
    always_comb begin
        supported = action != INVALID;
        ready = count < 8 && !trig_active && !exception_hold;
        operand_be = 0;
        mem_store = 0;
        mem_wdata = 0;
        mem_upper_wdata = 0;
        case (action)
            LOAD: begin
                supported = !load_fault || answer_fault;
                ready &= available(push_reg) && (!load_copy || available(srci)) && (!load_packed || !busy);
                if (memory) operand_be = format == INT16 ? 4'h3 : 4'hf;
            end
            EXCHANGE: supported = !exchange_fault || answer_fault;
            ARITH: begin
                supported = !stack_arith || stack_compare || answer_fault;
                // An indefinite result is written at issue, behind everything older.
                ready &= stack_arith ? compare_op || !busy :
                         arith_ready && available(src0) && (memory || one_operand || available(srci));
                if (memory) operand_be = format == INT16 ? 4'h3 : 4'hf;
            end
            STORE_INT, STORE_REAL: begin
                // An integer store raises the invalid operation or the
                // precision exception and no other. With precision unmasked
                // it still stores and pops, and the exception waits for the
                // next instruction that waits; unmasked, the invalid
                // operation stores nothing and pops nothing.
                supported = qword_integer_store || action == STORE_REAL || valid[src0] || answer_fault;
                ready &= (!valid[src0] || available(src0)) && (!store_packed || pack_done);
                operand_be = format == INT16 ? 4'h3 : 4'hf;
                mem_store = 1;
                mem_wdata = action == STORE_INT ? int_result[31:0] : wide_real_store ? real64_result[31:0] : real32_result;
                if (qword_integer_store) mem_upper_wdata = {16'd0,int_result[63:32]};
                else if (wide_real_store) mem_upper_wdata = {16'd0,real64_result[63:32]};
                if (store_packed) begin
                    mem_wdata = packed_image[31:0];
                    mem_upper_wdata = packed_image[79:32];
                end
            end
            STORE_REAL80, IMAGE_STORE: begin
                ready &= (empty_extended_store || available(src0)) && !(image_step && busy);
                operand_be = 4'hf;
                mem_store = 1;
                mem_wdata = raw_store[31:0];
                mem_upper_wdata = raw_store[79:32];
            end
            STORE_REGISTER: ready &= (empty_copy || available(src0)) && available(srci);
            ROUND_INTEGER: ready &= available(src0);
            TRIG: begin
                // The exact forms and those that take ST(1) run for normal
                // and denormal operands, which the engine takes with the
                // exponent they have. A result too small for a normal value
                // is the rounding's to make and to flag.
                supported = (trig_underflow ? answer_fault :
                            !is_unsupported(arg0) && !is_inf(arg0) && !is_nan(arg0) &&
                            (!(trig_overflow || trig_invalid) || answer_fault) &&
                            (trig_invalid || !(trig_exact || pair_step) ||
                             ((is_normal(arg0) || is_denormal(arg0)) &&
                              (!pair_step || pair_second.normal || pair_second.denormal))));
                if (trig_answer || (sequenced && !trig_underflow && special_operand)) supported = 1;
                ready &= !busy && available(src0) && (!trig_wants_push || available(push_reg));
            end
            SIGN_CHANGE: begin supported = valid[src0] || answer_fault; ready &= available(src0); end
            LOAD_CONTROL, STORE_CONTROL, STORE_STATUS: begin
                ready &= action == STORE_STATUS ? status_settled : !busy;
                operand_be = memory ? 4'b0011 : 4'b0000;
                mem_store = memory && action != LOAD_CONTROL;
                mem_wdata = {16'b0, action == STORE_STATUS ? status : control_word};
            end
            LOAD_ENV: begin
                ready &= !busy;
                operand_be = 4'hf;
            end
            STORE_ENV: begin
                ready &= !busy;
                operand_be = 4'hf;
                mem_store = 1;
                case (env_index)
                    0: mem_wdata = {16'hffff,control_word};
                    1: mem_wdata = {16'hffff,status};
                    2: mem_wdata = {16'hffff,tag_word};
                    3: mem_wdata = last_ip;
                    4: mem_wdata = {5'd0,last_opcode,last_cs};
                    5: mem_wdata = last_data;
                    default: mem_wdata = {16'hffff,last_ds};
                endcase
            end
            WAIT_FP, INIT, CLEAR_FLAGS: ready &= !busy;
            IMAGE_LOAD: begin
                ready &= !busy;
                operand_be = 4'hf;
            end
            FIELD_LOAD, FIELD_STORE: begin
                ready &= !busy;
                operand_be = field_dword ? 4'hf : 4'h3;
                mem_store = action == FIELD_STORE;
                mem_wdata = field_value;
            end
            STACK_CONTROL: ready &= available(src0) && available(srci);
            EXAMINE: ready &= available(src0);
            default: ;
        endcase
        mem_be = operand_be;
        mem_extra_words = operand_extra_words;
        if (waits_for_error) supported = 0;
        if (store_unmasked && (action inside {STORE_INT,STORE_REAL,STORE_REAL80})) begin
            mem_be = 0;
            mem_extra_words = 0;
            mem_store = 0;
        end
    end

    fes_x87_core #(.PIPELINED(0), .SHORT_NORMALIZE(1), .NORMAL_BYPASS(1)) arithmetic (
        .clk, .reset, .flush(1'b0),
        .req_valid(trig_active ? trig_req : issue && action == ARITH && !empty_arith),
        .ext_ready(count < 8), .req_ready(arith_ready),
        .req_op(trig_active ? op_t'(trig_backend_op) : operation),
        .req_a(trig_active ? trig_left : swap_args ? argi : arg0),
        .req_b(trig_active ? trig_right : swap_args ? arg0 : argi),
        .req_pc(trig_active ? 2'b11 : control_word[9:8]),
        .req_rc(trig_active ? 2'b00 : control_word[11:10]),
        .req_slot({1'b0,tail}), .raw_valid, .raw
    );
    pcp5_fp_round rounding(.clk, .reset, .in_valid(wrap_go || round_fire),
                           .raw(round_input), .out_valid(round_valid), .res(result), .res_tiny(result_tiny));
`ifndef SYNTHESIS
    // The shared three-stage rounding gives the same results two clocks later.
    result_t reference_result, earlier_result [2];
    logic reference_valid;
    logic [1:0] earlier_valid;
    fes_x87_round reference_rounding(.clk, .reset, .flush(1'b0), .in_valid(wrap_go || round_fire),
                                     .raw(round_input), .out_valid(reference_valid), .res(reference_result));
    always_ff @(posedge clk) begin
        earlier_result[0] <= result;
        earlier_result[1] <= earlier_result[0];
        earlier_valid <= reset ? 2'b00 : {earlier_valid[0],round_valid};
        if (!reset) assert (reference_valid == earlier_valid[1] &&
                            (!reference_valid || reference_result == earlier_result[1]));
    end
`endif

    // The register file. A clock brings at most one value for each of four
    // places: a returned result, a value pushed below the top, a value for
    // ST(0), and a value for ST(i). Where two name one register the later of
    // the instruction's own writes stands, in this order.
    wire registers_live = !(reset || (register_issue && action == INIT));
    wire issue_write = registers_live && issue && !dispatch_unmasked;
    wire trig_result = registers_live && result_valid && trig_active;
    wire trig_constant = issue_write && action == TRIG && !trig_calculate && (!trig_range || trig_underflow);
    wire write_result = trig_result || (registers_live && result_valid && commit_forward);
    wire [2:0] result_reg = !trig_active ? returned : trig_pop ? srci : src0;
    wire load_write = issue_write && (action == LOAD || action == IMAGE_LOAD);
    wire write_pushed = (trig_result && trig_push) || load_write || (trig_constant && trig_wants_push);
    // A load copies ST(i) or converts its memory operand, either of which
    // is argi; a NaN pushed back quiet is ST(0) with its quiet bit set.
    wire [79:0] pushed_value = load_write ? (load_fault ? INDEFINITE : load_one ? loaded_constant :
                                             load_zero ? 80'd0 : argi) :
                               trig_constant ? (trig_fault ? INDEFINITE :
                                                unary_nan || extract_zero || extract_inf ? arg0 | {17'd0,unary_nan,62'd0} : ONE) :
                               trig_cosine ? trig_second : ONE;
    wire write_first = issue_write && (fill_first || action == ROUND_INTEGER ||
                                       (trig_constant && ((trig_fault && !pop_step) || modrm == 8'hff || special_write)));
    wire [79:0] first_value = fill_first ? (action == SIGN_CHANGE && valid[src0] ?
                                            {modrm[0] ? 1'b0 : !arg0[79],arg0[78:0]} : INDEFINITE) :
                              action == ROUND_INTEGER ? integral_value : trig_fault ? INDEFINITE :
                              special_write ? special_value : ONE;
    wire write_second = issue_write && fill_second;
    wire [79:0] second_value = (action == STORE_REGISTER && valid[src0]) || below_range ? arg0 :
                               trig_answer ? answer_value : INDEFINITE;
    // Each register takes the first of the four ports in that order that
    // names it. Its two-bit choice is found apart from the values, so a
    // bit chooses among the four with that choice alone.
    wire [3:0][79:0] port_value = {result.value,pushed_value,first_value,second_value};
    for (genvar r=0; r<8; r++) begin : register_file
        wire [3:0] names_this = {write_result && result_reg == 3'(r), write_pushed && push_reg == 3'(r),
                                 write_first && src0 == 3'(r), write_second && srci == 3'(r)};
        wire [1:0] port = names_this[0] ? 2'd0 : names_this[1] ? 2'd1 : names_this[2] ? 2'd2 : 2'd3;
        always_ff @(posedge clk)
            if (|names_this) regs[r] <= port_value[port];
    end

    always_ff @(posedge clk) begin
        if (reset || (register_issue && action == INIT)) begin
            control_word <= 16'h037f;
            top <= 0;
            sticky <= 0;
            condition_codes <= 0;
            c1 <= 0;
            pending <= 0;
            valid <= 0;
            done <= 0;
            head <= 0;
            tail <= 0;
            count <= 0;
            deferred_pop <= 0;
            deferred_pop_two <= 0;
            exception_hold <= 0;
            trig_active <= 0;
            round_slow <= 0;
            packed_go <= 0;
            last_ip <= 0; last_data <= 0; last_cs <= 0; last_ds <= 0; last_opcode <= 0;
            if (reset) for (int i = 0; i < 8; i++) names[i] <= 3'(i);
        end else begin
            packed_go <= 0;
            if (retire) begin
                sticky <= sticky | flags[head];
                if (writes_c1[head]) c1 <= increments[head];
                if (writes_cc[head]) condition_codes <= cc[head];
                head <= head + 1'b1;
                // The holder is the youngest operation; its flags are sticky now.
                if (head == hold_slot) exception_hold <= 0;
            end
            case ({issue,retire})
                2'b10: count <= count + 1'b1;
                2'b01: count <= count - 1'b1;
                default: ;
            endcase
            // The second rounding of an arithmetic result takes the
            // transcendental's port for its one clock.
            if (wrap_seen) round_slow <= 1;
            if (wrap_go) round_slow <= trig_active;
            if (result_valid && trig_active) begin
                trig_active <= 0;
                round_slow <= 0;
                if (trig_push) begin
                    valid[push_reg] <= 1;
                    top <= top-1'b1;
                end
                // The result is in ST(1), which the pop makes ST(0).
                if (trig_pop) begin
                    valid[src0] <= 0;
                    top <= top+1'b1;
                end
                done[trig_slot] <= 1;
                // An inexact form's result too small for a normal value has
                // underflowed, whatever its last rounding lost.
                flags[trig_slot] <= {1'b0,result.flags[5],result.flags[4] || trig_tiny,result.flags[3:0]};
                increments[trig_slot] <= result.incremented;
                // FPREM and FPREM1: C2 alone for a partial remainder, or the
                // quotient's low three bits in C0, C3 and C1.
                if (trig_remainder) begin
                    cc[trig_slot] <= trig_partial ? 3'b010 : {trig_quotient[1],1'b0,trig_quotient[2]};
                    increments[trig_slot] <= !trig_partial && trig_quotient[0];
                end
            end else if (result_valid) begin
                if (writes_value[result_slot]) pending[returned] <= 0;
                done[result_slot] <= 1;
                // An operation that an operand ended raises nothing its result would.
                flags[result_slot] <= {1'b0,result_unmasked ? result_flags & 6'b000111 : result_flags};
                cc[result_slot] <= result.cc;
                increments[result_slot] <= result.incremented && !result_unmasked && !clears_c1[result_slot];
                // A compare of a denormal still sets the condition codes.
                if (|(result_flags & unmasked & 6'b000101)) writes_cc[result_slot] <= 0;
                // Older safe results may return first. The stack names are
                // unchanged since the holder issued.
                if (deferred_pop && result_slot == hold_slot) begin
                    if (!result_unmasked) begin
                        valid[src0] <= 0;
                        if (deferred_pop_two) valid[names[top+3'd1]] <= 0;
                        top <= top + (deferred_pop_two ? 3'd2 : 3'd1);
                    end
                    deferred_pop <= 0;
                end
            end
            // These two dispatch results belong to register instructions.
            // They can share the result port without waiting for operand memory.
            if (register_issue && empty_compare) cc[tail] <= 3'b111;
            if (issue && memory && empty_arith) cc[tail] <= 3'b111;
            if (register_issue && action == TRIG)
                // FPREM and FPREM1 clear C2 even where a stack fault ends them.
                // A remainder that is ST(0) itself has a quotient of zero.
                cc[tail] <= exact_same && remainder_step && !trig_fault && !trig_denormal_trap ? 3'b000 :
                            {condition_codes[2],trig_circular ? trig_range && !trig_underflow :
                                                condition_codes[1] && !remainder_step,condition_codes[0]};
            if (register_issue && action == EXAMINE) cc[tail] <= examined;
            if (issue) begin
                if (action inside {LOAD,EXCHANGE,ARITH,STORE_INT,SIGN_CHANGE,STORE_REAL,STORE_REGISTER,
                                   ROUND_INTEGER,STORE_REAL80,TRIG,STACK_CONTROL,EXAMINE}) begin
                    last_ip <= exchanging ? exchange_ip : instruction_offset;
                    last_cs <= code_selector;
                    last_opcode <= exchanging ? {8'h39,exchange_index} : {opcode[2:0],pair_step ? pair_modrm : modrm};
                    if (memory) begin
                        last_data <= data_offset;
                        last_ds <= data_selector;
                    end
                end
                done[tail] <= (action != ARITH || empty_arith) && !trig_calculate && !packed_start;
                incoming_flags[tail] <= memory && action == ARITH ? operand_flags : 6'b0;
                flags[tail] <= dispatch_flags;
                writes_cc[tail] <= (compare_op && (!dispatch_unmasked || test_zero)) || action == TRIG || action == EXAMINE;
                clears_c1[tail] <= exchanging;
                // FNOP alone of the stack controls leaves C1.
                writes_c1[tail] <= exchanging || action inside {ARITH,LOAD,EXCHANGE,SIGN_CHANGE,STORE_INT,STORE_REAL,
                                                 STORE_REGISTER,ROUND_INTEGER,STORE_REAL80,TRIG,EXAMINE} ||
                                   (action == STACK_CONTROL && (opcode[2] || modrm[5]));
                // C1 tells a stack overflow from an underflow.
                increments[tail] <= exchanging ? 1'b0 : action == STORE_REAL ? real_store_increment :
                                    action == ROUND_INTEGER ? integral_up && !round_denormal_trap : action == EXAMINE ? arg0[79] :
                                    load_overflow || trig_overflow || (action == STORE_INT && int_increment) ||
                                    (axis_answer && axis_up && !trig_denormal_trap);
                writes_value[tail] <= action == ARITH && !compare_op;
                result_dest[tail] <= destination;
                tail <= tail + 1'b1;
                if (hold_issue) begin
                    exception_hold <= 1;
                    hold_slot <= tail;
                end
                if (await_arithmetic) begin
                    deferred_pop <= pop;
                    deferred_pop_two <= compare_pop2;
                end
                if (!dispatch_unmasked) case (action)
                    // A register's image goes below the top as a load does
                    // and turns the stack the same way: eight of them, the
                    // image of ST(7) first, leave the top where it was. The
                    // tags are the environment's and stay.
                    LOAD, IMAGE_LOAD: begin
                        if (!image_step) valid[push_reg] <= 1;
                        top <= top - 1'b1;
                        if (packed_start) begin
                            trig_active <= 1;
                            round_slow <= 1;
                            trig_slot <= tail;
                            trig_push <= 0;
                            trig_pop <= 0;
                            trig_denormal <= 0;
                            trig_exact_run <= 1;
                            trig_remainder <= 0;
                            trig_packed <= 1;
                            packed_go <= 1;
                        end
                    end
                    // Storing ST(0) and turning the stack up eight times
                    // stores every register and leaves the top where it was.
                    IMAGE_STORE: top <= top + 1'b1;
                    EXCHANGE: begin names[top] <= srci; names[index] <= src0; end
                    ROUND_INTEGER: valid[src0] <= 1;
                    ARITH: if (!compare_op && !empty_arith) pending[destination] <= 1;
                    TRIG: if (trig_calculate) begin
                        trig_active <= 1;
                        round_slow <= 1;
                        trig_slot <= tail;
                        trig_push <= trig_wants_push;
                        trig_cosine <= modrm == 8'hfb || modrm == 8'hf4;
                        trig_denormal <= trig_denormal_operand;
                        trig_exact_run <= trig_exact;
                        trig_remainder <= remainder_step;
                        trig_pop <= pop_step;
                        trig_packed <= 0;
                    end else if (!trig_range || trig_underflow) begin
                        // The indefinite goes where the result would, and
                        // a form that pops still pops.
                        if (trig_fault) valid[src0] <= !pop_step;
                        if ((trig_fault && pop_step) || trig_answer) begin
                            valid[src0] <= 0;
                            top <= top+1'b1;
                        end
                        if (trig_wants_push) begin
                            valid[push_reg] <= 1;
                            top <= top-1'b1;
                        end
                    end
                    LOAD_CONTROL: control_word <= (mem_rdata[15:0] & 16'h1f3f) | 16'h0040;
                    // FNSTENV masks every exception, with the last field it
                    // stores. The sequencer marks FNSAVE's environment in the
                    // mod field: a page fault in a register after it must
                    // find the masks as they were, and FNINIT follows.
                    STORE_ENV: if (!(sequenced && modrm[6])) control_word[5:0] <= 6'h3f;
                    FIELD_STORE: if (field == 6 && !modrm[6]) control_word[5:0] <= 6'h3f;
                    FIELD_LOAD: case (field)
                        0: control_word <= (mem_rdata[15:0] & 16'h1f3f) | 16'h0040;
                        1: begin
                            sticky <= mem_rdata[6:0];
                            top <= mem_rdata[13:11];
                            {condition_codes[2],condition_codes[1],c1,condition_codes[0]}
                                <= {mem_rdata[14],mem_rdata[10:8]};
                        end
                        2: for (int i=0; i<8; i++) valid[names[i]] <= mem_rdata[2*i+:2] != 2'b11;
                        3: last_ip[15:0] <= mem_rdata[15:0];
                        4: begin
                            last_ip[31:16] <= pointer_high;
                            last_cs <= step_real ? 16'd0 : mem_rdata[15:0];
                            // The 14 bytes of protected code hold no opcode.
                            last_opcode <= step_real ? mem_rdata[10:0] : 11'd0;
                        end
                        5: last_data[15:0] <= mem_rdata[15:0];
                        6: begin
                            last_data[31:16] <= pointer_high;
                            last_ds <= step_real ? 16'd0 : mem_rdata[15:0];
                        end
                        default: ;
                    endcase
                    LOAD_ENV: begin
                        control_word <= (env_read[15:0] & 16'h1f3f) | 16'h0040;
                        sticky <= env_read[38:32];
                        top <= env_read[45:43];
                        {condition_codes[2],condition_codes[1],c1,condition_codes[0]}
                            <= {env_read[46],env_read[42:40]};
                        for (int i=0; i<8; i++) valid[names[i]] <= env_read[64+2*i+:2] != 2'b11;
                        last_ip <= env_read[127:96];
                        last_cs <= env_read[143:128];
                        last_opcode <= env_read[154:144];
                        last_data <= env_read[191:160];
                        last_ds <= env_read[207:192];
                    end
                    CLEAR_FLAGS: sticky <= 0;
                    // FFREE empties ST(i), and FDECSTP and FINCSTP turn the stack.
                    STACK_CONTROL: begin
                        if (opcode[2]) valid[srci] <= 0;
                        else if (modrm[5]) top <= modrm[0] ? top + 3'd1 : top - 3'd1;
                    end
                    default: ;
                endcase
                if (!dispatch_unmasked) begin
                    if (fill_first) valid[src0] <= 1;
                    if (fill_second) valid[srci] <= 1;
                end
                if (pop && !await_arithmetic && !dispatch_unmasked) begin
                    valid[src0] <= 0;
                    if (compare_pop2) valid[names[top + 3'd1]] <= 0;
                    top <= top + (compare_pop2 ? 3'd2 : 3'd1);
                end
                // Only loads, arithmetic and sign changes pair with FXCH,
                // and none of them renames, so the names are still these.
                if (exchanging) begin
                    names[left_top] <= names[exchanged];
                    names[exchanged] <= names[left_top];
                end
            end
        end
    end
`ifndef SYNTHESIS
    // An unmasked exception reaches the status word only from the operation
    // that holds younger issue, so the classification above has no hole.
    always_ff @(posedge clk) if (!reset) begin
        assert (!(result_valid && !trig_active && result_unmasked) || (exception_hold && result_slot == hold_slot));
        assert (!(retire && |(flags[head][5:0] & unmasked)) || (exception_hold && head == hold_slot));
        assert (!exception_hold || (busy && hold_slot == tail - 3'd1));
        assert (!issue || !exception_hold);
        // The register file reads a transcendental's stack names for its result.
        assert (!issue || !trig_active);
        assert (!deferred_pop || exception_hold);
        // The transcendental forms name registers only, the steps that take
        // ST(1) are D9 C1, and a store's suppression is its dispatch answer.
        assert (action != TRIG || !memory);
        assert (!pair_step || (opcode == 8'hd9 && modrm == 8'hc1));
        assert (!(action inside {STORE_INT,STORE_REAL,STORE_REAL80}) || store_unmasked == dispatch_unmasked);
        // A paired FXCH finds both of its registers full once its partner
        // has issued, raises nothing, and follows no other partner.
        if (issue && exchanging) begin
            assert (action inside {LOAD,ARITH,SIGN_CHANGE} && !dispatch_unmasked && !await_arithmetic);
            assert ((action == LOAD && names[left_top] == push_reg) || (valid[names[left_top]] && !(pop && names[left_top] == src0)));
            assert ((action == LOAD && names[exchanged] == push_reg) ||
                    (valid[names[exchanged]] && !(pop && names[exchanged] == src0) &&
                     !(compare_pop2 && names[exchanged] == names[top + 3'd1])));
        end
    end
`endif
endmodule


// Round the extended operand to a binary32/binary64 memory representation.
module pcp5_narrow_real #(
    parameter int EXP_BITS = 8,
    parameter int FRAC_BITS = 23
) (
    input logic [79:0] value,
    input logic valid,
    input logic [1:0] round_control,
    output logic [EXP_BITS+FRAC_BITS:0] stored,
    output logic [6:0] flags,
    output logic incremented,
    // The value is finite and too small for a normal value of the format,
    // exact or not: what an unmasked underflow is raised for.
    output logic below_format
);
    import fes_x87_pkg::*;
    localparam int MAG_BITS = EXP_BITS+FRAC_BITS;
    localparam int SHIFT_BITS = $clog2(FRAC_BITS+3);
    localparam int RETAINED = FRAC_BITS+3;
    localparam logic [14:0] TARGET_BIAS = (15'd1 << (EXP_BITS-1)) - 1'b1;
    localparam logic [14:0] BIAS_DELTA = 15'd16383 - TARGET_BIAS;
    localparam logic [14:0] MIN_NORMAL = BIAS_DELTA + 1'b1;
    localparam logic [14:0] MAX_NORMAL = 15'd16383 + TARGET_BIAS;
    always_comb begin
        logic [14:0] exponent;
        logic [RETAINED-1:0] aligned;
        logic [SHIFT_BITS-1:0] shift;
        logic [EXP_BITS-1:0] biased;
        logic subnormal, discarded_bits, directed_up, overflow_to_inf, tiny;
        exponent = value[78:64];
        subnormal = exponent < MIN_NORMAL;
        biased = subnormal ? '0 : EXP_BITS'(exponent - BIAS_DELTA);
        shift = !subnormal ? '0 : exponent < MIN_NORMAL - 15'(FRAC_BITS+1) ?
                SHIFT_BITS'(FRAC_BITS+2) : SHIFT_BITS'(MIN_NORMAL-exponent);
        // Keep the implicit bit, explicit fraction, guard and sticky.
        aligned = {value[63:62-FRAC_BITS], |value[61-FRAC_BITS:0]};
        for (int k = 0; k < SHIFT_BITS; k++)
            if (shift[k]) aligned = (aligned >> (1 << k)) |
                RETAINED'(|(aligned & ((RETAINED'(1) << (1 << k)) - 1'b1)));
        discarded_bits = |aligned[1:0];
        directed_up = (round_control == 1 && value[79]) || (round_control == 2 && !value[79]);
        overflow_to_inf = directed_up || round_control == 0;
        incremented = round_control == 0 ? aligned[1] && (aligned[0] || aligned[2]) :
                                            directed_up && discarded_bits;
        stored = {value[79], ({biased,aligned[FRAC_BITS+1:2]} + MAG_BITS'(incremented))};
        // Tininess is tested after rounding with an unbounded exponent.
        tiny = subnormal && !(exponent == BIAS_DELTA && (&value[63:63-FRAC_BITS]) &&
               (round_control==0 ? value[62-FRAC_BITS] : directed_up && (|value[62-FRAC_BITS:0])));
        flags = {1'b0,discarded_bits,tiny && discarded_bits,4'b0};
        below_format = tiny && valid && !is_zero(value) && !is_unsupported(value);
        if (!valid || is_unsupported(value)) begin
            stored = {1'b1,{EXP_BITS{1'b1}},1'b1,{(FRAC_BITS-1){1'b0}}};
            flags = {!valid,6'd1};
            incremented = 0;
        end else if (exponent == 15'h7fff) begin
            stored = {value[79],{EXP_BITS{1'b1}},is_nan(value),value[61:63-FRAC_BITS]};
            flags = {6'b0,is_snan(value)};
            incremented = 0;
        end else if (exponent > MAX_NORMAL || (exponent == MAX_NORMAL && (&value[63:63-FRAC_BITS]) && incremented)) begin
            stored = {value[79],overflow_to_inf ? {{EXP_BITS{1'b1}},{FRAC_BITS{1'b0}}} :
                           {{(EXP_BITS-1){1'b1}},1'b0,{FRAC_BITS{1'b1}}}};
            flags = 7'h28;
            incremented = overflow_to_inf;
        end
    end
endmodule

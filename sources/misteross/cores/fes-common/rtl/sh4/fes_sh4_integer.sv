// Secondary integer operations. Fixed shifts, compares and lane operations
// finish in EXECUTE. The split adder and variable shifts need one more edge.
module fes_sh4_integer (
    input  logic        clk,
    input  logic        capture,
    input  logic [15:0] instruction,
    output logic        recognized,
    output logic        decode_dt,
    output logic        direct,
    output logic        use_r0,
    input  logic        execute,
    input  logic [31:0] lhs, rhs,
    input  logic [2:0]  flags,       // M, Q, T
    output logic [31:0] result,
    output logic        write_gpr,
    output logic        compare_bytes, test_immediate,
    output logic [3:0]  flag_mask,
    output logic [3:0]  flag_value
);
    typedef enum logic [5:0] {
        ILLEGAL, ADDV, SUBV, NEG_OP, NEGC, DT, CMP_PZ, CMP_PL, CMP_STR,
        DIV0U, DIV0S, DIV1, SETS, CLRS,
        EXTUB, EXTUW, EXTSB, EXTSW, SWAPB, SWAPW, XTRCT,
        TSTI, ANDI, XORI, ORI, ROTL, ROTR, ROTCL, ROTCR,
        SHLL2, SHLR2, SHLL8, SHLR8, SHLL16, SHLR16, SHAD, SHLD
    } kind_t;

    kind_t decoded, kind;
    logic is_m, is_q, is_t;
    logic divide_step, negate, negate_with_carry, fixed_subtract;
    logic subtract, carry_in;
    logic [31:0] left_add, right_add;
    logic unused_low_bit, unused_high_bit;
    logic [16:0] low_add, low_saved, high_add;
    logic [15:0] high_left, high_right;
    logic [32:0] sum;
    logic divide_q;
    // SHAD and SHLD shift by the low five count bits, selecting
    // bits 63:32 for a negative count (including a shift by -32).
    // Both halves use the same one-hot factor, so their shifted bits
    // never overlap. Only SHAD sign-extends the upper half.
    wire [15:0] shift_factor = 16'b1 << rhs[3:0];
    wire signed [16:0] shift_input = {kind == SHAD && lhs[31], lhs[31:16]};
    (* multstyle = "dsp" *) logic [31:0] shift_low;
    (* multstyle = "dsp" *) logic signed [31:0] shift_high;
    logic [1:0] shift_window;
    wire [47:0] shift_partial = {16'b0, shift_low} | {shift_high, 16'b0};
    logic [31:0] shifted_value;
    always_comb case (shift_window)
        2'd0: shifted_value = shift_partial[31:0];
        2'd1: shifted_value = {shift_partial[15:0], 16'b0};
        2'd2: shifted_value = {{16{shift_partial[47]}}, shift_partial[47:32]};
        default: shifted_value = shift_partial[47:16];
    endcase

    always_comb begin
        casez (instruction)
            16'h3??f: decoded = ADDV;
            16'h3??b: decoded = SUBV;
            16'h6??b: decoded = NEG_OP;
            16'h6??a: decoded = NEGC;
            16'h4?10: decoded = DT;
            16'h4?11: decoded = CMP_PZ;
            16'h4?15: decoded = CMP_PL;
            16'h2??c: decoded = CMP_STR;
            16'h0019: decoded = DIV0U;
            16'h2??7: decoded = DIV0S;
            16'h3??4: decoded = DIV1;
            16'h0058: decoded = SETS;
            16'h0048: decoded = CLRS;
            16'h6??c: decoded = EXTUB;
            16'h6??d: decoded = EXTUW;
            16'h6??e: decoded = EXTSB;
            16'h6??f: decoded = EXTSW;
            16'h6??8: decoded = SWAPB;
            16'h6??9: decoded = SWAPW;
            16'h2??d: decoded = XTRCT;
            16'hc8??: decoded = TSTI;
            16'hc9??: decoded = ANDI;
            16'hca??: decoded = XORI;
            16'hcb??: decoded = ORI;
            16'h4?04: decoded = ROTL;
            16'h4?05: decoded = ROTR;
            16'h4?24: decoded = ROTCL;
            16'h4?25: decoded = ROTCR;
            16'h4?08: decoded = SHLL2;
            16'h4?09: decoded = SHLR2;
            16'h4?18: decoded = SHLL8;
            16'h4?19: decoded = SHLR8;
            16'h4?28: decoded = SHLL16;
            16'h4?29: decoded = SHLR16;
            16'h4??c: decoded = SHAD;
            16'h4??d: decoded = SHLD;
            default: decoded = ILLEGAL;
        endcase
    end
    // The prospective decode may be canceled at retirement. Hold the
    // execution controls until a new operand capture replaces them.
    assign recognized = decoded != ILLEGAL;
    assign decode_dt = decoded == DT;
    // The core captures byte equality and masked zero for every execute.
    // These two direct instructions select those lanes at writeback.
    assign compare_bytes = kind == CMP_STR;
    assign test_immediate = kind == TSTI;
    assign use_r0 = instruction[15:10] == 6'b110010;
    always_ff @(posedge clk)
        if (capture) begin
            kind <= decoded;
            direct <= decoded inside {DT, CMP_PZ, CMP_PL, CMP_STR, EXTUB, EXTUW, EXTSB, EXTSW,
                                      SWAPB, SWAPW, XTRCT, TSTI, ANDI, XORI, ORI, ROTL, ROTR,
                                      ROTCL, ROTCR, SHLL2, SHLR2, SHLL8, SHLR8, SHLL16, SHLR16};
            // The carry setup needs only these opcode fragments, not the
            // encoded kind used by the result mux.
            divide_step <= (instruction & 16'hf00f) == 16'h3004;
            negate <= (instruction & 16'hf00e) == 16'h600a;
            negate_with_carry <= (instruction & 16'hf00f) == 16'h600a;
            fixed_subtract <= (instruction & 16'hf00f) == 16'h300b ||
                              (instruction & 16'hf00e) == 16'h600a;
        end

    assign is_m = flags[2];
    assign is_q = flags[1];
    assign is_t = flags[0];
    assign subtract = fixed_subtract || (divide_step && is_q == is_m);
    assign carry_in = subtract && !(negate_with_carry && is_t);
    assign left_add = divide_step ? {lhs[30:0], is_t} : negate ? 32'b0 : lhs;
    assign right_add = rhs ^ {32{subtract}};
    // Share the existing EXECUTE and INTEGER_RESULT clocks between the two
    // carry halves. The low extra bit injects carry without a second adder.
    assign {low_add, unused_low_bit} = {1'b0, left_add[15:0], carry_in} + {1'b0, right_add[15:0], 1'b1};
    always_ff @(posedge clk) begin
        if (execute) begin
            low_saved <= low_add;
            high_left <= left_add[31:16];
            high_right <= right_add[31:16];
            shift_low <= lhs[15:0] * shift_factor;
            shift_high <= shift_input * $signed({1'b0, shift_factor});
            shift_window <= {rhs[31], rhs[4]};
        end
    end
    assign {high_add, unused_high_bit} = {1'b0, high_left, low_saved[16]} + {1'b0, high_right, 1'b1};
    // The SH-4 subtraction flag indicates borrow, not the adder carry-out.
    assign sum = {high_add[16] ^ subtract, high_add[15:0], low_saved[15:0]};
    // DIV1 chooses addition/subtraction using the old Q and M, then derives
    // the new Q using the dividend sign and the carry or borrow of that step.
    assign divide_q = lhs[31] ^ sum[32] ^ is_m;


    always_comb begin
        result = 32'b0;
        write_gpr = 1'b1;
        flag_mask = 4'b0000;
        flag_value = 4'b0000;
        case (kind)
            // The main subtractor produces Rn-1 in parallel with this test.
            DT: begin
                flag_mask[0] = 1'b1;
                flag_value[0] = lhs == 32'd1;
            end
            ADDV, SUBV, NEGC: begin
                result = sum[31:0];
                flag_mask[0] = 1'b1;
                case (kind)
                    ADDV: flag_value[0] = lhs[31] == rhs[31] && result[31] != lhs[31];
                    SUBV: flag_value[0] = lhs[31] != rhs[31] && result[31] != lhs[31];
                    default: flag_value[0] = sum[32];
                endcase
            end
            NEG_OP: result = sum[31:0];
            CMP_PZ, CMP_PL, CMP_STR, TSTI: begin
                write_gpr = 1'b0;
                flag_mask[0] = 1'b1;
                case (kind)
                    CMP_PZ: flag_value[0] = !lhs[31];
                    CMP_PL: flag_value[0] = !lhs[31] && lhs != 0;
                    default: flag_value[0] = 1'b0;
                endcase
            end
            DIV0U, DIV0S: begin
                write_gpr = 1'b0;
                flag_mask = 4'b1101;
                if (kind == DIV0S)
                    flag_value = {rhs[31], lhs[31], 1'b0, lhs[31] ^ rhs[31]};
            end
            DIV1: begin
                result = sum[31:0];
                flag_mask = 4'b0101;
                flag_value = {1'b0, divide_q, 1'b0, divide_q == is_m};
            end
            SETS, CLRS: begin
                write_gpr = 1'b0;
                flag_mask[1] = 1'b1;
                flag_value[1] = kind == SETS;
            end
            EXTUB: result = {24'b0, rhs[7:0]};
            EXTUW: result = {16'b0, rhs[15:0]};
            EXTSB: result = {{24{rhs[7]}}, rhs[7:0]};
            EXTSW: result = {{16{rhs[15]}}, rhs[15:0]};
            SWAPB: result = {rhs[31:16], rhs[7:0], rhs[15:8]};
            SWAPW: result = {rhs[15:0], rhs[31:16]};
            XTRCT: result = {rhs[15:0], lhs[31:16]};
            ANDI: result = lhs & rhs;
            XORI: result = lhs ^ rhs;
            ORI: result = lhs | rhs;
            ROTL, ROTCL: begin
                result = {lhs[30:0], kind == ROTCL ? is_t : lhs[31]};
                flag_mask[0] = 1'b1;
                flag_value[0] = lhs[31];
            end
            ROTR, ROTCR: begin
                result = {kind == ROTCR ? is_t : lhs[0], lhs[31:1]};
                flag_mask[0] = 1'b1;
                flag_value[0] = lhs[0];
            end
            SHLL2: result = lhs << 2;
            SHLR2: result = lhs >> 2;
            SHLL8: result = lhs << 8;
            SHLR8: result = lhs >> 8;
            SHLL16: result = lhs << 16;
            SHLR16: result = lhs >> 16;
            SHAD, SHLD: result = shifted_value;
            default: write_gpr = 1'b0;
        endcase
    end
endmodule

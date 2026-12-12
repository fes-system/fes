// SPDX-License-Identifier: MIT

// One-bit iteration for the six rotate/shift operations, plus RCR.
// A zero count is handled by the EU. Report which flags this operation
// defines so rotations do not clobber status, and OF stays unchanged if
// architecturally undefined.
module fes_286_shift (
    input  wire        clk, reset, enable, start, word_access, carry_in,
    input  wire [2:0]  operation,
    input  wire [4:0]  count,
    input  wire [15:0] operand,
    output logic       busy, done,
    output logic [15:0] result,
    output logic [5:0] flags, flag_mask // OF SF ZF AF PF CF
);
    logic wide, single, orig_sign, carry;
    logic [2:0] op;
    logic [4:0] remaining;
    logic [15:0] value, shifted;
    wire sign = wide ? value[15] : value[7];
    wire left = !op[0];
    wire shift_carry = left ? sign : value[0];
    logic input_bit;
    wire new_sign = wide ? shifted[15] : shifted[7];
    wire next_of = left ? new_sign ^ shift_carry :
                   op == 3'd5 ? orig_sign : op == 3'd7 ? 1'b0 :
                   new_sign ^ (wide ? shifted[14] : shifted[6]);

    always_comb begin
        case (op)
            0, 1: input_bit = shift_carry; // ROL, ROR
            2, 3: input_bit = carry;       // RCL, RCR
            7: input_bit = sign;          // SAR
            default: input_bit = 0;
        endcase
        if (wide)
            shifted = left ? {value[14:0], input_bit} : {input_bit, value[15:1]};
        else
            shifted = left ? {8'd0, value[6:0], input_bit} : {8'd0, input_bit, value[7:1]};
    end

    always_ff @(posedge clk) begin
        if (reset) begin
            busy <= 0;
            done <= 0;
            result <= 0;
            flags <= 0;
            flag_mask <= 0;
            wide <= 0;
            single <= 0;
            orig_sign <= 0;
            carry <= 0;
            op <= 0;
            remaining <= 0;
            value <= 0;
        end else if (enable) begin
            done <= 0;
            if (start && !busy) begin
                wide <= word_access;
                single <= count == 1;
                orig_sign <= word_access ? operand[15] : operand[7];
                carry <= carry_in;
                op <= operation;
                remaining <= count;
                value <= operand;
                busy <= 1;
            end else if (busy) begin
                carry <= shift_carry;
                value <= shifted;
                remaining <= remaining - 1'd1;
                if (remaining == 1) begin
                    result <= shifted;
                    flags <= {next_of, new_sign, shifted == 0, 1'b0, ~^shifted[7:0], shift_carry};
                    flag_mask <= {single, (op[2] ? 4'b1101 : 4'd0), 1'b1};
                    busy <= 0;
                    done <= 1;
                end
            end
        end
    end
endmodule

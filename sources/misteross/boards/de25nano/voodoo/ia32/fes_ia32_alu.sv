// SPDX-License-Identifier: GPL-3.0-or-later
module fes_ia32_alu (
    input fes_ia32_pkg::operation_t op,
    input fes_ia32_pkg::width_t width,
    input logic [31:0] lhs, rhs,
    input logic [4:0] shrd_count,
    input logic [5:0] flags,
    output logic [31:0] result,
    output logic [5:0] next_flags
);
    import fes_ia32_pkg::*;
    // Packed flags in the order O S Z A P C.
    wire subtract = op == SUB || op == SBB || op == CMP || op == NEG || op == DEC;
    wire carry_in = flags[0] && (op == ADC || op == SBB);
    wire [31:0] a = op == NEG ? 0 : narrow(lhs,width);
    wire [31:0] b = op == INC || op == DEC ? 32'd1 : narrow(op == NEG ? lhs : rhs,width);
    wire [32:0] sum = {1'b0,a} + {1'b0,b ^ {32{subtract}}} + {32'd0,carry_in ^ subtract};
    function automatic logic signbit(input logic [31:0] v, input width_t size);
        return size == BYTE ? v[7] : size == WORD ? v[15] : v[31];
    endfunction
    logic [31:0] raw;
    logic [4:0] count;
    logic sign_out, overflow, carry, adjust, set_flags;
    logic [63:0] shift_pair;
    logic [32:0] shifted_left;
    always_comb begin
        set_flags = 1;
        overflow = 0;
        adjust = 0;
        carry = 0;
        count = op == SHRD ? shrd_count : rhs[4:0];
        shift_pair = {op == SHRD ? rhs : {32{op == SAR && signbit(lhs,width)}},lhs};
        if (op == SAR && width == WORD) shift_pair[31:16] = {16{lhs[15]}};
        shifted_left = {1'b0,lhs} << count;
        case (op)
            ADD,ADC,SUB,SBB,CMP,INC,DEC,NEG: begin
                raw = sum[31:0];
                overflow = (signbit(a,width) ^ signbit(raw,width)) &&
                           ((signbit(a,width) ^ signbit(b,width)) == subtract);
                adjust = a[4] ^ b[4] ^ sum[4];
                // Narrow operands are zero extended. The next bit is the
                // carry on addition or the sign of a negative difference.
                carry = op == INC || op == DEC ? flags[0] :
                        width == BYTE ? sum[8] : width == WORD ? sum[16] : sum[32] ^ subtract;
            end
            ANDD, TEST: raw = a & b;
            ORR: raw = a | b;
            XORR: raw = a ^ b;
            SHL, SHR, SAR, SHRD: begin
                set_flags = count != 0;
                raw = op == SHL ? shifted_left[31:0] : 32'(shift_pair >> count);
                carry = op == SHL ? (width == WORD ? shifted_left[16] : shifted_left[32]) :
                        shift_pair[{1'b0,count-1'b1}];
                overflow = signbit(raw,width) ^ (op == SHL ? carry : signbit(lhs,width));
            end
            default: begin raw = ~lhs; set_flags = 0; end
        endcase
        result = narrow(raw,width);
        sign_out = signbit(result,width);
        next_flags = set_flags ? {overflow,sign_out,result == 0,adjust,~^result[7:0],carry} : flags;
    end
endmodule

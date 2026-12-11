// SPDX-License-Identifier: MIT

// 286 group-1 integer operations. Operation encoding follows the ISA's
// ADD/OR/ADC/SBB/AND/SUB/XOR/CMP order. Only these six FLAGS bits are written.
module fes_286_alu (
    input  wire [2:0]  operation,
    input  wire        word_access, carry_in,
    input  wire [15:0] lhs, rhs,
    output logic [15:0] result,
    output wire [5:0]  flags // OF SF ZF AF PF CF
);
    localparam logic [2:0] ADD=0, OR=1, ADC=2, SBB=3, AND=4, SUB=5, XOR=6, CMP=7;
    wire arithmetic = operation inside {ADD, ADC, SBB, SUB, CMP};
    wire subtract = operation inside {SBB, SUB, CMP};
    wire extra = carry_in && (operation == ADC || operation == SBB);
    wire [15:0] a = word_access ? lhs : {8'd0, lhs[7:0]};
    wire [15:0] b = word_access ? rhs : {8'd0, rhs[7:0]};
    wire [16:0] math_value = subtract ? ({1'b0, a} - {1'b0, b} - 17'(extra)) :
                                        ({1'b0, a} + {1'b0, b} + 17'(extra));
    wire lhs_sign = word_access ? a[15] : a[7];
    wire rhs_sign = word_access ? b[15] : b[7];
    wire res_sign = word_access ? result[15] : result[7];

    always_comb begin
        case (operation)
            OR: result = a | b;
            AND: result = a & b;
            XOR: result = a ^ b;
            default: result = word_access ? math_value[15:0] : {8'd0, math_value[7:0]};
        endcase
    end

    wire overflow = arithmetic && (lhs_sign ^ res_sign) && ((lhs_sign ^ rhs_sign) == subtract);
    wire auxiliary = arithmetic && (a[4] ^ b[4] ^ result[4]);
    wire carry_out = arithmetic && (word_access ? math_value[16] : math_value[8]);
    assign flags = {overflow, res_sign, result == 0, auxiliary, ~^result[7:0], carry_out};
endmodule

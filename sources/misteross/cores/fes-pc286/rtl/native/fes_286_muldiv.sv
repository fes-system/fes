// SPDX-License-Identifier: MIT

// 286 MUL/DIV with a shared magnitude datapath for the signed forms.
// The EU owns architectural commit and divide-error delivery.
module fes_286_muldiv (
    input  wire        clk, reset, enable, start, divide, word_access, signed_operands,
    input  wire [15:0] ax_in, dx_in, operand,
    output logic       busy, done, divide_error, carry_out,
    output logic [5:0] fault_flags,
    output logic [15:0] ax_out, dx_out
);
    logic dividing, wide, signed_op, negative_result, negative_remainder, finite_divide, unsigned_overflow;
    logic [4:0] ticks;
    logic [31:0] accum, multiplicand;
    logic [15:0] multiplier, divisor, quotient, remainder;

    wire [31:0] sum = accum + (multiplier[0] ? multiplicand : 32'd0);
    wire [16:0] full_shift = {remainder, quotient[15]};
    // Signed overflow wraps at the operand width. Unsigned overflow has
    // one additional bit in the trial subtraction.
    wire [16:0] shifted = finite_divide ? (wide ? {1'b0, full_shift[15:0]} : {9'd0, full_shift[7:0]}) :
                          unsigned_overflow && !wide ? {8'd0, full_shift[8:0]} : full_shift;
    wire quotient_bit = shifted >= {1'b0, divisor};
    wire [16:0] trial_difference = shifted - {1'b0, divisor};
    wire [16:0] next_remainder = quotient_bit ? trial_difference : shifted;
    wire [15:0] next_quotient = {quotient[14:0], quotient_bit};
    wire [31:0] raw_dividend = {dx_in, ax_in};
    wire dividend_negative = signed_operands && (word_access ? dx_in[15] : ax_in[15]);
    wire accumulator_negative = signed_operands && (word_access ? ax_in[15] : ax_in[7]);
    wire operand_negative = signed_operands && (word_access ? operand[15] : operand[7]);
    wire [31:0] dividend_abs = dividend_negative ? 32'd0 - raw_dividend : raw_dividend;
    wire [15:0] accumulator_abs = accumulator_negative ? 16'd0 - ax_in : ax_in;
    wire [15:0] operand_abs = operand_negative ? 16'd0 - operand : operand;
    wire [15:0] dividend_high = word_access ? dividend_abs[31:16] : {8'd0, dividend_abs[15:8]};
    wire [15:0] divisor_in = word_access ? operand_abs : {8'd0, operand_abs[7:0]};
    wire zero_divisor = divisor_in == 0;
    wire [15:0] zero_remainder = signed_operands ? ax_in : {dx_in[0], ax_in[15:1]};
    wire high_overflow = dividend_high >= divisor_in;
    wire check_overflow = divide && signed_operands && high_overflow && !zero_divisor;
    wire early_divide_error = divide && zero_divisor;
    wire check_unsigned_overflow = divide && !signed_operands && high_overflow && !zero_divisor;
    wire [31:0] finite_dividend = dividend_negative ? ~raw_dividend : raw_dividend;
    wire [31:0] starting_dividend = check_overflow ? finite_dividend : dividend_abs;
    wire [31:0] product = negative_result ? 32'd0 - sum : sum;
    wire [15:0] quotient_out = negative_result ? 16'd0 - next_quotient : next_quotient;
    wire [15:0] remainder_out = negative_remainder ? 16'd0 - next_remainder[15:0] : next_remainder[15:0];
    wire [15:0] signed_quotient_limit = (wide ? 16'h7fff : 16'h007f) + 16'(negative_result);

    // On the Harris part, an overflowing negative byte IDIV can finish
    // with AL=80h. The eight divider steps wrap the partial remainder at
    // eight bits. The initial high-part overflow sets the first quotient
    // bit. Restoring a negative dividend's remainder can then invalidate
    // an 80h quotient if it requires one more subtraction.
    wire [15:0] restored_remainder = next_remainder[15:0] + 16'(negative_remainder);
    wire [15:0] finite_residual = wide ? restored_remainder : {8'd0, restored_remainder[7:0]};
    wire finite_needs_subtraction = finite_residual == divisor;
    wire finite_minimum_quotient = next_quotient[7:0] == 8'h80 && !finite_needs_subtraction;
    wire [15:0] finite_remainder = finite_needs_subtraction ? 16'd0 :
                            (negative_remainder ? 16'd0 - finite_residual : finite_residual);

    wire [15:0] signed_divide_remainder = finite_divide ? finite_remainder : remainder_out;
    wire signed_divide_carry = (negative_result == negative_remainder) ^
                               (finite_divide && next_remainder >= {1'b0, divisor});
    wire trial_sign = wide ? shifted[15] : shifted[7];
    wire divisor_sign = wide ? divisor[15] : divisor[7];
    wire difference_sign = wide ? trial_difference[15] : trial_difference[7];
    wire difference_overflow = (trial_sign ^ divisor_sign) && (trial_sign ^ difference_sign);
    wire difference_aux = shifted[4] ^ divisor[4] ^ trial_difference[4];
    wire difference_carry = wide ? shifted[16] ^ trial_difference[16] : shifted[8] ^ trial_difference[8];

    function automatic [5:0] result_flags(input logic word_result, input logic [15:0] value,
                                          input logic carry, auxiliary, overflow);
        return {overflow, word_result ? value[15] : value[7],
                word_result ? value == 0 : value[7:0] == 0, auxiliary, ~^value[7:0], carry};
    endfunction

    always_ff @(posedge clk) begin
        if (reset) begin
            busy <= 0;
            done <= 0;
            divide_error <= 0;
            carry_out <= 0;
            fault_flags <= 0;
            ax_out <= 0;
            dx_out <= 0;
            dividing <= 0;
            wide <= 0;
            signed_op <= 0;
            negative_result <= 0;
            negative_remainder <= 0;
            finite_divide <= 0;
            unsigned_overflow <= 0;
            ticks <= 0;
            accum <= 0;
            multiplicand <= 0;
            multiplier <= 0;
            divisor <= 0;
            quotient <= 0;
            remainder <= 0;
        end else if (enable) begin
            done <= 0;
            if (start && !busy) begin
                dividing <= divide;
                wide <= word_access;
                signed_op <= signed_operands;
                negative_result <= (divide ? dividend_negative : accumulator_negative) ^ operand_negative;
                negative_remainder <= dividend_negative;
                finite_divide <= check_overflow;
                unsigned_overflow <= check_unsigned_overflow;
                ticks <= word_access ? 5'd16 : 5'd8;
                accum <= 0;
                multiplicand <= word_access ? {16'd0, accumulator_abs} : {24'd0, accumulator_abs[7:0]};
                multiplier <= divisor_in;
                divisor <= divisor_in;
                quotient <= word_access ? starting_dividend[15:0] : {starting_dividend[7:0], 8'd0};
                remainder <= check_unsigned_overflow ? dividend_high - divisor_in :
                             word_access ? starting_dividend[31:16] : {8'd0, starting_dividend[15:8]};
                if (early_divide_error)
                    fault_flags <= result_flags(word_access, zero_remainder, 0, signed_operands, 0);
                divide_error <= early_divide_error;
                busy <= !early_divide_error;
                done <= early_divide_error;
            end else if (busy) begin
                if (dividing) begin
                    quotient <= next_quotient;
                    remainder <= next_remainder[15:0];
                end else begin
                    accum <= sum;
                    multiplier <= multiplier >> 1;
                    multiplicand <= multiplicand << 1;
                end
                ticks <= ticks - 1'd1;
                // Unsigned overflow starts with the high half reduced by
                // one divisor. The penultimate subtraction supplies the
                // 286 status flags for the exception frame.
                if (dividing && unsigned_overflow && ticks == 2)
                    fault_flags <= result_flags(wide, trial_difference[15:0], difference_carry,
                                                difference_aux, difference_overflow);
                if (ticks == 1) begin
                    busy <= 0;
                    done <= 1;
                    if (dividing) begin
                        if (signed_op)
                            fault_flags <= result_flags(wide, signed_divide_remainder, signed_divide_carry,
                                                        1, signed_divide_carry);
                        divide_error <= unsigned_overflow || (finite_divide ? wide || !negative_result || !finite_minimum_quotient :
                                        signed_op && next_quotient > signed_quotient_limit);
                        // CF and OF are undefined by Intel. On the Harris
                        // part, DIV reports a rejected final subtraction
                        // or a carry out of the shift. IDIV sets both when
                        // the original divisor was positive.
                        carry_out <= signed_op ? signed_divide_carry :
                                     !quotient_bit || (wide ? shifted[16] : shifted[8]);
                        ax_out <= wide ? quotient_out :
                                  finite_divide ? {finite_remainder[7:0], 8'h80} :
                                  {remainder_out[7:0], quotient_out[7:0]};
                        dx_out <= finite_divide ? finite_remainder : remainder_out;
                    end else begin
                        ax_out <= product[15:0];
                        dx_out <= product[31:16];
                        if (signed_op)
                            carry_out <= wide ? product[31:16] != {16{product[15]}} :
                                               product[15:8] != {8{product[7]}};
                        else carry_out <= wide ? |product[31:16] : |product[15:8];
                    end
                end
            end
        end
    end
endmodule

// SPDX-License-Identifier: MIT

// 286 MUL/DIV with a shared magnitude datapath for the signed forms.
// The EU owns architectural commit and divide-error delivery.
module fes_286_muldiv (
    input  wire        clk, reset, enable, start, divide, word_access, signed_operands,
    input  wire [15:0] ax_in, dx_in, operand,
    output logic       busy, done, divide_error, carry_out,
    output logic [15:0] ax_out, dx_out
);
    logic dividing, wide, signed_op, negative_result, negative_remainder, finite_byte_divide;
    logic [4:0] ticks;
    logic [31:0] accum, multiplicand;
    logic [15:0] multiplier, divisor, quotient, remainder;

    wire [31:0] sum = accum + (multiplier[0] ? multiplicand : 32'd0);
    wire [16:0] shifted = {finite_byte_divide ? 9'd0 : remainder[15:7], remainder[6:0], quotient[15]};
    wire quotient_bit = shifted >= {1'b0, divisor};
    wire [15:0] next_remainder = quotient_bit ? 16'(shifted - {1'b0, divisor}) : shifted[15:0];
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
    wire high_overflow = dividend_high >= divisor_in;
    wire signed_negative_quotient = dividend_negative ^ operand_negative;
    wire check_byte_overflow = divide && !word_access && signed_negative_quotient &&
                               high_overflow && divisor_in != 0;
    wire early_divide_error = divide && high_overflow && !check_byte_overflow;
    wire [15:0] finite_dividend = dividend_negative ? ~ax_in : ax_in;
    wire [31:0] product = negative_result ? 32'd0 - sum : sum;
    wire [15:0] quotient_out = negative_result ? 16'd0 - next_quotient : next_quotient;
    wire [15:0] remainder_out = negative_remainder ? 16'd0 - next_remainder : next_remainder;
    wire [15:0] signed_quotient_limit = (wide ? 16'h7fff : 16'h007f) + 16'(negative_result);

    // On the Harris part, an overflowing negative byte IDIV can finish
    // with AL=80h. The eight divider steps wrap the partial remainder at
    // eight bits. The initial high-part overflow sets the first quotient
    // bit. Restoring a negative dividend's remainder can then invalidate
    // an 80h quotient if it requires one more subtraction.
    wire [7:0] restored_remainder = next_remainder[7:0] + 8'(negative_remainder);
    wire finite_minimum_quotient = next_quotient[7:0] == 8'h80 && restored_remainder != divisor[7:0];
    wire [7:0] finite_remainder = negative_remainder ? ~next_remainder[7:0] : next_remainder[7:0];

    always_ff @(posedge clk) begin
        if (reset) begin
            busy <= 0;
            done <= 0;
            divide_error <= 0;
            carry_out <= 0;
            ax_out <= 0;
            dx_out <= 0;
            dividing <= 0;
            wide <= 0;
            signed_op <= 0;
            negative_result <= 0;
            negative_remainder <= 0;
            finite_byte_divide <= 0;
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
                finite_byte_divide <= check_byte_overflow;
                ticks <= word_access ? 5'd16 : 5'd8;
                accum <= 0;
                multiplicand <= word_access ? {16'd0, accumulator_abs} : {24'd0, accumulator_abs[7:0]};
                multiplier <= divisor_in;
                divisor <= divisor_in;
                quotient <= word_access ? dividend_abs[15:0] :
                            {check_byte_overflow ? finite_dividend[7:0] : dividend_abs[7:0], 8'd0};
                remainder <= check_byte_overflow ? {8'd0, finite_dividend[15:8]} : dividend_high;
                divide_error <= early_divide_error;
                busy <= !early_divide_error;
                done <= early_divide_error;
            end else if (busy) begin
                if (dividing) begin
                    quotient <= next_quotient;
                    remainder <= next_remainder;
                end else begin
                    accum <= sum;
                    multiplier <= multiplier >> 1;
                    multiplicand <= multiplicand << 1;
                end
                ticks <= ticks - 1'd1;
                if (ticks == 1) begin
                    busy <= 0;
                    done <= 1;
                    if (dividing) begin
                        divide_error <= finite_byte_divide ? !finite_minimum_quotient :
                                        signed_op && next_quotient > signed_quotient_limit;
                        // CF and OF are undefined by Intel. On the Harris
                        // part, DIV reports a rejected final subtraction
                        // or a carry out of the shift. IDIV sets both when
                        // the original divisor was positive.
                        carry_out <= signed_op ? negative_result == negative_remainder :
                                     !quotient_bit || (wide ? shifted[16] : shifted[8]);
                        ax_out <= wide ? quotient_out :
                                  finite_byte_divide ? {finite_remainder, 8'h80} :
                                  {remainder_out[7:0], quotient_out[7:0]};
                        dx_out <= remainder_out;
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

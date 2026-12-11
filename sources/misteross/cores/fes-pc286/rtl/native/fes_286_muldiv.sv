// SPDX-License-Identifier: MIT

// Unsigned 286 MUL/DIV. A bit-serial datapath avoids inferring a wide divider.
// The EU owns architectural commit and divide-error delivery.
module fes_286_muldiv (
    input  wire        clk, reset, start, divide, word_access,
    input  wire [15:0] ax_in, dx_in, operand,
    output logic       busy, done, divide_error, mul_high,
    output logic [15:0] ax_out, dx_out
);
    logic dividing, wide;
    logic [4:0] ticks;
    logic [31:0] accum, multiplicand;
    logic [15:0] multiplier, divisor, quotient, remainder;

    wire [31:0] sum = accum + (multiplier[0] ? multiplicand : 32'd0);
    wire [16:0] shifted = {remainder, quotient[15]};
    wire quotient_bit = shifted >= {1'b0, divisor};
    wire [15:0] next_remainder = quotient_bit ? 16'(shifted - {1'b0, divisor}) : shifted[15:0];
    wire [15:0] next_quotient = {quotient[14:0], quotient_bit};
    wire [15:0] dividend_high = word_access ? dx_in : {8'd0, ax_in[15:8]};
    wire [15:0] divisor_in = word_access ? operand : {8'd0, operand[7:0]};

    always_ff @(posedge clk) begin
        if (reset) begin
            busy <= 0;
            done <= 0;
            divide_error <= 0;
            mul_high <= 0;
            ax_out <= 0;
            dx_out <= 0;
            dividing <= 0;
            wide <= 0;
            ticks <= 0;
            accum <= 0;
            multiplicand <= 0;
            multiplier <= 0;
            divisor <= 0;
            quotient <= 0;
            remainder <= 0;
        end else begin
            done <= 0;
            if (start && !busy) begin
                dividing <= divide;
                wide <= word_access;
                ticks <= word_access ? 5'd16 : 5'd8;
                accum <= 0;
                multiplicand <= word_access ? {16'd0, ax_in} : {24'd0, ax_in[7:0]};
                multiplier <= divisor_in;
                divisor <= divisor_in;
                quotient <= word_access ? ax_in : {ax_in[7:0], 8'd0};
                remainder <= dividend_high;
                // This covers zero divisors as well as quotient overflow.
                divide_error <= divide && dividend_high >= divisor_in;
                busy <= !(divide && dividend_high >= divisor_in);
                done <= divide && dividend_high >= divisor_in;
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
                        ax_out <= wide ? next_quotient : {next_remainder[7:0], next_quotient[7:0]};
                        dx_out <= next_remainder;
                    end else begin
                        ax_out <= sum[15:0];
                        dx_out <= sum[31:16];
                        mul_high <= wide ? |sum[31:16] : |sum[15:8];
                    end
                end
            end
        end
    end
endmodule

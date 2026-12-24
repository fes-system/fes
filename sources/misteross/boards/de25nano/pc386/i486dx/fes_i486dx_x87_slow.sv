// SPDX-License-Identifier: MIT
// The i486DX's slow DIV/SQRT lane (DE25 only; boards/de25nano/pc386/i486dx):
// forked from cores/fes-common/rtl/i386/fes_x87_slow.sv (sha256
// 9a486e57ca167d8a81226f6327378e03e2b55916b381ceabca84d9981c9fed31).
//
// Change from upstream: OP_DIV runs a parallel radix-4 restoring step (2 bits
// per cycle using 4*R - {b, 2*b, 3*b}, with divisor3 = 3*b registered on the
// starting cycle), halving 64-bit FDIV latency from 66 cycles to 34 cycles
// (PC=10: 55 -> 28, PC=00: 26 -> 14) with identical exact remainder and sticky
// bit. FSQRT keeps the upstream 1-bit restoring recurrence sharing the same
// 69-bit subtractor.
module fes_i486dx_x87_slow (
    input  logic clk,
    input  logic reset,
    input  logic flush,
    input  logic in_valid,
    output logic in_ready,
    input  fes_x87_pkg::request_t req,
    output logic out_valid,
    input  logic out_ready,
    output fes_x87_pkg::raw_t res
);
    import fes_x87_pkg::*;

    logic busy, starting, square_root;
    logic [6:0] remaining;
    logic [63:0] divisor;
    logic [65:0] divisor3;
    logic [65:0] digits, radicand;
    logic [66:0] remainder;
    logic [67:0] subtract_left, subtract_right, next_remainder;
    logic [68:0] difference;
    logic [65:0] div_d2;
    logic [66:0] div_d3;
    logic [63:0] div_next_rem;
    logic [65:0] div_next_digits;
    logic [1:0]  div_q2;
    logic        div_done;
    logic [65:0] next_digits;
    logic [65:0] aligned_digits;
    logic sticky;

    unpack_t a, b;
    raw_t setup_result;
    logic special_case;
    logic [6:0] digit_count;
    logic [64:0] initial_numerator, saved_numerator;
    logic exponent_odd;
    logic signed [17:0] unbiased;

    // Division keeps remainder < divisor (fits 64 bits after starting).
    // Radix-4 evaluates 4*R - b (shared 69-bit subtractor), 2*R - b (66-bit),
    // and 4*R - 3*b (67-bit) in parallel; when remaining == 1 (odd final bit
    // for PC=00 and PC=11), it commits the 1-bit step from div_d2.
    // Square root keeps remainder < 2*digits+1, so its pre-subtract remainder
    // fits 68 bits through digit 66.
    always_comb begin
        if (starting) begin
            subtract_left = {3'd0, saved_numerator};
            subtract_right = {4'd0, divisor};
        end else if (square_root) begin
            subtract_left = {remainder[65:0], radicand[65:64]};
            subtract_right = {digits, 2'b01};
        end else begin
            subtract_left = {2'b00, remainder[63:0], 2'b00};
            subtract_right = {4'd0, divisor};
        end
        difference = {1'b0, subtract_left} - {1'b0, subtract_right};
        div_d2 = {1'b0, remainder[63:0], 1'b0} - {2'b00, divisor};
        div_d3 = {1'b0, remainder[63:0], 2'b00} - {1'b0, divisor3};

        div_q2 = !div_d3[66] ? 2'b11
               : !div_d2[65] ? 2'b10
               : !difference[68] ? 2'b01
               : 2'b00;
        if (remaining == 7'd1) begin
            div_next_rem = div_d2[65] ? {remainder[62:0], 1'b0} : div_d2[63:0];
            div_next_digits = {digits[64:0], !div_d2[65]};
            div_done = 1'b1;
        end else begin
            div_next_rem = !div_d3[66] ? div_d3[63:0]
                         : !div_d2[65] ? {div_d2[62:0], 1'b0}
                         : !difference[68] ? difference[63:0]
                         : {remainder[61:0], 2'b00};
            div_next_digits = {digits[63:0], div_q2};
            div_done = (remaining == 7'd2);
        end

        if (square_root) begin
            next_remainder = difference[68] ? subtract_left : difference[67:0];
            next_digits = {digits[64:0], !difference[68]};
            sticky = (next_remainder != 0) || (radicand[63:0] != 0);
        end else begin
            next_remainder = {4'd0, div_next_rem};
            next_digits = div_next_digits;
            sticky = (div_next_rem != 64'd0);
        end

        // Fixed wiring for the three precisions avoids a general barrel shift.
        case (res.pc)
            2'b00: aligned_digits = {next_digits[25:0], 40'd0};
            2'b10: aligned_digits = {next_digits[54:0], 11'd0};
            default: aligned_digits = next_digits;
        endcase
    end

    always_comb begin
        // Common ingress has already registered normalization. Keeping its
        // leading-zero detector and barrel shifter outside this lane prevents
        // them from sharing a path with quotient ordering and subtraction.
        a = req.ua;
        b = req.ub;
        setup_result = '0;
        setup_result.slot = req.slot;
        setup_result.pc = req.pc;
        setup_result.rc = req.rc;
        setup_result.sign = a.sign ^ ((req.op == OP_SQRT) ? 1'b0 : b.sign);
        setup_result.flags[1] = a.is_denormal ||
                           ((req.op != OP_SQRT) && b.is_denormal);
        setup_result.exponent = a.exponent - b.exponent + 18'sd16383;
        special_case = 1'b1;
        setup_result.special = 1'b1;

        if (a.is_unsupported ||
            ((req.op != OP_SQRT) && b.is_unsupported)) begin
            setup_result.value = 80'hffffc000000000000000;
            setup_result.flags = 6'b000001;
        end else if (a.is_nan ||
                     ((req.op != OP_SQRT) && b.is_nan)) begin
            setup_result.value = nan_value_u(a, (req.op == OP_SQRT) ? a : b);
            setup_result.flags[0] = is_snan_u(a) ||
                                ((req.op != OP_SQRT) && is_snan_u(b));
            setup_result.flags[1] = 1'b0;
        end else if (req.op == OP_SQRT) begin
            if (a.sign && !a.is_zero) begin
                setup_result.value = 80'hffffc000000000000000;
                setup_result.flags = 6'b000001;
            end else if (a.is_inf || a.is_zero) begin
                setup_result.value = {a.sign, a.is_inf ? 15'h7fff : 15'd0, a.significand};
            end else begin
                special_case = 1'b0;
                setup_result.special = 1'b0;
            end
        end else if ((a.is_zero && b.is_zero) ||
                     (a.is_inf && b.is_inf)) begin
            setup_result.value = 80'hffffc000000000000000;
            setup_result.flags = 6'b000001;
        end else if (a.is_inf) begin
            setup_result.value = {setup_result.sign, 15'h7fff, 64'h8000000000000000};
        end else if (b.is_zero) begin
            setup_result.value = {setup_result.sign, 15'h7fff, 64'h8000000000000000};
            setup_result.flags = 6'b000100;
        end else if (a.is_zero || b.is_inf) begin
            setup_result.value = {setup_result.sign, 79'd0};
        end else begin
            special_case = 1'b0;
            setup_result.special = 1'b0;
        end

        // x87's reserved PC=01 is treated as extended precision.
        case (req.pc)
            2'b00: digit_count = 7'd26;
            2'b10: digit_count = 7'd55;
            default: digit_count = 7'd66;
        endcase
        initial_numerator = a.significand >= b.significand ?
                            {1'b0, a.significand} : {a.significand, 1'b0};
        unbiased = a.exponent - 18'sd16383;
        exponent_odd = unbiased[0];
        if (req.op == OP_SQRT)
            setup_result.exponent = (unbiased >>> 1) + 18'sd16383;
        else if (a.significand < b.significand)
            setup_result.exponent = setup_result.exponent - 18'sd1;
    end

    assign in_ready = !busy && !out_valid && !flush && !reset;

    always_ff @(posedge clk) begin
        if (reset || flush) begin
            busy <= 1'b0;
            starting <= 1'b0;
            out_valid <= 1'b0;
            // Operand and result bytes are overwritten before their validity
            // is asserted. Resetting only control avoids wide reset muxes.
        end else begin
            if (out_valid && out_ready)
                out_valid <= 1'b0;
            if (in_valid && in_ready) begin
                res <= setup_result;
                square_root <= req.op == OP_SQRT;
                if (special_case) begin
                    out_valid <= 1'b1;
                end else begin
                    busy <= 1'b1;
                    divisor <= b.significand;
                    starting <= req.op != OP_SQRT;
                    if (req.op == OP_SQRT) begin
                        // The omitted low 66 radicand bits are all zero.
                        // Odd unbiased exponent takes sqrt(2*significand).
                        radicand <= exponent_odd ? {a.significand, 2'b00} :
                                                  {1'b0, a.significand, 1'b0};
                        remainder <= '0;
                        digits <= '0;
                        remaining <= digit_count;
                    end else begin
                        // Register ordering/mux separately from subtraction.
                        // The next cycle reuses the recurrence subtractor to
                        // initialize remainder and computes 3*divisor; the
                        // quotient starts with 1.
                        saved_numerator <= initial_numerator;
                        digits <= 66'd1;
                        radicand <= '0;
                        remaining <= digit_count - 7'd1;
                    end
                end
            end else if (busy) begin
                if (starting) begin
                    remainder <= difference[66:0];
                    divisor3 <= {2'd0, divisor} + {1'd0, divisor, 1'b0};
                    starting <= 1'b0;
                end else if (square_root) begin
                    remainder <= next_remainder[66:0];
                    digits <= next_digits;
                    radicand <= {radicand[63:0], 2'b00};
                    remaining <= remaining - 7'd1;
                    if (remaining == 7'd1) begin
                        res.significand <= {aligned_digits, sticky};
                        out_valid <= 1'b1;
                        busy <= 1'b0;
                    end
                end else begin
                    remainder <= {3'b000, div_next_rem};
                    digits <= div_next_digits;
                    remaining <= (remaining == 7'd1) ? 7'd0 : (remaining - 7'd2);
                    if (div_done) begin
                        res.significand <= {aligned_digits, sticky};
                        out_valid <= 1'b1;
                        busy <= 1'b0;
                    end
                end
            end
        end
    end
endmodule

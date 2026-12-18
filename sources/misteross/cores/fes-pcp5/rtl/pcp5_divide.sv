// SPDX-License-Identifier: MIT
// DIV/IDIV: a double-width dividend, single-width quotient and remainder.
// One quotient bit per cycle. Accept start in IDLE; done qualifies all outputs.
module pcp5_divide (
    input logic clk, reset, start, signed_op,
    input logic [1:0] width, // 0: byte, 1: word, 2: dword
    input logic [63:0] dividend,
    input logic [31:0] divisor,
    output logic busy, done, fault,
    output logic [31:0] quotient, remainder
);
    typedef enum logic [2:0] {IDLE, MAGNITUDE, SEED, DIVIDE, FINISH} phase_t;
    phase_t phase;
    logic [1:0] size_q;
    logic signed_q, negative_dividend, negative_quotient;
    logic [63:0] numerator;
    logic [31:0] denominator, partial, qbits;
    logic [5:0] left;
    assign busy = phase != IDLE;

    logic [63:0] extended_numerator;
    logic [31:0] extended_denominator, high_half, aligned_low, mask;
    always_comb begin
        case (width)
            0: begin
                extended_numerator = {{48{signed_op && dividend[15]}},dividend[15:0]};
                extended_denominator = {{24{signed_op && divisor[7]}},divisor[7:0]};
            end
            1: begin
                extended_numerator = {{32{signed_op && dividend[31]}},dividend[31:0]};
                extended_denominator = {{16{signed_op && divisor[15]}},divisor[15:0]};
            end
            default: begin extended_numerator=dividend; extended_denominator=divisor; end
        endcase
        case (size_q)
            0: begin high_half={24'd0,numerator[15:8]}; aligned_low={numerator[7:0],24'd0}; mask=32'hff; end
            1: begin high_half={16'd0,numerator[31:16]}; aligned_low={numerator[15:0],16'd0}; mask=32'hffff; end
            default: begin high_half=numerator[63:32]; aligned_low=numerator[31:0]; mask=32'hffff_ffff; end
        endcase
    end

    // Before each step partial < denominator. After shifting in a bit,
    // subtracting the denominator at most once restores that invariant.
    wire [32:0] shifted = {partial,qbits[31]};
    wire [33:0] difference = {1'b0,shifted} - {2'b0,denominator};
    wire take_bit = !difference[33];
    // Two negators serve both ends: the operands' magnitudes, then the
    // quotient's and remainder's signs.
    wire [31:0] negated_low = -(phase == FINISH ? qbits : numerator[31:0]);
    wire [31:0] negated_divisor = -(phase == FINISH ? partial : denominator);
    wire [31:0] signed_limit = (mask >> 1) + 32'(negative_quotient);

    always_ff @(posedge clk) begin
        done <= 0;
        if (reset) begin
            phase <= IDLE;
            fault <= 0;
        end else case (phase)
            IDLE: if (start) begin
                numerator <= extended_numerator;
                denominator <= extended_denominator;
                negative_dividend <= signed_op && extended_numerator[63];
                negative_quotient <= signed_op && (extended_numerator[63] ^ extended_denominator[31]);
                signed_q <= signed_op;
                size_q <= width;
                phase <= MAGNITUDE;
            end
            MAGNITUDE: begin
                // Negate the halves concurrently. Carry enters the upper half
                // only when the original low half is zero.
                if (negative_dividend) numerator <= {~numerator[63:32] + 32'(numerator[31:0]==0), negated_low};
                if (signed_q && denominator[31]) denominator <= negated_divisor;
                phase <= SEED;
            end
            SEED: if (high_half >= denominator) begin
                // Includes a zero denominator and any quotient wider than N bits.
                fault <= 1;
                done <= 1;
                phase <= IDLE;
            end else begin
                partial <= high_half;
                qbits <= aligned_low;
                left <= size_q==0 ? 6'd8 : size_q==1 ? 6'd16 : 6'd32;
                phase <= DIVIDE;
            end
            DIVIDE: begin
                partial <= take_bit ? difference[31:0] : shifted[31:0];
                qbits <= {qbits[30:0],take_bit};
                left <= left-1'b1;
                if (left==1) phase <= FINISH;
            end
            FINISH: begin
                fault <= signed_q && qbits > signed_limit;
                quotient <= (negative_quotient ? negated_low : qbits) & mask;
                remainder <= (negative_dividend ? negated_divisor : partial) & mask;
                done <= 1;
                phase <= IDLE;
            end
            default: phase <= IDLE;
        endcase
    end
endmodule

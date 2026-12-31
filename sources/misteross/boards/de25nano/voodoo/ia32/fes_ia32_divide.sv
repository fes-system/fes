// SPDX-License-Identifier: GPL-3.0-or-later
// Double-width EDX:EAX dividend. Shift out zero quotient bytes before
// the two-bit recurrence. Short projected coordinates are common here.
module fes_ia32_divide (
    input logic clk, reset, start, signed_op,
    input logic [63:0] dividend,
    input logic [31:0] divisor,
    output logic busy, done, fault,
    output logic [31:0] quotient, remainder
);
    typedef enum logic [2:0] {IDLE, MAGNITUDE, ALIGN, RUN, FINISH} phase_t;
    phase_t phase;
    logic [63:0] pair;
    logic [31:0] den;
    logic [33:0] triple;
    logic neg_n, neg_d, signed_q;
    logic [4:0] left;
    assign busy = phase != IDLE;

    // The upper half holds a remainder smaller than den. Appending two
    // bits gives a value below 4*den. Select the largest fitting multiple.
    wire [33:0] partial = pair[63:30];
    wire [34:0] one = {1'b0,partial} - {3'd0,den};
    wire [34:0] two = {1'b0,partial} - {2'd0,den,1'b0};
    wire [34:0] three = {1'b0,partial} - {1'b0,triple};
    wire [1:0] digit = !three[34] ? 2'd3 : !two[34] ? 2'd2 : {1'b0,!one[34]};
    wire [31:0] reduced = !three[34] ? three[31:0] :
        !two[34] ? two[31:0] : !one[34] ? one[31:0] : partial[31:0];
    wire negative = neg_n ^ neg_d;

    always_ff @(posedge clk) begin
        done <= 0;
        case (phase)
            IDLE: if (start) begin
                pair <= dividend;
                den <= divisor;
                neg_n <= signed_op && dividend[63];
                neg_d <= signed_op && divisor[31];
                signed_q <= signed_op;
                fault <= 0;
                phase <= MAGNITUDE;
            end
            MAGNITUDE: begin
                if (neg_n) pair <= -pair;
                if (neg_d) den <= -den;
                phase <= ALIGN;
            end
            ALIGN: begin
                triple <= {2'd0,den} + {1'b0,den,1'b0};
                phase <= RUN;
                if (pair[63:32] >= den) begin
                    // Includes division by zero.
                    fault <= 1;
                    done <= 1;
                    phase <= IDLE;
                end else if (pair[63:8] < {24'd0,den}) begin
                    pair <= pair << 24;
                    left <= 4;
                end else if (pair[63:16] < {16'd0,den}) begin
                    pair <= pair << 16;
                    left <= 8;
                end else if (pair[63:24] < {8'd0,den}) begin
                    pair <= pair << 8;
                    left <= 12;
                end else left <= 16;
            end
            RUN: begin
                pair <= {reduced,pair[29:0],digit};
                left <= left - 1'b1;
                if (left == 1) phase <= FINISH;
            end
            FINISH: begin
                fault <= signed_q && pair[31] && (!negative || |pair[30:0]);
                quotient <= negative ? -pair[31:0] : pair[31:0];
                remainder <= neg_n ? -pair[63:32] : pair[63:32];
                done <= 1;
                phase <= IDLE;
            end
            default: phase <= IDLE;
        endcase
        // Abort through the control registers only. The next accepted
        // start replaces both operands and signs before use. Keeping reset
        // out of the datapath enables avoids gating the wide recurrence.
        if (reset) begin
            phase <= IDLE;
            done <= 0;
            fault <= 0;
        end
    end
    // synthesis translate_off
    logic was_reset;
    always_ff @(posedge clk) begin
        was_reset <= reset;
        if (was_reset) assert (!busy && !done && !fault);
    end
    always_ff @(posedge clk) if (!reset) begin
        if (start) assert (!busy);
        if (phase == RUN) assert (left != 0 && pair[63:32] < den);
    end
    // synthesis translate_on
endmodule

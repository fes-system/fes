// SPDX-License-Identifier: GPL-3.0-or-later
// Double-width EDX:EAX dividend. Skip leading zero quotient groups
// and generate one radix-eight digit on each remaining cycle.
module fes_ia32_divide (
    input logic clk, reset, start, signed_op,
    input logic [63:0] dividend,
    input logic [31:0] divisor,
    output logic busy, done, fault,
    output logic [31:0] quotient, remainder
);
    typedef enum logic [1:0] {IDLE, ALIGN, RUN, FINISH} phase_t;
    phase_t phase;
    // 32 remainder bits above 33 quotient bits. Padding the numerator
    // with one zero permits 11 identical steps. Reject overflow before
    // alignment, so the first of those quotient bits must stay zero.
    logic [64:0] pair;
    logic [31:0] den;
    logic [33:0] triple;
    logic [34:0] five, seven;
    logic neg_n, negative, signed_q;
    logic [3:0] left;
    assign busy = phase != IDLE;

    wire [34:0] multiple [8];
    assign multiple[0] = 0;
    assign multiple[1] = {3'b0,den};
    assign multiple[2] = {2'b0,den,1'b0};
    assign multiple[3] = {1'b0,triple};
    assign multiple[4] = {1'b0,den,2'b0};
    assign multiple[5] = five;
    assign multiple[6] = {triple,1'b0};
    assign multiple[7] = seven;
    // Appending three bits gives a value below 8*den. All candidates
    // subtract in parallel. Select the largest one without a borrow.
    wire [7:0] fits;
    wire [7:0] best = fits & ~(fits >> 1);
    wire [2:0] digit = {|(best & 8'hf0), |(best & 8'hcc), |(best & 8'haa)};
    wire [31:0] difference [8];
    for (genvar n=0; n<8; n++) begin : g_candidate
        wire [35:0] delta = {1'b0,pair[64:30]} - {1'b0,multiple[n]};
        assign fits[n] = !delta[35];
        assign difference[n] = delta[31:0] & {32{best[n]}};
        wire unused = ^delta[34:32];
    end
    logic [31:0] reduced;
    always_comb begin
        reduced = 0;
        for (int n=0; n<8; n++) reduced |= difference[n];
    end

    always_ff @(posedge clk) begin
        done <= 0;
        case (phase)
            IDLE: if (start) begin
                pair <= {1'b0,signed_op && dividend[63] ? -dividend : dividend};
                den <= signed_op && divisor[31] ? -divisor : divisor;
                neg_n <= signed_op && dividend[63];
                negative <= signed_op && (dividend[63] != divisor[31]);
                signed_q <= signed_op;
                fault <= 0;
                phase <= ALIGN;
            end
            ALIGN: begin
                triple <= {2'b0,den} + {1'b0,den,1'b0};
                five <= {3'b0,den} + {1'b0,den,2'b0};
                seven <= {den,3'b0} - {3'b0,den};
                phase <= RUN;
                if (pair[63:32] >= den) begin
                    // Includes division by zero.
                    fault <= 1;
                    done <= 1;
                    phase <= IDLE;
                end else if (pair[63:3] < {29'd0,den}) begin
                    pair <= pair << 30;
                    left <= 1;
                end else if (pair[63:9] < {23'd0,den}) begin
                    pair <= pair << 24;
                    left <= 3;
                end else if (pair[63:15] < {17'd0,den}) begin
                    pair <= pair << 18;
                    left <= 5;
                end else if (pair[63:21] < {11'd0,den}) begin
                    pair <= pair << 12;
                    left <= 7;
                end else if (pair[63:27] < {5'd0,den}) begin
                    pair <= pair << 6;
                    left <= 9;
                end else left <= 11;
            end
            RUN: begin
                pair <= {reduced,pair[29:0],digit};
                left <= left - 1'b1;
                if (left == 1) phase <= FINISH;
            end
            FINISH: begin
                fault <= signed_q && pair[31] && (!negative || |pair[30:0]);
                quotient <= negative ? -pair[31:0] : pair[31:0];
                remainder <= neg_n ? -pair[64:33] : pair[64:33];
                done <= 1;
                phase <= IDLE;
            end
        endcase
        // Every start replaces both operands and signs. Keep the wide
        // datapath independent of reset, including an aborted last step.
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
        if (phase == RUN) begin
            assert (left != 0 && pair[64:33] < den);
            assert ($onehot(best) && reduced < den);
        end
        if (phase == FINISH) assert (!pair[32]);
    end
    // synthesis translate_on
endmodule

// SPDX-License-Identifier: GPL-3.0-or-later
// FES 68000: multiply and divide.
//
// Bit-serial, one action per 2-clock microcycle, so the data dependent run
// times of the 68000 follow from the algorithm. The caller pulses "step" once
// per microcycle; the microcycle in which "busy" is low is the last one.
//   MULU, MULS  17 + n microcycles, n = added partial products
//   DIVU        3 on overflow, else 36 to 66 (load cycle included)
//   DIVS        6 or 7 on overflow, else 58 to 76 (load cycle included)
module m68000_muldiv (
    input  logic        clk,
    input  logic        rst,
    input  logic        load_mul,
    input  logic        load_div,
    input  logic        step,
    input  logic        is_signed,
    input  logic [15:0] src,
    input  logic [31:0] dst,
    output logic        busy,
    output logic [31:0] result,
    output logic        overflow,
    output logic [3:0]  nzvc
);
    typedef enum logic [2:0] { S_IDLE, S_MUL, S_CHECK, S_ITER, S_END } state_t;
    state_t      state;
    logic        div;           // current operation is a divide
    logic [2:0]  pause;         // microcycles until the next action
    logic [4:0]  count;         // bits left
    logic [16:0] hi;            // product or remainder, high part
    logic [15:0] lo;            // multiplier and product, or quotient
    logic [15:0] oper;          // multiplicand or divisor magnitude
    logic        last_bit;      // MULS: multiplier bit shifted out last
    logic        added;         // MUL: this bit's add is done
    logic        sgn;           // signed operation
    logic        neg_dd, neg_dv;// divide operand signs
    logic        neg_q;         // they differ
    logic        borrow;        // out of the low half of a negated dividend

    // One adder does everything. Signs come off in the first microcycles of a
    // signed divide and go back on in the last ones, which are idle anyway.
    wire        mul_need = sgn ? (lo[0] ^ last_bit) : lo[0];
    wire        neg_lo   = pause == 3'd4;
    wire        neg_hi   = pause == 3'd3 && state != S_ITER;
    wire        neg_op   = pause == 3'd2 && state != S_ITER;
    wire        negate   = neg_lo || neg_hi || neg_op;
    wire [16:0] div_sh   = {hi[15:0], lo[15]};
    logic [16:0] x, y;
    always_comb begin
        if (negate)               x = 17'd0;
        else if (state == S_ITER) x = div_sh;
        else                      x = hi;
        if (neg_lo)               y = {1'b0, lo};
        else if (neg_hi)          y = {1'b0, hi[15:0]};
        else                      y = {!div && sgn && oper[15], oper};
    end
    wire        sub      = div || (sgn && lo[0]);
    wire        ci       = neg_hi ? !borrow : sub;
    wire [17:0] sum      = {1'b0, x} + {1'b0, y ^ {17{sub}}} + {17'd0, ci};
    wire        ge       = sum[17];     // x >= y in a subtraction

    wire        lo_z     = lo == 16'd0;
    // valid in the last microcycle: stopped at the check, or a signed quotient
    // that turned out too big after a full run
    wire        ovf      = div && (state == S_CHECK || (sgn && lo[15] != neg_q && !lo_z));
    // Two steps are at least four clocks apart, so the outputs can be registered.
    always_ff @(posedge clk) begin
        overflow <= ovf;
        nzvc     <= ovf ? 4'b1010 :
                    {div ? lo[15] : hi[15], lo_z && (div || hi[15:0] == 16'd0), 2'b00};
        busy     <= !(state == S_END && pause == 3'd0) &&
                    !(state == S_CHECK && pause == 3'd0 && ge) &&
                    !(state == S_MUL && count == 5'd0);
    end
    assign result = {hi[15:0], lo};     // remainder and quotient, or product

    always_ff @(posedge clk) begin
        if (rst) begin
            state <= S_IDLE;
        end else if (load_mul || load_div) begin
            state    <= load_div ? S_CHECK : S_MUL;
            div      <= load_div;
            pause    <= !load_div ? 3'd0 : is_signed ? {2'b10, dst[31]} : 3'd1;
            count    <= 5'd16;
            hi       <= load_div ? {1'b0, dst[31:16]} : 17'd0;
            lo       <= load_div ? dst[15:0] : src;
            oper     <= load_div ? src : dst[15:0];
            last_bit <= 1'b0;
            added    <= 1'b0;
            sgn      <= is_signed;
            neg_q    <= is_signed && (dst[31] ^ src[15]);
            neg_dd   <= is_signed && dst[31];
            neg_dv   <= is_signed && src[15];
        end else if (step) begin
            if (pause != 3'd0) begin
                pause <= pause - 3'd1;
                if (sgn) begin
                    // before: dividend and divisor; after: quotient and remainder
                    if (neg_lo && (state == S_END ? neg_q : neg_dd)) lo <= sum[15:0];
                    if (neg_hi && neg_dd) hi <= {1'b0, sum[15:0]};
                    if (neg_op && neg_dv) oper <= sum[15:0];
                    borrow <= neg_lo && state == S_CHECK && !lo_z;
                end
            end else case (state)
            S_MUL: begin
                if (count != 5'd0) begin
                    if (mul_need && !added) begin
                        hi    <= sum[16:0];
                        added <= 1'b1;
                    end else begin
                        {hi, lo, last_bit} <= {sgn & hi[16], hi, lo};
                        added <= 1'b0;
                        count <= count - 5'd1;
                    end
                end
            end
            S_CHECK: if (!ge) state <= S_ITER;  // else the caller stops here
            S_ITER: begin
                hi    <= ge ? sum[16:0] : div_sh;
                lo    <= {lo[14:0], ge};
                count <= count - 5'd1;
                if (count != 5'd1) begin
                    // unsigned: 2 microcycles, one more to compare, one more to restore
                    // signed: 3 microcycles, one more for a zero quotient bit
                    if (sgn) pause <= {1'b0, 1'b1, ~ge};
                    else     pause <= div_sh[16] ? 3'd1 : ge ? 3'd2 : 3'd3;
                end else begin
                    state <= S_END;
                    pause <= !sgn ? 3'd1 : neg_dv ? 3'd6 : neg_dd ? 3'd7 : 3'd5;
                end
            end
            default: ;
            endcase
        end
    end
endmodule

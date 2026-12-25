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

    // ------------------------------------------------------------- multiply
    wire        mul_need = sgn ? (lo[0] ^ last_bit) : lo[0];
    wire        mul_sub  = sgn && lo[0];
    wire [16:0] mul_op   = {sgn & oper[15], oper};
    wire [16:0] mul_sum  = mul_sub ? hi - mul_op : hi + mul_op;

    // --------------------------------------------------------------- divide
    wire [16:0] div_sh   = {hi[15:0], lo[15]};
    wire        div_ge   = div_sh >= {1'b0, oper};
    wire [31:0] dst_mag  = (is_signed && dst[31]) ? -dst : dst;
    wire [15:0] src_mag  = (is_signed && src[15]) ? -src : src;
    wire        neg_q    = neg_dd ^ neg_dv;
    wire [15:0] quot     = neg_q ? -lo : lo;
    wire [15:0] rem      = neg_dd ? -hi[15:0] : hi[15:0];
    // valid in the last microcycle: stopped at the check, or a signed quotient
    // that turned out too big after a full run
    wire        late_ovf = div && sgn && (neg_q ? (lo > 16'h8000) : lo[15]);

    wire        ovf = div && (state == S_CHECK || late_ovf);
    wire [31:0] res = div ? {rem, quot} : {hi[15:0], lo};
    // Two steps are at least four clocks apart, so the outputs can be registered.
    always_ff @(posedge clk) begin
        overflow <= ovf;
        result   <= res;
        nzvc     <= ovf ? 4'b1010 :
                    div ? {quot[15], quot == 16'd0, 2'b00} :
                          {res[31], res == 32'd0, 2'b00};
        busy     <= !(state == S_END && pause == 3'd0) &&
                    !(state == S_CHECK && pause == 3'd0 && {1'b0, hi[15:0]} >= {1'b0, oper}) &&
                    !(state == S_MUL && count == 5'd0);
    end

    always_ff @(posedge clk) begin
        if (rst) begin
            state <= S_IDLE;
        end else if (load_mul) begin
            state    <= S_MUL;
            div      <= 1'b0;
            pause    <= 3'd0;
            count    <= 5'd16;
            hi       <= 17'd0;
            lo       <= src;
            oper     <= dst[15:0];
            last_bit <= 1'b0;
            added    <= 1'b0;
            sgn      <= is_signed;
        end else if (load_div) begin
            state    <= S_CHECK;
            div      <= 1'b1;
            pause    <= is_signed ? {2'b10, dst[31]} : 3'd1;
            count    <= 5'd16;
            hi       <= {1'b0, dst_mag[31:16]};
            lo       <= dst_mag[15:0];
            oper     <= src_mag;
            sgn      <= is_signed;
            neg_dd   <= is_signed && dst[31];
            neg_dv   <= is_signed && src[15];
        end else if (step) begin
            if (pause != 3'd0) pause <= pause - 3'd1;
            else case (state)
            S_MUL: begin
                if (count != 5'd0) begin
                    if (mul_need && !added) begin
                        hi    <= mul_sum;
                        added <= 1'b1;
                    end else begin
                        {hi, lo, last_bit} <= {sgn & hi[16], hi, lo};
                        added <= 1'b0;
                        count <= count - 5'd1;
                    end
                end
            end
            S_CHECK: if (hi[15:0] < oper) state <= S_ITER;  // else the caller stops here
            S_ITER: begin
                hi    <= div_ge ? div_sh - {1'b0, oper} : div_sh;
                lo    <= {lo[14:0], div_ge};
                count <= count - 5'd1;
                if (count != 5'd1) begin
                    // unsigned: 2 microcycles, one more to compare, one more to restore
                    // signed: 3 microcycles, one more for a zero quotient bit
                    if (sgn) pause <= {1'b0, 1'b1, ~div_ge};
                    else     pause <= div_sh[16] ? 3'd1 : div_ge ? 3'd2 : 3'd3;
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

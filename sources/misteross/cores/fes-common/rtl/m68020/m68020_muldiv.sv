// SPDX-License-Identifier: GPL-3.0-or-later
// FES 68EC020: multiply and divide, one bit per enabled clock.
//
// Multiply: hi:lo = lo_in * b. Divide: hi_in:lo_in / b gives the quotient in lo
// and the remainder in hi; ovf says that the quotient does not fit in 32 bits.
// Word operations use the same steps on sign or zero extended operands.
//
// One adder does everything. A signed operation spends clocks of its own on taking
// the signs off and putting them back: up to three before and two after. The
// manual's clock counts leave room for them.
module m68020_muldiv (
    input  logic        clk, rst, ce,
    input  logic        start, div, is_signed,
    input  logic        half,           // multiply 16 bits by 16 bits, in half the time
    input  logic [31:0] hi_in, lo_in, b,
    output logic        busy,
    output logic [31:0] hi, lo,
    output logic        ovf
);
    typedef enum logic [2:0] {M_IDLE, M_B, M_LO, M_HI, M_FIT, M_RUN, M_RLO, M_RHI} state_t;
    state_t      st;
    logic [5:0]  n;
    logic        div_q, neg_n, neg_q, sat, signed_q, half_q, c;
    logic [31:0] h, l, d;
    logic [32:0] p, q, sum;
    logic        inv, ci;
    always_comb begin
        p = '0; q = {1'b0, l}; inv = 1'b0; ci = 1'b0;
        case (st)
            M_B:     begin q = {1'b0, d}; inv = d[31]; ci = d[31]; end
            M_LO:    begin inv = neg_n; ci = neg_n; end
            M_HI:    begin q = {1'b0, h}; inv = neg_n; ci = neg_n && c; end
            M_FIT:   begin p = {1'b0, h}; q = {1'b0, d}; inv = 1'b1; ci = 1'b1; end
            M_RUN:   begin
                p = div_q ? {h, l[31]} : {1'b0, h}; q = div_q || l[0] ? {1'b0, d} : '0;
                inv = div_q; ci = div_q;
            end
            M_RLO:   begin if (half_q && !div_q) q = {1'b0, h[15:0], l[31:16]}; inv = neg_q; ci = neg_q; end
            M_RHI:   begin q = {1'b0, h}; inv = div_q ? neg_n : neg_q; ci = inv && (div_q || c); end
            default: ;
        endcase
        sum = p + (q ^ {33{inv}}) + {32'd0, ci};
    end
    assign busy = st != M_IDLE;
    always_ff @(posedge clk)
        if (rst) begin
            st <= M_IDLE; n <= '0; {div_q, neg_n, neg_q, sat, signed_q, half_q, c} <= '0; {h, l, d} <= '0;
        end else if (ce) begin
            if (start) begin
                n <= half && !div ? 6'd16 : 6'd32; half_q <= half; div_q <= div; signed_q <= is_signed; sat <= 1'b0;
                neg_n <= is_signed && (div ? hi_in[31] : lo_in[31]);
                neg_q <= is_signed && ((div ? hi_in[31] : lo_in[31]) ^ b[31]);
                d <= b; h <= div ? hi_in : 32'd0; l <= lo_in;
                st <= is_signed ? M_B : div ? M_FIT : M_RUN;
            end else
                case (st)
                    M_B:   begin d <= sum[31:0]; st <= M_LO; end
                    M_LO:  begin l <= sum[31:0]; c <= !sum[32]; st <= div_q ? M_HI : M_RUN; end
                    M_HI:  begin h <= sum[31:0]; st <= M_FIT; end
                    M_FIT: begin sat <= !sum[32]; st <= M_RUN; end
                    M_RUN: begin
                        n <= n - 6'd1;
                        if (div_q) begin
                            h <= sum[32] ? {h[30:0], l[31]} : sum[31:0];
                            l <= {l[30:0], !sum[32]};
                        end else {h, l} <= {sum, l[31:1]};
                        if (n == 6'd1) st <= signed_q || (half_q && !div_q) ? M_RLO : M_IDLE;
                    end
                    M_RLO: begin l <= sum[31:0]; c <= !sum[32]; st <= half_q && !div_q ? M_IDLE : M_RHI; end
                    M_RHI: begin h <= sum[31:0]; st <= M_IDLE; end
                    default: ;
                endcase
        end
    assign {hi, lo} = {h, l};
    // The magnitude of the quotient was too large if its sign came out wrong.
    assign ovf = sat || (signed_q && (neg_q ? !l[31] && l != 0 : l[31]));
endmodule

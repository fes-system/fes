// SPDX-License-Identifier: GPL-3.0-or-later
// FES 68EC020: multiply and divide, one bit per enabled clock.
//
// Multiply: hi:lo = lo_in * b. Divide: hi_in:lo_in / b gives the quotient in lo
// and the remainder in hi; ovf says that the quotient does not fit in 32 bits.
// Word operations use the same steps on sign or zero extended operands.
module m68020_muldiv (
    input  logic        clk, rst, ce,
    input  logic        start, div, is_signed,
    input  logic        half,           // multiply 16 bits by 16 bits, in half the time
    input  logic [31:0] hi_in, lo_in, b,
    output logic        busy,
    output logic [31:0] hi, lo,
    output logic        ovf
);
    logic [5:0]  n;
    logic        div_q, neg_q, neg_r, sat, signed_q, half_q;
    logic [31:0] h, l, d;
    wire  [63:0] num    = {hi_in, lo_in};
    wire         n_neg  = is_signed && (div ? hi_in[31] : lo_in[31]);
    wire         d_neg  = is_signed && b[31];
    wire  [63:0] num_m  = n_neg ? -num : num;
    wire  [31:0] lo_m   = n_neg ? -lo_in : lo_in;
    wire  [31:0] b_m    = d_neg ? -b : b;
    wire  [32:0] rem    = {h, l[31]};
    wire  [32:0] diff   = rem - {1'b0, d};
    wire  [32:0] acc    = {1'b0, h} + (l[0] ? {1'b0, d} : 33'd0);
    assign busy = n != 0;
    always_ff @(posedge clk)
        if (rst) begin
            n <= '0; {div_q, neg_q, neg_r, sat, signed_q, half_q} <= '0; {h, l, d} <= '0;
        end else if (ce) begin
            if (start) begin
                n <= half && !div ? 6'd16 : 6'd32; half_q <= half; div_q <= div; signed_q <= is_signed; neg_q <= n_neg ^ d_neg; neg_r <= n_neg;
                d <= b_m;
                h <= div ? num_m[63:32] : 32'd0;
                l <= div ? num_m[31:0] : lo_m;
                sat <= div && num_m[63:32] >= b_m;
            end else if (busy) begin
                n <= n - 6'd1;
                if (div_q) begin
                    h <= diff[32] ? rem[31:0] : diff[31:0];
                    l <= {l[30:0], !diff[32]};
                end else {h, l} <= {acc, l[31:1]};
            end
        end
    wire [63:0] mag  = half_q ? {32'd0, h[15:0], l[31:16]} : {h, l};
    wire [63:0] prod = neg_q ? -mag : mag;
    always_comb begin
        ovf = 1'b0;
        if (div_q) begin
            lo = neg_q ? -l : l;
            hi = neg_r ? -h : h;
            ovf = sat || (signed_q && (neg_q ? l > 32'h8000_0000 : l[31]));
        end else {hi, lo} = prod;
    end
endmodule

// SPDX-License-Identifier: GPL-3.0-or-later
// The 8x8 inverse DCT of an MPEG-1 video decoder (ISO 11172-2, 2.4.4.1 and
// annex A). The standard fixes no arithmetic for it: an inverse DCT is
// acceptable if it meets the accuracy of IEEE 1180-1990, which annex A
// cites. This one is integer arithmetic, chosen to pass that test by a wide
// margin, and its bench's twin repeats it bit for bit, as a model of the
// whole decoder must for a decoded picture to be compared exactly.
//
// f(y, x) = sum over v, u of K(y, v) K(x, u) F(v, u), with
//   K(n, k) = round(c(k) / 2 * cos((2n + 1) k pi / 16) * 2^15),
//   c(0) = 1 / sqrt(2), c(k) = 1 otherwise (2.4.4.1's formula, in 2^15ths).
// CHOICE, the arithmetic (measured on the IEEE 1180 test: worst pixel mean
// square error 0.0045 against 0.06, overall 0.0034 against 0.02, peak 1):
//   - pass 1, down the columns: t(y, u) = sum over v of K(y, v) F(v, u),
//     kept with 6 binary places: (sum + 2^8) >>> 9;
//   - pass 2, along the rows: f(y, x) = (sum over u of K(x, u) t(y, u)
//     + 2^20) >>> 21, then limited to -256..255;
//   - ">>>" rounds down, so each pass rounds a half up.
// Widths: F is -2048..2047 (2.4.4.1's saturation); a row of |K| sums to
// 86567, so t is within +-346268 (20 bits) and a pass 2 sum within 2^34.8.
//
// The block comes in as 64 coefficients in natural order (v * 8 + u, not
// zigzag) and goes out as 64 values in the same order, each with a
// valid/ready handshake. One product row of eight a clock: 64 clocks a pass,
// about 260 a block in all against the 505 a block of 352x288 at 25 pictures
// a second on a 30 MHz clock.
module cdi_fmv_idct (
    input  logic              clk,
    input  logic              reset,
    input  logic              in_valid,
    output logic              in_ready,
    input  logic signed [11:0] in_coef,
    output logic              out_valid,
    input  logic              out_ready,
    output logic signed [8:0] out_pel
);
    function automatic logic signed [15:0] k(input logic [2:0] n, input logic [2:0] f);
        // K(n, f): the table is K(0, f); K(n, f) is +-K(0, m) for m in
        // the folding of (2n + 1) f mod 32 into the first quadrant.
        logic [4:0] a;
        logic signed [15:0] mag;
        a = 5'((5'(n) * 5'd2 + 5'd1) * 5'(f));       // (2n + 1) f, mod 32
        unique case (f == 3'd0 ? 3'd0 : (a[3] ? 3'(5'd16 - {1'b0, a[3:0]}) : a[2:0]))
            3'd0: mag = f == 3'd0 ? 16'sd11585 : 16'sd0;
            3'd1: mag = 16'sd16069;
            3'd2: mag = 16'sd15137;
            3'd3: mag = 16'sd13623;
            3'd4: mag = 16'sd11585;
            3'd5: mag = 16'sd9102;
            3'd6: mag = 16'sd6270;
            default: mag = 16'sd3196;
        endcase
        // cos(a pi / 16) is negative for a in 9..23 (mod 32); a = 8 or 24 is zero.
        return f == 3'd0 ? mag : (a > 5'd8 && a < 5'd24) ? -mag : mag;
    endfunction

    typedef enum logic [1:0] {LOAD, PASS1, PASS2, SEND} phase_t;
    phase_t phase;
    logic [5:0] count;
    logic signed [11:0] coef [64];
    logic signed [19:0] t [64];
    logic signed [8:0] pel [64];

    // Stage 1: eight products of the row or column at (count[5:3], count[2:0]).
    logic        s1_valid, s1_second;
    logic [5:0]  s1_index;
    logic signed [34:0] prod [8];
    // Stage 2: their sum, cut and kept.
    logic signed [37:0] sum;
    logic signed [19:0] cut1;           // within +-346268
    logic signed [37:0] cut2;

    always_comb begin
        sum = '0;
        for (int j = 0; j < 8; ++j) sum += 38'(prod[j]);
        cut1 = 20'((sum + 38'sd256) >>> 9);
        cut2 = (sum + 38'sd1048576) >>> 21;
    end

    assign in_ready = phase == LOAD;
    assign out_valid = phase == SEND;
    assign out_pel = pel[count];

    always_ff @(posedge clk) begin
        s1_valid <= 1'b0;
        if (phase == PASS1 || phase == PASS2) begin
            s1_valid <= 1'b1;
            s1_second <= phase == PASS2;
            s1_index <= count;
            for (int j = 0; j < 8; ++j)
                if (phase == PASS1) prod[j] <= 35'(coef[{3'(j), count[2:0]}]) * 35'(k(count[5:3], 3'(j)));
                else prod[j] <= 35'(t[{count[5:3], 3'(j)}]) * 35'(k(count[2:0], 3'(j)));
        end
        if (s1_valid) begin
            if (!s1_second) t[s1_index] <= cut1;
            else pel[s1_index] <= cut2 > 38'sd255 ? 9'sd255 : cut2 < -38'sd256 ? -9'sd256 : 9'(cut2);
        end
        unique case (phase)
            LOAD: if (in_valid) begin
                coef[count] <= in_coef;
                count <= count + 6'd1;
                if (count == 6'd63) phase <= PASS1;
            end
            // Pass 2 starts the clock after pass 1's last row is issued: its
            // first reads are of row 0, written long before; the same holds
            // for the first value sent.
            PASS1: begin count <= count + 6'd1; if (count == 6'd63) phase <= PASS2; end
            PASS2: begin count <= count + 6'd1; if (count == 6'd63) phase <= SEND; end
            SEND: if (out_ready) begin
                count <= count + 6'd1;
                if (count == 6'd63) phase <= LOAD;
            end
        endcase
        if (reset) begin
            phase <= LOAD;
            count <= '0;
            s1_valid <= 1'b0;
        end
    end
endmodule

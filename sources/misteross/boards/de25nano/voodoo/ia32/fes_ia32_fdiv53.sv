// SPDX-License-Identifier: GPL-3.0-or-later
// Correctly rounded division for two normal 53-bit values. The implicit
// leading quotient bit is one. Eighteen radix-8 digits supply the other
// 52 bits, a guard bit and a low bit. Any remainder contributes sticky.
module fes_ia32_fdiv53 (
    input logic clk, reset, start,
    input logic [79:0] a, b,
    input logic [2:0] tag,
    input logic take,
    output logic busy, complete,
    output logic [2:0] slot,
    output logic negative, sticky,
    output logic [14:0] exponent,
    output logic [54:0] quotient
);
    wire [52:0] numerator = a[63:11];
    wire [52:0] denominator = b[63:11];
    wire small_n = numerator < denominator;
    wire [53:0] normalized = small_n ? {numerator,1'b0} : {1'b0,numerator};
    logic [55:0] multiple [1:7];
    logic [52:0] remainder;
    logic [4:0] remaining;
    wire [55:0] trial = {remainder,3'b0};
    wire [56:0] diff [1:7];
    wire [7:1] fits;
    for (genvar n=1;n<8;n++) begin : g_try
        assign diff[n] = {1'b0,trial} - {1'b0,multiple[n]};
        assign fits[n] = !diff[n][56];
    end
    wire [2:0] digit = {fits[4],fits[6] || (fits[2] && !fits[4]),
                         fits[7] || (fits[5] && !fits[6]) ||
                         (fits[3] && !fits[4]) || (fits[1] && !fits[2])};
    wire [52:0] rest = digit == 0 ? trial[52:0] : diff[digit][52:0];
    assign complete = busy && remaining == 0;
    assign sticky = |remainder;
    wire [55:0] d = {3'b0,denominator};

    always_ff @(posedge clk) begin
        if (reset) begin
            busy <= 0;
            remaining <= 0;
        end else if (start) begin
            busy <= 1;
            remaining <= 18;
            slot <= tag;
            exponent <= a[78:64] - b[78:64] + 15'd16383 - {14'b0,small_n};
            negative <= a[79] ^ b[79];
            multiple[1] <= d;
            multiple[2] <= d << 1;
            multiple[3] <= (d << 1) + d;
            multiple[4] <= d << 2;
            multiple[5] <= (d << 2) + d;
            multiple[6] <= (d << 2) + (d << 1);
            multiple[7] <= (d << 3) - d;
            remainder <= 53'(normalized - {1'b0,denominator});
            quotient <= 1;
        end else if (busy) begin
            if (remaining != 0) begin
                quotient <= {quotient[51:0],digit};
                remainder <= rest;
                remaining <= remaining-1'b1;
            end else if (take) busy <= 0;
        end
    end
    // synthesis translate_off
    always_ff @(posedge clk) if (!reset) begin
        if (start) assert (!busy && numerator[52] && denominator[52]);
        if (busy) assert (remainder < multiple[1][52:0]);
    end
    // synthesis translate_on
endmodule

// SPDX-License-Identifier: GPL-3.0-or-later
// One sample of the CD-i ADPCM decoder, as Philips' US patent 5,483,619
// (column 5, line 13 to column 6, line 12, figure 2 and table 1) gives it:
// a 4-bit sound data word is scaled to a 16-bit differential value by a gain
// of 2^(12-R), a predicted value from two earlier sample values through the
// coefficients K0 and K1 that the filter value F picks is added to it, and
// the sum is rounded to a 16-bit PCM sample. The predicted values "have
// greater precision than 16-bits" and come from the adder's outputs, so the
// two delays hold the unrounded sums. An 8-bit word (level A) has the gain
// 2^(8-R) of the Green Book's section IV.5.3, with the same filters.
//
// Table 1's coefficients have six binary places; here they are in 64ths:
//   F 0: 0, 0   F 1: 60, 0   F 2: 115, -52   F 3: 98, -55
//
// CHOICE, where the patent does not settle it:
//   - The delays keep the sums with six binary places, the places of K0 and
//     K1, and a product is cut to them by an arithmetic shift (rounded
//     down).
//   - The sum is limited to the range of a 16-bit sample, and the limited
//     sum is what the delays keep.
//   - "rounded" is to the nearest, a half rounded up.
//   - A range value above 12 (above 8 for an 8-bit word), which neither
//     document gives, shifts the word further right as smaller ones do.
module cdi_adpcm (
    input  logic [7:0]         word,       // the sound data word, two's complement, in the top bits: a 4-bit one is {word, 0000}
    input  logic [3:0]         range,      // R
    input  logic [1:0]         filter,     // F
    input  logic signed [21:0] s1, s2,     // the last two sums, 16.6
    output logic signed [21:0] sum,        // this one, for the delays
    output logic signed [15:0] sample
);
    logic signed [21:0] dv, k0, k1;
    logic signed [29:0] products;
    logic signed [23:0] pv;
    logic signed [23:0] whole;               // the word and the prediction: under 3.7 x 2^21
    always_comb begin
        // The word in the top bits of 16, shifted right by R: the gain
        // 2^(12-R) of a 4-bit word, 2^(8-R) of an 8-bit one. Then six
        // binary places.
        dv = 22'(($signed({word, 8'd0}) >>> range)) <<< 6;
        unique case (filter)
            2'd0: begin k0 = 22'sd0; k1 = 22'sd0; end
            2'd1: begin k0 = 22'sd60; k1 = 22'sd0; end
            2'd2: begin k0 = 22'sd115; k1 = -22'sd52; end
            default: begin k0 = 22'sd98; k1 = -22'sd55; end
        endcase
        products = 30'(s1) * 30'(k0) + 30'(s2) * 30'(k1);
        pv = 24'(products >>> 6);   // under 2.7 x 2^21: |K0| + |K1| < 2.7
        whole = 24'(dv) + pv;
        sum = whole > 24'sd2097088 ? 22'sd2097088 : whole < -24'sd2097152 ? -22'sd2097152 : 22'(whole);
        sample = 16'((32'(sum) + 32'sd32) >>> 6 > 32'sd32767 ? 32'sd32767 : (32'(sum) + 32'sd32) >>> 6);
    end
endmodule

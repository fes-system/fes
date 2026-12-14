// Diagnostic Holly point-sample tail, for ordinary normalized repeat only.
// Clamp, mirrored repeat, bilinear footprints and coordinate generation are not here.
module holly_fp32_repeat_index (
    input  logic [31:0] projected,
    input  logic [3:0]  size_log,
    output logic        finite,
    output logic        valid,
    output logic [9:0]  index
);
    logic [7:0] exponent;
    logic [23:0] significand, magnitude_fraction;
    logic [7:0] right_bits;
    logic [4:0] shift_count;
    logic [24:0] fraction_q24, repeated_q24;
    logic [9:0] size_mask;
    logic [23:0] dropped_mask;
    logic guard_bit, sticky_bit;
    always_comb begin
        exponent = projected[30:23];
        significand = {exponent != 0, projected[22:0]};
        finite = exponent != 8'hff;
        valid = finite && size_log >= 4'd3 && size_log <= 4'd10;
        // |u| = significand * 2^(-right_bits) before removing integer bits.
        // Exponent >=150 implies a whole number. Subnormals use 149.
        right_bits = exponent == 0 ? 8'd149 : exponent < 8'd150 ? 8'd150-exponent : 8'd0;
        magnitude_fraction = right_bits >= 8'd24 ? significand :
                             right_bits == 0 ? 24'd0 :
                             significand & ((24'd1 << right_bits[4:0])-24'd1);
        size_mask = 10'h3ff >> (4'd10-size_log);
        shift_count = 0;
        fraction_q24 = 0;
        repeated_q24 = 0;
        dropped_mask = 0;
        guard_bit = 0;
        sticky_bit = 0;
        index = 0;
        if (valid && magnitude_fraction != 0) begin
            if (!projected[31]) begin
                // Positive u-floor(u) is exact in binary32. Floor after power-of-two scale.
                if (right_bits <= {4'b0,size_log})
                    index = (10'(magnitude_fraction) << (size_log-right_bits[3:0])) & size_mask;
                else if (right_bits < 8'd24+{4'b0,size_log}) begin
                    shift_count = 5'(right_bits-{4'b0,size_log});
                    index = 10'(magnitude_fraction >> shift_count) & size_mask;
                end
            end else begin
                // With f = frac(|u|), repeat phase for negative u is RN32(1-f).
                // If f >= 1/2, f lies on the 2^-24 grid and subtraction is exact.
                // Otherwise 1-f is in (1/2,1) and rounded subtraction to that grid
                // is 2^24 - RN-even(f*2^24), including a rounded endpoint of 1.
                if (right_bits <= 8'd24) begin
                    shift_count = 5'(8'd24-right_bits);
                    fraction_q24 = {1'b0,magnitude_fraction} << shift_count;
                end else if (right_bits <= 8'd48) begin
                    shift_count = 5'(right_bits-8'd24);
                    dropped_mask = (24'd1 << (shift_count-5'd1))-24'd1;
                    guard_bit = magnitude_fraction[shift_count-5'd1];
                    sticky_bit = |(magnitude_fraction & dropped_mask);
                    fraction_q24 = {1'b0,magnitude_fraction >> shift_count};
                    fraction_q24 = fraction_q24 + 25'(guard_bit && (sticky_bit || fraction_q24[0]));
                end
                repeated_q24 = 25'h1000000-fraction_q24;
                index = 10'(repeated_q24 >> (5'd24-{1'b0,size_log})) & size_mask;
            end
        end
    end
endmodule

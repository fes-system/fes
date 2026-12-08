package fes_holly_coords;
    // Values above the output range return an overflow sentinel. Truncate
    // finite fractions toward zero. The source significand is at most 24 bits.
    function automatic logic [24:0] magnitude(input logic [30:0] bits, input logic [7:0] bias);
        logic [8:0] exponent;
        logic [4:0] shift;
        exponent = {1'b0, bits[30:23]} + {1'b0, bias};
        shift = 5'(150 - exponent);
        if (exponent < 127)
            return 0;
        if (exponent > 150)
            return 25'h100_0000;
        return {1'b0, (24'h80_0000 | {1'b0, bits[22:0]})} >> shift;
    endfunction

    function automatic logic signed [25:0] scaled(input logic [31:0] bits, input logic [7:0] bias);
        logic signed [25:0] value;
        value = $signed({1'b0, magnitude(bits[30:0], bias)});
        return bits[31] ? -value : value;
    endfunction

    // Quantize the guest screen coordinate to signed Q12.14.
    function automatic logic signed [25:0] screen_fixed(input logic [31:0] bits);
        logic [7:0] exponent;
        logic [26:0] twice_magnitude;
        logic signed [25:0] rounded;
        exponent = bits[30:23];
        if (exponent < 112) return 0;
        if (exponent >= 138) return bits[31] ? 26'sh2000000 : 26'sh1ffffff;
        twice_magnitude = {1'b1, bits[22:0], 3'b0} >> (138 - exponent);
        rounded = 26'((twice_magnitude + 1'b1) >> 1);
        return bits[31] ? -rounded : rounded;
    endfunction

    // Keep the 14 subpixel bits until the region walker has seen all three
    // vertices. Near-plane intersections can project far outside the viewport.
    function automatic logic signed [31:0] screen_fixed_wide(input logic [31:0] bits);
        logic [7:0] exponent;
        logic [32:0] twice_magnitude;
        logic signed [31:0] rounded;
        exponent = bits[30:23];
        if (exponent < 112) return 0;
        if (exponent >= 144) return bits[31] ? 32'sh80000000 : 32'sh7fffffff;
        twice_magnitude = {1'b1, bits[22:0], 9'b0} >> (144 - exponent);
        rounded = 32'((twice_magnitude + 1'b1) >> 1);
        return bits[31] ? -rounded : rounded;
    endfunction

    // Convert positive guest reciprocal W to unsigned Q8.24 for the depth plane.
    function automatic logic [31:0] depth_fixed(input logic [31:0] bits);
        logic [7:0] exponent;
        logic [31:0] significand;
        exponent = bits[30:23];
        significand = {8'b0, 1'b1, bits[22:0]};
        if (bits[31] || exponent < 103) return 0;
        if (exponent > 134) return '1;
        // Pre-place the binary point so both exponent directions use the
        // same right shift; saturation above bounds the count to 0..31.
        return 32'({significand,8'b0} >> 5'(8'd134 - exponent));
    endfunction

    function automatic logic signed [17:0] clamp_uv(input logic signed [25:0] value);
        if (value > 26'sd131071)
            return 18'sd131071;
        if (value < -26'sd131072)
            return -18'sd131072;
        return value[17:0];
    endfunction

endpackage

// Clocked models for the host-only depth test. Quartus selects the Native
// Floating Point DSP IP generated for the City Escape profile.
module dsp_add (
    input logic clk, input logic [2:0] ena,
    input logic [31:0] fp32_adder_a, fp32_adder_b,
    output logic [31:0] fp32_result,
    output logic fp32_adder_inexact, fp32_adder_invalid, fp32_adder_overflow, fp32_adder_underflow
);
    import "DPI-C" function int unsigned depth_test_add(input int unsigned a,b);
    always_ff @(posedge clk) if (ena[0]) fp32_result <= depth_test_add(fp32_adder_a,fp32_adder_b);
    assign {fp32_adder_inexact,fp32_adder_invalid,fp32_adder_overflow,fp32_adder_underflow} = '0;
endmodule

module dsp_mul (
    input logic clk, input logic [2:0] ena,
    input logic [31:0] fp32_mult_a, fp32_mult_b,
    output logic [31:0] fp32_result,
    output logic fp32_mult_inexact, fp32_mult_invalid, fp32_mult_overflow, fp32_mult_underflow
);
    import "DPI-C" function int unsigned depth_test_multiply(input int unsigned a,b);
    always_ff @(posedge clk) if (ena[0]) fp32_result <= depth_test_multiply(fp32_mult_a,fp32_mult_b);
    assign {fp32_mult_inexact,fp32_mult_invalid,fp32_mult_overflow,fp32_mult_underflow} = '0;
endmodule

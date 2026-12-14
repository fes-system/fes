// Fixed two-sampling-edge binary datapath for the Holly caption scheduler.
// dsp_add and dsp_mul are separately generated Agilex 5 FP32 modes. Each
// IP has only its always-enabled output register. No MAC, fabric FP, or
// handwritten primitive parameters belong in this binding.
module holly_caption_fp_agilex (
    input  logic clk,
    input  logic [31:0] add_a, add_b, mul_a, mul_b,
    output logic [31:0] add_result, mul_result
);
    wire [31:0] add_native, mul_native;

    dsp_add native_add (
        .clk,.ena(3'b111),.fp32_adder_a(add_a),.fp32_adder_b(add_b),
        .fp32_result(add_native),
        .fp32_adder_inexact(),.fp32_adder_invalid(),
        .fp32_adder_overflow(),.fp32_adder_underflow()
    );
    dsp_mul native_mul (
        .clk,.ena(3'b111),.fp32_mult_a(mul_a),.fp32_mult_b(mul_b),
        .fp32_result(mul_native),
        .fp32_mult_inexact(),.fp32_mult_invalid(),
        .fp32_mult_overflow(),.fp32_mult_underflow()
    );

    // The existing guarded adapter owns reset/cancel and response valid.
    // These registers match the second host pipeline stage. They need no
    // reset, enable, or valid state of their own.
    always_ff @(posedge clk) begin
        add_result <= add_native;
        mul_result <= mul_native;
    end
endmodule

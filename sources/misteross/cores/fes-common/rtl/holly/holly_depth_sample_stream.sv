// Four registered operations from raw screen coordinates to depth. Separate
// multiplications and additions preserve the setup oracle's rounding order.
module holly_depth_sample_stream (
    input logic clk, reset, cancel,
    input logic in_valid, output logic in_ready,
    input logic [31:0] pixel_x, pixel_y, x0, y0, q0, gradient_x, gradient_y,
    input logic [15:0] tag,
    output logic out_valid, input logic out_ready,
    output logic [31:0] depth, output logic [15:0] out_tag, output logic busy, output logic [9:0] next_position
);
    logic [3:0] valid;
    logic [15:0] tags [4];
    // The raster owns a single resident plane until both lanes drain.
    // Only the sample coordinates and tag vary between transactions.
    logic [31:0] dx,dy,term_x,term_y,sum;
    wire run=!(reset || cancel);
    // Keep the fragment, tile and caption ready chain off the DSP enables.
    // The first stalled result moves to a spare slot. Hold all four DSP
    // stages together until that result has been consumed or cancelled.
    logic parked;
    logic [15:0] held_tag;
    logic [31:0] held_depth, pipeline_depth;
    wire advance=!parked;
    assign next_position = parked ? tags[3][9:0] : tags[2][9:0];
    wire [2:0] ena={3{advance}};
    assign in_ready=run && advance;
    assign out_valid=run && (parked || valid[3]);
    assign out_tag=parked ? held_tag : tags[3];
    assign depth=parked ? held_depth : pipeline_depth;
    assign busy=run && (parked || (|valid));

    dsp_add delta_x(.clk,.ena,.fp32_adder_a(pixel_x),.fp32_adder_b({!x0[31],x0[30:0]}),.fp32_result(dx),
                    .fp32_adder_inexact(),.fp32_adder_invalid(),.fp32_adder_overflow(),.fp32_adder_underflow());
    dsp_add delta_y(.clk,.ena,.fp32_adder_a(pixel_y),.fp32_adder_b({!y0[31],y0[30:0]}),.fp32_result(dy),
                    .fp32_adder_inexact(),.fp32_adder_invalid(),.fp32_adder_overflow(),.fp32_adder_underflow());
    dsp_mul product_x(.clk,.ena,.fp32_mult_a(dx),.fp32_mult_b(gradient_x),.fp32_result(term_x),
                    .fp32_mult_inexact(),.fp32_mult_invalid(),.fp32_mult_overflow(),.fp32_mult_underflow());
    dsp_mul product_y(.clk,.ena,.fp32_mult_a(dy),.fp32_mult_b(gradient_y),.fp32_result(term_y),
                    .fp32_mult_inexact(),.fp32_mult_invalid(),.fp32_mult_overflow(),.fp32_mult_underflow());
    dsp_add sum_xy(.clk,.ena,.fp32_adder_a(term_x),.fp32_adder_b(term_y),.fp32_result(sum),
                    .fp32_adder_inexact(),.fp32_adder_invalid(),.fp32_adder_overflow(),.fp32_adder_underflow());
    dsp_add add_origin(.clk,.ena,.fp32_adder_a(sum),.fp32_adder_b(q0),.fp32_result(pipeline_depth),
                    .fp32_adder_inexact(),.fp32_adder_invalid(),.fp32_adder_overflow(),.fp32_adder_underflow());
    always_ff @(posedge clk) begin
        if (!run || out_ready) parked<=0;
        else if (valid[3]) parked<=1;
        if (advance && valid[3]) begin
            held_tag<=tags[3];
            held_depth<=pipeline_depth;
        end
        if(!run) valid<='0;
        else if(advance) valid<={valid[2:0],in_valid};
        if(advance) begin
            tags[0]<=tag;
            for(int i=1;i<4;i++) tags[i]<=tags[i-1];
        end
    end
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff(reset||cancel)
        busy |-> $stable({q0,gradient_x,gradient_y}));
    assert property (@(posedge clk) disable iff(reset||cancel)
        out_valid && !out_ready |=> out_valid && $stable({out_tag,depth}));
`endif
endmodule

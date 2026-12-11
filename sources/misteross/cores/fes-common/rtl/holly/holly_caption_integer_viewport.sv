// Exact fast path for raw nonnegative integer screen coordinates in the
// standard 640x480 viewport. Out-of-domain inputs must use the general setup.
module holly_caption_integer_viewport (
    input  logic clk, reset, cancel,
    input  logic in_valid, in_axis_y,
    input  logic [31:0] in_raw,
    output logic in_ready,
    output logic out_valid, out_declined,
    output logic [31:0] out_word,
    input  logic out_ready
);
    wire enabled = !reset && !cancel;
    logic first_valid, second_valid, first_decline;
    logic [31:0] first_raw;
    logic signed [6:0] delta_q;
    wire advance = !second_valid || out_ready;
    assign in_ready = enabled && advance;
    assign out_valid = enabled && second_valid;

    wire [7:0] exponent = in_raw[30:23];
    wire [3:0] shift = 4'(8'd136 - exponent);
    wire [9:0] significant_whole = {1'b1,in_raw[22:14]};
    wire [9:0] pixel = in_raw == 0 ? 10'd0 : significant_whole >> shift;
    wire whole = !in_raw[31] && exponent>=8'd127 && exponent<=8'd136 &&
                 in_raw[13:0]==0 && (pixel << shift)==significant_whole;
    wire qualifies = (in_raw==0 || whole) &&
                     pixel <= (in_axis_y ? 10'd480 : 10'd640);
    wire [10:0] address = {in_axis_y,qualifies ? pixel : 10'd0};
    // Keeping each axis on a binary address boundary avoids an offset adder.
    (* ramstyle = "M20K" *) logic signed [6:0] correction_rom [0:2047];
    initial $readmemh("holly-caption-viewport.hex",correction_rom);
    always_ff @(posedge clk) begin
        if (!enabled) begin
            first_valid<=0;
            second_valid<=0;
        end else if (advance) begin
            first_valid<=in_valid;
            second_valid<=first_valid;
            if (in_valid) begin
                first_raw<=in_raw;
                first_decline<=!qualifies;
                delta_q<=correction_rom[address];
            end
            if (first_valid) begin
                out_declined<=first_decline;
                out_word<=first_decline ? 32'd0 : first_raw+{{25{delta_q[6]}},delta_q};
            end
        end
    end
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff(reset || cancel)
        out_valid && !out_ready |=> out_valid && $stable({out_declined,out_word}));
`endif
endmodule

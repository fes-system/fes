// SPDX-License-Identifier: GPL-3.0-or-later
// Upstream's core-side filter for sim.py --audio, twice: with the Mega Drive's
// PSG coefficients as real parameters, and with the bench's own integers on its ports.
module iir_bench (
    input  wire               clk, reset,
    input  wire signed [15:0] din,
    input  wire        [39:0] cx,
    input  wire        [23:0] cy0, cy1,
    output wire signed [15:0] by_parameters, by_ports
);
    IIR_filter #(
        .use_params(1), .stereo(0),
        .coeff_x(0.0000943), .coeff_x0(2), .coeff_x1(1), .coeff_x2(0),
        .coeff_y0(-1.98992552008492529225), .coeff_y1(0.98997601394542067421), .coeff_y2(0)
    ) parameters (
        .clk(clk), .reset(reset), .ce(1'b1), .sample_ce(1'b1),
        .input_l(din), .output_l(by_parameters)
    );
    IIR_filter #(.use_params(0), .stereo(0)) ports (
        .clk(clk), .reset(reset), .ce(1'b1), .sample_ce(1'b1),
        .cx(cx), .cx0(8'd2), .cx1(8'd1), .cx2(8'd0), .cy0(cy0), .cy1(cy1), .cy2(24'd0),
        .input_l(din), .output_l(by_ports)
    );
endmodule

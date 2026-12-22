// SPDX-License-Identifier: GPL-3.0-or-later
// The picture shape the core asks for, VIDEO_ARX and VIDEO_ARY (1.8), and the
// rotation it asks for (1.9), whole in the board's peripheral clock (clk_sys,
// 100 MHz), for the ASPECT register.
//
// Upstream's cores register both in CLK_VIDEO and change them with an OSD
// option or a video mode. Where the option comes from another clock (the PSX
// core's menu bits), its bits can land a clock apart, so one sample can mix
// old and new: a shape counts once two CLK_VIDEO samples in a row agree.
//
// All of it crosses together under a closed-loop toggle handshake: core_shape
// is loaded only once the last copy has been echoed, and held until then, so
// the host never reads one core's ARX beside another's ARY. Until the first
// copy the shape is 4:3, not rotated.
module fes_mister_aspect (
    input  wire        core_clk,       // CLK_VIDEO
    input  wire [12:0] arx,
    input  wire [12:0] ary,
    input  wire [1:0]  rotation,       // screen_rotate's, sys/arcade_video.v
    input  wire        clk,            // clk_sys
    output wire [12:0] shape_x,
    output wire [12:0] shape_y,
    output wire [1:0]  shape_rotation
);
    (* preserve, dont_merge *) reg [27:0] core_shape = {2'd0, 13'd4, 13'd3};
    (* preserve, dont_merge *) reg core_toggle = 1'b0;
    reg [27:0] sampled = {2'd0, 13'd4, 13'd3};
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *) reg [1:0] ack_sync = 2'b00;
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *) reg [1:0] toggle_sync = 2'b00;
    (* preserve, dont_merge *) reg seen = 1'b0;
    (* preserve, dont_merge *) reg [27:0] shape_q = {2'd0, 13'd4, 13'd3};
    always @(posedge core_clk) begin
        ack_sync <= {ack_sync[0], seen};
        sampled <= {rotation, arx, ary};
        if (core_toggle == ack_sync[1] && sampled == {rotation, arx, ary}) begin
            core_shape <= sampled;
            core_toggle <= ~core_toggle;
        end
    end
    always @(posedge clk) begin
        toggle_sync <= {toggle_sync[0], core_toggle};
        if (toggle_sync[1] != seen) begin
            shape_q <= core_shape;
            seen <= toggle_sync[1];
        end
    end
    assign {shape_rotation, shape_x, shape_y} = shape_q;
endmodule

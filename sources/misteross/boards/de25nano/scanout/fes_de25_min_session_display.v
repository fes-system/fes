// SPDX-License-Identifier: GPL-2.0-or-later
`include "fes_application.vh"
`include "fes_display_plane.vh"
// Minimal standard-core session display built over clk_sys fes_de25_min_scanout.
// Only the kernel-owned scanout CSR can publish memory. GP controls visibility
// and drain, and cannot submit a physical frame.
module fes_de25_min_session_display #(
    parameter [127:0] BUILD_ID = 128'd0,
    parameter [15:0] PICTURE_LEFT = 16'd312,
    parameter [15:0] PICTURE_TOP = 16'd90,
    parameter [15:0] PICTURE_WIDTH = 16'd656,
    parameter [15:0] PICTURE_HEIGHT = 16'd540,
    parameter [31:0] FIXED_GRANT_BASE = 32'd0,
    parameter [0:0] COMPLETE_FRAME_ACK = 1'b0,
    // Set where crop_960 is tied to a constant: a constant crop arm register
    // with an asynchronous reset is a reset synchroniser with constant output
    // (Design Assistant RES-50010). See fes_de25_min_scanout.v.
    parameter [0:0] CROP_RESET_SYNC = 1'b0
) (
    input  wire         machine_clk, clk_sys, reset_n, pixel_clk, pixel_reset_n, exec_reset,
    input  wire         clock_fault, display_ready, stream_ready,
    input  wire         crop_960,
    input  wire         request,
    input  wire [6:0]   opcode,
    input  wire [7:0]   index,
    input  wire [15:0]  argument,
    output wire         response_valid, response_error,
    output wire [15:0]  response_data,
    output wire         quiesced_sys,
    output wire [27:0]  video,
    output wire [23:0]  video_rgb,
    output wire         video_de, video_hs, video_vs,
    output wire         hdmi_vsync_toggle, hdmi_line16_toggle,
    output reg          ui_active = 1'b0,
    output wire         locked, faulted,
    input  wire [6:0]   address,
    input  wire         read, write,
    input  wire [3:0]   byteenable,
    input  wire [31:0]  writedata,
    output wire [31:0]  readdata,
    output wire         readdatavalid, writeresponsevalid,
    output wire [1:0]   response,
    output wire         waitrequest,
    output wire [31:0]  avm_address,
    output wire [6:0]   avm_burstcount,
    output wire         avm_read,
    output wire [15:0]  avm_byteenable,
    input  wire         avm_waitrequest,
    input  wire [127:0] avm_readdata,
    input  wire         avm_readdatavalid,
    input  wire [1:0]   avm_response
);
    wire running, drained, pending;
    wire [31:0] frame_sequence, underflows, errors;
    wire enable, quiesce;
    wire ctrl_request, ctrl_response_valid, ctrl_response_error;
    wire [6:0] ctrl_opcode;
    wire [7:0] ctrl_index;
    wire [15:0] ctrl_argument, ctrl_response_data;
    (* async_reg = "true" *) reg [1:0] execution_sync = 2'b11;
    (* async_reg = "true" *) reg [1:0] quiesced_sync = 2'b11;
    reg was_enabled = 1'b0;
    reg [31:0] opening_sequence = 32'd0;
    wire quiesced = drained && !ui_active && (!enable || quiesce);
    (* preserve, dont_merge *) reg quiesced_source = 1'b1;

    assign faulted = errors != 32'd0;
    assign locked = 1'b1;
    assign quiesced_sys = quiesced_sync[1];
    assign video = {1'b1, video_vs, video_hs, video_de, video_rgb};

    always @(posedge machine_clk) quiesced_sync <= {quiesced_sync[0], quiesced_source};
    always @(posedge clk_sys) begin
        quiesced_source <= quiesced;
        execution_sync <= {execution_sync[0], exec_reset};
        was_enabled <= enable;
        if (enable && !was_enabled) opening_sequence <= frame_sequence;
        if (!enable || quiesce || faulted || !running) ui_active <= 1'b0;
        else if (!ui_active && frame_sequence != opening_sequence) ui_active <= 1'b1;
    end

    fes_display_cdc crossing (
        .clk_sys(machine_clk), .pixel_clk(clk_sys), .request(request),
        .opcode(opcode), .index(index), .argument(argument),
        .response_valid(response_valid), .response_error(response_error), .response_data(response_data),
        .pixel_request(ctrl_request), .pixel_opcode(ctrl_opcode), .pixel_index(ctrl_index),
        .pixel_argument(ctrl_argument), .pixel_response_valid(ctrl_response_valid),
        .pixel_response_error(ctrl_response_error), .pixel_response_data(ctrl_response_data)
    );

    fes_menu_control #(.ALLOW_SUBMIT(1'b0), .FAULT_QUIESCE_ACK(1'b1),
        .PIXEL_FORMAT(16'(`FES_DISPLAY_PLANE_PIXEL_FORMAT_PREMULTIPLIED_RGBA)),
        .PICTURE_INFO(1'b1), .PICTURE_LEFT(PICTURE_LEFT), .PICTURE_TOP(PICTURE_TOP),
        .PICTURE_WIDTH(PICTURE_WIDTH), .PICTURE_HEIGHT(PICTURE_HEIGHT)) control (
        .clk(clk_sys), .request(ctrl_request), .opcode(ctrl_opcode), .index(ctrl_index),
        .argument(ctrl_argument), .exec_reset(execution_sync[1]), .drained(quiesced),
        .faulted(faulted), .submit_ready(1'b0), .external_pending(pending),
        .displayed_sequence(frame_sequence), .underflows(underflows),
        .response_valid(ctrl_response_valid), .response_error(ctrl_response_error),
        .response_data(ctrl_response_data), .enable(enable), .quiesce(quiesce),
        .submit_valid(), .submit_slot(), .submit_sequence()
    );

    fes_de25_min_scanout #(.BUILD_ID(BUILD_ID),
        .FIXED_GRANT_BASE(FIXED_GRANT_BASE), .COMPLETE_FRAME_ACK(COMPLETE_FRAME_ACK),
        .CROP_RESET_SYNC(CROP_RESET_SYNC)) memory (
        .clk_sys(clk_sys), .reset_n(reset_n), .pixel_clk(pixel_clk), .pixel_reset_n(pixel_reset_n),
        .clock_fault(clock_fault), .display_ready(display_ready), .stream_ready(stream_ready),
        .crop_960(crop_960), .address(address), .read(read), .write(write),
        .byteenable(byteenable), .writedata(writedata), .readdata(readdata),
        .readdatavalid(readdatavalid), .writeresponsevalid(writeresponsevalid),
        .response(response), .waitrequest(waitrequest), .avm_address(avm_address),
        .avm_burstcount(avm_burstcount), .avm_read(avm_read), .avm_byteenable(avm_byteenable),
        .avm_waitrequest(avm_waitrequest), .avm_readdata(avm_readdata),
        .avm_readdatavalid(avm_readdatavalid), .avm_response(avm_response),
        .video_rgb(video_rgb), .video_de(video_de), .video_hs(video_hs), .video_vs(video_vs),
        .hdmi_vsync_toggle(hdmi_vsync_toggle), .hdmi_line16_toggle(hdmi_line16_toggle),
        .scanout_running(running), .scanout_drained(drained), .scanout_pending(pending),
        .scanout_sequence(frame_sequence), .scanout_underflows(underflows), .scanout_errors(errors),
        .video_mode()
    );
endmodule

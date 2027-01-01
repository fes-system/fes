module fes_dreamcast_frame_export_tb (
    input logic clk, reset, hold, grant_valid, frame_start, fb_enable, scanout_239_enable,
    input logic monitor_tick,
    input logic [31:0] monitor_pcm,
    input logic field_number, vblank, start_render, frame_done, writing, writer, linear,
    input logic [18:0] scaler,
    input logic [22:2] address,
    input logic [31:0] grant_base,
    input logic fault_clear,
    output logic window_idle,
    output logic [2:0] fault_port,
    output logic fault_no_grant, fault_outside,
    input logic [1:0] fb_depth,
    input logic [29:0] fb_size,
    input logic [23:0] fb_address,
    output logic scanout_latch, capture_busy, capture_drop, capture_fault,
    input logic [24:0] guest_address,
    input logic guest_valid, guest_response_ready,
    output logic guest_ready, guest_response_valid,
    output logic [24:0] axi_address,
    output logic [7:0] axi_length,
    output logic axi_valid, axi_response_ready,
    input logic axi_ready, axi_response_valid, axi_last,
    input logic [1:0] axi_response,
    input logic [255:0] axi_data,
    output logic avm_write,
    output logic [27:0] avm_address,
    output logic [7:0] avm_burstcount,
    output logic [127:0] avm_writedata,
    output logic [15:0] avm_byteenable,
    input logic avm_waitrequest, write_response_valid, write_response_error
);
    logic memory_read, memory_ready, memory_fault;
    logic [22:4] memory_address;
    logic [7:0] memory_beats_after_first;
    logic [127:0] memory_pixels;
    logic win_read;
    logic [31:0] win_address;
    // The test observes the rebased byte address as 128-bit beat indices.
    assign avm_address = win_address[31:4];
    always @(posedge clk) if (!reset) assert (!win_read && win_address[3:0] == 0);
    logic skip_repeat, defer_capture, retry_capture, expire_capture, video_fault;
    fes_dreamcast_field_history field_history (
        .clk, .reset(reset || hold), .interrupted(video_fault || (capture_busy && frame_start)),
        .fb_address, .fb_size, .fb_depth, .fb_enable, .field_number, .scanout_latch, .scaler,
        .start_render, .frame_done, .writing, .writer, .linear, .address,
        .field_start(frame_start), .vblank, .defer_capture, .retry_capture, .skip_repeat, .expire_capture
    );
    fes_dreamcast_frame_capture_window capture (
        .clk, .reset_n(!reset), .hold, .grant_valid, .grant_base,
        .monitor_tick, .monitor_pcm,
        .fault_clear, .window_idle, .fault_port, .fault_no_grant, .fault_outside,
        .frame_start(frame_start || retry_capture || expire_capture),
        .fb_enable(fb_enable && !(defer_capture || skip_repeat || expire_capture)),
        .scanout_239_enable, .field_number, .fb_depth, .fb_size, .fb_address,
        .scanout_latch, .capture_busy, .capture_drop, .capture_fault, .video_fault,
        .memory_read, .memory_address, .memory_beats_after_first, .memory_ready, .memory_fault, .memory_pixels,
        .win_write(avm_write), .win_read, .win_address, .win_burstcount(avm_burstcount),
        .win_writedata(avm_writedata), .win_byteenable(avm_byteenable),
        .win_waitrequest(avm_waitrequest), .win_writeresponsevalid(write_response_valid),
        .win_response(write_response_error ? 2'b10 : 2'b00)
    );
    fes_dreamcast_video_read reader (
        .clk, .reset, .guest_address, .guest_length(8'd0), .guest_valid, .guest_response_ready,
        .guest_ready, .guest_response_valid, .video_read(memory_read),
        .video_address(memory_address), .video_beats_after_first(memory_beats_after_first),
        .video_ready(memory_ready), .video_fault(memory_fault), .video_pixels(memory_pixels),
        .memory_address(axi_address), .memory_length(axi_length),
        .memory_valid(axi_valid), .memory_response_ready(axi_response_ready),
        .memory_ready(axi_ready), .memory_response_valid(axi_response_valid), .memory_last(axi_last),
        .memory_response(axi_response), .memory_data(axi_data)
    );
endmodule

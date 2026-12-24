// SPDX-License-Identifier: MIT
`include "fes_computer.vh"

// DE10 system. DDR0 serves one 286 local bus beat at a time,
// DDR1 serves VGA, and DDR2 shares the frame buffers, display plane and
// ATA image. Only the presenter and display cross into the pixel domain.
module pc286_system #(
    parameter bit PROTECTED_ENTRY = 0
) (
    input wire clk, pixel_clk, pixel_locked,
    // The HPS's GP mailbox
    input wire [31:0] gpo,
    input wire [127:0] build_id,
    output wire [31:0] gpi,
    // Held execution (the audio's silence), fes_hps_ddr's hold and its resets
    output wire exec_reset,
    output reg ddr_hold,
    input wire p0_reset, p1_reset, p2_reset,
    // The plane's output, in pixel_clk
    output wire [27:0] video,
    // Mixer output at 48 kHz
    output wire signed [15:0] sample,
    // DDR port 0
    output wire [27:0] p0_address,
    output wire [7:0] p0_burstcount,
    output wire p0_read, p0_write,
    output wire [127:0] p0_writedata,
    output wire [15:0] p0_byteenable,
    input wire p0_waitrequest,
    input wire [127:0] p0_readdata,
    input wire p0_readdatavalid,
    // DDR port 1
    output wire [28:0] p1_address,
    output wire [7:0] p1_burstcount,
    output wire p1_read, p1_write,
    output wire [63:0] p1_writedata,
    output wire [7:0] p1_byteenable,
    input wire p1_waitrequest,
    input wire [63:0] p1_readdata,
    input wire p1_readdatavalid,
    // DDR port 2
    output wire [28:0] p2_address,
    output wire [7:0] p2_burstcount,
    output wire p2_read, p2_write,
    output wire [63:0] p2_writedata,
    output wire [7:0] p2_byteenable,
    input wire p2_waitrequest,
    input wire [63:0] p2_readdata,
    input wire p2_readdatavalid
);
    // ---- The mailbox and its storage endpoint
    wire display_request, display_response_valid, display_response_error, display_quiesced;
    wire [6:0] display_opcode;
    wire [7:0] display_index;
    wire [15:0] display_argument, display_response_data;
    wire storage_request, storage_response_valid, storage_response_error, execution_accepted;
    wire [6:0] storage_opcode;
    wire [7:0] storage_index;
    wire [15:0] storage_argument, storage_response_data;
    wire gp_request, gp_response_valid, gp_response_error;
    wire [15:0] gp_response_data;
    wire key_event_valid, key_event_accept, key_event_queued;
    wire [11:0] key_event_status;
    pc386_key_port key_port (
        .clk(clk), .request(gp_request), .opcode(storage_opcode),
        .response_valid(gp_response_valid), .response_error(gp_response_error), .response_data(gp_response_data),
        .storage_request(storage_request), .storage_response_valid(storage_response_valid),
        .storage_response_error(storage_response_error), .storage_response_data(storage_response_data),
        .event_valid(key_event_valid), .event_accept(key_event_accept), .event_queued(key_event_queued),
        .status(key_event_status)
    );
    /* verilator lint_off PINCONNECTEMPTY */
    fes_computer_mailbox_core #(
        .ENABLE_KEYBOARD_EVENTS(1), .ENABLE_AUDIO(1), .ENABLE_SESSION_DISPLAY(1),
        .ENABLE_ATA_DISK(1)
    ) gp_mailbox (
        .clk(clk), .gpo(gpo), .build_id(build_id), .gpi(gpi),
        .exec_reset(exec_reset), .keyboard_rows(), .controller_buttons(),
        .mouse_valid(), .mouse_dx(), .mouse_dy(), .mouse_buttons(), .mouse_ready(1'b0),
        .media_write_addr(), .media_write_data(), .media_write_enable(), .media_write_unit(),
        .media_write_ready(1'b0), .media_write_busy(1'b0), .media_changed(1'b0),
        .media_reset(1'b0), .media_frozen(),
        .media_read_req(), .media_read_addr(), .media_read_ready(1'b0), .media_read_data(8'd0),
        .save_ready(1'b0), .save_busy(1'b0), .save_size(15'd0),
        .unit0_state(), .unit0_size(), .unit1_state(), .unit1_size(),
        .display_request(display_request), .display_opcode(display_opcode),
        .display_index(display_index), .display_argument(display_argument),
        .display_response_valid(display_response_valid), .display_response_error(display_response_error),
        .display_response_data(display_response_data), .display_quiesced(display_quiesced),
        .storage_request(gp_request), .storage_opcode(storage_opcode), .storage_index(storage_index),
        .storage_argument(storage_argument), .storage_response_valid(gp_response_valid),
        .storage_response_error(gp_response_error), .storage_response_data(gp_response_data),
        .execution_accepted(execution_accepted)
    );
    wire [2:0] disk_state;
    wire [31:0] disk_sectors, disk_crc;
    wire [15:0] disk_cylinders;
    wire [4:0] disk_heads;
    wire [5:0] disk_spt;
    wire disk_verify_done, disk_verify_match, disk_frozen, disk_fenced, disk_writer_busy, disk_written;
    wire disk_dirty_clear, disk_dirty_clearing;
    wire [6:0] dirty_index;
    wire [15:0] dirty_word;
    fes_computer_storage #(.ENABLE_ATA_DISK(1)) storage (
        .clk(clk), .request(storage_request), .opcode(storage_opcode), .index(storage_index),
        .argument(storage_argument), .response_valid(storage_response_valid),
        .response_error(storage_response_error), .response_data(storage_response_data),
        .exec_reset(exec_reset), .execution_accepted(execution_accepted),
        .disk_state(disk_state), .disk_sectors(disk_sectors), .disk_cylinders(disk_cylinders),
        .disk_heads(disk_heads), .disk_spt(disk_spt), .disk_crc(disk_crc),
        .disk_verify_done(disk_verify_done), .disk_verify_match(disk_verify_match),
        .disk_frozen(disk_frozen), .disk_fenced(disk_fenced), .disk_busy(disk_writer_busy),
        .disk_written(disk_written), .disk_clear(disk_dirty_clear), .disk_clearing(disk_dirty_clearing),
        .disk_dirty_index(dirty_index), .disk_dirty_word(dirty_word),
        .machine_settings(), .cmos_write(1'b0), .cmos_byte_index(7'd0), .cmos_byte(8'd0),
        .cmos_load(1'b0), .cmos_load_pair(6'd0), .cmos_load_word(), .cmos_clock_index(),
        .cmos_clock_pair(16'd0), .wall_apply(), .wall_year(), .wall_month(), .wall_day(),
        .wall_hour(), .wall_minute(), .wall_second(), .wall_weekday()
    );
    /* verilator lint_on PINCONNECTEMPTY */
    wire verifying = disk_state == 3'(`FES_COMPUTER_DISK_STATE_VERIFYING);
    wire disk_present = disk_state == 3'(`FES_COMPUTER_MEDIA_STATE_READY);

    // Stop at a bus boundary. No new ATA command can arrive after the
    // grant. Let accepted stores finish before the DDR guard takes over.
    // The CRC engine can use port 2 while execution stays in reset.
    wire bus_held, memory_idle, memory_ready;
    reg drained = 1'b1, machine_held = 1'b1, memory_reset = 1'b1, reset = 1'b1;
    initial ddr_hold = 1'b1;
    always @(posedge clk) begin
        drained <= exec_reset && (drained || (bus_held && memory_idle && !disk_writer_busy));
        machine_held <= drained && (machine_held || p0_reset);
        ddr_hold <= drained && !verifying;
        memory_reset <= machine_held || p0_reset || p1_reset || p2_reset;
        reset <= machine_held || p0_reset || p1_reset || p2_reset || !memory_ready;
    end

    wire ram_valid, mem_write, ram_done;
    wire [23:0] mem_address;
    wire [1:0] mem_lanes;
    wire [15:0] mem_wdata, ram_rdata;
    wire disk_valid, disk_write, disk_ready, disk_rvalid;
    wire [23:0] disk_address;
    wire [63:0] disk_wdata, disk_rdata;
    wire [28:0] capture_address, aux_address;
    wire [7:0] capture_burstcount, aux_burstcount, aux_byteenable;
    wire [63:0] capture_writedata, aux_writedata;
    wire capture_write, capture_waitrequest, aux_read, aux_write, aux_waitrequest, aux_readdatavalid;
    wire [1:0] frame_buffer, present_buffer;
    wire [9:0] frame_width, frame_height;
    wire [15:0] frame_sequence;
    wire speaker;
    /* verilator lint_off PINCONNECTEMPTY */
    pc286_machine #(.PROTECTED_ENTRY(PROTECTED_ENTRY)) machine (
        .clk(clk), .reset(reset), .stop_cpu(exec_reset), .bus_held(bus_held),
        .cpu_tick(), .halted(), .unsupported(), .debug_valid(), .debug_byte(), .speaker(speaker),
        .ram_valid(ram_valid), .mem_write(mem_write), .mem_address(mem_address),
        .mem_lanes(mem_lanes), .mem_wdata(mem_wdata), .ram_done(ram_done), .ram_rdata(ram_rdata),
        .key_event_valid(key_event_valid), .key_event_code(storage_index),
        .key_event_press(storage_argument[0]), .key_event_accept(key_event_accept),
        .key_event_queued(key_event_queued), .key_event_status(key_event_status),
        .disk_sectors(disk_present ? disk_sectors : 32'd0), .disk_cylinders(disk_cylinders),
        .disk_heads(disk_heads), .disk_spt(disk_spt),
        .disk_valid(disk_valid), .disk_write(disk_write), .disk_address(disk_address), .disk_wdata(disk_wdata),
        .disk_ready(disk_ready), .disk_rvalid(disk_rvalid), .disk_rdata(disk_rdata),
        .dirty_index(dirty_index), .dirty_word(dirty_word), .frozen(disk_frozen),
        .dirty_clear(disk_dirty_clear), .dirty_clearing(disk_dirty_clearing),
        .writer_busy(disk_writer_busy), .fenced(disk_fenced), .written(disk_written),
        .p1_address(p1_address), .p1_burstcount(p1_burstcount), .p1_read(p1_read), .p1_write(p1_write),
        .p1_writedata(p1_writedata), .p1_byteenable(p1_byteenable), .p1_waitrequest(p1_waitrequest),
        .p1_readdata(p1_readdata), .p1_readdatavalid(p1_readdatavalid),
        .p2_address(capture_address), .p2_burstcount(capture_burstcount), .p2_write(capture_write),
        .p2_writedata(capture_writedata), .p2_waitrequest(capture_waitrequest),
        .frame_buffer(frame_buffer), .present_buffer(present_buffer), .frame_width(frame_width),
        .frame_height(frame_height), .frame_sequence(frame_sequence), .frame_done(),
        .scanout_underflows(), .capture_drops()
    );
    /* verilator lint_on PINCONNECTEMPTY */

    pc286_memory memory (
        .clk(clk), .reset(memory_reset), .ready(memory_ready),
        .valid(ram_valid && !reset), .write(mem_write), .address(mem_address),
        .lanes(mem_lanes), .wdata(mem_wdata), .done(ram_done), .rdata(ram_rdata), .idle(memory_idle),
        .p0_address(p0_address), .p0_burstcount(p0_burstcount), .p0_read(p0_read), .p0_write(p0_write),
        .p0_writedata(p0_writedata), .p0_byteenable(p0_byteenable), .p0_waitrequest(p0_waitrequest),
        .p0_readdata(p0_readdata), .p0_readdatavalid(p0_readdatavalid)
    );

    pc386_disk disk (
        .clk(clk), .reset(p2_reset), .verify(verifying), .sectors(disk_sectors), .crc(disk_crc),
        .verify_done(disk_verify_done), .verify_match(disk_verify_match),
        .disk_valid(disk_valid), .disk_write(disk_write), .disk_address(disk_address), .disk_wdata(disk_wdata),
        .disk_ready(disk_ready), .disk_rvalid(disk_rvalid), .disk_rdata(disk_rdata),
        .aux_address(aux_address), .aux_burstcount(aux_burstcount), .aux_read(aux_read),
        .aux_write(aux_write), .aux_writedata(aux_writedata), .aux_byteenable(aux_byteenable),
        .aux_waitrequest(aux_waitrequest), .aux_readdatavalid(aux_readdatavalid), .readdata(p2_readdata)
    );

    // Count the high part of every 48 kHz interval, including short
    // speaker pulses between sample ticks. Remove the running DC level.
    wire sample_tick;
    pc386_rate #(.N(3), .D(6250)) rate (.clk(clk), .reset(reset), .tick(sample_tick));
    reg [11:0] high;
    wire [11:0] total = high + {11'd0, speaker};
    reg signed [23:0] dc;
    wire signed [23:0] delta = $signed({1'b0, total, 11'd0}) - dc;
    reg signed [15:0] pcm;
    always @(posedge clk) begin
        if (reset) begin
            high <= 0;
            dc <= 0;
            pcm <= 0;
        end else if (sample_tick) begin
            high <= 0;
            dc <= dc + (delta >>> 8);
            pcm <= delta[23:8];
        end else high <= total;
    end
    assign sample = pcm;

    wire [27:0] presenter_video;
    /* verilator lint_off PINCONNECTEMPTY */
    (* async_reg = "true" *) reg [1:0] pixel_reset_sync;
    always @(posedge pixel_clk) pixel_reset_sync <= {pixel_reset_sync[0], reset || !pixel_locked};
    wire pixel_reset = pixel_reset_sync[1];
    initial pixel_reset_sync = 2'b11;
    // The 720p timing follows the pixel PLL alone, not the machine.
    (* async_reg = "true" *) reg [1:0] timing_reset_sync;
    always @(posedge pixel_clk) timing_reset_sync <= {timing_reset_sync[0], !pixel_locked};
    wire timing_reset = timing_reset_sync[1];
    initial timing_reset_sync = 2'b11;

    wire [28:0] present_address;
    wire [7:0] present_burstcount;
    wire present_read, present_waitrequest, present_readdatavalid;
    pc386_presenter presenter (
        .clk(clk), .reset(reset),
        .frame_buffer(frame_buffer), .frame_width(frame_width), .frame_height(frame_height),
        .frame_sequence(frame_sequence), .present_buffer(present_buffer),
        .ddr_address(present_address), .ddr_burstcount(present_burstcount), .ddr_read(present_read),
        .ddr_waitrequest(present_waitrequest), .ddr_readdata(p2_readdata),
        .ddr_readdatavalid(present_readdatavalid),
        .pixel_clk(pixel_clk), .pixel_reset(pixel_reset), .timing_reset(timing_reset),
        .video(presenter_video), .underflows(), .frames_shown()
    );

    wire plane_hold, plane_ddr_reset, plane_ddr_drained, plane_read, plane_waitrequest, plane_readdatavalid;
    wire [27:0] plane_address;
    wire [7:0] plane_burstcount;
    wire [127:0] plane_readdata;
    wire [28:0] bridge_address;
    wire [7:0] bridge_burstcount;
    wire bridge_read, bridge_waitrequest, bridge_readdatavalid;
    fes_display_plane #(
        .PICTURE_LEFT(16'd160), .PICTURE_TOP(16'd0), .PICTURE_WIDTH(16'd960), .PICTURE_HEIGHT(16'd720)
    ) display (
        .clk_sys(clk), .pixel_clk(pixel_clk), .reset_hold(!pixel_locked), .exec_reset(reset),
        .request(display_request), .opcode(display_opcode), .index(display_index), .argument(display_argument),
        .response_valid(display_response_valid), .response_error(display_response_error),
        .response_data(display_response_data), .quiesced_sys(display_quiesced),
        .machine(presenter_video), .video(video), .ui_active(), .locked(), .displayed_sequence(),
        .underflows(), .faulted(),
        .ddr_hold(plane_hold), .ddr_reset(plane_ddr_reset), .ddr_drained(plane_ddr_drained),
        .ddr_address(plane_address), .ddr_burstcount(plane_burstcount), .ddr_read(plane_read),
        .ddr_waitrequest(plane_waitrequest), .ddr_readdata(plane_readdata), .ddr_readdatavalid(plane_readdatavalid)
    );
    pc386_plane_bridge bridge (
        .clk(clk), .reset(reset), .pixel_clk(pixel_clk), .pixel_reset(pixel_reset),
        .ddr_hold(plane_hold), .ddr_reset(plane_ddr_reset), .ddr_drained(plane_ddr_drained),
        .plane_address(plane_address), .plane_burstcount(plane_burstcount), .plane_read(plane_read),
        .plane_waitrequest(plane_waitrequest), .plane_readdata(plane_readdata),
        .plane_readdatavalid(plane_readdatavalid),
        .port_address(bridge_address), .port_burstcount(bridge_burstcount), .port_read(bridge_read),
        .port_waitrequest(bridge_waitrequest), .port_readdata(p2_readdata), .port_readdatavalid(bridge_readdatavalid)
    );

    pc386_port2 port2 (
        .clk(clk), .reset(p2_reset),
        .plane_address(bridge_address), .plane_burstcount(bridge_burstcount), .plane_read(bridge_read),
        .plane_waitrequest(bridge_waitrequest), .plane_readdatavalid(bridge_readdatavalid),
        .present_address(present_address), .present_burstcount(present_burstcount), .present_read(present_read),
        .present_waitrequest(present_waitrequest), .present_readdatavalid(present_readdatavalid),
        .capture_address(capture_address), .capture_burstcount(capture_burstcount), .capture_write(capture_write),
        .capture_writedata(capture_writedata), .capture_waitrequest(capture_waitrequest),
        .ems_address(29'd0), .ems_read(1'b0), .ems_write(1'b0), .ems_writedata(64'd0),
        .ems_byteenable(8'd0), .ems_waitrequest(), .ems_readdatavalid(),
        .aux_address(aux_address), .aux_burstcount(aux_burstcount), .aux_read(aux_read), .aux_write(aux_write),
        .aux_writedata(aux_writedata),
        .aux_byteenable(aux_byteenable), .aux_waitrequest(aux_waitrequest), .aux_readdatavalid(aux_readdatavalid),
        .fdc_address(29'd0), .fdc_burstcount(8'd0), .fdc_read(1'b0), .fdc_write(1'b0),
        .fdc_writedata(64'd0), .fdc_byteenable(8'd0), .fdc_waitrequest(), .fdc_readdatavalid(),
        .atapi_address(29'd0), .atapi_burstcount(8'd1), .atapi_read(1'b0), .atapi_write(1'b0),
        .atapi_writedata(64'd0), .atapi_byteenable(8'd0), .atapi_waitrequest(), .atapi_readdatavalid(),
        .cdda_address(29'd0), .cdda_burstcount(8'd1), .cdda_read(1'b0), .cdda_write(1'b0),
        .cdda_writedata(64'd0), .cdda_byteenable(8'd0), .cdda_waitrequest(), .cdda_readdatavalid(),
        .mpu_address(29'd0), .mpu_burstcount(8'd1), .mpu_read(1'b0), .mpu_write(1'b0),
        .mpu_writedata(64'd0), .mpu_byteenable(8'd0), .mpu_waitrequest(), .mpu_readdatavalid(),
        .address(p2_address), .burstcount(p2_burstcount), .read(p2_read), .write(p2_write),
        .writedata(p2_writedata), .byteenable(p2_byteenable), .waitrequest(p2_waitrequest),
        .readdatavalid(p2_readdatavalid)
    );
    /* verilator lint_on PINCONNECTEMPTY */
endmodule

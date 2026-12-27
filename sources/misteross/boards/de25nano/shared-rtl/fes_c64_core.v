// SPDX-License-Identifier: GPL-2.0-or-later
`include "fes_computer.vh"
`include "c64_bus.vh"
// Commodore 64 machine, control and media for a board without linked ROM
// lanes (fes.computer 1.1 with
// fes.fabric.firmware-upload). The machine sources are the DE10 core's; this
// replaces its shell. The fes.machine.model setting chooses the machine: bits
// [1:0] are the video region (C64_REGION_*) and bit [2] fits the MOS8580. clk_sys is the machine's 52.224 MHz. The 36 KiB of
// firmware arrives through the mailbox front end before execution can be
// released. The D64 uses the board SDRAM through the media port. Both
// cartridge sockets are vacant. The machine hands its pixel-clock picture
// to the session display.
// Board wrappers own clocks, HPS transport, HDMI and audio serialization.
// No FPGA-family primitive belongs here.
module fes_c64_core #(
    parameter [127:0] BUILD_ID = 128'd0
) (
    input wire clk_sys, reset_hold,
    input wire [31:0] gpo,
    output wire [31:0] gpi,
    output wire exec_reset,
`ifdef FES_DE25_NATIVE_C64
    input wire pixel_clk,
    output reg [31:0] fetch_count = 32'd0,
    output reg [15:0] fetch_address = 16'd0,
    output wire [27:0] machine_video,
`else
    output wire raw_pixel_valid,
    output wire [8:0] raw_pixel_x,
    output wire [8:0] raw_pixel_y,
    output wire [3:0] raw_pixel_color,
    output wire raw_frame_done,
    // 1 for the 247-line, NTSC-colored picture; 0 for the 272-line PAL one.
    output reg raw_ntsc = 1'b0,
`endif
    output wire signed [15:0] audio_sample,
    output wire display_request,
    output wire [6:0] display_opcode,
    output wire [7:0] display_index,
    output wire [15:0] display_argument,
    input wire display_response_valid, display_response_error,
    input wire [15:0] display_response_data,
    input wire display_quiesced,
    // Board SDRAM, one halfword a command (fes_de25_sdram).
    input wire sdram_reset,
    output wire [31:0] sdram_address,
    output wire sdram_read, sdram_write,
    output wire [15:0] sdram_writedata,
    output wire [1:0] sdram_byteenable,
    input wire sdram_waitrequest,
    input wire [15:0] sdram_readdata,
    input wire sdram_readdatavalid, sdram_writeresponsevalid
);
    localparam [31:0] FIRMWARE_BYTES = 32'd36864;
    // One register drives the machine's reset input, so the mailbox's execution
    // hold and the transport level each reach a single register.
    (* preserve, dont_merge *) reg machine_reset = 1'b1;
    always @(posedge clk_sys) machine_reset <= exec_reset || reset_hold;
    wire [31:0] mailbox_gpo, mailbox_gpi;
    wire [15:0] firmware_write_addr, firmware_write_data;
    wire [1:0] firmware_write_enable;
    fes_firmware_upload #(.AW(16), .BYTES(FIRMWARE_BYTES)) firmware (
        .clk(clk_sys), .gpo(gpo), .gpi(gpi),
        .mailbox_gpo(mailbox_gpo), .mailbox_gpi(mailbox_gpi), .exec_reset(exec_reset),
        .ready(), .write_addr(firmware_write_addr), .write_data(firmware_write_data),
        .write_enable(firmware_write_enable), .write_ready(1'b1)
    );

    wire [143:0] keyboard_rows;
    wire [15:0] controller_buttons;
`ifdef FES_DE25_NATIVE_C64
    localparam C64_MEDIA = 0;
`else
    localparam C64_MEDIA = 1;
`endif
    wire [23:0] media_write_addr;
    wire media_write_unit, media_frozen, media_write_busy, media_changed;
    wire snapshot_req, snapshot_ready;
    wire [19:0] snapshot_addr;
    wire [7:0] snapshot_data;
    wire [1:0] unit1_state;
    wire [31:0] unit1_size;
    wire [23:0] tape_addr;
    wire [7:0] tape_byte;
    wire tape_fetch, tape_accepted;
    wire [15:0] media_write_data;
    wire [1:0] media_write_enable, unit0_state;
    wire media_write_ready;
    wire storage_request, storage_response_valid, storage_response_error, execution_accepted;
    wire [6:0] storage_opcode;
    wire [7:0] storage_index;
    wire [15:0] storage_argument, storage_response_data;
    wire [3:0] model;
    fes_computer_mailbox_core #(
        .ENABLE_KEYBOARD(1), .ENABLE_PORTS(1), .ENABLE_AUDIO(1), .ENABLE_C64_DISK(1),
        .ENABLE_C64_DISK_WRITE(C64_MEDIA), .ENABLE_C64_TAPE(C64_MEDIA),
        .ENABLE_SESSION_DISPLAY(1), .ENABLE_PERSISTENCE(1), .ENABLE_MACHINE_MODEL(1),
`ifdef FES_DE25_NATIVE_C64
        .ENABLE_HPS_DDR_WINDOW(0),
`else
        .ENABLE_HPS_DDR_WINDOW(1),
`endif
        .ENABLE_MEDIA_BACKPRESSURE(1),
        .MEDIA_AW(24),
        .UNIT0_MIN(`FES_COMPUTER_C64_DISK_BYTES),
        .UNIT0_MAX(`FES_COMPUTER_C64_DISK_BYTES)
    ) gp_mailbox (
        .clk(clk_sys), .gpo(mailbox_gpo), .build_id(BUILD_ID), .gpi(mailbox_gpi),
        .exec_reset(exec_reset), .keyboard_rows(keyboard_rows),
        .controller_buttons(controller_buttons),
        .mouse_valid(), .mouse_dx(), .mouse_dy(), .mouse_buttons(), .mouse_ready(1'b0),
        .media_write_busy(media_write_busy), .media_changed(media_changed),
        .media_reset(1'b0), .media_frozen(media_frozen),
        .media_read_req(snapshot_req), .media_read_addr(snapshot_addr),
        .media_read_ready(snapshot_ready), .media_read_data(snapshot_data),
        .save_ready(1'b0), .save_busy(1'b0), .save_size(15'd0),
        .media_write_addr(media_write_addr), .media_write_data(media_write_data),
        .media_write_enable(media_write_enable), .media_write_unit(media_write_unit),
        .media_write_ready(media_write_ready),
        .unit0_state(unit0_state), .unit0_size(),
        .unit1_state(unit1_state), .unit1_size(unit1_size),
        .display_request(display_request), .display_opcode(display_opcode),
        .display_index(display_index), .display_argument(display_argument),
        .display_response_valid(display_response_valid),
        .display_response_error(display_response_error),
        .display_response_data(display_response_data),
        .display_quiesced(display_quiesced),
        .storage_request(storage_request), .storage_opcode(storage_opcode),
        .storage_index(storage_index), .storage_argument(storage_argument),
        .storage_response_valid(storage_response_valid),
        .storage_response_error(storage_response_error),
        .storage_response_data(storage_response_data),
        .execution_accepted(execution_accepted)
    );
    // Values are named in cores/fes-c64/fes/options.json.
    fes_machine_model #(.MODEL_MAX(4'd5), .MEMORY_MAX(4'd0)) settings (
        .clk(clk_sys), .exec_reset(exec_reset), .execution_accepted(execution_accepted),
        .request(storage_request), .opcode(storage_opcode), .index(storage_index),
        .argument(storage_argument), .response_valid(storage_response_valid),
        .response_error(storage_response_error), .response_data(storage_response_data),
        .model(model), .memory()
    );
`ifndef FES_DE25_NATIVE_C64
    always @(posedge clk_sys) raw_ntsc <= model[1:0] == 2'd1 || model[1:0] == 2'd2;
`endif

    wire disk_fetch, disk_fetch_ready;
    wire [17:0] disk_addr;
    wire [7:0] disk_byte;
    wire [17:0] guest_addr;
    wire [7:0] guest_data;
    wire guest_write, guest_accepted;
    // Rank 0 holds the disk at 0 and the tape at 16 MiB. A tape upload
    // may coincide with a drive commit. Keep the grant through the SDRAM
    // response and drop write_enable for one cycle between commands.
    localparam IDLE = 2'd0, HOST = 2'd1, DRIVE = 2'd2;
    reg [1:0] grant = IDLE;
    wire written;
    always @(posedge clk_sys) begin
        if (sdram_reset || written) grant <= IDLE;
        else if (grant == IDLE) begin
            if (guest_write) grant <= DRIVE;
            else if (media_write_enable[0]) grant <= HOST;
        end
    end
    assign media_write_ready = grant == HOST && written;
    assign guest_accepted = grant == DRIVE && written;
    // The three readers hold their addresses until accepted. The SDRAM
    // store compares the full halfword tag on each hit, so switching the
    // selected client cannot deliver a pending read to a different address.
    wire tape_request = tape_fetch && !exec_reset;
    wire fetched;
    assign tape_accepted = tape_request && fetched;
    assign snapshot_ready = !tape_request && snapshot_req && fetched;
    assign disk_fetch_ready = !tape_request && !snapshot_req && fetched;
    assign tape_byte = disk_byte;
    assign snapshot_data = disk_byte;
    fes_media_sdram #(.BASE(32'd0), .AW(25)) media_store (
        .clk(clk_sys), .reset(sdram_reset),
        .write_addr(grant == DRIVE ? {7'd0,guest_addr} : {media_write_unit,media_write_addr}),
        .write_data(grant == DRIVE ? {8'd0,guest_data} : media_write_data),
        .write_enable(grant == DRIVE ? 2'b01 : grant == HOST ? media_write_enable : 2'b00),
        .write_ready(written),
        .stream_enable(1'b0), .stream_bytes(26'd0),
        .stream_valid(), .stream_data(), .stream_take(1'b0),
        .fetch(tape_request || snapshot_req || disk_fetch),
        .fetch_addr(tape_request ? {1'b1,tape_addr} :
                    snapshot_req ? {5'd0,snapshot_addr} : {7'd0,disk_addr}),
        .fetch_ready(fetched), .fetch_data(disk_byte),
        .address(sdram_address), .read(sdram_read), .write(sdram_write),
        .writedata(sdram_writedata), .byteenable(sdram_byteenable),
        .waitrequest(sdram_waitrequest), .readdata(sdram_readdata),
        .readdatavalid(sdram_readdatavalid), .writeresponsevalid(sdram_writeresponsevalid)
    );

    wire [7:0] red, green, blue;
    wire machine_de, machine_hs, machine_vs;
`ifdef FES_DE25_NATIVE_C64
    wire decoded;
    wire [15:0] decoded_address;
    always @(posedge clk_sys) begin
        if (!exec_reset && !reset_hold && decoded) begin
            fetch_count <= fetch_count + 1'b1;
            fetch_address <= decoded_address;
        end
    end
`endif
    /* verilator lint_off PINCONNECTEMPTY */
    c64_machine machine (
        .clk_sys(clk_sys), .reset(machine_reset),
        .region(model[1:0]), .sid_8580(model[2]),
        .keyboard_rows(keyboard_rows), .controller_buttons(controller_buttons),
        .media_frozen(media_frozen || !C64_MEDIA),
        .media_write_busy(media_write_busy), .media_changed(media_changed),
        .guest_addr(guest_addr), .guest_data(guest_data),
        .guest_write(guest_write), .guest_accepted(guest_accepted),
        .tape_ready(!sdram_reset && unit1_state == 2'(`FES_COMPUTER_MEDIA_STATE_READY)),
        .tape_size(unit1_size[24:0]), .tape_fetch(tape_fetch), .tape_addr(tape_addr),
        .tape_fetch_ready(tape_accepted), .tape_byte(tape_byte),
        .disk_addr(disk_addr), .disk_byte(disk_byte),
        .disk_fetch(disk_fetch), .disk_fetch_ready(disk_fetch_ready),
        .disk_ready(!sdram_reset && unit0_state == 2'(`FES_COMPUTER_MEDIA_STATE_READY)),
        .slot1_request(), .slot2_request(),
        .slot1_response(`C64_BUS_RSP'd0), .slot2_response(`C64_BUS_RSP'd0),
`ifdef FES_DE25_NATIVE_C64
        .video_clk(pixel_clk),
        .red(red), .green(green), .blue(blue), .de(machine_de), .hsync(machine_hs), .vsync(machine_vs),
        .decoded(decoded), .decoded_address(decoded_address),
`else
        .video_clk(1'b0),
        .red(red), .green(green), .blue(blue), .de(machine_de), .hsync(machine_hs), .vsync(machine_vs),
        .raw_pixel_valid(raw_pixel_valid), .raw_pixel_x(raw_pixel_x), .raw_pixel_y(raw_pixel_y),
        .raw_pixel_color(raw_pixel_color), .raw_frame_done(raw_frame_done),
`endif
        .audio_sample(audio_sample),
        .debug_stage(), .debug_error(), .debug_iec(), .debug_pc(),
        .firmware_write_addr(firmware_write_addr), .firmware_write_data(firmware_write_data),
        .firmware_write_enable(firmware_write_enable)
    );
    /* verilator lint_on PINCONNECTEMPTY */
`ifdef FES_DE25_NATIVE_C64
    assign machine_video = {1'b1, machine_vs, machine_hs, machine_de, red, green, blue};
`else
    wire unused_machine_video = ^{machine_vs, machine_hs, machine_de, red, green, blue};
`endif
endmodule

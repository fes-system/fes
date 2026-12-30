// SPDX-License-Identifier: GPL-3.0-or-later
`include "fes_computer.vh"
`include "fes_pc386_atapi_cd.vh"
// The CD-i 490 player for a board without linked ROM lanes (fes.computer 1.0
// with fes.fabric.firmware-upload). The machine is cores/fes-cdi's cdi_490
// (cdi_core with the FMV board in its digital-video slot); this is its shell:
// the upload, the mailbox, the board SDRAM controller, the picture as capture
// lines and the sound as held samples.
//
// Clocks. clk is the machine's 30 MHz. mem_clk is the SDRAM controller's 90
// MHz, from the same PLL with its rising edges on clk's; cap_clk reads the
// SDRAM's words at the phase fes_sdram_de25 is given. cdi_memory owns the
// crossing between clk and mem_clk.
//
// Resets. cold_reset (asynchronous, while the PLL is held) restarts the SDRAM
// controller; nothing else does. A hold, a guest reset or a missing image
// holds the machine only, so the ROM in SDRAM and its refresh survive it.
//
// The ROMs arrive as one 640 KiB image through the mailbox front end while
// the machine is held: the 512 KiB system ROM, then the FMV board's 128 KiB
// ROM; each pair a halfword write through cdi_490's load port (whose
// halfword addresses are the image's), the even byte in the upper half as
// the 68070 reads it.
//
// The picture. Every pixel the MCD212 shows, through the 490's switch (the
// FMV board's plane where the MCD212's VSD asks) (768 or 720 to a line, two
// for each normal-resolution pixel) is sent as BGRX8888 (FVC1), four to a
// 128-bit beat, pixel 0 in the low word. Each field is a frame of its own:
// its width and height are the previous field's, so the first field after a
// change is not sent. Interlaced pictures are sent a field at a time.
// The MCD212 keeps 240 or 280 active lines in both fields; interlace adds
// one blanked line after the even field's active window. This shell counts
// lines from one active-window end to the next, so the extra line is
// measured with the following field. Successive counts that differ by one
// mark the capture interlaced. The longer count belongs to the odd field,
// whose predecessor was the longer even field.
//
// The sound. cdi_490's two channels are held between its samples; the board
// serializes them at 48 kHz, so 37.8 and 18.9 kHz ADPCM and the board's
// MPEG audio (44.1, 48 or 32 kHz, on the machine's clock) are repeated or
// dropped, not resampled.
//
// The disc. The runtime serves it (fes.media.atapi-cd, unit 3, with no ATA
// disk beside it): pc386_atapi_media answers the unit's DiskInfo and
// DiskControl, every other Disk operation is answered as a unit with no disk
// interface, and cdi_disc_ring reads the disc's frames from the runtime's CD
// page and ring through cd_* (a 64-bit word-addressed master in the HPS DDR
// window at CD_BASE, held by cd_hold, the window port's reset, until it is
// granted).
//
// Input. cdi_pointer makes the mailbox's mouse and two pads the player's two
// pointing devices, both relative; the absolute kind, for a light gun, is not
// connected.
// No FPGA-family primitive belongs here.
module fes_cdi_core #(
    parameter [127:0] BUILD_ID = 128'd0,
    // The CD page's byte address on cd_* (its window offset, plus whatever
    // base the board's window takes).
    parameter [31:0] CD_BASE = 32'(`FES_PC386_ATAPI_CD_CONTROL_OFFSET),
    // fes_sdram_de25's timing: the board's.
    parameter integer SDRAM_CLK_PS = 11111,
    parameter integer SDRAM_CAS = 3,
    parameter integer SDRAM_READ_SAMPLE_PS = 15564,
    parameter integer SDRAM_CAPTURE_PS = 10008,
    parameter integer SDRAM_REFRESH_POSTPONE = 8,
    parameter integer SDRAM_T_INIT_PS = 100000000
) (
    input  wire         clk,
    input  wire         mem_clk,
    input  wire         cap_clk,
    input  wire         cold_reset,
    input  wire         reset_hold,
    input  wire [31:0]  gpo,
    output wire [31:0]  gpi,
    output wire         exec_reset,
    output wire         machine_held,
    output reg          cap_line_we = 1'b0,
    output reg  [9:0]   cap_line_y = 10'd0,
    output reg  [7:0]   cap_line_beat = 8'd0,
    output reg  [127:0] cap_line_data = 128'd0,
    output reg          cap_frame_done = 1'b0,
    output reg  [9:0]   cap_frame_width = 10'd0,
    output reg  [9:0]   cap_frame_height = 10'd0,
    output reg  [7:0]   cap_frame_beats = 8'd0,
    output reg          cap_frame_interlaced = 1'b0,
    output reg          cap_frame_field = 1'b0,
    output wire signed [15:0] audio_left,
    output wire signed [15:0] audio_right,
    output wire         display_request,
    output wire [6:0]   display_opcode,
    output wire [7:0]   display_index,
    output wire [15:0]  display_argument,
    input  wire         display_response_valid,
    input  wire         display_response_error,
    input  wire [15:0]  display_response_data,
    input  wire         display_quiesced,
    output wire         dram_clk,
    output wire         dram_cke,
    output wire [12:0]  dram_addr,
    output wire [1:0]   dram_ba,
    output wire [1:0]   dram_cs_n,
    output wire [1:0]   dram_dqm,
    output wire         dram_ras_n,
    output wire         dram_cas_n,
    output wire         dram_we_n,
    input  wire [15:0]  dq_i,
    output wire [15:0]  dq_o,
    output wire         dq_oe,
    // The disc's window port: 64-bit words, the window's word addresses.
    input  wire         cd_hold,
    output wire [28:0]  cd_address,
    output wire         cd_read,
    output wire         cd_write,
    output wire [63:0]  cd_writedata,
    output wire [7:0]   cd_byteenable,
    input  wire         cd_waitrequest,
    input  wire         cd_readdatavalid,
    input  wire [63:0]  cd_readdata
);
    localparam integer ROM_BYTES = 655360;
    localparam [15:0] E_INDEX = 16'(`FES_COMPUTER_ERROR_INVALID_INDEX);
    localparam [15:0] E_ARGUMENT = 16'(`FES_COMPUTER_ERROR_INVALID_ARGUMENT);
    localparam [15:0] E_STATE = 16'(`FES_COMPUTER_ERROR_INVALID_STATE);

    wire        storage_request, storage_response_valid, storage_response_error;
    wire [6:0]  storage_opcode;
    wire [7:0]  storage_index;
    wire [15:0] storage_argument, storage_response_data;
    wire        cd_active;

    wire [31:0] mailbox_gpo, mailbox_gpi;
    wire [19:0] firmware_write_addr;
    wire [15:0] firmware_write_data;
    wire [1:0]  firmware_write_enable;
    wire        firmware_write_ready;
    fes_firmware_upload #(.AW(20), .BYTES(ROM_BYTES)) firmware (
        .clk(clk), .gpo(gpo), .gpi(gpi),
        .mailbox_gpo(mailbox_gpo), .mailbox_gpi(mailbox_gpi), .exec_reset(exec_reset),
        .ready(), .write_addr(firmware_write_addr), .write_data(firmware_write_data),
        .write_enable(firmware_write_enable), .write_ready(firmware_write_ready)
    );

    wire        mouse_valid;
    wire signed [15:0] mouse_dx, mouse_dy;
    wire [1:0]  mouse_buttons;
    wire [15:0] controller_buttons;
    /* verilator lint_off PINCONNECTEMPTY */
    // The keyboard is reported because the DE25 standard shell requires it;
    // the player has none, so its rows go nowhere.
    fes_computer_mailbox_core #(
        .ENABLE_KEYBOARD(1), .ENABLE_PORTS(1), .ENABLE_MOUSE(1), .ENABLE_AUDIO(1), .ENABLE_SESSION_DISPLAY(1), .ENABLE_HPS_DDR_WINDOW(1), .ENABLE_ATAPI_CD(1)
    ) gp_mailbox (
        .clk(clk), .gpo(mailbox_gpo), .build_id(BUILD_ID), .gpi(mailbox_gpi),
        .exec_reset(exec_reset), .keyboard_rows(), .controller_buttons(controller_buttons),
        .mouse_valid(mouse_valid), .mouse_dx(mouse_dx), .mouse_dy(mouse_dy), .mouse_buttons(mouse_buttons), .mouse_ready(1'b1),
        .media_write_addr(), .media_write_data(), .media_write_enable(), .media_write_unit(),
        .media_write_ready(1'b1), .media_write_busy(1'b0), .media_changed(1'b0),
        .media_reset(1'b0), .media_frozen(),
        .media_read_req(), .media_read_addr(), .media_read_ready(1'b0), .media_read_data(8'd0),
        .save_ready(1'b0), .save_busy(1'b0), .save_size(15'd0),
        .unit0_state(), .unit0_size(), .unit1_state(), .unit1_size(),
        .display_request(display_request), .display_opcode(display_opcode),
        .display_index(display_index), .display_argument(display_argument),
        .display_response_valid(display_response_valid),
        .display_response_error(display_response_error),
        .display_response_data(display_response_data),
        .display_quiesced(display_quiesced),
        .storage_request(storage_request), .storage_opcode(storage_opcode), .storage_index(storage_index),
        .storage_argument(storage_argument), .storage_response_valid(storage_response_valid),
        .storage_response_error(storage_response_error), .storage_response_data(storage_response_data),
        .execution_accepted()
    );
    // The CD drive, unit 3; its drain waits for the disc's access in flight.
    wire other_request;
    reg  other_valid = 1'b0, other_error = 1'b0;
    reg  [15:0] other_data = 16'd0;
    pc386_atapi_media cd_unit (
        .clk(clk), .request(storage_request), .opcode(storage_opcode), .index(storage_index),
        .argument(storage_argument), .response_valid(storage_response_valid),
        .response_error(storage_response_error), .response_data(storage_response_data),
        .storage_request(other_request), .storage_response_valid(other_valid),
        .storage_response_error(other_error), .storage_response_data(other_data),
        .cd_present(), .cd_busy(cd_active)
    );
    /* verilator lint_on PINCONNECTEMPTY */
    // Every other Disk operation: units 0..7 but 3 have no disk interface
    // (docs/computer-io.md). DiskInfo reads 0 (a unit of 8 or more is an
    // invalid index, a nonzero argument invalid); DiskControl and DiskCommit
    // name such a unit, an invalid index; DiskDirty has no disk to be frozen.
    // One reply for each request: the mailbox drops it the clock after.
    always @(posedge clk) begin
        other_valid <= other_request && !other_valid;
        if (other_request && !other_valid) begin
            other_error <= 1'b1;
            other_data <= E_STATE;
            case (storage_opcode)
                7'(`FES_COMPUTER_OPCODE_DISK_INFO):
                    if (storage_index[7:6] != 2'd0) other_data <= E_INDEX;
                    else if (storage_argument != 16'd0) other_data <= E_ARGUMENT;
                    else begin
                        other_error <= 1'b0;
                        other_data <= 16'd0;
                    end
                7'(`FES_COMPUTER_OPCODE_DISK_DIRTY):
                    if (storage_index > 8'd127) other_data <= E_INDEX;
                    else if (storage_argument != 16'd0) other_data <= E_ARGUMENT;
                default: other_data <= E_INDEX;
            endcase
        end
    end

    // The controller's reset: asserted with cold_reset, released on mem_clk.
    (* preserve, dont_merge *) reg [1:0] mem_release = 2'b00;
    always @(posedge mem_clk or posedge cold_reset)
        if (cold_reset) mem_release <= 2'b00;
        else mem_release <= {mem_release[0], 1'b1};
    wire mem_reset = !mem_release[1];

    // The machine's: cold_reset, a hold, a guest reset or no ROM yet.
    (* preserve, dont_merge *) reg [1:0] machine_release = 2'b00;
    always @(posedge clk or posedge cold_reset)
        if (cold_reset) machine_release <= 2'b00;
        else machine_release <= {machine_release[0], 1'b1};
    (* preserve, dont_merge *) reg machine_reset = 1'b1;
    always @(posedge clk) machine_reset <= !machine_release[1] || exec_reset || reset_hold;
    assign machine_held = machine_reset;

    wire        disc_present, media_req, media_valid;
    wire [19:0] disc_frames, media_frame;
    wire [23:0] disc_leadout;
    wire [7:0]  media_data;
    /* verilator lint_off PINCONNECTEMPTY */
    cdi_disc_ring #(.BASE(CD_BASE)) disc (
        .clk(clk), .reset(machine_reset), .hold(cd_hold), .active(cd_active),
        .disc_present(disc_present), .disc_frames(disc_frames), .disc_leadout(disc_leadout),
        .media_req(media_req), .media_frame(media_frame), .media_valid(media_valid), .media_data(media_data),
        .mem_address(cd_address), .mem_read(cd_read), .mem_write(cd_write), .mem_writedata(cd_writedata),
        .mem_byteenable(cd_byteenable), .mem_waitrequest(cd_waitrequest),
        .mem_readdatavalid(cd_readdatavalid), .mem_readdata(cd_readdata), .errors()
    );
    /* verilator lint_on PINCONNECTEMPTY */

    wire [1:0]  pointer_move;
    wire [31:0] pointer_dx, pointer_dy;
    wire [3:0]  pointer_buttons;
    cdi_pointer pointer (
        .clk(clk), .reset(machine_reset),
        .mouse_valid(mouse_valid), .mouse_dx(mouse_dx), .mouse_dy(mouse_dy), .mouse_buttons(mouse_buttons),
        .controller_buttons(controller_buttons),
        .pointer_move(pointer_move), .pointer_dx(pointer_dx), .pointer_dy(pointer_dy), .pointer_buttons(pointer_buttons)
    );

    wire        mem_ready, req_valid, req_ready, req_write, rd_valid, refresh_allow;
    wire [25:0] req_addr;
    wire [3:0]  refresh_owed;
    wire [15:0] req_wdata, rd_data;
    wire [1:0]  req_be;
    wire [7:0]  red, green, blue;
    wire        hblank, vblank, pixel_ce;
    /* verilator lint_off PINCONNECTEMPTY */
    cdi_490 player (
        .clk(clk), .mem_clk(mem_clk), .reset(machine_reset),
        .load_valid(firmware_write_enable[0]), .load_addr({1'b0, firmware_write_addr[19:1]}),
        .load_data({firmware_write_data[7:0], firmware_write_data[15:8]}), .load_ready(firmware_write_ready),
        .mem_ready(mem_ready), .req_valid(req_valid), .req_ready(req_ready), .req_write(req_write),
        .req_addr(req_addr), .req_wdata(req_wdata), .req_be(req_be), .rd_valid(rd_valid), .rd_data(rd_data),
        .refresh_allow(refresh_allow), .refresh_owed(refresh_owed),
        .pal(1'b1), .pointer_x(32'd0), .pointer_y(32'd0), .pointer_buttons(pointer_buttons), .pointer_offscreen(2'b11),
        .pointer_relative(2'b11), .pointer_move(pointer_move), .pointer_dx(pointer_dx), .pointer_dy(pointer_dy),
        .disc_present(disc_present), .disc_frames(disc_frames), .disc_leadout(disc_leadout),
        .media_req(media_req), .media_frame(media_frame), .media_valid(media_valid), .media_data(media_data),
        .tray_open(),
        .red(red), .green(green), .blue(blue), .hsync(), .vsync(), .hblank(hblank), .vblank(vblank),
        .pixel_ce(pixel_ce), .audio_ce(), .audio_left(audio_left), .audio_right(audio_right),
        .ram_late(), .queue_full(), .ram_wait(), .rom_wait(), .halted(), .stopped(),
        .fmv_late(), .fmv_overrun(), .fmv_gave_up(), .fmv_error()
    );
    /* verilator lint_on PINCONNECTEMPTY */

    fes_sdram_de25 #(
        .CLK_PS(SDRAM_CLK_PS), .CAS(SDRAM_CAS), .BURST(1), .OPEN_ROW(1),
        .REFRESH_POSTPONE(SDRAM_REFRESH_POSTPONE), .REFRESH_WINDOW(1), .T_INIT_PS(SDRAM_T_INIT_PS),
        .READ_SAMPLE_PS(SDRAM_READ_SAMPLE_PS), .CAPTURE_PS(SDRAM_CAPTURE_PS)
    ) sdram (
        .clk(mem_clk), .cap_clk(cap_clk), .reset(mem_reset), .ready(mem_ready),
        .req_valid(req_valid), .req_ready(req_ready), .req_write(req_write), .req_addr(req_addr),
        .req_wdata(req_wdata), .req_be(req_be), .rd_valid(rd_valid), .rd_data(rd_data), .wr_ack(),
        .stop(1'b0), .refresh_allow(refresh_allow), .refresh_owed(refresh_owed), .busy(),
        .dram_clk(dram_clk), .dram_cke(dram_cke), .dram_addr(dram_addr), .dram_ba(dram_ba),
        .dram_cs_n(dram_cs_n), .dram_dqm(dram_dqm), .dram_ras_n(dram_ras_n), .dram_cas_n(dram_cas_n),
        .dram_we_n(dram_we_n), .dq_i(dq_i), .dq_o(dq_o), .dq_oe(dq_oe)
    );

    // The picture, a field at a time. x counts a line's shown pixels, y its
    // shown lines; width and height are the last whole field's.
    reg        hblank_q = 1'b1, vblank_q = 1'b1;
    reg [9:0]  x = 10'd0, y = 10'd0;
    reg [9:0]  width = 10'd0;
    reg [9:0]  field_lines = 10'd0;
    reg [9:0]  prev_field_lines = 10'd0;
    reg        saw_field_lines = 1'b0;
    reg [95:0] pixels = 96'd0;
    wire       shown = pixel_ce && !hblank && !vblank;
    wire       line_ended = hblank && !hblank_q;
    wire [9:0] field_lines_now = line_ended ? field_lines + 10'd1 : field_lines;
    wire       field_pair = saw_field_lines && ((field_lines_now == prev_field_lines + 10'd1) ||
                                                (prev_field_lines == field_lines_now + 10'd1));
    always @(posedge clk) begin
        hblank_q <= hblank;
        vblank_q <= vblank;
        cap_line_we <= 1'b0;
        cap_frame_done <= 1'b0;
        if (machine_reset) begin
            x <= 10'd0;
            y <= 10'd0;
            field_lines <= 10'd0;
            prev_field_lines <= 10'd0;
            saw_field_lines <= 1'b0;
            cap_frame_interlaced <= 1'b0;
            cap_frame_field <= 1'b0;
        end else begin
            if (shown) begin
                pixels <= {8'h00, red, green, blue, pixels[95:32]};
                x <= x + 10'd1;
                if (x[1:0] == 2'd3) begin
                    cap_line_we <= 1'b1;
                    cap_line_y <= y;
                    cap_line_beat <= x[9:2];
                    cap_line_data <= {8'h00, red, green, blue, pixels};
                end
            end
            if (line_ended) begin
                field_lines <= field_lines + 10'd1;
                if (!vblank) begin
                    // A shown line has ended.
                    if (x != 10'd0) y <= y + 10'd1;
                    if (y == 10'd0) width <= x;
                    x <= 10'd0;
                end
            end
            if (!vblank && vblank_q && cap_frame_interlaced) begin
                // Next field starts: toggle published parity so the live
                // capture of this field matches the field being scanned.
                cap_frame_field <= ~cap_frame_field;
            end
            if (vblank && !vblank_q) begin
                // A field has ended. Active height stays 240 or 280; the
                // extra interlaced line is in blanking, so classify from
                // the total line count.
                cap_frame_done <= 1'b1;
                cap_frame_width <= width;
                cap_frame_height <= y;
                cap_frame_beats <= width[9:2];
                if (field_pair) begin
                    cap_frame_interlaced <= 1'b1;
                    // The count includes the previous field's trailing
                    // blank line, so the longer count is the odd field.
                    cap_frame_field <= field_lines_now > prev_field_lines;
                end else if (saw_field_lines && field_lines_now == prev_field_lines) begin
                    cap_frame_interlaced <= 1'b0;
                    cap_frame_field <= 1'b0;
                end
                prev_field_lines <= field_lines_now;
                saw_field_lines <= 1'b1;
                field_lines <= 10'd0;
                y <= 10'd0;
                x <= 10'd0;
            end
        end
    end
endmodule

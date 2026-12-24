// SPDX-License-Identifier: GPL-2.0-or-later
`include "fes_computer.vh"
// Standard ZX81-family machine on Option 2 (clk_sys-only FVI1 raw capture for
// CPU-HDMI scaling and minimal scanout). Expansion socket and pixel_clk video
// are absent so ZX81 uses zero video M20Ks and zero cross-clock video CDCs.
module fes_zx81_min_core #(
    parameter [127:0] BUILD_ID = 128'd0,
    parameter FIRMWARE_INIT = "",
    parameter integer CLOCK_NUMERATOR = 13,
    parameter integer CLOCK_DENOMINATOR = 200,
    // Override on DE25: a generic 0x4000 .p wraps into RAM at tape_addr+8.
    parameter [31:0] UNIT0_MAX = `FES_COMPUTER_ZX81_TAPE_MAX_BYTES
) (
    input  wire         clk_sys,
    input  wire         reset_hold,
    input  wire [31:0]  gpo,
    output wire [31:0]  gpi,
    output wire         exec_reset,
    output wire         cap_line_we,
    output wire [9:0]   cap_line_y,
    output wire [5:0]   cap_line_beat,
    output wire [127:0] cap_line_data,
    output wire         cap_frame_done,
    output wire [9:0]   cap_frame_width,
    output wire [9:0]   cap_frame_height,
    output wire [5:0]   cap_frame_beats,
    output wire [0:0]   cap_frame_meta,
    input  wire [5:0]   cap_pal_beat,
    output wire [127:0] cap_pal_data,
    output wire signed [15:0] audio_sample,
    output wire         display_request,
    output wire [6:0]   display_opcode,
    output wire [7:0]   display_index,
    output wire [15:0]  display_argument,
    input  wire         display_response_valid,
    input  wire         display_response_error,
    input  wire [15:0]  display_response_data,
    input  wire         display_quiesced,
    input  wire [15:0]  peek_addr,
    output wire [7:0]   peek_data,
    output wire [15:0]  cpu_addr,
    output wire         ram_write_enable
);
    wire machine_reset = exec_reset || reset_hold;
    wire [39:0] keyboard;
    wire [143:0] keyboard_rows;
    wire tape_ready, tape_busy, save_ready, save_busy, save_changed;
    wire [14:0] tape_size, save_size;
    wire [13:0] tape_addr, media_write_addr, ram_address;
    wire [7:0] tape_data, save_q, ram_write_data;
    wire media_read_req;
    wire [19:0] media_read_addr;
    wire [15:0] media_write_data;
    wire [1:0] media_write_enable, unit0_state;
    wire [31:0] unit0_size;
    reg save_read_ready = 1'b0;
    always @(posedge clk_sys) save_read_ready <= media_read_req;
    wire ce_6m5, video_pixel, hblank, vblank;

    wire storage_request, storage_response_valid, storage_response_error, execution_accepted;
    wire [6:0] storage_opcode;
    wire [7:0] storage_index;
    wire [15:0] storage_argument, storage_response_data;
    wire [3:0] model, memory_size;

    /* verilator lint_off PINCONNECTEMPTY */
    fes_computer_mailbox_core #(
        .ENABLE_KEYBOARD(1), .ENABLE_PORTS(1), .ENABLE_AUDIO(1),
        .ENABLE_ZX81_TAPE(1),
        // The machine never reports a save as a ZX80, whose cassette entry is
        // the ZX81 SAVE completion address.
        .ENABLE_ZX81_TAPE_WRITE(1),
        .ENABLE_PERSISTENCE(1), .ENABLE_MACHINE_MODEL(1),
        .ENABLE_SESSION_DISPLAY(1), .ENABLE_HPS_DDR_WINDOW(1), .MEDIA_AW(14),
        .UNIT0_MIN(`FES_COMPUTER_ZX81_TAPE_MIN_BYTES),
        .UNIT0_MAX(UNIT0_MAX)
    ) gp_mailbox (
        .clk(clk_sys), .gpo(gpo), .build_id(BUILD_ID), .gpi(gpi),
        .exec_reset(exec_reset), .keyboard_rows(keyboard_rows),
        .controller_buttons(),
        .mouse_valid(), .mouse_dx(), .mouse_dy(), .mouse_buttons(), .mouse_ready(1'b0),
        .media_write_busy(tape_busy), .media_changed(save_changed), .media_reset(1'b0), .media_frozen(),
        .media_read_req(media_read_req), .media_read_addr(media_read_addr),
        .media_read_ready(save_read_ready), .media_read_data(save_q),
        .save_ready(save_ready), .save_busy(save_busy), .save_size(save_size),
        .media_write_addr(media_write_addr), .media_write_data(media_write_data),
        .media_write_enable(media_write_enable), .media_write_ready(1'b1),
        .unit0_state(unit0_state), .unit0_size(unit0_size),
        .media_write_unit(), .unit1_state(), .unit1_size(),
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
    // Values are named in cores/fes-zx81/fes/options.json. Memory 0 fits
    // 16 KiB to every model and 1 leaves the model's stock RAM.
    fes_machine_model #(.MODEL_MAX(4'd3), .MEMORY_MAX(4'd1)) settings (
        .clk(clk_sys), .exec_reset(exec_reset), .execution_accepted(execution_accepted),
        .request(storage_request), .opcode(storage_opcode), .index(storage_index),
        .argument(storage_argument), .response_valid(storage_response_valid),
        .response_error(storage_response_error), .response_data(storage_response_data),
        .model(model), .memory(memory_size)
    );
    zx81_keyboard keyboard_map (
        .clk(clk_sys), .reset(machine_reset), .rows(keyboard_rows), .matrix(keyboard)
    );
    zx81_tape_store tape (
        .clk(clk_sys), .unit_state(unit0_state), .unit_size(unit0_size),
        .write_addr(media_write_addr), .write_data(media_write_data),
        .write_enable(media_write_enable), .tape_addr(tape_addr),
        .tape_ready(tape_ready), .tape_size(tape_size), .tape_data(tape_data)
    );

    zx81_machine #(.EXTERNAL_RAM(0), .FIRMWARE_INIT(FIRMWARE_INIT),
        .CLOCK_NUMERATOR(CLOCK_NUMERATOR), .CLOCK_DENOMINATOR(CLOCK_DENOMINATOR)) machine (
        .clk_sys(clk_sys),
        .reset(machine_reset),
        .model(model[1:0]), .ram_16k(memory_size == 4'd0),
        .rom_address(), .external_rom_data(8'd0),
        .keyboard(keyboard),
        .tape_ready(tape_ready),
        .tape_size(tape_size),
        .tape_data(tape_data),
        .tape_addr_out(tape_addr),
        .tape_busy(tape_busy),
        .save_ready(save_ready), .save_busy(save_busy), .save_changed(save_changed),
        .save_size(save_size), .save_addr(media_read_addr[13:0]), .save_q(save_q),
        .ce_6m5(ce_6m5),
        .video_pixel(video_pixel),
        .hblank(hblank),
        .vblank(vblank),
        .hsync_out(),
        .vsync_out(),
        .halt_n(),
        .cpu_addr(cpu_addr),
        .peek_addr(peek_addr),
        .peek_data(peek_data),
        .ram_address(ram_address), .ram_write_data(ram_write_data),
        .ram_write_enable(ram_write_enable),
        .external_ram_data(8'b0), .external_peek_data(8'b0),
        .bus_addr(), .bus_wdata(),
        .bus_mreq_n(), .bus_iorq_n(),
        .bus_rd_n(), .bus_wr_n(),
        .bus_m1_n(), .bus_rfsh_n(),
        .bus_cpu_clock(),
        .bus_rdata(8'd0), .bus_peek_data(8'd0),
        .bus_dsel(1'b0), .bus_romcs(1'b0),
        .bus_wait(1'b0), .bus_ram_present(1'b0)
    );
    /* verilator lint_on PINCONNECTEMPTY */

    fes_zx81_raw_capture raw_capture (
        .clk_sys(clk_sys), .reset(machine_reset), .hold(machine_reset),
        .ce_6m5(ce_6m5), .zx_pixel(video_pixel), .hblank(hblank), .vblank(vblank),
        .line_we(cap_line_we), .line_y(cap_line_y), .line_beat(cap_line_beat),
        .line_data(cap_line_data), .frame_done(cap_frame_done),
        .frame_width(cap_frame_width), .frame_height(cap_frame_height),
        .frame_beats(cap_frame_beats), .frame_meta(cap_frame_meta),
        .pal_beat(cap_pal_beat), .pal_data(cap_pal_data)
    );

    wire unused_internal_ram = ^{ram_address, ram_write_data};
    assign audio_sample = 16'sd0;
endmodule

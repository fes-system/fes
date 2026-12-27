// SPDX-License-Identifier: GPL-2.0-or-later
// Machine, both cartridge sockets and the open probe cards. The disk image
// is the synthetic D64 preloaded into the disk store.
`include "c64_bus.vh"

module c64_sim_top (
    input  wire        clk_sys,
    input  wire        pixel_clk,
    input  wire        reset,
    input  wire        disk_ready,
    input  wire [143:0] keyboard_rows,
    input  wire [15:0] controller_buttons,
    output wire [7:0]  red,
    output wire [7:0]  green,
    output wire [7:0]  blue,
    output wire        de,
    output wire        hsync,
    output wire        vsync,
    output wire signed [15:0] audio_sample,
    output wire [7:0]  debug_stage,
    output wire [7:0]  debug_error,
    output wire [7:0]  debug_iec, debug_load_status,
    output wire        cpu_enable,
    output wire        cpu_run_enable, sprite_bus_owned,
    output wire [15:0] debug_pc
);
    wire [`C64_BUS_REQ-1:0] slot1_request, slot2_request;
    wire [`C64_BUS_REQ-1:0] slot1_plug_request, slot2_plug_request;
    wire [`C64_BUS_RSP-1:0] slot1_response, slot2_response;
    wire [`C64_BUS_RSP-1:0] slot1_plug_response, slot2_plug_response;

    assign debug_load_status = machine.main_ram.ram[16'h0017];
    assign cpu_enable = machine.cpu_ce;
    assign cpu_run_enable = machine.cpu_run_ce;
    assign sprite_bus_owned = !machine.vic.sprites.aec_n;

    c64_machine machine (
        .clk_sys(clk_sys), .reset(reset), .region(2'd0), .sid_8580(1'b0),
        .keyboard_rows(keyboard_rows), .controller_buttons(controller_buttons),
        .media_write_addr(18'd0), .media_write_data(16'd0), .media_write_enable(2'b00),
        .snapshot_req(1'b0), .snapshot_ready(),
        .snapshot_addr(18'd0), .snapshot_data(), .media_frozen(1'b1), .media_write_busy(), .media_changed(),
        .tape_ready(1'b0), .tape_size(25'd0), .tape_fetch(), .tape_addr(), .tape_fetch_ready(1'b0), .tape_byte(8'd0),
        .disk_ready(disk_ready),
        .slot1_request(slot1_request), .slot2_request(slot2_request),
        .slot1_response(slot1_response), .slot2_response(slot2_response),
        .video_clk(pixel_clk),
        .red(red), .green(green), .blue(blue), .de(de), .hsync(hsync), .vsync(vsync),
        .audio_sample(audio_sample),
        .debug_stage(debug_stage), .debug_error(debug_error), .debug_iec(debug_iec),
        .debug_pc(debug_pc)
    );
    c64_slot_socket1 slot1 (
        .clock(clk_sys), .request(slot1_request), .response(slot1_response),
        .plug_request(slot1_plug_request), .plug_response(slot1_plug_response)
    );
    cart #(.MODE(0)) rom_card (
        .FPGA_CLK1_50(clk_sys), .plug_addr(slot1_plug_request), .plug_rdata(slot1_plug_response)
    );
    c64_slot_socket2 slot2 (
        .clock(clk_sys), .request(slot2_request), .response(slot2_response),
        .plug_request(slot2_plug_request), .plug_response(slot2_plug_response)
    );
    cart #(.MODE(1)) io_card (
        .FPGA_CLK1_50(clk_sys), .plug_addr(slot2_plug_request), .plug_rdata(slot2_plug_response)
    );
endmodule

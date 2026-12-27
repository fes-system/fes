// SPDX-License-Identifier: MIT
// Real-firmware diagnostic with vacant cartridge sockets. Media is preloaded
// into the actual disk store; no CPU, RAM, CIA or IEC behavior is substituted.
`include "c64_bus.vh"
module c64_boot_sim_top #(parameter [1:0] REGION = 0, parameter bit SID_8580 = 0) (
    output wire [31:0] cpu_clock_hz,
    output wire [15:0] sid_model,
`ifndef FES_C64_EXTERNAL_MEDIUM_SIM
    input wire medium_ready, writable,
    input wire snapshot_req,
    output wire snapshot_ready,
    input wire [17:0] snapshot_addr,
    output wire [7:0] snapshot_data,
    output wire medium_busy, medium_changed,
    input wire [24:0] tape_size,
    output wire tape_fetch,
    output wire [23:0] tape_addr,
    input wire [7:0] tape_byte,
    input wire tape_accepted,
    input wire [17:0] medium_write_addr,
    input wire [15:0] medium_write_data,
    input wire [1:0] medium_write_enable,
    output wire drive_flux, medium_cache_ready,
    output wire [6:0] medium_halftrack,
    output wire [21:0] medium_rotation,
    output wire [12:0] medium_byte_addr,
    output wire [7:0] medium_byte,
`else
    input wire drive_flux,
`endif
    output wire drive_ref_ce,
    output wire [7:0] drive_pins, drive_ddr,
    output wire [15:0] drive_pc,
    input wire clk_sys, pixel_clk, reset,
    input wire [143:0] keyboard_rows,
    output wire [7:0] red, green, blue,
    output wire de, vsync,
    output wire signed [15:0] audio_sample,
    output wire sid_store,
    output wire [15:0] sid_store_address,
    output wire [7:0] sid_store_data,
    output wire [15:0] debug_pc
);
    // Observation only: these are the inputs accepted by SID on clk_sys.
    assign sid_store = machine.bus_strobe && machine.bus_we &&
                       machine.sel_sid && !machine.system_reset;
    assign sid_store_address = machine.bus_addr;
    assign sid_store_data = machine.bus_wdata;
    assign drive_ref_ce=machine.drive_ref_ce;
    assign drive_pins=machine.drive_pins;
    assign drive_ddr=machine.drive_ddr;
    assign drive_pc=machine.drive_pc;
`ifndef FES_C64_EXTERNAL_MEDIUM_SIM
    assign drive_flux=machine.drive_flux;
    assign medium_cache_ready=machine.medium_cache_ready;
    assign medium_halftrack=machine.medium_halftrack;
    assign medium_rotation=machine.medium_rotation;
    assign medium_byte_addr=machine.medium_byte_addr;
    assign medium_byte=machine.medium_byte;
`endif
    assign sid_model = machine.sid.sid_8580 ? 16'd8580 : 16'd6581;
    assign cpu_clock_hz = {5'd0, machine.cpu_step};
    // Start as the machine is once its region has settled in reset, not with
    // the PAL rate its registers power up with.
    initial begin
        machine.cpu_step = $bits(machine.cpu_step)'(machine.region_cpu_hz(REGION));
        machine.cpu_enable_at = $bits(machine.cpu_enable_at)'(52224000 - 2 * machine.region_cpu_hz(REGION));
    end
    c64_machine machine (
        .sid_8580(SID_8580),
        .region(REGION),
`ifdef FES_C64_EXTERNAL_MEDIUM_SIM
        .drive_flux(drive_flux),
`endif
        .clk_sys(clk_sys), .reset(reset), .video_clk(pixel_clk),
        .keyboard_rows(keyboard_rows), .controller_buttons(16'd0),
`ifdef FES_C64_EXTERNAL_MEDIUM_SIM
        .media_frozen(1'b1), .media_write_busy(), .media_changed(),
        .snapshot_req(1'b0), .snapshot_ready(),
        .snapshot_addr(18'd0), .snapshot_data(),
        .tape_ready(1'b0), .tape_size(25'd0), .tape_fetch(), .tape_addr(),
        .tape_byte(8'd0), .tape_fetch_ready(1'b0),
        .media_write_addr(18'd0), .media_write_data(16'd0),
        .media_write_enable(2'b00), .disk_ready(1'b1),
`else
        .media_frozen(!writable), .media_write_busy(medium_busy), .media_changed(medium_changed),
        .snapshot_req(snapshot_req), .snapshot_ready(snapshot_ready),
        .snapshot_addr(snapshot_addr), .snapshot_data(snapshot_data),
        .tape_ready(|tape_size), .tape_size(tape_size), .tape_fetch(tape_fetch), .tape_addr(tape_addr),
        .tape_byte(tape_byte), .tape_fetch_ready(tape_accepted),
        .media_write_addr(medium_write_addr), .media_write_data(medium_write_data),
        .media_write_enable(medium_write_enable), .disk_ready(medium_ready),
`endif
        .slot1_response(28'd0), .slot2_response(28'd0),
        .slot1_request(), .slot2_request(),
        .red(red), .green(green), .blue(blue), .de(de),
        .hsync(), .vsync(vsync), .audio_sample(audio_sample),
        .debug_stage(), .debug_error(), .debug_iec(), .debug_pc(debug_pc)
    );
endmodule

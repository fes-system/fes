// SPDX-License-Identifier: GPL-2.0-or-later
// DE25 diagnostic transport: atomic Avalon GPO writes, coherent GPI reads.
// Transport state survives execution reset. Any transport fault requires FPGA
// reconfiguration; no local reset is allowed to manufacture a new GP epoch.
`include "generated/fes_de25_computer.vh"
`include "fes_computer.vh"
`include "zx81_bus_pack.vh"
`include "zx81_model.vh"
`ifndef FES_DE25_COMPUTER_BUILD_ID
`define FES_DE25_COMPUTER_BUILD_ID 128'h00000000000000000000000000000000
`endif

module fes_de25_computer #(
    parameter [127:0] BUILD_ID = `FES_DE25_COMPUTER_BUILD_ID,
    parameter EXTERNAL_RAM = 0
) (
    input wire clk,
    input wire reset_n,
    input wire pixel_clk,
    input wire video_ready,
    input wire [`FES_DE25_COMPUTER_ADDRESS_BITS-1:0] address,
    input wire read,
    input wire write,
    input wire [3:0] byteenable,
    input wire [31:0] writedata,
    output wire [31:0] readdata,
    output wire readdatavalid,
    output wire waitrequest,
    output wire writeresponsevalid,
    output wire [1:0] response,
    output wire [23:0] video_rgb,
    output wire video_de,
    output wire video_hs,
    output wire video_vs,
    input wire expansion_running,
    input wire [7:0] diagnostic_address,
    input wire [19:0] expansion_response,
    output wire [45:0] expansion_request,
    output wire [7:0] memory_peek
);
    wire [31:0] gpo, gpi;
    wire transport_ready;
    fes_de25_computer_transport transport (
        .clk(clk), .reset_n(reset_n), .video_ready(video_ready), .address(address),
        .read(read), .write(write), .byteenable(byteenable), .writedata(writedata),
        .readdata(readdata), .readdatavalid(readdatavalid), .waitrequest(waitrequest),
        .writeresponsevalid(writeresponsevalid), .response(response),
        .gpo(gpo), .gpi(gpi), .transport_ready(transport_ready), .faulted()
    );

    wire exec_reset;
    wire [143:0] keyboard_rows;
    wire [39:0] keyboard;
    wire machine_reset = !transport_ready || exec_reset || (EXTERNAL_RAM && !expansion_running);
    wire [13:0] media_write_addr;
    wire [15:0] media_write_data;
    wire [1:0] media_write_enable;
    wire [1:0] safe_media_write_enable = transport_ready ? media_write_enable : 2'b00;
    wire [1:0] unit0_state;
    wire [31:0] unit0_size;
    wire tape_ready_stored;
    wire tape_ready = transport_ready && tape_ready_stored;
    wire [14:0] tape_size;
    wire [7:0] tape_data;
    wire [13:0] tape_addr;
    wire tape_busy;
    wire ce_6m5, video_pixel, hblank, vblank, frame_tick;
    wire [15:0] cpu_addr;
    wire halt_n;
    wire [7:0] red, green, blue;
    wire de, hs, vs;
    reg video_ready_frame = 1'b0;
`ifdef QUARTUS
    localparam FIRMWARE_INIT = "zx8x.mif";
`else
    localparam FIRMWARE_INIT = "zx8x.hex";
`endif

    wire [15:0] bus_address;
    wire [7:0] bus_data;
    wire bus_mreq_n, bus_iorq_n, bus_rd_n, bus_wr_n, bus_m1_n, bus_rfsh_n, bus_clock;
    wire [15:0] peek_address = EXTERNAL_RAM ? {8'h40, diagnostic_address} : 16'd0;
    wire [19:0] machine_response;
    generate if (EXTERNAL_RAM) begin : external_bus
        (* preserve, dont_merge, noprune *) reg [45:0] bus_request = 0;
        (* preserve, dont_merge *) reg [19:0] response_q = 0;
        always @(posedge clk) begin
            response_q <= expansion_response;
            // Fence the whole CPU bus independently of enable-scheduled CPU
            // reset. The existing PR drain/settle contract then retires it.
            bus_request <= {!machine_reset, bus_clock, peek_address[13:0],
                !machine_reset ? {bus_rfsh_n, bus_m1_n, bus_wr_n, bus_rd_n,
                    bus_iorq_n, bus_mreq_n, bus_data, bus_address} : {6'b111111, 24'd0}};
        end
        assign expansion_request = bus_request;
        assign machine_response = response_q;
    end else begin : internal_bus
        assign expansion_request = 46'd0;
        assign machine_response = 20'd0;
    end endgenerate

    fes_computer_mailbox #(
        .ENABLE_KEYBOARD(1), .ENABLE_ZX81_TAPE(1), .MEDIA_AW(14),
        .UNIT0_MIN(`FES_COMPUTER_ZX81_TAPE_MIN_BYTES),
        .UNIT0_MAX(`FES_DE25_COMPUTER_ZX81_TAPE_MAX_BYTES)
    ) gp_mailbox (
        .clk(clk), .gpo(gpo), .build_id(BUILD_ID), .gpi(gpi),
        .exec_reset(exec_reset), .keyboard_rows(keyboard_rows), .controller_buttons(),
        .mouse_valid(), .mouse_dx(), .mouse_dy(), .mouse_buttons(), .mouse_ready(1'b0),
        .media_write_addr(media_write_addr), .media_write_data(media_write_data),
        .media_write_enable(media_write_enable), .media_write_ready(1'b1),
        .media_write_busy(tape_busy), .media_changed(1'b0), .media_frozen(),
        .media_read_req(), .media_read_addr(), .media_read_ready(1'b0), .media_read_data(8'd0),
        .unit0_state(unit0_state), .unit0_size(unit0_size)
    );
    zx81_keyboard #(.STABLE_CYCLES(100000)) keyboard_map (
        .clk(clk), .reset(machine_reset), .rows(keyboard_rows), .matrix(keyboard));
    zx81_tape_store tape (
        .clk(clk), .unit_state(unit0_state), .unit_size(unit0_size),
        .write_addr(media_write_addr), .write_data(media_write_data),
        .write_enable(safe_media_write_enable), .tape_addr(tape_addr),
        .tape_ready(tape_ready_stored), .tape_size(tape_size), .tape_data(tape_data));
    zx81_machine #(.EXTERNAL_RAM(EXTERNAL_RAM), .FIRMWARE_INIT(FIRMWARE_INIT),
        .CLOCK_NUMERATOR(13), .CLOCK_DENOMINATOR(200)) machine (
        .clk_sys(clk), .reset(machine_reset), .model(`ZX81_MODEL_ID_ZX81), .ram_16k(1'b1),
        .rom_address(), .external_rom_data(8'd0),
        .keyboard(keyboard), .tape_ready(tape_ready), .tape_size(tape_size), .tape_data(tape_data),
        .tape_addr_out(tape_addr), .tape_busy(tape_busy),
        .save_ready(), .save_busy(), .save_changed(), .save_size(), .save_addr(14'd0), .save_q(),
        .ce_6m5(ce_6m5), .video_pixel(video_pixel), .hblank(hblank), .vblank(vblank),
        .hsync_out(), .vsync_out(), .halt_n(halt_n), .cpu_addr(cpu_addr),
        .peek_addr(peek_address), .peek_data(memory_peek), .ram_address(), .ram_write_data(), .ram_write_enable(),
        .external_ram_data(8'hff), .external_peek_data(8'hff),
        .bus_addr(bus_address), .bus_wdata(bus_data), .bus_mreq_n(bus_mreq_n), .bus_iorq_n(bus_iorq_n),
        .bus_rd_n(bus_rd_n), .bus_wr_n(bus_wr_n), .bus_m1_n(bus_m1_n), .bus_rfsh_n(bus_rfsh_n),
        .bus_cpu_clock(bus_clock), .bus_rdata(machine_response[`ZX81_BUS_DRD]),
        .bus_peek_data(machine_response[`ZX81_BUS_PEEK_D]), .bus_dsel(machine_response[`ZX81_BUS_DSEL]),
        .bus_romcs(machine_response[`ZX81_BUS_ROMCS]), .bus_wait(machine_response[`ZX81_BUS_WAIT]),
        .bus_ram_present(machine_response[`ZX81_BUS_RAM_PRESENT]));
    // Register the source before crossing domains; release the destination's
    // reset locally. Common reset still asserts with both clocks stopped.
    (* preserve, dont_merge *) reg pixel_transport_ready_source = 0;
    always @(posedge clk or negedge reset_n)
        if (!reset_n) pixel_transport_ready_source <= 0;
        else pixel_transport_ready_source <= transport_ready;
    // The renderer owns the one peripheral-reset release chain in this domain.
    // Reuse its final stage so readiness and frame ownership cannot release on
    // different pixel edges after the same asynchronous reset event.
    wire pixel_transport_reset_n;
    (* async_reg="true", altera_attribute="-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)
    reg [1:0] pixel_transport_ready_sync = 0;
    always @(posedge pixel_clk or negedge pixel_transport_reset_n)
        if (!pixel_transport_reset_n) pixel_transport_ready_sync <= 0;
        else pixel_transport_ready_sync <= {pixel_transport_ready_sync[0], pixel_transport_ready_source};
    wire pixel_transport_ready = pixel_transport_ready_sync[1];
    // Keep the complete-frame capture path and change its external mask only
    // at the renderer's raster boundary.
    always @(posedge pixel_clk)
        if (frame_tick) video_ready_frame <= pixel_transport_ready;
    fes_de25_zx81_video video (
        .reset_n(reset_n), .held(machine_reset),
        .clk_sys(clk), .ce_6m5(ce_6m5), .zx_pixel(video_pixel), .hblank(hblank), .vblank(vblank),
        .pixel_clk(pixel_clk), .red(red), .green(green), .blue(blue), .de(de), .hsync(hs), .vsync(vs),
        .frame_tick(frame_tick), .pixel_reset_n(pixel_transport_reset_n));
    assign video_rgb = video_ready_frame ? {red, green, blue} : 24'd0;
    assign video_de = video_ready_frame && de;
    assign video_hs = video_ready_frame && hs;
    assign video_vs = video_ready_frame && vs;
endmodule

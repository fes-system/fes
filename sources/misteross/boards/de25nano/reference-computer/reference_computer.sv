// SPDX-License-Identifier: GPL-2.0-or-later
// The DE25 reference computer: the smallest machine that uses everything the
// runtime's DE25 computer and PR control clients drive. It joins the shared
// register transport and fes.computer mailbox to the reference machine, a PR
// slot and a 720p text screen, and belongs to no core.
`include "fes_computer.vh"
`include "generated/fes_de25_computer.vh"
`include "reference_bus.vh"
module reference_computer #(
    parameter [127:0] BUILD_ID = 128'd0
) (
    input wire clk, reset_n, pixel_clk, video_ready,
    input wire [`FES_DE25_COMPUTER_ADDRESS_BITS-1:0] address,
    input wire read, write,
    input wire [3:0] byteenable,
    input wire [31:0] writedata,
    output wire [31:0] readdata,
    output wire readdatavalid, waitrequest, writeresponsevalid,
    output wire [1:0] response,
    output wire [23:0] video_rgb,
    output wire video_de, video_hs, video_vs,
    input wire slot_running,
    output wire [`REFERENCE_REQUEST_BITS-1:0] slot_request,
    input wire [`REFERENCE_RESPONSE_BITS-1:0] slot_response
);
    wire [31:0] gpo, gpi;
    wire transport_ready;
    fes_de25_computer_transport transport (
        .clk(clk), .reset_n(reset_n), .video_ready(video_ready), .address(address),
        .read(read), .write(write), .byteenable(byteenable), .writedata(writedata),
        .readdata(readdata), .readdatavalid(readdatavalid), .waitrequest(waitrequest),
        .writeresponsevalid(writeresponsevalid), .response(response),
        .gpo(gpo), .gpi(gpi), .transport_ready(transport_ready), .faulted());

    // The CPU runs only with a healthy link, a running slot and mailbox RUN.
    wire exec_reset;
    wire machine_reset = !transport_ready || exec_reset || !slot_running;
    wire [143:0] keyboard_rows;
    wire [13:0] write_address, read_address;
    wire [15:0] write_data;
    wire [1:0] write_enable, unit_state;
    wire [31:0] unit_size;
    wire medium_busy;
    wire medium_ready = transport_ready && unit_state == 2'(`FES_COMPUTER_MEDIA_STATE_READY);
    fes_computer_mailbox #(
        .ENABLE_KEYBOARD(1), .ENABLE_ZX81_TAPE(1), .MEDIA_AW(14),
        .UNIT0_MIN(`FES_COMPUTER_ZX81_TAPE_MIN_BYTES),
        .UNIT0_MAX(`FES_DE25_COMPUTER_ZX81_TAPE_MAX_BYTES)
    ) mailbox (
        .clk(clk), .gpo(gpo), .build_id(BUILD_ID), .gpi(gpi),
        .exec_reset(exec_reset), .keyboard_rows(keyboard_rows), .controller_buttons(),
        .mouse_valid(), .mouse_dx(), .mouse_dy(), .mouse_buttons(), .mouse_ready(1'b0),
        .media_write_addr(write_address), .media_write_data(write_data),
        .media_write_enable(write_enable), .media_write_ready(1'b1),
        .media_write_busy(medium_busy), .media_changed(1'b0), .media_frozen(),
        .media_read_req(), .media_read_addr(), .media_read_ready(1'b0), .media_read_data(8'd0),
        .unit0_state(unit_state), .unit0_size(unit_size));

    // A mailbox word writes two neighbouring bytes: one in each bank.
    (* ramstyle = "M20K" *) reg [7:0] medium_even [0:8191];
    (* ramstyle = "M20K" *) reg [7:0] medium_odd [0:8191];
    reg [7:0] even_q, odd_q;
    reg odd_selected;
    wire [13:0] next_address = write_address + 14'd1;
    wire [1:0] accepted = transport_ready ? write_enable : 2'b00;
    wire low_odd = write_address[0];
    always @(posedge clk) begin
        if (accepted[low_odd]) medium_even[low_odd ? next_address[13:1] : write_address[13:1]] <=
            low_odd ? write_data[15:8] : write_data[7:0];
        if (accepted[!low_odd]) medium_odd[write_address[13:1]] <= low_odd ? write_data[7:0] : write_data[15:8];
        even_q <= medium_even[read_address[13:1]];
        odd_q <= medium_odd[read_address[13:1]];
        odd_selected <= read_address[0];
    end

    wire [7:0] text_address, text_data;
    reference_machine machine (
        .clk(clk), .reset(machine_reset), .keyboard_rows(keyboard_rows),
        .medium_ready(medium_ready), .medium_size(unit_size[14:0]),
        .medium_data(odd_selected ? odd_q : even_q), .medium_address(read_address),
        .medium_busy(medium_busy), .bus_request(slot_request), .bus_response(slot_response),
        .pixel_clk(pixel_clk), .text_address(text_address), .text_data(text_data));

    // The raster never stops. The picture is masked at a frame boundary once
    // the transport is lost, so a reset cannot cut a frame short.
    (* preserve, dont_merge *) reg ready_source = 1'b0;
    always @(posedge clk or negedge reset_n)
        if (!reset_n) ready_source <= 1'b0;
        else ready_source <= transport_ready;
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)
    reg [1:0] ready_sync = 2'b00;
    always @(posedge pixel_clk) ready_sync <= {ready_sync[0], ready_source};
    reference_video video (
        .pixel_clk(pixel_clk), .enable(ready_sync[1]), .text_address(text_address),
        .text_data(text_data), .rgb(video_rgb), .de(video_de), .hs(video_hs), .vs(video_vs));
endmodule

// 1280x720 at 60 Hz: 20x11.25 characters of 64x64 pixels, white on black.
module reference_video (
    input wire pixel_clk, enable,
    output wire [7:0] text_address,
    input wire [7:0] text_data,
    output reg [23:0] rgb = 24'd0,
    output reg de = 1'b0, hs = 1'b0, vs = 1'b0
);
    reg [10:0] x = 11'd0;
    reg [9:0] y = 10'd0;
    reg shown = 1'b0;
    wire last_x = x == 11'd1649, last_y = y == 10'd749;
    always @(posedge pixel_clk) begin
        x <= last_x ? 11'd0 : x + 11'd1;
        if (last_x) y <= last_y ? 10'd0 : y + 10'd1;
        if (last_x && last_y) shown <= enable;
    end
    wire active = x < 11'd1280 && y < 10'd720;
    assign text_address = active ? 8'(y[9:6]) * 8'd20 + 8'(x[10:6]) : 8'd0;

    // The controls wait one clock for the text RAM, then all register together.
    reg de_q = 1'b0, hs_q = 1'b0, vs_q = 1'b0, shown_q = 1'b0;
    reg [2:0] column_q = 3'd0, row_q = 3'd0;
    wire [7:0] glyph;
    ram_font font (.ch(text_data), .row(row_q), .pixels(glyph));
    always @(posedge pixel_clk) begin
        de_q <= active;
        hs_q <= x >= 11'd1390 && x < 11'd1430;
        vs_q <= y >= 10'd725 && y < 10'd730;
        shown_q <= shown;
        column_q <= x[5:3];
        row_q <= y[5:3];
        de <= de_q && shown_q;
        hs <= hs_q && shown_q;
        vs <= vs_q && shown_q;
        rgb <= de_q && shown_q && glyph[3'd7 - column_q] ? 24'hffffff : 24'd0;
    end
endmodule

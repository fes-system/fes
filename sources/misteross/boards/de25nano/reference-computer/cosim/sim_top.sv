// SPDX-License-Identifier: GPL-2.0-or-later
// The reference computer, the PR control endpoint and both slot personas.
// Choosing a persona is a mux; FPGA configuration itself is not modelled.
`include "reference_bus.vh"
`include "generated/fes_de25_computer.vh"
`include "generated/fes_de25_pr_control.vh"
module reference_sim #(
    parameter [127:0] BUILD_ID = 128'd0
) (
    input wire clk, reset_n, pixel_clk, persona_b, drop_response,
    input wire [`FES_DE25_COMPUTER_ADDRESS_BITS-1:0] address,
    input wire read, write,
    input wire [31:0] writedata,
    output wire [31:0] readdata,
    output wire readdatavalid, writeresponsevalid, waitrequest,
    output wire [1:0] response,
    input wire [5:0] pr_address,
    input wire pr_read, pr_write,
    input wire [31:0] pr_writedata,
    output wire [31:0] pr_readdata,
    output wire pr_readdatavalid, pr_writeresponsevalid, pr_waitrequest,
    output wire [1:0] pr_response,
    output wire [31:0] pr_retired,
    output wire frozen, running, slot_reset,
    output wire [23:0] video_rgb,
    output wire video_de, video_hs, video_vs
);
    wire [`REFERENCE_REQUEST_BITS-1:0] bus_request;
    wire [`REFERENCE_RESPONSE_BITS-1:0] a_bus, b_bus;
    wire probe, a_valid, b_valid;
    wire [7:0] probe_address;
    wire [31:0] a_data, b_data;
    reference_computer #(.BUILD_ID(BUILD_ID)) computer (
        .clk(clk), .reset_n(reset_n), .pixel_clk(pixel_clk), .video_ready(1'b1),
        .address(address), .read(read), .write(write), .byteenable(4'hf), .writedata(writedata),
        .readdata(readdata), .readdatavalid(readdatavalid), .waitrequest(waitrequest),
        .writeresponsevalid(writeresponsevalid), .response(response),
        .video_rgb(video_rgb), .video_de(video_de), .video_hs(video_hs), .video_vs(video_vs),
        .slot_running(running), .slot_request(bus_request),
        .slot_response(persona_b ? b_bus : a_bus));
    fes_link_shell #(.BUILD_ID(BUILD_ID)) shell (
        .clk(clk), .reset_n(reset_n), .address(pr_address), .read(pr_read), .write(pr_write),
        .byteenable(4'hf), .writedata(pr_writedata), .readdata(pr_readdata),
        .readdatavalid(pr_readdatavalid), .writeresponsevalid(pr_writeresponsevalid),
        .response(pr_response), .waitrequest(pr_waitrequest), .req(probe),
        .slot_address(probe_address), .slot_reset(slot_reset),
        .rsp_valid(!drop_response && (persona_b ? b_valid : a_valid)),
        .rsp_data(persona_b ? b_data : a_data), .frozen(frozen), .running(running),
        .isolated_data(), .static_count(), .retired(pr_retired), .last_data());
    reference_persona empty_slot (
        .clk(clk), .reset(slot_reset || persona_b), .req(probe), .address(probe_address),
        .bus_request(bus_request), .bus_response(a_bus), .rsp_valid(a_valid), .rsp_data(a_data));
    reference_persona #(.RAM(1), .ID(`FES_DE25_PR_CONTROL_PERSONA_B)) ram_slot (
        .clk(clk), .reset(slot_reset || !persona_b), .req(probe), .address(probe_address),
        .bus_request(bus_request), .bus_response(b_bus), .rsp_valid(b_valid), .rsp_data(b_data));
endmodule

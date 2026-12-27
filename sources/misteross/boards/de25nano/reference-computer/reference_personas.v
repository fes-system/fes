// SPDX-License-Identifier: GPL-2.0-or-later
// The two slot personas of the DE25 reference computer: an empty slot and a
// 16 KiB RAM expansion. Every slot input ends in a register and every output
// starts from one, as link-proof/fpga/shell.v requires.
`include "generated/fes_de25_pr_control.vh"
`include "reference_bus.vh"
module reference_persona #(
    parameter RAM = 0,
    parameter [31:0] ID = `FES_DE25_PR_CONTROL_PERSONA_A
) (
    input wire clk, reset, req,
    input wire [7:0] address,
    input wire [`REFERENCE_REQUEST_BITS-1:0] bus_request,
    output reg rsp_valid,
    output reg [31:0] rsp_data,
    (* preserve, dont_merge, noprune *) output reg [`REFERENCE_RESPONSE_BITS-1:0] bus_response
);
    (* preserve, dont_merge *) reg request_q, reset_q;
    (* preserve, dont_merge *) reg [7:0] address_q;
    (* preserve, dont_merge *) reg [`REFERENCE_REQUEST_BITS-1:0] bus_q;
    reg valid_q, valid_r;
    reg [7:0] address_r;
    reg [31:0] answer_q;
    wire [13:0] bus_address = bus_q[`REFERENCE_REQUEST_ADDRESS];
    wire write_enable = !reset_q && bus_q[`REFERENCE_REQUEST_RUN] && bus_q[`REFERENCE_REQUEST_WRITE];
    wire [7:0] read_data;
    generate if (RAM) begin : expansion
        (* ramstyle = "M20K" *) reg [7:0] memory [0:16383];
        reg [7:0] read_q;
        always @(posedge clk) begin
            if (write_enable) memory[bus_address] <= bus_q[`REFERENCE_REQUEST_DATA];
            read_q <= memory[bus_address];
        end
        assign read_data = read_q;
    end else begin : empty
        assign read_data = 8'hff;
    end endgenerate
    always @(posedge clk) begin
        request_q <= req;
        reset_q <= reset;
        address_q <= address;
        bus_q <= bus_request;
        bus_response <= {RAM != 0, read_data};
        valid_q <= request_q;
        address_r <= address_q;
        valid_r <= valid_q;
        rsp_valid <= valid_r && !reset_q;
        answer_q <= address_r == 0 ? ID : {ID[31:16], address_r, ~address_r};
        rsp_data <= answer_q;
        if (reset_q) begin valid_q <= 0; valid_r <= 0; rsp_valid <= 0; end
    end
endmodule

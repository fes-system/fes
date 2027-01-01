// Clock, calibration, retrace and memory are supplied by the bench or shell.
// No host is needed to issue a short capture. Reset to run it again.
module fes_sst1_rom_de25 #(
    parameter int WORDS = 8192,
    parameter logic [6:0] WINDOW = 0
) (
    input  logic clk, reset, memory_ready, vblank,
    output logic done,
    output logic [31:0] status,
    output logic fault, mem_fault,
    output logic [23:0] fault_addr,
    output logic [29:0] awaddr, araddr,
    output logic [7:0] awlen, arlen,
    output logic awvalid, wvalid, wlast, arvalid, rready, bready,
    output logic [255:0] wdata,
    output logic [31:0] wstrb,
    input  logic awready, wready, arready, rvalid, rlast, bvalid,
    input  logic [1:0] bresp, rresp,
    input  logic [255:0] rdata
);
    logic host_valid, host_ready, drained;
    logic [23:0] host_addr;
    logic [31:0] host_data;

    fes_sst1_player #(.DEPTH(WORDS)) player (
        .clk, .reset, .length(14'(WORDS)), .host_valid, .host_ready, .host_addr, .host_data,
        .busy(status[9] || !drained), .failed(fault || mem_fault), .done
    );
    wire unused_front_request;
    wire [15:0] unused_card_events;
    wire [5:0] unused_port_events;
    wire unused_tmu_valid, unused_tmu_write;
    wire [16:0] unused_tmu_addr;
    wire [255:0] unused_tmu_data;
    wire [31:0] unused_tmu_be;
    fes_sst1_de25 #(.WINDOW(WINDOW)) board (
        .tmu_valid(unused_tmu_valid), .tmu_write(unused_tmu_write), .tmu_addr(unused_tmu_addr),
        .tmu_data(unused_tmu_data), .tmu_be(unused_tmu_be),
        .tmu_ready(1'b1), .tmu_rvalid(1'b0), .tmu_rdata(256'b0),
        .command_reset(reset), .setup_reset(reset), .raster_reset(reset), .sampler_reset(reset),
        .clk, .reset, .memory_ready, .vblank, .port_reset(reset),
        .front_grant(1'b1), .front_request(unused_front_request), .host_valid, .host_ready, .host_addr, .host_data,
        .host_halves(2'b11),
        .card_events(unused_card_events), .port_events(unused_port_events),
        .status, .fault, .mem_fault, .drained, .fault_addr, .awaddr, .araddr, .awlen, .arlen,
        .awvalid, .wvalid, .wlast, .arvalid, .rready, .bready, .wdata, .wstrb,
        .awready, .wready, .arready, .rvalid, .rlast, .bvalid, .bresp, .rresp, .rdata
    );
endmodule

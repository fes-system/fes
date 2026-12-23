// Permanently idle 256-bit AXI4 manager terminating agilex_hps.f2sdram in the
// DE25-Nano HPS-first pure-FPGA splash (#878).
//
// Keeps f2sdram legally connected for Quartus Prime Pro 26.3 while guaranteeing
// zero fabric-to-HPS bus transactions (arvalid, awvalid, wvalid, bready, and
// rready are hardwired to 0). Response/read-data inputs are folded into
// preserved registers so Synthesis cannot disconnect F2SDRAM_RDATA.
`timescale 1 ps / 1 ps
module fes_de25_f2sdram_idle (
    input  wire         clk,
    input  wire         reset,

    output wire [31:0]  man_araddr,
    output wire [1:0]   man_arburst,
    output wire [3:0]   man_arcache,
    output wire [4:0]   man_arid,
    output wire [7:0]   man_arlen,
    output wire         man_arlock,
    output wire [2:0]   man_arprot,
    output wire [3:0]   man_arqos,
    input  wire         man_arready,
    output wire [2:0]   man_arsize,
    output wire         man_arvalid,
    output wire [31:0]  man_awaddr,
    output wire [1:0]   man_awburst,
    output wire [3:0]   man_awcache,
    output wire [4:0]   man_awid,
    output wire [7:0]   man_awlen,
    output wire         man_awlock,
    output wire [2:0]   man_awprot,
    output wire [3:0]   man_awqos,
    input  wire         man_awready,
    output wire [2:0]   man_awsize,
    output wire         man_awvalid,
    input  wire [4:0]   man_bid,
    output wire         man_bready,
    input  wire [1:0]   man_bresp,
    input  wire         man_bvalid,
    input  wire [255:0] man_rdata,
    input  wire [4:0]   man_rid,
    input  wire         man_rlast,
    output wire         man_rready,
    input  wire [1:0]   man_rresp,
    input  wire         man_rvalid,
    output wire [255:0] man_wdata,
    output wire         man_wlast,
    input  wire         man_wready,
    output wire [31:0]  man_wstrb,
    output wire         man_wvalid,
    output wire [24:0]  man_aruser,
    output wire [24:0]  man_awuser,
    output wire [7:0]   man_wuser,
    input  wire [7:0]   man_buser,
    output wire [3:0]   man_arregion,
    input  wire [7:0]   man_ruser,
    output wire [3:0]   man_awregion
);

assign man_araddr   = 32'd0;
assign man_arburst  = 2'd0;
assign man_arcache  = 4'd0;
assign man_arid     = 5'd0;
assign man_arlen    = 8'd0;
assign man_arlock   = 1'b0;
assign man_arprot   = 3'd0;
assign man_arqos    = 4'd0;
assign man_arsize   = 3'd0;
assign man_arvalid = 1'b0;
assign man_awaddr   = 32'd0;
assign man_awburst  = 2'd0;
assign man_awcache  = 4'd0;
assign man_awid     = 5'd0;
assign man_awlen    = 8'd0;
assign man_awlock   = 1'b0;
assign man_awprot   = 3'd0;
assign man_awqos    = 4'd0;
assign man_awsize   = 3'd0;
assign man_awvalid = 1'b0;
assign man_bready   = 1'b0;
assign man_rready   = 1'b0;
assign man_wdata    = 256'd0;
assign man_wlast    = 1'b0;
assign man_wstrb    = 32'd0;
assign man_wvalid = 1'b0;
assign man_aruser   = 25'd0;
assign man_awuser   = 25'd0;
assign man_wuser    = 8'd0;
assign man_arregion = 4'd0;
assign man_awregion = 4'd0;

(* noprune *) reg [7:0] rdata_fold;
(* noprune *) reg       resp_fold;

always @(posedge clk) begin
    if (reset) begin
        rdata_fold <= 8'd0;
        resp_fold  <= 1'b0;
    end else begin
        rdata_fold <= {
            ^man_rdata[255:224], ^man_rdata[223:192],
            ^man_rdata[191:160], ^man_rdata[159:128],
            ^man_rdata[127:96],  ^man_rdata[95:64],
            ^man_rdata[63:32],   ^man_rdata[31:0]
        };
        resp_fold <= ^{
            man_arready, man_awready, man_wready,
            man_bvalid, man_bresp, man_bid, man_buser,
            man_rvalid, man_rresp, man_rlast, man_rid, man_ruser
        };
    end
end

endmodule

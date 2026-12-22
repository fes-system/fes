// SPDX-License-Identifier: GPL-3.0-or-later
// The board's FPGA-only LPDDR4 (bank B, 1 GiB) for a port that opts in with
// fes/ddram.toml: Terasic's controller (fes_mister_emif_b, generated from the
// vendor's reference by fpga_ddr.py), its calibration driver and their
// resets. The controller's AXI4 port runs in the core's DDRAM_CLK; the
// calibration port in CLOCK1_50. Both come out of reset after configuration
// alone, so a processor reset does not recalibrate the memory.
module fes_mister_lpddr_board (
    input  wire         clock50,
    input  wire         ninit_done,
    input  wire         ddram_clk,
    output wire         calibrated,
    output wire         controller_ready,

    input  wire         awvalid,
    output wire         awready,
    input  wire [29:0]  awaddr,
    input  wire [7:0]   awlen,
    input  wire         wvalid,
    output wire         wready,
    input  wire [255:0] wdata,
    input  wire [31:0]  wstrb,
    input  wire         wlast,
    output wire         bvalid,
    input  wire         bready,
    input  wire         arvalid,
    output wire         arready,
    input  wire [29:0]  araddr,
    input  wire [7:0]   arlen,
    output wire         rvalid,
    input  wire         rready,
    output wire [255:0] rdata,

    output wire         LPDDR4B_CS_n,
    output wire [5:0]   LPDDR4B_CA,
    output wire         LPDDR4B_CKE,
    inout  wire [31:0]  LPDDR4B_DQ,
    inout  wire [3:0]   LPDDR4B_DQS,
    inout  wire [3:0]   LPDDR4B_DQS_n,
    inout  wire [3:0]   LPDDR4B_DM,
    output wire         LPDDR4B_CK,
    output wire         LPDDR4B_CK_n,
    output wire         LPDDR4B_RESET_n,
    input  wire         LPDDR4B_RZQ,
    input  wire         LPDDR4B_REFCLK_p
);
    wire port_reset_n, calibration_reset_n;
    fes_de25_top_reset port_reset (
        .clk(ddram_clk), .ninit_done(ninit_done), .pll_locked(1'b1), .reset_n(port_reset_n)
    );
    fes_de25_top_reset calibration_reset (
        .clk(clock50), .ninit_done(ninit_done), .pll_locked(1'b1), .reset_n(calibration_reset_n)
    );

    wire [26:0] cal_araddr, cal_awaddr;
    wire [2:0]  cal_arprot, cal_awprot;
    wire [31:0] cal_rdata, cal_wdata;
    wire [3:0]  cal_wstrb;
    wire [1:0]  cal_rresp, cal_bresp;
    wire cal_arvalid, cal_arready, cal_rvalid, cal_rready, cal_awvalid, cal_awready;
    wire cal_wvalid, cal_wready, cal_bvalid, cal_bready;
    axil_driver_calibration #(.AXIL_DRIVER_ADDRESS_WIDTH(27)) calibration (
        .axil_driver_clk(clock50), .axil_driver_rst_n(calibration_reset_n), .cal_done_rst_n(calibrated),
        .axil_driver_araddr(cal_araddr), .axil_driver_arprot(cal_arprot), .axil_driver_arvalid(cal_arvalid),
        .axil_driver_arready(cal_arready), .axil_driver_rdata(cal_rdata), .axil_driver_rresp(cal_rresp),
        .axil_driver_rvalid(cal_rvalid), .axil_driver_rready(cal_rready),
        .axil_driver_awaddr(cal_awaddr), .axil_driver_awprot(cal_awprot), .axil_driver_awvalid(cal_awvalid),
        .axil_driver_awready(cal_awready), .axil_driver_wdata(cal_wdata), .axil_driver_wstrb(cal_wstrb),
        .axil_driver_wvalid(cal_wvalid), .axil_driver_wready(cal_wready), .axil_driver_bresp(cal_bresp),
        .axil_driver_bvalid(cal_bvalid), .axil_driver_bready(cal_bready)
    );

    wire [6:0] unused_bid, unused_rid;
    wire [1:0] unused_bresp, unused_rresp;
    wire unused_rlast;
    fes_mister_emif_b memory (
        .fabric100_clk(ddram_clk), .control50_clk(clock50), .reset_reset_n(port_reset_n),
        .emif_lpddr4b_s0_axi4_ctrl_ready_reset_n(controller_ready),
        .emif_lpddr4b_s0_axi4_awaddr(awaddr), .emif_lpddr4b_s0_axi4_awburst(2'b01),
        .emif_lpddr4b_s0_axi4_awid(7'd0), .emif_lpddr4b_s0_axi4_awlen(awlen), .emif_lpddr4b_s0_axi4_awlock(1'b0),
        .emif_lpddr4b_s0_axi4_awqos(4'd0), .emif_lpddr4b_s0_axi4_awsize(3'd5),
        .emif_lpddr4b_s0_axi4_awvalid(awvalid), .emif_lpddr4b_s0_axi4_awuser(14'd0),
        .emif_lpddr4b_s0_axi4_awprot(3'd0), .emif_lpddr4b_s0_axi4_awready(awready),
        .emif_lpddr4b_s0_axi4_araddr(araddr), .emif_lpddr4b_s0_axi4_arburst(2'b01),
        .emif_lpddr4b_s0_axi4_arid(7'd0), .emif_lpddr4b_s0_axi4_arlen(arlen), .emif_lpddr4b_s0_axi4_arlock(1'b0),
        .emif_lpddr4b_s0_axi4_arqos(4'd0), .emif_lpddr4b_s0_axi4_arsize(3'd5),
        .emif_lpddr4b_s0_axi4_arvalid(arvalid), .emif_lpddr4b_s0_axi4_aruser(14'd0),
        .emif_lpddr4b_s0_axi4_arprot(3'd0), .emif_lpddr4b_s0_axi4_arready(arready),
        .emif_lpddr4b_s0_axi4_wdata(wdata), .emif_lpddr4b_s0_axi4_wstrb(wstrb), .emif_lpddr4b_s0_axi4_wlast(wlast),
        .emif_lpddr4b_s0_axi4_wvalid(wvalid), .emif_lpddr4b_s0_axi4_wready(wready),
        .emif_lpddr4b_s0_axi4_bready(bready), .emif_lpddr4b_s0_axi4_bid(unused_bid),
        .emif_lpddr4b_s0_axi4_bresp(unused_bresp), .emif_lpddr4b_s0_axi4_bvalid(bvalid),
        .emif_lpddr4b_s0_axi4_rready(rready), .emif_lpddr4b_s0_axi4_rdata(rdata),
        .emif_lpddr4b_s0_axi4_rid(unused_rid), .emif_lpddr4b_s0_axi4_rlast(unused_rlast),
        .emif_lpddr4b_s0_axi4_rresp(unused_rresp), .emif_lpddr4b_s0_axi4_rvalid(rvalid),
        .emif_lpddr4b_s0_axi4lite_reset_n_reset_n(calibration_reset_n),
        .emif_lpddr4b_s0_axi4lite_awaddr(cal_awaddr), .emif_lpddr4b_s0_axi4lite_awprot(cal_awprot),
        .emif_lpddr4b_s0_axi4lite_awvalid(cal_awvalid), .emif_lpddr4b_s0_axi4lite_awready(cal_awready),
        .emif_lpddr4b_s0_axi4lite_araddr(cal_araddr), .emif_lpddr4b_s0_axi4lite_arprot(cal_arprot),
        .emif_lpddr4b_s0_axi4lite_arvalid(cal_arvalid), .emif_lpddr4b_s0_axi4lite_arready(cal_arready),
        .emif_lpddr4b_s0_axi4lite_wdata(cal_wdata), .emif_lpddr4b_s0_axi4lite_wstrb(cal_wstrb),
        .emif_lpddr4b_s0_axi4lite_wvalid(cal_wvalid), .emif_lpddr4b_s0_axi4lite_wready(cal_wready),
        .emif_lpddr4b_s0_axi4lite_bready(cal_bready), .emif_lpddr4b_s0_axi4lite_bresp(cal_bresp),
        .emif_lpddr4b_s0_axi4lite_bvalid(cal_bvalid), .emif_lpddr4b_s0_axi4lite_rready(cal_rready),
        .emif_lpddr4b_s0_axi4lite_rdata(cal_rdata), .emif_lpddr4b_s0_axi4lite_rresp(cal_rresp),
        .emif_lpddr4b_s0_axi4lite_rvalid(cal_rvalid),
        .emif_lpddr4b_mem_mem_cs(LPDDR4B_CS_n), .emif_lpddr4b_mem_mem_ca(LPDDR4B_CA),
        .emif_lpddr4b_mem_mem_cke(LPDDR4B_CKE), .emif_lpddr4b_mem_mem_dq(LPDDR4B_DQ),
        .emif_lpddr4b_mem_mem_dqs_t(LPDDR4B_DQS), .emif_lpddr4b_mem_mem_dqs_c(LPDDR4B_DQS_n),
        .emif_lpddr4b_mem_mem_dmi(LPDDR4B_DM), .emif_lpddr4b_mem_ck_mem_ck_t(LPDDR4B_CK),
        .emif_lpddr4b_mem_ck_mem_ck_c(LPDDR4B_CK_n), .emif_lpddr4b_mem_reset_n_mem_reset_n(LPDDR4B_RESET_n),
        .emif_lpddr4b_oct_oct_rzqin(LPDDR4B_RZQ), .emif_lpddr4b_ref_clk_clk(LPDDR4B_REFCLK_p)
    );
endmodule

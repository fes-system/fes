// SPDX-License-Identifier: GPL-3.0-or-later
// The bench top for sim/capture_tb.cpp: the capture fixture's controller
// (sim/sdram_capture/rtl/scan.sv) with the shell's capture and clock cell, on
// clocks the bench drives with their real phases. A few groups, a short
// power-up wait and a refresh every 200 clocks keep the run short.
module capture_bench (
    input  wire        clk,
    input  wire        clk_capture,
    input  wire        reset,
    output wire [1:0]  result,
    output wire [7:0]  scans,
    output wire        dram_clk,
    output wire        dram_cke,
    output wire [12:0] dram_addr,
    output wire [1:0]  dram_ba,
    output wire [1:0]  dram_dqm,
    output wire        dram_cs_n,
    output wire        dram_ras_n,
    output wire        dram_cas_n,
    output wire        dram_we_n,
    inout  wire [15:0] dram_dq
);
    scan #(.GROUP_BITS(6), .INIT_CLOCKS(40), .REFRESH_CLOCKS(200)) scan (
        .clk(clk), .clk_capture(clk_capture), .reset(reset), .result(result), .scans(scans),
        .SDRAM_CLK(dram_clk), .SDRAM_CKE(dram_cke), .SDRAM_A(dram_addr), .SDRAM_BA(dram_ba),
        .SDRAM_DQ(dram_dq), .SDRAM_DQML(dram_dqm[0]), .SDRAM_DQMH(dram_dqm[1]), .SDRAM_nCS(dram_cs_n),
        .SDRAM_nCAS(dram_cas_n), .SDRAM_nRAS(dram_ras_n), .SDRAM_nWE(dram_we_n)
    );
endmodule

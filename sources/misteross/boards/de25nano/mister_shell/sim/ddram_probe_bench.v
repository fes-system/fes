// SPDX-License-Identifier: GPL-3.0-or-later
// Bench top for the DDRAM probe fixture (sim.py --ddram, sim/ddram_probe_tb.cpp):
// the probe's rtl/probe.sv on fes_mister_ddram and fes_mister_window as
// fes_de25_mister_shell connects them, with capture's p0 and the window
// master brought out to the bench.
module ddram_probe_bench (
    input  wire         ddram_clk,
    input  wire         machine_clk,
    input  wire         reset_n,
    input  wire         hold,
    input  wire         grant_valid,
    input  wire [31:0]  grant_base,
    input  wire         fault_clear,
    output wire [2:0]   fault_port,
    output wire         fault_no_grant,
    output wire         fault_outside,
    input  wire         probe_reset,
    output wire [1:0]   result,
    output wire [28:0]  first_bad,
    output wire [15:0]  latency_min,
    output wire [15:0]  latency_max,
    output wire [31:0]  read_clocks,
    output wire         p0_reset,
    output wire         p0_drained,
    input  wire [27:0]  p0_address,
    input  wire [7:0]   p0_burstcount,
    output wire         p0_waitrequest,
    input  wire         p0_write,
    input  wire [127:0] p0_writedata,
    input  wire [15:0]  p0_byteenable,
    output wire [31:0]  win_address,
    output wire [7:0]   win_burstcount,
    output wire         win_read,
    output wire         win_write,
    output wire [127:0] win_writedata,
    output wire [15:0]  win_byteenable,
    input  wire         win_waitrequest,
    input  wire [127:0] win_readdata,
    input  wire         win_readdatavalid,
    input  wire         win_writeresponsevalid,
    output wire         idle,
    output wire         flushing
);
    wire ddram_busy, ddram_dout_ready, ddram_rd, ddram_we;
    wire [7:0] ddram_burstcnt, ddram_be;
    wire [28:0] ddram_addr;
    wire [63:0] ddram_dout, ddram_din;
    probe probe (
        .clk(ddram_clk), .reset(probe_reset), .result(result), .first_bad(first_bad),
        .latency_min(latency_min), .latency_max(latency_max), .read_clocks(read_clocks),
        .DDRAM_BUSY(ddram_busy), .DDRAM_BURSTCNT(ddram_burstcnt), .DDRAM_ADDR(ddram_addr),
        .DDRAM_DOUT(ddram_dout), .DDRAM_DOUT_READY(ddram_dout_ready), .DDRAM_RD(ddram_rd),
        .DDRAM_DIN(ddram_din), .DDRAM_BE(ddram_be), .DDRAM_WE(ddram_we)
    );
    wire flush, cmd_valid, cmd_write, cmd_pop, wdata_valid, wdata_pop, rdata_push;
    wire [28:0] cmd_addr;
    wire [7:0] cmd_burst;
    wire [127:0] wdata, rdata;
    wire [15:0] wdata_be;
    wire [1:0] rdata_mask;
    fes_mister_ddram ddram (
        .ddram_clk(ddram_clk), .ddram_busy(ddram_busy), .ddram_burstcnt(ddram_burstcnt),
        .ddram_addr(ddram_addr), .ddram_dout(ddram_dout), .ddram_dout_ready(ddram_dout_ready),
        .ddram_rd(ddram_rd), .ddram_din(ddram_din), .ddram_be(ddram_be), .ddram_we(ddram_we),
        .machine_clk(machine_clk), .flush(flush), .flushing(flushing),
        .cmd_valid(cmd_valid), .cmd_write(cmd_write), .cmd_addr(cmd_addr), .cmd_burst(cmd_burst), .cmd_pop(cmd_pop),
        .wdata_valid(wdata_valid), .wdata(wdata), .wdata_be(wdata_be), .wdata_pop(wdata_pop),
        .rdata_push(rdata_push), .rdata_mask(rdata_mask), .rdata(rdata)
    );
    fes_mister_window window (
        .clk(machine_clk), .reset_n(reset_n), .hold(hold),
        .grant_valid(grant_valid), .grant_base(grant_base), .fault_clear(fault_clear),
        .fault_port(fault_port), .fault_no_grant(fault_no_grant), .fault_outside(fault_outside),
        .p0_reset(p0_reset), .p0_drained(p0_drained), .p0_address(p0_address), .p0_burstcount(p0_burstcount),
        .p0_waitrequest(p0_waitrequest), .p0_write(p0_write), .p0_writedata(p0_writedata),
        .p0_byteenable(p0_byteenable),
        .ddram_flush(flush), .ddram_flushing(flushing),
        .cmd_valid(cmd_valid), .cmd_write(cmd_write), .cmd_addr(cmd_addr), .cmd_burst(cmd_burst), .cmd_pop(cmd_pop),
        .wdata_valid(wdata_valid), .wdata(wdata), .wdata_be(wdata_be), .wdata_pop(wdata_pop),
        .rdata_push(rdata_push), .rdata_mask(rdata_mask), .rdata(rdata),
        .win_address(win_address), .win_burstcount(win_burstcount), .win_read(win_read), .win_write(win_write),
        .win_writedata(win_writedata), .win_byteenable(win_byteenable), .win_waitrequest(win_waitrequest),
        .win_readdata(win_readdata), .win_readdatavalid(win_readdatavalid),
        .win_writeresponsevalid(win_writeresponsevalid), .idle(idle)
    );
endmodule

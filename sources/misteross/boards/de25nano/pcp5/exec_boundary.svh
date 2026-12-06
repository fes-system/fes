// SPDX-License-Identifier: MIT
// Inserted in the area fixture with the same cabling for scalar and U/V.
// The cached engine owns the real ROM/128-bit Avalon guest-memory path.
// The AT I/O and interrupt ports still connect to the synthetic boundary.
// The subsystem cannot yet boot firmware or run a protected-mode guest.
wire [27:0] exec_line;
wire [31:0] exec_pc, exec_pc0, exec_pc1;
wire exec_stopped, exec_fp_busy;
wire [1:0] exec_stop_reason, exec_retire;
reg [101:0] observed;
always_ff @(posedge clk)
    observed <= {exec_pc, exec_pc0, exec_pc1, exec_stopped, exec_stop_reason, exec_retire, exec_fp_busy};
assign ddr_address = {RAM_BASE[31:24], exec_line[19:0]};
assign ddr_burstcount = 8'd1;
pcp5_cached_exec fit_engine (
    .clk(clk), .reset(reset || cold_reset), .pair_enable(PCP5_PAIR),
    .snoop(dma_done && dma_write), .snoop_line({8'd0, dma_address[23:4]}),
    .av_address(exec_line), .av_read(ddr_read), .av_write(ddr_write), .av_be(ddr_byteenable),
    .av_wdata(ddr_writedata), .av_wait(ddr_waitrequest), .av_rvalid(ddr_readdatavalid), .av_rdata(ddr_readdata),
    .pc(exec_pc), .stopped(exec_stopped), .stop_reason(exec_stop_reason), .retire_count(exec_retire),
    .retire_pc0(exec_pc0), .retire_pc1(exec_pc1), .fp_busy(exec_fp_busy)
);

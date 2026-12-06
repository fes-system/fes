// SPDX-License-Identifier: MIT
// Resource-fit fixture only. This body replaces the CPU behind its actual
// motherboard port declaration. Distinct register taps drive the request,
// status and data lanes. Every dynamic motherboard response feeds back
// into the shift register so that its producing logic remains observable.
// The values are not legal bus transactions. Never load this diagnostic.
logic [511:0] shell_stimulus;
wire [511:0] shell_responses = {
    a20m, attr_upper, queue16, gov_preset, gov_frequency, gov_turbo,
    ddr_waitrequest, ddr_readdata, ddr_readdatavalid,
    mmio_ready, mmio_rvalid, mmio_rdata,
    dma_valid, dma_write, dma_address, dma_wdata, flush_request,
    io_ack, io_rdata, intr, inta_ack, inta_vector, x87_f0, x87_f1, lfb
};
always_ff @(posedge clk) begin
    if (cold_reset || reset)
        shell_stimulus <= 512'd1;
    else
        shell_stimulus <= {shell_stimulus[510:0], shell_stimulus[511] ^ shell_stimulus[490]}
                          ^ shell_responses;
end
assign {
    ddr_address, ddr_burstcount, ddr_read, ddr_write, ddr_writedata, ddr_byteenable,
    mmio_valid, mmio_write, mmio_address, mmio_byteenable, mmio_wdata,
    dma_done, dma_rdata, flush_done, io_req, io_write, io_port, io_size, io_wdata,
    inta_req, trace_retire, trace_vector, trace_halt, trace_unimplemented, shutdown,
    trace_mem_idle, trace_gov_hold, x87_irq13, arch_eip, arch_sel
} = shell_stimulus;

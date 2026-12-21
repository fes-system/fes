// SPDX-License-Identifier: MIT
// Connections to the lean AT motherboard, including the remapped BIOS
// ROM, motherboard PIC handshake and three-port DE25 DDR window.
// These imported motherboard parameters selected the old CPU and governor.
wire unused_legacy_cpu_options = ^{GOV_N,GOV_D,I486,ATTR_UPPER};
wire [1:0] p5_retired, p5_reason;
wire [15:0] p5_cs;
wire [31:0] p5_flags;
wire p5_stop;
assign cpu_stopped = p5_stop;
assign cpu_retire = |p5_retired;
assign cpu_sel = {64'd0,p5_cs,16'd0};
assign cpu_mmio_address[fes_i386_pkg::PA-3:18] = '0;
assign cpu_halt = 1'b0;
assign gov_hold = 1'b0;
assign cpu_shutdown = 1'b0;
assign flush_done = flush_request && cpu_mem_idle && rom_idle;

pcp5_at_cpu #(.EMS(EMS_PAGES != 0), .RAM_MIB(RAM_MIB)) cpu (
    .clk,.reset(p0_reset),.cpu_reset,.hold(exec_reset || flush_request),.flush(flush_request),.pair_enable(1'b1),.a20m,.intr,
    .inta_req(cpu_inta_req),.inta_ack,.inta_vector(inta_result),.last_vector(cpu_vector),.x87_irq13,
    .idle(cpu_mem_idle),.pc(),.eip(cpu_eip),.cs(p5_cs),.eflags(p5_flags),.cr0(),.flat_active(),
    .debug_reg(3'd0),.debug_data(),.retire_count(p5_retired),.stopped(p5_stop),.stop_reason(p5_reason),
    .io_valid(cpu_io_req),.io_write(cpu_io_write),.io_port(cpu_io_port),.io_size(cpu_io_size),.io_wdata(cpu_io_wdata),
    .io_ready(io_ack),.io_rdata(io_result),
    .dma_valid,.dma_write,.dma_addr(dma_address),.dma_wdata,.dma_done,.dma_rdata,
    .mmio_valid(mem_valid),.mmio_write(mem_write),.mmio_addr(cpu_mmio_address[17:0]),
    .mmio_wdata(mem_wdata),.mmio_be(mem_byteenable),.mmio_ready(mem_ready),
    .mmio_rvalid(mem_rvalid),.mmio_rdata(mem_rdata),
    .av_address(cpu_ddr_address),.av_read(cpu_ddr_read),.av_write(cpu_ddr_write),
    .av_be(cpu_ddr_byteenable),.av_burst(cpu_ddr_burstcount),.av_wdata(cpu_ddr_writedata),.av_wait(cpu_ddr_waitrequest),
    .av_rvalid(cpu_ddr_readdatavalid),.av_rdata(cpu_ddr_readdata)
);

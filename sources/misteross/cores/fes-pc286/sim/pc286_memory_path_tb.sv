// SPDX-License-Identifier: MIT
module pc286_memory_path_tb (
    input wire clk, reset, cpu_enabled,
    output wire ready, cpu_tick, halted, unsupported,
    output wire [1:0] phase,
    output wire [3:0] status,
    output wire complete,
    output wire [27:0] p0_address,
    output wire [7:0] p0_burstcount,
    output wire p0_read, p0_write,
    output wire [127:0] p0_writedata,
    output wire [15:0] p0_byteenable,
    input wire p0_waitrequest,
    input wire [127:0] p0_readdata,
    input wire p0_readdatavalid
);
    wire mem_valid, mem_write, mem_done;
    wire [23:0] mem_address;
    wire [1:0] mem_lanes;
    wire [15:0] mem_wdata, mem_rdata;
    /* verilator lint_off PINCONNECTEMPTY */
    pc286_at_bus bus (
        .clk(clk), .reset(reset || !cpu_enabled), .intr(1'b0), .a20m(1'b0),
        .hold(1'b0), .hlda(), .ram_wait(1'b1), .rom_waits(2'd0),
        .cpu_tick(cpu_tick), .halted(halted), .unsupported(unsupported),
        .mem_valid(mem_valid), .mem_write(mem_write), .mem_address(mem_address),
        .mem_lanes(mem_lanes), .mem_wdata(mem_wdata), .mem_done(mem_done), .mem_rdata(mem_rdata),
        .io_valid(), .io_write(), .io_port(), .io_size(), .io_wdata(), .io_done(1'b0), .io_rdata(32'd0),
        .inta_valid(), .inta_done(1'b0), .inta_vector(8'd0)
    );
    pc286_memory #(.ROM_HEX("test.hex")) memory (
        .clk(clk), .reset(reset), .valid(mem_valid), .write(mem_write), .address(mem_address),
        .lanes(mem_lanes), .wdata(mem_wdata), .done(mem_done), .idle(), .ready(ready), .rdata(mem_rdata),
        .p0_address(p0_address), .p0_burstcount(p0_burstcount), .p0_read(p0_read), .p0_write(p0_write),
        .p0_writedata(p0_writedata), .p0_byteenable(p0_byteenable), .p0_waitrequest(p0_waitrequest),
        .p0_readdata(p0_readdata), .p0_readdatavalid(p0_readdatavalid)
    );
    /* verilator lint_on PINCONNECTEMPTY */
    assign phase = bus.cpu.phase;
    assign status = bus.status;
    assign complete = bus.cpu.cycle_complete;
endmodule

// SPDX-License-Identifier: MIT
// Top wrapper for Verilator co-sim of DE25 pc386_net_bridge.
module net_bridge_sim_top (
    input  wire        clk,
    input  wire        reset,
    input  wire        hold,
    output wire        busy_out,
    input  wire        io_access,
    input  wire        io_write,
    input  wire        io_word,
    input  wire [3:0]  io_addr,
    input  wire [15:0] io_wdata,
    output wire [15:0] io_rdata,
    output wire        irq_out,
    output wire [28:0] mem_address,
    output wire        mem_read,
    output wire        mem_write,
    output wire [63:0] mem_writedata,
    output wire [7:0]  mem_byteenable,
    input  wire        mem_waitrequest,
    input  wire        mem_readdatavalid,
    input  wire [63:0] mem_readdata
);
    pc386_net_bridge #(.POLL_DIV(32)) bridge (
        .clk(clk),
        .reset(reset),
        .hold(hold),
        .busy_out(busy_out),
        .io_access(io_access),
        .io_write(io_write),
        .io_word(io_word),
        .io_addr(io_addr),
        .io_wdata(io_wdata),
        .io_rdata(io_rdata),
        .irq_out(irq_out),
        .mem_address(mem_address),
        .mem_read(mem_read),
        .mem_write(mem_write),
        .mem_writedata(mem_writedata),
        .mem_byteenable(mem_byteenable),
        .mem_waitrequest(mem_waitrequest),
        .mem_readdatavalid(mem_readdatavalid),
        .mem_readdata(mem_readdata)
    );
endmodule

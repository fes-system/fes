// SPDX-License-Identifier: MIT
// Top wrapper pairing derived DE25 pc386_uart and pc386_uart_bridge for co-sim.
module uart_bridge_sim_top (
    input  wire        clk,
    input  wire        reset,
    input  wire        hold,
    input  wire        access,
    input  wire        write,
    input  wire [2:0]  address,
    input  wire [7:0]  wdata,
    output wire [7:0]  rdata,
    output wire        irq,
    output wire [28:0] mem_address,
    output wire        mem_read,
    output wire        mem_write,
    output wire [63:0] mem_writedata,
    output wire [7:0]  mem_byteenable,
    input  wire        mem_waitrequest,
    input  wire        mem_readdatavalid,
    input  wire [63:0] mem_readdata
);
    wire       tx_valid, dtr, rts, rx_valid, rx_ready;
    wire       cts, dsr, ri, dcd, turbo_baud;
    wire [7:0] tx_byte, rx_byte;

    pc386_uart #(.US_N(1), .US_D(100)) uart (
        .clk(clk), .reset(reset),
        .access(access), .write(write), .address(address),
        .wdata(wdata), .rdata(rdata), .irq(irq),
        .rx_valid(rx_valid), .rx_byte(rx_byte), .rx_ready(rx_ready),
        .cts_in(cts), .dsr_in(dsr), .ri_in(ri), .dcd_in(dcd),
        .turbo_baud(turbo_baud),
        .tx_valid(tx_valid), .tx_byte(tx_byte),
        .dtr_out(dtr), .rts_out(rts)
    );

    pc386_uart_bridge #(.POLL_DIV(64)) bridge (
        .clk(clk), .reset(reset), .hold(hold), .busy_out(),
        .tx_valid(tx_valid), .tx_byte(tx_byte), .dtr_in(dtr), .rts_in(rts),
        .rx_valid(rx_valid), .rx_byte(rx_byte), .rx_ready(rx_ready),
        .cts_out(cts), .dsr_out(dsr), .ri_out(ri), .dcd_out(dcd),
        .turbo_baud_out(turbo_baud),
        .mem_address(mem_address), .mem_read(mem_read), .mem_write(mem_write),
        .mem_writedata(mem_writedata), .mem_byteenable(mem_byteenable),
        .mem_waitrequest(mem_waitrequest), .mem_readdatavalid(mem_readdatavalid),
        .mem_readdata(mem_readdata)
    );
endmodule

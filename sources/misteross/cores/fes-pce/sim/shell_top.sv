// SPDX-License-Identifier: GPL-2.0-or-later
// Fabric-side host bus test. The testbench supplies the PLL output clock.
module shell_top (
    input logic clk, reset, file_io, user_io, strobe,
    input logic [15:0] host_word,
    output logic wait_io,
    output logic [15:0] host_reply,
    output logic save_wr,
    output logic [10:0] save_addr,
    output logic [7:0] save_data,
    output logic [28:0] dd_addr,
    output logic dd_rd, dd_wr,
    output logic [63:0] dd_write,
    output logic [7:0] dd_be,
    input logic [63:0] dd_read,
    input logic dd_busy, dd_valid,
    output logic [7:0] red, green, blue,
    output logic pixel_ce, de,
    output logic [15:0] audio_l, audio_r
);
    wire [45:0] bus;
    assign bus[45:38] = 0;
    assign bus[35:33] = {file_io,user_io,strobe};
    assign bus[31:16] = host_word;
    assign wait_io = bus[37];
    assign host_reply = bus[15:0];
    // Observe the synthetic card's completion signature at the RAM port.
    assign save_wr = machine.machine.backup_write;
    assign save_addr = machine.machine.backup_addr;
    assign save_data = machine.machine.wdata;
    emu machine (
        .CLK_50M(clk), .RESET(reset), .HPS_BUS(bus),
        .DDRAM_ADDR(dd_addr), .DDRAM_RD(dd_rd), .DDRAM_WE(dd_wr),
        .DDRAM_DIN(dd_write), .DDRAM_BE(dd_be),
        .DDRAM_DOUT(dd_read), .DDRAM_DOUT_READY(dd_valid), .DDRAM_BUSY(dd_busy),
        .CE_PIXEL(pixel_ce), .VGA_DE(de), .VGA_R(red), .VGA_G(green), .VGA_B(blue),
        .AUDIO_L(audio_l), .AUDIO_R(audio_r)
    );
endmodule

module pll (input wire refclk, input wire rst, output wire outclk_0, output wire locked);
    assign outclk_0 = refclk;
    assign locked = !rst;
endmodule

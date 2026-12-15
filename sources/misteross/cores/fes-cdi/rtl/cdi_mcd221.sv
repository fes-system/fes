// SPDX-License-Identifier: GPL-3.0-or-later
// The MCD221 CD interface and audio processor (CIAP) as far as it is
// written: its place on the bus and its identification register. Motorola's
// technical summary gives a table of register names and addresses and no
// bits; Philips' CDI 470 service manual gives the identification register's
// value. See ../README.md.
//
//   h25C4  identification register: hCD02, which the manual's CIAP test
//          shows for "CIAP 1.5", the version it lists for the board. The
//          summary's table does not have this register; the CDI 490's ROM
//          reads it there and goes on only for hCD02.
//
// Not written: everything else. The buffers and every other register take
// a write and drop it, and read zero. No interrupt is raised, no DMA is
// requested, no sector is received and no sound is made.
//
// CHOICE: the chip has address pins A13-A1, so its registers repeat every
// 16 KB through the block the board gives it.
module cdi_mcd221 (
    input  logic        clk,
    input  logic        cs,
    input  logic        we,
    input  logic [13:1] addr,
    output logic        ack,
    output logic [15:0] rdata
);
    always_ff @(posedge clk) begin
        ack <= cs && !ack;
        rdata <= !we && addr == 13'(14'h25c4 >> 1) ? 16'hcd02 : 16'h0000;
    end
endmodule

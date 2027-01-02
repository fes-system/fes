// SPDX-License-Identifier: GPL-3.0-or-later
// FES 68EC020: the processor with its pins. README.md says how to use it.
module m68020 #(
    parameter bit COPROCESSOR = 1'b0     // instructions for an FPU on the bus; without it they are line F
) (
    input  logic        clk,
    input  logic        rst,            // synchronous power-on reset
    input  logic        clk_en_p, clk_en_n,

    output logic [31:0] addr,           // a 68EC020 has the lower 24 lines
    output logic [2:0]  fc,
    output logic [1:0]  siz,            // 01 byte, 10 word, 11 three bytes, 00 long word
    output logic        as_n, ds_n,
    output logic        rw,             // 1 = read
    output logic        rmc_n,
    input  logic [31:0] data_in,
    output logic [31:0] data_out,
    output logic        data_oe,
    input  logic [1:0]  dsack_n,        // {DSACK1, DSACK0}: 00 32 bits, 01 16 bits, 10 8 bits
    input  logic        berr_n, avec_n,
    input  logic [2:0]  ipl_n,
    input  logic        br_n,
    output logic        bg_n,
    output logic        bus_oe,         // low while another master has the bus
    input  logic        cdis_n,         // low disables the cache
    input  logic        reset_in_n, halt_in_n,
    output logic        reset_out,      // the RESET instruction, active high
    output logic        halt_out        // double bus fault
);
    m680x0 #(.COPROCESSOR(COPROCESSOR)) cpu (.clk, .rst, .clk_en_p, .clk_en_n, .addr, .fc, .siz, .as_n, .ds_n, .rw, .rmc_n, .data_in, .data_out, .data_oe,
        .dsack_n, .berr_n, .avec_n, .ipl_n, .br_n, .bg_n, .bus_oe, .cdis_n, .reset_in_n, .halt_in_n, .reset_out, .halt_out,
        .sterm_n(1'b1), .ciin_n(1'b1), .cback_n(1'b1), .cbreq_n(), .ciout_n());
endmodule

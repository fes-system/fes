// SPDX-License-Identifier: GPL-3.0-or-later
// FES 68030: the processor with its pins. README.md says how to use it.
module m68030 #(
    parameter bit COPROCESSOR = 1'b0     // instructions for an FPU on the bus; without it they are line F
) (
    input  logic        clk,
    input  logic        rst,            // synchronous power-on reset
    input  logic        clk_en_p, clk_en_n,

    output logic [31:0] addr,           // physical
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
    input  logic        sterm_n,        // ends a synchronous cycle; sampled by clk_en_p
    input  logic        ciin_n,         // low keeps the data out of the caches
    input  logic        cback_n,        // with STERM: one more long word can follow
    output logic        cbreq_n,        // asks for the rest of a cache line
    output logic        ciout_n,        // low: a transparent translation register or a page keeps this cycle out of every cache
    input  logic [2:0]  ipl_n,
    input  logic        br_n,
    output logic        bg_n,
    output logic        bus_oe,         // low while another master has the bus
    input  logic        cdis_n,         // low disables the caches
    input  logic        reset_in_n, halt_in_n,
    output logic        reset_out,      // the RESET instruction, active high
    output logic        halt_out        // double bus fault
);
    m680x0 #(.COPROCESSOR(COPROCESSOR), .M68030(1'b1), .MMU(1'b1)) cpu (.clk, .rst, .clk_en_p, .clk_en_n, .addr, .fc, .siz, .as_n, .ds_n, .rw, .rmc_n, .data_in, .data_out, .data_oe,
        .dsack_n, .berr_n, .avec_n, .ipl_n, .br_n, .bg_n, .bus_oe, .cdis_n, .reset_in_n, .halt_in_n, .reset_out, .halt_out,
        .sterm_n, .ciin_n, .cback_n, .cbreq_n, .ciout_n);
endmodule

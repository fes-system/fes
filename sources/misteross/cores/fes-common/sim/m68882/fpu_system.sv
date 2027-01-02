// SPDX-License-Identifier: GPL-3.0-or-later
// The FES 68030 with the 68882 on its bus, for the simulation. The bench sees the 68030's pins, without
// the cycles that the 68882 answers.
module fpu_system (
    input  logic        clk, rst, clk_en_p, clk_en_n,
    output logic [31:0] addr,
    output logic [2:0]  fc,
    output logic [1:0]  siz,
    output logic        as_n, ds_n, rw, rmc_n,
    input  logic [31:0] data_in,
    output logic [31:0] data_out,
    output logic        data_oe,
    input  logic [1:0]  dsack_n,
    input  logic        berr_n, avec_n, sterm_n, ciin_n, cback_n,
    output logic        cbreq_n, ciout_n,
    input  logic [2:0]  ipl_n,
    input  logic        br_n,
    output logic        bg_n, bus_oe,
    input  logic        cdis_n, reset_in_n, halt_in_n,
    output logic        reset_out, halt_out
);
    logic        cpu_as_n, cpu_ds_n, ready;
    logic [31:0] fpu_out;
    wire fpu = fc == 3'd7 && addr[19:13] == {4'h2, 3'd1};
    assign as_n = cpu_as_n || fpu;
    assign ds_n = cpu_ds_n || fpu;
    m68030 #(.COPROCESSOR(1'b1)) cpu (.clk, .rst, .clk_en_p, .clk_en_n, .addr, .fc, .siz, .as_n(cpu_as_n), .ds_n(cpu_ds_n), .rw, .rmc_n,
        .data_in(fpu ? fpu_out : data_in), .data_out, .data_oe, .dsack_n(fpu ? {2{!ready}} : dsack_n), .berr_n(berr_n || fpu), .avec_n,
        .sterm_n(sterm_n || fpu), .ciin_n, .cback_n, .cbreq_n, .ciout_n, .ipl_n, .br_n, .bg_n, .bus_oe, .cdis_n, .reset_in_n, .halt_in_n,
        .reset_out, .halt_out);
    m68882 coprocessor (.clk, .rst(rst || reset_out), .cs(fpu && !cpu_as_n && (rw || !cpu_ds_n)), .rw, .addr(addr[4:0]), .wdata(data_out), .rdata(fpu_out), .ready);
endmodule

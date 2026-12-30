// SPDX-License-Identifier: GPL-3.0-or-later
// fast68k_fpa for its test, with plain wires.
module fpa_top import fast68k_fpa_pkg::*; (
    input  logic clk, rst, start, input logic [2:0] op, input logic [1:0] prec, mode, isz, input logic keep, input logic [5:0] tag,
    input  logic [3:0] ak, bk, input logic signed [17:0] ae, be, input logic [63:0] am, bm,          // s z i n
    output logic ready, ready_div, done, output logic [3:0] rk, output logic signed [17:0] re, output logic [63:0] rm, output logic [5:0] exc, r_tag
);
    fnum_t a, b, r;
    assign a = '{s: ak[3], z: ak[2], i: ak[1], n: ak[0], e: ae, m: am};
    assign b = '{s: bk[3] ^ (op == 3'd6 && !bk[0]), z: bk[2], i: bk[1], n: bk[0], e: be, m: bm};     // CMP adds the negated source
    fast68k_fpa #(.TAG(6)) u(.clk, .rst, .start, .op(fop_t'(op)), .prec(prec == 2'd3 ? 2'd1 : prec), .mode, .wide(prec == 2'd3), .isz, .a, .b, .keep, .tag, .ready, .ready_div, .done, .r, .r_tag,
        .snan(exc[5]), .operr(exc[4]), .ovfl(exc[3]), .unfl(exc[2]), .dz(exc[1]), .inex(exc[0]));
    assign rk = {r.s, r.z, r.i, r.n}; assign re = r.e; assign rm = r.m;
endmodule

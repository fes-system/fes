// SPDX-License-Identifier: GPL-3.0-or-later
// A memory with a read and a write port. A read of the word that is being written gives the old or no value.
module fast68k_ram #(parameter int AW = 9, DW = 32) (input logic clk, input logic we, input logic [AW-1:0] wa, input logic [DW-1:0] wd,
    input logic [AW-1:0] ra, output logic [DW-1:0] q);
    (* ramstyle = "M20K, no_rw_check" *) logic [DW-1:0] mem [1 << AW];
    initial for (int i = 0; i < 1 << AW; i++) mem[i] = '0;
    always_ff @(posedge clk) begin
        if (we) mem[wa] <= wd;
        q <= mem[ra];
    end
endmodule
// The same for small ones, in the logic array.
module fast68k_lram #(parameter int AW = 6, DW = 20) (input logic clk, input logic we, input logic [AW-1:0] wa, input logic [DW-1:0] wd,
    input logic [AW-1:0] ra, output logic [DW-1:0] q);
    (* ramstyle = "MLAB, no_rw_check" *) logic [DW-1:0] mem [1 << AW];
    initial for (int i = 0; i < 1 << AW; i++) mem[i] = '0;
    always_ff @(posedge clk) begin
        if (we) mem[wa] <= wd;
        q <= mem[ra];
    end
endmodule

// SPDX-License-Identifier: GPL-3.0-or-later
// A queue of stream words, given out a byte at a time (the high byte first).
module cdi_fmv_wordq #(
    parameter int LOG2 = 4
) (
    input  logic            clk,
    input  logic            reset,
    input  logic            push,
    input  logic [15:0]     word,
    output logic [LOG2:0]   free,
    output logic            out_valid,
    input  logic            out_ready,
    output logic [7:0]      out_data
);
    logic [15:0] mem [2 ** LOG2];
    logic [LOG2:0] wp, rp;
    logic          lo;                       // the high byte of the word at rp has gone
    assign free = (LOG2 + 1)'(2 ** LOG2) - (wp - rp);
    assign out_valid = wp != rp;
    assign out_data = lo ? mem[rp[LOG2 - 1:0]][7:0] : mem[rp[LOG2 - 1:0]][15:8];
    always_ff @(posedge clk) begin
        if (push) begin mem[wp[LOG2 - 1:0]] <= word; wp <= wp + 1'b1; end
        if (out_valid && out_ready) begin lo <= !lo; if (lo) rp <= rp + 1'b1; end
        if (reset) begin wp <= '0; rp <= '0; lo <= 1'b0; end
    end
endmodule

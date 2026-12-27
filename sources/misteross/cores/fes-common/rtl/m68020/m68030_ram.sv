// SPDX-License-Identifier: GPL-3.0-or-later
// FES 68EC030: a small memory that is read without a clock, for the data cache.
//
// Quartus only puts such a memory into MLABs if a read just after a write to the same
// place may give anything. So the last word written is kept, and answers that read.
// It also needs the array outside any generate loop.
module m68030_ram #(parameter int WORDS = 64, WIDTH = 8) (
    input  logic                     clk,
    input  logic                     we,
    input  logic [$clog2(WORDS)-1:0] wa, ra,
    input  logic [WIDTH-1:0]         d,
    output logic [WIDTH-1:0]         q
);
    (* ramstyle = "MLAB, no_rw_check" *) logic [WIDTH-1:0] m [WORDS];
    logic                     last;
    logic [$clog2(WORDS)-1:0] last_wa;
    logic [WIDTH-1:0]         last_d;
    always_ff @(posedge clk) begin
        last <= we; last_wa <= wa; last_d <= d;
        if (we) m[wa] <= d;
    end
    assign q = last && last_wa == ra ? last_d : m[ra];
endmodule

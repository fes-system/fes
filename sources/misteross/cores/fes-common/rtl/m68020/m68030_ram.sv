// SPDX-License-Identifier: GPL-3.0-or-later
// FES 68EC030: a small memory that is read without a clock, for the data cache.
//
// Quartus only puts such a memory into MLABs if a read just after a write to the same
// place may give anything. So the last word written is kept, and answers that read.
module m68030_ram #(parameter int WORDS = 64, LANES = 4, WIDTH = 8) (
    input  logic                         clk,
    input  logic [LANES-1:0]             we,
    input  logic [$clog2(WORDS)-1:0]     wa, ra,
    input  logic [LANES*WIDTH-1:0]       d,
    output logic [LANES*WIDTH-1:0]       q
);
    logic [LANES-1:0]         last;
    logic [$clog2(WORDS)-1:0] last_wa;
    logic [LANES*WIDTH-1:0]   last_d;
    always_ff @(posedge clk) begin last <= we; last_wa <= wa; last_d <= d; end
    generate
        for (genvar i = 0; i < LANES; i++) begin : g_lane
            (* ramstyle = "MLAB, no_rw_check" *) logic [WIDTH-1:0] m [WORDS];
            always_ff @(posedge clk) if (we[i]) m[wa] <= d[WIDTH * i +: WIDTH];
            assign q[WIDTH * i +: WIDTH] = last[i] && last_wa == ra ? last_d[WIDTH * i +: WIDTH] : m[ra];
        end
    endgenerate
endmodule

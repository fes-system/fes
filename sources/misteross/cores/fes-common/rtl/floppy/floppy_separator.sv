// SPDX-License-Identifier: GPL-3.0-or-later
// The data separator of a floppy controller for MFM at 250 kbit/s: it turns the
// flux transitions of a drive into cells of nominally 2 us, one bit each. The length of
// its cell follows the disk by up to an eighth, so tracks that were written faster or
// slower, whole or in part, still read.
module floppy_separator #(
    parameter integer CLOCK_HZ = 50000000
) (
    input  logic clk, rst,
    input  logic pulse,                      // high for a while at a transition
    output logic cell_end,                   // one clock: cell_bit is the next cell
    output logic cell_bit
);
    // In sixteenths of a clock.
    localparam integer NOMINAL = CLOCK_HZ / 31250, LIMIT = NOMINAL / 8;
    localparam integer W = $clog2(2 * NOMINAL) + 1;
    logic signed [W-1:0] at, length;
    logic                pulse_q, seen;
    wire                 flux  = pulse && !pulse_q;
    wire signed [W-1:0]  moved = at + W'(16);
    wire                 ends  = moved >= length;
    wire signed [W-1:0]  place = ends ? moved - length : moved;
    wire signed [W-1:0]  late  = place - (length >>> 1);          // against the middle of the cell
    wire signed [W-1:0]  longer = length + (late >>> 5);

    always_ff @(posedge clk) begin
        pulse_q <= pulse;
        cell_end <= ends; cell_bit <= seen;
        if (rst) begin
            at <= '0; length <= W'(NOMINAL); seen <= 1'b0; cell_end <= 1'b0;
        end else begin
            at <= flux ? place - (late >>> 1) : place;
            seen <= flux || (seen && !ends);
            if (flux)
                length <= longer > W'(NOMINAL + LIMIT) ? W'(NOMINAL + LIMIT) :
                          longer < W'(NOMINAL - LIMIT) ? W'(NOMINAL - LIMIT) : longer;
        end
    end
endmodule

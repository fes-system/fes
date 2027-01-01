// SPDX-License-Identifier: GPL-3.0-or-later
// The clock enable of floppy_tracks from a faster machine clock: 28,376,320 a second.
module floppy_clock #(
    parameter integer CLOCK_HZ = 50000000
) (
    input  logic clk, rst,
    output logic ce
);
    localparam integer DRIVE_HZ = 28376320, W = $clog2(CLOCK_HZ);
    logic [W-1:0] part;
    // part + DRIVE_HZ >= CLOCK_HZ
    wire over = part >= W'(CLOCK_HZ - DRIVE_HZ);
    always_ff @(posedge clk)
        if (rst) {ce, part} <= '0;
        else begin
            ce <= over;
            part <= over ? part - W'(CLOCK_HZ - DRIVE_HZ) : part + W'(DRIVE_HZ);
        end
    initial if (CLOCK_HZ <= DRIVE_HZ) $fatal(1, "floppy_clock needs a clock faster than the drive's");
endmodule

// SPDX-License-Identifier: GPL-3.0-or-later
// A drive with an image of raw tracks and the reading half of a controller, at the
// clock of an Atari ST core.
module floppy_read_top (
    input  logic        clk, rst, turning, listening,
    input  logic [7:0]  track,
    input  logic        start, cancel,
    input  logic [1:0]  op,
    input  logic [7:0]  want_c, want_r,
    output logic        mem_req,
    output logic [20:0] mem_addr,
    input  logic        mem_ack,
    input  logic [15:0] mem_rdata,
    output logic        index, busy, done, byte_valid, not_found, crc_error, deleted,
    output logic [7:0]  byte_data, id_c, id_h, id_r, id_n
);
    localparam integer CLOCK_HZ = 52222222;
    logic ce, pulse, cell_end, cell_bit;
    floppy_clock #(.CLOCK_HZ(CLOCK_HZ)) clock (.*);
    floppy_tracks tracks (.*);
    floppy_separator #(.CLOCK_HZ(CLOCK_HZ)) separator (.*);
    floppy_reader reader (.*);
endmodule

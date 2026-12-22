// SPDX-License-Identifier: GPL-3.0-or-later
// Takes the constant part out of one audio channel, as the DC_blocker in
// upstream's audio_out.v does after its own offset-binary conversion. A core
// with AUDIO_S = 0 rests at the bottom of the signed range otherwise.
//
// `level` follows the input by 1/1024 of the difference about 48,000 times a
// second, a 7.5 Hz high-pass. While `hold` is high it is the input itself, so
// the level a core rests at in reset is gone before its first sample plays.
module fes_mister_dc_blocker #(
    parameter integer TICK_CLOCKS = 1042    // 50 MHz / 48 kHz
) (
    input  wire               clk,
    input  wire               hold,
    input  wire signed [15:0] din,
    output reg  signed [15:0] dout = 16'sd0
);
    localparam integer SHIFT = 10;
    reg signed [15 + SHIFT:0] level = {(16 + SHIFT){1'b0}};
    reg signed [16:0] rest = 17'sd0;
    reg [$clog2(TICK_CLOCKS) - 1:0] count = 0;
    wire tick = count == TICK_CLOCKS - 1;
    wire signed [15:0] whole = level[15 + SHIFT:SHIFT];
    always @(posedge clk) begin
        count <= tick ? 0 : count + 1'b1;
        rest <= din - whole;
        if (hold) level <= {din, {SHIFT{1'b0}}};
        else if (tick) level <= level + rest;
        // The difference of two samples can need 17 bits.
        if (hold) dout <= 16'sd0;
        else if (rest[16] != rest[15]) dout <= rest[16] ? -16'sd32768 : 16'sd32767;
        else dout <= rest[15:0];
    end
endmodule

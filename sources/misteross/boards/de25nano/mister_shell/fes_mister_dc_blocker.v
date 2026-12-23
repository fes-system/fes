// SPDX-License-Identifier: GPL-3.0-or-later
// Takes the constant part out of one audio channel, as the DC_blocker in
// upstream's audio_out.v does after its own offset-binary conversion. A core
// with AUDIO_S = 0 rests at the bottom of the signed range otherwise.
//
// `level` follows the input by 1/1024 of the difference about 48,000 times a
// second, a 7.5 Hz high-pass. While `hold` is high it is the input itself, so
// the level a core rests at in reset is gone before its first sample plays.
// A core may move to its running level some time after reset, when its game
// starts, and that step would be heard as a pop. So `level` stays the input
// until 160 us after the input first moves, which takes in the step as the
// low-pass filter before this one smooths it. A core may start with a waveform
// instead, so the filter then runs unheard, to find its centre, until 84 ms
// (four time constants) after that move.
module fes_mister_dc_blocker #(
    parameter integer TICK_CLOCKS = 1042,   // 50 MHz / 48 kHz
    parameter integer SETTLE_BITS = 22      // 2^22 clocks of 50 MHz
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
    reg [SETTLE_BITS:0] settle = 0;
    wire follow = hold || settle[SETTLE_BITS:13] == 0;
    wire mute = hold || !settle[SETTLE_BITS];
    always @(posedge clk) begin
        count <= tick ? 0 : count + 1'b1;
        rest <= din - whole;
        // It counts from the first move, and stays full until the next reset.
        if (hold) settle <= 0;
        else if (mute && (settle != 0 || din != whole)) settle <= settle + 1'b1;
        if (follow) level <= {din, {SHIFT{1'b0}}};
        else if (tick) level <= level + rest;
        // The difference of two samples can need 17 bits.
        if (mute) dout <= 16'sd0;
        else if (rest[16] != rest[15]) dout <= rest[16] ? -16'sd32768 : 16'sd32767;
        else dout <= rest[15:0];
    end
endmodule

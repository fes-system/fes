// SPDX-License-Identifier: GPL-3.0-or-later
// The shell's sound path for sim.py --audio: low-pass filter, then DC blocker.
module audio_bench (
    input  wire               clk, hold,
    input  wire signed [15:0] din,
    output wire signed [15:0] filtered, dout
);
    fes_mister_audio_lowpass lowpass (.clk(clk), .din(din), .dout(filtered));
    fes_mister_dc_blocker blocker (.clk(clk), .hold(hold), .din(filtered), .dout(dout));
endmodule

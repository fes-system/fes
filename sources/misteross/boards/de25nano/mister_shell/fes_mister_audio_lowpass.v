// SPDX-License-Identifier: GPL-3.0-or-later
// Low-pass filter for one audio channel, in the place of the IIR_filter that
// upstream's audio_out.v puts first. A core may switch its output much faster
// than 48 kHz: Pac-Man plays its three voices in turn. Sampled as it is, that
// is too loud and folds noise into the audible range.
//
// Two steps: the mean of 2^AVERAGE_BITS inputs, then a third-order Butterworth
// filter at that lower rate (781 kHz): a single pole (5/32), then a
// two-integrator loop with Q = 1 and 11/64 for both integrators. The response
// is within 2.5 dB of upstream's default filter up to 100 kHz: -0.2 dB at
// 10 kHz, -2.4 dB at 20 kHz, -20 dB at 48 kHz, -38 dB at 96 kHz.
module fes_mister_audio_lowpass #(
    parameter integer AVERAGE_BITS = 6      // 50 MHz / 64
) (
    input  wire               clk,
    input  wire signed [15:0] din,
    output reg  signed [15:0] dout = 16'sd0
);
    localparam integer FRACTION = 12;
    // The filter overshoots a full-scale step by 6%, and `high` spans twice the
    // input's range: two more bits hold both.
    localparam integer WIDTH = 16 + 2 + FRACTION;
    reg [AVERAGE_BITS - 1:0] phase = 0;
    reg signed [15 + AVERAGE_BITS:0] sum = 0;
    reg signed [WIDTH - 1:0] mean = 0, slope = 0, pole = 0, high = 0, band = 0, low = 0;
    wire signed [15 + AVERAGE_BITS:0] din_wide = {{AVERAGE_BITS{din[15]}}, din};

    function signed [WIDTH - 1:0] times_11_64(input signed [WIDTH - 1:0] value);
        reg signed [WIDTH + 3:0] wide;
        begin
            wide = {{4{value[WIDTH - 1]}}, value};
            wide = (wide <<< 3) + (wide <<< 1) + wide;
            times_11_64 = {{2{wide[WIDTH + 3]}}, wide[WIDTH + 3:6]};
        end
    endfunction
    function signed [WIDTH - 1:0] times_5_32(input signed [WIDTH - 1:0] value);
        reg signed [WIDTH + 2:0] wide;
        begin
            wide = {{3{value[WIDTH - 1]}}, value};
            wide = (wide <<< 2) + wide;
            times_5_32 = {{2{wide[WIDTH + 2]}}, wide[WIDTH + 2:5]};
        end
    endfunction

    // To the nearest sample, so a constant input comes out as itself.
    wire signed [WIDTH - 1:0] rounded = low + (1 <<< (FRACTION - 1));
    wire signed [WIDTH - 1 - FRACTION:0] whole = rounded[WIDTH - 1:FRACTION];
    always @(posedge clk) begin
        phase <= phase + 1'b1;
        sum <= phase == 0 ? din_wide : sum + din_wide;
        // One adder a clock; the steps use the last mean.
        case (phase)
            0: mean <= {{2{sum[15 + AVERAGE_BITS]}}, sum, {(FRACTION - AVERAGE_BITS){1'b0}}};
            1: slope <= mean - pole;
            2: pole <= pole + times_5_32(slope);
            3: low <= low + times_11_64(band);
            4: high <= pole - low;
            5: high <= high - band;
            6: band <= band + times_11_64(high);
            7: dout <= whole > 32767 ? 16'sd32767 : whole < -32768 ? -16'sd32768 : whole[15:0];
            default: ;
        endcase
    end
endmodule

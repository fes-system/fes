// SPDX-License-Identifier: GPL-2.0-or-later
module fes_dreamcast_audio (
    input wire CLOCK0_50, ninit_done,
    input wire clk, pcm_reset, pcm_valid,
    input wire signed [15:0] pcm_left, pcm_right,
    output wire HDMI_MCLK, HDMI_SCLK, HDMI_LRCLK, HDMI_I2S,
    output wire monitor_tick,
    output wire [31:0] monitor_pcm,
    output wire rate_underflow, rate_overflow
);
    wire locked, source_take, rate_ready;
    wire signed [15:0] left_sample, right_sample;
    // Keep these as physical recovery/CDC boundaries, not logic that the
    // fitter can move through downstream gates or duplicate into their fanout.
    (* preserve_for_debug, preserve, dont_merge, dont_replicate, async_reg = "true",
       altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)
    reg [1:0] lock_source = 0;
    av_pll audio_clock (
        .refclk(CLOCK0_50), .rst(ninit_done), .outclk_0(HDMI_MCLK), .locked(locked)
    );
    // Lock loss asserts the source reset even between source edges. Only
    // release it after two edges in this clock domain.
    always @(posedge clk or negedge locked) begin
        if (!locked) lock_source <= 0;
        else lock_source <= {lock_source[0], 1'b1};
    end
    wire rate_reset = pcm_reset || !lock_source[1];
    // Cross a single registered source, not a combination of reset, lock and
    // epoch state. Keep mute asserted until this epoch has published PCM.
    (* preserve_for_debug, preserve, dont_merge, dont_replicate *) reg source_hold = 1;
    always @(posedge clk) begin
        if (rate_reset) source_hold <= 1;
        else if (source_take && rate_ready) source_hold <= 0;
    end
    // The Terasic M58/C236 PLL and 256 MCLK cycles per frame yield
    // nominal 48 kHz. 416304/453125 is the exact 44.1 kHz-to-output ratio.
    fes_dreamcast_audio_rate rate (
        .clk(clk), .reset(rate_reset), .in_valid(pcm_valid),
        .source_take(source_take), .in_l(pcm_left), .in_r(pcm_right),
        .out_l(left_sample), .out_r(right_sample), .ready(rate_ready),
        .underflow(rate_underflow), .overflow(rate_overflow)
    );

    // Hold both channels together until the request/acknowledge round trip.
    // The producer and audio PLL domains never independently sample PCM bits.
    (* preserve_for_debug, preserve, dont_merge, dont_replicate *) reg request = 0;
    (* preserve_for_debug, preserve, dont_merge, dont_replicate, async_reg = "true",
       altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)
    reg request_meta = 0, request_sync = 0;
    (* preserve_for_debug, preserve, dont_merge, dont_replicate *) reg acknowledge = 0;
    (* preserve_for_debug, preserve, dont_merge, dont_replicate *) reg [31:0] held_sample = 0;
    // This is the exact existing capture enable, not a second CDC.
    assign source_take = request_sync != acknowledge;
    // The same fabric-clock transfer that supplies the HDMI holding register.
    // PCM2 stores the left sample in the low halfword.
    assign monitor_tick = source_take;
    assign monitor_pcm = {right_sample, left_sample};
    always @(posedge clk) begin
        request_meta <= request;
        request_sync <= request_meta;
        if (source_take) begin
            held_sample <= {left_sample, right_sample};
            acknowledge <= request_sync;
        end
    end
    (* preserve_for_debug, preserve, dont_merge, dont_replicate, async_reg = "true",
       altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)
    reg ack_meta = 0, ack_sync = 0;
    (* preserve_for_debug, preserve, dont_merge, dont_replicate, async_reg = "true",
       altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)
    reg hold_meta = 1, hold_sync = 1;
    (* preserve_for_debug, preserve, dont_merge, dont_replicate, async_reg = "true",
       altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)
    reg lock_meta = 0, lock_sync = 0;
    (* preserve_for_debug, preserve, dont_merge, dont_replicate *) reg [31:0] pcm = 0;
    reg pcm_current = 0;
    always @(posedge HDMI_MCLK or negedge locked) begin
        if (!locked) begin lock_meta <= 0; lock_sync <= 0; end
        else begin lock_meta <= 1; lock_sync <= lock_meta; end
    end
    wire tick;
    always @(posedge HDMI_MCLK) begin
        ack_meta <= acknowledge; ack_sync <= ack_meta;
        hold_meta <= source_hold; hold_sync <= hold_meta;
        // Hold and ack synchronize independently. Even if unmute arrives
        // first, wait until the corresponding acknowledged payload is local.
        pcm_current <= ack_sync == request;
        if (ack_sync == request) begin
            pcm <= held_sample;
            // One round trip per output frame. Transfer state survives lock
            // loss so restart cannot confuse an old acknowledgment for new PCM.
            if (tick) request <= ~request;
        end
    end
    wire serial_data, serial_word_select;
    // Both receiver data signals launch on a physical falling MCLK edge.
    // Local lock release remains timed to those flops' asynchronous clears.
    (* preserve_for_debug, preserve, dont_merge, dont_replicate *)
    reg pin_i2s = 0, pin_lrclk = 0;
    always @(negedge HDMI_MCLK or negedge lock_sync) begin
        if (!lock_sync) begin
            pin_i2s <= 0;
            pin_lrclk <= 0;
        end else begin
            pin_i2s <= serial_data;
            pin_lrclk <= serial_word_select;
        end
    end
    assign HDMI_I2S = pin_i2s;
    assign HDMI_LRCLK = pin_lrclk;
    fes_audio_i2s serializer (
        .clk(HDMI_MCLK), .reset(!lock_sync), .mute(hold_sync || !pcm_current),
        .left_sample(pcm[31:16]), .right_sample(pcm[15:0]),
        .sample_tick(tick), .sclk(HDMI_SCLK), .lrclk(serial_word_select), .sdata(serial_data)
    );
endmodule

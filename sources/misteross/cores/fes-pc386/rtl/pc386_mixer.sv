// SPDX-License-Identifier: MIT
// pc386 stereo mixer (docs/pc386-machine-design.md, "Mixer"): scales OPL2,
// stereo DSP and PC speaker by the CT1745 mixer gains, integrates L/R sums at
// system-clock resolution over every 48 kHz output period, divides by the period
// length in clocks, applies L/R master volume and one-pole 30 Hz DC blockers,
// and saturates to signed 16-bit L/R samples plus mono downmix.
//
// At default full gains (31 for 5-bit volumes, 3 for speaker), channel gains
// match the original mono mixer bit-for-bit (-6 dBFS OPL2/DSP, -12 dBFS
// square speaker).
module pc386_mixer (
    input wire clk, reset,
    input wire request,
    input wire signed [15:0] opl2, dsp_left, dsp_right,
    input wire speaker,
    input wire [4:0] mix_master_l, mix_master_r,
    input wire [4:0] mix_voice_l, mix_voice_r,
    input wire [4:0] mix_fm_l, mix_fm_r,
    input wire [1:0] mix_spk_vol,
    output reg sample_valid,
    output wire signed [15:0] sample,
    output wire signed [15:0] sample_left, sample_right
);
    function automatic signed [15:0] scale16(input signed [15:0] x, input [4:0] vol);
        reg signed [6:0] factor;
        reg signed [22:0] prod;
        begin
            factor = vol == 5'd31 ? 7'sd32 : $signed({2'b00, vol});
            prod = $signed(x) * factor;
            scale16 = 16'(prod >>> 5);
        end
    endfunction

    wire signed [16:0] spk_level = !speaker ? 17'sd0 :
                                   mix_spk_vol == 2'd3 ? 17'sd16384 :
                                   mix_spk_vol == 2'd2 ? 17'sd8192 :
                                   mix_spk_vol == 2'd1 ? 17'sd4096 : 17'sd0;

    // Shared 48 kHz period counter and 32-step divider timing across L and R.
    reg [11:0] clocks, divisor;
    reg [5:0] step;
    reg dividing;
    always @(posedge clk) begin
        sample_valid <= 0;
        if (reset) begin
            clocks <= 0; divisor <= 1; step <= 0; dividing <= 0;
        end else begin
            if (request) begin
                clocks <= 1;
                dividing <= 1;
                step <= 0;
                divisor <= clocks == 0 ? 12'd1 : clocks;
            end else if (clocks != 12'hfff) begin
                clocks <= clocks + 1'b1;
            end
            if (dividing && !request) begin
                step <= step + 1'b1;
                if (step == 6'd31) dividing <= 0;
            end
            if (!dividing && step == 6'd32) begin
                step <= 0;
                sample_valid <= 1;
            end
        end
    end

    reg signed [15:0] ch_sample [0:1];
    genvar ch;
    generate for (ch = 0; ch < 2; ch = ch + 1) begin : lane
        wire [4:0] fm_vol = ch == 0 ? mix_fm_l : mix_fm_r;
        wire [4:0] voc_vol = ch == 0 ? mix_voice_l : mix_voice_r;
        wire [4:0] mst_vol = ch == 0 ? mix_master_l : mix_master_r;
        wire signed [15:0] dsp_ch = ch == 0 ? dsp_left : dsp_right;
        wire signed [16:0] level = 17'(scale16(opl2, fm_vol) >>> 1) +
                                   17'(scale16(dsp_ch, voc_vol) >>> 1) + spk_level;

        reg signed [31:0] area;
        reg negative;
        reg [31:0] dividend, quotient;
        reg [12:0] remainder;
        wire [12:0] trial = {remainder[11:0], dividend[31]};
        wire take = trial >= {1'b0, divisor};

        reg signed [27:0] dc;
        wire signed [27:0] mean_raw = negative ? -(28'(quotient)) : 28'(quotient);
        wire signed [6:0] mst_factor = mst_vol == 5'd31 ? 7'sd32 : $signed({2'b00, mst_vol});
        wire signed [24:0] mean_scaled = $signed(mean_raw[17:0]) * mst_factor;
        wire signed [27:0] mean = 28'(mean_scaled >>> 5);
        wire signed [27:0] error = (mean <<< 8) - dc;
        wire signed [19:0] high_pass = 20'(error >>> 8);

        always @(posedge clk) begin
            if (reset) begin
                area <= 0; negative <= 0; dividend <= 0; quotient <= 0;
                remainder <= 0; dc <= 0; ch_sample[ch] <= 0;
            end else begin
                if (request) begin
                    area <= 32'(level);
                    negative <= area < 0;
                    dividend <= area < 0 ? -area : area;
                    remainder <= 0;
                    quotient <= 0;
                end else begin
                    area <= area + 32'(level);
                end
                if (dividing && !request) begin
                    remainder <= take ? trial - {1'b0, divisor} : trial;
                    quotient <= {quotient[30:0], take};
                    dividend <= {dividend[30:0], 1'b0};
                end
                if (!dividing && step == 6'd32) begin
                    dc <= dc + 28'(error >>> 8);
                    ch_sample[ch] <= high_pass > 20'sd32767 ? 16'sd32767 :
                                     high_pass < -20'sd32768 ? -16'sd32768 : 16'(high_pass);
                end
            end
        end
    end endgenerate

    assign sample_left = ch_sample[0];
    assign sample_right = ch_sample[1];
    assign sample = 16'(($signed({sample_left[15], sample_left}) + $signed({sample_right[15], sample_right})) >>> 1);
endmodule

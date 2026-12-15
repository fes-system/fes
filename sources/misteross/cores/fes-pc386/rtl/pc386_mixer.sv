// SPDX-License-Identifier: MIT
// pc386 stereo mixer (docs/pc386-machine-design.md, "Mixer"): scales OPL2,
// stereo DSP and PC speaker by the CT1745 mixer gains using one time-shared
// multiplier, integrates L/R sums over every 48 kHz period, divides L then R
// sequentially through one 32-step shift-subtract divider with 30 Hz DC
// blockers, and saturates to signed 16-bit L/R samples plus mono downmix.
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
    output reg signed [15:0] sample_left, sample_right
);
    // Single 18x7 signed multiplier shared between background 4-phase source
    // scaling (fm_l, fm_r, voc_l, voc_r) and L/R master scaling on div_finish.
    reg [1:0] scale_phase;
    reg signed [15:0] fm_l, fm_r, voc_l, voc_r;

    reg signed [31:0] area_l, area_r, area_r_snap;
    reg [11:0] clocks, divisor;
    reg dividing, div_ch, negative;
    reg [5:0] step;
    reg [31:0] dividend, quotient;
    reg [12:0] remainder;
    reg signed [27:0] dc0, dc1;

    wire div_finish = !dividing && step == 6'd32;
    wire [12:0] trial = {remainder[11:0], dividend[31]};
    wire take = trial >= {1'b0, divisor};

    wire signed [17:0] mean_raw = negative ? -(18'(quotient[17:0])) : 18'(quotient[17:0]);
    wire signed [17:0] mul_x = div_finish ? mean_raw :
        (scale_phase[1] ? (scale_phase[0] ? {{2{dsp_right[15]}}, dsp_right} : {{2{dsp_left[15]}}, dsp_left}) :
                          {{2{opl2[15]}}, opl2});
    wire [4:0] mul_vol = div_finish ? (div_ch ? mix_master_r : mix_master_l) :
        (scale_phase == 2'd0 ? mix_fm_l :
         scale_phase == 2'd1 ? mix_fm_r :
         scale_phase == 2'd2 ? mix_voice_l : mix_voice_r);
    wire signed [6:0] mul_factor = mul_vol == 5'd31 ? 7'sd32 : $signed({2'b00, mul_vol});
    wire signed [24:0] mul_prod = $signed(mul_x) * mul_factor;
    wire signed [15:0] src_scaled = 16'(mul_prod >>> 5);

    wire signed [27:0] mean = 28'(mul_prod >>> 5);
    wire signed [27:0] error = (mean <<< 8) - (div_ch ? dc1 : dc0);
    wire signed [19:0] high_pass = 20'(error >>> 8);
    wire signed [15:0] hp_clamped = high_pass > 20'sd32767 ? 16'sd32767 :
                                    high_pass < -20'sd32768 ? -16'sd32768 : 16'(high_pass);

    wire signed [16:0] spk_level = !speaker ? 17'sd0 :
                                   mix_spk_vol == 2'd3 ? 17'sd16384 :
                                   mix_spk_vol == 2'd2 ? 17'sd8192 :
                                   mix_spk_vol == 2'd1 ? 17'sd4096 : 17'sd0;
    wire signed [16:0] level_l = 17'(fm_l >>> 1) + 17'(voc_l >>> 1) + spk_level;
    wire signed [16:0] level_r = 17'(fm_r >>> 1) + 17'(voc_r >>> 1) + spk_level;

    always @(posedge clk) begin
        sample_valid <= 0;
        if (reset) begin
            scale_phase <= 0;
            fm_l <= 0; fm_r <= 0; voc_l <= 0; voc_r <= 0;
            area_l <= 0; area_r <= 0; area_r_snap <= 0;
            clocks <= 0; divisor <= 1;
            dividing <= 0; div_ch <= 0; negative <= 0; step <= 0;
            dividend <= 0; quotient <= 0; remainder <= 0;
            dc0 <= 0; dc1 <= 0;
            sample_left <= 0; sample_right <= 0;
        end else begin
            if (!div_finish) begin
                case (scale_phase)
                    2'd0: fm_l <= src_scaled;
                    2'd1: fm_r <= src_scaled;
                    2'd2: voc_l <= src_scaled;
                    2'd3: voc_r <= src_scaled;
                endcase
                scale_phase <= scale_phase + 2'd1;
            end

            if (request) begin
                area_r_snap <= area_r;
                area_l <= 32'(level_l);
                area_r <= 32'(level_r);
                clocks <= 1;
                divisor <= clocks == 0 ? 12'd1 : clocks;
                dividing <= 1;
                div_ch <= 0;
                step <= 0;
                negative <= area_l < 0;
                dividend <= area_l < 0 ? -area_l : area_l;
                remainder <= 0;
                quotient <= 0;
            end else begin
                area_l <= area_l + 32'(level_l);
                area_r <= area_r + 32'(level_r);
                if (clocks != 12'hfff) clocks <= clocks + 1'b1;

                if (dividing) begin
                    remainder <= take ? trial - {1'b0, divisor} : trial;
                    quotient <= {quotient[30:0], take};
                    dividend <= {dividend[30:0], 1'b0};
                    step <= step + 1'b1;
                    if (step == 6'd31) dividing <= 0;
                end else if (div_finish) begin
                    if (!div_ch) begin
                        dc0 <= dc0 + 28'(error >>> 8);
                        sample_left <= hp_clamped;
                        div_ch <= 1;
                        dividing <= 1;
                        step <= 0;
                        negative <= area_r_snap < 0;
                        dividend <= area_r_snap < 0 ? -area_r_snap : area_r_snap;
                        remainder <= 0;
                        quotient <= 0;
                    end else begin
                        dc1 <= dc1 + 28'(error >>> 8);
                        sample_right <= hp_clamped;
                        step <= 0;
                        sample_valid <= 1;
                    end
                end
            end
        end
    end

    assign sample = 16'(($signed({sample_left[15], sample_left}) + $signed({sample_right[15], sample_right})) >>> 1);
    wire unused = ^{mul_prod[4:0], quotient[31:18]};
endmodule

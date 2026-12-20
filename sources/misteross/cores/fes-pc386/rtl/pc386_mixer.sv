// SPDX-License-Identifier: MIT
// pc386 stereo mixer (docs/pc386-machine-design.md, "Mixer"): scales OPL2,
// stereo DSP and PC speaker by the CT1745 gains via one time-shared zero-DSP
// 4-bit shift-add attenuator (bit-exact unity at default 31/F8h), integrates
// L/R sums over each 48 kHz period, divides L then R sequentially through one
// 29-bit shift-subtract divider with 30 Hz DC blockers, and saturates to
// signed 16-bit L/R samples plus mono downmix.
module pc386_mixer (
    input wire clk, reset,
    input wire request,
    input wire signed [15:0] opl2_left, opl2_right, dsp_left, dsp_right,
    input wire signed [15:0] cdda_left, cdda_right,
    input wire signed [15:0] midi_left, midi_right,
    input wire speaker,
    input wire [4:0] mix_master_l, mix_master_r,
    input wire [4:0] mix_voice_l, mix_voice_r,
    input wire [4:0] mix_fm_l, mix_fm_r,
    input wire [4:0] mix_cd_l, mix_cd_r,
    input wire [1:0] mix_spk_vol,
    output reg sample_valid,
    output wire signed [15:0] sample,
    output reg signed [15:0] sample_left, sample_right
);
    function automatic signed [17:0] atten18(input signed [17:0] x, input [3:0] v);
        reg signed [18:0] acc;
        begin
            if (v == 4'hf) atten18 = x;
            else begin
                acc = (v[3] ? 19'(x >>> 1) : 19'sd0) +
                      (v[2] ? 19'(x >>> 2) : 19'sd0) +
                      (v[1] ? 19'(x >>> 3) : 19'sd0) +
                      (v[0] ? 19'(x >>> 4) : 19'sd0);
                atten18 = 18'(acc);
            end
        end
    endfunction

    reg [2:0] scale_phase;
    reg signed [15:0] fm_l, fm_r, voc_l, voc_r, cd_l, cd_r;

    // 30-bit accumulators hold up to 4095 clocks across 5 max-amplitude sources without overflow.
    reg signed [29:0] area_l, area_r, area_r_snap;
    reg [11:0] clocks, divisor;
    reg dividing, div_ch, negative;
    reg [4:0] step;
    reg [29:0] dividend, quotient;
    reg [12:0] remainder;
    reg signed [27:0] dc0, dc1;

    wire div_finish = !dividing && step == 5'd30;
    wire [12:0] trial = {remainder[11:0], dividend[29]};
    wire take = trial >= {1'b0, divisor};

    wire signed [17:0] mean_raw = negative ? -(18'(quotient[17:0])) : 18'(quotient[17:0]);
    wire signed [17:0] att_x = div_finish ? mean_raw :
        (scale_phase == 3'd1 ? {{2{opl2_right[15]}}, opl2_right} :
         scale_phase == 3'd2 ? {{2{dsp_left[15]}}, dsp_left} :
         scale_phase == 3'd3 ? {{2{dsp_right[15]}}, dsp_right} :
         scale_phase == 3'd4 ? {{2{cdda_left[15]}}, cdda_left} :
         scale_phase == 3'd5 ? {{2{cdda_right[15]}}, cdda_right} :
                               {{2{opl2_left[15]}}, opl2_left});
    wire [3:0] att_v = div_finish ? (div_ch ? mix_master_r[4:1] : mix_master_l[4:1]) :
        (scale_phase == 3'd0 ? mix_fm_l[4:1] :
         scale_phase == 3'd1 ? mix_fm_r[4:1] :
         scale_phase == 3'd2 ? mix_voice_l[4:1] :
         scale_phase == 3'd3 ? mix_voice_r[4:1] :
         scale_phase == 3'd4 ? mix_cd_l[4:1] : mix_cd_r[4:1]);
    wire signed [17:0] att_out = atten18(att_x, att_v);

    wire signed [27:0] mean = 28'(att_out);
    wire signed [27:0] error = (mean <<< 8) - (div_ch ? dc1 : dc0);
    wire signed [19:0] high_pass = 20'(error >>> 8);
    wire signed [15:0] hp_clamped = high_pass > 20'sd32767 ? 16'sd32767 :
                                    high_pass < -20'sd32768 ? -16'sd32768 : 16'(high_pass);

    wire signed [17:0] spk_level = !speaker ? 18'sd0 :
                                   mix_spk_vol == 2'd3 ? 18'sd16384 :
                                   mix_spk_vol == 2'd2 ? 18'sd8192 :
                                   mix_spk_vol == 2'd1 ? 18'sd4096 : 18'sd0;
    wire signed [17:0] level_l = 18'(fm_l >>> 1) + 18'(voc_l >>> 1) + 18'(cd_l >>> 1) + 18'(midi_left >>> 1) + spk_level;
    wire signed [17:0] level_r = 18'(fm_r >>> 1) + 18'(voc_r >>> 1) + 18'(cd_r >>> 1) + 18'(midi_right >>> 1) + spk_level;

    always @(posedge clk) begin
        sample_valid <= 0;
        if (reset) begin
            scale_phase <= 0;
            fm_l <= 0; fm_r <= 0; voc_l <= 0; voc_r <= 0; cd_l <= 0; cd_r <= 0;
            area_l <= 0; area_r <= 0; area_r_snap <= 0;
            clocks <= 0; divisor <= 1;
            dividing <= 0; div_ch <= 0; negative <= 0; step <= 0;
            dividend <= 0; quotient <= 0; remainder <= 0;
            dc0 <= 0; dc1 <= 0;
            sample_left <= 0; sample_right <= 0;
        end else begin
            if (!div_finish) begin
                case (scale_phase)
                    3'd0: fm_l  <= att_out[15:0];
                    3'd1: fm_r  <= att_out[15:0];
                    3'd2: voc_l <= att_out[15:0];
                    3'd3: voc_r <= att_out[15:0];
                    3'd4: cd_l  <= att_out[15:0];
                    3'd5: cd_r  <= att_out[15:0];
                    default: ;
                endcase
                scale_phase <= (scale_phase == 3'd5) ? 3'd0 : (scale_phase + 3'd1);
            end

            if (request) begin
                area_r_snap <= area_r;
                area_l <= 30'(level_l);
                area_r <= 30'(level_r);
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
                area_l <= area_l + 30'(level_l);
                area_r <= area_r + 30'(level_r);
                if (clocks != 12'hfff) clocks <= clocks + 1'b1;

                if (dividing) begin
                    remainder <= take ? trial - {1'b0, divisor} : trial;
                    quotient <= {quotient[28:0], take};
                    dividend <= {dividend[28:0], 1'b0};
                    step <= step + 1'b1;
                    if (step == 5'd29) dividing <= 0;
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
    wire unused = ^{mix_master_l[0], mix_master_r[0], mix_voice_l[0], mix_voice_r[0], mix_fm_l[0], mix_fm_r[0], mix_cd_l[0], mix_cd_r[0], quotient[28:18]};
endmodule

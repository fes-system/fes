// SPDX-License-Identifier: GPL-2.0-or-later
// HuC6280 six-voice PSG. Tick is a 3.579545 MHz enable. Writes use clk.
module pce_psg (
    input  logic clk, reset, tick, wr,
    input  logic [3:0] addr,
    input  logic [7:0] wdata,
    output logic signed [15:0] left, right
);
    logic [2:0] selected;
    logic [7:0] master, lfo_scale;
    logic [1:0] depth;
    logic hold_lfo;
    logic [7:0] lfo_div;
    logic [4:0] sample [0:5];
    logic signed [15:0] mix_l [0:5], mix_r [0:5];

    // Nominal 1.5 dB steps. Maximum six-channel peak = 6 * 16 * 320.
    function automatic signed [9:0] gain(input logic [6:0] loss);
        case (loss)
            0: gain = 10'sd320;
            1: gain = 10'sd269;
            2: gain = 10'sd227;
            3: gain = 10'sd191;
            4: gain = 10'sd160;
            5: gain = 10'sd135;
            6: gain = 10'sd114;
            7: gain = 10'sd96;
            8: gain = 10'sd80;
            9: gain = 10'sd68;
            10: gain = 10'sd57;
            11: gain = 10'sd48;
            12: gain = 10'sd40;
            13: gain = 10'sd34;
            14: gain = 10'sd29;
            15: gain = 10'sd24;
            16: gain = 10'sd20;
            17: gain = 10'sd17;
            18: gain = 10'sd14;
            19: gain = 10'sd12;
            20: gain = 10'sd10;
            21: gain = 10'sd9;
            22: gain = 10'sd7;
            23: gain = 10'sd6;
            24: gain = 10'sd5;
            25: gain = 10'sd4;
            26: gain = 10'sd4;
            27: gain = 10'sd3;
            28: gain = 10'sd3;
            29: gain = 10'sd2;
            30: gain = 10'sd2;
            default: gain = 0;
        endcase
    endfunction

    function automatic [6:0] attenuation(input logic [3:0] pan);
        // Full-scale through -42 dB, with a special silence setting.
        attenuation = pan == 0 ? 7'd31 : {2'b0, ~pan, 1'b0};
    endfunction

    always_ff @(posedge clk) begin
        if (reset) begin
            selected <= 0;
            master <= 0;
            depth <= 0;
            hold_lfo <= 0;
            lfo_div <= 0;
            lfo_scale <= 0;
        end else begin
            if (tick && depth != 0)
                lfo_div <= lfo_div == 0 ? lfo_scale - 1'b1 : lfo_div - 1'b1;
            if (wr) case (addr)
                0: selected <= wdata[2:0];
                1: master <= wdata;
                8: lfo_scale <= wdata;
                9: begin
                    hold_lfo <= wdata[7];
                    depth <= wdata[1:0];
                    lfo_div <= 0;
                end
                default: ;
            endcase
        end
    end

    wire signed [11:0] modulation = {7'b0, sample[1]} - 12'd16;
    logic [11:0] delta;
    always_comb case (depth)
        1: delta = modulation;
        2: delta = modulation <<< 4;
        3: delta = modulation <<< 8;
        default: delta = 0;
    endcase

    for (genvar n = 0; n < 6; n++) begin : voice
        logic [7:0] balance;
        logic [6:0] control;
        logic [11:0] period, count;
        logic [4:0] wave [0:31];
        logic [4:0] phase, dac;
        logic noise_on;
        logic [4:0] noise_rate;
        logic [10:0] noise_count;
        logic [17:0] noise;
        wire [11:0] divider = period + (n == 0 ? delta : 12'd0);
        wire modulator = n == 1 && depth != 0;
        wire advance = tick && (!modulator || lfo_div == 0);
        wire write_voice = wr && selected == n;
        wire [6:0] level = {2'b0, ~control[4:0]};
        wire [6:0] loss_l = level + attenuation(master[7:4]) + attenuation(balance[7:4]);
        wire [6:0] loss_r = level + attenuation(master[3:0]) + attenuation(balance[3:0]);
        wire signed [5:0] amplitude = $signed({1'b0, sample[n]}) - 6'sd16;
        assign sample[n] = noise_on ? {5{noise[0]}} : control[5] ? dac : wave[phase];

        always_ff @(posedge clk) begin
            if (reset) begin
                control <= 0;
                balance <= 0;
                period <= 0;
                count <= 0;
                phase <= 0;
                dac <= 16;
                noise_on <= 0;
                noise_count <= 0;
                noise_rate <= 0;
                noise <= 1;
                mix_l[n] <= 0;
                mix_r[n] <= 0;
            end else begin
                mix_l[n] <= control[6] && !modulator ? amplitude * gain(loss_l) : 16'sd0;
                mix_r[n] <= control[6] && !modulator ? amplitude * gain(loss_r) : 16'sd0;
                if (modulator && hold_lfo) begin
                    phase <= 0;
                    count <= divider - 1'b1;
                end else if (advance && control[6] && !control[5]) begin
                    if (count == 0) begin
                        phase <= phase + 1'b1;
                        count <= divider - 1'b1;
                    end else count <= count - 1'b1;
                end
                if (tick && noise_on && control[6]) begin
                    if (noise_count == 0) begin
                        noise_count <= noise_rate == 31 ? 11'd31 : {~noise_rate, 6'b0} - 1'b1;
                        noise <= {noise[0] ^ noise[1] ^ noise[11] ^ noise[12] ^ noise[17], noise[17:1]};
                    end else noise_count <= noise_count - 1'b1;
                end
                if (write_voice) case (addr)
                    2: period[7:0] <= wdata;
                    3: period[11:8] <= wdata[3:0];
                    4: begin
                        control <= {wdata[7:6], wdata[4:0]};
                        if (control[5] && !wdata[6]) phase <= 0;
                        if (!control[6] && wdata[7]) count <= divider - 1'b1;
                    end
                    5: balance <= wdata;
                    6: if (control[5]) begin
                        dac <= wdata[4:0];
                    end else begin
                        wave[phase] <= wdata[4:0];
                        if (!control[6]) phase <= phase + 1'b1;
                    end
                    7: if (n >= 4) begin
                        noise_on <= wdata[7];
                        noise_rate <= wdata[4:0];
                    end
                    default: ;
                endcase
            end
        end
    end

    always_ff @(posedge clk) begin
        left  <= reset ? 0 : mix_l[0] + mix_l[1] + mix_l[2] + mix_l[3] + mix_l[4] + mix_l[5];
        right <= reset ? 0 : mix_r[0] + mix_r[1] + mix_r[2] + mix_r[3] + mix_r[4] + mix_r[5];
    end
endmodule

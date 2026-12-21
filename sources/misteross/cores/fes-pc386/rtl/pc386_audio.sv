// SPDX-License-Identifier: MIT
// pc386 audio (docs/pc386-machine-design.md, "Audio"): the Sound Blaster 16
// DSP (4.05) + CT1745 mixer and the OPL3 behind the AT core's sound port, and
// the stereo mixer that adds the PC speaker and resamples all four to 48 kHz
// L/R (with mono downmix on `sample`).
//
// The AT core decodes the sound port: the Sound Blaster's 16 ports at the
// latched base (adlib = 0, address = port[3:0]) and 388h-38Bh (adlib = 1).
// The OPL3 answers at base+0-3, base+8-9 and 388h-38Bh; the DSP + CT1745 mixer
// at the rest of the base range. The DSP's 8-bit and 16-bit IRQs drive the
// latched IRQ line; 8-bit DMA uses channel 1, 16-bit DMA uses channel 5.
module pc386_audio #(
    parameter integer US_N = 1, US_D = 100,            // 1 MHz DSP time base
    parameter integer OPL2_N = 7, OPL2_D = 14080,      // 3.579545 MHz / 72
    parameter integer DSP_RESET_US = 20
) (
    input wire clk, reset,
    // Sound port from the AT core
    input wire access, write, adlib,
    input wire [3:0] address,
    input wire [7:0] wdata,
    output wire [7:0] rdata,
    input wire [7:0] sb_irq, sb_dma,
    output wire [15:0] irq,
    // DMA channel 1 (8-bit)
    output wire drq1,
    input wire dack_valid, dack_write,
    input wire [7:0] dack_wdata,
    output wire dack_done,
    output wire [7:0] dack_rdata,
    // DMA channel 5 (16-bit)
    output wire drq5,
    input wire dack16_valid, dack16_write,
    input wire [15:0] dack16_wdata,
    output wire dack16_done,
    output wire [15:0] dack16_rdata,
    // Mixer
    input wire signed [15:0] cdda_left, cdda_right,
    input wire signed [15:0] midi_left, midi_right,
    input wire speaker,
    input wire request,                                // 48 kHz frame request
    output wire sample_valid,
    output wire signed [15:0] sample,
    output wire signed [15:0] sample_left, sample_right,
    // Sources before the mixer, for the checks
    output wire opl2_valid,
    output wire signed [15:0] opl2_sample,
    output wire signed [15:0] opl2_sample_left,
    output wire signed [15:0] opl2_sample_right,
    output wire [7:0] dsp_dac
);
    wire select_opl2 = adlib || address[3:1] == 3'd4 || address[3:2] == 2'd0;

    wire us_tick;
    pc386_rate #(.N(US_N), .D(US_D)) us_rate (.clk(clk), .reset(reset), .tick(us_tick));

    wire [7:0] opl2_rdata;
    pc386_opl2 #(.SAMPLE_N(OPL2_N), .SAMPLE_D(OPL2_D)) opl2 (
        .clk(clk), .reset(reset), .access(access && select_opl2), .write(write),
        .a1(address[1]), .a0(address[0]),
        .wdata(wdata), .rdata(opl2_rdata), .sample_valid(opl2_valid), .sample(opl2_sample),
        .sample_left(opl2_sample_left), .sample_right(opl2_sample_right)
    );

    wire [7:0] dsp_rdata;
    wire dsp_irq;
    wire signed [15:0] dsp_left, dsp_right;
    wire [4:0] mix_master_l, mix_master_r, mix_voice_l, mix_voice_r, mix_fm_l, mix_fm_r, mix_cd_l, mix_cd_r;
    wire [1:0] mix_spk_vol;
    pc386_sb #(.RESET_US(DSP_RESET_US)) dsp (
        .clk(clk), .reset(reset), .us_tick(us_tick),
        .access(access && !select_opl2), .write(write), .address(address), .wdata(wdata), .rdata(dsp_rdata),
        .irq(dsp_irq), .sb_irq(sb_irq), .sb_dma(sb_dma),
        .drq(drq1), .dack_valid(dack_valid), .dack_write(dack_write), .dack_wdata(dack_wdata),
        .dack_done(dack_done), .dack_rdata(dack_rdata),
        .drq5(drq5), .dack16_valid(dack16_valid), .dack16_write(dack16_write), .dack16_wdata(dack16_wdata),
        .dack16_done(dack16_done), .dack16_rdata(dack16_rdata),
        .dac(dsp_dac), .dac_left(dsp_left), .dac_right(dsp_right),
        .mix_master_l(mix_master_l), .mix_master_r(mix_master_r),
        .mix_voice_l(mix_voice_l), .mix_voice_r(mix_voice_r),
        .mix_fm_l(mix_fm_l), .mix_fm_r(mix_fm_r),
        .mix_cd_l(mix_cd_l), .mix_cd_r(mix_cd_r),
        .mix_spk_vol(mix_spk_vol)
    );
    assign rdata = select_opl2 ? opl2_rdata : dsp_rdata;
    assign irq = {5'b0, dsp_irq && sb_irq == 8'd10, dsp_irq && sb_irq == 8'd2, 1'b0,
                  dsp_irq && sb_irq == 8'd7, 1'b0, dsp_irq && sb_irq == 8'd5, 1'b0,
                  dsp_irq && sb_irq == 8'd3, 3'b000};

    // The OPL3 holds each stereo sample until the next; the DSP drives signed 16-bit L/R.
    reg signed [15:0] opl2_held_left, opl2_held_right;
    always @(posedge clk)
        if (reset) begin
            opl2_held_left <= 0;
            opl2_held_right <= 0;
        end else if (opl2_valid) begin
            opl2_held_left <= opl2_sample_left;
            opl2_held_right <= opl2_sample_right;
        end
    pc386_mixer mixer (
        .clk(clk), .reset(reset), .request(request),
        .opl2_left(opl2_held_left), .opl2_right(opl2_held_right),
        .dsp_left(dsp_left), .dsp_right(dsp_right),
        .cdda_left(cdda_left), .cdda_right(cdda_right),
        .midi_left(midi_left), .midi_right(midi_right), .speaker(speaker),
        .mix_master_l(mix_master_l), .mix_master_r(mix_master_r),
        .mix_voice_l(mix_voice_l), .mix_voice_r(mix_voice_r),
        .mix_fm_l(mix_fm_l), .mix_fm_r(mix_fm_r),
        .mix_cd_l(mix_cd_l), .mix_cd_r(mix_cd_r),
        .mix_spk_vol(mix_spk_vol),
        .sample_valid(sample_valid), .sample(sample),
        .sample_left(sample_left), .sample_right(sample_right)
    );
endmodule

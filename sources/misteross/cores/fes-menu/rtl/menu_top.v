// SPDX-License-Identifier: GPL-2.0-or-later
// Described menu firmware. Runtime owns activation and DDR buffer contents.
module top #(
    parameter [127:0] BUILD_ID = 128'd0
) (
    input wire FPGA_CLK1_50,
    output wire HDMI_TX_CLK, HDMI_TX_DE, HDMI_TX_HS, HDMI_TX_VS,
    output wire [23:0] HDMI_TX_D,
    inout wire HDMI_I2C_SCL, HDMI_I2C_SDA,
    output wire HDMI_MCLK, HDMI_SCLK, HDMI_LRCLK, HDMI_I2S
);
    wire scl_in, sda_in, scl_low, sda_low, pixel_clk, locked;
    wire audio_clk, audio_locked, audio_hold;
    wire [15:0] audio_left, audio_right;
    MISTRAL_IO hdmi_scl_pad (.I(1'b0), .OE(scl_low), .O(scl_in), .PAD(HDMI_I2C_SCL));
    MISTRAL_IO hdmi_sda_pad (.I(1'b0), .OE(sda_low), .O(sda_in), .PAD(HDMI_I2C_SDA));
    (* BEL = "cyclonev_hps_interface_peripheral_i2c.52.60.0" *)
    cyclonev_hps_interface_peripheral_i2c hdmi_i2c (
        .scl(scl_in), .sda(sda_in), .out_clk(scl_low), .out_data(sda_low)
    );
    pixel_pll video_clock (.refclk(FPGA_CLK1_50), .rst(1'b0), .outclk_0(pixel_clk), .locked(locked));
    fes_audio_pll audio_clock (.refclk(FPGA_CLK1_50), .clk(audio_clk), .locked(audio_locked));
    reg [1:0] locked_sync = 2'b00;
    always @(posedge pixel_clk or negedge locked) begin
        if (!locked) locked_sync <= 2'b00;
        else locked_sync <= {locked_sync[0], 1'b1};
    end
    wire pll_locked = locked_sync[1];
    wire [31:0] gpo, gpi;
    wire [23:0] rgb;
    wire de, hs, vs;
    cyclonev_hps_interface_mpu_general_purpose hps_gp (.gp_in(gpi), .gp_out(gpo));
    fes_menu_endpoint endpoint (
        .clk(pixel_clk), .reset_hold(!pll_locked), .gpo(gpo), .build_id(BUILD_ID), .gpi(gpi),
        .displayed_sequence(), .underflows(), .exec_reset(), .enable(), .quiesced(), .faulted(),
        .rgb(rgb), .de(de), .hs(hs), .vs(vs),
        .audio_left(audio_left), .audio_right(audio_right), .audio_hold(audio_hold)
    );
    fes_audio_output audio (
        .source_clk(pixel_clk), .audio_clk(audio_clk), .locked(audio_locked),
        .hold(!pll_locked || audio_hold), .left_sample(audio_left), .right_sample(audio_right),
        .sclk(HDMI_SCLK), .lrclk(HDMI_LRCLK), .sdata(HDMI_I2S)
    );
    assign HDMI_MCLK = audio_clk;
    assign HDMI_TX_CLK = pixel_clk;
    assign HDMI_TX_DE = pll_locked && de;
    assign HDMI_TX_HS = pll_locked && hs;
    assign HDMI_TX_VS = pll_locked && vs;
    assign HDMI_TX_D = pll_locked ? rgb : 24'd0;
endmodule

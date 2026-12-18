// SPDX-License-Identifier: GPL-2.0-or-later
// Pure-FPGA DE25-Nano 720p60 boot splash child of the HPS-first GHRD.
// No HPS DDR scanout, GP mailbox, or fabric-to-HPS initiators.
module fes_de25_splash_board (
    input  wire        CLOCK0_50,
    input  wire        ninit_done,
    input  wire        top_reset_n,
    input  wire        HDMI_TX_INT,
    output wire        HDMI_TX_CLK,
    output reg         HDMI_TX_DE,
    output reg         HDMI_TX_HS,
    output reg         HDMI_TX_VS,
    output reg  [23:0] HDMI_TX_D,
    output wire        HDMI_I2C_SCL,
    inout  wire        HDMI_I2C_SDA,
    output wire        HDMI_MCLK,
    output wire        HDMI_SCLK,
    output wire        HDMI_LRCLK,
    output wire        HDMI_I2S
);
    wire pixel_clk;
    wire pixel_locked;
    wire config_reset_n;

    sys_pll video_clock (
        .refclk   (CLOCK0_50),
        .rst      (ninit_done),
        .outclk_0 (pixel_clk),
        .locked   (pixel_locked)
    );

    fes_de25_top_reset config_reset (
        .clk        (CLOCK0_50),
        .ninit_done (ninit_done || !top_reset_n),
        .pll_locked (pixel_locked),
        .reset_n    (config_reset_n)
    );

    // Synchronize external open-drain I2C SDA and ADV7513 interrupt inputs.
    (* preserve, dont_merge, async_reg="true",
       altera_attribute="-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)
    reg [1:0] hdmi_sda_sync = 2'b11;
    (* preserve, dont_merge, async_reg="true",
       altera_attribute="-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)
    reg [1:0] hdmi_int_sync = 2'b11;

    always @(posedge CLOCK0_50 or negedge config_reset_n) begin
        if (!config_reset_n) begin
            hdmi_sda_sync <= 2'b11;
            hdmi_int_sync <= 2'b11;
        end else begin
            hdmi_sda_sync <= {hdmi_sda_sync[0], HDMI_I2C_SDA};
            hdmi_int_sync <= {hdmi_int_sync[0], HDMI_TX_INT};
        end
    end

    wire hdmi_ready;
    fes_de25_scanout_hdmi_config hdmi_config (
        .iCLK        (CLOCK0_50),
        .iRST_N      (config_reset_n),
        .I2C_SCLK    (HDMI_I2C_SCL),
        .I2C_SDAT    (HDMI_I2C_SDA),
        .I2C_SDAT_IN (hdmi_sda_sync[1]),
        .HDMI_TX_INT (hdmi_int_sync[1]),
        .READY       (hdmi_ready)
    );

    assign {HDMI_MCLK, HDMI_SCLK, HDMI_LRCLK, HDMI_I2S} = 4'b0000;

    // Two-stage pixel-domain reset release from configuration/PLL lock.
    (* async_reg="true",
       altera_attribute="-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)
    reg [1:0] output_release = 2'b00;

    always @(posedge pixel_clk or negedge config_reset_n) begin
        if (!config_reset_n)
            output_release <= 2'b00;
        else
            output_release <= {output_release[0], 1'b1};
    end

    wire [23:0] splash_rgb;
    wire        splash_de;
    wire        splash_hs;
    wire        splash_vs;

    fes_splash_core splash (
        .pixel_clk  (pixel_clk),
        .rst        (!output_release[1]),
        .hdmi_rgb   (splash_rgb),
        .hdmi_de    (splash_de),
        .hdmi_hs    (splash_hs),
        .hdmi_vs    (splash_vs),
        .frame_tick (),
        .phase      ()
    );

    // Center-align forwarded pixel clock (180 deg) for ADV7513 receiver setup/hold.
    assign HDMI_TX_CLK = ~pixel_clk;

    initial begin
        HDMI_TX_D  = 24'd0;
        HDMI_TX_DE = 1'b0;
        HDMI_TX_HS = 1'b0;
        HDMI_TX_VS = 1'b0;
    end

    always @(posedge pixel_clk or negedge output_release[1]) begin
        if (!output_release[1]) begin
            HDMI_TX_D  <= 24'd0;
            HDMI_TX_DE <= 1'b0;
        end else begin
            HDMI_TX_D  <= splash_de ? splash_rgb : 24'd0;
            HDMI_TX_DE <= splash_de;
        end
    end

    always @(posedge pixel_clk) begin
        HDMI_TX_HS <= output_release[1] && splash_hs;
        HDMI_TX_VS <= output_release[1] && splash_vs;
    end
endmodule

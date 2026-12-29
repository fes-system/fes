// SPDX-License-Identifier: GPL-2.0-or-later
// Top level of the DE25-Nano's processor-system design.
//
// The module and project are both called golden_top because the vendor's
// Quartus settings, pin assignments and Platform Designer files name them so.
// The ports carry the names of the board's pin assignments, and the qsys_top
// instance connects the system generated from qsys_top.qsys.
//
// The builders add video, memory and machine connections to a copy of this
// file. A pin that this file leaves alone is there for them to connect.

// The FPGA's own LPDDR4 bank. A builder that uses it takes the comment off.
//`define ENABLE_LPDDR4B

module golden_top (
    // 50 MHz board clocks
    input  wire        CLOCK0_50,
    input  wire        CLOCK1_50,
    input  wire        CLOCK2_50,

    // Buttons (low when pressed), switches and lights
    input  wire [1:0]  KEY,
    input  wire [3:0]  SW,
    output wire [7:0]  LED,

    // SDRAM
    output wire        DRAM_CLK,
    output wire        DRAM_CKE,
    output wire [12:0] DRAM_ADDR,
    output wire [1:0]  DRAM_BA,
    output wire [1:0]  DRAM_CS_n,
    output wire        DRAM_RAS_n,
    output wire        DRAM_CAS_n,
    output wire        DRAM_WE_n,
    output wire        DRAM_LDQM,
    output wire        DRAM_UDQM,
    inout  wire [15:0] DRAM_DQ,

    // HDMI transmitter
    output wire        HDMI_TX_CLK,
    output wire        HDMI_TX_DE,
    output wire        HDMI_TX_HS,
    output wire        HDMI_TX_VS,
    output wire [23:0] HDMI_TX_D,
    input  wire        HDMI_TX_INT,
    inout  wire        HDMI_I2C_SCL,
    inout  wire        HDMI_I2C_SDA,
    inout  wire        HDMI_MCLK,
    inout  wire        HDMI_SCLK,
    inout  wire        HDMI_LRCLK,
    inout  wire        HDMI_I2S,

    // Serial port, analogue converter, fan alert and expansion headers
    output wire        FPGA_UART_TX,
    input  wire        FPGA_UART_RX,
    output wire        ADC_SCK,
    output wire        ADC_SDI,
    output wire        ADC_CS_n,
    input  wire        ADC_SDO,
    input  wire        FAN_ALERT_n,
    inout  wire [35:0] GPIO0_D,
    inout  wire [35:0] GPIO1_D,

`ifdef ENABLE_LPDDR4B
    // LPDDR4 bank B, for the FPGA alone
    input  wire        LPDDR4B_REFCLK_p,
    input  wire        LPDDR4B_RZQ,
    output wire        LPDDR4B_RESET_n,
    output wire        LPDDR4B_CK,
    output wire        LPDDR4B_CK_n,
    output wire        LPDDR4B_CKE,
    output wire        LPDDR4B_CS_n,
    output wire [5:0]  LPDDR4B_CA,
    inout  wire [31:0] LPDDR4B_DQ,
    inout  wire [3:0]  LPDDR4B_DQS,
    inout  wire [3:0]  LPDDR4B_DQS_n,
    inout  wire [3:0]  LPDDR4B_DM,
`endif

    // LPDDR4 bank A, the processor's memory
    input  wire        LPDDR4A_REFCLK_p,
    input  wire        LPDDR4A_RZQ,
    output wire        LPDDR4A_RESET_n,
    output wire        LPDDR4A_CK,
    output wire        LPDDR4A_CK_n,
    output wire        LPDDR4A_CKE,
    output wire        LPDDR4A_CS_n,
    output wire [5:0]  LPDDR4A_CA,
    inout  wire [31:0] LPDDR4A_DQ,
    inout  wire [3:0]  LPDDR4A_DQS,
    inout  wire [3:0]  LPDDR4A_DQS_n,
    inout  wire [3:0]  LPDDR4A_DM,

    // The processor's own pins
    input  wire        HPS_CLK_25,
    inout  wire        HPS_KEY,
    inout  wire        HPS_LED,
    output wire        HPS_ENET_MDC,
    inout  wire        HPS_ENET_MDIO,
    input  wire        HPS_ENET_RX_CLK,
    input  wire        HPS_ENET_RX_CTL,
    input  wire [3:0]  HPS_ENET_RX_DATA,
    output wire        HPS_ENET_TX_CLK,
    output wire        HPS_ENET_TX_CTL,
    output wire [3:0]  HPS_ENET_TX_DATA,
    inout  wire        HPS_GSENSOR_INT,
    inout  wire        HPS_GSENSOR_I2C_EN,
    inout  wire        HPS_I2C_SCL,
    inout  wire        HPS_I2C_SDA,
    output wire        HPS_SD_CLK,
    inout  wire        HPS_SD_CMD,
    inout  wire [3:0]  HPS_SD_DATA,
    input  wire        HPS_UART_RX,
    output wire        HPS_UART_TX,
    input  wire        HPS_USB_CLK,
    input  wire        HPS_USB_DIR,
    input  wire        HPS_USB_NXT,
    output wire        HPS_USB_STP,
    inout  wire [7:0]  HPS_USB_DATA
);

// Fabric clock and reset. ninit_done is high until the device has finished
// configuring. top_reset_n rises once that is over and the PLL has locked.
wire ninit_done;
wire system_clk_100_internal;
wire pll_locked;
wire top_reset_n;

pll pll_inst (
    .refclk (CLOCK2_50),
    .rst (ninit_done),
    .outclk_0 (system_clk_100_internal),
    .locked (pll_locked)
);

fes_de25_top_reset fes_top_reset_inst (
    .clk (system_clk_100_internal),
    .ninit_done (ninit_done),
    .pll_locked (pll_locked),
    .reset_n (top_reset_n)
);

// Buttons, held for 10,000 clocks (0.1 ms) before a change counts.
wire [1:0] buttons;

debounce #(
    .WIDTH (2),
    .POLARITY ("LOW"),
    .TIMEOUT (10000),
    .TIMEOUT_WIDTH (32)
) debounce_inst (
    .clk (system_clk_100_internal),
    .reset_n (top_reset_n),
    .data_in (KEY),
    .data_out (buttons)
);

// Lights: LED[2:0] belong to software, LED[7] blinks while the clock runs.
wire [2:0] software_leds;
reg [24:0] heartbeat_count;

always @(posedge system_clk_100_internal or negedge top_reset_n)
    if (!top_reset_n)
        heartbeat_count <= 25'd0;
    else
        heartbeat_count <= heartbeat_count + 25'd1;

assign LED[2:0] = software_leds;
assign LED[7] = ~heartbeat_count[24];

qsys_top soc_inst (
    .clk_100_clk (system_clk_100_internal),
    .reset_reset_n (top_reset_n),
    .ninit_done_ninit_done (ninit_done),
    // The acknowledge is active low. Nothing here can prove that the fabric is
    // ready for a processor warm reset, so it is never given.
    .h2f_warm_reset_handshake_reset_req (),
    .h2f_warm_reset_handshake_reset_ack (1'b1),
    .f2h_irq1_in_irq (),

    .button_pio_external_connection_export ({2'b00, buttons}),
    .dipsw_pio_external_connection_export (SW),
    .led_pio_external_connection_in_port (software_leds),
    .led_pio_external_connection_out_port (software_leds),

    .emif_hps_emif_ref_clk_0_clk (LPDDR4A_REFCLK_p),
    .emif_hps_emif_oct_0_oct_rzqin (LPDDR4A_RZQ),
    .emif_hps_emif_mem_reset_n_mem_reset_n (LPDDR4A_RESET_n),
    .emif_hps_emif_mem_ck_0_mem_ck_t (LPDDR4A_CK),
    .emif_hps_emif_mem_ck_0_mem_ck_c (LPDDR4A_CK_n),
    .emif_hps_emif_mem_0_mem_cke (LPDDR4A_CKE),
    .emif_hps_emif_mem_0_mem_cs (LPDDR4A_CS_n),
    .emif_hps_emif_mem_0_mem_ca (LPDDR4A_CA),
    .emif_hps_emif_mem_0_mem_dq (LPDDR4A_DQ),
    .emif_hps_emif_mem_0_mem_dqs_t (LPDDR4A_DQS),
    .emif_hps_emif_mem_0_mem_dqs_c (LPDDR4A_DQS_n),
    .emif_hps_emif_mem_0_mem_dmi (LPDDR4A_DM),

    .hps_io_hps_osc_clk (HPS_CLK_25),
    .hps_io_gpio28 (HPS_GSENSOR_INT),
    .hps_io_gpio34 (HPS_GSENSOR_I2C_EN),
    .hps_io_gpio40 (HPS_KEY),
    .hps_io_gpio41 (HPS_LED),
    .hps_io_i2c1_scl (HPS_I2C_SCL),
    .hps_io_i2c1_sda (HPS_I2C_SDA),
    .hps_io_uart1_rx (HPS_UART_RX),
    .hps_io_uart1_tx (HPS_UART_TX),
    .hps_io_mdio0_mdc (HPS_ENET_MDC),
    .hps_io_mdio0_mdio (HPS_ENET_MDIO),
    .hps_io_emac0_rx_clk (HPS_ENET_RX_CLK),
    .hps_io_emac0_rx_ctl (HPS_ENET_RX_CTL),
    .hps_io_emac0_rxd0 (HPS_ENET_RX_DATA[0]),
    .hps_io_emac0_rxd1 (HPS_ENET_RX_DATA[1]),
    .hps_io_emac0_rxd2 (HPS_ENET_RX_DATA[2]),
    .hps_io_emac0_rxd3 (HPS_ENET_RX_DATA[3]),
    .hps_io_emac0_tx_clk (HPS_ENET_TX_CLK),
    .hps_io_emac0_tx_ctl (HPS_ENET_TX_CTL),
    .hps_io_emac0_txd0 (HPS_ENET_TX_DATA[0]),
    .hps_io_emac0_txd1 (HPS_ENET_TX_DATA[1]),
    .hps_io_emac0_txd2 (HPS_ENET_TX_DATA[2]),
    .hps_io_emac0_txd3 (HPS_ENET_TX_DATA[3]),
    .hps_io_sdmmc_cclk (HPS_SD_CLK),
    .hps_io_sdmmc_cmd (HPS_SD_CMD),
    .hps_io_sdmmc_data0 (HPS_SD_DATA[0]),
    .hps_io_sdmmc_data1 (HPS_SD_DATA[1]),
    .hps_io_sdmmc_data2 (HPS_SD_DATA[2]),
    .hps_io_sdmmc_data3 (HPS_SD_DATA[3]),
    .hps_io_usb0_clk (HPS_USB_CLK),
    .hps_io_usb0_dir (HPS_USB_DIR),
    .hps_io_usb0_nxt (HPS_USB_NXT),
    .hps_io_usb0_stp (HPS_USB_STP),
    .hps_io_usb0_data0 (HPS_USB_DATA[0]),
    .hps_io_usb0_data1 (HPS_USB_DATA[1]),
    .hps_io_usb0_data2 (HPS_USB_DATA[2]),
    .hps_io_usb0_data3 (HPS_USB_DATA[3]),
    .hps_io_usb0_data4 (HPS_USB_DATA[4]),
    .hps_io_usb0_data5 (HPS_USB_DATA[5]),
    .hps_io_usb0_data6 (HPS_USB_DATA[6]),
    .hps_io_usb0_data7 (HPS_USB_DATA[7])
);

endmodule

// SPDX-License-Identifier: GPL-2.0-or-later
// Controllable digital boundary models for DE25 HPS-first splash simulation.
module sys_pll (
    input  wire refclk,
    input  wire rst,
    output reg  outclk_0 = 1'b0,
    output reg  locked = 1'b0
);
endmodule

module fes_de25_scanout_hdmi_config (
    input  wire iCLK,
    input  wire iRST_N,
    output wire I2C_SCLK,
    inout  wire I2C_SDAT,
    input  wire I2C_SDAT_IN,
    input  wire HDMI_TX_INT,
    output wire READY
);
    assign I2C_SCLK = 1'b1;
    assign I2C_SDAT = 1'bz;
    reg configured = 1'b1;
    assign READY = iRST_N && configured && I2C_SDAT_IN && HDMI_TX_INT;
endmodule

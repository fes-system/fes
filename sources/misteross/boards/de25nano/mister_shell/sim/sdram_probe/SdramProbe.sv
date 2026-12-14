// SPDX-License-Identifier: GPL-3.0-or-later
// fes.mister-shell 1.1 bench fixture: an upstream-shaped MiSTer emu whose
// only work is an SDRAM write/read-back through SDRAM_* (rtl/probe.sv). It
// is a simulation fixture for sim.py --sdram, not a port: its controller
// skips the chip's 100 us power-up wait.
module emu
(
	`include "sys/emu_ports.vh"
);
assign {DDRAM_CLK, DDRAM_BURSTCNT, DDRAM_ADDR, DDRAM_DIN, DDRAM_BE, DDRAM_RD, DDRAM_WE} = '0;
assign {CLK_VIDEO, CE_PIXEL, VIDEO_ARX, VIDEO_ARY, VGA_R, VGA_G, VGA_B, VGA_HS, VGA_VS, VGA_DE, VGA_F1} = '0;
assign {VGA_SL, VGA_SCALER, VGA_DISABLE, HDMI_FREEZE, HDMI_BLACKOUT, HDMI_BOB_DEINT} = '0;
assign {AUDIO_L, AUDIO_R, AUDIO_S, AUDIO_MIX, LED_USER, LED_POWER, LED_DISK, BUTTONS} = '0;
assign {SD_SCK, SD_MOSI, SD_CS, UART_RTS, UART_TXD, UART_DTR, USER_OUT} = '0;
assign ADC_BUS = 'Z;
assign HPS_BUS = 'Z;

wire clk, locked;
pll pll
(
	.refclk(CLK_50M),
	.rst(0),
	.outclk_0(clk),
	.locked(locked)
);

probe probe
(
	.clk(clk),
	.reset(RESET | !locked),
	.SDRAM_CLK(SDRAM_CLK), .SDRAM_CKE(SDRAM_CKE), .SDRAM_A(SDRAM_A), .SDRAM_BA(SDRAM_BA),
	.SDRAM_DQ(SDRAM_DQ), .SDRAM_DQML(SDRAM_DQML), .SDRAM_DQMH(SDRAM_DQMH), .SDRAM_nCS(SDRAM_nCS),
	.SDRAM_nCAS(SDRAM_nCAS), .SDRAM_nRAS(SDRAM_nRAS), .SDRAM_nWE(SDRAM_nWE)
);
endmodule

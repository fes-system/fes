// SPDX-License-Identifier: GPL-3.0-or-later
// fes.mister-shell 1.2 bench fixture: an upstream-shaped MiSTer emu whose
// only work is an SDRAM write/read-back through SDRAM_* (rtl/probe.sv). It
// has upstream's hps_io, a 320x240 picture that shows the result (blue
// running, green every word matched, red a mismatch) and a line on UART_TXD
// that says it, so the shell builds
// it as it would a core. It is the fixture for sim.py --sdram and a
// diagnostic build of the SDRAM pins, not a port. It never refreshes after
// its first two refreshes: the whole test takes well under a millisecond.
module emu
(
	`include "sys/emu_ports.vh"
);
assign {DDRAM_CLK, DDRAM_BURSTCNT, DDRAM_ADDR, DDRAM_DIN, DDRAM_BE, DDRAM_RD, DDRAM_WE} = '0;
assign {VIDEO_ARX, VIDEO_ARY} = {13'd4, 13'd3};
assign VGA_F1 = 1'b0;
assign {VGA_SL, VGA_SCALER, VGA_DISABLE, HDMI_FREEZE, HDMI_BLACKOUT, HDMI_BOB_DEINT} = '0;
assign {AUDIO_L, AUDIO_R, AUDIO_S, AUDIO_MIX, LED_USER, LED_POWER, LED_DISK, BUTTONS} = '0;
assign {SD_SCK, SD_MOSI, SD_CS, UART_RTS, UART_DTR, USER_OUT} = '0;
assign ADC_BUS = 'Z;

`include "build_id.v"
localparam CONF_STR = {"SdramProbe;;", "V,v", `BUILD_DATE};
hps_io #(.CONF_STR(CONF_STR)) hps_io
(
	.clk_sys(clk),
	.HPS_BUS(HPS_BUS),
	.EXT_BUS(),
	.gamma_bus()
);

wire clk, locked;
pll pll
(
	.refclk(CLK_50M),
	.rst(0),
	.outclk_0(clk),
	.locked(locked)
);

wire [1:0] result;
probe probe
(
	.result(result),
	.clk(clk),
	.reset(RESET | !locked),
	.SDRAM_CLK(SDRAM_CLK), .SDRAM_CKE(SDRAM_CKE), .SDRAM_A(SDRAM_A), .SDRAM_BA(SDRAM_BA),
	.SDRAM_DQ(SDRAM_DQ), .SDRAM_DQML(SDRAM_DQML), .SDRAM_DQMH(SDRAM_DQMH), .SDRAM_nCS(SDRAM_nCS),
	.SDRAM_nCAS(SDRAM_nCAS), .SDRAM_nRAS(SDRAM_nRAS), .SDRAM_nWE(SDRAM_nWE)
);
// The result on UART_TXD, once, at 115200 baud 8N1 from CLK_50M (shell 1.2):
// "SDRAM probe: match" or "SDRAM probe: mismatch", and a newline.
localparam [8*22-1:0] MATCH = "SDRAM probe: match\n";  // zeros before it
localparam [8*22-1:0] MISMATCH = "SDRAM probe: mismatch\n";
reg  [1:0] result_50 [0:1];
initial begin result_50[0] = 0; result_50[1] = 0; end
reg  [8:0] baud = 0;
reg  [3:0] bit_index = 0;   // 0 idle, 1 start, 2..9 data, 10 stop
reg  [4:0] char_index = 0;
reg        printed = 0, txd = 1;
wire [8*22-1:0] text = result_50[1] == 2'd1 ? MATCH : MISMATCH;
wire [7:0] char = text[8*(21 - char_index) +: 8];
assign UART_TXD = txd;
always @(posedge CLK_50M) begin
	result_50[0] <= result;
	result_50[1] <= result_50[0];
	if (baud != 0) baud <= baud - 1'd1;
	else if (bit_index != 0) begin
		baud <= 9'd433;
		txd <= bit_index == 1 ? 1'b0 : bit_index == 10 ? 1'b1 : char[bit_index - 2];
		if (bit_index == 10) begin
			bit_index <= 0;
			char_index <= char_index + 1'd1;
			printed <= char == 8'h0a;
		end else bit_index <= bit_index + 1'd1;
	end else if (!printed && result_50[1] != 0) begin
		if (char == 0) char_index <= char_index + 1'd1;
		else bit_index <= 1;
	end
end
// 320x240 at a CE_PIXEL of CLK/8: 400 clocks a line, 262 lines.
assign CLK_VIDEO = clk;
reg [2:0] ce = 0;
reg [8:0] h = 0, v = 0;
assign CE_PIXEL = ce == 0;
always @(posedge clk) begin
	ce <= ce + 1'd1;
	if (CE_PIXEL) begin
		h <= h == 399 ? 9'd0 : h + 1'd1;
		if (h == 399) v <= v == 261 ? 9'd0 : v + 1'd1;
	end
end
assign VGA_DE = h < 320 && v < 240;
assign VGA_HS = h >= 340 && h < 370;
assign VGA_VS = v >= 245 && v < 248;
assign VGA_R = VGA_DE && result == 2'd2 ? 8'hff : 8'h00;
assign VGA_G = VGA_DE && result == 2'd1 ? 8'hff : 8'h00;
assign VGA_B = VGA_DE && result == 2'd0 ? 8'hff : 8'h00;
endmodule

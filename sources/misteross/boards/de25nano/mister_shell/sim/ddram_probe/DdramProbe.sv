// SPDX-License-Identifier: GPL-3.0-or-later
// fes.mister-shell bench fixture: an upstream-shaped MiSTer emu whose only
// work is a DDRAM write/read-back through DDRAM_* (rtl/probe.sv) at 75 MHz.
// It has upstream's hps_io, a 320x240 picture (blue running, green every
// word matched, red a mismatch) and a line on UART_TXD with the verdict, the
// single-word read latency in probe clocks (least and most) and the clocks
// for the first region's 131072-word read-back, so the shell builds it as it
// would a core. It is a kit-test build of the shell's DDRAM path (1.4), not
// a port, built as mister.ddram-probe; its clock crossings are cut in its
// reviewed constraints, config/port-sdc/mister.ddram-probe.sdc.
module emu
(
	`include "sys/emu_ports.vh"
);
assign {SDRAM_CLK, SDRAM_CKE, SDRAM_A, SDRAM_BA, SDRAM_DQML, SDRAM_DQMH, SDRAM_nCS, SDRAM_nCAS, SDRAM_nRAS, SDRAM_nWE} = '1;
assign SDRAM_DQ = 'Z;
assign {VIDEO_ARX, VIDEO_ARY} = {13'd4, 13'd3};
assign VGA_F1 = 1'b0;
assign {VGA_SL, VGA_SCALER, VGA_DISABLE, HDMI_FREEZE, HDMI_BLACKOUT, HDMI_BOB_DEINT} = '0;
assign {AUDIO_L, AUDIO_R, AUDIO_S, AUDIO_MIX, LED_USER, LED_POWER, LED_DISK, BUTTONS} = '0;
assign {SD_SCK, SD_MOSI, SD_CS, UART_RTS, UART_DTR, USER_OUT} = '0;
assign ADC_BUS = 'Z;

wire clk, clk_vid, locked;

`include "build_id.v"
localparam CONF_STR = {"DdramProbe;;", "V,v", `BUILD_DATE};
hps_io #(.CONF_STR(CONF_STR)) hps_io
(
	.clk_sys(clk),
	.HPS_BUS(HPS_BUS),
	.EXT_BUS(),
	.gamma_bus()
);

pll pll
(
	.refclk(CLK_50M),
	.rst(0),
	.outclk_0(clk),
	.outclk_1(clk_vid),
	.locked(locked)
);

assign DDRAM_CLK = clk;
wire  [1:0] result;
wire [28:0] first_bad;
wire [15:0] latency_min, latency_max;
wire [31:0] read_clocks;
probe probe
(
	.clk(clk),
	.reset(RESET | !locked),
	.result(result),
	.first_bad(first_bad),
	.latency_min(latency_min),
	.latency_max(latency_max),
	.read_clocks(read_clocks),
	.DDRAM_BUSY(DDRAM_BUSY), .DDRAM_BURSTCNT(DDRAM_BURSTCNT), .DDRAM_ADDR(DDRAM_ADDR),
	.DDRAM_DOUT(DDRAM_DOUT), .DDRAM_DOUT_READY(DDRAM_DOUT_READY), .DDRAM_RD(DDRAM_RD),
	.DDRAM_DIN(DDRAM_DIN), .DDRAM_BE(DDRAM_BE), .DDRAM_WE(DDRAM_WE)
);

// The verdict, registered in the probe's clock with its numbers, which hold
// still once it is out; it crosses into CLK_50M as one level.
reg        good_r = 0, bad_r = 0;
reg [95:0] numbers = 0;
always @(posedge clk) begin
	good_r <= result == 2'd1;
	bad_r <= result == 2'd2;
	if (result == 2'd0) numbers <= {latency_min, latency_max, read_clocks, 3'd0, first_bad};
end

// On UART_TXD, once, at 115200 baud 8N1 from CLK_50M (shell 1.2):
// "DDRAM probe: match L llll-hhhh T tttttttt\n" or
// "DDRAM probe: mismatch at aaaaaaaa\n" (hex).
reg  [1:0] good_50 = 0, bad_50 = 0;
reg [95:0] numbers_50 = 0;
reg  [8:0] baud = 0;
reg  [3:0] bit_index = 0;   // 0 idle, 1 start, 2..9 data, 10 stop
reg  [5:0] char_index = 0;
reg        printed = 0, txd = 1;
function automatic [7:0] hex(input [3:0] n);
	hex = n < 10 ? 8'h30 + n : 8'h57 + n;
endfunction
reg [7:0] char;
always @* begin
	char = 8'h00;
	if (good_50[1]) begin
		case (char_index)
			0: char = "D"; 1: char = "D"; 2: char = "R"; 3: char = "A"; 4: char = "M"; 5: char = " ";
			6: char = "p"; 7: char = "r"; 8: char = "o"; 9: char = "b"; 10: char = "e"; 11: char = ":";
			12: char = " "; 13: char = "m"; 14: char = "a"; 15: char = "t"; 16: char = "c"; 17: char = "h";
			18: char = " "; 19: char = "L"; 20: char = " ";
			21: char = hex(numbers_50[95:92]); 22: char = hex(numbers_50[91:88]);
			23: char = hex(numbers_50[87:84]); 24: char = hex(numbers_50[83:80]); 25: char = "-";
			26: char = hex(numbers_50[79:76]); 27: char = hex(numbers_50[75:72]);
			28: char = hex(numbers_50[71:68]); 29: char = hex(numbers_50[67:64]);
			30: char = " "; 31: char = "T"; 32: char = " ";
			33: char = hex(numbers_50[63:60]); 34: char = hex(numbers_50[59:56]);
			35: char = hex(numbers_50[55:52]); 36: char = hex(numbers_50[51:48]);
			37: char = hex(numbers_50[47:44]); 38: char = hex(numbers_50[43:40]);
			39: char = hex(numbers_50[39:36]); 40: char = hex(numbers_50[35:32]);
			41: char = 8'h0a;
			default: char = 8'h00;
		endcase
	end else begin
		case (char_index)
			0: char = "D"; 1: char = "D"; 2: char = "R"; 3: char = "A"; 4: char = "M"; 5: char = " ";
			6: char = "p"; 7: char = "r"; 8: char = "o"; 9: char = "b"; 10: char = "e"; 11: char = ":";
			12: char = " "; 13: char = "m"; 14: char = "i"; 15: char = "s"; 16: char = "m"; 17: char = "a";
			18: char = "t"; 19: char = "c"; 20: char = "h"; 21: char = " "; 22: char = "a"; 23: char = "t";
			24: char = " ";
			25: char = hex(numbers_50[31:28]); 26: char = hex(numbers_50[27:24]);
			27: char = hex(numbers_50[23:20]); 28: char = hex(numbers_50[19:16]);
			29: char = hex(numbers_50[15:12]); 30: char = hex(numbers_50[11:8]);
			31: char = hex(numbers_50[7:4]); 32: char = hex(numbers_50[3:0]);
			33: char = 8'h0a;
			default: char = 8'h00;
		endcase
	end
end
assign UART_TXD = txd;
always @(posedge CLK_50M) begin
	good_50 <= {good_50[0], good_r};
	bad_50 <= {bad_50[0], bad_r};
	// The numbers are steady from before the verdict's level rises.
	if (!good_50[1] && !bad_50[1]) numbers_50 <= numbers;
	if (baud != 0) baud <= baud - 1'd1;
	else if (bit_index != 0) begin
		baud <= 9'd433;
		txd <= bit_index == 1 ? 1'b0 : bit_index == 10 ? 1'b1 : char[bit_index - 2];
		if (bit_index == 10) begin
			bit_index <= 0;
			char_index <= char_index + 1'd1;
			printed <= char == 8'h0a;
		end else bit_index <= bit_index + 1'd1;
	end else if (!printed && (good_50[1] || bad_50[1])) begin
		bit_index <= 1;
	end
end

// 320x240 at a CE_PIXEL of CLK_VIDEO/4 (25 MHz / 4): 400 clocks a line, 262 lines.
assign CLK_VIDEO = clk_vid;
reg [1:0] ce = 0;
reg [8:0] h = 0, v = 0;
assign CE_PIXEL = ce == 0;
always @(posedge clk_vid) begin
	ce <= ce + 1'd1;
	if (CE_PIXEL) begin
		h <= h == 399 ? 9'd0 : h + 1'd1;
		if (h == 399) v <= v == 261 ? 9'd0 : v + 1'd1;
	end
end
assign VGA_DE = h < 320 && v < 240;
assign VGA_HS = h >= 340 && h < 370;
assign VGA_VS = v >= 245 && v < 248;
reg [1:0] vgd_sync = 0, vbd_sync = 0;
always @(posedge clk_vid) begin
	vgd_sync <= {vgd_sync[0], good_r};
	vbd_sync <= {vbd_sync[0], bad_r};
end
wire green = vgd_sync[1], red = vbd_sync[1] && !vgd_sync[1];
assign VGA_R = VGA_DE && red ? 8'hff : 8'h00;
assign VGA_G = VGA_DE && green ? 8'hff : 8'h00;
assign VGA_B = VGA_DE && !green && !red ? 8'hff : 8'h00;
endmodule

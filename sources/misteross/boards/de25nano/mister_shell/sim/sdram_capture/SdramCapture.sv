// SPDX-License-Identifier: GPL-3.0-or-later
// fes.mister-shell bench fixture: an upstream-shaped MiSTer emu whose only
// work is an SDRAM scan at 126 MHz and CAS latency 3 through the shell's read
// capture (rtl/scan.sv and sys/fes_sdram_capture.v): MiSTer's fastest SDRAM
// rate (Archie), which a controller's own registers cannot take from the
// DE25's pins (docs/de25-sdram.md). It writes and reads back the whole first
// chip, over and over, with a new pattern each time.
//
// It has upstream's hps_io, a 320x240 picture (blue until two scans have
// matched, then green; red from the first mismatch on, for good, with state
// bits in bands down the left) and a line on UART_TXD that says the first
// verdict, so the shell builds it as it would a core. It is the fixture for
// sim.py --capture and a kit test of the shell's capture, not a port. hps_io
// and the picture run on a 42 MHz output of the same PLL; the scan's verdict
// and count cross to it, and to CLK_50M for the UART, a bit at a time through
// two-register synchronisers that its reviewed constraints (fes/port.sdc) cut
// at their first register.
module emu
(
	`include "sys/emu_ports.vh"
);
assign {DDRAM_CLK, DDRAM_BURSTCNT, DDRAM_ADDR, DDRAM_DIN, DDRAM_BE, DDRAM_RD, DDRAM_WE} = '0;
assign {VIDEO_ARX, VIDEO_ARY} = {13'd4, 13'd3};
assign VGA_F1 = 1'b0;
assign {VGA_SL, VGA_SCALER, VGA_DISABLE, HDMI_FREEZE, HDMI_BLACKOUT, HDMI_BOB_DEINT} = '0;
assign {LED_USER, LED_POWER, LED_DISK, BUTTONS} = '0;
assign {AUDIO_L, AUDIO_R, AUDIO_S, AUDIO_MIX} = '0;
assign {SD_SCK, SD_MOSI, SD_CS, UART_RTS, UART_DTR, USER_OUT} = '0;
assign ADC_BUS = 'Z;

// outclk_0 is the SDRAM controller's 126 MHz, outclk_1 the capture's clock
// (the same rate, 7619 ps later: fes/sdram.toml's capture_clock), and
// outclk_2 42 MHz for hps_io and the picture.
wire clk, clk_capture, clk_sys, locked;

`include "build_id.v"
localparam CONF_STR = {"SdramCapture;;", "V,v", `BUILD_DATE};
hps_io #(.CONF_STR(CONF_STR)) hps_io
(
	.clk_sys(clk_sys),
	.HPS_BUS(HPS_BUS),
	.EXT_BUS(),
	.gamma_bus()
);

pll pll
(
	.refclk(CLK_50M),
	.rst(0),
	.outclk_0(clk),
	.outclk_1(clk_capture),
	.outclk_2(clk_sys),
	.locked(locked)
);

// The scan starts once the PLL has locked and the host has released RESET.
reg [2:0] reset_sync = 3'b111;
always @(posedge clk) reset_sync <= {reset_sync[1:0], RESET | !locked};

wire [1:0] result;
wire [7:0] scans;
scan scan
(
	.clk(clk),
	.clk_capture(clk_capture),
	.reset(reset_sync[2]),
	.result(result),
	.scans(scans),
	.SDRAM_CLK(SDRAM_CLK), .SDRAM_CKE(SDRAM_CKE), .SDRAM_A(SDRAM_A), .SDRAM_BA(SDRAM_BA),
	.SDRAM_DQ(SDRAM_DQ), .SDRAM_DQML(SDRAM_DQML), .SDRAM_DQMH(SDRAM_DQMH), .SDRAM_nCS(SDRAM_nCS),
	.SDRAM_nCAS(SDRAM_nCAS), .SDRAM_nRAS(SDRAM_nRAS), .SDRAM_nWE(SDRAM_nWE)
);

// The verdict and the low bits of the scan count, registered in the scan's
// clock before they cross, and a count that steps about twice a second.
reg        good_r = 0, bad_r = 0;
reg  [2:0] scans_r = 0;
reg [26:0] beat = 0;
always @(posedge clk) begin
	good_r <= result == 2'd1;
	bad_r <= result == 2'd2;
	scans_r <= scans[2:0];
	beat <= beat + 1'd1;
end

// The first verdict on UART_TXD, once, at 115200 baud 8N1 from CLK_50M:
// "SDRAM capture: match" or "SDRAM capture: mismatch", and a newline.
reg [1:0] good_50 = 0, bad_50 = 0;
localparam [8*24-1:0] MATCH = "SDRAM capture: match\n";  // zeros before it
localparam [8*24-1:0] MISMATCH = "SDRAM capture: mismatch\n";
reg  [8:0] baud = 0;
reg  [3:0] bit_index = 0;   // 0 idle, 1 start, 2..9 data, 10 stop
reg  [4:0] char_index = 0;
reg        printed = 0, txd = 1;
reg        said_good = 0, chosen = 0;
wire [8*24-1:0] text = said_good ? MATCH : MISMATCH;
wire [7:0] char = text[8*(23 - char_index) +: 8];
assign UART_TXD = txd;
always @(posedge CLK_50M) begin
	good_50 <= {good_50[0], good_r};
	bad_50 <= {bad_50[0], bad_r};
	if (!chosen && (good_50[1] || bad_50[1])) begin
		chosen <= 1;
		said_good <= good_50[1];
	end
	if (baud != 0) baud <= baud - 1'd1;
	else if (bit_index != 0) begin
		baud <= 9'd433;
		txd <= bit_index == 1 ? 1'b0 : bit_index == 10 ? 1'b1 : char[bit_index - 2];
		if (bit_index == 10) begin
			bit_index <= 0;
			char_index <= char_index + 1'd1;
			printed <= char == 8'h0a;
		end else bit_index <= bit_index + 1'd1;
	end else if (!printed && chosen) begin
		if (char == 0) char_index <= char_index + 1'd1;
		else bit_index <= 1;
	end
end

// 320x240 at a CE_PIXEL of CLK_VIDEO/8: 400 clocks a line, 262 lines, 50 Hz.
assign CLK_VIDEO = clk_sys;
reg [2:0] ce = 0;
reg [8:0] h = 0, v = 0;
assign CE_PIXEL = ce == 0;
always @(posedge clk_sys) begin
	ce <= ce + 1'd1;
	if (CE_PIXEL) begin
		h <= h == 399 ? 9'd0 : h + 1'd1;
		if (h == 399) v <= v == 261 ? 9'd0 : v + 1'd1;
	end
end
assign VGA_DE = h < 320 && v < 240;
assign VGA_HS = h >= 340 && h < 370;
assign VGA_VS = v >= 245 && v < 248;
// The left fifth shows six bits as bands 17 lines high, top first, white when
// set: the PLL's locked, the scan clock's count, the picture clock's own such
// count, and the scan count's low three bits (low first), which step about
// every two seconds on a kit. Each crosses into the picture's clock as a
// single bit through two registers. The rest is the verdict.
reg [24:0] vbeat = 0;
reg  [1:0] vlk_sync = 0, vcb_sync = 0, vs0_sync = 0, vs1_sync = 0, vs2_sync = 0, vgd_sync = 0, vbd_sync = 0;
always @(posedge clk_sys) begin
	vlk_sync <= {vlk_sync[0], locked};
	vcb_sync <= {vcb_sync[0], beat[26]};
	vs0_sync <= {vs0_sync[0], scans_r[0]};
	vs1_sync <= {vs1_sync[0], scans_r[1]};
	vs2_sync <= {vs2_sync[0], scans_r[2]};
	vgd_sync <= {vgd_sync[0], good_r};
	vbd_sync <= {vbd_sync[0], bad_r};
	vbeat <= vbeat + 1'd1;
end
wire       band = h < 64;
wire [5:0] vbits = {vs2_sync[1], vs1_sync[1], vs0_sync[1], vbeat[24], vcb_sync[1], vlk_sync[1]};
wire       lit = band && v / 17 < 6 && vbits[v / 17];
wire       green = vgd_sync[1], red = vbd_sync[1];
assign VGA_R = VGA_DE && (band ? lit : red) ? 8'hff : 8'h00;
assign VGA_G = VGA_DE && (band ? lit : green) ? 8'hff : 8'h00;
assign VGA_B = VGA_DE && (band ? lit : !green && !red) ? 8'hff : 8'h00;
endmodule

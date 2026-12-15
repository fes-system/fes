// SPDX-License-Identifier: GPL-3.0-or-later
// fes.mister-shell bench fixture: an upstream-shaped MiSTer emu whose only
// work is an SDRAM write/read-back through SDRAM_* (rtl/probe.sv), at 40 MHz
// and then, after it retunes its PLL through upstream's pll_cfg as NES does
// (the shell's HVIO reconfiguration bridge, K profile in
// fes/pll_reconfig_profiles.json), at 43.75 MHz. Each pass also counts its clock against CLK_50M. It has upstream's
// hps_io and a 320x240 picture that shows the result (blue running, green
// both passes matched at their expected rates, red a mismatch or a rate
// outside 1000 ppm of the setting's), so the shell builds it as it would a
// core. It is the fixture for sim.py --sdram and a
// diagnostic build of the SDRAM pins, not a port. Its clock crossings with
// CLK_50M are cut in its reviewed constraints, as upstream cuts CLK_50M from
// a core's clocks: config/port-sdc/mister.sdram-probe.sdc. It never refreshes after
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
assign {SD_SCK, SD_MOSI, SD_CS, UART_RTS, UART_TXD, UART_DTR, USER_OUT} = '0;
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

wire clk, clk_vid, locked;
wire [63:0] reconfig_to_pll, reconfig_from_pll;
pll pll
(
	.refclk(CLK_50M),
	.rst(0),
	.outclk_0(clk),
	.outclk_1(clk_vid),   // TEST: the picture's clock, a counter the retune leaves alone
	.locked(locked),
	.reconfig_to_pll(reconfig_to_pll),
	.reconfig_from_pll(reconfig_from_pll)
);

// After the first pass, NES's pll_cfg sequence (mode 0, K, start) on CLK_50M,
// each write held while pll_cfg holds waitrequest: in waitrequest mode it
// holds the start until the PLL has its new setting. The probe then restarts
// for its second pass (a retune that changes only C keeps lock).
wire        cfg_waitrequest;
reg         cfg_write = 0;
reg   [5:0] cfg_address = 0;
reg  [31:0] cfg_data = 0;
reg         cfg_read = 0;
wire [31:0] cfg_rdata;
pll_cfg pll_cfg
(
	.mgmt_clk(clk_vid),   // TEST: clocked like clktest's DPS, from an output of the PLL itself
	.mgmt_reset(0),
	.mgmt_waitrequest(cfg_waitrequest),
	.mgmt_read(cfg_read),     // TEST: reads back the words the bridge read from the PLL
	.mgmt_readdata(cfg_rdata),
	.mgmt_write(cfg_write),
	.mgmt_address(cfg_address),
	.mgmt_writedata(cfg_data),
	.reconfig_to_pll(reconfig_to_pll),
	.reconfig_from_pll(reconfig_from_pll)
);

reg [1:0] passed_sync = 0;  // the first pass's result and rate, into CLK_50M
reg       rate_done /*verilator public_flat_rd*/ = 0;
reg       retuned /*verilator public_flat_rd*/ = 0;
// TEST: no retune at all. Every 2^20 clk_vid cycles the probe reads one of
// the bridge's init words (N, M, C0, C1, init_done) through pll_cfg's read port.
reg [31:0] rb [0:4];
reg [19:0] rb_tick = 0;
reg  [2:0] rb_idx = 0;
always @(posedge clk_vid) begin
	passed_sync <= {passed_sync[0], result == 2'd1 && rate_done};
	rb_tick <= rb_tick + 1'd1;
	cfg_read <= 0;
	if (rb_tick == 0) begin
		cfg_address <= rb_idx == 4 ? 6'h34 : 6'h30 + rb_idx;
		cfg_read <= 1;
	end else if (cfg_read) begin
		rb[rb_idx] <= cfg_rdata;
		rb_idx <= rb_idx == 4 ? 3'd0 : rb_idx + 1'd1;
	end
end
reg [1:0] retuned_sync = 0;  // into the probe's clock
reg [7:0] restart = 0;       // the second pass's reset, long enough for CLK_50M to see
always @(posedge clk) begin
	retuned_sync <= {retuned_sync[0], retuned};
	if (retuned_sync[1] && restart == 0) restart <= 8'd1;
	else if (restart != 0 && restart != 8'hff) restart <= restart + 1'd1;
end
wire restarting = restart != 0 && restart != 8'hff;

wire [1:0] result;
probe probe
(
	.result(result),
	.clk(clk),
	.reset(RESET | !locked | restarting),
	.SDRAM_CLK(SDRAM_CLK), .SDRAM_CKE(SDRAM_CKE), .SDRAM_A(SDRAM_A), .SDRAM_BA(SDRAM_BA),
	.SDRAM_DQ(SDRAM_DQ), .SDRAM_DQML(SDRAM_DQML), .SDRAM_DQMH(SDRAM_DQMH), .SDRAM_nCS(SDRAM_nCS),
	.SDRAM_nCAS(SDRAM_nCAS), .SDRAM_nRAS(SDRAM_nRAS), .SDRAM_nWE(SDRAM_nWE)
);
// 320x240 at a CE_PIXEL of CLK/8: 400 clocks a line, 262 lines.
assign CLK_VIDEO = clk_vid;
reg [2:0] ce = 0;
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
// Each pass's clock rate: the probe's clock cycles while CLK_50M holds a gate
// open for 5000 cycles (100 us) once the PLL is locked and the core out of reset. 40 MHz counts 4000,
// 43.75 MHz 4375; the two-register crossing costs at most two. The bench's
// stand-in pll passes CLK_50M through, so there both passes count 5000.
`ifdef VERILATOR
localparam [12:0] RATE0 = 13'd5000, RATE1 = 13'd5000;
`else
localparam [12:0] RATE0 = 13'd4000, RATE1 = 13'd4286;
`endif
reg        running = 0;  // locked and out of reset, in the probe's clock
always @(posedge clk) running <= locked && !RESET && !restarting;
reg  [1:0] locked_50 = 0;
reg [12:0] gate_count = 0;
reg        gate = 0, gated = 0;
always @(posedge CLK_50M) begin
	locked_50 <= {locked_50[0], running};
	if (!locked_50[1]) begin
		gate <= 0; gated <= 0; gate_count <= 0;
	end else if (!gated) begin
		gate <= 1;
		gate_count <= gate_count + 1'd1;
		if (gate_count == 13'd4999) begin gate <= 0; gated <= 1; end
	end
end
reg  [2:0] gate_sync = 0;
reg [12:0] rate /*verilator public_flat_rd*/ = 0;
reg        rate0_ok /*verilator public_flat_rd*/ = 0, rate0_bad = 0;
reg        second = 0;  // this pass follows the retune: set as the restart (or a lock drop) resets it
wire [12:0] expected = second ? RATE1 : RATE0;
wire       rate_ok = rate_done && rate + 13'd5 >= expected && rate <= expected + 13'd5;
always @(posedge clk) begin
	gate_sync <= {gate_sync[1:0], gate};
	if (RESET || !locked || restarting) begin
		rate <= 0; rate_done <= 0; second <= retuned_sync[1];
	end else begin
		if (gate_sync[1]) rate <= rate + 1'd1;
		if (gate_sync[2] && !gate_sync[1]) rate_done <= 1;
	end
	if (rate_done && !second) begin rate0_ok <= rate_ok; rate0_bad <= !rate_ok; end
end
wire rate_bad = rate0_bad || (rate_done && second && !rate_ok);
wire done = result == 2'd1 && second && locked && rate0_ok && rate_ok;
// The left fifth shows fourteen state bits as bands 17 lines high, top first,
// white when set: locked, RESET, pass matched, mismatch, rate counted, first
// rate right, retune acknowledged, second pass, pll_cfg holding waitrequest,
// the retune sequence's state (three bits, low first; the last four from
// CLK_50M through two registers each), and two bits of a count that steps
// about every 0.84 s while the probe's clock runs.
reg [26:0] beat = 0;
always @(posedge clk) beat <= beat + 1'd1;
// TEST: the picture shows five rows of 32 cells, MSB left, white when set:
// the bridge's init words N, M, C0, C1, then {init_done}; a sixth row shows
// locked, the core beat, the picture's own beat and the first pass in cells 0..3.
reg [1:0] vlk_sync = 0, vcb_sync = 0;
reg [25:0] vbeat = 0;
always @(posedge clk_vid) begin
	vlk_sync <= {vlk_sync[0], locked};
	vcb_sync <= {vcb_sync[0], beat[25]};
	vbeat <= vbeat + 1'd1;
end
wire [2:0]  row  = v / 9'd40;
wire [4:0]  col  = 5'd31 - h / 9'd10;
wire [31:0] word = row == 5 ? {28'd0, passed_sync[1], vbeat[25], vcb_sync[1], vlk_sync[1]} : rb[row];
wire        cbox = h < 320 && v < 240 && (h % 9'd10) != 9 && (v % 9'd40) < 36;
wire        lit  = cbox && word[col];
assign VGA_R = VGA_DE && lit ? 8'hff : 8'h00;
assign VGA_G = VGA_DE && lit ? 8'hff : 8'h00;
assign VGA_B = VGA_DE && (lit || cbox) ? 8'hff : 8'h00;
endmodule

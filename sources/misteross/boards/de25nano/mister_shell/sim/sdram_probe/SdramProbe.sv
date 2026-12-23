// SPDX-License-Identifier: GPL-3.0-or-later
// fes.mister-shell bench fixture: an upstream-shaped MiSTer emu whose only
// work is an SDRAM write/read-back through SDRAM_* (rtl/probe.sv), at 40 MHz
// and then, after it retunes its PLL through upstream's pll_cfg as NES does
// (the shell's HVIO reconfiguration bridge, K profile in
// fes/pll_reconfig_profiles.json: M 12 -> 13, so a reset and recalibration),
// at 43.33 MHz. Each pass also counts its clock against CLK_50M. It has
// upstream's hps_io, a 320x240 picture (blue running, green both passes
// matched at their expected rates, red a mismatch or a rate off its setting,
// with state bits in bands down the left) and a line on UART_TXD that says
// the verdict, so the shell builds it as it would a core. It is the fixture
// for sim.py --sdram and a diagnostic build of the SDRAM pins and the PLL
// retune, not a port. Its clock crossings are cut in its reviewed
// constraints, as upstream cuts CLK_50M from a core's clocks:
// its fes/port.sdc. Each pass refreshes only twice:
// its SDRAM work takes well under a millisecond.
module emu
(
	`include "sys/emu_ports.vh"
);
assign {DDRAM_CLK, DDRAM_BURSTCNT, DDRAM_ADDR, DDRAM_DIN, DDRAM_BE, DDRAM_RD, DDRAM_WE} = '0;
assign {VIDEO_ARX, VIDEO_ARY} = {13'd4, 13'd3};
assign VGA_F1 = 1'b0;
assign {VGA_SL, VGA_SCALER, VGA_DISABLE, HDMI_FREEZE, HDMI_BLACKOUT, HDMI_BOB_DEINT} = '0;
assign {LED_USER, LED_POWER, LED_DISK, BUTTONS} = '0;
`ifdef VERILATOR
// For sdram_tb.cpp: offset-binary +16384 left and -4096 right, stepping
// through the four AUDIO_MIX settings, each held until the shell's low-pass
// filter has settled.
reg [13:0] mix_step = 0;
always @(posedge clk) mix_step <= mix_step + 1'd1;
assign {AUDIO_L, AUDIO_R, AUDIO_S, AUDIO_MIX} = {16'hc000, 16'h7000, 1'b0, mix_step[13:12]};
`else
assign {AUDIO_L, AUDIO_R, AUDIO_S, AUDIO_MIX} = '0;
`endif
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

// outclk_0 is the probe's clock; outclk_1 (40 MHz, then 40.625 MHz) is the
// picture's, so the picture keeps showing state while the probe restarts.
wire clk, clk_vid, locked;
wire [63:0] reconfig_to_pll, reconfig_from_pll;
pll pll
(
	.refclk(CLK_50M),
	.rst(0),
	.outclk_0(clk),
	.outclk_1(clk_vid),
	.locked(locked),
	.reconfig_to_pll(reconfig_to_pll),
	.reconfig_from_pll(reconfig_from_pll)
);

// After the first pass, NES's pll_cfg sequence (mode 0, K, start) on CLK_50M,
// each write held while pll_cfg holds waitrequest: in waitrequest mode it
// holds the start until the PLL has relocked at its new setting. The probe
// then restarts for its second pass.
wire        cfg_waitrequest;
reg         cfg_write = 0;
reg   [5:0] cfg_address = 0;
reg  [31:0] cfg_data = 0;
pll_cfg pll_cfg
(
	.mgmt_clk(CLK_50M),
	.mgmt_reset(0),
	.mgmt_waitrequest(cfg_waitrequest),
	.mgmt_read(0),
	.mgmt_readdata(),
	.mgmt_write(cfg_write),
	.mgmt_address(cfg_address),
	.mgmt_writedata(cfg_data),
	.reconfig_to_pll(reconfig_to_pll),
	.reconfig_from_pll(reconfig_from_pll)
);

reg [1:0] passed_sync = 0;  // the first pass's result and rate, into CLK_50M
reg       rate_done /*verilator public_flat_rd*/ = 0;
reg       retuned /*verilator public_flat_rd*/ = 0;
reg [2:0] cfg_state = 0;
// On a kit the retune waits about ten seconds after the first pass, and three
// seconds before each pll_cfg write (the start about 20 s after RUN, before
// the kit test's frame grabs), so a captured frame shows how far it got.
`ifdef VERILATOR
localparam HOLD = 30'd64, GAP = 30'd16;
`else
localparam HOLD = 30'd536870912, GAP = 30'd150000000;
`endif
reg [29:0] hold = 0;
wire       gap_over = hold == HOLD + GAP;
always @(posedge CLK_50M) begin
	passed_sync <= {passed_sync[0], result == 2'd1 && rate_done};
	if (cfg_write) begin
		if (!cfg_waitrequest) begin
			cfg_write <= 0;
			if (cfg_state == 4) retuned <= 1;
		end
	end else case (cfg_state)
		0: if (passed_sync[1]) begin
			hold <= hold + 1'd1;
			if (hold == HOLD) cfg_state <= 1;
		end
		1: if (gap_over) begin hold <= HOLD; cfg_address <= 0; cfg_data <= 0; cfg_write <= 1; cfg_state <= 2; end
		   else hold <= hold + 1'd1;
		2: if (gap_over) begin hold <= HOLD; cfg_address <= 7; cfg_data <= 32'd3221225472; cfg_write <= 1; cfg_state <= 3; end
		   else hold <= hold + 1'd1;
		3: if (gap_over) begin cfg_address <= 2; cfg_data <= 0; cfg_write <= 1; cfg_state <= 4; end
		   else hold <= hold + 1'd1;
		default: ;
	endcase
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

// Each pass's clock rate: the probe's clock cycles while CLK_50M holds a gate
// open for 5000 cycles (100 us) once the PLL is locked and the core out of
// reset. 40 MHz counts 4000, 43.33 MHz 4333; the two-register crossing costs
// at most two. The bench's stand-in pll passes CLK_50M through, so there both
// passes count 5000.
`ifdef VERILATOR
localparam [12:0] RATE0 = 13'd5000, RATE1 = 13'd5000;
`else
localparam [12:0] RATE0 = 13'd4000, RATE1 = 13'd4333;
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
// The verdict, registered in the probe's clock before it crosses: good when
// both passes matched at their rates, bad on a mismatch or a rate off.
reg  good_r = 0, bad_r = 0;
always @(posedge clk) begin good_r <= done; bad_r <= rate_bad || result == 2'd2; end

// The verdict on UART_TXD, once, at 115200 baud 8N1 from CLK_50M (shell 1.2):
// "SDRAM probe: match" or "SDRAM probe: mismatch", and a newline.
reg [1:0] good_50 = 0, bad_50 = 0;
localparam [8*22-1:0] MATCH = "SDRAM probe: match\n";  // zeros before it
localparam [8*22-1:0] MISMATCH = "SDRAM probe: mismatch\n";
reg  [8:0] baud = 0;
reg  [3:0] bit_index = 0;   // 0 idle, 1 start, 2..9 data, 10 stop
reg  [4:0] char_index = 0;
reg        printed = 0, txd = 1;
wire [8*22-1:0] text = good_50[1] ? MATCH : MISMATCH;
wire [7:0] char = text[8*(21 - char_index) +: 8];
assign UART_TXD = txd;
always @(posedge CLK_50M) begin
	good_50 <= {good_50[0], good_r};
	bad_50 <= {bad_50[0], bad_r};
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
		if (char == 0) char_index <= char_index + 1'd1;
		else bit_index <= 1;
	end
end

// 320x240 at a CE_PIXEL of CLK_VIDEO/8: 400 clocks a line, 262 lines.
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
// The left fifth shows six bits as bands 17 lines high, top first, white when
// set: the PLL's locked, a probe-clock count that steps about every 0.78 s,
// the picture clock's own such count, and the retune sequence's state (three
// bits, low first). Each crosses into the picture's clock as a single bit
// through two registers. The rest is the verdict.
reg [26:0] beat = 0;
always @(posedge clk) beat <= beat + 1'd1;
reg [25:0] vbeat = 0;
reg  [1:0] vlk_sync = 0, vcb_sync = 0, vs0_sync = 0, vs1_sync = 0, vs2_sync = 0, vgd_sync = 0, vbd_sync = 0;
always @(posedge clk_vid) begin
	vlk_sync <= {vlk_sync[0], locked};
	vcb_sync <= {vcb_sync[0], beat[25]};
	vs0_sync <= {vs0_sync[0], cfg_state[0]};
	vs1_sync <= {vs1_sync[0], cfg_state[1]};
	vs2_sync <= {vs2_sync[0], cfg_state[2]};
	vgd_sync <= {vgd_sync[0], good_r};
	vbd_sync <= {vbd_sync[0], bad_r};
	vbeat <= vbeat + 1'd1;
end
wire       band = h < 64;
wire [5:0] vbits = {vs2_sync[1], vs1_sync[1], vs0_sync[1], vbeat[25], vcb_sync[1], vlk_sync[1]};
wire       lit = band && v / 17 < 6 && vbits[v / 17];
wire       green = vgd_sync[1], red = vbd_sync[1] && !vgd_sync[1];
assign VGA_R = VGA_DE && (band ? lit : red) ? 8'hff : 8'h00;
assign VGA_G = VGA_DE && (band ? lit : green) ? 8'hff : 8'h00;
assign VGA_B = VGA_DE && (band ? lit : !green && !red) ? 8'hff : 8'h00;
endmodule

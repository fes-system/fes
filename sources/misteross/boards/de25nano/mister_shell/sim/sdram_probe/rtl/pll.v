// SPDX-License-Identifier: GPL-3.0-or-later
// The fixture's PLL, in upstream's generated shape: one output, retuned through sys/pll_cfg.
module pll (
	input  wire        refclk,
	input  wire        rst,
	output wire        outclk_0,
	output wire        outclk_1,
	output wire        locked,
	input  wire [63:0] reconfig_to_pll,
	output wire [63:0] reconfig_from_pll
);
	pll_0002 pll_inst (.refclk(refclk), .rst(rst), .outclk_0(outclk_0), .outclk_1(outclk_1), .locked(locked),
	                   .reconfig_to_pll(reconfig_to_pll), .reconfig_from_pll(reconfig_from_pll));
endmodule

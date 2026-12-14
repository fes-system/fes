// SPDX-License-Identifier: GPL-3.0-or-later
// The bench's core PLL: NES_MiSTer's module pll ports.
module pll (
	input  wire        refclk,
	input  wire        rst,
	output wire        outclk_0,
	output wire        outclk_1,
	output wire        outclk_2,
	output wire        locked,
	input  wire [63:0] reconfig_to_pll,
	output wire [63:0] reconfig_from_pll
);
endmodule

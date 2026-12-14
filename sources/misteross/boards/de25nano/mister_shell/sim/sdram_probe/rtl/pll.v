// SPDX-License-Identifier: GPL-3.0-or-later
// The fixture's PLL, in upstream's generated shape: one 50 MHz output, as the bench runs it.
module pll (
	input  wire refclk,
	input  wire rst,
	output wire outclk_0,
	output wire locked
);
	pll_0002 pll_inst (.refclk(refclk), .rst(rst), .outclk_0(outclk_0), .locked(locked));
endmodule

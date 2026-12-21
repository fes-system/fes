// SPDX-License-Identifier: GPL-3.0-or-later
// The DDRAM probe's PLL, in upstream's generated shape: DDRAM_CLK and the picture's clock.
module pll (
	input  wire        refclk,
	input  wire        rst,
	output wire        outclk_0,
	output wire        outclk_1,
	output wire        locked
);
	pll_0002 pll_inst (.refclk(refclk), .rst(rst), .outclk_0(outclk_0), .outclk_1(outclk_1), .locked(locked));
endmodule

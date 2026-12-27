// SPDX-License-Identifier: GPL-2.0-or-later
// The FES DE25 shell replaces this single reference PLL at elaboration.
module pll (input wire refclk, input wire rst, output wire outclk_0, output wire locked);
    pll_0002 source (.refclk(refclk), .rst(rst), .outclk(outclk_0), .locked(locked));
endmodule

// SPDX-License-Identifier: GPL-2.0-or-later
// Controllable digital boundaries only: no analog PLL, sector or I2C model.
module sys_pll(input wire refclk, rst, output reg outclk_0 = 0, output reg locked = 0);
endmodule
module agilex_reset_release(output reg ninit_done = 1);
endmodule

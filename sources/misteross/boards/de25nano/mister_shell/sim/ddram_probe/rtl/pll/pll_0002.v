// SPDX-License-Identifier: GPL-3.0-or-later
// The DDRAM probe's PLL settings: integer, N bypassed, M 12 (a 600 MHz VCO),
// C 8: 75 MHz for DDRAM_CLK, above PSX's 67.7376 MHz; C 24: 25 MHz for the
// picture.
`timescale 1ns/10ps
module pll_0002 (
	input  wire        refclk,
	input  wire        rst,
	output wire        outclk_0,
	output wire        outclk_1,
	output wire        locked
);
	altera_pll #(
		.fractional_vco_multiplier("false"),
		.reference_clock_frequency("50.0 MHz"),
		.operation_mode("direct"),
		.number_of_clocks(2),
		.output_clock_frequency0("75.000000 MHz"),
		.phase_shift0("0 ps"),
		.duty_cycle0(50),
		.output_clock_frequency1("25.000000 MHz"),
		.phase_shift1("0 ps"),
		.duty_cycle1(50),
		.pll_type("General"),
		.pll_subtype("General"),
		.m_cnt_hi_div(6),
		.m_cnt_lo_div(6),
		.n_cnt_hi_div(256),
		.n_cnt_lo_div(256),
		.m_cnt_bypass_en("false"),
		.n_cnt_bypass_en("true"),
		.c_cnt_hi_div0(4),
		.c_cnt_lo_div0(4),
		.c_cnt_bypass_en0("false"),
		.c_cnt_hi_div1(12),
		.c_cnt_lo_div1(12),
		.c_cnt_bypass_en1("false")
	) altera_pll_i (
		.rst(rst),
		.outclk({outclk_1, outclk_0}),
		.locked(locked),
		.fboutclk(),
		.fbclk(1'b0),
		.refclk(refclk)
	);
endmodule

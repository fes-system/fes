// SPDX-License-Identifier: GPL-3.0-or-later
// The fixture's PLL settings: fractional, N bypassed, M 8 and K 0 (a 400 MHz
// VCO), C 10: 40 MHz. fes/pll_reconfig_profiles.json
// maps K 3221225472 (0.75 * 2**32) to 43.75 MHz beside it.
`timescale 1ns/10ps
module pll_0002 (
	input  wire        refclk,
	input  wire        rst,
	output wire        outclk_0,
	output wire        outclk_1,
	output wire        locked,
	input  wire [63:0] reconfig_to_pll,
	output wire [63:0] reconfig_from_pll
);
	altera_pll #(
		.fractional_vco_multiplier("true"),
		.reference_clock_frequency("50.0 MHz"),
		.pll_fractional_cout(32),
		.operation_mode("direct"),
		.number_of_clocks(2),
		.output_clock_frequency0("40.000000 MHz"),
		.phase_shift0("0 ps"),
		.duty_cycle0(50),
		.output_clock_frequency1("40.000000 MHz"),
		.phase_shift1("0 ps"),
		.duty_cycle1(50),
		.pll_type("General"),
		.pll_subtype("General"),
		.m_cnt_hi_div(4),
		.m_cnt_lo_div(4),
		.n_cnt_hi_div(256),
		.n_cnt_lo_div(256),
		.m_cnt_bypass_en("false"),
		.n_cnt_bypass_en("true"),
		.c_cnt_hi_div0(5),
		.c_cnt_lo_div0(5),
		.c_cnt_bypass_en0("false"),
		.c_cnt_hi_div1(5),
		.c_cnt_lo_div1(5),
		.c_cnt_bypass_en1("false"),
		.pll_fractional_division("0")
	) altera_pll_i (
		.rst(rst),
		.outclk({outclk_1, outclk_0}),
		.locked(locked),
		.reconfig_to_pll(reconfig_to_pll),
		.reconfig_from_pll(reconfig_from_pll),
		.fboutclk(),
		.fbclk(1'b0),
		.refclk(refclk)
	);
endmodule

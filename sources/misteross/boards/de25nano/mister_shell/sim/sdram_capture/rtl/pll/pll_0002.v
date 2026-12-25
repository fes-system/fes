// SPDX-License-Identifier: GPL-3.0-or-later
// The fixture's PLL settings: integer, N 1, M 63 (a 3150 MHz VCO, a multiple
// of the 50 MHz reference), C 28, 28 and 75. Output 0 is the SDRAM
// controller's 112.5 MHz. Output 1 is the capture's clock, the same rate
// 7937 ps (25 of its 28 VCO periods) later. Output 2 is 42 MHz for hps_io and
// the picture.
`timescale 1ns/10ps
module pll_0002 (
	input  wire        refclk,
	input  wire        rst,
	output wire        outclk_0,
	output wire        outclk_1,
	output wire        outclk_2,
	output wire        locked
);
	altera_pll #(
		.fractional_vco_multiplier("false"),
		.reference_clock_frequency("50.0 MHz"),
		.operation_mode("direct"),
		.number_of_clocks(3),
		.output_clock_frequency0("112.500000 MHz"),
		.phase_shift0("0 ps"),
		.duty_cycle0(50),
		.output_clock_frequency1("112.500000 MHz"),
		.phase_shift1("7937 ps"),
		.duty_cycle1(50),
		.output_clock_frequency2("42.000000 MHz"),
		.phase_shift2("0 ps"),
		.duty_cycle2(50),
		.pll_type("General"),
		.pll_subtype("General")
	) altera_pll_i (
		.rst(rst),
		.outclk({outclk_2, outclk_1, outclk_0}),
		.locked(locked),
		.fboutclk(),
		.fbclk(1'b0),
		.refclk(refclk)
	);
endmodule

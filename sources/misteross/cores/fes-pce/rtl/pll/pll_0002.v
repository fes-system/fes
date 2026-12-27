// SPDX-License-Identifier: GPL-2.0-or-later
// NTSC master * 2. One output driven directly from the 50 MHz crystal.
module pll_0002(input wire refclk, input wire rst, output wire outclk, output wire locked);
    altera_pll #(
        .reference_clock_frequency("50 MHz"),
        .number_of_clocks(1),
        .output_clock_frequency0("42.954545 MHz"),
        .phase_shift0("0 ps"),
        .duty_cycle0(50)
    ) source (.refclk(refclk), .rst(rst), .outclk(outclk), .locked(locked));
endmodule

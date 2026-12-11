// SPDX-License-Identifier: GPL-3.0-or-later
// Simulation stand-ins for the vendor cells a MiSTer core names. The shell's
// generated `pll` passes CLK_50M through: the bench checks protocol and
// picture shape, not the core's clock rates.
module pll (
    input  wire refclk,
    input  wire permit_cal,
    input  wire rst,
    output wire outclk_0,
    output wire locked
);
    assign outclk_0 = refclk;
    assign locked = !rst;
endmodule

// Cores use lcell chains as free-running ring oscillators (Template's
// noise LFSR). A zero-delay model never settles, so the bench gives each cell
// one CLK_50M register: the ring becomes a clocked shift register.
module lcell (
    input  wire in,
    output reg  out = 1'b0
);
    always @(posedge fes_de25_mister_shell.machine_clk) out <= in;
endmodule

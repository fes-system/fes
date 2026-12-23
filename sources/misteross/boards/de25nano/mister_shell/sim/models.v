// SPDX-License-Identifier: GPL-3.0-or-later
// Simulation stand-ins for the vendor cells a MiSTer core names. The shell's
// generated `pll` passes CLK_50M through: the bench checks protocol and
// picture shape, not the core's clock rates. Its pll_cfg (the shell's HVIO
// reconfiguration bridge in a build) holds a start write for 16 clocks in
// waitrequest mode, as the bridge holds it until the PLL has relocked.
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
    assign outclk_0 = refclk;
    assign outclk_1 = refclk;
    assign outclk_2 = refclk;
    assign locked = !rst;
    assign reconfig_from_pll = 64'd0;
endmodule

module pll_cfg (
    input  wire        mgmt_clk,
    input  wire        mgmt_reset,
    output wire        mgmt_waitrequest,
    input  wire        mgmt_read,
    output wire [31:0] mgmt_readdata,
    input  wire        mgmt_write,
    input  wire [5:0]  mgmt_address,
    input  wire [31:0] mgmt_writedata,
    output wire [63:0] reconfig_to_pll,
    input  wire [63:0] reconfig_from_pll
);
    reg [4:0] held = 5'd0;
    wire start = mgmt_write && mgmt_address == 6'd2;
    assign mgmt_waitrequest = start && held != 5'd16;
    assign mgmt_readdata = 32'd0;
    assign reconfig_to_pll = 64'd0;
    always @(posedge mgmt_clk) held <= start && held != 5'd16 ? held + 5'd1 : 5'd0;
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

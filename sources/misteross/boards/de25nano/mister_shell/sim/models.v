// SPDX-License-Identifier: GPL-3.0-or-later
// Simulation stand-ins for the vendor cells a MiSTer core names. The shell's
// generated `pll` passes CLK_50M through: the bench checks protocol and
// picture shape, not the core's clock rates. A retune request from the
// shell's sys/pll_cfg drops locked for 16 clocks, then is answered, as the
// shell's retune controller does (fes_mister_pll_retune.v).
module pll (
    input  wire        refclk,
    input  wire        rst,
    output wire        outclk_0,
    output wire        locked,
    input  wire [63:0] reconfig_to_pll,
    output wire [63:0] reconfig_from_pll
);
    reg answer = 1'b0;
    reg [4:0] hold = 5'd0;
    always @(posedge refclk) begin
        if (hold != 0) begin
            hold <= hold - 5'd1;
            if (hold == 5'd1) answer <= !answer;
        end else if (reconfig_to_pll[32] != answer) hold <= 5'd16;
    end
    assign outclk_0 = refclk;
    assign locked = !rst && hold == 0;
    assign reconfig_from_pll = {62'd0, locked, answer};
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

// SPDX-License-Identifier: GPL-3.0-or-later
// fes.mister-shell 1.2 bench: upstream's pll_cfg protocol into the shell's
// stand-in (sys/pll_cfg.v) and the module pll build.py generates for a
// retuned PLL (fes_mister_core_pll.v, here for port/: NES's NTSC start and
// PAL setting), with models of the per-setting IOPLLs and the clock switch.
module pll_switch_bench (
    input  wire        clk,
    input  wire        mgmt_write,
    input  wire [5:0]  mgmt_address,
    input  wire [31:0] mgmt_writedata,
    input  wire        mgmt_read,
    output wire        mgmt_waitrequest,
    output wire [31:0] mgmt_readdata,
    input  wire [1:0]  pll_locked,
    output wire [1:0]  select,
    output wire        locked,
    output wire [2:0]  outclk,
    output wire        gated
);
    wire [63:0] to_pll, from_pll;
    pll_cfg cfg (
        .mgmt_clk(clk), .mgmt_reset(1'b0), .mgmt_waitrequest(mgmt_waitrequest),
        .mgmt_read(mgmt_read), .mgmt_write(mgmt_write), .mgmt_readdata(mgmt_readdata),
        .mgmt_address(mgmt_address), .mgmt_writedata(mgmt_writedata),
        .reconfig_to_pll(to_pll), .reconfig_from_pll(from_pll));
    fes_mister_core_pll core_pll (
        .refclk(clk), .rst(1'b0), .outclk_0(outclk[0]), .outclk_1(outclk[1]), .outclk_2(outclk[2]),
        .locked(locked), .reconfig_to_pll(to_pll), .reconfig_from_pll(from_pll));
    assign select = core_pll.select;
    assign gated = !core_pll.enable;
endmodule

// Each setting's IOPLL: its outputs are the reference gated to a constant
// level per setting (setting 0 high, setting 1 low), so the bench can see
// which setting a switch passes; locked is the bench's.
module fes_mister_core_pll_s0 (input wire refclk, input wire rst, output wire outclk_0, output wire outclk_1,
                               output wire outclk_2, output wire locked);
    assign {outclk_0, outclk_1, outclk_2} = 3'b111;
    assign locked = pll_switch_bench.pll_locked[0];
endmodule
module fes_mister_core_pll_s1 (input wire refclk, input wire rst, output wire outclk_0, output wire outclk_1,
                               output wire outclk_2, output wire locked);
    assign {outclk_0, outclk_1, outclk_2} = 3'b000;
    assign locked = pll_switch_bench.pll_locked[1];
endmodule
// The clock switch: a mux, then a gate that holds the clock low while ena is low.
module fes_mister_core_pll_mux (input wire inclk0x, input wire inclk1x, input wire clkselect, input wire ena,
                                output wire outclk);
    assign outclk = ena && (clkselect ? inclk1x : inclk0x);
endmodule

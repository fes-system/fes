// Board simulation supplies the 100 MHz waveform directly.
module fes_tmu_pll(input wire refclk, rst, output wire outclk_0, outclk_1, locked);
    assign outclk_0 = refclk;
    assign outclk_1 = refclk;
    assign locked = !rst;
endmodule

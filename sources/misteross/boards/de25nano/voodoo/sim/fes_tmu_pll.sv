// Board simulation supplies the 100 MHz waveform directly.
module fes_tmu_pll(input wire refclk, rst, output wire outclk_0, outclk_1, outclk_2, locked);
    assign outclk_0 = refclk;
    assign outclk_1 = refclk;
    // Board smoke exercises the asynchronous CPU path, not its throughput.
    assign outclk_2 = refclk;
    assign locked = !rst;
endmodule

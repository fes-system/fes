// Functional test model only. The physical PLL is generated from Terasic IP.
module av_pll (
    input wire refclk, rst,
    output logic outclk_0 = 0, locked = 0
);
    logic first_edge = 0;
    time last_reference;
    always @(posedge refclk) begin
        if (rst) begin
            locked <= 0;
            first_edge <= 0;
        end else begin
            if (first_edge)
                assert ($time - last_reference == 20000) else $fatal(1, "AICA PLL test reference is not 50 MHz");
            last_reference <= $time;
            locked <= first_edge;
            first_edge <= 1;
        end
    end
    // 50 MHz × 58 / 236, rounded to the closest half period in ps.
    always #40690 outclk_0 = ~outclk_0;
endmodule

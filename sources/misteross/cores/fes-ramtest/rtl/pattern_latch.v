// SPDX-License-Identifier: GPL-2.0-or-later
// Keep the pattern counts on screen once the scan has finished.
// mem_channel raises pass/fail and the total one cycle before the last
// pattern_errors increment, so this copy waits one extra clock. Copying on
// the pass/fail edge drops a mismatch on the final word and the total is
// then one higher than the pattern table.
module pattern_latch (
    input wire clk,
    input wire reset,
    input wire pass,
    input wire fail,
    input wire [191:0] counts,
    output reg [191:0] latched = 192'd0,
    output reg ok = 1'b0
);
    reg seen = 1'b0;
    reg hold = 1'b0;

    always @(posedge clk) begin
        if (reset) begin
            seen <= 1'b0;
            hold <= 1'b0;
        end else if (hold) begin
            hold <= 1'b0;
            seen <= 1'b1;
            latched <= counts;
            ok <= 1'b1;
        end else if ((pass || fail) && !seen)
            hold <= 1'b1;
    end
endmodule

// SPDX-License-Identifier: GPL-3.0-or-later
// A byte FIFO for the MPEG-1 decoder's stream buffer: DEPTH bytes in a
// memory read a clock after it is asked (block RAM), one byte held out.
module cdi_fmv_fifo #(
    parameter int DEPTH_LOG2 = 17
) (
    input  logic       clk,
    input  logic       reset,                // or a flush: empty
    input  logic       in_valid,
    output logic       in_ready,
    input  logic [7:0] in_data,
    output logic       out_valid,
    input  logic       out_ready,
    output logic [7:0] out_data
);
    logic [7:0] mem [2 ** DEPTH_LOG2];
    logic [DEPTH_LOG2:0] wp, rp;
    logic [DEPTH_LOG2:0] used;
    assign used = wp - rp;
    assign in_ready = used < (DEPTH_LOG2 + 1)'(2 ** DEPTH_LOG2);
    logic take;
    assign take = used != '0 && (!out_valid || out_ready);
    always_ff @(posedge clk) begin
        if (in_valid && in_ready) mem[wp[DEPTH_LOG2 - 1:0]] <= in_data;
        if (take) out_data <= mem[rp[DEPTH_LOG2 - 1:0]];
    end
    always_ff @(posedge clk) begin
        if (in_valid && in_ready) wp <= wp + 1'b1;
        if (take) begin rp <= rp + 1'b1; out_valid <= 1'b1; end
        else if (out_ready) out_valid <= 1'b0;
        if (reset) begin wp <= '0; rp <= '0; out_valid <= 1'b0; end
    end
endmodule

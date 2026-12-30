// Two registers isolate the upstream ready path from downstream stalls.
// While the head is blocked the second register absorbs one more transfer.
module fes_sst1_slice #(parameter int WIDTH=1) (
    input logic clk, reset, in_valid, out_ready,
    input logic [WIDTH-1:0] in_data,
    output logic in_ready, out_valid,
    output logic [WIDTH-1:0] out_data
);
    logic full;
    logic [WIDTH-1:0] tail;
    assign in_ready = !full;
    always_ff @(posedge clk) begin
        if (reset) begin
            full <= 0;
            out_valid <= 0;
        end else if (!out_valid || out_ready) begin
            out_data <= full ? tail : in_data;
            out_valid <= full || in_valid;
            full <= 0;
        end else if (in_valid && !full) begin
            tail <= in_data;
            full <= 1;
        end
    end
endmodule

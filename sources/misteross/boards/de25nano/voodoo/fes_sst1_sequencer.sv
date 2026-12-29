// Shared by the fixed Quartus ROM and the managed board's cartridge RAM.
// The source must register the indexed word on fetch and hold it otherwise.
module fes_sst1_sequencer #(
    parameter int INDEX_BITS = 13
) (
    input  logic clk, reset,
    input  logic [13:0] length,
    input  logic busy, failed,
    output logic fetch,
    output logic [INDEX_BITS-1:0] index,
    output logic host_valid,
    input  logic host_ready,
    output logic done
);
    logic [13:0] next_word;
    logic valid;
    assign index = next_word[INDEX_BITS-1:0];
    assign host_valid = valid && !reset && !failed;
    assign done = !reset && !failed && length != 0 && next_word == length && !valid && !busy;

    // Refill the output register on the same edge that accepts its previous
    // value. Hold it through a full FIFO or an uncalibrated memory interface.
    assign fetch = (!valid || host_ready) && next_word < length && !failed && !reset;
    always_ff @(posedge clk) begin
        if (reset) begin
            next_word <= 0;
            valid <= 0;
        end else if (fetch) begin
            next_word <= next_word + 1'b1;
            valid <= 1;
        end else if (host_ready) valid <= 0;
    end
endmodule

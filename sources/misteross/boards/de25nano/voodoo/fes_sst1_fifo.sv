// The card sees posted 32-bit writes at byte offsets within its 16 MiB BAR.
// A replay source, an HPS bridge and a guest PCI decoder use the same port.
// The registered head counts towards the 64 entries. No RAM read on empty,
// including the first cycle after pushing into an empty queue.
module fes_sst1_fifo (
    input  logic clk, reset,
    input  logic in_valid,
    output logic in_ready,
    input  logic [23:0] in_addr,
    input  logic [1:0] in_halves,
    input  logic [31:0] in_data,
    output logic out_valid,
    input  logic out_ready,
    output logic [23:0] out_addr,
    output logic [1:0] out_halves,
    output logic [31:0] out_data,
    output logic [6:0] used
);
    logic [57:0] ram [64];
    logic [5:0] rd, wr;
    logic head;
    assign in_ready = !reset && used < 64;
    assign out_valid = !reset && head;
    wire push = in_valid && in_ready;
    wire pop = out_valid && out_ready;
    wire fetch = (!head || pop) && used > {6'b0, head};

    always_ff @(posedge clk) begin
        if (push) ram[wr] <= {in_halves, in_addr, in_data};
        if (fetch) {out_halves, out_addr, out_data} <= ram[rd];
        if (reset) begin
            rd <= 0;
            wr <= 0;
            used <= 0;
            head <= 0;
        end else begin
            if (push) wr <= wr + 1'b1;
            if (fetch) rd <= rd + 1'b1;
            if (fetch || pop) head <= fetch;
            if (push != pop) used <= push ? used + 1'b1 : used - 1'b1;
        end
    end
endmodule

// Local backing for the two tables on Holly's PVR memory port.
module fes_dreamcast_pvr_tables (
    input  logic clk, reset, valid, write,
    input  logic [28:2] address,
    input  logic [3:0] mask,
    input  logic [31:0] wdata,
    output logic selected, ready,
    output logic [31:0] rdata
);
    logic [3:0][7:0] entries [0:1151];
    logic fog, pending, request;
    logic [10:0] word_index;
    logic [3:0] write_lanes;

    assign fog = address[28:9] == 20'h02fc1;
    assign selected = fog || address[28:12] == 17'h005f9;
    assign word_index = fog ? {4'b1000, address[8:2]} : {1'b0, address[11:2]};
    assign request = valid && selected && !reset;
    assign ready = request && pending;
    assign write_lanes = ready && write ? mask & (fog ? 4'b0011 : 4'b1111) : 4'b0;

    // The configuration image initializes both tables. Guest reset only
    // cancels the handshake, so it leaves stored entries available to read.
    initial begin
        for (int word = 0; word < 1152; word++)
            entries[word] = '0;
    end

    always_ff @(posedge clk) begin
        pending <= request && !pending;
        if (request && !pending && !write)
            rdata <= entries[word_index];
        for (int lane = 0; lane < 4; lane++) begin
            if (write_lanes[lane])
                entries[word_index][lane] <= wdata[8 * lane +: 8];
        end
    end
endmodule

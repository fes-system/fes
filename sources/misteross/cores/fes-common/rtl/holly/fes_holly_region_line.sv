// Physical 32-byte tagged lines. One read per clock can run alongside the
// binner, the AXI bus, and a fill of another entry. Track validity separately
// so a writer can retire a snoop while an unrelated response fills the RAM.
module fes_holly_region_line (
    input logic clk, reset,
    input logic fill, snoop,
    input logic [17:0] snoop_line,
    input logic [21:4] fill_line,
    input logic [22:2] read_address,
    input logic [255:0] fill_data,
    output logic hit, known, output logic [31:0] data
);
    logic [127:0] live;
    (* ramstyle = "M20K, no_rw_check" *) logic [266:0] entries [0:127];
    logic [266:0] entry_q;
    logic [6:0] index_q;
    logic readable;
    wire [6:0] read_index = read_address[10:4];
    wire [6:0] fill_index = fill_line[10:4];
    wire same_physical_write = snoop && snoop_line == read_address[21:4];
    assign known = readable && index_q == read_index;
    assign hit = known && !same_physical_write && live[read_index] &&
                 entry_q[266:256] == read_address[21:11];
    // Each pair of words in an AXI beat serves the same offset in both 0x05 banks.
    assign data = entry_q[{1'b0,read_address[3:2],read_address[22],5'b0}+:32];
    always_ff @(posedge clk) begin
        // Never consume an ambiguous read-during-write result.
        readable <= !reset && !(fill && read_index == fill_index);
        index_q <= read_index;
        entry_q <= entries[read_index];
        if (fill) entries[fill_index] <= {fill_line[21:11],fill_data};
        if (reset)
            live <= 0;
        else begin
            if (snoop) live[snoop_line[6:0]] <= 0;
            if (fill && !(snoop && snoop_line == fill_line))
                live[fill_index] <= 1;
        end
    end
endmodule

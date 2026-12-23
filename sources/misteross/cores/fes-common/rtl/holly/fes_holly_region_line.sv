// Physical 32-byte tagged lines. Cache repeat ISP reads across tiles. Payload
// and validity use separate RAMs. Interleave validity banks so a write
// can invalidate one bank while a read response fills the other.
module fes_holly_region_line (
    input logic clk, reset,
    input logic fill, snoop,
    input logic [17:0] snoop_line,
    input logic [21:4] fill_line,
    input logic [22:2] read_address,
    input logic [255:0] fill_data,
    output logic hit, known, output logic [31:0] data
);
    localparam int INDEX_BITS = 11;
    localparam int TAG_BITS = 18 - INDEX_BITS;
    typedef logic [INDEX_BITS-1:0] index_t;

    (* ramstyle = "M20K, no_rw_check" *) logic [255+TAG_BITS:0] entries [1<<INDEX_BITS];
    logic [255+TAG_BITS:0] entry_q;
    index_t index_q;
    logic [INDEX_BITS-2:0] clear_index;
    logic [1:0] live_q;
    logic readable, clearing;

    wire index_t read_index = index_t'(read_address[21:4]);
    wire index_t fill_index = index_t'(fill_line);
    wire index_t snoop_index = index_t'(snoop_line);
    // A hit requires both the registered index and tag to match the read.
    // Compare the snoop with that resident line in parallel with read decode.
    wire same_physical_write = snoop && snoop_line == {entry_q[255+TAG_BITS:256], index_q};
    wire same_slot = snoop_index == fill_index;
    wire same_bank = snoop_index[0] == fill_index[0];
    // In a one-port metadata bank, prefer a snoop over caching an
    // unrelated read response. The region word still retires normally.
    wire install = fill && !reset && !clearing &&
                   !(snoop && (snoop_line == fill_line || (same_bank && !same_slot)));
    wire invalidate = !reset && snoop && !(install && same_slot);

    // Serve authoritative external reads during reset recovery. Clear only
    // the validity banks in parallel, with fills disabled.
    assign known = !reset && (clearing || (readable && index_q == read_index));
    assign hit = known && !clearing && !same_physical_write && live_q[index_q[0]] &&
                 entry_q[255+TAG_BITS:256] == read_address[21:4+INDEX_BITS];
    // Each pair of words in an AXI beat serves the same offset in both 0x05 banks.
    assign data = entry_q[{1'b0,read_address[3:2],read_address[22],5'b0}+:32];

    always_ff @(posedge clk) begin
        if (reset) begin
            clearing <= 1;
            clear_index <= 0;
        end else if (clearing) begin
            clearing <= !(&clear_index);
            clear_index <= clear_index + 1'b1;
        end

        // A write to the read index makes that cycle's read undefined.
        readable <= !reset && !clearing && !(install && read_index == fill_index) &&
                    !(invalidate && read_index == snoop_index);
        index_q <= read_index;
        entry_q <= entries[read_index];
        if (install) entries[fill_index] <= {fill_line[21:4+INDEX_BITS],fill_data};
    end

    for (genvar bank = 0; bank < 2; bank++) begin : validity
        (* ramstyle = "M20K, no_rw_check" *) logic live [1<<(INDEX_BITS-1)];
        wire install_here = install && fill_index[0] == 1'(bank);
        wire invalidate_here = invalidate && snoop_index[0] == 1'(bank);
        wire [INDEX_BITS-2:0] write_index = clearing ? clear_index :
                                           invalidate_here ? snoop_index[INDEX_BITS-1:1] :
                                                             fill_index[INDEX_BITS-1:1];
        always_ff @(posedge clk) begin
            live_q[bank] <= live[read_index[INDEX_BITS-1:1]];
            if (!reset && (clearing || invalidate_here || install_here))
                live[write_index] <= install_here;
        end
    end
endmodule

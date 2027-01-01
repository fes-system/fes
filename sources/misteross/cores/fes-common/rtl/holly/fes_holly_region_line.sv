// Cache the selected 16-byte bank of a physical 32-byte line. Payload
// and validity use separate RAMs. Interleave validity banks so a write
// can invalidate one bank while a read response fills the other.
module fes_holly_region_line (
    input logic clk, reset,
    input logic fill, snoop, advance,
    input logic [17:0] snoop_line,
    input logic [22:4] fill_line,
    input logic [22:2] read_address,
    input logic [22:4] walk_line,
    output logic walk_hit, walk_known,
    input logic [255:0] fill_data,
    output logic hit, known,
    output logic [31:0] data
);
    localparam int INDEX_BITS = 12;
    localparam int TAG_BITS = 19 - INDEX_BITS;
    // Keep the 128 KiB invalidation regions separate across VRAM halves.
    // The full line tag still guards every read. Only the validity of
    // the current resident region can affect a hit.
    localparam int LIVE_BITS = INDEX_BITS + 3;
    typedef logic [LIVE_BITS-1:0] index_t;
    typedef logic [INDEX_BITS-1:0] slot_t;

    // Two 2048-deep halves use thirteen 10-bit blocks apiece. The
    // remaining five tag bits share the row of the delayed valid flag.
    (* ramstyle = "M20K, no_rw_check" *) logic [129:0] entries [1<<INDEX_BITS];
    logic [129:0] payload_q;
    logic [1:0][4:0] tag_q;
    logic [4:0] pending_tag, held_tag;
    index_t index_q;
    wire [127+TAG_BITS:0] entry_q = {payload_q[129:128],tag_q[index_q[0]],payload_q[127:0]};
    logic [LIVE_BITS-2:0] clear_index;
    logic [1:0] live_q;
    logic readable, clearing;

    wire index_t read_index = {read_address[21], read_address[18:17], slot_t'(read_address[21:4])};
    wire slot_t slot_after = slot_t'(read_index) + 1'b1;
    wire index_t successor = {read_address[21] ^ (&read_address[20:4]),
                              read_address[18:17] + {1'b0,&read_address[16:4]}, slot_after};
    // Advance predicts a read of the following line. The full index
    // and tag are always checked against the actual next address.
    wire index_t look_index = advance ? successor : read_index;
    wire index_t fill_index = {fill_line[21], fill_line[18:17], slot_t'(fill_line)};
    wire index_t snoop_index = {snoop_line[17], snoop_line[14:13], slot_t'(snoop_line)};
    // A hit requires both the registered index and tag to match the read.
    // Compare the snoop with that resident line in parallel with read decode.
    wire same_physical_write = snoop && snoop_line == {entry_q[126+TAG_BITS:128], slot_t'(index_q)};
    wire same_slot = slot_t'(snoop_index) == slot_t'(fill_index);
    wire same_bank = snoop_index[0] == fill_index[0];
    // In a one-port metadata bank, prefer a snoop over caching an
    // unrelated read response. The region word still retires normally.
    wire install = fill && !reset && !clearing &&
                   !(snoop && (snoop_line == fill_line[21:4] || (same_bank && !same_slot)));
    wire invalidate = !reset && snoop && !(install && same_slot);

    // Serve authoritative external reads during reset recovery. Clear only
    // the validity banks in parallel, with fills disabled.
    assign known = !reset && (clearing || (readable && index_q == read_index));
    assign hit = known && !clearing && !same_physical_write && live_q[index_q[0]] &&
                 entry_q[127+TAG_BITS:128] == read_address[22:4+INDEX_BITS];
    // Both checks observe the same registered tags and live bits.
    // The arbitration check never drives a RAM port.
    wire index_t walk_index = {walk_line[21], walk_line[18:17], slot_t'(walk_line)};
    assign walk_known = !reset && (clearing || (readable && index_q == walk_index));
    assign walk_hit = walk_known && !clearing && !same_physical_write && live_q[index_q[0]] &&
                      entry_q[127+TAG_BITS:128] == walk_line[22:4+INDEX_BITS];
    // Each pair of words in an AXI beat serves the same offset in both 0x05 banks.
    wire [127:0] payload;
    for (genvar j=0; j<4; j++) begin : payload_lane
        assign payload[j*32+:32] = fill_line[22] ? fill_data[j*64+32+:32] : fill_data[j*64+:32];
    end
    assign data = entry_q[{1'b0,read_address[3:2],5'b0}+:32];

    always_ff @(posedge clk) begin
        if (reset) begin
            clearing <= 1;
            clear_index <= 0;
        end else if (clearing) begin
            clearing <= !(&clear_index);
            clear_index <= clear_index + 1'b1;
        end

        // A write to the read index makes that cycle's read undefined.
        readable <= !reset && !clearing && !(install && slot_t'(look_index) == slot_t'(fill_index)) &&
                    !(invalidate && look_index == snoop_index);
        index_q <= look_index;
        payload_q <= entries[slot_t'(look_index)];
        pending_tag <= fill_line[20:16];
        held_tag <= pending_tag;
        if (install) entries[slot_t'(fill_index)] <= {fill_line[22:21],payload};
    end

    // Each install replaces the slot and sets its validity. A displaced
    // region cannot be read again before another install. Remember just
    // the three resident index bits to decide whether a snoop kills it.
    // Snoop and install never claim the same bank on the same edge.
    for (genvar bank = 0; bank < 2; bank++) begin : validity
        localparam int ROW_BITS = INDEX_BITS-1;
        typedef logic [ROW_BITS-1:0] row_t;
        typedef logic [LIVE_BITS-INDEX_BITS-1:0] region_t;
        (* ramstyle = "M20K, no_rw_check" *) region_t resident [1<<ROW_BITS];
        (* ramstyle = "M20K, no_rw_check" *) logic [5:0] live [1<<ROW_BITS];
        wire install_here = install && fill_index[0] == 1'(bank);
        wire invalidate_here = invalidate && snoop_index[0] == 1'(bank);
        wire row_t snoop_row = snoop_index[ROW_BITS:1];
        wire row_t fill_row = fill_index[ROW_BITS:1];
        wire row_t look_row = look_index[ROW_BITS:1];

        // Commit in order one cycle after the resident lookup. A read
        // collision at the request edge already clears readable. Forward
        // a commit at the memory edge so back-to-back reads stay exact.
        logic installing, invalidating;
        row_t pending;
        region_t needed, resident_q;
        wire commit = installing || (invalidating && needed == resident_q);
        wire row_t write_index = clearing ? clear_index[ROW_BITS-1:0] : pending;
        logic [5:0] live_read;
        logic collision, held_value;
        assign live_q[bank] = collision ? held_value : live_read[5];
        assign tag_q[bank] = collision ? held_tag : live_read[4:0];
        always_ff @(posedge clk) begin
            if (install_here)
                resident[fill_row] <= fill_index[LIVE_BITS-1:INDEX_BITS];
            resident_q <= resident[snoop_row];
            needed <= snoop_index[LIVE_BITS-1:INDEX_BITS];
            pending <= invalidate_here ? snoop_row : fill_row;
            installing <= install_here;
            invalidating <= invalidate_here && !clearing;
            live_read <= live[look_row];
            collision <= commit && pending == look_row;
            held_value <= installing;
            if (!reset && (clearing || commit))
                live[write_index] <= {!clearing && installing,pending_tag};
        end
    end
endmodule

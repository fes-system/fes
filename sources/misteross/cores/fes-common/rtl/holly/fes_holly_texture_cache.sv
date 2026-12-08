// One aligned 256-bit LPDDR4 beat per line. Tags and data share a synchronous RAM.
module fes_holly_texture_cache (
    input  logic clk, reset, invalidate_all, write_valid,
    input  logic [24:2] write_word,
    input  logic [2:0] write_span,
    input  logic request_valid,
    output logic request_ready,
    input  logic [22:1] request_address,
    input  logic request_quad,
    input  logic [3:1][3:0] request_adjacent,
    output logic response_valid,
    output logic [15:0] response_data,
    output logic [3:1][15:0] response_adjacent,
    output logic read_valid,
    input  logic read_ready,
    output logic [28:0] read_address,
    input  logic [255:0] read_data
);
    localparam int INDEX_BITS = 10;
    localparam int GROUP_BITS = 8;
    localparam int GROUP_SIZE = 1 << (INDEX_BITS - GROUP_BITS);
    localparam int GROUP_BANK_BITS = GROUP_BITS - 3;
    localparam int TAG_BITS = 18 - INDEX_BITS;
    typedef enum logic [2:0] {IDLE, LOOKUP, CHECK_HIT, MISS, REFILL} state_t;
    state_t state;
    // Interleave four lines per group. A global flush clears only the group
    // flags. The first refill in a cleared group starts a fresh validity mask.
    logic [(1<<GROUP_BITS)-1:0] group_live;
    (* ramstyle = "M20K, no_rw_check" *)
    logic [GROUP_SIZE-1:0] valid_masks [1<<GROUP_BITS];
    logic [GROUP_SIZE-1:0] lookup_mask, refill_mask;
    (* ramstyle = "M20K, no_rw_check" *)
    logic [TAG_BITS+255:0] lines [1<<INDEX_BITS];
    logic [TAG_BITS+255:0] cache_line;
    logic [22:1] active_address;
    logic [INDEX_BITS-1:0] index, request_index;
    logic [15:0] fetched_texel;
    logic active_quad;
    logic [3:1][3:0] active_adjacent;
    logic [3:1][15:0] fetched_adjacent;
    logic hit, miss_invalidated, invalidated, fill, request, lookup_complete;

    // The linear aperture alternates banks every word in physical VRAM.
    wire [22:5] written_line = write_word[24] ? write_word[21:4] : write_word[22:5];
    wire unused_word_offset = &{1'b0, write_word[23], write_word[3:2]};
    // Fold line-address bits across rows so strided texture taps can coexist.
    // For a given high tag, this XOR is a one-to-one mapping of the low bits.
    function automatic logic [INDEX_BITS-1:0] line_index(input logic [22:5] line_addr);
        return INDEX_BITS'(line_addr ^ (line_addr >> 5));
    endfunction
    assign request_index = line_index(request_address[22:5]);
    assign index = line_index(active_address[22:5]);
    wire [GROUP_BITS-1:0] group_index = index[GROUP_BITS-1:0];
    wire [INDEX_BITS-GROUP_BITS-1:0] member = index[INDEX_BITS-1:GROUP_BITS];
    // A clipped framebuffer row can touch up to five consecutive
    // physical lines. A word write has span zero. Retain all other groups.
    // A write span visits only its first eight-line block and the next
    // block. Share their high hash bits instead of recomputing each line.
    wire [14:0] first_block = written_line[22:8];
    wire [14:0] next_block = first_block + 1'b1;
    wire [GROUP_BANK_BITS-1:0] first_block_bank = first_block[4:0] ^ first_block[9:5];
    wire [GROUP_BANK_BITS-1:0] next_block_bank = next_block[4:0] ^ next_block[9:5];
    wire first_bank_match = first_block_bank == group_index[GROUP_BITS-1:3];
    wire next_bank_match = next_block_bank == group_index[GROUP_BITS-1:3];
    logic [4:0][GROUP_BITS-1:0] written_groups, pending_groups;
    logic [4:0] group_matches, pending_valid, pending_matches;
    for (genvar n = 0; n < 5; ++n) begin : snoop
        wire [3:0] offset = {1'b0, written_line[7:5]} + 4'(n);
        wire [2:0] group_low = offset[2:0] ^ (offset[3] ? next_block[4:2] : first_block[4:2]);
        wire enabled;
        if (n == 0) begin : first_line
            assign enabled = 1'b1;
        end else begin : following_line
            assign enabled = write_span >= 3'(n);
        end
        assign written_groups[n] = {offset[3] ? next_block_bank : first_block_bank, group_low};
        assign group_matches[n] = enabled && group_low == group_index[2:0] &&
                                  (offset[3] ? next_bank_match : first_bank_match);
        // Keep the 256 validity-bit write decoders off the shared VRAM
        // bus. The same-cycle comparisons still reject stale hits. Also
        // treat the pending group as empty until its clear is committed.
        always_ff @(posedge clk) begin
            // A same-edge fill of a sibling installs a fresh mask that
            // already excludes the write. Keep that newly fetched line.
            pending_valid[n] <= !reset && write_valid && enabled && !(fill && group_matches[n]);
            if (write_valid)
                pending_groups[n] <= written_groups[n];
        end
        assign pending_matches[n] = pending_valid[n] && pending_groups[n] == group_index;
    end
    wire group_written = (write_valid && (|group_matches)) || (|pending_matches);
    // The local subtraction borrows exactly when the active line must be
    // in the next block. Block arithmetic wraps at the physical VRAM end.
    wire [3:0] active_offset = {1'b0, active_address[7:5]} - {1'b0, written_line[7:5]};
    wire active_block_match = active_offset[3] ? active_address[22:8] == next_block :
                                                 active_address[22:8] == first_block;
    wire line_written = active_block_match && active_offset[2:0] <= write_span && active_offset[2:0] <= 3'd4;
    assign invalidated = invalidate_all || (write_valid && line_written);

    // The XOR hash preserves the high group bits within each aligned
    // block of eight lines. A snoop spans at most five consecutive lines,
    // so clear at most two eight-bit masks, including at the VRAM wrap.
    wire [GROUP_BANK_BITS-1:0] first_bank = pending_groups[0][GROUP_BITS-1:3];
    wire [GROUP_BANK_BITS-1:0] last_bank = pending_groups[4][GROUP_BITS-1:3];
    logic [7:0] first_clear, last_clear;
    always_comb begin
        first_clear = '0;
        last_clear = '0;
        for (int n = 0; n < 5; ++n)
            if (pending_valid[n]) begin
                if (pending_groups[n][GROUP_BITS-1:3] == first_bank)
                    first_clear[pending_groups[n][2:0]] = 1'b1;
                else
                    last_clear[pending_groups[n][2:0]] = 1'b1;
            end
    end
    wire [7:0] filled_group = 8'b1 << group_index[2:0];
    for (genvar bank = 0; bank < (1 << GROUP_BANK_BITS); ++bank) begin : live_bank
        localparam logic [GROUP_BANK_BITS-1:0] BANK = GROUP_BANK_BITS'(bank);
        wire [7:0] clear_groups = ({8{first_bank == BANK}} & first_clear) |
                                  ({8{last_bank == BANK}} & last_clear);
        wire [7:0] set_group = {8{fill && group_index[GROUP_BITS-1:3] == BANK}} & filled_group;
        always_ff @(posedge clk) begin
            if (reset || invalidate_all)
                group_live[bank*8+:8] <= '0;
            else
                group_live[bank*8+:8] <= (group_live[bank*8+:8] & ~clear_groups) | set_group;
        end
    end

    // Sample the write collision and tag together before advancing the lookup FSM.
    always_ff @(posedge clk) begin
        if (state == LOOKUP)
            hit <= group_live[group_index] && lookup_mask[member] && !invalidate_all && !group_written &&
                   cache_line[TAG_BITS+255:256] == active_address[22:INDEX_BITS+5];
    end
    wire returning_hit = state == CHECK_HIT && hit && !invalidated;
    assign request_ready = !reset && (state == IDLE || returning_hit);
    assign request = request_valid && request_ready;
    assign lookup_complete = returning_hit || (state == REFILL && !invalidated);
    assign read_valid = !reset && state == MISS;
    assign read_address = {6'h08, active_address[22:5], 5'b0};
    // A write or flush can arrive while the VRAM request is outstanding.
    // Drain that response, then fetch again before returning or installing it.
    assign fill = read_valid && read_ready && !invalidated && !miss_invalidated;
    always_ff @(posedge clk) begin
        if (reset || state != MISS || read_ready)
            miss_invalidated <= 0;
        else if (invalidated)
            miss_invalidated <= 1;
    end

    always_ff @(posedge clk) begin
        if (request) begin
            cache_line <= lines[request_index];
            lookup_mask <= valid_masks[request_index[GROUP_BITS-1:0]];
        end
        if (fill)
            lines[index] <= {active_address[22:INDEX_BITS+5], read_data};
    end

    always_comb begin
        refill_mask = group_live[group_index] && !group_written ? lookup_mask : '0;
        refill_mask[member] = 1'b1;
    end
    always_ff @(posedge clk) begin
        if (fill)
            valid_masks[group_index] <= refill_mask;
    end

    // Check concurrent VRAM writes before capturing the response. The
    // sampler consumes the registered texel independently of arbitration,
    // and the cache can accept the next address as it returns a hit.
    always_ff @(posedge clk) begin
        response_valid <= !reset && lookup_complete;
        if (lookup_complete)
            response_data <= state == REFILL ? fetched_texel : cache_line[{1'b0, active_address[4:1], 4'b0}+:16];
    end

    // The other taps use the same tag, validity check and refill as tap zero.
    always_ff @(posedge clk) if (request) begin
        active_quad <= request_quad;
        active_adjacent <= request_adjacent;
    end
    for (genvar tap = 1; tap <= 3; ++tap) begin : adjacent
        wire [7:0] offset = {active_adjacent[tap], 4'b0};
        always_ff @(posedge clk) begin
            if (fill && active_quad)
                fetched_adjacent[tap] <= read_data[offset+:16];
            if (lookup_complete && active_quad)
                response_adjacent[tap] <= state == REFILL ? fetched_adjacent[tap] : cache_line[{1'b0, offset}+:16];
        end
    end

    always_ff @(posedge clk) begin
        if (reset) begin
            state <= IDLE;
        end else if (request) begin
            active_address <= request_address;
            state <= LOOKUP;
        end else begin
            case (state)
                LOOKUP: state <= CHECK_HIT;
                CHECK_HIT: state <= returning_hit ? IDLE : MISS;
                MISS: if (fill) begin
                    fetched_texel <= read_data[{active_address[4:1], 4'b0}+:16];
                    state <= REFILL;
                end
                REFILL: state <= invalidated ? MISS : IDLE;
                default: ;
            endcase
        end
    end
endmodule

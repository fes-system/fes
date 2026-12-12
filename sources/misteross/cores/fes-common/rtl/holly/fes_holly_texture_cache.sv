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
    localparam int GROUP_BITS = 7;
    localparam int MEMBER_BITS = INDEX_BITS - GROUP_BITS;
    localparam int GROUP_SIZE = 1 << MEMBER_BITS;
    localparam int TAG_BITS = 18 - INDEX_BITS;
    typedef enum logic [2:0] {IDLE, LOOKUP, CHECK_HIT, MISS, REFILL} state_t;
    state_t state;
    // A group holds one aligned block of neighbouring lines. A global
    // flush clears only its live flag. The first subsequent refill starts
    // a fresh validity mask in RAM.
    logic [(1<<GROUP_BITS)-1:0] group_live;
    (* ramstyle = "M20K, no_rw_check" *)
    logic [GROUP_SIZE-1:0] valid_masks [1<<GROUP_BITS];
    logic [GROUP_SIZE-1:0] lookup_mask, refill_mask;
    (* ramstyle = "M20K, no_rw_check" *)
    logic [TAG_BITS+255:0] lines [1<<INDEX_BITS];
    logic [TAG_BITS+255:0] cache_line;
    logic [22:1] active_address;
    logic [INDEX_BITS-1:0] index, request_index;
    logic active_quad;
    logic [3:1][3:0] active_adjacent;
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
    wire [GROUP_BITS-1:0] group_index = index[INDEX_BITS-1:MEMBER_BITS];
    wire [MEMBER_BITS-1:0] member = index[MEMBER_BITS-1:0];

    // The XOR fold preserves the high index bits within an aligned block.
    // A framebuffer write covers up to five consecutive lines, so only the
    // first block and its successor can be touched, even at the VRAM wrap.
    localparam int BLOCK_BITS = 18 - MEMBER_BITS;
    wire [BLOCK_BITS-1:0] first_block = written_line[22:5+MEMBER_BITS];
    wire [BLOCK_BITS-1:0] next_block = first_block + 1'b1;
    wire [BLOCK_BITS-1:0] active_block = active_address[22:5+MEMBER_BITS];
    wire [MEMBER_BITS-1:0] start_offset = written_line[5+:MEMBER_BITS];
    wire [MEMBER_BITS:0] span = (MEMBER_BITS+1)'(write_span > 4 ? 3'd4 : write_span);
    wire [MEMBER_BITS:0] end_offset = {1'b0, start_offset} + span;
    wire [MEMBER_BITS:0] active_offset = {1'b0, active_address[5+:MEMBER_BITS]} - {1'b0, start_offset};
    wire block_match = active_offset[MEMBER_BITS] ? active_block == next_block : active_block == first_block;
    assign invalidated = invalidate_all ||
                         (write_valid && block_match && {1'b0, active_offset[MEMBER_BITS-1:0]} <= span);

    // A single word write to the line being looked up forces a miss
    // before another request can enter, so that refill can keep the
    // other valid lines. After a fill, the lookup mask can be stale.
    // Always clear the group on a write that forces a refill retry.
    wire replaces_line = (state == LOOKUP || state == CHECK_HIT) &&
                         write_span == 0 && written_line == active_address[22:5];
    wire [1:0][GROUP_BITS-1:0] written_groups;
    assign written_groups[0] = GROUP_BITS'(first_block ^ (first_block >> 5));
    assign written_groups[1] = GROUP_BITS'(next_block ^ (next_block >> 5));
    wire [1:0] written_valid = {write_valid && end_offset[MEMBER_BITS], write_valid};
    logic [1:0][GROUP_BITS-1:0] pending_groups;
    logic [1:0] pending_valid, group_matches, pending_matches;
    for (genvar n = 0; n < 2; ++n) begin : snoop
        assign group_matches[n] = written_valid[n] && written_groups[n] == group_index;
        assign pending_matches[n] = pending_valid[n] && pending_groups[n] == group_index;
        // Reject stale hits immediately. Defer the live flag clear by one
        // cycle to keep its decoder off the VRAM bus. A simultaneous fill
        // of a sibling has already installed a fresh mask for this group.
        always_ff @(posedge clk) begin
            pending_valid[n] <= !reset && written_valid[n] && !replaces_line && !(fill && group_matches[n]);
            if (write_valid)
                pending_groups[n] <= written_groups[n];
        end
    end
    wire group_written = (|group_matches) || (|pending_matches);
    always_ff @(posedge clk) begin
        if (reset || invalidate_all)
            group_live <= '0;
        else begin
            for (int n = 0; n < 2; ++n)
                if (pending_valid[n])
                    group_live[pending_groups[n]] <= 1'b0;
            if (fill)
                group_live[group_index] <= 1'b1;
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
            lookup_mask <= valid_masks[request_index[INDEX_BITS-1:MEMBER_BITS]];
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

    // A hit returns one cycle after LOOKUP. A miss returns one cycle
    // after fill. Select the taps in that common first stage, then let
    // the existing invalidation checks qualify the registered result.
    wire [255:0] tap_line = state == LOOKUP ? cache_line[255:0] : read_data;
    logic [15:0] texel;
    logic [3:1][15:0] adjacent_texels;
    always_ff @(posedge clk) begin
        if (request) begin
            active_quad <= request_quad;
            active_adjacent <= request_adjacent;
        end
        if (state == LOOKUP || fill)
            texel <= tap_line[{active_address[4:1], 4'b0}+:16];
        response_valid <= !reset && lookup_complete;
        if (lookup_complete)
            response_data <= texel;
    end
    for (genvar tap = 1; tap <= 3; ++tap) begin : adjacent
        wire [7:0] offset = {active_adjacent[tap], 4'b0};
        always_ff @(posedge clk) begin
            if ((state == LOOKUP || fill) && active_quad)
                adjacent_texels[tap] <= tap_line[offset+:16];
            if (lookup_complete && active_quad)
                response_adjacent[tap] <= adjacent_texels[tap];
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
                MISS: if (fill) state <= REFILL;
                REFILL: state <= invalidated ? MISS : IDLE;
                default: ;
            endcase
        end
    end
endmodule

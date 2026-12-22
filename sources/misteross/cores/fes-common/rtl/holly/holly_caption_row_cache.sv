// Narrow exact-key lookup, per-axis tiled coordinate RAMs, one visit owner.
// Geometry validation and the FP32 table generator are external. Start is
// offered only when the caller can deliver all nine admitted raw key words.
// Keys are the raw canonical {xlo,xhi,ylo,yhi,ulo,uhi,vlo,vhi,Q} words in
// order. Context policy identifies the exact viewport/arithmetic convention;
// any unrepresented policy change must raise invalidate_all.
module holly_caption_row_cache #(
    // Set only when the caller defers invalidation until after service.
    parameter bit DEFERRED_INVALIDATION = 1'b0
) (
    input logic clk, reset, invalidate_all, cancel_visit,

    input logic context_valid,
    output logic context_ready,
    input logic [5:0] context_size,
    input logic [7:0] context_policy,
    input logic [1:0] context_anchor,
    input logic [4:0] context_tile_x, context_tile_y,
    input logic key_valid,
    output logic key_ready,
    input logic [31:0] key_word,

    output logic fill_request_valid,
    input logic fill_request_ready,
    output logic fill_axis, fill_anchor,
    output logic [4:0] fill_tile,
    output logic [2:0] fill_size,
    input logic fill_word_valid,
    output logic fill_word_ready,
    input logic [9:0] fill_word,
    input logic fill_finish_valid, fill_finish_ok,
    output logic fill_finish_ready,
    output logic fill_cancel,
    input logic fill_cancel_ack,

    output logic report_valid, report_ok, report_shape_hit,
    input logic report_ready,
    input logic lookup_valid,
    output logic lookup_ready,
    input logic [4:0] lookup_x, lookup_y,
    output logic lookup_out_valid,
    input logic lookup_out_ready,
    output logic [9:0] texel_u, texel_v,
    input logic close_valid,
    output logic close_ready
);
    typedef enum logic [3:0] {IDLE, KEY, SCRUB_TAGS, TAG_READ, CHECK, FILL_REQ, FILL_ROW, REPORT, SERVE, DRAIN} state_t;
    state_t state;
    wire active = !(reset || invalidate_all || cancel_visit);

    // Three 9x32 banks. A miss rotates the just-written scratch bank into
    // the selected directory entry and moves the evicted bank to scratch.
    // This makes insertion atomic without a 288-bit comparator or key copy.
    logic [1:0] physical_way0, physical_way1, scratch_bank;
    logic [1:0] shape_valid, key_match;
    logic [13:0] meta0, meta1, context_meta;
    logic [3:0] key_index, compare_index;
    typedef enum logic [1:0] {NO_COMPARE, FIRST_KEY, SECOND_KEY} op_t;
    op_t key_op;
    logic use_way, mru;
    logic [31:0] cmp_word, key_read;
    logic [4:0] tile_x, tile_y;
    logic [1:0] anchor;
    logic shape_hit_q;
    logic fill_axis_q, fill_ok_q;

    assign context_ready = active && state==IDLE;
    // One 27x32 1R/1W RAM holds the same three rotating banks.
    // The raw geometry producer already offers at most one canonical
    // word per two edges, enough for both serialized exact comparisons.
    // A later key can enter as the older word checks its second way.
    assign key_ready = active && state==KEY && key_index<9 && key_op!=FIRST_KEY;
    wire key_fire = key_valid && key_ready;
    wire read_second = active && state==KEY && key_op==FIRST_KEY;
    function automatic logic [4:0] key_addr(input logic [1:0] page, input logic [3:0] address);
        key_addr = {page,3'b0} + {3'b0,page} + {1'b0,address};
    endfunction
    wire [4:0] read_address=key_addr(read_second ? physical_way1 : physical_way0,
                                     read_second ? compare_index : key_index);
    wire [4:0] write_address=key_addr(scratch_bank,key_index);
    (* ramstyle="MLAB, no_rw_check" *) logic [31:0] keys[0:26];
    always_ff @(posedge clk) begin
        if(key_fire) keys[write_address]<=key_word;
        if(key_fire || read_second) key_read<=keys[read_address];
    end
    wire old_word_matches=key_read==cmp_word;
    wire [1:0] compared = {key_match[1] && old_word_matches,key_match[0]};
    wire exact_hit = |compared;
    // Favor the first invalid way, otherwise evict the non-MRU way.
    wire allocate_way = !shape_valid[0] ? 1'b0 : !shape_valid[1] ? 1'b1 : !mru;
    wire selected_way = exact_hit ? compared[1] : allocate_way;

    // U contains the latest full tile per anchor bit and shape. V contains
    // four direct indices per anchor bit and shape, using low Y bits only
    // to index. Full 5-bit tile tags are required before every visit.
    logic [2:0] scrub_index;
    wire [1:0] row_u = {use_way,anchor[0]};
    wire [3:0] row_v = {use_way,anchor[1],tile_y[1:0]};
    // During CHECK the two RAM outputs contain the selected tags. The low
    // two bits of a V tag are already part of its address.
    wire present_u = texel_u[9] && texel_u[4:0]==tile_x;
    wire present_v = texel_v[9] && texel_v[2:0]==tile_y[4:2];

    // Metadata and texels cannot be read or written on the same edge.
    // Keep tags at column zero with the high address bit set. This uses
    // otherwise unused depth of the same block RAM, not a wide FF mux.
    (* ramstyle="M20K, no_rw_check" *) logic [9:0] u_words [256];
    (* ramstyle="M20K, no_rw_check" *) logic [9:0] v_words [1024];
    logic [5:0] word_count;
    assign fill_request_valid = active && state==FILL_REQ;
    assign fill_axis = fill_axis_q;
    assign fill_anchor = fill_axis_q ? anchor[1] : anchor[0];
    assign fill_tile = fill_axis_q ? tile_y : tile_x;
    assign fill_size = fill_axis_q ? context_meta[2:0] : context_meta[5:3];
    // An early decline is legal. An early success is not accepted. The
    // producer can assert a last word and success simultaneously but
    // must keep success asserted until the following finish handshake.
    assign fill_finish_ready = active && state==FILL_ROW && (!fill_finish_ok || word_count==32);
    assign fill_word_ready = active && state==FILL_ROW && word_count<32 &&
                             !(fill_finish_valid && !fill_finish_ok);
    wire fill_start = fill_request_valid && fill_request_ready;
    wire word_fire = fill_word_valid && fill_word_ready;
    wire finish_fire = fill_finish_valid && fill_finish_ready;
    // After an accepted request, cancellation does not expose a new owner
    // until the producer acks that no old writes or finish will appear.
    // Ack is valid only in response to this cancel level, even when it
    // accompanies the first cancellation edge.
    assign fill_cancel = state==DRAIN || (state==FILL_ROW && !active);

    logic lookup_pending;
    assign report_valid = active && state==REPORT;
    assign report_ok = report_valid && fill_ok_q;
    assign report_shape_hit = report_valid && shape_hit_q;
    // The visit controller qualifies this response with its own SERVE state.
    // Keeping idle invalidation off that path avoids a decoder-to-depth dependency.
    wire response_active = DEFERRED_INVALIDATION ? !(reset || cancel_visit) : active;
    assign lookup_out_valid = response_active && state==SERVE && lookup_pending;
    assign close_ready = active && state==SERVE && (!lookup_pending || lookup_out_ready);
    assign lookup_ready = close_ready && !close_valid;
    wire take_lookup = lookup_valid && lookup_ready;
    wire read_tags = state==TAG_READ;
    wire tag_read = active && read_tags;
    wire tag_scrub = active && state==SCRUB_TAGS;
    wire tag_publish = finish_fire && fill_finish_ok;
    // When a row starts, first clear the old tag so a decline after any
    // partial writes cannot make old resident data appear usable again.
    wire tag_write = tag_publish || fill_start || tag_scrub;
    wire [4:0] write_col = tag_write ? 5'd0 : word_count[4:0];
    wire [4:0] read_col_u = read_tags ? 5'd0 : lookup_x;
    wire [4:0] read_col_v = read_tags ? 5'd0 : lookup_y;
    wire [9:0] write_u = tag_write ? {tag_publish,4'd0,tile_x} : fill_word;
    wire [9:0] write_v = tag_write ? {tag_publish,6'd0,tile_y[4:2]} : fill_word;
    wire [1:0] write_row_u = tag_scrub ? {use_way,scrub_index[0]} : row_u;
    wire [3:0] write_row_v = tag_scrub ? {use_way,scrub_index} : row_v;
    wire write_row = word_fire || tag_publish || fill_start;

    // In SERVE the sampler can replace a result on the cycle it consumes
    // it. Start the RAM read from local state and address, before the
    // downstream ready chain settles. Neither read state can write a row.
    // Only an accepted read replaces the visible result. Save it when
    // the next read might be ignored, including on a stall or cancel.
    logic [9:0] ram_u, ram_v, held_u, held_v;
    logic read_accepted;
    assign texel_u = read_accepted ? ram_u : held_u;
    assign texel_v = read_accepted ? ram_v : held_v;
    always_ff @(posedge clk) begin
        if(tag_scrub || (write_row && !fill_axis_q)) u_words[{tag_write,write_row_u,write_col}]<=write_u;
        if(tag_scrub || (write_row && fill_axis_q)) v_words[{tag_write,write_row_v,write_col}]<=write_v;
        if(read_tags || state==SERVE) begin
            ram_u <= u_words[{read_tags,row_u,read_col_u}];
            ram_v <= v_words[{read_tags,row_v,read_col_v}];
        end
        read_accepted <= take_lookup || tag_read;
        if(read_accepted) begin
            held_u <= ram_u;
            held_v <= ram_v;
        end
    end

    always_ff @(posedge clk) begin
        if(reset) begin
            state<=IDLE;
            physical_way0<=0; physical_way1<=1; scratch_bank<=2;
            shape_valid<=0; mru<=0;
            key_op<=NO_COMPARE; lookup_pending<=0;
        end else if(invalidate_all || cancel_visit) begin
            if(invalidate_all) begin shape_valid<=0; mru<=0; end
            key_op<=NO_COMPARE;
            lookup_pending<=0;
            state <= ((state==FILL_ROW || state==DRAIN) && !fill_cancel_ack) ? DRAIN : IDLE;
        end else begin
            if(key_fire) key_op<=FIRST_KEY;
            else if(key_op==FIRST_KEY) key_op<=SECOND_KEY;
            else key_op<=NO_COMPARE;
            if(key_fire) begin
                cmp_word<=key_word;
                compare_index<=key_index;
                key_index<=key_index+1'b1;
            end
            case(state)
                IDLE: if(context_valid) begin
                    context_meta<={context_policy,context_size};
                    tile_x<=context_tile_x; tile_y<=context_tile_y;
                    anchor<=context_anchor;
                    key_index<=0;
                    key_match<=shape_valid &
                        {meta1=={context_policy,context_size},meta0=={context_policy,context_size}};
                    state<=KEY;
                end
                KEY: if(key_op==FIRST_KEY) begin
                    key_match[0]<=key_match[0] && old_word_matches;
                end else if(key_op==SECOND_KEY) begin
                    key_match[1]<=compared[1];
                    if(compare_index==8) begin
                        use_way<=selected_way;
                        mru<=selected_way;
                        shape_hit_q<=exact_hit;
                        if(!exact_hit) begin
                            // Keep the selected directory entry invalid
                            // until all RAM tags in that way are cleared.
                            // Cancellation resets the walk without exposing
                            // old exact-row metadata under the new key.
                            shape_valid[selected_way]<=0;
                            scrub_index<=0;
                            if(selected_way) begin
                                physical_way1<=scratch_bank;
                                scratch_bank<=physical_way1;
                                meta1<=context_meta;
                            end else begin
                                physical_way0<=scratch_bank;
                                scratch_bank<=physical_way0;
                                meta0<=context_meta;
                            end
                            state<=SCRUB_TAGS;
                        end else state<=TAG_READ;
                    end
                end
                SCRUB_TAGS: begin
                    scrub_index<=scrub_index+1'b1;
                    if(&scrub_index) begin
                        shape_valid[use_way]<=1;
                        state<=TAG_READ;
                    end
                end
                TAG_READ: state<=CHECK;
                CHECK: begin
                    if(present_u && present_v) begin fill_ok_q<=1; state<=REPORT; end
                    else begin fill_axis_q<=present_u; state<=FILL_REQ; end
                end
                FILL_REQ: if(fill_start) begin
                    word_count<=0;
                    state<=FILL_ROW;
                end
                FILL_ROW: begin
                    if(word_fire) word_count<=word_count+1'b1;
                    if(finish_fire && fill_finish_ok) begin
                        state<=TAG_READ;
                    end else if(finish_fire) begin fill_ok_q<=0; state<=REPORT; end
                end
                REPORT: if(report_ready) begin
                    lookup_pending<=0;
                    state<=fill_ok_q ? SERVE : IDLE;
                end
                SERVE: begin
                    if(take_lookup || lookup_out_ready) lookup_pending<=take_lookup;
                    if(close_valid && close_ready) begin lookup_pending<=0; state<=IDLE; end
                end
                DRAIN: if(fill_cancel_ack) state<=IDLE;
                default: state<=IDLE;
            endcase
        end
    end
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset)
        physical_way0 != physical_way1 && physical_way0 != scratch_bank && physical_way1 != scratch_bank);
    assert property (@(posedge clk) disable iff (!active)
        key_fire |-> read_address!=write_address && read_address<27 && write_address<27);
    assert property (@(posedge clk) disable iff (!active)
        finish_fire && fill_finish_ok |-> word_count==32 && !word_fire);
    assert property (@(posedge clk) disable iff (!active)
        state==CHECK |-> $past(tag_read));
    assert property (@(posedge clk) disable iff (!active)
        tag_scrub |-> !shape_valid[use_way] && !fill_request_valid && !report_valid);
    assert property (@(posedge clk) disable iff (!active)
        (take_lookup || tag_read) |-> !word_fire && !tag_write);
    assert property (@(posedge clk) disable iff (!active)
        lookup_valid && lookup_ready |-> fill_ok_q);
    assert property (@(posedge clk) disable iff (!active)
        lookup_out_valid && !lookup_out_ready |=> lookup_out_valid && $stable({texel_u,texel_v}));
    assert property (@(posedge clk) disable iff (!active)
        fill_request_valid && !fill_request_ready |=>
        fill_request_valid && $stable({fill_axis,fill_anchor,fill_tile,fill_size}));
    assert property (@(posedge clk) disable iff (!active)
        report_valid && !report_ready |=> report_valid && $stable({report_ok,report_shape_hit}));
`endif
endmodule

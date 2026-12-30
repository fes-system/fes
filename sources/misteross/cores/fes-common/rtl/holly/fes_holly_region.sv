// Walk the software-built region array, then the TA's linked object lists.
module fes_holly_region #(parameter int TILES_X = 20, TILES_Y = 15, TAG_LANES = 1,
                          parameter bit MODIFIER_VOLUMES = 0) (
    input logic clk, reset, start,
    input logic [1:0] discard_parity,
    output logic [1:0] omitted_rows,
    input logic [22:0] region_base,
    input logic [3:0] render_context,
    input logic six_words, feed_presort, clamp_supported, full_color_range,
    input logic [4:0] stride_32,
    input logic [26:0] background_tag,
    input logic [31:0] background_depth,
    output logic valid, line_step, lead,
    input logic [2:0] lead_index,
    output logic p_prime, p_window, p_six, p_held,
    output logic [5:0] p_x, p_y,
    input logic p_commit, p_coord, p_resume, p_block_live, p_shadow,
    input logic [22:2] p_object,p_block,
    input logic [2:0] p_idx,p_skip,
    input logic [5:0] p_mask,
    input logic [31:0] p_rdata,
    input logic p_record,
    input logic [3:0] p_slot,
    output logic signed [33:0] p_screen,
    output logic [22:0] address,
    output logic [22:4] demand_line,
    input logic ready,
    input logic [31:0] rdata,
    // These are the existing physical-write observation and frame fences.
    input logic batch_line_available, batch_snoop,
    input logic [17:0] batch_snoop_line,
    input logic shadow_roster_valid,
    input logic [5:0] shadow_scope_count,
    output logic shadow_lookup_en,
    output logic [4:0] shadow_lookup_index,
    input logic shadow_lookup_valid,
    input logic [22:0] shadow_lookup_start, shadow_lookup_end,
    input logic shadow_lookup_exclude,
    output logic modifier_draw, modifier_or, shadow_receiver,
    output logic shadow_command_valid,
    output logic [1:0] shadow_command,
    input logic shadow_command_ready,
    output logic clear_tile, draw, write_tile, done, fault,
    output logic [31:0] clear_argb, clear_depth,
    output logic visibility, resolve, sorted_translucent, punch_through, repeat_decoded,
    output logic color_clamp,
    output logic [1:0] fog_mode,
    output logic [3:0] mip_d_adjust,
    output logic regular_bilinear,
    output logic [26:0] primitive_tag,
    input logic raster_idle,
    output logic tag_read,
    output logic [9:0] tag_address, span_first,
    output logic [4:0] span_last_x,
    input logic [TAG_LANES-1:0][27:0] tag_data,
    input logic accepted,
    output logic [5:0] tile_x, tile_y,
`ifdef FES_DE25_HOLLY_FP_DEPTH
    input logic [3:0] depth_read_address,
    output logic [31:0] depth_read_data,
    output logic depth_background,depth_clipped, depth_offer, depth_present,
`endif
    output logic wide_coordinates, tile_adjusted_bad,
    output logic [2:0][25:0] tile_adjusted_x, tile_adjusted_y,
    output logic [268:0] triangle,
    output logic depth_narrow, depth_nonzero,
    output logic [89:0] material,
    output logic [2:0][23:0] texture_depth,
    output logic [2:1][31:0] argb,
    output logic [2:0][31:0] offset_argb,
    output logic [1:0] uv_half,
    output logic [2:0][17:0] u,v,
    input logic caption_enable, caption_allow_vq, caption_begin_ready,
    output logic caption_begin_valid,caption_anchor_second,caption_point_vq,caption_vq_clamp_u,
    output logic caption_word_valid,caption_constant,caption_hazard,
    output logic [31:0] caption_word_data,
    output logic [2:0] caption_size_u,caption_size_v
);
    import fes_holly_coords::*;
    typedef enum logic [5:0] {IDLE, REGION, CLEAR, POINTER, OBJECT, SELECT_TRI,
        HEADER, VERTEX, DRAW, NEXT_LIST, WRITEOUT, NEXT_REGION, FINISH, FAILED, BG_HEADER, BG_COLOR, BG_FIRST, BG_SECOND,
        SORT_Z, SORT_KEY, SORT_INSERT, SORT_STORE, SORT_FETCH, SORT_DISPATCH, SORT_VERTEX, TAG_START, TAG_SCAN, TAG_FLUSH, TAG_LOAD,
        UV_RANGE, UV_BASE, UV_REBASE, TAG_BUCKET, TAG_RECORD,
        MOD_SCOPE, MOD_WAIT, MOD_CLASSIFY, MOD_HEADER, MOD_MERGE, MOD_APPLY,
        MOD_DISPATCH, MOD_CLIP_NEXT, TEX_Q_TAIL, TAG_DRAIN, NEXT_HEADER} state_t;
    state_t state;
    logic [22:0] region_cursor, object_ptr, block_ptr;
    // The walk is relative to the selected parameter record. Even
    // index seven and skip seven need at most 103 words including
    // the header and the three vertices. Wrap only at the VRAM adder.
    logic [6:0] record_word;
    // Keep the parameter-word sum independent of the region state.
    // Sharing this adder puts the state decoder ahead of line arbitration.
    (* keep *) wire [22:2] parameter_word = block_ptr[22:2] + 21'(record_word);
    wire [22:0] word_ptr = {parameter_word,block_ptr[1:0]};
    logic [22:0] origin;
    logic [2:0] list_word, field_index, skip;
    logic [1:0] vertex_index, header_word;
    logic [2:0] tri_index;
    logic [5:0] mask_bits;
    logic six, type_two, first_region, presort, last_region, no_writeout;
    // In a field render, consume the following descriptor before clearing
    // this tile. Retain its complete control and coordinates until REGION.
    // These are committed words, like the current descriptor. Never re-read
    // one after using its clear bit, even on a line eviction or a snoop.
    logic have_header;
    logic [15:0] held_header;
    // The next descriptor is read before this tile's first list and
    // offered again at TAG_START. Both times the cursor still points at
    // the first list, four or five words short of that descriptor.
    // Capture only the carries into the next header's word groups.
    // On the REGION edge the cursor advances by one word. A carry
    // consumed by that first step must not be added a second time.
    wire [15:0] header_fields = have_header ? held_header : {rdata[31:28],rdata[13:2]};
    wire [31:28] region_flags = header_fields[15:12];
    // The first pass can reveal an extra list word. Include it in the
    // carry captured with this header, before the stored stride changes.
    wire header_six = first_region ? type_two || region_flags == 4'h3 : six;
    wire header_cross = region_cursor[4:2] >= (header_six ? 3'd2 : 3'd3) && !(&region_cursor[4:2]);
    logic [2:0] header_carry;
    wire [22:0] header_address = {
        region_cursor[22:17] + 6'(header_carry[2]),
        region_cursor[16:11] + 6'(header_carry[1]),
        region_cursor[10:5] + 6'(header_carry[0]),
        region_cursor[4:2] + {2'b10,six},
        region_cursor[1:0]};
`ifdef VERILATOR
    wire at_header = state == NEXT_HEADER || state == TAG_START;
    logic [22:0] header_witness;
    assert property (@(posedge clk) disable iff (reset) at_header |->
        header_address == header_witness && header_address == region_cursor + (six ? 23'd20 : 23'd16));
`endif
    wire [13:2] region_xy = header_fields[11:0];
    wire check_next = |discard_parity && full_color_range && !region_flags[31] &&
                      !region_flags[30] && !region_flags[28];
    logic [31:0] isp,tsp,tcw;
    logic [4:0] texture_stride;
    logic [2:0][31:0] colors;
    logic signed [2:0][33:0] x,y;
    logic [2:0] wide_x, wide_y;
    // X/Y, UV and depth arrive on different vertex fields. Share one
    // significand shift while retaining each conversion's rounding and range.
    // Accept the next word while the shared shifter converts the last one.
    // Keep raw clip tests, Q alignment and depth RAM on the acceptance edge.
    // Keep the vertex shifter one clock past the line-store mux.
    (* preserve, dont_retime *) logic [31:0] decode_word;
    (* preserve, dont_retime *) logic [2:0] decode_field;
    logic [1:0] decode_vertex;
    logic decode_valid;
    wire [7:0] vertex_exponent = rdata[30:23];
    wire [7:0] decode_exponent = decode_word[30:23];
`ifdef FES_DE25_HOLLY_FP_DEPTH
    // X and Y enter the rasterizer on a 1/256-pixel grid. Depth setup
    // receives the original three float vertices through its own input RAM.
    // Each low nibble selects exactly one multiplier bit. Decode it on
    // the same edge as its mantissa, before the DSP and grid rounding.
    // The high shift bit is the exponent sign bit XOR the bias high
    // bit and the borrow out of the low four-bit subtraction.
    function automatic logic [15:0] align_xy(input logic [3:0] e);
        for (int i=0; i<16; i++) align_xy[i] = e == 4'(i+7);
    endfunction
    function automatic logic [15:0] align_uv(input logic [3:0] e);
        for (int i=0; i<16; i++) align_uv[i] = e == 4'(i+1);
    endfunction
    logic [15:0] align_pattern;
    always_ff @(posedge clk) begin
        align_pattern <= p_coord ? align_xy(p_rdata[26:23]) :
            (field_index <= 2 ? align_xy(rdata[26:23]) : align_uv(rdata[26:23]));
    end
    wire high_shift = decode_exponent[4] ^ (decode_field != 2) ^
                      (decode_exponent[3:0] > (decode_field <= 2 ? 4'd6 : 4'd0));
`ifdef VERILATOR
    wire [4:0] vertex_ref_shift = (decode_field == 3'd2 ? 5'd6 :
        decode_field < 3'd2 ? 5'd22 : 5'd16) - decode_exponent[4:0];
    always @(posedge clk) if (!reset && (decode_valid || p_coord)) begin
        assert(align_pattern == (16'h8000 >> vertex_ref_shift[3:0]));
        assert(high_shift == vertex_ref_shift[4]);
    end
`endif
    (* multstyle = "dsp" *) wire [38:0] scaled_vertex =
        {1'b1,decode_word[22:0]} * align_pattern;
    wire [32:0] vertex_twice = high_shift ? {16'b0,scaled_vertex[38:22]} :
                                                scaled_vertex[38:6];
    wire discarded = (|scaled_vertex[5:0]) || (high_shift && |scaled_vertex[21:6]);
    wire round_up = vertex_twice[0] && (discarded || vertex_twice[1]);
    // Exponent 118 starts at exactly half of one grid unit. Fold sign
    // into the rounding carry so both signs need only one addition.
    // For a negative magnitude m and increment r, -(m+r) = ~m + (1-r).
    wire [27:0] grid_floor = decode_exponent <= 8'd118 ? 28'd0 : vertex_twice[28:1];
    wire grid_increment = decode_exponent == 8'd118 ? |decode_word[22:0] :
                          decode_exponent > 8'd118 && round_up;
    wire negative = decode_word[31];
    wire [27:0] signed_grid = (grid_floor ^ {28{negative}}) + 28'(grid_increment ^ negative);
    wire signed [33:0] screen_coordinate = decode_exponent >= 8'd146 ?
        (negative ? 34'sh200000000 : 34'sh1ffffffc0) : $signed({signed_grid,6'd0});
`else
    // Within each consumer's unclamped range the shift fits five bits.
    // At screen E=112 the old shift of 32 rounded the magnitude to one.
    wire [4:0] vertex_shift = (decode_field == 3'd2 ? 5'd6 : 5'd16) - decode_exponent[4:0];
    wire [32:0] vertex_twice = {1'b1, decode_word[22:0], 9'b0} >> vertex_shift;
    // At E=145 the unshifted significand is already in Q20.14.
    wire signed [33:0] vertex_rounded = decode_exponent == 112 ? 34'sd1 :
        decode_exponent == 145 ? $signed({2'b01,decode_word[22:0],9'b0}) :
        $signed({2'b0,vertex_twice[32:1]}) + 34'(vertex_twice[0]);
    wire signed [33:0] screen_coordinate = decode_exponent < 112 ? 34'sd0 :
        decode_exponent >= 146 ? (decode_word[31] ? 34'sh200000000 : 34'sh1ffffffff) :
        decode_word[31] ? -vertex_rounded : vertex_rounded;
`endif
    wire [24:0] vertex_uv_magnitude = decode_exponent < 113 ? 25'd0 :
        decode_exponent > 136 ? 25'h100_0000 : vertex_twice[25:1];
    wire [31:0] vertex_depth = decode_word[31] || decode_exponent < 103 ? 32'd0 :
        decode_exponent > 134 ? 32'hffff_ffff : vertex_twice[32:1];
    // The normal range is -(1<<25) plus the last tile origin, to (1<<25)-1.
    // Both limits are multiples of 1<<19, so the low bits do not matter.
    wire signed [6:0] last_tile = decode_field[0] ? 7'(TILES_Y-1) : 7'(TILES_X-1);
    wire screen_wide = !((&screen_coordinate[33:25]) || !(|screen_coordinate[33:25])) ||
        (screen_coordinate[33] && $signed({1'b0,screen_coordinate[24:19]}) < last_tile);
    logic [2:0][25:0] wide_u, wide_v;
    logic [2:0] over_u, over_v;
    logic uv_axis;
    logic [1:0] uv_point;
    logic signed [25:0] minimum_uv, maximum_uv;
    logic [10:0] uv_origin;
    wire signed [25:0] decoded_uv_unsigned = $signed({1'b0, vertex_uv_magnitude});
    wire signed [25:0] decoded_uv = decode_word[31] ? -decoded_uv_unsigned : decoded_uv_unsigned;
    // Signed 18-bit UV includes -131072 but excludes +131072.
    // At exponent 130 the low six fraction bits truncate before negation.
    wire over_uv = vertex_exponent > 8'd130 ||
        (vertex_exponent == 8'd130 && (!rdata[31] || |rdata[22:6]));
    // Without mipmaps either trilinear pass samples the one level bilinearly.
    wire bilinear = |tsp[14:13];
    wire repeat_u = !tsp[16] && (|over_u);
    wire repeat_v = !tsp[15] && (|over_v);
    wire signed [25:0] axis_uv = $signed(uv_axis ? wide_v[uv_point] : wide_u[uv_point]);
    // Choose the even integer nearest the center of the triangle's UV range.
    // Translating all vertices together preserves perspective interpolation
    // and both ordinary wrapping and two-period mirrored wrapping.
    wire signed [10:0] centered_uv = 11'((27'(minimum_uv) + 27'(maximum_uv) + 27'sd32768) >>> 16);
    wire [2:0] u_over_q14, v_over_q14, u_over_q13, v_over_q13;
    assign uv_half[0] = !bg && isp[25] && bilinear && !tsp[16] && (|u_over_q14) && !(|u_over_q13);
    assign uv_half[1] = !bg && isp[25] && bilinear && !tsp[15] && (|v_over_q14) && !(|v_over_q13);
    for (genvar i = 0; i < 3; i++) begin : narrow_uv
        assign u_over_q14[i] = wide_u[i][25:18] != {8{wide_u[i][17]}};
        assign v_over_q14[i] = wide_v[i][25:18] != {8{wide_v[i][17]}};
        assign u_over_q13[i] = wide_u[i][25:19] != {7{wide_u[i][18]}};
        assign v_over_q13[i] = wide_v[i][25:19] != {7{wide_v[i][18]}};
        assign u[i] = uv_half[0] ? wide_u[i][18:1] : u_over_q14[i] ?
            {wide_u[i][25],{17{!wide_u[i][25]}}} : wide_u[i][17:0];
        assign v[i] = uv_half[1] ? wide_v[i][18:1] : v_over_q14[i] ?
            {wide_v[i][25],{17{!wide_v[i][25]}}} : wide_v[i][17:0];
    end
`ifdef VERILATOR
    for (genvar n=0;n<3;n++) begin : verify_uv
        assert property (@(posedge clk) disable iff (reset)
            state==DRAW && !uv_half[0] |-> u[n]==clamp_uv($signed(wide_u[n])));
        assert property (@(posedge clk) disable iff (reset)
            state==DRAW && !uv_half[1] |-> v[n]==clamp_uv($signed(wide_v[n])));
        assert property (@(posedge clk) disable iff (reset)
            state==UV_REBASE && uv_point==n && !uv_axis |=> wide_u[n]==$past(axis_uv-{uv_origin,15'b0}));
        assert property (@(posedge clk) disable iff (reset)
            state==UV_REBASE && uv_point==n && uv_axis |=> wide_v[n]==$past(axis_uv-{uv_origin,15'b0}));
    end
`endif
    logic [2:0][31:0] z;
    // A common binary exponent cancels in the perspective divide. Keep the
    // SH-4 vertex precision independently of the tile depth-buffer format.
    logic [2:0][7:0] exponent;
    logic [2:0][23:0] significand;
    wire [7:0] max_ab = exponent[0] > exponent[1] ? exponent[0] : exponent[1];
    wire [7:0] max_exponent = max_ab > exponent[2] ? max_ab : exponent[2];
    // The textured collector aligns these in-place once all three
    // exponents are known, using the existing final attribute beats.
    // Depth-only and untextured commands do not use texture denominators.
    assign texture_depth = significand;
    // The retail BIOS uses an untextured, packed-color background strip.
    // Fetch its three colors once per render and replay the plane before each
    // cleared tile's objects. A region that preserves its tile skips the plane.
    logic [2:0][31:0] bg_colors;
    logic [5:0] bg_first_color;
    logic [31:0] bg_z;
    logic bg_enabled, bg_gouraud, bg_uniform, fold_background;
    logic bg_first_match;
    wire color_matches_first = bg_colors[0]==rdata;
    assign clear_argb = fold_background ? bg_colors[2] : 32'hff000000;
    assign clear_depth = fold_background ? bg_z : 32'd0;
    wire bg = state inside {BG_FIRST, BG_SECOND};
    wire second = state == BG_SECOND;
    wire [31:0] bg_color0 = second ? bg_colors[1] : bg_colors[0];
    // Sort translucent triangles back to front using their minimum vertex
    // reciprocal depth. Keep equal keys in submission order. When a tile
    // exceeds a batch, scan its OPB again for the next keys above the cutoff.
    localparam int BATCH = 32;
    typedef struct packed {
        logic [31:0] depth;
        logic [23:0] ordinal;
    } sort_key_t;
    typedef struct packed {
        sort_key_t key;
        logic [22:0] base;
        logic [2:0] stride_skip, triangle_index;
    } sort_entry_t;
    (* ramstyle = "M20K, no_rw_check" *) sort_entry_t entries[BATCH];
    sort_entry_t sort_read_q;
`ifdef VERILATOR
    sort_key_t full_batch_tail;
`endif
    sort_key_t cutoff;
    logic [5:0] entry_count, output_index;
    logic [4:0] insertion;
    logic [2:0] candidate_triangle;
    logic auto_sort, more_entries, have_cutoff, drawing_sorted;
    logic [23:0] scan_ordinal;
    logic [31:0] minimum_z;
    // The accumulator already contains the final minimum on entry to
    // SORT_KEY. Number the first accepted three-Z candidate zero by
    // stepping from -1. The key stays live through the last insertion.
    wire sort_key_t candidate = {minimum_z,scan_ordinal};
    // The insertion walk reads the preceding entry as it moves an entry
    // up one slot. A full batch reads its final entry in SORT_Z so
    // both SORT_KEY and SORT_INSERT compare against the same RAM port.
    wire sort_batch_full = entry_count == 6'(BATCH);
    // Both tests use a strict ordering, including the ordinal under
    // arbitrary ties and wrapped submission counters.
    wire sort_new_earlier = candidate < sort_read_q.key;
    wire sort_can_insert = !(have_cutoff && candidate <= cutoff) &&
                           (!sort_batch_full || sort_new_earlier);
    wire [4:0] sort_first_slot = sort_batch_full ? 5'(BATCH-1) : entry_count[4:0];
    wire sort_shift = state == SORT_INSERT && insertion != 0 && sort_new_earlier;
    wire sort_write = sort_shift || state == SORT_STORE;
    logic sort_read;
    logic [4:0] sort_read_slot;
    always_comb begin
        sort_read = 0;
        sort_read_slot = 0;
        case (state)
            SORT_Z: if (sort_batch_full && vertex_index == 2) begin
                sort_read = 1;
                sort_read_slot = 5'(BATCH-1);
            end
            SORT_KEY: if (sort_can_insert && sort_first_slot != 0) begin
                sort_read = 1;
                sort_read_slot = sort_first_slot - 1'b1;
            end
            SORT_INSERT: if (sort_shift && insertion > 1) begin
                sort_read = 1;
                sort_read_slot = insertion - 5'd2;
            end
            SORT_FETCH, HEADER: if ((state==SORT_FETCH || drawing_sorted) && output_index < entry_count) begin
                sort_read = 1;
                sort_read_slot = output_index[4:0];
            end
            default: ;
        endcase
    end
    // Match the winner tag encoding. Ordinary strips have stride 1, 3 or
    // 4, so the existing sort record can retain the original OPB shadow bit
    // without widening the sort RAM or borrowing a bit of the depth key.
    wire [2:0] sort_stride = MODIFIER_VOLUMES ? {object_shadow,skip[1:0]} : skip;
    wire sort_entry_t sort_data = sort_shift ? sort_read_q : {candidate,block_ptr,sort_stride,candidate_triangle};
    always_ff @(posedge clk) begin
        if (!reset && sort_read) sort_read_q <= entries[sort_read_slot];
        if (!reset && sort_write) begin
            entries[insertion] <= sort_data;
`ifdef VERILATOR
            if (&insertion) full_batch_tail <= sort_data.key;
`endif
        end
    end
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset)
        sort_read && sort_write |-> sort_read_slot != insertion);
    assert property (@(posedge clk) disable iff (reset)
        state==SORT_KEY && sort_batch_full |-> sort_read_q.key==full_batch_tail);
    assert property (@(posedge clk) disable iff (reset)
        state==SORT_DISPATCH && !(output_index<entry_count) && more_entries |->
            sort_batch_full && output_index==entry_count && sort_read_q.key==full_batch_tail);
`endif
    wire scan = auto_sort && list_word == 3 && !drawing_sorted;
    wire [3:0] stride_words = 4'd3 + {1'b0,skip};
    wire [6:0] vertex_offset = 7'd3 + 7'(tri_index) * stride_words;
    // Start at this triangle, at its first Z for a sort scan, or at the
    // following triangle once this one is accepted.
    wire [6:0] vertex_start = vertex_offset + (state == DRAW ? 7'(stride_words) :
                                               state == SELECT_TRI && scan ? 7'd2 : 7'd0);
`ifdef VERILATOR
    wire [22:0] first_vertex = block_ptr + {14'd0,vertex_offset,2'b00};
`endif
    wire [3:0] word_step = state == BG_COLOR ? 4'd4 :
                           state == SORT_Z ? stride_words :
                           state == VERTEX && depth_only && field_index == 3'd2 ?
                               (4'd1 + {1'b0,skip}) : 4'd1;
    wire [6:0] next_record_word = record_word + {3'b0,word_step};
    // A sort scan takes Z only. On visibility, skip the unused
    // UV and color fields after Z. Both tend to cross a cache line.
    assign line_step = state == SORT_Z ||
                       (state == VERTEX && depth_only && field_index == 2 && |skip[2:1]);

`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset) caption_begin_valid |->
        first_vertex[22]==block_ptr[22] &&
        (first_vertex[21:11]==block_ptr[21:11] || first_vertex[21:11]==caption_end_page[21:11]));
    // Compare the old byte arithmetic including the final wrap.
    assert property (@(posedge clk) disable iff (reset)
        batch_submit || (state==SELECT_TRI && mask_bits[5]) |->
        first_vertex == block_ptr + 23'd12 + 23'(tri_index) * ((23'(skip)+23'd3)<<2));
    assert property (@(posedge clk) disable iff (reset)
        state inside {HEADER, MOD_HEADER, BG_COLOR, SORT_Z, VERTEX} |->
        block_ptr + {14'd0,next_record_word,2'b0} == word_ptr + 23'(word_step)*23'd4);
`endif
    logic [15:0] flat_rgb;
    assign flat_rgb = {colors[2][23:19],colors[2][15:10],colors[2][7:3]};
    // Screen-space corners of the untextured plane in signed 12.14.
    localparam logic [25:0] BG_LEFT = -26'sd4194304, BG_RIGHT = 26'd14680064, BG_BOTTOM = 26'd7864320;
    wire [77:0] bg_x = second ? {BG_RIGHT,BG_LEFT,BG_RIGHT} : {BG_LEFT,BG_RIGHT,BG_LEFT};
    wire [77:0] bg_y = second ? {BG_BOTTOM,BG_BOTTOM,26'd0} : {BG_BOTTOM,26'd0,26'd0};
    wire [15:0] bg_flat = {bg_colors[2][23:19],bg_colors[2][15:10],bg_colors[2][7:3]};
    logic clip_ready, clip_valid, clip_finishing, clip_unsupported;
    logic [2:0][25:0] clip_x, clip_y;
    logic [2:0][31:0] clip_q;
    wire clip_draw = MODIFIER_VOLUMES && state == MOD_CLIP_NEXT && clip_valid;
    // One scale for both axes and every tile of a triangle. Large triangles
    // trade eight subpixel bits for range without growing the edge multipliers.
    assign wide_coordinates = !bg && !clip_draw && (|wide_x || |wide_y);
    wire [2:0][25:0] raster_x, raster_y;
    for (genvar i = 0; i < 3; i++) begin : raster_coord
        assign raster_x[i] = wide_coordinates ? x[i][33:8] : x[i][25:0];
        assign raster_y[i] = wide_coordinates ? y[i][33:8] : y[i][25:0];
    end
    // A depth-only triangle can enter DRAW immediately after Z2.
    // Forward it for that cycle, then the stored copy covers backpressure.
    wire final_z = decode_valid && decode_vertex == 2 && decode_field == 2;
    wire [95:0] draw_z = {final_z ? vertex_depth : z[2], z[1], z[0]};
    // Evaluate the LOD predicates before the late clip decision. A
    // zero Q also fits the narrow domain but is excluded from VQ64.
    function automatic logic [1:0] depth_flags(input logic [95:0] q);
        return {!(|{q[95:82],q[63:50],q[31:18]}),
                (|q[95:64]) && (|q[63:32]) && (|q[31:0])};
    endfunction
    assign {depth_narrow,depth_nonzero} = bg ? depth_flags({3{bg_z}}) :
        clip_draw ? depth_flags(clip_q) : depth_flags(draw_z);
    assign triangle = bg ? {1'b1,bg_flat,{3{bg_z}},bg_y,bg_x}
                         : clip_draw ? {1'b0,16'b0,clip_q,clip_y,clip_x}
                         : {isp[31:29]==6,flat_rgb,draw_z,raster_y,raster_x};
    // Global coordinates keep the regular triangle interface intact.
    // Tile origin has zero low 19 bits in the decoder scale, a multiple
    // of 2^8 even if this triangle eventually selects the wide range.
    wire [5:0] coord_tile = decode_field[0] ? tile_y : tile_x;
    wire signed [15:0] high_difference = $signed({screen_coordinate[33],screen_coordinate[33:19]})
        - $signed({10'b0,coord_tile});
    wire clipped_high = high_difference[15] ^ high_difference[14];
    wire [33:0] tile_value = clipped_high ? 34'h200000000 : {high_difference[14:0],screen_coordinate[18:0]};
    logic [2:0][33:0] local_x, local_y;
    logic [2:0] local_bad_x, local_bad_y;
    always_ff @(posedge clk) begin
        if (decode_valid && decode_field==0) begin
            local_x[decode_vertex]<=tile_value;
            local_bad_x[decode_vertex]<=clipped_high;
        end
        if (decode_valid && decode_field==1) begin
            local_y[decode_vertex]<=tile_value;
            local_bad_y[decode_vertex]<=clipped_high;
        end
    end
    function automatic logic [18:0] low_bits(input logic [1:0] pick, input logic [26:0] point,
                                             input logic [18:0] clipped);
        case (pick)
            2'b00: return point[18:0];
            2'b01: return point[26:8];
            2'b10: return clipped;
            default: return '0;
        endcase
    endfunction
    logic [2:0] bad;
    assign tile_adjusted_bad = |bad;
    for(genvar t=0;t<3;t++) begin : translated
        wire [6:0] special_x = bg ? bg_x[t*26+19+:7] : clip_x[t][25:19];
        wire [6:0] special_y = bg ? bg_y[t*26+19+:7] : clip_y[t][25:19];
        wire [7:0] dx_special = {special_x[6],special_x} - {2'b0,tile_x};
        wire [7:0] dy_special = {special_y[6],special_y} - {2'b0,tile_y};
        wire [7:0] tx = bg || clip_draw ? dx_special : local_x[t][26:19];
        wire [7:0] ty = bg || clip_draw ? dy_special : local_y[t][26:19];
        wire bx = tx[7] ^ tx[6];
        wire by = ty[7] ^ ty[6];
        // The background corners lie on tile boundaries, so a background
        // and a clamped coordinate both have zero low bits.
        assign tile_adjusted_x[t] = {wide_coordinates ? local_x[t][33:27] : bx ? 7'h40 : tx[6:0],
            low_bits({!wide_coordinates && (bg || clip_draw || bx),wide_coordinates || bg || bx},
                     local_x[t][26:0],clip_x[t][18:0])};
        assign tile_adjusted_y[t] = {wide_coordinates ? local_y[t][33:27] : by ? 7'h40 : ty[6:0],
            low_bits({!wide_coordinates && (bg || clip_draw || by),wide_coordinates || bg || by},
                     local_y[t][26:0],clip_y[t][18:0])};
        assign bad[t] = wide_coordinates ? (local_bad_x[t] || local_bad_y[t]) : (bx || by);
    end
    // Bits 70:69 carry mip chain and VQ, and bit 80 is ALWAYS depth.
    // Material bits {89,87,79,71} travel with each fragment to the tile.
    logic [3:0] blend_op;
    always_comb begin
        blend_op = 0;
        if (list_word == 3)
            case (tsp[31:24])
                8'h04, 8'h84: blend_op = 1;
                8'h0c: blend_op = 2;
                8'h30: blend_op = 3;
                8'h08: blend_op = 4;
                8'h00: blend_op = 5;
                8'h38, 8'h98: blend_op = 6; // TA admits 98 only with unity source alpha
                8'h6c: blend_op = 7;
                8'h21: blend_op = 8;
                8'h25: blend_op = 9;
                8'h96: blend_op = 10;
                8'h24: blend_op = 11;
                default: blend_op = 0;
            endcase
    end
    // ONE/ZERO bypasses blending. ONE/ONE adds all four channels.
    // Both preserve alpha for later destination reads when UseAlpha is set.
    wire replace_color = list_word == 3 && tsp[31:24] == 8'h20;
    wire force_alpha = list_word == 3 && tsp[31:24] inside {8'h20, 8'h24} && !tsp[20];
    wire keep_color = list_word == 3 && tsp[31:24] == 8'h04;
    // Bits 78:72 retain the palette enable and bank. Linear textures
    // reuse bits 76:72 for the selected pitch in units of 32 texels.
    // Alternate the facing for odd triangles of the original strip,
    // even if the tile mask or the sort skipped intervening triangles.
    // 84:83 retains the TSP shading instruction. 82 and 81 select
    // unity texture and vertex alpha respectively.
    // Preserve ZWriteDis on presorted translucent lists.
    assign material = bg ? {27'b0,bg_gouraud,10'b0,(bg_gouraud ? bg_color0 : bg_colors[2]),20'b0} :
                       {blend_op[3],list_word == 3 && isp[26],blend_op[2],
                       isp[28],isp[27] ^ tri_index[0],tsp[7:6],tsp[19],!tsp[20] || !tsp[7],
                       (list_word inside {1,3}) && isp[31:29] == 7,blend_op[1],
                       tcw[29],tcw[26:21],blend_op[0],tcw[31:30],
                       list_word == 1 && isp[25],tcw[28:27],!tcw[29] && tcw[26],isp[25] ? isp[23] : (list_word == 3 && !replace_color),
                       isp[25],isp[25] ? bilinear : isp[23],tsp[18:15],tsp[5:0],
                       isp[23] ? colors[0] : colors[2],tcw[19:0]};
    logic [2:0][31:0] offsets;
    wire offset_on = isp[24] && skip == 4;
    wire offset_alpha = tsp[23:22] == 1;
    // Bits that agree at all three vertices.
    function automatic logic [31:0] same_word(input logic [2:0][31:0] value);
        return (value[0] & value[1] & value[2]) | ~(value[0] | value[1] | value[2]);
    endfunction
    for (genvar n = 0; n < 3; n++) begin : offset_color
        // Flat shading takes both colours from the last vertex.
        wire [31:0] offset = isp[23] ? offsets[n] : offsets[2];
        assign offset_argb[n] = offset_on ?
            {offset_alpha ? offset[31:24] : 8'd0, offset[23:0]} : '0;
    end
    assign argb = bg ? {bg_colors[2], (second ? bg_colors[2] : bg_colors[1])} : colors[2:1];
    logic resolving, saw_opaque;
    logic object_shadow;
    // Strides 1, 3 and 4 fit two bits (00 encodes 4), leaving one bit
    // for the original OPB shadow eligibility without growing the tag RAM.
    assign primitive_tag = {block_ptr[22:2],
                            MODIFIER_VOLUMES ? {object_shadow,skip[1:0]} : skip, tri_index};
    assign shadow_receiver = MODIFIER_VOLUMES && !bg && object_shadow && (resolve || punch_through);
    logic [9:0] scan_pixel, run_first;
    logic [27:0] run_owner;
    // The requested record is resident from TAG_LOAD onwards. A repeated
    // request has the same tag, so one register names both.
    logic [26:0] requested;
    logic cached_valid;
`ifdef VERILATOR
    logic [26:0] cached;
    assert property (@(posedge clk) disable iff (reset)
        (state==TAG_RECORD || (state==DRAW && resolving)) && cached_valid |-> cached==requested);
`endif
    logic [27:0] scan_run_owner;
    logic [26:0] closed_owner;
    logic [9:0] scan_run_first, closed_first, scan_next;
    logic [4:0] closed_last_x;
    logic scan_close, scan_advance_group, scan_finish;

    if (TAG_LANES == 1) begin : scalar_scan
        wire boundary = tag_data[0] != run_owner || scan_pixel[4:0] == 0;
        assign scan_run_owner = boundary ? tag_data[0] : run_owner;
        assign scan_run_first = boundary ? scan_pixel : run_first;
        assign closed_owner = run_owner[26:0];
        assign closed_first = run_first;
        assign closed_last_x = scan_pixel[4:0] - 1'b1;
        assign scan_close = boundary && run_owner[27];
        assign scan_next = scan_pixel + 1'b1;
        assign scan_advance_group = 1;
        assign scan_finish = &scan_pixel;
    end else begin : banked_scan
        // Each nonzero lane follows its physical neighbour, even on a
        // resumed beat. A second closure holds the beat at that lane.
        wire [3:0][27:0] prior = {tag_data[2:0],run_owner};
        wire [3:0] boundary;
        wire [3:0] remaining_lanes = 4'hf << scan_pixel[1:0];
        for (genvar n=0;n<4;n++) begin : compare_lane
            assign boundary[n] = remaining_lanes[n] &&
                ((n==0 && scan_pixel[4:0]==0) || tag_data[n]!=prior[n]);
        end
        wire [3:0] finish = boundary & {prior[3][27],prior[2][27],prior[1][27],prior[0][27]};
        wire [3:0] later = finish & (finish - 4'd1);
        wire blocked = |later;
        assign scan_close = |finish;
        function automatic logic [1:0] first_lane(input logic [2:0] active);
            return active[0] ? 2'd0 : active[1] ? 2'd1 : active[2] ? 2'd2 : 2'd3;
        endfunction
        function automatic logic [1:0] last_lane(input logic [3:1] active);
            return active[3] ? 2'd3 : active[2] ? 2'd2 : active[1] ? 2'd1 : 2'd0;
        endfunction
        wire [1:0] closed_lane = first_lane(finish[2:0]);
        wire [1:0] held_lane = first_lane(later[2:0]);
        wire [1:0] tail_lane = blocked ? held_lane - 2'd1 : 2'd3;
        wire [3:0] prior_changes = boundary & ((4'd1 << closed_lane)-1'b1);
        wire [3:0] changes = boundary & (4'hf >> ~tail_lane);
        assign scan_next = blocked ? {scan_pixel[9:2],held_lane} :
                                     {scan_pixel[9:2]+1'b1, 2'd0};
        assign scan_run_first = |changes ? {scan_pixel[9:2],last_lane(changes[3:1])} : run_first;
        assign closed_first = |prior_changes ? {scan_pixel[9:2],last_lane(prior_changes[3:1])} : run_first;
        assign closed_owner = prior[closed_lane][26:0];
        assign closed_last_x = {scan_pixel[4:2],closed_lane} - 1'b1;
        // A resumed beat uses the adjacent owner from the unchanged
        // physical read. Only lane zero and TAG_FLUSH use run_owner,
        // and both follow a completely consumed four-lane group.
        assign scan_run_owner = tag_data[3];
        assign scan_advance_group = !blocked;
        assign scan_finish = !blocked && (&scan_pixel[9:2]);
`ifdef VERILATOR
        logic [27:0] previous_tail;
        always_ff @(posedge clk) begin
            if (state==TAG_SCAN) previous_tail <= tag_data[tail_lane];
            if (!reset && state==TAG_SCAN && scan_pixel[1:0]!=0)
                assert(prior[scan_pixel[1:0]]==previous_tail);
            if (!reset && state==TAG_FLUSH) assert(run_owner==previous_tail);
        end
        assert property (@(posedge clk) disable iff(reset)
            state==TAG_SCAN && blocked |=> state==TAG_SCAN && $stable(tag_data));
`endif
    end
    // Opaque winners cover disjoint pixels. Collect each horizontal run once
    // and shade runs with matching triangle tags together within this tile.
    typedef struct packed {
        logic [26:0] tag;
        logic [9:0] first_pixel;
        logic [4:0] last_x;
        logic linked;
        logic [9:0] next_index;
        logic same_primitive;
    } span_t;
    (* ramstyle = "M20K, no_rw_check" *) span_t spans[1024];
    span_t span_q;
    logic [31:0] bucket_valid;
    (* ramstyle="MLAB, no_rw_check" *) logic [31:0] bucket_head[32];
    logic [9:0] span_count;
    logic [5:0] bucket;
    logic linked;
    // Collisions affect locality only. Each span retains the full primitive tag.
    wire flush_tags = state == TAG_FLUSH;
    wire [26:0] saved_tag = flush_tags ? run_owner[26:0] : closed_owner;
    // A field uses logical rows 16..31, preserving the existing end test.
    // Convert back to the tile's physical row only at the two memory ports.
    // X and the four-lane owner comparison still visit the complete row.
    function automatic logic [9:0] tile_pixel(input logic [9:0] pos, input logic [1:0] omit);
        return (|omit) ? {pos[8:5],omit[0],pos[4:0]} : pos;
    endfunction
    wire [9:0] scan_begin = {|omitted_rows,9'b0};
    wire [9:0] saved_first = tile_pixel(flush_tags ? run_first : closed_first, omitted_rows);
    wire save_span = (state == TAG_SCAN && scan_close) || (flush_tags && run_owner[27]);
    wire [4:0] run_last_x = flush_tags ? 5'd31 : closed_last_x;
    // The four-lane owner scan emits at most one closed span per clock.
    // Register the whole record before hashing its tag and updating the bucket.
    // A previous record can commit on the same edge that the scan emits another.
    logic pending_span;
    logic [26:0] pending_tag;
    logic [9:0] pending_first;
    logic [4:0] pending_last_x;
    wire [4:0] tag_bucket = pending_tag[4:0] ^ pending_tag[10:6] ^
                           pending_tag[15:11] ^ pending_tag[20:16];
    wire read_bucket = state == TAG_BUCKET && !bucket[5] && bucket_valid[bucket[4:0]];

    // Hold the successor in the RAM output register throughout a draw.
    // The existing span fields own the active draw. A blocked draw leaves
    // both records untouched. Linked traversal keeps the exact issue order.
    wire install_record = state==TAG_RECORD ||
                          (state==DRAW && resolving && accepted && linked);
    wire read_link = install_record && span_q.linked;
    // Each bucket is visited once, so its first record cannot equal
    // the previous bucket's last. Record equality on each link at
    // push time. The bucket hash recovers bits 4:0 from bits 20:6.
    logic link_repeats;
    wire repeat_record = state == DRAW && cached_valid && link_repeats;
`ifdef VERILATOR
    always @(posedge clk) if (!reset && (state == TAG_RECORD ||
            (state == DRAW && resolving && linked)))
        assert (repeat_record == (cached_valid && requested == span_q.tag));
`endif
    // Read the next push's predecessor at span capture. During traversal
    // prime bucket zero on flush/drain, then stay one address ahead.
    // Forward a simultaneous push to the same bucket explicitly.
    wire [4:0] incoming_bucket = saved_tag[4:0] ^ saved_tag[10:6] ^
                                 saved_tag[15:11] ^ saved_tag[20:16];
    wire [4:0] prefetch_bucket = save_span ? incoming_bucket :
        (flush_tags || state==TAG_DRAIN) ? 5'd0 :
        state==TAG_BUCKET ? bucket[4:0]+5'd1 : bucket[4:0];
    logic [31:0] head_q, forwarded_head;
    logic forward_head;
    always_ff @(posedge clk) begin
        head_q <= bucket_head[prefetch_bucket];
        forwarded_head <= {pending_tag[26:5],span_count};
        forward_head <= pending_span && tag_bucket==prefetch_bucket;
    end
    wire [31:0] head_entry = forward_head ? forwarded_head : head_q;
    wire [9:0] head_word = head_entry[9:0];
`ifdef VERILATOR
    always @(posedge clk) if (!reset) begin
        if(pending_span && bucket_valid[tag_bucket]) assert(head_entry==bucket_head[tag_bucket]);
        if(read_bucket) assert(head_entry==bucket_head[bucket[4:0]]);
    end
`endif
    wire [9:0] span_address = state == TAG_BUCKET ? head_word : span_q.next_index;
    always_ff @(posedge clk) begin
        pending_span <= !reset && save_span;
        if (!reset && save_span) begin
            pending_tag <= saved_tag;
            pending_first <= saved_first;
            pending_last_x <= run_last_x;
        end
        if (reset || state == TAG_START) begin
            bucket_valid <= 0;
            span_count <= 0;
        end else if (pending_span) begin
            // The last of 1,024 singleton spans can occupy index 1,023.
            // The linked flag terminates a bucket independently of its index.
            spans[span_count] <= {pending_tag, pending_first, pending_last_x,
                                  bucket_valid[tag_bucket], head_word,
                                  pending_tag[26:5] == head_entry[31:10]};
            bucket_head[tag_bucket] <= {pending_tag[26:5],span_count};
            bucket_valid[tag_bucket] <= 1;
            span_count <= span_count + 1'b1;
        end
        if (read_bucket || read_link) span_q <= spans[span_address];
    end
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset)
        pending_span |-> state inside {TAG_SCAN, TAG_FLUSH, TAG_DRAIN});
    assert property (@(posedge clk) disable iff (reset) state == TAG_DRAIN |-> pending_span);
    assert property (@(posedge clk) disable iff (reset)
        pending_span |-> !omitted_rows[pending_first[5]]);
    assert property (@(posedge clk) disable iff (reset)
        resolve |-> !omitted_rows[span_first[5]]);
    assert property (@(posedge clk) disable iff (reset)
        save_span |-> !omitted_rows[saved_first[5]] && saved_first[4:0] <= run_last_x);
    assert property (@(posedge clk) disable iff (reset)
        tag_read |-> !omitted_rows[tag_address[5]]);
    assert property (@(posedge clk) disable iff (reset)
        state == TAG_SCAN && |omitted_rows |-> scan_pixel[9]);
    assert property (@(posedge clk) disable iff (reset)
        state == TAG_FLUSH && run_owner[27] |-> run_first[9:5] == 5'd31);
    assert property (@(posedge clk) disable iff (reset)
        state == REGION && have_header |-> !valid && header_witness == region_cursor);
    assert property (@(posedge clk) disable iff (reset)
        state == NEXT_HEADER |-> !have_header && valid && !last_region && !no_writeout &&
                                 address == region_cursor + (six ? 23'd20 : 23'd16));
    assert property (@(posedge clk) disable iff (reset)
        |omitted_rows |-> have_header && !held_header[14] && !last_region &&
                         !no_writeout && full_color_range && omitted_rows == discard_parity);
`endif
    assign tag_read = (state == TAG_START && raster_idle) ||
                      (state == TAG_SCAN && scan_advance_group && !scan_finish);
    assign tag_address = tile_pixel(state == TAG_START ? scan_begin : scan_next, omitted_rows);
    assign visibility = state == DRAW && list_word == 1 && !resolving;
    assign resolve = state == DRAW && list_word == 1 && resolving;
    // TAG_START clears cached_valid at each tile. Only the resident decoded
    // parameter record can provide repeated spans; a new record fetch cannot.
    logic reused_record;
    always_ff @(posedge clk) begin
        if (reset || state == TAG_START) reused_record <= 0;
        else if (install_record) reused_record <= repeat_record;
        if (install_record) begin
            requested <= span_q.tag;
            span_first <= span_q.first_pixel;
            span_last_x <= span_q.last_x;
            linked <= span_q.linked;
            link_repeats <= span_q.same_primitive;
        end
    end
    assign repeat_decoded = resolve && reused_record;
    assign clear_tile = state == CLEAR;
    // Dispatch from the registered clip flag, including the final Z.
    // Offer an ordinary modifier on the same cycle as a clip launch.
    logic mod_clip_required;
    wire direct_modifier = state == MOD_DISPATCH && !mod_clip_required;
    assign draw = state == DRAW || bg || direct_modifier || clip_draw;
    assign mip_d_adjust = tsp[11:8];
    assign regular_bilinear = !bg && bilinear &&
        (resolve || sorted_translucent) &&
        (tcw[29:27]==3'd1 || tcw[29:27]==3'd0 || (sorted_translucent && tcw[29:27]==3'd2));
    assign color_clamp = !bg && tsp[21];
    assign fog_mode = bg ? 2'd2 : tsp[23:22];
    assign sorted_translucent = state == DRAW && drawing_sorted;
    assign punch_through = state == DRAW && list_word == 5;
    assign write_tile = state == WRITEOUT;
    assign done = state == FINISH;
    assign fault = state == FAILED;
    logic mod_tile, mod_scope_loaded, mod_scope_touched, mod_finishing;
    logic mod_has_address, mod_scope_exclude;
    logic [22:0] mod_scope_start, mod_scope_end, mod_pointer_address;
`ifdef VERILATOR
    logic [22:0] mod_last_address;
    assert property (@(posedge clk) disable iff (reset)
        state==MOD_CLASSIFY && mod_has_address |-> block_ptr == mod_last_address);
`endif
    wire mod_active = MODIFIER_VOLUMES && mod_tile && list_word == 2;
    wire mod_decode = mod_active && state == VERTEX;
    // Test the raw binary32 words before the existing XY and reciprocal-depth
    // converters can independently saturate them. Keep the ordinary path for
    // representable modifier records. A finite -0 is equivalent to +0.
    wire clip_field = field_index == 2 ?
        rdata[30:23] >= 8'd135 || (rdata[31] && |rdata[30:0]) :
        rdata[30:23] >= 8'd144;
    if (MODIFIER_VOLUMES) begin : modifier_clip
        logic clip_last;
        always_ff @(posedge clk) begin
            if (reset || (state == MOD_HEADER && ready)) mod_clip_required <= 0;
            else if (mod_decode && ready && clip_field) mod_clip_required <= 1;
        end
        // A 40-byte ISP record steps this eight-way serial memo index by
        // five. The index affects locality only: the full raw geometry is
        // still compared before reusing a result, even at the same address.
        fes_holly_modifier_clip_memo #(.TILES_X(TILES_X), .TILES_Y(TILES_Y)) engine (
            .clk, .reset(reset || start || state == FAILED || !shadow_roster_valid),
            .start(state == MOD_DISPATCH && mod_clip_required && clip_ready), .ready(clip_ready),
            .cache_slot(mod_pointer_address[5:3]),
            .raw_write(mod_decode && ready), .raw_write_word({field_index[1:0],vertex_index}),
            .raw_write_data(rdata),
            .out_valid(clip_valid), .out_ready(clip_draw && accepted), .out_last(clip_last),
            .out_x(clip_x), .out_y(clip_y), .out_q(clip_q), .finishing(clip_finishing),
            .unsupported(clip_unsupported)
        );
`ifdef VERILATOR
        assert property (@(posedge clk) disable iff (reset || !shadow_roster_valid)
            mod_decode && ready && vertex_index==2 && field_index==2 |=>
                state==MOD_DISPATCH && mod_clip_required==$past(mod_clip_required || clip_field));
        assert property (@(posedge clk) disable iff (reset || !shadow_roster_valid)
            direct_modifier && !accepted |=> direct_modifier && $stable(triangle));
        assert property (@(posedge clk) disable iff (reset)
            state inside {MOD_DISPATCH, MOD_CLIP_NEXT} |-> mod_active);
        assert property (@(posedge clk) disable iff (reset || !shadow_roster_valid)
            state==MOD_DISPATCH |-> mod_active && draw==!mod_clip_required && modifier_draw==draw);
        assert property (@(posedge clk) disable iff (reset || !shadow_roster_valid)
            clip_draw && !accepted |=> clip_draw && $stable({clip_last,clip_x,clip_y,clip_q}));
`endif
    end else begin : no_modifier_clip
        assign mod_clip_required = 0;
        assign {clip_ready,clip_valid,clip_finishing,clip_unsupported,clip_x,clip_y,clip_q} = '0;
    end
    function automatic logic inside_modifier_record(input logic [22:2] addr, first);
        logic [17:0] delta;
        logic [16:0] pairs;
        logic [5:0] remainder;
        delta = addr[19:2]-first[19:2];
        pairs = delta[17:1];
        // A 40-byte record is ten words. 16 is 1 mod 5, so check the
        // five-digit hex sum rather than synthesizing a wide remainder.
        remainder = 6'(pairs[3:0])+6'(pairs[7:4])+6'(pairs[11:8])+6'(pairs[15:12])+6'(pairs[16]);
        return addr[22:20] == first[22:20] && !delta[0] && (remainder % 6'd5)==0;
    endfunction
    assign modifier_draw = mod_active && (direct_modifier || clip_draw);
    assign modifier_or = modifier_draw && !isp[26] && (|isp[31:29]);
    assign shadow_lookup_en = mod_active && state == MOD_SCOPE;
    assign shadow_command_valid = mod_active && (state == MOD_MERGE || state == MOD_APPLY);
    assign shadow_command = state == MOD_APPLY ? 2'd2 : {1'b0,mod_scope_exclude};
    // The opaque visibility test consumes the ISP word and XYZ. Fetch the
    // remaining material and vertex attributes only when a winning span resolves.
    wire depth_only = (list_word == 1 && !resolving) || mod_active;
    wire skip_modifier = list_word == 4 || (list_word == 2 && !mod_active);
    // Start the payload lookup on the same edge that installs word_ptr.
    // SORT_Z and all material/header/control requests keep the original bus.
    // A qualified sorted body starts both its ordinary batch read and the
    // raw-word preflight on the same edge. An old caption row lease may make
    // this new body wait without touching the old raster or drain owner.
    logic caption_collect;
    logic [10:0] caption_pg_header,caption_pg_end;
    // A whole record is shorter than a page. Its first vertex is on the
    // page of the header or on that of the last word, and wraps or leaves
    // the bank only if the last word does.
    wire [6:0] caption_last_word = vertex_offset + 7'(stride_words)*7'd3 - 7'd1;
    wire [23:11] caption_end_page = 13'(({1'b0,block_ptr[22:2]} + 22'(caption_last_word)) >> 9);
    wire [10:0] caption_snoop_page=batch_snoop_line[17:7];
    wire caption_first_snoop=batch_snoop &&
        (caption_snoop_page==block_ptr[21:11] || caption_snoop_page==caption_end_page[21:11]);
    // Same physical lease as the linear-caption candidate. VQ selection
    // uses separate wrapping-U and clamped-U point policies. Both require
    // a point RGBA4444 32x32 clamped-V material and the same raw preflight.
    wire caption_linear_material=tsp[18:13]==6'b001100 && tcw[31:26]==6'b000001;
    assign caption_point_vq=caption_allow_vq && tsp[18:17]==2'b00 &&
                            tsp[15:13]==3'b100 && tsp[5:0]==6'b010010 &&
                            tcw[31:26]==6'b010100;
    assign caption_vq_clamp_u=caption_point_vq && tsp[16];
    assign caption_begin_valid=caption_enable && state==SORT_VERTEX && drawing_sorted &&
        !depth_only && !resolving && isp[25] && (skip==3 || skip==4) &&
        (caption_linear_material || caption_point_vq) &&
        !tile_x[5] && !tile_y[5] &&
        batch_line_available && !caption_first_snoop && !caption_end_page[23] &&
        caption_end_page[22]==block_ptr[22];
    wire caption_start=caption_begin_valid && caption_begin_ready;
    wire sort_vertex_go=!caption_begin_valid || caption_begin_ready;
    assign caption_anchor_second=tri_index[0];
    assign caption_size_u=tsp[5:3];
    assign caption_size_v=tsp[2:0];
    assign caption_word_valid=caption_collect && uv_vertex_write && field_index<=4;
    assign caption_word_data=rdata;
    assign caption_constant=state==DRAW && drawing_sorted && !mod_active &&
        (&same_word(colors)) && (!offset_on || (&(same_word(offsets) | {{8{!offset_alpha}},24'd0})));
    assign caption_hazard=!batch_line_available || (batch_snoop &&
        (caption_snoop_page==caption_pg_header || caption_snoop_page==caption_pg_end));
    always_ff @(posedge clk) begin
        if(reset || start) caption_collect<=0;
        else if(caption_start) begin
            caption_collect<=1;
            caption_pg_header<=block_ptr[21:11];
            caption_pg_end<=caption_end_page[21:11];
        end else if(caption_hazard || (uv_vertex_write && vertex_index==2 && field_index==4))
            caption_collect<=0;
    end
    wire batch_submit = (state == SELECT_TRI && mask_bits[5] && !scan) ||
                        (state == SORT_VERTEX && sort_vertex_go);
    wire unused_batch_line_low = &{1'b0,batch_snoop_line[6:0]};
    // The line store serves repeated vertex reads and observes the same
    // write snoops as all other region words. Accept one word per edge.
    assign valid = (state inside {REGION, NEXT_HEADER, POINTER, OBJECT, HEADER, BG_HEADER,
                                   BG_COLOR, SORT_Z, MOD_HEADER, VERTEX}) &&
                   !(state == REGION && have_header) && !(state == POINTER && skip_modifier);
    // Both region headers and list pointers are committed cursor values.
    // Move the cursor on the same edges that advance the list and region.
    logic [22:0] list_step;
    always_comb begin
        list_step = 23'd4;
        if (list_word == 5)
            list_step = mod_tile ? -23'd12 : -23'd8;
        else if (six && mod_tile && list_word == 1)
            list_step = 23'd16;
        else if (six && !mod_tile && list_word == 2)
            list_step = 23'd12;
    end
    wire [22:0] region_step = state == NEXT_REGION && six ? 23'd8 :
                              state == NEXT_LIST ? list_step : 23'd4;
    wire [22:0] next_region_cursor = region_cursor + region_step;
    // Start from the next retained descriptor, or read it through
    // the same snooped region line. Never speculate across a tile that
    // might require a real background or a previous tile's contents.
`ifdef FES_DE25_HOLLY_FP_DEPTH
    logic cleared_tile;
    always_ff @(posedge clk) begin
        if (reset || start || state==REGION) cleared_tile<=0;
        else if (state==CLEAR && accepted) cleared_tile<=1;
    end
    // Derive the speculative background only from the same tile clear.
    // Reused-color tiles have no matching scrub event to prime the page.
    assign p_prime = state == TAG_START && raster_idle && !last_region && cleared_tile &&
        (!have_header || (!held_header[15] && !held_header[14] && !held_header[12] &&
              held_header[5:0]<28 && held_header[11:6]<15)) &&
        (!bg_enabled || (bg_uniform && fold_background));
`else
    assign p_prime=0;
`endif
    assign p_held=have_header;
    assign p_x=held_header[5:0];
    assign p_y=held_header[11:6];
    assign p_six=six;
    // A sort scan uses its own Z key, not the vertex decoder or the
    // raw depth plane. Re-open the spare walk between sorted batches.
    assign p_window = (resolving && list_word==1 && state!=NEXT_LIST) ||
        (scan && (state inside {POINTER,OBJECT,HEADER,SELECT_TRI,SORT_Z,SORT_KEY,SORT_INSERT,SORT_STORE}));
    assign p_screen=screen_coordinate;
    // A linked transition pins the following primitive for every
    // blocked DRAW. Prime its parameter cache at spare port priority.
    // While rasterizing, inspect the next parameter line when the old
    // draw no longer needs the object RAM. This only feeds the lead port.
    wire hinted_sorted = drawing_sorted && output_index < entry_count;
    wire ahead_next = !resolving && !drawing_sorted && !bg &&
        (state==DRAW || state==MOD_DISPATCH || state==SORT_INSERT);
    logic [22:4] next_page;
    logic next_issue;
    always_ff @(posedge clk) if (!reset && ahead_next && lead_index==0) begin
        next_issue <= (!p_rdata[31] && (p_rdata[23:21] inside {1,3,4})) ||
                      (mod_active && p_rdata[31:25] == 7'h40 && p_rdata[23:21]==0);
        next_page <= origin[22:4] + p_rdata[20:2];
    end
    wire hint_obj=ahead_next && (lead_index==0 || next_issue);
    wire hint_sorted=state==DRAW && !resolving && hinted_sorted;
    assign lead=(state==DRAW && resolving && linked && !repeat_record) || hint_sorted || hint_obj;
    wire param_lead=state!=DRAW || (!resolving && !drawing_sorted);
    wire [18:0] lead_head=param_lead ? next_page :
                              resolving ? span_q.tag[26:8] : sort_read_q.base[22:4];
    wire [2:0] lead_add=param_lead ? lead_index-3'd1 : lead_index;
    wire [22:0] predicted=param_lead && lead_index==0 ? object_ptr :
                          {lead_head + 19'(lead_add),4'd0};
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset) lead |-> !valid);
`endif
    // A speculative span or object hint can prime the RAM only. Keep
    // its tag RAM and address adder out of the binner's demand grant.
    logic [22:0] demand_address;
    always_comb case (state)
        REGION, POINTER: demand_address = region_cursor;
        NEXT_HEADER, TAG_START: demand_address = header_address;
        OBJECT: demand_address = object_ptr;
        default: demand_address = word_ptr;
    endcase
    assign demand_line = demand_address[22:4];
    always_comb case (state)
        TAG_LOAD: address = {requested[26:6],2'b00};
        DRAW, MOD_DISPATCH, SORT_INSERT: address = predicted;
        default: address = demand_address;
    endcase
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset) valid |-> address[22:4] == demand_line);
`endif

    // Keep tag lookup and the bus handshake out of the shifter inputs.
    // Only decode_valid and the caller's coordinate grant publish them.
    wire vertex_word = state == VERTEX && ready;
    always_ff @(posedge clk) begin
        decode_valid <= !reset && vertex_word;
        decode_word <= p_coord ? p_rdata : rdata;
        decode_field <= p_coord ? 3'd0 : field_index;
        decode_vertex <= vertex_index;
        if (decode_valid) begin
            case (decode_field)
                0: begin
                    x[decode_vertex] <= screen_coordinate;
                    wide_x[decode_vertex] <= screen_wide;
                end
                1: begin
                    y[decode_vertex] <= screen_coordinate;
                    wide_y[decode_vertex] <= screen_wide;
                end
                2: z[decode_vertex] <= vertex_depth;
                default: ;
            endcase
        end
    end
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset)
        vertex_word |=> decode_valid &&
            {decode_word,decode_vertex,decode_field}==$past({rdata,vertex_index,field_index}));
    assert property (@(posedge clk) disable iff (reset) !vertex_word |=> !decode_valid);
    assert property (@(posedge clk) disable iff (reset) p_coord |-> !vertex_word && p_window);
    assert property (@(posedge clk) disable iff (reset) p_commit |-> state==CLEAR && accepted &&
        !resolving && list_word==1 && (!bg_enabled || fold_background));
    assert property (@(posedge clk) disable iff (reset)
        state==DRAW && !accepted |=> $stable(triangle));
    assert property (@(posedge clk) disable iff (reset)
        state==DRAW && resolving && !accepted |=> $stable({span_q,span_first,span_last_x,linked}));
    assert property (@(posedge clk) disable iff (reset)
        state==TAG_LOAD |-> !cached_valid || cached!=requested);
    assert property (@(posedge clk) disable iff (reset)
        state==DRAW && decode_valid |-> final_z || decode_field>=3);
`endif
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset)
        vertex_word |-> valid && ready);
`endif
`ifndef FES_DE25_HOLLY_FP_DEPTH
    // No speculative raw-depth port exists on the fixed-point walker.
    wire unused_page_inputs = &{1'b0,p_record,p_slot};
`endif
`ifdef FES_DE25_HOLLY_FP_DEPTH
    // Keep the submitted FP32 geometry until the raster accepts this triangle.
    // The clipping engine publishes screen coordinates in Q12.14 and depth in Q8.24.
    (* ramstyle="MLAB, no_rw_check" *) logic [31:0] raw_geometry [16];
    logic [31:0] raw_geometry_q, clipped_word;
    logic clipped_read;
    // One vertex, then one of its three words.
    wire [83:0] clip_word = depth_read_address[3] ? {clip_q[2],clip_y[2],clip_x[2]} :
                            depth_read_address[2] ? {clip_q[1],clip_y[1],clip_x[1]} :
                                                    {clip_q[0],clip_y[0],clip_x[0]};
    // The raw RAM is synchronous. Publish each word only after its write
    // edge, and qualify the returned payload with the matching presence bit.
    logic [15:0] depth_written;
    assign depth_offer = (state == VERTEX || state == DRAW) &&
                         !mod_active && !resolving && list_word inside {1,3,5};
    always_ff @(posedge clk) begin
        if (reset || accepted || start) depth_written <= 0;
        else if (state == VERTEX && vertex_word && field_index <= 2)
            depth_written[{vertex_index,field_index[1:0]}] <= 1;
        depth_present <= depth_written[depth_read_address];
    end
    always_ff @(posedge clk) begin
        // A resolve uses the winner's stored depth. The depth setup RAM
        // is therefore free for the next visibility candidate throughout
        // this pass. Its presence bits remain private to the ordinary walk.
        if (!reset && (p_record || (!resolving && vertex_word && field_index<=2)))
            raw_geometry[p_record ? p_slot : {vertex_index,field_index[1:0]}] <= p_record ? p_rdata : rdata;
        raw_geometry_q <= raw_geometry[depth_read_address];
        clipped_read <= clip_draw;
        clipped_word <= depth_read_address[1] ? clip_word[83:52] :
                        {6'd0,depth_read_address[0] ? clip_word[51:26] : clip_word[25:0]};
    end
    assign depth_read_data = clipped_read ? clipped_word : raw_geometry_q;
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff(reset)
        p_record |-> (resolving || scan) && !depth_offer && !vertex_word && !clip_draw);
`endif
    assign depth_clipped = clip_draw;
    assign depth_background = bg;
`endif
    wire q_capture = state==VERTEX && vertex_word && field_index==2;
    wire q_align = !depth_only && isp[25] &&
                  ((state==VERTEX && vertex_word && vertex_index==2 && field_index>=3 && field_index<=5) ||
                   state==TEX_Q_TAIL);
    wire [1:0] align_vertex = state==TEX_Q_TAIL ? uv_point : 2'(field_index - 3'd3);
    wire [7:0] align_delta = max_exponent - exponent[align_vertex];
    wire [23:0] raw_significand = {|rdata[30:23],rdata[22:0]};
    // Capture in vertex order, then rotate the same three words through
    // the aligner in order. Each pass makes one full revolution, even
    // when the final two alignments are performed by TEX_Q_TAIL.
    // A one-hot scale shifts a 24-bit mantissa without rounding.
    // On a delta of 24 or more all output bits must be zero.
    wire [23:0] align_factor = 24'h800000 >> align_delta;
    (* multstyle = "dsp" *) wire [46:0] aligned_product = significand[0] * align_factor;
    wire [23:0] aligned_significand = aligned_product[46:23];
    wire unused_alignment = &{1'b0,aligned_product[22:0]};
    always_ff @(posedge clk) begin
        if(!reset && (q_capture || q_align)) begin
            significand[0] <= significand[1];
            significand[1] <= significand[2];
            significand[2] <= q_align ? aligned_significand : raw_significand;
        end
    end
`ifdef VERILATOR
    logic [2:0][23:0] raw_q_witness;
    always_ff @(posedge clk)
        if (!reset && q_capture) raw_q_witness[vertex_index] <= raw_significand;
    assert property (@(posedge clk) disable iff (reset)
        q_align |-> !q_capture && significand[0]==raw_q_witness[align_vertex]);
    for(genvar vtx=0;vtx<3;vtx++) begin : q_proof
        wire [7:0] witness_shift = max_exponent - exponent[vtx];
        wire [23:0] expected = (|witness_shift[7:5]) ? 24'b0 :
                                     raw_q_witness[vtx] >> witness_shift[4:0];
        assert property (@(posedge clk) disable iff (reset)
            state==DRAW && !depth_only && isp[25] |-> texture_depth[vtx]==expected);
    end
    assert property (@(posedge clk) disable iff (reset)
        state==TEX_Q_TAIL |-> isp[25] && !depth_only && (uv_point==1 || uv_point==2));
`endif
    wire uv_vertex_write = !reset && vertex_word && !mod_decode;
    wire uv_rebase_write = !reset && state == UV_REBASE;
    // A mirror period is 2^15 units. Low bits and parity never
    // change during rebasing, so only select the eleven high bits.
    wire [10:0] uv_upper = uv_rebase_write ? axis_uv[25:15]-uv_origin : decoded_uv[25:15];
    for (genvar n = 0; n < 3; n++) begin : uv_payload
        wire vertex_here = decode_valid && decode_vertex == 2'(n);
        wire rebase_here = uv_rebase_write && uv_point == 2'(n);
        always_ff @(posedge clk) begin
            if ((vertex_here && decode_field == 3 && isp[25]) || (rebase_here && !uv_axis))
                wide_u[n][25:15] <= uv_upper;
            if (vertex_here && decode_field == 3 && isp[25]) wide_u[n][14:0] <= decoded_uv[14:0];
            if ((vertex_here && decode_field == 4) || (rebase_here && uv_axis))
                wide_v[n][25:15] <= uv_upper;
            if (vertex_here && decode_field == 4) wide_v[n][14:0] <= decoded_uv[14:0];
        end
    end
    always_ff @(posedge clk) begin
        if (!reset && state == SELECT_TRI && mask_bits[5]) minimum_z <= 32'h7f800000;
        else if (!reset && state == SORT_Z && ready && rdata < minimum_z) minimum_z <= rdata;

        if (!reset && state == TAG_START && raster_idle) run_owner <= '0;
        else if (!reset && state == TAG_SCAN) run_owner <= scan_run_owner;
    end

    always_ff @(posedge clk) begin
        if (reset) begin
            state <= IDLE;
            have_header <= 0;
            omitted_rows <= 0;
            mod_tile <= 0;
        end else if (mod_active && !shadow_roster_valid) state <= FAILED;
        else case (state)
            IDLE: if (start) begin
                region_cursor <= region_base;
                origin <= {render_context[2:0],20'd0};
                type_two <= six_words;
                first_region <= 1;
                six <= six_words;
                presort <= feed_presort;
                texture_stride <= stride_32;
                bg_enabled <= 0;
                bg_z <= background_depth;
                block_ptr <= {render_context[2:0],20'd0} + {background_tag[23:3],2'b00};
                record_word <= 0;
                bg_first_color <= 6'd6 + {1'b0,background_tag[2:0],2'b00};
                vertex_index <= 0;
                state <= background_tag[26:24] == 1 ? BG_HEADER : REGION;
            end
            BG_HEADER: if (ready) begin
                bg_enabled <= !rdata[25];
                bg_gouraud <= rdata[23];
                record_word <= {1'b0,bg_first_color};
                state <= rdata[25] ? REGION : BG_COLOR;
            end
            BG_COLOR: if (ready) begin
                bg_colors[vertex_index] <= rdata;
                vertex_index <= vertex_index + 1'b1;
                record_word <= next_record_word;
                if (vertex_index == 1) bg_first_match <= color_matches_first;
                if (vertex_index == 2) begin
                    bg_uniform <= !bg_gouraud || (bg_first_match && color_matches_first);
                    state <= REGION;
                end
            end
            BG_FIRST: if (accepted) state <= BG_SECOND;
            BG_SECOND: if (accepted) state <= POINTER;
            REGION: if (ready || have_header) begin
                header_carry[0] <= header_cross;
                header_carry[1] <= header_cross && &region_cursor[10:5];
                header_carry[2] <= header_cross && &region_cursor[16:5];
                region_cursor <= next_region_cursor;
                // Windows CE can supply six-word tiles in type-one mode.
                // Only infer the longer layout for an initial presorted
                // no-writeout pass. PreSort alone does not change type one.
                if (first_region) six <= header_six;
                first_region <= 0;
                auto_sort <= !(type_two ? region_flags[29] : presort);
                entry_count <= 0;
                output_index <= 0;
                scan_ordinal <= '1;
                have_cutoff <= 0;
                more_entries <= 0;
                drawing_sorted <= 0;
                // Only fold tiles fully covered by the two background triangles.
                fold_background <= bg_enabled && bg_uniform && region_xy[7:2] < 28 && region_xy[13:8] < 15;
                tile_x <= region_xy[7:2];
                tile_y <= region_xy[13:8];
                last_region <= region_flags[31];
                no_writeout <= region_flags[28];
                mod_tile <= MODIFIER_VOLUMES && shadow_roster_valid && !region_flags[30];
                resolving <= 0;
                saw_opaque <= 0;
                list_word <= 1;
                have_header <= 0;
                omitted_rows <= 0;
`ifdef VERILATOR
                header_witness <= region_cursor + (header_six ? 23'd24 : 23'd20);
`endif
                state <= region_flags[30] ? POINTER : check_next ? NEXT_HEADER : CLEAR;
            end
            NEXT_HEADER: if (ready) begin
                held_header <= {rdata[31:28],rdata[13:2]};
                have_header <= 1;
                // Preserve both parities if the following region can reuse
                // colors. The last region always leaves a complete tile.
                omitted_rows <= rdata[30] ? 2'b00 : discard_parity;
                state <= CLEAR;
            end
            CLEAR: if (accepted) begin
                if (p_commit) begin
                    saw_opaque <= 1;
                    if (!p_resume) state <= NEXT_LIST;
                    else begin
                        object_ptr <= {p_object,2'b00};
                        if (!p_block_live) state <= OBJECT;
                        else begin
                            block_ptr <= {p_block,2'b00};
                            object_shadow <= p_shadow;
                            mask_bits <= p_mask;
                            tri_index <= p_idx;
                            skip <= p_skip;
                            record_word <= 0;
                            header_word <= 0;
                            state <= HEADER;
                        end
                    end
                end else state <= bg_enabled && !fold_background ? BG_FIRST : POINTER;
            end
            POINTER: if (skip_modifier) state <= NEXT_LIST;
            else if (ready) begin
                object_ptr <= rdata[22:0];
                state <= rdata[31] ? NEXT_LIST : OBJECT;
                if (mod_active) begin
                    shadow_lookup_index <= 0;
                    mod_scope_loaded <= 0;
                    mod_scope_touched <= 0;
                    mod_has_address <= 0;
                    mod_finishing <= 0;
                end
            end
            OBJECT: if (ready) begin
                if (rdata[31:29] == 7) begin
                    object_ptr <= rdata[22:0];
                    if (rdata[28]) begin
                        if (mod_active && mod_scope_touched) begin
                            mod_finishing <= 1;
                            state <= MOD_MERGE;
                        end else state <= scan ? SORT_FETCH : NEXT_LIST;
                    end
                end else if (mod_active && rdata[31:25] == 7'h40 && rdata[23:21] == 0) begin
                    // This is the native dedicated modifier object entry,
                    // not an ordinary strip or an object linked-list word.
                    object_ptr <= object_ptr + 4;
                    mod_pointer_address <= origin + {rdata[20:0],2'b00};
                    state <= mod_scope_loaded ? MOD_CLASSIFY : MOD_SCOPE;
                end else if (!rdata[31] && (list_word inside {1,3,5}) && (rdata[23:21] inside {1,3,4})) begin
                    object_ptr <= object_ptr + 4;
                    object_shadow <= rdata[24];
                    mask_bits <= rdata[30:25];
                    skip <= rdata[23:21];
                    tri_index <= 0;
                    block_ptr <= origin + {rdata[20:0],2'b00};
                    record_word <= 0;
                    header_word <= 0;
                    state <= scan ? SELECT_TRI : HEADER;
                end else state <= FAILED;
            end
            MOD_SCOPE: if (!shadow_roster_valid || 6'(shadow_lookup_index)>=shadow_scope_count) state <= FAILED;
                       else state <= MOD_WAIT;
            MOD_WAIT: if (shadow_lookup_valid) begin
                mod_scope_start <= shadow_lookup_start;
                mod_scope_end <= shadow_lookup_end;
                mod_scope_exclude <= shadow_lookup_exclude;
                mod_scope_loaded <= 1;
                state <= MOD_CLASSIFY;
            end
            MOD_CLASSIFY: begin
                if (!shadow_roster_valid || (mod_has_address && mod_pointer_address<=block_ptr) ||
                    mod_pointer_address<mod_scope_start) state <= FAILED;
                else if (mod_pointer_address>mod_scope_end) begin
                    if (mod_scope_touched) state <= MOD_MERGE;
                    else if (6'(shadow_lookup_index)+6'd1>=shadow_scope_count) state <= FAILED;
                    else begin
                        shadow_lookup_index <= shadow_lookup_index + 1'b1;
                        mod_scope_loaded <= 0;
                        state <= MOD_SCOPE;
                    end
                end else if (!inside_modifier_record(mod_pointer_address[22:2],mod_scope_start[22:2])) state <= FAILED;
                else begin
                    // The record base stays in place until the next modifier
                    // object, which must have a higher address.
`ifdef VERILATOR
                    mod_last_address <= mod_pointer_address;
`endif
                    mod_has_address <= 1;
                    mod_scope_touched <= 1;
                    record_word <= 0;
                    block_ptr <= mod_pointer_address;
                    tri_index <= 0;
                    skip <= 0;
                    state <= MOD_HEADER;
                end
            end
            MOD_HEADER: if (ready) begin
                isp <= rdata;
                tsp <= 0;
                tcw <= 0;
                record_word <= next_record_word;
                field_index <= 0;
                vertex_index <= 0;
                // This path qualifies unculled scopes without a TA user clip.
                if (rdata[28:27]!=0 || rdata[31:29]>2) state <= FAILED;
                else state <= VERTEX;
            end
            MOD_DISPATCH: if (mod_clip_required) begin
                if (clip_ready) state <= MOD_CLIP_NEXT;
            end else if (accepted) state <= OBJECT;
            // This state retains list 2 and its modifier tile. The
            // roster-loss check above takes precedence over FINISH.
            MOD_CLIP_NEXT: if (!start && clip_finishing)
                state <= clip_unsupported ? FAILED : OBJECT;
            MOD_MERGE: if (shadow_command_ready) begin
                mod_scope_touched <= 0;
                if (mod_finishing) state <= MOD_APPLY;
                else if (6'(shadow_lookup_index)+6'd1>=shadow_scope_count) state <= FAILED;
                else begin
                    shadow_lookup_index <= shadow_lookup_index + 1'b1;
                    mod_scope_loaded <= 0;
                    state <= MOD_SCOPE;
                end
            end
            MOD_APPLY: if (shadow_command_ready) state <= NEXT_LIST;
            HEADER: if (ready) begin
                case (header_word)
                    0: isp <= rdata;
                    1: tsp <= rdata;
                    default: begin
                        tcw <= rdata;
                        // StrideSel overlaps the palette bank. Resolve it
                        // only for linear, non-indexed textures.
                        if (!rdata[29] && rdata[26] && rdata[25])
                            tcw[25:21] <= texture_stride;
                    end
                endcase
                record_word <= next_record_word;
                header_word <= header_word + 1'b1;
                // The raster supports per-channel upper RGB bounds only.
                // Reject nonzero minima or restricted alpha before shading.
                if (header_word == 1 && rdata[21] && !clamp_supported) state <= FAILED;
                // Presorted NEVER rejects the whole strip. Autosort instead
                // compares GEQUAL, so keep its sorted entries for drawing.
                else if (header_word == 0 && list_word == 3 && !auto_sort && rdata[31:29] == 0)
                    state <= OBJECT;
                else if (depth_only || header_word == 2) state <= (drawing_sorted || resolving) ? SORT_VERTEX : SELECT_TRI;
            end
            SELECT_TRI: if (mask_bits == 0) state <= OBJECT;
            else if (!mask_bits[5]) begin
                mask_bits <= mask_bits << 1;
                tri_index <= tri_index + 1'b1;
            end else begin
                record_word <= vertex_start;
                vertex_index <= 0;
                field_index <= 0;
                state <= scan ? SORT_Z : VERTEX;
            end
            SORT_Z: if (ready) begin
                vertex_index <= vertex_index + 1'b1;
                record_word <= next_record_word;
                if (vertex_index == 2) begin
                    candidate_triangle <= tri_index;
                    scan_ordinal <= scan_ordinal + 1'b1;
                    state <= SORT_KEY;
                end
            end
            SORT_KEY: begin
                if (have_cutoff && candidate <= cutoff) state <= SELECT_TRI;
                else if (entry_count == 6'(BATCH) && !sort_new_earlier) begin
                    more_entries <= 1;
                    state <= SELECT_TRI;
                end else begin
                    insertion <= sort_first_slot;
                    if (entry_count == 6'(BATCH)) more_entries <= 1;
                    else entry_count <= entry_count + 1'b1;
                    state <= SORT_INSERT;
                end
                mask_bits <= mask_bits << 1;
                tri_index <= tri_index + 1'b1;
            end
            SORT_INSERT: if (sort_shift) begin
                insertion <= insertion - 1'b1;
            end else state <= SORT_STORE;
            SORT_STORE: state <= SELECT_TRI;
            SORT_FETCH: state <= SORT_DISPATCH;
            SORT_DISPATCH: if (output_index < entry_count) begin
                block_ptr <= sort_read_q.base;
                record_word <= 0;
                skip <= MODIFIER_VOLUMES ? (sort_read_q.stride_skip[1:0]==0 ?
                        3'd4 : {1'b0,sort_read_q.stride_skip[1:0]}) : sort_read_q.stride_skip;
                if (MODIFIER_VOLUMES) object_shadow <= sort_read_q.stride_skip[2];
                tri_index <= sort_read_q.triangle_index;
                header_word <= 0;
                drawing_sorted <= 1;
                output_index <= output_index + 1'b1;
                state <= HEADER;
            end else if (more_entries) begin
                // HEADER does not read beyond the final entry. The last
                // dispatched key is still the exact boundary for rescan.
                cutoff <= sort_read_q.key;
                have_cutoff <= 1;
                entry_count <= 0;
                output_index <= 0;
                scan_ordinal <= '1;
                more_entries <= 0;
                drawing_sorted <= 0;
                state <= POINTER;
            end else begin
                drawing_sorted <= 0;
                state <= NEXT_LIST;
            end
            SORT_VERTEX: if(sort_vertex_go) begin
                record_word <= vertex_start;
                vertex_index <= 0;
                field_index <= 0;
                state <= VERTEX;
            end
            VERTEX: if (vertex_word) begin
                record_word <= next_record_word;
                case (field_index)
                    2: begin
                        exponent[vertex_index] <= rdata[30:23];
                    end
                    3: if (isp[25]) begin
                        over_u[vertex_index] <= over_uv;
                    end else begin
                        // Override every untextured vertex before Gouraud
                        // interpolation. The original depth and TSP survive.
                        colors[vertex_index] <= {keep_color ? 8'd0 : force_alpha ? 8'hff : rdata[31:24],
                                                 rdata[23:0]};
                    end
                    4: begin
                        over_v[vertex_index] <= over_uv;
                    end
                    5: colors[vertex_index] <= rdata;
                    6: offsets[vertex_index] <= rdata;
                    default: ;
                endcase
                if (depth_only ? field_index == 2 : field_index == skip+3'd2) begin
                    field_index <= 0;
                    vertex_index <= vertex_index + 1'b1;
                    if (vertex_index == 2) begin
                        uv_axis <= !repeat_u;
                        uv_point <= 0;
                        if (mod_active) state <= MOD_DISPATCH;
                        else if (!depth_only && isp[25] && skip==1) begin
                            // The unusual stride has one post-Z word. Finish
                            // the remaining two folds before offering DRAW.
                            uv_point <= 1;
                            state <= TEX_Q_TAIL;
                        end else state <= !depth_only && isp[25] && skip >= 3 && (repeat_u || repeat_v) ? UV_RANGE : DRAW;
                    end
                end else field_index <= field_index + 1'b1;
            end
            TEX_Q_TAIL: begin
                uv_point <= uv_point + 1'b1;
                if (uv_point==2) state <= DRAW;
            end
            UV_RANGE: begin
                if (uv_point == 0 || axis_uv < minimum_uv) minimum_uv <= axis_uv;
                if (uv_point == 0 || axis_uv > maximum_uv) maximum_uv <= axis_uv;
                uv_point <= uv_point + 1'b1;
                if (uv_point == 2) state <= UV_BASE;
            end
            UV_BASE: begin
                uv_origin <= centered_uv;
                uv_point <= 0;
                state <= UV_REBASE;
            end
            UV_REBASE: begin
                if (uv_point == 2) begin
                    uv_point <= 0;
                    state <= !uv_axis && repeat_v ? UV_RANGE : DRAW;
                    uv_axis <= 1;
                end else uv_point <= uv_point + 1'b1;
            end
            DRAW: if (accepted) begin
                if (resolving) state <= !linked ? TAG_BUCKET :
                                        repeat_record ? DRAW : TAG_LOAD;
                else begin
                    if (visibility) saw_opaque <= 1;
                    mask_bits <= mask_bits << 1;
                    tri_index <= tri_index + 1'b1;
                    if (drawing_sorted) state <= SORT_FETCH;
                    else if (!(|mask_bits[4:0])) state <= OBJECT;
                    else if (mask_bits[4]) begin
                        vertex_index <= 0;
                        field_index <= 0;
                        record_word <= vertex_start;
                        state <= VERTEX;
                    end else state <= SELECT_TRI;
                end
            end
            NEXT_LIST: if (list_word == 1 && saw_opaque && !resolving) begin
                resolving <= 1;
                state <= TAG_START;
            end else if (list_word == 4)
                state <= no_writeout ? NEXT_REGION : WRITEOUT;
            else begin
                resolving <= 0;
                region_cursor <= next_region_cursor;
                // In a six-word region the PT pointer is stored last, but
                // its accepted fragments must set depth before transparency.
                if (mod_tile) list_word <= list_word == 1 && six ? 3'd5 :
                                          list_word == 5 ? 3'd2 : list_word + 1'b1;
                else list_word <= list_word == 5 ? 3'd3 :
                                  list_word == 2 && six ? 3'd5 : list_word + 1'b1;
                state <= POINTER;
            end
            TAG_START: if (raster_idle) begin
                scan_pixel <= scan_begin;
                cached_valid <= 0;
                state <= TAG_SCAN;
            end
            // The held owner beat advances after all lanes have been consumed.
            TAG_SCAN: begin
                scan_pixel <= scan_next;
                if (scan_finish) state <= TAG_FLUSH;
                run_first <= scan_run_first;
            end
            TAG_FLUSH: begin
                bucket <= 0;
                // Any earlier record commits on this edge. Wait one more
                // cycle only when flush itself emits the final valid span.
                state <= save_span ? TAG_DRAIN : TAG_BUCKET;
            end
            TAG_DRAIN: state <= TAG_BUCKET;
            TAG_BUCKET: if (bucket[5]) state <= NEXT_LIST;
            else begin
                bucket <= bucket + 1'b1;
                if (bucket_valid[bucket[4:0]]) state <= TAG_RECORD;
            end
            TAG_RECORD: state <= TAG_LOAD;
            TAG_LOAD: begin
                block_ptr[22:2] <= requested[26:6];
                skip <= MODIFIER_VOLUMES ? (requested[4:3]==0 ? 3'd4 : {1'b0,requested[4:3]})
                                         : requested[5:3];
                if (MODIFIER_VOLUMES) object_shadow <= requested[5];
                tri_index <= requested[2:0];
                block_ptr[1:0] <= 0;
                record_word <= 0;
                header_word <= 0;
`ifdef VERILATOR
                cached <= requested;
`endif
                cached_valid <= 1;
                state <= HEADER;
            end
            WRITEOUT: if (accepted) state <= NEXT_REGION;
            NEXT_REGION: begin
                region_cursor <= next_region_cursor;
                state <= last_region ? FINISH : REGION;
            end
            FINISH: state <= IDLE;
            default: ;
        endcase
    end
    wire unused_fields = &{1'b0, render_context[3],isp,tsp,tcw};
endmodule

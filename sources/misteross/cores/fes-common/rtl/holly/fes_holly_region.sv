// Walk the software-built region array, then the TA's linked object lists.
module fes_holly_region #(parameter int TILES_X = 20, TILES_Y = 15, TAG_LANES = 1) (
    input logic clk, reset, start,
    input logic [22:0] region_base,
    input logic [3:0] render_context,
    input logic six_words, feed_presort, full_color_range,
    input logic [4:0] stride_32,
    input logic [26:0] background_tag,
    input logic [31:0] background_depth,
    output logic valid,
    output logic [22:0] address,
    input logic ready,
    input logic [31:0] rdata,
    // These are the existing physical-write observation and frame fences.
    input logic batch_line_available, batch_snoop,
    input logic [17:0] batch_snoop_line,
    input logic batch_allow_hit,
    output logic clear_tile, draw, write_tile, done, fault,
    output logic [31:0] clear_argb, clear_depth,
    output logic visibility, resolve, sorted_translucent, punch_through, repeat_decoded,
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
    output logic wide_coordinates,
    output logic [268:0] triangle,
    output logic [88:0] material,
    output logic [2:0][23:0] texture_depth,
    output logic [2:1][31:0] argb,
    output logic [2:0][31:0] offset_argb,
    output logic [1:0] uv_half,
    output logic [2:0][17:0] u,v
);
    import fes_holly_coords::*;
    typedef enum logic [5:0] {IDLE, REGION, CLEAR, POINTER, OBJECT, SELECT_TRI,
        HEADER, VERTEX, DRAW, NEXT_LIST, WRITEOUT, NEXT_REGION, FINISH, FAILED, BG_HEADER, BG_COLOR, BG_FIRST, BG_SECOND,
        SORT_Z, SORT_KEY, SORT_INSERT, SORT_STORE, SORT_FETCH, SORT_DISPATCH, SORT_VERTEX, TAG_START, TAG_SCAN, TAG_FLUSH, TAG_LOAD,
        UV_RANGE, UV_BASE, UV_REBASE, TAG_BUCKET, TAG_RECORD} state_t;
    state_t state;
    logic [22:0] region_ptr, object_ptr, block_ptr, word_ptr;
    logic [22:0] origin;
    logic [2:0] list_word, field_index, skip;
    logic [1:0] vertex_index, header_word;
    logic [2:0] tri_index;
    logic [5:0] mask_bits;
    logic six, presort, last_region, no_writeout;
    logic [31:0] isp,tsp,tcw;
    logic [4:0] texture_stride;
    logic [2:0][31:0] colors;
    logic signed [2:0][31:0] x,y;
    logic [2:0] wide_x, wide_y;
    logic [31:0] batch_vertex_data;
    // X/Y, UV and depth arrive on different vertex fields. Share one
    // significand shift while retaining each conversion's rounding and range.
    wire [7:0] vertex_exponent = batch_vertex_data[30:23];
    wire [8:0] vertex_scale = {1'b0, vertex_exponent} + (field_index == 3'd2 ? 9'd10 : 9'd0);
    wire [32:0] vertex_twice = {1'b1, batch_vertex_data[22:0], 9'b0} >> (144 - vertex_scale);
    wire signed [31:0] vertex_rounded = 32'((vertex_twice + 1'b1) >> 1);
    wire signed [31:0] screen_coordinate = vertex_exponent < 112 ? 32'sd0 :
        vertex_exponent >= 144 ? (batch_vertex_data[31] ? 32'sh80000000 : 32'sh7fffffff) :
        batch_vertex_data[31] ? -vertex_rounded : vertex_rounded;
    wire [24:0] vertex_uv_magnitude = vertex_exponent < 113 ? 25'd0 :
        vertex_exponent > 136 ? 25'h100_0000 : vertex_twice[25:1];
    wire [31:0] vertex_depth = batch_vertex_data[31] || vertex_exponent < 103 ? 32'd0 :
        vertex_exponent > 134 ? 32'hffff_ffff : vertex_twice[32:1];
    localparam logic signed [31:0] NORMAL_MAX = (1 << 25)-1;
    localparam logic signed [31:0] NORMAL_MIN_X = -(1 << 25) + ((TILES_X-1) << 19);
    localparam logic signed [31:0] NORMAL_MIN_Y = -(1 << 25) + ((TILES_Y-1) << 19);
    logic [2:0][25:0] wide_u, wide_v;
    logic [2:0] over_u, over_v;
    logic uv_axis;
    logic [1:0] uv_point;
    logic signed [25:0] minimum_uv, maximum_uv, uv_origin;
    wire signed [25:0] decoded_uv_unsigned = $signed({1'b0, vertex_uv_magnitude});
    wire signed [25:0] decoded_uv = batch_vertex_data[31] ? -decoded_uv_unsigned : decoded_uv_unsigned;
    wire over_uv = decoded_uv[25:18] != {8{decoded_uv[17]}};
    wire repeat_u = !tsp[16] && (|over_u);
    wire repeat_v = !tsp[15] && (|over_v);
    wire signed [25:0] axis_uv = $signed(uv_axis ? wide_v[uv_point] : wide_u[uv_point]);
    // Choose the even integer nearest the center of the triangle's UV range.
    // Translating all vertices together preserves perspective interpolation
    // and both ordinary wrapping and two-period mirrored wrapping.
    wire signed [10:0] centered_uv = 11'((27'(minimum_uv) + 27'(maximum_uv) + 27'sd32768) >>> 16);
    wire [2:0] u_over_q14, v_over_q14, u_over_q13, v_over_q13;
    assign uv_half[0] = !bg && isp[25] && tsp[13] && !tsp[16] && (|u_over_q14) && !(|u_over_q13);
    assign uv_half[1] = !bg && isp[25] && tsp[13] && !tsp[15] && (|v_over_q14) && !(|v_over_q13);
    for (genvar i = 0; i < 3; i++) begin : narrow_uv
        assign u_over_q14[i] = wide_u[i][25:18] != {8{wide_u[i][17]}};
        assign v_over_q14[i] = wide_v[i][25:18] != {8{wide_v[i][17]}};
        assign u_over_q13[i] = wide_u[i][25:19] != {7{wide_u[i][18]}};
        assign v_over_q13[i] = wide_v[i][25:19] != {7{wide_v[i][18]}};
        assign u[i] = uv_half[0] ? wide_u[i][18:1] : clamp_uv($signed(wide_u[i]));
        assign v[i] = uv_half[1] ? wide_v[i][18:1] : clamp_uv($signed(wide_v[i]));
    end
    logic [2:0][31:0] z;
    // A common binary exponent cancels in the perspective divide. Keep the
    // SH-4 vertex precision independently of the tile depth-buffer format.
    logic [2:0][7:0] exponent;
    logic [2:0][23:0] significand;
    wire [7:0] max_ab = exponent[0] > exponent[1] ? exponent[0] : exponent[1];
    wire [7:0] max_exponent = max_ab > exponent[2] ? max_ab : exponent[2];
    for (genvar vtx = 0; vtx < 3; vtx++) begin : perspective_depth
        assign texture_depth[vtx] = significand[vtx] >> (max_exponent - exponent[vtx]);
    end
    // The retail BIOS uses an untextured, packed-color background strip.
    // Fetch its three colors once per render and replay the plane before each
    // cleared tile's objects. A region that preserves its tile skips the plane.
    logic [2:0][31:0] bg_colors;
    logic [22:0] bg_first_color;
    logic [31:0] bg_z;
    logic bg_enabled, bg_gouraud, bg_uniform, fold_background;
    assign clear_argb = fold_background ? bg_colors[2] : 32'hff000000;
    assign clear_depth = fold_background ? bg_z : 32'd0;
    wire bg = state inside {BG_FIRST, BG_SECOND};
    wire second = state == BG_SECOND;
    wire [31:0] bg_color0 = second ? bg_colors[1] : bg_colors[0];
    // Sort translucent triangles back to front using their minimum vertex
    // reciprocal depth. Keep equal keys in submission order. When a tile
    // exceeds a batch, scan its OPB again for the next keys above the cutoff.
    localparam int BATCH = 16;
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
    sort_key_t full_batch_tail;
    sort_key_t cutoff, candidate;
    logic [4:0] entry_count, output_index;
    logic [3:0] insertion;
    logic [2:0] candidate_triangle;
    logic auto_sort, more_entries, have_cutoff, drawing_sorted;
    logic [23:0] scan_ordinal;
    logic [31:0] minimum_z;
    // The insertion walk reads the preceding entry as it moves an entry
    // up one slot. Keep the full batch cutoff in a separate register.
    wire sort_batch_full = entry_count == 5'(BATCH);
    wire sort_can_insert = !(have_cutoff && candidate <= cutoff) &&
                           !(sort_batch_full && candidate >= full_batch_tail);
    wire [3:0] sort_first_slot = sort_batch_full ? 4'(BATCH-1) : entry_count[3:0];
    wire sort_shift = state == SORT_INSERT && insertion != 0 && sort_read_q.key > candidate;
    wire sort_write = sort_shift || state == SORT_STORE;
    logic sort_read;
    logic [3:0] sort_read_slot;
    always_comb begin
        sort_read = 0;
        sort_read_slot = 0;
        case (state)
            SORT_KEY: if (sort_can_insert && sort_first_slot != 0) begin
                sort_read = 1;
                sort_read_slot = sort_first_slot - 1'b1;
            end
            SORT_INSERT: if (sort_shift && insertion > 1) begin
                sort_read = 1;
                sort_read_slot = insertion - 4'd2;
            end
            SORT_FETCH: if (output_index < entry_count) begin
                sort_read = 1;
                sort_read_slot = output_index[3:0];
            end
            default: ;
        endcase
    end
    wire sort_entry_t sort_data = sort_shift ? sort_read_q : {candidate,block_ptr,skip,candidate_triangle};
    always_ff @(posedge clk) begin
        if (!reset && sort_read) sort_read_q <= entries[sort_read_slot];
        if (!reset && sort_write) begin
            entries[insertion] <= sort_data;
            if (&insertion) full_batch_tail <= sort_data.key;
        end
    end
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset)
        sort_read && sort_write |-> sort_read_slot != insertion);
`endif
    wire scan = auto_sort && list_word == 3 && !drawing_sorted;
    wire [22:0] stride = (23'(skip) + 3) << 2;
    wire [22:0] first_vertex = block_ptr + 23'd12 + 23'(tri_index) * stride;
    logic [15:0] flat_rgb;
    assign flat_rgb = {colors[2][23:19],colors[2][15:10],colors[2][7:3]};
    // Screen-space corners of the untextured plane in signed 12.14.
    localparam logic [25:0] BG_LEFT = -26'sd4194304, BG_RIGHT = 26'd14680064, BG_BOTTOM = 26'd7864320;
    wire [77:0] bg_x = second ? {BG_RIGHT,BG_LEFT,BG_RIGHT} : {BG_LEFT,BG_RIGHT,BG_LEFT};
    wire [77:0] bg_y = second ? {BG_BOTTOM,BG_BOTTOM,26'd0} : {BG_BOTTOM,26'd0,26'd0};
    wire [15:0] bg_flat = {bg_colors[2][23:19],bg_colors[2][15:10],bg_colors[2][7:3]};
    // One scale for both axes and every tile of a triangle. Large triangles
    // trade six subpixel bits for range without growing the edge multipliers.
    assign wide_coordinates = !bg && (|wide_x || |wide_y);
    wire [2:0][25:0] raster_x, raster_y;
    for (genvar i = 0; i < 3; i++) begin : raster_coord
        assign raster_x[i] = wide_coordinates ? x[i][31:6] : x[i][25:0];
        assign raster_y[i] = wide_coordinates ? y[i][31:6] : y[i][25:0];
    end
    assign triangle = bg ? {1'b1,bg_flat,{3{bg_z}},bg_y,bg_x}
                         : {isp[31:29]==6,flat_rgb,z,raster_y,raster_x};
    // Bits 70:69 carry mip chain and VQ, and bit 80 is ALWAYS depth.
    // The blend mode in {79,71} selects SRCALPHA/INVSRCALPHA (00),
    // SRCALPHA/ONE (01), ZERO/INVSRCCOLOR (10) or ONE/SRCALPHA (11).
    wire zero_zero = list_word == 3 && tsp[31:24] == 8'h00;
    wire dst_src_alpha = list_word == 3 && tsp[31:24] == 8'h30;
    // Use SRCALPHA/ONE with a constant alpha for ONE/ONE and ZERO/ONE.
    // Textured ONE/ONE is limited to modulation, where substituting
    // unity texture alpha leaves RGB unchanged.
    wire unity_add = list_word == 3 && tsp[31:24] == 8'h24;
    wire keep_color = list_word == 3 && tsp[31:24] == 8'h04;
    // Bits 78:72 retain the palette enable and bank. Linear textures
    // reuse bits 76:72 for the selected pitch in units of 32 texels.
    // Alternate the facing for odd triangles of the original strip,
    // even if the tile mask or the sort skipped intervening triangles.
    // 84:83 retains the TSP shading instruction. 82 and 81 select
    // unity texture and vertex alpha respectively.
    // Preserve ZWriteDis on presorted translucent lists. Bit 87
    // selects ZERO/SRCCOLOR (100) and ZERO/ZERO (101).
    assign material = bg ? {26'b0,bg_gouraud,10'b0,(bg_gouraud ? bg_color0 : bg_colors[2]),20'b0} :
                       {list_word == 3 && isp[26],zero_zero || (list_word == 3 && tsp[31:24] == 8'h08),
                       isp[28],isp[27] ^ tri_index[0],tsp[7:6],tsp[19] || unity_add,!tsp[20] || !tsp[7],
                       (list_word inside {1,3}) && isp[31:29] == 7,dst_src_alpha || (list_word == 3 && tsp[31:24] == 8'h0c),
                       tcw[29],tcw[26:21],zero_zero || dst_src_alpha || (list_word == 3 && tsp[28:26] == 1),tcw[31:30],
                       list_word == 1 && isp[25],tcw[28:27],!tcw[29] && tcw[26],isp[25] ? isp[23] : list_word == 3,
                       isp[25],isp[25] ? tsp[13] : isp[23],tsp[18:15],tsp[5:0],
                       isp[23] ? colors[0] : colors[2],tcw[19:0]};
    logic [2:0][31:0] offsets;
    for (genvar n = 0; n < 3; n++) begin : offset_color
        assign offset_argb[n] = isp[24] && skip == 4 ?
            {tsp[23:22] == 1 ? offsets[n][31:24] : 8'd0, offsets[n][23:0]} : '0;
    end
    assign argb = bg ? {bg_colors[2], (second ? bg_colors[2] : bg_colors[1])} : colors[2:1];
    logic resolving, saw_opaque;
    // Each winner carries its parameter-block address, vertex stride and strip index.
    assign primitive_tag = {block_ptr[22:2], skip, tri_index};
    logic [9:0] scan_pixel, run_first;
    logic [27:0] run_owner;
    logic [26:0] requested, cached;
    logic cached_valid;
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
        // At most one span SRAM/bucket push per clock. Keep this synchronous
        // owner beat in its output registers and resume at the second closure.
        logic blocked;
        always_comb begin
            scan_run_owner = run_owner;
            scan_run_first = run_first;
            scan_next = {scan_pixel[9:2] + 1'b1, 2'b00};
            closed_owner = '0;
            closed_first = '0;
            closed_last_x = '0;
            scan_close = 0;
            blocked = 0;
            for (int n = 0; n < 4; n++) begin
                logic [9:0] px;
                px = {scan_pixel[9:2], 2'(n)};
                if (!blocked && 2'(n) >= scan_pixel[1:0] &&
                    (px[4:0] == 0 || tag_data[n] != scan_run_owner)) begin
                    if (scan_run_owner[27] && scan_close) begin
                        blocked = 1;
                        scan_next = px;
                    end else begin
                        if (scan_run_owner[27]) begin
                            closed_owner = scan_run_owner[26:0];
                            closed_first = scan_run_first;
                            closed_last_x = px[4:0] - 1'b1;
                            scan_close = 1;
                        end
                        scan_run_owner = tag_data[n];
                        scan_run_first = px;
                    end
                end
            end
            scan_advance_group = !blocked;
            scan_finish = !blocked && (&scan_pixel[9:2]);
        end
    end
    // Opaque winners cover disjoint pixels. Collect each horizontal run once
    // and shade runs with matching triangle tags together within this tile.
    typedef struct packed {
        logic [26:0] tag;
        logic [9:0] first_pixel;
        logic [4:0] last_x;
        logic linked;
        logic [9:0] next_index;
    } span_t;
    (* ramstyle = "M20K, no_rw_check" *) span_t spans[1024];
    span_t span_q;
    logic [31:0] bucket_valid;
    logic [9:0] bucket_head[32];
    logic [9:0] span_count, next_index;
    logic [5:0] bucket;
    logic linked;
    // Collisions affect locality only. Each span retains the full primitive tag.
    wire flush_tags = state == TAG_FLUSH;
    wire [26:0] saved_tag = flush_tags ? run_owner[26:0] : closed_owner;
    wire [9:0] saved_first = flush_tags ? run_first : closed_first;
    wire [4:0] tag_bucket = saved_tag[4:0] ^ saved_tag[10:6] ^ saved_tag[15:11] ^ saved_tag[20:16];
    wire save_span = (state == TAG_SCAN && scan_close) || (flush_tags && run_owner[27]);
    wire [4:0] run_last_x = flush_tags ? 5'd31 : closed_last_x;
    wire read_bucket = state == TAG_BUCKET && !bucket[5] && bucket_valid[bucket[4:0]];
    wire read_link = state == DRAW && resolving && accepted && linked;
    wire [9:0] span_address = state == TAG_BUCKET ? bucket_head[bucket[4:0]] : next_index;
    always_ff @(posedge clk) begin
        if (reset || state == TAG_START) begin
            bucket_valid <= 0;
            span_count <= 0;
        end else if (save_span) begin
            // The last of 1,024 singleton spans can occupy index 1,023.
            // The linked flag terminates a bucket independently of its index.
            spans[span_count] <= {saved_tag, saved_first, run_last_x,
                                  bucket_valid[tag_bucket], bucket_head[tag_bucket]};
            bucket_head[tag_bucket] <= span_count;
            bucket_valid[tag_bucket] <= 1;
            span_count <= span_count + 1'b1;
        end
        if (read_bucket || read_link) span_q <= spans[span_address];
    end
    assign tag_read = (state == TAG_START && raster_idle) ||
                      (state == TAG_SCAN && scan_advance_group && !scan_finish);
    assign tag_address = state == TAG_START ? 10'd0 : scan_next;
    assign visibility = state == DRAW && list_word == 1 && !resolving;
    assign resolve = state == DRAW && list_word == 1 && resolving;
    // TAG_START clears cached_valid at each tile. Only the resident decoded
    // parameter record can provide repeated spans; a new record fetch cannot.
    logic reused_record;
    always_ff @(posedge clk) begin
        if (reset || state == TAG_START) reused_record <= 0;
        else if (state == TAG_LOAD) reused_record <= cached_valid && cached == requested;
    end
    assign repeat_decoded = resolve && reused_record;
    assign clear_tile = state == CLEAR;
    assign draw = state == DRAW || bg;
    assign mip_d_adjust = tsp[11:8];
    assign regular_bilinear = !bg && tsp[14:13]==2'b01 &&
        (resolve && (tcw[29:27]==3'd1 || tcw[29:27]==3'd0));
    assign fog_mode = bg ? 2'd2 : tsp[23:22];
    assign sorted_translucent = state == DRAW && drawing_sorted;
    assign punch_through = state == DRAW && list_word == 5;
    assign write_tile = state == WRITEOUT;
    assign done = state == FINISH;
    assign fault = state == FAILED;
    // The opaque visibility test consumes the ISP word and XYZ. Fetch the
    // remaining material and vertex attributes only when a winning span resolves.
    wire depth_only = list_word == 1 && !resolving;
    wire modifier_list = list_word inside {3'd2,3'd4};
    // Start the payload lookup on the same edge that installs word_ptr.
    // SORT_Z and all material/header/control requests keep the original bus.
    wire batch_submit = (state == SELECT_TRI && mask_bits[5] && !scan) || state == SORT_VERTEX;
    wire unused_batch_line_low = &{1'b0,batch_snoop_line[6:0]};
    logic batch_busy, batch_raw, batch_cached_valid;
    logic [31:0] batch_cached_data;
    wire batch_hit_word = state == VERTEX && batch_cached_valid && batch_allow_hit;
    wire batch_raw_word = state == VERTEX && batch_raw && ready;
    wire batch_wait_lookup = state == VERTEX && !batch_raw && !batch_cached_valid;
    assign batch_vertex_data = batch_hit_word ? batch_cached_data : rdata;
    fes_holly_vertex_batch_payload batch_cache (
        .clk, .reset,
        .flush_request(start || !batch_line_available), .abort_batch(1'b0),
        .snoop_valid(batch_snoop), .snoop_global(1'b0),
        .snoop_page(batch_snoop_line[17:7]),
        .start(batch_submit), .base(first_vertex), .skip, .depth_only,
        .active(batch_busy), .use_uncached(batch_raw),
        .raw_accepted(batch_raw_word), .raw_data(rdata),
        .data_valid(batch_cached_valid), .data(batch_cached_data), .data_accepted(batch_hit_word)
    );
    assign valid = ((state inside {REGION, POINTER, OBJECT, HEADER, BG_HEADER, BG_COLOR, SORT_Z}) ||
                    (state == VERTEX && batch_raw)) && !(state == POINTER && modifier_list);
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset) state == VERTEX |-> batch_busy);
    assert property (@(posedge clk) disable iff (reset) batch_wait_lookup |-> !valid);
    assert property (@(posedge clk) disable iff (reset) !(batch_hit_word && batch_raw_word));
`endif
    always_comb case (state)
        REGION: address = region_ptr;
        POINTER: address = region_ptr + (23'(list_word)<<2);
        OBJECT: address = object_ptr;
        default: address = word_ptr;
    endcase

    // These payloads retain history through all other states. Express the
    // enables independently of the state machine's transition muxes.
    wire uv_vertex_write = !reset && state == VERTEX && (batch_raw_word || batch_hit_word);
    wire uv_rebase_write = !reset && state == UV_REBASE;
    wire [25:0] uv_write_data = uv_rebase_write ? 26'(axis_uv - uv_origin) : decoded_uv;
    for (genvar n = 0; n < 3; n++) begin : uv_payload
        wire vertex_here = uv_vertex_write && vertex_index == 2'(n);
        wire rebase_here = uv_rebase_write && uv_point == 2'(n);
        always_ff @(posedge clk) begin
            if ((vertex_here && field_index == 3 && isp[25]) || (rebase_here && !uv_axis))
                wide_u[n] <= uv_write_data;
            if ((vertex_here && field_index == 4) || (rebase_here && uv_axis))
                wide_v[n] <= uv_write_data;
        end
    end
    always_ff @(posedge clk) begin
        if (!reset && state == SELECT_TRI && mask_bits[5]) minimum_z <= 32'h7f800000;
        else if (!reset && state == SORT_Z && ready && rdata < minimum_z) minimum_z <= rdata;

        if (!reset && state == TAG_START && raster_idle) run_owner <= '0;
        else if (!reset && state == TAG_SCAN) run_owner <= scan_run_owner;
    end

    always_ff @(posedge clk) begin
        if (reset) state <= IDLE;
        else case (state)
            IDLE: if (start) begin
                region_ptr <= region_base;
                origin <= {render_context[2:0],20'd0};
                six <= six_words;
                presort <= feed_presort;
                texture_stride <= stride_32;
                bg_enabled <= 0;
                bg_z <= background_depth;
                word_ptr <= {render_context[2:0],20'd0} + {background_tag[23:3],2'b00};
                // Three header words, four words per XYZ+ARGB vertex.
                bg_first_color <= {render_context[2:0],20'd0} + {background_tag[23:3],2'b00}
                                  + 23'd24 + {16'b0,background_tag[2:0],4'b0};
                vertex_index <= 0;
                state <= background_tag[26:24] == 1 ? BG_HEADER : REGION;
            end
            BG_HEADER: if (ready) begin
                bg_enabled <= !rdata[25];
                bg_gouraud <= rdata[23];
                word_ptr <= bg_first_color;
                state <= rdata[25] ? REGION : BG_COLOR;
            end
            BG_COLOR: if (ready) begin
                bg_colors[vertex_index] <= rdata;
                vertex_index <= vertex_index + 1'b1;
                word_ptr <= word_ptr + 16;
                if (vertex_index == 2) begin
                    bg_uniform <= !bg_gouraud || (bg_colors[0] == bg_colors[1] && bg_colors[1] == rdata);
                    state <= REGION;
                end
            end
            BG_FIRST: if (accepted) state <= BG_SECOND;
            BG_SECOND: if (accepted) state <= POINTER;
            REGION: if (ready) begin
                auto_sort <= !(six ? rdata[29] : presort);
                entry_count <= 0;
                output_index <= 0;
                scan_ordinal <= 0;
                have_cutoff <= 0;
                more_entries <= 0;
                drawing_sorted <= 0;
                // Only fold tiles fully covered by the two background triangles.
                fold_background <= bg_enabled && bg_uniform && rdata[7:2] < 28 && rdata[13:8] < 15;
                tile_x <= rdata[7:2];
                tile_y <= rdata[13:8];
                last_region <= rdata[31];
                no_writeout <= rdata[28];
                resolving <= 0;
                saw_opaque <= 0;
                list_word <= 1;
                state <= rdata[30] ? POINTER : CLEAR;
            end
            CLEAR: if (accepted) state <= bg_enabled && !fold_background ? BG_FIRST : POINTER;
            // These native lists are retained in VRAM. Apply their effect
            // once the rasterizer has per-pixel modifier volume state.
            POINTER: if (modifier_list) state <= NEXT_LIST;
            else if (ready) begin
                object_ptr <= rdata[22:0];
                state <= rdata[31] ? NEXT_LIST : OBJECT;
            end
            OBJECT: if (ready) begin
                if (rdata[31:29] == 7) begin
                    object_ptr <= rdata[22:0];
                    if (rdata[28]) state <= scan ? SORT_FETCH : NEXT_LIST;
                end else if (!rdata[31] && (list_word inside {1,3,5}) && (rdata[23:21] inside {1,3,4})) begin
                    object_ptr <= object_ptr + 4;
                    mask_bits <= rdata[30:25];
                    skip <= rdata[23:21];
                    tri_index <= 0;
                    block_ptr <= origin + {rdata[20:0],2'b00};
                    word_ptr <= origin + {rdata[20:0],2'b00};
                    header_word <= 0;
                    state <= scan ? SELECT_TRI : HEADER;
                end else state <= FAILED;
            end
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
                word_ptr <= word_ptr + 4;
                header_word <= header_word + 1'b1;
                // ColorClamp is a no-op only for a full-range clamp at
                // STARTRENDER. Reject a restricted range before shading.
                if (header_word == 1 && rdata[21] && !full_color_range) state <= FAILED;
                else if (depth_only || header_word == 2) state <= (drawing_sorted || resolving) ? SORT_VERTEX : SELECT_TRI;
            end
            SELECT_TRI: if (mask_bits == 0) state <= OBJECT;
            else if (!mask_bits[5]) begin
                mask_bits <= mask_bits << 1;
                tri_index <= tri_index + 1'b1;
            end else begin
                word_ptr <= first_vertex + (scan ? 23'd8 : 23'd0);
                vertex_index <= 0;
                field_index <= 0;
                state <= scan ? SORT_Z : VERTEX;
            end
            SORT_Z: if (ready) begin
                vertex_index <= vertex_index + 1'b1;
                word_ptr <= word_ptr + stride;
                if (vertex_index == 2) begin
                    candidate_triangle <= tri_index;
                    candidate <= {(rdata < minimum_z ? rdata : minimum_z),scan_ordinal};
                    scan_ordinal <= scan_ordinal + 1'b1;
                    state <= SORT_KEY;
                end
            end
            SORT_KEY: begin
                if (have_cutoff && candidate <= cutoff) state <= SELECT_TRI;
                else if (entry_count == 5'(BATCH) && candidate >= full_batch_tail) begin
                    more_entries <= 1;
                    state <= SELECT_TRI;
                end else begin
                    insertion <= sort_first_slot;
                    if (entry_count == 5'(BATCH)) more_entries <= 1;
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
                word_ptr <= sort_read_q.base;
                skip <= sort_read_q.stride_skip;
                tri_index <= sort_read_q.triangle_index;
                header_word <= 0;
                drawing_sorted <= 1;
                output_index <= output_index + 1'b1;
                state <= HEADER;
            end else if (more_entries) begin
                cutoff <= full_batch_tail;
                have_cutoff <= 1;
                entry_count <= 0;
                output_index <= 0;
                scan_ordinal <= 0;
                more_entries <= 0;
                drawing_sorted <= 0;
                state <= POINTER;
            end else begin
                drawing_sorted <= 0;
                state <= NEXT_LIST;
            end
            SORT_VERTEX: begin
                word_ptr <= first_vertex;
                vertex_index <= 0;
                field_index <= 0;
                state <= VERTEX;
            end
            VERTEX: if (batch_raw_word || batch_hit_word) begin
                word_ptr <= word_ptr + 4;
                case (field_index)
                    0: begin
                        x[vertex_index] <= screen_coordinate;
                        wide_x[vertex_index] <= screen_coordinate > NORMAL_MAX || screen_coordinate < NORMAL_MIN_X;
                    end
                    1: begin
                        y[vertex_index] <= screen_coordinate;
                        wide_y[vertex_index] <= screen_coordinate > NORMAL_MAX || screen_coordinate < NORMAL_MIN_Y;
                    end
                    2: begin
                        z[vertex_index] <= vertex_depth;
                        exponent[vertex_index] <= batch_vertex_data[30:23];
                        significand[vertex_index] <= {|batch_vertex_data[30:23], batch_vertex_data[22:0]};
                    end
                    3: if (isp[25]) begin
                        over_u[vertex_index] <= over_uv;
                    end else begin
                        // Override every untextured vertex before Gouraud
                        // interpolation. The original depth and TSP survive.
                        colors[vertex_index] <= {keep_color ? 8'd0 : unity_add ? 8'hff : batch_vertex_data[31:24],
                                                 batch_vertex_data[23:0]};
                    end
                    4: begin
                        over_v[vertex_index] <= over_uv;
                    end
                    5: colors[vertex_index] <= batch_vertex_data;
                    6: offsets[vertex_index] <= batch_vertex_data;
                    default: ;
                endcase
                if (depth_only ? field_index == 2 : field_index == skip+3'd2) begin
                    if (depth_only) word_ptr <= word_ptr + 23'd4 + {18'b0,skip,2'b00};
                    field_index <= 0;
                    vertex_index <= vertex_index + 1'b1;
                    if (vertex_index == 2) begin
                        uv_axis <= !repeat_u;
                        uv_point <= 0;
                        state <= !depth_only && isp[25] && skip >= 3 && (repeat_u || repeat_v) ? UV_RANGE : DRAW;
                    end
                end else field_index <= field_index + 1'b1;
            end
            UV_RANGE: begin
                if (uv_point == 0 || axis_uv < minimum_uv) minimum_uv <= axis_uv;
                if (uv_point == 0 || axis_uv > maximum_uv) maximum_uv <= axis_uv;
                uv_point <= uv_point + 1'b1;
                if (uv_point == 2) state <= UV_BASE;
            end
            UV_BASE: begin
                uv_origin <= {centered_uv,15'b0};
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
                if (resolving) state <= linked ? TAG_RECORD : TAG_BUCKET;
                else begin
                    if (visibility) saw_opaque <= 1;
                    mask_bits <= mask_bits << 1;
                    tri_index <= tri_index + 1'b1;
                    state <= drawing_sorted ? SORT_FETCH : SELECT_TRI;
                end
            end
            NEXT_LIST: if (list_word == 1 && saw_opaque && !resolving) begin
                resolving <= 1;
                state <= TAG_START;
            end else if (list_word == 4)
                state <= no_writeout ? NEXT_REGION : WRITEOUT;
            else begin
                resolving <= 0;
                // In a six-word region the PT pointer is stored last, but
                // its accepted fragments must set depth before transparency.
                list_word <= list_word == 5 ? 3'd3 :
                             list_word == 2 && six ? 3'd5 : list_word + 1'b1;
                state <= POINTER;
            end
            TAG_START: if (raster_idle) begin
                scan_pixel <= 0;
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
                state <= TAG_BUCKET;
            end
            TAG_BUCKET: if (bucket[5]) state <= NEXT_LIST;
            else begin
                bucket <= bucket + 1'b1;
                if (bucket_valid[bucket[4:0]]) state <= TAG_RECORD;
            end
            TAG_RECORD: begin
                requested <= span_q.tag;
                span_first <= span_q.first_pixel;
                span_last_x <= span_q.last_x;
                linked <= span_q.linked;
                next_index <= span_q.next_index;
                state <= TAG_LOAD;
            end
            TAG_LOAD: if (cached_valid && cached == requested) state <= DRAW;
            else begin
                {block_ptr[22:2],skip,tri_index} <= requested;
                block_ptr[1:0] <= 0;
                word_ptr <= {requested[26:6],2'b00};
                header_word <= 0;
                cached <= requested;
                cached_valid <= 1;
                state <= HEADER;
            end
            WRITEOUT: if (accepted) state <= NEXT_REGION;
            NEXT_REGION: begin
                region_ptr <= region_ptr + (six ? 23'd24 : 23'd20);
                state <= last_region ? FINISH : REGION;
            end
            FINISH: state <= IDLE;
            default: ;
        endcase
    end
    wire unused_fields = &{1'b0, render_context[3],isp,tsp,tcw};
endmodule

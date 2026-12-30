// Collect little-endian TA parameters and assemble ISP parameter strips.
module fes_holly_ta #(parameter bit MODIFIER_VOLUMES = 0, TILE_BOUNDS_ONLY = 0) (
    input  logic clk, reset, new_list,
    input  logic valid, last, may_stage,
    output logic ready, idle,
    input  logic [31:0] data,
    output logic strip_valid,
    input logic strip_ready,
    output logic [3:0] strip_size,
    output logic [2:0] list,
    output logic textured, shadow,
    input logic [2:0] read_vertex, read_field,
    output logic [31:0] vertex_word,
    output logic [31:0] isp, tsp, tcw,
    output logic [15:0] vx, vy,
    output logic finite_vertex,
    output logic [1:0] user_clip_mode,
    output logic [5:0] user_xmin, user_xmax,
    output logic [3:0] user_ymin, user_ymax,
    output logic [4:0] list_done,
`ifdef FES_DC_LEAN_TELEMETRY
    output logic pt_eol_accept,
`endif
    output logic fault,
    output logic modifier_header_valid, modifier_list_end,
    output logic [31:0] modifier_header_isp,
    output logic [1:0] modifier_header_clip
);
    typedef enum logic [3:0] {RECEIVE, INTERPRET, CONVERT, VERTEX, EMIT, RETAIN,
        SPRITE_CONVERT, SPRITE_STORE, SPRITE_DIFF, SPRITE_PRODUCTS, SPRITE_WEIGHTS,
        SPRITE_PLANE, SPRITE_WEIGHT_PLANE, SPRITE_DIV_LOAD, SPRITE_DIV, SPRITE_WRITE} state_t;
    typedef enum logic [1:0] {PLANE_Z, PLANE_U, PLANE_V} plane_t;
    state_t state;
    logic [31:0] words [8];
    logic [2:0] beat;
    logic packed_polygon;
    logic list_open, header, submit_mode, float_color_mode, intensity_mode, uv16, strip_end;
    logic color_second, float_vertex_second;
    logic [3:0] strip_limit, next_strip_limit;
    logic opaque_mode, texture_mode, translucent_mode, finite_position;
    // The binner uses the clamped tile and two pixel-centre tests.
    // For non-negative coordinates preserve the tile and represent
    // offsets 0..7, 8..504 and 505..511 by 0, 504 and 511.
    // Negative positions behave exactly like zero for these tests.
    function automatic logic [15:0] tile_bound(input logic [15:0] p);
        if (!TILE_BOUNDS_ONLY) return p;
        return p[15] ? 16'b0 : {1'b0,p[14:9],{6{|p[8:3]}},{3{p[8:0]>9'd504}}};
    endfunction
    logic [15:0] scaled_x, scaled_y;
    logic [8:0] vertex_intensity, offset_intensity;
    logic [31:0] face_color, decoded_argb, intensity_color;
    logic [31:0] face_offset, decoded_offset, intensity_offset;
    logic [19:0] user_clip_rect;
    logic [6:0][31:0] vertex_q;
    logic [2:0] strip_base;
    logic [31:0] header_isp;
    // The ring advances by exactly the number of emitted triangles.
    // Reverse the cull direction on a continued block with odd parity.
    assign isp = header_isp ^ {4'b0, header_isp[28] && strip_base[0], 27'b0};
    assign vertex_word = vertex_q[read_field];

    logic sprite_mode, sprite_never, sprite_second;
    logic [1:0] sprite_point;
    logic [31:0] vert_x, vert_y, vert_z;
    logic [3:1][31:0] sprite_z;
    logic signed [26:0] abx, aby, acx, acy, adx, ady;
    plane_t sprite_plane;
    logic signed [32:0] plane_vertex, plane_a;
    // Both determinants are below 2^52, so 53 bits hold their products modulo 2^53.
    logic signed [52:0] cross_product, previous_cross_product;
    logic signed [52:0] area, weight_b, weight_c;
    logic [2:0] product_index;
    logic signed [26:0] cross_lhs, cross_rhs;
    logic signed [52:0] plane_lhs;
    logic signed [32:0] plane_rhs;
    logic [32:0] quotient;
    logic plane_high;
    logic [51:0] remainder;
    logic [5:0] divide_left;
    logic negative_plane;

    import fes_holly_coords::*;

    // Unsigned Q1.8, saturated at 1.0. Below 1.0, only the top seven
    // fraction bits can contribute to the truncated integer.
    function automatic logic [8:0] color_factor(input logic [15:0] high_word);
        logic [7:0] exponent;
        exponent = high_word[14:7];
        if (high_word[15] || exponent < 119) return 9'd0;
        if (exponent >= 127) return 9'd256;
        return {1'b0,1'b1,high_word[6:0]} >> (3'd6 - exponent[2:0]);
    endfunction

    // TA words arrive serially. Convert the previous accepted beat while
    // receiving the next. INTERPRET consumes a split face-color packet on
    // the same edge as the final byte shifts in, so it uses the shift input.
    logic color_beat_valid;
    logic [15:0] color_word;
    logic [55:0] packet_colors;
    wire [8:0] factor = color_factor(color_word);
    // 255 times the positive FP32 high word, clamped and truncated. A
    // color byte is the Q1.8 factor less one. The split float form keeps
    // the factor when its shift dropped a one, and reads any NaN as 255.
    wire split_nan = (&color_word[14:7]) && (|color_word[6:0]);
    wire factor_exact = color_word[14:7] >= 127 ||
                        (color_word[6:0] & ~(7'h7f << (3'd6 - color_word[9:7]))) == 0;
    wire less_one = float_vertex_second ? split_nan || (factor != 0 && factor_exact) : factor != 0;
    wire [7:0] component = factor[7:0] - 8'(less_one);
    wire [63:0] next_colors = {packet_colors,component};
    always_ff @(posedge clk) begin
        color_beat_valid <= ready && valid;
        color_word <= data[31:16];
        if (color_beat_valid) begin
            packet_colors <= next_colors[55:0];
            vertex_intensity <= offset_intensity;
            offset_intensity <= factor;
        end
    end

    function automatic logic [3:0] strip_length(input logic [1:0] mode);
        case (mode)
            0: return 3;
            1: return 4;
            2: return 6;
            default: return 8;
        endcase
    endfunction

    // Pack a Q8.24 Z or signed UV with 18 fractional bits as a guest float.
    function automatic logic [31:0] plane_float(input logic [31:0] fixed_value,
                                               input logic is_negative, is_depth);
        logic [4:0] leading;
        logic [31:0] value;
        // Shift the highest bit to 31. The next 23 bits are the mantissa.
        value = fixed_value;
        leading[4] = !(|value[31:16]);
        if (leading[4]) value = value << 16;
        leading[3] = !(|value[31:24]);
        if (leading[3]) value = value << 8;
        leading[2] = !(|value[31:28]);
        if (leading[2]) value = value << 4;
        leading[1] = !(|value[31:30]);
        if (leading[1]) value = value << 2;
        leading[0] = !value[31];
        if (leading[0]) value = value << 1;
        return !value[31] ? 32'd0 :
               {is_negative, (is_depth ? 8'd134 : 8'd140) - {3'b0,leading}, value[30:8]};
    endfunction

    wire reset_packet = reset || new_list;
    // During EMIT the binner owns the finished vertex RAM and header
    // registers. Stage only body packets on a continuing grant. A split
    // modifier may also use the existing first-packet row above the ring.
    // The final unit and list commands stay at the source.
    logic staged_complete;
    wire mod_stage = MODIFIER_VOLUMES && list == 3'd1 && !sprite_mode &&
                     strip_end && header && submit_mode;
    wire stage_body = state == EMIT && may_stage && !fault && !staged_complete &&
                      !color_second && !float_vertex_second && (last == (&beat)) &&
                      (sprite_second ? mod_stage :
                       (|beat || data[31:29] inside {3'd4,3'd5,3'd7}));
    assign ready = (state == RECEIVE || stage_body) && !reset_packet;
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset_packet)
                     ready && valid && state != RECEIVE |-> strip_valid &&
                     (last == (&beat)) && !staged_complete && may_stage);
    assert property (@(posedge clk) disable iff (reset_packet)
        valid && stage_body && last |=> staged_complete && !ready && beat==0);
    assert property (@(posedge clk) disable iff (reset_packet)
        staged_complete |-> (state==EMIT || state==RETAIN) && !idle && !ready && beat==0);
    assert property (@(posedge clk) disable iff (reset_packet)
        staged_complete && state==RETAIN |=> !staged_complete && state==INTERPRET);
    assert property (@(posedge clk) disable iff (reset_packet)
                     state == EMIT && !(ready && valid) |=> $stable(beat));
    assert property (@(posedge clk) disable iff (reset_packet)
                     ready && valid && state != RECEIVE |=> beat == $past(beat)+3'd1);
`endif
`ifdef FES_DC_LEAN_TELEMETRY
    // A continuation can also begin with zeroes. Only classify a
    // genuine control word for the decoder's current punch-through list.
    assign pt_eol_accept = ready && valid && beat == 0 && !last &&
                           !sprite_second && !color_second && !float_vertex_second &&
                           list == 4 && strip_size == 0 && data[31:29] == 0;
`endif
    assign idle = state == RECEIVE && beat == 0 && !sprite_second && !color_second && !float_vertex_second;
    wire split_float_vertex = textured && float_color_mode && !intensity_mode && !sprite_mode;
    assign strip_valid = state == EMIT && !reset_packet;
    assign next_strip_limit = strip_length(words[0][19:18]);
    wire sprite_header = words[0][31:29] == 5;
    wire global_header = words[0][31:29] == 4 || sprite_header;
    wire modifier_mode = list inside {3'd1, 3'd3};
    wire [31:0] normalized_modifier_isp = {words[1][31:27],words[0][6],words[1][25:0]};
    // At CONVERT, list reflects the accepted INTERPRET header and
    // words still holds that packet, not a continuation or vertex B.
    assign modifier_header_valid = !reset_packet && !fault && state == CONVERT &&
                                   global_header && list == 3'd1;
    assign modifier_header_isp = normalized_modifier_isp;
    assign modifier_header_clip = words[0][17:16];
    assign modifier_list_end = !reset_packet && !fault && state == INTERPRET &&
                               !float_vertex_second && !color_second && !sprite_second &&
                               words[0][31:29] == 0 && strip_size == 0 && list_open && list == 3'd1;
    // Keep the last pair of a continued strip in place and advance the ring
    // base instead of copying two wide vertices. The binner prefetches one
    // row while writing the preceding vertex or final header word.
    wire [2:0] write_vertex = strip_base + (state == VERTEX ? strip_size[2:0] : 3'(sprite_point));
    wire [2:0] read_slot = strip_base + read_vertex;
    // The first sprite/modifier packet outlives RECEIVE but cannot be a
    // strip vertex. Place it in address 8 of the existing seven field RAMs.
    // Prefetch on the second INTERPRET edge and through conversion. The
    // final STORE already has that packet in vertex_q, so use its RAM read
    // for the original ring prefetch before a possible immediate EMIT.
    // Only the completed first half moves while the binner owns the
    // strip. Its PCW is valid and strip_end is already set. Row 8 is
    // never a live binner read. The second half still waits for RETAIN
    // before any conversion, header update or strip publication.
    wire prestage_first = state == EMIT && staged_complete && mod_stage && !fault;
    wire capture_first = !reset_packet && (state == INTERPRET || prestage_first) &&
                         !float_vertex_second && !color_second && !sprite_second &&
                         words[0][31:29] == 3'd7 && header && submit_mode &&
                         (sprite_mode || modifier_mode) && words[0][28] &&
                         !(split_float_vertex && !modifier_mode);
    wire start_first_read = state == INTERPRET && !float_vertex_second && !color_second &&
                            sprite_second && (!sprite_mode || !sprite_never);
    wire final_sprite_store = state == SPRITE_STORE &&
                              (sprite_point == 3 || (modifier_mode && sprite_point == 2));
    wire read_first = !reset_packet && (start_first_read || state == SPRITE_CONVERT ||
                                        (state == SPRITE_STORE && !final_sprite_store));
    wire [3:0] read_row = read_first ? 4'd8 : {1'b0,read_slot};
`ifdef VERILATOR
    logic [6:0][31:0] old_first;
    always_ff @(posedge clk) begin
        if (capture_first)
            for (int k = 0; k < 7; k++) old_first[k] <= words[k+1];
        if (!reset_packet && (state == SPRITE_CONVERT || state == SPRITE_STORE))
            assert (vertex_q == old_first) else $fatal(1,"TA first-packet RAM age/ownership mismatch");
        assert (!(read_first && capture_first));
        if (strip_valid) assert (!read_first);
        if (!reset_packet && state == EMIT) begin
            if (sprite_second) assert (mod_stage);
            if (capture_first) begin
                assert (staged_complete && !ready && beat == 0 && !sprite_second);
                assert (read_row != 8);
            end
        end
    end
`endif
    always_ff @(posedge clk) begin
        if (reset_packet || (state == RETAIN && strip_end)) strip_base <= 0;
        else if (state == RETAIN) strip_base <= strip_base + (strip_size[2:0] - 3'd2);
    end
    // UV_16 and Offset have no effect without a texture fetch.
    // SRCALPHA/INVSRCALPHA is replacement on the opaque list only
    // when the flat face alpha is unity. The translucent list blends it.
    wire sprite_alpha = (words[2] & 32'hfff0_0000) == 32'h9490_0000;
    // ONE/ZERO replaces RGB on either list regardless of UseAlpha.
    wire sprite_replace = (words[2] & 32'hffe0_0000) == 32'h2080_0000;
    wire untextured_sprite = (list inside {3'd0, 3'd2, 3'd4}) &&
        (words[0][7:0] inside {8'h00, 8'h01, 8'h05}) &&
        (words[1][31:29] == 0 || ((words[1][31:29] inside {3'd4, 3'd6}) &&
         words[1][28:27] <= 1 && !words[1][26] &&
         ((list == 0 && (sprite_replace || (sprite_alpha && &words[4][31:24]))) ||
          (list == 2 && (sprite_replace || sprite_alpha)))));
    wire textured_sprite = (words[0][7:0] inside {8'h09, 8'h0d}) && texture_mode;
    // The region walker checks ColorClamp against the range captured
    // at STARTRENDER, after all parameter lists have been submitted.
    // Vertex fog uses interpolated offset alpha. Keep modes with
    // table fog, disabled fog and no-offset polygons distinct.
    wire vertex_fog = words[2][23:22] == 1 && words[0][3:2] == 2'b11 && !sprite_header;
    wire opaque_replace = words[2][31:24] == 8'h20 && (!words[2][22] || vertex_fog);
    // Untextured polygons use the same strip parity and winding test as
    // textured polygons. PCW bit 7 requests a shadow independently of
    // the vertex format, and is carried into the object pointer.
    wire untextured_depth = (words[1][31:29] inside {3'd4, 3'd6}) && (list == 2 || !words[1][26]);
    // Virtua Tennis uses SRCALPHA/INVSRCALPHA on untextured packed
    // Gouraud strips. With UseAlpha clear, alpha is one and RGB replaces
    // the destination. Only table fog and disabled fog preserve this.
    wire opaque_gouraud_replace = words[0][6:0] == 7'h02 &&
                                  (words[2] & 32'hff50_0000) == 32'h9400_0000;
    assign opaque_mode = list == 0 && untextured_depth &&
                        ((words[0] & 32'h0700_007f) inside {32'h0, 32'h10, 32'h2, 32'h6, 32'h12, 32'h22}) &&
                        (opaque_replace || opaque_gouraud_replace);
    // Both textured and untextured source-alpha blends can use the fog
    // table (00) or disabled fog (10). Other fog selections stay gated.
    wire source_alpha_blend = (words[2] & 32'hff40_0000) inside {32'h9400_0000, 32'h8400_0000};
    wire inverse_source_color = (words[2] & 32'hff70_0000) == 32'h0c10_0000;
    wire one_one = (words[2] & 32'hff60_0000) == 32'h2400_0000;
    // ZERO/ONE still participates in the depth test and presorted writes.
    wire clear_color = (words[2] & 32'hffc0_0000) == 32'h0080_0000;
    wire keep_color = (words[2] & 32'hff40_0000) == 32'h0400_0000;
    assign translucent_mode = list == 2 && untextured_depth &&
                              (words[0][6:0] inside {7'h00, 7'h02, 7'h10, 7'h12}) &&
                              (opaque_replace || keep_color || clear_color || inverse_source_color || one_one ||
                               (source_alpha_blend && words[2][20]) ||
                               // ONE/SRCALPHA with vertex fog. No offset
                               // colour means no vertex fog contribution.
                               (words[2] & 32'hfff0_0000) == 32'h3050_0000);
    // Single-volume packed and intensity polygons, including type 2
    // with an offset, type 3 with a reused face, and split float colours.
    wire texture_object = (!sprite_header && words[0][6:1] == 6'h06) ||
                          (sprite_header && words[0][7:0] == 8'h0d) ||
                          (words[0][6:0] inside {7'h08, 7'h09, 7'h0a, 7'h0b,
                                                 7'h0e, 7'h0f, 7'h28, 7'h2a, 7'h2b}) ||
                          (words[0][6:3] inside {4'b0011, 4'b0111}) || words[0][6:2] == 5'b01011;
    // Palette selectors overlap scan order and stride. Linear direct-color and YUV422
    // may use StrideSel. Indexed mipmaps are twiddled and uncompressed.
    wire indexed_texture = words[3][29:27] inside {3'd5,3'd6} && !words[3][30];
    wire yuv_texture = words[3][29:27] == 3'd3 && words[3][31:30] == 0;
    wire direct_texture = words[3][29:27] <= 3'd2 && (!(|words[3][31:30]) || !words[3][26]);
    // DECAL and MODULATE use texture alpha. DECAL_ALPHA instead
    // mixes RGB by texture alpha and retains the vertex alpha.
    wire modulate = words[2][7:6] == 1;
    wire decal = !words[2][6];
    // ONE/ONE adds both MODULATE and MODULATE_ALPHA at full strength.
    wire additive_modulate = one_one && words[2][6];
    wire multiply_color = words[2][31:24] == 8'h08 && (!words[2][22] || vertex_fog);
    // Point and bilinear sprites can request SupSample on a single level.
    // Keep the requested filter and sample once per pixel.
    wire sprite_single_sample = sprite_header && !words[2][14] && !words[3][31];
    // MODULATE uses texture alpha. IgnoreTexA makes SRCALPHA unity,
    // including the opaque Power Stone selection backdrop.
    wire unity_modulate = modulate && words[2][19];
    wire opaque_modulate = unity_modulate && (words[2] & 32'hff40_0000) == 32'h9400_0000;
    wire color_blend = !words[2][22] &&
        (words[2][31:24] inside {8'h30, 8'h38, 8'h6c} ||
         (words[2][31:24] == 8'h98 && unity_modulate));
    // Power Stone uses two single-level passes to populate the secondary
    // accumulator, then reads it as the source for a primary alpha blend.
    wire accumulator = modulate && !words[3][31] && words[2][23:22] == 2 &&
                       words[2][31:24] inside {8'h21, 8'h25, 8'h96};
    wire translucent_texture = (!words[2][12] || sprite_single_sample) &&
        (color_blend || accumulator || source_alpha_blend || inverse_source_color || additive_modulate || multiply_color || (vertex_fog && words[2][31:24] inside {8'h94, 8'h84}));
    // Punch-through tests texture alpha before applying table fog.
    wire punch_texture = (words[2] & 32'hfff8_1000) inside {32'h9490_0000, 32'h2090_0000} ||
                         (modulate && (words[2] & 32'hff78_1000) == 32'h9400_0000);
    // Indexed DECAL uses the palette alpha for the punch test. As for
    // other PT polygons, the raster forces GEQUAL and writes accepted Z.
    wire punch_decal = list == 4 && !sprite_header && indexed_texture &&
                       words[2][7:6] == 0 && (words[2] & 32'hfff8_1000) == 32'h9480_0000;
    assign texture_mode = ((list == 0 && (opaque_replace || opaque_modulate)) ||
                           (list == 2 && translucent_texture) ||
                           (list == 4 && punch_texture) || punch_decal) &&
                          texture_object &&
                          ((words[1][31:29] inside {3'd4, 3'd6}) ||
                           // Autosort overrides NEVER per tile, after binning.
                           (list == 2 && !sprite_header && words[1][31:29] == 0) ||
                           (words[1][31:29] == 7 && (punch_decal || (list inside {3'd0, 3'd2})))) &&
                          (!sprite_header || !words[1][28]) && (list == 2 || punch_decal || !words[1][26]) &&
                          // The two trilinear passes need a second level only on mipmapped textures.
                          (!words[2][14] || !words[3][31]) && (!decal || punch_decal || list == 0 ||
                               (list == 2 && words[2][31:24] inside {8'h94, 8'h84})) &&
                          (indexed_texture || ((yuv_texture || direct_texture) && words[3][24:21] == 0 &&
                              (!words[3][25] || words[3][26])));
    assign intensity_color[31:24] = face_color[31:24];
    assign intensity_offset[31:24] = face_offset[31:24];
    for (genvar lane = 0; lane < 3; ++lane) begin : intensity
        (* multstyle = "dsp" *) logic [16:0] product, offset_product;
        assign product = face_color[lane*8+:8] * vertex_intensity;
        assign offset_product = face_offset[lane*8+:8] * offset_intensity;
        assign intensity_color[lane*8+:8] = 8'(product >> 8);
        assign intensity_offset[lane*8+:8] = 8'(offset_product >> 8);
    end
    // Each accepted word carries at most one coordinate. The eight-word
    // packets place A.xyz, B.xyz, C.xyz, D.xy at offsets 1 through 11.
    // The second half of a split float vertex contains only colours.
    logic [31:0] coord_word, shifted;
    logic [3:0] coord_index, shifted_index, position_index;
    logic coord_valid, shifted_valid, position_valid;
    logic below_range, above_range, coord_negative;
    wire [7:0] coord_exp = coord_word[30:23];
    wire is_z = coord_index inside {4'd3, 4'd6, 4'd9};
    wire [4:0] shift_count = (is_z ? 5'd6 : 5'd10) - coord_exp[4:0];

    // Align the leading one to bit 31 for Q8.24 depth. For X/Y, discard
    // the bottom five bits after shifting to recover the Q15 magnitude.
    always_ff @(posedge clk) begin
        coord_valid <= ready && valid && !float_vertex_second;
        coord_word <= data;
        coord_index <= {sprite_second,beat};
        shifted_valid <= coord_valid;
        shifted_index <= coord_index;
        shifted <= {1'b1,coord_word[22:0],8'b0} >> shift_count;
        below_range <= coord_exp < (is_z ? 8'd103 : 8'd112);
        above_range <= coord_exp >= (is_z ? 8'd135 : 8'd138);
        coord_negative <= coord_word[31];
    end

    // Q14 rounds magnitude to nearest with ties away from zero. For
    // negative values -(m+g) is ~m+!g. Q4 truncates independently.
    // The range limits replace the magnitude ahead of the same adder.
    wire [25:0] q14_magnitude = {shifted[31] && !above_range, shifted[30:6] | {25{above_range}}} & {26{!below_range}};
    wire q14_round = below_range ? coord_negative : !above_range && (shifted[5] ^ coord_negative);
    wire signed [25:0] q14 = (q14_magnitude ^ {26{coord_negative}}) + 26'(q14_round);
    wire [15:0] trunc_q4 = {1'b0,shifted[30:16]};
    // Tile bounds treat every negative position as zero.
    wire [15:0] bound = tile_bound(below_range || (TILE_BOUNDS_ONLY && coord_negative) ? 16'd0 :
                        above_range ? (coord_negative ? 16'h8000 : 16'h7fff) :
                        coord_negative ? -trunc_q4 : trunc_q4);
    wire [31:0] depth_q24 = coord_negative || below_range ? 32'd0 :
                             above_range ? 32'hffff_ffff : shifted;
    logic [3:0][15:0] tile_x, tile_y;
    logic signed [25:0] position, ax, ay;
    always_ff @(posedge clk) begin
        position_valid <= shifted_valid;
        position_index <= shifted_index;
        position <= q14;
        if (shifted_valid) case (shifted_index)
            1: begin tile_x[0] <= bound; ax <= q14; end
            2: begin tile_y[0] <= bound; ay <= q14; end
            3: sprite_z[2] <= depth_q24;
            4: tile_x[1] <= bound;
            5: tile_y[1] <= bound;
            6: sprite_z[3] <= depth_q24;
            7: tile_x[2] <= bound;
            8: tile_y[2] <= bound;
            9: sprite_z[1] <= depth_q24;
            10: tile_x[3] <= bound;
            11: tile_y[3] <= bound;
            default: ;
        endcase
    end

    // A is available before B, C and D. The last difference retires
    // before INTERPRET, even for consecutive input words without gaps.
    wire y_axis = position_index inside {4'd5, 4'd8, 4'd11};
    wire signed [25:0] origin = y_axis ? ay : ax;
    wire signed [26:0] delta = 27'(position) - 27'(origin);
    always_ff @(posedge clk) begin
        if (position_valid) case (position_index)
            4: abx <= delta;
            5: aby <= delta;
            7: acx <= delta;
            8: acy <= delta;
            10: adx <= delta;
            11: ady <= delta;
            default: ;
        endcase
    end

    logic [1:0] tile_point;
    always_comb begin
        if (state == CONVERT) tile_point = 0;
        else if (modifier_mode) tile_point = sprite_point;
        else case (sprite_point)
            0: tile_point = 3;
            1: tile_point = 2;
            2: tile_point = 0;
            3: tile_point = 1;
        endcase
    end

    // TA supplies A.xyz, B.xyz, C.xyz, and D.xy in two 32-byte transfers.
    // Strip order D,C,A,B gives coverage of both halves on the A-C diagonal.
    wire vertex_sprite = state inside {SPRITE_CONVERT, SPRITE_STORE};
    // Only sprites reach point 3. A modifier triangle uses points 0 to 2.
    // Index the four sprite sources in binary, so that each bit takes one
    // four-way select.
    wire [3:0][31:0] sprite_x = {words[2], vertex_q[6], vertex_q[3], vertex_q[0]};
    wire [3:0][31:0] sprite_y = {words[3], words[0], vertex_q[4], vertex_q[1]};
    wire [1:0] pick_z = {!vertex_sprite || tile_point == 2, !vertex_sprite || tile_point == 1};
    function automatic logic [31:0] select4(input logic [3:0][31:0] value, input logic [1:0] pick);
        return pick[1] ? (pick[0] ? value[3] : value[2]) : (pick[0] ? value[1] : value[0]);
    endfunction
    assign vert_x = vertex_sprite ? select4(sprite_x, tile_point) : words[1];
    assign vert_y = vertex_sprite ? select4(sprite_y, tile_point) : words[2];
    assign vert_z = select4({words[3], words[1], vertex_q[5], vertex_q[2]}, pick_z);
    // For an axis-aligned rectangle the two signed weights are
    // -area and area. D's attributes are A+C-B, reducing to U from A
    // and V from C for matching edges. D stores those when converted.
    // Reuse them only when their Q18 round trip is exact. Other shapes
    // and encodings take the same plane path and patch all live words.
    function automatic logic exact_uv(input logic [15:0] bits);
        return bits == 0 || (bits[14:11] == 4'd7 && bits[10:9] != 0) ||
               (bits[14:10] == 5'd16 && (!bits[9] || bits[8:7] == 0));
    endfunction
    logic rectangle_uv;
    always_ff @(posedge clk) begin
        rectangle_uv <= aby == 0 && adx == 0 && abx == acx && ady == acy &&
                        words[5][15:0] == words[6][15:0] &&
                        words[6][31:16] == words[7][31:16] &&
                        exact_uv(words[5][31:16]) && exact_uv(words[7][15:0]);
    end

    wire signed [52:0] cross_difference = previous_cross_product - cross_product;
    // Each determinant is twice a triangle area in a square of side
    // 2^26-1. Its magnitude is strictly below 2^52. Use signed 53x33
    // split at bit 26, with zero-extended low limbs. Sum three terms
    // in the DSPs before propagating carries between limbs.
    wire signed [26:0] xl = {1'b0,plane_lhs[25:0]}, xh = plane_lhs[52:26];
    wire signed [26:0] yl = {1'b0,plane_rhs[25:0]};
    wire signed [6:0] yh = plane_rhs[32:26];
    wire first_mac = state==SPRITE_PLANE && product_index==1;
    wire mac_step = (state==SPRITE_PLANE && product_index!=0) ||
                    (state==SPRITE_WEIGHT_PLANE && product_index==0);
    (* multstyle="dsp" *) logic signed [54:0] ll, hl;
    (* multstyle="dsp" *) logic signed [34:0] lh, hh;
    logic signed [55:0] middle;
    logic signed [87:0] joined;
    always_ff @(posedge clk) begin
        if (mac_step) begin
            ll <= xl*yl + (first_mac ? 55'sd0 : ll);
            hl <= xh*yl + (first_mac ? 55'sd0 : hl);
            lh <= xl*yh + (first_mac ? 35'sd0 : lh);
            hh <= xh*yh + (first_mac ? 35'sd0 : hh);
        end
        middle <= 56'(hl) + 56'(lh) + 56'($signed(ll[54:26]));
        joined <= {36'(hh)+36'($signed(middle[55:26])),middle[25:0],ll[25:0]};
    end
`ifdef VERILATOR
    wire signed [89:0] plane_numerator = 90'(joined);
    logic signed [89:0] model;
    always_ff @(posedge clk) if (!reset) begin
        if (state==SPRITE_PLANE && product_index==0) begin
            assert(area != {1'b1,52'b0} && weight_b != {1'b1,52'b0} && weight_c != {1'b1,52'b0});
            if (sprite_plane == PLANE_U && rectangle_uv && area != 0) begin
                assert (textured && weight_b == -area && weight_c == area);
                assert (words[5][15:0] == words[6][15:0] && words[6][31:16] == words[7][31:16]);
                assert (exact_uv(words[5][31:16]) && exact_uv(words[7][15:0]));
            end
            model <= 90'(area)*90'(plane_vertex);
        end
        if (state==SPRITE_PLANE && product_index!=0)
            model <= model + (product_index==1 ? 90'(weight_b) : 90'(weight_c)) * 33'(plane_vertex-plane_a);
        if (state==SPRITE_DIV_LOAD) assert(model==plane_numerator && plane_abs[87:86]==0);
    end
`endif
    // Only 32 quotient bits and unsigned saturation are observable.
    // Three products below 2**84 bound the numerator below 2**86, and the
    // determinant is below 2**52. A magnitude of 2**84 or more therefore
    // always saturates. Otherwise the first step tests the upper bits
    // against abs(area), and bit 32 records overflow. With no overflow it
    // leaves a proper remainder for the 32 retained bits. AREA holds through
    // the division, so each trial adds it with the sign that subtracts.
    wire [87:0] plane_abs = (joined ^ {88{joined[87]}}) + 88'(joined[87]);
    wire [52:0] divide_shifted = {remainder, quotient[32]};
    wire [53:0] divide_trial = {1'b0,divide_shifted} + ({area[52],area} ^ {54{!area[52]}}) + 54'(!area[52]);
    wire divide_bit = !divide_trial[53];
    wire [52:0] divide_remainder = divide_bit ? divide_trial[52:0] : divide_shifted;
    wire [31:0] fourth_magnitude = (sprite_plane == PLANE_Z && negative_plane) ? 32'd0 :
                                   (plane_high || quotient[32] ? 32'hffff_ffff : quotient[31:0]);
    wire [31:0] fourth_attribute = plane_float(fourth_magnitude, negative_plane, sprite_plane == PLANE_Z);
    // All four corners occupy the vertex ring. Patch D's selected plane word
    // before EMIT, so the existing synchronous read also supplies corner D.
    wire store_vertex = state == VERTEX || state == SPRITE_STORE;
    // The positions follow the same ring and synchronous read as the
    // vertex words, including both retained vertices across wraparound.
    (* ramstyle = "M20K" *) logic [32:0] ring_bounds [8];
    always_ff @(posedge clk) begin
        if (store_vertex) ring_bounds[write_vertex] <= {scaled_x,scaled_y,finite_position};
        {vx,vy,finite_vertex} <= ring_bounds[read_slot];
    end
`ifdef VERILATOR
    logic [7:0][15:0] check_x, check_y;
    logic [7:0] check_ok;
    logic [2:0] check_index;
    logic check_collision;
    always_ff @(posedge clk) begin
        check_index <= read_vertex;
        check_collision <= store_vertex && read_slot == write_vertex;
    end
    always @(posedge clk) if (!reset_packet && strip_valid && !check_collision && {1'b0,check_index} < strip_size)
        assert ({vx,vy,finite_vertex} == {check_x[check_index],check_y[check_index],check_ok[check_index]});
    // CONVERT holds its bound until the next vertex is accepted.
    // RETAIN consumes the last pair, even when EMIT has staged a packet.
    logic [15:0] prior_x, prior_y;
    logic prior_finite;
    always_ff @(posedge clk)
        if (state==CONVERT || state==SPRITE_CONVERT)
            {prior_x,prior_y,prior_finite} <= {scaled_x,scaled_y,finite_position};
`endif
    wire patch_d = state == SPRITE_WRITE;
    wire [2:0] store_slot = patch_d ? strip_base : write_vertex;
    wire [3:0] write_row = capture_first ? 4'd8 : {1'b0,write_vertex};
    wire [3:0] write_patch_row = capture_first ? 4'd8 : {1'b0,store_slot};
    wire [6:0][31:0] write_payload;
    assign write_payload[1:0] = {vert_y,vert_x};
    // Select the packet word first, then the color, zero or patch.
    // Corner D takes U from A and V from C.
    wire sprite_store = state == SPRITE_STORE;
    wire [1:0] pick_u = {!sprite_store || tile_point == 2, !sprite_store || tile_point == 1};
    wire [15:0] u_word = pick_u[1] ? (pick_u[0] ? words[4][31:16] : words[7][31:16]) :
                                     (pick_u[0] ? words[6][31:16] : words[5][31:16]);
    wire [15:0] v_word = !sprite_store ? words[5][31:16] : tile_point[1] ? words[7][15:0] :
                         tile_point[0] ? words[6][15:0] : words[5][15:0];
    wire use_color = !capture_first && !textured;
    wire full_uv = capture_first || (!sprite_store && !uv16);
    assign write_payload[2] = vert_z;
    assign write_payload[3] = use_color ? decoded_argb : {u_word, full_uv ? words[4][15:0] : 16'd0};
    assign write_payload[4] = {full_uv || (sprite_store && textured) ? v_word :
                               sprite_store ? 16'd0 : words[4][15:0],
                               full_uv ? words[5][15:0] : 16'd0};
    assign write_payload[5] = capture_first ? words[6] :
                              (textured || state==VERTEX) ? decoded_argb : 32'd0;
    assign write_payload[6] = capture_first ? words[7] :
                              (textured || state==VERTEX) ? decoded_offset : 32'd0;
    for (genvar n = 0; n < 7; ++n) begin : vertex_field
        (* ramstyle = "M20K, no_rw_check" *) logic [31:0] field_words [16];
        if (n >= 2 && n <= 4) begin : patchable
            wire patch_field = patch_d && (n == 2 ? sprite_plane == PLANE_Z :
                                           n == 3 ? sprite_plane == PLANE_U : sprite_plane == PLANE_V);
            always_ff @(posedge clk) begin
                if (store_vertex || patch_field || capture_first)
                    field_words[write_patch_row] <= patch_field ? fourth_attribute : write_payload[n];
                vertex_q[n] <= field_words[read_row];
            end
        end else begin : fixed_field
            always_ff @(posedge clk) begin
                if (store_vertex || capture_first)
                    field_words[write_row] <= write_payload[n];
                vertex_q[n] <= field_words[read_row];
            end
        end
    end
    // Signed 18-bit fraction from the high half of a guest float, which
    // truncates toward zero. Larger exponents give a 2**24 sentinel.
    function automatic logic [24:0] uv_magnitude(input logic [14:0] bits);
        logic [23:0] aligned;
        if (bits[14:7] < 109) return 25'd0;
        if (bits[14:7] > 132) return 25'h100_0000;
        aligned = {1'b1,bits[6:0],16'd0} >> (5'd4 - bits[11:7]);
        return {1'b0,aligned};
    endfunction
    always_comb begin
        logic [31:0] depth, packed_uv;
        logic [15:0] uv_bits;
        logic uv_negative;
        case (product_index)
            0: {depth, packed_uv} = {sprite_z[2], words[5]};
            1: {depth, packed_uv} = {sprite_z[3], words[6]};
            default: {depth, packed_uv} = {sprite_z[1], words[7]};
        endcase
        uv_bits = sprite_plane == PLANE_U ? packed_uv[31:16] : packed_uv[15:0];
        uv_negative = sprite_plane != PLANE_Z && uv_bits[15];
        plane_vertex = (sprite_plane == PLANE_Z ? {1'b0,depth} :
                        {8'b0,uv_magnitude(uv_bits[14:0])} ^ {33{uv_negative}}) + 33'(uv_negative);
        // Products 0 to 5 are abx*acy, aby*acx, adx*acy, ady*acx, abx*ady
        // and aby*adx, so the low index bits select the left side.
        cross_lhs = product_index[1] ? (product_index[0] ? ady : adx) : (product_index[0] ? aby : abx);
        cross_rhs = product_index[2] ? (product_index[0] ? adx : ady) : (product_index[0] ? acx : acy);
    end
    // Reconstruct the fourth corner on the same screen-space Z, U and V
    // planes as A/B/C. Reuse the cross products and divider for each plane.
    always_ff @(posedge clk) begin
        case (state)
            SPRITE_DIFF: product_index <= 0;
            SPRITE_PRODUCTS: begin
                // Each determinant uses the two preceding products.
                cross_product <= cross_lhs * cross_rhs;
                previous_cross_product <= cross_product;
                if (product_index == 2) area <= cross_difference;
                if (product_index == 4) weight_b <= cross_difference;
                product_index <= product_index + 1'b1;
            end
            SPRITE_WEIGHTS: begin
                weight_c <= cross_difference;
                // The first vertex of every plane subtracts zero.
                plane_a <= '0;
                product_index <= 0;
            end
            SPRITE_PLANE: begin
                // Register one pair per vertex. A remains available
                // for both full-width differences.
                if (product_index==0) plane_a <= plane_vertex;
                plane_lhs <= product_index==0 ? area :
                             product_index==1 ? weight_b : weight_c;
                plane_rhs <= plane_vertex-plane_a;
                product_index <= product_index == 2 ? 3'd0 : product_index + 1'b1;
            end
            SPRITE_WEIGHT_PLANE: begin
                // Final MAC, middle carry, then high carry. DIV_LOAD
                // still sees the complete numerator on its original edge.
                product_index <= product_index + 1'b1;
            end
            SPRITE_DIV_LOAD: begin
                quotient <= plane_abs[32:0];
                negative_plane <= area[52] != joined[87];
                plane_high <= |plane_abs[85:84];
                remainder <= {1'b0,plane_abs[83:33]};
                divide_left <= 6'd32;
            end
            SPRITE_DIV: begin
                quotient <= {quotient[31:0],divide_bit};
                remainder <= divide_remainder[51:0];
                divide_left <= divide_left - 1'b1;
            end
            SPRITE_WRITE: begin
                product_index <= 0;
                plane_a <= '0;
            end
            default: ;
        endcase
    end

    // The control rectangle persists until updated. Each polygon header
    // snapshots it for the strips that follow, independently of global clip.
    always_ff @(posedge clk) begin
        if (reset) user_clip_rect <= {6'd0, 6'd39, 4'd0, 4'd14};
        else if (!new_list && state == INTERPRET && !sprite_second && !color_second && !float_vertex_second &&
                 strip_size == 0 && words[0][31:29] == 1)
            user_clip_rect <= {words[4][5:0], words[6][5:0], words[5][3:0], words[7][3:0]};
    end

    // Only type 2 supplies new face colours. Type 3 reuses them after
    // intervening packed, float or sprite headers, with no second packet.
    always_ff @(posedge clk) begin
        if (reset_packet) begin
            face_color <= '1;
            face_offset <= '1;
        end else if (state == INTERPRET && color_second) begin
            {face_color, face_offset} <= next_colors;
        end else if (state == CONVERT && global_header && !sprite_header &&
                     !modifier_mode && words[0][5:4] == 2 && !words[0][2]) begin
            face_color <= packet_colors[31:0];
        end
    end

    // Reset invalidates the packet, header and strip in the control block.
    // The next complete packet and strip refill their storage before use.
    // An EMIT strip remains untouched until the binner finishes reading it.
    always_ff @(posedge clk) begin
        case (state)
            // The second half is eight color DWORDs, not another PCW.
            // Preserve XYZ, UV, and end-of-strip from the first half in words.
            RECEIVE: if (valid && !float_vertex_second) words[beat] <= data;
            EMIT: if (valid && stage_body) words[beat] <= data;
            INTERPRET: if (float_vertex_second) begin
                {decoded_argb, decoded_offset} <= next_colors;
            end
            CONVERT, SPRITE_CONVERT: if (state == CONVERT && global_header) begin
                // Dummy headers in empty lists do not need renderable modes.
                packed_polygon <= !sprite_header && (list inside {3'd0,3'd2,3'd4}) &&
                                  words[0][7:0] == 0;
                submit_mode <= sprite_header ? untextured_sprite || textured_sprite : modifier_mode || opaque_mode || texture_mode || translucent_mode;
                textured <= sprite_header ? textured_sprite : texture_mode;
                shadow <= !sprite_header && words[0][7];
                sprite_mode <= sprite_header;
                sprite_never <= words[1][31:29] == 0;
                user_clip_mode <= words[0][17:16];
                {user_xmin, user_xmax, user_ymin, user_ymax} <= user_clip_rect;
                header_isp <= modifier_mode ? (MODIFIER_VOLUMES ? normalized_modifier_isp : words[1]) : {words[1][31:26], words[0][3:0], words[1][21:0]};
                tsp <= words[2];
                tcw <= words[3];
                intensity_mode <= words[0][5];
                uv16 <= words[0][0];
                if (sprite_header) begin
                    // Sprite colours belong to the header and apply to all four corners.
                    decoded_argb <= words[4];
                    decoded_offset <= words[0][2] ? words[5] : 32'd0;
                end
                float_color_mode <= words[0][5:4] == 1;
            end else begin
                scaled_x <= tile_x[tile_point];
                scaled_y <= tile_y[tile_point];
                finite_position <= vert_x[30:23] != 8'hff && vert_y[30:23] != 8'hff &&
                                   vert_z[30:23] != 8'hff;
                if (state == CONVERT && !split_float_vertex) begin
                    decoded_argb <= float_color_mode ? packet_colors[31:0] :
                        intensity_mode ? intensity_color : words[6];
                    decoded_offset <= intensity_mode ? intensity_offset : words[7];
                end
            end
`ifdef VERILATOR
            VERTEX: begin
                check_x[strip_size[2:0]] <= scaled_x;
                check_y[strip_size[2:0]] <= scaled_y;
                check_ok[strip_size[2:0]] <= finite_position;
            end
            SPRITE_STORE: begin
                check_x[3'(sprite_point)] <= scaled_x;
                check_y[3'(sprite_point)] <= scaled_y;
                check_ok[3'(sprite_point)] <= finite_position;
            end
            RETAIN: begin
                check_x[0] <= prior_x;
                check_x[1] <= scaled_x;
                check_y[0] <= prior_y;
                check_y[1] <= scaled_y;
                check_ok[0] <= prior_finite;
                check_ok[1] <= finite_position;
                if (!reset_packet) begin
                    assert (strip_size>=3 && strip_size<=8);
                    assert ({prior_x,prior_y,prior_finite} ==
                        {check_x[3'(strip_size-2)],check_y[3'(strip_size-2)],check_ok[3'(strip_size-2)]});
                    assert ({scaled_x,scaled_y,finite_position} ==
                        {check_x[3'(strip_size-1)],check_y[3'(strip_size-1)],check_ok[3'(strip_size-1)]});
                end
            end
`endif
            default: ;
        endcase
    end

    always_ff @(posedge clk) begin
        list_done <= 0;
        if (reset_packet) begin
            state <= RECEIVE;
            staged_complete <= 0;
            beat <= 0;
            list <= 0;
            list_open <= 0;
            header <= 0;
            strip_size <= 0;
            // Group_En clear reuses the previous strip length, even when
            // TA_LIST_INIT starts a fresh parameter buffer (Zombie Revenge).
            if (reset) strip_limit <= 3;
            fault <= 0;
            sprite_second <= 0;
            color_second <= 0;
            float_vertex_second <= 0;
        end else begin
            case (state)
                RECEIVE: if (valid) begin
                    if (last != (&beat)) begin
                        fault <= 1;
                        beat <= 0;
                    end else begin
                        beat <= beat + 1'b1;
                        if (last)
                            state <= INTERPRET;
                    end
                end
                INTERPRET: begin
                    state <= RECEIVE;
                    if (float_vertex_second) begin
                        float_vertex_second <= 0;
                        state <= CONVERT;
                    end else if (color_second) color_second <= 0;
                    else if (sprite_second) begin
                        sprite_second <= 0;
                        if (!sprite_mode || !sprite_never) begin
                            sprite_point <= 0;
                            state <= SPRITE_CONVERT;
                        end
                    end else case (words[0][31:29])
                        0: if (strip_size == 0) begin
                            if (list <= 4)
                                list_done[list] <= 1;
                            header <= 0;
                            list_open <= 0;
                            list <= 0;
                        end else begin
                            fault <= 1;
                            strip_size <= 0;
                        end
                        1: if (strip_size != 0) fault <= 1;
                        4,5: if (strip_size == 0) begin
                            list <= list_open ? list : words[0][26:24];
                            list_open <= 1;
                            header <= 1;
                            if (!sprite_header && words[0][23])
                                strip_limit <= next_strip_limit;
                            state <= CONVERT;
                        end else fault <= 1;
                        7: if (header && submit_mode) begin
                            strip_end <= words[0][28];
                            if (split_float_vertex && !modifier_mode) begin
                                float_vertex_second <= 1;
                            end else if (!sprite_mode && !modifier_mode) state <= CONVERT;
                            else if (words[0][28]) begin
                                sprite_second <= 1;
                            end else fault <= 1;
                        end else if (header && packed_polygon &&
                                     words[1][31] && words[1][30:23] != 8'hff &&
                                     words[2][31] && words[2][30:23] != 8'hff &&
                                     words[3][30:23] != 8'hff) begin
                            // Unsupported packed filler strips entirely above
                            // and left of the viewport cannot cover a sample.
                            // Keep the strip open until EOS. A visible vertex
                            // still faults, even after an offscreen prefix.
                            strip_size <= words[0][28] ? 0 : 1;
                        end else fault <= 1;
                        default: fault <= 1;
                    endcase
                end
                CONVERT: begin
                    // A single-volume textured type 2 header with Offset always
                    // carries face colors, even if an empty strip uses dummy ISP/TSP.
                    if (global_header && !sprite_header && !modifier_mode &&
                        words[0][6:2] == 5'b01011)
                        color_second <= 1;
                    state <= global_header ? RECEIVE : VERTEX;
                end
                SPRITE_CONVERT: state <= SPRITE_STORE;
                SPRITE_STORE: if (modifier_mode && sprite_point == 2) begin
                    strip_size <= 3;
                    state <= EMIT;
                end else if (sprite_point != 3) begin
                    sprite_point <= sprite_point + 1'b1;
                    state <= SPRITE_CONVERT;
                end else if (sprite_z[1] == sprite_z[2] && sprite_z[3] == sprite_z[2]) begin
                    if (textured) begin
                        sprite_plane <= PLANE_U;
                        state <= SPRITE_DIFF;
                    end else begin
                        strip_size <= 4;
                        state <= EMIT;
                    end
                end else begin
                    sprite_plane <= PLANE_Z;
                    state <= SPRITE_DIFF;
                end
                SPRITE_DIFF: state <= SPRITE_PRODUCTS;
                SPRITE_PRODUCTS: if (product_index == 5) state <= SPRITE_WEIGHTS;
                SPRITE_WEIGHTS: state <= SPRITE_PLANE;
                SPRITE_PLANE: if (area == 0) state <= RECEIVE;
                              else if (sprite_plane == PLANE_U && rectangle_uv) begin
                                  strip_size <= 4;
                                  state <= EMIT;
                              end else if (product_index == 2) state <= SPRITE_WEIGHT_PLANE;
                SPRITE_WEIGHT_PLANE: if (product_index == 2) state <= SPRITE_DIV_LOAD;
                SPRITE_DIV_LOAD: state <= SPRITE_DIV;
                SPRITE_DIV: if (divide_left == 0) state <= SPRITE_WRITE;
                SPRITE_WRITE: begin
                    if (textured && sprite_plane != PLANE_V) begin
                        sprite_plane <= sprite_plane == PLANE_Z ? PLANE_U : PLANE_V;
                        state <= SPRITE_PLANE;
                    end else begin
                        strip_size <= 4;
                        state <= EMIT;
                    end
                end
                VERTEX: begin
                    // An explicitly ended strip with fewer than three
                    // vertices has no triangle. Keep the polygon header
                    // for the next strip and emit nothing to the binner.
                    if (strip_end && strip_size < 2) begin
                        strip_size <= 0;
                        state <= RECEIVE;
                    end else begin
                        strip_size <= strip_size + 1'b1;
                        state <= strip_end || strip_size + 4'd1 == strip_limit ? EMIT : RECEIVE;
                    end
                end
                EMIT: begin
                    if (capture_first) begin
                        sprite_second <= 1;
                        staged_complete <= 0;
                    end else if (valid && stage_body) begin
                        beat <= beat + 1'b1;
                        staged_complete <= last;
                    end
                    if (strip_ready) state <= RETAIN;
                end
                RETAIN: begin
                    strip_size <= strip_end ? 0 : 2;
                    staged_complete <= 0;
                    state <= staged_complete ? INTERPRET : RECEIVE;
                end
                default: state <= RECEIVE;
            endcase
        end
    end
    wire unused_fields = &{1'b0, divide_remainder[52], plane_abs[87:86]};
endmodule

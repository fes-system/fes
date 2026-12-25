// Sample direct, VQ, indexed and YUV422 textures through the 64-bit VRAM aperture.
// Texture coordinates are signed Q14. Weight each one by edge * reciprocal W
// before dividing by the sum, so interpolation works on perspective geometry.
module fes_holly_texture #(parameter bit TOKEN_MIP = 0) (
    output logic perspective_dividing,
    input  logic clk, reset, invalidate_all, write_valid,
    input  logic [24:2] write_word,
    input  logic [2:0] write_span,
    input  logic fragment_valid,
    output logic fragment_ready,
    input  logic [2:0][34:0] weights,
    input  logic [2:0][23:0] depth,
    input  logic [1:0] uv_half,
    input  logic signed [2:0][17:0] u, v,
    input  logic [62:0] material,
    input logic [3:0] palette_wstrb,
    input logic [9:0] palette_word,
    input logic [31:0] palette_data,
    input logic [1:0] palette_format,
    input logic [1:0] shade_instruction,
    input logic ignore_texture_alpha, ignore_vertex_alpha,
    input logic indexed_texture,
    input logic [5:0] palette_bank,
    input logic [1:0] texture_format,
    input  logic linear_texture, packed_gouraud, half_offset, vq, mipmapped,
    input  logic [3:0] mip_drop,
    input  logic mip_pending,
    input logic [31:0] project_q,
    input  logic [1:0] project_parity,
    input  logic geom_mate,
    input logic geom_wait,geom_enable,geom_track,geom_clear,geom_small,
    input logic [71:0] geom_coeff,
    input logic signed [3:0] geom_exp,
    input  logic [2:0][31:0] vertex_colors,
    input  logic [2:0][31:0] vertex_offsets,
    output logic read_valid,
    input  logic read_ready,
    output logic [28:0] read_address,
    input  logic [255:0] read_data,
    output logic color_valid,
    input  logic color_ready,
    output logic [31:0] color,
    output logic [7:0] fog_alpha
);
    typedef enum logic [2:0] {
        WAIT_UV, FETCH, SHADE, ROW_SUM, QUAD_ROW1
    } sample_state_t;
    typedef enum logic [1:0] {DIVIDER_IDLE, DIVIDING, COORDINATES} divider_state_t;
    sample_state_t sample_state;
    divider_state_t divider_state;
    typedef logic signed [44:0] uv_sum_t;
    typedef logic [43:0] division_t;
    wire constant_shade = vertex_colors[0] == vertex_colors[1] && vertex_colors[0] == vertex_colors[2] &&
                          vertex_offsets[0] == vertex_offsets[1] && vertex_offsets[0] == vertex_offsets[2];
    wire interpolate_shade = packed_gouraud && !constant_shade;
    wire use_full = interpolate_shade || (vq && !bilinear);
    wire point_mode = !vq && !bilinear && !interpolate_shade;
    wire bilinear_stream = bilinear && !interpolate_shade;
    // A nonnegative weighted average cannot exceed its vertex bounds.
    // The full path starts with nine UV digits and eight color bits.
    logic [2:0] uv_skip_one, uv_skip_two;
    for (genvar n = 0; n < 3; n++) begin : full_prefix_bounds
        wire [17:0] x = u[n], y = v[n];
        assign uv_skip_one[n] = (x[17:16] == 0 || (&x[17:16] && |x[15:0])) &&
                                (y[17:16] == 0 || (&y[17:16] && |y[15:0]));
        assign uv_skip_two[n] = (x[17:14] == 0 || (&x[17:14] && |x[13:0])) &&
                                (y[17:14] == 0 || (&y[17:14] && |y[13:0]));
    end
    wire [31:0] color_diff = (vertex_colors[0] ^ vertex_colors[1]) | (vertex_colors[0] ^ vertex_colors[2]);
    wire [31:0] offset_diff = (vertex_offsets[0] ^ vertex_offsets[1]) | (vertex_offsets[0] ^ vertex_offsets[2]);
    wire common_top = !(|(color_diff & 32'h80808080)) && !(|(offset_diff & 32'h80808080));
    logic [1:0] load_prefix;
    logic [3:0] divide_digit;
    logic [25:0] divisor, load_divisor;
    logic [2:0][23:0] color_weights, load_weights;
    logic [2:0][24:0] color_pair_weights;
    logic [1:0][44:0] load_uv;
    logic signed [1:0][17:0] fixed_uv;
    // The full divider still has a registered load boundary.
    (* preserve *) logic full_load;
    wire full_dividing = divider_state == DIVIDING;
    logic signed [19:0] tex_u, tex_v;
    logic signed [14:0] sample_u, sample_v;
    logic [4:0] fraction_u, fraction_v;
    typedef logic [4:0] mip_token_t;
    mip_token_t prepared_lod[3],head_lod;
    logic fetch_local;
    logic [3:0] fetch_width;
    logic [22:0] fetch_vq_base;
    wire project_context = TOKEN_MIP && geom_enable &&
        vq && bilinear && mipmapped && !linear_texture && uv_half==0 &&
        ((!geom_small && width_base==8 && material[54:52]==3'd5)||
         (geom_small && width_base==7 && material[54:52]==3'd4));
    wire need_fast = project_context && bilinear_stream && bilinear_valid[1];
    wire need_full = project_context && divider_state==COORDINATES;
    logic project_done;
    logic [3:0] project_level_raw;
    wire [3:0] project_level = project_level_raw > width_base ? width_base : project_level_raw;
    wire project_start=need_full&&!mip_pending;
    wire project_take=full_owned&&take_full;
    logic qfull,qempty;
    logic [20:0] qhead;
    wire qtrack=TOKEN_MIP && geom_track;
    wire new_fragment=fragment_valid && fragment_ready;

    // One early vote per qualified reciprocal output, even if the global
    // stream cannot advance for a texture hold. Q follows that early
    // handshake, but mip-dependent coordinates still consume in order.
    wire vote_reset=reset||geom_clear;
    logic early_launched;
    wire early_valid=TOKEN_MIP && qtrack && bilinear_stream && reciprocal_valid;
    wire early_local=early_valid && project_context;
    wire early_offer=early_local && !early_launched && !mip_pending && !geom_wait && !qempty && !full_owned;
    logic early_ready,fast_valid;
    logic [3:0] fast_raw;
    wire early_fire=early_offer && early_ready;
    wire early_wait=early_valid && (geom_wait || mip_pending ||
                                      (early_local && !early_launched && !early_fire));
    logic [3:0] fast_levels[4];
    logic [1:0] fast_rd,fast_wr;
    logic [2:0] fast_count;
    wire fast_space=fast_count!=4;
    wire fast_done=fast_count!=0;
    wire fast_push=fast_valid && fast_space && !full_owned && !vote_reset;
    wire fast_pop=need_fast && stream_advance && !vote_reset;
    wire [3:0] fast_raw_head=fast_levels[fast_rd];
    wire [3:0] fast_level=fast_raw_head>width_base ? width_base : fast_raw_head;

    always_ff @(posedge clk) begin
        if(vote_reset) begin
            early_launched<=0;
            fast_count<=0;
            fast_rd<=0;
            fast_wr<=0;
        end else begin
            if(stream_advance) early_launched<=0;
            else if(early_fire) early_launched<=1;
            if(fast_push) begin
                fast_levels[fast_wr]<=fast_raw;
                fast_wr<=fast_wr+1'b1;
            end
            if(fast_pop) fast_rd<=fast_rd+1'b1;
            case({fast_push,fast_pop})
                2'b10: fast_count<=fast_count+1'b1;
                2'b01: fast_count<=fast_count-1'b1;
                default: ;
            endcase
        end
    end

    wire qpop=qtrack && ((take_full&&!full_owned)||full_fire||early_fire||
                        (bilinear_stream&&stream_advance&&bilinear_valid[1]&&!need_fast));
    // Reserve capacity on acceptance and present the matching Q and parity
    // on the next clock, just as the pipelined depth converter does.
    logic [20:0] queued_q;
    always_ff @(posedge clk) if (qtrack && new_fragment)
        queued_q <= {project_parity, |project_q[31:18], project_q[17:0]};
    fes_holly_plod_qfifo qfifo(.clk, .reset, .clear(geom_clear), .reserve(qtrack && new_fragment),
        .pop(qpop), .data(queued_q), .full(qfull), .empty(qempty), .head(qhead));
    // A material context uses either streaming or full coordinates. A
    // full launch owns the shared leaf until its result is taken from
    // the original divider slot, retaining that exact winner Q head.
    logic full_owned;
    logic [1:0][17:0] full_uv_q;
    logic [63:0] full_color_q;
    logic full_zero_q;
    wire [1:0][17:0] take_fixed_uv = full_owned ? full_uv_q : fixed_uv;
    wire [63:0] take_interpolated_color = full_owned ? full_color_q : interpolated_color;
    wire take_full_zero = full_owned ? full_zero_q : (divisor == 0);
    wire full_offer=project_start && !qempty && !full_owned && !geom_wait && !vote_reset;
    wire full_fire=full_offer && early_ready;
    assign project_done=full_owned && fast_valid;
    assign project_level_raw=fast_raw;
    always_ff @(posedge clk) begin
        if(vote_reset) full_owned<=0;
        else if(full_fire) begin
            full_owned<=1;
            full_uv_q<=fixed_uv;
            full_color_q<=interpolated_color;
            full_zero_q<=divisor==0;
        end
        else if(project_take) full_owned<=0;
    end
    wire unused_wide_exact, unused_wide_retry;
    narrow_vote_pipe stream_votes(.clk,.reset(vote_reset),.in_valid(early_offer||full_offer),
        .in_ready(early_ready),.out_ready(full_owned ? project_take : fast_space),.half_texture(geom_small),.mate_enable(geom_mate),.mate_parity(qhead[20:19]),
        .q(qhead[18]?32'd0:32'(qhead[17:0])),
        .u(full_offer ? $signed(fixed_uv[0]) : $signed(reciprocal_uv[0])),
        .v(full_offer ? $signed(fixed_uv[1]) : $signed(reciprocal_uv[1])),
        .uv_adjust('0), .wide_enable(1'b0), .wide_cap('0),
        .wide_exact(unused_wide_exact), .wide_retry(unused_wide_retry),
        .coeff(geom_coeff),.exponent(geom_exp),.affine(mip_drop),.out_valid(fast_valid),.result(fast_raw));
    wire [4:0] fast_pick={need_fast&&fast_level!=mip_drop,fast_level};
    wire [4:0] full_pick={full_owned&&project_level!=mip_drop,project_level};
`ifdef VERILATOR
    int unsigned cnt_early,cnt_late,cnt_serial,cnt_serial_block,cnt_late_block;
    int unsigned cnt_early_wait,cnt_qfull,cnt_fast_full,cnt_held_tail,cnt_context,peak_fast;
    always_ff @(posedge clk) if(!reset) begin
        cnt_early<=cnt_early+int'(early_fire);
        cnt_late<=cnt_late+int'(fast_pop);
        cnt_serial<=cnt_serial+int'(full_fire);
        cnt_serial_block<=cnt_serial_block+int'(need_full&&!project_done);
        cnt_late_block<=cnt_late_block+int'(need_fast&&!fast_done);
        cnt_early_wait<=cnt_early_wait+int'(early_wait);
        cnt_qfull<=cnt_qfull+int'(qfull);
        cnt_fast_full<=cnt_fast_full+int'(!fast_space);
        cnt_held_tail<=cnt_held_tail+int'(bilinear_valid[4]&&!bilinear_can_step);
        cnt_context<=cnt_context+int'(geom_clear);
        if(int'(fast_count)>peak_fast) peak_fast<=int'(fast_count);
    end
    final $display("VELOCITY early=%0d late=%0d serial=%0d serial_block=%0d late_block=%0d early_wait=%0d qfull=%0d fast_full=%0d held_tail=%0d context=%0d peak_fast=%0d",
                   cnt_early,cnt_late,cnt_serial,cnt_serial_block,cnt_late_block,cnt_early_wait,cnt_qfull,
                   cnt_fast_full,cnt_held_tail,cnt_context,peak_fast);
    logic [57:0] full_q_pin;
    logic [35:0] full_uv_pin;
    always_ff @(posedge clk) if(!vote_reset) begin
        if(full_fire) begin
            full_q_pin<={stream_votes.mate_q[1][28:0],stream_votes.mate_q[0][28:0]};
            full_uv_pin<=fixed_uv;
        end
        if(full_owned) assert(full_uv_pin==full_uv_q && stream_votes.q_token==full_q_pin)
            else $fatal(1,"full handoff lost UV/Q ownership");
    end
    logic [36:0] vote_uv_log[16];
    logic [3:0] vote_log_rd,vote_log_wr;
    logic [4:0] votes_pending;
    // The full path and stream are separate context modes. At each late
    // rendezvous the original UV/zero must match exactly the early token.
    always_ff @(posedge clk) begin
        if(vote_reset) begin
            if(!reset) assert(votes_pending==0 && !early_launched && !fast_valid && !full_owned)
                else $fatal(1,"local vote leaked across command boundary");
            vote_log_rd<=0;vote_log_wr<=0;votes_pending<=0;
        end else begin
            assert(!(early_offer && full_offer) && !(early_fire && take_full));
            if(full_fire) assert(votes_pending==0 && fast_count==0 && !fast_valid);
            if(full_owned) assert(project_context && !bilinear_stream && votes_pending==0);
            if(project_take) assert(full_owned && project_done);
            assert(!fast_pop || (fast_done && votes_pending!=0));
            if(early_fire) begin
                assert(votes_pending<16);
                vote_uv_log[vote_log_wr]<={reciprocal_zero,reciprocal_uv};
                vote_log_wr<=vote_log_wr+1'b1;
            end
            if(fast_pop) begin
                assert(vote_uv_log[vote_log_rd]=={(bilinear_divisor[1] == 0),bilinear_uv})
                    else $fatal(1,"early local vote UV does not match late scale token");
                vote_log_rd<=vote_log_rd+1'b1;
            end
            case({early_fire,fast_pop})
                2'b10:votes_pending<=votes_pending+1'b1;
                2'b01:votes_pending<=votes_pending-1'b1;
                default: ;
            endcase
        end
    end
`endif
    wire prep_uv_local = TOKEN_MIP && fast_pick[4];
    wire prep_wrap_local = TOKEN_MIP && bilinear_stream && prepared_lod[0][4];
    wire prep_index_local = TOKEN_MIP && bilinear_stream && prepared_lod[1][4];
    wire head_local = TOKEN_MIP && head_lod[4];
    wire fetch_token_local = TOKEN_MIP && fetch_local;
    wire [3:0] width_base = 4'd3 + {1'b0, material[57:55]};
    wire [3:0] prep_uv_w = prep_uv_local ? width_base - fast_pick[3:0] : width_log;
    wire [3:0] prep_wrap_w = prep_wrap_local ? width_base - prepared_lod[0][3:0] : width_log;
    wire [3:0] prep_wrap_h = prep_wrap_local ? prep_wrap_w : height_log;
    wire [3:0] head_w = head_local ? width_base - head_lod[3:0] : width_log;
    wire [3:0] head_h = head_local ? head_w : height_log;
    wire [3:0] fetch_w = fetch_token_local ? fetch_width : width_log;
    wire [3:0] fetch_h = fetch_token_local ? fetch_w : height_log;
    wire [9:0] prep_wrap_um = mask_for(prep_wrap_w);
    wire [9:0] prep_wrap_vm = mask_for(prep_wrap_h);
    wire [9:0] fetch_um = mask_for(fetch_w);
    wire [9:0] fetch_vm = mask_for(fetch_h);
    wire [22:0] head_vq_base = head_local ?
        {material[19:0],3'b0} + 23'd2048 + 23'(mip_blocks(head_w)) : vq_index_base;
    wire [22:0] following_vq_base = fetch_token_local ? fetch_vq_base : vq_index_base;

    function automatic logic [9:0] mask_for(input logic [3:0] w);
        return (10'b1<<w)-10'd1;
    endfunction
    function automatic logic [19:0] square_index(input logic [9:0] a,b);
        for (int i=0;i<10;i++) square_index[2*i+:2]={a[i],b[i]};
    endfunction
    // Warm metadata follows precisely the original valid/data movement.
    // reset invalidates existing queues; payload won't be consumed until valid.
    assign head_lod = bilinear_stream ? prepared_lod[2] : full_pick;
    always_ff @(posedge clk) begin
        if(stream_advance && bilinear_stream) begin
            prepared_lod[0]<=fast_pick;
            for(int i=1;i<3;i++) prepared_lod[i]<=prepared_lod[i-1];
        end
        if(reset) fetch_local<=0;
        else if(take_uv) begin
            fetch_local<=head_local;
            fetch_width<=head_w;
            fetch_vq_base<=head_vq_base;
        end
    end
    logic bilinear, flip_u, flip_v, clamp_u, clamp_v;
    logic [3:0] width_log, height_log, minor_log;
    logic [9:0] width_mask, height_mask, minor_mask;
    logic [9:0] wrapped_u, wrapped_v;
    logic [19:0] texel_index;
    logic [2:0] request_count, address_valid;
    logic [1:0] response_tap;
    logic advance_address, cache_ready, texel_valid;
    // Retain the sub-word lane through the point FIFO or tap pipeline.
    wire yuv = !indexed_texture && texture_format == 3;
    wire packed_texture = indexed_texture || yuv;
    logic [23:0] word_address;
    logic [15:0] texel;
    logic cache_texel_valid;
    logic [15:0] cache_texel;
    logic [3:1][15:0] cache_adjacent;
    typedef enum logic [2:0] {VQ_ADDRESS, VQ_INDEX, VQ_INDEX_WAIT, VQ_TEXEL, VQ_TEXEL_WAIT} vq_state_t;
    vq_state_t vq_state;
    logic [22:0] vq_index_base, vq_index_byte;
    logic [21:0] direct_word_base;
    logic [21:2] vq_book_address;
    logic [1:0] vq_lane;
    logic vq_quad, vq_pair, vq_pair_x;
    logic [15:0] vq_pair_tl, vq_pair_other;
    logic footprint_valid, footprint_pending, footprint_fill;
    logic [3:0][15:0] footprint_data;
    wire footprint_hit = footprint_pending && footprint_valid && !write_valid && !invalidate_all;
    wire vq_first_half = vq && vq_pair && response_tap == 0 && !footprint_hit;
    wire vq_second_half = vq && vq_pair && response_tap != 0;
    logic [3:1][1:0] vq_quad_lanes;
    logic [3:1][15:0] adjacent_texels;
    logic quad_mode;
    logic [3:1][3:0] quad_offsets;
    logic [1:0][31:0] quad_row1;
    logic [31:0] expanded_texel;
    logic [31:0] left_texel, row0, filter_a, filter_b, face;
    logic first_row_pending;
    logic point_advance, point_enqueue, point_issue, point_request, point_response, point_product, point_dequeue;
    logic [2:0] point_in_flight;
    logic [23:0] point_address;
    logic point_address_valid, point_address_zero;
    logic [23:0] point_requests [2];
    logic [1:0] point_request_zero, point_request_count;
    logic point_request_write, point_request_read;
    logic [1:0] point_issue_slot, point_response_slot, point_write_slot, point_read_slot;
    logic [3:0] point_zero;
    logic [31:0] point_colors [4];
    logic [2:0] point_buffered;
    logic [31:0] filtered_color;
    logic output_pending;
    logic stream_advance, stream_accept;
    logic [4:0] bilinear_valid;
    logic [25:0] bilinear_divisor [2];
    logic signed [1:0][17:0] bilinear_uv;
    logic [19:0] bilinear_u [3], bilinear_v [3];
    logic [2:0] bilinear_zero;
    logic [9:0] stream_u, stream_v, first_right, first_lower;
    logic [19:0] stream_index;
    logic first_quad, first_vq_column, first_vq_row;
    logic [3:1][3:0] first_offsets;
    logic row_valid, vertical_valid, blend_valid, bilinear_shade_valid;
    logic [31:0] blend_face;
    logic [31:0] blend_offset, shade_offset;
    logic [63:0] filter_metadata [4];
    logic [1:0] metadata_write, metadata_read;
    logic [31:0] vertical_row0, vertical_row1;
    logic [5:0] vertical_fraction, vertical_inverse;
    wire output_ready = !output_pending || color_ready;
    wire shade_ready = !bilinear_shade_valid || output_ready;
    wire blend_ready = !blend_valid || shade_ready;
    wire vertical_ready = !vertical_valid || blend_ready;
    wire row_ready = !row_valid || vertical_ready;
    logic quad_tail;
    wire handoff_quad = sample_state == QUAD_ROW1 && row_ready;
    wire launch_vertical = (sample_state == ROW_SUM || quad_tail) && row_ready;
    wire advance_vertical = row_valid && vertical_ready;
    wire advance_blend = vertical_valid && blend_ready;
    wire advance_shade = blend_valid && shade_ready;
    wire output_push = (sample_state == SHADE || bilinear_shade_valid) && output_ready;
    wire filter_accept = sample_state == WAIT_UV || (sample_state == SHADE && output_ready) ||
                         (sample_state == ROW_SUM && row_ready) || handoff_quad;
    wire take_full = (full_owned ? project_done : (divider_state == COORDINATES && !need_full)) && filter_accept && !mip_pending && !geom_wait;
    wire bilinear_can_step = (!mip_pending || !bilinear_valid[1]) &&
                             (!need_fast || fast_done) && !early_wait && !(geom_wait && bilinear_valid[1]);
    // Do not consume a registered tail while retaining that same tail.
    wire take_bilinear = bilinear_stream && bilinear_valid[4] && filter_accept && !mip_pending &&
                         (!TOKEN_MIP || bilinear_can_step);
    wire take_uv = take_full || take_bilinear;
    wire early_quad_take = handoff_quad && take_uv;
    always_ff @(posedge clk) quad_tail <= !reset && early_quad_take;
    wire direct_texel = point_response || (sample_state == FETCH && texel_valid && !bilinear);
    wire filter_quad = vq ? footprint_hit || vq_quad || vq_second_half : quad_mode;
    wire quad_response = sample_state == FETCH && texel_valid && filter_quad;
    wire horizontal_pair = sample_state == FETCH && bilinear && texel_valid &&
                           (filter_quad || response_tap[0]);
    logic [5:0] fraction, inverse_fraction;
    logic [7:0] filtered_lane [4];
    // Each bilinear lane registers one sum of two products per filter stage.
    logic [13:0] filter_sum [4], vertical_sum [4];
    (* multstyle = "dsp" *) logic [17:0] shade_product [4];

    function automatic logic [9:0] wrap_coord(
        input logic signed [14:0] coordinate,
        input logic [9:0] mask,
        input logic [3:0] size_log,
        input logic clamp, flip
    );
        logic [9:0] wrapped;
        wrapped = coordinate[9:0] & mask;
        if (clamp && coordinate < 0)
            return 0;
        if (clamp && ($unsigned(coordinate) >> size_log) != 0)
            return mask;
        return flip && coordinate[size_log] ? wrapped ^ mask : wrapped;
    endfunction

    function automatic logic [23:0] direct_address(input logic [19:0] idx);
        logic [19:0] offset;
        offset = !indexed_texture ? idx : texture_format == 1 ? idx >> 2 : idx >> 1;
        // The smallest level occupies the last texel of the first
        // four-texel group, including the subword palette selector.
        return {direct_word_base + {2'b0,offset},single_texel ? 2'b11 : idx[1:0]};
    endfunction

    function automatic logic [19:0] twiddled_index(input logic [9:0] x, y);
        logic [19:0] interleaved;
        logic [9:0] major;
        for (int i = 0; i < 10; ++i)
            interleaved[2*i+:2] = {x[i] & minor_mask[i], y[i] & minor_mask[i]};
        major = width_log > height_log ? x : y;
        // The low bits are already interleaved. Place the upper
        // bits of the longer axis immediately above those pairs.
        return interleaved | ({10'd0, major & ~minor_mask} << minor_log);
    endfunction

    // A linear row spans at least eight texels. Zero selects the natural
    // width. Only address generation uses the pitch, after UV wrapping.
    wire [7:0] pitch_eights = |palette_bank[4:0] ? {1'b0, palette_bank[4:0], 2'b0}
                                               : 8'd1 << material[57:55];
    function automatic logic [19:0] texture_index(input logic [9:0] x, y);
        (* multstyle = "dsp" *) logic [16:0] row;
        row = y * pitch_eights;
        return linear_texture ? {row + {10'd0, x[9:3]}, x[2:0]} : twiddled_index(x, y);
    endfunction

    function automatic logic [19:0] sample_coord(input logic signed [17:0] uv, input logic [3:0] size_log, input logic half_axis);
        return 20'((29'(uv) <<< (size_log + 4'(half_axis))) >>> 9) - (bilinear && half_offset ? 20'd16 : 20'd0);
    endfunction

    function automatic logic [2:0] leading_empty(input logic [7:0] bits);
        casez (bits)
            8'b1???????: return 0;
            8'b01??????: return 1;
            8'b001?????: return 2;
            8'b0001????: return 3;
            8'b00001???: return 4;
            8'b000001??: return 5;
            8'b0000001?: return 6;
            default: return 7;
        endcase
    endfunction

    // Decide the high quotient bit first, then the low bit. Keep the
    // full intermediate remainder until both decisions are made.
    function automatic division_t divide_two_bits(
        input division_t partial,
        input logic [25:0] den
    );
        logic [28:0] trial_high, trial_low;
        logic [27:0] shifted, high_rest, remainder;
        logic unused_high;
        shifted = partial[43:16];
        trial_high = {1'b0,shifted} - {2'b0,den,1'b0};
        high_rest = trial_high[28] ? shifted : trial_high[27:0];
        trial_low = {1'b0,high_rest} - {3'b0,den};
        remainder = trial_low[28] ? high_rest : trial_low[27:0];
        unused_high = &{1'b0,remainder[27:26]};
        return {remainder[25:0],partial[15:0],!trial_high[28],!trial_low[28]};
    endfunction

    function automatic division_t initial_dividend(input uv_sum_t n);
        return n[44] ? -division_t'(n) : division_t'(n);
    endfunction

    assign {bilinear, flip_u, flip_v, clamp_u, clamp_v} = material[62:58];
    assign width_log = (4'd3 + {1'b0, material[57:55]}) - (mipmapped ? mip_drop : 4'd0);
    assign height_log = mipmapped ? width_log : 4'd3 + {1'b0, material[54:52]};
    assign minor_log = width_log < height_log ? width_log : height_log;
    assign width_mask = (10'b1 << width_log) - 1'b1;
    assign height_mask = (10'b1 << height_log) - 1'b1;
    assign minor_mask = (10'b1 << minor_log) - 1'b1;
    logic [63:0] interpolated_color;
    logic [31:0] sample_offset;
    // Use the normalized reciprocal-depth weights from the UV pipeline.
    // During the last eight divider cycles, accumulate one ARGB bit per lane.
    for (genvar c = 0; c < 8; ++c) begin : gouraud_channel
        logic [25:0] remainder;
        logic [27:0] sum;
        logic [25:0] contribution;
        logic [2:0] selected;
        logic [28:0] trial1, trial2;
        wire unused_high = &{1'b0,trial1[27:26],trial2[27:26]};
        logic [7:0] quotient;
        logic [2:0][7:0] vertex_channel;
        for (genvar vertex = 0; vertex < 3; ++vertex) begin : input_channel
            if (c < 4) begin : base_color
                assign vertex_channel[vertex] = vertex_colors[vertex][8*c+:8];
            end else begin : offset_color
                assign vertex_channel[vertex] = vertex_offsets[vertex][8*(c-4)+:8];
            end
        end
        // All seven channels use the same seven nonzero combinations.
        // Select the a priori weight once and add it to this lane's remainder.
        for (genvar n = 0; n < 3; n++) begin : color_bit
            assign selected[n] = vertex_channel[n][divide_digit[2:0]];
        end
        // Each channel chooses among the same eight precomputed sums.
        // A balanced bit mux avoids seven wide one-hot decodes per lane.
        assign contribution = selected[2] ?
            (selected[1] ? (selected[0] ? divisor : 26'(color_pair_weights[2])) :
                           (selected[0] ? 26'(color_pair_weights[1]) : 26'(color_weights[2]))) :
            (selected[1] ? (selected[0] ? 26'(color_pair_weights[0]) : 26'(color_weights[1])) :
                           (selected[0] ? 26'(color_weights[0]) : 26'd0));
        assign sum = {1'b0,remainder,1'b0} + {2'b0,contribution};
        assign trial1 = {1'b0,sum} - {3'b0,divisor};
        assign trial2 = {1'b0,sum} - {2'b0,divisor,1'b0};
        always_ff @(posedge clk) begin
            if (full_load) begin
                remainder <= 0;
                // On a common leading bit, each lane's remainder stays zero.
                quotient <= {7'b0, load_prefix == 2 && interpolate_shade && vertex_channel[0][7]};
            end else if (full_dividing && interpolate_shade && divide_digit < 8) begin
                if (!trial2[28]) begin
                    remainder <= trial2[25:0];
                    quotient <= (quotient << 1) + 8'd2;
                end else if (!trial1[28]) begin
                    remainder <= trial1[25:0];
                    quotient <= (quotient << 1) + 8'd1;
                end else begin
                    remainder <= sum[25:0];
                    quotient <= quotient << 1;
                end
            end
        end
        assign interpolated_color[8*c+:8] = quotient;
    end
    // Per-fragment setup advances as a unit under downstream pressure, with
    // separate registers for the coarse/fine normalization and DSP products.
    logic [6:0] setup_valid;
    logic setup_advance;
    logic [2:0][58:0] weighted, coarse_input;
    logic [58:0] combined_weights, combined_coarse;
    logic [63:0] grouped_weights, grouped_coarse;
    logic [7:0] occupied_groups;
    logic [2:0] group_shift, bit_shift;
    logic [2:0][30:0] coarse_weight;
    logic [2:0][23:0] normalized_weights, product_weights, pair_weights, sum_weights;
    (* multstyle = "dsp" *) logic signed [42:0] u_product [3], v_product [3];
    uv_sum_t u_pair, v_pair, u_tail, v_tail, u_sum, v_sum;
    logic [25:0] weight_pair, denominator;
    wire full_release = full_fire || (take_full && !full_owned);
    wire full_ready = divider_state == DIVIDER_IDLE || full_release;
    wire start_full = setup_valid[6] && use_full && full_ready;
    assign setup_advance = !setup_valid[6] || (use_full ? full_ready : stream_accept);
    assign fragment_ready = setup_advance && !reset && (!qtrack || !qfull || qpop);
    assign color_valid = !reset && (point_mode ? point_buffered != 0 : output_pending);
    // The point stream has constant vertex attributes. In the full
    // path carry the offset alpha with the very same output handshake.
    logic [7:0] filtered_fog_alpha;
    always_ff @(posedge clk) if (output_push)
        filtered_fog_alpha <= bilinear ? shade_offset[31:24] : sample_offset[31:24];
    assign fog_alpha = point_mode ? vertex_offsets[0][31:24] : filtered_fog_alpha;
    assign color = point_mode ? point_colors[point_read_slot] : filtered_color;
    always_ff @(posedge clk) begin
        if (reset) output_pending <= 0;
        else if (output_push || color_ready) output_pending <= output_push;
    end

    assign combined_weights = weighted[0] | weighted[1] | weighted[2];
    assign combined_coarse = coarse_input[0] | coarse_input[1] | coarse_input[2];
    assign grouped_weights = {combined_weights, 5'b0};
    assign grouped_coarse = {combined_coarse, 5'b0};
    for (genvar group = 0; group < 8; ++group) begin : weight_groups
        assign occupied_groups[group] = |grouped_weights[8*group+:8];
    end
    for (genvar i = 0; i < 3; ++i) begin : perspective
        always_ff @(posedge clk) if (setup_advance) begin
            weighted[i] <= weights[i] * depth[i];
            coarse_weight[i] <= 31'((coarse_input[i] << {group_shift, 3'b0}) >> 28);
            normalized_weights[i] <= 24'((coarse_weight[i] << bit_shift) >> 7);
            u_product[i] <= $signed({1'b0, normalized_weights[i]}) * $signed(u[i]);
            v_product[i] <= $signed({1'b0, normalized_weights[i]}) * $signed(v[i]);
        end
    end
    always_ff @(posedge clk) begin
        if (reset) setup_valid <= 0;
        else if (setup_advance) setup_valid <= {setup_valid[5:0], new_fragment};

        if (setup_advance) begin
            coarse_input <= weighted;
            group_shift <= leading_empty(occupied_groups);
            bit_shift <= leading_empty(grouped_coarse[{~group_shift, 3'b0}+:8]);
            product_weights <= normalized_weights;
            pair_weights <= product_weights;
            sum_weights <= pair_weights;
            u_pair <= uv_sum_t'(u_product[0]) + uv_sum_t'(u_product[1]);
            v_pair <= uv_sum_t'(v_product[0]) + uv_sum_t'(v_product[1]);
            u_tail <= uv_sum_t'(u_product[2]);
            v_tail <= uv_sum_t'(v_product[2]);
            weight_pair <= {2'b0, product_weights[0]} + {2'b0, product_weights[1]};
            u_sum <= u_pair + u_tail;
            v_sum <= v_pair + v_tail;
            denominator <= weight_pair + {2'b0, pair_weights[2]};
        end
    end

    // Varying Gouraud colors share the iterative divider's weights. The
    // constant-shade paths instead stream the same radix-four arithmetic.
    always_ff @(posedge clk) begin
        if (reset) begin
            full_load <= 0;
            load_prefix <= 0;
            divider_state <= DIVIDER_IDLE;
        end else begin
            full_load <= start_full;
            if (start_full) begin
                // Mark the divider busy at handoff. Its local datapath load
                // pulse must not directly gate the upstream raster handshake.
                divider_state <= DIVIDING;
                load_uv <= {v_sum, u_sum};
                load_divisor <= denominator;
                load_weights <= sum_weights;
                load_prefix <= denominator == 0 ? 2'd0 :
                    (&uv_skip_two) && (!interpolate_shade || common_top) ? 2'd2 :
                    (&uv_skip_one) ? 2'd1 : 2'd0;
            end else if (full_load) begin
                divisor <= load_divisor;
                color_weights <= load_weights;
                color_pair_weights[0] <= {1'b0,load_weights[0]} + {1'b0,load_weights[1]};
                color_pair_weights[1] <= {1'b0,load_weights[0]} + {1'b0,load_weights[2]};
                color_pair_weights[2] <= {1'b0,load_weights[1]} + {1'b0,load_weights[2]};
                divide_digit <= 4'd8 - {2'b0, load_prefix};
            end else if (full_dividing) begin
                divide_digit <= divide_digit - 1'b1;
                if (divide_digit == 0) divider_state <= COORDINATES;
            end else if (full_release) begin
                divider_state <= DIVIDER_IDLE;
            end
        end
    end
    for (genvar axis = 0; axis < 2; ++axis) begin : divide_uv
        division_t partial;
        logic negative;
        always_ff @(posedge clk) begin
            if (full_load) begin
                negative <= load_uv[axis][44];
                case (load_prefix)
                    2'd2: partial <= initial_dividend(uv_sum_t'(load_uv[axis])) << 4;
                    2'd1: partial <= initial_dividend(uv_sum_t'(load_uv[axis])) << 2;
                    default: partial <= initial_dividend(uv_sum_t'(load_uv[axis]));
                endcase
            end else if (full_dividing) begin
                partial <= divide_two_bits(partial, divisor);
            end
        end
        assign fixed_uv[axis] = divisor == 0 ? '0 : (negative ? -partial[17:0] : partial[17:0]);
    end

    // Only the reciprocal-profile derivation exposes an early quotient.
    wire reciprocal_valid = 1'b0;
    wire reciprocal_zero = 1'b0;
    wire [1:0][17:0] reciprocal_uv = '0;
    // Three two-cycle pairs and one tail digit leave four low Q14 bits.
    // The address and texture pipes can retire independently of the UV pairs.
    // A point texture is at most 1024 texels wide. Those bits matter only as a sticky bit
    // before signed rounding. Check whether the omitted quotient is nonzero
    // using the unread dividend and final remainder, not remainder alone.
    logic [4:0] point_valid;
    logic point_phase;
    wire point_tail_valid = point_valid[4] && !point_phase;
    logic [25:0] point_divisor [5];
    logic [1:0] point_negative [5];
    logic [1:0][43:0] point_partial [5];
    logic [1:0][13:0] point_integer;
    logic [2:0] point_coord_valid;
    logic point_integer_zero, point_wrapped_zero, point_index_zero;

    // Cache-ready depends on same-cycle VRAM snoops. Stop that path at an
    // address queue, so the perspective pipeline sees only registered space.
    assign point_request = point_request_count != 0 && point_in_flight < 4;
    assign point_issue = point_mode && point_request && cache_ready;
    // LOD is constant until this span's fragments have retired. Leave the
    // UV stages running until the first token would use the texture size.
    assign point_advance = (!point_address_valid || !point_request_count[1]) &&
                           (!mip_pending || !point_tail_valid);
    assign point_enqueue = point_mode && point_address_valid && point_advance;
    assign stream_advance = point_mode ? point_advance :
                            bilinear_stream && (!bilinear_valid[4] || take_bilinear) && bilinear_can_step;
    assign stream_accept = stream_advance && !point_phase;
    assign perspective_dividing = full_dividing || (stream_advance && ((|point_valid[3:0]) ||
                                  (bilinear_stream && (point_tail_valid || bilinear_valid[0]))));
    always_ff @(posedge clk) begin
        if (reset) begin
            point_valid <= 0;
            point_phase <= 0;
        end else if (stream_advance) begin
            point_phase <= !point_phase;
            if (!point_phase) point_valid <= {point_valid[3:0], setup_valid[6]};
        end
        if (reset || !bilinear_stream) bilinear_valid <= 0;
        else if (stream_advance) bilinear_valid <= {bilinear_valid[3:0], point_tail_valid};

        if (reset || !point_mode) begin
            point_coord_valid <= 0;
            point_address_valid <= 0;
        end else if (point_advance) begin
            point_coord_valid <= {point_coord_valid[1:0], point_tail_valid};
            point_address_valid <= point_coord_valid[2];
        end
    end
    always_ff @(posedge clk) if (stream_accept) begin
        point_divisor[0] <= denominator;
        point_partial[0] <= {initial_dividend(v_sum), initial_dividend(u_sum)};
        point_negative[0] <= {v_sum[44], u_sum[44]};
    end
    always_ff @(posedge clk) if (point_advance) begin
        point_integer_zero <= point_divisor[4] == 0;
        point_wrapped_zero <= point_integer_zero;
        point_index_zero <= point_wrapped_zero;
        point_address_zero <= point_index_zero;
        point_address <= direct_address(stream_index);
    end
    always_ff @(posedge clk) begin
        if (reset) begin
            point_request_count <= 0;
            point_request_write <= 0;
            point_request_read <= 0;
        end else begin
            if (point_enqueue) begin
                point_requests[point_request_write] <= point_address;
                point_request_zero[point_request_write] <= point_address_zero;
                point_request_write <= !point_request_write;
            end
            if (point_issue)
                point_request_read <= !point_request_read;
            case ({point_enqueue, point_issue})
                2'b10: point_request_count <= point_request_count + 1'b1;
                2'b01: point_request_count <= point_request_count - 1'b1;
                default: ;
            endcase
        end
    end
    for (genvar step = 1; step <= 3; ++step) begin : point_pair
        wire [25:0] pair_divisor = point_phase ? point_divisor[step] : point_divisor[step-1];
        always_ff @(posedge clk) if (stream_advance) begin
            if (!point_phase) begin
                point_divisor[step] <= point_divisor[step-1];
                point_negative[step] <= point_negative[step-1];
            end
            for (int axis = 0; axis < 2; ++axis)
                point_partial[step][axis] <= divide_two_bits(
                    point_phase ? point_partial[step][axis] : point_partial[step-1][axis], pair_divisor);
        end
    end
    always_ff @(posedge clk) if (stream_accept) begin
        point_divisor[4] <= point_divisor[3];
        point_negative[4] <= point_negative[3];
        for (int axis = 0; axis < 2; ++axis)
            point_partial[4][axis] <= divide_two_bits(point_partial[3][axis], point_divisor[3]);
    end

    // Bilinear needs the original signed Q14 result, including both digits
    // the point path omits. Keep the two extra digits in pipeline registers.
    logic [1:0] bilinear_negative [2];
    division_t bilinear_partial [2][2];
    always_ff @(posedge clk) if (stream_advance && bilinear_stream) begin
        bilinear_divisor[0] <= point_divisor[4];
        bilinear_divisor[1] <= bilinear_divisor[0];
        bilinear_negative[0] <= point_negative[4];
        bilinear_negative[1] <= bilinear_negative[0];
    end
    for (genvar axis = 0; axis < 2; ++axis) begin : bilinear_digit
        always_ff @(posedge clk) if (stream_advance && bilinear_stream) begin
            bilinear_partial[0][axis] <= divide_two_bits(point_partial[4][axis], point_divisor[4]);
            bilinear_partial[1][axis] <= divide_two_bits(bilinear_partial[0][axis], bilinear_divisor[0]);
        end
        wire [17:0] magnitude = 18'(bilinear_partial[1][axis]);
        assign bilinear_uv[axis] = bilinear_divisor[1] == 0 ? '0 :
                                   bilinear_negative[1][axis] ? -magnitude : magnitude;
    end
    for (genvar axis = 0; axis < 2; ++axis) begin : point_round
        wire [43:0] partial = point_partial[4][axis];
        wire tail_nonzero = {partial[43:18], partial[17:14]} >= {4'b0, point_divisor[4]};
        always_ff @(posedge clk) if (point_advance)
            point_integer[axis] <= point_divisor[4] == 0 ? '0 :
                point_negative[4][axis] ? -(partial[13:0] + 14'(tail_nonzero)) : partial[13:0];
    end
    wire signed [14:0] stream_x = point_mode ?
        15'($signed(point_integer[0])) >>> (4'd10-width_log) : $signed(bilinear_u[0][19:5]);
    wire signed [14:0] stream_y = point_mode ?
        15'($signed(point_integer[1])) >>> (4'd10-height_log) : $signed(bilinear_v[0][19:5]);
    always_ff @(posedge clk) if (stream_advance) begin
        stream_u <= wrap_coord(stream_x, prep_wrap_um, prep_wrap_w, clamp_u, flip_u);
        stream_v <= wrap_coord(stream_y, prep_wrap_vm, prep_wrap_h, clamp_v, flip_v);
        stream_index <= prep_index_local ? square_index(stream_u, stream_v) : texture_index(stream_u, stream_v);
    end

    // The cache returns in order with no response backpressure. Reserve a
    // slot before issuing each lookup and carry its zero-divisor flag to the
    // modulator. Credits cover both the two-cycle shade pipe and output RAM.
    assign point_response = point_mode && texel_valid;
    assign point_dequeue = point_mode && color_valid && color_ready;
    always_ff @(posedge clk) begin
        if (reset) begin
            point_in_flight <= 0;
            point_buffered <= 0;
            point_issue_slot <= 0;
            point_response_slot <= 0;
            point_write_slot <= 0;
            point_read_slot <= 0;
            point_product <= 0;
        end else begin
            point_product <= point_response;
            if (point_issue) begin
                point_zero[point_issue_slot] <= point_request_zero[point_request_read];
                point_issue_slot <= point_issue_slot + 1'b1;
            end
            if (point_response) point_response_slot <= point_response_slot + 1'b1;
            if (point_dequeue) point_read_slot <= point_read_slot + 1'b1;
            if (point_product) point_write_slot <= point_write_slot + 1'b1;
            case ({point_issue, point_dequeue})
                2'b10: point_in_flight <= point_in_flight + 1'b1;
                2'b01: point_in_flight <= point_in_flight - 1'b1;
                default: ;
            endcase
            case ({point_product, point_dequeue})
                2'b10: point_buffered <= point_buffered + 1'b1;
                2'b01: point_buffered <= point_buffered - 1'b1;
                default: ;
            endcase
        end
    end

    // Only the stream pushes a new tap into the bilinear pipeline.
    // The full divider uses the same scale units when that stream is off.
    wire [19:0] scaled_u = sample_coord(
        $signed(bilinear_stream ? bilinear_uv[0] : take_fixed_uv[0]),
        bilinear_stream ? prep_uv_w : head_w, uv_half[0]);
    wire [19:0] scaled_v = sample_coord(
        $signed(bilinear_stream ? bilinear_uv[1] : take_fixed_uv[1]),
        bilinear_stream ? (prep_uv_local ? prep_uv_w : height_log) : head_h, uv_half[1]);

    // Prepare the first tap in the perspective stream. The held payload
    // includes Q5 coordinates and all metadata for a same-line quad.
    always_ff @(posedge clk) if (stream_advance && bilinear_stream) begin
        bilinear_u[0] <= scaled_u;
        bilinear_v[0] <= scaled_v;
        for (int i = 1; i < 3; ++i) begin
            bilinear_u[i] <= bilinear_u[i-1];
            bilinear_v[i] <= bilinear_v[i-1];
        end
        bilinear_zero <= {bilinear_zero[1:0], bilinear_divisor[1] == 0};
        first_right <= wrap_coord($signed(bilinear_u[0][19:5]) + 15'sd1, prep_wrap_um, prep_wrap_w, clamp_u, flip_u);
        first_lower <= wrap_coord($signed(bilinear_v[0][19:5]) + 15'sd1, prep_wrap_vm, prep_wrap_h, clamp_v, flip_v);
        first_vq_column <= stream_u[9:1] == first_right[9:1];
        first_vq_row <= stream_v[9:1] == first_lower[9:1];
        first_quad <= !packed_texture && !linear_texture && direct_word_base[3:0] == 0 &&
                      stream_u[9:2] == first_right[9:2] && stream_v[9:2] == first_lower[9:2];
        first_offsets[1] <= {first_right[1], stream_v[1], first_right[0], stream_v[0]};
        first_offsets[2] <= {stream_u[1], first_lower[1], stream_u[0], first_lower[0]};
        first_offsets[3] <= {first_right[1], first_lower[1], first_right[0], first_lower[0]};
    end
    wire filter_zero = bilinear_stream ? bilinear_zero[2] : take_full_zero;
    assign tex_u = bilinear_stream ? bilinear_u[2] : scaled_u;
    assign tex_v = bilinear_stream ? bilinear_v[2] : scaled_v;
    // Direct requests advance only with VQ off. Select the active tap
    // before wrapping so both paths can use the same coordinate pair.
    wire [1:0] address_tap;
    wire [1:0] fetch_tap = vq ? address_tap : request_count[1:0];
    wire use_fetch_size = vq;
    wire [9:0] next_u = wrap_coord(sample_u + 15'(fetch_tap[0]),
        use_fetch_size ? fetch_um : width_mask, use_fetch_size ? fetch_w : width_log, clamp_u, flip_u);
    wire [9:0] next_v = wrap_coord(sample_v + 15'(fetch_tap[1]),
        use_fetch_size ? fetch_vm : height_mask, use_fetch_size ? fetch_h : height_log, clamp_v, flip_v);
    wire [9:0] right_u = wrap_coord(sample_u + 15'sd1, fetch_um, fetch_w, clamp_u, flip_u);
    wire [9:0] lower_v = wrap_coord(sample_v + 15'sd1, fetch_vm, fetch_h, clamp_v, flip_v);
    wire [2:0] tap_count = bilinear && !quad_mode ? 3'd4 : 3'd1;
    assign advance_address = !vq && sample_state == FETCH && (!address_valid[2] || cache_ready);

    // Each level follows all smaller levels. Direct textures use four
    // halfwords per equivalent VQ block, apart from the padded 1x1 level.
    function automatic logic [16:0] mip_blocks(input logic [3:0] log_size);
        case (log_size)
            0: return 17'h00000;
            1: return 17'h00001;
            2: return 17'h00002;
            3: return 17'h00006;
            4: return 17'h00016;
            5: return 17'h00056;
            6: return 17'h00156;
            7: return 17'h00556;
            8: return 17'h01556;
            9: return 17'h05556;
            default: return 17'h15556;
        endcase
    endfunction
    wire [16:0] mip_offset = mipmapped ? mip_blocks(width_log) : 17'd0;
    wire single_texel = width_log == 0;
    wire [18:0] mip_texels = single_texel ? 19'd3 : {mip_offset,2'b0};
    wire [18:0] direct_mip_offset = !indexed_texture ? mip_texels :
                                     texture_format == 1 ? mip_texels >> 2 : mip_texels >> 1;
    always_ff @(posedge clk) begin
        direct_word_base <= {material[19:0],2'b0} + {3'b0,direct_mip_offset};
        vq_index_base <= {material[19:0],3'b0} + 23'd2048 + {6'b0,mip_offset};
    end

    // One byte indexes a 2x2 codebook entry. Both reads use the same
    // coherent cache. Only the codebook response advances the filter tap.
    // A nonterminal tap returning this edge already determines the next
    // tap. Run the same wrapped address and synchronous decode immediately.
    // The address selector is independent of the current RAM response.
    wire [1:0] following_tap = vq_pair && response_tap == 0 ?
        (vq_pair_x ? 2'd1 : 2'd2) : response_tap + 1'b1;
    assign address_tap = vq_state == VQ_ADDRESS ? response_tap : following_tap;

    // A codebook fill can replace the next decode slot on the same edge.
    // Keep the original bubble for read-during-write of that one RAM slot.
    wire fold_vq_address = vq && bilinear && sample_state == FETCH && texel_valid &&
        !filter_quad && !(&response_tap) &&
        !(decoded_vq_fill && decoded_slot(vq_next_index_byte) == decoded_write_slot);
    wire same_vq_column = next_u[9:1] == right_u[9:1];
    wire same_vq_row = next_v[9:1] == lower_v[9:1];
    wire [19:0] vq_index = fetch_token_local ? square_index(next_u,next_v) : twiddled_index(next_u, next_v);
    wire [22:0] vq_next_index_byte = following_vq_base + {5'b0,vq_index[19:2]};
    // The slot supplies the low address bits. Include the texture's
    // codebook base in the tag because aliasing textures can use the same
    // index byte but interpret it with different codebooks.
    localparam int VQ_DECODED_BITS = 6;
    typedef struct packed {
        logic [22:VQ_DECODED_BITS] index_tag;
        logic [19:0] codebook_base;
        logic [3:0][15:0] block;
    } decoded_vq_t;
    (* ramstyle = "M20K, no_rw_check" *) decoded_vq_t decoded_vq[1<<VQ_DECODED_BITS];
    decoded_vq_t decoded_vq_q;
    logic [(1<<VQ_DECODED_BITS)-1:0] decoded_vq_valid;
    logic decoded_read_valid, decoded_fill_allowed;
    // The first stream index and its wrapped filter footprint are already
    // registered when the filter accepts a constant-color bilinear sample.
    wire early_vq = take_bilinear && vq;
    wire [22:0] early_vq_byte = head_vq_base + {5'b0, stream_index[19:2]};
    wire decoded_vq_read = early_vq || fold_vq_address || (vq && sample_state == FETCH && vq_state == VQ_ADDRESS);
    // Given the stored high tag, this fold permutes the six low bits.
    function automatic logic [VQ_DECODED_BITS-1:0] decoded_slot(input logic [22:0] byte_addr);
        return VQ_DECODED_BITS'(byte_addr ^ (byte_addr >> 5));
    endfunction
    wire [VQ_DECODED_BITS-1:0] decoded_read_slot = early_vq ? decoded_slot(early_vq_byte) :
                                                               decoded_slot(vq_next_index_byte);
    wire [VQ_DECODED_BITS-1:0] decoded_write_slot = decoded_slot(vq_index_byte);
    wire decoded_vq_hit = vq && sample_state == FETCH && vq_state == VQ_INDEX &&
                          decoded_read_valid && !invalidate_all && !write_valid &&
                          decoded_vq_q.index_tag == vq_index_byte[22:VQ_DECODED_BITS] &&
                          decoded_vq_q.codebook_base == material[19:0];

    logic vq_memo_valid;
    logic [22:1] vq_memo_address;
    logic [15:0] vq_memo_data;
    wire vq_memo_hit = vq_memo_valid && !invalidate_all && !write_valid &&
                       vq_memo_address == vq_index_byte[22:1];
    // Neighboring blocks often use the same index halfword. Keep both bytes
    // in one register and drop them on any VRAM write or cache invalidation.
    always_ff @(posedge clk) begin
        if (reset || invalidate_all || write_valid) vq_memo_valid <= 0;
        else if (vq && sample_state == FETCH && vq_state == VQ_INDEX_WAIT && cache_texel_valid) begin
            vq_memo_valid <= 1;
            vq_memo_address <= vq_index_byte[22:1];
            vq_memo_data <= cache_texel;
        end
    end
    wire [21:0] vq_address = vq_state == VQ_INDEX ? vq_index_byte[22:1] :
                            {vq_book_address, 2'b00};

    // A footprint crossing a 2x2 boundary can alternate between two
    // codebook entries. Cache the complete aligned blocks locally so a
    // later tap or fragment need not issue another texture-cache lookup.
    logic [1:0] vq_block_valid;
    logic [1:0][21:2] vq_block_tag;
    logic [1:0][3:0][15:0] vq_block_data;
    logic vq_block_recent;
    wire [1:0] vq_block_hit;
    for (genvar way = 0; way < 2; ++way) begin : vq_block_ways
        assign vq_block_hit[way] = vq_block_valid[way] && vq_book_address == vq_block_tag[way];
    end
    wire vq_block_reuse = vq && sample_state == FETCH && vq_state == VQ_TEXEL &&
                            (|vq_block_hit) && !write_valid && !invalidate_all;
    wire vq_block_fill = vq && sample_state == FETCH && vq_state == VQ_TEXEL_WAIT && cache_texel_valid;
    wire vq_block_way = vq_block_hit[1];
    wire vq_block_replace = vq_block_valid[0] && (!vq_block_valid[1] || !vq_block_recent);
    wire vq_request = sample_state == FETCH && !footprint_hit && ((vq_state == VQ_INDEX && !vq_memo_hit && !decoded_vq_hit) ||
                                                (vq_state == VQ_TEXEL && !vq_block_reuse));

    // Each aligned codebook entry occupies four consecutive halfwords
    // of one cache line. Request all four in storage order, even for
    // point samples. Hits and refills now share one set of tap selectors.
    wire [3:0][15:0] vq_block_return = {cache_adjacent, cache_texel};
    wire [3:1][3:0] vq_quad_offsets;
    // Each phase has one possible data source. Select it in parallel
    // with the tag comparisons. A miss cannot advance the filter or
    // write the decoded cache.
    wire [3:0][15:0] vq_book_block = vq_state == VQ_TEXEL ? vq_block_data[vq_block_way] : vq_block_return;
    wire [3:0][15:0] vq_sample_block = vq_state == VQ_INDEX ? decoded_vq_q.block : vq_book_block;
    wire local_vq = decoded_vq_hit || vq_block_reuse;
    wire decoded_vq_fill = decoded_fill_allowed && (vq_block_fill || vq_block_reuse);
    always_ff @(posedge clk) begin
        if (decoded_vq_read) begin
            decoded_vq_q <= decoded_vq[decoded_read_slot];
            decoded_read_valid <= decoded_vq_valid[decoded_read_slot] && !invalidate_all && !write_valid;
        end
        // A write between index and codebook responses must not create
        // a persistent cache entry from an older transaction.
        if (reset || invalidate_all || write_valid) begin
            decoded_vq_valid <= 0;
            decoded_fill_allowed <= 0;
        end else begin
            if (decoded_vq_read) decoded_fill_allowed <= 1;
            if (decoded_vq_fill) begin
                decoded_vq[decoded_write_slot] <= {vq_index_byte[22:VQ_DECODED_BITS], material[19:0], vq_book_block};
                decoded_vq_valid[decoded_write_slot] <= 1;
            end
        end
    end
    for (genvar lane = 1; lane <= 3; ++lane) begin : vq_neighbor
        assign vq_quad_offsets[lane] = {vq_book_address[3:2], 2'(lane)};
        assign adjacent_texels[lane] = vq ? vq_sample_block[vq_quad_lanes[lane]] : cache_adjacent[lane];
    end
    assign texel = vq ? vq_sample_block[vq_lane] : cache_texel;

    always_ff @(posedge clk) begin
        if (reset || invalidate_all || write_valid) vq_block_valid <= 0;
        else if (vq_block_fill) begin
            vq_block_valid[vq_block_replace] <= 1;
            vq_block_tag[vq_block_replace] <= vq_book_address;
            vq_block_data[vq_block_replace] <= vq_block_return;
            vq_block_recent <= vq_block_replace;
        end else if (vq_block_reuse)
            vq_block_recent <= vq_block_way;
    end
    always_ff @(posedge clk) begin
        if (!reset && early_vq) begin
            vq_index_byte <= early_vq_byte;
            vq_lane <= head_w==0 ? 2'b11 : stream_index[1:0];
            vq_quad <= !linear_texture && first_vq_column && first_vq_row;
            vq_pair <= !linear_texture && (first_vq_column != first_vq_row);
            vq_pair_x <= !first_vq_column;
            for (int i = 1; i <= 3; i++)
                vq_quad_lanes[i] <= head_w==0 ? 2'b11 : first_offsets[i][1:0];
            vq_state <= VQ_INDEX;
        end else if (reset || !vq || sample_state != FETCH || footprint_hit) begin
            vq_state <= VQ_ADDRESS;
            vq_quad <= 0;
            vq_pair <= 0;
        end else if (fold_vq_address) begin
            vq_index_byte <= vq_next_index_byte;
            vq_lane <= fetch_w==0 ? 2'b11 : vq_index[1:0];
            vq_quad <= 0;
            // Grouped second halves still use the wrapped neighbor lanes.
            vq_quad_lanes[1] <= fetch_w==0 ? 2'b11 : {right_u[0], next_v[0]};
            vq_quad_lanes[2] <= fetch_w==0 ? 2'b11 : {next_u[0], lower_v[0]};
            vq_quad_lanes[3] <= fetch_w==0 ? 2'b11 : {right_u[0], lower_v[0]};
            vq_state <= VQ_INDEX;
        end else case (vq_state)
            VQ_ADDRESS: begin
                vq_index_byte <= vq_next_index_byte;
                // The 1x1 VQ mip data occupies the bottom-right texel of
                // its codebook entry. Every filter tap must use that lane.
                vq_lane <= fetch_w==0 ? 2'b11 : vq_index[1:0];
                // Twiddled VQ shares one index across a 2x2 block. Its
                // four codebook lanes are aligned within one cache line.
                // Use wrapped coordinates so clamp, flip and edge behavior
                // stays identical to the separate-tap path.
                vq_quad <= bilinear && !linear_texture && response_tap == 0 && same_vq_column && same_vq_row;
                if (response_tap == 0) begin
                    vq_pair <= bilinear && !linear_texture && (same_vq_column != same_vq_row);
                    vq_pair_x <= !same_vq_column;
                end
                vq_quad_lanes[1] <= fetch_w==0 ? 2'b11 : {right_u[0], next_v[0]};
                vq_quad_lanes[2] <= fetch_w==0 ? 2'b11 : {next_u[0], lower_v[0]};
                vq_quad_lanes[3] <= fetch_w==0 ? 2'b11 : {right_u[0], lower_v[0]};
                vq_state <= VQ_INDEX;
            end
            VQ_INDEX: if (decoded_vq_hit) vq_state <= VQ_ADDRESS;
                      else if (vq_memo_hit) begin
                vq_book_address <= material[19:0] + 20'(vq_index_byte[0] ? vq_memo_data[15:8] : vq_memo_data[7:0]);
                vq_state <= VQ_TEXEL;
            end else if (cache_ready) vq_state <= VQ_INDEX_WAIT;
            VQ_INDEX_WAIT: if (cache_texel_valid) begin
                vq_book_address <= material[19:0] + 20'(vq_index_byte[0] ? cache_texel[15:8] : cache_texel[7:0]);
                vq_state <= VQ_TEXEL;
            end
            VQ_TEXEL: if (vq_block_reuse) vq_state <= VQ_ADDRESS;
                      else if (cache_ready) vq_state <= VQ_TEXEL_WAIT;
            VQ_TEXEL_WAIT: if (cache_texel_valid) vq_state <= VQ_ADDRESS;
            default: vq_state <= VQ_ADDRESS;
        endcase
    end

    wire [23:0] direct_request = point_mode ? point_requests[point_request_read] : word_address;
    wire cache_request = vq ? vq_request : point_mode ? point_request : address_valid[2] && sample_state == FETCH;
    // The cache can take its next request on the same edge that registers
    // the previous response. Hold the lane across misses and backpressure.
    logic [1:0] active_lane, response_lane;
    always_ff @(posedge clk) begin
        if (cache_request && cache_ready) active_lane <= direct_request[1:0];
    end
    assign response_lane = active_lane;
    // YUV shares U/V across a horizontal pair. The partner lies in this
    // same cache line at x XOR 1, bit 1 of a twiddled texel index.
    wire [3:0] partner = direct_request[5:2] ^ (linear_texture ? 4'd1 : 4'd2);
    logic unused_second_valid, unused_probe_grant, unused_probe_hit;
    logic [28:0] unused_second_address;
    logic [3:0][7:0] unused_stream_chroma;
    fes_holly_texture_cache cache (
        .texture_offer(1'b0), .offer_tag('0),
        .dual_enable(1'b0), .second_ready(1'b0),
        .second_valid(unused_second_valid), .second_address(unused_second_address),
        .probe_enable(1'b0), .probe_grant(unused_probe_grant), .probe_hit(unused_probe_hit),
        .stream_offsets('0), .stream_chroma(unused_stream_chroma),
        .clk, .reset, .invalidate_all, .write_valid, .write_word, .write_span,
        .request_valid(cache_request), .request_ready(cache_ready),
        .request_address(vq ? vq_address : direct_request[23:2]),
        .request_quad(vq ? vq_state == VQ_TEXEL : yuv || (!point_mode && quad_mode)),
        .request_adjacent(vq ? vq_quad_offsets : yuv ? {8'd0,partner} : quad_offsets),
        .response_valid(cache_texel_valid), .response_data(cache_texel), .response_adjacent(cache_adjacent),
        .read_valid, .read_ready, .read_address, .read_data
    );

    // Expand to ARGB8888 before filtering so alpha follows the same taps as RGB.
    function automatic logic [31:0] expand_texel(input logic [15:0] pixel, input logic [1:0] format);
        case (format)
            0: return {{8{pixel[15]}}, pixel[14:10], pixel[14:12],
                       pixel[9:5], pixel[9:7], pixel[4:0], pixel[4:2]};
            1: return {8'hff, pixel[15:11], pixel[15:13],
                       pixel[10:5], pixel[10:9], pixel[4:0], pixel[4:2]};
            default: return {pixel[15:12], pixel[15:12], pixel[11:8], pixel[11:8],
                             pixel[7:4], pixel[7:4], pixel[3:0], pixel[3:0]};
        endcase
    endfunction
    // One synchronous palette port services point samples and each of the
    // four filter taps. The bank takes six bits for PAL4 and two for PAL8.
    wire [9:0] palette_index = texture_format == 1 ?
        {palette_bank, cache_texel[{response_lane,2'b00}+:4]} :
        {palette_bank[5:4], response_lane[0] ? cache_texel[15:8] : cache_texel[7:0]};
    logic [31:0] palette_color;
    // Infer a single word with four byte enables. Palette colours persist
    // while VQ requests refill the texture cache.
    (* ramstyle = "M20K, no_rw_check" *) logic [3:0][7:0] palette [1024];
    always_ff @(posedge clk) begin
        for (int lane = 0; lane < 4; ++lane)
            if (palette_wstrb[lane])
                palette[palette_word][lane] <= palette_data[lane*8+:8];
        palette_color <= palette[palette_index];
    end

    // A signed chroma component is in [-128,127]. Share the factor
    // of eleven, retaining the exact arithmetic shifts before saturation.
    // The three deltas are in [-220,218] and luma adds at most 255.
    wire odd_x = linear_texture ? response_lane[0] : response_lane[1];
    wire [7:0] u_byte = odd_x ? cache_adjacent[1][7:0] : cache_texel[7:0];
    wire [7:0] v_byte = odd_x ? cache_texel[7:0] : cache_adjacent[1][7:0];
    wire signed [7:0] chroma_u = {~u_byte[7], u_byte[6:0]};
    wire signed [7:0] chroma_v = {~v_byte[7], v_byte[6:0]};
    wire signed [11:0] u11 = chroma_u * 12'sd11;
    wire signed [11:0] v11 = chroma_v * 12'sd11;
    logic signed [8:0] red_delta, green_delta, blue_delta;
    logic signed [9:0] luma;
    function automatic logic [7:0] saturate(input logic signed [9:0] channel);
        return channel[9] ? 8'd0 : channel[8] ? 8'd255 : channel[7:0];
    endfunction
    logic converted_valid;
    always_ff @(posedge clk) begin
        converted_valid <= !reset && packed_texture && cache_texel_valid;
        luma <= {2'd0, cache_texel[15:8]};
        red_delta <= 9'(v11 >>> 3);
        green_delta <= 9'((14'(u11) + (14'(v11) <<< 1)) >>> 5);
        blue_delta <= 9'((15'(u11) * 15'sd10) >>> 6);
    end
    wire [31:0] yuv_color = {8'hff, saturate(luma + 10'(red_delta)),
                             saturate(luma - 10'(green_delta)), saturate(luma + 10'(blue_delta))};
    assign texel_valid = vq ? footprint_hit || local_vq || vq_block_fill :
                         packed_texture ? converted_valid : cache_texel_valid;
    assign expanded_texel = indexed_texture ?
        (palette_format == 3 ? palette_color : expand_texel(palette_color[15:0], palette_format)) :
        yuv ? yuv_color : expand_texel(texel, texture_format);

    // A gathered quad feeds its first row on arrival, then its captured
    // second row. Release the fetch slot when both rows enter the vertical
    // stage, so filtering and shading can finish during the next lookup.
    // Crossing one VQ block boundary supplies two taps from each response.
    // Reassemble the same four lanes before horizontal interpolation.
    wire [15:0] pair_other = vq_pair_x ? adjacent_texels[2] : adjacent_texels[1];
    wire [3:0][15:0] gathered;
    assign gathered[0] = vq_second_half ? vq_pair_tl : texel;
    assign gathered[1] = vq_second_half ? (vq_pair_x ? texel : vq_pair_other) : adjacent_texels[1];
    assign gathered[2] = vq_second_half ? (vq_pair_x ? vq_pair_other : texel) : adjacent_texels[2];
    assign gathered[3] = vq_second_half ? pair_other : adjacent_texels[3];
    wire [15:0] quad_tl, quad_tr, quad_bl, quad_br;
    assign {quad_br, quad_bl, quad_tr, quad_tl} = footprint_hit ? footprint_data : gathered;

    // Fractions, color format and shading belong to the new fragment. Only
    // the address mapping and unwrapped integer origin identify the raw four taps.
    wire [33:0] footprint_config = {material[19:0], material[61:58], head_w, head_h,
                                    linear_texture, mipmapped};
    logic [33:0] previous_config;
    wire footprint_match = footprint_valid && footprint_config == previous_config &&
                           tex_u[19:5] == sample_u && tex_v[19:5] == sample_v;
    wire footprint_response = vq && bilinear && sample_state == FETCH && texel_valid && !footprint_hit;
    always_ff @(posedge clk) begin
        if (take_uv) previous_config <= footprint_config;
        if (reset || write_valid || invalidate_all) begin
            footprint_pending <= 0;
            footprint_valid <= 0;
            footprint_fill <= 0;
        end else if (take_uv) begin
            footprint_pending <= vq && bilinear && footprint_match;
            footprint_valid <= vq && bilinear && footprint_match;
            footprint_fill <= vq && bilinear;
        end else begin
            footprint_pending <= 0;
            if (footprint_response && footprint_fill && (filter_quad || (&response_tap)))
                footprint_valid <= 1;
        end
        if (footprint_response && filter_quad)
            footprint_data <= gathered;
        else if (footprint_response && !vq_first_half)
            footprint_data[response_tap] <= texel;
    end
    assign filter_a = sample_state == QUAD_ROW1 ? quad_row1[0] :
                      filter_quad ? expand_texel(quad_tl, texture_format) : left_texel;
    assign filter_b = sample_state == QUAD_ROW1 ? quad_row1[1] :
                      filter_quad ? expand_texel(quad_tr, texture_format) : expanded_texel;
    assign inverse_fraction = 6'd32 - fraction;
    assign fraction = {1'b0, fraction_u};
    always_ff @(posedge clk) begin
        if (reset) begin
            row_valid <= 0;
            vertical_valid <= 0;
            blend_valid <= 0;
            bilinear_shade_valid <= 0;
            metadata_write <= 0;
            metadata_read <= 0;
        end else begin
            if (row_ready) row_valid <= launch_vertical;
            if (vertical_ready) vertical_valid <= row_valid;
            if (blend_ready) blend_valid <= vertical_valid;
            if (shade_ready) bilinear_shade_valid <= blend_valid;
            if (launch_vertical) metadata_write <= metadata_write + 1'b1;
            if (advance_blend) metadata_read <= metadata_read + 1'b1;
        end
        // A ready row stage is empty by the next edge when a quad
        // launches its last horizontal multiply. Install that fraction and
        // metadata early, but mark the row valid only when both sums arrive.
        if (early_quad_take || (launch_vertical && !quad_tail)) begin
            vertical_fraction <= {1'b0, fraction_v};
            vertical_inverse <= 6'd32 - {1'b0, fraction_v};
        end
        if (launch_vertical) begin
            vertical_row0 <= row0;
            for (int i = 0; i < 4; ++i) vertical_row1[8*i+:8] <= filtered_lane[i];
        end
        if (advance_shade) shade_offset <= blend_offset;
    end

    // At most the row and multiply stages have unread shade metadata.
    // Buffer the values rather than copying them through those stages.
    always_ff @(posedge clk) begin
        if (early_quad_take || (launch_vertical && !quad_tail)) filter_metadata[metadata_write] <= {face, sample_offset};
        if (advance_blend) {blend_face, blend_offset} <= filter_metadata[metadata_read];
    end
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset)
        quad_tail |-> row_ready && !row_valid && sample_state == FETCH);
    assert property (@(posedge clk) disable iff (reset)
        early_quad_take && advance_blend |-> metadata_read != metadata_write);
    // Verify that the metadata reads and writes have the same ordering
    // and occupancy as the two filter stages they bypass.
    assert property (@(posedge clk) disable iff (reset)
        metadata_write - metadata_read == 2'(row_valid) + 2'(vertical_valid));
`endif

    logic [31:0] blended_texel;
    wire [31:0] sampled = direct_texel ? expanded_texel : blended_texel;
    wire decal_alpha = shade_instruction == 2;
    wire [8:0] texture_alpha = ignore_texture_alpha || &sampled[31:24] ?
                               9'd256 : {1'b0, sampled[31:24]};
    // Both decal modes use the same weights across all three RGB lanes.
    // Only DECAL_ALPHA needs an additive vertex term.
    wire [8:0] decal_texture_weight = decal_alpha ? texture_alpha : 9'd256;
    wire [8:0] decal_vertex_weight = 9'd256 - decal_texture_weight;
    for (genvar i = 0; i < 4; ++i) begin : channels
        // Quartus honours multstyle only on a net that a multiplier drives.
        // The registered sum of each pair then fits one sum-of-two DSP block.
        (* multstyle = "dsp" *) logic [13:0] filter_term_a, filter_term_b, vertical_term_a, vertical_term_b;
        logic [8:0] channel_a, channel_b;
        assign filter_term_a = filter_a[8*i+:8] * inverse_fraction;
        assign filter_term_b = filter_b[8*i+:8] * fraction;
        assign vertical_term_a = vertical_row0[8*i+:8] * vertical_inverse;
        assign vertical_term_b = vertical_row1[8*i+:8] * vertical_fraction;
        assign filtered_lane[i] = 8'(filter_sum[i] >> 5);
        wire [7:0] shade_lane = !point_mode ? (bilinear ? blend_face[8*i+:8] : face[8*i+:8]) :
            packed_gouraud && !point_zero[point_response_slot] ? vertex_colors[0][8*i+:8] : material[20+8*i+:8];
        wire [8:0] vertex_factor = (&shade_lane) ? 9'd256 : {1'b0, shade_lane};
        logic [8:0] shaded;
        if (i < 3) begin : rgb
            assign channel_a = {1'b0, sampled[8*i+:8]};
            assign channel_b = shade_instruction[0] ? vertex_factor : decal_texture_weight;
            wire [7:0] rgb_lane = shade_product[i][15:8];
            wire [7:0] offset_lane = point_mode ? vertex_offsets[0][8*i+:8] :
                                     bilinear ? shade_offset[8*i+:8] : sample_offset[8*i+:8];
            assign shaded = {1'b0, rgb_lane} + {1'b0, offset_lane};
        end else begin : alpha
            assign channel_a = decal_alpha ? 9'd256 : texture_alpha;
            assign channel_b = ignore_vertex_alpha ? 9'd256 : vertex_factor;
            assign shaded = shade_product[i][16:8];
        end
        always_ff @(posedge clk) begin
            if (horizontal_pair || sample_state == QUAD_ROW1)
                filter_sum[i] <= filter_term_a + filter_term_b;
            if (advance_vertical)
                vertical_sum[i] <= vertical_term_a + vertical_term_b;
            if (advance_blend)
                blended_texel[8*i+:8] <= 8'(vertical_sum[i] >> 5);
            if (advance_shade || direct_texel) begin
                // Add both products before discarding the fractional byte.
                // The existing next stage adds the offset and saturates.
                if (i < 3)
                    shade_product[i] <= channel_a * channel_b + shade_lane * decal_vertex_weight;
                else
                    shade_product[i] <= channel_a * channel_b;
            end
            if (output_push)
                filtered_color[8*i+:8] <= shaded[8] ? 8'hff : shaded[7:0];
            if (point_product)
                point_colors[point_write_slot][8*i+:8] <= shaded[8] ? 8'hff : shaded[7:0];
        end
    end

    // Run coordinate addressing, cache lookups and filtering while the
    // perspective stage works on the following fragment.
    always_ff @(posedge clk) begin
        if (reset || take_full) begin
            address_valid <= '0;
            request_count <= 0;
            quad_mode <= 0;
        end else if (take_bilinear) begin
            address_valid <= 3'b010;
            request_count <= 1;
            quad_mode <= first_quad;
            quad_offsets <= first_offsets;
            texel_index <= stream_index;
        end else if (advance_address) begin
            address_valid <= {address_valid[1:0], request_count < tap_count};
            if (request_count < tap_count) begin
                wrapped_u <= next_u;
                wrapped_v <= next_v;
                // For an aligned twiddled texture one line is a 4x4
                // Morton block. Compare wrapped coordinates so flips,
                // clamping and edges retain the same address semantics.
                if (request_count == 0) begin
                    quad_mode <= bilinear && !packed_texture && !linear_texture && direct_word_base[3:0] == 0 &&
                                 next_u[9:2] == right_u[9:2] && next_v[9:2] == lower_v[9:2];
                    quad_offsets[1] <= {right_u[1], next_v[1], right_u[0], next_v[0]};
                    quad_offsets[2] <= {next_u[1], lower_v[1], next_u[0], lower_v[0]};
                    quad_offsets[3] <= {right_u[1], lower_v[1], right_u[0], lower_v[0]};
                end
                request_count <= request_count + 1'b1;
            end
            texel_index <= texture_index(wrapped_u, wrapped_v);
            word_address <= direct_address(texel_index);
        end
    end

    always_ff @(posedge clk) begin
        first_row_pending <= !reset && horizontal_pair && (filter_quad || !response_tap[1]);
        if (first_row_pending)
            for (int i = 0; i < 4; ++i) row0[8*i+:8] <= filtered_lane[i];
        if (reset) begin
            sample_state <= WAIT_UV;
        end else begin
            case (sample_state)
                WAIT_UV: ;
                FETCH: if (texel_valid) begin
                    if (!response_tap[0]) left_texel <= expanded_texel;
                    response_tap <= response_tap + 1'b1;
                    if (!bilinear) begin
                        sample_state <= SHADE;
                    end else if (vq_first_half) begin
                        vq_pair_tl <= texel;
                        vq_pair_other <= pair_other;
                        response_tap <= vq_pair_x ? 2'd1 : 2'd2;
                    end else if (quad_response) begin
                        quad_row1[0] <= expand_texel(quad_bl, texture_format);
                        quad_row1[1] <= expand_texel(quad_br, texture_format);
                        sample_state <= QUAD_ROW1;
                    end else if (&response_tap) begin
                        sample_state <= ROW_SUM;
                    end
                end
                QUAD_ROW1: sample_state <= ROW_SUM;
                ROW_SUM: if (launch_vertical) sample_state <= WAIT_UV;
                SHADE: if (output_ready) sample_state <= WAIT_UV;
                default: sample_state <= WAIT_UV;
            endcase
            if (take_uv) begin
                face <= !packed_gouraud || filter_zero ? material[51:20] :
                        interpolate_shade ? take_interpolated_color[31:0] : vertex_colors[0];
                sample_offset <= interpolate_shade && !take_full_zero ? take_interpolated_color[63:32] : vertex_offsets[0];
                {sample_u, fraction_u} <= tex_u;
                {sample_v, fraction_v} <= tex_v;
                response_tap <= 0;
                sample_state <= FETCH;
            end
        end
    end
endmodule

// Tile commands and one triangle at a time.
module fes_holly_opaque #(parameter bit TEXTURES = 0, parameter int TAG_LANES = 1) (
    output logic perspective_dividing,
    input  logic clk, reset, dither,
    input  logic cmd_valid,
    output logic cmd_ready,
    input  logic [1:0] cmd_op,
    input  logic [4:0] cmd_x, cmd_y,
    input  logic [15:0] cmd_color,
    input  logic [31:0] clear_argb, clear_depth,
    input  logic cmd_depth_equal, visibility, resolve, repeat_decoded, sorted_translucent, punch_through,
    input  logic [7:0] alpha_ref,
    input logic regular_bilinear,
    input logic [3:0] palette_wstrb,
    input logic [9:0] palette_word,
    input logic [31:0] palette_data,
    input logic [1:0] palette_format,
    input  logic [1:0] fog_mode, fog_table_wstrb,
    input  logic [3:0] mip_d_adjust,
    input  logic [23:0] fog_rgb, vertex_fog_rgb,
    input  logic [15:0] fog_density, fog_table_data,
    input  logic [6:0] fog_table_word,
    input logic tag_read,
    input logic [9:0] tag_address,
    output logic [TAG_LANES-1:0][27:0] tag_data,
    input logic [9:0] span_first,
    input logic [4:0] span_last_x,
    input  logic [26:0] primitive_tag,
    input  logic signed [2:0][25:0] tri_x, tri_y,
    input  logic wide_coordinates,
    input  logic [2:0][31:0] tri_depth,
    input  logic [2:0][23:0] texture_depth,
    input  logic [1:0] tri_uv_half,
    input  logic signed [2:0][17:0] tri_u, tri_v,
    input  logic [88:0] material,
    input  logic [2:1][31:0] tri_argb,
    input  logic [2:0][31:0] tri_offset,
    input  logic texture_half_offset, texture_invalidate, texture_write,
    input  logic [24:2] texture_write_word,
    input  logic [2:0] texture_write_span,
    output logic texture_valid,
    input  logic texture_ready,
    output logic [28:0] texture_address,
    input  logic [255:0] texture_data,
    input  logic draw_bank, drain_bank, drain_read,
    input  logic [9:0] drain_address,
    output logic pixel_valid,
    input  logic pixel_ready,
    output logic [23:0] pixel_rgb,
    output logic [15:0] pixel_color,
    output logic [31:0] pixel_depth
);
    localparam logic [1:0] TRIANGLE = 1;
    logic draw, tri_ready, fragment_valid, tile_ready, tile_valid, submit_triangle, mip_metric_ready;
    logic [4:0] fragment_x, fragment_y;
    logic [31:0] fragment_depth, fragment_depth_pair;
    logic fragment_pair;
    localparam bit VIS_PAIR = TEXTURES && TAG_LANES == 4;
    logic [15:0] triangle_color;
    logic triangle_depth_equal;
    logic [2:0][34:0] fragment_weights;
    logic [31:0] shaded_color, untextured_argb;
    logic blend_fragment, always_depth;
    logic [2:0] blend_mode;
    logic [7:0] shaded_fog_alpha;
    logic keep_depth, extended_blend;
    logic [34:0] triangle_area;
    logic gouraud, rgb_valid;
    logic fragment_ready, shaded_valid, textured, texture_busy, texture_input_ready;
    logic [4:0] shaded_x, shaded_y;
    logic [31:0] shaded_depth;

    logic visibility_pass, resolve_pass, sorted_pass, punch_pass;
    logic [1:0] active_fog_mode;
    logic [26:0] active_tag;
    logic repeat_context_ready, context_valid, active_bank;
    wire resident_repeat = cmd_valid && cmd_op == TRIANGLE && repeat_decoded && resolve && resolve_pass &&
                           tri_ready && texture_busy && textured && context_valid && active_tag == primitive_tag &&
                           active_bank == draw_bank && repeat_context_ready;
    wire load_context = submit_triangle && !resident_repeat;
    always_ff @(posedge clk) begin
        if (reset) context_valid <= 0;
        else if (cmd_valid && cmd_ready && cmd_op != TRIANGLE) context_valid <= 0;
        else if (load_context) begin
            context_valid <= resolve;
            active_bank <= draw_bank;
        end
    end
    wire shade = !visibility_pass;
    wire shade_valid = fragment_valid && shade;

    assign draw = (!tri_ready || texture_busy) && !reset;
    // A clipped span can retire before LOD, but the shared setup still owns its inputs.
    assign cmd_ready = (!draw || resident_repeat) && tile_ready &&
                       (cmd_op != TRIANGLE || mip_metric_ready);
    assign submit_triangle = cmd_valid && cmd_ready && cmd_op == TRIANGLE;
    wire alpha_pass = !punch_pass || shaded_color[31:24] >= alpha_ref;
    assign tile_valid = draw ? (visibility_pass ? fragment_valid : textured ? shaded_valid && alpha_pass :
                        shade_valid && (!gouraud || rgb_valid)) : cmd_valid && cmd_op != TRIANGLE;
    assign fragment_ready = visibility_pass ? tile_ready : !shade ? 1'b1 : textured ? texture_input_ready : tile_ready && (!gouraud || rgb_valid);

    always_ff @(posedge clk)
        if (load_context) begin
            visibility_pass <= TEXTURES && visibility;
            resolve_pass <= TEXTURES && resolve;
            sorted_pass <= TEXTURES && sorted_translucent;
            punch_pass <= TEXTURES && punch_through;
            active_fog_mode <= fog_mode;
            keep_depth <= TEXTURES && material[88];
            extended_blend <= TEXTURES && material[87];
            active_tag <= primitive_tag;
            triangle_color <= cmd_color;
            triangle_depth_equal <= cmd_depth_equal;
        end

    logic mip_setup_valid;
    logic winner_prefetch, winner_carried, winner_grant, winner_return;
    wire [31:0] winner_read = pixel_depth;
    logic [46:0] mip_area;
    logic signed [2:0][27:0] mip_dx, mip_dy;
    // ALWAYS sprites may lower stored depth even on a partial row. Discard
    // old bounds before testing the sprite or any later geometry.
    wire discard_rows = cmd_valid && cmd_ready && (cmd_op != TRIANGLE || (TEXTURES && material[80]));
    fes_holly_triangle #(.VIS_PAIR(VIS_PAIR)) triangle (
        .clk, .reset, .visibility_rows(visibility_pass), .cull_mode(TEXTURES ? material[86:85] : 2'b0),
        .discard_rows, .tri_valid(submit_triangle), .clip_rows(!resolve_pass), .skip_depth(resolve_pass), .span_first(resolve ? span_first : 10'd0), .span_last_x, .tri_ready, .tri_x, .tri_y, .tri_depth,
        .fragment_valid, .fragment_ready, .wide_coordinates, .mip_setup_valid, .mip_area, .mip_dx, .mip_dy,
        .fragment_x, .fragment_y, .fragment_depth, .fragment_pair, .fragment_depth_pair, .triangle_area, .fragment_weights
    );

    if (TEXTURES) begin : texture_raster
        logic [84:0] active_material;
        logic [3:0] mip_drop, level_drop;
        logic [2:0] mip_epoch, level_tag;
        logic [3:0] active_bias;
        logic level_valid, mip_pending;
        logic lod_cache_valid;
        logic [26:0] lod_cache_tag;
        logic [3:0] lod_cache_drop;
        wire lod_cache_hit = lod_cache_valid && lod_cache_tag == primitive_tag;
        wire want_mip = !visibility && material[70] && material[63] && !material[65];

        // Start perspective interpolation in parallel with LOD setup.
        // The sampler only waits if a fragment reaches address generation
        // before LOD is ready. A short, uncovered span may retire first.
        always_ff @(posedge clk) begin
            if (reset) begin
                mip_epoch <= 0;
                mip_drop <= 0;
                mip_pending <= 0;
                lod_cache_valid <= 0;
            end else if (cmd_valid && cmd_ready && cmd_op != TRIANGLE) begin
                // A clipped span can leave a late result. Do not let it
                // refill the per-tile cache after an accepted clear/drain.
                mip_pending <= 0;
                lod_cache_valid <= 0;
            end else if (load_context) begin
                mip_epoch <= mip_epoch + 1'b1;
                mip_drop <= (want_mip && lod_cache_hit) ? lod_cache_drop : 4'd0;
                active_bias <= mip_d_adjust;
                mip_pending <= want_mip && !lod_cache_hit;
            end else if (level_valid && mip_pending && level_tag == mip_epoch) begin
                mip_drop <= level_drop;
                mip_pending <= 0;
                lod_cache_valid <= 1;
                lod_cache_tag <= active_tag;
                lod_cache_drop <= level_drop;
            end
        end

        fes_holly_mip_affine lod (
            .clk,.reset,.valid(mip_setup_valid && mip_pending),
            .area(mip_area),.ddx(mip_dx),.ddy(mip_dy),.u,.v,.uv_half,
            .tag(mip_epoch),.base_size(active_material[57:55]),.bias(active_bias),
            .ready(mip_metric_ready),.out_valid(level_valid),.out_tag(level_tag),.reduction(level_drop)
        );

        logic signed [2:0][17:0] u, v;
        logic [1:0] uv_half;
        logic [2:0][23:0] depth;
        logic half_offset, sampler_ready, enqueue, dequeue;
        logic interpolate_color;
        logic [4:0] pending;
        logic [3:0] read_slot, write_slot;
        (* ramstyle = "M20K, no_rw_check" *) logic [41:0] positions [16];
        logic [41:0] position_head;
        wire [3:0] next_read_slot = read_slot + 1'b1;

        // Keep coordinates in raster order across normalization, division and texture sampling.
        assign texture_busy = pending != 0;
        // The first span owns the in-flight sampler tokens. Keep its immutable
        // material, LOD and vertex inputs while the walker starts its next span.
        assign repeat_context_ready = !mip_pending && half_offset == texture_half_offset;
        wire winner_q_mode = geom_winner && geom_vote;
        wire winner_wait_verdict = geom_winner && geom_requested && !(geom_voted || winner_bypass);
        wire winner_q_ready = winner_return || winner_parked;
        logic winner_parked, winner_bypass;
        logic [31:0] winner_hold;
        wire [31:0] shade_q = winner_q_mode ? (winner_return ? winner_read : winner_hold) : fragment_depth;
        assign winner_prefetch = shade_valid && textured && winner_q_mode && !winner_q_ready && !pending[4];
        assign winner_carried = winner_q_mode && draw && resolve_pass;
        assign texture_input_ready = sampler_ready && !pending[4] && !winner_wait_verdict &&
                                     (!winner_q_mode || winner_q_ready);
        always_ff @(posedge clk) begin
            if (reset || load_context || (cmd_valid && cmd_ready && cmd_op != TRIANGLE)) begin
                winner_bypass<=0;
                winner_parked<=0;
            end else begin
                if (geom_winner && mip_setup_valid && (|mip_area[46:28])) winner_bypass<=1;
                if (enqueue) winner_parked<=0;
                else if (winner_return) begin
                    winner_hold<=winner_read;
                    winner_parked<=1;
                end
            end
        end
`ifdef VERILATOR
        logic [9:0] winner_request_address;
        logic [26:0] winner_request_tag;
        logic winner_request_bank;
        always_ff @(posedge clk) if(winner_grant) begin
            winner_request_address<={fragment_y,fragment_x};
            winner_request_tag<=active_tag;
            winner_request_bank<=draw_bank;
        end
        assert property (@(posedge clk) disable iff (reset)
            winner_return || winner_parked |-> winner_q_mode && shade_valid &&
            {fragment_y,fragment_x}==winner_request_address && active_tag==winner_request_tag &&
            draw_bank==winner_request_bank && !load_context);
        assert property (@(posedge clk) disable iff (reset)
            winner_carried && dequeue |-> pending!=0);
        assert property (@(posedge clk) disable iff (reset)
            winner_grant |-> !winner_q_ready && resolve_pass && !visibility_pass);
`endif
        assign enqueue = shade_valid && textured && texture_input_ready;
        assign dequeue = shaded_valid && tile_ready;
        assign {shaded_x, shaded_y, shaded_depth} = position_head;
        // Issue the next read as we consume the current head. Re-read a
        // parked head, including after a write into an empty slot. The
        // sampler cannot return that newly enqueued pixel in one cycle.
        always_ff @(posedge clk)
            position_head <= positions[dequeue ? next_read_slot : read_slot];
`ifdef VERILATOR
        assert property (@(posedge clk) disable iff (reset)
            resident_repeat && cmd_ready |-> !visibility && !punch_through && !sorted_translucent && mip_metric_ready &&
                keep_depth == material[88] && extended_blend == material[87] &&
                active_material == material[84:0] && u == tri_u && v == tri_v && uv_half == tri_uv_half && depth == texture_depth &&
                active_bias == mip_d_adjust && active_fog_mode == fog_mode);
        assert property (@(posedge clk) disable iff (reset)
            shaded_valid |-> (pending != 0 && position_head === positions[read_slot]))
        else $fatal(1,"position mismatch pending=%0d rd=%0d wr=%0d q=%h expected=%h color=%h fast=%0d state=%d",
            pending,read_slot,write_slot,position_head,positions[read_slot],shaded_color,
            sampler.fast_count,sampler.sample_state);
`endif

        always_ff @(posedge clk) begin
            if (reset) begin
                pending <= 0;
                read_slot <= 0;
                write_slot <= 0;
            end else begin
                if (enqueue) begin
                    positions[write_slot] <= {fragment_x, fragment_y, shade_q};
                    write_slot <= write_slot + 1'b1;
                end
                if (dequeue)
                    read_slot <= next_read_slot;
                case ({enqueue, dequeue})
                    2'b10: pending <= pending + 1'b1;
                    2'b01: pending <= pending - 1'b1;
                    default: ;
                endcase
            end
        end
        always_ff @(posedge clk) if (load_context) begin
            active_material <= material[84:0];
            uv_half <= tri_uv_half;
            u <= tri_u;
            v <= tri_v;
            depth <= texture_depth;
            half_offset <= texture_half_offset;
            // A constant Gouraud color is exact at every sample, even when
            // raster edge weights have been truncated independently.
            interpolate_color <= material[62] &&
                                 (material[51:20] != tri_argb[1] || material[51:20] != tri_argb[2]);
        end
        // The walker holds the covered pixel and its edge weights until accepted.
        // Process RGB MSB first. After each bit, quotient and remainder give
        // the exact weighted channel prefix divided by the triangle area.
        logic [2:1][31:0] other_colors;
        logic [2:0][31:0] offsets;
        logic [2:0][31:0] colors;
        assign colors = {other_colors, active_material[51:20]};
        logic [3:0] step;
        logic [3:0][7:0] channel;
        assign untextured_argb = gouraud ? channel : active_material[51:20];
        assign blend_fragment = textured ? !active_material[68] : active_material[64];
        assign blend_mode = {extended_blend, active_material[79], active_material[71]};
        assign always_depth = active_material[80] && !sorted_pass;
        assign gouraud = !textured && interpolate_color;
        assign rgb_valid = step == 8;
        always_ff @(posedge clk) begin
            if (load_context) begin
                other_colors <= tri_argb;
                offsets <= tri_offset;
            end
            if (reset || !fragment_valid || fragment_ready)
                step <= 0;
            else if (gouraud && !rgb_valid)
                step <= step + 1'b1;
        end
        for (genvar c = 0; c < 4; ++c) begin : rgb_channel
            logic [34:0] remainder;
            logic [36:0] sum, area, twice_area;
            assign area = {2'b0, triangle_area};
            assign twice_area = area << 1;
            always_comb begin
                sum = step == 0 ? 0 : {1'b0, remainder, 1'b0};
                for (int vtx = 0; vtx < 3; ++vtx)
                    if (colors[vtx][8*c + 7-int'(step[2:0])])
                        sum += {2'b0, fragment_weights[vtx]};
            end
            always_ff @(posedge clk) if (shade_valid && gouraud && !rgb_valid) begin
                if (sum >= twice_area) begin
                    remainder <= 35'(sum - twice_area);
                    channel[c] <= (channel[c] << 1) + 8'd2;
                end else if (sum >= area) begin
                    remainder <= 35'(sum - area);
                    channel[c] <= (channel[c] << 1) + 8'd1;
                end else begin
                    remainder <= sum[34:0];
                    channel[c] <= channel[c] << 1;
                end
            end
        end
        assign textured = active_material[63];
        // A stock iterative stream has no early reciprocal token rendezvous.
`ifdef FES_DE25_HOLLY_GOURAUD_RECIPROCAL
        localparam bit LOCAL_MIP = 1;
`else
        localparam bit LOCAL_MIP = 0;
`endif
        logic geom_small, geom_winner;
        wire lod_opaque_small = LOCAL_MIP && resolve && material[57:52]==6'b100100 && material[67:66]==1;
        wire lod_opaque_large = LOCAL_MIP && resolve && material[57:52]==6'b101101 && material[67:66]==0;
        logic geom_requested, geom_busy, geom_valid, geom_narrow;
        logic geom_launched, geom_voted, geom_vote;
        logic [2:0][17:0] geom_q;
        logic [71:0] geom_coeff;
        logic signed [3:0] geom_exp;
        always_ff @(posedge clk) begin
            if(reset) begin geom_requested<=0; geom_small<=0; geom_winner<=0; end
            else if(load_context) begin
                geom_small<=lod_opaque_small;
                geom_winner<=lod_opaque_small || lod_opaque_large;
                geom_requested<=(lod_opaque_small || lod_opaque_large) &&
                    regular_bilinear && mip_d_adjust==4 &&
                    material[70:69]==2'b11 && !material[65] &&
                    material[64] && material[63] && material[62] &&
                    tri_uv_half==0 && !wide_coordinates &&
                    !(|tri_depth[0][31:18]) && !(|tri_depth[1][31:18]) && !(|tri_depth[2][31:18]);
                for(int i=0;i<3;i++)geom_q[i]<=tri_depth[i][17:0];
            end
        end
        assign geom_narrow=geom_requested&&mip_setup_valid&&!(|mip_area[46:28])&&(!geom_winner||!geom_launched);
        always_ff @(posedge clk) begin
            if(reset||load_context||(cmd_valid&&cmd_ready&&cmd_op!=TRIANGLE)) begin
                geom_launched<=0;geom_voted<=0;geom_vote<=0;
            end else if(geom_narrow) geom_launched<=1;
            else if(geom_launched&&!geom_busy&&!mip_pending&&!geom_voted) begin
                // The region scheduler selects regular bilinear only during
                // opaque resolve. Valid setup must test all possible mate Qs.
                geom_vote<=geom_valid;
                geom_voted<=1;
            end
        end
        fes_holly_plod_setup live_geometry(.clk,.reset,.clear(load_context||(cmd_valid&&cmd_ready&&cmd_op!=TRIANGLE)),.start(geom_narrow),
            .area(mip_area[27:0]),.dx(mip_dx),.dy(mip_dy),.u,.v,.q(geom_q),
            .busy(geom_busy),.valid(geom_valid),.exponent(geom_exp),.coeff(geom_coeff));

        fes_holly_texture #(.TOKEN_MIP(LOCAL_MIP)) sampler (
            .perspective_dividing, .clk, .reset, .invalidate_all(texture_invalidate),
            .write_valid(texture_write), .write_word(texture_write_word), .write_span(texture_write_span),
            .fragment_valid(shade_valid && textured && !pending[4] && !winner_wait_verdict &&
                            (!winner_q_mode || winner_q_ready)),
            .fragment_ready(sampler_ready), .weights(fragment_weights),
            .palette_wstrb, .palette_word, .palette_data, .palette_format,
            .shade_instruction(active_material[84:83]),
            .ignore_texture_alpha(active_material[82]), .ignore_vertex_alpha(active_material[81]),
            .indexed_texture(active_material[78]), .palette_bank(active_material[77:72]),
            .depth, .u, .v, .uv_half, .texture_format(active_material[67:66]), .linear_texture(active_material[65]),
            .vq(active_material[69]), .mipmapped(active_material[70]),
            .mip_drop, .mip_pending, .project_q(shade_q), .project_parity({fragment_y[0],fragment_x[0]}),
            .geom_mate(geom_winner), .geom_wait(geom_busy||(geom_launched&&!geom_voted)),
            .geom_enable(geom_vote),.geom_track(geom_winner ? winner_q_mode : geom_requested),.geom_clear(load_context),
            .geom_small,.geom_coeff,.geom_exp, .material(active_material[62:0]), .packed_gouraud(active_material[64]),
            .vertex_colors(colors), .vertex_offsets(offsets), .half_offset,
            .read_valid(texture_valid), .read_ready(texture_ready),
            .read_address(texture_address), .read_data(texture_data),
            .color_valid(shaded_valid), .color_ready(draw && tile_ready), .color(shaded_color), .fog_alpha(shaded_fog_alpha)
        );
    end else begin : opaque_only
        assign {winner_prefetch,winner_carried} = 2'b0;
        wire unused_winner = &{1'b0,winner_grant,winner_return,winner_read};
        assign mip_metric_ready = 1'b1;
        assign repeat_context_ready = 1'b0;
        assign perspective_dividing = 0;
        logic unused;
        assign unused = &{1'b0, extended_blend, palette_wstrb, palette_word, palette_data, palette_format,
                            texture_depth, fragment_weights, triangle_area, tri_argb, tri_offset, tri_u, tri_v, tri_uv_half, material, texture_half_offset,
                          regular_bilinear, mip_d_adjust, mip_setup_valid, mip_area, mip_dx, mip_dy,
                          texture_ready, texture_data, texture_invalidate, texture_write, texture_write_word, texture_write_span};
        assign {untextured_argb, shaded_fog_alpha, blend_mode, always_depth, blend_fragment, gouraud, rgb_valid, textured, shaded_valid, shaded_color, texture_valid, texture_address,
                texture_busy, texture_input_ready, shaded_x, shaded_y, shaded_depth} = '0;
    end

    fes_holly_tile #(.BLENDING(TEXTURES), .DEPTH_PLANE(0), .TAG_LANES(TAG_LANES), .VIS_PAIR(VIS_PAIR)) tile_buffer (
        .clk, .reset, .dither, .cmd_valid(tile_valid), .cmd_ready(tile_ready),
        .cmd_op(draw ? ((visibility_pass || resolve_pass) ? 2'd3 : TRIANGLE) : cmd_op),
        .prefetch_depth(winner_prefetch), .carried_depth(winner_carried), .prefetch_address({fragment_y,fragment_x}),
        .prefetch_grant(winner_grant),.prefetch_return(winner_return),
        .visibility(visibility_pass), .primitive_tag(active_tag), .tag_read, .tag_address, .tag_data,
        .cmd_visibility_pair(draw && visibility_pass && fragment_pair), .cmd_depth_pair(fragment_depth_pair),
        .cmd_x(draw ? (textured && !visibility_pass ? shaded_x : fragment_x) : cmd_x),
        .cmd_y(draw ? (textured && !visibility_pass ? shaded_y : fragment_y) : cmd_y),
        .cmd_color(draw ? triangle_color : cmd_color),
        .cmd_depth_equal(draw && (triangle_depth_equal || sorted_pass || punch_pass)),
        .cmd_keep_depth(draw && (sorted_pass || keep_depth)),
        .cmd_blend(draw && blend_fragment && !punch_pass),
        .cmd_blend_mode(blend_mode), .cmd_depth_always(draw && always_depth),
        .cmd_argb(draw ? (textured ? {punch_pass ? 8'hff : shaded_color[31:24], shaded_color[23:0]} :
                         untextured_argb) : clear_argb),
        .cmd_fog_mode(active_fog_mode), .cmd_fog_alpha(textured ? shaded_fog_alpha : 8'd0),
        .fog_rgb, .vertex_fog_rgb, .fog_density,
        .fog_table_wstrb, .fog_table_data, .fog_table_word,
        .cmd_depth(draw ? (textured && !visibility_pass ? shaded_depth : fragment_depth) : clear_depth), .cmd_dx(32'sd0), .cmd_dy(32'sd0),
        .draw_bank, .drain_bank, .drain_read, .drain_address,
        .pixel_valid, .pixel_ready, .pixel_color, .pixel_rgb, .pixel_depth
    );
endmodule

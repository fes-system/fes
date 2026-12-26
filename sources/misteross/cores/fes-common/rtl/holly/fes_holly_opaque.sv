// Tile commands and one triangle at a time.
module fes_holly_opaque #(parameter bit TEXTURES = 0, parameter int TAG_LANES = 1, parameter bit MODIFIER_VOLUMES = 0, parameter bit DIRECT_PROJECTED_MIP = 0, PROJECTED_VQ64_MIP = 0) (
    input logic [1:0] omitted_rows,
    output logic perspective_dividing,
    input  logic clk, reset, dither, argb1555,
    input  logic [7:0] fb_alpha_threshold,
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
    input  logic color_clamp,
    input  logic [23:0] clamp_min_rgb, clamp_max_rgb,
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
    input  logic wide_coordinates, road_geometry_ok,
`ifdef FES_DE25_HOLLY_FP_DEPTH
    output logic [3:0] depth_read_address,
    input logic [31:0] depth_read_data,
    input logic depth_background,depth_clipped,depth_offer,depth_present,depth_drop,
    input logic [5:0] depth_tile_x,depth_tile_y,
`endif
    input  logic [2:0][31:0] tri_depth,
    input  logic depth_narrow, depth_nonzero,
    input  logic [2:0][23:0] texture_depth,
    input  logic [1:0] tri_uv_half,
    input  logic signed [2:0][17:0] tri_u, tri_v,
    input  logic [89:0] material,
    input  logic [2:1][31:0] tri_argb,
    input  logic [2:0][31:0] tri_offset,
    input  logic texture_half_offset, texture_invalidate, texture_write,
    input  logic [24:2] texture_write_word,
    input  logic [2:0] texture_write_span,
    input logic dual_enable, second_ready,
    output logic second_valid,
    output logic [28:0] second_address,
    output logic texture_valid,
    input  logic texture_ready,
    output logic [28:0] texture_address,
    input  logic [255:0] texture_data,
    input logic texture_offer,
    input logic [17:0] offer_tag,
    input  logic draw_bank, drain_bank, drain_read,
    input  logic [9:0] drain_address,
    output logic pixel_valid,
    input  logic pixel_ready,
    output logic [23:0] pixel_rgb,
    output logic [15:0] pixel_color,
    output logic [31:0] pixel_depth,
    input logic shadow_enable, modifier_draw, modifier_or, shadow_receiver, shadow_command_valid,
    input logic [1:0] shadow_command,
    input logic [7:0] shadow_scale,
    output logic shadow_command_ready,
    input logic caption_commit, caption_req_ready, caption_result_valid,
    input logic [9:0] caption_result_u,caption_result_v,
    output logic caption_req_fire,caption_result_ready,
    output logic [4:0] caption_req_x,caption_req_y,
    output logic caption_draw_busy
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
    logic [3:0] blend_mode;
    logic [7:0] shaded_fog_alpha;
    logic keep_depth;
    logic [1:0] extended_blend;
    logic [34:0] triangle_area;
    logic gouraud, rgb_valid;
    logic fragment_ready, shaded_valid, textured, texture_busy, texture_input_ready;
    logic [4:0] shaded_x, shaded_y;
    logic [31:0] shaded_depth;

    logic visibility_pass, resolve_pass, sorted_pass, punch_pass;
    wire incoming_modifier = MODIFIER_VOLUMES && TEXTURES && shadow_enable && modifier_draw;
    logic modifier_pass, modifier_union, receiver_pass, seed_pass;
    logic tile_shadow_ready;
    wire live_modifier = MODIFIER_VOLUMES && TEXTURES && modifier_pass;
    wire shadow_admit = MODIFIER_VOLUMES && TEXTURES && !draw && mip_metric_ready;
    assign shadow_command_ready = shadow_admit && tile_shadow_ready;
    logic active_clamp;
    logic [1:0] active_fog_mode;
    logic [26:0] active_tag;
    logic repeat_context_ready, context_valid, active_bank;
    // Resolve, sorted and punch commands come only from DRAW. Modifier
    // commands use MOD_DISPATCH or MOD_CLIP_NEXT. Neither overlap case
    // needs the live roster result from same-cycle bin arbitration.
    wire resident_repeat = cmd_valid && cmd_op == TRIANGLE && repeat_decoded && resolve && resolve_pass &&
                           tri_ready && !depth_busy && texture_busy && textured && context_valid && active_tag == primitive_tag &&
                           active_bank == draw_bank && repeat_context_ready;
    // The walker can replace its context once per outstanding retirement bank.
    logic swap_ready, retiring;
    // Keep the output pass invariant while two draws share the ordered FIFO.
    wire same_pass = (resolve == resolve_pass) && (sorted_translucent == sorted_pass) &&
        (punch_through == punch_pass) && !visibility && !visibility_pass &&
        !live_modifier && (resolve || sorted_translucent || punch_through);
    wire swap_offer = cmd_valid && cmd_op==TRIANGLE && same_pass &&
        context_valid && active_bank==draw_bank && tri_ready && !depth_busy &&
        texture_busy && textured && material[63] && swap_ready && repeat_context_ready &&
        !resident_repeat && (!resolve || active_tag!=primitive_tag);
    wire swap = swap_offer && submit_triangle;
    wire load_context = submit_triangle && !resident_repeat;
    logic caption_direct;
    always_ff @(posedge clk) begin
        if(reset) caption_direct<=0;
        else if(load_context) caption_direct<=caption_commit;
        else if(cmd_valid && cmd_ready && cmd_op!=TRIANGLE) caption_direct<=0;
    end
    assign caption_draw_busy=draw;
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff(reset)
        cmd_valid && cmd_op==TRIANGLE && modifier_draw |->
        !(resolve || sorted_translucent || punch_through));
    assert property (@(posedge clk) disable iff(reset)
        (resident_repeat || swap_offer) |-> !incoming_modifier);
    assert property (@(posedge clk) disable iff(reset)
        submit_triangle && caption_commit |-> load_context && sorted_translucent && !visibility && !resolve && !incoming_modifier);
`endif
    always_ff @(posedge clk) begin
        if (reset) context_valid <= 0;
        else if (cmd_valid && cmd_ready && cmd_op != TRIANGLE) context_valid <= 0;
        else if (load_context) begin
            context_valid <= (resolve || sorted_translucent || punch_through) && !incoming_modifier && !visibility;
            active_bank <= draw_bank;
        end
    end
    wire shade = !visibility_pass && !live_modifier;
    wire shade_valid = fragment_valid && shade;

`ifdef FES_DE25_HOLLY_FP_DEPTH
    localparam bit EXTERNAL_DEPTH = 1;
    logic depth_busy, depth_loaded, depth_bypass;
    logic [31:0] constant_depth;
    logic [5:0] active_tile_x,active_tile_y;
    logic walk_valid,walk_ready,walk_pair;
    logic [4:0] walk_x,walk_y;
    logic [2:0][34:0] walk_weights;
    wire need_plane = cmd_op==TRIANGLE && !resolve && !depth_background;
    wire depth_admit = !need_plane || depth_loaded;
    always_ff @(posedge clk) begin
        if (reset) depth_bypass <= 1;
        else if(load_context) begin
            depth_bypass <= !need_plane;
            constant_depth <= depth_background ? tri_depth[0] : 32'd0;
            active_tile_x <= depth_tile_x;
            active_tile_y <= depth_tile_y;
        end
    end
    wire depth_lookahead = (visibility || (tri_ready && !depth_busy && texture_busy)) && !incoming_modifier && !depth_clipped;
    holly_depth_raster depths(
        .clk,.reset,.request(cmd_valid && need_plane && (!draw || depth_lookahead)),
        .lookahead(depth_lookahead),.submit(submit_triangle),
        .depth_offer,.depth_present,.depth_drop,
        .clipped(depth_clipped),.loaded(depth_loaded),.raw_address(depth_read_address),.raw_data(depth_read_data),
        .bypass(depth_bypass),.constant_depth,.tile_x(active_tile_x),.tile_y(active_tile_y),
        .walk_valid,.walk_ready,.walk_x,.walk_y,.walk_pair,.walk_weights,
        .out_valid(fragment_valid),.out_ready(fragment_ready),.busy(depth_busy),
        .x(fragment_x),.y(fragment_y),.pair(fragment_pair),.depth(fragment_depth),
        .second_depth(fragment_depth_pair),.weights(fragment_weights)
    );
`else
    localparam bit EXTERNAL_DEPTH = 0;
    wire depth_busy = 0;
    wire depth_admit = 1;
`endif
    assign draw = (!tri_ready || texture_busy || depth_busy) && !reset;
    wire draw_ready;
    wire draw_fast = visibility_pass || resolve_pass || live_modifier;
    wire [9:0] draw_address = textured && !visibility_pass && !live_modifier ?
                              {shaded_y, shaded_x} : {fragment_y, fragment_x};
`ifndef SYNTHESIS
    always_ff @(posedge clk) if (draw && TEXTURES)
        assert (draw_ready == tile_ready);
`endif
    // A clipped span can retire before LOD, but the shared setup still owns its inputs.
    assign cmd_ready = (((!draw || resident_repeat) && tile_ready) || swap_offer) &&
                       (cmd_op != TRIANGLE || mip_metric_ready) && depth_admit;
    assign submit_triangle = cmd_valid && cmd_ready && cmd_op == TRIANGLE;
    // Mipped spans still produce both rows for the shared quad LOD.
    // The tile never reads a discarded color before the next clear.
    logic [1:0] color_omit;
    always_ff @(posedge clk) if (load_context)
        color_omit <= TEXTURES ? omitted_rows : 2'b00;
    wire color_kept = !color_omit[shaded_y[0]];
    wire alpha_pass = (!punch_pass || shaded_color[31:24] >= alpha_ref) && color_kept;
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset)
        swap |-> color_omit == omitted_rows);
    assert property (@(posedge clk) disable iff (reset)
        draw && shaded_valid && !color_kept |-> !tile_valid && !resolve_pass);
`endif
    assign tile_valid = draw ? ((visibility_pass || live_modifier) ? fragment_valid : textured ? shaded_valid && alpha_pass :
                        shade_valid && (!gouraud || rgb_valid)) : cmd_valid && cmd_op != TRIANGLE;
    assign fragment_ready = (visibility_pass || live_modifier) ? tile_ready : !shade ? 1'b1 : textured ? texture_input_ready : tile_ready && (!gouraud || rgb_valid);

    always_ff @(posedge clk)
        if (load_context) begin
            modifier_pass <= incoming_modifier;
            modifier_union <= MODIFIER_VOLUMES && modifier_or;
            receiver_pass <= MODIFIER_VOLUMES && shadow_receiver;
            seed_pass <= MODIFIER_VOLUMES && shadow_enable && (resolve || punch_through);
            visibility_pass <= TEXTURES && visibility && !incoming_modifier;
            resolve_pass <= TEXTURES && resolve && !incoming_modifier;
            sorted_pass <= TEXTURES && sorted_translucent;
            punch_pass <= TEXTURES && punch_through;
            active_fog_mode <= fog_mode;
            active_clamp <= color_clamp;
            keep_depth <= TEXTURES && material[88];
            extended_blend <= TEXTURES ? {material[89],material[87]} : 0;
            active_tag <= primitive_tag;
            triangle_color <= cmd_color;
            triangle_depth_equal <= cmd_depth_equal;
        end

    // Visibility and modifier depth tests are local to a single pixel.
    // Sample the row mask with the context so the row scan can finish
    // independently of the region walker. Leave span setup untouched.
    logic [1:0] drop_rows;
    always_ff @(posedge clk) if (load_context)
        // An odd row can consume but never supply a quad-level vote.
        // On a discarded even row keep the possible even/even anchors
        // whenever the sorted mip vote is permitted.
        drop_rows <= !TEXTURES ? 2'b00 : (visibility || incoming_modifier) ? omitted_rows :
                     resolve ? 2'b00 :
                     omitted_rows & {1'b1,!(sorted_translucent && !punch_through && material[70] && material[63])};

    logic mip_setup_valid, mip_mul, mip_y;
    logic signed [18:0] mip_left,mip_right;
    logic signed [46:0] mip_difference;
    logic winner_prefetch, winner_carried, winner_grant, winner_return;
    wire [31:0] winner_read = pixel_depth;
    logic [46:0] mip_area;
    logic signed [2:0][27:0] mip_dx, mip_dy;
    // ALWAYS sprites may lower stored depth even on a partial row. Discard
    // old bounds before testing the sprite or any later geometry.
    wire discard_rows = cmd_valid && cmd_ready && (cmd_op != TRIANGLE || (TEXTURES && !incoming_modifier && material[80]));
    fes_holly_triangle #(.VIS_PAIR(VIS_PAIR),.EXTERNAL_DEPTH(EXTERNAL_DEPTH),.TILE_OR_RESOLVE(TEXTURES)) triangle (
        .clk, .reset, .visibility_rows(visibility_pass), .drop_rows,
        .cull_mode(TEXTURES && !incoming_modifier ? material[86:85] : 2'b0),
        .discard_rows, .tri_valid(submit_triangle), .repeat_span(resident_repeat), .clip_rows(!resolve_pass), .skip_depth(resolve_pass), .span_first(resolve && !incoming_modifier ? span_first : 10'd0), .span_last_x, .tri_ready, .tri_x, .tri_y, .tri_depth,
        .wide_coordinates, .mip_mul,.mip_y,.mip_left,.mip_right,.mip_difference,.mip_setup_valid, .mip_area, .mip_dx, .mip_dy, .triangle_area,
`ifdef FES_DE25_HOLLY_FP_DEPTH
        .fragment_valid(walk_valid), .fragment_ready(walk_ready), .fragment_x(walk_x), .fragment_y(walk_y),
        .fragment_depth(), .fragment_pair(walk_pair), .fragment_depth_pair(), .fragment_weights(walk_weights)
`else
        .fragment_valid, .fragment_ready, .fragment_x, .fragment_y,
        .fragment_depth, .fragment_pair, .fragment_depth_pair, .fragment_weights
`endif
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
        wire want_mip = !incoming_modifier && !visibility && material[70] && material[63] && !material[65];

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
            .area(mip_area),.mip_mul,.mip_y,.mip_left,.mip_right,.mip_difference,.u,.v,.uv_half,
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
        // Pending positions are FIFO ordered. Snapshot the unretired prefix
        // after any simultaneous pop, so the very next sample may switch banks.
        logic [4:0] older;
        logic bank_id;
        assign retiring = older!=0;
        assign swap_ready = !retiring && !mip_pending && !geom_requested &&
            !active_material[70] && !material[70] && !caption_direct && !caption_commit;
        wire [4:0] at_swap = pending - 5'(dequeue);
        wire [4:0] continuing = older - 5'(retiring && dequeue);
        wire [4:0] older_after = swap ? at_swap : continuing;
        always_ff @(posedge clk) begin
            if(reset) begin older<=0; bank_id<=0; end
            else begin
                older <= older_after;
                if(swap) bank_id<=!bank_id;
            end
        end
        typedef struct packed {
            logic [84:0] mat;
            logic [2:0][31:0] colors,offsets;
            logic [2:0][17:0] u,v;
            logic [1:0] halves;
            logic half_pixel;
        } tex_context_t;
        tex_context_t live, saved, back;
        assign live = {active_material,colors,offsets,u,v,uv_half,half_offset};
        always_ff @(posedge clk) if(swap) saved <= live;
        // Once all older positions have entered the footprint FIFO, only
        // the texel expansion and final shade configuration remain live.
        // Match both, keeping the previous tile owner through the last pop.
        function automatic logic filter_stream(input logic [84:0] m);
            return m[62] && !m[65] && !m[69] && !m[70];
        endfunction
        logic footprint_push;
        logic [4:0] in_filter;
        // A swap loads one new bank and freezes the retiring one.
        // Compare them once, before the new bank becomes visible.
        function automatic logic share_filter(input logic [84:0] a,b);
            return filter_stream(a) && filter_stream(b) &&
                a[84:81]==b[84:81] && a[67:66]==b[67:66] &&
                a[78]==b[78] && (!a[78] || a[77:72]==b[77:72]);
        endfunction
        logic compatible;
        wire next_compatible = share_filter(active_material, material[84:0]);
        // Predecode each material at load. A VQ book occupies 2048 bytes,
        // so only bits 19:8 of its eight-byte base need incrementing.
        typedef struct packed {
            logic interpolate;
            logic [3:0] width_base,height_base;
            logic [11:0] index_page;
        } address_ctrl_t;
        address_ctrl_t active_ctrl, saved_ctrl, sampler_ctrl;
        // The mip scale and interpolation paths need the selected values
        // at the beginning of the cycle. Capture them on the owner edge.
        wire incoming_interpolate = material[64] &&
            (material[51:20]!=tri_argb[1] || material[51:20]!=tri_argb[2] ||
             tri_offset[0]!=tri_offset[1] || tri_offset[0]!=tri_offset[2]);
        wire [3:0] incoming_width = 4'd3 + {1'b0,material[57:55]};
        always_ff @(posedge clk) begin
            if (load_context) begin
                active_ctrl.interpolate <= incoming_interpolate;
                active_ctrl.width_base <= incoming_width;
                active_ctrl.height_base <= 4'd3 + {1'b0,material[54:52]};
                active_ctrl.index_page <= material[19:8]+12'd1;
            end
            if (swap) begin
                saved_ctrl <= active_ctrl;
                compatible <= next_compatible;
            end
        end
`ifdef VERILATOR
        always_ff @(posedge clk) if (!reset && retiring) begin
            assert(compatible==share_filter(saved.mat,live.mat));
            assert(!load_context);
        end
`endif
        // Before the footprint boundary, only merge draws whose sampler
        // controls and all shading inputs agree. Stage four still owns U/V.
        wire match_inputs = saved.mat == live.mat && saved.colors == live.colors &&
            saved.offsets == live.offsets && saved.halves == live.halves &&
            saved.half_pixel == live.half_pixel;
        wire join_setup = retiring && compatible && match_inputs;
        logic joined_launch;
        // Select the sampler context on the same edge as both queue counts.
        // A simultaneous push and pop leaves the filter count unchanged.
        (* altera_attribute = "-name ALLOW_REGISTER_RETIMING OFF" *) logic sampler_old;
`ifdef VERILATOR
        wire reuse_filter = retiring && compatible && in_filter>=older;
        always_ff @(posedge clk) if (!reset)
            assert(sampler_old == (retiring && !reuse_filter));
`endif
        // A compatible handoff can switch the footprint owner early.
        // share_filter guarantees the same format, indexing and layout on
        // both sides, so these controls can stay with the retiring bank.
        always_comb begin
            back = sampler_old ? saved : live;
            {back.mat[78], back.mat[70:69], back.mat[67:65], back.mat[62]} = retiring ?
                {saved.mat[78], saved.mat[70:69], saved.mat[67:65], saved.mat[62]} :
                {live.mat[78], live.mat[70:69], live.mat[67:65], live.mat[62]};
        end
        logic [4:0] sampler_scale;
        always_comb begin
            sampler_ctrl = sampler_old ? saved_ctrl : active_ctrl;
            {sampler_ctrl.interpolate,sampler_ctrl.width_base} = sampler_scale;
        end
        logic [4:0] filter_after;
        // Count both tails before the region grant. Only the choice
        // between the two sampler owners needs the swap decision.
        (* keep *) wire owner_on_swap = at_swap!=0 &&
            (!next_compatible || filter_after<at_swap);
        (* keep *) wire owner_on_hold = continuing!=0 &&
            (!compatible || filter_after<continuing);
        wire next_saved = !reset && (swap ? owner_on_swap : owner_on_hold);
        always_ff @(posedge clk) begin
            if (next_saved && !swap)
                sampler_scale <= {saved_ctrl.interpolate,saved_ctrl.width_base};
            else if (!next_saved && load_context)
                sampler_scale <= {incoming_interpolate,incoming_width};
            else
                sampler_scale <= {active_ctrl.interpolate,active_ctrl.width_base};
        end
`ifdef VERILATOR
        always_ff @(posedge clk) if (!reset)
            assert(sampler_scale == (sampler_old ?
                {saved_ctrl.interpolate,saved_ctrl.width_base} :
                {active_ctrl.interpolate,active_ctrl.width_base}));
`endif
        always_comb begin
            case ({footprint_push,dequeue && filter_stream(back.mat)})
                2'b10: filter_after = in_filter+1'b1;
                2'b01: filter_after = in_filter-1'b1;
                default: filter_after = in_filter;
            endcase
        end
        always_ff @(posedge clk) begin
            if(reset) begin
                in_filter <= 0;
                sampler_old <= 0;
            end else begin
                in_filter <= filter_after;
                sampler_old <= swap ? owner_on_swap : owner_on_hold;
            end
        end
`ifdef VERILATOR
        always_ff @(posedge clk) if (!reset && load_context) begin
            assert(depth_narrow == !(|{tri_depth[0][31:18],tri_depth[1][31:18],tri_depth[2][31:18]}));
            assert(depth_nonzero == (tri_depth[0]!=0 && tri_depth[1]!=0 && tri_depth[2]!=0));
        end
        int join_count,packed_reuse;
        always_ff @(posedge clk) if (!reset) begin
            if (joined_launch) join_count<=join_count+1;
            if (reuse_filter && (live.mat[78] || live.mat[67:66]==3)) packed_reuse<=packed_reuse+1;
        end
        final $display("JOIN early=%0d packed_reuse=%0d",join_count,packed_reuse);
        int sort_swaps,pt_swaps,held_swaps,short_swaps;
        always_ff @(posedge clk) if (!reset && swap) begin
            if (sorted_pass) sort_swaps<=sort_swaps+1;
            if (punch_pass) pt_swaps<=pt_swaps+1;
            if (!tile_ready) held_swaps<=held_swaps+1;
            if (pending<=4) short_swaps<=short_swaps+1;
        end
        final $display("OVERLAP sorted=%0d punch=%0d held=%0d short_tail=%0d",sort_swaps,pt_swaps,held_swaps,short_swaps);
        int switches,overlap_ticks,early_inputs,reused,pushed;
        always_ff @(posedge clk) begin
            if(!reset && footprint_push)
                assert(bank_fifo[read_slot+in_filter[3:0]]==(bank_id^(retiring && in_filter<older)));
            if(!reset) begin
                assert(in_filter<=pending);
                if(reuse_filter) reused<=reused+1;
                if(reuse_filter && footprint_push) pushed<=pushed+1;
            end
        end
        final $display("FILTER reused=%0d pushed=%0d",reused,pushed);
        logic bank_fifo[16];
        always_ff @(posedge clk) if(!reset) begin
            if(swap) begin
                switches<=switches+1;
                assert(!retiring && !enqueue && !fragment_valid);
            end
            if(retiring) overlap_ticks<=overlap_ticks+1;
            if(enqueue) bank_fifo[write_slot]<=bank_id;
            if(retiring && enqueue) early_inputs<=early_inputs+1;
            if(dequeue) assert(bank_fifo[read_slot]==(bank_id^retiring));
            assert(older<=pending && pending<=16);
        end
        final $display("BANK swaps=%0d overlap=%0d early=%0d",switches,overlap_ticks,early_inputs);
`endif
        assign texture_busy = pending != 0;
        // The first span owns the in-flight sampler tokens. Keep its immutable
        // material, LOD and vertex inputs while the walker starts its next span.
        assign repeat_context_ready = !mip_pending && half_offset == texture_half_offset;
        wire winner_q_mode = geom_winner && geom_vote;
        wire geom_sorted = geom_requested && !geom_winner;
`ifdef VERILATOR
        assert property (@(posedge clk) disable iff (reset)
            shade_valid && textured && geom_sorted |-> !drop_rows[0]);
`endif
        wire geom_wait_verdict = geom_requested && !(geom_voted || winner_bypass);
        wire winner_q_ready = winner_return || winner_parked;
        logic winner_parked, winner_bypass;
        logic [31:0] winner_hold;
        wire [31:0] shade_depth = winner_q_mode ? (winner_return ? winner_read : winner_hold) : fragment_depth;
`ifdef FES_DE25_HOLLY_FP_DEPTH
        wire [31:0] shade_q = fes_holly_coords::depth_fixed(shade_depth);
`else
        wire [31:0] shade_q = shade_depth;
`endif
        assign winner_prefetch = shade_valid && textured && winner_q_mode && !winner_q_ready && !pending[4];
        assign winner_carried = winner_q_mode && draw && resolve_pass;
        assign texture_input_ready = sampler_ready && !pending[4] && !geom_wait_verdict &&
                                     (!winner_q_mode || winner_q_ready);
        always_ff @(posedge clk) begin
            if (reset || load_context || (cmd_valid && cmd_ready && cmd_op != TRIANGLE)) begin
                winner_bypass<=0;
                winner_parked<=0;
            end else begin
                if (geom_requested && !geom_road && mip_setup_valid && (|mip_area[46:28])) winner_bypass<=1;
                // Bypass a returning depth directly on acceptance. Only
                // the parked bit depends on downstream backpressure.
                if (winner_return) winner_hold<=winner_read;
                if (enqueue) winner_parked<=0;
                else if (winner_return) winner_parked<=1;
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
                keep_depth == material[88] && extended_blend == {material[89],material[87]} &&
                active_material == material[84:0] && u == tri_u && v == tri_v && uv_half == tri_uv_half && depth == texture_depth &&
                active_bias == mip_d_adjust && active_fog_mode == fog_mode && active_clamp == color_clamp);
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
                    positions[write_slot] <= {fragment_x, fragment_y, shade_depth};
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
        // A single color engine owns either a textured full-divider token or
        // the untextured walker pixel. Texture address/filter and tile color
        // ownership stay where they were. A resident repeat retains its inputs.
        logic [2:1][31:0] other_colors;
        logic [2:0][31:0] offsets;
        logic [2:0][31:0] colors;
        assign colors = {other_colors, active_material[51:20]};
        always_ff @(posedge clk) if (load_context) begin
            other_colors <= tri_argb;
            offsets <= tri_offset;
        end

        logic shade_request_valid, shade_request_ready, shade_response_valid, shade_response_ready;
        logic [2:0][23:0] shade_request_weights;
        logic [63:0] shade_response_color;
        logic shared_shade_owner_tex, shared_shade_ready, shared_shade_valid, shared_shade_zero;
        logic [2:0][63:0] shared_channels;
        logic [2:0][34:0] shared_weights;
        // The extra request qualifier avoids accepting the old untextured
        // pixel again on the same edge that the walker accepts its result.
        wire untextured_shade_request = gouraud && shade_valid && !rgb_valid;
        wire shared_shade_request = shade_request_valid || untextured_shade_request;
        wire shared_shade_launch = shared_shade_ready && shared_shade_request;
        wire untextured_shade_take = rgb_valid && shade_valid && gouraud && tile_ready;
        wire shared_shade_take = shared_shade_owner_tex ? shade_response_ready : untextured_shade_take;
        for (genvar s=0; s<3; s=s+1) begin : pack_shared_shade
            assign shared_channels[s] = {back.offsets[s],back.colors[s]};
            assign shared_weights[s] = shade_request_valid ? {11'b0,shade_request_weights[s]} :
                                                            fragment_weights[s];
        end
        assign shade_request_ready = shared_shade_ready;
        assign shade_response_valid = shared_shade_valid && shared_shade_owner_tex;
        assign rgb_valid = shared_shade_valid && !shared_shade_owner_tex;
        assign untextured_argb = gouraud ? shade_response_color[31:0] : active_material[51:20];
        assign blend_fragment = textured ? !active_material[68] : active_material[64];
        assign blend_mode = {extended_blend, active_material[79], active_material[71]};
        assign always_depth = active_material[80] && !sorted_pass;
        assign gouraud = !textured && interpolate_color;
        always_ff @(posedge clk) begin
            if (reset) shared_shade_owner_tex <= 0;
            else if (shared_shade_launch) shared_shade_owner_tex <= shade_request_valid;
        end
        // A full-divider token cannot be released before its shade.
        // Overlap draws use the sampler directly. The walker still
        // needs the original 35-bit recurrence for untextured pixels.
        logic shade_rd, shade_wr;
        logic [1:0] shade_count;
        logic engine_ready, engine_valid, engine_zero;
        logic [63:0] engine_color, ordinary_color;
        logic [3:0] wait_color;
        logic color_zero;
        wire [63:0] changed_color = (shared_channels[0]^shared_channels[1]) |
                                    (shared_channels[0]^shared_channels[2]);
        wire [3:0] pairs_used;
        for (genvar n=0;n<4;n++) begin : color_pairs
            assign pairs_used[n]=|changed_color[16*n+:16];
        end
        // Preserve the original last-pair return edge. Both colour
        // halves arrive by launch+7, before the earliest UV release.
        assign shared_shade_ready = !reset && engine_ready &&
                                    (shade_count == 0 || shared_shade_take);
        assign shared_shade_valid = !reset && shade_count != 0 &&
                                    (shared_shade_owner_tex ? wait_color==0 : engine_valid);
        assign shared_shade_zero = shared_shade_owner_tex ? color_zero : engine_zero;
        assign shade_response_color = shared_shade_owner_tex ?
            (color_zero ? 64'b0 : ordinary_color) : engine_color;
        always_ff @(posedge clk) begin
            if (reset) begin
                shade_rd <= 0;
                shade_wr <= 0;
                shade_count <= 0;
                wait_color <= 0;
            end else begin
                if (shared_shade_launch) shade_wr <= !shade_wr;
                if (shared_shade_take) shade_rd <= !shade_rd;
                if (shared_shade_launch || shared_shade_take)
                    shade_count <= 2'(shared_shade_launch);
                if (shared_shade_launch && shade_request_valid) begin
                    color_zero <= !(|shade_request_weights);
                    wait_color <= (|shade_request_weights) ?
                                   4'd6 + 4'($countones(pairs_used)) : 4'd0;
                end else if (wait_color != 0) wait_color <= wait_color-1'b1;
            end
        end
        fes_holly_gouraud_shared arithmetic (
            .clk,.reset,.cancel(1'b0),.slot_in(1'b0),.slot_out(1'b0),
            .in_valid(shared_shade_launch && !shade_request_valid),.tex(1'b0),
            .out_take(untextured_shade_take),.area(triangle_area),
            .weights(fragment_weights),.channels(shared_channels),
            .in_ready(engine_ready),.out_valid(engine_valid),
            .out_zero(engine_zero),.result(engine_color)
        );
`ifdef VERILATOR
        wire ref_ready,ref_valid,ref_zero;
        wire [63:0] ref_color;
        fes_holly_gouraud_shared check_original (
            .clk,.reset,.cancel(1'b0),.slot_in(shade_wr),.slot_out(shade_rd),
            .in_valid(shared_shade_launch),.tex(shade_request_valid),
            .out_take(shared_shade_take),.area(triangle_area),
            .weights(shared_weights),.channels(shared_channels),
            .in_ready(ref_ready),.out_valid(ref_valid),
            .out_zero(ref_zero),.result(ref_color)
        );
        always_ff @(posedge clk) if(!reset) begin
            assert(shared_shade_valid==ref_valid);
            if(shared_shade_request) assert(shared_shade_ready == (ref_ready &&
                (shade_count==0 || shared_shade_take ||
                 (shade_count<2 && shared_shade_owner_tex && shade_request_valid))));
            if(ref_valid) assert({ref_zero,ref_color}=={shared_shade_zero,shade_response_color});
        end
`endif
        wire unused_shared_zero = &{1'b0,shared_shade_zero};
`ifdef VERILATOR
        wire shared_shade_pending_check = shade_count != 0;
        wire shade_consumed_check = shared_shade_take && shared_shade_valid;
        logic [1:0][63:0] shared_shade_expected_check;
        logic [1:0] shared_shade_zero_check;
        assert property (@(posedge clk) disable iff(reset) shade_count <= 2);
        assert property (@(posedge clk) disable iff(reset)
            shared_shade_pending_check && shared_shade_launch && !shade_consumed_check |->
            shared_shade_owner_tex && shade_request_valid);
        function automatic logic [7:0] check_u_lane(input logic [34:0] area,
            input logic [2:0][34:0] w, input logic [2:0][7:0] c);
            logic [34:0] remainder;
            logic [36:0] sum;
            logic [37:0] trial1,trial2;
            logic [7:0] q;
            remainder=0; q=0;
            for(int j=7;j>=0;j=j-1) begin
                sum={1'b0,remainder,1'b0};
                for(int vtx=0;vtx<3;vtx=vtx+1) if(c[vtx][j]) sum=sum+{2'b0,w[vtx]};
                trial1={1'b0,sum}-{3'b0,area};
                trial2={1'b0,sum}-{2'b0,area,1'b0};
                if(!trial2[37]) begin remainder=trial2[34:0]; q=(q<<1)+8'd2; end
                else if(!trial1[37]) begin remainder=trial1[34:0]; q=(q<<1)+8'd1; end
                else begin remainder=sum[34:0]; q=q<<1; end
            end
            return q;
        endfunction
        always_ff @(posedge clk) begin
            if (!reset) begin
                if(shared_shade_launch) begin
                    logic [25:0] sum;
                    sum={2'b0,shade_request_weights[0]}+{2'b0,shade_request_weights[1]}+
                        {2'b0,shade_request_weights[2]};
                    shared_shade_zero_check[shade_wr]<=shade_request_valid && sum==0;
                    for(int i=0;i<8;i=i+1) begin
                        logic [33:0] product_sum;
                        logic [2:0][7:0] input_color;
                        product_sum=0;
                        for(int vtx=0;vtx<3;vtx=vtx+1) begin
                            input_color[vtx]=shared_channels[vtx][8*i+:8];
                            product_sum+=34'(input_color[vtx])*34'(shade_request_weights[vtx]);
                        end
                        if(shade_request_valid) shared_shade_expected_check[shade_wr][8*i+:8]<=
                            sum==0 ? 8'd0 : 8'(product_sum/34'(sum));
                        else shared_shade_expected_check[shade_wr][8*i+:8]<=i<4 ?
                            check_u_lane(triangle_area,fragment_weights,input_color) : 8'd0;
                    end
                end
                if(shared_shade_valid) begin
                    assert(shared_shade_pending_check);
                    assert(shared_shade_zero==shared_shade_zero_check[shade_rd]);
                    assert(shade_response_color==shared_shade_expected_check[shade_rd])
                    else $fatal(1,"shared shade mismatch tex=%b expected=%h got=%h",
                                  shared_shade_owner_tex,shared_shade_expected_check[shade_rd],shade_response_color);
                end
            end
        end
        assert property (@(posedge clk) disable iff (reset)
            !(shade_request_valid && untextured_shade_request));
        assert property (@(posedge clk) disable iff (reset)
            shared_shade_pending_check |-> (!load_context || swap) &&
            !(cmd_valid && cmd_ready && cmd_op!=TRIANGLE));
        assert property (@(posedge clk) disable iff (reset)
            shared_shade_pending_check |-> $stable(shared_channels));
        assert property (@(posedge clk) disable iff (reset)
            shared_shade_take |-> shared_shade_valid);
        int unsigned gl_tex=0, gl_unt=0, gt_tex=0, gt_unt=0;
        int unsigned gs_tex=0, gs_hold=0, gs_turn=0, gs_detached=0;
        always @(posedge clk) if (!reset) begin
            if(shared_shade_launch && shade_request_valid) gl_tex++;
            if(shared_shade_launch && !shade_request_valid) gl_unt++;
            if(shade_consumed_check && shared_shade_owner_tex) gt_tex++;
            if(shade_consumed_check && !shared_shade_owner_tex) gt_unt++;
            if(shade_request_valid && !shade_request_ready) gs_tex++;
            if(shared_shade_valid && !shared_shade_take) gs_hold++;
            if(shared_shade_launch && shade_consumed_check) gs_turn++;
            if(sampler.full_owned && sampler.take_full && !shade_response_valid) gs_detached++;
        end
        final $display("SHARED_SHADE_COUNTERS %0d %0d %0d %0d %0d %0d %0d %0d",
            gl_tex,gl_unt,gt_tex,gt_unt,gs_tex,gs_hold,gs_turn,gs_detached);
`endif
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
        // Stock f9 already excludes modifier-volume lists at the region walker.
        // Match only the verified sorted full-size VQ/bilinear setup domain.
        wire lod_sorted_large = LOCAL_MIP && sorted_translucent && !punch_through &&
                        material[57:52]==6'b101101 && material[67:66]==0;
        wire lod_road = LOCAL_MIP && resolve && !incoming_modifier && road_geometry_ok &&
                        material[57:52]==6'b101101 && material[67:66]==1;
        // A 128-wide VQ triangle can have a large area or large Q even
        // with narrow XY. Use the guarded setup for both XY formats,
        // but only recenter UVs outside the original Q14 range.
        function automatic logic lod_legacy_uv(input logic signed [17:0] uv);
            return uv<18'sd32752 && uv>=-18'sd32768;
        endfunction
        wire small_uv_out = !(lod_legacy_uv(tri_u[0]) && lod_legacy_uv(tri_u[1]) &&
                              lod_legacy_uv(tri_u[2]) && lod_legacy_uv(tri_v[0]) &&
                              lod_legacy_uv(tri_v[1]) && lod_legacy_uv(tri_v[2]));
        wire lod_small_safe = lod_opaque_small && !incoming_modifier && road_geometry_ok;
        wire lod_extended = lod_road || lod_small_safe;
        wire lod_small_normalized = lod_small_safe && small_uv_out;
        wire lod_normalized = lod_road || lod_small_normalized;
        // A D=1 footprint is four levels finer in the reference renderer.
        // Keep the existing centered 128-wide VQ domain and apply this bias
        // only if the coordinate shift brings it within the voter range.
        wire lod_d1 = lod_small_normalized && mip_d_adjust==1;
        // Preserve the certified centered Q14 UV, positive Q24 and
        // narrow XY domain. Region's even-period UV rebase is unchanged.
        wire lod_vq64 = PROJECTED_VQ64_MIP && LOCAL_MIP && resolve && !sorted_translucent &&
                        !incoming_modifier && !punch_through && !wide_coordinates &&
                        road_geometry_ok && regular_bilinear && mip_d_adjust==4 &&
                        material[70:69]==2'b11 && material[67:66]==1 && !material[65] &&
                        material[64] && material[63] && material[62] &&
                        material[57:52]==6'b011011 && tri_uv_half==0 && !small_uv_out &&
                        depth_narrow && depth_nonzero;
        // Projected opaque RGB565 uses the winning depth. Sorted ARGB4444
        // and VQ ARGB1555 use the fragment's own depth. Centered 64-wide
        // textures also admit rebased UVs with up to three bits of shift.
        wire direct32 = resolve && !material[69] && material[67:66]==1 && material[57:52]==6'b010010;
        wire centered64 = resolve && (!material[69] ||
                        (PROJECTED_VQ64_MIP && (tri_uv_half!=0 || small_uv_out))) &&
                        material[67:66]==1 && material[57:52]==6'b011011;
        wire sorted128 = sorted_translucent && material[57:52]==6'b100100 &&
                         (material[69] ? material[67:66]==0 : material[67:66]==2);
        wire lod_centered = DIRECT_PROJECTED_MIP && LOCAL_MIP && !incoming_modifier &&
                            (direct32 || centered64 || (sorted128 && tri_uv_half==0)) &&
                            !punch_through && road_geometry_ok && regular_bilinear && mip_d_adjust==4 &&
                            material[70] && !material[65] && material[64] && material[63] && material[62];
        logic geom_road, geom_wide_xy, geom_centered;
        logic [2:0] first_axis_power;
        logic [1:0] geom_uv_shift;
        logic signed [17:0] geom_u_center, geom_v_center;
        // A new triangle has several cold setup clocks before DEPTH_PRODUCTS.
        // Sample the captured U and V in turn, sharing the same small reducer.
        logic [1:0] geom_uv_phase;
        wire signed [2:0][17:0] uv_axis = geom_uv_phase == 2 ? v : u;
        wire signed [17:0] uv_first = $signed(uv_axis[0]);
        wire signed [17:0] uv_second = $signed(uv_axis[1]);
        wire signed [17:0] uv_third = $signed(uv_axis[2]);
        // Compare the three signed vertices concurrently. Equal endpoints
        // are interchangeable for both the midpoint and the span.
        wire ordered = uv_first <= uv_second;
        wire first_low = uv_first < uv_third;
        wire second_low = uv_second < uv_third;
        wire signed [17:0] axis_lo = ordered && first_low ? uv_first :
                                       !ordered && second_low ? uv_second : uv_third;
        wire signed [17:0] axis_hi = ordered && !second_low ? uv_second :
                                       !ordered && !first_low ? uv_first : uv_third;
        wire signed [17:0] axis_center = 18'((19'(axis_lo)+19'(axis_hi))>>>1);
        wire [18:0] axis_span = $unsigned(19'(axis_hi)-19'(axis_lo));
        wire [1:0] axis_shift = axis_span<=19'd65502 ? 2'd0 : axis_span<=19'd131004 ? 2'd1 :
                               axis_span<=19'd262008 ? 2'd2 : 2'd3;
        wire [2:0] uv_axis_power = {1'b0,axis_shift} +
                          3'((geom_uv_phase==2) ? uv_half[1] : uv_half[0]);
        wire [2:0] common_uv_power = uv_axis_power > first_axis_power ?
                                     uv_axis_power : first_axis_power;
        // Both smaller sizes allow up to three bits of common shift.
        // Sorted 128-wide samples still require unshifted Q14.
        // The V phase only needs to know whether either encoded scale is
        // four, or (for sorted 128) whether either is nonzero.
        wire uv_scale_unsupported = first_axis_power[2] ||
            (uv_half[1] && axis_span>19'd262008) ||
            (active_material[57:55]==4 && (first_axis_power!=0 || uv_half[1] || axis_span>19'd65502));
        // Restore a common physical UV scale with the separate displacements
        // p-h_U and p-h_V. Captured sampler UV and its half bits are untouched.
        wire [1:0] centered_shift_u=geom_uv_shift-2'(uv_half[0]);
        wire [1:0] centered_shift_v=geom_uv_shift-2'(uv_half[1]);
        logic geom_requested, geom_busy, geom_valid, geom_narrow;
        logic geom_launched, geom_voted, geom_vote;
        logic [2:0][31:0] geom_q;
        logic [71:0] geom_coeff;
        logic signed [5:0] geom_exp;
        always_ff @(posedge clk) begin
            if(reset) begin geom_requested<=0; geom_small<=0; geom_winner<=0; geom_road<=0; geom_centered<=0; geom_wide_xy<=0; geom_uv_phase<=0; end
            else if(load_context) begin
                geom_small<=lod_opaque_small || (lod_centered && sorted_translucent);
                geom_road<=lod_extended || lod_centered || lod_vq64;
                geom_centered<=lod_centered;
                geom_wide_xy<=(lod_extended || lod_centered) && wide_coordinates;
                geom_uv_phase<=(lod_normalized || lod_centered) ? 2'd1 : 2'd0;
                if (!(lod_normalized || lod_centered)) begin
                    geom_u_center<=0; geom_v_center<=0; geom_uv_shift<=0;
                end
                geom_winner<=lod_opaque_small || lod_opaque_large || lod_road || (lod_centered && resolve) || lod_vq64;
                geom_requested<=lod_centered || lod_vq64 || ((lod_opaque_small || lod_opaque_large || lod_sorted_large || lod_road) &&
                    regular_bilinear && (mip_d_adjust==4 || lod_d1) &&
                    material[70:69]==2'b11 && !material[65] &&
                    material[64] && material[63] && material[62] &&
                    tri_uv_half==0 && (lod_extended || (!wide_coordinates && depth_narrow)));
                // Legacy setup is requested only if all three high Q words are zero.
                geom_q<=tri_depth;
            end else if(geom_uv_phase==1) begin
                geom_u_center<=axis_center;
                if (geom_centered) first_axis_power<=uv_axis_power;
                else geom_uv_shift<=axis_shift;
                geom_uv_phase<=2;
            end else if(geom_uv_phase==2) begin
                geom_v_center<=axis_center;
                if (geom_centered) begin
                    if (uv_scale_unsupported) geom_requested<=0;
                    else geom_uv_shift<=common_uv_power[1:0];
                end else if (active_bias==1 && axis_span<=19'd131004 && !geom_uv_shift[1]) begin
                    // p < 2 would require thresholds above eight.
                    geom_requested<=0;
                end else if (axis_shift>geom_uv_shift) geom_uv_shift<=axis_shift;
                geom_uv_phase<=0;
            end
        end
`ifdef VERILATOR
        assert property (@(posedge clk) disable iff (reset)
            geom_narrow && geom_road && geom_small && !geom_centered |->
            geom_winner && !geom_sorted && uv_half==0 &&
            (active_bias==4 || active_bias==1) && active_material[57:52]==6'b100100 &&
            active_material[67:66]==1);
        assert property (@(posedge clk) disable iff(reset)
            geom_narrow && active_bias==1 |-> geom_small && geom_road && geom_winner &&
            !geom_centered && !geom_sorted && uv_half==0 && geom_uv_shift>=2 &&
            active_material[57:52]==6'b100100 && active_material[67:66]==1);
        assert property (@(posedge clk) disable iff (reset)
            geom_narrow |-> geom_uv_phase==0 &&
            (geom_road || !(|{geom_q[0][31:18],geom_q[1][31:18],geom_q[2][31:18]})));
        assert property (@(posedge clk) disable iff(reset)
            geom_narrow && geom_centered |-> geom_road && (geom_small==geom_sorted) &&
                (geom_sorted == (active_material[57:55]==4)) &&
                (active_material[57:55]==2 || active_material[57:55]==3 ||
                 (uv_half==0 && geom_uv_shift==0)) &&
                geom_uv_shift>=2'(uv_half[0]) && geom_uv_shift>=2'(uv_half[1]));
        assert property (@(posedge clk) disable iff(reset)
            geom_centered && geom_uv_phase==2 && uv_scale_unsupported |=> !geom_requested);
`endif
        assign geom_narrow=geom_requested&&mip_setup_valid&&(geom_road||!(|mip_area[46:28]))&&(!geom_winner||!geom_launched);
        always_ff @(posedge clk) begin
            if(reset||load_context||(cmd_valid&&cmd_ready&&cmd_op!=TRIANGLE)) begin
                geom_launched<=0;geom_voted<=0;geom_vote<=0;
            end else if(geom_narrow) geom_launched<=1;
            else if(geom_launched&&!geom_busy&&!mip_pending&&!geom_voted) begin
                // Sorted fragments use their own raster Q. Only opaque
                // resolve samples through the winner-depth rendezvous.
                geom_vote<=geom_valid;
                geom_voted<=1;
            end
        end
        fes_holly_plod_setup live_geometry(.clk,.reset,.clear(load_context||(cmd_valid&&cmd_ready&&cmd_op!=TRIANGLE)),.start(geom_narrow),
            .area(mip_area),.wide_xy(geom_wide_xy),.wide_domain(geom_road),.dx(mip_dx),.dy(mip_dy),.u,.v,.q(geom_q),
            .uv_shift(geom_centered ? centered_shift_u : geom_uv_shift),
            .uv_shift_v(geom_centered ? centered_shift_v : geom_uv_shift),
            .u_center(geom_u_center),.v_center(geom_v_center),
            .busy(geom_busy),.valid(geom_valid),.exponent(geom_exp),.coeff(geom_coeff));

        // Replay only. Bind each reference result to its exact position and primitive.
        logic raw_ready, raw_valid;
        logic [31:0] raw_color;
        logic [7:0] raw_fog;
`ifdef VERILATOR
        int ii,lat,mode,fd,t,allow_at,wr,rd,fire_count,blocked,tail,contexts;
        int due[16];
        logic [39:0] value[16];
        logic [36:0] key[16];
        logic [76:0] trace_words[1048576];
        initial begin
            ii=1;lat=4;mode=0;
            void'($value$plusargs("ii=%d",ii));
            void'($value$plusargs("lat=%d",lat));
            void'($value$plusargs("mode=%d",mode));
            if(mode==0) fd=$fopen("ordered.hex","w");
            else $readmemh("ordered.hex",trace_words);
        end
        wire substitute = mode==2 || (mode==1 && resolve_pass);
        assign sampler_ready = substitute ? t>=allow_at : raw_ready;
        assign shaded_valid = substitute ? (wr!=rd && t>=due[rd[3:0]]) : raw_valid;
        assign {shaded_color,shaded_fog_alpha} = substitute ? value[rd[3:0]] : {raw_color,raw_fog};
        always @(posedge clk) begin
            t<=t+1;
            if(load_context) contexts<=contexts+1;
            if(draw && texture_busy && tri_ready) tail<=tail+1;
            if(shade_valid && textured && !texture_input_ready) blocked<=blocked+1;
            if(enqueue) begin
                key[wr[3:0]]<={active_tag,fragment_x,fragment_y};
                if(mode!=0 && trace_words[wr[19:0]][76:40] !== {active_tag,fragment_x,fragment_y})
                    $fatal(1,"sample order at %d",wr);
                value[wr[3:0]]<=trace_words[wr[19:0]][39:0];
                due[wr[3:0]]<=t+lat;
                if(substitute) begin allow_at<=t+ii; fire_count<=fire_count+1; end
                wr<=wr+1;
            end
            if(dequeue) begin
                if(mode==0) $fdisplay(fd,"%h",{key[rd[3:0]],raw_color,raw_fog});
                else if(trace_words[rd[19:0]][39:0] !== {shaded_color,shaded_fog_alpha}) $fatal(1,"color %d",rd);
                rd<=rd+1;
            end
        end
        final $display("FLOW samples=%0d retired=%0d synthetic=%0d blocked=%0d tail=%0d contexts=%0d",wr,rd,fire_count,blocked,tail,contexts);
`else
        wire substitute = 1'b0;
        assign sampler_ready = raw_ready;
        assign shaded_valid = raw_valid;
        assign {shaded_color,shaded_fog_alpha} = {raw_color,raw_fog};
`endif
        // A repeat or swap always has texture work in flight. When idle,
        // ordinary tile acceptance alone starts a fresh sampler context.
        // Keep the live modifier roster out of the depth backpressure path.
        wire clear_geometry = cmd_valid && cmd_op == TRIANGLE && !draw &&
                              tile_ready && mip_metric_ready && depth_admit;
`ifdef VERILATOR
        assert property (@(posedge clk) disable iff (reset)
            clear_geometry == (load_context && !swap));
`endif
        fes_holly_texture #(.TOKEN_MIP(LOCAL_MIP),.DIRECT_MIP_TRANSPORT(DIRECT_PROJECTED_MIP),.PROJECTED_VQ64_MIP(PROJECTED_VQ64_MIP)) sampler (
            .perspective_dividing, .clk, .reset, .invalidate_all(texture_invalidate),
            .write_valid(texture_write), .write_word(texture_write_word), .write_span(texture_write_span),
            .fragment_valid(!substitute && shade_valid && textured && !pending[4] && !geom_wait_verdict &&
                            (!winner_q_mode || winner_q_ready)),
            .fragment_ready(raw_ready), .weights(fragment_weights),
            .palette_wstrb, .palette_word, .palette_data, .palette_format,
            .interpolate_shade(sampler_ctrl.interpolate),
            .width_base(sampler_ctrl.width_base), .height_base(sampler_ctrl.height_base),
            .vq_index_page(sampler_ctrl.index_page),
            .shade_instruction(back.mat[84:83]),
            .ignore_texture_alpha(back.mat[82]), .ignore_vertex_alpha(back.mat[81]),
            .indexed_texture(back.mat[78]), .palette_bank(back.mat[77:72]),
            .bank_id,.join_setup,.joined_launch,.retiring(sampler_old),.footprint_push,.front_u(u),.front_v(v),.depth, .u(back.u), .v(back.v), .uv_half(back.halves), .texture_format(back.mat[67:66]), .linear_texture(back.mat[65]),
            .vq(back.mat[69]), .mipmapped(back.mat[70]),
            .mip_drop, .mip_pending, .project_q(shade_q), .project_parity({fragment_y[0],fragment_x[0]}),
            .project_quad({fragment_y[4:1],fragment_x[4:1]}),.geom_sorted,
            .geom_mate(geom_winner || geom_sorted), .geom_wait(geom_busy||(geom_launched&&!geom_voted)),
            .geom_enable(geom_vote),.geom_track(geom_winner ? winner_q_mode : geom_requested),.geom_clear(clear_geometry),
            .geom_small,.geom_coeff,.geom_exp,.geom_road,.geom_u_center,.geom_v_center,
            // Signed p-4 for D=1 and p for D=4. In both cases the two
            // low bits are the physical shift used for the centered UVs.
            .geom_uv_shift($signed({active_bias==1,geom_uv_shift})),
            .material(back.mat[62:0]), .packed_gouraud(back.mat[64]),
            .vertex_colors(back.colors), .vertex_offsets(back.offsets), .half_offset(back.half_pixel),
            .ordinary_color,.shade_request_valid,.shade_request_ready,.shade_request_weights,
            .shade_response_ready,.shade_response_valid,.shade_response_color,
        .dual_enable,.second_ready,.second_valid,.second_address,
            .read_valid(texture_valid), .read_ready(texture_ready),
            .read_address(texture_address), .read_data(texture_data), .texture_offer, .offer_tag,
            .caption_direct,.caption_req_ready,.caption_req_fire,.caption_req_x,.caption_req_y,
            .caption_result_valid,.caption_result_u,.caption_result_v,.caption_result_ready,
            .color_valid(raw_valid), .color_ready(draw && draw_ready), .color(raw_color), .fog_alpha(raw_fog)
        );
    end else begin : opaque_only
        assign {winner_prefetch,winner_carried} = 2'b0;
        wire unused_winner = &{1'b0,winner_grant,winner_return,winner_read};
        assign mip_metric_ready = 1'b1;
        assign {mip_mul,mip_y,mip_left,mip_right}='0;
        assign {caption_req_fire,caption_req_x,caption_req_y,caption_result_ready}='0;
        assign swap_ready=0;
        assign retiring=0;
        assign repeat_context_ready = 1'b0;
        assign perspective_dividing = 0;
        logic unused;
        assign unused = &{1'b0, depth_narrow, depth_nonzero, extended_blend, palette_wstrb, palette_word, palette_data, palette_format,
                            texture_depth, fragment_weights, triangle_area, tri_argb, tri_offset, tri_u, tri_v, tri_uv_half, material, texture_half_offset,
                          regular_bilinear, mip_d_adjust, mip_setup_valid, mip_area, mip_dx, mip_dy, mip_difference,
                          texture_ready, texture_data, texture_invalidate, texture_write, texture_write_word, texture_write_span};
        assign {second_valid,second_address}=0;
        assign {untextured_argb, shaded_fog_alpha, blend_mode, always_depth, blend_fragment, gouraud, rgb_valid, textured, shaded_valid, shaded_color, texture_valid, texture_address,
                texture_busy, texture_input_ready, shaded_x, shaded_y, shaded_depth} = '0;
    end

    // Tile blend, fog and shadow controls belong to the oldest position.
    typedef struct packed {
        logic [26:0] tag;
        logic [15:0] rgb;
        logic equal, keep, blend, force_depth;
        logic [3:0] blend_op;
        logic [1:0] fog;
        logic clamp_rgb, seed, receiver;
    } output_context_t;
    output_context_t current_out, saved_out, tile_out;
    assign current_out = {active_tag,triangle_color,triangle_depth_equal,keep_depth,
        blend_fragment,always_depth,blend_mode,active_fog_mode,active_clamp,seed_pass,receiver_pass};
    always_ff @(posedge clk) if(swap) saved_out <= current_out;
    assign tile_out = retiring ? saved_out : current_out;

    // The limit is frame state. The enable belongs to the retiring
    // polygon, which may still be shading when a new one is accepted.
    wire [31:0] fragment_argb = textured ?
        {punch_pass ? 8'hff : shaded_color[31:24], shaded_color[23:0]} : untextured_argb;
    wire [23:0] bounded_rgb;
    if (TEXTURES) begin : shade_clamp
        for (genvar c = 0; c < 3; ++c) begin : channel
            wire [7:0] value = fragment_argb[8*c+:8];
            wire [7:0] lo = clamp_min_rgb[8*c+:8];
            wire [7:0] hi = clamp_max_rgb[8*c+:8];
            assign bounded_rgb[8*c+:8] = !tile_out.clamp_rgb ? value :
                value < lo ? lo : value > hi ? hi : value;
        end
    end else begin : no_shading
        assign bounded_rgb = fragment_argb[23:0];
        wire unused_limit = &{1'b0,clamp_min_rgb,clamp_max_rgb};
    end

    fes_holly_tile #(.BLENDING(TEXTURES), .DEPTH_PLANE(0), .TAG_LANES(TAG_LANES), .VIS_PAIR(VIS_PAIR), .MODIFIER_VOLUMES(MODIFIER_VOLUMES)) tile_buffer (
        .clk, .reset, .dither, .argb1555, .fb_alpha_threshold, .cmd_valid(tile_valid), .cmd_ready(tile_ready),
        .draw_fast, .draw_address, .draw_ready,
        .cmd_op(draw ? (draw_fast ? 2'd3 : TRIANGLE) : cmd_op),
        .prefetch_depth(winner_prefetch), .carried_depth(winner_carried), .prefetch_address({fragment_y,fragment_x}),
        .prefetch_grant(winner_grant),.prefetch_return(winner_return),
        .visibility(visibility_pass), .primitive_tag(tile_out.tag), .tag_read, .tag_address, .tag_data,
        .cmd_visibility_pair(draw && visibility_pass && fragment_pair), .cmd_depth_pair(fragment_depth_pair),
        .cmd_x(draw ? draw_address[4:0] : cmd_x),
        .cmd_y(draw ? draw_address[9:5] : cmd_y),
        .cmd_color(draw ? tile_out.rgb : cmd_color),
        .cmd_depth_equal(draw && (tile_out.equal || sorted_pass || punch_pass)),
        .cmd_keep_depth(draw && (sorted_pass || tile_out.keep)),
        .cmd_blend(draw && tile_out.blend && !punch_pass),
        .cmd_blend_mode(tile_out.blend_op), .cmd_depth_always(draw && tile_out.force_depth),
        .cmd_argb(draw ? {fragment_argb[31:24],bounded_rgb} : clear_argb),
        .cmd_fog_mode(tile_out.fog), .cmd_fog_alpha(textured ? shaded_fog_alpha : 8'd0),
        .fog_rgb, .vertex_fog_rgb, .fog_density,
        .fog_table_wstrb, .fog_table_data, .fog_table_word,
        .cmd_depth(draw ? (textured && !visibility_pass && !live_modifier ? shaded_depth : fragment_depth) : clear_depth), .cmd_dx(32'sd0), .cmd_dy(32'sd0),
        .draw_bank, .drain_bank, .drain_read, .drain_address,
        .pixel_valid, .pixel_ready, .pixel_color, .pixel_rgb, .pixel_depth,
        .modifier_fragment(draw && live_modifier), .modifier_or(modifier_union),
        .shadow_seed(draw && tile_out.seed && !live_modifier), .shadow_receiver(tile_out.receiver),
        .shadow_command_valid(shadow_admit && shadow_command_valid), .shadow_command,
        .shadow_scale, .shadow_command_ready(tile_shadow_ready)
    );
endmodule

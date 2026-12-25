module fes_holly_frame #(
    parameter int TILES_X = 20,
    parameter int TILES_Y = 15,
    parameter bit MODIFIER_VOLUMES = 0,
    parameter bit CAPTION_ENABLE = 0,
    parameter bit CAPTION_VQ_ENABLE = 0,
    parameter bit DIRECT_PROJECTED_MIP = 0, PROJECTED_VQ64_MIP = 0,
    parameter bit COMBINE_ISP_WRITES = 0
) (
    output logic perspective_dividing,
    input  logic clk, reset, ta_reset, isp_reset, list_init, start,
    input  logic row_pending, single_word_grant, bin_unretired,
    input  logic [1:0] discard_parity,
    input  logic [3:0] render_context,
    input  logic ta_valid, ta_last,
    output logic ta_ready,
    input  logic [31:0] ta_data,
    output logic [4:0] list_done,
`ifdef FES_DC_LEAN_TELEMETRY
    output logic pt_eol_accept,
    output logic [2:0] profile_raster,
    output logic profile_region_port,
    output logic [2:0] profile_bin,
`endif
    output logic parameter_progress,
    output logic [23:0] itp, next_opb,
    input logic reg_valid,
    input logic [6:0] reg_word,
    input logic [31:0] reg_data,
    input logic [3:0] palette_wstrb,
    input logic [9:0] palette_word,
    input logic [31:0] palette_data,
    input logic [1:0] fog_table_wstrb,
    input logic [6:0] fog_table_word,
    input logic [15:0] fog_table_data,
    output logic scene_valid, scene_write,
    output logic [22:0] scene_address,
    output logic [31:0] scene_wdata,
    output logic [511:0] scene_pack_data,
    output logic [15:0] scene_pack_mask,
    input logic [7:0] opb_external_write_pages,
    input logic scene_ready,
    input logic [31:0] scene_rdata,
    input logic region_line_available, region_snoop, region_offer, texture_offer,
    input logic [22:4] region_line_tag,
    input logic [17:0] region_snoop_line,
    output logic [19:0] primitive_count,
    output logic frame_begin, frame_valid, frame_done, fault,
    output logic [4:0] trace_bin,
    input  logic frame_ready, texture_half_offset, texture_invalidate, texture_write,
    input  logic [24:2] texture_write_word,
    input  logic [2:0] texture_write_span,
    input logic dual_enable, second_ready,
    output logic second_valid,
    output logic [28:0] second_address,
    output logic texture_valid,
    input  logic texture_ready,
    output logic [28:0] texture_address,
    input  logic [255:0] texture_data,
    output logic [9:0] frame_x,
    output logic [8:0] frame_y,
    output logic [23:0] frame_rgb,
    output logic [15:0] frame_color
);
    typedef enum logic [2:0] {COLLECT, REGIONS, CLEAR_TILE, POSITION, BOUNDS, ISSUE, FINISH, CAPTION_WAIT} state_t;
    state_t state;
    logic start_pending, init_pending, reset_lists, frame_fault, list_queue_fault, ta_fault;
    logic bin_owner, scene_cancelled;
    logic abort_pending, raster_flush, raster_done, cache_read_valid, texture_held;
    logic submit_has_packets, defer_list_clear;
    logic [22:0] submit_isp_base, submit_ol_base;
    logic ta_idle, decoder_ready, decoder_valid;
    logic [268:0] stored;
    logic depth_narrow, depth_nonzero;
    logic [2:0][23:0] texture_depth;
    logic [2:1][31:0] stored_argb;
    logic [2:0][31:0] stored_offset;
    logic [107:0] stored_uv;
    logic [1:0] stored_uv_half;
    logic regular_bilinear;
    logic [89:0] stored_material;
    logic [3:0] pending_render_context;
    logic [19:0] counts [8];
    logic [5:0] tile_x, tile_y;
    logic draw_bank, drain_bank, draining, reads_done;
    logic [4:0] drain_x;
    logic [3:0] drain_y;
    logic [9:0] read_address, output_address;
    logic drain_read;
    wire bank_conflict = draining && draw_bank == drain_bank;
    wire seal_tile = state == REGIONS && write_tile && tile_cmd_ready && !draining;
    typedef struct packed {
        logic [22:0] ol_base, ol_limit, isp_base, isp_limit, opb_init;
        logic [5:0] clip_x, clip_y;
        logic [20:0] alloc;
    } allocation_t;
    allocation_t programmed, pending;
    logic [22:0] region_base, pending_region;
    logic [26:0] background_tag, pending_background_tag;
    logic [31:0] background_depth, pending_background_depth;
    logic [2:0] submit_context, active_context;
    typedef struct packed {
        logic dither, argb1555;
        logic [7:0] alpha_threshold;
    } output_format_t;
    output_format_t output_format, pending_format, active_format;
    logic feed_presort, pending_feed_presort;
    logic [4:0] texture_stride, pending_texture_stride;
    logic six_words,pending_six,continuation,continue_pending;
    logic [7:0] alpha_ref, pending_alpha_ref, active_alpha_ref;
    logic [23:0] fog_rgb, pending_fog_rgb, active_fog_rgb;
    logic [23:0] vertex_fog_rgb, pending_vertex_fog_rgb, active_vertex_fog_rgb;
    logic [1:0] palette_format, pending_palette_format, active_palette_format;
    logic [15:0] fog_density, pending_fog_density, active_fog_density;
    logic [1:0] fog_mode;
    logic color_clamp;
    logic [23:0] clamp_max_rgb, pending_clamp_max_rgb, active_clamp_max_rgb;
    logic [23:0] clamp_min_rgb, pending_clamp_min_rgb, active_clamp_min_rgb;
    logic clamp_alpha_zero, clamp_alpha_full, pending_clamp_supported, active_clamp_supported;
    logic [3:0] mip_d_adjust;
    logic punch_through;
    logic strip_valid, strip_ready, textured, shadow, bin_idle, bin_fault, bin_valid, bin_write;
    logic [2:0] list,read_vertex,read_field;
    logic [3:0] strip_size;
    logic [7:0][15:0] vx,vy;
    logic [7:0] finite_vertex;
    logic [1:0] user_clip_mode;
    logic [5:0] user_xmin, user_xmax;
    logic [3:0] user_ymin, user_ymax;
    logic [31:0] isp,tsp,tcw,vertex_word;
    logic [22:0] bin_address,region_address,walk_address;
    logic [1:0] omitted_rows;
    // A terminating header at a known step proves that all traversed
    // headers and pointers fit within the base page. Repeated and skipped
    // tiles still step by exactly five or six words. Keep both page bits
    // until this read succeeds. A missing terminator proves nothing.
    localparam int GRID_ENTRIES = TILES_X*TILES_Y;
    wire [20:0] region_span = pending_six ? 21'(24*GRID_ENTRIES) : 21'(20*GRID_ENTRIES);
    wire [20:0] region_end = {1'b0,pending_region[19:0]} + region_span;
    logic [22:0] probe_address;
    logic probe_check, probe_tail, probe_fits;
    logic tail_seen;
    assign region_address = probe_tail ? probe_address : walk_address;
    logic region_valid,clear_tile,draw,write_tile,region_done,region_fault,accepted;
    logic [2:0] x_below, x_above, y_below, y_above;
    logic stored_wide, tile_wide;
    logic outside_tile;
    logic signed [2:0][27:0] local_x, local_y;
    logic signed [2:0][25:0] tile_vertex_x, tile_vertex_y;
    logic tile_cmd_valid, tile_cmd_ready, tile_pixel_valid, tile_pixel_ready;
    logic [1:0] tile_cmd;
    logic [31:0] unused_pixel_depth;
    logic visibility, resolve, sorted_translucent, repeat_decoded;
`ifdef FES_DE25_HOLLY_FP_DEPTH
    logic [3:0] depth_read_address;
    logic [31:0] depth_read_data;
    logic depth_background,depth_clipped,depth_offer,depth_present;
`endif
    logic [31:0] clear_argb, clear_depth;
    logic [26:0] primitive_tag;
    logic tag_read;
    logic [9:0] tag_address, span_first;
    logic [4:0] span_last_x;
    logic [3:0][27:0] tag_data;
    logic modifier_header_valid, modifier_list_end, modifier_record_valid, bin_parameter_write;
    logic [31:0] modifier_header_isp;
    logic [1:0] modifier_header_clip;
    logic [22:0] modifier_record_address;
    logic shadow_roster_valid, shadow_lookup_en, shadow_lookup_valid, shadow_lookup_exclude;
    logic [5:0] shadow_scope_count;
    logic [4:0] shadow_lookup_index;
    logic [22:0] shadow_lookup_start, shadow_lookup_end;
    logic modifier_draw, modifier_or, shadow_receiver, shadow_command_valid, shadow_command_ready;
    logic [1:0] shadow_command;
    logic [8:0] shadow_scale, pending_shadow_scale, active_shadow_scale;
    logic [2:0] bin_write_context;
    logic bin_write_parameter;
    wire shadow_frame = MODIFIER_VOLUMES && shadow_roster_valid && active_shadow_scale[8];

`ifdef FES_DC_LEAN_TELEMETRY
    // These are occupancy counters and can overlap with texture/divider stalls.
    assign profile_raster = {bank_conflict || (state == FINISH && draining),
                             !tile_cmd_ready, region_valid && !(deliver_region || local_region)};
`endif

    assign continuation = reg_valid && reg_word == 7'h58 && reg_data[31];
    // The BIOS alternates parameter banks. Keep same-context submissions
    // behind rasterization, including a pending initialization of that bank.
    wire list_pending = init_pending || continue_pending;
    wire [2:0] init_context = init_pending ? pending.isp_base[22:20] : submit_context;
    assign reset_lists = bin_idle && list_pending &&
                         (state == COLLECT || init_context != active_context);
    wire collect_words = (state == COLLECT || submit_context != active_context) &&
                         bin_idle && !list_pending && !list_init && !continuation &&
                         !(start_pending && ta_idle);
    // Identify the physical 4 MiB half of the context that actually reached
    // binning. The programmed ISP base can be an unrelated pending context.
    assign trace_bin = {reset_lists && continue_pending && !ta_reset,
                        reset_lists && init_pending && !ta_reset,
                        init_context[2], submit_context[2], strip_ready && !ta_reset};
    // A repeat LIST_INIT can reopen a populated context without replacing
    // it. Keep the existing OPB heads until a new packet starts replacing
    // the submission, and hold its first word until the clear completes.
    wire keep_submitted = submit_has_packets && pending.isp_base == submit_isp_base &&
                          pending.ol_base == submit_ol_base;
    wire start_deferred_clear = defer_list_clear && ta_valid && collect_words && !ta_reset;
    wire fresh_submission = (reset_lists && init_pending && !keep_submitted) || start_deferred_clear;
    wire continued_submission = reset_lists && continue_pending;
    assign decoder_valid = ta_valid && collect_words && !defer_list_clear;
    assign ta_ready = decoder_ready && collect_words && !defer_list_clear;
    assign fault = ta_fault || bin_fault || region_fault || frame_fault || list_queue_fault;

    // A snoop can make the cache issue another miss immediately after its
    // previous read is acknowledged. Only carry a request across the reset
    // boundary if VALID was already offered and the external port stalled.
    wire aborting = isp_reset || abort_pending || raster_flush;
    wire allow_texture = !aborting || texture_held;
    assign texture_valid = cache_read_valid && allow_texture;
    always_ff @(posedge clk) begin
        if (reset) begin
            texture_held <= 0;
            abort_pending <= 0;
            raster_flush <= 0;
        end else begin
            texture_held <= texture_valid && !texture_ready;
            if (isp_reset) abort_pending <= 1;
            else if (raster_flush && !row_pending && !(scene_valid && !bin_owner))
                abort_pending <= 0;
            raster_flush <= (isp_reset || abort_pending) && (!texture_valid || texture_ready) && (!second_valid || second_ready);
        end
    end
    assign frame_done = raster_done && !isp_reset;
    // Packet idle is independent of reset so it cannot gate the packet store.
    assign frame_begin = !reset && !ta_reset && !aborting && state == COLLECT && start_pending && ta_idle && bin_idle &&
                         !reset_lists && !list_init && !continuation;
    assign primitive_count = counts[state == COLLECT ? pending_render_context[2:0] : active_context];

    // Latch each scene-memory transaction until acknowledged. Alternate owners
    // on contention. Keep an issued request stable even if its consumer resets.
    logic [31:0] bin_wdata;
    logic parameter_tail;
    logic [15:0] collecting;
    logic [511:0] partial_data;
    logic posted_line;
    wire gathering = COMBINE_ISP_WRITES && |collecting;
    // A region hit may retire while the binner owns the external port. An
    // outstanding write to this physical beat must reach the snoop first.
    logic region_hit, lookup_known;
    logic [31:0] cached_word;
    wire bin_writing_line = scene_valid && bin_owner && scene_write &&
                            scene_address[21:6] == region_address[21:6];
    // Acknowledge and fill on the bus edge. Hold the walker for one cycle
    // while the external word crosses the register, without reissuing it.
    logic region_return;
    logic [31:0] region_return_word;
    wire region_active = (region_valid || probe_tail) && !probe_check && !aborting && !region_return;
    wire local_region = region_active && region_line_available && region_hit && !gathering &&
                        (!scene_valid || bin_owner) && !bin_writing_line;
    wire request_region = region_active && !local_region && (lookup_known || !region_line_available);
`ifdef FES_DC_LEAN_TELEMETRY
    assign profile_region_port = scene_valid && !bin_owner && !scene_cancelled && !aborting;
`endif
    wire external_region = scene_valid && scene_ready && !bin_owner && !scene_cancelled && !aborting;
    always_ff @(posedge clk) begin
        region_return <= !reset && external_region;
        if (external_region) region_return_word <= scene_rdata;
    end
    wire deliver_region = region_return && !aborting;
    wire [31:0] region_word = region_return ? region_return_word : cached_word;
    always_ff @(posedge clk) begin
        if (reset || aborting) begin
            probe_check <= 0;
            probe_tail <= 0;
        end else if (frame_begin) begin
            probe_check <= MODIFIER_VOLUMES && region_line_available && pending_shadow_scale[8] &&
                           pending_region[1:0] == 0 && pending_region[22:20] != 7;
            probe_fits <= region_end <= 21'h100000;
            probe_address <= pending_region + (pending_six ? 23'(24*(GRID_ENTRIES-1)) :
                                                            23'(20*(GRID_ENTRIES-1)));
            probe_tail <= 0;
        end else begin
            probe_check <= 0;
            if (probe_check)
                probe_tail <= probe_fits && shadow_frame;
            else if (deliver_region || local_region)
                probe_tail <= 0;
        end
    end
    assign tail_seen = probe_tail && (deliver_region || local_region) && region_word[31];
    fes_holly_region_line region_line (
        .clk, .reset(reset || isp_reset || !region_line_available),
        .fill((external_region || region_offer) && region_line_available),
        .fill_line(region_offer ? region_line_tag : scene_address[22:4]),
        .fill_data(texture_data), .snoop(region_snoop), .snoop_line(region_snoop_line),
        .read_address(region_address[22:2]), .advance(local_region || deliver_region), .hit(region_hit), .known(lookup_known), .data(cached_word)
    );
    wire choose_bin = bin_valid && !ta_reset && (gathering || !request_region || !bin_owner);
    // APPEND always advances to a single adjacent terminator. Keep the
    // terminator as the retirement fence. Never gather across a line.
    logic opb_append;
    // A non-final ISP line can release the binner at launch. While it
    // drains, fill the next line, stopping before its launch word.
    // The aligned 64-byte bank window maps to one aligned 128-byte
    // physical window. No burst can cross a bank or a 4 KiB boundary.
    wire pack_end = (bin_parameter_write ? &bin_address[5:2] : &bin_address[3:2]) ||
                    (bin_parameter_write ? parameter_tail : !opb_append);
    wire pack_word = COMBINE_ISP_WRITES && choose_bin &&
                     (bin_parameter_write || opb_append || gathering) && bin_address[1:0] == 0 &&
                     (!scene_valid || (posted_line && !scene_cancelled && !pack_end));
    wire post_line = pack_word && pack_end && bin_parameter_write && !parameter_tail;
    wire bin_buffered = pack_word && (!pack_end || post_line);
    wire bin_completed = scene_valid && scene_ready && bin_owner && !scene_cancelled && !ta_reset && !posted_line;
    if (COMBINE_ISP_WRITES) begin : isp_pack
        always_ff @(posedge clk) begin
            if (reset || ta_reset || (pack_word && pack_end))
                collecting <= 0;
            else if (pack_word) begin
                partial_data[32*bin_address[5:2] +: 32] <= bin_wdata;
                collecting[bin_address[5:2]] <= 1;
            end
            if (reset || (scene_valid && scene_ready)) begin
                scene_pack_mask <= 0;
                posted_line <= 0;
            end else if (pack_word && pack_end) begin
                scene_pack_data <= partial_data;
                scene_pack_data[32*bin_address[5:2] +: 32] <= bin_wdata;
                scene_pack_mask <= collecting | (16'b1 << bin_address[5:2]);
                posted_line <= post_line;
            end
        end
`ifdef VERILATOR
        logic [22:6] pack_line;
        always_ff @(posedge clk) if (pack_word) pack_line <= bin_address[22:6];
        assert property (@(posedge clk) disable iff (reset || ta_reset)
            gathering |-> bin_valid && bin_address[22:6] == pack_line &&
                          !collecting[bin_address[5:2]]);
        assert property (@(posedge clk) disable iff (reset || ta_reset)
            (gathering || (|scene_pack_mask && !scene_cancelled)) |-> !frame_begin && !(|list_done));
        assert property (@(posedge clk) disable iff (reset)
            scene_valid && !scene_ready |=> $stable({scene_pack_mask, scene_pack_data}));
        assert property (@(posedge clk) disable iff (reset)
            post_line |-> !scene_valid && !parameter_tail && bin_parameter_write);
`endif
    end else begin : scalar_scene
        assign collecting = 0;
        assign posted_line = 0;
        assign scene_pack_mask = 0;
        assign scene_pack_data = 0;
    end
    always_ff @(posedge clk) begin
        if (reset) begin
            scene_valid <= 0;
            bin_owner <= 0;
            scene_cancelled <= 0;
            bin_write_context <= 0;
            bin_write_parameter <= 0;
        end else if (!scene_valid) begin
            if ((!bin_buffered || post_line) && (choose_bin || (request_region && !gathering))) begin
                scene_valid <= 1;
                bin_owner <= choose_bin;
                scene_cancelled <= 0;
                scene_address <= choose_bin ? bin_address : region_address;
                scene_write <= choose_bin && bin_write;
                scene_wdata <= bin_wdata;
                if (choose_bin) begin
                    bin_write_context <= submit_context;
                    bin_write_parameter <= bin_parameter_write;
                end
            end
        end else begin
            if ((ta_reset && bin_owner) || (isp_reset && !bin_owner)) scene_cancelled <= 1;
            if (scene_ready) scene_valid <= 0;
        end
    end
    fes_holly_ta #(.TILE_BOUNDS_ONLY(1'b1),.MODIFIER_VOLUMES(MODIFIER_VOLUMES)) decoder (
        .clk,.reset(reset || ta_reset),.new_list(reset_lists),.valid(decoder_valid),.last(ta_last),
        .ready(decoder_ready),.idle(ta_idle),.data(ta_data),.strip_valid,.strip_ready,
        .strip_size,.list,.textured,.shadow,.read_vertex,.read_field,.vertex_word,.isp,.tsp,.tcw,.vx,.vy,.finite_vertex,
        .modifier_header_valid,.modifier_list_end,.modifier_header_isp,.modifier_header_clip,
`ifdef FES_DC_LEAN_TELEMETRY
        .pt_eol_accept,
`endif
        .user_clip_mode,.user_xmin,.user_xmax,.user_ymin,.user_ymax,.list_done,.fault(ta_fault)
    );
    `ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset)
        bin_unretired |-> !frame_begin && !reset_lists && !strip_ready &&
                          !modifier_record_valid && !(|list_done));
`endif
    fes_holly_bin binning (
        .write_fence(bin_unretired),
        .clk,.reset(reset || ta_reset),.opb_external_write_pages,
        .init(fresh_submission),.continuation(continued_submission),
        .ol_base(pending.ol_base), .ol_limit(pending.ol_limit), .isp_base(pending.isp_base),
        .isp_limit(pending.isp_limit), .opb_init(pending.opb_init), .clip_x(pending.clip_x),
        .clip_y(pending.clip_y), .alloc(pending.alloc),.strip_valid,.strip_ready,.strip_size,.list,.textured,.shadow,
        .read_vertex,.read_field,.vertex_word,.isp,.tsp,.tcw,.vx,.vy,.finite_vertex,
        .user_clip_mode,.user_xmin,.user_xmax,.user_ymin,.user_ymax,.idle(bin_idle),.fault(bin_fault),
        .progress(parameter_progress),.itp,.next_opb,.valid(bin_valid),.write(bin_write),.address(bin_address),
        .wdata(bin_wdata),.ready(bin_buffered || bin_completed),.rdata(scene_rdata),
`ifdef FES_DC_LEAN_TELEMETRY
        .profile_bin,
`endif
        .modifier_record_valid,.modifier_record_address,.parameter_write_port(bin_parameter_write),
        .parameter_tail, .opb_append
    );
    function automatic logic [7:0] dependent_page_span(input logic [2:0] first, last);
        for (int i=0;i<8;i++)
            dependent_page_span[i] = (3'(i)>=first && 3'(i)<=last) || (3'(i)<=first && 3'(i)>=last);
    endfunction
    if (MODIFIER_VOLUMES) begin : modifiers
        // OPB can grow in either direction and use the independently set
        // overflow-block base. Bind the conservative programmed envelope.
        wire [7:0] producer_pages = dependent_page_span(pending.isp_base[22:20],pending.isp_limit[22:20]) |
            dependent_page_span(pending.ol_base[22:20],pending.ol_limit[22:20]) |
            dependent_page_span(pending.opb_init[22:20],pending.ol_limit[22:20]);
        // Even a long repeated-tile region array stays covered up to the
        // next page. Wider unbounded lists are not this diagnostic gate.
        wire [7:0] region_pages = (8'd1 << pending_region[22:20]) |
            (pending_region[22:20]!=7 ? (8'd2 << pending_region[22:20]) : 8'd0);
        // Only a non-posted scene can retire a saved write. A posted
        // line can drain while the binner supplies the next word. Use
        // the registered scene state for payload selection and keep
        // the actual acceptance pulse as the sole write qualifier.
        wire bin_from_scene = scene_valid && !posted_line;
        fes_holly_modifier_roster roster (
            .clk,.reset,.producer_reset(ta_reset),
            .producer_context(reset_lists ? init_context : submit_context),.producer_fresh(fresh_submission),
            .producer_continue(continued_submission),.producer_fault(ta_fault || bin_fault || list_queue_fault),
            .producer_dep_pages(producer_pages),.external_write_pages(opb_external_write_pages),
            // Only a word-port grant can designate a spare word. A short
            // framebuffer row still invalidates its whole page.
            .external_single_word(texture_write && texture_write_word[24] && single_word_grant &&
                                  texture_write_span == 0),
            .external_word(texture_write_word[22:2]),
            .bin_write_valid(bin_buffered || (bin_completed && scene_write)),
            .bin_write_context(bin_from_scene ? bin_write_context : submit_context),
            .bin_write_address(bin_from_scene ? scene_address : bin_address),
            .bin_write_parameter(bin_from_scene ? bin_write_parameter : bin_parameter_write),
            .modifier_header_valid,.modifier_list_end,.modifier_header_isp,.modifier_header_clip,
            .modifier_record_valid,.modifier_record_address,
            .render_start(frame_begin),.render_stop(isp_reset || raster_flush || raster_done),
            .render_context(pending_render_context[2:0]),.render_dep_pages(region_pages),.tail_seen,
            .lookup_en(shadow_lookup_en),.lookup_index(shadow_lookup_index),.render_valid(shadow_roster_valid),
            .render_scope_count(shadow_scope_count),.lookup_valid(shadow_lookup_valid),
            .lookup_start(shadow_lookup_start),.lookup_end(shadow_lookup_end),.lookup_exclude(shadow_lookup_exclude)
        );
`ifdef VERILATOR
        logic shadow_begin_log;
        always_ff @(posedge clk) begin
            shadow_begin_log <= frame_begin;
            if (!reset && shadow_begin_log)
                $display("Holly shadow begin roster=%0d scopes=%0d scale=%03x",shadow_roster_valid,shadow_scope_count,active_shadow_scale);
        end
`endif
    end else begin : no_modifiers
        assign shadow_roster_valid=0;
        assign shadow_scope_count=0;
        assign shadow_lookup_valid=0;
        assign shadow_lookup_start=0;
        assign shadow_lookup_end=0;
        assign shadow_lookup_exclude=0;
    end
    // Guarded sorted-point captions. The unselected project retains stock RTL.
    logic cap_probe_valid, cap_begin_ready, cap_anchor, cap_word_valid, cap_word_ready;
    logic cap_constant, cap_hazard, cap_preflight, cap_selected, cap_in_raster, cap_saw_draw;
    logic cap_probe_vq,cap_preflight_vq,cap_probe_vq_clamp_u,cap_preflight_vq_clamp_u;
    logic cap_report_valid, cap_report_ok, cap_report_ready, cap_visit_idle;
    logic cap_lookup_fire, cap_lookup_ready, cap_row_valid, cap_row_ready, cap_draw_busy;
    logic [31:0] cap_word_data;
    logic [2:0] cap_size_u, cap_size_v;
    logic [4:0] cap_lookup_x, cap_lookup_y;
    logic [9:0] cap_row_u, cap_row_v;
    wire cap_enable=CAPTION_ENABLE && TILES_X==20 && TILES_Y==15 && !aborting;
    wire cap_bound_linear=stored_material[65] &&
        stored_material[70:66]==0 && stored_material[62:58]==5'b00011;
    wire cap_bound_vq=CAPTION_VQ_ENABLE && !stored_material[65] &&
        stored_material[70:66]==5'b01010 &&
        stored_material[62:58]=={3'b000,cap_preflight_vq_clamp_u,1'b1} &&
        stored_material[57:52]==6'b010010;
    // POSITION holds these qualifiers until ISSUE. Check the tile and
    // live hazards later so a cancellation still wins on its own edge.
    wire cap_material_ok=stored_material[63] &&
        (cap_preflight_vq ? cap_bound_vq : cap_bound_linear);
    logic cap_same_color, cap_sorted_draw, cap_material_match;
    always_ff @(posedge clk) if (state == POSITION) begin
        cap_same_color <= cap_constant;
        cap_sorted_draw <= sorted_translucent && !visibility && !resolve;
        cap_material_match <= cap_material_ok;
    end
    wire cap_bound_safe=cap_same_color && cap_sorted_draw && cap_material_match;
    wire cap_start=cap_probe_valid && cap_begin_ready;
    wire cap_cancel=cap_preflight && (aborting || cap_hazard ||
        (state==BOUNDS && (outside_tile || !cap_bound_safe)) || (state==CAPTION_WAIT && !cap_bound_safe));
    wire issue_fire=state==ISSUE && tile_cmd_valid && tile_cmd_ready;
    wire cap_commit=cap_selected && cap_preflight && !cap_cancel && state==ISSUE;
    wire cap_finish=cap_in_raster && cap_saw_draw && !cap_draw_busy && !cap_row_valid;
    assign cap_report_ready=state==CAPTION_WAIT && cap_preflight && !cap_cancel;

    if (CAPTION_ENABLE) begin : caption_path
    // State before ISSUE and a committed raster lease are distinct.
    always_ff @(posedge clk) begin
        if(reset || raster_flush || frame_begin) begin
            cap_preflight<=0; cap_preflight_vq<=0; cap_preflight_vq_clamp_u<=0; cap_selected<=0; cap_in_raster<=0; cap_saw_draw<=0;
        end else begin
            if(cap_cancel) begin cap_preflight<=0; cap_selected<=0; end
            if(cap_start) begin
                cap_preflight<=1; cap_preflight_vq<=cap_probe_vq;
                cap_preflight_vq_clamp_u<=cap_probe_vq_clamp_u; cap_selected<=0;
            end
            if(cap_report_valid && cap_report_ready) begin
                cap_selected<=cap_report_ok;
                if(!cap_report_ok) cap_preflight<=0;
            end
            if(issue_fire && cap_preflight) begin
                cap_preflight<=0; cap_selected<=0;
                if(cap_commit) begin cap_in_raster<=1; cap_saw_draw<=0; end
            end
            if(cap_in_raster && cap_draw_busy) cap_saw_draw<=1;
            if(cap_finish) begin cap_in_raster<=0; cap_saw_draw<=0; end
        end
    end
    wire [31:0] cap_add_a,cap_add_b,cap_mul_a,cap_mul_b;
    wire [31:0] cap_add_result,cap_mul_result;
    holly_caption_fp_agilex caption_fp (
        .clk,.add_a(cap_add_a),.add_b(cap_add_b),.mul_a(cap_mul_a),.mul_b(cap_mul_b),
        .add_result(cap_add_result),.mul_result(cap_mul_result)
    );
    holly_caption_visit #(.ENABLE_EXACT_VQ(CAPTION_VQ_ENABLE)) caption (
        .clk,.reset(reset || raster_flush),.cancel_visit(cap_cancel),
        .invalidate_all(frame_begin || (cap_in_raster && cap_hazard)),
        .begin_valid(cap_probe_valid),.begin_eligible(1'b1),.begin_anchor_second(cap_anchor),
        .begin_ready(cap_begin_ready),.word_valid(cap_word_valid && !cap_cancel),
        .word_data(cap_word_data),.word_ready(cap_word_ready),.size_u(cap_size_u),.size_v(cap_size_v),
        .tile_x(tile_x[4:0]),.tile_y(tile_y[4:0]),.ctx_policy(cap_probe_vq ? (cap_probe_vq_clamp_u ? 8'h03 : 8'h02) : 8'h01),
        .report_valid(cap_report_valid),.report_ok(cap_report_ok),.report_ready(cap_report_ready),
        .visit_done(cap_finish),.visit_idle(cap_visit_idle),
        .lookup_valid(cap_lookup_fire),.lookup_x(cap_lookup_x),.lookup_y(cap_lookup_y),
        .lookup_out_ready(cap_row_ready),.lookup_ready(cap_lookup_ready),
        .lookup_out_valid(cap_row_valid),.lookup_u(cap_row_u),.lookup_v(cap_row_v),
        .add_a(cap_add_a),.add_b(cap_add_b),.mul_a(cap_mul_a),.mul_b(cap_mul_b),
        .add_result(cap_add_result),.mul_result(cap_mul_result)
    );
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset || isp_reset)
        cap_preflight && (state inside {BOUNDS, CAPTION_WAIT, ISSUE}) |->
        cap_same_color == cap_constant);
    assert property (@(posedge clk) disable iff (reset || isp_reset)
        cap_preflight && cap_sorted_draw && (state inside {BOUNDS, CAPTION_WAIT, ISSUE}) |->
        cap_material_match == cap_material_ok);
    assert property (@(posedge clk) disable iff (reset || isp_reset)
        (state inside {BOUNDS, CAPTION_WAIT, ISSUE}) |->
        cap_sorted_draw == (sorted_translucent && !visibility && !resolve));
    assert property (@(posedge clk) disable iff(reset || raster_flush)
        cap_word_valid && !cap_cancel |-> cap_word_ready);
    assert property (@(posedge clk) disable iff(reset || raster_flush)
        cap_lookup_fire |-> cap_in_raster && cap_lookup_ready);
    assert property (@(posedge clk) disable iff(reset || raster_flush)
        cap_start |-> cap_visit_idle && !cap_in_raster && !cap_preflight);
    assert property (@(posedge clk) disable iff(reset || raster_flush)
        issue_fire && cap_commit |-> !cap_in_raster && cap_bound_safe);
    integer probes,decisions,declines,commits,cap_fragments,cap_frame_wait,cap_region_wait;
    always_ff @(posedge clk) begin
        if(reset || frame_begin) begin
            probes<=0; decisions<=0; declines<=0; commits<=0;
            cap_fragments<=0; cap_frame_wait<=0; cap_region_wait<=0;
        end else begin
            if(cap_start) probes<=probes+1;
            if(cap_report_valid && cap_report_ready && cap_report_ok) decisions<=decisions+1;
            if(cap_cancel || (cap_report_valid && cap_report_ready && !cap_report_ok)) declines<=declines+1;
            if(issue_fire && cap_commit) commits<=commits+1;
            if(cap_lookup_fire) cap_fragments<=cap_fragments+1;
            if(state==CAPTION_WAIT) cap_frame_wait<=cap_frame_wait+1;
            if(cap_probe_valid && !cap_begin_ready) cap_region_wait<=cap_region_wait+1;
            if(state==FINISH && !draining && !isp_reset)
                $display("CAPTION_LIVE %0d %0d %0d %0d %0d %0d %0d",
                    probes,decisions,declines,commits,cap_fragments,cap_frame_wait,cap_region_wait);
        end
    end
`endif

    end else begin : caption_off
        assign {cap_preflight,cap_preflight_vq,cap_preflight_vq_clamp_u,cap_selected,cap_in_raster,cap_saw_draw}=0;
        assign {cap_begin_ready,cap_word_ready,cap_report_valid,cap_report_ok,cap_visit_idle}=0;
        assign {cap_lookup_ready,cap_row_valid,cap_row_u,cap_row_v}=0;
`ifdef VERILATOR
        always_ff @(posedge clk) if(!reset && state==FINISH && !draining && !isp_reset)
            $display("CAPTION_LIVE 0 0 0 0 0 0 0");
`endif
    end

    fes_holly_region #(.TILES_X(TILES_X), .TILES_Y(TILES_Y), .TAG_LANES(4), .MODIFIER_VOLUMES(MODIFIER_VOLUMES)) regions (
        .clk,.reset(reset || isp_reset),.start(frame_begin),.region_base(pending_region),.render_context(pending_render_context),
        .clamp_supported(active_clamp_supported), .color_clamp,
        .discard_parity, .omitted_rows,
        .full_color_range(active_clamp_supported && !(|active_clamp_min_rgb) && &active_clamp_max_rgb),
        .stride_32(pending_texture_stride),
        .six_words(pending_six),.feed_presort(pending_feed_presort),.background_tag(pending_background_tag),.background_depth(pending_background_depth),.valid(region_valid),.address(walk_address),.ready(!probe_tail && (deliver_region || local_region)),
        .rdata(region_word),
        .batch_line_available(region_line_available), .batch_snoop(region_snoop),
        .batch_snoop_line(region_snoop_line),
        .shadow_roster_valid(shadow_frame),.shadow_scope_count,.shadow_lookup_en,.shadow_lookup_index,
        .shadow_lookup_valid,.shadow_lookup_start,.shadow_lookup_end,.shadow_lookup_exclude,
        .modifier_draw,.modifier_or,.shadow_receiver,.shadow_command_valid,.shadow_command,
        .shadow_command_ready(shadow_command_ready && !bank_conflict && !aborting && state==REGIONS),
`ifdef FES_DE25_HOLLY_FP_DEPTH
        .depth_read_address,.depth_read_data,.depth_background,.depth_clipped,
        .depth_offer,.depth_present,
`endif
        .clear_argb,.clear_depth,.clear_tile,.draw,.write_tile,.done(region_done),.fault(region_fault),
        .accepted,.sorted_translucent,.punch_through,.fog_mode,.mip_d_adjust,.regular_bilinear,.raster_idle(tile_cmd_ready),.tag_read,.tag_address,.tag_data,.span_first,.span_last_x,.visibility,.resolve,.repeat_decoded,.primitive_tag,.tile_x,.tile_y,.triangle(stored),.depth_narrow,.depth_nonzero,.texture_depth, .material(stored_material),.argb(stored_argb),.offset_argb(stored_offset),
        .caption_enable(cap_enable),.caption_allow_vq(CAPTION_VQ_ENABLE),.caption_begin_ready(cap_begin_ready),
        .caption_begin_valid(cap_probe_valid),.caption_anchor_second(cap_anchor),.caption_point_vq(cap_probe_vq),
        .caption_vq_clamp_u(cap_probe_vq_clamp_u),
        .caption_word_valid(cap_word_valid),.caption_word_data(cap_word_data),
        .caption_constant(cap_constant),.caption_hazard(cap_hazard),
        .caption_size_u(cap_size_u),.caption_size_v(cap_size_v),
        .wide_coordinates(stored_wide),.uv_half(stored_uv_half),.u(stored_uv[107:54]),.v(stored_uv[53:0])
    );
    assign accepted = (state == CLEAR_TILE && tile_cmd_ready) || issue_fire ||
                      (state == BOUNDS && outside_tile) || seal_tile;

    // Keep outlying coordinates in the supported tile-local guard band.
    // The tile rejection below still uses the unclamped coordinates.
    function automatic logic signed [25:0] guard_band(input logic signed [27:0] value);
        if (value > 28'sd33554431) return 26'sh1ffffff;
        if (value < -28'sd33554432) return 26'sh2000000;
        return value[25:0];
    endfunction
    wire signed [27:0] tile_origin_x = stored_wide ? $signed({11'b0, tile_x, 11'b0}) : $signed({3'b0, tile_x, 19'b0});
    wire signed [27:0] tile_origin_y = stored_wide ? $signed({11'b0, tile_y, 11'b0}) : $signed({3'b0, tile_y, 19'b0});
    // Compare the unclamped global coordinates in POSITION. The origin is a
    // multiple of the tile width, so its bits never overlap either center.
    wire signed [27:0] first_center = stored_wide ? 28'sd32 : 28'sd8192;
    wire signed [27:0] last_center = stored_wide ? 28'sd2016 : 28'sd516096;
    always_ff @(posedge clk) if (state == POSITION) tile_wide <= stored_wide;
    for (genvar i = 0; i < 3; ++i) begin : vertex
        always_ff @(posedge clk) if (state == POSITION) begin
            local_x[i] <= 28'($signed(stored[26*i+:26])) - tile_origin_x;
            local_y[i] <= 28'($signed(stored[78+26*i+:26])) - tile_origin_y;
            x_below[i] <= 28'($signed(stored[26*i+:26])) < (tile_origin_x | first_center);
            x_above[i] <= 28'($signed(stored[26*i+:26])) > (tile_origin_x | last_center);
            y_below[i] <= 28'($signed(stored[78+26*i+:26])) < (tile_origin_y | first_center);
            y_above[i] <= 28'($signed(stored[78+26*i+:26])) > (tile_origin_y | last_center);
        end
        assign tile_vertex_x[i] = guard_band(local_x[i]);
        assign tile_vertex_y[i] = guard_band(local_y[i]);
    end
    assign outside_tile = (&x_below) || (&x_above) || (&y_below) || (&y_above);

    // Keep at most one completed tile queued. A clear can immediately
    // switch to the free color bank. A no-clear region must reuse the
    // current colors, so it waits if that bank is still being drained.
    assign tile_cmd_valid = !reset && !aborting && (state == CLEAR_TILE || (state == ISSUE && !bank_conflict));
    assign tile_cmd = state == ISSUE ? 2'd1 : 2'd0;
    assign frame_x = {drain_x, output_address[4:0]};
    assign frame_y = {drain_y, output_address[9:5]};
    assign frame_valid = !isp_reset && draining && tile_pixel_valid;
    assign tile_pixel_ready = draining && frame_ready;
    assign drain_read = draining && !reads_done && (!tile_pixel_valid || frame_ready);

    always_ff @(posedge clk) begin
        if (reset || isp_reset) begin
            draw_bank <= 0;
            draining <= 0;
            reads_done <= 0;
        end else begin
            if (state == CLEAR_TILE && tile_cmd_ready && bank_conflict)
                draw_bank <= !draw_bank;
            if (seal_tile) begin
                drain_bank <= draw_bank;
                drain_x <= tile_x[4:0];
                drain_y <= tile_y[3:0];
                draining <= 1;
                reads_done <= 0;
                read_address <= 0;
            end else if (draining) begin
                if (drain_read) begin
                    output_address <= read_address;
                    read_address <= read_address + 1'b1;
                    reads_done <= &read_address;
                end
                if (frame_valid && frame_ready && (&output_address))
                    draining <= 0;
            end
        end
    end

    fes_holly_opaque #(.TEXTURES(1), .TAG_LANES(4), .MODIFIER_VOLUMES(MODIFIER_VOLUMES),.DIRECT_PROJECTED_MIP(DIRECT_PROJECTED_MIP),.PROJECTED_VQ64_MIP(PROJECTED_VQ64_MIP)) raster (
        .perspective_dividing,
        .clk, .reset(reset || raster_flush), .dither(active_format.dither),
        .argb1555(active_format.argb1555), .fb_alpha_threshold(active_format.alpha_threshold),
        .cmd_valid(tile_cmd_valid), .cmd_ready(tile_cmd_ready), .cmd_op(tile_cmd),
        .omitted_rows,
        .cmd_x(5'd0), .cmd_y(5'd0), .cmd_color(state == ISSUE ? stored[267:252] : 16'd0),
        .visibility, .resolve, .repeat_decoded, .sorted_translucent, .punch_through, .alpha_ref(active_alpha_ref),
        .shadow_enable(shadow_frame),.modifier_draw,.modifier_or,.shadow_receiver,.shadow_scale(active_shadow_scale[7:0]),
        .shadow_command_valid(shadow_command_valid && !bank_conflict && !aborting && state==REGIONS),
        .shadow_command,.shadow_command_ready,
        .color_clamp, .clamp_min_rgb(active_clamp_min_rgb), .clamp_max_rgb(active_clamp_max_rgb),
        .fog_mode, .mip_d_adjust, .regular_bilinear, .fog_rgb(active_fog_rgb), .vertex_fog_rgb(active_vertex_fog_rgb), .fog_density(active_fog_density),
        .palette_wstrb, .palette_word, .palette_data, .palette_format(active_palette_format),
        .fog_table_wstrb, .fog_table_data, .fog_table_word,
        .tag_read, .tag_address, .tag_data, .span_first, .span_last_x, .primitive_tag, .clear_argb, .clear_depth, .cmd_depth_equal(stored[268]),
`ifdef FES_DE25_HOLLY_FP_DEPTH
        .depth_read_address,.depth_read_data,.depth_background,.depth_clipped,
        .depth_offer,.depth_present,
        .depth_drop(state == BOUNDS && outside_tile),
        .depth_tile_x(tile_x),.depth_tile_y(tile_y),
`endif
        .tri_x(tile_vertex_x), .tri_y(tile_vertex_y), .tri_depth(stored[251:156]), .depth_narrow, .depth_nonzero,
        .wide_coordinates(tile_wide),
        .road_geometry_ok(local_x[0]==28'($signed(tile_vertex_x[0])) && local_x[1]==28'($signed(tile_vertex_x[1])) &&
                          local_x[2]==28'($signed(tile_vertex_x[2])) && local_y[0]==28'($signed(tile_vertex_y[0])) &&
                          local_y[1]==28'($signed(tile_vertex_y[1])) && local_y[2]==28'($signed(tile_vertex_y[2]))),
        .tri_uv_half(stored_uv_half), .tri_u(stored_uv[107:54]), .tri_v(stored_uv[53:0]), .tri_argb(stored_argb), .tri_offset(stored_offset), .texture_depth, .material(stored_material),
        .texture_half_offset, .texture_invalidate, .texture_write, .texture_write_word, .texture_write_span,
        .dual_enable(dual_enable && !aborting),.second_ready,.second_valid,.second_address,
        .texture_valid(cache_read_valid), .texture_ready(texture_ready && allow_texture), .texture_address, .texture_data, .texture_offer, .offer_tag(region_line_tag[21:4]),
        .draw_bank, .drain_bank, .drain_read, .drain_address(read_address),
        .pixel_valid(tile_pixel_valid), .pixel_ready(tile_pixel_ready),
        .pixel_rgb(frame_rgb), .pixel_color(frame_color), .pixel_depth(unused_pixel_depth),
        .caption_commit(cap_commit),.caption_req_ready(cap_lookup_ready),
        .caption_req_fire(cap_lookup_fire),.caption_req_x(cap_lookup_x),.caption_req_y(cap_lookup_y),
        .caption_result_valid(cap_row_valid),.caption_result_u(cap_row_u),.caption_result_v(cap_row_v),
        .caption_result_ready(cap_row_ready),.caption_draw_busy(cap_draw_busy)
    );

    always_ff @(posedge clk) begin
        raster_done <= 0;
        if (reset) begin
            state <= COLLECT;
            start_pending <= 0;
            init_pending <= 0;
            continue_pending <= 0;
            submit_has_packets <= 0;
            defer_list_clear <= 0;
            six_words <= 0;
            feed_presort <= 0;
            texture_stride <= 0;
            output_format <= '0;
            background_tag <= 0;
            background_depth <= 0;
            alpha_ref <= 8'hff;
            shadow_scale <= 0;
            fog_rgb <= 0;
            vertex_fog_rgb <= 0;
            fog_density <= 0;
            // PVR config resets both clamp registers to zero.
            clamp_alpha_zero <= 1;
            clamp_min_rgb <= 0;
            clamp_alpha_full <= 0;
            clamp_max_rgb <= 0;
            palette_format <= 0;
            frame_fault <= 0;
            list_queue_fault <= 0;
            for (int i=0;i<8;i++) counts[i] <= 0;
        end else begin
            if (reg_valid) case (reg_word)
                7'h0b: region_base <= reg_data[22:0];
                7'h12: begin
                    output_format.dither <= reg_data[3] && (reg_data[2:0] == 1 || reg_data[2:0] == 3);
                    output_format.argb1555 <= reg_data[2:0] == 3;
                    output_format.alpha_threshold <= reg_data[23:16];
                end
                7'h1d: shadow_scale <= reg_data[8:0];
                7'h1f: six_words <= reg_data[21];
`ifdef FES_DE25_HOLLY_FP_DEPTH
                7'h22: background_depth <= reg_data[31] ? 32'd0 : reg_data;
`else
                7'h22: background_depth <= fes_holly_coords::depth_fixed(reg_data);
`endif
                7'h23: background_tag <= reg_data[26:0];
                7'h26: feed_presort <= reg_data[0];
                7'h2c: fog_rgb <= reg_data[23:0];
                7'h2d: vertex_fog_rgb <= reg_data[23:0];
                7'h2e: fog_density <= reg_data[15:0];
                7'h2f: begin
                    clamp_alpha_full <= &reg_data[31:24];
                    clamp_max_rgb <= reg_data[23:0];
                end
                7'h30: begin
                    clamp_alpha_zero <= reg_data[31:24] == 0;
                    clamp_min_rgb <= reg_data[23:0];
                end
                7'h39: texture_stride <= reg_data[4:0];
                7'h42: palette_format <= reg_data[1:0];
                7'h47: alpha_ref <= reg_data[7:0];
                7'h49: programmed.ol_base <= reg_data[22:0];
                7'h4a: programmed.isp_base <= reg_data[22:0];
                7'h4b: programmed.ol_limit <= reg_data[22:0];
                7'h4c: programmed.isp_limit <= reg_data[22:0];
                7'h4f: {programmed.clip_y,programmed.clip_x} <= {reg_data[21:16],reg_data[5:0]};
                7'h50: programmed.alloc <= reg_data[20:0];
                7'h59: programmed.opb_init <= reg_data[22:0];
                default: ;
            endcase
            if (start) begin
                start_pending <= 1;
                pending_render_context <= render_context;
                pending_region <= region_base;
                pending_background_tag <= background_tag;
                pending_background_depth <= background_depth;
                pending_six <= six_words;
                pending_feed_presort <= feed_presort;
                pending_texture_stride <= texture_stride;
                pending_format <= output_format;
                pending_alpha_ref <= alpha_ref;
                pending_shadow_scale <= shadow_scale;
                pending_fog_rgb <= fog_rgb;
                pending_vertex_fog_rgb <= vertex_fog_rgb;
                pending_fog_density <= fog_density;
                pending_clamp_max_rgb <= clamp_max_rgb;
                pending_clamp_min_rgb <= clamp_min_rgb;
                pending_clamp_supported <= clamp_alpha_zero && clamp_alpha_full &&
                    clamp_min_rgb[23:16] <= clamp_max_rgb[23:16] &&
                    clamp_min_rgb[15:8] <= clamp_max_rgb[15:8] &&
                    clamp_min_rgb[7:0] <= clamp_max_rgb[7:0];
                pending_palette_format <= palette_format;
            end
            if (ta_valid && ta_ready && ta_last)
                submit_has_packets <= 1;
            if (frame_begin && pending_render_context[2:0] == submit_context)
                submit_has_packets <= 0;
            if (start_deferred_clear) begin
                defer_list_clear <= 0;
                counts[submit_context] <= 0;
            end
            if (reset_lists) begin
                init_pending <= 0;
                continue_pending <= 0;
                defer_list_clear <= init_pending && keep_submitted;
                if (init_pending) begin
                    submit_has_packets <= 0;
                    submit_isp_base <= pending.isp_base;
                    submit_ol_base <= pending.ol_base;
                    if (!keep_submitted) counts[pending.isp_base[22:20]] <= 0;
                    submit_context <= pending.isp_base[22:20];
                end
            end
            if (list_init || continuation) begin
                if ((init_pending || continue_pending) && !reset_lists) list_queue_fault <= 1;
                pending <= programmed;
                init_pending <= list_init;
                continue_pending <= continuation;
            end
            if (strip_ready) counts[submit_context] <= counts[submit_context] + 20'(strip_size) - 2;
            if (isp_reset) begin
                start_pending <= 0;
                state <= COLLECT;
                frame_fault <= 0;
            end else case (state)
                COLLECT: if (frame_begin) begin
                    start_pending <= start;
                    active_context <= pending_render_context[2:0];
                    active_format <= pending_format;
                    active_alpha_ref <= pending_alpha_ref;
                    active_shadow_scale <= pending_shadow_scale;
                    active_fog_rgb <= pending_fog_rgb;
                    active_vertex_fog_rgb <= pending_vertex_fog_rgb;
                    active_fog_density <= pending_fog_density;
                    active_clamp_supported <= pending_clamp_supported;
                    active_clamp_min_rgb <= pending_clamp_min_rgb;
                    active_clamp_max_rgb <= pending_clamp_max_rgb;
                    active_palette_format <= pending_palette_format;
                    state <= REGIONS;
                end
                REGIONS: if (region_done)
                    state <= FINISH;
                else if (clear_tile || draw || write_tile) begin
                    if (32'(tile_x) >= TILES_X || 32'(tile_y) >= TILES_Y) frame_fault <= 1;
                    if (clear_tile) state <= CLEAR_TILE;
                    else if (draw) state <= POSITION;
                end
                CLEAR_TILE: if (tile_cmd_ready) state <= REGIONS;
                POSITION: state <= BOUNDS;
                BOUNDS: if(outside_tile) state<=REGIONS;
                        else if(cap_preflight && !cap_cancel && cap_bound_safe) state<=CAPTION_WAIT;
                        else state<=ISSUE;
                CAPTION_WAIT: if(!cap_preflight || cap_cancel || (cap_report_valid && cap_report_ready))
                    state<=ISSUE;
                ISSUE: if(issue_fire) state<=REGIONS;
                FINISH: if (!draining) begin
                    raster_done <= 1;
                    state <= COLLECT;
                end
                default: state <= COLLECT;
            endcase
        end
    end
    wire unused_fields = &{1'b0, reg_data[30:23]};
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset || isp_reset)
        frame_valid && !frame_ready |=> frame_valid && $stable({frame_x, frame_y, frame_color, frame_rgb}));
    assert property (@(posedge clk) disable iff (reset)
        local_region |-> !region_return && region_word == cached_word);
    assert property (@(posedge clk) disable iff (reset)
        region_return |-> !request_region && !external_region && !local_region);
    assert property (@(posedge clk) disable iff (reset)
        external_region |=> region_return && region_word == $past(scene_rdata));
    assert property (@(posedge clk) disable iff (reset)
        deliver_region |-> (region_valid || probe_tail) && $stable(region_address));
    // Soft reset cancels the consumer. An already published VRAM transaction
    // retains its owner, address and payload until the ordinary acknowledgement.
    assert property (@(posedge clk) disable iff (reset)
        scene_valid && !scene_ready |=> scene_valid && $stable({scene_write, scene_address, scene_wdata}));
    assert property (@(posedge clk) disable iff (reset)
        texture_valid && !texture_ready |=> texture_valid && $stable(texture_address));
    // Report at the falling edge, before the host stops on the sticky fault.
    always @(negedge clk) begin
        if (!reset && fault)
            $display("Holly fault ta=%0d bin=%0d region=%0d frame=%0d list=%0d strip=%0d submit=%0d isp=%08x tsp=%08x tcw=%08x packet=%08x %08x %08x %08x %08x %08x %08x %08x",
                     ta_fault,bin_fault,region_fault,frame_fault,list,strip_size,decoder.submit_mode,
                     isp,tsp,tcw,decoder.words[0],decoder.words[1],decoder.words[2],decoder.words[3],
                     decoder.words[4],decoder.words[5],decoder.words[6],decoder.words[7]);
    end
`endif
endmodule

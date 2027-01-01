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
    input  logic ta_valid, ta_last, ta_may_stage,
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
    // Zero selects the first occupied quarter. Nonzero selects a
    // successor beat of the same in-order, aligned packet.
    input  logic [1:0] scene_pack_next,
    input  logic [1:0] scene_pack_prefetch,
    output logic [127:0] scene_pack_data,
    output logic [15:0] scene_pack_mask,
    input logic [7:0] opb_external_write_pages,
    input logic scene_ready,
    // A read may complete from a resident line while framebuffer writes
    // own the port. This grant never belongs to a scene write.
    input logic scene_read_hit,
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
    logic pending_full_range, active_full_range;
    logic [3:0] mip_d_adjust;
    logic punch_through;
    logic strip_valid, strip_ready, textured, shadow, bin_idle, bin_fault, bin_valid, bin_write;
    logic [2:0] list,read_vertex,read_field;
    logic [3:0] strip_size;
    logic [15:0] vx,vy;
    logic finite_vertex;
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
    // The last header is in the page if the address did not carry into the
    // page bits and at least one whole header still fits after it. Only a
    // word-aligned region is probed.
    wire [22:0] region_tail = pending_region + (pending_six ? 23'(24*(GRID_ENTRIES-1)) :
                                                              23'(20*(GRID_ENTRIES-1)));
    wire tail_fits = region_tail[20]==pending_region[20] &&
                     !((&region_tail[19:5]) && (region_tail[4] || (pending_six && (&region_tail[3:2]))));
    logic [22:0] probe_address;
    logic probe_check, probe_tail, probe_fits;
    logic tail_seen;
    logic p_prime,p_window,p_six,p_commit,p_coord,p_held;
    logic [5:0] p_x,p_y;
    logic signed [33:0] p_screen;
    logic [22:2] p_addr;
    logic [22:2] pause_object;
    logic [22:7] pause_line;
    logic [1:0] pause_left;
    logic [7:0] pause_budget;
    logic pause_valid, pause_read;
    wire [22:2] pause_addr = |pause_left ? {pause_line,5'd0} : pause_object;
    logic p_read,ahead;
    logic p_stage_index,p_step;
    logic p_waitprobe, pause_source;
    // Choose the spare address from the registered state. A snoop
    // can still deny that read, but cannot change which cursor owns it.
    logic [22:2] side_addr;
    always_comb case ({probe_tail,pause_source})
        2'b01: side_addr=pause_addr;
        2'b00: side_addr=p_addr;
        default: side_addr=probe_address[22:2];
    endcase
    // During P_WAITPROBE the scene bus already holds the walk address, so
    // nothing else reads this one.
    wire side_read = probe_tail || pause_read || p_read || p_stage_index || p_waitprobe;
    assign region_address = side_read ? {side_addr,probe_address[1:0] & {2{probe_tail}}} : walk_address;
    logic region_valid,clear_tile,draw,write_tile,region_done,region_fault,accepted;
    logic [2:0] x_below, x_above, y_below, y_above;
    logic stored_wide, tile_wide;
    logic outside_tile;
    logic [2:0][25:0] tile_adjusted_x,tile_adjusted_y;
    logic tile_adjusted_bad, tile_bad;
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
    // A strip in EMIT keeps the current context locked. Reuse its
    // idle packet scratch for a partial C2 body until the binner
    // retires. Preserve the list fence and all terminal handshakes.
    wire stage_allowed = ta_may_stage && !start_pending && !start;
    logic posted_line;
    // A polygon strip releases its vertex scratch once the binner
    // has read its last vertex. Keep the public
    // retirement, count and list boundary behind the exact W/B fence.
    logic held_strip;
    logic [3:0] held_size;
    wire wait_retire = bin_unretired || posted_line;
    wire retire_head = !held_strip && list inside {3'd0,3'd2,3'd4} &&
                       submit_has_packets && !ta_fault && !ta_reset &&
                       !list_pending && !list_init && !continuation;
    logic accept_strip, slot_idle;
    // The first progress pulse of a valid strip follows the last
    // parameter word. Later pulses allocate links. The binner can
    // finish the tile walk from its saved boxes and the saved strip flags.
    logic held_textured, held_shadow, held_offset;
    logic [21:0] held_clip;
    wire [21:0] live_clip = {user_clip_mode,user_xmin,user_xmax,user_ymin,user_ymax};
    wire [21:0] bin_clip = held_strip ? held_clip : live_clip;
    wire copied_strip = parameter_progress && strip_valid && retire_head && !bin_fault;
    wire release_strip = !held_strip && (accept_strip || copied_strip);
    wire [3:0] retired_size = held_strip ? held_size : strip_size;
    assign strip_ready = (accept_strip || (held_strip && slot_idle)) && !wait_retire;
    assign bin_idle = slot_idle && !held_strip && !wait_retire;
    always_ff @(posedge clk) begin
        if (reset || ta_reset || strip_ready) held_strip <= 0;
        else if (release_strip) begin
            held_strip <= 1;
            held_size <= strip_size;
            held_textured <= textured;
            held_shadow <= shadow;
            held_offset <= isp[24];
            held_clip <= live_clip;
        end
    end
    // A held strip admits no new command or marker. During RECEIVE
    // accept a continuation beat or the first beat of a body, using
    // the same ordered grant qualification as the EMIT scratch.
    wire fill_body = strip_valid || (held_strip && (!ta_idle ||
                             ta_data[31:29] inside {3'd4,3'd5,3'd7}));
    wire feed_body = stage_allowed && fill_body &&
                     (state == COLLECT || submit_context != active_context) &&
                     !list_pending && !list_init && !continuation;
    wire feed_decoder = (collect_words || feed_body) && !defer_list_clear;
    assign decoder_valid = ta_valid && feed_decoder;
    assign ta_ready = decoder_ready && feed_decoder;
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset || ta_reset)
        ta_valid && ta_ready && !bin_idle |-> fill_body && stage_allowed &&
        (!ta_last || submit_has_packets) && (!ta_idle || held_strip) && !frame_begin && !reset_lists && !list_pending);
`endif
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
    wire gathering = COMBINE_ISP_WRITES && |collecting;
    // A region hit may retire while the binner owns the external port. An
    // outstanding write to this physical beat must reach the snoop first.
    logic region_hit, lookup_known, line_step, lead;
    logic [2:0] lead_index;
    logic [31:0] cached_word;
    wire bin_writing_line = scene_valid && bin_owner && scene_write &&
                            scene_address[21:6] == side_addr[21:6];
    // Acknowledge and fill on the bus edge. Hold the walker for one cycle
    // while the external word crosses the register, without reissuing it.
    logic region_return;
    logic [31:0] region_return_word;
    wire region_active = (region_valid || probe_tail) && !probe_check && !aborting && !region_return;
    // A partial pack writes only within one aligned 64-byte window.
    // The local reader can use a disjoint page until the final packed
    // write becomes a scene transaction and reaches the ordinary snoop.
    logic [3:0] pack_page;
    wire wait_pack = gathering && pack_page == side_addr[21:18];
    // A held demand may lend the RAM to p_waitprobe. It cannot consume
    // a local word then. Otherwise the demand address and the actual
    // lookup agree, including the tail probe and same-edge write fences.
    logic [22:4] demand_line;
    wire [22:4] walk_line = probe_tail ? probe_address[22:4] : demand_line;
    logic walk_hit, walk_known;
    wire walk_blocked = scene_valid && bin_owner && scene_write && scene_address[21:6] == walk_line[21:6];
    wire walk_local = region_line_available && walk_hit && !walk_blocked;
    wire walk_packed = gathering && pack_page == walk_line[21:18];
    wire local_region = region_active && walk_local && !walk_packed && (!scene_valid || bin_owner || ahead);
    wire request_region = region_active && !local_region && (lookup_known || !region_line_available);
    // A response for this line is already reaching the snooped RAM.
    // Retry the local lookup before launching a redundant external read.
    // If a concurrent snoop wins, the original address still retries.
    wire filling_region = region_offer && region_line_available &&
                          region_line_tag == region_address[22:4];
`ifdef FES_DC_LEAN_TELEMETRY
    assign profile_region_port = scene_valid && !bin_owner && !scene_cancelled && !aborting;
`endif
    wire scene_complete = scene_ready || scene_read_hit;
    wire line_reply = scene_valid && scene_complete && !bin_owner && !scene_cancelled && !aborting;
    wire external_region = line_reply && !ahead;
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
            probe_fits <= tail_fits;
            probe_address <= region_tail;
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
        .fill((line_reply || region_offer) && region_line_available),
        .fill_line(region_offer ? region_line_tag : scene_address[22:4]),
        .fill_data(texture_data), .snoop(region_snoop), .snoop_line(region_snoop_line),
        .read_address(region_address[22:2]), .walk_line, .walk_hit, .walk_known,
        .advance(((local_region || deliver_region) && ((&region_address[3:2]) || line_step)) || p_step),
        .hit(region_hit), .known(lookup_known), .data(cached_word)
    );
// A speculative descriptor never advances the architectural region cursor.
    // It may only fill an otherwise idle cache port. Writes or an abort
    // invalidate the speculative page until the ordinary clear is accepted.
    typedef enum logic [3:0] {P_IDLE,P_DESCRIPTOR,P_CHECK,P_POINTER,P_OBJECT,P_HEADER,
        P_MASK,P_WORD,P_VERTEX_OK,P_ISSUE,P_DONE,P_PAUSE,
        P_HOT_PTR,P_HOT_OBJ,P_HOT_BLOCK,P_CLOSED} pstate_t;
    pstate_t ps;
    logic [22:2] p_head,p_block,p_object;
    logic [5:0] p_keep_x,p_keep_y,p_mask;
    logic [1:0] p_omit,p_field,p_vertex;
    logic [2:0] p_idx,p_skip;
    logic [6:0] p_word;
    logic [5:0] p_base;
    logic [7:0] p_links;
    logic [63:0] p_fine;
    // Keep the first 512 B page of the OPB chain separate from the
    // descriptor, polygon and spill pages. A write to a neighboring
    // tile's list must not repeatedly cancel a useful partial pre-pass.
    logic p_first_seen;
    logic [21:9] p_first;
    wire in_first = ps==P_OBJECT && p_addr[21:9]==p_first;
    logic p_shadow,p_any,p_equal,p_always,p_fire,p_issued,p_block_live;
    logic [1:0] p_mode;
    wire [1:0] p_cull = {p_mode[1],p_mode[0]^p_idx[0]};
    wire [26:0] p_tag = {p_block,MODIFIER_VOLUMES ? {p_shadow,p_skip[1:0]} : p_skip,p_idx};
    logic signed [2:0][25:0] p_local_x,p_local_y;
    logic [2:0] px_below,px_above,py_below,py_above;
    wire p_outside = (&px_below) || (&px_above) || (&py_below) || (&py_above);
    logic p_axis,p_coord_q;
    wire signed [25:0] p_grid = $signed(p_screen[31:6]);
    wire signed [25:0] p_delta = p_grid - $signed({7'b0,(p_axis ? p_keep_y : p_keep_x),13'd0});
    // Below 128, or above 8064, in 1/256 pixels.
    wire p_before = p_delta[25] || !(|p_delta[24:7]);
    wire p_after = !p_delta[25] && ((|p_delta[24:13]) || ((&p_delta[12:7]) && (|p_delta[6:0])));
    // The Q16 limits are -2048 plus the last tile origin, to just
    // below +2048. Check the original magnitude without waiting for
    // the DSP shift, rounding and signed coordinate conversion.
`ifdef FES_DE25_HOLLY_FP_DEPTH
    // Half a grid unit is 2^-9. Each negative endpoint is even in
    // grid units, so a tie there rounds in. The positive tie rounds out.
    function automatic logic [30:0] screen_limit(input integer half_units);
        integer high;
        begin
            high = $clog2(half_units)-1;
            screen_limit = {8'(high+118),23'(half_units << (23-high))};
        end
    endfunction
    wire p_wide;
    if (TILES_X>0 && TILES_X<=64 && TILES_Y>0 && TILES_Y<=64) begin : grid_range
        localparam logic [30:0] POS = screen_limit((1<<20)-1);
        localparam logic [30:0] NEG_X = screen_limit((65-TILES_X)*16384+1);
        localparam logic [30:0] NEG_Y = screen_limit((65-TILES_Y)*16384+1);
        logic [31:0] raw;
        always_ff @(posedge clk) raw <= cached_word;
        wire above = raw[30:0] >= POS;
        wire below = raw[30:0] > (p_axis ? NEG_Y : NEG_X);
        assign p_wide = p_coord_q && (raw[31] ? below : above);
`ifdef VERILATOR
        wire signed [6:0] last = p_axis ? 7'(TILES_Y-1) : 7'(TILES_X-1);
        always @(posedge clk) if (!reset && p_coord_q)
            assert (p_wide == (!((&p_screen[33:25]) || !(|p_screen[33:25])) ||
                (p_screen[33] && $signed({1'b0,p_screen[24:19]}) < last) || |p_screen[5:0]));
`endif
    end else begin : direct_range
`else
    wire p_wide;
    if (1) begin : direct_range
`endif
        wire signed [6:0] p_last_tile = p_axis ? 7'(TILES_Y-1) : 7'(TILES_X-1);
        assign p_wide = p_coord_q && (!((&p_screen[33:25]) || !(|p_screen[33:25])) ||
            (p_screen[33] && $signed({1'b0,p_screen[24:19]}) < p_last_tile) || |p_screen[5:0]);
    end
    // Collection precedes STARTRENDER and has no live region walk.
    // Keep speculation parked there. A pending list or command must
    // not select the walk's side port through the start qualification.
    wire p_end = reset || isp_reset || aborting || state==COLLECT || !region_line_available ||
        region_done || region_fault;
    wire p_warming=ps[3:2]==2'b11;
    wire p_complete=ps==P_DONE || p_warming;
    wire p_running = ps != P_IDLE && !p_complete && ps != P_PAUSE;
    wire p_hazard = region_snoop && (p_fine[region_snoop_line[17:12]] ||
        (p_first_seen && p_first==region_snoop_line[17:5]));
    wire p_permit = p_window && !p_hazard && !p_end;
    wire p_cancel = p_running && !p_permit;
    wire p_offer = ps==P_ISSUE && p_permit;
    // Raw XYQ arrives in index order. Qualify each synchronous read
    // using the number already resident before this edge. Cancellation,
    // a clipped-away candidate and the ordinary path all remain distinct.
    wire p_drop = p_cancel || p_wide || (ps==P_VERTEX_OK && p_outside);
    wire p_feed = (ps==P_WORD || ps==P_VERTEX_OK || ps==P_ISSUE) && !p_drop;
    logic p_posted;
`ifdef FES_DE25_HOLLY_FP_DEPTH
    always_ff @(posedge clk) p_posted <= depth_read_address < {p_vertex,p_field};
`else
    assign p_posted = 0;
`endif
    assign p_commit = p_issued && (p_complete || ps == P_PAUSE) && state == CLEAR_TILE && tile_cmd_ready && !p_end &&
        !p_hazard && omitted_rows==p_omit && tile_x==p_keep_x && tile_y==p_keep_y &&
        !gathering && !(scene_valid && scene_write);
    // Each step reads at a small offset from one of three registers.
    logic [22:2] p_origin;
    logic [6:0] p_offset;
    always_comb begin
        case(ps)
            P_DESCRIPTOR,P_HOT_PTR,P_CHECK,P_POINTER: p_origin=p_head;
            P_OBJECT,P_HOT_OBJ: p_origin=p_object;
            default: p_origin=p_block;
        endcase
        case(ps)
            P_DESCRIPTOR,P_HOT_PTR,P_OBJECT,P_HOT_OBJ,P_HEADER: p_offset=0;
            P_CHECK: p_offset=p_six?7'd6:7'd5;
            P_POINTER: p_offset=7'd1;
            P_MASK: p_offset=7'(p_base);
            default: p_offset=p_word;
        endcase
    end
    assign p_addr=p_origin+21'(p_offset);
    wire p_fetch = ps inside {P_DESCRIPTOR,P_CHECK,P_POINTER,P_OBJECT,P_HEADER,P_WORD};
    assign p_read = (p_fetch || (p_warming && ps!=P_CLOSED)) && p_permit &&
        !region_valid && !probe_check && !probe_tail && !region_return;
    // A held demand transaction already owns the external line and
    // disallows a local replacement, including on the reply edge. Its
    // original address remains unchanged for retry and for observation.
    // Probe only the idle RAM port. A miss cannot compete for the bus.
    assign p_waitprobe = region_valid && scene_valid && !bin_owner && !scene_write && !ahead &&
        !scene_cancelled && !gathering && !region_return && !probe_check && !probe_tail && p_fetch && p_permit;
    wire local_ahead = region_hit && ((p_read && !wait_pack && !bin_writing_line) || p_waitprobe);
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset)
        p_waitprobe |-> !p_read && !lead_read && !ask_ahead && !local_region && !deliver_region &&
            !p_stage_index && !regions.vertex_word && scene_address==walk_address && !gathering);
`endif
    // Guess the RAM index only. No request or consumption occurs on
    // this mask step. The ordinary lookup still validates all tag bits,
    // the write and fill fences and a same-edge snoop.
    assign p_stage_index=ps==P_MASK && !region_active && !lead && !region_return &&
                         !probe_check && !probe_tail && p_window && !aborting;
    assign p_step=ps==P_WORD && local_ahead &&
                  ((&p_addr[3:2]) || (p_field==2 && (p_skip!=1 || p_addr[3])));
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset)
        p_stage_index |-> !p_read && !lead_read && !region_valid && !request_region && !local_region &&
            !deliver_region && !region_active && !ask_ahead);
    assert property (@(posedge clk) disable iff (reset)
        p_step |-> !local_region && !deliver_region && !lead_read);
`endif
    always_ff @(posedge clk) begin
        if(p_end || p_prime) p_first_seen<=0;
        else if(local_ahead && ps==P_POINTER) p_first<=cached_word[21:9];
        else if(local_ahead && in_first) p_first_seen<=1;
    end
    wire lead_read = !p_end && lead && !lead_index[2] && !p_read && !probe_check &&
                     !probe_tail && !region_return;
    always_ff @(posedge clk) begin
        if (!lead || accepted || p_end) lead_index<=0;
        else if (lead_read && region_hit) lead_index<=lead_index+1'b1;
    end
    // When the sorted path owns the setup engine the visibility cursor
    // stays parked. Use only its spare cache reads to warm upcoming object
    // and parameter lines. Resume always reads the real descriptors again.
    // One subtraction orders the two link counts and finds a small lead.
    wire [8:0] pause_lead={1'b0,pause_budget}-{1'b0,p_links};
    // A vertex reaches P_VERTEX_OK only after its depth word. The
    // preceding clock therefore never publishes an X or Y coordinate
    // in either of the two states allowed to issue a lookahead read.
    wire pause_window=(ps==P_PAUSE && !p_window) ||
        ((ps==P_VERTEX_OK || ps==P_ISSUE) && p_window &&
          (pause_lead[8] || (!(|pause_lead[7:3]) && !(&pause_lead[2:1]))));
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset)
        (ps==P_VERTEX_OK || ps==P_ISSUE) |-> !p_coord_q);
    assert property (@(posedge clk) disable iff (reset)
        p_coord |=> (ps!=P_VERTEX_OK && ps!=P_ISSUE));
`endif
    // None of these states can issue p_read or p_waitprobe.
    assign pause_source = ps==P_PAUSE || ps==P_VERTEX_OK || ps==P_ISSUE;
    assign pause_read=pause_window && pause_valid && !p_end && !p_hazard &&
        !region_valid && (!lead || lead_index[2]) && !region_return && !probe_check && !probe_tail;
    // Following an object list either takes the link just read or steps to
    // the next word. The object cursor and the pause cursor do so in
    // different states. The first word of a list is always a link.
    wire [22:2] next_object = ps==P_POINTER || ps==P_HOT_PTR || cached_word[31] ? cached_word[22:2] :
                              (ps==P_OBJECT || ps==P_HOT_OBJ ? p_object : pause_object) + 1'b1;
    wire pause_take=pause_read && region_hit && !wait_pack && !bin_writing_line;
    wire ask_ahead = (p_read || lead_read || pause_read) && lookup_known && !region_hit && !bin_valid && !filling_region &&
        !gathering && !scene_valid && !cache_read_valid && !second_valid;
    always_ff @(posedge clk) begin
        if (p_end || p_hazard || p_wide || p_prime || p_complete || state==CLEAR_TILE)
            pause_valid<=0;
        else if(local_ahead && ps==P_POINTER) begin
            pause_valid<=!cached_word[31] && !(|cached_word[1:0]);
            pause_budget<=0;
            pause_object<=next_object;
            pause_left<=0;
        end else if(local_ahead && ps==P_OBJECT && (pause_lead[8] || !(|pause_lead[7:0]))) begin
            pause_object<=next_object;
            pause_left<=0;
            pause_budget<=p_links+1'b1;
        end else if(pause_read) begin
            if (|pause_left) begin
                if (pause_take || ask_ahead) begin
                    pause_line<=pause_line+1'b1;
                    pause_left<=&pause_line ? 0 : pause_left-1'b1;
                end
            end else if (pause_take) begin
                pause_budget<=pause_budget+1'b1;
                if (&pause_budget) pause_valid<=0;
                else if (cached_word[31:29]==7) begin
                    pause_object<=next_object;
                    if (cached_word[28] || |cached_word[1:0]) pause_valid<=0;
                end else if(!cached_word[31] && (cached_word[23:21] inside {1,3,4})) begin
                    pause_object<=next_object;
                    pause_line<={active_context+cached_word[20:18],cached_word[17:5]};
                    pause_left<=cached_word[23] && (|cached_word[26:25]) ? 3 :
                                |cached_word[29:25] || cached_word[4] ? 2 : 1;
                end else pause_valid<=0;
            end
        end
    end
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset)
        pause_read |-> !region_valid && !request_region && !p_read && !p_waitprobe &&
              !local_ahead && !p_coord && !p_step && !p_stage_index && !lead_read);
    assert property (@(posedge clk) disable iff (reset)
        pause_read && ask_ahead |-> !scene_valid && !bin_valid && !gathering &&
            !cache_read_valid && !second_valid && !isp_reset && !aborting);
    int unsigned wait_blocks, wait_objects, wait_calls, wait_taken;
    always @(posedge clk) if (!reset && pause_read) begin
        wait_calls++;
        if(pause_take) wait_taken++;
        if(ask_ahead && |pause_left) wait_blocks++;
        if(ask_ahead && !(|pause_left)) wait_objects++;
    end
    final $display("PAUSE_OPB %0d %0d %0d %0d",wait_calls,wait_taken,wait_objects,wait_blocks);
`endif
    assign p_coord=local_ahead && ps==P_WORD && p_field<2;
    // The line lookup only decides whether the coordinate is consumed.
    // Present its lane before the tag and snoop checks finish.
    wire p_decode = (p_read || p_waitprobe) && ps==P_WORD && p_field<2;
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset)
        p_coord |-> p_decode);
    assert property (@(posedge clk) disable iff (reset)
        p_decode |-> !deliver_region && !local_region && p_window);
`endif
    always_ff @(posedge clk) begin
        p_coord_q<=p_coord;
        if(p_coord) p_axis<=p_field[0];
        if(p_coord_q) begin
            if(!p_axis) begin
                p_local_x<={p_delta[19:0],6'd0,p_local_x[2:1]};
                px_below<={p_before,px_below[2:1]};
                px_above<={p_after,px_above[2:1]};
            end else begin
                p_local_y<={p_delta[19:0],6'd0,p_local_y[2:1]};
                py_below<={p_before,py_below[2:1]};
                py_above<={p_after,py_above[2:1]};
            end
        end
    end
    // Load the descriptor address, or step back one word or two.
    wire [22:2] p_head_next=(p_prime ? walk_address[22:2] : p_head) +
                            {{20{!p_prime}},!p_prime && ps==P_DONE && p_six};
    // Mark each 64 KiB page the walk has read, one row and one column.
    // A cancelled or hazarded walk does not read, so it cannot mark.
    wire p_mark=local_ahead && !p_warming && !in_first && !p_wide &&
                !(state==CLEAR_TILE && tile_cmd_ready);
    logic [7:0] fine_row,fine_column;
    always_comb begin
        fine_row=0; fine_column=0;
        fine_row[p_addr[21:19]]=p_mark;
        fine_column[p_addr[18:16]]=1'b1;
    end
    always_ff @(posedge clk)
        if (p_end || p_prime) p_fine<=0;
        else for (int i=0;i<64;i++) p_fine[i]<=p_fine[i] || (fine_row[i/8] && fine_column[i%8]);
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset)
        state==COLLECT |-> ps==P_IDLE && !lead && !p_prime && !pause_valid &&
            !p_first_seen && p_fine=='0 && !p_read && !pause_read && !p_waitprobe);
`endif
    wire [3:0] p_stride={1'b0,p_skip}+4'd3;
    always_ff @(posedge clk) begin
        if(p_end) begin
            ps<=P_IDLE;
        end else if(p_prime) begin
            p_keep_x<=p_x;
            p_keep_y<=p_y;
            p_head<=p_head_next;
            p_omit<=0;
            ps<=p_held ? P_CHECK : P_DESCRIPTOR;
            p_links<=0;
            p_any<=0;
            p_issued<=0;
        end else if(p_hazard || p_wide || (state==CLEAR_TILE && tile_cmd_ready))
            ps<=P_IDLE;
        else if(p_cancel) begin
            // Resume at the next unissued primitive. Re-read the active
            // ISP header to rebuild its normal foreground decode context.
            p_block_live<=ps!=P_OBJECT && |p_mask;
            ps<=p_issued ? P_PAUSE : P_IDLE;
        end else begin
            if (p_fire) p_issued<=1;
            case(ps)
                // Once the opaque list is complete the page is immutable.
                // Reuse its cursor for advisory PT and translucent cache
                // fills. These never replace the actual, snooped reads.
                P_DONE: begin
                    ps<=P_HOT_PTR;
                    p_head<=p_head_next;
                    p_any<=p_six;
                end
                P_HOT_PTR: if(local_ahead) begin
                    p_object<=next_object;
                    if(cached_word[31] || |cached_word[1:0]) begin
                        p_any<=0;
                        p_head<=p_head_next;
                        if(!p_any) ps<=P_CLOSED;
                    end else ps<=P_HOT_OBJ;
                end
                P_HOT_OBJ: if(local_ahead) begin
                    p_links<=p_links+1'b1;
                    if (&p_links) ps<=P_CLOSED;
                    else if(cached_word[31:29]==7) begin
                        p_object<=next_object;
                        if(cached_word[28] || |cached_word[1:0]) begin
                            p_any<=0;
                            p_head<=p_head_next;
                            ps<=p_any?P_HOT_PTR:P_CLOSED;
                        end
                    end else if(!cached_word[31] && (cached_word[23:21] inside {1,3,4})) begin
                        p_object<=next_object;
                        p_block<={active_context+cached_word[20:18],cached_word[17:5],5'd0};
                        p_vertex<=cached_word[23] && (|cached_word[26:25]) ? 2 :
                                   |cached_word[29:25] || cached_word[4] ? 1 : 0;
                        p_word<=0;
                        ps<=P_HOT_BLOCK;
                    end else ps<=P_CLOSED;
                end
                P_HOT_BLOCK: if(local_ahead || (p_read && ask_ahead)) begin
                    if(p_vertex==0 || &p_addr[22:7]) ps<=P_HOT_OBJ;
                    else begin
                        p_word<=p_word+7'd32;
                        p_vertex<=p_vertex-1'b1;
                    end
                end
                P_DESCRIPTOR: if(local_ahead) begin
                    p_keep_x<=cached_word[7:2];
                    p_keep_y<=cached_word[13:8];
                    if(cached_word[31] || cached_word[30] || cached_word[28] ||
                       cached_word[7:2]>=28 || cached_word[13:8]>=15) ps<=P_IDLE;
                    else ps<=active_full_range && (|discard_parity) ? P_CHECK : P_POINTER;
                end
                P_CHECK: if(local_ahead) begin
                    p_omit<=cached_word[30]?2'b00:discard_parity;
                    ps<=P_POINTER;
                end
                P_POINTER: if(local_ahead) begin
                    p_object<=next_object;
                    ps<=cached_word[31] || |cached_word[1:0] ? P_IDLE : P_OBJECT;
                end
                P_OBJECT: if(local_ahead) begin
                    p_links<=p_links+1'b1;
                    if(&p_links) ps<=P_IDLE;
                    else if(cached_word[31:29]==7) begin
                        p_object<=next_object;
                        if(cached_word[28]) ps<=p_any ? P_DONE : P_IDLE;
                        else if(|cached_word[1:0]) ps<=P_IDLE;
                    end else if(!cached_word[31] && (cached_word[23:21] inside {1,3,4})) begin
                        p_object<=next_object;
                        p_block<={active_context+cached_word[20:18],cached_word[17:0]};
                        p_shadow<=cached_word[24];
                        p_skip<=cached_word[23:21];
                        p_mask<=cached_word[30:25];
                        p_idx<=0;
                        p_base<=6'd3;
                        ps<=P_HEADER;
                    end else ps<=P_IDLE;
                end
                P_HEADER: if(local_ahead) begin
                    p_mode<=cached_word[28:27];
                    p_always<=cached_word[31:29]==7;
                    p_equal<=cached_word[31:29]==6;
                    ps<=P_MASK;
                end
                P_MASK: if(p_mask==0) ps<=P_OBJECT;
                    else if(!p_mask[5]) begin p_mask<=p_mask<<1; p_idx<=p_idx+1'b1; p_base<=p_base+6'(p_stride); end
                    else begin
                        p_word<={1'b0,p_base};
                        p_vertex<=0;
                        p_field<=0;
                        p_any<=1;
                        ps<=P_WORD;
                    end
                P_WORD: if(local_ahead) begin
                    p_word<=p_word+(p_field==2 ? 7'd1+7'(p_skip) : 7'd1);
                    p_field<=p_field==2?2'd0:p_field+1'b1;
                    if(p_field==2) begin
                        p_vertex<=p_vertex+1'b1;
                        if(p_vertex==2) ps<=P_VERTEX_OK;
                    end
                end
                P_VERTEX_OK: if(p_outside) begin
                    p_mask<=p_mask<<1; p_idx<=p_idx+1'b1; p_base<=p_base+6'(p_stride); ps<=P_MASK;
                end else ps<=P_ISSUE;
                P_ISSUE: if(p_fire) begin
                    p_mask<=p_mask<<1; p_idx<=p_idx+1'b1; p_base<=p_base+6'(p_stride); ps<=P_MASK;
                end
                P_PAUSE: if (p_window) ps<=p_block_live ? P_HEADER : P_OBJECT;
                default: ;
            endcase
        end
    end
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset)
        ask_ahead |-> !request_region && !region_valid && !region_return);
    assert property (@(posedge clk) disable iff (reset)
        scene_valid && ahead |-> !bin_owner && !scene_write && !external_region);
    assert property (@(posedge clk) disable iff (reset)
        p_read |-> !local_region && !deliver_region);
    assert property (@(posedge clk) disable iff (reset)
        local_ahead && region_snoop |-> region_snoop_line != p_addr[21:4]);
`endif


    wire walk_wants_port = region_active && !walk_local && (walk_known || !region_line_available);
    wire choose_bin = bin_valid && !ta_reset && (gathering || !walk_wants_port || !bin_owner);
`ifdef VERILATOR
    always_ff @(posedge clk) if (!reset) begin
        if (side_read && !probe_tail) assert (pause_source == pause_read);
        if (region_active && (!scene_valid || bin_owner || ahead)) begin
            assert (region_address[22:4] == walk_line);
            assert ({walk_hit, walk_known} == {region_hit, lookup_known});
        end
        if (bin_owner && !gathering) assert (request_region == walk_wants_port);
        assert (choose_bin == (bin_valid && !ta_reset && (gathering || !request_region || !bin_owner)));
    end
`endif
    // APPEND always advances to a single adjacent terminator. Keep the
    // terminator as the retirement fence. Never gather across a line.
    logic opb_append;
    // A non-final ISP line can release the binner at launch. While it
    // drains, fill the next line, stopping before its launch word.
    // The aligned 64-byte bank window maps to one aligned 128-byte
    // physical window. No burst can cross a bank or a 4 KiB boundary.
    // Adjacent APPEND and TERMINATE can share the existing packet
    // even when they occupy two AXI beats within the same 64-byte line.
    wire pack_end = (&bin_address[5:2]) ||
                    (bin_parameter_write ? parameter_tail : !opb_append);
    wire pack_word = COMBINE_ISP_WRITES && choose_bin &&
                     (bin_parameter_write || opb_append || gathering) && bin_address[1:0] == 0 &&
                     (!scene_valid || (posted_line && !scene_cancelled && !pack_end));
    // Once a full packet changes banks it cannot be overwritten.
    // Run bounds, the next mask and tail lookup behind the held grant.
    // Neither strip retirement nor list changes can pass that bank.
    wire post_line = pack_word && pack_end;
    always_ff @(posedge clk) if (pack_word) pack_page <= bin_address[21:18];

    wire bin_buffered = pack_word && (!pack_end || post_line);
    wire bin_owned = scene_valid && bin_owner && !scene_cancelled && !ta_reset && !posted_line;
    wire bin_completed = bin_owned && scene_complete;
    // Roster invalidation only sees accepted writes. Keep the read
    // bypass off the combinational path into modifier cancellation.
    wire bin_stored = bin_owned && scene_ready && scene_write;
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset)
        scene_read_hit |-> scene_valid && !scene_write && !scene_ready);
    assert property (@(posedge clk) disable iff (reset)
        bin_stored == (bin_completed && scene_write));
`endif
    if (COMBINE_ISP_WRITES) begin : isp_pack
        // The collecting and active packets always use opposite banks.
        // Closing a packet transfers the bank even when the binner
        // proceeds at once. Only the original acknowledgement retires
        // it, including an outstanding request at TA reset.
        logic fill_bank;
        wire [1:0] first_beat = |scene_pack_mask[3:0] ? 0 :
                                |scene_pack_mask[7:4] ? 1 :
                                |scene_pack_mask[11:8] ? 2 : 3;
        // The adapter predicts the one beat it will use at the next
        // rising edge. Zero always requests the head. A zero mask
        // remains a don't-care until a packet is transferred.
        wire [15:0] post_mask = collecting | (16'b1 << bin_address[5:2]);
        wire retire = reset || (scene_valid && scene_complete);
        wire [1:0] post_head = |post_mask[3:0] ? 0 :
                               |post_mask[7:4] ? 1 :
                               |post_mask[11:8] ? 2 : 3;
        wire [1:0] head_after = retire ? 2'd3 : post_line ? post_head : first_beat;
        wire bank_after = reset || (fill_bank == post_line);
        wire [2:0] read_slot = {bank_after, scene_pack_prefetch == 0 ? head_after : scene_pack_prefetch};
        wire [2:0] write_slot = {fill_bank,bin_address[5:4]};
        // The adapter picks the read quarter on the other side of a
        // clock crossing. Capture that choice with the RAM read. Resolve
        // any same-bank alias alongside the registered data, so scheduling
        // the next packet does not also drive the four lane bypasses.
        logic [1:0] read_quarter_q, write_quarter_q;
        logic [31:0] written_data;
        always_ff @(posedge clk) begin
            read_quarter_q <= read_slot[1:0];
            write_quarter_q <= write_slot[1:0];
            if (pack_word) written_data <= bin_wdata;
        end
`ifdef VERILATOR
        wire [1:0] read_beat = scene_pack_next == 0 ? first_beat : scene_pack_next;
        assert property (@(posedge clk) disable iff (reset)
            !$past(reset) |-> scene_pack_next == $past(scene_pack_prefetch));
`endif
        always_ff @(posedge clk) begin
            if (reset) fill_bank <= 0;
            else if (pack_word && pack_end) fill_bank <= !fill_bank;
        end
`ifdef VERILATOR
        logic [511:0] all_quarters;
`endif
        for (genvar lane=0;lane<4;lane++) begin : quarters
            // The closing write may supply the next head through the bypass.
            (* ramstyle = "M20K, no_rw_check" *) logic [31:0] slots [8];
            wire updating = pack_word && bin_address[3:2] == 2'(lane);
            logic [31:0] read_q;
            logic same_bank_write;
            wire collision = same_bank_write && read_quarter_q == write_quarter_q;
            always_ff @(posedge clk) begin
                if (updating) slots[write_slot] <= bin_wdata;
                // The bypass owns this lane on a mixed-port collision.
                // Its RAM output is then unused until the following read.
                read_q <= slots[read_slot];
                same_bank_write <= updating && write_slot[2] == read_slot[2];
            end
`ifdef VERILATOR
            assert property (@(posedge clk) disable iff (reset)
                !$past(reset) |-> collision == $past(updating && write_slot == read_slot));
`endif
            assign scene_pack_data[32*lane+:32] = collision ? written_data : read_q;
`ifdef VERILATOR
            for (genvar q=0;q<4;q++)
                assign all_quarters[128*q+32*lane+:32] = slots[{!fill_bank,2'(q)}];
`endif
        end
        always_ff @(posedge clk) begin
            if (reset || ta_reset || (pack_word && pack_end))
                collecting <= 0;
            else if (pack_word)
                collecting <= post_mask;
            if (reset || (scene_valid && scene_complete)) begin
                scene_pack_mask <= 0;
                posted_line <= 0;
            end else if (pack_word && pack_end) begin
                scene_pack_mask <= post_mask;
                posted_line <= post_line;
            end
        end
`ifdef VERILATOR
        // Recreate the prior packet snapshot independent of the banks.
        logic [511:0] reference_data, reference_partial;
        always_ff @(posedge clk) begin
            if (!reset && pack_word && !pack_end)
                reference_partial[32*bin_address[5:2]+:32] <= bin_wdata;
            if (!reset && pack_word && pack_end) begin
                reference_data <= reference_partial;
                reference_data[32*bin_address[5:2]+:32] <= bin_wdata;
            end
        end
        for (genvar word=0;word<16;word++)
            assert property (@(posedge clk) disable iff (reset)
                scene_pack_mask[word] |-> all_quarters[32*word+:32]==reference_data[32*word+:32]);
        assert property (@(posedge clk) disable iff (reset)
            |scene_pack_mask |-> scene_pack_data == all_quarters[128*read_beat+:128]);
        assert property (@(posedge clk) disable iff (reset)
            scene_valid && (scene_cancelled || ta_reset) |-> !bin_completed);
        assert property (@(posedge clk) disable iff (reset)
            ta_reset |=> !gathering);
        logic [22:6] pack_line;
        always_ff @(posedge clk) if (pack_word) pack_line <= bin_address[22:6];
        assert property (@(posedge clk) disable iff (reset || ta_reset)
            gathering && local_region |-> region_address[21:6] != pack_line[21:6]);
        assert property (@(posedge clk) disable iff (reset || ta_reset)
            gathering |-> bin_valid && bin_address[22:6] == pack_line &&
                          !collecting[bin_address[5:2]]);
        assert property (@(posedge clk) disable iff (reset || ta_reset)
            (gathering || (|scene_pack_mask && !scene_cancelled)) |-> !frame_begin && !(|list_done));
        assert property (@(posedge clk) disable iff (reset)
            scene_valid && !scene_complete |=> $stable({scene_pack_mask, all_quarters}));
        assert property (@(posedge clk) disable iff (reset)
            post_line |-> !scene_valid && bin_write &&
            (bin_parameter_write || opb_append || gathering));
        assert property (@(posedge clk) disable iff (reset)
            posted_line |-> scene_valid && bin_owner && scene_write && !bin_completed &&
                           !strip_ready && !bin_idle && !frame_begin && !reset_lists);
        assert property (@(posedge clk) disable iff (reset)
            posted_line && !scene_complete |=> posted_line &&
                $stable({scene_address,scene_wdata,scene_write,scene_pack_mask}));
        assert property (@(posedge clk) disable iff (reset || ta_reset)
            post_line |=> posted_line);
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
            ahead <= 0;
            scene_cancelled <= 0;
            bin_write_context <= 0;
            bin_write_parameter <= 0;
        end else if (!scene_valid) begin
            if ((!bin_buffered || post_line) && (choose_bin || (request_region && !gathering && !filling_region) || ask_ahead)) begin
                scene_valid <= 1;
                bin_owner <= choose_bin;
                ahead <= ask_ahead;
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
            if (scene_complete) scene_valid <= 0;
        end
    end
    fes_holly_ta #(.TILE_BOUNDS_ONLY(1'b1),.MODIFIER_VOLUMES(MODIFIER_VOLUMES)) decoder (
        .clk,.reset(reset || ta_reset),.new_list(reset_lists),.valid(decoder_valid),.last(ta_last),.may_stage(stage_allowed),
        .ready(decoder_ready),.idle(ta_idle),.data(ta_data),.strip_valid,.strip_ready(release_strip),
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
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset || ta_reset)
        accept_strip && wait_retire |-> strip_valid && retire_head && !modifier_record_valid &&
            !list[0] && list <= 4 && !modifier_header_valid && !modifier_list_end);
    assert property (@(posedge clk) disable iff (reset || ta_reset)
        held_strip |-> !bin_idle && !bin_parameter_write && !list[0] && list <= 4 &&
         !frame_begin && !reset_lists && !modifier_record_valid && !(|list_done));
    assert property (@(posedge clk) disable iff (reset || ta_reset)
        held_strip && ta_idle && ta_valid && ta_ready |->
           ta_data[31:29] inside {3'd4,3'd5,3'd7});
`endif
    fes_holly_bin binning (
        .write_fence(wait_retire), .early_release(retire_head),
        .clk,.reset(reset || ta_reset),.opb_external_write_pages,
        .init(fresh_submission),.continuation(continued_submission),
        .ol_base(pending.ol_base), .ol_limit(pending.ol_limit), .isp_base(pending.isp_base),
        .isp_limit(pending.isp_limit), .opb_init(pending.opb_init), .clip_x(pending.clip_x),
        .clip_y(pending.clip_y), .alloc(pending.alloc),.strip_valid(strip_valid && !held_strip),.strip_ready(accept_strip),
        .strip_size(retired_size),.list,.textured(held_strip ? held_textured : textured),
        .shadow(held_strip ? held_shadow : shadow),
        .read_vertex,.read_field,.vertex_word,
        .isp({isp[31:25],held_strip ? held_offset : isp[24],isp[23:0]}),.tsp,.tcw,.vx,.vy,.finite_vertex,
        .user_clip_mode(bin_clip[21:20]),.user_xmin(bin_clip[19:14]),.user_xmax(bin_clip[13:8]),
        .user_ymin(bin_clip[7:4]),.user_ymax(bin_clip[3:0]),.idle(slot_idle),.fault(bin_fault),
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
            .bin_write_valid(bin_buffered || bin_stored),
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
    always_ff @(posedge clk) if (state == POSITION || state == REGIONS) begin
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

    // On a complete visibility page swap the owner and depth stores are
    // valid on the next edge. Color and modifier clearing use independent
    // memories. Pull owner records forward, retaining the normal draw gate.
    logic ready_tags;
    always_ff @(posedge clk) begin
        if (reset || raster_flush || frame_begin) ready_tags <= 0;
        else if (tile_cmd_ready) ready_tags <= p_commit && p_complete;
    end
    fes_holly_region #(.TILES_X(TILES_X), .TILES_Y(TILES_Y), .TAG_LANES(4), .MODIFIER_VOLUMES(MODIFIER_VOLUMES)) regions (
        .clk,.reset(reset || isp_reset),.start(frame_begin),.region_base(pending_region),.render_context(pending_render_context),
        .clamp_supported(active_clamp_supported), .color_clamp,
        .discard_parity, .omitted_rows,
        .full_color_range(active_full_range),
        .stride_32(pending_texture_stride),
        .six_words(pending_six),.feed_presort(pending_feed_presort),.background_tag(pending_background_tag),.background_depth(pending_background_depth),.p_prime,.p_window,.p_x,.p_y,.p_six,.p_held,.p_commit,.p_coord(p_decode),
        .p_resume(ps==P_PAUSE),.p_block_live,.p_object,.p_block,.p_mask,.p_idx,.p_skip,.p_shadow,.p_rdata(cached_word),.p_screen,.p_record(local_ahead && ps==P_WORD),.p_slot({p_vertex,p_field}),
        .valid(region_valid),.line_step,.lead,.lead_index,.address(walk_address),.demand_line,.ready(!probe_tail && (deliver_region || local_region)),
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
        .accepted,.sorted_translucent,.punch_through,.fog_mode,.mip_d_adjust,.regular_bilinear,.raster_idle(tile_cmd_ready || ready_tags),.tag_read,.tag_address,.tag_data,.span_first,.span_last_x,.visibility,.resolve,.repeat_decoded,.primitive_tag,.tile_x,.tile_y,.triangle(stored),.tile_adjusted_x,.tile_adjusted_y,.tile_adjusted_bad,.depth_narrow,.depth_nonzero,.texture_depth, .material(stored_material),.argb(stored_argb),.offset_argb(stored_offset),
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

`ifdef VERILATOR
    // Keep outlying coordinates in the supported tile-local guard band.
    // The tile rejection below still uses the unclamped coordinates.
    // A tile origin is nonnegative and strictly smaller than 2^25,
    // so x-origin fits in 27 signed bits and cannot overflow high.
    // The top two bits differ only at the negative saturation limit.
    logic [2:0] x_clamped, y_clamped;
    function automatic logic signed [25:0] guard_band(input logic signed [26:0] value);
        return (value[26]^value[25]) ? 26'sh2000000 : value[25:0];
    endfunction
    wire signed [27:0] tile_origin_x = stored_wide ? $signed({11'b0, tile_x, 11'b0}) : $signed({3'b0, tile_x, 19'b0});
    wire signed [27:0] tile_origin_y = stored_wide ? $signed({11'b0, tile_y, 11'b0}) : $signed({3'b0, tile_y, 19'b0});
`endif
    // A tile origin is a multiple of 32 pixel widths. Decode both bounds
    // on the saturated coordinate (any clamp remains negative). Its
    // low bits are the fractional pixel and need no comparator carry.
    function automatic logic [1:0] tile_edge(input logic signed [26:0] point,input logic coarse);
        logic negative, near_origin, on_row, beyond_pixel;
        negative=point[26];
        near_origin=coarse ? !(|point[25:11]) : !(|point[25:19]);
        on_row=coarse ? (|point[10:5]) : (|point[18:13]);
        beyond_pixel=coarse ? (&point[10:5] && (|point[4:0])) :
                            (&point[18:13] && (|point[12:0]));
        return {negative || (near_origin && !on_row),
                !negative && (!near_origin || beyond_pixel)};
    endfunction
    always_ff @(posedge clk) if (state == POSITION || state == REGIONS) begin
        tile_wide <= stored_wide;
        tile_bad <= tile_adjusted_bad;
        tile_vertex_x <= tile_adjusted_x;
        tile_vertex_y <= tile_adjusted_y;
    end
    for (genvar i = 0; i < 3; ++i) begin : vertex
        always_ff @(posedge clk) if (state == POSITION || state == REGIONS) begin
            {x_below[i],x_above[i]} <= tile_edge(27'($signed(tile_adjusted_x[i])),stored_wide);
            {y_below[i],y_above[i]} <= tile_edge(27'($signed(tile_adjusted_y[i])),stored_wide);
        end
    end
`ifdef VERILATOR
    // Cross-check against the unmodified global vertices, including
    // off-tile rejection, ROAD eligibility, and stalls before issue.
    wire check_position = !reset && (state inside {BOUNDS, CAPTION_WAIT, ISSUE});
    for (genvar n=0; n<3; n++) begin : location_reference
        logic signed [27:0] old_x, old_y;
        always_ff @(posedge clk) begin
            if (state==POSITION || state==REGIONS) begin
                old_x <= 28'($signed(stored[26*n+:26])) - tile_origin_x;
                old_y <= 28'($signed(stored[78+26*n+:26])) - tile_origin_y;
            end
            if (check_position) begin
                assert (old_x <= 28'sd33554431 && old_x >= -28'sd67108864);
                assert (old_y <= 28'sd33554431 && old_y >= -28'sd67108864);
                assert (tile_vertex_x[n] == guard_band(old_x[26:0]));
                assert (tile_vertex_y[n] == guard_band(old_y[26:0]));
                assert (tile_vertex_x[n] == (old_x < -28'sd33554432 ? 26'sh2000000 : old_x[25:0]));
                assert (tile_vertex_y[n] == (old_y < -28'sd33554432 ? 26'sh2000000 : old_y[25:0]));
                assert ({x_below[n],x_above[n]} == tile_edge(old_x[26:0],tile_wide));
                assert ({y_below[n],y_above[n]} == tile_edge(old_y[26:0],tile_wide));
            end
        end
        assign x_clamped[n] = old_x!=28'($signed(tile_vertex_x[n]));
        assign y_clamped[n] = old_y!=28'($signed(tile_vertex_y[n]));
    end
    always_ff @(posedge clk) if (check_position) assert(tile_bad==((|x_clamped)||(|y_clamped)));
`endif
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
        .p_prime,.p_commit,.p_offer,.p_fire,.p_cancel(p_drop),.p_feed,.p_posted,.p_cull,.p_equal,.p_always,
        .p_tag,.p_x(p_keep_x),.p_y(p_keep_y),.p_local_x,.p_local_y,.p_omit,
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
        .depth_drop(state == BOUNDS && outside_tile && !resolve),
        .depth_tile_x(tile_x),.depth_tile_y(tile_y),
`endif
        .tri_x(tile_vertex_x), .tri_y(tile_vertex_y), .tri_depth(stored[251:156]), .depth_narrow, .depth_nonzero,
        .wide_coordinates(tile_wide),
        .road_geometry_ok(!tile_bad),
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

`ifdef FES_DE25_HOLLY_FP_DEPTH
    // A negative depth clears the register, as reset does.
    wire write_background = reg_valid && reg_word == 7'h22;
    always_ff @(posedge clk) begin
        if (reset || (write_background && reg_data[31])) background_depth <= 0;
        else if (write_background) background_depth <= {1'b0,reg_data[30:0]};
    end
`endif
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
`ifndef FES_DE25_HOLLY_FP_DEPTH
            background_depth <= 0;
`endif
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
`ifndef FES_DE25_HOLLY_FP_DEPTH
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
                pending_full_range <= clamp_alpha_zero && clamp_alpha_full &&
                                      !(|clamp_min_rgb) && &clamp_max_rgb;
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
            if (strip_ready) counts[submit_context] <= counts[submit_context] + 20'(retired_size) - 2;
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
                    active_full_range <= pending_full_range;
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
                    else if (draw) begin
                        // Unclipped opaque vertices are stable on the first
                        // DRAW cycle, including final Z forwarding.
                        state <= visibility || resolve ? BOUNDS : POSITION;
                    end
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
        deliver_region |-> (region_valid || probe_tail) && $stable(probe_tail ? probe_address : walk_address));
    // Soft reset cancels the consumer. An already published VRAM transaction
    // retains its owner, address and payload until the ordinary acknowledgement.
    assert property (@(posedge clk) disable iff (reset)
        scene_valid && !scene_complete |=> scene_valid && $stable({scene_write, scene_address, scene_wdata}));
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

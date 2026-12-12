module fes_holly_frame #(
    parameter int TILES_X = 20,
    parameter int TILES_Y = 15
) (
    output logic perspective_dividing,
    input  logic clk, reset, ta_reset, isp_reset, list_init, start,
    input  logic row_pending,
    input  logic [3:0] render_context,
    input  logic ta_valid, ta_last,
    output logic ta_ready,
    input  logic [31:0] ta_data,
    output logic [4:0] list_done,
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
    input logic [7:0] opb_external_write_pages,
    input logic scene_ready,
    input logic [31:0] scene_rdata,
    input logic region_line_available, region_snoop,
    input logic [17:0] region_snoop_line,
    output logic [19:0] primitive_count,
    output logic frame_begin, frame_valid, frame_done, fault,
    output logic [4:0] trace_bin,
    input  logic frame_ready, texture_half_offset, texture_invalidate, texture_write,
    input  logic [24:2] texture_write_word,
    input  logic [2:0] texture_write_span,
    output logic texture_valid,
    input  logic texture_ready,
    output logic [28:0] texture_address,
    input  logic [255:0] texture_data,
    output logic [9:0] frame_x,
    output logic [8:0] frame_y,
    output logic [23:0] frame_rgb,
    output logic [15:0] frame_color
);
    typedef enum logic [2:0] {COLLECT, REGIONS, CLEAR_TILE, POSITION, BOUNDS, ISSUE, FINISH} state_t;
    state_t state;
    logic start_pending, init_pending, reset_lists, frame_fault, list_queue_fault, ta_fault;
    logic bin_owner, scene_cancelled;
    logic abort_pending, raster_flush, raster_done, cache_read_valid, texture_held;
    logic submit_has_packets, defer_list_clear;
    logic [22:0] submit_isp_base, submit_ol_base;
    logic ta_idle, decoder_ready, decoder_valid;
    logic [268:0] stored;
    logic [2:0][23:0] texture_depth;
    logic [2:1][31:0] stored_argb;
    logic [2:0][31:0] stored_offset;
    logic [107:0] stored_uv;
    logic [1:0] stored_uv_half;
    logic regular_bilinear;
    logic [88:0] stored_material;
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
    logic dither, pending_dither, active_dither;
    logic feed_presort, pending_feed_presort;
    logic [4:0] texture_stride, pending_texture_stride;
    logic six_words,pending_six,continuation,continue_pending;
    logic [7:0] alpha_ref, pending_alpha_ref, active_alpha_ref;
    logic [23:0] fog_rgb, pending_fog_rgb, active_fog_rgb;
    logic [23:0] vertex_fog_rgb, pending_vertex_fog_rgb, active_vertex_fog_rgb;
    logic [1:0] palette_format, pending_palette_format, active_palette_format;
    logic [15:0] fog_density, pending_fog_density, active_fog_density;
    logic [1:0] fog_mode;
    logic clamp_min_zero, clamp_max_full, pending_full_range, active_full_range;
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
    logic [22:0] bin_address,region_address;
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
    logic [31:0] clear_argb, clear_depth;
    logic [26:0] primitive_tag;
    logic tag_read;
    logic [9:0] tag_address, span_first;
    logic [4:0] span_last_x;
    logic [3:0][27:0] tag_data;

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
            raster_flush <= (isp_reset || abort_pending) && (!texture_valid || texture_ready);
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
    // A region hit may retire while the binner owns the external port. An
    // outstanding write to this physical beat must reach the snoop first.
    logic region_hit, lookup_known;
    logic [31:0] cached_word;
    wire bin_writing_line = scene_valid && bin_owner && scene_write &&
                            scene_address[21:4] == region_address[21:4];
    wire region_active = region_valid && !aborting;
    wire local_region = region_active && region_line_available && region_hit &&
                        (!scene_valid || bin_owner) && !bin_writing_line;
    wire request_region = region_active && !local_region && (lookup_known || !region_line_available);
    wire external_region = scene_valid && scene_ready && !bin_owner && !scene_cancelled && !aborting;
    fes_holly_region_line region_line (
        .clk, .reset(reset || isp_reset || !region_line_available),
        .fill(external_region && region_line_available), .fill_line(scene_address[21:4]),
        .fill_data(texture_data), .snoop(region_snoop), .snoop_line(region_snoop_line),
        .read_address(region_address[22:2]), .hit(region_hit), .known(lookup_known), .data(cached_word)
    );
    wire choose_bin = bin_valid && !ta_reset && (!request_region || !bin_owner);
    always_ff @(posedge clk) begin
        if (reset) begin
            scene_valid <= 0;
            bin_owner <= 0;
            scene_cancelled <= 0;
        end else if (!scene_valid) begin
            if (choose_bin || request_region) begin
                scene_valid <= 1;
                bin_owner <= choose_bin;
                scene_cancelled <= 0;
                scene_address <= choose_bin ? bin_address : region_address;
                scene_write <= choose_bin && bin_write;
                scene_wdata <= bin_wdata;
            end
        end else begin
            if ((ta_reset && bin_owner) || (isp_reset && !bin_owner)) scene_cancelled <= 1;
            if (scene_ready) scene_valid <= 0;
        end
    end
    fes_holly_ta decoder (
        .clk,.reset(reset || ta_reset),.new_list(reset_lists),.valid(decoder_valid),.last(ta_last),
        .ready(decoder_ready),.idle(ta_idle),.data(ta_data),.strip_valid,.strip_ready,
        .strip_size,.list,.textured,.shadow,.read_vertex,.read_field,.vertex_word,.isp,.tsp,.tcw,.vx,.vy,.finite_vertex,
        .user_clip_mode,.user_xmin,.user_xmax,.user_ymin,.user_ymax,.list_done,.fault(ta_fault)
    );
    fes_holly_bin binning (
        .clk,.reset(reset || ta_reset),.opb_external_write_pages,
        .init((reset_lists && init_pending && !keep_submitted) || start_deferred_clear),
        .continuation(reset_lists && continue_pending),
        .ol_base(pending.ol_base), .ol_limit(pending.ol_limit), .isp_base(pending.isp_base),
        .isp_limit(pending.isp_limit), .opb_init(pending.opb_init), .clip_x(pending.clip_x),
        .clip_y(pending.clip_y), .alloc(pending.alloc),.strip_valid,.strip_ready,.strip_size,.list,.textured,.shadow,
        .read_vertex,.read_field,.vertex_word,.isp,.tsp,.tcw,.vx,.vy,.finite_vertex,
        .user_clip_mode,.user_xmin,.user_xmax,.user_ymin,.user_ymax,.idle(bin_idle),.fault(bin_fault),
        .progress(parameter_progress),.itp,.next_opb,.valid(bin_valid),.write(bin_write),.address(bin_address),
        .wdata(bin_wdata),.ready(scene_valid && scene_ready && bin_owner && !scene_cancelled),.rdata(scene_rdata)
    );
    fes_holly_region #(.TILES_X(TILES_X), .TILES_Y(TILES_Y), .TAG_LANES(4)) regions (
        .clk,.reset(reset || isp_reset),.start(frame_begin),.region_base(pending_region),.render_context(pending_render_context),
        .full_color_range(active_full_range),
        .stride_32(pending_texture_stride),
        .six_words(pending_six),.feed_presort(pending_feed_presort),.background_tag(pending_background_tag),.background_depth(pending_background_depth),.valid(region_valid),.address(region_address),.ready(external_region || local_region),
        .rdata(local_region ? cached_word : scene_rdata),
        .batch_line_available(region_line_available), .batch_snoop(region_snoop),
        .batch_snoop_line(region_snoop_line), .batch_allow_hit(!aborting && !bin_writing_line),
        .clear_argb,.clear_depth,.clear_tile,.draw,.write_tile,.done(region_done),.fault(region_fault),
        .accepted,.sorted_translucent,.punch_through,.fog_mode,.mip_d_adjust,.regular_bilinear,.raster_idle(tile_cmd_ready),.tag_read,.tag_address,.tag_data,.span_first,.span_last_x,.visibility,.resolve,.repeat_decoded,.primitive_tag,.tile_x,.tile_y,.triangle(stored),.texture_depth, .material(stored_material),.argb(stored_argb),.offset_argb(stored_offset),
        .wide_coordinates(stored_wide),.uv_half(stored_uv_half),.u(stored_uv[107:54]),.v(stored_uv[53:0])
    );
    assign accepted = (state == CLEAR_TILE && tile_cmd_ready) || (state == ISSUE && tile_cmd_ready && !bank_conflict) ||
                      (state == BOUNDS && outside_tile) || seal_tile;

    // Keep outlying coordinates in the supported tile-local guard band.
    // The tile rejection below still uses the unclamped coordinates.
    function automatic logic signed [25:0] guard_band(input logic signed [27:0] value);
        if (value > 28'sd33554431) return 26'sh1ffffff;
        if (value < -28'sd33554432) return 26'sh2000000;
        return value[25:0];
    endfunction
    wire signed [27:0] tile_origin_x = stored_wide ? $signed({9'b0, tile_x, 13'b0}) : $signed({3'b0, tile_x, 19'b0});
    wire signed [27:0] tile_origin_y = stored_wide ? $signed({9'b0, tile_y, 13'b0}) : $signed({3'b0, tile_y, 19'b0});
    wire signed [27:0] first_center = tile_wide ? 28'sd128 : 28'sd8192;
    wire signed [27:0] last_center = tile_wide ? 28'sd8064 : 28'sd516096;
    always_ff @(posedge clk) if (state == POSITION) tile_wide <= stored_wide;
    for (genvar i = 0; i < 3; ++i) begin : vertex
        always_ff @(posedge clk) if (state == POSITION) begin
            local_x[i] <= 28'($signed(stored[26*i+:26])) - tile_origin_x;
            local_y[i] <= 28'($signed(stored[78+26*i+:26])) - tile_origin_y;
        end
        assign tile_vertex_x[i] = guard_band(local_x[i]);
        assign tile_vertex_y[i] = guard_band(local_y[i]);
        assign x_below[i] = $signed(local_x[i]) < first_center;
        assign x_above[i] = $signed(local_x[i]) > last_center;
        assign y_below[i] = $signed(local_y[i]) < first_center;
        assign y_above[i] = $signed(local_y[i]) > last_center;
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

    fes_holly_opaque #(.TEXTURES(1), .TAG_LANES(4)) raster (
        .perspective_dividing,
        .clk, .reset(reset || raster_flush), .dither(active_dither), .cmd_valid(tile_cmd_valid), .cmd_ready(tile_cmd_ready), .cmd_op(tile_cmd),
        .cmd_x(5'd0), .cmd_y(5'd0), .cmd_color(state == ISSUE ? stored[267:252] : 16'd0),
        .visibility, .resolve, .repeat_decoded, .sorted_translucent, .punch_through, .alpha_ref(active_alpha_ref),
        .fog_mode, .mip_d_adjust, .regular_bilinear, .fog_rgb(active_fog_rgb), .vertex_fog_rgb(active_vertex_fog_rgb), .fog_density(active_fog_density),
        .palette_wstrb, .palette_word, .palette_data, .palette_format(active_palette_format),
        .fog_table_wstrb, .fog_table_data, .fog_table_word,
        .tag_read, .tag_address, .tag_data, .span_first, .span_last_x, .primitive_tag, .clear_argb, .clear_depth, .cmd_depth_equal(stored[268]),
        .tri_x(tile_vertex_x), .tri_y(tile_vertex_y), .tri_depth(stored[251:156]), .wide_coordinates(tile_wide),
        .tri_uv_half(stored_uv_half), .tri_u(stored_uv[107:54]), .tri_v(stored_uv[53:0]), .tri_argb(stored_argb), .tri_offset(stored_offset), .texture_depth, .material(stored_material),
        .texture_half_offset, .texture_invalidate, .texture_write, .texture_write_word, .texture_write_span,
        .texture_valid(cache_read_valid), .texture_ready(texture_ready && allow_texture), .texture_address, .texture_data,
        .draw_bank, .drain_bank, .drain_read, .drain_address(read_address),
        .pixel_valid(tile_pixel_valid), .pixel_ready(tile_pixel_ready),
        .pixel_rgb(frame_rgb), .pixel_color(frame_color), .pixel_depth(unused_pixel_depth)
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
            dither <= 0;
            background_tag <= 0;
            background_depth <= 0;
            alpha_ref <= 8'hff;
            fog_rgb <= 0;
            vertex_fog_rgb <= 0;
            fog_density <= 0;
            // PVR config resets both clamp registers to zero.
            clamp_min_zero <= 1;
            clamp_max_full <= 0;
            palette_format <= 0;
            frame_fault <= 0;
            list_queue_fault <= 0;
            for (int i=0;i<8;i++) counts[i] <= 0;
        end else begin
            if (reg_valid) case (reg_word)
                7'h0b: region_base <= reg_data[22:0];
                7'h12: dither <= reg_data[3] && reg_data[2:0] == 1;
                7'h1f: six_words <= reg_data[21];
                7'h22: background_depth <= fes_holly_coords::depth_fixed(reg_data);
                7'h23: background_tag <= reg_data[26:0];
                7'h26: feed_presort <= reg_data[0];
                7'h2c: fog_rgb <= reg_data[23:0];
                7'h2d: vertex_fog_rgb <= reg_data[23:0];
                7'h2e: fog_density <= reg_data[15:0];
                7'h2f: clamp_max_full <= &reg_data;
                7'h30: clamp_min_zero <= reg_data == 0;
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
                pending_dither <= dither;
                pending_alpha_ref <= alpha_ref;
                pending_fog_rgb <= fog_rgb;
                pending_vertex_fog_rgb <= vertex_fog_rgb;
                pending_fog_density <= fog_density;
                pending_full_range <= clamp_min_zero && clamp_max_full;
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
                    active_dither <= pending_dither;
                    active_alpha_ref <= pending_alpha_ref;
                    active_fog_rgb <= pending_fog_rgb;
                    active_vertex_fog_rgb <= pending_vertex_fog_rgb;
                    active_fog_density <= pending_fog_density;
                    active_full_range <= pending_full_range;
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
                BOUNDS: if (outside_tile) state <= REGIONS;
                        else state <= ISSUE;
                ISSUE: if (tile_cmd_ready && !bank_conflict) state <= REGIONS;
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

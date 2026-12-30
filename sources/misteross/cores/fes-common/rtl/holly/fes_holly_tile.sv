// One 32x32 tile with unsigned reciprocal depth and optional ARGB accumulation.
module fes_holly_tile #(parameter bit BLENDING = 0, parameter bit DEPTH_PLANE = 1, parameter int TAG_LANES = 1, parameter bit VIS_PAIR = 0, parameter bit MODIFIER_VOLUMES = 0) (
    input logic p_prime,p_commit,p_fragment,
    input logic [31:0] p_clear_depth,
    output logic p_cleared,
    input  logic               clk, reset, dither, argb1555,
    input  logic [7:0]         fb_alpha_threshold,
    input  logic               cmd_valid,
    output logic               cmd_ready,
    input  logic               draw_fast, draw_blend,
    input  logic [9:0]         draw_address,
    output logic               draw_ready,
    input  logic               context_fast,
    input  logic [9:0]         context_address,
    output logic               context_ready,
    input  logic [1:0]         cmd_op,
    input  logic               visibility,
    input  logic               cmd_visibility_pair,
    input  logic [31:0]        cmd_depth_pair,
    input  logic [26:0]        primitive_tag,
    input logic prefetch_depth, carried_depth, early_test, output logic z_ready,
    input logic [9:0] prefetch_address,
    output logic prefetch_grant, prefetch_return,
    input logic tag_read,
    input logic [9:0] tag_address,
    input logic [1:0] tag_rows,
    output logic [10:0] z_floor,
    output logic [TAG_LANES-1:0][27:0] tag_data,
    input  logic [4:0]         cmd_x, cmd_y,
    input  logic [15:0]        cmd_color,
    input  logic [31:0]        cmd_depth,
    input  logic               cmd_depth_equal, cmd_blend, cmd_keep_depth, cmd_depth_always,
    input  logic [3:0]         cmd_blend_mode,
    input  logic [31:0]        cmd_argb,
    input  logic [1:0]         cmd_fog_mode, fog_table_wstrb,
    input  logic [23:0]        fog_rgb, vertex_fog_rgb,
    input  logic [7:0]         cmd_fog_alpha,
    input  logic [15:0]        fog_density, fog_table_data,
    input  logic [6:0]         fog_table_word,
    input  logic signed [31:0] cmd_dx, cmd_dy,
    input  logic               draw_bank, drain_bank, drain_read,
    input  logic [9:0]         drain_address,
    output logic               pixel_valid,
    input  logic               pixel_ready,
    output logic [23:0]        pixel_rgb,
    output logic [15:0]        pixel_color,
    output logic [31:0]        pixel_depth,
    input logic modifier_fragment, modifier_or, shadow_seed, shadow_receiver,
    input logic shadow_command_valid,
    input logic [1:0] shadow_command,
    input logic [7:0] shadow_scale,
    output logic shadow_command_ready
);
    localparam logic [1:0] CLEAR_TILE = 0, WRITE_FRAGMENT = 1, READ_PIXEL = 2;
    typedef enum logic [3:0] {IDLE, CLEAR, MULTIPLY, INTERPOLATE, DEPTH_TEST, READOUT,
                              FOG_WAIT, BLEND_WRITE} state_t;
    state_t state;

    localparam int COLOR_WIDTH = BLENDING ? 32 : 16;
    localparam int WIDTH = 32 + COLOR_WIDTH;
    logic [9:0] address;
    wire [9:0] command_address = {cmd_y, cmd_x};

    logic [31:0] base_depth;
    // Each clear initializes an aligned group, including owner and modifier state.
    localparam bit QUAD = BLENDING && VIS_PAIR && TAG_LANES == 4;
    localparam int LG = QUAD ? 2 : 1;
    logic depth_equal, keep_depth;
    logic signed [31:0] dx, dy;
    (* multstyle = "dsp" *) logic signed [37:0] x_offset, y_offset;
    logic signed [38:0] depth_sum;
    logic [31:0] fragment_depth;
    logic accepted, read_enable, write_enable;
    logic depth_pass, blend, depth_always;
    logic [COLOR_WIDTH-1:0] write_color;
    logic fog_busy, fog_fragment, fog_done, fog_resolve;
    logic fast_resolve;

    // Operation 3 accepts one tile-local visibility or resolve fragment per
    // clock. A triangle visits each pixel once; triangle setup separates
    // successive visits by different polygons.
    logic fast_pending, fast_visibility, fast_carried_depth;
    logic fast_modifier, modifier_union, seed_receiver, receiver_value;
    logic shadow_busy, shadow_color_read, shadow_color_write;
    logic [9:0] shadow_address;
    logic scan_start, scan_step, scan_skip;
    wire incoming_modifier = MODIFIER_VOLUMES && modifier_fragment;
    wire modifier_owns_tile = MODIFIER_VOLUMES &&
                             (shadow_busy || shadow_command_valid || (cmd_valid && incoming_modifier));
    wire accept_carried_depth = BLENDING && carried_depth && fast_cmd && !visibility && !incoming_modifier;
    wire legacy_depth_read = read_enable && !accept_carried_depth;
    wire fast_cmd = BLENDING && cmd_op == 3;
    // Opaque overlay sprites can replace nearer geometry. Apply ALWAYS
    // to both visibility lanes, and still store the sprite's real depth.
    wire fast_depth_pass = depth_always || base_depth > pixel_depth ||
                           (depth_equal && base_depth == pixel_depth);
    assign fast_resolve = fast_pending && !fast_visibility && !(MODIFIER_VOLUMES && fast_modifier);
    wire fast_write = fast_pending && fast_visibility && fast_depth_pass && !(MODIFIER_VOLUMES && fast_modifier);
    assign shadow_command_ready = MODIFIER_VOLUMES && BLENDING && !reset && !shadow_busy &&
                                  state == IDLE && !fast_pending && !fog_busy && !prefetch_return;
    // Retire one blend while reading a different fragment. A repeat at
    // the same address waits for the write so it sees the updated tile.
    logic [3:0] blend_mode;
    localparam logic [3:0] SRC_ALPHA_ONE = 1, ZERO_INV_SRC_COLOR = 2, ONE_SRC_ALPHA = 3,
        ZERO_SRC_COLOR = 4, ZERO_ZERO = 5, ONE_DST_ALPHA = 6, INV_DST_INV_SRC = 7,
        SECONDARY_LOAD = 8, SECONDARY_ADD = 9, SECONDARY_SOURCE = 10, ONE_ONE = 11;
    wire layer_access = blend_mode inside {SECONDARY_LOAD, SECONDARY_ADD, SECONDARY_SOURCE};
    logic through_fog, fog_products, fog_write;
    logic [9:0] fog_address;
    // Run an ordered stream of compatible blends through the fog pipe.
    // DEPTH_TEST owns the depth and receiver updates. The corresponding
    // fog result reads the old color, multiplies, then retires two clocks
    // later. Two commands are separated by at least the depth test, so
    // only the previous destination can still alias that read.
    // A secondary read holds its mask and colour through fog retirement.
    // Another layer fragment can still enter on a non-fogged blend write.
    wire stream_match = BLENDING && !DEPTH_PLANE && state == FOG_WAIT &&
                        !layer_access && blend && blend_mode == cmd_blend_mode;
    wire stream_open = stream_match && cmd_blend;
    wire start_blend_fog = state == DEPTH_TEST && blend && fog_fragment && depth_pass;
    wire next_fragment = BLENDING && (state == BLEND_WRITE || stream_open) &&
                         cmd_op == WRITE_FRAGMENT && command_address != address;
    assign cmd_ready = !reset && !(MODIFIER_VOLUMES && (shadow_busy || (shadow_command_ready && shadow_command_valid))) && (next_fragment || (state == IDLE && (!(fast_pending || fog_busy) || fast_cmd)) ||
                                  (state == READOUT && pixel_ready && cmd_op == READ_PIXEL));
    // Project the same acceptance for an incoming triangle while
    // the previous draw is idle. No colour result qualifies this test.
    wire context_idle = state == IDLE && (!(fast_pending || fog_busy) ||
                                          (BLENDING && context_fast));
    wire context_overlap = BLENDING && !context_fast && state == BLEND_WRITE &&
                           context_address != address;
    assign context_ready = !reset && !(MODIFIER_VOLUMES &&
        (shadow_busy || (shadow_command_ready && shadow_command_valid))) &&
        (context_idle || context_overlap);
    // A draw excludes shadow commands and reads. Predict its slot
    // directly from the fragment, before the draw/command mux.
    // The sample position comes from a synchronous FIFO. Qualify both
    // routes in parallel with that read. Each coordinate needs two small
    // compares, leaving one six-input decision after the compares.
    wire draw_open = BLENDING && !reset && !(MODIFIER_VOLUMES && shadow_busy);
    (* keep *) wire draw_idle_ok = draw_open && state == IDLE &&
                                  (!(fast_pending || fog_busy) || draw_fast);
    (* keep *) wire draw_overlap_ok = draw_open && !draw_fast &&
                                     (state == BLEND_WRITE || (stream_match && draw_blend));
    (* keep *) wire [3:0] draw_change = {draw_address[9:7] != address[9:7],
                                         draw_address[6:5] != address[6:5],
                                         draw_address[4:2] != address[4:2],
                                         draw_address[1:0] != address[1:0]};
    assign draw_ready = draw_idle_ok || (draw_overlap_ok && (|draw_change));
    assign accepted = cmd_valid && cmd_ready;
    assign read_enable = accepted &&
                         (cmd_op == WRITE_FRAGMENT || (!BLENDING && cmd_op == READ_PIXEL) || fast_cmd);
    assign depth_pass = depth_always || fragment_depth > pixel_depth ||
                        (depth_equal && fragment_depth == pixel_depth);
    wire depth_write = fast_write || state == CLEAR || state == BLEND_WRITE || start_blend_fog ||
                       (state == DEPTH_TEST && depth_pass && !blend && !fog_fragment) ||
                       (state == FOG_WAIT && fog_done && !blend);
    // The upper halves of the four physical depth and owner banks
    // are a private speculative page. A normal clear always scrubs
    // current colors, including on an accepted page exchange.
    logic p_page, p_delayed, p_keep, p_initializing,p_armed;
    logic [7:0] p_index;
    wire p_live_write = depth_write && !(state == CLEAR && p_keep);
    assign write_enable = !reset && ((depth_write && !p_delayed && !start_blend_fog) || fog_write || fog_resolve);
    always_ff @(posedge clk) begin
        p_delayed<=!reset && accepted && p_fragment;
        if(reset) begin p_page<=0; p_keep<=0; end
        else if(accepted && cmd_op==CLEAR_TILE) begin
            p_keep<=p_commit;
            if(p_commit) p_page<=!p_page;
        end
    end
    wire [31:0] write_depth = fast_write || state == CLEAR ? base_depth :
                              keep_depth ? pixel_depth : fragment_depth;

    always_ff @(posedge clk) begin
        if (accepted) through_fog <= state == FOG_WAIT;
        fog_products <= !reset && fog_done && blend;
        fog_write <= !reset && fog_products;
        fast_pending <= !reset && accepted && fast_cmd;
        if (accepted) begin
            fast_visibility <= visibility;
            fast_carried_depth <= accept_carried_depth;
            fast_modifier <= incoming_modifier;
            modifier_union <= MODIFIER_VOLUMES && modifier_or;
            seed_receiver <= MODIFIER_VOLUMES && shadow_seed;
            receiver_value <= MODIFIER_VOLUMES && shadow_receiver;
        end
    end

    if (BLENDING) begin : alpha_blending
        wire pair_accepted = VIS_PAIR && accepted && fast_cmd && visibility && cmd_visibility_pair && !(MODIFIER_VOLUMES && modifier_fragment);
        logic fast_pair;
        logic [31:0] pair_depth, pair_old_depth;
        wire p_init = !reset && p_initializing && !p_live_write && !fast_pair;
        wire [8:0] depth_write_address = p_init ? {!p_page,p_index} :
                                         {p_page^p_delayed,address[9:2]};
        wire [31:0] scrub_depth = p_init ? p_clear_depth : write_depth;
        wire [31:0] selected_depth = pair_write ? pair_depth : scrub_depth;

        always_ff @(posedge clk) begin
            if(reset) begin
                p_initializing<=0;
                p_cleared<=0;
                p_armed<=0;
            end else if(accepted && cmd_op==CLEAR_TILE || (p_prime && !p_armed)) begin
                p_initializing<=1;
                p_index<=0;
                p_cleared<=0;
                p_armed<=!p_prime;
            end else if(p_init) begin
                if(p_prime) p_armed<=0;
                p_index<=p_index+1'b1;
                if(&p_index) begin
                    p_initializing<=0;
                    p_cleared<=1;
                end
            end else if(p_prime) p_armed<=0;
        end
`ifdef VERILATOR
        assert property (@(posedge clk) disable iff (reset)
            p_commit |-> accepted && cmd_op==CLEAR_TILE && p_cleared);
        assert property (@(posedge clk) disable iff (reset)
            p_fragment |-> visibility && p_cleared && fast_cmd && !carried_depth);
        assert property (@(posedge clk) disable iff (reset)
            p_delayed |-> fast_pending && fast_visibility && !fast_modifier && !seed_receiver);
        assert property (@(posedge clk) disable iff (reset)
            p_init |-> !fast_write && !pair_write);
`endif
        wire pair_write = VIS_PAIR && !reset && fast_pair &&
                          (depth_always || pair_depth > pair_old_depth || (depth_equal && pair_depth == pair_old_depth));
        always_ff @(posedge clk) begin
            fast_pair <= !reset && pair_accepted;
            if (pair_accepted) pair_depth <= cmd_depth_pair;
        end
`ifdef VERILATOR
        assert property (@(posedge clk) disable iff (reset)
            pair_accepted |-> !cmd_x[0] && TAG_LANES == 4);
        assert property (@(posedge clk) disable iff (reset)
            pair_write |-> !address[0] && fast_pending && fast_visibility && (!fog_resolve || p_delayed));
        assert property (@(posedge clk) disable iff (reset)
            pair_write && !p_delayed |-> !(write_enable && color_address[0]));
        // Both halves of a pair write one color word address.
        assert property (@(posedge clk) disable iff (reset)
            pair_write && !p_delayed |-> color_address == address);
`endif
        logic [1:0][31:0] read_color;
        logic [3:0] drain_dither;
        logic drain_pending;
        logic [1:0] fragment_fog_mode;
        logic [7:0] fragment_fog_alpha;
        logic [31:0] fogged;
        logic [10:0] fog_metadata;
        logic fog_valid;
        assign fog_fragment = through_fog || fragment_fog_mode inside {2'd0, 2'd3} ||
                              (fragment_fog_mode == 1 && |fragment_fog_alpha);
        assign fog_resolve = fog_valid && fog_metadata[10];
        assign fog_done = fog_valid && !fog_metadata[10];
        wire [9:0] color_address = shadow_color_write ? shadow_pixel : fog_resolve ? fog_metadata[9:0] :
                                   fog_write ? fog_address : address;
        wire fog_read = fog_done && blend;
        always_ff @(posedge clk) if (fog_read) fog_address <= fog_metadata[9:0];
        // A tile clear invalidates four accumulators per clock. Keep
        // their colours in one scalar store and forward the new mask
        // when the next fragment reads another pixel in the same quad.
        wire secondary_write = (state == BLEND_WRITE || fog_write) &&
                               blend_mode inside {SECONDARY_LOAD, SECONDARY_ADD};
        (* ramstyle = "M20K, no_rw_check" *) logic [31:0] accumulation [1024];
        (* ramstyle = "M20K, no_rw_check" *) logic [3:0] valid_lanes [256];
        logic [31:0] secondary_q;
        logic [3:0] lanes_q, forwarded_lanes;
        logic forward_lanes;
        wire [3:0] lanes = forward_lanes ? forwarded_lanes : lanes_q;
        wire [3:0] updated_lanes = lanes | (4'b0001 << address[1:0]);
        wire same_group = secondary_write && command_address[9:2] == address[9:2];
        wire [31:0] secondary = lanes[address[1:0]] ? secondary_q : 32'd0;
        always_ff @(posedge clk) begin
            if (read_enable) begin
                secondary_q <= accumulation[command_address];
                forward_lanes <= same_group;
                if (same_group)
                    forwarded_lanes <= updated_lanes;
                else
                    lanes_q <= valid_lanes[command_address[9:2]];
            end
            if (!reset && (state == CLEAR || secondary_write))
                valid_lanes[address[9:2]] <= state == CLEAR ? 4'b0 : updated_lanes;
            if (!reset && secondary_write)
                accumulation[address] <= write_color;
        end
`ifdef VERILATOR
        assert property (@(posedge clk) disable iff (reset)
            read_enable && secondary_write |-> command_address != address);
        assert property (@(posedge clk) disable iff (reset)
            layer_access && (fog_write || fog_products || fog_read) |->
                !accepted && state == FOG_WAIT && (fog_read || fog_address == address));
        assert property (@(posedge clk) disable iff (reset)
            read_enable && same_group |=> forward_lanes && lanes == $past(updated_lanes));
`endif
        wire color_write = (write_enable && !secondary_write) || shadow_color_write;
        wire [31:0] color_data = write_color;
        // Resolve reads the visibility winner's stored reciprocal depth.
        // Keep its depth and owner intact while the fog pipe retires color.
        wire [31:0] selected_fog_depth = fast_resolve ?
            (fast_carried_depth ? base_depth : pixel_depth) : fragment_depth;
`ifdef FES_DE25_HOLLY_FP_DEPTH
        localparam bit FOG_FP_DEPTH = 1'b1;
`else
        localparam bit FOG_FP_DEPTH = 1'b0;
`endif
        fes_holly_fog #(.FP_DEPTH(FOG_FP_DEPTH)) fog (
            .clk, .reset, .fog_rgb, .vertex_fog_rgb, .vertex_alpha(fragment_fog_alpha), .fog_density,
            .table_word(fog_table_word), .table_wstrb(fog_table_wstrb), .table_data(fog_table_data),
            .valid(fast_resolve || (state == DEPTH_TEST && depth_pass && fog_fragment)),
            .depth(selected_fog_depth), .argb(source_argb),
            .mode(fragment_fog_mode), .metadata({fast_resolve,address}),
            .busy(fog_busy), .out_valid(fog_valid), .out_argb(fogged), .out_metadata(fog_metadata)
        );

        // Only the active bank participates in visibility, resolve and
        // blending. The other bank can stream completed colors independently.
        for (genvar bank = 0; bank < 2; ++bank) begin : colors
            wire render_read = ((read_enable && state != FOG_WAIT) || shadow_color_read || fog_read) && draw_bank == 1'(bank);
            wire output_read = drain_read && drain_bank == 1'(bank);
            wire [9:0] color_read_address = output_read ? drain_address : shadow_color_read ? shadow_address :
                                             fog_read ? fog_metadata[9:0] : command_address;
            if (!VIS_PAIR) begin : scalar
                (* ramstyle = "M20K, no_rw_check" *) logic [31:0] pixels [1024];
                always_ff @(posedge clk) begin
                    if (render_read || output_read)
                        read_color[bank] <= pixels[color_read_address];
                    if (color_write && draw_bank == 1'(bank))
                        pixels[color_address] <= color_data;
                end
            end else begin : paired
                logic [LG-1:0] parity_q;
                logic [(1<<LG)-1:0][31:0] color_q;
                always_ff @(posedge clk)
                    if (render_read || output_read) parity_q <= color_read_address[LG-1:0];
                assign read_color[bank] = color_q[parity_q];
                for (genvar parity = 0; parity < (1<<LG); ++parity) begin : lane
                    (* ramstyle = "M20K, no_rw_check" *) logic [31:0] pixels [1024>>LG];
                    wire scalar_bank_write = color_write && draw_bank == 1'(bank) && ((QUAD && state == CLEAR) || color_address[LG-1:0] == LG'(parity));
                    wire pair_bank_write = (parity % 2) != 0 && (address[LG-1:0] | LG'(1)) == LG'(parity) && pair_write && !p_delayed && draw_bank == 1'(bank);
                    always_ff @(posedge clk) begin
                        if ((render_read || output_read) && color_read_address[LG-1:0] == LG'(parity))
                            color_q[parity] <= pixels[color_read_address[9:LG]];
                        if (scalar_bank_write || pair_bank_write)
                            pixels[color_address[9:LG]] <= color_data;
                    end
                end
            end
        end
        wire [9:0] shadow_pixel;
        wire [7:0] shadow_factor;
        wire shadow_multiply;
        if (MODIFIER_VOLUMES) begin : modifier_sidecar
            localparam logic [2:0] INITIALIZE=0, RECEIVER=1, PARITY=2, UNION=3,
                                    INCLUSION=4, EXCLUSION=5, APPLY=6;
            typedef enum logic [1:0] {S_IDLE, S_SCAN, S_FLUSH, S_FINISH} scan_state_t;
            scan_state_t scan_state;
            wire [9:0] scan_address = address;
            logic [1:0] scan_command;
            logic [7:0] scan_scale;
            logic bits_ready, bits_valid, bits_shade, painting;
            logic [9:0] bits_address, paint_address;
            logic [2:0] bits_op;
            logic bits_in, bits_hit;
            wire apply_scan = scan_command == 2;
            // These masks overapproximate the two stencil planes, not the
            // receiver plane. A tile clear initializes both actual planes.
            logic [31:0] temporary_rows, accumulated_rows;
            wire [4:0] scan_y = scan_address[9:5];
            // The scan takes rows in order, so rotate them past bit 0. A full
            // scan restores the temporary rows. Apply consumes both planes.
            wire visit_row = temporary_rows[0] || (apply_scan && accumulated_rows[0]);
            wire advance_scan = scan_state == S_SCAN && visit_row && bits_ready;
            wire skip_row = scan_state == S_SCAN && !visit_row;
            wire finish_row = skip_row || (advance_scan && &scan_address[4:0]);
            wire consume_mask = bits_valid;
            wire strict_modifier_hit = base_depth > pixel_depth;
            wire mark_row = scan_state == S_IDLE && fast_pending && fast_modifier &&
                            bits_ready && strict_modifier_hit;
            wire drained_scan = scan_state == S_FLUSH;

            // Only INSIDE changes A=0 to A=1. Exclusion never sets A.
            // Retain conservative false positives from parity cancellation or
            // exclusion until apply drains; do not track per-pixel counts.
            always_ff @(posedge clk) begin
                if (reset || (state == CLEAR && address == 0)) begin
                    temporary_rows <= 0;
                    accumulated_rows <= 0;
                end else if (drained_scan) begin
                    temporary_rows <= 0;
                    if (apply_scan) accumulated_rows <= 0;
                    else if (scan_command == 0)
                        accumulated_rows <= accumulated_rows | temporary_rows;
                end else begin
                    temporary_rows <= (finish_row ? {temporary_rows[0],temporary_rows[31:1]} : temporary_rows) |
                                      ({31'd0,mark_row} << address[9:5]);
                    if (finish_row && apply_scan) accumulated_rows <= accumulated_rows >> 1;
                end
            end

            // A PT fragment is already alpha-qualified at opaque's issue;
            // DEPTH_TEST independently qualifies the installed receiver.
            wire seed_accepted = seed_receiver && (fast_resolve || (state == DEPTH_TEST && depth_pass));
            assign shadow_busy = scan_state != S_IDLE;
            assign shadow_address = scan_address;
            // No fragment owns the tile address during a scan.
            assign scan_start = shadow_command_valid && shadow_command_ready;
            assign scan_step = skip_row || advance_scan;
            assign scan_skip = skip_row;
            assign shadow_pixel = paint_address;
            assign shadow_color_read = !reset && advance_scan && apply_scan;
            assign shadow_color_write = !reset && painting;
            assign shadow_multiply = consume_mask && bits_shade;
            assign shadow_factor = scan_scale;
            always_comb begin
                bits_in=0;
                bits_op=INITIALIZE;
                bits_hit=1;
                if (scan_state == S_SCAN) begin
                    bits_in=visit_row;
                    bits_op=apply_scan ? APPLY : scan_command == 0 ? INCLUSION : EXCLUSION;
                end else if (state == CLEAR) begin
                    bits_in=1;
                end else if (fast_pending && fast_modifier) begin
                    bits_in=1;
                    bits_op=modifier_union ? UNION : PARITY;
                    bits_hit=strict_modifier_hit;
                end else if (seed_accepted) begin
                    bits_in=1;
                    bits_op=RECEIVER;
                    bits_hit=receiver_value;
                end
            end
            fes_holly_shadow_bits #(.QUAD_CLEAR(QUAD)) bits (
                .clk,.reset,.in_valid(bits_in),.in_ready(bits_ready),.in_op(bits_op),
                .in_address(address),.in_hit(bits_hit),.out_valid(bits_valid),
                .out_ready(consume_mask),.out_address(bits_address),.out_shade(bits_shade)
            );
            // Each APPLY visits a pixel once in ascending order. Its color
            // and receiver mask arrive together. Scale RGB in the idle
            // blend lanes and write the result beside the next read.
            always_ff @(posedge clk) begin
                painting <= !reset && shadow_multiply;
                if (shadow_multiply) begin
                    paint_address <= bits_address;
                end
            end
            always_ff @(posedge clk) begin
                if (reset) scan_state <= S_IDLE;
                else case (scan_state)
                    S_IDLE: if (shadow_command_valid && shadow_command_ready) begin
                        scan_command <= shadow_command;
                        scan_scale <= shadow_scale;
                        scan_state <= S_SCAN;
                    end
                    S_SCAN: if ((skip_row && &scan_y) || (advance_scan && &scan_address)) scan_state <= S_FLUSH;
                    // Retire the last mask, then any pending color write.
                    S_FLUSH: scan_state <= apply_scan ? S_FINISH : S_IDLE;
                    S_FINISH: scan_state <= S_IDLE;
                    default: scan_state <= S_IDLE;
                endcase
            end
`ifdef VERILATOR
            assert property (@(posedge clk) disable iff (reset)
                shadow_command_valid && shadow_command_ready |-> shadow_command <= 2);
            assert property (@(posedge clk) disable iff (reset)
                shadow_color_write |-> shadow_busy && draw_bank == $past(draw_bank) &&
                    (!shadow_color_read || shadow_pixel != shadow_address));
            assert property (@(posedge clk) disable iff (reset)
                consume_mask |-> $past(shadow_color_read) && bits_address == $past(scan_address));
            assert property (@(posedge clk) disable iff (reset)
                shadow_multiply |-> state == IDLE && shadow_busy);
            assert property (@(posedge clk) disable iff (reset)
                shadow_busy |-> !(write_enable || depth_write || pair_write));
            assert property (@(posedge clk) disable iff (reset)
                bits_in && scan_state == S_IDLE |-> bits_ready);
            assert property (@(posedge clk) disable iff (reset)
                shadow_busy && $past(shadow_busy) |-> $stable(draw_bank));
            assert property (@(posedge clk) disable iff (reset)
                skip_row |-> scan_address[4:0] == 0 && !bits_in && !shadow_color_read);
            assert property (@(posedge clk) disable iff (reset)
                mark_row |-> bits_in && bits_hit && (bits_op == PARITY || bits_op == UNION));
`endif
        end else begin : no_modifier_sidecar
            assign {shadow_pixel,shadow_factor,shadow_multiply,scan_start,scan_step,scan_skip}=0;
            assign {shadow_busy,shadow_color_read,shadow_color_write,shadow_address}=0;
        end
        // The normal tile command, modifier and prefetch paths always take priority.
        // Never initiate an early read during a depth write.
        wire z_issue = early_test && state == IDLE && !fast_pending && !reset &&
            !modifier_owns_tile && !legacy_depth_read && !prefetch_depth && !depth_write && !pair_write;
        always_ff @(posedge clk) z_ready <= z_issue;
        wire [9:0] depth_read_address = z_issue || prefetch_grant ? prefetch_address : command_address;
        wire depth_read_enable = legacy_depth_read || prefetch_grant || z_issue;
        if (!VIS_PAIR) begin : scalar_depth
            (* ramstyle = "M20K, no_rw_check" *) logic [31:0] depths [1024];
            assign pair_old_depth = 0;
            always_ff @(posedge clk) begin
                if (depth_read_enable) pixel_depth <= depths[depth_read_address];
                if (!reset && depth_write) depths[address] <= write_depth;
            end
        end else begin : paired_depth
            logic [LG-1:0] parity_q;
            logic [(1<<LG)-1:0][31:0] depth_q;
            always_ff @(posedge clk)
                if (depth_read_enable) parity_q <= depth_read_address[LG-1:0];
            assign pixel_depth = depth_q[parity_q];
            assign pair_old_depth = depth_q[parity_q | LG'(1)];
            for (genvar parity = 0; parity < (1<<LG); ++parity) begin : lane
                (* ramstyle = "M20K, no_rw_check" *) logic [31:0] depths [2048>>LG];
                wire scalar_bank_write = !reset && p_live_write && ((QUAD && state == CLEAR) || address[LG-1:0] == LG'(parity));
                wire pair_bank_write = (parity % 2) != 0 && (address[LG-1:0] | LG'(1)) == LG'(parity) && pair_write;
                always_ff @(posedge clk) begin
                    if (depth_read_enable && (depth_read_address[LG-1:0] == LG'(parity) || ((depth_read_address[LG-1:0] | LG'(1)) == LG'(parity) && pair_accepted)))
                        depth_q[parity] <= depths[{p_page^p_fragment,depth_read_address[9:LG]}];
                    if (p_init || scalar_bank_write || pair_bank_write)
                        depths[depth_write_address] <= (parity%2) != 0 ? selected_depth : scrub_depth;
                end
            end
        end
        always_ff @(posedge clk) begin
            prefetch_return <= prefetch_grant;
            if (drain_read) drain_dither <= {drain_address[6:5], drain_address[1:0]};
            if (reset) drain_pending <= 0;
            else if (drain_read || pixel_ready) drain_pending <= drain_read;
        end
        assign pixel_valid = drain_pending && !reset;
        assign prefetch_grant = prefetch_depth && !reset && !modifier_owns_tile && !legacy_depth_read && !depth_write && !pair_write;
`ifdef VERILATOR
        assert property (@(posedge clk) disable iff (reset)
            prefetch_grant |-> !legacy_depth_read && !depth_write && !pair_write && !modifier_owns_tile);
        assert property (@(posedge clk) disable iff (reset)
            MODIFIER_VOLUMES && shadow_command_valid && shadow_command_ready |-> !prefetch_grant && !prefetch_return);
        assert property (@(posedge clk) disable iff (reset)
            accepted && incoming_modifier |-> fast_cmd && !visibility && legacy_depth_read);
        assert property (@(posedge clk) disable iff (reset)
            accepted && carried_depth |-> fast_cmd && !visibility);
`endif
`ifdef VERILATOR
        assert property (@(posedge clk) disable iff (reset)
            drain_read && draw_bank == drain_bank |-> !read_enable && !color_write && !shadow_color_read);
        assert property (@(posedge clk) disable iff (reset)
            fog_resolve |-> !depth_write || p_delayed);
        assert property (@(posedge clk) disable iff (reset)
            accepted && state == FOG_WAIT |-> blend && cmd_blend && blend_mode == cmd_blend_mode &&
                legacy_depth_read && command_address != address && !shadow_busy && !fast_pending);
        assert property (@(posedge clk) disable iff (reset)
            fog_read || fog_products || fog_write |-> (state == FOG_WAIT || state == DEPTH_TEST) &&
                !p_delayed && blend && $stable(draw_bank) && !shadow_busy && !pair_write);
        assert property (@(posedge clk) disable iff (reset)
            fog_products |-> !fog_read && $stable(fogged));
        assert property (@(posedge clk) disable iff (reset)
            fog_read && fog_write |-> fog_address != fog_metadata[9:0]);
        assert property (@(posedge clk) disable iff (reset)
            accepted && state == BLEND_WRITE |-> legacy_depth_read &&
                !prefetch_grant && !fog_busy && !fast_pending && !shadow_busy &&
                (color_write || secondary_write) && depth_write &&
                color_address == address && command_address != address);
`endif

        logic [26:0] write_tag;
        always_ff @(posedge clk)
            if (accepted) write_tag <= primitive_tag;
        if (TAG_LANES == 1) begin : scalar_owner
            assign z_floor = 0;
            wire unused_coverage=&{1'b0,tag_rows};
            (* ramstyle = "M20K, no_rw_check" *) logic [27:0] owners [1024];
            always_ff @(posedge clk) begin
                if (tag_read) tag_data[0] <= owners[tag_address];
                if (!reset && depth_write) owners[address] <= {fast_write, write_tag};
            end
        end else begin : banked_owner
            // Store a conservative lower bound in each owner word.
            // Powers of two from 2^-14 through 1 round down. Smaller
            // depths disable the shortcut. Fold the unsigned
            // minimum only over a complete, contiguous ownership scan.
            function automatic logic [3:0] bound(input logic [8:0] exponent);
                if (|exponent[8:7]) return 4'hf;
                return &exponent[6:4] ? exponent[3:0] : 4'd0;
            endfunction
            logic [3:0][3:0] owner_q;
            wire [3:0] lower_pair = owner_q[0] < owner_q[1] ? owner_q[0] : owner_q[1];
            wire [3:0] upper_pair = owner_q[2] < owner_q[3] ? owner_q[2] : owner_q[3];
            logic [3:0] left_q, right_q, minimum;
            logic [1:0] saved_rows;
            logic [7:0] next_group;
            logic visiting, coverage;
            logic [1:0] leading, ending, progress;
            wire [7:0] count_begin = {|tag_rows,7'b0};
            wire [7:0] group_number = |tag_rows ? {1'b1,tag_address[9:6],tag_address[4:2]} : tag_address[9:2];
            wire first_group = group_number==count_begin;
            logic initialized;
            wire qualified = initialized && !tag_rows[tag_address[5]] &&
                (first_group || (visiting && group_number==next_group && saved_rows==tag_rows));
            wire main_write = !p_delayed && (p_live_write || pair_write);
            wire [3:0] this_group = left_q < right_q ? left_q : right_q;
            wire lower_write = (p_live_write && bound(write_depth[31:23])<minimum) ||
                               (pair_write && bound(pair_depth[31:23])<minimum);
            wire clear_surface = accepted && cmd_op==CLEAR_TILE;
            // A previously accepted late depth change must retire before
            // this bound can authorize the next draw to disappear.
            wire depth_idle = state==IDLE && !fast_pending && !fog_busy && !accepted;
            assign z_floor = VIS_PAIR && QUAD && initialized && coverage && depth_idle && !main_write && !tag_read && !reset &&
                            saved_rows==tag_rows && |minimum ? {5'b00111,minimum,2'b00} : 11'd0;
`ifdef VERILATOR
            // Compare each returned high-depth witness with the true
            // live RAM in the same lane, including p_page flips.
            if (VIS_PAIR) begin : paired_check
            // Sample all four lanes together. Verilator 5.054 can share one
            // $past register across the separate generated properties.
            wire [3:0][3:0] owner_expected;
            for (genvar n=0; n<4; n++) begin : witness
                assign owner_expected[n] = bound(paired_depth.lane[n].depths[{p_page,tag_address[9:2]}][31:23]);
            end
            assert property (@(posedge clk) disable iff(reset)
                tag_read && initialized && VIS_PAIR && !main_write |=> owner_q==$past(owner_expected));
            end
            assert property (@(posedge clk) disable iff(reset)
                z_floor!=0 |-> !main_write && !tag_read && saved_rows==tag_rows && !visiting && progress==0);
`endif
            always_ff @(posedge clk) begin
                if (reset) initialized<=0;
                else if (clear_surface) initialized<=p_commit && p_cleared;
                else if (state==CLEAR && !p_keep && &address[9:2]) initialized<=1;
                left_q <= lower_pair;
                right_q <= upper_pair;
                if (progress[1] && (leading[1] || this_group<minimum)) minimum<=this_group;
                if (reset || clear_surface || (main_write && (tag_read || !coverage || lower_write))) begin
                    visiting<=0;
                    coverage<=0;
                    progress<=0;
                    ending<=0;
                    leading<=0;
                end else begin
                    progress<={progress[0],tag_read && qualified};
                    leading<={leading[0],tag_read && first_group};
                    ending<={ending[0] && !tag_read,tag_read && qualified && &group_number};
                    if (tag_read) begin
                        next_group<=group_number+1'b1;
                        saved_rows<=tag_rows;
                        coverage<=0;
                        visiting<=qualified && !(&group_number);
                    end else if(ending[1]) coverage<=1;
                end
            end
            for (genvar n = 0; n < 4; n++) begin : bank
                (* ramstyle = "M20K, no_rw_check" *) logic [31:0] owners [512];
                wire [3:0] sample_depth = (n%2)!=0 ? bound(selected_depth[31:23]) : bound(scrub_depth[31:23]);
                wire scalar_bank_write = !reset && p_live_write && ((QUAD && state == CLEAR) || address[1:0] == 2'(n));
                wire pair_bank_write = (n % 2) != 0 && pair_write && address[1] == (n >= 2);
                always_ff @(posedge clk) begin
                    if (tag_read) {owner_q[n],tag_data[n]} <= owners[{p_page,tag_address[9:2]}];
                    if (p_init || scalar_bank_write || pair_bank_write)
                        owners[depth_write_address] <= {sample_depth,pair_bank_write || fast_write,write_tag};
                end
            end
`ifdef VERILATOR
            assert property (@(posedge clk) disable iff (reset)
                tag_read |-> tag_address[1:0] == 0 && (!(depth_write || pair_write) ||
                    (state==CLEAR && p_keep && !p_live_write && !pair_write) ||
                    (p_delayed && p_cleared && fast_visibility && fast_pending && !p_init &&
                        {p_page^p_delayed,address[9:2]}!={p_page,tag_address[9:2]}))) else
                $fatal(1,"tag overlap td=%b dw=%b pw=%b state=%d page=%b delayed=%b clearing=%b clear=%b face=%b fast=%b",
                    tag_read,depth_write,pair_write,state,p_page,p_delayed,p_init,p_cleared,fast_visibility,fast_pending);
`endif
        end
        wire unused_color = &{1'b0, cmd_color};
        logic [31:0] source_argb, blended;
        logic [8:0] source_factor, destination_factor;
        // Top-down framebuffer coordinates. A tile spans eight whole dither periods.
        localparam logic [3:0] THRESHOLD [16] = '{
            5, 13, 7, 15, 9, 1, 11, 3, 6, 14, 4, 12, 10, 2, 8, 0
        };
        logic [3:0] threshold;
        logic [8:0] red, green, blue;
        wire [23:0] drain_rgb = read_color[drain_bank][23:0];
        assign pixel_rgb = drain_rgb;
        assign threshold = dither ? THRESHOLD[drain_dither] : 0;
        assign red   = {1'b0,drain_rgb[23:16]} + 9'(threshold[3:1]);
        assign green = {1'b0,drain_rgb[15:8]}  + (argb1555 ? 9'(threshold[3:1]) : 9'(threshold[3:2]));
        assign blue  = {1'b0,drain_rgb[7:0]}   + 9'(threshold[3:1]);
        wire [4:0] r5 = red[8] ? 5'h1f : red[7:3];
        wire [5:0] g6 = green[8] ? 6'h3f : green[7:2];
        wire [4:0] b5 = blue[8] ? 5'h1f : blue[7:3];
        wire alpha_bit = read_color[drain_bank][31:24] >= fb_alpha_threshold;
        assign pixel_color = argb1555 ? {alpha_bit, r5, g6[5:1], b5} : {r5, g6, b5};
        logic unused_bits;
        assign unused_bits = &{1'b0,threshold[0],red[2:0],green[1:0],blue[2:0]};
        assign write_color = fog_resolve || (state == FOG_WAIT && fog_done && !blend) ? fogged :
                             state == BLEND_WRITE || fog_write || shadow_color_write ? blended : source_argb;
        // A returned fog color remains stable for the following clock,
        // because ordinary blended fog requests are at least two apart.
        wire [31:0] multiply_argb = fog_products ? fogged : source_argb;
        wire [31:0] source = blend_mode == SECONDARY_SOURCE ? secondary : multiply_argb;
        wire [31:0] destination = !shadow_busy && blend_mode == SECONDARY_ADD ? secondary : read_color[draw_bank];
        // Expand each source alpha before selecting the layer. The RAM
        // read and lane lookup run in parallel. Missing lanes have zero
        // alpha, with a full-scale complement for the destination.
        wire [7:0] raw_alpha = blend_mode == SECONDARY_SOURCE ? secondary_q[31:24] : multiply_argb[31:24];
        wire missing_alpha = blend_mode == SECONDARY_SOURCE && !lanes[address[1:0]];
        wire [7:0] primary_alpha = multiply_argb[31:24];
        wire [8:0] alpha = &primary_alpha ? 9'd256 : {1'b0, primary_alpha};
        wire [7:0] layer_alpha = secondary_q[31:24];
        wire [8:0] secondary_alpha = &layer_alpha ? 9'd256 : {1'b0, layer_alpha};
        wire [8:0] inverse_alpha = missing_alpha ? 9'd256 :
                                   &raw_alpha ? 9'd0 : 9'd256 - {1'b0, raw_alpha};
        // ONE_DST_ALPHA cannot select the secondary accumulation buffer.
        wire [8:0] dst_alpha0 = &read_color[0][31:24] ? 9'd256 : {1'b0, read_color[0][31:24]};
        wire [8:0] dst_alpha1 = &read_color[1][31:24] ? 9'd256 : {1'b0, read_color[1][31:24]};
        wire [8:0] dst_alpha = draw_bank ? dst_alpha1 : dst_alpha0;
        assign source_factor = blend_mode == SECONDARY_SOURCE ?
                               (lanes[address[1:0]] ? secondary_alpha : 9'd0) :
                               (blend_mode inside {ONE_SRC_ALPHA, ONE_DST_ALPHA, ONE_ONE, SECONDARY_LOAD,
                                                   SECONDARY_ADD}) ? 9'd256 : alpha;
        assign destination_factor = blend_mode == ONE_SRC_ALPHA ? alpha :
                                    blend_mode == SECONDARY_LOAD ? 9'd0 :
                                    (blend_mode inside {SRC_ALPHA_ONE, ONE_ONE, SECONDARY_ADD}) ? 9'd256 : inverse_alpha;

        always_ff @(posedge clk) begin
            if (accepted) begin
                blend <= cmd_blend;
                blend_mode <= cmd_blend_mode;
                source_argb <= cmd_argb;
                fragment_fog_mode <= cmd_fog_mode;
                fragment_fog_alpha <= cmd_fog_alpha;
            end
        end
        for (genvar i = 0; i < 4; ++i) begin : channels
            // Each product truncates before the two terms are added.
            (* multstyle = "dsp" *) logic [16:0] source_product, destination_product;
            wire [7:0] src = source[i*8+:8];
            wire [7:0] dst = destination[i*8+:8];
            // INV_DST_INV_SRC always targets the primary framebuffer.
            // Keep the secondary accumulation valid mask off this path.
            wire [7:0] primary_dst = read_color[draw_bank][i*8+:8];
            wire [8:0] src_factor = blend_mode == INV_DST_INV_SRC ?
                                    9'd256 - ({1'b0,primary_dst} + 9'(&primary_dst)) : source_factor;
            // Color-factor modes always read the primary source.
            wire [7:0] primary_color = multiply_argb[i*8+:8];
            wire [8:0] color_factor = {1'b0,primary_color} + 9'(&primary_color);
            wire [8:0] dst_factor = shadow_busy ? (i < 3 ? {1'b0,shadow_factor} : 9'd256) :
                                    blend_mode == ONE_DST_ALPHA ? dst_alpha :
                                    (blend_mode inside {ZERO_INV_SRC_COLOR, INV_DST_INV_SRC}) ? 9'd256 - color_factor :
                                    blend_mode == ZERO_SRC_COLOR ? color_factor :
                                    blend_mode == ZERO_ZERO ? 9'd0 : destination_factor;
            // A shadow rounds to nearest. Its alpha term is a whole byte.
            wire [8:0] sum = 9'(source_product >> 8) + 9'(destination_product >> 8) +
                             9'(shadow_color_write && destination_product[7]);
            assign blended[i*8+:8] = sum[8] ? 8'hff : sum[7:0];
            // The color read is available during the depth test. Speculate
            // both products there. A failed test discards the result and a
            // fogged fragment recomputes it from the returned source color.
            always_ff @(posedge clk) if (state == DEPTH_TEST || fog_products || shadow_multiply) begin
                source_product <= (shadow_busy || blend_mode inside {ZERO_INV_SRC_COLOR, ZERO_SRC_COLOR, ZERO_ZERO}) ?
                                  17'd0 : src * src_factor;
                destination_product <= dst * dst_factor;
            end
        end
    end else begin : opaque_only
        assign {shadow_busy,shadow_color_read,shadow_color_write,shadow_address}=0;
        assign {scan_start,scan_step,scan_skip}=0;
        (* ramstyle = "M20K, no_rw_check" *) logic [WIDTH-1:0] tile [1024];
        logic [WIDTH-1:0] tile_read;
        always_ff @(posedge clk) begin
            if (read_enable) tile_read <= tile[command_address];
            if (write_enable) tile[address] <= {write_depth, write_color};
        end
        assign pixel_depth = tile_read[WIDTH-1:COLOR_WIDTH];
        assign pixel_valid = state == READOUT && !reset;
        logic [15:0] color;
        always_ff @(posedge clk) if (accepted) color <= cmd_color;
        logic unused;
        assign tag_data = 0;
        assign z_floor = 0;
        wire unused_coverage=&{1'b0,tag_rows};
`ifndef FES_DE25_HOLLY_FP_DEPTH
        assign p_cleared = 0;
`endif
        assign {prefetch_grant,prefetch_return,z_ready} = 0;
        assign unused = &{1'b0, tag_read, tag_address, primitive_tag, cmd_blend, cmd_argb, cmd_visibility_pair, cmd_depth_pair,
                          dither, argb1555, fb_alpha_threshold, draw_bank, drain_bank, drain_read, drain_address, cmd_blend_mode,
                          cmd_fog_mode, cmd_fog_alpha, fog_table_wstrb, fog_rgb, vertex_fog_rgb, fog_density, fog_table_data,
                          fog_table_word, fast_resolve, fast_carried_depth, prefetch_depth, prefetch_address, legacy_depth_read,
                          modifier_owns_tile, modifier_union, seed_receiver, receiver_value,
                          shadow_command, shadow_scale, shadow_color_read, shadow_color_write, shadow_address};
        assign pixel_rgb = 0;
        assign pixel_color = tile_read[15:0];
        assign write_color = color;
        assign blend = 0;
        assign blend_mode = 0;
        assign fog_address = 0;
        assign {fog_busy, fog_fragment, fog_done, fog_resolve} = 0;
    end


    // The signed slopes describe a plane relative to the tile origin.
    // Extend before summing so both positive and negative extremes saturate.
    always_ff @(posedge clk) begin
        if (state == MULTIPLY) begin
            x_offset <= $signed({1'b0, address[4:0]}) * dx;
            y_offset <= $signed({1'b0, address[9:5]}) * dy;
        end
        if (state == INTERPOLATE)
            depth_sum <= $signed({7'b0, base_depth}) + 39'(x_offset) + 39'(y_offset);
    end
    assign fragment_depth = !DEPTH_PLANE ? base_depth : depth_sum[38] ? 32'b0 :
                            (|depth_sum[37:32] ? 32'hffff_ffff : depth_sum[31:0]);

    // The tile address holds the current fragment. A tile clear and a shadow
    // scan never overlap, so both count here. A skipped row starts at column 0.
    wire [9:0] address_step = {4'd0,scan_skip,2'd0,state == CLEAR && QUAD,1'b0,
                               state == CLEAR ? !QUAD : !scan_skip};
    always_ff @(posedge clk) if (!reset) begin
        if (accepted) address <= cmd_op == CLEAR_TILE ? 10'b0 : command_address;
        else if (scan_start) address <= 0;
        else if (state == CLEAR || scan_step) address <= address + address_step;
    end

    always_ff @(posedge clk) begin
        if (reset) begin
            state <= IDLE;
        end else begin
            case (state)
                IDLE, BLEND_WRITE: if (accepted) begin
                    base_depth <= cmd_depth;
                    depth_equal <= cmd_depth_equal;
                    depth_always <= cmd_depth_always;
                    keep_depth <= cmd_keep_depth;
                    dx <= cmd_dx;
                    dy <= cmd_dy;
                    case (cmd_op)
                        CLEAR_TILE: state <= CLEAR;
                        WRITE_FRAGMENT: state <= DEPTH_PLANE ? MULTIPLY : DEPTH_TEST;
                        READ_PIXEL: if (!BLENDING) state <= READOUT;
                        default: state <= IDLE;
                    endcase
                end else state <= IDLE;
                CLEAR: begin
                    if (QUAD ? &address[9:2] : &address)
                        state <= IDLE;
                end
                MULTIPLY: state <= INTERPOLATE;
                INTERPOLATE: state <= DEPTH_TEST;
                DEPTH_TEST: state <= through_fog ? FOG_WAIT : !depth_pass ? IDLE : fog_fragment ? FOG_WAIT :
                                     blend ? BLEND_WRITE : IDLE;
                FOG_WAIT: if (accepted) begin
                    base_depth <= cmd_depth;
                    depth_equal <= cmd_depth_equal;
                    depth_always <= cmd_depth_always;
                    keep_depth <= cmd_keep_depth;
                    state <= DEPTH_TEST;
                end else if (blend ? !(fog_busy || fog_products || fog_write) : fog_done)
                    state <= IDLE;
                READOUT: if (pixel_ready && !accepted) state <= IDLE;
                default: state <= IDLE;
            endcase
        end
    end
endmodule

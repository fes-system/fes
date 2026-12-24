// One 32x32 tile with unsigned reciprocal depth and optional ARGB accumulation.
module fes_holly_tile #(parameter bit BLENDING = 0, parameter bit DEPTH_PLANE = 1, parameter int TAG_LANES = 1, parameter bit VIS_PAIR = 0, parameter bit MODIFIER_VOLUMES = 0) (
    input  logic               clk, reset, dither, argb1555,
    input  logic [7:0] fb_alpha_threshold,
    input  logic               cmd_valid,
    output logic               cmd_ready,
    input  logic [1:0]         cmd_op,
    input  logic               visibility,
    input  logic               cmd_visibility_pair,
    input  logic [31:0]        cmd_depth_pair,
    input  logic [26:0]        primitive_tag,
    input logic prefetch_depth, carried_depth,
    input logic [9:0] prefetch_address,
    output logic prefetch_grant, prefetch_return,
    input logic tag_read,
    input logic [9:0] tag_address,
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
                              BLEND_PRODUCTS, BLEND_WRITE, FOG_WAIT} state_t;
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
    logic [31:0] shadow_color;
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
    assign cmd_ready = !reset && !(MODIFIER_VOLUMES && (shadow_busy || (shadow_command_ready && shadow_command_valid))) && ((state == IDLE && (!(fast_pending || fog_busy) || fast_cmd)) ||
                                  (state == READOUT && pixel_ready && cmd_op == READ_PIXEL));
    assign accepted = cmd_valid && cmd_ready;
    assign read_enable = accepted &&
                         (cmd_op == WRITE_FRAGMENT || (!BLENDING && cmd_op == READ_PIXEL) || fast_cmd);
    assign depth_pass = depth_always || fragment_depth > pixel_depth ||
                        (depth_equal && fragment_depth == pixel_depth);
    wire depth_write = fast_write || state == CLEAR || state == BLEND_WRITE ||
                       (state == DEPTH_TEST && depth_pass && !blend && !fog_fragment) ||
                       (state == FOG_WAIT && fog_done && !blend);
    assign write_enable = !reset && (depth_write || fog_resolve);
    wire [31:0] write_depth = fast_write || state == CLEAR ? base_depth :
                              keep_depth ? pixel_depth : fragment_depth;

    always_ff @(posedge clk) begin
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
            pair_write |-> !address[0] && fast_pending && fast_visibility && !fog_resolve);
        assert property (@(posedge clk) disable iff (reset)
            pair_write |-> !(write_enable && color_address[0]));
`endif
        logic [1:0][31:0] read_color;
        logic [3:0] drain_dither;
        logic drain_pending;
        logic [1:0] fragment_fog_mode;
        logic [7:0] fragment_fog_alpha;
        logic [31:0] fogged;
        logic [10:0] fog_metadata;
        logic fog_valid;
        assign fog_fragment = fragment_fog_mode inside {2'd0, 2'd3} ||
                              (fragment_fog_mode == 1 && |fragment_fog_alpha);
        assign fog_resolve = fog_valid && fog_metadata[10];
        assign fog_done = fog_valid && !fog_metadata[10];
        wire [9:0] color_address = shadow_color_write ? shadow_address : fog_resolve ? fog_metadata[9:0] : address;
        logic [3:0] blend_mode;
        localparam logic [3:0] SRC_ALPHA_ONE = 1, ZERO_INV_SRC_COLOR = 2, ONE_SRC_ALPHA = 3,
            ZERO_SRC_COLOR = 4, ZERO_ZERO = 5, ONE_DST_ALPHA = 6, INV_DST_INV_SRC = 7,
            SECONDARY_LOAD = 8, SECONDARY_ADD = 9, SECONDARY_SOURCE = 10;
        // Only the primary accumulator drains. The secondary belongs
        // to the current tile and follows the same depth and clear rules.
        wire secondary_write = state == BLEND_WRITE &&
                               blend_mode inside {SECONDARY_LOAD, SECONDARY_ADD};
        logic [31:0] secondary;
        localparam int LANES = QUAD ? 4 : 1;
        logic [LANES-1:0][31:0] secondary_q;
        for (genvar n = 0; n < LANES; ++n) begin : accumulation
            (* ramstyle = "M20K, no_rw_check" *) logic [31:0] pixels [1024/LANES];
            always_ff @(posedge clk) begin
                if (read_enable)
                    secondary_q[n] <= pixels[command_address[9:$clog2(LANES)]];
                if (!reset && (state == CLEAR || (secondary_write && (!QUAD || address[1:0] == 2'(n)))))
                    pixels[address[9:$clog2(LANES)]] <= state == CLEAR ? 0 : write_color;
            end
        end
        if (QUAD) begin : quad_secondary
            assign secondary = secondary_q[address[1:0]];
        end else begin : scalar_secondary
            assign secondary = secondary_q[0];
        end
        wire color_write = (write_enable && !secondary_write) || shadow_color_write;
        wire [31:0] color_data = shadow_color_write ? shadow_color : write_color;
        // Resolve reads the visibility winner's stored reciprocal depth.
        // Keep its depth and owner intact while the fog pipe retires color.
        wire [31:0] selected_fog_depth = fast_resolve ?
            (fast_carried_depth ? base_depth : pixel_depth) : fragment_depth;
`ifdef FES_DE25_HOLLY_FP_DEPTH
        wire [31:0] fog_depth = fes_holly_coords::depth_fixed(selected_fog_depth);
`else
        wire [31:0] fog_depth = selected_fog_depth;
`endif
        fes_holly_fog fog (
            .clk, .reset, .fog_rgb, .vertex_fog_rgb, .vertex_alpha(fragment_fog_alpha), .fog_density,
            .table_word(fog_table_word), .table_wstrb(fog_table_wstrb), .table_data(fog_table_data),
            .valid(fast_resolve || (state == DEPTH_TEST && depth_pass && fog_fragment)),
            .depth(fog_depth), .argb(source_argb),
            .mode(fragment_fog_mode), .metadata({fast_resolve,address}),
            .busy(fog_busy), .out_valid(fog_valid), .out_argb(fogged), .out_metadata(fog_metadata)
        );

        // Only the active bank participates in visibility, resolve and
        // blending. The other bank can stream completed colors independently.
        for (genvar bank = 0; bank < 2; ++bank) begin : colors
            wire render_read = (read_enable || shadow_color_read) && draw_bank == 1'(bank);
            wire output_read = drain_read && drain_bank == 1'(bank);
            wire [9:0] color_read_address = output_read ? drain_address : shadow_color_read ? shadow_address : command_address;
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
                    wire pair_bank_write = (parity % 2) != 0 && (address[LG-1:0] | LG'(1)) == LG'(parity) && pair_write && draw_bank == 1'(bank);
                    wire [9-LG:0] bank_write_address = pair_bank_write ? address[9:LG] : color_address[9:LG];
                    always_ff @(posedge clk) begin
                        if ((render_read || output_read) && color_read_address[LG-1:0] == LG'(parity))
                            color_q[parity] <= pixels[color_read_address[9:LG]];
                        if (scalar_bank_write || pair_bank_write)
                            pixels[bank_write_address] <= color_data;
                    end
                end
            end
        end
        if (MODIFIER_VOLUMES) begin : modifier_sidecar
            localparam logic [2:0] INITIALIZE=0, RECEIVER=1, PARITY=2, UNION=3,
                                    INCLUSION=4, EXCLUSION=5, APPLY=6;
            typedef enum logic [2:0] {S_IDLE, S_SCAN, S_MASK, S_PAINT, S_FLUSH} scan_state_t;
            scan_state_t scan_state;
            logic [9:0] scan_address;
            logic [1:0] scan_command;
            logic [7:0] scan_scale;
            logic bits_ready, bits_valid, bits_shade, scale_ready, scale_valid;
            logic [9:0] bits_address, paint_address;
            logic [31:0] paint_argb;
            logic [2:0] bits_op;
            logic bits_in, bits_hit;
            logic [9:0] bits_in_address;
            wire apply_scan = scan_command == 2;
            // These masks overapproximate the two stencil planes, not the
            // receiver plane. A tile clear initializes both actual planes.
            logic [31:0] temporary_rows, accumulated_rows;
            wire [4:0] scan_y = scan_address[9:5];
            wire visit_row = temporary_rows[scan_y] || (apply_scan && accumulated_rows[scan_y]);
            wire advance_scan = scan_state == S_SCAN && visit_row && bits_ready;
            wire skip_row = scan_state == S_SCAN && !visit_row;
            wire consume_mask = scan_state == S_MASK && bits_valid && (!bits_shade || scale_ready);
            wire strict_modifier_hit = base_depth > pixel_depth;
            wire mark_row = scan_state == S_IDLE && fast_pending && fast_modifier &&
                            bits_ready && strict_modifier_hit;
            wire drained_scan = scan_state == S_FLUSH ||
                                (&scan_address && apply_scan &&
                                 ((consume_mask && !bits_shade) || shadow_color_write));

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
                end else if (mark_row) temporary_rows[address[9:5]] <= 1;
            end

            // A PT fragment is already alpha-qualified at opaque's issue;
            // DEPTH_TEST independently qualifies the installed receiver.
            wire seed_accepted = seed_receiver && (fast_resolve || (state == DEPTH_TEST && depth_pass));
            assign shadow_busy = scan_state != S_IDLE;
            assign shadow_address = scan_state == S_PAINT ? paint_address : scan_address;
            assign shadow_color_read = !reset && advance_scan && apply_scan;
            assign shadow_color_write = !reset && scan_state == S_PAINT && scale_valid;
            assign shadow_color = paint_argb;
            always_comb begin
                bits_in=0;
                bits_in_address=address;
                bits_op=INITIALIZE;
                bits_hit=1;
                if (scan_state == S_SCAN) begin
                    bits_in=visit_row;
                    bits_in_address=scan_address;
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
                .in_address(bits_in_address),.in_hit(bits_hit),.out_valid(bits_valid),
                .out_ready(consume_mask),.out_address(bits_address),.out_shade(bits_shade)
            );
            fes_holly_shadow_scale scale (
                .clk,.reset,.in_valid(consume_mask && bits_shade),.in_ready(scale_ready),
                .in_address(bits_address),.in_argb(read_color[draw_bank]),.in_scale(scan_scale),
                .in_shade(1'b1),.out_valid(scale_valid),.out_ready(shadow_color_write),
                .out_address(paint_address),.out_argb(paint_argb)
            );
            always_ff @(posedge clk) begin
                if (reset) scan_state <= S_IDLE;
                else case (scan_state)
                    S_IDLE: if (shadow_command_valid && shadow_command_ready) begin
                        scan_command <= shadow_command;
                        scan_scale <= shadow_scale;
                        scan_address <= 0;
                        scan_state <= S_SCAN;
                    end
                    S_SCAN: if (skip_row) begin
                        if (&scan_y) scan_state <= S_FLUSH;
                        else scan_address <= {scan_y + 5'd1,5'd0};
                    end else if (advance_scan) begin
                        if (apply_scan) scan_state <= S_MASK;
                        else if (&scan_address) scan_state <= S_FLUSH;
                        else scan_address <= scan_address + 1'b1;
                    end
                    S_MASK: if (consume_mask) begin
                        if (bits_shade) scan_state <= S_PAINT;
                        else if (&scan_address) scan_state <= S_IDLE;
                        else begin scan_address <= scan_address + 1'b1; scan_state <= S_SCAN; end
                    end
                    S_PAINT: if (shadow_color_write) begin
                        if (&scan_address) scan_state <= S_IDLE;
                        else begin scan_address <= scan_address + 1'b1; scan_state <= S_SCAN; end
                    end
                    S_FLUSH: scan_state <= S_IDLE;
                    default: scan_state <= S_IDLE;
                endcase
            end
`ifdef VERILATOR
            assert property (@(posedge clk) disable iff (reset)
                shadow_command_valid && shadow_command_ready |-> shadow_command <= 2);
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
            assign {shadow_busy,shadow_color_read,shadow_color_write,shadow_address,shadow_color}=0;
        end
        wire [9:0] depth_read_address = prefetch_grant ? prefetch_address : command_address;
        wire depth_read_enable = legacy_depth_read || prefetch_grant;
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
                (* ramstyle = "M20K, no_rw_check" *) logic [31:0] depths [1024>>LG];
                wire scalar_bank_write = !reset && depth_write && ((QUAD && state == CLEAR) || address[LG-1:0] == LG'(parity));
                wire pair_bank_write = (parity % 2) != 0 && (address[LG-1:0] | LG'(1)) == LG'(parity) && pair_write;
                always_ff @(posedge clk) begin
                    if (depth_read_enable && (depth_read_address[LG-1:0] == LG'(parity) || ((depth_read_address[LG-1:0] | LG'(1)) == LG'(parity) && pair_accepted)))
                        depth_q[parity] <= depths[depth_read_address[9:LG]];
                    if (scalar_bank_write || pair_bank_write)
                        depths[address[9:LG]] <= pair_bank_write ? pair_depth : write_depth;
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
            fog_resolve |-> !depth_write);
`endif

        logic [26:0] write_tag;
        always_ff @(posedge clk)
            if (accepted) write_tag <= primitive_tag;
        if (TAG_LANES == 1) begin : scalar_owner
            (* ramstyle = "M20K, no_rw_check" *) logic [27:0] owners [1024];
            always_ff @(posedge clk) begin
                if (tag_read) tag_data[0] <= owners[tag_address];
                if (!reset && depth_write) owners[address] <= {fast_write, write_tag};
            end
        end else begin : banked_owner
            for (genvar n = 0; n < 4; n++) begin : bank
                (* ramstyle = "M20K, no_rw_check" *) logic [27:0] owners [256];
                wire scalar_bank_write = !reset && depth_write && ((QUAD && state == CLEAR) || address[1:0] == 2'(n));
                wire pair_bank_write = (n % 2) != 0 && pair_write && address[1] == (n >= 2);
                always_ff @(posedge clk) begin
                    if (tag_read) tag_data[n] <= owners[tag_address[9:2]];
                    if (scalar_bank_write || pair_bank_write)
                        owners[address[9:2]] <= {pair_bank_write || fast_write, write_tag};
                end
            end
`ifdef VERILATOR
            assert property (@(posedge clk) disable iff (reset)
                tag_read |-> tag_address[1:0] == 0 && !depth_write && !pair_write);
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
        assign write_color = fog_resolve || (state == FOG_WAIT && fog_done) ? fogged :
                             state == BLEND_WRITE ? blended : source_argb;
        wire [31:0] source = blend_mode == SECONDARY_SOURCE ? secondary : source_argb;
        wire [31:0] destination = blend_mode == SECONDARY_ADD ? secondary : read_color[draw_bank];
        wire [8:0] alpha = {1'b0, source[31:24]} + 9'(&source[31:24]);
        wire [8:0] dst_alpha = {1'b0, destination[31:24]} + 9'(&destination[31:24]);
        assign source_factor = (blend_mode inside {ONE_SRC_ALPHA, ONE_DST_ALPHA, SECONDARY_LOAD,
                                                   SECONDARY_ADD}) ? 9'd256 : alpha;
        assign destination_factor = blend_mode == ONE_SRC_ALPHA ? alpha :
                                    blend_mode == ONE_DST_ALPHA ? dst_alpha :
                                    blend_mode == SECONDARY_LOAD ? 9'd0 :
                                    (blend_mode inside {SRC_ALPHA_ONE, SECONDARY_ADD}) ? 9'd256 : 9'd256 - alpha;

        always_ff @(posedge clk) begin
            if (accepted) begin
                blend <= cmd_blend;
                blend_mode <= cmd_blend_mode;
                source_argb <= cmd_argb;
                fragment_fog_mode <= cmd_fog_mode;
                fragment_fog_alpha <= cmd_fog_alpha;
            end else if (state == FOG_WAIT && fog_done)
                source_argb <= fogged;
        end
        for (genvar i = 0; i < 4; ++i) begin : channels
            // Each product truncates before the two terms are added.
            (* multstyle = "dsp" *) logic [16:0] source_product, destination_product;
            wire [7:0] src = source[i*8+:8];
            wire [7:0] dst = destination[i*8+:8];
            wire [8:0] src_factor = blend_mode == INV_DST_INV_SRC ?
                                    9'd256 - ({1'b0,dst} + 9'(&dst)) : source_factor;
            wire [8:0] color_factor = {1'b0,src} + 9'(&src);
            wire [8:0] dst_factor = (blend_mode inside {ZERO_INV_SRC_COLOR, INV_DST_INV_SRC}) ? 9'd256 - color_factor :
                                    blend_mode == ZERO_SRC_COLOR ? color_factor :
                                    blend_mode == ZERO_ZERO ? 9'd0 : destination_factor;
            wire [8:0] sum = 9'(source_product >> 8) + 9'(destination_product >> 8);
            assign blended[i*8+:8] = sum[8] ? 8'hff : sum[7:0];
            always_ff @(posedge clk) if (state == BLEND_PRODUCTS) begin
                source_product <= (blend_mode inside {ZERO_INV_SRC_COLOR, ZERO_SRC_COLOR, ZERO_ZERO}) ? 0 : src * src_factor;
                destination_product <= dst * dst_factor;
            end
        end
    end else begin : opaque_only
        assign {shadow_busy,shadow_color_read,shadow_color_write,shadow_address,shadow_color}=0;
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
        assign {prefetch_grant,prefetch_return} = 0;
        assign unused = &{1'b0, tag_read, tag_address, primitive_tag, cmd_blend, cmd_argb, cmd_visibility_pair, cmd_depth_pair,
                          dither, argb1555, fb_alpha_threshold, draw_bank, drain_bank, drain_read, drain_address, cmd_blend_mode,
                          cmd_fog_mode, cmd_fog_alpha, fog_table_wstrb, fog_rgb, vertex_fog_rgb, fog_density, fog_table_data,
                          fog_table_word, fast_resolve, fast_carried_depth, prefetch_depth, prefetch_address, legacy_depth_read,
                          modifier_owns_tile, modifier_union, seed_receiver, receiver_value,
                          shadow_command, shadow_scale, shadow_color_read, shadow_color_write, shadow_address, shadow_color};
        assign pixel_rgb = 0;
        assign pixel_color = tile_read[15:0];
        assign write_color = color;
        assign blend = 0;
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

    always_ff @(posedge clk) begin
        if (reset) begin
            state <= IDLE;
        end else begin
            case (state)
                IDLE: if (accepted) begin
                    address <= cmd_op == CLEAR_TILE ? 10'b0 : {cmd_y, cmd_x};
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
                end
                CLEAR: begin
                    address <= address + (QUAD ? 10'd4 : 10'd1);
                    if (QUAD ? &address[9:2] : &address)
                        state <= IDLE;
                end
                MULTIPLY: state <= INTERPOLATE;
                INTERPOLATE: state <= DEPTH_TEST;
                DEPTH_TEST: state <= !depth_pass ? IDLE : fog_fragment ? FOG_WAIT :
                                     blend ? BLEND_PRODUCTS : IDLE;
                FOG_WAIT: if (fog_done) state <= blend ? BLEND_PRODUCTS : IDLE;
                BLEND_PRODUCTS: state <= BLEND_WRITE;
                BLEND_WRITE: state <= IDLE;
                READOUT: if (pixel_ready) begin
                    if (accepted)
                        address <= {cmd_y, cmd_x};
                    else
                        state <= IDLE;
                end
                default: state <= IDLE;
            endcase
        end
    end
endmodule

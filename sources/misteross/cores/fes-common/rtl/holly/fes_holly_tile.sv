// One 32x32 tile with unsigned reciprocal depth and optional ARGB accumulation.
module fes_holly_tile #(parameter bit BLENDING = 0, parameter bit DEPTH_PLANE = 1, parameter int TAG_LANES = 1, parameter bit VIS_PAIR = 0) (
    input  logic               clk, reset, dither,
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
    input  logic [2:0]         cmd_blend_mode,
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
    output logic [31:0]        pixel_depth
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
    wire accept_carried_depth = BLENDING && carried_depth && fast_cmd && !visibility;
    wire legacy_depth_read = read_enable && !accept_carried_depth;
    wire fast_cmd = BLENDING && cmd_op == 3;
    // Opaque overlay sprites can replace nearer geometry. Apply ALWAYS
    // to both visibility lanes, and still store the sprite's real depth.
    wire fast_depth_pass = depth_always || base_depth > pixel_depth ||
                           (depth_equal && base_depth == pixel_depth);
    assign fast_resolve = fast_pending && !fast_visibility;
    wire fast_write = fast_pending && fast_visibility && fast_depth_pass;
    assign cmd_ready = !reset && ((state == IDLE && (!(fast_pending || fog_busy) || fast_cmd)) ||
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
        end
    end

    if (BLENDING) begin : alpha_blending
        wire pair_accepted = VIS_PAIR && accepted && fast_cmd && visibility && cmd_visibility_pair;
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
        wire [9:0] color_address = fog_resolve ? fog_metadata[9:0] : address;
        // Resolve reads the visibility winner's stored reciprocal depth.
        // Keep its depth and owner intact while the fog pipe retires color.
        fes_holly_fog fog (
            .clk, .reset, .fog_rgb, .vertex_fog_rgb, .vertex_alpha(fragment_fog_alpha), .fog_density,
            .table_word(fog_table_word), .table_wstrb(fog_table_wstrb), .table_data(fog_table_data),
            .valid(fast_resolve || (state == DEPTH_TEST && depth_pass && fog_fragment)),
            .depth(fast_resolve ? (fast_carried_depth ? base_depth : pixel_depth) : fragment_depth), .argb(source_argb),
            .mode(fragment_fog_mode), .metadata({fast_resolve,address}),
            .busy(fog_busy), .out_valid(fog_valid), .out_argb(fogged), .out_metadata(fog_metadata)
        );

        // Only the active bank participates in visibility, resolve and
        // blending. The other bank can stream completed colors independently.
        for (genvar bank = 0; bank < 2; ++bank) begin : colors
            wire render_read = read_enable && draw_bank == 1'(bank);
            wire output_read = drain_read && drain_bank == 1'(bank);
            wire [9:0] color_read_address = output_read ? drain_address : command_address;
            if (!VIS_PAIR) begin : scalar
                (* ramstyle = "M20K, no_rw_check" *) logic [31:0] pixels [1024];
                always_ff @(posedge clk) begin
                    if (render_read || output_read)
                        read_color[bank] <= pixels[color_read_address];
                    if (write_enable && draw_bank == 1'(bank))
                        pixels[color_address] <= write_color;
                end
            end else begin : paired
                logic parity_q;
                logic [1:0][31:0] color_q;
                always_ff @(posedge clk)
                    if (render_read || output_read) parity_q <= color_read_address[0];
                assign read_color[bank] = color_q[parity_q];
                for (genvar parity = 0; parity < 2; ++parity) begin : lane
                    (* ramstyle = "M20K, no_rw_check" *) logic [31:0] pixels [512];
                    wire scalar_bank_write = write_enable && draw_bank == 1'(bank) && color_address[0] == 1'(parity);
                    wire pair_bank_write = parity == 1 && pair_write && draw_bank == 1'(bank);
                    wire [8:0] bank_write_address = pair_bank_write ? address[9:1] : color_address[9:1];
                    always_ff @(posedge clk) begin
                        if ((render_read || output_read) && color_read_address[0] == 1'(parity))
                            color_q[parity] <= pixels[color_read_address[9:1]];
                        if (scalar_bank_write || pair_bank_write)
                            pixels[bank_write_address] <= write_color;
                    end
                end
            end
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
            logic parity_q;
            logic [1:0][31:0] depth_q;
            always_ff @(posedge clk)
                if (depth_read_enable) parity_q <= depth_read_address[0];
            assign pixel_depth = depth_q[parity_q];
            assign pair_old_depth = depth_q[1];
            for (genvar parity = 0; parity < 2; ++parity) begin : lane
                (* ramstyle = "M20K, no_rw_check" *) logic [31:0] depths [512];
                wire scalar_bank_write = !reset && depth_write && address[0] == 1'(parity);
                wire pair_bank_write = parity == 1 && pair_write;
                always_ff @(posedge clk) begin
                    if (depth_read_enable && (depth_read_address[0] == 1'(parity) || (parity == 1 && pair_accepted)))
                        depth_q[parity] <= depths[depth_read_address[9:1]];
                    if (scalar_bank_write || pair_bank_write)
                        depths[address[9:1]] <= pair_bank_write ? pair_depth : write_depth;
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
        assign prefetch_grant = prefetch_depth && !reset && !legacy_depth_read && !depth_write && !pair_write;
`ifdef VERILATOR
        assert property (@(posedge clk) disable iff (reset)
            prefetch_grant |-> !legacy_depth_read && !depth_write && !pair_write);
        assert property (@(posedge clk) disable iff (reset)
            accepted && carried_depth |-> fast_cmd && !visibility);
`endif
`ifdef VERILATOR
        assert property (@(posedge clk) disable iff (reset)
            drain_read && draw_bank == drain_bank |-> !read_enable && !write_enable);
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
                wire scalar_bank_write = !reset && depth_write && address[1:0] == 2'(n);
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
        logic [2:0] blend_mode;
        localparam logic [2:0] SRC_ALPHA_ONE = 1, ZERO_INV_SRC_COLOR = 2, ONE_SRC_ALPHA = 3, ZERO_SRC_COLOR = 4, ZERO_ZERO = 5;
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
        assign green = {1'b0,drain_rgb[15:8]}  + 9'(threshold[3:2]);
        assign blue  = {1'b0,drain_rgb[7:0]}   + 9'(threshold[3:1]);
        assign pixel_color = {red[8] ? 5'h1f : red[7:3], green[8] ? 6'h3f : green[7:2],
                              blue[8] ? 5'h1f : blue[7:3]};
        logic unused_bits;
        assign unused_bits = &{1'b0,threshold[0],red[2:0],green[1:0],blue[2:0]};
        assign write_color = fog_resolve || (state == FOG_WAIT && fog_done) ? fogged :
                             state == BLEND_WRITE ? blended : source_argb;
        wire [8:0] alpha = {1'b0, source_argb[31:24]} + 9'(&source_argb[31:24]);
        assign source_factor = blend_mode == ONE_SRC_ALPHA ? 9'd256 : alpha;
        assign destination_factor = blend_mode == ONE_SRC_ALPHA ? alpha :
                                    blend_mode == SRC_ALPHA_ONE ? 9'd256 : 9'd256 - alpha;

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
            wire [7:0] src = source_argb[i*8+:8];
            wire [8:0] color_factor = {1'b0,src} + 9'(&src);
            wire [8:0] dst_factor = blend_mode == ZERO_INV_SRC_COLOR ? 9'd256 - color_factor :
                                    blend_mode == ZERO_SRC_COLOR ? color_factor :
                                    blend_mode == ZERO_ZERO ? 9'd0 : destination_factor;
            wire [8:0] sum = 9'(source_product >> 8) + 9'(destination_product >> 8);
            assign blended[i*8+:8] = sum[8] ? 8'hff : sum[7:0];
            always_ff @(posedge clk) if (state == BLEND_PRODUCTS) begin
                source_product <= (blend_mode inside {ZERO_INV_SRC_COLOR, ZERO_SRC_COLOR, ZERO_ZERO}) ? 0 : src * source_factor;
                destination_product <= read_color[draw_bank][i*8+:8] * dst_factor;
            end
        end
    end else begin : opaque_only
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
                          dither, draw_bank, drain_bank, drain_read, drain_address, cmd_blend_mode,
                          cmd_fog_mode, cmd_fog_alpha, fog_table_wstrb, fog_rgb, vertex_fog_rgb, fog_density, fog_table_data,
                          fog_table_word, fast_resolve, fast_carried_depth, prefetch_depth, prefetch_address, legacy_depth_read};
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
                    address <= address + 10'd1;
                    if (&address)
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

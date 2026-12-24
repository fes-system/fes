// Join the tile walk with per-pixel FP32 depth. The TA reader keeps the raw
// triangle until all nine words have entered setup. Coverage may then run
// while setup computes the gradients and the TA reader fetches the next draw.
module holly_depth_raster (
    input logic clk, reset, request, submit, clipped, lookahead,
    input logic depth_offer, depth_present, depth_drop,
    output logic loaded,
    output logic [3:0] raw_address,
    input logic [31:0] raw_data,
    input logic bypass, input logic [31:0] constant_depth,
    input logic [5:0] tile_x, tile_y,
    input logic walk_valid, output logic walk_ready,
    input logic [4:0] walk_x, walk_y, input logic walk_pair,
    input logic [2:0][34:0] walk_weights,
    output logic out_valid, input logic out_ready, output logic busy,
    output logic [4:0] x, y, output logic pair,
    output logic [31:0] depth, second_depth,
    output logic [2:0][34:0] weights
);
    typedef enum logic [2:0] {IDLE, FEED, CLIP_LOAD, CLIP_SHIFT, LOADED} feed_state_t;
    feed_state_t state;
    logic [3:0] prefetch, sent;
    logic can_start, load_ready, plane_valid, failed;
    logic [31:0] x0, y0, q0, gradient_x, gradient_y;
    logic [31:0] clip_significand;
    logic [7:0] clip_exponent;
    logic clip_zero;
    wire clip_complete = clip_zero || clip_significand[31];
    wire clip_rounded = clip_significand[7] && (|clip_significand[6:0] || clip_significand[8]);
    wire [31:0] clip_float = clip_zero ? 32'd0 :
        {1'b0,clip_exponent,clip_significand[30:8]} + 32'(clip_rounded);
    logic early;
    logic [3:0] returned_address;
    wire discard = early && depth_drop;
    wire waiting = state == FEED && early && !depth_present;
    wire load_word = (state == FEED && !waiting) || (state == CLIP_SHIFT && clip_complete);
    // The pending visibility triangle uses setup while the active
    // triangle keeps its exact plane through the last sampling transfer.
    wire speculate = depth_offer && !depth_drop;
    wire start = state == IDLE && can_start && (speculate ||
                 (request && (lookahead || (!busy && !(plane_valid && !bypass && walk_valid)))));
    logic use_saved, saved_valid, saved_failed;
    logic [159:0] saved_plane;
    wire active_valid = use_saved ? saved_valid : plane_valid;
    wire active_failed = use_saved ? saved_failed : failed;
    wire [31:0] active_x0, active_y0, active_q0, active_gradient_x, active_gradient_y;
    assign {active_x0,active_y0,active_q0,active_gradient_x,active_gradient_y} =
        use_saved ? saved_plane : {x0,y0,q0,gradient_x,gradient_y};
    always_ff @(posedge clk) begin
        if (reset || submit) use_saved <= 0;
        // A rejected draw can be followed by another speculative load
        // before the current span drains. Keep its original plane.
        else if (start) use_saved <= 1;

        // Track the current plane up to and including the launch edge.
        // Only the one-bit selector needs the late lookahead decision.
        if (!use_saved) begin
            saved_valid <= plane_valid;
            saved_failed <= failed;
            saved_plane <= {x0,y0,q0,gradient_x,gradient_y};
        end
    end
    assign raw_address = state == IDLE ? 4'd0 : waiting ? returned_address : prefetch;
    always_ff @(posedge clk) begin
        returned_address <= raw_address;
        if (reset || discard || submit) early <= 0;
        else if (start) early <= speculate;
    end
    assign loaded = state == LOADED;
    always_ff @(posedge clk) begin
        if (reset || discard) state <= IDLE;
        else case (state)
            IDLE: begin
                // raw_address is zero here. Prepare its successor even
                // while the request waits for the current plane to retire.
                if (start) state <= clipped ? CLIP_LOAD : FEED;
                prefetch <= 4'd1;
                sent <= 0;
            end
            FEED: if (load_word && load_ready && sent == 8) state <= LOADED;
            CLIP_LOAD: begin
                // The clipped fan is already in screen-space fixed point.
                // Its rare conversions share this small normalizer.
                clip_significand <= raw_data;
                clip_zero <= raw_data == 0;
                clip_exponent <= sent == 2 || sent == 5 || sent == 8 ? 8'd134 : 8'd144;
                state <= CLIP_SHIFT;
            end
            CLIP_SHIFT: if (clip_complete) begin
                if (load_ready) state <= sent == 8 ? LOADED : CLIP_LOAD;
            end else if (clip_significand[31:28] == 0) begin
                clip_significand <= clip_significand << 4;
                clip_exponent <= clip_exponent - 4;
            end else begin
                clip_significand <= clip_significand << 1;
                clip_exponent <= clip_exponent - 1'b1;
            end
            LOADED: if (submit) state <= IDLE;
            default: state <= IDLE;
        endcase
        if (!reset && load_word && load_ready) begin
            // The input RAM has a 4-word stride for each XYZ triple.
            prefetch <= prefetch + (prefetch[1:0] == 2 ? 4'd2 : 4'd1);
            sent <= sent + 1'b1;
        end
    end
    holly_depth_setup setup(.clk, .reset, .cancel(discard), .start, .ready(can_start),
        .load_ready, .plane_valid, .failed, .load_valid(load_word), .load_data(state == CLIP_SHIFT ? clip_float : raw_data),
        .x0, .y0, .q0, .gradient_x, .gradient_y);

    function automatic logic [31:0] center(input logic [10:0] coordinate);
        // (2 * coordinate + 1) / 2 is exact everywhere in the viewport.
        logic [11:0] twice_center, normalized;
        logic [3:0] leading;
        twice_center = {coordinate,1'b1};
        casez (twice_center)
            12'b1???????????: leading=0;
            12'b01??????????: leading=1;
            12'b001?????????: leading=2;
            12'b0001????????: leading=3;
            12'b00001???????: leading=4;
            12'b000001??????: leading=5;
            12'b0000001?????: leading=6;
            12'b00000001????: leading=7;
            12'b000000001???: leading=8;
            12'b0000000001??: leading=9;
            12'b00000000001?: leading=10;
            default: leading=11;
        endcase
        normalized=twice_center << leading;
        return {1'b0,8'(137 - leading),normalized[10:0],12'd0};
    endfunction
    logic lane_ready, lane_valid, lane_busy;
    logic [15:0] tag;
    logic [31:0] first_value, second_value;
    wire in_valid = !bypass && active_valid && walk_valid;
    wire enqueue = in_valid && lane_ready;
    wire dequeue = lane_valid && out_ready;
    wire [31:0] sample_x = center({tile_x,walk_x});
    wire [31:0] sample_y = center({tile_y,walk_y});
    wire [31:0] pair_x = center({tile_x,walk_x[4:1],1'b1});
    wire [15:0] sample_tag = {5'd0,walk_pair,walk_y,walk_x};
    holly_depth_sample_stream first(.clk,.reset,.cancel(1'b0),.in_valid,.in_ready(lane_ready),
        .pixel_x(sample_x),.pixel_y(sample_y),.x0(active_x0),.y0(active_y0),.q0(active_q0),
        .gradient_x(active_gradient_x),.gradient_y(active_gradient_y),
        .tag(sample_tag),.out_valid(lane_valid),.out_ready,.depth(first_value),.out_tag(tag),.busy(lane_busy));
    // Both lanes share the vertical delta, vertical product and pipeline enable.
    holly_depth_sample_stream second(.clk,.reset,.cancel(1'b0),.in_valid,.in_ready(),
        .pixel_x(pair_x),.pixel_y(sample_y),.x0(active_x0),.y0(active_y0),.q0(active_q0),
        .gradient_x(active_gradient_x),.gradient_y(active_gradient_y),
        .tag('0),.out_valid(),.out_ready,.depth(second_value),.out_tag(),.busy());
    // Resolve and background fragments bypass the depth arithmetic.
    // Accept one fragment into a holding register when shading stalls,
    // keeping the downstream ready chain off the walker and its spans.
    logic held;
    logic [10:0] held_position;
    logic [2:0][34:0] held_weights;
    always_ff @(posedge clk) begin
        if (reset || out_ready) held <= 0;
        else if (bypass && walk_valid) held <= 1;
        if (!held && bypass && walk_valid) begin
            held_position <= {walk_pair,walk_y,walk_x};
            held_weights <= walk_weights;
        end
    end
    assign busy = lane_busy || (held && !reset);

    (* ramstyle="M20K, no_rw_check" *) logic [2:0][34:0] weight_data [8];
    logic [2:0] reader, writer;
    logic [2:0][34:0] weight_head;
    always_ff @(posedge clk) begin
        if (enqueue) weight_data[writer] <= walk_weights;
        weight_head <= weight_data[dequeue ? reader + 3'd1 : reader];
        if (reset) begin reader<=0; writer<=0; end
        else begin
            if (enqueue) writer<=writer+1'b1;
            if (dequeue) reader<=reader+1'b1;
        end
    end
    function automatic logic [31:0] positive_depth(input logic [31:0] value);
        if (value[31]) return 0;
        if (&value[30:23]) return (|value[22:0]) ? 0 : 32'h7f7fffff;
        return value;
    endfunction
    assign walk_ready = bypass ? (!held && !reset) : active_failed || (active_valid && lane_ready);
    assign out_valid = bypass ? (!reset && (held || walk_valid)) : lane_valid;
    assign {pair,y,x} = held ? held_position : bypass ? {walk_pair,walk_y,walk_x} : tag[10:0];
    assign depth = bypass ? constant_depth : positive_depth(first_value);
    assign second_depth = bypass ? constant_depth : positive_depth(second_value);
    assign weights = held ? held_weights : bypass ? walk_weights : weight_head;
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset) start && !lookahead && !speculate |-> !lane_busy && !enqueue);
    assert property (@(posedge clk) disable iff (reset) lane_busy |-> active_valid);
    assert property (@(posedge clk) disable iff (reset) start |-> !submit);
    assert property (@(posedge clk) disable iff (reset)
        start && !use_saved && (walk_valid && !bypass || lane_busy) |=>
        use_saved && {saved_valid,saved_failed,saved_plane} ==
                     $past({plane_valid,failed,x0,y0,q0,gradient_x,gradient_y}));
    assert property (@(posedge clk) disable iff (reset) state==FEED && !discard |-> load_ready);
    assert property (@(posedge clk) disable iff (reset) use_saved && !submit |=>
        use_saved && $stable({saved_valid,saved_failed,saved_plane}));
    assert property (@(posedge clk) disable iff (reset)
        early && state==FEED && load_word |-> depth_present && returned_address == sent + sent/3);
    assert property (@(posedge clk) disable iff (reset) discard |-> !submit && use_saved);
    assert property (@(posedge clk) disable iff (reset) dequeue |-> weight_head==weight_data[reader]);
    assert property (@(posedge clk) disable iff (reset) bypass |-> !lane_busy);
    assert property (@(posedge clk) disable iff (reset) held |-> bypass && busy && !submit);
    assert property (@(posedge clk) disable iff (reset)
        bypass && out_valid && !out_ready |=> held && out_valid &&
        $stable({weights,pair,y,x,depth,second_depth}));
`endif
endmodule

// Join the tile walk with per-pixel FP32 depth. The TA reader keeps the raw
// triangle until all nine words have entered setup. Coverage may then run
// while setup computes the gradients and the TA reader fetches the next draw.
module holly_depth_raster (
    input logic p_active,p_fire,p_xy_valid,p_xy_pair,p_out_ready,
    input logic [4:0] p_xy_x,p_xy_y,
    output logic p_lane_ready,p_lane_busy,p_out_valid,
    output logic [10:0] p_position,
    output logic [31:0] p_z,p_z_pair,
    input logic clk, reset, request, submit, clipped, lookahead,
    input logic depth_offer, depth_present, depth_drop, walker_idle,
    output logic loaded,
    output logic [3:0] raw_address,
    input logic [31:0] raw_data,
    input logic bypass, input logic [31:0] constant_depth,
    input logic [5:0] tile_x, tile_y,
    input logic walk_valid, output logic walk_ready,
    input logic [10:0] z_floor, output logic z_reject,
    input logic [4:0] walk_x, walk_y, input logic walk_pair,
    input logic [2:0][34:0] walk_weights,
    output logic out_valid, input logic out_ready, output logic busy,
    output logic [4:0] x, y, output logic pair,
    output logic [9:0] next_position, output logic [31:0] depth, second_depth,
    output logic [2:0][34:0] weights
);
    typedef enum logic [2:0] {IDLE, FEED, CLIP_LOAD, CLIP_SHIFT, LOADED} feed_state_t;
    feed_state_t state;
    // The word in hand, addressed as {vertex,axis}. The input RAM has a
    // 4-word stride for each XYZ triple.
    logic [3:0] word;
    wire [3:0] next_word = word + (word[1] ? 4'd2 : 4'd1);
    wire last_word = word == 10;
    logic can_start, load_ready, plane_valid, failed;
    logic [31:0] x0, y0, q0, gradient_x, gradient_y;
    logic [31:0] clip_significand;
    logic [7:0] clip_exponent;
    logic clip_zero;
    wire clip_complete = clip_zero || clip_significand[31];
    wire clip_rounded = clip_significand[7] && (|clip_significand[6:0] || clip_significand[8]);
    // A zero has no significand to round. Only its exponent needs a gate.
    // The unclipped words share the rounding adder.
    wire clipped_word = state == CLIP_SHIFT;
    wire [31:0] feed_word = clipped_word ?
        {1'b0,clip_exponent & {8{!clip_zero}},clip_significand[30:8]} : raw_data;
    wire [31:0] load_data = feed_word + 32'(clipped_word && clip_rounded);
    logic early;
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
    // X0, Y0 and GX are stable before the final setup edge. Copy them
    // directly into the active plane, including a handoff while lookahead
    // is still computing. Q0 is last on a hit, GY on a miss.
    assign {active_x0,active_y0}=saved_plane[159:96];
    assign active_gradient_x=saved_plane[63:32];
    assign active_q0=use_saved ? saved_plane[95:64] : q0;
    assign active_gradient_y=use_saved ? saved_plane[31:0] : gradient_y;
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
            saved_plane[95:64] <= q0;
            saved_plane[31:0] <= gradient_y;
        end
        if (!use_saved || submit) begin
            saved_plane[159:96] <= {x0,y0};
            saved_plane[63:32] <= gradient_x;
        end
    end
    assign raw_address = state == IDLE ? 4'd0 : waiting ? word : next_word;
    always_ff @(posedge clk) begin
        if (reset || discard || submit) early <= 0;
        else if (start) early <= speculate;
    end
    assign loaded = state == LOADED;
    always_ff @(posedge clk) begin
        if (reset || discard) state <= IDLE;
        else case (state)
            IDLE: begin
                if (start) state <= clipped ? CLIP_LOAD : FEED;
                word <= 0;
            end
            FEED: if (load_word && load_ready && last_word) state <= LOADED;
            CLIP_LOAD: begin
                // The clipped fan is already in screen-space fixed point.
                // Its rare conversions share this small normalizer.
                clip_significand <= raw_data;
                clip_zero <= raw_data == 0;
                clip_exponent <= word[1] ? 8'd134 : 8'd144;
                state <= CLIP_SHIFT;
            end
            CLIP_SHIFT: if (clip_complete) begin
                if (load_ready) state <= last_word ? LOADED : CLIP_LOAD;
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
            word <= next_word;
        end
    end
    // A submitted plane can become useless before the first sample.
    // Once the walker ends with no sample, interrupt the outstanding
    // calculation. A lookahead launch always belongs to the next draw.
    logic unconsumed;
    always_ff @(posedge clk) begin
        if (reset) unconsumed <= 0;
        else if (submit) unconsumed <= loaded;
        else if (start || plane_valid || failed || (p_active?p_xy_valid:walk_valid) || walker_idle) unconsumed <= 0;
    end
    wire abandoned = unconsumed && walker_idle;
    holly_depth_setup setup(.clk, .reset, .cancel(discard || abandoned), .start, .ready(can_start),
        .load_ready, .plane_valid, .failed, .load_valid(load_word), .load_data,
        .x0, .y0, .q0, .gradient_x, .gradient_y);

    typedef struct packed {logic [3:0] leading; logic [10:0] fraction;} center_t;
    function automatic center_t center(input logic [10:0] coordinate);
        // (2 * coordinate + 1) / 2 is exact everywhere in the viewport.
        // Shift by 8, 4, 2 and 1 while the leading places are clear.
        logic [11:0] value;
        logic [3:0] leading;
        value = {coordinate,1'b1};
        leading[3] = !(|value[11:4]);
        if (leading[3]) value = {value[3:0],8'd0};
        leading[2] = !(|value[11:8]);
        if (leading[2]) value = {value[7:0],4'd0};
        leading[1] = !(|value[11:10]);
        if (leading[1]) value = {value[9:0],2'd0};
        leading[0] = !value[11];
        if (leading[0]) value = {value[10:0],1'b0};
        return {leading,value[10:0]};
    endfunction
    function automatic logic [31:0] center_float(input center_t value);
        return {1'b0,8'd137 - 8'(value.leading),value.fraction,12'd0};
    endfunction
    // The right pixel differs only by a set low coordinate bit. That bit
    // lands LEADING+1 places down, or becomes the leading one at zero.
    function automatic center_t right_of(input center_t left);
        right_of = left;
        for (int i=1;i<11;i++) if (left.leading == 4'(i-1)) right_of.fraction[i] = 1;
        if (left.leading == 11) begin right_of.leading = 10; right_of.fraction[10] = 1; end
    endfunction
    logic lane_ready, lane_valid, lane_busy;
    logic [15:0] tag;
    logic [31:0] first_value, second_value;
    wire [4:0] sample_i=p_active ? p_xy_x : walk_x;
    wire [4:0] sample_j=p_active ? p_xy_y : walk_y;
    wire sample_pair=p_active ? p_xy_pair : walk_pair;
    // A sorted draw can be entirely behind the tested part of this
    // tile. Probe the depth maximum at the extremal pixel center using
    // the same non-fused DSP sequence as all normal samples. Hold the
    // walker before its first fragment. No probe goes to the sampler.
    logic tested, awaiting, armed;
    // X0 and Y0 are below 2^33 here, and the other three below 2^65.
    wire plane_bounded=!(active_x0[30] && |active_x0[29:28]) && !(active_y0[30] && |active_y0[29:28]) &&
                       !(&active_gradient_x[30:29]) && !(&active_q0[30:29]) && !(&active_gradient_y[30:29]);
    wire ordinary = active_valid && !p_active && !bypass && walk_valid;
    wire choose_corner=armed && !p_active && !tested && !lane_busy && plane_bounded;
    wire test_begin=ordinary && choose_corner;
    wire sample_ready=awaiting || (p_active ? p_out_ready : out_ready);
    wire in_valid = active_valid && (p_active?p_xy_valid:!bypass && walk_valid && !awaiting && !z_reject);
    always_ff @(posedge clk) begin
        armed<=!reset && !submit && |z_floor;
        if (reset || submit) begin tested<=0; awaiting<=0; z_reject<=0; end
        else begin
            if (ordinary && lane_ready) tested<=1;
            if (test_begin) awaiting<=1;
            if (awaiting && lane_valid) awaiting<=0;
            z_reject<=awaiting && lane_valid && depth[31:21]<z_floor;
        end
    end
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff(reset)
        test_begin |-> lane_ready && !submit && !dequeue && !walk_ready);
    assert property (@(posedge clk) disable iff(reset)
        awaiting |-> active_valid && !p_active && !bypass && !submit && !walk_ready && !out_valid);
    assert property (@(posedge clk) disable iff(reset)
        z_reject |-> !lane_busy && !bypass && !walk_ready && !out_valid && !submit);
`endif
    wire enqueue = in_valid && lane_ready;
    wire dequeue = lane_valid && sample_ready;
    wire center_t left_x = center({tile_x,choose_corner ? {5{!active_gradient_x[31]}} : sample_i});
    wire center_t line_y = center({tile_y,choose_corner ? {5{!active_gradient_y[31]}} : sample_j});
    // The second lane is ignored during a probe.
    wire [31:0] sample_x = center_float(left_x);
    wire [31:0] sample_y = center_float(line_y);
    wire [31:0] pair_x = center_float(right_of(left_x));
    wire [15:0] sample_tag = {5'd0,sample_pair,sample_j,sample_i};
    holly_depth_sample_stream first(.clk,.reset,.cancel(1'b0),.in_valid,.in_ready(lane_ready),
        .pixel_x(sample_x),.pixel_y(sample_y),.x0(active_x0),.y0(active_y0),.q0(active_q0),
        .gradient_x(active_gradient_x),.gradient_y(active_gradient_y),
        .tag(sample_tag),.out_valid(lane_valid),.out_ready(sample_ready),.depth(first_value),.out_tag(tag),.next_position,.busy(lane_busy));
    // Both lanes share the vertical delta, vertical product and pipeline enable.
    holly_depth_sample_stream second(.clk,.reset,.cancel(1'b0),.in_valid,.in_ready(),
        .pixel_x(pair_x),.pixel_y(sample_y),.x0(active_x0),.y0(active_y0),.q0(active_q0),
        .gradient_x(active_gradient_x),.gradient_y(active_gradient_y),
        .tag('0),.out_valid(),.out_ready(sample_ready),.depth(second_value),.out_tag(),.next_position(),.busy());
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
    assign busy = (!p_active && lane_busy) || (held && !reset);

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
    assign p_lane_ready=p_active && (active_failed || (active_valid && lane_ready));
    assign p_lane_busy=p_active && lane_busy;
    assign p_out_valid=p_active && lane_valid;
    assign p_position=tag[10:0];
    assign p_z=positive_depth(first_value);
    assign p_z_pair=positive_depth(second_value);
    assign walk_ready = bypass ? (!held && !reset) : active_failed ||
        (active_valid && lane_ready && !test_begin && !awaiting && !z_reject);
    assign out_valid = bypass ? (!reset && (held || walk_valid)) : !awaiting && lane_valid;
    assign {pair,y,x} = held ? held_position : bypass ? {walk_pair,walk_y,walk_x} : tag[10:0];
    assign depth = bypass ? constant_depth : positive_depth(first_value);
    assign second_depth = bypass ? constant_depth : positive_depth(second_value);
    assign weights = held ? held_weights : bypass ? walk_weights : weight_head;
`ifdef VERILATOR
    logic [3:0] returned_address;
    always_ff @(posedge clk) returned_address <= raw_address;
    assert property (@(posedge clk) disable iff (reset)
        plane_valid && !use_saved |->
        {active_x0,active_y0,active_gradient_x} == {x0,y0,gradient_x});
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
        early && state==FEED && load_word |-> depth_present && returned_address == word);
    assert property (@(posedge clk) disable iff (reset) discard |-> !submit && use_saved);
    assert property (@(posedge clk) disable iff (reset)
        abandoned |-> state == IDLE && !use_saved && !lane_busy &&
                      (p_active ? !p_xy_valid : !bypass && !walk_valid) && !start && !submit && !discard);
    assert property (@(posedge clk) disable iff (reset) dequeue |-> weight_head==weight_data[reader]);
    assert property (@(posedge clk) disable iff (reset) bypass && !p_active |-> !lane_busy);
    assert property (@(posedge clk) disable iff (reset) held |-> bypass && busy && (!submit || p_fire));
    assert property (@(posedge clk) disable iff (reset)
        p_active |-> bypass);
    assert property (@(posedge clk) disable iff (reset)
        p_fire |-> !p_active && !lane_busy && submit && loaded);
    assert property (@(posedge clk) disable iff (reset)
        p_xy_valid |-> p_active);
    assert property (@(posedge clk) disable iff (reset)
        p_out_valid && !p_out_ready |=> p_out_valid && $stable({p_position,p_z,p_z_pair}));
    assert property (@(posedge clk) disable iff (reset)
        bypass && out_valid && !out_ready |=> held && out_valid &&
        $stable({weights,pair,y,x,depth,second_depth}));
`endif
endmodule

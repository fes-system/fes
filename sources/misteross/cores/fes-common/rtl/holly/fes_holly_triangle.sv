// Generates covered fragments for one tile. Vertices use signed 12.14 or
// 18.8 tile-local coordinates, with unsigned 32-bit reciprocal depth.
module fes_holly_triangle #(parameter bit VIS_PAIR = 0, EXTERNAL_DEPTH = 0, TILE_OR_RESOLVE = 0) (
    input  logic clk, reset, visibility_rows, discard_rows,
    input  logic [1:0] drop_rows,
    input  logic tri_valid, clip_rows, skip_depth, wide_coordinates, repeat_span,
    input logic [1:0] cull_mode,
    input logic [9:0] span_first,
    input logic [4:0] span_last_x,
    output logic tri_ready,
    input  logic signed [2:0][25:0] tri_x, tri_y,
    input  logic [2:0][31:0] tri_depth,
    output logic fragment_valid,
    input  logic fragment_ready,
    output logic [4:0] fragment_x, fragment_y,
    output logic [31:0] fragment_depth,
    output logic fragment_pair,
    output logic [31:0] fragment_depth_pair,
    output logic [34:0] triangle_area,
    output logic [2:0][34:0] fragment_weights,
    input logic mip_mul, mip_y,
    input logic signed [18:0] mip_left, mip_right,
    output logic signed [46:0] mip_difference,
    output logic mip_setup_valid,
    output logic [46:0] mip_area,
    output logic signed [2:0][27:0] mip_dx, mip_dy
);
    typedef logic signed [46:0] edge_t;
    typedef logic signed [68:0] numerator_t;
    typedef logic signed [80:0] plane_t;
    typedef enum logic [3:0] {
        IDLE, EDGE_DELTA, EDGE_PRODUCTS, EDGE_COEFFICIENTS, ORIENT,
        DEPTH_PRODUCTS, DEPTH_SUM, DIVIDE_LOAD, DIVIDE_PREFIX, DIVIDE, DIVIDE_SAVE,
        ROW_BOUNDS, ROW_OFFSET, ROW_START, WALK
    } state_t;
    state_t state;

    logic signed [2:0][25:0] vx, vy;
    logic wide, flat_depth;
    logic [2:0][31:0] vz;
    logic signed [26:0] dx [3], dy [3], ox [3], oy [3];
    (* multstyle = "dsp" *) logic signed [53:0] products_x [3], products_y [3];
    (* multstyle = "dsp" *) logic signed [53:0] area_a, area_b;
    typedef logic signed [54:0] setup_edge_t;
    edge_t area;
    logic [1:0] cull;
    // In Y-down screen space, mode 2 keeps positive determinants and
    // mode 3 keeps negative ones. Decide before winding normalization.
    wire keep_triangle = (area >= 64 || area <= -64) && (!cull[1] || area[46] == cull[0]);
    // Differences of two signed 26-bit vertices lie strictly inside the
    // signed 27-bit range, including after winding normalization.
    logic signed [26:0] edge_dx_narrow [3], edge_dy_narrow [3];
    wire edge_t edge_dx [3], edge_dy [3];
    for (genvar slope = 0; slope < 3; slope++) begin : slope_extend
        assign edge_dx[slope] = edge_t'(edge_dx_narrow[slope]);
        assign edge_dy[slope] = edge_t'(edge_dy_narrow[slope]);
    end
    logic [2:0] top_left, covered;
    edge_t edge_row [3], edge_value [3];
    logic [1:0] coefficient;
    logic signed [34:0] weight [3];
    logic signed [17:0] weight_lo [3], weight_hi [3], depth_lo [3], depth_hi [3];
    logic signed [36:0] dot_low_p [3], dot_cross_p [3], dot_high_p [3];
    logic [35:0] dot_low;
    logic signed [36:0] dot_cross;
    logic signed [34:0] dot_high;
    numerator_t depth_numerator;

    logic [81:0] quotient;
    logic [34:0] remainder;
    logic [36:0] three_areas, shifted_remainder;
    logic [37:0] trial_one, trial_two, trial_three;
    wire unused_carries = &{1'b0, trial_one[36:35], trial_two[36:35], trial_three[36:35]};
    logic [5:0] divide_step;
    logic [1:0] quotient_digit;
    logic [34:0] next_remainder;
    logic negative;
    plane_t signed_quotient, depth_row, depth_value, depth_dx, depth_dy;
    logic advance, new_row;
    logic row_pair_enabled;
`ifdef VERILATOR
    logic [2:0] covered_next;
`endif
    wire pair_advance = advance && fragment_pair;

    // Use all subpixel weight bits for triangles whose area fits the
    // interpolation interface. An inside edge is bounded by the area.
    logic large_area;
    wire wider_weights = wide && (|area[46:41]);
    // On small narrow triangles even one of the removed origin bits can
    // dominate the final Q24 depth. Use the existing full limiter width
    // when all three signed origin weights fit, with the same divisor
    // scale for the origin and both slopes. Attribute weights are unchanged.
    wire [2:0] depth_origin_fits, oriented_origin_fits;
    // The setup DSP and divider consume only the latched coefficient mode.
    // The public area output keeps the live expression, including idle
    // edges with a prior triangle's large_area latch.
    wire precise_depth_live = !wide && !(|area[46:20]) && (&depth_origin_fits);
    logic precise_depth;
    function automatic logic origin_fits_after_orient(input edge_t raw, input logic reverse);
        logic [12:0] high;
        high = raw[46:34];
        // Signed 35-bit bounds are asymmetric. Reversing excludes exactly
        // -2^34 and includes +2^34, without building a 47-bit negator here.
        origin_fits_after_orient = high == 13'h0000 ||
            (high == 13'h1fff && (!reverse || (|raw[33:0]))) ||
            (high == 13'h0001 && reverse && !(|raw[33:0]));
    endfunction
    // Raw -2^20 (low part zero) and +2^20 both normalize outside the
    // original small-area guard. The most-negative 47-bit value fails too.
    wire orient_area_fits = area[46] ? ((&area[45:20]) && (|area[19:0])) : !(|area[45:20]);
    always_ff @(posedge clk)
        if (state == ORIENT)
            precise_depth <= !wide && orient_area_fits && (&oriented_origin_fits);
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset)
        state inside {DEPTH_PRODUCTS, DEPTH_SUM, DIVIDE_LOAD, DIVIDE_PREFIX, DIVIDE, DIVIDE_SAVE} |->
        precise_depth == precise_depth_live);
`endif
    wire full_gradient = !precise_depth && !wider_weights && coefficient != 0;
    wire [34:0] coarse_area = wider_weights ? area[46:12] : area[40:6];
    wire [34:0] divided_area = precise_depth ? area[34:0] : coarse_area;
    wire [34:0] live_divided_area = precise_depth_live ? area[34:0] : coarse_area;
    wire prefix_fits = !(|quotient[81:69]) && quotient[68:34] < divided_area;
    // A strict comparison on the high bits certifies that the complete
    // 60-bit prefix is smaller than the divisor, independently of low bytes.
    wire short_prefix_fits = !(|quotient[81:57]) &&
                             quotient[56:30] < divided_area[34:8];
    always_ff @(posedge clk)
        if (state == DEPTH_PRODUCTS && coefficient == 0)
            large_area <= |area[46:35];
    assign triangle_area = large_area ? live_divided_area : area[34:0];
    assign tri_ready = state == IDLE && !reset;
    assign fragment_valid = state == WALK && (&covered) && !reset;
    assign advance = state == WALK && (!fragment_valid || fragment_ready);
    logic [9:0] first_pixel;
    logic [4:0] last_x;
    wire signed [26:0] center_x = wide ? $signed({16'b0,first_pixel[4:0],1'b1,5'b0}) :
                                        $signed({8'b0,first_pixel[4:0],1'b1,13'b0});
    logic [4:0] first_scan_y;
    // Clipped FP spans use tile-local coordinates. Y translation by
    // integral rows adds exactly dy per row before origin truncation.
    // The textured FP32 caller starts clipped triangles at tile origin.
    // Only a resolve has a supplied start pixel, and ends on the same row.
    localparam bit DIRECT_SPANS = EXTERNAL_DEPTH && TILE_OR_RESOLVE;
    // While walking a resolve, use the idle setup DSPs to evaluate the
    // pending span. The origin must be stable through all three arithmetic
    // stages, and the renderer must still own this exact primitive.
    wire prepare = DIRECT_SPANS && skip_depth && (state == WALK || state == IDLE);
    logic [2:0] prepared;
    logic reversed, resident;
    always_ff @(posedge clk) begin
        if (state == ORIENT) reversed <= area[46];
        if (reset || (state == IDLE && tri_valid && !reuse_span)) resident <= 0;
        else if (state == ORIENT && keep_triangle && skip_depth) resident <= 1;
        if (reset || !prepare || span_first != first_pixel) prepared <= 0;
        else prepared <= {prepared[1:0],1'b1};
    end
    wire reuse_span = tri_valid && tri_ready && prepare && resident && repeat_span &&
                      (&prepared) && span_first == first_pixel;
`ifdef VERILATOR
    int fast_spans, slow_spans;
    always_ff @(posedge clk) if (!reset && tri_valid && tri_ready && repeat_span) begin
        if (reuse_span) begin
            fast_spans <= fast_spans + 1;
            assert(wide_coordinates==wide && tri_x==vx && tri_y==vy && cull_mode==cull && !mip_mul);
            assert(span_first[4:0]<=span_last_x);
        end else slow_spans <= slow_spans + 1;
    end
    final $display("RESIDENT fast=%0d slow=%0d",fast_spans,slow_spans);
`endif
    wire span_mode = DIRECT_SPANS ? !skip_depth :
                     EXTERNAL_DEPTH && clip_rows && !skip_depth && first_pixel == 0;
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset)
        DIRECT_SPANS && state == ORIENT |->
        (skip_depth ? (!clip_rows && first_pixel[4:0] <= last_x) :
                      (clip_rows && first_pixel == 0)));
`endif
    wire [4:0] origin_y = span_mode ? first_scan_y : first_pixel[9:5];
    wire signed [26:0] center_y = wide ? $signed({16'b0,origin_y,1'b1,5'b0}) :
                                        $signed({8'b0,origin_y,1'b1,13'b0});
    assign new_row = &fragment_x;
    // Q12 coefficients each truncate toward zero. Saturate after interpolation.
    function automatic logic [31:0] saturate_depth(input logic [80:12] p);
        return p[80] ? 32'b0 : (|p[79:44] ? 32'hffff_ffff : p[43:12]);
    endfunction
    plane_t next_x_depth;
    assign next_x_depth = depth_value + depth_dx;
    assign fragment_depth = saturate_depth(depth_value[80:12]);
    assign fragment_depth_pair = VIS_PAIR ? saturate_depth(next_x_depth[80:12]) : 32'd0;
    // Scalar odd heads and single tails still use the original WALK.
    // Sample eligibility with the row so it cannot change on a stalled beat.
    assign fragment_pair = row_pair_enabled && fragment_valid && !fragment_x[0] &&
                           fragment_x < last_x;
    // Restoring radix four. The numerator has one leading zero, which
    // permits 41 identical steps for the signed 81-bit coefficient.
    assign shifted_remainder = {remainder, quotient[81:80]};
    assign trial_one = {1'b0, shifted_remainder} - {3'b0, divided_area};
    assign trial_two = {1'b0, shifted_remainder} - {2'b0, divided_area, 1'b0};
    assign trial_three = {1'b0, shifted_remainder} - {1'b0, three_areas};
    always_comb begin
        if (!trial_three[37]) begin
            quotient_digit = 3;
            next_remainder = trial_three[34:0];
        end else if (!trial_two[37]) begin
            quotient_digit = 2;
            next_remainder = trial_two[34:0];
        end else if (!trial_one[37]) begin
            quotient_digit = 1;
            next_remainder = trial_one[34:0];
        end else begin
            quotient_digit = 0;
            next_remainder = shifted_remainder[34:0];
        end
    end
    assign signed_quotient = negative ? -plane_t'(quotient[80:0]) : plane_t'(quotient[80:0]);

    // While the depth divider is busy, find each half-plane's transition
    // on all 32 scanlines. At x, probe is negative inside the prefix:
    // excluded pixels for a rising edge, included pixels for a falling edge.
    // The transition moves monotonically across successive rows.
    logic scanning;
    logic [4:0] scan_y, last_row;
    logic [5:0] boundary [3], lower [3], upper [3];
    logic [2:0] move_left, move_right;
    // Search a row in two stages. The first stage can work on Y+1
    // while stage two publishes Y. Freeze at the final issued row.
    logic coarse_valid;

    wire issue_row = span_mode && scanning && !(coarse_valid && scan_y == last_row);
    wire row_found = (DIRECT_SPANS || span_mode) ? coarse_valid : !(|move_left) && !(|move_right);
    wire [5:0] lower01 = lower[0] > lower[1] ? lower[0] : lower[1];
    wire [5:0] upper01 = upper[0] < upper[1] ? upper[0] : upper[1];
    wire [5:0] left_x = lower01 > lower[2] ? lower01 : lower[2];
    wire [5:0] end_x = upper01 < upper[2] ? upper01 : upper[2];
    logic [11:0] row_bounds [32];
    wire [5:0] row_left, row_end;
    assign {row_left,row_end} = row_bounds[fragment_y];
    logic [4:0] offset_bits;
    logic [2:0] offset_count;
    logic [4:0] offset_x;
    plane_t depth_offset;
    assign mip_area = area;
    assign mip_setup_valid = state == DEPTH_PRODUCTS && coefficient == 0;
    wire end_row = clip_rows ? (fragment_x == last_x ||
                                (fragment_pair && (fragment_x | 5'd1) == last_x)) : new_row;
    // scan_y is the first row not yet written. Consume older rows without
    // waiting for the scan to finish, never reading the slot being written.
    wire row_available = !scanning || fragment_y < scan_y;
    // A complete visibility row guarantees every stored depth is at least
    // the smallest incoming depth along the row, including failed Z tests.
    // Discard one 8-bit step of integer depth plus the 12 fractional bits.
    typedef logic signed [16:0] depth_bucket_t;
    typedef logic signed [17:0] endpoint_t;
    wire depth_bucket_t bucket_origin = depth_bucket_t'(depth_row >>> 20);
    // The opposite endpoint is conservatively evaluated at x=32.
    wire depth_bucket_t bucket_span = depth_bucket_t'(depth_dx >>> 15);
    wire range_ok = depth_row[80:36] == {45{depth_row[36]}} &&
                    depth_dx[80:31] == {50{depth_dx[31]}};
    wire endpoint_t bucket_end = endpoint_t'(bucket_origin) + endpoint_t'(bucket_span);
    wire endpoint_t low_bucket = bucket_span[16] ? bucket_end : endpoint_t'(bucket_origin);
    wire endpoint_t high_bucket = bucket_span[16] ? endpoint_t'(bucket_origin) : bucket_end;
    (* ramstyle = "no_rw_check" *) logic [15:0] row_floor [32];
    // A zero entry is the unlearned state. Clear the 32 words serially
    // during the first triangle's setup. A short setup safely bypasses it.
    logic [5:0] scrub;
    // A row-bound decision uses the previously registered current floor.
    // Read the next floor on that decision edge whether the current row
    // skips immediately or walks to its tail. No walker decision feeds
    // the RAM address, and while walking only the current row can retire.
    logic [15:0] stored_floor;
    logic floor_known;
    wire first_floor = state == DIVIDE_SAVE && coefficient == 2 && clip_rows;
    wire next_floor = state == ROW_BOUNDS && row_available && !final_row;
    wire read_floor = !reset && !discard_rows && visibility_rows && scrub[5] &&
                      (first_floor || next_floor);
    wire [4:0] floor_read_y = first_floor ? fragment_y : (fragment_y + 5'd1);
    always_ff @(posedge clk) begin
        if (read_floor) stored_floor <= row_floor[floor_read_y];
        // A prefetch suppressed during the scrub is logically zero once
        // the sweep completes. It cannot consume old tile contents.
        if (reset || discard_rows || !visibility_rows || !scrub[5]) floor_known <= 0;
        else if (read_floor) floor_known <= 1;
    end
    wire [15:0] new_floor = low_bucket[17] || low_bucket < 18'sd3 ? 16'd0 :
                            low_bucket[16] ? 16'hfffd : low_bucket[15:0] - 16'd2;
    wire skip_hidden_row = !EXTERNAL_DEPTH && visibility_rows && scrub[5] && range_ok && floor_known && stored_floor != 0 &&
                           high_bucket < $signed({2'b00,stored_floor});
    logic learn_full_row;
    logic [15:0] pending_floor;
    wire sweeping = !scrub[5];
    wire retire_floor = advance && end_row && fragment_valid && learn_full_row;
    always_ff @(posedge clk) begin
        if (reset || discard_rows || !visibility_rows) begin
            scrub <= 0;
            learn_full_row <= 0;
        end else begin
            if (sweeping) scrub <= scrub + 1'b1;
            if (state == ROW_BOUNDS && row_available) begin
                learn_full_row <= !sweeping && range_ok && row_left == 0 && row_end == 32 &&
                                  !skip_hidden_row && new_floor != 0;
                pending_floor <= new_floor;
            end
            if (advance && !fragment_valid) learn_full_row <= 0;
            if (sweeping || retire_floor)
                row_floor[sweeping ? scrub[4:0] : fragment_y] <= sweeping ? 16'd0 : pending_floor;
        end
    end

`ifdef VERILATOR
    // Reads only occur in DIVIDE_SAVE or ROW_BOUNDS. Live writes retire
    // in WALK, and a scrub write has priority over and suppresses reading.
    assert property (@(posedge clk) read_floor |-> !(sweeping || retire_floor));
    assert property (@(posedge clk) disable iff (reset || discard_rows)
        !EXTERNAL_DEPTH && state == ROW_BOUNDS && row_available && visibility_rows && scrub[5] |->
        (floor_known ? stored_floor : 16'd0) == row_floor[fragment_y]);
`endif

    wire empty_row = !DIRECT_SPANS && state == ROW_BOUNDS && row_available && (row_left >= row_end || skip_hidden_row);
    wire change_offset = !DIRECT_SPANS && state == ROW_BOUNDS && row_available && row_left < row_end && !skip_hidden_row && row_left[4:0] != offset_x;
    // ROW_BOUNDS has already validated this row. If x is unchanged,
    // use the retained offset; for x=0/1 use the same exact new seed that
    // this edge writes into the offset register. Longer offsets stay serial.
    // Wait for the floor scrub to finish before changing walker timing.
    wire direct_row_start = !DIRECT_SPANS && !reset && visibility_rows && (EXTERNAL_DEPTH || scrub[5]) &&
        state == ROW_BOUNDS && row_available && !empty_row &&
        (!change_offset || row_left <= 1);
    wire final_row = fragment_y == (clip_rows ? last_row : 5'd31);
    // Select the addends independently from downstream readiness. Only
    // the register enables depend on whether the fragment was accepted.
    wire y_successor = (state == WALK && end_row) || empty_row;
    wire step_y = !DIRECT_SPANS && y_successor && (advance || empty_row);
    wire start_row_value = !DIRECT_SPANS && (state == ROW_START || direct_row_start);
    // Keep the single-pixel successor independent: the paired pixel output
    // needs it even when the pair consumes the last columns of a row.
    wire plane_t depth_step_offset = (direct_row_start && change_offset) ?
                                    (row_left == 0 ? '0 : depth_dx) : depth_offset;
    wire plane_t depth_step_x = state == ROW_OFFSET ? depth_offset <<< 1 :
                                y_successor || start_row_value ? depth_row : depth_value;
    wire plane_t depth_step_y = state == ROW_OFFSET ? (offset_bits[4] ? depth_dx : '0) :
                            y_successor ? depth_dy : start_row_value ? depth_step_offset : depth_dx <<< 1;
    wire plane_t depth_step = depth_step_x + depth_step_y;
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset)
        state == ROW_OFFSET |-> !(step_y || start_row_value || advance || empty_row));
`endif

    // Conservatively keep the row containing the highest vertex. Its pixel
    // centers may still be outside. Larger rows cannot have any coverage.
    function automatic logic [4:0] containing_row(input logic [25:6] y, input logic long_coords);
        if (y[25]) return 0;
        if (long_coords) return (|y[24:11]) ? 5'd31 : y[10:6];
        return (|y[24:19]) ? 5'd31 : y[18:14];
    endfunction
    wire [4:0] min0 = containing_row(tri_y[0][25:6],wide_coordinates);
    wire [4:0] min1 = containing_row(tri_y[1][25:6],wide_coordinates);
    wire [4:0] min2 = containing_row(tri_y[2][25:6],wide_coordinates);
    wire [4:0] min01 = min0 < min1 ? min0 : min1;
    always_ff @(posedge clk)
        if (tri_valid && tri_ready) first_scan_y <= min01 < min2 ? min01 : min2;

    wire [4:0] y0 = containing_row(vy[0][25:6], wide);
    wire [4:0] y1 = containing_row(vy[1][25:6], wide);
    wire [4:0] y2 = containing_row(vy[2][25:6], wide);
    wire [4:0] upper_y = y0 > y1 ? y0 : y1;

    always_ff @(posedge clk) begin
        coarse_valid <= !reset && issue_row;
        if (state == EDGE_DELTA) last_row <= upper_y > y2 ? upper_y : y2;
        // Park the scan coordinates at the origin between triangles.
        if (!scanning) scan_y <= span_mode ? first_scan_y : 0;
        else if (row_found) scan_y <= scan_y + 1'b1;
        if (reset) scanning <= 0;
        else if (state == ORIENT) begin
            scanning <= clip_rows && keep_triangle;
        end else if (scanning && row_found) begin
            row_bounds[scan_y] <= {left_x,end_x};
            if (scan_y == last_row) scanning <= 0;
        end
    end

    // Append only non-empty rows. Counts include the full value 32.
    // Once published, each span is immutable until the next triangle.
    logic [5:0] produced, consumed;
    // Seeds and endpoints are published together, then consumed
    // under the same index. A single entry occupies four 40-bit slices.
    (* ramstyle = "M20K" *) logic [155:0] spans [32];
    wire [4:0] span_y, span_x, span_last;
    wire [2:0][46:0] seed, next_seed;
    assign {seed,span_y,span_x,span_last} = spans[consumed[4:0]];
    wire omit_this_span = DIRECT_SPANS && drop_rows[scan_y[0]];
    wire publish_span = scanning && span_mode && row_found && left_x < end_x && !omit_this_span;
    wire span_pending = produced != consumed;
    wire take_span = span_mode && span_pending &&
        (state == ROW_BOUNDS || (advance && end_row));
    always_ff @(posedge clk) begin
        if (reset || state == ORIENT) begin
            produced <= 0;
            consumed <= 0;
        end else begin
            if (publish_span) begin
                spans[produced[4:0]] <= {next_seed,scan_y,left_x[4:0],end_x[4:0]-1'b1};
                produced <= produced + 1'b1;
            end
            if (take_span) consumed <= consumed + 1'b1;
        end
    end
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset)
        publish_span |-> produced < 32 && end_x <= 32);
    assert property (@(posedge clk) disable iff (reset)
        take_span |-> span_x <= span_last && consumed < produced);
    assert property (@(posedge clk) disable iff (reset)
        DIRECT_SPANS && take_span |-> !drop_rows[span_y[0]]);
    assert property (@(posedge clk) disable iff (reset)
        DIRECT_SPANS && scanning && span_mode |-> drop_rows != 2'b11);
`endif

    for (genvar i = 0; i < 3; ++i) begin : edges
        localparam int NEXT = (i + 1) % 3;
        localparam int OPPOSITE = (i + 2) % 3;

        // Balanced around binary limb boundaries; all inputs to the
        // small signed multipliers are exactly representable in 18 bits.
        assign weight_lo[i] = $signed({1'b0, weight[i][16:0]});
        assign weight_hi[i] = $signed(weight[i][34:17]);
        assign depth_lo[i] = $signed({1'b0, vz[OPPOSITE][16:0]});
        assign depth_hi[i] = $signed({3'b0, vz[OPPOSITE][31:17]});
        (* multstyle = "dsp" *) wire signed [35:0] p00 = weight_lo[i] * depth_lo[i];
        (* multstyle = "dsp" *) wire signed [35:0] p01 = weight_lo[i] * depth_hi[i];
        (* multstyle = "dsp" *) wire signed [35:0] p10 = weight_hi[i] * depth_lo[i];
        (* multstyle = "dsp" *) wire signed [35:0] p11 = weight_hi[i] * depth_hi[i];
        assign dot_low_p[i] = 37'(p00);
        assign dot_cross_p[i] = 37'(p01) + 37'(p10);
        assign dot_high_p[i] = 37'(p11);
        function automatic logic [34:0] scale_weight(input logic [46:6] value);
            return wider_weights ? value[46:12] : value[40:6];
        endfunction
        assign mip_dx[OPPOSITE] = edge_dx[i][27:0];
        assign mip_dy[OPPOSITE] = edge_dy[i][27:0];
        assign fragment_weights[OPPOSITE] = large_area ? scale_weight(edge_value[i][46:6]) : edge_value[i][34:0];
        assign covered[i] = !edge_value[i][46] && (edge_value[i] != 0 || top_left[i]);
`ifdef VERILATOR
        edge_t next_x_edge;
        assign next_x_edge = edge_value[i] + edge_dx[i];
        assign covered_next[i] = VIS_PAIR && !next_x_edge[46] && (next_x_edge != 0 || top_left[i]);
`endif
        // The narrow per-pixel slopes are sign-extended coordinate deltas.
        // Keep their low bits so the three oriented gradients still sum to
        // zero. The origin and wide-coordinate path keep their existing scale.
        assign depth_origin_fits[i] = edge_row[i][46:34] == {13{edge_row[i][34]}};
        assign oriented_origin_fits[i] = origin_fits_after_orient(edge_row[i], area[46]);
        // ORIENT sets all origins together. A resident span uses the
        // saved winding after setup has already normalized the area.
        wire orient_negative = state == ORIENT ? area[46] : reversed;
        // The tile path either starts a resolve at this exact origin
        // or scans coverage from a top-left biased origin. Only one
        // offset is live on a given orientation edge.
        wire orient_resolve = !DIRECT_SPANS || skip_depth;
        wire decrement = orient_resolve ? orient_negative : !top_left[i];
        wire edge_t adjusted = edge_row[i] - edge_t'(decrement);
        wire edge_t oriented = adjusted ^ {47{orient_negative}};
        wire edge_t setup_weight = coefficient == 0 ? edge_row[i] :
                                    coefficient == 1 ? edge_dx[i] : edge_dy[i];
        assign weight[i] = (precise_depth || full_gradient) ?
                           setup_weight[34:0] : scale_weight(setup_weight[46:6]);

        edge_t probe;
        // A prefix of the 5-bit row X times a signed 27-bit edge delta
        // fits in 32 bits. Preserve signed extension at the shared sum.
        logic signed [31:0] edge_offset;
        logic signed [26:0] stride_narrow, row_delta_narrow;
        wire edge_t stride = edge_t'(stride_narrow);
        wire edge_t row_delta = edge_t'(row_delta_narrow);
        wire flipped = area[46];
        wire falling = flipped ? edge_dx[i] > 0 : edge_dx[i] < 0;
        // Fold the exclusive-edge bias before winding/reflection.
        wire edge_t biased_origin = DIRECT_SPANS ? adjusted :
            edge_row[i] - edge_t'(!top_left[i]);
        wire edge_t initial_probe = biased_origin ^ {47{flipped ^ falling}};
        // For a negative origin, find the largest x <= 31 with
        // x * stride <= ~probe. Saturation is exact since the largest
        // stride is 2^26 - 1. Zero stride naturally selects all 32.
        wire [30:0] limit = &probe[45:31] ? ~probe[30:0] : '1;
        wire [31:0] step_x = {6'b0, stride_narrow[25:0]};
        wire [31:0] sub16 = {1'b0, limit} - (step_x << 4);
        wire [30:0] rem16 = sub16[31] ? limit : sub16[30:0];
        wire [31:0] sub8 = {1'b0, rem16} - (step_x << 3);
        logic [30:0] rem8;
        logic [1:0] hi;
        logic negative;
        always_ff @(posedge clk) begin
            if (issue_row) begin
                negative <= probe[46];
                hi <= {~sub16[31], ~sub8[31]};
                rem8 <= sub8[31] ? rem16 : sub8[30:0];
            end
        end
        wire [31:0] sub4 = {1'b0, rem8} - (step_x << 2);
        wire [30:0] rem4 = sub4[31] ? rem8 : sub4[30:0];
        wire [31:0] sub2 = {1'b0, rem4} - (step_x << 1);
        wire [30:0] rem2 = sub2[31] ? rem4 : sub2[30:0];
        wire [5:0] fine = negative ?
            {1'b0, hi, ~sub4[31], ~sub2[31], ({1'b0, rem2} >= step_x)} + 6'd1 : 6'd0;
        wire [5:0] transition_x = (DIRECT_SPANS || span_mode) ? fine : boundary[i];
        assign lower[i] = edge_dx[i][46] ? 6'd0 : transition_x;
        assign upper[i] = edge_dx[i][46] ? transition_x : 6'd32;
        assign move_right[i] = boundary[i] < 32 && probe[46];
        // A signed extra bit preserves the comparison across both wrap
        // endpoints. Use its low bits as the same subtraction's new probe.
        wire signed [47:0] probe_delta = 48'(probe) - 48'(stride);
        assign move_left[i] = boundary[i] != 0 && !probe_delta[47];
        // On row zero the search starts at 0, so a forward step of
        // eight lands at or before 32. If that passes the transition,
        // back up one pixel per clock. Each backward step leaves a
        // nonnegative probe, so the search cannot reverse again.
        wire first_scan = EXTERNAL_DEPTH && !span_mode && scan_y == 0;
        wire edge_t forward_step = first_scan ? stride <<< 3 : stride;
        wire edge_t probe_step = probe + (move_right[i] ? forward_step : row_delta);
        `ifdef VERILATOR
        edge_t origin_check;
        always_ff @(posedge clk) begin
            if (!scanning) origin_check <= initial_probe;
            if (!reset && first_scan && scanning) begin
                assert (stride >= 0);
                assert (boundary[i] <= 32);
                if (move_right[i]) assert (boundary[i][2:0] == 0);
                assert (probe == origin_check + edge_t'({1'b0,boundary[i]}) * stride);
                if (row_found) begin
                    assert (boundary[i] == 0 || probe_delta[47]);
                    assert (boundary[i] == 32 || !probe[46]);
                end
            end
        end
        `endif
        // The coverage probe already steps the edge origin once per
        // issued row. Undo its sign convention for the accepted span.
        // Recover the excluded-edge bias in the low carry of the sum.
        wire signed [31:0] x_term = edge_dx_narrow[i] * $signed({1'b0,left_x[4:0]});
        edge_t span_origin;
        always_ff @(posedge clk) begin
            if (issue_row)
                span_origin <= probe ^ {47{edge_dx[i][46]}};
        end
        assign next_seed[i] = span_origin + edge_t'(x_term) + edge_t'(!top_left[i]);
`ifdef VERILATOR
        edge_t edge_check;
        always_ff @(posedge clk) begin
            if (state == ORIENT) edge_check <= orient_negative ? -edge_row[i] : edge_row[i];
            else if (scanning && row_found) edge_check <= edge_check + edge_dy[i];
            if (!reset && publish_span)
                assert ((span_origin + edge_t'(!top_left[i])) == edge_check);
        end
`endif
        wire edge_t row_offset_term = (direct_row_start && change_offset) ?
                                     (row_left == 0 ? '0 : edge_dx[i]) : edge_t'(edge_offset);
        wire edge_t walk_a = state == ROW_OFFSET ? edge_t'(edge_offset) <<< 1 :
                             y_successor || start_row_value ? edge_row[i] : edge_value[i];
        wire edge_t walk_b = state == ROW_OFFSET ? (offset_bits[4] ? edge_dx[i] : '0) :
                       y_successor ? edge_dy[i] : start_row_value ? row_offset_term :
                       fragment_pair ? edge_dx[i] <<< 1 : edge_dx[i];
        wire edge_t walked = DIRECT_SPANS ?
            edge_value[i] + (fragment_pair ? edge_dx[i] <<< 1 : edge_dx[i]) :
            walk_a + walk_b;
        always_ff @(posedge clk) begin
            // Both increments are invariant under winding normalization.
            // They can track the edge coefficients without a stage enable.
            stride_narrow <= 27'(edge_dx[i][46] ? -edge_dx[i] : edge_dx[i]);
            row_delta_narrow <= 27'((flipped ^ falling) ? -edge_dy[i] : edge_dy[i]);
            if (!scanning) begin
                boundary[i] <= 0;
                probe <= initial_probe;
            end else if (DIRECT_SPANS || span_mode) begin
                if (issue_row) probe <= probe + row_delta;
            end else begin
                if (move_right[i]) begin
                    probe <= probe_step;
                    boundary[i] <= boundary[i] + (first_scan ? 6'd8 : 6'd1);
                end else if (move_left[i]) begin
                    probe <= probe_delta[46:0];
                    boundary[i] <= boundary[i] - 1'b1;
                end else if (row_found) probe <= probe_step;
            end
            if (state == ORIENT) edge_offset <= 0;
            else if (change_offset) edge_offset <= row_left == 0 ? '0 : 32'(edge_dx[i]);
            else if (state == ROW_OFFSET)
                edge_offset <= 32'(walked);
        end
`ifdef VERILATOR
        assert property (@(posedge clk) disable iff (reset)
            state == ROW_START |-> edge_t'(edge_offset) == edge_dx[i] * edge_t'(fragment_x));
        assert property (@(posedge clk) disable iff (reset)
            state == ROW_OFFSET |-> walked[46:32] == {15{walked[31]}});
`endif

        // The two negations write the same register on disjoint
        // edges. Put operand selection before the single negator.
        wire orient_reverse = state == ORIENT && area[46];
        wire signed [26:0] flip_dx_operand = orient_reverse ? edge_dx_narrow[i] : dy[i];
        always_ff @(posedge clk) begin
            if (state == EDGE_COEFFICIENTS || orient_reverse)
                edge_dx_narrow[i] <= -flip_dx_operand;
            if (state == EDGE_DELTA) begin
                dx[i] <= 27'($signed(vx[NEXT])) - 27'($signed(vx[i]));
                dy[i] <= 27'($signed(vy[NEXT])) - 27'($signed(vy[i]));
            end
            if (state == EDGE_DELTA || prepare) begin
                ox[i] <= center_x - 27'($signed(vx[i]));
                oy[i] <= center_y - 27'($signed(vy[i]));
            end
            if (state == EDGE_PRODUCTS || prepare) begin
                products_x[i] <= dx[i] * oy[i];
                products_y[i] <= dy[i] * ox[i];
            end
            if (state == EDGE_COEFFICIENTS || prepare) begin
                setup_edge_t unscaled_origin;
                unscaled_origin = setup_edge_t'(products_x[i]) - setup_edge_t'(products_y[i]);
                // Row storage is idle until ORIENT and also carries the
                // oriented origin to the first DEPTH_PRODUCTS edge.
                edge_row[i] <= wide ? edge_t'(unscaled_origin >>> 6) : edge_t'(unscaled_origin >>> 14);
            end
            if (state == EDGE_COEFFICIENTS) begin
                edge_dy_narrow[i] <= dx[i];
                // Y grows down; top and left edges include pixels on the edge.
                top_left[i] <= dy[i] < 0 || (dy[i] == 0 && dx[i] > 0);
            end
            if (state == ORIENT) begin
                if (area[46]) begin
                    edge_dy_narrow[i] <= 27'(-edge_dy[i]);
                    top_left[i] <= !top_left[i];
                end
                if (!DIRECT_SPANS) edge_row[i] <= oriented;
            end
            if ((state == ORIENT && orient_resolve) || reuse_span) begin
                edge_value[i] <= oriented;
            end
`ifdef VERILATOR
            if (reuse_span) begin
                setup_edge_t exact_origin;
                exact_origin = setup_edge_t'(dx[i]) * setup_edge_t'(27'(center_y - 27'($signed(vy[i])))) -
                    setup_edge_t'(dy[i]) * setup_edge_t'(27'(center_x - 27'($signed(vx[i]))));
                assert(edge_row[i] == (wide ? edge_t'(exact_origin >>> 6) : edge_t'(exact_origin >>> 14)));
            end
`endif
            if (step_y) edge_row[i] <= walked;
            if (take_span) edge_value[i] <= seed[i];
            else if (start_row_value || advance || empty_row) edge_value[i] <= walked;
        end
    end

    // EDGE_PRODUCTS completes before mip setup. The owner blocks the
    // next triangle until the last gradient has left this datapath.
    wire signed [26:0] factor_a = mip_mul ?
        (mip_y ? mip_dy[0][26:0] : mip_dx[0][26:0]) : dy[0];
    wire signed [26:0] factor_b = mip_mul ?
        (mip_y ? mip_dy[1][26:0] : mip_dx[1][26:0]) : dx[0];
    wire signed [26:0] value_a = mip_mul ? 27'(mip_left) : dx[2];
    wire signed [26:0] value_b = mip_mul ? 27'(mip_right) : dy[2];
    wire setup_edge_t unscaled_area = setup_edge_t'(area_a) - setup_edge_t'(area_b);
    assign mip_difference = unscaled_area[46:0];
`ifdef VERILATOR
    always_ff @(posedge clk) if (!reset && mip_mul) begin
        assert(state!=EDGE_PRODUCTS && state!=EDGE_COEFFICIENTS && state!=ORIENT);
        assert($signed(mip_dx[0])+$signed(mip_dx[1])+$signed(mip_dx[2])==0);
        assert($signed(mip_dy[0])+$signed(mip_dy[1])+$signed(mip_dy[2])==0);
    end
`endif
    always_ff @(posedge clk) begin
        if (state == EDGE_DELTA)
            flat_depth <= vz[0] == vz[1] && vz[1] == vz[2];
        // Edge two is the reversed 0→2 delta. Swap the products to
        // preserve the sign of their downstream subtraction.
        if (state == EDGE_PRODUCTS || mip_mul) begin
            area_a <= factor_a * value_a;
            area_b <= factor_b * value_b;
        end
        if (state == EDGE_COEFFICIENTS) begin
            area <= wide ? edge_t'(unscaled_area >>> 6) : edge_t'(unscaled_area >>> 14);
        end
        if (state == ORIENT && area[46])
            area <= -area;
        if (state == DEPTH_PRODUCTS) begin
            dot_low <= 36'(dot_low_p[0] + dot_low_p[1] + dot_low_p[2]);
            dot_cross <= dot_cross_p[0] + dot_cross_p[1] + dot_cross_p[2];
            dot_high <= 35'(dot_high_p[0] + dot_high_p[1] + dot_high_p[2]);
        end
        if (state == DEPTH_SUM) begin
            // Rounded edge weights need not sum to the rounded area.
            // For a constant plane, load the exact origin and zero slopes
            // through the existing Q12 alignment, bypassing division.
            if (flat_depth)
                depth_numerator <= coefficient == 0 ? numerator_t'({1'b0,vz[0]}) : '0;
            else
                depth_numerator <= numerator_t'({1'b0,dot_low}) +
                                   (numerator_t'(dot_cross) <<< 17) +
                                   (numerator_t'(dot_high) <<< 34);
        end
        if (state == DIVIDE_LOAD) begin
            negative <= depth_numerator[68];
            // Account for the six extra slope bits in the dividend alignment,
            // retaining Q12 plane coefficients and the same divider width.
            quotient <= full_gradient ?
                         {7'b0, (depth_numerator[68] ? -depth_numerator : depth_numerator), 6'b0} :
                         {1'b0, (depth_numerator[68] ? -depth_numerator : depth_numerator), 12'b0};
            three_areas <= {2'b0,divided_area} + {1'b0,divided_area,1'b0};
            remainder <= 0;
            divide_step <= 40;
        end
        // If the high 48 dividend bits are less than the divisor, the first
        // 24 radix-four digits are zero. Seed their exact remainder and run
        // the same recurrence for the remaining bits. The full path covers
        // coefficients with a larger magnitude, including far-off origins.
        if (state == DIVIDE_PREFIX) begin
            // Thirty leading zero digits can be removed with the tighter
            // certificate. Keep all low remainder bits for the recurrence.
            if (short_prefix_fits) begin
                quotient <= {quotient[21:0],60'd0};
                remainder <= quotient[56:22];
                divide_step <= 10;
            end else if (prefix_fits) begin
                quotient <= {quotient[33:0],48'd0};
                remainder <= quotient[68:34];
                divide_step <= 16;
            end
        end
        if (state == DIVIDE) begin
            quotient <= {quotient[79:0], quotient_digit};
            remainder <= next_remainder;
            divide_step <= divide_step - 1'b1;
        end
        if (state == DIVIDE_SAVE) begin
            case (coefficient)
                0: begin
                    depth_row <= signed_quotient;
                    depth_value <= signed_quotient;
                end
                1: depth_dx <= signed_quotient;
                2: depth_dy <= signed_quotient;
                default: ;
            endcase
        end
        if (state == ORIENT) depth_offset <= 0;
        else if (change_offset) depth_offset <= row_left == 0 ? '0 : depth_dx;
        else if (state == ROW_OFFSET)
            depth_offset <= depth_step;
        if (step_y) depth_row <= depth_step;
        if (start_row_value || advance || empty_row)
            depth_value <= (advance && !step_y && !pair_advance) ? next_x_depth : depth_step;
    end

    always_ff @(posedge clk) begin
        if (reset) begin
            state <= IDLE;
            fragment_x <= 0;
            fragment_y <= 0;
            coefficient <= 0;
            row_pair_enabled <= 0;
        end else begin
            if (prepare) first_pixel <= span_first;
            case (state)
                IDLE: if (tri_valid) begin
                    wide <= wide_coordinates;
                    cull <= cull_mode;
                    first_pixel <= span_first;
                    last_x <= span_last_x;
                    vx <= tri_x;
                    vy <= tri_y;
                    vz <= tri_depth;
                    row_pair_enabled <= 0;
                    if (reuse_span) begin
                        state <= WALK;
                        {fragment_y,fragment_x} <= first_pixel;
                    end else state <= EDGE_DELTA;
                end
                EDGE_DELTA: state <= EDGE_PRODUCTS;
                EDGE_PRODUCTS: state <= EDGE_COEFFICIENTS;
                EDGE_COEFFICIENTS: state <= ORIENT;
                ORIENT: begin
                    coefficient <= 0;
                    offset_x <= 0;
                    {fragment_y,fragment_x} <= first_pixel;
                    state <= keep_triangle ? DEPTH_PRODUCTS : IDLE;
                end
                DEPTH_PRODUCTS: begin
                    if (skip_depth) state <= WALK;
                    else if (EXTERNAL_DEPTH) state <= clip_rows ? ROW_BOUNDS : WALK;
                    else state <= DEPTH_SUM;
                end
                DEPTH_SUM: state <= DIVIDE_LOAD;
                DIVIDE_LOAD: state <= flat_depth || depth_numerator == 0 ? DIVIDE_SAVE : DIVIDE_PREFIX;
                DIVIDE_PREFIX: state <= DIVIDE;
                DIVIDE: if (divide_step == 0)
                    state <= DIVIDE_SAVE;
                DIVIDE_SAVE: begin
                    coefficient <= coefficient + 1'b1;
                    state <= coefficient == 2 ? (clip_rows ? ROW_BOUNDS : WALK) : DEPTH_PRODUCTS;
                end
                ROW_BOUNDS: if (DIRECT_SPANS || span_mode) begin
                    if (!span_pending && !scanning) state <= IDLE;
                end else if (row_available) begin
                    if (empty_row) begin
                        fragment_y <= fragment_y + 1'b1;
                        if (final_row) state <= IDLE;
                    end else begin
                        fragment_x <= row_left[4:0];
                        last_x <= row_end[4:0] - 1'b1;
                        offset_x <= row_left[4:0];
                        // The scan RAM is indexed by absolute tile row but its
                        // edge origin is first_pixel. Nonzero start Y is not
                        // a certified interval and stays on the scalar path.
                        row_pair_enabled <= VIS_PAIR && visibility_rows && (EXTERNAL_DEPTH || scrub[5]) &&
                                            first_pixel[9:5] == 0;
                        // Keep the exact X offset for rows that start at
                        // the same column. A new offset seeds the leading
                        // one with dx and evaluates only the remaining bits.
                        casez (row_left[4:1])
                            4'b1???: {offset_bits,offset_count} <= {row_left[3:0],1'b0,3'd3};
                            4'b01??: {offset_bits,offset_count} <= {row_left[2:0],2'b0,3'd2};
                            4'b001?: {offset_bits,offset_count} <= {row_left[1:0],3'b0,3'd1};
                            default: {offset_bits,offset_count} <= {row_left[0],4'b0,3'd0};
                        endcase
                        state <= direct_row_start ? WALK :
                                 change_offset && row_left > 1 ? ROW_OFFSET : ROW_START;
                    end
                end
                ROW_OFFSET: begin
                    offset_bits <= offset_bits << 1;
                    offset_count <= offset_count - 1'b1;
                    if (offset_count == 0) state <= ROW_START;
                end
                ROW_START: state <= WALK;
                WALK: if (advance) begin
                    fragment_x <= fragment_x + (fragment_pair ? 5'd2 : 5'd1);
                    if (skip_depth && fragment_x == last_x) state <= IDLE;
                    else if (end_row && (DIRECT_SPANS || span_mode)) begin
                        state <= scanning ? ROW_BOUNDS : IDLE;
                    end else if (end_row) begin
                        fragment_y <= fragment_y + 1'b1;
                        if (final_row) state <= IDLE;
                        else if (clip_rows) state <= ROW_BOUNDS;
                    end
                end
                default: state <= IDLE;
            endcase
            if (take_span) begin
                fragment_y <= span_y;
                fragment_x <= span_x;
                last_x <= span_last;
                row_pair_enabled <= VIS_PAIR && visibility_rows;
                state <= WALK;
            end
        end
    end
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset)
        fragment_pair |-> (&covered_next));
    assert property (@(posedge clk) disable iff (reset)
        !EXTERNAL_DEPTH && state == ROW_START |-> depth_offset == depth_dx * plane_t'(fragment_x));
`endif
endmodule

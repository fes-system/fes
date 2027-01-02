// Standalone 640x480 FBI drawing subset. Vertex and plane registers
// can change in DRAIN. Other draw state is stable through busy.
// Memory is an 8 MiB logical window with 256-bit beats.
// Opaque pixels use write strobes. Blending can read a destination beat.
module fes_sst1_raster (
    input  logic clk, reset, sampler_reset, start, fill, negative, back, aux, rgb,
    input  logic dither, subpixel, constant_rgb,
    input  logic [9:0] left, right, low_y, high_y,
    input  logic [2:0][15:0] vx, vy,
    input  logic [2:0][23:0] colour, dc_dx, dc_dy,
    input  logic [23:0] flat_rgb,
    input  logic [15:0] depth,
    input  logic [2:0][31:0] z_plane,
    input  logic [2:0][37:0] w_plane,
    input  logic [2:0][23:0] alpha_plane,
    input  logic bias, alpha_from_color0,
    input  logic [7:0] alpha0,
    input  logic z_test, w_test, bottom_origin,
    input  logic [2:0] z_function,
    input  fes_sst1_pkg::texture_t tex,
    input  logic invalidate,
    output logic busy, parameters_free,
    output wire [6:0] raster_events,
    output logic mem_valid, mem_read, gather,
    input wire [255:0] tmu_rdata,
    input  logic texture_ready, tmu_rvalid, read_ready, write_ready, mem_idle, mem_rvalid, mem_rdepth,
    input  logic [255:0] mem_rdata,
    output logic [22:5] mem_addr,
    output logic [255:0] mem_data,
    output logic [31:0] mem_be
);
    typedef enum logic [2:0] {IDLE, MULTIPLY, WAIT_SPAN, SCAN, CLEAR, DRAIN} state_t;
    state_t state;
    assign busy = state != IDLE;
    assign parameters_free = state == DRAIN;

    function automatic logic [9:0] bound(input logic signed [15:0] v,
                                          input logic [9:0] limit, input logic upper);
        if (v < 0) return 0;
        if ($unsigned(v[15:4]) >= {2'b0,limit}) return limit;
        return v[13:4] + {9'b0,upper};
    endfunction
    function automatic logic [9:0] smaller(input logic [9:0] a, b);
        return a < b ? a : b;
    endfunction
    function automatic logic [9:0] larger(input logic [9:0] a, b);
        return a > b ? a : b;
    endfunction

    // SST-1 vertices arrive sorted by Y. Bounds are inclusive at the low
    // end and exclusive at the high end. The edge tests trim the last pixel.
    wire [9:0] xmin = smaller(bound(vx[0],640,0), smaller(bound(vx[1],640,0), bound(vx[2],640,0)));
    wire [9:0] xmax = larger(bound(vx[0],640,1), larger(bound(vx[1],640,1), bound(vx[2],640,1)));
    wire [9:0] x0 = fill ? left : larger(left, xmin);
    wire [9:0] x1 = smaller(right, fill ? 10'd640 : xmax);
    wire [9:0] lo = bottom_origin ? 10'd480 - smaller(high_y,480) : low_y;
    wire [9:0] hi = bottom_origin ? 10'd480 - smaller(low_y,480) : high_y;
    wire [9:0] y0 = fill ? lo : larger(lo, bound(vy[0],480,0));
    wire [9:0] y1 = smaller(hi, fill ? 10'd480 : bound(vy[2],480,1));

    logic [9:0] x, y, first_x, end_x, end_y;
    logic clear_z;
    logic [15:0] line;
    localparam logic [15:0] SURFACE = 16'd19200; // 40 beats per row, 480 rows
    wire [15:0] colour_base = back ? SURFACE : 16'd0;
    wire [9:0] first_row = bottom_origin ? 10'd479-y0 : y0;
    wire [15:0] first_line = {6'b0,first_row} * 16'd40;
    wire [15:0] z_base = SURFACE * 16'd2;
    logic wr_valid, sampled, transparent, keyed;
    logic [15:0] wr_addr;
    logic [22:5] rd_addr;
    logic [31:0] wr_be;
    logic [255:0] wr_data;
    // The writer can advance one more beat while AXI is stalled. Keep
    // the older beat stable until accepted, ahead of any pending read.
    logic held;
    // Keep a local copy of the writer state at the interpolation planes.
    // The wide beat registers and plane accumulators otherwise share a
    // single enable path across the rasterizer.
    (* preserve, dont_merge *) logic plane_held, plane_valid, plane_z;
    logic [15:0] held_addr;
    logic [31:0] held_be;
    logic [255:0] held_data;
    always_ff @(posedge clk) begin
        if (reset || write_ready) begin
            held <= 0;
            plane_held <= 0;
        end
        else if (!held && wr_valid) begin
            held <= 1;
            plane_held <= 1;
            {held_addr,held_be,held_data} <= {wr_addr,wr_be,wr_data};
        end
    end
    wire idle = mem_idle && !held;
    logic [23:0] texture_rgb;
    wire [15:0] beat = line + {10'd0,x[9:4]};
    // A draw visits each covered beat once. Reserve originals in span
    // order, consume them at the Z test, free them at pixel retirement.
    // The scan and merge have independent read ports. A rejected lane
    // still advances the same queue as a passing one.
    (* ramstyle = "MLAB, no_rw_check" *) logic [256:0] originals [32];
    logic [4:0] put, cursor, get;
    logic [31:0] filled;
    wire [255:0] z_data = originals[cursor][255:0];
    wire [256:0] saved = originals[get];
    logic z_pending, texture_read;
    logic [15:0] z_write_addr;
    logic [255:0] z_pixels, with_z, z_write_data;
    logic signed [49:0] z_value;
    // Encode reciprocal W as leading zero count plus inverted mantissa.
    function automatic logic [15:0] w_depth(input logic signed [55:0] value);
        logic [3:0] exponent;
        logic [11:0] mantissa;
        if (|value[55:34]) return 0;
        if (!(|value[33:18])) return 16'hffff;
        exponent = 0;
        for (int j=0; j<16; j++) if (value[j+18]) exponent = 4'(15-j);
        mantissa = 12'(value[33:0] >> (6'd21 - {2'b0,exponent}));
        if (exponent == 15 && mantissa == 0) return 16'hffff;
        return {exponent,~mantissa} + 16'd1;
    endfunction
    wire signed [55:0] w_value;
    wire [15:0] raw_depth = w_test ? w_depth(w_value) : z_value < 0 ? 16'd0 : |z_value[48:32] ? 16'hffff : z_value[31:16];
    wire signed [17:0] adjusted = $signed({2'b00,raw_depth}) + $signed({{2{depth[15]}},depth});
    wire [15:0] incoming = !bias ? raw_depth : adjusted[17] ? 16'd0 :
                           adjusted[16] ? 16'hffff : adjusted[15:0];
    wire [15:0] stored = z_data[16*x[3:0] +: 16];
    wire z_pass = !z_test || (incoming < stored ? z_function[0] :
                              incoming == stored ? z_function[1] : z_function[2]);
    wire z_miss = state == SCAN && z_test && !filled[cursor];
    // The span buffer holds the coordinates alongside the registered
    // interpolation products. Refill only from registered empty state so
    // pixel stalls never drive the span solver or plane multipliers.
    logic span_valid, prepared;
    logic [9:0] span_x, span_end, span_y, ready_x, ready_end, ready_y;
    logic [15:0] ready_line;
    // The Z walker takes spans from the solver. Store their two
    // endpoints for interpolation in the same order, including empty
    // rows. Keeping every row lets us reconstruct Y with one counter.
    logic [9:0] walk_x, walk_end, walk_y;
    wire [9:0] walk_row = bottom_origin ? 10'd479-walk_y : walk_y;
    (* ramstyle = "MLAB, no_rw_check" *) logic [19:0] limits [16];
    logic [3:0] tail, head;
    logic [5:0] walk_left;
    logic [15:0] probe_addr;
    logic lookup_valid;
    wire walking = |walk_left;
    wire [5:0] end_beat = walk_end[9:4] + {5'b0,|walk_end[3:0]};
    wire room = put + 5'd1 != get;
    wire returned = mem_rvalid && mem_rdepth;
    logic [4:0] pending_slot [4];
    logic [1:0] issue_slot, return_slot;
    logic [2:0] in_flight;
    // One bit per 32-byte Z beat. A full clear establishes every bit
    // before the next triangle can start. Later depth writes dirty the
    // affected beat, even for one lane. Invalidate on external uploads
    // (including LFB writes) and never assume power-up memory contents.
    (* ramstyle = "M20K, no_rw_check" *) logic [15:0] cleared [1200];
    logic tracked, dirty, restoring, update_hit, probe_hit;
    logic [10:0] word_addr;
    logic [3:0] dirty_lane, probe_lane;
    logic [15:0] previous_flags, probe_flags, forwarded;
    wire fresh = probe_hit ? forwarded[probe_lane] : probe_flags[probe_lane];
    wire [15:0] flags = restoring ? 16'hffff :
        (update_hit ? forwarded : previous_flags) & ~(16'b1 << dirty_lane);
    logic [15:0] clear_depth;
    wire [14:0] lookup_index = 15'(probe_addr - z_base);
    wire [14:0] write_index = 15'(wr_addr - z_base);
    always_ff @(posedge clk) begin
        if (reset || invalidate) tracked <= 0;
        else if (start && fill && aux) begin
            tracked <= x0 == 0 && x1 == 640 && y0 == 0 && y1 == 480;
            clear_depth <= depth;
        end
        // A tracked clear covers whole words. Dirty one beat at a time,
        // forwarding the previous write to both synchronous read ports.
        dirty <= !reset && wr_valid && !held && wr_addr >= z_base;
        if (dirty && !reset) cleared[word_addr] <= flags;
        forwarded <= flags;
        if (wr_valid && !held && wr_addr >= z_base) begin
            restoring <= fill;
            word_addr <= write_index[14:4];
            dirty_lane <= write_index[3:0];
            previous_flags <= cleared[write_index[14:4]];
            update_hit <= dirty && word_addr == write_index[14:4];
        end
        if (walking) begin
            probe_lane <= lookup_index[3:0];
            probe_flags <= cleared[lookup_index[14:4]];
            probe_hit <= dirty && word_addr == lookup_index[14:4];
        end
    end
    // Direct-mapped write-through Z cache. A full clear starts a new
    // epoch without clearing tag RAM. Only beats dirtied since that clear
    // can hit, and each such write installed its own complete tagged line.
    // Uploads and partial clears disable both the map and cache together.
    localparam int Z_BITS = 9;
    (* ramstyle = "M20K, no_rw_check" *) logic [271-Z_BITS:0] z_lines [1<<Z_BITS];
    logic [255:0] line_data;
    logic [15:Z_BITS] line_tag;
    logic install, collision;
    logic [15:0] install_addr;
    logic [255:0] updated, original;
    logic [15:0] modified;
    logic [255:0] merged;
    for (genvar lane=0; lane<16; lane++) begin : g_merge_z
        assign merged[16*lane +: 16] = modified[lane] ?
            updated[16*lane +: 16] : original[16*lane +: 16];
    end
    always_ff @(posedge clk) begin
        if (install) z_lines[install_addr[Z_BITS-1:0]] <= {install_addr[15:Z_BITS],merged};
        {line_tag,line_data} <= z_lines[probe_addr[Z_BITS-1:0]];
        collision <= install && install_addr[Z_BITS-1:0] == probe_addr[Z_BITS-1:0];
    end
    wire line_hit = !collision && line_tag == probe_addr[15:Z_BITS];
    wire local_z = tracked && (fresh || line_hit);
    logic retire, reject, skip_colour;
    logic fast_busy, fast_valid, fast_ready, fast_request, projectable;
    logic [47:0] denom, s_fixed, t_fixed;
    logic [16:0] fast_address;
    logic [23:0] fast_rgb, fast_texel;
    fes_sst1_pkg::pixel_t token, delayed;
    // The TMU and Z fetches share address issue. Give the stalled
    // filter priority and always retire a pending write first.
    // A draw visits each destination beat once and posts it after its
    // last lane. Texture storage is separate. Only DRAIN needs to fence
    // earlier writes before the next draw, LFB access or upload starts.
    assign gather = state == CLEAR || state == SCAN || state == WAIT_SPAN ||
                    (state == DRAIN && (fast_busy || retire));
    wire read_slot = !held && !wr_valid && read_ready;
    logic [3:0] fast_level;
    logic [1:0] negative_st;
    logic [7:0] coverage, opacity;
    // Buffer the already filtered pixels, so a fractional lane can request
    // colour while earlier lanes retire. Two line slots cover the current
    // and following beat. References protect each line until its last user,
    // even if the pipeline drains to the serial sampler mid-span.
    typedef struct packed {
        fes_sst1_pkg::pixel_t pixel;
        logic [23:0] rgb, key;
        logic [7:0] fog, alpha;
        logic blend, slot;
    } filtered_t;
    filtered_t arriving, front_pixel;
    localparam int FILTERED_BITS = $bits(filtered_t);
    (* ramstyle = "MLAB, no_rw_check" *) logic [FILTERED_BITS-1:0] pending_pixels [16];
    logic [3:0] writer, reader;
    logic [4:0] users [2];
    logic [1:0] resident;
    logic [15:0] destination [2];
    logic [255:0] dst_data [2];
    logic outstanding, dst_pending, response_slot, pipe_valid, pipe_busy;
    logic [23:0] pipe_texel;
    wire paired_texel = tex.argb1555 || tex.ap88;
    assign arriving.key = pipe_texel;
    assign arriving.blend = arriving.pixel.emit_pixel && paired_texel && tex.blend &&
                            arriving.alpha != 0 && arriving.alpha != 255;
    wire hit0 = resident[0] && arriving.pixel.beat == destination[0];
    wire hit1 = resident[1] && arriving.pixel.beat == destination[1];
    assign arriving.slot = hit1 || (!hit0 && users[0] != 0);
    wire space = writer + 4'd1 != reader;
    wire allocate = pipe_valid && space && arriving.blend && !hit0 && !hit1;
    // The single-port card model shares the non-depth response channel
    // with texture refills. Accept the token and its first read together.
    wire dst_read = allocate && users[arriving.slot] == 0 &&
                    !dst_pending && !outstanding && read_slot;
    wire pipe_ready = space && (!allocate || dst_read);
    wire enqueue = pipe_valid && pipe_ready;
    // A valid head is never the write slot. Read the packed word
    // asynchronously so no old data is required on an empty push.
    assign front_pixel = pending_pixels[reader];
    assign fast_valid = writer != reader;
    assign fast_busy = pipe_busy || fast_valid;
    assign {delayed,fast_rgb,fast_texel,coverage,opacity} =
        {front_pixel.pixel,front_pixel.rgb,front_pixel.key,front_pixel.fog,front_pixel.alpha};
    wire use_background = fast_valid && front_pixel.blend;
    wire need_dst = use_background && dst_pending && response_slot == front_pixel.slot;
    wire [255:0] dst_line = dst_data[front_pixel.slot];
    wire fast_read = !dst_read && !dst_pending && fast_request && !held && !wr_valid && texture_ready;
    wire z_read = lookup_valid && room && !local_z && in_flight < 4 &&
                  !dst_read && !fast_request && !texture_read && read_slot;
    // A returning DDR beat owns the single write port. Hold a local
    // hit for another cycle if necessary. Misses only reserve a slot.
    wire z_local = lookup_valid && room && local_z && !returned;
    wire reserve = z_read || z_local;
    wire combine_pixel = tex.enable || tex.blend;
    wire sample_needed = state == SCAN && combine_pixel && !z_miss && z_pass;
    // A queued second (Z) beat only blocks another flush. Let the next
    // pixel accumulate while the older depth payload moves to the writer.
    fes_sst1_pkg::pixel_t out_pixel;
    wire flushing = retire && out_pixel.flush;
    wire advance = !(z_pending && flushing) && (!wr_valid || !held);
    wire dequeue = fast_valid && !need_dst && advance;
    always_ff @(posedge clk) begin
        if (sampler_reset || start) begin
            writer <= 0;
            reader <= 0;
            dst_pending <= 0;
            resident <= 0;
            users[0] <= 0;
            users[1] <= 0;
        end else begin
            if (enqueue) begin
                pending_pixels[writer] <= arriving;
                writer <= writer + 1'b1;
            end
            if (dequeue) reader <= reader + 1'b1;
            for (int i=0; i<2; i++) begin
                case ({enqueue && arriving.blend && arriving.slot == i[0],
                       dequeue && front_pixel.blend && front_pixel.slot == i[0]})
                    2'b10: users[i] <= users[i] + 1'b1;
                    2'b01: users[i] <= users[i] - 1'b1;
                    default: ;
                endcase
            end
            if (dst_read) begin
                dst_pending <= 1;
                resident[arriving.slot] <= 1;
                response_slot <= arriving.slot;
                destination[arriving.slot] <= arriving.pixel.beat;
            end else if (dst_pending && mem_rvalid && !mem_rdepth) begin
                dst_data[response_slot] <= mem_rdata;
                dst_pending <= 0;
            end
        end
    end
    // synthesis translate_off
    always_ff @(posedge clk) if (!sampler_reset && !start) begin
        if (use_background) assert (users[front_pixel.slot] != 0 &&
                                    destination[front_pixel.slot] == delayed.beat);
        if (dst_pending) assert (!outstanding && fast_valid);
        assert (users[0] + users[1] <= {1'b0,writer - reader});
    end
    // synthesis translate_on
    // The texture shape is fixed throughout a draw. Decode it during
    // setup so upload address selection cannot drive every plane enable.
    logic fast_mode;
    always_ff @(posedge clk) if (state == MULTIPLY)
        fast_mode <= (tex.enable && paired_texel && tex.projected && !tex.solid_rgb &&
                !tex.shade_alpha && !tex.flat_alpha && !tex.inverse_alpha &&
                (!tex.blend || tex.factors == 8'h51) &&
                {1'b0,tex.max_level}+{3'd0,tex.aspect} < 8) ||
                (tex.enable && tex.paletted && tex.projected &&
                tex.clamp_s && tex.clamp_t && !tex.blend && tex.level == 0 &&
                tex.max_level == 0 && tex.aspect == 0 && tex.base[4:0] == 0);
    wire fast = fast_mode && (!sample_needed || projectable);
    wire pixel_ready = !z_miss && fast_ready &&
                       (fast || (!fast_busy && (!sample_needed || sampled)));
    // Passive taps. The feeder registers these before classifying stalls.
    assign raster_events = {state == CLEAR, state == DRAIN, state == SCAN,
                            advance, z_miss, fast_ready, pixel_ready};
    wire scan = state == SCAN && advance && pixel_ready;
    wire plane_step = state == SCAN && !(plane_z && flushing) && (!plane_valid || !plane_held) && pixel_ready;
    // synthesis translate_off
    always_ff @(posedge clk) if (!reset) begin
        assert ({plane_z,plane_valid,plane_held} == {z_pending,wr_valid,held});
        assert (plane_step == scan);
        if (z_pending) assert (wr_valid && state != CLEAR);
    end
    // synthesis translate_on
    assign mem_valid = held || wr_valid || mem_read;
    assign mem_read = dst_read || z_read || texture_read || fast_read;
    assign mem_addr = dst_read ? {2'b0,arriving.pixel.beat} : fast_read ? {1'b1,fast_address} : z_read ? {2'b0,probe_addr} : texture_read ? rd_addr : {2'b0,held ? held_addr : wr_addr};
    assign mem_be = mem_read ? '1 : held ? held_be : wr_be;
    assign mem_data = held ? held_data : wr_data;
    wire [9:0] step = state == CLEAR ? 10'd16 : 10'd1;
    wire last_x = x + step >= end_x;
    wire last_y = y + 1'b1 >= end_y;
    wire load_span = prepared && advance && pixel_ready &&
                     (state == WAIT_SPAN || (state == SCAN && last_x && !last_y));
    // A row covers 40 depth beats. The oldest unretired beat and
    // the next probe may be at opposite X extremes. Across 11 rows
    // they are at most 11*40+39 beats apart in either Y direction.
    // Wait before the next row can wrap a live 512-line cache index.
    (* ramstyle = "MLAB, no_rw_check" *) logic [9:0] last_safe [32];
    logic [9:0] walk_limit;
    wire row_safe = put == get || walk_y <= last_safe[get];
    wire dispatch = span_valid && !walking && tail + 4'd1 != head && row_safe;
    always_ff @(posedge clk) begin
        if (dispatch) walk_limit <= walk_y + 10'd11;
        if (reserve) last_safe[put] <= walk_limit;
    end
    wire prepare = head != tail && !prepared;
    assign {span_x,span_end} = limits[head];
    always_ff @(posedge clk) begin
        if (reset || start) begin
            head <= 0;
            tail <= 0;
            span_y <= y0;
        end else begin
            if (dispatch) begin
                limits[tail] <= {walk_x,walk_end};
                tail <= tail + 1'b1;
            end
            if (prepare) begin
                head <= head + 1'b1;
                span_y <= span_y + 1'b1;
            end
        end
    end
    fes_sst1_spans spans (
        .clk, .reset, .start(state == MULTIPLY), .negative, .take(dispatch),
        .x0, .x1, .y0, .y1, .vx, .vy, .valid(span_valid),
        .left(walk_x), .right(walk_end), .row(walk_y)
    );
    wire [9:0] physical_y = bottom_origin ? 10'd479 - span_y : span_y;
    always_ff @(posedge clk) begin
        if (reset || start) prepared <= 0;
        else if (prepare) begin
            prepared <= 1;
            ready_x <= span_x;
            ready_end <= span_end;
            ready_y <= span_y;
            ready_line <= colour_base + {6'b0,physical_y} * 16'd40;
        end else if (load_span) prepared <= 0;
    end
    wire signed [16:0] cx = subpixel ? $signed({3'b0,span_x,4'd8}) - $signed(vx[0]) :
        $signed({3'b0,span_x,4'd0}) - $signed({vx[0][15:4],4'b0});
    wire signed [16:0] cy = subpixel ? $signed({3'b0,span_y,4'd8}) - $signed(vy[0]) :
        $signed({3'b0,span_y,4'd0}) - $signed({vy[0][15:4],4'b0});

    fes_sst1_plane #(.BITS(32)) z_iterator (
        .clk, .multiply(prepare), .load(load_span),
        .advance(plane_step), .x_offset(cx), .y_offset(cy),
        .base(z_plane[0]), .dx(z_plane[1]), .dy(z_plane[2]), .value(z_value)
    );
    wire leave_z = scan && token.flush && z_test;
    wire [4:0] deposit = returned ? pending_slot[return_slot] : put;
    always_ff @(posedge clk) begin
        // Both lookup memories are synchronous. Repeat their read
        // while blocked and discard the duplicate on cursor advance.
        lookup_valid <= !reset && walking && !reserve;
        if (reset || start) walk_left <= 0;
        else if (dispatch && z_test && walk_x < walk_end) begin
            probe_addr <= z_base + {6'b0,walk_row} * 16'd40 + {10'd0,walk_x[9:4]};
            walk_left <= end_beat - walk_x[9:4];
        end else if (reserve) begin
            probe_addr <= probe_addr + 1'b1;
            walk_left <= walk_left - 1'b1;
        end

        // Four in-order AXI reads can be in flight. Local hits between
        // them write their own slots without waiting for either reply.
        if (reset || start) begin
            put <= 0;
            cursor <= 0;
            filled <= 0;
            in_flight <= 0;
            issue_slot <= 0;
            return_slot <= 0;
        end else begin
            if (reserve) put <= put + 1'b1;
            if (z_read) begin
                pending_slot[issue_slot] <= put;
                issue_slot <= issue_slot + 1'b1;
            end
            if (returned) return_slot <= return_slot + 1'b1;
            if (z_read != returned)
                in_flight <= z_read ? in_flight + 1'b1 : in_flight - 1'b1;
            if (leave_z) begin
                filled[cursor] <= 0;
                cursor <= cursor + 1'b1;
            end
            if (returned || z_local) filled[deposit] <= 1;
        end
        if (returned || z_local)
            originals[deposit] <= {returned,returned ? mem_rdata :
                                  fresh ? {16{clear_depth}} : line_data};
    end

    fes_sst1_plane #(.BITS(38)) w_iterator (
        .clk, .multiply(prepare), .load(load_span),
        .advance(plane_step), .x_offset(cx), .y_offset(cy),
        .base(w_plane[0]), .dx(w_plane[1]), .dy(w_plane[2]), .value(w_value)
    );
    wire signed [41:0] a;
    fes_sst1_plane #(.BITS(24)) alpha_iterator (
        .clk, .multiply(prepare), .load(load_span),
        .advance(plane_step), .x_offset(cx), .y_offset(cy),
        .base(alpha_plane[0]), .dx(alpha_plane[1]), .dy(alpha_plane[2]), .value(a)
    );
    wire [7:0] alpha = a < 0 ? 8'd0 : a >= (255 << 16) ? 8'd255 : a[23:16];
    logic [2:0][7:0] shade;
    wire [23:0] iter_rgb = {shade[0],shade[1],shade[2]};
    // An untextured blend may start as the previous lane retires
    // into the same beat. A flush still fences the next read.
    wire sampler_slot = !retire || (!tex.enable && !out_pixel.flush);
    wire serial = sample_needed && !fast && !fast_busy && sampler_slot && !wr_valid && !held;
    fes_sst1_texture sampler (
        .clk, .reset(sampler_reset), .start, .invalidate, .multiply(prepare), .load(load_span),
        .advance(plane_step), .x_offset(cx), .y_offset(cy),
        .tex, .colour(flat_rgb), .iter_rgb(constant_rgb ? flat_rgb : iter_rgb),
        .iter_alpha(alpha_from_color0 && !tex.alpha_fog ? alpha0 : alpha), .sample(serial),
        .projectable, .fast_level, .negative(negative_st), .denom, .s_fixed, .t_fixed,
        .dest(beat), .lane(x[3:0]), .y(y[1:0]), .done(sampled), .transparent, .keyed,
        .rgb(texture_rgb), .rd_valid(texture_read), .rd_addr, .rd_ready(rd_addr[22] ? texture_ready : read_ready),
        .rd_rvalid(tmu_rvalid || (mem_rvalid && !mem_rdepth)), .rd_data(tmu_rvalid ? tmu_rdata : mem_rdata)
    );
    for (genvar n = 0; n < 3; n++) begin : g_planes
        wire signed [41:0] c;
        fes_sst1_plane #(.BITS(24)) channel (
            .clk, .multiply(prepare), .load(load_span),
            .advance(plane_step), .x_offset(cx), .y_offset(cy),
            .base(colour[n]), .dx(dc_dx[n]), .dy(dc_dy[n]), .value(c)
        );
        assign shade[n] = c < 0 ? 8'd0 : c >= (255 << 16) ? 8'd255 : c[23:16];
    end

    assign token = '{emit_pixel: z_pass, flush: &x[3:0] || last_x,
                     beat: beat, depth: incoming, lane: x[3:0], row: y[1:0]};
    fes_sst1_p8 pipeline (
        .clk, .reset(sampler_reset), .invalidate, .advance(pipe_ready), .push(scan && fast), .sample(sample_needed),
        .argb1555(tex.argb1555), .ap88(tex.ap88), .s_wider(tex.s_wider),
        .clamp_s(tex.clamp_s), .clamp_t(tex.clamp_t), .aspect(tex.aspect),
        .min_level(tex.level), .mip_base(tex.base), .coverage(arriving.fog), .opacity(arriving.alpha), .outstanding, .fog(alpha), .level(fast_level), .negative(negative_st),
        .divisor(denom), .s(s_fixed), .t(t_fixed), .base(tex.base[21:5]), .bilinear(tex.bilinear),
        .shade(!tex.modulate ? 24'hffffff : tex.shade_rgb ? iter_rgb : flat_rgb),
        .palette_rgb(tex.palette_rgb), .palette_write(tex.palette_write), .palette_index(tex.palette_index),
        .pixel(token), .busy(pipe_busy), .ready(fast_ready), .valid(pipe_valid),
        .request(fast_request), .address(fast_address), .accepted(fast_read),
        .response(tmu_rvalid || (mem_rvalid && !mem_rdepth)), .data(tmu_rvalid ? tmu_rdata : mem_rdata), .result(arriving.pixel),
        .texel(pipe_texel), .rgb(arriving.rgb)
    );
    // Register the selected pixel before expanding the lane into two
    // 256-bit beats. Hold a flush until the writer can take both beats.
    // The serial sampler waits for this slot to drain before reading
    // destination colour, just as it waits for outstanding writes.
    wire [15:0] background = dst_line[16*delayed.lane +: 16];
    wire [2:0] dither_bits = tex.subtract_dither ?
        ~fes_sst1_pkg::threshold(delayed.lane[1:0],delayed.row) : 0;
    wire [2:0][7:0] dst_rgb = {background[15:11],dither_bits,
        background[10:5],dither_bits[2:1],background[4:0],dither_bits};
    logic [23:0] finished_rgb;
    for (genvar n=0;n<3;n++) begin : g_finish
        wire [7:0] fg = fast_rgb[n*8 +: 8];
        wire [7:0] ambient = tex.fog_rgb[n*8 +: 8];
        wire [7:0] fog_mix = 8'((fg * (16'd255 - {8'd0,coverage}) + ambient * (16'd1 + {8'd0,coverage})) >> 8);
        wire [7:0] source = tex.alpha_fog ? fog_mix : fg;
        wire [7:0] front = 8'((source * (16'd1 + {8'd0,opacity})) >> 8);
        wire [7:0] behind = 8'((dst_rgb[n] * (16'd256 - {8'd0,opacity})) >> 8);
        wire [8:0] sum = {1'b0,front} + {1'b0,behind};
        assign finished_rgb[n*8 +: 8] = use_background ? (sum[8] ? 8'hff : sum[7:0]) : source;
    end
    logic [23:0] shaded;
    always_ff @(posedge clk) begin
        if (reset) retire <= 0;
        else if (advance) begin
            retire <= (fast_valid && !need_dst) || (scan && !fast);
            out_pixel <= fast_valid ? delayed : token;
            reject <= fast_valid ? tex.chroma && fast_texel == tex.key : keyed;
            skip_colour <= fast_valid ? paired_texel && tex.blend && opacity == 0 :
                           combine_pixel && transparent;
            shaded <= fast_valid ? finished_rgb : combine_pixel ? texture_rgb :
                      constant_rgb ? flat_rgb : iter_rgb;
        end
    end
    wire [15:0] out_z = out_pixel.beat - colour_base + z_base;

    // Ordered 4x4 RGB565 quantisation. Keep black and white exact.
    function automatic logic [15:0] rgb565(input logic [23:0] c, input logic enable,
                                            input logic [1:0] px, py);
        return enable ? fes_sst1_pkg::quantize(c,px,py) : {c[23:19],c[15:10],c[7:3]};
    endfunction

    // One candidate pixel per cycle. Flush at a beat boundary or a short
    // final group. A colour/depth clear covers a whole beat in one cycle.
    logic [255:0] pixels, with_pixel;
    logic [31:0] enables, with_enable, clear_enable;
    logic [31:0] z_enables, with_z_enable, z_write_be;
    wire colour_beat = rgb && |with_enable;
    wire depth_beat = aux && |with_z_enable;
    wire post_beat = state == CLEAR || colour_beat || depth_beat;
    wire post_both = state != CLEAR && colour_beat && depth_beat;

    // Keep the original through any stalls in the projected sampler.
    // A DDR read can allocate on the same port as a masked write, even
    // when no lane passed the test or depth writes were disabled.
    wire finish_line = advance && retire && out_pixel.flush && z_test;
    always_ff @(posedge clk) begin
        if (reset || start) get <= 0;
        else if (finish_line) get <= get + 1'b1;
        install <= !reset && tracked && finish_line && (depth_beat || saved[256]);
        original <= saved[255:0];
        updated <= with_z;
        install_addr <= out_z;
        for (int i=0; i<16; i++) modified[i] <= aux && with_z_enable[2*i];
    end
    // synthesis translate_off
    logic [9:0] queued_y [16];
    logic [15:0] reserved_addr [32];
    always_ff @(posedge clk) if (!reset) begin
        if (dispatch) begin
            assert (!walking && tail + 4'd1 != head && walk_y < y1);
            queued_y[tail] <= walk_y;
        end
        if (prepare) assert (head != tail && queued_y[head] == span_y);
        if (state == DRAIN) assert (!span_valid && head == tail && !prepared);
        if (reserve) begin
            assert (walking && room && probe_addr >= z_base && probe_addr < z_base + SURFACE);
            for (int j=0; j<32; j++)
                if ((5'(j)-get)<(put-get))
                    assert (reserved_addr[j][Z_BITS-1:0] != probe_addr[Z_BITS-1:0]);
            reserved_addr[put] <= probe_addr;
        end
        if (returned || z_local) assert (!filled[deposit]);
        if (returned) assert (in_flight != 0);
        assert (in_flight <= 4);
        if (serial && retire)
            assert (!tex.enable && tex.blend && !out_pixel.flush && out_pixel.beat == beat && advance);
        if (scan && z_test)
            assert (cursor != put && reserved_addr[cursor] == beat - colour_base + z_base);
        if (finish_line) assert (get != cursor && reserved_addr[get] == out_z);
        if (state == DRAIN)
            assert (!walking && !lookup_valid && in_flight == 0 && put == cursor && filled == 0);
        if (state == IDLE) assert (put == get);
        if (parameters_free) assert (!scan && !plane_step && !load_span && !sample_needed);
        if (install) assert (install_addr >= z_base && install_addr < z_base + SURFACE);
    end
    // synthesis translate_on
    logic [63:0] pattern;
    always_comb begin
        with_pixel = pixels;
        with_enable = enables;
        with_z = z_pixels;
        with_z_enable = z_enables;
        if (out_pixel.emit_pixel && !reject) begin
            with_z[16*out_pixel.lane +: 16] = out_pixel.depth;
            with_z_enable[2*out_pixel.lane +: 2] = 2'b11;
            if (!skip_colour) begin
                with_pixel[16*out_pixel.lane +: 16] = rgb565(shaded,dither,out_pixel.lane[1:0],out_pixel.row);
                with_enable[2*out_pixel.lane +: 2] = 2'b11;
            end
        end
        for (int i = 0; i < 4; i++)
            pattern[16*i +: 16] = clear_z ? depth : rgb565(flat_rgb,dither,i[1:0],y[1:0]);
        for (int i = 0; i < 16; i++)
            clear_enable[2*i +: 2] = {2{(x+i[9:0]) >= left && (x+i[9:0]) < end_x}};
    end

    always_ff @(posedge clk) begin
        if (reset) begin
            state <= IDLE;
            wr_valid <= 0;
            plane_valid <= 0;
            z_pending <= 0;
            plane_z <= 0;
        end else begin
            if (z_pending && !held) begin
                wr_be <= z_write_be;
                wr_addr <= z_write_addr;
                wr_data <= z_write_data;
                z_pending <= 0;
                plane_z <= 0;
            end else if (advance) begin
                wr_valid <= 0;
                plane_valid <= 0;
            end
        end
        if (!reset && advance) begin
            // Issuing a scan step and retiring its colour/depth strobes
            // are independent. Drain the final token before going idle.
            if (retire || state == CLEAR) begin
                if (state == CLEAR || out_pixel.flush) begin
                    wr_valid <= post_beat;
                    plane_valid <= post_beat;
                    z_pending <= post_both;
                    plane_z <= post_both;
                    z_write_be <= with_z_enable;
                    z_write_addr <= out_z;
                    z_write_data <= with_z;
                    wr_addr <= state == CLEAR ? beat : colour_beat ? out_pixel.beat : out_z;
                    wr_data <= state == CLEAR ? {4{pattern}} : colour_beat ? with_pixel : with_z;
                    wr_be <= state == CLEAR ? clear_enable : colour_beat ? with_enable : with_z_enable;
                    z_enables <= '0;
                    pixels <= '0;
                    enables <= '0;
                end else begin
                    pixels <= with_pixel;
                    z_pixels <= with_z;
                    z_enables <= with_z_enable;
                    enables <= with_enable;
                end
            end
            if (load_span) begin
                x <= ready_x;
                end_x <= ready_end;
                y <= ready_y;
                line <= ready_line;
                if (ready_x < ready_end) state <= SCAN;
                else state <= ready_y + 1'b1 >= end_y ? DRAIN : WAIT_SPAN;
            end else if (pixel_ready) case (state)
                IDLE: if (start && x0 < x1 && y0 < y1 && (rgb || aux)) begin
                    state <= fill ? CLEAR : MULTIPLY;
                    clear_z <= !rgb;
                    line <= first_line + (fill && !rgb ? z_base : colour_base);
                    x <= fill ? {x0[9:4],4'b0} : x0;
                    first_x <= fill ? {x0[9:4],4'b0} : x0;
                    end_x <= x1;
                    y <= y0;
                    end_y <= y1;
                    pixels <= '0;
                    enables <= '0;
                    z_enables <= '0;
                end
                MULTIPLY: state <= WAIT_SPAN;
                WAIT_SPAN: state <= WAIT_SPAN;
                SCAN: begin
                    if (last_x) state <= last_y ? DRAIN : WAIT_SPAN;
                    else x <= x + 1'b1;
                end
                CLEAR: begin
                    if (last_x) begin
                        x <= first_x;
                        y <= y + 1'b1;
                        line <= bottom_origin ? line - 16'd40 : line + 16'd40;
                        if (last_y) begin
                            if (!clear_z && aux) begin
                                clear_z <= 1;
                                y <= y0;
                                line <= first_line + z_base;
                            end else state <= DRAIN;
                        end
                    end else x <= x + step;
                end
                DRAIN: if (!fast_busy && !retire && !mem_valid && idle) state <= IDLE;
                default: state <= IDLE;
            endcase
        end
    end
endmodule

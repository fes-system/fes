// Native parameter stream and object pointer blocks in the PVR 32-bit aperture.
// Only the current strip lives in the decoder. OPB links and end markers in
// VRAM are authoritative, including when another bus master updates them.
module fes_holly_bin (
    input logic clk, reset, init, continuation,
    input logic [7:0] opb_external_write_pages,
    input logic [22:0] ol_base, ol_limit, isp_base, isp_limit, opb_init,
    input logic [5:0] clip_x, clip_y,
    input logic [20:0] alloc,
    input logic strip_valid, textured, shadow,
    input logic [2:0] list,
    input logic [3:0] strip_size,
    input logic [31:0] isp, tsp, tcw, vertex_word,
    input logic [15:0] vx, vy,
    input logic finite_vertex,
    input logic [1:0] user_clip_mode,
    input logic [5:0] user_xmin, user_xmax,
    input logic [3:0] user_ymin, user_ymax,
    output logic [2:0] read_vertex, read_field,
    input logic write_fence, early_release,
    output logic strip_ready, idle, fault, progress,
    output logic [23:0] itp, next_opb,
    output logic valid, write,
    output logic [22:0] address,
    output logic [31:0] wdata,
    input logic ready,
    input logic [31:0] rdata,
    output logic modifier_record_valid,
    output logic [22:0] modifier_record_address,
`ifdef FES_DC_LEAN_TELEMETRY
    output logic [2:0] profile_bin,
`endif
    output logic parameter_write_port, parameter_tail, opb_append
);
    typedef enum logic [4:0] {IDLE, INIT_LIST, INIT_TILE, HEADER, VERTICES,
        SET_BOUNDS, MASK, WALK, LINK, APPEND, TERMINATE, ADVANCE, FINISH, FAILED, LOOKUP, END_LIMIT, LINK_LIMIT} state_t;
    state_t state;
    logic [23:0] heads [5], base_cursor, strip_start, slot;
    logic [5:0] tx, ty, xmax, ymax;
    logic [5:0] strip_xmin, strip_xmax, strip_ymin, strip_ymax;
    logic finite_strip;
    logic [2:0] init_list, tri_index;
    logic [1:0] header_word, size_code;
    logic [2:0] writing_vertex;
    logic [5:0] mask_bits;
    logic [4:0] slot_index;
    logic [20:0] sizes;
    logic [1:0] block_code;
    wire [7:0] block_bytes = 8'd16 << block_code;
    logic [23:0] cursor, pointer_sum, new_block, new_cursor;
    logic intersects;
    logic [23:0] limit_isp, limit_ol, origin, first_isp;
    // Holly §3.7.3.4.3 reserves the aligned OL limit for a shared
    // terminator. Only use it above the ascending initial blocks and
    // outside the ISP allocation.
    wire limit_reserved = !sizes[20] && limit_ol[4:0] == 0 &&
                          limit_ol >= base_cursor &&
                          (limit_ol < first_isp || limit_ol > limit_isp);
    // A descending pool can already be exhausted at LIST_INIT. If its
    // limit aliases an initial block, writing a shared marker there
    // would overwrite another tile. Keep this tile's existing end word.
    wire limit_in_heads = sizes[20] && limit_ol >= heads[0] && limit_ol < base_cursor;
    assign size_code = 2'(sizes >> (4 * (state == INIT_LIST ? init_list : list)));
    // A list's allocation size is fixed throughout a tile initialization or
    // strip walk. Capture it before either starts driving the scene port.
    always_ff @(posedge clk)
        if (state == INIT_LIST || (state == IDLE && strip_valid))
            block_code <= size_code;
    // The largest index is 63*64+63. Every block size is a power of two.
    wire [11:0] tile_index = 12'(ty) * (12'(xmax)+12'd1) + 12'(tx);
    wire [18:4] tile_offset = 15'(tile_index) << block_code;
    // ADDRESS already selects the pointer in use. One adder advances it,
    // or forms the first slot of a tile when a walk starts.
    wire local_append;
    wire start_walk = state == MASK || (state == WALK && resumed && !local_append);
    wire [18:2] pointer_step = start_walk ? {tile_offset,2'd0} :
                               state == INIT_TILE ? 17'(block_bytes[7:2]) : 17'd1;
    assign pointer_sum = (start_walk ? heads[list] : cursor) + 24'({pointer_step,2'd0});
    // Block sizes are multiples of 16. One adder moves the allocator up or
    // down: a descending step adds the complement and one.
    assign new_cursor[23:4] = next_opb[23:4] + ({20{sizes[20]}} ^ 20'(block_bytes[7:4])) + 20'(sizes[20]);
    assign new_cursor[3:0] = next_opb[3:0];
    assign new_block = sizes[20] ? new_cursor : next_opb;
    // Each tile owns its initial block. Additional blocks cannot alias any
    // initial block while the allocator grows monotonically away from them.
    // Track only chains formed here after a fresh init in one 1 MiB page.
    // A competing write to that page, an ISP overlap or an unsafe allocation
    // disables all shortcuts until the next init. The full VRAM walk remains
    // authoritative for continued or externally edited lists.
    logic trusted, resumed;
    logic [2:0] opb_page;
    wire foreign_write = opb_external_write_pages[opb_page];
    wire safe_to_resume = trusted && !foreign_write;
    wire parameter_write = state == HEADER || state == VERTICES;
    assign parameter_write_port = parameter_write;
    // FINISH retires the real ISP record and any actual OPB operations.
    // Even a strip with no binned tile reaches FINISH.
    // Early release is exclusive to polygon lists 0, 2 and 4. A list 1
    // record always waits for the physical write fence, independently of
    // the TA's decision to reuse polygon scratch.
    wire hold_strip = write_fence && !early_release;
    assign modifier_record_valid = !reset && !init && !continuation &&
                                   state == FINISH && !write_fence && list == 3'd1 && strip_size == 4'd3;
    assign modifier_record_address = strip_start[22:0];
    wire same_page = address[22:20] == opb_page;
    // Trusted allocations are word aligned, and only they use this test.
    wire overlapping_block = (sizes[20] ? heads[0][23:2] : next_opb[23:2]) <
                             (sizes[20] ? next_opb[23:2] : base_cursor[23:2]);
    always_ff @(posedge clk) begin
        if (reset || continuation)
            trusted <= 0;
        else if (init) begin
            opb_page <= ol_base[22:20];
            trusted <= !opb_external_write_pages[ol_base[22:20]] &&
                       ol_base[1:0] == 0 && opb_init[1:0] == 0;
        end else if (foreign_write || state == END_LIMIT ||
                     (valid && write && (parameter_write ? same_page : !same_page)) ||
                     (state == LINK && (overlapping_block || new_block[23:20] != {1'b0,opb_page})))
            trusted <= 0;
    end

    // Two thousand entries distinguish all 20x15 display tiles and separate
    // opaque, translucent and punch-through lists. Tags cover larger clips
    // and modifier lists. Sweep RAM validity in parallel with initialization.
    logic [11:0] clear_index;
    wire [10:0] tail_index = {list[2:1],ty[3:0],tx[4:0]};
    // Probe on the edge that enters MASK. The current marker's address
    // stays separate until the memory port acknowledges the write.
    // Initialization covers the full width with the same tile counters.
    wire init_tiles = state == INIT_TILE;
    wire last_column = (tx == strip_xmax && !init_tiles) || tx == xmax;
    wire last_row = ty == strip_ymax || ty == ymax;
    wire [5:0] following_x = last_column ? strip_xmin & ~{6{init_tiles}} : tx + 1'b1;
    wire [5:0] following_y = ty + 6'(last_column);
    wire [8:0] probe_tile = state == SET_BOUNDS ? {strip_ymin[3:0],strip_xmin[4:0]} :
                            state == ADVANCE || state == TERMINATE ?
                            {following_y[3:0],following_x[4:0]} : {ty[3:0],tx[4:0]};
    wire [10:0] probe_index = {list[2:1],probe_tile};
    logic probe_live;
    wire [3:0] tail_tag = {list[0],ty[5:4],tx[5]};
    typedef struct packed {
        logic live;
        logic [3:0] tag;
        logic [19:2] word_offset;
        logic [4:0] index_in_block;
    } tail_t;
    wire clearing_tails = !clear_index[11];
    // After INIT every enabled head owns an acknowledged end marker.
    // Once clearing finishes a vacant entry proves that no append used
    // this index, unless a retirement was missed during the sweep. A
    // different live tag is a collision and still requires an actual walk.
    logic missed_tail;
    always_ff @(posedge clk) begin
        if (reset || init || continuation) missed_tail <= 0;
        else if (clearing_tails && state == TERMINATE && ready) missed_tail <= 1;
    end
    // A live entry certifies an acknowledged end marker, not just an address.
    // The other fields are only used with it, so a clear can leave them.
    wire write_tail = clearing_tails || (state == TERMINATE && ready && safe_to_resume && same_page);
    wire [10:0] tail_write_address = clearing_tails ? clear_index[10:0] : tail_index;
    wire [$bits(tail_t)-1:0] tail_write_data =
        {!clearing_tails, tail_tag, slot[19:2], slot_index};

    always_ff @(posedge clk) begin
        if (reset || init || continuation) clear_index <= 0;
        else if (clearing_tails) clear_index <= clear_index + 1'b1;
    end

    // Keep the storage and its read register as plain words for Quartus RAM
    // inference. Never consume a probe made while clearing the table.
    // The following tile has a different low X or Y tag, even on wrap.
    (* ramstyle = "M20K, no_rw_check" *) logic [$bits(tail_t)-1:0] tails [0:2047];
    logic [$bits(tail_t)-1:0] tail_read_data;
    always_ff @(posedge clk) begin
        if (write_tail)
            tails[tail_write_address] <= tail_write_data;
        tail_read_data <= tails[probe_index];
        probe_live <= !clearing_tails;
    end
    wire tail_t cached = tail_t'(tail_read_data);
    wire initialized_head = !cached.live && !missed_tail;
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset || init || continuation)
        state == MASK && probe_live |->
            tail_index == $past(probe_index) &&
            (!$past(write_tail) || tail_index != $past(tail_write_address)));
`endif
    // Each signed vertex defines two rejection thresholds per axis.
    // Tile t covers sample centers [512*t+8,512*t+504]. A vertex lies
    // above this interval for t<lo and below it for t>=hi. Negative
    // positions lie below every tile. Each threshold is a tile plus one
    // round-up bit. Leave that sum to the comparison: {tile,round} sorts
    // in threshold order, and tile 63 can still round up to 64.
    typedef struct packed { logic [6:0] lo, hi; } axis_t;
    typedef struct packed { axis_t x, y; logic all_finite; } box_t;
    function automatic axis_t axis_bounds(input logic [15:0] v);
        return v[15] ? '0 : {v[14:9], (&v[8:3]) && (|v[2:0]), v[14:9], |v[8:3]};
    endfunction
    function automatic axis_t union_axis(input axis_t a, b);
        return {a.lo < b.lo ? a.lo : b.lo, a.hi > b.hi ? a.hi : b.hi};
    endfunction
    function automatic logic inside_box(input box_t b, input logic [5:0] x,y);
        return b.all_finite && {x,1'b1} > b.x.lo && {x,1'b0} < b.x.hi &&
                               {y,1'b1} > b.y.lo && {y,1'b0} < b.y.hi;
    endfunction
    box_t tested;
    wire inside_clip = tx >= user_xmin && tx <= user_xmax &&
                       ty >= {2'b0,user_ymin} && ty <= {2'b0,user_ymax};
    wire include_tile = !user_clip_mode[1] || inside_clip != user_clip_mode[0];
    assign intersects = inside_box(tested,tx,ty) && include_tile;
    assign idle = state == IDLE && !hold_strip;
`ifdef FES_DC_LEAN_TELEMETRY
    // Count the scene handshake the state machine uses. A forwarded marker
    // in WALK has valid low and belongs to local binner work.
    always_comb begin
        if (idle) profile_bin = 3'd6;
        else if (!valid) profile_bin = 3'd5;
        else if (state == HEADER || state == VERTICES)
            profile_bin = ready ? 3'd0 : 3'd1;
        else if (!ready) profile_bin = 3'd4;
        else profile_bin = write ? 3'd3 : 3'd2;
    end
`endif
    // Releasing polygon scratch does not retire the public strip count.
    assign strip_ready = state == FINISH && !hold_strip;
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset)
        early_release |-> list inside {3'd0,3'd2,3'd4});
    assert property (@(posedge clk) disable iff (reset)
        modifier_record_valid == (!init && !continuation && strip_ready && list == 3'd1 && strip_size == 4'd3));
`endif
    assign fault = state == FAILED;
    // Limits have no bit 23, so a pointer past the aperture fails too.
    // Compare each registered pointer in parallel with the port select.
    wire within_ol = base_cursor <= limit_ol;
    wire within_isp = itp <= limit_isp;
    // A block needs its whole size between the allocator and the limit.
    // Compare the distance less one byte with the block size less one.
    // Accepted links keep the allocator at or below 2^23, so bit 23 of
    // the difference is its sign.
    wire [23:0] room = (sizes[20] ? next_opb : limit_ol) + ~(sizes[20] ? limit_ol : next_opb) +
                       24'(!sizes[20]);
    wire room_for_block = !room[23] && (|room[22:7] || room[6:0] >= 7'(block_bytes-8'd1));
    // ISP bit 24 adds a packed offset color after the base color.
    wire modifier = list inside {3'd1, 3'd3};
    wire [2:0] vertex_skip = modifier ? 3'd0 : textured ? (isp[24] ? 3'd4 : 3'd3) : 3'd1;
    wire last_vertex_word = read_field == vertex_skip + 3'd2;
    // Form the next triangle while its ISP packet drains. The MASK
    // loop reads one bound per cycle, starting with row 0 at SET_BOUNDS.
    (* ramstyle = "M20K" *) logic [$bits(box_t)-1:0] boxes [8];
    // A vertex has at least three words, and its position is held with
    // them. Compare Y on its first word and X on its last with one set of
    // comparators. Element 0 is the axis in
    // use, and both elements change places on each of those two words.
    wire save_bounds = state == VERTICES && valid && ready && last_vertex_word;
    wire turn_axes = state == VERTICES && valid && ready && (last_vertex_word || read_field == 0);
    axis_t previous [2], pair_axis [2], box_y;
    logic previous_finite, pair_finite;
    wire [15:0] position = last_vertex_word ? vx : vy;
    wire axis_t current_axis = axis_bounds(position);
    wire axis_t box_axis = union_axis(pair_axis[0],current_axis);
    always_ff @(posedge clk) begin
        if (turn_axes) begin
            previous[0] <= previous[1];
            previous[1] <= current_axis;
            pair_axis[0] <= pair_axis[1];
            pair_axis[1] <= union_axis(previous[0],current_axis);
            box_y <= box_axis;
        end
        if (save_bounds) begin
            previous_finite <= finite_vertex;
            pair_finite <= previous_finite && finite_vertex;
            if (writing_vertex >= 2)
                boxes[writing_vertex-3'd2] <= {box_axis,box_y,pair_finite && finite_vertex};
        end
        tested <= boxes[state == MASK ? tri_index+3'd1 : 3'd0];
    end
`ifdef VERILATOR
    logic [15:0] check_x[8],check_y[8];
    logic check_ok[8];
    logic [2:0] below_x, above_x, below_y, above_y, finite_triangle;
    always_ff @(posedge clk) if (save_bounds)
        {check_x[writing_vertex],check_y[writing_vertex],check_ok[writing_vertex]} <= {vx,vy,finite_vertex};
    for (genvar i=0; i<3; i++) begin : bounds
        logic signed [15:0] x, y;
        assign x = check_x[tri_index+3'(i)];
        assign y = check_y[tri_index+3'(i)];
        assign below_x[i] = x < $signed({1'b0, tx, 9'd8});
        assign above_x[i] = x > $signed({1'b0, tx, 9'd504});
        assign below_y[i] = y < $signed({1'b0, ty, 9'd8});
        assign above_y[i] = y > $signed({1'b0, ty, 9'd504});
        assign finite_triangle[i] = check_ok[tri_index+3'(i)];
    end
    always @(posedge clk) if (!reset && state == MASK)
        assert (inside_box(tested,tx,ty) == ((&finite_triangle) &&
               !((&below_x) || (&above_x) || (&below_y) || (&above_y))));
`endif
    // A resumed marker supplies the current slot, subject to the same
    // live snoop. Never bypass a link. If the scene port stalls, hold
    // the same write in APPEND until its ordinary acceptance.
    assign local_append = !reset && !init && !continuation &&
                          state == WALK && resumed && safe_to_resume &&
                          slot_index != block_bytes[6:2] - 5'd1;
    assign opb_append = state == APPEND || local_append;
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset || init || continuation)
        local_append |-> write && valid && address == slot[22:0] &&
            pointer_sum == slot + 24'd4 && !foreign_write);
    assert property (@(posedge clk) disable iff (reset || init || continuation)
        local_append && !ready |=> state == APPEND && $stable({address,wdata,valid,write,opb_append}));
    assert property (@(posedge clk) disable iff (reset || init || continuation)
        local_append && ready |=> state == TERMINATE && slot == $past(slot)+24'd4);
    assert property (@(posedge clk) disable iff (reset || init || continuation)
        state == WALK && resumed && !safe_to_resume |-> !valid && !opb_append);
`endif
    assign parameter_tail = (state == VERTICES && last_vertex_word &&
                             4'(writing_vertex) + 4'd1 == strip_size) ||
                            itp[23:2] == limit_isp[23:2];
    // Collect a conservative rectangle in tile coordinates while writing
    // the existing vertex stream. Negative vertices clamp to tile zero.
    // The pixel-center and user-clip tests in MASK remain authoritative.
    // The rectangle turns with the bounds above: Y first, then X.
    wire [5:0] vertex_tile = position[15] ? 6'd0 : position[14:9];
    // The TA vertex RAM is synchronous. On the final accepted word of a
    // vertex, request the next one so there is no bubble at the scene port.
    assign read_vertex = writing_vertex + 3'(state == VERTICES && valid && ready && last_vertex_word);
    always_comb begin
        valid = 1;
        write = 1;
        cursor = slot;
        wdata = 32'hf0000000;
        case (state)
            INIT_TILE: begin
                cursor = base_cursor;
                valid = !base_cursor[23] && (sizes[20] || within_ol);
            end
            HEADER, VERTICES: begin
                cursor = itp;
                valid = within_isp;
                wdata = state == VERTICES ? vertex_word :
                        header_word == 0 ? isp : header_word == 1 ? tsp : tcw;
            end
            WALK: begin
                // A resumed walk consumes the saved marker locally. Never
                // issue a read at a stale slot, even on an invalidation.
                valid = !resumed || local_append;
                write = local_append;
                if (local_append) wdata = {modifier ? 7'b1000000 : {1'b0,mask_bits}, shadow, vertex_skip,
                                          21'((strip_start - origin) >> 2)};
            end
            LINK: begin
                wdata = {8'he0,new_block};
                valid = !new_block[23] && room_for_block;
            end
            END_LIMIT: cursor = limit_ol;
            LINK_LIMIT: wdata = {8'he0,limit_ol};
            APPEND: wdata = {modifier ? 7'b1000000 : {1'b0,mask_bits}, shadow, vertex_skip,
                             21'((strip_start - origin) >> 2)};
            TERMINATE: ;
            default: valid = 0;
        endcase
    end
    assign address = cursor[22:0];

    always_ff @(posedge clk) begin
        progress <= 0;
        if (reset) begin
            state <= IDLE;
            itp <= 0;
            next_opb <= 0;
        end else if (init || continuation) begin
            if (init) begin
                itp <= {1'b0,isp_base};
                first_isp <= {1'b0,isp_base};
                next_opb <= {1'b0,opb_init};
                origin <= {1'b0,isp_base[22:20],20'd0};
            end
            limit_isp <= {1'b0,isp_limit};
            limit_ol <= {1'b0,ol_limit};
            sizes <= alloc;
            xmax <= clip_x;
            ymax <= clip_y;
            base_cursor <= {1'b0,ol_base};
            init_list <= 0;
            state <= INIT_LIST;
        end else case (state)
            INIT_LIST: begin
                heads[init_list] <= base_cursor;
                tx <= 0;
                ty <= 0;
                if (size_code != 0) state <= INIT_TILE;
                else if (init_list == 4) state <= IDLE;
                else init_list <= init_list + 1'b1;
            end
            INIT_TILE: if (!valid) state <= FAILED;
            else if (ready) begin
                base_cursor <= pointer_sum;
                tx <= following_x;
                ty <= following_y;
                if (last_column && ty == ymax) begin
                    init_list <= init_list + 1'b1;
                    state <= init_list == 4 ? IDLE : INIT_LIST;
                end
            end
            IDLE: if (strip_valid) begin
                strip_start <= itp;
                header_word <= 0;
                writing_vertex <= 0;
                strip_xmin <= '1;
                strip_ymin <= '1;
                strip_xmax <= '0;
                strip_ymax <= '0;
                finite_strip <= 0;
                state <= size_code == 0 ? FAILED : HEADER;
            end
            HEADER, VERTICES: if (!valid) state <= FAILED;
            else if (ready) begin
                itp <= pointer_sum;
                if (state == HEADER) begin
                    if (modifier || header_word == 2) begin
                        read_field <= 0;
                        state <= VERTICES;
                    end else header_word <= header_word + 1'b1;
                end else if (last_vertex_word) begin
                    if (finite_vertex) finite_strip <= 1;
                    read_field <= 0;
                    writing_vertex <= writing_vertex + 1'b1;
                    if (4'(writing_vertex)+1'b1 == strip_size) begin
                        tri_index <= 0;
                        mask_bits <= 0;
                        progress <= 1;
                        state <= SET_BOUNDS;
                    end
                end else read_field <= read_field + 1'b1;
                if (turn_axes) begin
                    strip_ymin <= strip_xmin;
                    strip_ymax <= strip_xmax;
                    strip_xmin <= finite_vertex && vertex_tile < strip_ymin ? vertex_tile : strip_ymin;
                    strip_xmax <= finite_vertex && vertex_tile > strip_ymax ? vertex_tile : strip_ymax;
                end
            end
            SET_BOUNDS: begin
                tx <= strip_xmin;
                ty <= strip_ymin;
                state <= !finite_strip || strip_xmin > xmax || strip_ymin > ymax ? FINISH : MASK;
            end
            MASK: begin
                mask_bits[5-tri_index] <= intersects;
                tri_index <= tri_index + 1'b1;
                if (4'(tri_index)+4'd3 == strip_size) begin
                    slot <= pointer_sum;
                    slot_index <= 0;
                    resumed <= 0;
                    if (!intersects && mask_bits == 0) state <= ADVANCE;
                    else if (!safe_to_resume || !clear_index[11]) state <= WALK;
                    else if (!probe_live) state <= LOOKUP;
                    else begin
                        if (cached.live && cached.tag == tail_tag) begin
                            slot <= {1'b0,opb_page,cached.word_offset,2'b0};
                            slot_index <= cached.index_in_block;
                            resumed <= 1;
                        end else if (initialized_head) resumed <= 1;
                        // WALK still rechecks the foreign page snoop.
                        state <= WALK;
                    end
                end
            end
            LOOKUP: begin
                if (safe_to_resume && cached.live && cached.tag == tail_tag) begin
                    slot <= {1'b0,opb_page,cached.word_offset,2'b0};
                    slot_index <= cached.index_in_block;
                    resumed <= 1;
                end else if (initialized_head) resumed <= 1;
                state <= WALK;
            end
            WALK: if (resumed || ready) begin
                // Recheck the page snoop on the local read edge. A writer
                // may have changed an earlier link since LOOKUP.
                if (resumed && !safe_to_resume) begin
                    slot <= pointer_sum;
                    slot_index <= 0;
                    resumed <= 0;
                end else if (local_append && ready) begin
                    slot <= pointer_sum;
                    slot_index <= slot_index + 1'b1;
                    state <= TERMINATE;
                end else if (resumed || rdata[31:28] == 4'hf) begin
                    if (slot_index == (block_bytes[6:2] - 5'd1))
                        state <= LINK;
                    else state <= APPEND;
                end else if (rdata[31:29] == 7) begin
                    // The shared terminator is never an append slot.
                    if (limit_reserved && rdata[22:2] == limit_ol[22:2])
                        state <= ADVANCE;
                    slot <= {1'b0,rdata[22:2],2'b00};
                    slot_index <= 0;
                end else begin
                    slot <= pointer_sum;
                    slot_index <= slot_index + 1'b1;
                end
            end
            // Publish the end marker before linking to it. Drop only
            // this tile's excess pointer, not the rest of the strip.
            END_LIMIT: if (ready) state <= LINK_LIMIT;
            LINK_LIMIT: if (ready) state <= ADVANCE;
            LINK: if (!valid) begin
                if (limit_reserved) state <= END_LIMIT;
                else if (limit_in_heads && !new_block[23]) state <= ADVANCE;
                else state <= FAILED;
            end
            else if (ready) begin
                next_opb <= new_cursor;
                progress <= 1;
                slot <= new_block;
                slot_index <= 0;
                state <= APPEND;
            end
            APPEND: if (ready) begin
                slot <= pointer_sum;
                slot_index <= slot_index + 1'b1;
                state <= TERMINATE;
            end
            TERMINATE, ADVANCE: if (state == TERMINATE && ready && last_column && last_row) begin
                // Preserve the retirement edge after the final marker.
                state <= ADVANCE;
            end else if (state == ADVANCE || ready) begin
                state <= last_column && last_row ? FINISH : MASK;
                mask_bits <= 0;
                tri_index <= 0;
                tx <= following_x;
                ty <= following_y;
            end
            FINISH: if (!hold_strip) state <= IDLE;
            default: ;
        endcase
    end
    wire unused_fields = &{1'b0, rdata[27:23],rdata[1:0]};
endmodule

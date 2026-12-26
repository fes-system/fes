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
    input logic [7:0][15:0] vx, vy,
    input logic [7:0] finite_vertex,
    input logic [1:0] user_clip_mode,
    input logic [5:0] user_xmin, user_xmax,
    input logic [3:0] user_ymin, user_ymax,
    output logic [2:0] read_vertex, read_field,
    input logic write_fence,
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
    logic [7:0] block_bytes;
    logic [23:0] tile_head, new_block, new_cursor;
    logic intersects;
    logic [2:0] below_x, above_x, below_y, above_y, finite_triangle;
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
            block_bytes <= 8'd16 << size_code;
    assign tile_head = heads[list] + ((24'(ty) * (24'(xmax)+1) + 24'(tx)) * 24'(block_bytes));
    assign new_block = sizes[20] ? next_opb - 24'(block_bytes) : next_opb;
    assign new_cursor = sizes[20] ? new_block : next_opb + 24'(block_bytes);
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
    assign modifier_record_valid = !reset && !init && !continuation &&
                                   strip_ready && list == 3'd1 && strip_size == 4'd3;
    assign modifier_record_address = strip_start[22:0];
    wire same_page = address[22:20] == opb_page;
    wire overlapping_block = sizes[20] ? next_opb > heads[0] : new_block < base_cursor;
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
    wire [3:0] tail_tag = {list[0],ty[5:4],tx[5]};
    typedef struct packed {
        logic live;
        logic [3:0] tag;
        logic [19:2] word_offset;
        logic [4:0] index_in_block;
    } tail_t;
    wire clearing_tails = !clear_index[11];
    // A live entry certifies an acknowledged end marker, not just an address.
    wire write_tail = clearing_tails || (state == TERMINATE && ready && safe_to_resume && same_page);
    wire [10:0] tail_write_address = clearing_tails ? clear_index[10:0] : tail_index;
    wire [$bits(tail_t)-1:0] tail_write_data =
        clearing_tails ? '0 : {1'b1, tail_tag, slot[19:2], slot_index};

    always_ff @(posedge clk) begin
        if (reset || init || continuation) clear_index <= 0;
        else if (clearing_tails) clear_index <= clear_index + 1'b1;
    end

    // Keep the storage and its read register as plain words for Quartus RAM
    // inference. A lookup reads on MASK, after any clear or append has finished.
    (* ramstyle = "M20K, no_rw_check" *) logic [$bits(tail_t)-1:0] tails [0:2047];
    logic [$bits(tail_t)-1:0] tail_read_data;
    always_ff @(posedge clk) begin
        if (write_tail)
            tails[tail_write_address] <= tail_write_data;
        tail_read_data <= tails[tail_index];
    end
    wire tail_t cached = tail_t'(tail_read_data);
    for (genvar i=0; i<3; i++) begin : bounds
        logic signed [15:0] x, y;
        assign x = vx[tri_index+3'(i)];
        assign y = vy[tri_index+3'(i)];
        assign below_x[i] = x < $signed({1'b0, tx, 9'd8});
        assign above_x[i] = x > $signed({1'b0, tx, 9'd504});
        assign below_y[i] = y < $signed({1'b0, ty, 9'd8});
        assign above_y[i] = y > $signed({1'b0, ty, 9'd504});
        assign finite_triangle[i] = finite_vertex[tri_index+3'(i)];
    end
    wire inside_clip = tx >= user_xmin && tx <= user_xmax &&
                       ty >= {2'b0,user_ymin} && ty <= {2'b0,user_ymax};
    wire include_tile = !user_clip_mode[1] || inside_clip != user_clip_mode[0];
    assign intersects = (&finite_triangle) && include_tile &&
                        !((&below_x) || (&above_x) || (&below_y) || (&above_y));
    assign idle = state == IDLE && !write_fence;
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
    // Accepted writes can run ahead of their responses. Keep the strip,
    // modifier record and next packet private until all writes retire.
    assign strip_ready = state == FINISH && !write_fence;
    assign fault = state == FAILED;
    // ISP bit 24 adds a packed offset color after the base color.
    wire modifier = list inside {3'd1, 3'd3};
    wire [2:0] vertex_skip = modifier ? 3'd0 : textured ? (isp[24] ? 3'd4 : 3'd3) : 3'd1;
    wire last_vertex_word = read_field == vertex_skip + 3'd2;
    assign opb_append = state == APPEND;
    assign parameter_tail = (state == VERTICES && last_vertex_word &&
                             4'(writing_vertex) + 4'd1 == strip_size) ||
                            itp[23:2] == limit_isp[23:2];
    // Collect a conservative rectangle in tile coordinates while writing
    // the existing vertex stream. Negative vertices clamp to tile zero.
    // The pixel-center and user-clip tests in MASK remain authoritative.
    wire [5:0] vertex_tx = vx[writing_vertex][15] ? 6'd0 : vx[writing_vertex][14:9];
    wire [5:0] vertex_ty = vy[writing_vertex][15] ? 6'd0 : vy[writing_vertex][14:9];
    // The TA vertex RAM is synchronous. On the final accepted word of a
    // vertex, request the next one so there is no bubble at the scene port.
    assign read_vertex = writing_vertex + 3'(state == VERTICES && valid && ready && last_vertex_word);
    always_comb begin
        valid = 1;
        write = 1;
        address = slot[22:0];
        wdata = 32'hf0000000;
        case (state)
            INIT_TILE: begin
                address = base_cursor[22:0];
                valid = !base_cursor[23] && (sizes[20] || base_cursor <= limit_ol);
            end
            HEADER, VERTICES: begin
                address = itp[22:0];
                valid = itp <= limit_isp && !itp[23];
                wdata = state == VERTICES ? vertex_word :
                        header_word == 0 ? isp : header_word == 1 ? tsp : tcw;
            end
            WALK: begin
                // A resumed walk consumes the saved marker locally. Never
                // issue a read at a stale slot, even on an invalidation.
                valid = !resumed;
                write = 0;
            end
            LINK: begin
                wdata = {8'he0,new_block};
                valid = !new_block[23] && (sizes[20] ? new_block >= limit_ol : new_cursor-1 <= limit_ol);
            end
            END_LIMIT: address = limit_ol[22:0];
            LINK_LIMIT: wdata = {8'he0,limit_ol};
            APPEND: wdata = {modifier ? 7'b1000000 : {1'b0,mask_bits}, shadow, vertex_skip,
                             21'((strip_start - origin) >> 2)};
            TERMINATE: ;
            default: valid = 0;
        endcase
    end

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
                base_cursor <= base_cursor + 24'(block_bytes);
                if (tx == xmax) begin
                    tx <= 0;
                    ty <= ty + 1'b1;
                    if (ty == ymax) begin
                        init_list <= init_list + 1'b1;
                        state <= init_list == 4 ? IDLE : INIT_LIST;
                    end
                end else tx <= tx + 1'b1;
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
                itp <= itp + 4;
                if (state == HEADER) begin
                    if (modifier || header_word == 2) begin
                        read_field <= 0;
                        state <= VERTICES;
                    end else header_word <= header_word + 1'b1;
                end else if (last_vertex_word) begin
                    if (finite_vertex[writing_vertex]) begin
                        finite_strip <= 1;
                        if (vertex_tx < strip_xmin) strip_xmin <= vertex_tx;
                        if (vertex_ty < strip_ymin) strip_ymin <= vertex_ty;
                        if (vertex_tx > strip_xmax) strip_xmax <= vertex_tx;
                        if (vertex_ty > strip_ymax) strip_ymax <= vertex_ty;
                    end
                    read_field <= 0;
                    writing_vertex <= writing_vertex + 1'b1;
                    if (4'(writing_vertex)+1'b1 == strip_size) begin
                        tri_index <= 0;
                        mask_bits <= 0;
                        progress <= 1;
                        state <= SET_BOUNDS;
                    end
                end else read_field <= read_field + 1'b1;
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
                    slot <= tile_head;
                    slot_index <= 0;
                    resumed <= 0;
                    if (!intersects && mask_bits == 0) state <= ADVANCE;
                    else state <= safe_to_resume && clear_index[11] ? LOOKUP : WALK;
                end
            end
            LOOKUP: begin
                if (safe_to_resume && cached.live && cached.tag == tail_tag) begin
                    slot <= {1'b0,opb_page,cached.word_offset,2'b0};
                    slot_index <= cached.index_in_block;
                    resumed <= 1;
                end
                state <= WALK;
            end
            WALK: if (resumed || ready) begin
                // Recheck the page snoop on the local read edge. A writer
                // may have changed an earlier link since LOOKUP.
                if (resumed && !safe_to_resume) begin
                    slot <= tile_head;
                    slot_index <= 0;
                    resumed <= 0;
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
                    slot <= slot + 4;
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
                slot <= slot + 4;
                slot_index <= slot_index + 1'b1;
                state <= TERMINATE;
            end
            TERMINATE: if (ready) state <= ADVANCE;
            ADVANCE: begin
                state <= MASK;
                mask_bits <= 0;
                tri_index <= 0;
                if (tx == strip_xmax || tx == xmax) begin
                    tx <= strip_xmin;
                    ty <= ty + 1'b1;
                    if (ty == strip_ymax || ty == ymax) state <= FINISH;
                end else tx <= tx + 1'b1;
            end
            FINISH: if (!write_fence) state <= IDLE;
            default: ;
        endcase
    end
    wire unused_fields = &{1'b0, rdata[27:23],rdata[1:0]};
endmodule

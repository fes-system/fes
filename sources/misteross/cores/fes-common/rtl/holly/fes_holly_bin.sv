// Native parameter stream and object pointer blocks in the PVR 32-bit aperture.
// Only the current strip lives in the decoder. OPB links and end markers in
// VRAM are authoritative, including when another bus master updates them.
module fes_holly_bin (
    input logic clk, reset, init, continuation,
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
    output logic strip_ready, idle, fault, progress,
    output logic [23:0] itp, next_opb,
    output logic valid, write,
    output logic [22:0] address,
    output logic [31:0] wdata,
    input logic ready,
    input logic [31:0] rdata
);
    typedef enum logic [4:0] {IDLE, INIT_LIST, INIT_TILE, HEADER, VERTICES,
        SET_BOUNDS, MASK, WALK, LINK, APPEND, TERMINATE, ADVANCE, FINISH, FAILED} state_t;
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
    logic [23:0] limit_isp, limit_ol, origin;
    assign size_code = 2'(sizes >> (4 * (state == INIT_LIST ? init_list : list)));
    // A list's allocation size is fixed throughout a tile initialization or
    // strip walk. Capture it before either starts driving the scene port.
    always_ff @(posedge clk)
        if (state == INIT_LIST || (state == IDLE && strip_valid))
            block_bytes <= 8'd16 << size_code;
    assign tile_head = heads[list] + ((24'(ty) * (24'(xmax)+1) + 24'(tx)) * 24'(block_bytes));
    assign new_block = sizes[20] ? next_opb - 24'(block_bytes) : next_opb;
    assign new_cursor = sizes[20] ? new_block : next_opb + 24'(block_bytes);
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
    assign idle = state == IDLE;
    assign strip_ready = state == FINISH;
    assign fault = state == FAILED;
    // ISP bit 24 adds a packed offset color after the base color.
    wire modifier = list inside {3'd1, 3'd3};
    wire [2:0] vertex_skip = modifier ? 3'd0 : textured ? (isp[24] ? 3'd4 : 3'd3) : 3'd1;
    wire last_vertex_word = read_field == vertex_skip + 3'd2;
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
            WALK: write = 0;
            LINK: begin
                wdata = {8'he0,new_block};
                valid = !new_block[23] && (sizes[20] ? new_block >= limit_ol : new_cursor-1 <= limit_ol);
            end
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
                    state <= intersects || (|mask_bits) ? WALK : ADVANCE;
                end
            end
            WALK: if (ready) begin
                if (rdata[31:28] == 4'hf) begin
                    if (slot_index == (block_bytes[6:2] - 5'd1))
                        state <= LINK;
                    else state <= APPEND;
                end else if (rdata[31:29] == 7) begin
                    slot <= {1'b0,rdata[22:2],2'b00};
                    slot_index <= 0;
                end else begin
                    slot <= slot + 4;
                    slot_index <= slot_index + 1'b1;
                end
            end
            LINK: if (!valid) state <= FAILED;
            else if (ready) begin
                next_opb <= new_cursor;
                progress <= 1;
                slot <= new_block;
                state <= APPEND;
            end
            APPEND: if (ready) begin
                slot <= slot + 4;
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
            FINISH: state <= IDLE;
            default: ;
        endcase
    end
    wire unused_fields = &{1'b0, rdata[27:23],rdata[1:0]};
endmodule

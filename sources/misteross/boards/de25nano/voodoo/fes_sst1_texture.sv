// One TMU, fixed LOD, A8 or P8 texels. A sample stalls the FBI at the current
// pixel. Tagged 32-byte lines retain neighboring taps. The destination
// line is separate and valid only within a triangle (each lane visited once).
module fes_sst1_texture (
    input  logic clk, reset, start, invalidate, multiply, load, advance, next_row,
    input  logic [1:0] stride,
    input  logic signed [16:0] x_offset, y_offset,
    input  fes_sst1_pkg::texture_t tex,
    input  logic [23:0] colour,
    input  logic sample,
    input  logic [15:0] dest,
    input  logic [3:0] lane,
    input  logic [1:0] y,
    output logic done, transparent,
    output logic [23:0] rgb,
    output logic rd_valid,
    output logic [22:5] rd_addr,
    input  logic rd_ready, rd_rvalid,
    input  logic [255:0] rd_data
);
    typedef enum logic [3:0] {IDLE, ADDRESS, LOOKUP, REQUEST, RESPONSE, TAP, RESOLVE,
        FILTER_X, FILTER_Y, MODULATE, BACKGROUND, COMBINE, DONE} state_t;
    state_t state;
    assign done = state == DONE;
    assign rd_valid = state == REQUEST;

    logic signed [49:0] plane [2];
    for (genvar n = 0; n < 2; n++) begin : g_st
        fes_sst1_plane #(.BITS(32)) iterator (
            .clk, .multiply, .load, .advance, .next_row, .stride,
            .x_offset, .y_offset, .base(tex.start[n]), .dx(tex.dx[n]),
            .dy(tex.dy[n]), .value(plane[n])
        );
    end

    // Signed texel coordinates with four fraction bits. Bilinear taps
    // straddle a texel centre. Clamp or wrap each neighbor independently.
    logic signed [31:0] u, v;
    logic [1:0] tap;
    function automatic logic [7:0] index_of(input logic signed [27:0] pos,
            input logic neighbor, clamp, input logic [3:0] bits);
        logic signed [28:0] integer_pos;
        logic [7:0] mask;
        integer_pos = 29'(pos) + (neighbor ? 29'sd1 : 29'sd0);
        mask = (8'd1 << bits) - 1'b1;
        if (clamp && integer_pos < 0) return 0;
        if (clamp && integer_pos > $signed({21'd0,mask})) return mask;
        return integer_pos[7:0] & mask;
    endfunction
    wire [7:0] s = index_of(u[31:4],tap[0],tex.clamp_s,tex.log_width);
    wire [7:0] t = index_of(v[31:4],tap[1],tex.clamp_t,tex.log_height);
    wire [21:0] location = tex.base + ({14'b0,t} << tex.log_width) + {14'b0,s};
    logic [4:0] byte_index;
    // Agilex 5 MLABs store the shallow, wide array. The entire physical
    // line address is tagged so unaligned texture bases cannot alias.
    logic [4:0] slot;
    logic [31:0] valid;
    (* ramstyle = "MLAB" *) logic [272:0] cache [32];
    logic [15:0] last_dest;
    logic have_dest;
    logic [255:0] dest_data;
    // Cache indices, not expanded colours. A palette change between
    // triangles is immediately visible even when all taps hit the cache.
    (* ramstyle = "M20K" *) logic [23:0] palette [256];
    logic [255:0] defined_entries;
    logic [23:0] entry;
    logic [7:0] index_q;
    wire [7:0] index = cache[slot][8*byte_index +: 8];
    always_ff @(posedge clk) begin
        if (reset) defined_entries <= 0;
        else if (tex.palette_write) begin
            palette[tex.palette_index] <= tex.palette_rgb;
            defined_entries[tex.palette_index] <= 1;
        end
        entry <= palette[index];
        index_q <= index;
    end
    wire [23:0] resolved = tex.paletted ? (defined_entries[index_q] ? entry : 24'd0) : {3{index_q}};
    logic [2:0][7:0] taps [4], texel;
    wire [7:0] alpha = tex.paletted ? 8'hff : texel[0];
    logic [2:0][11:0] top, bottom;
    logic [2:0][7:0] source;
    wire [15:0] background = dest_data[16*lane +: 16];
    wire [2:0][7:0] expanded = {background[15:11],background[15:13],
        background[10:5],background[10:9],background[4:0],background[4:2]};
    wire [2:0] dither = tex.subtract_dither ? fes_sst1_pkg::threshold(lane[1:0],y) : 0;
    assign transparent = tex.blend && alpha == 0;

    function automatic logic [11:0] lerp(input logic [7:0] a,b, input logic [3:0] f);
        return a * (12'd16 - {8'b0,f}) + b * f;
    endfunction
    wire [2:0][15:0] filtered;
    for (genvar n=0; n<3; n++) begin : g_filter
        assign filtered[n] = top[n] * (16'd16 - {12'b0,v[3:0]}) + bottom[n] * v[3:0];
    end

    // Component order is B, G, R from the least significant byte.
    function automatic logic [7:0] scale(input logic [7:0] c,a);
        return 8'((16'(a) * (16'(c) + 1'b1)) >> 8);
    endfunction
    function automatic logic [7:0] blend(input logic [7:0] fg,bg,a, input logic [2:0] d);
        logic [7:0] dst;
        logic [15:0] value;
        dst = bg > {5'd0,d} ? bg - {5'd0,d} : 8'd0;
        value = fg * (16'd1 + {8'b0,a}) + dst * (16'd256 - {8'b0,a});
        return 8'(value >> 8);
    endfunction

    always_ff @(posedge clk) begin
        if (reset || start || invalidate) begin
            state <= IDLE;
            if (reset || invalidate) valid <= 0;
            have_dest <= 0;
        end else case (state)
            IDLE: if (sample && tex.enable) begin
                u <= 32'(plane[0] >>> (6'd18 + {2'd0,tex.level})) - (tex.bilinear ? 8 : 0);
                v <= 32'(plane[1] >>> (6'd18 + {2'd0,tex.level})) - (tex.bilinear ? 8 : 0);
                tap <= 0;
                state <= ADDRESS;
            end
            ADDRESS: begin
                rd_addr <= {1'b1,location[21:5]};
                byte_index <= location[4:0];
                slot <= {t[2:0],location[6:5]};
                state <= LOOKUP;
            end
            LOOKUP: state <= valid[slot] && cache[slot][272:256] == rd_addr[21:5] ? TAP : REQUEST;
            REQUEST: if (rd_ready) state <= RESPONSE;
            RESPONSE: if (rd_rvalid) begin
                if (rd_addr[22]) begin
                    cache[slot] <= {rd_addr[21:5],rd_data};
                    valid[slot] <= 1;
                    state <= TAP;
                end else begin
                    dest_data <= rd_data;
                    last_dest <= dest;
                    have_dest <= 1;
                    state <= COMBINE;
                end
            end
            TAP: state <= RESOLVE;
            RESOLVE: begin
                taps[tap] <= resolved;
                tap <= tap + 1'b1;
                if (!tex.bilinear) begin
                    texel <= resolved;
                    state <= MODULATE;
                end else state <= (&tap) ? FILTER_X : ADDRESS;
            end
            FILTER_X: begin
                for (int i=0; i<3; i++) begin
                    top[i] <= lerp(taps[0][i],taps[1][i],u[3:0]);
                    bottom[i] <= lerp(taps[2][i],taps[3][i],u[3:0]);
                end
                state <= FILTER_Y;
            end
            FILTER_Y: begin
                for (int i=0; i<3; i++) texel[i] <= filtered[i][15:8];
                state <= MODULATE;
            end
            MODULATE: begin
                for (int i=0; i<3; i++)
                    source[i] <= tex.modulate ? scale(colour[8*i +: 8],texel[i]) : texel[i];
                state <= BACKGROUND;
            end
            BACKGROUND: begin
                if (!tex.blend || alpha == 0 || alpha == 255) begin
                    rgb <= source;
                    state <= DONE;
                end else if (have_dest && last_dest == dest) state <= COMBINE;
                else begin
                    rd_addr <= {2'b0,dest};
                    state <= REQUEST;
                end
            end
            COMBINE: begin
                for (int i=0; i<3; i++)
                    rgb[8*i +: 8] <= blend(source[i],expanded[i],alpha,i == 1 ? dither >> 1 : dither);
                state <= DONE;
            end
            DONE: state <= IDLE;
            default: state <= IDLE;
        endcase
    end
endmodule

// Collect little-endian 32-byte TA parameters and assemble native ISP parameter strips.
module fes_holly_ta (
    input  logic clk, reset, new_list,
    input  logic valid, last,
    output logic ready, idle,
    input  logic [31:0] data,
    output logic strip_valid,
    input logic strip_ready,
    output logic [3:0] strip_size,
    output logic [2:0] list,
    output logic textured,
    input logic [2:0] read_vertex, read_field,
    output logic [31:0] vertex_word,
    output logic [31:0] isp, tsp, tcw,
    output logic [7:0][15:0] vx, vy,
    output logic [1:0] user_clip_mode,
    output logic [5:0] user_xmin, user_xmax,
    output logic [3:0] user_ymin, user_ymax,
    output logic [4:0] list_done,
    output logic fault
);
    typedef enum logic [2:0] {RECEIVE, INTERPRET, CONVERT, VERTEX, EMIT, RETAIN} state_t;
    state_t state;
    logic [31:0] words [8];
    logic [2:0] beat;
    logic list_open, header, submit_mode, float_color_mode, intensity_mode, strip_end;
    logic [3:0] strip_limit, next_strip_limit;
    logic opaque_mode, texture_mode, translucent_mode, position_valid;
    logic signed [25:0] scaled_x, scaled_y, scaled_z;
    logic [8:0] vertex_intensity;
    logic [24:0] scaled_intensity;
    logic [31:0] face_color, decoded_argb, intensity_color;
    logic [19:0] user_clip_rect;
    logic [6:0][31:0] vertices [8];
    assign vertex_word = vertices[read_vertex][read_field];

    import fes_holly_coords::*;

    function automatic logic [7:0] channel(input logic [31:0] bits);
        logic [24:0] value;
        value = magnitude(bits[30:0], 8);
        if (bits[31])
            return 0;
        if (|value[24:8])
            return 8'hff;
        return value[7:0] == 0 ? 8'd0 : value[7:0] - 8'd1;
    endfunction

    function automatic logic [3:0] strip_length(input logic [1:0] mode);
        case (mode)
            0: return 3;
            1: return 4;
            2: return 6;
            default: return 8;
        endcase
    endfunction

    wire reset_packet = reset || new_list;
    assign ready = state == RECEIVE && !reset_packet;
    assign idle = state == RECEIVE && beat == 0;
    assign strip_valid = state == EMIT && !reset_packet;
    assign next_strip_limit = strip_length(words[0][19:18]);
    assign opaque_mode = ((words[0] & 32'h0700_00ff) inside {32'h0, 32'h10, 32'h2}) && list == 0 &&
                        (words[1][31:29] inside {3'd4, 3'd6}) &&
                        words[1][28:27] <= 1 && !words[1][26] &&
                        (words[2] & 32'hfff0_0000) == 32'h2080_0000;
    // Packed untextured ARGB with source-alpha/inverse-source-alpha blending.
    assign translucent_mode = list == 2 && (words[0][7:0] inside {8'h00, 8'h02}) &&
                              (words[1][31:29] inside {3'd4, 3'd6}) &&
                              words[1][28:27] <= 1 && !words[1][26] &&
                              (words[2] & 32'hfff0_0000) == 32'h9490_0000;
    // 32-bit UV intensity or packed Gouraud polygons, direct 16-bit texels, modulate alpha,
    // source-alpha / inverse-source-alpha into the primary tile buffer.
    assign texture_mode = ((list == 2 && (words[2] & 32'hfff8_1000) == 32'h9490_0000 &&
                            (words[0][7:0] inside {8'h28, 8'h0a, 8'h0e})) ||
                           (list == 4 && ((words[2] & 32'hfff8_1000) inside {32'h9490_0000, 32'h2090_0000}) &&
                            words[0][7:0] == 8'h0a) ||
                           (list == 0 && (words[2] & 32'hfff8_1000) == 32'h2088_0000 &&
                            words[0][7:0] == 8'h0a)) &&
                          (words[1][31:29] inside {3'd4, 3'd6}) &&
                          words[1][28:27] <= 1 && !words[1][26] &&
                          words[2][14:13] <= 1 && words[2][7:6] == 3 &&
                          words[3][31:30] == 0 && words[3][29:27] <= 3'd2 &&
                          words[3][25:21] == 0;
    assign scaled_intensity = magnitude(words[6][30:0], 8);
    assign vertex_intensity = words[6][31] ? 9'd0 :
                              |scaled_intensity[24:8] ? 9'd256 : {1'b0, scaled_intensity[7:0]};
    assign intensity_color[31:24] = face_color[31:24];
    for (genvar lane = 0; lane < 3; ++lane) begin : intensity
        (* multstyle = "dsp" *) logic [16:0] product;
        assign product = face_color[lane*8+:8] * vertex_intensity;
        assign intensity_color[lane*8+:8] = 8'(product >> 8);
    end
    assign position_valid = scaled_x == 26'($signed(scaled_x[15:0])) &&
                            scaled_y == 26'($signed(scaled_y[15:0])) &&
                            scaled_z[25:24] == 0;

    // The control rectangle persists until updated. Each polygon header
    // snapshots it for the strips that follow, independently of global clip.
    always_ff @(posedge clk) begin
        if (reset) user_clip_rect <= {6'd0, 6'd39, 4'd0, 4'd14};
        else if (!new_list && state == INTERPRET && strip_size == 0 && words[0][31:29] == 1)
            user_clip_rect <= {words[4][5:0], words[6][5:0], words[5][3:0], words[7][3:0]};
    end

    // Reset invalidates the packet, header and strip in the control block.
    // The next complete packet and strip refill their storage before use.
    // An EMIT strip remains untouched until the binner finishes reading it.
    always_ff @(posedge clk) begin
        case (state)
            RECEIVE: if (valid) words[beat] <= data;
            CONVERT: if (words[0][31:29] == 4) begin
                // Dummy headers in empty lists do not need renderable modes.
                submit_mode <= opaque_mode || texture_mode || translucent_mode;
                textured <= texture_mode;
                user_clip_mode <= words[0][17:16];
                {user_xmin, user_xmax, user_ymin, user_ymax} <= user_clip_rect;
                isp <= {words[1][31:26], words[0][3:0], words[1][21:0]};
                tsp <= words[2];
                tcw <= words[3];
                intensity_mode <= words[0][5];
                face_color <= {channel(words[4]), channel(words[5]), channel(words[6]), channel(words[7])};
                float_color_mode <= words[0][4];
            end else begin
                scaled_x <= scaled(words[1], 4);
                scaled_y <= scaled(words[2], 4);
                scaled_z <= scaled(words[3], 16);
                decoded_argb <= float_color_mode ?
                    {channel(words[4]), channel(words[5]), channel(words[6]), channel(words[7])} :
                    intensity_mode ? intensity_color : words[6];
            end
            VERTEX: if (position_valid) begin
                vertices[strip_size[2:0]] <= {words[7], decoded_argb, words[5], textured ? words[4] : decoded_argb,
                                               words[3], words[2], words[1]};
                vx[strip_size[2:0]] <= scaled_x[15:0];
                vy[strip_size[2:0]] <= scaled_y[15:0];
            end
            RETAIN: begin
                vertices[0] <= vertices[3'(strip_size-2)];
                vertices[1] <= vertices[3'(strip_size-1)];
                vx[0] <= vx[3'(strip_size-2)];
                vx[1] <= vx[3'(strip_size-1)];
                vy[0] <= vy[3'(strip_size-2)];
                vy[1] <= vy[3'(strip_size-1)];
            end
            default: ;
        endcase
    end

    always_ff @(posedge clk) begin
        list_done <= 0;
        if (reset_packet) begin
            state <= RECEIVE;
            beat <= 0;
            list <= 0;
            list_open <= 0;
            header <= 0;
            strip_size <= 0;
            strip_limit <= 3;
            fault <= 0;
        end else begin
            case (state)
                RECEIVE: if (valid) begin
                    if (last != (&beat)) begin
                        fault <= 1;
                        beat <= 0;
                    end else begin
                        beat <= beat + 1'b1;
                        if (last)
                            state <= INTERPRET;
                    end
                end
                INTERPRET: begin
                    state <= RECEIVE;
                    case (words[0][31:29])
                        0: if (strip_size == 0) begin
                            if (list <= 4)
                                list_done[list] <= 1;
                            header <= 0;
                            list_open <= 0;
                            list <= 0;
                        end else begin
                            fault <= 1;
                            strip_size <= 0;
                        end
                        1: if (strip_size != 0) fault <= 1;
                        4: if (strip_size == 0) begin
                            list <= list_open ? list : words[0][26:24];
                            list_open <= 1;
                            header <= 1;
                            if (words[0][23])
                                strip_limit <= next_strip_limit;
                            state <= CONVERT;
                        end else fault <= 1;
                        7: if (header && submit_mode) begin
                            strip_end <= words[0][28];
                            state <= CONVERT;
                        end else fault <= 1;
                        default: fault <= 1;
                    endcase
                end
                CONVERT: state <= words[0][31:29] == 4 ? RECEIVE : VERTEX;
                VERTEX: if (!position_valid) begin
                    fault <= 1;
                    strip_size <= 0;
                    state <= RECEIVE;
                end else begin
                    strip_size <= strip_size + 1'b1;
                    if ((strip_end || strip_size + 4'd1 == strip_limit) && strip_size >= 2) begin
                        state <= EMIT;
                    end else if (strip_end) begin
                        fault <= 1;
                        strip_size <= 0;
                        state <= RECEIVE;
                    end else state <= RECEIVE;
                end
                EMIT: if (strip_ready) state <= RETAIN;
                RETAIN: begin
                    strip_size <= strip_end ? 0 : 2;
                    state <= RECEIVE;
                end
                default: state <= RECEIVE;
            endcase
        end
    end
    wire unused_fields = &{1'b0, scaled_z[23:0]};
endmodule

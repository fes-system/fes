// SPDX-License-Identifier: GPL-3.0-or-later
// Clock-domain-unified (clk_sys) Atari ST Medium (640x200, 4-colour) and High
// (640x400, monochrome) RGB565 beat streamer for DE25 HPS DDR FV56 capture.
module fes_st_med_high_capture (
    input  wire         clk,
    input  wire         reset,
    input  wire         hold,
    input  wire         native_vblank,
    input  wire [1:0]   resolution,
    input  wire [23:0]  screen_base,
    input  wire [143:0] palette,
    output reg          memory_req = 1'b0,
    output reg  [18:1]  memory_addr = 18'd0,
    input  wire         memory_ready,
    input  wire [15:0]  memory_data,
    output reg          active = 1'b0,
    output reg          line_we = 1'b0,
    output reg  [9:0]   line_y = 10'd0,
    output reg  [6:0]   line_beat = 7'd0,
    output reg  [127:0] line_data = 128'd0,
    output reg          frame_done = 1'b0,
    output wire [9:0]   frame_width,
    output wire [9:0]   frame_height,
    output wire [6:0]   frame_beats,
    output wire [1:0]   frame_meta
);
    localparam [2:0]
        ST_IDLE    = 3'd0,
        ST_READ_P0 = 3'd1,
        ST_READ_P1 = 3'd2,
        ST_EMIT_HI = 3'd3,
        ST_EMIT_LO = 3'd4,
        ST_ROW_GAP = 3'd5;

    reg [2:0]   state = ST_IDLE;
    reg         prev_vblank = 1'b0;
    reg         mode_high = 1'b0;
    reg [35:0]  row_pal = 36'd0;
    wire        unused_inputs = ^{screen_base[7:0], palette[143:36]};
    reg [8:0]   row = 9'd0;
    reg [5:0]   group = 6'd0;
    reg [23:0]  row_word_base = 24'd0;
    reg [15:0]  p0_word = 16'd0;
    reg [15:0]  p1_word = 16'd0;
    reg         group_in_range = 1'b0;
    reg [6:0]   gap_cnt = 7'd0;

    wire vblank_rise = native_vblank && !prev_vblank;
    wire [8:0] total_rows = mode_high ? 9'd400 : 9'd200;
    wire [23:0] group_offset = mode_high ? {18'd0, group} : {17'd0, group, 1'b0};
    wire [23:0] p0_full_addr = row_word_base + group_offset;
    wire [23:0] p1_full_addr = p0_full_addr + 24'd1;
    wire p0_in_range = (p0_full_addr[23:18] == 6'd0);
    wire p1_in_range = (p1_full_addr[23:18] == 6'd0);

    assign frame_width = 10'd640;
    assign frame_height = mode_high ? 10'd400 : 10'd200;
    assign frame_beats = 7'd80;
    assign frame_meta = mode_high ? 2'd2 : 2'd1;

    wire       emit_hi = (state == ST_EMIT_HI);
    wire [7:0] emit_p0_byte = emit_hi ? p0_word[15:8] : p0_word[7:0];
    wire [7:0] emit_p1_byte = emit_hi ? p1_word[15:8] : p1_word[7:0];
    reg [127:0] packed_beat;

    always @* begin : pack_beat_comb
        integer p;
        reg [1:0] idx;
        reg [8:0] c9;
        packed_beat = 128'd0;
        for (p = 0; p < 8; p = p + 1) begin
            if (mode_high) begin
                packed_beat[p * 16 +: 16] =
                    (emit_p0_byte[7 - p] ^ row_pal[0]) ? 16'hFFFF : 16'h0000;
            end else begin
                idx = {emit_p1_byte[7 - p], emit_p0_byte[7 - p]};
                case (idx)
                    2'd0: c9 = row_pal[8:0];
                    2'd1: c9 = row_pal[17:9];
                    2'd2: c9 = row_pal[26:18];
                    default: c9 = row_pal[35:27];
                endcase
                packed_beat[p * 16 +: 16] = {
                    c9[8:6], c9[8:7],
                    c9[5:3], c9[5:3],
                    c9[2:0], c9[2:1]
                };
            end
        end
    end

    always @(posedge clk) begin
        if (reset) begin
            prev_vblank <= 1'b0;
            active <= 1'b0;
            state <= ST_IDLE;
            memory_req <= 1'b0;
            memory_addr <= 18'd0;
            line_we <= 1'b0;
            line_y <= 10'd0;
            line_beat <= 7'd0;
            line_data <= 128'd0;
            frame_done <= 1'b0;
            mode_high <= 1'b0;
            row_pal <= 36'd0;
            row <= 9'd0;
            group <= 6'd0;
            row_word_base <= 24'd0;
            p0_word <= 16'd0;
            p1_word <= 16'd0;
            group_in_range <= 1'b0;
            gap_cnt <= 7'd0;
        end else begin
            prev_vblank <= native_vblank;
            line_we <= 1'b0;
            frame_done <= 1'b0;

            if (hold) begin
                active <= 1'b0;
                state <= ST_IDLE;
                memory_req <= 1'b0;
            end else if (vblank_rise) begin
                memory_req <= 1'b0;
                if (resolution == 2'd1 || resolution == 2'd2) begin
                    active <= 1'b1;
                    mode_high <= (resolution == 2'd2);
                    row_pal <= palette[35:0];
                    row <= 9'd0;
                    group <= 6'd0;
                    row_word_base <= {1'b0, screen_base[23:8], 7'd0};
                    state <= ST_READ_P0;
                end else begin
                    active <= 1'b0;
                    state <= ST_IDLE;
                end
            end else begin
                case (state)
                    ST_IDLE: begin
                        active <= 1'b0;
                    end

                    ST_READ_P0: begin
                        if (!p0_in_range) begin
                            memory_req <= 1'b0;
                            p0_word <= 16'd0;
                            p1_word <= 16'd0;
                            group_in_range <= 1'b0;
                            state <= ST_EMIT_HI;
                        end else if (!memory_req) begin
                            memory_req <= 1'b1;
                            memory_addr <= p0_full_addr[17:0];
                        end else if (memory_ready) begin
                            memory_req <= 1'b0;
                            p0_word <= memory_data;
                            p1_word <= 16'd0;
                            group_in_range <= 1'b1;
                            state <= mode_high ? ST_EMIT_HI : ST_READ_P1;
                        end
                    end

                    ST_READ_P1: begin
                        if (!p1_in_range) begin
                            memory_req <= 1'b0;
                            p1_word <= 16'd0;
                            group_in_range <= 1'b0;
                            state <= ST_EMIT_HI;
                        end else if (!memory_req) begin
                            memory_req <= 1'b1;
                            memory_addr <= p1_full_addr[17:0];
                        end else if (memory_ready) begin
                            memory_req <= 1'b0;
                            p1_word <= memory_data;
                            group_in_range <= 1'b1;
                            state <= ST_EMIT_HI;
                        end
                    end

                    ST_EMIT_HI: begin
                        line_we <= 1'b1;
                        line_y <= {1'b0, row};
                        line_beat <= {group, 1'b0};
                        line_data <= group_in_range ? packed_beat : 128'd0;
                        state <= ST_EMIT_LO;
                    end

                    ST_EMIT_LO: begin
                        line_we <= 1'b1;
                        line_y <= {1'b0, row};
                        line_beat <= {group, 1'b1};
                        line_data <= group_in_range ? packed_beat : 128'd0;
                        if (group == 6'd39) begin
                            group <= 6'd0;
                            gap_cnt <= 7'd63;
                            state <= ST_ROW_GAP;
                        end else begin
                            group <= group + 6'd1;
                            state <= ST_READ_P0;
                        end
                    end

                    ST_ROW_GAP: begin
                        if (gap_cnt == 7'd0) begin
                            if (row + 9'd1 >= total_rows) begin
                                frame_done <= 1'b1;
                                active <= 1'b0;
                                state <= ST_IDLE;
                            end else begin
                                row <= row + 9'd1;
                                row_pal <= palette[35:0];
                                row_word_base <= row_word_base + (mode_high ? 24'd40 : 24'd80);
                                state <= ST_READ_P0;
                            end
                        end else begin
                            gap_cnt <= gap_cnt - 7'd1;
                        end
                    end

                    default: begin
                        active <= 1'b0;
                        memory_req <= 1'b0;
                        state <= ST_IDLE;
                    end
                endcase
            end
        end
    end
endmodule

// SPDX-License-Identifier: GPL-2.0-or-later
// Single-clock (100 MHz clk) Apple II+ raw frame scanner emitting 560x192 FVI1
// INDEX8 (4-bit palette index, 35 beats/line) directly from apple2_ram port B
// into fes_de25_raw_capture. Preserves text/inverse/flash, lo-res, mixed, and
// hi-res NTSC artifact rules from apple2_video.v with zero pixel_clk CDC.
module apple2_pr_raw_capture #(
    parameter integer FRAME_CLOCKS = 1_666_667
) (
    input  wire         clk,
    input  wire         reset,
    input  wire         text_mode,
    input  wire         mixed_mode,
    input  wire         page2,
    input  wire         hires_mode,
    output reg  [15:0]  ram_addr,
    input  wire [7:0]   ram_data,
    output reg          line_we,
    output reg  [9:0]   line_y,
    output reg  [5:0]   line_beat,
    output reg  [127:0] line_data,
    output reg          frame_done,
    input  wire [5:0]   pal_beat,
    output wire [127:0] pal_data
);
`include "apple2_font.vh"

    // Fixed 16-entry Apple II palette matching apple2_video.v (0x00RRGGBB).
    function automatic [31:0] apple2_palette_entry(input [3:0] index);
        begin
            case (index)
                4'd0:    apple2_palette_entry = 32'h00000000;   // black
                4'd1:    apple2_palette_entry = 32'h00e31e60;   // magenta
                4'd2:    apple2_palette_entry = 32'h00604ebd;   // dark blue
                4'd3:    apple2_palette_entry = 32'h00ff44fd;   // purple (hi-res violet)
                4'd4:    apple2_palette_entry = 32'h0000a360;   // dark green
                4'd5:    apple2_palette_entry = 32'h009c9c9c;   // grey 1
                4'd6:    apple2_palette_entry = 32'h0014cffd;   // medium blue (hi-res blue)
                4'd7:    apple2_palette_entry = 32'h00d0c3ff;   // light blue
                4'd8:    apple2_palette_entry = 32'h00607203;   // brown
                4'd9:    apple2_palette_entry = 32'h00ff6a3c;   // orange (hi-res orange)
                4'd10:   apple2_palette_entry = 32'h009c9c9c;   // grey 2
                4'd11:   apple2_palette_entry = 32'h00ffa0d0;   // pink
                4'd12:   apple2_palette_entry = 32'h0014f53c;   // light green (hi-res green)
                4'd13:   apple2_palette_entry = 32'h00d0dd8d;   // yellow
                4'd14:   apple2_palette_entry = 32'h0072ffd0;   // aquamarine
                default: apple2_palette_entry = 32'h00ffffff;   // white
            endcase
        end
    endfunction

    assign pal_data = {
        apple2_palette_entry({pal_beat[1:0], 2'd3}),
        apple2_palette_entry({pal_beat[1:0], 2'd2}),
        apple2_palette_entry({pal_beat[1:0], 2'd1}),
        apple2_palette_entry({pal_beat[1:0], 2'd0})
    };

    localparam [2:0]
        ST_WAIT = 3'd0,
        ST_LINE_INIT = 3'd1,
        ST_PREFETCH = 3'd2,
        ST_SCAN = 3'd3,
        ST_EOF = 3'd4;

    reg [2:0]   state;
    reg [20:0]  frame_timer;
    reg [4:0]   flash_count;
    reg [7:0]   ay;
    reg [5:0]   col;
    reg [3:0]   hd;
    reg [1:0]   sub;
    reg [9:0]   pix_x;
    reg [2:0]   pre_step;
    reg         line_text;
    reg         line_hires;
    reg [15:0]  line_base;
    reg [8:0]   font_addr;
    reg [7:0]   font_stage;
    reg [7:0]   font_q;
    reg [7:0]   cur_byte, cur_glyph;
    reg [7:0]   next_byte, next_glyph;
    reg         prev_dot6;
    reg [3:0]   window;
    reg [119:0] cap_pack;

    wire [2:0] dot7 = hd[3:1];
    wire [1:0] phase = {hd[1] ^ col[0], hd[0]};
    wire flash_on = flash_count[4];
    wire inverse = cur_byte[7:6] == 2'b00 || (cur_byte[7:6] == 2'b01 && flash_on);
    wire text_dot = cur_glyph[dot7] ^ inverse;
    wire [3:0] lores_color = ay[2] ? cur_byte[7:4] : cur_byte[3:0];

    reg hires_dot;
    always @* begin
        if (!cur_byte[7])
            hires_dot = cur_byte[hd[3:1]];
        else if (hd == 4'd0)
            hires_dot = prev_dot6;
        else
            hires_dot = cur_byte[(hd - 4'd1) >> 1];
    end

    reg [3:0] window_now;
    always @* begin
        window_now = window;
        window_now[phase] = hires_dot;
    end

    reg [3:0] pixel_idx;
    always @* begin
        if (line_text)
            pixel_idx = text_dot ? 4'd15 : 4'd0;
        else if (line_hires)
            pixel_idx = window_now;
        else
            pixel_idx = lores_color;
    end

    wire [15:0] next_line_base = (hires_mode && !(text_mode || (mixed_mode && ay >= 8'd160))) ?
        ((page2 ? 16'h4000 : 16'h2000) +
         {3'b000, ay[2:0], 10'b0} +
         {6'b0, ay[5:3], 7'b0} +
         (ay[7:6] == 2'd0 ? 16'd0 : ay[7:6] == 2'd1 ? 16'd40 : 16'd80)) :
        ((page2 ? 16'h0800 : 16'h0400) +
         {6'b0, ay[5:3], 7'b0} +
         (ay[7:6] == 2'd0 ? 16'd0 : ay[7:6] == 2'd1 ? 16'd40 : 16'd80));

    always @(posedge clk) begin
        if (reset) begin
            state       <= ST_WAIT;
            frame_timer <= 21'd0;
            flash_count <= 5'd0;
            ay          <= 8'd0;
            col         <= 6'd0;
            hd          <= 4'd0;
            sub         <= 2'd0;
            pix_x       <= 10'd0;
            pre_step    <= 3'd0;
            line_text   <= 1'b1;
            line_hires  <= 1'b0;
            line_base   <= 16'h0400;
            ram_addr    <= 16'h0400;
            font_addr   <= 9'd0;
            font_stage  <= 8'd0;
            font_q      <= 8'd0;
            cur_byte    <= 8'd0;
            cur_glyph   <= 8'd0;
            next_byte   <= 8'd0;
            next_glyph  <= 8'd0;
            prev_dot6   <= 1'b0;
            window      <= 4'd0;
            cap_pack    <= 120'd0;
            line_we     <= 1'b0;
            line_y      <= 10'd0;
            line_beat   <= 6'd0;
            line_data   <= 128'd0;
            frame_done  <= 1'b0;
        end else begin
            line_we    <= 1'b0;
            frame_done <= 1'b0;
            font_stage <= APPLE2_FONT[{font_addr, 3'b000} +: 8];
            font_q     <= font_stage;

            if (frame_timer != 21'd0)
                frame_timer <= frame_timer - 21'd1;

            case (state)
                ST_WAIT: begin
                    if (frame_timer == 21'd0) begin
                        frame_timer <= FRAME_CLOCKS[20:0] - 21'd1;
                        flash_count <= flash_count + 5'd1;
                        ay          <= 8'd0;
                        state       <= ST_LINE_INIT;
                    end
                end

                ST_LINE_INIT: begin
                    line_text  <= text_mode || (mixed_mode && ay >= 8'd160);
                    line_hires <= hires_mode;
                    line_base  <= next_line_base;
                    ram_addr   <= next_line_base;
                    col        <= 6'd0;
                    hd         <= 4'd0;
                    sub        <= 2'd0;
                    pix_x      <= 10'd0;
                    pre_step   <= 3'd0;
                    window     <= 4'd0;
                    prev_dot6  <= 1'b0;
                    state      <= ST_PREFETCH;
                end

                ST_PREFETCH: begin
                    pre_step <= pre_step + 3'd1;
                    case (pre_step)
                        3'd1: begin
                            cur_byte  <= ram_data;
                            font_addr <= {ram_data[5:0], ay[2:0]};
                        end
                        3'd4: begin
                            cur_glyph <= font_q;
                            if (col < 6'd39)
                                ram_addr <= line_base + 16'd1;
                            state <= ST_SCAN;
                        end
                        default: ;
                    endcase
                end

                ST_SCAN: begin
                    // Background prefetch of column col+1 during current column.
                    if (col < 6'd39 && sub == 2'd0) begin
                        if (hd == 4'd0) ram_addr <= line_base + {10'd0, col + 6'd1};
                        if (hd == 4'd2) begin
                            next_byte <= ram_data;
                            font_addr <= {ram_data[5:0], ay[2:0]};
                        end
                        if (hd == 4'd5) next_glyph <= font_q;
                    end

                    if (sub == 2'd3) begin
                        sub <= 2'd0;
                        window[phase] <= hires_dot;
                        if (pix_x[3:0] != 4'hF) begin
                            cap_pack[{pix_x[3:0], 3'd0} +: 8] <= {4'd0, pixel_idx};
                        end else begin
                            line_we   <= 1'b1;
                            line_y    <= {2'd0, ay};
                            line_beat <= pix_x[9:4];
                            line_data <= {4'd0, pixel_idx, cap_pack};
                        end
                        if (hd == 4'd13) begin
                            hd <= 4'd0;
                            if (col == 6'd39) begin
                                if (ay == 8'd191) begin
                                    state <= ST_EOF;
                                end else begin
                                    ay    <= ay + 8'd1;
                                    state <= ST_LINE_INIT;
                                end
                            end else begin
                                prev_dot6 <= cur_byte[6];
                                cur_byte  <= next_byte;
                                cur_glyph <= next_glyph;
                                col       <= col + 6'd1;
                                pix_x     <= pix_x + 10'd1;
                            end
                        end else begin
                            hd    <= hd + 4'd1;
                            pix_x <= pix_x + 10'd1;
                        end
                    end else begin
                        sub <= sub + 2'd1;
                    end
                end

                ST_EOF: begin
                    frame_done <= 1'b1;
                    state      <= ST_WAIT;
                end

                default: state <= ST_WAIT;
            endcase
        end
    end
endmodule

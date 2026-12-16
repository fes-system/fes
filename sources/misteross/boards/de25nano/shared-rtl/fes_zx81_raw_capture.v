// SPDX-License-Identifier: GPL-2.0-or-later
// Capture ZX81 6.5 MHz raster (328x270 monochrome: index 0 = white paper,
// index 1 = black ink) on clk_sys as FVI1 beats for fes_de25_raw_capture_dyn.
module fes_zx81_raw_capture (
    input  wire         clk_sys,
    input  wire         reset,
    input  wire         hold,
    input  wire         ce_6m5,
    input  wire         zx_pixel,
    input  wire         hblank,
    input  wire         vblank,
    output reg          line_we = 1'b0,
    output reg  [9:0]   line_y = 10'd0,
    output reg  [5:0]   line_beat = 6'd0,
    output reg  [127:0] line_data = 128'd0,
    output reg          frame_done = 1'b0,
    output wire [9:0]   frame_width,
    output wire [9:0]   frame_height,
    output wire [5:0]   frame_beats,
    output wire [0:0]   frame_meta,
    input  wire [5:0]   pal_beat,
    output wire [127:0] pal_data
);
    localparam [9:0] SRC_W = 10'd328;
    localparam [8:0] SRC_H = 9'd270;
    localparam [5:0] ROW_LAST_BEAT = 6'd20;

    assign frame_width = SRC_W;
    assign frame_height = {1'b0, SRC_H};
    assign frame_beats = 6'd21;
    assign frame_meta = 1'b0;
    assign pal_data = (pal_beat == 6'd0)
        ? {32'h00000000, 32'h00000000, 32'h00000000, 32'h00FFFFFF}
        : 128'd0;

    reg         vblank_seen = 1'b0;
    reg         old_hblank = 1'b1;
    reg         old_vblank = 1'b1;
    reg         in_frame = 1'b0;
    reg         line_open = 1'b0;
    reg         padding = 1'b0;
    reg [9:0]   cap_x = 10'd0;
    reg [8:0]   cap_y = 9'd0;
    reg [8:0]   pad_y = 9'd0;
    reg [5:0]   pad_beat = 6'd0;
    reg [8:0]   gap_cnt = 9'd0;
    reg [119:0] beat_buf = 120'd0;

    wire [7:0]  px_byte = {7'd0, zx_pixel};
    wire        first_sample = old_hblank && !hblank;

    always @(posedge clk_sys) begin
        line_we <= 1'b0;
        frame_done <= 1'b0;

        if (reset || hold) begin
            vblank_seen <= 1'b0;
            old_hblank <= 1'b1;
            old_vblank <= 1'b1;
            in_frame <= 1'b0;
            line_open <= 1'b0;
            padding <= 1'b0;
            cap_x <= 10'd0;
            cap_y <= 9'd0;
            pad_y <= 9'd0;
            pad_beat <= 6'd0;
            gap_cnt <= 9'd0;
            beat_buf <= 120'd0;
        end else begin
            if (padding) begin
                if (gap_cnt != 9'd0) begin
                    gap_cnt <= gap_cnt - 9'd1;
                end else begin
                    line_we <= 1'b1;
                    line_y <= {1'b0, pad_y};
                    line_beat <= pad_beat;
                    line_data <= 128'd0;
                    if (pad_beat == ROW_LAST_BEAT) begin
                        pad_beat <= 6'd0;
                        if (pad_y == SRC_H - 9'd1) begin
                            padding <= 1'b0;
                            frame_done <= 1'b1;
                        end else begin
                            pad_y <= pad_y + 9'd1;
                            gap_cnt <= 9'd511;
                        end
                    end else begin
                        pad_beat <= pad_beat + 6'd1;
                    end
                end
            end

            if (ce_6m5) begin
                old_hblank <= hblank;
                old_vblank <= vblank;
                if (vblank) begin
                    vblank_seen <= 1'b1;
                    if (in_frame && !old_vblank) begin
                        in_frame <= 1'b0;
                        line_open <= 1'b0;
                        cap_x <= 10'd0;
                        if (cap_y == SRC_H - 9'd1 && line_open && cap_x == SRC_W) begin
                            cap_y <= SRC_H;
                            frame_done <= 1'b1;
                        end else if (cap_y > 9'd0 && cap_y < SRC_H) begin
                            padding <= 1'b1;
                            pad_y <= (line_open && cap_x == SRC_W) ? (cap_y + 9'd1) : cap_y;
                            pad_beat <= 6'd0;
                            gap_cnt <= 9'd511;
                        end
                    end
                end else if (old_vblank && vblank_seen && !padding) begin
                    in_frame <= 1'b1;
                    line_open <= 1'b0;
                    cap_x <= 10'd0;
                    cap_y <= 9'd0;
                    beat_buf <= 120'd0;
                end else if (in_frame) begin
                    if (!hblank && (line_open || first_sample)) begin
                        if (first_sample) line_open <= 1'b1;
                        if (cap_y < SRC_H && cap_x < SRC_W) begin
                            if (cap_x == SRC_W - 10'd1) begin
                                line_we <= 1'b1;
                                line_y <= {1'b0, cap_y};
                                line_beat <= ROW_LAST_BEAT;
                                line_data <= {64'd0, px_byte, beat_buf[55:0]};
                                beat_buf <= 120'd0;
                            end else if (cap_x[3:0] == 4'd15) begin
                                line_we <= 1'b1;
                                line_y <= {1'b0, cap_y};
                                line_beat <= {1'b0, cap_x[8:4]};
                                line_data <= {px_byte, beat_buf};
                                beat_buf <= 120'd0;
                            end else begin
                                beat_buf[cap_x[3:0] * 8 +: 8] <= px_byte;
                            end
                            cap_x <= cap_x + 10'd1;
                        end
                    end else if (!old_hblank && hblank && line_open) begin
                        line_open <= 1'b0;
                        cap_x <= 10'd0;
                        if (cap_y < SRC_H) begin
                            if (cap_y == SRC_H - 9'd1) begin
                                cap_y <= SRC_H;
                                in_frame <= 1'b0;
                                frame_done <= 1'b1;
                            end else begin
                                cap_y <= cap_y + 9'd1;
                            end
                        end
                    end
                end
            end
        end
    end
endmodule

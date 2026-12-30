// SPDX-License-Identifier: GPL-2.0-or-later
// fes.mister-shell 1.3 video capture front end: measures the core's active
// picture in clk_vid (ce_pix-gated, sync-polarity independent via V-blank gap
// detection), packs 16-bit RGB565 (FV56) pixels into a 2-bank dual-clock M20K
// line buffer, and streams completed lines in machine_clk to
// fes_de25_raw_capture_dyn while publishing steady picture geometry to transport.
module fes_mister_capture #(
    parameter integer MAX_WIDTH = 800,
    parameter integer MAX_HEIGHT = 600
) (
    input  wire         clk_vid,
    input  wire         ce_pix,
    input  wire         vga_de,
    input  wire [7:0]   vga_r,
    input  wire [7:0]   vga_g,
    input  wire [7:0]   vga_b,
    input  wire         vga_f1,
    input  wire         machine_clk,
    input  wire         reset,
    output reg          line_we = 1'b0,
    output reg  [9:0]   line_y = 10'd0,
    output reg  [6:0]   line_beat = 7'd0,
    output wire [127:0] line_data,
    output reg          frame_done = 1'b0,
    output reg  [9:0]   frame_width = 10'd0,
    output reg  [9:0]   frame_height = 10'd0,
    output reg  [6:0]   frame_beats = 7'd0,
    output reg          frame_interlaced = 1'b0,
    output reg          frame_field = 1'b0,
    output wire         picture_valid,
    output wire [11:0]  picture_width,
    output wire [11:0]  picture_height
);
    localparam [9:0] MAX_W_10 = MAX_WIDTH[9:0];
    localparam [9:0] MAX_H_10 = MAX_HEIGHT[9:0];

    // Dual-clock ping-pong M20K line buffer: 2 banks x 128 beats (128 bits/beat).
    // clk_vid writes solely to wr_bank; machine_clk reads solely from !wr_bank
    // while wr_toggle != line_ack.
    (* ramstyle = "M20K, no_rw_check" *) reg [127:0] line_mem [0:255];
    reg [127:0] line_mem_q = 128'd0;
    assign line_data = line_mem_q;

    // --------------------------------------------------------- reset CDC
    (* preserve, dont_merge *) reg reset_source = 1'b1;
    always @(posedge machine_clk) reset_source <= reset;
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *) reg [1:0] vid_reset_sync = 2'b11;
    always @(posedge clk_vid) vid_reset_sync <= {vid_reset_sync[0], reset_source};
    wire vid_reset = vid_reset_sync[1];

    // ------------------------------------------------------- machine_clk ack CDC
    (* preserve, dont_merge *) reg rd_ack = 1'b0;
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *) reg [1:0] wr_ack_sync = 2'b00;

    // ---------------------------------------------------------- writer (clk_vid)
    reg        de_q = 1'b0;
    reg [9:0]  x = 10'd0, y = 10'd0, width_seen = 10'd0, lines = 10'd0;
    reg [13:0] gap = 14'd0;
    reg        wr_bank = 1'b0;
    reg [127:0] pack_word = 128'd0;

    reg        geom_valid = 1'b0;
    reg [9:0]  latched_w = 10'd0, latched_h = 10'd0;
    reg [6:0]  latched_beats = 7'd0;
    reg        saw_field = 1'b0;
    reg        prev_f1 = 1'b0;
    reg        latched_f1 = 1'b0;
    reg        latched_interlaced = 1'b0;
    reg        frame_bad = 1'b0;
    reg        saw_overflow = 1'b0;

    // Held line descriptor bundle + 1-bit toggle to machine_clk.
    reg        line_commit_pending = 1'b0;
    reg        line_commit_eof = 1'b0;
    reg [9:0]  line_commit_y = 10'd0;
    (* preserve, dont_merge *) reg        wr_toggle = 1'b0;
    (* preserve, dont_merge *) reg        desc_eof = 1'b0;
    (* preserve, dont_merge *) reg        desc_bank = 1'b0;
    (* preserve, dont_merge *) reg [9:0]  desc_y = 10'd0;
    (* preserve, dont_merge *) reg [9:0]  desc_w = 10'd0;
    (* preserve, dont_merge *) reg [9:0]  desc_h = 10'd0;
    (* preserve, dont_merge *) reg [6:0]  desc_beats = 7'd0;
    (* preserve, dont_merge *) reg        desc_interlaced = 1'b0;
    (* preserve, dont_merge *) reg        desc_field = 1'b0;

    wire [15:0] px16 = {vga_r[7:3], vga_g[7:2], vga_b[7:3]};
    wire        vblank_gap = (width_seen != 10'd0) && (gap > {3'd0, width_seen, 1'b0});
    wire        first_pixel = !de_q && vblank_gap;

    wire        next_geom_ok = (width_seen != 10'd0) && (lines != 10'd0) &&
                               (width_seen <= MAX_W_10) && (lines <= MAX_H_10) && !saw_overflow;
    wire [10:0] width_seen_p7 = {1'b0, width_seen} + 11'd7;
    wire [9:0]  eff_w = first_pixel ? (next_geom_ok ? width_seen : latched_w) : latched_w;
    wire [9:0]  eff_h = first_pixel ? (next_geom_ok ? lines : latched_h) : latched_h;
    wire        eff_geom_valid = geom_valid || (first_pixel && next_geom_ok);
    wire [9:0]  eff_x = (!de_q) ? 10'd0 : x;
    wire [9:0]  eff_y = first_pixel ? 10'd0 : y;
    wire        eff_bad = first_pixel ? !eff_geom_valid : frame_bad;

    wire [2:0]  pix_slot = eff_x[2:0];
    reg [127:0] next_pack;
    always @* begin
        next_pack = (pix_slot == 3'd0) ? 128'd0 : pack_word;
        next_pack[pix_slot * 16 +: 16] = px16;
    end

    wire wr_active_pixel = ce_pix && vga_de && !eff_bad && eff_geom_valid &&
                           (eff_x < eff_w) && (eff_y < eff_h);
    wire wr_full_beat = wr_active_pixel && (pix_slot == 3'd7);
    wire wr_partial_flush = ce_pix && !vga_de && de_q && geom_valid && !frame_bad &&
                            (y < latched_h) && (x == latched_w) && (x[2:0] != 3'd0) &&
                            (wr_toggle == wr_ack_sync[1]) && !line_commit_pending;

    always @(posedge clk_vid) begin
        if (vid_reset) begin
            wr_ack_sync <= 2'b00;
            de_q <= 1'b0;
            x <= 10'd0;
            y <= 10'd0;
            width_seen <= 10'd0;
            lines <= 10'd0;
            gap <= 14'd0;
            wr_bank <= 1'b0;
            pack_word <= 128'd0;
            geom_valid <= 1'b0;
            latched_w <= 10'd0;
            latched_h <= 10'd0;
            latched_beats <= 7'd0;
            saw_field <= 1'b0;
            prev_f1 <= 1'b0;
            latched_f1 <= 1'b0;
            latched_interlaced <= 1'b0;
            frame_bad <= 1'b0;
            saw_overflow <= 1'b0;
            line_commit_pending <= 1'b0;
            line_commit_eof <= 1'b0;
            line_commit_y <= 10'd0;
            wr_toggle <= 1'b0;
            desc_eof <= 1'b0;
            desc_bank <= 1'b0;
            desc_y <= 10'd0;
            desc_w <= 10'd0;
            desc_h <= 10'd0;
            desc_beats <= 7'd0;
            desc_interlaced <= 1'b0;
            desc_field <= 1'b0;
        end else begin
            wr_ack_sync <= {wr_ack_sync[0], rd_ack};

            // Commit the descriptor one clk_vid cycle after any partial-beat
            // M20K write completes, so line_mem is settled before wr_toggle flips.
            if (line_commit_pending) begin
                line_commit_pending <= 1'b0;
                desc_eof <= line_commit_eof;
                desc_bank <= wr_bank;
                desc_y <= line_commit_y;
                desc_w <= latched_w;
                desc_h <= latched_h;
                desc_beats <= latched_beats;
                desc_interlaced <= latched_interlaced;
                desc_field <= latched_f1;
                wr_toggle <= ~wr_toggle;
                wr_bank <= ~wr_bank;
            end

            if (ce_pix) begin
                de_q <= vga_de;
                if (vga_de) begin
                    gap <= 14'd0;
                    if (first_pixel) begin
                        latched_f1 <= vga_f1;
                        latched_interlaced <= saw_field && (vga_f1 != prev_f1);
                        prev_f1 <= vga_f1;
                        saw_field <= 1'b1;
                        if (next_geom_ok) begin
                            latched_w <= width_seen;
                            latched_h <= lines;
                            latched_beats <= width_seen_p7[9:3];
                            geom_valid <= 1'b1;
                        end
                        frame_bad <= !(next_geom_ok || geom_valid);
                        y <= 10'd0;
                        lines <= 10'd1;
                        saw_overflow <= 1'b0;
                        x <= 10'd1;
                        pack_word <= {112'd0, px16};
                    end else begin
                        if (!de_q) begin
                            lines <= (lines == 10'h3FF) ? 10'h3FF : (lines + 10'd1);
                            if (lines >= MAX_H_10) saw_overflow <= 1'b1;
                        end
                        if (eff_x < MAX_W_10) begin
                            pack_word <= next_pack;
                        end else begin
                            saw_overflow <= 1'b1;
                            frame_bad <= 1'b1;
                        end
                        x <= (eff_x == 10'h3FF) ? 10'h3FF : (eff_x + 10'd1);
                    end

                    if (wr_full_beat)
                        line_mem[{wr_bank, eff_x[9:3]}] <= next_pack;
                end else begin
                    if (de_q) begin
                        width_seen <= x;
                        y <= (y == 10'h3FF) ? 10'h3FF : (y + 10'd1);
                        if (geom_valid && !frame_bad && (y < latched_h)) begin
                            if (x != latched_w || (wr_toggle != wr_ack_sync[1]) || line_commit_pending) begin
                                frame_bad <= 1'b1;
                            end else begin
                                if (wr_partial_flush)
                                    line_mem[{wr_bank, x[9:3]}] <= pack_word;
                                line_commit_pending <= 1'b1;
                                line_commit_eof <= (y == (latched_h - 10'd1));
                                line_commit_y <= y;
                            end
                        end
                    end
                    if (gap != 14'h3FFF) gap <= gap + 14'd1;
                end
            end
        end
    end

    // ------------------------------------------------------ reader (machine_clk)
    localparam [1:0]
        RD_IDLE   = 2'd0,
        RD_PRIME  = 2'd1,
        RD_STREAM = 2'd2,
        RD_EOF    = 2'd3;

    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *) reg [1:0] rd_toggle_sync = 2'b00;
    reg [1:0] rd_state = RD_IDLE;
    reg       rd_eof = 1'b0;
    reg       rd_bank = 1'b0;
    reg [9:0] rd_y = 10'd0;
    reg [9:0] rd_w = 10'd0, rd_h = 10'd0;
    reg [6:0] rd_beats = 7'd0;
    (* preserve, dont_merge *) reg rd_interlaced = 1'b0;
    (* preserve, dont_merge *) reg rd_field = 1'b0;
    reg [6:0] rd_fetch_beat = 7'd0;
    reg [6:0] rd_out_beat = 7'd0;

    // Transport picture diagnostics held in machine_clk.
    reg        pic_valid_r = 1'b0;
    (* preserve, dont_merge *) reg [9:0] pic_w_r = 10'd0;
    (* preserve, dont_merge *) reg [9:0] pic_h_r = 10'd0;
    reg        pic_pending_update = 1'b0;
    reg [2:0]  pic_gap_cnt = 3'd0;
    reg [9:0]  pic_next_w = 10'd0, pic_next_h = 10'd0;
    assign picture_valid = pic_valid_r;
    assign picture_width = {2'd0, pic_w_r};
    assign picture_height = {2'd0, pic_h_r};

    wire [7:0] mem_rd_addr = {rd_bank, rd_fetch_beat};
    always @(posedge machine_clk) begin
        line_mem_q <= line_mem[mem_rd_addr];
    end

    always @(posedge machine_clk) begin
        if (reset) begin
            rd_toggle_sync <= 2'b00;
            rd_state <= RD_IDLE;
            rd_ack <= 1'b0;
            rd_eof <= 1'b0;
            rd_bank <= 1'b0;
            rd_y <= 10'd0;
            rd_w <= 10'd0;
            rd_h <= 10'd0;
            rd_beats <= 7'd0;
            rd_interlaced <= 1'b0;
            rd_field <= 1'b0;
            rd_fetch_beat <= 7'd0;
            rd_out_beat <= 7'd0;
            line_we <= 1'b0;
            line_y <= 10'd0;
            line_beat <= 7'd0;
            frame_done <= 1'b0;
            frame_width <= 10'd0;
            frame_height <= 10'd0;
            frame_beats <= 7'd0;
            frame_interlaced <= 1'b0;
            frame_field <= 1'b0;
            pic_valid_r <= 1'b0;
            pic_w_r <= 10'd0;
            pic_h_r <= 10'd0;
            pic_pending_update <= 1'b0;
            pic_gap_cnt <= 3'd0;
            pic_next_w <= 10'd0;
            pic_next_h <= 10'd0;
        end else begin
            rd_toggle_sync <= {rd_toggle_sync[0], wr_toggle};
            line_we <= 1'b0;
            frame_done <= 1'b0;

            if (pic_pending_update) begin
                if (pic_gap_cnt != 3'd0) begin
                    pic_gap_cnt <= pic_gap_cnt - 3'd1;
                end else begin
                    pic_w_r <= pic_next_w;
                    pic_h_r <= pic_next_h;
                    pic_valid_r <= 1'b1;
                    pic_pending_update <= 1'b0;
                end
            end

            case (rd_state)
                RD_IDLE: begin
                    if (rd_toggle_sync[1] != rd_ack) begin
                        rd_eof <= desc_eof;
                        rd_bank <= desc_bank;
                        rd_y <= desc_y;
                        rd_w <= desc_w;
                        rd_h <= desc_h;
                        rd_beats <= desc_beats;
                        rd_interlaced <= desc_interlaced;
                        rd_field <= desc_field;
                        rd_fetch_beat <= 7'd0;
                        rd_out_beat <= 7'd0;
                        rd_state <= RD_PRIME;
                    end
                end

                RD_PRIME: begin
                    // line_mem[{rd_bank, 7'd0}] is latched into line_mem_q at
                    // the posedge ending RD_PRIME; emit beat 0 on the next cycle.
                    rd_fetch_beat <= 7'd1;
                    frame_width <= rd_w;
                    frame_height <= rd_h;
                    frame_beats <= rd_beats;
                    frame_interlaced <= rd_interlaced;
                    frame_field <= rd_field;
                    line_y <= rd_y;
                    line_beat <= 7'd0;
                    line_we <= (rd_beats != 7'd0);
                    rd_out_beat <= 7'd0;
                    rd_state <= (rd_beats == 7'd0) ? RD_EOF : RD_STREAM;

                    // Launch picture size updates from the registered rd_* FFs
                    // so desc_* CDC payloads only feed the rd_* capture stage.
                    if (rd_y == 10'd0) begin
                        if (!pic_valid_r && !pic_pending_update) begin
                            pic_w_r <= rd_w;
                            pic_h_r <= rd_h;
                            pic_valid_r <= 1'b1;
                        end else if (pic_w_r != rd_w || pic_h_r != rd_h) begin
                            pic_valid_r <= 1'b0;
                            pic_next_w <= rd_w;
                            pic_next_h <= rd_h;
                            pic_gap_cnt <= 3'd4;
                            pic_pending_update <= 1'b1;
                        end
                    end
                end

                RD_STREAM: begin
                    if (rd_out_beat + 7'd1 < rd_beats) begin
                        line_we <= 1'b1;
                        line_y <= rd_y;
                        line_beat <= rd_out_beat + 7'd1;
                        rd_out_beat <= rd_out_beat + 7'd1;
                        rd_fetch_beat <= rd_fetch_beat + 7'd1;
                    end else if (rd_eof) begin
                        rd_state <= RD_EOF;
                    end else begin
                        rd_ack <= ~rd_ack;
                        rd_state <= RD_IDLE;
                    end
                end

                RD_EOF: begin
                    frame_done <= rd_eof;
                    rd_ack <= ~rd_ack;
                    rd_state <= RD_IDLE;
                end

                default: rd_state <= RD_IDLE;
            endcase
        end
    end
endmodule

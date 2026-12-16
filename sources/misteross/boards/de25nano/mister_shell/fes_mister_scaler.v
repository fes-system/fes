// SPDX-License-Identifier: GPL-3.0-or-later
// fes.mister-shell 1.0 video: a core's native picture shown in 1280x720p60.
//
// Writer (CLK_VIDEO): every CE_PIXEL with VGA_DE stores one RGB565 pixel at
// the next address of a linear frame store, so a frame of any shape packs
// width x height words. A frame starts at the first active pixel after a gap
// longer than two line widths (vertical blanking), so sync polarity and
// porch layout never matter. A frame larger than MAX_PIXELS, wider than 1280
// or taller than 720 is not published, and the last good geometry stays.
//
// Reader (pixel_clk): the standard 1650x750 raster the board's other cores
// use. Each source line is repeated by the largest integer that fits 720;
// the width follows VIDEO_ARX:VIDEO_ARY (a zero ratio fills the width; with
// bit 12 set they are the picture's explicit width and height), never
// narrower than the source, and the picture is centred. One store, no
// buffering: a frame that changes while it is shown can tear.
module fes_mister_scaler #(
    parameter integer MAX_PIXELS = 131072,
    parameter integer ADDR_BITS = 17
) (
    input  wire        clk_vid,
    input  wire        ce_pix,
    input  wire        vga_de,
    input  wire [7:0]  vga_r, vga_g, vga_b,
    input  wire [12:0] video_arx, video_ary,
    input  wire        pixel_clk,
    input  wire        pixel_reset_n,
    input  wire        sync_en,
    input  wire        sync_vs_fall,
    output reg  [7:0]  red = 8'd0, green = 8'd0, blue = 8'd0,
    output reg         de = 1'b0, hsync = 1'b0, vsync = 1'b0,
    // Diagnostics, pixel_clk domain: the geometry being shown.
    output wire        picture_valid,
    output wire [11:0] picture_width, picture_height
);
    localparam [10:0] H_ACTIVE = 11'd1280, H_FRONT = 11'd110, H_SYNC = 11'd40, H_TOTAL = 11'd1650;
    localparam [9:0]  V_ACTIVE = 10'd720,  V_FRONT = 10'd5,   V_SYNC = 10'd5,  V_TOTAL = 10'd750;
    localparam [ADDR_BITS:0] CAPACITY = MAX_PIXELS;

    (* ramstyle = "M20K, no_rw_check" *) reg [15:0] store [0:MAX_PIXELS-1];

    // ---------------------------------------------------------- writer (core)
    reg de_q = 1'b0;
    reg [11:0] x = 12'd0, width_seen = 12'd0, lines = 12'd0;
    reg [13:0] gap = 14'd0;
    reg [ADDR_BITS:0] waddr = {(ADDR_BITS+1){1'b0}};
    reg overflow = 1'b0;
    // Published geometry: one held word and a toggle.
    (* preserve, dont_merge *) reg [11:0] pub_width = 12'd0, pub_height = 12'd0;
    (* preserve, dont_merge *) reg [25:0] pub_aspect = 26'd0;
    (* preserve, dont_merge *) reg pub_toggle = 1'b0;
    wire first_pixel = !de_q && gap > {1'b0, width_seen, 1'b0};
    wire fits = width_seen != 12'd0 && lines != 12'd0 && width_seen <= 12'd1280 && lines <= 12'd720 &&
                !overflow;
    wire [ADDR_BITS:0] target = first_pixel ? {(ADDR_BITS+1){1'b0}} : waddr;
    always @(posedge clk_vid) begin
        if (ce_pix) begin
            de_q <= vga_de;
            if (vga_de) begin
                gap <= 14'd0;
                x <= (de_q ? x : 12'd0) + 12'd1;
                if (first_pixel) begin
                    if (fits) begin
                        pub_width <= width_seen;
                        pub_height <= lines;
                        pub_aspect <= {video_arx, video_ary};
                        pub_toggle <= ~pub_toggle;
                    end
                    lines <= 12'd1;
                    overflow <= 1'b0;
                end else if (!de_q) begin
                    lines <= lines + 12'd1;
                end
                if (target < CAPACITY) begin
                    store[target[ADDR_BITS-1:0]] <= {vga_r[7:3], vga_g[7:2], vga_b[7:3]};
                    waddr <= target + 1'b1;
                end else begin
                    overflow <= 1'b1;
                end
            end else begin
                if (de_q) width_seen <= x;
                if (gap != 14'h3fff) gap <= gap + 14'd1;
            end
        end
    end

    // --------------------------------------------------------- reader (HDMI)
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *) reg [2:0] pub_sync = 3'd0;
    reg pub_seen = 1'b0;
    // The writer holds a published word for a whole source frame after its
    // toggle moves, so the reader copies it as soon as the toggle arrives and
    // applies it at its own next frame boundary.
    reg [11:0] next_w = 12'd0, next_h = 12'd0;
    reg [25:0] next_aspect = 26'd0;
    reg pending = 1'b0;
    reg [2:0] settle = 3'd0;
    reg [11:0] src_w = 12'd0, src_h = 12'd0;
    reg [12:0] ar_x = 13'd0, ar_y = 13'd0;
    reg valid = 1'b0;
    assign picture_valid = valid;
    assign picture_width = src_w;
    assign picture_height = src_h;
    // Geometry derived once per change, during vertical blanking.
    reg [3:0] scale = 4'd0;          // output lines per source line, 1..15
    reg [10:0] pic_w = 11'd0, left = 11'd0;
    reg [9:0] pic_h = 10'd0, top = 10'd0;
    reg [2:0] step = 3'd0;
    reg [23:0] num = 24'd0;
    reg [12:0] den = 13'd0, rem = 13'd0;
    reg [23:0] quo = 24'd0;
    reg [4:0] bit_index = 5'd0;
    reg computing = 1'b0;
    wire [13:0] shifted = {rem, num[bit_index]};
    // VIDEO_ARX[12] or VIDEO_ARY[12]: [11:0] are the picture's size, not a ratio.
    wire explicit = ar_x[12] | ar_y[12];

    reg [10:0] h = 11'd0;
    reg [9:0] v = 10'd0;
    reg [11:0] col = 12'd0, acc = 12'd0;
    reg [3:0] sub_y = 4'd0;
    reg [ADDR_BITS-1:0] row_base = {ADDR_BITS{1'b0}}, raddr = {ADDR_BITS{1'b0}};
    reg [15:0] rdata = 16'd0, rdata_q = 16'd0;

    wire line_end = h == H_TOTAL - 1'b1;
    wire frame_end = line_end && v == V_TOTAL - 1'b1;
    wire [9:0] v_next = frame_end ? 10'd0 : v + 10'd1;
    wire in_rows = valid && v >= top && v < top + pic_h;
    wire in_cols = h >= left && h < left + pic_w;
    // Stage 0 picks the address; the store answers two clocks later.
    reg [2:0] pic_pipe = 3'd0, de_pipe = 3'd0, hs_pipe = 3'd0, vs_pipe = 3'd0;

    always @(posedge pixel_clk) begin
        rdata <= store[raddr];
        rdata_q <= rdata;
    end

    always @(posedge pixel_clk) begin
        if (!pixel_reset_n) begin
            pub_sync <= 3'd0;
            pub_seen <= 1'b0;
            pending <= 1'b0;
            valid <= 1'b0;
            computing <= 1'b0;
            h <= 11'd0;
            v <= 10'd0;
            pic_pipe <= 3'd0;
            de_pipe <= 3'd0;
            hs_pipe <= 3'd0;
            vs_pipe <= 3'd0;
        end else begin
            pub_sync <= {pub_sync[1:0], pub_toggle};
            if (sync_en && sync_vs_fall) begin
                // Four pipeline stages delay (h, v) -> outputs while scanout_video
                // is already at (1, 730); loading (5, 730) aligns them at (5, 730).
                h <= 11'd5;
                v <= 10'd730;
                pic_pipe <= 3'd0;
                de_pipe <= 3'd0;
                hs_pipe <= 3'd0;
                vs_pipe <= 3'd0;
                red <= 8'd0;
                green <= 8'd0;
                blue <= 8'd0;
                de <= 1'b0;
                hsync <= 1'b0;
                vsync <= 1'b0;
            end else begin
                h <= line_end ? 11'd0 : h + 11'd1;
                if (line_end) v <= v_next;

            // A changed geometry is taken at a frame boundary; the picture
            // stays black until it is derived, a few hundred clocks later.
            // picture_valid falls first and the geometry outputs move only
            // eight clocks after, so a reader that samples them while its
            // synchronized copy of picture_valid is high never sees them move.
            if (frame_end && !computing && pending) begin
                pending <= 1'b0;
                if (!valid || {next_w, next_h, next_aspect} != {src_w, src_h, ar_x, ar_y}) begin
                    valid <= 1'b0;
                    computing <= 1'b1;
                    settle <= 3'd0;
                    step <= 3'd7;
                end
            end else if (computing) begin
                case (step)
                3'd7: begin
                    settle <= settle + 3'd1;
                    if (settle == 3'd7) begin
                        src_w <= next_w;
                        src_h <= next_h;
                        {ar_x, ar_y} <= next_aspect;
                        step <= 3'd0;
                    end
                end
                3'd0: begin   // scale = target height / src_h, by subtraction
                    // VIDEO_ARY[12] makes [11:0] an explicit picture height
                    // (zero is the full 720); else the height is all 720 lines.
                    num <= explicit && ar_y[11:0] != 12'd0 && ar_y[11:0] < 12'd720 ?
                        {12'd0, ar_y[11:0]} : 24'd720;
                    scale <= 4'd0;
                    step <= 3'd1;
                end
                3'd1: begin
                    if (num >= {12'd0, src_h} && scale != 4'd15) begin
                        num <= num - {12'd0, src_h};
                        scale <= scale + 4'd1;
                    end else begin
                        // A picture shorter than its source still shows each line once.
                        if (scale == 4'd0) scale <= 4'd1;
                        pic_h <= src_h[9:0] * {6'd0, scale == 4'd0 ? 4'd1 : scale};
                        step <= 3'd2;
                    end
                end
                3'd2: begin   // width = pic_h * arx / ary
                    // An explicit width (VIDEO_ARX[12]) is used as it is, zero
                    // meaning the full 1280; so is a zero ratio, upstream's full screen.
                    if (explicit || ar_x == 13'd0 || ar_y == 13'd0) begin
                        num <= explicit && ar_x[11:0] != 12'd0 ? {12'd0, ar_x[11:0]} : 24'd1280;
                        den <= 13'd1;
                    end else begin
                        num <= {14'd0, pic_h} * {11'd0, ar_x};
                        den <= ar_y;
                    end
                    quo <= 24'd0;
                    rem <= 13'd0;
                    bit_index <= 5'd23;
                    step <= 3'd3;
                end
                3'd3: begin   // restoring division, one numerator bit a clock
                    if (shifted >= {1'b0, den}) begin
                        rem <= shifted[12:0] - den;
                        quo[bit_index] <= 1'b1;
                    end else begin
                        rem <= shifted[12:0];
                    end
                    if (bit_index == 5'd0) step <= 3'd4;
                    else bit_index <= bit_index - 5'd1;
                end
                3'd4: begin
                    pic_w <= quo > 24'd1280 ? 11'd1280 :
                             quo < {12'd0, src_w} ? src_w[10:0] : quo[10:0];
                    step <= 3'd5;
                end
                3'd5: begin
                    left <= (H_ACTIVE - pic_w) >> 1;
                    top <= (V_ACTIVE - pic_h) >> 1;
                    valid <= 1'b1;
                    computing <= 1'b0;
                end
                default: computing <= 1'b0;
                endcase
            end
            if (pub_sync[2] != pub_seen) begin
                pub_seen <= pub_sync[2];
                next_w <= pub_width;
                next_h <= pub_height;
                next_aspect <= pub_aspect;
                pending <= 1'b1;
            end

            // Source row: each one repeats on `scale` output lines.
            if (line_end) begin
                if (v_next == top) begin
                    sub_y <= 4'd0;
                    row_base <= {ADDR_BITS{1'b0}};
                end else if (v_next > top && v_next < top + pic_h) begin
                    if (sub_y == scale - 4'd1) begin
                        sub_y <= 4'd0;
                        row_base <= row_base + {{(ADDR_BITS-12){1'b0}}, src_w};
                    end else sub_y <= sub_y + 4'd1;
                end
            end

            // Source column: a DDA that steps src_w columns over pic_w pixels
            // (pic_w >= src_w, so at most one step a pixel).
            if (!in_cols) begin
                col <= 12'd0;
                acc <= 12'd0;
            end else if (acc + src_w >= {1'b0, pic_w}) begin
                acc <= acc + src_w - {1'b0, pic_w};
                col <= col + 12'd1;
            end else begin
                acc <= acc + src_w;
            end
            raddr <= row_base + {{(ADDR_BITS-12){1'b0}}, col};

            pic_pipe <= {pic_pipe[1:0], in_rows && in_cols};
            de_pipe <= {de_pipe[1:0], h < H_ACTIVE && v < V_ACTIVE};
            hs_pipe <= {hs_pipe[1:0], h >= H_ACTIVE + H_FRONT && h < H_ACTIVE + H_FRONT + H_SYNC};
            vs_pipe <= {vs_pipe[1:0], v >= V_ACTIVE + V_FRONT && v < V_ACTIVE + V_FRONT + V_SYNC};
            red   <= pic_pipe[2] ? {rdata_q[15:11], rdata_q[15:13]} : 8'd0;
            green <= pic_pipe[2] ? {rdata_q[10:5], rdata_q[10:9]} : 8'd0;
            blue  <= pic_pipe[2] ? {rdata_q[4:0], rdata_q[4:2]} : 8'd0;
            de    <= de_pipe[2];
            hsync <= hs_pipe[2];
            vsync <= vs_pipe[2];
            end
        end
    end
endmodule

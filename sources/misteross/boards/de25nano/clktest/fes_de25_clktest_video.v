// SPDX-License-Identifier: GPL-2.0-or-later
// 320x240 status raster (shown 3x in 720p via fes_de25_session_display)
// comparing Cascaded IOPLL vs IOPLL+DPS fractional clock synthesis live.
// Uses only glyphs present in ram_font.v (0-9, A-I, K-P, R-Z, /, -, space).
module fes_de25_clktest_video (
    input  wire        clk_sys,
    input  wire        reset_n,
    input  wire        pixel_clk,
    input  wire        sync_en,
    input  wire        sync_vs_fall,
    input  wire [31:0] base_hz,
    input  wire [31:0] cascade_hz,
    input  wire [31:0] dps_hz,
    input  wire [31:0] dps_steps,
    input  wire        base_alive,
    input  wire        casc_alive,
    input  wire        dps_alive,
    input  wire        casc_pass,
    input  wire        casc_fail,
    input  wire        dps_pass,
    input  wire        dps_fail,
    input  wire        pll1_lock,
    input  wire        casc_lock,
    input  wire        hvio_init,
    input  wire        dps_overrun,
    input  wire        dps_en,
    output wire [27:0] video
);
    // -------------------------------------------------------------------------
    // clk_sys: Binary -> 8-digit BCD conversion + toggle-held 128-bit CDC
    // -------------------------------------------------------------------------
    (* preserve, dont_merge *) reg [127:0] snap_payload = 128'd0;
    (* preserve, dont_merge *) reg         snap_toggle_sys = 1'b0;
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)
    reg [1:0] ack_sync = 2'b00;
    reg       ack_prev = 1'b0;
    reg       inflight = 1'b0;

    reg [1:0]  conv_state = 2'd0;
    reg [1:0]  conv_sel   = 2'd0;
    reg [4:0]  conv_bit   = 5'd0;
    reg [31:0] conv_bin   = 32'd0;
    reg [31:0] conv_bcd   = 32'd0;
    reg [31:0] bcd_words [0:3];
    reg        stage_toggle = 1'b0;

    function [31:0] dabble_step;
        input [31:0] bcd;
        input        next_bit;
        reg [31:0] adj;
        begin
            adj[3:0]   = (bcd[3:0]   >= 4'd5) ? (bcd[3:0]   + 4'd3) : bcd[3:0];
            adj[7:4]   = (bcd[7:4]   >= 4'd5) ? (bcd[7:4]   + 4'd3) : bcd[7:4];
            adj[11:8]  = (bcd[11:8]  >= 4'd5) ? (bcd[11:8]  + 4'd3) : bcd[11:8];
            adj[15:12] = (bcd[15:12] >= 4'd5) ? (bcd[15:12] + 4'd3) : bcd[15:12];
            adj[19:16] = (bcd[19:16] >= 4'd5) ? (bcd[19:16] + 4'd3) : bcd[19:16];
            adj[23:20] = (bcd[23:20] >= 4'd5) ? (bcd[23:20] + 4'd3) : bcd[23:20];
            adj[27:24] = (bcd[27:24] >= 4'd5) ? (bcd[27:24] + 4'd3) : bcd[27:24];
            adj[31:28] = (bcd[31:28] >= 4'd5) ? (bcd[31:28] + 4'd3) : bcd[31:28];
            dabble_step = {adj[30:0], next_bit};
        end
    endfunction

    always @(posedge clk_sys or negedge reset_n) begin
        if (!reset_n) begin
            ack_sync        <= 2'b00;
            ack_prev        <= 1'b0;
            inflight        <= 1'b0;
            snap_payload    <= 128'd0;
            snap_toggle_sys <= 1'b0;
            conv_state      <= 2'd0;
            conv_sel        <= 2'd0;
            conv_bit        <= 5'd0;
            conv_bin        <= 32'd0;
            conv_bcd        <= 32'd0;
            stage_toggle    <= 1'b0;
            bcd_words[0]    <= 32'd0;
            bcd_words[1]    <= 32'd0;
            bcd_words[2]    <= 32'd0;
            bcd_words[3]    <= 32'd0;
        end else begin
            ack_sync <= {ack_sync[0], snap_ack_px};
            if (ack_sync[1] != ack_prev) begin
                ack_prev <= ack_sync[1];
                inflight <= 1'b0;
            end
            if (stage_toggle) begin
                stage_toggle    <= 1'b0;
                snap_toggle_sys <= ~snap_toggle_sys;
                inflight        <= 1'b1;
            end

            case (conv_state)
                2'd0: begin
                    conv_sel   <= 2'd0;
                    conv_bin   <= base_hz;
                    conv_bcd   <= 32'd0;
                    conv_bit   <= 5'd31;
                    conv_state <= 2'd1;
                end
                2'd1: begin
                    conv_bcd <= dabble_step(conv_bcd, conv_bin[31]);
                    conv_bin <= {conv_bin[30:0], 1'b0};
                    if (conv_bit == 5'd0) begin
                        bcd_words[conv_sel] <= dabble_step(conv_bcd, conv_bin[31]);
                        if (conv_sel == 2'd3) begin
                            conv_state <= 2'd2;
                        end else begin
                            conv_sel <= conv_sel + 2'd1;
                            conv_bcd <= 32'd0;
                            conv_bit <= 5'd31;
                            case (conv_sel)
                                2'd0: conv_bin <= cascade_hz;
                                2'd1: conv_bin <= dps_hz;
                                default: conv_bin <= dps_steps;
                            endcase
                        end
                    end else begin
                        conv_bit <= conv_bit - 5'd1;
                    end
                end
                2'd2: begin
                    if (!inflight && !stage_toggle) begin
                        snap_payload <= {bcd_words[3], bcd_words[2], bcd_words[1], bcd_words[0]};
                        stage_toggle <= 1'b1;
                        conv_state   <= 2'd0;
                    end
                end
                default: conv_state <= 2'd0;
            endcase
        end
    end

    // Independent registered single-bit status sources.
    (* preserve, dont_merge *) reg base_alive_src = 1'b0;
    (* preserve, dont_merge *) reg casc_alive_src = 1'b0;
    (* preserve, dont_merge *) reg dps_alive_src  = 1'b0;
    (* preserve, dont_merge *) reg casc_pass_src  = 1'b0;
    (* preserve, dont_merge *) reg casc_fail_src  = 1'b0;
    (* preserve, dont_merge *) reg dps_pass_src   = 1'b0;
    (* preserve, dont_merge *) reg dps_fail_src   = 1'b0;
    (* preserve, dont_merge *) reg pll1_lock_src  = 1'b0;
    (* preserve, dont_merge *) reg casc_lock_src  = 1'b0;
    (* preserve, dont_merge *) reg hvio_init_src  = 1'b0;
    (* preserve, dont_merge *) reg dps_over_src   = 1'b0;
    (* preserve, dont_merge *) reg dps_en_src     = 1'b0;

    always @(posedge clk_sys) begin
        base_alive_src <= base_alive;
        casc_alive_src <= casc_alive;
        dps_alive_src  <= dps_alive;
        casc_pass_src  <= casc_pass;
        casc_fail_src  <= casc_fail;
        dps_pass_src   <= dps_pass;
        dps_fail_src   <= dps_fail;
        pll1_lock_src  <= pll1_lock;
        casc_lock_src  <= casc_lock;
        hvio_init_src  <= hvio_init;
        dps_over_src   <= dps_overrun;
        dps_en_src     <= dps_en;
    end

    // -------------------------------------------------------------------------
    // pixel_clk: synchronizers + 720p text & status-box renderer
    // -------------------------------------------------------------------------
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)
    reg [1:0] snap_toggle_sync = 2'b00;
    reg       snap_toggle_prev = 1'b0;
    reg       ack_stage_px     = 1'b0;
    (* preserve, dont_merge *) reg snap_ack_px = 1'b0;
    reg [127:0] px_bcd = 128'd0;

    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)
    reg [1:0] base_alive_sync = 0, casc_alive_sync = 0, dps_alive_sync = 0,
              casc_pass_sync = 0, casc_fail_sync = 0, dps_pass_sync = 0,
              dps_fail_sync = 0, pll1_lock_sync = 0, casc_lock_sync = 0,
              hvio_init_sync = 0, dps_over_sync = 0, dps_en_sync = 0;

    always @(posedge pixel_clk) begin
        snap_toggle_sync <= {snap_toggle_sync[0], snap_toggle_sys};
        if (snap_toggle_sync[1] != snap_toggle_prev) begin
            px_bcd           <= snap_payload;
            snap_toggle_prev <= snap_toggle_sync[1];
            ack_stage_px     <= 1'b1;
        end else begin
            ack_stage_px <= 1'b0;
        end
        if (ack_stage_px)
            snap_ack_px <= ~snap_ack_px;

        base_alive_sync <= {base_alive_sync[0], base_alive_src};
        casc_alive_sync <= {casc_alive_sync[0], casc_alive_src};
        dps_alive_sync  <= {dps_alive_sync[0],  dps_alive_src};
        casc_pass_sync  <= {casc_pass_sync[0],  casc_pass_src};
        casc_fail_sync  <= {casc_fail_sync[0],  casc_fail_src};
        dps_pass_sync   <= {dps_pass_sync[0],   dps_pass_src};
        dps_fail_sync   <= {dps_fail_sync[0],   dps_fail_src};
        pll1_lock_sync  <= {pll1_lock_sync[0],  pll1_lock_src};
        casc_lock_sync  <= {casc_lock_sync[0],  casc_lock_src};
        hvio_init_sync  <= {hvio_init_sync[0],  hvio_init_src};
        dps_over_sync   <= {dps_over_sync[0],   dps_over_src};
        dps_en_sync     <= {dps_en_sync[0],     dps_en_src};
    end

    // Priority: FAIL > PASS > WAIT (0=WAIT, 1=PASS, 2=FAIL, 3=OFF)
    wire [1:0] casc_status = casc_fail_sync[1] ? 2'd2 :
                             casc_pass_sync[1] ? 2'd1 : 2'd0;
    wire [1:0] dps_status  = !dps_en_sync[1]   ? 2'd3 :
                             dps_fail_sync[1]  ? 2'd2 :
                             dps_pass_sync[1]  ? 2'd1 : 2'd0;

    function [63:0] bcd_ascii8;
        input [31:0] bcd;
        begin
            bcd_ascii8 = {
                4'h3, bcd[31:28],
                4'h3, bcd[27:24],
                4'h3, bcd[23:20],
                4'h3, bcd[19:16],
                4'h3, bcd[15:12],
                4'h3, bcd[11:8],
                4'h3, bcd[7:4],
                4'h3, bcd[3:0]
            };
        end
    endfunction

    function [7:0] bit_ascii;
        input flag;
        begin
            bit_ascii = flag ? "1" : "0";
        end
    endfunction

    wire [63:0] str_base  = base_alive_sync[1] ? bcd_ascii8(px_bcd[31:0])   : "--------";
    wire [63:0] str_casc  = casc_alive_sync[1] ? bcd_ascii8(px_bcd[63:32])  : "--------";
    wire [63:0] str_dps   = dps_alive_sync[1]  ? bcd_ascii8(px_bcd[95:64])  : "--------";
    wire [63:0] str_steps = bcd_ascii8(px_bcd[127:96]);

    localparam [10:0] H_ACTIVE = 11'd1280;
    localparam [10:0] H_FRONT  = 11'd110;
    localparam [10:0] H_SYNC   = 11'd40;
    localparam [10:0] H_TOTAL  = 11'd1650;
    localparam [9:0]  V_ACTIVE = 10'd720;
    localparam [9:0]  V_FRONT  = 10'd5;
    localparam [9:0]  V_SYNC   = 10'd5;
    localparam [9:0]  V_TOTAL  = 10'd750;
    localparam [10:0] PLAYFIELD_LEFT  = 11'd160;
    localparam [10:0] PLAYFIELD_RIGHT = 11'd1120;

    reg [10:0] h = 11'd0;
    reg [9:0]  v = 10'd0;
    reg [9:0]  x = 10'd0;
    reg [9:0]  y = 10'd0;
    reg [1:0]  sub_x = 2'd0;
    reg [1:0]  sub_y = 2'd0;

    always @(posedge pixel_clk) begin
        if (sync_en && sync_vs_fall) begin
            h     <= 11'd1;
            v     <= 10'd730;
            x     <= 10'd0;
            sub_x <= 2'd0;
            y     <= 10'd0;
            sub_y <= 2'd0;
        end else if (h == H_TOTAL - 1'b1) begin
            h     <= 11'd0;
            x     <= 10'd0;
            sub_x <= 2'd0;
            if (v == V_TOTAL - 1'b1) begin
                v     <= 10'd0;
                y     <= 10'd0;
                sub_y <= 2'd0;
            end else begin
                v <= v + 1'b1;
                if (v >= V_ACTIVE - 1'b1) begin
                    y     <= 10'd0;
                    sub_y <= 2'd0;
                end else if (sub_y == 2'd2) begin
                    sub_y <= 2'd0;
                    y     <= y + 1'b1;
                end else begin
                    sub_y <= sub_y + 1'b1;
                end
            end
        end else begin
            h <= h + 1'b1;
            if (h >= PLAYFIELD_LEFT && h < PLAYFIELD_RIGHT - 1'b1) begin
                if (sub_x == 2'd2) begin
                    sub_x <= 2'd0;
                    x     <= x + 1'b1;
                end else begin
                    sub_x <= sub_x + 1'b1;
                end
            end else begin
                x     <= 10'd0;
                sub_x <= 2'd0;
            end
        end
    end

    wire de = (h < H_ACTIVE) && (v < V_ACTIVE);
    wire hs = (h >= H_ACTIVE + H_FRONT) && (h < H_ACTIVE + H_FRONT + H_SYNC);
    wire vs = (v >= V_ACTIVE + V_FRONT) && (v < V_ACTIVE + V_FRONT + V_SYNC);
    wire active = de && (h >= PLAYFIELD_LEFT) && (h < PLAYFIELD_RIGHT);
    reg [7:0] r, g, b;
    wire [7:0] red   = active ? r : 8'h00;
    wire [7:0] green = active ? g : 8'h00;
    wire [7:0] blue  = active ? b : 8'h00;
    assign video = {1'b1, vs, hs, de, red, green, blue};

    reg [191:0] line;
    wire [4:0] column = (x - 10'd16) >> 3;
    wire [2:0] row = y[2:0];
    wire [7:0] ch = column < 24 ? line[(23-column)*8 +: 8] : 8'd0;
    wire [7:0] glyph;
    ram_font font (.ch(ch), .row(row), .pixels(glyph));

    wire text_band = (y >= 24  && y < 32)  || (y >= 56  && y < 64)  ||
                     (y >= 88  && y < 96)  || (y >= 120 && y < 128) ||
                     (y >= 152 && y < 160) || (y >= 184 && y < 192) ||
                     (y >= 216 && y < 224);
    wire ink = x >= 16 && x < 208 && text_band && glyph[7-x[2:0]];

    reg [31:0] casc_word, dps_word;
    always @* begin
        case (casc_status)
            2'd1:    casc_word = "PASS";
            2'd2:    casc_word = "FAIL";
            default: casc_word = "WAIT";
        endcase
        case (dps_status)
            2'd1:    dps_word = "PASS";
            2'd2:    dps_word = "FAIL";
            2'd3:    dps_word = "OFF ";
            default: dps_word = "WAIT";
        endcase

        line = "                        ";
        if (y >= 24 && y < 32)
            line = "DE25 CLOCK TEST         ";
        else if (y >= 56 && y < 64)
            line = "TARGET  12288000 HZ     ";
        else if (y >= 88 && y < 96)
            line = {"BASE    ", str_base, " HZ     "};
        else if (y >= 120 && y < 128)
            line = {"CASCADE ", str_casc, " ", casc_word, "   "};
        else if (y >= 152 && y < 160)
            line = {"DPS     ", str_dps,  " ", dps_word,  "   "};
        else if (y >= 184 && y < 192)
            line = {"STEPS   ", str_steps, "        "};
        else if (y >= 216 && y < 224)
            line = {"LOCK P", bit_ascii(pll1_lock_sync[1]),
                    " C", bit_ascii(casc_lock_sync[1]),
                    " H", bit_ascii(hvio_init_sync[1]),
                    " O", bit_ascii(dps_over_sync[1]),
                    " E", bit_ascii(dps_en_sync[1]),
                    "     "};

        r = 8'd0; g = 8'd0; b = 8'd0;
        if (ink) begin
            r = 8'hFF; g = 8'hFF; b = 8'hFF;
        end
        // Fixed identity swatch (same convention as ramtest_video)
        if (x >= 256 && x < 296 && y >= 24 && y < 32) begin r = 8'hD0; g = 8'h20; b = 8'hD0; end
        if (x >= 256 && x < 296 && y >= 32 && y < 40) begin r = 8'h20; g = 8'hD0; b = 8'hD0; end
        // BASE reference indicator
        if (x >= 256 && x < 296 && y >= 82 && y < 102) begin
            if (base_alive_sync[1]) begin r = 8'h40; g = 8'hC0; b = 8'hE0; end
            else                    begin r = 8'h20; g = 8'h20; b = 8'hE0; end
        end
        // CASCADE pass/fail/wait box
        if (x >= 256 && x < 296 && y >= 114 && y < 134) begin
            case (casc_status)
                2'd1:    begin r = 8'h00; g = 8'hE0; b = 8'h00; end
                2'd2:    begin r = 8'hE0; g = 8'h00; b = 8'h00; end
                default: begin r = 8'h20; g = 8'h20; b = 8'hE0; end
            endcase
        end
        // DPS pass/fail/wait/off box
        if (x >= 256 && x < 296 && y >= 146 && y < 166) begin
            case (dps_status)
                2'd1:    begin r = 8'h00; g = 8'hE0; b = 8'h00; end
                2'd2:    begin r = 8'hE0; g = 8'h00; b = 8'h00; end
                2'd3:    begin r = 8'h60; g = 8'h60; b = 8'h60; end
                default: begin r = 8'h20; g = 8'h20; b = 8'hE0; end
            endcase
        end
    end
endmodule

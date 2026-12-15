// SPDX-License-Identifier: GPL-2.0-or-later
// Text plus large, redundant capture markers in the 320x240 playfield.
// The two LPDDR banks are explicitly NOT TESTED by this package.
module fes_de25_ramtest_video (
    input wire pixel_clk,
    input wire [4:0] result_flags,
    input wire sync_en,
    input wire sync_vs_fall,
    output wire [27:0] video
);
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

    // Independent single-bit status crossings. Fault/stop take priority over
    // pass; no binary multi-bit transition may synthesize a passing result.
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *) reg [1:0] pass_sync = 0, fail_sync = 0, stop_sync = 0, run_sync = 0;
    always @(posedge pixel_clk) begin
        pass_sync <= {pass_sync[0], result_flags[2]};
        fail_sync <= {fail_sync[0], result_flags[3]};
        stop_sync <= {stop_sync[0], result_flags[4]};
        run_sync <= {run_sync[0], result_flags[1]};
    end
    wire [2:0] status = fail_sync[1] ? 3'd3 : stop_sync[1] ? 3'd4 :
                        pass_sync[1] ? 3'd2 : run_sync[1] ? 3'd1 : 3'd0;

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
    wire text_band = (y >= 24 && y < 32) || (y >= 72 && y < 80) ||
                     (y >= 112 && y < 120) || (y >= 152 && y < 160);
    wire ink = x >= 16 && x < 208 && text_band && glyph[7-x[2:0]];
    always @* begin
        line = "                        ";
        if (y >= 24 && y < 32) line = "DE25 RAM TEST           ";
        else if (y >= 72 && y < 80) begin
            case (status)
                3'd1: line = "SDRAM 128M RUNNING      ";
                3'd2: line = "SDRAM 128M PASS         ";
                3'd3: line = "SDRAM 128M FAIL         ";
                3'd4: line = "SDRAM 128M STOPPED      ";
                default: line = "SDRAM 128M WAIT         ";
            endcase
        end else if (y >= 112 && y < 120) line = "FPGA LPDDR NOT TESTED   ";
        else if (y >= 152 && y < 160) line = "HPS LPDDR NOT TESTED    ";
        r = 0; g = 0; b = 0;
        if (ink) begin r = 8'hff; g = 8'hff; b = 8'hff; end
        // Fixed two-colour identity marker, separate from status and text.
        if (x >= 256 && x < 296 && y >= 24 && y < 32) begin r = 8'hd0; g = 8'h20; b = 8'hd0; end
        if (x >= 256 && x < 296 && y >= 32 && y < 40) begin r = 8'h20; g = 8'hd0; b = 8'hd0; end
        if (x >= 256 && x < 296 && y >= 64 && y < 88) begin
            case (status)
                3'd1: begin r=8'he0; g=8'ha0; b=8'h00; end
                3'd2: begin r=8'h00; g=8'he0; b=8'h00; end
                3'd3: begin r=8'he0; g=8'h00; b=8'h00; end
                3'd4: begin r=8'he0; g=8'he0; b=8'he0; end
                default: begin r=8'h20; g=8'h20; b=8'he0; end
            endcase
        end
        if (x >= 256 && x < 296 && ((y >= 104 && y < 128) || (y >= 144 && y < 168))) begin
            r=8'h60; g=8'h60; b=8'h60;
        end
    end
endmodule

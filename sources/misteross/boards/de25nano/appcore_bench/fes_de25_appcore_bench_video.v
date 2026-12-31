// SPDX-License-Identifier: GPL-2.0-or-later
// Status video for the DE25 fes.core 2.0 multi-media pilot (720p60, 3x 320x240
// playfield centered at x=160). All glyphs stick to ram_font.v's supported
// set (0-9, A-I, K-P, R-Z, '/', '-', space).
//
// The machine-clock domain holds snap_payload steady from snap_toggle until
// snap_ack returns; this domain copies it two synchronised pixel clocks later.
module fes_de25_appcore_bench_video (
    input  wire         pixel_clk,
    // {exec_reset[0], u0_state[1:0], u1_state[1:0], pad0[15:0],
    //  u0_len[15:0], u0_first[31:0], u0_peek[15:0],
    //  u1_len[15:0], u1_first[31:0], u1_peek[15:0]} = 149 bits
    input  wire [148:0] snap_payload,
    input  wire         snap_toggle,
    output reg          snap_ack = 1'b0,
    input  wire         sync_en,
    input  wire         sync_vs_fall,
    output wire [27:0]  video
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

    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *) reg [1:0] snap_sync = 2'b00;
    (* preserve *) reg [148:0] snapshot = 149'd0;
    always @(posedge pixel_clk) begin
        snap_sync <= {snap_sync[0], snap_toggle};
        if (snap_sync[1] != snap_ack) begin
            snapshot <= snap_payload;
            snap_ack <= snap_sync[1];
        end
    end

    wire        exec_reset = snapshot[148];
    wire [1:0]  u0_state   = snapshot[147:146];
    wire [1:0]  u1_state   = snapshot[145:144];
    wire [15:0] pad0       = snapshot[143:128];
    wire [15:0] u0_len     = snapshot[127:112];
    wire [31:0] u0_first   = snapshot[111:80];
    wire [15:0] u0_peek    = snapshot[79:64];
    wire [15:0] u1_len     = snapshot[63:48];
    wire [31:0] u1_first   = snapshot[47:16];
    wire [15:0] u1_peek    = snapshot[15:0];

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

    function [7:0] hex;
        input [3:0] nibble;
        hex = nibble < 4'd10 ? 8'h30 + {4'd0, nibble} : 8'h37 + {4'd0, nibble};
    endfunction
    function [31:0] hex4;
        input [15:0] value;
        hex4 = {hex(value[15:12]), hex(value[11:8]), hex(value[7:4]), hex(value[3:0])};
    endfunction
    function [63:0] hex8;
        input [31:0] value;
        hex8 = {hex4(value[31:16]), hex4(value[15:0])};
    endfunction
    function [47:0] state_word;
        input [1:0] st;
        case (st)
            2'd1: state_word = "EMPTY ";
            2'd2: state_word = "LOAD  ";
            2'd3: state_word = "READY ";
            default: state_word = "ABSENT";
        endcase
    endfunction

    reg [287:0] line;
    wire [9:0] text_x = x - 10'd16;
    wire [5:0] column = text_x[8:3];
    wire [4:0] row = y[7:3];
    wire [7:0] ch = (x >= 16 && x < 304) ? line[(35 - column) * 8 +: 8] : 8'd32;
    wire [7:0] glyph;
    ram_font font (.ch(ch), .row(y[2:0]), .pixels(glyph));
    wire ink = x >= 16 && x < 304 && glyph[7 - x[2:0]];

    reg [23:0] ink_rgb;
    reg [7:0] r, g, b;
    wire [7:0] red   = active ? r : 8'h00;
    wire [7:0] green = active ? g : 8'h00;
    wire [7:0] blue  = active ? b : 8'h00;
    assign video = {1'b1, vs, hs, de, red, green, blue};

    always @* begin
        line = {36{8'd32}};
        ink_rgb = 24'hffffff;
        case (row)
            5'd2:  begin line = {"FES CORE 2-0 PILOT", {18{8'd32}}}; ink_rgb = 24'h80d0ff; end
            5'd4:  begin line = {"FORMAT 6 MULTI-MEDIA", {16{8'd32}}}; ink_rgb = 24'ha0a0a0; end
            5'd7:  begin
                if (exec_reset) begin
                    line = {"EXEC  HOLD", {26{8'd32}}};
                    ink_rgb = 24'hffb000;
                end else begin
                    line = {"EXEC  RUN", {27{8'd32}}};
                    ink_rgb = 24'h40ff40;
                end
            end
            5'd10: begin
                line = {"U0 CART  ", state_word(u0_state), "  LEN ", hex4(u0_len), {11{8'd32}}};
                ink_rgb = u0_state == 2'd3 ? 24'h40ff40 : 24'hffffff;
            end
            5'd11: line = {"U0 HEAD  ", hex8(u0_first), "  PEEK ", hex4(u0_peek), {8{8'd32}}};
            5'd14: begin
                line = {"U1 DISK  ", state_word(u1_state), "  LEN ", hex4(u1_len), {11{8'd32}}};
                ink_rgb = u1_state == 2'd3 ? 24'h40ff40 : 24'hffffff;
            end
            5'd15: line = {"U1 HEAD  ", hex8(u1_first), "  PEEK ", hex4(u1_peek), {8{8'd32}}};
            5'd19: begin
                line = {"PAD0     ", hex4(pad0), {23{8'd32}}};
                ink_rgb = pad0 != 16'd0 ? 24'h40ff40 : 24'hffffff;
            end
            5'd23: begin line = {"OVERLAY  ENABLED", {20{8'd32}}}; ink_rgb = 24'ha0a0a0; end
            5'd25: begin line = {"NUMBERS ARE HEX", {21{8'd32}}}; ink_rgb = 24'h808080; end
            default: line = {36{8'd32}};
        endcase
        {r, g, b} = ink ? ink_rgb : 24'h081018;
    end
endmodule

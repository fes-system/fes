// SPDX-License-Identifier: GPL-2.0-or-later
// The managed RAM Tester's text screen in the 320x240 playfield (36 columns
// of 8x8 glyphs from x = 16, shown 3x in 720p). The result is a word on its
// own line, coloured by state; the scan's progress and first failure are
// shown below it in hexadecimal. The two LPDDR banks are explicitly NOT
// TESTED by this package.
//
// The result crosses as four independent one-hot levels, so no multi-bit
// transition can show a passing result. The detail is a snapshot bundle:
// the machine side loads detail_payload and toggles detail_toggle only when
// the last toggle has come back on detail_ack, and holds the payload until
// then; this side copies it two synchronised pixel clocks after the toggle.
module fes_de25_ramtest_video #(
    // The board SDRAM's rate and CAS latency, 14 characters (" 52 MHZ CAS 2").
    parameter [8*14-1:0] LABEL = " 52 MHZ CAS 2 "
) (
    input wire pixel_clk,
    input wire [4:0] result_flags,
    // {pattern[2:0], address[31:0], errors[31:0], first error address[31:0],
    //  expected[15:0], read[15:0], bad bits[15:0], read latency min[15:0], max[15:0]}
    input wire [178:0] detail_payload,
    input wire detail_toggle,
    output reg detail_ack = 1'b0,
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
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *) reg [1:0] detail_sync = 0;
    (* preserve *) reg [178:0] detail = 179'd0;
    always @(posedge pixel_clk) begin
        pass_sync <= {pass_sync[0], result_flags[2]};
        fail_sync <= {fail_sync[0], result_flags[3]};
        stop_sync <= {stop_sync[0], result_flags[4]};
        run_sync <= {run_sync[0], result_flags[1]};
        detail_sync <= {detail_sync[0], detail_toggle};
        if (detail_sync[1] != detail_ack) begin
            detail <= detail_payload;
            detail_ack <= detail_sync[1];
        end
    end
    wire [2:0] status = fail_sync[1] ? 3'd3 : stop_sync[1] ? 3'd4 :
                        pass_sync[1] ? 3'd2 : run_sync[1] ? 3'd1 : 3'd0;
    wire [2:0]  pattern  = detail[178:176];
    wire [31:0] address  = detail[175:144];
    wire [31:0] errors   = detail[143:112];
    wire [31:0] first    = detail[111:80];
    wire [15:0] expected = detail[79:64];
    wire [15:0] actual   = detail[63:48];
    wire [15:0] bad_bits = detail[47:32];
    wire [15:0] lat_min  = detail[31:16];
    wire [15:0] lat_max  = detail[15:0];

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

    // 36 characters per line.
    reg [287:0] line;
    wire [9:0] text_x = x - 10'd16;
    wire [5:0] column = text_x[8:3];
    wire [4:0] row = y[7:3];
    wire [7:0] ch = (x >= 16 && x < 304) ? line[(35 - column)*8 +: 8] : 8'd32;
    wire [7:0] glyph;
    ram_font font (.ch(ch), .row(y[2:0]), .pixels(glyph));
    wire ink = x >= 16 && x < 304 && glyph[7 - x[2:0]];
    reg [23:0] ink_rgb;
    always @* begin
        line = {36{8'd32}};
        ink_rgb = 24'hffffff;
        case (row)
            5'd1:  line = {"DE25 RAM TEST", {23{8'd32}}};
            5'd3:  line = {"BOARD SDRAM 128M  ", LABEL, {4{8'd32}}};
            5'd5: begin
                case (status)
                    3'd1: begin line = {"SDRAM 128M RUNNING", {18{8'd32}}}; ink_rgb = 24'hffb000; end
                    3'd2: begin line = {"SDRAM 128M PASS", {21{8'd32}}}; ink_rgb = 24'h40ff40; end
                    3'd3: begin line = {"SDRAM 128M FAIL", {21{8'd32}}}; ink_rgb = 24'hff4040; end
                    3'd4: begin line = {"SDRAM 128M STOPPED", {18{8'd32}}}; ink_rgb = 24'hffffff; end
                    default: begin line = {"SDRAM 128M WAIT", {21{8'd32}}}; ink_rgb = 24'h8080ff; end
                endcase
            end
            5'd7:  line = {"PATTERN ", hex({1'b0, pattern} + 4'd1), " OF 8", {22{8'd32}}};
            5'd8:  line = {"ADDRESS  ", hex8(address), {19{8'd32}}};
            5'd9:  line = {"ERRORS   ", hex8(errors), {19{8'd32}}};
            5'd11: line = {"FIRST ERROR AT ", hex8(first), {13{8'd32}}};
            5'd12: line = {"EXPECTED ", hex4(expected), "  READ ", hex4(actual), {12{8'd32}}};
            5'd13: line = {"BAD BITS ", hex4(bad_bits), {23{8'd32}}};
            5'd15: line = {"READ LATENCY CLOCKS", {17{8'd32}}};
            5'd16: line = {"MIN ", hex4(lat_min), "  MAX ", hex4(lat_max), {18{8'd32}}};
            5'd18: begin line = {"FPGA LPDDR NOT TESTED", {15{8'd32}}}; ink_rgb = 24'ha0a0a0; end
            5'd19: begin line = {"HPS LPDDR NOT TESTED", {16{8'd32}}}; ink_rgb = 24'ha0a0a0; end
            5'd21: line = {"NUMBERS ARE HEX", {21{8'd32}}};
            default: line = {36{8'd32}};
        endcase
        {r, g, b} = ink ? ink_rgb : 24'h000000;
    end
endmodule

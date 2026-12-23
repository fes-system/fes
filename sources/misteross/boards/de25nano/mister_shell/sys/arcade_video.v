//============================================================================
//
//  Copyright (C) 2017-2020 Sorgelig
//
//  This program is free software; you can redistribute it and/or modify it
//  under the terms of the GNU General Public License as published by the Free
//  Software Foundation; either version 2 of the License, or (at your option)
//  any later version.
//
//  This program is distributed in the hope that it will be useful, but WITHOUT
//  ANY WARRANTY; without even the implied warranty of MERCHANTABILITY or
//  FITNESS FOR A PARTICULAR PURPOSE.  See the GNU General Public License for
//  more details.
//
//  You should have received a copy of the GNU General Public License along
//  with this program; if not, write to the Free Software Foundation, Inc.,
//  51 Franklin Street, Fifth Floor, Boston, MA 02110-1301 USA.
//
//============================================================================

// FES: stands in for Template_MiSTer's sys/arcade_video.v, with its modules'
// ports. arcade_video gives the shell the core's native picture: it has no
// scandoubler, effects or gamma, because the CPU HDMI presenter scales.
// screen_rotate has no framebuffer: it names the rotation in FB_BASE, and the
// presenter turns the picture.

//////////////////////////////////////////////////////////
// DW:
//  6 : 2R 2G 2B
//  8 : 3R 3G 2B
//  9 : 3R 3G 3B
// 12 : 4R 4G 4B
// 18 : 6R 6G 6B
// 24 : 8R 8G 8B

module arcade_video #(parameter WIDTH=320, DW=8, GAMMA=1)
(
	input         clk_video,
	input         ce_pix,

	input[DW-1:0] RGB_in,
	input         HBlank,
	input         VBlank,
	input         HSync,
	input         VSync,

	output        CLK_VIDEO,
	output        CE_PIXEL,
	output  [7:0] VGA_R,
	output  [7:0] VGA_G,
	output  [7:0] VGA_B,
	output        VGA_HS,
	output        VGA_VS,
	output        VGA_DE,
	output  [1:0] VGA_SL,

	input   [2:0] fx,
	input         forced_scandoubler,
	inout  [21:0] gamma_bus
);

assign CLK_VIDEO = clk_video;
assign VGA_SL = 2'd0;
// Tells hps_io, and through it the host, that there is no gamma table.
assign gamma_bus[21] = 1'b0;

wire hs_fix,vs_fix;
arcade_sync_fix sync_h(CLK_VIDEO, HSync, hs_fix);
arcade_sync_fix sync_v(CLK_VIDEO, VSync, vs_fix);

reg [DW-1:0] RGB_fix;

reg old_ce,CE,HS,VS,HBL,VBL;
always @(posedge CLK_VIDEO) begin
	old_ce <= ce_pix;
	CE <= 0;
	if(~old_ce & ce_pix) begin
		CE <= 1;
		HS <= hs_fix;
		if(~HS & hs_fix) VS <= vs_fix;

		RGB_fix <= RGB_in;
		HBL <= HBlank;
		if(HBL & ~HBlank) VBL <= VBlank;
	end
end

assign CE_PIXEL = CE;
assign VGA_HS = HS;
assign VGA_VS = VS;
assign VGA_DE = ~(HBL | VBL);

generate
	if(DW == 6) begin
		assign VGA_R = {4{RGB_fix[5:4]}};
		assign VGA_G = {4{RGB_fix[3:2]}};
		assign VGA_B = {4{RGB_fix[1:0]}};
	end
	else if(DW == 8) begin
		assign VGA_R = {RGB_fix[7:5],RGB_fix[7:5],RGB_fix[7:6]};
		assign VGA_G = {RGB_fix[4:2],RGB_fix[4:2],RGB_fix[4:3]};
		assign VGA_B = {4{RGB_fix[1:0]}};
	end
	else if(DW == 9) begin
		assign VGA_R = {RGB_fix[8:6],RGB_fix[8:6],RGB_fix[8:7]};
		assign VGA_G = {RGB_fix[5:3],RGB_fix[5:3],RGB_fix[5:4]};
		assign VGA_B = {RGB_fix[2:0],RGB_fix[2:0],RGB_fix[2:1]};
	end
	else if(DW == 12) begin
		assign VGA_R = {2{RGB_fix[11:8]}};
		assign VGA_G = {2{RGB_fix[7:4]}};
		assign VGA_B = {2{RGB_fix[3:0]}};
	end
	else if(DW == 18) begin
		assign VGA_R = {RGB_fix[17:12],RGB_fix[17:16]};
		assign VGA_G = {RGB_fix[11: 6],RGB_fix[11:10]};
		assign VGA_B = {RGB_fix[ 5: 0],RGB_fix[ 5: 4]};
	end
	else begin // 24
		assign VGA_R = RGB_fix[23:16];
		assign VGA_G = RGB_fix[15:8];
		assign VGA_B = RGB_fix[7:0];
	end
endgenerate

endmodule

// Template_MiSTer's sys_top.v sync_fix: makes a sync active high.
module arcade_sync_fix
(
	input clk,

	input sync_in,
	output sync_out
);

reg pol = 0;
reg [31:0] cnt = 0;
reg s1 = 0,s2 = 0;
assign sync_out = sync_in ^ pol;

always @(posedge clk) begin
	s1 <= sync_in;
	s2 <= s1;
	cnt <= s2 ? (cnt - 1) : (cnt + 1);

	if(~s2 & s1) begin
		cnt <= 0;
		pol <= cnt[31];
	end
end

endmodule

//============================================================================
//
//  Screen +90/-90 deg. rotation
//  Copyright (C) 2020 Sorgelig
//
//============================================================================

module screen_rotate
(
	input         CLK_VIDEO,
	input         CE_PIXEL,

	input   [7:0] VGA_R,
	input   [7:0] VGA_G,
	input   [7:0] VGA_B,
	input         VGA_HS,
	input         VGA_VS,
	input         VGA_DE,

	input         rotate_ccw,
	input         no_rotate,
	input         flip,
	output        video_rotated,

	output            FB_EN,
	output      [4:0] FB_FORMAT,
	output     [11:0] FB_WIDTH,
	output     [11:0] FB_HEIGHT,
	output     [31:0] FB_BASE,
	output     [13:0] FB_STRIDE,
	input             FB_VBL,
	input             FB_LL,

	output        DDRAM_CLK,
	input         DDRAM_BUSY,
	output  [7:0] DDRAM_BURSTCNT,
	output [28:0] DDRAM_ADDR,
	output [63:0] DDRAM_DIN,
	output  [7:0] DDRAM_BE,
	output        DDRAM_WE,
	output        DDRAM_RD
);

// 0 as it is, 1 a quarter turn clockwise, 2 anticlockwise, 3 upside down.
reg [1:0] rotation = 0;
always @(posedge CLK_VIDEO) rotation <= no_rotate ? {2{flip}} : rotate_ccw ? 2'd2 : 2'd1;

assign video_rotated = ~no_rotate;

assign FB_EN     = |rotation;
assign FB_BASE   = {30'd0, rotation};
assign FB_FORMAT = 5'd0;
assign FB_WIDTH  = 12'd0;
assign FB_HEIGHT = 12'd0;
assign FB_STRIDE = 14'd0;

assign DDRAM_CLK      = 1'b0;
assign DDRAM_BURSTCNT = 8'd0;
assign DDRAM_ADDR     = 29'd0;
assign DDRAM_DIN      = 64'd0;
assign DDRAM_BE       = 8'd0;
assign DDRAM_WE       = 1'b0;
assign DDRAM_RD       = 1'b0;

endmodule

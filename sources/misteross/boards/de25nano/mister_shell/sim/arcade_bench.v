// SPDX-License-Identifier: GPL-3.0-or-later
// Upstream's use of arcade_video and screen_rotate in an arcade core's emu,
// with the shell's stand-ins (sys/arcade_video.v), up to the ASPECT register.
module arcade_bench (
    input  wire        clk_vid,
    input  wire        ce_pix,
    input  wire [7:0]  rgb,
    input  wire        hblank, vblank, hsync, vsync,
    input  wire        no_rotate, rotate_ccw, flip,
    input  wire        clk_sys,
    output wire        ce_pixel, vga_de, vga_hs, vga_vs, video_rotated, ddram_active,
    output wire [23:0] vga,
    output wire [27:0] aspect
);
    wire clk_video;
    wire [21:0] gamma_bus;
    wire [31:0] fb_base;
    wire ddram_clk, ddram_rd, ddram_we;
    arcade_video #(288, 8) arcade_video (
        .clk_video(clk_vid), .ce_pix(ce_pix), .RGB_in(rgb),
        .HBlank(hblank), .VBlank(vblank), .HSync(hsync), .VSync(vsync),
        .CLK_VIDEO(clk_video), .CE_PIXEL(ce_pixel),
        .VGA_R(vga[23:16]), .VGA_G(vga[15:8]), .VGA_B(vga[7:0]),
        .VGA_HS(vga_hs), .VGA_VS(vga_vs), .VGA_DE(vga_de), .VGA_SL(),
        .fx(3'd1), .forced_scandoubler(1'b1), .gamma_bus(gamma_bus)
    );
    screen_rotate screen_rotate (
        .CLK_VIDEO(clk_video), .CE_PIXEL(ce_pixel),
        .VGA_R(vga[23:16]), .VGA_G(vga[15:8]), .VGA_B(vga[7:0]),
        .VGA_HS(vga_hs), .VGA_VS(vga_vs), .VGA_DE(vga_de),
        .rotate_ccw(rotate_ccw), .no_rotate(no_rotate), .flip(flip), .video_rotated(video_rotated),
        .FB_EN(), .FB_FORMAT(), .FB_WIDTH(), .FB_HEIGHT(), .FB_BASE(fb_base), .FB_STRIDE(),
        .FB_VBL(1'b0), .FB_LL(1'b0),
        .DDRAM_CLK(ddram_clk), .DDRAM_BUSY(1'b0), .DDRAM_BURSTCNT(), .DDRAM_ADDR(), .DDRAM_DIN(),
        .DDRAM_BE(), .DDRAM_WE(ddram_we), .DDRAM_RD(ddram_rd)
    );
    assign ddram_active = ddram_clk | ddram_rd | ddram_we;
    fes_mister_aspect u_aspect (
        .core_clk(clk_video), .arx(13'd2219), .ary(13'd2880), .rotation(fb_base[1:0]),
        .clk(clk_sys), .shape_x(aspect[25:13]), .shape_y(aspect[12:0]), .shape_rotation(aspect[27:26])
    );
endmodule

// SPDX-License-Identifier: GPL-2.0-or-later
// Static freeze-safe HDMI pixel-domain video mux and audio latch for DE25 Tier-1 PR slots.
// - Synchronizes pr_frozen and scanout_reset_n cleanly from clk_sys (100 MHz) into pixel_clk (74.25 MHz).
// - Immediately forces HDMI output back to the static scanout stream when pr_frozen or !slot_active_q.
// - Switches onto the PR slot video on a rising VSYNC edge once !pr_frozen_pix_sync[1] && slot_active_q.
module fes_hdmi_pr_video_mux (
    input  wire        clk_sys,
    input  wire        pixel_clk,
    input  wire        scanout_reset_n,
    input  wire        pr_frozen,
    input  wire [23:0] scanout_rgb,
    input  wire        scanout_de,
    input  wire        scanout_hs,
    input  wire        scanout_vs,
    input  wire [27:0] slot_video,
    input  wire        slot_video_active,
    input  wire [15:0] slot_audio_sample,
    input  wire [15:0] menu_audio_left,
    input  wire [15:0] menu_audio_right,
    input  wire        menu_audio_active,
    input  wire        audio_lrclk,
    (* preserve, dont_merge, noprune *) output reg        slot_pixel_reset_n = 1'b0,
    output reg  [23:0] out_rgb = 24'd0,
    output reg         out_de = 1'b0,
    output reg         out_hs = 1'b0,
    output reg         out_vs = 1'b0,
    (* preserve, dont_merge, noprune *) output reg [15:0] latched_audio_left = 16'd0,
    (* preserve, dont_merge, noprune *) output reg [15:0] latched_audio_right = 16'd0,
    output reg         menu_audio_pop = 1'b0
);
    (* preserve, dont_merge *) reg pr_frozen_src = 1'b1;
    (* preserve, dont_merge *) reg scanout_rst_src = 1'b0;

    (* preserve, dont_merge, async_reg = "true",
       altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)
    reg [1:0] audio_lrclk_sync = 2'b00;
    reg       audio_lrclk_prev = 1'b0;

    always @(posedge clk_sys) begin
        pr_frozen_src       <= pr_frozen;
        scanout_rst_src     <= scanout_reset_n;
        audio_lrclk_sync    <= {audio_lrclk_sync[0], audio_lrclk};
        audio_lrclk_prev    <= audio_lrclk_sync[1];
        menu_audio_pop      <= audio_lrclk_sync[1] && !audio_lrclk_prev;
        latched_audio_left  <= pr_frozen_src ? menu_audio_left  : (menu_audio_active ? menu_audio_left  : slot_audio_sample);
        latched_audio_right <= pr_frozen_src ? menu_audio_right : (menu_audio_active ? menu_audio_right : slot_audio_sample);
    end

    (* preserve, dont_merge, async_reg = "true",
       altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)
    reg [1:0] pr_frozen_pix_sync = 2'b11;

    (* preserve, dont_merge, async_reg = "true",
       altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)
    reg [1:0] pix_reset_sync = 2'b00;

    (* preserve, dont_merge, noprune *) reg [27:0] slot_video_q = 28'd0;
    (* preserve, dont_merge, noprune *) reg        slot_active_q = 1'b0;
    reg scanout_vs_prev = 1'b0;
    reg use_slot_video = 1'b0;

    wire unused_slot_ce = slot_video_q[27];

    always @(posedge pixel_clk) begin
        pr_frozen_pix_sync <= {pr_frozen_pix_sync[0], pr_frozen_src};
        pix_reset_sync     <= {pix_reset_sync[0], scanout_rst_src};
        slot_pixel_reset_n <= pix_reset_sync[1] && !pr_frozen_pix_sync[1];

        slot_video_q    <= slot_video;
        slot_active_q   <= slot_video_active;
        scanout_vs_prev <= scanout_vs;

        if (pr_frozen_pix_sync[1] || !slot_active_q) begin
            use_slot_video <= 1'b0;
        end else if (scanout_vs && !scanout_vs_prev) begin
            use_slot_video <= 1'b1;
        end

        if (use_slot_video && !pr_frozen_pix_sync[1] && slot_active_q) begin
            {out_vs, out_hs, out_de, out_rgb} <= slot_video_q[26:0];
        end else begin
            out_rgb <= scanout_rgb;
            out_de  <= scanout_de;
            out_hs  <= scanout_hs;
            out_vs  <= scanout_vs;
        end
    end
endmodule

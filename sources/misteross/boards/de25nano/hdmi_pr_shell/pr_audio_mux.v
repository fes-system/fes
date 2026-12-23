// SPDX-License-Identifier: GPL-2.0-or-later
// Static freeze-safe clk_sys audio latch and menu-FIFO pop synchronizer for DE25 Tier-1 PR slots.
// - Synchronizes audio_lrclk cleanly into clk_sys (100 MHz) to drive menu_audio_pop.
// - Forces audio onto the menu FIFO stream while pr_frozen or menu_audio_active, otherwise forwards slot audio.
module fes_hdmi_pr_audio_mux (
    input  wire        clk_sys,
    input  wire        pr_frozen,
    input  wire [15:0] slot_audio_left,
    input  wire [15:0] slot_audio_right,
    input  wire [15:0] menu_audio_left,
    input  wire [15:0] menu_audio_right,
    input  wire        menu_audio_active,
    input  wire        audio_lrclk,
    (* preserve, dont_merge, noprune *) output reg [15:0] latched_audio_left = 16'd0,
    (* preserve, dont_merge, noprune *) output reg [15:0] latched_audio_right = 16'd0,
    output reg         menu_audio_pop = 1'b0
);
    (* preserve, dont_merge *) reg pr_frozen_src = 1'b1;

    (* preserve, dont_merge, async_reg = "true",
       altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)
    reg [1:0] audio_lrclk_sync = 2'b00;
    reg       audio_lrclk_prev = 1'b0;

    always @(posedge clk_sys) begin
        pr_frozen_src       <= pr_frozen;
        audio_lrclk_sync    <= {audio_lrclk_sync[0], audio_lrclk};
        audio_lrclk_prev    <= audio_lrclk_sync[1];
        menu_audio_pop      <= audio_lrclk_sync[1] && !audio_lrclk_prev;
        latched_audio_left  <= pr_frozen_src ? menu_audio_left  : (menu_audio_active ? menu_audio_left  : slot_audio_left);
        latched_audio_right <= pr_frozen_src ? menu_audio_right : (menu_audio_active ? menu_audio_right : slot_audio_right);
    end
endmodule

// SPDX-License-Identifier: GPL-2.0-or-later
// Integration wrapper matching the DE25 PR-shell MENU audio path:
// fes_menu_audio_fifo (USE_EXT_POP=1) -> 2-FF LRCLK edge sync -> fes_audio_output.
module menu_audio_i2s_top (
    input  wire        source_clk,
    input  wire        audio_clk,
    input  wire        rst,
    input  wire        clear,
    input  wire        locked,
    input  wire        pr_frozen,
    input  wire        push_valid,
    input  wire [31:0] push_data,
    output wire [11:0] level,
    output wire        full,
    output wire        empty,
    output wire        active,
    output wire        sclk,
    output wire        lrclk,
    output wire        sdata
);
    wire [15:0] fifo_left, fifo_right;
    reg  [1:0]  lrclk_sync = 2'b00;
    reg         lrclk_prev = 1'b0;
    reg         menu_audio_pop = 1'b0;
    reg  [15:0] latched_left = 16'd0;
    reg  [15:0] latched_right = 16'd0;

    always @(posedge source_clk) begin
        lrclk_sync     <= {lrclk_sync[0], lrclk};
        lrclk_prev     <= lrclk_sync[1];
        menu_audio_pop <= lrclk_sync[1] && !lrclk_prev;
        latched_left   <= fifo_left;
        latched_right  <= fifo_right;
    end

    fes_menu_audio_fifo #(
        .DEPTH(2048),
        .SAMPLE_INC(3),
        .SAMPLE_MOD(6250),
        .USE_EXT_POP(1'b1)
    ) fifo (
        .clk(source_clk),
        .rst(rst),
        .clear(clear),
        .ext_pop(menu_audio_pop),
        .push_valid(push_valid),
        .push_data(push_data),
        .left_sample(fifo_left),
        .right_sample(fifo_right),
        .level(level),
        .full(full),
        .empty(empty),
        .active(active)
    );

    fes_audio_output audio (
        .source_clk(source_clk),
        .audio_clk(audio_clk),
        .locked(locked),
        .hold(pr_frozen && !active),
        .left_sample(latched_left),
        .right_sample(latched_right),
        .sclk(sclk),
        .lrclk(lrclk),
        .sdata(sdata)
    );
endmodule

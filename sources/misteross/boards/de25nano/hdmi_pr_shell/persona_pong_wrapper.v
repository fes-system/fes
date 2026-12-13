// SPDX-License-Identifier: GPL-2.0-or-later
`include "fes_gp.vh"
// Real Pong core wrapper (pong_game + fes_video_720p + fes_gp + fes_gp_crossing)
// inside the Stage B2 DE25 PR slot (de25-hdmi-pr-shell-v1).
module hdmi_pr_realcore_slot_pong (
    input  wire         clk,
    input  wire         reset,
    input  wire         pixel_clk,
    input  wire         pixel_reset_n,
    input  wire         pr_req,
    input  wire [7:0]   pr_address,
    output reg          pr_rsp_valid,
    output reg  [31:0]  pr_rsp_data,
    input  wire [31:0]  gpo,
    output reg  [31:0]  gpi,
    input  wire         win_grant_valid,
    output reg  [27:0]  win_address,
    output reg  [7:0]   win_burstcount,
    output reg          win_read,
    output reg          win_write,
    output reg  [127:0] win_writedata,
    output reg  [15:0]  win_byteenable,
    input  wire         win_waitrequest,
    input  wire [127:0] win_readdata,
    input  wire         win_readdatavalid,
    input  wire         win_writeresponsevalid,
    output reg  [27:0]  machine_video,
    output reg          video_active,
    output reg  [15:0]  audio_sample
);
    localparam [31:0]  PERSONA_ID = 32'hc0030004;
    localparam [127:0] PONG_BUILD_ID = 128'h000000000000000000000000c0030004;
    localparam [31:0]  BUTTON_UP = `FES_GP_BUTTON_UP;
    localparam [31:0]  BUTTON_DOWN = `FES_GP_BUTTON_DOWN;
    localparam [31:0]  BUTTON_START = `FES_GP_BUTTON_START;

    (* preserve, dont_merge *) reg         req_q, reset_q, grant_q;
    (* preserve, dont_merge *) reg [7:0]   addr_q;
    (* preserve, dont_merge *) reg [31:0]  gpo_q;
    (* preserve, dont_merge *) reg         win_wait_q, win_rvalid_q, win_wresp_q;
    (* preserve, dont_merge *) reg [127:0] win_rdata_q;
    reg         pipe1_valid;
    reg [7:0]   pipe1_addr;
    reg [31:0]  counter;

    (* preserve, dont_merge *) reg pix_reset_n_q;
    (* preserve, dont_merge, async_reg = "true",
       altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)
    reg [1:0] pix_reset_sync;

    wire [31:0] crossing_gpi;
    wire [31:0] machine_gpo;
    wire [31:0] machine_gpi;

    fes_gp_crossing gp_crossing (
        .transport_clk(clk),
        .machine_clk(pixel_clk),
        .gpo(gpo_q),
        .gpi(crossing_gpi),
        .machine_gpo(machine_gpo),
        .machine_gpi(machine_gpi)
    );

    wire        mailbox_reset;
    wire [7:0]  mailbox_buttons;
    wire        game_frozen;
    wire [1:0]  paddle_speed;
    wire        player_return;
    wire        point;

    fes_gp gp_mailbox (
        .clk(pixel_clk),
        .gpo(machine_gpo),
        .build_id(PONG_BUILD_ID),
        .gpi(machine_gpi),
        .game_reset(mailbox_reset),
        .buttons(mailbox_buttons),
        .player_return(player_return),
        .point(point),
        .game_frozen(game_frozen),
        .paddle_speed(paddle_speed)
    );

    wire game_reset = !pix_reset_n_q || pix_reset_sync[1] || mailbox_reset;
    wire up = |(mailbox_buttons & BUTTON_UP[7:0]);
    wire down = |(mailbox_buttons & BUTTON_DOWN[7:0]);
    wire start = |(mailbox_buttons & BUTTON_START[7:0]);

    wire [7:0] game_red, game_green, game_blue;
    wire [7:0] video_red, video_green, video_blue;
    wire [9:0] playfield_x, playfield_y;
    wire       frame_tick, video_de, video_hs, video_vs;
    wire       playfield_active_unused, tone_unused, game_playing_unused;

    /* verilator lint_off PINCONNECTEMPTY */
    pong_game #(.CLOCK_HZ(74250000)) game (
        .clk(pixel_clk),
        .reset(game_reset),
        .freeze(game_frozen),
        .paddle_speed(paddle_speed),
        .frame_tick(frame_tick),
        .up(up),
        .down(down),
        .start(start),
        .pixel_x(playfield_x),
        .pixel_y(playfield_y),
        .red(game_red),
        .green(game_green),
        .blue(game_blue),
        .tone(tone_unused),
        .playing(game_playing_unused),
        .ball_x(),
        .ball_y(),
        .player_y(),
        .ai_y(),
        .player_score(),
        .ai_score(),
        .player_return(player_return),
        .point(point)
    );
    /* verilator lint_on PINCONNECTEMPTY */

    fes_video_720p video (
        .pixel_clk(pixel_clk),
        .game_red(game_red),
        .game_green(game_green),
        .game_blue(game_blue),
        .playfield_x(playfield_x),
        .playfield_y(playfield_y),
        .playfield_active(playfield_active_unused),
        .red(video_red),
        .green(video_green),
        .blue(video_blue),
        .de(video_de),
        .hsync(video_hs),
        .vsync(video_vs),
        .frame_tick(frame_tick)
    );

    wire [31:0] win_rdata_fold = win_rdata_q[31:0] ^ win_rdata_q[63:32] ^
                                 win_rdata_q[95:64] ^ win_rdata_q[127:96];
    wire unused_pong = ^{playfield_active_unused, tone_unused, game_playing_unused};

    always @(posedge clk) begin
        req_q        <= pr_req;
        reset_q      <= reset;
        grant_q      <= win_grant_valid;
        addr_q       <= pr_address;
        gpo_q        <= reset ? 32'd0 : gpo;
        win_wait_q   <= win_waitrequest;
        win_rvalid_q <= win_readdatavalid;
        win_wresp_q  <= win_writeresponsevalid;
        win_rdata_q  <= win_readdata;

        if (reset_q) begin
            counter        <= 32'd0;
            pipe1_valid    <= 1'b0;
            pipe1_addr     <= 8'd0;
            pr_rsp_valid   <= 1'b0;
            pr_rsp_data    <= 32'd0;
            gpi            <= 32'd0;
            audio_sample   <= 16'd0;
            win_address    <= 28'd0;
            win_burstcount <= 8'd0;
            win_read       <= 1'b0;
            win_write      <= 1'b0;
            win_writedata  <= 128'd0;
            win_byteenable <= 16'd0;
        end else begin
            pipe1_valid  <= req_q;
            pipe1_addr   <= addr_q;
            pr_rsp_valid <= pipe1_valid;
            if (req_q) counter <= counter + 32'd1;
            if (pipe1_valid) begin
                if (pipe1_addr == 8'd0) begin
                    pr_rsp_data <= PERSONA_ID;
                end else if (pipe1_addr == 8'hfe) begin
                    pr_rsp_data <= win_rdata_fold ^ {28'd0, grant_q, win_wait_q, win_rvalid_q, win_wresp_q};
                end else begin
                    pr_rsp_data <= PERSONA_ID ^ counter;
                end
            end
            // Force signature [31:24]=0xf5 and reserved [21:16]=0 because PR does not
            // initialize crossing_gpi FFs (kResponseFixedMask = 0xff3f_0000).
            gpi          <= (crossing_gpi & 32'h00c0_ffff) | `FES_GP_SIGNATURE;
            audio_sample <= 16'd0;

            if (req_q && addr_q == 8'hff) begin
                win_address    <= gpo_q[27:0] ^ counter[27:0];
                win_burstcount <= addr_q;
                win_read       <= grant_q && gpo_q[0];
                win_write      <= grant_q && gpo_q[1];
                win_writedata  <= {win_rdata_q[95:0], gpo_q};
                win_byteenable <= gpo_q[15:0] ^ counter[15:0];
            end else begin
                win_read  <= 1'b0;
                win_write <= 1'b0;
            end
        end
    end

    always @(posedge pixel_clk) begin
        pix_reset_n_q  <= pixel_reset_n;
        pix_reset_sync <= {pix_reset_sync[0], reset_q};
        if (!pix_reset_n_q) begin
            machine_video <= 28'd0;
            video_active  <= 1'b0;
        end else begin
            machine_video <= {1'b1, video_vs, video_hs, video_de, video_red, video_green, video_blue ^ {7'd0, unused_pong & 1'b0}};
            video_active  <= 1'b1;
        end
    end
endmodule

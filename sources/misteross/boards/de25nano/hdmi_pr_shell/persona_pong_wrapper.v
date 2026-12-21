// SPDX-License-Identifier: GPL-2.0-or-later
`include "fes_gp.vh"
// Real Pong core wrapper (pong_game + sync-reset fes_gp + FVI1 320x240 raw capture)
// inside the Stage B2 DE25 PR slot (`de25-hdmi-pr-shell-v1`, CPU-HDMI native capture).
// Runs entirely on 100 MHz clk with zero pixel_clk CDC.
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
    output wire [27:0]  win_address,
    output wire [7:0]   win_burstcount,
    output wire         win_read,
    output wire         win_write,
    output wire [127:0] win_writedata,
    output wire [15:0]  win_byteenable,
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
    localparam integer FRAME_CLOCKS = 1_666_667;

    (* preserve, dont_merge *) reg        req_q, reset_q, grant_q;
    (* preserve, dont_merge *) reg [7:0]  addr_q;
    (* preserve, dont_merge *) reg [31:0] gpo_q;
    reg        pipe1_valid;
    reg [7:0]  pipe1_addr;
    reg [31:0] counter;
    reg [63:0] machine_clocks;

    wire [31:0] mailbox_gpi;
    wire        mailbox_reset;
    wire [7:0]  mailbox_buttons;
    wire        player_return, point, game_frozen;
    wire [1:0]  paddle_speed;

    fes_gp gp_mailbox (
        .clk(clk),
        .reset(reset_q),
        .gpo(gpo_q),
        .build_id(PONG_BUILD_ID),
        .gpi(mailbox_gpi),
        .game_reset(mailbox_reset),
        .buttons(mailbox_buttons),
        .player_return(player_return),
        .point(point),
        .game_frozen(game_frozen),
        .paddle_speed(paddle_speed)
    );

    wire game_reset = reset_q || mailbox_reset;
    wire up = |(mailbox_buttons & BUTTON_UP[7:0]);
    wire down = |(mailbox_buttons & BUTTON_DOWN[7:0]);
    wire start = |(mailbox_buttons & BUTTON_START[7:0]);

    reg [9:0] scan_x, scan_y;
    reg       scan_sub;
    reg       frame_tick;
    wire [7:0] game_red, game_green, game_blue;
    wire       tone_unused, game_playing_unused;

    /* verilator lint_off PINCONNECTEMPTY */
    pong_game #(.CLOCK_HZ(100000000)) game (
        .clk(clk),
        .reset(game_reset),
        .freeze(game_frozen),
        .paddle_speed(paddle_speed),
        .frame_tick(frame_tick),
        .up(up),
        .down(down),
        .start(start),
        .pixel_x(scan_x),
        .pixel_y(scan_y),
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

    wire         p0_reset, p0_drained;
    localparam [1:0] ST_WAIT = 2'd0, ST_SCAN = 2'd1, ST_EOF = 2'd2;
    reg [1:0]   scan_state;
    reg [20:0]  frame_timer;
    reg [119:0] cap_pack;
    reg         cap_line_we;
    reg [9:0]   cap_line_y;
    reg [5:0]   cap_line_beat;
    reg [127:0] cap_line_data;
    reg         cap_frame_done;

    wire [7:0] pixel_idx = (game_red != 8'd0 || game_green != 8'd0 || game_blue != 8'd0) ? 8'd1 : 8'd0;

    always @(posedge clk) begin
        if (reset_q || p0_reset) begin
            scan_state     <= ST_WAIT;
            frame_timer    <= 21'd0;
            scan_x         <= 10'd0;
            scan_y         <= 10'd0;
            scan_sub       <= 1'b0;
            frame_tick     <= 1'b0;
            cap_pack       <= 120'd0;
            cap_line_we    <= 1'b0;
            cap_line_y     <= 10'd0;
            cap_line_beat  <= 6'd0;
            cap_line_data  <= 128'd0;
            cap_frame_done <= 1'b0;
        end else begin
            cap_line_we    <= 1'b0;
            cap_frame_done <= 1'b0;
            frame_tick     <= 1'b0;
            if (frame_timer != 21'd0)
                frame_timer <= frame_timer - 21'd1;

            case (scan_state)
                ST_WAIT: begin
                    if (frame_timer == 21'd0) begin
                        frame_timer <= FRAME_CLOCKS[20:0] - 21'd1;
                        scan_x      <= 10'd0;
                        scan_y      <= 10'd0;
                        scan_sub    <= 1'b0;
                        scan_state  <= ST_SCAN;
                    end
                end

                ST_SCAN: begin
                    if (!scan_sub) begin
                        scan_sub <= 1'b1;
                    end else begin
                        scan_sub <= 1'b0;
                        if (scan_x[3:0] != 4'hF) begin
                            cap_pack[{scan_x[3:0], 3'd0} +: 8] <= pixel_idx;
                        end else begin
                            cap_line_we   <= 1'b1;
                            cap_line_y    <= scan_y;
                            cap_line_beat <= scan_x[9:4];
                            cap_line_data <= {pixel_idx, cap_pack};
                        end
                        if (scan_x == 10'd319) begin
                            scan_x <= 10'd0;
                            if (scan_y == 10'd239) begin
                                scan_y     <= 10'd0;
                                scan_state <= ST_EOF;
                            end else begin
                                scan_y <= scan_y + 10'd1;
                            end
                        end else begin
                            scan_x <= scan_x + 10'd1;
                        end
                    end
                end

                ST_EOF: begin
                    cap_frame_done <= 1'b1;
                    frame_tick     <= 1'b1;
                    scan_state     <= ST_WAIT;
                end

                default: scan_state <= ST_WAIT;
            endcase
        end
    end

    wire [5:0]   pal_beat;
    wire [127:0] pal_data = {32'h00000000, 32'h00000000, 32'h00ffffff, 32'h00000000};

    wire [27:0]  p0_address;
    wire [7:0]   p0_burstcount;
    wire         p0_write, p0_waitrequest;
    wire [127:0] p0_writedata;
    wire [15:0]  p0_byteenable;

    fes_de25_raw_capture #(
        .FRAME_WIDTH(320),
        .FRAME_HEIGHT(240),
        .CAPTURE_BASE(28'h000A0000),
        .SLOT_WORDS(28'h00020000),
        .STRIDE_WORDS(16'd50),
        .PALETTE_WORDS(7'd1),
        .LINE_BEAT_BITS(5)
    ) raw_capture (
        .clk(clk),
        .reset(p0_reset),
        .line_we(cap_line_we),
        .line_y(cap_line_y),
        .line_beat(cap_line_beat),
        .line_data(cap_line_data),
        .frame_done(cap_frame_done),
        .pal_beat(pal_beat),
        .pal_data(pal_data),
        .beacon_valid(1'b0),
        .beacon_word(32'd0),
        .clocks(machine_clocks),
        .avm_address(p0_address),
        .avm_burstcount(p0_burstcount),
        .avm_write(p0_write),
        .avm_writedata(p0_writedata),
        .avm_byteenable(p0_byteenable),
        .avm_waitrequest(p0_waitrequest)
    );

    wire [31:0] cap_win_address;
    wire [2:0]  fault_port;
    wire        fault_no_grant, fault_outside, window_idle;
    fes_de25_hps_window_capture window (
        .reset_n(!reset_q),
        .hold(game_reset),
        .grant_valid(grant_q),
        .grant_base(32'd0),
        .fault_clear(reset_q),
        .fault_port(fault_port),
        .fault_no_grant(fault_no_grant),
        .fault_outside(fault_outside),
        .p0_clk(clk),
        .p0_reset(p0_reset),
        .p0_drained(p0_drained),
        .p0_address(p0_address),
        .p0_burstcount(p0_burstcount),
        .p0_waitrequest(p0_waitrequest),
        .p0_write(p0_write),
        .p0_writedata(p0_writedata),
        .p0_byteenable(p0_byteenable),
        .win_address(cap_win_address),
        .win_burstcount(win_burstcount),
        .win_read(win_read),
        .win_write(win_write),
        .win_writedata(win_writedata),
        .win_byteenable(win_byteenable),
        .win_waitrequest(win_waitrequest),
        .win_writeresponsevalid(win_writeresponsevalid),
        .window_idle(window_idle)
    );
    assign win_address = cap_win_address[27:0];

    /* verilator lint_off UNUSEDSIGNAL */
    wire unused_pong = ^{pixel_reset_n, cap_win_address[31:28], win_readdata, win_readdatavalid,
                         p0_drained, pal_beat, tone_unused, game_playing_unused};
    /* verilator lint_on UNUSEDSIGNAL */

    always @(posedge clk) begin
        req_q   <= pr_req;
        reset_q <= reset;
        grant_q <= reset ? 1'b0 : win_grant_valid;
        addr_q  <= pr_address;
        gpo_q   <= reset ? 32'd0 : gpo;

        if (reset_q) begin
            counter        <= 32'd0;
            machine_clocks <= 64'd0;
            pipe1_valid    <= 1'b0;
            pipe1_addr     <= 8'd0;
            pr_rsp_valid   <= 1'b0;
            pr_rsp_data    <= 32'd0;
            gpi            <= 32'd0;
            audio_sample   <= 16'd0;
        end else begin
            machine_clocks <= machine_clocks + 64'd1;
            pipe1_valid    <= req_q;
            pipe1_addr     <= addr_q;
            pr_rsp_valid   <= pipe1_valid;
            if (req_q) counter <= counter + 32'd1;
            if (pipe1_valid) begin
                case (pipe1_addr)
                    8'd0:    pr_rsp_data <= PERSONA_ID;
                    8'd1:    pr_rsp_data <= {26'd0, window_idle, fault_no_grant, fault_outside, fault_port};
                    default: pr_rsp_data <= PERSONA_ID ^ counter ^ (unused_pong ? 32'd0 : 32'd0);
                endcase
            end
            // Force signature [31:24]=0xf5 and reserved [21:16]=0 because PR does not
            // initialize mailbox FFs (kResponseFixedMask = 0xff3f_0000).
            gpi          <= (mailbox_gpi & 32'h00c0_ffff) | `FES_GP_SIGNATURE;
            audio_sample <= 16'd0;
        end
    end

    always @(posedge pixel_clk) begin
        machine_video <= 28'd0;
        video_active  <= 1'b0;
    end
endmodule

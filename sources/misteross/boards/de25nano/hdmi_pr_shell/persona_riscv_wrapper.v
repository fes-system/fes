// SPDX-License-Identifier: GPL-2.0-or-later
`include "fes_application.vh"
// Real FES RV32I core wrapper (fes_riscv_system + sync-reset fes_application_gp +
// FVI1 160x120 RGB332 raw capture) inside the Stage B2 DE25 PR slot
// (`de25-hdmi-pr-shell-v1`, CPU-HDMI native capture). Runs entirely on 100 MHz clk.
module hdmi_pr_realcore_slot_riscv #(
    parameter FIRMWARE_LANE0 = "riscv_lane0.hex",
    parameter FIRMWARE_LANE1 = "riscv_lane1.hex",
    parameter FIRMWARE_LANE2 = "riscv_lane2.hex",
    parameter FIRMWARE_LANE3 = "riscv_lane3.hex"
) (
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
    localparam [31:0]  PERSONA_ID = 32'hc0030005;
    localparam [127:0] RISCV_BUILD_ID = 128'h000000000000000000000000c0030005;
    localparam integer FRAME_CLOCKS = 1_666_667;

    (* preserve, dont_merge *) reg        req_q, reset_q, grant_q;
    (* preserve, dont_merge *) reg [7:0]  addr_q;
    (* preserve, dont_merge *) reg [31:0] gpo_q;
    reg        pipe1_valid;
    reg [7:0]  pipe1_addr;
    reg [31:0] counter;
    reg        display_rsp_valid;
    reg [15:0] display_rsp_data;
    reg [63:0] machine_clocks;

    wire [31:0] mailbox_gpi;
    wire        mailbox_reset;
    wire [7:0]  mailbox_buttons;
    wire        display_request;
    wire [6:0]  display_opcode;
    wire [7:0]  display_index;
    wire [15:0] display_argument;

    /* verilator lint_off PINCONNECTEMPTY */
    fes_application_gp #(
        .ENABLE_GAMEPAD(1),
        .ENABLE_HPS_DDR(1),
        .ENABLE_SESSION_DISPLAY(1)
    ) gp_mailbox (
        .clk(clk),
        .reset(reset_q),
        .gpo(gpo_q),
        .build_id(RISCV_BUILD_ID),
        .menu_request(display_request),
        .menu_opcode(display_opcode),
        .menu_index(display_index),
        .menu_argument(display_argument),
        .menu_response_valid(display_rsp_valid),
        .menu_response_error(1'b0),
        .menu_response_data(display_rsp_data),
        .menu_quiesced(1'b1),
        .gpi(mailbox_gpi),
        .exec_reset(mailbox_reset),
        .buttons(mailbox_buttons),
        .controller_buttons(),
        .controller_keypad(),
        .media_ready(),
        .media_size(),
        .media_byte0(),
        .media_byte1(),
        .media_byte2(),
        .media_write_addr(),
        .media_write_data(),
        .media_write_enable()
    );
    /* verilator lint_on PINCONNECTEMPTY */

    wire system_reset = reset_q || mailbox_reset;
    reg         frame_tick;
    reg  [12:0] fb_rd_addr;
    wire [31:0] fb_rd_data;
    wire        cpu_step_unused;
    wire [31:0] cpu_pc_unused;

    /* verilator lint_off PINCONNECTEMPTY */
    fes_riscv_system #(
        .FIRMWARE_LANE0(FIRMWARE_LANE0),
        .FIRMWARE_LANE1(FIRMWARE_LANE1),
        .FIRMWARE_LANE2(FIRMWARE_LANE2),
        .FIRMWARE_LANE3(FIRMWARE_LANE3)
    ) system (
        .pixel_clk(clk),
        .exec_reset(system_reset),
        .buttons(mailbox_buttons),
        .frame_tick(frame_tick),
        .fb_rd_addr(fb_rd_addr),
        .fb_rd_data(fb_rd_data),
        .cpu_step(cpu_step_unused),
        .cpu_pc(cpu_pc_unused)
    );
    /* verilator lint_on PINCONNECTEMPTY */

    // RGB332 -> 0x00RRGGBB palette expansion matching fes_riscv_system.sv.
    function automatic [31:0] rgb332_palette_entry(input [7:0] p);
        rgb332_palette_entry = {
            8'h00,
            p[7:5], p[7:5], p[7:6],
            p[4:2], p[4:2], p[4:3],
            {4{p[1:0]}}
        };
    endfunction

    wire         p0_reset, p0_drained;
    localparam [2:0] ST_WAIT = 3'd0, ST_ISSUE = 3'd1, ST_CAPTURE = 3'd2, ST_GAP = 3'd3, ST_EOF = 3'd4;
    reg [2:0]   scan_state;
    reg [20:0]  frame_timer;
    reg [6:0]   scan_y;
    reg [3:0]   scan_beat;
    reg [1:0]   word_sub;
    reg [5:0]   gap_cnt;
    reg [95:0]  beat_pack;
    reg         cap_line_we;
    reg [9:0]   cap_line_y;
    reg [5:0]   cap_line_beat;
    reg [127:0] cap_line_data;
    reg         cap_frame_done;

    always @(posedge clk) begin
        if (reset_q || p0_reset) begin
            scan_state     <= ST_WAIT;
            frame_timer    <= 21'd0;
            scan_y         <= 7'd0;
            scan_beat      <= 4'd0;
            word_sub       <= 2'd0;
            gap_cnt        <= 6'd0;
            fb_rd_addr     <= 13'd0;
            beat_pack      <= 96'd0;
            cap_line_we    <= 1'b0;
            cap_line_y     <= 10'd0;
            cap_line_beat  <= 6'd0;
            cap_line_data  <= 128'd0;
            cap_frame_done <= 1'b0;
            frame_tick     <= 1'b0;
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
                        scan_y      <= 7'd0;
                        scan_beat   <= 4'd0;
                        word_sub    <= 2'd0;
                        fb_rd_addr  <= 13'd0;
                        scan_state  <= ST_ISSUE;
                    end
                end

                ST_ISSUE: begin
                    scan_state <= ST_CAPTURE;
                end

                ST_CAPTURE: begin
                    fb_rd_addr <= fb_rd_addr + 13'd1;
                    if (word_sub != 2'd3) begin
                        beat_pack[{word_sub, 5'd0} +: 32] <= fb_rd_data;
                        word_sub   <= word_sub + 2'd1;
                        scan_state <= ST_ISSUE;
                    end else begin
                        word_sub      <= 2'd0;
                        cap_line_we   <= 1'b1;
                        cap_line_y    <= {3'd0, scan_y};
                        cap_line_beat <= {2'd0, scan_beat};
                        cap_line_data <= {fb_rd_data, beat_pack};
                        if (scan_beat == 4'd9) begin
                            scan_beat <= 4'd0;
                            if (scan_y == 7'd119) begin
                                scan_y     <= 7'd0;
                                scan_state <= ST_EOF;
                            end else begin
                                scan_y     <= scan_y + 7'd1;
                                gap_cnt    <= 6'd48;
                                scan_state <= ST_GAP;
                            end
                        end else begin
                            scan_beat  <= scan_beat + 4'd1;
                            scan_state <= ST_ISSUE;
                        end
                    end
                end

                ST_GAP: begin
                    if (gap_cnt == 6'd0)
                        scan_state <= ST_ISSUE;
                    else
                        gap_cnt <= gap_cnt - 6'd1;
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

    wire [5:0] pal_beat;
    wire [127:0] pal_data = {
        rgb332_palette_entry({pal_beat, 2'd3}),
        rgb332_palette_entry({pal_beat, 2'd2}),
        rgb332_palette_entry({pal_beat, 2'd1}),
        rgb332_palette_entry({pal_beat, 2'd0})
    };

    wire [27:0]  p0_address;
    wire [7:0]   p0_burstcount;
    wire         p0_write, p0_waitrequest;
    wire [127:0] p0_writedata;
    wire [15:0]  p0_byteenable;

    fes_de25_raw_capture #(
        .FRAME_WIDTH(160),
        .FRAME_HEIGHT(120),
        .CAPTURE_BASE(28'h000A0000),
        .SLOT_WORDS(28'h00020000),
        .STRIDE_WORDS(16'd50),
        .PALETTE_WORDS(7'd64),
        .LINE_BEAT_BITS(4)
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
        .hold(system_reset),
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
    wire unused_riscv = ^{pixel_reset_n, cap_win_address[31:28], win_readdata, win_readdatavalid,
                          display_opcode, display_index, display_argument, p0_drained,
                          cpu_step_unused, cpu_pc_unused};
    /* verilator lint_on UNUSEDSIGNAL */

    always @(posedge clk) begin
        req_q             <= pr_req;
        reset_q           <= reset;
        grant_q           <= reset ? 1'b0 : win_grant_valid;
        addr_q            <= pr_address;
        gpo_q             <= reset ? 32'd0 : gpo;
        display_rsp_valid <= !reset_q && display_request;
        display_rsp_data  <= (!reset_q && display_request &&
                              display_opcode == 7'h12 && display_index == 8'h09)
                             ? 16'h0008 : 16'd0;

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
                    default: pr_rsp_data <= PERSONA_ID ^ counter ^ (unused_riscv ? 32'd0 : 32'd0);
                endcase
            end
            // Force signature [31:24]=0xf5 and reserved [21:16]=0 because PR does not
            // initialize mailbox FFs (kResponseFixedMask = 0xff3f_0000).
            gpi          <= (mailbox_gpi & 32'h00c0_ffff) | `FES_APPLICATION_SIGNATURE;
            audio_sample <= 16'd0;
        end
    end

    always @(posedge pixel_clk) begin
        machine_video <= 28'd0;
        video_active  <= 1'b0;
    end
endmodule

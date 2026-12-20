// SPDX-License-Identifier: GPL-2.0-or-later
// Real Sega Master System core wrapper (sms_machine + fes_computer_gp + FVI1 raw capture)
// inside the Stage B2 DE25 PR slot (`de25-hdmi-pr-shell-v1`, CPU-HDMI native capture).
// Runs at 100 MHz clk with uploaded up to 32 KiB cartridge staging (fes.media.blob / blob-stream).
module hdmi_pr_realcore_slot_sms (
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
    localparam [31:0]  PERSONA_ID = 32'hc003000e;
    localparam [127:0] SMS_BUILD_ID = 128'h000000000000000000000000c003000e;

    (* preserve, dont_merge *) reg        req_q, reset_q, grant_q;
    (* preserve, dont_merge *) reg [7:0]  addr_q;
    (* preserve, dont_merge *) reg [31:0] gpo_q;
    reg        pipe1_valid;
    reg [7:0]  pipe1_addr;
    reg [31:0] counter;
    reg [63:0] machine_clocks;

    wire [31:0] mailbox_gpi;
    wire        exec_reset;
    wire [39:0] keyboard;
    wire        media_ready;
    wire [15:0] media_size;
    wire [14:0] media_addr;
    wire [7:0]  media_data;

    /* verilator lint_off PINCONNECTEMPTY */
    fes_computer_gp #(
        .ENABLE_MEDIA_STREAM(1),
        .ENABLE_MEDIA_BLOB(1),
        .ENABLE_AUDIO(1)
    ) gp_mailbox (
        .clk(clk),
        .reset(reset_q),
        .gpo(gpo_q),
        .build_id(SMS_BUILD_ID),
        .gpi(mailbox_gpi),
        .exec_reset(exec_reset),
        .keyboard(keyboard),
        .media_ready(media_ready),
        .media_size(media_size),
        .media_byte0(),
        .media_byte1(),
        .media_byte2(),
        .media_addr(media_addr),
        .media_q(media_data)
    );

    wire        machine_reset = exec_reset || reset_q;
    wire [7:0]  logical_x, logical_y;
    wire [5:0]  logical_color;
    wire        logical_blank;
    wire [15:0] cpu_addr_debug;
    wire signed [15:0] core_audio;

    sms_machine machine (
        .clk_sys(clk),
        .reset(machine_reset),
        .keyboard(keyboard),
        .media_ready(media_ready),
        .media_size(media_size),
        .media_data(media_data),
        .media_addr(media_addr),
        .peek_addr(16'h0000),
        .peek_data(),
        .controller1_value(),
        .controller2_value(),
        .port_dc(),
        .port_dd(),
        .logical_x(logical_x),
        .logical_y(logical_y),
        .logical_pixel(logical_color),
        .logical_blank(logical_blank),
        .vdp_status(),
        .cpu_addr_debug(cpu_addr_debug),
        .cpu_halt_n(),
        .psg_tone0_period(),
        .psg_tone0_atten(),
        .psg_tone1_atten(),
        .psg_tone2_atten(),
        .psg_noise_atten(),
        .psg_tone0(),
        .psg_sample(core_audio)
    );
    /* verilator lint_on PINCONNECTEMPTY */

    // 6-bit SMS RGB222 color expansion matching sms_video_720p.v (0x00RRGGBB).
    function automatic [31:0] sms_palette_entry(input [5:0] c);
        sms_palette_entry = {8'h00, {4{c[1:0]}}, {4{c[3:2]}}, {4{c[5:4]}}};
    endfunction

    reg         prev_active;
    reg [7:0]   prev_x, prev_y;
    reg [1:0]   sample_delay;
    reg [7:0]   sample_x, sample_y;
    reg [119:0] cap_pack;
    reg         cap_line_we;
    reg [9:0]   cap_line_y;
    reg [5:0]   cap_line_beat;
    reg [127:0] cap_line_data;
    reg         cap_frame_done;
    reg         pending_eof;

    wire pix_step = !logical_blank && (!prev_active || logical_x != prev_x || logical_y != prev_y);

    always @(posedge clk) begin
        if (reset_q) begin
            prev_active    <= 1'b0;
            prev_x         <= 8'd0;
            prev_y         <= 8'd0;
            sample_delay   <= 2'd0;
            sample_x       <= 8'd0;
            sample_y       <= 8'd0;
            cap_pack       <= 120'd0;
            cap_line_we    <= 1'b0;
            cap_line_y     <= 10'd0;
            cap_line_beat  <= 6'd0;
            cap_line_data  <= 128'd0;
            cap_frame_done <= 1'b0;
            pending_eof    <= 1'b0;
        end else begin
            cap_line_we    <= 1'b0;
            cap_frame_done <= pending_eof;
            pending_eof    <= 1'b0;
            if (logical_blank) begin
                prev_active  <= 1'b0;
                sample_delay <= 2'd0;
            end else if (pix_step) begin
                // Wait two clocks for sms_vdp's synchronous mode4_line_a/b read to settle.
                prev_active  <= 1'b1;
                prev_x       <= logical_x;
                prev_y       <= logical_y;
                sample_x     <= logical_x;
                sample_y     <= logical_y;
                sample_delay <= 2'd2;
            end else if (sample_delay != 2'd0) begin
                sample_delay <= sample_delay - 2'd1;
                if (sample_delay == 2'd1) begin
                    if (sample_x[3:0] != 4'hF) begin
                        cap_pack[{sample_x[3:0], 3'd0} +: 8] <= {2'd0, logical_color};
                    end else begin
                        cap_line_we   <= 1'b1;
                        cap_line_y    <= {2'd0, sample_y};
                        cap_line_beat <= {2'd0, sample_x[7:4]};
                        cap_line_data <= {2'd0, logical_color, cap_pack};
                    end
                    if (sample_x == 8'd255 && sample_y == 8'd191) begin
                        pending_eof <= 1'b1;
                    end
                end
            end
        end
    end

    wire [5:0] pal_beat;
    wire [127:0] pal_data = {
        sms_palette_entry({pal_beat[3:0], 2'd3}),
        sms_palette_entry({pal_beat[3:0], 2'd2}),
        sms_palette_entry({pal_beat[3:0], 2'd1}),
        sms_palette_entry({pal_beat[3:0], 2'd0})
    };

    wire         p0_reset, p0_drained;
    wire [27:0]  p0_address;
    wire [7:0]   p0_burstcount;
    wire         p0_write, p0_waitrequest;
    wire [127:0] p0_writedata;
    wire [15:0]  p0_byteenable;

    fes_de25_raw_capture #(
        .FRAME_WIDTH(256),
        .FRAME_HEIGHT(192),
        .CAPTURE_BASE(28'h000A0000),
        .SLOT_WORDS(28'h00020000),
        .STRIDE_WORDS(16'd50),
        .PALETTE_WORDS(7'd16),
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
        .hold(machine_reset),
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
    wire unused_sms = ^{pixel_reset_n, cap_win_address[31:28], win_readdata, win_readdatavalid, p0_drained};
    /* verilator lint_on UNUSEDSIGNAL */

    always @(posedge clk) begin
        req_q        <= pr_req;
        reset_q      <= reset;
        grant_q      <= reset ? 1'b0 : win_grant_valid;
        addr_q       <= pr_address;
        gpo_q        <= reset ? 32'd0 : gpo;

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
                    8'd1:    pr_rsp_data <= {16'd0, cpu_addr_debug};
                    8'd2:    pr_rsp_data <= {26'd0, window_idle, fault_no_grant, fault_outside, fault_port};
                    default: pr_rsp_data <= PERSONA_ID ^ counter ^ (unused_sms ? 32'd0 : 32'd0);
                endcase
            end
            gpi          <= mailbox_gpi;
            audio_sample <= core_audio;
        end
    end

    always @(posedge pixel_clk) begin
        machine_video <= 28'd0;
        video_active  <= 1'b0;
    end
endmodule

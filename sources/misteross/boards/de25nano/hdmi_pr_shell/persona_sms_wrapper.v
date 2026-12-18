// SPDX-License-Identifier: GPL-2.0-or-later
// Real Sega Master System core wrapper (sms_machine + fes_computer_gp + sms_video_720p)
// inside the Stage B2 DE25 PR slot (`de25-hdmi-pr-shell-v1`). Runs at 100 MHz clk with
// uploaded up to 32 KiB cartridge staging (fes.media.blob / blob-stream) and direct 720p60 scanout.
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
    localparam [31:0]  PERSONA_ID = 32'hc003000e;
    localparam [127:0] SMS_BUILD_ID = 128'h000000000000000000000000c003000e;

    (* preserve, dont_merge *) reg         req_q, reset_q, grant_q;
    (* preserve, dont_merge *) reg [7:0]   addr_q;
    (* preserve, dont_merge *) reg [31:0]  gpo_q;
    (* preserve, dont_merge *) reg         win_wait_q, win_rvalid_q, win_wresp_q;
    (* preserve, dont_merge *) reg [127:0] win_rdata_q;
    reg         pipe1_valid;
    reg [7:0]   pipe1_addr;
    reg [31:0]  counter;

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

    wire [7:0] v_r, v_g, v_b;
    wire       v_de, v_hs, v_vs;
    sms_video_720p video (
        .clk_sys(clk),
        .pixel_clk(pixel_clk),
        .raster_ce(1'b1),
        .logical_x(logical_x),
        .logical_y(logical_y),
        .logical_color(logical_color),
        .logical_blank(logical_blank),
        .red(v_r),
        .green(v_g),
        .blue(v_b),
        .de(v_de),
        .hsync(v_hs),
        .vsync(v_vs),
        .frame_tick()
    );
    /* verilator lint_on PINCONNECTEMPTY */

    wire [31:0] win_rdata_fold = win_rdata_q[31:0] ^ win_rdata_q[63:32] ^
                                 win_rdata_q[95:64] ^ win_rdata_q[127:96];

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
                end else if (pipe1_addr == 8'd1) begin
                    pr_rsp_data <= {16'd0, cpu_addr_debug};
                end else if (pipe1_addr == 8'hfe) begin
                    pr_rsp_data <= win_rdata_fold ^ {28'd0, grant_q, win_wait_q, win_rvalid_q, win_wresp_q};
                end else begin
                    pr_rsp_data <= PERSONA_ID ^ counter;
                end
            end
            gpi          <= mailbox_gpi;
            audio_sample <= core_audio;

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

    (* preserve, dont_merge *) reg pix_reset_n_q;
    always @(posedge pixel_clk) begin
        pix_reset_n_q <= pixel_reset_n;
        if (!pix_reset_n_q) begin
            machine_video <= 28'd0;
            video_active  <= 1'b0;
        end else begin
            machine_video <= {1'b1, v_vs, v_hs, v_de, v_r, v_g, v_b};
            video_active  <= 1'b1;
        end
    end
endmodule

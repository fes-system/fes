// SPDX-License-Identifier: GPL-2.0-or-later
// Standard FES PC/XT DOS machine with DE25 atomic control, minimal clk_sys
// scanout display path, board SDRAM, and dynamic-geometry raw-frame HPS DDR
// capture (CGA 640x200 / MDA 720x350 / Hercules 720x348) for Cortex-A76 CPU
// HDMI scaling, CRT filters, and overlay compositing.
// No Cyclone V primitive belongs here.
module fes_de25_pcxt_standard #(
    parameter [127:0] BUILD_ID = 128'd0
) (
    // Board-owned releases are qualified independently in their clock domains.
    input wire clk_sys, machine_clk, pixel_clk, reset_n, scanout_reset_n, pixel_reset_n, machine_reset_n,
    input wire video_ready, stream_ready, clock_fault,
    input wire [4:0] computer_address,
    input wire computer_read, computer_write,
    input wire [3:0] computer_byteenable,
    input wire [31:0] computer_writedata,
    output wire [31:0] computer_readdata,
    output wire computer_readdatavalid, computer_writeresponsevalid, computer_waitrequest,
    output wire [1:0] computer_response,
    input wire [6:0] scanout_address,
    input wire scanout_read, scanout_write,
    input wire [3:0] scanout_byteenable,
    input wire [31:0] scanout_writedata,
    output wire [31:0] scanout_readdata,
    output wire scanout_readdatavalid, scanout_writeresponsevalid, scanout_waitrequest,
    output wire [1:0] scanout_response,
    output wire [31:0] avm_address,
    output wire [6:0] avm_burstcount,
    output wire avm_read,
    output wire [15:0] avm_byteenable,
    input wire avm_waitrequest,
    input wire [127:0] avm_readdata,
    input wire avm_readdatavalid,
    input wire [1:0] avm_response,
    // fes.fabric.de25-hps-window control block, in clk_sys.
    input wire [5:0] window_address,
    input wire window_read, window_write,
    input wire [3:0] window_byteenable,
    input wire [31:0] window_writedata,
    output wire [31:0] window_readdata,
    output wire window_readdatavalid, window_writeresponsevalid, window_waitrequest,
    output wire [1:0] window_response,
    // Single write-only capture window master in machine_clk (128-bit F2SDRAM).
    output wire [31:0] win_address,
    output wire [7:0] win_burstcount,
    output wire win_read, win_write,
    output wire [127:0] win_writedata,
    output wire [15:0] win_byteenable,
    input wire win_waitrequest,
    input wire [127:0] win_readdata,
    input wire win_readdatavalid,
    input wire win_writeresponsevalid,
    input wire [1:0] win_response,
    output wire [27:0] video,
    output wire [23:0] video_rgb,
    output wire video_de, video_hs, video_vs,
    output wire signed [15:0] audio_sample,
    // Mute level for the audio serializer: any machine hold.
    output wire exec_reset,
    output wire dram_clk, dram_cke,
    output wire [12:0] dram_addr,
    output wire [1:0] dram_ba, dram_cs_n, dram_dqm,
    output wire dram_ras_n, dram_cas_n, dram_we_n,
    input wire [15:0] dram_dq_i,
    output wire [15:0] dram_dq_o,
    output wire dram_dq_oe,
    input wire dram_clk_forward, dram_clk_capture, dram_clk_handoff,
    output wire ui_active, display_faulted, display_quiesced
);
    wire [31:0] gpo, gpi, machine_gpo, machine_gpi;
    wire transport_ready, transport_fault;
    // Transport health is one registered level into the machine clock. A
    // fault or reset there holds the machine two machine clocks later.
    (* preserve, dont_merge *) reg transport_ready_source = 1'b0;
    always @(posedge clk_sys) transport_ready_source <= transport_ready;
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *) reg [1:0] transport_ready_sync = 2'b00;
    always @(posedge machine_clk) transport_ready_sync <= {transport_ready_sync[0], transport_ready_source};

    // Launch one monotonic system-domain fault bit into the pixel synchronizer.
    (* preserve, dont_merge *) reg display_clock_fault = 1'b0;
    always @(posedge clk_sys)
        if (clock_fault || transport_fault) display_clock_fault <= 1'b1;

    // Preserve initial transmitter admission, then qualify running execution
    // only by the existing transport epoch, as the ZX81 wrapper does.
    reg video_initialized = 1'b0;
    (* preserve, dont_merge *) reg video_ready_source = 1'b0;
    always @(posedge pixel_clk) begin
        if (!pixel_reset_n) video_initialized <= 1'b0;
        else if (video_ready) video_initialized <= 1'b1;
        video_ready_source <= pixel_reset_n && stream_ready && (video_initialized || video_ready);
    end

    assign {video_vs, video_hs, video_de, video_rgb} = video[26:0];
    fes_de25_computer_transport transport (
        .clk(clk_sys), .reset_n(reset_n), .video_ready(video_ready_source),
        .address(computer_address), .read(computer_read), .write(computer_write),
        .byteenable(computer_byteenable), .writedata(computer_writedata),
        .readdata(computer_readdata), .readdatavalid(computer_readdatavalid),
        .writeresponsevalid(computer_writeresponsevalid), .response(computer_response),
        .waitrequest(computer_waitrequest), .gpo(gpo), .gpi(gpi),
        .transport_ready(transport_ready), .faulted(transport_fault)
    );
    fes_gp_crossing gp_crossing (
        .transport_clk(clk_sys), .machine_clk(machine_clk), .gpo(gpo), .gpi(gpi),
        .machine_gpo(machine_gpo), .machine_gpi(machine_gpi)
    );

    wire grant_valid, fault_clear, fault_no_grant, fault_outside, window_idle;
    wire [31:0] grant_base;
    wire [2:0] fault_port;
    wire p0_reset, p0_drained;
    wire mailbox_exec_reset, sdram_ncs, sdram_dqml, sdram_dqmh;
    wire [1:0] restart_held;
    fes_de25_window_reset_hold #(.COPIES(2)) reset_hold (
        .clk(machine_clk), .machine_reset_n(machine_reset_n),
        .grant_valid(grant_valid), .execution_held(mailbox_exec_reset),
        .ports_held(p0_drained), .held(restart_held)
    );
    wire window_hold = mailbox_exec_reset || restart_held[0];
    wire core_reset_hold = !transport_ready_sync[1] || restart_held[1];

    wire display_request, response_valid, response_error;
    wire [6:0] display_opcode;
    wire [7:0] display_index;
    wire [15:0] display_argument, response_data;

    // Pixel-clock HDMI raster progress (VSYNC + every 16 active lines) from
    // fes_de25_min_scanout crossed into machine_clk as 1-cycle beacon pulses.
    wire hdmi_vsync_toggle, hdmi_line16_toggle;
    (* preserve, noprune, async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *) reg [1:0] hdmi_vsync_sync = 2'b00;
    (* preserve, noprune, async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *) reg [1:0] hdmi_line16_sync = 2'b00;
    reg hdmi_vsync_seen = 1'b0, hdmi_line16_seen = 1'b0;
    reg [21:0] beacon_frame = 22'd0;
    reg [9:0] beacon_v = 10'd0;
    reg beacon_valid = 1'b0;
    wire [31:0] beacon_word = {beacon_frame, beacon_v};
    always @(posedge machine_clk) begin
        hdmi_vsync_sync <= {hdmi_vsync_sync[0], hdmi_vsync_toggle};
        hdmi_line16_sync <= {hdmi_line16_sync[0], hdmi_line16_toggle};
        hdmi_vsync_seen <= hdmi_vsync_sync[1];
        hdmi_line16_seen <= hdmi_line16_sync[1];
        beacon_valid <= 1'b0;
        if (hdmi_vsync_sync[1] != hdmi_vsync_seen) begin
            beacon_v <= 10'd725;
            beacon_frame <= beacon_frame + 22'd1;
            beacon_valid <= 1'b1;
        end else if (hdmi_line16_sync[1] != hdmi_line16_seen) begin
            beacon_v <= (beacon_v >= 10'd720) ? 10'd0 : (beacon_v + 10'd16);
            beacon_valid <= 1'b1;
        end
    end

    // Explicit CPU-HDMI control (MENU_CONTROL index=1: arg=0/1/3/5/7). Bit 0 claims
    // scanout, bit 1 asks for the compact capture (the only one here), bit 2 crops to 960.
    localparam [6:0] MENU_CONTROL_OPCODE = 7'h14;
    localparam [7:0] MENU_CONTROL_CPU_HDMI_INDEX = 8'd1;
    localparam [15:0] MENU_CONTROL_QUIESCE_ARG = 16'd0;
    localparam [15:0] MENU_ERROR_INVALID_ARGUMENT = 16'h0003;
    localparam [15:0] MENU_ERROR_INVALID_STATE = 16'h0004;
    wire cpu_hdmi_ctrl_req = display_request &&
        display_opcode == MENU_CONTROL_OPCODE &&
        display_index == MENU_CONTROL_CPU_HDMI_INDEX;
    (* preserve, noprune, dont_merge *) reg cpu_hdmi_owns_scanout = 1'b0;
    (* preserve, noprune, dont_merge *) reg cpu_hdmi_crop_960 = 1'b0;
    reg cpu_hdmi_resp_valid = 1'b0, cpu_hdmi_resp_error = 1'b0;
    reg [15:0] cpu_hdmi_resp_data = 16'd0;
    always @(posedge machine_clk or negedge machine_reset_n) begin
        if (!machine_reset_n) begin
            cpu_hdmi_owns_scanout <= 1'b0;
            cpu_hdmi_crop_960 <= 1'b0;
            cpu_hdmi_resp_valid <= 1'b0;
            cpu_hdmi_resp_error <= 1'b0;
            cpu_hdmi_resp_data <= 16'd0;
        end else begin
            if (display_quiesced ||
                (display_request && display_opcode == MENU_CONTROL_OPCODE &&
                 display_index == 8'd0 && display_argument == MENU_CONTROL_QUIESCE_ARG)) begin
                cpu_hdmi_owns_scanout <= 1'b0;
                cpu_hdmi_crop_960 <= 1'b0;
            end
            if (!display_request) begin
                cpu_hdmi_resp_valid <= 1'b0;
            end else if (cpu_hdmi_ctrl_req && !cpu_hdmi_resp_valid) begin
                cpu_hdmi_resp_valid <= 1'b1;
                if (display_argument == 16'd0) begin
                    cpu_hdmi_owns_scanout <= 1'b0;
                    cpu_hdmi_crop_960 <= 1'b0;
                    cpu_hdmi_resp_error <= 1'b0;
                    cpu_hdmi_resp_data <= 16'd0;
                end else if (display_argument == 16'd1 || display_argument == 16'd3 ||
                             display_argument == 16'd5 || display_argument == 16'd7) begin
                    if (display_quiesced) begin
                        cpu_hdmi_resp_error <= 1'b1;
                        cpu_hdmi_resp_data <= MENU_ERROR_INVALID_STATE;
                    end else begin
                        cpu_hdmi_owns_scanout <= 1'b1;
                        cpu_hdmi_crop_960 <= display_argument[2];
                        cpu_hdmi_resp_error <= 1'b0;
                        cpu_hdmi_resp_data <= display_argument;
                    end
                end else begin
                    cpu_hdmi_resp_error <= 1'b1;
                    cpu_hdmi_resp_data <= MENU_ERROR_INVALID_ARGUMENT;
                end
            end
        end
    end
    wire display_forward_request = display_request && !cpu_hdmi_ctrl_req;
    wire display_mux_response_valid = cpu_hdmi_ctrl_req ? cpu_hdmi_resp_valid : response_valid;
    wire display_mux_response_error = cpu_hdmi_ctrl_req ? cpu_hdmi_resp_error : response_error;
    wire [15:0] display_mux_response_data = cpu_hdmi_ctrl_req ? cpu_hdmi_resp_data : response_data;
    (* preserve, noprune, async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *) reg [1:0] cpu_hdmi_owns_sync = 2'b00;
    (* preserve, noprune, async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *) reg [1:0] cpu_hdmi_crop_sync = 2'b00;
    (* preserve, noprune *) reg crop_960_sys = 1'b0;
    always @(posedge clk_sys) begin
        cpu_hdmi_owns_sync <= {cpu_hdmi_owns_sync[0], cpu_hdmi_owns_scanout};
        cpu_hdmi_crop_sync <= {cpu_hdmi_crop_sync[0], cpu_hdmi_crop_960};
        if (!scanout_reset_n) crop_960_sys <= 1'b0;
        else crop_960_sys <= cpu_hdmi_crop_sync[1] && cpu_hdmi_owns_sync[1];
    end

    wire raw_pixel_ce, raw_source_de, raw_source_sof, raw_source_eol, raw_video_hold;
    wire [3:0] raw_rgbi;
    wire [1:0] raw_source_mode, raw_mono_tint;
    /* verilator lint_off PINCONNECTEMPTY */
    fes_pcxt_core #(.BUILD_ID(BUILD_ID)) core (
        .clk_sys(machine_clk), .clk_forward(dram_clk_forward), .clk_capture(dram_clk_capture),
        .clk_handoff(dram_clk_handoff),
        .cold_reset(!machine_reset_n), .reset_hold(core_reset_hold),
        .gpo(machine_gpo), .gpi(machine_gpi), .exec_reset(mailbox_exec_reset),
        .machine_held(exec_reset),
        .raw_pixel_ce(raw_pixel_ce), .raw_source_de(raw_source_de),
        .raw_source_sof(raw_source_sof), .raw_source_eol(raw_source_eol),
        .raw_rgbi(raw_rgbi), .raw_source_mode(raw_source_mode),
        .raw_mono_tint(raw_mono_tint), .raw_video_hold(raw_video_hold),
        .audio_sample(audio_sample), .display_request(display_request),
        .display_opcode(display_opcode), .display_index(display_index), .display_argument(display_argument),
        .display_response_valid(display_mux_response_valid),
        .display_response_error(display_mux_response_error),
        .display_response_data(display_mux_response_data),
        .display_quiesced(display_quiesced),
        .sdram_clk(dram_clk), .sdram_cke(dram_cke), .sdram_ncs(sdram_ncs), .sdram_nras(dram_ras_n),
        .sdram_ncas(dram_cas_n), .sdram_nwe(dram_we_n), .sdram_dqml(sdram_dqml), .sdram_dqmh(sdram_dqmh),
        .sdram_ba(dram_ba), .sdram_a(dram_addr), .dq_out(dram_dq_o), .dq_oe(dram_dq_oe),
        .dq_in(dram_dq_i)
    );
    /* verilator lint_on PINCONNECTEMPTY */
    // One rank holds RAM, the firmware window and the floppy image; the
    // second chip stays deselected. The board has real mask pins beside the
    // address bits the DE10 addon shares with them.
    assign dram_cs_n = {1'b1, sdram_ncs};
    assign dram_dqm = {sdram_dqmh, sdram_dqml};

    function automatic [31:0] pcxt_palette_entry(
        input [3:0] c,
        input [1:0] mode,
        input [1:0] tint
    );
        reg [7:0] r, g, b;
        begin
            if (mode == 2'd0) begin
                r = (c[2] ? 8'hAA : 8'h00) + (c[3] ? 8'h55 : 8'h00);
                g = (c == 4'd6) ? 8'h55 : ((c[1] ? 8'hAA : 8'h00) + (c[3] ? 8'h55 : 8'h00));
                b = (c[0] ? 8'hAA : 8'h00) + (c[3] ? 8'h55 : 8'h00);
                pcxt_palette_entry = {8'h00, r, g, b};
            end else if (c == 4'd0) begin
                pcxt_palette_entry = 32'h00000000;
            end else if (tint == 2'd1) begin
                pcxt_palette_entry = c[3] ? 32'h0055FF55 : 32'h0000AA00;
            end else if (tint == 2'd2) begin
                pcxt_palette_entry = c[3] ? 32'h00FFBB33 : 32'h00CC7700;
            end else begin
                pcxt_palette_entry = c[3] ? 32'h00FFFFFF : 32'h00AAAAAA;
            end
        end
    endfunction

    reg [1:0]   cap_mode = 2'd0;
    reg [1:0]   cap_tint = 2'd0;
    reg [10:0]  cap_sx = 11'd0;
    reg [9:0]   cap_sy = 10'd0;
    reg         cap_active = 1'b0;
    reg         cap_bad = 1'b0;
    reg [7:0]   cap_beat_pix [0:14];
    reg         cap_line_we = 1'b0;
    reg [9:0]   cap_line_y = 10'd0;
    reg [5:0]   cap_line_beat = 6'd0;
    reg [127:0] cap_line_data = 128'd0;
    reg [9:0]   cap_frame_width = 10'd640;
    reg [9:0]   cap_frame_height = 10'd200;
    reg [5:0]   cap_frame_beats = 6'd40;
    reg [3:0]   cap_frame_meta = 4'd0;
    reg         cap_frame_done = 1'b0;
    reg [63:0]  machine_clocks = 64'd0;

    wire [1:0] safe_mode = (raw_source_mode == 2'd3) ? 2'd0 : raw_source_mode;
    wire [1:0] cur_mode = raw_source_sof ? safe_mode : cap_mode;
    wire [1:0] cur_tint = raw_source_sof ? raw_mono_tint : cap_tint;
    wire       cur_mono = (cur_mode != 2'd0);
    wire [10:0] cur_width = cur_mono ? 11'd720 : 11'd640;
    wire [9:0]  cur_height = (cur_mode == 2'd2) ? 10'd348 : (cur_mono ? 10'd350 : 10'd200);
    wire [5:0]  cur_beats = cur_mono ? 6'd45 : 6'd40;
    wire [10:0] sx = raw_source_sof ? 11'd0 : cap_sx;
    wire [9:0]  sy = raw_source_sof ? 10'd0 : cap_sy;
    wire        expected_de = (sx < cur_width) && (sy < cur_height);
    wire        running = raw_source_sof ? 1'b1 : cap_active;
    wire        good = raw_source_sof || !cap_bad;
    wire        accept = raw_pixel_ce && !p0_reset && !raw_video_hold &&
                         running && good && (raw_source_de == expected_de);

    always @(posedge machine_clk) begin
        machine_clocks <= machine_clocks + 64'd1;
        cap_line_we <= 1'b0;
        cap_frame_done <= 1'b0;
        if (p0_reset || raw_video_hold) begin
            cap_active <= 1'b0;
            cap_bad <= 1'b0;
        end else if (raw_pixel_ce) begin
            if (raw_source_sof) begin
                cap_active <= 1'b1;
                cap_bad <= 1'b0;
                cap_mode <= safe_mode;
                cap_tint <= raw_mono_tint;
            end
            if (raw_source_eol) begin
                cap_sx <= 11'd0;
                cap_sy <= (sy == 10'd1023) ? sy : (sy + 10'd1);
            end else begin
                cap_sx <= (sx == 11'd2047) ? sx : (sx + 11'd1);
                cap_sy <= sy;
            end
            if (running && good) begin
                if ((raw_source_de != expected_de) || (raw_source_eol && sx < (cur_width - 11'd1))) begin
                    cap_bad <= 1'b1;
                    cap_active <= 1'b0;
                end else begin
                    if (raw_source_de) begin
                        if (sx[3:0] == 4'd15) begin
                            cap_line_we <= 1'b1;
                            cap_line_y <= sy;
                            cap_line_beat <= sx[9:4];
                            cap_line_data <= {
                                {4'd0, raw_rgbi},
                                cap_beat_pix[14], cap_beat_pix[13], cap_beat_pix[12], cap_beat_pix[11],
                                cap_beat_pix[10], cap_beat_pix[9],  cap_beat_pix[8],  cap_beat_pix[7],
                                cap_beat_pix[6],  cap_beat_pix[5],  cap_beat_pix[4],  cap_beat_pix[3],
                                cap_beat_pix[2],  cap_beat_pix[1],  cap_beat_pix[0]
                            };
                            cap_frame_width <= cur_width[9:0];
                            cap_frame_height <= cur_height;
                            cap_frame_beats <= cur_beats;
                            cap_frame_meta <= {cur_mode, cur_tint};
                        end else begin
                            cap_beat_pix[sx[3:0]] <= {4'd0, raw_rgbi};
                        end
                    end
                    if (raw_source_eol && (sy == (cur_height - 10'd1)) &&
                        (sx >= cur_width || (raw_source_de && sx == (cur_width - 11'd1)))) begin
                        cap_frame_done <= 1'b1;
                        cap_active <= 1'b0;
                    end
                end
            end
        end
    end

    wire [5:0] pal_beat;
    wire [3:0] active_meta;
    wire [1:0] active_mode = active_meta[3:2];
    wire [1:0] active_tint = active_meta[1:0];
    wire [127:0] pal_data = {
        pcxt_palette_entry({pal_beat[1:0], 2'd3}, active_mode, active_tint),
        pcxt_palette_entry({pal_beat[1:0], 2'd2}, active_mode, active_tint),
        pcxt_palette_entry({pal_beat[1:0], 2'd1}, active_mode, active_tint),
        pcxt_palette_entry({pal_beat[1:0], 2'd0}, active_mode, active_tint)
    };

    wire [27:0] raw_address, p0_address;
    wire [7:0]  raw_burstcount, p0_burstcount;
    wire        raw_write, raw_waitrequest, p0_write, p0_waitrequest;
    wire [127:0] raw_writedata, p0_writedata;
    wire [15:0] raw_byteenable, p0_byteenable;

    fes_de25_raw_capture_dyn #(
        .CAPTURE_BASE(28'h000A0000), .SLOT_WORDS(28'h00020000),
        .STRIDE_WORDS(16'd50), .PALETTE_WORDS(7'd4),
        .LINE_BEAT_BITS(6), .META_BITS(4)
    ) raw_capture (
        .clk(machine_clk), .reset(p0_reset),
        .line_we(cap_line_we), .line_y(cap_line_y), .line_beat(cap_line_beat),
        .line_data(cap_line_data), .frame_done(cap_frame_done),
        .frame_width(cap_frame_width), .frame_height(cap_frame_height),
        .frame_beats(cap_frame_beats), .frame_meta(cap_frame_meta),
        .frame_interlaced(1'b0), .frame_field(1'b0),
        .active_meta(active_meta),
        .pal_beat(pal_beat), .pal_data(pal_data),
        .beacon_valid(beacon_valid), .beacon_word(beacon_word),
        .clocks(machine_clocks),
        .avm_address(raw_address), .avm_burstcount(raw_burstcount),
        .avm_write(raw_write), .avm_writedata(raw_writedata),
        .avm_byteenable(raw_byteenable), .avm_waitrequest(raw_waitrequest)
    );

    fes_de25_pcm_capture #(
        .BASE_WORD(28'h00100500),
        .SAMPLE_ACC_INC(16'd3), .SAMPLE_ACC_MOD(16'd6250)
    ) pcm_capture (
        .clk(machine_clk), .reset(p0_reset), .clocks(machine_clocks),
        .left_sample(audio_sample), .right_sample(audio_sample),
        .s_address(raw_address), .s_burstcount(raw_burstcount),
        .s_write(raw_write), .s_writedata(raw_writedata),
        .s_byteenable(raw_byteenable), .s_waitrequest(raw_waitrequest),
        .m_address(p0_address), .m_burstcount(p0_burstcount),
        .m_write(p0_write), .m_writedata(p0_writedata),
        .m_byteenable(p0_byteenable), .m_waitrequest(p0_waitrequest)
    );

    fes_de25_hps_window_capture window (
        .reset_n(machine_reset_n), .hold(window_hold),
        .grant_valid(grant_valid), .grant_base(grant_base),
        .fault_clear(fault_clear), .fault_port(fault_port),
        .fault_no_grant(fault_no_grant), .fault_outside(fault_outside),
        .p0_clk(machine_clk), .p0_reset(p0_reset), .p0_drained(p0_drained),
        .p0_address(p0_address), .p0_burstcount(p0_burstcount),
        .p0_waitrequest(p0_waitrequest), .p0_write(p0_write),
        .p0_writedata(p0_writedata), .p0_byteenable(p0_byteenable),
        .win_address(win_address), .win_burstcount(win_burstcount),
        .win_read(win_read), .win_write(win_write),
        .win_writedata(win_writedata), .win_byteenable(win_byteenable),
        .win_waitrequest(win_waitrequest), .win_writeresponsevalid(win_writeresponsevalid),
        .window_idle(window_idle)
    );

    wire unused = ^{accept, win_response, win_readdatavalid, win_readdata};
    fes_de25_hps_window_control window_control (
        .clk_sys(clk_sys), .reset_n(reset_n), .address(window_address), .read(window_read),
        .write(window_write), .byteenable(window_byteenable), .writedata(window_writedata),
        .readdata(window_readdata), .readdatavalid(window_readdatavalid),
        .writeresponsevalid(window_writeresponsevalid), .response(window_response),
        .waitrequest(window_waitrequest), .machine_clk(machine_clk), .machine_reset_n(machine_reset_n),
        .grant_valid(grant_valid), .grant_base(grant_base), .fault_clear(fault_clear),
        .machine_drained(window_idle && p0_drained), .machine_held(window_hold),
        .fault_port(fault_port), .fault_no_grant(fault_no_grant), .fault_outside(fault_outside)
    );

    fes_de25_min_session_display #(.BUILD_ID(BUILD_ID),
        .PICTURE_LEFT(16'd160), .PICTURE_TOP(16'd0),
        .PICTURE_WIDTH(16'd960), .PICTURE_HEIGHT(16'd720),
        .COMPLETE_FRAME_ACK(1'b0)) display (
        .machine_clk(machine_clk), .clk_sys(clk_sys), .reset_n(scanout_reset_n),
        .pixel_clk(pixel_clk), .pixel_reset_n(pixel_reset_n), .exec_reset(mailbox_exec_reset),
        .clock_fault(display_clock_fault), .display_ready(video_ready), .stream_ready(stream_ready),
        .crop_960(crop_960_sys), .request(display_forward_request), .opcode(display_opcode),
        .index(display_index), .argument(display_argument), .response_valid(response_valid),
        .response_error(response_error), .response_data(response_data), .quiesced_sys(display_quiesced),
        .video(video), .video_rgb(video_rgb), .video_de(video_de), .video_hs(video_hs), .video_vs(video_vs),
        .hdmi_vsync_toggle(hdmi_vsync_toggle), .hdmi_line16_toggle(hdmi_line16_toggle),
        .ui_active(ui_active), .locked(), .faulted(display_faulted),
        .address(scanout_address), .read(scanout_read), .write(scanout_write),
        .byteenable(scanout_byteenable), .writedata(scanout_writedata),
        .readdata(scanout_readdata), .readdatavalid(scanout_readdatavalid),
        .writeresponsevalid(scanout_writeresponsevalid), .response(scanout_response),
        .waitrequest(scanout_waitrequest), .avm_address(avm_address), .avm_burstcount(avm_burstcount),
        .avm_read(avm_read), .avm_byteenable(avm_byteenable), .avm_waitrequest(avm_waitrequest),
        .avm_readdata(avm_readdata), .avm_readdatavalid(avm_readdatavalid), .avm_response(avm_response)
    );
endmodule

// SPDX-License-Identifier: GPL-2.0-or-later
// Standard FES Commodore 64 with DE25 atomic control, minimal clk_sys scanout
// display path, board SDRAM for D64 media, and raw-frame HPS DDR capture for
// Cortex-A76 CPU HDMI scaling, CRT filters, and overlay compositing.
module fes_de25_c64_standard #(
    parameter [127:0] BUILD_ID = 128'd0,
    parameter integer SDRAM_POWERUP_CYCLES = 10445
) (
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
    output wire exec_reset,
    output wire dram_clk, dram_cke,
    output wire [12:0] dram_addr,
    output wire [1:0] dram_ba, dram_cs_n, dram_dqm,
    output wire dram_ras_n, dram_cas_n, dram_we_n,
    input wire [15:0] dram_dq_i,
    output wire [15:0] dram_dq_o,
    output wire dram_dq_oe,
    output wire ui_active, display_faulted, display_quiesced
);
    wire [31:0] gpo, gpi, machine_gpo, machine_gpi;
    wire transport_ready, transport_fault;
    (* preserve, dont_merge *) reg transport_ready_source = 1'b0;
    always @(posedge clk_sys) transport_ready_source <= transport_ready;
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *) reg [1:0] transport_ready_sync = 2'b00;
    always @(posedge machine_clk) transport_ready_sync <= {transport_ready_sync[0], transport_ready_source};

    (* preserve, dont_merge *) reg display_clock_fault = 1'b0;
    always @(posedge clk_sys)
        if (clock_fault || transport_fault) display_clock_fault <= 1'b1;

    reg video_initialized = 1'b0;
    (* preserve, dont_merge *) reg video_ready_source = 1'b0;
    always @(posedge pixel_clk) begin
        if (!pixel_reset_n) video_initialized <= 1'b0;
        else if (video_ready) video_initialized <= 1'b1;
        video_ready_source <= pixel_reset_n && stream_ready && (video_initialized || video_ready);
    end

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
    wire [1:0] restart_held;
    fes_de25_window_reset_hold #(.COPIES(2)) reset_hold (
        .clk(machine_clk), .machine_reset_n(machine_reset_n),
        .grant_valid(grant_valid), .execution_held(exec_reset),
        .ports_held(p0_drained), .held(restart_held)
    );
    wire window_hold = exec_reset || restart_held[0];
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

    // Explicit CPU-HDMI control (MENU_CONTROL index=1: arg=0/1/3/5/7).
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
    // Its clear is built in logic: Quartus otherwise puts display_request on the
    // register clears here and in the mailbox in opposite polarities, which
    // signoff refuses (LNT-30023).
    (* altera_attribute = "-name ALLOW_SYNCH_CTRL_USAGE OFF" *) reg cpu_hdmi_resp_valid = 1'b0;
    reg cpu_hdmi_resp_error = 1'b0;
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
                        cpu_hdmi_resp_data <= 16'd0;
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

    wire [31:0] sdram_address;
    wire sdram_read, sdram_write, sdram_waitrequest, sdram_readdatavalid, sdram_writeresponsevalid;
    wire sdram_initialized;
    wire [15:0] sdram_writedata, sdram_readdata;
    wire [1:0] sdram_byteenable;
    wire raw_pixel_valid, raw_frame_done, raw_ntsc;
    wire [8:0] raw_pixel_x, raw_pixel_y;
    wire [3:0] raw_pixel_color;
    /* verilator lint_off PINCONNECTEMPTY */
    fes_c64_core #(.BUILD_ID(BUILD_ID)) core (
        .clk_sys(machine_clk), .reset_hold(core_reset_hold),
        .gpo(machine_gpo), .gpi(machine_gpi), .exec_reset(exec_reset),
        .raw_pixel_valid(raw_pixel_valid), .raw_pixel_x(raw_pixel_x),
        .raw_pixel_y(raw_pixel_y), .raw_pixel_color(raw_pixel_color),
        .raw_frame_done(raw_frame_done), .raw_ntsc(raw_ntsc),
        .audio_sample(audio_sample), .display_request(display_request),
        .display_opcode(display_opcode), .display_index(display_index), .display_argument(display_argument),
        .display_response_valid(display_mux_response_valid),
        .display_response_error(display_mux_response_error),
        .display_response_data(display_mux_response_data),
        .display_quiesced(display_quiesced),
        .sdram_reset(!sdram_initialized),
        .sdram_address(sdram_address), .sdram_read(sdram_read), .sdram_write(sdram_write),
        .sdram_writedata(sdram_writedata), .sdram_byteenable(sdram_byteenable),
        .sdram_waitrequest(sdram_waitrequest), .sdram_readdata(sdram_readdata),
        .sdram_readdatavalid(sdram_readdatavalid),
        .sdram_writeresponsevalid(sdram_writeresponsevalid)
    );
    /* verilator lint_on PINCONNECTEMPTY */

    fes_de25_sdram #(.POWERUP_CYCLES(SDRAM_POWERUP_CYCLES)) sdram (
        .clk(machine_clk), .reset_n(machine_reset_n),
        .address(sdram_address), .burstcount(5'd1), .read(sdram_read), .write(sdram_write),
        .writedata(sdram_writedata), .byteenable(sdram_byteenable),
        .waitrequest(sdram_waitrequest), .readdata(sdram_readdata),
        .readdatavalid(sdram_readdatavalid), .writeresponsevalid(sdram_writeresponsevalid),
        .response(), .initialized(sdram_initialized),
        .dram_clk(dram_clk), .dram_cke(dram_cke), .dram_addr(dram_addr), .dram_ba(dram_ba),
        .dram_cs_n(dram_cs_n), .dram_dqm(dram_dqm), .dram_ras_n(dram_ras_n),
        .dram_cas_n(dram_cas_n), .dram_we_n(dram_we_n),
        .dq_i(dram_dq_i), .dq_o(dram_dq_o), .dq_oe(dram_dq_oe)
    );

    // The 16-entry BGRX8888 PAL and NTSC palettes of c64_vic.v.
    function automatic [31:0] c64_palette_entry(input ntsc, input [3:0] index);
        begin
            case (index)
                4'h0: c64_palette_entry = 32'h00000000;
                4'h1: c64_palette_entry = 32'h00FFFFFF;
                4'h2: c64_palette_entry = ntsc ? 32'h007C352B : 32'h00813338;
                4'h3: c64_palette_entry = ntsc ? 32'h005AA6B1 : 32'h0075CEC8;
                4'h4: c64_palette_entry = ntsc ? 32'h00694185 : 32'h008E3C97;
                4'h5: c64_palette_entry = ntsc ? 32'h005D8643 : 32'h0056AC4D;
                4'h6: c64_palette_entry = ntsc ? 32'h00212E78 : 32'h002E2C9B;
                4'h7: c64_palette_entry = ntsc ? 32'h00CFBE6F : 32'h00EDF171;
                4'h8: c64_palette_entry = ntsc ? 32'h00894A26 : 32'h008E5029;
                4'h9: c64_palette_entry = ntsc ? 32'h005B3300 : 32'h00553800;
                4'hA: c64_palette_entry = ntsc ? 32'h00AF6459 : 32'h00C46C71;
                4'hB: c64_palette_entry = ntsc ? 32'h00434343 : 32'h004A4A4A;
                4'hC: c64_palette_entry = ntsc ? 32'h006B6B6B : 32'h007B7B7B;
                4'hD: c64_palette_entry = ntsc ? 32'h00A0CB84 : 32'h00A9FF9F;
                4'hE: c64_palette_entry = ntsc ? 32'h005665B3 : 32'h00706DEB;
                default: c64_palette_entry = ntsc ? 32'h00959595 : 32'h00B2B2B2;
            endcase
        end
    endfunction

    // Pack 16 consecutive 4-bit C64 pixels (raster order) into one 128-bit INDEX8 beat.
    reg [119:0] cap_pack = 120'd0;
    reg         cap_line_we = 1'b0;
    reg [9:0]   cap_line_y = 10'd0;
    reg [4:0]   cap_line_beat = 5'd0;
    reg [127:0] cap_line_data = 128'd0;
    reg         cap_frame_done = 1'b0;
    reg [63:0]  machine_clocks = 64'd0;
    always @(posedge machine_clk) begin
        machine_clocks <= machine_clocks + 64'd1;
        cap_line_we <= 1'b0;
        cap_frame_done <= raw_frame_done;
        if (raw_pixel_valid) begin
            if (raw_pixel_x[3:0] != 4'hF) begin
                cap_pack[{raw_pixel_x[3:0], 3'd0} +: 8] <= {4'd0, raw_pixel_color};
            end else begin
                cap_line_we <= 1'b1;
                cap_line_y <= {1'b0, raw_pixel_y};
                cap_line_beat <= raw_pixel_x[8:4];
                cap_line_data <= {4'd0, raw_pixel_color, cap_pack};
            end
        end
    end

    wire frame_ntsc;
    wire [5:0] pal_beat;
    wire [127:0] pal_data = {
        c64_palette_entry(frame_ntsc, {pal_beat[1:0], 2'd3}),
        c64_palette_entry(frame_ntsc, {pal_beat[1:0], 2'd2}),
        c64_palette_entry(frame_ntsc, {pal_beat[1:0], 2'd1}),
        c64_palette_entry(frame_ntsc, {pal_beat[1:0], 2'd0})
    };

    wire [27:0] raw_address, p0_address;
    wire [7:0]  raw_burstcount, p0_burstcount;
    wire        raw_write, raw_waitrequest, p0_write, p0_waitrequest;
    wire [127:0] raw_writedata, p0_writedata;
    wire [15:0] raw_byteenable, p0_byteenable;

    fes_de25_raw_capture_dyn #(
        .CAPTURE_BASE(28'h000A0000), .SLOT_WORDS(28'h00020000),
        .STRIDE_WORDS(16'd50), .PALETTE_WORDS(7'd4), .LINE_BEAT_BITS(5), .META_BITS(1)
    ) raw_capture (
        .clk(machine_clk), .reset(p0_reset),
        .line_we(cap_line_we), .line_y(cap_line_y), .line_beat(cap_line_beat),
        .line_data(cap_line_data), .frame_done(cap_frame_done),
        .frame_width(10'd384), .frame_height(raw_ntsc ? 10'd247 : 10'd272),
        .frame_beats(5'd24), .frame_meta(raw_ntsc), .active_meta(frame_ntsc),
        .pal_beat(pal_beat), .pal_data(pal_data),
        .beacon_valid(beacon_valid), .beacon_word(beacon_word),
        .clocks(machine_clocks),
        .avm_address(raw_address), .avm_burstcount(raw_burstcount),
        .avm_write(raw_write), .avm_writedata(raw_writedata),
        .avm_byteenable(raw_byteenable), .avm_waitrequest(raw_waitrequest)
    );

    fes_de25_pcm_capture #(
        .BASE_WORD(28'h00100500),
        .SAMPLE_ACC_INC(16'd27), .SAMPLE_ACC_MOD(16'd29375)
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

    wire unused = ^{win_response, win_readdatavalid, win_readdata};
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
        .pixel_clk(pixel_clk), .pixel_reset_n(pixel_reset_n), .exec_reset(exec_reset),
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

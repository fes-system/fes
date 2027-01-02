// SPDX-License-Identifier: GPL-2.0-or-later
// Native FES core. The overlay and mailbox follow the fes.core pilot.
// Only the capture writer can issue requests to the managed HPS window.
`include "fes_core.vh"

module fes_de25_voodoo #(
    parameter [127:0] BUILD_ID = 128'd0
) (
    input  wire [4:0] feed_address,
    input  wire feed_read, feed_write,
    input  wire [3:0] feed_byteenable,
    input  wire [31:0] feed_writedata,
    output wire [31:0] feed_readdata,
    output wire feed_readdatavalid, feed_writeresponsevalid, feed_waitrequest,
    output wire [1:0] feed_response,
    input  wire        clk_sys,
    output wire sdram_clk,
    output wire sdram_cke,
    output wire [12:0] sdram_addr,
    output wire [1:0] sdram_ba,
    output wire [1:0] sdram_cs_n,
    output wire [1:0] sdram_dqm,
    output wire sdram_ras_n,
    output wire sdram_cas_n,
    output wire sdram_we_n,
    input  wire [15:0] sdram_dq_i,
    output wire [15:0] sdram_dq_o,
    output wire sdram_dq_oe,
    input wire fpga_ddr_refclk,
    input  wire        machine_clk,
    input  wire        pixel_clk,
    input  wire        machine_reset_n,
    input  wire        reset_n,
    input  wire        pixel_reset_n,
    input  wire        scanout_reset_n,
    input  wire        video_ready,
    input  wire        stream_ready,
    input  wire        clock_fault,
    input  wire [4:0]  computer_address,
    input  wire        computer_read,
    input  wire        computer_write,
    input  wire [3:0]  computer_byteenable,
    input  wire [31:0] computer_writedata,
    output wire [31:0] computer_readdata,
    output wire        computer_readdatavalid,
    output wire        computer_writeresponsevalid,
    output wire        computer_waitrequest,
    output wire [1:0]  computer_response,
    input  wire [6:0]  scanout_address,
    input  wire        scanout_read,
    input  wire        scanout_write,
    input  wire [3:0]  scanout_byteenable,
    input  wire [31:0] scanout_writedata,
    output wire [31:0] scanout_readdata,
    output wire        scanout_readdatavalid,
    output wire        scanout_writeresponsevalid,
    output wire        scanout_waitrequest,
    output wire [1:0]  scanout_response,
    output wire [31:0] avm_address,
    output wire [6:0]  avm_burstcount,
    output wire        avm_read,
    output wire [15:0] avm_byteenable,
    input  wire        avm_waitrequest,
    input  wire [127:0] avm_readdata,
    input  wire        avm_readdatavalid,
    input  wire [1:0]  avm_response,
    output wire         fpga_ddr_clk,
    input  wire         fpga_ddr_calibrated,
    input  wire         fpga_ddr_controller_ready,
    output wire         fpga_ddr_port_reset_n,
    output wire         fpga_ddr_awvalid,
    input  wire         fpga_ddr_awready,
    output wire [29:0]  fpga_ddr_awaddr,
    output wire [7:0]   fpga_ddr_awlen,
    output wire         fpga_ddr_wvalid,
    input  wire         fpga_ddr_wready,
    output wire [255:0] fpga_ddr_wdata,
    output wire [31:0]  fpga_ddr_wstrb,
    output wire         fpga_ddr_wlast,
    input  wire         fpga_ddr_bvalid,
    output wire         fpga_ddr_bready,
    output wire         fpga_ddr_arvalid,
    input  wire         fpga_ddr_arready,
    output wire [29:0]  fpga_ddr_araddr,
    output wire [7:0]   fpga_ddr_arlen,
    input  wire         fpga_ddr_rvalid,
    output wire         fpga_ddr_rready,
    input  wire [255:0] fpga_ddr_rdata,
    input  wire [1:0]   fpga_ddr_bresp,
    input  wire [1:0]   fpga_ddr_rresp,
    input  wire         fpga_ddr_rlast,
    // fes.fabric.de25-hps-window control block, in clk_sys.
    input wire [5:0] window_address,
    input wire window_read, window_write,
    input wire [3:0] window_byteenable,
    input wire [31:0] window_writedata,
    output wire [31:0] window_readdata,
    output wire window_readdatavalid, window_writeresponsevalid, window_waitrequest,
    output wire [1:0] window_response,
    // Capture and command DMA window master in machine_clk (128-bit F2SDRAM).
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
    output wire        video_de,
    output wire        video_hs,
    output wire        video_vs,
    output wire signed [15:0] audio_sample,
    output wire        exec_reset,
    output wire        ui_active,
    output wire        display_faulted,
    output wire        display_quiesced
);
    wire [31:0] gpo, gpi, machine_gpo, machine_gpi;
    wire transport_ready, transport_fault;

    (* preserve, dont_merge *) reg transport_ready_source = 1'b0;
    always @(posedge clk_sys) transport_ready_source <= transport_ready;
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *) reg [1:0] transport_ready_sync = 2'b00;
    always @(posedge machine_clk) transport_ready_sync <= {transport_ready_sync[0], transport_ready_source};

    reg mailbox_reset = 1'b1;
    always @(posedge machine_clk)
        mailbox_reset <= !machine_reset_n || !transport_ready_sync[1];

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
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *) reg [1:0] video_ready_machine_sync = 2'b00;
    always @(posedge machine_clk) video_ready_machine_sync <= {video_ready_machine_sync[0], video_ready_source};

    wire [27:0] machine_video, scanout_video;
    wire aux_request, aux_response_valid, aux_response_error;
    wire [6:0] aux_opcode;
    wire [7:0] aux_index;
    wire [15:0] aux_argument, aux_response_data;

    (* preserve, dont_merge *) reg ui_active_source = 1'b0;
    always @(posedge clk_sys)
        ui_active_source <= ui_active && !display_faulted;
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *) reg [1:0] ui_active_sync = 2'b00;
    always @(posedge pixel_clk)
        ui_active_sync <= {ui_active_sync[0], ui_active_source};

    reg show_ui = 1'b0, raster_aligned = 1'b0, prev_scanout_vs = 1'b0;
    reg [27:0] video_mux = 28'd0;
    wire scanout_vs = scanout_video[26];
    always @(posedge pixel_clk) begin
        if (!pixel_reset_n) begin
            show_ui <= 1'b0;
            raster_aligned <= 1'b0;
            prev_scanout_vs <= 1'b0;
            video_mux <= 28'd0;
        end else begin
            prev_scanout_vs <= scanout_vs;
            if (prev_scanout_vs && !scanout_vs) begin
                raster_aligned <= 1'b1;
                show_ui <= ui_active_sync[1];
            end
            video_mux <= (!raster_aligned || show_ui) ? scanout_video : machine_video;
        end
    end
    assign video = video_mux;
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
        .transport_clk(clk_sys), .machine_clk(machine_clk),
        .gpo(gpo), .gpi(gpi), .machine_gpo(machine_gpo), .machine_gpi(machine_gpi)
    );

    wire [63:0] gamepad_buttons;
    wire [15:0] media_write_addr;
    wire [15:0] media_write_data;
    wire [1:0]  media_write_enable;
    wire [2:0]  media_write_unit;
    wire [15:0] unit_state_flat;

    fes_core_mailbox #(
        .ENABLE_OVERLAY(1'b1),
        .ENABLE_AUDIO(1'b1),
        .ENABLE_GAMEPAD(1'b1),
        .ENABLE_ROM_LOAD(1'b1),
        .ENABLE_HPS_DDR(1'b1),
        .VIDEO_WIDTH(16'd1280),
        .VIDEO_HEIGHT(16'd720),
        .VIDEO_ASPECT_NUM(16'd16),
        .VIDEO_ASPECT_DEN(16'd9),
        .VIDEO_ROTATION(16'd0),
        .VIDEO_REFRESH_MHZ(32'd60000),
        .ROM_LOAD_UNIT_MASK(8'h01),
        .UNIT0_MIN(32'd8), .UNIT0_MAX(32'd65536), .MEDIA_AW(16)
    ) core_mailbox (
        .clk(machine_clk),
        .reset(mailbox_reset),
        .gpo(machine_gpo),
        .build_id(BUILD_ID),
        .gpi(machine_gpi),
        .exec_reset(exec_reset),
        .gamepad_buttons(gamepad_buttons),
        .gamepad_analog(),
        .keypad_state(),
        .keyboard_rows(),
        .keyboard_event_valid(),
        .keyboard_event_usage(),
        .keyboard_event_pressed(),
        .pointer_valid(),
        .pointer_port(),
        .pointer_buttons(),
        .pointer_dx(),
        .pointer_dy(),
        .pointer_abs_valid(),
        .pointer_abs_port(),
        .pointer_abs_x(),
        .pointer_abs_y(),
        .pointer_abs_buttons(),
        .video_ready(video_ready_machine_sync[1]),
        .video_interlaced(1'b0),
        .media_write_addr(media_write_addr),
        .media_write_data(media_write_data),
        .media_write_enable(media_write_enable),
        .media_write_unit(media_write_unit),
        .unit_state_flat(unit_state_flat),
        .aux_request(aux_request),
        .aux_opcode(aux_opcode),
        .aux_index(aux_index),
        .aux_argument(aux_argument),
        .aux_response_valid(aux_response_valid),
        .aux_response_error(aux_response_error),
        .aux_response_data(aux_response_data)
    );

    wire grant_valid, fault_clear, fault_no_grant, fault_outside, window_idle;
    wire [31:0] grant_base;
    wire [2:0] fault_port;
    wire p0_reset, p0_drained;
    wire restart_held;
    fes_de25_window_reset_hold reset_hold (
        .clk(machine_clk), .machine_reset_n(machine_reset_n),
        .grant_valid(grant_valid), .execution_held(exec_reset),
        .ports_held(p0_drained), .held(restart_held)
    );
    wire window_hold = exec_reset || restart_held;

    assign fpga_ddr_clk = machine_clk;
    assign fpga_ddr_port_reset_n = machine_reset_n;
    wire line_we, frame_done, done, failed, underflow;
    wire [23:0] game_rgb, fault_addr;
    wire [31:0] status;
    wire [8:0] line_y;
    wire [6:0] line_beat;
    wire [127:0] line_data;
    wire game_de;
    assign machine_video = {scanout_video[27:25],game_de,game_rgb};

    // Holding A restarts the one-shot test on release. Keep the pilot's
    // quiet button tone as audible confirmation of an intentional restart.
    reg [63:0] clocks = 0;
    always @(posedge machine_clk) clocks <= clocks + 1'b1;
    assign audio_sample = !exec_reset && gamepad_buttons[4] ?
                          (clocks[15] ? 16'sd1024 : -16'sd1024) : 16'sd0;
    // One outstanding peripheral access. Hold each payload until the
    // receiving clock sees its two-stage toggle. Both domains use the
    // board reset, never the software-controlled replay hold.
    (* preserve, dont_merge *) logic [42:0] feed_request, feed_command;
    (* preserve, dont_merge *) logic [32:0] feed_reply, feed_result;
    (* preserve, dont_merge *) logic feed_tag = 0, feed_ack = 0;
    logic feed_taken, feed_done;
    // Keep reset muxes out of both synchronizer chains. After board
    // reset let two fresh samples replace any old toggle before use.
    logic [1:0] feed_sys_ready, feed_machine_ready;
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)
    logic [1:0] feed_request_sync = 0, feed_reply_sync = 0;
    logic feed_pending, feed_return, feed_is_write;
    wire feed_stall, feed_rvalid, feed_wvalid;
    wire [31:0] feed_value;
    wire [1:0] feed_code;
    assign feed_waitrequest = !reset_n || !feed_sys_ready[1] || feed_tag != feed_done;
    assign feed_writeresponsevalid = feed_return && feed_is_write;
    assign feed_readdatavalid = feed_return && !feed_is_write;
    assign feed_response = {feed_result[32],1'b0};
    // The upstream bridge can discard Avalon response codes. Never
    // expose stale register data on a failed read, even in that case.
    assign feed_readdata = feed_result[32] ? 32'd0 : feed_result[31:0];

    always @(posedge clk_sys) begin
        feed_reply_sync <= {feed_reply_sync[0],feed_ack};
        feed_return <= 0;
        if (!reset_n) begin
            feed_tag <= 0;
            feed_done <= 0;
            feed_sys_ready <= 0;
        end else begin
            feed_sys_ready <= {feed_sys_ready[0],1'b1};
            if ((feed_read || feed_write) && !feed_waitrequest) begin
                feed_request <= {feed_read,feed_write,feed_address,feed_byteenable,feed_writedata};
                feed_is_write <= feed_write;
                feed_tag <= !feed_tag;
            end
            if (feed_sys_ready[1] && feed_reply_sync[1] != feed_done) begin
                feed_result <= feed_reply;
                feed_done <= feed_reply_sync[1];
                feed_return <= 1;
            end
        end
    end

    always @(posedge machine_clk) begin
        feed_request_sync <= {feed_request_sync[0],feed_tag};
        if (!machine_reset_n) begin
            feed_taken <= 0;
            feed_ack <= 0;
            feed_pending <= 0;
            feed_machine_ready <= 0;
        end else begin
            feed_machine_ready <= {feed_machine_ready[0],1'b1};
            if (feed_machine_ready[1] && feed_request_sync[1] != feed_taken) begin
                feed_command <= feed_request;
                feed_taken <= feed_request_sync[1];
                feed_pending <= 1;
            end else if (!feed_stall) feed_pending <= 0;
            if (feed_rvalid || feed_wvalid) begin
                feed_reply <= {|feed_code,feed_value};
                feed_ack <= feed_taken;
            end
        end
    end

    wire tmu_valid, tmu_write, tmu_ready, tmu_rvalid;
    wire [16:0] tmu_addr;
    wire [255:0] tmu_data, tmu_rdata;
    wire [31:0] tmu_be;
    wire ram_clk, cap_clk, ram_locked, cpu_clk;
    fes_tmu_pll ram_pll (
        .refclk(fpga_ddr_refclk), .rst(!machine_reset_n), .locked(ram_locked),
        .outclk_0(ram_clk), .outclk_1(cap_clk), .outclk_2(cpu_clk)
    );
    fes_sst1_sdram sdram (
        .machine_clk, .machine_reset_n, .ram_clk, .cap_clk, .ram_locked,
        .tmu_valid, .tmu_write, .tmu_addr, .tmu_data, .tmu_be, .tmu_ready, .tmu_rvalid, .tmu_rdata,
        .sdram_clk, .sdram_cke, .sdram_addr, .sdram_ba, .sdram_cs_n, .sdram_dqm, .sdram_ras_n, .sdram_cas_n, .sdram_we_n, .sdram_dq_i, .sdram_dq_o, .sdram_dq_oe
    );
    wire dma_idle, dma_fault, dma_valid, dma_ready, dma_enable, dma_start;
    wire dma_granted = grant_valid && !window_hold;
    wire [63:0] dma_word;
    wire app_idle, app_valid, app_ready, app_run, app_delivered, app_delivered_swap;
    wire [56:0] app_word, posted_word;
    wire posted_ready, posted_valid;
    wire cpu_request, cpu_store, cpu_ack;
    wire [20:0] cpu_line;
    wire [255:0] cpu_payload, cpu_reply;
    fes_ia32_host guest (
        .clk(machine_clk), .cpu_clk, .reset(!machine_reset_n), .run(app_run), .idle(app_idle), .status,
        .delivered(app_delivered), .delivered_swap(app_delivered_swap),
        .cpu_request, .cpu_store, .cpu_line, .cpu_payload, .cpu_ack, .cpu_reply,
        .valid(posted_valid), .ready(posted_ready), .word(posted_word)
    );
    fes_sst1_managed replay (
        .app_idle, .app_valid, .app_word, .app_run, .app_ready, .app_delivered, .app_delivered_swap,
        .dma_granted, .dma_idle, .dma_fault, .dma_valid, .dma_word, .dma_ready, .dma_enable, .dma_start,
        .tmu_valid, .tmu_write, .tmu_addr, .tmu_data, .tmu_be, .tmu_ready, .tmu_rvalid, .tmu_rdata,
        .feed_address(feed_command[40:36]), .feed_read(feed_pending && feed_command[42]),
        .feed_write(feed_pending && feed_command[41]), .feed_byteenable(feed_command[35:32]),
        .feed_writedata(feed_command[31:0]), .feed_readdata(feed_value),
        .feed_readdatavalid(feed_rvalid), .feed_writeresponsevalid(feed_wvalid),
        .feed_waitrequest(feed_stall), .feed_response(feed_code),
        .clk(machine_clk), .reset(!machine_reset_n),
        .hold(exec_reset || mailbox_reset || gamepad_buttons[4]),
        .calibrated(fpga_ddr_calibrated), .controller_ready(fpga_ddr_controller_ready),
        .media_state(unit_state_flat[1:0]), .write_addr(media_write_addr), .write_data(media_write_data),
        .write_enable(media_write_unit == 0 ? media_write_enable : 2'd0),
        .pixel_clk, .pixel_reset_n, .pixel_hs(scanout_video[25]), .pixel_vs(scanout_vs),
        .de(game_de), .rgb(game_rgb),
        .done, .failed, .underflow, .fault_addr, .status,
        .line_we, .line_y, .line_beat, .line_data, .frame_done,
        .awvalid(fpga_ddr_awvalid),
        .awready(fpga_ddr_awready),
        .awaddr(fpga_ddr_awaddr),
        .awlen(fpga_ddr_awlen),
        .wvalid(fpga_ddr_wvalid),
        .wready(fpga_ddr_wready),
        .wdata(fpga_ddr_wdata),
        .wstrb(fpga_ddr_wstrb),
        .wlast(fpga_ddr_wlast),
        .bvalid(fpga_ddr_bvalid),
        .bready(fpga_ddr_bready),
        .arvalid(fpga_ddr_arvalid),
        .arready(fpga_ddr_arready),
        .araddr(fpga_ddr_araddr),
        .arlen(fpga_ddr_arlen),
        .rvalid(fpga_ddr_rvalid),
        .rready(fpga_ddr_rready),
        .rdata(fpga_ddr_rdata),
        .bresp(fpga_ddr_bresp),
        .rresp(fpga_ddr_rresp),
        .rlast(fpga_ddr_rlast)
    );

    wire [27:0] p0_address;
    wire [7:0] p0_burstcount;
    wire p0_write, p0_waitrequest;
    wire [127:0] p0_writedata;
    wire [15:0] p0_byteenable;
    fes_de25_raw_capture_dyn #(
        .CAPTURE_BASE(28'h000A0000), .SLOT_WORDS(28'h00020000),
        .STRIDE_WORDS(16'd100), .PALETTE_WORDS(7'd0),
        .LINE_BEAT_BITS(7), .META_BITS(2), .FORMAT_MAGIC(32'h36355646)
    ) raw_capture (
        .clk(machine_clk), .reset(p0_reset), .line_we, .line_y({1'b0,line_y}),
        .line_beat, .line_data, .frame_done,
        .frame_width(10'd640), .frame_height(10'd480), .frame_beats(7'd80),
        .frame_interlaced(1'b0), .frame_field(1'b0),
        .frame_meta(2'd0), .active_meta(), .pal_beat(), .pal_data(128'd0),
        .beacon_valid(1'b0), .beacon_word(32'd0), .clocks,
        .avm_address(p0_address), .avm_burstcount(p0_burstcount),
        .avm_write(p0_write), .avm_writedata(p0_writedata),
        .avm_byteenable(p0_byteenable), .avm_waitrequest(p0_waitrequest)
    );

    wire [31:0] capture_address;
    wire [7:0] capture_burstcount;
    wire [15:0] capture_byteenable;
    wire [127:0] capture_writedata;
    wire capture_response;
    wire capture_write, capture_waitrequest, unused_capture_read;
    fes_de25_hps_window_capture window (
        .reset_n(machine_reset_n), .hold(window_hold),
        .grant_valid(grant_valid), .grant_base(grant_base),
        .fault_clear(fault_clear), .fault_port(fault_port),
        .fault_no_grant(fault_no_grant), .fault_outside(fault_outside),
        .p0_clk(machine_clk), .p0_reset(p0_reset), .p0_drained(p0_drained),
        .p0_address(p0_address), .p0_burstcount(p0_burstcount),
        .p0_waitrequest(p0_waitrequest), .p0_write(p0_write),
        .p0_writedata(p0_writedata), .p0_byteenable(p0_byteenable),
        .win_address(capture_address), .win_burstcount(capture_burstcount),
        .win_read(unused_capture_read), .win_write(capture_write),
        .win_writedata(capture_writedata), .win_byteenable(capture_byteenable),
        .win_waitrequest(capture_waitrequest), .win_writeresponsevalid(capture_response),
        .window_idle(window_idle)
    );

    fes_sst1_dma commands (
        .app_run, .posted_valid, .posted_word, .posted_ready, .app_ready, .app_valid, .app_word,
        .cpu_request, .cpu_store, .cpu_line, .cpu_payload, .cpu_ack, .cpu_reply,
        .clk(machine_clk), .reset(!machine_reset_n), .grant_valid(dma_granted), .grant_base,
        .enable(dma_enable), .start(dma_start), .records(feed_command[23:0]),
        .idle(dma_idle), .fault(dma_fault), .valid(dma_valid), .word(dma_word), .ready(dma_ready),
        .capture_address, .capture_burstcount, .capture_byteenable, .capture_write, .capture_waitrequest,
        .capture_writedata, .capture_response, .win_writedata, .win_writeresponsevalid,
        .win_address, .win_burstcount, .win_byteenable, .win_read, .win_write,
        .win_waitrequest, .win_readdatavalid, .win_readdata, .win_response
    );
    fes_de25_hps_window_control window_control (
        .clk_sys(clk_sys), .reset_n(reset_n), .address(window_address), .read(window_read),
        .write(window_write), .byteenable(window_byteenable), .writedata(window_writedata),
        .readdata(window_readdata), .readdatavalid(window_readdatavalid),
        .writeresponsevalid(window_writeresponsevalid), .response(window_response),
        .waitrequest(window_waitrequest), .machine_clk(machine_clk), .machine_reset_n(machine_reset_n),
        .grant_valid(grant_valid), .grant_base(grant_base), .fault_clear(fault_clear),
        .machine_drained(window_idle && p0_drained && dma_idle && app_idle), .machine_held(window_hold),
        .fault_port(fault_port), .fault_no_grant(fault_no_grant), .fault_outside(fault_outside)
    );

    fes_de25_min_session_display #(
        .BUILD_ID(BUILD_ID),
        .PICTURE_LEFT(16'd160),
        .PICTURE_TOP(16'd0),
        .PICTURE_WIDTH(16'd960),
        .PICTURE_HEIGHT(16'd720),
        .CROP_RESET_SYNC(1'b1)
    ) display (
        .machine_clk(machine_clk),
        .clk_sys(clk_sys),
        .reset_n(scanout_reset_n),
        .pixel_clk(pixel_clk),
        .pixel_reset_n(pixel_reset_n),
        .exec_reset(exec_reset),
        .clock_fault(display_clock_fault),
        .display_ready(video_ready),
        .stream_ready(stream_ready),
        .crop_960(1'b0),
        .request(aux_request),
        .opcode(aux_opcode),
        .index(aux_index),
        .argument(aux_argument),
        .response_valid(aux_response_valid),
        .response_error(aux_response_error),
        .response_data(aux_response_data),
        .quiesced_sys(display_quiesced),
        .video(scanout_video),
        .video_rgb(),
        .video_de(),
        .video_hs(),
        .video_vs(),
        .hdmi_vsync_toggle(),
        .hdmi_line16_toggle(),
        .ui_active(ui_active),
        .locked(),
        .faulted(display_faulted),
        .address(scanout_address),
        .read(scanout_read),
        .write(scanout_write),
        .byteenable(scanout_byteenable),
        .writedata(scanout_writedata),
        .readdata(scanout_readdata),
        .readdatavalid(scanout_readdatavalid),
        .writeresponsevalid(scanout_writeresponsevalid),
        .response(scanout_response),
        .waitrequest(scanout_waitrequest),
        .avm_address(avm_address),
        .avm_burstcount(avm_burstcount),
        .avm_read(avm_read),
        .avm_byteenable(avm_byteenable),
        .avm_waitrequest(avm_waitrequest),
        .avm_readdata(avm_readdata),
        .avm_readdatavalid(avm_readdatavalid),
        .avm_response(avm_response)
    );
endmodule

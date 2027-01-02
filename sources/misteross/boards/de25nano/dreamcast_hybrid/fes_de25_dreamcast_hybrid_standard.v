// SPDX-License-Identifier: GPL-2.0-or-later
// Self-contained DE25 fes.core 2.0 + Format 6 Dreamcast SH-4 hybrid bring-up core.
// Pure on-chip M20K storage (no board SDRAM, no HPS DDR window).
// The SH-4 bridge, SQ DMA, TMU0, and INTC live in fes_de25_sh4_hybrid_mmio
// (attached to LWH2F @ 0x2002_0000 and fes_de25_coherent_arena).
`include "fes_core.vh"

module fes_de25_dreamcast_hybrid_standard #(
    parameter [127:0] BUILD_ID = 128'd0
) (
    input  wire        clk_sys,
    input  wire        machine_clk,
    input  wire        pixel_clk,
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
    output wire [27:0] video,
    output wire [23:0] video_rgb,
    output wire        video_de,
    output wire        video_hs,
    output wire        video_vs,
    input  wire [15:0] appcore_audio_sample,
    input  wire        appcore_audio_toggle,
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

    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *) reg [1:0] machine_release = 2'b00;
    always @(posedge machine_clk or negedge reset_n)
        if (!reset_n) machine_release <= 2'b00;
        else machine_release <= {machine_release[0], 1'b1};
    wire machine_reset_n = machine_release[1];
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
    wire sync_vs_fall = pixel_reset_n && prev_scanout_vs && !scanout_vs;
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
    wire [13:0] media_write_addr;
    wire [15:0] media_write_data;
    wire [1:0]  media_write_enable;
    wire [2:0]  media_write_unit;
    wire [15:0] unit_state_flat;

    fes_core_mailbox #(
        .ENABLE_OVERLAY(1'b1),
        .ENABLE_HPS_DDR(1'b1),
        .ENABLE_AUDIO(1'b1),
        .ENABLE_GAMEPAD(1'b1),
        .ENABLE_ROM_LOAD(1'b0),
        .ENABLE_REMOVABLE(1'b1),
        .VIDEO_WIDTH(16'd1280),
        .VIDEO_HEIGHT(16'd720),
        .VIDEO_ASPECT_NUM(16'd16),
        .VIDEO_ASPECT_DEN(16'd9),
        .VIDEO_ROTATION(16'd0),
        .VIDEO_REFRESH_MHZ(32'd60000),
        .ROM_LOAD_UNIT_MASK(8'h00),
        .REMOVABLE_UNIT_MASK(8'h01),
        .WRITABLE_UNIT_MASK(8'h00),
        .UNIT0_MIN(32'd64),
        .UNIT0_MAX(32'd16777216),
        .UNIT1_MIN(32'd16),
        .UNIT1_MAX(32'd16384),
        .MEDIA_AW(14)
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

    reg [63:0] bench_ticks = 64'd0;
    always @(posedge machine_clk) begin
        if (exec_reset) bench_ticks <= 64'd0;
        else            bench_ticks <= bench_ticks + 64'd1;
    end

    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)
    reg [1:0] appcore_audio_toggle_sync = 2'b00;
    reg       appcore_audio_toggle_prev = 1'b0;
    (* preserve, dont_merge *) reg signed [15:0] appcore_audio_latched = 16'sd0;
    always @(posedge machine_clk) begin
        if (exec_reset) begin
            appcore_audio_toggle_sync <= 2'b00;
            appcore_audio_toggle_prev <= 1'b0;
            appcore_audio_latched     <= 16'sd0;
        end else begin
            appcore_audio_toggle_sync <= {appcore_audio_toggle_sync[0], appcore_audio_toggle};
            appcore_audio_toggle_prev <= appcore_audio_toggle_sync[1];
            if (appcore_audio_toggle_sync[1] != appcore_audio_toggle_prev)
                appcore_audio_latched <= $signed(appcore_audio_sample);
        end
    end
    assign audio_sample = exec_reset ? 16'sd0 : appcore_audio_latched;

    wire status_ack;
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *) reg [1:0] status_ack_sync = 2'b00;
    (* preserve, dont_merge *) reg [148:0] status_payload = 149'd0;
    (* preserve, dont_merge *) reg status_toggle = 1'b0;
    wire [148:0] status_next = {exec_reset, 4'd0, gamepad_buttons[15:0],
                                bench_ticks[31:0], gamepad_buttons[47:16],
                                bench_ticks[63:32], gamepad_buttons[63:48], 16'h4443};
    always @(posedge machine_clk) begin
        status_ack_sync <= {status_ack_sync[0], status_ack};
        if (status_ack_sync[1] == status_toggle && status_next != status_payload) begin
            status_payload <= status_next;
            status_toggle  <= ~status_toggle;
        end
    end

    fes_de25_appcore_bench_video status_video (
        .pixel_clk(pixel_clk),
        .snap_payload(status_payload),
        .snap_toggle(status_toggle),
        .snap_ack(status_ack),
        .sync_en(1'b1),
        .sync_vs_fall(sync_vs_fall),
        .video(machine_video)
    );

    fes_de25_min_session_display #(
        .BUILD_ID(BUILD_ID),
        .PICTURE_LEFT(16'd0),
        .PICTURE_TOP(16'd0),
        .PICTURE_WIDTH(16'd1280),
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

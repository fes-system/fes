// SPDX-License-Identifier: GPL-2.0-or-later
// Standard FES pc386 with the DE25 atomic control, allocated display path and
// its window in HPS DDR. Board integration supplies qualified clocks, HDMI
// serialization, the display memory crossing/guard and the three window
// masters' crossings into F2SDRAM.
// The computer slave and its transport stay on the board's peripheral clock
// (clk_sys), as on the Spectrum; pc386_system, its window ports, the mailbox
// and the audio source run on machine_clk, the machine clock (its model's, build.py MODEL_CLOCKS).
// The GP words, transport health and the reset release cross here.
// No Cyclone V primitive belongs here.
module fes_de25_pc386_standard #(
    parameter [127:0] BUILD_ID = 128'd0
) (
    input wire clk_sys, machine_clk, pixel_clk, reset_n, pixel_reset_n, machine_reset_n,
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
    // fes.fabric.de25-hps-window's control block, in clk_sys.
    input wire [5:0] window_address,
    input wire window_read, window_write,
    input wire [3:0] window_byteenable,
    input wire [31:0] window_writedata,
    output wire [31:0] window_readdata,
    output wire window_readdatavalid, window_writeresponsevalid, window_waitrequest,
    output wire [1:0] window_response,
    // The window master, in machine_clk, byte addressed: the three ports arbitrated.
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
    // A lost transport holds the machine: its GP words read as idle.
    wire [31:0] held_gpo = transport_ready_sync[1] ? machine_gpo : 32'd0;

    // The mailbox can retain Running across HPS reset. Keep the ports in
    // reset until a new grant arrives while the normal machine hold is active.
    wire ddr_hold, window_hold, grant_valid;
    wire [4:0] restart_held;
    // The restart state is identical in each copy. Give the hold handshake,
    // the three PC386 port resets and the arbiter separate physical drivers.
    fes_de25_pc386_reset_hold #(.COPIES(5)) reset_hold (
        .clk(machine_clk), .machine_reset_n(machine_reset_n),
        .grant_valid(grant_valid), .execution_held(exec_reset),
        .ports_held(ddr_hold), .held(restart_held)
    );
    assign window_hold = ddr_hold || restart_held[0];

    wire fault_clear, fault_no_grant, fault_outside, window_idle;
    wire [31:0] grant_base;
    wire [2:0] fault_port;
    wire [31:0] w0_address, w1_address, w2_address;
    wire [7:0] w0_burstcount, w1_burstcount, w2_burstcount;
    wire w0_read, w0_write, w1_read, w1_write, w2_read, w2_write;
    wire [127:0] w0_writedata, w0_readdata;
    wire [15:0] w0_byteenable;
    wire [63:0] w1_writedata, w1_readdata, w2_writedata, w2_readdata;
    wire [7:0] w1_byteenable, w2_byteenable;
    wire w0_waitrequest, w0_readdatavalid, w1_waitrequest, w1_readdatavalid, w2_waitrequest, w2_readdatavalid;
    wire p0_guard_reset, p0_reset, p0_drained, p0_read, p0_write, p0_waitrequest, p0_readdatavalid;
    wire [27:0] p0_address;
    wire [7:0] p0_burstcount;
    wire [127:0] p0_writedata, p0_readdata;
    wire [15:0] p0_byteenable;
    wire p1_guard_reset, p1_reset, p1_drained, p1_read, p1_write, p1_waitrequest, p1_readdatavalid;
    wire [28:0] p1_address;
    wire [7:0] p1_burstcount, p1_byteenable;
    wire [63:0] p1_writedata, p1_readdata;
    wire p2_guard_reset, p2_reset, p2_drained, p2_read, p2_write, p2_waitrequest, p2_readdatavalid;
    wire [28:0] p2_address;
    wire [7:0] p2_burstcount, p2_byteenable;
    wire [63:0] p2_writedata, p2_readdata;

    assign p0_reset = p0_guard_reset || restart_held[1];
    assign p1_reset = p1_guard_reset || restart_held[2];
    assign p2_reset = p2_guard_reset || restart_held[3];
    wire [27:0] machine_video;
    wire display_request, response_valid, response_error;
    wire [6:0] display_opcode;
    wire [7:0] display_index;
    wire [15:0] display_argument, response_data;
    // Pixel-clock HDMI raster progress (VSYNC + every 16 active lines) crossed into
    // machine_clk as 1-cycle beacon pulses so pc386_vga_scanout mirrors it into
    // slot 0 TRAILER+4 for CPU beam-racing without touching any other core or kernel.
    reg hdmi_vs_prev = 1'b0, hdmi_de_prev = 1'b0;
    reg [9:0] hdmi_line = 10'd720;
    (* preserve, dont_merge *) reg hdmi_vsync_toggle = 1'b0;
    (* preserve, dont_merge *) reg hdmi_line16_toggle = 1'b0;
    wire hdmi_vs_rise = machine_video[26] && !hdmi_vs_prev;
    wire hdmi_de_rise = machine_video[24] && !hdmi_de_prev;
    always @(posedge pixel_clk) begin
        hdmi_vs_prev <= machine_video[26];
        hdmi_de_prev <= machine_video[24];
        if (!pixel_reset_n) begin
            hdmi_line <= 10'd720;
        end else if (hdmi_vs_rise) begin
            hdmi_line <= 10'd725;
            hdmi_vsync_toggle <= ~hdmi_vsync_toggle;
        end else if (hdmi_de_rise) begin
            if (hdmi_line >= 10'd720) begin
                hdmi_line <= 10'd0;
                hdmi_line16_toggle <= ~hdmi_line16_toggle;
            end else begin
                if (hdmi_line < 10'd719 && hdmi_line[3:0] == 4'hF)
                    hdmi_line16_toggle <= ~hdmi_line16_toggle;
                hdmi_line <= hdmi_line + 10'd1;
            end
        end
    end
    // noprune/preserve: the 486DX has no native capture, so its scanout ignores the beacon and synthesis would
    // otherwise remove these stages; pc386-clocks.sdc names both stages on every model.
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
    // Explicit CPU-HDMI presenter suppression and capture format control
    // (MENU_CONTROL index=1, arg=0 release, arg=1 FVC1, arg=3 FVI1 compact index8).
    // Only suppresses pc386_presenter DDR fetches when CPU HDMI explicitly claims
    // scanout ownership (never from ui_active alone, so Tenfoot surround and room
    // overlays keep the machine picture visible behind alpha-0 cutouts).
    localparam [6:0] MENU_CONTROL_OPCODE = 7'h14;
    localparam [7:0] MENU_CONTROL_CPU_HDMI_INDEX = 8'd1;
    localparam [15:0] MENU_CONTROL_QUIESCE_ARG = 16'd0;
    localparam [15:0] MENU_ERROR_INVALID_ARGUMENT = 16'h0003;
    localparam [15:0] MENU_ERROR_INVALID_STATE = 16'h0004;
    wire cpu_hdmi_ctrl_req = display_request &&
        display_opcode == MENU_CONTROL_OPCODE &&
        display_index == MENU_CONTROL_CPU_HDMI_INDEX;
    (* preserve, noprune, dont_merge *) reg cpu_hdmi_owns_scanout = 1'b0;
    (* preserve, noprune, dont_merge *) reg cpu_hdmi_compact_index8 = 1'b0;
    (* preserve, noprune, dont_merge *) reg cpu_hdmi_crop_960 = 1'b0;
    reg cpu_hdmi_resp_valid = 1'b0, cpu_hdmi_resp_error = 1'b0;
    reg [15:0] cpu_hdmi_resp_data = 16'd0;
    always @(posedge machine_clk or negedge machine_reset_n) begin
        if (!machine_reset_n) begin
            cpu_hdmi_owns_scanout <= 1'b0;
            cpu_hdmi_compact_index8 <= 1'b0;
            cpu_hdmi_crop_960 <= 1'b0;
            cpu_hdmi_resp_valid <= 1'b0;
            cpu_hdmi_resp_error <= 1'b0;
            cpu_hdmi_resp_data <= 16'd0;
        end else begin
            if (display_quiesced ||
                (display_request && display_opcode == MENU_CONTROL_OPCODE &&
                 display_index == 8'd0 && display_argument == MENU_CONTROL_QUIESCE_ARG)) begin
                cpu_hdmi_owns_scanout <= 1'b0;
                cpu_hdmi_compact_index8 <= 1'b0;
                cpu_hdmi_crop_960 <= 1'b0;
            end
            if (!display_request) begin
                cpu_hdmi_resp_valid <= 1'b0;
            end else if (cpu_hdmi_ctrl_req && !cpu_hdmi_resp_valid) begin
                cpu_hdmi_resp_valid <= 1'b1;
                if (display_argument == 16'd0) begin
                    cpu_hdmi_owns_scanout <= 1'b0;
                    cpu_hdmi_compact_index8 <= 1'b0;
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
                        cpu_hdmi_compact_index8 <= display_argument[1];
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
    (* preserve, noprune *) reg suppress_presenter_pixel = 1'b0;
    (* preserve, noprune *) reg crop_960_pixel = 1'b0;
    always @(posedge pixel_clk) begin
        // Keep stage 0 reset-free (matching hdmi_vsync_sync / hdmi_line16_sync) so Quartus recognizes a pure 2-FF synchronizer.
        cpu_hdmi_owns_sync <= {cpu_hdmi_owns_sync[0], cpu_hdmi_owns_scanout};
        cpu_hdmi_crop_sync <= {cpu_hdmi_crop_sync[0], cpu_hdmi_crop_960};
        if (!pixel_reset_n) begin
            suppress_presenter_pixel <= 1'b0;
            crop_960_pixel <= 1'b0;
        end else begin
            suppress_presenter_pixel <= cpu_hdmi_owns_sync[1] && ui_active;
            crop_960_pixel <= cpu_hdmi_crop_sync[1] && cpu_hdmi_owns_sync[1];
        end
    end
    /* verilator lint_off PINCONNECTEMPTY */
    pc386_system system (
        .clk(machine_clk), .pixel_clk(pixel_clk), .pixel_locked(pixel_reset_n),
        .gpo(held_gpo), .build_id(BUILD_ID), .gpi(machine_gpi),
        .exec_reset(exec_reset), .ddr_hold(ddr_hold),
        .p0_reset(p0_reset), .p1_reset(p1_reset), .p2_reset(p2_reset),
        .video(machine_video), .sample(audio_sample), .status(), .debug_valid(), .debug_byte(),
        .display_request(display_request), .display_opcode(display_opcode), .display_index(display_index),
        .display_argument(display_argument), .display_response_valid(display_mux_response_valid),
        .display_response_error(display_mux_response_error), .display_response_data(display_mux_response_data),
        .display_quiesced(display_quiesced),
        // Suppress presenter DDR fetches only while CPU HDMI explicitly owns the active session plane.
        .suppress_presenter(suppress_presenter_pixel), .compact_index8(cpu_hdmi_compact_index8),
        .beacon_valid(beacon_valid), .beacon_word(beacon_word),
        .p0_address(p0_address), .p0_burstcount(p0_burstcount), .p0_read(p0_read), .p0_write(p0_write),
        .p0_writedata(p0_writedata), .p0_byteenable(p0_byteenable), .p0_waitrequest(p0_waitrequest),
        .p0_readdata(p0_readdata), .p0_readdatavalid(p0_readdatavalid),
        .p1_address(p1_address), .p1_burstcount(p1_burstcount), .p1_read(p1_read), .p1_write(p1_write),
        .p1_writedata(p1_writedata), .p1_byteenable(p1_byteenable), .p1_waitrequest(p1_waitrequest),
        .p1_readdata(p1_readdata), .p1_readdatavalid(p1_readdatavalid),
        .p2_address(p2_address), .p2_burstcount(p2_burstcount), .p2_read(p2_read), .p2_write(p2_write),
        .p2_writedata(p2_writedata), .p2_byteenable(p2_byteenable), .p2_waitrequest(p2_waitrequest),
        .p2_readdata(p2_readdata), .p2_readdatavalid(p2_readdatavalid)
    );
    /* verilator lint_on PINCONNECTEMPTY */
    fes_de25_hps_window window (
        .reset_n(machine_reset_n), .hold(window_hold), .grant_valid(grant_valid), .grant_base(grant_base),
        .fault_clear(fault_clear), .fault_port(fault_port), .fault_no_grant(fault_no_grant),
        .fault_outside(fault_outside),
        .p0_clk(machine_clk), .p0_reset(p0_guard_reset), .p0_drained(p0_drained),
        .p0_address(p0_address), .p0_burstcount(p0_burstcount), .p0_waitrequest(p0_waitrequest),
        .p0_readdata(p0_readdata), .p0_readdatavalid(p0_readdatavalid), .p0_read(p0_read),
        .p0_writedata(p0_writedata), .p0_byteenable(p0_byteenable), .p0_write(p0_write),
        .p1_clk(machine_clk), .p1_reset(p1_guard_reset), .p1_drained(p1_drained),
        .p1_address(p1_address), .p1_burstcount(p1_burstcount), .p1_waitrequest(p1_waitrequest),
        .p1_readdata(p1_readdata), .p1_readdatavalid(p1_readdatavalid), .p1_read(p1_read),
        .p1_writedata(p1_writedata), .p1_byteenable(p1_byteenable), .p1_write(p1_write),
        .p2_clk(machine_clk), .p2_reset(p2_guard_reset), .p2_drained(p2_drained),
        .p2_address(p2_address), .p2_burstcount(p2_burstcount), .p2_waitrequest(p2_waitrequest),
        .p2_readdata(p2_readdata), .p2_readdatavalid(p2_readdatavalid), .p2_read(p2_read),
        .p2_writedata(p2_writedata), .p2_byteenable(p2_byteenable), .p2_write(p2_write),
        .m0_address(w0_address), .m0_burstcount(w0_burstcount), .m0_read(w0_read), .m0_write(w0_write),
        .m0_writedata(w0_writedata), .m0_byteenable(w0_byteenable), .m0_waitrequest(w0_waitrequest),
        .m0_readdata(w0_readdata), .m0_readdatavalid(w0_readdatavalid),
        .m1_address(w1_address), .m1_burstcount(w1_burstcount), .m1_read(w1_read), .m1_write(w1_write),
        .m1_writedata(w1_writedata), .m1_byteenable(w1_byteenable), .m1_waitrequest(w1_waitrequest),
        .m1_readdata(w1_readdata), .m1_readdatavalid(w1_readdatavalid),
        .m2_address(w2_address), .m2_burstcount(w2_burstcount), .m2_read(w2_read), .m2_write(w2_write),
        .m2_writedata(w2_writedata), .m2_byteenable(w2_byteenable), .m2_waitrequest(w2_waitrequest),
        .m2_readdata(w2_readdata), .m2_readdatavalid(w2_readdatavalid)
    );
    wire unused = ^{win_response};
    // Keep the arbiter's replicated state out of the shell synchronizer's
    // cone. Release at the same edge as the window's three reset branches.
    wire arb_reset;
    fes_de25_pc386_reset_branch arb_reset_branch (
        .clk(machine_clk), .reset_n(machine_reset_n), .reset(arb_reset)
    );
    fes_de25_window_arbiter arbiter (
        .clk(machine_clk), .reset(arb_reset || restart_held[4]),
        .s0_address(w0_address), .s0_burstcount(w0_burstcount), .s0_read(w0_read), .s0_write(w0_write),
        .s0_writedata(w0_writedata), .s0_byteenable(w0_byteenable), .s0_waitrequest(w0_waitrequest),
        .s0_readdata(w0_readdata), .s0_readdatavalid(w0_readdatavalid),
        .s1_address(w1_address), .s1_burstcount(w1_burstcount), .s1_read(w1_read), .s1_write(w1_write),
        .s1_writedata(w1_writedata), .s1_byteenable(w1_byteenable), .s1_waitrequest(w1_waitrequest),
        .s1_readdata(w1_readdata), .s1_readdatavalid(w1_readdatavalid),
        .s2_address(w2_address), .s2_burstcount(w2_burstcount), .s2_read(w2_read), .s2_write(w2_write),
        .s2_writedata(w2_writedata), .s2_byteenable(w2_byteenable), .s2_waitrequest(w2_waitrequest),
        .s2_readdata(w2_readdata), .s2_readdatavalid(w2_readdatavalid),
        .m_address(win_address), .m_burstcount(win_burstcount), .m_read(win_read), .m_write(win_write),
        .m_writedata(win_writedata), .m_byteenable(win_byteenable), .m_waitrequest(win_waitrequest),
        .m_readdata(win_readdata), .m_readdatavalid(win_readdatavalid),
        .m_writeresponsevalid(win_writeresponsevalid), .idle(window_idle)
    );
    fes_de25_hps_window_control window_control (
        .clk_sys(clk_sys), .reset_n(reset_n), .address(window_address), .read(window_read),
        .write(window_write), .byteenable(window_byteenable), .writedata(window_writedata),
        .readdata(window_readdata), .readdatavalid(window_readdatavalid),
        .writeresponsevalid(window_writeresponsevalid), .response(window_response),
        .waitrequest(window_waitrequest), .machine_clk(machine_clk), .machine_reset_n(machine_reset_n),
        .grant_valid(grant_valid),
        .grant_base(grant_base), .fault_clear(fault_clear),
        .machine_drained(window_idle && p0_drained && p1_drained && p2_drained), .machine_held(window_hold),
        .fault_port(fault_port), .fault_no_grant(fault_no_grant), .fault_outside(fault_outside)
    );
    // The pc386 picture is 960x720 at the left 160, as on the DE10.
    // Early back-slot handoff (COMPLETE_FRAME_ACK=0) enables tear-free 60.0 Hz CPU scanout.
    /* verilator lint_off PINCONNECTEMPTY */
    fes_de25_session_display #(.BUILD_ID(BUILD_ID),
        .PICTURE_LEFT(16'd160), .PICTURE_TOP(16'd0),
        .PICTURE_WIDTH(16'd960), .PICTURE_HEIGHT(16'd720),
        .COMPLETE_FRAME_ACK(1'b0)) display (
        .clk_sys(machine_clk), .pixel_clk(pixel_clk), .reset_n(pixel_reset_n), .exec_reset(exec_reset),
        .clock_fault(display_clock_fault), .display_ready(video_ready), .stream_ready(stream_ready),
        .machine(machine_video), .crop_960(crop_960_pixel), .request(display_forward_request), .opcode(display_opcode),
        .index(display_index), .argument(display_argument), .response_valid(response_valid),
        .response_error(response_error), .response_data(response_data), .quiesced_sys(display_quiesced),
        .video(video), .ui_active(ui_active), .locked(), .faulted(display_faulted),
        .address(scanout_address), .read(scanout_read), .write(scanout_write),
        .byteenable(scanout_byteenable), .writedata(scanout_writedata),
        .readdata(scanout_readdata), .readdatavalid(scanout_readdatavalid),
        .writeresponsevalid(scanout_writeresponsevalid), .response(scanout_response),
        .waitrequest(scanout_waitrequest), .avm_address(avm_address), .avm_burstcount(avm_burstcount),
        .avm_read(avm_read), .avm_byteenable(avm_byteenable), .avm_waitrequest(avm_waitrequest),
        .avm_readdata(avm_readdata), .avm_readdatavalid(avm_readdatavalid), .avm_response(avm_response)
    );
    /* verilator lint_on PINCONNECTEMPTY */
endmodule

// HPS reset forces a hold even with the machine clock stopped. Only hand
// it back to the machine once the control block has synchronized a fresh
// grant and execution and the ports are already held. The normal machine
// hold can then open port 2 for ATA verification before Execution Release.
module fes_de25_pc386_reset_hold #(
    parameter integer COPIES = 1
) (
    input wire clk, machine_reset_n,
    input wire grant_valid, execution_held, ports_held,
    output wire [COPIES-1:0] held
);
    for (genvar n = 0; n < COPIES; n = n + 1) begin : local_hold
        (* preserve, dont_merge *) reg held_reg = 1'b1;
        always @(posedge clk or negedge machine_reset_n)
            if (!machine_reset_n) held_reg <= 1'b1;
            else if (grant_valid && execution_held && ports_held) held_reg <= 1'b0;
        assign held[n] = held_reg;
    end
endmodule

// Asynchronous assertion retains a reset pulse while the machine clock stops.
module fes_de25_pc386_reset_branch (
    input wire clk, reset_n,
    (* preserve, dont_merge *) output reg reset = 1'b1
);
    always @(posedge clk or negedge reset_n)
        if (!reset_n) reset <= 1'b1;
        else reset <= 1'b0;
endmodule

// SPDX-License-Identifier: GPL-2.0-or-later
// The FES CD-i 490 player with DE25 atomic control, the minimal clk_sys
// scanout display path, the board SDRAM (both chips: the DRAM in one, the
// system ROM in the other) and raw-frame FVC1 (BGRX8888) HPS DDR capture, a
// field at a time, for Cortex-A76 CPU HDMI scaling and overlay compositing.
// The HPS DDR window's three ports (pc386's window and arbiter): port 0 the
// capture's 128-bit write bursts, port 1 the disc's 64-bit reads and writes of
// the runtime's CD page and ring, port 2 the sound's record, the PCM1 ring the
// runtime's network audio stream reads on any core. No more than
// WRITES_OWED write bursts are left unanswered on the window master (the
// bridge takes 16): a new one waits at its start.
// machine_clk is the player's 30 MHz; the SDRAM conduit brings the
// controller's 90 MHz (mem_clk, rising edges on machine_clk's) and its read
// capture clock (cap_clk) from the same PLL.
`include "fes_application.vh"
`include "fes_pc386_atapi_cd.vh"
module fes_de25_cdi_standard #(
    parameter [127:0] BUILD_ID = 128'd0
) (
    input wire clk_sys, machine_clk, mem_clk, cap_clk, pixel_clk, reset_n, scanout_reset_n, pixel_reset_n, machine_reset_n,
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
    // The window master in machine_clk (128-bit F2SDRAM).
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
    output wire signed [15:0] audio_left, audio_right,
    // Mute level for the audio serializer: any machine hold.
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
    wire p0_reset, p0_drained, p1_reset, p1_drained, p2_reset, p2_drained;
    wire mailbox_exec_reset;
    wire [2:0] restart_held;
    fes_de25_window_reset_hold #(.COPIES(3)) reset_hold (
        .clk(machine_clk), .machine_reset_n(machine_reset_n),
        .grant_valid(grant_valid), .execution_held(mailbox_exec_reset),
        .ports_held(p0_drained && p1_drained && p2_drained), .held(restart_held)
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

    wire         cap_line_we, cap_frame_done, cap_frame_interlaced, cap_frame_field;
    wire [9:0]   cap_line_y, cap_frame_width, cap_frame_height;
    wire [7:0]   cap_line_beat, cap_frame_beats;
    wire [127:0] cap_line_data;
    reg  [63:0]  machine_clocks = 64'd0;
    always @(posedge machine_clk) machine_clocks <= machine_clocks + 64'd1;

    // pc386's window takes the DE10 window's addresses (FES_APPLICATION_HPS_DDR_WINDOW_BASE on).
    // This file is plain Verilog (the component adds it as VERILOG): no casts.
    localparam [31:0] CD_BASE = `FES_APPLICATION_HPS_DDR_WINDOW_BASE + `FES_PC386_ATAPI_CD_CONTROL_OFFSET;
    localparam [27:0] WINDOW_BASE_BEAT = `FES_APPLICATION_HPS_DDR_WINDOW_BASE >> 4;
    fes_cdi_core #(.BUILD_ID(BUILD_ID), .CD_BASE(CD_BASE)) core (
        .clk(machine_clk), .mem_clk(mem_clk), .cap_clk(cap_clk),
        .cold_reset(!machine_reset_n), .reset_hold(core_reset_hold),
        .gpo(machine_gpo), .gpi(machine_gpi), .exec_reset(mailbox_exec_reset),
        .machine_held(exec_reset),
        .cap_line_we(cap_line_we), .cap_line_y(cap_line_y), .cap_line_beat(cap_line_beat),
        .cap_line_data(cap_line_data), .cap_frame_done(cap_frame_done),
        .cap_frame_width(cap_frame_width), .cap_frame_height(cap_frame_height),
        .cap_frame_beats(cap_frame_beats),
        .cap_frame_interlaced(cap_frame_interlaced), .cap_frame_field(cap_frame_field),
        .audio_left(audio_left), .audio_right(audio_right), .display_request(display_request),
        .display_opcode(display_opcode), .display_index(display_index), .display_argument(display_argument),
        .display_response_valid(display_mux_response_valid),
        .display_response_error(display_mux_response_error),
        .display_response_data(display_mux_response_data),
        .display_quiesced(display_quiesced),
        .dram_clk(dram_clk), .dram_cke(dram_cke), .dram_addr(dram_addr), .dram_ba(dram_ba),
        .dram_cs_n(dram_cs_n), .dram_dqm(dram_dqm), .dram_ras_n(dram_ras_n), .dram_cas_n(dram_cas_n),
        .dram_we_n(dram_we_n), .dq_i(dram_dq_i), .dq_o(dram_dq_o), .dq_oe(dram_dq_oe),
        .cd_hold(p1_reset), .cd_address(p1_address), .cd_read(p1_read), .cd_write(p1_write),
        .cd_writedata(p1_writedata), .cd_byteenable(p1_byteenable), .cd_waitrequest(p1_waitrequest),
        .cd_readdatavalid(p1_readdatavalid), .cd_readdata(p1_readdata)
    );

    // The sound as the HDMI output gets it, 48000 times a second (machine_clk
    // over 625), left and right averaged: a PCM1 block is mono. The record
    // never holds the player up; a block DDR has no time for is dropped whole.
    localparam [9:0] RECORD_CLOCKS = 10'd625;
    reg  [9:0]         record_count = 10'd0;
    reg                record_valid = 1'b0;
    reg  signed [15:0] record_sample = 16'sd0;
    wire signed [16:0] record_sum = {audio_left[15], audio_left} + {audio_right[15], audio_right};
    always @(posedge machine_clk) begin
        record_valid <= record_count == RECORD_CLOCKS - 10'd1;
        record_count <= record_count == RECORD_CLOCKS - 10'd1 ? 10'd0 : record_count + 10'd1;
        record_sample <= record_sum[16:1];
    end
    wire [28:0] p2_address;
    wire        p2_write, p2_waitrequest;
    wire [7:0]  p2_burstcount, p2_byteenable;
    wire [63:0] p2_writedata;
    /* verilator lint_off PINCONNECTEMPTY */
    pc386_native_pcm record (
        .clk(machine_clk), .reset(p2_reset), .system_clocks(machine_clocks),
        .sample_valid(record_valid), .sample(record_sample),
        .s_address(29'd0), .s_burstcount(8'd1), .s_byteenable(8'd0), .s_read(1'b0), .s_write(1'b0),
        .s_writedata(64'd0), .s_waitrequest(), .s_readdatavalid(),
        .m_address(p2_address), .m_burstcount(p2_burstcount), .m_byteenable(p2_byteenable),
        .m_read(), .m_write(p2_write), .m_writedata(p2_writedata),
        .m_waitrequest(p2_waitrequest), .m_readdatavalid(1'b0)
    );
    /* verilator lint_on PINCONNECTEMPTY */

    wire [28:0] p1_address;
    wire        p1_read, p1_write, p1_waitrequest, p1_readdatavalid;
    wire [63:0] p1_writedata, p1_readdata;
    wire [7:0]  p1_byteenable;
    wire [27:0] p0_address;
    wire [7:0]  p0_burstcount;
    wire        p0_write, p0_waitrequest;
    wire [127:0] p0_writedata;
    wire [15:0] p0_byteenable;

    /* verilator lint_off PINCONNECTEMPTY */
    fes_de25_raw_capture_dyn #(
        .CAPTURE_BASE(28'h000A0000), .SLOT_WORDS(28'h00020000),
        .STRIDE_WORDS(16'd200), .PALETTE_WORDS(7'd0),
        .LINE_BEAT_BITS(8), .META_BITS(1),
        .FORMAT_MAGIC(32'h31435646)
    ) raw_capture (
        .clk(machine_clk), .reset(p0_reset),
        .line_we(cap_line_we), .line_y(cap_line_y), .line_beat(cap_line_beat),
        .line_data(cap_line_data), .frame_done(cap_frame_done),
        .frame_width(cap_frame_width), .frame_height(cap_frame_height),
        .frame_beats(cap_frame_beats), .frame_meta(1'b0),
        .frame_interlaced(cap_frame_interlaced), .frame_field(cap_frame_field),
        .active_meta(), .pal_beat(), .pal_data(128'd0),
        .beacon_valid(beacon_valid), .beacon_word(beacon_word),
        .clocks(machine_clocks),
        .avm_address(p0_address), .avm_burstcount(p0_burstcount),
        .avm_write(p0_write), .avm_writedata(p0_writedata),
        .avm_byteenable(p0_byteenable), .avm_waitrequest(p0_waitrequest)
    );
    /* verilator lint_on PINCONNECTEMPTY */

    wire [31:0]  w0_address, w1_address, w2_address, m_address;
    wire [7:0]   w0_burstcount, w1_burstcount, w2_burstcount, m_burstcount;
    wire         w0_read, w0_write, w0_waitrequest, w0_readdatavalid;
    wire         w1_read, w1_write, w1_waitrequest, w1_readdatavalid;
    wire         w2_read, w2_write, w2_waitrequest, w2_readdatavalid;
    wire [127:0] w0_writedata, w0_readdata;
    wire [63:0]  w1_writedata, w1_readdata, w2_writedata, w2_readdata;
    wire [15:0]  w0_byteenable;
    wire [7:0]   w1_byteenable, w2_byteenable;
    wire         m_read, m_write, m_waitrequest;
    wire [127:0] m_writedata;
    wire [15:0]  m_byteenable;
    /* verilator lint_off PINCONNECTEMPTY */
    fes_de25_hps_window window (
        .reset_n(machine_reset_n), .hold(window_hold), .grant_valid(grant_valid), .grant_base(grant_base),
        .fault_clear(fault_clear), .fault_port(fault_port), .fault_no_grant(fault_no_grant),
        .fault_outside(fault_outside),
        .p0_clk(machine_clk), .p0_reset(p0_reset), .p0_drained(p0_drained),
        .p0_address(p0_address + WINDOW_BASE_BEAT),
        .p0_burstcount(p0_burstcount), .p0_waitrequest(p0_waitrequest),
        .p0_readdata(), .p0_readdatavalid(), .p0_read(1'b0),
        .p0_writedata(p0_writedata), .p0_byteenable(p0_byteenable), .p0_write(p0_write),
        .p1_clk(machine_clk), .p1_reset(p1_reset), .p1_drained(p1_drained),
        .p1_address(p1_address), .p1_burstcount(8'd1), .p1_waitrequest(p1_waitrequest),
        .p1_readdata(p1_readdata), .p1_readdatavalid(p1_readdatavalid), .p1_read(p1_read),
        .p1_writedata(p1_writedata), .p1_byteenable(p1_byteenable), .p1_write(p1_write),
        .p2_clk(machine_clk), .p2_reset(p2_reset), .p2_drained(p2_drained),
        .p2_address(p2_address), .p2_burstcount(p2_burstcount), .p2_waitrequest(p2_waitrequest),
        .p2_readdata(), .p2_readdatavalid(), .p2_read(1'b0),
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
    /* verilator lint_on PINCONNECTEMPTY */
    // The arbiter's reset: the window's, released on machine_clk.
    (* preserve, dont_merge *) reg [1:0] arb_release = 2'b00;
    always @(posedge machine_clk or negedge machine_reset_n)
        if (!machine_reset_n) arb_release <= 2'b00;
        else arb_release <= {arb_release[0], 1'b1};
    wire arb_idle;
    fes_de25_window_arbiter arbiter (
        .clk(machine_clk), .reset(!arb_release[1] || restart_held[2]),
        .s0_address(w0_address), .s0_burstcount(w0_burstcount), .s0_read(w0_read), .s0_write(w0_write),
        .s0_writedata(w0_writedata), .s0_byteenable(w0_byteenable), .s0_waitrequest(w0_waitrequest),
        .s0_readdata(w0_readdata), .s0_readdatavalid(w0_readdatavalid),
        .s1_address(w1_address), .s1_burstcount(w1_burstcount), .s1_read(w1_read), .s1_write(w1_write),
        .s1_writedata(w1_writedata), .s1_byteenable(w1_byteenable), .s1_waitrequest(w1_waitrequest),
        .s1_readdata(w1_readdata), .s1_readdatavalid(w1_readdatavalid),
        .s2_address(w2_address), .s2_burstcount(w2_burstcount), .s2_read(w2_read), .s2_write(w2_write),
        .s2_writedata(w2_writedata), .s2_byteenable(w2_byteenable), .s2_waitrequest(w2_waitrequest),
        .s2_readdata(w2_readdata), .s2_readdatavalid(w2_readdatavalid),
        .m_address(m_address), .m_burstcount(m_burstcount), .m_read(m_read), .m_write(m_write),
        .m_writedata(m_writedata), .m_byteenable(m_byteenable), .m_waitrequest(m_waitrequest),
        .m_readdata(win_readdata), .m_readdatavalid(win_readdatavalid),
        .m_writeresponsevalid(win_writeresponsevalid), .idle(arb_idle)
    );
    // At most WRITES_OWED write bursts unanswered: a write burst's first beat
    // waits while that many are owed; reads and a burst's later beats do not.
    localparam [4:0] WRITES_OWED = 5'd12;
    reg [4:0] writes_owed = 5'd0;
    reg [7:0] beats_left = 8'd0;
    wire      burst_start = beats_left == 8'd0;
    wire      write_stall = m_write && burst_start && writes_owed >= WRITES_OWED;
    wire      write_beat = win_write && !win_waitrequest;
    assign win_address = m_address;
    assign win_burstcount = m_burstcount;
    assign win_read = m_read;
    assign win_write = m_write && !write_stall;
    assign win_writedata = m_writedata;
    assign win_byteenable = m_byteenable;
    assign m_waitrequest = win_waitrequest || write_stall;
    always @(posedge machine_clk) begin
        if (!arb_release[1] || restart_held[2]) begin
            writes_owed <= 5'd0;
            beats_left <= 8'd0;
        end else begin
            if (write_beat) beats_left <= burst_start ? m_burstcount - 8'd1 : beats_left - 8'd1;
            writes_owed <= writes_owed + {4'd0, write_beat && burst_start} - {4'd0, win_writeresponsevalid};
        end
    end
    assign window_idle = arb_idle;

    wire unused = ^{win_response};
    fes_de25_hps_window_control window_control (
        .clk_sys(clk_sys), .reset_n(reset_n), .address(window_address), .read(window_read),
        .write(window_write), .byteenable(window_byteenable), .writedata(window_writedata),
        .readdata(window_readdata), .readdatavalid(window_readdatavalid),
        .writeresponsevalid(window_writeresponsevalid), .response(window_response),
        .waitrequest(window_waitrequest), .machine_clk(machine_clk), .machine_reset_n(machine_reset_n),
        .grant_valid(grant_valid), .grant_base(grant_base), .fault_clear(fault_clear),
        .machine_drained(window_idle && p0_drained && p1_drained && p2_drained), .machine_held(window_hold),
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

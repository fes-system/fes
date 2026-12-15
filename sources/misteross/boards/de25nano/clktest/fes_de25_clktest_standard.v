// SPDX-License-Identifier: GPL-2.0-or-later
// Managed DE25 clock-synthesis test core: standard computer transport +
// session display shell measuring both Cascaded IOPLL and IOPLL+DPS outputs
// against the 100 MHz clk_sys reference.
module fes_de25_clktest_standard #(
    parameter [127:0] BUILD_ID        = 128'd0,
    parameter integer GATE_CYCLES     = 100_000_000,
    parameter [31:0]  SCALE_MUL       = 32'd1,
    parameter [31:0]  TARGET_HZ       = 32'd12_288_000,
    parameter [31:0]  TOLERANCE_HZ    = 32'd5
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
    input  wire [5:0]  telemetry_address,
    input  wire        telemetry_read,
    input  wire        telemetry_write,
    input  wire [3:0]  telemetry_byteenable,
    input  wire [31:0] telemetry_writedata,
    output reg  [31:0] telemetry_readdata = 32'd0,
    output reg         telemetry_readdatavalid = 1'b0,
    output reg         telemetry_writeresponsevalid = 1'b0,
    output wire        telemetry_waitrequest,
    output wire [1:0]  telemetry_response,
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
    output wire signed [15:0] audio_sample,
    output wire        exec_reset,
    // Dual clock-synthesis measurement & control conduit
    input  wire        base_clk,
    input  wire        cascade_clk,
    input  wire        dps_clk,
    input  wire        pll1_locked,
    input  wire        cascade_locked,
    input  wire        hvio_init_done,
    input  wire        dps_overrun,
    input  wire        dps_step_toggle,
    input  wire [31:0] hvio_init_shadow,
    input  wire [79:0] hvio_init_rd_raw,
    output reg         dps_enable = 1'b1,
    // Read-only observations
    output wire        ui_active,
    output wire        display_faulted,
    output wire        display_quiesced,
    output wire        casc_pass,
    output wire        casc_fail,
    output wire        dps_pass,
    output wire        dps_fail,
    output wire [31:0] base_hz_obs,
    output wire [31:0] cascade_hz_obs,
    output wire [31:0] dps_hz_obs
);
    wire [31:0] gpo, gpi, machine_gpo, machine_gpi;
    wire transport_ready, transport_fault;

    (* preserve, dont_merge *) reg transport_ready_source = 1'b0;
    always @(posedge clk_sys) transport_ready_source <= transport_ready;
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)
    reg [1:0] transport_ready_sync = 2'b00;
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

    wire [27:0] machine_video, scanout_video;
    wire        display_request, response_valid, response_error;
    wire [6:0]  display_opcode;
    wire [7:0]  display_index;
    wire [15:0] display_argument, response_data;
    wire [15:0] controller_buttons;

    (* preserve, dont_merge *) reg ui_active_source = 1'b0;
    always @(posedge clk_sys)
        ui_active_source <= ui_active && !display_faulted;
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)
    reg [1:0] ui_active_mux_sync = 2'b00;
    always @(posedge pixel_clk)
        ui_active_mux_sync <= {ui_active_mux_sync[0], ui_active_source};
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
                show_ui <= ui_active_mux_sync[1];
            end
            video_mux <= (!raster_aligned || show_ui) ? scanout_video : machine_video;
        end
    end
    assign video = video_mux;
    assign {video_vs, video_hs, video_de, video_rgb} = video[26:0];
    assign audio_sample = 16'sd0;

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
    fes_computer_mailbox_core #(
        .ENABLE_KEYBOARD(1), .ENABLE_PORTS(1), .ENABLE_AUDIO(1),
        .ENABLE_SESSION_DISPLAY(1), .ENABLE_HPS_DDR_WINDOW(0)
    ) gp_mailbox (
        .clk(machine_clk), .gpo(machine_gpo), .build_id(BUILD_ID), .gpi(machine_gpi),
        .exec_reset(exec_reset), .keyboard_rows(), .controller_buttons(controller_buttons),
        .mouse_valid(), .mouse_dx(), .mouse_dy(), .mouse_buttons(), .mouse_ready(1'b0),
        .media_write_addr(), .media_write_data(), .media_write_enable(), .media_write_unit(),
        .media_write_ready(1'b1), .media_write_busy(1'b0), .media_changed(1'b0),
        .media_reset(1'b0), .media_frozen(), .media_read_req(), .media_read_addr(),
        .media_read_ready(1'b0), .media_read_data(8'd0), .save_ready(1'b0),
        .save_busy(1'b0), .save_size(15'd0), .unit0_state(), .unit0_size(),
        .unit1_state(), .unit1_size(), .display_request(display_request),
        .display_opcode(display_opcode), .display_index(display_index),
        .display_argument(display_argument), .display_response_valid(response_valid),
        .display_response_error(response_error), .display_response_data(response_data),
        .display_quiesced(display_quiesced), .storage_request(), .storage_opcode(),
        .storage_index(), .storage_argument(), .storage_response_valid(1'b0),
        .storage_response_error(1'b0), .storage_response_data(16'd0), .execution_accepted()
    );

    // Controller button 0 and MMIO CSR toggle DPS pull on/off at runtime in machine_clk.
    (* preserve, dont_merge *) reg dps_ctrl_en_src = 1'b1;
    always @(posedge clk_sys) begin
        if (!reset_n)
            dps_ctrl_en_src <= 1'b1;
        else if (telemetry_write && telemetry_address[5:2] == 4'hD && telemetry_byteenable[0])
            dps_ctrl_en_src <= telemetry_writedata[0];
    end

    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)
    reg [1:0] dps_ctrl_sync = 2'b11;
    reg btn0_prev = 1'b0;
    reg btn0_toggle = 1'b0;
    always @(posedge machine_clk) begin
        dps_ctrl_sync <= {dps_ctrl_sync[0], dps_ctrl_en_src};
        btn0_prev     <= controller_buttons[0];
        if (!transport_ready_sync[1]) begin
            btn0_toggle <= 1'b0;
            dps_enable  <= 1'b1;
        end else begin
            if (controller_buttons[0] && !btn0_prev)
                btn0_toggle <= ~btn0_toggle;
            dps_enable <= dps_ctrl_sync[1] ^ btn0_toggle;
        end
    end
    (* preserve, dont_merge *) reg dps_en_source = 1'b1;
    always @(posedge machine_clk) dps_en_source <= dps_enable;

    // Synchronize PLL/DPS status bits and step toggle into clk_sys.
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)
    reg [1:0] pll1_lock_sync = 0, casc_lock_sync = 0, hvio_init_sync = 0,
              dps_over_sync = 0, dps_en_sync = 2'b11, step_tog_sync = 0;
    reg       step_tog_prev = 1'b0;
    reg       hvio_init_prev = 1'b0;
    reg [31:0] dps_steps_sys = 32'd0;
    (* preserve, dont_merge *) reg [31:0] init_shadow_sys = 32'd0;
    (* preserve, dont_merge *) reg [79:0] init_rd_raw_sys = 80'd0;

    always @(posedge clk_sys or negedge reset_n) begin
        if (!reset_n) begin
            pll1_lock_sync  <= 2'b00;
            casc_lock_sync  <= 2'b00;
            hvio_init_sync  <= 2'b00;
            dps_over_sync   <= 2'b00;
            dps_en_sync     <= 2'b11;
            step_tog_sync   <= 2'b00;
            step_tog_prev   <= 1'b0;
            hvio_init_prev  <= 1'b0;
            dps_steps_sys   <= 32'd0;
            init_shadow_sys <= 32'd0;
            init_rd_raw_sys <= 80'd0;
        end else begin
            pll1_lock_sync <= {pll1_lock_sync[0], pll1_locked};
            casc_lock_sync <= {casc_lock_sync[0], cascade_locked};
            hvio_init_sync <= {hvio_init_sync[0], hvio_init_done};
            dps_over_sync  <= {dps_over_sync[0],  dps_overrun};
            dps_en_sync    <= {dps_en_sync[0],    dps_en_source};
            step_tog_sync  <= {step_tog_sync[0],  dps_step_toggle};
            hvio_init_prev <= hvio_init_sync[1];
            if (hvio_init_sync[1] && !hvio_init_prev) begin
                init_shadow_sys       <= hvio_init_shadow;
                init_rd_raw_sys[39:0] <= hvio_init_rd_raw[39:0];
            end
            if (step_tog_sync[1] != step_tog_prev) begin
                step_tog_prev <= step_tog_sync[1];
                if (dps_steps_sys == 32'd0)
                    init_rd_raw_sys[79:40] <= hvio_init_rd_raw[79:40];
                dps_steps_sys <= dps_steps_sys + 32'd1;
            end
        end
    end

    // Measure BASE, CASCADE, and DPS clocks concurrently against clk_sys.
    wire [31:0] base_cnt, casc_cnt, dps_cnt;
    wire        base_valid, casc_valid, dps_valid;
    wire        base_alive, casc_alive, dps_alive;

    fes_clock_measure #(.GATE_CYCLES(GATE_CYCLES)) meter_base (
        .ref_clk(clk_sys), .ref_rst_n(reset_n), .meas_clk(base_clk),
        .freq_count(base_cnt), .sample_valid(base_valid), .sample_seq(), .meas_alive(base_alive)
    );
    fes_clock_measure #(.GATE_CYCLES(GATE_CYCLES)) meter_cascade (
        .ref_clk(clk_sys), .ref_rst_n(reset_n), .meas_clk(cascade_clk),
        .freq_count(casc_cnt), .sample_valid(casc_valid), .sample_seq(), .meas_alive(casc_alive)
    );
    fes_clock_measure #(.GATE_CYCLES(GATE_CYCLES)) meter_dps (
        .ref_clk(clk_sys), .ref_rst_n(reset_n), .meas_clk(dps_clk),
        .freq_count(dps_cnt), .sample_valid(dps_valid), .sample_seq(), .meas_alive(dps_alive)
    );

    wire [31:0] base_hz = base_cnt * SCALE_MUL;
    wire [31:0] casc_hz = casc_cnt * SCALE_MUL;
    wire [31:0] dps_hz  = dps_cnt  * SCALE_MUL;

    assign base_hz_obs    = base_hz;
    assign cascade_hz_obs = casc_hz;
    assign dps_hz_obs     = dps_hz;

    function [31:0] abs_diff32;
        input [31:0] a;
        input [31:0] b;
        begin
            abs_diff32 = (a >= b) ? (a - b) : (b - a);
        end
    endfunction

    reg casc_pass_r = 1'b0, casc_fail_r = 1'b0;
    reg dps_pass_r  = 1'b0, dps_fail_r  = 1'b0;
    reg casc_seen_r = 1'b0, dps_seen_r  = 1'b0;
    reg [31:0] base_samples = 32'd0, casc_samples = 32'd0, dps_samples = 32'd0;

    always @(posedge clk_sys or negedge reset_n) begin
        if (!reset_n) begin
            casc_pass_r  <= 1'b0;
            casc_fail_r  <= 1'b0;
            dps_pass_r   <= 1'b0;
            dps_fail_r   <= 1'b0;
            casc_seen_r  <= 1'b0;
            dps_seen_r   <= 1'b0;
            base_samples <= 32'd0;
            casc_samples <= 32'd0;
            dps_samples  <= 32'd0;
        end else begin
            if (base_valid) base_samples <= base_samples + 32'd1;
            if (casc_valid) casc_samples <= casc_samples + 32'd1;
            if (dps_valid)  dps_samples  <= dps_samples + 32'd1;
            if (casc_valid) begin
                if (casc_lock_sync[1] && casc_alive) begin
                    casc_seen_r <= 1'b1;
                    if (abs_diff32(casc_hz, TARGET_HZ) <= TOLERANCE_HZ) begin
                        casc_pass_r <= 1'b1;
                        casc_fail_r <= 1'b0;
                    end else begin
                        casc_pass_r <= 1'b0;
                        casc_fail_r <= 1'b1;
                    end
                end else if (casc_seen_r && (!casc_lock_sync[1] || !casc_alive)) begin
                    casc_pass_r <= 1'b0;
                    casc_fail_r <= 1'b1;
                end
            end

            if (dps_valid) begin
                if (pll1_lock_sync[1] && hvio_init_sync[1] && dps_en_sync[1] && dps_alive) begin
                    dps_seen_r <= 1'b1;
                    if (!dps_over_sync[1] && abs_diff32(dps_hz, TARGET_HZ) <= TOLERANCE_HZ) begin
                        dps_pass_r <= 1'b1;
                        dps_fail_r <= 1'b0;
                    end else begin
                        dps_pass_r <= 1'b0;
                        dps_fail_r <= 1'b1;
                    end
                end else if (!dps_en_sync[1]) begin
                    dps_pass_r <= 1'b0;
                    dps_fail_r <= 1'b0;
                    dps_seen_r <= 1'b0;
                end else if (dps_seen_r && (!pll1_lock_sync[1] || !dps_alive || dps_over_sync[1])) begin
                    dps_pass_r <= 1'b0;
                    dps_fail_r <= 1'b1;
                end
            end
        end
    end

    assign casc_pass = casc_pass_r;
    assign casc_fail = casc_fail_r;
    assign dps_pass  = dps_pass_r;
    assign dps_fail  = dps_fail_r;

    // ui_active and display_faulted are already in clk_sys on minimal scanout.
    // 64-byte LWH2F read-only telemetry + DPS runtime control CSR (offset 0x10400).
    assign telemetry_waitrequest = 1'b0;
    assign telemetry_response    = 2'b00;
    always @(posedge clk_sys) begin
        if (!reset_n) begin
            telemetry_readdatavalid      <= 1'b0;
            telemetry_writeresponsevalid <= 1'b0;
            telemetry_readdata           <= 32'd0;
        end else begin
            telemetry_readdatavalid      <= telemetry_read;
            telemetry_writeresponsevalid <= telemetry_write;
            if (telemetry_read) begin
                case (telemetry_address[5:2])
                    4'h0: telemetry_readdata <= 32'h434C_4B54; // "CLKT"
                    4'h1: telemetry_readdata <= 32'h0001_0004; // v1.4 (HVIO C-div 83<->84 modulation)
                    4'h2: telemetry_readdata <= {
                        18'd0,
                        display_faulted,
                        ui_active,
                        dps_alive,
                        casc_alive,
                        base_alive,
                        dps_en_sync[1],
                        dps_over_sync[1],
                        hvio_init_sync[1],
                        casc_lock_sync[1],
                        pll1_lock_sync[1],
                        dps_fail_r,
                        dps_pass_r,
                        casc_fail_r,
                        casc_pass_r
                    };
                    4'h3: telemetry_readdata <= TARGET_HZ;
                    4'h4: telemetry_readdata <= base_hz;
                    4'h5: telemetry_readdata <= casc_hz;
                    4'h6: telemetry_readdata <= dps_hz;
                    4'h7: telemetry_readdata <= dps_steps_sys;
                    4'h8: telemetry_readdata <= {8'd0, dps_samples[7:0], casc_samples[7:0], base_samples[7:0]};
                    4'h9: telemetry_readdata <= init_shadow_sys;
                    4'hA: telemetry_readdata <= init_rd_raw_sys[31:0];
                    4'hB: telemetry_readdata <= init_rd_raw_sys[63:32];
                    4'hC: telemetry_readdata <= BUILD_ID[31:0];
                    4'hD: telemetry_readdata <= {31'd0, dps_ctrl_en_src};
                    4'hE: telemetry_readdata <= {16'd0, init_rd_raw_sys[79:64]};
                    4'hF: telemetry_readdata <= GATE_CYCLES;
                    default: telemetry_readdata <= 32'd0;
                endcase
            end
        end
    end

    fes_de25_clktest_video status_video (
        .clk_sys     (clk_sys),
        .reset_n     (reset_n),
        .pixel_clk   (pixel_clk),
        .sync_en     (1'b1),
        .sync_vs_fall(sync_vs_fall),
        .base_hz     (base_hz),
        .cascade_hz  (casc_hz),
        .dps_hz      (dps_hz),
        .dps_steps   (dps_steps_sys),
        .base_alive  (base_alive),
        .casc_alive  (casc_alive),
        .dps_alive   (dps_alive),
        .casc_pass   (casc_pass_r),
        .casc_fail   (casc_fail_r),
        .dps_pass    (dps_pass_r),
        .dps_fail    (dps_fail_r),
        .pll1_lock   (pll1_lock_sync[1]),
        .casc_lock   (casc_lock_sync[1]),
        .hvio_init   (hvio_init_sync[1]),
        .dps_overrun (dps_over_sync[1]),
        .dps_en      (dps_en_sync[1]),
        .video       (machine_video)
    );

    fes_de25_min_session_display #(
        .BUILD_ID(BUILD_ID),
        .PICTURE_LEFT(16'd160), .PICTURE_TOP(16'd0),
        .PICTURE_WIDTH(16'd960), .PICTURE_HEIGHT(16'd720)
    ) display (
        .machine_clk(machine_clk), .clk_sys(clk_sys), .reset_n(scanout_reset_n),
        .pixel_clk(pixel_clk), .pixel_reset_n(pixel_reset_n), .exec_reset(exec_reset),
        .clock_fault(display_clock_fault), .display_ready(video_ready), .stream_ready(stream_ready),
        .crop_960(1'b0),
        .request(display_request), .opcode(display_opcode),
        .index(display_index), .argument(display_argument), .response_valid(response_valid),
        .response_error(response_error), .response_data(response_data), .quiesced_sys(display_quiesced),
        .video(scanout_video), .video_rgb(), .video_de(), .video_hs(), .video_vs(),
        .hdmi_vsync_toggle(), .hdmi_line16_toggle(),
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

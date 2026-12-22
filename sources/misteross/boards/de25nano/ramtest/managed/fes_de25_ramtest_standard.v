// SPDX-License-Identifier: GPL-2.0-or-later
// Managed DE25 board-SDRAM smoke: existing computer transport, allocated
// session display and board SDRAM controller, with a drain-aware Hold guard.
// The tester has no HPS DDR master and never claims either LPDDR bank.
// fes_de25_ramtest_sdram.vh gives the model's SDRAM rate, CAS latency, read
// capture and power-up wait; the machine clock runs at that rate.
// A sweep model (FES_RAMTEST_SDRAM_SWEEP) measures the read window first:
// fes_de25_ramtest_sweep moves the capture clock through the machine PLL's
// reconfiguration bus, finds the window, leaves the clock in its middle and
// only then lets the scan start; the screen shows the eye.
`include "fes_de25_ramtest_sdram.vh"
module fes_de25_ramtest_standard #(
    parameter [127:0] BUILD_ID = 128'd0,
    parameter integer SDRAM_CLK_PS = `FES_RAMTEST_SDRAM_CLK_PS,
    parameter integer SDRAM_CAS = `FES_RAMTEST_SDRAM_CAS,
    parameter integer SDRAM_READ_SAMPLE_PS = `FES_RAMTEST_SDRAM_READ_SAMPLE_PS,
    parameter integer SDRAM_CAPTURE_PS = `FES_RAMTEST_SDRAM_CAPTURE_PS,
    parameter integer SDRAM_POWERUP_CYCLES = `FES_RAMTEST_SDRAM_POWERUP_CYCLES,
    // The screen's rate and CAS latency, 14 characters.
    parameter [8*14-1:0] SDRAM_LABEL = `FES_RAMTEST_SDRAM_LABEL,
    parameter [31:0] SDRAM_TEST_BYTES = 32'h08000000,
    // Whole scans in one run: enough that the screen shows RUNNING for a while.
    parameter integer SDRAM_SCANS = 4
) (
    // Board-owned releases are qualified independently in their clock domains.
    input wire clk_sys, machine_clk, pixel_clk, reset_n, pixel_reset_n, scanout_reset_n,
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
    input wire dram_cap_clk,
`ifdef FES_RAMTEST_SDRAM_SWEEP
    // The machine PLL's HVIO reconfiguration bus, on the machine clock, and its lock.
    output wire [8:0] pll_avl_address,
    output wire pll_avl_read, pll_avl_write,
    output wire [7:0] pll_avl_writedata,
    input wire [7:0] pll_avl_readdata,
    input wire pll_locked,
`endif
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
    wire core_reset_hold = !transport_ready_sync[1];
    // The board reset asserts the SDRAM controller's reset at once and
    // releases it on the machine clock.
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *) reg [1:0] machine_release = 2'b00;
    always @(posedge machine_clk or negedge reset_n)
        if (!reset_n) machine_release <= 2'b00;
        else machine_release <= {machine_release[0], 1'b1};
    wire machine_reset_n = machine_release[1];
`ifdef FES_RAMTEST_SDRAM_SWEEP
    // The SDRAM controller leaves reset only once the capture stepper's ready
    // (the machine PLL's lock, already brought onto the machine clock, with
    // its reconfiguration bus set up) has held for 2^17 machine clocks (about
    // 1 ms), so its power-up wait, PRECHARGE and MRS run on a locked clock.
    // The reset is one register, as machine_release is.
    wire pll_ready;
    reg [17:0] sdram_lock_count = 18'd0;
    reg sdram_reset_q = 1'b0;
    always @(posedge machine_clk) begin
        if (!machine_reset_n || !pll_ready) sdram_lock_count <= 18'd0;
        else if (!sdram_lock_count[17]) sdram_lock_count <= sdram_lock_count + 18'd1;
        sdram_reset_q <= machine_reset_n && sdram_lock_count[17];
    end
    wire sdram_reset_n = sdram_reset_q;
`else
    wire sdram_reset_n = machine_reset_n;
`endif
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
    wire [27:0] machine_video, scanout_video;
    wire display_request, response_valid, response_error;
    wire [6:0] display_opcode;
    wire [7:0] display_index;
    wire [15:0] display_argument, response_data;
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
        .transport_clk(clk_sys), .machine_clk(machine_clk), .gpo(gpo), .gpi(gpi),
        .machine_gpo(machine_gpo), .machine_gpi(machine_gpi)
    );

    wire [31:0] sdram_address;
    wire [4:0] sdram_burstcount;
    wire sdram_read, sdram_write, sdram_waitrequest, sdram_readdatavalid, sdram_writeresponsevalid;
    wire sdram_initialized;
    wire [15:0] sdram_writedata, sdram_readdata;
    wire [1:0] sdram_byteenable, sdram_response;
    wire [31:0] mailbox_gpo;
    wire hold_requested, scan_drained;
    wire [4:0] scan_flags;
    wire [182:0] scan_detail;
    wire scan_detail_toggle, scan_detail_ack;
    wire scan_calibrated, scan_only_drained;
    // The scan sees the controller's responses only once it owns the controller:
    // it scores any response it did not ask for as a protocol fault.
    wire scan_owns;
    // The scan's port to the controller, and the controller's own.
    wire [31:0] scan_address;
    wire [4:0] scan_burstcount;
    wire scan_read, scan_write;
    wire [15:0] scan_writedata;
    wire [1:0] scan_byteenable;
    wire [7:0] cap_phase;
    wire [3:0] cap_clock;
`ifdef FES_RAMTEST_FIXED_CLOCK
    // A fixed-capture model: the PLL IP sets the capture clock's phase, the
    // PHY samples one cell, and nothing moves it. The sweep never starts and
    // the stepper is never asked to step or home; it still polls the PLL
    // after lock, which is its ready. The PHY takes the cell from registers
    // loaded once the stepper is ready, as a sweep's cell is, so its capture
    // path is the sweep models' whole, both edges' handoffs included; the
    // SDRAM leaves reset 2^17 clocks later (sdram_reset_n above). The
    // registers are kept whole (preserve): folded to the one value they
    // reach, synthesis would drop the other edge's handoff.
    localparam integer FIXED_CAPTURE = 1;
    (* preserve *) reg [7:0] cap_phase_use = 8'd0;
    (* preserve *) reg [3:0] cap_clock_use = 4'd0;
    always @(posedge machine_clk)
        if (pll_ready) begin
            cap_phase_use <= `FES_RAMTEST_FIXED_PHASE;
            cap_clock_use <= `FES_RAMTEST_FIXED_CLOCK;
        end
`else
    localparam integer FIXED_CAPTURE = 0;
    wire [7:0] cap_phase_use = cap_phase;
    wire [3:0] cap_clock_use = cap_clock;
`endif
    // A quiet 800 Hz fault cue accompanies the visible FAIL indicator.
    reg [15:0] tone_phase = 0;
    always @(posedge machine_clk) tone_phase <= tone_phase + 1'b1;
    assign audio_sample = scan_flags[3] ? (tone_phase[15] ? 16'sd16 : -16'sd16) : 16'sd0;
    // Hold is not forwarded or acknowledged until every accepted local-memory
    // request has drained. A missing response leaves the hold pending.
    fes_de25_ramtest_hold_guard hold_guard (
        .clk(machine_clk), .gpo(machine_gpo), .mailbox_gpi(machine_gpi),
        .drained(scan_drained), .mailbox_gpo(mailbox_gpo), .hold_requested(hold_requested)
    );
    fes_computer_mailbox_core #(
        .ENABLE_KEYBOARD(1), .ENABLE_PORTS(1), .ENABLE_AUDIO(1),
        .ENABLE_SESSION_DISPLAY(1), .ENABLE_HPS_DDR_WINDOW(0)
    ) gp_mailbox (
        .clk(machine_clk), .gpo(mailbox_gpo), .build_id(BUILD_ID), .gpi(machine_gpi),
        .exec_reset(exec_reset), .keyboard_rows(), .controller_buttons(),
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
    fes_de25_managed_ram_scan #(.TEST_BYTES(SDRAM_TEST_BYTES), .SCANS(SDRAM_SCANS)) scanner (
        .clk(machine_clk), .reset_n(machine_reset_n),
        .run_permitted(!exec_reset && !core_reset_hold), .hold_requested(hold_requested),
        .calibrated(scan_calibrated), .drained(scan_only_drained), .result(), .result_flags(scan_flags),
        .detail_payload(scan_detail), .detail_toggle(scan_detail_toggle), .detail_ack(scan_detail_ack),
        .address(scan_address), .burstcount(scan_burstcount), .read(scan_read),
        .write(scan_write), .writedata(scan_writedata), .byteenable(scan_byteenable),
        .waitrequest(sdram_waitrequest), .readdatavalid(sdram_readdatavalid && scan_owns),
        .writeresponsevalid(sdram_writeresponsevalid && scan_owns), .readdata(sdram_readdata),
        .response(sdram_response)
    );
`ifdef FES_RAMTEST_SDRAM_SWEEP
    localparam integer SWEEP_CELLS = (`FES_RAMTEST_SWEEP_CLOCK_MAX - `FES_RAMTEST_SWEEP_CLOCK_MIN + 1) *
                                     `FES_RAMTEST_SWEEP_PHASE_STEPS;
    wire sweep_done, sweep_found, sweep_quiet, step_req, step_ack, home_req, home_ack;
    // A fixed model's sweep never runs: done from the start.
    wire sweep_ran = FIXED_CAPTURE != 0 || sweep_done;
`ifdef FES_RAMTEST_FIXED_CLOCK
    localparam integer FIXED_INDEX = (`FES_RAMTEST_FIXED_CLOCK - `FES_RAMTEST_SWEEP_CLOCK_MIN) *
                                     `FES_RAMTEST_SWEEP_PHASE_STEPS + `FES_RAMTEST_FIXED_PHASE;
    localparam [2*SWEEP_CELLS-1:0] FIXED_EYE = {{(2*SWEEP_CELLS-2){1'b0}}, 2'b11} << (2 * FIXED_INDEX);
`endif
    wire [2*SWEEP_CELLS-1:0] sweep_eye;
    wire [19:0] window_start_ps, window_width_ps, sample_ps;
    wire [31:0] sweep_address;
    wire [4:0] sweep_burstcount;
    wire sweep_read, sweep_write;
    wire [15:0] sweep_writedata;
    wire [1:0] sweep_byteenable;
`ifdef FES_RAMTEST_FIXED_CLOCK
    // Nothing asks the stepper to move, but each request into its
    // synchronizers still leaves a machine-clock register, as a sweep's does.
    (* preserve *) reg fixed_step_q = 1'b0;
    (* preserve *) reg fixed_home_q = 1'b0;
    always @(posedge machine_clk) begin
        fixed_step_q <= step_req;
        fixed_home_q <= home_req;
    end
    wire stepper_step = fixed_step_q;
    wire stepper_home = fixed_home_q;
`else
    wire stepper_step = step_req;
    wire stepper_home = home_req;
`endif
    // The capture clock is output 2 of the machine PLL, its C counter 2, which
    // the stepper moves live by whole VCO periods on the capture clock.
    fes_de25_capture_step #(.COUNTER_INDEX(2), .PHASES(`FES_RAMTEST_SWEEP_PHASE_STEPS)) capture_phase (
        .cap_clk(dram_cap_clk), .pll_locked(pll_locked), .clk(machine_clk),
        .step_req(stepper_step), .home_req(stepper_home), .step_ack(step_ack), .home_ack(home_ack),
        .ready(pll_ready),
        .core_avl_address(pll_avl_address), .core_avl_read(pll_avl_read),
        .core_avl_write(pll_avl_write), .core_avl_writedata(pll_avl_writedata),
        .core_avl_readdata(pll_avl_readdata)
    );
    fes_de25_ramtest_sweep #(.CLK_PS(SDRAM_CLK_PS), .CAS(SDRAM_CAS),
        .PHASE_STEPS(`FES_RAMTEST_SWEEP_PHASE_STEPS), .CLOCK_MIN(`FES_RAMTEST_SWEEP_CLOCK_MIN),
        .CLOCK_MAX(`FES_RAMTEST_SWEEP_CLOCK_MAX)) sweep (
        .clk(machine_clk), .reset_n(machine_reset_n), .calibrated(FIXED_CAPTURE == 0 && sdram_initialized),
        .run_permitted(!exec_reset && !core_reset_hold), .hold_requested(hold_requested),
        .done(sweep_done), .found(sweep_found), .quiet(sweep_quiet),
        .cap_phase(cap_phase), .cap_clock(cap_clock), .pll_ready(pll_ready),
        .step_req(step_req), .home_req(home_req), .step_ack(step_ack), .home_ack(home_ack),
        .eye(sweep_eye), .window_start_ps(window_start_ps), .window_width_ps(window_width_ps),
        .sample_ps(sample_ps), .address(sweep_address), .burstcount(sweep_burstcount),
        .read(sweep_read), .write(sweep_write), .writedata(sweep_writedata),
        .byteenable(sweep_byteenable), .waitrequest(sdram_waitrequest),
        .readdatavalid(sdram_readdatavalid), .writeresponsevalid(sdram_writeresponsevalid),
        .readdata(sdram_readdata)
    );
    // The sweep owns the controller until it is done; the scan starts after.
    assign scan_owns = sweep_ran;
    assign scan_calibrated = sdram_initialized && sweep_ran;
    assign scan_drained = scan_only_drained && sweep_quiet;
    assign sdram_address = sweep_ran ? scan_address : sweep_address;
    assign sdram_burstcount = sweep_ran ? scan_burstcount : sweep_burstcount;
    assign sdram_read = sweep_ran ? scan_read : sweep_read;
    assign sdram_write = sweep_ran ? scan_write : sweep_write;
    assign sdram_writedata = sweep_ran ? scan_writedata : sweep_writedata;
    assign sdram_byteenable = sweep_ran ? scan_byteenable : sweep_byteenable;
    // The result the screen shows below the scan's: held from done until reset.
    // A fixed model shows its one cell: lit in the grid, its span from its
    // sample, and the sample (BCD, decimal ps after DRAM_CLK).
    (* preserve, dont_merge *) reg [2*SWEEP_CELLS+60:0] sweep_result = 0;
    (* preserve, dont_merge *) reg sweep_result_valid = 1'b0;
    always @(posedge machine_clk) begin
`ifdef FES_RAMTEST_FIXED_CLOCK
        sweep_result <= {1'b1, FIXED_EYE, `FES_RAMTEST_FIXED_SAMPLE_BCD, `FES_RAMTEST_FIXED_STEP_BCD,
                         `FES_RAMTEST_FIXED_SAMPLE_BCD};
`else
        sweep_result <= {sweep_found, sweep_eye, window_start_ps, window_width_ps, sample_ps};
`endif
        sweep_result_valid <= sweep_ran;
    end
`else
    assign scan_owns = 1'b1;
    assign scan_calibrated = sdram_initialized;
    assign scan_drained = scan_only_drained;
    assign {sdram_address, sdram_burstcount, sdram_read, sdram_write, sdram_writedata, sdram_byteenable} =
        {scan_address, scan_burstcount, scan_read, scan_write, scan_writedata, scan_byteenable};
    assign cap_phase = 8'd0;
    assign cap_clock = 4'd0;
`endif
    fes_de25_ramtest_video #(.LABEL(SDRAM_LABEL), .SCANS(SDRAM_SCANS)
`ifdef FES_RAMTEST_SDRAM_SWEEP
        , .SWEEP_CELLS(SWEEP_CELLS), .SWEEP_ROW_CELLS(`FES_RAMTEST_SWEEP_PHASE_STEPS),
        .SWEEP_CLOCK_MIN(`FES_RAMTEST_SWEEP_CLOCK_MIN)
`endif
`ifdef FES_RAMTEST_FIXED_CLOCK
        , .FIXED(1)
`endif
    ) status_video (
        .pixel_clk(pixel_clk), .result_flags(scan_flags), .detail_payload(scan_detail),
        .detail_toggle(scan_detail_toggle), .detail_ack(scan_detail_ack),
`ifdef FES_RAMTEST_SDRAM_SWEEP
        .sweep_valid(sweep_result_valid), .sweep_result(sweep_result),
`else
        .sweep_valid(1'b0), .sweep_result(0),
`endif
        .sync_en(1'b1), .sync_vs_fall(sync_vs_fall), .video(machine_video)
    );
    // fes_sdram (#2451 S3) behind the old controller's Avalon port, on the
    // machine clock at the model's rate, capturing reads on dram_cap_clk.
    fes_sdram_de25_avalon #(.CLK_PS(SDRAM_CLK_PS), .CAS(SDRAM_CAS),
        .READ_SAMPLE_PS(SDRAM_READ_SAMPLE_PS), .CAPTURE_PS(SDRAM_CAPTURE_PS),
        .POWERUP_CYCLES(SDRAM_POWERUP_CYCLES)
`ifdef FES_RAMTEST_SDRAM_SWEEP
        , .SWEEP(1), .PHASE_STEPS(`FES_RAMTEST_SWEEP_PHASE_STEPS),
        .CLOCK_MIN(`FES_RAMTEST_SWEEP_CLOCK_MIN), .CLOCK_MAX(`FES_RAMTEST_SWEEP_CLOCK_MAX)
`endif
        ) sdram (
        .clk(machine_clk), .cap_clk(dram_cap_clk), .reset_n(sdram_reset_n),
        .cap_phase(cap_phase_use), .cap_clock(cap_clock_use),
        .address(sdram_address), .burstcount(sdram_burstcount), .read(sdram_read), .write(sdram_write),
        .writedata(sdram_writedata), .byteenable(sdram_byteenable),
        .waitrequest(sdram_waitrequest), .readdata(sdram_readdata),
        .readdatavalid(sdram_readdatavalid), .writeresponsevalid(sdram_writeresponsevalid),
        .response(sdram_response), .initialized(sdram_initialized),
        .dram_clk(dram_clk), .dram_cke(dram_cke), .dram_addr(dram_addr), .dram_ba(dram_ba),
        .dram_cs_n(dram_cs_n), .dram_dqm(dram_dqm), .dram_ras_n(dram_ras_n),
        .dram_cas_n(dram_cas_n), .dram_we_n(dram_we_n),
        .dq_i(dram_dq_i), .dq_o(dram_dq_o), .dq_oe(dram_dq_oe)
    );
    // The diagnostic picture is 320x240 shown 3x, centred in 720p.
    // On Option 2 minimal scanout, scanout/DMA run on clk_sys and the session UI
    // overlay is switched atomically at the pixel-domain vertical blank edge.
    fes_de25_min_session_display #(.BUILD_ID(BUILD_ID),
        .PICTURE_LEFT(16'd160), .PICTURE_TOP(16'd0),
        .PICTURE_WIDTH(16'd960), .PICTURE_HEIGHT(16'd720),
        // crop_960 is tied low, so arm the crop with a synchronous reset
        // (RES-50010; the same choice as standalone fes.menu).
        .CROP_RESET_SYNC(1'b1)) display (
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

// SPDX-License-Identifier: GPL-2.0-or-later
// Minimal DE25 allocated-buffer HDMI scanout (`clk_sys` CSR/DMA + M20K DCFIFO -> `pixel_clk` 720p60/720p50 raster).
// Runs Avalon-MM CSR and F2SDRAM burst reader on the 100 MHz peripheral clock so Qsys needs zero
// Avalon clock-crossing bridges; crosses only through the M20K pixel FIFO and small synchronizers.
`include "generated/fes_de25_scanout.vh"
module fes_de25_min_scanout #(
    parameter [127:0] BUILD_ID = 128'd0,
    parameter [7:0] MAX_BURST_BEATS = 8'd64,
    parameter [8:0] MAX_OUTSTANDING_BEATS = 9'd511,
    parameter integer FIFO_ADDR_BITS = 12,
    parameter [31:0] FIXED_GRANT_BASE = 32'd0,
    parameter [0:0] COMPLETE_FRAME_ACK = 1'b0,
    parameter [0:0] CROP_RESET_SYNC = 1'b0
) (
    input  wire         clk_sys,
    input  wire         reset_n,
    input  wire         pixel_clk,
    input  wire         pixel_reset_n,
    input  wire         clock_fault,
    input  wire         display_ready,
    input  wire         stream_ready,
    input  wire         crop_960,
    input  wire [6:0]   address,
    input  wire         read,
    input  wire         write,
    input  wire [3:0]   byteenable,
    input  wire [31:0]  writedata,
    output reg  [31:0]  readdata = 32'd0,
    output reg          readdatavalid = 1'b0,
    output reg          writeresponsevalid = 1'b0,
    output wire [1:0]   response,
    output wire         waitrequest,
    output wire [31:0]  avm_address,
    output wire [6:0]   avm_burstcount,
    output wire         avm_read,
    output wire [15:0]  avm_byteenable,
    input  wire         avm_waitrequest,
    input  wire [127:0] avm_readdata,
    input  wire         avm_readdatavalid,
    input  wire [1:0]   avm_response,
    output reg  [23:0]  video_rgb = 24'd0,
    output reg          video_de = 1'b0,
    output reg          video_hs = 1'b0,
    output reg          video_vs = 1'b0,
    output reg          hdmi_vsync_toggle = 1'b0,
    output reg          hdmi_line16_toggle = 1'b0,
    output wire         scanout_running,
    output wire         scanout_drained,
    output wire         scanout_pending,
    output wire [31:0]  scanout_sequence,
    output wire [31:0]  scanout_underflows,
    output wire [31:0]  scanout_errors
);
    localparam [17:0] FULL_FRAME_BEATS = 18'd230400;
    localparam [17:0] CROP_FRAME_BEATS = 18'd172800;
    localparam [FIFO_ADDR_BITS:0] FIFO_BEATS = {1'b1, {FIFO_ADDR_BITS{1'b0}}};

    localparam [31:0] NATIVE_STATUS_DMA_REJECTED = 32'h00000100;
    localparam [31:0] NATIVE_STATUS_RETIRED = 32'h80000000;

    localparam [2:0]
        SYS_IDLE        = 3'd0,
        SYS_ACTIVE      = 3'd1,
        SYS_WAIT_MEM    = 3'd2,
        SYS_SETTLE_WR   = 3'd3,
        SYS_WAIT_DRAIN  = 3'd4;

    localparam [2:0]
        PIX_IDLE    = 3'd0,
        PIX_ARMED   = 3'd1,
        PIX_DISPLAY = 3'd2,
        PIX_ENDED   = 3'd3,
        PIX_DRAIN   = 3'd4;

    function automatic [FIFO_ADDR_BITS:0] gray2bin;
        input [FIFO_ADDR_BITS:0] g;
        integer idx;
        begin
            gray2bin[FIFO_ADDR_BITS] = g[FIFO_ADDR_BITS];
            for (idx = FIFO_ADDR_BITS - 1; idx >= 0; idx = idx - 1)
                gray2bin[idx] = gray2bin[idx + 1] ^ g[idx];
        end
    endfunction

    function automatic [FIFO_ADDR_BITS:0] bin2gray;
        input [FIFO_ADDR_BITS:0] b;
        begin
            bin2gray = b ^ {1'b0, b[FIFO_ADDR_BITS:1]};
        end
    endfunction

    // ---- Shared dual-clock M20K pixel FIFO ----
    (* ramstyle = "M20K, no_rw_check" *) reg [127:0] fifo_mem [0:(1 << FIFO_ADDR_BITS)-1];

    // ---- clk_sys CSR, DMA reader, and CDC control state ----
    reg [31:0] staged [0:6];
    reg [31:0] frozen [0:12];
    reg [31:0] snapshot_serial = 32'd0;
    reg configured = 1'b0;
    reg running = 1'b0;
    reg pending = 1'b0;
    reg pending_slot = 1'b0;
    reg displayed_slot = 1'b0;
    reg current_slot = 1'b0;
    reg armed_slot = 1'b0;
    reg fetch_slot = 1'b0;
    reg fetch_crop = 1'b0;
    reg [31:0] grant_base = 32'd0;
    reg [31:0] grant_span = 32'd0;
    reg [63:0] generation = 64'd0;
    reg [31:0] accepted_sequence = 32'd0;
    reg [31:0] displayed_sequence = 32'd0;
    reg [31:0] current_sequence = 32'd0;
    reg [31:0] armed_sequence = 32'd0;
    reg [31:0] errors = 32'd0;
    reg [31:0] underflows = 32'd0;
    reg retired = 1'b0;
    reg local_clear = 1'b0;
    reg clock_fault_latched = 1'b0;

    reg [2:0]  sys_state = SYS_IDLE;
    reg        drain_for_stop = 1'b0;
    reg [1:0]  settle_cnt = 2'd0;
    reg        reader_active = 1'b0;
    reg        offered = 1'b0;
    reg        dma_fault = 1'b0;
    reg [27:0] cmd_address = 28'd0;
    reg [7:0]  cmd_burstcount = 8'd0;
    reg [17:0] issued = 18'd0;
    reg [8:0]  outstanding = 9'd0;
    reg [1:0]  latched_mem_errors = 2'b00;
    reg [31:0] first_fault_state_sys = 32'd0;
    reg [31:0] first_fault_occupancy_sys = 32'd0;
    reg [31:0] first_fault_gaps_sys = 32'd0;
    reg [15:0] diag_resp_gap = 16'd0;
    reg [15:0] diag_cmd_age = 16'd0;
    reg [15:0] diag_resp_max = 16'd0;
    reg [15:0] diag_cmd_max = 16'd0;

    // Cross-domain registers: clk_sys -> pixel_clk
    (* preserve, dont_merge *) reg [FIFO_ADDR_BITS:0] wr_bin_sys = 0;
    (* preserve, dont_merge *) reg [FIFO_ADDR_BITS:0] wr_gray_sys = 0;
    (* preserve, dont_merge *) reg stop_now_sys = 1'b1;
    (* preserve, dont_merge *) reg drain_req_toggle_sys = 1'b0;
    (* preserve, dont_merge *) reg frame_arm_toggle_sys = 1'b0;
    (* preserve, dont_merge *) reg arm_crop_sys = 1'b0;
    (* preserve, dont_merge *) reg mode_50_sys = 1'b0;

    // Synchronizers in clk_sys (<- pixel_clk)
    (* preserve, dont_merge, async_reg = "true",
       altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)
    reg [FIFO_ADDR_BITS:0] rd_gray_sync0 = 0, rd_gray_sync1 = 0;
    (* preserve, dont_merge, async_reg = "true",
       altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)
    reg [1:0] display_ready_sync = 2'b00;
    (* preserve, dont_merge, async_reg = "true",
       altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)
    reg [1:0] stream_ready_sync = 2'b00;
    (* preserve, dont_merge, async_reg = "true",
       altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)
    reg [1:0] vblank_pref_sync = 2'b00;
    (* preserve, dont_merge, async_reg = "true",
       altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)
    reg [1:0] frame_started_sync = 2'b00;
    (* preserve, dont_merge, async_reg = "true",
       altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)
    reg [1:0] frame_end_sync = 2'b00;
    (* preserve, dont_merge, async_reg = "true",
       altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)
    reg [1:0] drain_ack_sync = 2'b00;
    (* preserve, dont_merge, async_reg = "true",
       altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)
    reg [1:0] mode_active_sync = 2'b00;

    reg frame_started_seen = 1'b0;
    reg frame_end_seen = 1'b0;
    reg drain_ack_seen = 1'b0;
    (* preserve, dont_merge *) reg frame_started_ok_cap = 1'b0;
    wire frame_complete_ok_ack;
    (* preserve, dont_merge *) reg frame_underflow_cap = 1'b0;
    (* preserve, dont_merge *) reg [10:0] fault_h_cap = 11'd0;
    (* preserve, dont_merge *) reg [9:0]  fault_v_cap = 10'd0;
    (* preserve, dont_merge *) reg [1:0]  fault_lane_cap = 2'd0;
    reg frame_started_fire = 1'b0;
    reg frame_end_fire = 1'b0;

    // Cross-domain registers: pixel_clk -> clk_sys
    (* preserve, dont_merge *) reg [FIFO_ADDR_BITS:0] rd_bin_pix = 0;
    (* preserve, dont_merge *) reg [FIFO_ADDR_BITS:0] rd_gray_pix = 0;
    (* preserve, dont_merge *) reg vblank_prefetch_pix = 1'b1;
    (* preserve, dont_merge *) reg display_ready_src_pix = 1'b0;
    (* preserve, dont_merge *) reg stream_ready_src_pix = 1'b0;
    (* preserve, dont_merge *) reg frame_started_toggle_pix = 1'b0;
    (* preserve, dont_merge *) reg frame_started_ok_pix = 1'b0;
    (* preserve, dont_merge *) reg frame_end_toggle_pix = 1'b0;
    (* preserve, dont_merge *) reg frame_underflow_pix = 1'b0;
    (* preserve, dont_merge *) reg [10:0] fault_h_pix = 11'd0;
    (* preserve, dont_merge *) reg [9:0]  fault_v_pix = 10'd0;
    (* preserve, dont_merge *) reg [1:0]  fault_lane_pix = 2'd0;
    (* preserve, dont_merge *) reg drain_ack_toggle_pix = 1'b0;
    (* preserve, dont_merge *) reg mode_50_pix = 1'b0;

    // Synchronizers in pixel_clk (<- clk_sys)
    (* preserve, dont_merge, async_reg = "true",
       altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)
    reg [FIFO_ADDR_BITS:0] wr_gray_sync0 = 0, wr_gray_sync1 = 0;
    (* preserve, dont_merge, async_reg = "true",
       altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)
    reg [1:0] stop_now_sync = 2'b11;
    (* preserve, dont_merge, async_reg = "true",
       altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)
    reg [1:0] drain_req_sync = 2'b00;
    (* preserve, dont_merge, async_reg = "true",
       altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)
    reg [1:0] frame_arm_sync = 2'b00;
    (* preserve, dont_merge, async_reg = "true",
       altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)
    reg [1:0] mode_50_sync = 2'b00;

    reg drain_req_seen = 1'b0;
    reg frame_arm_seen = 1'b0;

    wire frame_started_edge = (frame_started_sync[1] != frame_started_seen);
    wire frame_end_edge     = (frame_end_sync[1] != frame_end_seen);
    wire drain_ack_edge     = (drain_ack_sync[1] != drain_ack_seen);
    wire drain_req_edge     = (drain_req_sync[1] != drain_req_seen);
    wire frame_arm_edge     = (frame_arm_sync[1] != frame_arm_seen);

    // ---- clk_sys combinational logic ----
    wire [31:0] byte_address = {25'd0, address};
    wire [31:0] enabled_command = writedata & {{8{byteenable[3]}}, {8{byteenable[2]}},
                                               {8{byteenable[1]}}, {8{byteenable[0]}}};
    wire command_write    = write && |byteenable && byte_address == `FES_DE25_SCANOUT_COMMAND_OFFSET;
    wire submit_command   = command_write && enabled_command == `FES_DE25_SCANOUT_COMMAND_SUBMIT;
    wire stop_command     = command_write && enabled_command == `FES_DE25_SCANOUT_COMMAND_STOP;
    wire clear_command    = command_write && enabled_command == `FES_DE25_SCANOUT_COMMAND_CLEAR;
    wire snapshot_command = command_write && enabled_command == `FES_DE25_SCANOUT_COMMAND_SNAPSHOT;

    wire mode_60_command  = command_write && enabled_command == `FES_DE25_SCANOUT_COMMAND_MODE720P60;
    wire mode_50_command  = command_write && enabled_command == `FES_DE25_SCANOUT_COMMAND_MODE720P50;
    wire [31:0] live_mode = `FES_DE25_SCANOUT_MODE_SUPPORTED |
        (mode_50_sys ? `FES_DE25_SCANOUT_MODE_REQUESTED720P50 : 32'd0) |
        (mode_active_sync[1] ? `FES_DE25_SCANOUT_MODE_ACTIVE720P50 : 32'd0);

    wire display_ready_sys = display_ready_sync[1];
    wire stream_ready_sys  = stream_ready_sync[1];
    wire clock_failed = clock_fault_latched || clock_fault || |(errors & `FES_DE25_SCANOUT_ERROR_CLOCK);

    // Reject reads targeting addresses outside the active 8 MiB grant window.
    localparam [32:0] GUARD_LIMIT = {1'b0, FIXED_GRANT_BASE} + 33'h000800000;
    wire [32:0] dma_start = {1'b0, cmd_address, 4'b0};
    wire [32:0] dma_end   = dma_start + {21'b0, cmd_burstcount, 4'b0};
    wire cmd_rejected = (FIXED_GRANT_BASE != 32'd0) && offered &&
        (dma_start < {1'b0, FIXED_GRANT_BASE} || dma_end > GUARD_LIMIT ||
         GUARD_LIMIT > 33'h100000000 || cmd_burstcount == 8'd0 || cmd_burstcount > 8'd64);

    assign avm_address    = {cmd_address, 4'b0000};
    assign avm_burstcount = cmd_burstcount[6:0];
    assign avm_read       = offered && !cmd_rejected;
    assign avm_byteenable = 16'hffff;

    wire accepting = avm_read && !avm_waitrequest;
    wire [9:0] response_budget = {1'b0, outstanding} + (accepting ? {2'b00, cmd_burstcount} : 10'd0);
    wire returning = avm_readdatavalid && (response_budget != 10'd0);
    wire [1:0] new_mem_errors = {avm_readdatavalid && (response_budget == 10'd0),
                                 returning && (avm_response != 2'b00)};
    wire [1:0] memory_errors = latched_mem_errors | new_mem_errors;

    wire [FIFO_ADDR_BITS:0] rd_bin_in_sys = gray2bin(rd_gray_sync1);
    wire [FIFO_ADDR_BITS:0] fifo_used_sys = wr_bin_sys - rd_bin_in_sys;

    wire [17:0] frame_beats = fetch_crop ? CROP_FRAME_BEATS : FULL_FRAME_BEATS;
    wire [17:0] remaining   = frame_beats - issued;
    wire [27:0] slot_base   = grant_base[31:4] + (fetch_slot ? 28'h0040000 : 28'd0);
    wire [27:0] next_address = slot_base + {10'd0, issued};
    wire [8:0]  page_beats  = 9'd256 - {1'b0, next_address[7:0]};
    wire [8:0]  burst_limit = (page_beats < {1'b0, MAX_BURST_BEATS}) ? page_beats : {1'b0, MAX_BURST_BEATS};
    wire [7:0]  next_burst  = (remaining >= {9'd0, burst_limit}) ? burst_limit[7:0] : remaining[7:0];
    wire [9:0]  next_resp_res = {1'b0, outstanding} + {2'b00, next_burst};
    wire [FIFO_ADDR_BITS+1:0] total_fifo_res =
        {1'b0, fifo_used_sys} +
        {{(FIFO_ADDR_BITS-7){1'b0}}, outstanding} +
        {{(FIFO_ADDR_BITS-6){1'b0}}, next_burst};

    wire drained = !running && (sys_state == SYS_IDLE) && !offered && (outstanding == 9'd0) &&
                   !memory_errors[1] && !(|(errors & `FES_DE25_SCANOUT_ERROR_UNEXPECTED_RESPONSE));
    wire legal_clear = clear_command && drained && !retired && !dma_fault;

    wire [32:0] staged_end = {1'b0, staged[0]} + {1'b0, staged[2]};
    wire descriptor_valid = (staged[1] == 32'd0) && (staged[0][4:0] == 5'd0) &&
        (FIXED_GRANT_BASE == 32'd0 || staged[0] == FIXED_GRANT_BASE) &&
        (staged[2] == `FES_DE25_SCANOUT_ALLOCATION_BYTES) && (staged_end <= 33'h100000000) &&
        ({staged[4], staged[3]} != 64'd0) && (staged[5] != 32'd0) && (staged[6][31:1] == 31'd0);
    wire same_grant = (staged[0] == grant_base) && (staged[1] == 32'd0) && (staged[2] == grant_span) &&
                      ({staged[4], staged[3]} == generation);

    reg [31:0] new_errors;
    always @* begin
        new_errors = 32'd0;
        if (clock_failed)
            new_errors = new_errors | `FES_DE25_SCANOUT_ERROR_CLOCK;
        if (running && !stream_ready_sys)
            new_errors = new_errors | `FES_DE25_SCANOUT_ERROR_DISPLAY;
        if (!legal_clear && !local_clear) begin
            if (memory_errors[0]) new_errors = new_errors | `FES_DE25_SCANOUT_ERROR_RESPONSE;
            if (memory_errors[1]) new_errors = new_errors | `FES_DE25_SCANOUT_ERROR_UNEXPECTED_RESPONSE;
            if (underflows != 32'd0) new_errors = new_errors | `FES_DE25_SCANOUT_ERROR_UNDERFLOW;
        end
        if (sys_state == SYS_ACTIVE && frame_end_fire && frame_underflow_cap)
            new_errors = new_errors | `FES_DE25_SCANOUT_ERROR_UNDERFLOW;
        if (command_write && !submit_command && !stop_command && !clear_command && !snapshot_command &&
            !mode_60_command && !mode_50_command)
            new_errors = new_errors | `FES_DE25_SCANOUT_ERROR_COMMAND;
        if (clear_command && (!drained || retired))
            new_errors = new_errors | `FES_DE25_SCANOUT_ERROR_COMMAND;
        if (submit_command) begin
            if (errors != 32'd0 || clock_failed || dma_fault || local_clear || retired || pending || (!running && !drained))
                new_errors = new_errors | `FES_DE25_SCANOUT_ERROR_COMMAND;
            if (!descriptor_valid || (configured && !same_grant))
                new_errors = new_errors | `FES_DE25_SCANOUT_ERROR_DESCRIPTOR;
            if (staged[5] == 32'd0 || (configured && staged[5] <= accepted_sequence) ||
                staged[6][31:1] != 31'd0 || staged[6][0] == displayed_slot)
                new_errors = new_errors | `FES_DE25_SCANOUT_ERROR_SEQUENCE;
        end
    end

    wire [31:0] live_errors = errors | new_errors;
    wire video_enable = configured && running && (live_errors == 32'd0) &&
                        !dma_fault && stream_ready_sys && (memory_errors == 2'b00) && !local_clear;
    wire [8:0] outstanding_beats = outstanding + (offered ? {1'b0, cmd_burstcount} : 9'd0);

    wire [31:0] live_status =
        (configured ? `FES_DE25_SCANOUT_STATUS_CONFIGURED : 32'd0) |
        (running ? `FES_DE25_SCANOUT_STATUS_RUNNING : 32'd0) |
        (pending ? `FES_DE25_SCANOUT_STATUS_PENDING : 32'd0) |
        (drained ? `FES_DE25_SCANOUT_STATUS_DRAINED : 32'd0) |
        (live_errors != 32'd0 ? `FES_DE25_SCANOUT_STATUS_FAULT : 32'd0) |
        (clock_failed ? `FES_DE25_SCANOUT_STATUS_CLOCK_FAULT : 32'd0) |
        (display_ready_sys ? `FES_DE25_SCANOUT_STATUS_DISPLAY_READY : 32'd0) |
        (dma_fault ? NATIVE_STATUS_DMA_REJECTED : 32'd0) |
        (retired ? NATIVE_STATUS_RETIRED : 32'd0);

    reg stage_write;
    reg [2:0] stage_index;
    always @* begin
        stage_write = 1'b1;
        stage_index = 3'd0;
        case (byte_address)
            `FES_DE25_SCANOUT_GRANT_LO_OFFSET:       stage_index = 3'd0;
            `FES_DE25_SCANOUT_GRANT_HI_OFFSET:       stage_index = 3'd1;
            `FES_DE25_SCANOUT_GRANT_SPAN_OFFSET:     stage_index = 3'd2;
            `FES_DE25_SCANOUT_GENERATION_LO_OFFSET:  stage_index = 3'd3;
            `FES_DE25_SCANOUT_GENERATION_HI_OFFSET:  stage_index = 3'd4;
            `FES_DE25_SCANOUT_SEQUENCE_OFFSET:       stage_index = 3'd5;
            `FES_DE25_SCANOUT_SLOT_OFFSET:           stage_index = 3'd6;
            default:                                 stage_write = 1'b0;
        endcase
    end

    assign response = 2'b00;
    assign waitrequest = !reset_n;
    assign scanout_running = video_enable;
    assign scanout_drained = drained;
    assign scanout_pending = pending;
    assign scanout_sequence = displayed_sequence;
    assign scanout_underflows = underflows;
    assign scanout_errors = live_errors;

    wire [15:0] diag_resp_next = (outstanding != 9'd0 && !avm_readdatavalid) ?
        (diag_resp_gap == 16'hffff ? 16'hffff : diag_resp_gap + 16'd1) : 16'd0;
    wire [15:0] diag_cmd_next = (avm_read && avm_waitrequest) ?
        (diag_cmd_age == 16'hffff ? 16'hffff : diag_cmd_age + 16'd1) : 16'd0;
    wire [15:0] diag_resp_eff_max = (diag_resp_next > diag_resp_max) ? diag_resp_next : diag_resp_max;
    wire [15:0] diag_cmd_eff_max  = (diag_cmd_next > diag_cmd_max) ? diag_cmd_next : diag_cmd_max;

    wire [FIFO_ADDR_BITS+12:0] fifo_used_ext = {12'd0, fifo_used_sys};
    wire [11:0] fifo_used_cap = (|fifo_used_ext[FIFO_ADDR_BITS+12:12]) ? 12'hfff : fifo_used_ext[11:0];
    wire        submit_accepted_now = submit_command && (new_errors == 32'd0);
    wire        will_enable = video_enable || submit_accepted_now;

    integer field, lane_i;

    always @(posedge clk_sys or negedge reset_n) begin
        if (!reset_n) begin
            for (field = 0; field < 7; field = field + 1) staged[field] <= 32'd0;
            for (field = 0; field < 13; field = field + 1) frozen[field] <= 32'd0;
            snapshot_serial <= 32'd0;
            readdata <= 32'd0;
            readdatavalid <= 1'b0;
            writeresponsevalid <= 1'b0;
            configured <= 1'b0;
            running <= 1'b0;
            pending <= 1'b0;
            pending_slot <= 1'b0;
            displayed_slot <= 1'b0;
            current_slot <= 1'b0;
            armed_slot <= 1'b0;
            fetch_slot <= 1'b0;
            fetch_crop <= 1'b0;
            grant_base <= 32'd0;
            grant_span <= 32'd0;
            generation <= 64'd0;
            accepted_sequence <= 32'd0;
            displayed_sequence <= 32'd0;
            current_sequence <= 32'd0;
            armed_sequence <= 32'd0;
            errors <= 32'd0;
            underflows <= 32'd0;
            retired <= 1'b0;
            local_clear <= 1'b0;
            clock_fault_latched <= 1'b0;
            sys_state <= SYS_IDLE;
            drain_for_stop <= 1'b0;
            settle_cnt <= 2'd0;
            reader_active <= 1'b0;
            offered <= 1'b0;
            dma_fault <= 1'b0;
            cmd_address <= 28'd0;
            cmd_burstcount <= 8'd0;
            issued <= 18'd0;
            outstanding <= 9'd0;
            latched_mem_errors <= 2'b00;
            first_fault_state_sys <= 32'd0;
            first_fault_occupancy_sys <= 32'd0;
            first_fault_gaps_sys <= 32'd0;
            diag_resp_gap <= 16'd0;
            diag_cmd_age <= 16'd0;
            diag_resp_max <= 16'd0;
            diag_cmd_max <= 16'd0;
            wr_bin_sys <= 0;
            wr_gray_sys <= 0;
            stop_now_sys <= 1'b1;
            drain_req_toggle_sys <= 1'b0;
            mode_50_sys <= 1'b0;
            mode_active_sync <= 2'b00;
            frame_arm_toggle_sys <= 1'b0;
            rd_gray_sync0 <= 0;
            rd_gray_sync1 <= 0;
            display_ready_sync <= 2'b00;
            stream_ready_sync <= 2'b00;
            vblank_pref_sync <= 2'b00;
            frame_started_sync <= 2'b00;
            frame_end_sync <= 2'b00;
            drain_ack_sync <= 2'b00;
            frame_started_seen <= 1'b0;
            frame_end_seen <= 1'b0;
            drain_ack_seen <= 1'b0;
            frame_started_ok_cap <= 1'b0;
            frame_underflow_cap <= 1'b0;
            fault_h_cap <= 11'd0;
            fault_v_cap <= 10'd0;
            fault_lane_cap <= 2'd0;
            frame_started_fire <= 1'b0;
            frame_end_fire <= 1'b0;
        end else begin
            // CDC synchronizers in clk_sys
            rd_gray_sync0 <= rd_gray_pix;
            rd_gray_sync1 <= rd_gray_sync0;
            display_ready_sync <= {display_ready_sync[0], display_ready_src_pix};
            stream_ready_sync  <= {stream_ready_sync[0], stream_ready_src_pix};
            vblank_pref_sync   <= {vblank_pref_sync[0], vblank_prefetch_pix};
            frame_started_sync <= {frame_started_sync[0], frame_started_toggle_pix};
            frame_end_sync     <= {frame_end_sync[0], frame_end_toggle_pix};
            drain_ack_sync     <= {drain_ack_sync[0], drain_ack_toggle_pix};
            mode_active_sync   <= {mode_active_sync[0], mode_50_pix};
            if (mode_60_command) mode_50_sys <= 1'b0;
            if (mode_50_command) mode_50_sys <= 1'b1;
            frame_started_seen <= frame_started_sync[1];
            frame_end_seen     <= frame_end_sync[1];
            drain_ack_seen     <= drain_ack_sync[1];
            frame_started_fire <= frame_started_edge;
            if (frame_started_edge)
                frame_started_ok_cap <= frame_started_ok_pix;
            frame_end_fire <= frame_end_edge;
            if (frame_end_edge) begin
                frame_underflow_cap   <= frame_underflow_pix;
                fault_h_cap           <= fault_h_pix;
                fault_v_cap           <= fault_v_pix;
                fault_lane_cap        <= fault_lane_pix;
            end

            readdatavalid <= read;
            writeresponsevalid <= write;
            local_clear <= 1'b0;
            if (clock_fault)
                clock_fault_latched <= 1'b1;

            if (read) begin
                case (byte_address)
                    `FES_DE25_SCANOUT_ID_OFFSET:                    readdata <= `FES_DE25_SCANOUT_IDENTITY;
                    `FES_DE25_SCANOUT_VERSION_OFFSET:               readdata <= `FES_DE25_SCANOUT_VERSION;
                    `FES_DE25_SCANOUT_STATUS_OFFSET:                readdata <= live_status;
                    `FES_DE25_SCANOUT_COMMAND_OFFSET:               readdata <= live_mode;
                    `FES_DE25_SCANOUT_GRANT_LO_OFFSET:              readdata <= staged[0];
                    `FES_DE25_SCANOUT_GRANT_HI_OFFSET:              readdata <= staged[1];
                    `FES_DE25_SCANOUT_GRANT_SPAN_OFFSET:            readdata <= staged[2];
                    `FES_DE25_SCANOUT_GENERATION_LO_OFFSET:         readdata <= staged[3];
                    `FES_DE25_SCANOUT_GENERATION_HI_OFFSET:         readdata <= staged[4];
                    `FES_DE25_SCANOUT_SEQUENCE_OFFSET:              readdata <= staged[5];
                    `FES_DE25_SCANOUT_SLOT_OFFSET:                  readdata <= staged[6];
                    `FES_DE25_SCANOUT_SNAPSHOT_SERIAL_OFFSET:       readdata <= snapshot_serial;
                    `FES_DE25_SCANOUT_SNAPSHOT_STATUS_OFFSET:       readdata <= frozen[0];
                    `FES_DE25_SCANOUT_SNAPSHOT_GENERATION_LO_OFFSET:readdata <= frozen[1];
                    `FES_DE25_SCANOUT_SNAPSHOT_GENERATION_HI_OFFSET:readdata <= frozen[2];
                    `FES_DE25_SCANOUT_SNAPSHOT_ACCEPTED_SEQUENCE_OFFSET: readdata <= frozen[3];
                    `FES_DE25_SCANOUT_SNAPSHOT_DISPLAYED_SEQUENCE_OFFSET: readdata <= frozen[4];
                    `FES_DE25_SCANOUT_SNAPSHOT_CURRENT_SEQUENCE_OFFSET: readdata <= frozen[5];
                    `FES_DE25_SCANOUT_SNAPSHOT_SLOTS_OFFSET:        readdata <= frozen[6];
                    `FES_DE25_SCANOUT_SNAPSHOT_ERRORS_OFFSET:       readdata <= frozen[7];
                    `FES_DE25_SCANOUT_SNAPSHOT_UNDERFLOWS_OFFSET:   readdata <= frozen[8];
                    `FES_DE25_SCANOUT_SNAPSHOT_OUTSTANDING_OFFSET:  readdata <= frozen[9];
                    `FES_DE25_SCANOUT_SNAPSHOT_GRANT_LO_OFFSET:     readdata <= frozen[10];
                    `FES_DE25_SCANOUT_SNAPSHOT_GRANT_HI_OFFSET:     readdata <= frozen[11];
                    `FES_DE25_SCANOUT_SNAPSHOT_GRANT_SPAN_OFFSET:   readdata <= frozen[12];
                    `FES_DE25_SCANOUT_BUILD_ID0_OFFSET:             readdata <= BUILD_ID[31:0];
                    `FES_DE25_SCANOUT_BUILD_ID1_OFFSET:             readdata <= BUILD_ID[63:32];
                    `FES_DE25_SCANOUT_BUILD_ID2_OFFSET:             readdata <= BUILD_ID[95:64];
                    `FES_DE25_SCANOUT_BUILD_ID3_OFFSET:             readdata <= BUILD_ID[127:96];
                    `FES_DE25_SCANOUT_FIRST_FAULT_STATE_OFFSET:     readdata <= first_fault_state_sys;
                    `FES_DE25_SCANOUT_FIRST_FAULT_OCCUPANCY_OFFSET: readdata <= first_fault_occupancy_sys;
                    `FES_DE25_SCANOUT_FIRST_FAULT_GAPS_OFFSET:      readdata <= first_fault_gaps_sys;
                    default:                                        readdata <= 32'd0;
                endcase
            end

            if (write && stage_write) begin
                for (lane_i = 0; lane_i < 4; lane_i = lane_i + 1)
                    if (byteenable[lane_i]) staged[stage_index][8*lane_i +: 8] <= writedata[8*lane_i +: 8];
            end

            // Avalon master traffic & M20K write pointer (always drains outstanding responses safely)
            if (cmd_rejected) begin
                offered <= 1'b0;
                dma_fault <= 1'b1;
            end
            if (accepting) begin
                offered <= 1'b0;
                issued <= issued + {10'd0, cmd_burstcount};
            end
            if (accepting || returning)
                outstanding <= response_budget[8:0] - (returning ? 9'd1 : 9'd0);
            if (new_mem_errors != 2'b00)
                latched_mem_errors <= latched_mem_errors | new_mem_errors;

            if (returning) begin
                fifo_mem[wr_bin_sys[FIFO_ADDR_BITS-1:0]] <= avm_readdata;
                wr_bin_sys <= wr_bin_sys + 1'b1;
                wr_gray_sys <= bin2gray(wr_bin_sys + 1'b1);
            end

            diag_resp_gap <= diag_resp_next;
            diag_cmd_age  <= diag_cmd_next;
            diag_resp_max <= diag_resp_eff_max;
            diag_cmd_max  <= diag_cmd_eff_max;

            // Pixel-frame start notification (v = 0 active scan start)
            if (frame_started_fire) begin
                current_slot <= armed_slot;
                current_sequence <= armed_sequence;
                if (!COMPLETE_FRAME_ACK && frame_started_ok_cap && running && (live_errors == 32'd0)) begin
                    displayed_sequence <= armed_sequence;
                    displayed_slot <= armed_slot;
                    if (pending && (accepted_sequence == armed_sequence))
                        pending <= 1'b0;
                end
            end

            // Primary clk_sys frame & drain controller
            stop_now_sys <= !will_enable;
            case (sys_state)
                SYS_IDLE: begin
                    reader_active <= 1'b0;
                    drain_for_stop <= 1'b0;
                    if (will_enable && vblank_pref_sync[1]) begin
                        fetch_slot <= pending ? pending_slot :
                            (submit_accepted_now ? staged[6][0] : displayed_slot);
                        fetch_crop <= crop_960;
                        armed_slot <= pending ? pending_slot :
                            (submit_accepted_now ? staged[6][0] : displayed_slot);
                        armed_sequence <= pending ? accepted_sequence :
                            (submit_accepted_now ? staged[5] : displayed_sequence);
                        frame_arm_toggle_sys <= ~frame_arm_toggle_sys;
                        issued <= 18'd0;
                        reader_active <= 1'b1;
                        diag_resp_gap <= 16'd0;
                        diag_cmd_age <= 16'd0;
                        diag_resp_max <= 16'd0;
                        diag_cmd_max <= 16'd0;
                        sys_state <= SYS_ACTIVE;
                    end
                end

                SYS_ACTIVE: begin
                    if (reader_active && !offered && (issued < frame_beats) && will_enable &&
                        (next_burst != 8'd0) && (MAX_BURST_BEATS <= 8'd128) &&
                        (total_fifo_res <= {1'b0, FIFO_BEATS}) &&
                        (next_resp_res <= {1'b0, MAX_OUTSTANDING_BEATS})) begin
                        offered <= 1'b1;
                        cmd_address <= next_address;
                        cmd_burstcount <= next_burst;
                    end
                    if (frame_end_fire) begin
                        reader_active <= 1'b0;
                        if (frame_underflow_cap) begin
                            if (underflows != 32'hffffffff) underflows <= underflows + 32'd1;
                            if (!first_fault_state_sys[31]) begin
                                first_fault_state_sys <= {1'b1, fault_h_cap, fault_v_cap, 2'd3,
                                    1'b0, 2'd0, avm_read, avm_waitrequest,
                                    avm_readdatavalid, avm_response};
                                first_fault_occupancy_sys <= {9'd0, fault_lane_cap, outstanding_beats,
                                    fifo_used_cap};
                                first_fault_gaps_sys <= {diag_cmd_eff_max, diag_resp_eff_max};
                            end
                            drain_for_stop <= 1'b1;
                        end else begin
                            drain_for_stop <= !will_enable;
                        end
                        sys_state <= SYS_WAIT_MEM;
                    end else if (!will_enable || (stop_command || dma_fault)) begin
                        reader_active <= 1'b0;
                        drain_for_stop <= 1'b1;
                        sys_state <= SYS_WAIT_MEM;
                    end
                end

                SYS_WAIT_MEM: begin
                    reader_active <= 1'b0;
                    if (!will_enable) drain_for_stop <= 1'b1;
                    if (!offered && (outstanding == 9'd0) && !returning) begin
                        settle_cnt <= 2'd0;
                        sys_state <= SYS_SETTLE_WR;
                    end
                end

                SYS_SETTLE_WR: begin
                    if (!will_enable) drain_for_stop <= 1'b1;
                    if (settle_cnt == 2'd2) begin
                        drain_req_toggle_sys <= ~drain_req_toggle_sys;
                        sys_state <= SYS_WAIT_DRAIN;
                    end else begin
                        settle_cnt <= settle_cnt + 2'd1;
                    end
                end

                SYS_WAIT_DRAIN: begin
                    if (!will_enable) drain_for_stop <= 1'b1;
                    if (drain_ack_edge) begin
                        if (!drain_for_stop && frame_complete_ok_ack && running && (live_errors == 32'd0)) begin
                            displayed_sequence <= armed_sequence;
                            displayed_slot <= armed_slot;
                            if (pending && (accepted_sequence == armed_sequence))
                                pending <= 1'b0;
                        end

                        if (!drain_for_stop && !frame_underflow_cap && will_enable) begin
                            fetch_slot <= pending ? pending_slot :
                                (submit_accepted_now ? staged[6][0] : armed_slot);
                            fetch_crop <= crop_960;
                            armed_slot <= pending ? pending_slot :
                                (submit_accepted_now ? staged[6][0] : armed_slot);
                            armed_sequence <= pending ? accepted_sequence :
                                (submit_accepted_now ? staged[5] : armed_sequence);
                            frame_arm_toggle_sys <= ~frame_arm_toggle_sys;
                            issued <= 18'd0;
                            reader_active <= 1'b1;
                            diag_resp_gap <= 16'd0;
                            diag_cmd_age <= 16'd0;
                            diag_resp_max <= 16'd0;
                            diag_cmd_max <= 16'd0;
                            sys_state <= SYS_ACTIVE;
                        end else begin
                            sys_state <= SYS_IDLE;
                        end
                    end
                end

                default: sys_state <= SYS_IDLE;
            endcase

            // CSR commands & state updates
            if (submit_accepted_now) begin
                if (!configured) begin
                    grant_base <= staged[0];
                    grant_span <= staged[2];
                    generation <= {staged[4], staged[3]};
                    configured <= 1'b1;
                end
                running <= 1'b1;
                pending <= 1'b1;
                accepted_sequence <= staged[5];
                pending_slot <= staged[6][0];
            end
            if (stop_command && (FIXED_GRANT_BASE != 32'd0))
                retired <= 1'b1;
            if (stop_command || dma_fault || (new_errors != 32'd0)) begin
                running <= 1'b0;
                pending <= 1'b0;
            end
            errors <= live_errors;

            if (legal_clear) begin
                configured <= 1'b0;
                running <= 1'b0;
                pending <= 1'b0;
                grant_base <= 32'd0;
                grant_span <= 32'd0;
                generation <= 64'd0;
                accepted_sequence <= 32'd0;
                displayed_sequence <= 32'd0;
                current_sequence <= 32'd0;
                pending_slot <= 1'b0;
                displayed_slot <= 1'b0;
                current_slot <= 1'b0;
                underflows <= 32'd0;
                errors <= clock_failed ? `FES_DE25_SCANOUT_ERROR_CLOCK : 32'd0;
                latched_mem_errors <= 2'b00;
                first_fault_state_sys <= 32'd0;
                first_fault_occupancy_sys <= 32'd0;
                first_fault_gaps_sys <= 32'd0;
                issued <= 18'd0;
                cmd_address <= 28'd0;
                cmd_burstcount <= 8'd0;
                local_clear <= 1'b1;
                frame_started_fire <= 1'b0;
                frame_end_fire <= 1'b0;
                for (field = 0; field < 7; field = field + 1) staged[field] <= 32'd0;
            end

            if (snapshot_command) begin
                snapshot_serial <= snapshot_serial + 32'd1;
                frozen[0]  <= live_status;
                frozen[1]  <= generation[31:0];
                frozen[2]  <= generation[63:32];
                frozen[3]  <= accepted_sequence;
                frozen[4]  <= displayed_sequence;
                frozen[5]  <= configured ? current_sequence : 32'd0;
                frozen[6]  <= {15'd0, pending_slot, 7'd0, displayed_slot, 7'd0, configured && current_slot};
                frozen[7]  <= live_errors;
                frozen[8]  <= configured ? underflows : 32'd0;
                frozen[9]  <= {23'd0, outstanding_beats};
                frozen[10] <= grant_base;
                frozen[11] <= 32'd0;
                frozen[12] <= grant_span;
            end
        end
    end

    wire arm_frame_now = (sys_state == SYS_IDLE && will_enable && vblank_pref_sync[1]) ||
        (sys_state == SYS_WAIT_DRAIN && drain_ack_edge && !drain_for_stop && !frame_underflow_cap && will_enable);

    generate
        if (CROP_RESET_SYNC) begin : g_arm_crop_sync
            always @(posedge clk_sys) begin
                if (!reset_n)
                    arm_crop_sys <= 1'b0;
                else if (arm_frame_now)
                    arm_crop_sys <= crop_960;
            end
        end else begin : g_arm_crop_async
            always @(posedge clk_sys or negedge reset_n) begin
                if (!reset_n)
                    arm_crop_sys <= 1'b0;
                else if (arm_frame_now)
                    arm_crop_sys <= crop_960;
            end
        end
    endgenerate

    // ---- pixel_clk CEA-861 raster (VIC 4 720p60, VIC 19 720p50), M20K FWFT consumer, and CDC drain ----
    reg [10:0] h = 11'd0;
    reg [9:0]  v = 10'd720;
    reg [2:0]  pix_state = PIX_IDLE;
    reg        armed_crop_pix = 1'b0;
    reg        disp_crop_pix = 1'b0;
    reg [127:0] ram_q = 128'd0;
    reg         ram_valid_q = 1'b0;
    reg [127:0] front_q = 128'd0;
    reg         front_valid_q = 1'b0;
    reg [1:0]   lane_pix = 2'd0;

    wire [FIFO_ADDR_BITS:0] wr_bin_pix = gray2bin(wr_gray_sync1);
    wire fifo_empty_pix = (wr_bin_pix == rd_bin_pix);
    wire raw_de = (h < 11'd1280) && (v < 10'd720);
    // Both modes use 74.25 MHz and 750 lines; only the horizontal front porch differs.
    wire raw_hs = mode_50_pix ? (h >= 11'd1720 && h < 11'd1760) : (h >= 11'd1390 && h < 11'd1430);
    wire line_end_pix = (h == (mode_50_pix ? 11'd1979 : 11'd1649));
    wire raw_vs = (v >= 10'd725) && (v < 10'd730);
    wire blank_start_pix = (h == 11'd1279) && (v == 10'd719);
    wire frame_end_pix   = line_end_pix && (v == 10'd749);
    wire active_de_pix   = raw_de && (!disp_crop_pix || (h >= 11'd160 && h < 11'd1120));
    wire pillarbox_pix   = raw_de && disp_crop_pix && (h < 11'd160 || h >= 11'd1120);

    wire normal_advance = !stop_now_sync[1] && (pix_state == PIX_DISPLAY) && active_de_pix;
    wire draining_pix   = (pix_state == PIX_DRAIN);
    wire consume_front  = front_valid_q && (draining_pix || (normal_advance && (lane_pix == 2'd3)));
    wire front_needs    = !front_valid_q || consume_front;
    wire m20k_re        = !fifo_empty_pix && (!ram_valid_q || front_needs);

    always @(posedge pixel_clk or negedge pixel_reset_n) begin
        if (!pixel_reset_n) begin
            h <= 11'd0;
            v <= 10'd720;
            pix_state <= PIX_IDLE;
            armed_crop_pix <= 1'b0;
            disp_crop_pix <= 1'b0;
            ram_q <= 128'd0;
            ram_valid_q <= 1'b0;
            front_q <= 128'd0;
            front_valid_q <= 1'b0;
            lane_pix <= 2'd0;
            rd_bin_pix <= 0;
            rd_gray_pix <= 0;
            vblank_prefetch_pix <= 1'b1;
            display_ready_src_pix <= 1'b0;
            stream_ready_src_pix <= 1'b0;
            frame_started_toggle_pix <= 1'b0;
            frame_started_ok_pix <= 1'b0;
            frame_end_toggle_pix <= 1'b0;
            frame_underflow_pix <= 1'b0;
            fault_h_pix <= 11'd0;
            fault_v_pix <= 10'd0;
            fault_lane_pix <= 2'd0;
            drain_ack_toggle_pix <= 1'b0;
            wr_gray_sync0 <= 0;
            wr_gray_sync1 <= 0;
            stop_now_sync <= 2'b11;
            drain_req_sync <= 2'b00;
            frame_arm_sync <= 2'b00;
            drain_req_seen <= 1'b0;
            frame_arm_seen <= 1'b0;
            mode_50_sync <= 2'b00;
            mode_50_pix <= 1'b0;
            video_rgb <= 24'd0;
            video_de <= 1'b0;
            video_hs <= 1'b0;
            video_vs <= 1'b0;
            hdmi_vsync_toggle <= 1'b0;
            hdmi_line16_toggle <= 1'b0;
        end else begin
            // CDC synchronizers in pixel_clk
            wr_gray_sync0  <= wr_gray_sys;
            wr_gray_sync1  <= wr_gray_sync0;
            stop_now_sync  <= {stop_now_sync[0], stop_now_sys};
            drain_req_sync <= {drain_req_sync[0], drain_req_toggle_sys};
            frame_arm_sync <= {frame_arm_sync[0], frame_arm_toggle_sys};
            mode_50_sync   <= {mode_50_sync[0], mode_50_sys};
            if (frame_end_pix) mode_50_pix <= mode_50_sync[1];
            drain_req_seen <= drain_req_sync[1];
            frame_arm_seen <= frame_arm_sync[1];

            display_ready_src_pix <= display_ready;
            stream_ready_src_pix  <= stream_ready;

            // Free-running CEA-861 raster + beacon toggles
            if (line_end_pix) begin
                h <= 11'd0;
                v <= (v == 10'd749) ? 10'd0 : (v + 10'd1);
            end else begin
                h <= h + 11'd1;
            end
            vblank_prefetch_pix <= (v >= 10'd720 && v < 10'd748);
            if (v == 10'd725 && h == 11'd0)
                hdmi_vsync_toggle <= ~hdmi_vsync_toggle;
            if (h == 11'd0 && v < 10'd720 && v[3:0] == 4'd0)
                hdmi_line16_toggle <= ~hdmi_line16_toggle;

            video_hs <= raw_hs;
            video_vs <= raw_vs;

            // Dual-clock M20K synchronous read -> 2-stage FWFT unpack
            if (m20k_re) begin
                ram_q <= fifo_mem[rd_bin_pix[FIFO_ADDR_BITS-1:0]];
                ram_valid_q <= 1'b1;
                rd_bin_pix <= rd_bin_pix + 1'b1;
                rd_gray_pix <= bin2gray(rd_bin_pix + 1'b1);
            end else if (front_needs && ram_valid_q) begin
                ram_valid_q <= 1'b0;
            end

            if (front_needs) begin
                if (ram_valid_q) begin
                    front_q <= ram_q;
                    front_valid_q <= 1'b1;
                end else begin
                    front_valid_q <= 1'b0;
                end
            end

            // Active scan & pixel-domain state machine
            video_rgb <= 24'd0;
            video_de  <= 1'b0;

            if (drain_req_edge) begin
                pix_state <= PIX_DRAIN;
                lane_pix <= 2'd0;
            end else begin
                case (pix_state)
                    PIX_IDLE: begin
                        lane_pix <= 2'd0;
                        if (frame_arm_edge && !stop_now_sync[1]) begin
                            armed_crop_pix <= arm_crop_sys;
                            pix_state <= PIX_ARMED;
                        end
                    end

                    PIX_ARMED: begin
                        lane_pix <= 2'd0;
                        if (frame_end_pix && !stop_now_sync[1]) begin
                            disp_crop_pix <= armed_crop_pix;
                            frame_underflow_pix <= 1'b0;
                            if (front_valid_q) begin
                                frame_started_ok_pix <= display_ready && stream_ready;
                                frame_started_toggle_pix <= ~frame_started_toggle_pix;
                                pix_state <= PIX_DISPLAY;
                            end else begin
                                // Wait for v=0,h=0 to record exact fault coordinates if FIFO stayed empty
                                pix_state <= PIX_DISPLAY;
                            end
                        end
                    end

                    PIX_DISPLAY: begin
                        if (stop_now_sync[1]) begin
                            pix_state <= PIX_ENDED;
                        end else begin
                            if (raw_de) begin
                                video_de <= 1'b1;
                                if (pillarbox_pix) begin
                                    video_rgb <= 24'd0;
                                end else if (front_valid_q) begin
                                    video_rgb <= front_q[{lane_pix, 5'b00000} +: 24];
                                    lane_pix <= lane_pix + 2'd1;
                                end else begin
                                    // Real underflow: blank remainder and notify clk_sys
                                    video_rgb <= 24'd0;
                                    frame_underflow_pix <= 1'b1;
                                    fault_h_pix <= h;
                                    fault_v_pix <= v;
                                    fault_lane_pix <= lane_pix;
                                    frame_end_toggle_pix <= ~frame_end_toggle_pix;
                                    pix_state <= PIX_ENDED;
                                end
                            end
                            if (blank_start_pix && (disp_crop_pix || front_valid_q)) begin
                                frame_underflow_pix <= 1'b0;
                                frame_end_toggle_pix <= ~frame_end_toggle_pix;
                                pix_state <= PIX_ENDED;
                            end
                        end
                    end

                    PIX_ENDED: begin
                        // Hold finished state until clk_sys issues drain_req_edge
                    end

                    PIX_DRAIN: begin
                        lane_pix <= 2'd0;
                        if (fifo_empty_pix && !ram_valid_q && !front_valid_q) begin
                            drain_ack_toggle_pix <= ~drain_ack_toggle_pix;
                            pix_state <= PIX_IDLE;
                        end
                    end

                    default: pix_state <= PIX_IDLE;
                endcase
            end
        end
    end

    // Instantiate the full-frame acknowledgement crossing only when COMPLETE_FRAME_ACK is enabled,
    // so early-ack builds never emit a dead capture register that placement can prune (#382/#452).
    generate
        if (COMPLETE_FRAME_ACK) begin : g_complete_frame_ack
            reg frame_complete_pix = 1'b0;
            (* preserve, dont_merge *) reg frame_complete_ok_pix = 1'b0;
            (* preserve, dont_merge *) reg frame_complete_ok_cap = 1'b0;

            always @(posedge pixel_clk or negedge pixel_reset_n) begin
                if (!pixel_reset_n) begin
                    frame_complete_pix <= 1'b0;
                    frame_complete_ok_pix <= 1'b0;
                end else if (!drain_req_edge) begin
                    if (pix_state == PIX_ARMED) begin
                        if (frame_end_pix && !stop_now_sync[1])
                            frame_complete_pix <= front_valid_q && display_ready && stream_ready;
                    end else if (pix_state == PIX_DISPLAY && !stop_now_sync[1]) begin
                        if (raw_de && !pillarbox_pix) begin
                            if (front_valid_q) begin
                                if (!display_ready || !stream_ready)
                                    frame_complete_pix <= 1'b0;
                            end else begin
                                frame_complete_pix <= 1'b0;
                                frame_complete_ok_pix <= 1'b0;
                            end
                        end
                        if (blank_start_pix && (disp_crop_pix || front_valid_q))
                            frame_complete_ok_pix <= frame_complete_pix && display_ready && stream_ready;
                    end
                end
            end

            always @(posedge clk_sys or negedge reset_n) begin
                if (!reset_n)
                    frame_complete_ok_cap <= 1'b0;
                else if (frame_end_edge)
                    frame_complete_ok_cap <= frame_complete_ok_pix;
            end

            assign frame_complete_ok_ack = frame_complete_ok_cap;
        end else begin : g_no_complete_frame_ack
            assign frame_complete_ok_ack = 1'b0;
        end
    endgenerate
endmodule

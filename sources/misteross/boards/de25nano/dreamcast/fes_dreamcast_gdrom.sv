// Read-only GD-ROM transport. The host polls one ordered PIO request
// and stages one DMA word at a time. All ports are on the Holly bus clock.
// FES_DC_LEAN_TELEMETRY removes the passive PRF1/TAT1/VBT1 history/C2D1 capture
// and the AICA reset trace. The transport, menu controller, 239-line control
// and three live counters remain. Only the measurement keeps RCL1 history.
module fes_dreamcast_gdrom (
`ifdef FES_DC_GAPC_DIAGNOSTIC
    input logic [31:0] diag_trace_value,
    output logic [31:0] diag_holly_tick,
    output logic diag_select_trace,
    output logic [7:0] diag_selected_index, diag_trace_index,
`endif
    input  logic clk, reset, running,
    input  logic cpu_clk,
    input  logic [31:0] trace_retired_pc, trace_fault_pc,
    input  logic [3:0] trace_fault,
    input  logic [27:0] trace_bus_flags,
    input  logic [31:0] trace_bus_address, trace_bus_rdata,
    input  logic [3:0] mvc_bus,
`ifdef FES_DC_LEAN_TELEMETRY
    input  logic [1:0] trace_vram_read,
`endif
    input  logic [95:0] trace_c2dma,
    input  logic [5:0] trace_render,
    input  logic [32:0] trace_fb_register,
    input  logic [12:0] trace_ta,
    input  logic [3:0] trace_video_events,
    input  logic [31:0] trace_fb_control, trace_fb_size,
    input  logic scanout_latch, scanout_field,
    input  logic [23:0] scanout_address,
    output logic scanout_239_enable,
    input  logic [5:0] host_address,
    input  logic host_read, host_write,
    input  logic [3:0] host_byteenable,
    input  logic [31:0] host_writedata,
    output logic host_readdatavalid, host_writeresponsevalid,
    output logic [31:0] host_readdata,
    input  logic pio_valid,
    input  logic [28:0] pio_address,
    input  logic [3:0] pio_mask,
    input  logic pio_write,
    input  logic [31:0] pio_wdata,
    output logic pio_ready, pio_rvalid,
    output logic [31:0] pio_rdata,
    input  logic g2_valid, g2_pio, g2_write,
    input  logic [28:0] g2_address,
    input  logic [3:0] g2_mask,
    input  logic [31:0] g2_wdata,
    output logic g2_ready,
    output logic [31:0] g2_rdata,
    input  logic aica_native, aica_running, aica_fault, aica_release,
    input  logic cdda_enabled, cdda_tick,
    output logic [31:0] cdda_sample,
    input  logic [31:0] aica_pc, aica_mailbox, aica_fault_op,
    output logic [1:0] irq,
    output logic dma_valid,
    input  logic dma_ready,
    output logic [31:0] dma_data,
    input  logic maple_tx_valid, maple_tx_last, maple_cancel, maple_rx_ready,
    input  logic [1:0] maple_port,
    input  logic [2:0] maple_tx_operation,
    input  logic [31:0] maple_tx_data,
    output logic maple_tx_ready, maple_rx_valid, maple_rx_last,
    output logic [31:0] maple_rx_data
);
    typedef enum logic [1:0] {IDLE, REQUEST, RESPONSE} pio_state_t;
    pio_state_t state;
    logic was_running, dma_pending;
    logic [1:0] irq_pending;
    logic [15:0] epoch, request_token;
    logic [6:0] request_info;
    logic [28:0] request_address;
    logic [31:0] request_data, pio_reply, dma_staging, consumed;
    wire host_full_write = host_write && host_byteenable == 4'hf;
    wire current_epoch = host_writedata[31:16] == epoch;
    // The existing trace offsets are read-only from the host's perspective.
    // Use their write direction for signed stereo pairs and epoch-tagged
    // control. 0 stops, 1 resumes, 2 pauses, 3 starts a new range.
    (* ramstyle = "M20K, no_rw_check" *) logic [31:0] audio_fifo [0:511];
    logic [8:0] audio_read, audio_write;
    logic [9:0] audio_fill;
    logic audio_playing, audio_valid;
    logic [31:0] audio_head;
    wire audio_control = running && was_running && host_full_write && host_address == 'h38 &&
                         current_epoch && host_writedata[15:2] == 0;
    wire audio_flush = audio_control && (host_writedata[1] == host_writedata[0]);
    wire audio_push = !reset && running && cdda_enabled && host_full_write &&
                      host_address == 'h34 && audio_playing && !audio_fill[9];
    wire audio_present = running && cdda_enabled && audio_playing && audio_valid && !audio_control;
    wire audio_pop = audio_present && cdda_tick;
    assign cdda_sample = audio_present ? audio_head : 32'd0;

    // Refill the synchronous read port after a pop. The next AICA sample
    // is over 2,000 clocks away. Empty reads are silent and consume nothing.
    always_ff @(posedge clk) begin
        if (audio_push) audio_fifo[audio_write] <= host_writedata;
        if (audio_fill != 0 && !audio_pop) audio_head <= audio_fifo[audio_read];
        if (reset || !running || !cdda_enabled || audio_flush) begin
            audio_read <= 0;
            audio_write <= 0;
            audio_fill <= 0;
            audio_valid <= 0;
            audio_playing <= !reset && running && cdda_enabled && audio_control && host_writedata[0];
        end else begin
            if (audio_control) audio_playing <= host_writedata[0];
            audio_valid <= audio_fill != 0 && !audio_pop;
            if (audio_push) audio_write <= audio_write + 1'b1;
            if (audio_pop) audio_read <= audio_read + 1'b1;
            if (audio_push != audio_pop)
                audio_fill <= audio_push ? audio_fill + 1'b1 : audio_fill - 1'b1;
        end
    end
    logic [7:0] trace_index;
`ifndef FES_DC_LEAN_TELEMETRY
    logic [95:0] c2_snapshot;
`endif
    logic [31:0] selected_trace;
    logic [31:0] menu_input;
    logic [15:0] last_menu_buttons;
`ifdef FES_DC_GAPC_DIAGNOSTIC
    // Selected only in the private diagnostic. These tagged indices are
    // aliases of the legacy selector in the ordinary mailbox profile.
    wire trace_command = host_full_write && host_address == 'h2c;
    assign diag_select_trace = !reset && trace_command && host_writedata[31:8]==24'h474350 &&
        (host_writedata[7:4] inside {4'hb,4'hc} || host_writedata[7:0] inside {8'h8c,8'h8d});
    assign diag_selected_index = host_writedata[7:0];
    wire select_trace = trace_command && !diag_select_trace;
    logic diag_read_page;
    always_ff @(posedge clk) begin
        if (reset) begin
            diag_read_page <= 0;
            diag_trace_index <= 0;
        end else if (trace_command) begin
            diag_read_page <= diag_select_trace;
            if (diag_select_trace) diag_trace_index <= diag_selected_index;
        end
    end
`else
    wire select_trace = host_full_write && host_address == 'h2c;
`endif
`ifndef FES_DC_LEAN_TELEMETRY
    wire [31:0] trace_data, trace_status, trace_identity;
    wire trace_trigger = aica_release || (g2_ready && g2_valid && request_info[5:0] == 6'h3f &&
                         request_address == 29'h00702c00 && request_data == 32'h00000300);

    fes_dreamcast_aica_trace aica_trace (
        .clk, .cpu_clk, .reset, .trigger(trace_trigger), .token(request_token),
        .capture_live(select_trace && host_writedata[7:0] == 8'h80),
        .retired_pc(trace_retired_pc), .fault_pc(trace_fault_pc), .fault(trace_fault),
        .bus_flags(trace_bus_flags), .bus_address(trace_bus_address), .bus_rdata(trace_bus_rdata),
        .g2_address, .g2_wdata, .index(select_trace ? host_writedata[7:0] : trace_index),
        .data(trace_data), .status(trace_status), .identity(trace_identity)
    );

    // Capture each HDMI source acquisition, including repeated fields. The host
    // can distinguish interlace from game buffer flips using the field and address.
    logic [31:0] ticks, frame_seq, write_stalls, texture_stalls, divisions;
`ifdef FES_DC_GAPC_DIAGNOSTIC
    assign diag_holly_tick = ticks;
`endif
    logic active;
    logic [1:0][31:0] raster_start;
    logic retired_slot;
    logic [2:0][31:0] retired_raster;
    wire retire_raster = trace_render[5] && active;
    logic [24:0] last_address;
    logic [31:0] scan_tick, scan_seq;
    logic [5:0][31:0] completed;
`ifndef FES_DE25_GDROM_SNAPSHOT_M20K
    logic [8:0][31:0] profile_snapshot;
`endif
    always_ff @(posedge clk) begin
        if (reset || !running) begin
            ticks <= 0;
            raster_start <= '0;
            retired_slot <= 0;
            frame_seq <= 0;
            active <= 0;
            retired_raster <= '0;
            completed <= '0;
            write_stalls <= 0;
            texture_stalls <= 0;
            divisions <= 0;
            last_address <= 0;
            scan_tick <= 0;
            scan_seq <= 0;
        end else begin
            ticks <= ticks + 1'b1;
            // The writer reads the retired slot, while the active raster owns
            // the other slot. Retirement hands over the slot, not its data.
            if (retire_raster) begin
                retired_slot <= ~retired_slot;
                retired_raster <= {divisions, texture_stalls, frame_seq};
            end
            if (trace_render[1]) begin
                completed <= {retired_raster[2:1], write_stalls, ticks,
                              raster_start[retired_slot], retired_raster[0]};
                write_stalls <= 0;
            end else if (trace_render[2])
                write_stalls <= write_stalls + 1'b1;
            if (trace_render[0]) begin
                // If START and raster done coincide, reuse the old retired
                // slot. Same-edge writer completion still reads its old data.
                raster_start[retire_raster ? retired_slot : ~retired_slot] <= ticks;
                frame_seq <= frame_seq + 1'b1;
                active <= 1;
                texture_stalls <= 0;
                divisions <= 0;
            end else if (trace_render[5]) begin
                active <= 0;
            end else if (active) begin
                if (trace_render[3]) texture_stalls <= texture_stalls + 1'b1;
                if (trace_render[4]) divisions <= divisions + 1'b1;
            end
            if (scanout_latch) begin
                scan_tick <= ticks;
                scan_seq <= scan_seq + 1'b1;
                last_address <= {scanout_field, scanout_address};
            end
        end
`ifndef FES_DE25_GDROM_SNAPSHOT_M20K
        if (reset) profile_snapshot <= '0;
        else if (select_trace && host_writedata[7:0] == 8'h90)
            profile_snapshot <= {{7'b0,last_address}, scan_tick, scan_seq, completed};
`endif
    end

    // Inspect the two physical 4 MiB TA halves, not the current CPU register
    // bank. The accepted init event follows the binner, even if it was queued.
    logic [1:0][15:0] ta_packets, ta_strips;
    logic [1:0][7:0] ta_generation, ta_dma;
    logic [1:0][4:0] ta_lists;
    logic [1:0] ta_continued;
    logic [7:0] ta_reset_count;
    logic ta_reset_previous;
    logic [1:0][63:0] ta_counts;
    for (genvar bank = 0; bank < 2; bank++) begin : ta_bank
        assign ta_counts[bank] = {2'b0, ta_continued[bank], ta_lists[bank], ta_dma[bank],
                                  ta_reset_count, ta_generation[bank], ta_strips[bank], ta_packets[bank]};
        always_ff @(posedge clk) begin
            if (reset || !running) begin
                ta_generation[bank] <= 0;
                {ta_packets[bank], ta_strips[bank], ta_lists[bank], ta_dma[bank], ta_continued[bank]} <= '0;
            end else if (trace_ta[3] && trace_ta[2] == 1'(bank)) begin
                ta_generation[bank] <= ta_generation[bank] + 1'b1;
                {ta_packets[bank], ta_strips[bank], ta_lists[bank], ta_dma[bank], ta_continued[bank]} <= '0;
            end else if (trace_ta[1] == 1'(bank)) begin
                if (trace_ta[5]) ta_packets[bank] <= ta_packets[bank] + 1'b1;
                if (trace_ta[0]) ta_strips[bank] <= ta_strips[bank] + 1'b1;
                if (trace_ta[7]) ta_dma[bank] <= ta_dma[bank] + 1'b1;
                ta_lists[bank] <= ta_lists[bank] | trace_ta[12:8];
                if (trace_ta[4]) ta_continued[bank] <= 1;
            end
        end
    end

    logic [1:0][24:0] fb_address_slots;
    logic [1:0][22:0] ta_region_slots;
    logic [1:0][2:0] ta_param_slots;
    logic [2:0] live_context, pending_context;
    wire [24:0] fb_pending_sof = fb_address_slots[pending_context[0]];
    wire [22:0] ta_pending_region = ta_region_slots[pending_context[1]];
    wire [2:0] ta_pending_param = ta_param_slots[pending_context[2]];
    logic [63:0] ta_kick;
    logic [31:0] ta_requests, ta_pending_request;
    logic [7:0][31:0] ta_raster;
`ifndef FES_DE25_GDROM_SNAPSHOT_M20K
    logic [8:0][31:0] ta_snapshot;
`endif
    always_ff @(posedge clk) begin
        if (reset || !running) begin
            {fb_address_slots, ta_region_slots, ta_param_slots, live_context, pending_context,
             ta_requests, ta_pending_request} <= '0;
            {ta_kick, ta_raster, ta_reset_previous, ta_reset_count} <= '0;
        end else begin
            ta_reset_previous <= trace_ta[6];
            if (trace_ta[6] && !ta_reset_previous) ta_reset_count <= ta_reset_count + 1'b1;
            if (trace_fb_register[32]) begin
                case (trace_fb_register[31:25])
                    7'h05: begin
                        ta_requests <= ta_requests + 1'b1;
                        ta_pending_request <= ta_requests + 1'b1;
                        // Freeze one slot per register. The sole register
                        // write cannot change a slot on a STARTRENDER edge.
                        pending_context <= live_context;
                        ta_kick <= ta_counts[ta_param_slots[live_context[2]][2]];
                    end
                    7'h08: begin
                        ta_param_slots[~pending_context[2]] <= trace_fb_register[22:20];
                        live_context[2] <= ~pending_context[2];
                    end
                    7'h0b: begin
                        ta_region_slots[~pending_context[1]] <= trace_fb_register[22:0];
                        live_context[1] <= ~pending_context[1];
                    end
                    7'h18: begin
                        fb_address_slots[~pending_context[0]] <= trace_fb_register[24:0];
                        live_context[0] <= ~pending_context[0];
                    end
                    default: ;
                endcase
            end
            if (trace_render[0])
                ta_raster <= {ta_counts[ta_pending_param[2]], ta_kick,
                              {6'b0, ta_pending_param, ta_pending_region},
                              {7'b0, fb_pending_sof}, ta_pending_request, frame_seq + 32'd1};
        end
`ifdef FES_DE25_GDROM_SNAPSHOT_M20K
    end

    // Both profiles publish together. The shared host address selects either
    // publication at 0x2c or a snapshot read at 0x30, never both. Reset makes
    // all old slots unreachable.
    logic profile_present, profile_response;
    logic [3:0] profile_slot;
    wire [3:0] profile_next_slot = profile_slot + 4'd1;
    wire profile_publish = !reset && select_trace && host_writedata[7:0] == 8'h90;
    logic [4:0] profile_word;
    logic [2:0] profile_response_group;
    wire [17:0][31:0] profile_input = {ta_requests, ta_raster,
                                       {7'b0,last_address}, scan_tick, scan_seq, completed};
    logic [4:0][31:0] profile_output;
    always_comb begin
        profile_word = 5'd31;
        case (trace_index)
            8'h90: profile_word = 5'd0;
            8'h91: profile_word = 5'd1;
            8'h92: profile_word = 5'd2;
            8'h93: profile_word = 5'd3;
            8'h94: profile_word = 5'd4;
            8'h95: profile_word = 5'd5;
            8'h96: profile_word = 5'd6;
            8'h97: profile_word = 5'd7;
            8'h98: profile_word = 5'd8;
            8'h9a: profile_word = 5'd9;
            8'h9b: profile_word = 5'd10;
            8'h9c: profile_word = 5'd11;
            8'h9d: profile_word = 5'd12;
            8'h9e: profile_word = 5'd13;
            8'h9f: profile_word = 5'd14;
            8'ha9: profile_word = 5'd15;
            8'haa: profile_word = 5'd16;
            8'hab: profile_word = 5'd17;
            default: ;
        endcase
    end
    wire profile_read = !reset && host_read && host_address == 'h30 &&
`ifdef FES_DC_GAPC_DIAGNOSTIC
                        !diag_read_page &&
`endif
                        profile_present && profile_word != 5'd31;
    always_ff @(posedge clk) begin
        if (reset) begin
            profile_present <= 0;
            profile_slot <= 0;
            profile_response <= 0;
            profile_response_group <= 0;
        end else begin
            if (profile_publish) begin
                profile_present <= 1;
                profile_slot <= profile_next_slot;
            end
            profile_response <= profile_read;
            if (profile_read) profile_response_group <= profile_word[4:2];
        end
    end
    // Transpose each group of four words into four byte-lane banks (32-bit
    // write, 8-bit read). Two halfword banks hold the final pair. The narrow
    // port resolves the word in its registered address at the existing read
    // edge. Publication still writes all 18 banks on one edge and always
    // targets the next slot, away from the continuously read current slot.
    for (genvar bank = 0; bank < 18; bank++) begin : gen_profile_history
        localparam int SUBWORDS = bank < 16 ? 4 : 2;
        localparam int GROUP = bank < 16 ? bank / 4 : 4;
        localparam int LANE = bank < 16 ? bank % 4 : bank - 16;
        localparam int SELECT_BITS = $clog2(SUBWORDS);
        localparam int LANE_BITS = 32 / SUBWORDS;
        wire [31:0] packed_write;
        for (genvar word_id = 0; word_id < SUBWORDS; word_id++) begin : gen_word
            assign packed_write[word_id * LANE_BITS +: LANE_BITS] =
                profile_input[GROUP * 4 + word_id][LANE * LANE_BITS +: LANE_BITS];
        end
        /* verilator lint_off PINCONNECTEMPTY */
        altsyncram #(
            .intended_device_family("Agilex 5"), .ram_block_type("M20K"),
            .operation_mode("DUAL_PORT"), .lpm_type("altsyncram"),
            .width_a(32), .widthad_a(4), .numwords_a(16), .width_byteena_a(1),
            .width_b(LANE_BITS), .widthad_b(4 + SELECT_BITS), .numwords_b(16 * SUBWORDS), .width_byteena_b(1),
            .address_reg_b("CLOCK0"), .rdcontrol_reg_b("CLOCK0"),
            .outdata_reg_a("UNREGISTERED"), .outdata_reg_b("UNREGISTERED"),
            .outdata_aclr_a("NONE"), .outdata_aclr_b("NONE"),
            .clock_enable_input_a("BYPASS"), .clock_enable_input_b("BYPASS"),
            .clock_enable_output_a("BYPASS"), .clock_enable_output_b("BYPASS"),
            .power_up_uninitialized("TRUE"), .read_during_write_mode_mixed_ports("DONT_CARE")
        ) snapshot (
            .clock0(clk), .clock1(1'b1), .address_a(profile_next_slot), .data_a(packed_write),
            .wren_a(profile_publish), .rden_a(1'b1), .q_a(),
            .address_b({profile_slot, profile_word[SELECT_BITS-1:0]}), .data_b({LANE_BITS{1'b0}}),
            .wren_b(1'b0), .rden_b(1'b1), .q_b(profile_output[GROUP][LANE * LANE_BITS +: LANE_BITS]),
            .aclr0(1'b0), .aclr1(1'b0), .addressstall_a(1'b0), .addressstall_b(1'b0),
            .byteena_a(1'b1), .byteena_b(1'b1), .clocken0(1'b1), .clocken1(1'b1),
            .clocken2(1'b1), .clocken3(1'b1), .eccstatus()
        );
        /* verilator lint_on PINCONNECTEMPTY */
`else
        if (reset) ta_snapshot <= '0;
        else if (select_trace && host_writedata[7:0] == 8'h90)
            ta_snapshot <= {ta_requests, ta_raster};
`endif
    end
`else // FES_DC_LEAN_TELEMETRY
    // Live Holly-clock time, render starts and HDMI source acquisitions.
    // The host reads each word directly and derives rates from the deltas.
    logic [31:0] ticks, frame_seq, scan_seq;
`ifdef FES_DC_GAPC_DIAGNOSTIC
    assign diag_holly_tick = ticks;
`endif
    always_ff @(posedge clk)
        if (reset || !running)
            {ticks, frame_seq, scan_seq} <= '0;
        else begin
            ticks <= ticks + 32'd1;
            if (trace_render[0]) frame_seq <= frame_seq + 32'd1;
            if (scanout_latch) scan_seq <= scan_seq + 32'd1;
        end

`ifdef FES_DC_PLAYABLE
    // RPS1, a private, passive P1 WRAM instruction counter. The two
    // clocks are related. Each direction has a register boundary. Read
    // after the programming write has propagated and disarm between
    // different targets. No signal feeds any CPU or device transaction.
    logic [7:0][31:0] sample_view;
    logic [7:0][23:0] sample_targets;
    logic sample_wrampc;
    logic [14:0] sample_now, sample_then;
    always_ff @(posedge cpu_clk) begin
        sample_wrampc <= trace_c2dma[95] && trace_retired_pc[31:24] == 8'h8c && !trace_retired_pc[0];
        sample_now <= trace_c2dma[94:80];
        sample_then <= sample_now;
    end
    for (genvar slot = 0; slot < 8; ++slot) begin : sample_slot
        // Register three-bit comparisons in place of a copy of each
        // target. The last slice has two bits. The two enable stages
        // still disarm the counter on the matching sample edge.
        logic [7:0] fragments;
        logic armed, enabled, hit;
        logic [15:0] count;
        logic [15:0] last;
        always_ff @(posedge clk) begin
            if (reset || !running)
                sample_targets[slot] <= '0;
            else if (select_trace && host_writedata[7:0] == 8'he0 + 8'(slot))
                sample_targets[slot] <= host_writedata[31:8];
            sample_view[slot] <= {count, last};
        end
        always_ff @(posedge cpu_clk) begin
            for (int part = 0; part < 7; ++part)
                fragments[part] <= trace_retired_pc[3*part+1+:3] == sample_targets[slot][3*part+:3];
            fragments[7] <= trace_retired_pc[23:22] == sample_targets[slot][22:21];
            armed <= sample_targets[slot][23];
            enabled <= armed;
            hit <= sample_wrampc && (&fragments);
            if (!enabled) begin
                count <= '0;
                last <= '0;
            end else if (hit) begin
                count <= count + 1'd1;
                last <= {1'b1, sample_then};
            end
        end
    end
`else
    // Passive Holly event history. TA already stages one clock, so delay
    // the other pulse sources to match it. Stored tick is the commit edge,
    // one clock after ALL events in the same row. No backpressure or clear
    // command. Only the producer pointer resets, making old rows invisible.
    logic record_live;
    logic [5:0] render_events;
    wire [11:0] render_flags = {render_events[5], trace_ta[7], trace_ta[12:8], render_events[4:0]};
    logic [15:0] record_head;
    (* ramstyle = "M20K, no_rw_check" *) logic [39:0] render_log [0:511];
    logic [39:0] selected_record;
    always_ff @(posedge clk) begin
        record_live <= running && !reset;
        render_events <= {trace_fb_register[32:25] == {1'b1, 7'h51},
                          trace_video_events[2], trace_render[1], trace_render[5],
                          trace_render[0], trace_fb_register[32:25] == {1'b1, 7'h05}};
        if (reset || !running)
            record_head <= '0;
        else if (record_live && |render_flags)
            record_head <= record_head + 16'd1;
    end
    // Read a committed slot with bits 16:8 of TraceIndex. The host samples
    // head before and after the batch and rejects overwritten slots, even
    // if the two reads straddle the ring wrap.
    always_ff @(posedge clk) begin
        if (record_live && |render_flags)
            render_log[record_head[8:0]] <= {render_flags, ticks[27:0]};
        if (select_trace)
            selected_record <= render_log[host_writedata[16:8]];
    end
`endif

    // The machine keeps its trace ports. Without a load here, synthesis
    // removes their producers.
    wire unused_lean_telemetry = &{1'b0, cpu_clk, trace_retired_pc, trace_fault_pc, trace_fault,
        trace_bus_flags, trace_bus_address, trace_bus_rdata, trace_c2dma, trace_render[5:1],
        trace_fb_register, trace_ta, trace_video_events, trace_fb_control[31:1],
        trace_fb_size[31:20], trace_fb_size[9:0], scanout_field, scanout_address,
        aica_release, mvc_bus, trace_vram_read};
`endif

    // Bits [1:0] denote applied FB_R_CTRL/FB_R_SIZE writes, [3:2] VBlank
    // out/in IRQ pulses. Keep the first mode writes, even repeated values,
    // so the host cannot miss a transient mode between polls.
`ifndef FES_DC_LEAN_TELEMETRY
    logic [15:0] vblank_in_count, vblank_out_count;
    logic [31:0] vblank_in_tick, vblank_out_tick;
    logic [4:0] boot_length, boot_committed_length;
    logic boot_full;
    // One staged 128-bit event writes all four word banks atomically.
    // Read only committed slots, so a valid read cannot alias the pending write.
    wire boot_history_select = &trace_index[7:6];
    wire boot_history_read = !reset && host_read && host_address == 'h30 &&
`ifdef FES_DC_GAPC_DIAGNOSTIC
                        !diag_read_page &&
`endif
        boot_history_select && {1'b0, trace_index[5:2]} < boot_committed_length;
    logic [3:0][31:0] boot_history_word;
    logic [1:0] boot_history_bank;
    logic boot_history_response;
`endif
    logic [31:0] host_other_readdata;
`ifdef FES_DC_LEAN_TELEMETRY
    assign host_readdata = host_other_readdata;
`else
`ifdef FES_DE25_GDROM_SNAPSHOT_M20K
    assign host_readdata = boot_history_response ? boot_history_word[boot_history_bank] :
                           profile_response ? profile_output[profile_response_group] :
                           host_other_readdata;
`else
    assign host_readdata = boot_history_response ?
        boot_history_word[boot_history_bank] : host_other_readdata;
`endif
`endif
`ifndef FES_DC_LEAN_TELEMETRY
    for (genvar bank = 0; bank < 4; bank++) begin : gen_boot_history
        (* ramstyle = "M20K" *) logic [31:0] words [0:15];
        always_ff @(posedge clk) begin
            if (boot_pending)
                words[boot_pending_slot] <= boot_pending_value[bank * 32 +: 32];
            if (boot_history_read && trace_index[1:0] == 2'(bank))
                boot_history_word[bank] <= words[trace_index[5:2]];
        end
    end
    (* preserve *) logic boot_pending;
    (* preserve *) logic [3:0] boot_pending_slot;
    (* preserve *) logic [127:0] boot_pending_value;
    logic [4:0][31:0] boot_snapshot;
`endif
    localparam logic [1:0] SCANOUT_239_ON_DEMAND = 2'd2;
    logic [1:0] scanout_239_mode;
`ifdef FES_DC_LEAN_TELEMETRY
    logic guest_239_active;
`else
    logic guest_239_active, saw_239_request, saw_239_latch;
    logic [15:0] first_239_request_vblank, first_239_latch_vblank;
`endif
    wire guest_239_request = running && trace_fb_control[0] && trace_fb_size[19:10] == 10'd238;
    assign scanout_239_enable = scanout_239_mode == 2'd1 ||
                                (scanout_239_mode == SCANOUT_239_ON_DEMAND && guest_239_active);
    // Reset invalidates every history slot via boot_length. Do not feed the
    // fabric reset into the RAM write logic: any write on the reset edge can
    // only hit an unpublished slot and is unreachable after reset.
`ifndef FES_DC_LEAN_TELEMETRY
    wire boot_history_write = running && was_running && (|trace_video_events[1:0]) && !boot_length[4];
`endif
    always_ff @(posedge clk) begin
        if (reset) scanout_239_mode <= SCANOUT_239_ON_DEMAND;
        else if (!running && host_full_write && host_address == 'h30 &&
                 (host_writedata & 32'hffff_fffc) == 32'h5649_4400 && host_writedata[1:0] != 2'd3)
            scanout_239_mode <= host_writedata[1:0];

        // The PVR descriptor and scanout reader are in the same clock domain.
        // Register the guest's request before it reaches framebuffer fetch.
        guest_239_active <= !reset && guest_239_request;
`ifndef FES_DC_LEAN_TELEMETRY
        if (reset || (running && !was_running)) begin
            saw_239_request <= 0;
            saw_239_latch <= 0;
            first_239_request_vblank <= 0;
            first_239_latch_vblank <= 0;
        end else begin
            if (guest_239_request && !saw_239_request) begin
                saw_239_request <= 1;
                first_239_request_vblank <= vblank_in_count;
            end
            if (guest_239_request && scanout_latch && !saw_239_latch) begin
                saw_239_latch <= 1;
                first_239_latch_vblank <= vblank_in_count;
            end
        end

        if (reset || (running && !was_running)) begin
            vblank_in_count <= 0;
            vblank_out_count <= 0;
            vblank_in_tick <= 0;
            vblank_out_tick <= 0;
            boot_length <= 0;
            boot_committed_length <= 0;
            boot_full <= 0;
        end else begin
            boot_committed_length <= boot_length;
            if (running) begin
                if (trace_video_events[2]) begin
                    vblank_in_count <= vblank_in_count + 1'b1;
                    vblank_in_tick <= ticks;
                end
                if (trace_video_events[3]) begin
                    vblank_out_count <= vblank_out_count + 1'b1;
                    vblank_out_tick <= ticks;
                end
                if (|trace_video_events[1:0]) begin
                    if (boot_history_write) boot_length <= boot_length + 1'b1;
                    else boot_full <= 1;
                end
            end
        end
        // The last counted event commits on this snapshot edge, before
        // the host can read any of its words.
        if (reset) boot_snapshot <= '0;
        else if (select_trace && host_writedata[7:0] == 8'ha1)
            boot_snapshot <= {ticks, vblank_out_tick, vblank_in_tick, vblank_in_count, vblank_out_count,
                              24'b0, running, scanout_239_enable, boot_full, boot_length};
`endif
    end

`ifndef FES_DC_LEAN_TELEMETRY
    always_ff @(posedge clk) begin
        boot_pending <= boot_history_write;
        if (boot_history_write) begin
            boot_pending_slot <= boot_length[3:0];
            boot_pending_value <= {trace_fb_size, trace_fb_control,
                vblank_in_count[14:0], vblank_out_count[14:0], trace_video_events[1:0], ticks};
        end
    end
`endif

`ifdef FES_DC_LEAN_TELEMETRY
    always_comb
        case (trace_index)
            8'h90: selected_trace = ticks;
            8'h91: selected_trace = frame_seq;
            8'h92: selected_trace = scan_seq;
`ifndef FES_DC_PLAYABLE
            8'h93: selected_trace = 32'h52434c31; // RCL1
            8'h94: selected_trace = {16'b0, record_head};
            8'h95: selected_trace = selected_record[31:0];
            8'h96: selected_trace = {24'b0, selected_record[39:32]};
`else
            8'he8, 8'he9, 8'hea, 8'heb, 8'hec, 8'hed, 8'hee, 8'hef:
                selected_trace = sample_view[trace_index[2:0]];
            8'hf0, 8'hf1, 8'hf2, 8'hf3, 8'hf4, 8'hf5, 8'hf6, 8'hf7:
                selected_trace = {sample_targets[trace_index[2:0]], 8'b0};
            8'hf8: selected_trace = 32'h52505331; // RPS1
`endif

            8'h99: selected_trace = 32'h4c544d31; // LTM1
            8'ha0: selected_trace = 32'h56425431; // VBT1 control and live status
            8'ha1: selected_trace = {24'b0, running, scanout_239_enable, 6'b0};
            8'ha6: selected_trace = {27'b0, scanout_239_enable, 2'b0, scanout_239_mode};
            8'hac: selected_trace = aica_pc;
            8'had: selected_trace = aica_mailbox;
            8'hae: selected_trace = {30'b0, aica_fault, aica_running};
            8'haf: selected_trace = aica_fault_op;
            default: selected_trace = '0;
        endcase
`else
    always_comb
        casez (trace_index)
            8'h88: selected_trace = c2_snapshot[31:0];
            8'h89: selected_trace = c2_snapshot[63:32];
            8'h8a: selected_trace = c2_snapshot[95:64];
            8'h8b: selected_trace = 32'h43324431; // C2D1
`ifdef FES_DE25_GDROM_SNAPSHOT_M20K
            8'h90,8'h91,8'h92,8'h93,8'h94,8'h95,8'h96,8'h97,8'h98,
            8'h9a,8'h9b,8'h9c,8'h9d,8'h9e,8'h9f,8'ha9,8'haa,8'hab:
                selected_trace = '0; // unpublished snapshot or synchronous profile read
`else
            8'h90,8'h91,8'h92,8'h93,8'h94,8'h95,8'h96,8'h97,8'h98:
                selected_trace = profile_snapshot[trace_index[3:0]];
`endif
            8'h99: selected_trace = 32'h50524631; // PRF1
`ifndef FES_DE25_GDROM_SNAPSHOT_M20K
            8'h9a,8'h9b,8'h9c,8'h9d,8'h9e,8'h9f:
                selected_trace = ta_snapshot[{1'b0, trace_index[2:0]} - 4'd2];
`endif
            8'ha8: selected_trace = 32'h54415431; // TAT1
`ifndef FES_DE25_GDROM_SNAPSHOT_M20K
            8'ha9,8'haa,8'hab: selected_trace = ta_snapshot[4'd5 + {2'b0, trace_index[1:0]}];
`endif
            8'ha0: selected_trace = 32'h56425431; // VBT1
            8'ha1, 8'ha2, 8'ha3, 8'ha4, 8'ha5:
                selected_trace = boot_snapshot[trace_index[2:0] - 3'd1];
            8'ha6: selected_trace = {27'b0, scanout_239_enable, saw_239_latch, saw_239_request, scanout_239_mode};
            8'ha7: selected_trace = {first_239_request_vblank, first_239_latch_vblank};
            8'hac: selected_trace = aica_pc;
            8'had: selected_trace = aica_mailbox;
            8'hae: selected_trace = {30'b0, aica_fault, aica_running};
            8'haf: selected_trace = aica_fault_op;
            8'b11??????: selected_trace = '0; // invalid slot or synchronous history read
            default: selected_trace = trace_data;
        endcase
`endif

    fes_dreamcast_menu_controller menu_controller (
        .clk, .reset(reset || !running), .cancel(maple_cancel),
        .tx_valid(maple_tx_valid), .tx_last(maple_tx_last), .port_number(maple_port),
        .tx_operation(maple_tx_operation), .tx_data(maple_tx_data), .tx_ready(maple_tx_ready),
        .rx_ready(maple_rx_ready), .rx_valid(maple_rx_valid), .rx_last(maple_rx_last), .rx_data(maple_rx_data),
        .buttons(menu_input[15:0]), .stick(menu_input[31:16]), .last_buttons(last_menu_buttons)
    );

    always_ff @(posedge clk)
        if (reset || !running)
            menu_input <= 0;
        else if (host_full_write && host_address == 'h3c)
            menu_input <= host_writedata;

    assign pio_ready = running && state == RESPONSE && !request_info[6];
    assign g2_ready = running && state == RESPONSE && request_info[6];
    assign g2_rdata = pio_reply;
    assign irq = running ? irq_pending : 2'b00;
    // Fence the DMA queue during a task-file access so the software drive
    // observes already-accepted words before changing the command or resetting.
    assign dma_valid = running && dma_pending && state == IDLE && !pio_valid && !g2_valid;

    always_ff @(posedge clk) begin
        if (reset) begin
            host_readdatavalid <= 0;
            host_writeresponsevalid <= 0;
            host_other_readdata <= 0;
`ifndef FES_DC_LEAN_TELEMETRY
            boot_history_response <= 0;
            boot_history_bank <= '0;
`endif
            trace_index <= 0;
`ifndef FES_DC_LEAN_TELEMETRY
            c2_snapshot <= 0;
`endif
        end else begin
            host_readdatavalid <= host_read;
            host_writeresponsevalid <= host_write;
            if (select_trace) begin
                trace_index <= host_writedata[7:0];
`ifndef FES_DC_LEAN_TELEMETRY
                if (host_writedata[7:0] == 8'h88)
                    c2_snapshot <= trace_c2dma;
`endif
            end
`ifndef FES_DC_LEAN_TELEMETRY
`ifdef FES_DE25_GDROM_SNAPSHOT_M20K
            // The RAM supplies the read response for one cycle. Capture
            // it in the existing holding register if the host goes idle.
            if (profile_response && !host_read)
                host_other_readdata <= profile_output[profile_response_group];
`endif
`endif
            if (host_read) begin
`ifndef FES_DC_LEAN_TELEMETRY
                boot_history_response <= boot_history_read;
                if (boot_history_read) boot_history_bank <= trace_index[1:0];
`endif
                case (host_address)
                    'h00: host_other_readdata <= 32'h44434731; // DCG1
                    'h04: host_other_readdata <= {epoch, audio_fill, 1'b0, cdda_enabled,
                                                   aica_native, dma_pending, state == REQUEST, running};
                    'h08: host_other_readdata <= {request_token, 9'b0, request_info};
                    'h0c: host_other_readdata <= request_data;
                    'h1c: host_other_readdata <= consumed;
                    'h28: host_other_readdata <= {3'b0, request_address};
`ifdef FES_DC_GAPC_DIAGNOSTIC
                    'h30: host_other_readdata <= diag_read_page ? diag_trace_value : selected_trace;
`else
                    'h30: host_other_readdata <= selected_trace;
`endif
`ifndef FES_DC_LEAN_TELEMETRY
                    'h34: host_other_readdata <= trace_status;
                    'h38: host_other_readdata <= trace_identity;
`endif
                    'h3c: host_other_readdata <= {last_menu_buttons, menu_input[15:0]};
                    default: host_other_readdata <= 0;
                endcase
            end
        end
    end

    always_ff @(posedge clk) begin
        if (reset) begin
            state <= IDLE;
            was_running <= 0;
            epoch <= 0;
            request_token <= 0;
            request_info <= 0;
            request_address <= 0;
            request_data <= 0;
            pio_reply <= 0;
            pio_rvalid <= 0;
            pio_rdata <= 0;
            dma_pending <= 0;
            dma_staging <= 0;
            dma_data <= 0;
            consumed <= 0;
            irq_pending <= 0;
        end else begin
            was_running <= running;
            pio_rvalid <= 0;
            if (running != was_running)
                epoch <= epoch + 1'b1;
            if (!running) begin
                state <= IDLE;
                dma_pending <= 0;
                irq_pending <= 0;
            end else begin
                case (state)
                    IDLE: if (pio_valid || g2_valid) begin
                        request_token <= request_token + 1'b1;
                        request_info <= pio_valid ? {2'b01, pio_write, pio_mask} :
                                                    {1'b1, g2_pio, g2_write, g2_mask};
                        request_address <= pio_valid ? pio_address : g2_address;
                        request_data <= pio_valid ? pio_wdata : g2_wdata;
                        state <= REQUEST;
                    end
                    REQUEST: if (host_full_write && host_address == 'h14 &&
                                 host_writedata[31:16] == request_token) begin
                        irq_pending <= host_writedata[1:0];
                        if (host_writedata[2])
                            dma_pending <= 0;
                        state <= RESPONSE;
                    end
                    RESPONSE: if (request_info[6] ? g2_valid : pio_valid) begin
                        pio_rvalid <= !request_info[6] && !request_info[4];
                        pio_rdata <= pio_reply;
                        state <= IDLE;
                    end
                    default: state <= IDLE;
                endcase
                if (host_full_write) begin
                    case (host_address)
                        'h10: pio_reply <= host_writedata;
                        'h18: dma_staging <= host_writedata;
                        'h20: if (current_epoch && !dma_pending && state == IDLE && !pio_valid && !g2_valid) begin
                            dma_pending <= 1;
                            dma_data <= dma_staging;
                        end
                        'h24: if (current_epoch)
                            irq_pending <= host_writedata[1:0];
                        default: ;
                    endcase
                end
                if (dma_valid && dma_ready) begin
                    dma_pending <= 0;
                    consumed <= consumed + 1'b1;
                end
            end
        end
    end
endmodule
`ifdef FES_DC_LEAN_TELEMETRY
// One sample per 100 MHz edge. Keep simultaneous events in one row.
module mvc2 #(
    parameter logic [31:0] TARGET = 540,
    parameter logic [26:0] LAST = 99999999,
    parameter bit PT = 0, OVERLAP = 0
)(
    input wire clk,reset,running,
    input wire [31:0] ticks,seq,pc,
    input wire [5:0] render,
    input wire [3:0] bus_state, // WRITE_REPLY, burst, BREADY, BVALID
    input wire [1:0] clear_code,gate,
    input wire kick,vbi,select_row,
    input wire [4:0] ta_edge, // source, context bank, PT PCW accepted, TA ingress captured
    input wire pt_done,
    input wire [12:0] overlap,
    input wire [1:0] region_port, vram_read,
    input wire [8:0] addr,
    output wire [31:0] meta,
    output reg [31:0] anchor,previous,
    output reg [26:0] stalls,waits,
    output reg [(OVERLAP ? 96 : 72)-1:0] row,
    output wire [31:0] phase_meta,phase_word
);
    // Pipeline related-clock PC, events and free-running ticks together.
    reg [31:0] t,p;
    reg [12:0] f;
    reg arm,valid,gate_d,gn;
    localparam HISTORY_WIDTH = OVERLAP ? 96 : 72;
    reg [10:0] geometry;
    reg [9:0] phases;
    wire region_external_wait = overlap[10] && region_port[0];
    wire region_selected_wait = region_external_wait && region_port[1];
    reg [1:0] geometry_seen;
    wire bank = ta_edge[2];
    wire init_matches = overlap[1] && overlap[2] == bank;
    wire first_geometry = overlap[0] && (render[0] || init_matches || !geometry_seen[bank]);
    always @(posedge clk) if (OVERLAP) begin
        if (reset || !running || render[0])
            geometry_seen <= 0;
        if (overlap[1])
            geometry_seen[overlap[2]] <= 0;
        if (!reset && running && overlap[0])
            geometry_seen[bank] <= 1;
        geometry <= {overlap[9:5], overlap[4:3], overlap[2:1], bank, first_geometry};
        // The extra phases are mutually exclusive subsets of region_wait.
        phases <= {region_selected_wait && vram_read == 3,
                   region_selected_wait && vram_read == 2,
                   region_selected_wait && vram_read == 0,
                   region_external_wait && !region_port[1],
                   overlap[12:10], render[4:2]};
    end
    always @(posedge clk) begin
        valid <= running && !reset;
        t <= ticks;
        p <= PT && ta_edge[1] ? previous : pc;
        arm <= render[0] && seq == TARGET-1;
        gate_d <= gate[1];
        gn <= gate[0];
        f <= {PT ? ta_edge[1] : gate[1]!=gate_d, vbi,kick,clear_code,
              PT ? {pt_done,ta_edge[4:2]} : bus_state,
              render[2],render[1],render[5],render[0]};
    end
    reg active,closed,overflow,ended,first_done,seen_wait,seen_vector;
    reg [9:0] n;
    reg [1:0] gate_seen;
    reg [26:0] deadline;
    wire start = arm && !active && !closed;
    wire finish = active && t[26:0]==deadline;
    wire capture = valid && (start || active) && running && !reset;
    wire fb_wait = !PT && f[7:4]==4'b1110;
    wire drain = !first_done && (ended || f[1]);
    wire vector_wait = fb_wait && p==32'h8c00fa00;
    wire record = capture && (finish || |f[12:8] || (PT && f[7]) || |f[2:0] ||
        (OVERLAP ? (|geometry[10:4] || geometry[2] || geometry[0]) : t[20:0]==0) ||
        (vector_wait && !seen_vector) ||
        (!PT && drain && ((fb_wait && !seen_wait) || &f[7:4])));
    (* ramstyle="M20K" *) reg [HISTORY_WIDTH-1:0] history [0:511];
    always @(posedge clk) begin
        if (record && !n[9]) history[n[8:0]] <= HISTORY_WIDTH'({OVERLAP ? geometry : 11'b0,f,p,t[26:0]});
        if (select_row) row <= history[addr];
    end
    always @(posedge clk) begin
        if (reset || !running || !valid) begin
            active<=0; closed<=0; overflow<=0; n<=0;
            anchor<=0; previous<=0; stalls<=0; waits<=0;
            ended<=0; first_done<=0; seen_wait<=0; seen_vector<=0; gate_seen<=0;
        end else begin
            // PT records use the original capture tick as the row payload.
            // The one-beat ingress latch cannot capture a new beat on the
            // cycle that the decoder accepts the pending one.
            if (PT ? ta_edge[0] && !closed : f[0] && !active && !closed && !start)
                previous <= PT ? ticks : t;
            if (start) begin
                active<=1;
                anchor<=t;
                deadline<=t[26:0]+LAST;
            end
            if (finish) begin active<=0; closed<=1; end
            if (capture) begin
                if (f[1]) ended<=1;
                if (f[2]) first_done<=1;
                if (f[3]) stalls<=stalls+1'b1;
                if (drain && fb_wait) begin
                    waits<=waits+1'b1;
                    seen_wait<=1;
                end
                if (vector_wait) seen_vector<=1;
                if (!PT && f[12]) gate_seen[gn]<=1;
                if (record) begin
                    if (n[9]) overflow<=1;
                    else n<=n+1'b1;
                end
            end
        end
    end
    if (OVERLAP) begin : render_profile
        // DONE snapshots the counters for one frame. Serialize the snapshot
        // into one small RAM while accumulating the following render.
        reg [31:0] header;
        reg [26:0] cycles [0:9], snapshot [0:9];
        reg [4:0] frames;
        reg [3:0] write_word;
        reg rendering, saving, lost;
        (* ramstyle="M20K" *) reg [31:0] samples [0:255];
        reg [31:0] result;
        always @(posedge clk) begin
            if (select_row) result <= samples[addr[7:0]];
            if (saving)
                samples[{write_word[3], frames[3:0], write_word[2:0]}] <=
                    write_word == 0 ? header :
                    {5'b0,snapshot[write_word[3] ? 4'd6 + {2'b0,write_word[1:0]} : write_word - 4'd1]};
        end
        always @(posedge clk) begin
            if (reset || !running || !valid) begin
                frames <= 0;
                write_word <= 0;
                rendering <= 0;
                saving <= 0;
                lost <= 0;
            end else begin
                if (saving) begin
                    if (write_word == 11) begin
                        saving <= 0;
                        frames <= frames + 1'b1;
                    end else begin
                        write_word <= write_word == 6 ? 4'd8 : write_word + 1'b1;
                    end
                end
                if (capture && f[2]) begin
                    if (rendering && !saving && !frames[4]) begin
                        header <= t;
                        for (int i=0; i<10; i++)
                            snapshot[i] <= cycles[i];
                        saving <= 1;
                        write_word <= 0;
                    end else begin
                        lost <= 1;
                    end
                    rendering <= 0;
                end
                if (capture && f[0]) begin
                    if (rendering && !f[2])
                        lost <= 1;
                    rendering <= 1;
                    for (int i=0; i<10; i++)
                        cycles[i] <= 27'(phases[i]);
                end else if (capture && rendering && !f[2]) begin
                    for (int i=0; i<10; i++)
                        if (phases[i]) cycles[i] <= cycles[i]+1'b1;
                end
            end
        end
        assign phase_meta = {24'b0,closed && !saving,lost,1'b0,frames};
        assign phase_word = result;
    end else begin : no_profile
        assign phase_meta = 0;
        assign phase_word = 0;
    end
    assign meta={TARGET[13:0],PT ? (OVERLAP ? 2'b11 : 2'b10) : gate_seen,seen_vector,first_done,ended,overflow,closed,active,n};
endmodule

`endif

`ifdef FES_DC_LEAN_TELEMETRY
module soul_ta_wait_profile (
    input wire clk, reset, running, active, closed,
    input wire [31:0] ticks,
    input wire render_ack, dma_launch, dma_final_offer, ta_bank,
    input wire [7:0] cpu_samples,
    input wire sq_wait,
    input wire [3:0] dma_sample,
    input wire [2:0] sq_reason,
    input wire [1:0] posted_samples,
    input wire [5:0] cpu_details,
    input wire select_word,
    input wire [8:0] addr,
    output wire [31:0] meta,
    output reg [31:0] word, sq_word
);
    typedef enum logic [1:0] {IDLE, CPU, DMA} phase_t;
    phase_t phase;
    reg armed, dma_bank, delayed_sq_wait;
    reg [31:0] opened;
    reg [27:0] count [0:4];
    wire [1:0] delta [0:4];
    for (genvar i=0; i<4; i++) begin : sample_delta
        assign delta[i] = phase == CPU ? 2'(cpu_samples[i]) + 2'(cpu_samples[i+4]) :
                                         2'(dma_sample[i]);
    end
    assign delta[4] = {1'b0, phase == CPU && delayed_sq_wait};

    // CPU records cover W7 through the first DMA launch, using the two
    // preceding SH-4 samples at each Holly edge. DMA records cover launch
    // through the first offer of its last beat, excluding that offer edge.
    wire cpu_end = phase == CPU && dma_launch;
    wire dma_end = phase == DMA && dma_final_offer;
    wire publish = active && (cpu_end || dma_end);
    wire begin_cpu = active && render_ack;
    wire begin_dma = active && armed && dma_launch;
    wire count_now = active && (phase == CPU || (phase == DMA && !dma_final_offer));

    // Companion words use the same record number and publication boundary.
    // Six binner classes and the remaining causes partition SQ backpressure.
    // Word seven counts posted-write interlocks in SH-4 cycles.
    reg [2:0] delayed_sq_reason;
    reg [27:0] sq_count [0:7];
    wire [1:0] sq_delta [0:7];
    for (genvar i=0; i<7; i++) begin : sq_reason_delta
        assign sq_delta[i] = {1'b0, delayed_sq_wait && delayed_sq_reason == 3'(i)};
    end
    assign sq_delta[7] = 2'(posted_samples[0]) + 2'(posted_samples[1]);

    // Associate the detailed CPU counts with the first DMA record. The
    // companion words of DMA records were unused. Keep their existing size.
    reg detail_pending;
    reg [27:0] detail_count [1:7], detail_snapshot [1:7];
    wire [1:0] detail_delta [1:7];
    for (genvar i=1; i<=7; i++) begin : cpu_detail_delta
        assign detail_delta[i] = 2'(cpu_details[2:0] == 3'(i)) +
                                 2'(cpu_details[5:3] == 3'(i));
    end
    always @(posedge clk) begin
        if (reset || !running) detail_pending <= 0;
        else if (publish && dma_end) detail_pending <= 0;
        else if (active && cpu_end) detail_pending <= 1;

        for (int i=1; i<=7; i++) begin
            if (begin_cpu) detail_count[i] <= 0;
            else if (active && cpu_end)
                detail_snapshot[i] <= detail_count[i] + 28'(detail_delta[i]);
            else if (active && phase == CPU)
                detail_count[i] <= detail_count[i] + 28'(detail_delta[i]);
        end
    end

    reg [31:0] snapshot [0:7], sq_snapshot [0:7];
    reg [6:0] records;
    reg [2:0] index;
    reg saving, lost;
    (* ramstyle="M20K" *) reg [31:0] history [0:511];
    (* ramstyle="M20K" *) reg [31:0] sq_history [0:511];
    always @(posedge clk) begin
        if (select_word) begin
            word <= history[addr];
            sq_word <= sq_history[addr];
        end
        if (saving && !reset && running)
            sq_history[{records[5:0],index}] <= sq_snapshot[index];
        delayed_sq_reason <= sq_reason;
        if (saving && !reset && running)
            history[{records[5:0],index}] <= snapshot[index];
        delayed_sq_wait <= sq_wait;
    end
    always @(posedge clk) begin
        if (reset || !running) begin
            phase <= IDLE;
            armed <= 0;
            saving <= 0;
            records <= 0;
            lost <= 0;
            index <= 0;
        end else begin
            if (saving) begin
                if (index == 7) begin
                    saving <= 0;
                    records <= records + 1'b1;
                end else index <= index + 1'b1;
            end
            if (publish) begin
                if (saving || records[6] || (dma_end && ta_bank != dma_bank)) begin
                    lost <= 1;
                end else begin
                    snapshot[0] <= {30'b0,dma_end,ta_bank};
                    snapshot[1] <= opened;
                    snapshot[2] <= ticks;
                    for (int i=0; i<5; i++)
                        snapshot[3+i] <= {4'b0,count[i]} + (cpu_end ? 32'(delta[i]) : 32'd0);
                    if (cpu_end) begin
                        for (int i=0; i<8; i++)
                            sq_snapshot[i] <= 32'(sq_count[i]) + 32'(sq_delta[i]);
                    end else begin
                        sq_snapshot[0] <= detail_pending ? 32'h44575131 : 32'd0; // DWQ1
                        for (int i=1; i<=7; i++)
                            sq_snapshot[i] <= detail_pending ? {4'b0,detail_snapshot[i]} : 32'd0;
                    end
                    index <= 0;
                    saving <= 1;
                end
            end
            if (begin_cpu || begin_dma) begin
                if ((begin_cpu && (phase != IDLE || begin_dma)) ||
                    (begin_dma && phase == DMA && !dma_end))
                    lost <= 1;
                phase <= begin_dma ? DMA : CPU;
                armed <= 1;
                opened <= ticks;
                dma_bank <= ta_bank;
                for (int i=0; i<5; i++) count[i] <= 0;
                for (int i=0; i<8; i++) sq_count[i] <= 0;
            end else if (active && dma_end) begin
                phase <= IDLE;
            end else if (count_now) begin
                for (int i=0; i<5; i++) count[i] <= count[i] + 28'(delta[i]);
                if (phase == CPU)
                    for (int i=0; i<8; i++) sq_count[i] <= sq_count[i] + 28'(sq_delta[i]);
            end
        end
    end
    assign meta = {22'b0,phase != IDLE,closed && !saving,lost,records};
endmodule
`endif

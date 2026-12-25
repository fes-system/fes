// Shared Dreamcast memory in FPGA-side LPDDR4. Drain queued framebuffer tile rows
// into AXI bursts of up to four physically interleaved 256-bit beats.
module fes_dreamcast_vram_axi #(parameter int BIN_DEPTH = 4) (
    output logic [3:0] mvc_bus,
    input  logic clk, reset, memory_ready,
    input  logic valid, write, framebuffer_write,
    output logic framebuffer_read,
    output logic [1:0] framebuffer_read_beat,
    input  logic [127:0] framebuffer_row_beat,
    input  logic [4:0] framebuffer_last_lane,
    input  logic [28:0] address,
    input  logic [3:0] mask,
    input  logic [31:0] wdata,
    input  logic [511:0] pvr_mem_pack_data,
    input  logic [15:0] pvr_mem_pack_mask,
    output logic ready, fault,
    output logic [31:0] rdata,
    output logic [255:0] read_line,
    // Captured PVR client identity. CPU/DMA accesses share the same
    // aperture but require the original scalar response and timing.
    input logic texture_select, hint_valid,
    // Scene client only. bin_done releases its payload after AW and W,
    // bin_unretired fences publication until every ordered B succeeds.
    input logic bin_select,
    output logic bin_pending, bin_done, bin_unretired,
    output logic row_inflight, row_retire,
    input logic [28:0] hint_address,
    output logic hint_taken, hint_ar,
    output logic region_offer, texture_offer,
    output logic [22:4] region_line_tag,
    output logic region_snoop,
    output logic [17:0] region_snoop_line,
    input  logic sys_valid, sys_ram, sys_flash,
`ifdef FES_DC_LEAN_TELEMETRY
    input  logic sys_cpu_owner,
    output logic [2:0] trace_wram_phase,
    output logic [6:0] trace_wram_events,
    output logic trace_wram_write,
`ifdef FES_DC_WRAM_WRITE_GATHER
    output logic [1:0] trace_gather_b,
`endif
`endif
    input  logic sys_read_line, sys_narrow,
    input  logic [23:0] sys_address,
    input  logic [3:0] sys_mask,
    input  logic [31:0] sys_wdata,
    input  logic [14:0] sys_preview,
    input  logic [223:0] sys_victim,
    input  logic sys_bundle,
    output logic sys_ready, sys_rvalid, sys_r_last, sys_pair,
    output logic [31:0] sys_first,
    output logic [31:0] sys_rdata,
    input  logic wave_valid, wave_write,
    input  logic [20:2] wave_word,
    input  logic [3:0] wave_mask,
    input  logic [31:0] wave_wdata,
    output logic wave_ready,
    output logic [31:0] wave_rdata,
    input  logic loader_valid, loader_write,
    input  logic [24:2] loader_word,
    input  logic [3:0] loader_mask,
    input  logic [31:0] loader_wdata,
    output logic loader_started, loader_ready, idle,
`ifdef FES_DC_LEAN_TELEMETRY
    output logic [1:0] trace_vram_read,
`endif
    output logic [24:0] axi_awaddr, axi_araddr,
    output logic axi_awvalid, axi_arvalid, axi_wvalid,
    input  logic axi_awready, axi_arready, axi_wready,
    output logic [7:0] axi_arlen,
    output logic [7:0] axi_awlen,
    output logic axi_wlast,
    output logic [255:0] axi_wdata,
    output logic [31:0] axi_wstrb,
    input  logic axi_bvalid, axi_rvalid, axi_rlast,
    input  logic [1:0] axi_bresp, axi_rresp,
    input  logic [255:0] axi_rdata,
    output logic axi_bready, axi_rready
);
    typedef enum logic [3:0] {IDLE, WRITE_BEAT, WRITE_REPLY, READ_ADDR, READ_REPLY, READ_WORD, DONE, ROW_START, SIDE_DRAIN} state_t;
    state_t state;
    logic [22:2] vram_word;
    logic [24:2] word_address, captured_address;
    logic system_owner, vram_owner, loader_owner, wave_owner, grant_wave, grant_system, selected_write;
    logic last_system, last_wave;
    logic wave_request, wave_cache_hit, wave_fast_ready, wave_bus_ready;
    logic [3:0] selected_mask;
    logic [31:0] selected_data;
    logic aw_pending, w_pending;
    logic video_hit;
    logic gather_word, gather_pending, drain_prefix, gather_failed;
    logic local_word;
    // A compact CPU line owns AW/W/B while independent VRAM reads proceed.
    // Only one older row may remain in the fixed-ID response queue.
    // No earlier scene write, serial gather, or additional writer may join.
    logic line_take, line_active, line_done, victim_transfer;
    wire line_wait = line_active && !aw_pending && !w_pending;
    wire line_b = line_wait && !bin_pending && axi_bvalid && !reset;
    wire line_fence = line_active || line_done;

    // A verified, aligned WRAM beat has its own stable line store. Let only
    // disjoint PVR and AICA requests issue while the CPU drains that beat.
    logic draining_line;
    logic [2:0] drain_lane;
    // One independent aligned WRAM fill. The shared AXI read ID orders
    // both replies. Neither channel may post a second read of its own.
    typedef enum logic [2:0] {FREE, PROBE, ISSUE, WAIT_R, DELIVER, RELOAD} fill_t;
    fill_t fill;
    logic [23:5] fill_tag;
    logic [2:0] ordinal;
    logic [2:0] fill_lane;
    logic fill_narrow;
    logic fill_scalar;
    logic [2:0] scalar_lane;
    always_ff @(posedge clk) if (take_fill) begin
        fill_scalar <= !sys_read_line;
        scalar_lane <= sys_address[4:2];
    end
    always_ff @(posedge clk) if (take_fill) fill_narrow <= sys_narrow;
    logic older_pvr, fill_error;
    wire filling = fill != FREE;
    logic preview, preview_pending;
    logic [23:10] next_high;
    wire start_preview, start_follow;
    logic follow, follow_pending;
    always_ff @(posedge clk) begin
        preview_pending <= !reset && line_take && sys_bundle && sys_preview[14];
        if (line_take) next_high <= sys_preview[13:0];
        if (reset) preview <= 0;
        else if (fill == FREE) preview <= start_preview;
    end
    logic bin_launch;
    // One fixed AXI ID. Newest block first, oldest response retires
    // by shrinking the live prefix. Repeated blocks stay independently live.
    localparam int BC = $clog2(BIN_DEPTH+1);
    logic [BC-1:0] bin_count;
    logic [22:8] bin_blocks [0:BIN_DEPTH-1];
    logic bin_failed;
    assign bin_pending = |bin_count;
    // A row enters an empty queue, so its reply always precedes any
    // younger bin replies. A framebuffer reply is not a strip dependency.
    wire strip_pending = bin_count > BC'(row_inflight);
    assign bin_unretired = strip_pending || bin_failed;
    wire bin_response = bin_pending && axi_bvalid && !reset;
    wire final_row = burst && !split_row;
    wire issued = state == WRITE_BEAT && (bin_launch || final_row) &&
                    (!aw_pending || axi_awready) && (!w_pending || (axi_wready && axi_wlast));
    wire bin_push = issued && bin_launch;
    wire row_push = issued && final_row;
    assign row_retire = bin_response && row_inflight;
    function automatic logic conflicts(input logic [22:8] block_tag);
        conflicts = 0;
        for (int i=0; i<BIN_DEPTH; i++)
            if (bin_count > BC'(i) && bin_blocks[i] == block_tag) conflicts = 1;
    endfunction
    wire bin_access = valid && !framebuffer_write &&
         ((texture_select && !write && address[28:23] == 6'h08 && !conflicts(address[22:8])) ||
          (bin_select && address[28:23] == 6'h0a && address[1:0] == 0 &&
           (write ? bin_count < BC'(BIN_DEPTH) : !conflicts(address[21:7]))));
    always_ff @(posedge clk) begin
        if (reset) begin
            bin_count <= 0;
            row_inflight <= 0;
            bin_failed <= 0;
            bin_done <= 0;
        end else begin
            bin_done <= bin_push;
            if (row_push) row_inflight <= 1;
            else if (row_retire) row_inflight <= 0;
            if (bin_response && !row_inflight && axi_bresp != 0) bin_failed <= 1;
            if (issued) begin
                for (int i=1; i<BIN_DEPTH; i++) bin_blocks[i] <= bin_blocks[i-1];
                bin_blocks[0] <= captured_address[22:8];
            end
            case ({issued,bin_response})
                2'b10: bin_count <= bin_count + 1'b1;
                2'b01: bin_count <= bin_count - 1'b1;
                default: ;
            endcase
        end
    end
    wire take_fill, take_demand;
    // One speculative aligned block, younger than a texture or scene demand.
    // The existing fixed-ID path accepts two reads, so a younger WRAM
    // refill can issue once the first of these two bursts retires.
    typedef enum logic [1:0] {EMPTY, CHECK_TAG, SEND_HINT, WAIT_HINT} hint_state_t;
    hint_state_t side;
    logic [22:5] hint_tag;
    logic [2:0] side_beat, beat;
    logic scene_hint;
    logic side_over;
    logic texture_owner;
    logic saved_hint;
    logic [22:5] saved_tag;
    // One retryable block, no data ownership until the tag check.
    logic [7:0] hint_age;
    wire offered = hint_valid && hint_address[28:23]==6'h08;
    wire owned_block = state == READ_REPLY && (texture_owner || scene_owner);
    wire saved_main = owned_block && saved_tag[22:8]==captured_address[22:8];
    wire live_hint = saved_hint && !saved_main;
    wire [22:5] candidate = live_hint ? saved_tag : hint_address[22:5];
    assign hint_ar = side == SEND_HINT;
    wire drain_side = side == WAIT_HINT && (state == SIDE_DRAIN || state == DONE);
    wire side_response = !reset && drain_side && axi_rvalid;
    wire side_ok = !side_over && axi_rresp == 0 && (axi_rlast == (&side_beat));
    wire side_write = side_response && side_ok && !fault && memory_ready && cache_ready;
    wire side_end = side_response && axi_rlast;
    wire side_active = side == SEND_HINT || side == WAIT_HINT;
    // A held demand whose tag probe missed outranks speculation.
    // The inflight block already covers all of its texture siblings.
    // Qualify demand priority before a WRAM refill can withdraw a hint.
    wire idle_hint_port = state == READ_REPLY && side == EMPTY && !fault && memory_ready &&
        !filling && !axi_rvalid;
    wire promote_demand = probing && !probe_hit && texture_select &&
        vram_word[22:8] != captured_address[22:8];
    wire promote = idle_hint_port && promote_demand && !take_fill;
    wire discard = fault || !memory_ready || (valid && write) || loader_valid;
    (* keep *) wire hint_candidate = idle_hint_port && !promote_demand && !discard && !reset && cache_ready &&
        (texture_owner || scene_owner) && (live_hint || offered) &&
        candidate[22:8] != captured_address[22:8] &&
        !conflicts(candidate[22:8]);
    wire try_hint = hint_candidate && !take_fill;
    // A scene burst which starts late in a block often needs the next
    // block. Only use an empty hint slot before the first reply. Keep
    // priority for texture and WRAM, and never cross a 4 KiB boundary.
`ifdef FES_DC_PVR_BURST
    wire chase_scene = !reset && state == READ_REPLY && scene_owner &&
        side == EMPTY && beat == 0 && !axi_rvalid && !discard && cache_ready &&
        !filling && !take_fill && !bin_pending && !offered && !live_hint &&
        captured_address[7:5] >= 3 && !(&captured_address[11:8]);
`else
    wire chase_scene = 1'b0;
`endif
    // RVALID preempts the RAM tag read. Retry until actually
    // checked, superseded by a demand, invalidated, or aged out.
    wire checked = side==CHECK_TAG && !axi_rvalid && saved_tag==hint_tag;
    wire duplicate = (owned_block && hint_address[22:8]==captured_address[22:8]) ||
        (side!=EMPTY && hint_address[22:8]==hint_tag[22:8]) ||
        (live_hint && hint_address[22:8]==saved_tag[22:8]);
    wire release_hint = saved_main || checked || (&hint_age) ||
        (promote && saved_tag[22:8]==vram_word[22:8]) ||
        (ready && valid && texture_select && address[22:8]==saved_tag[22:8]);
    assign hint_taken = !reset && !discard && offered && !duplicate &&
        (!saved_hint || release_hint) && !conflicts(hint_address[22:8]);
    always_ff @(posedge clk) begin
        if (reset) begin
            side <= EMPTY;
            scene_hint <= 0;
            saved_hint <= 0;
            texture_owner <= 0;
        end else begin
            if (state == IDLE)
                texture_owner <= texture_select && port_grant && !grant_system && !grant_wave &&
                    !loader_valid && valid && !write && !framebuffer_write &&
                    address[28:23]==6'h08;
            if (discard || release_hint) saved_hint <= 0;
            if (saved_hint) hint_age <= hint_age + 1'b1;
            if (hint_taken) begin
                saved_hint <= 1;
                hint_age <= 0;
                saved_tag <= hint_address[22:5];
            end
            if (side == EMPTY)
                scene_hint <= !promote && !try_hint && chase_scene;
            case (side)
                EMPTY: if (promote) begin
                    hint_tag <= vram_word[22:5];
                    side <= SEND_HINT;
                end else if (try_hint) begin
                    hint_tag <= candidate;
                    side <= CHECK_TAG;
                end else if (chase_scene) begin
                    hint_tag <= {captured_address[22:12],captured_address[11:8]+4'd1,3'b0};
                    side <= SEND_HINT;
                end
                CHECK_TAG: if (axi_rvalid || fault || !memory_ready ||
                    (video_q[265] && video_q[264:256]==hint_tag[22:14]))
                    side <= EMPTY;
                else side <= SEND_HINT;
                SEND_HINT: if (axi_arready) begin
                    side <= WAIT_HINT;
                    side_beat <= 0;
                    side_over <= 0;
                end
                WAIT_HINT: if (side_response) begin
                    if (&side_beat) side_over <= 1;
                    side_beat <= side_beat + 1'b1;
                    if (axi_rlast) side <= EMPTY;
                end
            endcase
        end
    end
    // A packed write stays within a physical 128-byte window. Protect
    // the whole aligned texture block until the write response arrives.
    // When the WRAM address has been accepted, an independent VRAM
    // post can use AW/W. The existing grant still fences line writes,
    // loader ownership and pending B. No read is issued during a post.
    wire offer_main =
                      (!line_fence || (!loader_valid && !grant_wave && valid && !write && !framebuffer_write)) &&
                      !bin_done && !bin_failed && (!bin_pending || (bin_access && !loader_valid)) &&
                      (!filling || (fill != ISSUE && fill != PROBE && !loader_valid && !grant_wave &&
                      valid && (!write || framebuffer_write || bin_access)));
    wire allow_main = !line_take && offer_main;
    wire system_request = !line_fence && !filling && !draining_line && sys_valid && !gather_failed && !local_word;
    wire port_free = offer_main && !(draining_line && loader_valid) && state == IDLE && memory_ready;
    wire port_grant = !line_take && port_free && !drain_prefix;

    // Each queued row spans up to 64 linear bytes. Physical VRAM interleaves
    // the two banks by 32-bit word: a beat carries 16 bytes of this bank.
    // Holly retains the queued row slot until the final response retires.
    // Beat indices are physical quarters in that slot, not burst-relative.
    logic [22:6] row_group;
    logic [4:0] first_lane, last_lane;
    wire [1:0] first_beat = first_lane[4:3], last_beat = last_lane[4:3];
    logic [1:0] send_beat;
    logic burst, split_row;
    // In framebuffer mode the low two mask bits suppress the first
    // and last byte respectively, for odd RGB888 clip boundaries.
    logic trim_start, trim_end;

    // WSTRB protects the opposite bank and clipped pixels. Replicating the
    // payload into both bank lanes keeps the data path independent of bank.
    function automatic logic [255:0] beat_data(input logic [127:0] pixels);
        for (int i=0; i<4; i++)
            beat_data[i*64+:64] = {2{pixels[i*32+:32]}};
    endfunction
    function automatic logic [31:0] beat_mask(input logic [1:0] index);
        for (int i=0; i<4; i++) begin
            logic [3:0] bytes_enabled;
            logic [4:0] even_lane, odd_lane;
            even_lane = {index, 3'(2*i)};
            odd_lane = even_lane + 1'b1;
            bytes_enabled = {{2{odd_lane >= first_lane && odd_lane <= last_lane}},
                             {2{even_lane >= first_lane && even_lane <= last_lane}}};
            if (trim_start && even_lane == first_lane) bytes_enabled[0] = 0;
            if (trim_start && odd_lane == first_lane) bytes_enabled[2] = 0;
            if (trim_end && !split_row && even_lane == last_lane) bytes_enabled[1] = 0;
            if (trim_end && !split_row && odd_lane == last_lane) bytes_enabled[3] = 0;
            beat_mask[i*8+:8] = row_group[22] ? {bytes_enabled, 4'b0} : {4'b0, bytes_enabled};
        end
    endfunction

    logic flash_program, flash_erase, flash_id, programming, erasing;
    logic [11:0] first_line, last_line, erase_end;
    logic [31:0] program_data;
    fes_dreamcast_flash flash (
        .clk, .reset,
        .command_valid(port_grant && !loader_valid && grant_system && sys_flash && selected_write),
        .word_address(sys_address[16:2]), .byte_enable(sys_mask), .data(sys_wdata),
        .id_mode(flash_id), .program_byte(flash_program), .erase(flash_erase), .first_line, .last_line
    );

    // The linear aperture places the two 4 MiB banks end to end.
    // In the interleaved aperture each bank contributes a four-byte word.
    assign vram_word = address[24] ? {address[21:2], address[22]} : address[22:2];
    // Arbitration history survives loader/wave traffic. Keep it separate
    // from the active reply's one-hot route so that the reply and RAM-refill
    // controls do not also drive the next AXI request's wide select tree.
    assign grant_wave = !bin_pending && wave_request && ((!system_request && !valid) || !last_wave);
    // When the system is asking, only a new wave turn can win.
    assign grant_system = !bin_pending && (!wave_request || last_wave) &&
                          system_request && (!valid || !last_system);
    wire row_grant = valid && framebuffer_write && !grant_system && !grant_wave && !loader_valid;
    wire pack_grant = valid && write && !loader_valid && !grant_wave && !grant_system &&
                      |pvr_mem_pack_mask;
    // Scene data is held through B. The request names the final word.
    // The first occupied quarter selects AW, independently of W progress.
    logic isp_active;
    wire [1:0] pack_first = |pvr_mem_pack_mask[3:0] ? 0 :
                            |pvr_mem_pack_mask[7:4] ? 1 :
                            |pvr_mem_pack_mask[11:8] ? 2 : 3;
    function automatic logic [31:0] isp_mask(input logic [1:0] index);
        for (int i=0; i<4; i++)
            isp_mask[8*i +: 8] = {{4{pvr_mem_pack_mask[4*index+i] && address[22]}},
                                   {4{pvr_mem_pack_mask[4*index+i] && !address[22]}}};
    endfunction
    wire [1:0] next_pack = send_beat + 1'b1;
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset)
        isp_active |-> valid && write && !framebuffer_write &&
                       $stable({address,pvr_mem_pack_mask,pvr_mem_pack_data}));
    assert property (@(posedge clk) disable iff (reset)
        isp_active && axi_wvalid |-> |axi_wstrb);
`endif
    // The enabled synchronous RAM read lands on the same edge that the
    // bus consumes the already prefetched word. Never issue on W stalls.
    wire [2:0] row_lookahead = {1'b0, send_beat} + 3'd2;
    always_comb begin
        framebuffer_read = 0;
        framebuffer_read_beat = 0;
        if (!reset) case (state)
            IDLE: if (port_grant && row_grant) begin
                framebuffer_read = 1;
                framebuffer_read_beat = address[5:4];
            end
            ROW_START: if (first_beat < last_beat) begin
                framebuffer_read = 1;
                framebuffer_read_beat = first_beat + 1'b1;
            end
            WRITE_BEAT: if (burst && w_pending && axi_wready &&
                           row_lookahead <= {1'b0, last_beat}) begin
                framebuffer_read = 1;
                framebuffer_read_beat = row_lookahead[1:0];
            end
            // A split advances the linear address group, not the queued
            // RAM slot. The next local AXI burst restarts at quarter zero.
            WRITE_REPLY: if (axi_bvalid && burst && split_row) begin
                framebuffer_read = 1;
                framebuffer_read_beat = 2'd0;
            end
            default: ;
        endcase
    end
    assign word_address = loader_valid ? loader_word :
                          grant_wave ? {4'b0110, wave_word} : // 0x00c00000–0x00dfffff.
                          !grant_system ? {2'b0, vram_word} :
                          sys_ram ? {1'b1, sys_address[23:2]} :
                                    {3'b010, sys_address[21:2]};
    assign selected_write = loader_valid ? loader_write : grant_wave ? wave_write : grant_system ? |sys_mask : write;
    assign selected_mask = loader_valid ? loader_mask : grant_wave ? wave_mask : grant_system ? sys_mask : mask;
    assign selected_data = line_take || (grant_system && !loader_valid) ? sys_wdata :
                           loader_valid ? loader_wdata : grant_wave ? wave_wdata : wdata;
    // Collect lanes 0..6 before AXI arbitration. PVR and wave occupy
    // disjoint physical ranges. The loader and every competing system
    // request (including DMA and uncached aliases) must see the prefix.
    logic [223:0] prefix_data;
    logic [23:5] prefix_tag;
    logic [27:0] prefix_mask;
`ifdef FES_DC_WRAM_WRITE_GATHER
    logic [2:0] next_victim_word;
    logic [3:0] prefix_age;
    // A packed-only master drives sys_bundle from this same predicate.
    wire full_aligned = sys_read_line && sys_mask == 4'hf;
    wire mapped = sys_valid && sys_ram && sys_address[1:0] == 0;
    wire victim_request = full_aligned && mapped;
    wire serial = full_aligned && !sys_bundle;
    wire read_slot = vram_owner && (state == READ_ADDR || state == READ_REPLY ||
                     state == READ_WORD || state == SIDE_DRAIN);
    // A row retires on its own response (including a failing response).
    // An earlier scene failure blocks further grants, so do not speculate
    // through an unresolved scene write even to a disjoint address.
    wire row_only = row_inflight && !strip_pending && BIN_DEPTH > 1;
    // Route a complete WRAM word through the same independent AW/W/B
    // slot as a dirty line. Only that word has active strobes. The owner
    // still receives its normal scalar B response, including a failed B.
    // An uncommitted scene or prefix continues to fence all younger stores.
    wire scalar_word = !sys_bundle && !sys_read_line && sys_valid && sys_ram &&
                       !sys_flash && (&sys_mask) && sys_address[1:0] == 0;
    wire line_candidate = !reset && !line_fence && (!bin_pending || row_only) && !bin_done && !bin_failed &&
                       !gather_pending && !gather_failed && !filling && !draining_line &&
                       !loader_valid && memory_ready &&
                       ((sys_bundle && victim_request) || scalar_word);
    wire row_competes = line_candidate && row_only;
    assign line_take = line_candidate && (read_slot || (state == IDLE && (grant_system || row_only)));
    always_ff @(posedge clk) begin
        line_done <= line_b && (!victim_transfer || axi_bresp == 0);
        if (reset || line_b) line_active <= 0;
        else if (line_take) line_active <= 1;
    end
    wire victim_offer = !loader_valid && grant_system && victim_request;
    wire matches_prefix = serial && mapped && !loader_valid && !fault && !gather_failed &&
                          sys_address[4:2] == next_victim_word &&
                          (!gather_pending || sys_address[23:5] == prefix_tag);
    assign local_word = !filling && !draining_line && !reset && memory_ready && matches_prefix && next_victim_word != 7 &&
                        !(victim_transfer && state != IDLE);
    always_ff @(posedge clk) begin
        if (local_word || line_take) begin
            prefix_tag <= sys_address[23:5];
        end
    end
    for (genvar n=0;n<7;n++) begin : collected
        // At most one serial lane changes. A full command latches all seven.
        always_ff @(posedge clk)
            if (line_take)
                prefix_data[32*n+:32] <= sys_victim[32*n+:32];
            else if (local_word && next_victim_word == n)
                prefix_data[32*n+:32] <= sys_wdata;
    end
    // Unused byte lanes have zero strobes, including after a reset.
    assign prefix_mask = (28'h1 << (4*next_victim_word)) - 28'h1;
    wire victim_error = !bin_pending && axi_bvalid && axi_bready && axi_bresp != 0 && victim_transfer;
`ifdef FES_DC_LEAN_TELEMETRY
    logic gathered_transfer;
    always_ff @(posedge clk) begin
        if (reset) gathered_transfer <= 0;
        else if (line_take) gathered_transfer <= sys_bundle;
        else if (!line_active && state == IDLE && memory_ready) gathered_transfer <= drain_prefix || gather_word;
    end
    wire committed_gather = !bin_pending && axi_bvalid && axi_bready && axi_bresp == 0 && gathered_transfer;
    // A group starts in lane zero. Lane seven is enabled only on a full line.
    assign trace_gather_b = {committed_gather && axi_wstrb[31],
                             committed_gather && !axi_wstrb[31]};
`endif
    // Latch the owner at issue. A prefix can have a different requester
    // waiting at B, and after a drain the same victim continues one word at
    // a time. Hold the dirty line on ANY failed part, without retrying bytes
    // of unknown disposition. Only actual groups count towards the profile.
    always_ff @(posedge clk) begin
        if (reset) begin
            victim_transfer <= 0;
            gather_failed <= 0;
        end else if (line_take)
            victim_transfer <= sys_bundle;
        else if (victim_error)
            gather_failed <= 1;
        else if (!line_active && state == IDLE && memory_ready)
            victim_transfer <= drain_prefix || victim_offer;
    end
    assign gather_pending = next_victim_word != 0;
    // A full CPU victim owns the line. An older partial gather must
    // drain before this command, even when both name the same line.
    assign gather_word = grant_system && matches_prefix && next_victim_word == 7;
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset)
        port_grant && grant_system && victim_request && sys_bundle |-> loader_valid);
    assert property (@(posedge clk) disable iff (reset)
        line_take |-> !local_word && !gather_pending && !filling && !take_fill &&
        !port_grant && !loader_started && (!bin_pending || row_only) &&
        (sys_bundle ? sys_address[4:2] == 3'd7 : scalar_word));
    assert property (@(posedge clk) disable iff (reset)
        line_active |-> (!bin_pending || row_only) && !bin_launch && !sys_ready && !loader_started &&
        !gather_pending && !grant_system && (!filling || preview) && !isp_active &&
        !burst && (prefix_payload == victim_transfer) && state != WRITE_REPLY && state != WRITE_BEAT &&
        (!port_grant || (valid && !write && !loader_valid && !grant_wave && !framebuffer_write)));
    assert property (@(posedge clk) disable iff(reset)
        line_active && axi_awvalid && !axi_awready |=> axi_awvalid && $stable(axi_awaddr));
    assert property (@(posedge clk) disable iff(reset)
        line_active && axi_wvalid && !axi_wready |=> axi_wvalid &&
            $stable({axi_wstrb,axi_wdata,axi_wlast}));
    assert property (@(posedge clk) disable iff(reset)
        line_active |-> axi_awaddr[24] && axi_awaddr[4:0] == 0 && axi_awlen == 0 &&
            (victim_transfer ? (&axi_wstrb) :
             (axi_wstrb == (32'hf << {sys_address[4:2],2'b0}) && axi_wdata == {8{sys_wdata}})) &&
            axi_wlast && !programming && !erasing);
    assert property (@(posedge clk) disable iff(reset)
        physical_store && !line_take |-> physical_tag == word_address[23:5]);
    assert property (@(posedge clk) disable iff(reset)
        line_done |-> $past(line_b && (!victim_transfer || axi_bresp == 0)) && sys_ready && !line_active);
    assert property (@(posedge clk) disable iff (reset)
        sys_valid && sys_bundle && !sys_ready |=> !sys_valid || $stable({sys_victim,sys_address,sys_wdata}));
`endif
    assign drain_prefix = !bin_pending && gather_pending && !matches_prefix &&
                          (loader_valid || sys_valid || &prefix_age);
    always_ff @(posedge clk) begin
        if (reset || (state == IDLE && memory_ready && drain_prefix) || (port_grant && gather_word))
            next_victim_word <= 0;
        else if (local_word)
            next_victim_word <= next_victim_word + 3'd1;
        if (reset || !gather_pending || local_word)
            prefix_age <= 0;
        else if (!(&prefix_age))
            prefix_age <= prefix_age + 4'd1;
    end
`else
    wire row_competes = 1'b0;
    wire unused_victim = ^{sys_bundle, sys_victim};
    assign {line_take, line_active, line_done, victim_transfer} = '0;
    assign {local_word, prefix_data, prefix_mask, prefix_tag} = '0;
    assign {gather_word, gather_pending, drain_prefix, gather_failed} = '0;
`endif
    assign axi_awaddr = line_active ? {1'b1, prefix_tag, 5'b0} : {captured_address[24:5], 5'b0};
    // Texture taps visit both sides of the requested beat. Fetch an
    // aligned block and preserve the original address for tag lookup.
    logic [2:0] demand_offset;
    wire [2:0] first_index = captured_address[7:5] - demand_offset;
    assign axi_araddr = hint_ar ? {2'b0,hint_tag[22:8],8'b0} : fill == ISSUE ? {1'b1,fill_tag[23:8],ordinal,5'b0} :
                        {captured_address[24:8],first_index,5'b0};
    wire fill_first = fill == WAIT_R && !older_pvr;
    wire main_rvalid = axi_rvalid && !fill_first;
    wire fill_beat = fill_first && axi_rvalid && !reset;
    wire main_ar = state == READ_ADDR && !video_hit;
    // On a local hit the full validated line loads on this edge.
    // Acknowledge now and send lane zero on the next clock.
    wire ahead_hit;
    // The last accepted WRAM beat closes the refill. Lane zero
    // remains registered, including a one-beat line or a bad response.
    wire single_head;
    wire fill_ack = !reset && !preview && ((fill_beat && axi_rlast && !single_head) ||
                                          fill == RELOAD || ahead_hit);
    // A CPU line read reserves the port at the accepted lookup. Its
    // bridge owns the request until the final response, including when
    // a watchdog has discarded the issuing CPU transaction. A real hit
    // supplies the first pair immediately after the registered lookup.
    // On a miss wait for the full, checked burst exactly as before.
    wire claim_pair = LOOK_AHEAD && take_demand && sys_read_line && !sys_narrow;
    wire paired_read = LOOK_AHEAD && !fill_scalar && !fill_narrow;
    wire pair_hit = paired_read && !preview && ahead_hit;
    wire read_ack = claim_pair || (!paired_read && fill_ack);
    wire fill_word = !reset && (fill == DELIVER || pair_hit);
    assign axi_awlen = (burst || isp_active) ? {6'b0, (last_beat - first_beat)} : 8'b0;
    assign axi_wlast = !(burst || isp_active) || send_beat == last_beat;
    assign axi_awvalid = !reset && (line_active || state == WRITE_BEAT) && aw_pending;
    // Keep only the four unique PVR words. Replicate at the pins.
    // The WRAM prefix is interlocked by victim_transfer through B.
    logic [127:0] video_payload;
    logic [31:0] scalar_payload;
    logic prefix_payload;
    wire [1:0] pack_index = state == WRITE_BEAT ? next_pack : pack_first;
    wire [127:0] pack_payload = pvr_mem_pack_data[128*pack_index+:128];
    assign axi_wdata = prefix_payload ? {scalar_payload, prefix_data} :
                       beat_data((isp_active || burst) ? video_payload : {4{scalar_payload}});
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff(reset)
        axi_wvalid && prefix_payload |-> !local_word);
    assert property (@(posedge clk) disable iff(reset)
        axi_wvalid && !axi_wready |=> axi_wvalid && $stable(axi_wdata));
`endif
    assign axi_wvalid = !reset && (line_active || state == WRITE_BEAT) && w_pending;
`ifdef FES_DC_LEAN_TELEMETRY
    // 0: awaiting adapter ownership, 1: local service, 2: AXI address,
    // 3: AXI read response. The PVR qualifies this with its held region grant.
    assign trace_vram_read = !vram_owner || state == IDLE ? 2'd0 :
                             main_ar ? 2'd2 : state == READ_REPLY ? 2'd3 : 2'd1;
`endif
    assign mvc_bus = {state == WRITE_REPLY || bin_pending || line_wait, burst, axi_bready, axi_bvalid};
    assign axi_bready = !reset && (state == WRITE_REPLY || bin_pending || line_wait);
    assign axi_arvalid = !reset && (fill == ISSUE || main_ar || hint_ar);
    assign axi_rready = !reset && (fill_first || state == READ_REPLY || drain_side);
    // Cover the offer edge before filling becomes visible to START.
    // A waiting loader cancels the offer and retains immediate priority.
    wire port_empty = !line_fence && !bin_pending && !bin_unretired && !bin_done &&
                      !filling && !draining_line && state == IDLE && !gather_pending;
    assign idle = (!follow_pending || loader_valid) && port_empty && !reset;
    assign loader_started = idle && memory_ready && loader_valid;
    assign loader_ready = !reset && state == DONE && loader_owner;
    // Only the two Holly ports support early completion. Keep the
    // scene word lane with the transaction until its critical beat.
    logic scene_owner;
    always_ff @(posedge clk) begin
        if (reset) scene_owner <= 0;
        else if (state == IDLE)
            scene_owner <= bin_select && port_grant && !grant_system && !grant_wave &&
                !loader_valid && valid && !write && !framebuffer_write &&
                address[28:23] == 6'h0a;
    end
    wire early_owner = texture_owner || scene_owner;
    // Texture data is consumed as a whole line. A lookup hit already
    // has the registered payload. On a miss hold the demanded beat for
    // one cycle and drain the remaining beats under the original owner.
    logic sent_early, demand_valid;
    wire fast_hit = early_owner && state == READ_ADDR && video_hit;
    wire grab = early_owner && reply_store && head && cache_fill;
    // A held texture demand can join a returning sibling beat
    // directly. The last beat uses the normal cached lookup after drain.
    wire join_beat = sent_early && !demand_valid && !probe_hit && !axi_rlast &&
        valid && texture_select && !write && !framebuffer_write &&
        address[28:23]==6'h08 && !conflicts(address[22:8]) &&
        ((reply_store && cache_fill && address[22:5]=={captured_address[22:8],first_index+beat}) ||
         (side_write && address[22:5]=={hint_tag[22:8],side_beat}));
    always_ff @(posedge clk) begin
        demand_valid <= !reset && (grab || join_beat);
        if (reset || state == IDLE) sent_early <= 0;
        else if (grab) sent_early <= 1;
    end
    // Once the owner has consumed its critical line, probe the next
    // held read on idle RAM clocks. Only the original AXI owner drains.
    logic probing;
    wire probe_hit = probing && video_q[265] &&
        video_q[264:256] == vram_word[22:14] && memory_ready && !fault;
    wire probe = !promote && sent_early && !demand_valid && !probe_hit &&
        (state == READ_REPLY || state == SIDE_DRAIN) &&
        !axi_rvalid && !try_hint && !fault && memory_ready && cache_ready &&
        valid && !write && !framebuffer_write && address[1:0] == 0 &&
        ((texture_select && address[28:23] == 6'h08) ||
         (bin_select && address[28:23] == 6'h0a)) && !conflicts(vram_word[22:8]);
    always_ff @(posedge clk) probing <= !reset && probe;
    assign ready = !reset && (fast_hit || demand_valid || probe_hit ||
                             (state == DONE && vram_owner && !sent_early));
    logic stream_line, stream_taken, single_rvalid;
    logic [2:0] stream_lane;
    wire stream_reply = !reset && state == DONE && stream_taken;
    assign sys_ready = read_ack || local_word || (!reset && line_done) ||
                       (!reset && state == DONE && system_owner && !stream_taken && !gather_failed);
    assign wave_bus_ready = !reset && state == DONE && wave_owner;
    assign wave_ready = wave_fast_ready || wave_bus_ready;
    wire detach = state == DONE && stream_line && !stream_taken && ram_line_valid &&
                  ram_line_tag == captured_address[23:5] && memory_ready && !fault && system_owner;
    always_ff @(posedge clk) begin
        if (reset) begin
            draining_line <= 0;
            drain_lane <= 0;
        end else if (draining_line) begin
            drain_lane <= drain_lane + 3'd1;
            if (&drain_lane) draining_line <= 0;
        end else if (detach) begin
            drain_lane <= 0;
            draining_line <= 1;
        end
    end
    wire detached_valid = !reset && draining_line;
    // A WRAM hit can issue only when both independent drains are idle.
    assign sys_pair = fill_word && !fill_error && !fill_narrow && !fill_scalar;
    assign sys_first = ram_line[{fill_lane[2:1],1'b0}];
    wire [2:0] ram_lane = fill_word ? (fill_scalar ? scalar_lane : fill_lane) : detached_valid ? drain_lane :
                          stream_reply ? stream_lane : sys_address[4:2];
    wire [31:0] ram_word = ram_line[ram_lane];
    assign sys_rdata = fill_word && fill_error ? '1 :
                       (fill_word || detached_valid) ? ram_word : rdata;
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff(reset)
        $onehot0({fill_word, detached_valid, stream_reply, port_grant && grant_system}));
`endif
    assign sys_rvalid = fill_word || single_rvalid || stream_reply || detached_valid;
    assign sys_r_last = fill_word ? (fill_scalar || fill_error || &fill_lane) : detached_valid ? (&drain_lane) : !stream_reply || stream_lane == 3'd7;
    always_ff @(posedge clk) begin
        single_rvalid <= !read_ack && !reset && sys_ready && sys_mask == 0 && !stream_line;
        if (reset || state == IDLE) begin
            stream_line <= !take_fill && !reset && port_grant && !loader_valid && grant_system &&
                           sys_ram && sys_read_line && sys_mask == 0 && sys_address[4:0] == 0;
            stream_taken <= 0;
            stream_lane <= 0;
        end else if (state == READ_REPLY && stream_line && axi_rvalid && !reply_good) begin
            // Preserve the scalar error behavior: return the ordinary
            // terminal word (all ones for a failed response) and let the
            // cache request subsequent words separately.
            stream_line <= 0;
        end else if (detach) begin
            stream_line <= 0;
        end else if (state == DONE && stream_line) begin
            stream_taken <= 1;
            if (stream_taken) stream_lane <= stream_lane + 3'd1;
        end
    end

    // System readers (CPU and DMA) share the same physical main RAM. Keep
    // the full beat across unrelated texture, scanout and loader traffic.
    logic ram_line_valid;
    logic [23:5] ram_line_tag;
    logic [7:0][31:0] ram_line;
    wire ram_line_hit = ram_line_valid && ram_line_tag == sys_address[23:5];
    // A speculative beat stays outside the architectural caches. Index
    // and invalidate by physical WRAM line, including mirrored aliases.
`ifdef FES_DC_WRAM_AHEAD
    localparam bit LOOK_AHEAD = 1;
`else
    localparam bit LOOK_AHEAD = 0;
`endif
    logic [269:0] ahead_q;
`ifndef FES_DC_WRAM_AHEAD
    wire unused_probe_data = ^ahead_q[255:0];
`endif
    // A WRAM miss in the first five lines also refreshes the
    // preceding lanes. Keep every AR in the same 256-byte block.
    // The transfer always ends at lane seven in lookahead mode.
    wire [2:0] tail_count = LOOK_AHEAD ? ~ordinal : 3'd0;
    logic past_end;
    function automatic logic [10:0] ahead_index(input logic [23:5] unused_line);
        return unused_line[15:5] ^ unused_line[21:11];
    endfunction
    // Only the last two aligned lines of a resident block may offer
    // its next sibling. Stay inside the page and avoid a long increment.
    wire [23:5] next_block = {fill_tag[23:12],fill_tag[11:8]+4'd1,3'd0};
    wire [23:5] next_fill = line_active ? {next_high,prefix_tag[9:5]} :
                             follow_pending && !sys_valid ? next_block : sys_address[23:5];
    wire [10:0] local_slot = ahead_index(next_fill);
    wire [2:0] origin = LOOK_AHEAD && next_fill[7:5] <= 3'd4 ? 3'd0 : next_fill[7:5];
    wire refill_head = ordinal == fill_tag[7:5] && !past_end;
    wire terminal = !LOOK_AHEAD || (&ordinal);
    wire good_fill = !past_end && (axi_rlast == terminal) && axi_rresp == 0;
    wire [10:0] target = ahead_index({fill_tag[23:8],ordinal});
    // The ahead store is also the demand line buffer. Read the head on
    // the cycle after its write. A tail can never write the same index.
    // For a one-beat miss the RAM read needs its own cycle before ACK.
    wire fill_install = fill_beat && good_fill && refill_head && !fill_error;
    wire new_head = LOOK_AHEAD && fill_install && !preview;
    assign single_head = new_head && axi_rlast;
    logic read_head;
    always_ff @(posedge clk) read_head <= !reset && new_head;
    wire [10:0] probe_index = read_head ? ahead_index(fill_tag) : local_slot;
    wire publish = fill_beat && good_fill && !fault && memory_ready && !fill_error;
    wire physical_store = line_take || (port_grant && selected_write && word_address[24] &&
                          (loader_valid || grant_system));
    wire [23:5] physical_tag = loader_valid ? loader_word[23:5] : sys_address[23:5];
    // A fill blocks stores. Otherwise only a loader write can invalidate
    // a line at an address other than the system request's own address.
    // A successful write response leaves the line on the original
    // payload flops until the system acknowledgement. Never displace
    // an active read or let an unacknowledged victim populate the RAM.
    // A speculative probe has already captured its tag by ISSUE.
    // Between response beats its write port is free for a retiring line.
    wire reinstall = LOOK_AHEAD && line_done && victim_transfer &&
                     (!filling || (preview && fill != PROBE && !fill_beat)) && memory_ready && !fault;
    wire [10:0] evicted = ahead_index(prefix_tag);
    wire [10:0] slot = reinstall ? evicted : filling ? target :
                      loader_valid ? ahead_index(loader_word[23:5]) : local_slot;
    // Each 256-bit line and 13-bit tag leave one bit in the same RAM.
    // Clear that bit once per idle slot. Until every entry is known,
    // service misses normally and suppress hits, including stalled probes.
    logic [10:0] clean_index;
    logic clean_ready, probe_clean;
    wire ahead_read = take_fill || read_head;
    wire invalidate = local_word || physical_store;
    wire install = publish || reinstall;
    wire use_slot = install || new_head || invalidate;
    wire clean = !clean_ready && !reset && memory_ready && !fault && !use_slot && !ahead_read;
    wire [10:0] ahead_wr_index = use_slot ? slot : clean_index;
    wire ahead_live = probe_clean && ahead_q[269];
    assign ahead_hit = fill == PROBE && ahead_live &&
                     ahead_q[268:256] == fill_tag[23:11] && memory_ready && !fault;
    always_ff @(posedge clk) begin
        if (reset || !memory_ready || fault) begin
            clean_ready <= 0;
            clean_index <= 0;
            probe_clean <= 0;
        end else begin
            if (clean) begin
                clean_index <= clean_index + 1'b1;
                if (&clean_index) clean_ready <= 1;
            end
            if (take_fill) probe_clean <= clean_ready;
        end
    end
    // Keep AXI returns and verified writebacks on separate RAM inputs.
    // The response that permits reinstall never shares a slot with a
    // probe or a head read, so it can borrow their port for one edge.
    wire fill_write = (clean || use_slot) && !reinstall;
    wire [10:0] probe_or_victim = reinstall ? evicted : probe_index;
    // If calibration falls, an accepted head still delivers its data
    // but remains invalid, just like a cold scrub or a store.
    fes_dreamcast_ahead_ram ahead (
        .clk, .fill_write, .fill_address(ahead_wr_index),
        .fill_data({publish,fill_tag[23:11],axi_rdata}),
        .reinstall, .probe_or_victim,
        .victim_data({1'b1,prefix_tag[23:11],scalar_payload,prefix_data}),
        .ahead_read, .ahead_q
    );
`ifdef VERILATOR
    wire [10:0] store_slot = ahead_index(line_take ? sys_address[23:5] : word_address[23:5]);
    logic [2047:0] check_live;
    always_ff @(posedge clk) begin
        if (reset || !memory_ready || fault) check_live <= '0;
        else begin
            if (fill == PROBE && probe_clean) assert (ahead_live == check_live[ahead_index(fill_tag)]);
            if (local_word) check_live[local_slot] <= 0;
            else if (physical_store) check_live[store_slot] <= 0;
            else if (publish) check_live[target] <= 1;
            else if (reinstall) check_live[evicted] <= 1;
            else if (clean) check_live[clean_index] <= 0;
        end
        if (!reset) begin
            assert ($onehot0({reinstall,publish || new_head,physical_store,local_word,clean}));
            assert (!(fill == PROBE && use_slot));
            if (take_fill) assert (!use_slot && !clean);
            if (ahead_read && (clean || use_slot)) assert (probe_index != ahead_wr_index);
            if (physical_store) assert (ahead_wr_index == store_slot);
            if (local_word) assert (ahead_wr_index == local_slot);
            if (publish || new_head) assert (ahead_wr_index == target);
            assert (!(fill_write && ahead_read && ahead_wr_index == probe_or_victim));
            if (reinstall) begin
                assert (!ahead_read && !fill_write && probe_or_victim == ahead_wr_index);
                assert (ahead_wr_index == evicted && !take_fill && !physical_store && !local_word &&
                        !publish && !line_active && !loader_started && !gather_pending);
                assert (prefix_payload && axi_wdata=={scalar_payload,prefix_data} && (&axi_wstrb));
            end
        end
    end
`endif
    // A local WRAM probe cannot conflict with an in-progress VRAM write.
    // Keep a miss parked until the final B, including split rows.
    wire video_writing = vram_owner &&
        (state == WRITE_BEAT || state == WRITE_REPLY || state == ROW_START);
    wire side_tail = side == WAIT_HINT &&
        (state == READ_WORD || state == DONE || state == SIDE_DRAIN);
    // Only the tag lookup and local delivery may run with both slots full.
    // Wait for a held address to handshake before reusing its channel.
    wire slot_busy = video_writing || state == READ_ADDR || (side != EMPTY && !side_tail);
    // Broadcast only into the ahead RAM. No system requester has
    // acquired this data. B must still arrive before any write ACK.
    // Use the ordinary probe, retry, and publication path exactly once.
    // Trigger only on a demand hit. Drop the hint if any client is waiting.
    always_ff @(posedge clk) begin
        if (fill == PROBE)
            follow <= ahead_hit && !preview && !fill_scalar &&
                      (&fill_tag[7:6]) && !(&fill_tag[11:8]);
        follow_pending <= LOOK_AHEAD && !reset && fill == DELIVER && (&fill_lane) && follow;
    end
    // A VRAM read with an accepted address can drain while the next
    // WRAM block is probed. Keep both return streams in AXI order and
    // exclude any competing AR, wave, posted write or loader command.
    wire read_overlap = vram_owner && (state == READ_REPLY || state == READ_WORD ||
                                      state == DONE || state == SIDE_DRAIN);
    assign start_follow = LOOK_AHEAD && follow_pending && !sys_valid &&
        !line_fence && !gather_pending && !gather_failed && !draining_line &&
        ((state == IDLE && !valid) || read_overlap) && !wave_request && !bin_done && !bin_failed &&
        !reset && !loader_valid && !fault && memory_ready && !bin_pending &&
        !slot_busy && !filling;
    // A pending B can only belong to an older framebuffer row.
    // Its VRAM bytes are disjoint from WRAM. B ownership stays in order.
    assign start_preview = start_follow || (LOOK_AHEAD && preview_pending && line_active &&
        !reset && !loader_valid && !fault && memory_ready &&
        !slot_busy && !filling);
    // A follow requires an idle system input. A victim preview requires
    // an active line transfer. Neither can coincide with system_request.
    // Qualify a demand directly, without passing the speculative path
    // through the processor's read acknowledgement.
    wire demand_turn = bin_pending || ((!wave_request || last_wave) && (!valid || !last_system));
    assign take_demand = system_request && (LOOK_AHEAD || !slot_busy) &&
        !reset && !fault && memory_ready && !loader_valid && !gather_pending &&
        sys_ram && !sys_flash && sys_mask == 0 && sys_address[1:0] == 0 &&
        (sys_read_line ? (sys_address[4:2] == 0 && !ram_line_hit) : LOOK_AHEAD) &&
        (video_writing || (state == IDLE && demand_turn) || (vram_owner &&
          (state == READ_ADDR || state == READ_REPLY || state == READ_WORD || state == DONE || state == SIDE_DRAIN)));
    assign take_fill = start_preview || take_demand;
`ifdef VERILATOR
    always_ff @(posedge clk) if (!reset) begin
        assert (!(take_demand && start_preview));
        if (take_demand && state == IDLE && !video_writing)
            assert (bin_pending || grant_system);
        assert (claim_pair == (LOOK_AHEAD && take_fill && !start_preview && sys_read_line && !sys_narrow));
    end
`endif
    always_ff @(posedge clk) begin
        if (reset) begin
            fill <= FREE;
            ordinal <= 0;
            past_end <= 0;
            older_pvr <= 0;
            fill_error <= 0;
            fill_lane <= 0;
        end else begin
            // CHECK_TAG cancels on RVALID. Once a hint AR is presented,
            // only its own RLAST can retire the older VRAM stream.
            if (side_end || (!side_active && state == READ_REPLY && main_rvalid && axi_rlast))
                older_pvr <= 0;
            case (fill)
                FREE: if (take_fill) begin
                    fill_tag <= next_fill;
                    fill_lane <= 3'd1;
                    fill_error <= 0;
                    older_pvr <= (side_active && !side_end) || main_ar ||
                                 (state == READ_REPLY && !(axi_rvalid && axi_rlast));
                    ordinal <= origin;
                    past_end <= 0;
                    fill <= LOOK_AHEAD ? PROBE : ISSUE;
                end
                PROBE: if (ahead_hit) begin
                           fill_lane <= {1'b0,paired_read,!fill_narrow};
                           fill <= preview ? FREE : DELIVER;
                       end
                       else if (!slot_busy) fill <= ISSUE;
                ISSUE: if (axi_arready) fill <= WAIT_R;
                WAIT_R: if (fill_beat) begin
                    if (!good_fill) fill_error <= 1;
                    if (terminal) past_end <= 1;
                    else ordinal <= ordinal + 1'b1;
                    if (axi_rlast) begin
                        fill_lane <= {2'b0,!fill_narrow};
                        fill <= preview ? FREE : single_head ? RELOAD : DELIVER;
                    end
                end
                RELOAD: fill <= DELIVER;
                DELIVER: if (fill_scalar || fill_error || &fill_lane) fill <= FREE;
                         else fill_lane <= fill_lane + (fill_narrow ? 3'd1 : 3'd2);
                default: fill <= FREE;
            endcase
        end
    end
    // Only read responses install data and tag. Keep the write-address
    // comparisons on the valid bit, off the wide register enables.
    wire ram_reply = state == READ_REPLY && main_rvalid && axi_rlast && axi_rresp == 0 &&
                     !fault && captured_address[24] && system_owner;
`ifdef VERILATOR
    // The system bus holds its read until DONE. A gathered write cannot
    // be offered in place of that read while its response is returning.
    assert property (@(posedge clk) disable iff (reset)
        ram_reply |-> !local_word && !physical_store);
`endif
    if (LOOK_AHEAD) begin : demand_output
        assign ram_line = ahead_q[255:0];
    end else begin : demand_latch
        always_ff @(posedge clk)
            if (!reset && (fill_install || ram_reply))
                ram_line <= axi_rdata;
    end
    always_ff @(posedge clk) begin
        if (!reset && ((!preview && (ahead_hit || fill_install)) || (!LOOK_AHEAD && ram_reply)))
            ram_line_tag <= LOOK_AHEAD || fill_install ? fill_tag : captured_address[23:5];
        // Every probe, including a preview, replaces the RAM output.
        if (reset || (LOOK_AHEAD && take_fill))
            ram_line_valid <= 0;
        else if (ahead_hit && !preview)
            ram_line_valid <= 1;
        else if (fill_beat && !good_fill)
            ram_line_valid <= 0;
        else if (fill_install && !preview)
            ram_line_valid <= !fault && memory_ready;
        else if (local_word && sys_address[23:5] == ram_line_tag)
            ram_line_valid <= 0;
        else if (physical_store && physical_tag == ram_line_tag)
            ram_line_valid <= 0;
        else if (!LOOK_AHEAD && ram_reply)
            ram_line_valid <= 1;
    end

    // One 32-byte beat per slot. The tag and the upper index bits
    // determine the fold, so no two physical lines can share both.
    localparam int LINE_BITS = 11;
    function automatic logic [10:0] line_slot(input logic [22:5] addr);
        return addr[15:5] ^ {addr[17:16],addr[22:14]};
    endfunction
    logic [265:256] video_q;
    logic [LINE_BITS-1:0] scrub_index;
    logic cache_ready, lookup_issued, reply_fetch, reply_cached, reply_error, return_line;
    logic [2:0] return_lane;
    logic [31:0] direct_rdata;
    // A VRAM read is already in IDLE and cannot grant a system write.
    // Only the independent row reservation can take its slot. Check it
    // alongside the arbiter so the cache need not wait for line_take.
    wire read_turn = bin_pending || ((!wave_request || last_wave) &&
                                    (!system_request || last_system));
    wire line_lookup = state == IDLE && memory_ready && cache_ready &&
                       valid && !write && !framebuffer_write && !loader_valid &&
                       !bin_done && !bin_failed && (!bin_pending || bin_access) &&
                       (!filling || (fill != ISSUE && fill != PROBE)) &&
                       !drain_prefix && !row_competes && read_turn;
    // Fetch consecutive physical VRAM lines within one 256-byte block.
    // One line is demanded. The remaining lines populate the
    // existing tag RAM while the independent WRAM stream keeps its owner.
`ifdef FES_DC_PVR_BURST
    localparam logic [2:0] REGION_EXTRA = 3'd7, TEXTURE_EXTRA = 3'd7;
`else
    localparam logic [2:0] REGION_EXTRA = 0, TEXTURE_EXTRA = 0;
`endif
    logic [2:0] extra;
    logic overrun, head_bad, head_cached;
    wire [2:0] room = ~vram_word[7:5];
    wire start_burst = !reset && line_lookup && !fault;
    assign axi_arlen = hint_ar ? 8'd7 : fill == ISSUE ? {5'b0,tail_count} : main_ar ? {5'b0,extra} : 8'b0;
    wire reply_store = state == READ_REPLY && main_rvalid;
    wire reply_good = axi_rlast && axi_rresp == 0;
    // Only the demanded beat determines the returned data. A truncated
    // burst before that beat must select the all-ones error response.
    wire head = beat == demand_offset && !overrun;
    wire last_expected = beat == extra;
    wire valid_beat = !overrun && axi_rlast == last_expected && axi_rresp == 0;
    wire cache_fill = vram_owner && cache_ready && memory_ready && !fault && valid_beat;
    always_ff @(posedge clk) begin
        if (reset || state == IDLE) begin
            demand_offset <= start_burst && !address[24] ? vram_word[7:5] & TEXTURE_EXTRA : 0;
            extra <= !start_burst ? 0 : !address[24] ? TEXTURE_EXTRA :
                     (room & REGION_EXTRA);
            beat <= 0;
            overrun <= 0;
            head_bad <= 1;
            head_cached <= 0;
        end else if (reply_store) begin
            if (head) begin
                head_bad <= !valid_beat;
                head_cached <= cache_fill;
            end
            if (!last_expected) beat <= beat + 1'b1;
            else overrun <= 1;
        end
    end
    wire word_invalidate = port_grant && selected_write &&
                           word_address[24:23] == 0 &&
                           (loader_valid || (!grant_wave && !grant_system && valid && !framebuffer_write));
    wire row_invalidate = state == WRITE_BEAT && (burst || isp_active) && w_pending && axi_wready;
    // Ordinary writes (including loader aliases) are observed before AXI
    // launch; framebuffer rows report each accepted physical beat.
    always_ff @(posedge clk) begin
        region_snoop <= !reset && (word_invalidate || row_invalidate);
        if (word_invalidate)
            region_snoop_line <= word_address[22:5];
        else if (row_invalidate)
            region_snoop_line <= {row_group[21:6], send_beat};
    end
    wire scrub_write = !reset && memory_ready && !cache_ready && !reply_store && !reply_fetch;
    wire line_store = side_write || (reply_store && valid_beat && (head || cache_fill)) || scrub_write || (cache_ready && (word_invalidate || row_invalidate));

    // Clear tags one entry per available memory cycle. Reads continue via the
    // uncached beat. Incoming stores and rows may complete while all hits are disabled.
    always_ff @(posedge clk) begin
        if (reset || !memory_ready) begin
            cache_ready <= 0;
            scrub_index <= 0;
        end else if (scrub_write) begin
            scrub_index <= scrub_index + 1'b1;
            if (&scrub_index) cache_ready <= 1;
        end
    end

    // A non-loader VRAM store already addresses vram_word. A row beat
    // and a granted word cannot coincide. Loader priority suppresses both
    // prefix matching and follow offers, even before reset qualifies idle.
    wire loader_line_write = port_empty && memory_ready && loader_valid && loader_write &&
                             loader_word[24:23] == 0;
    wire [22:5] ordinary_line =
        side_write ? {hint_tag[22:8],side_beat} :
        reply_store ? {captured_address[22:8],first_index+beat} :
        reply_fetch ? captured_address[22:5] :
        loader_line_write ? loader_word[22:5] :
        row_invalidate ? {row_group[21:6],send_beat} : vram_word[22:5];
    wire use_hint = try_hint && !side_write;
    wire [22:5] physical_line = use_hint ? candidate : ordinary_line;
    wire [10:0] set_index = scrub_write ? scrub_index : line_slot(physical_line);
    wire [8:0] phys_tag = physical_line[22:14];
    wire allocate = side_write || (reply_store && cache_fill);
    wire snoop = cache_ready && (word_invalidate || row_invalidate);
    wire lookup = line_lookup || try_hint || probe || (reply_fetch && reply_cached);
    (* ramstyle = "M20K, no_rw_check" *) logic [7:0] directory_ram [0:2047];
    logic [7:0] ram_set, bypass_set;
    logic [10:0] set_d;
    logic [8:0] phys_tag_d;
    logic scrub_write_d, snoop_d, allocate_d, lookup_d, forward_set;
    logic [255:0] fill_data_d;
    // Capture uncached critical data in the same register as a fill.
    // Forward it immediately, then retain it behind the input stage.
    // This leaves a single data source for all 256 saved bits.
    wire save_head = reply_store && valid_beat && head && !cache_fill;
    logic save_head_d;
    wire [7:0] current_set = forward_set ? bypass_set : ram_set;
    wire tag_match = current_set == {1'b1,phys_tag_d[8:2]};
    // A write invalidates only its physical line. A different tag in
    // this slot remains valid. Forward every update, including clears,
    // so a same-slot snoop compares the most recently installed tag.
    wire update = scrub_write_d || (snoop_d && tag_match) || allocate_d;
    wire [7:0] next_set = {allocate_d,phys_tag_d[8:2]};

    // WRAM arbitration can withdraw a hint late. Compare both possible
    // addresses before selection. Scrubbing overrides only the RAM index.
    wire hint_slot_match = line_slot(candidate) == set_d;
    wire same_slot = scrub_write ? scrub_index == set_d :
                     use_hint ? hint_slot_match : line_slot(ordinary_line) == set_d;
    wire same_tag = use_hint ? candidate[22:14] == phys_tag_d :
                               ordinary_line[22:14] == phys_tag_d;
    always_ff @(posedge clk) begin
        ram_set <= directory_ram[set_index];
        if (update) directory_ram[set_d] <= next_set;
        forward_set <= update && same_slot;
        bypass_set <= next_set;
        set_d <= set_index;
        phys_tag_d <= phys_tag;
        scrub_write_d <= !reset && scrub_write;
        snoop_d <= !reset && snoop;
        allocate_d <= !reset && allocate;
        lookup_d <= !reset && lookup;
        save_head_d <= save_head;
        if (allocate || save_head) fill_data_d <= axi_rdata;
    end

    // Keep the lookup result stable until the requester releases it.
    wire fetch = (lookup || reply_fetch) && !allocate && !(reply_store && valid_beat && head);
    // A fetched lookup cannot select a side write, tag scrub or
    // invalidation. Compare each remaining address directly, in the
    // same priority order as physical_line, for the wide data enable.
    wire saved_slot_match = try_hint ? hint_slot_match :
                 reply_store ? (line_slot({captured_address[22:8],first_index+beat})==set_d) :
                 reply_fetch ? (line_slot(captured_address[22:5])==set_d) :
                 (line_slot(vram_word[22:5])==set_d);
    (* ramstyle = "M20K, no_rw_check" *) logic [255:0] lines [0:2047];
    logic [255:0] selected_bank;
    logic [255:0] saved_beat;
    logic fresh, bypass_line, uncached, bad_reply;
    logic [9:0] saved_tag_hit;
    always_ff @(posedge clk) begin
        if (allocate_d) lines[set_d] <= fill_data_d;
        if (fetch) selected_bank <= lines[set_index];
    end
    wire [9:0] tag_hit = {lookup_d && tag_match,phys_tag_d};
    always_ff @(posedge clk) begin
        fresh <= fetch;
        if (fresh) begin
            saved_tag_hit <= tag_hit;
        end
        if (fetch) begin
            uncached <= reply_fetch && !reply_cached;
            bad_reply <= reply_fetch && !reply_cached && reply_error;
            bypass_line <= allocate_d && same_slot && same_tag;
        end
        if (save_head_d || (fetch && allocate_d && saved_slot_match && lookup))
            saved_beat <= fill_data_d;
    end
    assign video_q[265:256] = fresh ? tag_hit : saved_tag_hit;
    logic extra_scene, extra_texture;
    always_ff @(posedge clk) begin
        extra_scene <= !reset && ((reply_store && cache_fill && scene_owner && !head) ||
                                  (side_write && scene_hint));
        extra_texture <= !reset && ((reply_store && cache_fill && texture_owner && !head) ||
                                    (side_write && !scene_hint));
        if (allocate) region_line_tag <= {captured_address[2],physical_line};
    end
    assign region_offer = extra_scene && sent_early && !probe_hit && !demand_valid;
    assign texture_offer = extra_texture && !probe_hit && !demand_valid && (state != READ_WORD) &&
                           !(state == DONE && vram_owner && !sent_early);
    wire return_data = demand_valid || region_offer || texture_offer;
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff(reset) texture_offer |->
        !ready && !programming && allocate_d && !region_snoop && !region_offer);
`endif
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff(reset) region_offer |->
        !ready && !programming && allocate_d && (state inside {READ_REPLY,IDLE,SIDE_DRAIN}) &&
        scene_owner && !region_snoop);
`endif
    wire use_error = !return_data && bad_reply;
    wire use_saved = !return_data && !bad_reply && (uncached || bypass_line);
    wire use_ram = !return_data && !bad_reply && !uncached && !bypass_line;
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff(reset)
        allocate_d |-> !snoop_d && !scrub_write_d);
    assert property (@(posedge clk) disable iff(reset)
        allocate |-> !snoop && !lookup && !scrub_write);
    assert property (@(posedge clk) disable iff(reset)
        reply_fetch && reply_cached && cache_ready |=> tag_match);
`endif
    wire [1:0] reply_source = return_data ? 2'b00 : bad_reply ? 2'b01 :
                              (uncached || bypass_line) ? {!save_head_d,1'b0} : 2'b11;
    assign read_line = reply_source[1] ?
                       (reply_source[0] ? selected_bank : saved_beat) :
                       (reply_source[0] ? '1 : fill_data_d);
`ifdef VERILATOR
    always @(posedge clk) if (!reset) begin
        assert($onehot({use_error,use_saved,return_data,use_ram}));
        assert(read_line == (return_data ? fill_data_d : bad_reply ? '1 :
                (uncached || bypass_line) ? (save_head_d ? fill_data_d : saved_beat) : selected_bank));
        assert (!(save_head_d && (allocate_d || return_data)));
        assert (!(save_head && allocate));
    end
`endif
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff(reset) demand_valid |-> allocate_d);
`endif
    // The existing LPDDR4 reply row and authoritative RAM line stay held
    // while DONE streams. No other owner can change either cached payload.
    wire scene_reply = scene_owner && (fast_hit || demand_valid);
    wire [2:0] reply_lane = probe_hit ? vram_word[4:2] : scene_reply ? captured_address[4:2] :
                            stream_reply ? stream_lane : return_lane;
    // Flash programming consumes the read-modify-write word in READ_WORD,
    // before DONE presents an ordinary scalar return.
    wire program_word = state == READ_WORD && programming;
    wire [2:0] line_lane = program_word ? captured_address[4:2] : reply_lane;
    wire [31:0] line_word = read_line[{line_lane, 5'b0}+:32];
    assign rdata = (probe_hit || scene_reply || return_line) ? line_word :
                   stream_reply ? ram_word : direct_rdata;
    assign video_hit = vram_owner && lookup_issued && cache_ready && memory_ready &&
                       video_q[265] && video_q[264:256] == captured_address[22:14];

    always_ff @(posedge clk) begin
        if (reset) begin
            lookup_issued <= 0;
            reply_fetch <= 0;
        end else begin
            // The tag qualifies only the first READ_ADDR cycle. Once a miss
            // has driven ARVALID, a completed rescrub must not revive its hit.
            lookup_issued <= line_lookup;
            if (reply_store && axi_rlast && !sent_early && !grab) begin
                reply_fetch <= 1;
                reply_cached <= head ? cache_fill : head_cached;
                reply_error <= head ? !valid_beat : head_bad;
            end else if (reply_fetch)
                reply_fetch <= 0;
        end
    end

    // Keep hot ARM code and its command/data lines resident together. A read
    // hit retires on a separate path without taking a shared AXI owner slot.
    // The AICA port holds its address until ready, and writes stay ordered
    // through the shared arbiter rather than updating the cache speculatively.
    (* ramstyle = "M20K" *) logic [267:0] wave_lines [0:15];
    logic [267:0] wave_line_q;
    logic [15:0] wave_valid_lines;
    logic wave_looked_up, wave_line_valid_q;
    wire [3:0] wave_index = wave_word[8:5];
    wire [3:0] fill_index = captured_address[8:5];
    wire loader_writes_wave = loader_started && loader_write && loader_word[24:21] == 4'b0110;
    wire wave_lookup = wave_valid && !wave_write && !wave_looked_up && !loader_valid;
    wire wave_refill = state == READ_REPLY && main_rvalid && axi_rlast && axi_rresp == 0 &&
                       !fault && wave_owner;
    assign wave_cache_hit = wave_line_valid_q && wave_line_q[267:256] == wave_word[20:9];
    assign wave_request = wave_valid && (wave_write || (wave_looked_up && !wave_cache_hit));
    assign wave_fast_ready = !reset && memory_ready && wave_valid && !wave_write && wave_looked_up &&
                             wave_cache_hit && !loader_valid;
    assign wave_rdata = wave_fast_ready ? wave_line_q[{1'b0, wave_word[4:2], 5'b0}+:32] : rdata;

    always_ff @(posedge clk) begin
        if (wave_lookup) begin
            wave_line_q <= wave_lines[wave_index];
            wave_line_valid_q <= wave_valid_lines[wave_index];
        end
        if (wave_refill)
            wave_lines[fill_index] <= {captured_address[20:9], axi_rdata};
    end
    always_ff @(posedge clk) begin
        if (reset) begin
            wave_valid_lines <= 0;
            wave_looked_up <= 0;
        end else begin
            if (!wave_valid || wave_ready || loader_writes_wave)
                wave_looked_up <= 0;
            else if (wave_lookup)
                wave_looked_up <= 1;
            if (loader_writes_wave)
                wave_valid_lines[loader_word[8:5]] <= 0;
            else if (port_grant && !loader_valid && grant_wave && wave_write)
                wave_valid_lines[wave_index] <= 0;
            else if (wave_refill)
                wave_valid_lines[fill_index] <= 1;
        end
    end

    // Carry only the selected payload to the held AXI write registers.
    // The mask and data share a single source selector per transfer type.
    wire vram_aligned = !address[23] && (address[28:24] inside {5'h04, 5'h05}) &&
                        address[1:0] == 0;
    wire sys_aligned = sys_address[1:0] == 0;
    wire sys_store = |sys_mask;
    wire bad_address = !loader_valid && !grant_wave &&
                       (grant_system ? !sys_aligned || (sys_store && !sys_ram) : !vram_aligned);
    wire main_request = (valid || system_request || wave_request || loader_valid) && memory_ready;
    wire flash_target = !loader_valid && grant_system && sys_flash;
    // Decode each writer before arbitration. A grant already implies
    // a request, and the port grant includes the memory-ready check.
    wire start_owner = port_grant && !take_fill;
    wire store_vram = valid && write && !framebuffer_write && vram_aligned;
    wire store_ram = sys_store && !sys_flash && sys_ram && sys_aligned;
    wire start_store = start_owner && (loader_valid ? loader_write :
                       grant_wave ? wave_write : grant_system ? store_ram : store_vram);
    wire start_flash = start_owner && flash_target && sys_store;
    wire start_erase = start_flash && !flash_program && flash_erase;
    wire start_prefix = state == IDLE && !take_fill && allow_main && !(draining_line && loader_valid) &&
                        memory_ready && drain_prefix;
    wire program_store = state == READ_WORD && programming && !fault && !reply_fetch;
    wire send_next = state == WRITE_BEAT && axi_wready && w_pending && !axi_wlast;
    // The packed start is always a VRAM write. Neither the system
    // data selector nor flash and serial-prefix checks qualify it.
    wire begin_pack = start_owner && pack_grant && !framebuffer_write && vram_aligned;
    always_ff @(posedge clk) begin
        if (!reset && (begin_pack || state == ROW_START || send_next))
            send_beat <= state == ROW_START ? first_beat :
                         state == WRITE_BEAT ? next_pack : pack_first;
    end
    wire load_row = state == ROW_START || (send_next && !isp_active);
    wire load_video = (start_store && !gather_word) || state == ROW_START || send_next;
    // A line takes the payload independently of the main port. The
    // main-port comparisons can run before that selection is known.
    wire scalar_ram = sys_flash ? (sys_store && !flash_program && flash_erase) : store_ram;
    wire scalar_write = loader_valid ? loader_write :
                        grant_wave ? wave_write : grant_system ? scalar_ram : store_vram;
    wire load_scalar = line_take || program_store ||
                       (port_free && !take_fill && (drain_prefix || scalar_write));
    wire load_mask = line_take || start_prefix || start_store || start_erase ||
                     (start_flash && flash_program) || state == ROW_START || send_next;
    wire [1:0] row_index_out = state == ROW_START ? first_beat : next_pack;
    wire [31:0] scalar_mask = {28'b0, selected_mask} << {word_address[4:2], 2'b0};
    // The existing enables already require acceptance. Resolve the D
    // inputs directly from the requested transfer, keeping the full
    // grant and error checks off the late data selectors.
    wire use_prefix = state == IDLE && drain_prefix;
    wire use_erase = flash_target && flash_erase;
    wire full_mask = !send_next && (use_erase || (gather_word && !sys_flash));
    always_ff @(posedge clk) begin
        if (!reset && load_video)
            video_payload <= load_row ? framebuffer_row_beat : pack_payload;
        if (!reset && load_scalar)
            scalar_payload <= program_store ? program_data & line_word :
                              use_prefix ? '0 : use_erase ? '1 : selected_data;
        if (!reset && load_mask)
            axi_wstrb <= load_row ? beat_mask(row_index_out) :
                         use_prefix ? {4'b0, prefix_mask} :
                         line_take ? (sys_bundle ? '1 : 32'hf << {sys_address[4:2], 2'b0}) :
                         full_mask ? '1 :
                         (send_next || pack_grant) ? isp_mask(pack_index) : scalar_mask;
    end

    always_ff @(posedge clk) begin
        if (reset) begin
            bin_launch <= 0;
            state <= IDLE;
            system_owner <= 0;
            vram_owner <= 0;
            loader_owner <= 0;
            wave_owner <= 0;
            last_system <= 0;
            last_wave <= 0;
            fault <= 0;
            programming <= 0;
            erasing <= 0;
            isp_active <= 0;
            prefix_payload <= 0;
            burst <= 0;
            split_row <= 0;
            return_line <= 0;
        end else begin
            if ((bin_response || line_b) && axi_bresp != 0) fault <= 1;
            // A prefix drain or line grant can bypass main_request.
            // Never reuse a previous NOR command on that new transfer.
            if (state == IDLE) begin
                programming <= 0;
                erasing <= 0;
                bin_launch <= port_grant && !grant_system && !grant_wave && !loader_valid &&
                              valid && bin_select && write && !framebuffer_write &&
                              address[28:23] == 6'h0a && address[1:0] == 0;
            end
            if ((fill_beat && !good_fill) || (side_response && !side_ok)) fault <= 1;
            // The serial prefix and full-line paths share their address,
            // payload, and AW/W state. No second writer can update them.
            if (line_active) begin
                if (axi_awready) aw_pending <= 0;
                if (axi_wready) w_pending <= 0;
            end
            if (line_take) begin
                aw_pending <= 1;
                w_pending <= 1;
                // Only a bundle consumes the seven prefix words.
                // Scalar writes use the ordinary replicated word.
                prefix_payload <= sys_bundle;
                last_system <= 1;
                last_wave <= 0;
            end else if (!line_active && state == IDLE) prefix_payload <= 0;
            case (state)
                IDLE: if (take_fill) begin
                    last_system <= 1;
                    last_wave <= 0;
                    system_owner <= 0;
                    vram_owner <= 0;
                    wave_owner <= 0;
                    loader_owner <= 0;
                end else if (!allow_main || (draining_line && loader_valid)) state <= IDLE;
                else if (memory_ready && drain_prefix) begin
                    captured_address <= {1'b1, prefix_tag, 3'b000};
                    prefix_payload <= 1;
                    // The preceding word already received its local handshake.
                    // The pending external requester receives no ready until
                    // its own grant after this masked write response.
                    system_owner <= 0;
                    vram_owner <= 0;
                    loader_owner <= 0;
                    wave_owner <= 0;
                    aw_pending <= 1;
                    w_pending <= 1;
                    state <= WRITE_BEAT;
                end else if (main_request) begin
                    if (!loader_valid && !grant_wave) last_system <= grant_system;
                    if (!loader_valid) last_wave <= grant_wave;
                    system_owner <= !loader_valid && grant_system;
                    vram_owner <= !loader_valid && !grant_wave && !grant_system;
                    loader_owner <= loader_valid;
                    wave_owner <= !loader_valid && grant_wave;
                    if (row_grant) begin
                        captured_address[24:23] <= 0;
                        {trim_end,trim_start} <= mask[1:0];
                        row_group <= address[22:6];
                        first_lane <= address[5:1];
                        split_row <= framebuffer_last_lane < address[5:1];
                        last_lane <= framebuffer_last_lane < address[5:1] ? 5'd31 : framebuffer_last_lane;
                        state <= ROW_START;
                    end else if (flash_target && selected_write) begin
                        captured_address <= word_address;
                        state <= DONE;
                        if (flash_program) begin
                            programming <= 1;
                            program_data <= sys_wdata;
                            state <= READ_ADDR;
                        end else if (flash_erase) begin
                            erasing <= 1;
                            erase_end <= last_line;
                            captured_address <= {word_address[24:17], first_line, 3'b0};
                            aw_pending <= 1;
                            w_pending <= 1;
                            state <= WRITE_BEAT;
                        end
                    end else if (flash_target && flash_id) begin
                        return_line <= 0;
                        direct_rdata <= {8'h00, 7'b0, sys_address[16:13] == 4'hd, 16'hb004};
                        state <= DONE;
                    end else if (bad_address) begin
                        return_line <= 0;
                        direct_rdata <= '1;
                        state <= DONE;
                    end else begin
                        captured_address <= word_address;
                        if (gather_word) begin
                            // Lane seven still waits for the real B response.
                            prefix_payload <= 1;
                            aw_pending <= 1;
                            w_pending <= 1;
                            state <= WRITE_BEAT;
                        end else if (selected_write) begin
                            if (pack_grant) begin
                                isp_active <= 1;
                                row_group <= address[22:6];
                                first_lane <= {pack_first,3'b0};
                                last_lane <= {address[5:4],3'b0};
                                captured_address <= {2'b0,address[21:6],pack_first,3'b0};
                            end
                            aw_pending <= 1;
                            w_pending <= 1;
                            state <= WRITE_BEAT;
                        end else if (!loader_valid && grant_system && sys_ram && ram_line_hit) begin
                            return_line <= 0;
                            direct_rdata <= ram_word;
                            state <= DONE;
                        end else begin
                            state <= READ_ADDR;
                        end
                    end
                end
                ROW_START: begin
                    captured_address <= {2'b0, row_group[21:6], first_beat, 3'b0};
                    burst <= 1;
                    aw_pending <= 1;
                    w_pending <= 1;
                    state <= WRITE_BEAT;
                end
                WRITE_BEAT: begin
                    if (axi_awready)
                        aw_pending <= 0;
                    if (axi_wready && w_pending && axi_wlast)
                        w_pending <= 0;
                    if ((!aw_pending || axi_awready) && (!w_pending || (axi_wready && axi_wlast)))
                        if (bin_launch || final_row) begin
                            // Both AW and the final W have handshaken. A row
                            // holds its RAM until row_retire. Allow independent
                            // scene requests during the acknowledgement wait.
                            isp_active <= 0;
                            burst <= 0;
                            state <= IDLE;
                        end else state <= WRITE_REPLY;
                end
                WRITE_REPLY: if (axi_bvalid) begin
                    isp_active <= 0;
                    // A concurrent failed WRAM read must remain sticky
                    // even when a split framebuffer write returned OK.
                    if (axi_bresp != 0) fault <= 1;
                    if (burst) begin
                        burst <= 0;
                        if (split_row) begin
                            row_group <= row_group + 1'b1;
                            first_lane <= 0;
                            trim_start <= 0;
                            last_lane <= framebuffer_last_lane;
                            split_row <= 0;
                            state <= ROW_START;
                        end else state <= DONE;
                    end else if (erasing && captured_address[16:5] != erase_end && axi_bresp == 0) begin
                        // Chip erase skips the factory-protected 8 KiB sector.
                        captured_address[16:5] <= captured_address[16:5] == 12'hcff ?
                                                  12'he00 : captured_address[16:5] + 1'b1;
                        aw_pending <= 1;
                        w_pending <= 1;
                        state <= WRITE_BEAT;
                    end else state <= DONE;
                end
                READ_ADDR: if (fast_hit) state <= IDLE;
                else if (video_hit)
                    state <= READ_WORD;
                else if (axi_arready)
                    state <= READ_REPLY;
                READ_REPLY: if (main_rvalid) begin
                    if (!valid_beat)
                        fault <= 1;
                    // Critical data already has its own registered return.
                    // Keep the side owner until its own last beat.
                    if (axi_rlast) begin
                        if (sent_early) state <= side_active ? SIDE_DRAIN : IDLE;
                        else state <= grab ? DONE : READ_WORD;
                    end
                end
                READ_WORD: begin
                    if (programming) begin
                        if (fault)
                            state <= DONE;
                        else if (!reply_fetch) begin
                            aw_pending <= 1;
                            w_pending <= 1;
                            state <= WRITE_BEAT;
                        end
                    end else begin
                        return_lane <= captured_address[4:2];
                        return_line <= 1;
                        state <= DONE;
                    end
                end
                DONE: if (detach || !stream_line || (stream_taken && stream_lane == 3'd7))
                    state <= side_active && !side_end ? SIDE_DRAIN : IDLE;
                SIDE_DRAIN: if (side_end) state <= IDLE;
                default: state <= IDLE;
            endcase
        end
    end
`ifdef FES_DC_LEAN_TELEMETRY
    // Diagnostic only. Owner comes from the registered SH7091 SEND mux,
    // never from live AXI traffic/address alone. Refill observations share clk.
    localparam logic [2:0] WM_IDLE=0, WM_GRANT=1, WM_ADDR=2, WM_WDATA=3,
                           WM_FIRST=4, WM_WIDE_TAIL=5, WM_FIRST_WORD=6, WM_TAIL=7;
    logic wm_active, wm_write, wm_addr_seen, wm_last_w_seen;
    logic wm_first_seen, wm_wide_done, wm_word_seen, wm_poison;
    wire wm_offer = sys_valid && sys_ram && sys_cpu_owner;
    wire wm_grant = !reset && wm_offer && (line_take || (take_fill && !start_preview) || (port_grant && !loader_valid && grant_system));
    wire wm_local = local_word && wm_offer;
    wire wm_aw = wm_active && !video_writing && axi_awvalid && axi_awready;
    wire wm_ar = wm_active && !wm_write && (fill == ISSUE || (!filling && !draining_line)) && axi_arvalid && axi_arready;
    wire wm_last_w = wm_active && !video_writing && axi_wready && axi_wvalid && axi_wlast;
    // A drained prefix has already completed its last local word. Retain
    // that word's tag for an error even if DMA now owns the waiting offer.
`ifdef FES_DC_WRAM_WRITE_GATHER
    wire wm_owner = wm_active || victim_error;
`else
    wire wm_owner = wm_active;
`endif
    wire wm_b = wm_owner && !bin_pending && !video_writing && !draining_line && axi_bvalid && axi_bready;
    wire wm_r = wm_active && !wm_write && (!filling || fill_first) && !draining_line && axi_rvalid && axi_rready;
    wire wm_read_word = wm_active && !wm_write && sys_rvalid;
    wire wm_done = (wm_read_word && sys_r_last) || (wm_active && wm_write && sys_ready);
    wire wm_bad = (wm_active && (wm_poison || !memory_ready)) ||
                  (wm_grant && sys_address[1:0]!=0) ||
                  (wm_r && (fill_first ? !good_fill : !reply_good)) || (wm_b && axi_bresp!=0);
    // The logical reply follows the complete physical burst or a local hit.
    // The direction qualifies accepted AR/AW and first R/B record bits.
    assign trace_wram_write = !reset && (wm_owner ? wm_write : wm_offer && |sys_mask);
`ifdef FES_DC_WRAM_WRITE_GATHER
    // FSW1. Latch classification through B via the existing victim tag.
    // Count drain waits independently of a simultaneous new system offer.
    wire wm_victim = wm_active ? victim_transfer : wm_offer && victim_request;
    wire wm_wait_b = (state == WRITE_REPLY || line_wait) && !axi_bvalid;
    assign trace_wram_events = reset ? 7'd0 :
          {wm_bad, trace_gather_b, wm_wait_b && victim_transfer,
           wm_wait_b && wm_active && wm_write && !victim_transfer,
           wm_victim, wm_grant || wm_local};
`else
    assign trace_wram_events = reset ? 7'd0 :
          {wm_bad, wm_done || wm_local, wm_read_word, wm_b || (wm_r && !wm_first_seen),
           wm_last_w, wm_aw || wm_ar, wm_grant || wm_local};
`endif
    always_comb begin
        trace_wram_phase = WM_IDLE;
        if (!reset && !wm_bad) begin
            if (wm_local) trace_wram_phase = WM_FIRST_WORD;
            else if (wm_grant)
                trace_wram_phase = !line_take && !selected_write && ram_line_hit ? WM_FIRST_WORD : WM_ADDR;
            else if (!wm_active && wm_offer)
                trace_wram_phase = WM_GRANT;
            else if (wm_active && !wm_done) begin
                if (wm_write) begin
                    if (!(wm_addr_seen || wm_aw)) trace_wram_phase = WM_ADDR;
                    else if (!(wm_last_w_seen || wm_last_w)) trace_wram_phase = WM_WDATA;
                    else if (!(wm_first_seen || wm_b)) trace_wram_phase = WM_FIRST;
                    else trace_wram_phase = WM_FIRST_WORD;
                end else if (wm_word_seen || wm_read_word) trace_wram_phase = WM_TAIL;
                else if (ahead_hit || wm_wide_done || (wm_r && axi_rlast)) trace_wram_phase = WM_FIRST_WORD;
                else if (!(wm_addr_seen || wm_ar)) trace_wram_phase = WM_ADDR;
                else if (wm_first_seen || wm_r) trace_wram_phase = WM_WIDE_TAIL;
                else trace_wram_phase = WM_FIRST;
            end
        end
    end
    always_ff @(posedge clk) begin
        if (reset) begin
            {wm_active,wm_write,wm_addr_seen,wm_last_w_seen,wm_first_seen,wm_wide_done,wm_word_seen,wm_poison} <= '0;
        end else if (wm_grant) begin
            wm_active <= 1;
            wm_poison <= wm_bad;
            wm_write <= line_take || (!take_fill && selected_write);
            wm_wide_done <= !line_take && !selected_write && ram_line_hit;
            {wm_addr_seen,wm_last_w_seen,wm_first_seen,wm_word_seen} <= '0;
        end else if (wm_active) begin
            wm_poison <= wm_bad;
            if (wm_done) wm_active <= 0;
            if (wm_ar || wm_aw) wm_addr_seen <= 1;
            if (wm_last_w) wm_last_w_seen <= 1;
            if (wm_r || wm_b) wm_first_seen <= 1;
            if (ahead_hit || (wm_r && axi_rlast)) wm_wide_done <= 1;
            if (wm_read_word) wm_word_seen <= 1;
        end
    end
`endif
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset)
        claim_pair |-> sys_valid && sys_ram && sys_mask == 0 && !sys_rvalid &&
                       !filling && !preview_pending && !draining_line);
    assert property (@(posedge clk) disable iff (reset)
        pair_hit |-> sys_pair && !sys_ready && !sys_r_last && fill_lane == 1 && !fill_error);
    assert property (@(posedge clk) disable iff (reset)
        paired_read && filling && !preview |-> !sys_ready);
    assert property (@(posedge clk) disable iff (reset)
        draining_line |-> !sys_ready && !idle && !loader_started && !stream_reply &&
                          !single_rvalid && !gather_pending && !grant_system && $stable(ram_line));
    assert property (@(posedge clk) disable iff(reset)
        preview && filling |-> !ram_line_valid && ($past(take_fill) || $stable(ram_line)));
    assert property (@(posedge clk) disable iff(reset)
        read_head |-> !take_fill && !preview && (fill == WAIT_R || fill == RELOAD) &&
                       !reinstall && (!publish || target != probe_index));
    assert property (@(posedge clk) disable iff(reset)
        fill == RELOAD |-> read_head && !preview && !fill_error && fill_ack &&
                           !fill_word && !sys_rvalid);
    assert property (@(posedge clk) disable iff(reset)
        new_head |=> read_head && !sys_rvalid);
    assert property (@(posedge clk) disable iff(reset)
        read_head |=> ram_line == $past(axi_rdata,2));
    assert property (@(posedge clk) disable iff(reset)
        fill == ISSUE |-> axi_arvalid && axi_araddr[24:8]=={1'b1,fill_tag[23:8]} &&
                           axi_araddr[4:0]==0 && axi_araddr[7:5]<=fill_tag[7:5] &&
                           {1'b0,axi_araddr[7:5]}+axi_arlen[3:0]=={1'b0,(LOOK_AHEAD ? 3'd7 : fill_tag[7:5])});
    assert property (@(posedge clk) disable iff(reset)
        fill_install |-> ordinal==fill_tag[7:5] && target==ahead_index(fill_tag));
    assert property (@(posedge clk) disable iff(reset)
        fill == WAIT_R && !preview && !axi_rlast |-> !fill_ack && !fill_word);
`endif
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset)
        filling |-> !idle && !loader_started && !gather_pending &&
                     (video_writing || (!axi_awvalid && !axi_wvalid) ||
                     (preview && line_active && axi_awaddr[24])));
    assert property (@(posedge clk) disable iff(reset)
        start_preview |-> !physical_store && !local_word && !grant_system &&
                          (start_follow || next_fill[23:10] != prefix_tag[23:10]));
    assert property (@(posedge clk) disable iff (reset)
        start_follow |-> !line_active && !line_done && !sys_valid && !grant_wave &&
                         next_fill == next_block && next_fill[23:8] == fill_tag[23:8]+16'd1 &&
                         next_fill[7:5] == 0 && $past(fill_word && !preview && !fill_error && !fill_scalar && (&fill_lane)));
    assert property (@(posedge clk) disable iff (reset)
        start_follow && state != IDLE |-> read_overlap && !main_ar && !hint_ar &&
                                           !axi_arvalid && !line_active && !port_grant);
    assert property (@(posedge clk) disable iff (reset)
        follow_pending && loader_valid |-> !start_follow &&
            (loader_started == (port_grant && !gather_pending)));
    assert property (@(posedge clk) disable iff (reset)
        start_preview && bin_pending |-> line_active && row_inflight && !strip_pending && !start_follow);
    assert property (@(posedge clk) disable iff (reset)
        reinstall && filling |-> preview && (fill == ISSUE || fill == WAIT_R) &&
                                !fill_beat && !read_head && !new_head);
    integer offered_follow, issued_follow, cold_follow, follow_blocked;
    logic follow_check;
    always_ff @(posedge clk) begin
        if (reset) begin
            offered_follow <= 0;
            issued_follow <= 0;
            cold_follow <= 0;
            follow_blocked <= 0;
            follow_check <= 0;
        end else begin
            if (follow_pending) offered_follow <= offered_follow + 1;
            if (start_follow) issued_follow <= issued_follow + 1;
            if (axi_arvalid && axi_arready && preview && follow_check && fill == ISSUE)
                cold_follow <= cold_follow + 1;
            if (preview && filling && follow_check && sys_valid) follow_blocked <= follow_blocked + 1;
            if (take_fill) follow_check <= start_follow;
        end
    end
    final $display("FOLLOW %d issued %d cold %d blocked %d",offered_follow,issued_follow,cold_follow,follow_blocked);
    assert property (@(posedge clk) disable iff(reset)
        preview && filling |-> !fill_word && !fill_ack && !sys_rvalid && !loader_started &&
                                  !grant_system && (!sys_ready || line_done));
    integer previews, cold_previews, installed_preview;
    always_ff @(posedge clk) begin
        if (reset) begin
            previews <= 0;
            cold_previews <= 0;
            installed_preview <= 0;
        end else begin
            if (start_preview) previews <= previews + 1;
            if (preview && fill == ISSUE && axi_arready) cold_previews <= cold_previews + 1;
            if (preview && publish) installed_preview <= installed_preview + 1;
        end
    end
    final $display("PREVIEWS %d issued %d installed %d",previews,cold_previews,installed_preview);

    assert property (@(posedge clk) disable iff (reset)
        fill_beat && !good_fill |=> fault);
    assert property (@(posedge clk) disable iff (reset)
        filling && video_writing |-> !axi_arvalid && axi_awaddr[24:23] == 0 &&
        (fill != WAIT_R || (fill_first && !older_pvr && side == EMPTY &&
         !system_owner && !loader_owner && !wave_owner && !line_active &&
         !line_done && !stream_taken && !draining_line && axi_rready)));
    assert property (@(posedge clk) disable iff (reset)
        filling && port_grant && (write || framebuffer_write) |->
        !line_fence && !loader_valid && !grant_system && !grant_wave &&
        valid && (framebuffer_write || bin_access) &&
        (fill == WAIT_R || fill == RELOAD || fill == DELIVER));
    assert property (@(posedge clk) disable iff (reset)
        fill == ISSUE |-> !main_ar);
    assert property (@(posedge clk) disable iff(reset)
        side_active && (fill == ISSUE || fill == WAIT_R) |-> side_tail && older_pvr);
    assert property (@(posedge clk) disable iff(reset)
        side_active |-> !main_ar && !idle &&
        ((!axi_awvalid && !axi_wvalid) || (line_active && axi_awaddr[24])));
    assert property (@(posedge clk) disable iff(reset)
        promote |-> !conflicts(vram_word[22:8]) && !take_fill && !filling && !try_hint);
    assert property (@(posedge clk) disable iff(reset)
        join_beat |=> demand_valid && ready && $stable(address) && valid && texture_select);
    assert property (@(posedge clk) disable iff(reset)
        hint_taken |-> !duplicate && !conflicts(hint_address[22:8]));
    assert property (@(posedge clk) disable iff(reset)
        probe |-> !line_store && !reply_fetch && !line_lookup && !try_hint);
    assert property (@(posedge clk) disable iff(reset)
        probing |-> valid && !write && $stable(address) && state != IDLE && !demand_valid);
    assert property (@(posedge clk) disable iff(reset)
        side_write |-> !reply_store && !reply_fetch && !line_lookup && !word_invalidate && !row_invalidate);
    assert property (@(posedge clk) disable iff (reset)
        axi_arvalid && !axi_arready |=> axi_arvalid && $stable({axi_araddr,axi_arlen}));
`endif
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset)
        axi_arvalid && axi_arlen != 0 |-> ((vram_owner && !axi_araddr[24]) || (fill == ISSUE && axi_araddr[24])) &&
            axi_arlen <= {5'b0,~axi_araddr[7:5]});
`endif
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset)
        publish |-> !take_fill && !physical_store && !local_word && !past_end);
`endif
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset)
        bin_pending |-> axi_bready && !idle &&
            ((!axi_awvalid && !axi_wvalid) || bin_launch ||
             (line_active && row_inflight && !strip_pending && axi_awaddr[24])));
    assert property (@(posedge clk) disable iff(reset)
        line_active && bin_pending |-> row_inflight && !strip_pending && !sys_ready && !line_b);
    assert property (@(posedge clk) disable iff (reset)
        bin_pending && axi_arvalid |-> (axi_araddr[24] && fill == ISSUE) ||
                                       (axi_araddr[24:23] == 0 && !conflicts(axi_araddr[22:8])));
    assert property (@(posedge clk) disable iff (reset)
        bin_done |-> $past(bin_push));
    assert property (@(posedge clk) disable iff (reset)
        issued |-> bin_count < BC'(BIN_DEPTH));
    assert property (@(posedge clk) disable iff (reset)
        row_push |-> !bin_pending && !bin_launch && vram_owner && !row_inflight && framebuffer_write);
    assert property (@(posedge clk) disable iff (reset)
        row_inflight |-> bin_pending && !idle && !(state == WRITE_REPLY));
    assert property (@(posedge clk) disable iff (reset)
        row_retire |-> axi_bvalid && axi_bready && !row_push);
`endif
endmodule

// A 256-bit line, its tag and its valid bit occupy one RAM word.
// Both ports share a clock. A and B never write together. During a
// tail fill B may read a different word while A installs that beat.
/* verilator lint_off DECLFILENAME */
module fes_dreamcast_ahead_ram (
/* verilator lint_on DECLFILENAME */
    input  logic         clk, fill_write,
    input  logic [10:0]  fill_address,
    input  logic [269:0] fill_data,
    input  logic         reinstall,
    input  logic [10:0]  probe_or_victim,
    input  logic [269:0] victim_data,
    input  logic         ahead_read,
    output logic [269:0] ahead_q
);
    // A probe never shares a word with an install. Read a demand
    // head one cycle later while the ordinal advances to a distinct
    // lane. Reinstall uses the idle probe port after the final B.
    (* ramstyle = "M20K, no_rw_check" *) logic [269:0] ahead_lines [0:2047];

`ifdef VERILATOR
    always @(posedge clk) begin
        assert (!(fill_write && reinstall));
        if (ahead_read) begin
            assert (!reinstall);
            if (fill_write) assert (fill_address != probe_or_victim);
        end
    end
`endif
    always @(posedge clk)
        if (fill_write)
            ahead_lines[fill_address] <= fill_data;
    always @(posedge clk) begin
        if (reinstall)
            ahead_lines[probe_or_victim] <= victim_data;
        else if (ahead_read)
            ahead_q <= ahead_lines[probe_or_victim];
    end
endmodule

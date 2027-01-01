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
    output logic [1:0] pvr_mem_pack_next,
    output logic [1:0] pvr_mem_pack_prefetch,
    input  logic [127:0] pvr_mem_pack_data,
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
    input  logic sys_read_line, sys_narrow, sys_read_aligned,
    input  logic [23:0] sys_address,
    input  logic        sys_held,
    input  logic [23:0] sys_held_addr,
    input  logic [3:0] sys_mask,
    input  logic [31:0] sys_wdata,
    input  logic [14:0] sys_preview,
    input  logic [223:0] sys_victim,
    input  logic sys_bundle,
    output logic sys_ready, sys_line_done, sys_rvalid, sys_r_last, sys_pair,
    output logic [31:0] sys_first, sys_partner,
    output logic sys_full,
    output logic [63:0] sys_payload,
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
    output logic [255:0] wram_prefix,
    input  logic [255:0] wram_line,
    input  logic [8:0] wram_overlay,
    input  logic wram_row_ready,
    output logic [127:0] wram_pixels,
    output logic [1:0] wram_source,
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
    logic local_word, prefix_ready;
    // A compact CPU line owns AW/W/B while independent VRAM reads proceed.
    // Only one older row may remain in the fixed-ID response queue.
    // No earlier scene write, serial gather, or additional writer may join.
    logic line_take, line_active, line_done, victim_transfer;
    wire line_wait = line_active && !aw_pending && !w_pending;
    wire line_b = line_wait && !bin_pending && axi_bvalid && !reset;
    wire line_fence = line_active || line_done;

    // A verified, aligned WRAM beat has its own stable line store. Let only
    // disjoint PVR and AICA requests issue while the CPU drains that beat.
    logic draining_line, drain_pairs, drain_four;
    logic preview_claim;
    logic [2:0] drain_lane;
    // One independent aligned WRAM fill. The shared AXI read ID orders
    // both replies. Neither channel may post a second read of its own.
    typedef enum logic [2:0] {FREE, PROBE, ISSUE, WAIT_R, DELIVER, RELOAD} fill_t;
    fill_t fill;
    logic [23:5] fill_tag;
    logic [2:0] ordinal;
    logic [2:0] fill_lane;
    logic fill_narrow;
    logic fill_scalar, fill_four;
    // The aligned C2 request reserves a bridge slot just like a
    // paired line. Neither quartet is visible before a validated hit
    // or the terminal beat of a good burst. An error is still scalar.
    wire four_request = LOOK_AHEAD && sys_read_line && (sys_narrow || sys_preview[14]);
    wire dma_four = fill_narrow && fill_four;
    always_ff @(posedge clk)
        if (take_fill) fill_four <= four_request;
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
    wire alongside = state == READ_REPLY && isp_active;
    wire packet_send = state == WRITE_BEAT || alongside;
    wire [22:8] bin_page = alongside ? row_group[21:7] : captured_address[22:8];
    wire issued = packet_send && (bin_launch || final_row) &&
                    (!aw_pending || axi_awready) && (!w_pending || (axi_wready && axi_wlast));
    wire bin_push = issued && bin_launch;
    wire row_push = issued && final_row;
    assign row_retire = bin_response && row_inflight;
    // bin_blocks retains the first block of the row. When its last
    // beat is in the next block, fence that tag until the same B.
    logic row_extra;
    logic [22:8] row_last_block;
    always_ff @(posedge clk) if (!reset && row_push) begin
        row_extra <= captured_address[7] && first_beat > last_beat;
        row_last_block <= row_group[21:7];
    end
    function automatic logic conflicts(input logic [22:8] block_tag);
        conflicts = row_inflight && row_extra && block_tag == row_last_block;
        for (int i=0; i<BIN_DEPTH; i++)
            if (bin_count > BC'(i) && bin_blocks[i] == block_tag) conflicts = 1;
    endfunction
    wire bin_access = valid && !framebuffer_write &&
         ((texture_select && !write && address[28:23] == 6'h08 && !conflicts(vram_word[22:8])) ||
          (bin_select && address[28:23] == 6'h0a && address[1:0] == 0 &&
           (write ? bin_count < BC'(BIN_DEPTH) : !conflicts(vram_word[22:8]))));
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
                bin_blocks[0] <= bin_page;
            end
            case ({issued,bin_response})
                2'b10: bin_count <= bin_count + 1'b1;
                2'b01: bin_count <= bin_count - 1'b1;
                default: ;
            endcase
        end
    end
    wire take_fill, demand_fill;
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
    wire offered = !framebuffer_write && hint_valid && hint_address[28:23]==6'h08;
    // During a held framebuffer write there is no speculative input.
    // The vacant address wires carry a blocked texture demand instead.
    // The two apertures index the same physical memory. Exclude both
    // possible row blocks, including the wrapped half of a split.
    wire row_disjoint = address[21:7] != hint_address[22:8] &&
        (address[21:7]+15'd1) != hint_address[22:8];
    wire row_scene = hint_address[28:23]==6'h0a;
    logic prior_scene;
    wire row_demand = !reset && write && valid && framebuffer_write && hint_valid &&
        (hint_address[28:23]==6'h08 || row_scene) && row_disjoint && !strip_pending && !bin_failed &&
        !fault && memory_ready && cache_ready && !loader_valid;
    logic row_lookup;
    wire owned_block = state == READ_REPLY && (texture_owner || scene_owner);
    wire main_block = vram_word[22:8] == captured_address[22:8];
    wire side_block = vram_word[22:8] == hint_tag[22:8];
    wire hint_main_block = hint_address[22:8] == captured_address[22:8];
    wire saved_main = owned_block && saved_tag[22:8]==captured_address[22:8];
    wire live_hint = saved_hint && !saved_main;
    wire [22:5] candidate = live_hint ? saved_tag : hint_address[22:5];
    assign hint_ar = side == SEND_HINT;
    logic side_first;
    wire drain_side = side == WAIT_HINT && (state == SIDE_DRAIN || state == DONE || side_first);
    wire side_response = !reset && drain_side && axi_rvalid;
    wire side_ok = !side_over && axi_rresp == 0 && (axi_rlast == (&side_beat));
    wire side_write = side_response && side_ok && !fault && memory_ready && cache_ready;
    wire side_end = side_response && axi_rlast;
    wire side_active = side == SEND_HINT || side == WAIT_HINT;
    // A held demand whose tag probe missed outranks speculation.
    // The inflight block already covers all of its texture siblings.
    wire promote_miss = probing && !probe_hit && texture_select && !main_block;
    wire promote = promote_miss && state==READ_REPLY && side==EMPTY &&
        !fault && memory_ready && !filling && !take_fill && !axi_rvalid;
    wire discard = fault || !memory_ready || (valid && write) || loader_valid;
    // With no visible requester, start an ordinary tag lookup for the hint.
    // Only held, matching demands can complete during the resulting burst.
    logic proactive;
    // Idle rules out a prefix, an active line and (without a loader)
    // an outstanding follow. No WRAM demand can start without sys_valid.
    wire start_pro = idle && memory_ready && cache_ready && !fault &&
        !valid && !sys_valid && !wave_request && !loader_valid && side == EMPTY &&
        (live_hint || offered) && !conflicts(candidate[22:8]);
    // The main read has retired. Borrow its free credit for a
    // disjoint, held, already-probed miss. The existing side AR keeps
    // the head of the return queue through its last beat.
    wire new_demand =
        !reset && state==SIDE_DRAIN && side==WAIT_HINT && !side_end && !side_over &&
        probing && !probe_hit && !demand_valid && valid && !write && !framebuffer_write &&
        sent_early && !side_block &&
        !discard && cache_ready && !bin_failed && !bin_done && !filling && !take_fill &&
        !line_fence && !drain_prefix && read_turn && !side_competes;
    always_ff @(posedge clk) begin
        if (reset || side_end) side_first <= 0;
        else if (new_demand) side_first <= 1;
        if (reset || new_demand) proactive <= 0;
        else if (state==IDLE) proactive <= start_pro;
    end
    logic borrowed;
    // A hint and a chase already check the common reply conditions.
    // Test the competing miss without the fill grant in its path.
    wire hint_window = !reset && !discard && cache_ready && state == READ_REPLY &&
                       !axi_rvalid && side == EMPTY && !filling;
    // In this window the side slot is free and the main owner already
    // has its address. Only the remaining WRAM conditions can veto a hint.
    wire hint_veto = start_preview || (!line_fence && !draining_line && !gather_failed &&
        !gather_pending && !alongside && vram_owner && fill_offer);
    wire may_hint = hint_window && !borrowed && !alongside && !promote_miss &&
        (texture_owner || scene_owner) && (live_hint || (offered && !hint_main_block)) &&
        !conflicts(candidate[22:8]);
    // In a joining READ_REPLY window every WRAM read offer or preview
    // starts a fill. Check packet priority independently of that veto.
    wire may_queue = may_hint && (!join_window || line_offer);
    wire try_hint = may_queue && !hint_veto;
    // A scene burst which starts late in a block often needs the next
    // block. Only use an empty hint slot before the first reply. Keep
    // priority for texture and WRAM, and never cross a 4 KiB boundary.
`ifdef FES_DC_PVR_BURST
    // Dense parameter packets and sparse object links are often
    // disjoint. Learn their physical pages solely from issued write
    // payload widths. A mistaken classification only throttles lookahead.
    logic [15:0] observed_pages, bulk_pages;
    always_ff @(posedge clk) begin
        if (reset) begin
            observed_pages <= 0;
            bulk_pages <= 0;
        end else if (bin_push) begin
            observed_pages[bin_page[22:19]] <= 1;
            if (&pvr_mem_pack_mask) bulk_pages[bin_page[22:19]] <= 1;
        end
    end
    wire [15:0] sparse_pages = observed_pages & ~bulk_pages;
    wire may_chase = hint_window && scene_owner && !sparse_pages[captured_address[22:19]] &&
        beat == 0 && !bin_pending && !offered && !live_hint &&
        !(&captured_address[11:8]);
`else
    wire may_chase = 1'b0;
`endif
    // RVALID preempts the RAM tag read. Retry until actually
    // checked, superseded by a demand, invalidated, or aged out.
    // Chase requires bin_count == 0. A row in flight always holds one of
    // those entries, so neither of its blocks can conflict here.
    // Scene lookahead requires both hint sources to be absent.
    wire chase_scene = may_chase && !hint_veto;
    wire test_chase = !promote_miss && chase_scene;
    wire plan_hint = may_hint || (may_chase && !promote_miss);
`ifdef VERILATOR
`ifdef FES_DC_PVR_BURST
    int unsigned all_scene, skip_scene, accepted_scene;
    always @(posedge clk) if (!reset) begin
        if(state==READ_ADDR && main_ar && axi_arready && scene_owner) begin
            all_scene <= all_scene + 1;
            if(sparse_pages[captured_address[22:19]]) skip_scene <= skip_scene + 1;
        end
        if(hint_ar && axi_arready && scene_hint) accepted_scene <= accepted_scene + 1;
    end
    final $display("PGS %h %h %0d %0d %0d",observed_pages,bulk_pages,all_scene,skip_scene,accepted_scene);
`endif
`endif
    wire checked = side==CHECK_TAG && !axi_rvalid && saved_tag==hint_tag;
    wire duplicate = (owned_block && hint_main_block) ||
        (side!=EMPTY && hint_address[22:8]==hint_tag[22:8]) ||
        (live_hint && hint_address[22:8]==saved_tag[22:8]);
    logic hold_valid;
    logic [22:5] hold_tag;
    wire drop_hold = !memory_ready || fault || loader_valid ||
             (owned_block && hold_tag[22:8]==captured_address[22:8]) ||
             (side!=EMPTY && hold_tag[22:8]==hint_tag[22:8]) ||
             (saved_hint && saved_tag[22:8]==hold_tag[22:8]) ||
             (ready && valid && texture_select && address[22:8]==hold_tag[22:8]);
    wire release_hint = start_pro || saved_main || checked || (&hint_age) ||
        (promote && saved_tag[22:8]==vram_word[22:8]) ||
        (ready && valid && texture_select && address[22:8]==saved_tag[22:8]);
    // Restore and a fresh offer are mutually exclusive. Query the
    // live write queue once, using the same address each would test.
    wire fresh_hint = offered && !duplicate;
    wire hint_blocked = conflicts(fresh_hint ? hint_address[22:8] : hold_tag[22:8]);
    wire take_speculation = !reset && !discard && fresh_hint &&
        (!saved_hint || release_hint) && !hint_blocked;
    // A busy hint port may remember one more address, not its assumed data.
    // Demand requests, invalidations, and allocated beats retain priority.
    wire restore = !discard && !reset && !fresh_hint &&
        (!saved_hint || release_hint) && hold_valid && !drop_hold && !hint_blocked;
    // Only a speculative offer can enter the second hint slot. A row
    // request owns the same pins on a different cycle.
    wire lost = !reset && fresh_hint && !take_speculation &&
        !loader_valid && !fault && memory_ready && !hint_blocked;
    always_ff @(posedge clk) begin
        if(reset) hold_valid <= 0;
        else if(lost) begin hold_tag<=hint_address[22:5];hold_valid<=1;end
        else if(drop_hold || restore) hold_valid<=0;
    end
    always_ff @(posedge clk) begin
        if (reset) begin
            side <= EMPTY;
            scene_hint <= 0;
            saved_hint <= 0;
            texture_owner <= 0;
        end else begin
            if (new_demand) texture_owner <= !address[24];
            else if (state == IDLE)
                texture_owner <= start_pro || texture_select && port_grant && !grant_system && !grant_wave &&
                    !loader_valid && valid && !write && !framebuffer_write &&
                    address[28:23]==6'h08;
            if (fault || !memory_ready || loader_valid || release_hint) saved_hint <= 0;
            if (saved_hint) hint_age <= hint_age + 1'b1;
            if (restore) begin
                saved_hint <= 1;
                hint_age <= 0;
                saved_tag <= hold_tag;
            end else if (take_speculation && !(start_pro && !live_hint)) begin
                saved_hint <= 1;
                hint_age <= 0;
                saved_tag <= hint_address[22:5];
            end
            if (side == EMPTY)
                scene_hint <= test_chase;
            case (side)
                EMPTY: if (row_issue) begin
                    hint_tag <= hint_address[22:5];
                    side <= SEND_HINT;
                end else if (promote) begin
                    hint_tag <= vram_word[22:5];
                    side <= SEND_HINT;
                end else if (try_hint) begin
                    hint_tag <= candidate;
                    side <= CHECK_TAG;
                end else if (test_chase) begin
                    hint_tag <= {captured_address[22:12],captured_address[11:8]+4'd1,3'b0};
                    side <= CHECK_TAG;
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
    // Protect every aligned texture block until its write reply.
    // When the WRAM address has been accepted, an independent VRAM
    // post can use AW/W. The existing grant still fences line writes,
    // loader ownership and pending B. No read is issued during a post.
    wire offer_main =
                      (!line_fence || (!loader_valid && !grant_wave && valid && !write && !framebuffer_write)) &&
                      !bin_done && !bin_failed && (!bin_pending || (bin_access && !loader_valid)) &&
                      (!filling || (fill != ISSUE && fill != PROBE && !loader_valid && !grant_wave &&
                      valid && (!write || framebuffer_write || bin_access)));
    // Only the IDLE line grant can compete with the main port. The
    // independent WAIT_R grant requires no main requester here.
    wire allow_main = !idle_line && offer_main;
    // The address and mask are already available before sys_valid on
    // an early CPU transfer. Compute eligibility without the grant.
    wire system_open = !line_fence && !filling && !draining_line && !gather_failed && !prefix_ready;
    wire system_request = sys_valid && system_open;
    wire port_free = offer_main && !(draining_line && loader_valid) && state == IDLE && memory_ready;
    wire port_grant = !idle_line && port_free && !drain_prefix;
    // A PVR win excludes a system grant. The older framebuffer
    // reservation is the only remaining line conflict in IDLE.
    // Both clients require a VRAM write or framebuffer grant, so a
    // concurrent line fence always excludes them.
    wire pvr_port = state == IDLE && memory_ready && !line_fence && !row_competes &&
        !bin_done && !bin_failed && (!bin_pending || bin_access) &&
        (!filling || (fill != ISSUE && fill != PROBE && (framebuffer_write || bin_access))) &&
        !drain_prefix;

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
    function automatic logic [15:0] clip_bytes(input logic [1:0] index);
        // Keep only the two active edge comparisons. Both clip controls
        // name a byte within a 16-bit pixel. The intermediate split ends
        // at the page boundary and therefore cannot trim its final byte.
        logic [3:0] lo, hi;
        lo = {first_lane[2:0],trim_start};
        hi = {last_lane[2:0],!trim_end || split_row};
        for (int i=0; i<16; i++)
            clip_bytes[i] = (index != first_beat || 4'(i) >= lo) &&
                            (index != last_beat  || 4'(i) <= hi);
    endfunction

    logic flash_program, flash_erase, erase_byte, flash_id, programming, erasing;
    logic [11:0] first_line, last_line, erase_end;
    fes_dreamcast_flash flash (
        .clk, .reset,
        .command_valid(port_grant && !loader_valid && grant_system && sys_flash && selected_write),
        .word_address(sys_held_addr[16:2]), .byte_enable(sys_mask), .data(sys_wdata),
        .id_mode(flash_id), .program_byte(flash_program), .erase(flash_erase), .erase_byte, .first_line, .last_line
    );

    // The linear aperture places the two 4 MiB banks end to end.
    // In the interleaved aperture each bank contributes a four-byte word.
    assign vram_word = address[24] ? {address[21:2], address[22]} : address[22:2];
    // Arbitration history survives loader/wave traffic. Keep it separate
    // from the active reply's one-hot route so that the reply and RAM-refill
    // controls do not also drive the next AXI request's wide select tree.
    assign grant_wave = !bin_pending && wave_request && ((!system_request && !valid) || !last_wave);
    // When the system is asking, only a new wave turn can win.
    wire system_turn = (!wave_request || last_wave) && (!valid || !last_system);
    (* keep = "true" *) wire system_slot_open = !bin_pending && system_turn && system_open;
    assign grant_system = sys_valid && system_slot_open;
    wire row_grant = valid && framebuffer_write && !loader_valid && read_turn;
    wire pack_grant = valid && write && !loader_valid && read_turn &&
                      |pvr_mem_pack_mask;
    // Scene data is held through B. The request names the final word.
    // The first occupied quarter selects AW, independently of W progress.
    logic isp_active;
    wire [1:0] pack_first = |pvr_mem_pack_mask[3:0] ? 0 :
                            |pvr_mem_pack_mask[7:4] ? 1 :
                            |pvr_mem_pack_mask[11:8] ? 2 : 3;
    wire pack_bank = (alongside || join_pack) ? wdata[22] : address[22];
    function automatic logic [7:0] isp_words(input logic [1:0] index);
        for (int i=0; i<4; i++)
            isp_words[2*i+:2] = pvr_mem_pack_mask[4*index+i] ?
                                  (pack_bank ? 2'b10 : 2'b01) : 2'b00;
    endfunction
    wire [1:0] next_pack = send_beat + 1'b1;
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset)
        isp_active |-> valid && (alongside ? !write && $stable(wdata) : write) && !framebuffer_write &&
                       $stable({address,pvr_mem_pack_mask}));
    // The full snapshot stays stable in the producer. Only the
    // requested quarter is present on the return wires.
    assert property (@(posedge clk) disable iff (reset)
        isp_active && $stable(pvr_mem_pack_next) |-> $stable(pvr_mem_pack_data));
    assert property (@(posedge clk) disable iff (reset)
        isp_active && axi_wvalid |-> |axi_wstrb);
`endif
    // The enabled synchronous RAM read lands on the same edge that the
    // bus consumes the already prefetched word. Never issue on W stalls.
    // The local 64-byte slot can wrap while the physical 32-byte
    // transfers still climb within one physical 4 KiB page. Keep
    // independent transactions at page and four-beat limits.
    wire row_wrap = !(&address[10:6]) && framebuffer_last_lane[4:3] < address[5:4];
    wire row_split = framebuffer_last_lane < address[5:1] && !row_wrap;
    wire [1:0] row_lookahead = send_beat + 2'd2;
    always_comb begin
        framebuffer_read = 0;
        framebuffer_read_beat = 0;
        if (!reset) case (state)
            IDLE: if (pvr_port && row_grant) begin
                framebuffer_read = 1;
                framebuffer_read_beat = address[5:4];
            end
            ROW_START: if (first_beat != last_beat) begin
                framebuffer_read = 1;
                framebuffer_read_beat = first_beat + 1'b1;
            end
            WRITE_BEAT: if (burst && w_pending && axi_wready &&
                           send_beat != last_beat && next_pack != last_beat) begin
                framebuffer_read = 1;
                framebuffer_read_beat = row_lookahead;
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
    logic [127:0] video_payload;
    logic [23:5] prefix_tag;
    logic [6:0] prefix_words;
    // Mix 2 KiB and 64 KiB stride bits into the sector index. Each
    // 256-byte sector keeps eight distinct slots. The 13-bit tag
    // distinguishes all contributions above address bit ten.
    function automatic logic [7:0] ahead_sector(input logic [23:8] unused_block);
        return unused_block[15:8] ^ unused_block[21:14] ^
               {unused_block[16], 1'b0, unused_block[11], 5'd0};
    endfunction
    // A speculative fill keeps its sector for every response beat.
    // Each comparison consumes the two or three address bits directly
    // and a registered bit from the active refill. Keep the port enable
    // independent of the address hash used for the RAM itself.
    (* preserve, dont_retime *) logic [7:0] fill_sector;
    (* keep = "true" *) wire [7:0] sector_diff;
    for (genvar n = 0; n < 8; ++n) begin : sector_bits
        assign sector_diff[n] = sys_address[8+n] ^ sys_address[14+n] ^ fill_sector[n] ^
            (n == 5 ? sys_address[11] : n == 7 ? sys_address[16] : 1'b0);
    end
    wire other_sector = |sector_diff;
`ifdef VERILATOR
    always @(posedge clk) if (!reset && fill == WAIT_R) begin
        assert (fill_sector == ahead_sector(fill_tag[23:8]));
        assert (other_sector == (ahead_sector(sys_address[23:8]) != ahead_sector(fill_tag[23:8])));
    end
`endif
`ifdef FES_DC_WRAM_WRITE_GATHER
    logic [2:0] next_victim_word;
    logic [3:0] prefix_age;
    // A packed-only master drives sys_bundle from this same predicate.
    wire full_aligned = sys_read_line && sys_mask == 4'hf;
    wire mapped_ram = sys_ram && sys_address[1:0] == 0;
    wire victim_slot = full_aligned && mapped_ram;
    wire victim_request = sys_valid && victim_slot;
    wire serial = full_aligned && !sys_bundle;
    wire read_slot = vram_owner && !alongside && (state == READ_ADDR || state == READ_REPLY ||
                     state == READ_WORD || state == SIDE_DRAIN);
    // A row retires on its own response (including a failing response).
    // An earlier scene failure blocks further grants, so do not speculate
    // through an unresolved scene write even to a disjoint address.
    wire row_only = row_inflight && !strip_pending && BIN_DEPTH > 1;
    // Route a complete WRAM word through the same independent AW/W/B
    // slot as a dirty line. Only that word has active strobes. The owner
    // still receives its normal scalar B response, including a failed B.
    // An uncommitted scene or prefix continues to fence all younger stores.
`ifdef VERILATOR
    wire scalar_word = !sys_bundle && !sys_read_line && sys_valid && sys_ram &&
                       !sys_flash && (&sys_mask) && sys_address[1:0] == 0;
`endif
    wire line_kind = (sys_bundle && sys_read_line) || (!sys_bundle && !sys_read_line && !sys_flash);
    wire line_shape = (!bin_pending || row_only) && mapped_ram && (&sys_mask) && line_kind;
    wire line_offer = sys_valid && line_shape;
    wire line_possible = !reset && !line_fence && line_shape && !bin_done && !bin_failed &&
        !gather_pending && !gather_failed && !filling && !draining_line &&
        !loader_valid && memory_ready;
    wire line_candidate = sys_valid && line_possible;
    // Both kinds of complete line write are system requests, never
    // serial appends. Compute the IDLE turn without the prefix match.
    wire idle_line = line_candidate && (system_turn || row_only);
    wire row_competes = line_candidate && row_only;
    wire side_competes = line_candidate && (vram_owner || row_only);
    // Compare sectors on the first stalled victim beat. The bridge holds
    // this command until its reply or withdrawal. In WAIT_R the speculative
    // tag cannot change, including across simultaneous tail beats.
    // Sample the final aligned word beside the transaction qualification.
    // A held request must still be a full bundle at the time of grant.
    logic independent_armed, independent_lane;
    always_ff @(posedge clk) begin
        independent_lane <= sys_address[4:0] == 5'd28;
        independent_armed <= !reset && sys_bundle && sys_valid && full_aligned &&
            sys_ram && !sys_ready && fill == WAIT_R && preview && other_sector;
    end
    wire independent_checked = independent_armed && independent_lane;
    // An already-issued speculative AR cannot observe this store. Keep
    // both address sets disjoint for all eight possible response beats.
    // Invalidate only in an empty R slot, then carry AW/W and B exactly
    // as for an ordinary line. Do not start a second speculative AR.
    wire independent_slot = !reset && !line_fence && !bin_pending && !bin_done && !bin_failed &&
        !gather_pending && !gather_failed && !draining_line && !loader_valid && !wave_request &&
        memory_ready && !fault && !fill_error && fill == WAIT_R && preview && !older_pvr && !axi_rvalid &&
        (state == IDLE && !valid || read_slot) && sys_bundle && full_aligned && sys_ram &&
        !sys_narrow && independent_checked;
    wire independent_line = sys_valid && independent_slot;
`ifdef VERILATOR
    logic original_independent;
    always_ff @(posedge clk)
        // A stalled bundle keeps its address until it is withdrawn.
        // Check the final lane together with the sector on that edge.
        original_independent <= !reset && sys_bundle && victim_request &&
            sys_address[4:2] == 3'd7 && !sys_ready && fill == WAIT_R && preview && other_sector;
    always @(posedge clk) assert (original_independent == independent_checked);
    logic check_independent;
    always_ff @(posedge clk) begin
        check_independent <= !reset && sys_bundle && victim_request &&
            !sys_ready && fill == WAIT_R && preview && other_sector;
        if (!reset && sys_valid) begin
            assert (independent_checked == (check_independent && sys_address[4:2] == 3'd7));
            if (independent_checked) assert (sys_address[4:0] == 5'd28);
        end
    end
`endif
    (* keep = "true" *) wire line_open = independent_slot ||
        (line_possible && (read_slot || (state == IDLE && (system_turn || row_only))));
    assign line_take = sys_valid && line_open;
    always_ff @(posedge clk) begin
        line_done <= line_b && (!victim_transfer || axi_bresp == 0);
        if (reset || line_b) line_active <= 0;
        else if (line_take) line_active <= 1;
    end
    wire victim_offer = !loader_valid && grant_system && victim_request;
    wire prefix_match = serial && mapped_ram && !loader_valid && !fault && !gather_failed &&
                          sys_address[4:2] == next_victim_word &&
                          (!gather_pending || sys_address[23:5] == prefix_tag);
    wire matches_prefix = sys_valid && prefix_match;
    assign prefix_ready = !filling && !draining_line && !reset && memory_ready && prefix_match && next_victim_word != 7 &&
                        !(victim_transfer && state != IDLE);
    assign local_word = sys_valid && prefix_ready;
    always_ff @(posedge clk) begin
        if (local_word || line_take) begin
            prefix_tag <= sys_address[23:5];
        end
    end
    // A wide write owns the video lanes through the B response and
    // refill. Serial appends still have to coexist with a video packet.
    logic serial_prefix;
    always_ff @(posedge clk) begin
        if (reset || line_take) serial_prefix <= 0;
        else if (local_word) serial_prefix <= 1;
    end
    for (genvar n=0;n<7;n++) begin : collected
        logic [31:0] word;
        if (n%2 == 0) begin : even
            always_ff @(posedge clk)
                if (local_word && next_victim_word == n) word <= sys_wdata;
            assign prefix_data[32*n+:32] = serial_prefix ? word : video_payload[16*n+:32];
        end else begin : odd
            always_ff @(posedge clk)
                if (line_take || (local_word && next_victim_word == n))
                    word <= serial ? sys_wdata : sys_victim[32*n+:32];
            assign prefix_data[32*n+:32] = word;
        end
    end
    // Unused byte lanes have zero strobes, including after a reset.
    assign prefix_words = (7'b1 << next_victim_word) - 7'b1;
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
        line_take |-> !local_word && !gather_pending && (!filling || independent_line) && !take_fill &&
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
    assign prefix_ready = 1'b0;
    wire idle_line = 1'b0;
    wire row_competes = 1'b0;
    wire side_competes = 1'b0;
    wire line_shape = 1'b0;
    wire line_offer = 1'b0;
    wire unused_victim = ^{sys_bundle, sys_victim};
    wire independent_line = 1'b0;
    assign {line_take, line_active, line_done, victim_transfer} = '0;
    assign {local_word, prefix_data, prefix_words, prefix_tag} = '0;
    assign {gather_word, gather_pending, drain_prefix, gather_failed} = '0;
`endif
    assign axi_awaddr = line_active ? {1'b1, prefix_tag, 5'b0} :
                        alongside ? {2'b0, row_group[21:6], first_beat, 5'b0} : {captured_address[24:5], 5'b0};
    // Texture taps visit both sides of the requested beat. Fetch an
    // aligned block and preserve the original address for tag lookup.
    logic [2:0] demand_offset;
    wire [2:0] first_index = captured_address[7:5] - demand_offset;
    // A CPU demand read has already reserved the return slot. On a
    // miss the address and length are known from the registered probe.
    // Present once here or hold that same transfer in ISSUE on a stall.
    wire fill_ar, probe_ar;
    assign axi_araddr = hint_ar ? {2'b0,hint_tag[22:8],8'b0} : fill_ar ? {1'b1,fill_tag[23:8],ordinal,5'b0} :
                        {captured_address[24:8],first_index,5'b0};
    wire fill_first = fill == WAIT_R && !older_pvr;
    wire main_rvalid = axi_rvalid && !fill_first && !side_first;
    wire fill_beat = fill_first && axi_rvalid && !reset;
    wire main_ar = state == READ_ADDR && !video_hit;
    // On a local hit the full validated line loads on this edge.
    // Acknowledge now and send lane zero on the next clock.
    (* keep = "true" *) wire ahead_hit;
    wire directory_match;
    wire probe_open;
    // The last accepted WRAM beat closes the refill. Lane zero
    // remains registered, including a one-beat line or a bad response.
    wire single_head;
    wire fill_ack = !reset && !preview && ((fill_beat && axi_rlast && !single_head) ||
                                          fill == RELOAD || ahead_hit);
    // A CPU line read reserves the port at the accepted lookup. Its
    // bridge owns the request until the final response, including when
    // a watchdog has discarded the issuing CPU transaction. A demand hit
    // starts in DELIVER with the original first lane still selected.
    // On a miss wait for the full, checked burst exactly as before.
    // A speculative fill needs an active line or an absent system
    // request. Neither can coincide with a demand fill.
    wire claim_pair = LOOK_AHEAD && demand_fill && sys_read_line;
    wire paired_read = LOOK_AHEAD && !fill_scalar;
`ifdef VERILATOR
    wire pair_hit = paired_read && !preview && ahead_hit;
`endif
    wire read_ack = preview_claim || claim_pair || (!paired_read && fill_ack);
    wire fill_word = !reset && fill == DELIVER;
    assign axi_awlen = (burst || isp_active) ? {6'b0, (last_beat - first_beat)} : 8'b0;
    assign axi_wlast = !(burst || isp_active) || send_beat == last_beat;
    assign axi_awvalid = !reset && (line_active || packet_send) && aw_pending;
    // Keep only the four unique PVR words. Replicate at the pins.
    // The WRAM prefix is interlocked by victim_transfer through B.
    logic [31:0] scalar_payload;
    logic prefix_payload;
    wire [1:0] pack_index = packet_send ? next_pack : pack_first;
    // The first occupied quarter is decoded from the held mask in
    // parallel at both ends. The aligned burst never wraps through
    // zero, so a nonzero next index names the next quarter exactly.
    // Only intermediate beats can advance the active packet. Idle,
    // unrelated writes and the final beat all present the head.
    assign pvr_mem_pack_next = packet_send && isp_active && send_beat != last_beat ? next_pack : 2'd0;
    wire [127:0] pack_payload = pvr_mem_pack_data;
    // The local responder selects between these original payloads
    // and its own sector data in the same four-way write mux.
    assign wram_prefix = {scalar_payload, prefix_data};
    assign wram_pixels = video_payload;
    assign wram_source = {prefix_payload, isp_active || burst};
    assign axi_wdata = prefix_payload ? {scalar_payload, prefix_data} :
                       beat_data((isp_active || burst) ? video_payload : {4{scalar_payload}});
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff(reset)
        axi_wvalid && prefix_payload |-> !local_word);
    assert property (@(posedge clk) disable iff(reset)
        axi_wvalid && !axi_wready |=> axi_wvalid && $stable(axi_wdata));
`endif
    assign axi_wvalid = !reset && (line_active || packet_send) && w_pending;
`ifdef FES_DC_LEAN_TELEMETRY
    // 0: awaiting adapter ownership, 1: local service, 2: AXI address,
    // 3: AXI read response. The PVR qualifies this with its held region grant.
    assign trace_vram_read = !vram_owner || state == IDLE ? 2'd0 :
                             main_ar ? 2'd2 : state == READ_REPLY ? 2'd3 : 2'd1;
`endif
    assign mvc_bus = {state == WRITE_REPLY || bin_pending || line_wait, burst, axi_bready, axi_bvalid};
    assign axi_bready = !reset && (state == WRITE_REPLY || bin_pending || line_wait);
    assign axi_arvalid = !reset && (fill_ar || main_ar || hint_ar);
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
        else if (new_demand) scene_owner <= address[24];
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
    wire fast_hit = !proactive && early_owner && state == READ_ADDR && video_hit;
    wire grab = !alongside && !proactive && early_owner && reply_store && head && cache_fill;
    // A held texture demand can join a returning sibling beat
    // directly. The last beat uses the normal cached lookup after drain.
    wire join_beat = sent_early && !demand_valid && !probe_hit && !axi_rlast &&
        valid && texture_select && !write && !framebuffer_write &&
        address[28:23]==6'h08 && !conflicts(vram_word[22:8]) &&
        ((reply_store && cache_fill && main_block && address[7:5]==first_index+beat) ||
         (side_write && side_block && address[7:5]==side_beat));
    always_ff @(posedge clk) begin
        demand_valid <= !reset && (grab || join_beat);
        if (reset || state == IDLE || new_demand) sent_early <= start_pro;
        else if (grab) sent_early <= 1;
    end
    // Once the owner has consumed its critical line, probe the next
    // held read on idle RAM clocks. Only the original AXI owner drains.
    logic probing;
    wire probe_hit = probing && video_q[265] &&
        video_q[264:256] == vram_word[22:14] && memory_ready && !fault;
    wire probe_window = sent_early && !demand_valid &&
        (state == READ_REPLY || state == SIDE_DRAIN) &&
        !axi_rvalid && !try_hint && !test_chase && !fault && memory_ready && cache_ready &&
        valid && !write && !framebuffer_write && address[1:0] == 0 &&
        ((texture_select && address[28:23] == 6'h08) ||
         (bin_select && address[28:23] == 6'h0a)) && !conflicts(vram_word[22:8]);
    wire probe = !new_demand && !promote && !probe_hit && probe_window;
    always_ff @(posedge clk) probing <= !reset && probe;
    assign ready = !reset && (fast_hit || demand_valid || probe_hit ||
                             (state == DONE && vram_owner && !sent_early));
    logic stream_line, stream_taken, single_rvalid;
    logic [2:0] stream_lane;
    wire stream_reply = !reset && state == DONE && stream_taken;
    // The full writeback slot only observes the registered B response.
    // Keep unrelated read hits out of its acknowledgement fanout.
    assign sys_line_done = !reset && line_done;
    assign sys_ready = read_ack || local_word || sys_line_done ||
                       (!reset && state == DONE && system_owner && !stream_taken && !gather_failed);
    assign wave_bus_ready = !reset && state == DONE && wave_owner;
    assign wave_ready = wave_fast_ready || wave_bus_ready;
    wire detach = state == DONE && stream_line && !stream_taken && ram_line_valid &&
                  ram_line_tag == captured_address[23:5] && memory_ready && !fault && system_owner;
    always_ff @(posedge clk) begin
        if (reset) begin
            draining_line <= 0;
            drain_lane <= 0;
            drain_pairs <= 0;
            drain_four <= 0;
        end else if (draining_line) begin
            drain_lane <= drain_lane + (drain_four ? 3'd4 : drain_pairs ? 3'd2 : 3'd1);
            if (&drain_lane) draining_line <= 0;
        end else if (detach || preview_claim) begin
            drain_pairs <= preview_claim;
            // Only a new checked peer hit can use the wide CPU return.
            // Keep the accepted format until its final registered beat.
            drain_four <= preview_claim && four_request;
            drain_lane <= {1'b0,preview_claim && four_request,preview_claim};
            draining_line <= 1;
        end
    end
    wire detached_valid = !reset && draining_line;
    // A detached read keeps the RAM's registered output until its last
    // pair. No returning speculative AXI data can enter this path.
    wire pair_drain = detached_valid && drain_pairs;
    // The CPU sees only registered reply ownership. A detached line
    // keeps its original width and place in the response sequence.
    wire normal_pair = !reset && fill == DELIVER && !fill_error &&
                       !fill_scalar && (!fill_narrow || fill_four);
    assign sys_pair = pair_drain || normal_pair;
    assign sys_full = pair_drain ? drain_four : (normal_pair && fill_four);
`ifdef VERILATOR
    always @(posedge clk) begin
        assert (sys_pair == (pair_drain || (fill_word && !fill_error && (!fill_narrow || fill_four) && !fill_scalar)));
        assert (sys_full == (sys_pair && (pair_drain ? drain_four : fill_four)));
        if (!reset && sys_rvalid)
            assert (sys_r_last == (fill_word ? (fill_scalar || fill_error || &fill_lane) :
                    detached_valid ? (&drain_lane) : !stream_reply || stream_lane == 3'd7));
        if (sys_pair) begin
            assert (sys_rvalid);
            assert (sys_partner == sys_rdata);
        end
    end
`endif
    // Fast demand lines return four words on the 100 MHz side.
    // Words zero and two use the existing ports, one and three the
    // new path. Streaming starts only on a verified hit or good RLAST.
    wire lane_fill = fill == DELIVER;
    logic [7:0][31:0] reply_words;
    wire lane_four = draining_line ? drain_four && drain_pairs :
                     fill_four && !fill_scalar && !fill_error;
    // The preview payload is a writeback tag on stores. For four-word CPU
    // fills, bit 13 requests the upper pair of pairs first. This changes
    // neither the AXI burst nor the directory fill order.
    logic high_request;
    always @(posedge clk) begin
        if (reset) high_request <= 1'b0;
        else if (claim_pair || preview_claim)
            high_request <= !sys_narrow && four_request && sys_preview[13];
    end
    wire [1:0] pair_count = draining_line ? drain_lane[2:1] : fill_lane[2:1];
    wire [1:0] pair_index = {pair_count[1] ^ (high_request && lane_four), pair_count[0]};
    assign sys_payload = {reply_words[{pair_index[1],2'd3}],reply_words[{pair_index[1],2'd1}]};
    assign sys_first = reply_words[{pair_index[1],pair_index[0] && !lane_four,1'b0}];
    // The pair is words 0 and 1 on a two-word grant (or 2 and 3).
    // For a four-word grant it carries 0 and 2, with 1 and 3 in payload.
    // Present the WRAM word before the directory and device reply selection.
    assign sys_partner = reply_words[{pair_index,!lane_four}];
    wire [2:0] ram_lane = lane_fill ? (fill_scalar ? scalar_lane : {pair_index,fill_lane[0] && !lane_four}) :
                          draining_line ? {pair_index,drain_lane[0] && !lane_four} :
                          stream_reply ? stream_lane : return_lane;
    wire [31:0] ram_word = reply_words[ram_lane];
    // A system completion selects its own saved lane. A concurrent texture
    // hint can steer the renderer port but cannot select system data.
    wire [2:0] system_lane = stream_reply ? stream_lane : return_lane;
    wire [31:0] system_word = return_line ? read_line[{system_lane,5'b0}+:32] : direct_rdata;
    assign sys_rdata = lane_fill && fill_error ? '1 :
                       (lane_fill || draining_line || return_ram) ? ram_word : system_word;
`ifdef VERILATOR
    always @(posedge clk) if (!reset) begin
        if (sys_rvalid)
            assert (lane_fill == fill_word);
        if (sys_pair || (fill_word && !fill_scalar) || detached_valid)
            assert (lane_four == sys_full);
        if (sys_pair)
            assert (pair_index == ((pair_drain ? drain_lane[2:1] : fill_lane[2:1]) ^
                                     {high_request && sys_full, 1'b0}));
    end
`endif
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset)
        sys_rvalid && !(fill_word || detached_valid || return_ram)
        |-> system_word == rdata);
`endif
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff(reset)
        $onehot0({fill_word, detached_valid, stream_reply, port_grant && grant_system}));
`endif
    assign sys_rvalid = fill_word || single_rvalid || stream_reply || detached_valid;
    // The first paired probe cannot be terminal. Select its possible
    // last flag from the held lane before the tag comparison finishes.
    assign sys_r_last = lane_fill ? (fill_scalar || fill_error || &fill_lane) : detached_valid ? (&drain_lane) : !stream_reply || stream_lane == 3'd7;
    // A healthy lookahead line is served by take_fill. After a memory
    // fault that engine stops, but the scalar port can still be granted.
    // Its reply only merges the requested lane of a local overlay, so
    // it must terminate the read there rather than stream seven raw words.
    wire scalar_read_line = !take_fill && !reset && port_grant && !loader_valid && grant_system &&
                       sys_ram && sys_read_line && sys_read_aligned;
`ifdef VERILATOR
    always @(posedge clk) if (!reset && LOOK_AHEAD && scalar_read_line)
        assert (fault && !sys_flash);
`endif
    always_ff @(posedge clk) begin
        single_rvalid <= !read_ack && !reset && sys_ready && sys_mask == 0 && !stream_line;
        if (reset || state == IDLE) begin
            stream_line <= !LOOK_AHEAD && scalar_read_line;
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
    wire [23:5] ram_line_tag;
    logic [7:0][31:0] ram_line;
    // A speculative beat stays outside the architectural caches. Index
    // and invalidate by physical WRAM line, including mirrored aliases.
`ifdef FES_DC_WRAM_AHEAD
    localparam bit LOOK_AHEAD = 1;
`else
    localparam bit LOOK_AHEAD = 0;
`endif
    // With lookahead, serve repeated reads through the normal tagged probe.
    // Avoid a second late CPU address comparison in the VRAM arbiter.
    wire ram_line_hit = !LOOK_AHEAD && ram_line_valid && ram_line_tag == sys_address[23:5];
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
        // Rotate the lanes between successive 2 MiB banks.
        return {ahead_sector(unused_line[23:8]), unused_line[7:5] ^ unused_line[23:21]};
    endfunction
    // Only the last two aligned lines of a resident block may offer
    // its next sibling. Stay inside the page and avoid a long increment.
    wire [23:5] next_block = {fill_tag[23:12],fill_tag[11:8]+4'd1,3'd0};
    wire [23:5] prefetch_tag = line_active ? {next_high,prefix_tag[9:5]} : next_block;
    wire use_prefetch = line_active || (follow_pending && !sys_valid);
    wire [23:5] next_fill = use_prefetch ? prefetch_tag : sys_address[23:5];
    // Hash the system line in parallel with the speculative address.
    wire [10:0] system_slot = ahead_index(sys_address[23:5]);
    wire [10:0] prefetch_slot = ahead_index(prefetch_tag);
    wire [10:0] local_slot = use_prefetch ? prefetch_slot : system_slot;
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
    wire publish = fill_beat && good_fill && !fault && memory_ready && !fill_error;
    // The local controller and external memory feed different RAM
    // write ports. The same ordered physical beat and all checks are
    // required either way. The port carrying local words also probes
    // and reloads the requested head, so retain that request across
    // a consecutive local beat. Use the existing RELOAD slot on RLAST.
    wire local_fill = LOOK_AHEAD && wram_overlay[0] && (publish || new_head);
    logic read_head;
    wire defer_head = read_head && local_fill;
    assign single_head = (new_head || defer_head) && axi_rlast;
    always_ff @(posedge clk) read_head <= !reset && (new_head || defer_head);
    wire [10:0] probe_index = read_head ? ahead_index(fill_tag) : local_slot;
    wire [7:0] local_lanes = wram_overlay[8:1];
    wire [255:0] effective_wram;
    for (genvar w = 0; w < 8; ++w) begin : effective_word
        assign effective_wram[32*w+:32] = wram_overlay[0] && local_lanes[w] ?
            wram_line[32*w+:32] : axi_rdata[32*w+:32];
    end
    // A WRAM system grant rules out an active line, a fill, earlier
    // scene writes and an audio owner. A simultaneous new line is
    // already a physical store. Decode without the shared word mux.
    wire loader_ram_store = port_empty && memory_ready && loader_valid && loader_write && loader_word[24];
    wire system_ram_store = state == IDLE && memory_ready && !loader_valid && !bin_done && !bin_failed &&
        !drain_prefix && grant_system && sys_ram && |sys_mask;
    wire physical_store = line_take || loader_ram_store || system_ram_store;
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
    // A returning victim uses the other port, so it needs no leg here.
    // System stores already carry their own address. Select the fill,
    // loader or speculative line in parallel with the system hash.
    wire write_target = filling && !independent_line;
    wire write_system = !write_target && !loader_valid && !use_prefetch;
    wire [10:0] other_slot = write_target ? target :
                             loader_valid ? ahead_index(loader_word[23:5]) : prefetch_slot;
    // Each 256-bit line and 13-bit tag leave one bit in the same RAM.
    // Clear that bit once per idle slot. Until every entry is known,
    // service misses normally and suppress hits, including stalled probes.
    logic [10:0] clean_index;
    logic clean_ready, probe_clean;
    // A speculative burst only needs the write port after AR. A held
    // paired request for a different set may read a validated resident
    // line in parallel. Require every possible ordinal of the ongoing
    // burst to be disjoint, including a stalled or malformed tail.
    logic peer_checked;
    logic [23:5] checked_line;
    (* keep = "true" *) wire peer_open = LOOK_AHEAD && fill == WAIT_R && preview &&
        !line_fence && !draining_line && !gather_pending && !gather_failed &&
        sys_valid && sys_ram && !sys_flash && !sys_narrow && sys_read_line &&
        !reset && !loader_valid && !fault && memory_ready && clean_ready && !fill_error;
    // The probe uses the source-qualified alignment. Consumption still
    // checks the current strobes here and the complete address below.
    wire peer_window = peer_open && sys_mask == 0;
    wire check_allowed = peer_open && sys_read_aligned;
    // WAIT_R cannot change fill_tag. Recheck the whole address at
    // acceptance, but the distinct-sector test belongs only on issue.
    // A new demand that arrives during WAIT_R is held by the bridge
    // until acknowledged. Only look up its registered copy. Neither the
    // port enable nor a later hit depends on the new CPU address.
    wire held_other = ahead_sector(sys_held_addr[23:8]) != fill_sector;
    wire check_line = check_allowed && sys_held && held_other && !peer_checked && !local_fill;
    always_ff @(posedge clk) begin
        peer_checked <= check_line;
        if (check_line) checked_line <= sys_held_addr[23:5];
    end
    // Never reserve a miss here. A changed or withdrawn request cannot
    // consume the old result. A hit owns exactly the next four clocks.
    (* keep = "true" *) wire peer_hit = peer_checked && peer_window &&
        ahead_q[269] && ahead_q[268:256] == checked_line[23:11] && (!fill_beat || good_fill);
    assign preview_claim = peer_hit && sys_held && sys_held_addr == {checked_line,5'b0};
`ifdef VERILATOR
    always @(posedge clk) if (!reset) begin
        if (sys_valid && sys_held) assert (sys_held_addr==sys_address);
        if (sys_valid && sys_flash) assert (sys_held);
        if (check_line) assert (sys_valid && sys_held && other_sector);
        if (preview_claim) assert (sys_valid && sys_held && sys_address=={checked_line,5'b0});
        if (peer_checked && !sys_held) assert (!preview_claim);
    end
`endif
    wire fill_read = take_fill || (read_head && !local_fill);
    wire ahead_read = fill_read || check_line;
    wire invalidate = local_word || physical_store;
    wire install = publish || reinstall;
    wire use_slot = install || new_head || invalidate;
    // A peer check requires clean_ready and cannot block the scrub.
    wire clean = !clean_ready && !reset && memory_ready && !fault && !use_slot && !fill_read;
    wire [10:0] ahead_wr_index = use_slot && write_system ? system_slot :
                                 use_slot ? other_slot : clean_index;
`ifdef VERILATOR
    wire ahead_live = probe_clean && ahead_q[269];
`endif
    assign probe_open = fill == PROBE && probe_clean && memory_ready && !fault;
    assign directory_match = ahead_q[269] && ahead_q[268:256] == fill_tag[23:11];
    assign ahead_hit = probe_open && directory_match;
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
    // A qualified local beat cannot coincide with reinstall. The
    // physical input still performs invalidation and the initial scrub.
    wire install_local = reinstall || local_fill;
    wire fill_write = (clean || use_slot) && !install_local;
    wire [10:0] probe_or_victim = reinstall ? evicted : local_fill ? target : probe_index;
    // If calibration falls, an accepted head still delivers its data
    // but remains invalid, just like a cold scrub or a store.
    fes_dreamcast_ahead_ram ahead (
        .clk, .fill_write, .fill_address(ahead_wr_index),
        .fill_data({publish,fill_tag[23:11],axi_rdata}),
        .reinstall(install_local), .probe_or_victim,
        .victim_lanes(reinstall ? 8'hff : local_lanes),
        .victim_data({reinstall || publish,reinstall ? prefix_tag[23:11] : fill_tag[23:11],wram_line}),
        .ahead_read, .ahead_q
    );
`ifdef VERILATOR
    wire [10:0] slot = write_system ? system_slot : other_slot;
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
            assert (!install_local || (!ahead_read && !fill_write &&
                    probe_or_victim == (reinstall ? evicted : slot)));
            if (local_fill) assert (!reinstall && fill_beat && good_fill && slot == target);
            if (defer_head) assert (!new_head && !preview && !ahead_read && !take_fill);
            assert (!(fill == PROBE && use_slot));
            if (take_fill) assert (!use_slot && !clean);
            if (ahead_read && (clean || use_slot)) assert (probe_index != ahead_wr_index);
            if (physical_store) assert (ahead_wr_index == store_slot);
            if (peer_checked)
                assert (ahead_sector(checked_line[23:8]) != ahead_sector(fill_tag[23:8]));
            if (independent_line)
                assert (other_sector && $past(sys_valid && !sys_ready && sys_bundle &&
                        fill == WAIT_R && preview && other_sector) &&
                    physical_store && !fill_beat && !take_fill && !ahead_read &&
                    slot[10:3] != target[10:3] && fill_tag[23:8] != sys_address[23:8] &&
                    !older_pvr && axi_rready && !axi_rvalid && !grant_system && !port_grant);
            if (local_word) assert (ahead_wr_index == local_slot);
            if (publish || new_head) assert (ahead_wr_index == target);
            if (reinstall) begin
                assert (probe_or_victim == evicted && !take_fill && !physical_store && !local_word &&
                        !publish && !line_active && !loader_started && !gather_pending);
                assert (prefix_payload && axi_wdata=={scalar_payload,prefix_data} && (&axi_wstrb));
                assert (wram_line == {scalar_payload,prefix_data});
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
    assign probe_ar = LOOK_AHEAD && fill == PROBE && !preview && !fill_narrow &&
                      !fill_scalar && fill_four && !slot_busy && !ahead_hit &&
                      memory_ready && !fault;
    assign fill_ar = fill == ISSUE || probe_ar;
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset)
        probe_ar |-> !main_ar && !hint_ar && !line_active && !ahead_hit &&
                       !fill_word && axi_arvalid && axi_araddr[24]);
    assert property (@(posedge clk) disable iff (reset)
        probe_ar && !axi_arready |=> fill == ISSUE && axi_arvalid &&
            $stable({axi_araddr,axi_arlen}));
    assert property (@(posedge clk) disable iff (reset)
        probe_ar && axi_arready |=> fill == WAIT_R && !fill_ar);
    assert property (@(posedge clk) disable iff (reset)
        fill == PROBE && ahead_hit |-> !fill_ar);
`endif
    // Broadcast only into the ahead RAM. No system requester has
    // acquired this data. B must still arrive before any write ACK.
    // Use the ordinary probe, retry, and publication path exactly once.
    // Trigger only on a demand hit. Drop the hint if any client is waiting.
    always_ff @(posedge clk) begin
        if (fill == PROBE)
            follow <= ahead_hit && !preview && !fill_scalar &&
                      (|fill_tag[7:6]) && !(&fill_tag[11:8]);
        follow_pending <= LOOK_AHEAD && !reset && fill == DELIVER && (&fill_lane) && follow;
    end
    // A VRAM read with an accepted address can drain while the next
    // WRAM block is probed. Keep both return streams in AXI order and
    // exclude any competing AR, wave, posted write or loader command.
    wire read_overlap = vram_owner && !alongside && (state == READ_REPLY || state == READ_WORD ||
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
    wire fill_shape = sys_ram && !sys_flash && sys_read_aligned &&
        (sys_read_line ? !ram_line_hit : LOOK_AHEAD);
    wire fill_offer = sys_valid && fill_shape;
`ifdef VERILATOR
    always @(posedge clk) if (!reset) begin
        assert (sys_read_aligned == (sys_mask == 0 && sys_address[1:0] == 0 &&
                                     (!sys_read_line || sys_address[4:2] == 0)));
        assert (check_allowed == (peer_window && sys_address[4:0] == 0));
        assert (fill_offer == (sys_valid && sys_ram && !sys_flash &&
            sys_mask == 0 && sys_address[1:0] == 0 &&
            (sys_read_line ? (sys_address[4:2] == 0 && !ram_line_hit) : LOOK_AHEAD)));
    end
`endif
    assign demand_fill = !alongside && !line_fence && !filling && !draining_line && !gather_failed &&
        (LOOK_AHEAD || !slot_busy) && !reset && !fault && memory_ready && !loader_valid &&
        !gather_pending && fill_offer &&
        (video_writing || (state == IDLE && (bin_pending || system_turn)) || (vram_owner &&
          (state == READ_ADDR || state == READ_REPLY || state == READ_WORD || state == DONE || state == SIDE_DRAIN)));
    assign take_fill = start_preview || demand_fill;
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
            if ((side_end && !side_first) || (!side_active && state == READ_REPLY && main_rvalid && axi_rlast))
                older_pvr <= 0;
            case (fill)
                FREE: if (take_fill) begin
                    fill_tag <= next_fill;
                    fill_sector <= ahead_sector(next_fill[23:8]);
                    fill_lane <= four_request ? 3'd3 : 3'd1;
                    fill_error <= 0;
                    older_pvr <= (side_active && !side_end) || side_first || main_ar ||
                                 (state == READ_REPLY && !(axi_rvalid && axi_rlast));
                    ordinal <= origin;
                    past_end <= 0;
                    fill <= LOOK_AHEAD ? PROBE : ISSUE;
                end
                PROBE: if (ahead_hit) begin
                           // PROBE consumed no data. Keep the requested start lane.
                           fill <= preview ? FREE : DELIVER;
                       end
                       else if (!slot_busy) fill <= probe_ar && axi_arready ? WAIT_R : ISSUE;
                ISSUE: if (axi_arready) fill <= WAIT_R;
                WAIT_R: if (fill_beat) begin
                    if (!good_fill) fill_error <= 1;
                    if (terminal) past_end <= 1;
                    else ordinal <= ordinal + 1'b1;
                    if (axi_rlast) begin
                        fill_lane <= dma_four ? 3'd3 : {1'b0,fill_four,!fill_narrow};
                        fill <= preview ? FREE : single_head ? RELOAD : DELIVER;
                    end
                end
                RELOAD: fill <= DELIVER;
                DELIVER: if (fill_scalar || fill_error || &fill_lane) fill <= FREE;
                         else fill_lane <= fill_lane + (fill_four ? 3'd4 : fill_narrow ? 3'd1 : 3'd2);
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
    // With lookahead every fill drops the held line before its tag moves,
    // so a valid line always belongs to the latest fill.
    if (LOOK_AHEAD) begin : demand_output
        // Capture the demand head where the RAM is written, including
        // locally supplied words. A later beat can only install a tail.
        // On hits, capture the checked line on the ownership edge. No
        // asynchronous lane or directory result crosses to the CPU.
        always_ff @(posedge clk) begin
            if (new_head)
                reply_words <= effective_wram;
            else if ((ahead_hit && !preview) || preview_claim)
                reply_words <= ahead_q[255:0];
        end
        assign ram_line = ahead_q[255:0];
`ifdef VERILATOR
        always @(posedge clk) if (!reset) begin
            assert ($onehot0({new_head, ahead_hit && !preview, preview_claim}));
            if (sys_rvalid && (lane_fill || draining_line || return_ram) &&
                !(lane_fill && fill_error))
                assert (reply_words == ram_line);
        end
`endif
        assign ram_line_tag = fill_tag;
    end else begin : demand_latch
        assign reply_words = ram_line;
        logic [23:5] line_tag;
        assign ram_line_tag = line_tag;
        always_ff @(posedge clk)
            if (!reset && (fill_install || ram_reply)) begin
                ram_line <= effective_wram;
                line_tag <= fill_install ? fill_tag : captured_address[23:5];
            end
    end
    always_ff @(posedge clk) begin
        // Only the non-speculative implementation can reuse this latch.
        if (reset || LOOK_AHEAD)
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
    // A resident system word stays in the WRAM line until its reply, so
    // keep its lane rather than a copy of the word.
    logic return_ram;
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
    wire start_burst = (!reset && line_lookup && !fault) || new_demand;
    assign axi_arlen = hint_ar ? 8'd7 : fill_ar ? {5'b0,tail_count} : main_ar ? {5'b0,extra} : 8'b0;
    logic parallel_wait;
    wire reply_store = state == READ_REPLY && main_rvalid;
    wire hold_reply = alongside && !issued && reply_store && axi_rlast;
    wire resume_reply = parallel_wait && issued;
    // Keep ownership through AW and the final W if R finishes first.
    // Every R beat still arrives immediately and passes the normal checks.
    always_ff @(posedge clk) begin
        if (reset || issued) parallel_wait <= 0;
        else if (hold_reply) parallel_wait <= 1;
    end
    wire reply_good = axi_rlast && axi_rresp == 0;
    // Only the demanded beat determines the returned data. A truncated
    // burst before that beat must select the all-ones error response.
    wire head = beat == demand_offset && !overrun;
    wire last_expected = beat == extra;
    wire valid_beat = !overrun && axi_rlast == last_expected && axi_rresp == 0;
    // The directory has a single access slot. Prefer invalidating a
    // committed write over keeping a speculative read beat. Always drain
    // and check the response on the AXI port even when installation loses.
    wire cache_fill = !(alongside && row_invalidate) && vram_owner && cache_ready && memory_ready && !fault && valid_beat;
    always_ff @(posedge clk) begin
        if (reset || state == IDLE || new_demand) begin
            demand_offset <= start_pro ? candidate[7:5] : start_burst && !address[24] ? vram_word[7:5] & TEXTURE_EXTRA : 0;
            extra <= start_pro ? 3'd7 : !start_burst ? 0 : !address[24] ? TEXTURE_EXTRA :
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
    // A waiting pack may take the write channels ahead of a texture R.
// Preserve the texture response and the scene grant through their
// respective completions. No second read or writer can start here.
    wire pass_pack = valid && texture_select && texture_owner && !write &&
        !sent_early && |pvr_mem_pack_mask && wdata[1:0]==0 &&
        wdata[21:7]!=captured_address[22:8] && bin_count < BC'(BIN_DEPTH);
    // An unoccupied VRAM READ_REPLY already satisfies the WRAM
    // arbitration guards. Check competing offers in parallel. Only
    // a speculative fill can begin without a live WRAM request.
    wire join_window = state==READ_REPLY && !reset && !alongside && pass_pack &&
        !axi_rvalid && !proactive && !demand_valid && !probing &&
        side==EMPTY && !row_lookup && !line_fence &&
        !filling && !draining_line && !gather_pending && !gather_failed &&
        vram_owner && !burst && !bin_done && !bin_failed && cache_ready && memory_ready &&
        !loader_valid && !fault && !overrun && !framebuffer_write &&
        beat==0;
    // A reply in the join window has no active line and permits a
    // VRAM read overlap. With a system request only a line or a fill
    // can preempt this packet. Without one, only a follow can do so.
    // Resolve each case locally before the CPU offer arrives.
    (* keep = "true" *) wire join_idle = join_window &&
        !(LOOK_AHEAD && follow_pending && !wave_request && !bin_pending && !slot_busy);
    (* keep = "true" *) wire join_requested = join_window && !line_shape && !fill_shape;
    wire join_read = sys_valid ? join_requested : join_idle;
    wire join_pack = join_read;
    wire word_invalidate = join_read || port_grant && selected_write &&
                           word_address[24:23] == 0 &&
                           (loader_valid || (!grant_wave && !grant_system && valid && !framebuffer_write));
    // A PVR row has no locally buffered WRAM data. Keep the
    // lookahead return and spill hazard logic off cache invalidation.
    wire row_word = packet_send && (burst || isp_active) && w_pending;
    wire row_invalidate = row_word && wram_row_ready;
`ifdef VERILATOR
    always_ff @(posedge clk) if (!reset && row_word) begin
        assert (!line_active && !axi_awaddr[24]);
        assert (axi_wready == wram_row_ready);
    end
`endif
    // Ordinary writes (including loader aliases) are observed before AXI
    // launch; framebuffer rows report each accepted physical beat.
    always_ff @(posedge clk) begin
        region_snoop <= !reset && (word_invalidate || row_invalidate);
        // An invalidation already selects its own line for the directory.
        if (word_invalidate || row_invalidate)
            region_snoop_line <= ordinary_line;
    end
    // Keep the cached demand available if R finishes before the
    // independent ISP write and calibration restarts while AW or W wait.
    // Once the demand is sampled the scrub no longer conflicts with it.
    wire keep_reply = state == READ_REPLY && head_cached && !sent_early;
    wire scrub_write = !reset && memory_ready && !cache_ready && !reply_store && !reply_fetch && !keep_reply;
`ifdef VERILATOR
    wire line_store = side_write || (reply_store && valid_beat && (head || cache_fill)) || scrub_write || (cache_ready && (word_invalidate || row_invalidate));
`endif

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
    wire [22:5] data_line =
        side_write ? {hint_tag[22:8],side_beat} :
        row_invalidate ? {row_group[21:6],send_beat} :
        reply_store || reply_fetch ? {captured_address[22:8],reply_store ? first_index+beat : captured_address[7:5]} :
        loader_line_write ? loader_word[22:5] : vram_word[22:5];
    wire [22:5] ordinary_line = join_read ? wdata[21:4] : data_line;
    // A row retains write ownership throughout the lookup. No new
    // transaction is issued. An older response or invalidation always
    // has first use of RAM. Only a resident, validated line can reply.
    // A framebuffer demand excludes the loader, word writes and the
    // scrub. A read state can probe only without an AXI response.
    wire row_probe = row_demand && !row_match && !row_lookup && !side_write && !row_invalidate && !reply_fetch &&
        ((state==READ_REPLY || state==SIDE_DRAIN) && !axi_rvalid && sent_early && !demand_valid ||
         state==ROW_START || (state==WRITE_BEAT && burst));
    always_ff @(posedge clk) begin
        row_lookup <= row_probe;
        prior_scene <= row_scene;
    end
    wire row_still = row_lookup && row_demand && prior_scene==row_scene;
    wire row_hit = row_still && video_q[265] &&
        video_q[264:256]==hint_address[22:14];
    // The renderer consumes this reply only for a demand read alongside
    // a framebuffer write. Keep speculative acceptance local so that
    // its pending-write checks cannot block the renderer's next word.
    assign hint_taken = row_hit || row_match;
`ifdef VERILATOR
    always @(posedge clk) if (!reset) begin
        assert (!hint_taken || framebuffer_write);
        assert (!take_speculation || !framebuffer_write);
        assert (!fresh_hint || !hint_taken);
    end
`endif
    wire row_issue = row_still && !row_scene && !row_hit &&
        state==READ_REPLY && side==EMPTY && !filling && !take_fill && !axi_rvalid &&
        (texture_owner || scene_owner) && !hint_main_block;
    wire use_hint = row_probe || start_pro || test_chase || try_hint;
    // A row carries its own address. Only the scene chase can use this
    // slot without a saved or offered hint. Prepare it before arbitration.
    wire [22:5] choice = row_probe ? hint_address[22:5] : (live_hint || offered) ? candidate :
                         {captured_address[22:12],captured_address[11:8]+4'd1,3'b0};
    wire [22:5] physical_line = use_hint ? choice : ordinary_line;
    // Hash both ordinary addresses before the join decision. The
    // data bank never accepts a joined pack. Only its directory does.
    (* keep = "true" *) wire [10:0] ordinary_slot = line_slot(data_line);
    (* keep = "true" *) wire [10:0] pack_slot = line_slot(wdata[21:4]);
    wire [10:0] set_index = scrub_write ? scrub_index :
                            use_hint ? line_slot(choice) :
                            join_read ? pack_slot : ordinary_slot;
    wire [8:0] phys_tag = physical_line[22:14];
    wire allocate = side_write || (reply_store && cache_fill);
    wire snoop = cache_ready && (word_invalidate || row_invalidate);
    wire other_lookup = row_probe || start_pro || line_lookup || try_hint || test_chase;
    wire lookup = other_lookup || probe || (reply_fetch && reply_cached);
    (* ramstyle = "M20K, no_rw_check" *) logic [7:0] directory_ram [0:2047];
    logic [7:0] ram_set, bypass_set;
    logic [10:0] set_d;
    logic [8:0] phys_tag_d;
    logic scrub_write_d, snoop_d, allocate_d, lookup_d, forward_set;
`ifdef VERILATOR
    logic [255:0] fill_data_d;
    logic save_head_d;
`endif
    wire save_head = reply_store && valid_beat && head && !cache_fill;
    // An uncached nonterminal demand may outlive other fills. Borrow
    // its normal data slot until the end of the burst. A simultaneous
    // row write retains the directory port and its snoop. No other
    // demand is consumed until reply_fetch invalidates this slot.
    wire borrow = save_head && vram_owner && !axi_rlast && !sent_early;
    wire [10:0] demand_slot = line_slot(captured_address[22:5]);
    always_ff @(posedge clk) begin
        if (reset || reply_fetch) borrowed <= 0;
        else if (borrow) borrowed <= 1;
    end
    wire discard_slot = borrowed && reply_fetch;
    // Uncached WRAM inspections (the stopped host) do not pass through
    // the ahead table.  Keep only their requested scalar, so the raw
    // VRAM broker remains independent of all 256 local data bits.
    // The non-prefetch adapter can stream later words from its
    // merged reply. Preserve that route even if lane zero is clean.
    wire scalar_overlay = save_head && wram_overlay[0] &&
                          (!LOOK_AHEAD || local_lanes[captured_address[4:2]]);
    logic resident_reply;
    always_ff @(posedge clk) begin
        if (reset || state != READ_REPLY) resident_reply <= 0;
        else if (reply_store && head) resident_reply <= scalar_overlay;
    end
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset)
        LOOK_AHEAD && save_head && wram_overlay[0] |-> !stream_line);
    assert property (@(posedge clk) disable iff (reset)
        scalar_overlay |-> !vram_owner && !programming && captured_address[24] &&
                            axi_rlast && !hold_reply && (loader_owner || system_owner));
    assert property (@(posedge clk) disable iff (reset)
        resident_reply |-> state == READ_WORD && !reply_error && !programming);
`endif
    wire [7:0] current_set = forward_set ? bypass_set : ram_set;
    wire tag_match = current_set == {1'b1,phys_tag_d[8:2]};
    // A write invalidates only its physical line. A different tag in
    // this slot remains valid. Forward every update, including clears,
    // so a same-slot snoop compares the most recently installed tag.
    wire update = scrub_write_d || (snoop_d && tag_match) || allocate_d;
    wire [7:0] next_set = {allocate_d,phys_tag_d[8:2]};

    // WRAM arbitration can withdraw a hint late. Compare both possible
    // addresses before selection. Scrubbing overrides only the RAM index.
    wire hint_slot_match = line_slot(choice) == set_d;
    (* keep = "true" *) wire pack_slot_match = pack_slot == set_d;
    (* keep = "true" *) wire ordinary_slot_match = ordinary_slot == set_d;
    wire same_slot = scrub_write ? scrub_index == set_d :
                     use_hint ? hint_slot_match :
                     join_read ? pack_slot_match : ordinary_slot_match;
`ifdef VERILATOR
    always @(posedge clk) begin
        assert (join_read == (join_window && !line_offer && !fill_offer && !start_preview));
        assert (set_index == (scrub_write ? scrub_index : line_slot(physical_line)));
        assert (same_slot == (set_index == set_d));
    end
    wire same_tag = use_hint ? choice[22:14] == phys_tag_d :
                               ordinary_line[22:14] == phys_tag_d;
`endif
    always_ff @(posedge clk) begin
        ram_set <= directory_ram[set_index];
        if (update) directory_ram[set_d] <= next_set;
        forward_set <= update && same_slot;
        bypass_set <= next_set;
        set_d <= set_index;
        phys_tag_d <= phys_tag;
        scrub_write_d <= !reset && (scrub_write || discard_slot);
        snoop_d <= !reset && snoop;
        allocate_d <= !reset && allocate;
        lookup_d <= !reset && lookup;
`ifdef VERILATOR
        save_head_d <= save_head;
        if (allocate || save_head) fill_data_d <= axi_rdata;
`endif
    end

    // Keep the lookup result stable until the requester releases it.
    wire fetch = (lookup || reply_fetch) && !allocate && !(reply_store && valid_beat && head);
    // A repeat probe holds the address. The bank contains that word
    // already, and no response can write it between adjacent probes.
    // Promotion and demand arbitration still control the tag and reply.
    wire bank_fetch = (other_lookup || reply_fetch || (!probing && probe_window)) &&
        !allocate && !(reply_store && valid_beat && head);
    // The address normally follows the tag. A coincident row snoop
    // uses the tag port on its own physical row. The validated demand
    // goes to a different address, even when both sets alias.
    // A joined packet uses only the directory port. Its late admission
    // must not steer the data bank address during the same clock.
    wire select_hint = row_probe || start_pro || (!hint_veto && plan_hint);
    // Keep the fill veto off the hash and ordinary address arbitration.
    wire [10:0] bank_slot = alongside && row_invalidate ? demand_slot :
                            scrub_write ? scrub_index : select_hint ? line_slot(choice) : ordinary_slot;
    (* ramstyle = "M20K, no_rw_check" *) logic [255:0] lines [0:2047];
    logic [255:0] bank_q, written_q;
    // Record a failed uncached reply beside the forwarding selection.
    // The full line input then only needs the AXI data and its enable.
    logic forward_q, written_error;
    always_ff @(posedge clk) begin
        if (allocate || borrow) lines[bank_slot] <= axi_rdata;
        if (bank_fetch) bank_q <= lines[bank_slot];
        if (allocate || save_head) written_q <= axi_rdata;
        if (reply_fetch && !reply_cached && reply_error) written_error <= 1;
        else if (allocate || save_head) written_error <= 0;
        if (allocate || fetch)
            forward_q <= allocate || (reply_fetch && !reply_cached && !borrowed);
    end
    assign read_line = forward_q ? (written_q | {256{written_error}}) : bank_q;
    wire [9:0] tag_hit = {lookup_d && tag_match,phys_tag_d};
`ifdef VERILATOR
    // Verify that each reused slot is unreadable until a normal install,
    // even if reset or a calibration loss interrupts the original burst.
    bit [2047:0] scratch;
    always_ff @(posedge clk) begin
        if (allocate) scratch[bank_slot] <= 0;
        if (borrow) scratch[bank_slot] <= 1;
        if (!reset) begin
            assert (!(fetch && (allocate || save_head)));
            if (chase_scene) assert (!try_hint);
            if (join_read) assert (!(allocate || fetch || borrow));
            if (allocate || fetch) assert (bank_slot==set_index);
            if (borrow) assert (bank_slot==demand_slot && !allocate && !borrowed);
            if (borrowed) begin
                assert (vram_owner && !sent_early && !new_demand);
                assert (state==READ_REPLY || (state==READ_WORD && reply_fetch));
                assert (!row_hit && !probe_hit && !fast_hit && !lookup);
                if (allocate) assert (bank_slot!=demand_slot);
            end
            if (discard_slot) assert (set_index==demand_slot && fetch &&
                !snoop && !reply_error && !reply_cached && !scrub_write);
            if (tag_hit[9] && cache_ready) assert (!scratch[set_d]);
        end
    end
`endif
    logic fresh;
    logic [9:0] saved_tag_hit;
    always_ff @(posedge clk) begin
        fresh <= fetch;
        if (fresh) saved_tag_hit <= tag_hit;
    end
`ifdef VERILATOR
    // Verification only. Keep the forwarding implementation as an
    // independent payload check, using the same set and tag decisions.
    // A fetched lookup cannot select a side write, tag scrub or
    // invalidation. Compare each remaining address directly, in the
    // same priority order as physical_line, for the wide data enable.
    wire saved_slot_match = (try_hint || row_probe) ? hint_slot_match :
                 reply_store ? (line_slot({captured_address[22:8],first_index+beat})==set_d) :
                 reply_fetch ? (line_slot(captured_address[22:5])==set_d) :
                 (line_slot(vram_word[22:5])==set_d);
    logic [255:0] check_lines [0:2047];
    logic [255:0] selected_bank;
    logic [255:0] saved_beat;
    logic bypass_line, uncached, bad_reply;
    always_ff @(posedge clk) begin
        if (allocate_d) check_lines[set_d] <= fill_data_d;
        if (fetch) selected_bank <= check_lines[set_index];
    end
    always_ff @(posedge clk) begin
        if (fetch) begin
            uncached <= reply_fetch && !reply_cached;
            bad_reply <= reply_fetch && !reply_cached && reply_error;
            bypass_line <= allocate_d && same_slot && same_tag;
        end
        if (save_head_d || (fetch && allocate_d && saved_slot_match && lookup))
            saved_beat <= fill_data_d;
    end
`endif
    assign video_q[265:256] = fresh ? tag_hit : saved_tag_hit;
    logic extra_scene, extra_texture;
    always_ff @(posedge clk) begin
        extra_scene <= !reset && ((reply_store && cache_fill && scene_owner && !head) ||
                                  (side_write && scene_hint));
        extra_texture <= !reset && ((reply_store && cache_fill && texture_owner && (!head || proactive)) ||
                                    (side_write && !scene_hint));
        if (allocate) region_line_tag <= {captured_address[2],physical_line};
    end
    assign region_offer = extra_scene && sent_early && !probe_hit && !demand_valid;
    assign texture_offer = extra_texture && !probe_hit && !demand_valid && (state != READ_WORD) &&
                           !(state == DONE && vram_owner && !sent_early);
    // Matching siblings already own the return path. Allow their
    // validated data to complete the independent held demand.
    wire row_match = row_demand && texture_offer && region_line_tag[21:4]==hint_address[22:5];
`ifdef VERILATOR
    wire return_data = demand_valid || region_offer || texture_offer;
    assert property (@(posedge clk) disable iff(reset) texture_offer |->
        !ready && !programming && allocate_d && !region_snoop && !region_offer);
`endif
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff(reset) region_offer |->
        !ready && !programming && allocate_d && (state inside {READ_REPLY,IDLE,SIDE_DRAIN}) &&
        scene_owner && !region_snoop);
    wire use_error = !return_data && bad_reply;
    wire use_saved = !return_data && !bad_reply && (uncached || bypass_line);
    wire use_ram = !return_data && !bad_reply && !uncached && !bypass_line;
    assert property (@(posedge clk) disable iff(reset)
        allocate_d |-> !snoop_d && !scrub_write_d);
    assert property (@(posedge clk) disable iff(reset)
        allocate |-> !snoop && !lookup && !scrub_write);
    assert property (@(posedge clk) disable iff(reset)
        reply_fetch && reply_cached && cache_ready |=> tag_match);
    wire [1:0] response = {use_ram || use_error, use_error || (use_saved && !save_head_d)};
    wire [255:0] previous_line = response[1] ? (response[0] ? '1 : selected_bank) :
                                     (response[0] ? saved_beat : fill_data_d);
    // return_line is retained past a read. A completed write may see it
    // high even though that transfer does not consume any response data.
    // Bind this exception to a real accepted WRITE_REPLY and independently
    // check every output that can be consumed on the resulting DONE cycle.
    logic checked_write;
    int checked_writes;
    always_ff @(posedge clk) checked_write <= !reset && state == WRITE_REPLY &&
                                                axi_bvalid && axi_bready;
    always @(posedge clk) if (!reset) begin
        if (checked_write && state == DONE) begin
            assert (!single_rvalid && !stream_taken && !return_data &&
                    !row_hit && !fast_hit && !probe_hit);
            assert (!(vram_owner && ready && valid && !write));
            assert (!(wave_owner && wave_bus_ready && wave_valid && !wave_write));
            assert (!(loader_owner && loader_ready && loader_valid && !loader_write));
            assert (!(system_owner && sys_ready && sys_valid && sys_mask == 0));
            if (return_line && read_line != previous_line) begin
                if (checked_writes < 4)
                    $display("VLINE_WRITE %0t pvr=%0d wave=%0d loader=%0d system=%0d valid=%0d write=%0d ready=%0d mask=%x",
                             $time,vram_owner,wave_owner,loader_owner,system_owner,valid,write,ready,sys_mask);
                checked_writes <= checked_writes + 1;
            end
        end
        assert($onehot({use_error,use_saved,return_data,use_ram}));
        assert(previous_line == (return_data ? fill_data_d : bad_reply ? '1 :
                (uncached || bypass_line) ? (save_head_d ? fill_data_d : saved_beat) : selected_bank));
        if (return_data || row_hit || fast_hit || probe_hit ||
            (state == READ_WORD && programming && !reply_fetch) ||
            (((state == DONE && !checked_write) || single_rvalid) && return_line && !stream_taken) ||
            (valid && !write && ready && texture_select))
            assert (read_line == previous_line) else
                $fatal(1,"VLINE_DATA %0t state=%d owner=%b valid=%d write=%d ready=%d mask=%x flags=%b slot=%x",
                       $time,state,{vram_owner,wave_owner,loader_owner,system_owner},
                       valid,write,ready,sys_mask,
                       {checked_write,return_line,single_rvalid,stream_taken,return_data,
                        row_hit,fast_hit,probe_hit,uncached,bad_reply,bypass_line,allocate_d,fresh},set_d);
        assert (!(save_head_d && (allocate_d || return_data)));
        assert (!(save_head && allocate));
    end
    assert property (@(posedge clk) disable iff(reset) demand_valid |-> allocate_d);
`endif
    // The existing LPDDR4 reply row and authoritative RAM line stay held
    // while DONE streams. No other owner can change either cached payload.
    wire scene_reply = scene_owner && (fast_hit || demand_valid);
    wire peer_word = row_scene && (row_hit || row_match);
    wire [2:0] reply_lane = peer_word ? hint_address[4:2] : probe_hit ? vram_word[4:2] : scene_reply ? captured_address[4:2] :
                            stream_reply ? stream_lane : return_lane;
    // Flash programming consumes the read-modify-write word in READ_WORD,
    // before DONE presents an ordinary scalar return.
    wire program_word = state == READ_WORD && programming;
    wire [2:0] line_lane = program_word ? captured_address[4:2] : reply_lane;
    wire [31:0] line_word = read_line[{line_lane, 5'b0}+:32];
    // Only a system reply can come from the WRAM line. It joins at sys_rdata.
    assign rdata = (peer_word || probe_hit || scene_reply || return_line) ? line_word : direct_rdata;
    assign video_hit = vram_owner && lookup_issued && cache_ready && memory_ready &&
                       video_q[265] && video_q[264:256] == captured_address[22:14];

    always_ff @(posedge clk) begin
        if (reset) begin
            lookup_issued <= 0;
            reply_fetch <= 0;
        end else begin
            // The tag qualifies only the first READ_ADDR cycle. Once a miss
            // has driven ARVALID, a completed rescrub must not revive its hit.
            lookup_issued <= start_pro || line_lookup;
            if (resume_reply || (reply_store && axi_rlast && !sent_early && !grab && !hold_reply)) begin
                reply_fetch <= 1;
                reply_cached <= head && !resume_reply ? cache_fill : head_cached;
                reply_error <= head && !resume_reply ? !valid_beat : head_bad;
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
    // The erase phase can prepare its bus payload before command validation.
    // Only the accepted command may start a transfer.
    wire prepare_erase = start_flash && erase_byte;
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset)
        start_flash && erase_byte |-> !flash_program && first_line[2:0] == 0);
    assert property (@(posedge clk) disable iff (reset)
        start_flash && erase_byte && !flash_erase |=> state == DONE && !erasing &&
            !aw_pending && !w_pending);
`endif
    wire start_prefix = state == IDLE && !take_fill && allow_main && !(draining_line && loader_valid) &&
                        memory_ready && drain_prefix;
    wire program_store = state == READ_WORD && programming && !fault && !reply_fetch;
    wire send_next = packet_send && axi_wready && w_pending && !axi_wlast;
    // The packed start is always a VRAM write. Neither the system
    // data selector nor flash and serial-prefix checks qualify it.
    wire start_pvr = pvr_port && !demand_fill;
    wire begin_pack = join_read || start_pvr && pack_grant && !framebuffer_write && vram_aligned;
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset)
        begin_pack |-> pvr_mem_pack_next == 0 && pack_index == pack_first);
    assert property (@(posedge clk) disable iff (reset)
        send_next && isp_active |-> pack_index != 0 && pvr_mem_pack_next == pack_index &&
            pack_index > send_beat);
`endif
    wire set_send_beat = !reset && (begin_pack || state == ROW_START || send_next);
    wire [1:0] beat_value = state == ROW_START ? first_beat :
                            packet_send ? next_pack : pack_first;
    // Look ahead through an accepted W beat, holding the current
    // index on stalls. A newly admitted packet starts at pack_first.
    wire [1:0] pack_last = join_pack ? wdata[5:4] : address[5:4];
    // Compute both candidate read addresses before arbitrating a pack.
    wire [1:0] start_prefetch = pack_first == pack_last ? 2'd0 : pack_first + 2'd1;
    wire [1:0] upcoming = send_next ? next_pack : send_beat;
    wire [1:0] run_prefetch = packet_send && isp_active && upcoming != last_beat ?
                              upcoming + 2'd1 : 2'd0;
    assign pvr_mem_pack_prefetch = reset ? 2'd0 : begin_pack ? start_prefetch : run_prefetch;
    always_ff @(posedge clk) begin
        if (set_send_beat) send_beat <= beat_value;
    end
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset)
        !$past(reset) |-> pvr_mem_pack_next == $past(pvr_mem_pack_prefetch));
`endif
    `ifdef VERILATOR
    int unsigned joined_packs, joined_beats, skipped_cache, writes_first, reads_first;
    always_ff @(posedge clk) if (!reset) begin
        if (join_pack) begin
            joined_packs<=joined_packs+1;
            assert (!snoop_d || !lookup_d);
            assert (texture_select && pass_pack && word_invalidate && !use_hint && state!=IDLE);
        end
        if (alongside) begin
            assert (bin_launch && !sent_early && !line_fence &&
                   !line_take && !take_fill && !filling && side==EMPTY &&
                   !prefix_payload && valid && !write && !framebuffer_write &&
                   texture_select && !ready && !demand_valid && !probe_hit);
            if(parallel_wait) assert(!reply_store && !grab);
            if(overrun && !parallel_wait) assert (fault && last_expected && !cache_fill && !valid_beat && !save_head);
            assert (captured_address[22:8]!=row_group[21:7]);
            if (axi_awvalid) assert(axi_awaddr=={2'b0,row_group[21:6],first_beat,5'b0});
            if (row_invalidate) begin
                joined_beats<=joined_beats+1;
                if(reply_store) skipped_cache<=skipped_cache+1;
                assert(snoop==cache_ready && !allocate && !use_hint && (!save_head || (reply_store && head && valid_beat)) &&
                       !cache_fill &&
                       physical_line=={row_group[21:6],send_beat});
            end
            if (issued && !parallel_wait) writes_first<=writes_first+1;
            else if(reply_store && axi_rlast) reads_first<=reads_first+1;
        end
    end
    final $display("BIN_READ_OVERLAP %d %d %d %d %d",joined_packs,joined_beats,skipped_cache,writes_first,reads_first);
`endif
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset)
        alongside && row_invalidate |=>
            region_snoop && region_snoop_line==$past({row_group[21:6],send_beat}));
    assert property (@(posedge clk) disable iff (reset)
        alongside && !cache_ready |-> !snoop && !cache_fill && !allocate);
    assert property (@(posedge clk) disable iff (reset)
        alongside && reply_store && axi_rlast && scene_owner && cache_fill |=>
            !region_offer && !region_snoop && allocate_d);
    assert property (@(posedge clk) disable iff (reset)
        alongside && reply_store && !valid_beat |=> fault);
`endif
    wire load_row = state == ROW_START || (send_next && !isp_active);
    wire load_video = join_pack || (start_store && !gather_word) || state == ROW_START || send_next;
    // A line takes the payload independently of the main port. The
    // main-port comparisons can run before that selection is known.
    wire scalar_ram = sys_flash ? (sys_store && (flash_program || flash_erase)) : store_ram;
    wire scalar_write = loader_valid ? loader_write :
                        grant_wave ? wave_write : grant_system ? scalar_ram : store_vram;
    wire load_scalar = line_take || program_store ||
                       (port_free && !take_fill && (drain_prefix || scalar_write));
    wire load_mask = join_pack || line_take || start_prefix || start_store || prepare_erase ||
                     (start_flash && flash_program) || state == ROW_START || send_next;
    wire [1:0] row_index_out = state == ROW_START ? first_beat : next_pack;
    // The existing enables already require acceptance. Resolve the D
    // inputs directly from the requested transfer, keeping the full
    // grant and error checks off the late data selectors.
    wire use_prefix = state == IDLE && drain_prefix;
    // An invalid command goes straight to DONE with no AXI write.
    // A valid erase always supplies a full mask and a page address.
    wire use_erase = flash_target && erase_byte;
    wire full_mask = !join_pack && !send_next && (use_erase || (gather_word && !sys_flash));
    // Each packed lane or victim lane occupies one complete word. Share
    // these selects across its four strobes and evaluate individual byte
    // enables only for clipped rows and scalar stores.
    wire [15:0] row_bytes = clip_bytes(row_index_out);
    wire [7:0] spread_mask = isp_words(pack_index);
    wire [1:0] row_banks = {load_row && row_group[22],load_row && !row_group[22]};
    wire mask_prefix = !load_row && use_prefix;
    wire mask_line = !load_row && !use_prefix && line_take;
    // Form the normal mask while the port arbitrates. The late
    // WRAM grant then selects just the requested line or word.
    wire ordinary_mask = !load_row && !use_prefix;
    wire mask_packed = ordinary_mask && !full_mask && (send_next || pack_grant || join_pack);
    wire mask_scalar = ordinary_mask && !full_mask && !(send_next || pack_grant || join_pack);
    wire [7:0] extended_prefix = {1'b0,prefix_words};
    wire [31:0] strobes;
    for (genvar i=0; i<8; ++i) begin : word_strobes
        wire whole = (mask_prefix && extended_prefix[i]) ||
                     (ordinary_mask && full_mask) || (mask_packed && spread_mask[i]);
        wire line_byte = sys_bundle || sys_address[4:2] == 3'(i);
        wire scalar = mask_scalar && word_address[4:2] == 3'(i);
        for (genvar b=0; b<4; ++b) begin : byte_strobes
            (* keep = "true" *) wire other_byte = whole || (scalar && selected_mask[b]) ||
                                                (row_banks[i%2] && row_bytes[4*(i/2)+b]);
            assign strobes[4*i+b] = mask_line ? line_byte : other_byte;
        end
    end
    // Only a line handoff uses the CPU victim. The line and video
    // enables are exclusive. Use the line handoff directly so general
    // port arbitration does not drive both data muxes on a store.
    wire [127:0] victim_lanes = {sys_victim[223:192],sys_victim[159:128],
                                 sys_victim[95:64],sys_victim[31:0]};
    (* keep = "true" *) wire [127:0] pack_or_victim =
        line_take ? victim_lanes : pack_payload;
    (* keep = "true" *) wire [127:0] video_input =
        load_row ? framebuffer_row_beat : pack_or_victim;
    always_ff @(posedge clk) begin
        if (!reset && (load_video || line_take))
            video_payload <= video_input;
        if (!reset && load_scalar)
            scalar_payload <= program_store ? scalar_payload & rdata :
                              use_prefix ? '0 : use_erase ? '1 : selected_data;
        if (!reset && load_mask)
            axi_wstrb <= strobes;
    end

`ifdef VERILATOR
    logic [127:0] video_check;
    logic [223:0] victim_check;
    always_ff @(posedge clk) if (!reset) begin
        if (line_take) victim_check <= sys_victim;
        if (load_video) video_check <= load_row ? framebuffer_row_beat : pack_payload;
        if (line_take || line_active || line_done) assert (!load_video);
        if (axi_wvalid && !prefix_payload && (isp_active || burst))
            assert (video_payload == video_check);
        if ((line_active && victim_transfer) || reinstall)
            assert (prefix_data == victim_check);
    end
`endif

    // The row and packet requests allocate their address only on a
    // grant. Select the payload from the current state before the grant.
    // The snoop advances within a group of 32. Only a split response
    // can carry from that group into the next page.
    wire row_load = begin_pack || (start_pvr && row_grant);
    // Lanes and row_group are one address. They sample on the same
    // renderer grants. Only row_group steps within a packet.
    wire row_step = state == WRITE_BEAT && send_next && burst && (&send_beat);
    wire row_split_step = state == WRITE_REPLY && axi_bvalid && burst && split_row;
    wire [4:0] start_first_lane = row_split_step ? 5'b0 :
        begin_pack ? {pack_first,3'b0} : address[5:1];
    wire [4:0] start_last_lane = begin_pack ? {pack_last,3'b0} :
        !row_split_step && row_split ? 5'd31 : framebuffer_last_lane;
    always_ff @(posedge clk)
        if (!reset && (row_load || row_split_step)) begin
            first_lane <= start_first_lane;
            last_lane <= start_last_lane;
        end
`ifdef VERILATOR
    wire previous_lane_grant = state == IDLE && !start_pro && !take_fill &&
        allow_main && !(draining_line && loader_valid) &&
        !(memory_ready && drain_prefix) && main_request;
    wire previous_row = previous_lane_grant && row_grant;
    wire previous_pack = previous_lane_grant && !row_grant &&
        !(flash_target && selected_write) && !(flash_target && flash_id) &&
        !bad_address && !gather_word && selected_write && pack_grant;
    always @(posedge clk) if (!reset) begin
        assert (begin_pack == (join_pack || previous_pack));
        assert (row_load == (join_pack || previous_pack || previous_row));
        if (previous_row)
            assert ({start_first_lane,start_last_lane} ==
                {address[5:1],row_split ? 5'd31 : framebuffer_last_lane});
        if (previous_pack)
            assert ({start_first_lane,start_last_lane} ==
                {pack_first,3'b0,address[5:4],3'b0});
        if (join_pack)
            assert ({start_first_lane,start_last_lane} ==
                {pack_first,3'b0,wdata[5:4],3'b0});
        if (row_split_step)
            assert ({start_first_lane,start_last_lane} ==
                {5'd0,framebuffer_last_lane});
    end
`endif
    wire [22:6] step_group = row_group + 1'b1;
    wire [22:6] next_group = state == IDLE ? address[22:6] :
                             state == READ_REPLY ? wdata[22:6] : step_group;
    always_ff @(posedge clk) begin
        if (!reset && (row_load || row_step || row_split_step)) row_group[10:6] <= next_group[10:6];
        if (!reset && (row_load || row_split_step)) row_group[22:11] <= next_group[22:11];
    end

    // A resident word arrives in READ_REPLY. IDLE only makes constants.
    wire [255:0] scalar_line = LOOK_AHEAD ? wram_line : effective_wram;
    wire [31:0] direct_word = state == READ_REPLY ? scalar_line[{captured_address[4:2],5'b0}+:32] :
                              flash_target && flash_id ?
                                  {8'h00, 7'b0, sys_held_addr[16:13] == 4'hd, 16'hb004} : '1;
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
            return_ram <= 0;
        end else begin
            if ((bin_response || line_b) && axi_bresp != 0) fault <= 1;
            // A prefix drain or line grant can bypass main_request.
            // Never reuse a previous NOR command on that new transfer.
            if (state == IDLE) begin
                // The last reply is sampled by this edge. Prepare the next:
                // a flash program reads its old word, a system read may hit
                // the WRAM line, and READ_WORD settles every other read.
                return_line <= flash_target && flash_program;
                return_ram <= !(flash_target && flash_id) && !bad_address;
                return_lane <= sys_address[4:2];
                programming <= 0;
                erasing <= 0;
                bin_launch <= port_grant && !grant_system && !grant_wave && !loader_valid &&
                              valid && bin_select && write && !framebuffer_write &&
                              address[28:23] == 6'h0a && address[1:0] == 0;
            end
            if (state == IDLE || state == READ_REPLY) direct_rdata <= direct_word;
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
            if (join_pack) begin
                bin_launch <= 1;
                isp_active <= 1;
                aw_pending <= 1;
                w_pending <= 1;
                prefix_payload <= 0;
            end else if (alongside) begin
                if (axi_awready) aw_pending <= 0;
                if (axi_wready && w_pending && axi_wlast) w_pending <= 0;
                if (issued) begin
                    isp_active <= 0;
                    bin_launch <= 0;
                end
            end
            case (state)
                IDLE: if(start_pro) begin
                    captured_address <= {2'b0,candidate,3'b0};
                    vram_owner <= 1;
                    system_owner <= 0;
                    loader_owner <= 0;
                    wave_owner <= 0;
                    state <= READ_ADDR;
                end else if (take_fill) begin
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
                        split_row <= row_split;
                        state <= ROW_START;
                    end else if (flash_target && selected_write) begin
                        // Align the erase address while checking the opcode and
                        // sector protection. Rejecting a command leaves its
                        // address and byte enables idle until the next transfer.
                        captured_address[24:17] <= word_address[24:17];
                        captured_address[16:5] <= erase_byte ? first_line : word_address[16:5];
                        captured_address[4:2] <= erase_byte ? 3'b000 : word_address[4:2];
                        state <= DONE;
                        if (flash_program) begin
                            // The payload register holds the new byte during
                            // the read. READ_WORD then merges the old word.
                            programming <= 1;
                            state <= READ_ADDR;
                        end else if (flash_erase) begin
                            erasing <= 1;
                            erase_end <= last_line;
                            aw_pending <= 1;
                            w_pending <= 1;
                            state <= WRITE_BEAT;
                        end
                    end else if ((flash_target && flash_id) || bad_address) begin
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
                                captured_address <= {2'b0,address[21:6],pack_first,3'b0};
                            end
                            aw_pending <= 1;
                            w_pending <= 1;
                            state <= WRITE_BEAT;
                        end else if (!loader_valid && grant_system && sys_ram && ram_line_hit) begin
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
                    // captured_address holds AW even if W beats go
                    // first. Advance only the accepted-beat snoop slot.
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
                            trim_start <= 0;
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
                READ_ADDR: if (fast_hit || (proactive && video_hit)) state <= IDLE;
                else if (video_hit)
                    state <= READ_WORD;
                else if (axi_arready)
                    state <= READ_REPLY;
                READ_REPLY: if (resume_reply) state <= READ_WORD;
                else if (main_rvalid) begin
                    if (!valid_beat)
                        fault <= 1;
                    // Critical data already has its own registered return.
                    // Keep the side owner until its own last beat.
                    if (axi_rlast) begin
                        if (hold_reply) state <= READ_REPLY;
                        else if (sent_early) state <= side_active ? SIDE_DRAIN : IDLE;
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
                        return_line <= !resident_reply;
                        return_ram <= 0;
                        state <= DONE;
                    end
                end
                DONE: begin
                    if (stream_line && !return_line) return_ram <= 1;
                    if (detach || !stream_line || (stream_taken && stream_lane == 3'd7))
                        state <= side_active && !side_end ? SIDE_DRAIN : IDLE;
                end
                SIDE_DRAIN: if (side_end) state <= IDLE;
                else if (new_demand) begin
                    captured_address <= {2'b0,vram_word};
                    state <= READ_ADDR;
                end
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
    wire wm_grant = !reset && wm_offer && (preview_claim || line_take || (take_fill && !start_preview) || (port_grant && !loader_valid && grant_system));
    wire wm_local = local_word && wm_offer;
    wire wm_aw = wm_active && !video_writing && axi_awvalid && axi_awready;
    wire wm_ar = wm_active && !wm_write && (fill_ar || (!filling && !draining_line)) && axi_arvalid && axi_arready;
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
        LOOK_AHEAD && port_grant && grant_system && !loader_valid && !fault &&
        !gather_pending && !alongside && sys_ram && !sys_flash &&
        sys_mask == 0 && sys_address[1:0] == 0 &&
        (!sys_read_line || sys_address[4:2] == 0) |-> take_fill);
    assert property (@(posedge clk) disable iff (reset)
        claim_pair |-> sys_valid && sys_ram && sys_mask == 0 && !sys_rvalid &&
                       !filling && !preview_pending && !draining_line);
    assert property (@(posedge clk) disable iff (reset)
        pair_hit |-> !sys_rvalid && !sys_pair && !sys_ready && !fill_error &&
                    fill_lane == (fill_four ? 3 : 1));
    assert property (@(posedge clk) disable iff (reset)
        pair_hit |=> fill == DELIVER && sys_pair && !sys_ready && !sys_r_last &&
                     $stable({fill_lane,fill_four,ram_line,high_request}) && !fill_error);
    assert property (@(posedge clk) disable iff(reset)
        claim_pair && sys_narrow |=> dma_four && !preview && !fill_scalar && !fill_error &&
            fill == PROBE && !sys_ready && fill_tag==$past(sys_address[23:5]));
    assert property (@(posedge clk) disable iff(reset)
        dma_four && !preview && ahead_hit |=> sys_full && !sys_r_last && $past(pair_hit));
    assert property (@(posedge clk) disable iff(reset)
        sys_full && !pair_drain && fill_narrow && !sys_r_last |-> $past(pair_hit) ||
             $past(fill_ack && dma_four && !preview && !fill_error));
    assert property (@(posedge clk) disable iff(reset)
        dma_four && !preview && fill_error && fill_word |-> !sys_full && !sys_pair && sys_r_last && sys_rdata=='1);
    assert property (@(posedge clk) disable iff(reset)
        (claim_pair || preview_claim) |=> high_request ==
             $past(!sys_narrow && sys_preview[14] && sys_preview[13]));
    assert property (@(posedge clk) disable iff(reset)
        sys_full && !pair_drain |-> (sys_pair && sys_rvalid && !fill_error && !preview &&
                  (&fill_lane[1:0]) && (sys_r_last == fill_lane[2]) &&
                  {sys_payload[63:32], sys_rdata, sys_payload[31:0], sys_first} ==
                    ((fill_lane[2] ^ high_request) ? ram_line[7:4] : ram_line[3:0])));
    assert property (@(posedge clk) disable iff(reset)
        sys_full && !sys_r_last |=> (sys_full && sys_r_last && $stable(ram_line)));
    assert property (@(posedge clk) disable iff (reset)
        paired_read && filling && !preview |-> !sys_ready);
    assert property (@(posedge clk) disable iff (reset)
        draining_line |-> !sys_ready && !idle && !loader_started && !stream_reply &&
                          !single_rvalid && !gather_pending && !grant_system && $stable(ram_line));
    assert property (@(posedge clk) disable iff(reset)
        preview && filling |-> !ram_line_valid && ($past(take_fill || check_line) || $stable(ram_line)));
    assert property (@(posedge clk) disable iff(reset)
        check_line |-> !read_head && !take_fill && !draining_line && !reinstall &&
                       probe_index == ahead_index(sys_address[23:5]) && probe_index != target);
    assert property (@(posedge clk) disable iff(reset)
        preview_claim |-> $past(check_line) && $stable(sys_address) && !sys_rvalid &&
                          sys_ready && !fill_word && !detach);
    assert property (@(posedge clk) disable iff(reset)
        preview_claim && !four_request |=> pair_drain && !drain_four && drain_lane == 1 && sys_pair && !sys_full && !sys_r_last);
    assert property (@(posedge clk) disable iff(reset)
        preview_claim && four_request |-> !sys_narrow && sys_preview[14] && sys_read_line && !fill_error);
    assert property (@(posedge clk) disable iff(reset)
        preview_claim && four_request |=> pair_drain && drain_four && drain_lane == 3 && sys_full && !sys_r_last);
    assert property (@(posedge clk) disable iff(reset)
        pair_drain && drain_four |-> sys_full && sys_pair && sys_rvalid &&
            (&drain_lane[1:0]) && (sys_r_last == drain_lane[2]) &&
            {sys_payload[63:32], sys_rdata, sys_payload[31:0], sys_first} ==
                ((drain_lane[2] ^ high_request) ? ram_line[7:4] : ram_line[3:0]));
    assert property (@(posedge clk) disable iff(reset)
        detached_valid && sys_full |-> pair_drain && drain_four);
    assert property (@(posedge clk) disable iff(reset)
        pair_drain && !drain_four |-> !sys_full);
    assert property (@(posedge clk) disable iff(reset)
        pair_drain |-> !ahead_read && !line_fence && (!filling || preview) &&
                       sys_rvalid && sys_pair && drain_lane[0] && (sys_r_last == (&drain_lane)));
    assert property (@(posedge clk) disable iff(reset)
        pair_drain && !sys_r_last |=> pair_drain && $stable(drain_four) &&
            drain_lane == $past(drain_lane) + (drain_four ? 3'd4 : 3'd2));
    assert property (@(posedge clk) disable iff(reset)
        pair_drain && sys_r_last |=> !draining_line);
    assert property (@(posedge clk) disable iff(reset)
        read_head |-> !take_fill && !preview && (fill == WAIT_R || fill == RELOAD) &&
                       !reinstall && (!publish || target != probe_index));
    assert property (@(posedge clk) disable iff(reset)
        fill == RELOAD |-> read_head && !preview && !fill_error && fill_ack &&
                           !fill_word && !sys_rvalid);
    assert property (@(posedge clk) disable iff(reset)
        new_head |=> read_head && !sys_rvalid);
    logic [255:0] expected_head;
    always_ff @(posedge clk) if (new_head) expected_head <= effective_wram;
    assert property (@(posedge clk) disable iff(reset)
        defer_head |=> read_head && !sys_rvalid);
    assert property (@(posedge clk) disable iff(reset)
        read_head && !defer_head |=> ram_line == $past(expected_head));
    assert property (@(posedge clk) disable iff(reset)
        fill_ar |-> axi_arvalid && axi_araddr[24:8]=={1'b1,fill_tag[23:8]} &&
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
        preview && filling |-> !fill_word && !fill_ack && (sys_rvalid == pair_drain) && !loader_started &&
                                  !grant_system && (sys_ready == (line_done || preview_claim)));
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
         !line_done && !stream_taken && (!draining_line || pair_drain) && axi_rready)));
    assert property (@(posedge clk) disable iff (reset)
        filling && port_grant && (write || framebuffer_write) |->
        !line_fence && !loader_valid && !grant_system && !grant_wave &&
        valid && (framebuffer_write || bin_access) &&
        (fill == WAIT_R || fill == RELOAD || fill == DELIVER));
    assert property (@(posedge clk) disable iff (reset)
        fill_ar |-> !main_ar);
    assert property (@(posedge clk) disable iff(reset)
        side_active && (fill_ar || fill == WAIT_R) |-> side_tail && older_pvr);
    assert property (@(posedge clk) disable iff(reset)
        side_active |-> (!main_ar || side_first) && !idle &&
        ((!axi_awvalid && !axi_wvalid) || (line_active && axi_awaddr[24])));
    assert property (@(posedge clk) disable iff(reset)
        new_demand |-> vram_owner && !loader_owner && !system_owner && !wave_owner &&
            !ready && !join_beat && !grab && !probe && !conflicts(vram_word[22:8]) &&
            ((bin_select && address[28:23]==6'h0a) || (texture_select && address[28:23]==6'h08)));
    assert property (@(posedge clk) disable iff(reset)
        new_demand |=> state==READ_ADDR && side_first && main_ar &&
            captured_address=={2'b0,$past(vram_word)} && axi_arvalid && !proactive &&
            sent_early==0 && !lookup_issued && valid && $stable(address));
    assert property (@(posedge clk) disable iff(reset)
        side_first |-> drain_side && !main_rvalid && !reply_store && !fill_first &&
            !hint_ar && !sent_early && !video_hit && side==WAIT_HINT &&
            (state inside {READ_ADDR,READ_REPLY}) && (texture_owner != scene_owner) &&
            (!filling || (fill!=ISSUE && fill!=WAIT_R)) && slot_busy &&
            vram_owner && (captured_address[22:8]!=hint_tag[22:8]));
    assert property (@(posedge clk) disable iff(reset)
        side_first && side_end && fill==PROBE |=> fill!=ISSUE && older_pvr);
    int borrow_scene, borrow_tex, borrow_wait, borrow_accepted;
    always @(posedge clk) if (!reset) begin
        if (new_demand && address[24]) borrow_scene <= borrow_scene + 1;
        if (new_demand && !address[24]) borrow_tex <= borrow_tex + 1;
        if (side_first && state==READ_REPLY) borrow_wait <= borrow_wait + 1;
        if (side_first && main_ar && axi_arready) borrow_accepted <= borrow_accepted + 1;
    end
    final $display("SUFFIX scene=%d texture=%d early_ar=%d occupied=%d",borrow_scene,borrow_tex,borrow_accepted,borrow_wait);
    assert property (@(posedge clk) disable iff(reset)
        promote |-> !conflicts(vram_word[22:8]) && !take_fill && !filling && !try_hint);
    assert property (@(posedge clk) disable iff(reset)
        join_beat |=> demand_valid && ready && $stable(address) && valid && texture_select);
    assert property (@(posedge clk) disable iff(reset)
        take_speculation |-> !duplicate && !conflicts(hint_address[22:8]));
    assert property (@(posedge clk) disable iff(reset)
        row_probe |-> !take_speculation && !line_store && !reply_store && !reply_fetch &&
        !line_lookup && !start_pro && !try_hint && !test_chase && !probe &&
        physical_line==hint_address[22:5] && fetch && !conflicts(hint_address[22:8]));
    assert property (@(posedge clk) disable iff(reset)
        row_lookup && prior_scene==row_scene && framebuffer_write && hint_valid && valid |-> $stable({address,hint_address}));
    assert property (@(posedge clk) disable iff(reset)
        row_hit |-> $past(row_probe) && !take_speculation && !ready && !demand_valid &&
        !texture_offer && !region_offer && !probe_hit && !region_snoop && !bad_reply &&
        !uncached && fresh && tag_match && !conflicts(hint_address[22:8]) &&
        set_d==line_slot(hint_address[22:5]) && phys_tag_d==hint_address[22:14]);
    assert property (@(posedge clk) disable iff(reset)
        row_issue |-> !new_demand && !promote && !try_hint && !test_chase &&
             !row_match && !row_hit && !conflicts(hint_address[22:8]));
    assert property (@(posedge clk) disable iff(reset)
        row_match |-> !row_hit && !region_snoop && !ready && !demand_valid &&
           return_data && texture_offer && !row_lookup && !conflicts(hint_address[22:8]));
    assert property (@(posedge clk) disable iff(reset)
        peer_word |-> row_scene && framebuffer_write && !ready && !demand_valid &&
          !program_word && !region_snoop && !region_offer && !row_issue &&
          rdata==read_line[{hint_address[4:2],5'b0}+:32]);
    int peer_queries,peer_hits;
    always @(posedge clk) if(!reset) begin
        if(row_scene&&row_probe) peer_queries <= peer_queries + 1;
        if(peer_word) peer_hits <= peer_hits + 1;
    end
    final $display("SUFFIX scene_queries=%d scene_hits=%d",peer_queries,peer_hits);
    int row_merges, row_crossed, row_rolls;
    always @(posedge clk) if (!reset) begin
        if (state==ROW_START && first_beat>last_beat) row_merges <= row_merges + 1;
        if (burst && send_next && &send_beat) row_crossed <= row_crossed + 1;
        if (state==ROW_START && split_row) row_rolls <= row_rolls + 1;
    end
    final $display("SUFFIX row_merge=%d row_wrap=%d row_split=%d",row_merges,row_crossed,row_rolls);
    assert property (@(posedge clk) disable iff(reset)
        state==ROW_START && first_beat>last_beat |-> !split_row && !(&row_group[10:6]));
    assert property (@(posedge clk) disable iff(reset)
        send_next && burst && (&send_beat) |-> !split_row && !(&row_group[10:6]) && first_beat>last_beat);
    assert property (@(posedge clk) disable iff(reset)
        burst && axi_awvalid |-> axi_awaddr[4:0]==0 && axi_awlen<=3 &&
            ({1'b0,axi_awaddr[11:5]} + axi_awlen)<128);
    assert property (@(posedge clk) disable iff(reset)
        burst && axi_awvalid && !axi_awready |=> axi_awvalid &&
            $stable({axi_awaddr,axi_awlen}));
    assert property (@(posedge clk) disable iff(reset)
        burst && axi_wvalid && !axi_wready |=> axi_wvalid &&
            $stable({axi_wstrb,axi_wdata,axi_wlast}));
    assert property (@(posedge clk) disable iff(reset)
        burst && row_invalidate |=> region_snoop && region_snoop_line==
            $past({captured_address[22:12],captured_address[11:5]+{5'b0,(send_beat-first_beat)}}));
    assert property (@(posedge clk) disable iff(reset)
        row_push |-> row_group[21:7]==captured_address[22:8]+15'(captured_address[7] && first_beat>last_beat));
    assert property (@(posedge clk) disable iff(reset)
        row_inflight && row_extra |-> conflicts(row_last_block) && conflicts(row_last_block-1'd1));
    assert property (@(posedge clk) disable iff(reset)
        row_inflight && !row_retire |=> $stable({row_extra,row_last_block}));
    int issues, matches_count;
    always @(posedge clk) if (!reset) begin
       if(row_issue)issues <= issues + 1;
       if(row_match)matches_count <= matches_count + 1;
    end
    final $display("SUFFIX issues=%d direct=%d",issues,matches_count);
    int row_probes, row_hits, row_held, row_discard;
    always @(posedge clk) if(!reset) begin
       if(row_probe) row_probes <= row_probes + 1;
       if(row_hit) row_hits <= row_hits + 1;
       if(row_demand) row_held <= row_held + 1;
       if(row_lookup && !row_demand) row_discard <= row_discard + 1;
    end
    final $display("SUFFIX demand=%d probe=%d hit=%d cancel=%d",row_held,row_probes,row_hits,row_discard);
    assert property (@(posedge clk) disable iff(reset)
        probe |-> !line_store && !reply_fetch && !line_lookup && !try_hint);
    assert property (@(posedge clk) disable iff(reset)
        probe |-> fetch && !allocate && !borrow && bank_slot==line_slot(vram_word[22:5]));
    assert property (@(posedge clk) disable iff(reset) bank_fetch |-> fetch);
    assert property (@(posedge clk) disable iff(reset)
        fetch && !bank_fetch |-> probe && probing && $past(probe && fetch) &&
                                  $stable(bank_slot) && !$past(allocate || borrow));
    assert property (@(posedge clk) disable iff(reset)
        probing |-> valid && !write && $stable(address) && state != IDLE && !demand_valid);
    assert property (@(posedge clk) disable iff(reset)
        side_write |-> !reply_store && !reply_fetch && !line_lookup && !word_invalidate && !row_invalidate);
    assert property (@(posedge clk) disable iff (reset)
        axi_arvalid && !axi_arready |=> axi_arvalid && $stable({axi_araddr,axi_arlen}));
`endif
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset)
        axi_arvalid && axi_arlen != 0 |-> ((vram_owner && !axi_araddr[24]) || (fill_ar && axi_araddr[24])) &&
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
        bin_pending && axi_arvalid |-> (axi_araddr[24] && fill_ar) ||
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
        test_chase |-> !row_inflight && !conflicts({captured_address[22:12],captured_address[11:8]+4'd1}));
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
    input  logic [7:0]   victim_lanes,
    input  logic         ahead_read,
    output logic [269:0] ahead_q
);
    // At 2048 entries a physical RAM carries ten bits. Give each
    // word three such slices with independent port enables. The
    // remaining two bits per word share three slices with the tag.
    // On a sparse fill the two ports write disjoint banks at the
    // same index. Full reinstalls always use the local port alone.
    wire [15:0] fill_hi, local_hi;
    logic [29:0] extra_q;
    for (genvar w = 0; w < 8; ++w) begin : words
        fes_dreamcast_ahead_bank bank (
            .clk, .fill_address, .probe_or_victim, .ahead_read,
            .fill_write(fill_write || (reinstall && !victim_lanes[w])),
            .reinstall(reinstall && victim_lanes[w]),
            .fill_data(fill_data[32*w+:30]), .victim_data(victim_data[32*w+:30]),
            .ahead_q(ahead_q[32*w+:30])
        );
        assign fill_hi[2*w+:2] = fill_data[32*w+30+:2];
        assign local_hi[2*w+:2] = victim_lanes[w] ?
            victim_data[32*w+30+:2] : fill_data[32*w+30+:2];
        assign ahead_q[32*w+30+:2] = extra_q[2*w+:2];
    end
    (* ramstyle = "M20K, no_rw_check" *) logic [29:0] extra [0:2047];
    assign ahead_q[269:256] = extra_q[29:16];
    always @(posedge clk)
        if (fill_write)
            extra[fill_address] <= {fill_data[269:256], fill_hi};
    always @(posedge clk) begin
        if (reinstall)
            extra[probe_or_victim] <= {victim_data[269:256], local_hi};
        else if (ahead_read)
            extra_q <= extra[probe_or_victim];
    end
`ifdef VERILATOR
    always @(posedge clk) begin
        assert (!(fill_write && reinstall));
        if (reinstall && !(&victim_lanes)) assert (fill_address == probe_or_victim);
        if (ahead_read) begin
            assert (!reinstall);
            if (fill_write) assert (fill_address != probe_or_victim);
        end
    end
`endif
endmodule

/* verilator lint_off DECLFILENAME */
module fes_dreamcast_ahead_bank (
/* verilator lint_on DECLFILENAME */
    input logic clk, fill_write, reinstall, ahead_read,
    input logic [10:0] fill_address, probe_or_victim,
    input logic [29:0] fill_data, victim_data,
    output logic [29:0] ahead_q
);
    (* ramstyle = "M20K, no_rw_check" *) logic [29:0] payload [0:2047];
    always @(posedge clk)
        if (fill_write)
            payload[fill_address] <= fill_data;
    always @(posedge clk) begin
        if (reinstall)
            payload[probe_or_victim] <= victim_data;
        else if (ahead_read)
            ahead_q <= payload[probe_or_victim];
    end
endmodule

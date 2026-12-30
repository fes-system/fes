// SPDX-License-Identifier: MIT
// Physical PC/AT memory bus for the DE25 machine. The CPU presents an
// unaligned value and a low-justified byte mask. The legacy VGA port takes
// aligned words with lane enables. DMA addresses bypass the CPU's A20 mask.
module pcp5_at_memory #(
    parameter bit EMS = 0,
    parameter integer RAM_MIB = 32,
    parameter logic [31:0] RAM_BASE = 32'h3400_0000,
`ifdef PCP5_HIGH_CLOCK
    parameter bit FETCH_PIPELINE = 1
`else
    parameter bit FETCH_PIPELINE = 0
`endif
) (
    input logic clk, reset, hold, flush, a20m,
    input logic paging, tlb_flush, fetch_user, data_user, write_protect, page_size_extensions,
    input logic [19:0] directory,
    input logic [4:0] fetch_required,
    // Decode will transfer to this line of the page of pc.
    input logic fetch_target_valid,
    input logic [7:0] fetch_target,
    // code_store_hazard: an acknowledged store has yet to reach a fetched line.
    output logic fetch_page_fault, cpu_fault, fetch_invalidate, code_store_hazard,
    output logic [31:0] fault_linear,
    output logic [3:0] fault_code,
    output logic idle, cpu_inflight,
    input logic [31:0] pc,
    // The architectural components of linear pc. They are compared before
    // the CS-base addition when admitting a previously staged fetch fault.
    input logic [31:0] fetch_eip, fetch_base,
    output logic [127:0] insn_bytes,
`ifdef PCP5_HIGH_CLOCK
    input logic [4:0] scalar_fetch_low,
    output logic [71:0] scalar_meta_bytes,
`endif
    output logic [4:0] insn_count,
    output logic [127:0] insn_head_line, insn_ahead_line,
    output logic [5:0] insn_extent,
    output logic insn_any, insn_full, insn_locked,
    output logic insn_head_match, insn_ahead_match,
    output logic [4:0] insn_held_count,
    output logic insn_arriving_head, insn_arriving_ahead,
    output logic [127:0] insn_arriving_line,
    output logic insn_ahead_held,
    output logic fetch_mmio, fetch_class_ready, fetch_executable,
    // cpu_fetch_hold accompanies a request whose owner decodes from the
    // fetched head and needs those bytes held until the reply.
    input logic cpu_valid, cpu_fetch_hold, cpu_write, cpu_write_intent, cpu_probe,
    // The announced store, on the first clock of its request, is committed:
    // its owner has gone on and no reply is given. It is taken as any
    // announced store in one line, whatever code is near, and until the
    // write buffer has it no announcement replaces it, no early load is
    // answered and cpu_store_busy is raised. Its owner commits none on the
    // clock after it has seen cpu_store_busy or missed cpu_store_room, and
    // none on two clocks running. Its page was promised by an early store.
    input logic cpu_commit,
    output logic cpu_store_busy, cpu_store_room,
    // The reply as the held request's owner sees it, which ends the hold. A
    // store its owner commits has none, so its commit ends the hold.
    input logic cpu_hold_ready,
    input logic [31:0] cpu_addr, cpu_wdata,
    // A nonzero span translates the complete access before the first
    // physical beat, even though its write data arrives one dword at a time.
    input logic [3:0] cpu_be,
    input logic [6:0] cpu_span,
    // An integer transfer announced one clock before its cpu_valid.
    // Its translation and cache lookup start now. The request itself, and
    // any store data, still arrive on the handshake above.
    input logic cpu_announce, cpu_announce_write,
    // The announced load is a read-modify-write's: it checks write access.
    input logic cpu_announce_write_intent,
    // The announcement on this clock is void: its transfer will not be
    // requested. Its address may still be the one read on this clock.
    input logic cpu_announce_void,
    input logic [31:0] cpu_announce_addr,
    input logic [3:0] cpu_announce_be,
    // An announced transfer may name a second of its kind in its own line,
    // at cpu_announce_second: a load, or a dword store of cpu_second_wdata,
    // which is valid with the request. Only a load answered on its own
    // clock, or a store acknowledged as the write holding register takes
    // it, serves both, and says so with cpu_pair_done.
    input logic cpu_announce_pair,
    input logic [3:0] cpu_announce_second,
    input logic [31:0] cpu_second_wdata,
    output logic cpu_pair_done,
    output logic [31:0] cpu_second_rdata,
    // An early load: a load of one line that may never be requested. It has
    // registers of its own, waits for nothing and changes nothing: it is
    // read beside a pending store, and gives way to a pending load, a bus
    // transfer or a walk. cpu_early_hit, two clocks later, says cpu_rdata
    // answers it, and cpu_early_pair_done that cpu_second_rdata answers its
    // second: the page was translated and permitted, the bytes are RAM and
    // in the cache, and no store to their dwords is waiting. Anything else
    // is no hit.
    // cpu_early_write: a store instead. Nothing is read, and the hit
    // promises that a store of those bytes can be committed: the page is
    // translated, writable and already written, and the bytes are RAM in
    // one line. cpu_early_intent: a read-modify-write's load, which hits
    // only with that promise too. With cpu_early_write it asks for video
    // memory's promise as well, which never covers a pair: the store may be
    // committed, and is taken in order.
    input logic cpu_early, cpu_early_pair, cpu_early_write, cpu_early_intent,
    input logic [31:0] cpu_early_addr,
    input logic [3:0] cpu_early_be, cpu_early_second,
    output logic cpu_early_hit, cpu_early_pair_done,
    // A walk is writing a page table entry. An early load of that entry
    // sent before this clock may have read it too soon.
    output logic cpu_early_void,
    output logic cpu_ready,
    output logic [31:0] cpu_rdata,
    // The same response without an announced load answered on its own
    // clock. Only the integer pipes announce, so every other requester
    // takes this pair and stays off the cache's same-clock read path.
    output logic cpu_late_ready,
    output logic [31:0] cpu_late_rdata,
    input logic dma_valid, dma_write,
    input logic [23:0] dma_addr,
    input logic [7:0] dma_wdata,
    output logic dma_done,
    output logic [7:0] dma_rdata,
    output logic mmio_valid, mmio_write,
    output logic [17:0] mmio_addr,
    output logic [31:0] mmio_wdata,
    output logic [3:0] mmio_be,
    input logic mmio_ready, mmio_rvalid,
    input logic [31:0] mmio_rdata,
    output logic [27:0] av_address,
    output logic av_read, av_write,
    output logic [15:0] av_be,
    output logic [7:0] av_burst,            // beats of this read; one for a write
    output logic [127:0] av_wdata,
    input logic av_wait, av_rvalid,
    input logic [127:0] av_rdata
);
    function automatic logic [31:0] physical(input logic [31:0] address, input logic mask20);
        if (&address[31:16]) return {16'h000f,address[15:0]};
        return {address[31:21],address[20] && !mask20,address[19:0]};
    endfunction
    localparam int RAM_ADDR_BITS = $clog2(RAM_MIB) + 20;
    localparam int RAM_LINE_BITS = RAM_ADDR_BITS - 4;
    typedef enum logic [1:0] {RAM, ROM, DEVICE, OPEN_BUS} kind_t;
    function automatic kind_t kind(input logic [31:0] address);
        if (|address[31:RAM_ADDR_BITS]) return OPEN_BUS;
        if (address[31:16] == 16'h000a || address[31:16] == 16'h000b ||
            (EMS && address[31:16] == 16'h000e)) return DEVICE;
        if (address[31:16] == 16'h000f || address[31:15] == 17'h00018) return ROM;
        return RAM;
    endfunction

    logic fetch_request, cache_if_ready, cache_if_beat_exact, store_pulse, cache_idle;
    logic [27:0] fetch_line, fetch_lookup_line;
    logic [RAM_LINE_BITS-1:0] store_line, ram_line;
    logic [127:0] cache_if_data, cache_if_beat_data;
    logic prior_a20;
    always_ff @(posedge clk) prior_a20 <= a20m;
    wire translation_flush = tlb_flush || prior_a20 != a20m;
    // All accepted RAM writes share store_pulse, including DMA and the page
    // walker. Unissued snapshots are taken from the two held lines at the
    // current pc, so a write to any other line leaves them intact. A write
    // to a held line drops them. The fetch window itself withholds a line
    // written as it arrives, so the requested line, which follows the live
    // translation, is not compared here. An issued group owns its snapshot
    // until reply.
    // An acknowledged store may still be in the write buffer. No
    // instruction issues from a line one of them is about to change.
    logic ram_store_pending, ram_store_taken;
    logic [1:0][27:0] held_lines;
    logic detached_store;
    // Four stores in the write buffer, merging same-line stores: more than the P5's two,
    // for DE25's dearer DDR writes.
    localparam int WB_CAP = 4;
    localparam bit WB_COMBINE = 1;
    // The data cache writes back, as the P5's; flush writes it back.
    localparam bit WRITE_BACK = 1;
    logic [WB_CAP:0] acked_pending;
    logic commit_held;
    logic [WB_CAP:0][RAM_LINE_BITS-1:0] acked_line;
    wire held0_in_ram = held_lines[0][27:RAM_LINE_BITS] == '0;
    wire held1_in_ram = held_lines[1][27:RAM_LINE_BITS] == '0;
    function automatic logic at_code(input logic [RAM_LINE_BITS-1:0] line);
        return (held0_in_ram && line == held_lines[0][RAM_LINE_BITS-1:0]) ||
               (held1_in_ram && line == held_lines[1][RAM_LINE_BITS-1:0]);
    endfunction
    wire store_at_code = at_code(store_line);
    always_comb begin
        code_store_hazard = 0;
        for (int n = 0; n <= WB_CAP; n++) code_store_hazard |= acked_pending[n] && at_code(acked_line[n]);
        // A committed store the buffer did not take at once is at no line yet.
        if (commit_held) code_store_hazard = 1;
    end
    assign fetch_invalidate = translation_flush || (store_pulse && store_at_code) || code_store_hazard;
    wire [1:0][31:0] fetch_linear = {{pc[31:4]+28'd1,4'd0},{pc[31:4],4'd0}};
    logic pending_cpu, request_write, request_write_access, request_early_line, request_inline_store;
    logic request_probe;
    // An announced in-line load found in its predicted set completes on the
    // first clock of its handshake, with the bytes the line read returns.
    logic request_fast, ram_early_done, request_pair, request_store_pair;
    logic [3:0] request_second;
    logic [31:0] ram_early_rdata;
    function automatic logic inline_operand(input logic [3:0] be, input logic [3:0] offset);
        return be == 4'h1 || (be == 4'h3 && offset != 15) || (be == 4'hf && offset <= 12);
    endfunction
    wire inline_cpu_operand = cpu_span == 0 && inline_operand(cpu_be, cpu_addr[3:0]);
    wire inline_announced = inline_operand(cpu_announce_be, cpu_announce_addr[3:0]);
    // An announcement arrives only as its owner's previous transfer, if
    // any, completes. The store data of an announced request is taken from
    // the handshake on its first clock and held from then on.
    // What is read on this clock, and what the request registers take, is
    // chosen before the announcement is known to stand: whether it is void
    // follows the data of the transfer completing on this clock. A void
    // announcement leaves no request pending, so its read answers no one
    // and nothing reads the registers it filled.
    // A store announced on the first clock of a hold may be one its owner
    // commits, having seen no hold, so it is still taken.
    logic held;
    always_ff @(posedge clk) held <= hold;
    wire read_announced = !(hold && (held || !cpu_announce_write)) && cpu_announce;
    // A committed store not yet taken keeps the request registers.
    logic commit_waits;
    wire capture_announced = read_announced && !cpu_announce_void && !commit_waits;
    // Page-offset bits are common to a linear address and its physical line.
    // An announced store that shares them with no instruction line held or
    // arriving, on any clock up to its grant, is acknowledged once the write
    // holding register has it. Any other store completes on the bus first.
    function automatic logic near_code(input logic [7:0] slot);
        return slot == held_lines[0][7:0] || slot == held_lines[1][7:0] || slot == fetch_line[7:0];
    endfunction
    logic request_detach, request_near;
    logic request_data_live;
    logic [31:0] request_addr, request_data_q, request_second_q;
    wire [31:0] request_data = request_data_live ? cpu_wdata : request_data_q;
    wire [31:0] request_second_data = request_data_live ? cpu_second_wdata : request_second_q;
    logic request_commit_q, commit_done;
    wire request_commit = request_data_live ? cpu_commit : request_commit_q;
    assign commit_waits = pending_cpu && request_commit && !commit_done;
    assign commit_held = pending_cpu && !request_data_live && request_commit_q;
    logic [3:0] request_be;
    logic [6:0] request_span;
    // The second data lookup is of the next page, for a request that
    // crosses into it. A request in one line never does, and with one
    // pending or none the lookup is the early load's.
    logic early_share;
    logic [31:0] early_addr;
    wire [1:0][31:0] data_linear = {early_share ? early_addr : {request_addr[31:12]+20'd1,12'd0},request_addr};
    always_ff @(posedge clk) begin
        if (request_data_live) begin
            request_data_q <= cpu_wdata;
            request_second_q <= cpu_second_wdata;
            request_commit_q <= cpu_commit;
        end
        request_near <= near_code(read_announced ? cpu_announce_addr[11:4] : request_addr[11:4]);
        request_data_live <= !reset && capture_announced;
        if (reset) begin
            pending_cpu <= 0;
            request_commit_q <= 0;
        end else if (read_announced && !commit_waits) begin
            pending_cpu <= !cpu_announce_void;
            request_commit_q <= 0;
            request_write <= cpu_announce_write;
            request_probe <= 0;
            request_write_access <= cpu_announce_write || cpu_announce_write_intent;
            request_early_line <= !cpu_announce_write && inline_announced;
            request_fast <= !cpu_announce_write && inline_announced;
            request_pair <= !cpu_announce_write && inline_announced && cpu_announce_pair;
            request_store_pair <= cpu_announce_write && inline_announced && cpu_announce_pair;
            request_second <= cpu_announce_second;
            request_inline_store <= cpu_announce_write && inline_announced;
            request_detach <= cpu_announce_write && inline_announced;
            request_addr <= cpu_announce_addr;
            request_be <= cpu_announce_be;
            request_span <= 0;
        end else if (pending_cpu && (cpu_ready || commit_done)) begin
            pending_cpu <= 0;
            request_commit_q <= 0;
        end else if (!pending_cpu && !hold) begin
            // Nothing reads the request registers until one is pending, so
            // they follow the handshake and only pending_cpu waits for it
            // to be valid.
            pending_cpu <= cpu_valid;
            request_commit_q <= 0;
            request_write <= cpu_write;
            request_probe <= cpu_probe;
            // A read-modify-write checks write access before reading its
            // operand. Only the subsequent explicit write changes its data.
            request_write_access <= cpu_write || cpu_write_intent;
            request_detach <= 0;
            request_fast <= 0;
            request_pair <= 0;
            request_store_pair <= 0;
            request_early_line <= !cpu_write && !cpu_write_intent && inline_cpu_operand;
            request_inline_store <= cpu_write && inline_cpu_operand;
            request_addr <= cpu_addr;
            request_data_q <= cpu_wdata;
            request_be <= cpu_be;
            request_span <= cpu_span;
        end
    end
    logic [1:0][31:0] fetch_phys, data_phys;
    logic [1:0] fetch_hit, fetch_denied, data_hit, data_denied, data_readable, data_writable;
    wire [31:0] live_head = physical(fetch_phys[0],a20m);
    wire [31:0] live_ahead = physical(fetch_phys[1],a20m);
    wire live_head_mmio = kind(live_head) == DEVICE;
    logic [31:0] head, ahead;
    logic head_valid, ahead_valid, head_denied, ahead_denied, head_classified;
    // The pages the two lines can be in, and which of them each is in.
    logic [1:0][19:0] page_choice;
    logic head_in_first, ahead_in_first;
    logic [31:0] if_fault_linear;
    logic [3:0] if_fault_code;
    if (FETCH_PIPELINE) begin : staged_fetch
        // Register TLB results at page granularity. Offset bits still follow
        // the current PC, so a warm page needs no edge per instruction or
        // line. At a boundary, the former ahead page can be the new head.
        logic [1:0][19:0] linear_page, preceding_page, physical_page;
        logic [1:0] translated, denied, mmio_page;
        logic stage_paging, stage_user;
        wire ahead_crosses_page = &pc[11:4];
        wire [19:0] page_before_pc = pc[31:12] - 20'd1;
        // A PE/CR3 change with paging disabled does not change the
        // identity map or device class. Keep an already classified head
        // visible to interrupt admission on that edge. A20 always matters.
        wire stage_flush = (paging && tlb_flush) || prior_a20 != a20m;
        always_ff @(posedge clk) begin
            if (reset || stage_flush) translated <= 0;
            else begin
                linear_page <= {fetch_linear[1][31:12],fetch_linear[0][31:12]};
                preceding_page <= {ahead_crosses_page ? pc[31:12] : page_before_pc,page_before_pc};
                physical_page <= {live_ahead[31:12],live_head[31:12]};
                translated <= fetch_hit;
                denied <= fetch_denied;
                mmio_page <= {kind(live_ahead) == DEVICE,live_head_mmio};
                stage_paging <= paging;
                stage_user <= fetch_user;
            end
        end
        wire same_context = stage_paging == paging && (!paging || stage_user == fetch_user) &&
                            !stage_flush && !reset;
        // PC is CS base plus EIP modulo 32 bits. A matching page tag tells
        // us the only possible carry into each sum bit. Verify those carries
        // in parallel rather than putting the linear address adder before the
        // head permission check. Offsets and all physical addresses still use PC.
        wire low_page_carry = fetch_eip[11:0] > ~fetch_base[11:0];
        function automatic logic pc_in_page(input logic [19:0] page, base, offset, input logic carry);
            logic [19:0] carry_in, consistent;
            carry_in = page ^ base ^ offset;
            consistent[0] = carry_in[0] == carry;
            for (int b=0; b<19; b++)
                consistent[b+1] = carry_in[b+1] == (base[b] == offset[b] ? base[b] : !page[b]);
            return &consistent;
        endfunction
        logic [1:0] head_page_match, before_page_match;
        always_comb for (int n=0; n<2; n++) begin
            head_page_match[n] = pc_in_page(linear_page[n],fetch_base[31:12],fetch_eip[31:12],low_page_carry);
            before_page_match[n] = pc_in_page(preceding_page[n],fetch_base[31:12],fetch_eip[31:12],low_page_carry);
        end
        wire head_first = translated[0] && head_page_match[0];
        wire head_second = translated[1] && head_page_match[1];
        // If the next line crosses a page, compare its saved predecessor to
        // this page. The live next-line adder does not feed window admission.
        wire ahead_first = ahead_crosses_page ? translated[0] && before_page_match[0] : head_first;
        wire ahead_second = ahead_crosses_page ? translated[1] && before_page_match[1] : head_second;
        assign head_classified = same_context && (head_first || head_second);
        assign head_denied = head_classified && (head_first ? denied[0] : denied[1]);
        assign ahead_denied = same_context && (ahead_first || ahead_second) &&
                              (ahead_first ? denied[0] : denied[1]);
        assign head_valid = head_classified && !head_denied;
        assign ahead_valid = same_context && (ahead_first || ahead_second) && !ahead_denied;
        assign head = {head_first ? physical_page[0] : physical_page[1],fetch_linear[0][11:0]};
        assign ahead = {ahead_first ? physical_page[0] : physical_page[1],fetch_linear[1][11:0]};
        assign fetch_mmio = head_valid && (head_first ? mmio_page[0] : mmio_page[1]);
        assign page_choice = physical_page;
        assign head_in_first = head_first;
        assign ahead_in_first = ahead_first;
`ifndef SYNTHESIS
        always_ff @(posedge clk) for (int n=0; n<2; n++) begin
            assert (reset || head_page_match[n] == (linear_page[n] == pc[31:12]));
            assert (reset || before_page_match[n] == (preceding_page[n] == pc[31:12]));
        end
`endif
    end else begin : live_fetch
        assign head = live_head;
        assign ahead = live_ahead;
        assign head_classified = fetch_hit[0];
        assign head_valid = fetch_hit[0] && !fetch_denied[0];
        assign ahead_valid = fetch_hit[1] && !fetch_denied[1];
        assign head_denied = fetch_denied[0];
        assign ahead_denied = fetch_denied[1];
        assign fetch_mmio = head_valid && live_head_mmio;
        assign page_choice = {live_ahead[31:12],live_head[31:12]};
        assign head_in_first = 1'b1;
        assign ahead_in_first = 1'b0;
    end
    wire kind_t if_kind = kind({fetch_line,4'd0});
    assign fetch_executable = head_valid && !fetch_mmio;
    // Speculative lookahead must never read side-effecting VGA registers.
    // The core exposes execution from that aperture as an unsupported fetch.
    wire if_cached = if_kind == RAM || if_kind == ROM;
    pcp5_fetch_window #(.LOCK_BYTES(0)) fetch (
        .clk,.reset,.pc,.head(head[31:4]),.ahead(ahead[31:4]),.head_valid,.ahead_valid,
        .page_choice,.head_first(head_in_first),.ahead_first(ahead_in_first),
`ifdef PCP5_HIGH_CLOCK
        .scalar_fetch_low,.scalar_meta_bytes,
`endif
        .snoop(1'b0),.snoop_line(28'd0),.store_pulse,.store_line(28'(store_line)),
        .data_valid(cpu_fetch_hold),.data_ready(cpu_hold_ready),
        .target_valid(fetch_target_valid && !hold),.target(fetch_target),
        .if_valid(fetch_request),.requested_line(fetch_line),.lookup_line(fetch_lookup_line),
        .if_ready(if_cached ? cache_if_ready : if_kind == OPEN_BUS),
        .if_data(if_cached ? cache_if_data : {128{1'b1}}),
        // The class of the requested line follows the live translation, so
        // only a cached line is offered to the packet as it arrives.
        .if_early_data(cache_if_beat_data),.if_early_exact(if_cached && cache_if_beat_exact),
        .insn_bytes,.insn_count,.insn_head_line,.insn_ahead_line,.insn_extent,
        .insn_any,.insn_head_match,.insn_ahead_match,.insn_full,.insn_locked,.insn_held_count,
        .arriving_head(insn_arriving_head),.arriving_ahead(insn_arriving_ahead),
        .arriving_line(insn_arriving_line),.ahead_held(insn_ahead_held),.held_lines
    );

    typedef enum logic [1:0] {AVAILABLE, TRANSFER, MMIO_RESPONSE, CPU_READ_RESPONSE} phase_t;
    phase_t phase;
    // A committed store to video memory is on the bus. It gives no reply and
    // leaves the cache to early loads.
    logic posted;
    logic master_dma, master_walk, store, mask_a20, split, paged_split;
    wire owns_cpu = !master_dma && !master_walk;
    wire take_dma = dma_valid && !hold;
    wire [1:0] last_byte = request_be[2] ? 2'd3 : request_be[1] ? 2'd1 : 2'd0;
    wire [12:0] operand_end = {1'b0,request_addr[11:0]} + {11'd0,last_byte};
    wire crosses_page = operand_end[12];
    wire first_denied = data_denied[0];
    wire [6:0] request_last = request_span!=0 ? request_span-1'b1 :
                              request_be[2] ? 7'd3 : request_be[1] ? 7'd1 : 7'd0;
    wire [12:0] request_end = {1'b0,request_addr[11:0]} + {6'd0,request_last};
    wire second_denied = !first_denied && request_end[12] && data_denied[1];
    wire lookup_denied = first_denied || second_denied;
    wire checked_operand = data_hit[0] && (!request_end[12] || data_hit[1]) && !lookup_denied;
    logic walk_request, walk_fetch, walk_response, walk_fault, walk_ready, walk_pending, walk_is_if;
    logic walker_valid, walker_write, walker_ready;
    logic [31:0] walk_linear, walk_fault_linear, walker_addr, walker_write_data;
    logic [3:0] walker_fault_code;
    logic page_fault_cached;
    logic [31:0] if_walk_pc;
    logic if_walk_user, failed_is_ahead;
    logic [3:0] failed_if_code;
    always_ff @(posedge clk) begin
        if (reset || translation_flush || !paging) page_fault_cached <= 0;
        else if (walk_request && walk_ready && walk_fetch) begin
            page_fault_cached <= 0;
            if_walk_pc <= pc;
            if_walk_user <= fetch_user;
        end else if (walk_response && walk_fault && walk_is_if &&
                     (!FETCH_PIPELINE || (if_walk_pc == pc && if_walk_user == fetch_user))) begin
            if (walk_fault_linear[31:12] == fetch_linear[0][31:12] ||
                walk_fault_linear[31:12] == fetch_linear[1][31:12]) begin
                page_fault_cached <= 1;
                if_walk_pc <= pc;
                if_walk_user <= fetch_user;
                failed_is_ahead <= (walk_fault_linear[31:12] != fetch_linear[0][31:12]);
                failed_if_code <= walker_fault_code;
            end
        end else if (if_walk_pc != pc || (FETCH_PIPELINE && if_walk_user != fetch_user))
            page_fault_cached <= 0;
        if (walk_request && walk_ready) begin
            walk_is_if <= walk_fetch;
        end
    end
    // Keep an absent instruction page only for the current attempt. A handler
    // can install the mapping and return without reloading CR3.
    wire current_fetch_fault = page_fault_cached && if_walk_pc == pc &&
                               (!FETCH_PIPELINE || if_walk_user == fetch_user);
    wire fault_at_head = current_fetch_fault && !failed_is_ahead;
    wire fault_at_ahead = current_fetch_fault && (failed_is_ahead || !(&pc[11:4]));
    wire need_ahead = head_valid && fetch_required != 0 && insn_count != 0 && insn_count < fetch_required;
    wire want_head = !fetch_hit[0] && !fault_at_head;
    wire want_ahead = need_ahead && !fetch_hit[1] && !fault_at_ahead;
    wire target_data = pending_cpu && !lookup_denied && !checked_operand;
    assign walk_fetch = !target_data;
    assign walk_request = paging && (phase==AVAILABLE) &&
                          (target_data || (!hold && !dma_valid && !cpu_valid && !pending_cpu &&
                           (want_head || want_ahead)));
    assign walk_linear = walk_fetch ? (want_head ? pc : fetch_linear[1]) :
                                      (data_hit[0] ? data_linear[1] : request_addr);
    pcp5_page_map #(.RAM_MIB(RAM_MIB)) map (
        .clk,.reset,.flush(translation_flush),.enabled(paging),.write_protect,.page_size_extensions,.directory,
        .fetch_linear,.data_linear,.fetch_user,.data_user,.data_write(request_write_access),
        .fetch_hit,.data_hit,.fetch_denied,.data_denied,.data_readable,.data_writable,.fetch_physical(fetch_phys),.data_physical(data_phys),
        .walk_request,.walk_fetch,.walk_linear,.walk_ready,.walk_pending,.walk_response,.walk_fault,
        .fault_linear(walk_fault_linear),.fault_code(walker_fault_code),
        .mem_valid(walker_valid),.mem_write(walker_write),.mem_addr(walker_addr),.mem_wdata(walker_write_data),
        .mem_ready(walker_ready),.mem_rdata(cpu_late_rdata)
    );
    wire data_walk_fault = walk_response && walk_fault && !walk_is_if;
    wire head_fault = paging && (head_denied || fault_at_head);
    wire ahead_fault = paging && need_ahead && (ahead_denied || fault_at_ahead);
    wire [31:0] live_if_fault_linear = head_fault ? pc : fetch_linear[1];
    wire [3:0] live_if_fault_code = (head_fault ? head_denied : ahead_denied) ?
                                    {1'b0,fetch_user,1'b0,1'b1} : failed_if_code;
    if (FETCH_PIPELINE) begin : staged_fault
        // Lookahead is only a fault when the current packet asks for the
        // missing bytes. Match the architectural EIP and code base in
        // parallel so PC relocation is not on the fault/interrupt path.
        // A segment:EIP alias must be requalified from the current fetch.
        // CR2 still takes the exact linear address from the staged result.
        logic valid, user_mode;
        logic [31:0] fault_eip, fault_base, saved_linear;
        logic [3:0] saved_code;
        always_ff @(posedge clk) begin
            if (reset || fetch_invalidate || !paging) valid <= 0;
            else begin
                valid <= head_fault || ahead_fault;
                if (head_fault || ahead_fault) begin
                    fault_eip <= fetch_eip;
                    fault_base <= fetch_base;
                    user_mode <= fetch_user;
                    saved_linear <= live_if_fault_linear;
                    saved_code <= live_if_fault_code;
                end
            end
        end
        assign fetch_page_fault = valid && fault_eip == fetch_eip && fault_base == fetch_base &&
                                  user_mode == fetch_user &&
                                  paging && !fetch_invalidate && !reset;
        assign if_fault_linear = saved_linear;
        assign if_fault_code = saved_code;
    end else begin : live_fault
        assign fetch_page_fault = head_fault || ahead_fault;
        assign if_fault_linear = live_if_fault_linear;
        assign if_fault_code = live_if_fault_code;
    end
    assign fetch_class_ready = head_classified || fetch_page_fault;
    assign cpu_fault = phase==AVAILABLE && pending_cpu && (lookup_denied || data_walk_fault);
    assign fault_linear = cpu_fault ?
        (data_walk_fault ? walk_fault_linear : second_denied ? data_linear[1] : request_addr) :
        if_fault_linear;
    assign fault_code = cpu_fault ? (data_walk_fault ? walker_fault_code : {1'b0,data_user,request_write_access,1'b1}) :
        if_fault_code;
    assign cpu_inflight = (phase != AVAILABLE && !master_dma) || walk_pending || pending_cpu || ram_store_pending;
    logic [1:0] index;
    logic [3:0] enables;
    logic [31:0] raw, wdata, assembled;
    logic [19:0] second_page;
    // Each CPU operand is at most four bytes. Split on a 4 KiB boundary
    // before translating either side. VGA takes one dword address and four
    // ordered byte enables. Requests crossing that word use the byte walker.
    wire crosses_word = (request_be[2] && |request_addr[1:0]) ||
                        (request_be[1] && &request_addr[1:0]);
    wire [31:0] sequential_byte = raw + {30'd0,index};
    wire [31:0] byte_address = paged_split && sequential_byte[12]!=raw[12] ?
                              {second_page,sequential_byte[11:0]} : sequential_byte;
    wire [31:0] pa = physical(byte_address,mask_a20);
    wire kind_t region = kind(pa);
    wire [7:0] byte_wdata = 8'(wdata >> {index,3'd0});
    wire [3:0] remaining = enables >> index;
    wire last = !split || remaining[3:1] == 0;
    wire cacheable = region == RAM || (region == ROM && !store);
    logic ram_ready, ram_read_done;
    logic [31:0] ram_rdata;
    assign mmio_addr = pa[19:2];
    assign mmio_be = (split ? 4'b0001 : enables) << pa[1:0];
    assign mmio_write = store;
    assign mmio_valid = phase == TRANSFER && region == DEVICE;
    assign mmio_wdata = split ? {4{byte_wdata}} : (wdata << {pa[1:0],3'd0});
    wire mmio_accept = mmio_valid && mmio_ready;
    wire mmio_finished = (mmio_accept && (store || mmio_rvalid)) ||
                         (phase == MMIO_RESPONSE && mmio_rvalid);
    wire finished = mmio_finished ||
                    (phase == TRANSFER && (cacheable ? ram_ready : region != DEVICE));
    wire [31:0] mmio_value = mmio_rdata >> {pa[1:0],3'd0};
    wire [31:0] value = cacheable ? ram_rdata :
                        region == DEVICE ? mmio_value : 32'hffff_ffff;
    wire [31:0] result = split ? assembled | ({24'd0,value[7:0]} << {index,3'd0}) : value;
    // A single cache transfer already returns registered data. Latch the
    // other CPU reads before writeback so VGA lane alignment, open-bus
    // selection and cross-page assembly do not feed scalar execute directly.
    wire stage_read = !master_dma && !store && (split || !cacheable);
    assign cpu_late_rdata = phase == CPU_READ_RESPONSE ? assembled : ram_rdata;
    assign cpu_rdata = ram_early_done ? ram_early_rdata : cpu_late_rdata;
    // The line read on this clock answers the early load, not a pending one.
    logic early_alone;
    wire request_early_done = ram_early_done && !early_alone;
    assign cpu_early_hit = (ram_early_done && early_alone) || early_promise;
    // A promise is of the data TLB's entry, so a walk that replaces one, and
    // a flush, void those in flight as well.
    assign cpu_early_void = (walker_valid && walker_write) || (walk_response && !walk_is_if) || translation_flush;
    assign dma_rdata = result[7:0];
    wire completed_master = phase==CPU_READ_RESPONSE || (finished && last && !stage_read);
    assign cpu_late_ready = cpu_fault || (completed_master && owns_cpu && !posted) || detached_store;
    assign cpu_store_busy = hold || commit_waits || (posted && !mmio_finished);
    assign cpu_ready = cpu_late_ready || request_early_done;
    assign walker_ready = completed_master && master_walk;
    assign dma_done = finished && last && master_dma;
    // An acknowledge is sampled at the edge ending TRANSFER. A held request
    // can repeat only when its master presents the next transaction.
    // A store that the write holding register will acknowledge waits here
    // for that register rather than for the bus.
    always_ff @(posedge clk) begin
        if (reset) begin
            phase <= AVAILABLE;
            posted <= 0;
        end else case (phase)
            AVAILABLE: if (walker_valid || take_dma ||
                           (pending_cpu && checked_operand && !cpu_fault &&
                            !grant_detached && !request_early_done)) begin
                // A stack write probe completes after translation and
                // permissions, without reading RAM or accessing a device.
                phase <= !take_dma && !walker_valid && request_probe ? CPU_READ_RESPONSE : TRANSFER;
                master_dma <= take_dma;
                master_walk <= !take_dma && walker_valid;
                posted <= grant_posted;
                store <= take_dma ? dma_write : walker_valid ? walker_write : request_write;
                mask_a20 <= !take_dma && a20m;
                raw <= take_dma ? {8'd0,dma_addr} : walker_valid ? walker_addr : data_phys[0];
                enables <= take_dma ? 4'd1 : walker_valid ? 4'hf : request_be;
                wdata <= take_dma ? {24'd0,dma_wdata} : walker_valid ? walker_write_data : request_data;
                paged_split <= crosses_page && !take_dma && !walker_valid;
                second_page <= data_phys[1][31:12];
                // A valid CPU operand has a contiguous mask 1, 3 or F.
                split <= !take_dma && !walker_valid && crosses_word && (crosses_page ||
                                       kind(request_lookup_addr) == DEVICE);
                index <= 0;
                assembled <= 0;
            end
            TRANSFER, MMIO_RESPONSE: begin
                if (mmio_accept && !store && !mmio_rvalid) phase <= MMIO_RESPONSE;
                if (finished) begin
                    if (last && stage_read) begin
                        assembled <= result;
                        phase <= CPU_READ_RESPONSE;
                    end else if (last) begin
                        phase <= AVAILABLE;
                        posted <= 0;
                    end
                    else begin
                        phase <= TRANSFER;
                        index <= index + 1'b1;
                        assembled <= result;
                    end
                end
            end
            CPU_READ_RESPONSE: phase <= AVAILABLE;
            default: phase <= AVAILABLE;
        endcase
    end
    assign idle = phase == AVAILABLE && cache_idle && !walk_pending && !pending_cpu;
    assign av_address = RAM_BASE[31:4] + 28'(ram_line);
    // Without paging the page map gives each address back as it is, and a
    // request is otherwise the same.
    wire [31:0] request_lookup_addr = physical(data_phys[0],a20m);
    // A contained read cannot cross a line or page. On the CPU grant edge,
    // reuse an already warm synchronous lookup only after translation,
    // permissions and RAM arbitration have selected this exact address.
    wire early_cpu_read = phase==AVAILABLE && pending_cpu && request_early_line &&
                          !take_dma && !walker_valid && !cpu_fault && data_hit[0] &&
                          !data_denied[0] && kind(request_lookup_addr)==RAM;
    // The 256 KiB D-cache index includes six bits above the 4 KiB page
    // offset. Predict only those six bits while capturing the linear request.
    // The translated index, physical tag and permissions qualify every reply.
    (* ramstyle = "MLAB, no_rw_check" *) logic [5:0] set_color_xor [64];
    initial for (int n = 0; n < 64; n++) set_color_xor[n] = 6'd0;
    // The early load's own registers. A line that cannot hold all of its
    // bytes is never read for it.
    logic early_valid, early_inline, early_pair, early_store, early_intent;
    logic [3:0] early_second;
    wire inline_early = inline_operand(cpu_early_be, cpu_early_addr[3:0]);
    always_ff @(posedge clk) begin
        early_valid <= !reset && !hold && cpu_early && inline_early;
        early_pair <= cpu_early_pair;
        early_store <= cpu_early_write;
        early_intent <= cpu_early_intent;
        early_addr <= cpu_early_addr;
        early_second <= cpu_early_second;
    end
    // A pending load has the line read and its comparison. Registered state
    // alone gives them to the early load otherwise.
    assign early_alone = early_valid && !(pending_cpu && request_early_line);
    assign early_share = early_valid && !(pending_cpu && !request_early_line && !request_inline_store);
    wire [31:0] early_lookup_addr = physical(data_phys[1],a20m);
    // A committed store the buffer did not take on its first clock is in
    // no line and in no buffer, and its owner no longer orders loads behind
    // it: none is answered until it is taken. On its first clock the loads
    // read beside it are those its owner saw in flight as it committed.
    wire early_only_read = early_alone && early_share && !early_store && !commit_held &&
                           (phase==AVAILABLE || posted) && !take_dma && !walker_valid &&
                           data_readable[1] && (!early_intent || data_writable[1]) &&
                           kind(early_lookup_addr)==RAM;
    wire early_promise = early_valid && early_store && early_share && data_writable[1] &&
                         (kind(early_lookup_addr)==RAM || early_posted);
    wire early_posted = early_intent && kind(early_lookup_addr)==DEVICE;
    wire [5:0] color_wr_idx = early_alone ? early_addr[17:12] : request_addr[17:12];
    wire [5:0] color_wr_val = (early_alone ? early_lookup_addr[17:12] : request_lookup_addr[17:12]) ^ color_wr_idx;
    always_ff @(posedge clk) begin
        if (!reset && (early_cpu_read || early_only_read))
            set_color_xor[color_wr_idx] <= color_wr_val;
    end
    // An announced or pending load, a bus transfer and a walk read the cache
    // first. A store reads nothing, so an early load is read beside one.
    wire early_lookup = cpu_early && !cpu_early_write && !hold && !(read_announced && !cpu_announce_write) && (phase == AVAILABLE || posted) &&
                        !take_dma && !walker_valid && !(pending_cpu && !request_write);
    // The clock returning registered read data needs no further lookup, and
    // it is the clock on which the next announcement can arrive. Registered
    // state alone selects the announced address for the synchronous read.
    wire read_returning = owns_cpu &&
                          (phase == CPU_READ_RESPONSE || (phase == TRANSFER && ram_read_done));
    // An announcement arrives on the clock its predecessor completes, and
    // is the next synchronous read whatever that predecessor was. With no
    // request pending, only a request presented on this clock can use the
    // read, so the address on the handshake is read whether or not it is
    // valid.
    wire [31:0] predict_src = early_lookup ? cpu_early_addr :
                              (read_announced || read_returning) ? cpu_announce_addr :
                              cpu_addr;
    wire [5:0] predicted_color = set_color_xor[predict_src[17:12]] ^ predict_src[17:12];
    wire [31:0] predicted_va = {predict_src[31:18], predicted_color, predict_src[11:0]};
    wire [31:0] lookup_addr = (early_lookup || read_announced || read_returning) ? predicted_va :
        phase != AVAILABLE ? pa :
        take_dma ? {8'd0,dma_addr} :
        walker_valid ? physical(walker_addr,a20m) :
        !pending_cpu ? predicted_va : request_lookup_addr;
    // An in-line paged store can present the translated payload to the existing
    // Avalon write holding register on the CPU grant edge. Its response still
    // requires acceptance of the external write during TRANSFER.
    // Phase selects the pending payload before permission and arbitration
    // settle. Only grant_store can admit it to the holding register.
    wire grant_payload = phase == AVAILABLE;
    wire grant_store = grant_payload && pending_cpu && request_inline_store &&
                       !take_dma && !walker_valid && !translation_flush && !cpu_fault &&
                       data_hit[0] && !data_denied[0] && kind(request_lookup_addr) == RAM;
    wire grant_detached = grant_store && request_detach && (!request_near || request_commit);
    // A committed store to video memory moves into the transfer registers,
    // which hold it until the device has taken it, so it keeps its place
    // among the requests behind it.
    wire grant_posted = grant_payload && pending_cpu && request_commit && !take_dma && !walker_valid &&
                        kind(request_lookup_addr) == DEVICE;
    assign commit_done = (grant_detached && ram_store_taken && request_commit) || grant_posted;
    assign detached_store = grant_detached && ram_store_taken && !request_commit;
    wire grant_store_pair = grant_detached && request_store_pair;
    assign cpu_pair_done = (request_early_done && request_pair) || (detached_store && request_store_pair);
    assign cpu_early_pair_done = cpu_early_hit && early_pair && !(early_store && early_posted);
    pcp5_ram #(.LINE_BITS(RAM_LINE_BITS),.WB_CAP(WB_CAP),.WB_COMBINE(WB_COMBINE),.WRITE_BACK(WRITE_BACK)) ram (
        .clk,.reset,.flush,.idle(cache_idle),
        .if_valid(fetch_request && if_cached && !hold),.if_line(fetch_line[RAM_LINE_BITS-1:0]),.if_lookup_line(fetch_lookup_line[RAM_LINE_BITS-1:0]),
        .if_ready(cache_if_ready),.if_data(cache_if_data),
        .if_beat_data(cache_if_beat_data),.if_beat_exact(cache_if_beat_exact),
        .d_valid((phase == TRANSFER && cacheable) || grant_store),.d_write((phase == TRANSFER && store) || grant_store),
        .d_addr(grant_payload ? request_lookup_addr : pa),.d_prefetch_line(lookup_addr[RAM_LINE_BITS+3:4]),
        .d_early_read(early_cpu_read || early_only_read),
        .d_early_line(early_alone ? early_lookup_addr[RAM_LINE_BITS+3:4] : request_lookup_addr[RAM_LINE_BITS+3:4]),
        .d_early_offset(early_alone ? early_addr[3:0] : request_addr[3:0]),
        .d_early_fast(early_alone || request_fast),.d_early_done(ram_early_done),.d_early_rdata(ram_early_rdata),
        .d_early_second(early_alone ? early_second : request_second),.d_early_second_rdata(cpu_second_rdata),
        .d_store_pair(grant_store_pair),.d_store_second(request_second),.d_second_wdata(request_second_data),
        .d_wdata(grant_payload ? request_data : split ? {24'd0,byte_wdata} : wdata),
        .d_be(grant_payload ? request_be : split ? 4'd1 : enables),
        .d_ready(ram_ready),.d_read_done(ram_read_done),.d_store_taken(ram_store_taken),
        .store_pending(ram_store_pending),.store_room(cpu_store_room),.acked_pending,.acked_line,.d_detach(grant_detached),.d_rdata(ram_rdata),
        .snoop(1'b0),.snoop_line(RAM_LINE_BITS'(0)),.store_pulse,.store_line,
        .av_address(ram_line),.av_read,.av_write,.av_be,.av_burst,.av_wdata,.av_wait,.av_rvalid,.av_rdata
    );
`ifndef SYNTHESIS
    // An announced request replaces only a completing one, and the
    // handshake then presents exactly that request.
    logic announced;
    always_ff @(posedge clk) begin
        announced <= !reset && capture_announced;
        if (!reset) begin
            assert (!(current_fetch_fault && walk_request && walk_ready && walk_fetch));
            assert (!capture_announced || !pending_cpu || cpu_ready || commit_done);
            // A commit comes only with the first clock of an announced store
            // in one line, and never faults.
            assert (!cpu_commit || (pending_cpu && request_data_live && cpu_valid && request_inline_store &&
                                    request_detach));
            assert (!(pending_cpu && request_commit) || !cpu_fault);
            assert (!ram_early_done || !walker_ready);
            assert (!early_cpu_read || !early_only_read);
            assert (!announced || (cpu_valid && cpu_addr == request_addr && cpu_be == request_be &&
                                   cpu_write == request_write && (cpu_write || cpu_write_intent) == request_write_access &&
                                   cpu_span == 0));
        end
    end
`endif
endmodule

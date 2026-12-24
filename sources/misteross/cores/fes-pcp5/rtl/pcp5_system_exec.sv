// SPDX-License-Identifier: MIT
// Start at the PC reset vector. The scalar sequencer and the 32-bit fast path
// use a single architectural integer register file and EFLAGS. A transfer of
// ownership occurs after the code/data/stack descriptors have been checked.
// U/V keeps EIP and effective addresses relative to their common base.
module pcp5_system_exec (
    input logic clk, reset, pair_enable,
    input logic irq_enter,
    input logic [7:0] irq_vector,
    output logic irq_shadow, protected_irq_enable, x87_irq13,
    output logic [7:0] last_vector,
    // eip addresses the fetched head. commit_eip is the oldest instruction
    // not yet retired, which differs while speculative is high.
    output logic [31:0] fetch_addr, eip, commit_eip, fetch_base,
    input logic [127:0] insn_bytes,
`ifdef PCP5_HIGH_CLOCK
    output logic [4:0] scalar_fetch_low,
    input logic [71:0] scalar_meta_bytes,
`endif
    input logic [4:0] insn_count,
    input logic [127:0] insn_head_line, insn_ahead_line,
    input logic [5:0] insn_extent,
    input logic insn_any, insn_full, insn_locked,
    input logic [4:0] insn_held_count,
    // The line the fetch window takes on this edge, holding pc or following
    // the line that does.
    input logic insn_arriving_head, insn_arriving_ahead,
    input logic [127:0] insn_arriving_line,
    // The window holds the line after pc's as well.
    input logic insn_ahead_held,
    input logic front_block, fetch_invalidate,
    output logic [4:0] fetch_required,
    // The fast head will transfer to this line of the page of fetch_addr.
    output logic fetch_target_valid,
    output logic [7:0] fetch_target,
    // The next packet is guessed to jump to this line of the page of
    // fetch_addr; guess_holds while that packet is the head. guess_read: the
    // instruction cache read the line for the guess on the clock before, and
    // guess_ready says guess_line is it.
    output logic guess_valid, guess_holds,
    output logic [7:0] guess_target,
    input logic guess_read, guess_ready,
    input logic [127:0] guess_line,
    // mem_fetch_hold marks a request whose owner still decodes from the
    // fetched head. speculative marks a fetch PC ahead of the committed one.
    output logic mem_valid, mem_write, mem_write_intent, mem_lock, mem_user, mem_fetch_hold, speculative,
    // The fast engine's store on this clock is complete and takes no reply.
    output logic mem_commit,
    input logic mem_store_busy, mem_store_room,
    output wire mem_probe,
    output logic [31:0] mem_addr, mem_wdata,
    output logic [3:0] mem_be,
    output logic [6:0] mem_span,
    // A flat integer transfer one clock before its mem_valid.
    output logic mem_announce, mem_announce_write, mem_announce_write_intent, mem_announce_void,
    output logic [31:0] mem_announce_addr,
    output logic [3:0] mem_announce_be,
    output logic mem_announce_pair,
    output logic [3:0] mem_announce_second,
    output logic [31:0] mem_second_wdata,
    input logic mem_pair_done,
    input logic [31:0] mem_second_rdata,
    // A load the fast engine sends ahead of the instructions before it. It
    // has no effect, and mem_early_hit a fixed count of clocks later says
    // the reply's data answers it, mem_early_pair its second load too.
    // mem_early_void: those sent and not yet used may have read too soon.
    // mem_early_write: a store, sent for a promise that it can be
    // committed. mem_early_intent: the load is a read-modify-write's.
    output logic mem_early, mem_early_dual, mem_early_write, mem_early_intent,
    output logic [31:0] mem_early_addr,
    output logic [3:0] mem_early_be, mem_early_second,
    input logic mem_early_hit, mem_early_pair, mem_early_void,
    input logic mem_ready, mem_fault,
    input logic [31:0] mem_rdata,
    // The response without the same-clock answer to an announced load. Only
    // the integer pipes and the string loop announce, so the scalar
    // sequencer and x87 transfers take this pair.
    input logic mem_late_ready,
    input logic [31:0] mem_late_rdata,
    input logic fetch_exception,
    input logic [31:0] fault_linear,
    input logic [3:0] fault_code,
    output logic io_valid, io_write,
    output logic [15:0] io_port,
    output logic [1:0] io_size,
    output logic [31:0] io_wdata,
    input logic io_ready,
    input logic [31:0] io_rdata,
    output logic stopped, flat_active, boundary,
    output logic [1:0] stop_reason, retire_count,
    input logic [2:0] debug_reg,
    output logic [31:0] debug_data, eflags,
    output logic [15:0] cs,
    output logic [31:0] cr0, cr3, cr4,
    output logic tlb_flush
);
`ifdef PCP5_HIGH_CLOCK
    localparam bit STAGE_FP_GEOMETRY = 1;
`else
    localparam bit STAGE_FP_GEOMETRY = 0;
`endif
    logic [31:0] boot_fetch, boot_ip, handoff_pc, flat_fetch, flat_commit, cs_base, cs_limit, ds_base;
    logic [31:0] ds_limit, bounded_offset;
    logic [6:0] bounded_size;
    logic bounded_x87, fp_mem_ss, fp_mem_valid, flat_discard;
    logic scalar_x87_active, scalar_x87_limit_fault;
    pcp5_fp_format_pkg::scalar_x87_t scalar_x87;
    logic [31:0] scalar_x87_base;
    logic [6:0] scalar_x87_span;
    logic scalar_x87_tword;
    logic handoff, handoff_next, boot_stop, boot_retire, flat_stop, boot_boundary, fast_fp_busy, wide_operand_active, flat_fp_unavailable;
    logic fp_error_pending, flat_fp_error_wait;
    logic [1:0] boot_reason, flat_reason, flat_retire;
    logic gpr_we, flags_we;
    logic [2:0] write_reg, read_a, read_b;
    logic [31:0] write_data, write_flags, operand_a, operand_b;
    logic flat_mem, flat_store, boot_mem, boot_store;
    logic [31:0] flat_addr, boot_addr, flat_wdata, boot_wdata;
    logic [3:0] flat_be, boot_be;
    logic [15:0] ds_sel, ss_sel;
    logic boot_mem_user, boot_write_intent;
    logic [6:0] flat_span, boot_span;
    logic [4:0] flat_need, boot_need;
    wire [32:0] to_code_end = {1'b0,cs_limit} - {1'b0,flat_fetch};
    wire [5:0] code_room = to_code_end[32] ? 6'd0 :
                           |to_code_end[31:5] ? 6'd32 :
                           {1'b0,to_code_end[4:0]} + 6'd1;
    logic front_claimed, flat_start, flat_finish, flat_pair, flat_fp, integer_busy, fp_owner;
    // The fast engine resumes on the clock a reclaimed instruction retires,
    // rather than a clock later when the scalar sequencer reports it.
    wire resume = handoff || handoff_next;
    // A REP MOVSD admission in the fast engine. It claims no head, and the
    // registers it owns are architectural only once it has written them back.
    logic string_plain, string_plain_q, string_busy, string_partial;
    always_ff @(posedge clk) string_plain_q <= string_plain;
    logic [3:0] flat_fp_length;
    // Decode reads one registered packet: the bytes at head_eip with their
    // fetched count, segment room and first length. While it decodes, the
    // packets that would follow it alone or as a pair are cut directly from
    // the raw head and ahead lines, and the one decode took becomes the next
    // head. A transfer elsewhere leaves a head that is not at pc, replaced
    // from the live lines.
    function automatic logic [4:0] remaining_at(input logic [5:0] total, input logic [4:0] step);
        logic [5:0] rem;
        if (total <= {1'b0,step}) return 5'd0;
        rem = total - {1'b0,step};
        return rem >= 6'd16 ? 5'd16 : rem[4:0];
    endfunction
    function automatic logic [127:0] cut_line_bytes(
        input logic [127:0] hline, aline, input logic [4:0] off
    );
        logic [127:0] merged;
        for (int k = 0; k < 16; k++)
            merged[k*8+:8] = (!off[4] && 4'(k) >= off[3:0]) ? hline[k*8+:8] : aline[k*8+:8];
        return 128'({merged, merged} >> {off[3:0], 3'b000});
    endfunction
    logic head_valid;
    logic [31:0] head_eip;
    logic [127:0] head_bytes;
    logic [4:0] head_count, head_room;
    logic [3:0] head_length;
    pcp5_fp_geometry_pkg::geometry_t head_fp_geometry;
    // A line reaches the head on the edge the window takes it. The line
    // holding pc gives a head as far as its own end, or a whole one if the
    // window already holds the line after it. That line, as it arrives,
    // completes a head at pc that ended there, or the packet that follows
    // the one instruction or the pair decode took from that head.
    wire [3:0] arriving_offset = fetch_addr[3:0];
    wire [4:0] arriving_count = 5'd16 - {1'b0,arriving_offset};
    wire [4:0] arriving_head_count = insn_ahead_held ? 5'd16 : arriving_count;
    wire [127:0] next_head_line  = insn_any ? insn_head_line : insn_arriving_line;
    wire [127:0] next_ahead_line = insn_ahead_held ? insn_ahead_line :
                                   insn_arriving_ahead ? insn_arriving_line : 128'd0;
    // An operand owns its packet until the completion edge clears the claim.
    wire front_matches = head_valid && (front_claimed || head_eip == flat_fetch);
    wire [127:0] front_bytes = head_bytes;
    wire [4:0] front_count = head_count, front_room = head_room;
    wire [3:0] front_u_length = head_length;
    wire pcp5_fp_geometry_pkg::geometry_t selected_fp_geometry = head_fp_geometry;
    // The head's own length, or its x87 length, reaches the packet after it;
    // that packet's length reaches the one after a pair. Decode takes no more
    // than the sixteen bytes of the head, so both start in these two lines.
    wire [3:0] step_one = flat_fp ? flat_fp_length : head_length;
    wire [39:0] v_head_tap = 40'(head_bytes >> {head_length, 3'b000});
    wire [3:0] v_head_length;
    pcp5_u_length v_head_predecode (.bytes(v_head_tap), .u_length(v_head_length));
    wire [3:0] second_step = flat_fp ? 4'd2 : v_head_length;
    wire [4:0] step_two = {1'b0, step_one} + {1'b0, second_step};
    wire head_ends_line = front_matches && head_count == arriving_count;
    wire join_head = insn_arriving_ahead && head_ends_line && head_count != 5'd16;
    wire join_next = insn_arriving_ahead && head_ends_line;
    // A jump leaves a head that is not at pc. The packet before it names its
    // target from the last time, whose line is read while that packet
    // decodes, and the head at the target is cut in place of the one at pc
    // while the jump itself does. It is taken as the jump issues, on the word
    // of the branch counter. Nothing checks the guess here: a head from a
    // wrong one is not at pc and is replaced as any other. Its line is read
    // for the page named beside it, within the code segment.
    logic jump_valid, jump_always, jump_likely, guess_always, guess_room, code_aligned;
    logic [11:0] jump_target, guess_low;
    logic [19:0] guess_page;
    wire take_guess = guess_holds && guess_read && guess_ready && guess_room && (guess_always || jump_likely);
    wire [4:0] guess_count = 5'd16 - {1'b0,guess_low[3:0]};
    assign guess_valid = flat_active && code_aligned && (guess_holds || jump_valid);
    assign guess_target = guess_holds ? guess_low[11:4] : jump_target[11:4];
    always_ff @(posedge clk) begin
        code_aligned <= cs_base[11:0] == 0;
        guess_page <= flat_fetch[31:12];
        guess_room <= cs_limit[31:12] > flat_fetch[31:12];
        if (!guess_holds) begin
            guess_low <= jump_target;
            guess_always <= jump_always;
        end
        // The jump is the packet that follows this one, and stays until it
        // issues. A head that must be cut again needs the guess's place.
        guess_holds <= !reset && !reclaim && guess_valid && !front_claimed && !flat_start &&
                       (guess_holds ? !flat_finish && front_matches && head_count == 5'd16 :
                                      flat_finish && !flat_target_valid);
    end
    // The heads at pc, after this one, and after a pair, cut side by side
    // directly from the raw head/ahead lines in one byte-rotate each. Decode
    // says last whether it paired, so flat_pair only picks one at the head regs.
    wire [127:0] tap0_bytes = cut_line_bytes(guess_holds ? guess_line : next_head_line, next_ahead_line,
                                             {1'b0, guess_holds ? guess_low[3:0] : arriving_offset});
    (* keep *) wire [127:0] single_head_bytes = cut_line_bytes(next_head_line, next_ahead_line, {1'b0, arriving_offset} + {1'b0, step_one});
    (* keep *) wire [127:0] pair_head_bytes = cut_line_bytes(next_head_line, next_ahead_line, {1'b0, arriving_offset} + step_two);
    (* keep *) wire [31:0] single_head_eip = flat_fetch + 32'(step_one);
    (* keep *) wire [31:0] pair_head_eip = flat_fetch + 32'(step_two);
    wire [4:0] tap0_count = insn_extent >= 6'd16 ? 5'd16 : insn_extent[4:0];
    wire [4:0] tap0_room = code_room >= 6'd16 ? 5'd16 : code_room[4:0];
    (* keep *) wire [4:0] single_head_count = remaining_at(insn_extent, {1'b0, step_one});
    (* keep *) wire [4:0] pair_head_count = remaining_at(insn_extent, step_two);
    // The line holding pc may itself be arriving as a guessed head issues.
    wire [5:0] arriving_extent = {insn_ahead_held, !insn_ahead_held, 4'd0} - {2'b0, arriving_offset};
    wire [4:0] single_next_count = join_next ? 5'd16 : insn_arriving_head ? remaining_at(arriving_extent, {1'b0, step_one}) :
                                                                            single_head_count;
    wire [4:0] pair_next_count = join_next ? 5'd16 : insn_arriving_head ? remaining_at(arriving_extent, step_two) :
                                                                          pair_head_count;
    (* keep *) wire [4:0] single_head_room = remaining_at(code_room, {1'b0, step_one});
    (* keep *) wire [4:0] pair_head_room = remaining_at(code_room, step_two);
    wire [3:0] tap0_length, single_head_length, pair_head_length;
    pcp5_u_length tap0_predecode (.bytes(tap0_bytes[39:0]), .u_length(tap0_length));
    pcp5_u_length single_predecode (.bytes(single_head_bytes[39:0]), .u_length(single_head_length));
    pcp5_u_length pair_predecode (.bytes(pair_head_bytes[39:0]), .u_length(pair_head_length));
    pcp5_fp_geometry_pkg::geometry_t tap0_fp_geometry, single_head_fp_geometry, pair_head_fp_geometry;
    if (STAGE_FP_GEOMETRY) begin : tap_x87
        wire [4:0] tap0_fp_count = guess_holds ? guess_count : insn_arriving_head ? arriving_head_count : join_head ? 5'd16 : tap0_count;
        wire [4:0] tap0_fp_room = guess_holds ? 5'd16 : join_head ? head_room : tap0_room;
        pcp5_fp_geometry tap0_decode (.bytes(tap0_bytes[31:0]),
            .count(tap0_fp_count), .room(tap0_fp_room), .geometry(tap0_fp_geometry));
        pcp5_fp_geometry single_decode (.bytes(single_head_bytes[31:0]),
            .count(single_next_count), .room(single_head_room), .geometry(single_head_fp_geometry));
        pcp5_fp_geometry pair_decode (.bytes(pair_head_bytes[31:0]),
            .count(pair_next_count), .room(pair_head_room), .geometry(pair_head_fp_geometry));
    end else begin : no_tap_x87
        assign tap0_fp_geometry = '0;
        assign single_head_fp_geometry = '0;
        assign pair_head_fp_geometry = '0;
    end
    wire front_visible = flat_active && front_matches &&
                         (front_claimed || !(front_block || fetch_invalidate));
    wire [4:0] fast_raw_count = front_visible ? front_count : 5'd0;
    // Decode the saved x87 bytes within the segment limit while fetch
    // permission is being checked. Only packet_admit can grant new work.
    wire [4:0] fp_decode_count = front_count < front_room ? front_count : front_room;
    wire [4:0] fast_count = front_visible ? fp_decode_count : 5'd0;
    wire [7:0] first_opcode = front_bytes[7:0];
    wire [7:0] cw_modrm = front_bytes[23:16];
    wire cw_prefix = fp_decode_count >= 2 && front_bytes[15:0] == 16'hd966 &&
                     (fp_decode_count == 2 || (cw_modrm[7:6] != 3 && (cw_modrm[5:3] inside {3'd5,3'd7})));
    wire x87_opcode = STAGE_FP_GEOMETRY ? selected_fp_geometry.x87_opcode :
                      first_opcode[7:3]==5'b11011 || first_opcode==8'h9b || cw_prefix;
    wire allow_fast_head = !bounded_x87 || x87_opcode || wide_operand_active;
    // The fetch PC runs ahead of the packet in integer execute. Nothing
    // about the head at that PC is architectural until execute is empty.
    assign speculative = flat_active && integer_busy;
    wire code_limit_fault = flat_active && !integer_busy &&
                            (code_room == 0 || (allow_fast_head && fast_raw_count != 0 && flat_need > front_room));
    wire bounded_code_fault = bounded_x87 && code_limit_fault && protected_irq_enable;
    wire [6:0] fp_last_byte = bounded_size - 7'd1;
    wire [32:0] fp_mem_last = {1'b0,bounded_offset} + {26'd0,fp_last_byte};
    wire bounded_operand_fault = flat_active && bounded_x87 && fp_mem_valid &&
                                 fp_mem_last>{1'b0,ds_limit};
    wire use_fp_port = flat_active || scalar_x87_active;
    assign mem_span = use_fp_port ? flat_span : boot_span;
    logic boot_shadow, flat_shadow, flat_stopped;
    // Keep decode and address generation in U/V. A system instruction the
    // scalar sequencer implements may reclaim the shared register file after
    // U stops at that instruction. Drain older x87 status before reclaim.
    wire operand_prefix = first_opcode == 8'h66;
    wire [7:0] opcode = operand_prefix ? front_bytes[15:8] : first_opcode;
    wire [7:0] second_opcode_byte = operand_prefix ? front_bytes[23:16] : front_bytes[15:8];
    wire [7:0] third_opcode_byte = operand_prefix ? front_bytes[31:24] : front_bytes[23:16];
    wire [4:0] opcode_count = operand_prefix ? 5'd2 : 5'd1;
    wire memory_mode = second_opcode_byte[7:6]!=3;
    // The pipes run byte and dword read-modify-writes. A word one costs the
    // Pentium a prefix decode clock more, so the sequencer runs it.
    wire word_memory_alu_head = operand_prefix && memory_mode &&
                                ((opcode[7:6]==0 && opcode[2:1]==0 && opcode[5:3]!=7) ||
                                 ((opcode inside {8'h80,8'h81,8'h83}) && second_opcode_byte[5:3]!=7) ||
                                 (opcode[7:1]==7'h7f && second_opcode_byte[5:4]==0));
    wire memory_stack_head = !operand_prefix && memory_mode &&
                            ((opcode==8'hff && second_opcode_byte[5:3]==6) ||
                             (opcode==8'h8f && second_opcode_byte[5:3]==0));
    wire near_transfer_head = opcode==8'hff && (second_opcode_byte[5:3] inside {3'd2,3'd4});
    wire far_transfer_head = opcode==8'hff && memory_mode &&
                             (second_opcode_byte[5:3] inside {3'd3,3'd5});
    wire segment_stack_head = opcode[7:5]==0 && opcode[2:1]==3 && opcode!=8'h0f;
    wire divide_head = !operand_prefix && opcode==8'hf7 && second_opcode_byte[5:4]==3;
    wire immediate_multiply_head = !operand_prefix && (opcode inside {8'h69,8'h6b});
    wire modrm_multiply_head = !operand_prefix &&
                              ((opcode==8'hf7 && second_opcode_byte[5:4]==2) ||
                               (opcode==8'h0f && second_opcode_byte==8'haf));
    wire double_shift_head = fast_raw_count>opcode_count+1'b1 && opcode==8'h0f && third_opcode_byte[7:6]==3 &&
                             (second_opcode_byte inside {8'ha4,8'ha5,8'hac,8'had});
    wire shift_head = (opcode[7:1]==7'h60 || opcode[7:2]==6'h34) &&
                      ((second_opcode_byte[5:3] inside {3'd4,3'd5,3'd7}) ||
                       (!memory_mode && (second_opcode_byte[5:4]==2'b00 ||
                        (opcode[7:1]==7'h68 && second_opcode_byte[5:4]==2'b01))));
    wire bit_test_head = fast_raw_count>opcode_count+1'b1 && opcode==8'h0f &&
                         ((second_opcode_byte & 8'he7)==8'ha3 || (second_opcode_byte==8'hba && third_opcode_byte[5]));
    wire scalar_prefix_head = opcode inside {8'h26,8'h2e,8'h36,8'h3e,8'h64,8'h65,8'h67,8'hf0};
    function automatic logic is_buffer_string_opcode(input logic [7:0] op);
        return op[7:1] inside {7'h52,7'h53,7'h55,7'h57};
    endfunction
    wire string_head = is_buffer_string_opcode(opcode);
    wire repeated_string_head = (opcode inside {8'hf2,8'hf3}) &&
                                (is_buffer_string_opcode(second_opcode_byte) ||
                                 (!operand_prefix && second_opcode_byte==8'h66 &&
                                  fast_raw_count>=3 && is_buffer_string_opcode(front_bytes[23:16])));
    wire system_head = (fast_raw_count >= opcode_count &&
                        (string_head || opcode[7:1]==7'h56 || segment_stack_head || immediate_multiply_head || scalar_prefix_head ||
                         (opcode[7:3]==5'b10010 && opcode[2:0]!=0) ||
                         (opcode[7:2] inside {6'h39,6'h3b}) ||
                         (opcode inside {8'h60,8'h61,8'h8c,8'h8e,8'h9a,8'h9c,8'h9d,8'hc8,8'hca,8'hcb,8'hcd,8'hcf,
                                         8'hd5,8'hd7,8'hea,8'hf5,8'hf8,8'hf9,8'hfa,8'hfb}))) ||
                       (fast_raw_count > opcode_count && (word_memory_alu_head || memory_stack_head ||
                        opcode[7:1]==7'h43 || opcode[7:2]==6'h38 ||
                        near_transfer_head || far_transfer_head ||
                        divide_head || modrm_multiply_head || shift_head || double_shift_head || bit_test_head ||
                        repeated_string_head ||
                        (opcode == 8'h0f &&
                         (second_opcode_byte[7:4]==4'h9 || second_opcode_byte inside {8'h00,8'h01,8'h06,8'h20,8'h21,8'h22,8'h23,
                                                     8'ha0,8'ha1,8'ha8,8'ha9,8'hbc,8'hbd}))));
    logic stopped_system_head;
    always_ff @(posedge clk) begin
        if (reset || !flat_active) stopped_system_head <= 0;
        else if (!flat_stop) stopped_system_head <= system_head;
    end
    // The sequencer takes every instruction the pipes refuse, and stops the
    // CPU itself on one it does not run either. stopped_system_head names the
    // heads the pipes are known to refuse before they stop on them. Pipes
    // held at an x87 instruction by a pending exception have refused nothing:
    // they wait for the exception's own route.
    wire awaiting_scalar = flat_active &&
                           ((flat_stop && flat_reason == 1 &&
                             (stopped_system_head || !(flat_fp_error_wait || flat_fp_unavailable))) ||
                            (fast_raw_count != 0 && !allow_fast_head));
    logic flat_fault_pending;
    logic [7:0] flat_fault_vector;
    logic [31:0] flat_fault_linear;
    logic [3:0] flat_fault_code;
    wire reclaim_exception = flat_fault_pending || bounded_code_fault ||
                             (fetch_exception && !flat_stop && !wide_operand_active && !integer_busy);
    wire [7:0] reclaim_vector = flat_fault_pending ? flat_fault_vector :
                                 bounded_code_fault ? 8'd13 : 8'd14;
    wire reclaim_fp_unavailable = flat_fp_unavailable && protected_irq_enable;
    wire reclaim_fp_error = flat_fp_error_wait && cr0[5] && protected_irq_enable;
    // A store the pipes committed has had no reply: it may still be on its
    // way to the memory unit, or waiting there for the write buffer, with
    // the promise of its translation. The sequencer alone changes what a
    // translation depends on (CR0, CR3, CR4, the privilege level, a TLB
    // flush), so it is given nothing until that store has been taken: not on
    // the clock after a store's announcement, which is the only clock the
    // pipes commit one, nor on the clock after a commit, when the memory
    // unit has not yet said whether it took the store, nor while it says it
    // holds one. Interrupts wait as the others do, through boundary.
    logic store_announced, store_committed;
    always_ff @(posedge clk) begin
        store_announced <= !reset && flat_active && flat_announce && mem_announce_write;
        store_committed <= !reset && mem_commit;
    end
    wire commit_unsettled = store_announced || store_committed || mem_store_busy;
    wire reclaim = (flat_active && irq_enter) ||
                   (!fast_fp_busy && !string_busy && !commit_unsettled && (awaiting_scalar ||
                   (flat_active && (reclaim_exception || reclaim_fp_unavailable || reclaim_fp_error))));
    assign x87_irq13 = fp_error_pending && !cr0[5];

    // Invalidation can precede completion by several cycles. Drop the
    // unissued head immediately without tearing down a claimed operand.
`ifdef PCP5_HIGH_CLOCK
    wire resume_head = 1'b0;
`else
    // The fast engine resumes at the instruction the window already shows
    // the scalar sequencer, so that is its head on its first clock.
    wire resume_head = !flat_active && resume;
`endif
    wire [32:0] to_resume_end = {1'b0,cs_limit} - {1'b0,handoff_pc};
    wire [4:0] resume_room = to_resume_end[32] ? 5'd0 : |to_resume_end[31:4] ? 5'd16 : to_resume_end[4:0] + 5'd1;
    always_ff @(posedge clk) begin
        if (reset || reclaim || (!flat_active && !resume_head)) begin
            head_valid <= 0;
            front_claimed <= 0;
            if (reset) head_length <= 4'd1;
        end else if (!flat_active) begin
            front_claimed <= 0;
            head_valid <= !front_block && !fetch_invalidate && tap0_count != 0;
            head_eip <= handoff_pc;
            head_bytes <= tap0_bytes;
            head_count <= tap0_count;
            head_room <= resume_room;
            head_length <= tap0_length;
        end else begin
            if (flat_finish) front_claimed <= 0;
            else if (flat_start) front_claimed <= 1;
            // A block hides a head nobody owns. An x87 head keeps its bytes
            // on the clock it claims them, and on the clock it announces a
            // store: that store is requested on the next clock, and claims
            // the head if it is not committed there.
            if (front_block || fetch_invalidate) begin
                if ((!front_claimed && !flat_start && !(flat_announce && mem_announce_write && fp_owner)) ||
                    flat_finish)
                    head_valid <= 0;
            end else if (flat_finish) begin
                // The byte extent and x87 interpretation are one snapshot.
                if (take_guess) begin
                    head_eip <= {guess_page, guess_low};
                    head_valid <= 1;
                    head_bytes <= tap0_bytes;
                    head_count <= guess_count;
                    head_room <= 5'd16;
                    head_length <= tap0_length;
                    if (STAGE_FP_GEOMETRY) head_fp_geometry <= tap0_fp_geometry;
                end else if (flat_pair) begin
                    head_eip <= pair_head_eip;
                    head_valid <= pair_next_count != 0;
                    head_bytes <= pair_head_bytes;
                    head_count <= pair_next_count;
                    head_room <= pair_head_room;
                    head_length <= pair_head_length;
                    if (STAGE_FP_GEOMETRY) head_fp_geometry <= pair_head_fp_geometry;
                end else begin
                    head_eip <= single_head_eip;
                    head_valid <= single_next_count != 0;
                    head_bytes <= single_head_bytes;
                    head_count <= single_next_count;
                    head_room <= single_head_room;
                    head_length <= single_head_length;
                    if (STAGE_FP_GEOMETRY) head_fp_geometry <= single_head_fp_geometry;
                end
            end else if (guess_holds) begin
                // The head at pc is not cut on this clock.
            end else if (!front_claimed && !flat_start && insn_arriving_head) begin
                head_valid <= 1;
                head_eip <= flat_fetch;
                head_bytes <= tap0_bytes;
                head_count <= arriving_head_count;
                head_room <= tap0_room;
                head_length <= tap0_length;
                if (STAGE_FP_GEOMETRY) head_fp_geometry <= tap0_fp_geometry;
            end else if (!front_claimed && !flat_start && join_head) begin
                head_bytes <= tap0_bytes;
                head_count <= 5'd16;
                head_length <= tap0_length;
                if (STAGE_FP_GEOMETRY) head_fp_geometry <= tap0_fp_geometry;
            end else if (!front_claimed && !flat_start && (!front_matches || head_count != tap0_count)) begin
                // Not at pc, or the window has since fetched more of it.
                head_valid <= tap0_count != 0;
                head_eip <= flat_fetch;
                head_bytes <= tap0_bytes;
                head_count <= tap0_count;
                head_room <= tap0_room;
                head_length <= tap0_length;
                if (STAGE_FP_GEOMETRY) head_fp_geometry <= tap0_fp_geometry;
            end
        end
    end
`ifndef SYNTHESIS
    // Verify the single-rotate raw-line cuts match the reference 256-bit
    // shifted window across every valid byte, and that the registered-head
    // V-length shortcut matches the live stream whenever a pair finishes.
    wire [255:0] ref_next_wide = {next_ahead_line, next_head_line};
    wire [255:0] ref_next_window = ref_next_wide >> {arriving_offset, 3'b000};
    wire [127:0] ref_tap0_bytes = ref_next_window[127:0];
    wire [127:0] ref_single_bytes = 128'(ref_next_window >> {step_one, 3'b000});
    wire [127:0] ref_pair_bytes = 128'(ref_next_window >> {step_two, 3'b000});
    wire [5:0] ref_next_extent = insn_arriving_head && !insn_ahead_held ? {1'b0, arriving_count} :
                                 insn_arriving_head || insn_arriving_ahead ? (6'd32 - {2'b0, arriving_offset}) : insn_extent;
    wire [127:0] ref_single_mask = ref_next_extent >= {2'b0, step_one} + 6'd16 ? '1 :
                                   ref_next_extent <= {2'b0, step_one} ? '0 :
                                   ~({128{1'b1}} << {(ref_next_extent - {2'b0, step_one}), 3'b000});
    wire [127:0] ref_pair_mask = ref_next_extent >= {1'b0, step_two} + 6'd16 ? '1 :
                                 ref_next_extent <= {1'b0, step_two} ? '0 :
                                 ~({128{1'b1}} << {(ref_next_extent - {1'b0, step_two}), 3'b000});
    wire [127:0] ref_tap0_mask = ref_next_extent >= 6'd16 ? '1 :
                                 ~({128{1'b1}} << {ref_next_extent, 3'b000});
    wire head_updates = !reset && !reclaim && flat_active && !(front_block || fetch_invalidate);
    // A guessed head that is at pc holds the bytes there.
    logic head_guessed;
    always_ff @(posedge clk) head_guessed <= head_updates && flat_finish && take_guess;
    always_ff @(posedge clk) begin
        if (head_updates && !guess_holds && !flat_finish && !front_claimed && !flat_start && (insn_arriving_head || join_head || !front_matches || head_count != tap0_count))
            assert ((tap0_bytes & ref_tap0_mask) == (ref_tap0_bytes & ref_tap0_mask));
        if (head_updates && flat_finish && !flat_pair && !take_guess)
            assert ((single_head_bytes & ref_single_mask) == (ref_single_bytes & ref_single_mask));
        if (head_updates && flat_finish && flat_pair && !take_guess)
            assert ((pair_head_bytes & ref_pair_mask) == (ref_pair_bytes & ref_pair_mask));
        if (head_updates && flat_finish && flat_pair && (insn_any || insn_arriving_head))
            assert (second_step == single_head_length);
        if (head_guessed && front_visible && (insn_any || insn_arriving_head))
            assert (((head_bytes ^ ref_tap0_bytes) & ~({128{1'b1}} << {head_count, 3'b000})) == 0);
        if (head_updates && flat_finish)
            assert ((flat_pair ? step_two : {1'b0, step_one}) <= head_count);
        if (head_updates && flat_finish && join_next)
            assert (remaining_at(ref_next_extent, flat_pair ? step_two : {1'b0, step_one}) == 5'd16);
    end
`endif

    always_ff @(posedge clk) begin
        if (reset || reclaim || !flat_active) flat_fault_pending <= 0;
        else if (protected_irq_enable &&
                 (bounded_operand_fault || (cr0[31] && flat_mem && !flat_discard && mem_ready && mem_fault))) begin
            // U may retire before a faulting V. Wait for the fast path's
            // registered EIP before handing this operand fault to the gate.
            flat_fault_pending <= 1;
            flat_fault_vector <= bounded_operand_fault ? (fp_mem_ss ? 8'd12 : 8'd13) : 8'd14;
            flat_fault_linear <= fault_linear;
            flat_fault_code <= bounded_operand_fault ? 4'd0 : fault_code;
        end
    end
    always_ff @(posedge clk) begin
        if (reset || reclaim) flat_active <= 0;
        else if (resume) flat_active <= 1;
    end
    always_ff @(posedge clk) begin
        if (reset) begin flat_shadow<=0; flat_stopped<=0; end
        else if (flat_active) begin
            if (flat_retire!=0) flat_shadow<=0;
            if (flat_stop && !flat_fp_error_wait) flat_stopped<=1;
        end else begin
            flat_stopped<=0;
            if (resume) flat_shadow<=boot_shadow;
        end
    end
    assign irq_shadow = flat_active ? flat_shadow && flat_retire==0 : boot_shadow;
    // The shadow covers exactly one instruction. Hold decode behind it until
    // it retires and a pending interrupt has had its boundary.
    wire shadow_packet = flat_shadow && integer_busy;
    assign boundary = flat_active ?
                      !flat_stopped && !stopped_system_head && !flat_fault_pending &&
                      !wide_operand_active && !fast_fp_busy && !string_busy && !integer_busy &&
                      !commit_unsettled : boot_boundary;
    assign fetch_addr = flat_active ? cs_base + flat_fetch : boot_fetch;
    assign eip = flat_active ? flat_fetch : boot_ip;
    assign commit_eip = flat_active ? flat_commit : boot_ip;
    assign fetch_base = cs_base;
    assign mem_valid = use_fp_port ? flat_mem && !bounded_operand_fault && !scalar_x87_limit_fault : boot_mem;
    assign mem_fetch_hold = mem_valid && (!flat_active || fp_owner);
    assign mem_write = use_fp_port ? flat_store : boot_store;
    logic flat_store_commit;
    assign mem_commit = use_fp_port && flat_store_commit;
`ifndef SYNTHESIS
    always_ff @(posedge clk) assert (reset || !flat_store_commit || (mem_valid && mem_write && use_fp_port));
`endif
    logic flat_write_intent;
    assign mem_write_intent = flat_active ? flat_write_intent : boot_write_intent;
    assign mem_user = flat_active ? cs[1:0]==3 : boot_mem_user;
    assign mem_addr = use_fp_port ? (scalar_x87_active ? scalar_x87_base : ds_base) + flat_addr : boot_addr;
    logic flat_announce;
    logic [31:0] flat_announce_addr;
    assign mem_announce = flat_active && flat_announce;
    // Two offsets share a line only if the segment base keeps its alignment.
    logic flat_announce_pair;
    assign mem_announce_pair = flat_announce_pair && ds_base[3:0] == 0;
    logic flat_early, flat_early_dual;
    assign mem_early = flat_active && flat_early;
    assign mem_early_dual = flat_early_dual && ds_base[3:0] == 0;
    // The fast engine adds ds_base itself, inside its address's carry chain.
    assign mem_announce_addr = flat_announce_addr;
    assign mem_wdata = use_fp_port ? flat_wdata : boot_wdata;
    assign mem_be = use_fp_port ? flat_be : boot_be;
    wire unhandled_fp_exception = (flat_fp_unavailable || flat_fp_error_wait) && !protected_irq_enable;
    wire pending_fp_exception = flat_fp_error_wait && protected_irq_enable;
    assign stopped = flat_active ?
                     (code_limit_fault && !bounded_code_fault) || unhandled_fp_exception ||
                     (flat_stop && !awaiting_scalar && !flat_fault_pending && !pending_fp_exception) : boot_stop;
    assign stop_reason = flat_active ? (code_limit_fault || unhandled_fp_exception ? 2'd3 : flat_reason) : boot_reason;
    assign retire_count = flat_active ? flat_retire : {1'b0,boot_retire};

    // Firmware runs on the slow sequencer. Latch its aligned instruction
    // before decode: the first executable P5 fit put fetch alignment,
    // scalar execution and the next architectural IP on one critical path.
    // A change of the live byte count marks a fill, invalidation or address
    // remap at this PC. A growing window preserves the registered prefix.
    // The fetch window already locks a pending memory access. I/O has its
    // own ready handshake, so retain the decoded packet across an I/O wait.
    logic [127:0] boot_bytes;
    logic [4:0] boot_count;
    logic [31:0] packet_pc;
    logic packet_valid, io_held, boot_code32;
    logic [1:0] packet_mode;
    // The packet's whole decoded shape, less its bytes, which the
    // sequencer takes from boot_bytes after the prefixes.
    pcp5_scalar_decode::header_t packet_header;
    // The sequencer decodes a virtual 8086 task's instructions in their
    // real-mode forms. A packet captured on the other side of an entry to or
    // exit from the task does not match.
    wire scalar_pm = cr0[0] && !eflags[17];
    wire [1:0] boot_mode = {scalar_pm, boot_code32};
`ifdef PCP5_HIGH_CLOCK
    // A scalar packet cannot capture while fast owns the fetch PC. Decode
    // metadata from a narrow tap whose index does not use the fast PC mux.
    assign scalar_fetch_low = cs_base[4:0] + boot_ip[4:0];
    wire pcp5_scalar_decode::header_t capture_header = pcp5_scalar_decode::decode_run({56'd0,scalar_meta_bytes}, scalar_pm, boot_code32);
    pcp5_scalar_decode::addr_shape_t packet_addr_shape;
`else
    wire pcp5_scalar_decode::header_t capture_header = pcp5_scalar_decode::decode_run(insn_bytes, scalar_pm, boot_code32);
`endif
    wire [4:0] boot_live_count = front_block ? 5'd0 : insn_count;
    // A gate may select a different code width at the same linear address.
    wire matching_packet = packet_valid && packet_pc == boot_fetch && packet_mode == boot_mode;
`ifdef PCP5_HIGH_CLOCK
    // A previous PC or mode's decoded length cannot request an ahead page.
    wire [4:0] scalar_need = matching_packet ? boot_need : 5'd0;
    logic packet_fits_head, packet_equals_head;
    wire [5:0] packet_capture_end = {1'b0,boot_live_count} + {2'b0,boot_fetch[3:0]};
    // At a matching linear PC an unlocked window has no bytes, only the
    // remaining head bytes, or all sixteen bytes. Record the comparison
    // with the head's extent on capture instead of comparing two live
    // counts before each issue. A held window uses its saved count directly,
    // even if its capture was for a different PC.
    wire boot_extent_enough = !front_block && (insn_locked ? insn_held_count >= boot_count :
                                               insn_any && (insn_full || packet_fits_head));
    wire boot_extent_changed = front_block || (insn_locked ? insn_held_count != boot_count :
                                                 !insn_any || (insn_full ? boot_count != 5'd16 : !packet_equals_head));
`else
    wire [4:0] scalar_need = boot_need;
    // An unlocked window has no bytes at pc, the rest of pc's line, or all
    // sixteen. Compare the saved count with each before the window says
    // which it is, as that follows the live instruction translation.
    wire [4:0] head_line_count = 5'd16 - {1'b0,fetch_addr[3:0]};
    wire boot_extent_enough = front_block || (!insn_locked && !insn_any) ? boot_count == 0 :
                              insn_locked ? insn_held_count >= boot_count :
                              insn_full || head_line_count >= boot_count;
    wire boot_extent_changed = front_block || (!insn_locked && !insn_any) ? boot_count != 0 :
                               insn_locked ? insn_held_count != boot_count :
                               insn_full ? boot_count != 5'd16 : head_line_count != boot_count;
`endif
    logic flat_target_valid;
    assign fetch_target_valid = flat_active && flat_target_valid;
    assign fetch_required = flat_active ? (front_visible && flat_need <= front_room ? flat_need : 5'd0) : scalar_need;
`ifdef PCP5_HIGH_CLOCK
    wire packet_reclaim = 1'b0;
`else
    // The head the fast engine stopped at is the window's live instruction
    // on the clock of the reclaim, so the sequencer starts with its packet.
    wire packet_reclaim = flat_active && reclaim;
`endif
    always_ff @(posedge clk) begin
        if (reset || (flat_active && !packet_reclaim)) begin
            packet_valid <= 0;
            io_held <= 0;
        end else begin
            io_held <= io_valid && !io_ready;
            if (flat_active || !matching_packet || boot_retire || (boot_boundary && !io_held && boot_extent_changed)) begin
                packet_valid <= boot_live_count != 0;
                packet_pc <= fetch_addr;
                boot_count <= boot_live_count;
                boot_bytes <= insn_bytes;
                packet_mode <= boot_mode;
                packet_header <= capture_header;
                packet_header.bytes <= '0;
`ifdef PCP5_HIGH_CLOCK
                packet_addr_shape <= pcp5_scalar_decode::decode_addr_shape(capture_header);
                packet_fits_head <= (packet_capture_end <= 6'd16);
                packet_equals_head <= (packet_capture_end == 6'd16);
`endif
            end
        end
    end
`ifndef SYNTHESIS
    // The sequencer runs the shape captured with the packet's bytes.
    pcp5_scalar_decode::header_t packet_check;
    always_comb begin
        packet_check = pcp5_scalar_decode::decode_run(boot_bytes, packet_mode[1], packet_mode[0]);
        packet_check.bytes = '0;
    end
    always_ff @(posedge clk)
        if (!reset && packet_valid) assert (packet_header == packet_check);
`endif
`ifdef PCP5_HIGH_CLOCK
    // Let the scalar length check use the saved count in parallel with live admission.
    wire scalar_admitted = matching_packet && !boot_retire && (io_held || boot_extent_enough);
`else
    wire [4:0] scalar_count = matching_packet && !boot_retire && (io_held || boot_extent_enough) ? boot_count : 5'd0;
`endif
    pcp5_boot16 scalar (
        .clk,.reset,.irq_enter,.irq_vector,.protected_irq_enable,.reclaim,.reclaim_during_rep(string_partial),.reclaim_ip(flat_fetch),.reclaim_shadow(flat_shadow),.irq_shadow(boot_shadow),.last_vector,.fetch_addr(boot_fetch),.insn_bytes(boot_bytes),.fetch_required(boot_need),.reg_a(read_a),.reg_b(read_b),
        .packet_header,.code32(boot_code32),
`ifdef PCP5_HIGH_CLOCK
        .insn_count(boot_count),.insn_admitted(scalar_admitted),.packet_addr_shape,
`else
        .insn_count(scalar_count),
`endif
        .reclaim_exception,.reclaim_vector,.reclaim_fp_unavailable,.reclaim_fp_error,.fetch_exception,
        .fault_linear(flat_fault_pending ? flat_fault_linear : fault_linear),
        .fault_code(flat_fault_pending ? flat_fault_code : bounded_code_fault ? 4'd0 : fault_code),
        .scalar_owner(!flat_active),.raw_data_a(operand_a),.raw_data_b(operand_b),.eflags,.scalar_gpr_we(gpr_we),.scalar_flags_we(flags_we),
        .scalar_gpr_addr(write_reg),.scalar_gpr_data(write_data),.scalar_flags_data(write_flags),
        .scalar_x87_active,.scalar_x87,.scalar_x87_base,.scalar_x87_span,.scalar_x87_tword,.scalar_x87_limit_fault,
        .scalar_x87_done(flat_retire!=0),.scalar_x87_stopped(flat_stop),
        .scalar_x87_unavailable(flat_fp_unavailable),.scalar_x87_error(flat_fp_error_wait),.scalar_x87_memory(fp_mem_valid),
        .mem_valid(boot_mem),.mem_write(boot_store),.mem_write_intent(boot_write_intent),.mem_lock,.mem_probe,
        .mem_user(boot_mem_user),.mem_be(boot_be),.mem_span(boot_span),.mem_addr(boot_addr),.mem_wdata(boot_wdata),
        .mem_ready(mem_late_ready),.mem_fault,.mem_rdata(mem_late_rdata),.io_valid,.io_write,.io_port,.io_size,.io_wdata,.io_ready,.io_rdata,
        .stopped(boot_stop),.boundary(boot_boundary),.stop_reason(boot_reason),.retired(boot_retire),.handoff,.handoff_next,.flat_pc(handoff_pc),
        .cs,.ds_sel,.ss_sel,.ip(boot_ip),.cr0,.cr2(),.cr3,.cr4,.tlb_flush,
        .cs_base,.cs_limit,.ds_base,.ds_limit,.bounded_x87,.string_plain,.ss_base(),.ds_full(),.ss_full()
    );
    pcp5_exec #(.REGISTERED_U_LENGTH(1'b1),
                .LATE_FP_ADMISSION(1'b1), .REGISTERED_FP_GEOMETRY(STAGE_FP_GEOMETRY),
                .SCALAR_HOLDS_ISSUE(1'b1)) fast (
        .bounded_x87(bounded_x87),
        // The shadow of STI or a load of SS ends only at a retirement.
        .string_admit(string_plain_q && !flat_shadow),.string_busy,.string_partial,.fp_cr0(cr0[3:1]),.fp_cs(cs),.fp_ds(ds_sel),.fp_ss(ss_sel),.fp_unavailable(flat_fp_unavailable),
        .fp_error_pending,.fp_error_wait(flat_fp_error_wait),
        .clk,.reset,.pair_enable(pair_enable && !flat_shadow),.integer_busy,.fp_owner,
        .scalar_active(!flat_active),.scalar_read_a(read_a),.scalar_read_b(read_b),
        .scalar_a(operand_a),.scalar_b(operand_b),.scalar_gpr_we(gpr_we),.scalar_flags_we(flags_we),
        .scalar_gpr_addr(write_reg),.scalar_gpr_data(write_data),.scalar_flags_data(write_flags),
        .scalar_x87_active,.scalar_x87,.scalar_x87_span,.scalar_x87_tword,
        .redirect_valid(resume && !flat_active),.redirect_pc(handoff_pc),.insn_bytes(front_bytes),
        .registered_u_length(front_u_length),.packet_start(flat_start),.packet_finish(flat_finish),
        .packet_pair(flat_pair),.packet_fp(flat_fp),.packet_fp_length(flat_fp_length),
        .registered_fp_geometry(selected_fp_geometry),
        .insn_count(allow_fast_head && !shadow_packet ? fast_count : 5'd0),.fp_decode_count,
        .packet_admit(front_visible && allow_fast_head && !shadow_packet),.fetch_required(flat_need),.fetch_target_valid(flat_target_valid),.fetch_target,
        .jump_valid,.jump_always,.jump_likely,.jump_target,.pc(flat_fetch),.commit_pc(flat_commit),
        .mem_valid(flat_mem),.mem_write(flat_store),.mem_write_intent(flat_write_intent),
        .mem_commit(flat_store_commit),.mem_store_busy,.mem_store_room,.mem_early_write,.mem_early_intent,.mem_addr(flat_addr),.mem_wdata(flat_wdata),.mem_be(flat_be),.mem_span(flat_span),
.mem_announce(flat_announce),.mem_announce_void,.mem_announce_write,.mem_announce_write_intent,.announce_base(ds_base),.mem_announce_addr(flat_announce_addr),.mem_announce_be,
        .mem_announce_pair(flat_announce_pair),.mem_announce_second,.mem_second_wdata,.mem_pair_done,.mem_second_rdata,
        .mem_early(flat_early),.mem_early_dual(flat_early_dual),
        .mem_early_addr,.mem_early_be,.mem_early_second,.mem_early_hit,.mem_early_pair,.mem_early_void,
        .mem_ready,.mem_fault,.mem_late_ready,.mem_late_rdata,.fp_limit_fault(bounded_operand_fault),
        .mem_rdata,.stopped(flat_stop),.stop_reason(flat_reason),.retire_count(flat_retire),
        .retire_pc0(),.retire_pc1(),.eflags,.debug_reg,.debug_data,.fp_busy(fast_fp_busy),.wide_operand_active,.fp_st0_valid(),.fp_st0(),
        .fp_status(),.fp_control(),.bounded_offset,.bounded_size,.fp_mem_ss,.fp_mem_valid,
        .mem_discard(flat_discard)
    );
`ifndef SYNTHESIS
    // While the scalar sequencer owns the port, both responses are the same.
    always_ff @(posedge clk)
        if (!reset && !flat_active)
            assert (mem_ready == mem_late_ready && (!mem_ready || mem_rdata == mem_late_rdata));
`endif
endmodule

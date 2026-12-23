// SPDX-License-Identifier: MIT

// First real-mode 286 execution slice. An enabled rising edge advances one guest clock.
// Not a board shell. Unsupported opcodes stop explicitly, never turn into NOP.
module fes_286 #(
    // Experimental protected mode. Board builds keep the real-mode CPU.
    parameter bit PROTECTED_ENTRY = 0
) (
    input  wire        clk, reset, enable, intr, hold,
    output logic       hlda,
    output wire        grantable,
    // Optional architectural state supplied ONLY during reset for replay of
    // cold-start silicon captures. Otherwise use the 80286 reset state.
    input  wire        replay,
    input  wire [15:0] replay_cs, replay_ip, replay_ds, replay_ss, replay_es, replay_flags,
    input  wire [127:0] replay_gpr,
    output wire [127:0] register_image,
    input  wire        ready,
    input  wire [15:0] rdata,
    output wire [1:0]  phase,
    output wire [3:0]  status,
    output wire [23:0] address,
    output wire [1:0]  lanes,
    output wire [15:0] wdata,
    output wire        cycle_complete,
    output logic       halted, unsupported,
    output wire [7:0]  al,
    output wire [15:0] cx, cs,
    output logic [15:0] ip, flags
);
    localparam logic [3:0] CODE = 4'hd, IOR = 4'h9, IOW = 4'ha, HALT = 4'h4,
                           MEMR = 4'h5, MEMW = 4'h6, INTA = 4'h0;
    localparam logic [2:0] AX=0, CX=1, DX=2, BX=3, SP=4, BP=5, SI=6, DI=7;
    localparam logic [1:0] ES=0, CS=1, SS=2, DS=3;
    localparam int CF=0, PF=2, AF=4, ZF=6, SF=7, TF=8, IF_BIT=9, DF=10, OF=11;
    typedef enum logic [4:0] {
        EU_IDLE, EU_DELAY, EU_IORW, EU_IN_STORE, EU_HALT, EU_REDIRECT, EU_DATA_START, EU_DATA_WAIT,
        EU_MULDIV_START, EU_MULDIV_WAIT, EU_DIVIDE_FAULT, EU_SHIFT_START, EU_SHIFT_WAIT, EU_INTA_REQ, EU_INTA_WAIT,
        EU_OPERAND_ADDRESS, EU_LOADALL, EU_ESC, EU_DESCRIPTOR, EU_GATE, EU_ENTER_HANDLER, EU_SWITCH,
        EU_TASK_SAVE, EU_TASK_LOAD, EU_TASK_SEG, EU_TASK_NEXT, EU_TASK_START, EU_STRING, EU_SHUTDOWN, EU_STOPPED
    } eu_state_t;
    typedef enum logic [6:0] {
        MEM_STORE, MEM_GPR, MEM_MOV_STORE, MEM_MOV_LOAD, MEM_SEG, MEM_MOVS_LOAD, MEM_MOVS_STORE, MEM_ALU_LOAD, MEM_ALU_STORE, MEM_CMP_IMMEDIATE,
        MEM_MULDIV_LOAD, MEM_SHIFT_LOAD, MEM_SHIFT_STORE, MEM_PTR_OFFSET, MEM_PTR_SEG,
        MEM_LODS, MEM_STOS, MEM_CMPS_SRC, MEM_CMPS_DST, MEM_SCAS,
        INS_READ, INS_STORE, OUTS_LOAD, OUTS_WRITE,
        MEM_NOT_LOAD, MEM_NEG_LOAD, MEM_XCHG_LOAD, MEM_XCHG_STORE,
        STACK_PUSH, STACK_PUSH_LOAD, STACK_POP_GPR, STACK_POP_SEG, STACK_POP_FLAGS, STACK_POP_LOAD, STACK_POP_STORE,
        STACK_PUSHA, STACK_POPA, STACK_PUSH_FLAGS,
        ENTER_SAVE, ENTER_READ, ENTER_COPY, ENTER_FRAME, STACK_LEAVE,
        STACK_CALL_IP, STACK_CALL_CS, NEAR_CALL_LOAD, NEAR_JUMP_LOAD, STACK_RET, STACK_RETF_IP, STACK_RETF_CS,
        INT_PUSH_FLAGS, INT_PUSH_CS, INT_PUSH_IP, INT_READ_IP, INT_READ_CS,
        IRET_READ_IP, IRET_READ_CS, IRET_READ_FLAGS,
        MEM_DT_LIMIT, MEM_DT_BASE, MEM_DT_HIGH, MEM_LMSW, MEM_ACCESSED, INT_PUSH_ERROR,
        MEM_SELECTOR, MEM_BUSY, SWITCH_ACCESSED, SWITCH_SP, SWITCH_SS, PUSH_OLD_SS, PUSH_OLD_SP, PARAM_READ, PARAM_WRITE,
        TASK_BACKLINK, TASK_SAVE, TASK_CLEAR_READ, TASK_CLEAR_WRITE,
        TASK_SET_BUSY, TASK_LINK, TASK_LOAD, TASK_ACCESSED, TASK_ERROR,
        QUERY_SELECTOR, QUERY_LIMIT, QUERY_RIGHTS, ARPL_READ
    } mem_op_t;
    typedef enum logic [1:0] {PTR_LOAD, PTR_JUMP, PTR_CALL} pointer_action_t;
    eu_state_t eu;
    logic [2:0] clocks_left;
    logic [15:0] gpr [0:7];
    logic [15:0] segment [0:3];
    logic [23:0] seg_base [0:3];
    task automatic load_segment(input logic [1:0] which, input logic [15:0] value);
        segment[which] <= value;
        seg_base[which] <= {4'd0, value, 4'd0};
    endtask
    for (genvar i = 0; i < 8; i++) begin : gen_readback
        assign register_image[16*i +: 16] = gpr[i];
    end
    assign al = gpr[AX][7:0];
    assign cx = gpr[CX];
    assign cs = segment[CS];
    logic [15:0] branch_ip, branch_cs;
    logic [23:0] branch_base;
    mem_op_t mem_op;
    pointer_action_t pointer_action;
    logic [23:0] pop_base, string_base, pointer_base;
    logic [15:0] pop_destination;
    logic mem_write, mem_word;
    logic [1:0] string_repeat;
    logic ins_gap;
    logic [15:0] string_value;
    logic [23:0] mem_address;
    logic [15:0] mem_wdata, saved_next_ip, return_adjust;
    logic [15:0] exchange_read;
    logic [7:0] int_vector;
    typedef enum logic [2:0] {NORMAL, SOFTWARE, EXTERNAL, EXCEPTION, RETURNING, FAR_CALL, FAR_JUMP, GATE_CALL} event_t;
    event_t event_kind;
    localparam logic [7:0] DE=0, UD=6, NM=7, DOUBLE_FAULT=8, INVALID_TSS=10, NP=11, STACK_FAULT=12, GP=13;
    logic [15:0] event_ip, event_error, return_flags;
    logic interrupt_gate, step_pending;
    logic [23:0] idt_base;
    logic [15:0] idt_limit;
    wire [23:0] active_idt_base = PROTECTED_ENTRY ? idt_base : 24'd0;
    wire [15:0] active_idt_limit = PROTECTED_ENTRY ? idt_limit : 16'h03ff;
    wire [15:0] gate_offset = {5'd0, int_vector, 3'b000};
    wire [15:0] gate_error = {5'd0, int_vector, 2'b01, event_kind == EXTERNAL};
    wire far_operand = event_kind inside {FAR_CALL, FAR_JUMP};
    wire calling = event_kind inside {FAR_CALL, GATE_CALL};
    wire entering = event_kind inside {SOFTWARE, EXTERNAL, EXCEPTION, FAR_CALL, GATE_CALL};
    logic retf, task_loading;
    logic [4:0] param_words;
    logic [23:0] param_base;
    wire [15:0] param_bytes = {10'd0, param_words, 1'b0};
    wire [16:0] return_size = retf ? 17'd4 + {1'b0, return_adjust} : 17'd6;
    wire push_error = event_kind == EXCEPTION && int_vector inside {DOUBLE_FAULT, INVALID_TSS, NP, STACK_FAULT, GP};
    logic intr_q, intr_eligible, intr_shadow, inta_second, inta_second_tc;
    wire [15:0] push_offset = gpr[SP] - 16'd2;
    wire [15:0] pop_offset = gpr[SP] + 16'd2;
    logic [2:0] stack_multi_index;
    wire stack_last = stack_multi_index == 7;
    wire [2:0] popa_index = 3'd0 - stack_multi_index;
    logic [4:0] frame_left;
    logic [15:0] frame_source, frame_target, frame_sp;
    logic [2:0] mem_dest, mem_alu_operation;
    logic mem_alu_dest_memory;
    logic [15:0] mem_alu_other;
    logic [5:0] pending_alu_flags, pending_shift_mask;
    logic [2:0] sh_operation;
    logic sh_word, sh_mem;
    logic [4:0] sh_count;
    logic [15:0] sh_value, pointer_offset, pointer_next;
    logic [1:0] pointer_segment;
    wire sh_busy, sh_done;
    wire [15:0] sh_result;
    wire [5:0] sh_flags, sh_mask;
    logic md_divide, md_word, md_signed, md_immediate, md_adjust, md_refill;
    logic md_memory, md_prefix_wait, divide_entry;
    logic [4:0] divide_error_clocks;
    logic [2:0] md_dest;
    logic [15:0] md_value, md_factor;
    wire md_busy, md_done, md_error, md_carry;
    wire [5:0] md_fault_flags;
    wire [15:0] md_ax, md_dx;
    wire data_request, data_write, data_done, data_busy, data_split;
    wire [23:0] data_address;
    wire [1:0] data_lanes;
    wire [15:0] data_wdata, data_rdata;
    wire [15:0] movs_step = flags[DF] ? (mem_word ? 16'hfffe : 16'hffff) :
                                                 (mem_word ? 16'd2 : 16'd1);
    logic refill_after_branch, first_after_refill;
    logic [15:0] io_port, io_next_ip, io_value;
    logic io_read, io_word, io_second;
    logic [7:0] io_byte;

    // The address unit has a hidden CS base on reset. A 17-bit cursor
    // detects the segment limit before the visible 16-bit IP rolls over.
    wire [23:0] base = seg_base[CS];
    logic [16:0] fetch_ip;
    logic [15:0] seg_limit [0:3];
    logic [3:0] descriptor_loaded, seg_writable;
    // Cache inclusive bounds. FFFFh on an expand-down segment yields
    // a floor of 10000h, so even the last byte is inaccessible.
    logic [16:0] seg_floor [0:3];
    logic descriptor_writable, descriptor_down;
    function automatic logic [16:0] data_floor(input logic down, input logic [15:0] last);
        return down ? {1'b0, last} + 17'd1 : 17'd0;
    endfunction
    logic [1:0] string_segment;
    logic [2:0] string_op;
    logic [1:0] cpl, seg_dpl [0:3];
    logic [15:0] ldtr, tr, ldt_limit, tss_limit;
    logic [23:0] ldt_base, tss_base;
    // Keep the destination CS cache separate while reading the new SS.
    logic [15:0] switch_cs, switch_limit, switch_ss, switch_sp;
    logic [23:0] switch_base, switch_access_address;
    logic [7:0] switch_access;
    logic [15:0] old_sp;
    logic [1:0] target_ring;
    wire [15:0] tss_slot = {12'd0, target_ring, 2'b10};
    wire [16:0] new_top = switch_sp == 0 ? 17'h10000 : {1'b0, switch_sp};
    wire [15:0] flags_mask = 16'h4dd5 | (cpl == 0 ? 16'h3000 : 0) |
                             (cpl <= flags[13:12] ? 16'h0200 : 0);
    wire [15:0] restored_flags = (return_flags & flags_mask) | (flags & ~flags_mask) | 16'h0002;
    logic [3:0] control_bits;
    wire protected_mode = PROTECTED_ENTRY && control_bits[0];
    wire [15:0] code_limit = protected_mode ? seg_limit[CS] : 16'hffff;
    wire past_limit = fetch_ip > {1'b0, code_limit};
    logic [2:0] refill_clocks;
    wire [1:0] refill_slots = refill_clocks[2:1];
    logic [47:0] bytes_q;
    logic [2:0] byte_count;
    logic [3:0] partial_count;
    logic [79:0] partial_bytes;
    wire [79:0] candidate = partial_bytes | ({32'd0, bytes_q} << (8 * partial_count));
    wire [3:0] candidate_count = 4'(byte_count) + partial_count;
    // The instruction FIFO carries complete instruction bytes and length.
    typedef struct packed {
        logic [3:0] length;
        logic [1:0] repeat_kind;
        logic [1:0] segment_index, query_group;
        logic segment_override, system_group, selector_group;
        logic [47:0] body;
    } decoded_t;
    decoded_t decoded [0:2];
    logic [1:0] decoded_count;
    logic halt_queued, transfer_queued;
    wire stop_decode = halt_queued || transfer_queued;

    wire accept, complete;
    assign cycle_complete = complete;
    wire code_done = complete && status == CODE;
    wire io_done = eu == EU_IORW && complete && (status == IOR || status == IOW);
    wire io_split = io_done && io_word && io_port[0] && !io_second;
    // A split OUT can hand off the EU at the second Ts. The BIU
    // retains its latched high byte through any remaining READY waits.
    wire out_finish = eu == EU_IORW && !io_read &&
                      (io_second ? phase == 1 : io_done && !io_split);
    wire [2:0] fill = code_done ? (lanes == 2'b11 ? 3'd2 : 3'd1) : 3'd0;
    wire decoded_t assembled;
    wire decoded_bytes_ready, decode_halt, decode_transfer;
    fes_286_decode #(.PROTECTED_ENTRY(PROTECTED_ENTRY)) decoder (
        .bytes(candidate), .count(candidate_count), .size(assembled.length),
        .body(assembled.body), .repeat_kind(assembled.repeat_kind),
        .segment_index(assembled.segment_index), .segment_override(assembled.segment_override),
        .system_group(assembled.system_group), .selector_group(assembled.selector_group),
        .query_group(assembled.query_group),
        .complete(decoded_bytes_ready), .halt(decode_halt), .transfer(decode_transfer)
    );

    function automatic [23:0] linear(input logic [15:0] selector, offset);
        return {4'd0, selector, 4'd0} + {8'd0, offset};
    endfunction

    function automatic [15:0] reg_value(input logic [2:0] r, input logic word_access);
        if (word_access) return gpr[r];
        return r[2] ? {8'd0, gpr[{1'b0, r[1:0]}][15:8]} : {8'd0, gpr[{1'b0, r[1:0]}][7:0]};
    endfunction

    task automatic write_reg(input logic [2:0] r, input logic word_access, input logic [15:0] value);
        if (word_access) gpr[r] <= value;
        else if (r[2]) gpr[{1'b0, r[1:0]}][15:8] <= value[7:0];
        else gpr[{1'b0, r[1:0]}][7:0] <= value[7:0];
    endtask

    wire [47:0] insn = decoded[0].body;
    wire [7:0] op = insn[7:0];
    wire [1:0] mode = insn[15:14];
    wire [2:0] reg_field = insn[13:11], rm = insn[10:8];
    wire word_op = op[0];
    wire direct = mode == 0 && rm == 6;
    wire [2:0] disp_bytes = mode == 2 || direct ? 3'd2 : mode == 1 ? 3'd1 : 3'd0;
    wire [15:0] disp = disp_bytes == 2 ? insn[31:16] :
                       disp_bytes == 1 ? {{8{insn[23]}}, insn[23:16]} : 16'd0;
    wire uses_bp = rm == 2 || rm == 3 || (rm == 6 && !direct);
    logic [15:0] ea_base;
    always_comb begin
        case (rm)
            0: ea_base = gpr[BX] + gpr[SI];
            1: ea_base = gpr[BX] + gpr[DI];
            2: ea_base = gpr[BP] + gpr[SI];
            3: ea_base = gpr[BP] + gpr[DI];
            4: ea_base = gpr[SI];
            5: ea_base = gpr[DI];
            6: ea_base = direct ? 16'd0 : gpr[BP];
            7: ea_base = gpr[BX];
        endcase
    end
    wire [15:0] ea_offset = ea_base + disp;
    wire [1:0] ea_index = decoded[0].segment_override ? decoded[0].segment_index : uses_bp ? SS : DS;
    wire [23:0] ea_seg = seg_base[ea_index];
    wire [15:0] mov_imm = 16'(insn >> (8 * (3'd2 + disp_bytes)));
    wire alu_group = op[7] && (op == 8'h80 || op == 8'h81 || op == 8'h83);
    wire test_immediate = op[7:1] == 7'h7b && reg_field == 0;
    wire negate = op[7:1] == 7'h7b && reg_field == 3;
    wire alu_accumulate = op == 8'ha8 || op == 8'ha9 || (!op[7] && op[2]);
    wire alu_mem_access = mode != 3 && !alu_accumulate;
    wire alu_test = test_immediate || op inside {8'h84, 8'h85, 8'ha8, 8'ha9};
    wire compact_incdec = op[7:4] == 4'h4;
    wire grouped_incdec = op[7:1] == 7'h7f && reg_field < 2;
    wire alu_incdec = compact_incdec || grouped_incdec;
    wire alu_dest_rm = alu_group || alu_test || !op[1];
    wire [2:0] alu_dest = compact_incdec ? op[2:0] : grouped_incdec ? rm :
                         alu_accumulate ? AX : alu_dest_rm ? rm : reg_field;
    wire [2:0] alu_op = alu_incdec ? ((compact_incdec ? op[3] : reg_field[0]) ? 3'd5 : 3'd0) :
                       alu_test ? 3'd4 : alu_group ? reg_field : op[5:3];
    wire [15:0] alu_immediate = alu_accumulate ? insn[23:8] :
                                 op == 8'h83 ? {{8{mov_imm[7]}}, mov_imm[7:0]} : mov_imm;
    wire [15:0] direct_alu_lhs = reg_value(alu_dest, word_op || compact_incdec);
    wire [15:0] direct_alu_rhs = alu_incdec ? 16'd1 : (alu_accumulate || alu_group || test_immediate) ? alu_immediate :
                                  reg_value(alu_dest_rm ? reg_field : rm, word_op);
    logic mem_alu_test, mem_alu_preserve_carry, mem_direct_unary;
    wire [4:0] effective_shift_count = op[7:4] == 4'hc ? mov_imm[4:0] :
                                      op[1] ? cx[4:0] : 5'd1;
    wire loop_taken = op[1:0] == 2'd3 ? cx == 0 :
                      cx != 1 && (op[1] || flags[ZF] == op[0]);
    logic condition;
    always_comb begin
        case (op[3:1])
            0: condition = flags[OF];
            1: condition = flags[CF];
            2: condition = flags[ZF];
            3: condition = flags[CF] || flags[ZF];
            4: condition = flags[SF];
            5: condition = flags[PF];
            6: condition = flags[SF] ^ flags[OF];
            7: condition = flags[ZF] || (flags[SF] ^ flags[OF]);
        endcase
    end
    wire alu_from_mem = eu == EU_DATA_WAIT && (mem_op == MEM_ALU_LOAD || mem_op == MEM_CMP_IMMEDIATE);
    wire negate_from_mem = eu == EU_DATA_WAIT && mem_op == MEM_NEG_LOAD;
    wire cmp_string = eu == EU_DATA_WAIT && mem_op inside {MEM_CMPS_DST, MEM_SCAS};
    wire active_negate = negate_from_mem || (!alu_from_mem && !cmp_string && negate);
    wire [15:0] string_lhs = mem_op == MEM_SCAS ? gpr[AX] : string_value;
    wire [2:0] active_alu_op = active_negate ? 3'd5 :
                              cmp_string ? 3'd7 : alu_from_mem ? mem_alu_operation : alu_op;
    wire [15:0] alu_result;
    wire [5:0] alu_flags;
    fes_286_alu alu (
        .operation(active_alu_op), .word_access(alu_from_mem || cmp_string || negate_from_mem ? mem_word :
                                               word_op || compact_incdec), .carry_in(flags[CF]),
        .lhs(active_negate ? 16'd0 :
             cmp_string ? string_lhs : alu_from_mem ? (mem_alu_dest_memory ? data_rdata : mem_alu_other) : direct_alu_lhs),
        .rhs(negate_from_mem || cmp_string ? data_rdata :
             alu_from_mem ? (mem_alu_dest_memory ? mem_alu_other : data_rdata) :
             negate ? reg_value(rm, word_op) : direct_alu_rhs),
        .result(alu_result), .flags(alu_flags)
    );

    task automatic commit_alu_flags(input logic [5:0] update);
        {flags[OF], flags[SF], flags[ZF], flags[AF], flags[PF], flags[CF]} <= update;
    endtask
    task automatic commit_masked(input logic [5:0] update, mask);
        {flags[OF], flags[SF], flags[ZF], flags[AF], flags[PF], flags[CF]} <=
            ({flags[OF], flags[SF], flags[ZF], flags[AF], flags[PF], flags[CF]} & ~mask) |
            (update & mask);
    endtask

    wire [1:0] source_index = decoded[0].segment_override ? decoded[0].segment_index : DS;
    wire [23:0] source_segment = seg_base[source_index];
    wire cold_ready = refill_slots == 2'd3;
    wire instruction_boundary = clocks_left == 0 && (eu == EU_IDLE || (out_finish && !protected_mode));
    // REP checks INTR before the next iteration. Wait for the final
    // byte of the final operand, then commit the completed iteration's
    // index, count and flags even when the interrupt wins the next bus
    // slot. IP still points to the first prefix until finish_memory().
    wire repeat_more = string_repeat != 0 && cx != 1 &&
                       (!cmp_string || alu_flags[3] == string_repeat[0]);
    wire repeat_boundary = eu == EU_DATA_WAIT && data_done && repeat_more &&
                           mem_op inside {MEM_MOVS_STORE, MEM_LODS, MEM_STOS, MEM_CMPS_DST, MEM_SCAS,
                                          INS_STORE, OUTS_WRITE};
    // Sample TF before the instruction. IRET setting TF traps after the
    // following instruction. MOV SS defers stepping through the SP load.
    wire take_step = protected_mode && step_pending && instruction_boundary && !unsupported;
    wire intr_pending = (instruction_boundary || repeat_boundary) &&
                        intr_eligible && !intr_shadow && flags[IF_BIT] && !unsupported;
    wire take_intr = intr_pending && !take_step && (!data_busy || repeat_boundary);
    // Keep unimplemented instructions distinct from architectural faults.
    // Reject them before any fast-path stack or string transfer can issue.
    wire pm_query = decoded[0].query_group[1] || (decoded[0].selector_group && reg_field inside {4,5});
    wire pm_selector = decoded[0].selector_group && reg_field < 4;
    wire pm_table = decoded[0].system_group && mode != 3 && reg_field < 4;
    wire pm_system = pm_table || (decoded[0].system_group && reg_field inside {4,6});
    wire string_io = op[7:2] == 6'h1b;
    wire port_io = string_io || op[7:2] inside {6'h39, 6'h3b};
    wire privileged = (cpl != 0 && (op == 8'hf4 || (pm_selector && reg_field[1]) ||
                       (decoded[0].system_group && reg_field inside {2,3,6}))) ||
                      (cpl > flags[13:12] && (port_io || op inside {8'hfa,8'hfb}));
    wire clts = !decoded[0].selector_group && !decoded[0].system_group &&
                !pm_query && insn[15:0] == 16'h060f;
    wire pm_direct = op[7:2] == 6'h28;
    wire pm_pointer = mode != 3 && (op inside {8'hc4,8'hc5} || (op == 8'hff && reg_field inside {3,5}));
    wire pm_alu = (op[7:6] == 0 && !op[2]) || alu_group || op inside {8'h84,8'h85};
    wire pm_rm = pm_alu || pm_selector || pm_system || pm_query || pm_pointer || grouped_incdec ||
                 op inside {8'h63,8'h69,8'h6b,8'h86,8'h87,8'h88,8'h89,8'h8a,8'h8b,8'h8c,8'h8e} ||
                 (op inside {8'h8f,8'hc6,8'hc7} && reg_field == 0) ||
                 (op == 8'hff && reg_field inside {2,4,6}) ||
                 (op[7:1] == 7'h7b && reg_field != 1) ||
                 (op inside {8'hc0,8'hc1,8'hd0,8'hd1,8'hd2,8'hd3} && reg_field != 6);
    wire pm_near_call = op == 8'he8 || (op == 8'hff && reg_field == 2);
    wire pm_push = op[7:3] == 5'b01010 || pm_near_call || (op == 8'hff && reg_field == 6) ||
                   op inside {8'h06,8'h0e,8'h16,8'h1e,8'h68,8'h6a,8'h9c};
    wire pm_pop = op[7:3] == 5'b01011 || op inside {8'h07,8'h17,8'h1f,8'h9d,8'hc2,8'hc3};
    wire pm_string = op inside {8'ha4,8'ha5,8'ha6,8'ha7,8'haa,8'hab,8'hac,8'had,8'hae,8'haf};
    wire pm_supported = port_io || pm_string || pm_rm || clts || pm_push || pm_pop || pm_direct || compact_incdec ||
                        (op[7:6] == 0 && op[2:1] == 2'b10) || op[7:4] inside {7,9,11} ||
                        (op == 8'h8d && mode != 3) ||
                        op inside {8'h27,8'h2f,8'h37,8'h3f,8'hd4,8'hd5,
                                   8'h60,8'h61,8'hc8,8'hc9,8'hd7,8'ha8,8'ha9,8'hca,8'hcb,8'hcc,8'hcd,8'hce,8'hcf,
                                   8'he0,8'he1,8'he2,8'he3,8'he9,8'hea,8'heb,8'hf4,8'hf5,
                                   8'hf8,8'hf9,8'hfa,8'hfb,8'hfc,8'hfd};
    // Check the whole operand before the first bus cycle, including the
    // read half of read-modify-write instructions and split odd words.
    wire pm_memory = pm_direct || (pm_rm && mode != 3);
    wire [1:0] checked_segment = pm_direct ? source_index : ea_index;
    wire pm_word = word_op || op inside {8'h8c,8'h8e};
    wire [15:0] checked_first = pm_direct ? insn[23:8] : ea_offset;
    wire [16:0] checked_last = {1'b0, checked_first} +
                               (pm_pointer ? 17'd3 : pm_table ? 17'd5 : 17'(pm_word));
    function automatic logic stack_word_fault(input logic [15:0] offset);
        return {1'b0, offset} < seg_floor[SS] || offset >= seg_limit[SS];
    endfunction
    wire stack_operand_fault = (pm_push || pm_pop || op == 8'h8f) &&
                               (!descriptor_loaded[SS] || stack_word_fault(pm_push ? push_offset : gpr[SP]));
    wire [16:0] stack_top = gpr[SP] == 0 ? 17'h10000 : {1'b0, gpr[SP]};
    wire frame_fits = descriptor_loaded[SS] && stack_top >= seg_floor[SS] + (calling ? 17'd4 : push_error ? 17'd8 : 17'd6) &&
                      stack_top - 17'd1 <= {1'b0, seg_limit[SS]};
    wire [16:0] inner_size = calling ? 17'd8 + {1'b0, param_bytes} : push_error ? 17'd12 : 17'd10;
    wire [17:0] outer_end = {2'd0, gpr[SP]} + {1'b0, return_size} + 18'd3;
    wire iret_fits = descriptor_loaded[SS] && {1'b0, gpr[SP]} >= seg_floor[SS] && {1'b0, gpr[SP]} + 17'd5 <= {1'b0, seg_limit[SS]};
    wire dispatch_ready = instruction_boundary && !intr_pending && !take_step && cold_ready &&
                          decoded_count != 0 && !unsupported && !halted;
    wire dispatch = dispatch_ready && (!protected_mode || pm_supported);
    wire [15:0] dispatch_ip = out_finish ? io_next_ip : ip;
    wire [15:0] next_ip = dispatch_ip + 16'(decoded[0].length);
    wire [15:0] relative_target = next_ip + ((op == 8'he8 || op == 8'he9) ?
                                 insn[23:8] : {{8{insn[15]}}, insn[15:8]});
    wire relative_taken = (op[7:4] == 7 && (condition ^ op[0])) ||
                          (op[7:2] == 6'h38 && loop_taken) || op inside {8'he8,8'he9,8'heb};
    wire target_fault = (relative_taken && relative_target > seg_limit[CS]) ||
                        (mode == 3 && op == 8'hff && reg_field inside {2,4} && gpr[rm] > seg_limit[CS]);
    wire decode = decoded_bytes_ready && (decoded_count < 3 || dispatch) &&
                  !stop_decode && !unsupported && !halted;
    // Let the decoder retain the existing partial instruction before
    // the incoming read fills the queue, so the bus can accept the next word.
    wire collect_partial = (4'(byte_count) + 4'(fill)) >= 5 && !decoded_bytes_ready &&
                           !stop_decode && !unsupported && !halted;
    wire [2:0] consume = decode ? 3'(assembled.length - partial_count) : collect_partial ? byte_count : 3'd0;
    wire [2:0] retained = byte_count - consume;
    wire [3:0] next_byte_count = {1'b0, retained} + {1'b0, fill};
    wire [47:0] remaining_bytes = bytes_q >> (8 * consume);

    // Advance the fetch cursor on Ts admission, so the next fetch can start
    // at the end of Tc. Include any in-flight response in the reservation.
    // LOADALL can give CS an odd physical base. Select lanes by the
    // physical address while keeping the segment limit relative to IP.
    function automatic [1:0] code_lanes(input logic base_odd, input logic [15:0] offset);
        if (base_odd ^ offset[0]) return 2'b10;
        return offset == code_limit ? 2'b01 : 2'b11;
    endfunction
    wire [1:0] fetch_lanes = code_lanes(base[0], fetch_ip[15:0]);
    wire [1:0] restart_lanes = code_lanes(branch_base[0], branch_ip);
    wire one_byte = fetch_lanes != 2'b11;
    wire [15:0] fetch_data = lanes == 2'b11 ? rdata :
                             lanes[0] ? {8'd0, rdata[7:0]} : {8'd0, rdata[15:8]};
    // The Harris direct CMP immediate traces leave a Ti at the address
    // handoff if a prefetch completes on that edge.
    wire cmp_prefetch_hold = eu == EU_OPERAND_ADDRESS && mem_op == MEM_CMP_IMMEDIATE &&
                            clocks_left == 2 && code_done;
    // Intel 80286 PRM: add one clock for base + index + displacement.
    // In the Harris 88h-8Bh traces the segment prefix costs one clock.
    // On refill either displacement width takes another word, with a
    // one-clock pause before prefetch for an unprefixed 8-bit displacement.
    wire indexed_disp = !rm[2] && (mode == 1 || mode == 2);
    // If the instruction needs the third fetch word, the decoder has
    // already spent the prefix clock waiting for the displacement.
    wire mov_prefix_wait = decoded[0].segment_override &&
                           !(first_after_refill && decoded[0].length > 4);
    wire [2:0] mov_prefix_clocks = {2'd0, mov_prefix_wait};
    wire [2:0] operand_address_clocks = {1'b0, first_after_refill && disp_bytes != 0, indexed_disp}
                                    + mov_prefix_clocks;
    logic operand_fetch_hold;
    // A code descriptor installed by LOADALL is readable but not
    // writable. Stop before issuing even the read half of a modifying
    // access. A normal real-mode far transfer reloads writable CS.
    logic cs_read_only;
    wire code_override = decoded[0].segment_override && decoded[0].segment_index == CS;
    wire modifies_rm = (decoded[0].system_group && (reg_field < 2 || reg_field == 4)) ||
                       (op inside {8'h86, 8'h87, 8'h88, 8'h89, 8'h8c, 8'h8f, 8'hc6, 8'hc7}) ||
                       (op[7:1] == 7'h7b && reg_field inside {2,3}) || grouped_incdec ||
                       ((op inside {8'hc0,8'hc1,8'hd0,8'hd1,8'hd2,8'hd3}) && effective_shift_count != 0) ||
                       ((op[7:6] == 0 && op[2:1] == 0 || alu_group) && alu_op != 7);
    wire blocked_cs_write = cs_read_only && code_override &&
                            (op inside {8'ha2,8'ha3} || (mode != 3 && modifies_rm));

    wire operand_fault = pm_memory && (!descriptor_loaded[checked_segment] ||
                         {1'b0, checked_first} < seg_floor[checked_segment] || checked_last > {1'b0, seg_limit[checked_segment]} ||
                         ((checked_segment == CS ? cs_read_only : !seg_writable[checked_segment]) && (pm_direct ? op[1] : modifies_rm ||
                          op == 8'h63 || (pm_selector && reg_field < 2))));

    // String operands are rechecked on every iteration. Keep the source
    // override after dispatch. The destination is always ES.
    wire string_source = string_op inside {1,2,3,6};
    wire string_dest = string_op inside {0,2,3,5,7};
    wire string_source_fault = string_source && (!descriptor_loaded[string_segment] || {1'b0, gpr[SI]} < seg_floor[string_segment] ||
                               {1'b0, gpr[SI]} + 17'(mem_word) > {1'b0, seg_limit[string_segment]});
    wire string_dest_fault = string_dest && (!descriptor_loaded[ES] || {1'b0, gpr[DI]} < seg_floor[ES] ||
                             {1'b0, gpr[DI]} + 17'(mem_word) > {1'b0, seg_limit[ES]} ||
                             (string_op inside {0,2,5} && !seg_writable[ES]));
    wire loadall = eu == EU_LOADALL;
    wire loadall_start = dispatch && !decoded[0].system_group && !decoded[0].selector_group &&
                         !pm_query && insn[15:0] == 16'h050f && decoded[0].repeat_kind == 0;
    wire load_request, load_finish, load_invalid;
    wire [23:0] load_address;
    wire [15:0] load_flags, load_ip;
    // Intel 210498-005 section 10.1 specifies MSW=FFF0h and the
    // real-mode IDT. Commit LOADALL and LGDT only after the final read.
    wire [3:1] load_msw;
    wire [23:0] load_gdt_base;
    wire [15:0] load_gdt_limit;
    logic [23:0] gdt_base;
    logic [15:0] gdt_limit;
    // Keep the existing LOADALL registers on real-mode builds.
    wire [3:1] msw = PROTECTED_ENTRY ? control_bits[3:1] : load_msw;
    wire [15:0] machine_status = {12'hfff, msw, protected_mode};
    wire [15:0] active_gdt_limit = PROTECTED_ENTRY ? gdt_limit : load_gdt_limit;
    wire [23:0] active_gdt_base = PROTECTED_ENTRY ? gdt_base : load_gdt_base;
    logic [15:0] table_limit, table_low, descriptor_selector, descriptor_ip;
    logic [7:0] descriptor_high;
    logic [1:0] descriptor_target;
    wire [23:0] descriptor_base = {descriptor_high, table_low};
    wire load_code_read_only;
    wire [7:0][15:0] load_gpr;
    wire [3:0][15:0] load_selector;
    wire [3:0][23:0] load_base;
    fes_286_loadall state_load (
        .clk(clk), .reset(reset), .enable(enable), .start(loadall_start),
        .msw(load_msw), .gdt_base(load_gdt_base), .gdt_limit(load_gdt_limit), .code_read_only(load_code_read_only),
        .admitted(accept && load_request), .completed(complete && status == MEMR),
        .stretched((phase == 2 && !ready) || (hlda && load_request)), .rdata(rdata),
        .request(load_request), .address(load_address), .finish(load_finish), .invalid(load_invalid),
        .flags(load_flags), .ip(load_ip), .gpr(load_gpr), .selector(load_selector), .seg_base(load_base)
    );
    // With a word immediate and an 8-bit displacement the decoder
    // consumes the last operand byte at dispatch. Delay the next fetch
    // here, before the registered hold can take effect.
    wire imul_disp8_hold = dispatch && first_after_refill && op == 8'h69 && mode == 1;
    // Intel 80286 datasheet, Instruction Fetching. Once the IU queues
    // a transfer, don't consume any more bytes from the six-byte FIFO.
    // Complete the initial refill burst (Harris cold Jcc has a fourth
    // fetch at T6), then hold sequential requests until resolution.
    wire fetch = !(PROTECTED_ENTRY && task_loading) && !(transfer_queued && cold_ready) && !imul_disp8_hold &&
                 !loadall && !loadall_start && !halted && !unsupported && !take_intr &&
                 !cmp_prefetch_hold && !operand_fetch_hold &&
                 eu != EU_INTA_REQ && eu != EU_INTA_WAIT && !past_limit &&
                 next_byte_count + (one_byte ? 4'd1 : 4'd2) <= 4'd6 &&
                 !(refill_after_branch && halt_queued &&
                   (cold_ready || (refill_slots == 2 && code_done)));
    // The captured MOV stores and direct INC/DEC overlap the final write with
    // the following instruction. An odd operand can retire as its second
    // byte enters Ts. The aligned write leaves one more execution clock.
    // The operand latch retains the actual write through READY, independent
    // of the instruction boundary, and inhibits interrupt entry until done.
    wire unary_store = mem_op == MEM_ALU_STORE && mem_direct_unary;
    // A single OUTS can retire on the last port Ts. A repeated transfer
    // must finish the final Tc before committing CX or admitting INTR.
    wire outs_retire = mem_op == OUTS_WRITE && string_repeat == 0 &&
                       phase == 1 && status == IOW && (!mem_word || lanes != 2'b10);
    wire write_retire = (unary_store || mem_op == MEM_MOV_STORE || mem_op == STACK_PUSH_FLAGS ||
                         (mem_op == INS_STORE && string_repeat == 0) ||
                         (mem_op == STACK_PUSHA && stack_last)) &&
                        ((mem_word && mem_address[0]) ?
                         accept && data_request && data_write && data_lanes == 2'b01 :
                         phase == 2'd1 && status == MEMW);
    // Intel 210760-002 ch. 6. With an empty 287 socket BUSY and
    // ERROR are inactive and PEREQ never arrives. ESC still writes
    // the command to F8h, then pointers to FCh. It cannot change
    // memory on its own. Advance only when the bus latches a word.
    logic [4:0] esc_delay;
    logic [2:0] esc_step;
    logic esc_memory, esc_gap;
    logic [15:0] esc_offset, esc_segment, esc_word;
    wire esc_issue = eu == EU_ESC && esc_delay == 0 && !esc_gap && esc_step != 5;
    always_comb begin
        case (esc_step)
            0: esc_word = io_value;
            1: esc_word = ip;
            2: esc_word = cs;
            3: esc_word = esc_offset;
            default: esc_word = esc_segment;
        endcase
    end
    wire out_in = (eu == EU_DELAY && clocks_left == 1) || io_split || esc_issue;
    // Both notifications occupy Ts only. A1 distinguishes HLT from
    // shutdown. A shutdown cannot resume on an interrupt.
    wire halt_status = eu == EU_HALT || eu == EU_SHUTDOWN;
    // Intel, 80286 PRM, Jcond and JMP short: 7 + target bytes.
    // With a queued branch the dispatch and redirect take two clocks,
    // then six for the first target byte. The target's own refill and
    // decode account for longer instructions. The Harris cold branch
    // needs two more clocks (first target Ts at T10), as on fall-through.
    wire [2:0] short_redirect = first_after_refill ? 3'd3 : 3'd1;
    // For register-only instructions the first execution clock is
    // dispatch itself. After a refill, allow one more clock per body
    // byte beyond the first. Harris 41/49 and FF C1/C9 separate the
    // encodings of the same operation. B0 and B9 extend this to 3 bytes.
    function automatic [2:0] register_delay(input logic [2:0] execution, body_bytes);
        return (execution - 3'd1) + (first_after_refill ? body_bytes - 3'd1 : 3'd0);
    endfunction
    // Dispatch, start and retirement surround an 8/16-step datapath.
    // The remaining execution clocks give MUL/IMUL 13/21, DIV 14/22
    // and IDIV 17/25. Account for refill separately from execution.
    function automatic [2:0] muldiv_tail(input logic divide, signed_op);
        return divide ? (signed_op ? 3'd6 : 3'd3) : 3'd2;
    endfunction
    wire restart = eu == EU_REDIRECT && clocks_left == 1;
    wire inta_request = eu == EU_INTA_REQ && clocks_left == 1;
    wire select_fetch = !load_request && !halt_status && !inta_request && !out_in && !data_request;
    // String I/O uses the operand latch for both sides of each transfer.
    // Port words may carry into A16. Only memory words check the segment
    // limit, including the destination of INS before touching the port.
    wire string_input = op[7:1] == 7'h36;
    wire [15:0] string_index = string_input ? gpr[DI] : gpr[SI];
    wire string_fault = word_op && string_index == 16'hffff;
    wire string_start = dispatch && !protected_mode && string_io && decoded[0].length == 1 && !data_busy && !string_fault;
    wire [23:0] port_dx = {8'd0, gpr[DX]};
    wire [15:0] string_next_index = (mem_op == INS_STORE ? gpr[DI] : gpr[SI]) + movs_step;
    wire string_next_fault = mem_word && string_next_index == 16'hffff;
    wire string_continue = !protected_mode && repeat_more && !take_intr && !string_next_fault;
    wire string_chain = eu == EU_DATA_WAIT &&
                        (mem_op == OUTS_LOAD || (mem_op == INS_READ && !ins_gap) ||
                         ((mem_op == OUTS_WRITE || mem_op == INS_STORE) && string_continue));
    wire port_operand = mem_op == OUTS_WRITE || mem_op == INS_READ;
    wire data_port = port_operand ^ (data_done && string_chain);
    wire [23:0] string_next = !port_operand ? port_dx :
                              mem_op == INS_READ ? seg_base[ES] + {8'd0, gpr[DI]} :
                              string_base + {8'd0, string_next_index};
    wire [3:0] req_status = load_request ? MEMR : halt_status ? HALT : inta_request ? INTA : out_in ? (io_read ? IOR : IOW) :
                            data_request && data_port ? (data_write ? IOW : IOR) :
                            data_request ? (data_write ? MEMW : MEMR) : CODE;
    // The local address pins carry FFFFh + 1 into A16. The AT I/O
    // decoder independently selects the low sixteen bits of the port.
    wire [16:0] io_address = {1'b0, io_port} + 17'(io_split);
    wire [23:0] req_address = load_request ? load_address : halt_status ? (eu == EU_HALT ? 24'd2 : 24'd0) : inta_request ? 24'd0 : out_in ? {7'd0, io_address} :
                             data_request ? data_address :
                             restart ? branch_base + {8'd0, branch_ip} :
                             base + {8'd0, fetch_ip[15:0]};
    // INTA has no driven address. The normalized lane tag says whether
    // the board should supply a vector, which arrives on D7:D0 only.
    wire [1:0] req_lanes = load_request ? 2'b11 : halt_status ? 2'b00 : inta_request ? {1'b0, inta_second} : out_in ? (io_split ? 2'b01 :
                          io_port[0] ? 2'b10 : io_word ? 2'b11 : 2'b01) :
                          data_request ? data_lanes :
                          restart ? restart_lanes : fetch_lanes;
    wire [15:0] req_wdata = esc_issue ? esc_word :
                           io_split ? {8'd0, gpr[AX][15:8]} : io_port[0] ? {al, 8'd0} :
                           io_word ? gpr[AX] : {8'd0, al};

    // The Harris D7h traces put an unprefixed XLAT read one clock
    // ahead of a ModR/M load. Its implicit DS:BX+AL address is ready
    // at dispatch. A segment override or a still retiring store uses
    // the normal address latch. The offset wraps before adding DS.
    wire [15:0] xlat_offset = gpr[BX] + {8'd0, al};
    wire xlat_start = dispatch && !protected_mode && op == 8'hd7 && decoded[0].length == 1 && !data_busy;
    // The Harris PUSHA trace writes DI through AX at increasing offsets.
    // POPA reads AX first, then DI through CX including the discarded SP
    // slot. Keep the original SP until the last word. Even offsets can
    // wrap the stack, but no individual word may straddle its limit.
    wire stack_fault = gpr[SP][0] && (op[0] ? gpr[SP] > 16'hfff0 : gpr[SP] < 16);
    // PUSHF and POPF use the same implicit stack-address path. Their
    // single word can cross the segment limit only at offset FFFFh.
    wire stack_flags = op == 8'h9c || op == 8'h9d;
    wire stack_leave = op == 8'hc9;
    wire [15:0] stack_first = stack_leave ? gpr[BP] : stack_flags ? (op[0] ? gpr[SP] : push_offset) :
                              gpr[SP] + (op[0] ? 16'd14 : 16'hfff0);
    wire stack_start = dispatch && !protected_mode && (op == 8'h60 || op == 8'h61 || stack_flags || stack_leave) &&
                       decoded[0].length == 1 && !data_busy &&
                       (stack_flags || stack_leave ? stack_first != 16'hffff : !stack_fault);
    wire stack_chain = eu == EU_DATA_WAIT && (mem_op == STACK_PUSHA || mem_op == STACK_POPA) && !stack_last;
    wire [15:0] stack_next = gpr[SP] + (mem_op == STACK_PUSHA ? 16'hfff2 : 16'd0)
                             + {12'd0, stack_multi_index, 1'b0};
    // ENTER pushes the old BP, copies level-1 words from SS:BP and
    // ends a non-empty display with the new BP. Only odd word offsets
    // can straddle FFFFh. Reject the entire transfer before any write.
    wire [15:0] frame_depth = {10'd0, insn[28:24], 1'b0};
    wire frame_fault = (gpr[SP][0] && gpr[SP] < frame_depth + 16'd2) ||
                       (frame_depth > 2 && gpr[BP][0] && gpr[BP] < frame_depth - 16'd2);
    // Validate the entire stack operation before the first transfer.
    // ENTER's display reads walk back from BP independently of SP.
    wire [16:0] frame_size = 17'd2 + {1'b0, frame_depth} + {1'b0, insn[23:8]};
    wire [16:0] frame_base = gpr[BP] == 0 ? 17'h10000 : {1'b0, gpr[BP]};
    wire pm_frame_fault = (op inside {8'h60,8'h61,8'hc8,8'hc9}) &&
        (!descriptor_loaded[SS] ||
         (op == 8'h61 && ({1'b0, gpr[SP]} < seg_floor[SS] ||
                          {1'b0, gpr[SP]} + 17'd15 > {1'b0, seg_limit[SS]})) ||
         (op == 8'hc9 && stack_word_fault(gpr[BP])) ||
         (op inside {8'h60,8'hc8} && (stack_top - 17'd1 > {1'b0, seg_limit[SS]} ||
          {1'b0, stack_top} < {1'b0, seg_floor[SS]} + (op == 8'h60 ? 18'd16 : {1'b0, frame_size}))) ||
         (op == 8'hc8 && frame_depth > 2 && (frame_base < seg_floor[SS] + {1'b0, frame_depth} - 17'd2 ||
          frame_base - 17'd1 > {1'b0, seg_limit[SS]})));
    // A split BP save fills the gap before the display. Between
    // copies the read and write cycles follow each other without Ti.
    wire frame_odd = gpr[SP][0] ^ seg_base[SS][0];
    wire frame_chain = eu == EU_DATA_WAIT &&
                       ((mem_op == ENTER_SAVE && frame_odd && frame_left != 0) ||
                        mem_op == ENTER_READ || (mem_op == ENTER_COPY && frame_left > 1));
    wire frame_store = mem_op == ENTER_READ || frame_left == 1;
    wire [15:0] frame_next = frame_store ? frame_target : frame_source;
    // Reuse the three-word transfer for LGDT and GDT descriptor reads.
    // SGDT/SIDT store a 16-bit limit, 24-bit base and a reserved
    // byte. The 286 leaves that byte undefined. Drive FFh.
    wire table_chain = eu == EU_DATA_WAIT && (mem_op == MEM_DT_LIMIT || mem_op == MEM_DT_BASE);
    wire [23:0] table_base = mem_dest[0] ? active_idt_base : active_gdt_base;
    wire [15:0] table_next = mem_op == MEM_DT_LIMIT ? table_base[15:0] : {8'hff, table_base[23:16]};
    // A divide error chains the three stack writes and two IVT reads.
    wire [15:0] entry_next_push = push_offset - 16'd2;
    wire divide_stack_chain = divide_entry && eu == EU_DATA_WAIT && entry_next_push != 16'hffff &&
                              (mem_op == INT_PUSH_FLAGS || mem_op == INT_PUSH_CS);
    wire divide_vector_chain = divide_entry && eu == EU_DATA_WAIT &&
                               (mem_op == INT_PUSH_IP || mem_op == INT_READ_IP);
    fes_286_data operand (
        .clk(clk), .reset(reset), .enable(enable), .start(eu == EU_DATA_START || xlat_start || stack_start || string_start),
        .write(stack_start ? !op[0] : mem_write && !xlat_start && !string_start),
        .word_access(string_start ? word_op : stack_start || (mem_word && !xlat_start)),
        .linear(string_start ? (string_input ? port_dx : source_segment + {8'd0, gpr[SI]}) :
                stack_start ? seg_base[SS] + {8'd0, stack_first} :
                xlat_start ? seg_base[DS] + {8'd0, xlat_offset} : mem_address),
        .store_data(stack_start ? (stack_flags ? flags : gpr[DI]) : mem_wdata),
        .chain(stack_chain || table_chain || frame_chain || string_chain || divide_stack_chain || divide_vector_chain),
        .next_write(string_chain ? mem_op == INS_READ || mem_op == OUTS_LOAD : frame_chain ? frame_store : mem_write && !divide_vector_chain),
        .next_linear(string_chain ? string_next :
                     divide_vector_chain ? active_idt_base + (mem_op == INT_PUSH_IP ? 24'd0 : 24'd2) :
                     table_chain ? mem_address + 24'd2 :
                     seg_base[SS] + {8'd0, divide_stack_chain ? entry_next_push : frame_chain ? frame_next : stack_next}),
        .next_store_data(string_chain ? data_rdata :
                         frame_chain ? (mem_op == ENTER_READ ? data_rdata : push_offset) :
                         table_chain ? table_next :
                         divide_stack_chain ? (mem_op == INT_PUSH_FLAGS ? segment[CS] : saved_next_ip) :
                         gpr[3'd6 - stack_multi_index]),
        .busy(data_busy), .done(data_done), .split(data_split), .load_data(data_rdata),
        .request(data_request), .req_write(data_write), .req_address(data_address),
        .req_lanes(data_lanes), .req_wdata(data_wdata),
        .admitted(accept && data_request),
        .cycle_done(complete && (status == IOR || status == IOW || status == MEMR || status == MEMW)),
        .bus_rdata(rdata)
    );

    task automatic continue_memory(
        input mem_op_t operation, input logic write, word_access,
        input logic [23:0] operand_base, input logic [15:0] offset, value
    );
        // A 286 word at offset FFFF faults instead of wrapping to offset 0.
        // Protected operands have already passed their full range check.
        if (word_access && offset == 16'hffff) unsupported <= 1;
        else begin
            mem_op <= operation;
            mem_write <= write;
            mem_word <= word_access;
            mem_address <= operand_base + {8'd0, offset};
            mem_wdata <= value;
            eu <= EU_DATA_START;
        end
    endtask

    task automatic access_memory(
        input mem_op_t operation, input logic write, word_access,
        input logic [23:0] operand_base, input logic [15:0] offset, value, input logic [2:0] dest
    );
        continue_memory(operation, write, word_access, operand_base, offset, value);
        mem_dest <= dest;
        saved_next_ip <= next_ip;
    endtask

    // INT saves the fall-through IP. Faults restart the original instruction,
    // including failed INT and IRET. Gate/selector checks precede frame writes.
    task automatic start_event(input event_t kind, input logic [7:0] vector,
                               input logic [15:0] resume_ip, error_code);
        event_kind <= kind;
        step_pending <= 0;
        int_vector <= vector;
        event_ip <= resume_ip;
        event_error <= error_code;
        clocks_left <= 0;
        intr_shadow <= 0;
        eu <= EU_GATE;
    endtask

    task automatic fault(input logic [7:0] vector, input logic [15:0] error_code);
        // 80286 PRM ch. 9. A second fault during a contributory fault
        // selects #DF. A fault while loading a task can still use a task
        // gate before SS is usable.
        if ((!descriptor_loaded[SS] && !task_loading) ||
            (event_kind == EXCEPTION && int_vector == DOUBLE_FAULT)) begin
            step_pending <= 0;
            eu <= EU_SHUTDOWN;
        end else if (event_kind == EXCEPTION && int_vector inside {DE, INVALID_TSS, NP, STACK_FAULT, GP})
            start_event(EXCEPTION, DOUBLE_FAULT, ip, 0);
        else start_event(EXCEPTION, vector, ip, error_code);
    endtask

    // TI selects the cached LDT. Index zero is valid there. RPL never
    // participates in the address, but TI is retained in fault codes.
    function automatic logic outside_table(input logic [15:2] sel);
        return sel[15:2] == 0 || (sel[2] && ldtr[15:2] == 0) ||
               {sel[15:3], 3'b111} > (sel[2] ? ldt_limit : active_gdt_limit);
    endfunction

    // Selector probes report invisibility through ZF. They do not set
    // accessed bits, require presence or install a descriptor cache.
    typedef enum logic [1:0] {VERIFY_READ, VERIFY_WRITE, LOAD_RIGHTS, LOAD_LIMIT} query_t;
    query_t query_kind;
    logic [2:0] query_dest;
    logic [1:0] query_rpl;
    wire [7:0] rights = data_rdata[15:8];
    wire query_code = rights[4] && rights[3];
    wire query_visible = (query_code && rights[2]) ||
                         (rights[6:5] >= cpl && rights[6:5] >= query_rpl);
    wire query_valid = query_kind == VERIFY_READ ? rights[4] && (!query_code || rights[1]) :
                       query_kind == VERIFY_WRITE ? rights[4] && !query_code && rights[1] :
                       rights[4] || rights[3:0] inside {1,2,3} ||
                       (query_kind == LOAD_RIGHTS && rights[3:0] inside {4,5});
    task automatic probe_selector(input logic [15:0] sel, resume_ip);
        if (outside_table(sel[15:2])) begin
            flags[ZF] <= 0;
            ip <= resume_ip;
            eu <= EU_IDLE;
        end else begin
            query_rpl <= sel[1:0];
            saved_next_ip <= resume_ip;
            continue_memory(QUERY_LIMIT, 0, 1, sel[2] ? ldt_base : active_gdt_base,
                            {sel[15:3], 3'b000}, 0);
        end
    endtask

    typedef enum logic [1:0] {SEG_MOV, SEG_POP, SEG_POINTER} seg_action_t;
    seg_action_t seg_action;
    logic [2:0] pointer_dest;
    task automatic commit_segment_side_effect(input seg_action_t action);
        if (action == SEG_POP) gpr[SP] <= pop_offset;
        if (action == SEG_POINTER) write_reg(pointer_dest, 1, pointer_offset);
    endtask

    task automatic read_descriptor(input logic [1:0] target, input logic [15:0] selector, offset,
                                   input seg_action_t action, input logic [15:0] resume_ip);
        seg_action <= action;
        if (selector[15:2] == 0 && target inside {DS,ES}) begin
            descriptor_loaded[target] <= 0;
            segment[target] <= selector;
            commit_segment_side_effect(action);
            ip <= resume_ip;
            eu <= EU_IDLE;
        end else if (outside_table(selector[15:2]) || (target == CS &&
                    ((event_kind == NORMAL && selector[1:0] > cpl) ||
                     (event_kind == RETURNING && selector[1:0] < cpl))))
            fault(GP, {selector[15:2], 1'b0, event_kind == EXTERNAL});
        else begin
            descriptor_selector <= selector;
            descriptor_target <= target;
            descriptor_ip <= offset;
            saved_next_ip <= resume_ip;
            mem_dest <= 0;
            continue_memory(MEM_DT_LIMIT, 0, 1, selector[2] ? ldt_base : active_gdt_base,
                            {selector[15:3], 3'b000}, 0);
        end
    endtask

    // The first lookup may name code, a TSS or a gate. Only a direct
    // code transfer requires RPL <= CPL before considering descriptor DPL.
    task automatic far_transfer(input logic is_call, input logic [15:0] sel, offset, resume_ip);
        if (outside_table(sel[15:2]))
            fault(GP, {sel[15:2], 2'b00});
        else begin
            event_kind <= is_call ? FAR_CALL : FAR_JUMP;
            event_ip <= resume_ip;
            param_words <= 0;
            descriptor_selector <= sel;
            descriptor_ip <= offset;
            descriptor_target <= CS;
            access_memory(MEM_DT_LIMIT, 0, 1, sel[2] ? ldt_base : active_gdt_base,
                          {sel[15:3], 3'b000}, 0, 0);
        end
    endtask

    localparam logic [2:0] LOAD_LDT=5, LOAD_TR=6, LOAD_STACK=7;
    task automatic load_system(input logic is_tr, input logic [15:0] sel, resume_ip);
        if (!is_tr && sel[15:2] == 0) begin
            ldtr <= sel;
            ip <= resume_ip;
            eu <= EU_IDLE;
        end else if (sel[2] || outside_table(sel[15:2])) fault(GP, {sel[15:2], 2'b00});
        else begin
            descriptor_selector <= sel;
            saved_next_ip <= resume_ip;
            mem_dest <= is_tr ? LOAD_TR : LOAD_LDT;
            continue_memory(MEM_DT_LIMIT, 0, 1, active_gdt_base, {sel[15:3], 3'b000}, 0);
        end
    endtask

    wire [15:0] selector_error = {descriptor_selector[15:2], 1'b0, event_kind == EXTERNAL};
    wire [15:0] switch_error = {switch_ss[15:2], 1'b0, event_kind == EXTERNAL};
    wire [1:0] dpl = data_rdata[14:13];
    wire [1:0] rpl = descriptor_selector[1:0];
    // Keep the segment subset identical for explicit and TSS loads.
    function automatic logic valid_segment(input logic [1:0] target, input logic [3:0] kind);
        case (target)
            CS: return kind inside {4'hd, 4'hf}; // readable code
            SS: return kind inside {4'h9, 4'hb};
            default: return kind inside {4'h8, 4'h9, 4'ha, 4'hb, 4'hd, 4'hf};
        endcase
    endfunction
    wire code_target = descriptor_target == CS;
    // Type bit 2 selects expand-down only for data. Conforming code
    // executes at the caller's CPL, including through interrupt gates.
    wire expand_down = data_rdata[12:10] == 3'b101;
    wire conforming = data_rdata[12:10] == 3'b111;
    wire [1:0] effective_ring = !conforming ? dpl : !code_target ? 2'd3 :
                                event_kind == RETURNING ? rpl : cpl;
    wire valid_privilege = conforming ? (!code_target || dpl <= effective_ring) :
                           code_target ? (far_operand ? dpl == cpl && rpl <= cpl :
                            entering ? dpl <= cpl :
                            event_kind == RETURNING ? dpl == rpl : dpl == cpl) :
                           descriptor_target == SS ? dpl == cpl && rpl == cpl :
                           dpl >= cpl && dpl >= rpl;
    wire changing_ring = code_target && effective_ring != cpl;
    wire [15:0] system_selector = reg_field[0] ? tr : ldtr;

    // A task switch saves the dynamic words at 0Eh..28h. The LDT
    // selector at 2Ah, the privilege stacks and the link are static.
    localparam logic [2:0] TASK_TABLE = 1;
    typedef enum logic [2:0] {TSS_DESC, TSS_LDT, TSS_SS, TSS_CS, TSS_ES, TSS_DS} task_part_t;
    task_part_t task_part;
    logic [3:0] task_word;
    logic [15:0] next_tr, next_tss_limit;
    logic [23:0] next_tss_base;
    logic [7:0] next_tss_access;
    wire task_return = event_kind == RETURNING;
    wire nesting = !task_return && event_kind != FAR_JUMP;
    wire [15:0] task_offset = 16'd14 + {11'd0, task_word, 1'b0};
    wire [1:0] task_seg = task_part == TSS_CS ? CS : task_part == TSS_SS ? SS :
                          task_part == TSS_DS ? DS : ES;
    wire [15:0] task_sel = task_part == TSS_LDT ? ldtr : segment[task_seg];
    wire [15:0] task_error_code = {task_sel[15:2], 2'b00};
    wire [15:0] old_tss_error = {tr[15:2], 1'b0, event_kind == EXTERNAL};
    // Indices 2..9 map to AX..DI and 10..13 to ES, CS, SS, DS.
    wire [2:0] task_gpr_index = task_word[2:0] - 3'd2;
    wire [1:0] task_seg_index = task_word[1:0] - 2'd2;
    wire [15:0] task_save_data = task_word == 0 ? event_ip :
                                 task_word == 1 ? (task_return ? flags & 16'hbfff : flags) :
                                 task_word < 10 ? gpr[task_gpr_index] :
                                                  segment[task_seg_index];

    // Task gates bypass the TSS DPL check. IRET requires a busy backlink.
    task automatic lookup_task(input logic [15:0] sel, input logic returning);
        if (sel[2] || outside_table(sel[15:2]))
            fault(returning ? INVALID_TSS : GP, {sel[15:2], 1'b0, event_kind == EXTERNAL});
        else begin
            descriptor_selector <= sel;
            task_part <= TSS_DESC;
            mem_dest <= TASK_TABLE;
            continue_memory(MEM_DT_LIMIT, 0, 1, active_gdt_base, {sel[15:3], 3'b000}, 0);
        end
    endtask

    task automatic begin_switch();
        if (descriptor_selector[2] || data_rdata[12:8] != (task_return ? 5'd3 : 5'd1))
            fault(task_return ? INVALID_TSS : GP, selector_error);
        else if (!data_rdata[15]) fault(NP, selector_error);
        else if (table_limit < 43) fault(INVALID_TSS, selector_error);
        else if (tr[15:2] == 0 || tss_limit < 43) fault(INVALID_TSS, old_tss_error);
        else begin
            next_tr <= descriptor_selector;
            next_tss_limit <= table_limit;
            next_tss_base <= {data_rdata[7:0], table_low};
            next_tss_access <= data_rdata[15:8];
            task_word <= 0;
            eu <= EU_TASK_SAVE;
        end
    endtask

    task automatic set_task_busy();
        continue_memory(TASK_SET_BUSY, 1, 0, active_gdt_base,
                        {next_tr[15:3], 3'd5}, {8'd0, next_tss_access | 8'h02});
    endtask

    task automatic install_task();
        tr <= next_tr;
        tss_base <= next_tss_base;
        tss_limit <= next_tss_limit;
        // No sequential fetch may use a partly reloaded CS. Keep the
        // old local table inaccessible until the incoming LDTR validates.
        task_loading <= 1;
        ldt_base <= 0;
        ldt_limit <= 0;
        control_bits[3] <= 1; // TS
        descriptor_loaded <= 0;
        intr_shadow <= 0;
        step_pending <= 0;
        task_word <= 0;
        eu <= EU_TASK_LOAD;
    endtask

    task automatic load_task_descriptor();
        if (task_part == TSS_DESC) begin_switch();
        else if (task_part == TSS_LDT) begin
            if (data_rdata[12:8] != 2 || !data_rdata[15]) fault(INVALID_TSS, task_error_code);
            else begin
                ldt_base <= {data_rdata[7:0], table_low};
                ldt_limit <= table_limit;
                eu <= EU_TASK_NEXT;
            end
        end else if (!valid_segment(task_seg, data_rdata[12:9]) ||
                     (conforming ? (task_seg == CS && dpl > cpl) :
                      task_seg == CS || task_seg == SS ? dpl != cpl || task_sel[1:0] != cpl :
                      dpl < cpl || dpl < task_sel[1:0]))
            fault(INVALID_TSS, task_error_code);
        else if (!data_rdata[15]) fault(task_seg == SS ? STACK_FAULT : NP, task_error_code);
        else begin
            seg_limit[task_seg] <= expand_down ? 16'hffff : table_limit;
            seg_floor[task_seg] <= data_floor(expand_down, table_limit);
            seg_base[task_seg] <= {data_rdata[7:0], table_low};
            seg_dpl[task_seg] <= conforming ? 2'd3 : dpl;
            seg_writable[task_seg] <= data_rdata[12:9] inside {4'h9, 4'hb};
            descriptor_loaded[task_seg] <= 1;
            if (data_rdata[8]) eu <= EU_TASK_NEXT;
            else continue_memory(TASK_ACCESSED, 1, 0, mem_address, 1, {8'd0, data_rdata[15:9], 1'b1});
        end
    endtask

    task automatic return_to_outer();
        // Segment caches retain their DPL even if the table has changed.
        if (seg_dpl[DS] < target_ring) begin
            descriptor_loaded[DS] <= 0;
            segment[DS] <= 0;
        end
        if (seg_dpl[ES] < target_ring) begin
            descriptor_loaded[ES] <= 0;
            segment[ES] <= 0;
        end
        if (!retf) flags <= restored_flags;
        event_kind <= NORMAL;
    endtask

    task automatic delay_operand(input logic word_access);
        if (operand_address_clocks != 0 && !(word_access && ea_offset == 16'hffff)) begin
            operand_fetch_hold <= first_after_refill && mode == 1 && !decoded[0].segment_override;
            clocks_left <= operand_address_clocks;
            eu <= EU_OPERAND_ADDRESS;
        end
    endtask

    task automatic finish_memory();
        ip <= saved_next_ip;
        eu <= EU_IDLE;
    endtask

    task automatic start_call(
        input logic far_call, input logic [15:0] offset, selector,
        input logic [23:0] code_base, input logic [15:0] return_ip
    );
        branch_ip <= offset;
        branch_cs <= selector;
        branch_base <= code_base;
        saved_next_ip <= return_ip;
        continue_memory(far_call ? STACK_CALL_CS : STACK_CALL_IP, 1, 1, seg_base[SS],
                        push_offset, far_call ? segment[CS] : return_ip);
    endtask

    task automatic redirect_to(
        input logic [15:0] offset, selector, input logic [23:0] code_base, input logic [2:0] delay_clocks
    );
        branch_ip <= offset;
        branch_cs <= selector;
        branch_base <= code_base;
        clocks_left <= delay_clocks;
        eu <= EU_REDIRECT;
    endtask

    function automatic [15:0] loaded_flags(input logic [15:0] value);
        // In 286 real mode POPF and IRET leave IOPL and NT clear.
        // DOS memory managers use this to distinguish a 386.
        return (value & 16'h0fd5) | 16'h0002;
    endfunction

    // DAA/DAS use two decimal digits in AL. AAA/AAS adjust the
    // unpacked digit and its carry in AH as a single word on the 286.
    // The Harris status bits describe AL before the final ASCII mask.
    wire digit_low = flags[AF] || al[3:0] > 4'd9;
    wire digit_high = op[4] ? digit_low : flags[CF] || al > 8'h99;
    wire [15:0] correction = {7'd0, op[4] && digit_low,
                              !op[4] && digit_high ? 4'h6 : 4'h0,
                              digit_low ? 4'h6 : 4'h0};
    wire [15:0] adjusted = op[3] ? gpr[AX] - correction : gpr[AX] + correction;
    wire digit_overflow = (adjusted[7] != al[7]) && (al[7] == op[3]);
    // DAS can borrow from a low digit correction alone.
    wire digit_carry = digit_high || (op[3] && digit_low && al < 6);

    // AAM reverses the byte DIV outputs. AAD adds the low product
    // byte to AL. Harris D5h sets both OF and CF to this byte carry.
    wire [8:0] aad_sum = {1'b0, md_ax[7:0]} + {1'b0, al};
    wire aad_aux = md_ax[4] ^ al[4] ^ aad_sum[4];
    wire [15:0] md_upper = md_word ? md_dx : {8'd0, md_ax[15:8]};
    wire [7:0] adjust_al = md_divide ? md_ax[15:8] : aad_sum[7:0];
    wire adjust_carry = !md_divide && aad_sum[8];
    fes_286_muldiv muldiv (
        .clk(clk), .reset(reset), .enable(enable), .start(eu == EU_MULDIV_START && !md_prefix_wait), .divide(md_divide),
        .word_access(md_word), .signed_operands(md_signed),
        .ax_in(md_immediate || md_adjust ? md_factor : gpr[AX]), .dx_in(gpr[DX]), .operand(md_value),
        .busy(md_busy), .done(md_done), .divide_error(md_error), .carry_out(md_carry),
        .ax_out(md_ax), .dx_out(md_dx), .fault_flags(md_fault_flags)
    );

    fes_286_shift shifter (
        .clk(clk), .reset(reset), .enable(enable), .start(eu == EU_SHIFT_START),
        .word_access(sh_word), .carry_in(flags[CF]), .operation(sh_operation), .count(sh_count),
        .operand(sh_value), .busy(sh_busy), .done(sh_done), .result(sh_result),
        .flags(sh_flags), .flag_mask(sh_mask)
    );

    // Harris 80C286 fig. 29 and Local Bus Usage Priorities. The second
    // byte of an odd word (memory or I/O) takes precedence over HOLD.
    // Keep inta_second asserted from the first INTA completion to the
    // vector completion. HLDA eligibility can then use registered state
    // directly, without decoding the EU on the combinational pin path.
    // A memory XCHG implicitly locks the bus, including both beats of
    // either odd operand. A pending HOLD can win before the first read
    // or at the boundary completing the final write.
    logic exchange_lock;
    wire exchange_end = mem_op == MEM_XCHG_STORE && data_done;
    logic hold_sample, hold_pending;
    wire relinquish = hlda || (hold_sample && !inta_second && !io_split && !data_split &&
                               (!exchange_lock || exchange_end));
    always_ff @(posedge clk) begin
        if (reset || exchange_end) exchange_lock <= 0;
        else if (accept && data_request && mem_op == MEM_XCHG_LOAD) exchange_lock <= 1;
    end
    // Intel 210760-002 figs. 3-63..65. From the first sampling edge,
    // allow two BCLKs to enter Th and one to drop HLDA. The last Tc
    // must pass through Ti. Keep the final Th after HLDA falls clear
    // of Ts. Only the bus stops, the IU and EU can use queued bytes.
    assign grantable = hold_sample && hold_pending && phase == 0 && !inta_second && !exchange_lock;
    always_ff @(posedge clk) begin
        if (reset) begin
            hold_sample <= 0;
            hold_pending <= 0;
            hlda <= 0;
        end else if (enable) begin
            hold_sample <= hold;
            hold_pending <= hold_sample;
            hlda <= grantable;
        end
    end
    wire bus_request = load_request || halt_status || out_in || restart ||
                       inta_request || data_request || fetch;
    fes_286_bus bus (
        .clk(clk), .reset(reset), .enable(enable),
        .request(bus_request && !relinquish),
        .accept(accept), .req_status(req_status), .req_address(req_address),
        .req_lanes(req_lanes), .req_wdata(data_request ? data_wdata : req_status == IOW ? req_wdata : 16'd0),
        // Intel specifies at least two Tc clocks for the vector cycle.
        .ready(ready && !(status == INTA && inta_second && !inta_second_tc)), .complete(complete), .phase(phase),
        .status(status), .address(address), .lanes(lanes), .wdata(wdata)
    );

    always_ff @(posedge clk) begin
        if (reset) begin
            fetch_ip <= replay ? {1'b0, replay_ip} : 17'h0fff0;
            ip <= replay ? replay_ip : 16'hfff0;
            for (int i = 0; i < 8; i++) gpr[i] <= replay ? replay_gpr[16*i +: 16] : 16'd0;
            load_segment(ES, replay ? replay_es : 16'd0);
            load_segment(SS, replay ? replay_ss : 16'd0);
            load_segment(DS, replay ? replay_ds : 16'd0);
            segment[CS] <= replay ? replay_cs : 16'hf000;
            seg_base[CS] <= replay ? {4'd0, replay_cs, 4'd0} : 24'hff0000;
            flags <= replay ? loaded_flags(replay_flags) : 16'h0002;
            control_bits <= 0;
            task_loading <= 0;
            retf <= 0;
            param_words <= 0;
            event_kind <= NORMAL;
            step_pending <= 0;
            idt_base <= 0;
            idt_limit <= 16'h03ff;
            gdt_base <= 0;
            gdt_limit <= 0;
            // LMSW changes PE without invalidating the real-mode caches.
            // CS write access follows cs_read_only, including LOADALL.
            descriptor_loaded <= 4'hf;
            seg_writable <= 4'hd;
            cpl <= 0;
            ldtr <= 0;
            tr <= 0;
            ldt_limit <= 0;
            tss_limit <= 0;
            ldt_base <= 0;
            tss_base <= 0;
            for (int i = 0; i < 4; i++) seg_dpl[i] <= 0;
            for (int i = 0; i < 4; i++) begin
                seg_limit[i] <= 16'hffff;
                seg_floor[i] <= 0;
            end
            branch_cs <= 0;
            branch_base <= 0;
            mem_op <= MEM_STORE;
            operand_fetch_hold <= 0;
            pop_base <= 0;
            pop_destination <= 0;
            stack_multi_index <= 0;
            frame_left <= 0;
            frame_source <= 0;
            frame_target <= 0;
            frame_sp <= 0;
            mem_write <= 0;
            mem_word <= 0;
            mem_address <= 0;
            mem_wdata <= 0;
            exchange_read <= 0;
            mem_dest <= 0;
            mem_alu_operation <= 0;
            mem_alu_preserve_carry <= 0;
            mem_direct_unary <= 0;
            mem_alu_dest_memory <= 0;
            mem_alu_test <= 0;
            pending_shift_mask <= 0;
            sh_operation <= 0;
            sh_word <= 0;
            sh_mem <= 0;
            sh_count <= 0;
            sh_value <= 0;
            pointer_base <= 0;
            pointer_offset <= 0;
            pointer_next <= 0;
            pointer_segment <= ES;
            mem_alu_other <= 0;
            pending_alu_flags <= 0;
            md_divide <= 0;
            md_refill <= 0;
            md_word <= 0;
            md_signed <= 0;
            md_memory <= 0;
            md_prefix_wait <= 0;
            divide_entry <= 0;
            divide_error_clocks <= 0;
            md_immediate <= 0;
            md_adjust <= 0;
            md_dest <= 0;
            md_factor <= 0;
            md_value <= 0;
            string_repeat <= 0;
            ins_gap <= 0;
            string_base <= 0;
            string_value <= 0;
            pointer_action <= PTR_LOAD;
            saved_next_ip <= 0;
            return_adjust <= 0;
            int_vector <= 0;
            intr_q <= 0;
            intr_eligible <= 0;
            intr_shadow <= 0;
            inta_second <= 0;
            inta_second_tc <= 0;
            branch_ip <= 0;
            refill_after_branch <= 0;
            first_after_refill <= 1;
            cs_read_only <= 0;
            refill_clocks <= 0;
            bytes_q <= 0;
            byte_count <= 0;
            partial_count <= 0;
            partial_bytes <= 0;
            decoded_count <= 0;
            halt_queued <= 0;
            transfer_queued <= 0;
            for (int i = 0; i < 3; i++) decoded[i] <= 0;
            clocks_left <= 0;
            io_port <= 0;
            io_next_ip <= 0;
            io_value <= 0;
            io_read <= 0;
            io_word <= 0;
            io_second <= 0;
            io_byte <= 0;
            esc_step <= 0;
            esc_delay <= 0;
            esc_memory <= 0;
            esc_gap <= 0;
            esc_offset <= 0;
            esc_segment <= 0;
            halted <= 0;
            unsupported <= 0;
            eu <= EU_IDLE;
        end else if (enable) begin
            intr_q <= intr;
            intr_eligible <= intr_q && intr;
            operand_fetch_hold <= 0;
            if (accept && select_fetch)
                fetch_ip <= fetch_ip + (one_byte ? 17'd1 : 17'd2);
            // The first three fetch slots set the earliest dispatch.
            // At the CS limit the BIU leaves the bus idle, but the IU
            // still takes the two clocks of each suppressed slot. Harris
            // LOOP 3424 and JE 2512 both redirect to FFFC and show this.
            if (!cold_ready) begin
                if (code_done)
                    refill_clocks <= refill_clocks + 3'd2;
                else if (past_limit && phase == 0)
                    refill_clocks <= refill_clocks + 3'd1;
            end

            byte_count <= next_byte_count[2:0];
            if (code_done)
                bytes_q <= remaining_bytes |
                           ({32'd0, fetch_data} << (8 * retained));
            else
                bytes_q <= remaining_bytes;

            if (dispatch) begin
                decoded[0] <= decoded[1];
                decoded[1] <= decoded[2];
            end
            if (decode) begin
                decoded[decoded_count - 2'(dispatch)] <= assembled;
                partial_count <= 0;
                partial_bytes <= 0;
                if (decode_halt) halt_queued <= 1;
                if (decode_transfer) transfer_queued <= 1;
            end else if (collect_partial) begin
                partial_count <= candidate_count;
                partial_bytes <= candidate;
            end
            decoded_count <= decoded_count + 2'(decode) - 2'(dispatch);

            if ((eu == EU_MULDIV_WAIT || eu == EU_DIVIDE_FAULT) && divide_error_clocks != 0)
                divide_error_clocks <= divide_error_clocks - 1'd1;

            case (eu)
                EU_LOADALL: if (load_finish) begin
                    if (load_invalid) unsupported <= 1;
                    else begin
                        for (int i = 0; i < 8; i++) gpr[i] <= load_gpr[i];
                        for (int i = 0; i < 4; i++) begin
                            segment[i] <= load_selector[i];
                            seg_base[i] <= load_base[i];
                        end
                        control_bits <= {load_msw, 1'b0};
                        idt_base <= 0;
                        idt_limit <= 16'h03ff;
                        gdt_base <= load_gdt_base;
                        gdt_limit <= load_gdt_limit;
                        ip <= load_ip;
                        cs_read_only <= load_code_read_only;
                        flags <= loaded_flags(load_flags);
                        redirect_to(load_ip, load_selector[CS], load_base[CS], 1);
                    end
                end
                EU_STRING: begin
                    if (string_source_fault || string_dest_fault)
                        fault(string_source_fault && string_segment == SS ? STACK_FAULT : GP, 0);
                    else case (string_op)
                        0: continue_memory(INS_READ, 0, mem_word, port_dx, 0, 0);
                        1: continue_memory(OUTS_LOAD, 0, mem_word, string_base, gpr[SI], 0);
                        2: continue_memory(MEM_MOVS_LOAD, 0, mem_word, string_base, gpr[SI], 0);
                        3: continue_memory(MEM_CMPS_SRC, 0, mem_word, string_base, gpr[SI], 0);
                        5: continue_memory(MEM_STOS, 1, mem_word, seg_base[ES], gpr[DI], gpr[AX]);
                        7: continue_memory(MEM_SCAS, 0, mem_word, seg_base[ES], gpr[DI], 0);
                        default: continue_memory(MEM_LODS, 0, mem_word, string_base, gpr[SI], 0);
                    endcase
                end
                EU_TASK_SAVE: continue_memory(TASK_SAVE, 1, 1, tss_base, task_offset, task_save_data);
                EU_TASK_LOAD: continue_memory(TASK_LOAD, 0, 1, tss_base, task_offset, 0);
                EU_TASK_SEG: begin
                    // Load the new LDT before resolving any local selectors.
                    // Load SS first so later faults run on the incoming stack.
                    if (task_sel[15:2] == 0 && task_part inside {TSS_LDT, TSS_DS, TSS_ES})
                        eu <= EU_TASK_NEXT;
                    else if ((task_part == TSS_LDT && task_sel[2]) || outside_table(task_sel[15:2]))
                        fault(INVALID_TSS, task_error_code);
                    else begin
                        mem_dest <= TASK_TABLE;
                        continue_memory(MEM_DT_LIMIT, 0, 1, task_sel[2] ? ldt_base : active_gdt_base,
                                        {task_sel[15:3], 3'b000}, 0);
                    end
                end
                EU_TASK_NEXT: begin
                    eu <= EU_TASK_SEG;
                    case (task_part)
                        TSS_LDT: task_part <= TSS_SS;
                        TSS_SS: task_part <= TSS_CS;
                        TSS_CS: task_part <= TSS_ES;
                        TSS_ES: task_part <= TSS_DS;
                        default: begin
                            if (push_error) begin
                                if (stack_word_fault(push_offset)) fault(STACK_FAULT, 0);
                                else continue_memory(TASK_ERROR, 1, 1, seg_base[SS], push_offset, event_error);
                            end else eu <= EU_TASK_START;
                        end
                    endcase
                end
                EU_TASK_START: begin
                    if (ip > seg_limit[CS]) fault(GP, 0);
                    else begin
                        cs_read_only <= 1;
                        event_kind <= NORMAL;
                        redirect_to(ip, segment[CS], seg_base[CS], 1);
                    end
                end
                EU_GATE: begin
                    if ((gate_offset | 16'd7) > active_idt_limit) fault(GP, gate_error);
                    else access_memory(MEM_DT_LIMIT, 0, 1, active_idt_base, gate_offset, 0, 4);
                end
                EU_ENTER_HANDLER: begin
                    descriptor_loaded[CS] <= 1;
                    seg_limit[CS] <= table_limit;
                    cs_read_only <= 1;
                    if (!calling) begin
                        flags[TF] <= 0;
                        flags[14] <= 0; // NT
                        if (interrupt_gate) flags[IF_BIT] <= 0;
                    end
                    event_kind <= NORMAL;
                    redirect_to(descriptor_ip, {descriptor_selector[15:2], cpl}, descriptor_base, 1);
                end
                EU_SWITCH: if (!switch_access[0]) begin
                    // Defer the CS accessed bit until the new stack is valid.
                    continue_memory(SWITCH_ACCESSED, 1, 0, switch_access_address, 1,
                                    {8'd0, switch_access[7:1], 1'b1});
                end else begin
                    // Both descriptors and the complete frame have passed
                    // validation. No fault can expose a half-switched stack.
                    segment[SS] <= switch_ss;
                    seg_limit[SS] <= descriptor_down ? 16'hffff : table_limit;
                    seg_floor[SS] <= data_floor(descriptor_down, table_limit);
                    seg_base[SS] <= descriptor_base;
                    seg_dpl[SS] <= target_ring;
                    seg_writable[SS] <= 1;
                    descriptor_loaded[SS] <= 1;
                    gpr[SP] <= switch_sp;
                    cpl <= target_ring;
                    if (entering) begin
                        // Preserve the old SS:SP, then share the ordinary pushes.
                        old_sp <= gpr[SP];
                        param_base <= seg_base[SS];
                        continue_memory(PUSH_OLD_SS, 1, 1, descriptor_base,
                                        switch_sp - 16'd2, segment[SS]);
                        table_limit <= switch_limit;
                        table_low <= switch_base[15:0];
                        descriptor_high <= switch_base[23:16];
                        descriptor_selector <= switch_cs;
                    end else begin
                        if (retf) gpr[SP] <= switch_sp + return_adjust;
                        seg_limit[CS] <= switch_limit;
                        return_to_outer();
                        redirect_to(descriptor_ip, switch_cs, switch_base, 1);
                    end
                end
                EU_DESCRIPTOR: if (descriptor_target == CS && target_ring != cpl) begin
                    switch_cs <= {descriptor_selector[15:2], target_ring};
                    switch_limit <= table_limit;
                    switch_base <= descriptor_base;
                    if (entering) begin
                        if (tr[15:2] == 0 || tss_slot + 16'd3 > tss_limit)
                            fault(INVALID_TSS, {tr[15:2], 1'b0, event_kind == EXTERNAL});
                        else continue_memory(SWITCH_SP, 0, 1, tss_base, tss_slot, 0);
                    end else continue_memory(SWITCH_SP, 0, 1, seg_base[SS], gpr[SP] + return_size[15:0], 0);
                end else if (entering) begin
                    // CALL saves only CS:IP. Interrupts save FLAGS first.
                    if (calling) continue_memory(INT_PUSH_CS, 1, 1, seg_base[SS], push_offset, segment[CS]);
                    else continue_memory(INT_PUSH_FLAGS, 1, 1, seg_base[SS], push_offset, flags);
                end else begin
                    // A fault or stalled accessed-bit write must never expose
                    // a partially installed segment cache.
                    descriptor_loaded[descriptor_target] <= 1;
                    seg_limit[descriptor_target] <= descriptor_down ? 16'hffff : table_limit;
                    seg_floor[descriptor_target] <= data_floor(descriptor_down, table_limit);
                    if (descriptor_target == CS) begin
                        if (event_kind == RETURNING) begin
                            gpr[SP] <= gpr[SP] + return_size[15:0];
                            if (!retf) flags <= restored_flags;
                        end
                        event_kind <= NORMAL;
                        cs_read_only <= 1;
                        redirect_to(descriptor_ip, {descriptor_selector[15:2], cpl}, descriptor_base, 1);
                    end else begin
                        commit_segment_side_effect(seg_action);
                        seg_dpl[descriptor_target] <= target_ring;
                        seg_writable[descriptor_target] <= descriptor_writable;
                        segment[descriptor_target] <= descriptor_selector;
                        seg_base[descriptor_target] <= descriptor_base;
                        if (descriptor_target == SS) intr_shadow <= 1;
                        finish_memory();
                    end
                end
                EU_REDIRECT:
                    if (clocks_left > 1) clocks_left <= clocks_left - 1'd1;
                    else if (accept) begin
                        // Ts already carries the target, so cancel the
                        // sequential response and both queues on this edge.
                        task_loading <= 0;
                        fetch_ip <= {1'b0, branch_ip} + (restart_lanes == 2'b11 ? 17'd2 : 17'd1);
                        ip <= branch_ip;
                        seg_base[CS] <= branch_base;
                        segment[CS] <= branch_cs;
                        bytes_q <= 0;
                        byte_count <= 0;
                        partial_count <= 0;
                        partial_bytes <= 0;
                        decoded_count <= 0;
                        halt_queued <= 0;
                        transfer_queued <= 0;
                        refill_clocks <= 0;
                        refill_after_branch <= 1;
                        first_after_refill <= 1;
                        clocks_left <= 0;
                        eu <= EU_IDLE;
                    end
                EU_ESC: begin
                    if (esc_delay != 0) esc_delay <= esc_delay - 1'd1;
                    if (esc_issue && accept) begin
                        io_port <= 16'hfc;
                        esc_gap <= esc_memory && esc_step == 0;
                        esc_step <= !esc_memory && esc_step == 2 ? 3'd5 : esc_step + 1'd1;
                    end else if (complete && status == IOW) begin
                        esc_gap <= 0;
                        if (esc_step == 5) begin
                            ip <= io_next_ip;
                            clocks_left <= 2;
                            eu <= EU_IDLE;
                        end
                    end
                end
                EU_DELAY:
                    if (clocks_left > 1) clocks_left <= clocks_left - 1'd1;
                    else if (accept) begin
                        clocks_left <= 0;
                        eu <= EU_IORW;
                    end
                EU_IORW: if (out_finish) begin
                    ip <= io_next_ip;
                    eu <= EU_IDLE;
                end else if (io_done) begin
                    if (io_split) begin
                        io_byte <= rdata[15:8];
                        io_second <= 1;
                    end else begin
                        io_value <= io_second ? {rdata[7:0], io_byte} :
                                    io_word ? rdata : {8'd0, lanes[1] ? rdata[15:8] : rdata[7:0]};
                        // Bus sampling and accumulator commit occupy separate clocks.
                        eu <= EU_IN_STORE;
                    end
                end
                EU_IN_STORE: begin
                    write_reg(AX, io_word, io_value);
                    ip <= io_next_ip;
                    eu <= EU_IDLE;
                end
                EU_OPERAND_ADDRESS: begin
                    // A 6B immediate after disp16 spans the fetch word.
                    // Keep the hold through Ts so it delays the next fetch.
                    if (operand_fetch_hold && mem_op == MEM_MULDIV_LOAD && md_immediate && phase == 1)
                        operand_fetch_hold <= 1;
                    clocks_left <= clocks_left - 1'd1;
                    if (clocks_left == 1) eu <= EU_DATA_START;
                end
                EU_DATA_START: if (!data_busy) eu <= EU_DATA_WAIT;
                EU_DATA_WAIT: if (write_retire || outs_retire) begin
                    if (unary_store) commit_masked(pending_alu_flags, 6'b111110);
                    if (mem_op == INS_STORE) gpr[DI] <= string_next_index;
                    if (mem_op == OUTS_WRITE) gpr[SI] <= string_next_index;
                    if (mem_op == STACK_PUSHA) gpr[SP] <= gpr[SP] - 16'd16;
                    if (mem_op == STACK_PUSH_FLAGS) gpr[SP] <= push_offset;
                    finish_memory();
                end else if (data_done) begin
                    if ((!protected_mode && mem_op inside {STACK_CALL_CS, STACK_RETF_CS, INT_READ_CS, IRET_READ_CS}) ||
                        (!protected_mode && mem_op == MEM_PTR_SEG && pointer_action == PTR_JUMP)) cs_read_only <= 0;
                    case (mem_op)
                        MEM_STORE: finish_memory();
                        OUTS_LOAD: mem_op <= OUTS_WRITE;
                        INS_READ: begin
                            if (ins_gap) continue_memory(INS_STORE, 1, mem_word, seg_base[ES], gpr[DI], data_rdata);
                            else begin
                                mem_address <= string_next;
                                mem_op <= INS_STORE;
                            end
                        end
                        OUTS_WRITE, INS_STORE: begin
                            if (mem_op == INS_STORE) gpr[DI] <= string_next_index;
                            else gpr[SI] <= string_next_index;
                            if (string_repeat != 0) gpr[CX] <= cx - 1'd1;
                            if (string_continue) mem_op <= mem_op == INS_STORE ? INS_READ : OUTS_LOAD;
                            else if (!take_intr) begin
                                if (repeat_more && protected_mode) eu <= EU_STRING;
                                else if (repeat_more) unsupported <= 1;
                                else finish_memory();
                            end
                        end
                        MEM_DT_LIMIT, MEM_DT_BASE: begin
                            if (!mem_write) begin
                                if (mem_op == MEM_DT_LIMIT) table_limit <= data_rdata;
                                else table_low <= data_rdata;
                            end
                            mem_address <= mem_address + 24'd2;
                            mem_op <= mem_op == MEM_DT_LIMIT ? MEM_DT_BASE : MEM_DT_HIGH;
                        end
                        MEM_DT_HIGH: begin
                            if (!PROTECTED_ENTRY || mem_write) begin
                                clocks_left <= mem_dest[0] ? 3 : 2;
                                finish_memory();
                            end else if (mem_dest == TASK_TABLE) load_task_descriptor();
                            else if (mem_dest == 2) begin // LGDT
                                gdt_limit <= table_limit;
                                gdt_base <= {data_rdata[7:0], table_low};
                                finish_memory();
                            end else if (mem_dest == 3) begin // LIDT
                                idt_limit <= table_limit;
                                idt_base <= {data_rdata[7:0], table_low};
                                finish_memory();
                            end else if (mem_dest == 4) begin
                                // Only software interrupts check the gate DPL.
                                // The first two words are offset and selector.
                                if ((data_rdata[12:9] != 4'b0011 && data_rdata[12:8] != 5) ||
                                    (event_kind == SOFTWARE && cpl > dpl)) fault(GP, gate_error);
                                else if (!data_rdata[15]) fault(NP, gate_error);
                                else if (data_rdata[12:8] == 5) lookup_task(table_low, 0);
                                else begin
                                    interrupt_gate <= !data_rdata[8];
                                    read_descriptor(CS, {table_low[15:2], 2'b00}, table_limit, SEG_MOV, next_ip);
                                end
                            end else if (mem_dest inside {LOAD_LDT, LOAD_TR}) begin
                                if (data_rdata[12:8] != (mem_dest == LOAD_TR ? 5'd1 : 5'd2))
                                    fault(GP, selector_error);
                                else if (!data_rdata[15]) fault(NP, selector_error);
                                else if (mem_dest == LOAD_LDT) begin
                                    ldtr <= descriptor_selector;
                                    ldt_base <= {data_rdata[7:0], table_low};
                                    ldt_limit <= table_limit;
                                    finish_memory();
                                end else begin
                                    descriptor_high <= data_rdata[7:0];
                                    continue_memory(MEM_BUSY, 1, 0, mem_address, 1,
                                                    {8'd0, data_rdata[15:8] | 8'h02});
                                end
                            end else if (mem_dest == LOAD_STACK) begin
                                descriptor_high <= data_rdata[7:0];
                                descriptor_down <= expand_down;
                                if (!valid_segment(SS, data_rdata[12:9]) || dpl != target_ring)
                                    fault(entering ? INVALID_TSS : GP, switch_error);
                                else if (!data_rdata[15]) fault(STACK_FAULT, switch_error);
                                else if (entering && (new_top < inner_size + data_floor(expand_down, table_limit) ||
                                         (!expand_down && new_top - 17'd1 > {1'b0, table_limit})))
                                    fault(STACK_FAULT, switch_error);
                                else if (data_rdata[8]) eu <= EU_SWITCH;
                                else continue_memory(MEM_ACCESSED, 1, 0, mem_address, 1,
                                                     {8'd0, data_rdata[15:9], 1'b1});
                            end else if (far_operand && !data_rdata[12]) begin
                                if (dpl < cpl || dpl < rpl || !(data_rdata[11:8] inside {1,4,5}))
                                    fault(GP, selector_error);
                                else if (data_rdata[11:8] == 1) begin_switch();
                                else if (!data_rdata[15]) fault(NP, selector_error);
                                else if (data_rdata[11:8] == 5) lookup_task(table_low, 0);
                                else begin
                                    // Ignore the operand offset and the embedded selector RPL.
                                    event_kind <= calling ? GATE_CALL : NORMAL;
                                    param_words <= data_rdata[4:0];
                                    read_descriptor(CS, {table_low[15:2], 2'b00}, table_limit, SEG_MOV, next_ip);
                                end
                            end else begin
                                descriptor_high <= data_rdata[7:0];
                                target_ring <= effective_ring;
                                descriptor_down <= expand_down;
                                descriptor_writable <= data_rdata[12:9] inside {4'h9, 4'hb};
                                if (!valid_segment(descriptor_target, data_rdata[12:9]) || !valid_privilege)
                                    fault(GP, selector_error);
                                else if (!data_rdata[15])
                                    fault(descriptor_target == SS ? STACK_FAULT : NP, selector_error);
                                else if (code_target && descriptor_ip > table_limit) fault(GP, 0);
                                else if (entering && !changing_ring && !frame_fits) fault(STACK_FAULT, 0);
                                else if (event_kind == RETURNING && changing_ring &&
                                         outer_end > {2'b0, seg_limit[SS]})
                                    fault(STACK_FAULT, 0);
                                else if (calling && changing_ring && param_words != 0 &&
                                         ({1'b0, gpr[SP]} < seg_floor[SS] ||
                                          {1'b0, gpr[SP]} + {1'b0, param_bytes} > {1'b0, seg_limit[SS]} + 17'd1))
                                    fault(STACK_FAULT, 0);
                                else if (changing_ring) begin
                                    switch_access_address <= mem_address;
                                    switch_access <= data_rdata[15:8];
                                    eu <= EU_DESCRIPTOR;
                                end else if (data_rdata[8]) eu <= EU_DESCRIPTOR;
                                else continue_memory(MEM_ACCESSED, 1, 0, mem_address, 1,
                                                     {8'd0, data_rdata[15:9], 1'b1});
                            end
                        end
                        TASK_BACKLINK: lookup_task(data_rdata, 1);
                        TASK_SAVE: begin
                            if (task_word != 13) begin
                                task_word <= task_word + 1'b1;
                                eu <= EU_TASK_SAVE;
                            end else if (nesting) set_task_busy();
                            else continue_memory(TASK_CLEAR_READ, 0, 0, active_gdt_base,
                                                 {tr[15:3], 3'd5}, 0);
                        end
                        TASK_CLEAR_READ:
                            continue_memory(TASK_CLEAR_WRITE, 1, 0, mem_address, 0, data_rdata & 16'h00fd);
                        TASK_CLEAR_WRITE: begin
                            if (task_return) install_task();
                            else set_task_busy();
                        end
                        TASK_SET_BUSY: begin
                            if (nesting) continue_memory(TASK_LINK, 1, 1, next_tss_base, 0, tr);
                            else install_task();
                        end
                        TASK_LINK: install_task();
                        TASK_LOAD: begin
                            if (task_word == 0) ip <= data_rdata;
                            else if (task_word == 1)
                                flags <= (data_rdata & 16'h7fd5) | (nesting ? 16'h4002 : 16'h0002);
                            else if (task_word < 10) gpr[task_gpr_index] <= data_rdata;
                            else if (task_word < 14) begin
                                segment[task_seg_index] <= data_rdata;
                                if (task_word == 11) cpl <= data_rdata[1:0];
                            end
                            if (task_word == 14) begin
                                ldtr <= data_rdata;
                                task_part <= TSS_LDT;
                                eu <= EU_TASK_SEG;
                            end else begin
                                task_word <= task_word + 1'b1;
                                eu <= EU_TASK_LOAD;
                            end
                        end
                        TASK_ACCESSED: eu <= EU_TASK_NEXT;
                        TASK_ERROR: begin
                            gpr[SP] <= push_offset;
                            eu <= EU_TASK_START;
                        end
                        MEM_SELECTOR: load_system(mem_dest[0], data_rdata, saved_next_ip);
                        MEM_BUSY: begin
                            tr <= descriptor_selector;
                            tss_base <= descriptor_base;
                            tss_limit <= table_limit;
                            finish_memory();
                        end
                        MEM_ACCESSED: eu <= mem_dest == LOAD_STACK ? EU_SWITCH : EU_DESCRIPTOR;
                        SWITCH_ACCESSED: begin
                            switch_access[0] <= 1;
                            eu <= EU_SWITCH;
                        end
                        SWITCH_SP: begin
                            switch_sp <= data_rdata;
                            continue_memory(SWITCH_SS, 0, 1, mem_address + 24'd2, 0, 0);
                        end
                        SWITCH_SS: begin
                            if (outside_table(data_rdata[15:2]) || data_rdata[1:0] != target_ring)
                                fault(entering ? INVALID_TSS : GP,
                                      {data_rdata[15:2], 1'b0, event_kind == EXTERNAL});
                            else begin
                                switch_ss <= data_rdata;
                                mem_dest <= LOAD_STACK;
                                continue_memory(MEM_DT_LIMIT, 0, 1, data_rdata[2] ? ldt_base : active_gdt_base,
                                                {data_rdata[15:3], 3'b000}, 0);
                            end
                        end
                        PUSH_OLD_SS: begin
                            gpr[SP] <= push_offset;
                            continue_memory(PUSH_OLD_SP, 1, 1, seg_base[SS], entry_next_push, old_sp);
                        end
                        PUSH_OLD_SP, PARAM_WRITE: begin
                            gpr[SP] <= push_offset;
                            // Copy from the last word down so the caller's first
                            // argument lies immediately above the return CS.
                            if (calling && param_words != 0)
                                continue_memory(PARAM_READ, 0, 1, param_base, old_sp + param_bytes - 16'd2, 0);
                            else if (calling)
                                continue_memory(INT_PUSH_CS, 1, 1, seg_base[SS], entry_next_push, segment[CS]);
                            else continue_memory(INT_PUSH_FLAGS, 1, 1, seg_base[SS], entry_next_push, flags);
                        end
                        PARAM_READ: begin
                            param_words <= param_words - 1'b1;
                            continue_memory(PARAM_WRITE, 1, 1, seg_base[SS], push_offset, data_rdata);
                        end
                        MEM_LMSW: begin
                            control_bits <= data_rdata[3:0] | {3'd0, protected_mode};
                            finish_memory();
                        end
                        MEM_GPR, MEM_MOV_LOAD: begin
                            if (mem_op == MEM_MOV_LOAD) clocks_left <= 1;
                            write_reg(mem_dest, mem_word, data_rdata);
                            finish_memory();
                        end
                        QUERY_SELECTOR: probe_selector(data_rdata, saved_next_ip);
                        QUERY_LIMIT: begin
                            table_limit <= data_rdata;
                            continue_memory(QUERY_RIGHTS, 0, 1, mem_address, 4, 0);
                        end
                        QUERY_RIGHTS: begin
                            flags[ZF] <= query_visible && query_valid;
                            if (query_visible && query_valid && query_kind inside {LOAD_RIGHTS, LOAD_LIMIT})
                                write_reg(query_dest, 1, query_kind == LOAD_LIMIT ? table_limit : {rights, 8'd0});
                            finish_memory();
                        end
                        ARPL_READ: begin
                            flags[ZF] <= data_rdata[1:0] < mem_wdata[1:0];
                            if (data_rdata[1:0] < mem_wdata[1:0])
                                continue_memory(MEM_STORE, 1, 1, mem_address, 0, {data_rdata[15:2], mem_wdata[1:0]});
                            else finish_memory();
                        end
                        MEM_SEG: if (protected_mode)
                            read_descriptor(mem_dest[1:0], data_rdata, 0, SEG_MOV, saved_next_ip);
                        else begin
                            load_segment(mem_dest[1:0], data_rdata);
                            finish_memory();
                        end
                        MEM_MOVS_LOAD:
                            continue_memory(MEM_MOVS_STORE, 1, mem_word, seg_base[ES], gpr[DI], data_rdata);
                        MEM_MOVS_STORE: begin
                            gpr[DI] <= gpr[DI] + movs_step;
                            gpr[SI] <= gpr[SI] + movs_step;
                            if (string_repeat != 0) gpr[CX] <= cx - 1'd1;
                            if (!repeat_more) finish_memory();
                            else if (protected_mode && !take_intr) eu <= EU_STRING;
                            else if (!take_intr)
                                continue_memory(MEM_MOVS_LOAD, 0, mem_word, string_base, gpr[SI] + movs_step, 0);
                        end
                        MEM_ALU_LOAD: begin
                            if (mem_alu_operation != 7 && !mem_alu_test && mem_alu_dest_memory) begin
                                // Preserve the resolved operand address from the read.
                                mem_op <= MEM_ALU_STORE;
                                mem_write <= 1;
                                mem_wdata <= alu_result;
                                pending_alu_flags <= alu_flags;
                                eu <= EU_DATA_START;
                            end else begin
                                if (mem_alu_operation != 7 && !mem_alu_test) write_reg(mem_dest, mem_word, alu_result);
                                commit_alu_flags(alu_flags);
                                finish_memory();
                            end
                        end
                        MEM_CMP_IMMEDIATE: begin
                            commit_alu_flags(alu_flags);
                            finish_memory();
                            clocks_left <= 2;
                        end
                        MEM_ALU_STORE: begin
                            commit_masked(pending_alu_flags, {5'b11111, !mem_alu_preserve_carry});
                            finish_memory();
                        end
                        MEM_NOT_LOAD: begin
                            mem_op <= MEM_STORE;
                            mem_write <= 1;
                            mem_wdata <= ~data_rdata;
                            eu <= EU_DATA_START;
                        end
                        MEM_NEG_LOAD: begin
                            mem_op <= MEM_ALU_STORE;
                            mem_write <= 1;
                            mem_wdata <= alu_result;
                            pending_alu_flags <= alu_flags;
                            mem_alu_preserve_carry <= 0;
                            eu <= EU_DATA_START;
                        end
                        MEM_XCHG_LOAD: begin
                            exchange_read <= data_rdata;
                            mem_op <= MEM_XCHG_STORE;
                            mem_write <= 1;
                            eu <= EU_DATA_START;
                        end
                        MEM_XCHG_STORE: begin
                            write_reg(mem_dest, mem_word, exchange_read);
                            finish_memory();
                        end
                        MEM_MULDIV_LOAD: begin
                            md_value <= data_rdata;
                            // Warm reads overlap one clock of execution. A
                            // refill leaves the F6/F7 multiply one clock later.
                            if (md_refill)
                                clocks_left <= muldiv_tail(md_divide, md_signed) + {2'd0, !md_divide && !md_immediate};
                            else clocks_left <= muldiv_tail(md_divide, md_signed) - 3'd1;
                            eu <= EU_MULDIV_START;
                        end
                        MEM_SHIFT_LOAD: begin
                            sh_value <= data_rdata;
                            eu <= EU_SHIFT_START;
                        end
                        MEM_SHIFT_STORE: begin
                            commit_masked(pending_alu_flags, pending_shift_mask);
                            finish_memory();
                        end
                        MEM_PTR_OFFSET: begin
                            pointer_offset <= data_rdata;
                            continue_memory(MEM_PTR_SEG, 0, 1, pointer_base, pointer_next, 0);
                        end
                        MEM_PTR_SEG: if (protected_mode && pointer_action == PTR_LOAD)
                            read_descriptor(pointer_segment, data_rdata, 0, SEG_POINTER, saved_next_ip);
                        else if (protected_mode)
                            far_transfer(pointer_action == PTR_CALL, data_rdata, pointer_offset, saved_next_ip);
                        else case (pointer_action)
                            PTR_JUMP: redirect_to(pointer_offset, data_rdata, linear(data_rdata, 0), 1);
                            PTR_CALL: start_call(1, pointer_offset, data_rdata, linear(data_rdata, 0), saved_next_ip);
                            default: begin
                                load_segment(pointer_segment, data_rdata);
                                write_reg(mem_dest, 1, pointer_offset);
                                finish_memory();
                            end
                        endcase
                        MEM_LODS: begin
                            write_reg(AX, mem_word, data_rdata);
                            gpr[SI] <= gpr[SI] + movs_step;
                            if (string_repeat != 0) gpr[CX] <= cx - 1'd1;
                            if (!repeat_more) finish_memory();
                            else if (protected_mode && !take_intr) eu <= EU_STRING;
                            else if (!take_intr)
                                continue_memory(MEM_LODS, 0, mem_word, string_base, gpr[SI] + movs_step, 0);
                        end
                        MEM_STOS: begin
                            gpr[DI] <= gpr[DI] + movs_step;
                            if (string_repeat != 0) gpr[CX] <= cx - 1'd1;
                            if (!repeat_more) finish_memory();
                            else if (protected_mode && !take_intr) eu <= EU_STRING;
                            else if (!take_intr)
                                continue_memory(MEM_STOS, 1, mem_word, seg_base[ES], gpr[DI] + movs_step, gpr[AX]);
                        end
                        MEM_CMPS_SRC: begin
                            string_value <= data_rdata;
                            continue_memory(MEM_CMPS_DST, 0, mem_word, seg_base[ES], gpr[DI], 0);
                        end
                        MEM_CMPS_DST, MEM_SCAS: begin
                            commit_alu_flags(alu_flags);
                            if (mem_op == MEM_CMPS_DST) gpr[SI] <= gpr[SI] + movs_step;
                            gpr[DI] <= gpr[DI] + movs_step;
                            if (string_repeat != 0) gpr[CX] <= cx - 1'd1;
                            if (!repeat_more) finish_memory();
                            else if (protected_mode && !take_intr) eu <= EU_STRING;
                            else if (!take_intr) begin
                                if (mem_op == MEM_SCAS)
                                    continue_memory(MEM_SCAS, 0, mem_word, seg_base[ES], gpr[DI] + movs_step, 0);
                                else
                                    continue_memory(MEM_CMPS_SRC, 0, mem_word, string_base, gpr[SI] + movs_step, 0);
                            end
                        end
                        STACK_PUSH: begin
                            gpr[SP] <= push_offset;
                            finish_memory();
                        end
                        STACK_PUSH_LOAD:
                            continue_memory(STACK_PUSH, 1, 1, seg_base[SS], push_offset, data_rdata);
                        STACK_POP_LOAD:
                            continue_memory(STACK_POP_STORE, 1, 1, pop_base, pop_destination, data_rdata);
                        STACK_POP_STORE: begin
                            gpr[SP] <= pop_offset;
                            finish_memory();
                        end
                        STACK_PUSHA: stack_multi_index <= stack_multi_index + 3'd1;
                        STACK_LEAVE: begin
                            gpr[SP] <= gpr[BP] + 16'd2;
                            gpr[BP] <= data_rdata;
                            clocks_left <= 1;
                            finish_memory();
                        end
                        ENTER_READ: begin
                            // The operand latch retains this read's value
                            // and destination through HOLD and READY waits.
                            frame_source <= frame_source - 16'd2;
                            frame_target <= frame_target - 16'd2;
                            frame_left <= frame_left - 5'd1;
                            mem_op <= ENTER_COPY;
                        end
                        ENTER_SAVE, ENTER_COPY, ENTER_FRAME: begin
                            if (mem_op == ENTER_FRAME || frame_left == 0) begin
                                gpr[BP] <= push_offset;
                                gpr[SP] <= frame_sp;
                                clocks_left <= (frame_left == 0 ? 3'd5 : 3'd4) - {1'b0, frame_odd, 1'b0};
                                finish_memory();
                            end else if (frame_chain) begin
                                mem_op <= frame_store ? ENTER_FRAME : ENTER_READ;
                            end else begin
                                continue_memory(frame_store ? ENTER_FRAME : ENTER_READ, frame_store,
                                                1, seg_base[SS], frame_next, push_offset);
                            end
                        end
                        STACK_POPA: begin
                            if (popa_index != SP) write_reg(popa_index, 1, data_rdata);
                            if (stack_last) begin
                                gpr[SP] <= gpr[SP] + 16'd16;
                                clocks_left <= 1;
                                finish_memory();
                            end else stack_multi_index <= stack_multi_index + 3'd1;
                        end
                        STACK_POP_GPR, STACK_POP_SEG, STACK_POP_FLAGS: if (protected_mode && mem_op == STACK_POP_SEG)
                            read_descriptor(mem_dest[1:0], data_rdata, 0, SEG_POP, saved_next_ip);
                        else begin
                            gpr[SP] <= pop_offset;
                            case (mem_op)
                                STACK_POP_GPR: write_reg(mem_dest, 1, data_rdata);
                                STACK_POP_SEG: load_segment(mem_dest[1:0], data_rdata);
                                default: begin
                                    flags <= protected_mode ? (data_rdata & flags_mask) | (flags & ~flags_mask) |
                                                              16'h0002 : loaded_flags(data_rdata);
                                    clocks_left <= 2;
                                end
                            endcase
                            finish_memory();
                        end
                        NEAR_CALL_LOAD: if (protected_mode && data_rdata > seg_limit[CS]) fault(GP, 0);
                        else start_call(0, data_rdata, segment[CS], base, saved_next_ip);
                        NEAR_JUMP_LOAD: if (protected_mode && data_rdata > seg_limit[CS]) fault(GP, 0);
                        else redirect_to(data_rdata, segment[CS], base, 1);
                        STACK_CALL_CS: begin
                            gpr[SP] <= push_offset;
                            continue_memory(STACK_CALL_IP, 1, 1, seg_base[SS], push_offset - 16'd2, saved_next_ip);
                        end
                        STACK_CALL_IP: begin
                            gpr[SP] <= push_offset;
                            redirect_to(branch_ip, branch_cs, branch_base, 1);
                        end
                        STACK_RET: if (protected_mode && data_rdata > seg_limit[CS]) fault(GP, 0);
                        else begin
                            gpr[SP] <= pop_offset + return_adjust;
                            redirect_to(data_rdata, segment[CS], base, 1);
                        end
                        STACK_RETF_IP: begin
                            gpr[SP] <= pop_offset;
                            branch_ip <= data_rdata;
                            continue_memory(STACK_RETF_CS, 0, 1, seg_base[SS], pop_offset, 0);
                        end
                        STACK_RETF_CS: begin
                            gpr[SP] <= pop_offset + return_adjust;
                            redirect_to(branch_ip, data_rdata, linear(data_rdata, 0), 1);
                        end
                        INT_PUSH_FLAGS: begin
                            gpr[SP] <= push_offset;
                            if (!protected_mode) begin
                                flags[IF_BIT] <= 0;
                                flags[TF] <= 0;
                            end
                            if (divide_stack_chain) mem_op <= INT_PUSH_CS;
                            else continue_memory(INT_PUSH_CS, 1, 1, seg_base[SS], entry_next_push, segment[CS]);
                        end
                        INT_PUSH_CS: begin
                            gpr[SP] <= push_offset;
                            if (divide_stack_chain) mem_op <= INT_PUSH_IP;
                            else continue_memory(INT_PUSH_IP, 1, 1, seg_base[SS], entry_next_push,
                                                 protected_mode ? event_ip : saved_next_ip);
                        end
                        INT_PUSH_IP: begin
                            gpr[SP] <= push_offset;
                            if (protected_mode) begin
                                if (push_error) continue_memory(INT_PUSH_ERROR, 1, 1, seg_base[SS],
                                                                entry_next_push, event_error);
                                else eu <= EU_ENTER_HANDLER;
                            end else if (divide_vector_chain) mem_op <= INT_READ_IP;
                            else continue_memory(INT_READ_IP, 0, 1, active_idt_base, {6'd0, int_vector, 2'b00}, 0);
                        end
                        INT_PUSH_ERROR: begin
                            gpr[SP] <= push_offset;
                            eu <= EU_ENTER_HANDLER;
                        end
                        INT_READ_IP: begin
                            branch_ip <= data_rdata;
                            if (divide_vector_chain) mem_op <= INT_READ_CS;
                            else continue_memory(INT_READ_CS, 0, 1, active_idt_base, {6'd0, int_vector, 2'b10}, 0);
                        end
                        INT_READ_CS: begin
                            divide_entry <= 0;
                            redirect_to(branch_ip, data_rdata, linear(data_rdata, 0), divide_entry ? 3'd4 : 3'd1);
                        end
                        IRET_READ_IP: begin
                            if (!protected_mode) gpr[SP] <= pop_offset;
                            branch_ip <= data_rdata;
                            continue_memory(IRET_READ_CS, 0, 1, seg_base[SS], pop_offset, 0);
                        end
                        IRET_READ_CS: if (protected_mode && retf)
                            read_descriptor(CS, data_rdata, branch_ip, SEG_MOV, next_ip);
                        else begin
                            if (!protected_mode) gpr[SP] <= pop_offset;
                            branch_cs <= data_rdata;
                            branch_base <= linear(data_rdata, 0);
                            continue_memory(IRET_READ_FLAGS, 0, 1, seg_base[SS],
                                            protected_mode ? gpr[SP] + 16'd4 : pop_offset, 0);
                        end
                        IRET_READ_FLAGS: if (protected_mode) begin
                            return_flags <= data_rdata;
                            read_descriptor(CS, branch_cs, branch_ip, SEG_MOV, next_ip);
                        end else begin
                            gpr[SP] <= pop_offset;
                            flags <= loaded_flags(data_rdata);
                            redirect_to(branch_ip, branch_cs, branch_base, 1);
                        end
                        default: unsupported <= 1;
                    endcase
                end
                EU_MULDIV_START: if (md_prefix_wait) md_prefix_wait <= 0;
                else if (!md_busy) begin
                    // The Harris byte DIV starts its register exception frame at T24.
                    // Word division adds eight clocks and IDIV adds five. The
                    // memory operand path overlaps one clock of this interval.
                    // AAM with radix zero starts its frame one clock later than byte DIV.
                    divide_error_clocks <= md_adjust ? 5'd14 :
                                           (md_word ? 5'd21 : 5'd13) +
                                           (md_signed ? 5'd5 : 5'd0) - 5'(md_memory);
                    eu <= EU_MULDIV_WAIT;
                end
                EU_MULDIV_WAIT: if (md_done) begin
                    if (md_error) begin
                        commit_alu_flags(md_fault_flags);
                        eu <= EU_DIVIDE_FAULT;
                    end else if (md_adjust) begin
                        gpr[AX] <= {md_divide ? md_ax[7:0] : 8'd0, adjust_al};
                        commit_alu_flags({adjust_carry, adjust_al[7], adjust_al == 0,
                                          !md_divide && aad_aux, ~^adjust_al, adjust_carry});
                        finish_memory();
                    end else begin
                        if (md_immediate) gpr[md_dest] <= md_ax;
                        else begin
                            gpr[AX] <= md_ax;
                            if (md_word) gpr[DX] <= md_dx;
                        end
                        // The Harris captures expose the high product or remainder
                        // on the flag path, including the architecturally undefined
                        // flags. IMUL immediate also uses the untruncated product.
                        commit_alu_flags({md_carry, md_word ? md_upper[15] : md_upper[7],
                                          md_upper == 0, 1'b1, ~^md_upper[7:0], md_carry});
                        finish_memory();
                    end
                end
                EU_DIVIDE_FAULT: if (divide_error_clocks == 0) begin
                    if (protected_mode) fault(DE, 0);
                    else if (active_idt_limit < 3) unsupported <= 1;
                    else begin
                        divide_entry <= 1;
                        int_vector <= 0;
                        saved_next_ip <= ip;
                        clocks_left <= 0;
                        continue_memory(INT_PUSH_FLAGS, 1, 1, seg_base[SS], push_offset, flags);
                    end
                end
                EU_SHIFT_START: if (!sh_busy) eu <= EU_SHIFT_WAIT;
                EU_SHIFT_WAIT: if (sh_done) begin
                    if (sh_mem) begin
                        mem_op <= MEM_SHIFT_STORE;
                        mem_write <= 1;
                        mem_wdata <= sh_result;
                        pending_alu_flags <= sh_flags;
                        pending_shift_mask <= sh_mask;
                        eu <= EU_DATA_START;
                    end else begin
                        write_reg(mem_dest, sh_word, sh_result);
                        commit_masked(sh_flags, sh_mask);
                        finish_memory();
                    end
                end
                EU_INTA_REQ:
                    if (clocks_left > 1) clocks_left <= clocks_left - 1'd1;
                    else if (accept) begin
                        clocks_left <= 0;
                        eu <= EU_INTA_WAIT;
                    end
                EU_INTA_WAIT: begin
                    if (inta_second && phase == 2'd2) inta_second_tc <= 1;
                    if (complete) begin
                        if (!inta_second) begin
                            // Three Ti clocks before the vector request.
                            inta_second <= 1;
                            clocks_left <= 3;
                            eu <= EU_INTA_REQ;
                        end else begin
                            inta_second <= 0;
                            if (protected_mode) start_event(EXTERNAL, rdata[7:0], saved_next_ip, 0);
                            else if ({6'd0, rdata[7:0], 2'b11} > active_idt_limit) unsupported <= 1;
                            else begin
                                int_vector <= rdata[7:0];
                                continue_memory(INT_PUSH_FLAGS, 1, 1, seg_base[SS], push_offset, flags);
                            end
                        end
                    end
                end
                EU_SHUTDOWN: if (accept) begin
                    halted <= 1;
                    eu <= EU_STOPPED;
                end
                EU_HALT: if (accept) begin
                    halted <= 1;
                    ip <= saved_next_ip;
                    eu <= EU_IDLE;
                end
                default: if (clocks_left != 0) clocks_left <= clocks_left - 1'd1;
            endcase

            // Do not wait forever for an instruction straddling the CS
            // limit. A pending transfer can still discard a speculative
            // partial instruction, so wait until the EU and FIFO are idle.
            if (eu == EU_IDLE && clocks_left == 0 && !take_intr && !take_step && !halted &&
                past_limit && phase == 0 && decoded_count == 0 &&
                (candidate_count != 0 || protected_mode) && !decoded_bytes_ready && !unsupported) begin
                if (protected_mode) fault(GP, 0);
                else unsupported <= 1;
            end

            if (take_step) begin
                halted <= 0;
                start_event(EXTERNAL, 1, dispatch_ip, 0);
            end else if (protected_mode && dispatch_ready && !pm_supported) begin
                if (op[7:3] == 5'b11011 && (msw[3] || msw[2])) fault(NM, 0);
                // Only 0F 00..03, LOADALL and CLTS have 286 encodings.
                // Keep unimplemented legal instructions visible to the bench.
                else if (op == 8'h0f && !decoded[0].system_group && !decoded[0].selector_group &&
                         !pm_query && !(insn[15:8] inside {5,6})) fault(UD, 0);
                else unsupported <= 1;
            end else if (take_intr) begin
                halted <= 0;
                saved_next_ip <= dispatch_ip;
                inta_second <= 0;
                inta_second_tc <= 0;
                clocks_left <= 1;
                eu <= EU_INTA_REQ;
            end else if (dispatch) begin
                step_pending <= protected_mode && flags[TF] && op != 8'h17 && !(op == 8'h8e && reg_field == 2);
                intr_shadow <= 0;
                mem_direct_unary <= 0;
                first_after_refill <= 0;
                md_refill <= first_after_refill;
                if (protected_mode && privileged) fault(GP, 0);
                else if (protected_mode && target_fault) fault(GP, 0);
                else if (protected_mode && pm_frame_fault) fault(STACK_FAULT, 0);
                else if (protected_mode && op == 8'hd7 &&
                         (!descriptor_loaded[source_index] || {1'b0, xlat_offset} < seg_floor[source_index] || xlat_offset > seg_limit[source_index]))
                    fault(source_index == SS ? STACK_FAULT : GP, 0);
                else if (protected_mode && (stack_operand_fault || operand_fault))
                    fault(stack_operand_fault || checked_segment == SS ? STACK_FAULT : GP, 0);
                else if (protected_mode && (op == 8'h8c || op == 8'h8e) &&
                         (reg_field[2] || (op[1] && reg_field[1:0] == CS))) fault(UD, 0);
                else if (blocked_cs_write) unsupported <= 1;
                else if (decoded[0].repeat_kind != 0 && op[7:2] != 6'h1b &&
                         !(op inside {8'ha4,8'ha5,8'ha6,8'ha7,8'haa,8'hab,8'hac,8'had,8'hae,8'haf}))
                    unsupported <= 1;
                else casez (op)
                    8'h0f: if (loadall_start) eu <= EU_LOADALL;
                    else if (protected_mode && pm_query) begin
                        query_kind <= decoded[0].query_group[1] ?
                                      (decoded[0].query_group[0] ? LOAD_LIMIT : LOAD_RIGHTS) :
                                      (reg_field[0] ? VERIFY_WRITE : VERIFY_READ);
                        query_dest <= reg_field;
                        if (mode == 3) probe_selector(gpr[rm], next_ip);
                        else access_memory(QUERY_SELECTOR, 0, 1, ea_seg, ea_offset, 0, 0);
                    end else if (protected_mode && clts) begin
                        if (cpl != 0) fault(GP, 0);
                        else begin
                            control_bits[3] <= 0;
                            ip <= next_ip;
                        end
                    end else if (protected_mode && pm_selector) begin
                        if (reg_field[1]) begin // LLDT / LTR
                            if (mode == 3) load_system(reg_field[0], gpr[rm], next_ip);
                            else access_memory(MEM_SELECTOR, 0, 1, ea_seg, ea_offset, 0, reg_field);
                        end else if (mode == 3) begin // SLDT / STR
                            write_reg(rm, 1, system_selector);
                            ip <= next_ip;
                        end else access_memory(MEM_STORE, 1, 1, ea_seg, ea_offset, system_selector, 0);
                    end else if (!decoded[0].system_group) unsupported <= 1;
                    else if (PROTECTED_ENTRY && reg_field inside {2,3} && mode != 3 && ea_offset <= 16'hfffa)
                        access_memory(MEM_DT_LIMIT, 0, 1, ea_seg, ea_offset, 0, reg_field);
                    else if (PROTECTED_ENTRY && reg_field == 6) begin // LMSW cannot clear PE
                        if (mode == 3) begin
                            control_bits <= gpr[rm][3:0] | {3'd0, protected_mode};
                            ip <= next_ip;
                        end else access_memory(MEM_LMSW, 0, 1, ea_seg, ea_offset, 0, 0);
                    end
                    else if (reg_field == 4) begin // SMSW
                        if (mode == 3) begin
                            write_reg(rm, 1, machine_status);
                            ip <= next_ip;
                            clocks_left <= register_delay(2, 3);
                        end else access_memory(MEM_MOV_STORE, 1, 1, ea_seg, ea_offset, machine_status, 0);
                    end else if (reg_field < 2 && mode != 3 && ea_offset <= 16'hfffa) begin // SGDT/SIDT
                        access_memory(MEM_DT_LIMIT, 1, 1, ea_seg, ea_offset,
                                      reg_field[0] ? active_idt_limit : active_gdt_limit, reg_field);
                    end else unsupported <= 1;
                    8'h63: if (!protected_mode) unsupported <= 1;
                    else if (mode == 3) begin
                        flags[ZF] <= gpr[rm][1:0] < gpr[reg_field][1:0];
                        if (gpr[rm][1:0] < gpr[reg_field][1:0]) gpr[rm][1:0] <= gpr[reg_field][1:0];
                        ip <= next_ip;
                    end else access_memory(ARPL_READ, 0, 1, ea_seg, ea_offset, gpr[reg_field], 0);
                    8'h90: begin ip <= next_ip; clocks_left <= register_delay(3, 1); end
                    8'hb?: begin
                        write_reg(op[2:0], op[3], insn[23:8]);
                        ip <= next_ip;
                        clocks_left <= register_delay(2, op[3] ? 3 : 2);
                    end
                    8'he4, 8'he5, 8'he6, 8'he7, 8'hec, 8'hed, 8'hee, 8'hef: begin
                        io_port <= op[3] ? gpr[DX] : {8'd0, insn[15:8]};
                        io_read <= !op[1];
                        io_word <= word_op;
                        io_second <= 0;
                        io_next_ip <= next_ip;
                        // After refill the single-byte DX forms reach Ts
                        // at T8, immediate ports at T9. Queued costs agree.
                        clocks_left <= first_after_refill && op[3] ? 1 : 2;
                        eu <= EU_DELAY;
                    end
                    8'he0, 8'he1, 8'he2, 8'he3: begin
                        if (op[1:0] != 2'd3) gpr[CX] <= cx - 1'd1;
                        // Intel 210498-005 B-54 and B-70 give LOOPcc,
                        // LOOP and JCXZ the same 8/4 clocks. As for Jcc,
                        // a cold branch takes two more clocks to issue.
                        if (loop_taken)
                            redirect_to(next_ip + {{8{insn[15]}}, insn[15:8]}, segment[CS], base,
                                        first_after_refill ? 4 : 2);
                        else begin
                            ip <= next_ip;
                            transfer_queued <= 0;
                            clocks_left <= first_after_refill ? 5 : 3;
                        end
                    end
                    8'heb, 8'he9, 8'hea: if (protected_mode && op == 8'hea)
                        far_transfer(0, insn[39:24], insn[23:8], next_ip);
                    else begin
                        if (op == 8'hea) cs_read_only <= 0;
                        branch_ip <= op == 8'hea ? insn[23:8] :
                                     next_ip + (op == 8'he9 ? insn[23:8] : {{8{insn[15]}}, insn[15:8]});
                        branch_base <= op == 8'hea ? linear(insn[39:24], 16'd0) : base;
                        branch_cs <= op == 8'hea ? insn[39:24] : segment[CS];
                        clocks_left <= op == 8'heb ? short_redirect : 3'd4;
                        eu <= EU_REDIRECT;
                    end
                    8'hfa, 8'hfb, 8'hfc, 8'hfd: begin
                        if (op[2]) flags[DF] <= op[0];
                        else begin
                            flags[IF_BIT] <= op[0];
                            if (op[0] && !flags[IF_BIT]) intr_shadow <= 1;
                        end
                        ip <= next_ip;
                    end
                    8'hf5, 8'hf8, 8'hf9: begin
                        flags[CF] <= op[3] ? op[0] : !flags[CF];
                        ip <= next_ip;
                    end
                    8'b00???00?, 8'b00???01?, 8'b00???10?, 8'h80, 8'h81, 8'h83, 8'h84, 8'h85, 8'ha8, 8'ha9: begin
                        if (alu_mem_access) begin
                            mem_alu_operation <= alu_op;
                            mem_alu_preserve_carry <= 0;
                            mem_alu_test <= alu_test;
                            mem_alu_dest_memory <= alu_dest_rm;
                            mem_alu_other <= alu_dest_rm ? direct_alu_rhs : direct_alu_lhs;
                            access_memory(MEM_ALU_LOAD, 0, word_op, ea_seg, ea_offset, 0, alu_dest);
                            if (op == 8'h83 && reg_field == 7 && direct && ea_offset != 16'hffff) begin
                                mem_op <= MEM_CMP_IMMEDIATE;
                                clocks_left <= 3;
                                eu <= EU_OPERAND_ADDRESS;
                            end
                        end else begin
                            if (alu_op != 7 && !alu_test) write_reg(alu_dest, word_op, alu_result);
                            commit_alu_flags(alu_flags);
                            ip <= next_ip;
                            if (alu_accumulate && !word_op && !alu_test)
                                clocks_left <= register_delay(3, 2);
                        end
                    end
                    8'hf6, 8'hf7: if (test_immediate) begin
                        if (mode == 3) begin
                            commit_alu_flags(alu_flags);
                            ip <= next_ip;
                        end else begin
                            mem_alu_operation <= alu_op;
                            mem_alu_test <= 1;
                            mem_alu_dest_memory <= 1;
                            mem_alu_other <= alu_immediate;
                            access_memory(MEM_ALU_LOAD, 0, word_op, ea_seg, ea_offset, 0, 0);
                        end
                    end else if (reg_field == 2) begin
                        if (mode == 3) begin
                            write_reg(rm, word_op, ~reg_value(rm, word_op));
                            ip <= next_ip;
                        end else access_memory(MEM_NOT_LOAD, 0, word_op, ea_seg, ea_offset, 0, 0);
                    end else if (reg_field == 3) begin
                        if (mode == 3) begin
                            write_reg(rm, word_op, alu_result);
                            commit_alu_flags(alu_flags);
                            ip <= next_ip;
                        end else access_memory(MEM_NEG_LOAD, 0, word_op, ea_seg, ea_offset, 0, 0);
                    end else if (reg_field[2]) begin
                        md_divide <= reg_field[1];
                        md_word <= word_op;
                        md_signed <= reg_field[0];
                        md_memory <= mode != 3;
                        // The EA path already accounts for the segment prefix
                        // on memory forms. A register operand still costs a clock.
                        md_prefix_wait <= mode == 3 && decoded[0].segment_override;
                        md_immediate <= 0;
                        md_adjust <= 0;
                        if (mode == 3) begin
                            md_value <= reg_value(rm, word_op);
                            saved_next_ip <= next_ip;
                            clocks_left <= muldiv_tail(reg_field[1], reg_field[0]) + {2'd0, first_after_refill};
                            eu <= EU_MULDIV_START;
                        end else begin
                            access_memory(MEM_MULDIV_LOAD, 0, word_op, ea_seg, ea_offset, 0, 0);
                            delay_operand(word_op);
                        end
                    end else unsupported <= 1;
                    8'h69, 8'h6b: begin
                        md_divide <= 0;
                        md_word <= 1;
                        md_signed <= 1;
                        md_immediate <= 1;
                        md_adjust <= 0;
                        md_dest <= reg_field;
                        md_factor <= op[1] ? {{8{mov_imm[7]}}, mov_imm[7:0]} : mov_imm;
                        if (mode == 3) begin
                            md_value <= gpr[rm];
                            saved_next_ip <= next_ip;
                            operand_fetch_hold <= first_after_refill && op[1];
                            clocks_left <= first_after_refill ? 5 : 2;
                            eu <= EU_MULDIV_START;
                        end else begin
                            access_memory(MEM_MULDIV_LOAD, 0, 1, ea_seg, ea_offset, 0, 0);
                            if (ea_offset != 16'hffff) begin
                                operand_fetch_hold <= first_after_refill && op[1] && !decoded[0].segment_override;
                                clocks_left <= operand_address_clocks + (first_after_refill ?
                                    (decoded[0].length > 4 ? 3'd1 : 3'd2) : 3'd0);
                                if (first_after_refill || operand_address_clocks != 0) eu <= EU_OPERAND_ADDRESS;
                            end
                        end
                    end
                    8'h27, 8'h2f, 8'h37, 8'h3f: begin
                        gpr[AX] <= op[4] ? adjusted & 16'hff0f : {gpr[AX][15:8], adjusted[7:0]};
                        commit_alu_flags({digit_overflow, adjusted[7], adjusted[7:0] == 0,
                                          digit_low, ~^adjusted[7:0], digit_carry});
                        clocks_left <= register_delay(3, 1);
                        ip <= next_ip;
                    end
                    8'h98, 8'h99: begin
                        if (op[0]) gpr[DX] <= {16{gpr[AX][15]}};
                        else gpr[AX][15:8] <= {8{gpr[AX][7]}};
                        ip <= next_ip;
                    end
                    8'h9e, 8'h9f: begin
                        if (op[0]) gpr[AX][15:8] <= (flags[7:0] & 8'hd5) | 8'h02;
                        else {flags[SF], flags[ZF], flags[AF], flags[PF], flags[CF]} <=
                             {gpr[AX][15],gpr[AX][14],gpr[AX][12],gpr[AX][10],gpr[AX][8]};
                        ip <= next_ip;
                    end
                    8'h88, 8'h89, 8'h8a, 8'h8b: begin
                        if (mode == 3) begin
                            write_reg(op[1] ? reg_field : rm, word_op, reg_value(op[1] ? rm : reg_field, word_op));
                            ip <= next_ip;
                            clocks_left <= register_delay(2, 2) + mov_prefix_clocks;
                        end else begin
                            if (op[1]) access_memory(MEM_MOV_LOAD, 0, word_op, ea_seg, ea_offset, 0, reg_field);
                            else access_memory(MEM_MOV_STORE, 1, word_op, ea_seg, ea_offset,
                                               reg_value(reg_field, word_op), 0);
                            delay_operand(word_op);
                        end
                    end
                    8'h8c, 8'h8e: if (!reg_field[2] && !(op[1] && reg_field[1:0] == CS)) begin
                        if (protected_mode && op[1] && mode == 3) read_descriptor(reg_field[1:0], gpr[rm], 0, SEG_MOV, next_ip);
                        else if (mode == 3) begin
                            if (op[1] && reg_field[1:0] == SS) intr_shadow <= 1;
                            if (op[1]) load_segment(reg_field[1:0], gpr[rm]);
                            else write_reg(rm, 1, segment[reg_field[1:0]]);
                            ip <= next_ip;
                        end else if (op[1]) begin
                            if (reg_field[1:0] == SS) intr_shadow <= 1;
                            access_memory(MEM_SEG, 0, 1, ea_seg, ea_offset, 0, reg_field);
                        end
                        else access_memory(MEM_STORE, 1, 1, ea_seg, ea_offset, segment[reg_field[1:0]], 0);
                    end else unsupported <= 1;
                    8'h8d: if (mode != 3) begin
                        write_reg(reg_field, 1, ea_offset);
                        ip <= next_ip;
                    end else unsupported <= 1;
                    8'h8f: if (reg_field == 0) begin
                        if (mode == 3)
                            access_memory(STACK_POP_GPR, 0, 1, seg_base[SS], gpr[SP], 0, rm);
                        else if (ea_offset == 16'hffff) unsupported <= 1;
                        else begin
                            pop_base <= ea_seg;
                            pop_destination <= ea_offset;
                            access_memory(STACK_POP_LOAD, 0, 1, seg_base[SS], gpr[SP], 0, 0);
                        end
                    end else unsupported <= 1;
                    8'hc6, 8'hc7: if (reg_field == 0) begin
                        if (mode == 3) begin
                            write_reg(rm, word_op, mov_imm);
                            ip <= next_ip;
                        end else access_memory(MEM_STORE, 1, word_op, ea_seg, ea_offset, mov_imm, 0);
                    end else unsupported <= 1;
                    8'ha0, 8'ha1, 8'ha2, 8'ha3: begin
                        if (op[1]) access_memory(MEM_STORE, 1, word_op, source_segment, insn[23:8], gpr[AX], 0);
                        else access_memory(MEM_GPR, 0, word_op, source_segment, insn[23:8], 0, AX);
                    end
                    8'h6c, 8'h6d, 8'h6e, 8'h6f: begin
                        // Queued INS/OUTS take 5 clocks or 5+4*CX with
                        // REP. Harris cold traces add two Ti before the
                        // INS write and start the first REP operand at T13.
                        if (decoded[0].repeat_kind != 0 && cx == 0) begin
                            ip <= next_ip;
                            clocks_left <= first_after_refill ? 7 : 4;
                        end else if (protected_mode) begin
                            // Validate memory before either side of every port
                            // transfer. An INS read can consume device state.
                            string_repeat <= decoded[0].repeat_kind;
                            string_base <= source_segment;
                            string_segment <= source_index;
                            string_op <= {2'b00, op[1]};
                            mem_word <= word_op;
                            ins_gap <= 0;
                            saved_next_ip <= next_ip;
                            eu <= EU_STRING;
                        end else if (string_fault) unsupported <= 1;
                        else begin
                            string_repeat <= decoded[0].repeat_kind;
                            ins_gap <= first_after_refill && decoded[0].repeat_kind == 0;
                            string_base <= source_segment;
                            if (string_input) access_memory(INS_READ, 0, word_op, port_dx, 0, 0, 0);
                            else access_memory(OUTS_LOAD, 0, word_op, source_segment, gpr[SI], 0, 0);
                            if (string_start) eu <= EU_DATA_WAIT;
                            else if (decoded[0].repeat_kind != 0) begin
                                eu <= EU_OPERAND_ADDRESS;
                                clocks_left <= first_after_refill ? 4 : 2;
                            end
                        end
                    end
                    8'ha4, 8'ha5, 8'ha6, 8'ha7, 8'haa, 8'hab, 8'hac, 8'had, 8'hae, 8'haf: begin
                        if (decoded[0].repeat_kind != 0 && cx == 0) ip <= next_ip;
                        else begin
                            string_repeat <= decoded[0].repeat_kind;
                            string_base <= source_segment;
                            if (protected_mode) begin
                                mem_word <= word_op;
                                string_op <= op[3:1];
                                string_segment <= source_index;
                                saved_next_ip <= next_ip;
                                eu <= EU_STRING;
                            end else case (op[3:1])
                                2: access_memory(MEM_MOVS_LOAD, 0, word_op, source_segment, gpr[SI], 0, 0);
                                3: access_memory(MEM_CMPS_SRC, 0, word_op, source_segment, gpr[SI], 0, 0);
                                5: access_memory(MEM_STOS, 1, word_op, seg_base[ES], gpr[DI], gpr[AX], 0);
                                7: access_memory(MEM_SCAS, 0, word_op, seg_base[ES], gpr[DI], 0, 0);
                                default: access_memory(MEM_LODS, 0, word_op, source_segment, gpr[SI], 0, 0);
                            endcase
                        end
                    end
                    8'h50, 8'h51, 8'h52, 8'h53, 8'h54, 8'h55, 8'h56, 8'h57:
                        access_memory(STACK_PUSH, 1, 1, seg_base[SS], push_offset, gpr[op[2:0]], 0);
                    8'h58, 8'h59, 8'h5a, 8'h5b, 8'h5c, 8'h5d, 8'h5e, 8'h5f:
                        access_memory(STACK_POP_GPR, 0, 1, seg_base[SS], gpr[SP], 0, op[2:0]);
                    8'h60, 8'h61: begin
                        if (stack_fault) unsupported <= 1;
                        else begin
                            stack_multi_index <= 0;
                            access_memory(op[0] ? STACK_POPA : STACK_PUSHA, !op[0], 1,
                                          seg_base[SS], stack_first, gpr[DI], 0);
                            if (stack_start) eu <= EU_DATA_WAIT;
                        end
                    end
                    8'hc8: begin
                        if (frame_fault) unsupported <= 1;
                        else begin
                            frame_source <= gpr[BP] - 16'd2;
                            frame_target <= gpr[SP] - 16'd4;
                            frame_left <= insn[28:24];
                            frame_sp <= push_offset - frame_depth - insn[23:8];
                            access_memory(ENTER_SAVE, 1, 1, seg_base[SS], push_offset, gpr[BP], 0);
                            // Cold C8h starts the save at T12. With a queued
                            // instruction Intel specifies 11, 15 or 12+4n
                            // clocks. Level one has no caller pointer read.
                            eu <= EU_OPERAND_ADDRESS;
                            clocks_left <= first_after_refill ? 3'd3 : (insn[28:24] == 1 ? 3'd2 : 3'd1);
                        end
                    end
                    8'hc9: begin
                        access_memory(STACK_LEAVE, 0, 1, seg_base[SS], gpr[BP], 0, 0);
                        if (stack_start) eu <= EU_DATA_WAIT;
                    end
                    8'h68, 8'h6a: access_memory(STACK_PUSH, 1, 1, seg_base[SS], push_offset,
                                              op[1] ? {{8{insn[15]}}, insn[15:8]} : insn[23:8], 0);
                    8'h06, 8'h0e, 8'h16, 8'h1e:
                        access_memory(STACK_PUSH, 1, 1, seg_base[SS], push_offset, segment[op[4:3]], 0);
                    8'h07, 8'h17, 8'h1f: begin
                        if (op == 8'h17) intr_shadow <= 1;
                        access_memory(STACK_POP_SEG, 0, 1, seg_base[SS], gpr[SP], 0, {1'b0, op[4:3]});
                    end
                    8'h9b: begin
                        // Harris WAIT/HLT announces HALT at T15 after a
                        // refill. Intel's queued WAIT takes three clocks.
                        if (protected_mode && msw[3] && msw[1]) fault(NM, 0);
                        else if (msw[3] && msw[1]) unsupported <= 1;
                        else begin
                            ip <= next_ip;
                            clocks_left <= first_after_refill ? 6 : 2;
                        end
                    end
                    8'h9c, 8'h9d: begin
                        access_memory(op[0] ? STACK_POP_FLAGS : STACK_PUSH_FLAGS, !op[0], 1,
                                      seg_base[SS], stack_first, flags, 0);
                        if (stack_start) eu <= EU_DATA_WAIT;
                    end
                    8'h9a: if (protected_mode) far_transfer(1, insn[39:24], insn[23:8], next_ip);
                    else start_call(1, insn[23:8], insn[39:24], linear(insn[39:24], 0), next_ip);
                    8'he8: start_call(0, next_ip + insn[23:8], segment[CS], base, next_ip);
                    8'hc2, 8'hc3, 8'hca, 8'hcb: if (protected_mode && op[3]) begin
                        if (!descriptor_loaded[SS] || {1'b0, gpr[SP]} < seg_floor[SS] || {1'b0, gpr[SP]} + 17'd3 > {1'b0, seg_limit[SS]})
                            fault(STACK_FAULT, 0);
                        else begin
                            retf <= 1;
                            event_kind <= RETURNING;
                            return_adjust <= op[0] ? 16'd0 : insn[23:8];
                            access_memory(IRET_READ_IP, 0, 1, seg_base[SS], gpr[SP], 0, 0);
                        end
                    end else begin
                        return_adjust <= op[0] ? 16'd0 : insn[23:8];
                        access_memory(op[3] ? STACK_RETF_IP : STACK_RET, 0, 1, seg_base[SS], gpr[SP], 0, 0);
                    end
                    8'b0100????: begin
                        write_reg(alu_dest, 1, alu_result);
                        commit_masked(alu_flags, 6'b111110);
                        ip <= next_ip;
                        clocks_left <= register_delay(2, 1);
                    end
                    8'h91, 8'h92, 8'h93, 8'h94, 8'h95, 8'h96, 8'h97: begin
                        gpr[AX] <= gpr[op[2:0]];
                        gpr[op[2:0]] <= gpr[AX];
                        ip <= next_ip;
                    end
                    8'h86, 8'h87: if (mode == 3) begin
                        write_reg(reg_field, word_op, reg_value(rm, word_op));
                        write_reg(rm, word_op, reg_value(reg_field, word_op));
                        ip <= next_ip;
                    end else access_memory(MEM_XCHG_LOAD, 0, word_op, ea_seg, ea_offset,
                                           reg_value(reg_field, word_op), reg_field);
                    8'b0111????: begin
                        if (condition ^ op[0])
                            redirect_to(next_ip + {{8{insn[15]}}, insn[15:8]}, segment[CS], base, short_redirect);
                        else begin
                            // Three execution clocks for a fall-through.
                            // Cold JE captures show two extra clocks before
                            // the following instruction can issue.
                            ip <= next_ip;
                            transfer_queued <= 0;
                            clocks_left <= first_after_refill ? 4 : 2;
                        end
                    end
                    8'hfe, 8'hff: if (grouped_incdec) begin
                        if (mode == 3) begin
                            write_reg(rm, word_op, alu_result);
                            commit_masked(alu_flags, 6'b111110);
                            ip <= next_ip;
                            clocks_left <= register_delay(2, 2);
                        end else begin
                            mem_alu_operation <= alu_op;
                            mem_alu_preserve_carry <= 1;
                            mem_alu_test <= 0;
                            mem_alu_dest_memory <= 1;
                            mem_alu_other <= 16'd1;
                            access_memory(MEM_ALU_LOAD, 0, word_op, ea_seg, ea_offset, 0, 0);
                            if (word_op && direct && ea_offset != 16'hffff) begin
                                mem_direct_unary <= 1;
                                clocks_left <= 2;
                                eu <= EU_OPERAND_ADDRESS;
                            end
                        end
                    end else if (word_op && reg_field == 6) begin
                        if (mode == 3)
                            access_memory(STACK_PUSH, 1, 1, seg_base[SS], push_offset, gpr[rm], 0);
                        else access_memory(STACK_PUSH_LOAD, 0, 1, ea_seg, ea_offset, 0, 0);
                    end else if (word_op && (reg_field == 2 || reg_field == 4)) begin
                        if (mode == 3) begin
                            if (reg_field == 2) start_call(0, gpr[rm], segment[CS], base, next_ip);
                            else redirect_to(gpr[rm], segment[CS], base, 1);
                        end else access_memory(reg_field == 2 ? NEAR_CALL_LOAD : NEAR_JUMP_LOAD,
                                               0, 1, ea_seg, ea_offset, 0, 0);
                    end else if (word_op && mode != 3 && ea_offset <= 16'hfffc && (reg_field == 3 || reg_field == 5)) begin
                        pointer_action <= reg_field == 3 ? PTR_CALL : PTR_JUMP;
                        pointer_base <= ea_seg;
                        pointer_next <= ea_offset + 16'd2;
                        access_memory(MEM_PTR_OFFSET, 0, 1, ea_seg, ea_offset, 0, reg_field);
                    end else unsupported <= 1;
                    8'hc4, 8'hc5: if (mode != 3 && ea_offset <= 16'hfffc) begin
                        pointer_action <= PTR_LOAD;
                        pointer_dest <= reg_field;
                        pointer_base <= ea_seg;
                        pointer_next <= ea_offset + 16'd2;
                        pointer_segment <= op[0] ? DS : ES;
                        access_memory(MEM_PTR_OFFSET, 0, 1, ea_seg, ea_offset, 0, reg_field);
                    end else unsupported <= 1;
                    8'hc0, 8'hc1, 8'hd0, 8'hd1, 8'hd2, 8'hd3: begin
                        if (reg_field == 6) unsupported <= 1;
                        else if (effective_shift_count == 0) ip <= next_ip;
                        else begin
                            sh_operation <= reg_field;
                            sh_count <= effective_shift_count;
                            sh_word <= word_op;
                            sh_mem <= mode != 3;
                            if (mode == 3) begin
                                sh_value <= reg_value(rm, word_op);
                                mem_dest <= rm;
                                saved_next_ip <= next_ip;
                                eu <= EU_SHIFT_START;
                            end else access_memory(MEM_SHIFT_LOAD, 0, word_op, ea_seg, ea_offset, 0, 0);
                        end
                    end
                    8'hcc, 8'hcd: if (protected_mode)
                        start_event(SOFTWARE, op[0] ? insn[15:8] : 8'd3, next_ip, 0);
                    else if ({6'd0, op[0] ? insn[15:8] : 8'd3, 2'b11} > active_idt_limit)
                        unsupported <= 1;
                    else begin
                        int_vector <= op[0] ? insn[15:8] : 8'd3;
                        access_memory(INT_PUSH_FLAGS, 1, 1, seg_base[SS], push_offset, flags, 0);
                    end
                    8'hce: if (!protected_mode) unsupported <= 1;
                    else if (flags[OF]) start_event(SOFTWARE, 4, next_ip, 0);
                    else ip <= next_ip;
                    8'hcf: if (protected_mode && flags[14]) begin
                        if (tr[15:2] == 0 || tss_limit < 43) fault(INVALID_TSS, {tr[15:2], 2'b00});
                        else begin
                            event_kind <= RETURNING;
                            event_ip <= next_ip;
                            continue_memory(TASK_BACKLINK, 0, 1, tss_base, 0, 0);
                        end
                    end
                    else if (protected_mode && !iret_fits) fault(STACK_FAULT, 0);
                    else begin
                        if (protected_mode) begin retf <= 0; event_kind <= RETURNING; end
                        access_memory(IRET_READ_IP, 0, 1, seg_base[SS], gpr[SP], 0, 0);
                    end
                    8'hd4, 8'hd5: begin
                        // AAM and AAD take a radix byte, including non-decimal
                        // bases. AAM 0 uses the normal divide-error path.
                        md_divide <= !op[0];
                        md_word <= 0;
                        md_signed <= 0;
                        md_immediate <= 0;
                        md_adjust <= 1;
                        md_factor <= {8'd0, op[0] ? gpr[AX][15:8] : al};
                        md_value <= {8'd0, insn[15:8]};
                        saved_next_ip <= next_ip;
                        clocks_left <= register_delay(op[0] ? 3'd4 : 3'd6, 2);
                        eu <= EU_MULDIV_START;
                    end
                    8'hd7: begin
                        access_memory(MEM_MOV_LOAD, 0, 0, source_segment, xlat_offset, 0, AX);
                        if (xlat_start) eu <= EU_DATA_WAIT;
                    end
                    8'b11011???: if (msw[3] || msw[2] || (mode != 3 && ea_offset == 16'hffff))
                        unsupported <= 1;
                    else begin
                        // D8h captures issue at T14 for a register and
                        // T22 for memory. Displacements need a refill
                        // word and base+index+displacement one more clock.
                        io_port <= 16'hf8;
                        io_read <= 0;
                        io_word <= 1;
                        io_value <= insn[15:0];
                        io_next_ip <= next_ip;
                        esc_offset <= ea_offset;
                        esc_segment <= segment[ea_index];
                        esc_memory <= mode != 3;
                        esc_step <= 0;
                        esc_gap <= 0;
                        esc_delay <= (mode == 3 ? 5'd6 : 5'd14) + 5'(operand_address_clocks);
                        operand_fetch_hold <= first_after_refill && mode == 1 && !decoded[0].segment_override;
                        eu <= EU_ESC;
                    end
                    8'hf4: begin
                        saved_next_ip <= next_ip;
                        eu <= EU_HALT;
                    end
                    default: unsupported <= 1;
                endcase
            end
        end
    end
endmodule

// SPDX-License-Identifier: MIT
// Flat 32-bit execution engine. Supply a coherent, contiguous instruction
// window starting at pc. mem_* is a single ordered byte-addressed data port;
// writes take effect only at a successful handshake. This unit has no MMU.
package pcp5_fp_geometry_pkg;
    typedef struct packed {
        logic present, x87_opcode, cw_prefix, complete, is_wait;
        logic has_operand, has_sib, no_base;
        logic [3:0] length;
        logic [4:0] required;
        logic [2:0] displacement_bytes;
        pcp5_fp_format_pkg::format_t memory_format;
        logic qword_integer_store;
        // The bytes past a 66h control-word prefix, and the base register.
        logic [7:0] opcode, modrm, sib;
        logic [2:0] base;
    } geometry_t;
endpackage

module pcp5_exec #(
    parameter bit REGISTERED_U_LENGTH = 0, LATE_FP_ADMISSION = 0,
    parameter bit REGISTERED_FP_GEOMETRY = 0,
    // The scalar owner redirects and writes registers only while
    // scalar_active is high.
    parameter bit SCALAR_HOLDS_ISSUE = 0
) (
    input logic clk, reset, pair_enable,
    input logic [3:1] fp_cr0,
    input logic bounded_x87,
    // DS:ESI and ES:EDI are plain offsets on the data port, and no interrupt
    // shadow waits on the retirement of the head.
    input logic string_admit,
    input logic [15:0] fp_cs, fp_ds, fp_ss,
    input logic redirect_valid,
    input logic [31:0] redirect_pc,
    input logic scalar_active, scalar_gpr_we, scalar_flags_we,
    input wire scalar_x87_active,
    input pcp5_fp_format_pkg::scalar_x87_t scalar_x87,
    output wire [6:0] scalar_x87_span,
    output wire scalar_x87_tword,
    input logic [2:0] scalar_read_a, scalar_read_b,
    output logic [31:0] scalar_a, scalar_b,
    input logic [2:0] scalar_gpr_addr,
    input logic [31:0] scalar_gpr_data, scalar_flags_data,
    input logic [127:0] insn_bytes,
    input logic [4:0] insn_count,
    input logic [4:0] fp_decode_count,
    input logic packet_admit,
    input pcp5_fp_geometry_pkg::geometry_t registered_fp_geometry,
    input logic [3:0] registered_u_length,
    // packet_start claims the fetched head for an x87 operand. An integer
    // packet owns a registered copy, so its transfer claims nothing.
    // packet_pair: the next head follows the finishing integer packet as
    // a pair. It may be a pair the pipes split, whose V is then at pc.
    // packet_fp: the head is an x87 instruction of packet_fp_length bytes.
    output logic packet_start, packet_finish, packet_pair, packet_fp, integer_busy, fp_owner,
    // string_busy: a REP MOVSD admission owns the data port and the three
    // string registers. string_partial: the head at pc is a REP MOVSD that
    // has moved elements and released the port without retiring.
    output logic string_busy, string_partial,
    output logic [3:0] packet_fp_length,
    output logic [4:0] fetch_required,
    output logic fetch_target_valid,
    output logic [7:0] fetch_target,
    output logic [31:0] pc, commit_pc,
    output logic mem_valid, mem_write,
    // The store requested on this clock is complete and takes no reply.
    // The integer pipes commit one only as mem_store_busy and
    // mem_store_room allow.
    output logic mem_commit,
    input logic mem_store_busy, mem_store_room,
    // A read-modify-write's read: write access is checked, and a fault is a write's.
    output logic mem_write_intent,
    output logic [31:0] mem_addr, mem_wdata,
    output logic [3:0] mem_be,
    output logic [6:0] mem_span,
    // The integer transfer that the mem_* handshake requests from the next clock.
    output logic mem_announce, mem_announce_write, mem_announce_write_intent,
    // The announced transfer is not to be captured: it will not be requested.
    output logic mem_announce_void,
    // mem_announce_addr includes announce_base, the data segment base.
    input logic [31:0] announce_base,
    output logic [31:0] mem_announce_addr,
    output logic [3:0] mem_announce_be,
    // The announced load has a second at mem_announce_second of its line.
    // mem_pair_done on the reply says mem_second_rdata answers it.
    output logic mem_announce_pair,
    output logic [3:0] mem_announce_second,
    output logic [31:0] mem_second_wdata,
    input logic mem_pair_done,
    input logic [31:0] mem_second_rdata,
    // A load the integer pipes send as its packet leaves decode. It has no
    // effect and no handshake: mem_early_hit, exactly EARLY_CLOCKS later,
    // says mem_rdata answers it, and mem_early_pair that mem_second_rdata
    // answers its second. mem_early_void: those sent and not yet used may
    // have read too soon.
    // mem_early_write: a store is sent for a promise that it can be
    // committed. mem_early_intent: the load is a read-modify-write's.
    output logic mem_early, mem_early_dual, mem_early_write, mem_early_intent,
    output logic [31:0] mem_early_addr,
    output logic [3:0] mem_early_be, mem_early_second,
    input logic mem_early_hit, mem_early_pair, mem_early_void,
    input logic mem_ready, mem_fault,
    input logic [31:0] mem_rdata,
    // The response without the same-clock answer to an announced load.
    // x87 transfers are never announced and take this pair.
    input logic mem_late_ready,
    input logic [31:0] mem_late_rdata,
    // A bounded x87 transfer the wrapper refused against the segment limit:
    // the x87 request reads it as answered with a fault. Only the x87 head
    // can raise it, so it reaches no other requester, the pipes included.
    input logic fp_limit_fault,
    output logic stopped,
    output logic [1:0] stop_reason, retire_count,
    output logic [31:0] retire_pc0, retire_pc1, eflags,
    input logic [2:0] debug_reg,
    output logic [31:0] debug_data,
    output logic fp_busy, fp_st0_valid, wide_operand_active, fp_unavailable,
    output logic fp_error_pending, fp_error_wait,
    output logic [79:0] fp_st0,
    output logic [15:0] fp_status, fp_control,
    output logic [31:0] bounded_offset,
    output logic [6:0] bounded_size,
    output logic fp_mem_ss, fp_mem_valid,
    // The reply to the present request is to be ignored, fault included.
    output logic mem_discard
);
    logic [2:0] fp_word;
    logic movs_active, movs_fault, movs_finish;
    logic [7:0] fp_latched_opcode, fp_latched_modrm;
    pcp5_fp_format_pkg::format_t fp_latched_format, fp_selected_format;
    logic fp_latched_qword_store;
    logic [3:0] fp_latched_length;
    logic [31:0] fp_latched_address;
    logic [15:0] fp_latched_selector;
    logic fp_latched_ss;
    // A bounded memory instruction owns its fetched bytes and effective
    // address from preparation through its last transfer or fault.
    logic fp_prepared;
    typedef enum logic [1:0] {SPAN_WORD, SPAN_DWORD, SPAN_QWORD, SPAN_ENV} span_t;
    span_t fp_latched_span;
    logic [6:0] fp_operand_span;
    assign wide_operand_active = fp_prepared || fp_word != 0;
    // The AT adapter presents the saved packet count before its
    // translation/IRQ permit. That permit does not select the prefix or EA.
    wire [4:0] fcount = LATE_FP_ADMISSION ? fp_decode_count : insn_count;
    pcp5_fp_geometry_pkg::geometry_t fp_geometry;
    if (REGISTERED_FP_GEOMETRY) begin : saved_fp_geometry
        assign fp_geometry = registered_fp_geometry;
    end else begin : live_fp_geometry
        pcp5_fp_geometry decode (.bytes(insn_bytes[31:0]), .count(fcount), .room(5'd31), .geometry(fp_geometry));
    end
    wire [55:0] fp_bytes = fp_geometry.cw_prefix ? insn_bytes[63:8] : insn_bytes[55:0];
    wire [7:0] opcode = wide_operand_active ? fp_latched_opcode :
                        scalar_x87_active ? scalar_x87.opcode : fp_geometry.opcode;
    wire [7:0] modrm = wide_operand_active ? fp_latched_modrm :
                       scalar_x87_active ? scalar_x87.modrm : fp_geometry.modrm;
    // The issue queue: instructions that have left the head and not yet
    // issued. The oldest, in issue_*, has its operand and waits only for
    // the unit. Behind it the operand ring holds up to OPERAND_SLOTS more,
    // each fetching its memory operand or with none. A store keeps the
    // head until it is acknowledged. No instruction in the queue can raise
    // anything but its own memory fault, and only the oldest in the ring
    // requests.
    //
    // A load entering the ring is sent on the early load port when paging
    // is on, and its answer comes back exactly EARLY_CLOCKS later, so a
    // run of x87 loads leaves the head one a clock. The integer pipes are
    // empty while an x87 instruction is at the head or queued, so the port
    // is free. A load that misses, or whose answer a page table write may
    // have made stale, falls back to an announced request once no early
    // answer is still due: nothing else then shares the reply.
    import pcp5_fp_format_pkg::queue_class_t;
    localparam int OPERAND_SLOTS = 3;
    localparam int EARLY_CLOCKS = 3;
    typedef enum logic [2:0] {OP_UNSENT, OP_SENT, OP_DONE, OP_NEED, OP_REQUEST} operand_state_t;
    typedef struct packed {
        logic memory, two, fxch;
        logic [2:0] fxch_index;
        logic [3:0] length;
        logic [7:0] opcode, modrm;
        pcp5_fp_format_pkg::format_t format;
        logic [31:0] pc, address;
        logic uses_ss;
    } operand_t;
    operand_t slot [OPERAND_SLOTS];
    operand_state_t slot_state [OPERAND_SLOTS];
    // The operand came from the early port, so a page table write voids it.
    logic [OPERAND_SLOTS-1:0] slot_early;
    logic [63:0] slot_data [OPERAND_SLOTS];
    logic [1:0] ring_first, ring_count;
    logic operand_beat;
    function automatic logic [1:0] ring_index(input logic [1:0] first, input logic [1:0] k);
        logic [2:0] sum;
        sum = {1'b0,first} + {1'b0,k};
        return sum >= 3'(OPERAND_SLOTS) ? 2'(sum - 3'(OPERAND_SLOTS)) : sum[1:0];
    endfunction
    wire operand_valid = ring_count != 0;
    wire operand_t oldest = slot[ring_first];
    wire operand_state_t oldest_state = slot_state[ring_first];
    wire operand_memory = oldest.memory;
    wire operand_two = oldest.two;
    wire operand_done = oldest_state == OP_DONE;
    wire [31:0] operand_pc = oldest.pc;
    wire [31:0] operand_address = oldest.address;
    wire [31:0] operand_next = {operand_address[31:4], operand_address[3:2] + 2'd1, operand_address[1:0]};
    // A wide x87 operand and a string move run only with the ring empty, and
    // hold their data in the oldest slot.
    wire [63:0] operand_data = slot_data[ring_first];
    // Early loads in flight, by the clocks since they were sent, and the
    // slot each answers. A discard leaves them in flight but not live.
    logic [EARLY_CLOCKS-1:0] early_due, early_live;
    logic [1:0] early_slot [EARLY_CLOCKS];
    logic issue_valid, issue_memory;
    // Each queued instruction may carry the FXCH paired behind it.
    logic issue_fxch;
    logic [2:0] issue_fxch_index;
    logic [3:0] issue_length;
    logic [7:0] issue_opcode, issue_modrm;
    pcp5_fp_format_pkg::format_t issue_format;
    logic [31:0] issue_pc, issue_address;
    logic issue_uses_ss;
    logic [63:0] issue_data;
    // The stack as the instruction at the head will find it, once the
    // queue ahead of it has issued.
    logic [2:0] queued_top, stack_top;
    logic [7:0] queued_valid, stack_valid;
    logic queue_open, issue_holds;
    // With an exception unmasked, an instruction can issue and hold
    // everything younger until it has retired. Whatever left the head
    // behind it is discarded on the next clock and decoded again.
    logic queue_flush, operand_dead;
    wire queue_discard = queue_flush || operand_dead;
    wire ring_busy = operand_valid || issue_valid;
    // Until every early answer has come, nothing else may take a reply.
    wire queue_busy = ring_busy || early_due != 0;
    // 66 D9 control-word forms use the default format with or without the
    // prefix. Decode the live format without waiting for the byte-count check.
    wire [7:0] format_opcode = scalar_x87_active || wide_operand_active ? opcode : insn_bytes[7:0];
    wire [7:0] format_modrm = scalar_x87_active || wide_operand_active ? modrm : insn_bytes[15:8];
    wire pcp5_fp_format_pkg::format_t scalar_format = pcp5_fp_format_pkg::sequenced_format(scalar_x87.opcode,scalar_x87.modrm);
    wire scalar_qword_store = scalar_x87.opcode==8'hdf && scalar_x87.modrm[7:6]!=3 && scalar_x87.modrm[5:3]==7;
    assign fp_selected_format = wide_operand_active ? fp_latched_format :
                                scalar_x87_active ? scalar_format : fp_geometry.memory_format;
    wire fp_selected_qword_store = wide_operand_active ? fp_latched_qword_store :
                                   scalar_x87_active ? scalar_qword_store : fp_geometry.qword_integer_store;
    wire [7:0] sib = fp_geometry.sib;
    // Only a memory operand can reach the latched continuation state.
    wire is_wait = !wide_operand_active && (scalar_x87_active ? opcode==8'h9b : fp_geometry.is_wait);
    // The integer execute stage drains before an x87 head reads the
    // register file or takes the memory port.
    logic uv_busy;
    assign integer_busy = uv_busy || queue_busy;
    wire fp_candidate = !uv_busy && !movs_active && (scalar_active ? scalar_x87_active && !fp_retired :
                        wide_operand_active || (fp_geometry.present && fp_geometry.x87_opcode));
    // An already prepared or partially transferred operand still owns its
    // snapshot. An unclaimed packet may decode but may not prepare or issue.
    // An x87 store announced on the clock before keeps its admission: the
    // front holds new decode from the lines the store may reach, but this
    // head was decoded before it and is completing.
    logic store_announced;
    wire fp_admitted = scalar_x87_active || !LATE_FP_ADMISSION || wide_operand_active || packet_admit || store_announced;
    wire fp_head = fp_candidate && fp_admitted;
    wire has_operand = wide_operand_active ||
                       (scalar_x87_active ? !is_wait && modrm[7:6]!=3 : fp_geometry.has_operand);
    // On a continuation the address and segment are already latched. These
    // geometry fields only feed live effective-address generation.
    wire has_sib = fp_geometry.has_sib;
    // The saved base register starts the address path, without waiting for
    // the prefix to pick the ModR/M byte.
    wire [2:0] base = wide_operand_active && !has_sib ? fp_latched_modrm[2:0] :
                      scalar_x87_active && !has_sib ? scalar_x87.modrm[2:0] : fp_geometry.base;
    wire no_base = fp_geometry.no_base;
    wire [2:0] disp_len = fp_geometry.displacement_bytes;
    wire [3:0] length = wide_operand_active ? fp_latched_length : fp_geometry.length;
    wire [31:0] disp_bytes = has_sib ? fp_bytes[55:24] : fp_bytes[47:16];
    wire [31:0] displacement = disp_len == 1 ? {{24{disp_bytes[7]}},disp_bytes[7:0]} :
                               disp_len == 4 ? disp_bytes : 32'd0;
    logic [31:0] base_value, index_value;
    wire [31:0] address_base = no_base ? 32'd0 : base_value;
    wire [31:0] address_index = has_sib && sib[5:3] != 4 ? index_value << sib[7:6] : 32'd0;
`ifdef PCP5_HIGH_CLOCK
    // Compress the three live offset addends before the carry chain. The
    // offset wraps at 32 bits, before the existing beat and segment logic.
    wire [31:0] address_sum = displacement ^ address_base ^ address_index;
    wire [31:0] address_carry = ((displacement & address_base) | (displacement & address_index) |
                                (address_base & address_index)) << 1;
    wire [31:0] addr = address_sum + address_carry;
`else
    wire [31:0] addr = displacement + address_base + address_index;
`endif
    logic uv_stopped, uv_mem_valid, uv_mem_write, uv_write_intent, uv_finish, uv_pair, supported, ready, fp_write;
    logic [31:0] uv_addr, uv_data, fp_data;
    logic [47:0] fp_upper_data;
    logic [3:0] uv_be, fp_be;
    logic [2:0] fp_extra_words;
    logic fp_env, fp_load_env;
    logic [191:0] fp_env_read;
    wire fp_final_word = fp_word == fp_extra_words;
    wire [31:0] fp_operand_low = fp_word == 0 ? mem_late_rdata : operand_data[31:0];
    wire [47:0] fp_operand_upper = fp_word == 2 ? {mem_late_rdata[15:0],operand_data[63:32]} : {16'd0,mem_late_rdata};
    wire [31:0] live_fp_address = scalar_x87_active ? scalar_x87.offset : addr;
    wire [31:0] fp_operand_address = wide_operand_active ? fp_latched_address : live_fp_address;
    wire fp_uses_ss = !no_base && (base == 4 || base == 5);
    wire [15:0] fp_operand_selector = wide_operand_active ? fp_latched_selector :
                                     scalar_x87_active ? scalar_x87.selector : fp_uses_ss ? fp_ss : fp_ds;
    // FLDENV loads the control word last. Its preceding words are held until
    // all seven reads succeed. FNSTENV emits the same image in address order.
    wire [2:0] fp_beat = fp_load_env ? 3'd6 - fp_word : fp_word;
    wire [31:0] fp_beat_offset = fp_operand_address + {27'd0,fp_beat,2'd0};
    wire [31:0] fp_beat_addr = !wide_operand_active && !fp_load_env ? live_fp_address : fp_beat_offset;
    wire [3:0] fp_beat_be = !fp_env && fp_word == 2 ? 4'h3 : fp_be;
    // The Pentium uses a qword and a separate upper word for m80real.
    // FNSTENV stores independent fields. Preflight FLDENV before its
    // reversed reads can wrap the effective offset on the first beat.
    // The wrapper consumes this registered range only for a bounded request.
    // FLDENV checks the complete image; FNSTENV checks individual fields.
    // By then the operand is prepared, so the check starts from the latched
    // address and never waits for live address generation. Only FLDENV goes
    // backwards, so any other operand's beat is its word, known without decode.
    assign bounded_offset = fp_latched_span == SPAN_ENV ? fp_latched_address :
                            fp_latched_address + {27'd0,fp_word,2'd0};
    assign bounded_size = fp_latched_span == SPAN_ENV ? 7'd28 :
                         fp_latched_span == SPAN_QWORD && fp_word == 0 ? 7'd8 :
                         fp_latched_span == SPAN_WORD || (fp_latched_span == SPAN_QWORD && fp_word == 2) ? 7'd2 : 7'd4;
    assign fp_mem_ss = wide_operand_active ? fp_latched_ss : fp_uses_ss;
    // Validate the entire scalar operand before its first transfer, including
    // all ten bytes of an extended real. Later beats share that admission.
    // The encoding gives the span early. Whether a ten-byte store goes ahead
    // comes late, out of the unit's registers, so it travels on its own.
    assign scalar_x87_span = fp_operand_span;
    assign scalar_x87_tword = fp_extra_words==2;
    logic [1:0] uv_count, uv_reason;
    logic [4:0] uv_fetch_required;
    wire [4:0] fp_required = wide_operand_active ? {1'b0,fp_latched_length} : fp_geometry.required;
    assign fetch_required = fp_head ? fp_required : uv_fetch_required;
    logic [31:0] uv_pc0, uv_pc1, uv_commit_pc;
    logic fp_fault, fp_retired, fp_unit_busy;
    logic [31:0] fp_retired_pc;
    wire complete_fp = fp_candidate && (scalar_x87_active || wide_operand_active || fp_geometry.complete);
    wire fp_boundary = complete_fp && fp_admitted && !reset && !redirect_valid &&
                       (scalar_x87_active || !uv_stopped) && !fp_fault;
    // WAIT tests MP and TS. ESC instructions test EM or TS.
    assign fp_unavailable = fp_boundary && !wide_operand_active &&
                            (is_wait ? fp_cr0[3] && fp_cr0[1] : fp_cr0[3] || fp_cr0[2]);
    wire fp_active = fp_boundary && !fp_unavailable;
    logic fp_waits_for_error;
    assign fp_error_wait = fp_active && !queue_busy && !fp_unit_busy && fp_waits_for_error;

    // The older queued instruction issues as soon as the unit will take it.
    wire issue_queued = issue_valid && ready && !queue_flush;
    wire issue_free = !issue_valid || issue_queued;
    wire operand_request = operand_valid && oldest_state == OP_REQUEST;
    wire operand_reply = operand_request && mem_ready;
    wire operand_last = !operand_two || operand_beat;
    wire operand_fault = operand_reply && mem_fault && !queue_discard;
    // The early answer due now, if its slot still waits for it.
    wire [1:0] arriving_slot = early_slot[EARLY_CLOCKS-1];
    wire early_arrives = early_due[EARLY_CLOCKS-1] && early_live[EARLY_CLOCKS-1] &&
                         slot_state[arriving_slot] == OP_SENT;
    wire early_answer = early_arrives && mem_early_hit && !mem_early_void &&
                        (!slot[arriving_slot].two || mem_early_pair);
    wire [63:0] early_data = slot[arriving_slot].two ? {mem_second_rdata,mem_rdata} : {mem_rdata,mem_rdata};
    wire oldest_answered = early_answer && arriving_slot == ring_first;
    wire operand_arrived = operand_valid && !queue_discard &&
                           (!operand_memory || (operand_done && !(slot_early[ring_first] && mem_early_void)) ||
                            oldest_answered || (operand_reply && !mem_fault && operand_last));
    wire operand_advance = operand_arrived && issue_free;
    wire ring_room = ring_count != 2'(OPERAND_SLOTS) || operand_advance;
    // An instruction leaves the head for the queue on the clock its
    // predecessor's operand arrives, announcing its own transfer. It is
    // checked against the stack the queue will leave. Behind an empty queue
    // an instruction the unit can take requests its operand from the head
    // as before, and issues there if that first clock answers; an operation
    // on registers alone always does.
    wire queue_class_t head_class = pcp5_fp_format_pkg::queue_class(insn_bytes[7:0],insn_bytes[15:8]);
    wire [2:0] head_top = ring_busy ? queued_top : stack_top;
    wire [7:0] head_valid = ring_busy ? queued_valid : stack_valid;
    wire [2:0] head_index = head_top + insn_bytes[10:8];
    wire [2:0] head_push = head_top - 3'd1;
    wire [2:0] head_second = head_top + 3'd1;
    wire head_stack_ok = (!head_class.need_st0 || head_valid[head_top]) &&
                         (!head_class.need_sti || head_valid[head_index]) &&
                         (!head_class.need_free || !head_valid[head_push]);
    // A queued operand lies in one sixteen-byte line. Any other keeps
    // the head until its last transfer.
    wire head_inline = addr[3:0] <= (head_class.two_words ? 4'd8 : 4'd12);
    wire queue_head = fp_active && !scalar_x87_active && !wide_operand_active && !fp_geometry.cw_prefix && !bounded_x87 &&
                      queue_open && !queue_flush && !eflags[16] && head_class.eligible &&
                      (!head_class.load || head_inline);
    // A load the early port can answer: one dword, or an aligned qword in one line.
    // Just after a store the early port would likely miss behind it, so a
    // load then takes the announced request as before.
    logic [2:0] store_age;
    // The youngest store completed on the port, when it wrote one whole
    // aligned dword. A queued load of exactly that dword takes its data as
    // it enters: every older store has completed by then, as the head waits
    // for the integer pipes and an x87 store leaves the head before the next
    // instruction reaches it. The sequencer, a page table write and age end
    // it; a device can only have written the dword since in a race anyway.
    logic fwd_valid;
    logic [31:0] fwd_addr, fwd_data;
    logic [3:0] fwd_age;
    // The effective address against fwd_addr without its carry chain.
    wire [31:0] fwd_sum = displacement ^ address_base ^ address_index;
    wire [31:0] fwd_carry = ((displacement & address_base) | (displacement & address_index) |
                             (address_base & address_index)) << 1;
    wire fwd_hit = (fwd_sum ^ fwd_carry ^ fwd_addr) ==
                   (((fwd_sum & fwd_carry) | ((fwd_sum | fwd_carry) & ~fwd_addr)) << 1);
    // It enters as one waiting, so the head makes no request of its own.
    wire head_forward = fwd_valid && fwd_hit && head_class.load && !head_class.two_words &&
                        fp_geometry.memory_format inside {pcp5_fp_format_pkg::REAL32, pcp5_fp_format_pkg::INT32};
    wire head_early = (!head_class.two_words || addr[1:0] == 0) && store_age == 0;
    wire queue_behind = queue_head && ring_busy && head_stack_ok && ring_room && !queue_discard && !operand_fault;
    // Behind an empty queue a load the early port can answer enters too,
    // so the next can follow it at once.
    wire queue_waiting = queue_head && !queue_busy && head_class.load && head_stack_ok &&
                          (!ready || head_early || head_forward);
    wire early_take = queue_waiting && ready;
    // A load requested from the head and not answered on its first clock
    // moves to the queue with the transfer it has announced.
    logic queue_unanswered;
    wire queue_enter = queue_behind || queue_waiting || queue_unanswered;
    logic [2:0] entered_top;
    logic [7:0] entered_valid;
    always_comb begin
        entered_top = head_top;
        entered_valid = head_valid;
        if (head_class.sets_sti) entered_valid[head_index] = 1;
        if (head_class.push) begin
            entered_valid[head_push] = 1;
            entered_top = head_push;
        end
        if (head_class.pops != 0) entered_valid[head_top] = 0;
        if (head_class.pops[1]) entered_valid[head_second] = 0;
        entered_top = entered_top + {1'b0,head_class.pops};
    end

    wire fp_request = fp_active && !queue_busy && supported && ready && !early_take;
    wire fp_wants_memory = fp_request && fp_be != 0;
    // An x87 store of one aligned dword is committed as the integer pipes
    // commit theirs. An early store sent from the head promises it while
    // the queue ahead drains; the head then announces it on the clock it
    // could request, and commits it on the next with no reply. A head whose
    // promise is still due waits for it, and one without a promise, or that
    // cannot commit on that clock, requests and takes its reply as before.
    // The last page promised stays promised, as its data TLB entry does,
    // until an early void, a redirect or the sequencer, which alone changes
    // what a translation depends on.
    // Wait for complete instruction bytes (fp_active) before promising a
    // store, and require the promised linear address to match on use.
    wire store_simple = fp_active && !scalar_x87_active && !wide_operand_active && !bounded_x87 &&
                        fp_write && !fp_env && fp_extra_words == 0 && fp_be == 4'hf && addr[1:0] == 0;
    logic [EARLY_CLOCKS-1:0] store_due;
    logic store_sent, store_promised, commit_last, fp_requesting;
    logic [31:0] store_pc, sent_linear;
    logic page_promised;
    logic [19:0] promised_page;
    wire [31:0] store_linear = announce_base + addr;
    wire page_held = store_simple && page_promised && promised_page == store_linear[31:12];
    wire store_here = store_simple && store_sent && store_pc == pc && sent_linear == store_linear;
    wire store_waits = store_here && store_due != 0 && !page_held;
    wire store_ready = (store_here && store_promised) || page_held;
    wire store_announce = fp_wants_memory && store_ready && !store_announced && !fp_requesting;
    wire store_commit = fp_mem_valid && store_announced && !commit_last && !mem_store_busy &&
                        mem_store_room && !mem_early_void;
    wire prepare_operand = bounded_x87 && !wide_operand_active && fp_wants_memory;
    // The x87 request's own view of its reply, the wrapper's limit check included.
    wire fp_reply = mem_late_ready || fp_limit_fault || store_commit;
    wire fp_reply_fault = mem_fault || fp_limit_fault;
    wire fp_mem_success = fp_mem_valid && fp_reply && !fp_reply_fault;
    wire fp_handshake = fp_request && (fp_be == 0 || (fp_mem_success && fp_final_word));
    // The queue takes no bounded instruction, so no limit fault reaches it.
    assign queue_unanswered = queue_head && fp_mem_valid && !mem_late_ready && head_class.load;

    // FXCH pairs in V behind FLD m32real, m64real or ST(i), real arithmetic
    // and compares, FCHS and FABS, as on the Pentium. The two leave the head
    // together when the packet already holds the FXCH and both of its
    // registers will be full. An instruction that turns out to hold younger
    // issue runs alone, and fetch returns to its FXCH on the next clock.
    function automatic logic pairs_with_fxch(input logic [7:0] op, rm_byte);
        logic memory;
        memory = rm_byte[7:6] != 3;
        case (op)
            8'hd8, 8'hdc: return 1;
            8'hde: return !memory && rm_byte != 8'hd9;
            8'hd9: return memory ? rm_byte[5:3] == 0 : rm_byte[7:3] == 5'b11000 || rm_byte inside {8'he0,8'he1};
            8'hdd: return memory && rm_byte[5:3] == 0;
            default: return 0;
        endcase
    endfunction
    logic [15:0] after_x87;
    always_comb begin
        case (fp_geometry.length)
            4'd2: after_x87 = insn_bytes[31:16];
            4'd3: after_x87 = insn_bytes[39:24];
            4'd4: after_x87 = insn_bytes[47:32];
            4'd6: after_x87 = insn_bytes[63:48];
            default: after_x87 = insn_bytes[71:56];
        endcase
    end
    wire [2:0] fxch_index = after_x87[10:8];
    wire [2:0] fxch_other = entered_top + fxch_index;
    wire fold = !scalar_x87_active && !wide_operand_active && !fp_geometry.cw_prefix && !bounded_x87 && !eflags[16] &&
                head_class.eligible && pairs_with_fxch(insn_bytes[7:0],insn_bytes[15:8]) &&
                after_x87[7:0] == 8'hd9 && after_x87[15:11] == 5'b11001 &&
                fcount >= {1'b0,fp_geometry.length} + 5'd2 &&
                entered_valid[entered_top] && entered_valid[fxch_other];
    wire fold_leaving = fold && (fp_handshake || queue_enter);
    wire unit_issue = fp_handshake || issue_queued;
    wire unit_exchange = issue_valid ? issue_fxch : fold;
    wire [31:0] exchange_ip = (issue_valid ? issue_pc : pc) + 32'(issue_valid ? issue_length : length);
    logic fp_retired_two, unfold;
    // The bytes the head leaves: a string admission's two, or the x87 instruction and its FXCH.
    wire [4:0] head_step = movs_active ? 5'd2 : {1'b0,length} + (fold_leaving ? 5'd2 : 5'd0);
    logic [31:0] unfold_pc;
    // DF E0 reads EAX on the existing base port (ModR/M r/m=0). The
    // x87 unit drains older status updates before accepting FNSTSW AX.
    wire store_ax = fp_request && opcode == 8'hdf && modrm == 8'he0;
    assign stopped = (!scalar_x87_active && uv_stopped) || fp_fault || movs_fault ||
                     (fp_active && !queue_busy && !supported && !fp_unit_busy);
    assign stop_reason = uv_stopped ? uv_reason : fp_fault || movs_fault ? 2'd2 : stopped ? 2'd1 : 2'd0;

    // REP MOVSD (F3 A5) with DF clear. Once the integer pipes have drained,
    // one admission takes ESI, EDI and ECX into private copies and moves up
    // to 64 dwords. Loads run ahead of stores: each is sent early into an
    // operand slot, at most one group to a slot, and the oldest slot is
    // stored while younger ones are answered. A group is one dword, or two
    // when the source dwords share a line and the destination dwords share
    // one. A load the early port cannot answer is requested as any other
    // when its slot is the oldest, so loads and stores stay in order there.
    // A store is committed on the clock after its announcement once the
    // memory unit has promised its page, so a resident group costs two
    // clocks. Video memory is promised too, a dword at a time. A store
    // without a promise waits for its reply, and is what makes a page
    // writable and written so that the next one can be promised.
    // Loads run ahead only where no store can reach one of them. Page
    // offsets are common to linear and physical addresses, so they alone
    // show that, whatever the mapping: a destination less than 128 bytes
    // above its source moves one group at a time and requests every load,
    // unless it is video memory.
    // Every exit first writes the three registers back, one a
    // clock, with completed elements only. The count reaching zero retires
    // the instruction. A full admission with elements left releases the
    // port with pc still at the prefix, so the head is admitted again
    // unless an interrupt or a changed byte takes that boundary first. A
    // memory fault stops there for the owner to deliver at this pc.
    typedef enum logic [2:0] {MOVS_IDLE, MOVS_ENTER, MOVS_RUN, MOVS_LOAD, MOVS_STORE,
                              MOVS_SOURCE, MOVS_DEST, MOVS_COUNT} movs_state_t;
    typedef enum logic [1:0] {MOVS_RETIRE, MOVS_YIELD, MOVS_STOP} movs_exit_t;
    movs_state_t movs_state;
    movs_exit_t movs_exit;
    // The next element to load, the next to store, and those not stored.
    logic [31:0] movs_source, movs_dest, movs_left;
    // Elements of this admission not yet loaded and not yet stored.
    logic [6:0] movs_to_load, movs_to_store;
    logic [3:0] movs_load_dest;
    logic movs_near, movs_apart_two;
    // Offsets in the segment are offsets in the page and in the line.
    logic movs_page_base;
    logic [1:0] movs_held;
    // The promise of the destination's page, and whether it covers pairs.
    logic [EARLY_CLOCKS-1:0] movs_probe_due;
    logic movs_promised, movs_promised_pair, movs_probed;
    // The store requested on this clock was announced on the last one.
    logic movs_fresh;
    logic [31:0] string_source, string_dest, string_count;
    wire movs_candidate = !scalar_active && !integer_busy && !wide_operand_active && string_admit &&
                          fcount >= 2 && insn_bytes[15:0] == 16'ha5f3 && !eflags[10] && !eflags[8];
    wire movs_start = !movs_active && movs_candidate && (!LATE_FP_ADMISSION || packet_admit) && !unfold &&
                      !reset && !redirect_valid && !uv_stopped && !fp_fault && !movs_fault;
    // Decode never sees a head this unit may take.
    wire movs_head = movs_candidate || movs_active;
    wire movs_running = movs_state inside {MOVS_RUN, MOVS_LOAD, MOVS_STORE};
    wire movs_mem_valid = movs_state == MOVS_LOAD || movs_state == MOVS_STORE;
    wire movs_storing = movs_state == MOVS_STORE;
    wire movs_commit = movs_storing && movs_fresh && movs_promised && movs_dest[3:0] <= 12 && !mem_store_busy && mem_store_room &&
                       !mem_early_void;
    wire movs_answered = movs_mem_valid && mem_ready && !mem_fault;
    wire movs_refused = movs_mem_valid && mem_ready && mem_fault;
    // The oldest slot's group, stored whole or its first dword alone.
    wire movs_pair_offer = operand_two && (!movs_promised || movs_promised_pair);
    wire movs_stored = movs_commit || (movs_storing && movs_answered);
    wire movs_stored_two = movs_commit ? movs_pair_offer : operand_two && mem_pair_done;
    wire movs_store_split = movs_stored && operand_two && !movs_stored_two;
    wire movs_pop = movs_stored && !movs_store_split;
    wire [31:0] movs_next_dest = movs_dest + (movs_stored_two ? 32'd8 : 32'd4);
    // A requested load answered whole, or the first of its two dwords.
    wire movs_loaded = movs_state == MOVS_LOAD && movs_answered;
    wire movs_loaded_all = !operand_two || operand_beat || mem_pair_done;
    wire movs_probe = movs_running && !movs_promised && !movs_probed && movs_page_base;
    wire movs_probing = movs_probe_due != 0;
    wire [1:0] movs_tail = ring_index(ring_first,movs_held);
    // A store to video memory reaches no load, up to the end of its page.
    // Only that promise covers no pair. No load sent is further ahead of the
    // store than the slots hold.
    wire movs_ordered = movs_near && !(movs_promised && !movs_promised_pair && movs_dest[11:5] != '1);
    // A load that must be requested would only turn away those sent early
    // behind it, so they wait for its reply.
    logic movs_requests;
    always_comb begin
        movs_requests = movs_state == MOVS_LOAD;
        for (int k = 0; k < OPERAND_SLOTS; k++)
            if (2'(k) < movs_held && slot_state[ring_index(ring_first,2'(k))] == OP_NEED) movs_requests = 1;
    end
    // A load sent early is not answered while a store to its dwords waits,
    // so stores from before the copy need no wait here.
    wire movs_send = movs_running && !movs_probe && movs_to_load != 0 &&
                     (movs_ordered ? movs_held == 0 : movs_held != 2'(OPERAND_SLOTS)) &&
                     !movs_requests;
    wire movs_send_two = movs_to_load >= 2 && movs_source[3:0] <= 8 && movs_load_dest <= 8 && movs_apart_two;
    wire movs_send_early = movs_send && !movs_ordered && movs_source[3:0] <= 12;
    // The oldest slot is ready to store, or waits for a request.
    wire movs_oldest_here = movs_held != 0 && (oldest_answered || (operand_done && !(slot_early[ring_first] && mem_early_void)));
    wire movs_store_ready = movs_oldest_here && !movs_probe && !movs_probing;
    wire movs_load_needed = movs_held != 0 && oldest_state == OP_NEED;
    wire movs_announce = movs_state == MOVS_RUN && (movs_store_ready || movs_load_needed);
    wire movs_announce_write = !movs_load_needed;
    wire movs_announce_pair = movs_load_needed ? operand_two && !operand_beat : movs_pair_offer;
    wire [31:0] movs_load_addr = operand_beat ? operand_next : operand_address;
    wire [3:0] movs_announce_second = (movs_announce_write ? movs_dest[3:0] : operand_address[3:0]) + 4'd4;
    wire movs_done = movs_state == MOVS_RUN && movs_to_store == 0;
    wire movs_write_back = movs_state inside {MOVS_SOURCE, MOVS_DEST, MOVS_COUNT};
    wire [2:0] movs_write_reg = movs_state == MOVS_SOURCE ? 3'd6 : movs_state == MOVS_DEST ? 3'd7 : 3'd1;
    wire [31:0] movs_write_data = movs_state == MOVS_SOURCE ? movs_source :
                                  movs_state == MOVS_DEST ? movs_dest : movs_left;
    wire [11:0] movs_apart = movs_dest[11:0] - movs_source[11:0];
    assign movs_active = movs_state != MOVS_IDLE;
    assign movs_finish = (movs_state == MOVS_ENTER && movs_left == 0) ||
                         (movs_state == MOVS_COUNT && movs_exit == MOVS_RETIRE);
    assign string_busy = movs_active;
    always_ff @(posedge clk) begin
        // The owner holds a reclaim off while an admission is open, so
        // none is ever cut short with its registers unwritten.
        if (reset || redirect_valid || scalar_active) begin
            movs_state <= MOVS_IDLE;
            movs_fault <= 0;
            string_partial <= 0;
        end else begin
            // Any other instruction leaving this pc ends the partial move.
            if (uv_finish || fp_handshake || queue_enter) string_partial <= 0;
            case (movs_state)
                MOVS_IDLE: if (movs_start) begin
                    movs_state <= MOVS_ENTER;
                    string_partial <= 0;
                end
                MOVS_ENTER: movs_state <= movs_left == 0 ? MOVS_IDLE : MOVS_RUN;
                MOVS_RUN: if (movs_announce) movs_state <= movs_announce_write ? MOVS_STORE : MOVS_LOAD;
                          else if (movs_done) movs_state <= MOVS_SOURCE;
                MOVS_LOAD, MOVS_STORE: if (movs_refused) begin
                    movs_exit <= MOVS_STOP;
                    movs_fault <= 1;
                    movs_state <= MOVS_SOURCE;
                end else if (movs_commit || movs_answered)
                    movs_state <= movs_stored && movs_to_store == 7'(movs_stored_two ? 2 : 1) ? MOVS_SOURCE : MOVS_RUN;
                MOVS_SOURCE: movs_state <= MOVS_DEST;
                MOVS_DEST: movs_state <= MOVS_COUNT;
                MOVS_COUNT: begin
                    movs_state <= MOVS_IDLE;
                    if (movs_exit == MOVS_YIELD) string_partial <= 1;
                end
                default: movs_state <= MOVS_IDLE;
            endcase
            if (movs_stored) movs_exit <= movs_left == (movs_stored_two ? 32'd2 : 32'd1) ? MOVS_RETIRE : MOVS_YIELD;
        end
        if (movs_state == MOVS_IDLE) begin
            movs_source <= string_source;
            movs_dest <= string_dest;
            movs_left <= string_count;
        end
        if (movs_state == MOVS_ENTER) begin
            movs_to_load <= movs_left[31:6] != 0 ? 7'd64 : movs_left[6:0];
            movs_to_store <= movs_left[31:6] != 0 ? 7'd64 : movs_left[6:0];
            movs_load_dest <= movs_dest[3:0];
            movs_page_base <= announce_base[11:0] == 0;
            movs_near <= movs_apart != 0 && movs_apart < 128;
            movs_apart_two <= movs_apart == 0 || movs_apart >= 8;
            movs_held <= 0;
            movs_promised <= 0;
            movs_probed <= 0;
        end else if (movs_running) begin
            if (movs_send) begin
                movs_source <= movs_source + (movs_send_two ? 32'd8 : 32'd4);
                movs_load_dest <= movs_load_dest + (movs_send_two ? 4'd8 : 4'd4);
                movs_to_load <= movs_to_load - (movs_send_two ? 7'd2 : 7'd1);
            end
            movs_held <= movs_held + 2'(movs_send) - 2'(movs_pop);
            if (movs_probe) movs_probed <= 1;
            if (movs_probe_due[EARLY_CLOCKS-1]) begin
                movs_promised <= mem_early_hit;
                movs_promised_pair <= mem_early_pair;
            end
            if (movs_stored) begin
                movs_dest <= movs_next_dest;
                movs_left <= movs_left - (movs_stored_two ? 32'd2 : 32'd1);
                movs_to_store <= movs_to_store - (movs_stored_two ? 7'd2 : 7'd1);
                // A new page needs a promise of its own, and a store that
                // had none may have made its page one that can be promised.
                if (!movs_promised || movs_next_dest[12] != movs_dest[12]) begin
                    movs_promised <= 0;
                    movs_probed <= 0;
                end
            end
            if (mem_early_void) begin
                movs_promised <= 0;
                movs_probed <= 0;
            end
        end
        // The source of a refused element is its slot's.
        if (movs_refused) movs_source <= movs_load_addr;
        movs_probe_due <= !movs_running || mem_early_void ? '0 : {movs_probe_due[EARLY_CLOCKS-2:0],movs_probe};
        movs_fresh <= movs_announce;
    end

    assign fp_mem_valid = fp_wants_memory && (!bounded_x87 || wide_operand_active) &&
                          !store_waits && !store_announce && !store_send;
    // The integer pipes and the string unit are idle while the queue is
    // occupied, and no other x87 instruction requests until it is empty.
    assign mem_valid = movs_active ? movs_mem_valid : operand_request ? 1'b1 : fp_head ? fp_mem_valid : uv_mem_valid;
    assign mem_write = movs_active ? movs_storing : operand_request ? 1'b0 : fp_head ? fp_write : uv_mem_write;
    logic uv_commit;
    assign mem_commit = uv_commit || store_commit || movs_commit;
    assign mem_write_intent = !movs_active && !operand_request && !fp_head && uv_write_intent;
    assign mem_addr = movs_active ? (movs_storing ? movs_dest : movs_load_addr) :
                      operand_request ? (operand_beat ? operand_next : operand_address) :
                      fp_head ? fp_beat_addr : uv_addr;
    assign mem_wdata = movs_active ? operand_data[31:0] :
                       !fp_head ? uv_data : fp_env ? fp_data :
                       fp_word == 2 ? {16'd0,fp_upper_data[47:32]} :
                       fp_word == 1 ? fp_upper_data[31:0] : fp_data;
    // A qword store preflights its two dwords together. FNSTENV writes
    // each field independently, as does the upper word of m80real.
    assign mem_span = fp_mem_valid && fp_write && !fp_env && fp_extra_words != 0 && fp_word == 0 ?
                      7'd8 : 7'd0;
    assign mem_be = movs_active || operand_request ? 4'hf : fp_head ? fp_beat_be : uv_be;
    // The integer pipes are empty for the whole of a string admission, so
    // registered state alone selects its announcements.
    logic uv_announce, uv_announce_write, uv_announce_write_intent, uv_announce_pair, uv_announce_void;
    logic [3:0] uv_announce_second;
    logic [31:0] uv_second_data;
    logic [31:0] uv_announce_addr;
    logic [3:0] uv_announce_be;
    // A queued transfer is announced as the instruction enters, and the
    // second dword of a qword as the first completes. Registered state
    // selects an address already held; an x87 opcode at the head, which the
    // integer pipes never issue, selects its effective address.
    wire operand_announce = operand_reply && !mem_fault && !operand_last && !queue_discard;
    // Where a load entering the ring goes. It is sent early unless an older
    // one still waits to be sent; one the port cannot answer, entering as
    // the oldest with no early answer due, is announced as it enters, as
    // is one the head already requested.
    wire entering_load = queue_enter && head_class.load;
    wire entering_first = ring_count == 0 || (ring_count == 1 && operand_advance);
    logic unsent_any;
    logic [1:0] unsent_slot;
    always_comb begin
        unsent_any = 0;
        unsent_slot = ring_first;
        for (int k = OPERAND_SLOTS-1; k >= 0; k--)
            if (2'(k) < ring_count && slot_state[ring_index(ring_first,2'(k))] == OP_UNSENT) begin
                unsent_any = 1;
                unsent_slot = ring_index(ring_first,2'(k));
            end
    end
    wire entry_announce = entering_load && !head_forward && !queue_discard &&
                          (queue_unanswered || (!head_early && entering_first && early_due == 0));
    // A request's last reply frees the port on its own clock.
    wire request_ends = operand_reply && operand_last && !mem_fault;
    // The oldest falls back to a request once no early answer is due, or
    // as its own answer misses when no other is.
    wire oldest_missed = early_arrives && arriving_slot == ring_first && !early_answer &&
                         early_due[EARLY_CLOCKS-2:0] == 0;
    wire need_announce = operand_valid && !queue_discard &&
                         ((oldest_state == OP_NEED && early_due == 0) || oldest_missed);
    // The next one, waiting to request, is announced as the oldest leaves,
    // on its last reply or its early answer, so its request follows at once.
    wire [1:0] second_slot = ring_index(ring_first,2'd1);
    wire handoff_announce = !queue_discard && operand_advance && ring_count >= 2 &&
                            slot_state[second_slot] == OP_NEED && (!operand_request || request_ends) &&
                            early_due[EARLY_CLOCKS-2:0] == 0;
    wire early_port_free = !queue_discard && (!operand_request || request_ends) &&
                           !need_announce && !handoff_announce && !entry_announce;
    wire send_slot = early_port_free && unsent_any;
    wire send_head = early_port_free && !unsent_any && entering_load && head_early && !queue_unanswered &&
                     !head_forward;
    wire x87_early = send_slot || send_head;
    wire [31:0] x87_early_offset = send_slot ? slot[unsent_slot].address : addr;
    wire x87_early_two = send_slot ? slot[unsent_slot].two : head_class.two_words;
    wire queue_announce = operand_announce || entry_announce || need_announce || handoff_announce;
    wire announce_held = movs_active || (operand_request && !operand_last) || need_announce || handoff_announce;
    wire [31:0] held_announce_addr = movs_active ? (movs_announce_write ? movs_dest : movs_load_addr) :
                                     handoff_announce ? slot[second_slot].address :
                                     need_announce ? operand_address : operand_next;
    // The integer pipes announce from their own registers, and may have an
    // x87 instruction at the head behind them.
    wire x87_head = fp_geometry.present && fp_geometry.x87_opcode && !uv_busy;
    assign mem_announce = movs_active ? movs_announce : queue_announce || uv_announce || store_announce;
    assign mem_announce_void = !movs_active && !queue_announce && uv_announce_void;
    assign mem_announce_write = movs_active ? movs_announce_write :
                                store_announce || (!announce_held && !x87_head && uv_announce_write);
    assign mem_announce_write_intent = !movs_active && !announce_held && !x87_head && uv_announce_write_intent;
    wire [31:0] owned_announce_addr = announce_held ? held_announce_addr : addr;
    assign mem_announce_addr = announce_held || x87_head ? announce_base + owned_announce_addr : uv_announce_addr;
    assign mem_announce_be = announce_held || x87_head ? 4'hf : uv_announce_be;
    assign mem_announce_second = movs_active ? movs_announce_second : uv_announce_second;
    assign mem_second_wdata = movs_active ? operand_data[63:32] : uv_second_data;
    assign mem_announce_pair = movs_active ? movs_announce && movs_announce_pair : uv_announce_pair;
    // A queued instruction decodes from its own copy, not the fetched head.
    assign fp_owner = fp_head && !operand_request && !queue_enter;
    assign packet_start = prepare_operand || (fp_mem_valid && !fp_reply && !queue_unanswered);
    // A string admission claims nothing: it holds no fetched byte, and its
    // own stores may replace the head. Only its retirement moves the head.
    assign packet_finish = movs_active ? movs_finish :
                           fp_head ? fp_handshake || queue_enter || (fp_mem_valid && fp_reply && fp_reply_fault) :
                           uv_finish;
    assign packet_pair = fp_head ? fold_leaving : !movs_active && uv_pair;
    // Read only as a packet finishes. An x87 candidate finishes only once
    // admitted, so the length need not wait for the admission.
    assign packet_fp = fp_candidate || movs_active;
    assign packet_fp_length = movs_active ? 4'd2 : length;
    assign retire_count = fp_retired ? (fp_retired_two ? 2'd2 : 2'd1) : uv_count;
    assign retire_pc0 = fp_retired ? fp_retired_pc : uv_pc0;
    // The second of an x87 pair is the FXCH folded behind it.
    assign retire_pc1 = fp_retired ? unfold_pc : uv_pc1;

    assign commit_pc = issue_valid ? issue_pc : operand_valid && !operand_dead ? operand_pc : uv_commit_pc;
    wire [1:0] ring_tail = ring_index(ring_first,ring_count);
    // The early port is the integer pipes' unless an x87 load is sent.
    logic uv_early, uv_early_dual, uv_early_write, uv_early_intent;
    logic [31:0] uv_early_addr;
    logic [3:0] uv_early_be, uv_early_second;
    // A simple store at the head sends for its promise when the port is free.
    // Like the ring's loads, never into a request's read clocks.
    // A store sends for its promise unless its request has begun, and waits
    // for it. No load enters behind a store at the head, so the port is free
    // unless the ring requests, falls back or has a load to send.
    wire store_port_free = !mem_early_void && !queue_discard &&
                           (!operand_request || request_ends) &&
                           !need_announce && !handoff_announce && !unsent_any;
    wire store_send = store_simple && store_port_free && !(store_sent && store_pc == pc) && !page_held &&
                      !fp_requesting;
    assign mem_early = uv_early || x87_early || store_send || movs_probe || movs_send_early;
    assign mem_early_dual = movs_active ? movs_probe || movs_send_two : x87_early ? x87_early_two : !store_send && uv_early_dual;
    // The pipes' own flag means nothing while another unit sends.
    assign mem_early_write = movs_active ? movs_probe : store_send || (!x87_early && uv_early_write);
    // A write with intent asks for a promise that video memory gives too.
    assign mem_early_intent = movs_probe || (!movs_active && !x87_early && !store_send && uv_early_intent);
    assign mem_early_addr = movs_active ? announce_base + (movs_probe ? {movs_dest[31:4],4'd0} : movs_source) :
                            x87_early ? announce_base + x87_early_offset :
                            store_send ? announce_base + addr : uv_early_addr;
    assign mem_early_be = movs_active || x87_early || store_send ? 4'hf : uv_early_be;
    assign mem_early_second = movs_active ? movs_source[3:0] + 4'd4 : x87_early ? x87_early_offset[3:0] + 4'd4 : uv_early_second;
    // The reply to a discarded load is dropped, fault or not.
    assign mem_discard = operand_request && queue_discard;
    always_ff @(posedge clk) begin
        fp_retired <= fp_handshake || movs_finish || issue_queued;
        fp_retired_two <= unit_issue && unit_exchange && !issue_holds;
        unfold <= !reset && !redirect_valid && unit_issue && unit_exchange && issue_holds;
        unfold_pc <= exchange_ip;
        if (issue_queued) fp_retired_pc <= issue_pc;
        else if (fp_handshake || movs_finish) fp_retired_pc <= pc;
        queue_flush <= !reset && issue_queued && issue_holds;
        early_due <= {early_due[EARLY_CLOCKS-2:0],x87_early || movs_send_early};
        store_due <= reset || redirect_valid || scalar_active || queue_discard || mem_early_void ?
                     '0 : {store_due[EARLY_CLOCKS-2:0],store_send};
        commit_last <= !reset && mem_commit;
        fp_requesting <= !reset && !redirect_valid && fp_mem_valid && !fp_reply;
        store_announced <= !reset && !redirect_valid && store_announce;
        // A store that missed its early promise also retires. Clear its PC-keyed
        // marker so a later visit to the same instruction can retry the warm path.
        if (reset || redirect_valid || scalar_active || queue_discard || store_commit ||
            (fp_mem_valid && store_announced) || (fp_handshake && fp_write)) begin
            store_sent <= 0;
            store_promised <= 0;
        end else if (store_send) begin
            store_sent <= 1;
            store_promised <= 0;
            store_pc <= pc;
        end else begin
            if (store_due[EARLY_CLOCKS-1] && mem_early_hit && !mem_early_void) store_promised <= 1;
            if (mem_early_void) store_promised <= 0;
        end
        if (store_send) sent_linear <= store_linear;
        if (reset || redirect_valid || scalar_active || mem_early_void) page_promised <= 0;
        else if (store_due[EARLY_CLOCKS-1] && mem_early_hit) begin
            page_promised <= 1;
            promised_page <= sent_linear[31:12];
        end
        // Only a committed store arms the forward: outside a copy the memory
        // unit promises a store only to RAM, so ROM, open bus and VGA writes
        // never do. Any other store that completes clears it, a copy's too.
        if (mem_valid && mem_write && mem_commit) begin
            fwd_addr <= mem_addr;
            fwd_data <= mem_wdata;
            fwd_age <= 0;
        end else if (fwd_age != 4'hf) fwd_age <= fwd_age + 4'd1;
        if (reset || scalar_active || mem_early_void || fwd_age == 4'he)
            fwd_valid <= 0;
        else if (mem_valid && mem_write && (mem_commit || mem_ready))
            fwd_valid <= mem_commit && !movs_active && mem_be == 4'hf && mem_addr[1:0] == 2'd0;
        store_age <= reset ? 3'd0 : (mem_valid && mem_write && mem_ready) || mem_commit ? 3'd4 :
                     store_age != 0 ? store_age - 3'd1 : 3'd0;
        early_slot[0] <= send_slot ? unsent_slot : movs_active ? movs_tail : ring_tail;
        for (int i = 1; i < EARLY_CLOCKS; i++) early_slot[i] <= early_slot[i-1];
        if (reset) early_due <= '0;
        if (reset || redirect_valid || scalar_active || queue_discard || operand_fault) begin
            early_live <= '0;
        end else begin
            early_live <= {early_live[EARLY_CLOCKS-2:0],x87_early || movs_send_early};
        end
        if (reset || redirect_valid || scalar_active) begin
            ring_count <= 0;
            ring_first <= 0;
            issue_valid <= 0;
            operand_dead <= 0;
        end else if (queue_discard) begin
            // A discarded request already made still takes its reply.
            issue_valid <= 0;
            if (operand_request && !operand_reply) begin
                operand_dead <= 1;
                ring_count <= 1;
            end else begin
                ring_count <= 0;
                operand_dead <= 0;
            end
        end else begin
            if (issue_queued) issue_valid <= 0;
            // Answers, sends and voids for every slot, then the oldest's
            // own request, its leaving, and the instruction entering.
            for (int i = 0; i < OPERAND_SLOTS; i++) begin
                if (early_arrives && arriving_slot == 2'(i)) begin
                    slot_state[i] <= early_answer ? OP_DONE : OP_NEED;
                    slot_data[i] <= early_data;
                    slot_early[i] <= 1;
                end
                if (send_slot && unsent_slot == 2'(i)) slot_state[i] <= OP_SENT;
                if (mem_early_void && (slot_state[i] == OP_SENT || (slot_state[i] == OP_DONE && slot_early[i])))
                    slot_state[i] <= OP_NEED;
            end
            if (need_announce) slot_state[ring_first] <= OP_REQUEST;
            if (handoff_announce) slot_state[second_slot] <= OP_REQUEST;
            if (operand_advance) begin
                ring_first <= ring_index(ring_first,2'd1);
                issue_valid <= 1;
                issue_memory <= operand_memory;
                issue_opcode <= oldest.opcode;
                issue_modrm <= oldest.modrm;
                issue_format <= oldest.format;
                issue_pc <= operand_pc;
                issue_fxch <= oldest.fxch;
                issue_fxch_index <= oldest.fxch_index;
                issue_length <= oldest.length;
                issue_address <= operand_address;
                issue_uses_ss <= oldest.uses_ss;
                // A load's last dword comes from the reply or the early
                // answer, or was held while the older instruction waited.
                issue_data <= operand_done ? operand_data : oldest_answered ? early_data :
                              {mem_rdata,operand_two ? operand_data[31:0] : mem_rdata};
            end else if (operand_fault) begin
                // The owner restarts from this instruction once the older
                // one has issued. Those behind it are fetched again.
                ring_count <= 0;
            end else if (operand_reply) begin
                if (!operand_last) operand_beat <= 1;
                else slot_state[ring_first] <= OP_DONE;
                slot_early[ring_first] <= 0;
                if (operand_beat) slot_data[ring_first][63:32] <= mem_rdata;
                else slot_data[ring_first] <= {mem_rdata,mem_rdata};
            end
            if (operand_advance || need_announce) operand_beat <= 0;
            if (queue_enter && !operand_fault) begin
                slot[ring_tail] <= '{memory: head_class.load, two: head_class.two_words, fxch: fold,
                                     fxch_index: fxch_index, length: length,
                                     opcode: insn_bytes[7:0], modrm: insn_bytes[15:8],
                                     format: fp_geometry.memory_format, pc: pc, address: addr,
                                     uses_ss: fp_uses_ss};
                slot_state[ring_tail] <= !head_class.load || head_forward ? OP_DONE : entry_announce ? OP_REQUEST :
                                         send_head ? OP_SENT : head_early ? OP_UNSENT : OP_NEED;
                slot_early[ring_tail] <= 0;
                if (head_forward) slot_data[ring_tail] <= {fwd_data,fwd_data};
                if (entering_first) operand_beat <= 0;
                queued_top <= entered_top;
                queued_valid <= entered_valid;
            end
            ring_count <= ring_count + 2'(queue_enter && !operand_fault) - 2'(operand_advance) -
                          (operand_fault ? ring_count : 2'd0);
        end
        if (reset || redirect_valid || (scalar_active && !scalar_x87_active)) begin
            fp_fault <= 0;
            fp_word <= 0;
            fp_prepared <= 0;
        end else if (operand_fault) begin
            fp_fault <= 1;
        end else if (prepare_operand) begin
            fp_prepared <= 1;
            case (fp_operand_span)
                7'd2: fp_latched_span <= SPAN_WORD;
                7'd8: fp_latched_span <= SPAN_QWORD;
                7'd28: fp_latched_span <= SPAN_ENV;
                default: fp_latched_span <= SPAN_DWORD;
            endcase
        end else if (fp_mem_valid && fp_reply && fp_reply_fault) begin
            fp_fault <= 1;
            fp_word <= 0;
            fp_prepared <= 0;
        end else if (fp_mem_success) begin
            fp_prepared <= 0;
            fp_word <= fp_final_word ? 3'd0 : fp_word + 3'd1;
            if (fp_word == 0 && !fp_final_word) slot_data[ring_first][31:0] <= mem_late_rdata;
            if (fp_word == 1) slot_data[ring_first][63:32] <= mem_late_rdata;
            if (fp_load_env && !fp_final_word)
                fp_env_read <= {fp_env_read[159:0], mem_late_rdata};
        end
        if (!reset && !redirect_valid && !scalar_active && movs_active) begin
            if (movs_send) begin
                slot[movs_tail].two <= movs_send_two;
                slot[movs_tail].address <= movs_source;
                slot_state[movs_tail] <= movs_send_early ? OP_SENT : OP_NEED;
            end
            if (movs_loaded) begin
                if (movs_loaded_all) slot_state[ring_first] <= OP_DONE;
                slot_early[ring_first] <= 0;
                operand_beat <= !movs_loaded_all;
                if (operand_beat) slot_data[ring_first][63:32] <= mem_rdata;
                else slot_data[ring_first] <= {mem_second_rdata,mem_rdata};
            end
            if (movs_store_split) begin
                slot[ring_first].two <= 0;
                slot[ring_first].address <= operand_next;
                slot_data[ring_first][31:0] <= operand_data[63:32];
            end
            if (movs_pop) ring_first <= ring_index(ring_first,2'd1);
            if (movs_state == MOVS_ENTER) operand_beat <= 0;
        end
        if (prepare_operand || (!wide_operand_active && fp_mem_success && !fp_final_word)) begin
            fp_latched_opcode <= opcode;
            fp_latched_modrm <= modrm;
            if (REGISTERED_FP_GEOMETRY) begin
                fp_latched_format <= fp_selected_format;
                fp_latched_qword_store <= fp_selected_qword_store;
            end
            fp_latched_length <= length;
            fp_latched_address <= live_fp_address;
            fp_latched_selector <= fp_operand_selector;
            fp_latched_ss <= fp_uses_ss;
        end
    end

    // Share pcp5_uv's scalar_a/b read ports with flat x87 ea_base/index (mutually exclusive).
    wire use_scalar_read = scalar_active && !scalar_x87_active;
    logic [31:0] shared_gpr_a, shared_gpr_b;
    assign scalar_a = shared_gpr_a;
    assign scalar_b = shared_gpr_b;
    assign base_value = shared_gpr_a;
    assign index_value = shared_gpr_b;

    pcp5_uv #(.REGISTERED_U_LENGTH(REGISTERED_U_LENGTH), .HELD_BY_OWNER(SCALAR_HOLDS_ISSUE)) integer_pipes (
        .clk, .reset, .pair_enable, .busy(uv_busy),
        .issue_hold(scalar_active || store_ax || movs_write_back || unfold),
        .scalar_gpr_we(scalar_gpr_we || store_ax || movs_write_back), .scalar_flags_we,
        .scalar_gpr_addr(movs_write_back ? movs_write_reg : store_ax ? 3'd0 : scalar_gpr_addr),
        .scalar_gpr_data(movs_write_back ? movs_write_data :
                         store_ax ? {base_value[31:16],fp_status} : scalar_gpr_data),
        .scalar_flags_data, .redirect_valid,
        // Entering the queue moves pc on. A fault on that operand puts it
        // back, as does discarding what entered behind a holding issue.
        .advance_external((fp_handshake && !scalar_x87_active) || movs_finish || queue_enter ||
                          operand_fault || (queue_flush && queue_busy) || unfold),
        .redirect_pc(redirect_valid ? redirect_pc : unfold ? unfold_pc : queue_flush && issue_valid ? issue_pc :
                     queue_flush || operand_fault ? operand_pc :
                     pc + 32'(head_step)), .pc, .commit_pc(uv_commit_pc), .insn_bytes,
        .insn_count(fp_head || movs_head || scalar_active || queue_busy ? 5'd0 : insn_count), .registered_u_length,
        .packet_finish(uv_finish), .packet_pair(uv_pair), .fetch_required(uv_fetch_required), .fetch_target_valid, .fetch_target, .mem_valid(uv_mem_valid), .mem_write(uv_mem_write),
        .mem_commit(uv_commit), .store_busy(mem_store_busy), .store_room(mem_store_room),
        .early_write(uv_early_write), .early_intent(uv_early_intent),
        .mem_write_intent(uv_write_intent),
        .mem_addr(uv_addr), .mem_wdata(uv_data), .mem_be(uv_be),
        .announce(uv_announce), .announce_write(uv_announce_write), .announce_write_intent(uv_announce_write_intent),
        .announce_void(uv_announce_void),
        .announce_base, .announce_addr(uv_announce_addr), .announce_be(uv_announce_be),
        .announce_pair(uv_announce_pair), .announce_second(uv_announce_second), .mem_second_wdata(uv_second_data),
        .mem_pair_done, .mem_second_rdata,
        .early_announce(uv_early),
        .early_dual(uv_early_dual), .early_addr(uv_early_addr), .early_be(uv_early_be),
        .early_second(uv_early_second), .early_hit(mem_early_hit), .early_pair(mem_early_pair),
        .early_void(mem_early_void),
        .mem_ready(mem_ready && !fp_head && !movs_active && !queue_busy), .mem_fault, .mem_rdata, .stopped(uv_stopped),
        .stop_reason(uv_reason), .retire_count(uv_count), .retire_pc0(uv_pc0), .retire_pc1(uv_pc1),
        .scalar_read_a(use_scalar_read ? scalar_read_a : base),
        .scalar_read_b(use_scalar_read ? scalar_read_b : sib[5:3]),
        .scalar_a(shared_gpr_a), .scalar_b(shared_gpr_b),
        .debug_reg, .debug_data, .ea_base_reg(3'd0), .ea_index_reg(3'd0),
        .ea_base_data(), .ea_index_data(),
        .string_source, .string_dest, .string_count, .eflags
    );

    // The unit decodes the older queued instruction, from registers, or
    // else the head. A queued load's operand is a registered copy of the
    // reply, so the same-clock answer never reaches the unit.
    // An announced store is requested on the next clock, with no boundary
    // between: an interrupt the front could take holds its admission, so it
    // announces nothing, and the announced store then keeps the unit busy.
    assign fp_busy = fp_unit_busy || queue_busy || store_announced;
    pcp5_fp #(.PREDECODED_FORMAT(REGISTERED_FP_GEOMETRY)) floats (
        .clk, .reset, .opcode(issue_valid ? issue_opcode : opcode), .modrm(issue_valid ? issue_modrm : modrm),
        .format_opcode(issue_valid ? issue_opcode : format_opcode),
        .format_modrm(issue_valid ? issue_modrm : format_modrm),
        .predecoded_format(issue_valid ? issue_format : fp_selected_format),
        .predecoded_qword_store(!issue_valid && fp_selected_qword_store),
        .mem_rdata(issue_valid ? issue_data[31:0] : fp_operand_low),
        .mem_upper(issue_valid ? {16'd0,issue_data[63:32]} : fp_operand_upper),
        .issue(fp_handshake || issue_queued), .head_waiting(fp_active && !queue_busy),
        .exchange(unit_exchange), .exchange_index(issue_valid ? issue_fxch_index : fxch_index), .exchange_ip,
        .register_issue((fp_request && !has_operand) || (issue_queued && !issue_memory)),
        .sequenced(scalar_x87_active),.step(scalar_x87.step),.step_real(scalar_x87.real_layout),
        .env_read({fp_env_read,mem_late_rdata}),.env_index(fp_word),
        .instruction_offset(issue_valid ? issue_pc : scalar_x87_active ? scalar_x87.ip : pc),
        .data_offset(issue_valid ? issue_address : fp_operand_address),
        .code_selector(fp_cs),.data_selector(issue_valid ? (issue_uses_ss ? fp_ss : fp_ds) : fp_operand_selector),
        .stack_top,.stack_valid,.queue_open,.issue_holds,
        .supported, .ready, .busy(fp_unit_busy), .mem_be(fp_be), .mem_extra_words(fp_extra_words), .mem_store(fp_write),
        .error_pending(fp_error_pending),.waits_for_error(fp_waits_for_error),
        .mem_env(fp_env), .mem_load_env(fp_load_env), .operand_span(fp_operand_span),
        .mem_wdata(fp_data), .mem_upper_wdata(fp_upper_data), .status(fp_status), .control_word(fp_control),
        .st0(fp_st0), .st0_valid(fp_st0_valid)
    );
`ifndef SYNTHESIS
    // An x87 transfer is never answered by the same-clock load response.
    always_ff @(posedge clk) begin
        // The pipes commit a store only while the request is theirs.
        assert (reset || !uv_commit || (!movs_active && !operand_request && !fp_head && !queue_busy));
        if (!reset && fp_mem_valid)
            assert (mem_ready == mem_late_ready && (!mem_ready || mem_rdata == mem_late_rdata));
    end
    // The stack check at the head admits only what the unit supports, and
    // nothing changes the masks or the stack under an occupied queue.
    always_ff @(posedge clk) if (!reset) begin
        assert (!issue_valid || queue_flush || (supported && queue_open));
        assert (!queue_busy || movs_active || (!uv_busy && !wide_operand_active));
        // A copy keeps its loads in the ring's slots, never in the queue's count.
        assert (!movs_active || (!ring_busy && !uv_busy && !wide_operand_active));
        assert (!movs_active || !(uv_early || x87_early || store_send || uv_commit || store_commit || fp_mem_valid));
        // The integer pipes never send while the queue or an x87 head owns the port.
        assert (!(uv_early && x87_early));
        // A forwarded load enters waiting, never as a head that requested.
        assert (!(queue_enter && head_forward && queue_unanswered));
        assert (!(uv_early && store_send));
        assert (!(x87_early && store_send));
        assert (!store_send || fp_geometry.complete);
        assert (!(bounded_x87 && fp_mem_valid) || fp_latched_span == SPAN_ENV || !fp_load_env);
        assert (!(bounded_x87 && fp_mem_valid) || (wide_operand_active && fp_operand_address == fp_latched_address));
        assert (reset || !packet_finish || movs_active || fp_candidate == fp_head);
        // The saved bytes are the ones the head still holds.
        assert (!fp_head || !fp_geometry.complete || (fp_geometry.opcode == fp_bytes[7:0] &&
                (fp_geometry.is_wait || fp_geometry.modrm == fp_bytes[15:8]) &&
                (!fp_geometry.has_sib || fp_geometry.sib == fp_bytes[23:16]) &&
                (!fp_geometry.has_operand || fp_geometry.base == (has_sib ? fp_bytes[18:16] : fp_bytes[10:8]))));
        // An announced store requests on the next clock and is committed or answered.
        assert (!store_announced || (fp_mem_valid && fp_write));
        // No early answer is due while the ring's request owns the reply.
        assert (!operand_request || early_due == 0);
        // A fallback request takes the port only with no early answer to come.
        assert (!(need_announce || handoff_announce) || early_due[EARLY_CLOCKS-2:0] == 0);
        assert (!(operand_valid && operand_memory && operand_two) || operand_next == operand_address + 32'd4);
        assert (!fold || fp_geometry.length inside {4'd2, 4'd3, 4'd4, 4'd6, 4'd7});
    end
`endif
endmodule

// First four bytes of an x87 head, plus independently limited fetch and code
// windows. The board saves this geometry with each candidate fetch tap.
module pcp5_fp_geometry (
    input wire [31:0] bytes,
    input wire [4:0] count, room,
    output pcp5_fp_geometry_pkg::geometry_t geometry
);
    // FLDCW and FNSTCW always access a word, including with 66h. At
    // exactly two bytes the prefix may still need a ModR/M. The full
    // ModR/M distinguishes these control words from the environment forms.
    wire [7:0] prefix_modrm = bytes[23:16];
    wire control_word_modrm = prefix_modrm[7:6] != 3 &&
                              (prefix_modrm[5:3] == 3'd5 || prefix_modrm[5:3] == 3'd7);
    wire cw_prefix = count >= 2 && room >= 2 && bytes[15:0] == 16'hd966 &&
                     (count == 2 || room == 2 || control_word_modrm);
    wire [7:0] modrm = cw_prefix ? bytes[23:16] : bytes[15:8];
    wire [7:0] sib = cw_prefix ? bytes[31:24] : bytes[23:16];
    wire is_wait = bytes[7:0] == 8'h9b;
    wire has_operand = !is_wait && modrm[7:6] != 3;
    wire has_sib = has_operand && modrm[2:0] == 4;
    wire [2:0] base = has_sib ? sib[2:0] : modrm[2:0];
    wire no_base = modrm[7:6] == 0 && base == 5;
    wire [2:0] displacement_bytes = !has_operand ? 3'd0 : no_base || modrm[7:6] == 2 ? 3'd4 :
                                    modrm[7:6] == 1 ? 3'd1 : 3'd0;
    wire [4:0] header = cw_prefix ? 5'd3 : 5'd2;
    wire [3:0] length = is_wait ? 4'd1 : header[3:0] + 4'(has_sib) + 4'(displacement_bytes);
    assign geometry.present = count != 0 && room != 0;
    assign geometry.x87_opcode = bytes[7:3] == 5'b11011 || is_wait || cw_prefix;
    assign geometry.cw_prefix = cw_prefix;
    assign geometry.complete = count >= {1'b0,length} && room >= {1'b0,length};
    assign geometry.is_wait = is_wait;
    assign geometry.has_operand = has_operand;
    assign geometry.has_sib = has_sib;
    assign geometry.no_base = no_base;
    assign geometry.opcode = cw_prefix ? bytes[15:8] : bytes[7:0];
    assign geometry.modrm = modrm;
    assign geometry.sib = sib;
    assign geometry.base = base;
    assign geometry.length = length;
    assign geometry.required = !is_wait && (count < header || room < header) ? header :
                               has_sib && (count == header || room == header) ? header + 5'd1 : {1'b0,length};
    assign geometry.displacement_bytes = displacement_bytes;
    // Use the raw bytes, matching the live format port before normalization.
    // A held 66 D9 control word still has the same default format as raw 66.
    assign geometry.memory_format = pcp5_fp_format_pkg::decode_format(bytes[7:0],bytes[15:8]);
    // Only the memory DF /7 store uses the qword integer range rules.
    // DF /5 is also INT64 but loads, and 66 D9 only admits control words.
    assign geometry.qword_integer_store = bytes[7:0] == 8'hdf &&
                                          bytes[15:14] != 3 && bytes[13:11] == 3'd7;
endmodule

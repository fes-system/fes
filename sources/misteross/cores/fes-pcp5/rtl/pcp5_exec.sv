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
    // packet_pair: the finishing integer packet is two instructions.
    // packet_fp: the head is an x87 instruction of packet_fp_length bytes.
    output logic packet_start, packet_finish, packet_pair, packet_fp, integer_busy, fp_owner,
    // string_busy: a REP MOVSD admission owns the data port and the three
    // string registers. string_partial: the head at pc is a REP MOVSD that
    // has moved elements and released the port without retiring.
    output logic string_busy, string_partial,
    output logic [3:0] packet_fp_length,
    output logic [4:0] fetch_required,
    output logic [31:0] pc, commit_pc,
    output logic mem_valid, mem_write,
    output logic [31:0] mem_addr, mem_wdata,
    output logic [3:0] mem_be,
    output logic [6:0] mem_span,
    // The integer transfer that the mem_* handshake requests from the next clock.
    output logic mem_announce, mem_announce_write,
    output logic [31:0] mem_announce_addr,
    output logic [3:0] mem_announce_be,
    input logic mem_ready, mem_fault,
    input logic [31:0] mem_rdata,
    // The response without the same-clock answer to an announced load.
    // x87 transfers are never announced and take this pair.
    input logic mem_late_ready,
    input logic [31:0] mem_late_rdata,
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
    output logic fp_mem_ss, fp_mem_valid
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
    wire [7:0] opcode = wide_operand_active ? fp_latched_opcode : fp_bytes[7:0];
    wire [7:0] modrm = wide_operand_active ? fp_latched_modrm : fp_bytes[15:8];
    // 66 D9 control-word forms use the default format with or without the
    // prefix. Decode the live format without waiting for the byte-count check.
    wire [7:0] format_opcode = wide_operand_active ? fp_latched_opcode : insn_bytes[7:0];
    wire [7:0] format_modrm = wide_operand_active ? fp_latched_modrm : insn_bytes[15:8];
    assign fp_selected_format = wide_operand_active ? fp_latched_format : fp_geometry.memory_format;
    wire fp_selected_qword_store = wide_operand_active ? fp_latched_qword_store : fp_geometry.qword_integer_store;
    wire [7:0] sib = fp_bytes[23:16];
    // Only a memory operand can reach the latched continuation state.
    wire is_wait = !wide_operand_active && fp_geometry.is_wait;
    // The integer execute stage drains before an x87 head reads the
    // register file or takes the memory port.
    wire fp_candidate = !scalar_active && !integer_busy && !movs_active && (wide_operand_active ||
                        (fp_geometry.present && fp_geometry.x87_opcode));
    // An already prepared or partially transferred operand still owns its
    // snapshot. An unclaimed packet may decode but may not prepare or issue.
    wire fp_admitted = !LATE_FP_ADMISSION || wide_operand_active || packet_admit;
    wire fp_head = fp_candidate && fp_admitted;
    wire has_operand = wide_operand_active || fp_geometry.has_operand;
    // On a continuation the address and segment are already latched. These
    // geometry fields only feed live effective-address generation.
    wire has_sib = fp_geometry.has_sib;
    wire [2:0] base = has_sib ? sib[2:0] : modrm[2:0];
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
    logic uv_stopped, uv_mem_valid, uv_mem_write, uv_finish, uv_pair, supported, ready, fp_write;
    logic [31:0] uv_addr, uv_data, fp_data;
    logic [47:0] fp_upper_data;
    logic [3:0] uv_be, fp_be;
    logic [2:0] fp_extra_words;
    logic fp_env, fp_load_env;
    logic [31:0] fp_low, fp_middle;
    logic [191:0] fp_env_read;
    wire fp_final_word = fp_word == fp_extra_words;
    wire [31:0] fp_operand_low = fp_word == 0 ? mem_late_rdata : fp_low;
    wire [47:0] fp_operand_upper = fp_word == 2 ? {mem_late_rdata[15:0],fp_middle} : {16'd0,mem_late_rdata};
    wire [31:0] fp_operand_address = wide_operand_active ? fp_latched_address : addr;
    wire fp_uses_ss = !no_base && (base == 4 || base == 5);
    wire [15:0] fp_operand_selector = wide_operand_active ? fp_latched_selector :
                                     fp_uses_ss ? fp_ss : fp_ds;
    // FLDENV loads the control word last. Its preceding words are held until
    // all seven reads succeed. FNSTENV emits the same image in address order.
    wire [2:0] fp_beat = fp_load_env ? 3'd6 - fp_word : fp_word;
    wire [31:0] fp_beat_addr = !wide_operand_active && !fp_load_env ? addr :
                              fp_operand_address + {27'd0,fp_beat,2'd0};
    wire [3:0] fp_beat_be = !fp_env && fp_word == 2 ? 4'h3 : fp_be;
    // The Pentium uses a qword and a separate upper word for m80real.
    // FNSTENV stores independent fields. Preflight FLDENV before its
    // reversed reads can wrap the effective offset on the first beat.
    // The wrapper consumes this registered range only for a bounded request.
    // FLDENV checks the complete image; FNSTENV checks individual fields.
    assign bounded_offset = fp_latched_span == SPAN_ENV ? fp_latched_address :
                           fp_latched_address + {27'd0, fp_word, 2'd0};
    assign bounded_size = fp_latched_span == SPAN_ENV ? 7'd28 :
                         fp_latched_span == SPAN_QWORD && fp_word == 0 ? 7'd8 :
                         fp_latched_span == SPAN_WORD || (fp_latched_span == SPAN_QWORD && fp_word == 2) ? 7'd2 : 7'd4;
    assign fp_mem_ss = wide_operand_active ? fp_latched_ss : fp_uses_ss;
    logic [1:0] uv_count, uv_reason;
    logic [4:0] uv_fetch_required;
    wire [4:0] fp_required = wide_operand_active ? {1'b0,fp_latched_length} : fp_geometry.required;
    assign fetch_required = fp_head ? fp_required : uv_fetch_required;
    logic [31:0] uv_pc0;
    logic fp_fault, fp_retired;
    logic [31:0] fp_retired_pc;
    wire complete_fp = fp_candidate && (wide_operand_active || fp_geometry.complete);
    wire fp_boundary = complete_fp && fp_admitted && !reset && !redirect_valid && !uv_stopped && !fp_fault;
    // WAIT tests MP and TS. ESC instructions test EM or TS.
    assign fp_unavailable = fp_boundary && !wide_operand_active &&
                            (is_wait ? fp_cr0[3] && fp_cr0[1] : fp_cr0[3] || fp_cr0[2]);
    wire fp_active = fp_boundary && !fp_unavailable;
    logic fp_waits_for_error;
    assign fp_error_wait = fp_active && !fp_busy && fp_waits_for_error;
    wire fp_request = fp_active && supported && ready;
    wire fp_wants_memory = fp_request && fp_be != 0;
    wire prepare_operand = bounded_x87 && !wide_operand_active && fp_wants_memory;
    wire fp_mem_success = fp_mem_valid && mem_late_ready && !mem_fault;
    wire fp_handshake = fp_request && (fp_be == 0 || (fp_mem_success && fp_final_word));
    // DF E0 reads EAX on the existing base port (ModR/M r/m=0). The
    // x87 unit drains older status updates before accepting FNSTSW AX.
    wire store_ax = fp_request && opcode == 8'hdf && modrm == 8'he0;
    assign stopped = uv_stopped || fp_fault || movs_fault || (fp_active && !supported && !fp_busy);
    assign stop_reason = uv_stopped ? uv_reason : fp_fault || movs_fault ? 2'd2 : stopped ? 2'd1 : 2'd0;

    // REP MOVSD (F3 A5) with DF clear. Once the integer pipes have drained,
    // one admission takes ESI, EDI and ECX into private copies and moves up
    // to 64 dwords, each an announced load and then an announced store, so
    // a resident in-line element costs two clocks. Elements are strictly
    // sequential: a load is requested only after the previous store is
    // acknowledged. Every exit first writes the three registers back, one a
    // clock, with completed elements only. The count reaching zero retires
    // the instruction. A full admission with elements left releases the
    // port with pc still at the prefix, so the head is admitted again
    // unless an interrupt or a changed byte takes that boundary first. A
    // memory fault stops there for the owner to deliver at this pc.
    typedef enum logic [2:0] {MOVS_IDLE, MOVS_ENTER, MOVS_LOAD, MOVS_STORE,
                              MOVS_SOURCE, MOVS_DEST, MOVS_COUNT} movs_state_t;
    typedef enum logic [1:0] {MOVS_RETIRE, MOVS_YIELD, MOVS_STOP} movs_exit_t;
    movs_state_t movs_state;
    movs_exit_t movs_exit;
    logic [31:0] movs_source, movs_dest, movs_left, movs_data;
    logic [5:0] movs_budget;
    logic [31:0] string_source, string_dest, string_count;
    wire movs_candidate = !scalar_active && !integer_busy && !wide_operand_active && string_admit &&
                          fcount >= 2 && insn_bytes[15:0] == 16'ha5f3 && !eflags[10] && !eflags[8];
    wire movs_start = !movs_active && movs_candidate && (!LATE_FP_ADMISSION || packet_admit) &&
                      !reset && !redirect_valid && !uv_stopped && !fp_fault && !movs_fault;
    // Decode never sees a head this unit may take.
    wire movs_head = movs_candidate || movs_active;
    wire movs_mem_valid = movs_state == MOVS_LOAD || movs_state == MOVS_STORE;
    wire movs_storing = movs_state == MOVS_STORE;
    wire movs_moved = movs_mem_valid && mem_ready && !mem_fault;
    wire movs_refused = movs_mem_valid && mem_ready && mem_fault;
    wire movs_more = movs_left != 1 && movs_budget != 0;
    // Each request is announced on the clock its predecessor completes.
    // The next source address is already in movs_source during a store.
    wire movs_announce = (movs_state == MOVS_ENTER && movs_left != 0) ||
                         (movs_moved && (!movs_storing || movs_more));
    wire movs_announce_write = movs_state == MOVS_LOAD;
    wire movs_write_back = movs_state inside {MOVS_SOURCE, MOVS_DEST, MOVS_COUNT};
    wire [2:0] movs_write_reg = movs_state == MOVS_SOURCE ? 3'd6 : movs_state == MOVS_DEST ? 3'd7 : 3'd1;
    wire [31:0] movs_write_data = movs_state == MOVS_SOURCE ? movs_source :
                                  movs_state == MOVS_DEST ? movs_dest : movs_left;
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
            if (uv_finish || fp_handshake) string_partial <= 0;
            case (movs_state)
                MOVS_IDLE: if (movs_start) begin
                    movs_state <= MOVS_ENTER;
                    movs_source <= string_source;
                    movs_dest <= string_dest;
                    movs_left <= string_count;
                    movs_budget <= '1;
                    string_partial <= 0;
                end
                MOVS_ENTER: movs_state <= movs_left == 0 ? MOVS_IDLE : MOVS_LOAD;
                MOVS_LOAD: if (movs_moved) begin
                    movs_data <= mem_rdata;
                    movs_source <= movs_source + 32'd4;
                    movs_state <= MOVS_STORE;
                end else if (movs_refused) begin
                    movs_exit <= MOVS_STOP;
                    movs_fault <= 1;
                    movs_state <= MOVS_SOURCE;
                end
                MOVS_STORE: if (movs_moved) begin
                    movs_dest <= movs_dest + 32'd4;
                    movs_left <= movs_left - 32'd1;
                    movs_budget <= movs_budget - 6'd1;
                    movs_exit <= movs_left == 1 ? MOVS_RETIRE : MOVS_YIELD;
                    movs_state <= movs_more ? MOVS_LOAD : MOVS_SOURCE;
                end else if (movs_refused) begin
                    // The element's load had already advanced the source.
                    movs_source <= movs_source - 32'd4;
                    movs_exit <= MOVS_STOP;
                    movs_fault <= 1;
                    movs_state <= MOVS_SOURCE;
                end
                MOVS_SOURCE: movs_state <= MOVS_DEST;
                MOVS_DEST: movs_state <= MOVS_COUNT;
                MOVS_COUNT: begin
                    movs_state <= MOVS_IDLE;
                    if (movs_exit == MOVS_YIELD) string_partial <= 1;
                end
                default: movs_state <= MOVS_IDLE;
            endcase
        end
    end

    assign fp_mem_valid = fp_wants_memory && (!bounded_x87 || wide_operand_active);
    assign mem_valid = movs_active ? movs_mem_valid : fp_head ? fp_mem_valid : uv_mem_valid;
    assign mem_write = movs_active ? movs_storing : fp_head ? fp_write : uv_mem_write;
    assign mem_addr = movs_active ? (movs_storing ? movs_dest : movs_source) : fp_head ? fp_beat_addr : uv_addr;
    assign mem_wdata = movs_active ? movs_data : !fp_head ? uv_data : fp_env ? fp_data :
                       fp_word == 2 ? {16'd0,fp_upper_data[47:32]} :
                       fp_word == 1 ? fp_upper_data[31:0] : fp_data;
    // A qword store preflights its two dwords together. FNSTENV writes
    // each field independently, as does the upper word of m80real.
    assign mem_span = fp_head && fp_write && !fp_env && fp_extra_words != 0 && fp_word == 0 ?
                      7'd8 : 7'd0;
    assign mem_be = movs_active ? 4'hf : fp_head ? fp_beat_be : uv_be;
    // The integer pipes are empty for the whole of a string admission, so
    // registered state alone selects its announcements.
    logic uv_announce, uv_announce_write;
    logic [31:0] uv_announce_addr;
    logic [3:0] uv_announce_be;
    assign mem_announce = movs_active ? movs_announce : uv_announce;
    assign mem_announce_write = movs_active ? movs_announce_write : uv_announce_write;
    assign mem_announce_addr = !movs_active ? uv_announce_addr : movs_announce_write ? movs_dest : movs_source;
    assign mem_announce_be = movs_active ? 4'hf : uv_announce_be;
    assign fp_owner = fp_head;
    assign packet_start = prepare_operand || (fp_mem_valid && !mem_late_ready);
    // A string admission claims nothing: it holds no fetched byte, and its
    // own stores may replace the head. Only its retirement moves the head.
    assign packet_finish = movs_active ? movs_finish :
                           fp_head ? fp_handshake || (fp_mem_valid && mem_late_ready && mem_fault) : uv_finish;
    assign packet_pair = !fp_head && !movs_active && uv_pair;
    assign packet_fp = fp_head || movs_active;
    assign packet_fp_length = movs_active ? 4'd2 : length;
    assign retire_count = fp_retired ? 2'd1 : uv_count;
    assign retire_pc0 = fp_retired ? fp_retired_pc : uv_pc0;

    always_ff @(posedge clk) begin
        fp_retired <= fp_handshake || movs_finish;
        if (fp_handshake || movs_finish) fp_retired_pc <= pc;
        if (reset || redirect_valid) begin
            fp_fault <= 0;
            fp_word <= 0;
            fp_prepared <= 0;
        end else if (prepare_operand) begin
            fp_prepared <= 1;
            case (fp_operand_span)
                7'd2: fp_latched_span <= SPAN_WORD;
                7'd8: fp_latched_span <= SPAN_QWORD;
                7'd28: fp_latched_span <= SPAN_ENV;
                default: fp_latched_span <= SPAN_DWORD;
            endcase
        end else if (fp_mem_valid && mem_late_ready && mem_fault) begin
            fp_fault <= 1;
            fp_word <= 0;
            fp_prepared <= 0;
        end else if (fp_mem_success) begin
            fp_prepared <= 0;
            fp_word <= fp_final_word ? 3'd0 : fp_word + 3'd1;
            if (fp_word == 0 && !fp_final_word) fp_low <= mem_late_rdata;
            if (fp_word == 1) fp_middle <= mem_late_rdata;
            if (fp_load_env && !fp_final_word)
                fp_env_read[{fp_beat-3'd1,5'd0}+:32] <= mem_late_rdata;
        end
        if (prepare_operand || (!wide_operand_active && fp_mem_success && !fp_final_word)) begin
            fp_latched_opcode <= opcode;
            fp_latched_modrm <= modrm;
            if (REGISTERED_FP_GEOMETRY) begin
                fp_latched_format <= fp_geometry.memory_format;
                fp_latched_qword_store <= fp_geometry.qword_integer_store;
            end
            fp_latched_length <= length;
            fp_latched_address <= addr;
            fp_latched_selector <= fp_operand_selector;
            fp_latched_ss <= fp_uses_ss;
        end
    end

    pcp5_uv #(.REGISTERED_U_LENGTH(REGISTERED_U_LENGTH), .HELD_BY_OWNER(SCALAR_HOLDS_ISSUE)) integer_pipes (
        .clk, .reset, .pair_enable, .busy(integer_busy),
        .issue_hold(scalar_active || store_ax || movs_write_back),
        .scalar_gpr_we(scalar_gpr_we || store_ax || movs_write_back), .scalar_flags_we,
        .scalar_gpr_addr(movs_write_back ? movs_write_reg : store_ax ? 3'd0 : scalar_gpr_addr),
        .scalar_gpr_data(movs_write_back ? movs_write_data :
                         store_ax ? {base_value[31:16],fp_status} : scalar_gpr_data),
        .scalar_flags_data, .redirect_valid, .advance_external(fp_handshake || movs_finish),
        .redirect_pc(redirect_valid ? redirect_pc : pc + 32'(movs_active ? 4'd2 : length)), .pc, .commit_pc, .insn_bytes,
        .insn_count(fp_head || movs_head || scalar_active ? 5'd0 : insn_count), .registered_u_length,
        .packet_finish(uv_finish), .packet_pair(uv_pair), .fetch_required(uv_fetch_required), .mem_valid(uv_mem_valid), .mem_write(uv_mem_write),
        .mem_addr(uv_addr), .mem_wdata(uv_data), .mem_be(uv_be),
        .announce(uv_announce), .announce_write(uv_announce_write),
        .announce_addr(uv_announce_addr), .announce_be(uv_announce_be),
        .mem_ready(mem_ready && !fp_head && !movs_active), .mem_fault, .mem_rdata, .stopped(uv_stopped),
        .stop_reason(uv_reason), .retire_count(uv_count), .retire_pc0(uv_pc0), .retire_pc1,
        .scalar_read_a, .scalar_read_b, .scalar_a, .scalar_b,
        .debug_reg, .debug_data, .ea_base_reg(base), .ea_index_reg(sib[5:3]),
        .ea_base_data(base_value), .ea_index_data(index_value),
        .string_source, .string_dest, .string_count, .eflags
    );

    pcp5_fp #(.PREDECODED_FORMAT(REGISTERED_FP_GEOMETRY)) floats (
        .clk, .reset, .opcode, .modrm, .format_opcode, .format_modrm,
        .predecoded_format(fp_selected_format),.predecoded_qword_store(fp_selected_qword_store),
        .mem_rdata(fp_operand_low), .mem_upper(fp_operand_upper), .issue(fp_handshake),
        .register_issue(fp_request && !has_operand),
        .env_read({fp_env_read,mem_late_rdata}),.env_index(fp_word),.instruction_offset(pc),.data_offset(fp_operand_address),
        .code_selector(fp_cs),.data_selector(fp_operand_selector),
        .supported, .ready, .busy(fp_busy), .mem_be(fp_be), .mem_extra_words(fp_extra_words), .mem_store(fp_write),
        .error_pending(fp_error_pending),.waits_for_error(fp_waits_for_error),
        .mem_env(fp_env), .mem_load_env(fp_load_env), .operand_span(fp_operand_span),
        .mem_wdata(fp_data), .mem_upper_wdata(fp_upper_data), .status(fp_status), .control_word(fp_control),
        .st0(fp_st0), .st0_valid(fp_st0_valid)
    );
`ifndef SYNTHESIS
    // An x87 transfer is never answered by the same-clock load response.
    always_ff @(posedge clk)
        if (!reset && fp_mem_valid)
            assert (mem_ready == mem_late_ready && (!mem_ready || mem_rdata == mem_late_rdata));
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

module fes_sh4 #(
    parameter logic [31:0] RESET_PC = 32'ha000_0000,
    parameter logic [15:0] RESET_CCR = 16'b0,
    parameter bit STOP_ON_RESET_EXCEPTION = 0,
    parameter bit ONE_HOT_STAGE = 0,
    parameter bit STREAM_WRAM_REFILL = 0
) (
`ifdef FES_DC_GAPC_DIAGNOSTIC
    output logic [6:0] trace_gapk_cpu_base,
    output logic trace_gapk_irq_take, trace_gapk_sleep_exit,
`endif
    input  logic        clk,
    input  logic        reset, manual_reset,
    input  logic        peripheral_restart_ready,
    output logic        peripheral_restart_pending, peripheral_restart,
    input  logic [15:0] irq_above_mask,
    input  logic [11:0] irq_event,
    input  logic        nmi,
    input  logic        nmi_while_blocked,
    input  logic        standby, standby_ready,
    output logic        sleeping, standby_wake,
    output logic        irq_ack, nmi_ack,
    output logic        mem_valid,
    output logic        mem_lock,
    output logic        mem_sq, mem_read_line,
    output logic [3:0]  mem_rmask,
    input  logic        mem_ready, mem_sq_ready,
    output logic [31:0] mem_addr,
    output logic        mem_io_page,
    output logic [3:0]  mem_wstrb,
    output logic [31:0] mem_wdata,
    input  logic        mem_rvalid, mem_r_last,
    input  logic [31:0] mem_rdata,
    output logic        retired,
`ifdef FES_DC_LEAN_TELEMETRY
    output logic [31:0] mvc_pc,
    output logic [1:0] mvc_gate,
    output logic [3:0] soul_cpu_sample,
    output logic [2:0] soul_cpu_detail,
`endif
    output logic [31:0] retired_pc,
    output logic [3:0]  fault,
    output logic [31:0] fault_pc
);
    typedef enum logic [5:0] {
        ISSUE, DECODE, EXECUTE, DATA_TRANSLATE, DATA_TLB_WAIT, DATA_REQ, DATA_WAIT,
        COMMIT, EXCEPTION, INTEGER_RESULT, MUL_PRODUCTS, MUL_SUM, MUL_RESULT,
        MAC_READ, MAC_LOW, MAC_HIGH, BYTE_MODIFY, SQ_ACCESS, SQ_WORD, SQ_SEND,
        FP_SECOND, FP_START, FP_WAIT, FP_RETIRE,
`ifdef FES_DC_NO_USER_BREAK
        FP_VECTOR_RHS, UBC_REG, ASLEEP, STOP
`else
        FP_VECTOR_RHS, UBC_REG, UBC_FINISH, ASLEEP, STOP
`endif
    } stage_t;
    typedef enum logic [1:0] {BUS_IDLE, BUS_SEND, BUS_REPLY} bus_state_t;
    typedef enum logic [5:0] {
        BAD, NOP, MOV, ADD, SUB, ADDC, SUBC, AND_OP, OR_OP, XOR_OP, NOT_OP,
        EQ, HS, GE, HI, GT, TST, SET_T, MOV_T, SHLL, SHLR, SHAR,
        JMP, CALL, BR, BSR, RETURN_OP, BT, BF, BTS, BFS, LOAD, STORE, MOVA, LDTLB, LDC,
        RTE, TRAPA, INTEGER, MULTIPLY, CLRMAC, LDS, STS, BRAF, BSRF, MAC, SLEEP, MEMORY_BYTE, TAS, OCBI, OCBWB, OCBP, MOVCA, PREF, FLOAT_OP, FLOAT_ARITH, FLOAT_VECTOR, FLOAT_TRIG
    } op_t;
    typedef enum logic [1:0] {BYTE, WORD, LONGWORD, QUADWORD} size_t;
    typedef enum logic [2:0] {CR_SR, CR_GBR, CR_VBR, CR_SSR, CR_SPC, CR_SGR, CR_DBR, CR_BANK} control_reg_t;
    typedef struct packed {
        logic literal_valid;
        logic from_r0;
        logic [6:0] control_select;
        logic [8:0] literal;
    } direct_b_decode_t;
    typedef struct packed {
        logic from_r0, fp_predecrement;
        logic [12:0] literal;
    } direct_offset_decode_t;
    localparam logic [3:0] ILLEGAL = 4'd1, SLOT_ILLEGAL = 4'd2,
                           FETCH_ALIGN = 4'd3, DATA_ALIGN = 4'd4, TLB_MISS = 4'd5, TLB_MULTIPLE = 4'd6,
                           TLB_PROTECT = 4'd7, TLB_INITIAL_WRITE = 4'd8,
                           ADDRESS_ERROR = 4'd9, TRAP = 4'd10,
                           FPU_DISABLED = 4'd11, SLOT_FPU_DISABLED = 4'd12, FPU_EXCEPTION = 4'd13;
`ifdef FES_DC_MMU_OFF
    localparam logic [3:0] MMU_REQUIRED = 4'd14;
`endif
    localparam logic [31:0] SR_MASK = 32'h7000_83f3;

    localparam int STAGE_COUNT = int'(STOP) + 1;
    localparam int STAGE_CAPTURE_BIT = ONE_HOT_STAGE ? STAGE_COUNT : 0;
    localparam int STAGE_DATA_WAIT_BIT = ONE_HOT_STAGE ? int'(DATA_WAIT) : 0;
    localparam int STAGE_BYTE_MODIFY_BIT = ONE_HOT_STAGE ? int'(BYTE_MODIFY) : 0;
    localparam int STAGE_COMMIT_BIT = ONE_HOT_STAGE ? int'(COMMIT) : 0;
    localparam int STAGE_SQ_WORD_BIT = ONE_HOT_STAGE ? int'(SQ_WORD) : 0;
    localparam int STAGE_SQ_SEND_BIT = ONE_HOT_STAGE ? int'(SQ_SEND) : 0;
    localparam int STAGE_FP_RETIRE_BIT = ONE_HOT_STAGE ? int'(FP_RETIRE) : 0;
    typedef logic [(ONE_HOT_STAGE ? STAGE_COUNT + 1 : $bits(stage_t))-1:0] stage_bits_t;
    stage_bits_t stage;

    // The board can use registered stage selects on the feedback and
    // write-enable paths. Both encodings advance on the same clock edge.
    function automatic stage_bits_t stage_code(input stage_t value);
        stage_bits_t code;
        code = ONE_HOT_STAGE ? stage_bits_t'(1) << value : stage_bits_t'(value);
        return code;
    endfunction

    function automatic logic in_stage(input stage_bits_t current, input stage_t value);
        return ONE_HOT_STAGE ? current[int'(value)] : current == stage_bits_t'(value);
    endfunction
    (* ramstyle = "M20K, no_rw_check" *) logic [31:0] gpr_storage [0:31];
    logic gpr_commit, gpr_write_base, gpr_write_dst;
    logic [4:0] gpr_read_index [0:1];
    logic [31:0] gpr_read_data [0:1];
    logic [31:0] r0_low, r0_high, r0_active, r15;
    logic [31:0] pc, pc_plus_two, pc_plus_four, pr, delay_target, delay_branch_pc, pre_slot_pr;
    logic [31:0] sr, ssr, spc, sgr, vbr, vector_pc;
    logic [23:0] vector_general, vector_tlb_miss, vector_interrupt;
    logic [1:0] vbr_carry_prefix;
    logic fetch_region_high, fetch_region_p4, fetch_region_operand_ram, fetch_region_wrap;
    logic fetch_region_mmu_allowed, fetch_region_uncached;
    logic [5:0] stepped_fetch_region;
    logic [31:0] gbr, dbr, mach, macl, sys_value, fpscr, fpul;
    logic [4:0] system_source;
    logic dec_fp_mem, dec_fp_pair, fp_mem, fp_pair, fp_second, fp_commit_register;
    logic fp_opcode, fp_instruction, fp_system, fp_format_error, fp_write_register, fp_write_fpul, fp_write_fpscr;
    logic fp_read_pair_q;
    logic [3:0] fp_decode_register, fp_lhs_register, fp_read_number, fp_write_number;
    logic [63:0] fp_read_value, fp_source, fp_result;
    logic [31:0] system_load_value, fp_system_value, fp_addend;
    logic [63:0] fp_lhs, fp_arith_lhs, fp_arith_value, fp_trig_value;
    logic fp_scalar_launch;
    logic fp_arith_done, fp_normal_operands, fp_trig_done;
    logic [5:0] fp_causes, fp_scalar_causes, fp_dot_causes;
    logic [5:0] fp_retire_causes;
    logic [1:0] fp_vector_lane;
    logic fp_matrix_upper;
    logic fp_vector_matrix, fp_dot_ready, fp_dot_done;
    logic fp_wait_arith, fp_wait_trig, fp_wait_dot, fp_check_ready;
    logic fp_direct_commit, fp_update_exceptions;
    logic [31:0] fp_dot_value, fp_vector_value [0:3];
    logic fp_matrix_op, fp_vector_offer;
    logic fp_vector_result_window;
    logic [31:0] fp_vector_lhs, fp_dot_high_value;
    logic [5:0] fp_dot_high_causes;
    logic [1:0] fp_matrix_term_sent, fp_matrix_first_done, fp_matrix_rows_done;
    logic fp_dot_low_offer, fp_dot_high_offer;
    logic fp_dot_low_ready, fp_dot_high_ready, fp_dot_low_done, fp_dot_high_done;
    logic [63:0] fp_write_value;
    logic [2:0] dec_fp_transfer, fp_transfer;
    logic fp_compare, fp_to_fpul, fp_completion_trap, fp_retire_trap;
    control_reg_t dec_control_reg, control_reg;
    logic dec_control_transfer, control_transfer, dec_control_write, control_write, control_from_register, writes_sr, load_gpr;
    logic [31:0] control_write_value;
    direct_b_decode_t direct_b_decode;
    direct_offset_decode_t direct_offset_decode;
    logic [63:0] product, mac_result;
    logic mac_second, mac_word, mac_addr_capture, mac_same_register;
    logic [31:0] mac_second_addr;
    logic [32:0] mac_low_sum, mac_high_sum, mac_addend_hi, mac_product_hi;
    logic mac_word_negative;
    logic mac_word_overflow, mac_long_overflow;
    logic dec_sys_load, sys_load;
    logic alu_recognized, alu_r0, alu_write;
    logic [31:0] alu_result;
    logic [3:0] alu_flag_mask, alu_flag_value;
    logic [11:0] expevt, retained_expevt, captured_expevt, intevt, exception_event;
    logic expevt_pending;
    logic nmi_previous, nmi_pending, nmi_edge, nmi_ready, irq_ready, take_interrupt, interrupt_pending;
    logic irq_unmasked, sleep_interrupt_pending;
    logic [7:0] tra;
    logic [3:0] exception_cause, fetch_issue_cause;
    logic fetch_issue_fault;
    logic exception_present, exception_tlb_multiple;
    logic take_exception, address_exception, privileged_op, is_store;
    logic execute_fpu_disabled, execute_illegal, execute_unaligned;
    logic mac_unaligned, translate_address_error, tlb_wait_active, tlb_address_error;
`ifdef FES_DC_NO_USER_BREAK
    logic exception_from_trap, exception_tlb_miss;
`else
    logic exception_from_trap, exception_from_debug, exception_tlb_miss;
`endif
    logic restart_pending, restart, core_reset;
    logic [31:0] fault_address;
    logic t, in_slot, supervisor, fetch_supervisor, bank_one, rte_slot, slot_wrote_pr;
    logic [15:0] ir;

    logic [3:0] n, m, dst_register, dec_write_base_reg;
    logic [3:0] fetched_a_register, a_register;
    logic fetched_a_from_gbr, a_from_gbr;
    logic [4:0] gpr_dst_index;
    // This is a decoded address, not a reset. Keep the two register banks'
    // complementary selects on the data path instead of inferring SCLR.
    (* altera_attribute = "-name ALLOW_SYNCH_CTRL_USAGE OFF" *)
    logic [4:0] gpr_base_index;
    logic dst_other_bank;
    op_t decoded, fp_opcode_tail, fp_decoded, op;
    size_t dec_size, size;
    logic dec_pre, dec_post, dec_pc_relative, pre, post, pc_relative;
    logic [31:0] dec_b, a, b, offset;
    logic [31:0] direct_b, direct_offset, decode_direct_offset, system_store_value;
    logic [7:0] offset_upper_with_carry;
    logic [4:0] decode_stride, base_update_delta;
    logic [31:0] mac_a_operand, mac_b_operand, mac_offset;
    logic offset_from_reg;
    logic b_from_other_bank, dec_b_is_direct, b_is_direct, dec_system_store, system_store;
    logic [2:0] decode_align_mask, decode_align_base, decode_pc_base;
    logic [1:0] pc_relative_lane;
    logic [4:0] pc_p4_low_page;
    logic [1:0] unused_pc_p4_lane_high;
    logic [2:0] unused_pc_p4_lane_low;
    logic pc_operand_bit3, pc_operand_page_carry;
    logic [7:0] pc_operand_page_next;
    logic [2:0] effective_array;
    logic [21:0] pc_p4_high;
    logic [1:0] pc_p4_page;
    logic [2:0] align_mask, align_base;
    logic align_register, align_nonregister;

    logic [31:0] value, target, effective_addr;
    logic [32:0] arithmetic;
    logic arith_subtract, arith_carry, unused_arith_low_bit;
    logic [31:0] arith_rhs;
    logic write_gpr, write_t, write_pr, control, delayed, taken, aligned;
    logic [31:0] wb_value, next_pc, link_value, writeback_base;
    logic [31:0] wb_common_value, wb_arith_value;
    logic wb_is_arith, wb_is_mova;
    logic wb_gpr, wb_t, wb_t_value, wb_pr, wb_base, start_slot;
    logic commit_next, issue_capture_next;
    logic wb_arith_t, wb_shift_left_t, wb_shift_right_t, wb_integer_t, wb_byte_t;
    logic [3:0] wb_cmp_equal, wb_cmp_greater, wb_test_zero;
    logic wb_cmp_lhs_negative, wb_cmp_rhs_negative, wb_cmp_unsigned_greater, wb_cmp_signed_greater;
`ifdef FES_DC_NO_USER_BREAK
    // This build keeps the user break registers and has no comparator,
    // probe wait or break exception.
    localparam logic ubc_enabled = 1'b0, ubc_wait = 1'b0, ubc_before = 1'b0, ubc_trap = 1'b0;
    localparam logic ubc_commit_hit = 1'b0, ubc_finish_access = 1'b0, exception_from_debug = 1'b0;
`else
    logic ubc_slot_eligible;
`endif
    typedef struct packed {
        logic high_address, store_queue, ram_area, mmu_allowed;
        logic cache_bypass, p1;
    } operand_region_t;

    logic [31:2] data_addr, translated_data_addr;
    operand_region_t effective_region, data_region;
    localparam logic [25:0] CCN_PAGE = 26'h3fc0000, UBC_PAGE = 26'h3fc8000;
    logic ccn_register_page, ubc_register_page, p4_low_carry;
    logic [1:0] effective_p4_page, mac_p4_page;
    logic [25:0] ccn_base, ccn_base_carry, ubc_base, ubc_base_carry;
    localparam logic [25:0] P4_BASE_PAGES [4] = '{CCN_PAGE, CCN_PAGE - 26'd1, UBC_PAGE, UBC_PAGE - 26'd1};
    logic [25:0] p4_displacement;
    logic [25:0] p4_prepared_base [4];
    logic [24:0] operand_low;
    logic [7:0] operand_high, operand_high_carry;
    logic [31:0] pc_operand_address;
    logic [13:2] data_index, dc_index, dc_lookup_index;
    logic data_va25, operand_ram, area7_access;
    logic [31:0] operand_virtual_addr;
    logic [7:0] bus_ic_index;
    logic cache_array, ic_array, cache_data_array, cache_assoc_addr, cache_assoc, ic_array_active, cache_array_barrier;
    logic ic_array_ready, ic_array_complete, data_wait_ic_array, data_wait_ubc;
    logic [31:0] ic_array_rdata;
    logic [31:0] data_wdata;
    logic [3:0] data_wstrb, operand_read_mask;
    logic byte_access, byte_writes, ordinary_store, cache_maintenance;
    logic data_store, longword_store, translated_area7;
    logic [1:0] cache_command;
    logic [7:0] byte_result;
    logic [31:0] load_word, load_value, local_read_value;
    logic [1:0] data_addr_lane;

    bus_state_t bus_state;
    logic bus_fetch, bus_sq;
    logic sq_region, sq_request, plain_prefetch, sqmd, qacr_register, sq_store;
    logic [2:0] qacr [0:1];
    logic [31:0] sq_words [0:15], sq_wdata;
    logic [28:5] sq_line_addr;
    logic sq_select;
    logic [2:0] sq_word_index;
    logic [31:0] fetch_pc, fetch_read_addr;
    logic fetch_read_line, bus_reply_last;
    logic [15:0] fetch_instruction;
    logic fetch_valid, fetch_consume, instruction_capture, serialize_fetch, fetch_read, fetch_read_ready, fetch_response;
    logic fetch_lookup, fetch_cacheable, fetch_flush, redirect, redirect_pending, store_accepted;
    logic data_ready, data_complete, data_bus_request, data_bus_ready, data_bus_response, data_bus_read_line;
    logic early_load;
    logic [31:0] prepared_word;
    logic data_request_accepted, data_reply_valid, sq_word_accepted;
    logic execute_memory, execute_fault, tlb_reply_fault;
    logic translation_immediate, ccn_access, data_pair_pending, byte_modify_pending;
    logic [31:0] data_read_word, data_bus_addr, data_bus_wdata;
    logic [3:0] data_bus_wstrb;

    logic mmu_ready, mmu_response, mmu_enabled, mmu_cacheable, mmu_request, mmu_required_store;
    logic [31:0] mmu_va, mmu_pa, mmu_reg_rdata, mmu_array_rdata;
    logic [3:0] mmu_fault, mmu_register_index;
    logic mmu_fault_free;
    logic mmu_array, mmu_array_write, mmu_register, ccn_status_register, mmu_reg_write, mmu_ldtlb, privilege_write;
    logic ccn_status_write;
    logic ccr_register, ccr_write, mmu_write_through, data_copyback, data_bus_writeback;
    logic ic_enable, oc_enable, p1_copyback, direct_write_through;
    logic ic_index_mode, oc_index_mode, oc_ram_mode;
    logic fetch_mapped, data_mapped, fetch_tlb_pending, fetch_tlb_valid;
    logic bad_fetch_region, bad_data_region, fetch_page_cacheable, data_cacheable;
    logic [31:0] physical_fetch_pc;

    // R8–R15 are shared. R0–R7 select the second bank only in privileged mode with RB set.
    function automatic logic [4:0] gpr_index(input logic [3:0] number, input logic bank);
        return bank && !number[3] ? {2'b10, number[2:0]} : {1'b0, number};
    endfunction

    assign supervisor = sr[30];
    assign dec_control_write = !fp_format_error && dec_control_transfer && (decoded inside {LDC, LOAD});
    // Number and opposite-bank intent are static instruction fields.
    // The physical bank itself is selected after any older instruction
    // has retired, at the existing DECODE edge.
    function automatic logic [4:0] write_destination(input logic [15:0] opcode);
        casez (opcode)
            16'h0??f, 16'h4??f: return {1'b0, opcode[7:4]};
            16'b0100_????_1???_1110, 16'b0100_????_1???_0111: return {2'b10, opcode[6:4]};
            16'h84??, 16'h85??, 16'hc4??, 16'hc5??, 16'hc6??, 16'hc7??,
            16'hc8??, 16'hc9??, 16'hca??, 16'hcb??: return 5'b0;
            default: return {1'b0, opcode[11:8]};
        endcase
    endfunction

    assign dec_write_base_reg = decoded == LOAD && !dec_sys_load && !dec_control_transfer ? m : n;
    assign t = sr[0];
    // RTE restores SR for executing its slot, but the fetch uses the old MD.
    assign fetch_supervisor = supervisor || rte_slot;

    // At COMMIT only a before-instruction breakpoint can block writeback.
    // The global UBC trap also handles after-instruction breaks at ISSUE.
    // An internally initiated restart drains in STOP, never during COMMIT.
    assign gpr_commit = !reset && in_stage(stage, COMMIT) && (sr[28] || !ubc_before);
    assign gpr_write_base = gpr_commit && wb_base;
    assign gpr_write_dst = gpr_commit && wb_gpr;
    assign gpr_read_index[0] = gpr_index(a_register, bank_one);
    // STC of a banked register uses the B port in place of its ordinary
    // operand. Only the instruction class is known ahead of DECODE. Use the
    // current SR bank after any preceding instruction has retired.
    assign gpr_read_index[1] = gpr_index({m[3] && !b_from_other_bank, m[2:0]}, bank_one ^ b_from_other_bank);
    assign r0_active = bank_one ? r0_high : r0_low;
    wire gpr_decode = !reset && in_stage(stage, DECODE);
    wire write_base_port = gpr_write_base && !(gpr_write_dst && gpr_dst_index == gpr_base_index);
    wire [4:0] gpr_addr_a = gpr_write_dst ? gpr_dst_index : gpr_read_index[0];
    wire [4:0] gpr_addr_b = write_base_port ? gpr_base_index : gpr_read_index[1];
    logic [31:0] gpr_a_q, gpr_gbr_q;
    logic gpr_use_gbr;
    // COMMIT writers borrow the two ports from DECODE. Never allow
    // both ports to write a common address; destination has priority.
    always @(posedge clk) begin
        if (gpr_write_dst)
            gpr_storage[gpr_addr_a] <= wb_value;
        else if (gpr_decode)
            gpr_a_q <= gpr_storage[gpr_addr_a];
    end
    always @(posedge clk) begin
        if (write_base_port)
            gpr_storage[gpr_addr_b] <= writeback_base;
        else if (gpr_decode)
            gpr_read_data[1] <= gpr_storage[gpr_addr_b];
    end
    always_ff @(posedge clk) begin
        if (gpr_decode) begin
            gpr_gbr_q <= gbr;
            gpr_use_gbr <= a_from_gbr;
        end
        if (gpr_write_dst && gpr_dst_index == 5'd0)
            r0_low <= wb_value;
        else if (write_base_port && gpr_base_index == 5'd0)
            r0_low <= writeback_base;
        if (gpr_write_dst && gpr_dst_index == 5'd16)
            r0_high <= wb_value;
        else if (write_base_port && gpr_base_index == 5'd16)
            r0_high <= writeback_base;
        if (gpr_write_dst && gpr_dst_index == 5'd15)
            r15 <= wb_value;
        else if (write_base_port && gpr_base_index == 5'd15)
            r15 <= writeback_base;
    end
    assign gpr_read_data[0] = gpr_use_gbr ? gpr_gbr_q : gpr_a_q;
    initial begin
        for (int i=0; i<32; ++i) gpr_storage[i]='0;
        r0_low='0;
        r0_high='0;
        r15='0;
    end


    // Simulation view for the architectural comparison and debug probes.
    // synthesis translate_off
    /* verilator lint_off UNUSEDSIGNAL */
    logic [31:0] gpr [0:15];
    /* verilator lint_on UNUSEDSIGNAL */
    for (genvar r = 0; r < 16; ++r) begin : active_view
        assign gpr[r] = gpr_storage[gpr_index(4'(r), bank_one)];
    end
    // synthesis translate_on

    fes_sh4_integer integer_extra (
        .clk, .capture(instruction_capture), .instruction(fetch_instruction), .recognized(alu_recognized), .use_r0(alu_r0),
        .execute(in_stage(stage, EXECUTE)),
        .lhs(a), .rhs(b), .flags({sr[9:8], sr[0]}),
        .result(alu_result), .write_gpr(alu_write), .flag_mask(alu_flag_mask), .flag_value(alu_flag_value)
    );

    fes_sh4_multiplier multiplier (
        .clk, .launch(in_stage(stage, MUL_PRODUCTS)), .sum_products(in_stage(stage, MUL_SUM)), .finish(in_stage(stage, MUL_RESULT)),
        .word_operands(ir[15:12] == 4'h2 || (op == MAC && mac_word)),
        .signed_operands(ir[3:0] == 4'hd || ir[3:0] == 4'hf),
        .lhs(op == MAC ? mac_a_operand : a), .rhs(op == MAC ? mac_b_operand : b), .product
    );

    assign mac_word = size == WORD;
    // A MAC's second operand always uses a GPR or its own first
    // postincrement. The generic B-source immediate mux cannot supply it.
    assign mac_second_addr = mac_same_register ? writeback_base : gpr_read_data[1];
    assign mac_addend_hi = sr[1] && !mac_word ? {{17{mach[15]}}, mach[15:0]} : {mach[31], mach};
    assign mac_product_hi = mac_word ? {33{product[31]}} : {product[63], product[63:32]};
    assign mac_long_overflow = mac_high_sum[32:15] != {18{mac_high_sum[32]}};

    // The MAC stages capture these sums without unrelated exception gates.
    // If the instruction is canceled, a new MAC overwrites both sums
    // before COMMIT can publish them.
    always_ff @(posedge clk) begin
        if (in_stage(stage, MAC_LOW))
            mac_low_sum <= {1'b0, macl} + {1'b0, product[31:0]};
        if (in_stage(stage, MAC_HIGH)) begin
            mac_high_sum <= mac_addend_hi + mac_product_hi + {32'b0, mac_low_sum[32]};
            // Resolve word saturation before the architectural COMMIT mux.
            mac_word_negative <= product[31];
            mac_word_overflow <= macl[31] == product[31] && mac_low_sum[31] != product[31];
        end
    end

    always_comb begin
        mac_result = {mac_high_sum[31:0], mac_low_sum[31:0]};
        if (sr[1]) begin
            if (mac_word) begin
                mac_result[63:32] = mach;
                if (mac_word_overflow) begin
                    mac_result[32] = 1'b1;
                    mac_result[31:0] = mac_word_negative ? 32'h8000_0000 : 32'h7fff_ffff;
                end
            end else begin
                mac_result[63:48] = mach[31:16];
                if (mac_long_overflow)
                    mac_result[47:0] = mac_high_sum[32] ? 48'h8000_0000_0000 : 48'h7fff_ffff_ffff;
            end
        end
    end

    assign n = ir[11:8];
    assign m = ir[7:4];
    assign a = gpr_read_data[0];
    assign b = b_is_direct ? direct_b : gpr_read_data[1];
    assign offset = offset_from_reg ? gpr_read_data[0] : direct_offset;

    assign sys_value = ({32{system_source[0]}} & mach) |
                       ({32{system_source[1]}} & macl) |
                       ({32{system_source[2]}} & fpul) |
                       ({32{system_source[3]}} & fpscr) |
                       ({32{system_source[4]}} & pr);

    function automatic control_reg_t decode_control_reg(input logic [11:0] opcode);
        case (opcode[7:4])
            0: return CR_SR;
            1: return CR_GBR;
            2: return CR_VBR;
            3: return (opcode[11:8] == 4'h0 && opcode[3:0] == 4'ha) ||
                      (opcode[11:8] == 4'h4 && opcode[3:0] == 4'h2) ? CR_SGR : CR_SSR;
            4: return CR_SPC;
            15: return opcode[3:0] inside {4'ha, 4'h6} ||
                       (opcode[11:8] == 4'h4 && opcode[3:0] == 4'h2) ? CR_DBR : CR_BANK;
            default: return CR_BANK;
        endcase
    endfunction

    function automatic direct_b_decode_t decode_direct_b(input logic [15:0] opcode);
        direct_b_decode_t result;
        result = '0;
        casez (opcode)
            16'h0008, 16'h0018: begin
                result.literal_valid = 1'b1;
                result.literal = {8'b0, opcode[4]};
            end
            16'he???, 16'h7???, 16'h88??: begin
                result.literal_valid = 1'b1;
                result.literal = {opcode[7], opcode[7:0]};
            end
            16'h0?c3, 16'hc0??, 16'hc1??, 16'hc2??, 16'hc4??, 16'hc5??, 16'hc6??,
            16'h80??, 16'h81??, 16'h84??, 16'h85??: result.from_r0 = 1'b1;
            16'h0?02, 16'h0?12, 16'h0?22, 16'h0?32, 16'h0?42, 16'h0?3a, 16'h0?fa,
            16'b0000_????_1???_0010,
            16'h4?03, 16'h4?13, 16'h4?23, 16'h4?33, 16'h4?43, 16'h4?32, 16'h4?f2,
            16'b0100_????_1???_0011: result.control_select = 7'b1 << decode_control_reg({opcode[15:12], opcode[7:0]});
            default: ;
        endcase
        return result;
    endfunction

    // Resolve fixed displacements and width-dependent integer predecrements
    // beside IR. R0 and FPSCR still supply their current values at DECODE.
    function automatic direct_offset_decode_t decode_offset(input logic [15:0] opcode);
        direct_offset_decode_t result;
        result = '0;
        casez (opcode)
            16'ha???, 16'hb???: result.literal = {opcode[11:0], 1'b0};
            16'h89??, 16'h8b??, 16'h8d??, 16'h8f??: result.literal = {{4{opcode[7]}}, opcode[7:0], 1'b0};
            16'h0??4, 16'h0??5, 16'h0??6, 16'h0??c, 16'h0??d, 16'h0??e,
            16'hcc??, 16'hcd??, 16'hce??, 16'hcf??, 16'hf??6, 16'hf??7: result.from_r0 = 1'b1;
            16'hc0??, 16'hc1??, 16'hc2??, 16'hc4??, 16'hc5??, 16'hc6??:
                result.literal = {5'b0, opcode[7:0]} << opcode[9:8];
            16'h1???, 16'h5???: result.literal = {7'b0, opcode[3:0], 2'b00};
            16'h80??, 16'h81??, 16'h84??, 16'h85??:
                result.literal = opcode[8] ? {8'b0, opcode[3:0], 1'b0} : {9'b0, opcode[3:0]};
            16'h9???: result.literal = {4'b0, opcode[7:0], 1'b0};
            16'hd???, 16'hc7??: result.literal = {3'b0, opcode[7:0], 2'b00};
            16'h4?03, 16'h4?13, 16'h4?23, 16'h4?33, 16'h4?43, 16'h4?32, 16'h4?f2,
            16'b0100_????_1???_0011, 16'h4?02, 16'h4?12, 16'h4?22, 16'h4?52, 16'h4?62:
                result.literal = -13'd4;
            16'h2??4: result.literal = -13'd1;
            16'h2??5: result.literal = -13'd2;
            16'h2??6: result.literal = -13'd4;
            16'hf??b: result.fp_predecrement = 1'b1;
            default: ;
        endcase
        return result;
    endfunction

    assign dec_control_reg = decode_control_reg({ir[15:12], ir[7:0]});
    // Decode the direct source beside the instruction word. Dynamic values
    // still come from the architectural registers on the DECODE edge.
    assign dec_b_is_direct = direct_b_decode.literal_valid || direct_b_decode.from_r0 ||
                             (|direct_b_decode.control_select) || alu_r0;
    assign dec_b = {{24{direct_b_decode.literal[8]}}, direct_b_decode.literal[7:0]} |
                   ({32{alu_r0}} & {24'b0, ir[7:0]}) |
                   ({32{direct_b_decode.from_r0}} & r0_active) |
                   ({32{direct_b_decode.control_select[CR_SR]}} & sr) |
                   ({32{direct_b_decode.control_select[CR_GBR]}} & gbr) |
                   ({32{direct_b_decode.control_select[CR_VBR]}} & vbr) |
                   ({32{direct_b_decode.control_select[CR_SSR]}} & ssr) |
                   ({32{direct_b_decode.control_select[CR_SPC]}} & spc) |
                   ({32{direct_b_decode.control_select[CR_SGR]}} & sgr) |
                   ({32{direct_b_decode.control_select[CR_DBR]}} & dbr);

    always_comb begin
        decoded = alu_recognized ? INTEGER : BAD;
        dec_sys_load = 1'b0;
        dec_fp_mem = 1'b0;
        dec_control_transfer = 1'b0;
        dec_size = BYTE;
        dec_pre = 1'b0;
        dec_post = 1'b0;
        dec_pc_relative = 1'b0;
        dec_system_store = 1'b0;

        casez (ir)
            16'h0009: decoded = NOP;
            16'h001b: decoded = SLEEP;
            16'h0008, 16'h0018: begin
                decoded = SET_T;
            end
            16'h000b: decoded = RETURN_OP;
            16'h0038: decoded = LDTLB;
            16'h4?0e, 16'h4?1e, 16'h4?2e, 16'h4?3e, 16'h4?4e, 16'h4?fa,
            16'b0100_????_1???_1110: begin
                decoded = LDC;
                dec_control_transfer = 1'b1;
            end
            16'h0?02, 16'h0?12, 16'h0?22, 16'h0?32, 16'h0?42, 16'h0?3a, 16'h0?fa,
            16'b0000_????_1???_0010: begin
                decoded = MOV;
                dec_control_transfer = 1'b1;
            end
            16'h4?07, 16'h4?17, 16'h4?27, 16'h4?37, 16'h4?47, 16'h4?f6,
            16'b0100_????_1???_0111: begin
                decoded = LOAD;
                dec_control_transfer = 1'b1;
                dec_size = LONGWORD;
                dec_post = 1'b1;
            end
            16'h4?03, 16'h4?13, 16'h4?23, 16'h4?33, 16'h4?43, 16'h4?32, 16'h4?f2,
            16'b0100_????_1???_0011: begin
                decoded = STORE;
                dec_control_transfer = 1'b1;
                dec_size = LONGWORD;
                dec_pre = 1'b1;
            end
            16'h002b: decoded = RTE;
            16'hc3??: decoded = TRAPA;
            16'h0?29: decoded = MOV_T;
            16'h0028: decoded = CLRMAC;
            16'h0??f, 16'h4??f: begin
                decoded = MAC;
                dec_size = ir[14] ? WORD : LONGWORD;
            end
            16'h3??5, 16'h3??d, 16'h0??7, 16'h2??e, 16'h2??f: decoded = MULTIPLY;
            16'h4?0a, 16'h4?1a, 16'h4?2a, 16'h4?5a, 16'h4?6a: decoded = LDS;
            16'h0?0a, 16'h0?1a, 16'h0?2a, 16'h0?5a, 16'h0?6a: decoded = STS;
            16'h4?06, 16'h4?16, 16'h4?26, 16'h4?56, 16'h4?66: begin
                decoded = LOAD;
                dec_size = LONGWORD;
                dec_post = 1'b1;
                dec_sys_load = 1'b1;
            end
            16'h4?02, 16'h4?12, 16'h4?22, 16'h4?52, 16'h4?62: begin
                decoded = STORE;
                dec_size = LONGWORD;
                dec_pre = 1'b1;
                dec_system_store = 1'b1;
            end

            16'hf??6, 16'hf??8, 16'hf??9: begin
                dec_fp_mem = 1'b1;
                dec_size = fpscr[20] ? QUADWORD : LONGWORD;
                dec_post = ir[3:0] == 4'h9;
            end
            16'hf??7, 16'hf??a, 16'hf??b: begin
                dec_fp_mem = 1'b1;
                dec_size = fpscr[20] ? QUADWORD : LONGWORD;
                dec_pre = ir[3:0] == 4'hb;
            end
            16'he???, 16'h7???: begin
                decoded = ir[15] ? MOV : ADD;
            end
            16'h6??3: decoded = MOV;
            16'h3??c: decoded = ADD;
            16'h3??8: decoded = SUB;
            16'h3??e: decoded = ADDC;
            16'h3??a: decoded = SUBC;
            16'h2??9: decoded = AND_OP;
            16'h2??b: decoded = OR_OP;
            16'h2??a: decoded = XOR_OP;
            16'h6??7: decoded = NOT_OP;
            16'h3??0: decoded = EQ;
            16'h3??2: decoded = HS;
            16'h3??3: decoded = GE;
            16'h3??6: decoded = HI;
            16'h3??7: decoded = GT;
            16'h2??8: decoded = TST;
            16'h88??: begin
                decoded = EQ;
            end
            16'h4?00, 16'h4?20: decoded = SHLL;
            16'h4?01: decoded = SHLR;
            16'h4?21: decoded = SHAR;

            16'h4?2b: decoded = JMP;
            16'h4?0b: decoded = CALL;
            16'h0?23: decoded = BRAF;
            16'h0?03: decoded = BSRF;
            16'ha???, 16'hb???: begin
                decoded = ir[12] ? BSR : BR;
            end
            16'h89??, 16'h8b??, 16'h8d??, 16'h8f??: begin
                case (ir[11:8])
                    4'h9: decoded = BT;
                    4'hb: decoded = BF;
                    4'hd: decoded = BTS;
                    default: decoded = BFS;
                endcase
            end

            16'h6??0, 16'h6??1, 16'h6??2, 16'h6??4, 16'h6??5, 16'h6??6: begin
                decoded = LOAD;
                dec_size = size_t'(ir[1:0]);
                dec_post = ir[2];
            end
            16'h2??0, 16'h2??1, 16'h2??2, 16'h2??4, 16'h2??5, 16'h2??6: begin
                decoded = STORE;
                dec_size = size_t'(ir[1:0]);
                dec_pre = ir[2];
            end
            16'h0??4, 16'h0??5, 16'h0??6, 16'h0??c, 16'h0??d, 16'h0??e: begin
                decoded = ir[3] ? LOAD : STORE;
                dec_size = size_t'(ir[1:0]);
            end
            16'h0?83: decoded = PREF;
            16'h0?93: decoded = OCBI;
            16'h0?a3: decoded = OCBP;
            16'h0?b3: decoded = OCBWB;
            16'h0?c3: begin
                decoded = MOVCA;
                dec_size = LONGWORD;
            end
            16'h4?1b: decoded = TAS;
            16'hcc??, 16'hcd??, 16'hce??, 16'hcf??: begin
                decoded = MEMORY_BYTE;
            end
            16'hc0??, 16'hc1??, 16'hc2??, 16'hc4??, 16'hc5??, 16'hc6??: begin
                decoded = ir[10] ? LOAD : STORE;
                dec_size = size_t'(ir[9:8]);
            end
            16'h1???, 16'h5???: begin
                decoded = ir[14] ? LOAD : STORE;
                dec_size = LONGWORD;
            end
            default: ;
        endcase

        // Byte and word displacement forms place the register in a different field.
        casez (ir)
            16'h80??, 16'h81??, 16'h84??, 16'h85??: begin
                decoded = ir[10] ? LOAD : STORE;
                dec_size = ir[8] ? WORD : BYTE;
            end
            16'h9???, 16'hd???, 16'hc7??: begin
                decoded = ir[15:12] == 4'hc ? MOVA : LOAD;
                dec_size = ir[15:12] == 4'h9 ? WORD : LONGWORD;
                dec_pc_relative = 1'b1;
            end
            default: ;
        endcase
        if (ir[15:12] == 4'hf)
            decoded = fp_decoded;
    end

    // Use one carry chain for all four operations. Complementing the
    // subtraction carry-out gives the borrow expected in T.
    assign arith_rhs = b ^ {32{arith_subtract}};
    assign {arithmetic, unused_arith_low_bit} =
        {1'b0, a, arith_carry} + {1'b0, arith_rhs, 1'b1};

    // Test the address modulo its access width without waiting on the
    // effective-address adder. These candidates serve the memory checks in
    // EXECUTE only. The dynamic offset of BRAF/BSRF is not a memory offset.
    // Subtracting the access width for predecrement cannot change alignment.
    assign decode_align_mask = (3'b001 << dec_size) - 3'd1;
    assign decode_align_base = -decode_direct_offset[2:0] & decode_align_mask;
    assign decode_pc_base = dec_size == WORD ? {~pc[2], pc[1:0]} : {~pc[2], 2'b00};
    assign aligned = align_register ? (gpr_read_data[0][2:0] & align_mask) == align_base : align_nonregister;

    // A predecrement offset is a whole access width, so it leaves the
    // alignment equation above unchanged modulo that width.
    assign decode_stride = 5'b00001 << dec_size;
    assign decode_direct_offset = direct_offset_decode.from_r0 ? r0_active :
                                  direct_offset_decode.fp_predecrement ? (fpscr[20] ? -32'd8 : -32'd4) :
                                  {{19{direct_offset_decode.literal[12]}}, direct_offset_decode.literal};

    function automatic operand_region_t classify_operand_region(input logic [7:2] page);
        operand_region_t region_bits;
        region_bits.high_address = page[7];
        region_bits.store_queue = page[7:2] == 6'b111000;
        region_bits.ram_area = page[7:2] == 6'b011111;
        region_bits.mmu_allowed = !page[7] || page[7:5] == 3'b110 || region_bits.store_queue;
        region_bits.cache_bypass = page[7:5] inside {3'b101, 3'b111};
        region_bits.p1 = page[7:5] == 3'b100;
        return region_bits;
    endfunction

    function automatic logic [1:0] classify_p4_page(input logic [25:0] page);
        return {page == CCN_PAGE, page == UBC_PAGE};
    endfunction

    // The dynamic BRAF/BSRF offset feeds only the branch target. Decode
    // both possible GPR regions in parallel with the low carry so the
    // carry selects flags, rather than selecting a page and then decoding it.
    assign operand_low = {1'b0, a[23:0]} + {1'b0, direct_offset[23:0]};
    assign operand_high = a[31:24] + direct_offset[31:24];
    assign operand_high_carry = a[31:24] + offset_upper_with_carry;
    assign pc_operand_address = {pc_plus_four[31:2], pc_relative_lane} + direct_offset;
    assign effective_addr = pc_relative ? pc_operand_address :
                            {operand_low[24] ? operand_high_carry : operand_high, operand_low[23:0]};
    assign effective_region = pc_relative ? classify_operand_region(pc_operand_address[31:26]) :
                              operand_low[24] ? classify_operand_region(operand_high_carry[7:2]) :
                                                classify_operand_region(operand_high[7:2]);

    // Check GPR register pages without the full effective address sum.
    // For K - displacement, each bit needs only its own XOR and the
    // comparison of the lower displacement prefix against K's constant
    // prefix. Prepare every borrow in parallel, not through an adder
    // chain between the offset decode and the P4 page comparison.
    assign p4_displacement = decode_direct_offset[31:6];
    for (genvar base_index = 0; base_index < 4; base_index++) begin : p4_bases
        localparam logic [25:0] PAGE = P4_BASE_PAGES[base_index];
        assign p4_prepared_base[base_index][0] = PAGE[0] ^ p4_displacement[0];
        for (genvar bit_index = 1; bit_index < 26; bit_index++) begin : result_bit
            wire borrow;
            if (&PAGE[bit_index - 1:0]) begin : all_ones
                assign borrow = 1'b0;
            end else if (!(|PAGE[bit_index - 1:0])) begin : all_zero
                assign borrow = |p4_displacement[bit_index - 1:0];
            end else begin : compare_prefix
                assign borrow = p4_displacement[bit_index - 1:0] > PAGE[bit_index - 1:0];
            end
            assign p4_prepared_base[base_index][bit_index] = PAGE[bit_index] ^ p4_displacement[bit_index] ^ borrow;
        end
    end

    assign p4_low_carry = ({1'b0, a[5:0]} + {1'b0, direct_offset[5:0]}) >= 7'd64;
    // PC-relative forms have at most ten displacement bits. Compare the
    // high part with both page prefixes in parallel with that short sum.
    // The full PC-relative address still uses its original adder.
    assign {pc_p4_low_page, unused_pc_p4_lane_high, pc_operand_bit3, unused_pc_p4_lane_low} =
        {1'b0, pc_plus_four[9:2], pc_relative_lane} + {1'b0, direct_offset[9:0]};
    assign pc_p4_high = pc_plus_four[31:10];
    assign pc_p4_page = {
        pc_p4_low_page[3:0] == CCN_PAGE[3:0] &&
            (pc_p4_low_page[4] ? pc_p4_high == CCN_PAGE[25:4] - 22'd1 : pc_p4_high == CCN_PAGE[25:4]),
        pc_p4_low_page[3:0] == UBC_PAGE[3:0] &&
            (pc_p4_low_page[4] ? pc_p4_high == UBC_PAGE[25:4] - 22'd1 : pc_p4_high == UBC_PAGE[25:4])
    };
    assign effective_p4_page = pc_relative ? pc_p4_page :
                               p4_low_carry ? {a[31:6] == ccn_base_carry, a[31:6] == ubc_base_carry} :
                                              {a[31:6] == ccn_base, a[31:6] == ubc_base};
    assign mac_p4_page = mac_same_register ? classify_p4_page(writeback_base[31:6]) :
                                              classify_p4_page(gpr_read_data[1][31:6]);

    always_comb begin
        value = 32'b0;
        target = pc_plus_four + offset;
        write_gpr = 1'b0;
        write_t = 1'b0;
        write_pr = 1'b0;
        control = 1'b0;
        delayed = 1'b0;
        taken = 1'b0;

        case (op)
            MOV, MOV_T, MOVA, STS,
            ADD, SUB, ADDC, SUBC, AND_OP, OR_OP, XOR_OP, NOT_OP, SHLL, SHLR, SHAR: begin
                write_gpr = 1'b1;
                case (op)
                    MOV: value = b;
                    MOV_T: value = {31'b0, t};
                    STS: value = sys_value;
                    MOVA: ;
                    ADD, SUB, ADDC, SUBC: write_t = op == ADDC || op == SUBC;
                    AND_OP: value = a & b;
                    OR_OP: value = a | b;
                    XOR_OP: value = a ^ b;
                    NOT_OP: value = ~b;
                    default: begin
                        value = op == SHLL ? {a[30:0], 1'b0} : {op == SHAR && a[31], a[31:1]};
                        write_t = 1'b1;
                    end
                endcase
            end
            EQ, HS, GE, HI, GT, TST, SET_T: write_t = 1'b1;
            JMP, CALL, RETURN_OP, BR, BSR, BRAF, BSRF, BT, BF, BTS, BFS, RTE: begin
                control = 1'b1;
                delayed = op != BT && op != BF;
                taken = (op == BT || op == BTS) ? t : (op == BF || op == BFS) ? !t : 1'b1;
                write_pr = op inside {CALL, BSR, BSRF};
                if (op == JMP || op == CALL)
                    target = a;
                if (op == RETURN_OP)
                    target = pr;
                if (op == RTE)
                    target = spc;
            end
            default: ;
        endcase
    end

    // Capture each byte comparison and the independent carry at EXECUTE.
    // COMMIT selects the T result using the held opcode and write permission.
    // The register-file outputs no longer feed a full-width compare followed
    // by the status writeback mux on the same edge.
    for (genvar lane = 0; lane < 4; ++lane) begin : compare_flags
        wire [7:0] lhs = a[lane*8+:8];
        wire [7:0] rhs = b[lane*8+:8];
        always_ff @(posedge clk) if (in_stage(stage, EXECUTE)) begin
            wb_cmp_equal[lane] <= lhs == rhs;
            wb_cmp_greater[lane] <= lhs > rhs;
            wb_test_zero[lane] <= (lhs & rhs) == 0;
        end
    end
    always_ff @(posedge clk) if (in_stage(stage, EXECUTE)) begin
        wb_arith_t <= arithmetic[32] ^ arith_subtract;
        wb_cmp_lhs_negative <= a[31];
        wb_cmp_rhs_negative <= b[31];
        wb_shift_left_t <= a[31];
        wb_shift_right_t <= a[0];
    end
    always_ff @(posedge clk) begin
        if (in_stage(stage, INTEGER_RESULT))
            wb_integer_t <= alu_flag_value[0];
        if (in_stage(stage, BYTE_MODIFY))
            wb_byte_t <= (op == TAS ? wb_value[7:0] : byte_result) == 0;
    end
    assign wb_cmp_unsigned_greater = wb_cmp_greater[3] ||
        (wb_cmp_equal[3] && wb_cmp_greater[2]) || (&wb_cmp_equal[3:2] && wb_cmp_greater[1]) ||
        (&wb_cmp_equal[3:1] && wb_cmp_greater[0]);
    assign wb_cmp_signed_greater = wb_cmp_lhs_negative != wb_cmp_rhs_negative ?
                                   !wb_cmp_lhs_negative : wb_cmp_unsigned_greater;
    always_comb begin
        case (op)
            ADDC, SUBC: wb_t_value = wb_arith_t;
            EQ: wb_t_value = &wb_cmp_equal;
            HS: wb_t_value = wb_cmp_unsigned_greater || (&wb_cmp_equal);
            GE: wb_t_value = wb_cmp_signed_greater || (&wb_cmp_equal);
            HI: wb_t_value = wb_cmp_unsigned_greater;
            GT: wb_t_value = wb_cmp_signed_greater;
            TST: wb_t_value = &wb_test_zero;
            SHLL: wb_t_value = wb_shift_left_t;
            SHLR, SHAR: wb_t_value = wb_shift_right_t;
            SET_T: wb_t_value = direct_b[0];
            INTEGER: wb_t_value = wb_integer_t;
            TAS, MEMORY_BYTE: wb_t_value = wb_byte_t;
            default: wb_t_value = 1'b0;
        endcase
    end

    // Keep opcode decode outside the address-array, MMU and control-register
    // paths. The original memory operation holds across retries and splits.
    always_ff @(posedge clk)
        if (in_stage(stage, EXECUTE)) begin
            data_store <= is_store;
            longword_store <= size == LONGWORD && is_store;
        end

    assign byte_access = op == TAS || op == MEMORY_BYTE;
    assign byte_writes = op == TAS || (op == MEMORY_BYTE && ir[9:8] != 0);
    assign ordinary_store = op == STORE || op == MOVCA;
    assign is_store = ordinary_store || byte_writes || op == OCBI;
    // Bit 1 writes back a dirty line. Bit 0 invalidates a hit.
    assign cache_command = op == OCBI ? 2'b01 : op == OCBWB ? 2'b10 : op == OCBP ? 2'b11 : 2'b00;
    assign cache_maintenance = cache_command != 0;
    assign operand_read_mask = size == BYTE ? 4'b0001 << data_addr_lane :
                               size == WORD ? 4'b0011 << data_addr_lane : 4'b1111;

    always_comb begin
        if (op == TAS)
            byte_result = wb_value[7:0] | 8'h80;
        else case (ir[9:8])
            0, 1: byte_result = wb_value[7:0] & ir[7:0];
            2: byte_result = wb_value[7:0] ^ ir[7:0];
            3: byte_result = wb_value[7:0] | ir[7:0];
        endcase
    end
    // The FPU sub-decode and the instruction's high nibble arrive from
    // the cache together. Capture only the sub-decode and apply the high
    // nibble at DECODE, after the instruction word has been registered.
    function automatic op_t decode_fp_tail(input logic [11:0] tail_bits);
        casez (tail_bits)
            12'h??6, 12'h??8, 12'h??9: return LOAD;
            12'h??7, 12'h??a, 12'h??b: return STORE;
            12'h??0, 12'h??1, 12'h??2, 12'h??3, 12'h??4, 12'h??5, 12'h??e,
            12'h?2d, 12'h?3d, 12'h?6d, 12'h?7d, 12'h?ad, 12'h?bd: return FLOAT_ARITH;
            12'h0fd, 12'h2fd, 12'h4fd, 12'h6fd,
            12'h8fd, 12'hafd, 12'hcfd, 12'hefd: return FLOAT_TRIG;
            12'h?ed, 12'h1fd, 12'h5fd, 12'h9fd, 12'hdfd: return FLOAT_VECTOR;
            12'h??c, 12'h?0d, 12'h?1d, 12'h?4d, 12'h?5d, 12'h?8d, 12'h?9d,
            12'h3fd, 12'hbfd: return FLOAT_OP;
            default: return BAD;
        endcase
    endfunction
    assign fp_decoded = ir[15:12] == 4'hf ? fp_opcode_tail : BAD;
    assign dec_fp_pair = fp_decoded == FLOAT_TRIG ? 1'b1 :
                         fp_decoded == FLOAT_ARITH ? fpscr[19] :
                         ir[3:0] == 4'hd ? (ir[7:4] inside {4'h4, 4'h5}) && fpscr[19] : fpscr[20];
    always_comb begin
        unique case (1'b1)
            in_stage(stage, FP_VECTOR_RHS): fp_read_number = fp_vector_matrix ? {fp_vector_lane, fp_matrix_upper, 1'b0} :
                                                                              {ir[9:8], 2'b10};
            in_stage(stage, FP_START): fp_read_number = {ir[11:10], !fp_vector_lane[1], 1'b0};
            in_stage(stage, EXECUTE): fp_read_number = fp_lhs_register;
            in_stage(stage, FP_WAIT): fp_read_number = n;
            in_stage(stage, DECODE): fp_read_number = fp_decode_register;
            default: fp_read_number = 4'b0;
        endcase
    end
    // These modes are consumed after decode, so their capture does not
    // need the shared exception and interrupt write-enable path.
    always_ff @(posedge clk) begin
        if (in_stage(stage, DECODE)) begin
            op <= fp_format_error ? BAD : decoded;
            fp_instruction <= fp_opcode;
            fp_pair <= dec_fp_pair;
            // Keep the opcode comparison off the registered FR read path.
            // A rejected vector decodes as BAD and must not force a pair.
            fp_read_pair_q <= dec_fp_pair || (!fp_format_error && decoded == FLOAT_VECTOR);
            fp_transfer <= dec_fp_transfer;
            fp_mem <= dec_fp_mem;
            fp_commit_register <= !fp_format_error &&
                ((decoded == LOAD && dec_fp_mem) || decoded == FLOAT_TRIG || decoded == FLOAT_VECTOR ||
                 (decoded == FLOAT_ARITH && !(dec_fp_transfer inside {3'd1, 3'd2, 3'd4, 3'd6})) ||
                 (decoded == FLOAT_OP && !(ir[3:0] == 4'hd && (ir[7:4] inside {4'h1, 4'hf}))));
        end
    end
    // DECODE registers FRm. EXECUTE delivers FRn (FR0 for FMAC)
    // directly to the arithmetic input registers. A rejected or held
    // EXECUTE must not leave the unit busy for the next instruction.
    // The unit starts only for legal arithmetic/FSCA opcodes. They
    // have no address, privilege or slot faults, so only SR.FD applies.
    assign fp_scalar_launch = in_stage(stage, EXECUTE) && !ubc_wait && !ubc_trap && !sr[15];
    assign fp_arith_lhs = (fp_transfer inside {3'd3, 3'd5}) ? {32'b0, fpul} : fp_read_value;
    always_ff @(posedge clk) begin
        if (in_stage(stage, DECODE) || in_stage(stage, FP_VECTOR_RHS))
            fp_source <= fp_read_value;
        // Each pair supplies two successive terms. The port is free
        // during the offer. Keep the current pair until all participating
        // rows accept its odd term, including an independently stalled row.
        if (in_stage(stage, EXECUTE) ||
            (in_stage(stage, FP_START) && fp_vector_lane[0] && fp_dot_ready))
            fp_lhs <= fp_read_value;
        // The old FMAC destination remains stable through FP_WAIT.
        // Capture it alongside classification of the two multiplicands.
        if (in_stage(stage, FP_WAIT) && fp_transfer == 7)
            fp_addend <= fp_read_value[31:0];
    end
    // The issuing stage knows which completion ends this instruction.
    always_ff @(posedge clk) begin
        if (in_stage(stage, EXECUTE)) begin
            fp_wait_arith <= op == FLOAT_ARITH;
            fp_wait_trig <= op == FLOAT_TRIG;
            fp_wait_dot <= op == FLOAT_VECTOR;
        end
    end
    assign fp_check_ready = (fp_wait_arith && fp_arith_done) ||
                            (fp_wait_trig && fp_trig_done) ||
                            (fp_wait_dot && fp_dot_done);

    // With all traps masked, only an unimplemented operation (cause E)
    // can stop scalar arithmetic. FSCA always reports just inexact.
    // Enabled traps and vector results still use a registered decision.
    assign fp_direct_commit = fpscr[11:7] == 0 &&
                              ((fp_wait_arith && fp_arith_done && !fp_scalar_causes[5]) ||
                               (fp_wait_trig && fp_trig_done));
    assign fp_update_exceptions =
        (in_stage(stage, FP_RETIRE) && (op == FLOAT_VECTOR || fp_retire_trap)) ||
        (in_stage(stage, COMMIT) && (op == FLOAT_ARITH || op == FLOAT_TRIG));

    // The sequencer still checks exceptions and authorizes retirement.
    // The result latch only needs to know which producer has supplied a value.
    always_ff @(posedge clk) begin
        unique case (1'b1)
            in_stage(stage, FP_WAIT): begin
                if (fp_wait_trig && fp_trig_done)
                    fp_result <= fp_trig_value;
                else if (fp_wait_arith && fp_arith_done)
                    fp_result <= fp_arith_value;
            end
            in_stage(stage, EXECUTE): if (op == FLOAT_OP) begin
                fp_result <= fp_source;
                if (ir[3:0] == 4'hd) begin
                    case (ir[7:4])
                        0: fp_result[31:0] <= fpul;
                        4: if (fp_pair) fp_result[63] <= !fp_source[63];
                           else fp_result[31] <= !fp_source[31];
                        5: if (fp_pair) fp_result[63] <= 1'b0;
                           else fp_result[31] <= 1'b0;
                        8: fp_result[31:0] <= 32'b0;
                        9: fp_result[31:0] <= 32'h3f80_0000;
                        default: ;
                    endcase
                end
            end
            in_stage(stage, DATA_REQ): if (op == LOAD && fp_mem) begin
                if (fp_pair && !fp_second)
                    fp_result[63:32] <= prepared_word;
                else
                    fp_result[31:0] <= prepared_word;
            end
            in_stage(stage, DATA_WAIT): if (op == LOAD && fp_mem && !data_wait_ubc &&
                                               (data_wait_ic_array ? ic_array_complete : data_complete)) begin
                // The lower address holds the even register of an FMOV pair.
                if (fp_pair && !fp_second)
                    fp_result[63:32] <= load_value;
                else
                    fp_result[31:0] <= load_value;
            end
            default: ;
        endcase
    end
    // Each worker returns its two rows in order. Either can finish
    // while the other worker is still accepting terms. Count results
    // independently of the input column and accumulate only valid flags.
    always_ff @(posedge clk) begin
        if (in_stage(stage, EXECUTE) && op == FLOAT_VECTOR) begin
            fp_vector_lane <= 0;
            fp_matrix_upper <= 0;
            fp_matrix_first_done <= 0;
            fp_matrix_rows_done <= 0;
            fp_retire_causes <= 0;
        end else if (fp_vector_result_window) begin
            if (fp_vector_offer && fp_dot_ready) begin
                fp_vector_lane <= fp_vector_lane + 2'd1;
                if (fp_vector_lane == 3)
                    fp_matrix_upper <= 1;
            end
            if (fp_dot_low_done) begin
                fp_vector_value[{fp_matrix_first_done[0], 1'b0}] <= fp_dot_value;
                fp_matrix_rows_done[0] <= fp_matrix_first_done[0];
                fp_matrix_first_done[0] <= 1;
            end
            if (fp_dot_high_done) begin
                fp_vector_value[{fp_matrix_first_done[1], 1'b1}] <= fp_dot_high_value;
                fp_matrix_rows_done[1] <= fp_matrix_first_done[1];
                fp_matrix_first_done[1] <= 1;
            end
            fp_retire_causes <= fp_causes;
        end else if (in_stage(stage, FP_WAIT))
            fp_retire_causes <= fp_causes;

        if (in_stage(stage, FP_WAIT))
            fp_retire_trap <= fp_causes[5] || |(fp_causes[4:0] & fpscr[11:7]) || fp_completion_trap;
    end
    assign fp_vector_matrix = ir[4];
    assign fp_matrix_op = op == FLOAT_VECTOR && fp_vector_matrix;
    assign fp_vector_lhs = fp_vector_lane[0] ? fp_lhs[31:0] : fp_lhs[63:32];

    // Ready from a finite and a special/denormal row can arrive on
    // different edges. A term advances only after both accept it once.
    assign fp_vector_offer = in_stage(stage, FP_START) && op == FLOAT_VECTOR;
    assign fp_vector_result_window = op == FLOAT_VECTOR &&
                                     (in_stage(stage, FP_START) || in_stage(stage, FP_VECTOR_RHS) ||
                                      in_stage(stage, FP_WAIT));
    assign fp_dot_low_offer = fp_vector_offer && (!fp_matrix_op || !fp_matrix_term_sent[0]);
    assign fp_dot_high_offer = fp_vector_offer && fp_matrix_op && !fp_matrix_term_sent[1];
    assign fp_dot_ready = fp_matrix_op ?
                          (fp_matrix_term_sent[0] || fp_dot_low_ready) &&
                          (fp_matrix_term_sent[1] || fp_dot_high_ready) : fp_dot_low_ready;
    assign fp_dot_done = fp_matrix_op ?
                         (fp_matrix_rows_done[0] || (fp_matrix_first_done[0] && fp_dot_low_done)) &&
                         (fp_matrix_rows_done[1] || (fp_matrix_first_done[1] && fp_dot_high_done)) : fp_dot_low_done;
    always_ff @(posedge clk) begin
        if (core_reset || !fp_vector_offer || fp_dot_ready)
            fp_matrix_term_sent <= 0;
        else if (fp_matrix_op)
            fp_matrix_term_sent <= fp_matrix_term_sent |
                                    {fp_dot_high_offer && fp_dot_high_ready, fp_dot_low_offer && fp_dot_low_ready};
    end
    assign fp_causes = op == FLOAT_TRIG ? 6'b1 :
                       op == FLOAT_VECTOR ? fp_retire_causes | (fp_dot_low_done ? fp_dot_causes : 6'b0) |
                                             (fp_dot_high_done ? fp_dot_high_causes : 6'b0) :
                       fp_scalar_causes;
    // Resolve every exception before publishing any row. Use the existing
    // pair port for FV[0:1], then FV[2:3] at commit. FIPR only writes FV[3].
    assign fp_write_number = op == FLOAT_VECTOR ?
                             {ir[11:10], fp_vector_matrix ? {in_stage(stage, COMMIT), 1'b0} : 2'b11} : n;
    assign fp_write_value = op != FLOAT_VECTOR ? fp_result :
                            !fp_vector_matrix ? {32'b0, fp_vector_value[0]} :
                            in_stage(stage, COMMIT) ? {fp_vector_value[2], fp_vector_value[3]} :
                                                      {fp_vector_value[0], fp_vector_value[1]};
    assign fp_system = (ir[7:4] inside {4'h5, 4'h6}) &&
                       ((ir[15:12] == 4'h0 && ir[3:0] == 4'ha) ||
                        (ir[15:12] == 4'h4 && (ir[3:0] inside {4'h2, 4'h6, 4'ha})));
    assign fp_opcode = (ir[15:12] == 4'hf && ir != 16'hfffd) || fp_system;
    always_comb begin
        case (ir[3:0])
            4: dec_fp_transfer = 3'd1; // FCMP/EQ
            5: dec_fp_transfer = 3'd2; // FCMP/GT
            14: dec_fp_transfer = 3'd7; // FMAC
            13: case (ir[7:4])
                2: dec_fp_transfer = 3'd3; // FLOAT
                3: dec_fp_transfer = 3'd4; // FTRC
                10: dec_fp_transfer = 3'd5; // FCNVSD
                11: dec_fp_transfer = 3'd6; // FCNVDS
                default: dec_fp_transfer = 0;
            endcase
            default: dec_fp_transfer = 0;
        endcase
    end
    assign fp_compare = op == FLOAT_ARITH && (fp_transfer inside {3'd1, 3'd2});
    assign fp_to_fpul = op == FLOAT_ARITH && (fp_transfer inside {3'd4, 3'd6});
    assign fp_completion_trap = (op == FLOAT_VECTOR && fp_vector_matrix && fpscr[11]) ||
                               ((fp_transfer == 7 || op == FLOAT_VECTOR) && (|fpscr[9:7])) ||
                               fp_normal_operands &&
                               ((fp_transfer == 3 || (fp_transfer == 0 && ir[3:0] == 4'hd)) ? fpscr[7] :
                                (fp_transfer inside {3'd0, 3'd6}) && (|fpscr[9:7]));
    assign fp_format_error = (fp_decoded == FLOAT_ARITH && (dec_fp_transfer inside {3'd5, 3'd6}) && !fpscr[19]) ||
                             (fpscr[19] &&
                              (fp_decoded inside {FLOAT_VECTOR, FLOAT_TRIG} ||
                               (fp_decoded == FLOAT_ARITH && (ir[7:0] == 8'h7d || dec_fp_transfer == 7 || n[0] || (ir[3:0] != 4'hd && m[0]))) ||
                               (fp_decoded == FLOAT_OP && ir[3:0] == 4'hd &&
                                ((ir[7:4] inside {4'h8, 4'h9, 4'hf}) ||
                                 ((ir[7:4] inside {4'h4, 4'h5}) && n[0])))));
    assign fp_write_register = (in_stage(stage, FP_RETIRE) && fp_matrix_op && !fp_retire_trap) ||
                               (in_stage(stage, COMMIT) && fp_commit_register);
    assign fp_write_fpul = in_stage(stage, COMMIT) && (fp_to_fpul || (op == FLOAT_OP && ir[7:0] == 8'h1d) ||
                           (fp_system && ir[7:4] == 4'h5 && ((op == LDS) || (op == LOAD && sys_load))));
    assign fp_write_fpscr = in_stage(stage, COMMIT) && fp_system && ir[7:4] == 4'h6 &&
                            ((op == LDS) || (op == LOAD && sys_load));
    // Both forms of LDS retire the source captured for that instruction.
    // LDS.L never selects the arithmetic or MOVA result. Keep those
    // general writeback selects off the path from CCN reads to system state.
    assign system_load_value = op == LDS ? a : wb_common_value;
    assign fp_system_value = fp_to_fpul ? fp_result[31:0] :
                             op == FLOAT_OP ? fp_source[31:0] : system_load_value;

    fes_sh4_fpu_regs fpu_regs (
        .clk, .reset(core_reset), .read_number(fp_read_number),
        .read_pair(in_stage(stage, DECODE) ? (dec_fp_pair || fp_decoded == FLOAT_VECTOR) :
                                               fp_read_pair_q), .read_value(fp_read_value),
        .read_other_bank(in_stage(stage, FP_VECTOR_RHS) && fp_vector_matrix),
        .write_register(fp_write_register), .write_number(fp_write_number), .write_pair(fp_pair || fp_matrix_op), .write_value(fp_write_value),
        .write_fpul(fp_write_fpul), .write_fpscr(fp_write_fpscr),
        .change_bank(in_stage(stage, COMMIT) && op == FLOAT_OP && ir == 16'hfbfd),
        .change_size(in_stage(stage, COMMIT) && op == FLOAT_OP && ir == 16'hf3fd),
        .update_exceptions(fp_update_exceptions), .causes(fp_retire_causes),
        .fpul_value(fp_system_value), .fpscr_value(system_load_value[21:0]), .fpul, .fpscr
    );

    fes_sh4_fp_arithmetic fp_arithmetic (
        .clk, .reset(core_reset), .start(fp_scalar_launch && op == FLOAT_ARITH), .wide(fp_pair), .subtract(ir[3:0] == 4'h1),
        .multiply(ir[3:0] == 4'h2), .divide(ir[3:0] == 4'h3), .square_root(ir[7:0] == 8'h6d),
        .reciprocal_root(ir[7:0] == 8'h7d), .transfer(fp_transfer),
        .toward_zero(fpscr[0]), .flush_denormals(fpscr[18]), .lhs(fp_arith_lhs), .rhs(fp_source), .addend(fp_addend),
        .done(fp_arith_done), .value(fp_arith_value), .causes(fp_scalar_causes), .normal_operands(fp_normal_operands)
    );

    fes_sh4_fp_dot_pair dot_pair (
        .clk, .reset(core_reset), .start({fp_dot_high_offer,fp_dot_low_offer}), .lane(fp_vector_lane),
        .toward_zero(fpscr[0]), .flush_denormals(fpscr[18]),
        .lhs({2{fp_vector_lhs}}),
        .rhs({fp_source[31:0], fp_matrix_op || !fp_vector_lane[0] ? fp_source[63:32] : fp_source[31:0]}),
        .ready({fp_dot_high_ready,fp_dot_low_ready}), .done({fp_dot_high_done,fp_dot_low_done}),
        .value({fp_dot_high_value,fp_dot_value}), .causes({fp_dot_high_causes,fp_dot_causes})
    );

    fes_sh4_fsca fp_trig (
        .clk, .reset(core_reset), .start(fp_scalar_launch && op == FLOAT_TRIG),
        .toward_zero(fpscr[0]), .angle(fpul[15:0]), .done(fp_trig_done), .value(fp_trig_value)
    );

    assign privileged_op = (op inside {LDTLB, RTE, SLEEP}) ||
                           (control_transfer && control_reg != CR_GBR);
    // Neither control-write source needs the arithmetic or MOVA result mux.
    assign control_write_value = control_from_register ? a : wb_common_value;
    assign writes_sr = control_write && control_reg == CR_SR;
    assign load_gpr = !fp_mem && !sys_load && (!control_transfer || control_reg == CR_BANK);

    function automatic logic [1:0] vector_prefix(input logic [13:0] middle);
        return {&middle, &middle[6:0]};
    endfunction

    function automatic logic [23:0] vector_offset(input logic [23:0] base,
                                                   input logic [2:0] delta,
                                                   input logic [1:0] prefix);
        logic [3:0] low;
        low = {1'b0, base[2:0]} + {1'b0, delta};
        return {base[23:17] + {6'b0, prefix[1] && low[3]},
                base[16:10] + {6'b0, prefix[0] && low[3]},
                base[9:3] + {6'b0, low[3]}, low[2:0]};
    endfunction

    // The exception entry edge already reads VBR. Its saved prefixes let
    // it select an offset without a full carry from the retiring load.
    assign vector_general = vector_offset(vbr[31:8], 3'd1, vbr_carry_prefix);
    assign vector_tlb_miss = vector_offset(vbr[31:8], 3'd4, vbr_carry_prefix);
    assign vector_interrupt = vector_offset(vbr[31:8], 3'd6, vbr_carry_prefix);

    // The address is a candidate until address_exception is asserted. Keep
    // validity out of the 32-bit address selection in the exception path.
    always_comb begin
        unique case (1'b1)
            in_stage(stage, EXECUTE): fault_address = effective_addr;
            in_stage(stage, MAC_READ): fault_address = mac_second_addr;
            in_stage(stage, DATA_TRANSLATE): fault_address = area7_access ? operand_virtual_addr : {data_addr, data_addr_lane};
            in_stage(stage, DATA_TLB_WAIT): fault_address = {data_addr, data_addr_lane};
            default: fault_address = pc;
        endcase
    end

    assign execute_fpu_disabled = fp_instruction && sr[15];
    assign execute_illegal = op == BAD || (!supervisor && privileged_op) ||
                             (in_slot && (control || pc_relative || writes_sr || op == TRAPA));
    assign execute_unaligned = (op == LOAD || op == MAC || is_store) && !aligned;
    assign mac_unaligned = !mac_second && (mac_second_addr[0] || (!mac_word && mac_second_addr[1]));
    assign translate_address_error = !plain_prefetch && (bad_data_region ||
        ((mmu_register || ccn_status_register || ccr_register || qacr_register || mmu_array || cache_array) && size != LONGWORD) ||
        (sq_region && (!sq_store && op != PREF || (!mmu_enabled && !supervisor && sqmd))));
    assign tlb_wait_active = mmu_response && !plain_prefetch;
    assign tlb_address_error = sq_region && mmu_fault_free && !supervisor && sqmd;
    assign execute_fault = execute_fpu_disabled || execute_illegal || execute_unaligned || op == TRAPA;
    assign tlb_reply_fault = tlb_wait_active &&
                             ((!cache_assoc && !mmu_fault_free) || mmu_fault == TLB_MULTIPLE || tlb_address_error);

    // A flush or exception entry needs only to know that a fault occurred.
    // Use the source predicates directly, in parallel with encoding and
    // prioritizing the reason used for EXPEVT or the stopped-core status.
    assign exception_present =
        (in_stage(stage, ISSUE) && fetch_issue_fault) ||
        (in_stage(stage, EXECUTE) && execute_fault) ||
        (in_stage(stage, FP_RETIRE) && fp_retire_trap) ||
        (in_stage(stage, MAC_READ) && mac_unaligned) ||
        (in_stage(stage, DATA_TRANSLATE) && translate_address_error) ||
        (in_stage(stage, DATA_TLB_WAIT) && tlb_reply_fault);
    assign exception_tlb_multiple = (in_stage(stage, ISSUE) && fetch_issue_cause == TLB_MULTIPLE) ||
                                   (in_stage(stage, DATA_TLB_WAIT) && tlb_wait_active && mmu_fault == TLB_MULTIPLE);
    assign exception_tlb_miss = (in_stage(stage, ISSUE) && fetch_issue_cause == TLB_MISS) ||
                               (in_stage(stage, DATA_TLB_WAIT) && tlb_wait_active &&
                                !cache_assoc && mmu_fault == TLB_MISS);

    // EXCEPTION consumes the candidate from its accepted entry edge. Keep
    // the late fault and debug authority in the sequencer, not the wide
    // address enable. Other stages never read this scratch register.
    always_ff @(posedge clk) begin
`ifndef FES_DC_NO_USER_BREAK
        if (ubc_trap)
            vector_pc <= ubc_dbr ? dbr : {vector_general, vbr[7:0]};
        else
`endif
            vector_pc <= {take_interrupt ? vector_interrupt :
                          exception_tlb_miss ? vector_tlb_miss : vector_general, vbr[7:0]};
    end

    always_comb begin
        exception_cause = 4'b0;
        address_exception = 1'b0;
        unique case (1'b1)
            in_stage(stage, ISSUE): begin
                exception_cause = fetch_issue_cause;
                address_exception = pc[0] || bad_fetch_region;
            end
            in_stage(stage, EXECUTE): begin
                if (execute_fpu_disabled)
                    exception_cause = in_slot ? SLOT_FPU_DISABLED : FPU_DISABLED;
                else if (execute_illegal)
                    exception_cause = in_slot ? SLOT_ILLEGAL : ILLEGAL;
                else if (execute_unaligned) begin
                    exception_cause = DATA_ALIGN;
                    address_exception = 1'b1;
                end else if (op == TRAPA)
                    exception_cause = TRAP;
            end
            in_stage(stage, FP_RETIRE): if (fp_retire_trap)
                exception_cause = FPU_EXCEPTION;
            in_stage(stage, MAC_READ): if (mac_unaligned) begin
                exception_cause = DATA_ALIGN;
                address_exception = 1'b1;
            end
            in_stage(stage, DATA_TRANSLATE): if (translate_address_error) begin
                exception_cause = ADDRESS_ERROR;
                address_exception = 1'b1;
            end
            in_stage(stage, DATA_TLB_WAIT): if (tlb_wait_active) begin
                exception_cause = cache_assoc && mmu_fault != TLB_MULTIPLE ? 4'b0 : mmu_fault;
                if (tlb_address_error) begin
                    exception_cause = ADDRESS_ERROR;
                    address_exception = 1'b1;
                end
            end
            default: ;
        endcase

        case (exception_cause)
            ILLEGAL:           exception_event = 12'h180;
            SLOT_ILLEGAL:      exception_event = 12'h1a0;
            FETCH_ALIGN:       exception_event = 12'h0e0;
            DATA_ALIGN,
            ADDRESS_ERROR:     exception_event = !in_stage(stage, ISSUE) && is_store ? 12'h100 : 12'h0e0;
            TLB_MISS:          exception_event = !in_stage(stage, ISSUE) && is_store ? 12'h060 : 12'h040;
            TLB_MULTIPLE:      exception_event = 12'h140;
            TLB_PROTECT:       exception_event = !in_stage(stage, ISSUE) && is_store ? 12'h0c0 : 12'h0a0;
            TLB_INITIAL_WRITE: exception_event = 12'h080;
            TRAP:              exception_event = 12'h160;
            FPU_DISABLED:      exception_event = 12'h800;
            SLOT_FPU_DISABLED: exception_event = 12'h820;
            FPU_EXCEPTION:     exception_event = 12'h120;
            default:           exception_event = 12'h000;
        endcase
    end

    assign take_exception = exception_present && !exception_tlb_multiple && !sr[28] && !rte_slot;

    // STOP suppresses new fetches while the accepted bus request drains.
    // A multiple hit also needs the SoC to finish its current DMA unit.
    assign restart = restart_pending && bus_state == BUS_IDLE &&
                     (!peripheral_restart_pending || peripheral_restart_ready);
    assign peripheral_restart = restart && peripheral_restart_pending;
    assign core_reset = reset || restart;

    // Only an accepted TLB multiple hit drains peripheral DMA before reset.
    // The core remains in STOP until that reset, so other exception types
    // cannot overwrite this pending bit. No ordinary fault drives its enable.
    always_ff @(posedge clk) begin
        if (core_reset)
            peripheral_restart_pending <= 1'b0;
        else if (!STOP_ON_RESET_EXCEPTION && exception_tlb_multiple && !ubc_wait && !ubc_trap && !take_interrupt)
            peripheral_restart_pending <= 1'b1;
    end

    // The one-hot sleep bit only enters at COMMIT and exits on a wake,
    // debug entry or reset. Keep it out of the general next-stage mux.
    if (ONE_HOT_STAGE) begin : local_sleep
        always_ff @(posedge clk) begin
            if (core_reset)
                sleeping <= 1'b0;
            else if (in_stage(stage, COMMIT) && !ubc_trap)
                sleeping <= op == SLEEP && !ubc_commit_hit;
            else if (sleeping && (take_interrupt || ubc_trap))
                sleeping <= 1'b0;
        end
    end else begin : encoded_sleep
        assign sleeping = in_stage(stage, ASLEEP);
    end

    // Acknowledge between instructions, after any delayed branch slot and
    // after an outstanding instruction translation has supplied its result.
    assign standby_wake = standby && interrupt_pending;
    assign nmi_edge = nmi && !nmi_previous;
    assign nmi_ready = (nmi_pending || nmi_edge) && (!sr[28] || nmi_while_blocked || sleeping);
    assign irq_unmasked = irq_above_mask[sr[7:4]];
    assign irq_ready = (!sr[28] || standby) && irq_unmasked;
    assign interrupt_pending = !in_slot && !fetch_tlb_pending && (nmi_ready || irq_ready);
    assign fetch_issue_cause = pc[0] ? FETCH_ALIGN : bad_fetch_region ? ADDRESS_ERROR :
                               fetch_tlb_pending && mmu_response ? mmu_fault : 4'b0;
    assign fetch_issue_fault = pc[0] || bad_fetch_region ||
                               (fetch_tlb_pending && mmu_response && !mmu_fault_free);
    // Sleep accepts a wake interrupt with BL set, while still applying IMASK.
    assign sleep_interrupt_pending = !in_slot && !fetch_tlb_pending && (nmi_ready || irq_unmasked);
    assign take_interrupt = !ubc_wait && !ubc_trap &&
                            ((sleeping && sleep_interrupt_pending && (!standby || standby_ready)) ||
                             (in_stage(stage, ISSUE) && interrupt_pending && !fetch_issue_fault));

    // These instructions serialize fetch at retirement. Decode them before
    // entering the execution and memory stages.
    always_ff @(posedge clk) begin
        if (in_stage(stage, DECODE)) begin
            casez (ir)
                16'h001b, 16'h0038, 16'h4?0e, 16'h4?07: serialize_fetch <= 1'b1;
                default: serialize_fetch <= 1'b0;
            endcase
        end
    end

    // At branch retirement the delay slot can already be in the fetch
    // buffer. Use its execution clocks to look up the saved successor
    // within the same direct, cacheable region. RTE changes privilege.
    wire prefetch_slot_target = in_stage(stage, COMMIT) && start_slot && op != RTE &&
        !fetch_mapped && fetch_cacheable && !delay_target[0] && delay_target[31:26] == fetch_pc[31:26];
    // Only the end of a delay slot or a taken BT/BF can redirect fetch.
    // BT/BF displacement -1 targets the existing successor.
    always_ff @(posedge clk) begin
        if (in_stage(stage, EXECUTE))
            redirect_pending <= in_slot ? delay_target != fetch_pc :
                                taken && !delayed && ir[7:0] != 8'hff;
    end
    assign redirect = in_stage(stage, COMMIT) && redirect_pending;
    assign privilege_write = in_stage(stage, COMMIT) && writes_sr;
    assign mmu_ldtlb = in_stage(stage, COMMIT) && op == LDTLB;
    // Hold only address classification with fetch_pc. Privilege and cache
    // controls must still be applied live when checking that address.
    function automatic logic [4:0] fetch_region(input logic [5:0] high_bits);
        return {high_bits[5], high_bits[5:3] == 3'b111, high_bits == 6'b011111,
                !high_bits[5] || high_bits[5:3] == 3'b110, high_bits[5:3] == 3'b101};
    endfunction
    // Save the region carry with the current fetch PC. Sequential fetch
    // uses this predicate instead of rechecking the whole low word.
    assign stepped_fetch_region = fetch_pc[31:26] + {5'b0, fetch_region_wrap};
    assign bad_fetch_region = (!fetch_supervisor && fetch_region_high) || fetch_region_p4 ||
                              (oc_enable && oc_ram_mode && fetch_region_operand_ram);
    assign sq_region = data_region.store_queue;
    assign plain_prefetch = op == PREF && !sq_region;
    assign sq_store = ordinary_store && (size inside {LONGWORD, QUADWORD});
    assign sq_request = in_stage(stage, SQ_SEND);
`ifdef FES_DC_GAPC_DIAGNOSTIC
gapc_cpu_roles gapc_roles (
    .core_reset,.commit(in_stage(stage,COMMIT) && !ubc_trap),
    .asleep(sleeping),
    .fp_pending(in_stage(stage,FP_WAIT) && !fp_check_ready && !ubc_trap),
    .sq_pending(in_stage(stage,SQ_SEND) && !sq_word_accepted &&
                (sq_line_addr[28:23] inside {6'h20,6'h24})),
    .cpu_bus_active(bus_state inside {BUS_SEND,BUS_REPLY}),.bus_fetch,.bus_sq,.mem_region(mem_addr[28:26]),
    .fetch_wait(in_stage(stage,ISSUE) && !fetch_valid && !ubc_wait && !ubc_trap &&
                !fetch_issue_fault && !interrupt_pending && !(fetch_mapped && !fetch_tlb_valid)),
    .take_interrupt,.nmi_ready,.raw_roles(trace_gapk_cpu_base),.irq_take(trace_gapk_irq_take),.sleep_exit(trace_gapk_sleep_exit)
);

`endif
    // SQ addresses have [31:29] clear and cannot select a local device.
    // Accept only on the shared bus edge with the external grant.
    assign sq_word_accepted = mem_valid && mem_sq_ready && bus_sq;

    // The SQ state authorizes consumption. Keep global exception and
    // request arbitration out of the scratch address capture. On an MMU
    // stall the final response edge replaces the earlier candidate.
    always_ff @(posedge clk) begin
        if (in_stage(stage, DATA_TRANSLATE))
            sq_line_addr <= {qacr[data_addr[5]], data_addr[25:5]};
        else if (in_stage(stage, DATA_TLB_WAIT))
            sq_line_addr <= mmu_pa[28:5];
    end
    assign mem_sq = bus_sq;
    assign bad_data_region = !supervisor && data_region.high_address && !sq_region && !area7_access;
`ifdef FES_DC_NO_USER_BREAK
    logic ubc_selected, ubc_rvalid;
    stage_bits_t access_commit_stage;
    logic [7:0] unused_active_asid;
    logic [31:0] ubc_rdata;
    assign access_commit_stage = stage_code(COMMIT);

    fes_sh7091_ubc ubc (
        .clk, .reset(reset || peripheral_restart), .power_reset(reset && !manual_reset),
        .request(in_stage(stage, UBC_REG)),
        .register_page(ubc_register_page), .asid_page(ccn_register_page),
        .register_offset(data_addr[5:2]), .rmask(operand_read_mask), .wstrb(data_wstrb), .wdata(data_wdata),
        .selected(ubc_selected), .rvalid(ubc_rvalid), .rdata(ubc_rdata)
    );
`else
    logic ubc_enabled, ubc_selected, ubc_rvalid, ubc_dbr;
    logic ubc_checked, ubc_probe_pc, ubc_probe_slot, ubc_slot_address, ubc_wait, ubc_before, ubc_after;
    logic ubc_pre_hit, ubc_commit_hit, ubc_trap, ubc_operand_valid, ubc_operand_write;
    logic ubc_operand_has_data, ubc_management, ubc_access, ubc_finish_access;
    logic [1:0] ubc_matches, ubc_pending_matches, ubc_retired_matches;
    logic [2:0] ubc_operand_size;
    stage_bits_t access_commit_stage;
    logic [7:0] ubc_asid;
    logic [31:0] ubc_rdata, ubc_operand_data;

    // Observe the architectural PC, never a speculative cache lookup.
    // Check a delayed branch's slot before the branch changes registers.
    assign ubc_probe_pc = ubc_enabled && in_stage(stage, ISSUE) && !ubc_checked && (in_slot || !ubc_after);
    // EXECUTE can only observe the slot. The enable remains on the
    // observation, not on the address and post-match selection.
    assign ubc_slot_address = in_stage(stage, EXECUTE);
    assign ubc_probe_slot = ubc_enabled && ubc_slot_address && ubc_slot_eligible && !ubc_checked;
    assign ubc_wait = ubc_probe_pc || ubc_probe_slot;
    assign ubc_management = cache_maintenance || op == PREF;
    assign ubc_access = (in_stage(stage, DATA_TRANSLATE) && ubc_management && !translate_address_error) ||
                        (in_stage(stage, DATA_WAIT) && data_complete && !data_wait_ic_array && !data_wait_ubc && !ubc_management);
    // Let the final operand comparison reach the pending register before
    // retirement. No architectural writes occur during that debug-only wait.
    assign ubc_finish_access = ubc_enabled && ubc_access;
    assign access_commit_stage = ubc_finish_access ? stage_code(UBC_FINISH) : stage_code(COMMIT);
    assign ubc_retired_matches = in_stage(stage, COMMIT) ? ubc_pending_matches : 2'b0;
    assign ubc_trap = !sr[28] && (ubc_before || (ubc_after && in_stage(stage, ISSUE) && !in_slot));

    fes_sh7091_ubc ubc (
        .clk, .reset(reset || peripheral_restart), .power_reset(reset && !manual_reset),
        .request(in_stage(stage, UBC_REG)),
        .register_page(ubc_register_page), .asid_page(ccn_register_page),
        .register_offset(data_addr[5:2]), .rmask(operand_read_mask), .wstrb(data_wstrb), .wdata(data_wdata),
        .selected(ubc_selected), .rvalid(ubc_rvalid), .rdata(ubc_rdata),
        .observed(ubc_wait || ubc_operand_valid), .allow_pre(!in_slot), .allow_post(!ubc_slot_address),
        .operand(ubc_operand_valid),
        .written(ubc_operand_valid && ubc_operand_write), .data_present(ubc_operand_has_data),
        .operand_size(ubc_operand_valid ? ubc_operand_size : 3'd2), .observed_asid(ubc_asid),
        .observed_address(ubc_operand_valid ? operand_virtual_addr : ubc_slot_address ? pc_plus_two : pc),
        .observed_data({2{ubc_operand_data}}), .retired_matches(ubc_retired_matches),
        .post_matches(ubc_matches), .enabled(ubc_enabled), .pre_break(ubc_pre_hit),
        .post_break(ubc_commit_hit), .debug_vector(ubc_dbr)
    );
`endif

    // Keep the original address for both the UBC and any address error
    // on a translated area-7 access. Its second DATA_TRANSLATE must not
    // overwrite the original with the decoded P4 address.
    always_ff @(posedge clk) begin
        if (in_stage(stage, DATA_TRANSLATE) && !area7_access)
            operand_virtual_addr <= {data_addr, data_addr_lane};
    end

`ifndef FES_DC_NO_USER_BREAK
    always_ff @(posedge clk) begin
        if (core_reset || in_stage(stage, EXCEPTION)) begin
            ubc_checked <= 0;
            ubc_before <= 0;
            ubc_after <= 0;
            ubc_operand_valid <= 0;
            ubc_pending_matches <= 0;
        end else begin
            if (ubc_wait)
                ubc_checked <= 1;
            else if (!in_stage(stage, ISSUE) || fetch_consume || take_interrupt || fetch_issue_fault)
                ubc_checked <= 0;
            ubc_before <= ubc_pre_hit;
            if (in_stage(stage, COMMIT))
                ubc_after <= ubc_after || ubc_commit_hit;
            if (ubc_trap || (ubc_after && in_stage(stage, ISSUE) && !in_slot))
                ubc_after <= 0;
            if (exception_present || take_interrupt || ubc_trap || in_stage(stage, COMMIT))
                ubc_pending_matches <= 0;
            else
                ubc_pending_matches <= ubc_pending_matches | ubc_matches;

            ubc_operand_valid <= ubc_finish_access;
            if (ubc_access) begin
                ubc_operand_size <= ubc_management ? 3'd3 : {1'b0, size} + 3'd1;
                ubc_operand_write <= op == OCBI || data_wstrb != 0;
                ubc_operand_has_data <= !ubc_management;
                ubc_operand_data <= data_wstrb != 0 ? data_wdata >> {data_addr_lane, 3'b000} : load_value;
            end
        end
    end
`endif

    assign fetch_mapped = mmu_enabled && fetch_region_mmu_allowed;
    assign data_mapped = mmu_enabled && !operand_ram && data_region.mmu_allowed;
    assign fetch_cacheable = ic_enable && (fetch_mapped ? fetch_page_cacheable : !fetch_region_uncached);
    assign fetch_lookup = !in_stage(stage, STOP) && !in_stage(stage, EXCEPTION) && !sleeping && !fetch_pc[0] && !bad_fetch_region && !ic_array_active &&
                          (fetch_mapped ? fetch_tlb_valid : fetch_cacheable || in_stage(stage, ISSUE));
    // A store is accepted only in BUS_SEND; a fetch response is valid
    // only in BUS_REPLY. Keep the late accepted-store decode out of
    // the refill RAM write strobe while preserving the general flush.
    logic fetch_refill_flush;
    assign fetch_refill_flush = redirect || mmu_reg_write || mmu_ldtlb || ccr_write || mmu_array_write || cache_array_barrier ||
                         privilege_write || exception_present || take_interrupt || ubc_trap ||
                         (in_stage(stage, COMMIT) && op == SLEEP) || in_stage(stage, EXCEPTION) || in_stage(stage, STOP);
    assign fetch_flush = fetch_refill_flush || store_accepted;
    // Only PREF can retire with the operand cache busy. In that case the
    // I-cache is already holding the independent FTRV. Even if an interrupt
    // prevents its issue, no subsequent instruction can pass the refill.
    assign fetch_consume = fetch_valid && !ubc_trap && !ubc_wait &&
        ((in_stage(stage, ISSUE) && data_ready && !fetch_issue_fault && !interrupt_pending) ||
         (in_stage(stage, COMMIT) && (data_ready || op == PREF) && !ubc_enabled &&
          !redirect && !serialize_fetch && !irq_ready && !nmi_ready));
    assign store_accepted = mem_valid && mem_ready && mem_wstrb != 0;

    assign mmu_register_index = data_addr[5:2];
    assign mmu_register = ccn_register_page &&
                          (mmu_register_index inside {4'd0, 4'd1, 4'd2, 4'd3, 4'd4, 4'd13});
    function automatic logic [2:0] classify_operand_array(input logic [7:0] page, input logic associative_selector);
        logic is_cache, is_mmu;
        is_cache = page inside {8'hf0, 8'hf1, 8'hf4, 8'hf5};
        is_mmu = page inside {8'hf2, 8'hf3, 8'hf6, 8'hf7};
        return {is_cache, is_cache && !page[0] && associative_selector, is_mmu};
    endfunction

    // Prepare page classes before selecting the upper address byte. A
    // PC-relative displacement carries beyond bit 23 only when the ten
    // low bits carry and the unchanged middle bits are all ones.
    assign pc_operand_page_carry = pc_p4_low_page[4] && (&pc_plus_four[23:10]);
    assign pc_operand_page_next = pc_plus_four[31:24] + 8'd1;
    assign effective_array = pc_relative ?
        (pc_operand_page_carry ? classify_operand_array(pc_operand_page_next, pc_operand_bit3) :
                                 classify_operand_array(pc_plus_four[31:24], pc_operand_bit3)) :
        (operand_low[24] ? classify_operand_array(operand_high_carry, operand_low[3]) :
                           classify_operand_array(operand_high, operand_low[3]));

    // The F0/F1 and F4/F5 array pages differ in bit 26. The address
    // and cache classification are captured together on every update.
    assign ic_array = cache_array && !data_addr[26];
    assign cache_data_array = data_addr[24];
    assign cache_assoc = cache_assoc_addr && data_store;
    assign ic_array_active = ic_array && (in_stage(stage, DATA_TRANSLATE) || in_stage(stage, DATA_TLB_WAIT) || in_stage(stage, DATA_REQ) || in_stage(stage, DATA_WAIT));
    assign cache_array_barrier = in_stage(stage, DATA_TRANSLATE) && ic_array && !plain_prefetch;
    assign mmu_array_write = in_stage(stage, DATA_TLB_WAIT) && mmu_response && mmu_array && is_store;
    assign qacr_register = ccn_register_page && data_addr[5:3] == 3'd7;
    assign operand_ram = oc_enable && oc_ram_mode && data_region.ram_area;
    assign ccr_register = ccn_register_page && mmu_register_index == 4'd7;
    assign ccr_write = in_stage(stage, DATA_TRANSLATE) && !bad_data_region && ccr_register &&
                       longword_store;
    assign ccn_status_register = ccn_register_page &&
                            (mmu_register_index inside {4'd8, 4'd9, 4'd10, 4'd12});
    // These disjoint P4 addresses cannot enter the cache, SQ or MMU paths.
    // Their only DATA_TRANSLATE blocks are an address/size fault or debug.
    assign ccn_status_write = in_stage(stage, DATA_TRANSLATE) && ccn_status_register &&
                              longword_store && !bad_data_region && !ubc_trap;
    assign mmu_reg_write = in_stage(stage, DATA_TRANSLATE) && !bad_data_region && mmu_register &&
                           longword_store;
`ifdef FES_DC_MMU_OFF
    assign mmu_required_store = mmu_reg_write && mmu_register_index == 4 && data_wdata[0];
`else
    assign mmu_required_store = 1'b0;
`endif
    assign mmu_request = (in_stage(stage, DATA_TRANSLATE) && !bad_data_region &&
                          ((mmu_array || (cache_assoc && mmu_enabled)) ? size == LONGWORD : data_mapped) &&
                          (!plain_prefetch || oc_enable) && (!sq_region || sq_store || op == PREF)) ||
                         (in_stage(stage, ISSUE) && fetch_mapped && !fetch_tlb_pending && !fetch_tlb_valid && !take_interrupt && !ubc_wait && !ubc_trap &&
                          !bad_fetch_region && !fetch_pc[0]);
    assign translated_area7 = mmu_pa[28:24] == 5'h1f && !mmu_cacheable;
    assign translated_data_addr = translated_area7 ? {3'b111, mmu_pa[28:2]} : mmu_pa[31:2];
    assign mmu_va = !in_stage(stage, DATA_TRANSLATE) ? fetch_pc :
                    cache_assoc ? {data_wdata[31:10], 10'b0} : {data_addr, data_addr_lane};

    fes_sh4_mmu mmu (
        .clk, .reset(core_reset), .preserve_fault(peripheral_restart && !reset), .request(mmu_request), .ready(mmu_ready),
        .instruction(in_stage(stage, ISSUE) || (in_stage(stage, DATA_TRANSLATE) && cache_assoc && ic_array)),
        .array_access(in_stage(stage, DATA_TRANSLATE) && mmu_array), .tag_probe(in_stage(stage, DATA_TRANSLATE) && cache_assoc),
        .write(in_stage(stage, DATA_TRANSLATE) && data_store),
        .quiet(in_stage(stage, DATA_TRANSLATE) && (plain_prefetch || cache_assoc)), .sqmd,
        .supervisor(in_stage(stage, ISSUE) ? fetch_supervisor : supervisor),
        .address_exception, .fault_address, .virtual_addr(mmu_va), .response(mmu_response), .physical_addr(mmu_pa),
        .cacheable(mmu_cacheable), .write_through(mmu_write_through), .fault(mmu_fault),
        .fault_free(mmu_fault_free), .enabled(mmu_enabled),
        .reg_select(mmu_register_index), .reg_write(mmu_reg_write), .reg_wdata(data_wdata),
`ifdef FES_DC_NO_USER_BREAK
        .active_asid(unused_active_asid), .reg_rdata(mmu_reg_rdata), .array_rdata(mmu_array_rdata), .ldtlb(mmu_ldtlb)
`else
        .active_asid(ubc_asid), .reg_rdata(mmu_reg_rdata), .array_rdata(mmu_array_rdata), .ldtlb(mmu_ldtlb)
`endif
    );

    fes_sh4_icache #(.STREAM_WRAM_REFILL(STREAM_WRAM_REFILL)) icache (
        .clk, .reset(core_reset), .flush(fetch_flush), .refill_flush(fetch_refill_flush),
        .invalidate_all(ccr_write && data_wdata[11]),
        .invalidate(store_accepted), .invalidate_index(bus_ic_index),
        .lookup(fetch_lookup), .lookup_pc(fetch_mapped ? physical_fetch_pc : fetch_pc), .lookup_index({ic_index_mode ? fetch_pc[25] : fetch_pc[12], fetch_pc[11:5]}),
        .array_request(in_stage(stage, DATA_REQ) && ic_array), .array_data(cache_data_array),
        .array_assoc(cache_assoc), .array_write(is_store), .array_address(data_index[12:2]),
        .array_wdata(data_wdata), .array_ready(ic_array_ready), .array_complete(ic_array_complete),
        .array_rdata(ic_array_rdata), .cacheable(fetch_cacheable),
        .instruction_valid(fetch_valid), .instruction(fetch_instruction),
        .a_register(fetched_a_register), .a_from_gbr(fetched_a_from_gbr), .consume(fetch_consume),
        .read_valid(fetch_read), .read_line(fetch_read_line), .read_addr(fetch_read_addr), .read_ready(fetch_read_ready),
        .response_valid(fetch_response), .response_last(bus_reply_last), .response_data(mem_rdata)
    );

    // Prepare the operand RAMs before DATA_REQ. RAM mode splits the
    // cache and RAM halves at index bit 12. A paired FP transfer
    // changes only the word select for its second request.
    assign dc_lookup_index = in_stage(stage, DATA_TRANSLATE) ?
        (cache_array ? data_index :
         {oc_index_mode ? data_va25 : data_index[13],
          oc_ram_mode && oc_enable ? operand_ram : data_index[12], data_index[11:2]}) :
        {dc_index[13:3], dc_index[2] || in_stage(stage, FP_SECOND)};
    fes_sh4_dcache #(.STREAM_WRAM_REFILL(STREAM_WRAM_REFILL)) dcache (
        .clk, .reset(core_reset), .invalidate_all(ccr_write && data_wdata[3]), .request(in_stage(stage, DATA_REQ) && !ic_array), .ready(data_ready),
        .allow_early_load(op == LOAD && !ubc_enabled && !sys_load && !control_transfer &&
                          (size == LONGWORD || fp_mem)),
        .early_load, .prepared_word,
        .prepare(in_stage(stage, DATA_TRANSLATE) || in_stage(stage, FP_SECOND) ||
                 (in_stage(stage, DATA_TLB_WAIT) && mmu_response)),
        .address(data_addr), .index(dc_lookup_index),
        .array_access(cache_array || operand_ram), .array_data(cache_data_array || operand_ram), .array_assoc(cache_assoc), .address_cacheable(data_cacheable), .address_copyback(data_copyback),
        .purge_before_read(op == TAS), .maintenance(cache_command), .allocate_without_read(op == MOVCA),
        .wstrb(data_wstrb), .wdata(data_wdata),
        .complete(data_complete), .rdata(data_read_word),
        .bus_request(data_bus_request), .bus_writeback(data_bus_writeback), .bus_read_line(data_bus_read_line), .bus_ready(data_bus_ready),
        .bus_address(data_bus_addr), .bus_wstrb(data_bus_wstrb), .bus_wdata(data_bus_wdata),
        .bus_response(data_bus_response), .bus_r_last(mem_r_last), .bus_rdata(mem_rdata)
    );

    // Data gets priority between requests. A read retains its owner through
    // the terminal reply, even if a redirect has abandoned the instruction.
    assign bus_reply_last = !mem_read_line || mem_r_last;
    assign mem_valid = !reset && bus_state == BUS_SEND;
    assign data_bus_ready = mem_valid && mem_ready && !bus_fetch && !bus_sq;
    assign data_bus_response = bus_state == BUS_REPLY && mem_rvalid && !bus_fetch && !bus_sq;
    assign fetch_read_ready = bus_state == BUS_IDLE && !data_bus_request && !(in_stage(stage, SQ_WORD) || in_stage(stage, SQ_SEND)) && !mem_lock;
    assign fetch_response = bus_state == BUS_REPLY && mem_rvalid && bus_fetch;
    assign load_word = data_read_word >> {data_addr_lane, 3'b000};
    always_comb begin
        case (mmu_register_index)
            8: local_read_value = {22'b0, tra, 2'b00};
            9: local_read_value = {20'b0, expevt};
            10: local_read_value = {20'b0, intevt};
            12: local_read_value = 32'h0402_05c1; // SH7091 processor version (PVR).
            default: local_read_value = mmu_reg_rdata;
        endcase
        if (!ccn_status_register)
            local_read_value = mmu_reg_rdata;
    end

    always_comb begin
        case (size)
            BYTE: load_value = {{24{load_word[7]}}, load_word[7:0]};
            WORD: load_value = {{16{load_word[15]}}, load_word[15:0]};
            default: load_value = load_word;
        endcase
    end

    // All SH7091 peripheral pages have an FF prefix and bits 17:12 clear.
    // Capture that common decode with the address, including on retries.
    // Sample the selected payload before BUS_SEND, independently of fetch
    // cancellation. Only the sequencer may publish the candidate, and both
    // a pending request and an unused locked payload remain stable.
    always_ff @(posedge clk) begin
        if (bus_state == BUS_IDLE && !core_reset && (!mem_lock || sq_request || data_bus_request)) begin
            mem_read_line <= !sq_request && (data_bus_request ? data_bus_read_line : fetch_read_line);
            if (sq_request) begin
                mem_addr <= {3'b0, sq_line_addr, sq_word_index, 2'b00};
                mem_io_page <= 1'b0;
                bus_ic_index <= {ic_index_mode ? sq_line_addr[25] : sq_line_addr[12], sq_line_addr[11:5]};
                mem_wstrb <= 4'b1111;
                mem_wdata <= sq_wdata;
            end else if (data_bus_request) begin
                mem_addr <= data_bus_addr;
                mem_io_page <= &data_bus_addr[31:24] && ~|data_bus_addr[17:12];
                if (ic_index_mode && !data_bus_writeback)
                    bus_ic_index <= {data_va25, data_index[11:5]};
                else
                    bus_ic_index <= {ic_index_mode ? data_bus_addr[25] : data_bus_addr[12], data_bus_addr[11:5]};
                mem_wstrb <= data_bus_wstrb;
                mem_rmask <= data_cacheable ? 4'b1111 : operand_read_mask;
                mem_wdata <= data_bus_wdata;
            end else begin
                mem_addr <= fetch_read_addr;
                mem_io_page <= &fetch_read_addr[31:24] && ~|fetch_read_addr[17:12];
                mem_wstrb <= 4'b0;
                mem_rmask <= 4'b1111;
                mem_wdata <= 32'b0;
            end
        end
    end

    always_ff @(posedge clk) begin
        if (core_reset) begin
            bus_state <= BUS_IDLE;
            mem_lock <= 1'b0;
        end else begin
            case (bus_state)
                BUS_IDLE: begin
                    if (sq_request) begin
                        bus_fetch <= 1'b0;
                        bus_sq <= 1'b1;
                        bus_state <= BUS_SEND;
                    end else if (data_bus_request) begin
                        bus_fetch <= 1'b0;
                        bus_sq <= 1'b0;
                        if (op == TAS && !data_bus_writeback)
                            mem_lock <= 1'b1;
                        bus_state <= BUS_SEND;
                    end else if (fetch_read && fetch_read_ready) begin
                        bus_fetch <= 1'b1;
                        bus_sq <= 1'b0;
                        bus_state <= BUS_SEND;
                    end
                end
                BUS_SEND: if (mem_ready) begin
                    bus_state <= mem_wstrb == 0 ? BUS_REPLY : BUS_IDLE;
                    if (mem_wstrb != 0)
                        mem_lock <= 1'b0;
                end
                BUS_REPLY: if (mem_rvalid && bus_reply_last)
                    bus_state <= BUS_IDLE;
                default: bus_state <= BUS_IDLE;
            endcase
        end
    end

    // Capture the candidate instruction independently of the late acceptance
    // logic. Only an accepted fetch can advance to DECODE, and that edge
    // replaces the candidate and its static controls together.
    assign instruction_capture = ONE_HOT_STAGE ? stage[STAGE_CAPTURE_BIT] :
                                 in_stage(stage, ISSUE) || in_stage(stage, COMMIT);
    always_ff @(posedge clk) begin
        if (instruction_capture) begin
            ir <= fetch_instruction;
            {dst_other_bank, dst_register} <= write_destination(fetch_instruction);
            // Predecode the selector with IR, but read the system register
            // later so a preceding instruction can still commit its value.
            case (fetch_instruction[7:4])
                4'h0: system_source <= 5'b00001;
                4'h1: system_source <= 5'b00010;
                4'h5: system_source <= 5'b00100;
                4'h6: system_source <= 5'b01000;
                default: system_source <= 5'b10000;
            endcase
            a_register <= fetched_a_register;
            a_from_gbr <= fetched_a_from_gbr;
            offset_from_reg <= (fetch_instruction & 16'hf0ff) inside {16'h0023, 16'h0003};
            casez (fetch_instruction)
                16'b0000_????_1???_0010, 16'b0100_????_1???_0011: b_from_other_bank <= 1'b1;
                default: b_from_other_bank <= 1'b0;
            endcase
            direct_b_decode <= decode_direct_b(fetch_instruction);
            direct_offset_decode <= decode_offset(fetch_instruction);
            fp_opcode_tail <= decode_fp_tail(fetch_instruction[11:0]);
            fp_decode_register <= fetch_instruction[7:0] == 8'hed ? {fetch_instruction[9:8], 2'b00} :
                                  fetch_instruction[3:0] == 4'hd ? fetch_instruction[11:8] : fetch_instruction[7:4];
            fp_lhs_register <= fetch_instruction[3:0] == 4'he ? 4'b0 :
                               fetch_instruction[7:0] == 8'hed || fetch_instruction[9:0] == 10'h1fd ?
                               {fetch_instruction[11:10], 2'b00} : fetch_instruction[11:8];
`ifndef FES_DC_NO_USER_BREAK
            casez (fetch_instruction)
                16'h000b, 16'h4?2b, 16'h4?0b, 16'h0?23, 16'h0?03,
                16'ha???, 16'hb???, 16'h8d??, 16'h8f??: ubc_slot_eligible <= 1'b1;
                default: ubc_slot_eligible <= 1'b0;
            endcase
`endif
        end
    end

    // Scratch capture follows the local stage. The sequencer still decides
    // whether to issue or discard the operation. Decode and execute overwrite
    // these values before reuse, including after a fault or debug retry.
    always_ff @(posedge clk) begin
        if (in_stage(stage, DECODE)) begin
            b_is_direct <= dec_b_is_direct;
            // Keep the register comparison out of the later MAC address
            // and base-write paths. MAC consumes it after this decode edge.
            mac_same_register <= n == m;
            direct_b <= dec_b;
            // STS.L uses a store-only bus operand, never the ALU B input.
            system_store <= dec_system_store;
            system_store_value <= sys_value;
            direct_offset <= decode_direct_offset;
            // The high-byte candidates run in parallel with the low carry.
            offset_upper_with_carry <= decode_direct_offset[31:24] + 8'd1;
            ccn_base <= p4_prepared_base[0];
            ccn_base_carry <= p4_prepared_base[1];
            ubc_base <= p4_prepared_base[2];
            ubc_base_carry <= p4_prepared_base[3];
            base_update_delta <= dec_pre ? -decode_stride : decode_stride;
            align_mask <= decode_align_mask;
            align_base <= decode_align_base;
            align_register <= !dec_pc_relative && !a_from_gbr;
            align_nonregister <= ((dec_pc_relative ? decode_pc_base : gbr[2:0]) & decode_align_mask) == decode_align_base;
            size <= dec_size;
            pre <= dec_pre;
            post <= dec_post && (dec_sys_load || dec_control_transfer || dec_fp_mem || n != m);
            sys_load <= dec_sys_load;
            control_reg <= dec_control_reg;
            control_transfer <= dec_control_transfer;
            control_write <= dec_control_write;
            control_from_register <= decoded == LDC && !fp_format_error;
            pc_relative <= dec_pc_relative;
            // Decode physical write routes on the operand-read edge.
            // Neither bank nor instruction changes before this COMMIT.
            // Retirement still authorizes each writer and resolves overlap.
            // The opposite-bank cases are integer LDC/LDC.L, so a
            // floating-point format fault cannot qualify this selector.
            gpr_dst_index <= gpr_index(dst_register, bank_one ^ dst_other_bank);
            gpr_base_index <= gpr_index(dec_write_base_reg, bank_one);
            pc_plus_two <= pc + 32'd2;
            pc_plus_four <= pc + 32'd4;
            // PC+4 keeps the low two bits. Reuse the already aligned
            // decode value so transfer size cannot feed the carry chain.
            pc_relative_lane <= decode_pc_base[1:0];
            arith_subtract <= decoded inside {SUB, SUBC};
            arith_carry <= (decoded inside {SUB, SUBC}) ^ ((decoded inside {ADDC, SUBC}) && t);
            wb_is_arith <= decoded inside {ADD, SUB, ADDC, SUBC};
            wb_is_mova <= decoded == MOVA;
        end
    end

    // Both MAC reads overwrite their own operand before MUL_PRODUCTS.
    // Ordinary instructions don't consume these candidates. Keep the MAC
    // selection local to the multiplier and the second base writeback.
    always_ff @(posedge clk) begin
        if (in_stage(stage, MAC_READ)) begin
            if (mac_second) begin
                mac_b_operand <= wb_value;
            end else begin
                mac_a_operand <= wb_value;
                mac_offset <= mac_second_addr + (32'd1 << size);
            end
        end

        // Once the request stage is reached, keep the address stable through
        // stalls. Only translated ordinary operands replace the virtual
        // address. Cache-array and store-queue operations still consume it.
        if (in_stage(stage, EXECUTE)) begin
            // Only retirement consumes these candidates. A fault or UBC
            // trap stops retirement, and a retried execution captures again.
            next_pc <= in_slot ? delay_target : control && taken && !delayed ? target : pc_plus_two;
            start_slot <= control && delayed;
            if (control && delayed)
                delay_target <= taken ? target : pc_plus_four;
            wb_pr <= write_pr;
            link_value <= pc_plus_four;

            {data_addr, data_addr_lane} <= effective_addr;
            data_region <= effective_region;
            {ccn_register_page, ubc_register_page} <= effective_p4_page;
            // Sample the array selects alongside the address. Ranges do
            // not wait on the wide data-address update and decode path.
            {cache_array, cache_assoc_addr, mmu_array} <= effective_array;
            data_index <= effective_addr[13:2];
            data_va25 <= effective_addr[25];
        end else if (mac_addr_capture) begin
            {data_addr, data_addr_lane} <= mac_second_addr;
            data_region <= classify_operand_region(mac_second_addr[31:26]);
            {ccn_register_page, ubc_register_page} <= mac_p4_page;
            {cache_array, cache_assoc_addr, mmu_array} <=
                classify_operand_array(mac_second_addr[31:24], mac_second_addr[3]);
            data_index <= mac_second_addr[13:2];
            data_va25 <= mac_second_addr[25];
        end else if (in_stage(stage, FP_SECOND)) begin
            // The first half passed quadword alignment, and address
            // translation preserves bit 2. Selecting the second word need
            // not feed a carry or another enable into the upper address.
            data_addr[2] <= 1'b1;
            data_index[2] <= 1'b1;
        end else if (in_stage(stage, DATA_TLB_WAIT) && mmu_response &&
                     !cache_assoc && !mmu_array && !sq_region) begin
            data_addr <= translated_data_addr;
            data_region <= classify_operand_region(translated_data_addr[31:26]);
            {ccn_register_page, ubc_register_page} <= classify_p4_page(translated_data_addr[31:6]);
            {cache_array, cache_assoc_addr, mmu_array} <=
                classify_operand_array(translated_data_addr[31:24], translated_data_addr[3]);
        end

        dc_index <= dc_lookup_index;
        if (in_stage(stage, DATA_TRANSLATE)) begin
            data_cacheable <= oc_enable && op != TAS && !data_region.cache_bypass;
            data_copyback <= data_region.p1 ? p1_copyback : !direct_write_through;
        end else if (in_stage(stage, DATA_TLB_WAIT) && mmu_response) begin
            data_cacheable <= oc_enable && op != TAS && mmu_cacheable;
            data_copyback <= !mmu_write_through;
        end

        // A live request holds its address through DATA_WAIT. Capture its
        // reply source at the request edge instead of decoding it at reply.
        if (in_stage(stage, DATA_REQ) || in_stage(stage, UBC_REG)) begin
            data_wait_ic_array <= ic_array;
            data_wait_ubc <= ubc_selected;
        end

        if (in_stage(stage, ISSUE) && fetch_tlb_pending && mmu_response) begin
            physical_fetch_pc <= mmu_pa;
            fetch_page_cacheable <= mmu_cacheable;
        end
    end

    // Store data becomes live only when the sequencer issues a checked
    // request. Capture the ordinary and paired operands on their own edges.
    always_ff @(posedge clk) begin
        if (in_stage(stage, EXECUTE)) begin
            data_wdata <= fp_mem ? (fp_pair ? fp_source[63:32] : fp_source[31:0]) :
                          (system_store ? system_store_value : b) << {effective_addr[1:0], 3'b000};
            case (size)
                BYTE: data_wstrb <= ordinary_store ? 4'b0001 << effective_addr[1:0] : 4'b0;
                WORD: data_wstrb <= ordinary_store ? 4'b0011 << effective_addr[1:0] : 4'b0;
                default: data_wstrb <= ordinary_store ? 4'b1111 : 4'b0;
            endcase
        end else if (in_stage(stage, FP_SECOND)) begin
            data_wdata <= fp_source[31:0];
        end else if (in_stage(stage, DATA_TLB_WAIT) && mmu_response && cache_assoc && mmu_fault_free) begin
            data_wdata[28:10] <= mmu_pa[28:10];
        end else if (in_stage(stage, BYTE_MODIFY) && byte_writes) begin
            data_wstrb <= operand_read_mask;
            data_wdata <= {4{byte_result}};
        end
    end

    // These are candidate results. The sequencer still qualifies retirement
    // and decides whether a load, ALU instruction, or MAC may write back.
    // Keep the carry chain out of the result mux before the EXECUTE edge.
    // MOVA also has its complete address in the existing address latch.
    assign wb_value = wb_is_arith ? wb_arith_value :
                      wb_is_mova ? {data_addr, data_addr_lane} : wb_common_value;
    always_ff @(posedge clk) begin
        unique case (1'b1)
            in_stage(stage, EXECUTE): begin
                wb_common_value <= op == LDC ? a : value;
                wb_arith_value <= arithmetic[31:0];
                writeback_base <= a + {{27{base_update_delta[4]}}, base_update_delta};
            end
            in_stage(stage, INTEGER_RESULT): wb_common_value <= alu_result;
            in_stage(stage, MAC_HIGH): begin
                if (mac_same_register)
                    writeback_base <= mac_offset;
                else
                    wb_common_value <= mac_offset;
            end
            in_stage(stage, DATA_TRANSLATE): begin
                if (qacr_register)
                    wb_common_value <= {27'b0, qacr[data_addr[2]], 2'b0};
                else if (mmu_register || ccn_status_register || ccr_register)
                    wb_common_value <= ccr_register ? {16'b0, ic_index_mode, 6'b0, ic_enable, oc_index_mode,
                                                      1'b0, oc_ram_mode, 2'b0, p1_copyback,
                                                      direct_write_through, oc_enable} : local_read_value;
            end
            in_stage(stage, DATA_TLB_WAIT): wb_common_value <= mmu_array_rdata;
            // A miss still replaces the candidate in DATA_WAIT.
            in_stage(stage, DATA_REQ): wb_common_value <= prepared_word;
            in_stage(stage, DATA_WAIT): begin
                // While stalled nothing consumes this scratch value. The
                // completion edge samples valid data before the next stage.
                if (data_wait_ubc)
                    wb_common_value <= size == BYTE ? {{24{ubc_rdata[7]}}, ubc_rdata[7:0]} :
                                       size == WORD ? {{16{ubc_rdata[15]}}, ubc_rdata[15:0]} : ubc_rdata;
                else
                    wb_common_value <= data_wait_ic_array ? ic_array_rdata : load_value;
            end
            default: ;
        endcase
    end

    assign data_request_accepted = ic_array ? ic_array_ready : data_ready;
    assign data_reply_valid = data_wait_ubc ? ubc_rvalid :
                              data_wait_ic_array ? ic_array_complete : data_complete;
    // The first read request follows any dirty writeback. The D-cache now
    // owns the entire line fill, including all remaining scalar bus beats.
    // Require a buffered sequential FTRV XMTRX,FVn and a direct P1 PREF.
    // Keep disabled, double-precision and trapping FP modes serialized.
    wire prefetch_ftrv = in_stage(stage, DATA_WAIT) && plain_prefetch &&
        data_region.p1 && data_cacheable && !mmu_enabled && !ubc_enabled &&
        data_bus_request && !data_bus_writeback && !in_slot && fetch_valid &&
        (fetch_instruction & 16'hf3ff) == 16'hf1fd &&
        !sr[15] && !fpscr[19] && fpscr[11:7] == 0;
    assign execute_memory = op == LOAD || op == MAC || byte_access || ordinary_store || cache_maintenance || op == PREF;
    assign translation_immediate = (operand_ram && (plain_prefetch || cache_command != 0)) ||
                                   (plain_prefetch && (!oc_enable || bad_data_region || data_region.cache_bypass));
    assign ccn_access = mmu_register || ccn_status_register || ccr_register;
    assign data_pair_pending = fp_mem && fp_pair && !fp_second;
    assign byte_modify_pending = byte_access && data_wstrb == 0;

    // Combine the legal COMMIT predecessors in parallel. Each
    // predecessor retains its own exception/handshake authority
    // without gating a store-queue or ALU result by fetch faults.
    assign commit_next = !core_reset && !ubc_trap &&
        ((in_stage(stage, EXECUTE) && !ubc_wait && !execute_fault && !execute_memory &&
            !(op inside {FLOAT_VECTOR, FLOAT_TRIG, FLOAT_ARITH, INTEGER, MULTIPLY})) ||
         (in_stage(stage, FP_WAIT) && fp_direct_commit) ||
         (in_stage(stage, FP_RETIRE) && !fp_retire_trap) ||
         in_stage(stage, INTEGER_RESULT) ||
         (in_stage(stage, MUL_RESULT) && op != MAC) || in_stage(stage, MAC_HIGH) ||
         (in_stage(stage, DATA_TRANSLATE) && !translate_address_error && !ubc_finish_access && !mmu_required_store &&
            (translation_immediate || (!cache_array && !ubc_selected && (qacr_register || (ccn_access && op != MAC))))) ||
`ifdef FES_DC_NO_USER_BREAK
         (in_stage(stage, UBC_REG) && is_store) ||
`else
         (in_stage(stage, UBC_REG) && is_store) || in_stage(stage, UBC_FINISH) ||
`endif
         (in_stage(stage, DATA_TLB_WAIT) && mmu_response && !tlb_reply_fault &&
            (cache_assoc ? !mmu_fault_free : mmu_array || (!sq_region && plain_prefetch && (!mmu_fault_free || !mmu_cacheable)))) ||
         (in_stage(stage, SQ_ACCESS) && op != PREF && !data_pair_pending) ||
         (in_stage(stage, SQ_SEND) && sq_word_accepted && sq_word_index == 3'd7) ||
         (early_load && !data_pair_pending) ||
         prefetch_ftrv || (in_stage(stage, DATA_WAIT) && data_reply_valid &&
            (data_wait_ubc || (!data_pair_pending && op != MAC && !byte_modify_pending && !ubc_finish_access))) ||
         (in_stage(stage, BYTE_MODIFY) && !byte_writes));

    assign issue_capture_next = core_reset || in_stage(stage, EXCEPTION) || (!ubc_trap &&
        ((in_stage(stage, ISSUE) && !fetch_consume && (ubc_wait || !(fetch_issue_fault || take_interrupt))) ||
         (in_stage(stage, COMMIT) && (op != SLEEP || ubc_commit_hit) && !fetch_consume)));

    // These are prospective write enables, not authority to write the
    // architectural state. A canceled operation cannot reach COMMIT and a
    // new EXECUTE overwrites both, without gating them on unrelated faults.
    always_ff @(posedge clk) begin
        unique case (1'b1)
            in_stage(stage, EXECUTE): if (!ubc_wait) begin
                wb_gpr <= write_gpr || (op == LDC && control_reg == CR_BANK);
                wb_t <= write_t;
            end
            in_stage(stage, INTEGER_RESULT): begin
                wb_gpr <= alu_write;
                wb_t <= alu_flag_mask[0];
            end
            in_stage(stage, MAC_HIGH): if (!mac_same_register)
                wb_gpr <= 1'b1;
            in_stage(stage, DATA_TRANSLATE):
                if (!translation_immediate && !cache_array && !ubc_selected && (qacr_register || ccn_access))
                    wb_gpr <= op == LOAD && load_gpr;
            in_stage(stage, DATA_TLB_WAIT): if (mmu_response && !cache_assoc && mmu_array)
                wb_gpr <= op == LOAD && load_gpr;
            in_stage(stage, DATA_REQ): if (op == LOAD) wb_gpr <= load_gpr;
            in_stage(stage, DATA_WAIT):
                if (data_reply_valid && (data_wait_ubc || op inside {LOAD, MAC} || byte_modify_pending))
                    wb_gpr <= op == LOAD && load_gpr;
            in_stage(stage, BYTE_MODIFY): if (op == TAS || !byte_writes)
                wb_t <= 1'b1;
            default: ;
        endcase
    end

    // Exception acceptance publishes the candidate event immediately. Keep
    // the authorization on one bit and retain the payload on the next edge.
    assign expevt = expevt_pending ? captured_expevt : retained_expevt;
    always_ff @(posedge clk)
`ifdef FES_DC_NO_USER_BREAK
        captured_expevt <= exception_event;
`else
        captured_expevt <= ubc_trap ? 12'h1e0 : exception_event;
`endif

    always_ff @(posedge clk) begin
        retired <= 1'b0;
        // The two entries into MAC_READ publish the second-address capture
        // pulse with the state, before the wide data-address register bank.
        mac_addr_capture <= 1'b0;
        expevt_pending <= 1'b0;
        if (expevt_pending)
            retained_expevt <= captured_expevt;
        if (core_reset) begin
            restart_pending <= 1'b0;
            stage <= stage_code(ISSUE);
            qacr[0] <= '0;
            qacr[1] <= '0;
            {ic_enable, p1_copyback, direct_write_through, oc_enable} <= {RESET_CCR[8], RESET_CCR[2:0]};
            {ic_index_mode, oc_index_mode, oc_ram_mode} <= {RESET_CCR[15], RESET_CCR[7], RESET_CCR[5]};
            pc <= RESET_PC;
            fetch_pc <= RESET_PC;
            fetch_region_wrap <= &RESET_PC[25:1];
            {fetch_region_high, fetch_region_p4, fetch_region_operand_ram,
             fetch_region_mmu_allowed, fetch_region_uncached} <= fetch_region(RESET_PC[31:26]);
            pr <= 32'b0;
            gbr <= 32'b0;
            dbr <= 32'b0;
            mach <= 32'b0;
            macl <= 32'b0;
            sr <= 32'h7000_00f0;
            bank_one <= 1'b1;
            ssr <= '0;
            spc <= '0;
            sgr <= '0;
            vbr <= '0;
            vbr_carry_prefix <= 2'b0;
            if (reset || !peripheral_restart)
                retained_expevt <= manual_reset || restart ? 12'h020 : 12'b0;
            intevt <= '0;
            nmi_previous <= 1'b0;
            nmi_pending <= 1'b0;
            irq_ack <= 1'b0;
            nmi_ack <= 1'b0;
            tra <= '0;
            rte_slot <= 1'b0;
            slot_wrote_pr <= 1'b0;
            fetch_tlb_pending <= 1'b0;
            fetch_tlb_valid <= 1'b0;
            in_slot <= 1'b0;
            fault <= 4'b0;
            fault_pc <= 32'b0;
            retired_pc <= 32'b0;
        end else begin
            nmi_previous <= nmi;
            nmi_pending <= (nmi_pending || nmi_edge) && !(take_interrupt && nmi_ready);
            irq_ack <= take_interrupt && !nmi_ready;
            nmi_ack <= take_interrupt && nmi_ready;

            if (ccn_status_write) begin
                case (mmu_register_index)
                    8: tra <= data_wdata[9:2];
                    9: retained_expevt <= data_wdata[11:0];
                    10: intevt <= data_wdata[11:0];
                    default: ;
                endcase
            end

            if (ccr_write) begin
                {ic_enable, p1_copyback, direct_write_through, oc_enable} <= {data_wdata[8], data_wdata[2:0]};
                {ic_index_mode, oc_index_mode, oc_ram_mode} <= {data_wdata[15], data_wdata[7], data_wdata[5]};
            end

            if (redirect) begin
                fetch_pc <= next_pc;
                fetch_region_wrap <= &next_pc[25:1];
                {fetch_region_high, fetch_region_p4, fetch_region_operand_ram,
                 fetch_region_mmu_allowed, fetch_region_uncached} <= fetch_region(next_pc[31:26]);
            end else if (fetch_consume && prefetch_slot_target) begin
                fetch_pc <= delay_target;
                fetch_region_wrap <= &delay_target[25:1];
            end else if (fetch_consume) begin
                fetch_pc <= fetch_pc + 32'd2;
                fetch_region_wrap <= (&fetch_pc[25:2]) && !fetch_pc[1];
                {fetch_region_high, fetch_region_p4, fetch_region_operand_ram,
                 fetch_region_mmu_allowed, fetch_region_uncached} <= fetch_region(stepped_fetch_region);
            end

            if (fetch_flush || fetch_consume)
                fetch_tlb_valid <= 1'b0;
            else if (in_stage(stage, ISSUE) && fetch_tlb_pending && mmu_response && mmu_fault_free) begin
                fetch_tlb_valid <= 1'b1;
            end
            if (in_stage(stage, ISSUE)) begin
                if (mmu_request && mmu_ready)
                    fetch_tlb_pending <= 1'b1;
                else if (mmu_response)
                    fetch_tlb_pending <= 1'b0;
            end

            // Synchronous faults are resolved before COMMIT, and interrupts
            // are accepted between instructions. Decode retirement from
            // its stage and the debug trap check directly.
            if (in_stage(stage, COMMIT) && !ubc_trap) begin
                if (fp_compare)
                    sr[0] <= fp_result[0];
                else if (wb_t)
                    sr[0] <= wb_t_value;
                if (wb_pr) begin
                    pre_slot_pr <= pr;
                    pr <= link_value;
                end
                if (control_write) begin
                    case (control_reg)
                        CR_SR: begin
                            // The bank selector changes on the same edge as SR.
                            sr <= control_write_value & SR_MASK;
                            bank_one <= &control_write_value[30:29];
                        end
                        CR_GBR: gbr <= control_write_value;
                        CR_VBR: begin
                            vbr <= control_write_value;
                            vbr_carry_prefix <= control_from_register ? vector_prefix(a[24:11]) :
                                                                      vector_prefix(wb_common_value[24:11]);
                        end
                        CR_SSR: ssr <= control_write_value & SR_MASK;
                        CR_SPC: spc <= control_write_value;
                        CR_DBR: dbr <= control_write_value;
                        default: ;
                    endcase
                end
                case (op)
                    RTE: begin
                        sr <= ssr;
                        bank_one <= &ssr[30:29];
                    end
                    INTEGER: begin
                        if (alu_flag_mask[3]) sr[9] <= alu_flag_value[3];
                        if (alu_flag_mask[2]) sr[8] <= alu_flag_value[2];
                        if (alu_flag_mask[1]) sr[1] <= alu_flag_value[1];
                    end
                    CLRMAC: {mach, macl} <= 64'b0;
                    MAC: {mach, macl} <= mac_result;
                    MULTIPLY: begin
                        macl <= product[31:0];
                        if (ir[15:12] == 4'h3)
                            mach <= product[63:32];
                    end
                    LDS, LOAD: if ((op == LDS || sys_load) && !fp_system) begin
                        case (ir[5:4])
                            0: mach <= system_load_value;
                            1: macl <= system_load_value;
                            default: pr <= system_load_value;
                        endcase
                    end
                    default: ;
                endcase
                if (start_slot)
                    delay_branch_pc <= pc;
                slot_wrote_pr <= wb_pr;
                rte_slot <= op == RTE;
                pc <= next_pc;
                in_slot <= start_slot;
                retired <= 1'b1;
                retired_pc <= pc;
                stage <= op == SLEEP && !ubc_commit_hit ? stage_code(ASLEEP) : fetch_consume ? stage_code(DECODE) : stage_code(ISSUE);
            end else if (in_stage(stage, EXCEPTION)) begin
                // Acceptance stopped retirement. The faulting context is
                // still live, with the entry type and vector now registered.
                ssr <= sr;
                spc <= exception_from_trap ? pc + 32'd2 :
                       in_slot && !exception_from_debug ? delay_branch_pc : pc;
                sgr <= r15;
                sr[30:28] <= 3'b111;
                bank_one <= 1'b1;
                // TRAPA enters from EXECUTE and retains its instruction
                // until this edge, so TRA can use the original immediate.
                if (exception_from_trap)
                    tra <= ir[7:0];
                if (!exception_from_debug && in_slot && slot_wrote_pr)
                    pr <= pre_slot_pr;
                in_slot <= 0;
                pc <= vector_pc;
                fetch_pc <= vector_pc;
                fetch_region_wrap <= &vector_pc[25:1];
                {fetch_region_high, fetch_region_p4, fetch_region_operand_ram,
                 fetch_region_mmu_allowed, fetch_region_uncached} <= fetch_region(vector_pc[31:26]);
                stage <= stage_code(ISSUE);
`ifndef FES_DC_NO_USER_BREAK
            end else if (ubc_trap) begin
                expevt_pending <= 1'b1;
                exception_from_trap <= 0;
                exception_from_debug <= 1;
                stage <= stage_code(EXCEPTION);
`endif
            end else if (!ubc_wait && (exception_present || take_interrupt)) begin
                if (take_interrupt)
                    intevt <= nmi_ready ? 12'h1c0 : irq_event;
                else
                    expevt_pending <= 1'b1;
                if (take_exception || take_interrupt) begin
                    exception_from_trap <= exception_cause == TRAP;
`ifndef FES_DC_NO_USER_BREAK
                    exception_from_debug <= 0;
`endif
                    stage <= stage_code(EXCEPTION);
                end else begin
                    if (STOP_ON_RESET_EXCEPTION) begin
                        fault <= exception_cause;
                        fault_pc <= pc;
                    end else begin
                        restart_pending <= 1'b1;
                    end
                    stage <= stage_code(STOP);
                end
            end else unique case (1'b1)
                in_stage(stage, ISSUE): if (fetch_consume)
                    stage <= stage_code(DECODE);
                in_stage(stage, DECODE): stage <= stage_code(EXECUTE);
                in_stage(stage, EXECUTE): if (!ubc_wait) begin
                    wb_base <= (op == STORE && pre) || (op == LOAD && post) || op == MAC;
                    mac_second <= 1'b0;
                    fp_second <= 1'b0;
                    if (execute_memory) begin
                        area7_access <= 0;
                        stage <= stage_code(DATA_TRANSLATE);
                    end else if (op == FLOAT_VECTOR) begin
                        stage <= fp_vector_matrix ? stage_code(FP_VECTOR_RHS) : stage_code(FP_START);
                    end else if (op == FLOAT_TRIG || op == FLOAT_ARITH) begin
                        stage <= stage_code(FP_WAIT);
                    end else if (op == INTEGER) begin
                        stage <= stage_code(INTEGER_RESULT);
                    end else if (op == MULTIPLY) begin
                        stage <= stage_code(MUL_PRODUCTS);
                    end else begin
                        stage <= stage_code(COMMIT);
                    end
                end
                in_stage(stage, FP_VECTOR_RHS): stage <= stage_code(FP_START);
                in_stage(stage, FP_START): begin
                    if (fp_dot_ready)
                        stage <= fp_vector_lane == 3 && (!fp_matrix_op || fp_matrix_upper) ?
                                 stage_code(FP_WAIT) : fp_matrix_op || fp_vector_lane[0] ?
                                 stage_code(FP_VECTOR_RHS) : stage_code(FP_START);
                end
                in_stage(stage, FP_WAIT): begin
                    if (fp_direct_commit)
                        stage <= stage_code(COMMIT);
                    else if (fp_check_ready)
                        stage <= stage_code(FP_RETIRE);
                end
                in_stage(stage, FP_RETIRE): stage <= stage_code(COMMIT);
                in_stage(stage, FP_SECOND): begin
                    fp_second <= 1'b1;
                    stage <= sq_region ? stage_code(SQ_ACCESS) : stage_code(DATA_REQ);
                end
                in_stage(stage, INTEGER_RESULT): begin
                    stage <= stage_code(COMMIT);
                end
                in_stage(stage, MUL_PRODUCTS): stage <= stage_code(MUL_SUM);
                in_stage(stage, MUL_SUM): stage <= stage_code(MUL_RESULT);
                in_stage(stage, MUL_RESULT): stage <= op == MAC ? stage_code(MAC_LOW) : stage_code(COMMIT);
                in_stage(stage, MAC_READ): begin
                    if (!mac_second) begin
                        area7_access <= 0;
                        mac_second <= 1'b1;
                        stage <= stage_code(DATA_TRANSLATE);
                    end else begin
                        stage <= stage_code(MUL_PRODUCTS);
                    end
                end
                in_stage(stage, MAC_LOW): stage <= stage_code(MAC_HIGH);
                in_stage(stage, MAC_HIGH): begin
                    stage <= stage_code(COMMIT);
                end
                in_stage(stage, DATA_TRANSLATE): begin
`ifdef FES_DC_MMU_OFF
                    // A guest requesting virtual memory must use the full-MMU
                    // build. Stop at the enabling store before any access can
                    // escape through the direct physical map.
                    if (mmu_required_store) begin
                        fault <= MMU_REQUIRED;
                        fault_pc <= pc;
                        stage <= stage_code(STOP);
                    end else
`endif
                    if (translation_immediate)
                        stage <= access_commit_stage;
                    else if (cache_array) begin
                        if (!cache_assoc || !mmu_enabled)
                            stage <= stage_code(DATA_REQ);
                        else if (mmu_ready)
                            stage <= stage_code(DATA_TLB_WAIT);
                    end else if (ubc_selected) begin
                        // Translation has authorized the access. The UBC uses
                        // this registered select to enable its MMIO registers.
                        stage <= stage_code(UBC_REG);
                    end else if (qacr_register) begin
                        if (ordinary_store)
                            qacr[data_addr[2]] <= data_wdata[4:2];
                        stage <= access_commit_stage;
                    end else if (ccn_access) begin
                        mac_addr_capture <= op == MAC && !mac_second;
                        stage <= op == MAC ? stage_code(MAC_READ) : access_commit_stage;
                    end else if (data_mapped || mmu_array) begin
                        if (mmu_ready)
                            stage <= stage_code(DATA_TLB_WAIT);
                    end else if (sq_region) begin
                        stage <= stage_code(SQ_ACCESS);
                    end else begin
                        stage <= stage_code(DATA_REQ);
                    end
                end
                in_stage(stage, UBC_REG): stage <= is_store ? stage_code(COMMIT) : stage_code(DATA_WAIT);
`ifndef FES_DC_NO_USER_BREAK
                in_stage(stage, UBC_FINISH): stage <= stage_code(COMMIT);
`endif
                in_stage(stage, DATA_TLB_WAIT): if (mmu_response) begin
                    if (cache_assoc) begin
                        if (mmu_fault_free) begin
                            stage <= stage_code(DATA_REQ);
                        end else
                            stage <= stage_code(COMMIT);
                    end else if (mmu_array) begin
                        stage <= stage_code(COMMIT);
                    end else if (sq_region) begin
                        stage <= stage_code(SQ_ACCESS);
                    end else if (plain_prefetch && (!mmu_fault_free || !mmu_cacheable)) begin
                        stage <= stage_code(COMMIT);
                    end else if (translated_area7) begin
                        // An uncached mapping into area 7 can reach the P4
                        // control registers with the privileges of that page.
                        area7_access <= 1;
                        stage <= stage_code(DATA_TRANSLATE);
                    end else begin
                        stage <= stage_code(DATA_REQ);
                    end
                end
                in_stage(stage, SQ_ACCESS): begin
                    if (op == PREF) begin
                        sq_select <= data_addr[5];
                        sq_word_index <= 3'b0;
                        stage <= stage_code(SQ_WORD);
                    end else begin
                        sq_words[data_addr[5:2]] <= data_wdata;
                        stage <= data_pair_pending ? stage_code(FP_SECOND) : stage_code(COMMIT);
                    end
                end
                in_stage(stage, SQ_WORD): begin
                    sq_wdata <= sq_words[{sq_select, sq_word_index}];
                    stage <= stage_code(SQ_SEND);
                end
                in_stage(stage, SQ_SEND): if (sq_word_accepted) begin
                    sq_word_index <= sq_word_index + 3'd1;
                    stage <= sq_word_index == 3'd7 ? stage_code(COMMIT) : stage_code(SQ_WORD);
                end
                in_stage(stage, DATA_REQ): if (early_load)
                    stage <= data_pair_pending ? stage_code(FP_SECOND) : stage_code(COMMIT);
                else if (data_request_accepted)
                    stage <= stage_code(DATA_WAIT);
                in_stage(stage, DATA_WAIT): if (prefetch_ftrv) begin
                    stage <= stage_code(COMMIT);
                end else if (data_reply_valid) begin
                    if (data_wait_ubc) begin
                        stage <= stage_code(COMMIT);
                    end else begin
                        mac_addr_capture <= op == MAC && !mac_second && !data_pair_pending;
                        stage <= data_pair_pending ? stage_code(FP_SECOND) :
                                 op == MAC ? stage_code(MAC_READ) :
                                 byte_modify_pending ? stage_code(BYTE_MODIFY) : access_commit_stage;
                    end
                end
                in_stage(stage, BYTE_MODIFY): begin
                    if (byte_writes) begin
                        stage <= stage_code(DATA_REQ);
                    end else
                        stage <= stage_code(COMMIT);
                end
                sleeping, in_stage(stage, STOP): ;
                default: stage <= stage_code(STOP);
            endcase
        end

        // DATA_WAIT only receives normal cache/UBC requests or holds for
        // their reply. No synchronous exception or interrupt is accepted
        // in those three stages. Keep the one-hot selector local while
        // retaining the reset and UBC trap priority.
        if (ONE_HOT_STAGE) begin
            stage[STAGE_DATA_WAIT_BIT] <= !core_reset && !ubc_trap &&
                ((in_stage(stage, DATA_REQ) && data_request_accepted && !early_load) ||
                 (in_stage(stage, UBC_REG) && !is_store) ||
                 (in_stage(stage, DATA_WAIT) && !data_reply_valid && !prefetch_ftrv));

            // The queue word/send loop cannot be gated by a fetch or
            // translation fault from an unrelated stage.
            stage[STAGE_SQ_WORD_BIT] <= !core_reset && !ubc_trap &&
                ((in_stage(stage, SQ_ACCESS) && op == PREF) ||
                 (in_stage(stage, SQ_SEND) && sq_word_accepted && sq_word_index != 3'd7));
            stage[STAGE_SQ_SEND_BIT] <= !core_reset && !ubc_trap &&
                (in_stage(stage, SQ_WORD) || (in_stage(stage, SQ_SEND) && !sq_word_accepted));

            // Only a completed ordinary read can begin a byte modify.
            // Fetch or translation faults cannot veto this transition.
            stage[STAGE_BYTE_MODIFY_BIT] <= !core_reset && !ubc_trap &&
                in_stage(stage, DATA_WAIT) && data_reply_valid && !data_wait_ubc &&
                !data_pair_pending && op != MAC && byte_modify_pending;

            // A direct scalar completion enters COMMIT instead.
            stage[STAGE_FP_RETIRE_BIT] <= !core_reset && !ubc_trap &&
                in_stage(stage, FP_WAIT) && fp_check_ready && !fp_direct_commit;

            // The instruction capture strobe follows only ISSUE/COMMIT.
            // Reuse the local COMMIT equation rather than the global mux.
            stage[STAGE_COMMIT_BIT] <= commit_next;
            stage[STAGE_CAPTURE_BIT] <= commit_next || issue_capture_next;
        end
    end
`ifdef FES_DC_LEAN_TELEMETRY
    assign mvc_pc = pc;
    // Keep retirement independent. The three wait buckets are disjoint.
    wire soul_sq_wait = in_stage(stage, SQ_SEND) && !sq_word_accepted;
    wire soul_data_wait = bus_state != BUS_IDLE && !bus_fetch && !bus_sq;
    wire soul_fetch_wait = in_stage(stage, ISSUE) && !fetch_valid &&
                           !fetch_issue_fault && !interrupt_pending;
    assign soul_cpu_sample = core_reset ? 4'b0 :
        {in_stage(stage, COMMIT) && !ubc_trap, soul_sq_wait,
         !soul_sq_wait && soul_data_wait,
         !soul_sq_wait && !soul_data_wait && soul_fetch_wait};
    // Partition each data wait by address and bus phase. Classify the
    // remaining cycles only after the existing SQ, data and fetch priorities.
    always_comb begin
        soul_cpu_detail = 3'd0;
        if (!core_reset && !soul_sq_wait) begin
            if (soul_data_wait)
                soul_cpu_detail = {1'b1, mem_addr[28:26] == 3'd3, bus_state == BUS_REPLY};
            else if (!soul_fetch_wait) begin
                if (in_stage(stage, COMMIT) && !ubc_trap) soul_cpu_detail = 3'd1;
                else if (in_stage(stage, FP_WAIT)) soul_cpu_detail = 3'd2;
                else if (sleeping || take_interrupt || nmi_ready) soul_cpu_detail = 3'd3;
            end
        end
    end
    // Toggle at the specific MOV.L @R3,R2 writeback in Marvel US v1.001.
    always_ff @(posedge clk)
        if (reset) mvc_gate <= 0;
        else if (gpr_write_dst && pc == 32'h8c1931e6 && ir == 16'h6232)
            mvc_gate <= {~mvc_gate[1], |wb_value};
`endif
endmodule

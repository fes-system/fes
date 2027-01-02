module fes_sh4 #(
    parameter logic [31:0] RESET_PC = 32'ha000_0000,
    parameter logic [15:0] RESET_CCR = 16'b0,
    parameter bit STOP_ON_RESET_EXCEPTION = 0,
    parameter bit ONE_HOT_STAGE = 0,
    parameter bit POST_TA_SQ = 0,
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
    input  logic        mem_ready, mem_dcache_ready, mem_sq_ready,
    input  logic        sq_draining, sq_bus_edge,
    input  logic [3:0]  sq_tap_index,
    output logic [31:0] sq_tap_data,
    output logic [31:0] mem_addr,
    output logic        mem_io_page,
    output logic [3:0]  mem_wstrb,
    output logic [31:0] mem_wdata,
    output logic [14:0] mem_preview,
    output logic [223:0] mem_victim,
    input  logic        mem_rvalid, mem_r_last, mem_double,
    input  logic [31:0] mem_second,
    input  logic [31:0] mem_rdata,
    output logic        retired,
`ifdef FES_DC_LEAN_TELEMETRY
`ifdef FES_DC_PLAYABLE
    output logic [14:0] retire_sample,
`endif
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
        logic control_select;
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
    // Alignment can cancel an instruction-cache transaction on this edge.
    // Keep the low three bits of operand A in logic, with the same write
    // enables as its upper bits. Both parts feed the same bypass network.
    (* ramstyle = "M20K, no_rw_check" *) logic [31:3] gpr_upper [0:31];
    (* ramstyle = "logic" *) logic [2:0] gpr_offset [0:31];
    logic gpr_commit, gpr_write_base, gpr_write_dst;
    logic [4:0] gpr_read_index [0:1];
    logic [31:0] gpr_read_data [0:1];
    logic [31:0] r0_low, r0_high, r0_active, r15;
    logic [31:0] pc, pc_plus_two, pc_plus_four, pr, delay_target, delay_branch_pc, pre_slot_pr;
    logic [31:0] sr, ssr, spc, sgr, vbr, vector_pc;
    logic [23:0] vector_general, vector_tlb_miss, vector_interrupt;
    logic [1:0] vbr_carry_prefix;
    logic fetch_region_high, fetch_region_p4, fetch_region_operand_ram;
    logic fetch_region_mmu_allowed, fetch_region_uncached;
    logic [31:0] gbr, dbr, mach, macl, sys_value, fpscr, fpul;
    logic [4:0] system_source;
    logic dec_fp_mem, dec_fp_pair, fp_mem, fp_pair, fp_second, fp_commit_register;
    logic fp_opcode, fp_instruction, fp_system, fp_format_error, fp_write_register, fp_write_fpul, fp_write_fpscr;
    logic fp_read_pair_q;
    logic [3:0] fp_decode_register, fp_lhs_register, fp_read_number, fp_write_number;
    logic [63:0] fp_read_value, fp_decode_value, fp_source, fp_result;
    logic [31:0] system_load_value, fp_system_value, fp_addend;
    logic [63:0] fp_lhs, fp_arith_lhs, fp_arith_value, fp_trig_value;
    logic fp_scalar_launch;
    logic fp_arith_done, fp_normal_operands, fp_trig_done;
    logic [5:0] fp_causes, fp_scalar_causes, fp_dot_causes;
    logic [5:0] fp_retire_causes;
    logic [4:0] fp_retire_mask;
    logic fp_retire_extra;
    logic [1:0] fp_vector_lane;
    logic fp_matrix_upper;
    logic [63:0] fp_vector_upper;
    logic fp_vector_matrix, fp_dot_ready, fp_dot_done;
    logic [1:0] fp_dot_presented;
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
    logic alu_recognized, alu_r0, alu_write, alu_decode_dt, alu_direct;
    logic [31:0] alu_result;
    logic [3:0] alu_flag_mask, alu_flag_value;
    logic alu_compare_bytes, alu_test_immediate;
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
    logic critical_operand, overlap_operand;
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
    logic [15:0] dec_ir;
    logic [3:0] dec_n, dec_m;
    logic [31:0] decode_pc;
    logic decode_edge, overlap, dec_fp_system;
    logic pipe_issue, pipe_commit, pipe_load, pipe_fr;
    logic pipe_compare, pipe_causes, pipe_matrix;
    logic [3:0] pipe_number;
    logic [4:0] execute_dst, execute_base;
    // The retirement monitor samples this opcode on pipelined commits.
    op_t write_op;
    wire [5:0] unused_retire_opcode = write_op;
    logic use_carry, use_equal, use_greater, use_zero;
    logic wb_direct_t, use_integer, use_byte;
`ifdef VERILATOR
    logic use_left, use_right, wb_set_t, wb_shift_left_t, wb_shift_right_t;
`endif
    logic [31:0] captured_a, captured_b;
    logic prior_a, prior_b;
    // A buffered successor can read operands on the COMMIT edge. Leave
    // both the existing instruction boundary and all exception checks in
    // control. If not admitted these candidates are replaced by DECODE.

    assign dec_ir = in_stage(stage, DECODE) ? ir : fetch_instruction;
    assign decode_pc = in_stage(stage, DECODE) ? pc : fetch_pc;
    assign dec_n = dec_ir[11:8];
    assign dec_m = dec_ir[7:4];

    logic [3:0] n, dst_register, dec_write_base_reg;
    logic [3:0] fetched_a_register, a_register;
    logic fetched_a_from_gbr, a_from_gbr;
    logic [4:0] gpr_dst_index;
    // This is a decoded address, not a reset. Keep the two register banks'
    // complementary selects on the data path instead of inferring SCLR.
    (* altera_attribute = "-name ALLOW_SYNCH_CTRL_USAGE OFF" *)
    logic [4:0] gpr_base_index;
    logic dst_other_bank;
    op_t fp_opcode_tail, fp_decoded, op;
`ifdef VERILATOR
    op_t decoded;
`endif
    size_t dec_size, size;
    logic dec_pre, dec_post, dec_pc_relative, pre, post, pc_relative;
    logic [31:0] dec_b, a, b;
    logic [31:0] direct_b, direct_offset, decode_direct_offset, system_store_value;
    logic [31:20] offset_upper_with_carry;
    logic [4:0] decode_stride, base_update_delta;
    logic [31:0] mac_a_operand, mac_b_operand, mac_offset;
    logic offset_from_reg;
    logic b_from_other_bank, dec_b_is_direct, b_is_direct, dec_system_store, system_store;
    logic [2:0] decode_align_mask, decode_align_base;
    logic [1:0] pc_relative_lane;
    logic pc_operand_carry;
    logic [5:0] unused_pc_p4_lane_high;
    logic [2:0] unused_pc_p4_lane_low;
    logic pc_operand_bit3, pc_operand_page_carry;
    logic [7:0] pc_operand_page_next;
    logic [3:0] effective_array;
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
`ifdef VERILATOR
    logic commit_next;
`endif
    logic issue_capture_next;
    logic wb_arith_t, wb_integer_t, wb_byte_t;
    logic [3:0] wb_cmp_equal, wb_cmp_greater, wb_test_zero;
    logic wb_compare_bytes, wb_test_immediate;
    logic wb_cmp_gt;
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
    logic ccn_register_page, ubc_register_page;
    logic [20:0] operand_low;
    logic [31:20] operand_high, operand_high_carry;
    logic [31:0] pc_operand_address;
    logic [13:2] data_index, dc_index, dc_lookup_index;
    logic data_va25, operand_ram, area7_access;
    logic [31:0] operand_virtual_addr;
    logic [7:0] bus_ic_index;
    logic cache_array, ic_array, cache_data_array, cache_assoc_addr, cache_assoc, ic_array_active, cache_array_barrier;
    logic ic_array_ready, ic_array_complete, data_wait_ic_array, data_wait_ubc, data_wait_memory;
    logic [31:0] ic_array_rdata;
    logic ic_request_page;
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
    logic pc_advance, cache_turn;
    logic fetch_valid, fetch_consume, instruction_capture, serialize_fetch, fetch_read, fetch_read_ready, fetch_response;
    logic fetch_lookup, fetch_cacheable, fetch_flush, redirect, redirect_pending, store_accepted;
    logic data_ready, data_complete, data_bus_request, data_bus_ready, data_bus_response, data_bus_read_line;
    logic early_load, early_store, chain_load, chain_store;
    logic dc_complete, critical_word, refill_busy, refill_chain;
    logic [31:0] dc_prepared_word, refill_word;
    logic refill_issue;
    logic [31:0] prepared_word;
    logic data_request_accepted, data_reply_valid, sq_word_accepted;
    logic execute_memory, execute_fault, tlb_reply_fault;
    logic translation_immediate, ccn_access, data_pair_pending, byte_modify_pending;
    logic [31:0] data_read_word, data_bus_addr, data_bus_wdata;
    logic [14:0] dc_preview;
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
    // dec_control_transfer has already checked the complete encoding.
    // LDC uses 4nmE or 4nFA. LDC.L uses 4nm7 or 4nF6. STC.L
    // shares the 4 group but neither bit 3 nor bit 2 is set.
    wire dec_ldc_register = dec_control_transfer && dec_ir[14] && dec_ir[3];
    assign dec_control_write = dec_control_transfer && dec_ir[14] && (dec_ir[3] || dec_ir[2]);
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

    // Select the update register beside the general opcode decode.
    // Register and memory control transfers and LDS.L use Rn.
    function automatic logic use_m_base(input logic [15:8] high_byte, input logic [3:0] low_bits);
        case (high_byte[15:12])
            4'h0: return low_bits inside {4'hc,4'hd,4'he};
            4'h5, 4'h9, 4'hd: return 1'b1;
            4'h6: return !low_bits[3] && !(&low_bits[1:0]);
            4'h8: return high_byte[11:9] == 3'b010;
            4'hc: return high_byte[11:10] == 2'b01 && !(&high_byte[9:8]);
            4'hf: return low_bits inside {4'h6,4'h8,4'h9};
            default: return 1'b0;
        endcase
    endfunction
    assign dec_write_base_reg = use_m_base(dec_ir[15:8], dec_ir[3:0]) ? dec_m : dec_n;
`ifdef VERILATOR
    always @(posedge clk) if (!core_reset && decode_edge) begin
        assert (use_m_base(dec_ir[15:8], dec_ir[3:0]) == (decoded == LOAD && !dec_sys_load && !dec_control_transfer));
        assert (dec_ldc_register == (decoded == LDC && !fp_format_error));
        assert (dec_control_write == (!fp_format_error && dec_control_transfer && (decoded inside {LDC, LOAD})));
    end
`endif
    assign t = pipe_commit && pipe_compare ? fp_result[0] :
               pipe_commit && wb_t ? wb_t_value : sr[0];
    // RTE restores SR for executing its slot, but the fetch uses the old MD.
    assign fetch_supervisor = supervisor || rte_slot;

    // At COMMIT only a before-instruction breakpoint can block writeback.
    // The global UBC trap also handles after-instruction breaks at ISSUE.
    // An internally initiated restart drains in STOP, never during COMMIT.
    assign gpr_commit = !reset && (in_stage(stage, COMMIT) || pipe_commit) && (sr[28] || !ubc_before);
    assign gpr_write_base = gpr_commit && wb_base;
    assign gpr_write_dst = gpr_commit && wb_gpr;
    assign gpr_read_index[0] = gpr_index(a_register, bank_one);
    // STC of a banked register uses the B port in place of its ordinary
    // operand. Only the instruction class is known ahead of DECODE. Use the
    // current SR bank after any preceding instruction has retired.
    assign gpr_read_index[1] = gpr_index({dec_m[3] && !b_from_other_bank, dec_m[2:0]}, bank_one ^ b_from_other_bank);
    assign r0_active = bank_one ? r0_high : r0_low;
    wire write_base_port = gpr_write_base && !(gpr_write_dst && gpr_dst_index == gpr_base_index);
    // Each copy has one read and one write port. A double write
    // takes both ports, preventing a new decode on that clock.
    (* ramstyle = "M20K, no_rw_check" *) logic [31:0] gpr_second [0:31];
    wire double_write = gpr_write_dst && write_base_port;
    // The overlap interlock is independent of the reset gate on the
    // register file. Reset blocks issue at the final decision below.
    wire dual_retire = (in_stage(stage, COMMIT) || pipe_commit) && (sr[28] || !ubc_before) &&
                       wb_base && wb_gpr && gpr_dst_index != gpr_base_index;
    // The address and result of a postincrement load can be written
    // while executing its decoded successor. No simultaneous third
    // instruction can use either read port on that edge.
    // The prospective producer and both consumer indices are available
    // together one clock before use. Compare here so the execute address
    // adder only waits for registered matches and write enables. These
    // speculative matches are ignored unless the older result retires.
    // Qualify both comparisons on the operand read edge. The overlap
    // classes have their destination class by this edge, including the
    // postincrement on a load into the same physical register. Keep
    // destination priority when both match. Only a retiring predecessor
    // can expose a match to the successor.
    wire bypass_dst = write_gpr || (op == INTEGER && alu_write) ||
                      (op == LOAD && load_gpr);
    wire bypass_base = (op == LOAD && post) || (op == STORE && pre);
    logic dst_a, dst_b, base_a, base_b;
    always_ff @(posedge clk) begin
        dst_a <= bypass_dst && execute_dst == gpr_read_index[0];
        dst_b <= bypass_dst && execute_dst == gpr_read_index[1];
        base_a <= bypass_base && execute_base == gpr_read_index[0];
        base_b <= bypass_base && execute_base == gpr_read_index[1];
    end
    wire second_a = base_a && !dst_a;
    wire second_b = base_b && !dst_b;
`ifdef VERILATOR
    logic check_bypass_dst, check_bypass_base;
    logic [4:0] check_bypass_a, check_bypass_b;
    always @(posedge clk) begin
        check_bypass_dst <= bypass_dst;
        check_bypass_base <= bypass_base;
        check_bypass_a <= gpr_read_index[0];
        check_bypass_b <= gpr_read_index[1];
        if (!core_reset && pipe_commit) begin
            assert (check_bypass_dst == wb_gpr && check_bypass_base == wb_base);
            assert (dst_a == (wb_gpr && gpr_dst_index == check_bypass_a));
            assert (dst_b == (wb_gpr && gpr_dst_index == check_bypass_b));
            assert (base_a == (wb_base && gpr_base_index == check_bypass_a));
            assert (base_b == (wb_base && gpr_base_index == check_bypass_b));
        end
    end
`endif
    // Separate scratch data from issue authority. After its operand edge,
    // a simple operation needs no further GPR access. A load or store
    // uses registered address, write data and base. Late control, MAC and
    // multiplier users retain both operands through the original handoff.
    // Decide who can give up the register read ports directly from
    // the opcode. This runs beside the full decoder and exception logic.
    function automatic logic simple_opcode(input logic [15:0] insn);
        case (insn[15:12])
            4'h0: return (insn[11:0] inside {12'h000,12'h009}) || insn[7:0] == 8'h29 ||
                         (insn[3:0] == 2 && (insn[7] || insn[7:4] <= 4)) ||
                         (insn[3:0] == 10 && (insn[7:4] inside {0,1,2,3,5,6,15}));
            4'h2: return insn[3:2] == 2'b10;
            4'h3: return insn[3:0] inside {0,2,3,6,7,8,12};
            4'h4: return insn[7:0] inside {8'h00,8'h01,8'h20,8'h21};
            4'h6: return insn[3:0] inside {3,7};
            4'h7,4'he: return 1'b1;
            4'h8: return insn[11:8] == 8;
            default: return 1'b0;
        endcase
    endfunction
    // The remaining candidates are memory operations, local branches
    // and well-formed register moves. PR affects only the F...D group.
    function automatic logic other_reader(input logic [15:0] insn, input logic pr_mode);
        case (insn[15:12])
            4'h0: return insn[2] && insn[1:0] != 3;
            4'h1,4'h5,4'h9,4'ha,4'hd: return 1'b1;
            4'h2,4'h6: return !insn[3] && insn[1:0] != 3;
            4'h4: return ((insn[3:0] inside {3,7}) && (insn[7:4] <= 4 || insn[7])) ||
                         ((insn[3:0] inside {2,6}) && (insn[7:4] inside {0,1,2,5,6,15})) ||
                         insn[7:0] == 8'h32;
            4'h8: return insn[11] ? insn[8] : !insn[9];
            4'hc: return !insn[11] && insn[9:8] != 3;
            4'hf: return (insn[3:0] >= 6 && insn[3:0] <= 12) ||
                         (insn[3:0] == 13 && (insn[7:4] <= 1 ||
                          ((insn[7:4] inside {4,5}) && !(pr_mode && insn[8])) ||
                          (!pr_mode && ((insn[7:4] inside {8,9}) || insn[10:4] == 7'h3f))));
            default: return 1'b0;
        endcase
    endfunction
    logic read_successor, simple_integer;
    always_ff @(posedge clk)
        if (decode_edge) begin
            simple_integer <= simple_opcode(dec_ir);
            read_successor <= simple_opcode(dec_ir) || other_reader(dec_ir, fpscr[19]);
        end
    wire advance_operands = !ubc_enabled && !ubc_wait &&
        ((in_stage(stage, EXECUTE) && (read_successor || (op == INTEGER && alu_direct))) ||
         (in_stage(stage, INTEGER_RESULT) && !(|alu_flag_mask[3:1])) ||
         (in_stage(stage, FP_WAIT)) ||
         ((in_stage(stage, DATA_TRANSLATE) || in_stage(stage, DATA_WAIT)) &&
          (op == LOAD || op == STORE)));
    wire operand_capture = in_stage(stage, DECODE) || advance_operands ||
        (ONE_HOT_STAGE ? stage[STAGE_CAPTURE_BIT] : in_stage(stage, ISSUE) || in_stage(stage, COMMIT));
    // Qualify reset once. The write-side collision also includes reset
    // and is reserved for the actual two-port write strobes.
    wire gpr_decode = !reset && operand_capture && !dual_retire;
`ifdef VERILATOR
    always @(posedge clk)
        assert (gpr_decode == (!reset && operand_capture && !double_write));
`endif
`ifdef VERILATOR
    always @(posedge clk) if (!core_reset) begin
        assert (!decode_edge || operand_capture);
        if (pipe_issue) assert (gpr_decode && advance_operands);
        if (advance_operands) begin
            assert (!(op inside {MAC,MULTIPLY,LDS,LDC,SET_T}));
            assert (!control_from_register);
        end
    end
`endif
    wire write_first = gpr_write_dst || write_base_port;
    // A valid first-port write implies gpr_commit. Keep reset and trap
    // gating on the write enables and select the payload independently.
    wire [4:0] first_index = wb_gpr ? gpr_dst_index : gpr_base_index;
    // MOVA always uses ordinary COMMIT. Only the arithmetic and common
    // result latches can forward to a concurrent execute.
    wire [31:0] pipe_value = wb_is_arith ? wb_arith_value : wb_common_value;
    wire [31:0] first_data = wb_gpr ? wb_value : writeback_base;
    wire [4:0] gpr_addr_a = double_write ? gpr_base_index : gpr_read_index[0];
    wire [4:0] gpr_addr_b = double_write ? gpr_base_index : gpr_read_index[1];
    logic [31:0] gpr_a_q, gpr_b_q;
    logic gpr_use_gbr, forward_a, forward_b;
    logic [31:0] gpr_a_hold, gpr_b_hold;
    always @(posedge clk) begin
        if (write_first) begin
            gpr_upper[first_index] <= first_data[31:3];
            gpr_second[first_index] <= first_data;
        end
    end
    always @(posedge clk) begin
        if (double_write) begin
            gpr_upper[gpr_addr_a] <= writeback_base[31:3];
            gpr_second[gpr_addr_b] <= writeback_base;
        end else if (gpr_decode) begin
            gpr_a_q[31:3] <= gpr_upper[gpr_addr_a];
            gpr_b_q <= gpr_second[gpr_addr_b];
        end
    end
    // A simultaneous destination and base update names distinct rows.
    // A same-edge read of a written row is covered by forward_a.
    for (genvar slot = 0; slot < 32; ++slot) begin : operand_a_low
        always @(posedge clk) begin
            if (write_first && first_index == 5'(slot))
                gpr_offset[slot] <= first_data[2:0];
            else if (double_write && gpr_base_index == 5'(slot))
                gpr_offset[slot] <= writeback_base[2:0];
        end
    end
    always @(posedge clk) begin
        if (!double_write && gpr_decode)
            gpr_a_q[2:0] <= gpr_offset[gpr_read_index[0]];
    end
    always_ff @(posedge clk) begin
        // A port needs at most one saved value. Resolve the simultaneous
        // write and GBR selection at the read edge. When the following
        // EXECUTE stalls, promote its older bypass to the same register.
        if (gpr_decode) begin
            gpr_use_gbr <= a_from_gbr;
            forward_a <= a_from_gbr || (write_first && first_index == gpr_read_index[0]);
            forward_b <= write_first && first_index == gpr_read_index[1];
            gpr_a_hold <= a_from_gbr ? gbr : first_data;
            gpr_b_hold <= first_data;
        end else begin
            if (prior_a && !gpr_use_gbr) begin
                forward_a <= 1'b1;
                gpr_a_hold <= second_a ? writeback_base : pipe_value;
            end
            if (prior_b) begin
                forward_b <= 1'b1;
                gpr_b_hold <= second_b ? writeback_base : pipe_value;
            end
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
    // RAM forwarding covers a writer two stages back. The immediately
    // preceding writer has a registered result and may take priority.
    assign captured_a = forward_a ? gpr_a_hold : gpr_a_q;
    assign captured_b = forward_b ? gpr_b_hold : gpr_b_q;
    assign prior_a = pipe_commit && (base_a || dst_a);
    assign prior_b = pipe_commit && (base_b || dst_b);
    assign gpr_read_data[0] = prior_a && !gpr_use_gbr ?
                              (second_a ? writeback_base : pipe_value) : captured_a;
    assign gpr_read_data[1] = prior_b ? (second_b ? writeback_base : pipe_value) : captured_b;
`ifdef VERILATOR
    // A held operand is replaced on the next decode. A double write can
    // block both ports but cannot retire another bypass on the next edge.
    assert property (@(posedge clk) disable iff (core_reset)
        pipe_commit && !gpr_decode |=> !pipe_commit);
`endif
    initial begin
        for (int i=0; i<32; ++i) begin
            gpr_upper[i] = '0;
            gpr_offset[i] = '0;
            gpr_second[i] = '0;
        end
        r0_low='0;
        r0_high='0;
        r15='0;
    end


    // Simulation view for the architectural comparison and debug probes.
    // synthesis translate_off
    /* verilator lint_off UNUSEDSIGNAL */
    logic [31:0] gpr [0:15];
    wire [31:0] gpr_storage [0:31];
    for (genvar slot = 0; slot < 32; ++slot) begin : storage_view
        assign gpr_storage[slot] = {gpr_upper[slot], gpr_offset[slot]};
        always @(posedge clk) if (!core_reset)
            assert (gpr_storage[slot] == gpr_second[slot]);
    end
    always @(posedge clk) if (!core_reset && double_write)
        assert (write_first && first_index != gpr_base_index);
    /* verilator lint_on UNUSEDSIGNAL */
    for (genvar r = 0; r < 16; ++r) begin : active_view
        assign gpr[r] = gpr_storage[gpr_index(4'(r), bank_one)];
    end
    // synthesis translate_on

    fes_sh4_integer integer_extra (
        .clk, .capture(decode_edge), .instruction(dec_ir), .recognized(alu_recognized), .use_r0(alu_r0),
        .decode_dt(alu_decode_dt), .direct(alu_direct), .execute(in_stage(stage, EXECUTE)),
        .lhs(a), .rhs(b), .flags({sr[9:8], t}),
        .compare_bytes(alu_compare_bytes), .test_immediate(alu_test_immediate),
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
    assign a = gpr_read_data[0];
    // Resolve the immediate and the RAM path in parallel with the
    // preceding writer. A direct operand always overrides forwarding.
    (* keep *) wire forward_operand_b = prior_b && !b_is_direct;
    assign b = forward_operand_b ? (second_b ? writeback_base : pipe_value) :
               b_is_direct ? direct_b : captured_b;
`ifdef VERILATOR
    always @(posedge clk) if (!core_reset && in_stage(stage, EXECUTE))
        assert (b == (b_is_direct ? direct_b : gpr_read_data[1]));
`endif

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
            16'h0008, 16'h0018, 16'he???, 16'h7???, 16'h88??: result.literal_valid = 1'b1;
            16'h0?c3, 16'hc0??, 16'hc1??, 16'hc2??, 16'hc4??, 16'hc5??, 16'hc6??,
            16'h80??, 16'h81??, 16'h84??, 16'h85??: result.from_r0 = 1'b1;
            16'h0?02, 16'h0?12, 16'h0?22, 16'h0?32, 16'h0?42, 16'h0?3a, 16'h0?fa,
            16'h4?03, 16'h4?13, 16'h4?23, 16'h4?33, 16'h4?43, 16'h4?32, 16'h4?f2:
                result.control_select = 1'b1;
            default: ;
        endcase
        return result;
    endfunction

    // Resolve fixed displacements and width-dependent integer predecrements
    // beside IR. R0 and FPSCR still supply their current values at DECODE.
    function automatic direct_offset_decode_t decode_offset(input logic [15:0] opcode);
        direct_offset_decode_t result;
        logic push_register, push_memory, push_group;
        result = '0;
        // These modes are disjoint from all literal offsets. Keep the
        // dynamic selects out of the displacement priority chain.
        result.from_r0 = (opcode[15:12] == 4'h0 && opcode[2] && !(&opcode[1:0])) ||
                         opcode[15:10] == 6'b110011 ||
                         (opcode[15:12] == 4'hf && opcode[3:1] == 3'b011);
        result.fp_predecrement = opcode[15:12] == 4'hf && opcode[3:0] == 4'hb;

        // STC.L and STS.L share a four-byte push. Decode the register
        // group separately so the opcode mux does not feed a wide list
        // of full-pattern comparisons on every sign-extended bit.
        push_group = opcode[0] ?
            (opcode[7] || opcode[6:4] <= 3'd4) :
            (opcode[7:4] inside {4'h0,4'h1,4'h2,4'h3,4'h5,4'h6,4'hf});
        push_register = opcode[15:12] == 4'h4 && opcode[3:1] == 3'b001 && push_group;
        push_memory = opcode[15:12] == 4'h2 && opcode[3:2] == 2'b01 && !(&opcode[1:0]);
        casez (opcode)
            16'ha???, 16'hb???: result.literal = {opcode[11:0], 1'b0};
            16'h89??, 16'h8b??, 16'h8d??, 16'h8f??: result.literal = {{4{opcode[7]}}, opcode[7:0], 1'b0};
            16'hc0??, 16'hc4??: result.literal = {5'b0, opcode[7:0]};
            16'hc1??, 16'hc5??: result.literal = {4'b0, opcode[7:0], 1'b0};
            16'hc2??, 16'hc6??: result.literal = {3'b0, opcode[7:0], 2'b00};
            16'h1???, 16'h5???: result.literal = {7'b0, opcode[3:0], 2'b00};
            16'h80??, 16'h81??, 16'h84??, 16'h85??:
                result.literal = opcode[8] ? {8'b0, opcode[3:0], 1'b0} : {9'b0, opcode[3:0]};
            16'h9???: result.literal = {4'b0, opcode[7:0], 1'b0};
            16'hd???, 16'hc7??: result.literal = {3'b0, opcode[7:0], 2'b00};
            default: ;
        endcase
        // Predecrements are disjoint from the positive displacements
        // and signed branches above. Their low pairs are 11, 10 or 00
        // for byte, word or longword stores respectively.
        result.literal |= {{11{push_register || push_memory}},
                           push_memory && !opcode[1], push_memory && opcode[1:0] == 2'b00};
        return result;
    endfunction

    assign dec_control_reg = decode_control_reg({dec_ir[15:12], dec_ir[7:0]});
    // Decode the direct source beside the instruction word. Dynamic values
    // still come from the architectural registers on the DECODE edge.
    assign dec_b_is_direct = alu_decode_dt || direct_b_decode.literal_valid || direct_b_decode.from_r0 ||
                             direct_b_decode.control_select || alu_r0;
    // Data selection is independent of permission. Only dec_b_is_direct
    // can route this operand. Banked STC uses the other GPR port instead.
    // Codes 0 and 4 share the low-byte control register encoding. DT,
    // CLRT and SETT have bit 1 clear and use bit 4 as their whole value.
    function automatic logic [31:0] direct_operand(input logic [11:0] insn);
        logic ctrl_source, special3;
        ctrl_source = !insn[11] && !insn[9] && insn[1];
        special3 = insn[3] || (insn[10] && !insn[0]);
        return ({32{insn[9] || (insn[11] && insn[8])}} &
                {{24{insn[7] && (insn[9] || !insn[10])}}, insn[7:0]}) |
               {31'b0, !insn[11] && !insn[9] && !insn[1] && insn[4]} |
               ({32{(insn[11] && !insn[9] && !insn[8]) ||
                    (ctrl_source && insn[7:4] == 4'hc)}} & r0_active) |
               ({32{ctrl_source && insn[7:4] == 0}} & sr) |
               ({32{ctrl_source && insn[7:4] == 1}} & gbr) |
               ({32{ctrl_source && insn[7:4] == 2}} & vbr) |
               ({32{ctrl_source && insn[7:4] == 3 && !special3}} & ssr) |
               ({32{ctrl_source && insn[7:4] == 3 && special3}} & sgr) |
               ({32{ctrl_source && insn[7:4] == 4}} & spc) |
               ({32{ctrl_source && insn[7:4] == 15}} & dbr);
    endfunction
    assign dec_b = direct_operand({dec_ir[15:13], dec_ir[11], dec_ir[7:0]});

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
    // Decode the operation from the fetch register. Keep the unqualified
    // result beside IR so a serialized DECODE can use it even if the cache
    // has advanced. FPSCR may change at COMMIT, so apply precision faults
    // on the original decode edge. The integer unit still selects its
    // detailed controls independently.
    function automatic op_t static_operation(input logic [15:0] insn);
        casez (insn)
            // SH7091 treats the undocumented zero word as a NOP too.
            16'h0000, 16'h0009: return NOP;
            16'h001b: return SLEEP;
            16'h0008, 16'h0018: return SET_T;
            16'h000b: return RETURN_OP;
            16'h0038: return LDTLB;
            16'h4?0e, 16'h4?1e, 16'h4?2e, 16'h4?3e, 16'h4?4e, 16'h4?fa,
            16'b0100_????_1???_1110: return LDC;
            16'h0?02, 16'h0?12, 16'h0?22, 16'h0?32, 16'h0?42, 16'h0?3a, 16'h0?fa,
            16'b0000_????_1???_0010: return MOV;
            16'h4?07, 16'h4?17, 16'h4?27, 16'h4?37, 16'h4?47, 16'h4?f6,
            16'b0100_????_1???_0111: return LOAD;
            16'h4?03, 16'h4?13, 16'h4?23, 16'h4?33, 16'h4?43, 16'h4?32, 16'h4?f2,
            16'b0100_????_1???_0011: return STORE;
            16'h002b: return RTE;
            16'hc3??: return TRAPA;
            16'h0?29: return MOV_T;
            16'h0028: return CLRMAC;
            16'h0??f, 16'h4??f: return MAC;
            16'h3??5, 16'h3??d, 16'h0??7, 16'h2??e, 16'h2??f: return MULTIPLY;
            16'h4?0a, 16'h4?1a, 16'h4?2a, 16'h4?5a, 16'h4?6a: return LDS;
            16'h0?0a, 16'h0?1a, 16'h0?2a, 16'h0?5a, 16'h0?6a: return STS;
            16'h4?06, 16'h4?16, 16'h4?26, 16'h4?56, 16'h4?66: return LOAD;
            16'h4?02, 16'h4?12, 16'h4?22, 16'h4?52, 16'h4?62: return STORE;
            16'he???, 16'h6??3: return MOV;
            16'h7???, 16'h3??c: return ADD;
            16'h3??8: return SUB;
            16'h3??e: return ADDC;
            16'h3??a: return SUBC;
            16'h2??9: return AND_OP;
            16'h2??b: return OR_OP;
            16'h2??a: return XOR_OP;
            16'h6??7: return NOT_OP;
            16'h3??0, 16'h88??: return EQ;
            16'h3??2: return HS;
            16'h3??3: return GE;
            16'h3??6: return HI;
            16'h3??7: return GT;
            16'h2??8: return TST;
            16'h4?00, 16'h4?20: return SHLL;
            16'h4?01: return SHLR;
            16'h4?21: return SHAR;
            16'h4?2b: return JMP;
            16'h4?0b: return CALL;
            16'h0?23: return BRAF;
            16'h0?03: return BSRF;
            16'ha???: return BR;
            16'hb???: return BSR;
            16'h89??: return BT;
            16'h8b??: return BF;
            16'h8d??: return BTS;
            16'h8f??: return BFS;
            16'h6??0, 16'h6??1, 16'h6??2, 16'h6??4, 16'h6??5, 16'h6??6,
            16'h0??c, 16'h0??d, 16'h0??e, 16'hc4??, 16'hc5??, 16'hc6??,
            16'h84??, 16'h85??, 16'h5???, 16'h9???, 16'hd???: return LOAD;
            16'h2??0, 16'h2??1, 16'h2??2, 16'h2??4, 16'h2??5, 16'h2??6,
            16'h0??4, 16'h0??5, 16'h0??6, 16'hc0??, 16'hc1??, 16'hc2??,
            16'h80??, 16'h81??, 16'h1???: return STORE;
            16'h0?83: return PREF;
            16'h0?93: return OCBI;
            16'h0?a3: return OCBP;
            16'h0?b3: return OCBWB;
            16'h0?c3: return MOVCA;
            16'h4?1b: return TAS;
            16'hcc??, 16'hcd??, 16'hce??, 16'hcf??: return MEMORY_BYTE;
            16'hc7??: return MOVA;
            16'h3??f, 16'h3??b, 16'h3??4, 16'h2??c, 16'h2??7, 16'h2??d,
            16'h6??8, 16'h6??9, 16'h6??a, 16'h6??b, 16'h6??c, 16'h6??d, 16'h6??e, 16'h6??f,
            16'h4?10, 16'h4?11, 16'h4?15, 16'h0019, 16'h0058, 16'h0048,
            16'hc8??, 16'hc9??, 16'hca??, 16'hcb??, 16'h4??c, 16'h4??d,
            16'h4?04, 16'h4?05, 16'h4?24, 16'h4?25, 16'h4?08, 16'h4?09,
            16'h4?18, 16'h4?19, 16'h4?28, 16'h4?29: return INTEGER;
            16'hf???: return decode_fp_tail(insn[11:0]);
            default: return BAD;
        endcase
    endfunction
    op_t fetch_op, held_op, resolved_op;
    assign fetch_op = static_operation(fetch_instruction);
    always_ff @(posedge clk)
        if (instruction_capture)
            held_op <= fetch_op;
    assign resolved_op = in_stage(stage, DECODE) ? held_op : fetch_op;
`ifdef VERILATOR
    // Compare the held class to the actual retained word, and the integer
    // encodings to the secondary decoder on every accepted decode.
    assign decoded = resolved_op == INTEGER ? BAD : resolved_op;
    always @(posedge clk) if (!core_reset && decode_edge)
        assert (resolved_op == static_operation(dec_ir));
`endif

    // Register and memory controls still observe the selected instruction.
    always_comb begin
        dec_sys_load = 1'b0;
        dec_fp_mem = 1'b0;
        dec_control_transfer = 1'b0;
        dec_size = BYTE;
        dec_pre = 1'b0;
        dec_post = 1'b0;
        dec_pc_relative = 1'b0;
        dec_system_store = 1'b0;

        casez (dec_ir)
            16'h4?0e, 16'h4?1e, 16'h4?2e, 16'h4?3e, 16'h4?4e, 16'h4?fa,
            16'b0100_????_1???_1110: begin
                dec_control_transfer = 1'b1;
            end
            16'h0?02, 16'h0?12, 16'h0?22, 16'h0?32, 16'h0?42, 16'h0?3a, 16'h0?fa,
            16'b0000_????_1???_0010: begin
                dec_control_transfer = 1'b1;
            end
            16'h4?07, 16'h4?17, 16'h4?27, 16'h4?37, 16'h4?47, 16'h4?f6,
            16'b0100_????_1???_0111: begin
                dec_control_transfer = 1'b1;
                dec_size = LONGWORD;
                dec_post = 1'b1;
            end
            16'h4?03, 16'h4?13, 16'h4?23, 16'h4?33, 16'h4?43, 16'h4?32, 16'h4?f2,
            16'b0100_????_1???_0011: begin
                dec_control_transfer = 1'b1;
                dec_size = LONGWORD;
                dec_pre = 1'b1;
            end
            16'h0??f, 16'h4??f: begin
                dec_size = dec_ir[14] ? WORD : LONGWORD;
            end
            16'h4?06, 16'h4?16, 16'h4?26, 16'h4?56, 16'h4?66: begin
                dec_size = LONGWORD;
                dec_post = 1'b1;
                dec_sys_load = 1'b1;
            end
            16'h4?02, 16'h4?12, 16'h4?22, 16'h4?52, 16'h4?62: begin
                dec_size = LONGWORD;
                dec_pre = 1'b1;
                dec_system_store = 1'b1;
            end

            16'hf??6, 16'hf??8, 16'hf??9: begin
                dec_fp_mem = 1'b1;
                dec_size = fpscr[20] ? QUADWORD : LONGWORD;
                dec_post = dec_ir[3:0] == 4'h9;
            end
            16'hf??7, 16'hf??a, 16'hf??b: begin
                dec_fp_mem = 1'b1;
                dec_size = fpscr[20] ? QUADWORD : LONGWORD;
                dec_pre = dec_ir[3:0] == 4'hb;
            end
            16'h6??0, 16'h6??1, 16'h6??2, 16'h6??4, 16'h6??5, 16'h6??6: begin
                dec_size = size_t'(dec_ir[1:0]);
                dec_post = dec_ir[2];
            end
            16'h2??0, 16'h2??1, 16'h2??2, 16'h2??4, 16'h2??5, 16'h2??6: begin
                dec_size = size_t'(dec_ir[1:0]);
                dec_pre = dec_ir[2];
            end
            16'h0??4, 16'h0??5, 16'h0??6, 16'h0??c, 16'h0??d, 16'h0??e: begin
                dec_size = size_t'(dec_ir[1:0]);
            end
            16'h0?c3: begin
                dec_size = LONGWORD;
            end
            16'hc0??, 16'hc1??, 16'hc2??, 16'hc4??, 16'hc5??, 16'hc6??: begin
                dec_size = size_t'(dec_ir[9:8]);
            end
            16'h1???, 16'h5???: begin
                dec_size = LONGWORD;
            end
            default: ;
        endcase

        // Byte and word displacement forms place the register in a different field.
        casez (dec_ir)
            16'h80??, 16'h81??, 16'h84??, 16'h85??: begin
                dec_size = dec_ir[8] ? WORD : BYTE;
            end
            16'h9???, 16'hd???, 16'hc7??: begin
                dec_size = dec_ir[15:12] == 4'h9 ? WORD : LONGWORD;
                dec_pc_relative = 1'b1;
            end
            default: ;
        endcase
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
    // PC and GBR displacements are scaled by the access width. A
    // PC-relative longword already uses an aligned base. Decode these
    // cases independently of the general offset and size logic.
    function automatic logic base_aligned(input logic [15:8] opcode,
                                          input logic pc_odd, input logic [1:0] gbr_low);
        casez (opcode)
            8'h9?: return !pc_odd;
            8'hc1, 8'hc5: return !gbr_low[0];
            8'hc2, 8'hc6: return gbr_low == 2'b00;
            default: return 1'b1;
        endcase
    endfunction
    wire [2:0] decode_pc_base = dec_size == WORD ? {~decode_pc[2], decode_pc[1:0]} : {~decode_pc[2], 2'b00};
`ifdef VERILATOR
    always @(posedge clk) if (!core_reset && decode_edge && (dec_pc_relative || a_from_gbr))
        assert (base_aligned(dec_ir[15:8], decode_pc[0], gbr[1:0]) ==
                (((dec_pc_relative ? decode_pc_base : gbr[2:0]) & decode_align_mask) == decode_align_base));
`endif
    assign aligned = align_register ? (gpr_read_data[0][2:0] & align_mask) == align_base : align_nonregister;

    // A predecrement offset is a whole access width, so it leaves the
    // alignment equation above unchanged modulo that width.
    assign decode_stride = 5'b00001 << dec_size;
    assign decode_direct_offset = {{19{direct_offset_decode.literal[12]}}, direct_offset_decode.literal} |
                                  ({32{direct_offset_decode.from_r0}} & r0_active) |
                                  ({32{direct_offset_decode.fp_predecrement}} & (fpscr[20] ? -32'd8 : -32'd4));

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
    // Resolve the low carry at bit 20 so the page and address select
    // can start while the high candidates use their own carry chains.
    assign operand_low = {1'b0, a[19:0]} + {1'b0, direct_offset[19:0]};
    assign operand_high = a[31:20] + direct_offset[31:20];
    assign operand_high_carry = a[31:20] + offset_upper_with_carry;
    assign pc_operand_address = {pc_plus_four[31:2], pc_relative_lane} + direct_offset;
    assign effective_addr = pc_relative ? pc_operand_address :
                            {operand_low[20] ? operand_high_carry : operand_high, operand_low[19:0]};
    assign effective_region = pc_relative ? classify_operand_region(pc_operand_address[31:26]) :
                              operand_low[20] ? classify_operand_region(operand_high_carry[31:26]) :
                                                classify_operand_region(operand_high[31:26]);

    // Check a possible P4 page beside the address sum. If the required
    // sum bit is zero, the carry into the next bit must be lhs OR rhs.
    // If it is one, the carry must be lhs AND rhs. Checking these local
    // equalities plus the actual low carry avoids a second full adder.
    // The two register pages differ only at bit 21, affecting bits 21:22.
    function automatic logic [5:0] p4_parts(input logic [31:0] lhs, rhs);
        logic [31:6] expected, incoming, matches_ccn;
        logic [31:6] ccn_bits;
        ccn_bits = CCN_PAGE;
        expected = lhs[31:6] ^ rhs[31:6] ^ ccn_bits;
        incoming[6] = ({1'b0, lhs[5:0]} + {1'b0, rhs[5:0]}) >= 7'd64;
        incoming[31:7] = (lhs[30:6] & rhs[30:6]) | ((lhs[30:6] | rhs[30:6]) & ~ccn_bits[30:6]);
        matches_ccn = ~(expected ^ incoming);
        return {&matches_ccn[31:23], &matches_ccn[20:15], &matches_ccn[14:9], &matches_ccn[8:6],
                &matches_ccn[22:21], !matches_ccn[21] && (expected[22] == (lhs[21] && rhs[21]))};
    endfunction

    logic [5:0] p4_match;
    wire [31:0] p4_base = pc_relative ? {pc_plus_four[31:2], pc_relative_lane} : a;
    assign ccn_register_page = (&p4_match[5:2]) && p4_match[1];
    assign ubc_register_page = (&p4_match[5:2]) && p4_match[0];
`ifdef VERILATOR
    always @(posedge clk) if (!core_reset && in_stage(stage, DATA_TRANSLATE)) begin
        assert ({ccn_register_page, ubc_register_page} == classify_p4_page(data_addr[31:6]));
    end
`endif
    assign {pc_operand_carry, unused_pc_p4_lane_high, pc_operand_bit3, unused_pc_p4_lane_low} =
        {1'b0, pc_plus_four[9:2], pc_relative_lane} + {1'b0, direct_offset[9:0]};

    // Decode the four logic truth bits directly from the instruction.
    // The full opcode and FP format paths are independent of these six
    // integer operations. MOV includes STC through the direct operand.
    function automatic logic [3:0] logic_opcode(input logic [15:0] insn);
        casez (insn)
            16'h0?02, 16'h0?12, 16'h0?22, 16'h0?32, 16'h0?42, 16'h0?3a, 16'h0?fa,
            16'b0000_????_1???_0010, 16'he???, 16'h6??3: return 4'b1010;
            16'h4?0e, 16'h4?1e, 16'h4?2e, 16'h4?3e, 16'h4?4e, 16'h4?fa,
            16'b0100_????_1???_1110: return 4'b1100;
            16'h2??9: return 4'b1000;
            16'h2??b: return 4'b1110;
            16'h2??a: return 4'b0110;
            16'h6??7: return 4'b0101;
            default:  return 4'b0000;
        endcase
    endfunction
`ifdef VERILATOR
    // Preselect the per-bit logic operation on the same edge as op.
    // The pair {a,b} then selects one of four truth-table entries.
    function automatic logic [3:0] logic_bits(input op_t operation);
        case (operation)
            MOV:    return 4'b1010;
            LDC:    return 4'b1100;
            AND_OP: return 4'b1000;
            OR_OP:  return 4'b1110;
            XOR_OP: return 4'b0110;
            NOT_OP: return 4'b0101;
            default:return 4'b0000;
        endcase
    endfunction
    always @(posedge clk) if (!core_reset && decode_edge) begin
        assert (logic_opcode(dec_ir) == (fp_format_error ? 4'b0 : logic_bits(decoded)));
        assert (((dec_ir & 16'hf0ff) == 16'h0029) == (decoded == MOV_T));
        assert (((dec_ir & 16'hf0ff) inside {16'h000a,16'h001a,16'h002a,16'h005a,16'h006a}) == (decoded == STS));
        assert (((dec_ir & 16'hf0df) == 16'h4000) == (decoded == SHLL));
        assert (((dec_ir & 16'hf0df) == 16'h4001) == (decoded inside {SHLR, SHAR}));
        assert (((dec_ir & 16'hf0ff) == 16'h4021) == (decoded == SHAR));
        assert ((resolved_op == BAD) == (decoded == BAD && !alu_recognized));
        assert ((simple_opcode(dec_ir) || other_reader(dec_ir, fpscr[19])) ==
                (!fp_format_error && (decoded inside {NOP,MOV,ADD,SUB,AND_OP,OR_OP,XOR_OP,NOT_OP,MOV_T,
                    EQ,HS,GE,HI,GT,TST,SHLL,SHLR,SHAR,STS,BR,BTS,BFS,BT,BF,FLOAT_OP,LOAD,STORE})));
        assert (simple_opcode(dec_ir) == (!fp_format_error &&
                (decoded inside {NOP,MOV,ADD,SUB,AND_OP,OR_OP,XOR_OP,NOT_OP,MOV_T,
                    EQ,HS,GE,HI,GT,TST,SHLL,SHLR,SHAR,STS})));
        assert (!alu_recognized || (!fp_format_error && decoded == BAD));
        assert (resolved_op == (decoded == BAD && alu_recognized ? INTEGER : decoded));
        assert (alu_recognized == (!fp_format_error && resolved_op == INTEGER));
    end
`endif
    logic [3:0] logic_table;
    logic result_t, result_system, result_left, result_right, result_sign;
    logic result_integer;
    always_ff @(posedge clk) if (decode_edge) begin
        logic_table <= logic_opcode(dec_ir);
        result_t <= (dec_ir & 16'hf0ff) == 16'h0029;
        result_system <= (dec_ir & 16'hf0ff) inside {16'h000a,16'h001a,16'h002a,16'h005a,16'h006a};
        result_left <= (dec_ir & 16'hf0df) == 16'h4000;
        result_right <= (dec_ir & 16'hf0df) == 16'h4001;
        result_sign <= (dec_ir & 16'hf0ff) == 16'h4021;
        result_integer <= alu_recognized;
    end
    wire [31:0] logic_word;
    for (genvar nbit=0; nbit<32; ++nbit) begin : bit_logic
        assign logic_word[nbit] = logic_table[{a[nbit],b[nbit]}];
    end
    assign value = logic_word | {31'b0, result_t && t} |
                   ({32{result_system}} & sys_value) |
                   ({32{result_left}} & {a[30:0],1'b0}) |
                   {result_sign && a[31], {31{result_right}} & a[31:1]};
    // The integer unit drives the same result bus on its extra cycle.
    wire select_integer = in_stage(stage, INTEGER_RESULT) || result_integer;
`ifdef VERILATOR
    wire [31:0] execute_write_value = select_integer ? alu_result :
                                       chain_load ? prepared_word : value;
    logic [31:0] reference_logic;
    always_comb begin
        case (op)
            MOV: reference_logic = b;
            LDC: reference_logic = a;
            MOV_T: reference_logic = {31'b0, t};
            STS: reference_logic = sys_value;
            AND_OP: reference_logic = a & b;
            OR_OP: reference_logic = a | b;
            XOR_OP: reference_logic = a ^ b;
            NOT_OP: reference_logic = ~b;
            SHLL: reference_logic = {a[30:0],1'b0};
            SHLR, SHAR: reference_logic = {op == SHAR && a[31],a[31:1]};
            default: reference_logic = '0;
        endcase
    end
    always @(posedge clk) if (!core_reset && in_stage(stage, EXECUTE)) begin
        assert (value == reference_logic && result_integer == (op == INTEGER));
        assert (execute_write_value == (op == INTEGER ? alu_result :
                chain_load ? prepared_word : reference_logic));
    end
`endif

    always_comb begin
        target = pc_operand_address;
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
                write_t = op inside {ADDC, SUBC, SHLL, SHLR, SHAR};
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

    // Immediate branches use the existing PC-relative address adder.
    // BRAF and BSRF are always taken and delayed. Select their sum
    // directly at the slot register, outside the jump and T-bit muxes.
    wire [31:0] slot_target = offset_from_reg ? pc_plus_four + a :
                              taken ? target : pc_plus_four;
`ifdef VERILATOR
    always @(posedge clk) if (!core_reset && in_stage(stage, EXECUTE) && control) begin
        assert (offset_from_reg == (op inside {BRAF,BSRF}));
        assert (!pc_relative && pc_operand_address == pc_plus_four + direct_offset);
        if (!delayed) assert (op inside {BT,BF});
        if (offset_from_reg) assert (taken && delayed);
    end
`endif
    // Capture each byte comparison and the independent carry at EXECUTE.
    // COMMIT selects the T result using the held opcode and write permission.
    // The register-file outputs no longer feed a full-width compare followed
    // by the status writeback mux on the same edge.
    // Bias just the most significant byte for signed order. The same
    // lexicographic reduction can then serve GE/GT and HS/HI in COMMIT.
    wire signed_order = op inside {GT, GE};
    for (genvar lane = 0; lane < 4; ++lane) begin : compare_flags
        wire [7:0] lhs = a[lane*8+:8];
        wire [7:0] rhs = b[lane*8+:8];
        wire [7:0] bias = {lane == 3 && signed_order, 7'b0};
        always_ff @(posedge clk) if (in_stage(stage, EXECUTE)) begin
            wb_cmp_equal[lane] <= lhs == rhs;
            wb_cmp_greater[lane] <= (lhs ^ bias) > (rhs ^ bias);
            wb_test_zero[lane] <= (lhs & rhs) == 0;
        end
    end
    always_ff @(posedge clk) if (in_stage(stage, EXECUTE)) begin
        wb_arith_t <= arithmetic[32] ^ arith_subtract;
        wb_compare_bytes <= alu_compare_bytes;
        wb_test_immediate <= alu_test_immediate;
        // Forward the selected single-bit result to the next branch.
        wb_direct_t <= (op == SHLL && a[31]) || ((op inside {SHLR, SHAR}) && a[0]) ||
                       (op == SET_T && direct_b[0]);
`ifdef VERILATOR
        wb_shift_left_t <= a[31];
        wb_shift_right_t <= a[0];
`endif
    end
    always_ff @(posedge clk) begin
        if (in_stage(stage, EXECUTE) || in_stage(stage, INTEGER_RESULT))
            wb_integer_t <= alu_flag_value[0];
        if (in_stage(stage, BYTE_MODIFY))
            wb_byte_t <= (op == TAS ? wb_value[7:0] : byte_result) == 0;
    end
    assign wb_cmp_gt = wb_cmp_greater[3] ||
        (wb_cmp_equal[3] && wb_cmp_greater[2]) || (&wb_cmp_equal[3:2] && wb_cmp_greater[1]) ||
        (&wb_cmp_equal[3:1] && wb_cmp_greater[0]);
    // A following BT/BF can use the forwarded flag in EXECUTE.
    assign wb_t_value =
        (use_carry && wb_arith_t) ||
        (use_equal && (&wb_cmp_equal)) ||
        (use_greater && wb_cmp_gt) ||
        (use_zero && (&wb_test_zero)) ||
        wb_direct_t ||
        (use_integer && (wb_integer_t || (wb_compare_bytes && (|wb_cmp_equal)) ||
                         (wb_test_immediate && (&wb_test_zero)))) ||
        (use_byte && wb_byte_t);
`ifdef VERILATOR
    logic wb_cmp_unsigned_greater, wb_cmp_signed_greater;
    always_ff @(posedge clk) if (in_stage(stage, EXECUTE)) begin
        wb_cmp_unsigned_greater <= a > b;
        wb_cmp_signed_greater <= $signed(a) > $signed(b);
    end
    logic reference_t;
    always_comb begin
        case (write_op)
            ADDC, SUBC: reference_t = wb_arith_t;
            EQ: reference_t = &wb_cmp_equal;
            HS: reference_t = wb_cmp_unsigned_greater || (&wb_cmp_equal);
            GE: reference_t = wb_cmp_signed_greater || (&wb_cmp_equal);
            HI: reference_t = wb_cmp_unsigned_greater;
            GT: reference_t = wb_cmp_signed_greater;
            TST: reference_t = &wb_test_zero;
            SHLL: reference_t = wb_shift_left_t;
            SHLR, SHAR: reference_t = wb_shift_right_t;
            SET_T: reference_t = direct_b[0];
            INTEGER: reference_t = wb_integer_t ||
                (wb_compare_bytes && (|wb_cmp_equal)) ||
                (wb_test_immediate && (&wb_test_zero));
            TAS, MEMORY_BYTE: reference_t = wb_byte_t;
            default: reference_t = 1'b0;
        endcase
    end
    always @(posedge clk) if (!core_reset && (pipe_commit || in_stage(stage, COMMIT)))
        assert (wb_t_value == reference_t);
`endif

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
    assign fp_decoded = dec_ir[15:12] == 4'hf ? fp_opcode_tail : BAD;
    assign dec_fp_pair = fp_decoded == FLOAT_TRIG ? 1'b1 :
                         fp_decoded == FLOAT_ARITH ? fpscr[19] :
                         dec_ir[3:0] == 4'hd ? (dec_ir[7:4] inside {4'h4, 4'h5}) && fpscr[19] : fpscr[20];
    // The pair bit selects the asynchronous RAM bank. Derive it from
    // the opcode fields directly, separately from the semantic opcode.
    // The low D group contains unary ops, vector ops and FSCA.
    function automatic logic read_fr_pair(input logic [9:0] insn, input logic floating, precision_pair, size_pair);
        if (insn[3:0] == 4'hd)
            return (precision_pair && (insn[7:5] == 3'b010 || (floating && insn[5] && !(&insn[7:6])))) ||
                   (floating && insn[7:5] == 3'b111 && !(insn[4] && (&insn[9:8])));
        return floating && (insn[3:0] <= 5 || insn[3:0] == 4'he) ? precision_pair : size_pair;
    endfunction
    wire fp_candidate_pair = read_fr_pair(dec_ir[9:0], dec_ir[15:12] == 4'hf, fpscr[19], fpscr[20]);
    // Decode and the active instruction use separate asynchronous
    // addresses. Only registered controls feed the arithmetic read.
    logic fp_mac_first;
    always_ff @(posedge clk)
        fp_mac_first <= in_stage(stage, EXECUTE) && fp_transfer == 3'd7 && op == FLOAT_ARITH;
    wire fp_addend_read = in_stage(stage, FP_WAIT) && fp_mac_first;
    always_comb begin
        unique case (1'b1)
            in_stage(stage, FP_VECTOR_RHS): fp_read_number = {ir[9:8], 2'b10};
            // Only a vector operation can enter FP_START. Its registered
            // instruction bit selects matrix columns or the dot pair
            // directly, before the register RAM and multiplier.
            in_stage(stage, FP_START): fp_read_number = fp_vector_matrix ?
                {fp_vector_lane, fp_matrix_upper, 1'b0} :
                {ir[11:10], !fp_vector_lane[1], 1'b0};
            fp_addend_read: fp_read_number = n;
            default: fp_read_number = fp_lhs_register;
        endcase
    end
`ifdef VERILATOR
    always @(posedge clk) if (!core_reset) begin
        assert (fp_candidate_pair == (dec_fp_pair || fp_decoded == FLOAT_VECTOR));
        if (in_stage(stage, FP_START) || in_stage(stage, FP_VECTOR_RHS)) begin
            assert (op == FLOAT_VECTOR && fp_matrix_op == fp_vector_matrix);
            assert (fp_read_number == (in_stage(stage, FP_VECTOR_RHS) ? {ir[9:8], 2'b10} :
                    fp_matrix_op ? {fp_vector_lane, fp_matrix_upper, 1'b0} :
                    {ir[11:10], !fp_vector_lane[1], 1'b0}));
        end
        if (in_stage(stage, FP_START) || in_stage(stage, FP_VECTOR_RHS) ||
            (in_stage(stage, EXECUTE) && (op == FLOAT_ARITH || op == FLOAT_VECTOR)) ||
            fp_addend_read) assert (!decode_edge);
        if (in_stage(stage, EXECUTE) || in_stage(stage, COMMIT)) begin
            assert (control_strobe == (control_write ? (7'b1 << control_reg) : 7'b0));
            assert (fp_system == ((ir[7:4] inside {4'h5, 4'h6}) &&
                    ((ir[15:12] == 4'h0 && ir[3:0] == 4'ha) ||
                     (ir[15:12] == 4'h4 && (ir[3:0] inside {4'h2, 4'h6, 4'ha})))));
        end
        if (fp_addend_read) assert (op == FLOAT_ARITH && fp_transfer == 7 && !fp_arith_done);
    end
`endif
    // These modes are consumed after decode, so their capture does not
    // need the shared exception and interrupt write-enable path.
    always_ff @(posedge clk) begin
        if (decode_edge) begin
            op <= fp_format_error ? BAD : resolved_op;
            // Bind the reply classes to the decoded operation. Keep the
            // actual request, slot and cache state live at completion.
            critical_operand <= !fp_format_error && resolved_op == LOAD &&
                                !dec_sys_load && !dec_control_transfer && !(dec_fp_mem && dec_fp_pair);
            overlap_operand <= !fp_format_error && (resolved_op == LOAD || resolved_op == STORE) &&
                               !dec_sys_load && !dec_system_store;
            fp_instruction <= fp_opcode;
            fp_pair <= dec_fp_pair;
            // Keep the opcode comparison off the registered FR read path.
            // A rejected vector decodes as BAD and must not force a pair.
            fp_read_pair_q <= dec_fp_pair || (!fp_format_error && fp_decoded == FLOAT_VECTOR);
            fp_transfer <= dec_fp_transfer;
            fp_mem <= dec_fp_mem;
            fp_commit_register <= !fp_format_error &&
                (fp_decoded == LOAD || fp_decoded == FLOAT_TRIG || fp_decoded == FLOAT_VECTOR ||
                 (fp_decoded == FLOAT_ARITH && !(dec_fp_transfer inside {3'd1, 3'd2, 3'd4, 3'd6})) ||
                 (fp_decoded == FLOAT_OP && !(dec_ir[3:0] == 4'hd && (dec_ir[7:4] inside {4'h1, 4'hf}))));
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
        // FTRV captures FVn in two pair reads during decode and execute.
        // The dot products capture the current matrix column directly
        // from the asynchronous pair port. The read address stays fixed
        // until both consumers have accepted this term.
        if (decode_edge)
            fp_source <= fp_decode_value;
        else if (in_stage(stage, FP_VECTOR_RHS))
            fp_source <= fp_read_value;
        if (in_stage(stage, EXECUTE) && fp_matrix_op)
            fp_vector_upper <= fp_source;
        // Each pair supplies two successive terms. The port is free
        // during the offer. Keep the current pair until all participating
        // rows accept its odd term, including an independently stalled row.
        if (in_stage(stage, EXECUTE) ||
            (in_stage(stage, FP_START) && !fp_matrix_op && fp_vector_lane[0] && fp_dot_ready))
            fp_lhs <= fp_read_value;
        // FMAC consumes the old destination during classification.
        // Hold it thereafter, including a simultaneous successor decode.
        if (fp_addend_read)
            fp_addend <= fp_read_value[31:0];
    end
    // Sample the masked fast paths before entering FP_WAIT. No FPSCR
    // write can retire while a matrix, trig or scalar operation is live.
    logic masked_matrix, masked_scalar, masked_trig, scalar_to_fr;
    // The issuing stage knows which completion ends this instruction.
    always_ff @(posedge clk) begin
        if (in_stage(stage, EXECUTE)) begin
            fp_wait_arith <= op == FLOAT_ARITH;
            fp_wait_trig <= op == FLOAT_TRIG;
            fp_wait_dot <= op == FLOAT_VECTOR;
            masked_matrix <= fp_matrix_op && !(|fpscr[11:7]);
            masked_scalar <= op == FLOAT_ARITH && !(|fpscr[11:7]);
            masked_trig <= op == FLOAT_TRIG && !(|fpscr[11:7]);
            scalar_to_fr <= !fp_to_fpul && !fp_pair;
        end
    end
    assign fp_check_ready = (fp_wait_arith && fp_arith_done) ||
                            (fp_wait_trig && fp_trig_done) ||
                            (fp_wait_dot && fp_dot_done);

    // With all traps masked, only an unimplemented operation (cause E)
    // can stop scalar arithmetic. FSCA always reports just inexact.
    // With matrix traps masked both lower rows are final by the
    // last upper-row result. Publish the low pair on that edge. Any
    // enabled trap retains the full registered exception decision.
    wire matrix_last_low = fp_matrix_rows_done[0] || (fp_matrix_first_done[0] && fp_dot_low_done);
    wire matrix_last_high = fp_matrix_rows_done[1] || (fp_matrix_first_done[1] && fp_dot_high_done);
    wire matrix_error = fp_retire_causes[5] || (fp_dot_low_done && fp_dot_causes[5]) ||
                        (fp_dot_high_done && fp_dot_high_causes[5]);
    wire matrix_final = in_stage(stage, FP_WAIT) && masked_matrix && !matrix_error &&
                        matrix_last_low && matrix_last_high;
    wire scalar_final = masked_scalar && fp_arith_done && !fp_scalar_causes[5];
    // A masked FTRV cannot trap after admission. The dot lanes
    // retain the pending result while independent integer work runs.
    // Interlock FP instructions (including FPSCR and FPUL accesses)
    // through both writes and the exception-flag update.
    logic matrix_pending, matrix_upper_due;
    logic [1:0] matrix_target;
    // Integer stores, including MOVCA.L R0,@Rn, cannot touch FR or
    // FPSCR. MOVCA.L still serializes its R0 read, checks alignment
    // and goes through the normal operand-cache allocation sequence.
    // Release and issue inspect the successor. Neither consumes the
    // retained instruction used for a serialized DECODE.
    function automatic logic matrix_successor(input logic [15:0] insn);
        return (insn[15:12] inside {4'h1,4'h2,4'h3,4'h5,4'h6,4'h7,4'h8,4'h9,4'hd,4'he}) ||
               (insn & 16'hf0ff) == 16'h4010 || (insn & 16'hf0ff) == 16'h00c3;
    endfunction
    wire [3:1] fr_candidate = fetch_instruction[9:0] == 10'h1fd ? {fetch_instruction[11:10], 1'b1} :
                              fetch_instruction[7:0] == 8'hed ? {fetch_instruction[9:8], 1'b0} :
                              fetch_instruction[3:0] == 4'hd ? fetch_instruction[11:9] : fetch_instruction[7:5];
    wire matrix_next_ok = matrix_successor(fetch_instruction);
    wire matrix_release = in_stage(stage, FP_WAIT) && masked_matrix &&
                          !(matrix_last_low && matrix_last_high) && !in_slot &&
                          !mmu_enabled && !ubc_enabled && !irq_ready && !nmi_ready &&
                          fetch_valid && matrix_next_ok;
    // An independent full scalar replacement needs no old FR data.
    // Once either last row arrives, stop accepting more of these
    // replacements. A scalar already in flight retains the write
    // port at retirement. Hold the vector pairs in their existing
    // registers until they can publish, low first and FPSCR last.
    wire matrix_scalar = fetch_instruction[15:12] == 4'hf &&
                         fetch_instruction[11:10] != matrix_target &&
                         !(|fp_matrix_rows_done) && !sr[15] && !fpscr[19] && !fpscr[20] &&
                         (fetch_instruction[3:1] == 3'b100 ||
                          (fetch_instruction[7:0] inside {8'h8d,8'h9d}));
    wire scalar_port = (pipe_commit && pipe_fr) ||
                       (in_stage(stage, COMMIT) && fp_commit_register && !fp_matrix_op);
    wire matrix_port = matrix_pending && !scalar_port;
    wire matrix_low = matrix_port && !matrix_upper_due && fp_dot_done;
    wire matrix_high = matrix_upper_due && !scalar_port;
    // On the last write the low pair is already resident. A floating
    // successor can sample another pair on that edge. The second operand
    // is read in EXECUTE, strictly after the upper write and FPSCR update.
    // Compare the source pair in parallel with decoding its selector.
    // FTRV reads the upper pair, FIPR the lower pair. Other subop D
    // instructions use Rn, and the remaining instructions use Rm.
    // With subop D already selected, ED reads the lower pair and
    // 1FD always reads the upper one. Otherwise bit 9 selects it.
    (* keep *) wire matrix_n_upper = fetch_instruction[9] ?
            fetch_instruction[7:4] != 4'he : &fetch_instruction[8:4];
    wire matrix_hits_n = fetch_instruction[11:10] == matrix_target && matrix_n_upper;
    wire matrix_hits_m = fetch_instruction[7:5] == {matrix_target, 1'b1};
    wire matrix_hits = fetch_instruction[3:0] == 4'hd ? matrix_hits_n : matrix_hits_m;
    wire matrix_handoff = matrix_high && fetch_instruction[15:12] == 4'hf && !matrix_hits;
    wire matrix_block = matrix_pending && !matrix_next_ok && !matrix_handoff && !matrix_scalar;
    always_ff @(posedge clk) begin
        if (core_reset || matrix_high)
            matrix_pending <= 1'b0;
        else if (matrix_release)
            matrix_pending <= 1'b1;
        matrix_upper_due <= !core_reset && (matrix_low || (matrix_upper_due && scalar_port));
        if (matrix_release)
            matrix_target <= ir[11:10];
    end
    assign fp_direct_commit = matrix_release || matrix_final || scalar_final || (masked_trig && fp_trig_done);
`ifdef VERILATOR
    wire prior_matrix_final = in_stage(stage, FP_WAIT) && fp_matrix_op && fp_dot_done &&
                        fpscr[11:7] == 0 && !fp_causes[5];
    wire prior_matrix_release = in_stage(stage, FP_WAIT) && fp_matrix_op && fpscr[11:7] == 0 &&
                                !fp_dot_done && !in_slot && !mmu_enabled && !ubc_enabled &&
                                !irq_ready && !nmi_ready && fetch_valid && matrix_successor(dec_ir);
    wire prior_fp_direct_commit = prior_matrix_release || prior_matrix_final || (fpscr[11:7] == 0 &&
                              ((fp_wait_arith && fp_arith_done && !fp_scalar_causes[5]) ||
                               (fp_wait_trig && fp_trig_done)));
    always @(posedge clk) if (!core_reset && in_stage(stage, FP_WAIT)) begin
        assert (matrix_release == prior_matrix_release);
        assert (matrix_final == prior_matrix_final);
        assert (fp_direct_commit == prior_fp_direct_commit);
        assert ((scalar_to_fr && scalar_final) ==
                (!fp_pair && op == FLOAT_ARITH && prior_fp_direct_commit && !fp_to_fpul));
    end
`endif
    assign fp_update_exceptions = matrix_high || (!matrix_pending && (
        (pipe_commit && pipe_causes) ||
        (in_stage(stage, FP_RETIRE) && (op == FLOAT_VECTOR || fp_retire_trap)) ||
        (in_stage(stage, COMMIT) && (op == FLOAT_ARITH || op == FLOAT_TRIG ||
                                     (fp_matrix_op && fpscr[11:7] == 0)))));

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
            in_stage(stage, EXECUTE): if (chain_load && fp_mem)
                fp_result[31:0] <= prepared_word;
            else if (op == FLOAT_OP) begin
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
            issuing_operand && !chain_load && !chain_store: if (op == LOAD && fp_mem) begin
                if (fp_pair && !fp_second)
                    fp_result[63:32] <= dc_prepared_word;
                else
                    fp_result[31:0] <= dc_prepared_word;
            end
            in_stage(stage, DATA_WAIT): if (op == LOAD && fp_mem && !data_wait_ubc &&
                                               (data_wait_ic_array ? ic_array_complete : data_complete)) begin
                // The lower address holds the even register of an FMOV pair.
                if (fp_pair && !fp_second)
                    fp_result[63:32] <= data_read_word;
                else
                    fp_result[31:0] <= data_read_word;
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

        if (in_stage(stage, FP_WAIT)) begin
            fp_retire_mask <= fpscr[11:7];
            fp_retire_extra <= fp_completion_trap;
        end
    end
    // FP_RETIRE is the only consumer of this decision. Keep the
    // enables and the non-cause exception aligned with the registered
    // cause word. The last arithmetic rounding step need not drive
    // another mask and reduction before the FP_WAIT edge.
    assign fp_retire_trap = fp_retire_causes[5] ||
                            |(fp_retire_causes[4:0] & fp_retire_mask) || fp_retire_extra;
`ifdef VERILATOR
    logic fp_trap_reference;
    always_ff @(posedge clk)
        if (in_stage(stage, FP_WAIT))
            fp_trap_reference <= fp_causes[5] || |(fp_causes[4:0] & fpscr[11:7]) || fp_completion_trap;
    always @(posedge clk) if (!core_reset && in_stage(stage, FP_RETIRE))
        assert (fp_retire_trap == fp_trap_reference);
`endif
    assign fp_vector_matrix = ir[4];
    assign fp_matrix_op = op == FLOAT_VECTOR && fp_vector_matrix;
    assign fp_vector_lhs = fp_matrix_op && fp_vector_lane[1] ?
                           (fp_vector_lane[0] ? fp_vector_upper[31:0] : fp_vector_upper[63:32]) :
                           fp_vector_lane[0] ? fp_lhs[31:0] : fp_lhs[63:32];

    // Ready from a finite and a special/denormal row can arrive on
    // different edges. A term advances only after both accept it once.
    assign fp_vector_offer = in_stage(stage, FP_START) && op == FLOAT_VECTOR;
    assign fp_vector_result_window = matrix_pending || op == FLOAT_VECTOR &&
                                     (in_stage(stage, FP_START) || in_stage(stage, FP_VECTOR_RHS) ||
                                      in_stage(stage, FP_WAIT));
    assign fp_dot_low_offer = fp_vector_offer && (!fp_matrix_op || !fp_matrix_term_sent[0]);
    assign fp_dot_high_offer = fp_vector_offer && fp_matrix_op && !fp_matrix_term_sent[1];
    assign fp_dot_ready = fp_matrix_op ?
                          (fp_matrix_term_sent[0] || fp_dot_low_ready) &&
                          (fp_matrix_term_sent[1] || fp_dot_high_ready) : fp_dot_low_ready;
    assign fp_dot_done = matrix_pending || fp_matrix_op ?
                         (fp_matrix_rows_done[0] || (fp_matrix_first_done[0] && fp_dot_low_done)) &&
                         (fp_matrix_rows_done[1] || (fp_matrix_first_done[1] && fp_dot_high_done)) : fp_dot_low_done;
    always_ff @(posedge clk) begin
        if (core_reset || !fp_vector_offer || fp_dot_ready)
            fp_matrix_term_sent <= 0;
        else if (fp_matrix_op)
            fp_matrix_term_sent <= fp_matrix_term_sent |
                                    {fp_dot_high_offer && fp_dot_high_ready, fp_dot_low_offer && fp_dot_low_ready};
    end
    assign fp_causes = !matrix_pending && op == FLOAT_TRIG ? 6'b1 :
                       matrix_pending || op == FLOAT_VECTOR ? fp_retire_causes | (fp_dot_low_done ? fp_dot_causes : 6'b0) |
                                             (fp_dot_high_done ? fp_dot_high_causes : 6'b0) :
                       fp_scalar_causes;
    // Resolve every exception before publishing any row. Use the existing
    // pair port for FV[0:1], then FV[2:3] at commit. FIPR only writes FV[3].
    assign fp_write_number = op == FLOAT_VECTOR ?
                             {ir[11:10], fp_vector_matrix ? {in_stage(stage, COMMIT), 1'b0} : 2'b11} : n;
    wire matrix_upper_write = matrix_high ||
        (!matrix_pending && (pipe_commit ? pipe_matrix : fp_matrix_op && in_stage(stage, COMMIT)));
    // Select the matrix data from the registered offers. Keep the
    // reset-qualified reply on the state and write strobes.
    wire matrix_low_data = matrix_port && !matrix_upper_due &&
                           &(fp_matrix_rows_done | (fp_matrix_first_done & fp_dot_presented));
`ifdef VERILATOR
    always @(posedge clk) if (!core_reset)
        assert (matrix_low_data == matrix_low);
`endif
    assign fp_write_value = matrix_upper_write ? {fp_vector_value[2], fp_vector_value[3]} :
                            (!matrix_low_data && (pipe_commit || op != FLOAT_VECTOR)) ? fp_result :
                            (matrix_low_data || fp_vector_matrix) ? {fp_vector_value[0], fp_vector_value[1]} :
                                               {32'b0, fp_vector_value[0]};
    always_ff @(posedge clk)
        if (decode_edge) fp_system <= dec_fp_system;
    // Only the buffered successor can be issued in EXECUTE or
    // FP_WAIT. Keep its interlock independent of the DECODE mux.
    function automatic logic fp_system_access(input logic [11:0] insn);
        return (insn[7:4] inside {4'h5, 4'h6}) &&
                       ((insn[11:8] == 4'h0 && insn[3:0] == 4'ha) ||
                        (insn[11:8] == 4'h4 && (insn[3:0] inside {4'h2, 4'h6, 4'ha})));
    endfunction
    assign dec_fp_system = fp_system_access({dec_ir[15:12], dec_ir[7:0]});
    wire fetch_fp_system = fp_system_access({fetch_instruction[15:12], fetch_instruction[7:0]});
    assign fp_opcode = (dec_ir[15:12] == 4'hf && dec_ir != 16'hfffd) || dec_fp_system;
    always_comb begin
        case (dec_ir[3:0])
            4: dec_fp_transfer = 3'd1; // FCMP/EQ
            5: dec_fp_transfer = 3'd2; // FCMP/GT
            14: dec_fp_transfer = 3'd7; // FMAC
            13: case (dec_ir[7:4])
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
    // Check PR restrictions in parallel with decoding the FP operation.
    // The pair checks use the low bit of each selected register number.
    function automatic logic fp_precision_error(input logic [10:0] bits, input logic double_precision);
        if (!double_precision)
            return bits[7:0] inside {8'had, 8'hbd}; // FCNVSD, FCNVDS
        case (bits[3:0])
            4'h0, 4'h1, 4'h2, 4'h3, 4'h4, 4'h5: return bits[8] || bits[4];
            4'he: return 1'b1; // FMAC
            4'hd: case (bits[7:4])
                4'h2, 4'h3, 4'h4, 4'h5, 4'h6, 4'ha, 4'hb: return bits[8];
                4'h7, 4'h8, 4'h9, 4'he: return 1'b1;
                // FSCA, FTRV, FSCHG and FRCHG. F7FD and FFFD are already BAD.
                4'hf: return bits[10:8] != 3'd7;
                default: return 1'b0;
            endcase
            default: return 1'b0;
        endcase
    endfunction
    assign fp_format_error = dec_ir[15:12] == 4'hf && fp_precision_error(dec_ir[10:0], fpscr[19]);
`ifdef VERILATOR
    wire decoded_format_error = (fp_decoded == FLOAT_ARITH && (dec_fp_transfer inside {3'd5, 3'd6}) && !fpscr[19]) ||
                             (fpscr[19] &&
                              (fp_decoded inside {FLOAT_VECTOR, FLOAT_TRIG} ||
                               (fp_decoded == FLOAT_ARITH && (dec_ir[7:0] == 8'h7d || dec_fp_transfer == 7 || dec_n[0] || (dec_ir[3:0] != 4'hd && dec_m[0]))) ||
                               (fp_decoded == FLOAT_OP && dec_ir[3:0] == 4'hd &&
                                ((dec_ir[7:4] inside {4'h8, 4'h9, 4'hf}) ||
                                 ((dec_ir[7:4] inside {4'h4, 4'h5}) && dec_n[0])))));
    always @(posedge clk) if (!core_reset && decode_edge)
        assert (fp_format_error == decoded_format_error);
`endif
    assign fp_write_register = matrix_low || matrix_high || (pipe_commit && pipe_fr) || matrix_final ||
                               (in_stage(stage, FP_RETIRE) && fp_matrix_op && !fp_retire_trap) ||
                               (in_stage(stage, COMMIT) && fp_commit_register && !matrix_port);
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
        .read_pair(fp_read_pair_q), .read_value(fp_read_value),
        .decode_number(fp_decode_register), .decode_pair(fp_candidate_pair), .decode_value(fp_decode_value),
        .read_other_bank(in_stage(stage, FP_START) && fp_vector_matrix),
        .write_register(fp_write_register),
        .write_number(matrix_port ? {matrix_target, matrix_high, 1'b0} :
                                       pipe_commit ? pipe_number : fp_write_number),
        .write_pair(matrix_port || (pipe_commit ? pipe_matrix : (fp_pair || fp_matrix_op))),
        .write_value(fp_write_value),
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
        .rhs({fp_read_value[31:0], fp_matrix_op ? fp_read_value[63:32] :
                                    fp_vector_lane[0] ? fp_source[31:0] : fp_source[63:32]}),
        .ready({fp_dot_high_ready,fp_dot_low_ready}), .done({fp_dot_high_done,fp_dot_low_done}),
        .presented(fp_dot_presented),
        .value({fp_dot_high_value,fp_dot_value}), .causes({fp_dot_high_causes,fp_dot_causes})
    );

    fes_sh4_fsca fp_trig (
        .clk, .reset(core_reset), .start(fp_scalar_launch && op == FLOAT_TRIG),
        .toward_zero(fpscr[0]), .angle(fpul[15:0]), .done(fp_trig_done), .value(fp_trig_value)
    );

    // These are properties of the decoded operation. Keep privilege,
    // address alignment and delay-slot state live until EXECUTE.
    // Decode the slot and arithmetic predicates in parallel with the
    // semantic op. None of these encodings can have an FP format fault.
    function automatic logic slot_control(input logic [15:0] insn);
        casez (insn)
            16'h000b, 16'h002b, 16'h4?2b, 16'h4?0b, 16'h0?23, 16'h0?03,
            16'ha???, 16'hb???, 16'h89??, 16'h8b??, 16'h8d??, 16'h8f??, 16'hc3??:
                return 1'b1;
            default: return 1'b0;
        endcase
    endfunction
    wire dec_subtract = dec_ir[15:12] == 4'h3 && (dec_ir[3:0] inside {4'h8, 4'ha});
    wire dec_with_carry = dec_ir[15:12] == 4'h3 && (dec_ir[3:0] inside {4'he, 4'ha});
    // These controls feed the next execute edge. Decode the transfer
    // shapes without waiting for the full operation mux.
    function automatic logic memory_check(input logic [15:0] insn);
        case (insn[15:12])
            4'h0: return (insn[3:0] inside {4,5,6,12,13,14,15}) ||
                         (insn[7:0] inside {8'h93,8'hc3});
            4'h1,4'h5,4'h9,4'hd: return 1'b1;
            4'h2,4'h6: return !insn[3] && insn[1:0] != 3;
            4'h4: return insn[3:0] == 15 || insn[7:0] == 8'h1b ||
                         ((insn[3:0] inside {3,7}) && (insn[7:4] <= 4 || insn[7])) ||
                         ((insn[3:0] inside {2,6}) && (insn[7:4] inside {0,1,2,5,6,15})) ||
                         insn[7:0] == 8'h32;
            4'h8: return !insn[11] && !insn[9];
            4'hc: return insn[11] ? (insn[10] && insn[9:8] != 0) : insn[9:8] != 3;
            4'hf: return insn[3:0] >= 6 && insn[3:0] <= 11;
            default: return 1'b0;
        endcase
    endfunction
    // Both decoders and the FP format check already resolve to the
    // registered opcode. Test that six-bit value at the exception boundary.
    wire invalid_op = op == BAD;
    logic slot_forbidden, trap_op, check_alignment;
    always_ff @(posedge clk) if (decode_edge) begin
        privileged_op <= (dec_ir inside {16'h0038, 16'h002b, 16'h001b}) ||
                         (dec_control_transfer && dec_control_reg != CR_GBR);
        trap_op <= dec_ir[15:8] == 8'hc3;
        slot_forbidden <= dec_pc_relative || (dec_control_write && dec_control_reg == CR_SR) ||
                          slot_control(dec_ir);
        check_alignment <= memory_check(dec_ir);
    end
`ifdef VERILATOR
    logic invalid_reference;
    always_ff @(posedge clk) if (decode_edge)
        invalid_reference <= decoded_format_error || (decoded == BAD && !alu_recognized);
    always @(posedge clk) if (!core_reset && in_stage(stage, EXECUTE)) begin
        assert (invalid_op == invalid_reference);
        assert (privileged_op == ((op inside {LDTLB, RTE, SLEEP}) ||
                                  (control_transfer && control_reg != CR_GBR)));
        assert (slot_forbidden == (control || pc_relative || writes_sr || op == TRAPA));
        assert (trap_op == (op == TRAPA));
        assert (check_alignment == (op == LOAD || op == MAC || is_store));
    end
`endif
    // Neither control-write source needs the arithmetic or MOVA result mux.
    assign control_write_value = control_from_register ? a : wb_common_value;
    // Resolve the destination before a privileged transfer can retire.
    logic [6:0] control_strobe;
    assign writes_sr = control_strobe[CR_SR];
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
    assign execute_illegal = invalid_op || (!supervisor && privileged_op) || (in_slot && slot_forbidden);
    assign execute_unaligned = check_alignment && !aligned;
    assign mac_unaligned = !mac_second && (mac_second_addr[0] || (!mac_word && mac_second_addr[1]));
    assign translate_address_error = !plain_prefetch && (bad_data_region ||
        ((mmu_register || ccn_status_register || ccr_register || qacr_register || mmu_array || cache_array) && size != LONGWORD) ||
        (sq_region && (!sq_store && op != PREF || (!mmu_enabled && !supervisor && sqmd))));
    assign tlb_wait_active = mmu_response && !plain_prefetch;
    assign tlb_address_error = sq_region && mmu_fault_free && !supervisor && sqmd;
    assign execute_fault = execute_fpu_disabled || execute_illegal || execute_unaligned || trap_op;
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
    assign take_interrupt = !matrix_pending && !ubc_wait && !ubc_trap &&
                            ((sleeping && sleep_interrupt_pending && (!standby || standby_ready)) ||
                             (in_stage(stage, ISSUE) && interrupt_pending && !fetch_issue_fault));

    // These instructions serialize fetch at retirement. Decode them before
    // entering the execution and memory stages.
    always_ff @(posedge clk) begin
        if (decode_edge) begin
            casez (dec_ir)
                16'h001b, 16'h0038, 16'h4?0e, 16'h4?07: serialize_fetch <= 1'b1;
                default: serialize_fetch <= 1'b0;
            endcase
        end
    end

    // A short branch can consume its delay slot while the branch is
    // still executing. Restrict the early target to the same 8 KiB
    // page as the branch and its slot. The sign and carry bits catch
    // both boundaries without a full-width address test at issue.
    logic [13:0] branch_halfword;
    logic local_slot, slot_prefetched;
    logic br_local_slot, br_local_plain, br_local_lookup;
    always_ff @(posedge clk) begin
        if (decode_edge) begin
            branch_halfword <= {2'b0, decode_pc[12:1]} + 14'd2 +
                (dec_ir[15:12] == 4'ha ? {{2{dec_ir[11]}}, dec_ir[11:0]} :
                                          {{6{dec_ir[7]}}, dec_ir[7:0]});
            local_slot <= !(&decode_pc[12:1]);
            // These branches have major opcode 8 or A. Only F can
            // produce an FP format fault. Keep that decoder off the
            // local branch and validity RAM request registers.
            br_local_slot <= dec_ir[15:12] == 4'ha || (dec_ir[15:8] inside {8'h8d, 8'h8f});
            br_local_plain <= dec_ir[15:8] inside {8'h89, 8'h8b};
            br_local_lookup <= dec_ir[15:12] == 4'ha || (dec_ir[15:8] inside {8'h89, 8'h8b, 8'h8d, 8'h8f});
        end
    end
    wire local_branch = in_stage(stage, EXECUTE) && !in_slot && local_slot &&
                        !mmu_enabled && !ubc_enabled && fetch_cacheable && !(|branch_halfword[13:12]);
    wire pipe_branch = local_branch && br_local_slot;
    // A taken BT/BF has no slot. Only discard a fully presented
    // sequential successor here, leaving every outstanding read and
    // its drain on the normal COMMIT redirect path.
    wire branch_restart = local_branch && br_local_plain &&
                          taken && ir[7:0] != 8'hff && fetch_valid;
    wire [31:0] branch_fetch_pc = {fetch_pc[31:13], branch_halfword[11:0], 1'b0};
    wire pipe_slot = slot_prefetched && !slot_forbidden;
    always_ff @(posedge clk) begin
        if (core_reset || in_stage(stage, COMMIT) || in_stage(stage, EXCEPTION))
            slot_prefetched <= 1'b0;
        else if (pipe_issue)
            slot_prefetched <= pipe_branch;
    end
    // At branch retirement the delay slot can already be in the fetch
    // buffer. Use its execution clocks to look up the saved successor
    // within the same direct, cacheable region. RTE changes privilege.
    wire prefetch_slot_target = in_stage(stage, COMMIT) && start_slot && op != RTE &&
        !fetch_mapped && fetch_cacheable && !delay_target[0] && delay_target[31:26] == fetch_pc[31:26];
    // Read the same-page tag while the incoming T value resolves.
    // Only an accepted redirect can use this result on the next edge.
    logic branch_redirect;
    wire branch_lookup = local_branch && !ic_index_mode && br_local_lookup;
`ifdef VERILATOR
    always @(posedge clk) if (!core_reset && in_stage(stage, EXECUTE)) begin
        assert (br_local_lookup == (op inside {BR, BTS, BFS, BT, BF}));
        assert (br_local_slot == (op inside {BR, BTS, BFS}));
        assert (br_local_plain == (op inside {BT, BF}));
        if (br_local_plain) assert (!taken == (t == ir[9]));
    end
`endif
    wire sequential_fetch = !prefetch_slot_target && !(pipe_branch && taken) && !branch_restart && !fetch_mapped;
`ifdef VERILATOR
    always @(posedge clk) if (!core_reset && fetch_valid)
        assert ((branch_lookup && !sequential_fetch) ==
                ((branch_restart || (pipe_branch && taken)) && !ic_index_mode));
`endif
    // Only the end of a delay slot or a taken BT/BF can redirect fetch.
    // BT/BF displacement -1 targets the existing successor.
    always_ff @(posedge clk) begin
        if (in_stage(stage, EXECUTE))
            redirect_pending <= in_slot ? delay_target != fetch_pc :
                                taken && !delayed && ir[7:0] != 8'hff && !branch_restart;
    end
    assign redirect = in_stage(stage, COMMIT) && redirect_pending;
    assign privilege_write = in_stage(stage, COMMIT) && writes_sr;
    assign mmu_ldtlb = in_stage(stage, COMMIT) && op == LDTLB;
    // The fetch PC already registers the complete region. Local branches
    // and slot prefetches keep those high bits. Apply access controls live.
    function automatic logic [4:0] fetch_region(input logic [5:0] high_bits);
        return {high_bits[5], high_bits[5:3] == 3'b111, high_bits == 6'b011111,
                !high_bits[5] || high_bits[5:3] == 3'b110, high_bits[5:3] == 3'b101};
    endfunction
    assign {fetch_region_high, fetch_region_p4, fetch_region_operand_ram,
            fetch_region_mmu_allowed, fetch_region_uncached} = fetch_region(fetch_pc[31:26]);
    assign bad_fetch_region = (!fetch_supervisor && fetch_region_high) || fetch_region_p4 ||
                              (oc_enable && oc_ram_mode && fetch_region_operand_ram);
    assign sq_region = data_region.store_queue;
    assign plain_prefetch = op == PREF && !sq_region;
    // A grant to the TA reserves this bank. The bus reads its remaining
    // words while the core may write the other queue or run unrelated work.
    // The grant already carries lane zero. POST takes one more lane
    // every bus clock, independent of downstream stalls or a later CPU
    // abort. Read a lane ahead on a synchronous port so the second
    // reader does not force a 512-bit copy into logic.
    logic [31:0] sq_following;
    wire [3:0] sq_next_tap = {sq_tap_index[3], sq_tap_index[2:0] + 3'd1};
    always_ff @(posedge clk)
        if (POST_TA_SQ && sq_bus_edge)
            sq_following <= sq_words[sq_next_tap];
    assign sq_tap_data = |sq_tap_index[2:0] ? sq_following : mem_wdata;
    // On the shared edge reserving word zero, the tap names the bank
    // being posted. Each later beat keeps that same bank through the
    // final acknowledgement. Sample the bank with the look-ahead word
    // so the live CPU address is only on the tap reader, not the interlock.
    logic drain_bank;
    always_ff @(posedge clk)
        if (POST_TA_SQ && sq_bus_edge)
            drain_bank <= sq_tap_index[3];
    wire sq_bank_available = !POST_TA_SQ || !sq_draining || drain_bank != data_addr[5];
`ifdef VERILATOR
    always @(posedge clk) if (!reset && POST_TA_SQ && sq_draining)
        assert (drain_bank == sq_tap_index[3]);
`endif
    wire direct_sq_store = sq_bank_available && !mmu_enabled && !ubc_enabled && sq_region &&
                           op == STORE && size == LONGWORD;
    // All queue stores use the registered effective address. The direct
    // case writes in DATA_TRANSLATE and may issue a successor on that edge.
    // Keep privilege, translation and bank conflicts ahead of publication.
    wire sq_writeback = in_stage(stage, DATA_TRANSLATE) && direct_sq_store &&
                        (supervisor || !sqmd) && !system_store;
    assign sq_store = ordinary_store && (size inside {LONGWORD, QUADWORD});
    // On a direct PREF the bank and word zero can be read on
    // the same edge as the QACR address. An older queue store has
    // retired by this point. Only the normal bus grant can drain it.
    wire direct_pref = in_stage(stage, DATA_TRANSLATE) && op == PREF && sq_region &&
                       !mmu_enabled && !ubc_enabled && (supervisor || !sqmd);
    // Match the physical Area 3 line on both paths to SQ_SEND.
    // A direct PREF uses QACR on the launch edge. SQ_WORD already
    // has the authorized address, including any translation or UBC
    // checks. Every other destination uses the ordinary SQ protocol.
    logic sq_packed;
`ifdef FES_DC_WRAM_WRITE_GATHER
`ifdef FES_DC_WRAM_SQ_GATHER
    always_ff @(posedge clk)
        if (core_reset)
            sq_packed <= 1'b0;
        else if (!in_stage(stage, SQ_SEND))
            sq_packed <= POST_TA_SQ && STREAM_WRAM_REFILL &&
                         ((direct_pref && qacr[data_addr[5]] == 3'b011) ||
                          (in_stage(stage, SQ_WORD) && sq_line_addr[28:26] == 3'b011));
`else
    assign sq_packed = 1'b0;
`endif
`else
    assign sq_packed = 1'b0;
`endif
    // Leave the bus and payload to an earlier cache operation until
    // IDLE. No new cache operation can issue during the seven copies.
    wire sq_copy_pending = sq_packed && in_stage(stage, SQ_SEND) && !(&sq_word_index);
    wire sq_collect = sq_copy_pending && data_ready;
    assign sq_request = in_stage(stage, SQ_SEND) && !sq_copy_pending;
`ifdef VERILATOR
    always @(posedge clk) if (!core_reset && direct_pref) begin
        assert (!translate_address_error && !execute_fault && !cache_array && !mmu_array &&
                !data_mapped && !sq_writeback && !qacr_register && !ubc_selected && !ccn_access);
        assert (!data_bus_request && !(bus_state == BUS_SEND && bus_sq));
    end
`endif
    // SQ_WORD primes word zero. Once the bus owns a registered payload,
    // the read port can select the following word throughout backpressure.
    // Only the handshake advances the architectural drain index.
    wire [2:0] sq_read_index = in_stage(stage, SQ_WORD) ? 3'b0 : sq_word_index + 3'd1;
    always_ff @(posedge clk)
        if (direct_pref || sq_collect || in_stage(stage, SQ_WORD) || (bus_state == BUS_SEND && bus_sq))
            sq_wdata <= sq_words[direct_pref ? {data_addr[5],3'b0} : {sq_select, sq_read_index}];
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
    logic sq_ta_line;
    always_ff @(posedge clk)
        if (bus_state == BUS_IDLE)
            sq_ta_line <= sq_line_addr[28:23] == 6'h20 || sq_line_addr[28:23] == 6'h24;
    wire sq_last_grant = (POST_TA_SQ && sq_ta_line) || &sq_word_index;
`ifdef VERILATOR
    always_ff @(posedge clk)
        if (POST_TA_SQ && ((sq_word_accepted && sq_ta_line) ||
                            (sq_draining && |sq_tap_index[2:0])))
            assert (sq_tap_data == sq_words[sq_tap_index]);
    assert property (@(posedge clk) sq_word_accepted && POST_TA_SQ && sq_ta_line |->
        !sq_draining && mem_addr[5] == sq_select && sq_word_index == 0 &&
        (mem_addr[28:23] inside {6'h20, 6'h24}));
`endif

    // The SQ state authorizes consumption. Keep global exception and
    // request arbitration out of the scratch address capture. On an MMU
    // stall the final response edge replaces the earlier candidate.
    always_ff @(posedge clk) begin
        if (in_stage(stage, DATA_TRANSLATE))
            sq_line_addr <= {qacr[data_addr[5]], data_addr[25:5]};
        else if (in_stage(stage, DATA_TLB_WAIT))
            sq_line_addr <= mmu_pa[28:5];
    end
    // Keep bus_sq for retirement and the shared-edge handshake. Externally
    // the single transaction is the same full line as a dirty writeback.
    assign mem_sq = bus_sq && !sq_packed;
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
    // The UBC observes completed reads in DATA_WAIT. It masks or
    // duplicates the low lanes itself, so neither the speculative
    // cache word nor GPR sign extension participates in this path.
    wire [31:0] ubc_lanes = (data_wstrb != 0 ? data_wdata : data_read_word) >> {data_addr_lane, 3'b000};
`ifdef VERILATOR
    always @(posedge clk) if (!core_reset && ubc_access && !ubc_management) begin
        assert (in_stage(stage, DATA_WAIT));
        if (data_wstrb != 0) begin
            assert (ubc_lanes == (data_wdata >> {data_addr_lane, 3'b000}));
        end else begin
            case (size)
                BYTE: assert (ubc_lanes[7:0] == load_value[7:0]);
                WORD: assert (ubc_lanes[15:0] == load_value[15:0]);
                default: assert (ubc_lanes == load_value);
            endcase
        end
    end
`endif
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
                ubc_operand_data <= ubc_lanes;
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
    logic invalidate_store;
    // During a verified load tail only an ordinary computation or
    // its exact streamed successor can issue. PREF has a separate
    // interlock for the already buffered independent FTRV.
    (* keep *) wire serial_offer = fetch_valid && !ubc_trap && !ubc_wait &&
        ((in_stage(stage, ISSUE) && (data_ready || refill_issue) && !fetch_issue_fault && !interrupt_pending) ||
         (in_stage(stage, COMMIT) && (data_ready || refill_issue || op == PREF) && !ubc_enabled &&
          !redirect && !serialize_fetch && !irq_ready && !nmi_ready));
    wire serial_consume = serial_offer && !matrix_block;
    assign fetch_consume = pipe_issue || serial_consume;
    // Each 32-byte victim or gathered SQ packet targets one I-cache
    // index. Cover words 0/1, 2/3, 4/5 and 6 on four held clocks.
    // Keep fetch fenced through stalls. Only the write response commits
    // word 7 and releases the CPU request.
    wire issue_line = mem_valid && mem_read_line && mem_wstrb == 4'hf;
    logic [3:0] invalidated;
    always_ff @(posedge clk) begin
        if (core_reset || !issue_line)
            invalidated <= 0;
        else
            invalidated <= {invalidated[2:0],1'b1};
    end
    assign store_accepted = mem_valid && mem_ready && mem_wstrb != 0;
    assign invalidate_store = store_accepted || (issue_line && !invalidated[3]);
    assign fetch_flush = fetch_refill_flush || issue_line || store_accepted;
`ifdef VERILATOR
    logic [6:0] snooped_words;
    logic [7:0] snooped_index;
    always @(posedge clk) begin
        if (core_reset || !issue_line)
            snooped_words <= '0;
        else begin
            snooped_index <= bus_ic_index;
            if (|snooped_words) assert (snooped_index == bus_ic_index);
            assert (fetch_flush && ((&snooped_words) == invalidated[3]));
            if (mem_ready) assert (store_accepted && invalidate_store && (&snooped_words));
            if (invalidate_store)
                snooped_words <= {snooped_words[4:0],2'b11};
        end
    end
    assert property (@(posedge clk) disable iff (core_reset)
        issue_line |-> !fetch_response && (data_bus_writeback || (bus_sq && sq_packed)) &&
                       mem_addr[4:2] == 3'd7);
`ifdef FES_DC_WRAM_WRITE_GATHER
`ifdef FES_DC_WRAM_SQ_GATHER
    always @(posedge clk) if (!core_reset && POST_TA_SQ && STREAM_WRAM_REFILL) begin
        if (in_stage(stage, SQ_SEND))
            assert (sq_packed == (sq_line_addr[28:26] == 3'b011));
        if (mem_valid && mem_sq)
            assert (mem_addr[28:26] != 3'b011);
    end
`endif
`endif
    always @(posedge clk) if (!core_reset && sq_packed && in_stage(stage, SQ_SEND)) begin
        assert (sq_line_addr[28:26] == 3'b011);
        if (!data_ready) begin
            assert (sq_word_index == 0 && !sq_request && !sq_collect &&
                    !(mem_valid && bus_sq) && !sq_word_accepted);
        end else begin
            assert (!data_bus_request);
        end
        if (sq_collect) begin
            assert (!sq_word_accepted && !sq_request);
            assert (dcache.sq_lane_enable == (7'b1 << sq_word_index));
            assert (sq_wdata == sq_words[{sq_select,sq_word_index}]);
        end
        if (mem_valid && bus_sq) begin
            assert (issue_line && !mem_sq && !mem_preview[14] && sq_last_grant &&
                    mem_addr == {3'b0,sq_line_addr,5'b11100} && mem_ready == mem_sq_ready);
            for (int i=0; i<7; ++i)
                assert (mem_victim[32*i+:32] == sq_words[{sq_select,3'(i)}]);
            assert (mem_wdata == sq_words[{sq_select,3'd7}]);
        end
    end
    assert property (@(posedge clk) disable iff (core_reset)
        issue_line && mem_ready |-> &invalidated);
    assert property (@(posedge clk) disable iff (core_reset)
        issue_line && !mem_ready |=> issue_line && $stable({mem_victim,mem_addr,mem_wdata,bus_ic_index}));
`endif

    assign mmu_register_index = data_addr[5:2];
    assign mmu_register = ccn_register_page &&
                          (mmu_register_index inside {4'd0, 4'd1, 4'd2, 4'd3, 4'd4, 4'd13});
    function automatic logic [3:0] classify_operand_array(input logic [7:0] page, input logic associative_selector);
        logic is_cache, is_mmu;
        is_cache = page inside {8'hf0, 8'hf1, 8'hf4, 8'hf5};
        is_mmu = page inside {8'hf2, 8'hf3, 8'hf6, 8'hf7};
        return {is_cache && !page[2], is_cache, is_cache && !page[0] && associative_selector, is_mmu};
    endfunction

    // Prepare page classes before selecting the upper address byte. A
    // PC-relative displacement carries beyond bit 23 only when the ten
    // low bits carry and the unchanged middle bits are all ones.
    assign pc_operand_page_carry = pc_operand_carry && (&pc_plus_four[23:10]);
    assign pc_operand_page_next = pc_plus_four[31:24] + 8'd1;
    assign effective_array = pc_relative ?
        (pc_operand_page_carry ? classify_operand_array(pc_operand_page_next, pc_operand_bit3) :
                                 classify_operand_array(pc_plus_four[31:24], pc_operand_bit3)) :
        (operand_low[20] ? classify_operand_array(operand_high_carry[31:24], operand_low[3]) :
                           classify_operand_array(operand_high[31:24], operand_low[3]));

    // The F0/F1 and F4/F5 array pages differ in bit 26. The address
    // and cache classification are captured together on every update.
    // Select the instruction array with the other page classes.
    // Avoid re-decoding the address on the validity RAM read path.
`ifdef VERILATOR
    always @(posedge clk) if (!core_reset && in_stage(stage, DATA_REQ))
        assert (ic_array == (cache_array && !data_addr[26]));
`endif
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
    wire [3:0] translated_array =
        classify_operand_array(translated_data_addr[31:24], translated_data_addr[3]);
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
        .invalidate(invalidate_store), .invalidate_index(bus_ic_index),
        .lookup(fetch_lookup), .lookup_pc(fetch_mapped ? physical_fetch_pc : fetch_pc), .lookup_index({ic_index_mode ? fetch_pc[25] : fetch_pc[12], fetch_pc[11:5]}),
        .array_request(in_stage(stage, DATA_REQ) && ic_request_page), .array_data(cache_data_array),
        .array_assoc(cache_assoc), .array_write(is_store), .array_address(data_index[12:2]),
        .array_wdata(data_wdata), .array_ready(ic_array_ready), .array_complete(ic_array_complete),
        .array_rdata(ic_array_rdata), .cacheable(fetch_cacheable),
        .instruction_valid(fetch_valid), .instruction(fetch_instruction),
        // The instruction cache cancels the lookup on its own reset
        // edge. Keep reset out of its data selection before that edge.
        .a_register(fetched_a_register), .a_from_gbr(fetched_a_from_gbr), .consume(cache_turn),
        .branch_lookup, .branch_redirect, .branch_target(branch_halfword[11:0]),
        .sequential_pc(sequential_fetch),
        .read_valid(fetch_read), .read_line(fetch_read_line), .read_addr(fetch_read_addr), .read_ready(fetch_read_ready),
        .response_valid(fetch_response), .response_last(bus_reply_last), .response_data(mem_rdata)
    );

    // Prepare the operand RAMs before DATA_REQ. RAM mode splits the
    // cache and RAM halves at index bit 12. A paired FP transfer
    // changes only the word select for its second request.
    // Execute may speculatively read the synchronous operand arrays.
    // Only the following direct address check can issue the request.
    // All indexed, operand RAM, translated, debugging, or privileged
    // accesses still use their original lookup and permission sequence.
    // Cache controls, privilege and opcode are fixed for the duration
    // of this memory operation. Sample these from EXECUTE, after any
    // preceding control write. Leave the address comparison in translation.
    logic direct_allowed, direct_read;
    always_ff @(posedge clk) if (in_stage(stage, EXECUTE)) begin
        direct_allowed <= !ubc_enabled && !mmu_enabled && !oc_index_mode &&
                          !oc_ram_mode && oc_enable && (op == LOAD || op == STORE) &&
                          !sys_load && !control_transfer;
        direct_read <= op == LOAD;
    end
    wire direct_request = in_stage(stage, DATA_TRANSLATE) && direct_allowed &&
                          (data_addr[31:29] == 3'b000 || (data_region.p1 && supervisor));
    // The D-cache compares the tag in parallel with the direct permissions.
    // Paired transfers remain excluded from overlap. Neither path bypasses
    // a request or advances on a stale or unprepared RAM output.
    logic prepared_match;
    wire resident_request = direct_request && data_ready && (direct_read || data_copyback);
`ifdef VERILATOR
    wire direct_finish = direct_request && data_ready && prepared_match &&
                         (direct_read || data_copyback);
    wire reference_direct = in_stage(stage, DATA_TRANSLATE) && !ubc_enabled &&
        !mmu_enabled && !oc_index_mode && !oc_ram_mode && oc_enable &&
        (data_addr[31:29] == 3'b000 || (data_region.p1 && supervisor)) &&
        (op == LOAD || op == STORE) && !sys_load && !control_transfer;
    always @(posedge clk) if (!core_reset && in_stage(stage, DATA_TRANSLATE)) begin
        assert (reference_direct == direct_request);
        if (early_load || early_store) assert (data_ready && data_request_accepted);
        if (direct_request) begin
            assert (!ic_array && !cache_array && !operand_ram && data_cacheable &&
                    !refill_chain && !chain_load && cache_command == 0);
            assert (direct_read == (data_wstrb == 0));
        end
        if (!(fp_mem && fp_pair))
            assert (direct_finish == (early_load || early_store));
    end
`endif
`ifdef VERILATOR
    always @(posedge clk) if (!core_reset && in_stage(stage, DATA_REQ) && (early_load || early_store))
        assert (data_ready && data_request_accepted);
`endif
    // A prepared direct load also reads the next word of the same
    // resident line. A new execute can consume it only after a real
    // hit, an uninterrupted decode and an exact sequential address
    // relation. The ordinary execute address remains the reference.
    wire [31:2] dc_address = {data_addr[31:5],
                              chain_load ? data_addr[4:2] + 3'd1 :
                              chain_store ? data_addr[4:2] - 3'd1 : data_addr[4:2]};
    // Two single FMOV.S FRm,@-Rn stores using the same Rn descend by
    // one complete word. A resident copy-back hit proves permissions
    // and translation for its neighbour up to the line boundary.
    wire adjacent_push = (ir & 16'hf00f) == 16'hf00b &&
                         (fetch_instruction & 16'hff0f) == (ir & 16'hff0f) &&
                         !fpscr[20] && dc_address[4:2] != 3'd0;
    wire next_fmov = (ir & 16'hf00f) == 16'hf009 && (fetch_instruction & 16'hf00e) == 16'hf008 && !fpscr[20];
    wire next_mov = ir[15:12] == 4'h5 && n != ir[7:4] && fetch_instruction[15:12] == 4'h5 &&
                    ir[3:0] != 15 && fetch_instruction[3:0] == ir[3:0] + 4'd1;
    wire critical_load = critical_word && in_stage(stage, DATA_WAIT) && critical_operand &&
        !ubc_enabled && !mmu_enabled && !oc_ram_mode && !oc_index_mode && oc_enable &&
        !in_slot && data_wait_memory;
    assign data_complete = dc_complete || critical_load;
    wire adjacent = dc_address[4:2] != 3'd7 && ir[7:4] == fetch_instruction[7:4] && (next_fmov || next_mov);
    wire refill_next = (critical_load || refill_chain) && data_bus_response && adjacent;
    // A refill may advance by two words per execute cycle. Deliver in
    // strict increasing order to a consecutive, already-verified load.
    // Forward at most three times: the existing RLAST interlock still
    // ends the chain, so only two buffered candidates are ever needed.
    logic [31:0] refill_high, refill_queued;
    logic critical_odd;
`ifdef VERILATOR
    logic [31:0] refill_check [0:7];
    logic [7:0] refill_received;
    always @(posedge clk) begin
        if (core_reset || data_ready)
            refill_received <= 0;
        else if (data_bus_response && dcache.refill) begin
            refill_check[dcache.line_word] <= mem_rdata;
            refill_received[dcache.line_word] <= 1;
            if (mem_double) begin
                assert (dcache.line_word[0] == 0);
                refill_check[{dcache.line_word[2:1],1'b1}] <= mem_second;
                refill_received[{dcache.line_word[2:1],1'b1}] <= 1;
            end
        end
    end
`endif
`ifdef VERILATOR
    // Only the fetched opcode can enter an overlapped slot. Classify that
    // opcode directly, in parallel with full decode and the current ALU.
    // These are the non-memory instructions allowed during a line fill.
    function automatic logic refill_candidate(input logic [15:0] insn);
        case (insn[15:12])
            4'h0: return (insn[11:0] inside {12'h000,12'h009,12'h019,12'h048,12'h058}) ||
                        (insn[7:0] inside {8'h29,8'h3a,8'hfa}) ||
                        (insn[3:0] == 2 && (insn[7] || insn[7:4] <= 4));
            4'h2: return insn[3:0] >= 7 && insn[3:0] <= 13;
            4'h3: return !(insn[3:0] inside {4'h1,4'h5,4'h9,4'ha,4'hd,4'he});
            4'h4: return (insn[3:0] inside {4'hc,4'hd}) ||
                        (insn[7:4] <= 2 && (insn[3:0] inside {4'h0,4'h1,4'h4,4'h5,4'h8,4'h9}) &&
                         insn[7:0] != 8'h14);
            4'h6: return insn[3:0] == 3 || insn[3:0] >= 7;
            4'h7, 4'he: return 1'b1;
            4'h8: return insn[11:8] == 8;
            4'hc: return insn[11:10] == 2'b10;
            4'hf: return insn[3:0] <= 5 || (insn[3:0] inside {4'hc,4'he}) ||
                        (insn[3:0] == 4'hd && (insn[7:4] <= 11 || insn[7:4] == 14 ||
                         (insn[7:4] == 15 && insn[8] && !(&insn[10:9]))));
            default: return 1'b0;
        endcase
    endfunction
`endif
    // An indexed access samples R0 at decode. Both the executing
    // instruction and an older retirement can still replace it. Check
    // both possible write addresses even for a non-writer, in either
    // register bank. Never extend this exception to carry or system data.
    logic touches_r0, prior_r0;
    always_ff @(posedge clk) begin
        if (decode_edge)
            touches_r0 <= dst_register == 0 || dec_write_base_reg == 0;
        prior_r0 <= touches_r0;
    end
    wire r0_busy = touches_r0 || (pipe_commit && prior_r0);
    // R0 dependencies and unconditional serialization are disjoint.
    // Decode the low-byte families in parallel. In particular bits 7:4
    // need no priority chain through the indexed and carry cases.
    wire [3:0] next_major = fetch_instruction[15:12];
    wire [3:0] next_subop = fetch_instruction[7:4];
    wire [3:0] next_minor = fetch_instruction[3:0];
    wire group0 = next_major == 4'h0;
    wire group4 = next_major == 4'h4;

    // STC, STS, their memory forms and MOVCA.L use the serial path.
    // ADDC and SUBC also need architectural carry at decode.
    wire read_control = next_subop <= 4'h4;
    wire save_system = next_subop[3:2] == 2'b00 || next_subop == 4'h5 ||
                       next_subop == 4'h6 || next_subop == 4'hf;
    wire read_special = next_subop == 4'h3 || next_subop == 4'hf;
    wire serial_zero = group0 && ((next_minor == 4'h2 && read_control) ||
                                 (next_minor == 4'ha && read_special) ||
                                 (next_minor == 4'h3 && next_subop == 4'hc));
    wire serial_four = group4 && ((next_minor == 4'h3 && read_control) ||
                                 (next_minor == 4'h2 && save_system));
    wire serial_carry = next_major == 4'h3 && (next_minor & 4'hb) == 4'ha;
    (* keep *) wire serial_required = serial_zero || serial_four || serial_carry;

    // An indexed operand can issue as soon as both potential R0
    // writers have cleared, independently of the system-register test.
    wire indexed_zero = group0 && next_minor[2] && !(&next_minor[1:0]);
    wire indexed_float = next_major == 4'hf && next_minor[3:1] == 3'b011;
    wire displaced_r0 = next_major == 4'h8 && !fetch_instruction[11] && !fetch_instruction[9];
    wire indexed_gbr = next_major == 4'hc &&
                       ((!fetch_instruction[11] && !(&fetch_instruction[9:8])) ||
                         (&fetch_instruction[11:10]));
    (* keep *) wire serial_indexed = indexed_zero || indexed_float || displaced_r0 || indexed_gbr;
    wire fetch_serial = serial_required || (serial_indexed && r0_busy);
    // Decode the major families in parallel. Only the matching family
    // can release a non-memory successor during a line fill.
    (* keep *) wire fill_0 = group0 && (
        (fetch_instruction[11:0] inside {12'h000,12'h009,12'h019,12'h048,12'h058}) ||
        (fetch_instruction[7:0] inside {8'h29,8'h3a,8'hfa}) ||
        (next_minor == 2 && (next_subop[3] || read_control)));
    (* keep *) wire fill_4 = group4 && ((next_minor inside {4'hc,4'hd}) ||
        (next_subop <= 2 && (next_minor inside {4'h0,4'h1,4'h4,4'h5,4'h8,4'h9}) &&
         fetch_instruction[7:0] != 8'h14));
    (* keep *) wire fill_23 = (next_major == 4'h2 && next_minor >= 7 && next_minor <= 13) ||
        (next_major == 4'h3 && !(next_minor inside {4'h1,4'h5,4'h9,4'ha,4'hd,4'he}));
    (* keep *) wire fill_67 = (next_major == 4'h6 && (next_minor == 3 || next_minor >= 7)) ||
        next_major == 4'h7 || next_major == 4'he;
    (* keep *) wire fill_8c = fetch_instruction[15:8] == 8'h88 || fetch_instruction[15:10] == 6'b110010;
    (* keep *) wire fill_f = next_major == 4'hf &&
        (next_minor <= 5 || (next_minor inside {4'hc,4'he}) ||
         (next_minor == 4'hd && (next_subop <= 11 || next_subop == 14 ||
          (next_subop == 15 && fetch_instruction[8] && !(&fetch_instruction[10:9])))));
    wire fill_simple = fill_0 || fill_4 || fill_23 || fill_67 || fill_8c || fill_f;
`ifdef VERILATOR
    always @(posedge clk) assert (fill_simple == refill_candidate(fetch_instruction));
`endif
`ifdef VERILATOR
    function automatic logic serialize_candidate(input logic [15:0] insn, input logic busy);
        casez (insn)
            16'h0??4, 16'h0??5, 16'h0??6, 16'h0??c, 16'h0??d, 16'h0??e,
            16'hf??6, 16'hf??7,
            16'h80??, 16'h81??, 16'h84??, 16'h85??,
            16'hc0??, 16'hc1??, 16'hc2??, 16'hc4??, 16'hc5??, 16'hc6??,
            16'hcc??, 16'hcd??, 16'hce??, 16'hcf??: return busy;
            16'h0?c3, 16'h3??a, 16'h3??e,
            16'h0?02, 16'h0?12, 16'h0?22, 16'h0?32, 16'h0?42, 16'h0?3a, 16'h0?fa,
            16'h4?03, 16'h4?13, 16'h4?23, 16'h4?33, 16'h4?43,
            16'h4?02, 16'h4?12, 16'h4?22, 16'h4?32, 16'h4?52, 16'h4?62, 16'h4?f2:
                return 1'b1;
            default: return 1'b0;
        endcase
    endfunction
    always @(posedge clk) if (!core_reset && fetch_valid) begin
        assert (fetch_serial == serialize_candidate(fetch_instruction, r0_busy));
        assert (!(serial_required && serial_indexed));
    end
    always @(posedge clk) if (!core_reset && fetch_valid && !in_stage(stage, DECODE)) begin
        assert (fetch_fp_system == dec_fp_system);
        assert (fr_candidate == fp_decode_register[3:1]);
        if (fr_source) assert (fetch_vector == (fp_decoded == FLOAT_VECTOR));
        if (fr_source && !needs_fr)
            assert (fp_decoded == FLOAT_OP && !dec_fp_pair && !dec_fp_system &&
                    (dec_ir[7:0] inside {8'h8d, 8'h9d}));
        assert (fill_simple == (resolved_op inside {NOP,MOV,ADD,SUB,AND_OP,OR_OP,XOR_OP,NOT_OP,MOV_T,
                                               EQ,HS,GE,HI,GT,TST,SHLL,SHLR,SHAR,INTEGER,
                                               FLOAT_OP,FLOAT_VECTOR,FLOAT_ARITH}));
        assert (fetch_serial == (((direct_offset_decode.from_r0 || direct_b_decode.from_r0) && r0_busy) ||
                                 decoded == MOVCA || direct_b_decode.control_select || dec_system_store ||
                                 decoded == ADDC || decoded == SUBC));
        if ((pipe_issue || (in_stage(stage, COMMIT) && fetch_consume && overlap)) &&
            (direct_offset_decode.from_r0 || direct_b_decode.from_r0)) begin
            assert (!r0_busy && !control_write && op != RTE);
            assert (|execute_dst[3:0] && |execute_base[3:0]);
            assert (!gpr_write_dst || |gpr_dst_index[3:0]);
            assert (!write_base_port || |gpr_base_index[3:0]);
        end
    end
`endif
    // If the critical load has retired, DONE frees the cache on
    // this edge. The next instruction can enter EXECUTE on the
    // following cycle, just as on a regular load completion.
    wire release_tail = refill_busy && dc_complete;
    assign refill_issue = ((refill_busy || critical_load) && fill_simple) || release_tail;
`ifdef VERILATOR
    logic check_tail;
    always @(posedge clk) begin
        check_tail <= !core_reset && release_tail && fetch_consume;
        if (!core_reset && release_tail)
            assert (!critical_load && !data_ready && !dcache.request &&
                    !data_bus_request && !data_bus_response && !in_stage(stage, DATA_WAIT));
        if (!core_reset && check_tail)
            assert (data_ready && !refill_busy && !refill_chain && !dc_complete);
    end
`endif
    assign prepared_word = refill_chain ? refill_word : dc_prepared_word;
    always_ff @(posedge clk) begin
        if (core_reset || dc_complete)
            refill_busy <= 0;
        else if (critical_load)
            refill_busy <= 1;
        refill_high <= mem_second;
        if (critical_load) critical_odd <= dc_address[2];
        if (mem_double && critical_load) begin
            refill_word <= dc_address[2] ? mem_rdata : refill_high;
            refill_queued <= dc_address[2] ? mem_second : mem_rdata;
        end else if (mem_double && refill_chain) begin
            refill_word <= refill_queued;
            refill_queued <= critical_odd ? mem_rdata : refill_high;
        end else begin
            refill_word <= mem_rdata;
        end
        refill_chain <= !core_reset && pipe_issue && refill_next;
        chain_store <= !core_reset && pipe_issue && (direct_request || chain_store) &&
                       early_store && adjacent_push;
        chain_load <= !core_reset && pipe_issue &&
                      (((direct_request || chain_load) && early_load && adjacent) || refill_next);
    end
`ifdef VERILATOR
    always @(posedge clk) if (!core_reset) begin
        if (in_stage(stage, DATA_REQ))
            assert (ic_request_page == ic_array);
        if (in_stage(stage, DATA_WAIT)) begin
            assert (data_wait_memory == (!data_wait_ubc && !data_wait_ic_array &&
                                         !cache_array && !operand_ram));
        end
        if (critical_load)
            assert (!dc_complete && data_cacheable && bus_state == BUS_REPLY && !data_ready);
        if (refill_chain)
            assert (refill_received[dc_address[4:2]] &&
                    refill_word == refill_check[dc_address[4:2]]);
        if (refill_chain)
            assert (chain_load && !data_ready && refill_busy && !early_load &&
                    dc_address[31:5] == dcache.saved_addr[31:5]);
        if (refill_busy)
            assert (!in_stage(stage, DATA_WAIT) && !mem_valid && !data_ready && !data_bus_request);
    end
`endif
`ifdef VERILATOR
    always @(posedge clk) if (!core_reset && chain_load) begin
        assert (pipe_commit && in_stage(stage, EXECUTE) && !execute_fault && !in_slot);
        assert (!mmu_enabled && !ubc_enabled && !oc_ram_mode && !oc_index_mode && oc_enable);
        assert (op == LOAD && size == LONGWORD && data_wstrb == 0 && (early_load || refill_chain));
        assert (effective_addr == {dc_address, 2'b00} && !data_pair_pending && !cache_array);
    end
`endif
`ifdef VERILATOR
    always @(posedge clk) if (!core_reset && chain_store) begin
        assert (pipe_commit && in_stage(stage, EXECUTE) && !execute_fault && !in_slot);
        assert (!chain_load && !refill_chain && !refill_busy && !ubc_enabled && !mmu_enabled);
        assert (!oc_ram_mode && !oc_index_mode && oc_enable && data_cacheable && data_copyback);
        assert (op == STORE && fp_mem && !fp_pair && pre && size == LONGWORD && data_wstrb == 4'hf);
        assert (!cache_array && !operand_ram && !system_store && !control_transfer);
        assert (effective_addr == {dc_address, 2'b00} && effective_addr[31:5] == data_addr[31:5]);
        assert (early_store && dcache.finish_store && dcache.wdata == fp_source[31:0]);
    end
    always @(posedge clk) if (!core_reset && dcache.finish_store && dcache.request)
        assert (chain_store);
`endif
    wire issuing_operand = in_stage(stage, DATA_REQ) || direct_request || chain_load || chain_store;
    // Fold the PC-relative choice into the other index sources while
    // the register and displacement sum is still propagating.
    (* keep *) wire dc_use_sum = in_stage(stage, EXECUTE) && !chain_load && !chain_store && !pc_relative;
    assign dc_lookup_index = dc_use_sum ? operand_low[13:2] :
        (chain_load || chain_store) ? dc_address[13:2] :
        in_stage(stage, EXECUTE) ? pc_operand_address[13:2] :
        in_stage(stage, DATA_TRANSLATE) ?
        (cache_array ? data_index :
         {oc_index_mode ? data_va25 : data_index[13],
          oc_ram_mode && oc_enable ? operand_ram : data_index[12], data_index[11:2]}) :
        {dc_index[13:3], dc_index[2] || in_stage(stage, FP_SECOND)};
    wire dc_offer = issuing_operand && !ic_array && !refill_chain;
    // The existing scalar issuer chains only adjacent loads or stores.
    // The cache checks the data and tag of dc_lookup_index independently.
    wire [13:2] dc_step_index =
        {dc_address[13:5], dc_address[4:2] + (op == STORE ? 3'd7 : 3'd1)};
    fes_sh4_dcache #(.STREAM_WRAM_REFILL(STREAM_WRAM_REFILL)) dcache (
        .clk, .reset(core_reset), .invalidate_all(ccr_write && data_wdata[3]), .request(dc_offer), .ready(data_ready),
        .step_index(dc_step_index),
        .allow_early_load(op == LOAD && !ubc_enabled && !sys_load && !control_transfer),
        .allow_early_store(op == STORE && !ubc_enabled && !data_pair_pending),
        .early_load, .early_store, .prepared_match, .prepared_word(dc_prepared_word),
        .prepare(in_stage(stage, EXECUTE) || in_stage(stage, DATA_TRANSLATE) || in_stage(stage, FP_SECOND) ||
                 (in_stage(stage, DATA_TLB_WAIT) && mmu_response)),
        .address(dc_address), .index(dc_lookup_index),
        .array_access(cache_array || operand_ram), .array_data(cache_data_array || operand_ram), .array_assoc(cache_assoc), .address_cacheable(data_cacheable), .address_copyback(data_copyback),
        .purge_before_read(op == TAS), .maintenance(cache_command), .allocate_without_read(op == MOVCA),
        .wstrb(data_wstrb), .wdata(chain_store ? fp_source[31:0] : data_wdata),
        .complete(dc_complete), .critical_word, .rdata(data_read_word),
        .bus_request(data_bus_request), .bus_writeback(data_bus_writeback), .bus_read_line(data_bus_read_line), .bus_ready(data_bus_ready),
        .bus_address(data_bus_addr), .bus_wstrb(data_bus_wstrb), .bus_wdata(data_bus_wdata), .bus_victim(mem_victim), .bus_preview(dc_preview),
        .sq_collect, .sq_payload(sq_wdata),
        .bus_response(data_bus_response), .bus_r_last(mem_r_last), .bus_rdata(mem_rdata),
        .bus_double(mem_double), .bus_second(mem_second)
    );

    // Data gets priority between requests. A read retains its owner through
    // the terminal reply, even if a redirect has abandoned the instruction.
    // On reads only, request the two-word data port on a cache refill.
    // Keep the first lane on the existing 32-bit response. The
    // instruction side and the writeback prediction keep their formats.
    assign mem_preview = mem_wstrb == 0 ?
        {mem_read_line && !bus_fetch && !bus_sq, 14'd0} : dc_preview;
    assign bus_reply_last = !mem_read_line || mem_r_last;
    assign mem_valid = !reset && bus_state == BUS_SEND;
    assign data_bus_ready = mem_valid && mem_dcache_ready && !bus_fetch && !bus_sq;
`ifdef VERILATOR
    always @(posedge clk)
        assert (data_bus_ready == (mem_valid && mem_ready && !bus_fetch && !bus_sq));
`endif
    assign data_bus_response = bus_state == BUS_REPLY && mem_rvalid && !bus_fetch && !bus_sq;
    assign fetch_read_ready = bus_state == BUS_IDLE && !data_bus_request && !(in_stage(stage, SQ_WORD) || in_stage(stage, SQ_SEND)) && !mem_lock;
    assign fetch_response = bus_state == BUS_REPLY && mem_rvalid && bus_fetch;
    // A prepared resident byte or word uses the same signed alignment
    // as a refill response. Keep the candidate private on a miss.
    // Only the execute-stage chain can select a refill beat. At regular
    // request and reply edges the signed result comes from a resident
    // word or the registered response, respectively.
    wire load_candidate = in_stage(stage, DATA_REQ) || in_stage(stage, DATA_TRANSLATE);
    assign load_word = load_candidate ? dc_prepared_word : data_read_word;
`ifdef VERILATOR
    always @(posedge clk) if (!core_reset) begin
        if ((in_stage(stage, DATA_TRANSLATE) && direct_request) || in_stage(stage, DATA_REQ))
            assert (!refill_chain && prepared_word == dc_prepared_word);
        if (in_stage(stage, DATA_WAIT) && op == LOAD && fp_mem && !data_wait_ubc &&
            (data_wait_ic_array ? ic_array_complete : data_complete))
            assert (data_addr_lane == 0 && size == (fp_pair ? QUADWORD : LONGWORD) &&
                    data_read_word == load_value);
`ifndef FES_DC_NO_USER_BREAK
        if (ubc_access && !ubc_management)
            assert (!load_candidate && !issuing_operand);
`endif
    end
`endif
    // The local register file has one selector. Decode the low address
    // independently of the page and the writeback enable. The MMU returns
    // zero at CCR, the event registers, PVR and the two QACRs.
    logic [31:0] ccn_special;
    always_comb begin
        case (mmu_register_index)
            7: ccn_special = {16'b0, ic_index_mode, 6'b0, ic_enable, oc_index_mode,
                              1'b0, oc_ram_mode, 2'b0, p1_copyback, direct_write_through, oc_enable};
            8: ccn_special = {22'b0, tra, 2'b00};
            9: ccn_special = {20'b0, expevt};
            10: ccn_special = {20'b0, intevt};
            12: ccn_special = 32'h0402_05c1; // SH7091 processor version (PVR).
            14, 15: ccn_special = {27'b0, qacr[data_addr[2]], 2'b0};
            default: ccn_special = '0;
        endcase
    end
    assign local_read_value = mmu_reg_rdata | ccn_special;
`ifdef VERILATOR
    always @(posedge clk) if (!core_reset && in_stage(stage, DATA_TRANSLATE)) begin
        if (ccr_register || ccn_status_register || qacr_register) assert (mmu_reg_rdata == 0);
        if (mmu_register) assert (ccn_special == 0);
    end
`endif

    // Select all byte lanes and the two possible sign bits in parallel.
    // The selectors depend only on the address and width. A bad alignment
    // retains the zero-fill of the original shift until the fault wins.
    wire [3:0] load_lane = 4'b0001 << data_addr_lane;
    wire [3:0] second_lane = load_lane << 1;
    wire [3:0] signs = {load_word[31], load_word[23], load_word[15], load_word[7]};
    wire sign_byte = |(signs & load_lane & {4{size == BYTE}});
    wire sign_word = |(signs & second_lane & {4{size == WORD}});
    wire wide_read = size == LONGWORD || size == QUADWORD;
    assign load_value[7:0] = ({8{load_lane[0]}} & load_word[7:0]) |
                             ({8{load_lane[1]}} & load_word[15:8]) |
                             ({8{load_lane[2]}} & load_word[23:16]) |
                             ({8{load_lane[3]}} & load_word[31:24]);
    assign load_value[15:8] = {8{sign_byte}} |
                              ({8{size != BYTE && load_lane[0]}} & load_word[15:8]) |
                              ({8{size != BYTE && load_lane[1]}} & load_word[23:16]) |
                              ({8{size != BYTE && load_lane[2]}} & load_word[31:24]);
    assign load_value[31:16] = {16{sign_byte || sign_word}} |
                               ({16{wide_read && load_lane[0]}} & load_word[31:16]) |
                               ({16{wide_read && load_lane[1]}} & {8'b0, load_word[31:24]});

    // All SH7091 peripheral pages have an FF prefix and bits 17:12 clear.
    // Capture that common decode with the address, including on retries.
    // Sample the selected payload before BUS_SEND, independently of fetch
    // cancellation. Only the sequencer may publish the candidate, and both
    // a pending request and an unused locked payload remain stable.
    always_ff @(posedge clk) begin
        if (bus_state == BUS_IDLE && !core_reset && (!mem_lock || sq_request || data_bus_request)) begin
            mem_read_line <= sq_request ? sq_packed : (data_bus_request ? data_bus_read_line : fetch_read_line);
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
    wire serial_capture = ONE_HOT_STAGE ? stage[STAGE_CAPTURE_BIT] :
                          in_stage(stage, ISSUE) || in_stage(stage, COMMIT);
    assign instruction_capture = pipe_issue || serial_capture;
    always_ff @(posedge clk) begin
        if (instruction_capture) begin
            ir <= fetch_instruction;
            // Predecode the selector with IR, but read the system register
            // later so a preceding instruction can still commit its value.
            case (fetch_instruction[7:4])
                4'h0: system_source <= 5'b00001;
                4'h1: system_source <= 5'b00010;
                4'h5: system_source <= 5'b00100;
                4'h6: system_source <= 5'b01000;
                default: system_source <= 5'b10000;
            endcase
            offset_from_reg <= (fetch_instruction & 16'hf0ff) inside {16'h0023, 16'h0003};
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

    logic [4:0] held_operand;
    always_ff @(posedge clk)
        if (instruction_capture)
            held_operand <= {fetched_a_from_gbr, fetched_a_register};
    assign {a_from_gbr, a_register} = in_stage(stage, DECODE) ?
                                      held_operand : {fetched_a_from_gbr, fetched_a_register};
    assign {dst_other_bank, dst_register} = write_destination(dec_ir);
    always_comb begin
        casez (dec_ir)
            16'b0000_????_1???_0010, 16'b0100_????_1???_0011: b_from_other_bank = 1'b1;
            default: b_from_other_bank = 1'b0;
        endcase
    end
    assign direct_b_decode = decode_direct_b(dec_ir);
    assign direct_offset_decode = decode_offset(dec_ir);
    assign fp_opcode_tail = decode_fp_tail(dec_ir[11:0]);
    assign fp_decode_register = dec_ir[9:0] == 10'h1fd ? {dec_ir[11:10], 2'b10} :
                                dec_ir[7:0] == 8'hed ? {dec_ir[9:8], 2'b00} :
                                dec_ir[3:0] == 4'hd ? dec_ir[11:8] : dec_ir[7:4];

    // Interlock state read during decode. Integer reads forward explicitly.
    // T-dependent branches read T in EXECUTE, after the previous writer.
    wire fr_source = fetch_instruction[15:12] == 4'hf &&
                     !(fetch_instruction[3:0] inside {4'h6,4'h8,4'h9});
    // FLDI0/1 ignore the old FR contents and replace the entire scalar.
    // Keep their format, interrupt and matrix interlocks unchanged.
    wire needs_fr = fr_source && !(fetch_instruction[7:0] inside {8'h8d, 8'h9d});
    wire fetch_vector = fetch_instruction[7:0] == 8'hed || fetch_instruction[9:0] == 10'h1fd;
    // Each FR half has its own RAM. A single write to the opposite
    // half cannot collide with the selected scalar source. Keep all
    // vector, paired, MAC and mode-changing cases serialized as before.
    wire lane_unary = fetch_instruction[3:0] == 4'hd;
    wire lane_scalar = !fpscr[19] && !fpscr[20] &&
                       (fetch_instruction[3:0] <= 4'hc ||
                        (lane_unary && !(&fetch_instruction[7:5])));
    wire lane_rhs = lane_unary ? fetch_instruction[8] : fetch_instruction[4];
    wire lane_lhs = lane_unary || fetch_instruction[3:0] <= 4'h5;
    wire lane_write = lane_scalar && !fp_pair && op != FLOAT_VECTOR;
    wire different_fr = lane_write && lane_rhs != n[0];
    wire old_different_fr = lane_scalar && !pipe_matrix && lane_rhs != pipe_number[0];
    wire independent_fr = different_fr && (!lane_lhs || fetch_instruction[8] != n[0]);
    assign overlap = !double_write && !control_write && op != RTE &&
                     !fp_write_fpscr && !(op == FLOAT_OP && (ir == 16'hfbfd || ir == 16'hf3fd)) &&
                     !(fp_commit_register && needs_fr && !different_fr && fp_write_number[3:1] == fr_candidate) &&
                     !fetch_serial;

    // One older, irrevocable result can retire during the next EXECUTE.
    // For ordinary direct cached accesses, a completed miss has the
    // same writeback contract as a hit. DONE releases the cache on the
    // same edge and a successor can use the RAMs in EXECUTE.
    wire overlap_wait = in_stage(stage, DATA_WAIT) && data_cacheable &&
                        data_wait_memory && overlap_operand;
    wire pipe_done = overlap_wait && data_complete;
    assign pipe_load = !(fp_mem && fp_pair) &&
                       (pipe_done || chain_load || chain_store || sq_writeback);
    // Decode the integer classes while the operands are fetched. Do
    // not put the common exception and all commit predecessors on the
    // enables of the following decode. These operations have no address,
    // privilege or slot tests besides the global interlocks below.
    // A simple issue has no secondary integer or FP operation.
    // Check fall-through separately. The forwarded T bit is needed
    // only at the final decision to consume the successor.
    wire integer_class = (in_stage(stage, EXECUTE) &&
                         (simple_integer || (op == INTEGER && alu_direct))) ||
                         (in_stage(stage, INTEGER_RESULT) && !(|alu_flag_mask[3:1]));
    // A register move already has its result in EXECUTE. For arithmetic
    // the masked trap decision, target FR and next reader are all known
    // before the FPU signals completion. Keep moves to FPUL/FPSCR serial.
    wire scalar_move = !fetch_fp_system && in_stage(stage, EXECUTE) &&
                       !fp_pair && op == FLOAT_OP && fp_commit_register;
    wire scalar_wait = !fetch_fp_system && in_stage(stage, FP_WAIT) &&
                       scalar_to_fr && masked_scalar && !fp_scalar_causes[5];
    // Keep both pairs free of simultaneous reads at the handoff. An
    // integer instruction or load can start while the high pair retires.
    // matrix_release already requires an independent integer successor.
    wire pipe_vector = matrix_release || (matrix_final && !fr_source && !fetch_fp_system);
    // Compare the pending FR pair with each source independently.
    // The T flag and memory hit still qualify their own issue classes.
    wire prev_matches = fetch_instruction[9:0] == 10'h1fd ?
                        pipe_number[3:1] == {fetch_instruction[11:10],1'b1} :
                        fetch_instruction[7:0] == 8'hed ?
                        pipe_number[3:1] == {fetch_instruction[9:8],1'b0} :
                        fetch_instruction[3:0] == 4'hd ?
                        pipe_number[3:1] == fetch_instruction[11:9] :
                        pipe_number[3:1] == fetch_instruction[7:5];
    wire current_matches = n[3:1] == fetch_instruction[11:9] ||
                           (fetch_instruction[3:0] != 4'hd && n[3:1] == fetch_instruction[7:5]) ||
                           fetch_instruction[3:0] == 4'he || fetch_vector;
    // A nonterminal critical word cannot release an ordinary
    // successor. Check DONE directly, in parallel with the continuing
    // refill cases, instead of merging the critical word into DONE
    // and then testing for it again.
    (* keep *) wire normal_ready = data_ready || (overlap_wait && dc_complete && !critical_load) || refill_issue;
    // Resolve the opcode interlocks alongside the two issue classes.
    // SR.FD, the R0 dependency and the pending matrix interlock
    // apply to both classes and can be tested independently.
    (* keep *) wire opcode_ready = !execute_fpu_disabled && !fetch_serial && !matrix_block;
    wire issue_window = fetch_valid && !ubc_trap &&
                        (!in_slot || pipe_slot) && !mmu_enabled && !ubc_enabled && !irq_ready && !nmi_ready &&
                        !dual_retire && !control_transfer;
    wire pipe_window = issue_window && opcode_ready;
    wire pipe_base = pipe_window && (normal_ready || refill_next);
    // Test both pending FR writers in parallel with the issue class.
    // A prepared resident still needs its own tag match below.
    (* keep *) wire fr_available = !needs_fr ||
        !((pipe_commit && pipe_fr && prev_matches && !old_different_fr) ||
          (fp_commit_register && current_matches && !independent_fr));
    // A resident request already requires data_ready. For all other
    // classes the adjacent refill beat can qualify the result of the
    // instruction and hazard checks on the final issue gate.
    (* keep *) wire resident_candidate = issue_window && resident_request && !(fp_mem && fp_pair);
    wire other_class = pipe_load || integer_class || scalar_move || pipe_branch;
    (* keep *) wire other_candidate = issue_window && (other_class || pipe_vector);

    // Keep reset off the path from the dot packer through the last-row
    // test to the PC and operand enables. The same issue window checks
    // fetch, interrupt and translation eligibility for both matrix cases.
    // The final decode enable still vetoes every piped capture on reset.
    wire rows_present = &(fp_matrix_rows_done | (fp_matrix_first_done & fp_dot_presented));
    wire presented_error = fp_retire_causes[5] ||
        (fp_dot_presented[0] && fp_dot_causes[5]) ||
        (fp_dot_presented[1] && fp_dot_high_causes[5]);
    wire vector_decode = in_stage(stage, FP_WAIT) && masked_matrix &&
        (rows_present ? (!presented_error && !fr_source && !fetch_fp_system)
                      : (!in_slot && matrix_next_ok));
    (* keep *) wire decode_candidate = issue_window && (other_class || vector_decode);
    // Check both late replies in parallel. Neither a tag lookup nor
    // the last normalization step gates the other issue classes.
    // FP_WAIT excludes the DATA_WAIT critical word. A prior refill
    // may still occupy the cache, so retain its exact release rules.
    (* keep *) wire background_ready = data_ready || (refill_busy && (fill_simple || dc_complete)) ||
                                       (refill_chain && data_bus_response && adjacent);
    (* keep *) wire scalar_ready = scalar_wait && issue_window && opcode_ready &&
                                   fr_available && background_ready;
    wire issue_resident = resident_candidate && fr_available && opcode_ready;
    wire other_ready = fr_available && opcode_ready && (normal_ready || refill_next);
    // Resolve the local branch condition before the line-fill gate.
    (* keep *) wire plain_candidate = in_stage(stage, EXECUTE) && br_local_plain &&
                                      issue_window && (t == ir[9]);
    wire issue_plain = plain_candidate && other_ready;
    wire issue_other = (other_candidate || plain_candidate) && other_ready;
    wire issue_scalar = scalar_ready && fp_arith_done;
    wire issue_hit = issue_resident && prepared_match;
    wire pipe_step = issue_other || issue_scalar || issue_hit;
    assign pipe_issue = !core_reset && pipe_step;
    (* keep *) wire decode_early = in_stage(stage, DECODE) || serial_capture ||
                                  (!core_reset && decode_candidate && other_ready);
    assign decode_edge = decode_early || (!core_reset &&
                         (issue_plain || issue_scalar || (issue_resident && prepared_match)));
`ifdef VERILATOR
    wire pipe_test = (in_stage(stage, EXECUTE) &&
                      (simple_integer || (op == INTEGER && alu_direct) ||
                       (br_local_plain && t == ir[9]))) ||
                     (in_stage(stage, INTEGER_RESULT) && !(|alu_flag_mask[3:1]));
    wire pipe_scalar = !fetch_fp_system &&
                       ((in_stage(stage, FP_WAIT) && scalar_final && scalar_to_fr) ||
                        (in_stage(stage, EXECUTE) && !fp_pair && op == FLOAT_OP && fp_commit_register));
    wire prior_other = issue_window && (pipe_load || pipe_test || pipe_scalar ||
                      pipe_branch || pipe_vector) && fr_available && opcode_ready &&
                      (normal_ready || refill_next);
    always @(posedge clk) begin
        if (!core_reset) begin
            assert (fp_dot_presented == {fp_dot_high_done,fp_dot_low_done});
            assert (presented_error == matrix_error);
            assert (decode_candidate == other_candidate);
        end
        assert (decode_edge == (in_stage(stage, DECODE) || instruction_capture));
    end
`endif
    // A local branch is itself an issue class. Its saved PC never
    // depends on a resident tag or on any other instruction class.
    wire issuing_branch = !core_reset && pipe_base && fr_available && pipe_branch;
    // Fetch registers below are already in the !core_reset arm. Their
    // enable need not wait for reset to qualify the branch direction.
    assign pc_advance = pipe_step || serial_consume;
    // Keep the prepared hit as the last input to the cache consume.
    // Interrupts and serial captures still use the real issue window.
    (* keep *) wire turn_without_tag = issue_other || issue_scalar || serial_consume || branch_restart;
    assign cache_turn = turn_without_tag || (issue_resident && prepared_match);
`ifdef VERILATOR
    always @(posedge clk) assert (cache_turn == (pc_advance || branch_restart));
`endif

    // The prepared tag selects a write enable only. Resolve reset, fault,
    // branch and sequential target in parallel with that RAM read.
    wire vector_target = in_stage(stage, EXCEPTION) && !(in_stage(stage, COMMIT) && !ubc_trap);
    // The address register already has an unconditional restart path.
    // Use the pre-reset vector offer from decode for its enable only.
    // Keep the accepted reply on consume, issue and every row write.
    // Every sequential path waits for the same matrix interlock.
    // Collect the non-matrix permissions before applying that veto.
    (* keep *) wire step_ready = !execute_fpu_disabled && !fetch_serial && fr_available;
    wire step_decode = (decode_candidate || plain_candidate) && (normal_ready || refill_next);
    wire step_scalar = scalar_wait && issue_window && background_ready && fp_arith_done;
    (* keep *) wire advance_untagged = serial_offer || (step_ready && (step_decode || step_scalar));
    (* keep *) wire advance_resident = resident_candidate && step_ready;
    wire restart_fetch = core_reset || vector_target || redirect || branch_restart;
    wire update_fetch = restart_fetch ||
        (!matrix_block && (advance_untagged || (advance_resident && prepared_match)));
    wire [31:0] fetch_target = core_reset ? RESET_PC : vector_target ? vector_pc :
                               redirect ? next_pc :
                               (branch_restart || (pipe_branch && taken)) ? branch_fetch_pc :
                               prefetch_slot_target ? delay_target : fetch_pc + 32'd2;
    always_ff @(posedge clk)
        if (update_fetch)
            fetch_pc <= fetch_target;
`ifdef VERILATOR
    logic [4:0] checked_region;
    logic checked_wrap, checked_t;
    always_ff @(posedge clk) begin
        if (!core_reset) begin
            assert (checked_region == {fetch_region_high, fetch_region_p4, fetch_region_operand_ram,
                                       fetch_region_mmu_allowed, fetch_region_uncached});
            assert (checked_wrap == (&fetch_pc[25:1]));
            if (checked_t)
                assert (wb_direct_t == ((use_left && wb_shift_left_t) ||
                                        (use_right && wb_shift_right_t) || wb_set_t));
        end
        if (core_reset) begin
            checked_t <= 1'b0;
            checked_wrap <= &RESET_PC[25:1];
            checked_region <= fetch_region(RESET_PC[31:26]);
        end else begin
            if (in_stage(stage, EXECUTE)) checked_t <= 1'b1;
            if (in_stage(stage, EXCEPTION) && !(in_stage(stage, COMMIT) && !ubc_trap)) begin
                checked_wrap <= &vector_pc[25:1];
                checked_region <= fetch_region(vector_pc[31:26]);
            end else if (redirect) begin
                checked_wrap <= &next_pc[25:1];
                checked_region <= fetch_region(next_pc[31:26]);
            end else if (branch_restart || pc_advance) begin
                if (branch_restart || (pipe_branch && taken))
                    checked_wrap <= &branch_fetch_pc[25:1];
                else if (prefetch_slot_target)
                    checked_wrap <= &delay_target[25:1];
                else begin
                    checked_wrap <= (&fetch_pc[25:2]) && !fetch_pc[1];
                    checked_region <= fetch_region(fetch_pc[31:26] + {5'b0, checked_wrap});
                end
            end
        end
    end
    always @(posedge clk)
        assert (update_fetch == (core_reset || vector_target || redirect || branch_restart || pc_advance));
`endif

    // A same-page lookup is already in EXECUTE, in an untranslated
    // cacheable region. A delayed branch must actually issue its slot.
    // A plain taken BT/BF only discards a presented successor.
    assign branch_redirect = taken &&
        ((br_local_slot && pipe_base && fr_available) ||
         (br_local_plain && ir[7:0] != 8'hff && fetch_valid));
`ifdef VERILATOR
    always @(posedge clk) if (!core_reset && branch_lookup) begin
        assert (!in_stage(stage, ISSUE) && !in_stage(stage, COMMIT));
        assert (branch_redirect == (!sequential_fetch && fetch_cacheable && (pc_advance || branch_restart)));
    end
`endif
`ifdef VERILATOR
    wire pipe_eligible = pipe_base &&
                         !(pipe_commit && pipe_fr && needs_fr && prev_matches && !old_different_fr) &&
                         !(fp_commit_register && needs_fr && current_matches && !independent_fr);
    logic [31:0] decoded_system_value;
    always @(posedge clk) begin
        assert (pipe_window == (!matrix_block && fetch_valid && !ubc_trap && !(fp_instruction && sr[15]) &&
                (!in_slot || pipe_slot) && !mmu_enabled && !ubc_enabled && !irq_ready && !nmi_ready &&
                !dual_retire && !control_transfer && !fetch_serial));
        assert (prior_other == (issue_other || issue_scalar));
        assert (pipe_step == (prior_other || (issue_resident && prepared_match)));
        assert (issuing_branch == (pipe_issue && pipe_branch));
        if (decode_edge) decoded_system_value <= sys_value;
        if (!core_reset && fetch_valid) begin
            if (needs_fr && lane_scalar && (pipe_issue || (fetch_consume && in_stage(stage, COMMIT)))) begin
                assert (fetch_instruction == dec_ir && !fp_candidate_pair && !fetch_vector);
                assert (fp_decode_register[0] == lane_rhs);
                if (pipe_issue && pipe_commit && pipe_fr && prev_matches)
                    assert (!pipe_matrix && pipe_number[0] != fp_decode_register[0]);
                if (pipe_issue && fp_commit_register && current_matches) begin
                    assert (!fp_pair && op != FLOAT_VECTOR && fp_write_number[0] != fp_decode_register[0]);
                    assert (!(fp_decoded == FLOAT_ARITH && fp_write_number[0] == dec_ir[8]));
                end
                if (in_stage(stage, COMMIT) && overlap && fp_commit_register &&
                    fp_write_number[3:1] == fr_candidate)
                    assert (!fp_pair && op != FLOAT_VECTOR && fp_write_number[0] != fp_decode_register[0]);
            end
            assert (prev_matches == (pipe_number[3:1] == fr_candidate));
            assert (matrix_hits == (fr_candidate == {matrix_target, 1'b1}));
            if (in_stage(stage, DATA_WAIT)) begin
                assert (critical_operand == (op == LOAD && !sys_load && !control_transfer &&
                                             !(fp_mem && fp_pair)));
                assert (overlap_operand == ((op == LOAD || op == STORE) && !sys_load && !system_store));
            end
            if (in_stage(stage, FP_WAIT))
                assert (background_ready == (normal_ready || refill_next));
            assert (current_matches == (n[3:1] == fr_candidate || n[3:1] == fetch_instruction[11:9] ||
                                        fetch_instruction[3:0] == 4'he || fetch_vector));
        end
        if (!core_reset) begin
            assert (dual_retire == double_write && pc_advance == fetch_consume);
            assert (normal_ready == (data_ready || (pipe_done && !critical_load) || refill_issue));
            assert (issue_resident == (pipe_base && resident_request && !(fp_mem && fp_pair) && fr_available));
            if (decode_edge && dec_ir[15:12] != 4'hf) assert (!fp_format_error);
            assert (pipe_step == (pipe_eligible &&
                    (pipe_load || (direct_finish && !(fp_mem && fp_pair)) || pipe_test ||
                     pipe_scalar || pipe_branch ||
                     ((matrix_release || matrix_final) && !fr_source && !fetch_fp_system))));
            assert ((pc_advance && pipe_branch) == issuing_branch);
            if (in_stage(stage, EXECUTE) && system_store)
                assert (decoded_system_value == system_store_value);
        end
    end
`endif
    always_ff @(posedge clk) begin
        pipe_commit <= pipe_issue;
        pipe_fr <= fp_commit_register && !matrix_release;
        pipe_compare <= fp_compare;
        pipe_causes <= op == FLOAT_ARITH || (fp_matrix_op && !matrix_release);
        pipe_matrix <= fp_matrix_op && !matrix_release;
        pipe_number <= fp_matrix_op ? {ir[11:10], 2'b10} : n;
    end
`ifdef VERILATOR
    always @(posedge clk) if (!core_reset && in_stage(stage, EXECUTE) && op == INTEGER && alu_direct) begin
        assert (!(|alu_flag_mask[3:1]));
        if (arith_subtract) assert (b == 1 && (ir & 16'hf0ff) == 16'h4010 &&
                                    arithmetic[31:0] == a - 1 && alu_flag_value[0] == (a == 1));
    end
    always @(posedge clk) if (!core_reset && in_stage(stage, EXCEPTION) && exception_from_trap)
        assert (pc_plus_two == pc + 32'd2);
    always @(posedge clk) if (!core_reset && branch_restart) begin
        assert (fetch_pc == pc_plus_two && target == branch_fetch_pc && !execute_fault &&
                !fetch_consume && !pipe_issue && !ubc_trap && commit_next);
        assert (!fetch_response && !fetch_read);
    end
    always @(posedge clk) if (!core_reset && matrix_pending) begin
        assert (!fp_causes[5] && fpscr[11:7] == 0 && !take_interrupt);
        assert (!fp_write_fpul && !fp_write_fpscr && !fp_vector_offer);
        assert (fp_write_register == (matrix_low || matrix_high || scalar_port));
        assert ($onehot0({matrix_low, matrix_high, scalar_port}));
        if (scalar_port) begin
            assert (!matrix_port && !fp_update_exceptions && !fp_matrix_op);
            assert (fpu_regs.write_number[3:2] != matrix_target && !fpu_regs.write_pair);
            assert (fpu_regs.write_value == fp_result);
        end
        if (in_stage(stage, EXECUTE) && (fp_instruction || fp_system)) begin
            assert (!fp_pair && !fp_system && fp_commit_register && n[3:2] != matrix_target);
            assert ((op == LOAD && fp_mem && ir[3:1] == 3'b100) ||
                    (op == FLOAT_OP && (ir[7:0] inside {8'h8d,8'h9d})));
        end
        assert (!fetch_consume || (!in_stage(stage, DECODE) &&
                (matrix_successor(dec_ir) || matrix_handoff || matrix_scalar)));
        if (fetch_consume && matrix_scalar) begin
            assert (fetch_instruction == dec_ir && !needs_fr && !dec_fp_pair && !fp_format_error);
            assert (!dec_fp_system && !sr[15] && fetch_instruction[11:10] != matrix_target);
        end
        if (fetch_consume && !matrix_next_ok && !matrix_scalar) begin
            assert (matrix_high && !matrix_low && fp_write_register && fp_update_exceptions);
            assert (fetch_instruction[15:12] == 4'hf && !in_stage(stage, DECODE));
            assert (fp_decode_register[3:1] != {matrix_target, 1'b1});
        end
        if (fetch_consume && dec_ir[15:12] == 0) begin
            assert (decoded == MOVCA && !dec_fp_mem && fetch_serial);
            assert (!pipe_issue);
        end
        assert (!fp_update_exceptions || matrix_high);
        if (matrix_low || matrix_high) begin
            assert (matrix_port && fpu_regs.write_pair);
            assert (fpu_regs.write_number == {matrix_target, matrix_high, 1'b0});
        end
        if (matrix_low) begin
            assert (&fp_matrix_first_done);
            assert (fpu_regs.write_value == {fp_vector_value[0],fp_vector_value[1]});
        end
        if (matrix_high) begin
            assert (&fp_matrix_rows_done && fp_update_exceptions);
            assert (fpu_regs.write_value == {fp_vector_value[2],fp_vector_value[3]});
        end
    end
    always @(posedge clk) if (!core_reset && matrix_final) begin
        assert (&fp_matrix_first_done && !fp_completion_trap && !fp_causes[5]);
        assert (fp_write_register && !pipe_commit && fp_write_number == {ir[11:10], 2'b00});
        if (pipe_issue) assert (!fr_source && !dec_fp_system);
    end
    always @(posedge clk) if (!core_reset && pipe_commit && pipe_matrix)
        assert (pipe_fr && pipe_causes && pipe_number[1:0] == 2'b10 && &fp_matrix_rows_done);
    always @(posedge clk) if (!core_reset && sq_writeback) begin
        assert (sq_bank_available && sq_region && data_wstrb == 4'hf);
        assert (!translate_address_error && !ubc_finish_access && !mmu_required_store);
        assert (!cache_array && !ubc_selected && !qacr_register && !ccn_access && !data_mapped && !mmu_array);
    end
    always @(posedge clk) if (pipe_issue) begin
        assert (commit_next && !ubc_wait && !ubc_trap && !exception_present);
        if (pipe_branch)
            assert (delayed && !write_pr && !in_slot && fetch_pc == pc_plus_two &&
                    (!taken || target == branch_fetch_pc));
        if (in_slot)
            assert (pipe_slot && fetch_pc == delay_target && !rte_slot && !slot_wrote_pr);
        if (in_stage(stage, DATA_TRANSLATE) && direct_sq_store)
            assert (!translate_address_error && !mmu_required_store);
    end
    always @(posedge clk) if (!core_reset && pipe_commit) begin
        assert (!wb_is_mova && pipe_value == wb_value);
        assert (in_stage(stage, EXECUTE) && !ubc_enabled);
        if (double_write) assert (write_op == LOAD && !gpr_decode && !pipe_issue);
        assert (!wb_pr && !redirect_pending && start_slot == in_slot);
        if (start_slot)
            assert ((write_op inside {BR, BTS, BFS}) && delay_branch_pc == pc &&
                    fetch_pc == delay_target && next_pc == pc + 32'd2);
    end
`endif

    // Scratch capture follows the local stage. The sequencer still decides
    // whether to issue or discard the operation. Decode and execute overwrite
    // these values before reuse, including after a fault or debug retry.
    always_ff @(posedge clk) begin
        if (operand_capture) begin
            // Only a system store in EXECUTE consumes this value.
            // Every decode has this capture edge, including a retry.
            system_store_value <= sys_value;
            b_is_direct <= dec_b_is_direct;
            direct_b <= dec_b;
            direct_offset <= decode_direct_offset;
            offset_upper_with_carry <= decode_direct_offset[31:20] + 12'd1;
            align_mask <= decode_align_mask;
            align_base <= decode_align_base;
            align_register <= !dec_pc_relative && !a_from_gbr;
            align_nonregister <= base_aligned(dec_ir[15:8], decode_pc[0], gbr[1:0]);
        end
        if (decode_edge) begin
            // Keep the register comparison out of the later MAC address
            // and base-write paths. MAC consumes it after this decode edge.
            mac_same_register <= dec_n == dec_m;
            // STS.L uses a store-only bus operand, never the ALU B input.
            system_store <= dec_system_store;
            base_update_delta <= dec_pre ? -decode_stride : decode_stride;
            size <= dec_size;
            pre <= dec_pre;
            post <= dec_post && (dec_sys_load || dec_control_transfer || dec_fp_mem || dec_n != dec_m);
            sys_load <= dec_sys_load;
            control_reg <= dec_control_reg;
            control_transfer <= dec_control_transfer;
            control_write <= dec_control_write;
            for (int c = 0; c < 7; c++)
                control_strobe[c] <= dec_control_write && dec_control_reg == c[2:0];
            control_from_register <= dec_ldc_register;
            pc_relative <= dec_pc_relative;
            // Decode physical write routes on the operand-read edge.
            // Neither bank nor instruction changes before this COMMIT.
            // Retirement still authorizes each writer and resolves overlap.
            // The opposite-bank cases are integer LDC/LDC.L, so a
            // floating-point format fault cannot qualify this selector.
            execute_dst <= gpr_index(dst_register, bank_one ^ dst_other_bank);
            execute_base <= gpr_index(dec_write_base_reg, bank_one);
            pc_plus_two <= decode_pc + 32'd2;
            pc_plus_four <= decode_pc + 32'd4;
            // PC+4 keeps the low two bits. Reuse the already aligned
            // decode value so transfer size cannot feed the carry chain.
            // Only aligned PC-relative memory operands and MOVA round
            // the PC down. Branch displacements keep the halfword lane.
            pc_relative_lane <= dec_pc_relative ? decode_pc_base[1:0] : decode_pc[1:0];
            arith_subtract <= alu_decode_dt || dec_subtract;
            arith_carry <= alu_decode_dt || (dec_subtract ^ (dec_with_carry && t));
        end
        if (in_stage(stage, EXECUTE)) begin
            gpr_dst_index <= execute_dst;
            gpr_base_index <= execute_base;
            write_op <= op;
            // Select the T source beside the operand comparisons. HS
            // and GE also select equality. Hold through memory stalls.
            use_carry <= op inside {ADDC, SUBC};
            use_equal <= op inside {EQ, HS, GE};
            use_greater <= op inside {HI, HS, GT, GE};
            use_zero <= op == TST;
`ifdef VERILATOR
            use_left <= op == SHLL;
            use_right <= op inside {SHLR, SHAR};
            wb_set_t <= op == SET_T && direct_b[0];
`endif
            use_integer <= op == INTEGER;
            use_byte <= op inside {TAS, MEMORY_BYTE};
            // Of the operations decoded by integer_extra, only DT selects
            // the main subtractor, with the direct second operand set to 1.
            wb_is_arith <= (op inside {ADD, SUB, ADDC, SUBC}) || (op == INTEGER && arith_subtract);
            wb_is_mova <= op == MOVA;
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

        // An operand always passes through translation or a separate
        // second-word/byte-modify stage before DATA_REQ. Register the
        // I-cache read select here, ahead of the snoop comparison. A
        // returning translation can still replace the page on this edge.
        ic_request_page <= ic_array;
        // Once the request stage is reached, keep the address stable through
        // stalls. Only translated ordinary operands replace the virtual
        // address. Cache-array and store-queue operations still consume it.
        if (in_stage(stage, EXECUTE)) begin
            // Only retirement consumes these candidates. A fault or UBC
            // trap stops retirement, and a retried execution captures again.
            next_pc <= in_slot ? delay_target : control && taken && !delayed ? pc_operand_address : pc_plus_two;
            start_slot <= control && delayed;
            if (control && delayed)
                delay_target <= slot_target;
            wb_pr <= write_pr;
            link_value <= pc_plus_four;

            {data_addr, data_addr_lane} <= effective_addr;
            data_region <= effective_region;
            p4_match <= p4_parts(p4_base, direct_offset);
            // Sample the array selects alongside the address. Ranges do
            // not wait on the wide data-address update and decode path.
            {ic_array, cache_array, cache_assoc_addr, mmu_array} <= effective_array;
            data_index <= effective_addr[13:2];
            data_va25 <= effective_addr[25];
        end else if (mac_addr_capture) begin
            {data_addr, data_addr_lane} <= mac_second_addr;
            p4_match <= {4'hf, classify_p4_page(mac_second_addr[31:6])};
            data_region <= classify_operand_region(mac_second_addr[31:26]);
            {ic_array, cache_array, cache_assoc_addr, mmu_array} <=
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
            p4_match <= {4'hf, classify_p4_page(translated_data_addr[31:6])};
            data_region <= classify_operand_region(translated_data_addr[31:26]);
            {ic_array, cache_array, cache_assoc_addr, mmu_array} <= translated_array;
            ic_request_page <= translated_array[3];
        end

        dc_index <= dc_lookup_index;
        if (in_stage(stage, EXECUTE)) begin
            // Only a direct P0/P1 request may consume these candidates.
            data_cacheable <= oc_enable;
            data_copyback <= effective_region.p1 ? p1_copyback : !direct_write_through;
        end else if (in_stage(stage, DATA_TRANSLATE)) begin
            data_cacheable <= oc_enable && op != TAS && !data_region.cache_bypass;
            data_copyback <= data_region.p1 ? p1_copyback : !direct_write_through;
        end else if (in_stage(stage, DATA_TLB_WAIT) && mmu_response) begin
            data_cacheable <= oc_enable && op != TAS && mmu_cacheable;
            data_copyback <= !mmu_write_through;
        end

        // A live request holds its address through DATA_WAIT. Capture its
        // reply source at the request edge instead of decoding it at reply.
        if (issuing_operand || in_stage(stage, UBC_REG)) begin
            data_wait_ic_array <= ic_array;
            data_wait_ubc <= ubc_selected;
            // Keep the address decode off the critical-word and issue
            // paths. Both array selection and RAM mode are fixed until
            // the accepted operand replies, including any wait states.
            data_wait_memory <= !ubc_selected && !ic_array && !cache_array && !operand_ram;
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
    // MOVA always rounds PC + 4 down to a longword and adds disp * 4.
    // Only the aligned address goes back to the GPRs or into the next adder.
`ifdef VERILATOR
    always @(posedge clk) if (!core_reset && in_stage(stage, EXECUTE) && op == MOVA)
        assert (pc_relative && effective_addr[1:0] == 0);
    always @(posedge clk) if (!core_reset && wb_is_mova && wb_gpr)
        assert (data_addr_lane == 0);
`endif
    assign wb_value = wb_is_arith ? wb_arith_value :
                      wb_is_mova ? {data_addr, 2'b00} : wb_common_value;
    // Qualify the integer and aligned load paths independently. The
    // DATA_WAIT value is still sampled even on a stalled reply. Only
    // retirement makes this candidate visible to the register file.
    wire wb_exec = in_stage(stage, EXECUTE) || in_stage(stage, INTEGER_RESULT);
    wire wb_mac = in_stage(stage, MAC_HIGH) && !mac_same_register;
    wire wb_local = in_stage(stage, DATA_TRANSLATE) && !direct_request && (qacr_register || ccn_access);
    wire wb_wait = in_stage(stage, DATA_WAIT);
    wire wb_load = (in_stage(stage, DATA_TRANSLATE) && direct_request) || in_stage(stage, DATA_REQ) ||
                   (wb_wait && !data_wait_ubc && !data_wait_ic_array);
    wire wb_ubc = wb_wait && data_wait_ubc;
    wire wb_array = wb_wait && !data_wait_ubc && data_wait_ic_array;
    wire wb_tlb = in_stage(stage, DATA_TLB_WAIT);
    wire [31:0] ubc_value = size == BYTE ? {{24{ubc_rdata[7]}}, ubc_rdata[7:0]} :
                           size == WORD ? {{16{ubc_rdata[15]}}, ubc_rdata[15:0]} : ubc_rdata;
    wire wb_capture = wb_exec || wb_mac || wb_local || wb_load || wb_ubc || wb_array || wb_tlb;
    wire [31:0] wb_candidate =
        ({32{wb_exec && select_integer}} & alu_result) |
        ({32{wb_exec && !select_integer && chain_load}} & prepared_word) |
        ({32{wb_exec && !select_integer && !chain_load}} & value) |
        ({32{wb_mac}} & mac_offset) | ({32{wb_local}} & local_read_value) |
        ({32{wb_load}} & load_value) | ({32{wb_ubc}} & ubc_value) |
        ({32{wb_array}} & ic_array_rdata) | ({32{wb_tlb}} & mmu_array_rdata);
    always_ff @(posedge clk) begin
        if (wb_capture)
            wb_common_value <= wb_candidate;
        if (in_stage(stage, EXECUTE)) begin
            wb_arith_value <= arithmetic[31:0];
            writeback_base <= a + {{27{base_update_delta[4]}}, base_update_delta};
        end else if (in_stage(stage, MAC_HIGH) && mac_same_register)
            writeback_base <= mac_offset;
    end
`ifdef VERILATOR
    always @(posedge clk) if (!core_reset) begin
        assert ($onehot0({wb_exec, wb_mac, wb_local, wb_load, wb_ubc, wb_array, wb_tlb}));
        if (wb_exec) assert (wb_candidate == execute_write_value);
    end
`endif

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
    // QACR is itself a longword-only register. For an ordinary store
    // the access cannot be a plain PREF. Check its local permission and
    // size in parallel with the other exceptions.
    wire qacr_write = in_stage(stage, DATA_TRANSLATE) && qacr_register && ordinary_store &&
                      !ubc_trap && !take_interrupt && !mmu_required_store && !direct_request &&
                      !translation_immediate && !cache_array && !ubc_selected &&
                      !bad_data_region && size == LONGWORD &&
                      !(sq_region && !mmu_enabled && !supervisor && sqmd);
`ifdef VERILATOR
    always @(posedge clk) if (!core_reset) begin
        assert (qacr_write == (in_stage(stage, DATA_TRANSLATE) && !ubc_trap &&
                !(!ubc_wait && (exception_present || take_interrupt)) &&
                !mmu_required_store && !direct_request && !translation_immediate &&
                !cache_array && !ubc_selected && qacr_register && ordinary_store));
    end
`endif
    assign data_pair_pending = fp_mem && fp_pair && !fp_second;
    assign byte_modify_pending = byte_access && data_wstrb == 0;

    // Combine the legal COMMIT predecessors in parallel. Each
    // predecessor retains its own exception/handshake authority
    // without gating a store-queue or ALU result by fetch faults.
    // Qualify the SQ grant separately so the system-clock reply
    // need not propagate through the other commit classes.
    wire sq_finish_allowed = !core_reset && !ubc_trap && in_stage(stage, SQ_SEND) && sq_last_grant;
    wire commit_without_sq = !core_reset && !ubc_trap &&
        ((in_stage(stage, EXECUTE) && !ubc_wait && !execute_fault && (!execute_memory || refill_chain) &&
            !(op inside {FLOAT_VECTOR, FLOAT_TRIG, FLOAT_ARITH, MULTIPLY}) && (op != INTEGER || alu_direct)) ||
         (in_stage(stage, FP_WAIT) && fp_direct_commit) ||
         (in_stage(stage, FP_RETIRE) && !fp_retire_trap) ||
         in_stage(stage, INTEGER_RESULT) ||
         (in_stage(stage, MUL_RESULT) && op != MAC) || in_stage(stage, MAC_HIGH) ||
         (in_stage(stage, DATA_TRANSLATE) && !translate_address_error && !ubc_finish_access && !mmu_required_store &&
            (translation_immediate || direct_sq_store || (!cache_array && !ubc_selected && (qacr_register || (ccn_access && op != MAC))))) ||
`ifdef FES_DC_NO_USER_BREAK
         (in_stage(stage, UBC_REG) && is_store) ||
`else
         (in_stage(stage, UBC_REG) && is_store) || in_stage(stage, UBC_FINISH) ||
`endif
         (in_stage(stage, DATA_TLB_WAIT) && mmu_response && !tlb_reply_fault &&
            (cache_assoc ? !mmu_fault_free : mmu_array || (!sq_region && plain_prefetch && (!mmu_fault_free || !mmu_cacheable)))) ||
         (in_stage(stage, SQ_ACCESS) && op != PREF && sq_bank_available && !data_pair_pending) ||
         ((early_load || early_store) && !data_pair_pending) ||
         prefetch_ftrv || (in_stage(stage, DATA_WAIT) && data_reply_valid &&
            (data_wait_ubc || (!data_pair_pending && op != MAC && !byte_modify_pending && !ubc_finish_access))) ||
         (in_stage(stage, BYTE_MODIFY) && !byte_writes));

`ifdef VERILATOR
    assign commit_next = commit_without_sq || (sq_finish_allowed && sq_word_accepted);
`endif

    assign issue_capture_next = core_reset || in_stage(stage, EXCEPTION) || (!ubc_trap &&
        ((in_stage(stage, ISSUE) && !fetch_consume && (ubc_wait || !(fetch_issue_fault || take_interrupt))) ||
         (in_stage(stage, COMMIT) && (op != SLEEP || ubc_commit_hit) && !fetch_consume)));

    // A prepared resident may veto a serial commit when its tag arrives.
    // Resolve every other reason to veto in parallel with that lookup.
    // commit_next already includes the reset and trap qualifications.
    (* keep *) wire pending_commit = commit_without_sq && !issue_other && !issue_scalar;
    (* keep *) wire sq_commit_allowed = sq_finish_allowed && !issue_other && !issue_scalar;
    wire serial_commit = (pending_commit || (sq_commit_allowed && sq_word_accepted)) && !issue_hit;
`ifdef VERILATOR
    always @(posedge clk) assert (serial_commit == (commit_next && !pipe_issue));
`endif

    // These are prospective write enables, not authority to write the
    // architectural state. A canceled operation cannot reach COMMIT and a
    // new EXECUTE overwrites both, without gating them on unrelated faults.
    always_ff @(posedge clk) begin
        unique case (1'b1)
            in_stage(stage, EXECUTE): if (!ubc_wait) begin
                wb_gpr <= (chain_load && !fp_mem) || write_gpr || (op == LDC && control_reg == CR_BANK) ||
                          (op == INTEGER && alu_write);
                wb_t <= write_t || (op == INTEGER && alu_flag_mask[0]);
            end
            in_stage(stage, INTEGER_RESULT): begin
                wb_gpr <= alu_write;
                wb_t <= alu_flag_mask[0];
            end
            in_stage(stage, MAC_HIGH): if (!mac_same_register)
                wb_gpr <= 1'b1;
            in_stage(stage, DATA_TRANSLATE):
                if (direct_request)
                    wb_gpr <= op == LOAD && load_gpr;
                else if (!translation_immediate && !cache_array && !ubc_selected && (qacr_register || ccn_access))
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

            if (qacr_write)
                qacr[data_addr[2]] <= data_wdata[4:2];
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

            // This writeback was authorized before the next operation
            // entered EXECUTE. Its PC and register results remain ordered
            // even if the successor faults or has to wait for memory.
            if (pipe_commit) begin
                if (pipe_compare)
                    sr[0] <= fp_result[0];
                else if (wb_t)
                    sr[0] <= wb_t_value;
                slot_wrote_pr <= 1'b0;
                pc <= next_pc;
                retired <= 1'b1;
                retired_pc <= pc;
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
                unique case (1'b1)
                    control_strobe[CR_SR]: begin
                        // The bank selector changes on the same edge as SR.
                        sr <= control_write_value & SR_MASK;
                        bank_one <= &control_write_value[30:29];
                    end
                    control_strobe[CR_GBR]: gbr <= control_write_value;
                    control_strobe[CR_VBR]: begin
                        vbr <= control_write_value;
                        vbr_carry_prefix <= control_from_register ? vector_prefix(a[24:11]) :
                                                                  vector_prefix(wb_common_value[24:11]);
                    end
                    control_strobe[CR_SSR]: ssr <= control_write_value & SR_MASK;
                    control_strobe[CR_SPC]: spc <= control_write_value;
                    control_strobe[CR_DBR]: dbr <= control_write_value;
                    default: ;
                endcase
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
                // Pipelined issue overrides the stage below. Keep its
                // late hit decision off the serial successor selection.
                stage <= op == SLEEP && !ubc_commit_hit ? stage_code(ASLEEP) :
                         !serial_consume ? stage_code(ISSUE) :
                         overlap ? stage_code(EXECUTE) : stage_code(DECODE);
            end else if (in_stage(stage, EXCEPTION)) begin
                // Acceptance stopped retirement. The faulting context is
                // still live, with the entry type and vector now registered.
                ssr <= sr;
                // TRAPA was decoded at the current PC and cannot
                // retire another decode before this exception edge.
                spc <= exception_from_trap ? pc_plus_two :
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
                        fault_pc <= pipe_commit ? next_pc : pc;
                    end else begin
                        restart_pending <= 1'b1;
                    end
                    stage <= stage_code(STOP);
                end
            end else unique case (1'b1)
                in_stage(stage, ISSUE): if (serial_consume)
                    stage <= !ubc_enabled && !dec_system_store ? stage_code(EXECUTE) : stage_code(DECODE);
                in_stage(stage, DECODE): stage <= stage_code(EXECUTE);
                in_stage(stage, EXECUTE): if (!ubc_wait) begin
                    wb_base <= (op == STORE && pre) || (op == LOAD && post) || op == MAC;
                    mac_second <= 1'b0;
                    fp_second <= 1'b0;
                    if (execute_memory) begin
                        area7_access <= 0;
                        stage <= (chain_load || chain_store) ? stage_code(COMMIT) : stage_code(DATA_TRANSLATE);
                    end else if (op == FLOAT_VECTOR) begin
                        stage <= stage_code(FP_START);
                    end else if (op == FLOAT_TRIG || op == FLOAT_ARITH) begin
                        stage <= stage_code(FP_WAIT);
                    end else if (op == INTEGER) begin
                        stage <= alu_direct ? stage_code(COMMIT) : stage_code(INTEGER_RESULT);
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
                                 stage_code(FP_WAIT) : !fp_matrix_op && fp_vector_lane[0] ?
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
                    if (direct_request) begin
                        // Only the destination depends on the late hit.
                        // A stalled cache cannot accept an early transfer.
                        if (data_ready)
                            stage <= (early_load || early_store) ?
                                     (data_pair_pending ? stage_code(FP_SECOND) : stage_code(COMMIT)) :
                                     stage_code(DATA_WAIT);
                    end else if (translation_immediate)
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
                        stage <= access_commit_stage;
                    end else if (ccn_access) begin
                        mac_addr_capture <= op == MAC && !mac_second;
                        stage <= op == MAC ? stage_code(MAC_READ) : access_commit_stage;
                    end else if (data_mapped || mmu_array) begin
                        if (mmu_ready)
                            stage <= stage_code(DATA_TLB_WAIT);
                    end else if (direct_sq_store) begin
                        sq_words[data_addr[5:2]] <= data_wdata;
                        stage <= stage_code(COMMIT);
                    end else if (direct_pref) begin
                        sq_select <= data_addr[5];
                        sq_word_index <= 3'b0;
                        stage <= stage_code(SQ_SEND);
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
                    end else if (sq_bank_available) begin
                        sq_words[data_addr[5:2]] <= data_wdata;
                        stage <= data_pair_pending ? stage_code(FP_SECOND) : stage_code(COMMIT);
                    end
                end
                in_stage(stage, SQ_WORD): begin
                    stage <= stage_code(SQ_SEND);
                end
                in_stage(stage, SQ_SEND): begin
                    if (sq_collect || sq_word_accepted)
                        sq_word_index <= sq_word_index + 3'd1;
                    // The independent SQ_SEND and COMMIT bits below own
                    // the response. Every other phase stays clear even
                    // when the write waits for a grant.
                    if (ONE_HOT_STAGE)
                        stage <= stage_code(SQ_SEND);
                    else if (!sq_collect && sq_word_accepted)
                        stage <= sq_last_grant ? stage_code(COMMIT) : stage_code(SQ_SEND);
                end
                in_stage(stage, DATA_REQ): if (data_request_accepted)
                    stage <= (early_load || early_store) ?
                             (data_pair_pending ? stage_code(FP_SECOND) : stage_code(COMMIT)) :
                             stage_code(DATA_WAIT);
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

        if (pipe_issue) begin
            stage <= stage_code(EXECUTE);
            in_slot <= pipe_branch;
        end
        if (issuing_branch)
            delay_branch_pc <= pipe_commit ? next_pc : pc;

        // DATA_WAIT only receives normal cache/UBC requests or holds for
        // their reply. No synchronous exception or interrupt is accepted
        // in those three stages. Keep the one-hot selector local while
        // retaining the reset and UBC trap priority.
        if (ONE_HOT_STAGE) begin
            stage[STAGE_DATA_WAIT_BIT] <= !core_reset && !ubc_trap &&
                ((issuing_operand && data_request_accepted && !early_load && !early_store) ||
                 (in_stage(stage, UBC_REG) && !is_store) ||
                 (in_stage(stage, DATA_WAIT) && !data_reply_valid && !prefetch_ftrv));

            // The queue word/send loop cannot be gated by a fetch or
            // translation fault from an unrelated stage.
            stage[STAGE_SQ_WORD_BIT] <= !core_reset && !ubc_trap &&
                in_stage(stage, SQ_ACCESS) && op == PREF;
            stage[STAGE_SQ_SEND_BIT] <= !core_reset && !ubc_trap &&
                (in_stage(stage, SQ_WORD) || direct_pref ||
                 (in_stage(stage, SQ_SEND) && !(sq_word_accepted && sq_last_grant)));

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
            stage[STAGE_COMMIT_BIT] <= serial_commit;
            stage[STAGE_CAPTURE_BIT] <= serial_commit || issue_capture_next;
        end
    end
`ifdef FES_DC_LEAN_TELEMETRY
    assign mvc_pc = pc;
`ifdef FES_DC_PLAYABLE
    // Private measurement only. Retired and retired_pc qualify the same edge.
    // The result is meaningful on a GPR destination write. The bus lanes
    // describe the operand registers, not another request at the bus port.
    logic sample_dst;
    logic [31:0] sample_result;
    logic [3:0] sample_strobes;
    logic [1:0] sample_offset;
    logic [15:0] sample_store;
    always_ff @(posedge clk) begin
        sample_dst <= gpr_write_dst;
        sample_result <= wb_value;
        sample_strobes <= data_wstrb;
        sample_offset <= data_addr[3:2];
        sample_store <= data_wdata[15:0];
    end
    assign retire_sample = {sample_dst, |sample_result[31:9], sample_result[8],
                            |sample_result[7:2], sample_result[1:0], sample_strobes,
                            |sample_store[15:2], sample_store[1:0], sample_offset};
`endif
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
    logic marvel_read;
    always_ff @(posedge clk)
        marvel_read <= ir == 16'h6232;
    always_ff @(posedge clk)
        if (reset) mvc_gate <= 0;
        else if (gpr_write_dst && pc == 32'h8c1931e6 && (pipe_commit ? marvel_read : ir == 16'h6232))
            mvc_gate <= {~mvc_gate[1], |wb_value};
`endif
endmodule

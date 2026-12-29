// Pure scalar instruction shape shared by execution and the fetch packet's
// operand selectors. No architectural state other than PE and CS.D is read.
package pcp5_scalar_decode;
    typedef struct packed {
        logic lock_prefix, has_seg, prefix, address_prefix, rep_prefix, post_seg, post_size, post_address,
            scas, cmps, stos, string_io, string_transfer, far_mem, near_branch, ext_seg_stack,
            seg_stack, xchg_acc, xchg, group_push, group_pop, register_stack, stack_frame, alu_binary,
            alu_group, group_incdec, divide, imm_test, unary_group, binary_test, cpuid, memory_bit,
            bit_imm, bit_register, bit_scan, memory_alu, double_shift, memory_double, descriptor_probe, arpl, table_selector, invlpg, late_modrm, imul_two, setcc, ext_ptr, ext_move, xadd, cmpxchg, cmpxchg8b, bound, hint,
            multiply_one, multiply_imm, multiply, machine_status, table_memory, store_selector,
            load_selector_mem, selector_memory, mov_imm, mov_moffs, checked_mov, staged_mov;
        logic [2:0] seg_id, prefix_count, rm, field, addr_rm;
        logic [127:0] bytes;
        logic [7:0] op, mr, after_mr, string_op, post_segment, addr_mr;
        logic [1:0] post_count;
        logic [2:0] read_a, read_b;
    } header_t;

    // The leading prefixes, which the packet decodes as it is captured.
    typedef struct packed {
        logic lock_prefix, has_seg, prefix, address_prefix;
        logic [2:0] seg_id, prefix_count;
    } prefix_t;

    typedef struct packed {
        logic machine_status, staged_mov, direct16, sib32;
        logic [7:0] modrm;
        logic [2:0] disp16_len, extra32;
    } addr_shape_t;

    function automatic logic seg_prefix(input logic [7:0] b);
        return b==8'h26 || b==8'h2e || b==8'h36 || b==8'h3e || b==8'h64 || b==8'h65;
    endfunction
    function automatic logic scalar_prefix(input logic [7:0] b);
        return seg_prefix(b) || b==8'h66 || b==8'h67;
    endfunction
    function automatic logic leading_prefix(input logic [7:0] b);
        return scalar_prefix(b) || b==8'hf0;
    endfunction

    function automatic prefix_t decode_prefix(input logic [31:0] window_bytes);
        prefix_t r;
        logic [7:0] first, second, third, fourth, segment_prefix;
        logic p0, p1, p2, lock_before_fourth, p3;
        // Preserve the extender prefix ordering, including a fourth prefix with LOCK.
        first = window_bytes[7:0];
        second = window_bytes[15:8];
        third = window_bytes[23:16];
        fourth = window_bytes[31:24];
        p0 = leading_prefix(first);
        p1 = p0 && leading_prefix(second);
        p2 = p1 && leading_prefix(third);
        lock_before_fourth = first==8'hf0 || (p1 && second==8'hf0) || (p2 && third==8'hf0);
        p3 = p2 && (fourth==8'hf0 || (lock_before_fourth && scalar_prefix(fourth)));
        r.lock_prefix = lock_before_fourth || (p3 && fourth==8'hf0);
        r.has_seg = (p0 && seg_prefix(first)) || (p1 && seg_prefix(second)) ||
                 (p2 && seg_prefix(third)) || (p3 && seg_prefix(fourth));
        segment_prefix = p3 && seg_prefix(fourth) ? fourth : p2 && seg_prefix(third) ? third :
                              p1 && seg_prefix(second) ? second : first;
        r.seg_id = segment_prefix[6] ? {2'b10,segment_prefix[0]} : {1'b0,segment_prefix[4:3]};
        r.prefix = first==8'h66 || (p1 && second==8'h66) || (p2 && third==8'h66) || (p3 && fourth==8'h66);
        r.address_prefix = first==8'h67 || (p1 && second==8'h67) || (p2 && third==8'h67) || (p3 && fourth==8'h67);
        r.prefix_count = p3 ? 4 : p2 ? 3 : p1 ? 2 : {2'b0,p0};
        return r;
    endfunction

    // The whole shape of the instruction at the window's start.
    function automatic header_t decode_run(input logic [127:0] window_bytes,
                                           input logic pe, code32);
        header_t h;
        prefix_t leading;
        logic q0, q1, q2, group3;
        logic [2:0] ea_reg;

        leading = decode_prefix(window_bytes[31:0]);

        h.lock_prefix = leading.lock_prefix;
        h.has_seg = leading.has_seg;
        h.seg_id = leading.seg_id;
        h.prefix = leading.prefix;
        h.address_prefix = leading.address_prefix;
        h.prefix_count = leading.prefix_count;
        case (leading.prefix_count)
            3'd0: h.bytes = {88'd0, window_bytes[39:0]};
            3'd1: h.bytes = {88'd0, window_bytes[47:8]};
            3'd2: h.bytes = {88'd0, window_bytes[55:16]};
            3'd3: h.bytes = {88'd0, window_bytes[63:24]};
            default: h.bytes = {88'd0, window_bytes[71:32]};
        endcase
        h.op = h.bytes[7:0];
        h.mr = h.bytes[15:8];
        // Size and segment overrides can appear on either side of REP.
        h.rep_prefix = h.op==8'hf2 || h.op==8'hf3;
        h.after_mr = h.bytes[23:16];
        q0 = h.rep_prefix && scalar_prefix(h.mr);
        q1 = q0 && scalar_prefix(h.after_mr);
        q2 = q1 && scalar_prefix(h.bytes[31:24]);
        h.post_seg = (q0 && seg_prefix(h.mr)) || (q1 && seg_prefix(h.after_mr)) || (q2 && seg_prefix(h.bytes[31:24]));
        h.post_size = (q0 && h.mr==8'h66) || (q1 && h.after_mr==8'h66) || (q2 && h.bytes[31:24]==8'h66);
        h.post_address = (q0 && h.mr==8'h67) || (q1 && h.after_mr==8'h67) || (q2 && h.bytes[31:24]==8'h67);
        h.post_count = q2 ? 3 : q1 ? 2 : {1'b0,q0};
        h.string_op = !h.rep_prefix ? h.op : q2 ? h.bytes[39:32] : q1 ? h.bytes[31:24] : q0 ? h.after_mr : h.mr;
        h.scas = h.string_op[7:1]==7'h57;
        h.cmps = h.string_op[7:1]==7'h53;
        h.stos = h.string_op[7:1]==7'h55;
        h.string_io = h.string_op[7:2]==6'h1b;
        h.string_transfer = (h.string_op[7:1]==7'h52 || h.scas || h.cmps || h.stos || h.string_io ||
                             (h.rep_prefix && h.string_op[7:1]==7'h56)) &&
                         !(h.rep_prefix && ((h.has_seg && h.post_seg) || (h.prefix && h.post_size) || (h.address_prefix && h.post_address)));
        h.post_segment = q2 && seg_prefix(h.bytes[31:24]) ? h.bytes[31:24] : q1 && seg_prefix(h.after_mr) ? h.after_mr : h.mr;
        h.rm = h.mr[2:0];
        h.field = h.mr[5:3];
        h.far_mem = h.op==8'hff && (h.field==3 || h.field==5) && h.mr[7:6]!=3;
        h.near_branch = h.op==8'hff && (h.field==2 || h.field==4);
        h.ext_seg_stack = h.op==8'h0f && (h.mr & 8'hf6)==8'ha0;
        h.seg_stack = h.ext_seg_stack || (h.op[7:5]==0 && h.op[2:1]==3 && h.op!=8'h0f);
        h.xchg_acc = h.op[7:3]==5'b10010;
        h.xchg = h.xchg_acc || h.op==8'h86 || h.op==8'h87;
        h.group_push = h.op==8'hff && h.field==6;
        h.group_pop = h.op==8'h8f && h.field==0;
        h.register_stack = h.op[7:4]==4'h5 || ((h.group_push || h.group_pop) && h.mr[7:6]==3);
        h.stack_frame = h.op==8'hc8 || h.op==8'hc9;
        // 00..3D encode the operation, direction and width in the opcode.
        h.alu_binary = h.op[7:6]==0 && !h.op[2];
        h.alu_group = h.op[7:2]==6'h20;   // 82 is 80
        h.group_incdec = h.op[7:1]==7'h7f && h.field[2:1]==0;
        group3 = h.op==8'hf6 || h.op==8'hf7;
        h.divide = group3 && h.field[2:1]==2'b11;
        h.imm_test = group3 && h.field[2:1]==0;
        h.unary_group = group3 && (h.field==2 || h.field==3);
        h.binary_test = h.op==8'h84 || h.op==8'h85;
        h.cpuid = h.op==8'h0f && h.mr==8'ha2;
        h.bit_imm = h.mr==8'hba;
        h.memory_bit = h.op==8'h0f && h.after_mr[7:6]!=3 &&
                       ((h.mr & 8'he7)==8'ha3 || (h.bit_imm && h.after_mr[5]));
        h.bit_register = h.op==8'h0f && h.after_mr[7:6]==3 &&
                      ((h.mr & 8'he7)==8'ha3 || (h.bit_imm && h.after_mr[5]));
        h.bit_scan = h.op==8'h0f && h.mr[7:1]==7'h5e;
        h.memory_alu = h.mr[7:6]!=3 && (h.group_incdec || h.alu_binary || h.alu_group || h.imm_test || h.binary_test || h.unary_group);
        h.double_shift = h.op==8'h0f && (h.mr & 8'hf6)==8'ha4 && h.bytes[23:22]==3;
        // SHLD and SHRD into memory.
        h.memory_double = h.op==8'h0f && (h.mr & 8'hf6)==8'ha4 && h.bytes[23:22]!=3;
        h.imul_two = h.op==8'h0f && h.mr==8'haf;
        // LAR and LSL. Real and virtual 8086 mode do not recognize them.
        // VERR and VERW are 0F 00 /4 and /5.
        h.descriptor_probe = pe && h.op==8'h0f && (h.mr==8'h02 || h.mr==8'h03 || (h.mr==8'h00 && h.after_mr[5:4]==2'b10));
        // ARPL, which those modes do not recognize either.
        h.arpl = pe && h.op==8'h63;
        h.setcc = h.op==8'h0f && h.mr[7:4]==9;
        h.ext_ptr = h.op==8'h0f && (h.mr==8'hb2 || h.mr==8'hb4 || h.mr==8'hb5);
        h.ext_move = h.op==8'h0f && (h.mr & 8'hf6)==8'hb6;
        h.xadd = h.op==8'h0f && h.mr[7:1]==7'h60;
        h.cmpxchg = h.op==8'h0f && h.mr[7:1]==7'h58;
        h.cmpxchg8b = h.op==8'h0f && h.mr==8'hc7;
        h.bound = h.op==8'h62;
        // 0F 0D names an operand and does nothing with it, as on the reference.
        h.hint = h.op==8'h0f && h.mr==8'h0d;
        h.multiply_one = (h.op==8'hf6 || h.op==8'hf7) && (h.field==4 || h.field==5);
        h.multiply_imm = h.op==8'h69 || h.op==8'h6b;
        h.multiply = h.multiply_one || h.multiply_imm || h.imul_two;
        // SMSW and LMSW.
        h.machine_status = h.op==8'h0f && h.mr==8'h01 && (h.bytes[21:19]==4 || h.bytes[21:19]==6);
        h.table_memory = h.op==8'h0f && h.mr==8'h01 && h.after_mr[7:6]!=3 && h.after_mr[5]==0;
        // SLDT, STR, LLDT and LTR with a memory operand.
        h.table_selector = pe && h.op==8'h0f && h.mr==8'h00 && h.after_mr[7:6]!=3 && !h.after_mr[5];
        h.invlpg = h.op==8'h0f && h.mr==8'h01 && h.after_mr[7:6]!=3 && h.after_mr[5:3]==7;
        // Two-byte opcodes move ModR/M by a byte.
        h.late_modrm = h.memory_bit || h.memory_double || h.descriptor_probe || h.imul_two || h.ext_move || h.bit_scan ||
                       h.ext_ptr || h.setcc || h.machine_status || h.table_memory || h.table_selector || h.invlpg || h.xadd || h.cmpxchg || h.cmpxchg8b || h.hint;
        h.addr_mr = h.late_modrm ? h.bytes[23:16] : h.mr;
        h.addr_rm = h.addr_mr[2:0];
        h.store_selector = (h.op==8'h8c && h.mr[7:6]!=3) || (h.table_selector && !h.after_mr[4]);
        h.load_selector_mem = (h.op==8'h8e && h.mr[7:6]!=3 && (!code32 || pe)) || (h.table_selector && h.after_mr[4]);
        h.selector_memory = h.store_selector || h.load_selector_mem;
        h.mov_imm = h.op==8'hc6 || h.op==8'hc7;
        h.mov_moffs = h.op[7:2]==6'b101000;
        // A real-mode address-size override uses the same checked EA path.
        h.checked_mov = (pe || h.address_prefix) && (h.mov_moffs ||
                         (h.mr[7:6]!=3 && (h.op[7:2]==6'b100010 || h.mov_imm || h.selector_memory)));
        // Real-mode moves to and from memory use the registered EA.
        h.staged_mov = h.checked_mov || (!code32 && !pe && (h.selector_memory || h.mov_moffs ||
                    ((h.op[7:2]==6'b100010 || h.mov_imm) && h.mr[7:6]!=3)));
        ea_reg = (h.addr_rm==4) ? 6 : (h.addr_rm==5) ? 7 : (h.addr_rm==6) ? 5 : 3;

        h.read_a = 0; h.read_b = 0;
        if (h.cpuid) h.read_a=0;
        else if (h.memory_bit || h.memory_double) h.read_b=h.after_mr[5:3];
        else if (h.arpl) begin h.read_a=h.rm; h.read_b=h.field; end
        else if (h.bit_register) begin h.read_a=h.after_mr[2:0]; h.read_b=h.after_mr[5:3]; end
        else if (h.machine_status) h.read_a=h.addr_rm;
        else if (h.setcc) h.read_a={1'b0,h.addr_rm[1:0]};
        else if (h.register_stack) begin h.read_a=h.op[7:4]==4'h5 ? h.op[2:0] : h.rm; h.read_b=4; end
        else if (h.xchg) begin
            h.read_a=h.xchg_acc ? 0 : h.op[0] ? h.rm : {1'b0,h.rm[1:0]};
            h.read_b=h.xchg_acc ? h.op[2:0] : h.op[0] ? h.field : {1'b0,h.field[1:0]};
        end else if (h.stack_frame) begin h.read_a=5; h.read_b=4; end
        else if (h.bit_scan) h.read_b=h.addr_rm;
        else if (h.ext_move) begin
            h.read_a=h.addr_mr[5:3]; h.read_b=h.mr[0] ? h.addr_rm : {1'b0,h.addr_rm[1:0]};
        end else if (h.seg_stack) h.read_a=4;
        else if (h.string_transfer) h.read_a=1;
        else if (h.far_mem) h.read_a=4;
        else if (h.near_branch) h.read_a=h.rm;
        else if (h.staged_mov && h.mov_moffs) h.read_a=0;
        else if (h.memory_alu || h.staged_mov) h.read_a=h.op[0] ? h.field : {1'b0,h.field[1:0]};
        else if (h.imm_test || h.unary_group || h.divide || h.group_incdec) h.read_a=h.op[0] ? h.rm : {1'b0,h.rm[1:0]};
        else if (h.multiply) begin
            h.read_a=h.multiply_one ? 3'd0 : h.addr_mr[5:3];
            h.read_b=h.addr_mr[7:6]!=3 ? ea_reg : h.op==8'hf6 ? {1'b0,h.addr_rm[1:0]} : h.addr_rm;
        end else if (h.alu_binary) begin
            h.read_a=h.op[1] ? h.field : h.rm;
            h.read_b=h.op[1] ? h.rm : h.field;
            if (!h.op[0]) begin h.read_a[2]=0; h.read_b[2]=0; end
        end else if (h.alu_group) h.read_a=h.op[0] ? h.rm : {1'b0,h.rm[1:0]};
        else if (h.op>=8'hb0 && h.op<=8'hbf) h.read_a=h.op[3] ? h.op[2:0] : {1'b0,h.op[1:0]};
        else if (h.op>=8'h40 && h.op<=8'h4f) h.read_a=h.op[2:0];
        else case (h.op)
            8'h84,8'h85,8'h8d,8'h88,8'h89,8'h8a,8'h8b: begin
                h.read_a=h.mr[7:6]!=3 || h.op[1] ? h.field : h.rm;
                h.read_b=h.op[1] ? h.rm : h.field;
                if (!h.op[0]) begin h.read_a[2]=0; h.read_b[2]=0; end
                if (h.mr[7:6]!=3) h.read_b=ea_reg;
            end
            8'h8c,8'hc1,8'hd1: h.read_a=h.rm;
            8'h62: h.read_a=h.field; // BOUND's index
            8'hc0,8'hd0: h.read_a={1'b0,h.rm[1:0]};
            8'hd2,8'hd3: begin h.read_a=h.op[0] ? h.rm : {1'b0,h.rm[1:0]}; h.read_b=3'd1; end
            8'hd7: h.read_b=3; // XLAT uses AL and (E)BX.
            8'hc6,8'hc7: begin h.read_a=h.op[0] ? h.rm : {1'b0,h.rm[1:0]}; h.read_b=ea_reg; end
            8'he0,8'he1,8'he2,8'he3: h.read_a=1;
            8'h99: h.read_b=2;
            8'h8e: begin h.read_a=h.rm; h.read_b=ea_reg; end
            8'hff: h.read_b=ea_reg;
            8'hec,8'hed,8'hee,8'hef: h.read_b=2;
            8'h0f: begin
                // BSWAP names its register in the opcode.
                h.read_a=h.mr[7:3]==5'b11001 ? h.mr[2:0] : h.bytes[18:16];
                if (h.double_shift) h.read_b=h.bytes[21:19];
                // XADD and CMPXCHG read their destination and their source register.
                if (h.xadd || h.cmpxchg) begin
                    h.read_b=h.bytes[21:19];
                    if (!h.mr[0]) begin h.read_a[2]=0; h.read_b[2]=0; end
                end
            end
            8'hf3: begin h.read_a=1; h.read_b=7; end
            8'h9c,8'h9d,8'he8,8'hc2,8'hc3,8'hcc,8'hcd,8'hce,8'hcf,8'h60,8'h61,8'h9a,8'hca,8'hcb: h.read_a=4;
            default: ;
        endcase

        return h;
    endfunction

    function automatic addr_shape_t decode_addr_shape(input header_t h);
        addr_shape_t shape;
        logic [1:0] mod_bits;
        logic [2:0] base32, disp32_len;
        logic no_base32;
        shape.machine_status = h.machine_status;
        shape.staged_mov = h.staged_mov;
        shape.modrm = h.addr_mr;
        mod_bits = h.addr_mr[7:6];
        shape.direct16 = mod_bits==0 && h.addr_rm==6;
        shape.disp16_len = shape.direct16 || mod_bits==2 ? 3'd2 : mod_bits==1 ? 3'd1 : 3'd0;
        // Compute both encodings before execution selects the legal address size.
        shape.sib32 = !h.mov_moffs && h.addr_rm==4 && mod_bits!=3;
        base32 = !shape.sib32 ? h.addr_rm :
                 h.late_modrm ? h.bytes[26:24] : h.bytes[18:16];
        no_base32 = h.mov_moffs || (mod_bits==0 && base32==5);
        disp32_len = no_base32 || mod_bits==2 ? 3'd4 : mod_bits==1 ? 3'd1 : 3'd0;
        shape.extra32 = disp32_len + 3'(shape.sib32);
        return shape;
    endfunction
endpackage

// Scalar reset and mode-entry sequencer. The integer state ports access the
// U/V core's architectural GPRs/EFLAGS. Unimplemented forms remain at their
// instruction boundary with stopped asserted. The fast engine may take over
// when CS, DS and SS share a base and the data and stack segments cover the
// full address range. The scalar path retains the protected-mode caches.
module pcp5_boot16 (
    input wire clk, reset, irq_enter, scalar_owner,
    input wire [7:0] irq_vector,
    input wire reclaim, reclaim_shadow, reclaim_exception, reclaim_fp_unavailable, reclaim_fp_error, fetch_exception,
    // The reclaimed instruction is a repeated string that has moved elements.
    input wire reclaim_during_rep,
    input wire [7:0] reclaim_vector,
    input wire [31:0] fault_linear,
    input wire [3:0] fault_code,
    input wire [31:0] reclaim_ip,
    output wire irq_shadow, protected_irq_enable,
    output logic [7:0] last_vector,
    output wire [31:0] fetch_addr,
    input wire [127:0] insn_bytes,
    input wire [4:0] insn_count,
    output wire [4:0] fetch_required,
    output logic [2:0] reg_a, reg_b,
    // The shape of insn_bytes, decoded as the packet was captured. Its
    // bytes field is empty: the sequencer aligns insn_bytes itself.
    input wire pcp5_scalar_decode::header_t packet_header,
`ifdef PCP5_HIGH_CLOCK
    input wire insn_admitted,
    input wire pcp5_scalar_decode::addr_shape_t packet_addr_shape,
`endif
    output logic code32,
    input wire [31:0] raw_data_a, raw_data_b, eflags,
    output logic scalar_gpr_we, scalar_flags_we,
    output logic [2:0] scalar_gpr_addr,
    output logic [31:0] scalar_gpr_data, scalar_flags_data,
    output wire scalar_x87_active,
    output pcp5_fp_format_pkg::scalar_x87_t scalar_x87,
    output wire [31:0] scalar_x87_base,
    input wire scalar_x87_done, scalar_x87_stopped, scalar_x87_unavailable, scalar_x87_error,
    input wire scalar_x87_memory,
    input wire [6:0] scalar_x87_span,
    input wire scalar_x87_tword,
    output wire scalar_x87_limit_fault,
    output logic mem_valid, mem_write, mem_write_intent, mem_lock,
    output wire mem_probe,
    output logic [31:0] mem_addr, mem_wdata,
    output logic [3:0] mem_be,
    output wire [6:0] mem_span,
    input wire mem_ready, mem_fault,
    input wire [31:0] mem_rdata,
    output logic io_valid, io_write,
    output logic [15:0] io_port,
    output logic [1:0] io_size,
    output logic [31:0] io_wdata,
    input wire io_ready,
    input wire [31:0] io_rdata,
    output logic stopped, handoff, retired,
    output wire handoff_next,              // handoff rises on the next clock
    output wire boundary,
    output logic [1:0] stop_reason,
    output wire [31:0] flat_pc,
    output logic [15:0] cs, ds_sel, ss_sel,
    output logic [31:0] ip, cr0, cr2, cr3, cr4,
    output logic tlb_flush,
    output wire mem_user,
    output logic [31:0] cs_base, cs_limit, ds_base, ss_base,
    output logic [31:0] ds_limit,
    output wire bounded_x87,
    // DS and ES are the same full flat writable segment, so the fast
    // engine's data port addresses a string source and destination alike.
    output wire string_plain,
    output wire ds_full, ss_full
);
    typedef enum logic [5:0] {RUN, RESET_DX,
                              DESCRIPTOR_LOAD, DESC_PROBE, DOUBLE_COUNT, DOUBLE_SHIFT, FAR_TARGET, TASK_IMAGE, TASK_SEGMENT, PUSH_STACK,
                              MUL_PREP, MUL_STEP, MUL_WRITE_LOW, MUL_WRITE_HIGH,
                              EA_CALC, MEM_READ, MEM_PAIR, ALU_EXEC, PUSH_FRAME, POP_FRAME, INT_VECTOR,
                              PUSH_ALL, POP_ALL_READ, POP_ALL_WRITE,
                              IRQ_STACK, MOV_MEM, NEAR_TRANSFER,
                              MOVS_READ, MOVS_WRITE, MOVS_INDEX, STRING_COUNT, STRING_BOUNDARY, STRING_READ_DST, STRING_COMPARE, INS_PORT, OUTS_PORT,
                              DIV_START, DIV_WAIT, FRAME_SP, XCHG_WRITE, POP_MEM_READ, PM_EVENT, CPUID_WRITE, BIT_DISPLACEMENT,
                              ROTATE_STEP, X87_EXEC, LODS_LOAD, WRITE_GPR,
                              TABLE_PROBE, V86_SEGMENTS, IO_MAP_PORT, IO_MAP_BASE, IO_MAP_BITS} phase_t;
    typedef enum logic [3:0] {WB_LEA, WB_POP, WB_EXT, WB_DIV_REM, WB_AAD, WB_FRAME_BP,
                              WB_PUSH_ALL_SP, WB_RET_NEAR, WB_ROTATE, WB_ARPL, WB_DR} wb_kind_t;
    typedef enum logic [1:0] {FM_INT, FM_CALL, FM_PM_CALL} push_frame_mode_t;
    typedef enum logic [1:0] {PM_FAR, PM_PTR, PM_TABLE} pair_mode_t;
    typedef enum logic [2:0] {RK_ALU, RK_DIV, RK_EXT, RK_PUSH, RK_NEAR, RK_XLAT} read_kind_t;
    typedef enum logic [2:0] {EK_ALU, EK_DIV, EK_PTR, EK_X87, EK_XLAT} ea_kind_t;
    wb_kind_t wb_kind;
    logic [1:0] frame_mode, frame_step;
    pair_mode_t pair_mode;
    logic pair_beat;
    read_kind_t read_kind;
    ea_kind_t ea_kind;
    logic all_is_task;
    logic [3:0] dr_written;
    phase_t phase;
    // phase == X87_EXEC, from a register of its own: it selects the x87
    // unit's operand address, the longest path in the core.
    logic x87_exec;
    task automatic go(input phase_t next);
        phase<=next;
        x87_exec<=next==X87_EXEC;
    endtask
    logic needs_gpr;
    logic [31:0] data_a, data_b;
`ifdef PCP5_HIGH_CLOCK
    wire insn_nonempty = insn_admitted && insn_count!=0;
    logic operands_valid;
    logic [2:0] operand_tag_a, operand_tag_b;
    wire operands_ready = !needs_gpr || (operands_valid && operand_tag_a==reg_a && operand_tag_b==reg_b);
    wire writes_source = scalar_gpr_we && (scalar_gpr_addr==operand_tag_a || scalar_gpr_addr==operand_tag_b);
    always_ff @(posedge clk) begin
        // The snapshot is a read, not a bus claim or an instruction boundary.
        // Invalidate instead of forwarding an unretired GPR write to it.
        if (reset || !scalar_owner || reclaim || handoff || ((irq_enter || fetch_exception) && boundary) ||
            (operands_valid && writes_source)) begin
            operands_valid <= 0;
        end else if (!operands_ready && !stopped && (phase!=RUN || insn_nonempty)) begin
            data_a <= raw_data_a;
            data_b <= raw_data_b;
            operand_tag_a <= reg_a;
            operand_tag_b <= reg_b;
            operands_valid <= 1;
        end
    end
`else
    wire operands_ready = 1'b1;
    assign data_a = raw_data_a;
    assign data_b = raw_data_b;
`endif
    localparam logic [31:0] P5_SIGNATURE=32'h00000543;
    logic cpuid_signature;
    logic [1:0] cpuid_register;
    logic x87_waiting_irq;
    always_ff @(posedge clk)
        x87_waiting_irq<=!reset && scalar_x87_active && scalar_x87_error && !cr0[5];
    assign boundary=(phase==RUN || phase==STRING_BOUNDARY || (scalar_x87_active && x87_waiting_irq)) &&
                    !stopped && !handoff;
    logic [31:0] gdt_base;
    logic [31:0] ss_limit, ldt_base, ldt_limit, tr_base, tr_limit;
    logic [15:0] cs_ar;
    logic fs_valid, gs_valid;
    logic [31:0] dr6, dr7;
    logic [15:0] ds_ar, ss_ar, ldt_sel, tr_sel;
    logic ds_valid, ss_valid, es_valid, ldt_valid, tr_valid;
    // Cold segment caches (ES->0, FS->2, GS->3 via {seg[2],seg[0]}) live in MLABs
    // without reset so Quartus infers altdpram with 0 M20Ks and 0 extra cycles.
    (* ramstyle = "MLAB, no_rw_check" *) logic [31:0] cold_base_ram [0:3];
    (* ramstyle = "MLAB, no_rw_check" *) logic [47:0] cold_attr_ram [0:3];
    logic [3:0] cold_base_from_ram, cold_attr_from_ram, cold_zero, cold_priv_drop;
    logic es_attr_full;
`ifndef SYNTHESIS
    logic [31:0] ref_es_base, ref_fs_base, ref_gs_base;
    logic [31:0] ref_es_limit, ref_fs_limit, ref_gs_limit;
    logic [15:0] ref_es_ar, ref_fs_ar, ref_gs_ar;
`endif
    logic [1:0] current_cpl;
    // A virtual 8086 task runs the real-mode instruction forms (pm is clear)
    // under protected-mode events, privilege and paging (cr0[0] is set).
    wire vm=eflags[17];
    wire pm=cr0[0] && !vm;
    wire loading_descriptor=phase inside {DESCRIPTOR_LOAD,FAR_TARGET,TASK_SEGMENT,DESC_PROBE};
    wire desc_ready, desc_done, desc_fault, desc_valid, desc_mem_valid, desc_mem_write, desc_mem_lock;
    wire [31:0] desc_base, desc_limit, desc_mem_addr, desc_mem_wdata;
    wire [15:0] desc_ar, desc_selector;
    wire [3:0] desc_mem_be;
    wire [4:0] desc_vector;
    wire [31:0] desc_error;
    logic [2:0] desc_operation;
    wire [63:0] desc_raw;
    logic tr_is_32;
    logic [2:0] task_index;
    wire task_image=phase==TASK_IMAGE;
    wire task_ready, task_done, task_fault, task_trap;
    wire task_mem_valid, task_mem_write, task_mem_lock;
    wire [4:0] task_fault_vector;
    wire [3:0] task_mem_be;
    wire [6:0] task_mem_span;
    wire [2:0] task_save_reg;
    wire [31:0] task_addr, task_wdata, task_base, task_limit, task_cr3, task_eip, task_flags;
    wire task_slot_we;
    wire [3:0] task_slot_index;
    wire [1:0] task_cs_rpl;
    assign mem_span=task_image ? task_mem_span : 7'd0;
    pcp5_task32 task_switch (
        .clk,.reset,.start(task_image && task_ready && !task_done),.paging(cr0[31]),
        .ready(task_ready),.done(task_done),.fault(task_fault),.fault_vector(task_fault_vector),.fault_error(),
        .cpl(current_cpl),.gdtr_base(gdt_base),.gdtr_limit(gdt_limit),.old_tr(tr_sel),.target_tr(selector),
        .old_tr_valid(tr_valid),.old_tr_is_32(tr_is_32),.old_base(tr_base),.old_limit(tr_limit),
        .target_descriptor(desc_raw),.return_eip(pending_ip),.old_flags(eflags & ~32'h00010000),
        .old_segments({gs_sel,fs_sel,ds_sel,ss_sel,cs,es_sel}),.save_reg(task_save_reg),.save_value(raw_data_a),
        .load_slot_we(task_slot_we),.load_slot_index(task_slot_index),.new_cs_rpl(task_cs_rpl),
        .new_base(task_base),.new_limit(task_limit),
        .new_cr3(task_cr3),.new_eip(task_eip),.new_flags(task_flags),
        .trap_after_switch(task_trap),.mem_valid(task_mem_valid),.mem_write(task_mem_write),.mem_lock(task_mem_lock),
        .mem_addr(task_addr),.mem_wdata(task_wdata),.mem_be(task_mem_be),.mem_span(task_mem_span),
        .mem_ready(mem_ready && task_image),.mem_fault,.mem_rdata,.mem_fault_error({28'd0,fault_code})
    );
    // Load the incoming LDT before a task selector can refer to it.
    function automatic logic [2:0] task_segment(input logic [2:0] index);
        case (index)
            0: return 6; // LDTR
            1: return 2; // SS
            2: return 1; // CS
            3: return 0; // ES
            4: return 3; // DS
            5: return 4; // FS
            default: return 5; // GS
        endcase
    endfunction
    wire [2:0] following_task_segment=task_segment(task_index+3'd1);
    wire gate_mem_user;
    wire [31:0] gate_cs_limit;
    // The processor reads the TSS's I/O permission bitmap itself.
    wire io_map_read=phase==IO_MAP_BASE || phase==IO_MAP_BITS;
    wire event_gate = phase==PM_EVENT;
    assign mem_user=event_gate ? gate_mem_user : !loading_descriptor && !task_image && !io_map_read && cr0[0] && current_cpl==3;
    // The gate sequencer asks the same unit while an event or a call gate runs.
    wire gate_desc_start, gate_desc_check_offset, gate_desc_bus;
    wire [2:0] gate_desc_operation;
    wire [15:0] gate_desc_request;
    wire [1:0] gate_desc_cpl;
    wire [31:0] gate_desc_target_offset;
    pcp5_descriptor descriptor (
        .clk,.reset,.start(event_gate ? gate_desc_start : loading_descriptor && desc_ready && !desc_done),.ready(desc_ready),
        // Loading LDTR from a TSS is implicit, including on entry to a user task.
        .operation(event_gate ? gate_desc_operation : desc_operation),.selector(event_gate ? gate_desc_request : selector),
        .cpl(event_gate ? gate_desc_cpl : phase==TASK_SEGMENT && segment==6 ? 2'd0 : current_cpl),
        .check_offset(event_gate ? gate_desc_check_offset : segment==1),
        .target_offset(event_gate ? gate_desc_target_offset : target_ip),
        .gdtr_base(gdt_base),.gdtr_limit(gdt_limit),.ldtr_base(ldt_base),.ldtr_limit(ldt_limit),.ldtr_valid(ldt_valid),
        .done(desc_done),.fault(desc_fault),.fault_vector(desc_vector),.fault_error(desc_error),
        .cache_valid(desc_valid),.cache_selector(desc_selector),.cache_ar(desc_ar),
        .cache_base(desc_base),.cache_limit(desc_limit),.raw_descriptor(desc_raw),
        .mem_valid(desc_mem_valid),.mem_write(desc_mem_write),.mem_lock(desc_mem_lock),.mem_addr(desc_mem_addr),
        .mem_wdata(desc_mem_wdata),.mem_be(desc_mem_be),.mem_ready(mem_ready && (loading_descriptor || (event_gate && gate_desc_bus))),
        .mem_fault,.mem_rdata,.mem_fault_error({28'd0,fault_code})
    );
    logic [15:0] gdt_limit, es_sel, fs_sel, gs_sel;
    logic [31:0] idt_base;
    logic [15:0] idt_limit;
    logic idt_loaded, load_idt_pending, protected_iret, protected_iret_wide, protected_call;
    assign protected_irq_enable = cr0[0] && idt_loaded && (current_cpl==0 || current_cpl==3);
    wire gate_ready, gate_done, gate_fault, gate_unsupported;
    wire gate_mem_valid, gate_mem_write, gate_mem_lock;
    wire [3:0] gate_mem_be;
    wire [31:0] gate_mem_addr, gate_mem_wdata, gate_ip, gate_esp, gate_flags, gate_cs_base;
    wire [15:0] gate_cs, gate_cs_ar, gate_ss, gate_ss_ar;
    wire [31:0] gate_ss_base, gate_ss_limit;
    wire gate_switch_stack, gate_v86_return, gate_v86_entry;
    wire [15:0] gate_es, gate_ds, gate_fs, gate_gs;
    wire [4:0] gate_vector;
    wire [31:0] gate_error;
    pcp5_gate32 gate (
        .clk,.reset,.start(event_gate && gate_ready && !gate_done),.iret(protected_iret),
        .iret_wide(protected_iret_wide),
        .call_gate(protected_call),.call_descriptor(desc_raw),.call_selector(selector),
        .ready(gate_ready),.done(gate_done),.fault(gate_fault),.unsupported(gate_unsupported),
        .vector(int_vector),.software(!hardware_interrupt && !processor_exception),.external_event(hardware_interrupt),
        // Both faults and external interrupts between REP iterations stack RF.
        .fault_event(processor_exception || (hardware_interrupt && interrupt_during_rep)),.push_error(page_exception || (processor_exception && (int_vector==8'd10 || int_vector==8'd11 || int_vector==8'd12 || int_vector==8'd13))),.error_code({16'd0,exception_code}),.cpl(current_cpl),
        .eip(pending_ip),.esp(raw_data_a),.eflags,.cs,
        .es(es_sel),.ds(ds_sel),.fs(fs_sel),.gs(gs_sel),
        .v86_return(gate_v86_return),.v86_entry(gate_v86_entry),
        .next_es(gate_es),.next_ds(gate_ds),.next_fs(gate_fs),.next_gs(gate_gs),
        .ss(ss_sel),.tr(tr_sel),.tr_valid,.tr_is_32,.tr_base,.tr_limit,
        .ss_base,.ss_limit,.ss_big(ss_ar[14]),.ss_expand_down(ss_ar[2]),
        .idtr_base(idt_base),.idtr_limit(idt_limit),
        .next_eip(gate_ip),.next_esp(gate_esp),.next_flags(gate_flags),.next_cs_base(gate_cs_base),.next_cs_limit(gate_cs_limit),
        .next_cs(gate_cs),.next_cs_ar(gate_cs_ar),
        .change_stack(gate_switch_stack),.next_ss(gate_ss),.next_ss_base(gate_ss_base),
        .next_ss_limit(gate_ss_limit),.next_ss_ar(gate_ss_ar),.fault_vector(gate_vector),.fault_error(gate_error),
        .mem_valid(gate_mem_valid),.mem_write(gate_mem_write),.mem_user(gate_mem_user),.mem_lock(gate_mem_lock),
        .mem_addr(gate_mem_addr),.mem_wdata(gate_mem_wdata),.mem_be(gate_mem_be),
        .mem_ready(mem_ready && event_gate),.mem_fault,.mem_rdata,.mem_fault_error({28'd0,fault_code}),
        .desc_start(gate_desc_start),.desc_check_offset(gate_desc_check_offset),.desc_bus(gate_desc_bus),
        .desc_operation(gate_desc_operation),.desc_request(gate_desc_request),.desc_cpl(gate_desc_cpl),
        .desc_target_offset(gate_desc_target_offset),.desc_ready,.desc_done,.desc_fault,.desc_mem_valid,
        .desc_mem_write,.desc_mem_lock,.desc_fault_vector(desc_vector),.desc_fault_error(desc_error),.desc_mem_addr,
        .desc_mem_wdata,.desc_base,.desc_limit,.desc_selector,.desc_ar,.raw_descriptor(desc_raw),.desc_mem_be
    );
    logic reclaimed, check_handoff;
    function automatic logic full_writable(input logic present, input logic [31:0] limit_value, input logic [15:0] ar);
        return present && limit_value==32'hffffffff && ar[14] && ar[4:1]==4'b1001;
    endfunction
    assign ds_full=full_writable(ds_valid,ds_limit,ds_ar);
    assign ss_full=full_writable(ss_valid,ss_limit,ss_ar);
    logic [31:0] cold_rbase;
    wire es_full = es_valid && es_attr_full;
    assign string_plain = ds_full && es_full && cold_rbase == ds_base;
    wire accelerate=code32 && ds_full && ss_full && es_full && cs_base==ds_base && cs_base==ss_base;
    // The extender initially gives Quake a common, bounded data/stack
    // window. Dispatch only x87 through the fast engine until it grows.
    assign bounded_x87=pm && code32 && ds_limit!=32'hffffffff && ds_limit==ss_limit &&
                       ds_valid && ss_valid && ds_ar[14] && ss_ar[14] &&
                       ds_ar[4:1]==4'b1001 && ss_ar[4:1]==4'b1001 &&
                       cs_base==ds_base && cs_base==ss_base;
    logic [31:0] pending_ip, pending_addr, saved, target_ip;
    logic [15:0] selector;
    logic [2:0] segment;   // ordinary x86 segment register encoding, 1 for far JMP
    logic pref32, return_near;
    logic [31:0] stack_cursor;
    wire stack_addr32=pm && ss_ar[14];
    function automatic logic [31:0] stack_offset(input logic [31:0] pointer);
        return stack_addr32 ? pointer : {16'd0,pointer[15:0]};
    endfunction
    function automatic logic [31:0] stack_pointer(input logic [31:0] old, next);
        return stack_addr32 ? next : {old[31:16],next[15:0]};
    endfunction

    function automatic logic segment_span_permits(input logic [31:0] offset, limit,
                                                    input logic expand_down, addr32, flat_wrap,
                                                                byte_span, wide_span);
        logic [31:0] down_last_start, span_extra;
        // Keep the span adjustment off the late phase-selected offset.
        // Guard short limits before subtracting so the inclusive bound never wraps.
        if (expand_down) begin
            down_last_start=byte_span ? (addr32 ? 32'hffffffff : 32'h0000ffff) :
                            wide_span ? (addr32 ? 32'hfffffffc : 32'h0000fffc) :
                                        (addr32 ? 32'hfffffffe : 32'h0000fffe);
            return offset>limit && offset<=down_last_start;
        end else begin
            // One subtraction serves every span: none for a byte.
            span_extra=byte_span ? 32'd0 : wide_span ? 32'd3 : 32'd1;
            return flat_wrap || (limit>=span_extra && offset<=limit-span_extra);
        end
    endfunction
    // Whether a 16-bit offset plus span passes the top of a 64 KiB segment,
    // compared against the span rather than after adding it to the offset.
    function automatic logic past16(input logic [15:0] offset, input logic [16:0] span);
        return {1'b0,offset} > 17'h10000-span;
    endfunction
    function automatic logic sequential_ip16_fault(input logic [15:0] origin, input logic [4:0] size);
        logic [5:0] tail_sum;
        tail_sum={1'b0,origin[4:0]}+{1'b0,size};
        // An instruction may end exactly at the boundary, but not cross it.
        return (&origin[15:5]) && tail_sum[5] && (|tail_sum[4:0]);
    endfunction
    logic [7:0] int_vector;
    logic hardware_interrupt, processor_exception, page_exception, interrupt_during_rep, sti_shadow, ss_shadow;
    logic [15:0] exception_code;
    assign irq_shadow=sti_shadow || ss_shadow;
    wire int_push=phase==PUSH_FRAME && frame_mode==2'd0;
    wire call_push=phase==PUSH_FRAME && frame_mode==2'd1;
    wire ret_pop=phase==POP_FRAME && frame_mode==2'd1;
    wire iret_pop=phase==POP_FRAME && frame_mode==2'd0;
    wire table_pair=phase==MEM_PAIR && pair_mode==PM_TABLE;
    wire ptr_pair=phase==MEM_PAIR && pair_mode==PM_PTR;
    wire far_pair=phase==MEM_PAIR && pair_mode==PM_FAR;
    wire ek_alu=phase==EA_CALC && ea_kind==EK_ALU;
    wire ek_div=phase==EA_CALC && ea_kind==EK_DIV;
    wire ek_ptr=phase==EA_CALC && ea_kind==EK_PTR;
    wire ek_x87=phase==EA_CALC && ea_kind==EK_X87;
    wire ek_xlat=phase==EA_CALC && ea_kind==EK_XLAT;
    wire rk_alu=phase==MEM_READ && read_kind==RK_ALU;
    wire rk_div=phase==MEM_READ && read_kind==RK_DIV;
    wire rk_ext=phase==MEM_READ && read_kind==RK_EXT;
    wire rk_push=phase==MEM_READ && read_kind==RK_PUSH;
    wire rk_near=phase==MEM_READ && read_kind==RK_NEAR;
    wire rk_xlat=phase==MEM_READ && read_kind==RK_XLAT;
    wire far_frame=call_push || iret_pop || (ret_pop && !return_near);
    logic all_wide;
    logic [2:0] all_reg;
    // POPA, a task switch, and DR0..DR3 share one 32x32 RAM (slots 0..7 POPA/task
    // GPRs, 8..14 task selectors, 16..19 DR0..DR3).
    // popped_raddr is a register so Quartus infers popped as a RAM.
    logic [31:0] popped [0:31];
    logic [4:0] popped_raddr;
    wire [31:0] staged_gpr=popped[popped_raddr];
    wire all_access=phase==PUSH_ALL || phase==POP_ALL_READ;
    wire [31:0] all_step=all_wide ? 32'd4 : 32'd2;
    // A far call, a return and IRET move the operand size. An interrupt's
    // frame in real mode is always three words.
    wire [15:0] stack_step=pref32 && (call_push || ret_pop || iret_pop) ? 16'd4 : 16'd2;
    // One adder moves the stack cursor through a frame, by the step the
    // phase names. A protected far transfer steps from the cursor's offset,
    // and a return also skips its count of parameter bytes.
    wire [31:0] cursor_base=(protected_call_write || (protected_return_read && frame_step==2'd0)) ? stack_offset(stack_cursor) : stack_cursor;
    // The count, the operand's size and the mode are fixed from the first pop,
    // so the second finds their sum already made.
    wire [16:0] return_skip_sum={1'b0,saved[15:0]}+(protected_return_read ? (pref32 ? 17'd8 : 17'd4) : {1'b0,stack_step});
    logic [16:0] return_skip;
    always_ff @(posedge clk) return_skip<=return_skip_sum;
`ifndef SYNTHESIS
    always_ff @(posedge clk) if (!reset && (ret_pop || protected_return_read) && frame_step==2'd1)
        assert (return_skip==return_skip_sum);
`endif
    logic [31:0] cursor_delta;
    always_comb case (phase)
        PUSH_ALL: cursor_delta={29'h1fffffff,1'b1,!all_wide,1'b0};
        POP_ALL_READ: cursor_delta=all_step;
        PUSH_FRAME: cursor_delta=protected_call_write ?
            (frame_step==2'd0 ? (pref32 ? -32'd4 : -32'd2) : (pref32 ? -32'd8 : -32'd4)) :
            {29'h1fffffff,1'b1,!stack_step[2],1'b0};
        POP_FRAME: cursor_delta=(protected_return_read && frame_step==2'd0) ? (pref32 ? 32'd4 : 32'd2) :
            ((ret_pop || protected_return_read) && frame_step==2'd1) ? {15'd0,return_skip} :
            {16'd0,stack_step};
        WRITE_GPR: cursor_delta={16'd0,saved[15:0]};
        default: cursor_delta={16'd0,stack_step};
    endcase
    assign fetch_addr = cs_base + ip;
    assign flat_pc = ip;
    // A reclaimed instruction has retired at a boundary the fast engine
    // may resume from. Nothing else is taken on this clock.
    assign handoff_next = ((reclaimed && retired) || check_handoff) && boundary && pm && accelerate;

    function automatic logic [31:0] merge(input logic [31:0] old, val,
                                           input logic byte_mode, high, wide);
        if (byte_mode) return high ? {old[31:16],val[7:0],old[7:0]} : {old[31:8],val[7:0]};
        return wide ? val : {old[31:16],val[15:0]};
    endfunction
    function automatic logic [31:0] source(input logic [31:0] v, input logic byte_mode, high, wide);
        if (byte_mode) return {24'd0, high ? v[15:8] : v[7:0]};
        return wide ? v : {16'd0,v[15:0]};
    endfunction
    function automatic logic condition(input logic [3:0] cc, input logic [31:0] f);
        logic result;
        case (cc[3:1])
            0: result=f[11]; 1: result=f[0]; 2: result=f[6]; 3: result=f[0]||f[6];
            4: result=f[7]; 5: result=f[2]; 6: result=f[7]!=f[11];
            default: result=f[6]||(f[7]!=f[11]);
        endcase
        return result ^ cc[0];
    endfunction
    function automatic logic [31:0] advance(input logic [31:0] address, delta, input logic d32);
        logic [31:0] result;
        result=address+delta;
        return d32 ? result : {16'd0,result[15:0]};
    endfunction
    function automatic logic loop_target_out16(input logic [31:0] origin, input logic [7:0] rel8,
                                                 input logic [2:0] prefixes);
        logic signed [8:0] delta;
        logic signed [9:0] low_sum;
        // A wide LOOP advances the full IP by two instruction bytes plus prefixes,
        // then by rel8. Only a carry or borrow from the low half can change
        // whether its high half is zero. Keep the low-byte sum signed at 10 bits.
        delta=$signed({rel8[7],rel8})+$signed({6'd0,prefixes})+9'sd2;
        low_sum=$signed({2'd0,origin[7:0]})+$signed({delta[8],delta});
        if (low_sum[9] && origin[15:8]==8'h00) return origin[31:16]!=16'd1;
        if (!low_sum[9] && low_sum[8] && origin[15:8]==8'hff) return origin[31:16]!=16'hffff;
        return |origin[31:16];
    endfunction

    pcp5_scalar_decode::header_t run_header;
    logic [87:0] bytes;
    always_comb begin
        run_header = packet_header;
        run_header.bytes = '0;
        case (packet_header.prefix_count)
            3'd0: bytes = insn_bytes[87:0];
            3'd1: bytes = insn_bytes[95:8];
            3'd2: bytes = insn_bytes[103:16];
            3'd3: bytes = insn_bytes[111:24];
            default: bytes = insn_bytes[119:32];
        endcase
    end
    wire lock_prefix = run_header.lock_prefix, has_seg = run_header.has_seg, prefix = run_header.prefix,
        address_prefix = run_header.address_prefix, rep_prefix = run_header.rep_prefix,
        post_seg = run_header.post_seg, post_size = run_header.post_size,
        post_address = run_header.post_address, scas = run_header.scas,
        cmps = run_header.cmps, stos = run_header.stos, string_io = run_header.string_io,
        string_transfer = run_header.string_transfer, far_mem = run_header.far_mem,
        near_branch = run_header.near_branch, ext_seg_stack = run_header.ext_seg_stack,
        seg_stack = run_header.seg_stack, xchg_acc = run_header.xchg_acc, xchg = run_header.xchg,
        group_push = run_header.group_push, group_pop = run_header.group_pop,
        register_stack = run_header.register_stack, stack_frame = run_header.stack_frame,
        alu_binary = run_header.alu_binary, alu_group = run_header.alu_group,
        group_incdec = run_header.group_incdec, divide = run_header.divide, imm_test = run_header.imm_test,
        unary_group = run_header.unary_group, binary_test = run_header.binary_test,
        cpuid = run_header.cpuid, memory_bit = run_header.memory_bit, bit_imm = run_header.bit_imm,
        bit_register = run_header.bit_register, bit_scan = run_header.bit_scan, memory_alu = run_header.memory_alu,
        double_shift = run_header.double_shift, memory_double = run_header.memory_double,
        descriptor_probe = run_header.descriptor_probe, arpl = run_header.arpl,
        table_selector = run_header.table_selector, invlpg = run_header.invlpg, late_modrm = run_header.late_modrm,
        imul_two = run_header.imul_two, setcc = run_header.setcc,
        ext_ptr = run_header.ext_ptr, ext_move = run_header.ext_move, xadd = run_header.xadd, cmpxchg = run_header.cmpxchg, cmpxchg8b = run_header.cmpxchg8b,
        bound = run_header.bound, hint = run_header.hint,
        multiply_one = run_header.multiply_one, multiply_imm = run_header.multiply_imm,
        multiply = run_header.multiply, store_selector = run_header.store_selector,
        load_selector_mem = run_header.load_selector_mem, selector_memory = run_header.selector_memory,
        mov_imm = run_header.mov_imm, mov_moffs = run_header.mov_moffs, checked_mov = run_header.checked_mov;
    wire [2:0] seg_id = run_header.seg_id, prefix_count = run_header.prefix_count, rm = run_header.rm,
        field = run_header.field;
    wire [7:0] op = run_header.op, mr = run_header.mr, after_mr = run_header.after_mr,
        string_op = run_header.string_op, post_segment = run_header.post_segment;
    wire aad = op==8'hd5;
    wire xlat = op==8'hd7;
    wire [31:0] xlat_offset=(code32 ^ address_prefix) ? alu_sum[31:0] : {16'd0,alu_sum[15:0]};
    wire [1:0] post_count = run_header.post_count;
`ifdef PCP5_HIGH_CLOCK
    wire machine_status = packet_addr_shape.machine_status,
        staged_mov = packet_addr_shape.staged_mov;
    wire [7:0] addr_mr = packet_addr_shape.modrm;
`else
    wire machine_status = run_header.machine_status,
        staged_mov = run_header.staged_mov;
    wire [7:0] addr_mr = run_header.addr_mr;
`endif
    wire [2:0] addr_rm = addr_mr[2:0];

    wire lods=op==8'hac || op==8'had;
    wire prefixed_d9 = prefix_count == 1 && prefix && op == 8'hd9;
    wire prefixed_cw = prefixed_d9 && mr[7:6] != 3 && (mr[5:3] inside {3'd5,3'd7});
    // In the bounded window the pipes take the x87 instructions. One they
    // hand back is the sequencer's: offered again they would hand it back
    // for ever. returned holds from that reclaim until an instruction
    // retires.
    logic returned;
    wire bounded_pipes = bounded_x87 && !(returned && !retired);
    typedef enum logic [2:0] {STR_MOVS, STR_SCAS, STR_INS, STR_OUTS, STR_STOS, STR_CMPS, STR_LODS} string_kind_t;
    // A string indexes and counts at the address size, whatever the mode.
    wire string_address32=code32 ^ (address_prefix || post_address);
    wire string_count_zero=string_address32 ? data_a==0 : data_a[15:0]==0;
    wire string_kind_t decoded_string=cmps ? STR_CMPS : stos ? STR_STOS : scas ? STR_SCAS :
                                         string_op[7:1]==7'h56 ? STR_LODS : !string_io ? STR_MOVS :
                                         string_op[1] ? STR_OUTS : STR_INS;
    string_kind_t active_string;
    wire compare_string=active_string==STR_CMPS || active_string==STR_SCAS;
    wire compare_read=phase==STRING_READ_DST || (phase==MOVS_READ && active_string==STR_CMPS);
    function automatic phase_t first_string_phase(input string_kind_t kind);
        case (kind)
            STR_STOS: return MOVS_WRITE;
            STR_SCAS: return STRING_READ_DST;
            STR_INS: return INS_PORT;
            default: return MOVS_READ;
        endcase
    endfunction
    wire [2:0] string_segment=rep_prefix && post_seg ?
                            (post_segment[6] ? {2'b10,post_segment[0]} : {1'b0,post_segment[4:3]}) :
                            has_seg ? seg_id : 3'd3;
    wire [4:0] rep_length=5'd2+5'(prefix_count)+5'(post_count);
    logic string_repeated, repeat_equal, string_addr32;
    wire loop_branch=op[7:2]==6'b111000;
    wire loop_count_wide=code32 ^ address_prefix;
    wire [31:0] loop_count=loop_count_wide ? data_a : {16'd0,data_a[15:0]};
    wire [2:0] stack_segment=ext_seg_stack ? {2'b10,mr[3]} : {1'b0,op[4:3]};
    wire memory_xchg=(op==8'h86 || op==8'h87) && mr[7:6]!=3;
    logic exchange_memory, exchange_add, exchange_compare;
    // BOUND's operand is a pair of bounds and CMPXCHG8B's a pair of
    // doublewords. pair_second marks the second one's turn, and first_test
    // keeps what the first one found.
    logic pair_operand, pair_second, first_test;
    // DMA can finish an earlier request, then waits for the exchange store.
    logic bit_memory_active, bit_lock;
    logic [1:0] memory_bit_action;
    assign mem_lock=(loading_descriptor && desc_mem_lock) || (event_gate && gate_mem_lock) ||
                    (task_image && task_mem_lock) ||
                    (!stopped && ((exchange_memory && (rk_alu || phase==MOV_MEM)) ||
                                  (bit_lock && (ek_alu || rk_alu || phase==ALU_EXEC || phase==MOV_MEM))));
    assign mem_probe=phase==FRAME_SP && allocating_frame && cr0[0];
    // ARPL raises a selector's RPL to the RPL its register operand names.
    wire arpl_memory=arpl && mr[7:6]!=3;
    logic arpl_active;
    assign mem_write_intent=mem_probe || (rk_alu && (mem_rmw || shifted_memory || exchange_memory || double_memory || arpl_active || exchange_compare));
    wire memory_stack=(group_push || group_pop) && mr[7:6]!=3;
    logic group_push_mem, group_pop_mem;
    wire near_ret=op==8'hc2 || op==8'hc3;
    // A relative branch takes the staged path in protected mode, and with a
    // 32-bit displacement in real-mode code.
    wire staged_relative=(pm ? code32 || prefix : !code32 && prefix) && (op==8'he8 || op==8'he9 || op==8'heb);
    wire protected_leave=pm && op==8'hc9;
    wire protected_enter=pm && op==8'hc8 && bytes[28:24]==0;
    logic allocating_frame;
    // One adder each moves SP up and down by an operand's size, from either
    // read port. A real-mode near CALL pushes a word.
    wire stack_four=phase==RUN ? wide && op!=8'he8 : pref32;
    wire [31:0] stack_size=stack_four ? 32'd4 : 32'd2;
    // -stack_size, chosen rather than negated: the limit check waits for it.
    wire [31:0] stack_size_down={29'h1fffffff,1'b1,!stack_four,1'b0};
    wire [15:0] frame_bytes=wide ? 16'd4 : 16'd2;
    wire run_pop_seg = ext_seg_stack ? mr[0] : op[0];
    wire run_reg_pop = op[7:4]==4'h5 ? op[3] : group_pop;
    wire flags_stack=op==8'h9c || op==8'h9d;
    wire sp_uses_b = phase==RUN && (register_stack || (stack_frame && !op[0]));
    wire sp_is_up = phase==POP_MEM_READ ||
                    (phase==RUN && ((seg_stack && run_pop_seg) || (flags_stack && op[0]) ||
                                    (stack_frame && op[0]) || (register_stack && run_reg_pop)));
    wire sp_direct = phase==RUN || phase==POP_MEM_READ || phase==PUSH_STACK || phase==NEAR_TRANSFER;
    wire [31:0] sp_add_base = sp_direct ? (sp_uses_b ? data_b : data_a) : cursor_base;
    wire [31:0] sp_add_delta = sp_direct ? (sp_is_up ? stack_size : stack_size_down) : cursor_delta;
    wire [31:0] stack_step_sum = sp_add_base + sp_add_delta;
    wire [31:0] all_offset=stack_offset(phase==PUSH_ALL ? stack_step_sum : stack_cursor);
    wire [15:0] frame_offset=(int_push || call_push) ? stack_step_sum[15:0] : stack_cursor[15:0];
    wire [31:0] frame_slot=stack_pointer(data_b,stack_step_sum);
    // frame_slot+frame_bytes passes 64 KiB: for the subtracted slot that is
    // a nonzero offset below frame_bytes, which needs no subtraction first.
    wire frame_wraps=op[0] ? past16(data_a[15:0],{1'b0,frame_bytes}) :
                             data_b[15:0]!=0 && data_b[15:0]<frame_bytes;
    wire imm_push=op==8'h68 || op==8'h6a;
    logic checked_far_transfer, protected_segment_pop;
    logic read_far_pointer, read_near_pointer, branch_call, transfer_mov, read_selector;
    wire wide = code32 ^ prefix;
    wire near_cc_taken=op==8'h0f && mr[7:4]==8 && condition(mr[3:0],eflags);
    wire [31:0] stack_write_offset=stack_offset(stack_step_sum);
    // A 16-bit push slot plus its size passes 64 KiB exactly when the
    // pointer it is taken from is nonzero and below that size.
    wire push_wraps=data_a[15:0]!=0 && data_a[15:0]<(pref32 ? 16'd4 : 16'd2);
    wire all_stack=op[7:1]==7'h30;
    wire direct_stack_access=phase==RUN && (seg_stack || register_stack || flags_stack || protected_leave || protected_enter || op==8'he8);
    wire protected_return_read=phase==POP_FRAME && frame_mode==2'd2;
    wire protected_call_write=phase==PUSH_FRAME && frame_mode==2'd2;
    wire staged_stack_access=protected_call_write || protected_return_read || phase==PUSH_STACK || (phase==NEAR_TRANSFER && branch_call) ||
                             phase==POP_MEM_READ || (ret_pop && frame_step==2'd0 && return_near) || mem_probe;
    wire target_in_cs=target_ip <= (pm ? cs_limit : 32'hffff);
    // 00..3D encode the operation in [5:3] and the direction/width in [2:0].
    wire alu_acc=op[7:6]==0 && op[2:1]==2'b10;
    wire [2:0] alu_op=group_incdec ? (field[0] ? 3'd5 : 3'd0) : alu_group ? field : op[5:3];
    // Register bit strings use the operand-width low bits, even for a signed index.
    wire [1:0] bit_action=bit_imm ? after_mr[4:3] : mr[4:3]; // BT, BTS, BTR, BTC
    wire memory_bit_write=memory_bit && bit_action!=0;
    wire [4:0] bit_index=(bit_imm ? bytes[28:24] : data_b[4:0]) & {wide,4'hf};
    wire register_from_memory=alu_binary && op[1];
    wire alu_store=(alu_group || (alu_binary && !op[1])) && alu_op!=7;
    logic [4:0] length;
    logic rf_expires;
    // Where a relative branch goes, and whether it goes there.
    logic [31:0] branch_target;
    logic relative_taken, relative_sized;
    logic valid, supported, range_error, stack_limit_fault, reg_we, flag_we,
          load_segment, write_cr0, write_debug, far_jump;
    logic stack_pop, memory_fault, complete, pop_segment;
    logic [31:0] n_ip, write_data, flags, lhs, rhs, result, operand_mask;
    // One adder forms every address that is a base and an offset.
    logic [31:0] mem_base, mem_offset, mem_direct;
    logic mem_sum;
    // A register write that keeps part of the old value names its new value
    // and its width, and one merge serves them all.
    logic [31:0] write_value;
    logic write_merge, write_byte, write_high, write_wide;
    logic alu_less, alu_zero;
    logic [31:0] stack_bus_offset;
    logic [2:0] write_reg, wanted_segment;
    logic [15:0] wanted_selector;
    logic [31:0] wanted_target;
    logic byte_mode, high, set_logic, compare, add_flags, keep_carry, carry_in;
    wire group_shift=op[7:1]==7'h60 || op[7:1]==7'h68 || op[7:1]==7'h69;
    // The stepper rotates one bit a clock: ROL and ROR, and RCL and RCR by
    // CL or an immediate. D0 and D1 rotate through CF in the shifter.
    wire register_rotate=group_shift && mr[7:6]==3 && !field[2] && (!field[1] || !op[4] || op[1]);
    // Protected code, and real-mode code with an address-size prefix, take
    // the checked operand path.
    wire checked_shift=group_shift && mr[7:6]!=3 && (pm || address_prefix);
    wire memory_shift=checked_shift || (group_shift && mr[7:6]!=3 && !code32);
    logic funnel_right, double_memory, double_by_cl;
    // LAR and LSL read a descriptor without loading it. A selector that
    // names none, or one the code may not see, clears ZF and nothing else.
    wire probe_operand=descriptor_probe && addr_mr[7:6]!=3;
    // probe_limit picks LSL over LAR, and VERW over VERR.
    logic probe_memory, probe_limit, probe_verify;
    wire [7:0] probe_access=desc_raw[47:40];
    wire [19:0] probe_limit20={desc_raw[51:48],desc_raw[15:0]};
    wire probe_visible=current_cpl<=probe_access[6:5] && selector[1:0]<=probe_access[6:5];
    wire probe_ok=!desc_fault &&
                  (probe_access[4] ? (probe_access[3] && probe_access[2]) || probe_visible :
                   probe_visible && (probe_limit ? (probe_access[3:0] inside {4'd1,4'd2,4'd3,4'd9,4'd11}) :
                                                   (probe_access[3:0] inside {4'd1,4'd2,4'd3,4'd4,4'd5,4'd9,4'd11,4'd12})));
    // VERR passes a segment the code may read, and VERW one it may write.
    // A conforming code segment is read at any privilege.
    wire verify_ok=!desc_fault && probe_access[4] &&
                   (probe_limit ? !probe_access[3] && probe_access[1] && probe_visible :
                    probe_access[3] ? probe_access[1] && (probe_access[2] || probe_visible) : probe_visible);
    wire [31:0] probe_value=probe_limit ? (desc_raw[55] ? {probe_limit20,12'hfff} : {12'd0,probe_limit20}) :
                                          {8'd0,desc_raw[55:40],8'd0};
    logic [4:0] funnel_count;
    wire [31:0] funnel_words={mem_alu_operand[15:0],saved[15:0]};
    // One right funnel shifts for SHLD/SHRD, SHL, SHR and SAR. It keeps the
    // bits on either side of the result: the shifted operand supplies carry
    // at bit 0 for SHRD and at bit 33 for SHLD.
    logic [31:0] funnel_high, funnel_low;
    logic [4:0] funnel_shift;
    logic [33:0] funnel_output;
    logic shifted_memory, run_shift, rotate_memory;
    wire held_shift=phase==ALU_EXEC && shifted_memory;
    // /6 is SHL, as /4 is.
    wire [2:0] shift_kind=held_shift ? mem_alu_op : field==6 ? 3'd4 : field;
    logic [4:0] shift_amount;
    logic shift_sign, rotate_fill, loop_taken;
    logic [31:0] shift_input;
    logic [4:0] rotate_remaining;
    logic rotate_once, rotate_carry;
    wire [4:0] rotate_top=mem_alu_byte ? 5'd7 : mem_alu_wide ? 5'd31 : 5'd15;
    // One carry chain adds and subtracts for every arithmetic form.
    logic [32:0] alu_sum;
    logic write_result;
    wire lea=op==8'h8d;
    logic address_only;
    wire register_setcc=setcc && after_mr[7:6]==3;
    wire memory_setcc=setcc && !register_setcc;
    logic setcc_store;
    wire pointer_load=op==8'hc4 || op==8'hc5 || ext_ptr;
    logic signed_extend, memory_extend;
    logic scan_operand, scan_reverse;
    wire [31:0] scan_bits=pref32 ? saved : {16'd0,saved[15:0]};
    wire [31:0] scan_order;
    for (genvar n=0; n<32; n++) begin : gen_scan_order
        assign scan_order[n]=scan_reverse ? scan_bits[31-n] : scan_bits[n];
    end
    wire scan_high16=!(|scan_order[15:0]);
    wire [15:0] scan_half=scan_high16 ? scan_order[31:16] : scan_order[15:0];
    wire scan_high8=!(|scan_half[7:0]);
    wire [7:0] scan_byte=scan_high8 ? scan_half[15:8] : scan_half[7:0];
    wire scan_high4=!(|scan_byte[3:0]);
    wire [3:0] scan_nibble=scan_high4 ? scan_byte[7:4] : scan_byte[3:0];
    wire scan_high2=!(|scan_nibble[1:0]);
    wire scan_high1=!(scan_high2 ? scan_nibble[2] : scan_nibble[0]);
    wire [4:0] scan_index={scan_high16,scan_high8,scan_high4,scan_high2,scan_high1} ^ {5{scan_reverse}};
    wire scan_empty=!(|scan_bits);
    function automatic logic [31:0] extended_operand(input logic [31:0] val, input logic byte_source, sign_extend);
        return byte_source ? {{24{sign_extend && val[7]}},val[7:0]} :
                             {{16{sign_extend && val[15]}},val[15:0]};
    endfunction
    wire msw_memory=machine_status && bytes[23:22]!=3;
    wire checked_msw=msw_memory && (pm || address_prefix);
    logic active_msw, load_msw;
    wire checked_multiply=multiply && addr_mr[7:6]!=3 && (pm || address_prefix);
    wire multiply_memory=checked_multiply || (multiply && addr_mr[7:6]!=3 && !code32);
    logic read_multiply;
    wire table_memory=run_header.table_memory;
    wire table_load=table_memory && after_mr[4];
    logic table_pending;
    wire [15:0] displacement=late_modrm ? bytes[39:24] : bytes[31:16];
`ifdef PCP5_HIGH_CLOCK
    wire direct16=packet_addr_shape.direct16;
`else
    wire direct16=addr_mr[7:6]==0 && addr_rm==6;
`endif
    function automatic logic [15:0] selector_value(input logic [2:0] index);
        case (index)
            0: return es_sel; 1: return cs; 2: return ss_sel;
            3: return ds_sel; 4: return fs_sel; default: return gs_sel;
        endcase
    endfunction
    // Real-mode code with an address-size override uses the staged 32-bit EA.
    wire checked_alu=memory_alu && (pm || address_prefix);
    wire checked_stack_mem=memory_stack && ((pm && code32 && ss_valid && ss_ar[14]) || address_prefix);
    wire checked_near=near_branch && (pm || address_prefix);
    wire checked_divisor=divide && mr[7:6]!=3 && (pm || address_prefix);
    wire protected_far_immediate_call=pm && op==8'h9a;
    wire protected_far_return=pm && (op==8'hcb || op==8'hca);
    wire protected_far_operand=pm && far_mem;
    wire checked_far=far_mem && (pm || address_prefix);
    wire checked_extend=ext_move && addr_mr[7:6]!=3 && (pm || address_prefix);
    // Both protected code and MS-DOS in the HMA use the staged XCHG path.
    // In real mode its address-size override selects the 32-bit EA decoder.
    wire checked_xchg=memory_xchg && (pm || address_prefix);
    // XADD and CMPXCHG check their destination's segment in every mode.
    wire exchange=xadd || cmpxchg;
    wire memory_exchange=exchange && addr_mr[7:6]!=3;
    // The pipes run the x87 for flat 32-bit code. The sequencer runs it for
    // real mode, virtual 8086 tasks and 16-bit protected code, and in 32-bit
    // code whatever reaches it: the pipes take x87 opcodes that have no
    // prefix, and refuse the forms the shared unit does not run from them.
    wire sequencer_x87=op[7:3]==5'b11011 || op==8'h9b;
    wire sequencer_x87_memory=sequencer_x87 && op!=8'h9b && mr[7:6]!=3;
    logic [7:0] scalar_x87_opcode, scalar_x87_modrm;
    // FLDENV, FNSTENV, FRSTOR and FNSAVE. The unit moves the 28-byte
    // environment of 32-bit protected code in one transfer. Everything else
    // of the four runs here as steps, each an instruction the unit already
    // moves the operand of: an environment in another layout as seven words
    // or doublewords, the eight registers ten bytes at a time, and FNSAVE's
    // closing FNINIT.
    wire x87_state=sequencer_x87_memory && (op==8'hd9 || op==8'hdd) && (field inside {3'd4,3'd6});
    wire x87_native_layout=pm && wide;
    // FYL2X, FPREM1, FPREM and FSCALE take ST(1) as well as ST(0), and go to
    // the unit as D9 C1, which names ST(1), with the instruction in the step.
    // The unit answers when it has started one and reads ST(1) until it has
    // finished, so a wait with the same ModR/M byte follows.
    wire x87_pair=sequencer_x87 && op==8'hd9 && (mr inside {8'hf1,8'hf3,8'hf5,8'hf8,8'hf9,8'hfd});
    // x87_step: 0 to 6 the environment, 7 to 14 the registers, 15 FNINIT.
    logic [3:0] x87_step;
    logic x87_stepped, x87_registers, x87_restore, x87_native, x87_dword;
    // A load that takes more than one transfer first reads, and leaves, the
    // places a later transfer would fault at, in the order the Pentium
    // reads them: the last word of the environment or FBLD's top word (1),
    // then the last of FRSTOR's registers (2). So a page fault comes before
    // the first field is loaded. x87_pass is X87_EA's second clock, which
    // moves the address there.
    logic [1:0] x87_probe;
    logic x87_pass;
    // FNSAVE turns the stack as it stores each register. After a page fault
    // in a later one it loads back those it stored, last first, which turns
    // the stack back and leaves each register as it was.
    logic x87_unwind;
    pcp5_fp_format_pkg::step_t x87_kind;
    logic x87_real;
    // The whole image, which the first transfer checks against the limit.
    wire [6:0] x87_image_span=(x87_registers ? 7'd80 : 7'd0)+(x87_native || x87_dword ? 7'd28 : 7'd14);
    wire x87_environment_done=x87_native || x87_step==4'd6;
    wire x87_large=x87_native || x87_dword;
    wire [3:0] x87_next_step=x87_step+4'd1;
    // Loads take the registers from the last down, stores from the first up.
    logic signed [7:0] x87_advance;
    always_comb begin
        logic [7:0] width;
        width=x87_native ? 8'd28 : x87_dword ? 8'd4 : 8'd2;
        if (x87_unwind) x87_advance=-8'sd10;
        else if (x87_probe==2'd1) begin
            // To the probe, on to the next one, or back to the operand.
            x87_advance=!x87_stepped ? 8'sd8 : x87_large ? 8'sd24 : 8'sd12;
            if (!ek_x87) x87_advance=x87_registers ? 8'sd80 : -x87_advance;
        end else if (x87_probe==2'd2) x87_advance=x87_large ? -8'sd104 : -8'sd92;
        else if (x87_step[3:0]>=4'd7) x87_advance=x87_restore ? -8'sd10 : 8'sd10;
        else if (x87_environment_done && x87_restore) x87_advance=width+8'd70;
        else x87_advance=width;
    end
    // LES, LDS, LSS, LFS and LGS check their pointer's segment in protected
    // mode, and under an address-size prefix in real mode.
    wire checked_pointer=(pm || address_prefix) && (op==8'hc4 || op==8'hc5 || ext_ptr);
    wire pm_operand=checked_far || checked_extend || checked_mov || checked_alu || checked_shift || checked_xchg || checked_pointer ||
                    memory_bit || bit_scan || memory_setcc || sequencer_x87_memory || table_memory || checked_stack_mem || checked_near || checked_multiply || checked_divisor || memory_double || probe_operand || arpl_memory || checked_msw || memory_exchange || cmpxchg8b || bound;
    wire ea32=(pm_operand || lea || invlpg || hint) && (code32 ^ address_prefix);
    // Two-byte opcodes place ModR/M and any SIB/displacement one byte later.
    wire [63:0] operand_encoding=late_modrm ? bytes[71:8] : bytes[63:0];
`ifdef PCP5_HIGH_CLOCK
    wire [2:0] disp_len=packet_addr_shape.disp16_len;
    wire sib=ea32 && packet_addr_shape.sib32;
`else
    wire [2:0] disp_len=direct16 || addr_mr[7:6]==2 ? 2 : addr_mr[7:6]==1 ? 1 : 0;
    wire sib=ea32 && !mov_moffs && addr_rm==4 && addr_mr[7:6]!=3;
`endif
    wire [2:0] ea_base_reg=sib ? operand_encoding[18:16] : addr_rm;
    wire no_base32=mov_moffs || (addr_mr[7:6]==0 && ea_base_reg==5);
    wire [2:0] disp32_len=no_base32 || addr_mr[7:6]==2 ? 4 : addr_mr[7:6]==1 ? 1 : 0;
`ifdef PCP5_HIGH_CLOCK
    wire [2:0] modrm_extra=ea32 ? packet_addr_shape.extra32 : disp_len;
`else
    wire [2:0] modrm_extra=ea32 ? disp32_len+3'(sib) : disp_len;
`endif
    wire [31:0] ea32_displacement=sib ? operand_encoding[55:24] : operand_encoding[47:16];
    logic [2:0] mem_alu_rm;
    logic mem_alu_wide, mem_alu_byte, mem_alu_write, mem_alu_reverse, mem_rmw, mem_keep_carry, complement_mem;
    wire [15:0] string_step=mem_alu_byte ? 16'd1 : mem_alu_wide ? 16'd4 : 16'd2;
    wire [31:0] string_offset=string_addr32 ? data_b : {16'd0,data_b[15:0]};
    wire string_destination=phase==MOVS_WRITE || phase==STRING_READ_DST;
    wire [31:0] string_next=eflags[10] ? data_b-{16'd0,string_step} : data_b+{16'd0,string_step};
    wire [31:0] next_index=string_addr32 ? string_next : {data_b[31:16],string_next[15:0]};
    logic div_signed, adjust_divide;
    wire [1:0] div_width=mem_alu_byte ? 0 : mem_alu_wide ? 2 : 1;
    // AAM divides AL alone, and leaves the quotient in AH.
    wire [63:0] div_dividend=adjust_divide ? {56'd0,data_a[7:0]} : mem_alu_byte ? {48'd0,data_a[15:0]} : mem_alu_wide ?
                               {data_b,data_a} : {32'd0,data_b[15:0],data_a[15:0]};
    wire div_done, div_fault;
    wire [31:0] div_quotient, div_remainder;
    pcp5_divide divider(.clk,.reset,.start(phase==DIV_START && operands_ready),.signed_op(div_signed),
                        .width(div_width),.dividend(div_dividend),.divisor(saved),.busy(),
                        .done(div_done),.fault(div_fault),.quotient(div_quotient),.remainder(div_remainder));
    logic [2:0] mem_alu_dest, mem_alu_op;
    logic run_alu;
    wire [2:0] selected_alu=phase==ALU_EXEC ? mem_alu_op : alu_op;
    logic [31:0] mem_alu_operand;
    // A register bit index selects a signed word/dword displacement plus a bit in that element.
    wire [31:0] bit_displacement=mem_alu_wide ? {{3{mem_alu_operand[31]}},mem_alu_operand[31:5],2'b0} :
                                                {{19{mem_alu_operand[15]}},mem_alu_operand[15:4],1'b0};
    wire [4:0] element_bit=mem_alu_operand[4:0] & {mem_alu_wide,4'hf};
    wire [1:0] mem_alu_default_seg=((addr_rm==2 || addr_rm==3 || (addr_rm==6 && !direct16)) ? 2'd2 : 2'd3);
    logic mem_ea32, mem_no_base, mem_has_index, mem_checked, mem_store;
    logic [2:0] mem_base_reg, mem_index_reg, mem_segment_id;
    logic [1:0] mem_scale;
    logic [31:0] mem_disp32;
    logic desc_write_gpr;
    logic [2:0] desc_dest;
    // POP [ESP+...] addresses its destination using the incremented ESP.
    wire [31:0] operand_base=mem_ea32 && group_pop_mem && mem_base_reg==4 ? stack_cursor : data_a;
    // A 16-bit address is the same sum, with no scale, modulo 64 KiB.
    wire [31:0] operand_sum=(mem_no_base ? 32'd0 : operand_base) +
                            (mem_has_index ? (data_b << mem_scale) : 32'd0) + mem_disp32;
    wire [31:0] operand_offset={mem_ea32 ? operand_sum[31:16] : 16'd0,operand_sum[15:0]};
    logic [31:0] first_ea_offset;
    // A table load checks its base's span before it reads the limit.
    wire table_access=phase==TABLE_PROBE || table_pair;
    wire first_ea_access=table_access || phase==MEM_READ || (far_pair && !pair_beat) ||
                         (phase==MOV_MEM && !exchange_memory);
    // One adder steps the first operand's offset: on to a table's base, or
    // to an x87 image's next field.
    wire [31:0] ea_stepped=first_ea_offset+32'((table_pair && !pair_beat) || phase==TABLE_PROBE ? 8'sd2 : x87_advance);
    wire [31:0] table_base_offset=mem_ea32 || !mem_store ? ea_stepped : {16'd0,ea_stepped[15:0]};
    wire [2:0] selected_segment=has_seg ? seg_id : mov_moffs ? 3'd3 :
                              ea32 ? (!no_base32 && (ea_base_reg==4 || ea_base_reg==5) ? 3'd2 : 3'd3) :
                                     {1'b0,mem_alu_default_seg};
    wire [2:0] staged_segment=string_transfer ? string_segment : (lods || xlat) && !has_seg ? 3'd3 : selected_segment;
    wire checked_string=pm && (phase==MOVS_READ || string_destination);
    logic seg_valid;
    logic [15:0] access_ar;
    logic [31:0] access_limit, access_base;
    // The stack checks ask SS through the operand's span check. Their phases
    // check no other segment.
    wire stack_check_phase=(phase inside {RUN,PUSH_ALL,POP_ALL_READ,PUSH_STACK,NEAR_TRANSFER,POP_MEM_READ,FRAME_SP}) ||
                           protected_call_write || protected_return_read || (ret_pop && frame_step==2'd0);
    wire [2:0] access_seg = stack_check_phase ? 3'd2 : string_destination ? 3'd0 : mem_segment_id;
    wire cold_read_es = handoff_next || handoff || !scalar_owner;
    wire [1:0] cold_rslot = cold_read_es ? 2'd0 : {access_seg[2], access_seg[0]};
    assign cold_rbase = cold_base_from_ram[cold_rslot] ? cold_base_ram[cold_rslot] : 32'd0;
    wire [47:0] cold_rattr = cold_zero[cold_rslot] ? 48'd0 :
                             cold_attr_from_ram[cold_rslot] ? cold_attr_ram[cold_rslot] : {16'h0093, 32'h0000_ffff};
    wire cold_rvalid = (cold_rslot == 2'd0) ? es_valid : (cold_rslot == 2'd2) ? fs_valid : gs_valid;
    always_comb begin
        case (access_seg)
            3'd1: {seg_valid,access_ar,access_limit,access_base}={1'b1,cs_ar,cs_limit,cs_base};
            3'd2: {seg_valid,access_ar,access_limit,access_base}={ss_valid,ss_ar,ss_limit,ss_base};
            3'd0, 3'd4, 3'd5: {seg_valid,access_ar,access_limit,access_base}={cold_rvalid,cold_rattr,cold_rbase};
            default: {seg_valid,access_ar,access_limit,access_base}={ds_valid,ds_ar,ds_limit,ds_base};
        endcase
    end
    assign scalar_x87_active=x87_exec;
    assign scalar_x87.opcode=scalar_x87_opcode;
    assign scalar_x87.modrm=scalar_x87_modrm;
    assign scalar_x87.selector=selector_value(mem_segment_id);
    assign scalar_x87.offset=first_ea_offset;
    assign scalar_x87.ip=ip;
    assign scalar_x87.step=x87_kind;
    assign scalar_x87.real_layout=x87_real;
    assign scalar_x87_base=access_base;
    // This fault gates the fast engine's memory request, and the unit decodes
    // the span late. The room under the limit comes from registers, so the
    // span meets only a seven-bit compare.
    wire [33:0] x87_room={2'b0,access_limit}-{2'b0,first_ea_offset};
    wire x87_room_short=!x87_room[33] && x87_room[32:7]==0;
    // An empty span ends one byte before the offset, modulo 2^33.
    wire x87_empty_past=first_ea_offset==0 || (x87_room[33] && x87_room!=34'h3_ffff_ffff);
    function automatic logic x87_past(input logic [6:0] span);
        logic [6:0] last;
        last=span-7'd1;
        x87_past=span==0 ? x87_empty_past : x87_room[33] || (x87_room_short && last>x87_room[6:0]);
    endfunction
    // A stepped instruction checks its whole image, as one run of bytes,
    // before the first transfer, so a fault leaves memory and the x87 state
    // as they were. The later steps then lie under the limit and pass their
    // own narrower checks.
    // FRSTOR's first probe checks the rest of the image from where it reads.
    wire x87_whole_check=x87_stepped && x87_step==0 && (x87_probe==0 || (x87_probe==2'd1 && x87_registers));
    wire [6:0] x87_check_span=x87_probe==0 ? x87_image_span : x87_large ? 7'd84 : 7'd82;
    wire [31:0] x87_advanced=ea_stepped;
    // A fault in a register FNSAVE stores after the first.
    wire x87_fault_unwinds=x87_stepped && x87_registers && !x87_restore && x87_step>4'd7 && x87_step!=4'd15;
    // A page fault in the operand of an x87 instruction, which the unit
    // has not issued: it issues with the last transfer that succeeds. The
    // fault is the sequencer's, by the route its own operands take.
    wire x87_memory_fault=scalar_x87_active && scalar_x87_memory && mem_ready && mem_fault;
    assign scalar_x87_limit_fault=scalar_x87_active && scalar_x87_memory &&
                                 (x87_whole_check ? x87_past(x87_check_span) :
                                  scalar_x87_tword ? x87_past(7'd10) : x87_past(scalar_x87_span));
    // The selector's address wraps at the address size after the offset field.
    // CMPXCHG8B's quadword does not wrap at 64 KiB.
    wire [31:0] far_selector_offset=mem_ea32 || exchange_compare ? mem_disp32 : {16'd0,mem_disp32[15:0]};
    // One adder forms every pending address: the segment base and the
    // offset the phase names.
    wire [31:0] operand_next=alu_sum[31:0];
    logic [31:0] pending_offset;
    always_comb case (phase)
        MEM_PAIR: pending_offset=table_pair ? table_base_offset : far_selector_offset;
        EA_CALC: pending_offset=ek_xlat ? first_ea_offset :
                                ek_ptr ? (mem_ea32 ? operand_next : {16'd0,operand_next[15:0]}) :
                                operand_offset;
        // A pair's second half, and CMPXCHG8B's store back at the first.
        MOV_MEM: pending_offset=far_selector_offset;
        ALU_EXEC: pending_offset=pair_second ? first_ea_offset : far_selector_offset;
        default: pending_offset=operand_offset;
    endcase
    wire [31:0] mem_add = (mem_sum ? mem_base : access_base) + (mem_sum ? mem_offset : pending_offset);
    assign mem_addr = mem_sum ? mem_add : mem_direct;
    // BOUND checks each bound as it reads it. CMPXCHG8B's quadword is one
    // operand: its end is checked with the first half read, before any page
    // is asked for, and its start with the second.
    wire pair_high=pair_second!=(exchange_compare && pair_operand);
    wire string_phase=phase inside {MOVS_READ,MOVS_WRITE,STRING_READ_DST,INS_PORT};
    // One span check serves every segment limit: an operand's, a string
    // element's, a stack slot's and a table base's.
    // The offset is the stack slot's on a stack check phase: the sequencer selects it below.
    wire [31:0] operand_checked_offset=
                               (far_pair && pair_beat) || pair_high ? far_selector_offset :
                               string_phase ? string_offset :
                               (ptr_pair && pair_beat) ? (mem_ea32 ? mem_disp32 : {16'd0,mem_disp32[15:0]}) :
                               phase==TABLE_PROBE ? table_base_offset : first_ea_offset;
    // An unchecked 32-bit string element is limited as an expand-up segment.
    // A stack's expand-down bit counts whatever its type.
    wire expand_down=access_ar[2] && (stack_check_phase || (!access_ar[3] && !(string_phase && !checked_string)));
    // A flat 4 GiB segment on the Pentium permits operand bytes to wrap at 4 GiB.
    wire flat_wrap=access_limit==32'hffffffff &&
                   (checked_string ? access_base==0 :
                                     first_ea_access && bit_memory_active && access_base==0);
    wire checked_write=checked_string ? phase==MOVS_WRITE : mem_store;
    wire selector_word=(ptr_pair && !pair_beat) || (far_pair && pair_beat);
    logic span_permits, segment_permits;
    // A segment's cached type is asked in every mode. Real-mode CS is the
    // exception: whatever type it keeps, it reads and writes as data.
    wire segment_type_permits=seg_valid && ((!cr0[0] && mem_segment_id==1) ||
                                           (checked_write ? !access_ar[3] && access_ar[1] : !access_ar[3] || access_ar[1]));
    // What follows the operand: its ModR/M, SIB and displacement take at
    // most five bytes after the two of the opcode and ModR/M.
    logic [31:0] following_imm;
    logic [4:0] memory_bit_imm;
    always_comb case (modrm_extra)
        0: begin following_imm=bytes[47:16]; memory_bit_imm=operand_encoding[20:16]; end
        1: begin following_imm=bytes[55:24]; memory_bit_imm=operand_encoding[28:24]; end
        2: begin following_imm=bytes[63:32]; memory_bit_imm=operand_encoding[36:32]; end
        3: begin following_imm=bytes[71:40]; memory_bit_imm=operand_encoding[44:40]; end
        4: begin following_imm=bytes[79:48]; memory_bit_imm=operand_encoding[52:48]; end
        default: begin following_imm=bytes[87:56]; memory_bit_imm=operand_encoding[60:56]; end
    endcase
    wire flag_wide=(phase==ALU_EXEC || phase==STRING_COMPARE) ? mem_alu_wide : wide;
    logic [1:0] mul_size; // 0 = byte, 1 = word, 2 = dword
    logic mul_signed, mul_implicit, mul_adjust;
    logic [2:0] mul_dest;
    logic [31:0] mul_lo, mul_term, mul_left, mul_right;
    // Registered operands feed one hard multiplier, signed or not, with a
    // registered product.
    logic [63:0] mul_product;
    wire mul_has_high=mul_implicit && mul_size!=0;
    function automatic logic [31:0] mul_operand(input logic [31:0] v,
                                                input logic [1:0] size, input logic sign_extend);
        case (size)
            0: return {{24{sign_extend && v[7]}},v[7:0]};
            1: return {{16{sign_extend && v[15]}},v[15:0]};
            default: return v;
        endcase
    endfunction
    wire [31:0] mul_x=mul_operand(mul_lo,mul_size,mul_signed);
    wire [31:0] mul_y=mul_operand(mul_term,mul_size,mul_signed);
    logic mul_overflow;
    always_comb begin
        // The high half must equal sign extension (IMUL) or zero (MUL).
        case (mul_size)
            0: mul_overflow=mul_product[15:8]!={8{mul_signed && mul_product[7]}};
            1: mul_overflow=mul_product[31:16]!={16{mul_signed && mul_product[15]}};
            default: mul_overflow=mul_product[63:32]!={32{mul_signed && mul_product[31]}};
        endcase
    end


    wire string_port=phase==INS_PORT || phase==OUTS_PORT;
    wire direct_io_privilege = !cr0[0] || current_cpl<=eflags[13:12];
    // Below IOPL, and at any IOPL in a virtual 8086 task, the TSS's I/O
    // permission bitmap admits a port access: every bit of its bytes clear.
    // The grant lasts for the instruction it was read for.
    wire port_instruction=op inside {8'he4,8'he5,8'he6,8'he7,8'hec,8'hed,8'hee,8'hef};
    wire io_map_needed=cr0[0] && (vm || current_cpl>eflags[13:12]);
    logic io_granted;
    logic [15:0] io_map_base, io_map_port;
    logic [1:0] io_map_size;
    wire [31:0] io_map_offset={16'd0,io_map_base}+{19'd0,io_map_port[15:3]};
    // The bitmap's second byte is past the limit. The offset has 17 bits.
    wire io_map_outside=io_map_offset>=tr_limit;
    wire [3:0] io_map_ports=io_map_size==0 ? 4'b0001 : io_map_size==1 ? 4'b0011 : 4'b1111;
    wire io_map_denied=((mem_rdata[15:0]>>io_map_port[2:0]) & {12'd0,io_map_ports})!=0;
    // In a virtual 8086 task below IOPL 3 the instructions that read or change
    // IF, and INT n and IRET, belong to the monitor, as every privileged
    // instruction does at any IOPL.
    wire v86_sensitive=vm && eflags[13:12]!=3 && (op inside {8'h9c,8'h9d,8'hcd,8'hcf,8'hfa,8'hfb});
    wire v86_privileged=vm && (op==8'hf4 || (op==8'h0f && (mr==8'h06 || mr==8'h08 || mr==8'h09 || mr[7:2]==6'h08 ||
                         mr==8'h30 || mr==8'h32 || (mr==8'h01 && (after_mr[5:3] inside {3'd2,3'd3,3'd6,3'd7})))));
    // The opcodes a Pentium does not define raise #UD in every mode. The
    // one-byte map's ModRM follows the opcode, and the 0F map's the second
    // opcode byte. undefined_bytes counts the bytes that decide.
    wire [2:0] map_field=mr[5:3], late_field=after_mr[5:3];
    wire map_register=mr[7:6]==3, late_register=after_mr[7:6]==3;
    wire undefined_one=
        ((op==8'h62 || op==8'h8d || op==8'hc4 || op==8'hc5) && map_register) ||
        (op==8'h8c && map_field>=6) || (op==8'h8e && (map_field==1 || map_field>=6)) ||
        ((op==8'h8f || op==8'hc6 || op==8'hc7) && map_field!=0) ||
        (op==8'hfe && map_field>=2) || (op==8'hff && (map_field==7 || (map_register && (map_field==3 || map_field==5)))) ||
        (op==8'hd9 && (map_register ? (mr inside {[8'hd1:8'hd7],8'he2,8'he3,8'he6,8'he7,8'hef}) : map_field==1)) ||
        (op==8'hda && map_register && mr!=8'he9) ||
        (op==8'hdb && (map_register ? !(mr inside {[8'he0:8'he4]}) : (map_field inside {3'd1,3'd4,3'd6}))) ||
        (op==8'hdd && (map_register ? map_field>=6 : (map_field==1 || map_field==5))) ||
        (op==8'hde && map_register && map_field==3 && mr!=8'hd9) ||
        (op==8'hdf && (map_register ? (map_field>=5 || (map_field==4 && mr!=8'he0)) : map_field==1));
    wire defined_two=mr<=8'h03 || (mr inside {8'h06,8'h08,8'h09,8'h0d,8'h30,8'h31,8'h32,8'h38,8'h3a,8'hc0,8'hc1,8'hc7}) ||
                     mr[7:2]==6'h08 || mr[7:5]==3'b100 ||
                     (mr[7:4]==4'ha && !(mr inside {8'ha6,8'ha7,8'hae})) || (mr[7:4]==4'hb && mr!=8'hb8 && mr!=8'hb9) ||
                     mr[7:3]==5'b11001;
    wire undefined_late=op==8'h0f &&
        ((mr==8'h00 && late_field>=6) ||
         (mr==8'h01 && (late_field==5 || (late_register && (late_field inside {3'd0,3'd1,3'd2,3'd3,3'd7})))) ||
         ((mr==8'h20 || mr==8'h22) && (late_field inside {3'd1,3'd5,3'd6,3'd7})) ||
         ((mr==8'hb2 || mr==8'hb4 || mr==8'hb5) && late_register) ||
         (mr==8'hba && !late_field[2]) ||
         (mr==8'hc7 && (late_field!=1 || late_register)) ||
         // LOCK belongs to a destination in memory.
         (lock_prefix && exchange && late_register));
    // Real mode and a virtual 8086 task do not recognize the selector instructions.
    wire undefined_real=(!cr0[0] || vm) && (op==8'h63 || (op==8'h0f && (mr==8'h00 || mr==8'h02 || mr==8'h03)));
    wire lockable=memory_bit_write || memory_exchange || cmpxchg8b;
    wire undefined_lock=lock_prefix && (bound || hint);
    wire undefined_opcode=undefined_one || (op==8'h0f && !defined_two) || undefined_late || undefined_real || undefined_lock;
    wire [2:0] undefined_bytes=undefined_late ? 3'd3 : 3'd2;
    // Privileged instructions fault before register or memory side effects.
    wire user_privileged=cr0[0] && current_cpl!=0 && (vm ? v86_sensitive || v86_privileged :
         (table_load || (current_cpl==3 && (op==8'hf4 || ((op==8'hfa || op==8'hfb) && !direct_io_privilege) ||
          (op==8'h0f && (mr==8'h06 || mr==8'h08 || mr==8'h09 ||
           ((mr[7:2]==6'h08) && after_mr[7:6]==3 && (mr[0] || (after_mr[5:3] inside {3'd0,3'd2,3'd3,3'd4}))) ||
           (mr==8'h00 && (after_mr[5:3] inside {3'd2,3'd3})) ||
           (mr==8'h01 && (after_mr[5:3]==6 || (after_mr[5:3]==7 && after_mr[7:6]!=3)))))))));
    assign io_port=string_port ? data_a[15:0] : op[3] ? data_b[15:0] : {8'd0,mr};
    assign io_size=string_port ? (mem_alu_byte ? 2'd0 : mem_alu_wide ? 2'd2 : 2'd1) :
                             !op[0] ? 2'd0 : wide ? 2'd2 : 2'd1;
    assign io_wdata=phase==OUTS_PORT ? saved : data_a;
    // Indices depend only on decode/state; RAM data and I/O responses must
    // never form a combinational loop back through the register-file addresses.
    always_comb begin
        reg_a=0; reg_b=0; needs_gpr=1;
        case (phase)
            EA_CALC: if (ea_kind!=EK_XLAT) begin
                case (mem_alu_rm)
                    0,1,7: reg_a=3; // BX
                    2,3,6: reg_a=5; // BP, unused for direct disp16
                    4: reg_a=6; // SI
                    default: reg_a=7; // DI
                endcase
                reg_b=mem_alu_rm[0] ? 7 : 6;
                if (mem_ea32) begin reg_a=mem_base_reg; reg_b=mem_index_reg; end
            end
            ALU_EXEC,MOV_MEM,XCHG_WRITE: begin
                reg_a=phase==MOV_MEM && group_pop_mem ? 4 : mem_alu_byte ? {1'b0,mem_alu_dest[1:0]} : mem_alu_dest;
                // CMPXCHG8B's source: EBX for the low half, then ECX.
                if (pair_operand) reg_b=phase==MOV_MEM ? 3'd1 : 3'd3;
            end
            WRITE_GPR: case (wb_kind)
                WB_LEA,WB_POP: reg_a=segment;
                WB_EXT: reg_a=mem_alu_dest;
                WB_DIV_REM: reg_a=2;
                WB_FRAME_BP: reg_a=5;
                WB_PUSH_ALL_SP,WB_RET_NEAR: reg_a=4;
                WB_ROTATE: reg_a=mem_alu_byte ? {1'b0,mem_alu_dest[1:0]} : mem_alu_dest;
                default: ;
            endcase
            MUL_WRITE_LOW: reg_a=mul_dest;
            MUL_WRITE_HIGH: reg_a=2;
            PUSH_ALL,POP_ALL_WRITE: reg_a=all_reg;
            // The nested task/gate engines own their raw read port, including
            // changes of save index while the outer sequencer stays in place.
            TASK_IMAGE: begin reg_a=task_save_reg; needs_gpr=0; end
            PM_EVENT: begin reg_a=4; needs_gpr=0; end
            NEAR_TRANSFER: begin reg_a=4; needs_gpr=branch_call; end
            IRQ_STACK,PUSH_STACK,INT_VECTOR: reg_a=4;
            PUSH_FRAME: if (call_push && frame_step==2'd1) reg_a=4;
            POP_FRAME: if ((iret_pop && frame_step==2'd2) || (ret_pop && frame_step==2'd1)) reg_a=4;
            MOVS_WRITE,STRING_READ_DST,STRING_COMPARE: reg_b=7;
            MOVS_READ,MOVS_INDEX: reg_b=6;
            STRING_COUNT,DOUBLE_COUNT: reg_a=1;
            LODS_LOAD: reg_a=0;
            INS_PORT,OUTS_PORT: begin reg_a=2; reg_b=7; end
            IO_MAP_PORT: reg_a=2;
            DIV_START: reg_b=2;
            MEM_PAIR: if (ptr_pair && pair_beat) reg_a=mem_alu_dest;
            DESC_PROBE: reg_a=mem_alu_dest;
            FRAME_SP,POP_MEM_READ: reg_a=4;
            RUN: begin reg_a=packet_header.read_a; reg_b=packet_header.read_b; end
            default: needs_gpr=0;
        endcase
    end

    always_comb begin
        write_reg=0; write_merge=0; write_data=0; reg_we=0;
        write_value=0; write_byte=0; write_high=0; write_wide=0;
        flags=eflags; flag_we=0; length=1 + 5'(prefix_count); supported=1;
        io_valid=0; io_write=0;
        mem_valid=0; mem_write=0; mem_be=4'b0011; mem_sum=0; mem_direct=0; mem_base=0; mem_offset=0; mem_wdata=0;
        stack_bus_offset=0;
        wanted_selector=0; wanted_segment=0; wanted_target=0;
        load_segment=0; write_cr0=0; write_debug=0; far_jump=0; stack_pop=0;
        n_ip=ip; branch_target=ip; relative_taken=0; relative_sized=1; byte_mode=0; high=0; set_logic=0; compare=0; lhs=0; rhs=0;
        pop_segment=0; add_flags=0; keep_carry=0; carry_in=0; alu_sum=0; write_result=0; shift_amount=0; shift_sign=0; rotate_fill=0; loop_taken=0; shift_input=0;
        mul_left=0; mul_right=0; run_alu=0; run_shift=0;
        result=0; operand_mask=wide ? 32'hffffffff : 32'hffff;
        alu_less=0; alu_zero=0;
        // Output strobes are suppressed below unless the complete instruction
        // is present. Multi-cycle accesses retain their registered operands.
        case (phase)
        RESET_DX: begin reg_we=1; write_reg=2; write_merge=0; write_data=P5_SIGNATURE; end
        CPUID_WRITE: begin
            reg_we=1; write_reg={1'b0,cpuid_register};
            if (!cpuid_signature) begin
                case (cpuid_register)
                    0: begin write_merge=0; write_data=1; end
                    1: begin write_merge=0; write_data=32'h6c65746e; end // ECX "ntel"
                    2: begin write_merge=0; write_data=32'h49656e69; end // EDX "ineI"
                    3: begin write_merge=0; write_data=32'h756e6547; end // EBX "Genu"
                endcase
            end else begin
                case (cpuid_register)
                    0: begin write_merge=0; write_data=P5_SIGNATURE; end
                    2: begin write_merge=0; write_data=32'h00000009; end // FPU and PSE
                    default: begin write_merge=0; write_data=0; end
                endcase
            end
        end
        RUN: begin
            logic short_cc_taken, short_relative, direct_near;
            logic [31:0] relative_delta;
            logic [4:0] relative_size;
            if (cpuid) length=length+1;
            else if (sequencer_x87) begin
                if (op!=8'h9b) length=length+1+5'(modrm_extra);
            end else if (table_memory) length=length+2+5'(modrm_extra);
            else if (memory_bit) length=length+2+5'(modrm_extra)+5'(bit_imm);
            else if (descriptor_probe) length=length+2+(probe_operand ? 5'(modrm_extra) : 5'd0);
            else if (invlpg) length=length+2+5'(modrm_extra);
            else if (table_selector) begin
                length=length+2+5'(modrm_extra);
                rhs={16'd0,after_mr[3] ? tr_sel : ldt_sel};
            end
            else if (arpl) begin
                length=length+1+(arpl_memory ? 5'(modrm_extra) : 5'd0);
                if (!arpl_memory) begin
                    flag_we=1; flags[6]=data_a[1:0]<data_b[1:0]; flags[16]=0;
                    reg_we=flags[6]; write_reg=reg_a; write_merge=0; write_data={data_a[31:2],data_b[1:0]};
                end
            end
            else if (memory_double) begin
                length=length+2+5'(modrm_extra)+5'(!mr[0]);
                if (!mr[0] && memory_bit_imm==0 && eflags[16]) begin flag_we=1; flags[16]=0; end
            end
            else if (bit_register) begin
                length=length+(bit_imm ? 3 : 2);
                flag_we=1; flags[0]=data_a[bit_index];
                reg_we=bit_action!=0; write_reg=reg_a; write_merge=0; write_data=data_a;
                write_data[bit_index]=bit_action==1 || (bit_action==3 && !data_a[bit_index]);
            end else if (machine_status) begin
                length=length+2+(msw_memory ? 5'(modrm_extra) : 0);
                if (!msw_memory && !bytes[20]) begin
                    reg_we=1; write_reg=reg_a; write_merge=1; write_value=cr0; write_byte=0; write_high=0; write_wide=wide;
                end
            end else if (lea) begin
                supported=mr[7:6]!=3; length=length+1+5'(modrm_extra);
            end else if (setcc) begin
                byte_mode=1; length=length+2+5'(modrm_extra);
                rhs={31'd0,condition(mr[3:0],eflags)};
                if (register_setcc) begin
                    reg_we=1; write_reg=reg_a; write_merge=1; write_value=rhs; write_byte=1; write_high=addr_rm[2]; write_wide=0;
                end
            end else if (memory_stack) begin
                supported=checked_stack_mem || !code32; length=length+1+5'(modrm_extra);
            end else if (memory_xchg) begin
                supported=pm || !code32; byte_mode=!op[0]; length=length+1+5'(modrm_extra);
                rhs=source(data_b,byte_mode,field[2],wide);
            end else if (xchg) begin
                supported=xchg_acc || mr[7:6]==3; byte_mode=op==8'h86; length=length+5'(!xchg_acc);
                reg_we=reg_a!=reg_b || (byte_mode && rm[2]!=field[2]); write_reg=reg_a;
                if (byte_mode && reg_a==reg_b && rm[2]!=field[2])
                    begin write_merge=0; write_data={data_a[31:16],data_a[7:0],data_a[15:8]}; end
                else begin write_merge=1; write_value=source(data_b,byte_mode,field[2],wide); write_byte=byte_mode; write_high=rm[2]; write_wide=wide; end
            end else if (near_ret) begin
                supported=pm || !code32;
                length=length+(op[0] ? 0 : 2);
            end else if (pointer_load) begin
                supported=(!code32 || checked_pointer) && addr_mr[7:6]!=3;
                length=length+(ext_ptr ? 2 : 1)+5'(modrm_extra);
            end else if (stack_frame) begin
                supported=protected_leave || protected_enter || (!code32 && !pm && (op[0] || bytes[28:24]==0));
                length=length+(op[0] ? 0 : 3);
                mem_valid=1; mem_write=!op[0]; mem_be=wide ? 15 : 3;
                stack_bus_offset=stack_offset(op[0] ? data_a : frame_slot);
                mem_sum=1; mem_base=ss_base; mem_offset=stack_bus_offset; mem_wdata=data_a;
            end else if (bit_scan) begin
                length=length+2+5'(modrm_extra);
            end else if (ext_move) begin
                supported=pm || !code32; byte_mode=!mr[0];
                length=length+2+5'(modrm_extra);
                if (addr_mr[7:6]==3) begin
                    reg_we=1; write_reg=reg_a;
                    write_merge=1; write_value=extended_operand(source(data_b,byte_mode,addr_rm[2],0),byte_mode,mr[3]); write_byte=0; write_high=0; write_wide=wide;
                end
            end else if (seg_stack) begin
                supported=pm || !code32;
                length=length+5'(ext_seg_stack); pop_segment=ext_seg_stack ? mr[0] : op[0];
                // A widened selector stack slot advances SP by four. The
                // Pentium oracle transfers only the low word for PUSH and POP.
                write_merge=0; write_data=stack_pointer(data_a,stack_step_sum);
                mem_valid=1; mem_write=!pop_segment;
                stack_bus_offset=stack_offset(pop_segment ? data_a : write_data);
                mem_sum=1; mem_base=ss_base; mem_offset=stack_bus_offset;
                mem_wdata={16'd0,selector_value(stack_segment)}; reg_we=!pm || !pop_segment; write_reg=4;
                wanted_segment=stack_segment; wanted_selector=mem_rdata[15:0]; load_segment=pop_segment;
            end else if (string_transfer) begin
                supported=pm || !code32;
                byte_mode=!string_op[0];
            end else if (near_branch) begin
                supported=checked_near || (!code32 && !pm); length=length+1+5'(modrm_extra);
            end else if (far_mem) begin
                supported=protected_far_operand || (!code32 && !pm);
                length=length+1+5'(modrm_extra);
            end else if (staged_mov) begin
                byte_mode=!op[0] && !selector_memory;
                length=length+(mov_moffs ? (ea32 ? 5'd4 : 5'd2) : 5'd1+5'(modrm_extra));
                rhs=store_selector ? {16'd0,selector_value(field)} : source(data_a,byte_mode,!mov_moffs && field[2],wide);
                if (selector_memory) supported=field<=5 && (!load_selector_mem || field!=1);
                if (mov_imm) begin
                    supported=field==0;
                    length=length+(byte_mode ? 1 : wide ? 4 : 2); rhs=following_imm;
                end
            end else if (memory_alu) begin
                // First capture the non-memory operand. Base and index get
                // both architectural read ports in the next cycle.
                supported=checked_alu || (!code32 && (!(group_incdec || alu_store || unary_group) || !pm)); byte_mode=!op[0];
                length=length+1+5'(modrm_extra);
                if (unary_group) rhs=0;
                else if (group_incdec) rhs=1;
                else if (imm_test || alu_group) begin
                    length=length+(byte_mode || op==8'h83 ? 1 : wide ? 4 : 2);
                    rhs=op==8'h83 ? {{24{following_imm[7]}},following_imm[7:0]} : following_imm;
                end else rhs=source(data_a,byte_mode,field[2],wide);
            end else if (divide) begin
                supported=pm || !code32;
                byte_mode=!op[0];
                length=length+1+(mr[7:6]==3 ? 5'd0 : 5'(modrm_extra));
            end else if (multiply) begin
                byte_mode=op==8'hf6;
                supported=addr_mr[7:6]==3 || multiply_memory;
                length=length+(imul_two ? 2 : 1);
                mul_left=data_a;
                mul_right=source(data_b,byte_mode,addr_rm[2],wide);
                if (addr_mr[7:6]!=3) length=length+5'(modrm_extra);
                if (multiply_imm) begin
                    length=length+(op==8'h6b ? 1 : wide ? 4 : 2);
                    mul_left=addr_mr[7:6]==3 ? bytes[47:16] : following_imm;
                    if (op==8'h6b) mul_left={{24{mul_left[7]}},mul_left[7:0]};
                end
            end else if (alu_binary || alu_acc || alu_group) begin
                byte_mode=!op[0];
                operand_mask=byte_mode ? 32'hff : operand_mask;
                high=!alu_acc && (alu_binary && op[1] ? field[2] : rm[2]);
                lhs=source(data_a,byte_mode,high,wide);
                if (alu_binary) begin
                    length=length+1; supported=mr[7:6]==3;
                    rhs=source(data_b,byte_mode,op[1] ? rm[2] : field[2],wide);
                end else if (alu_acc) begin
                    length=length+(byte_mode ? 1 : wide ? 4 : 2);
                    rhs=bytes[39:8]&operand_mask;
                end else begin
                    length=length+1+(op!=8'h81 ? 1 : wide ? 4 : 2);
                    supported=mr[7:6]==3;
                    rhs=(op==8'h83 ? {{24{bytes[23]}},bytes[23:16]} : bytes[47:16]) & operand_mask;
                end
                run_alu=1; reg_we=alu_op!=7; write_reg=reg_a;
            end else if (op>=8'hb0 && op<=8'hbf) begin
                byte_mode=!op[3];

                write_reg=reg_a; reg_we=1;
                length=length+(byte_mode ? 1 : wide ? 4 : 2);
                write_merge=1; write_value=bytes[39:8]; write_byte=byte_mode; write_high=op[2]; write_wide=wide;
            end else if (op>=8'h70 && op<=8'h7f) begin
                length=length+1;
            end else if ((op>=8'h40 && op<=8'h4f) || group_incdec) begin
                if (group_incdec) length=length+1;
                byte_mode=group_incdec && !op[0]; high=byte_mode && rm[2];
                write_reg=reg_a; reg_we=1; set_logic=1; keep_carry=1;
                lhs=source(data_a,byte_mode,high,wide); rhs=1; compare=group_incdec ? field[0] : op[3]; add_flags=!compare;
                write_result=1; write_merge=1; write_byte=byte_mode; write_high=high; write_wide=wide;
            end else if (register_stack && (pm || !code32)) begin
                length=length+5'(group_push || group_pop);
                write_reg=4; reg_we=1;
                stack_pop=op[7:4]==4'h5 ? op[3] : group_pop; mem_valid=1; mem_write=!stack_pop;
                mem_be=wide ? 15 : 3; mem_wdata=data_a;
                write_merge=0; write_data=stack_pointer(data_b,stack_step_sum);
                stack_bus_offset=stack_offset(stack_pop ? data_b : write_data);
                mem_sum=1; mem_base=ss_base; mem_offset=stack_bus_offset;
            end else case (op)
                8'hd4,8'hd5: length=length+1; // AAM and AAD with their immediate radix.
                8'hd6: begin reg_we=1; write_merge=0; write_data={data_a[31:8],{8{eflags[0]}}}; end // SALC
                8'h37,8'h3f: begin // AAA / AAS
                    reg_we=1; flag_we=1;
                    flags[4]=data_a[3:0]>9 || eflags[4]; flags[0]=flags[4];
                    write_merge=0; write_data=data_a;
                    if (flags[4]) write_data[15:0]=op[3] ? data_a[15:0]-16'h0106 : data_a[15:0]+16'h0106;
                    write_data[7:4]=0;
                    // The reference convention for the undefined flags.
                    flags[11]=0; flags[7]=0; flags[6]=write_data[3:0]==0; flags[2]=~^write_data[3:0];
                end
                8'hd7: ; // XLAT computes the table offset before the read.
                8'h27,8'h2f: begin // DAA / DAS
                    reg_we=1; flag_we=1;
                    // Both adjustments examine the original AL, AF and CF.
                    flags[4]=data_a[3:0]>9 || eflags[4];
                    write_merge=0;
                    if (flags[4]) write_data[7:0]=op[3] ? data_a[7:0]-8'h06 : data_a[7:0]+8'h06;
                    else write_data[7:0]=data_a[7:0];
                    flags[0]=data_a[7:0]>8'h99 || eflags[0];
                    if (flags[0]) write_data[7:0]=op[3] ? write_data[7:0]-8'h60 : write_data[7:0]+8'h60;
                    else if (op[3] && flags[4]) flags[0]=data_a[7:0]<6;
                    write_data[31:8]=data_a[31:8];
                    flags[2]=~^write_data[7:0]; flags[6]=write_data[7:0]==0; flags[7]=write_data[7];
                end
                8'h98: begin // CBW / CWDE
                    reg_we=1;
                    write_merge=0; write_data=wide ? {{16{data_a[15]}},data_a[15:0]} :
                                      {data_a[31:16],{8{data_a[7]}},data_a[7:0]};
                end
                8'h99: begin // CWD / CDQ
                    reg_we=1; write_reg=2;
                    write_merge=0; write_data=wide ? {32{data_a[31]}} : {data_b[31:16],{16{data_a[15]}}};
                end
                8'h9a,8'hea: begin
                    far_jump=op==8'hea;
                    length=length+(wide ? 6 : 4);
                    wanted_target=wide ? bytes[39:8] : {16'd0,bytes[23:8]};
                    wanted_selector=wide ? bytes[55:40] : bytes[39:24];
                    wanted_segment=1; load_segment=far_jump && pm;
                    if (!pm)
                        supported=far_jump ? wanted_target<=32'hffff : !code32;
                end
                8'h68,8'h6a: begin
                    supported=pm || !code32;
                    length=length+(op==8'h6a ? 1 : wide ? 4 : 2);
                end
                8'hca,8'hcb: begin
                    supported=protected_far_return || (!code32 && !pm);
                    length=length+(op==8'hca ? 2 : 0);
                end
                8'h60,8'h61: supported=pm || !code32;
                8'hcd,8'hcf: begin
                    supported=cr0[0] && !(vm && op==8'hcf) ? protected_irq_enable : !code32;
                    if (op==8'hcd) length=length+1;
                end
                // INT3, and INTO, which traps only with OF set.
                8'hcc,8'hce: supported=cr0[0] ? protected_irq_enable : !code32;
                8'h9c,8'h9d: begin
                    supported=cr0[0] || !code32;
                    mem_valid=1; mem_write=!op[0]; mem_be=wide ? 15 : 3;
                    write_reg=4; reg_we=1;
                    write_merge=0; write_data=stack_pointer(data_a,stack_step_sum);
                    stack_bus_offset=stack_offset(op[0] ? data_a : write_data);
                    mem_sum=1; mem_base=ss_base; mem_offset=stack_bus_offset;
                    mem_wdata=eflags & ~32'h00030000; // RF and VM are cleared in PUSHFD's image.
                    flag_we=op[0];
                    flags[15:0]=(mem_rdata[15:0] & 16'h7fd5) | 16'h0002;
                    if (wide) begin flags[21]=mem_rdata[21]; flags[18]=mem_rdata[18]; flags[16]=0; end // ID and AC
                    if (cr0[0] && current_cpl!=0) flags[13:12]=eflags[13:12];
                    if (cr0[0] && current_cpl>eflags[13:12]) flags[9]=eflags[9];
                end
                8'hf5,8'hf8,8'hf9: begin flags[0]=op==8'hf5 ? !eflags[0] : op[0]; flag_we=1; end
                8'hfa,8'hfb: begin supported=direct_io_privilege; flags[9]=op[0]; flag_we=1; end
                8'hfc,8'hfd: begin flags[10]=op[0]; flag_we=1; end
                8'hac,8'had: begin
                    supported=pm || !code32; byte_mode=!op[0];
                end
                8'h9e: begin // SAHF
                    flag_we=1; flags=(eflags & ~32'hd5) | {24'd0,(data_a[15:8] & 8'hd5)};
                end
                8'h9f: begin // LAHF
                    reg_we=1; write_merge=0; write_data={data_a[31:16],((eflags[7:0]&8'hd5)|8'h02),data_a[7:0]};
                end
                8'he4,8'he5,8'he6,8'he7,8'hec,8'hed,8'hee,8'hef: begin
                    supported=!io_map_needed || io_granted;
                    if (!op[3]) length=length+1;
                    io_valid=1; io_write=op[1];
                    reg_we=!io_write; write_merge=1; write_value=io_rdata; write_byte=!op[0]; write_high=0; write_wide=wide;
                end
                8'h84,8'h85,8'h8d,8'h88,8'h89,8'h8a,8'h8b: begin
                    length=length+1;
                    byte_mode=!op[0]; high=(op[1] ? field[2] : rm[2]);
                    if (mr[7:6]==3) begin

                        write_reg=reg_a; reg_we=1;
                        lhs=source(data_a,byte_mode,high,wide);
                        rhs=source(data_b,byte_mode,(op[1] ? rm[2] : field[2]),wide);
                        if (op==8'h8d) supported=0;
                        if (op==8'h84 || op==8'h85) begin set_logic=1; result=lhs&rhs; reg_we=0; end
                        else result=rhs;
                        write_merge=1; write_value=result; write_byte=byte_mode; write_high=high; write_wide=wide;
                    end else supported=0;
                end
                8'ha8,8'ha9: begin
                    byte_mode=!op[0]; length=length+(byte_mode ? 1 : wide ? 4 : 2); set_logic=1;
                    result=data_a & bytes[39:8];
                end
                8'h8c: begin
                    supported=mr[7:6]==3 && field<=5;
                    length=length+1; reg_we=1; write_reg=reg_a;
                    write_merge=1; write_value={16'd0,selector_value(field)}; write_byte=0; write_high=0; write_wide=wide;
                end
                8'hc6,8'hc7: begin
                    byte_mode=!op[0]; high=rm[2];
                    supported=field==0 && mr[7:6]==3;
                    length=length+1+(byte_mode ? 1 : wide ? 4 : 2);
                    reg_we=1; write_reg=reg_a; write_merge=1; write_value=bytes[47:16]; write_byte=byte_mode; write_high=high; write_wide=wide;
                end
                // 32-bit code in real mode, without an address-size prefix.
                8'ha0,8'ha1,8'ha2,8'ha3: begin length=length+2; supported=0; end
                8'he0,8'he1,8'he2,8'he3: begin
                    length=length+1; reg_we=op!=8'he3; write_reg=1;
                    lhs=data_a; rhs=32'd1; compare=1;
                    write_merge=1; write_result=1; write_byte=0; write_high=0; write_wide=loop_count_wide;
                end
                8'hc0,8'hc1,8'hd0,8'hd1,8'hd2,8'hd3: begin
                    byte_mode=!op[0]; high=rm[2]; operand_mask=byte_mode ? 32'hff : operand_mask;
                    length=length+1+(op[4] ? 0 : 1);
                    supported=mr[7:6]==3 || memory_shift;
                    shift_amount=op[1] ? data_b[4:0] : op[4] ? 5'd1 :
                                 memory_shift ? following_imm[4:0] : bytes[20:16];
                    if (memory_shift) begin length=length+5'(modrm_extra); rhs={27'd0,shift_amount}; end
                    else begin run_shift=!register_rotate; lhs=source(data_a,byte_mode,high,wide); end
                end
                // Group membership itself needs the ModR/M byte, including
                // across a fetch-window boundary.
                8'hf6,8'hf7: begin
                    length=length+1; byte_mode=!op[0];
                    supported=mr[7:6]==3 && (imm_test || unary_group);
                    if (field==2) begin
                        write_reg=reg_a; reg_we=1;
                        write_merge=1; write_value=~source(data_a,byte_mode,rm[2],wide); write_byte=byte_mode; write_high=rm[2]; write_wide=wide;
                    end else if (field==3) begin
                        rhs=source(data_a,byte_mode,rm[2],wide); lhs=0; compare=1; set_logic=1;
                        reg_we=1; write_reg=reg_a; write_result=1; write_merge=1; write_byte=byte_mode; write_high=rm[2]; write_wide=wide;
                    end else if (imm_test) begin
                        set_logic=1;
                        length=length+(byte_mode ? 1 : wide ? 4 : 2);
                        result=source(data_a,byte_mode,rm[2],wide) & bytes[47:16];
                    end
                end
                8'hfe: begin length=length+1; supported=0; end
                8'h62: begin length=length+1+5'(modrm_extra); rhs=source(data_a,1'b0,1'b0,wide); end
                8'h8f,8'hff: begin length=length+1; supported=0; end
                8'h8e: begin
                    supported=mr[7:6]==3 && (field==0 || field==2 || field==3 || field==4 || field==5);
                    length=length+1; load_segment=1;
                    wanted_segment=field; wanted_selector=data_a[15:0];
                end
                8'h0f: begin
                    length=length+2;
                    if (double_shift) begin
                        length=length+5'(!mr[0]);
                        if (!mr[0] && bytes[28:24]==0 && eflags[16]) begin flag_we=1; flags[16]=0; end
                    end else if (mr==8'h06 || mr==8'h08 || mr==8'h09) begin
                        // CLTS, and INVD and WBINVD: the cache holds nothing the DDR lacks for long.
                        length=length-1'b1;
                        supported=current_cpl==0 && !eflags[17];
                    end else if (mr[7:3]==5'b11001) begin // BSWAP
                        length=length-1'b1; reg_we=1; write_reg=reg_a;
                        write_merge=0; write_data=wide ? {data_a[7:0],data_a[15:8],data_a[23:16],data_a[31:24]} : {data_a[31:16],16'd0};
                    end else if (mr[7:4]==8) begin
                        length=length+(wide ? 3 : 1);
                    end else if ((mr==8'h20 || mr==8'h22) && bytes[23:22]==3) begin
                        supported=!cr0[0] || current_cpl==0;
                        if (mr==8'h20) begin
                            write_reg=reg_a; reg_we=1;
                            case (bytes[21:19])
                                0: begin write_merge=0; write_data=cr0; end 2: begin write_merge=0; write_data=cr2; end 3: begin write_merge=0; write_data=cr3; end 4: begin write_merge=0; write_data=cr4; end
                                default: supported=0;
                            endcase
                        end else begin
                            write_cr0=1;
                            case (bytes[21:19])
                                0: ;
                                2,3: ;
                                4: supported=supported && (data_a & ~32'h10)==0;
                                default: supported=0;
                            endcase
                        end
                    end else if ((mr==8'h21 || mr==8'h23) && bytes[23:22]==3) begin
                        // With CR4.DE clear, DR4 and DR5 alias DR6 and DR7.
                        supported=current_cpl==0 && !eflags[17];
                        if (mr==8'h21) begin
                            // DR0..DR3 are read from popped RAM via WRITE_GPR.
                            if (bytes[21]) begin
                                reg_we=1; write_reg=reg_a;
                                write_merge=0; write_data=bytes[19] ? dr7 : dr6;
                            end
                        end else begin
                            // The DOS extender saves and restores disabled
                            // breakpoints. Active breakpoints still need #DB.
                            if (bytes[21] && bytes[19]) supported=supported && (data_a & 32'h000020ff)==0;
                            write_debug=1;
                        end
                    end else if (mr==8'h00 && bytes[23:22]==3 && bytes[21:20]==0) begin
                        // SLDT/STR write the visible selector. A 32-bit register
                        // destination is zero-extended on the Pentium.
                        supported=pm; reg_we=1; write_reg=reg_a;
                        write_merge=1; write_value={16'd0,bytes[19] ? tr_sel : ldt_sel}; write_byte=0; write_high=0; write_wide=wide;
                    end else if (mr==8'h00 && bytes[23:22]==3 && (bytes[21:19] inside {3'd2,3'd3})) begin
                        supported=pm && current_cpl==0;
                        load_segment=1; wanted_selector=data_a[15:0];
                        wanted_segment=bytes[19] ? 7 : 6;
                    end else if (hint) length=length+5'(modrm_extra);
                    else if (exchange || cmpxchg8b) begin
                        byte_mode=!mr[0]; length=length+5'(modrm_extra);
                        rhs=source(data_b,byte_mode,addr_mr[5],wide);
                    end else supported=0;
                end
                8'he8,8'heb,8'he9: begin
                    supported=staged_relative || (!wide && !code32);
                    length=length+(op==8'heb ? 5'd1 : wide ? 5'd4 : 5'd2);
                    if (op==8'he8 && !staged_relative) begin
                        write_reg=4; reg_we=1; mem_valid=1;
                        mem_write=1; stack_bus_offset=stack_offset(stack_step_sum);
                        mem_sum=1; mem_base=ss_base; mem_offset=stack_bus_offset;
                        mem_wdata={16'd0,ip[15:0]+16'(length)};
                        write_merge=0; write_data=stack_pointer(data_a,stack_step_sum);
                    end
                end
                default: supported=0;
            endcase
            if (rep_prefix && length<rep_length) length=rep_length;
            n_ip=advance(ip,{27'd0,length},code32 || ((near_branch || loop_branch) && wide));
            // LOOP decrements CX or ECX. The count becomes zero only if it was one.
            loop_taken=loop_branch && (op==8'he3 ? loop_count==0 :
                       loop_count!=32'd1 && (op==8'he2 || op[0]==eflags[6]));
            // These opcode classes are disjoint. Select the relative offset
            // before the carry chain, keeping each form's IP-width rules. A
            // 16-bit sequential IP wraps before a near Jcc's wide displacement
            // is added, and a 16-bit target uses only its low bits.
            short_cc_taken=op>=8'h70 && op<=8'h7f && condition(op[3:0],eflags);
            short_relative=short_cc_taken || op==8'heb || loop_taken;
            direct_near=op==8'he8 || op==8'he9;
            relative_delta=(short_relative ? {{24{mr[7]}},mr} : 32'd0) |
                           (direct_near ? (wide ? bytes[39:8] : {{16{bytes[23]}},bytes[23:8]}) : 32'd0) |
                           (near_cc_taken ? bytes[47:16] : 32'd0);
            // A relative branch has no ModR/M byte, so its own size, not the
            // general length, starts the target and the limit check on it.
            relative_size=5'(prefix_count)+(near_cc_taken ? (wide ? 5'd6 : 5'd4) :
                                            direct_near ? (wide ? 5'd5 : 5'd3) : 5'd2);
            branch_target=advance(advance(ip,{27'd0,relative_size},code32 || (loop_branch && wide)),
                                  relative_delta,short_cc_taken ? code32 : wide);
            relative_taken=short_relative || direct_near || near_cc_taken;
            relative_sized=relative_size==length;
            if (relative_taken) n_ip=branch_target;
        end
        PUSH_ALL,POP_ALL_READ: begin
            mem_valid=1; mem_write=phase==PUSH_ALL;
            mem_sum=1; mem_base=ss_base; mem_offset=all_offset; mem_be=all_wide ? 15 : 3;
            mem_wdata=data_a; // ESP/SP stays at its original value through all pushes
        end
        POP_ALL_WRITE: begin
            reg_we=1; write_reg=all_reg;
            write_merge=0; write_data=all_is_task ? staged_gpr :
                       all_reg==4 ? stack_pointer(data_a,stack_cursor) :
                       merge(data_a,staged_gpr,0,0,all_wide);
            if (all_is_task) begin
                flag_we=all_reg==0; flags=(task_flags & 32'h003f7fd5) | 32'd2;
            end else begin
                flag_we=all_reg==7 && cr0[0] && eflags[16]; flags[16]=0;
            end
        end
        PUSH_FRAME: begin
            mem_valid=call_push ? target_in_cs : 1'b1;
            mem_write=1; mem_be=(!int_push && pref32) ? 15 : 3; mem_sum=1; mem_base=ss_base;
            if (protected_call_write) begin
                stack_bus_offset=stack_step_sum;
                mem_offset=stack_bus_offset;
                mem_wdata=frame_step==2'd0 ? {16'd0,cs} : pending_ip;
            end else begin
                mem_offset={16'd0,frame_offset};
                if (int_push)
                    mem_wdata=frame_step==2'd0 ? {16'd0,eflags[15:0]} :
                              frame_step==2'd1 ? {16'd0,cs} : {16'd0,pending_ip[15:0]};
                else begin
                    mem_wdata=frame_step==2'd0 ? {16'd0,cs} : pending_ip;
                    if (frame_step==2'd1) begin reg_we=1; write_reg=4; write_merge=0; write_data={data_a[31:16],frame_offset}; end
                end
            end
        end
        POP_FRAME: begin
            mem_valid=1; mem_be=pref32 ? 15 : 3; mem_sum=1; mem_base=ss_base;
            if (protected_return_read) begin
                stack_bus_offset=frame_step==2'd0 ? stack_step_sum : stack_offset(stack_cursor);
                mem_offset=stack_bus_offset;
            end else if (ret_pop) begin
                stack_bus_offset=return_near && stack_addr32 ? stack_cursor : {16'd0,frame_offset};
                mem_offset=stack_bus_offset;
                if (frame_step==2'd1) begin
                    reg_we=target_in_cs; write_reg=4; write_merge=0; write_data={data_a[31:16],stack_step_sum[15:0]};
                end
            end else begin // FM_IRET
                mem_offset={16'd0,frame_offset};
                if (frame_step==2'd2 && (target_in_cs || vm)) begin
                    reg_we=1; write_reg=4; write_merge=0; write_data={data_a[31:16],stack_step_sum[15:0]};
                    flag_we=1; flags={eflags[31:16],(mem_rdata[15:0]&16'h7fd5)|16'h0002};
                    if (pref32) begin flags[21]=mem_rdata[21]; flags[18]=mem_rdata[18]; flags[16]=mem_rdata[16] && cr0[0]; end
                    if (vm) flags[13:12]=eflags[13:12];
                end
            end
        end
        INT_VECTOR: begin
            // Reset IDTR base is zero. The sequencer stops on LIDT before an
            // alternate table can take effect. The three preceding writes are
            // visible to this read if the frame overlaps the vector.
            mem_valid=1; mem_be=15; mem_sum=1; mem_base=idt_base; mem_offset={22'd0,int_vector,2'd0};
            reg_we=1; write_reg=4; write_merge=0; write_data={data_a[31:16],stack_cursor[15:0]};
            flag_we=1; flags=eflags & ~32'h00050300; // AC, RF, IF, TF
        end
        DIV_WAIT: begin
            if (div_done && !div_fault) begin
                reg_we=1; write_reg=0;
                write_merge=0; write_data=mem_alu_byte ? {data_a[31:16],div_remainder[7:0],div_quotient[7:0]} :
                                          merge(data_a,div_quotient,0,0,mem_alu_wide);
                if (adjust_divide) begin
                    write_merge=0; write_data={data_a[31:16],div_quotient[7:0],div_remainder[7:0]};
                    flag_we=1; flags[7]=div_remainder[7]; flags[6]=div_remainder[7:0]==0; flags[2]=~^div_remainder[7:0];
                    flags[11]=0; flags[4]=0; flags[0]=0;
                end
            end
        end
        DOUBLE_COUNT: if (data_a[4:0]==0 && eflags[16]) begin flag_we=1; flags[16]=0; end
        XCHG_WRITE: begin
            reg_we=1; write_reg=reg_a; write_merge=1; write_value=saved; write_byte=mem_alu_byte; write_high=mem_alu_dest[2]; write_wide=mem_alu_wide;
        end
        FRAME_SP: begin
            // ENTER pushes the old BP before checking write access at
            // the allocated SP. The check itself transfers no operand.
            mem_valid=mem_probe; mem_be=pref32 ? 15 : 3;
            stack_bus_offset=stack_offset(stack_cursor);
            mem_sum=1; mem_base=ss_base; mem_offset=stack_bus_offset;
            reg_we=1; write_reg=4; write_merge=0; write_data=stack_pointer(data_a,stack_cursor);
        end
        POP_MEM_READ: begin
            stack_bus_offset=stack_offset(data_a);
            mem_valid=1; mem_sum=1; mem_base=ss_base; mem_offset=stack_bus_offset; mem_be=pref32 ? 15 : 3;
        end
        MEM_READ,MOV_MEM: begin
            mem_valid=1; mem_sum=0; mem_direct=pending_addr;
            mem_be=rk_xlat ? 1 : rk_near ? (pref32 ? 15 : 3) : (mem_alu_byte ? 1 : mem_alu_wide ? 15 : 3);
            if (rk_xlat) begin
                reg_we=1; write_merge=0; write_data={data_a[31:8],mem_rdata[7:0]};
            end else if (phase==MOV_MEM && active_msw) begin
                mem_write=!load_msw; mem_wdata={16'd0,cr0[15:0]};
            end else if (phase==MOV_MEM && exchange_memory) begin
                mem_write=1; mem_wdata=mem_alu_operand; reg_we=1; write_reg=reg_a;
                write_merge=1; write_value=saved; write_byte=mem_alu_byte; write_high=mem_alu_dest[2]; write_wide=mem_alu_wide;
            end else if (phase==MOV_MEM && group_pop_mem) begin
                mem_write=1; mem_wdata=mem_alu_operand; reg_we=1; write_reg=4;
                write_merge=0; write_data=stack_pointer(data_a,stack_cursor);
            end else if (phase==MOV_MEM && read_selector) begin
                load_segment=1; wanted_segment=mem_alu_dest; wanted_selector=mem_rdata[15:0];
            end else if (phase==MOV_MEM) begin
                mem_write=!mem_alu_write; mem_wdata=mem_alu_operand;
                reg_we=mem_alu_write; write_reg=reg_a;
                write_merge=1; write_value=mem_rdata; write_byte=mem_alu_byte; write_high=mem_alu_dest[2]; write_wide=mem_alu_wide;
            end
        end
        ALU_EXEC: begin
            byte_mode=mem_alu_byte; operand_mask=mem_alu_wide ? 32'hffffffff : 32'hffff;
            lhs=mem_alu_reverse ? mem_alu_operand : saved;
            rhs=mem_alu_reverse ? saved : mem_alu_operand;
            // CMPXCHG compares the accumulator with its destination.
            if (exchange_compare) lhs=source(data_a,mem_alu_byte,1'b0,mem_alu_wide);
            high=mem_alu_dest[2]; run_alu=1; reg_we=mem_alu_write; write_reg=reg_a;
            if (mem_rmw) begin
                // Flags and IP commit on the successful write handshake.
                keep_carry=mem_keep_carry; mem_valid=1; mem_write=1; mem_sum=0; mem_direct=pending_addr;
                mem_be=mem_alu_byte ? 1 : mem_alu_wide ? 15 : 3;
            end
        end
        // REP LODS loads the accumulator from each element in turn.
        LODS_LOAD: begin reg_we=1; write_reg=0; write_merge=1; write_value=saved; write_byte=mem_alu_byte; write_high=0; write_wide=mem_alu_wide; end
        MUL_WRITE_LOW: begin
            reg_we=1; write_reg=mul_dest;
            // The implicit byte result is AX, even though the operands are 8-bit.
            write_merge=1; write_value=mul_product[31:0]; write_byte=0; write_high=0; write_wide=mul_size==2;
            flag_we=!mul_has_high; flags[16]=0; flags[0]=mul_overflow; flags[11]=mul_overflow;
        end
        MUL_WRITE_HIGH: begin
            reg_we=1; write_reg=2;
            write_merge=0; write_data=mul_size==2 ? mul_product[63:32] : {data_a[31:16],mul_product[31:16]};
            flag_we=1; flags[16]=0; flags[0]=mul_overflow; flags[11]=mul_overflow;
        end
        PUSH_STACK,NEAR_TRANSFER: begin
            mem_valid=phase==PUSH_STACK || branch_call; mem_write=mem_valid;
            stack_bus_offset=stack_write_offset;
            mem_sum=1; mem_base=ss_base; mem_offset=stack_bus_offset; mem_be=pref32 ? 15 : 3;
            mem_wdata=phase==PUSH_STACK ? saved : pending_ip;
            // A 32-bit CALL whose target exceeds CS can leave the return
            // bytes on the stack, while architectural SP stays at its old value.
            reg_we=mem_valid && (phase==PUSH_STACK || target_in_cs);
            write_reg=4; write_merge=0; write_data=stack_pointer(data_a,stack_write_offset);
            if (cr0[0] && eflags[16] && (phase==PUSH_STACK || target_in_cs)) begin flag_we=1; flags[16]=0; end
        end
        MOVS_READ,MOVS_WRITE,STRING_READ_DST: begin
            mem_valid=1; mem_write=phase==MOVS_WRITE;
            mem_sum=1; mem_base=access_base; mem_offset=string_offset;
            mem_be=mem_alu_byte ? 1 : mem_alu_wide ? 15 : 3;
            mem_wdata=active_string==STR_STOS ? data_a : saved;
            reg_we=mem_write; write_reg=7;
            write_merge=0; write_data=next_index;
        end
        INS_PORT,OUTS_PORT: begin io_valid=1; io_write=phase==OUTS_PORT; end
        STRING_COMPARE: begin
            byte_mode=mem_alu_byte;
            operand_mask=mem_alu_wide ? 32'hffffffff : 32'hffff;
            lhs=source(active_string==STR_CMPS ? mem_disp32 : data_a,byte_mode,0,mem_alu_wide);
            rhs=source(saved,byte_mode,0,mem_alu_wide);
            set_logic=1; compare=1;
            reg_we=1; write_reg=7; write_merge=0; write_data=next_index;
        end
        MOVS_INDEX: begin
            reg_we=1; write_reg=6; write_merge=0; write_data=next_index;
        end
        STRING_COUNT: begin
            write_reg=1; reg_we=1;
            lhs=data_a; rhs=32'd1; compare=1;
            write_merge=1; write_result=1; write_byte=0; write_high=0; write_wide=string_addr32;
        end
        IO_MAP_BASE: begin mem_valid=1; mem_sum=1; mem_base=tr_base; mem_offset=32'h66; end
        IO_MAP_BITS: begin mem_valid=!io_map_outside; mem_sum=1; mem_base=tr_base; mem_offset=io_map_offset; end
        PM_EVENT: begin
            if (gate_done && !gate_fault && !gate_unsupported) begin
                reg_we=1; write_reg=4; write_merge=0; write_data=gate_esp;
                flag_we=1; flags=gate_flags;
            end
        end
        MEM_PAIR: begin
            mem_valid=1; mem_sum=0; mem_direct=pending_addr;
            if (table_pair) begin
                mem_write=mem_store;
                mem_be=!pair_beat ? 3 : 15;
                mem_wdata=!pair_beat ? {16'd0,load_idt_pending ? idt_limit : gdt_limit} :
                                       load_idt_pending ? idt_base : gdt_base;
            end else if (far_pair) begin
                mem_be=!pair_beat && pref32 ? 15 : 3;
            end else begin // PM_PTR
                mem_be=pair_beat && pref32 ? 15 : 3;
                if (pair_beat) begin
                    reg_we=!pm; write_reg=reg_a; write_merge=1; write_value=mem_rdata; write_byte=0; write_high=0; write_wide=pref32;
                    load_segment=1; wanted_segment=segment; wanted_selector=selector;
                end
            end
        end
        DESC_PROBE: begin
            mem_valid=desc_mem_valid; mem_write=desc_mem_write; mem_sum=0; mem_direct=desc_mem_addr;
            mem_be=desc_mem_be; mem_wdata=desc_mem_wdata;
            if (desc_done && !(desc_fault && desc_vector==14)) begin
                flag_we=1; flags[6]=probe_verify ? verify_ok : probe_ok; flags[16]=0;
                reg_we=!probe_verify && probe_ok; write_reg=mem_alu_dest; write_merge=1; write_value=probe_value; write_byte=0; write_high=0; write_wide=pref32;
            end
        end
        DESCRIPTOR_LOAD,FAR_TARGET,TASK_SEGMENT: begin
            mem_valid=desc_mem_valid; mem_write=desc_mem_write; mem_sum=0; mem_direct=desc_mem_addr;
            mem_be=desc_mem_be; mem_wdata=desc_mem_wdata;
            reg_we=desc_done && !desc_fault && desc_write_gpr;
            if (phase==DESCRIPTOR_LOAD && (checked_far_transfer || protected_segment_pop) && desc_done && !desc_fault && eflags[16]) begin
                flag_we=1; flags[16]=0;
            end
            write_reg=desc_dest; write_merge=0; write_data=saved;
        end
        TASK_IMAGE: begin
            mem_valid=task_mem_valid; mem_write=task_mem_write; mem_sum=0; mem_direct=task_addr;
            mem_be=task_mem_be; mem_wdata=task_wdata;
        end
        WRITE_GPR: case (wb_kind)
            WB_LEA: begin
                write_reg=reg_a; reg_we=1; write_merge=1; write_value=saved; write_byte=0; write_high=0; write_wide=pref32;
                if (cr0[0] && eflags[16]) begin flag_we=1; flags[16]=0; end
            end
            WB_POP: begin
                write_reg=reg_a; reg_we=1; write_merge=1; write_value=saved; write_byte=0; write_high=0; write_wide=pref32;
            end
            WB_EXT: begin
                reg_we=1; write_reg=reg_a;
                write_merge=1; write_value=scan_operand ? {27'd0,scan_index} :
                                 extended_operand(saved,mem_alu_byte,signed_extend); write_byte=0; write_high=0; write_wide=pref32;
                if (scan_operand) begin
                    reg_we=!scan_empty; flag_we=1; flags[6]=scan_empty;
                end
                if (pm && eflags[16]) begin flag_we=1; flags[16]=0; end
            end
            WB_DIV_REM: begin
                reg_we=1; write_reg=2; write_merge=1; write_value=saved; write_byte=0; write_high=0; write_wide=mem_alu_wide;
                if (eflags[16]) begin flag_we=1; flags[16]=0; end // successful #DE retry
            end
            WB_AAD: begin
                reg_we=1;
                write_merge=0; write_data={data_a[31:16],8'd0,data_a[7:0]+mul_product[7:0]};
                flag_we=1;
                flags[2]=~^write_data[7:0]; flags[6]=write_data[7:0]==0; flags[7]=write_data[7];
                flags[11]=0; flags[4]=0; flags[0]=0;
            end
            WB_FRAME_BP: begin reg_we=1; write_reg=5; write_merge=1; write_value=saved; write_byte=0; write_high=0; write_wide=pref32; end
            WB_PUSH_ALL_SP: begin
                reg_we=1; write_reg=4; write_merge=0; write_data=stack_pointer(data_a,stack_cursor);
                flag_we=cr0[0] && eflags[16]; flags[16]=0;
            end
            WB_RET_NEAR: begin
                reg_we=1; write_reg=4; write_merge=0; write_data=stack_pointer(data_a,stack_step_sum);
                if ((stack_addr32 || (pm && code32)) && eflags[16]) begin flag_we=1; flags[16]=0; end
            end
            WB_ROTATE: begin
                if (rotate_memory) begin
                    mem_valid=1; mem_write=1; mem_sum=0; mem_direct=pending_addr;
                    mem_be=mem_alu_byte ? 1 : mem_alu_wide ? 15 : 3; mem_wdata=saved;
                end else begin
                    reg_we=1; write_reg=reg_a; write_merge=1; write_value=saved; write_byte=mem_alu_byte; write_high=mem_alu_dest[2]; write_wide=mem_alu_wide;
                end
                flag_we=1; flags[0]=rotate_carry;
                if (rotate_once)
                    flags[11]=saved[rotate_top] ^ (mem_alu_op[0] ? saved[rotate_top-5'd1] : rotate_carry);
            end
            WB_ARPL: begin
                flag_we=1; flags[6]=saved[1:0]<mem_alu_operand[1:0]; flags[16]=0;
                mem_valid=flags[6]; mem_write=1; mem_sum=0; mem_direct=pending_addr; mem_be=3;
                mem_wdata={16'd0,saved[15:2],mem_alu_operand[1:0]};
            end
            default: begin // WB_DR
                reg_we=1; write_reg=mem_alu_dest; write_merge=0;
                write_data=dr_written[popped_raddr[1:0]] ? staged_gpr : 32'd0;
                if (cr0[0] && eflags[16]) begin flag_we=1; flags[16]=0; end
            end
        endcase
        default: ;
        endcase
        if (phase==ALU_EXEC && bit_memory_active) begin
            run_alu=0; flag_we=1; flags[0]=saved[element_bit];
            case (memory_bit_action)
                1: mem_wdata=saved | (32'd1<<element_bit);
                2: mem_wdata=saved & ~(32'd1<<element_bit);
                3: mem_wdata=saved ^ (32'd1<<element_bit);
                default: mem_wdata=saved;
            endcase
        end
        if (phase==ALU_EXEC && complement_mem) begin run_alu=0; mem_wdata=~saved; end
        if (held_shift) begin
            run_alu=0; run_shift=1; lhs=saved; shift_amount=mem_alu_operand[4:0];
            operand_mask=byte_mode ? 32'hff : flag_wide ? 32'hffffffff : 32'hffff;
        end
        funnel_high=!pref32 ? funnel_words : funnel_right ? mem_alu_operand : saved;
        funnel_low=!pref32 ? funnel_words : funnel_right ? saved : mem_alu_operand;
        funnel_shift=funnel_count;
        if (run_shift) begin
            shift_sign=byte_mode ? lhs[7] : flag_wide ? lhs[31] : lhs[15];
            shift_input=shift_kind==7 && shift_sign ? lhs | ~operand_mask : lhs;
            // SHL is a right shift by 32 less the count of the operand above
            // zeros. A count of zero leaves the operand.
            if (shift_kind==4) begin
                funnel_high=lhs; funnel_low=shift_amount==0 ? lhs : 32'd0; funnel_shift=5'd0-shift_amount;
            end else begin
                funnel_high={32{shift_kind==7 && shift_input[31]}}; funnel_low=shift_input; funnel_shift=shift_amount;
            end
        end
        funnel_output=34'({funnel_high,funnel_low,1'b0} >> funnel_shift);
        if (run_shift) begin
            // D0/D1 rotate once. RCL/RCR take their incoming bit
            // from CF, while ROL/ROR use the outgoing operand bit.
            rotate_fill=shift_kind[1] ? eflags[0] : shift_kind[0] ? lhs[0] : shift_sign;
            case (shift_kind)
                0,2: result={lhs[30:0],rotate_fill};
                1,3: begin
                    result=lhs>>1;
                    if (byte_mode) result[7]=rotate_fill;
                    else if (flag_wide) result[31]=rotate_fill;
                    else result[15]=rotate_fill;
                end
                // SHL, SHR and SAR: only SAR fills with the sign.
                default: result=funnel_output[32:1];
            endcase
            if (held_shift) begin
                mem_valid=shift_amount!=0; mem_write=mem_valid; mem_sum=0; mem_direct=pending_addr;
                mem_be=byte_mode ? 1 : flag_wide ? 15 : 3; mem_wdata=result;
            end else begin
                reg_we=1; write_reg=reg_a; write_merge=1; write_value=result; write_byte=byte_mode; write_high=high; write_wide=flag_wide;
            end
            if (!shift_kind[2]) begin
                flags[0]=shift_kind[0] ? lhs[0] : shift_sign;
                flags[11]=shift_kind[0] ? rotate_fill^shift_sign :
                           flags[0]^(byte_mode ? result[7] : flag_wide ? result[31] : result[15]);
                flag_we=1;
            end else if (shift_amount!=0) begin
                flags[2]=~^result[7:0]; flags[4]=0; flags[6]=(result&operand_mask)==0;
                flags[7]=byte_mode ? result[7] : flag_wide ? result[31] : result[15];
                flags[0]=shift_kind==4 ? (byte_mode ? funnel_output[9] : flag_wide ? funnel_output[33] : funnel_output[17]) :
                                           funnel_output[0];
                if (shift_amount==1) flags[11]=shift_kind==4 ? flags[7]^flags[0] : shift_kind==5 && shift_sign;
                flag_we=1;
            end
        end
        if (phase==DOUBLE_SHIFT) begin
            if (double_memory) begin
                mem_valid=1; mem_write=1; mem_sum=0; mem_direct=pending_addr; mem_be=pref32 ? 15 : 3; mem_wdata=funnel_output[32:1];
            end else begin
                reg_we=1; write_reg=mem_alu_dest; write_merge=0; write_data=merge(saved,funnel_output[32:1],0,0,pref32);
            end
            flag_we=1; flags[16]=0;
            flags[0]=funnel_right ? funnel_output[0] : pref32 ? funnel_output[33] : funnel_output[17];
            flags[7]=pref32 ? funnel_output[32] : funnel_output[16];
            flags[11]=flags[7] ^ (funnel_right ? (pref32 ? funnel_output[31] : funnel_output[15]) : flags[0]);
            flags[6]=pref32 ? funnel_output[32:1]==0 : funnel_output[16:1]==0;
            flags[4]=0; flags[2]=~^funnel_output[8:1];
        end
        if (run_alu) begin
            set_logic=1;
            carry_in=(selected_alu==2 || selected_alu==3) && eflags[0];
            case (selected_alu)
                0,2: add_flags=1;
                3,5,7: compare=1;
                1: result=lhs|rhs;
                4: result=lhs&rhs;
                default: result=lhs^rhs;
            endcase
            write_result=1; write_merge=1; write_byte=byte_mode; write_high=high; write_wide=flag_wide;
        end
        // Reuse alu_sum on phases that do not run the integer ALU.
        if (phase==RUN && xlat) begin lhs=data_b; rhs={24'd0,data_a[7:0]}; end
        if (ek_alu || ek_ptr) begin lhs=operand_offset; rhs=pref32 ? 32'd4 : 32'd2; end
        if (phase==BIT_DISPLACEMENT) begin lhs=mem_disp32; rhs=bit_displacement; end
        // A subtraction adds the complement. The top bit is then the borrow,
        // as it is the carry of an addition.
        alu_sum={1'b0,lhs}+({1'b0,rhs}^{33{compare}})+33'(carry_in^compare);
        if (compare || add_flags) result=alu_sum[31:0];
        if (write_result) write_value=result;
        if (run_alu && phase==ALU_EXEC && mem_rmw) mem_wdata=result;
        if (set_logic) begin
            operand_mask=byte_mode ? 32'hff : operand_mask;
            alu_zero=(result&operand_mask)==0;
            // A CMP's signed less-than, for the two sizes BOUND has.
            alu_less=flag_wide ? (lhs[31]!=rhs[31] ? lhs[31] : result[31]) : (lhs[15]!=rhs[15] ? lhs[15] : result[15]);
        end
        // BOUND and CMPXCHG8B compare as CMP does and keep its flags out.
        if (set_logic && !(phase==ALU_EXEC && pair_operand)) begin
            if (!keep_carry)
                flags[0]=compare ? alu_sum[32] : add_flags && (byte_mode ? alu_sum[8] : flag_wide ? alu_sum[32] : alu_sum[16]);
            flags[4]=(compare || add_flags) && (lhs[4]^rhs[4]^result[4]);
            flags[2]=~^result[7:0]; flags[6]=alu_zero;
            flags[7]=byte_mode ? result[7] : flag_wide ? result[31] : result[15];
            if (byte_mode)
                flags[11]=(compare || add_flags) && (compare==(lhs[7]^rhs[7])) && (lhs[7]^result[7]);
            else if (flag_wide)
                flags[11]=(compare || add_flags) && (compare==(lhs[31]^rhs[31])) && (lhs[31]^result[31]);
            else flags[11]=(compare || add_flags) && (compare==(lhs[15]^rhs[15])) && (lhs[15]^result[15]);
            flag_we=1;
        end
        // CMPXCHG8B changes ZF alone, as it stores.
        if (phase==MOV_MEM && pair_operand) begin flag_we=1; flags[6]=first_test; flags[16]=0; end
        // A 16-bit segment-limit fault requires system exception delivery
        // beyond this slice. Hold at the offending instruction before any
        // partial data write, segment change, or wrap into an adjacent segment.
        range_error=phase==RUN && !code32 && sequential_ip16_fault(ip[15:0],length);
        if (phase==RUN && write_cr0 && bytes[21:19]==0 &&
            ((data_a[31] && !data_a[0]) || (data_a[29] && !data_a[30]))) range_error=1;
        if (!stack_addr32 && phase==POP_MEM_READ &&
            past16(data_a[15:0],pref32 ? 17'd4 : 17'd2)) range_error=1;
        if (phase==WRITE_GPR && wb_kind==WB_RET_NEAR && (pm ? !target_in_cs : target_ip[31:16]!=0)) range_error=1;
        if (ptr_pair && !pair_beat && !mem_checked && first_ea_offset[15:0]==16'hffff) range_error=1;
        if (ptr_pair && pair_beat && !mem_checked && past16(mem_disp32[15:0],pref32 ? 17'd4 : 17'd2)) range_error=1;
        if (phase==RUN && stack_frame && !protected_leave && !protected_enter && supported && frame_wraps) range_error=1;
        // ENTER checks the final allocated stack operand after the saved BP write.
        if (phase==FRAME_SP && allocating_frame && !pm &&
            past16(stack_cursor[15:0],pref32 ? 17'd4 : 17'd2)) range_error=1;
        if ((int_push || iret_pop || (call_push && target_in_cs) || (ret_pop && !(return_near && (stack_addr32 || (pm && code32))))) &&
            past16(frame_offset,{1'b0,stack_step})) range_error=1;
        if (all_access && !pm && all_offset>(all_wide ? 32'h0000fffc : 32'h0000fffe)) range_error=1;
        if (far_pair && pair_beat && !mem_checked && mem_disp32[15:0]==16'hffff) range_error=1;
        if (!stack_addr32 && ((phase==PUSH_STACK && !(pm && code32)) || (!pm && phase==NEAR_TRANSFER && branch_call)) &&
            push_wraps) range_error=1;
        // The last byte of an element passes its segment's limit.
        // Fold unchecked 16-bit string and first-EA past16() checks into segment_span_permits.
        span_permits=segment_span_permits(
            stack_check_phase ? (all_access ? all_offset : stack_bus_offset) :
            ((string_phase && !checked_string && !string_addr32) || (first_ea_access && !mem_checked && phase!=TABLE_PROBE)) ?
                {16'd0,operand_checked_offset[15:0]} : operand_checked_offset,
            ((string_phase && !checked_string && !string_addr32) || (first_ea_access && !mem_checked && phase!=TABLE_PROBE)) ?
                32'hffff : access_limit,
            ((string_phase && !checked_string && !string_addr32) || (first_ea_access && !mem_checked && phase!=TABLE_PROBE)) ?
                1'b0 : expand_down,
            access_ar[14],
            ((string_phase && !checked_string && !string_addr32) || (first_ea_access && !mem_checked && phase!=TABLE_PROBE)) ?
                1'b0 : flat_wrap,
            !stack_check_phase && !selector_word && mem_alu_byte,
            stack_check_phase ? (all_access ? all_wide : mem_be==15) :
            phase==TABLE_PROBE || (!selector_word && mem_alu_wide));
        segment_permits=segment_type_permits && span_permits;
        if (string_phase && (checked_string ? !segment_permits : !span_permits)) range_error=1;
        // Check the wrapped offset in the first request phase. A fault still
        // inhibits mem_valid, before translation or any architectural commit.
        if (first_ea_access && !mem_checked &&
            (phase==TABLE_PROBE || selector_word ?
                past16(first_ea_offset[15:0],mem_alu_byte ? 17'd1 : mem_alu_wide ? 17'd4 : 17'd2) :
                !span_permits))
            range_error=1;
        if ((first_ea_access || ptr_pair || (far_pair && pair_beat)) && mem_checked && !segment_permits) range_error=1;
        stack_limit_fault=0;
        // A PUSHA or POPA slot can fault independently. Earlier PUSH stores
        // stay visible, while every GPR (including SP/ESP) and the old IP
        // remain unchanged. SS.B chooses the address size independently of
        // the bytes pushed. Check the offset beside linearization, not by
        // subtracting the SS base from the already selected linear bus address.
        if (pm && (all_access || (mem_valid && (direct_stack_access || staged_stack_access)))) begin
            if (!ss_valid) supported=0;
            if (!(ss_base==0 && ss_full))
                stack_limit_fault=!span_permits;
            if (stack_limit_fault) range_error=1;
        end
        if (mem_valid && (phase==RUN || phase==PUSH_STACK)) begin
            if (!stack_addr32 && phase==RUN && (op==8'h9c || op==8'h9d || (register_stack && !(pm && code32)))) begin
                if (stack_bus_offset > (wide ? 32'hfffc : 32'hfffe)) range_error=1;
            end else if (!stack_addr32 && ((phase==PUSH_STACK && !(pm && code32)) || (phase==RUN &&
                      ((seg_stack && !pm) || op==8'he8))) &&
                     stack_bus_offset==32'hffff)
                range_error=1;
        end
        if (phase==RUN && bounded_pipes && prefixed_cw) length=3;
        if (phase==RUN && undefined_opcode) length=5'(prefix_count)+5'(undefined_bytes);
        valid=!reset && !stopped && !handoff && !handoff_next && operands_ready &&
`ifdef PCP5_HIGH_CLOCK
              // Preserve the comparison with zero for a blocked packet.
              (phase!=RUN || length==0 || (insn_admitted && insn_count>=length)) &&
              (phase!=STRING_BOUNDARY || insn_nonempty);
`else
              (phase!=RUN || insn_count>=length) &&
              (phase!=STRING_BOUNDARY || insn_count!=0);
`endif
        if (phase==RUN && lock_prefix && !lockable) supported=0;
        if (phase==RUN && (user_privileged || undefined_opcode)) supported=0;
        // INS and OUTS ask before their first element, whatever the count is.
        if (phase==RUN && string_io && io_map_needed && !io_granted) supported=0;
        // The gate sequencer checks each frame slot against its selected SS.
        // Select its bus request after the ordinary scalar stack-limit checks.
        if (event_gate) begin
            mem_valid=gate_mem_valid;
            mem_write=gate_mem_write;
            mem_sum=0; mem_direct=gate_mem_addr;
            mem_be=gate_mem_be;
            mem_wdata=gate_mem_wdata;
        end
        mem_valid=mem_valid && valid && supported && !range_error;
        io_valid=io_valid && valid && supported && !range_error;
        // LOOP/JCXZ and near Jcc never request memory or I/O in RUN. Keep
        // their target checks off bus admission while still blocking retirement.
        if (phase==RUN && ((loop_taken && (code32 ? branch_target>cs_limit : wide && loop_target_out16(ip,mr,prefix_count))) ||
            (pm && near_cc_taken && branch_target>cs_limit)))
            range_error=1;
        memory_fault=mem_valid && mem_ready && mem_fault && !event_gate && !loading_descriptor && !task_image;
        complete=valid && supported && !range_error && (!mem_valid || mem_ready) && (!io_valid || io_ready) && !memory_fault;
        if ((stack_addr32 || (pm && (code32 || (phase==RUN && seg_stack)))) && eflags[16] && ((direct_stack_access && !pop_segment) ||
            (phase==MOV_MEM && group_pop_mem))) begin flag_we=1; flags[16]=0; end
        if (cr0[0] && eflags[16] && phase==ALU_EXEC) begin flag_we=1; flags[16]=0; end
        if (pm && eflags[16] && ((table_pair && pair_beat) || (phase==MOV_MEM && setcc_store) ||
            (phase==RUN && (bit_register || register_setcc || (ext_move && addr_mr[7:6]==3))))) begin
            flag_we=1; flags[16]=0;
        end
        if (pm && eflags[16] && (phase==MOVS_WRITE || phase==STRING_COMPARE || phase==LODS_LOAD)) begin
            flag_we=1; flags[16]=0;
        end
        if (phase==RUN && pm && string_transfer && rep_prefix && string_count_zero) begin flag_we=1; flags[16]=0; end
        scalar_gpr_we=complete && reg_we;
        // A repeated string comparison restores entry flags on a synchronous operand fault.
        // RF covers one instruction, and a monitor returns to its task with
        // RF set after every fault. With no instruction breakpoint to
        // suppress, it ends when the task's next instruction has its first
        // step accepted: a later fault or REP interruption stacks its own RF.
        // Protected-mode code keeps its per-instruction clears.
        rf_expires=phase==RUN && vm && eflags[16];
        scalar_flags_we=(complete && (flag_we || rf_expires)) || (compare_read && string_repeated &&
                        valid && (range_error || memory_fault));
        scalar_gpr_addr=write_reg;
        scalar_gpr_data=write_merge ? merge(data_a,write_value,write_byte,write_high,write_wide) : write_data;
        scalar_flags_data=compare_read ? mem_alu_operand :
                          rf_expires ? (flag_we ? flags : eflags) & ~32'h0001_0000 : flags;
    end
    assign fetch_required = phase==RUN && !handoff ? length : 5'd0;
    // POPA takes each slot but SP's as its read completes.
    wire popped_write=!reset && phase==POP_ALL_READ && complete && all_reg!=4 &&
`ifdef PCP5_HIGH_CLOCK
                      scalar_owner;
`else
                      !reclaim;
`endif
    wire dr_write=!reset && phase==RUN && complete && write_debug && !bytes[21] &&
`ifdef PCP5_HIGH_CLOCK
                  scalar_owner;
`else
                  !reclaim;
`endif
    wire popped_we=task_slot_we || popped_write || dr_write;
    wire [4:0] popped_waddr=task_image ? {1'b0,task_slot_index} :
                            phase==RUN ? {3'b100,bytes[20:19]} : {2'b00,all_reg};
    always_ff @(posedge clk)
        if (popped_we) popped[popped_waddr]<=phase==RUN ? data_a : mem_rdata;
    logic [31:0] system_fault_linear;
    logic [3:0] system_fault_code;
    always_ff @(posedge clk) begin
        if (!reset && (((loading_descriptor || task_image || event_gate) && mem_valid && mem_ready && mem_fault) ||
                       x87_memory_fault)) begin
            system_fault_linear<=fault_linear;
            system_fault_code<=fault_code;
        end
    end
    // One port writes a data segment's cache: a descriptor, an 8086
    // selector, the stack an event switches to, or, one a clock as its
    // IRET finishes, the segments a virtual 8086 task returns with.
    logic [1:0] v86_slot;
    wire seg_port_desc=phase==DESCRIPTOR_LOAD || phase==TASK_SEGMENT;
    wire seg_port_gate=phase==PM_EVENT;
    wire [15:0] v86_selector=v86_slot==0 ? gate_es : v86_slot==1 ? gate_ds : v86_slot==2 ? gate_fs : gate_gs;
    wire [15:0] seg_port_sel=seg_port_desc ? desc_selector : seg_port_gate ? gate_ss :
                             phase==V86_SEGMENTS ? v86_selector : wanted_selector;
    wire [31:0] seg_port_base=seg_port_desc ? desc_base : seg_port_gate ? gate_ss_base : {12'd0,seg_port_sel,4'd0};
    wire [31:0] seg_port_limit=seg_port_desc ? desc_limit : seg_port_gate ? gate_ss_limit : 32'hffff;
    wire [15:0] seg_port_ar=seg_port_desc ? desc_ar : seg_port_gate ? gate_ss_ar : 16'hf3;
    wire seg_port_valid=!seg_port_desc || desc_valid;
    wire scalar_step_owner =
`ifdef PCP5_HIGH_CLOCK
        scalar_owner;
`else
        !reclaim;
`endif
    wire scalar_run_intercept =
        phase == RUN && (undefined_opcode ||
                         (lock_prefix && !lockable) ||
                         (protected_irq_enable && user_privileged) ||
                         (protected_irq_enable && (port_instruction || string_io) && io_map_needed && !io_granted) ||
                         (bounded_pipes && ((prefix_count == 0 && (op[7:3] == 5'b11011 || op == 8'h9b)) || prefixed_cw)) ||
                         (far_jump && !pm && wanted_target[31:16] != 0));
    wire scalar_complete_step = !reset && scalar_step_owner && complete &&
        !(irq_enter && boundary) &&
        !(protected_irq_enable && cr0[31] && ((fetch_exception && boundary) || (x87_memory_fault && !x87_fault_unwinds))) &&
        !(phase == IO_MAP_BITS && io_map_outside) &&
        !scalar_run_intercept;
    wire [2:0] v86_target_seg = v86_slot==0 ? 3'd0 : v86_slot==1 ? 3'd3 : v86_slot==2 ? 3'd4 : 3'd5;
    wire cold_v86_we  = scalar_complete_step && phase == V86_SEGMENTS && v86_slot != 2'd1;
    wire cold_desc_we = scalar_complete_step && (phase == DESCRIPTOR_LOAD || phase == TASK_SEGMENT) &&
                        desc_done && !desc_fault && (segment == 3'd0 || segment == 3'd4 || segment == 3'd5);
    wire cold_real_we = scalar_complete_step && load_segment && !pm && !far_jump &&
                        (wanted_segment == 3'd0 || wanted_segment == 3'd4 || wanted_segment == 3'd5);
    wire cold_we      = cold_v86_we || cold_desc_we || cold_real_we;
    wire cold_attr_we = cold_v86_we || cold_desc_we;
    wire [2:0] cold_wseg = cold_real_we ? wanted_segment : cold_v86_we ? v86_target_seg : segment;
    wire [1:0] cold_wslot = {cold_wseg[2], cold_wseg[0]};
    always_ff @(posedge clk) begin
        if (cold_we) cold_base_ram[cold_wslot] <= seg_port_base;
        if (cold_attr_we) cold_attr_ram[cold_wslot] <= {seg_port_ar, seg_port_limit};
    end
    // cache: the limit and type too. An 8086 selector load keeps them.
    task automatic seg_write(input logic [2:0] index, input logic cache);
        case (index)
            0: begin
                es_sel <= seg_port_sel; es_valid <= seg_port_valid;
                cold_base_from_ram[0] <= 1'b1;
                if (cache) begin
                    cold_attr_from_ram[0] <= 1'b1;
                    cold_zero[0] <= 1'b0;
                    cold_priv_drop[0] <= !(seg_port_ar[3] && seg_port_ar[2]) && seg_port_ar[6:5] < 2'd3;
                    es_attr_full <= full_writable(1'b1, seg_port_limit, seg_port_ar);
                end
`ifndef SYNTHESIS
                assert (cold_we && cold_wslot == 2'd0 && cold_attr_we == cache);
                ref_es_base <= seg_port_base;
                if (cache) begin ref_es_limit <= seg_port_limit; ref_es_ar <= seg_port_ar; end
`endif
            end
            2: begin ss_sel<=seg_port_sel; ss_base<=seg_port_base; ss_valid<=seg_port_valid;
                     if (cache) begin ss_limit<=seg_port_limit; ss_ar<=seg_port_ar; end end
            4: begin
                fs_sel <= seg_port_sel; fs_valid <= seg_port_valid;
                cold_base_from_ram[2] <= 1'b1;
                if (cache) begin
                    cold_attr_from_ram[2] <= 1'b1;
                    cold_zero[2] <= 1'b0;
                    cold_priv_drop[2] <= !(seg_port_ar[3] && seg_port_ar[2]) && seg_port_ar[6:5] < 2'd3;
                end
`ifndef SYNTHESIS
                assert (cold_we && cold_wslot == 2'd2 && cold_attr_we == cache);
                ref_fs_base <= seg_port_base;
                if (cache) begin ref_fs_limit <= seg_port_limit; ref_fs_ar <= seg_port_ar; end
`endif
            end
            5: begin
                gs_sel <= seg_port_sel; gs_valid <= seg_port_valid;
                cold_base_from_ram[3] <= 1'b1;
                if (cache) begin
                    cold_attr_from_ram[3] <= 1'b1;
                    cold_zero[3] <= 1'b0;
                    cold_priv_drop[3] <= !(seg_port_ar[3] && seg_port_ar[2]) && seg_port_ar[6:5] < 2'd3;
                end
`ifndef SYNTHESIS
                assert (cold_we && cold_wslot == 2'd3 && cold_attr_we == cache);
                ref_gs_base <= seg_port_base;
                if (cache) begin ref_gs_limit <= seg_port_limit; ref_gs_ar <= seg_port_ar; end
`endif
            end
            default: begin ds_sel<=seg_port_sel; ds_base<=seg_port_base; ds_valid<=seg_port_valid;
                     if (cache) begin ds_limit<=seg_port_limit; ds_ar<=seg_port_ar; end end
        endcase
    endtask
    // A real-mode CS load takes its base from the same selector.
    wire [15:0] cs_real=phase==INT_VECTOR ? mem_rdata[31:16] : ((far_pair && pair_beat) || (ret_pop && frame_step==2'd1)) ? mem_rdata[15:0] :
                        phase==RUN ? wanted_selector : selector;
    task automatic enter_exception(input logic [31:0] return_ip, input logic [7:0] vector,
                                   input logic [31:0] linear, input logic [3:0] code);
        pending_ip<=return_ip;
        int_vector<=vector;
        if (vector==8'd14) cr2<=linear;
        exception_code<={12'd0,code};
        hardware_interrupt<=0;
        processor_exception<=1;
        page_exception<=vector==8'd14;
        protected_iret<=0;
        protected_call<=0;
        sti_shadow<=0;
        ss_shadow<=0;
        io_granted<=0;
        go(PM_EVENT);
    endtask
`ifndef SYNTHESIS
    always_ff @(posedge clk)
        if (!reset && valid && phase==RUN && supported && relative_taken) assert (relative_sized);
`endif
    // A fault the instruction's own operands raise, at the instruction.
    task automatic instruction_fault(input logic [7:0] vector);
        if (cr0[0]) begin
            if (protected_irq_enable) enter_exception(ip,vector,32'd0,4'd0);
            else begin stopped<=1; stop_reason<=3; end
        end else begin
            pending_ip<=ip; int_vector<=vector; hardware_interrupt<=1; go(IRQ_STACK);
        end
    endtask

    always_ff @(posedge clk) begin
        retired<=0; tlb_flush<=0; check_handoff<=0;
        if (reset || retired) returned<=0;
        if (reset) begin
            interrupt_during_rep<=0; hardware_interrupt<=0; processor_exception<=0; page_exception<=0; exception_code<=0; sti_shadow<=0; ss_shadow<=0; last_vector<=0;
            go(RESET_DX); ip<=32'hfff0; cs<=16'hf000; cs_base<=32'hffff0000;
            dr_written<=0; wb_kind<=WB_LEA; all_is_task<=0; frame_mode<=0; frame_step<=0; pair_mode<=PM_FAR; pair_beat<=0; read_kind<=RK_ALU; ea_kind<=EK_ALU;
            dr6<=32'hffff0ff0; dr7<=32'h00000400;
            cr0<=32'h60000010; code32<=0; stopped<=0; stop_reason<=0; handoff<=0; reclaimed<=0; check_handoff<=0;
            es_sel<=0; ds_sel<=0; ss_sel<=0; fs_sel<=0; gs_sel<=0; ds_base<=0; ss_base<=0; gdt_base<=0; gdt_limit<=16'hffff;
            cr2<=0; cr3<=0; cr4<=0; current_cpl<=0;
            cs_limit<=32'hffff; ds_limit<=32'hffff; ss_limit<=32'hffff;
            ds_ar<=16'h93; ss_ar<=16'h93;
            ds_valid<=1; ss_valid<=1; es_valid<=1;
            fs_valid<=1; gs_valid<=1; cs_ar<=16'h9b;
            cold_base_from_ram <= 4'b0;
            cold_attr_from_ram <= 4'b0;
            cold_zero <= 4'b0;
            cold_priv_drop <= 4'b1101;
            es_attr_full <= 1'b0;
`ifndef SYNTHESIS
            ref_es_base<=0; ref_fs_base<=0; ref_gs_base<=0;
            ref_es_limit<=32'hffff; ref_fs_limit<=32'hffff; ref_gs_limit<=32'hffff;
            ref_es_ar<=16'h93; ref_fs_ar<=16'h93; ref_gs_ar<=16'h93;
`endif
            ldt_base<=0; ldt_limit<=0; ldt_sel<=0; ldt_valid<=0;
            tr_base<=0; tr_limit<=0; tr_sel<=0; tr_valid<=0; tr_is_32<=0;
            idt_base<=0; idt_limit<=16'hffff; idt_loaded<=0;
            protected_call<=0; io_granted<=0;
            pending_ip<=0; pending_addr<=0; saved<=0; target_ip<=0; selector<=0; segment<=0; pref32<=0;
            first_ea_offset<=0; popped_raddr<=0;
`ifdef PCP5_HIGH_CLOCK
        end else if (!scalar_owner) begin
            // Fast owns execution until reclaim. Keep its late arbitration
            // out of the enable for ordinary scalar state updates.
            if (reclaim) begin
`else
        end else if (reclaim) begin
`endif
                // The fast path stopped on the system instruction itself. The
                // scalar sequencer still owns its descriptor caches and mode.
                ip<=reclaim_ip;
                sti_shadow<=0; ss_shadow<=reclaim_shadow;
                handoff<=0; reclaimed<=1;
                if (irq_enter && protected_irq_enable) begin
                    pending_ip<=reclaim_ip; int_vector<=irq_vector;
                    interrupt_during_rep<=reclaim_during_rep; hardware_interrupt<=1; processor_exception<=0; page_exception<=0;
                    protected_iret<=0; go(PM_EVENT);
                end else if (reclaim_exception) enter_exception(reclaim_ip,reclaim_vector,fault_linear,fault_code);
                else if (reclaim_fp_unavailable) enter_exception(reclaim_ip,8'd7,32'd0,4'd0);
                else if (reclaim_fp_error) enter_exception(reclaim_ip,8'd16,32'd0,4'd0);
                else returned<=1;
`ifdef PCP5_HIGH_CLOCK
            end
`endif
        end else if (handoff_next) begin
            handoff<=1; reclaimed<=0;
        end else if (irq_enter && boundary) begin
            io_granted<=0;
            pending_ip<=ip; int_vector<=irq_vector;
            interrupt_during_rep<=phase==STRING_BOUNDARY; hardware_interrupt<=1; processor_exception<=0; page_exception<=0;
            if (protected_irq_enable) begin protected_iret<=0; go(PM_EVENT); end
            else go(IRQ_STACK);
        end else if (protected_irq_enable && cr0[31] &&
                     ((fetch_exception && boundary) || (valid && memory_fault) ||
                      (x87_memory_fault && !x87_fault_unwinds))) begin
            // FRSTOR's registers are read upwards, so a fault its second
            // probe finds is at the start of the page.
            enter_exception(ip,8'd14,scalar_x87_active && x87_probe==2'd2 ? {fault_linear[31:12],12'd0} : fault_linear,fault_code);
        end else if (valid && phase==RUN && undefined_opcode && (protected_irq_enable || !cr0[0])) begin
            if (cr0[0]) enter_exception(ip,8'd6,32'd0,4'd0);
            else begin
                pending_ip<=ip; int_vector<=6;
                interrupt_during_rep<=0; hardware_interrupt<=1; processor_exception<=0; page_exception<=0; go(IRQ_STACK);
            end
        end else if (valid && protected_irq_enable &&
                     (all_access || stack_addr32 || code32 || protected_call_write || protected_return_read || (phase==RUN && (seg_stack || flags_stack))) && stack_limit_fault) begin
            enter_exception(ip,8'd12,32'd0,4'd0);
        end else if (valid && range_error && protected_irq_enable &&
                     (phase==MOVS_READ || rk_xlat || (checked_far_transfer && far_pair) ||
                      (phase==WRITE_GPR && wb_kind==WB_RET_NEAR) || rk_div ||
                      // A checked operand faults at its first access, before the instruction changes anything.
                      (mem_checked && (first_ea_access || ptr_pair)) ||
                      (first_ea_access && (group_push_mem || read_near_pointer || read_multiply || shifted_memory || double_memory || bit_memory_active ||
                                        memory_extend || table_access || stack_addr32 && group_pop_mem)))) begin
            enter_exception(ip,(!(phase==WRITE_GPR && wb_kind==WB_RET_NEAR) && mem_segment_id==2) ? 8'd12 : 8'd13,32'd0,4'd0);
        end else if (valid && range_error && protected_irq_enable && phase==RUN && code32 && loop_taken) begin
            enter_exception(ip,8'd13,32'd0,4'd0);
        end else if (valid && range_error && (rk_xlat || table_access || (first_ea_access && (bit_memory_active || scan_operand || setcc_store || exchange_add || exchange_compare || pair_operand)) ||
                                              ((string_addr32 || pm || vm) && (phase==MOVS_READ || string_destination)))) begin
            // Restart the faulting instruction at its first prefix.
            // Completed REP elements stay committed.
            if (cr0[0]) begin
                if (protected_irq_enable) enter_exception(ip,phase==MOVS_READ && mem_segment_id==2 ? 8'd12 : 8'd13,32'd0,4'd0);
                else begin stopped<=1; stop_reason<=3; end
            end else begin
                pending_ip<=ip; int_vector<=(rk_xlat || phase==MOVS_READ || table_access ||
                                            (first_ea_access && (bit_memory_active || scan_operand || setcc_store || exchange_add || exchange_compare || pair_operand))) && mem_segment_id==2 ? 12 : 13;
                interrupt_during_rep<=phase==STRING_BOUNDARY; hardware_interrupt<=1; processor_exception<=0; page_exception<=0; go(IRQ_STACK);
            end
        end else if (valid && range_error && !pm && (far_frame || far_pair || rk_near)) begin
            // A far transfer's stack frame, or the pointer an indirect
            // transfer reads, runs past the end of its segment.
            instruction_fault(far_frame || mem_segment_id==2 ? 8'd12 : 8'd13);
        end else if (valid && phase==RUN && lock_prefix && !lockable) begin
            if (protected_irq_enable && (memory_bit || bit_register || bit_scan || setcc || all_stack)) enter_exception(ip,8'd6,32'd0,4'd0);
            else begin stopped<=1; stop_reason<=1; end
        end else if (valid && phase==RUN && protected_irq_enable && user_privileged) begin
            enter_exception(ip,8'd13,32'd0,4'd0);
        end else if (valid && phase==RUN && protected_irq_enable && port_instruction && io_map_needed && !io_granted) begin
            // A TSS too short to hold the map's offset admits no port.
            io_map_port<=io_port; io_map_size<=io_size;
            if (!tr_valid || !tr_is_32 || tr_limit<32'h67) enter_exception(ip,8'd13,32'd0,4'd0);
            else go(IO_MAP_BASE);
        end else if (valid && phase==RUN && protected_irq_enable && string_io && io_map_needed && !io_granted) begin
            // The operand-size prefix may follow REP, as the transfer's own width allows.
            io_map_size<=!string_op[0] ? 2'd0 : (code32 ^ (prefix || post_size)) ? 2'd2 : 2'd1;
            if (!tr_valid || !tr_is_32 || tr_limit<32'h67) enter_exception(ip,8'd13,32'd0,4'd0);
            else go(IO_MAP_PORT);
        end else if (phase==IO_MAP_BITS && io_map_outside) begin
            enter_exception(ip,8'd13,32'd0,4'd0);
        end else if (valid && phase==RUN && bounded_pipes &&
                     ((prefix_count==0 && (op[7:3]==5'b11011 || op==8'h9b)) || prefixed_cw)) begin
            handoff<=1; reclaimed<=0;
        end else if (valid && phase==RUN && far_jump && !pm && wanted_target[31:16]!=0 && !range_error) begin
            // A far jump to a target outside the code segment.
            instruction_fault(8'd13);
        end else if (valid && (!supported || memory_fault || range_error)) begin
            stopped<=1; stop_reason<=range_error ? 3 : memory_fault ? 2 : 1;
        end else if (complete) begin
            case (phase)
                RESET_DX: go(RUN);
                IRQ_STACK: begin stack_cursor<={16'd0,data_a[15:0]}; frame_mode<=2'd0; frame_step<=2'd0; go(PUSH_FRAME); end
                RUN: begin
                    // STI shadows only when it enables IF. Consecutive SS loads
                    // inhibit IRQs through the second load, as on a Pentium.
                    sti_shadow<=op==8'hfb && !eflags[9];
                    io_granted<=0;
                    hardware_interrupt<=0; processor_exception<=0; page_exception<=0; desc_write_gpr<=0;
                    if (sequencer_x87) begin
                        scalar_x87_opcode<=op;
                        scalar_x87_modrm<=mr;
                        x87_kind<=pcp5_fp_format_pkg::STEP_NONE;
                        x87_step<=0;
                        // FLDENV and FNSTENV in the unit's own layout are one transfer.
                        x87_stepped<=x87_state && !(op==8'hd9 && x87_native_layout);
                        x87_registers<=op==8'hdd;
                        x87_restore<=field==3'd4;
                        x87_native<=x87_native_layout;
                        x87_dword<=wide;
                        x87_real<=!pm;
                        x87_probe<=0; x87_pass<=0; x87_unwind<=0;
                        if (x87_pair) begin
                            scalar_x87_modrm<=8'hc1;
                            x87_kind<=mr==8'hf5 ? pcp5_fp_format_pkg::STEP_PREM1 :
                                      mr==8'hf8 ? pcp5_fp_format_pkg::STEP_PREM :
                                      mr==8'hfd ? pcp5_fp_format_pkg::STEP_SCALE :
                                      mr==8'hf3 ? pcp5_fp_format_pkg::STEP_PATAN :
                                      mr==8'hf9 ? pcp5_fp_format_pkg::STEP_YL2XP1 : pcp5_fp_format_pkg::STEP_YL2X;
                        end
                        if (x87_state) begin
                            // The environment first: the unit's own transfer
                            // (D9 /4 or /6), or its first field (D9 /5 or /7).
                            scalar_x87_opcode<=8'hd9;
                            // FNSAVE's environment is marked in the mod field: the
                            // unit keeps its exception masks until FNINIT at the end.
                            if (x87_native_layout) scalar_x87_modrm<={1'b0,op==8'hdd && field==3'd6,field,3'd0};
                            else begin
                                scalar_x87_modrm<={1'b0,op==8'hdd && field==3'd6,field==3'd4 ? 3'd5 : 3'd7,3'd0};
                                x87_kind<=wide ? pcp5_fp_format_pkg::STEP_FIELD32 : pcp5_fp_format_pkg::STEP_FIELD16;
                            end
                        end
                        // A probe is a field of the environment that no step loads.
                        if ((x87_state && field==3'd4 && !(op==8'hd9 && x87_native_layout)) ||
                            (sequencer_x87_memory && op==8'hdf && field==3'd4)) begin
                            x87_probe<=2'd1;
                            scalar_x87_opcode<=8'hd9;
                            scalar_x87_modrm<=8'h2f;
                            x87_kind<=x87_state && wide ? pcp5_fp_format_pkg::STEP_FIELD32 : pcp5_fp_format_pkg::STEP_FIELD16;
                        end
                    end
                    if (multiply) begin
                        mul_lo<=mul_left; mul_dest<=reg_a; mul_signed<=!multiply_one || field==5;
                        mul_implicit<=multiply_one; mul_size<=byte_mode ? 0 : wide ? 2 : 1; mul_adjust<=0;
                    end
                    checked_far_transfer<=protected_far_immediate_call || protected_far_operand || protected_far_return;
                    protected_segment_pop<=pm && seg_stack && pop_segment;
                    exchange_add<=xadd; exchange_compare<=cmpxchg || cmpxchg8b;
                    pair_operand<=bound || cmpxchg8b; pair_second<=0;
                    if (near_branch || far_mem) begin branch_call<=field==2 || field==3; pref32<=wide; end
                    if (register_rotate && shift_amount!=0) begin
                        saved<=lhs; rotate_remaining<=shift_amount; rotate_once<=shift_amount==1;
                        rotate_carry<=eflags[0]; rotate_memory<=0;
                        mem_alu_dest<=rm; mem_alu_op<=field; mem_alu_byte<=byte_mode; mem_alu_wide<=wide;
                        pending_ip<=n_ip; go(ROTATE_STEP);
                    end else if (descriptor_probe && !probe_operand) begin
                        selector<=data_a[15:0]; desc_operation<=5; mem_alu_dest<=after_mr[5:3];
                        probe_verify<=mr==8'h00; probe_limit<=mr==8'h00 ? after_mr[3] : mr[0];
                        pref32<=wide; pending_ip<=n_ip; go(DESC_PROBE);
                    end else if (op==8'hd4) begin
                        saved<={24'd0,mr}; mem_alu_byte<=1; mem_alu_wide<=0; div_signed<=0; adjust_divide<=1;
                        pending_ip<=n_ip; go(DIV_START);
                    end else if (aad) begin
                        mul_lo<={24'd0,data_a[15:8]}; mul_term<={24'd0,mr}; mul_adjust<=1;
                        pending_ip<=n_ip; go(MUL_STEP);
                    end else if (cpuid) begin
                        // The Pentium returns its highest standard leaf for unsupported leaves.
                        cpuid_signature<=data_a!=0; cpuid_register<=0;
                        pending_ip<=n_ip; go(CPUID_WRITE);
                    end else if (xchg && !memory_xchg && reg_a!=reg_b) begin
                        saved<=source(data_a,byte_mode,rm[2],wide); mem_alu_dest<=xchg_acc ? reg_b : field;
                        mem_alu_byte<=byte_mode; mem_alu_wide<=wide;
                        pending_ip<=n_ip; go(XCHG_WRITE);
                    end else if (bit_scan && addr_mr[7:6]==3) begin
                        saved<=data_b; mem_alu_dest<=addr_mr[5:3]; pref32<=wide;
                        scan_operand<=1; scan_reverse<=mr[0];
                        pending_ip<=n_ip; wb_kind<=WB_EXT; go(WRITE_GPR);
                    end else if (double_shift && (mr[0] || bytes[28:24]!=0)) begin
                        pref32<=wide;
                        saved<=data_a; mem_alu_operand<=data_b; mem_alu_dest<=bytes[18:16]; double_memory<=0;
                        funnel_right<=mr[3]; funnel_count<=mr[3] ? bytes[28:24] : 5'd0-bytes[28:24];
                        pending_ip<=n_ip; go(mr[0] ? DOUBLE_COUNT : DOUBLE_SHIFT);
                    end else if (staged_relative) begin
                        // A faulting CALL may have written its return address, while ESP and EIP
                        // still identify the faulting instruction. NEAR_TRANSFER stages that write.
                        branch_call<=op==8'he8; pref32<=wide; target_ip<=n_ip;
                        pending_ip<=ip+{27'd0,length}; go(NEAR_TRANSFER);
                    end else if (near_ret) begin
                        return_near<=1; pref32<=wide; stack_cursor<=stack_offset(data_a);
                        saved<=op[0] ? 0 : {16'd0,bytes[23:8]};
                        frame_mode<=2'd1; frame_step<=2'd0; go(POP_FRAME);
                    end else if (stack_frame) begin
                        allocating_frame<=!op[0]; pref32<=wide; pending_ip<=n_ip;
                        stack_cursor<=op[0] ? stack_step_sum : frame_slot-{16'd0,bytes[23:8]};
                        saved<=op[0] ? mem_rdata : frame_slot;
                        go(FRAME_SP);
                    end else if (all_stack) begin
                        stack_cursor<=stack_offset(data_a); pending_ip<=n_ip; all_wide<=wide;
                        all_reg<=op[0] ? 3'd7 : 3'd0; go(op[0] ? POP_ALL_READ : PUSH_ALL);
                    end else if (op==8'hcd || op==8'hcf || op==8'hcc || (op==8'hce && eflags[11])) begin
                        stack_cursor<={16'd0,data_a[15:0]}; pending_ip<=n_ip;
                        int_vector<=op==8'hcc ? 8'd3 : op==8'hce ? 8'd4 : mr;
                        if (cr0[0] && !(vm && op==8'hcf)) begin
                            protected_iret<=op==8'hcf;
                            protected_iret_wide<=wide;
                            go(PM_EVENT);
                        end else begin pref32<=wide; frame_mode<=2'd0; frame_step<=2'd0; go(op==8'hcf ? POP_FRAME : PUSH_FRAME); end
                    end else if (protected_far_immediate_call) begin
                        // The inline pointer joins FF /3 after its operand read.
                        // Keep the original IP/SP until the checked transfer commits.
                        selector<=wanted_selector; segment<=1; target_ip<=wanted_target; desc_operation<=6;
                        pending_ip<=n_ip; stack_cursor<=data_a; pref32<=wide; go(FAR_TARGET);
                    end else if (protected_far_return) begin
                        stack_cursor<=data_a; pref32<=wide; pending_ip<=n_ip; frame_mode<=2'd2; frame_step<=2'd0; go(POP_FRAME);
                        saved<=op==8'hca ? {16'd0,bytes[23:8]} : 0;
                    end else if (op==8'h9a || op==8'hca || op==8'hcb) begin
                        return_near<=0; pending_ip<=n_ip; stack_cursor<={16'd0,data_a[15:0]}; pref32<=wide;
                        frame_mode<=2'd1; frame_step<=2'd0; go(op==8'h9a ? PUSH_FRAME : POP_FRAME);
                        target_ip<=wanted_target; selector<=wanted_selector;
                        saved<=op==8'hca ? {16'd0,bytes[23:8]} : 0;
                    end else if (near_branch && mr[7:6]==3) begin
                        target_ip<=source(data_a,0,0,wide); pending_ip<=n_ip; go(NEAR_TRANSFER);
                    end else if (sequencer_x87 && !sequencer_x87_memory) begin
                        pending_ip<=n_ip; go(X87_EXEC);
                    end else if (table_memory || sequencer_x87_memory || memory_alu || far_mem || near_branch || staged_mov || lods || xlat || string_transfer || divide || lea || multiply_memory || memory_bit || memory_xchg || memory_shift || msw_memory || memory_stack || pointer_load || ((ext_move || bit_scan || setcc) && addr_mr[7:6]!=3) || exchange || cmpxchg8b || bound ||
                                 (memory_double && (mr[0] || memory_bit_imm!=0)) || probe_operand || arpl_memory) begin
                        address_only<=lea; read_far_pointer<=far_mem; read_near_pointer<=near_branch; read_multiply<=multiply_memory; memory_extend<=ext_move || bit_scan;
                        scan_operand<=bit_scan; scan_reverse<=mr[0]; setcc_store<=memory_setcc;
                        table_pending<=table_memory;
                        if (table_memory) begin load_idt_pending<=after_mr[3]; pref32<=wide; end
                        string_addr32<=lods ? code32 ^ address_prefix : string_address32;
                        bit_memory_active<=memory_bit; bit_lock<=lockable && lock_prefix;
                        double_memory<=memory_double; double_by_cl<=mr[0];
                        probe_memory<=descriptor_probe; probe_verify<=mr==8'h00; probe_limit<=mr==8'h00 ? after_mr[3] : mr[0];
                        arpl_active<=arpl;
                        if (descriptor_probe || bound || cmpxchg8b) pref32<=wide || cmpxchg8b;
                        if (memory_double) begin
                            pref32<=wide; funnel_right<=mr[3];
                            funnel_count<=mr[3] ? memory_bit_imm : 5'd0-memory_bit_imm;
                        end
                        if (memory_bit) memory_bit_action<=bit_action;
                        exchange_memory<=memory_xchg; shifted_memory<=memory_shift;
                        active_msw<=msw_memory; load_msw<=bytes[20];
                        transfer_mov<=msw_memory || staged_mov || (memory_stack && group_pop) || setcc; read_selector<=load_selector_mem; mem_rmw<=memory_bit_write || group_incdec || alu_store || unary_group || (xadd && memory_exchange); mem_keep_carry<=group_incdec;
                        complement_mem<=unary_group && field==2;
                        if (far_mem && field==3) stack_cursor<=pm ? data_a : {16'd0,data_a[15:0]};
                        mem_alu_rm<=mov_moffs ? 6 : addr_rm; mem_alu_wide<=string_transfer ? code32 ^ (prefix || post_size) : cmpxchg8b || wide && !selector_memory && !ext_move && !msw_memory && !xlat && !table_memory && !descriptor_probe && !arpl; mem_alu_byte<=byte_mode || xlat;
                        mem_alu_reverse<=register_from_memory || unary_group || cmpxchg || cmpxchg8b || bound; mem_alu_dest<=mov_moffs || cmpxchg || cmpxchg8b ? 0 : table_selector ? {2'b11,after_mr[3]} : addr_mr[5:3];
                        mem_alu_op<=memory_shift ? shift_kind : unary_group ? 3'd5 : imm_test || binary_test ? 3'd4 : exchange || cmpxchg8b || bound ? {3{!xadd}} : alu_op;
                        mem_alu_write<=staged_mov ? (mov_moffs ? !op[1] : op[1] && !mov_imm && !table_selector) :
                                       (register_from_memory && alu_op!=7) || (xadd && !memory_exchange);
                        mem_alu_operand<=memory_double || arpl ? data_b : memory_bit ? (bit_imm ? {27'd0,memory_bit_imm} : data_b) :
                                         string_transfer && (scas || cmps) ? eflags : source(rhs,byte_mode,0,wide);
                        mem_ea32<=ea32; mem_checked<=xlat || pm_operand || (pm && (memory_shift || memory_stack || pointer_load)); mem_segment_id<=staged_segment;
                        mem_base_reg<=ea_base_reg; mem_index_reg<=operand_encoding[21:19];
                        if (ea32) begin
                            mem_no_base<=no_base32; mem_has_index<=sib && operand_encoding[21:19]!=4; mem_scale<=operand_encoding[23:22];
                            mem_disp32<=mov_moffs ? bytes[39:8] : disp32_len==4 ? ea32_displacement :
                                       disp32_len==1 ? {{24{ea32_displacement[7]}},ea32_displacement[7:0]} : 32'd0;
                        end else begin
                            // BX, BP, SI or DI, and SI or DI as the index.
                            mem_no_base<=direct16 || mov_moffs; mem_has_index<=!mov_moffs && !addr_rm[2]; mem_scale<=0;
                            mem_disp32<={16'd0,mov_moffs ? bytes[23:8] : disp_len==2 ? displacement :
                                         disp_len==1 ? {{8{displacement[7]}},displacement[7:0]} : 16'd0};
                        end
                        mem_store<=checked_mov ? (store_selector || mov_imm || (!load_selector_mem && (mov_moffs ? op[1] : !op[1]))) : (table_memory && !table_load) || memory_bit_write || memory_setcc || alu_store || memory_shift || (memory_stack && group_pop) || memory_xchg || arpl || (msw_memory && !bytes[20]) || memory_exchange || cmpxchg8b;
                        pending_ip<=n_ip;
                        group_push_mem<=memory_stack && group_push; group_pop_mem<=memory_stack && group_pop;
                        if (sequencer_x87_memory) begin ea_kind<=EK_X87; go(EA_CALC); end
                        else if (xlat) begin first_ea_offset<=xlat_offset; ea_kind<=EK_XLAT; go(EA_CALC); end
                        // An immediate selects a bit within the addressed operand.
                        else if (memory_bit && !bit_imm) go(BIT_DISPLACEMENT);
                        else if (lea) begin pref32<=wide; segment<=field; ea_kind<=EK_ALU; go(EA_CALC); end
                        else if (memory_stack) begin pref32<=wide; ea_kind<=EK_ALU; go(group_pop ? POP_MEM_READ : EA_CALC); end
                        else if (pointer_load) begin
                            pref32<=wide; segment<=ext_ptr ? mr[2:0] : op[0] ? 3'd3 : 3'd0; ea_kind<=EK_PTR; go(EA_CALC);
                        end else if (ext_move || bit_scan) begin
                            pref32<=wide; signed_extend<=mr[3]; ea_kind<=EK_ALU; go(EA_CALC);
                        end else if (divide) begin
                            div_signed<=field[0]; adjust_divide<=0;
                            if (mr[7:6]==3) begin
                                saved<=source(data_a,byte_mode,rm[2],wide); go(DIV_START);
                            end else begin ea_kind<=EK_DIV; go(EA_CALC); end
                        end else if (string_transfer) begin
                            string_repeated<=rep_prefix; active_string<=decoded_string; repeat_equal<=op==8'hf3;
                            if (rep_prefix && string_count_zero) begin ip<=n_ip; retired<=1; end
                            else go(first_string_phase(decoded_string));
                        end else if (exchange && !memory_exchange) begin
                            // XADD's source register takes the destination's value first:
                            // the sum is the later write when both are one register.
                            saved<=source(data_a,byte_mode,addr_rm[2],wide); go(xadd ? XCHG_WRITE : ALU_EXEC);
                        end else if (lods) begin active_string<=STR_LODS; string_repeated<=0; go(MOVS_READ); end
                        else begin ea_kind<=EK_ALU; go(EA_CALC); end
                    end else if (multiply) begin
                        mul_term<=mul_right; pending_ip<=n_ip; go(MUL_PREP);
                    end else if (load_segment && pm) begin
                        selector<=wanted_selector; segment<=wanted_segment; target_ip<=wanted_target;
                        if (pop_segment) begin desc_write_gpr<=1; desc_dest<=4; saved<=scalar_gpr_data; end
                        case (wanted_segment)
                            1: desc_operation<=5; 2: desc_operation<=1; 6: desc_operation<=3;
                            7: desc_operation<=4; default: desc_operation<=0;
                        endcase
                        pending_ip<=n_ip; go(wanted_segment==1 ? FAR_TARGET : DESCRIPTOR_LOAD);
                    end else if (imm_push) begin
                        pending_ip<=n_ip; pref32<=wide; go(PUSH_STACK);
                        saved<=op==8'h6a ? {{24{mr[7]}},mr} : bytes[39:8];
                    end else if (stack_pop) begin
                        wb_kind<=WB_POP; go(WRITE_GPR); pref32<=wide; saved<=mem_rdata; segment<=group_pop ? rm : op[2:0]; pending_ip<=n_ip;
                    end else if (op==8'h0f && mr==8'h21 && !bytes[21] && bytes[23:22]==3) begin
                        popped_raddr<={3'b100,bytes[20:19]}; mem_alu_dest<=reg_a;
                        wb_kind<=WB_DR; pending_ip<=n_ip; go(WRITE_GPR);
                    end else begin
                        ip<=n_ip; retired<=1;
                        if (write_debug) begin
                            if (!bytes[21]) dr_written[bytes[20:19]]<=1'b1;
                            else if (bytes[19]) dr7<=(data_a & 32'hffff03ff) | 32'h400;
                            else dr6<=(data_a & 32'h0000e00f) | 32'hffff0ff0;
                        end
                        if (op==8'h0f && mr==8'h06) cr0[3]<=0;
                        if (invlpg) tlb_flush<=1;
                        if (machine_status && bytes[20]) begin
                            cr0[3:0]<={data_a[3:1],data_a[0] || cr0[0]}; tlb_flush<=data_a[0] && !cr0[0];
                        end
                        if (write_cr0) case (bytes[21:19])
                            0: begin
                                cr0<=(data_a&32'he005003f)|32'h10;
                                tlb_flush<=data_a[31]!=cr0[31] || data_a[0]!=cr0[0];
                                if (!data_a[0]) current_cpl<=0;
                            end
                            2: cr2<=data_a;
                            3: begin cr3<=data_a&32'hfffff018; tlb_flush<=1; end
                            4: begin cr4<=data_a; tlb_flush<=data_a[4]!=cr4[4]; end
                            default: ;
                        endcase
                        if (far_jump) begin
                            cs<=cs_real; cs_base<={12'd0,cs_real,4'd0}; ip<=wanted_target; code32<=0; cs_limit<=32'hffff;
                        end
                    end
                end
                PUSH_ALL: begin
                    stack_cursor<=all_offset; all_reg<=all_reg+1'b1;
                    if (all_reg==7) begin wb_kind<=WB_PUSH_ALL_SP; go(WRITE_GPR); end
                end
                POP_ALL_READ: begin
                    // Even the ignored SP slot is a stack read on the P5.
                    // popped_write stages the slot.
                    stack_cursor<=stack_offset(stack_step_sum); all_reg<=all_reg-1'b1;
                    if (all_reg==0) begin all_reg<=0; all_is_task<=0; popped_raddr<=5'd0; go(POP_ALL_WRITE); end
                end
                POP_ALL_WRITE: begin
                    all_reg<=all_reg+1'b1;
                    if (all_is_task && all_reg==7) begin
                        popped_raddr<={2'b01,task_segment(3'd1)};
                        go(TASK_SEGMENT);
                        segment<=6; desc_operation<=3;
                    end else if (all_reg==7) begin
                        ip<=pending_ip; retired<=1; go(RUN);
                    end else popped_raddr<={2'b00,all_reg+3'd1};
                end
                PUSH_FRAME: case (frame_mode)
                    2'd0: begin // FM_INT
                        stack_cursor<={16'd0,frame_offset};
                        if (frame_step==2'd2) go(INT_VECTOR);
                        else frame_step<=frame_step+2'd1;
                    end
                    2'd1: begin // FM_CALL
                        if (frame_step==2'd0) begin
                            if (target_in_cs) begin stack_cursor<={16'd0,frame_offset}; frame_step<=2'd1; end
                            else instruction_fault(8'd13);
                        end else begin
                            cs<=cs_real; cs_base<={12'd0,cs_real,4'd0}; ip<=target_ip; retired<=1; go(RUN);
                        end
                    end
                    default: begin // FM_PM_CALL
                        if (frame_step==2'd0) frame_step<=2'd1;
                        else begin
                            desc_write_gpr<=1; desc_dest<=4;
                            saved<=stack_pointer(stack_cursor,stack_step_sum);
                            desc_operation<=7; go(DESCRIPTOR_LOAD);
                        end
                    end
                endcase
                INT_VECTOR: begin
                    cs<=cs_real; cs_base<={12'd0,cs_real,4'd0};
                    ip<={16'd0,mem_rdata[15:0]}; last_vector<=int_vector; retired<=!hardware_interrupt; go(RUN);
                end
                POP_FRAME: case (frame_mode)
                    2'd0: case (frame_step) // FM_IRET
                        2'd0: begin target_ip<=source(mem_rdata,0,0,pref32); stack_cursor<=stack_step_sum; frame_step<=2'd1; end
                        2'd1: begin selector<=mem_rdata[15:0]; stack_cursor<=stack_step_sum; frame_step<=2'd2; end
                        default: begin
                            if (target_in_cs) begin
                                cs<=cs_real; cs_base<={12'd0,cs_real,4'd0}; ip<=target_ip; retired<=1; go(RUN);
                            end else if (vm) begin
                                cs<=cs_real; cs_base<={12'd0,cs_real,4'd0}; retired<=1;
                                enter_exception(target_ip,8'd13,32'd0,4'd0);
                            end else instruction_fault(8'd13);
                        end
                    endcase
                    2'd1: begin // FM_RET
                        if (frame_step==2'd0) begin
                            target_ip<=source(mem_rdata,0,0,pref32);
                            stack_cursor<=stack_step_sum;
                            if (return_near) begin wb_kind<=WB_RET_NEAR; go(WRITE_GPR); end
                            else frame_step<=2'd1;
                        end else begin
                            if (target_in_cs) begin
                                cs<=cs_real; cs_base<={12'd0,cs_real,4'd0};
                                ip<=target_ip; retired<=1; go(RUN);
                            end else instruction_fault(8'd13);
                        end
                    end
                    default: begin // FM_PM_RET
                        if (frame_step==2'd0) begin selector<=mem_rdata[15:0]; frame_step<=2'd1; end
                        else begin
                            if (selector[15:2]!=0 && selector[1:0]>current_cpl) begin
                                stopped<=1; stop_reason<=1;
                            end else if (selector[1:0]<current_cpl) begin
                                if (protected_irq_enable) begin
                                    enter_exception(ip,8'd13,32'd0,4'd0); exception_code<={selector[15:2],2'b0};
                                end else begin stopped<=1; stop_reason<=3; end
                            end else begin
                                target_ip<=source(mem_rdata,0,0,pref32); segment<=1; desc_operation<=2;
                                desc_write_gpr<=1; desc_dest<=4;
                                saved<=stack_pointer(stack_cursor,stack_step_sum);
                                go(DESCRIPTOR_LOAD);
                            end
                        end
                    end
                endcase
                BIT_DISPLACEMENT: begin
                    // The existing EA and descriptor stages then check exactly the selected element.
                    mem_disp32<=alu_sum[31:0];
                    ea_kind<=EK_ALU; go(EA_CALC);
                end
                X87_EXEC: begin
                    if (x87_memory_fault && x87_fault_unwinds && protected_irq_enable) begin
                        // FNSAVE's later registers come here. X87_EA
                        // moves the address back, out of the engine's stop.
                        x87_unwind<=1; x87_pass<=1;
                        x87_step<=x87_step-4'd1;
                        scalar_x87_modrm<=8'h28;
                        ea_kind<=EK_X87; go(EA_CALC);
                    end else if (scalar_x87_done && x87_unwind) begin
                        x87_step<=x87_step-4'd1;
                        first_ea_offset<=x87_advanced;
                        if (x87_step==4'd7) enter_exception(ip,8'd14,system_fault_linear,system_fault_code);
                    end else if (scalar_x87_done && x87_probe!=0) begin
                        first_ea_offset<=x87_advanced;
                        if (x87_probe==2'd1 && x87_registers) x87_probe<=2'd2;
                        else begin
                            // The instruction itself, or its first step.
                            x87_probe<=0;
                            scalar_x87_opcode<=x87_stepped ? 8'hd9 : 8'hdf;
                            // FBLD's own byte goes into the opcode the unit keeps.
                            scalar_x87_modrm<=!x87_stepped ? mr : x87_native ? 8'h20 : 8'h28;
                            if (!x87_stepped || x87_native) x87_kind<=pcp5_fp_format_pkg::STEP_NONE;
                        end
                    end else if (scalar_x87_done && x87_kind[3:2]!=0) begin
                        scalar_x87_opcode<=8'h9b;
                        x87_kind<=pcp5_fp_format_pkg::STEP_NONE;
                    end else if (scalar_x87_done && x87_stepped &&
                        !(x87_step==4'd15 || (x87_step==4'd14 && x87_restore) || (x87_environment_done && x87_step<4'd7 && !x87_registers))) begin
                        // The next step of a state transfer, at its own address.
                        first_ea_offset<=x87_advanced;
                        x87_step<=x87_next_step;
                        if (x87_step<4'd7) begin
                            if (!x87_environment_done) scalar_x87_modrm[2:0]<=x87_next_step[2:0];
                            else begin
                                // FLD or FSTP m80real, as a register's image.
                                x87_step<=4'd7;
                                scalar_x87_opcode<=8'hdb;
                                scalar_x87_modrm<={2'b00,x87_restore ? 3'd5 : 3'd7,3'd0};
                                x87_kind<=pcp5_fp_format_pkg::STEP_IMAGE;
                            end
                        end else if (x87_step==4'd14) begin
                            // FNSAVE leaves the unit as FNINIT does.
                            scalar_x87_opcode<=8'hdb;
                            scalar_x87_modrm<=8'he3;
                            x87_kind<=pcp5_fp_format_pkg::STEP_NONE;
                        end
                    end else if (scalar_x87_done) begin ip<=pending_ip; retired<=1; go(RUN); end
                    else if (cr0[0] && (scalar_x87_unavailable || (scalar_x87_error && cr0[5]) || scalar_x87_limit_fault)) begin
                        // A virtual 8086 task's x87 faults go through the IDT.
                        enter_exception(ip,scalar_x87_unavailable ? 8'd7 :
                                        scalar_x87_limit_fault ? (mem_segment_id==2 ? 8'd12 : 8'd13) : 8'd16,32'd0,4'd0);
                    end else if (scalar_x87_unavailable || (scalar_x87_error && cr0[5]) || scalar_x87_limit_fault) begin
                        pending_ip<=ip;
                        int_vector<=scalar_x87_unavailable ? 8'd7 :
                                    scalar_x87_limit_fault ? (mem_segment_id==2 ? 8'd12 : 8'd13) : 8'd16;
                        interrupt_during_rep<=0; hardware_interrupt<=1; processor_exception<=0; page_exception<=0;
                        go(IRQ_STACK);
                    end else if (scalar_x87_stopped) begin stopped<=1; stop_reason<=1; end
                end
                EA_CALC: case (ea_kind)
                    EK_X87: begin
                        x87_pass<=0;
                        if (x87_pass) begin first_ea_offset<=x87_advanced; go(X87_EXEC); end
                        else begin
                            first_ea_offset<=operand_offset;
                            if (x87_probe!=0) x87_pass<=1;
                            else go(X87_EXEC);
                        end
                    end
                    EK_XLAT: begin pending_addr<=mem_add; read_kind<=RK_XLAT; go(MEM_READ); end
                    EK_PTR: begin
                        pending_addr<=mem_add;
                        first_ea_offset<=mem_ea32 ? operand_next : {16'd0,operand_next[15:0]};
                        mem_disp32<=operand_offset;
                        pair_mode<=PM_PTR; pair_beat<=1'b0; go(MEM_PAIR);
                    end
                    EK_DIV: begin
                        pending_addr<=mem_add; first_ea_offset<=operand_offset;
                        read_kind<=RK_DIV; go(MEM_READ);
                    end
                    default: begin // EK_ALU
                        pending_addr<=mem_add;
                        first_ea_offset<=operand_offset;
                        if (address_only) begin
                            saved<=operand_offset; wb_kind<=WB_LEA; go(WRITE_GPR);
                        end else if (table_pending) begin
                            if (mem_store) begin pair_mode<=PM_TABLE; pair_beat<=1'b0; go(MEM_PAIR); end
                            else go(TABLE_PROBE);
                        end else if (read_far_pointer) begin
                            pair_mode<=PM_FAR; pair_beat<=1'b0; go(MEM_PAIR);
                        end else if (read_near_pointer) begin read_kind<=RK_NEAR; go(MEM_READ); end
                        else if (memory_extend) begin read_kind<=RK_EXT; go(MEM_READ); end
                        else if (group_push_mem) begin read_kind<=RK_PUSH; go(MEM_READ); end
                        else if (transfer_mov) go(MOV_MEM);
                        else begin read_kind<=RK_ALU; go(MEM_READ); end
                        if (read_far_pointer || pair_operand) mem_disp32<=operand_next;
                    end
                endcase
                TABLE_PROBE: begin pair_mode<=PM_TABLE; pair_beat<=1'b0; go(MEM_PAIR); end
                MEM_PAIR: case (pair_mode)
                    PM_TABLE: begin
                        if (!pair_beat) begin
                            if (!mem_store) saved<=mem_rdata;
                            first_ea_offset<=table_base_offset;
                            pending_addr<=mem_add;
                            mem_alu_wide<=1; pair_beat<=1'b1;
                        end else begin
                            if (!mem_store) begin
                                if (load_idt_pending) begin
                                    idt_limit<=saved[15:0]; idt_base<=pref32 ? mem_rdata : {8'd0,mem_rdata[23:0]};
                                    idt_loaded<=1;
                                end else begin
                                    gdt_limit<=saved[15:0]; gdt_base<=pref32 ? mem_rdata : {8'd0,mem_rdata[23:0]};
                                end
                            end
                            ip<=pending_ip; retired<=1; go(RUN);
                        end
                    end
                    PM_FAR: begin
                        if (!pair_beat) begin
                            target_ip<=source(mem_rdata,0,0,pref32);
                            pending_addr<=mem_add; pair_beat<=1'b1;
                        end else if (checked_far_transfer) begin
                            selector<=mem_rdata[15:0]; segment<=1; desc_operation<=branch_call ? 6 : 5; desc_write_gpr<=0; go(FAR_TARGET);
                        end else if (branch_call) begin
                            selector<=mem_rdata[15:0]; frame_mode<=2'd1; frame_step<=2'd0; go(PUSH_FRAME);
                        end else if (!target_in_cs) instruction_fault(8'd13);
                        else begin
                            cs<=cs_real; cs_base<={12'd0,cs_real,4'd0};
                            ip<=target_ip; retired<=1; go(RUN);
                        end
                    end
                    default: begin // PM_PTR
                        if (!pair_beat) begin
                            selector<=mem_rdata[15:0];
                            pending_addr<=mem_add; pair_beat<=1'b1;
                        end else if (pm) begin
                            desc_write_gpr<=1; desc_dest<=reg_a; saved<=scalar_gpr_data;
                            desc_operation<=segment==2 ? 1 : 0; go(DESCRIPTOR_LOAD);
                        end else begin ip<=pending_ip; retired<=1; go(RUN); end
                    end
                endcase
                NEAR_TRANSFER: begin
                    if (target_in_cs) begin ip<=target_ip; retired<=1; go(RUN); end
                    else instruction_fault(8'd13);
                end
                POP_MEM_READ: begin
                    mem_alu_operand<=mem_rdata; stack_cursor<=stack_pointer(data_a,stack_step_sum);
                    ea_kind<=EK_ALU; go(EA_CALC);
                end
                CPUID_WRITE: begin
                    cpuid_register<=cpuid_register+1'b1;
                    if (cpuid_register==3) begin ip<=pending_ip; retired<=1; go(RUN); end
                end
                XCHG_WRITE: begin
                    if (exchange_add && !mem_rmw) begin mem_alu_dest<=mem_alu_rm; go(ALU_EXEC); end
                    else begin ip<=pending_ip; retired<=1; go(RUN); end
                end
                FRAME_SP: begin wb_kind<=WB_FRAME_BP; go(WRITE_GPR); end
                MEM_READ: case (read_kind)
                    RK_XLAT: begin ip<=pending_ip; retired<=1; go(RUN); end
                    RK_NEAR: begin target_ip<=source(mem_rdata,0,0,pref32); go(NEAR_TRANSFER); end
                    RK_PUSH: begin saved<=mem_rdata; go(PUSH_STACK); end
                    RK_EXT: begin saved<=mem_rdata; wb_kind<=WB_EXT; go(WRITE_GPR); end
                    RK_DIV: begin saved<=source(mem_rdata,mem_alu_byte,0,mem_alu_wide); go(DIV_START); end
                    default: begin // RK_ALU
                        if (exchange_memory) begin saved<=mem_rdata; go(MOV_MEM); end
                        else if (read_multiply) begin mul_term<=mem_rdata; go(MUL_PREP); end
                        else if (double_memory) begin saved<=mem_rdata; go(double_by_cl ? DOUBLE_COUNT : DOUBLE_SHIFT); end
                        else if (probe_memory) begin selector<=mem_rdata[15:0]; desc_operation<=5; go(DESC_PROBE); end
                        else if (arpl_active) begin saved<=mem_rdata; wb_kind<=WB_ARPL; go(WRITE_GPR); end
                        else if (shifted_memory && !mem_alu_op[2] && mem_alu_operand[4:0]!=1) begin
                            saved<=source(mem_rdata,mem_alu_byte,0,mem_alu_wide);
                            rotate_remaining<=mem_alu_operand[4:0]; rotate_once<=0;
                            rotate_carry<=eflags[0]; rotate_memory<=1;
                            if (mem_alu_operand[4:0]==0) begin ip<=pending_ip; retired<=1; go(RUN); end
                            else go(ROTATE_STEP);
                        end else begin saved<=source(mem_rdata,mem_alu_byte,0,mem_alu_wide); go(ALU_EXEC); end
                    end
                endcase
                MOV_MEM: if (read_selector && pm) begin
                    selector<=wanted_selector; segment<=wanted_segment;
                    desc_operation<=wanted_segment==2 ? 1 : wanted_segment==6 ? 3 : wanted_segment==7 ? 4 : 0; go(DESCRIPTOR_LOAD);
                end else if (pair_second) begin
                    // CMPXCHG8B's high half follows its low half: ECX, or the
                    // half that was read, which EAX takes as EDX took the other.
                    pair_second<=0; mem_alu_dest<=0;
                    pending_addr<=mem_add;
                    if (exchange_memory) begin mem_alu_operand<=saved; saved<=mem_alu_operand; end
                    else mem_alu_operand<=data_b;
                end else begin
                    if (active_msw && load_msw) begin
                        cr0[3:0]<={mem_rdata[3:1],mem_rdata[0] || cr0[0]}; tlb_flush<=mem_rdata[0] && !cr0[0];
                    end
                    ip<=pending_ip; retired<=1; go(RUN);
                end
                ALU_EXEC: begin
                    if (pair_operand) begin
                        // BOUND reads both bounds, and takes any fault of theirs,
                        // before it refuses an index outside them. CMPXCHG8B reads
                        // both halves for writing, EAX beside the low one and EDX
                        // beside the high one, before it changes anything.
                        if (!pair_second) begin
                            first_test<=exchange_compare ? alu_zero : alu_less; pair_second<=1;
                            mem_alu_reverse<=exchange_compare; mem_alu_dest<=2;
                            // CMPXCHG8B keeps the low half it read.
                            if (exchange_compare) mem_alu_operand<=saved;
                            pending_addr<=mem_add; read_kind<=RK_ALU; go(MEM_READ);
                        end else if (!exchange_memory) begin
                            // The verdict waits a step in a register, off the comparison.
                            first_test<=exchange_compare ? first_test && alu_zero : first_test || alu_less;
                            exchange_memory<=1;
                        end else if (exchange_compare) begin
                            // Equal, ECX:EBX is stored. Otherwise a Pentium stores back
                            // the quadword it read, and EDX:EAX take it: the exchange
                            // store writes the low half while EDX takes the high one,
                            // then the high half while EAX takes the low one.
                            pending_addr<=mem_add; go(MOV_MEM);
                            if (first_test) begin mem_alu_operand<=data_b; exchange_memory<=0; end
                        end else if (first_test) instruction_fault(8'd5);
                        else begin ip<=pending_ip; retired<=1; go(RUN); end
                    end else if (exchange_compare) begin
                        // The flags are CMP's and are stored first, so that the next
                        // step reads ZF from its register. A Pentium then stores to
                        // the destination whatever the comparison found: the source,
                        // or the value it read, which the accumulator takes with it.
                        // The read asked for write access, so the store cannot fault.
                        if (!pair_second) pair_second<=1;
                        else begin
                            pair_second<=0;
                            if (mem_store) begin
                                if (!eflags[6]) mem_alu_operand<=saved;
                                exchange_memory<=1; go(MOV_MEM);
                            end else begin
                                // Between registers one write is enough: the source into
                                // the destination, or the destination into the accumulator.
                                if (eflags[6]) begin saved<=mem_alu_operand; mem_alu_dest<=mem_alu_rm; end
                                go(XCHG_WRITE);
                            end
                        end
                    // XADD's register takes the old destination once the sum is stored.
                    end else if (exchange_add && mem_rmw) go(XCHG_WRITE);
                    else begin ip<=pending_ip; retired<=1; go(RUN); end
                end
                LODS_LOAD: go(MOVS_INDEX);
                DIV_START: go(DIV_WAIT);
                DIV_WAIT: if (div_done) begin
                    if (div_fault) instruction_fault(8'd0);
                    else if (mem_alu_byte) begin ip<=pending_ip; retired<=1; go(RUN); end
                    else begin saved<=div_remainder; wb_kind<=WB_DIV_REM; go(WRITE_GPR); end
                end
                DOUBLE_COUNT: if (data_a[4:0]==0) begin ip<=pending_ip; retired<=1; go(RUN); end
                else begin
                    funnel_count<=funnel_right ? data_a[4:0] : 5'd0-data_a[4:0]; go(DOUBLE_SHIFT);
                end
                DOUBLE_SHIFT: begin ip<=pending_ip; retired<=1; go(RUN); end
                MUL_PREP: begin
                    mul_lo<=mul_x; mul_term<=mul_y;
                    go(MUL_STEP);
                end
                MUL_STEP: begin
                    // AAD's operands are bytes, whatever mul_signed holds.
                    mul_product<=64'($signed({mul_signed && mul_lo[31],mul_lo})*$signed({mul_signed && mul_term[31],mul_term}));
                    if (mul_adjust) begin wb_kind<=WB_AAD; go(WRITE_GPR); end
                    else go(MUL_WRITE_LOW);
                end
                ROTATE_STEP: begin
                    // RCL and RCR take the incoming bit from the carry.
                    if (mem_alu_op[0]) begin
                        saved<=saved>>1;
                        saved[rotate_top]<=mem_alu_op[1] ? rotate_carry : saved[0];
                        rotate_carry<=saved[0];
                    end else begin
                        saved<={saved[30:0],mem_alu_op[1] ? rotate_carry : saved[rotate_top]};
                        rotate_carry<=saved[rotate_top];
                    end
                    rotate_remaining<=rotate_remaining-1'b1;
                    if (rotate_remaining==1) begin wb_kind<=WB_ROTATE; go(WRITE_GPR); end
                end
                MUL_WRITE_LOW,MUL_WRITE_HIGH: begin
                    // Two halves share the architectural write port. Fetch,
                    // interrupts and retirement wait until both halves commit.
                    if (phase==MUL_WRITE_LOW && mul_has_high) go(MUL_WRITE_HIGH);
                    else begin go(RUN); ip<=pending_ip; retired<=1; end
                end
                PUSH_STACK: begin ip<=pending_ip; retired<=1; go(RUN); end
                MOVS_READ: begin
                    if (active_string==STR_CMPS) begin mem_disp32<=mem_rdata; go(STRING_READ_DST); end
                    else begin
                        saved<=mem_rdata;
                        go(active_string==STR_OUTS ? OUTS_PORT : active_string==STR_LODS ? LODS_LOAD : MOVS_WRITE);
                    end
                end
                INS_PORT: begin saved<=io_rdata; go(MOVS_WRITE); end
                OUTS_PORT: go(MOVS_INDEX);
                STRING_READ_DST: begin saved<=mem_rdata; go(STRING_COMPARE); end
                MOVS_WRITE,MOVS_INDEX,STRING_COMPARE: begin
                    if ((phase==MOVS_WRITE && active_string==STR_MOVS) || (phase==STRING_COMPARE && active_string==STR_CMPS))
                        go(MOVS_INDEX);
                    else if (string_repeated) go(STRING_COUNT);
                    else begin ip<=pending_ip; retired<=1; go(RUN); end
                end
                STRING_COUNT: begin
                    if ((string_addr32 ? data_a==1 : data_a[15:0]==1) || (compare_string && eflags[6]!=repeat_equal)) begin ip<=pending_ip; retired<=1; go(RUN); end
                    else go(STRING_BOUNDARY);
                end
                // Each completed element is restartable at the first prefix.
                // During INTA the system holds insn_count at zero at this boundary.
                STRING_BOUNDARY: go(first_string_phase(active_string));
                WRITE_GPR: begin ip<=wb_kind==WB_RET_NEAR ? target_ip : pending_ip; retired<=1; go(RUN); end
                IO_MAP_PORT: begin io_map_port<=data_a[15:0]; go(IO_MAP_BASE); end
                IO_MAP_BASE: begin io_map_base<=mem_rdata[15:0]; go(IO_MAP_BITS); end
                IO_MAP_BITS: begin
                    if (io_map_denied) enter_exception(ip,8'd13,32'd0,4'd0);
                    else begin io_granted<=1; go(RUN); end
                end
                PM_EVENT: if (gate_done) begin
                    protected_call<=0;
                    if (gate_fault && (protected_call || (protected_iret && gate_switch_stack) ||
                                       (!protected_iret && !hardware_interrupt && !processor_exception))) begin
                        // Faults validating an outer return retain the interrupted supervisor frame.
                        // A faulting call-gate CALL restarts at the CALL, and a refused INT n at
                        // the INT: a virtual 8086 monitor emulates the interrupt from that #GP.
                        if (gate_vector==14) enter_exception(ip,8'd14,system_fault_linear,system_fault_code);
                        else begin
                            enter_exception(ip,{3'd0,gate_vector},32'd0,4'd0);
                            exception_code<=gate_error[15:0];
                        end
                    end else if (gate_fault || gate_unsupported) begin
                        stopped<=1; stop_reason<=gate_fault ? 3 : 1;
                    end else begin
                        ip<=gate_ip; cs<=gate_cs; cs_base<=gate_cs_base; cs_limit<=gate_cs_limit; cs_ar<=gate_cs_ar; code32<=gate_cs_ar[14]; current_cpl<=gate_v86_return ? 2'd3 : gate_cs[1:0];
                        if (gate_switch_stack) begin
                            seg_write(3'd2,1'b1);
                            if (protected_iret && !gate_v86_return) begin
                                // Invalidate inaccessible data or nonconforming code selectors on return to CPL3.
                                if (!(ds_ar[3] && ds_ar[2]) && ds_ar[6:5]<3) begin ds_sel<=0; ds_valid<=0; ds_base<=0; ds_limit<=0; ds_ar<=0; end
                                if (cold_priv_drop[0]) begin
                                    es_sel<=0; es_valid<=0; cold_base_from_ram[0]<=0; cold_zero[0]<=1; cold_priv_drop[0]<=1; es_attr_full<=0;
`ifndef SYNTHESIS
                                    ref_es_base<=0; ref_es_limit<=0; ref_es_ar<=0;
`endif
                                end
                                if (cold_priv_drop[2]) begin
                                    fs_sel<=0; fs_valid<=0; cold_base_from_ram[2]<=0; cold_zero[2]<=1; cold_priv_drop[2]<=1;
`ifndef SYNTHESIS
                                    ref_fs_base<=0; ref_fs_limit<=0; ref_fs_ar<=0;
`endif
                                end
                                if (cold_priv_drop[3]) begin
                                    gs_sel<=0; gs_valid<=0; cold_base_from_ram[3]<=0; cold_zero[3]<=1; cold_priv_drop[3]<=1;
`ifndef SYNTHESIS
                                    ref_gs_base<=0; ref_gs_limit<=0; ref_gs_ar<=0;
`endif
                                end
                            end
                        end
                        if (!protected_iret && !protected_call && gate_v86_entry) begin
                            // The handler of an event that left a virtual 8086 task starts with null data segments.
                            es_sel<=0; es_valid<=0;
                            ds_sel<=0; ds_valid<=0; ds_base<=0; ds_limit<=0; ds_ar<=0;
                            fs_sel<=0; fs_valid<=0;
                            gs_sel<=0; gs_valid<=0;
                            cold_base_from_ram<=4'b0; cold_zero<=4'b1101; cold_priv_drop<=4'b1101; es_attr_full<=0;
`ifndef SYNTHESIS
                            ref_es_base<=0; ref_es_limit<=0; ref_es_ar<=0;
                            ref_fs_base<=0; ref_fs_limit<=0; ref_fs_ar<=0;
                            ref_gs_base<=0; ref_gs_limit<=0; ref_gs_ar<=0;
`endif
                        end
                        go(RUN); retired<=!hardware_interrupt && !processor_exception;
                        check_handoff<=1;
                        if (!protected_iret && !protected_call) last_vector<=int_vector;
                        // The task's four data segments follow, before the IRET retires.
                        if (protected_iret && gate_v86_return) begin
                            v86_slot<=0; retired<=0; check_handoff<=0; go(V86_SEGMENTS);
                        end
                    end
                end
                V86_SEGMENTS: begin
                    seg_write(v86_slot==0 ? 3'd0 : v86_slot==1 ? 3'd3 : v86_slot==2 ? 3'd4 : 3'd5,1'b1);
                    v86_slot<=v86_slot+1'b1;
                    if (v86_slot==3) begin retired<=1; go(RUN); end
                end
                FAR_TARGET: if (desc_done) begin
                    if (desc_fault) begin
                        if (desc_vector==14 && protected_irq_enable && cr0[31]) enter_exception(ip,8'd14,system_fault_linear,system_fault_code);
                        else if (checked_far_transfer && protected_irq_enable && (desc_vector==11 || desc_vector==13)) begin
                            enter_exception(ip,{3'd0,desc_vector},32'd0,4'd0); exception_code<=desc_error[15:0];
                        end else begin stopped<=1; stop_reason<=3; end
                    end else if (desc_operation==6) begin
                        if (desc_raw[44]) begin frame_mode<=2'd2; frame_step<=2'd0; go(PUSH_FRAME); end
                        else if (protected_irq_enable) begin
                            // The gate sequencer checks the system descriptor and
                            // stops on task calls and gate forms it does not implement.
                            hardware_interrupt<=0; processor_exception<=0; page_exception<=0;
                            protected_iret<=0; protected_call<=1; go(PM_EVENT);
                        end else begin stopped<=1; stop_reason<=1; end
                    end else if (desc_raw[44]) begin
                        desc_operation<=2; go(DESCRIPTOR_LOAD);
                    end else begin
                        popped_raddr<=5'd14;
                        go(TASK_IMAGE);
                    end
                end
                TASK_IMAGE: if (task_done) begin
                    if (task_fault) begin
                        if (task_fault_vector==14 && protected_irq_enable && cr0[31]) enter_exception(ip,8'd14,system_fault_linear,system_fault_code);
                        else begin stopped<=1; stop_reason<=3; end
                    end else if (task_flags[17] || !(task_cs_rpl inside {2'd0,2'd3}) || task_trap) begin
                        stopped<=1; stop_reason<=1;
                    end else begin
                        tr_sel<=selector; tr_base<=task_base; tr_limit<=task_limit; tr_valid<=1; tr_is_32<=1;
                        cr0[3]<=1;
                        dr7<=dr7 & 32'hfffffeaa;
                        if (cr0[31] && task_cr3!=cr3) begin cr3<=task_cr3 & 32'hfffff018; tlb_flush<=1; end
                        ip<=task_eip; target_ip<=task_eip; task_index<=0; all_reg<=0; all_is_task<=1; popped_raddr<=5'd0;
                        selector<=staged_gpr[15:0];
                        ds_valid<=0; es_valid<=0; ss_valid<=0; fs_valid<=0; gs_valid<=0; ldt_valid<=0;
                        current_cpl<=task_cs_rpl;
                        go(POP_ALL_WRITE);
                    end
                end
                DESC_PROBE: if (desc_done) begin
                    if (desc_fault && desc_vector==14) begin
                        if (protected_irq_enable && cr0[31]) enter_exception(ip,8'd14,system_fault_linear,system_fault_code);
                        else begin stopped<=1; stop_reason<=3; end
                    end else begin ip<=pending_ip; retired<=1; go(RUN); end
                end
                DESCRIPTOR_LOAD,TASK_SEGMENT: if (desc_done) begin
                    if (desc_fault) begin
                        if (desc_vector==14 && protected_irq_enable && cr0[31]) enter_exception(ip,8'd14,system_fault_linear,system_fault_code);
                        else if ((phase==DESCRIPTOR_LOAD || checked_far_transfer || protected_segment_pop) && protected_irq_enable &&
                                 (desc_vector==11 || desc_vector==12 || desc_vector==13)) begin
                            enter_exception(ip,{3'd0,desc_vector},32'd0,4'd0); exception_code<=desc_error[15:0];
                        end else begin stopped<=1; stop_reason<=3; end
                    end else begin
                        if (phase==DESCRIPTOR_LOAD) begin go(RUN); retired<=1; ip<=pending_ip; end
                        if (segment!=1 && segment<6) seg_write(segment,1'b1);
                        case (segment)
                            1: begin cs<=desc_selector; cs_base<=desc_base; cs_limit<=desc_limit; cs_ar<=desc_ar; code32<=desc_ar[14]; ip<=target_ip; end
                            6: begin ldt_sel<=desc_selector; ldt_base<=desc_base; ldt_limit<=desc_limit; ldt_valid<=desc_valid; end
                            7: begin tr_sel<=desc_selector; tr_base<=desc_base; tr_limit<=desc_limit; tr_valid<=desc_valid; tr_is_32<=desc_ar[3]; end
                        endcase
                        if (phase==TASK_SEGMENT) begin
                            if (task_index==6) begin
                                go(RUN); retired<=1; check_handoff<=1;
                            end else begin
                                task_index<=task_index+1'b1;
                                segment<=following_task_segment;
                                selector<=staged_gpr[15:0];
                                popped_raddr<={2'b01,task_segment(task_index+3'd2)};
                                case (following_task_segment)
                                    1: desc_operation<=2;
                                    2: desc_operation<=1;
                                    default: desc_operation<=0;
                                endcase
                            end
                        end else check_handoff<=1;
                    end
                end
                default: ;
            endcase
            if ((phase==RUN && !load_selector_mem && !pointer_load) || (phase==MOV_MEM && read_selector) || (ptr_pair && pair_beat))
                ss_shadow<=load_segment && wanted_segment==2 && !ss_shadow;
            if (load_segment && !pm && !far_jump) begin
                seg_write(wanted_segment,1'b0);
            end
        end
    end
`ifndef SYNTHESIS
    // The captured shape is the one the bytes have in the current mode.
    pcp5_scalar_decode::header_t live_header;
    always_comb begin
        live_header = pcp5_scalar_decode::decode_run(insn_bytes, pm, code32);
        live_header.bytes = '0;
    end
    always_ff @(posedge clk) begin
        if (phase==RUN && valid) assert (run_header == live_header);
        if (!reset) begin
            assert (x87_exec == (phase==X87_EXEC));
            assert (!(cold_real_we && (cold_v86_we || cold_desc_we)));
            assert (es_full == full_writable(es_valid, ref_es_limit, ref_es_ar));
            assert (cold_priv_drop[0] == (!(ref_es_ar[3] && ref_es_ar[2]) && ref_es_ar[6:5] < 2'd3));
            assert (cold_priv_drop[2] == (!(ref_fs_ar[3] && ref_fs_ar[2]) && ref_fs_ar[6:5] < 2'd3));
            assert (cold_priv_drop[3] == (!(ref_gs_ar[3] && ref_gs_ar[2]) && ref_gs_ar[6:5] < 2'd3));
            if (cold_read_es) begin
                assert (!mem_valid && !scalar_x87_active);
                assert (cold_rbase == ref_es_base);
                assert (string_plain == (ds_full && es_full && ref_es_base == ds_base));
            end else if (access_seg == 3'd0) begin
                assert (cold_rbase == ref_es_base);
                assert (cold_rattr == {ref_es_ar, ref_es_limit});
            end else if (access_seg == 3'd4) begin
                assert (cold_rbase == ref_fs_base);
                assert (cold_rattr == {ref_fs_ar, ref_fs_limit});
            end else if (access_seg == 3'd5) begin
                assert (cold_rbase == ref_gs_base);
                assert (cold_rattr == {ref_gs_ar, ref_gs_limit});
            end
        end
    end
`endif
endmodule

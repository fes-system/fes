// Two adjacent original x86 instructions, flat 32-bit code and addresses.
// Instruction bytes start at pc. Decode, pairing and address generation form
// the first stage. A registered packet then crosses the transit stages, the
// clocks a load sent from decode takes to answer, and in execute reads its
// operands, transfers memory and commits. pc is the address of the next
// packet to decode and is the architectural PC whenever busy is low. Memory transfers use byte
// addresses and low-justified values; mem_fault cancels the transfer,
// including any store side effect.
module pcp5_uv #(
    parameter bit REGISTERED_U_LENGTH = 0,
    // The owner of the scalar port raises issue_hold on every clock it may
    // redirect or write through that port, so decode need not look at either.
    parameter bit HELD_BY_OWNER = 0,
    // The stages between decode and execute, and the clocks from a load
    // leaving decode to its answer: one more, when the answer is ready as
    // the packet arrives.
    parameter int TRANSIT = 2,
    parameter int EARLY_CLOCKS = TRANSIT + 1
) (
    input wire clk, reset, redirect_valid, advance_external, pair_enable,
    input wire issue_hold,
    input wire [31:0] redirect_pc,
    // Scalar operands and x87 effective addresses read the same register file
    // independently. Their owner writes it only while busy is low, and a
    // write holds U/V issue for that clock.
    input wire [2:0] scalar_read_a, scalar_read_b,
    output wire [31:0] scalar_a, scalar_b,
    input wire scalar_gpr_we, scalar_flags_we,
    input wire [2:0] scalar_gpr_addr,
    input wire [31:0] scalar_gpr_data, scalar_flags_data,
    // commit_pc is the oldest instruction not yet retired.
    output logic [31:0] pc,
    output logic [31:0] commit_pc,
    input wire [127:0] insn_bytes,
    input wire [4:0] insn_count,
    input wire [3:0] registered_u_length,
    output wire packet_finish, packet_pair, busy,
    output wire [4:0] fetch_required,
    // The complete head holds a transfer decode will follow to
    // fetch_target, the line of its target within the page of pc.
    output logic fetch_target_valid,
    output logic [7:0] fetch_target,
    // Where the packet after the one at pc jumped the last time it followed
    // it, within their page. jump_likely: the packet at pc, if it ends in a
    // conditional branch, will be predicted taken; jump_always: the packet
    // jump_target was learned from jumps whatever that says. Any of them may
    // be wrong.
    output logic jump_valid, jump_always, jump_likely,
    output logic [11:0] jump_target,
    output logic mem_valid, mem_write,
    // The store on the handshake is complete on this clock and waits for no
    // reply: none is given. Only a store promised by its early answer is
    // committed so, on the clock after its announcement, and never on two
    // clocks running or while store_busy or without store_room, which the
    // memory gave on the clock before.
    output logic mem_commit,
    input wire store_busy, store_room,
    // The read of a read-modify-write checks write access and reports any
    // fault as a write's.
    output logic mem_write_intent,
    output logic [31:0] mem_addr, mem_wdata,
    output logic [3:0] mem_be,
    input wire mem_ready, mem_fault,
    input wire [31:0] mem_rdata,
    // The transfer of the packet entering execute on this edge, or the next
    // of the packet in execute. The same request follows on the mem_*
    // handshake from the next clock. No announcement comes from the head.
    output logic announce, announce_write, announce_write_intent,
    // The announcing packet is entering behind one that drops it on this
    // clock, so its transfer will never be requested.
    output logic announce_void,
    // announce_addr includes announce_base, the owner's data segment base,
    // added before the one carry chain of a decoded address.
    input wire [31:0] announce_base,
    output logic [31:0] announce_addr,
    output logic [3:0] announce_be,
    // The announced transfer has a second of its kind in the same
    // sixteen-byte line, at announce_second: a load of any size, or a dword
    // store of mem_second_wdata. mem_pair_done on the reply says both were
    // made, the second load returning mem_second_rdata; without it only
    // the first was.
    output logic announce_pair,
    output logic [3:0] announce_second,
    output logic [31:0] mem_second_wdata,
    input wire mem_pair_done,
    input wire [31:0] mem_second_rdata,
    // A load sent as its packet leaves decode, ahead of every older packet.
    // It asks only for bytes that can be read at once and without effect; anything else is no hit and the packet requests
    // the load itself in execute. The answer is on early_hit and mem_rdata
    // exactly EARLY_CLOCKS later, with early_pair and mem_second_rdata for
    // the second of an early_dual load. A request's reply on that clock is
    // a store's and has no data of its own. early_addr includes
    // announce_base. early_void: something outside the pipe has written
    // what a load already sent, and not yet used, may have read.
    // early_write: a store is sent instead, and reads nothing. Its hit
    // promises that a store of those bytes, and of its second if dual, can
    // be committed: the page is translated, writable and already written,
    // and the bytes are RAM in one line. early_intent: the load is a
    // read-modify-write's, and its hit promises its store as well.
    output logic early_announce, early_dual, early_write, early_intent,
    output logic [31:0] early_addr,
    output logic [3:0] early_be, early_second,
    input wire early_hit, early_pair, early_void,
    output logic stopped,
    output logic [1:0] stop_reason,
    output logic [1:0] retire_count,
    output logic [31:0] retire_pc0, retire_pc1,
    input wire [2:0] debug_reg, ea_base_reg, ea_index_reg,
    output wire [31:0] debug_data, ea_base_data, ea_index_data,
    // ESI, EDI and ECX, for a string move that takes all three at once.
    output wire [31:0] string_source, string_dest, string_count,
    output logic [31:0] eflags
);
    typedef enum logic [4:0] {MOV, ADD, LOR, ADC, SBB, LAND, SUB, LXOR, CMP,
                              TEST_OP, INC, DEC, LEA, JCC, JMP, SHL, SHR, SAR, CALL_NEAR, RET_NEAR,
                              SAHF_OP, LAHF_OP, SET_DF, LEAVE_FRAME, JMP_INDIRECT, CALL_INDIRECT, MOV_ZX, MOV_SX,
                              SETCC, NOT_OP, NEG_OP, SIGN_EXTEND} operation_t;
    typedef struct packed {
        logic supported;
        logic [3:0] len;
        operation_t op;
        logic [2:0] dst, src, base, index;
        logic [1:0] scale;
        logic [4:0] shift_count;
        logic base_used, index_used, immediate, memory, store, byte_size, word_size, byte_src, word_src;
        logic [31:0] imm, displacement;
        logic writes_reg, memory_left, stack_access, rotate_right;
        // An ALU or INC/DEC memory destination: a read, then a write of the result.
        logic rmw;
        // PUSH m: a read of the operand, then a store of it four bytes below ESP.
        logic pushm;
        logic [7:0] reads;
        logic [3:0] cc;
    } decoded_t;

    function automatic operation_t group_op(input logic [2:0] code);
        case (code)
            0: return ADD; 1: return LOR; 2: return ADC; 3: return SBB;
            4: return LAND; 5: return SUB; 6: return LXOR; default: return CMP;
        endcase
    endfunction

    function automatic logic [2:0] reg_id(input logic [2:0] r, input logic byte_size);
        return byte_size ? {1'b0, r[1:0]} : r;
    endfunction

    function automatic logic [7:0] mask(input logic [2:0] r);
        return 8'b1 << r;
    endfunction

    function automatic logic [31:0] sx8(input logic [7:0] v);
        return {{24{v[7]}}, v};
    endfunction

    function automatic decoded_t decode(input logic [127:0] bytes, input logic accept_operand_prefix);
        decoded_t d;
        logic [7:0] op, modrm, sib;
        logic [1:0] mode;
        logic [2:0] rm, extension;
        logic has_modrm, dest_rm, read_dst, read_src, operand_prefix;
        logic [3:0] immediate_bytes, pos, modrm_end;
        logic [127:0] tail;
        d = '0;
        // U accepts only unprefixed register shifts. D1 shifts by one;
        // C1 takes its count from the byte immediately after ModR/M.
        d.shift_count = bytes[4] ? 5'd1 : bytes[20:16];
        operand_prefix = accept_operand_prefix && bytes[7:0] == 8'h66;
        if (operand_prefix) bytes = bytes >> 8;
        op = bytes[7:0];
        modrm = bytes[15:8];
        sib = bytes[23:16];
        mode = modrm[7:6];
        extension = modrm[5:3];
        rm = modrm[2:0];
        d.len = 1;
        modrm_end = 2;
        d.op = MOV;
        has_modrm = 0;
        dest_rm = 0;
        read_dst = 0;
        read_src = 0;
        immediate_bytes = 0;
        // An ALU memory destination reads its operand, then writes the result
        // back to the same address, as one instruction alone in U.
        if (op < 8'h40 && op[2:0] < 6) begin
            d.op = group_op(op[5:3]);
            has_modrm = !op[2];
            dest_rm = !op[1];
            d.byte_size = !op[0];
            d.supported = 1;
            d.rmw = accept_operand_prefix && has_modrm && dest_rm && mode != 3 && d.op != CMP;
            if (!accept_operand_prefix && has_modrm && dest_rm && mode != 3 && d.op != CMP)
                d.supported = 0;
            d.writes_reg = d.op != CMP && !d.rmw;
            read_dst = 1;
            read_src = has_modrm;
            if (!has_modrm) immediate_bytes = d.byte_size ? 1 : 4;
        end else if (op >= 8'h40 && op <= 8'h4f) begin
            d.supported = 1;
            d.op = op[3] ? DEC : INC;
            d.dst = op[2:0];
            d.writes_reg = 1;
            read_dst = 1;
        end else if (op[7:4] == 4'h5 || op == 8'h68 || op == 8'h6a ||
                     op == 8'he8 || op == 8'hc2 || op == 8'hc3) begin
            // In the flat 32-bit engine SS has base zero and a 32-bit stack.
            // Issue stack operations alone until both ESP and the data access commit.
            d.supported = 1;
            d.stack_access = 1;
            d.memory = 1;
            d.base_used = 1;
            d.base = 4; // ESP
            d.store = op[7:3] == 5'b01010 || op == 8'h68 || op == 8'h6a || op == 8'he8;
            d.displacement = d.store ? -32'd4 : 32'd0;
            if (op[7:4] == 4'h5) begin
                d.src = op[2:0];
                d.dst = op[2:0];
                read_src = d.store;
                d.writes_reg = !d.store;
            end else if (op == 8'hc2 || op == 8'hc3) begin
                d.supported = accept_operand_prefix;
                d.op = RET_NEAR;
                if (accept_operand_prefix && op == 8'hc2) begin
                    d.len = 3;
                    d.imm = {16'd0,bytes[23:8]};
                end
            end else begin
                if (op == 8'he8) d.op = CALL_NEAR;
                immediate_bytes = op == 8'h6a ? 1 : 4;
            end
        end else if (op >= 8'h70 && op <= 8'h7f) begin
            d.supported = 1;
            d.op = JCC;
            d.cc = op[3:0];
            immediate_bytes = 1;
        end else if (op >= 8'hb0 && op <= 8'hbf) begin
            d.supported = 1;
            d.byte_size = !op[3];
            d.dst = op[2:0];
            d.writes_reg = 1;
            immediate_bytes = d.byte_size ? 1 : 4;
        end else begin
            case (op)
                8'h90: d.supported = 1; // NOP
                8'h98,8'h99: if (accept_operand_prefix) begin // CWDE/CBW, CDQ/CWD
                    d.supported = 1;
                    d.op = SIGN_EXTEND;
                    d.dst = op[0] ? 3'd2 : 3'd0;
                    d.src = 0;
                    d.writes_reg = 1;
                    read_src = 1;
                end
                8'hfc,8'hfd: if (accept_operand_prefix) begin // CLD / STD
                    d.supported = 1;
                    d.op = SET_DF;
                    d.imm[0] = op[0];
                end
                8'hc9: if (accept_operand_prefix) begin // LEAVE uses EBP for the memory operand and new ESP.
                    d.supported = 1;
                    d.op = LEAVE_FRAME;
                    d.base = 5;
                    d.dst = 5;
                    d.base_used = 1;
                    d.memory = 1;
                    d.stack_access = 1;
                    d.writes_reg = 1;
                end
                8'hfe,8'hff: begin
                    d.len = 2;
                    if (extension[2:1] == 0) begin
                        d.supported = accept_operand_prefix || mode == 3;
                        d.op = extension[0] ? DEC : INC;
                        d.byte_size = !op[0];
                        has_modrm = 1;
                        dest_rm = 1;
                        d.rmw = accept_operand_prefix && mode != 3;
                        d.writes_reg = mode == 3;
                        read_dst = 1;
                    end else if (accept_operand_prefix && op[0] && extension == 6 && mode != 3) begin
                        // PUSH m reads its operand at the ModR/M address and
                        // stores it as a PUSH does: two clocks alone in U.
                        d.supported = 1;
                        d.pushm = 1;
                        d.stack_access = 1;
                        d.store = 1;
                        has_modrm = 1;
                        dest_rm = 1;
                    end else if (accept_operand_prefix && op[0] && extension == 4) begin
                        d.supported = 1;
                        d.op = JMP_INDIRECT;
                        dest_rm = 1;
                        has_modrm = 1;
                        read_dst = 1;
                    end else if (accept_operand_prefix && op[0] && extension == 2 && mode == 3) begin
                        d.supported = 1;
                        d.op = CALL_INDIRECT;
                        d.stack_access = 1;
                        d.memory = 1;
                        d.store = 1;
                        d.base_used = 1;
                        d.base = 4;
                        d.displacement = -32'd4;
                        d.src = rm;
                        read_src = 1;
                    end
                end
                8'h9e,8'h9f: if (accept_operand_prefix) begin
                    d.supported = 1;
                    d.op = op[0] ? LAHF_OP : SAHF_OP;
                    d.byte_size = 1;
                    d.src = 4; // AH
                    d.dst = 4;
                    read_src = !op[0];
                    d.writes_reg = op[0];
                end
                8'h88,8'h89,8'h8a,8'h8b: begin
                    d.supported = 1;
                    d.byte_size = !op[0];
                    has_modrm = 1;
                    dest_rm = !op[1];
                    d.store = dest_rm && mode != 3;
                    d.writes_reg = !d.store;
                    read_src = 1;
                end
                8'h8d: begin
                    d.op = LEA;
                    d.supported = mode != 3;
                    has_modrm = 1;
                    d.writes_reg = 1;
                end
                8'ha0,8'ha1,8'ha2,8'ha3: begin
                    d.supported = 1;
                    d.byte_size = !op[0];
                    d.memory = 1;
                    d.store = op[1];
                    d.writes_reg = !op[1];
                    d.displacement = bytes[39:8];
                    d.len = 5;
                    read_src = op[1];  // EAX/AL for the store
                end
                8'hc6,8'hc7: begin
                    d.byte_size = !op[0];
                    d.supported = extension == 0;
                    has_modrm = 1;
                    dest_rm = 1;
                    d.store = mode != 3;
                    d.writes_reg = !d.store;
                    immediate_bytes = d.byte_size ? 1 : 4;
                end
                8'hc1,8'hd1: if (accept_operand_prefix) begin
                    has_modrm = 1;
                    dest_rm = 1;
                    d.supported = mode == 3 && (extension inside {3'd1,3'd4,3'd5,3'd7});
                    d.rotate_right = extension == 1;
                    case (extension)
                        4: d.op = SHL; 1,5: d.op = SHR; default: d.op = SAR;
                    endcase
                    d.writes_reg = 1;
                    read_dst = 1;
                    if (op == 8'hc1) immediate_bytes = 1;
                    else begin
                        d.immediate = 1;
                        d.imm = 1;
                    end
                end
                8'hc0,8'hd0,8'hd2,8'hd3: if (accept_operand_prefix) d.len = 2; // The scalar shift side exit needs ModR/M.
                8'h80,8'h81,8'h83: begin
                    has_modrm = 1;
                    dest_rm = 1;
                    d.byte_size = op == 8'h80;
                    d.op = group_op(extension);
                    d.supported = accept_operand_prefix || mode == 3 || d.op == CMP;
                    d.rmw = accept_operand_prefix && mode != 3 && d.op != CMP;
                    d.writes_reg = d.op != CMP && !d.rmw;
                    read_dst = 1;
                    immediate_bytes = op == 8'h81 ? 4 : 1;
                end
                8'hf6,8'hf7: begin
                    d.len = 2;
                    d.byte_size = !op[0];
                    if (extension == 0) begin
                        d.op = TEST_OP;
                        d.supported = 1;
                        has_modrm = 1;
                        dest_rm = 1;
                        read_dst = 1;
                        immediate_bytes = d.byte_size ? 1 : 4;
                    end else if (accept_operand_prefix && mode == 3 && (extension == 2 || extension == 3)) begin
                        d.op = extension[0] ? NEG_OP : NOT_OP;
                        d.supported = 1;
                        d.dst = rm;
                        d.writes_reg = 1;
                        read_dst = 1;
                    end
                end
                8'hf2,8'hf3: if (accept_operand_prefix) d.len = modrm==8'h66 && !operand_prefix ? 3 : 2;
                8'h84,8'h85,8'ha8,8'ha9: begin
                    d.op = TEST_OP;
                    d.supported = 1;
                    d.byte_size = !op[0];
                    dest_rm = !op[3];
                    has_modrm = dest_rm;
                    read_dst = 1;
                    read_src = dest_rm;
                    if (!has_modrm) immediate_bytes = d.byte_size ? 1 : 4;
                end
                8'h0f: begin
                    d.len = 2;
                    if (accept_operand_prefix && ((modrm inside {8'ha4,8'ha5,8'hac,8'had,8'hba}) || (modrm & 8'he7)==8'ha3))
                        d.len = 3; // Scalar side exits use the ModR/M to select a supported form.
                    d.supported = modrm[7:4] == 4'h8;
                    d.op = JCC;
                    d.cc = modrm[3:0];
                    immediate_bytes = d.supported ? 4 : 0;
                    if (accept_operand_prefix && modrm[7:4] == 4'h9) begin
                        d.len = 3;
                        d.supported = sib[7:6] == 3;
                        d.op = SETCC;
                        d.byte_size = 1;
                        d.dst = sib[2:0];
                        d.writes_reg = d.supported;
                        if (!d.supported) begin
                            modrm = sib;
                            sib = bytes[31:24];
                            mode = modrm[7:6];
                            rm = modrm[2:0];
                            has_modrm = 1;
                            modrm_end = 3;
                        end
                    end else if (accept_operand_prefix && (modrm inside {8'hb6,8'hb7,8'hbc,8'hbd,8'hbe,8'hbf})) begin
                        d.supported = modrm[7:1]!=7'h5e;
                        d.op = modrm[3] ? MOV_SX : MOV_ZX;
                        d.byte_src = !modrm[0];
                        d.word_src = modrm[0];
                        modrm = sib;
                        sib = bytes[31:24];
                        mode = modrm[7:6];
                        extension = modrm[5:3];
                        rm = modrm[2:0];
                        has_modrm = 1;
                        modrm_end = 3;
                        d.writes_reg = 1;
                        read_src = 1;
                    end
                end
                8'he9,8'heb: begin
                    d.supported = 1;
                    d.op = JMP;
                    immediate_bytes = op == 8'heb ? 1 : 4;
                end
                default: ;
            endcase
        end

        if (has_modrm) begin
            logic has_sib, displacement_byte, displacement_dword;
            logic [2:0] address_bytes;
            has_sib = mode != 3 && rm == 4;
            displacement_byte = mode == 1;
            displacement_dword = mode == 2 || (mode == 0 && (rm == 5 || (has_sib && sib[2:0] == 5)));
            // SIB and disp8 each add one byte. Disp32 adds four and is
            // mutually exclusive with disp8, so it is an independent bit.
            address_bytes = {displacement_dword, has_sib && displacement_byte, has_sib ^ displacement_byte};
            d.len = modrm_end + {1'b0,address_bytes};
            d.dst = dest_rm ? rm : extension;
            d.src = dest_rm ? extension : rm;
            if (mode != 3) begin
                d.memory = d.op != LEA;
                d.memory_left = dest_rm;
                d.base_used = !(mode == 0 && rm == 5);
                d.base = rm;
                if (has_sib) begin
                    d.scale = sib[7:6];
                    d.index = sib[5:3];
                    d.index_used = d.index != 4;
                    d.base = sib[2:0];
                    d.base_used = !(mode == 0 && d.base == 5);
                end
                pos = modrm_end + 4'(has_sib);
                case (pos)
                    4'd2: tail[31:0] = bytes[47:16];
                    4'd3: tail[31:0] = bytes[55:24];
                    default: tail[31:0] = bytes[63:32];
                endcase
                if (displacement_byte) begin
                    d.displacement = sx8(tail[7:0]);
                end else if (displacement_dword) begin
                    d.displacement = tail[31:0];
                end
                // The r/m read uses memory rather than a GPR.
                if (dest_rm) read_dst = 0;
                else read_src = 0;
            end
        end
        if (operand_prefix) begin
            // Word-sized stack and control transfers have separate
            // pointer and stack update rules. The Pentium spends a clock
            // decoding the prefix, which a word read-modify-write's three
            // clocks here would not, so it stays with the sequencer.
            d.supported &= !d.stack_access && !d.rmw && (d.op inside
                {MOV, ADD, LOR, ADC, SBB, LAND, SUB, LXOR, CMP, TEST_OP, INC, DEC, LEA, SAHF_OP, LAHF_OP,
                 SET_DF, SETCC, NOT_OP, NEG_OP, SIGN_EXTEND} ||
                ((d.op inside {MOV_SX, MOV_ZX}) && d.byte_src));
            d.word_size = !d.byte_size && (d.op != SET_DF);
            if (immediate_bytes == 4) immediate_bytes = 2;
        end
        if (immediate_bytes != 0) begin
            d.immediate = 1;
            case (d.len)
                4'd1: tail[31:0] = bytes[39:8];
                4'd2: tail[31:0] = bytes[47:16];
                4'd3: tail[31:0] = bytes[55:24];
                4'd4: tail[31:0] = bytes[63:32];
                4'd6: tail[31:0] = bytes[79:48];
                default: tail[31:0] = bytes[87:56];
            endcase
            d.imm = immediate_bytes == 1 ? sx8(tail[7:0]) :
                    immediate_bytes == 2 ? {16'd0,tail[15:0]} : tail[31:0];
            d.len = d.len + immediate_bytes;
        end
        if (operand_prefix) d.len = d.len + 1'b1;
        if (read_dst) d.reads |= mask(reg_id(d.dst, d.byte_size));
        if (read_src) d.reads |= mask(reg_id(d.src, d.byte_size || d.byte_src));
        if (d.base_used) d.reads |= mask(d.base);
        if (d.index_used) d.reads |= mask(d.index);
        return d;
    endfunction

    logic [31:0] gpr[8];
    assign scalar_a = gpr[scalar_read_a];
    assign scalar_b = gpr[scalar_read_b];
    assign debug_data = gpr[debug_reg];
    assign ea_base_data = gpr[ea_base_reg];
    assign ea_index_data = gpr[ea_index_reg];
    assign string_source = gpr[6];
    assign string_dest = gpr[7];
    assign string_count = gpr[1];

    function automatic logic [31:0] rev32(input logic [31:0] x);
        for (int i = 0; i < 32; i++) rev32[i] = x[31 - i];
    endfunction

    function automatic logic [31:0] read_reg(input logic [2:0] regno, input logic byte_size);
        logic [31:0] value;
        value = gpr[reg_id(regno, byte_size)];
        if (!byte_size) return value;
        return {24'b0, (regno[2] ? value[15:8] : value[7:0])};
    endfunction

    function automatic logic branch_taken(input logic [3:0] cc, input logic [31:0] f);
        logic cond;
        case (cc[3:1])
            0: cond = f[11];          1: cond = f[0];
            2: cond = f[6];           3: cond = f[6] || f[0];
            4: cond = f[7];           5: cond = f[2];
            6: cond = f[7] != f[11];  default: cond = f[6] || (f[7] != f[11]);
        endcase
        return cond ^ cc[0];
    endfunction

    typedef struct packed {logic [31:0] value, flags, a_val, src_val;} result_t;
    function automatic result_t execute(input decoded_t d, input logic [31:0] f, input logic full_lane,
                                        input logic [31:0] loaded);
        result_t r;
        logic [2:0] a_idx, b_idx;
        logic [31:0] a_raw, b_raw, a, b, value, old, right_fill;
        logic [31:0] lea_sum, lea_carry, sum_lhs, sum_rhs;
        logic [31:0] shift_hi, shift_lo;
        logic [32:0] sum, shifted;
        logic subtract, arithmetic, carry, shift, shift_cf, sum_cin, sign_a, sign_b, sign_value;
        logic word_sz, byte_src, is_rmw, is_neg;
        logic [4:0] count;
        word_sz = full_lane && d.word_size;
        byte_src = full_lane && d.byte_src;
        is_rmw = full_lane && d.rmw;
        is_neg = full_lane && d.op == NEG_OP;
        a_idx = (d.op == LEA) ? d.base : reg_id(d.dst, d.byte_size);
        b_idx = (d.op == LEA) ? d.index : reg_id(d.src, d.byte_size || byte_src);
        a_raw = gpr[a_idx];
        b_raw = gpr[b_idx];
        r.a_val = a_raw;
        r.src_val = d.byte_size ? {24'd0, (d.src[2] ? b_raw[15:8] : b_raw[7:0])} : b_raw;
        a = (d.op == LEA) ? (d.base_used ? a_raw : 32'd0) :
            (d.byte_size ? {24'd0, (d.dst[2] ? a_raw[15:8] : a_raw[7:0])} : a_raw);
        b = (d.op == LEA) ? (d.index_used ? (b_raw << d.scale) : 32'd0) :
            d.immediate ? d.imm :
            ((d.byte_size || byte_src) ? {24'd0, (d.src[2] ? b_raw[15:8] : b_raw[7:0])} : b_raw);
        if (d.memory && !d.store) begin
            // CMP r/m32,r32, CMP r/m32,imm and TEST r/m32,r32 read memory on the left.
            if (d.op != MOV && !d.writes_reg && d.memory_left) a = loaded;
            else b = loaded;
        end
        if (d.byte_size) begin
            a = {24'd0,a[7:0]};
            b = {24'd0,b[7:0]};
        end else if (word_sz && d.op != LEA) begin
            a = {16'd0,a[15:0]};
            b = {16'd0,b[15:0]};
        end
        if (d.op == INC || d.op == DEC) b = 1;
        if (is_neg) begin b = a; a = 0; end
        subtract = d.op == SUB || d.op == CMP || d.op == SBB || d.op == DEC || is_neg;
        arithmetic = subtract || d.op == ADD || d.op == ADC || d.op == INC;
        shift = full_lane && (d.op == SHL || d.op == SHR || d.op == SAR);
        count = d.shift_count;
        right_fill = d.rotate_right ? a : {32{d.op == SAR && a[31]}};
        shift_lo = (d.op == SHL) ? rev32(a) : a;
        shift_hi = (d.op == SHL) ? 32'd0 : right_fill;
        shifted = full_lane ? 33'({shift_hi, shift_lo, 1'b0} >> count) : 33'd0;
        shift_cf = shifted[0];
        carry = (d.op == ADC || d.op == SBB) && f[0];
        lea_sum = a ^ b ^ d.imm;
        lea_carry = ((a & b) | (a & d.imm) | (b & d.imm)) << 1;
        sum_lhs = (d.op == LEA) ? lea_sum : a;
        sum_rhs = (d.op == LEA) ? lea_carry : (subtract ? ~b : b);
        sum_cin = (d.op == LEA) ? 1'b0 : (subtract ^ carry);
        sum = {1'b0,sum_lhs} + {1'b0,sum_rhs} + {32'b0,sum_cin};
        case (d.op)
            ADD,ADC,SUB,SBB,CMP,INC,DEC,NEG_OP,LEA: value = sum[31:0];
            NOT_OP: value = full_lane ? ~a : b;
            TEST_OP,LAND: value = a & b;
            LOR: value = a | b;
            LXOR: value = a ^ b;
            MOV_ZX: value = full_lane ? (byte_src ? {24'd0,b[7:0]} : {16'd0,b[15:0]}) : b;
            MOV_SX: value = full_lane ? (byte_src ? sx8(b[7:0]) : {{16{b[15]}}, b[15:0]}) : b;
            SIGN_EXTEND: value = full_lane ? (d.dst == 2 ? {32{word_sz ? b[15] : b[31]}} :
                                              (word_sz ? sx8(b[7:0]) : {{16{b[15]}}, b[15:0]})) : b;
            SETCC: value = full_lane ? {31'd0,branch_taken(d.cc,f)} : b;
            LAHF_OP: value = full_lane ? ((f & 32'hd5) | 32'h02) : b;
            SHL: value = full_lane ? rev32(shifted[32:1]) : 0;
            SHR,SAR: value = full_lane ? shifted[32:1] : 0;
            default: value = b;
        endcase
        if (d.byte_size) value[31:8] = 0;
        else if (word_sz) value[31:16] = 0;
        sign_a = d.byte_size ? a[7] : word_sz ? a[15] : a[31];
        sign_b = d.byte_size ? b[7] : word_sz ? b[15] : b[31];
        sign_value = d.byte_size ? value[7] : word_sz ? value[15] : value[31];
        r.flags = f;
        if (full_lane && d.op == SAHF_OP) r.flags = (f & ~32'hd5) | (b & 32'hd5);
        if (full_lane && d.op == SET_DF) r.flags[10] = d.imm[0];
        if (arithmetic || d.op == TEST_OP || d.op == LAND || d.op == LOR || d.op == LXOR) begin
            r.flags[7] = sign_value;
            r.flags[6] = value == 0;
            r.flags[2] = ~^value[7:0];
            // Logical operations leave AF architecturally undefined; this engine clears it.
            r.flags[4] = arithmetic && (a[4] ^ b[4] ^ value[4]);
            r.flags[11] = arithmetic && ((sign_a ^ sign_value) && ((sign_a ^ sign_b) == subtract));
            if (d.op != INC && d.op != DEC)
                r.flags[0] = arithmetic && (subtract ^
                    (subtract ? sum[32] : d.byte_size ? sum[8] : word_sz ? sum[16] : sum[32]));
        end
        if (shift && count != 0 && d.rotate_right) begin
            r.flags[0] = value[31];
            if (count == 1) r.flags[11] = value[31] ^ value[30];
        end else if (shift && count != 0) begin
            r.flags[0] = shift_cf;
            r.flags[2] = ~^value[7:0];
            r.flags[4] = 0;
            r.flags[6] = value == 0;
            r.flags[7] = value[31];
            if (count == 1) begin
                case (d.op)
                    SHL: r.flags[11] = r.flags[0] ^ value[31];
                    SHR: r.flags[11] = a[31];
                    default: r.flags[11] = 0;
                endcase
            end
        end
        r.value = value;
        if (is_rmw) ;
        else if (d.byte_size) begin
            old = a_raw;
            if (d.dst[2]) r.value = {old[31:16],value[7:0],old[7:0]};
            else r.value = {old[31:8],value[7:0]};
        end else if (word_sz) r.value = {gpr[d.dst][31:16],value[15:0]};
        return r;
    endfunction

    // Decode stage. Address generation reads ESP from a shadow that already
    // includes the stack adjustment of every packet in flight, so PUSH, CALL
    // and stack-relative operands need not wait for those packets to commit.
    decoded_t u, v, xu, xv, xm, dm, lm;
    always_comb begin
        u = decode(insn_bytes, 1'b1);
        if (REGISTERED_U_LENGTH) u.len = registered_u_length;
        v = decode({40'd0, 88'(insn_bytes >> {u.len,3'b000})}, 1'b0);
    end
    // Missing instruction bytes still request the page containing the end
    // of U. Only a complete head may enter the pipe.
    assign fetch_required = {1'b0,u.len};

    logic [31:0] d_esp;
    logic [7:0] x_gives_u, x_gives_v;
    wire [31:0] agu_gpr[8];
    for (genvar r=0; r<8; r++) begin : agu_read
        assign agu_gpr[r] = r == 4 ? d_esp : gpr[r];
    end
    // Three addends compress to two before the carry chain, so a value
    // derived from an address adds its own term beside that chain, not after.
    typedef struct packed {
        logic [31:0] sum, carry;
    } agu_terms_t;
    function automatic agu_terms_t compress(input logic [31:0] a, b, c);
        agu_terms_t t;
        t.sum = a ^ b ^ c;
        t.carry = ((a & b) | (a & c) | (b & c)) << 1;
        return t;
    endfunction
    // Base, scaled index and displacement.
    function automatic agu_terms_t agu(input decoded_t d);
        return compress(d.base_used ? agu_gpr[d.base] : 0,
                        d.index_used ? agu_gpr[d.index] << d.scale : 0, d.displacement);
    endfunction
    // A base or index of the address the packet sends: the value execute is
    // writing to that register on this clock, if it is, or the one read.
    function automatic logic [31:0] newest(input logic [2:0] id, input logic [31:0] value);
        return x_gives_v[id] ? rv.value : x_gives_u[id] ? ru.value : value;
    endfunction
    agu_terms_t u_terms, v_terms, sent_terms, early_terms, u_past_v;
    logic [31:0] sent_base, sent_index;
    logic [31:0] u_from_v;
    function automatic logic in_line(input decoded_t d, input logic [3:0] offset);
        return (d.byte_size || d.byte_src) || ((d.word_size || d.word_src) ? offset != 15 : offset <= 12);
    endfunction
    function automatic logic [7:0] address_reads(input decoded_t d);
        return (d.base_used ? mask(d.base) : 8'd0) | (d.index_used ? mask(d.index) : 8'd0);
    endfunction
    // ADD or SUB of an immediate to ESP moves the shadow as it leaves decode,
    // as a stack transfer does, and nothing behind it waits for its commit.
    function automatic logic esp_step(input decoded_t d);
        return d.dst == 4 && d.immediate && !d.memory && !d.byte_size && !d.word_size && (d.op == ADD || d.op == SUB);
    endfunction
    function automatic logic [3:0] enables(input decoded_t d);
        return (d.byte_size || d.byte_src) ? 4'b0001 : (d.word_src || d.word_size) ? 4'b0011 : 4'b1111;
    endfunction

    // A packet leaves decode with its address formed and crosses TRANSIT
    // stages before execute, one a clock while nothing ahead of it waits.
    // An early load is sent as the packet leaves decode and its answer comes
    // EARLY_CLOCKS later, as the packet reaches execute if nothing held it.
    // The stages only carry the packet: its operands are read in execute,
    // after every older packet has committed.
    typedef struct packed {
        decoded_t u, v;
        logic paired, memory_in_v, dual, mem, stack_limit, control, predicted, predicted_taken;
        logic [1:0] counter;
        // early: the packet's first transfer was sent from decode. stale: an
        // older store may have changed the line since, so the answer is void.
        logic early, stale;
        logic [3:0] second;
        // The dwords of its line an early load reads.
        logic [3:0] dwords;
        logic [31:0] pc, addr, esp;
        logic [7:0] writes;
    } packet_t;
    packet_t head, last;
    packet_t t [TRANSIT];
    logic [TRANSIT-1:0] t_valid;
    assign last = t[TRANSIT-1];
    wire last_valid = t_valid[TRANSIT-1];

    logic x_valid, x_paired, x_memory_in_v, x_mem, x_stack_limit, x_control, x_dual, x_early, x_stale;
    // The packet entered execute on the edge everything behind an older one
    // was dropped, and does nothing there.
    logic x_wrong;
    logic [3:0] x_second;
    // A conditional branch enters the pipe with a predicted direction, and
    // decode follows it. Every packet behind a branch that resolves the
    // other way is dropped on that edge.
    logic x_predicted, x_predicted_taken;
    logic [1:0] x_counter_reg;
    logic jcc_packet, predict_taken, mispredict;
    // The counters live in block RAM read at pc (one copy only). Each packet
    // carries its counter through the pipe with a bypass on direction_write.
    // Any contents predict safely. Start every counter weakly not taken.
    (* ramstyle = "M20K, no_rw_check" *) logic [1:0] direction_at_pc [512];
    initial for (int i = 0; i < 512; i++) direction_at_pc[i] = 2'd1;
    logic [31:0] pc_next;
    logic [1:0] pc_counter_q, written_counter;
    logic direction_write, pc_written;
    wire [1:0] pc_counter = pc_written ? written_counter : pc_counter_q;
    wire [1:0] x_counter = x_counter_reg;
    logic [31:0] x_pc, x_vpc, x_addr, x_next, x_target, x_esp;
    logic [7:0] x_writes;
    assign busy = x_valid || |t_valid;
    always_comb begin
        commit_pc = pc;
        for (int i = 0; i < TRANSIT; i++) if (t_valid[i]) commit_pc = t[i].pc;
        if (x_valid && !x_wrong) commit_pc = x_pc;
    end

    result_t ru, rv;
    logic issue, pair_eligible, paired, pair_head, memory_in_v, stack_limit, control, patches_v, hazard;
    logic step_in_v, stack_pair, stack_in_v, stack_issue, load_pair, one_line, dual, pop_pair, pop_dual, settled, push_pair, push_dual;
    logic store_pair, store_dual;
    decoded_t ds;
    logic [4:0] v_available;
    logic [2:0] ud, vd, xud, xvd;
    logic [7:0] x_pending;
    logic [31:0] vpc, nextpc, u_addr, v_addr, v_fallthrough, stack_next, stack_base;
    logic [31:0] stack_delta, u_branch_target, v_branch_target;
    logic [7:0] reads, in_flight;
    logic control_ahead;
    // The packet in execute ends on this clock. A resolving control transfer
    // supplies pc on that edge, so decode restarts one clock later.
    // A redirect abandons that packet and any transfer it has not completed.
    wire x_live = x_valid && !x_wrong && !redirect_valid;
    // A read-modify-write reads its operand, holds the result for one clock
    // while it announces the store, and then writes it. x_gap is the clock
    // between, when it makes no request. PUSH m announces its store on the
    // clock its read completes and writes the value read on the next.
    logic x_gap, x_store;
    logic [31:0] x_rmw_value;
    logic [5:0] x_rmw_flags;
    wire x_two_step = xu.rmw || xu.pushm;
    wire x_wants = x_mem && !x_gap;
    // A store's early answer is a promise, not data. A store is sent only
    // as it leaves decode, so its answer is there on its first clock in
    // execute. It is announced and requested as any other, and committed
    // on that clock if the promise is good; otherwise it waits for its
    // reply.
    logic x_promised, committed;
    function automatic logic plain_store(input decoded_t d);
        return d.store && !d.pushm;
    endfunction
    // Early answers. One is on the reply EARLY_CLOCKS after its load was
    // sent, whether or not its packet has reached execute, so those that
    // come first wait in order, one for each stage a packet can be held in.
    // early_hit says the reply is the load's data; without it the load was
    // not made and has had no effect. Answers to dropped packets are
    // forgotten with them.
    typedef struct packed {
        logic hit, pair;
        logic [31:0] data, second;
    } answer_t;
    logic [EARLY_CLOCKS-1:0] due;
    // A load requested from execute has the memory unit's one read of a
    // line on the clock after its announcement, and for as long as it then
    // misses. An early load sent into those clocks is never read, and its
    // packet would request it from execute in its turn and take the read
    // from the load behind it. It waits in its stage instead, t_unsent,
    // and is sent from there. A packet entering execute unsent announces
    // its load as any other transfer.
    logic [TRANSIT-1:0] t_unsent;
    logic [1:0] load_announced;
    logic load_announce, send_free, from_stage, head_send;
    answer_t kept [TRANSIT];
    logic [$clog2(TRANSIT+1)-1:0] kept_count;
    wire arrive = due[EARLY_CLOCKS-1];
    // The answers kept are a ring: each register only ever loads the
    // arriving answer.
    logic [$clog2(TRANSIT)-1:0] kept_first, kept_free;
    wire answer_t oldest = kept[kept_first];
    wire kept_any = kept_count != 0;
    wire x_kept = x_early && kept_any;
    // The transfer execute waits for is answered by its early answer, once:
    // a hit completes the load, and anything else leaves the packet to
    // announce and request it as the oldest instruction.
    wire early_now = x_valid && !x_wrong && x_early && (kept_any || arrive);
    wire early_hit_now = kept_any ? oldest.hit : early_hit;
    wire early_usable = early_hit_now && !x_stale && !early_void;
    wire x_probed = plain_store(x_memory_in_v ? xv : xu);
    wire commit_free = !committed && !store_busy && store_room && !early_void;
    wire store_commit = early_now && early_usable && x_probed && commit_free;
    // The store of a read-modify-write whose read was answered early, on
    // the clock after that read.
    wire rmw_commit = x_valid && !x_wrong && x_store && x_promised && commit_free;
    wire early_good = early_now && early_usable && !x_probed;
    wire early_bad = early_now && !early_usable && !x_probed;
    wire held_ready = x_wants && (!x_early || x_probed) && mem_ready;
    wire r_ready = early_good || store_commit || rmw_commit || held_ready;
    wire r_fault = held_ready && mem_fault;
    wire r_pair = x_early && (!x_probed || store_commit) ? (kept_any ? oldest.pair : early_pair) : mem_pair_done;
    wire [31:0] r_data = x_kept ? oldest.data : mem_rdata;
    wire [31:0] r_second = x_kept ? oldest.second : mem_second_rdata;
    wire answer_t arriving = '{hit: early_hit, pair: early_pair, data: mem_rdata, second: mem_second_rdata};
    // Execute reads the oldest answer kept, or the arriving one as it comes.
    wire early_taken = early_now && kept_any;
    wire early_passes = early_now && !kept_any;
    // A PUSH m that entered past the stack limit makes no request and faults.
    wire x_rmw_wait = x_two_step && !x_store && !x_stack_limit && !(x_wants && r_ready && r_fault);
    wire x_read_back = x_live && x_two_step && !x_gap && !x_store && x_mem && r_ready && !r_fault;
    // From registers alone: a PUSH m in execute that has not yet stored,
    // and a read-modify-write that has not yet read.
    wire x_push_read = x_valid && xu.pushm && !x_store;
    wire x_rmw_read = x_valid && xu.rmw && !x_store && !x_gap;
    // A reply that answers only the first of two transfers retires U. V
    // stays in execute as a packet of its own and asks for its operand.
    wire x_half = x_dual && x_mem && r_ready && !r_fault && !r_pair;
    wire x_done = x_live && (!x_wants || r_ready) && !x_half && !x_rmw_wait;
    wire x_fault = x_live && (x_stack_limit || (x_wants && r_ready && r_fault));
    // The packet in execute completes on this clock and leaves pc where
    // it is, at a head that is the pipes' own to refuse: an x87 or
    // repeated head is offered to them only while the pipe is empty.
    wire x_leaves = x_done && !x_fault && !x_control && !x_predicted &&
                    !(insn_bytes[7:3] == 5'b11011 || (insn_bytes[7:0] inside {8'h66,8'h9b,8'hf2,8'hf3}));
    // A write through the scalar port holds decode for that clock.
    wire port_busy = scalar_gpr_we || scalar_flags_we;
    wire held = HELD_BY_OWNER ? issue_hold : redirect_valid || port_busy;
    // A held decode issues nothing, so its view of execute may ignore the
    // redirect the hold already covers.
    wire x_issue_live = HELD_BY_OWNER ? x_valid && !x_wrong : x_live;
    wire x_issue_done = x_issue_live && (!x_wants || r_ready) && !x_half && !x_rmw_wait;
    // The registers execute writes on this edge. Decode takes their values from
    // execute, so an address does not wait for the write. ESP has its shadow.
    wire x_gives = x_live && x_done && !x_fault;
    assign x_gives_u = x_gives && xu.writes_reg ? mask(xud) & 8'hef : 8'd0;
    assign x_gives_v = x_gives && x_paired && xv.writes_reg ? mask(xvd) & 8'hef : 8'd0;
    wire x_issue_fault = x_issue_live && (x_stack_limit || (x_wants && r_ready && r_fault));
    // accept[i]: transit stage i takes a packet on this edge, or execute
    // for i = TRANSIT. A stage that holds a packet takes one only as its
    // own moves on.
    logic [TRANSIT:0] accept;
    always_comb begin
        accept[TRANSIT] = !x_valid || x_wrong || x_issue_done;
        for (int i = TRANSIT-1; i >= 0; i--) accept[i] = !t_valid[i] || accept[i+1];
    end
    assign packet_finish = issue;
    // The engine cuts the next head by packet_pair on the clock a packet
    // issues, for decode on the next, so that choice must not wait for the
    // check that U's store misses V's bytes. It pairs without that check.
    // In the rare packet the check splits, U issues alone, pc stays at V,
    // and the engine's head, cut after V, is not at pc: the engine cuts
    // the head at pc again, as it does behind a taken jump.
    assign packet_pair = pair_head;
    always_comb begin
        ud = reg_id(u.dst, u.byte_size);
        vd = reg_id(v.dst, v.byte_size);
        vpc = pc + {28'b0,u.len};
        v_fallthrough = vpc + {28'b0,v.len};
        u_terms = agu(u);
        v_terms = agu(v);
        u_addr = u_terms.sum + u_terms.carry;
        v_addr = v_terms.sum + v_terms.carry;
        // The packet's address. Only this one takes values from execute:
        // u_addr and v_addr choose pairs, which the next pc follows from.
        sent_base = newest(u.memory ? u.base : v.base, u.memory ? agu_gpr[u.base] : agu_gpr[v.base]);
        sent_index = newest(u.memory ? u.index : v.index, u.memory ? agu_gpr[u.index] : agu_gpr[v.index]);
        sent_terms = compress((u.memory ? u.base_used : v.base_used) ? sent_base : 0,
                              (u.memory ? u.index_used : v.index_used) ? sent_index << (u.memory ? u.scale : v.scale) : 0,
                              u.memory ? u.displacement : v.displacement);
        // u_addr - vpc from U's address terms, in a carry chain beside
        // u_addr's own rather than after it: -vpc is ~vpc + 1, and a
        // compressed carry has no bit 0, which takes the one.
        u_past_v = compress(u_terms.sum, u_terms.carry, ~vpc);
        u_from_v = u_past_v.sum + (u_past_v.carry | 32'd1);
        // Compared within the page, like the check on packets in flight: a
        // store through another linear alias of V's page still lands on V.
        // With one store, either region's first byte is inside the other iff
        // the store begins inside V, or at most its own size less one below
        // V. That second distance is the same difference negated: zero, or
        // -1 to -3, modulo the page.
        patches_v = u.memory && u.store &&
                    ((u_from_v[11:4] == 0 && u_from_v[3:0] < v.len) || u_from_v[11:0] == 0 ||
                     (&u_from_v[11:2] && !u.byte_size && (u.word_size ? u_from_v[1:0] == 3 : u_from_v[1:0] != 0)));
        // U must fit before pairing. Calculate the rest of the window
        // from U's length while the second instruction is being decoded.
        v_available = insn_count - {1'b0,u.len};
        // Execute evaluates V with U's flags, so any flag producer may pair
        // with a following conditional branch.
        // PUSH or POP of a register other than ESP pairs with an instruction
        // that has no memory operand and neither reads nor writes ESP. A
        // near CALL pairs in V the same way.
        stack_pair = u.stack_access ?
                     u.op == MOV && !v.stack_access && !v.reads[4] && !(v.writes_reg && vd == 4) &&
                     u.dst != 4 && (v.op inside {MOV, ADD, LOR, LAND, SUB, LXOR, CMP, TEST_OP, INC, DEC, LEA}) :
                     (v.op == CALL_NEAR || (v.op == MOV && v.dst != 4)) && !(u.writes_reg && ud == 4);
        // Two loads pair when they lie in one line and in different
        // dwords of it, so one line read answers both.
        load_pair = u.memory && v.memory && !u.store && !v.store && !u.stack_access && !v.stack_access &&
                    !(u.writes_reg && ud == 4);
        // Two POPs are two such loads, the second four bytes above the first.
        pop_pair = u.stack_access && v.stack_access && u.op == MOV && v.op == MOV && !u.store && !v.store &&
                   u.dst != 4 && v.dst != 4;
        // A PUSH followed by a PUSH or a near CALL is two dword stores, the
        // second four bytes below the first.
        push_pair = u.stack_access && v.stack_access && u.op == MOV && u.store && u.dst != 4 &&
                    ((v.op == MOV && v.store && v.dst != 4) || v.op == CALL_NEAR);
        // Two MOV stores pair when V stores an aligned dword in U's line and
        // U's bytes lie in another dword of it, so one line write takes
        // both; the Pentium pairs them perfectly only in different dwords
        // and banks (PENTOPT 10.2, 10.3).
        store_pair = u.memory && v.memory && u.store && v.store && !u.stack_access && !v.stack_access &&
                     u.op == MOV && v.op == MOV && !v.byte_size && !v.word_size;
        // Execute's writes, whether or not they land on this clock. U's
        // address must be read, not taken from execute, to be compared
        // with V's address or code.
        x_pending = x_valid && !x_wrong ? x_writes : 8'd0;
        pair_eligible = pair_enable && v.supported &&
                 !(u.memory && (u.store || v.memory) && |(x_pending & address_reads(u))) && !u.rmw && !v.rmw && !u.pushm && !v.pushm &&
                 (!(u.stack_access || v.stack_access) || stack_pair || pop_pair || push_pair) &&
                 !u.word_size &&
                 {1'b0,v.len} <= v_available &&
                 v.op != SHL && v.op != SHR && v.op != SAR && v.op != JMP_INDIRECT &&
                 (!(u.memory && v.memory) || load_pair || pop_pair || push_pair || store_pair) && u.op != JCC && u.op != JMP && u.op != JMP_INDIRECT &&
                 !(u.writes_reg && (v.reads[ud] || (v.writes_reg && ud == vd))) &&
                 !((v.op == ADC || v.op == SBB) && u.op != MOV && u.op != LEA);
        // A V memory operand requires non-memory U, so U's code-store
        // overlap check cannot affect this choice.
        memory_in_v = pair_eligible && v.memory && !u.memory;
        stack_in_v = pair_eligible && v.stack_access;
        stack_issue = u.stack_access || stack_in_v;
        ds = u.stack_access ? u : v;
        step_in_v = pair_eligible && esp_step(v);
        // An address may not use a register a packet in flight has yet to
        // write, unless execute gives its value on this clock. LEAVE takes
        // ESP from EBP as read. Stack adjustments are already in the ESP
        // shadow, which a write of ESP as a register replaces only when it
        // commits, so a stack packet waits for that as an address does. A
        // PUSH m also takes its store address from ESP.
        in_flight = u.op == LEAVE_FRAME ? x_pending : x_pending & ~(x_gives_u | x_gives_v);
        control_ahead = x_valid && !x_wrong && x_control;
        for (int i = 0; i < TRANSIT; i++) if (t_valid[i]) begin
            in_flight |= t[i].writes;
            control_ahead |= t[i].control;
        end
        reads = (u.memory ? address_reads(u) | (u.pushm ? 8'h10 : 8'd0) : 8'd0) |
                (memory_in_v ? address_reads(v) : 8'd0) | (stack_issue || esp_step(u) || step_in_v ? 8'h10 : 8'd0);
        hazard = |(in_flight & reads);
        // pc holds at a return or indirect transfer until it commits, so
        // nothing issues behind one.
        issue = !reset && !held && !advance_external && !stopped &&
                {1'b0,u.len} <= insn_count && u.supported && !hazard && !control_ahead && accept[0];
        // The second load's address must be final, and read.
        one_line = u_addr[31:4] == v_addr[31:4] && u_addr[3:2] != v_addr[3:2] &&
                   in_line(u, u_addr[3:0]) && in_line(v, v_addr[3:0]);
        settled = !(|((in_flight | x_pending) & address_reads(v)));
        pop_dual = pair_eligible && pop_pair && u_addr[3:0] <= 8 && settled;
        push_dual = pair_eligible && push_pair && u_addr[3:0] >= 4 && settled && !patches_v;
        store_dual = pair_eligible && store_pair && settled && v_addr[1:0] == 0 &&
                     u_addr[31:4] == v_addr[31:4] && u_addr[3:2] != v_addr[3:2] &&
                     (u.byte_size || (u.word_size ? u_addr[1:0] != 3 : u_addr[1:0] == 0));
        dual = (pair_eligible && load_pair && one_line && settled) || pop_dual || push_dual || store_dual;
        paired = pair_eligible && !patches_v && (!(load_pair || pop_pair || push_pair || store_pair) || dual);
        // The same choice for the engine's head, without patches_v.
        pair_head = pair_eligible && (!(load_pair || pop_pair || push_pair || store_pair) ||
                                      (load_pair && one_line && settled) || pop_dual ||
                                      (push_pair && u_addr[3:0] >= 4 && settled) || store_dual);
        // A stack transfer is at ESP, four below it, or at EBP for LEAVE. Its
        // limit check and the ESP it leaves come from those registers
        // rather than from the address adder.
        stack_base = stack_issue && ds.op == LEAVE_FRAME ? agu_gpr[5] : d_esp;
        stack_limit = stack_issue && (ds.store ? stack_base >= 32'd1 && stack_base <= 32'd3 :
                                                 stack_base > 32'hffff_fffc);
        stack_delta = esp_step(u) ? (u.op == SUB ? -u.imm : u.imm) :
                      step_in_v ? (v.op == SUB ? -v.imm : v.imm) :
                      ds.store ? (push_dual ? -32'd8 : -32'd4) :
                      (u.op == RET_NEAR ? {15'd0, ({1'b0, u.imm[15:0]} + 17'd4)} :
                       (pop_dual ? 32'd8 : 32'd4));
        stack_next = stack_base + stack_delta;
        // Returns and indirect transfers resolve in execute. A conditional
        // branch is predicted by a two-bit counter selected by its packet's
        // address.
        control = u.op inside {RET_NEAR, JMP_INDIRECT, CALL_INDIRECT};
        jcc_packet = u.op == JCC || (paired && v.op == JCC);
        predict_taken = pc_counter[1];
        u_branch_target = vpc + u.imm;
        v_branch_target = v_fallthrough + v.imm;
        nextpc = vpc;
        if (u.op == JMP || u.op == CALL_NEAR || (u.op == JCC && predict_taken)) nextpc = u_branch_target;
        if (paired) nextpc = v.op == JMP || v.op == CALL_NEAR || (v.op == JCC && predict_taken) ?
                             v_branch_target : v_fallthrough;
    end

    // A relative transfer decode will take, whether or not its packet can
    // issue on this clock, names its target line for fetch to read early.
    // V is named only behind a U that falls through.
    logic u_follows, v_follows;
    always_comb begin
        u_follows = u.op == JMP || u.op == CALL_NEAR || (u.op == JCC && predict_taken);
        v_follows = v.op == JMP || v.op == CALL_NEAR || (v.op == JCC && predict_taken);
        fetch_target_valid = u.supported && {1'b0,u.len} <= insn_count &&
                             (u_follows || (v_follows && v.supported && {1'b0,v.len} <= v_available &&
                                            !(u.op inside {JCC, RET_NEAR, JMP_INDIRECT, CALL_INDIRECT})));
        fetch_target = u_follows ? u_branch_target[11:4] : v_branch_target[11:4];
    end

    // The packet at pc steps to the next one on this clock, in order or by a
    // jump decode follows. The jump of each packet is kept at the address of
    // the packet before it, in block RAM read at pc like the counters. It is
    // written a clock after the jump, when pc is its target.
    typedef struct packed { logic valid, always_taken; logic [11:0] target; } jump_t;
    (* ramstyle = "M20K, no_rw_check" *) jump_t jump_after [1024];
    initial for (int i = 0; i < 1024; i++) jump_after[i] = '0;
    jump_t jump_q, jump_new;
    logic prior_known, learn, learn_jumps, learn_always, learn_near;
    logic [31:0] prior_pc, learn_from;
    logic [9:0] learn_at;
    wire breaks = kill || (enter && control);
    wire steps = (enter || advance_external) && !breaks;
    wire jumps_always = paired ? v.op inside {JMP, CALL_NEAR} : u.op inside {JMP, CALL_NEAR};
    wire jumps = jumps_always || ((paired ? v.op == JCC : u.op == JCC) && predict_taken);
    always_comb jump_new = '{valid: learn_jumps && learn_near && pc[31:12] == learn_from[31:12],
                             always_taken: learn_always, target: pc[11:0]};
    always_ff @(posedge clk) begin
        jump_q <= jump_after[pc_next[9:0]];
        if (learn) jump_after[learn_at] <= jump_new;
        if (steps) begin
            prior_pc <= pc;
            learn_from <= pc;
            learn_at <= prior_pc[9:0];
            learn_near <= prior_pc[31:12] == pc[31:12];
            learn_jumps <= enter && jumps;
            learn_always <= jumps_always;
        end
        learn <= !reset && steps && prior_known;
        prior_known <= !reset && !breaks && (steps || prior_known);
    end
    assign {jump_valid, jump_always, jump_target} = jump_q;
    assign jump_likely = pc_counter[1];

    // Execute stage. Operands are read here, after every older packet has
    // committed; only the address was formed in decode.
    wire x_taken = branch_taken(x_paired ? xv.cc : xu.cc, x_paired ? ru.flags : eflags);
    assign mispredict = x_done && !x_fault && x_predicted && x_taken != x_predicted_taken;
    logic [31:0] resolved;
    always_comb begin
        ru = execute(xu, eflags, 1'b1, r_data);
        rv = execute(xv, ru.flags, 1'b0, x_dual ? r_second : r_data);
    end
    always_comb begin
        xud = reg_id(xu.dst, xu.byte_size);
        xvd = reg_id(xv.dst, xv.byte_size);
        xm = x_memory_in_v ? xv : xu;
        // The request itself, from the clock after its announcement.
        mem_valid = x_live && x_wants && (!x_early || x_probed);
        mem_write = mem_valid && ((xm.store && !xm.pushm) || x_store);
        mem_commit = mem_valid && (store_commit || rmw_commit);
        mem_write_intent = mem_valid && xm.rmw && !x_store;
        mem_be = enables(xm);
        mem_addr = xu.pushm && x_store ? x_esp : x_addr;
        mem_wdata = x_store ? x_rmw_value : (xu.op == CALL_NEAR || xu.op == CALL_INDIRECT) ? x_vpc :
                    xm.op == CALL_NEAR ? x_next : xm.immediate ? xm.imm :
                    (x_memory_in_v ? rv.src_val : ru.src_val);
        mem_second_wdata = xv.op == CALL_NEAR ? x_next : xv.immediate ? xv.imm : rv.src_val;
        case (xu.op)
            RET_NEAR: resolved = r_data;
            JMP_INDIRECT: resolved = xu.memory ? r_data : ru.a_val;
            CALL_INDIRECT: resolved = ru.src_val;
            default: resolved = x_taken ? x_target : x_next;
        endcase
    end

    // A store in execute against the younger packets in the stages, by
    // offset within the page, which a linear address shares with its
    // physical one whatever the mapping. An early load of a dword the store
    // writes may have been read before the store and is void, as every
    // early load in flight is on early_void. A packet whose own bytes the
    // store may reach was decoded from the bytes before it: when the store
    // commits, every younger packet is dropped and decode resumes behind
    // the store. The first of two stores answered singly leaves execute
    // before its packet does, and x_patched remembers what it reached.
    wire x_storing = x_valid && !x_wrong && x_mem && (xm.store || xu.rmw);
    wire [11:0] store_at = xu.pushm ? x_esp[11:0] : x_addr[11:0];
    wire [4:0] store_end = {1'b0,store_at[3:0]} + (xu.pushm || mem_be[2] ? 5'd3 : {4'd0,mem_be[1]});
    logic [TRANSIT-1:0] stale_now;
    logic x_patches, x_patched, head_stale;
    // The dwords of its line the store writes. One running past the line's
    // end also writes the first of the next.
    wire [3:0] store_dwords = (4'b0001 << store_at[3:2]) | (store_end[4] ? 4'b0000 : 4'b0001 << store_end[3:2]) |
                              (x_dual ? 4'b0001 << x_second[3:2] : 4'b0000);
    function automatic logic beside(input logic [7:0] line, input logic [3:0] dwords);
        logic [7:0] apart = line - store_at[11:4];
        return early_void ||
               (x_storing && ((apart == 0 && |(dwords & store_dwords)) || (apart == 1 && store_end[4] && dwords[0])));
    endfunction
    // A pair of stores is taken as its whole line.
    wire [11:0] store_from = x_dual ? {store_at[11:4],4'd0} : store_at;
    always_comb begin
        x_patches = 0;
        head_stale = beside(head.addr[11:4], head.dwords);
        for (int i = 0; i < TRANSIT; i++) begin
            logic [11:0] past;
            logic [4:0] length;
            // The store begins inside the packet, or at most its own size
            // less one before it.
            past = store_from - t[i].pc[11:0];
            length = {1'b0,t[i].u.len} + (t[i].paired ? {1'b0,t[i].v.len} : 5'd0);
            stale_now[i] = beside(t[i].addr[11:4], t[i].dwords);
            if (x_storing && t_valid[i] &&
                ((past[11:5] == 0 && past[4:0] < length) || (x_dual ? &past[11:4] : &past[11:2]))) x_patches = 1;
        end
    end

    // The write to ESP on this edge, from either stage's owner.
    logic esp_we;
    logic [31:0] esp_data;
    wire x_commit = x_done && !x_fault;
    wire refetch = x_commit && (x_patches || x_patched);
    // Decode resumes behind a packet that drops those after it: where its
    // branch resolves, at the target of its jump or call, or after it.
    wire operation_t x_last_op = x_paired ? xv.op : xu.op;
    wire [31:0] x_resume = x_predicted ? resolved : x_last_op inside {JMP, CALL_NEAR} ? x_target : x_next;
    // Everything younger than the packet in execute leaves the pipe.
    wire kill = x_fault || mispredict || refetch || redirect_valid;
    wire x_stack_write = xm.stack_access && !(xu.writes_reg && xud == 4);
    always_comb begin
        esp_we = 0;
        esp_data = x_esp;
        if (scalar_gpr_we && scalar_gpr_addr == 4) begin
            esp_we = 1;
            esp_data = scalar_gpr_data;
        end else if (x_commit && x_stack_write) esp_we = 1;
        else if ((x_commit || (x_fault && x_memory_in_v)) && xu.writes_reg && xud == 4) begin
            esp_we = 1;
            esp_data = ru.value;
        end else if (x_commit && x_paired && xv.writes_reg && xvd == 4) begin
            esp_we = 1;
            esp_data = rv.value;
        end
    end

    wire enter = issue && !x_issue_fault;
    // The packet in the last stage moves into execute on this edge.
    wire x_take = last_valid && accept[TRANSIT];
    logic [31:0] last_vpc, last_next, last_target;
    logic [3:0] head_last;
    logic stage_announce;
    packet_t waiting;
    decoded_t tm;
    // The oldest packet still to send its early load.
    logic [TRANSIT-1:0] sending;
    always_comb begin
        sending = '0;
        for (int i = 0; i < TRANSIT; i++) if (t_valid[i] && t_unsent[i]) sending = TRANSIT'(1) << i;
        if (!send_free) sending = '0;
    end
    assign from_stage = |(t_valid & t_unsent);
    // The second clock after a load's announcement is the first on which
    // the read is free again if that load hit, and is tried. If it missed,
    // the read is free when it is answered.
    wire last_stores = plain_store(last.u.memory ? last.u : last.v);
    assign load_announce = early_bad || (x_take && !x_issue_fault && !redirect_valid && last.mem && last.early &&
                                         t_unsent[TRANSIT-1]);
    assign send_free = !load_announce && !load_announced[0] &&
                       !(mem_valid && !mem_write && !mem_ready && !load_announced[1]);
    always_comb begin
        // One instruction of a packet has a memory operand. Whether V joins
        // the packet decides if its operand is used, not which address is sent.
        dm = u.memory ? u : v;
        head = '0;
        head.u = u;
        head.v = v;
        head.paired = paired;
        head.memory_in_v = memory_in_v;
        head.dual = paired && (load_pair || pop_pair || push_pair || store_pair);
        head.mem = !stack_limit && (u.memory || memory_in_v);
        head.stack_limit = stack_limit;
        head.control = control;
        head.predicted = jcc_packet;
        head.predicted_taken = predict_taken;
        head.counter = pc_counter;
        // A load, the read of a read-modify-write or of a PUSH m, or a
        // store, which is sent for its promise.
        head.early = head.mem;
        // LEA has no immediate, and execute adds its displacement from there.
        head.u.displacement = '0;
        head.v.displacement = '0;
        if (u.op == LEA) head.u.imm = u.displacement;
        if (v.op == LEA) head.v.imm = v.displacement;
        head.v.word_size = 1'b0;
        head.v.byte_src = 1'b0;
        head.v.word_src = 1'b0;
        head.v.rmw = 1'b0;
        head.v.pushm = 1'b0;
        head.v.rotate_right = 1'b0;
        head.v.shift_count = 5'd0;
        head.second = push_pair ? u_addr[3:0] - 4'd4 : pop_pair ? u_addr[3:0] + 4'd4 : v_addr[3:0];
        head.pc = pc;
        head.addr = sent_terms.sum + sent_terms.carry;
        head.esp = stack_next;
        head_last = head.addr[3:0] + ((dm.byte_size || dm.byte_src) ? 4'd0 : (dm.word_size || dm.word_src) ? 4'd1 : 4'd3);
        head.dwords = (4'b0001 << head.addr[3:2]) | (4'b0001 << head_last[3:2]) |
                      (head.dual ? 4'b0001 << head.second[3:2] : 4'b0000);
        head.writes = (u.writes_reg && !esp_step(u) ? mask(ud) : 8'd0) |
                      (paired && v.writes_reg && !esp_step(v) ? mask(vd) : 8'd0);
        // One early load is sent on a clock, and they are sent in packet
        // order, so their answers come in that order. It has no effect its
        // packet does not confirm in execute, so it is sent whatever is
        // ahead of it: as its packet leaves decode, or from the stage the
        // packet has reached if it could not be sent then.
        waiting = '0;
        tm = '0;
        for (int i = 0; i < TRANSIT; i++) if (t_valid[i] && t_unsent[i]) begin
            waiting = t[i];
            tm = t[i].u.memory ? t[i].u : t[i].v;
        end
        // A store reads nothing, so it is sent whether or not the read is
        // free, and one that cannot be sent in its turn is not sent at all.
        head_send = enter && head.early && !from_stage && (send_free || plain_store(dm)) && !mispredict && !refetch;
        early_announce = head_send || (from_stage && send_free);
        early_terms = compress(sent_terms.sum, sent_terms.carry, announce_base);
        if (from_stage) early_terms = '{sum: waiting.addr, carry: announce_base};
        early_addr = early_terms.sum + early_terms.carry;
        early_be = enables(from_stage ? tm : dm);
        early_write = !from_stage && plain_store(dm);
        early_intent = from_stage ? tm.rmw : dm.rmw;
        early_dual = from_stage ? waiting.dual : head.dual;
        early_second = from_stage ? waiting.second : head.second;

        // What the stages did not carry is formed as the packet enters execute.
        last_vpc = last.pc + {28'b0,last.u.len};
        last_next = last.paired ? last_vpc + {28'b0,last.v.len} : last_vpc;
        last_target = last_next + (last.paired ? last.v.imm : last.u.imm);
        // A transfer with no early answer is announced as its packet enters
        // execute, behind a packet completing on this clock, and requested
        // from the next. The announcement is void if that packet drops
        // everything behind it. A load whose early answer is no hit is
        // announced from execute on the clock that answer is read. Nothing
        // enters while a read-modify-write is in execute, and its store is
        // announced from registers on the clock between read and write. A
        // PUSH m announces its store as its read completes, at the ESP it
        // leaves, which execute already holds.
        lm = last.u.memory ? last.u : last.v;
        stage_announce = x_take && !x_issue_fault && !redirect_valid && last.mem &&
                         (!last.early || t_unsent[TRANSIT-1] || last_stores);
        // A read-modify-write whose read was answered early announces its
        // store on that clock, as a PUSH m does, and has no clock between.
        announce = stage_announce || early_bad || (x_live && x_gap) || (x_read_back && (xu.pushm || early_good));
        announce_void = mispredict || refetch;
        announce_write = !early_bad && (x_gap || x_push_read || x_rmw_read || last_stores);
        announce_write_intent = early_bad ? xu.rmw : !(x_gap || x_push_read || x_rmw_read) && last.u.rmw;
        announce_addr = (early_bad || x_gap || x_rmw_read ? x_addr : x_push_read ? x_esp : last.addr) + announce_base;
        announce_be = early_bad || x_gap || x_rmw_read ? mem_be : x_push_read ? 4'b1111 : enables(lm);
        announce_pair = early_bad ? x_dual : stage_announce && last.dual;
        announce_second = early_bad ? x_second : last.second;
    end
    always_ff @(posedge clk) begin
        retire_count <= 0;
        if (reset) begin
            pc <= 0;
            eflags <= 2;
            stopped <= 0;
            stop_reason <= 0;
            retire_pc0 <= 0;
            retire_pc1 <= 0;
            x_valid <= 0;
            x_gap <= 0;
            x_store <= 0;
            x_early <= 0;
            x_wrong <= 0;
            x_promised <= 0;
            x_counter_reg <= 2'd1;
            committed <= 0;
            load_announced <= '0;
            t_valid <= '0;
            due <= '0;
            kept_count <= '0;
            kept_first <= '0;
            kept_free <= '0;
            d_esp <= 0;
            for (int i = 0; i < 8; i++) gpr[i] <= 0;
        end else begin
            if (x_done || redirect_valid || x_wrong) x_valid <= 0;
            if (early_now) x_early <= 0;
            x_promised <= x_read_back && xu.rmw && early_good;
            committed <= mem_commit;
            load_announced <= {load_announced[0],load_announce};
            // An answer waits unless execute reads it as it comes.
            if (kill) begin
                due <= '0;
                kept_count <= '0;
                kept_first <= '0;
                kept_free <= '0;
            end else begin
                due <= {due[EARLY_CLOCKS-2:0],early_announce};
                for (int i = 0; i < TRANSIT; i++) begin
                    if (arrive && !early_passes && 32'(kept_free) == i) kept[i] <= arriving;
                end
                kept_count <= kept_count + $bits(kept_count)'(arrive && !early_passes) - $bits(kept_count)'(early_taken);
                if (arrive && !early_passes) kept_free <= 32'(kept_free) == TRANSIT-1 ? '0 : kept_free + 1'b1;
                if (early_taken) kept_first <= 32'(kept_first) == TRANSIT-1 ? '0 : kept_first + 1'b1;
            end
            if (x_take || x_done || !x_live) begin
                x_gap <= 0;
                x_store <= 0;
            end else if (x_read_back) begin
                x_gap <= !xu.pushm && !early_good;
                x_store <= xu.pushm || early_good;
                x_rmw_value <= xu.pushm ? r_data : ru.value;
                x_rmw_flags <= {ru.flags[11], ru.flags[7], ru.flags[6], ru.flags[4], ru.flags[2], ru.flags[0]};
            end else if (x_gap) begin
                x_gap <= 0;
                x_store <= 1;
            end
            if (scalar_gpr_we || ((x_fault ? x_memory_in_v : ((x_live && x_half) || x_done)) && xu.writes_reg))
                gpr[scalar_gpr_we ? scalar_gpr_addr : xud] <= scalar_gpr_we ? scalar_gpr_data : ru.value;
            if (x_fault) begin
                stopped <= 1;
                stop_reason <= 2;
                pc <= x_pc;
                if (x_memory_in_v) begin
                    eflags <= ru.flags & ~32'h0001_0000;
                    retire_count <= 1;
                    retire_pc0 <= x_pc;
                    pc <= x_vpc;
                end
            end else if (x_live && x_half) begin
                x_patched <= x_patches;
                // The first of two stack transfers moves ESP by itself. The
                // shadow and x_esp already hold where the second leaves it.
                if (xu.stack_access) gpr[4] <= xu.store ? x_addr : x_addr + 32'd4;
                eflags <= ru.flags & ~32'h0001_0000;
                retire_count <= 1;
                retire_pc0 <= x_pc;
                xu <= xv;
                x_paired <= 0;
                x_dual <= 0;
                x_pc <= x_vpc;
                x_vpc <= x_next;
                x_addr[3:0] <= x_second;
            end else if (x_done) begin
                // POP ESP uses the popped value already written by U.
                if (x_paired && xv.writes_reg) gpr[xvd] <= rv.value;
                if (x_stack_write) gpr[4] <= x_esp;
                if (x_store)
                    eflags <= {eflags[31:17], 1'b0, eflags[15:12], x_rmw_flags[5], eflags[10:8],
                               x_rmw_flags[4:3], eflags[5], x_rmw_flags[2], eflags[3],
                               x_rmw_flags[1], eflags[1], x_rmw_flags[0]};
                else
                    eflags <= (x_paired ? rv.flags : ru.flags) & ~32'h0001_0000;
                retire_count <= x_paired ? 2 : 1;
                retire_pc0 <= x_pc;
                retire_pc1 <= x_vpc;
                if (x_control) pc <= resolved;
                else if (mispredict || refetch) pc <= x_resume;
            end
            if (x_take) begin
                x_valid <= 1;
                x_patched <= 0;
                x_wrong <= kill;
                xu <= last.u;
                xv <= last.v;
                x_paired <= last.paired;
                x_memory_in_v <= last.memory_in_v;
                x_dual <= last.dual;
                x_second <= last.second;
                x_mem <= last.mem;
                x_stack_limit <= last.stack_limit;
                x_control <= last.control;
                x_predicted <= last.predicted;
                x_predicted_taken <= last.predicted_taken;
                x_counter_reg <= (direction_write && last.pc[8:0] == x_pc[8:0]) ? counted : last.counter;
                x_early <= last.early && !t_unsent[TRANSIT-1];
                x_stale <= last.stale || stale_now[TRANSIT-1];
                x_pc <= last.pc;
                x_vpc <= last_vpc;
                x_addr <= last.addr;
                x_next <= last_next;
                x_target <= last_target;
                x_esp <= last.esp;
                x_writes <= last.writes;
            end
            for (int i = 0; i < TRANSIT; i++) begin
                if (kill) t_valid[i] <= 0;
                else if (accept[i]) begin
                    if (i == 0) begin
                        t_valid[i] <= enter;
                        t[i] <= head;
                        t[i].counter <= (direction_write && head.pc[8:0] == x_pc[8:0]) ? counted : head.counter;
                        t[i].stale <= head_stale;
                        t[i].early <= head.early && (head_send || !plain_store(dm));
                        t_unsent[i] <= head.early && !head_send && !plain_store(dm);
                    end else begin
                        t_valid[i] <= t_valid[i-1];
                        t[i] <= t[i-1];
                        t[i].counter <= (direction_write && t[i-1].pc[8:0] == x_pc[8:0]) ? counted : t[i-1].counter;
                        t[i].stale <= stale_now[i-1] || (t[i-1].stale && !sending[i-1]);
                        t_unsent[i] <= t_unsent[i-1] && !sending[i-1];
                    end
                end else begin
                    if (direction_write && t[i].pc[8:0] == x_pc[8:0]) t[i].counter <= counted;
                    t[i].stale <= stale_now[i] || (t[i].stale && !sending[i]);
                    if (sending[i]) t_unsent[i] <= 0;
                end
            end
            if (enter) begin
                if (!control && !mispredict && !refetch) pc <= nextpc;
            end else if (!stopped && t_valid == 0 && (!x_valid || x_leaves) && !redirect_valid && !advance_external &&
                         !port_busy && !u.supported && {1'b0,u.len} <= insn_count) begin
                stopped <= 1;
                stop_reason <= 1;
            end
            // Dropping the packets in flight returns the shadow to the ESP
            // execute leaves. Otherwise a stack packet leaving decode
            // advances it at once, and a write of ESP as a register, which no
            // stack packet is behind, replaces it.
            if (kill) d_esp <= esp_we ? esp_data : gpr[4];
            else if (enter && (esp_step(u) || (paired && step_in_v) || (stack_issue && !(u.writes_reg && ud == 4))))
                d_esp <= stack_next;
            else if (esp_we && !(x_commit && (x_stack_write || esp_step(xu) || (x_paired && esp_step(xv))))) d_esp <= esp_data;

            if (scalar_flags_we) eflags <= scalar_flags_data;
            else if (advance_external) eflags[16] <= 0;
            if (redirect_valid || advance_external) begin
                pc <= redirect_pc;
                stopped <= 0;
                stop_reason <= 0;
            end
        end
    end
    // The values pc and x_pc take on the next edge, in the order the
    // block above assigns them.
    always_comb begin
        pc_next = pc;
        if (reset) pc_next = 0;
        else begin
            if (x_fault) pc_next = x_memory_in_v ? x_vpc : x_pc;
            else if (x_done && x_control) pc_next = resolved;
            else if (x_done && (mispredict || refetch)) pc_next = x_resume;
            if (enter && !control && !mispredict && !refetch) pc_next = nextpc;
            if (redirect_valid || advance_external) pc_next = redirect_pc;
        end
    end
    // A resolved branch counts toward its own direction, saturating.
    assign direction_write = !reset && x_done && !x_fault && x_predicted;
    wire [1:0] counted = x_taken ? (x_counter == 2'd3 ? 2'd3 : x_counter + 2'd1) :
                                   (x_counter == 2'd0 ? 2'd0 : x_counter - 2'd1);
    always_ff @(posedge clk) begin
        if (direction_write)
            direction_at_pc[x_pc[8:0]] <= counted;
        pc_counter_q <= direction_at_pc[pc_next[8:0]];
        written_counter <= counted;
        pc_written <= direction_write && x_pc[8:0] == pc_next[8:0];
    end
`ifndef SYNTHESIS
    function automatic logic [31:0] plain_agu(input decoded_t d);
        return (d.base_used ? agu_gpr[d.base] : 0) +
               (d.index_used ? agu_gpr[d.index] << d.scale : 0) + d.displacement;
    endfunction
    logic [8:0] pc_read;
    logic read_once = 0;
    always_ff @(posedge clk) begin
        pc_read <= pc_next[8:0];
        read_once <= 1;
    end
    // The counter RAM was read at the address pc now holds, and the carried
    // counter matches what a table of flops would hold at x_pc.
    logic [1:0] direction_reference [512];
    initial for (int i = 0; i < 512; i++) direction_reference[i] = 2'd1;
    always_ff @(posedge clk) begin
        if (direction_write) direction_reference[x_pc[8:0]] <= counted;
        if (read_once && !reset) begin
            assert (pc_read == pc[8:0]);
            assert (pc_counter == direction_reference[pc[8:0]]);
            assert (!x_valid || x_wrong || !x_predicted || x_counter == direction_reference[x_pc[8:0]]);
        end
    end
    // Why execute holds no packet, for a bench to count: the reason decode
    // issued nothing crosses the stages in the missing packet's place.
    typedef enum logic [2:0] {NO_GAP, GAP_HELD, GAP_FETCH, GAP_FOREIGN, GAP_CONTROL, GAP_ADDRESS, GAP_DROPPED} gap_t;
    gap_t decode_gap, t_gap [TRANSIT], execute_gap;
    always_comb begin
        if (enter) decode_gap = NO_GAP;
        else if (reset || held || advance_external || stopped) decode_gap = GAP_HELD;
        else if ({1'b0,u.len} > insn_count) decode_gap = GAP_FETCH;        // bytes missing or withheld
        else if (!u.supported) decode_gap = GAP_FOREIGN;                   // another owner's instruction
        else if (control_ahead) decode_gap = GAP_CONTROL;                  // behind a return or indirect transfer
        else if (hazard) decode_gap = GAP_ADDRESS;                         // an address register still in flight
        else decode_gap = GAP_HELD;
    end
    always_ff @(posedge clk) begin
        for (int i = 0; i < TRANSIT; i++) begin
            if (reset) t_gap[i] <= GAP_HELD;
            else if (kill) t_gap[i] <= GAP_DROPPED;
            else if (accept[i]) t_gap[i] <= i == 0 ? decode_gap : t_gap[i-1];
        end
        if (reset) execute_gap <= GAP_HELD;
        else if (accept[TRANSIT]) execute_gap <= kill ? GAP_DROPPED : t_gap[TRANSIT-1];
    end
    // Execute holds a packet that does not complete on this clock: it waits
    // for a transfer, a store if execute_stores.
    wire execute_waits = x_valid && !x_wrong && !x_done && !x_fault;
    wire execute_stores = x_gap || x_store || (xm.store && !xm.pushm);
    // A transfer execute completes on this clock, perhaps two in one line.
    wire transfer_done = x_live && x_wants && r_ready && !r_fault;
    wire transfer_two = x_dual && r_pair;
    // The scalar sequencer and x87 unit own the register file only while
    // the pipe is empty, when the ESP shadow equals the architectural ESP.
    always_ff @(posedge clk) if (!reset) begin
        assert (busy || d_esp == gpr[4]);
        assert (!busy || !(scalar_gpr_we || scalar_flags_we || advance_external));
        assert (!memory_in_v || paired);
        assert (paired == (pair_head && !patches_v));
        // The compressed terms give the plain sums, and the one difference
        // the two-sided overlap test.
        assert (u_addr == plain_agu(u) && v_addr == plain_agu(v));
        assert (patches_v == (u.memory && u.store &&
                              ((12'(u_addr - vpc) < {8'b0,v.len}) ||
                               (12'(vpc - u_addr) < (u.byte_size ? 12'd1 : u.word_size ? 12'd2 : 12'd4)))));
        assert (load_announce == (announce && !announce_write));
        // A store is committed on the clock after its announcement, and a
        // reply never comes with the answer a store has yet to read.
        assert (!mem_commit || (mem_write && !committed && !redirect_valid));
        assert (!(x_valid && !x_wrong && x_early && x_probed) || early_now);
        assert (from_stage || early_addr == announce_base + head.addr);
        // With nothing taken from execute the address sent is the one read.
        assert (|(x_pending & address_reads(u.memory ? u : v)) || !(u.memory || v.memory) ||
                head.addr == (u.memory ? u_addr : v_addr));
        // pc holds at a return or indirect transfer until it commits, so the
        // head decode shows is that packet's own and the pipes never refuse it.
        assert (!(x_valid && x_control && !x_wrong) || pc == x_pc);
        assert (!HELD_BY_OWNER || issue_hold || !(redirect_valid || port_busy));
        // An early answer has come by the time its packet is in execute.
        assert (!(x_valid && !x_wrong && x_early) || (x_mem && (kept_any || |due)));
        assert (kill || !(arrive && !early_now) || 32'(kept_count) < TRANSIT);
    end
`endif
endmodule

// Used only for the registered AT packet. Do not feed execution or
// availability into this early length calculation.
module pcp5_u_length (
    input wire [39:0] bytes,
    output wire [3:0] u_length
);
    typedef struct packed {
        logic has_sib, disp8, disp32;
        logic [2:0] bytes;
    } address_shape_t;

    function automatic address_shape_t address_shape(input logic [7:0] modrm, sib);
        address_shape_t shape;
        logic [1:0] mode;
        logic [2:0] rm;
        mode = modrm[7:6];
        rm = modrm[2:0];
        shape.has_sib = mode != 3 && rm == 4;
        shape.disp8 = mode == 1;
        shape.disp32 = mode == 2 || (mode == 0 && (rm == 5 || (shape.has_sib && sib[2:0] == 5)));
        // SIB and disp8 each add one byte. Disp32 adds four and is exclusive with disp8.
        shape.bytes = {shape.disp32,shape.has_sib && shape.disp8,shape.has_sib ^ shape.disp8};
        return shape;
    endfunction

    // Length drives V alignment and fetch before the execution fields are ready.
    // Count the identifying bytes of unsupported scalar side exits here too.
    function automatic logic [3:0] instruction_length(input logic [31:0] header, input logic operand_prefix);
        logic arithmetic, escaped, repeated, test_group;
        logic primary_modrm, extended_modrm;
        logic two_head_bytes, three_head_bytes, moffs, byte_immediate, wide_immediate;
        logic [7:0] op, second, third, fourth;
        logic [2:0] head_bytes, address_bytes, immediate_and_prefix, sum_bits, carry_bits;
        address_shape_t addr_shape;
        {fourth,third,second,op} = header;
        arithmetic = op[7:6] == 0 && op[2:0] < 6;
        escaped = op == 8'h0f;
        repeated = op inside {8'hf2,8'hf3};
        test_group = op[7:1] == 7'h7b && second[5:3] == 0;

        primary_modrm = (arithmetic && !op[2]) || op[7:2] == 6'h22 || op[7:1] == 7'h43 ||
                        (op inside {8'h8d,8'h8f,8'hc6,8'hc7,8'hc1,8'hd1,8'h80,8'h81,8'h83,8'h84,8'h85}) ||
                        (op[7:1] == 7'h7f && (second[5:4] == 0 || (op[0] && (second[5:3] == 4 || second[5:3] == 6)))) ||
                        test_group;
        extended_modrm = escaped && (second[7:4]==4'h9 || second inside {8'hb6,8'hb7,8'hbc,8'hbd,8'hbe,8'hbf});
        addr_shape = address_shape(escaped ? third : second, escaped ? fourth : third);
        address_bytes = (primary_modrm || extended_modrm) ? addr_shape.bytes : 3'd0;

        moffs = op[7:2] == 6'h28;
        // FXCH is counted too: it pairs behind an x87 instruction.
        two_head_bytes = primary_modrm || escaped || repeated ||
                         (op inside {8'hc2,8'hc0,8'hd0,8'hd2,8'hd3,8'hf6,8'hf7,8'hfe,8'hff}) ||
                         (op == 8'hd9 && second[7:3] == 5'b11001);
        three_head_bytes = op == 8'hc2 || (repeated && second == 8'h66 && !operand_prefix) ||
                           (escaped && (extended_modrm || second[7:4] == 4'h9 ||
                            (second inside {8'ha4,8'ha5,8'hac,8'had,8'hba}) || (second & 8'he7) == 8'ha3));
        // The three-byte forms also set two_head_bytes. MOV moffs has a fixed 32-bit offset.
        head_bytes = {moffs,two_head_bytes,three_head_bytes || !two_head_bytes};

        byte_immediate = (arithmetic && op[2] && !op[0]) || op[7:4] == 4'h7 || op[7:3] == 5'h16 ||
                         op[7:2] == 6'h38 ||
                         (op inside {8'h6a,8'hc6,8'hc1,8'h80,8'h83,8'ha8,8'heb}) ||
                         (test_group && !op[0]);
        wide_immediate = (arithmetic && op[2] && op[0]) || op[7:3] == 5'h17 ||
                         (op inside {8'h68,8'he8,8'hc7,8'h81,8'ha9,8'he9}) ||
                         (test_group && op[0]) || (escaped && second[7:4] == 4'h8);
        immediate_and_prefix = {wide_immediate && !operand_prefix,
                                operand_prefix && (byte_immediate || wide_immediate),
                                byte_immediate ^ operand_prefix};
        // Reduce three parallel byte counts to one carry-propagating addition.
        sum_bits = head_bytes ^ address_bytes ^ immediate_and_prefix;
        carry_bits = (head_bytes & address_bytes) | (head_bytes & immediate_and_prefix) |
                     (address_bytes & immediate_and_prefix);
        return {1'b0,sum_bits} + {carry_bits,1'b0};
    endfunction

    wire operand_prefix = (bytes[7:0] == 8'h66);
    wire [31:0] header = operand_prefix ? bytes[39:8] : bytes[31:0];
    assign u_length = instruction_length(header, operand_prefix);
endmodule

// Two adjacent original x86 instructions, flat 32-bit code and addresses.
// Instruction bytes start at pc. The producer keeps that window stable until
// retirement or redirect. Memory transfers use byte addresses and low-justified
// values; mem_fault cancels the transfer, including any store side effect.
module pcp5_uv #(parameter bit REGISTERED_U_LENGTH = 0, REGISTERED_DECODE = 0) (
    input wire clk, reset, redirect_valid, advance_external, pair_enable,
    input wire cancel_packet, integer_owner,
    input wire [31:0] redirect_pc,
    // Scalar operands and x87 effective addresses read the same register file
    // independently. A scalar write still holds U/V issue for that clock.
    input wire [2:0] scalar_read_a, scalar_read_b,
    output wire [31:0] scalar_a, scalar_b,
    input wire scalar_gpr_we, scalar_flags_we,
    input wire [2:0] scalar_gpr_addr,
    input wire [31:0] scalar_gpr_data, scalar_flags_data,
    output logic [31:0] pc,
    input wire [127:0] insn_bytes,
    input wire [4:0] insn_count,
    input wire [3:0] registered_u_length,
    output wire packet_finish,
    output wire [4:0] fetch_required,
    output logic mem_valid, mem_write,
    output logic [31:0] mem_addr, mem_wdata,
    output logic [3:0] mem_be,
    input wire mem_ready, mem_fault,
    input wire [31:0] mem_rdata,
    output logic stopped,
    output logic [1:0] stop_reason,
    output logic [1:0] retire_count,
    output logic [31:0] retire_pc0, retire_pc1,
    input wire [2:0] debug_reg, ea_base_reg, ea_index_reg,
    output wire [31:0] debug_data, ea_base_data, ea_index_data,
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
        // An ALU memory destination would require an atomic read-modify-write
        // transaction. Leave those instructions at the dispatcher's side exit.
        if (op < 8'h40 && op[2:0] < 6) begin
            d.op = group_op(op[5:3]);
            has_modrm = !op[2];
            dest_rm = !op[1];
            d.byte_size = !op[0];
            d.supported = !has_modrm || mode == 3 || !dest_rm || d.op == CMP;
            d.writes_reg = d.op != CMP;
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
                d.op = RET_NEAR;
                if (op == 8'hc2) begin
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
                8'h98,8'h99: begin // CWDE/CBW, CDQ/CWD
                    d.supported = 1;
                    d.op = SIGN_EXTEND;
                    d.dst = op[0] ? 3'd2 : 3'd0;
                    d.src = 0;
                    d.writes_reg = 1;
                    read_src = 1;
                end
                8'hfc,8'hfd: begin // CLD / STD
                    d.supported = 1;
                    d.op = SET_DF;
                    d.imm[0] = op[0];
                end
                8'hc9: begin // LEAVE uses EBP for the memory operand and new ESP.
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
                    if (extension[2:1] == 0 && mode == 3) begin
                        d.supported = 1;
                        d.op = extension[0] ? DEC : INC;
                        d.byte_size = !op[0];
                        d.dst = rm;
                        d.writes_reg = 1;
                        read_dst = 1;
                    end else if (op[0] && extension == 4) begin
                        d.supported = 1;
                        d.op = JMP_INDIRECT;
                        dest_rm = 1;
                        has_modrm = 1;
                        read_dst = 1;
                    end else if (op[0] && extension == 2 && mode == 3) begin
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
                8'h9e,8'h9f: begin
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
                8'hc1,8'hd1: begin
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
                8'hc0,8'hd0,8'hd2,8'hd3: d.len = 2; // The scalar shift side exit needs ModR/M.
                8'h80,8'h81,8'h83: begin
                    has_modrm = 1;
                    dest_rm = 1;
                    d.byte_size = op == 8'h80;
                    d.op = group_op(extension);
                    d.supported = mode == 3 || d.op == CMP;
                    d.writes_reg = d.op != CMP;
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
                    end else if (mode == 3 && (extension == 2 || extension == 3)) begin
                        d.op = extension[0] ? NEG_OP : NOT_OP;
                        d.supported = 1;
                        d.dst = rm;
                        d.writes_reg = 1;
                        read_dst = 1;
                    end
                end
                8'hf2,8'hf3: d.len = modrm==8'h66 && !operand_prefix ? 3 : 2;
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
                    if ((modrm inside {8'ha4,8'ha5,8'hac,8'had,8'hba}) || (modrm & 8'he7)==8'ha3)
                        d.len = 3; // Scalar side exits use the ModR/M to select a supported form.
                    d.supported = modrm[7:4] == 4'h8;
                    d.op = JCC;
                    d.cc = modrm[3:0];
                    immediate_bytes = d.supported ? 4 : 0;
                    if (modrm[7:4] == 4'h9) begin
                        d.len = 3;
                        d.supported = sib[7:6] == 3;
                        d.op = SETCC;
                        d.byte_size = 1;
                        d.dst = sib[2:0];
                        d.writes_reg = 1;
                    end
                    if (modrm inside {8'hb6,8'hb7,8'hbe,8'hbf}) begin
                        d.supported = 1;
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
                tail = bytes >> {pos,3'b000};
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
            // pointer and stack update rules.
            d.supported &= !d.stack_access && (d.op inside
                {MOV, ADD, LOR, ADC, SBB, LAND, SUB, LXOR, CMP, TEST_OP, INC, DEC, LEA, SAHF_OP, LAHF_OP,
                 SET_DF, SETCC, NOT_OP, NEG_OP, SIGN_EXTEND} ||
                ((d.op inside {MOV_SX, MOV_ZX}) && d.byte_src));
            d.word_size = !d.byte_size && (d.op != SET_DF);
            if (immediate_bytes == 4) immediate_bytes = 2;
        end
        if (immediate_bytes != 0) begin
            d.immediate = 1;
            tail = bytes >> {d.len,3'b000};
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

    function automatic logic [31:0] address_of(input decoded_t d);
        return (d.base_used ? gpr[d.base] : 0) +
               (d.index_used ? gpr[d.index] << d.scale : 0) + d.displacement;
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

    // Can V read its branch condition from the architectural flags before
    // U retires? INC/DEC preserve CF, SAHF preserves OF, and shifts with a
    // zero count preserve every flag. ROR changes only CF and (for one) OF.
    function automatic logic branch_flags_changed(input decoded_t d, input logic [2:0] condition_group);
        case (d.op)
            ADD,ADC,SUB,SBB,CMP,NEG_OP,TEST_OP,LAND,LOR,LXOR: return 1;
            INC,DEC: return condition_group != 1;
            SAHF_OP: return condition_group != 0;
            SHL,SHR,SAR: begin
                if (d.shift_count == 0) return 0;
                if (d.rotate_right)
                    return condition_group inside {3'd1,3'd3} ||
                           (d.shift_count == 1 && condition_group inside {3'd0,3'd6,3'd7});
                return condition_group != 0 || d.shift_count == 1;
            end
            default: return 0;
        endcase
    endfunction

    typedef struct packed {logic [31:0] value, flags;} result_t;
    function automatic result_t execute(input decoded_t d, input logic [31:0] f, input logic full_lane);
        result_t r;
        logic [31:0] a, b, value, old, right_fill;
        logic [32:0] sum;
        logic subtract, arithmetic, carry, shift, sign_a, sign_b, sign_value;
        logic [4:0] count;
        a = read_reg(d.dst, d.byte_size);
        b = d.immediate ? d.imm : read_reg(d.src, d.byte_size || d.byte_src);
        if (d.memory && !d.store) begin
            // CMP r/m32,r32, CMP r/m32,imm and TEST r/m32,r32 read memory on the left.
            if (d.op != MOV && !d.writes_reg && d.memory_left) a = mem_rdata;
            else b = mem_rdata;
        end
        if (d.byte_size) begin
            a = {24'd0,a[7:0]};
            b = {24'd0,b[7:0]};
        end else if (d.word_size) begin
            a = {16'd0,a[15:0]};
            b = {16'd0,b[15:0]};
        end
        if (d.op == INC || d.op == DEC) b = 1;
        if (d.op == NEG_OP) begin b = a; a = 0; end
        subtract = d.op == SUB || d.op == CMP || d.op == SBB || d.op == DEC || d.op == NEG_OP;
        arithmetic = subtract || d.op == ADD || d.op == ADC || d.op == INC;
        shift = full_lane && (d.op == SHL || d.op == SHR || d.op == SAR);
        count = d.shift_count;
        right_fill = d.rotate_right ? a : {32{d.op == SAR && a[31]}};
        carry = (d.op == ADC || d.op == SBB) && f[0];
        sum = {1'b0,a} + {1'b0, (subtract ? ~b : b)} + {32'b0,(subtract ^ carry)};
        case (d.op)
            ADD,ADC,SUB,SBB,CMP,INC,DEC,NEG_OP: value = sum[31:0];
            NOT_OP: value = ~a;
            TEST_OP,LAND: value = a & b;
            LOR: value = a | b;
            LXOR: value = a ^ b;
            LEA: value = address_of(d);
            MOV_ZX: value = d.byte_src ? {24'd0,b[7:0]} : {16'd0,b[15:0]};
            MOV_SX: value = d.byte_src ? sx8(b[7:0]) : {{16{b[15]}}, b[15:0]};
            SIGN_EXTEND: begin
                if (d.dst == 2) value = {32{d.word_size ? b[15] : b[31]}};
                else value = d.word_size ? sx8(b[7:0]) : {{16{b[15]}}, b[15:0]};
            end
            SETCC: value = {31'd0,branch_taken(d.cc,f)};
            LAHF_OP: value = (f & 32'hd5) | 32'h02;
            SHL: value = full_lane ? a << count : 0;
            SHR,SAR: value = full_lane ? 32'({right_fill,a} >> count) : 0;
            default: value = b;
        endcase
        if (d.byte_size) value[31:8] = 0;
        else if (d.word_size) value[31:16] = 0;
        sign_a = d.byte_size ? a[7] : d.word_size ? a[15] : a[31];
        sign_b = d.byte_size ? b[7] : d.word_size ? b[15] : b[31];
        sign_value = d.byte_size ? value[7] : d.word_size ? value[15] : value[31];
        r.flags = f;
        if (d.op == SAHF_OP) r.flags = (f & ~32'hd5) | (b & 32'hd5);
        if (d.op == SET_DF) r.flags[10] = d.imm[0];
        if (arithmetic || d.op == TEST_OP || d.op == LAND || d.op == LOR || d.op == LXOR) begin
            r.flags[7] = sign_value;
            r.flags[6] = value == 0;
            r.flags[2] = ~^value[7:0];
            // Logical operations leave AF architecturally undefined; this engine clears it.
            r.flags[4] = arithmetic && (a[4] ^ b[4] ^ value[4]);
            r.flags[11] = arithmetic && ((sign_a ^ sign_value) && ((sign_a ^ sign_b) == subtract));
            if (d.op != INC && d.op != DEC)
                r.flags[0] = arithmetic && (subtract ^
                    (subtract ? sum[32] : d.byte_size ? sum[8] : d.word_size ? sum[16] : sum[32]));
        end
        if (shift && count != 0 && d.rotate_right) begin
            r.flags[0] = value[31];
            if (count == 1) r.flags[11] = value[31] ^ value[30];
        end else if (shift && count != 0) begin
            r.flags[0] = d.op == SHL ? a[5'd0 - count] : a[count - 5'd1];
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
        if (d.byte_size) begin
            old = gpr[reg_id(d.dst, 1'b1)];
            if (d.dst[2]) r.value = {old[31:16],value[7:0],old[7:0]};
            else r.value = {old[31:8],value[7:0]};
        end else if (d.word_size) r.value = {gpr[d.dst][31:16],value[15:0]};
        return r;
    endfunction

    decoded_t live_u, live_v, u, v, memory_insn;
    always_comb begin
        live_u = decode(insn_bytes, 1'b1);
        if (REGISTERED_U_LENGTH) live_u.len = registered_u_length;
        live_v = decode(insn_bytes >> {live_u.len,3'b000}, 1'b0);
    end
    // Missing instruction bytes still request the page containing the end
    // of U. Only a complete head may enter the execution stage.
    assign fetch_required = {1'b0,live_u.len};

    logic decode_ready, pair_allowed;
    logic [4:0] execute_count;
    if (REGISTERED_DECODE) begin : staged
        decoded_t decoded_u, decoded_v;
        logic [4:0] decoded_count;
        logic decoded_pair, valid, operand_started;
        // The registered caller provides exclusive ownership. A scalar
        // write or x87 advance can never coincide with integer_owner, so
        // neither late strobe participates in integer admission.
        wire active_owner = integer_owner && insn_count != 0 && !redirect_valid;
        assign u = decoded_u;
        assign v = decoded_v;
        assign execute_count = decoded_count;
        assign pair_allowed = decoded_pair;
        assign decode_ready = valid && active_owner && (operand_started || !cancel_packet);
        always_ff @(posedge clk) begin
            if (reset || !active_owner || stopped || packet_finish || (!operand_started && cancel_packet)) begin
                valid <= 0;
                operand_started <= 0;
            end else if (!valid && {1'b0,live_u.len} <= insn_count) begin
                decoded_u <= live_u;
                decoded_v <= live_v;
                decoded_count <= insn_count;
                decoded_pair <= pair_enable;
                valid <= 1;
            end else if (mem_valid && !mem_ready) begin
                // The arbiter saw a request. Keep the decoded group stable
                // until completion, even if a DMA write invalidates fetch.
                operand_started <= 1;
            end
        end
    end else begin : direct
        assign u = live_u;
        assign v = live_v;
        assign execute_count = insn_count;
        assign pair_allowed = pair_enable;
        assign decode_ready = 1;
    end
    result_t ru, rv;
    logic issue, pair_eligible, paired, memory_in_v;
    wire direct_port_busy = !REGISTERED_DECODE && (scalar_gpr_we || scalar_flags_we);
    // Staged issue has an exclusive owner. Late scalar write strobes qualify
    // the side-port updates below, but must not gate the fast PC.
    wire external_priority = REGISTERED_DECODE ? !integer_owner : direct_port_busy;
    assign packet_finish = issue && (REGISTERED_DECODE || !advance_external) && (!mem_valid || mem_ready);
    logic [4:0] v_available;
    logic [2:0] ud, vd;
    logic [31:0] vpc, nextpc, u_store_addr;
    logic patches_v, stack_limit;
    // JE after TEST and equality/order branches after CMP can inspect the
    // two dword operands directly. Other dependent branches issue at their
    // own PC after U commits, keeping the ALU flag tree out of next PC.
    wire direct_compare = !u.memory && !u.byte_size &&
        ((u.op == TEST_OP && v.cc[3:1] == 2) ||
         (u.op == CMP && v.cc[3:1] inside {3'd1,3'd2,3'd3,3'd6,3'd7}));
    wire [31:0] compare_a = gpr[u.dst];
    wire [31:0] compare_b = u.immediate ? u.imm : gpr[u.src];
    wire compare_equal = compare_a == compare_b;
    // Signed and unsigned relations differ only when the signs differ.
    wire compare_less = compare_a[31] != compare_b[31] ? compare_a[31] == v.cc[3] :
                                                         compare_a[30:0] < compare_b[30:0];
    logic compare_condition;
    always_comb case (v.cc[3:1])
        3'd2: compare_condition = u.op == CMP ? compare_equal : (compare_a & compare_b) == 0;
        3'd3,3'd7: compare_condition = compare_less || compare_equal;
        default: compare_condition = compare_less;
    endcase
    wire v_branch_taken = direct_compare ? compare_condition ^ v.cc[0] : branch_taken(v.cc, eflags);
    wire [31:0] v_fallthrough = vpc + {28'b0,v.len};
    wire [31:0] v_target = v_fallthrough + v.imm;
    always_comb begin
        ud = reg_id(u.dst, u.byte_size);
        vd = reg_id(v.dst, v.byte_size);
        vpc = pc + {28'b0,u.len};
        u_store_addr = address_of(u);
        // Intervals may cross the 32-bit wrap. With one store, either region's
        // first byte is inside the other iff these unsigned differences overlap.
        patches_v = u.memory && u.store &&
                    ((u_store_addr - vpc < {28'b0,v.len}) ||
                     (vpc - u_store_addr < (u.byte_size ? 32'd1 : u.word_size ? 32'd2 : 32'd4)));
        // U must fit before pairing. Calculate the rest of the window
        // from U's length while the second instruction is being decoded.
        v_available = execute_count - {1'b0,u.len};
        issue = !reset && !redirect_valid && !direct_port_busy && !stopped && decode_ready &&
                {1'b0,u.len} <= execute_count && u.supported;
        pair_eligible = pair_allowed && v.supported && !u.stack_access && !v.stack_access &&
                 !u.word_size &&
                 {1'b0,v.len} <= v_available &&
                 v.op != SHL && v.op != SHR && v.op != SAR && v.op != JMP_INDIRECT &&
                 !(u.memory && v.memory) && u.op != JCC && u.op != JMP && u.op != JMP_INDIRECT &&
                 (v.op != JCC || direct_compare || !branch_flags_changed(u,v.cc[3:1])) &&
                 !(u.writes_reg && (v.reads[ud] || (v.writes_reg && ud == vd))) &&
                 !((v.op == ADC || v.op == SBB) && u.op != MOV && u.op != LEA);
        paired = issue && pair_eligible && !patches_v;
        // A V memory operand requires non-memory U, so U's code-store
        // overlap check cannot affect this choice. Compute the high-clock
        // address candidates before applying late issue/interrupt/FP policy.
        // Only mem_valid admits the selected payload to the AT controller.
        memory_in_v = (REGISTERED_DECODE ? pair_eligible : paired) && v.memory;
        memory_insn = memory_in_v ? v : u;
        stack_limit = u.stack_access && u_store_addr > 32'hffff_fffc;
        mem_valid = issue && !stack_limit && (u.memory || memory_in_v);
        mem_write = mem_valid && memory_insn.store;
        mem_be = (memory_insn.byte_size || memory_insn.byte_src) ? 4'b0001 :
                 (memory_insn.word_src || memory_insn.word_size) ? 4'b0011 : 4'b1111;
        mem_addr = REGISTERED_DECODE ? (memory_in_v ? address_of(v) : u_store_addr) :
                   address_of(memory_insn);
        mem_wdata = (u.op == CALL_NEAR || u.op == CALL_INDIRECT) ? vpc : memory_insn.immediate ? memory_insn.imm :
                    read_reg(memory_insn.src, memory_insn.byte_size);
    end

    always_comb begin
        ru = execute(u, eflags, 1'b1);
        rv = execute(v, ru.flags, 1'b0);
        nextpc = vpc;
        if (u.op == RET_NEAR) nextpc = mem_rdata;
        else if (u.op == JMP_INDIRECT) nextpc = u.memory ? mem_rdata : gpr[u.dst];
        else if (u.op == CALL_INDIRECT) nextpc = gpr[u.src];
        else if (u.op == JMP || u.op == CALL_NEAR || (u.op == JCC && branch_taken(u.cc, eflags)))
            nextpc = vpc + u.imm;
        if (paired) begin
            nextpc = v.op == JMP || (v.op == JCC && v_branch_taken) ? v_target : v_fallthrough;
        end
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
            for (int i = 0; i < 8; i++) gpr[i] <= 0;
        end else if (redirect_valid || advance_external || external_priority) begin
            if (scalar_gpr_we) gpr[scalar_gpr_addr] <= scalar_gpr_data;
            if (scalar_flags_we) eflags <= scalar_flags_data;
            else if (advance_external) eflags[16] <= 0;
            if (redirect_valid || advance_external) begin
                pc <= redirect_pc;
                stopped <= 0;
                stop_reason <= 0;
            end
        end else if (issue && (!mem_valid || mem_ready)) begin
            if (stack_limit || (mem_valid && mem_fault)) begin
                stopped <= 1;
                stop_reason <= 2;
                if (memory_in_v) begin
                    if (u.writes_reg) gpr[ud] <= ru.value;
                    eflags <= ru.flags & ~32'h0001_0000;
                    retire_count <= 1;
                    retire_pc0 <= pc;
                    pc <= vpc;
                end
            end else begin
                if (u.writes_reg) gpr[ud] <= ru.value;
                // POP ESP uses the popped value already written by U.
                if (u.stack_access && !(u.writes_reg && ud == 4))
                    gpr[4] <= u.store ? u_store_addr : u_store_addr + 32'd4 + (u.op == RET_NEAR ? u.imm : 0);
                else if (paired && v.writes_reg) gpr[vd] <= rv.value;
                eflags <= (paired ? rv.flags : ru.flags) & ~32'h0001_0000;
                retire_count <= paired ? 2 : 1;
                retire_pc0 <= pc;
                retire_pc1 <= vpc;
                pc <= nextpc;
            end
        end else if (!stopped && decode_ready && !u.supported && {1'b0,u.len} <= execute_count) begin
            stopped <= 1;
            stop_reason <= 1;
        end
    end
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
        address_shape_t primary_address, extended_address;
        {fourth,third,second,op} = header;
        arithmetic = op[7:6] == 0 && op[2:0] < 6;
        escaped = op == 8'h0f;
        repeated = op inside {8'hf2,8'hf3};
        test_group = op[7:1] == 7'h7b && second[5:3] == 0;

        primary_modrm = (arithmetic && !op[2]) || op[7:2] == 6'h22 ||
                        (op inside {8'h8d,8'hc6,8'hc7,8'hc1,8'hd1,8'h80,8'h81,8'h83,8'h84,8'h85}) ||
                        (op == 8'hff && second[5:3] == 4) || test_group;
        extended_modrm = escaped && (second inside {8'hb6,8'hb7,8'hbe,8'hbf});
        primary_address = address_shape(second,third);
        extended_address = address_shape(third,fourth);
        address_bytes = primary_modrm ? primary_address.bytes : extended_modrm ? extended_address.bytes : 3'd0;

        moffs = op[7:2] == 6'h28;
        two_head_bytes = primary_modrm || escaped || repeated ||
                         (op inside {8'hc2,8'hc0,8'hd0,8'hd2,8'hd3,8'hf6,8'hf7,8'hfe,8'hff});
        three_head_bytes = op == 8'hc2 || (repeated && second == 8'h66 && !operand_prefix) ||
                           (escaped && (extended_modrm || second[7:4] == 4'h9 ||
                            (second inside {8'ha4,8'ha5,8'hac,8'had,8'hba}) || (second & 8'he7) == 8'ha3));
        // The three-byte forms also set two_head_bytes. MOV moffs has a fixed 32-bit offset.
        head_bytes = {moffs,two_head_bytes,three_head_bytes || !two_head_bytes};

        byte_immediate = (arithmetic && op[2] && !op[0]) || op[7:4] == 4'h7 || op[7:3] == 5'h16 ||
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

    assign u_length = bytes[7:0] == 8'h66 ? instruction_length(bytes[39:8],1'b1) :
                      instruction_length(bytes[31:0],1'b0);
endmodule

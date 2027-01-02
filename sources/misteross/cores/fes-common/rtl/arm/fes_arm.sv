// SPDX-License-Identifier: GPL-3.0-or-later
// Little-endian ARM and Thumb execution core. A request completes on
// ce && valid && ready. All addresses on the pins name aligned words.
module fes_arm #(
    parameter bit ARMV5 = 0
) (
    input  logic         clk, reset, ce,
    input  logic [31:0]  reset_pc,
    input  logic         irq, fiq,
    output logic         valid, fetch, lock_next,
    output logic [31:0]  addr, wdata,
    output logic [3:0]   wstrb,
    input  logic         ready,
    input  logic [31:0]  rdata,
    output logic [31:0]  pc,
    output logic         thumb, fault,
    output logic [31:0]  fault_op,
    output logic [31:0]  cp15_control, cp15_dtcm, cp15_itcm
);
    localparam logic [4:0] USR = 5'h10, FIQ = 5'h11, IRQ = 5'h12, SVC = 5'h13,
                           ABT = 5'h17, UND = 5'h1b, SYS = 5'h1f;
    typedef enum logic [2:0] {FETCH, EXEC, MEMORY, MULTIPLE, SLEEP, MUL_WB} state_t;
    typedef enum logic [2:0] {WORD, BYTE, HALF, SBYTE, SHALF} size_t;
    state_t state;
    // One write port, four registered reads. Reset invalidates all
    // slots in one cycle without placing a reset on the memory itself.
    (* ramstyle = "MLAB, no_rw_check" *) logic [31:0] regs [0:31];
    logic [31:0] written;
    typedef struct packed {
        logic valid;
        logic [4:0] index;
        logic [31:0] value;
    } reg_write_t;
    reg_write_t pending;
    logic [31:0] spsr [0:4];
    logic [31:0] cpsr, raw, op, next_pc, arch_pc;
    logic [4:0] mode;
    assign mode = cpsr[4:0];
    assign thumb = cpsr[5];
    assign next_pc = pc + (thumb ? 2 : 4);

    // Read R15 alongside the other operands. Both PC biases are known
    // during FETCH, before EXEC selects the operands and barrel shift.
    logic [31:0] store_pc;
    always_ff @(posedge clk) begin
        if (ce && state == FETCH && ready) begin
            arch_pc <= pc + (thumb ? 4 : 8);
            store_pc <= pc + (thumb ? 8 : 12);
        end
    end

    // r0..r14 USR/SYS, r8..r14 FIQ, then separate SP/LR pairs.
    function automatic [4:0] slot(input [4:0] m, input [3:0] r);
        slot = {1'b0, r};
        if (m == FIQ && r >= 8) slot = {1'b0, r} + 5'd7;
        if (r >= 13) case (m)
            IRQ: slot = {1'b0, r} + 5'd9;
            SVC: slot = {1'b0, r} + 5'd11;
            ABT: slot = {1'b0, r} + 5'd13;
            UND: slot = {1'b0, r} + 5'd15;
            default: ;
        endcase
    endfunction

    function automatic [2:0] bank(input [4:0] m);
        case (m)
            FIQ: bank = 0;
            IRQ: bank = 1;
            SVC: bank = 2;
            ABT: bank = 3;
            default: bank = 4;
        endcase
    endfunction

    function automatic passes(input [3:0] cond, input [3:0] flags);
        logic n, z, c, v, p;
        {n,z,c,v} = flags;
        case (cond[3:1])
            0: p = z;
            1: p = c;
            2: p = n;
            3: p = v;
            4: p = c && !z;
            5: p = n == v;
            6: p = n == v && !z;
            default: p = 1;
        endcase
        passes = p ^ cond[0];
    endfunction

    // Expand ordinary Thumb instructions into the same fields used by the
    // ARM decoder. Relative branches keep their own halfword displacements.
    function automatic [31:0] dp(input [3:0] operation, input set_flags,
        input [3:0] n, d, input immediate, input [11:0] operand);
        dp = {6'b111000, immediate, operation, set_flags, n, d, operand};
    endfunction
    function automatic [31:0] single(input by_reg, byte_op, load,
        input [3:0] n, d, input [11:0] offset);
        single = {6'b111001, by_reg, 2'b11, byte_op, 1'b0, load, n, d, offset};
    endfunction
    function automatic [31:0] extra(input imm, load, input [1:0] kind,
        input [3:0] n, d, input [7:0] offset);
        extra = {8'he1, 1'b1, imm, 1'b0, load, n, d, offset[7:4], 1'b1,
                 kind, 1'b1, offset[3:0]};
    endfunction

    localparam logic [3:0] AND_OP=0, EOR=1, SUB=2, RSB=3, ADD=4, ADC=5, SBC=6,
        RSC=7, TST=8, TEQ=9, CMP=10, CMN=11, ORR=12, MOV=13, BIC=14, MVN=15;
    function automatic [31:0] expand(input [15:0] t);
        logic [3:0] d, n, m, d_hi, n_hi, opcode;
        logic [11:0] operand;
        logic load;
        d = {1'b0,t[2:0]};
        n = {1'b0,t[5:3]};
        m = {1'b0,t[8:6]};
        d_hi = {t[7],t[2:0]};
        n_hi = t[6:3];
        load = t[11];
        operand = {8'd0,n};
        opcode = AND_OP;
        expand = 32'he7f000f0; // undefined
        casez (t[15:8])
            8'b0000????, 8'b00010???:
                expand = dp(MOV,1,0,d,0,{t[10:6],t[12:11],1'b0,n});
            8'b00011???: expand = dp(t[9] ? SUB : ADD, 1, n, d, t[10], {8'd0,m});
            8'b001?????: begin
                case (t[12:11])
                    0: opcode = MOV;
                    1: opcode = CMP;
                    2: opcode = ADD;
                    3: opcode = SUB;
                endcase
                expand = dp(opcode,1,{1'b0,t[10:8]},{1'b0,t[10:8]},1,{4'd0,t[7:0]});
            end
            8'b010000??: begin
                case (t[9:6])
                    0: opcode = AND_OP;
                    1: opcode = EOR;
                    2,3,4,7: begin
                        opcode = MOV;
                        case (t[9:6])
                            2: operand = {n,4'b0001,d};
                            3: operand = {n,4'b0011,d};
                            4: operand = {n,4'b0101,d};
                            default: operand = {n,4'b0111,d};
                        endcase
                    end
                    5: opcode = ADC;
                    6: opcode = SBC;
                    8: opcode = TST;
                    9: opcode = RSB;
                    10: opcode = CMP;
                    11: opcode = CMN;
                    12: opcode = ORR;
                    14: opcode = BIC;
                    default: opcode = MVN;
                endcase
                if (t[9:6] == 13) expand = {12'he01,d,4'd0,n,4'h9,d};
                else if (t[9:6] == 9) expand = dp(RSB, 1, n, d, 1, 0);
                else expand = dp(opcode, 1, d, d, 0, operand);
            end
            8'b010001??: case (t[9:8])
                0: expand = dp(ADD, 0, d_hi, d_hi, 0, {8'd0,n_hi});
                1: expand = dp(CMP, 1, d_hi, d_hi, 0, {8'd0,n_hi});
                2: expand = dp(MOV, 0, 0, d_hi, 0, {8'd0,n_hi});
                3: expand = {24'he12fff, 2'b00, t[7], 1'b1, n_hi};
            endcase
            8'b01001???: expand = single(0,0,1,15,{1'b0,t[10:8]},{2'd0,t[7:0],2'd0});
            8'b0101????: case (t[11:9])
                0,2,4,6: expand = single(1,t[10],load,n,d,{8'd0,m});
                1,5: expand = extra(0,load,1,n,d,{4'd0,m});
                3,7: expand = extra(0,1,{1'b1,load},n,d,{4'd0,m});
            endcase
            8'b0110????: expand = single(0,0,load,n,d,{5'd0,t[10:6],2'd0});
            8'b0111????: expand = single(0,1,load,n,d,{7'd0,t[10:6]});
            8'b1000????: expand = extra(1,load,1,n,d,{2'd0,t[10:6],1'b0});
            8'b1001????: expand = single(0,0,load,13,{1'b0,t[10:8]},{2'd0,t[7:0],2'd0});
            8'b1010????: expand = dp(ADD,0,t[11] ? 4'd13 : 4'd15,{1'b0,t[10:8]},1,{4'hf,t[7:0]});
            8'hb0: expand = dp(t[7] ? SUB : ADD,0,13,13,1,{5'b11110,t[6:0]});
            8'b1011?10?: expand = {7'b1110100,~load,load,2'b01,load,4'd13,
                                  t[8] && load,t[8] && !load,6'd0,t[7:0]};
            8'hbe: expand = {24'he12000,4'h7,t[3:0]};
            8'b1100????: expand = {11'b11101000101,load,1'b0,t[10:8],8'd0,t[7:0]};
            8'hdf: expand = {24'hef0000,t[7:0]};
            default: ;
        endcase
    endfunction

    // Use FETCH for Thumb expansion and all four register reads.
    wire [15:0] fetch_half = pc[1] ? rdata[31:16] : rdata[15:0];
    wire [31:0] fetch_op = thumb ? expand(fetch_half) : rdata;
    wire [31:0] operands [0:3];
    wire [31:0] rm_value = operands[0], rs_value = operands[1];
    wire [7:0] shift_count;
    wire unwritten_count;
    wire [3:0] rn = op[19:16], rd = op[15:12], rm = op[3:0];
    wire [3:0] alu_op = op[24:21];
    wire [4:0] rn_slot = slot(mode,rn), rd_slot = slot(mode,rd), lr_slot = slot(mode,14);
    wire [31:0] rn_value = operands[2];
    wire [2:0] psr_slot = bank(mode);
    wire [31:0] saved_psr = spsr[psr_slot];
    wire privileged = mode != USR;
    wire has_spsr = mode != USR && mode != SYS;
    wire reg_shift = op[27:25] == 0 && op[4] && !op[7];
    wire literal = thumb && (raw[15:11] == 5'b01001 || raw[15:11] == 5'b10100);
    wire [31:0] base = literal ? arch_pc & ~32'd3 : rn_value;

    // Logical operations use the shifter carry. Arithmetic instead takes
    // both C and V from the adder. A zero register count always preserves C.
    function automatic [31:0] ror(input [31:0] value, input [4:0] amount);
        ror = (value >> amount) | (value << (5'd0 - amount));
    endfunction
    function automatic [32:0] barrel(input [31:0] value, input [1:0] kind,
                                    input [7:0] amount, input by_reg, carry, unwritten);
        logic [32:0] shifted;
        logic [31:0] fill;
        logic sign, large_count;
        // Only the low five bits drive the barrels. The upper half
        // supplies zeros for LSR, sign bits for ASR or wraparound for ROR.
        sign = kind == 2 && value[31];
        fill = kind == 3 ? value : {32{sign}};
        shifted = 33'({fill,value,carry} >> amount[4:0]);
        large_count = |amount[7:5];
        case (kind)
            0: barrel = large_count ? {amount == 32 && value[0],32'd0}
                                    : {carry,value} << amount[4:0];
            1,2: barrel = large_count || amount == 0 ?
                {sign || (value[31] && (amount == 0 || amount == 32)), {32{sign}}} :
                {shifted[0], shifted[32:1]};
            3: barrel = amount == 0 ? {value[0],carry,value[31:1]} :
                                     {shifted[32],shifted[32:1]};
        endcase
        if (by_reg && (unwritten || amount == 0)) barrel = {carry, value};
    endfunction
    logic [31:0] lhs, rhs, alu_value, add_lhs, add_rhs;
    logic carry_in, sh_c, alu_c, alu_v, is_math;
    logic [32:0] sum;
    always_comb begin
        lhs = reg_shift && rn == 15 ? store_pc : base;
        if (op[27:25] == 3'b001) begin
            rhs = ror({24'd0,op[7:0]}, {op[11:8],1'b0});
            sh_c = op[11:8] == 0 ? cpsr[29] : rhs[31];
        end else begin
            {sh_c,rhs} = barrel(reg_shift && rm == 15 ? store_pc : rm_value,
                op[6:5], reg_shift ? shift_count : {3'd0,op[11:7]},
                reg_shift, cpsr[29], unwritten_count);
        end
        add_lhs = lhs;
        add_rhs = rhs;
        carry_in = 0;
        case (alu_op)
            SUB,CMP,SBC: begin add_rhs = ~rhs; carry_in = alu_op == SBC ? cpsr[29] : 1'b1; end
            RSB,RSC: begin add_lhs = ~lhs; carry_in = alu_op == RSC ? cpsr[29] : 1'b1; end
            ADC: carry_in = cpsr[29];
            default: ;
        endcase
        sum = {1'b0,add_lhs} + {1'b0,add_rhs} + {32'd0,carry_in};
        is_math = 0;
        case (alu_op)
            AND_OP,TST: alu_value = lhs & rhs;
            EOR,TEQ: alu_value = lhs ^ rhs;
            ORR: alu_value = lhs | rhs;
            MOV: alu_value = rhs;
            BIC: alu_value = lhs & ~rhs;
            MVN: alu_value = ~rhs;
            default: begin alu_value = sum[31:0]; is_math = 1; end
        endcase
        alu_c = is_math ? sum[32] : sh_c;
        alu_v = is_math ? (add_lhs[31] == add_rhs[31] && add_lhs[31] != sum[31]) : cpsr[28];
    end

    // Single transfers retain the original low address bits to select a
    // byte/halfword or rotate an unaligned word after the bus acknowledges.
    logic [31:0] address, store_value;
    logic load, swap;
    logic [3:0] dest;
    wire [4:0] dest_slot = slot(mode,dest);
    size_t size;
    logic [31:0] loaded, store_bus;
    wire [7:0] selected_byte = rdata[{address[1:0],3'b000} +: 8];
    wire [15:0] selected_half = address[1] ? rdata[31:16] : rdata[15:0];
    always_comb begin
        case (size)
            BYTE: loaded = {24'd0,selected_byte};
            SBYTE: loaded = {{24{selected_byte[7]}},selected_byte};
            HALF: loaded = !ARMV5 && address[0] ?
                {selected_half[7:0],16'd0,selected_half[15:8]} : {16'd0,selected_half};
            SHALF: loaded = !ARMV5 && address[0] ? {{24{selected_byte[7]}},selected_byte}
                                               : {{16{selected_half[15]}},selected_half};
            default: loaded = ror(rdata,{address[1:0],3'b000});
        endcase
    end

    // LDM/STM visit the lowest remaining register first for all four
    // addressing modes. Each completed beat clears one bit in the list.
    logic [15:0] remaining;
    logic [4:0] multi_mode, wb_slot;
    logic [31:0] wb_value, stored_pc;
    logic restore, wb, updated_base;
    function automatic [3:0] first(input [15:0] mask);
        first = 0;
        for (integer k = 15; k >= 0; k = k-1)
            if (mask[k]) first = k[3:0];
    endfunction
    function automatic [6:0] span(input [15:0] mask);
        logic [4:0] count;
        count = 0;
        for (integer k = 0; k < 16; k = k+1)
            count = count + {4'd0,mask[k]};
        span = count == 0 ? 7'd64 : {count,2'd0};
    endfunction
    wire [3:0] current_reg = first(remaining);
    wire [4:0] current_slot = slot(multi_mode,current_reg);
    // A block store and the second half of a Thumb long branch never
    // need Rd, so select their source on that same port.
    wire long_branch = thumb && raw[15:13] == 7;
    wire [31:0] shared_value = operands[3];
    wire [31:0] rd_value = rd == 15 ? arch_pc : shared_value;
    wire [15:0] residue = remaining & (remaining - 1'b1);
    always_comb begin
        fetch = !reset && state == FETCH;
        valid = fetch || (!reset && (state == MEMORY || state == MULTIPLE));
        // An accepted SWP/SWPB read reserves this port for its paired write.
        lock_next = !reset && state == MEMORY && swap && load;
        addr = (fetch ? pc : address) & 32'hffff_fffc;
        store_bus = store_value;
        if (state == MULTIPLE) begin
            store_bus = current_reg == 15 ? stored_pc : shared_value;
            if (updated_base && current_slot == wb_slot) store_bus = wb_value;
        end
        wdata = 0;
        wstrb = 0;
        if (valid && !fetch && !load) case (size)
            BYTE: begin wdata = {4{store_bus[7:0]}}; wstrb = 4'b0001 << address[1:0]; end
            HALF: begin wdata = {2{store_bus[15:0]}}; wstrb = address[1] ? 4'b1100 : 4'b0011; end
            default: begin wdata = store_bus; wstrb = 4'b1111; end
        endcase
    end

    wire [31:0] offset = op[26] ? (op[25] ? rhs : {20'd0,op[11:0]}) :
                                    (op[22] ? {24'd0,op[11:8],op[3:0]} : rm_value);
    wire [31:0] adjusted = op[23] ? base + offset : base - offset;
    wire [31:0] effective = op[24] ? adjusted : base;
    wire writeback = !op[24] || op[21];
    wire [31:0] block_size = {25'd0,span(op[15:0])};
    wire [31:0] block_end = op[23] ? base + block_size : base - block_size;
    wire [31:0] block_start = (op[23] ? base : block_end) + (op[23] == op[24] ? 4 : 0);
    wire [15:0] list = op[15:0] == 0 && !ARMV5 ? 16'h8000 : op[15:0];
    wire [15:0] base_bit = 16'd1 << rn;
    wire ldm_wb = !(|(list & base_bit)) ||
        (ARMV5 && !thumb && (list == base_bit || |(list >> (5'd1 + {1'b0,rn}))));

    wire [4:0] block_mode = op[22] && !(op[20] && list[15]) ? USR : mode;

    // The Rd port also supplies LR to Thumb branches and reads block
    // stores one beat ahead. EXEC selects the first STM or STRD source.
    // An accepted store selects the next, so a wait holds the same word.
    wire [4:0] store_index = state == MULTIPLE ? slot(multi_mode,first(residue)) :
                             op[27:25] == 4 ? slot(block_mode,first(list)) : rd_slot;
    wire [3:0] fetch_src [0:3];
    assign fetch_src[0] = fetch_op[3:0];
    assign fetch_src[1] = fetch_op[11:8];
    assign fetch_src[2] = fetch_op[19:16];
    assign fetch_src[3] = thumb && fetch_half[15:13] == 7 ? 4'd14 : fetch_op[15:12];

    // On a FETCH collision only the forwarded result is consumed. The
    // data field of pending holds its value through the following EXEC.
    // A block store never writes a slot, so no RAM read mode is required.
    for (genvar n = 0; n < 4; ++n) begin : read_port
        wire store = n == 3 && state != FETCH;
        wire [4:0] index = store ? store_index : slot(mode,fetch_src[n]);
        wire advance = store ? state == EXEC || (state == MULTIPLE && !load && ready)
                             : state == FETCH && ready;
        logic [31:0] data;
        logic valid_data, use_pc, forward;
        always_ff @(posedge clk) begin
            if (ce && advance) begin
                data <= regs[index];
                valid_data <= written[index];
                use_pc <= !store && fetch_src[n] == 15;
                forward <= !store && pending.valid && pending.index == index;
            end
        end
        // An unwritten Rs means a zero register count. Use the existing
        // shifter bypass so the validity mux need not drive the barrel.
        if (n == 1) begin : shift_source
            assign shift_count = use_pc ? arch_pc[7:0] : forward ? pending.value[7:0] : data[7:0];
            assign unwritten_count = !use_pc && !forward && !valid_data;
        end
        assign operands[n] = use_pc ? arch_pc : forward ? pending.value :
                             valid_data ? data : 0;
    end

    // The full and signed-halfword multiplies share one multiplier.
    wire fetch_dsp = ARMV5 && fetch_op[27:23] == 5'b00010 &&
                     !fetch_op[20] && fetch_op[7] && !fetch_op[4];
    logic dsp, mul_word, signed_mul;
    wire [15:0] half_x = op[5] ? rm_value[31:16] : rm_value[15:0];
    wire [15:0] half_y = op[6] ? rs_value[31:16] : rs_value[15:0];
    wire [31:0] mul_x = dsp && !mul_word ? {{16{half_x[15]}},half_x} : rm_value;
    wire [31:0] mul_y = dsp ? {{16{half_y[15]}},half_y} : rs_value;
    wire [63:0] product = $signed({signed_mul && mul_x[31],mul_x}) *
                          $signed({signed_mul && mul_y[31],mul_y});
    wire mul_long = dsp ? op[22:21] == 2 : op[23];
    wire accumulate = dsp ? op[22:21] == 0 || mul_long || (mul_word && !op[5]) : op[21];
    wire [63:0] acc = mul_long ? {rn_value,rd_value} : {{32{rd_value[31]}},rd_value};
    // Keep the 33x33 multiply and the 64-bit accumulator on separate
    // clocks. Capture Rd here before the store port is reused.
    logic [63:0] mul_product, mul_addend;
    wire [63:0] mult = (mul_word ? {{16{mul_product[63]}},mul_product[63:16]} : mul_product)
                     + mul_addend;

    // Return the clipped flag along with the signed 32-bit result.
    function automatic [32:0] sat(input [32:0] x);
        sat = x[32] == x[31] ? {1'b0,x[31:0]} : {1'b1,x[32],{31{~x[32]}}};
    endfunction
    wire [32:0] doubled = sat({rn_value,1'b0});
    wire [31:0] arg = op[22] ? doubled[31:0] : rn_value;
    wire [32:0] clipped = sat({rm_value[31],rm_value} +
        (op[21] ? -{arg[31],arg} : {arg[31],arg}));
    function automatic [31:0] leading_zeros(input [31:0] x);
        leading_zeros = 32;
        for (integer k = 0; k < 32; k = k+1)
            if (x[k]) leading_zeros = 31-k;
    endfunction

    // CP15 configuration. The containing system decodes TCM addresses.
    // Caches are absent, so maintenance operations complete immediately.
    // c0,c0,2 gives each physical size as 512 bytes shifted by its field.
    localparam logic [31:0] TCM_ID = 32'h00140180; // 16 KiB data, 32 KiB code
    logic [31:0] regions [0:7];
    logic [1:0][7:0] cacheable;
    logic [7:0] bufferable;
    logic [1:0][31:0] permissions;
    logic [1:0][31:0] lockdown;
    logic [31:0] cp_read;
    wire [2:0] cp_op = op[7:5];
    // The standard and extended c5 encodings address the same eight
    // regions. A standard write clears both high bits in every field.
    wire [31:0] extended_ap = permissions[cp_op[0]];
    wire [15:0] standard_ap;
    wire [31:0] expanded_ap;
    for (genvar n = 0; n < 8; n++) begin : g_access
        assign standard_ap[n*2+:2] = extended_ap[n*4+:2];
        assign expanded_ap[n*4+:4] = {2'd0,rd_value[n*2+:2]};
    end
    always_comb begin
        case (rn)
            0: case (cp_op)
                1: cp_read = 32'h0f0d2112;
                2: cp_read = TCM_ID;
                default: cp_read = 32'h41059461;
            endcase
            1: cp_read = cp15_control;
            2: cp_read = {24'd0,cacheable[cp_op[0]]};
            3: cp_read = {24'd0,bufferable};
            5: cp_read = cp_op[1] ? extended_ap : {16'd0,standard_ap};
            6: cp_read = regions[rm[2:0]];
            9: case ({rm,cp_op})
                7'b0000_000,7'b0000_001: cp_read = lockdown[cp_op[0]];
                7'b0001_000: cp_read = cp15_dtcm;
                7'b0001_001: cp_read = cp15_itcm;
                default: cp_read = 0;
            endcase
            default: cp_read = 0;
        endcase
    end

    task automatic branch(input [31:0] target, input to_thumb);
        begin
            pc <= target & (to_thumb ? ~32'd1 : ~32'd3);
            cpsr[5] <= to_thumb;
        end
    endtask
    task automatic exception(input [4:0] target_mode, input [4:0] vector,
                             input [31:0] return_pc);
        logic [4:0] return_slot;
        logic [2:0] save_slot;
        begin
            return_slot = slot(target_mode,14);
            save_slot = bank(target_mode);
            // Entry always returns to FETCH. An interrupt may itself
            // arrive as a previous deferred write is being committed.
            pending <= {1'b1, return_slot, return_pc};
            spsr[save_slot] <= cpsr;
            cpsr[7:0] <= {1'b1,cpsr[6] || target_mode == FIQ,1'b0,target_mode};
            pc <= {cp15_control[13] ? 16'hffff : 16'h0000,11'b0,vector};
            state <= FETCH;
        end
    endtask
    task automatic undefined_op;
        begin
            exception(UND, 4, next_pc);
            fault <= 1;
            fault_op <= raw;
        end
    endtask

    wire [31:0] psr_mask = (op[19] ? (ARMV5 ? 32'hf8000000 : 32'hf0000000) : 0)
                         | (op[16] && privileged ? (op[22] ? 32'hff : 32'hdf) : 0);
    wire [31:0] psr_operand = op[22] ? saved_psr : cpsr;
    wire [31:0] new_psr = (psr_operand & ~psr_mask) | (rhs & psr_mask);
    wire [31:0] arm_target = arch_pc + {{6{op[23]}},op[23:0],2'b00};
    wire [31:0] thumb_target = shared_value + {20'd0,raw[10:0],1'b0};
    wire exchange_load = ARMV5 && !cp15_control[15];

    // The second destination of a long multiply or block transfer
    // commits on the next enabled FETCH, even on a wait or interrupt.
    // Pauses hold the pending write and reset discards it.
    always_ff @(posedge clk) begin : execute
        reg_write_t write_port;
        write_port = pending;
        if (ce) pending.valid <= 0;
        fault <= 0;
        if (reset) begin
            state <= FETCH;
            pc <= reset_pc & (reset_pc[0] ? ~32'd1 : ~32'd3);
            cpsr <= {24'd0,2'b11,reset_pc[0],SVC};
            fault_op <= 0;
            cp15_control <= ARMV5 ? 32'h78 : 0;
            cp15_dtcm <= ARMV5 ? {27'd0,TCM_ID[21:18],1'b0} : 0;
            cp15_itcm <= ARMV5 ? {27'd0,TCM_ID[9:6],1'b0} : 0;
            lockdown <= 0;
            written <= 0;
            pending.valid <= 0;
            for (integer k = 0; k < 5; k = k+1) spsr[k] <= 0;
            for (integer k = 0; k < 8; k = k+1) regions[k] <= 0;
            cacheable <= 0;
            bufferable <= 0;
            permissions <= 0;
        end else if (ce) case (state)
            SLEEP: if (irq || fiq) state <= FETCH;
            FETCH: if (ready) begin
                // Interrupts may discard a completed fetch, never withdraw
                // an outstanding request or interrupt a partial transfer.
                if (fiq && !cpsr[6]) exception(FIQ,28,pc+4);
                else if (irq && !cpsr[7]) exception(IRQ,24,pc+4);
                else begin
                    raw <= thumb ? {16'd0,fetch_half} : rdata;
                    op <= fetch_op;
                    dsp <= fetch_dsp;
                    mul_word <= fetch_dsp && fetch_op[22:21] == 1;
                    signed_mul <= fetch_dsp || (fetch_op[23] && fetch_op[22]);
                    state <= EXEC;
                end
            end
            EXEC: begin
                state <= FETCH;
                pc <= next_pc;
                if (thumb && raw[15:12] == 13 && raw[11:8] < 14) begin
                    if (passes(raw[11:8],cpsr[31:28]))
                        pc <= arch_pc + {{23{raw[7]}},raw[7:0],1'b0};
                end else if (long_branch) begin
                    case (raw[12:11])
                        0: pc <= arch_pc + {{20{raw[10]}},raw[10:0],1'b0};
                        2: write_port = {1'b1, lr_slot, arch_pc + {{9{raw[10]}},raw[10:0],12'd0}};
                        default: if (raw[12] || (ARMV5 && !raw[0])) begin
                            write_port = {1'b1, lr_slot, next_pc | 32'd1};
                            branch(thumb_target,raw[12]);
                        end else undefined_op();
                    endcase
                end else if (op[31:28] == 15 && ARMV5) begin
                    if (op[27:25] == 5) begin // BLX immediate
                        write_port = {1'b1, lr_slot, next_pc};
                        branch(arm_target | {30'd0,op[24],1'b0},1);
                    end else if ((op & 32'hfd70f000) != 32'hf550f000) undefined_op(); // PLD
                end else if (passes(op[31:28],cpsr[31:28])) begin
                    if ((op & 32'h0fffffd0) == 32'h012fff10) begin // BX / BLX
                        if (op[5] && !ARMV5) undefined_op();
                        else begin
                            if (op[5]) write_port = {1'b1, lr_slot, next_pc | {31'd0,thumb}};
                            branch(rm_value,rm_value[0]);
                        end
                    end else if ((op & 32'h0fff0ff0) == 32'h016f0f10 && ARMV5) begin
                        write_port = {1'b1, rd_slot, leading_zeros(rm_value)};
                    end else if ((op & 32'h0ff000f0) == 32'h01200070 && ARMV5) begin
                        exception(ABT,12,pc+4); // BKPT
                    end else if ((op & 32'h0fbf0fff) == 32'h010f0000) begin // MRS
                        write_port = {1'b1, rd_slot, op[22] && has_spsr ? saved_psr : cpsr};
                    end else if ((op & 32'h0fb0fff0) == 32'h0120f000 ||
                                 (op & 32'h0fb0f000) == 32'h0320f000) begin // MSR
                        if (!op[22]) cpsr <= new_psr;
                        else if (has_spsr) spsr[psr_slot] <= new_psr;
                    end else if ((op & 32'h0f900ff0) == 32'h01000050 && ARMV5) begin
                        write_port = {1'b1, rd_slot, clipped[31:0]};
                        if (clipped[32] || (op[22] && doubled[32])) cpsr[27] <= 1;
                    end else if ((op & 32'h0fc000f0) == 32'h00000090 ||
                                 (op & 32'h0f8000f0) == 32'h00800090 || dsp) begin
                        mul_product <= product;
                        mul_addend <= accumulate ? acc : 64'd0;
                        state <= MUL_WB;
                    end else if ((op & 32'h0fb00ff0) == 32'h01000090) begin
                        address <= base;
                        dest <= rd;
                        size <= op[22] ? BYTE : WORD;
                        store_value <= rm_value;
                        swap <= 1;
                        load <= 1;
                        state <= MEMORY;
                    end else if (op[27:25] == 0 && op[7] && op[4] && op[6:5] != 0) begin
                        if (!op[20] && op[6]) begin // LDRD / STRD
                            if (!ARMV5 || rd[0] || rd >= 14) undefined_op();
                            else begin
                                remaining <= 16'h0003 << rd;
                                multi_mode <= mode;
                                load <= !op[5];
                                address <= effective;
                                size <= WORD;
                                restore <= 0;
                                wb <= writeback;
                                wb_slot <= slot(mode,rn);
                                wb_value <= adjusted;
                                updated_base <= 0;
                                state <= MULTIPLE;
                            end
                        end else begin
                            address <= effective;
                            case (op[6:5])
                                2: size <= SBYTE;
                                3: size <= SHALF;
                                default: size <= HALF;
                            endcase
                            dest <= rd;
                            store_value <= rd_value;
                            load <= op[20];
                            swap <= 0;
                            if (writeback) write_port = {1'b1, rn_slot, adjusted};
                            state <= MEMORY;
                        end
                    end else if (op[27:26] == 0) begin
                        if ((alu_op[3:2] == 2 && !op[20]) || (!op[25] && op[7] && op[4]))
                            undefined_op();
                        else if (alu_op[3:2] != 2 && rd == 15) begin
                            if (op[20] && has_spsr) begin
                                cpsr <= saved_psr;
                                branch(alu_value,saved_psr[5]);
                            end else branch(alu_value,thumb);
                        end else begin
                            if (alu_op[3:2] != 2) write_port = {1'b1, rd_slot, alu_value};
                            if (op[20]) cpsr[31:28] <= {alu_value[31],alu_value == 0,alu_c,alu_v};
                        end
                    end else if (op[27:26] == 1 && !(op[25] && op[4])) begin
                        address <= effective;
                        dest <= rd;
                        size <= op[22] ? BYTE : WORD;
                        store_value <= rd == 15 ? store_pc : rd_value;
                        load <= op[20];
                        swap <= 0;
                        if (writeback) write_port = {1'b1, rn_slot, adjusted};
                        state <= MEMORY;
                    end else if (op[27:25] == 4) begin
                        if (list == 0) begin
                            if (op[21]) write_port = {1'b1, rn_slot, block_end};
                        end else begin
                            address <= block_start;
                            remaining <= list;
                            size <= WORD;
                            load <= op[20];
                            multi_mode <= block_mode;
                            restore <= op[22] && has_spsr;
                            stored_pc <= store_pc;
                            updated_base <= !ARMV5 && op[21] && first(list) != rn;
                            wb <= op[21] && (!op[20] || ldm_wb);
                            wb_slot <= slot(mode,rn);
                            wb_value <= block_end;
                            state <= MULTIPLE;
                        end
                    end else if (op[27:25] == 5) begin
                        if (op[24]) write_port = {1'b1, lr_slot, next_pc};
                        pc <= arm_target;
                    end else if (op[27:24] == 15) begin
                        exception(SVC,8,next_pc);
                    end else if (ARMV5 && privileged && (op & 32'h0fe00f10) == 32'h0e000f10) begin
                        if (op[20]) begin
                            if (rd == 15) cpsr[31:28] <= cp_read[31:28];
                            else write_port = {1'b1, rd_slot, cp_read};
                        end else case (rn)
                            // ARM946E-S c1 has fixed ones in [6:3] and fixed
                            // zeros in [31:20], [11:8] and [1] (DDI 0201D, Table 2-9).
                            1: cp15_control <= (rd_value & 32'h000f_f085) | 32'h78;
                            2: cacheable[cp_op[0]] <= rd_value[7:0];
                            3: bufferable <= rd_value[7:0];
                            5: permissions[cp_op[0]] <= cp_op[1] ? rd_value : expanded_ap;
                            6: regions[rm[2:0]] <= rd_value & 32'hffff_f03f;
                            7: if (rm == 0 && cp_op == 4) state <= SLEEP;
                            15: if (rm == 8 && cp_op == 2) state <= SLEEP;
                            9: case ({rm,cp_op})
                                7'b0000_000,7'b0000_001:
                                    lockdown[cp_op[0]] <= rd_value & 32'h8000_0003;
                                7'b0001_000: cp15_dtcm <= rd_value & 32'hffff_f03e;
                                7'b0001_001: cp15_itcm <= rd_value & 32'h0000_003e;
                                default: ;
                            endcase
                            default: ;
                        endcase
                    end else undefined_op();
                end
            end
            MUL_WB: begin
                state <= FETCH;
                write_port = {1'b1, rn_slot, mul_long ? mult[63:32] : mult[31:0]};
                if (mul_long) pending <= {1'b1, rd_slot, mult[31:0]};
                if (op[20]) begin
                    cpsr[31] <= mul_long ? mult[63] : mult[31];
                    cpsr[30] <= mul_long ? mult == 0 : mult[31:0] == 0;
                end
                if (dsp && !mul_long && accumulate && mult[32] != mult[31]) cpsr[27] <= 1;
            end
            MEMORY: if (ready) begin
                if (load) begin
                    if (dest == 15) branch(loaded,exchange_load ? loaded[0] : thumb);
                    else write_port = {1'b1, dest_slot, loaded};
                end
                if (swap) begin
                    swap <= 0;
                    load <= 0;
                end else state <= FETCH;
            end
            MULTIPLE: if (ready) begin
                if (load && current_reg != 15) write_port = {1'b1, current_slot, rdata};
                if (load && current_reg == 15) begin
                    if (restore) begin
                        cpsr <= saved_psr;
                        branch(rdata,saved_psr[5]);
                    end else branch(rdata,exchange_load ? rdata[0] : thumb);
                end
                address <= address + 4;
                remaining <= residue;
                if (residue == 0) begin
                    if (wb) pending <= {1'b1, wb_slot, wb_value};
                    state <= FETCH;
                end
            end
            default: state <= FETCH;
        endcase
        if (!reset && ce && write_port.valid) begin
            regs[write_port.index] <= write_port.value;
            written[write_port.index] <= 1;
        end
    end
endmodule

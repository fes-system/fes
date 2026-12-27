// SPDX-License-Identifier: GPL-2.0-or-later
// HuC6280 instruction engine. The external bus carries physical byte addresses.
// Advance on ce && ready. Only valid transfers may have memory side effects.
module pce_cpu (
    input  logic        clk, reset, ce, ready,
    input  logic        irq1, irq2, irq_timer, nmi,
    input  logic [7:0]  rdata,
    output logic [20:0] addr,
    output logic [7:0]  wdata,
    output logic        we, valid, fast, vdc_direct, block_read
);
    localparam integer N = 7, V = 6, T = 5, B = 4, D = 3, I = 2, Z = 1, C = 0;

    // An instruction starts at FETCH. Idle cycles separate transfers without
    // issuing dummy accesses to memory-mapped peripherals.
    typedef enum logic [5:0] {
        FETCH, IMPLIED, IMM, ZP, ABS_LO, ABS_HI, MEM, WRITE_BACK, MEM_ALU,
        PTR, PTR_LO, PTR_HI, JMP_LO, JMP_HI, TST_MASK,
        REL, BIT_ZP, BIT_REL, BIT_TEST, MAP, VDC_IMM, VDC_WRITE,
        CALL, CALL_HI, PUSH_HI, PUSH_LO, PUSH_P, PUSH_REG,
        PULL_REG, PULL_P, PULL_LO, PULL_HI, BRK_PAD, VECTOR_LO, VECTOR_HI,
        SAVE_Y, SAVE_A, SAVE_X, SRC_LO, SRC_HI, DST_LO, DST_HI, LEN_LO, LEN_HI,
        COPY_READ, COPY_WRITE, RESTORE_X, RESTORE_A, RESTORE_Y
    } step_t;

    step_t step;
    logic [1:0] idle;
    logic [7:0] a, x, y, sp, p, ir, mpr [0:7];
    logic [7:0] mpr_latch, mask, data_latch, low;
    logic [15:0] pc, effective, src, dst, count;
    logic [2:0] vector_index;
    logic alternating, transfer, irq_inhibit, nmi_old, nmi_pending;

    function automatic step_t decode(input logic [7:0] code);
        case (code)
            8'h00: decode = BRK_PAD;
            8'h03, 8'h13, 8'h23: decode = VDC_IMM;
            8'h08, 8'h48, 8'h5a, 8'hda: decode = PUSH_REG;
            8'h28, 8'h68, 8'h7a, 8'hfa: decode = PULL_REG;
            8'h40: decode = PULL_P;
            8'h60: decode = PULL_LO;
            8'h20, 8'h44: decode = CALL;
            8'h43, 8'h53: decode = MAP;
            8'h73, 8'hc3, 8'hd3, 8'he3, 8'hf3: decode = SAVE_Y;
            8'h83, 8'h93, 8'ha3, 8'hb3: decode = TST_MASK;
            8'h10, 8'h30, 8'h50, 8'h70, 8'h80, 8'h90, 8'hb0, 8'hd0, 8'hf0:
                decode = REL;
            8'ha0, 8'ha2, 8'hc0, 8'he0: decode = IMM;
            8'h54, 8'hd4, 8'hf4, 8'h5c, 8'hdc, 8'hfc: decode = IMPLIED;
            default: begin
                case (code[3:0])
                    4'h1: decode = PTR;
                    4'h2: decode = code[4] ? PTR : IMPLIED;
                    4'h4, 4'h5, 4'h6, 4'h7: decode = ZP;
                    4'h9: decode = code[4] ? ABS_LO : IMM;
                    4'hc, 4'hd, 4'he: decode = ABS_LO;
                    4'hf: decode = BIT_ZP;
                    default: decode = IMPLIED;
                endcase
            end
        endcase
    endfunction

    step_t decoded;
    always_comb decoded = decode(rdata);

    function automatic logic [7:0] nz(input logic [7:0] flags, value);
        nz = {value[7], flags[6:2], value == 0, flags[C]};
    endfunction

    function automatic logic [15:0] relative(input logic [7:0] displacement);
        relative = {{8{displacement[7]}}, displacement};
    endfunction

    // MPR transfer masks select any subset of the eight 8 KiB pages.
    logic [7:0] selected_mprs;
    always_comb begin
        selected_mprs = (rdata == 0) ? mpr_latch : 8'h00;
        for (int j = 0; j < 8; j = j+1)
            if (rdata[j]) selected_mprs = selected_mprs | mpr[j];
    end

    logic branch;
    logic [7:0] index_offset;
    always_comb begin
        case (ir[7:6])
            2'b00: branch = p[N] == ir[5];
            2'b01: branch = p[V] == ir[5];
            2'b10: branch = (p[C] == ir[5]) || (ir == 8'h80);
            default: branch = p[Z] == ir[5];
        endcase

        // Index selection for ZP and ABS. TST uses bit 5 to select X.
        case (ir)
            8'h14, 8'h1c, 8'h9c: index_offset = 0;
            8'h83, 8'h93, 8'ha3, 8'hb3: index_offset = ir[5] ? x : 8'h00;
            8'h96, 8'hb6, 8'hbe: index_offset = y;
            default: index_offset = (!ir[4] || ir[3:0] == 7) ? 8'h00 :
                                    (ir[3:0] == 4'h9 ? y : x);
        endcase
    end

    typedef enum logic [4:0] {
        ORA, AND_OP, EOR_OP, ADC, STA, LDA, CMP, SBC, LDX, LDY, STX, STY,
        STZ, CPX, CPY, BIT_OP, TST, TRB, TSB, ASL_OP, LSR_OP, ROL_OP,
        ROR_OP, INC_OP, DEC_OP, SET_BIT
    } operation_t;

    operation_t op;
    logic store, modify, use_zp_x, decimal;
    logic [7:0] store_data;
    always_comb begin
        case (ir)
            8'h04, 8'h0c: op = TSB;
            8'h14, 8'h1c: op = TRB;
            8'h24, 8'h2c, 8'h34, 8'h3c, 8'h89: op = BIT_OP;
            8'h83, 8'h93, 8'ha3, 8'hb3: op = TST;
            8'h06, 8'h0a, 8'h0e, 8'h16, 8'h1e: op = ASL_OP;
            8'h26, 8'h2a, 8'h2e, 8'h36, 8'h3e: op = ROL_OP;
            8'h46, 8'h4a, 8'h4e, 8'h56, 8'h5e: op = LSR_OP;
            8'h66, 8'h6a, 8'h6e, 8'h76, 8'h7e: op = ROR_OP;
            8'h1a, 8'he6, 8'hee, 8'hf6, 8'hfe: op = INC_OP;
            8'h3a, 8'hc6, 8'hce, 8'hd6, 8'hde: op = DEC_OP;
            8'h64, 8'h74, 8'h9c, 8'h9e: op = STZ;
            8'h84, 8'h8c, 8'h94: op = STY;
            8'h86, 8'h8e, 8'h96: op = STX;
            8'ha0, 8'ha4, 8'hac, 8'hb4, 8'hbc: op = LDY;
            8'ha2, 8'ha6, 8'hae, 8'hb6, 8'hbe: op = LDX;
            8'hc0, 8'hc4, 8'hcc: op = CPY;
            8'he0, 8'he4, 8'hec: op = CPX;
            default: begin
                case (ir[7:5])
                    3'd0: op = ORA;
                    3'd1: op = AND_OP;
                    3'd2: op = EOR_OP;
                    3'd3: op = ADC;
                    3'd4: op = STA;
                    3'd5: op = LDA;
                    3'd6: op = CMP;
                    default: op = SBC;
                endcase
                if (ir[3:0] == 7) op = SET_BIT;
            end
        endcase

        store = 1'b1;
        case (op)
            STA: store_data = a;
            STX: store_data = x;
            STY: store_data = y;
            STZ: store_data = 0;
            default: begin store = 0; store_data = 0; end
        endcase
        case (op)
            TRB, TSB, ASL_OP, LSR_OP, ROL_OP, ROR_OP, INC_OP, DEC_OP, SET_BIT:
                modify = 1'b1;
            default: modify = 1'b0;
        endcase
        use_zp_x = transfer && (op == ADC || op == ORA || op == AND_OP || op == EOR_OP);
        decimal = p[D] && (op == ADC || op == SBC);
    end

    // The T flag substitutes M[$2000+X] for A. The normal operand read
    // precedes the second read and is held in data_latch during MEM_ALU.
    logic [7:0] lhs, rhs, result, result_flags;
    logic [8:0] sum;
    logic [4:0] digit_l, digit_h;
    logic digit_carry;
    always_comb begin
        lhs = (step == MEM_ALU) ? rdata : (op == CPX ? x : (op == CPY ? y : a));
        rhs = (step == MEM_ALU) ? data_latch : (step == IMPLIED ? a : rdata);
        result_flags = p;
        sum = 0;
        digit_l = 0;
        digit_h = 0;
        digit_carry = 0;
        case (op)
            ORA: result = lhs | rhs;
            AND_OP: result = lhs & rhs;
            EOR_OP: result = lhs ^ rhs;
            ADC, SBC: begin
                sum = {1'b0, lhs} + {1'b0, (op == SBC ? ~rhs : rhs)} + {8'b0, p[C]};
                result = sum[7:0];
                result_flags[C] = sum[8];
                if (!decimal) begin
                    result_flags[V] = (lhs[7] ^ result[7]) &&
                        ((lhs[7] ^ rhs[7]) == (op == SBC));
                end else if (op == ADC) begin
                    // Correct each packed digit separately. V survives BCD.
                    digit_l = {1'b0, lhs[3:0]} + {1'b0, rhs[3:0]} + {4'b0, p[C]};
                    digit_carry = digit_l > 9;
                    digit_h = {1'b0, lhs[7:4]} + {1'b0, rhs[7:4]} + {4'b0, digit_carry};
                    result_flags[C] = digit_h > 9;
                    result[3:0] = digit_l[3:0] + (digit_carry ? 4'd6 : 4'd0);
                    result[7:4] = digit_h[3:0] + (result_flags[C] ? 4'd6 : 4'd0);
                end else begin
                    digit_l = {1'b0, lhs[3:0]} - {1'b0, rhs[3:0]} - {4'b0, !p[C]};
                    digit_h = {1'b0, lhs[7:4]} - {1'b0, rhs[7:4]} - {4'b0, digit_l[4]};
                    result[3:0] = digit_l[3:0] - (digit_l[4] ? 4'd6 : 4'd0);
                    result[7:4] = digit_h[3:0] - (digit_h[4] ? 4'd6 : 4'd0);
                end
            end
            CMP, CPX, CPY: begin
                result = lhs - rhs;
                result_flags[C] = lhs >= rhs;
            end
            ASL_OP, ROL_OP: begin
                result = {rhs[6:0], op == ROL_OP && p[C]};
                result_flags[C] = rhs[7];
            end
            LSR_OP, ROR_OP: begin
                result = {op == ROR_OP && p[C], rhs[7:1]};
                result_flags[C] = rhs[0];
            end
            INC_OP: result = rhs + 1'b1;
            DEC_OP: result = rhs - 1'b1;
            TSB: result = rhs | a;
            TRB: result = rhs & ~a;
            SET_BIT: begin
                result = rhs;
                result[ir[6:4]] = ir[7];
            end
            default: result = rhs;
        endcase
        case (op)
            TSB, TRB, TST, BIT_OP: begin
                result_flags[N] = rhs[7];
                result_flags[V] = rhs[6];
                result_flags[Z] = (rhs & (op == TST ? mask : a)) == 0;
            end
            SET_BIT, STA, STX, STY, STZ: result_flags = p;
            default: result_flags = nz(result_flags, result);
        endcase
    end

    // Address and write data are independent of ready, rdata and interrupt
    // inputs. A stalled request keeps both its data and target unchanged.
    logic [15:0] logical_addr;
    logic [1:0] vdc_port;
    always_comb begin
        logical_addr = pc;
        we = 0;
        valid = !reset && idle == 0 && step != IMPLIED;
        wdata = data_latch;
        vdc_direct = valid && step == VDC_WRITE;
        block_read = valid && step == COPY_READ;
        vdc_port = ir == 8'h03 ? 2'd0 : (ir == 8'h13 ? 2'd2 : 2'd3);
        case (step)
            MEM: begin
                logical_addr = effective;
                we = valid && store;
                wdata = store_data;
            end
            PTR_LO, PTR_HI, JMP_LO, JMP_HI, BIT_TEST: logical_addr = effective;
            MEM_ALU: logical_addr = {8'h20, x};
            WRITE_BACK: begin logical_addr = effective; we = valid; end
            VDC_WRITE: we = valid;
            PUSH_REG, PUSH_HI, PUSH_LO, PUSH_P, SAVE_Y, SAVE_A, SAVE_X: begin
                logical_addr = {8'h21, sp};
                we = valid;
                case (step)
                    PUSH_HI: wdata = pc[15:8];
                    PUSH_LO: wdata = pc[7:0];
                    PUSH_P: begin wdata = p; wdata[B] = ir == 8'h00; end
                    SAVE_Y: wdata = y;
                    SAVE_A: wdata = a;
                    SAVE_X: wdata = x;
                    default: begin
                        case (ir)
                            8'h08: wdata = p | 8'h10;
                            8'h48: wdata = a;
                            8'h5a: wdata = y;
                            default: wdata = x;
                        endcase
                    end
                endcase
            end
            PULL_REG, PULL_P, PULL_LO, PULL_HI, RESTORE_X, RESTORE_A, RESTORE_Y:
                logical_addr = {8'h21, sp + 1'b1};
            VECTOR_LO, VECTOR_HI:
                logical_addr = {12'hfff, vector_index, step == VECTOR_HI};
            COPY_READ: logical_addr = src;
            COPY_WRITE: begin logical_addr = dst; we = valid; end
            default: logical_addr = pc;
        endcase
        addr = vdc_direct ? {8'hff, 11'd0, vdc_port} :
                            {mpr[logical_addr[15:13]], logical_addr[12:0]};
    end

    // Latch an NMI edge even when a bus request spans several clock enables.
    wire nmi_edge = nmi && !nmi_old;
    wire accept = ce && ready;
    wire taking_nmi = nmi_pending || nmi_edge;
    wire taking_irq = !irq_inhibit && (irq_timer || irq1 || irq2);
    always_ff @(posedge clk) begin
        if (reset) begin
            nmi_old <= 0;
            nmi_pending <= 0;
        end else begin
            nmi_old <= nmi;
            if (accept && idle == 0 && step == FETCH) nmi_pending <= 0;
            else if (nmi_edge) nmi_pending <= 1;
        end
    end

    always_ff @(posedge clk) begin
        if (reset) begin
            step <= VECTOR_LO;
            vector_index <= 3'd7;
            idle <= 0;
            fast <= 0;
            a <= 0;
            x <= 0;
            y <= 0;
            sp <= 8'hff;
            p <= 8'h04;
            pc <= 0;
            ir <= 0;
            irq_inhibit <= 1;
            transfer <= 0;
            mpr_latch <= 0;
            data_latch <= 0;
            for (int j = 0; j < 8; j = j+1) mpr[j] <= 0;
        end else if (accept) begin
            // Sample I before the final cycle. CLI and SEI have one
            // instruction of latency, while RTI pulls P before the PC.
            irq_inhibit <= p[I];
            if (idle != 0) begin
                idle <= idle - 1'b1;
            end else begin
                step <= FETCH;
                case (step)
                    FETCH: begin
                        if (taking_nmi || taking_irq) begin
                            // Discard the prefetched opcode and save its PC.
                            // Use a non-call, non-BRK opcode to share the PC
                            // push path with JSR/BSR/BRK and stack P with B=0.
                            ir <= 8'hff;
                            vector_index <= taking_nmi ? 3'd6 : irq_timer ? 3'd5 :
                                            irq1 ? 3'd4 : 3'd3;
                            step <= PUSH_HI;
                            idle <= 1;
                        end else begin
                            ir <= rdata;
                            pc <= pc + 1'b1;
                            transfer <= p[T];
                            p[T] <= 0;
                            step <= decoded;
                            case (decoded)
                                PUSH_REG: idle <= 1;
                                PULL_REG, PULL_P, PULL_LO, SAVE_Y: idle <= 2;
                                default: idle <= 0;
                            endcase
                        end
                    end
                    IMPLIED: begin
                        case (ir)
                            8'h02: begin x <= y; y <= x; idle <= 1; end
                            8'h22: begin a <= x; x <= a; idle <= 1; end
                            8'h42: begin a <= y; y <= a; idle <= 1; end
                            8'h62: a <= 0;
                            8'h82: x <= 0;
                            8'hc2: y <= 0;
                            8'h54, 8'hd4: begin fast <= ir[7]; idle <= 1; end
                            8'h18, 8'h38: p[C] <= ir[5];
                            8'h58, 8'h78: p[I] <= ir[5];
                            8'hd8, 8'hf8: p[D] <= ir[5];
                            8'hb8: p[V] <= 0;
                            8'hf4: p[T] <= 1;
                            8'h8a: begin a <= x; p <= nz(p, x); end
                            8'h98: begin a <= y; p <= nz(p, y); end
                            8'haa: begin x <= a; p <= nz(p, a); end
                            8'ha8: begin y <= a; p <= nz(p, a); end
                            8'h9a: sp <= x;
                            8'hba: begin x <= sp; p <= nz(p, sp); end
                            8'h88: begin y <= y - 1'b1; p <= nz(p, y - 1'b1); end
                            8'hca: begin x <= x - 1'b1; p <= nz(p, x - 1'b1); end
                            8'hc8: begin y <= y + 1'b1; p <= nz(p, y + 1'b1); end
                            8'he8: begin x <= x + 1'b1; p <= nz(p, x + 1'b1); end
                            8'h0a, 8'h1a, 8'h2a, 8'h3a, 8'h4a, 8'h6a: begin
                                a <= result;
                                p <= result_flags;
                            end
                            default: ; // NOP and undefined one-byte opcodes
                        endcase
                    end
                    MAP: begin
                        pc <= pc + 1'b1;
                        if (ir == 8'h43) begin
                            a <= selected_mprs;
                            mpr_latch <= selected_mprs;
                            idle <= 2;
                        end else begin
                            for (int j = 0; j < 8; j = j+1)
                                if (rdata[j]) mpr[j] <= a;
                            if (rdata != 0) mpr_latch <= a;
                            idle <= 3;
                        end
                    end
                    VDC_IMM: begin
                        data_latch <= rdata;
                        pc <= pc + 1'b1;
                        step <= VDC_WRITE;
                        idle <= 1;
                    end
                    VDC_WRITE: step <= FETCH;

                    TST_MASK: begin
                        mask <= rdata;
                        pc <= pc + 1'b1;
                        step <= ir[4] ? ABS_LO : ZP;
                    end
                    ZP: begin
                        effective <= {8'h20, rdata + index_offset};
                        pc <= pc + 1'b1;
                        step <= MEM;
                        idle <= op == TST ? 2 : 1;
                    end
                    ABS_LO: begin
                        low <= rdata;
                        pc <= pc + 1'b1;
                        step <= ABS_HI;
                    end
                    ABS_HI: begin
                        effective <= {rdata, low} + {8'h00, index_offset};
                        pc <= pc + 1'b1;
                        idle <= op == TST ? 2 : 1;
                        case (ir)
                            8'h4c: pc <= {rdata, low};
                            8'h6c, 8'h7c: step <= JMP_LO;
                            default: step <= MEM;
                        endcase
                    end
                    PTR: begin
                        effective <= {8'h20, rdata + (ir[4] ? 8'h00 : x)};
                        pc <= pc + 1'b1;
                        step <= PTR_LO;
                        idle <= 1;
                    end
                    PTR_LO: begin
                        low <= rdata;
                        effective[7:0] <= effective[7:0] + 1'b1;
                        step <= PTR_HI;
                    end
                    PTR_HI: begin
                        effective <= {rdata, low} + (ir[4:0] == 5'h11 ? {8'h00, y} : 16'd0);
                        step <= MEM;
                        idle <= 1;
                    end
                    JMP_LO: begin
                        low <= rdata;
                        effective <= effective + 1'b1;
                        step <= JMP_HI;
                    end
                    JMP_HI: begin pc <= {rdata, low}; idle <= 1; end
                    IMM, MEM, MEM_ALU: begin
                        if (step == IMM) pc <= pc + 1'b1;
                        if (use_zp_x && step != MEM_ALU) begin
                            data_latch <= rdata;
                            effective <= {8'h20, x};
                            step <= MEM_ALU;
                        end else begin
                            p <= result_flags;
                            if (modify || step == MEM_ALU) begin
                                data_latch <= result;
                                step <= WRITE_BACK;
                                idle <= (op == SET_BIT || decimal) ? 2 : 1;
                            end else begin
                                case (op)
                                    LDX: x <= result;
                                    LDY: y <= result;
                                    LDA, ORA, AND_OP, EOR_OP, ADC, SBC: a <= result;
                                    default: ;
                                endcase
                                if (decimal || op == TST) idle <= 1;
                            end
                        end
                    end
                    WRITE_BACK: step <= FETCH;
                    REL: begin
                        pc <= pc + 1'b1 + (branch ? relative(rdata) : 16'd0);
                        if (branch) idle <= 2;
                    end
                    BIT_ZP: begin
                        pc <= pc + 1'b1;
                        effective <= {8'h20, rdata};
                        step <= BIT_REL;
                        idle <= 1;
                    end
                    BIT_REL: begin
                        pc <= pc + 1'b1;
                        data_latch <= rdata;
                        step <= BIT_TEST;
                        idle <= 1;
                    end
                    BIT_TEST: begin
                        if (rdata[ir[6:4]] == ir[7]) begin
                            pc <= pc + relative(data_latch);
                            idle <= 2;
                        end
                    end

                    // JSR pushes the PC of its high operand before reading
                    // that operand. For BSR save the PC of the displacement.
                    CALL: begin
                        low <= rdata;
                        if (ir == 8'h20) pc <= pc + 1'b1;
                        step <= PUSH_HI;
                        idle <= 1;
                    end
                    PUSH_HI: begin
                        sp <= sp - 1'b1;
                        step <= PUSH_LO;
                    end
                    PUSH_LO: begin
                        sp <= sp - 1'b1;
                        case (ir)
                            8'h20: step <= CALL_HI;
                            8'h44: begin
                                pc <= pc + 1'b1 + relative(low);
                                idle <= 3;
                            end
                            default: step <= PUSH_P;
                        endcase
                    end
                    CALL_HI: begin pc <= {rdata, low}; idle <= 1; end
                    PUSH_REG: sp <= sp - 1'b1;
                    PULL_REG: begin
                        sp <= sp + 1'b1;
                        p <= nz(p, rdata);
                        case (ir)
                            8'h28: p <= rdata & 8'hef;
                            8'h68: a <= rdata;
                            8'h7a: y <= rdata;
                            default: x <= rdata;
                        endcase
                    end
                    PULL_P: begin
                        sp <= sp + 1'b1;
                        p <= rdata & 8'hef;
                        step <= PULL_LO;
                    end
                    PULL_LO: begin
                        sp <= sp + 1'b1;
                        low <= rdata;
                        step <= PULL_HI;
                    end
                    PULL_HI: begin
                        sp <= sp + 1'b1;
                        pc <= {rdata, low} + (ir == 8'h60 ? 16'd1 : 16'd0);
                        idle <= ir == 8'h60 ? 2 : 1;
                    end
                    BRK_PAD: begin
                        pc <= pc + 1'b1;
                        vector_index <= 3'd3;
                        step <= PUSH_HI;
                    end
                    PUSH_P: begin
                        sp <= sp - 1'b1;
                        p[I] <= 1;
                        p[D] <= 0;
                        p[T] <= 0;
                        step <= VECTOR_LO;
                    end
                    VECTOR_LO: begin low <= rdata; step <= VECTOR_HI; end
                    VECTOR_HI: begin pc <= {rdata, low}; idle <= 1; end

                    // TII/TDD/TIN/TIA/TAI save real stack bytes. A transfer
                    // touching those bytes can therefore change X, A or Y.
                    SAVE_Y: begin sp <= sp - 1'b1; step <= SAVE_A; end
                    SAVE_A: begin sp <= sp - 1'b1; step <= SAVE_X; end
                    SAVE_X: begin sp <= sp - 1'b1; step <= SRC_LO; end
                    SRC_LO, SRC_HI, DST_LO, DST_HI, LEN_LO, LEN_HI: begin
                        pc <= pc + 1'b1;
                        case (step)
                            SRC_LO: begin src[7:0] <= rdata; step <= SRC_HI; end
                            SRC_HI: begin src[15:8] <= rdata; step <= DST_LO; end
                            DST_LO: begin dst[7:0] <= rdata; step <= DST_HI; end
                            DST_HI: begin dst[15:8] <= rdata; step <= LEN_LO; end
                            LEN_LO: begin count[7:0] <= rdata; step <= LEN_HI; end
                            default: begin
                                count[15:8] <= rdata;
                                alternating <= 0;
                                step <= COPY_READ;
                                idle <= 2;
                            end
                        endcase
                    end
                    COPY_READ: begin
                        data_latch <= rdata;
                        step <= COPY_WRITE;
                        idle <= 1;
                    end
                    COPY_WRITE: begin
                        src <= (ir == 8'hc3 || (ir == 8'hf3 && alternating)) ?
                               src - 1'b1 : src + 1'b1;
                        if (ir != 8'hd3)
                            dst <= (ir == 8'hc3 || (ir == 8'he3 && alternating)) ?
                                   dst - 1'b1 : dst + 1'b1;
                        alternating <= !alternating;
                        // The count wraps on the first byte for length zero.
                        count <= count - 1'b1;
                        step <= count == 1 ? RESTORE_X : COPY_READ;
                        idle <= 3;
                    end
                    RESTORE_X: begin x <= rdata; sp <= sp + 1'b1; step <= RESTORE_A; end
                    RESTORE_A: begin a <= rdata; sp <= sp + 1'b1; step <= RESTORE_Y; end
                    RESTORE_Y: begin y <= rdata; sp <= sp + 1'b1; end
                    default: step <= FETCH;
                endcase
            end
        end
    end
endmodule

// ARM-state boot subset for the AICA coprocessor. All instructions and data
// use the same backpressured port. The fabric clock is 100 MHz.
module fes_aica_arm_boot (
    input  logic        clk, reset, fiq,
    output logic        valid, write,
    output logic [23:0] address,
    output logic [1:0]  size, // Byte, halfword, word (log2 of the size).
    output logic [31:0] wdata,
    input  logic        ready,
    input  logic [31:0] rdata,
    output logic [31:0] pc, fault_op,
    output logic        fault
);
    typedef enum logic [3:0] {
        INIT, BOUNDARY, FETCH, OPERANDS, EXECUTE, TRANSFER, BLOCK_SRC, BLOCK, WRITEBACK
    } state_t;
    state_t state;
    // Banked GPRs share one synchronous read port and one write port. This
    // keeps the register store and its read muxes out of the fitted LABs.
    (* ramstyle = "M20K, no_rw_check" *) logic [31:0] registers [0:31];
    logic [4:0] init_index;
    logic [31:0] reg_read;
    logic [31:0] reg_n, reg_m, reg_s;
    logic source_pc, shift_sign;
    logic [2:0] operand_slot;
    // A single write port and synchronous bank-prefetch read port.
    (* ramstyle = "M20K, no_rw_check" *) logic [31:0] saved_psr [0:5];
    logic [31:0] spsr_q, spsr_wd;
    logic [2:0] spsr_wa;
    logic spsr_we;
    logic [31:0] cpsr, op;
    logic [31:2] pc_word;
    logic [23:0] mem_address;
    logic [15:0] block_list;
    logic [13:0] arm_phase;
    logic [4:0] delay_cycles;
    wire arm_cycle = arm_phase >= 14'd12097; // 22.5792/100 = 3528/15625
    wire [3:0] rn = op[19:16], rd = op[15:12], rm = op[3:0], rs = op[11:8];
    wire [3:0] alu = op[24:21];
    wire [2:0] mode_bank = bank(cpsr[4:0]);
    wire load = op[20], up = op[23], pre = op[24];
    assign pc = {pc_word, 2'b00};

    function automatic logic [2:0] bank(input logic [4:0] mode);
        case (mode)
            5'h11: return 1;
            5'h12: return 2;
            5'h13: return 3;
            5'h17: return 4;
            5'h1b: return 5;
            default: return 0;
        endcase
    endfunction

    function automatic logic [4:0] physical(input logic [3:0] regnum, input logic [2:0] b);
        if (regnum < 8 || b == 0) return {1'b0, regnum};
        if (regnum < 13) return b == 1 ? {1'b0, regnum} + 5'd8 : {1'b0, regnum};
        return 5'd19 + {1'b0, b, 1'b0} + 5'(regnum == 14);
    endfunction

    function automatic logic passes(input logic [3:0] cond, input logic [3:0] nzcv);
        logic yes;
        case (cond[3:1])
            0: yes = nzcv[2];
            1: yes = nzcv[1];
            2: yes = nzcv[3];
            3: yes = nzcv[0];
            4: yes = nzcv[1] && !nzcv[2];
            5: yes = nzcv[3] == nzcv[0];
            6: yes = !nzcv[2] && nzcv[3] == nzcv[0];
            default: yes = 1;
        endcase
        return yes ^ cond[0];
    endfunction

    // Instruction forms. An unsupported member of a form faults in EXECUTE,
    // so its operands may hold any value.
    wire block_transfer = op[27:25] == 3'b100;
    wire branch_form = op[27:25] == 3'b101;
    wire extra_form = op[27:25] == 3'b000 && op[7] && op[4];
    wire multiply_form = extra_form && op[6:5] == 0;
    wire is_half = extra_form && op[6:5] != 0;
    wire address_operation = block_transfer || is_half || op[27:26] == 2'b01;
    wire alu_test = op[24:23] == 2'b10;
    // BX shares its encoding space with the register shifts.
    wire register_shift = op[27:25] == 3'b000 && op[4] && !op[7] && !(alu_test && !op[20]);
    // Bit 25 selects an immediate rotate for data processing, but a
    // register offset for single memory transfers.
    wire immediate_rotate = op[27:25] == 3'b001;
    wire shifted_form = immediate_rotate || register_shift || op[27:25] == 3'b011 ||
                        (op[27:25] == 3'b000 && !op[4]);

    wire [4:0] block_count = 5'($countones(op[15:0]));
    wire block_last;

    // One incrementer serves the sequential and link PC, the PC read as an
    // operand (+8, or +12 for a store or a register shift) and the next
    // block address. The last block beat needs only the PC.
    wire advance_block = state == BLOCK && !block_last;
    wire late_pc = operand_slot == 1 ? address_operation : register_shift && operand_slot == 2;
    wire [31:2] pc_sum = (advance_block ? {8'b0, mem_address[23:2]} : pc_word) +
                         (state == OPERANDS ? {28'b0, 1'b1, late_pc} : 30'd1);
    wire [31:0] operand_data = source_pc ? (state == OPERANDS ? {pc_sum, 2'b00} : reg_s) : reg_read;

    // Immediates take the place of Rm. A block transfer uses the start
    // offset in EXECUTE and then loads its whole span for the base writeback.
    wire [4:0] block_start = up ? {4'b0, pre} : block_count - {4'b0, !pre};
    wire [4:0] block_words = state == EXECUTE ? block_count : block_start;
    wire use_literal = immediate_rotate || op[27:25] == 3'b010 || block_transfer || branch_form ||
                       (extra_form && op[22]);
    logic [31:0] literal;
    always_comb begin
        if (branch_form) literal = {{6{op[23]}}, op[23:0], 2'b00};
        else if (block_transfer) literal = {25'b0, block_words, 2'b00};
        else literal = {20'b0, op[26] ? op[11:8] : 4'b0, extra_form ? op[11:8] : op[7:4], op[3:0]};
    end

    wire [1:0] kind = immediate_rotate ? 2'd3 : op[6:5];
    wire [7:0] raw_count = immediate_rotate ? {3'b0,op[11:8],1'b0} :
                                  register_shift ? reg_s[7:0] : {3'b0,op[11:7]};
    wire immediate = !immediate_rotate && !register_shift;
    wire zero = raw_count == 0;
    wire bypass = !shifted_form || (zero && (!immediate || kind == 0));
    wire rrx = kind == 3 && zero && immediate;
    wire full = !bypass && kind != 3 && (|raw_count[7:5] || zero);
    // Rotate left by the effective count, retaining one side of the wrap.
    wire [4:0] amount = bypass ? 5'd0 : kind == 0 ? raw_count[4:0] : rrx ? 5'd31 : -raw_count[4:0];
    // Rm rotates in place while the other operands are read. Each of the
    // three steps moves it by 0, 1, 4 or 5, which reaches every count to 15.
    logic [1:0] step_index;
    always_comb begin
        case (operand_slot)
            2: step_index = 2'd0;
            3: step_index = 2'd1;
            default: step_index = 2'd2;
        endcase
    end
    wire step_one = amount[1:0] > step_index;
    wire step_four = amount[3:2] > step_index;
    wire load_m = state == EXECUTE || operand_slot == 2;
    wire [31:0] step_in = !load_m ? reg_m : use_literal ? literal : operand_data;
    logic [31:0] step_out;
    always_comb begin
        case ({step_four, step_one})
            2'b00: step_out = step_in;
            2'b01: step_out = {step_in[30:0], step_in[31]};
            2'b10: step_out = {step_in[27:0], step_in[31:28]};
            default: step_out = {step_in[26:0], step_in[31:27]};
        endcase
    end
    // A post-indexed transfer adds nothing to its address until the base writeback.
    wire no_operand = state == EXECUTE && !block_transfer && address_operation && !pre;
    wire [31:0] rot = amount[4] ? {reg_m[15:0], reg_m[31:16]} : reg_m;
    wire whole = bypass || (kind == 3 && !rrx);
    wire keep_high = !no_operand && (whole || (kind == 0 && !full));
    wire [4:0] keep_count = no_operand || whole || full ? 5'd0 : amount;
    logic [31:0] keep;
    always_comb
        for (int i = 0; i < 32; i++) keep[i] = keep_high ^ (5'(i) < keep_count);
    wire sign_fill = kind == 2 && shift_sign;
    wire fill = !no_operand && (sign_fill || (rrx && cpsr[29]));
    wire carry_out = kind == 0 ? rot[0] : rot[31];
    wire shifter_carry = bypass ? cpsr[29] : full ?
                      sign_fill || ((zero || raw_count == 32) && carry_out) : carry_out;
    wire [31:0] operand = (rot & keep) | ({32{fill}} & ~keep);

    logic [3:0] block_reg;
    always_comb begin
        block_reg = 0;
        for (int i = 15; i >= 0; i--)
            if (block_list[i]) block_reg = 4'(i);
    end
    // Clearing the lowest active register also predicts the last transfer.
    wire [15:0] block_after = block_list & (block_list - 16'd1);
    assign block_last = block_after == 0;
    // The byte and halfword sign extensions are the only altered loads.
    wire signed_byte = is_half && op[6:5] == 2'd2;
    wire signed_half = is_half && op[6:5] == 2'd3;
    wire [31:0] load_data = signed_byte ? {{24{rdata[7]}}, rdata[7:0]} :
                            signed_half ? {{16{rdata[15]}}, rdata[15:0]} : rdata;

    typedef enum logic [3:0] {
        BX, BR, MRS, MSR, MUL, MULTIPLE, SINGLE, DATA, SWI, ILLEGAL
    } exec_t;
    exec_t exec_kind;

    // One adder makes every ALU, address, branch and accumulate result.
    // Each addend is a function of its own bit pair and two selects. The
    // logic operations use addends that never carry. A subtract complements
    // Rn and the sum, since Rn - x = ~(~Rn + x).
    logic [2:0] alu_select;
    logic alu_invert, alu_carry_in, logical;
    always_comb begin
        alu_select = 3'b000;
        alu_invert = 1'b0;
        alu_carry_in = 1'b0;
        logical = 1'b0;
        if (address_operation) begin
            alu_select[1] = !up;
            alu_invert = !up;
        end else if (multiply_form) begin
            alu_select[2] = !op[21];
        end else if (exec_kind == BX) begin
            alu_select[2] = 1'b1;
        end else if (!branch_form) begin
            case (alu)
                0, 8: begin alu_select = 3'b101; logical = 1'b1; end
                1, 9: begin alu_select = 3'b111; alu_invert = 1'b1; logical = 1'b1; end
                2, 10: begin alu_select = 3'b010; alu_invert = 1'b1; end
                3: begin alu_select = 3'b010; alu_carry_in = 1'b1; end
                5: alu_carry_in = cpsr[29];
                6: begin alu_select = 3'b010; alu_invert = 1'b1; alu_carry_in = !cpsr[29]; end
                7: begin alu_select = 3'b010; alu_carry_in = cpsr[29]; end
                12: begin alu_select = 3'b001; logical = 1'b1; end
                13: begin alu_select = 3'b100; logical = 1'b1; end
                14: begin alu_select = 3'b110; alu_invert = 1'b1; logical = 1'b1; end
                15: begin alu_select = 3'b100; alu_invert = 1'b1; logical = 1'b1; end
                default: ;
            endcase
        end
    end
    logic [31:0] x, y;
    always_comb begin
        for (int i = 0; i < 32; i++) begin
            x[i] = alu_select[2] ? alu_select[1] && !reg_n[i] && !operand[i] : alu_select[1] ^ reg_n[i];
            y[i] = operand[i] && (!alu_select[0] || (alu_select[2] == reg_n[i]));
        end
    end
    wire [32:0] sum = {1'b0, x} + {1'b0, y} + {32'b0, alu_carry_in};
    wire [31:0] alu_result = sum[31:0] ^ {32{alu_invert}};
    wire alu_carry = logical ? shifter_carry : sum[32] ^ alu_invert;
    wire alu_overflow = logical ? cpsr[28] : !(x[31] ^ y[31]) && (x[31] ^ sum[31]);
    wire block_return = block_transfer && load && op[15] && op[22] && mode_bank != 0;

    logic [3:0] reg_select;
    always_comb begin
        if (state == BLOCK || state == BLOCK_SRC)
            reg_select = block_reg;
        else case (operand_slot)
            0: reg_select = rs;
            1: reg_select = rm;
            2: reg_select = multiply_form ? rd : rn;
            default: reg_select = rd;
        endcase
    end
    wire [4:0] reg_ra = physical(reg_select, mode_bank);
    // reg_read holds the register requested one clock earlier, and source_pc
    // says that it was the PC. Rd stays selected through a single transfer.
    // Architectural reads never consume a cycle where put_gpr writes.
    always_ff @(posedge clk) begin
        if (!reset && !fault && put_gpr)
            registers[dest_address] <= state == INIT ? 32'b0 : result_data;
        reg_read <= registers[reg_ra];
    end

    always_comb begin
        if ((op & 32'h0fff_fff0) == 32'h012f_ff10) exec_kind = BX;
        else if (op[27:25] == 3'b101) exec_kind = BR;
        else if ((op & 32'h0fbf_0fff) == 32'h010f_0000) exec_kind = MRS;
        else if ((op & 32'h0db0_f000) == 32'h0120_f000 && (op[25] || op[11:4] == 0)) exec_kind = MSR;
        else if ((op & 32'h0fc0_00f0) == 32'h0000_0090) exec_kind = MUL;
        else if (op[27:25] == 3'b100) exec_kind = MULTIPLE;
        else if (is_half || op[27:26] == 2'b01) exec_kind = SINGLE;
        else if (op[27:26] == 0 && (op[25] || {op[7], op[4]} != 2'b11)) exec_kind = DATA;
        else if (op[27:24] == 4'hf) exec_kind = SWI;
        else exec_kind = ILLEGAL;
    end
    wire exec_fault = exec_kind == ILLEGAL || (exec_kind == BX && reg_m[0]) ||
                      (exec_kind == MULTIPLE && (block_count == 0 || (op[22] && !(load && op[15])))) ||
                      (exec_kind == SINGLE && ((is_half && !load && op[6:5] != 1) ||
                                              (!is_half && op[25] && op[4]))) ||
                      (exec_kind == DATA && alu_test && !op[20]);
    wire exec_write = (exec_kind == BX && !reg_m[0]) || exec_kind == MRS ||
                      exec_kind == MUL || (exec_kind == DATA && !alu_test);
    wire [3:0] exec_dest = exec_kind == BX ? 4'd15 : exec_kind == MUL ? rn : rd;
    // The four write sources use disjoint states or instruction classes.
    wire psr_clear = !reset && !fault && state == INIT && init_index < 5'd6;
    wire psr_irq = !reset && !fault && state == BOUNDARY && arm_cycle &&
                   delay_cycles == 0 && fiq && !cpsr[6];
    wire psr_execute = !reset && !fault && state == EXECUTE && passes(op[31:28], cpsr[31:28]);
    wire psr_swi = psr_execute && exec_kind == SWI;
    wire psr_update = psr_execute && exec_kind == MSR && op[22] && mode_bank != 0;
    assign spsr_we = psr_clear || psr_irq || psr_swi || psr_update;
    assign spsr_wa = ({3{psr_clear}} & init_index[2:0]) |
                     ({3{psr_update}} & mode_bank) | {1'b0, psr_swi, psr_irq || psr_swi};
    // Decoupled CPSR/SPSR paths keep reserved CPSR bits constant after reset.
    wire psr_user = cpsr[4:0] == 5'h10;
    wire [31:0] spsr_mask = {{8{op[19]}}, {8{op[18]}}, {8{op[17]}}, {8{op[16]}}};
    wire [31:0] spsr_merged = (spsr_q & ~spsr_mask) | (operand & spsr_mask);
    assign spsr_wd = psr_clear ? 32'b0 : psr_update ? spsr_merged : cpsr;
    always_ff @(posedge clk) begin
        if (spsr_we) saved_psr[spsr_wa] <= spsr_wd;
        // Reads and writes may collide. Architectural consumers occur only
        // after a subsequent, non-colliding prefetch of the selected bank.
        spsr_q <= saved_psr[mode_bank];
    end

    assign valid = !fault && !reset && (state == FETCH || state == TRANSFER || state == BLOCK);
    assign write = (state == BLOCK || state == TRANSFER) && !load;
    assign address = state == FETCH ? pc[23:0] : mem_address;
    assign size = state != TRANSFER ? 2'd2 : is_half ? {1'b0, op[6:5] != 2'd2} : {!op[22], 1'b0};
    // A memory operation holds PC+12 in reg_s, as it has no use for Rs.
    assign wdata = operand_data;
    wire base_writeback = block_transfer ? op[21] && !(load && op[{1'b0, rn}]) :
                                           (!pre || op[21]) && !(load && rd == rn);

    // Only one destination retires per clock. Compute the register and PC
    // payload together. The architectural PC uses the same value as a GPR,
    // with its low two bits cleared. Exception links have fixed bank numbers.
    wire exec_valid = state == EXECUTE && passes(op[31:28], cpsr[31:28]);
    wire save_fiq = state == BOUNDARY && arm_cycle && delay_cycles == 0 && fiq && !cpsr[6];
    wire save_swi = exec_valid && exec_kind == SWI;
    wire save_link = exec_valid && exec_kind == BR && op[24];
    wire put_exec = exec_valid && exec_write;
    wire put_load = state == TRANSFER && ready && load;
    wire put_block = state == BLOCK && ready && load;
    wire put_base = state == WRITEBACK && base_writeback;
    wire put_dest = put_exec || put_load || put_block || put_base;
    wire [3:0] dest = put_block ? block_reg : put_base ? rn :
                      put_load ? rd : save_link ? 4'd14 : exec_dest;
    wire [1:0] result_sel = (state == TRANSFER || state == BLOCK) ? 2'd0 :
                            (state == BOUNDARY || (state == EXECUTE && (exec_kind == BR || exec_kind == SWI))) ? 2'd1 :
                            (state == EXECUTE && exec_kind == MRS) ? 2'd2 : 2'd3;
    logic [31:0] result_data;
    always_comb begin
        case (result_sel)
            2'd0: result_data = load_data;
            2'd1: result_data = {pc_sum, 2'b00};
            2'd2: result_data = op[22] ? spsr_q : cpsr;
            default: result_data = alu_result;
        endcase
    end
    wire [4:0] dest_address = state == INIT ? init_index : save_fiq ? 5'd22 :
                              save_swi ? 5'd26 : physical(dest, mode_bank);
    wire put_gpr = state == INIT || save_fiq || save_swi || save_link || (put_dest && dest != 15);

    assign fault_op = fault ? op : 32'b0;

    task automatic bad_instruction;
        fault <= 1;
        pc_word <= pc_word;
    endtask

    always_ff @(posedge clk) begin
        if (reset) begin
            state <= INIT;
            init_index <= 0;
            cpsr <= 32'h000000d3;
            pc_word <= 0;
            fault <= 0;
            arm_phase <= 0;
            delay_cycles <= 0;
        end else if (!fault) begin
            arm_phase <= arm_phase + (arm_cycle ? 14'd4287 : 14'd3528);
            source_pc <= reg_select == 15 || (state == OPERANDS &&
                         ((operand_slot == 0 && address_operation) || (operand_slot == 2 && branch_form)));
            if (arm_cycle && delay_cycles != 0) delay_cycles <= delay_cycles - 5'd1;
            case (state)
                INIT: begin
                    init_index <= init_index + 5'd1;
                    if (&init_index) state <= BOUNDARY;
                end
                BOUNDARY: if (arm_cycle && delay_cycles == 0) begin
                    if (fiq && !cpsr[6]) begin
                        cpsr <= (cpsr & 32'hffffff00) | 32'hd1;
                        pc_word <= 30'h7;
                        delay_cycles <= 2;
                    end else state <= FETCH;
                end
                FETCH: if (ready) begin
                    op <= rdata;
                    operand_slot <= 0;
                    state <= OPERANDS;
                end
                OPERANDS: begin
                    operand_slot <= operand_slot + 3'd1;
                    if (operand_slot == 1) reg_s <= operand_data;
                    if (operand_slot == 2) shift_sign <= step_in[31];
                    if (operand_slot == 3) reg_n <= operand_data;
                    if (operand_slot >= 2)
                        reg_m <= (operand_slot == 3 && multiply_form) ? reg_m * reg_s : step_out;
                    if (operand_slot == 4) state <= EXECUTE;
                end
                EXECUTE: begin
                    state <= BOUNDARY;
                    pc_word <= pc_sum;
                    mem_address <= alu_result[23:0];
                    if (block_transfer) reg_m <= step_out;
                    if (exec_valid) begin
                        if (exec_fault) bad_instruction();
                        case (exec_kind)
                            BX: delay_cycles <= 2;
                            BR: begin
                                pc_word <= alu_result[31:2];
                                delay_cycles <= 2;
                            end
                            MSR: if (!op[22]) begin
                                if (op[19]) cpsr[31:28] <= operand[31:28];
                                if (op[16] && !psr_user) begin
                                    cpsr[7:6] <= operand[7:6];
                                    cpsr[4:0] <= operand[4:0];
                                end
                            end
                            MUL: begin
                                if (op[20]) cpsr[31:30] <= {alu_result[31], alu_result == 0};
                                delay_cycles <= 2;
                            end
                            MULTIPLE: if (!exec_fault) begin
                                block_list <= op[15:0];
                                delay_cycles <= block_count + 5'd1;
                                pc_word <= pc_word;
                                state <= load ? BLOCK : BLOCK_SRC;
                            end
                            SINGLE: if (!exec_fault) begin
                                delay_cycles <= load ? (rd == 15 ? 5'd4 : 5'd2) : 5'd1;
                                pc_word <= pc_word;
                                state <= TRANSFER;
                            end
                            DATA: if (!exec_fault) begin
                                if (op[20] && (rd != 15 || alu_test))
                                    cpsr[31:28] <= {alu_result[31], alu_result == 0, alu_carry, alu_overflow};
                                if (!alu_test && rd == 15 && op[20] && mode_bank != 0)
                                    cpsr <= spsr_q;
                                delay_cycles <= {4'b0, register_shift} + (rd == 15 && !alu_test ? 5'd2 : 5'd0);
                            end
                            SWI: begin
                                cpsr <= (cpsr & 32'hffffff40) | 32'h93;
                                pc_word <= 30'h2;
                                delay_cycles <= 2;
                            end
                            default: ;
                        endcase
                    end
                end
                TRANSFER: if (ready) begin
                    pc_word <= pc_sum;
                    state <= base_writeback ? WRITEBACK : BOUNDARY;
                end
                BLOCK_SRC: state <= BLOCK;
                BLOCK: if (ready) begin
                    block_list <= block_after;
                    mem_address[23:2] <= pc_sum[23:2];
                    if (block_last) begin
                        if (!(load && block_reg == 15)) pc_word <= pc_sum;
                        state <= base_writeback || block_return ? WRITEBACK : BOUNDARY;
                    end else if (!load) state <= BLOCK_SRC;
                end
                WRITEBACK: begin
                    if (block_return) cpsr <= spsr_q;
                    state <= BOUNDARY;
                end
                default: state <= BOUNDARY;
            endcase
            if (put_dest && dest == 15) pc_word <= result_data[31:2];
        end
    end
endmodule

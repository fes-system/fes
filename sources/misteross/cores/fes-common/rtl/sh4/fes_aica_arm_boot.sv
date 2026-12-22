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
    (* ramstyle = "M20K" *) logic [31:0] registers [0:31];
    logic reg_we;
    logic [4:0] reg_wa, init_index;
    logic [31:0] reg_wd, reg_read;
    logic [31:0] reg_n, reg_m, reg_d, reg_s;
    logic [2:0] operand_slot;
    // A single write port and synchronous bank-prefetch read port.
    (* ramstyle = "M20K" *) logic [31:0] saved_psr [0:5];
    logic [31:0] spsr_q, spsr_wd;
    logic [2:0] spsr_wa;
    logic spsr_we;
    logic [31:0] cpsr, op;
    logic [31:0] mem_address, mem_data;
    logic [31:0] writeback_value;
    logic [15:0] block_list;
    logic [1:0] mem_size;
    logic mem_write, mem_signed, base_writeback;
    logic [13:0] arm_phase;
    logic [4:0] delay_cycles;
    wire arm_cycle = arm_phase >= 14'd12097; // 22.5792/100 = 3528/15625
    wire [3:0] rn = op[19:16], rd = op[15:12], rm = op[3:0], rs = op[11:8];
    wire [3:0] alu = op[24:21];
    wire [2:0] mode_bank = bank(cpsr[4:0]);
    wire load = op[20], up = op[23], pre = op[24];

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

    function automatic logic [31:0] ror(input logic [31:0] v, input logic [4:0] count);
        return 32'({v, v} >> count);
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

    // One right-directed barrel serves all ARM shift modes. Reversing the
    // input/output wiring implements LSL without a second variable shifter.
    function automatic logic [32:0] shifted(
        input logic [31:0] v, input logic [1:0] kind,
        input logic [7:0] raw_count, input logic immediate, carry
    );
        logic [7:0] count;
        logic [31:0] source, result;
        logic carry_out;
        logic [31:0] rotated, keep;
        count = raw_count;
        if (count == 0) begin
            if (!immediate || kind == 0) return {carry, v};
            if (kind == 3) return {v[0], carry, v[31:1]};
            count = 32;
        end
        for (int i=0; i<32; i++)
            source[i] = kind == 0 ? v[31-i] : v[i];
        rotated = ror(source, count[4:0]);
        keep = 32'hffff_ffff >> count[4:0];
        result = kind == 3 ? rotated : (rotated & keep) |
                                              ({32{kind == 2 && v[31]}} & ~keep);
        carry_out = rotated[31];
        // Nonzero full rotations consume the original bit 31.
        if (kind == 3 && count[4:0] == 0) carry_out = v[31];
        if (kind != 3 && count >= 32) begin
            result = {32{kind == 2 && v[31]}};
            carry_out = kind == 2 ? v[31] : count == 32 && source[31];
        end
        if (kind == 0) begin
            for (int i=0; i<32; i++) shifted[i] = result[31-i];
            shifted[32] = carry_out;
        end else shifted = {carry_out,result};
        return shifted;
    endfunction

    wire is_half = (op & 32'h0e00_0090) == 32'h0000_0090 && |op[6:5];
    wire register_shift = op[27:26] == 0 && !op[25] && op[4];
    wire [31:0] shifted_m = reg_m + ((register_shift && rm == 15) ? 32'd4 : 32'd0);
    // Bit 25 selects an immediate rotate for data processing, but a
    // register offset for single memory transfers. Only one is consumed.
    wire immediate_rotate = op[27:26] == 0 && op[25];
    wire [32:0] barrel = shifted(immediate_rotate ? {24'b0,op[7:0]} : shifted_m,
                                immediate_rotate ? 2'd3 : op[6:5],
                                immediate_rotate ? {3'b0,op[11:8],1'b0} :
                                  register_shift ? reg_s[7:0] : {3'b0,op[11:7]},
                                !immediate_rotate && !register_shift, cpsr[29]);
    wire [31:0] operand = barrel[31:0];
    wire shifter_carry = barrel[32];
    wire [31:0] mem_offset = is_half ? (op[22] ? {24'b0, op[11:8], rm} : reg_m) :
                             op[25] ? barrel[31:0] : {20'b0, op[11:0]};
    wire [4:0] block_count = 5'($countones(op[15:0]));
    wire [31:0] block_span = {25'b0, block_count, 2'b0};
    wire block_transfer = op[27:25] == 3'b100;
    wire address_operation = block_transfer || is_half || op[27:26] == 2'b01;
    wire [31:0] address_step = block_transfer ? block_span : mem_offset;
    logic [3:0] block_reg;
    always_comb begin
        block_reg = 0;
        for (int i = 15; i >= 0; i--)
            if (block_list[i]) block_reg = 4'(i);
    end
    wire block_last = (block_list & (block_list - 16'd1)) == 0;
    wire [31:0] block_wdata = block_reg == 15 ? pc + 32'd12 : reg_read;
    wire [31:0] load_data = mem_signed && mem_size == 0 ? {{24{rdata[7]}}, rdata[7:0]} :
                            mem_signed && mem_size == 1 ? {{16{rdata[15]}}, rdata[15:0]} : rdata;

    logic [31:0] alu_result, x, y;
    logic [32:0] sum;
    logic carry_in, alu_carry, alu_overflow;
    // Address and ALU results retire on disjoint instruction classes.
    // Block base writeback also uses the same signed address step.
    always_comb begin
        x = (alu == 3 || alu == 7) ? operand : reg_n;
        y = (alu == 3 || alu == 7) ? ~reg_n : (alu == 2 || alu == 6 || alu == 10) ? ~operand : operand;
        carry_in = (alu == 2 || alu == 3 || alu == 10) ||
                   ((alu >= 5 && alu <= 7) && cpsr[29]);
        if (address_operation) begin
            x = reg_n;
            y = up ? address_step : ~address_step;
            carry_in = !up;
        end
        sum = {1'b0, x} + {1'b0, y} + {32'b0, carry_in};
        alu_carry = shifter_carry;
        alu_overflow = cpsr[28];
        case (alu)
            0, 8: alu_result = reg_n & operand;
            1, 9: alu_result = reg_n ^ operand;
            12: alu_result = reg_n | operand;
            13: alu_result = operand;
            14: alu_result = reg_n & ~operand;
            15: alu_result = ~operand;
            default: begin
                alu_result = sum[31:0];
                alu_carry = sum[32];
                alu_overflow = !(x[31] ^ y[31]) && (x[31] ^ sum[31]);
            end
        endcase
    end
    wire [31:0] adjusted = sum[31:0];
    wire [31:0] block_first_address = (up ? reg_n : adjusted) + ((up == pre) ? 32'd4 : 32'd0);
    wire [31:0] multiplier_result = reg_m * reg_s + (op[21] ? reg_d : 32'b0);
    wire [31:0] psr_byte_mask = {{8{op[19]}}, {8{op[18]}}, {8{op[17]}}, {8{op[16]}}};
    wire [31:0] cpsr_write_mask = psr_byte_mask & (cpsr[4:0] == 5'h10 ? 32'hf0000000 : 32'hf00000df);
    wire alu_test = alu >= 8 && alu <= 11;
    wire block_return = op[27:25] == 3'b100 && load && op[15] && op[22] && mode_bank != 0;

    logic [3:0] reg_select;
    always_comb begin
        if (state == BLOCK || state == BLOCK_SRC)
            reg_select = block_reg;
        else case (operand_slot)
            0: reg_select = rn;
            1: reg_select = rm;
            2: reg_select = rd;
            default: reg_select = rs;
        endcase
    end
    wire [4:0] reg_ra = physical(reg_select, mode_bank);
    always_ff @(posedge clk) begin
        if (reg_we && !reset) registers[reg_wa] <= reg_wd;
        reg_read <= registers[reg_ra];
    end

    // These are the exact priority conditions of the existing state machine.
    // INIT clears the six banks before any instruction can observe them;
    // reset or fault suppresses all writes, including an interrupted INIT.
    always_comb begin
        spsr_we = 0;
        spsr_wa = 0;
        spsr_wd = 0;
        if (!reset && !fault) begin
            if (state == INIT && init_index < 5'd6) begin
                spsr_we = 1;
                spsr_wa = init_index[2:0];
                spsr_wd = 0;
            end else if (state == BOUNDARY && arm_cycle && delay_cycles == 0 && fiq && !cpsr[6]) begin
                spsr_we = 1;
                spsr_wa = 1;
                spsr_wd = cpsr;
            end else if (state == EXECUTE && passes(op[31:28], cpsr[31:28])) begin
                if ((op & 32'h0fff_fff0) == 32'h012f_ff10) begin
                    // BX precedes MSR.
                end else if (op[27:25] == 3'b101) begin
                end else if ((op & 32'h0fbf_0fff) == 32'h010f_0000) begin
                end else if ((op & 32'h0db0_f000) == 32'h0120_f000 && (op[25] || op[11:4] == 0)) begin
                    if (op[22] && mode_bank != 0) begin
                        spsr_we = 1;
                        spsr_wa = mode_bank;
                        spsr_wd = (spsr_q & ~psr_byte_mask) | (operand & psr_byte_mask);
                    end
                end else if ((op & 32'h0fc0_00f0) == 32'h0000_0090) begin
                end else if (op[27:25] == 3'b100) begin
                end else if (is_half || op[27:26] == 2'b01) begin
                end else if (op[27:26] == 0 && (op[25] || {op[7], op[4]} != 2'b11)) begin
                end else if (op[27:24] == 4'hf) begin
                    spsr_we = 1;
                    spsr_wa = 3;
                    spsr_wd = cpsr;
                end
            end
        end
    end
    always_ff @(posedge clk) begin
        if (spsr_we) saved_psr[spsr_wa] <= spsr_wd;
        // Reads and writes may collide. Architectural consumers occur only
        // after a subsequent, non-colliding prefetch of the selected bank.
        spsr_q <= saved_psr[mode_bank];
    end

    assign valid = !fault && !reset && (state == FETCH || state == TRANSFER || state == BLOCK);
    assign write = state == BLOCK ? !load : state == TRANSFER && mem_write;
    assign address = state == FETCH ? pc[23:0] : mem_address[23:0];
    assign size = state == TRANSFER ? mem_size : 2;
    assign wdata = state == BLOCK ? block_wdata : mem_data;

    task automatic write_reg(input logic [4:0] index, input logic [31:0] value);
        reg_we <= 1;
        reg_wa <= index;
        reg_wd <= value;
    endtask

    task automatic putreg(input logic [3:0] regnum, input logic [31:0] value);
        if (regnum == 15) pc <= value & 32'hffff_fffc;
        else write_reg(physical(regnum, mode_bank), value);
    endtask

    task automatic bad_instruction;
        fault <= 1;
        fault_op <= op;
        pc <= pc;
    endtask

    always_ff @(posedge clk) begin
        if (reset) begin
            state <= INIT;
            init_index <= 0;
            reg_we <= 0;
            cpsr <= 32'h000000d3;
            pc <= 0;
            fault <= 0;
            fault_op <= 0;
            arm_phase <= 0;
            delay_cycles <= 0;
        end else if (!fault) begin
            reg_we <= 0;
            arm_phase <= arm_cycle ? arm_phase - 14'd12097 : arm_phase + 14'd3528;
            if (arm_cycle && delay_cycles != 0) delay_cycles <= delay_cycles - 5'd1;
            case (state)
                INIT: begin
                    write_reg(init_index, 0);
                    init_index <= init_index + 5'd1;
                    if (&init_index) state <= BOUNDARY;
                end
                BOUNDARY: if (arm_cycle && delay_cycles == 0) begin
                    if (fiq && !cpsr[6]) begin
                        write_reg(22, pc + 32'd4);
                        cpsr <= (cpsr & 32'hffffff00) | 32'hd1;
                        pc <= 32'h1c;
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
                    case (operand_slot)
                        1: reg_n <= rn == 15 ? pc + 32'd8 : reg_read;
                        2: reg_m <= rm == 15 ? pc + 32'd8 : reg_read;
                        3: reg_d <= rd == 15 ? pc + 32'd8 : reg_read;
                        4: begin
                            reg_s <= rs == 15 ? pc + 32'd8 : reg_read;
                            state <= EXECUTE;
                        end
                        default: ;
                    endcase
                end
                EXECUTE: begin
                    state <= BOUNDARY;
                    pc <= pc + 32'd4;
                    if (!passes(op[31:28], cpsr[31:28])) begin
                        // Failed condition consumes only its instruction slot.
                    end else if ((op & 32'h0fff_fff0) == 32'h012f_ff10) begin
                        if (reg_m[0]) bad_instruction(); // Thumb outside this slice.
                        else putreg(15, reg_m);
                        delay_cycles <= 2;
                    end else if (op[27:25] == 3'b101) begin
                        if (op[24]) putreg(14, pc + 32'd4);
                        pc <= pc + 32'd8 + {{6{op[23]}}, op[23:0], 2'b0};
                        delay_cycles <= 2;
                    end else if ((op & 32'h0fbf_0fff) == 32'h010f_0000) begin
                        putreg(rd, op[22] ? spsr_q : cpsr);
                    end else if ((op & 32'h0db0_f000) == 32'h0120_f000 && (op[25] || op[11:4] == 0)) begin
                        // SPSR writes are issued directly to its RAM port below.
                        if (!op[22]) cpsr <= (cpsr & ~cpsr_write_mask) | (operand & cpsr_write_mask);
                    end else if ((op & 32'h0fc0_00f0) == 32'h0000_0090) begin
                        putreg(rn, multiplier_result);
                        if (op[20]) cpsr[31:30] <= {multiplier_result[31], multiplier_result == 0};
                        delay_cycles <= 2;
                    end else if (op[27:25] == 3'b100) begin
                        if (block_count == 0 || (op[22] && !(load && op[15]))) bad_instruction();
                        else begin
                            block_list <= op[15:0];
                            mem_address <= block_first_address;
                            writeback_value <= adjusted;
                            base_writeback <= op[21] && !(load && op[{1'b0, rn}]);
                            delay_cycles <= block_count + 5'd1;
                            pc <= pc;
                            state <= load ? BLOCK : BLOCK_SRC;
                        end
                    end else if (is_half || op[27:26] == 2'b01) begin
                        if ((is_half && !load && op[6:5] != 1) || (!is_half && op[25] && op[4]))
                            bad_instruction();
                        else begin
                            mem_address <= pre ? adjusted : reg_n;
                            mem_size <= is_half ? (op[6:5] == 2 ? 2'd0 : 2'd1) : (op[22] ? 2'd0 : 2'd2);
                            mem_signed <= is_half && op[6];
                            mem_data <= rd == 15 ? pc + 32'd12 : reg_d;
                            mem_write <= !load;
                            writeback_value <= adjusted;
                            base_writeback <= (!pre || op[21]) && !(load && rd == rn);
                            delay_cycles <= load ? (rd == 15 ? 5'd4 : 5'd2) : 5'd1;
                            pc <= pc;
                            state <= TRANSFER;
                        end
                    end else if (op[27:26] == 0 && (op[25] || {op[7], op[4]} != 2'b11)) begin
                        if (alu_test && !op[20]) bad_instruction();
                        else begin
                            if (op[20] && (rd != 15 || alu_test))
                                cpsr[31:28] <= {alu_result[31], alu_result == 0, alu_carry, alu_overflow};
                            if (!alu_test) begin
                                putreg(rd, alu_result);
                                if (rd == 15 && op[20] && mode_bank != 0)
                                    cpsr <= spsr_q;
                            end
                            delay_cycles <= {4'b0, register_shift} + (rd == 15 && !alu_test ? 5'd2 : 5'd0);
                        end
                    end else if (op[27:24] == 4'hf) begin
                        write_reg(26, pc + 32'd4);
                        cpsr <= (cpsr & 32'hffffff40) | 32'h93;
                        pc <= 8;
                        delay_cycles <= 2;
                    end else bad_instruction();
                end
                TRANSFER: if (ready) begin
                    pc <= pc + 32'd4;
                    if (load) putreg(rd, load_data);
                    state <= base_writeback ? WRITEBACK : BOUNDARY;
                end
                BLOCK_SRC: state <= BLOCK;
                BLOCK: if (ready) begin
                    if (load) putreg(block_reg, rdata);
                    block_list[block_reg] <= 0;
                    mem_address <= mem_address + 32'd4;
                    if (block_last) begin
                        if (!(load && block_reg == 15)) pc <= pc + 32'd4;
                        state <= base_writeback || block_return ? WRITEBACK : BOUNDARY;
                    end else if (!load) state <= BLOCK_SRC;
                end
                WRITEBACK: begin
                    if (base_writeback) putreg(rn, writeback_value);
                    if (block_return) cpsr <= spsr_q;
                    state <= BOUNDARY;
                end
                default: state <= BOUNDARY;
            endcase
        end
    end
endmodule

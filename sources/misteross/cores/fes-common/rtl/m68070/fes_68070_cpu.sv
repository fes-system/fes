// SPDX-License-Identifier: GPL-3.0-or-later
// Original SCC68070 CPU engine: the 68000 instruction set with the 68070's
// exception stack frames. See README.md beside this file for sources.
//
// The engine is transaction level. It asks for one byte or word at a time and
// holds the request until bus_ack; a long is two word requests, high word
// first. It has no prefetch queue and keeps no original clock counts: a bus
// unit turns requests into pin cycles, and instruction timing is added there.
// The on-chip peripherals and their interrupt controller are separate
// modules. They see the full 32-bit address and the supervisor bit in bus_fc,
// give the engine one interrupt level in ipl, and answer the acknowledge.
//
// Multicycle and unpipelined. An instruction is: fetch and decode; resolve
// the source operand, then the destination (each an effective address
// calculation and perhaps a read); execute; write the result. Instructions
// that do not fit that template have their own states.
module fes_68070_cpu (
    input  logic        clk,
    input  logic        reset,         // synchronous, active high

    // bus_req, with every other output here, is stable until bus_ack.
    // bus_word requests are at even addresses. A byte travels in the low
    // byte of bus_wdata and bus_rdata. bus_err is sampled with bus_ack.
    output logic        bus_req,
    output logic        bus_we,
    output logic        bus_word,
    output logic [31:0] bus_addr,
    output logic [15:0] bus_wdata,
    output logic [2:0]  bus_fc,        // {supervisor, program, data}; 111 acknowledges an interrupt
    output logic        bus_lock,      // the read of a TAS: the write follows undivided
    input  logic        bus_ack,
    input  logic        bus_err,
    input  logic [15:0] bus_rdata,
    // Interrupt acknowledge (bus_fc 111, level in bus_addr[3:1]): the vector
    // number in bus_rdata[7:0], or bus_avec for the level's autovector.
    input  logic        bus_avec,

    input  logic [2:0]  ipl,           // requested interrupt level, 0 for none
    output logic        reset_out,     // one clock: a RESET instruction
    output logic        halted,        // double bus fault; only reset leaves
    output logic        stopped,       // STOP, waiting for an interrupt
    // Observation only.
    output logic        boundary,      // between instructions: nothing in flight
    output logic        fault          // a bus or address error is being taken
);
    localparam logic [1:0] SZ_B = 2'd0, SZ_W = 2'd1, SZ_L = 2'd2;

    typedef enum logic [6:0] {
        ST_RESET0, ST_RESET1, ST_RESET2, ST_FETCH, ST_FETCH1, ST_DECODE,
        ST_RD0, ST_RD1, ST_WR0, ST_WR1,
        ST_EA, ST_EA_DISP, ST_EA_IDX, ST_EA_ABSW, ST_EA_ABSL, ST_EA_IMM, ST_EA_RD, ST_EA_RD2,
        ST_T_SRC, ST_T_DST, ST_EXEC,
        ST_SHIFT0, ST_SHIFT1, ST_SHIFT2,
        ST_DIV0, ST_DIV1, ST_DIV2,
        ST_CHK, ST_TOSR, ST_SRI0, ST_SRI1,
        ST_MM0, ST_MM1, ST_MM2, ST_MM3, ST_MM4,
        ST_MP0, ST_MP1, ST_MP2, ST_MP3,
        ST_BCC1, ST_DBCC0, ST_DBCC1, ST_BRANCH,
        ST_JMP, ST_LEA, ST_PEA,
        ST_RTS1, ST_RTR1,
        ST_RTE0, ST_RTE1, ST_RTE2, ST_RTE3,
        ST_LINK1, ST_LINK2, ST_UNLK1,
        ST_STOP1, ST_STOPPED,
        ST_INT0, ST_IACK,
        ST_EXC0, ST_EXC1, ST_EXC2, ST_EXC3, ST_EXC4, ST_EXC5, ST_EXCL,
        ST_GROUP0, ST_HALT
    } state_t;

    typedef enum logic [4:0] {
        OP_MOVE, OP_MOVEA, OP_ADD, OP_ADDX, OP_ADDA, OP_SUB, OP_SUBX, OP_SUBA, OP_CMP, OP_CMPA,
        OP_NEG, OP_NEGX, OP_AND, OP_OR, OP_EOR, OP_NOT, OP_CLR, OP_TST,
        OP_ABCD, OP_SBCD, OP_NBCD, OP_BTST, OP_BCHG, OP_BCLR, OP_BSET,
        OP_MULU, OP_MULS, OP_SCC, OP_TAS, OP_SRRD, OP_EXT, OP_SWAP
    } op_t;

    // Exception vector numbers.
    localparam logic [7:0] V_BUS = 8'd2, V_ADDRESS = 8'd3, V_ILLEGAL = 8'd4, V_ZERO_DIVIDE = 8'd5,
        V_CHK = 8'd6, V_TRAPV = 8'd7, V_PRIVILEGE = 8'd8, V_TRACE = 8'd9, V_LINE_A = 8'd10,
        V_LINE_F = 8'd11, V_FORMAT = 8'd14, V_SPURIOUS = 8'd24, V_TRAP = 8'd32;

    state_t state;

    // Programming model. regs[15] is the active stack pointer; other_sp is
    // the user stack pointer in supervisor state and the supervisor's in user
    // state.
    logic [31:0] regs [16];
    logic [31:0] other_sp;
    logic [31:0] pc;
    logic [15:0] sr;
    wire supervisor = sr[13];
    wire [31:0] sp = regs[15];

    logic [15:0] ir;
    logic [31:0] insn_pc;              // address of the instruction's first word
    logic        trace_flag;           // T was set when the instruction began

    // ---- Memory requests ---------------------------------------------------
    logic [31:0] m_addr, m_data;
    logic [1:0]  m_size;
    logic        m_prog, m_lock;
    state_t      m_ret;

    wire second_word = state == ST_RD1 || state == ST_WR1;
    assign bus_req = state == ST_RD0 || state == ST_RD1 || state == ST_WR0 || state == ST_WR1 ||
                     state == ST_IACK;
    assign bus_we = state == ST_WR0 || state == ST_WR1;
    assign bus_word = m_size != SZ_B;
    assign bus_lock = m_lock && state == ST_RD0 && !m_prog;
    assign bus_wdata = m_size == SZ_L && state == ST_WR0 ? m_data[31:16] : m_data[15:0];
    assign bus_addr = state == ST_IACK ? {28'hfffffff, int_level, 1'b1} :
                      second_word ? m_addr + 32'd2 : m_addr;
    assign bus_fc = state == ST_IACK ? 3'b111 : {supervisor, m_prog, !m_prog};
    assign halted = state == ST_HALT;
    assign stopped = state == ST_STOPPED;
    assign boundary = state == ST_FETCH && !trace_flag && !int_pending;
    assign fault = state == ST_GROUP0;

    // Group 0 (bus and address error) bookkeeping.
    logic [7:0]  g0_vector;
    logic [31:0] g0_addr;
    logic        g0_write, g0_prog;
    logic [1:0]  g0_size;
    logic [31:0] g0_data;                // the data register when the cycle failed
    logic        g0_busy;              // already stacking a group 0 exception, or in reset

    // ---- Operands ----------------------------------------------------------
    // Operand 0 is the source and operand 1 the destination.
    logic        ea_op;
    logic [2:0]  ea_mode, ea_reg;
    logic [1:0]  ea_size;
    logic        ea_read;
    logic [31:0] ea_base;
    state_t      ea_ret;
    logic [31:0] op_val [2];
    logic [31:0] op_addr [2];
    logic        op_mem [2];
    logic [3:0]  op_rn [2];

    // The instruction template, set by decode.
    logic        s_en, d_en, d_read, wr;
    logic [2:0]  s_mode, s_reg, d_mode, d_reg;
    logic [1:0]  size, s_size;
    op_t         op;
    state_t      x_state;              // where to go once the operands are resolved

    // Other per-instruction state.
    logic [5:0]  sh_count;
    logic [31:0] sh_val;
    logic        sh_c, sh_v, sh_x;
    logic [31:0] div_rem, div_quo, div_den;
    logic [5:0]  div_count;
    logic        div_neg_q, div_neg_r;
    logic [15:0] mm_mask;
    logic [4:0]  mm_index;
    logic [31:0] mm_addr;
    logic [2:0]  mp_count;
    logic [31:0] br_base;
    logic [15:0] rte_sr;
    logic [31:0] rte_pc;
    logic [7:0]  exc_vector;
    logic [31:0] exc_pc;
    logic [15:0] exc_sr;
    logic        exc_interrupt, exc_long;
    logic [2:0]  int_level;
    logic [3:0]  excl_index;
    logic        nmi_pending, ipl7_seen;

    // A level 7 still requested when an instruction lowers the mask is taken
    // again by the comparison (M68000 User's Manual, 6.3.2).
    wire int_pending = nmi_pending || ipl > sr[10:8];

    // ---- Small functions ---------------------------------------------------
    /* verilator lint_off UNUSEDSIGNAL */
    function automatic logic [31:0] sext(input logic [31:0] value, input logic [1:0] sz);
        case (sz)
            SZ_B: sext = {{24{value[7]}}, value[7:0]};
            SZ_W: sext = {{16{value[15]}}, value[15:0]};
            default: sext = value;
        endcase
    endfunction
    function automatic logic [31:0] zext(input logic [31:0] value, input logic [1:0] sz);
        case (sz)
            SZ_B: zext = {24'd0, value[7:0]};
            SZ_W: zext = {16'd0, value[15:0]};
            default: zext = value;
        endcase
    endfunction
    function automatic logic msb(input logic [31:0] value, input logic [1:0] sz);
        case (sz)
            SZ_B: msb = value[7];
            SZ_W: msb = value[15];
            default: msb = value[31];
        endcase
    endfunction
    function automatic logic [31:0] merge(input logic [31:0] old, input logic [31:0] value,
                                          input logic [1:0] sz);
        case (sz)
            SZ_B: merge = {old[31:8], value[7:0]};
            SZ_W: merge = {old[31:16], value[15:0]};
            default: merge = value;
        endcase
    endfunction
    function automatic logic [31:0] bytes(input logic [1:0] sz);
        bytes = sz == SZ_B ? 32'd1 : sz == SZ_W ? 32'd2 : 32'd4;
    endfunction
    function automatic logic condition(input logic [3:0] cc, input logic [3:0] nzvc);
        logic n, z, v, c, r;
        {n, z, v, c} = nzvc;
        case (cc[3:1])
            3'd0: r = 1'b1;
            3'd1: r = !c && !z;
            3'd2: r = !c;
            3'd3: r = !z;
            3'd4: r = !v;
            3'd5: r = !n;
            3'd6: r = n == v;
            default: r = n == v && !z;
        endcase
        condition = r ^ cc[0];
    endfunction

    /* verilator lint_on UNUSEDSIGNAL */

    // ---- Decode helpers ----------------------------------------------------
    wire [2:0] f_mode = ir[5:3];
    wire [2:0] f_reg = ir[2:0];
    wire [2:0] f_rx = ir[11:9];
    wire [1:0] f_size = ir[7:6];
    wire f_dn = f_mode == 3'd0;
    wire f_an = f_mode == 3'd1;
    wire f_postinc = f_mode == 3'd3;
    wire f_predec = f_mode == 3'd4;
    wire f_mode7 = f_mode == 3'd7;
    wire f_imm = f_mode7 && f_reg == 3'd4;
    wire f_pcrel = f_mode7 && (f_reg == 3'd2 || f_reg == 3'd3);
    wire ea_all = !(f_mode7 && f_reg > 3'd4);
    wire ea_data = ea_all && !f_an;
    wire ea_control = f_mode == 3'd2 || f_mode == 3'd5 || f_mode == 3'd6 || (f_mode7 && f_reg < 3'd4);
    wire ea_alterable = ea_all && !f_imm && !f_pcrel;
    wire ea_data_alt = ea_alterable && !f_an;
    wire ea_mem_alt = ea_data_alt && !f_dn;
    wire ea_control_alt = ea_control && !f_pcrel;
    // MOVE's destination field has its mode and register the other way round.
    wire [2:0] mv_mode = ir[8:6];
    wire [2:0] mv_reg = ir[11:9];
    wire mv_dest_ok = mv_mode != 3'd1 && !(mv_mode == 3'd7 && mv_reg > 3'd1);

    // ---- Execute -----------------------------------------------------------
    logic [31:0] x_a, x_b, x_res;
    logic [32:0] x_sum, x_dif;
    logic [1:0]  x_size;
    logic        x_cin, x_carry, x_borrow, x_vadd, x_vsub;
    logic [4:0]  x_ccr;                // X N Z V C
    logic [4:0]  x_bit;
    logic [4:0]  bcd_lo;
    logic [9:0]  bcd_bin, bcd_fix;
    logic        bcd_hc;
    logic signed [31:0] x_muls;

    always_comb begin
        x_ccr = sr[4:0];
        x_size = op == OP_CMPA ? SZ_L : size;
        // NEG and NBCD subtract the destination from zero.
        if (op == OP_NEG || op == OP_NEGX || op == OP_NBCD) begin
            x_a = 32'd0;
            x_b = zext(op_val[1], x_size);
        end else begin
            x_a = zext(op_val[1], x_size);
            x_b = op == OP_CMPA ? sext(op_val[0], s_size) : zext(op_val[0], x_size);
        end
        x_cin = (op == OP_ADDX || op == OP_SUBX || op == OP_NEGX) && sr[4];
        x_sum = {1'b0, x_a} + {1'b0, x_b} + {32'd0, x_cin};
        x_dif = {1'b0, x_a} - {1'b0, x_b} - {32'd0, x_cin};
        x_carry = x_size == SZ_B ? x_sum[8] : x_size == SZ_W ? x_sum[16] : x_sum[32];
        x_borrow = x_size == SZ_B ? x_dif[8] : x_size == SZ_W ? x_dif[16] : x_dif[32];
        x_vadd = msb(~(x_a ^ x_b) & (x_a ^ x_sum[31:0]), x_size);
        x_vsub = msb((x_a ^ x_b) & (x_a ^ x_dif[31:0]), x_size);
        x_bit = size == SZ_L ? op_val[0][4:0] : {2'b00, op_val[0][2:0]};
        x_muls = $signed({{16{op_val[1][15]}}, op_val[1][15:0]}) * $signed({{16{op_val[0][15]}}, op_val[0][15:0]});
        x_res = 32'd0;
        bcd_lo = 5'd0;
        bcd_bin = 10'd0;
        bcd_fix = 10'd0;
        bcd_hc = 1'b0;
        case (op)
            OP_MOVE: begin
                x_res = op_val[0];
                x_ccr[3:0] = {msb(op_val[0], size), zext(op_val[0], size) == 32'd0, 2'b00};
            end
            OP_MOVEA: x_res = sext(op_val[0], s_size);
            OP_ADD, OP_ADDX: begin
                x_res = x_sum[31:0];
                x_ccr = {x_carry, msb(x_res, size),
                         zext(x_res, size) == 32'd0 && (op == OP_ADD || sr[2]), x_vadd, x_carry};
            end
            OP_SUB, OP_SUBX, OP_NEG, OP_NEGX: begin
                x_res = x_dif[31:0];
                x_ccr = {x_borrow, msb(x_res, size),
                         zext(x_res, size) == 32'd0 && ((op != OP_SUBX && op != OP_NEGX) || sr[2]),
                         x_vsub, x_borrow};
            end
            OP_CMP, OP_CMPA: begin
                x_res = x_dif[31:0];
                x_ccr[3:0] = {msb(x_res, x_size), zext(x_res, x_size) == 32'd0, x_vsub, x_borrow};
            end
            OP_ADDA: x_res = op_val[1] + sext(op_val[0], s_size);
            OP_SUBA: x_res = op_val[1] - sext(op_val[0], s_size);
            OP_AND, OP_OR, OP_EOR, OP_NOT, OP_TST, OP_CLR: begin
                case (op)
                    OP_AND: x_res = op_val[1] & op_val[0];
                    OP_OR: x_res = op_val[1] | op_val[0];
                    OP_EOR: x_res = op_val[1] ^ op_val[0];
                    OP_NOT: x_res = ~op_val[1];
                    OP_TST: x_res = op_val[1];
                    default: x_res = 32'd0;
                endcase
                x_ccr[3:0] = {msb(x_res, size), zext(x_res, size) == 32'd0, 2'b00};
            end
            // Decimal arithmetic is binary arithmetic on the byte followed by
            // a correction of each digit, so operands that are not decimal
            // digits still give the result the binary adder would. The manual
            // leaves N and V undefined; these agree with the lockstep oracle.
            OP_ABCD: begin
                bcd_lo = {1'b0, x_a[3:0]} + {1'b0, x_b[3:0]} + {4'd0, sr[4]};
                bcd_bin = {2'b00, x_a[7:0]} + {2'b00, x_b[7:0]} + {9'd0, sr[4]};
                bcd_fix = bcd_lo > 5'd9 ? bcd_bin + 10'd6 : bcd_bin;
                bcd_hc = bcd_fix > 10'h099;
                if (bcd_hc) bcd_fix = bcd_fix + 10'h060;
                x_res = {24'd0, bcd_fix[7:0]};
                x_ccr = {bcd_hc, x_res[7], x_res[7:0] == 8'd0 && sr[2], !bcd_bin[7] && x_res[7], bcd_hc};
            end
            // NBCD is the ten's complement: $9A less the operand, with a
            // low digit of ten carried into the high digit.
            OP_NBCD: begin
                bcd_bin = 10'h09a - {2'b00, x_b[7:0]} - {9'd0, sr[4]};
                bcd_hc = bcd_bin[7:0] != 8'h9a;
                bcd_fix = !bcd_hc ? 10'd0 : bcd_bin[3:0] == 4'ha ? {2'b00, bcd_bin[7:4] + 4'd1, 4'd0} : bcd_bin;
                x_res = {24'd0, bcd_fix[7:0]};
                x_ccr = {bcd_hc, x_res[7], x_res[7:0] == 8'd0 && sr[2], 1'b0, bcd_hc};
            end
            OP_SBCD: begin
                bcd_lo = {1'b0, x_a[3:0]} - {1'b0, x_b[3:0]} - {4'd0, sr[4]};
                bcd_bin = {2'b00, x_a[7:0]} - {2'b00, x_b[7:0]} - {9'd0, sr[4]};
                bcd_fix = bcd_lo[4] || bcd_lo[3:0] > 4'd9 ? bcd_bin - 10'd6 : bcd_bin;
                bcd_hc = bcd_bin[8] || bcd_fix[8] || bcd_fix[7:0] > 8'h99;
                if (bcd_hc) bcd_fix = bcd_fix - 10'h060;
                x_res = {24'd0, bcd_fix[7:0]};
                x_ccr = {bcd_hc, x_res[7], x_res[7:0] == 8'd0 && sr[2], bcd_bin[7] && !x_res[7], bcd_hc};
            end
            OP_BTST, OP_BCHG, OP_BCLR, OP_BSET: begin
                x_ccr[2] = !op_val[1][x_bit];
                x_res = op == OP_BCHG ? op_val[1] ^ (32'd1 << x_bit) :
                        op == OP_BCLR ? op_val[1] & ~(32'd1 << x_bit) :
                        op_val[1] | (32'd1 << x_bit);
            end
            OP_MULU, OP_MULS: begin
                x_res = op == OP_MULS ? x_muls : {16'd0, op_val[1][15:0]} * {16'd0, op_val[0][15:0]};
                x_ccr[3:0] = {x_res[31], x_res == 32'd0, 2'b00};
            end
            OP_SCC: x_res = condition(ir[11:8], sr[3:0]) ? 32'hff : 32'h00;
            OP_TAS: begin
                x_res = op_val[1] | 32'h80;
                x_ccr[3:0] = {op_val[1][7], op_val[1][7:0] == 8'd0, 2'b00};
            end
            OP_SRRD: x_res = {16'd0, sr};
            OP_EXT: begin
                x_res = size == SZ_W ? sext(op_val[1], SZ_B) : sext(op_val[1], SZ_W);
                x_ccr[3:0] = {msb(x_res, size), zext(x_res, size) == 32'd0, 2'b00};
            end
            OP_SWAP: begin
                x_res = {op_val[1][15:0], op_val[1][31:16]};
                x_ccr[3:0] = {x_res[31], x_res == 32'd0, 2'b00};
            end
            default: ;
        endcase
    end

    // One bit of a shift or rotate. ir[4:3] (register form) or ir[10:9]
    // (memory form) is the kind, ir[8] the direction.
    wire [1:0] sh_kind = f_size == 2'd3 ? ir[10:9] : ir[4:3];
    wire sh_left = ir[8];
    wire sh_msb = msb(sh_val, size);
    logic [31:0] sh_next;
    logic sh_in, sh_out;
    always_comb begin
        sh_out = sh_left ? sh_msb : sh_val[0];
        case (sh_kind)
            2'd0: sh_in = !sh_left && sh_msb;   // arithmetic
            2'd1: sh_in = 1'b0;                 // logical
            2'd2: sh_in = sh_x;                 // rotate through X
            default: sh_in = sh_out;            // rotate
        endcase
        if (sh_left) sh_next = {sh_val[30:0], sh_in};
        else case (size)
            SZ_B: sh_next = {24'd0, sh_in, sh_val[7:1]};
            SZ_W: sh_next = {16'd0, sh_in, sh_val[15:1]};
            default: sh_next = {sh_in, sh_val[31:1]};
        endcase
    end

    // MOVEM: the register a mask bit names. With a predecrement destination
    // the mask runs A7 first.
    wire mm_to_reg = ir[10];
    wire mm_predec = f_predec && !mm_to_reg;
    wire [3:0] mm_rn = mm_predec ? ~mm_index[3:0] : mm_index[3:0];
    wire [1:0] mm_size = ir[6] ? SZ_L : SZ_W;

    // ---- Tasks -------------------------------------------------------------
    task automatic mem_read(input logic [31:0] address, input logic [1:0] sz, input logic prog,
                            input state_t ret);
        m_addr <= address;
        m_size <= sz;
        m_prog <= prog;
        m_ret <= ret;
        if (sz != SZ_B && address[0]) begin
            g0_vector <= V_ADDRESS;
            g0_size <= sz;
            g0_addr <= address;
            g0_write <= 1'b0;
            g0_prog <= prog;
            state <= ST_GROUP0;
        end else state <= ST_RD0;
    endtask
    task automatic mem_write(input logic [31:0] address, input logic [1:0] sz, input logic [31:0] value,
                             input state_t ret);
        m_addr <= address;
        m_size <= sz;
        m_data <= value;
        m_prog <= 1'b0;
        m_ret <= ret;
        if (sz != SZ_B && address[0]) begin
            g0_vector <= V_ADDRESS;
            g0_size <= sz;
            g0_addr <= address;
            g0_write <= 1'b1;
            g0_prog <= 1'b0;
            state <= ST_GROUP0;
        end else state <= ST_WR0;
    endtask
    task automatic fetch_ext(input state_t ret);
        mem_read(pc, SZ_W, 1'b1, ret);
        pc <= pc + 32'd2;
    endtask
    task automatic resolve(input logic which, input logic [2:0] mode, input logic [2:0] rn,
                           input logic [1:0] sz, input logic read, input state_t ret);
        ea_op <= which;
        ea_mode <= mode;
        ea_reg <= rn;
        ea_size <= sz;
        ea_read <= read;
        ea_ret <= ret;
        state <= ST_EA;
    endtask
    task automatic raise(input logic [7:0] vector, input logic [31:0] stacked_pc);
        exc_vector <= vector;
        exc_pc <= stacked_pc;
        exc_interrupt <= 1'b0;
        exc_long <= 1'b0;
        state <= ST_EXC0;
    endtask
    // Writing S swaps the stack pointers. The caller must not also write
    // regs[15] in the same clock.
    task automatic set_sr(input logic [15:0] value);
        sr <= value & 16'ha71f;
        if (value[13] != sr[13]) begin
            regs[15] <= other_sp;
            other_sp <= regs[15];
        end
    endtask
    task automatic finish_write(input logic [31:0] value, input logic [1:0] sz);
        if (op_mem[1]) mem_write(op_addr[1], sz, value, ST_FETCH);
        else begin
            regs[op_rn[1]] <= op_rn[1][3] ? value : merge(regs[op_rn[1]], value, sz);
            state <= ST_FETCH;
        end
    endtask

    wire [31:0] ea_an = regs[{1'b1, ea_reg}];
    wire [31:0] ea_step = ea_size == SZ_B && ea_reg == 3'd7 ? 32'd2 : bytes(ea_size);
    wire [31:0] idx_reg = regs[m_data[15:12]];
    wire [31:0] idx_value = m_data[11] ? idx_reg : sext(idx_reg, SZ_W);
    /* verilator lint_off BLKSEQ */
    logic illegal, privileged;         // decode's own scratch, blocking
    /* verilator lint_on BLKSEQ */
    logic [15:0] sri_value;
    wire [31:0] div_shift = {div_rem[30:0], div_quo[31]};
    wire unused = &{1'b0, div_rem[31]};
    wire div_ge = div_shift >= div_den;
    logic div_overflow;
    wire [15:0] div_result = div_neg_q ? -div_quo[15:0] : div_quo[15:0];
    logic [15:0] long_word;

    always_ff @(posedge clk) begin
        reset_out <= 1'b0;
        if (ipl != 3'd7) ipl7_seen <= 1'b0;
        else if (!ipl7_seen) begin
            ipl7_seen <= 1'b1;
            nmi_pending <= 1'b1;
        end

        if (reset) begin
            state <= ST_RESET0;
            sr <= 16'h2700;
            trace_flag <= 1'b0;
            g0_busy <= 1'b1;
            nmi_pending <= 1'b0;
            ipl7_seen <= 1'b0;
            m_lock <= 1'b0;
        end else case (state)
            // ---- Reset: the supervisor stack pointer from 0, the PC from 4.
            ST_RESET0: mem_read(32'd0, SZ_L, 1'b1, ST_RESET1);
            ST_RESET1: begin
                regs[15] <= m_data;
                mem_read(32'd4, SZ_L, 1'b1, ST_RESET2);
            end
            ST_RESET2: begin
                pc <= m_data;
                g0_busy <= 1'b0;
                state <= ST_FETCH;
            end

            // ---- Instruction boundary.
            ST_FETCH: begin
                g0_busy <= 1'b0;
                if (trace_flag) begin
                    trace_flag <= 1'b0;
                    raise(V_TRACE, pc);
                end else if (int_pending) state <= ST_INT0;
                else begin
                    insn_pc <= pc;
                    trace_flag <= sr[15];
                    fetch_ext(ST_FETCH1);
                end
            end
            ST_FETCH1: begin
                ir <= m_data[15:0];
                state <= ST_DECODE;
            end

            // ---- Memory requests.
            ST_RD0: if (bus_ack) begin
                if (!m_prog) m_lock <= 1'b0;
                if (bus_err) begin
                    g0_vector <= V_BUS;
                    g0_size <= m_size;
                    g0_addr <= m_addr;
                    g0_write <= 1'b0;
                    g0_prog <= m_prog;
                    state <= ST_GROUP0;
                end else if (m_size == SZ_L) begin
                    m_data[31:16] <= bus_rdata;
                    state <= ST_RD1;
                end else begin
                    m_data <= m_size == SZ_B ? {24'd0, bus_rdata[7:0]} : {16'd0, bus_rdata};
                    state <= m_ret;
                end
            end
            ST_RD1: if (bus_ack) begin
                if (bus_err) begin
                    g0_vector <= V_BUS;
                    g0_size <= m_size;
                    g0_addr <= m_addr + 32'd2;
                    g0_write <= 1'b0;
                    g0_prog <= m_prog;
                    state <= ST_GROUP0;
                end else begin
                    m_data[15:0] <= bus_rdata;
                    state <= m_ret;
                end
            end
            ST_WR0, ST_WR1: if (bus_ack) begin
                if (bus_err) begin
                    g0_vector <= V_BUS;
                    g0_size <= m_size;
                    g0_addr <= bus_addr;
                    g0_write <= 1'b1;
                    g0_prog <= 1'b0;
                    state <= ST_GROUP0;
                end else if (m_size == SZ_L && state == ST_WR0) state <= ST_WR1;
                else state <= m_ret;
            end

            // ---- Effective address.
            ST_EA: begin
                ea_base <= ea_an;
                case (ea_mode)
                    3'd0, 3'd1: begin
                        op_val[ea_op] <= regs[{ea_mode[0], ea_reg}];
                        op_mem[ea_op] <= 1'b0;
                        op_rn[ea_op] <= {ea_mode[0], ea_reg};
                        state <= ea_ret;
                    end
                    3'd2: begin
                        op_addr[ea_op] <= ea_an;
                        state <= ST_EA_RD;
                    end
                    3'd3: begin
                        op_addr[ea_op] <= ea_an;
                        regs[{1'b1, ea_reg}] <= ea_an + ea_step;
                        state <= ST_EA_RD;
                    end
                    3'd4: begin
                        op_addr[ea_op] <= ea_an - ea_step;
                        regs[{1'b1, ea_reg}] <= ea_an - ea_step;
                        state <= ST_EA_RD;
                    end
                    3'd5: fetch_ext(ST_EA_DISP);
                    3'd6: fetch_ext(ST_EA_IDX);
                    default: case (ea_reg)
                        3'd0: fetch_ext(ST_EA_ABSW);
                        3'd1: begin
                            mem_read(pc, SZ_L, 1'b1, ST_EA_ABSL);
                            pc <= pc + 32'd4;
                        end
                        3'd2: begin
                            ea_base <= pc;
                            fetch_ext(ST_EA_DISP);
                        end
                        3'd3: begin
                            ea_base <= pc;
                            fetch_ext(ST_EA_IDX);
                        end
                        default: begin
                            mem_read(pc, ea_size == SZ_L ? SZ_L : SZ_W, 1'b1, ST_EA_IMM);
                            pc <= pc + (ea_size == SZ_L ? 32'd4 : 32'd2);
                        end
                    endcase
                endcase
            end
            ST_EA_DISP: begin
                op_addr[ea_op] <= ea_base + sext(m_data, SZ_W);
                state <= ST_EA_RD;
            end
            ST_EA_IDX: begin
                op_addr[ea_op] <= ea_base + sext(m_data, SZ_B) + idx_value;
                state <= ST_EA_RD;
            end
            ST_EA_ABSW: begin
                op_addr[ea_op] <= sext(m_data, SZ_W);
                state <= ST_EA_RD;
            end
            ST_EA_ABSL: begin
                op_addr[ea_op] <= m_data;
                state <= ST_EA_RD;
            end
            ST_EA_IMM: begin
                op_val[ea_op] <= ea_size == SZ_B ? {24'd0, m_data[7:0]} : m_data;
                op_mem[ea_op] <= 1'b0;
                op_rn[ea_op] <= 4'd0;
                state <= ea_ret;
            end
            ST_EA_RD: begin
                op_mem[ea_op] <= 1'b1;
                if (ea_read) mem_read(op_addr[ea_op], ea_size, 1'b0, ST_EA_RD2);
                else state <= ea_ret;
            end
            ST_EA_RD2: begin
                op_val[ea_op] <= m_data;
                state <= ea_ret;
            end

            // ---- Template: source, destination, execute, write.
            ST_T_SRC: begin
                if (s_en) resolve(1'b0, s_mode, s_reg, s_size, 1'b1, ST_T_DST);
                else state <= ST_T_DST;
            end
            ST_T_DST: begin
                if (d_en) resolve(1'b1, d_mode, d_reg, size, d_read, x_state);
                else state <= x_state;
            end
            ST_EXEC: begin
                sr[4:0] <= x_ccr;
                if (wr) finish_write(x_res, op == OP_MOVEA || op == OP_ADDA || op == OP_SUBA ? SZ_L : size);
                else state <= ST_FETCH;
            end

            // ---- Shifts and rotates, one bit a clock.
            ST_SHIFT0: begin
                // Register form: the count is 1..8 or a data register modulo 64.
                sh_val <= zext(op_val[1], size);
                sh_count <= ir[5] ? regs[{1'b0, f_rx}][5:0] : {2'b00, f_rx == 3'd0, f_rx};
                sh_x <= sr[4];
                sh_c <= sh_kind == 2'd2 && sr[4];
                sh_v <= 1'b0;
                state <= ST_SHIFT2;
            end
            ST_SHIFT1: begin
                // Memory form: one bit of a word.
                sh_val <= zext(op_val[1], SZ_W);
                sh_count <= 6'd1;
                sh_x <= sr[4];
                sh_c <= 1'b0;
                sh_v <= 1'b0;
                state <= ST_SHIFT2;
            end
            ST_SHIFT2: begin
                if (sh_count != 6'd0) begin
                    sh_val <= sh_next;
                    sh_count <= sh_count - 6'd1;
                    sh_c <= sh_out;
                    if (sh_kind != 2'd3) sh_x <= sh_out;
                    if (sh_kind == 2'd0 && sh_left && sh_msb != msb(sh_next, size)) sh_v <= 1'b1;
                end else begin
                    sr[4:0] <= {sh_x, sh_msb, zext(sh_val, size) == 32'd0, sh_v, sh_c};
                    finish_write(sh_val, size);
                end
            end

            // ---- Divide: 32 by 16, restoring, one quotient bit a clock.
            ST_DIV0: begin
                if (op_val[0][15:0] == 16'd0) raise(V_ZERO_DIVIDE, pc);
                else begin
                    div_neg_q <= ir[8] && (op_val[1][31] ^ op_val[0][15]);
                    div_neg_r <= ir[8] && op_val[1][31];
                    div_quo <= ir[8] && op_val[1][31] ? -op_val[1] : op_val[1];
                    div_den <= ir[8] && op_val[0][15] ? {16'd0, -op_val[0][15:0]} : {16'd0, op_val[0][15:0]};
                    div_rem <= 32'd0;
                    div_count <= 6'd32;
                    state <= ST_DIV1;
                end
            end
            ST_DIV1: begin
                if (div_count != 6'd0) begin
                    div_count <= div_count - 6'd1;
                    div_rem <= div_ge ? div_shift - div_den : div_shift;
                    div_quo <= {div_quo[30:0], div_ge};
                end else state <= ST_DIV2;
            end
            ST_DIV2: begin
                if (div_overflow) begin
                    sr[1:0] <= 2'b10;
                    state <= ST_FETCH;
                end else begin
                    sr[3:0] <= {div_result[15], div_result == 16'd0, 2'b00};
                    regs[{1'b0, f_rx}] <= {div_neg_r ? -div_rem[15:0] : div_rem[15:0], div_result};
                    state <= ST_FETCH;
                end
            end

            ST_CHK: begin
                // The manual defines only N, and only when CHK traps. Z, V
                // and C here agree with the lockstep oracle.
                sr[2:0] <= {op_val[1][15:0] == 16'd0, 2'b00};
                if (op_val[1][15]) begin
                    sr[3] <= 1'b1;
                    raise(V_CHK, pc);
                end else if ($signed(op_val[1][15:0]) > $signed(op_val[0][15:0])) begin
                    sr[3] <= 1'b0;
                    raise(V_CHK, pc);
                end else state <= ST_FETCH;
            end

            // ---- Status register.
            ST_TOSR: begin
                if (ir[9]) set_sr(op_val[0][15:0]);
                else sr[4:0] <= op_val[0][4:0];
                state <= ST_FETCH;
            end
            ST_SRI0: fetch_ext(ST_SRI1);
            ST_SRI1: begin
                if (ir[6]) set_sr(sri_value);
                else sr[4:0] <= sri_value[4:0];
                state <= ST_FETCH;
            end

            // ---- MOVEM.
            ST_MM0: fetch_ext(ST_MM1);
            ST_MM1: begin
                mm_mask <= m_data[15:0];
                // The address only; this state machine moves the register.
                resolve(1'b1, f_postinc || f_predec ? 3'd2 : f_mode, f_reg, mm_size, 1'b0, ST_MM2);
            end
            ST_MM2: begin
                mm_addr <= op_addr[1];
                mm_index <= 5'd0;
                state <= ST_MM3;
            end
            ST_MM3: begin
                if (mm_index[4]) begin
                    if (f_postinc || f_predec) regs[{1'b1, f_reg}] <= mm_addr;
                    state <= ST_FETCH;
                end else if (!mm_mask[mm_index[3:0]]) mm_index <= mm_index + 5'd1;
                else if (mm_to_reg) mem_read(mm_addr, mm_size, 1'b0, ST_MM4);
                else begin
                    mm_index <= mm_index + 5'd1;
                    if (mm_predec) begin
                        mm_addr <= mm_addr - bytes(mm_size);
                        mem_write(mm_addr - bytes(mm_size), mm_size, regs[mm_rn], ST_MM3);
                    end else begin
                        mm_addr <= mm_addr + bytes(mm_size);
                        mem_write(mm_addr, mm_size, regs[mm_rn], ST_MM3);
                    end
                end
            end
            ST_MM4: begin
                regs[mm_rn] <= sext(m_data, mm_size);
                mm_addr <= mm_addr + bytes(mm_size);
                mm_index <= mm_index + 5'd1;
                state <= ST_MM3;
            end

            // ---- MOVEP: alternate bytes, most significant first.
            ST_MP0: fetch_ext(ST_MP1);
            ST_MP1: begin
                mm_addr <= regs[{1'b1, f_reg}] + sext(m_data, SZ_W);
                mp_count <= ir[6] ? 3'd4 : 3'd2;
                sh_val <= ir[6] ? regs[{1'b0, f_rx}] : {regs[{1'b0, f_rx}][15:0], 16'd0};
                state <= ST_MP2;
            end
            ST_MP2: begin
                if (mp_count == 3'd0) begin
                    if (!ir[7]) regs[{1'b0, f_rx}] <= ir[6] ? sh_val : {regs[{1'b0, f_rx}][31:16], sh_val[15:0]};
                    state <= ST_FETCH;
                end else if (ir[7]) begin
                    mem_write(mm_addr, SZ_B, {24'd0, sh_val[31:24]}, ST_MP2);
                    sh_val <= {sh_val[23:0], 8'd0};
                    mm_addr <= mm_addr + 32'd2;
                    mp_count <= mp_count - 3'd1;
                end else mem_read(mm_addr, SZ_B, 1'b0, ST_MP3);
            end
            ST_MP3: begin
                sh_val <= {sh_val[23:0], m_data[7:0]};
                mm_addr <= mm_addr + 32'd2;
                mp_count <= mp_count - 3'd1;
                state <= ST_MP2;
            end

            // ---- Branches.
            ST_BCC1: begin
                // The 16-bit displacement has arrived.
                op_val[0] <= sext(m_data, SZ_W);
                state <= ST_BRANCH;
            end
            ST_BRANCH: begin
                if (ir[11:8] == 4'd1) begin
                    regs[15] <= sp - 32'd4;
                    pc <= br_base + op_val[0];
                    mem_write(sp - 32'd4, SZ_L, pc, ST_FETCH);
                end else begin
                    if (condition(ir[11:8], sr[3:0])) pc <= br_base + op_val[0];
                    state <= ST_FETCH;
                end
            end
            ST_DBCC0: fetch_ext(ST_DBCC1);
            ST_DBCC1: begin
                if (!condition(ir[11:8], sr[3:0])) begin
                    regs[{1'b0, f_reg}][15:0] <= regs[{1'b0, f_reg}][15:0] - 16'd1;
                    if (regs[{1'b0, f_reg}][15:0] != 16'd0) pc <= br_base + sext(m_data, SZ_W);
                end
                state <= ST_FETCH;
            end
            ST_JMP: begin
                pc <= op_addr[1];
                if (!ir[6]) begin
                    regs[15] <= sp - 32'd4;
                    mem_write(sp - 32'd4, SZ_L, pc, ST_FETCH);
                end else state <= ST_FETCH;
            end
            ST_LEA: begin
                regs[{1'b1, f_rx}] <= op_addr[1];
                state <= ST_FETCH;
            end
            ST_PEA: begin
                regs[15] <= sp - 32'd4;
                mem_write(sp - 32'd4, SZ_L, op_addr[1], ST_FETCH);
            end
            ST_RTS1: begin
                pc <= m_data;
                state <= ST_FETCH;
            end
            ST_RTR1: begin
                sr[4:0] <= m_data[4:0];
                regs[15] <= sp + 32'd4;
                mem_read(sp, SZ_L, 1'b0, ST_RTS1);
            end

            // ---- RTE: status register, PC, then the format word.
            ST_RTE0: begin
                rte_sr <= m_data[15:0];
                mem_read(sp + 32'd2, SZ_L, 1'b0, ST_RTE1);
            end
            ST_RTE1: begin
                rte_pc <= m_data;
                mem_read(sp + 32'd6, SZ_W, 1'b0, ST_RTE2);
            end
            ST_RTE2: begin
                if (m_data[15:12] == 4'h0) begin
                    regs[15] <= sp + 32'd8;
                    state <= ST_RTE3;
                end else if (m_data[15:12] == 4'hf) begin
                    regs[15] <= sp + 32'd34;
                    state <= ST_RTE3;
                end else raise(V_FORMAT, insn_pc);
            end
            ST_RTE3: begin
                pc <= rte_pc;
                set_sr(rte_sr);
                state <= ST_FETCH;
            end

            ST_LINK1: begin
                // The displacement has arrived: push An, point it at the frame.
                op_val[0] <= sext(m_data, SZ_W);
                regs[15] <= sp - 32'd4;
                mem_write(sp - 32'd4, SZ_L, f_reg == 3'd7 ? sp - 32'd4 : regs[{1'b1, f_reg}], ST_LINK2);
            end
            ST_LINK2: begin
                regs[{1'b1, f_reg}] <= sp;
                regs[15] <= sp + op_val[0];
                state <= ST_FETCH;
            end
            ST_UNLK1: begin
                regs[{1'b1, f_reg}] <= m_data;
                state <= ST_FETCH;
            end

            ST_STOP1: begin
                set_sr(m_data[15:0]);
                state <= ST_STOPPED;
            end
            ST_STOPPED: if (int_pending) state <= ST_INT0;

            // ---- Interrupt: acknowledge, then an ordinary exception.
            ST_INT0: begin
                int_level <= nmi_pending ? 3'd7 : ipl;
                if (nmi_pending || ipl == 3'd7) nmi_pending <= 1'b0;
                m_size <= SZ_W;
                state <= ST_IACK;
            end
            ST_IACK: if (bus_ack) begin
                exc_vector <= bus_err ? V_SPURIOUS : bus_avec ? 8'd24 + {5'd0, int_level} : bus_rdata[7:0];
                exc_pc <= pc;
                exc_interrupt <= 1'b1;
                exc_long <= 1'b0;
                state <= ST_EXC0;
            end

            // ---- Exception: enter supervisor state, stack the frame, take
            // the vector. The short frame is, from the stack pointer up:
            // status register, PC, {format 0, vector offset}.
            ST_EXC0: begin
                trace_flag <= 1'b0;
                exc_sr <= sr;
                set_sr({1'b0, sr[14], 1'b1, sr[12:11], exc_interrupt ? int_level : sr[10:8], sr[7:0]});
                excl_index <= 4'd0;
                state <= exc_long ? ST_EXCL : ST_EXC1;
            end
            ST_EXCL: begin
                // The long frame's thirteen further words, highest address first.
                if (excl_index == 4'd13) state <= ST_EXC1;
                else begin
                    excl_index <= excl_index + 4'd1;
                    regs[15] <= sp - 32'd2;
                    mem_write(sp - 32'd2, SZ_W, {16'd0, long_word}, ST_EXCL);
                end
            end
            ST_EXC1: begin
                regs[15] <= sp - 32'd2;
                mem_write(sp - 32'd2, SZ_W, {16'd0, exc_long ? 4'hf : 4'h0, 2'b00, exc_vector, 2'b00}, ST_EXC2);
            end
            ST_EXC2: begin
                regs[15] <= sp - 32'd4;
                mem_write(sp - 32'd4, SZ_L, exc_pc, ST_EXC3);
            end
            ST_EXC3: begin
                regs[15] <= sp - 32'd2;
                mem_write(sp - 32'd2, SZ_W, {16'd0, exc_sr}, ST_EXC4);
            end
            ST_EXC4: mem_read({22'd0, exc_vector, 2'b00}, SZ_L, 1'b0, ST_EXC5);
            ST_EXC5: begin
                pc <= m_data;
                state <= ST_FETCH;
            end

            // ---- Bus or address error. A second one while the first is
            // being stacked, or one during reset, halts the processor.
            ST_GROUP0: begin
                m_lock <= 1'b0;
                if (g0_busy) state <= ST_HALT;
                else begin
                    g0_busy <= 1'b1;
                    exc_vector <= g0_vector;
                    exc_pc <= pc;
                    exc_interrupt <= 1'b0;
                    exc_long <= 1'b1;
                    g0_data <= m_data;
                    state <= ST_EXC0;
                end
            end
            ST_HALT: ;

            // ---- Decode.
            ST_DECODE: begin
                illegal = 1'b0;
                privileged = 1'b0;
                s_en <= 1'b0;
                d_en <= 1'b0;
                d_read <= 1'b0;
                wr <= 1'b0;
                size <= f_size;
                s_size <= f_size;
                s_mode <= f_mode;
                s_reg <= f_reg;
                d_mode <= f_mode;
                d_reg <= f_reg;
                op <= OP_MOVE;
                x_state <= ST_EXEC;
                state <= ST_T_SRC;
                br_base <= pc;
                // First match wins: the specific encodings come before the general.
                /* verilator lint_off CASEOVERLAP */
                casez (ir)
                    // -- Immediate to CCR or SR.
                    16'b0000_0000_0?11_1100, 16'b0000_0010_0?11_1100, 16'b0000_1010_0?11_1100: begin
                        privileged = ir[6];
                        state <= ST_SRI0;
                    end
                    16'b0000_???1_??00_1???: state <= ST_MP0;
                    // -- Bit operations, bit number in a register or immediate.
                    16'b0000_???1_????_????, 16'b0000_1000_????_????: begin
                        illegal = ir[8] ? !(f_size == 2'd0 ? ea_data : ea_data_alt) :
                                          !(f_size == 2'd0 ? ea_data && !f_imm : ea_data_alt);
                        s_en <= 1'b1;
                        s_mode <= ir[8] ? 3'd0 : 3'd7;
                        s_reg <= ir[8] ? f_rx : 3'd4;
                        s_size <= ir[8] ? SZ_L : SZ_B;
                        d_en <= 1'b1;
                        d_read <= 1'b1;
                        size <= f_dn ? SZ_L : SZ_B;
                        wr <= f_size != 2'd0;
                        case (f_size)
                            2'd0: op <= OP_BTST;
                            2'd1: op <= OP_BCHG;
                            2'd2: op <= OP_BCLR;
                            default: op <= OP_BSET;
                        endcase
                    end
                    // -- ORI ANDI SUBI ADDI EORI CMPI.
                    16'b0000_???0_????_????: begin
                        illegal = f_size == 2'd3 || !ea_data_alt || f_rx == 3'd4 || f_rx == 3'd7;
                        s_en <= 1'b1;
                        s_mode <= 3'd7;
                        s_reg <= 3'd4;
                        d_en <= 1'b1;
                        d_read <= 1'b1;
                        wr <= f_rx != 3'd6;
                        case (f_rx)
                            3'd0: op <= OP_OR;
                            3'd1: op <= OP_AND;
                            3'd2: op <= OP_SUB;
                            3'd3: op <= OP_ADD;
                            3'd5: op <= OP_EOR;
                            default: op <= OP_CMP;
                        endcase
                    end
                    // -- MOVE and MOVEA.
                    16'b0001_????_????_????, 16'b0010_????_????_????, 16'b0011_????_????_????: begin
                        illegal = !ea_all || (f_an && ir[13:12] == 2'b01) ||
                                  (mv_mode == 3'd1 ? ir[13:12] == 2'b01 : !mv_dest_ok);
                        s_en <= 1'b1;
                        s_size <= ir[13:12] == 2'b01 ? SZ_B : ir[13:12] == 2'b11 ? SZ_W : SZ_L;
                        size <= ir[13:12] == 2'b01 ? SZ_B : ir[13:12] == 2'b11 ? SZ_W : SZ_L;
                        d_en <= 1'b1;
                        d_mode <= mv_mode;
                        d_reg <= mv_reg;
                        wr <= 1'b1;
                        op <= mv_mode == 3'd1 ? OP_MOVEA : OP_MOVE;
                    end
                    // -- Line 4.
                    16'b0100_1110_0111_0000: begin
                        privileged = 1'b1;
                        reset_out <= supervisor;
                        state <= ST_FETCH;
                    end
                    16'b0100_1110_0111_0001: state <= ST_FETCH;
                    16'b0100_1110_0111_0010: begin
                        privileged = 1'b1;
                        fetch_ext(ST_STOP1);
                    end
                    16'b0100_1110_0111_0011: begin
                        privileged = 1'b1;
                        mem_read(sp, SZ_W, 1'b0, ST_RTE0);
                    end
                    16'b0100_1110_0111_0101: begin
                        regs[15] <= sp + 32'd4;
                        mem_read(sp, SZ_L, 1'b0, ST_RTS1);
                    end
                    16'b0100_1110_0111_0110: begin
                        if (sr[1]) raise(V_TRAPV, pc);
                        else state <= ST_FETCH;
                    end
                    16'b0100_1110_0111_0111: begin
                        regs[15] <= sp + 32'd2;
                        mem_read(sp, SZ_W, 1'b0, ST_RTR1);
                    end
                    16'b0100_1110_0100_????: raise(V_TRAP + {4'd0, ir[3:0]}, pc);
                    16'b0100_1110_0101_0???: fetch_ext(ST_LINK1);
                    16'b0100_1110_0101_1???: begin
                        regs[15] <= regs[{1'b1, f_reg}] + 32'd4;
                        mem_read(regs[{1'b1, f_reg}], SZ_L, 1'b0, ST_UNLK1);
                    end
                    16'b0100_1110_0110_????: begin
                        privileged = 1'b1;
                        if (supervisor) begin
                            if (ir[3]) regs[{1'b1, f_reg}] <= other_sp;
                            else other_sp <= regs[{1'b1, f_reg}];
                        end
                        state <= ST_FETCH;
                    end
                    16'b0100_1110_1???_????: begin
                        illegal = !ea_control;
                        resolve(1'b1, f_mode, f_reg, SZ_L, 1'b0, ST_JMP);
                    end
                    16'b0100_1010_1111_1100: illegal = 1'b1;
                    16'b0100_1010_11??_????: begin
                        illegal = !ea_data_alt;
                        size <= SZ_B;
                        d_en <= 1'b1;
                        d_read <= 1'b1;
                        wr <= 1'b1;
                        op <= OP_TAS;
                        m_lock <= !f_dn;
                    end
                    16'b0100_1010_????_????: begin
                        illegal = !ea_data_alt;
                        d_en <= 1'b1;
                        d_read <= 1'b1;
                        op <= OP_TST;
                    end
                    16'b0100_0000_11??_????: begin
                        illegal = !ea_data_alt;
                        size <= SZ_W;
                        d_en <= 1'b1;
                        wr <= 1'b1;
                        op <= OP_SRRD;
                    end
                    16'b0100_0100_11??_????, 16'b0100_0110_11??_????: begin
                        illegal = !ea_data;
                        privileged = ir[9];
                        s_en <= 1'b1;
                        s_size <= SZ_W;
                        x_state <= ST_TOSR;
                    end
                    16'b0100_0000_????_????, 16'b0100_0010_????_????,
                    16'b0100_0100_????_????, 16'b0100_0110_????_????: begin
                        illegal = !ea_data_alt || f_size == 2'd3;
                        d_en <= 1'b1;
                        d_read <= 1'b1;
                        wr <= 1'b1;
                        case (ir[10:9])
                            2'd0: op <= OP_NEGX;
                            2'd1: op <= OP_CLR;
                            2'd2: op <= OP_NEG;
                            default: op <= OP_NOT;
                        endcase
                    end
                    16'b0100_1000_00??_????: begin
                        illegal = !ea_data_alt;
                        size <= SZ_B;
                        d_en <= 1'b1;
                        d_read <= 1'b1;
                        wr <= 1'b1;
                        op <= OP_NBCD;
                    end
                    16'b0100_1000_0100_0???: begin
                        size <= SZ_L;
                        d_en <= 1'b1;
                        d_read <= 1'b1;
                        wr <= 1'b1;
                        op <= OP_SWAP;
                    end
                    16'b0100_1000_01??_????: begin
                        illegal = !ea_control;
                        resolve(1'b1, f_mode, f_reg, SZ_L, 1'b0, ST_PEA);
                    end
                    16'b0100_1000_1?00_0???: begin
                        size <= ir[6] ? SZ_L : SZ_W;
                        d_en <= 1'b1;
                        d_read <= 1'b1;
                        wr <= 1'b1;
                        op <= OP_EXT;
                    end
                    16'b0100_1000_1???_????: begin
                        illegal = !(ea_control_alt || f_predec);
                        state <= ST_MM0;
                    end
                    16'b0100_1100_1???_????: begin
                        illegal = !(ea_control || f_postinc);
                        state <= ST_MM0;
                    end
                    16'b0100_???1_10??_????: begin
                        illegal = !ea_data;
                        s_en <= 1'b1;
                        s_size <= SZ_W;
                        size <= SZ_W;
                        op_val[1] <= regs[{1'b0, f_rx}];
                        x_state <= ST_CHK;
                    end
                    16'b0100_???1_11??_????: begin
                        illegal = !ea_control;
                        resolve(1'b1, f_mode, f_reg, SZ_L, 1'b0, ST_LEA);
                    end
                    // -- Line 5: DBcc, Scc, ADDQ, SUBQ.
                    16'b0101_????_1100_1???: state <= ST_DBCC0;
                    16'b0101_????_11??_????: begin
                        illegal = !ea_data_alt;
                        size <= SZ_B;
                        d_en <= 1'b1;
                        wr <= 1'b1;
                        op <= OP_SCC;
                    end
                    16'b0101_????_????_????: begin
                        illegal = !ea_alterable || (f_an && f_size == 2'd0);
                        op_val[0] <= {28'd0, f_rx == 3'd0, f_rx};
                        s_size <= SZ_L;
                        d_en <= 1'b1;
                        d_read <= 1'b1;
                        wr <= 1'b1;
                        op <= f_an ? (ir[8] ? OP_SUBA : OP_ADDA) : (ir[8] ? OP_SUB : OP_ADD);
                    end
                    // -- Line 6: Bcc, BRA, BSR.
                    16'b0110_????_????_????: begin
                        op_val[0] <= sext({24'd0, ir[7:0]}, SZ_B);
                        if (ir[7:0] == 8'd0) fetch_ext(ST_BCC1);
                        else state <= ST_BRANCH;
                    end
                    // -- MOVEQ.
                    16'b0111_???0_????_????: begin
                        op_val[0] <= sext({24'd0, ir[7:0]}, SZ_B);
                        size <= SZ_L;
                        d_en <= 1'b1;
                        d_mode <= 3'd0;
                        d_reg <= f_rx;
                        wr <= 1'b1;
                    end
                    // -- DIVU, DIVS, MULU, MULS.
                    16'b1000_????_11??_????, 16'b1100_????_11??_????: begin
                        illegal = !ea_data;
                        s_en <= 1'b1;
                        s_size <= SZ_W;
                        size <= SZ_L;
                        d_en <= 1'b1;
                        d_mode <= 3'd0;
                        d_reg <= f_rx;
                        d_read <= 1'b1;
                        wr <= 1'b1;
                        op <= ir[8] ? OP_MULS : OP_MULU;
                        if (!ir[14]) x_state <= ST_DIV0;
                    end
                    // -- SBCD, ABCD, SUBX, ADDX: Dy,Dx or -(Ay),-(Ax).
                    16'b1000_???1_0000_????, 16'b1100_???1_0000_????,
                    16'b1001_???1_??00_????, 16'b1101_???1_??00_????: begin
                        illegal = ir[12] && f_size == 2'd3;
                        s_en <= 1'b1;
                        s_mode <= ir[3] ? 3'd4 : 3'd0;
                        d_en <= 1'b1;
                        d_mode <= ir[3] ? 3'd4 : 3'd0;
                        d_reg <= f_rx;
                        d_read <= 1'b1;
                        wr <= 1'b1;
                        op <= !ir[12] ? (ir[14] ? OP_ABCD : OP_SBCD) : (ir[14] ? OP_ADDX : OP_SUBX);
                        if (ir[12] && f_size == 2'd3) begin
                            // ADDA.L and SUBA.L with a register source decode here first.
                            illegal = 1'b0;
                            s_mode <= f_mode;
                            s_size <= SZ_L;
                            d_mode <= 3'd1;
                            size <= SZ_L;
                            op <= ir[14] ? OP_ADDA : OP_SUBA;
                        end
                    end
                    // -- EXG.
                    16'b1100_???1_0100_0???, 16'b1100_???1_0100_1???, 16'b1100_???1_1000_1???: begin
                        regs[{ir[7] ? 1'b0 : ir[3], f_rx}] <= regs[{ir[3], f_reg}];
                        regs[{ir[3], f_reg}] <= regs[{ir[7] ? 1'b0 : ir[3], f_rx}];
                        state <= ST_FETCH;
                    end
                    // -- CMPM.
                    16'b1011_???1_??00_1???: begin
                        illegal = f_size == 2'd3;
                        s_en <= 1'b1;
                        s_mode <= 3'd3;
                        d_en <= 1'b1;
                        d_mode <= 3'd3;
                        d_reg <= f_rx;
                        d_read <= 1'b1;
                        op <= OP_CMP;
                        if (f_size == 2'd3) begin
                            // CMPA.L (An)... is not CMPM: size 3 is CMPA.
                            illegal = 1'b0;
                            s_mode <= f_mode;
                            s_size <= SZ_L;
                            d_mode <= 3'd1;
                            size <= SZ_L;
                            op <= OP_CMPA;
                        end
                    end
                    // -- SUBA, ADDA, CMPA.
                    16'b1001_????_11??_????, 16'b1101_????_11??_????, 16'b1011_????_11??_????: begin
                        illegal = !ea_all;
                        s_en <= 1'b1;
                        s_size <= ir[8] ? SZ_L : SZ_W;
                        size <= SZ_L;
                        d_en <= 1'b1;
                        d_mode <= 3'd1;
                        d_reg <= f_rx;
                        d_read <= 1'b1;
                        wr <= ir[13:12] != 2'b11;
                        op <= ir[13:12] == 2'b11 ? OP_CMPA : ir[14] ? OP_ADDA : OP_SUBA;
                    end
                    // -- OR, SUB, CMP/EOR, AND, ADD with a data register.
                    16'b1000_????_????_????, 16'b1001_????_????_????, 16'b1011_????_????_????,
                    16'b1100_????_????_????, 16'b1101_????_????_????: begin
                        case (ir[14:12])
                            3'd0: op <= OP_OR;
                            3'd1: op <= OP_SUB;
                            3'd3: op <= ir[8] ? OP_EOR : OP_CMP;
                            3'd4: op <= OP_AND;
                            default: op <= OP_ADD;
                        endcase
                        s_en <= 1'b1;
                        d_en <= 1'b1;
                        d_read <= 1'b1;
                        wr <= !(ir[14:12] == 3'd3 && !ir[8]);
                        if (!ir[8]) begin
                            // <ea>,Dn. Address registers are a source only for ADD, SUB and CMP.
                            illegal = ir[14:12] == 3'd0 || ir[14:12] == 3'd4 ? !ea_data :
                                      !ea_all || (f_an && f_size == 2'd0);
                            d_mode <= 3'd0;
                            d_reg <= f_rx;
                        end else begin
                            // Dn,<ea>.
                            illegal = ir[14:12] == 3'd3 ? !ea_data_alt : !ea_mem_alt;
                            s_mode <= 3'd0;
                            s_reg <= f_rx;
                        end
                    end
                    // -- Shifts and rotates.
                    16'b1110_0???_11??_????: begin
                        illegal = !ea_mem_alt;
                        size <= SZ_W;
                        d_en <= 1'b1;
                        d_read <= 1'b1;
                        x_state <= ST_SHIFT1;
                    end
                    16'b1110_????_????_????: begin
                        illegal = f_size == 2'd3;
                        d_en <= 1'b1;
                        d_mode <= 3'd0;
                        d_read <= 1'b1;
                        x_state <= ST_SHIFT0;
                    end
                    16'b1010_????_????_????: raise(V_LINE_A, insn_pc);
                    16'b1111_????_????_????: raise(V_LINE_F, insn_pc);
                    default: illegal = 1'b1;
                endcase
                /* verilator lint_on CASEOVERLAP */
                if (illegal) begin
                    reset_out <= 1'b0;
                    m_lock <= 1'b0;
                    raise(V_ILLEGAL, insn_pc);
                end else if (privileged && !supervisor) raise(V_PRIVILEGE, insn_pc);
            end
            default: state <= ST_HALT;
        endcase
    end

    always_comb begin
        case (ir[11:9])
            3'd0: sri_value = sr | m_data[15:0];
            3'd1: sri_value = sr & m_data[15:0];
            default: sri_value = sr ^ m_data[15:0];
        endcase
        div_overflow = ir[8] ? (div_neg_q ? div_quo > 32'h8000 : div_quo > 32'h7fff) : div_quo[31:16] != 16'd0;
    end

    // The long frame's thirteen further words, in the order they are pushed:
    // from the last (stack pointer + 32) down to the special status word
    // (stack pointer + 8). SCC68070 data sheet figures 14 and 16. The three
    // "internal information" words are zero, and so are the status word's
    // high-byte, high-word and MMU bits, which have no meaning here.
    wire [15:0] special_status = {1'b0, 1'b0, g0_prog, !g0_prog, 1'b0, 1'b0, g0_size == SZ_B, !g0_write,
                                  1'b0, g0_size == SZ_L, 1'b0, 2'b00, exc_sr[13], g0_prog, !g0_prog};
    always_comb begin
        case (excl_index)
            4'd1, 4'd2: long_word = ir;                    // IRC, IR
            4'd3: long_word = g0_data[15:0];               // DBIN: data read before the fault
            4'd4: long_word = g0_data[31:16];
            4'd5: long_word = g0_addr[15:0];               // TPF: the address of the faulty cycle
            4'd6: long_word = g0_addr[31:16];
            4'd7: long_word = g0_data[15:0];               // TPD: the data of a faulty write
            4'd8: long_word = g0_data[31:16];
            4'd11: long_word = mm_mask;                    // MM: the current MOVEM mask
            4'd12: long_word = special_status;
            default: long_word = 16'd0;
        endcase
    end
endmodule
